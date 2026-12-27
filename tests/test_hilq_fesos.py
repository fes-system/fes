"""Tests for automated DE25 FesOS (de25-fesos) classification, routing, and runner scripts."""
from __future__ import annotations

import hashlib
import importlib.util
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import types
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
SCRIPTS = ROOT / "scripts/powerboat"
J8G, CBL, JOINED = "TRWU8J8G", "TRWU8CBL", "NET254461"
HEAD = "a" * 40


def load(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def load_hilq(home: str):
    stubs = {
        "hil_paths": types.SimpleNamespace(
            software_path=lambda p: p.startswith(("sources/FogCast/", "platform/", "image/")),
            abi_path=lambda p: "/abi/" in p,
            IGNORED=mock.Mock(search=lambda p: p.endswith(("_test.go", ".md"))),
        ),
        "org_hilq": types.ModuleType("org_hilq"),
        "hil_pc386": types.ModuleType("hil_pc386"),
        "baseline": types.SimpleNamespace(hstate=lambda name: Path(home) / name),
    }
    for name in ("de25_hilq", "de25_pool"):
        stubs[name] = load(name, SCRIPTS / f"{name}.py")
    with mock.patch.dict(sys.modules, stubs), mock.patch.dict(os.environ, {"HILQ_HOME": home, "HOME": home}):
        return load("hilq_fesos_test", SCRIPTS / "hilq.py"), stubs["de25_pool"]


class HilqFesosTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.home = Path(self.tmp.name)
        self.hilq, self.pool = load_hilq(self.tmp.name)

    def _pr(self, paths: list[str], *, title: str = "update", labels: list[str] | None = None, draft: bool = False):
        return {
            "number": 1335,
            "title": title,
            "isDraft": draft,
            "labels": [{"name": name} for name in (labels or [])],
            "files": [{"path": p} for p in paths],
        }

    def test_classify_fesos_variants(self) -> None:
        kind, _ = self.hilq.classify(self._pr(["platform/embedded/fesos/ext4/expand.go"]))
        self.assertEqual(kind, "de25-fesos")

        kind, _ = self.hilq.classify(self._pr(["platform/embedded/fesos/board/de25nano/display.go"]))
        self.assertEqual(kind, "de25-fesos")

        kind, _ = self.hilq.classify(self._pr([
            "platform/embedded/fesos/ext4/expand.go",
            "docs/fesos-guide.md",
            "scripts/check.py",
        ]))
        self.assertEqual(kind, "de25-fesos")

        kind, _ = self.hilq.classify(self._pr([
            "platform/embedded/fesos/ext4/expand_test.go",
            "platform/embedded/fesos/README.md",
        ]))
        self.assertEqual(kind, "exempt")

        for mixed_paths in (
            ["platform/embedded/fesos/ext4/expand.go", "image/de25-nano/config.toml"],
            ["platform/embedded/fesos/ext4/expand.go", "sources/FogCast/internal/api/routes.go"],
            ["platform/embedded/fesos/ext4/expand.go", "sources/misteross/cores/fes-nes/rtl/nes.sv"],
            ["platform/embedded/fesos/ext4/expand.go", "sources/misteross/cores/fes-pc386/rtl/cpu.v"],
        ):
            with self.subTest(mixed_paths=mixed_paths):
                kind, why = self.hilq.classify(self._pr(mixed_paths))
                self.assertEqual(kind, "mixed-fesos")
                entry = {"kind": kind, "why": why, "head": HEAD, "build": "ready", "run": "queued"}
                self.assertFalse(self.hilq.should_queue_hil(entry))
                self.assertFalse(self.hilq.dispatchable(entry))
                self.assertFalse(self.hilq.needs_seal(entry, self.home / "no-build"))
                self.assertTrue(self.hilq.board_state(entry).startswith("HIL hold:"))

        kind, _ = self.hilq.classify(self._pr(["image/de25-nano/config.toml"]))
        self.assertEqual(kind, "de25-core")

        kind, _ = self.hilq.classify(self._pr(["sources/FogCast/internal/api/routes.go"]))
        self.assertEqual(kind, "kit-sw")

    def test_queue_and_serial_routing_for_fesos(self) -> None:
        entry = {"kind": "de25-fesos", "build": "ready", "run": "none"}
        self.assertTrue(self.hilq.should_queue_hil(entry))
        self.assertEqual(self.hilq.effective_video_mode(entry), "none")
        self.assertTrue(self.hilq.effective_needs_serial(entry))
        self.assertEqual(self.hilq.RUNNER["de25-fesos"], "hil-de25-fesos.sh")

        boards_j8g_only = {
            J8G: dict(self.pool._build_board(J8G, self.home, self.home, self.home), serial_capable=True),
            CBL: dict(self.pool._build_board(CBL, self.home, self.home, self.home), serial_capable=False),
            JOINED: dict(self.pool._build_board(JOINED, self.home, self.home, self.home, joined=True), serial_capable=True),
        }
        with mock.patch.object(self.hilq, "DE25_BOARDS", boards_j8g_only), \
                mock.patch.object(self.hilq, "de25_keep_out", return_value=""):
            picked, board, why = self.hilq.pick_de25([("1335", entry)], (CBL, JOINED, J8G), J8G)
            self.assertEqual((picked[0], board, why), ("1335", J8G, ""))

            picked_none, board_none, why_none = self.hilq.pick_de25([("1335", entry)], (CBL, JOINED), J8G)
            self.assertIsNone(picked_none)
            self.assertIsNone(board_none)
            self.assertIn("USB-serial", why_none)

        boards_both = {
            J8G: dict(self.pool._build_board(J8G, self.home, self.home, self.home), serial_capable=True),
            CBL: dict(self.pool._build_board(CBL, self.home, self.home, self.home), serial_capable=True),
        }
        with mock.patch.object(self.hilq, "DE25_BOARDS", boards_both), \
                mock.patch.object(self.hilq, "de25_keep_out", return_value=""):
            _, board, _ = self.hilq.pick_de25([("1335", entry)], (J8G, CBL), J8G)
            self.assertEqual(board, CBL)

    def test_pool_adapter_needs_serial_omits_joined_kits(self) -> None:
        adapter = load("hilq_de25_pool_fesos", SCRIPTS / "hilq-de25-pool.py")
        run_dir = self.home / "pool-run"
        with mock.patch.object(adapter.subprocess, "run") as run:
            run.return_value.returncode = 0
            adapter.run("pool", "watch", "POOL", "none", "POOL", "1335", HEAD, "/build", run_dir, needs_serial=True)
        command = run.call_args.args[0]
        self.assertIn("--needs-serial", command)
        self.assertNotIn("--joined-kits", command)
        self.assertNotIn("--kit", command)
        self.assertEqual(command[command.index("--needs-video") + 1], "no")

    def test_watch_script_honors_runner_and_cap_overrides(self) -> None:
        lw_bin = self.home / "lw-start"
        captured = self.home / "lw-args.txt"
        job_dir = self.home / "job"
        job_dir.mkdir()
        (job_dir / "result.txt").write_text("PASS\n")
        lw_bin.write_text(
            "#!/bin/bash\n"
            f"printf '%s\\n' \"$@\" > {captured}\n"
            f"echo {job_dir}\n"
        )
        lw_bin.chmod(lw_bin.stat().st_mode | stat.S_IXUSR)
        run_dir = self.home / "watch-run"
        run_dir.mkdir()
        (run_dir / "verdict").write_text("PASS\n")
        env = dict(
            os.environ,
            LW_REPO="fes-system/fes",
            LW_PR="1335",
            LW_HEAD=HEAD,
            LW_START=str(lw_bin),
            HILQ_DE25_RUNNER="/tmp/custom-hil-de25-fesos.sh",
            HILQ_DE25_CAP="3600",
        )
        res = subprocess.run(
            ["bash", str(SCRIPTS / "hil-de25-watch.sh"), "D25", "1335", HEAD, str(self.home), str(run_dir)],
            env=env,
            capture_output=True,
            text=True,
        )
        self.assertEqual(res.returncode, 0, res.stderr)
        args = captured.read_text().splitlines()
        self.assertEqual(args[1], "3600")
        self.assertIn("/tmp/custom-hil-de25-fesos.sh", args)

    def test_hil_de25_fesos_preflight_and_exit_mapping(self) -> None:
        by_id = self.home / "by-id"
        by_id.mkdir()
        uart = by_id / f"usb-TERASIC_DE25-Nano_{J8G}-if02-port0"
        build = self.home / "build"
        build.mkdir()
        art = build / "UPLOAD.BIN"
        art.write_bytes(b"fit-image")
        art_sha = hashlib.sha256(b"fit-image").hexdigest()
        meta = build / "fesos-build.json"
        meta.write_text(json.dumps({"head": HEAD, "sha256": art_sha}))
        fcore = self.home / "test.fcore"
        fcore.write_bytes(b"core")
        stub = self.home / "stub_verify.py"
        stub.write_text(
            "import os, sys\n"
            "sys.exit(int(os.environ['STUB_RC']))\n"
        )

        def invoke(run_name: str, stub_rc: int, *, env_extra: dict[str, str] | None = None):
            rdir = self.home / run_name
            env = dict(
                os.environ,
                DE25_SERIAL_BY_ID_DIR=str(by_id),
                FESOS_TEST_FCORE=str(fcore),
                FESOS_VERIFY_PY=str(stub),
                STUB_RC=str(stub_rc),
                DE25_POOL_HELD="1",
                DE25_SERIAL=J8G,
                DE25_RUN_DIR=str(rdir),
            )
            if env_extra:
                env.update(env_extra)
            proc = subprocess.run(
                ["bash", str(SCRIPTS / "hil-de25-fesos.sh"), "D25", "1335", HEAD, str(build), str(rdir)],
                env=env,
                capture_output=True,
                text=True,
            )
            return proc, (rdir / "verdict").read_text().strip()

        # Missing local UART -> NOTSTARTED rc=3
        proc, verdict = invoke("r-no-uart", 0)
        self.assertEqual((proc.returncode, verdict), (3, "NOTSTARTED"))

        uart.write_text("")
        # DE25_RUN_DIR mismatch -> NOTSTARTED rc=3
        proc, verdict = invoke("r-bad-dir", 0, env_extra={"DE25_RUN_DIR": str(self.home / "other")})
        self.assertEqual((proc.returncode, verdict), (3, "NOTSTARTED"))

        # Missing fesos-build.json -> NOTSTARTED rc=3 (cannot assert exact-head HIL without metadata)
        meta.unlink()
        proc, verdict = invoke("r-no-meta", 0)
        self.assertEqual((proc.returncode, verdict), (3, "NOTSTARTED"))
        self.assertIn("missing fesos-build.json", (self.home / "r-no-meta/logs/driver.log").read_text())

        # Head mismatch in fesos-build.json -> NOTSTARTED rc=3
        meta.write_text(json.dumps({"head": "b" * 40, "sha256": art_sha}))
        proc, verdict = invoke("r-bad-head", 0)
        self.assertEqual((proc.returncode, verdict), (3, "NOTSTARTED"))

        meta.write_text(json.dumps({"head": HEAD, "sha256": art_sha}))
        # Exit code mapping
        for stub_rc, expect_rc, expect_verdict in (
            (0, 0, "PASS"),
            (20, 3, "NOTSTARTED"),
            (75, 75, "FAIL"),
            (2, 1, "FAIL"),
        ):
            with self.subTest(stub_rc=stub_rc):
                proc, verdict = invoke(f"r-rc-{stub_rc}", stub_rc)
                self.assertEqual((proc.returncode, verdict), (expect_rc, expect_verdict))

    def test_build_de25_fesos_enforces_owner_before_populating_or_cleaning(self) -> None:
        hilq_home = self.home / "hilq-owner"
        build_dir = hilq_home / f"builds/1335-{HEAD[:8]}"
        build_dir.mkdir(parents=True)
        wt = build_dir / "wt"
        wt.mkdir()
        sentinel = wt / "keep.txt"
        sentinel.write_text("keep")

        env = dict(
            os.environ,
            HILQ_HOME=str(hilq_home),
            HILQ_FES_REPO=str(self.home / "no-repo"),
            FESOS_TOOLS_ROOT=str(self.home / "no-tools"),
        )
        # Missing OWNER -> refuse without touching build_dir or wt
        proc = subprocess.run(
            ["bash", str(SCRIPTS / "build-de25-fesos.sh"), "1335", HEAD],
            env=env, capture_output=True, text=True,
        )
        self.assertEqual(proc.returncode, 1)
        self.assertIn("unowned FesOS build directory", proc.stderr)
        self.assertTrue(sentinel.exists())
        self.assertFalse((build_dir / "logs").exists())

        # Foreign OWNER -> refuse without touching build_dir or wt
        (build_dir / "OWNER").write_text("owner: someone-else\n")
        proc = subprocess.run(
            ["bash", str(SCRIPTS / "build-de25-fesos.sh"), "1335", HEAD],
            env=env, capture_output=True, text=True,
        )
        self.assertEqual(proc.returncode, 1)
        self.assertIn("unowned FesOS build directory", proc.stderr)
        self.assertTrue(sentinel.exists())

        # Fresh build dir -> writes OWNER starting with "owner: hilq / FES /" before populating logs/tmp
        hilq_fresh = self.home / "hilq-fresh"
        fresh_dir = hilq_fresh / f"builds/1335-{HEAD[:8]}"
        proc = subprocess.run(
            ["bash", str(SCRIPTS / "build-de25-fesos.sh"), "1335", HEAD],
            env=dict(env, HILQ_HOME=str(hilq_fresh)), capture_output=True, text=True,
        )
        self.assertEqual(proc.returncode, 0)
        owner_text = (fresh_dir / "OWNER").read_text()
        self.assertTrue(owner_text.startswith("owner: hilq / FES /"))
        self.assertTrue((fresh_dir / "build.result").read_text().startswith("FAIL "))


if __name__ == "__main__":
    unittest.main()
