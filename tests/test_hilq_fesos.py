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

        boards_joined = {
            J8G: dict(self.pool._build_board(J8G, self.home, self.home, self.home), serial_capable=True),
            JOINED: dict(self.pool._build_board(JOINED, self.home, self.home, self.home, joined=True),
                         serial_capable=True, uart_dev="/dev/serial/by-id/usb-TERASIC_DE25-Nano_TRWJP4P7-if02-port0"),
        }
        with mock.patch.object(self.hilq, "DE25_BOARDS", boards_joined), \
                mock.patch.object(self.hilq, "de25_keep_out", return_value=""):
            _, board, _ = self.hilq.pick_de25([("1335", entry)], (J8G, JOINED), J8G)
            self.assertEqual(board, JOINED)
        boards_joined_unbound = {
            J8G: dict(self.pool._build_board(J8G, self.home, self.home, self.home), serial_capable=True),
            JOINED: dict(self.pool._build_board(JOINED, self.home, self.home, self.home, joined=True), serial_capable=False),
        }
        with mock.patch.object(self.hilq, "DE25_BOARDS", boards_joined_unbound), \
                mock.patch.object(self.hilq, "de25_keep_out", return_value=""):
            _, board, _ = self.hilq.pick_de25([("1335", entry)], (J8G, JOINED), J8G)
            self.assertEqual(board, J8G)

    def test_pool_adapter_needs_serial_allows_joined_kits(self) -> None:
        adapter = load("hilq_de25_pool_fesos", SCRIPTS / "hilq-de25-pool.py")
        run_dir = self.home / "pool-run"
        with mock.patch.object(adapter.subprocess, "run") as run:
            run.return_value.returncode = 0
            adapter.run("pool", "watch", "POOL", "none", "POOL", "1335", HEAD, "/build", run_dir, needs_serial=True)
        command = run.call_args.args[0]
        self.assertIn("--needs-serial", command)
        self.assertIn("--joined-kits", command)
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

    def _run_tick(self, prs: list[dict], overrides: dict | None = None, queue: dict | None = None):
        (self.home / "tmp").mkdir(exist_ok=True)
        (self.home / "lander-poller").mkdir(exist_ok=True)
        (self.home / "current.json").write_text("{}")
        if overrides is None:
            (self.home / "overrides.json").unlink(missing_ok=True)
        else:
            (self.home / "overrides.json").write_text(json.dumps(overrides))
        if queue is None:
            (self.home / "queue.json").unlink(missing_ok=True)
        else:
            (self.home / "queue.json").write_text(json.dumps(queue))

        started: list[tuple[str, tuple[str, ...]]] = []
        self.hilq.DRY = False
        with mock.patch.object(sys, "argv", ["hilq.py", "tick"]), \
                mock.patch.dict(os.environ, {"HILQ_HOME": str(self.home), "HOME": str(self.home)}), \
                mock.patch.object(self.hilq, "sh", return_value=types.SimpleNamespace(stdout=json.dumps(prs), stderr="", returncode=0)), \
                mock.patch.object(self.hilq, "observe_baseline", return_value=None), \
                mock.patch.object(self.hilq, "active_units", return_value=[]), \
                mock.patch.object(self.hilq, "unit_active", return_value=False), \
                mock.patch.object(self.hilq, "dispatch_seals", return_value=None), \
                mock.patch.object(self.hilq, "baseline_hold_scope", return_value={"A", "B", "D25"}), \
                mock.patch.object(self.hilq, "start_unit", side_effect=lambda u, *a: started.append((u, a)) or True), \
                mock.patch.object(self.hilq, "gate"), \
                mock.patch("builtins.print"):
            self.hilq.main()
        return json.loads((self.home / "queue.json").read_text()), started

    def test_override_non_pc386_kind_never_routes_to_pc386_lane(self) -> None:
        fesos_pc386_title = "fesos: add tamago PC386 MPU-401 General MIDI synth and SoundFont staging"
        fesos_pr = {
            "number": 1672,
            "title": fesos_pc386_title,
            "headRefOid": HEAD,
            "isDraft": False,
            "files": [
                {"path": "platform/embedded/fesos/midi/mpu401.go"},
                {"path": "platform/embedded/fesos/soundfont/stage.go"},
            ],
            "labels": [],
        }
        genuine_pc386_pr = {
            "number": 1673,
            "title": "pc386: fix timer irq latch",
            "headRefOid": HEAD,
            "isDraft": False,
            "files": [{"path": "sources/misteross/cores/fes-pc386/rtl/cpu.v"}],
            "labels": [],
        }

        # Direct classification helper checks across overrides and genuine pc386 PRs.
        kind, _, is_pc386 = self.hilq.effective_classification(fesos_pr, {"kind": "de25-fesos"})
        self.assertEqual(kind, "de25-fesos")
        self.assertFalse(is_pc386)

        for non_pc386_kind in ("de25-fesos", "de25-core", "kit-sw", "exempt", "draft", "mixed-fesos"):
            with self.subTest(non_pc386_kind=non_pc386_kind):
                k, _, flag = self.hilq.effective_classification(genuine_pc386_pr, {"kind": non_pc386_kind})
                self.assertEqual(k, non_pc386_kind)
                self.assertFalse(flag)

        k_plain, _, flag_plain = self.hilq.effective_classification(fesos_pr, {})
        self.assertEqual(k_plain, "mixed-fesos")
        self.assertFalse(flag_plain)

        for ov in ({}, {"kind": "core"}, {"kind": "core+sw"}):
            with self.subTest(genuine_override=ov):
                k_gen, _, flag_gen = self.hilq.effective_classification(genuine_pc386_pr, ov)
                self.assertEqual(k_gen, ov.get("kind", "core"))
                self.assertTrue(flag_gen)

        # Tick with explicit override {kind: de25-fesos}, starting from a previously poisoned pc386 entry:
        # resets pc386_cells/pc386_lane and starts build-de25-fesos.sh in builds/<PR>-<sha8> without pc386 scope.
        build_dir = self.home / f"builds/1672-{HEAD[:8]}"
        stale_entry = {
            "head": HEAD,
            "kind": "de25-fesos",
            "build": "none",
            "run": "none",
            "history": [],
            "pc386_cells": {"DE10": {"run": "none"}},
            "pc386_lane": "DE10",
        }
        saved_start, started_start = self._run_tick(
            [fesos_pr],
            overrides={"1672": {"kind": "de25-fesos"}},
            queue={"1672": stale_entry},
        )
        entry_start = saved_start["1672"]
        self.assertEqual(entry_start["kind"], "de25-fesos")
        self.assertNotIn("pc386_cells", entry_start)
        self.assertNotIn("pc386_lane", entry_start)
        self.assertFalse(self.hilq.pc386_scope(entry_start))
        self.assertEqual(entry_start["build_dir"], str(build_dir))
        self.assertEqual(entry_start["build"], "building")
        self.assertEqual(entry_start["kit_target"], "D25")
        self.assertIsNone(entry_start["seal_producer"])
        self.assertEqual(len(started_start), 1)
        unit_name, unit_args = started_start[0]
        self.assertEqual(unit_name, f"hilq-build-1672-{HEAD[:8]}")
        self.assertIn(str(self.home / "build-de25-fesos.sh"), unit_args)
        self.assertFalse(any(a.startswith("--setenv=HILQ_BUILD_SCOPE=") for a in unit_args))

        # Once builds/<PR>-<sha8>/build.result is DONE, tick sees it and queues HIL without restarting the build.
        build_dir.mkdir(parents=True)
        (build_dir / "build.result").write_text("DONE\n")
        saved, started = self._run_tick(
            [fesos_pr],
            overrides={"1672": {"kind": "de25-fesos"}},
            queue=saved_start,
        )
        entry = saved["1672"]
        self.assertEqual(entry["kind"], "de25-fesos")
        self.assertNotIn("pc386_cells", entry)
        self.assertNotIn("pc386_lane", entry)
        self.assertFalse(self.hilq.pc386_scope(entry))
        self.assertEqual(entry["build_dir"], str(build_dir))
        self.assertEqual(entry["build"], "ready")
        self.assertEqual(entry["run"], "queued")
        self.assertEqual(started, [])

        # Same PR without override still classifies as mixed-fesos and is held without pc386 routing.
        (build_dir / "build.result").unlink()
        saved_no_ov, started_no_ov = self._run_tick([fesos_pr], overrides={})
        entry_no_ov = saved_no_ov["1672"]
        self.assertEqual(entry_no_ov["kind"], "mixed-fesos")
        self.assertNotIn("pc386_cells", entry_no_ov)
        self.assertNotIn("pc386_lane", entry_no_ov)
        self.assertFalse(self.hilq.pc386_scope(entry_no_ov))
        self.assertEqual(entry_no_ov["build_dir"], str(build_dir))
        self.assertEqual(entry_no_ov["build"], "none")
        self.assertEqual(entry_no_ov["run"], "none")
        self.assertEqual(started_no_ov, [])

        # Genuine pc386 PR without override still enters the DE10 pc386 lane.
        saved_pc386, _ = self._run_tick([genuine_pc386_pr], overrides={})
        entry_pc386 = saved_pc386["1673"]
        self.assertEqual(entry_pc386["kind"], "core")
        self.assertEqual(entry_pc386["pc386_lane"], "DE10")
        self.assertIn("DE10", entry_pc386["pc386_cells"])
        self.assertEqual(self.hilq.pc386_scope(entry_pc386), "pc386-de10")
        self.assertEqual(entry_pc386["build_dir"], str(self.home / f"pc386-de10/builds/1673-{HEAD[:8]}"))


    def test_override_kit_target_pins_d25_for_fesos_build_inputs(self) -> None:
        # FogCast UI sources are compiled into FesOS, but the path classifier does not
        # see them (the only platform/embedded change is a test file) -> kit_target None,
        # which would dispatch the de25-fesos run to DE10 kits A/B that the runner refuses.
        pr = {
            "number": 1674,
            "title": "Menu: one short menu during play on every core",
            "headRefOid": HEAD,
            "isDraft": False,
            "files": [
                {"path": "platform/embedded/fesos/nativefabric/program_guest_key_test.go"},
                {"path": "sources/FogCast/ui/tenfoot/play_menu.go"},
            ],
            "labels": [{"name": "lane:lander"}],
        }
        build_dir = self.home / f"builds/1674-{HEAD[:8]}"
        build_dir.mkdir(parents=True)
        (build_dir / "build.result").write_text("DONE\n")

        saved_plain, _ = self._run_tick([pr], overrides={"1674": {"kind": "de25-fesos"}})
        self.assertIsNone(saved_plain["1674"]["kit_target"])

        saved, _ = self._run_tick(
            [pr],
            overrides={"1674": {"kind": "de25-fesos", "kit_target": "D25"}},
            queue=saved_plain,
        )
        entry = saved["1674"]
        self.assertEqual(entry["kind"], "de25-fesos")
        self.assertEqual(entry["kit_target"], "D25")


if __name__ == "__main__":
    unittest.main()
