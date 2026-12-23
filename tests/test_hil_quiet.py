from __future__ import annotations

import os
from pathlib import Path
import select
import signal
import subprocess
import sys
import tempfile
import time
import unittest


ROOT = Path(__file__).resolve().parents[1]
SCRIPTS_POWERBOAT = ROOT / "scripts/powerboat"
if str(SCRIPTS_POWERBOAT) not in sys.path:
    sys.path.insert(0, str(SCRIPTS_POWERBOAT))

import hil_quiet as quiet  # noqa: E402


class HilQuietTests(unittest.TestCase):
    def setUp(self) -> None:
        tmp = tempfile.TemporaryDirectory(prefix="fes-quiet-")
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.file = self.root / "run/quiet"
        self.file.parent.mkdir()
        self.ready = self.root / "run/quiet-ready"
        self.ready.write_text(f"{os.getpid()}\n")
        self.kssh = self.root / "kssh"
        # Runs the kit's script here, as `kssh KIT -i SCRIPT`. bash stands in
        # for the kit's shell because dash cannot time out a read.
        self.kssh.write_text("#!/bin/bash\n"
                             f"echo $$ >> {self.root}/sessions\n"
                             f"exec bash -c \"${{3//\\/run\\/fogcast/{str(self.root).replace('/', chr(92) + '/')}\\/run}}\"\n")
        self.kssh.chmod(0o755)

    def start(self, pid: int, name: str = "psx-frames", confirmed: bool = True) -> subprocess.Popen:
        code = ("import sys; import hil_quiet as q; q.RENEW_SECONDS = 1.1; q.RETRY_SECONDS = 0.2; sys.exit(q.main())")
        process = subprocess.Popen(
            [sys.executable, "-c", code, "--kit", "CBL", "--name", name, "--while-pid", str(pid)],
            env={**os.environ, "PYTHONPATH": str(SCRIPTS_POWERBOAT), "DE25_KSSH": str(self.kssh)},
            stdout=subprocess.PIPE, text=True)
        self.addCleanup(process.stdout.close)
        self.addCleanup(process.wait)
        self.addCleanup(process.kill)
        if confirmed:
            self.assertEqual(process.stdout.readline(), "quiet\n")
        return process

    def until(self, condition, why: str) -> None:
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline:
            if condition():
                return
            time.sleep(0.05)
        self.fail(why)

    def test_end_is_near_and_keeps_moving(self) -> None:
        process = self.start(os.getpid())
        end, name = self.file.read_text().split(" ", 1)
        ahead = int(end) - float(Path("/proc/uptime").read_text().split()[0])
        self.assertEqual(name, "psx-frames\n")
        self.assertTrue(80 < ahead <= quiet.QUIET_SECONDS, ahead)
        self.until(lambda: int(self.file.read_text().split()[0]) > int(end), "the end did not move")
        process.send_signal(signal.SIGTERM)
        self.assertEqual(process.wait(timeout=15), 0)
        self.assertFalse(self.file.exists())

    def test_ends_with_a_killed_job(self) -> None:
        job = subprocess.Popen(["sleep", "60"])
        self.addCleanup(job.wait)
        self.addCleanup(job.kill)
        process = self.start(job.pid)
        job.kill()
        job.wait()
        self.assertEqual(process.wait(timeout=15), 0)
        self.assertFalse(self.file.exists())

    def test_ends_when_the_keeper_is_killed(self) -> None:
        process = self.start(os.getpid())
        process.kill()
        self.until(lambda: not self.file.exists(), "quiet mode outlived its keeper")

    def test_comes_back_after_a_lost_session(self) -> None:
        self.start(os.getpid())
        first = int((self.root / "sessions").read_text().split()[0])
        os.kill(first, signal.SIGKILL)
        self.file.unlink()
        self.until(self.file.exists, "quiet mode did not come back")

    def test_not_confirmed_until_the_kits_agent_obeys(self) -> None:
        for missing in ("", "999999999\n"):  # older software, or an agent that has ended
            with self.subTest(missing=missing):
                self.ready.write_text(missing)
                process = self.start(os.getpid(), confirmed=False)
                self.until(self.file.exists, "no file")
                self.assertFalse(select.select([process.stdout], [], [], 2)[0])
                self.ready.write_text(f"{os.getpid()}\n")
                self.assertEqual(process.stdout.readline(), "quiet\n")
                process.send_signal(signal.SIGTERM)
                self.assertEqual(process.wait(timeout=15), 0)

    def test_name_cannot_run_anything_on_the_kit(self) -> None:
        script = quiet.kit_script("a\"; reboot; $(reboot) `reboot`\n%")
        self.assertIn('+ 90)) a reboot reboot reboot"', script)
        self.assertIn("a test job", quiet.kit_script("$()"))


if __name__ == "__main__":
    unittest.main()
