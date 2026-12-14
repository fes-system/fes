"""Unit tests for the phase-budgeted ZX81 native proof runner."""
from __future__ import annotations

from contextlib import contextmanager
import ctypes
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest

from zx81_proof_runner import format_diagnostics, is_zombie_pid, run_proof_with_phase_budgets


@contextmanager
def _child_subreaper():
    """Adopt orphaned grandchildren in the test process when supported on Linux."""
    PR_SET_CHILD_SUBREAPER = 36
    prctl = None
    if sys.platform.startswith("linux"):
        try:
            libc = ctypes.CDLL(None)
            candidate = libc.prctl
            if candidate(PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) == 0:
                prctl = candidate
        except (OSError, AttributeError):
            prctl = None
    try:
        yield
    finally:
        if prctl is not None:
            while True:
                try:
                    pid, _ = os.waitpid(-1, os.WNOHANG)
                except ChildProcessError:
                    break
                if pid == 0:
                    break
            prctl(PR_SET_CHILD_SUBREAPER, 0, 0, 0, 0)


class ZX81ProofRunnerTests(unittest.TestCase):
    @staticmethod
    def _wait_pid_file(path: Path, timeout: float = 5.0) -> int:
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            if path.is_file():
                text = path.read_text().strip()
                if text:
                    return int(text)
            time.sleep(0.02)
        raise AssertionError(f"grandchild pid file was not written: {path}")

    def _assert_terminated(self, pid: int) -> None:
        deadline = time.monotonic() + 2.0
        while time.monotonic() < deadline:
            try:
                waited, _ = os.waitpid(pid, os.WNOHANG)
                if waited == pid:
                    break
            except ChildProcessError:
                pass
            try:
                os.kill(pid, 0)
            except ProcessLookupError:
                return
            if is_zombie_pid(pid):
                try:
                    waited, _ = os.waitpid(pid, os.WNOHANG)
                    if waited == pid:
                        break
                except ChildProcessError:
                    return
            time.sleep(0.02)
        try:
            os.kill(pid, 0)
        except ProcessLookupError:
            return
        self.assertTrue(is_zombie_pid(pid), f"owned child pid {pid} is still alive")

    def test_slow_cold_build_does_not_consume_scenario_budget(self):
        scenarios = ("alpha", "beta")
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            output_dir = root / "proof"
            mock_proof = root / "mock_proof.py"
            mock_proof.write_text(
                "import pathlib, time\n"
                f"out = pathlib.Path({str(output_dir)!r})\n"
                "logs = out / 'logs'; logs.mkdir(parents=True, exist_ok=True)\n"
                "obj = out / 'obj'; obj.mkdir(parents=True, exist_ok=True)\n"
                "time.sleep(0.45)\n"
                "(obj / 'Vfes_mock').write_text('rtl')\n"
                "(logs / 'rtl-build.log').write_text('rtl built\\n')\n"
                "time.sleep(0.15)\n"
                "(out / 'client-native').write_text('native')\n"
                "(logs / 'native-build.log').write_text('native built\\n')\n"
                "for sc in ('alpha', 'beta'):\n"
                "    (logs / f'native-{sc}-server.log').write_text(f'{sc} server\\n')\n"
                "    time.sleep(0.05)\n"
                "    (logs / f'native-{sc}-client.log').write_text(f'{sc} client\\n')\n"
                "print('{\"status\": \"passed\", \"cases\": 2}')\n"
            )
            # Build takes ~0.60s > scenario_timeout=0.35s, yet total build < build_timeout=2.0s.
            res = run_proof_with_phase_budgets(
                [sys.executable, str(mock_proof)],
                cwd=root,
                output_dir=output_dir,
                server_binary_rel="obj/Vfes_mock",
                scenarios=scenarios,
                build_timeout=2.0,
                scenario_timeout=0.35,
                poll_interval=0.05,
            )
            self.assertFalse(res.timed_out, format_diagnostics(res, output_dir))
            self.assertEqual(res.returncode, 0, format_diagnostics(res, output_dir))
            self.assertIsNotNone(res.rtl_build_s)
            self.assertGreaterEqual(res.rtl_build_s, 0.35)
            self.assertIsNotNone(res.native_build_s)
            self.assertIsNotNone(res.scenarios_s)
            self.assertLess(res.scenarios_s, 0.35)
            self.assertEqual(res.completed_scenarios, scenarios)
            self.assertEqual(res.pending_scenarios, ())

    def test_timeout_during_rtl_build_stops_tree_and_reports_phase_tail(self):
        with _child_subreaper():
            control = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"],
                                       start_new_session=True)
            try:
                with tempfile.TemporaryDirectory() as tmp:
                    root = Path(tmp)
                    output_dir = root / "proof"
                    pid_file = root / "rtl_child.pid"
                    mock_proof = root / "mock_proof.py"
                    mock_proof.write_text(
                        "import pathlib, signal, subprocess, sys\n"
                        "signal.signal(signal.SIGTERM, signal.SIG_IGN)\n"
                        f"out = pathlib.Path({str(output_dir)!r})\n"
                        "logs = out / 'logs'; logs.mkdir(parents=True, exist_ok=True)\n"
                        "print('starting cold verilator compile', flush=True)\n"
                        "child = subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(60)'])\n"
                        f"pathlib.Path({str(pid_file)!r}).write_text(str(child.pid))\n"
                        "child.wait()\n"
                    )
                    res = run_proof_with_phase_budgets(
                        [sys.executable, str(mock_proof)],
                        cwd=root,
                        output_dir=output_dir,
                        server_binary_rel="obj/Vfes_mock",
                        scenarios=("alpha",),
                        build_timeout=0.3,
                        scenario_timeout=1.0,
                        poll_interval=0.05,
                        grace_seconds=0.2,
                    )
                    self.assertTrue(res.timed_out)
                    self.assertEqual(res.timeout_phase, "rtl-build")
                    child_pid = self._wait_pid_file(pid_file)
                    self._assert_terminated(child_pid)
                    self.assertIsNone(control.poll())
                    diag = format_diagnostics(res, output_dir)
                    self.assertIn("timed out in phase rtl-build", diag)
                    self.assertIn("starting cold verilator compile", diag)
            finally:
                if control.poll() is None:
                    control.kill()
                    control.wait()

    def test_timeout_during_scenario_reaps_tree_and_distinguishes_phases(self):
        scenarios = ("alpha", "beta", "gamma")
        with _child_subreaper(), tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            output_dir = root / "proof"
            pid_file = root / "sim_child.pid"
            mock_proof = root / "mock_proof.py"
            mock_proof.write_text(
                "import pathlib, subprocess, sys, time\n"
                f"out = pathlib.Path({str(output_dir)!r})\n"
                "logs = out / 'logs'; logs.mkdir(parents=True, exist_ok=True)\n"
                "obj = out / 'obj'; obj.mkdir(parents=True, exist_ok=True)\n"
                "(obj / 'Vfes_mock').write_text('rtl')\n"
                "(logs / 'rtl-build.log').write_text('rtl ok\\n')\n"
                "(out / 'client-native').write_text('native')\n"
                "(logs / 'native-build.log').write_text('native ok\\n')\n"
                "(logs / 'native-alpha-server.log').write_text('alpha srv\\n')\n"
                "(logs / 'native-alpha-client.log').write_text('alpha ok\\n')\n"
                "(logs / 'native-beta-server.log').write_text('beta stuck waiting ack\\n')\n"
                "child = subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(60)'])\n"
                f"pathlib.Path({str(pid_file)!r}).write_text(str(child.pid))\n"
                "child.wait()\n"
            )
            res = run_proof_with_phase_budgets(
                [sys.executable, str(mock_proof)],
                cwd=root,
                output_dir=output_dir,
                server_binary_rel="obj/Vfes_mock",
                scenarios=scenarios,
                build_timeout=2.0,
                scenario_timeout=0.35,
                poll_interval=0.05,
                grace_seconds=0.2,
            )
            self.assertTrue(res.timed_out)
            self.assertEqual(res.timeout_phase, "scenario:beta:client-or-server")
            self.assertEqual(res.completed_scenarios, ("alpha",))
            self.assertEqual(res.active_scenario, "beta")
            self.assertEqual(res.pending_scenarios, ("gamma",))
            child_pid = self._wait_pid_file(pid_file)
            self._assert_terminated(child_pid)
            diag = format_diagnostics(res, output_dir)
            self.assertIn("timed out in phase scenario:beta:client-or-server", diag)
            self.assertIn("beta stuck waiting ack", diag)
            self.assertIn("completed_scenarios=['alpha'] active_scenario=beta pending_scenarios=['gamma']", diag)

    def test_nonzero_exit_reports_build_and_scenario_timings_and_logs(self):
        scenarios = ("alpha", "beta")
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            output_dir = root / "proof"
            mock_proof = root / "mock_proof.py"
            mock_proof.write_text(
                "import pathlib, sys, time\n"
                f"out = pathlib.Path({str(output_dir)!r})\n"
                "logs = out / 'logs'; logs.mkdir(parents=True, exist_ok=True)\n"
                "obj = out / 'obj'; obj.mkdir(parents=True, exist_ok=True)\n"
                "time.sleep(0.05)\n"
                "(obj / 'Vfes_mock').write_text('rtl')\n"
                "(logs / 'rtl-build.log').write_text('rtl compile ok\\n')\n"
                "(out / 'client-native').write_text('native')\n"
                "(logs / 'native-build.log').write_text('native compile ok\\n')\n"
                "(logs / 'native-alpha-server.log').write_text('server socket failed\\n')\n"
                "print('DE25 ZX81 client proof failed: RTL server did not start', file=sys.stderr)\n"
                "raise SystemExit(1)\n"
            )
            res = run_proof_with_phase_budgets(
                [sys.executable, str(mock_proof)],
                cwd=root,
                output_dir=output_dir,
                server_binary_rel="obj/Vfes_mock",
                scenarios=scenarios,
                build_timeout=2.0,
                scenario_timeout=1.0,
                poll_interval=0.05,
            )
            self.assertFalse(res.timed_out)
            self.assertEqual(res.returncode, 1)
            self.assertEqual(res.active_scenario, "alpha")
            self.assertEqual(res.pending_scenarios, ("beta",))
            diag = format_diagnostics(res, output_dir)
            self.assertIn("proof exited rc=1", diag)
            self.assertIn("rtl compile ok", diag)
            self.assertIn("native compile ok", diag)
            self.assertIn("server socket failed", diag)
            self.assertIn("RTL server did not start", diag)


if __name__ == "__main__":
    unittest.main()
