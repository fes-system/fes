"""Unit tests for parallel seal dispatch, stagger, host exclusion, and org trial units in hilq.py."""
from __future__ import annotations

import importlib.util
import json
import os
from pathlib import Path
import sys
import tempfile
import types
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
SCRIPTS = ROOT / "scripts/powerboat"
GIB = 2**30
NOW = 1_760_000_000.0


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
        "org_hilq": types.SimpleNamespace(tick=lambda *a, **kw: None),
        "hil_pc386": types.SimpleNamespace(DISK_SHA256="0" * 64, DISK_GEOMETRY=(1, 1, 1)),
        "baseline": types.SimpleNamespace(hstate=lambda name: Path(home) / name),
    }
    for name in ("de25_hilq", "de25_pool"):
        stubs[name] = load(name, SCRIPTS / f"{name}.py")
    with mock.patch.dict(sys.modules, stubs), mock.patch.dict(os.environ, {"HILQ_HOME": home, "HOME": home}):
        return load("hilq_seal_dispatch_test", SCRIPTS / "hilq.py")


class HilqSealDispatchTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.home = Path(self.tmp.name)
        (self.home / "tmp").mkdir(parents=True)
        (self.home / "lander-poller").mkdir(parents=True)
        (self.home / "current.json").write_text("{}")
        self.hilq = load_hilq(self.tmp.name)
        self.hilq.DRY = False
        self.active: list[str] = []
        self.started: list[tuple[str, tuple[str, ...]]] = []
        self.free_bytes = 200 * GIB

        patches = [
            mock.patch.dict(os.environ, {"HILQ_HOME": str(self.home), "HOME": str(self.home)}),
            mock.patch.object(self.hilq, "active_units", side_effect=lambda prefix: [u for u in self.active if u.startswith(prefix)]),
            mock.patch.object(self.hilq, "start_unit", side_effect=self._start_unit),
            mock.patch.object(self.hilq.shutil, "disk_usage", side_effect=lambda _: types.SimpleNamespace(free=self.free_bytes)),
            mock.patch.object(self.hilq, "gate"),
            mock.patch.object(self.hilq.time, "time", return_value=NOW),
        ]
        for p in patches:
            p.start()
            self.addCleanup(p.stop)

    def _start_unit(self, unit: str, *args: str) -> bool:
        self.started.append((unit, args))
        return True

    def _entry(self, pr: int, *, producer: str = "de25:pr", kind: str = "de25-core",
               prio: int = 9, seal_started_at: float | None = None, pc386_lane: str | None = None) -> dict:
        head = f"{pr:040x}"
        bd = self.home / f"builds/{pr}-{head[:8]}"
        bd.mkdir(parents=True, exist_ok=True)
        entry = {
            "head": head,
            "kind": kind,
            "build": "none",
            "run": "none",
            "prio": prio,
            "seal_producer": producer,
            "build_dir": str(bd),
        }
        if seal_started_at is not None:
            entry["seal_started_at"] = seal_started_at
        if pc386_lane is not None:
            entry["pc386_lane"] = pc386_lane
        return entry

    def _unit(self, pr: int, entry: dict) -> str:
        return f"lander-seal-{pr}-{entry['head'][:8]}.service"

    def test_two_de25_seals_allowed_and_third_blocked(self) -> None:
        e1 = self._entry(101)
        e2 = self._entry(102)
        e3 = self._entry(103)
        st = {"101": e1, "102": e2, "103": e3}

        # First DE25 seal starts cleanly with no Powerboat exclusion.
        self.assertEqual(self.hilq.dispatch_seals(st, now_ts=NOW), "lander-seal-101-" + e1["head"][:8])
        self.assertEqual(len(self.started), 1)
        self.assertNotIn("--setenv=DE25_EXCLUDE_HOSTS=powerboat", self.started[0][1])
        self.assertEqual(e1["seal_started_at"], NOW)

        # After 60s stagger, second DE25 seal starts.
        self.active = [self._unit(101, e1)]
        self.assertEqual(self.hilq.dispatch_seals(st, now_ts=NOW + 60), "lander-seal-102-" + e2["head"][:8])
        self.assertEqual(len(self.started), 2)
        self.assertNotIn("--setenv=DE25_EXCLUDE_HOSTS=powerboat", self.started[1][1])
        self.assertEqual(e2["seal_started_at"], NOW + 60)

        # With two active DE25 seals, a third DE25 seal is blocked.
        self.active = [self._unit(101, e1), self._unit(102, e2)]
        self.assertIsNone(self.hilq.dispatch_seals(st, now_ts=NOW + 180))
        self.assertEqual(len(self.started), 2)

    def test_second_de25_waits_for_60s_stagger(self) -> None:
        e1 = self._entry(101, seal_started_at=NOW)
        e2 = self._entry(102)
        st = {"101": e1, "102": e2}
        self.active = [self._unit(101, e1)]

        self.assertIsNone(self.hilq.dispatch_seals(st, now_ts=NOW + 59))
        self.assertEqual(self.started, [])

        # Missing/zero seal_started_at also keeps the second DE25 seal waiting.
        e1_no_ts = self._entry(101)
        self.assertIsNone(self.hilq.dispatch_seals({"101": e1_no_ts, "102": e2}, now_ts=NOW + 120))
        self.assertEqual(self.started, [])

        # At 60s, the second DE25 seal dispatches.
        self.assertEqual(self.hilq.dispatch_seals(st, now_ts=NOW + 60), "lander-seal-102-" + e2["head"][:8])
        self.assertEqual(len(self.started), 1)

    def test_non_de25_plus_two_de25_overlap_sets_de25_exclude_hosts(self) -> None:
        oss = self._entry(201, producer="build_fes_pong.py", kind="core")
        d25_a = self._entry(202, producer="de25:pr", kind="de25-core")
        d25_b = self._entry(203, producer="de25:pr", kind="de25-core")
        d25_c = self._entry(204, producer="de25:pr", kind="de25-core")
        st = {"201": oss, "202": d25_a, "203": d25_b, "204": d25_c}
        self.active = [self._unit(201, oss)]

        # First DE25 seal starts while the non-DE25 seal is active and excludes Powerboat.
        unit = self.hilq.dispatch_seals(st, now_ts=NOW)
        self.assertEqual(unit, "lander-seal-202-" + d25_a["head"][:8])
        self.assertEqual(len(self.started), 1)
        self.assertIn("--setenv=DE25_EXCLUDE_HOSTS=powerboat", self.started[0][1])
        self.assertEqual(d25_a["seal_started_at"], NOW)

        # Second DE25 seal still respects the 60s stagger while non-DE25 is active.
        self.active = [self._unit(201, oss), self._unit(202, d25_a)]
        self.assertIsNone(self.hilq.dispatch_seals(st, now_ts=NOW + 59))
        self.assertEqual(len(self.started), 1)

        # After 60s, a second DE25 seal also starts concurrently and excludes Powerboat.
        unit2 = self.hilq.dispatch_seals(st, now_ts=NOW + 60)
        self.assertEqual(unit2, "lander-seal-203-" + d25_b["head"][:8])
        self.assertEqual(len(self.started), 2)
        self.assertIn("--setenv=DE25_EXCLUDE_HOSTS=powerboat", self.started[1][1])
        self.assertEqual(d25_b["seal_started_at"], NOW + 60)

        # With two DE25 seals already active alongside non-DE25, a third DE25 seal is blocked.
        self.active = [self._unit(201, oss), self._unit(202, d25_a), self._unit(203, d25_b)]
        self.assertIsNone(self.hilq.dispatch_seals(st, now_ts=NOW + 180))
        self.assertEqual(len(self.started), 2)

    def test_non_de25_single_flight_among_self_and_not_blocked_by_de25(self) -> None:
        pc386 = self._entry(
            301,
            producer=self.hilq.PC386_PRODUCER,
            kind="core",
            pc386_lane="DE10",
        )
        oss = self._entry(302, producer="build_fes_pong.py", kind="core")
        st = {"301": pc386, "302": oss}
        self.active = [self._unit(301, pc386)]

        # A second non-DE25 seal cannot overlap an active non-DE25 seal.
        self.assertIsNone(self.hilq.dispatch_seals(st, now_ts=NOW + 120))
        self.assertEqual(self.started, [])

        # A non-DE25 seal does NOT wait while one DE25 seal is active (even inside 60s stagger).
        d25_a = self._entry(303, producer="de25:pr", kind="de25-core", seal_started_at=NOW)
        d25_b = self._entry(304, producer="de25:pr", kind="de25-core", seal_started_at=NOW + 60)
        self.active = [self._unit(303, d25_a)]
        unit = self.hilq.dispatch_seals({"302": oss, "303": d25_a}, now_ts=NOW + 10)
        self.assertEqual(unit, "lander-seal-302-" + oss["head"][:8])
        self.assertEqual(len(self.started), 1)
        self.assertNotIn("--setenv=DE25_EXCLUDE_HOSTS=powerboat", self.started[0][1])

        # A non-DE25 seal also starts while two DE25 seals are active.
        self.started.clear()
        self.active = [self._unit(303, d25_a), self._unit(304, d25_b)]
        unit = self.hilq.dispatch_seals({"302": oss, "303": d25_a, "304": d25_b}, now_ts=NOW + 120)
        self.assertEqual(unit, "lander-seal-302-" + oss["head"][:8])
        self.assertEqual(len(self.started), 1)
        self.assertNotIn("--setenv=DE25_EXCLUDE_HOSTS=powerboat", self.started[0][1])

        # Once a non-DE25 seal is active alongside two DE25 seals, another non-DE25 seal waits.
        self.started.clear()
        self.active = [self._unit(301, pc386), self._unit(303, d25_a), self._unit(304, d25_b)]
        self.assertIsNone(self.hilq.dispatch_seals({"301": pc386, "302": oss, "303": d25_a, "304": d25_b}, now_ts=NOW + 120))
        self.assertEqual(self.started, [])

    def test_org_trial_unit_ignored_while_real_unmapped_blocks(self) -> None:
        d25 = self._entry(401, producer="de25:pr", kind="de25-core")
        oss = self._entry(402, producer="build_fes_pong.py", kind="core")
        self.active = ["lander-seal-org-0123456789abcdef.service"]

        # Org fork-PR trial unit does not block DE25 or exclude Powerboat.
        unit = self.hilq.dispatch_seals({"401": d25}, now_ts=NOW)
        self.assertEqual(unit, "lander-seal-401-" + d25["head"][:8])
        self.assertNotIn("--setenv=DE25_EXCLUDE_HOSTS=powerboat", self.started[0][1])

        # Org fork-PR trial unit does not block non-DE25 either.
        self.started.clear()
        unit = self.hilq.dispatch_seals({"402": oss}, now_ts=NOW)
        self.assertEqual(unit, "lander-seal-402-" + oss["head"][:8])

        # Any other unmapped unit (or malformed org unit name) still blocks dispatch.
        for blocker in ("lander-seal-999-deadbeef.service", "lander-seal-org-short.service"):
            with self.subTest(blocker=blocker):
                self.started.clear()
                self.active = ["lander-seal-org-0123456789abcdef.service", blocker]
                self.assertIsNone(self.hilq.dispatch_seals({"401": d25}, now_ts=NOW))
                self.assertEqual(self.started, [])

    def test_disk_80gib_gate_unchanged(self) -> None:
        d25 = self._entry(501)
        self.free_bytes = 80 * GIB
        self.assertIsNone(self.hilq.dispatch_seals({"501": d25}, now_ts=NOW))
        self.assertEqual(self.started, [])

        self.free_bytes = 80 * GIB + 1
        self.assertEqual(self.hilq.dispatch_seals({"501": d25}, now_ts=NOW), "lander-seal-501-" + d25["head"][:8])
        self.assertEqual(len(self.started), 1)

    def test_main_tick_wires_parallel_seal_dispatch(self) -> None:
        oss_head = f"{601:040x}"
        d25_head = f"{602:040x}"
        prs = [
            {
                "number": 601,
                "title": "pong fix",
                "headRefOid": oss_head,
                "isDraft": False,
                "files": [{"path": "sources/misteross/cores/fes-pong/rtl/top.v"}],
                "labels": [],
            },
            {
                "number": 602,
                "title": "de25 memory test fix",
                "headRefOid": d25_head,
                "isDraft": False,
                "files": [{"path": "sources/misteross/boards/de25nano/ramtest/managed/top.sv"}],
                "labels": [],
            },
        ]
        self.active = [
            f"lander-seal-601-{oss_head[:8]}.service",
            "lander-seal-org-fedcba9876543210.service",
        ]
        with mock.patch.object(sys, "argv", ["hilq.py", "tick"]), \
                mock.patch.object(self.hilq, "sh", return_value=types.SimpleNamespace(stdout=json.dumps(prs), stderr="", returncode=0)), \
                mock.patch.object(self.hilq, "unit_active", return_value=False), \
                mock.patch.object(self.hilq, "baseline_hold_scope", return_value={"A", "B", "D25"}):
            self.hilq.main()

        self.assertEqual(len(self.started), 1)
        unit, args = self.started[0]
        self.assertEqual(unit, f"lander-seal-602-{d25_head[:8]}")
        self.assertIn("--setenv=DE25_EXCLUDE_HOSTS=powerboat", args)
        saved = json.loads((self.home / "queue.json").read_text())
        self.assertEqual(saved["602"]["seal_started_at"], NOW)

    def test_misteross_scripts_alone_need_no_kit(self) -> None:
        tool = "sources/misteross/scripts/verilator_jobs.py"
        self.assertTrue(self.hilq.EXEMPT_PATH.search(tool))
        self.assertFalse(self.hilq.pc386_pr("pc386: faster simulation jobs", [tool]))
        self.assertTrue(self.hilq.pc386_pr("pc386: fix", [tool, "sources/misteross/cores/fes-pc386/rtl/cpu.v"]))

    def test_misteross_sim_testbenches_alone_need_no_kit(self) -> None:
        sim_paths = [
            "sources/misteross/cores/fes-common/sim/arm/arm_tb.cpp",
            "sources/misteross/cores/fes-pc386/sim/lockstep_tb.cpp",
            "sources/misteross/sim/smoke_tb.sv",
        ]
        for path in sim_paths:
            with self.subTest(path=path):
                self.assertTrue(self.hilq.EXEMPT_PATH.search(path))
                kind, _ = self.hilq.classify({
                    "title": "arm: add unit testbench",
                    "isDraft": False,
                    "labels": [],
                    "files": [{"path": path}, {"path": "sources/misteross/cores/fes-common/rtl/arm/README.md"}],
                })
                self.assertEqual(kind, "exempt")
        self.assertFalse(self.hilq.pc386_pr("pc386: tighten sim check", ["sources/misteross/cores/fes-pc386/sim/lockstep_tb.cpp"]))
        self.assertFalse(self.hilq.EXEMPT_PATH.search("sources/misteross/cores/fes-common/rtl/simple_bus.sv"))
        self.assertEqual(
            self.hilq.classify({
                "title": "arm: fix alu and testbench",
                "isDraft": False,
                "labels": [],
                "files": [
                    {"path": "sources/misteross/cores/fes-common/sim/arm/arm_tb.cpp"},
                    {"path": "sources/misteross/cores/fes-common/rtl/arm/alu.sv"},
                ],
            })[0],
            "core",
        )


if __name__ == "__main__":
    unittest.main()
