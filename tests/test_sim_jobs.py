"""Unit tests for scripts/sim_jobs.py."""
from __future__ import annotations

import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest import mock

from scripts import sim_jobs


class FakeDispatch:
    def __init__(self, returncode: int):
        self.returncode = returncode
        self.pid = 12345

    def poll(self):
        return self.returncode

    def wait(self, timeout=None):
        return self.returncode


class SimJobsTests(unittest.TestCase):
    def setUp(self):
        # The selection tests describe two local hosts, whatever the real list has.
        hosts = mock.patch.object(sim_jobs, "LOCAL_HOSTS", ("powerboat", "chip-30x0-ai-dev"))
        hosts.start()
        self.addCleanup(hosts.stop)

    def test_expand_targets_from_cores_and_explicit(self):
        smoke = sim_jobs.expand_targets(["pcxt"], [], tier="smoke")
        self.assertIn("sim-fes-pcxt-smoke", smoke)
        self.assertNotIn("sim-fes-pcxt-dos", smoke)

        full = sim_jobs.expand_targets(["pcxt"], ["sim-fes-de25-x87", "sim-fes-pcxt-dos"], tier="full")
        self.assertIn("sim-fes-pcxt-dos", full)
        self.assertIn("sim-fes-de25-x87", full)
        self.assertEqual(full.count("sim-fes-pcxt-dos"), 1)

        with self.assertRaises(SystemExit):
            sim_jobs.expand_targets([], ["bad;target"])

    def test_pick_prefers_clean_local_and_spills_to_burst_when_local_busy(self):
        gib = 1024 ** 2
        clean_boat = {"host": "powerboat", "available_kib": 30 * gib, "load_1m": 1.2,
                      "cpus": 24, "held_quartus_slots": 0, "home": "/home/u"}
        busy_boat = dict(clean_boat, held_quartus_slots=1)
        busy_chip = {"host": "chip-30x0-ai-dev", "available_kib": 10 * gib, "load_1m": 12.0,
                     "cpus": 16, "held_quartus_slots": 1, "home": "/home/u"}
        clean_burst = {"host": "fes-gcp-burst", "available_kib": 54 * gib, "load_1m": 0.1,
                       "cpus": 16, "held_quartus_slots": 0, "home": "/home/u"}

        probed = []
        def fake_probe(host, timeout=30):
            probed.append(host)
            return {"powerboat": clean_boat, "chip-30x0-ai-dev": busy_chip, "fes-gcp-burst": clean_burst}[host]

        with mock.patch.object(sim_jobs, "probe", side_effect=fake_probe), \
                mock.patch.object(sim_jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)):
            host, _, clean = sim_jobs.pick()
        self.assertEqual(host, "powerboat")
        self.assertTrue(clean)
        self.assertNotIn("fes-gcp-burst", probed, "burst host must not be probed when a local host is clean")

        probed.clear()
        def busy_local_probe(host, timeout=30):
            probed.append(host)
            return {"powerboat": busy_boat, "chip-30x0-ai-dev": busy_chip, "fes-gcp-burst": clean_burst}[host]

        with mock.patch.object(sim_jobs, "probe", side_effect=busy_local_probe), \
                mock.patch.object(sim_jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)):
            host, _, clean = sim_jobs.pick(allow_burst=True)
            self.assertEqual(host, "fes-gcp-burst")
            self.assertTrue(clean)
            self.assertIn("fes-gcp-burst", probed)

            probed.clear()
            host, _, clean = sim_jobs.pick()
        self.assertIn(host, sim_jobs.LOCAL_HOSTS)
        self.assertFalse(clean)
        self.assertNotIn("fes-gcp-burst", probed, "paid cloud time needs --burst")

    def test_pick_skips_a_host_without_verilator_and_prefers_hetzner(self):
        gib = 1024 ** 2
        ready = {"available_kib": 40 * gib, "load_1m": 1.0, "cpus": 16,
                 "held_quartus_slots": 0, "home": "/home/u", "verilator": "/usr/bin/verilator"}
        probes = {
            "powerboat": dict(ready, host="powerboat", cpus=24),
            "chip-30x0-ai-dev": dict(ready, host="chip-30x0-ai-dev"),
            "fes-hetzner": dict(ready, host="fes-hetzner", cpus=32, verilator=""),
        }
        with mock.patch.object(sim_jobs, "LOCAL_HOSTS", ("powerboat", "chip-30x0-ai-dev", "fes-hetzner")), \
                mock.patch.object(sim_jobs, "probe", side_effect=lambda host, timeout=30: probes[host]):
            host, _, clean = sim_jobs.pick()
        self.assertTrue(clean)
        self.assertNotEqual(host, "fes-hetzner")

        probes["fes-hetzner"]["verilator"] = "/usr/bin/verilator"
        with mock.patch.object(sim_jobs, "LOCAL_HOSTS", ("powerboat", "chip-30x0-ai-dev", "fes-hetzner")), \
                mock.patch.object(sim_jobs, "probe", side_effect=lambda host, timeout=30: probes[host]):
            host, _, clean = sim_jobs.pick()
        self.assertEqual((host, clean), ("fes-hetzner", True))

    def test_remote_wakes_burst_host_and_notifies_on_finish(self):
        gib = 1024 ** 2
        busy_boat = {"host": "powerboat", "available_kib": 20 * gib, "load_1m": 18.0,
                     "cpus": 24, "held_quartus_slots": 2, "home": "/home/u"}
        busy_chip = {"host": "chip-30x0-ai-dev", "available_kib": 10 * gib, "load_1m": 12.0,
                     "cpus": 16, "held_quartus_slots": 1, "home": "/home/u"}
        burst_awake = {"host": "fes-gcp-burst", "available_kib": 56 * gib, "load_1m": 0.2,
                       "cpus": 16, "held_quartus_slots": 0, "home": "/home/u"}
        awake = {"flag": False}

        def fake_probe(host, timeout=30):
            if host == "powerboat":
                return busy_boat
            if host == "chip-30x0-ai-dev":
                return busy_chip
            return burst_awake if awake["flag"] else {"host": host, "error": "offline"}

        def fake_wake(host, deadline):
            awake["flag"] = True
            return True

        with tempfile.TemporaryDirectory() as tmp:
            sink = Path(tmp) / "notify.json"
            with mock.patch.object(sim_jobs, "probe", side_effect=fake_probe), \
                    mock.patch.object(sim_jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)), \
                    mock.patch.object(sim_jobs, "_wake_burst_host", side_effect=fake_wake) as wake_mock, \
                    mock.patch.object(sim_jobs, "resolve_pushed", return_value="a" * 40), \
                    mock.patch.object(sim_jobs, "local_host", return_value="powerboat"), \
                    mock.patch.object(sim_jobs.subprocess, "check_output", return_value="https://github.com/fes-system/fes\n"), \
                    mock.patch.object(sim_jobs, "_dispatch", side_effect=lambda target, script="": FakeDispatch(0)) as launched, \
                    mock.patch.dict(os.environ, {sim_jobs.NOTIFY_ENV: f"cat > {sink}"}):
                rc = sim_jobs.remote("auto", "HEAD", ["pcxt"], [], tier="smoke", allow_burst=True)

            self.assertEqual(rc, 0)
            wake_mock.assert_called_once()
            self.assertIn("fes-gcp-burst", launched.call_args.args[0])
            payload = json.loads(sink.read_text(encoding="utf-8"))
            self.assertEqual(payload["status"], "finished")
            self.assertEqual(payload["host"], "fes-gcp-burst")
            self.assertEqual(payload["exit"], 0)

    def test_remote_notifies_on_failure_cap_and_unreachable_hosts(self):
        gib = 1024 ** 2
        clean_boat = {"host": "powerboat", "available_kib": 30 * gib, "load_1m": 1.0,
                      "cpus": 24, "held_quartus_slots": 0, "home": "/home/u"}

        with tempfile.TemporaryDirectory() as tmp:
            sink = Path(tmp) / "notify.json"
            # Failure status + fallback to FES_QUARTUS_NOTIFY when FES_SIM_NOTIFY is unset.
            with mock.patch.object(sim_jobs, "probe", return_value=clean_boat), \
                    mock.patch.object(sim_jobs, "resolve_pushed", return_value="a" * 40), \
                    mock.patch.object(sim_jobs, "local_host", return_value="elsewhere"), \
                    mock.patch.object(sim_jobs.subprocess, "check_output", return_value="https://github.com/fes-system/fes\n"), \
                    mock.patch.object(sim_jobs, "_dispatch", side_effect=lambda target, script="": FakeDispatch(2)), \
                    mock.patch.dict(os.environ, {sim_jobs.FALLBACK_NOTIFY_ENV: f"cat > {sink}"}):
                os.environ.pop(sim_jobs.NOTIFY_ENV, None)
                rc = sim_jobs.remote("powerboat", "HEAD", [], ["sim-fes-pong"])
            self.assertEqual(rc, 2)
            self.assertEqual(json.loads(sink.read_text(encoding="utf-8"))["status"], "failed")

            # Unreachable hosts return 255 and notify remote-failed.
            with mock.patch.object(sim_jobs, "probe", side_effect=lambda h, timeout=30: {"host": h, "error": "down"}), \
                    mock.patch.object(sim_jobs, "active_burst_hosts", return_value=()), \
                    mock.patch.object(sim_jobs, "resolve_pushed", return_value="a" * 40), \
                    mock.patch.object(sim_jobs.subprocess, "check_output", return_value="https://github.com/fes-system/fes\n"), \
                    mock.patch.dict(os.environ, {sim_jobs.NOTIFY_ENV: f"cat > {sink}"}):
                rc = sim_jobs.remote("auto", "HEAD", [], ["sim-fes-pong"])
            self.assertEqual(rc, 255)
            self.assertEqual(json.loads(sink.read_text(encoding="utf-8"))["status"], "remote-failed")

            # Waiting past deadline returns 124 and notifies capped.
            busy_boat = {"host": "powerboat", "available_kib": 1 * gib, "load_1m": 20.0,
                         "cpus": 24, "held_quartus_slots": 2, "home": "/home/u"}
            with mock.patch.object(sim_jobs, "probe", return_value=busy_boat), \
                    mock.patch.object(sim_jobs, "active_burst_hosts", return_value=()), \
                    mock.patch.object(sim_jobs, "REPROBE_SECONDS", 0), \
                    mock.patch.object(sim_jobs, "resolve_pushed", return_value="a" * 40), \
                    mock.patch.object(sim_jobs.subprocess, "check_output", return_value="https://github.com/fes-system/fes\n"), \
                    mock.patch.dict(os.environ, {sim_jobs.NOTIFY_ENV: f"cat > {sink}"}):
                rc = sim_jobs.remote("powerboat", "HEAD", [], ["sim-fes-pong"], cap_minutes=0.0001)
            self.assertEqual(rc, 124)
            self.assertEqual(json.loads(sink.read_text(encoding="utf-8"))["status"], "capped")

    def test_plan_parallelism_budgets_cpus_and_ram(self):
        gib = 1024 ** 2
        pc386_full = sim_jobs.expand_targets(["pc386"], [], tier="full")
        self.assertEqual(sim_jobs.plan_parallelism(pc386_full, 16, 56 * gib), (2, 8))
        self.assertEqual(sim_jobs.plan_parallelism(pc386_full, 16, 20 * gib), (1, 16))
        self.assertEqual(sim_jobs.plan_parallelism(pc386_full, 16, 56 * gib, jobs=8), (8, 2))

        pcxt_full = sim_jobs.expand_targets(["pcxt"], [], tier="full")
        self.assertEqual(sim_jobs.plan_parallelism(pcxt_full, 16, 56 * gib), (4, 4))

        coleco_full = sim_jobs.expand_targets(["coleco"], [], tier="full")
        self.assertEqual(sim_jobs.plan_parallelism(coleco_full, 16, 56 * gib), (8, 2))

        self.assertEqual(sim_jobs.plan_parallelism(["sim-fes-pong"], 16, 56 * gib), (1, 16))

    def test_remote_script_enforces_shared_deadline_and_persists_heartbeat_and_result(self):
        script, run_dir = sim_jobs.remote_script(
            commit="b" * 40,
            host="fes-gcp-burst",
            home="/home/u",
            targets=["sim-fes-pcxt-dos", "sim-fes-pc386"],
            origin="https://github.com/fes-system/fes",
            stamp="20261202T120000Z",
            jobs=2,
            inner_jobs=4,
            cap_minutes=60,
            deadline_epoch=1900000000,
        )
        self.assertRegex(run_dir, r"^/data/projects/fes-sim/runs/bbbbbbbbbbbb-20261202T120000Z-[0-9a-f]{6}$")
        self.assertIn("df --output=avail", script)
        self.assertIn("SIM_DEADLINE_EPOCH=1900000000", script)
        self.assertIn("bounded flock 9", script)
        self.assertIn("bounded git clone", script)
        self.assertIn("bounded git -C", script)
        self.assertIn('bounded bash "$FIRST_WT/scripts/ci_verilator.sh"', script)
        self.assertIn("bounded xargs -P 2", script)
        self.assertIn("export SIM_INNER_JOBS=4", script)
        self.assertIn('rem=$(( SIM_DEADLINE_EPOCH - $(date +%s) ))', script)
        self.assertIn('$SIM_RUN_DIR/heartbeat', script)
        self.assertIn('$SIM_RUN_DIR/result.json', script)
        self.assertIn("unset FES_TOOLCHAIN_CACHE_ROOT CACHE_ROOT", script)
        self.assertNotIn("export FES_TOOLCHAIN_CACHE_ROOT", script)
        self.assertIn("verilator_jobs.py", script)
        self.assertIn("run --stay --label", script)
        with tempfile.TemporaryDirectory() as tmp:
            script_path = Path(tmp) / "remote.sh"
            script_path.write_text(script, encoding="utf-8")
            check = subprocess.run(["bash", "-n", str(script_path)], text=True, capture_output=True)
            self.assertEqual(check.returncode, 0, check.stderr)

            # Extract and exercise the generated verilator wrapper and sitecustomize.py.
            wrap_start = script.index("<<'VERILATOR_WRAP_EOF'\n") + len("<<'VERILATOR_WRAP_EOF'\n")
            wrap_end = script.index("\nVERILATOR_WRAP_EOF\n")
            wrap_path = Path(tmp) / "verilator"
            wrap_path.write_text(script[wrap_start:wrap_end] + "\n", encoding="utf-8")
            wrap_path.chmod(0o755)

            real_verilator = Path(tmp) / "real-verilator"
            real_verilator.write_text("#!/usr/bin/env bash\nprintf '%s\\n' \"$@\"\n", encoding="utf-8")
            real_verilator.chmod(0o755)

            env = dict(os.environ, SIM_INNER_JOBS="4", SIM_REAL_VERILATOR=str(real_verilator))
            clamped = subprocess.check_output(
                [str(wrap_path), "--cc", "--build", "-j", "16", "-j0", "--build-jobs", "12",
                 "--build-jobs=0", "--verilate-jobs=8", "-j", "2", "--version"],
                env=env, text=True,
            ).splitlines()
            self.assertEqual(
                clamped,
                ["--cc", "--build", "-j", "4", "-j4", "--build-jobs", "4",
                 "--build-jobs=4", "--verilate-jobs=4", "-j", "2", "--version"],
            )

            py_start = script.index("<<'SITECUSTOMIZE_EOF'\n") + len("<<'SITECUSTOMIZE_EOF'\n")
            py_end = script.index("\nSITECUSTOMIZE_EOF\n")
            py_dir = Path(tmp) / "py"
            py_dir.mkdir()
            (py_dir / "sitecustomize.py").write_text(script[py_start:py_end] + "\n", encoding="utf-8")
            py_env = dict(os.environ, SIM_INNER_JOBS="4", PYTHONPATH=str(py_dir))
            cpu_out = subprocess.check_output(
                ["python3", "-c", "import os; print(os.cpu_count())"],
                env=py_env, text=True,
            ).strip()
            self.assertEqual(cpu_out, "4")


if __name__ == "__main__":
    unittest.main()
