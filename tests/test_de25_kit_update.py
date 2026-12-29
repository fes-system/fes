from __future__ import annotations

from contextlib import redirect_stderr, redirect_stdout
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch


ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts/powerboat"))

import de25_kit_update as update  # noqa: E402
import de25_pool as pool  # noqa: E402

TARGET = "376d5779-20bc-472d-aa51-a918d0aec229"
OLD, NEW = "a" * 64, "b" * 64
IMAGE = "c" * 64
MAC = "02:63:08:25:44:61"
FREE = "## KIT D25 FREE (baseline verified) — test.\n"

# A kit whose state is the file "kit.json", as kssh and fes-software see it.
KSSH = f"""#!{sys.executable}
import json, sys
kit = json.load(open("@ROOT@/kit.json"))
command = sys.argv[2]
if command.startswith("grep '^token'"):
    print("t" * 40)
elif command.startswith('[ "$(cat /sys/class/net/eth0/address)"'):  # the pool, about a joined kit
    print('{{"enabled":true,"hold":false}}')
elif command.startswith("touch "):
    if kit["down"]:
        sys.exit(255)
    open("@ROOT@/marked", "w").write(command.split()[1])
elif "@@%s" in command:
    if kit["down"]:
        sys.exit(255)
    native = f"boot_id={{kit['boot']}}\\n\\nkernel={{kit['kernel']}}\\n\\nmac={MAC}\\n\\nmounts\\n/dev/root / ext4 ro 0 0\\n"
    parts = {{
        "machine": "aarch64\\n", "dev_mode": '{{"enabled":true}}', "target_id": "",
        "kit_sw": kit["current"] + "\\n",
        "health": json.dumps({{"target_id": "{TARGET}", "ready": True, "boot_id": kit["boot"],
                              "artifacts": {{"image_sha256": "{IMAGE}"}}}}),
        "status": '{{"state":"idle"}}', "lease": '{{"state":"free"}}', "native": native,
        "address": "2: eth0    inet 192.168.10.13/24 brd 192.168.10.255 scope global eth0\\n", "menu": "up\\n",
        "software": json.dumps({{"selected": kit["selected"]}}),
    }}
    print("".join(f"\\n@@{{key}}\\n{{value}}" for key, value in parts.items()), end="")
"""
GO = f"""#!{sys.executable}
import json, sys, tomllib
path = "@ROOT@/kit.json"
kit = json.load(open(path))
words = sys.argv[1:]
config = tomllib.load(open(words[words.index("--config") + 1], "rb"))
if not (config["request_timeout_seconds"] > 0 and config["upload_timeout_seconds"] > 0):
    sys.exit("LoadConfig refuses a configuration without them")
kit["calls"].append(words[words.index("--action") + 1])
if "activate" in words:
    bundle = words[words.index("--candidate") + 1]
    if bundle not in kit["broken"]:
        kit["current"] = kit["selected"] = bundle
    if bundle == "{NEW}":
        kit.update(kit["on_new"])
json.dump(kit, open(path, "w"))
"""


class KitUpdateTest(unittest.TestCase):
    def setUp(self) -> None:
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        for name in ("status", "locks", "baselines", "bin", "releases", "runs", "fes/sources/FogCast"):
            (self.root / name).mkdir(parents=True)
        for path, text in ((self.root / "kssh", KSSH), (self.root / "bin/go", GO)):
            path.write_text(text.replace("@ROOT@", str(self.root)))
            path.chmod(0o755)
        environ = patch.dict(os.environ, {
            "DE25_KIT_STATUS_DIR": str(self.root / "status"), "DE25_LOCKS_DIR": str(self.root / "locks"),
            "DE25_BASELINES_DIR": str(self.root / "baselines"), "DE25_KSSH": str(self.root / "kssh"),
            "DE25_CONDITIONS_DIR": str(self.root / "conditions"), "DE25_QUEUE_DIR": str(self.root / "queue"),
            "DE25_KIT_UPDATE_DIR": str(self.root), "PATH": f"{self.root}/bin:{os.environ['PATH']}"})
        environ.start()
        self.addCleanup(environ.stop)
        for name, value in (("ROOT", self.root), ("SETTLE_SECONDS", 0.5), ("POLL_SECONDS", 0.05)):
            change = patch.object(update, name, value)
            change.start()
            self.addCleanup(change.stop)
        self.status = self.root / "status/de25-TRWU8CBL-STATUS.md"
        self.status.write_text(FREE)
        self.record_file = self.root / "baselines/current-restore-de25-TRWU8CBL.json"
        self.kit(boot="boot-1")
        native = f"boot_id=boot-1\n\nkernel=6.12\n\nmac={MAC}\n\nmounts\n/dev/root / ext4 ro 0 0\n"
        self.record_file.write_text(json.dumps({
            "schema": 1, "kit_id": "de25-cbl", "serial": "TRWU8CBL", "target_id": TARGET, "image_sha256": IMAGE,
            "kit_sw": OLD, "kit_sw_source_commit": "1" * 40, "boot_id": "boot-1",
            "baseline_state_sha256": hashlib.sha256(native.encode()).hexdigest(), "kept": "yes"}))
        self.release("2" * 40, NEW)

    def kit(self, **changes) -> dict:
        path = self.root / "kit.json"
        kit = json.loads(path.read_text()) if path.exists() else {
            "current": OLD, "selected": OLD, "kernel": "6.12", "down": False, "broken": [], "on_new": {}, "calls": []}
        kit.update(changes)
        path.write_text(json.dumps(kit))
        return kit

    def release(self, commit: str, bundle: str) -> Path:
        path = self.root / "releases" / commit
        path.mkdir()
        (path / "release.json").write_text(json.dumps({
            "commit": commit, "id": bundle, "bundle": str(path / "bundle.tar"), "tested_at_utc": commit}))
        return path

    def record(self) -> dict:
        return json.loads(self.record_file.read_text())

    def switch(self) -> tuple[int, str]:
        """The switch as the pool runs it: its exit code and the kit's last ledger heading."""
        run_dir = self.root / "runs/one"
        code = (f"import sys; sys.path.insert(0, {str(ROOT / 'scripts/powerboat')!r}); import de25_kit_update as u; "
                "u.SETTLE_SECONDS, u.POLL_SECONDS = 0.5, 0.05; from pathlib import Path; "
                f"sys.exit(u.switch(Path({str(self.root / 'releases' / ('2' * 40))!r}), Path({str(run_dir)!r})))")
        with patch.dict(os.environ, {"DE25_RUN_DIR": str(run_dir)}), redirect_stdout(io.StringIO()):
            status = pool.run_job(False, [sys.executable, "-c", code], wait=True, wait_timeout=5)
        return status, pool._last_heading(self.status)

    def test_a_kit_moves_to_the_release_and_its_record_follows(self) -> None:
        status, heading = self.switch()
        self.assertEqual(status, 0)
        self.assertIn("KIT D25 FREE", heading)
        record = self.record()
        self.assertEqual((record["kit_sw"], record["kit_sw_previous"], record["kit_sw_source_commit"], record["kept"]),
                         (NEW, OLD, "2" * 40, "yes"))
        self.assertEqual(json.loads(Path(record["parent_baseline"]).read_text())["kit_sw"], OLD)
        self.assertEqual(self.kit()["calls"], ["install", "activate"])
        # The path that Tenfoot looks at.
        source = (ROOT / "sources/FogCast/internal/kitdev/kitdev.go").read_text()
        self.assertIn(f'poolUpdatesPath = "{(self.root / "marked").read_text()}"', source)
        for path in self.root.rglob("*"):
            if path.is_file() and path.name not in ("kssh", "go"):
                self.assertNotIn("t" * 40, path.read_text(errors="replace"))

    def test_a_restarted_kit_is_updated_and_the_new_boot_recorded(self) -> None:
        self.kit(boot="boot-2")
        self.assertEqual(self.switch()[0], 0)
        self.assertEqual(self.record()["boot_id"], "boot-2")

    def test_a_kit_off_its_record_is_not_touched(self) -> None:
        self.kit(kernel="6.13")
        status, heading = self.switch()
        self.assertEqual(status, 3)
        self.assertIn("KIT D25 FREE", heading)
        self.assertEqual((self.kit()["calls"], self.record()["kit_sw"]), ([], OLD))

    def test_a_kit_that_updated_itself_is_taken_back_into_line(self) -> None:
        for bundle, calls in (("d" * 64, ["install", "activate"]), (NEW, [])):
            with self.subTest(bundle[0]):
                self.record_file.write_text(json.dumps({**self.record(), "kit_sw": OLD}))
                self.kit(current=bundle, selected=bundle, calls=[])
                self.assertEqual(self.switch()[0], 0)
                self.assertEqual((self.kit()["calls"], self.kit()["current"], self.record()["kit_sw"]),
                                 (calls, NEW, NEW))

    def test_a_kit_that_updated_itself_goes_back_to_its_recorded_bundle(self) -> None:
        self.kit(current="d" * 64, selected="d" * 64, broken=[NEW])
        status, heading = self.switch()
        self.assertEqual(status, 1)
        self.assertIn("KIT D25 FREE", heading)
        self.assertEqual((self.kit()["current"], self.record()["kit_sw"]), (OLD, OLD))

    def test_a_switch_that_is_not_finished_is_left_alone(self) -> None:
        self.kit(selected="d" * 64)
        self.assertEqual(self.switch()[0], 3)
        self.assertEqual((self.kit()["calls"], self.record()["kit_sw"]), ([], OLD))

    def test_software_that_does_not_start_leaves_the_recorded_bundle(self) -> None:
        self.kit(broken=[NEW])
        status, heading = self.switch()
        self.assertEqual(status, 1)
        self.assertIn("KIT D25 FREE", heading)
        self.assertEqual((self.kit()["current"], self.record()["kit_sw"]), (OLD, OLD))

    def test_a_kit_that_changed_more_than_its_software_goes_back(self) -> None:
        self.kit(on_new={"kernel": "6.13"})
        status, heading = self.switch()
        self.assertEqual(status, 1)
        self.assertEqual((self.kit()["current"], self.record()["kit_sw"]), (OLD, OLD))
        self.assertIn("RESTORE_INCOMPLETE", heading)

    def test_a_kit_that_stops_answering_needs_a_recovery(self) -> None:
        self.kit(on_new={"down": True})
        status, heading = self.switch()
        self.assertEqual(status, 1)
        self.assertIn("RESTORE_INCOMPLETE", heading)
        self.assertEqual(self.record()["kit_sw"], OLD)

    def test_a_pass_tests_main_once_and_then_moves_the_listed_kits(self) -> None:
        source = self.root / "source"
        for command in (["init", "-q", "-b", "main", source], ["-C", source, "commit", "-q", "--allow-empty", "-m", "a"],
                        ["clone", "-q", source, self.root / "fes2"]):
            subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@t", *command], check=True)
        (self.root / "fes/sources/FogCast").rmdir()
        (self.root / "fes/sources").rmdir()
        (self.root / "fes").rmdir()
        (self.root / "fes2").rename(self.root / "fes")
        head = update.git("rev-parse", "HEAD")
        (self.root / "test-core").mkdir()
        (self.root / "test-core/commit").write_text("3" * 40 + "\n")
        (self.root / "kits").write_text("CBL  # by the window\n")
        verdict, jobs = "FAIL", []

        def job(run_dir, options, command, timeout):
            jobs.append(options)
            if "--kit" in options:
                self.record_file.write_text(json.dumps({**self.record(), "kit_sw": NEW, "kit_sw_source_commit": head}))
                return 0
            self.assertEqual(os.environ["FES_NIGHTLY_SOFTWARE_HEAD"], head)
            self.assertEqual(os.environ["DE25_CAPTURE_MODE"], "network")
            if verdict is None:  # no turn
                return 124
            (run_dir / "kit-software").mkdir(parents=True)
            (run_dir / "kit-software/bundle.tar").write_text("bundle")
            (run_dir / "kit-software/receipt.json").write_text(json.dumps(
                {"source_commit": head, "board": "de25-nano", "bundle": {"id": NEW}}))
            (run_dir / "verdict").write_text(verdict + "\n")
            return 0

        with patch.object(update, "pool_job", job), patch.object(update, "report") as report, \
                patch.object(update, "MIN_FREE_BYTES", 0), redirect_stdout(io.StringIO()), \
                redirect_stderr(io.StringIO()):
            verdict = None
            self.assertEqual(update.run(), 0)
            report.assert_not_called()
            verdict = "FAIL"
            self.assertEqual(update.run(), 1)
            self.assertEqual(update.run(), 1)  # the same commit is not tested again
            self.assertEqual(len(jobs), 2)
            self.assertIn("already failed", report.call_args.args[0][0])
            (self.root / "failed-commit").unlink()
            verdict = "PASS"
            for path in (self.root / "runs").iterdir():
                path.rename(self.root / f"moved-{path.name}")
            self.assertEqual(update.run(), 0)
            report.assert_called_with([])
            self.assertEqual(jobs[-1], ["--needs-video", "no", "--kit", "CBL"])
            self.assertEqual((self.root / "releases" / head / "bundle.tar").read_text(), "bundle")
            self.assertFalse(list((self.root / "runs").glob("*/kit-software")))
            self.assertFalse((self.root / "releases" / ("2" * 40)).exists() and self.record()["kit_sw"] != NEW)
            count = len(jobs)
            self.assertEqual(update.run(), 0)
            self.assertEqual(len(jobs), count)

    def test_the_test_never_gets_a_kit_that_joined_by_itself(self) -> None:
        (self.root / "status/joined-de25-NET254461-STATUS.md").write_text(FREE)
        (self.root / "baselines/current-restore-de25-NET254461.json").write_text(json.dumps(
            {"serial": "NET254461", "joined": {"mac": MAC}}))
        self.assertEqual(pool.discover_boards()["NET254461"]["short"], "461")
        command = [sys.executable, "-c", "import os; print('ran on', os.environ['DE25_SERIAL'])"]
        with patch.object(update, "QUEUE_SECONDS", 2):
            self.assertEqual(update.pool_job(self.root / "runs/a", ["--needs-video", "network"], command, 30), 0)
            self.status.write_text("## KIT D25 IN USE — another job.\n")
            self.assertNotEqual(update.pool_job(self.root / "runs/b", ["--needs-video", "network"], command, 30), 0)
        self.assertIn("ran on TRWU8CBL", (self.root / "runs/a.log").read_text())
        self.assertNotIn("ran on", (self.root / "runs/b.log").read_text().replace("print('ran on'", ""))

    def test_documents_and_tests_do_not_make_a_kit_late(self) -> None:
        fes = self.root / "fes"
        git = ["git", "-C", str(fes), "-c", "user.name=t", "-c", "user.email=t@t"]
        subprocess.run([*git, "init", "-q"], check=True)

        def commit(name: str) -> str:
            (fes / name).parent.mkdir(parents=True, exist_ok=True)
            (fes / name).write_text(name)
            subprocess.run([*git, "add", "-A"], check=True)
            subprocess.run([*git, "commit", "-qm", name], check=True)
            return update.git("rev-parse", "HEAD")

        base = commit("a.py")
        self.record_file.write_text(json.dumps({**self.record(), "kit_sw_source_commit": base}))
        kits = {"CBL": {"restore_baseline": self.record_file}}
        for name in ("docs/a", "tests/a.py", "sources/x/README.md", ".github/a"):
            self.assertEqual(update.behind(kits, commit(name)), [], name)
        self.assertEqual(update.behind(kits, commit("scripts/pc386_native_capture_reader.c")), ["CBL"])

    def test_only_kits_in_the_list_are_known_and_a_wrong_name_stops(self) -> None:
        (self.root / "kits").write_text("CBL\n")
        self.assertEqual(list(update.listed_kits()), ["CBL"])
        (self.root / "kits").write_text("CBL\n461\n")
        with self.assertRaisesRegex(update.Failed, "461"):
            update.listed_kits()

    def test_prune_keeps_what_a_record_names(self) -> None:
        self.release("4" * 40, OLD)
        self.release("5" * 40, "d" * 64)
        self.release("6" * 40, "e" * 64)
        runs = self.root / "runs"
        for name in ("old", "new", "evidence", "ledger"):
            (runs / name).mkdir()
            (runs / f"{name}.log").touch()
            if name != "new":
                os.utime(runs / name, (0, 0))
                os.utime(runs / f"{name}.log", (0, 0))
        self.record_file.write_text(json.dumps({**self.record(), "verified_restore_evidence": str(runs / "evidence")}))
        self.status.write_text(FREE + f"Evidence {runs / 'ledger'}\n")
        with redirect_stdout(io.StringIO()):
            update.prune()
        self.assertEqual(sorted(path.name for path in runs.iterdir()),
                         ["evidence", "evidence.log", "ledger", "ledger.log", "new", "new.log"])
        self.assertEqual(sorted(path.name[0] for path in (self.root / "releases").iterdir()), ["4", "6"])


if __name__ == "__main__":
    unittest.main()
