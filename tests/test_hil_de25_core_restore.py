from __future__ import annotations

import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest
from unittest import mock


ROOT = Path(__file__).resolve().parents[1]
DRIVER = ROOT / "scripts/powerboat/hil-de25-core.sh"
RESTORE_MARKER = 'RESTORE_TOOL="$FES_SOURCE/scripts/de25_restore.py"'


class De25CoreRestoreTests(unittest.TestCase):
    def test_pc386_smoke_prefers_policy_checkout_then_falls_back_to_retained_source(self) -> None:
        source = DRIVER.read_text()
        selection = next(line for line in source.splitlines() if line.startswith("PC386_SMOKE="))
        self.assertIn('python3 "$PC386_SMOKE" --preflight', source)

        with tempfile.TemporaryDirectory(prefix="fes-de25-smoke-selection-") as temporary:
            root = Path(temporary)
            policy_dir = root / "policy/scripts/powerboat"
            policy_dir.mkdir(parents=True)
            policy_smoke = root / "policy/scripts/de25_pc386_smoke.py"
            policy_smoke.write_text("# policy smoke adapter\n")
            fes_source = root / "retained"
            old_smoke = fes_source / "scripts/de25_pc386_smoke.py"
            old_smoke.parent.mkdir(parents=True)
            old_smoke.write_text("# retained smoke adapter\n")
            script = (
                'set -euo pipefail\nPOLICY_DIR="$1"\nFES_SOURCE="$2"\n'
                + selection
                + '\nprintf "%s\\n" "$PC386_SMOKE"\n'
            )

            def selected_smoke() -> Path:
                result = subprocess.run(
                    ["bash", "-c", script, "select-smoke", str(policy_dir), str(fes_source)],
                    check=True, capture_output=True, text=True,
                )
                return Path(result.stdout.strip())

            self.assertEqual(selected_smoke().resolve(), policy_smoke.resolve())
            policy_smoke.unlink()
            self.assertEqual(selected_smoke().resolve(), old_smoke.resolve())

    def test_result_binding_gives_pass_smokes_a_verdict(self) -> None:
        source = DRIVER.read_text()
        start = source.index("import json\nimport os\nfrom pathlib import Path\nimport re\n")
        binder = source[start:source.index("\nPY\n", start)]
        package_id = "a" * 64
        cases = (({"pass": True, "head": "h"}, "PASS"), ({"pass": False}, "FAIL"),
                 ({"verdict": "FAIL", "pass": True}, "FAIL"), ({"verdict": "PASS"}, "PASS"))
        for raw, verdict in cases:
            with self.subTest(raw=raw), tempfile.TemporaryDirectory(prefix="fes-de25-bind-") as temporary:
                result = Path(temporary) / "result.json"
                result.write_text(json.dumps(raw))
                subprocess.run(["python3", "-c", binder], check=True, env={
                    **os.environ, "C_RESULT": str(result), "C_CORE_ID": "fes.pc386", "C_PACKAGE_ID": package_id})
                bound = json.loads(result.read_text())
                self.assertEqual((bound["verdict"], bound["core_id"], bound["package_id"]),
                                 (verdict, "fes.pc386", package_id))

    def test_exact_head_runner_rejects_measurement_before_preflight(self) -> None:
        for flag in ("FES_DE25_QUAKE_PAIR", "FES_DE25_QUAKE_CONSOLE_TIMING"):
            with self.subTest(flag=flag), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                tools = root / "bin"
                tools.mkdir()
                for tool in ("dirname", "mkdir"):
                    (tools / tool).symlink_to(shutil.which(tool))
                evidence = root / "evidence"
                result = subprocess.run(
                    ["/bin/bash", str(DRIVER), "D25", "2665", "a" * 40, str(root / "build"), str(evidence)],
                    capture_output=True, text=True, timeout=5,
                    env={"PATH": str(tools), flag: "1"},
                )
                self.assertEqual(result.returncode, 3, result.stderr)
                self.assertIn("Quake measurement options are not valid for exact-head HIL acceptance", result.stdout)
                self.assertEqual((evidence / "verdict").read_text(), "NOTSTARTED\n")
                self.assertEqual(list((evidence / "logs").iterdir()), [])
                self.assertEqual(list((evidence / "out").iterdir()), [])

    def run_restore_epilogue(
        self, verifier_rc: int, ocr: str = "Home\n\n= FES", *, first_ocr: str = "", capture_rc: int = 0,
        probe_ocr: str = "", recheck_ocr: str = "",
    ) -> tuple[subprocess.CompletedProcess[str], str, str, str]:
        source = DRIVER.read_text()
        epilogue = source[source.index(RESTORE_MARKER) :]

        with tempfile.TemporaryDirectory(prefix="fes-de25-restore-") as temporary:
            run_dir = Path(temporary)
            earlier_capture = run_dir / "out/restore-menu.previous"
            earlier_capture.mkdir(parents=True)
            (earlier_capture / "1.png").write_text("stale frame\n")
            (run_dir / "logs").mkdir()
            status = run_dir / "kit-status.md"
            status.write_text("## KIT D25 IN USE\n")
            back = run_dir / "menu-back"
            back.write_text('#!/bin/sh\necho back >> "$D/logs/driver.log"\n')
            back.chmod(0o755)
            ocr_cmd = run_dir / "menu-ocr"
            ocr_cmd.write_text(
                "#!/bin/sh\n"
                'echo capture >> "$D/logs/driver.log"\n'
                'name=$2\n'
                '[ "$CAPTURE_RC" = 0 ] || exit "$CAPTURE_RC"\n'
                'if [ "$name" = overlay ] && [ -n "$PROBE_OCR" ]; then printf "%s\\n" "$PROBE_OCR"; exit 0; fi\n'
                'if [ "$name" = 1 ] && [ -n "$FIRST_OCR" ]; then printf "%s\\n" "$FIRST_OCR"; exit 0; fi\n'
                'if [ "$name" = recheck ] && [ -n "$RECHECK_OCR" ]; then printf "%s\\n" "$RECHECK_OCR"; exit 0; fi\n'
                'printf "%s\\n" "$OCR"\n'
            )
            ocr_cmd.chmod(0o755)
            restart = run_dir / "menu-restart"
            restart.write_text('#!/bin/sh\necho "restart $1" >> "$D/logs/driver.log"\n')
            restart.chmod(0o755)

            harness = "\n".join(
                (
                    "set -euo pipefail",
                    'D="${D:?}"',
                    'STATUS="${STATUS:?}"',
                    'FES_SOURCE="$D/source"',
                    'ROOT="$D"',
                    'BASE="$D/baseline.json"',
                    f'POLICY_DIR={ROOT / "scripts/powerboat"}',
                    f'MENU_SCRIPTS={ROOT / "scripts"}',
                    'KIT=D25',
                    'KIT_ID=de25-j8g',
                    'SERIAL=TRWU8J8G',
                    'PR=2246',
                    'HEAD=0123456789abcdef',
                    'PASS=1',
                    'RESTORE=0',
                    'PKGS=(/tmp/test.fcore)',
                    'PKG_SHAS=(deadbeef)',
                    'fail() { printf "%s\\n" "$*" >> "$D/logs/driver.log"; }',
                    'python3() { return "$VERIFY_RC"; }',
                    'sleep() { :; }',
                    'timeout() { shift 3; "$@"; }',
                    epilogue,
                )
            )
            environment = os.environ.copy()
            environment.update(
                {
                    "D": str(run_dir),
                    "STATUS": str(status),
                    "VERIFY_RC": str(verifier_rc),
                    "CAPTURE_RC": str(capture_rc),
                    "FIRST_OCR": first_ocr,
                    "PROBE_OCR": probe_ocr,
                    "RECHECK_OCR": recheck_ocr,
                    "OCR": ocr,
                    "HIL_DE25_MENU_BACK_CMD": str(back),
                    "HIL_DE25_MENU_OCR_CMD": str(ocr_cmd),
                    "HIL_DE25_MENU_RESTART_CMD": str(restart),
                    "HIL_DE25_RESTORE_RECHECK_SECS": "1",
                    "HIL_DE25_RESTORE_RECHECK_INTERVAL": "1",
                }
            )
            result = subprocess.run(
                ["bash", "-c", harness],
                check=False,
                capture_output=True,
                text=True,
                env=environment,
            )

            ledger = status.read_text()
            log_path = run_dir / "logs/driver.log"
            if not log_path.exists():
                self.fail(
                    "restore epilogue did not write its driver log; "
                    f"rc={result.returncode}, stdout={result.stdout!r}, stderr={result.stderr!r}"
                )
            log = log_path.read_text()
            verdict = (run_dir / "verdict").read_text()
            return result, ledger, log, verdict

    def test_failed_verification_keeps_kit_claimed_for_recovery(self) -> None:
        result, ledger, log, verdict = self.run_restore_epilogue(verifier_rc=1)

        self.assertEqual(result.returncode, 1)
        self.assertNotIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertIn("DE25 restore verification failed", log)
        self.assertNotIn("capture", log)
        self.assertNotIn("restore verified; TRWU8J8G released FREE", log)
        self.assertEqual(verdict, "FAIL\n")

    def test_successful_verification_and_visible_menu_release_kit(self) -> None:
        for ocr in (
            "Home\n\n= FES",
            "FES | Library\nB home GUIDE settings",
            "Welcome to FES",
            "Step 1 of 4\nSome computers have their built-in software",
        ):
            with self.subTest(ocr=ocr):
                result, ledger, log, verdict = self.run_restore_epilogue(verifier_rc=0, ocr=ocr)

                self.assertEqual(result.returncode, 0, log)
                self.assertIn("KIT D25 FREE (baseline verified)", ledger)
                self.assertNotIn("KIT D25 RESTORE_INCOMPLETE", ledger)
                self.assertIn("restored MENU verified in", log)
                self.assertNotIn("restarting fogcast-tenfoot", log)
                self.assertEqual(verdict, "PASS\n")

    def test_retry_waits_for_menu_after_room_error(self) -> None:
        result, ledger, log, verdict = self.run_restore_epilogue(
            verifier_rc=0, first_ocr="Home\n= FES\nRoom failed: Home"
        )

        self.assertEqual(result.returncode, 0, log)
        self.assertIn("KIT D25 FREE (baseline verified)", ledger)
        # One overlay probe, then the menu check's two frames. The probe is a
        # normal menu, so Back is not pressed and the room-error frame is skipped.
        self.assertEqual(log.splitlines().count("capture"), 3)
        self.assertIn("/2.txt", log)
        self.assertNotIn("back", log.splitlines())
        self.assertNotIn("restarting fogcast-tenfoot", log)
        self.assertEqual(verdict, "PASS\n")

    def test_room_overlay_gets_one_back_press_before_menu_check(self) -> None:
        # The SA2 and Dreamcast boot runs of 4-5 Dec: "Room failed: Home ... B reopens Home".
        result, ledger, log, verdict = self.run_restore_epilogue(
            verifier_rc=0, probe_ocr="Room failed: Home\nB reopens Home.")
        self.assertEqual(result.returncode, 0, log)
        self.assertEqual(log.splitlines().count("back"), 1)
        self.assertIn("pressing Back once", log)
        self.assertIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertEqual(verdict, "PASS\n")

    def test_non_menu_frames_keep_kit_claimed(self) -> None:
        for ocr in ("", "FES | Now playing\nB home"):
            with self.subTest(ocr=ocr):
                result, ledger, log, verdict = self.run_restore_epilogue(verifier_rc=0, ocr=ocr)

                self.assertEqual(result.returncode, 1, log)
                self.assertNotIn("KIT D25 FREE (baseline verified)", ledger)
                self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
                self.assertIn("DE25 restored MENU not verified", log)
                # One overlay probe, then the 12-frame MENU check.
                self.assertEqual(log.splitlines().count("capture"), 13)
                self.assertEqual(log.splitlines().count("back"), 0)
                self.assertNotIn("restarting fogcast-tenfoot", log)
                self.assertEqual(verdict, "FAIL\n")

    def test_room_failed_after_back_restarts_tenfoot_once(self) -> None:
        result, ledger, log, verdict = self.run_restore_epilogue(
            verifier_rc=0, ocr="Room failed: Welcome")

        self.assertEqual(result.returncode, 1, log)
        self.assertNotIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertIn("DE25 restored MENU not verified", log)
        self.assertEqual(log.splitlines().count("back"), 1)
        self.assertIn("restarting fogcast-tenfoot", log)
        self.assertRegex(log, r"request [0-9a-f]{64}")
        self.assertRegex(log, r"(?m)^restart [0-9a-f]{64}$")
        # Probe, the frame that is still Room failed, and the single re-check.
        self.assertEqual(log.splitlines().count("capture"), 3)
        self.assertEqual(verdict, "FAIL\n")

    def test_restart_then_first_run_welcome_releases_kit(self) -> None:
        result, ledger, log, verdict = self.run_restore_epilogue(
            verifier_rc=0,
            probe_ocr="Room failed: Welcome",
            first_ocr="Room failed: Welcome",
            recheck_ocr="Step 1 of 4\nSome computers have their built-in software",
            ocr="unused",
        )

        self.assertEqual(result.returncode, 0, log)
        self.assertIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertNotIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertEqual(log.splitlines().count("back"), 1)
        self.assertIn("restarting fogcast-tenfoot", log)
        self.assertEqual(sum(line.startswith("restart ") for line in log.splitlines()), 1)
        self.assertIn("(welcome)", log)
        self.assertEqual(verdict, "PASS\n")

    def test_restore_menu_check_does_not_open_hdmi(self) -> None:
        source = DRIVER.read_text()
        epilogue = source[source.index(RESTORE_MARKER):]
        self.assertNotIn("fes-ms2109-hil", epilogue)
        self.assertNotIn("ffmpeg", epilogue)
        self.assertNotIn("tesseract", epilogue)
        self.assertIn("capture_menu_ocr", epilogue)
        self.assertIn("menu_label", epilogue)
        self.assertIn("fes-kit-software restart-service fogcast-tenfoot --request-id", epilogue)

    def test_capture_failure_cannot_reuse_stale_menu(self) -> None:
        result, ledger, log, verdict = self.run_restore_epilogue(verifier_rc=0, capture_rc=124)

        self.assertEqual(result.returncode, 1)
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertNotIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertNotIn("OCR", log)
        self.assertEqual(verdict, "FAIL\n")

    def test_menu_helper_is_not_taken_from_the_runner_parent(self) -> None:
        source = DRIVER.read_text()
        epilogue = source[source.index(RESTORE_MARKER):]
        self.assertNotIn("POLICY_DIR/..", epilogue)
        self.assertIn("MENU_SCRIPTS", epilogue)
        self.assertIn("HIL_DE25_FRAMEBUFFER_SCRIPTS", source)
        self.assertIn("resolve_menu_scripts", source)
        self.assertLess(source.index("resolve_menu_scripts"), source.index("CLAIMED=1"))

    def test_copied_lander_hilq_runner_resolves_helper_before_claim(self) -> None:
        # de25-baseline-auto.sh and hil-de25-watch.sh run a copy at
        # ~/lander-hilq/hil-de25-core.sh. POLICY_DIR/.. is then the home
        # directory, not scripts/. The copy must find the checkout helper
        # and refuse a missing one before the kit claim.
        helper = (ROOT / "scripts/de25_dreamcast_framebuffer.py").read_text()
        restore = (ROOT / "scripts/de25_restore.py").read_text()
        modules = {
            "scripts/de25_dreamcast_framebuffer.py": helper,
            "scripts/de25_restore.py": restore,
        }
        kit_status = Path("/home/deano/kit-status")
        status_before = kit_status.exists()

        def run(case: str, files: dict[str, str], *, override: Path | None = None,
                broken_checkout: bool = False) -> subprocess.CompletedProcess[str]:
            root = Path(tempfile.mkdtemp(prefix=f"fes-de25-deployed-{case}-"))
            self.addCleanup(shutil.rmtree, root, True)
            checkout = root / "wt"
            head = _commit_checkout(checkout, {} if broken_checkout else files)
            if broken_checkout:
                dest = checkout / "scripts/de25_dreamcast_framebuffer.py"
                dest.parent.mkdir(parents=True)
                dest.write_text("this is not a module\n")
            deployed_dir = root / "lander-hilq"
            deployed_dir.mkdir()
            # Nothing beside the copy, and nothing in its parent, is the helper.
            self.assertFalse((deployed_dir.parent / "de25_dreamcast_framebuffer.py").exists())
            old_root = "ROOT=/home/deano/codex-jobs/de25-kit-parity-p3-20261116"
            script = DRIVER.read_text()
            self.assertIn(old_root, script)
            (deployed_dir / "hil-de25-core.sh").write_text(script.replace(old_root, f"ROOT={root}", 1))
            tools = root / "bin"
            tools.mkdir()
            tesseract = tools / "tesseract"
            tesseract.write_text("#!/bin/sh\nexit 0\n")
            tesseract.chmod(0o755)
            reader = root / "de25-framebuffer"
            reader.write_bytes(b"reader\n")
            evidence = root / "evidence"
            env = os.environ.copy()
            env["PATH"] = str(tools) + os.pathsep + env.get("PATH", "")
            env["HIL_DE25_FRAMEBUFFER_READER"] = str(reader)
            if override is not None:
                env["HIL_DE25_FRAMEBUFFER_SCRIPTS"] = str(override)
            result = subprocess.run(
                ["/bin/bash", str(deployed_dir / "hil-de25-core.sh"),
                 "D25", "398", head, str(root / "build"), str(evidence)],
                check=False, capture_output=True, text=True, timeout=30, env=env,
            )
            result.evidence = evidence  # type: ignore[attr-defined]
            result.root = root  # type: ignore[attr-defined]
            return result

        found = run("checkout", modules)
        self.assertEqual(found.returncode, 3, found.stdout + found.stderr)
        self.assertIn("exact-head managed DE25 kit-software build failed", found.stdout)
        self.assertNotIn("RESTORE_INCOMPLETE", found.stdout + found.stderr)
        self.assertNotIn("ModuleNotFoundError", found.stdout + found.stderr)
        self.assertEqual((found.evidence / "verdict").read_text(), "NOTSTARTED\n")  # type: ignore[attr-defined]
        recorded = (found.evidence / "out/menu-scripts.txt").read_text().strip()  # type: ignore[attr-defined]
        self.assertEqual(Path(recorded.split("=", 1)[1]), (found.root / "wt/scripts").resolve())  # type: ignore[attr-defined]
        self.assertTrue((found.evidence / "logs/kit-software-build.log").is_file())  # type: ignore[attr-defined]

        missing = run("missing", {})
        self.assertEqual(missing.returncode, 3, missing.stdout + missing.stderr)
        self.assertIn("needs scripts/de25_dreamcast_framebuffer.py", missing.stdout)
        self.assertNotIn("exact-head managed DE25 kit-software build failed", missing.stdout)
        self.assertNotIn("RESTORE_INCOMPLETE", missing.stdout + missing.stderr)
        self.assertEqual((missing.evidence / "verdict").read_text(), "NOTSTARTED\n")  # type: ignore[attr-defined]
        self.assertFalse((missing.evidence / "out/menu-scripts.txt").exists())  # type: ignore[attr-defined]
        self.assertFalse((missing.evidence / "logs/kit-software-build.log").exists())  # type: ignore[attr-defined]

        override = Path(tempfile.mkdtemp(prefix="fes-de25-helper-override-"))
        self.addCleanup(shutil.rmtree, override, True)
        (override / "de25_dreamcast_framebuffer.py").write_text(helper)
        (override / "de25_restore.py").write_text(restore)
        chosen = run("override", {}, override=override)
        self.assertEqual(chosen.returncode, 3, chosen.stdout + chosen.stderr)
        self.assertIn("exact-head managed DE25 kit-software build failed", chosen.stdout)
        self.assertNotIn("RESTORE_INCOMPLETE", chosen.stdout + chosen.stderr)
        recorded = (chosen.evidence / "out/menu-scripts.txt").read_text().strip()  # type: ignore[attr-defined]
        self.assertEqual(Path(recorded.split("=", 1)[1]), override.resolve())
        self.assertEqual((chosen.evidence / "verdict").read_text(), "NOTSTARTED\n")  # type: ignore[attr-defined]

        refused = run("override-missing", modules, override=override.parent)
        self.assertEqual(refused.returncode, 3, refused.stdout + refused.stderr)
        self.assertIn("HIL_DE25_FRAMEBUFFER_SCRIPTS has no de25_dreamcast_framebuffer.py", refused.stdout)
        self.assertNotIn("exact-head managed DE25 kit-software build failed", refused.stdout)
        self.assertNotIn("RESTORE_INCOMPLETE", refused.stdout + refused.stderr)
        self.assertEqual((refused.evidence / "verdict").read_text(), "NOTSTARTED\n")  # type: ignore[attr-defined]
        self.assertFalse((refused.evidence / "out/menu-scripts.txt").exists())  # type: ignore[attr-defined]
        self.assertFalse((refused.evidence / "logs/kit-software-build.log").exists())  # type: ignore[attr-defined]

        broken = run("broken", {}, broken_checkout=True)
        self.assertEqual(broken.returncode, 3, broken.stdout + broken.stderr)
        self.assertIn("DE25 MENU helper failed to import", broken.stdout)
        self.assertNotIn("RESTORE_INCOMPLETE", broken.stdout + broken.stderr)
        self.assertEqual((broken.evidence / "verdict").read_text(), "NOTSTARTED\n")  # type: ignore[attr-defined]
        self.assertFalse((broken.evidence / "out/menu-scripts.txt").exists())  # type: ignore[attr-defined]
        self.assertEqual(kit_status.exists(), status_before)


def _commit_checkout(path: Path, files: dict[str, str]) -> str:
    path.mkdir(parents=True)
    env = os.environ.copy()
    env.update({
        "GIT_AUTHOR_NAME": "fes-test",
        "GIT_AUTHOR_EMAIL": "fes-test@example.com",
        "GIT_COMMITTER_NAME": "fes-test",
        "GIT_COMMITTER_EMAIL": "fes-test@example.com",
    })
    subprocess.run(["git", "init", "-b", "main"], cwd=path, check=True, capture_output=True, env=env)
    for name, text in files.items():
        dest = path / name
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_text(text)
    if not files:
        (path / "README").write_text("checkout\n")
    subprocess.run(["git", "add", "."], cwd=path, check=True, capture_output=True, env=env)
    subprocess.run(
        ["git", "-c", "commit.gpgsign=false", "commit", "-m", "checkout"],
        cwd=path, check=True, capture_output=True, env=env,
    )
    head = subprocess.run(
        ["git", "rev-parse", "HEAD"], cwd=path, check=True, capture_output=True, text=True, env=env,
    )
    return head.stdout.strip()


NATIVE = "boot_id=boot-1\nkernel=6.1\nmac=02:69:84:5a:00:43\nmounts\n"
NATIVE_SHA = hashlib.sha256(NATIVE.encode()).hexdigest()
BASELINE = {
    "schema": 1, "kit_id": "de25-j8g", "serial": "TRWU8J8G", "target_id": "target", "image_sha256": "image",
    "kit_sw": "bundle", "boot_id": "boot-1", "baseline_state_sha256": NATIVE_SHA,
}
PRECHECK_MARKER = "# Check the kit against its recorded baseline"


def kit_state(*, lease: str = "free", boot_id: str = "boot-1", bundle: str = "bundle",
              native: str | None = None, core: str | None = None, image: str | None = "image") -> dict:
    if native is None and boot_id != "boot-1":
        native = NATIVE.replace("boot_id=boot-1", f"boot_id={boot_id}")
    native = NATIVE if native is None else native
    return {
        "kit": "de25-j8g", "serial": "TRWU8J8G", "target_id": "target", "boot_id": boot_id,
        "host_health": {"target": {"artifacts": {"image_sha256": image}, "software": {"active_bundle": bundle}}},
        "agent_health": {"ready": True}, "agent_status": {"state": "idle", "observed_core": core},
        "lease": {"state": lease},
        "native_readonly": native, "native_sha256": hashlib.sha256(native.encode()).hexdigest(),
    }


class De25RestoreRecheckTests(unittest.TestCase):
    """Run the real verifier against snapshot sequences a settling kit produces."""

    def run_segment(self, segment: str, before: dict, afters: list[dict]) -> tuple[subprocess.CompletedProcess[str], str, str, str]:
        with tempfile.TemporaryDirectory(prefix="fes-de25-recheck-") as temporary:
            run_dir = Path(temporary)
            for sub in ("out", "logs", "seq", "source/scripts", "source/sources/FogCast"):
                (run_dir / sub).mkdir(parents=True)
            shutil.copy(ROOT / "scripts/de25_restore.py", run_dir / "source/scripts/de25_restore.py")
            (run_dir / "baseline.json").write_text(json.dumps(BASELINE))
            (run_dir / "out/baseline-before.json").write_text(json.dumps(before))
            if afters:
                (run_dir / "out/baseline-after.json").write_text(json.dumps(afters[0]))
            for index, state in enumerate(afters[1:]):
                (run_dir / f"seq/{index:03d}.json").write_text(json.dumps(state))
            # Each snapshot takes the next queued state; the last one repeats.
            (run_dir / "snapshot.py").write_text(
                "import pathlib, shutil, sys\n"
                f"queue = sorted(pathlib.Path({str(run_dir / 'seq')!r}).glob('*.json'))\n"
                "if not queue: sys.exit(1)\n"
                "shutil.copy(queue[0], sys.argv[3])\n"
                "if len(queue) > 1: queue[0].unlink()\n"
            )
            status = run_dir / "kit-status.md"
            status.write_text("## KIT D25 IN USE (de25-j8g) — owner HILQ, PR 2246\n")
            ocr_cmd = run_dir / "menu-ocr"
            ocr_cmd.write_text('#!/bin/sh\nprintf "Home\\n\\n= FES\\n"\n')
            ocr_cmd.chmod(0o755)
            self.menu_ocr_cmd = str(ocr_cmd)
            harness = "\n".join((
                "set -euo pipefail",
                f'D={run_dir}', f'STATUS={status}', f'FES_SOURCE={run_dir}/source', f'ROOT={run_dir}',
                f'BASE={run_dir}/baseline.json', f'POLICY_DIR={ROOT / "scripts/powerboat"}',
                f'MENU_SCRIPTS={ROOT / "scripts"}', "PR=2246", "HEAD=0123456789abcdef", "API=127.0.0.1:1",
                "KIT=D25", "KIT_ID=de25-j8g", "SERIAL=TRWU8J8G",
                "BASE_SW=bundle", "SOFTWARE_CLI=(true)", "PASS=1", "RESTORE=0", "CLAIMED=1",
                "PKGS=(/tmp/test.fcore)", "PKG_SHAS=(deadbeef)",
                'fail() { printf "%s\\n" "$*" >> "$D/logs/driver.log"; }',
                'curl() { echo curl >> "$D/logs/calls.log"; }',
                'sleep() { :; }',
                'timeout() { shift 3; "$@"; }',
                segment,
                'echo "CLAIMED=$CLAIMED"',
            ))
            environment = dict(
                os.environ,
                HIL_DE25_RESTORE_RECHECK_SECS="4",
                HIL_DE25_RESTORE_RECHECK_INTERVAL="1",
                HIL_DE25_MENU_OCR_CMD=self.menu_ocr_cmd,
            )
            result = subprocess.run(["bash", "-c", harness], capture_output=True, text=True, env=environment, timeout=60)
            log = (run_dir / "logs/driver.log").read_text() if (run_dir / "logs/driver.log").exists() else ""
            verdict = (run_dir / "verdict").read_text() if (run_dir / "verdict").exists() else ""
            self.record = json.loads((run_dir / "baseline.json").read_text())
            self.backups = sorted(p.name for p in run_dir.glob("baseline.before-boot-rerecord-*.json"))
            return result, status.read_text(), log, verdict

    def epilogue(self) -> str:
        source = DRIVER.read_text()
        return source[source.index(RESTORE_MARKER):]

    def precheck(self) -> str:
        source = DRIVER.read_text()
        start = source.index(PRECHECK_MARKER)
        last = source.index("if ! before_check; then", start)
        return source[start:source.index("\nfi\n", last) + 4]

    def test_settling_lease_is_rechecked_and_released(self) -> None:
        # The SA2 and ZX81 runs: the first snapshot still saw a held lease.
        result, ledger, log, verdict = self.run_segment(
            self.epilogue(), kit_state(), [kit_state(lease="held"), kit_state(lease="held"), kit_state()])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertNotIn("RESTORE_INCOMPLETE", ledger)
        self.assertIn("restore verified on read-only re-check", log)
        self.assertEqual(verdict, "PASS\n")

    def test_lease_that_never_frees_stays_blocked_with_reason(self) -> None:
        result, ledger, log, verdict = self.run_segment(
            self.epilogue(), kit_state(), [kit_state(lease="held"), kit_state(lease="held")])
        self.assertEqual(result.returncode, 1)
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertIn("failed: after_lease_free", ledger)
        self.assertIn("repeating Stop and baseline activation once", log)
        self.assertEqual(verdict, "FAIL\n")

    def test_reboot_during_run_rerecords_boot_and_releases(self) -> None:
        # A clean Linux reboot changes only boot_id. That must not take the kit
        # out of dispatch, and the saved baseline moves to the new boot.
        result, ledger, log, verdict = self.run_segment(
            self.epilogue(), kit_state(), [kit_state(boot_id="boot-2"), kit_state()])
        self.assertEqual(result.returncode, 0, result.stderr + log)
        self.assertIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertNotIn("RESTORE_INCOMPLETE", ledger)
        self.assertNotIn("re-check ", log)
        self.assertIn("baseline boot ID re-recorded by PR 2246", ledger)
        self.assertIn("boot-1 -> boot-2", ledger)
        self.assertEqual(self.record["boot_id"], "boot-2")
        self.assertEqual(self.record["baseline_state_sha256"], kit_state(boot_id="boot-2")["native_sha256"])
        self.assertEqual(len(self.backups), 1)
        self.assertEqual(verdict, "PASS\n")

    def test_reboot_with_native_drift_stays_blocked(self) -> None:
        changed = NATIVE.replace("boot_id=boot-1", "boot_id=boot-2").replace("kernel=6.1", "kernel=6.2")
        result, ledger, log, verdict = self.run_segment(
            self.epilogue(), kit_state(), [kit_state(boot_id="boot-2", native=changed)])
        self.assertEqual(result.returncode, 1, result.stderr + log)
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertNotIn("re-check ", log)
        self.assertNotIn("re-recorded", ledger)
        self.assertEqual(self.record["boot_id"], "boot-1")
        self.assertEqual(self.backups, [])
        self.assertEqual(verdict, "FAIL\n")

    def test_reboot_alone_rerecords_boot_id_and_continues(self) -> None:
        # The 2026-12-03 12:45 case: a cold boot left the record on the old boot ID.
        result, ledger, log, verdict = self.run_segment(self.precheck(), kit_state(boot_id="boot-2"), [])
        self.assertEqual(result.returncode, 0, result.stderr + log)
        self.assertIn("CLAIMED=1", result.stdout)
        self.assertIn("baseline boot ID re-recorded by PR 2246", ledger)
        self.assertIn("boot-1 -> boot-2", ledger)
        self.assertNotIn("BASELINE_MISMATCH", ledger)
        self.assertEqual(self.record["boot_id"], "boot-2")
        self.assertEqual(self.record["baseline_state_sha256"], kit_state(boot_id="boot-2")["native_sha256"])
        self.assertEqual(len(self.backups), 1)
        self.assertEqual(verdict, "")

    def assert_blocked_without_rerecord(self, before: dict, failed: str) -> None:
        result, ledger, log, verdict = self.run_segment(self.precheck(), before, [])
        self.assertEqual(result.returncode, 3, result.stderr)
        self.assertIn("BASELINE_MISMATCH before any change", ledger)
        self.assertIn(failed, ledger)
        self.assertNotIn("re-recorded", ledger)
        self.assertNotIn("FREE (baseline verified)", ledger)
        self.assertEqual(self.record["boot_id"], "boot-1")
        self.assertEqual(self.backups, [])
        self.assertEqual(verdict, "NOTSTARTED\n")

    def test_reboot_with_changed_native_state_blocks(self) -> None:
        changed = NATIVE.replace("boot_id=boot-1", "boot_id=boot-2").replace("kernel=6.1", "kernel=6.2")
        self.assert_blocked_without_rerecord(kit_state(boot_id="boot-2", native=changed), "before_boot_id")

    def test_reboot_with_other_bundle_blocks(self) -> None:
        self.assert_blocked_without_rerecord(kit_state(boot_id="boot-2", bundle="other"), "before_bundle")

    def test_reboot_with_unreported_image_and_no_receipt_blocks(self) -> None:
        self.assert_blocked_without_rerecord(kit_state(boot_id="boot-2", image=None), "before_image")

    def test_reboot_with_lease_held_blocks(self) -> None:
        self.assert_blocked_without_rerecord(kit_state(boot_id="boot-2", lease="held"), "before_lease_free")

    def test_reboot_with_a_core_running_blocks(self) -> None:
        self.assert_blocked_without_rerecord(kit_state(boot_id="boot-2", core="fes.zx81"),
                                             "kit is not idle at the MENU")

    def test_boot_line_disagreeing_with_snapshot_blocks(self) -> None:
        self.assert_blocked_without_rerecord(kit_state(boot_id="boot-2", native=NATIVE), "before_boot_id")

    def test_matching_kit_passes_precheck(self) -> None:
        result, ledger, log, verdict = self.run_segment(self.precheck(), kit_state(), [])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("CLAIMED=1", result.stdout)
        self.assertNotIn("BASELINE_MISMATCH", ledger)

    def test_pool_held_claim_accepts_matching_parent_claim_and_rejects_mismatch(self) -> None:
        source = DRIVER.read_text()
        start = source.index('if [ "${DE25_POOL_HELD:-0}" = 1 ]; then')
        end = source.index('\npython3 - "$BASE"', start)
        claim_block = source[start:end]
        ok_env = kit_state()
        with mock.patch.dict(os.environ, {"DE25_POOL_HELD": "1", "DE25_SERIAL": "TRWU8J8G"}):
            result, _, _, verdict = self.run_segment(
                'printf "## KIT D25 IN USE (TRWU8J8G) — owner de25-pool-run\\n" > "$STATUS"\n' + claim_block,
                ok_env, [],
            )
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        self.assertEqual(verdict, "")

        with mock.patch.dict(os.environ, {"DE25_POOL_HELD": "1", "DE25_SERIAL": "TRWU8CBL"}):
            result, _, _, verdict = self.run_segment(claim_block, ok_env, [])
        self.assertEqual(result.returncode, 3)
        self.assertIn("DE25_POOL_HELD serial mismatch", result.stdout)
        self.assertEqual(verdict, "NOTSTARTED\n")


if __name__ == "__main__":
    unittest.main()
