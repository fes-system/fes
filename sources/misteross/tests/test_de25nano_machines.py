"""DE25 Spectrum, Atari ST, C64 and PC/XT derivation guards and standard-shell simulations."""
from contextlib import contextmanager
import ctypes
from dataclasses import dataclass
import importlib.util
import os
from pathlib import Path
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import unittest

from scripts import verilator_config

BOARD = Path(__file__).resolve().parents[1] / "boards/de25nano"
TOOLS = shutil.which("verilator") and shutil.which("c++")


def suite(name, directory):
    spec = importlib.util.spec_from_file_location(name, BOARD / directory / "test_build.py")
    result = importlib.util.module_from_spec(spec)
    sys.modules[name] = result
    spec.loader.exec_module(result)
    return result.Derivations


SpectrumDerivations = suite("de25_spectrum_build_tests", "spectrum")
AtariSTDerivations = suite("de25_atari_st_build_tests", "atari-st")
C64Derivations = suite("de25_c64_build_tests", "c64")
PCXTDerivations = suite("de25_pcxt_build_tests", "pcxt")


@dataclass(frozen=True)
class SimulationRunResult:
    returncode: int | None
    elapsed: float
    timed_out: bool
    stdout: str
    stderr: str


def _is_zombie_pid(pid: int) -> bool:
    try:
        stat = Path(f"/proc/{pid}/stat").read_text(encoding="utf-8", errors="replace")
    except OSError:
        return False
    after = stat.rsplit(")", 1)
    return len(after) == 2 and after[1].lstrip().startswith("Z")


def _pgid_has_live_process(pgid: int) -> bool:
    try:
        os.killpg(pgid, 0)
    except ProcessLookupError:
        return False
    proc_root = Path("/proc")
    if proc_root.is_dir():
        found_any = False
        for entry in proc_root.iterdir():
            if not entry.name.isdigit():
                continue
            try:
                stat = (entry / "stat").read_text(encoding="utf-8", errors="replace")
            except OSError:
                continue
            after = stat.rsplit(")", 1)
            if len(after) != 2:
                continue
            fields = after[1].split()
            if len(fields) >= 3 and fields[2] == str(pgid):
                found_any = True
                if fields[0] != "Z":
                    return True
        if found_any:
            return False
    return True


@contextmanager
def _child_subreaper():
    """Adopt orphaned grandchildren in the test process when supported by Linux prctl."""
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


def _stop_and_reap_process_group(proc: subprocess.Popen, grace_seconds: float) -> None:
    """Terminate then kill only the owned process group rooted at proc.pid, and reap proc."""
    try:
        if proc.poll() is None:
            try:
                os.kill(proc.pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
            try:
                proc.wait(timeout=grace_seconds)
            except subprocess.TimeoutExpired:
                pass
        try:
            os.killpg(proc.pid, signal.SIGTERM)
        except ProcessLookupError:
            pass
        deadline = time.monotonic() + 1.0
        while time.monotonic() < deadline and _pgid_has_live_process(proc.pid):
            time.sleep(0.05)
        try:
            os.killpg(proc.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
        for _ in range(40):
            if not _pgid_has_live_process(proc.pid):
                break
            time.sleep(0.05)
    finally:
        if proc.poll() is None:
            try:
                proc.kill()
            except ProcessLookupError:
                pass
        proc.wait()


def run_owned_simulation(command: list[str], cwd: Path, timeout: float,
                         *, grace_seconds: float = 5.0) -> SimulationRunResult:
    """Run a simulation driver in its own process group and preserve partial logs on timeout."""
    started = time.monotonic()
    with tempfile.TemporaryDirectory(prefix="fes-sim-logs-") as log_dir:
        out_path = Path(log_dir) / "stdout.log"
        err_path = Path(log_dir) / "stderr.log"
        with out_path.open("w+", encoding="utf-8", errors="replace") as out_f, \
                err_path.open("w+", encoding="utf-8", errors="replace") as err_f:
            proc = subprocess.Popen(command, cwd=cwd, stdout=out_f, stderr=err_f, start_new_session=True)
            timed_out = False
            try:
                proc.wait(timeout=timeout)
            except subprocess.TimeoutExpired:
                timed_out = True
                _stop_and_reap_process_group(proc, grace_seconds=grace_seconds)
            except BaseException:
                _stop_and_reap_process_group(proc, grace_seconds=grace_seconds)
                raise
        elapsed = time.monotonic() - started
        stdout = out_path.read_text(encoding="utf-8", errors="replace")
        stderr = err_path.read_text(encoding="utf-8", errors="replace")
        return SimulationRunResult(
            returncode=None if timed_out else proc.returncode,
            elapsed=elapsed,
            timed_out=timed_out,
            stdout=stdout,
            stderr=stderr,
        )


class MachineSimulationTests(unittest.TestCase):
    def simulate(self, directory, timeout):
        res = run_owned_simulation([sys.executable, "sim.py"], BOARD / directory, timeout)
        if res.timed_out:
            self.fail(
                f"{directory}/sim.py timed out after {res.elapsed:.2f}s (limit={timeout}s)\n"
                f"stdout tail:\n{res.stdout[-4000:]}\nstderr tail:\n{res.stderr[-4000:]}"
            )
        self.assertEqual(
            res.returncode,
            0,
            f"{directory}/sim.py exited {res.returncode} after {res.elapsed:.2f}s\n"
            f"stdout tail:\n{res.stdout[-4000:]}\nstderr tail:\n{res.stderr[-4000:]}",
        )

    @unittest.skipUnless(TOOLS, "requires Verilator and C++")
    def test_spectrum_models_on_the_standard_shell(self):
        self.simulate("spectrum", 1800)

    @unittest.skipUnless(TOOLS, "requires Verilator and C++")
    def test_atari_st_on_the_standard_shell(self):
        self.simulate("atari-st", 2400)

    @unittest.skipUnless(TOOLS, "requires Verilator and C++")
    def test_c64_diagnostic_on_the_standard_shell(self):
        self.simulate("c64", 2400)

    @unittest.skipUnless(TOOLS, "requires Verilator and C++")
    def test_pcxt_on_the_standard_shell(self):
        self.simulate("pcxt", 3600)

    @unittest.skipUnless(TOOLS, "requires Verilator and C++")
    # The waiver's reach can only be measured where the rule exists (Verilator 5.054).
    @unittest.skipUnless(TOOLS and verilator_config.knows("verilator", "PROCASSINIT"), "requires a Verilator with PROCASSINIT")
    def test_pcxt_video_keeps_procassinit_for_other_signals(self):
        # Mutation check: the real DE25 mailbox's power-on values are waived,
        # but a new initialized register in the same generated file must fail.
        board = BOARD / "pcxt"
        root = BOARD.parents[1]
        pcxt, common = root / "cores/fes-pcxt", root / "cores/fes-common"
        spec = importlib.util.spec_from_file_location("pcxt_lint_derive", board / "derive.py")
        derive = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(derive)
        source = derive.retarget_video((pcxt / "rtl/pcxt_video.sv").read_bytes())[0]
        before = b"reg [10:0] horizontal;"
        self.assertEqual(source.count(before), 1)
        with tempfile.TemporaryDirectory(prefix="de25-pcxt-lint-") as tmp:
            video = Path(tmp) / "pcxt_video_de25.sv"
            video.write_bytes(source.replace(before, b"reg [10:0] horizontal = 0;"))
            result = subprocess.run([
                "verilator", "--lint-only", "-Wall", "-Wno-WIDTHEXPAND", "-Wno-DECLFILENAME",
                "--timescale-override", "1ns/1ps", str(pcxt / "sim/cpu.vlt"), str(board / "video.vlt"),
                "--top-module", "video_top", "-I" + str(common / "generated"),
                str(common / "rtl/coleco_video_dpram.v"), str(common / "rtl/fes_video_part_direct.v"),
                str(common / "rtl/fes_video_part_scanlines.v"), str(video),
                str(pcxt / "rtl/pcxt_video_output.sv"), str(pcxt / "sim/video_top.sv"),
            ], cwd=root, capture_output=True, text=True, timeout=60)
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("%Warning-PROCASSINIT", result.stderr)
        self.assertIn("'horizontal'", result.stderr)


class SimulationCleanupTests(unittest.TestCase):
    @staticmethod
    def _wait_pid_file(path: Path, timeout: float = 5.0) -> int:
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            if path.exists():
                text = path.read_text().strip()
                if text:
                    return int(text)
            time.sleep(0.05)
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
            if _is_zombie_pid(pid):
                # Re-try nonblocking waitpid if adopted, otherwise accept PID-1 zombie in minimal containers.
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
        self.assertTrue(_is_zombie_pid(pid), f"owned child pid {pid} is still alive")

    def test_timeout_stops_and_reaps_owned_tree_without_touching_unrelated_process(self):
        with _child_subreaper():
            control = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"],
                                       start_new_session=True)
            try:
                for ignore_sigterm in (False, True):
                    with self.subTest(ignore_sigterm=ignore_sigterm), tempfile.TemporaryDirectory() as tmp:
                        tmp_path = Path(tmp)
                        pid_file = tmp_path / "grandchild.pid"
                        driver = tmp_path / "driver.py"
                        driver.write_text(
                            "import pathlib, signal, subprocess, sys, time\n"
                            f"if {ignore_sigterm!r}:\n"
                            "    signal.signal(signal.SIGTERM, signal.SIG_IGN)\n"
                            "else:\n"
                            "    signal.signal(signal.SIGTERM, lambda s, f: sys.exit(143))\n"
                            "print('[phase] mock-build: ok in 0.01s', flush=True)\n"
                            "print('[phase] mock-sim: start', flush=True)\n"
                            "child = subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(60)'])\n"
                            f"pathlib.Path({str(pid_file)!r}).write_text(str(child.pid))\n"
                            "child.wait()\n"
                        )
                        res = run_owned_simulation(
                            [sys.executable, str(driver)],
                            tmp_path,
                            timeout=0.5,
                            grace_seconds=0.3,
                        )
                        self.assertTrue(res.timed_out)
                        self.assertIsNone(res.returncode)
                        self.assertIn("[phase] mock-build: ok in 0.01s", res.stdout)
                        self.assertIn("[phase] mock-sim: start", res.stdout)
                        grandchild_pid = self._wait_pid_file(pid_file)
                        self._assert_terminated(grandchild_pid)
                        self.assertIsNone(control.poll())
            finally:
                if control.poll() is None:
                    control.kill()
                    control.wait()

    def test_c64_and_pcxt_run_phase_reports_timing_and_reaps_child_on_sigterm(self):
        for subdir in ("c64", "pcxt"):
            sim_path = BOARD / subdir / "sim.py"
            with self.subTest(board=subdir), tempfile.TemporaryDirectory() as tmp:
                tmp_path = Path(tmp)
                spec = importlib.util.spec_from_file_location(f"de25_{subdir}_sim_test", sim_path)
                mod = importlib.util.module_from_spec(spec)
                spec.loader.exec_module(mod)
                mod.run_phase(f"{subdir}-ok", [sys.executable, "-c", "print('ok')"])

                pid_file = tmp_path / "child.pid"
                runner = tmp_path / "run_child.py"
                runner.write_text(
                    "import importlib.util, pathlib, sys\n"
                    f"spec = importlib.util.spec_from_file_location('sim', {str(sim_path)!r})\n"
                    "mod = importlib.util.module_from_spec(spec)\n"
                    "spec.loader.exec_module(mod)\n"
                    "mod.install_signal_handlers()\n"
                    "try:\n"
                    "    mod.run_phase('mock-sim', [sys.executable, '-c', "
                    f"\"import os, pathlib, time; pathlib.Path({str(pid_file)!r}).write_text(str(os.getpid())); time.sleep(60)\"])\n"
                    "except mod._Terminated as exc:\n"
                    "    raise SystemExit(128 + exc.signum)\n"
                )
                # Leave start_new_session=False so runner is not its own group leader,
                # exercising sim.py's isolated child process-group teardown directly.
                proc = subprocess.Popen(
                    [sys.executable, str(runner)],
                    stdout=subprocess.PIPE,
                    stderr=subprocess.PIPE,
                    text=True,
                )
                try:
                    child_pid = self._wait_pid_file(pid_file)
                    proc.terminate()
                    stdout, stderr = proc.communicate(timeout=10)
                    self.assertEqual(proc.returncode, 128 + signal.SIGTERM, stdout + stderr)
                    self.assertIn("[phase] mock-sim: start", stdout)
                    self.assertIn("[phase] mock-sim: aborted after", stderr)
                    self._assert_terminated(child_pid)
                finally:
                    if proc.poll() is None:
                        proc.kill()
                        proc.wait()
