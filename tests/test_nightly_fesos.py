"""Tests for nightly DE25 FesOS qualification and catalog history admission."""
from __future__ import annotations

import fcntl
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
SCRIPTS = ROOT / "scripts"
POWERBOAT = SCRIPTS / "powerboat"


def load_module(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


nf = load_module("nightly_fesos", POWERBOAT / "nightly-fesos.py")


def _good_verdict(head: str, image_sha: str) -> dict:
    return {
        "kind": "de25_pool restore receipt",
        "repo": "fes-system/fes",
        "head": head,
        "dirty": False,
        "kit": "J8G",
        "serial": "TRWU8J8G",
        "kit_id": "de25-j8g",
        "started_at": "2026-12-27T01:00:00+02:00",
        "finished_at": "2026-12-27T01:04:00+02:00",
        "verdict": "PASS",
        "restore_verified": True,
        "images": {"u-boot.itb": image_sha},
        "score": {
            "passed": True,
            "contract5": {
                "all_passed": True,
                "surfaces": {name: {"passed": True} for name in nf.CONTRACT5_SURFACES},
            },
        },
    }


def _git_init_repo(repo: Path) -> tuple[str, str]:
    """Create a tiny git repo with two commits; return (first_sha, second_sha)."""
    env = dict(
        os.environ,
        GIT_AUTHOR_NAME="Test",
        GIT_AUTHOR_EMAIL="test@example.com",
        GIT_COMMITTER_NAME="Test",
        GIT_COMMITTER_EMAIL="test@example.com",
    )
    repo.mkdir(parents=True)
    subprocess.run(["git", "init", "-q", "-b", "main"], cwd=repo, check=True)
    (repo / "platform/embedded/fesos").mkdir(parents=True)
    (repo / "platform/embedded/fesos/main.go").write_text("package main\n")
    subprocess.run(["git", "add", "."], cwd=repo, check=True)
    subprocess.run(["git", "commit", "-q", "-m", "initial"], cwd=repo, env=env, check=True)
    first = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=repo, text=True).strip()

    (repo / "README.md").write_text("docs only\n")
    subprocess.run(["git", "add", "."], cwd=repo, check=True)
    subprocess.run(["git", "commit", "-q", "-m", "docs"], cwd=repo, env=env, check=True)
    second = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=repo, text=True).strip()
    return first, second


def _add_commit(repo: Path, relpath: str, content: str, msg: str) -> str:
    env = dict(
        os.environ,
        GIT_AUTHOR_NAME="Test",
        GIT_AUTHOR_EMAIL="test@example.com",
        GIT_COMMITTER_NAME="Test",
        GIT_COMMITTER_EMAIL="test@example.com",
    )
    target = repo / relpath
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(content)
    subprocess.run(["git", "add", relpath], cwd=repo, check=True)
    subprocess.run(["git", "commit", "-q", "-m", msg], cwd=repo, env=env, check=True)
    return subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=repo, text=True).strip()


class NightlyFesosTests(unittest.TestCase):
    def test_is_fesos_trigger(self) -> None:
        self.assertTrue(nf.is_fesos_trigger("platform/embedded/fesos/ext4/expand.go", ROOT))
        self.assertTrue(nf.is_fesos_trigger("platform/embedded/entry/entry.S", ROOT))
        self.assertFalse(nf.is_fesos_trigger("platform/embedded/fesos/ext4/expand_test.go", ROOT))
        self.assertFalse(nf.is_fesos_trigger("platform/embedded/fesos/README.md", ROOT))
        self.assertFalse(nf.is_fesos_trigger("docs/fesos-guide.md", ROOT))
        self.assertFalse(nf.is_fesos_trigger("sources/misteross/cores/fes-nes/rtl/nes.sv", ROOT))
        # Go package imported by fogcast-embedded-host / FesOS
        self.assertTrue(nf.is_fesos_trigger("sources/FogCast/corecatalog/osimage.go", ROOT))
        # Expansion module dependency from affected.fesos_input()
        self.assertTrue(nf.is_fesos_trigger("sources/misteross/expansion/expansion.go", ROOT))

    def test_admit_to_history_uses_configured_repo_when_installed_standalone(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            history = root / "history"
            data = b"fit-standalone"
            sha = hashlib.sha256(data).hexdigest()
            payload = root / "UPLOAD.BIN"
            payload.write_bytes(data)
            desc = root / "desc.json"
            desc.write_text(json.dumps({
                "format": "fes.os-image",
                "format_version": "1.0",
                "platform": "de25-nano.fesos",
                "board": "de25-nano",
                "os": "fesos",
                "version": "0.2.0-nightly-11111111",
                "fes_revision": "1" * 40,
                "payload": {"kind": "dualboot-fit", "url": "", "sha256": sha, "size": len(data)},
                "requires": {"dualboot_abi": "fes-dualboot-v1"},
            }))
            ev = root / "ev.json"
            ev.write_text(json.dumps({
                "result": "PASS",
                "platform": "de25-nano.fesos",
                "image_sha256": sha,
            }))
            with mock.patch.object(nf, "ROOT", Path("/no/such/install-root")):
                res = nf.admit_to_history(desc, payload, ev, history, repo=ROOT)
            self.assertTrue(res["added"])
            self.assertEqual(res["platform"], "de25-nano.fesos")

    def test_ensure_owner(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            work = Path(tmp) / "work"
            nf.ensure_owner(work)
            self.assertTrue((work / "OWNER").read_text().startswith("owner: nightly-fesos / FES /"))
            # Re-check succeeds when owned
            nf.ensure_owner(work)

            foreign = Path(tmp) / "foreign"
            foreign.mkdir()
            with self.assertRaisesRegex(RuntimeError, "not owned"):
                nf.ensure_owner(foreign)
            (foreign / "OWNER").write_text("owner: someone-else\n")
            with self.assertRaisesRegex(RuntimeError, "not owned"):
                nf.ensure_owner(foreign)

    def test_plan_qualification_history_and_latch(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            repo = root / "repo"
            history = root / "history"
            work = root / "work"
            first, second = _git_init_repo(repo)

            # Empty history -> qualify
            plan = nf.plan_qualification(repo, history, work, head=first, fetch=False)
            self.assertEqual(plan["action"], "qualify")
            self.assertEqual(plan["version"], f"0.2.0-nightly-{first[:8]}")

            # Same head in history -> skip
            entries_dir = history / "os-images"
            entries_dir.mkdir(parents=True)
            entries_file = entries_dir / "entries.json"
            entries_file.write_text(json.dumps([{
                "platform": "de25-nano.fesos",
                "version": f"0.2.0-nightly-{first[:8]}",
                "fes_revision": first,
                "image_sha256": "a" * 64,
                "published_at": "2026-12-27T00:00:00Z",
            }]))
            self.assertEqual(nf.plan_qualification(repo, history, work, head=first, fetch=False)["action"], "skip")

            # Docs-only commit since last qualified -> skip (unless --force)
            self.assertEqual(nf.plan_qualification(repo, history, work, head=second, fetch=False)["action"], "skip")
            self.assertEqual(nf.plan_qualification(repo, history, work, head=second, fetch=False, force=True)["action"], "qualify")

            # FesOS commit -> qualify
            third = _add_commit(repo, "platform/embedded/fesos/main.go", "package main // v2\n", "fesos")
            plan = nf.plan_qualification(repo, history, work, head=third, fetch=False)
            self.assertEqual(plan["action"], "qualify")
            self.assertEqual(plan["changed_paths"], ["platform/embedded/fesos/main.go"])

            # Latched after 2 failures -> skip (unless --force)
            nf.save_state(work, {"failed_head": third, "failed_count": 2})
            self.assertEqual(nf.plan_qualification(repo, history, work, head=third, fetch=False)["action"], "skip")
            self.assertEqual(nf.plan_qualification(repo, history, work, head=third, fetch=False, force=True)["action"], "qualify")

    def test_validate_fesos_verdict_strict(self) -> None:
        head = "1" * 40
        sha = "2" * 64
        with tempfile.TemporaryDirectory() as tmp:
            vpath = Path(tmp) / "verdict.json"
            good = _good_verdict(head, sha)
            vpath.write_text(json.dumps(good))
            self.assertEqual(nf.validate_fesos_verdict(vpath, head, sha)["kit"], "J8G")

            cases = [
                ("dirty", lambda d: d.__setitem__("dirty", True)),
                ("restore", lambda d: d.__setitem__("restore_verified", False)),
                ("head", lambda d: d.__setitem__("head", "9" * 40)),
                ("image", lambda d: d["images"].__setitem__("u-boot.itb", "9" * 64)),
                ("verdict", lambda d: d.__setitem__("verdict", "FAIL")),
                ("c5_all", lambda d: d["score"]["contract5"].__setitem__("all_passed", False)),
                ("c5_one", lambda d: d["score"]["contract5"]["surfaces"]["kick_watchdog"].__setitem__("passed", False)),
            ]
            for label, mutate in cases:
                with self.subTest(case=label):
                    bad = json.loads(json.dumps(good))
                    mutate(bad)
                    vpath.write_text(json.dumps(bad))
                    with self.assertRaises(ValueError):
                        nf.validate_fesos_verdict(vpath, head, sha)

    def test_run_qualification_end_to_end_and_failure_states(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            repo = root / "repo"
            history = root / "history"
            work = root / "work"
            lock = root / "locks/nightly-fesos.lock"
            first, _ = _git_init_repo(repo)
            (repo / "sources/FogCast").mkdir(parents=True)

            # Lock contention -> AUTO_WAIT
            lock.parent.mkdir(parents=True)
            with lock.open("a+") as held:
                fcntl.flock(held, fcntl.LOCK_EX | fcntl.LOCK_NB)
                rc, res = nf.run_qualification(repo, history, work, lock, head=first, fetch=False)
                self.assertEqual((rc, res["status"]), (0, "AUTO_WAIT"))

            fake_scripts = root / "bin"
            fake_scripts.mkdir()
            payload_bytes = b"fake-dualboot-fit-image"
            payload_sha = hashlib.sha256(payload_bytes).hexdigest()
            pool_args_log = root / "pool-args.json"

            # Stub build-de25-fesos.sh
            (fake_scripts / "build-de25-fesos.sh").write_text(
                "#!/bin/bash\n"
                "set -euo pipefail\n"
                'D="$HILQ_HOME/builds/$1-${2:0:8}"\n'
                'mkdir -p "$D/tmp" "$D/logs"\n'
                'printf "owner: hilq / FES / test\\n" > "$D/OWNER"\n'
                f'python3 - "$D" "$2" <<\'PY\'\n'
                f'import hashlib, json, pathlib, sys\n'
                f'd, h = pathlib.Path(sys.argv[1]), sys.argv[2]\n'
                f'data = {payload_bytes!r}\n'
                f'sha = hashlib.sha256(data).hexdigest()\n'
                f'(d / "UPLOAD.BIN").write_bytes(data)\n'
                f'(d / "fesos-build.json").write_text(json.dumps({{"head": h, "sha256": sha, "bytes": len(data)}}))\n'
                f'(d / "build.result").write_text(f"DONE artifact={{d}}/UPLOAD.BIN sha256={{sha}}\\n")\n'
                'PY\n'
            )
            # Stub de25_pool.py
            (fake_scripts / "de25_pool.py").write_text(
                "import json, os, pathlib, sys\n"
                f"pathlib.Path({str(pool_args_log)!r}).write_text(json.dumps(sys.argv[1:]))\n"
                "mode = os.environ.get('STUB_MODE', 'pass')\n"
                "rdir = pathlib.Path(os.environ['DE25_RUN_DIR'])\n"
                "rdir.mkdir(parents=True, exist_ok=True)\n"
                "if mode == 'notstarted':\n"
                "    (rdir / 'verdict').write_text('NOTSTARTED\\n')\n"
                "    sys.exit(3)\n"
                "if mode == 'fail':\n"
                "    (rdir / 'verdict').write_text('FAIL\\n')\n"
                "    sys.exit(1)\n"
                f"verdict = json.loads({json.dumps(_good_verdict(first, payload_sha))!r})\n"
                "(rdir / 'verdict').write_text('PASS\\n')\n"
                "(rdir / 'verdict.json').write_text(json.dumps(verdict))\n"
            )
            (fake_scripts / "hil-de25-fesos.sh").write_text("#!/bin/bash\nexit 0\n")
            (fake_scripts / "verify_fesos_2b.py").write_text("#!/usr/bin/env python3\n")
            publisher = fake_scripts / "fake-publish"
            publisher.write_text(
                "#!/usr/bin/env python3\n"
                "import hashlib, json, pathlib, sys\n"
                "args = sys.argv[1:]\n"
                "fit = pathlib.Path(args[args.index('--fesos-fit') + 1])\n"
                "ver = args[args.index('--version') + 1]\n"
                "rev = args[args.index('--fes-revision') + 1]\n"
                "out = pathlib.Path(args[args.index('--output') + 1])\n"
                "data = fit.read_bytes()\n"
                "desc = {\n"
                "  'format': 'fes.os-image', 'format_version': '1.0',\n"
                "  'platform': 'de25-nano.fesos', 'board': 'de25-nano', 'os': 'fesos',\n"
                "  'version': ver, 'fes_revision': rev,\n"
                "  'payload': {'kind': 'dualboot-fit', 'url': '', 'sha256': hashlib.sha256(data).hexdigest(), 'size': len(data)},\n"
                "  'requires': {'dualboot_abi': 'v1'},\n"
                "}\n"
                "out.write_text(json.dumps(desc))\n"
            )
            publisher.chmod(0o755)

            with mock.patch.object(nf, "SIBLING_DIR", fake_scripts), \
                    mock.patch.object(nf.shutil, "disk_usage", return_value=shutil._ntuple_diskusage(100 << 30, 10 << 30, 90 << 30)):
                # NOTSTARTED does not latch failure and does not admit
                with mock.patch.dict(os.environ, {"STUB_MODE": "notstarted"}):
                    rc, res = nf.run_qualification(repo, history, work, lock, head=first, fetch=False, publisher_bin=str(publisher))
                self.assertEqual((rc, res["status"]), (3, "NOTSTARTED"))
                self.assertFalse((history / "os-images/entries.json").exists())
                self.assertEqual(nf.load_state(work).get("failed_count", 0), 0)

                # Two FAILs latch the head
                with mock.patch.dict(os.environ, {"STUB_MODE": "fail"}):
                    rc1, res1 = nf.run_qualification(repo, history, work, lock, head=first, fetch=False, publisher_bin=str(publisher))
                    rc2, res2 = nf.run_qualification(repo, history, work, lock, head=first, fetch=False, publisher_bin=str(publisher))
                self.assertEqual((rc1, res1["failed_count"]), (1, 1))
                self.assertEqual((rc2, res2["failed_count"]), (1, 2))
                rc3, res3 = nf.run_qualification(repo, history, work, lock, head=first, fetch=False, publisher_bin=str(publisher))
                self.assertEqual((rc3, res3["status"]), (0, "SKIP"))

                # Force PASS admits via real nightly_catalog.add_os_image and cleans UPLOAD.BIN
                with mock.patch.dict(os.environ, {"STUB_MODE": "pass"}):
                    rc, res = nf.run_qualification(
                        repo, history, work, lock, head=first, fetch=False, force=True, publisher_bin=str(publisher),
                    )
                self.assertEqual((rc, res["status"]), (0, "PASS"))
                pool_args = json.loads(pool_args_log.read_text())
                self.assertIn("--needs-serial", pool_args)
                self.assertEqual(pool_args[pool_args.index("--needs-video") + 1], "no")
                self.assertNotIn("--kit", pool_args)

                entries = json.loads((history / "os-images/entries.json").read_text())
                self.assertEqual(len(entries), 1)
                self.assertEqual(entries[0]["platform"], "de25-nano.fesos")
                self.assertEqual(entries[0]["image_sha256"], payload_sha)
                self.assertEqual(entries[0]["fes_revision"], first)
                self.assertTrue((history / "os-images" / f"{payload_sha}.itb").is_file())
                # Build UPLOAD.BIN was cleaned up after admission
                self.assertFalse((work / f"hilq/builds/nightly-{first[:8]}/UPLOAD.BIN").exists())

    def test_claimed_dispatches_kit_and_env(self) -> None:
        for serial, expected_kit in (("TRWU8J8G", "D25"), ("TRWU8CBL", "CBL")):
            with self.subTest(serial=serial), mock.patch.dict(os.environ, {"DE25_SERIAL": serial}), \
                    mock.patch.object(nf.subprocess, "run") as run_mock:
                run_mock.return_value.returncode = 0
                rc = nf.main(["--claimed", "/bin/hil.sh", "/bin/verify.py", "nightly", "a" * 40, "/b", "/r"])
                self.assertEqual(rc, 0)
                cmd = run_mock.call_args.args[0]
                env = run_mock.call_args.kwargs["env"]
                self.assertEqual(cmd, ["bash", "/bin/hil.sh", expected_kit, "nightly", "a" * 40, "/b", "/r"])
                self.assertEqual(env["DE25_RUN_DIR"], "/r")
                self.assertEqual(env["FESOS_VERIFY_PY"], "/bin/verify.py")

    def test_default_repo_respects_fes_repo_and_fallback(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            fake_repo = Path(tmp) / "repo"
            (fake_repo / "scripts").mkdir(parents=True)
            (fake_repo / "scripts/nightly_catalog.py").write_text("# stub\n", encoding="utf-8")
            with mock.patch.dict(os.environ, {"FES_REPO": str(fake_repo)}):
                self.assertEqual(nf._default_repo(), fake_repo)
            with mock.patch.dict(os.environ, {"FES_REPO": str(Path(tmp) / "missing")}):
                resolved = nf._default_repo()
                self.assertIn(resolved, (Path("/home/deano/fes-system-main"), Path("/home/deano/fes")))


if __name__ == "__main__":
    unittest.main()
