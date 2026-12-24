"""The burst VM's idle check, run from the provisioning script with fake host state."""
import os
from pathlib import Path
import subprocess
import tempfile
import time
import unittest

PROVISION = Path(__file__).resolve().parents[1] / "scripts/gcp-burst/provision-cloud-shell.sh"


class IdlePoweroffTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        for name in ("tmp", "run", "proc", "bin"):
            (self.root / name).mkdir()
        (self.root / "proc/uptime").write_text("90000.00 1.00\n")
        (self.root / "proc/loadavg").write_text("0.00 0.00 0.00 1/100 1\n")
        (self.root / "proc/locks").write_text("")
        for name, body in {"pgrep": "exit 1", "who": "exit 0", "logger": 'echo "$@"',
                           "systemctl": 'echo "systemctl $@"'}.items():
            tool = self.root / "bin" / name
            tool.write_text(f"#!/bin/sh\n{body}\n")
            tool.chmod(0o755)
        text = PROVISION.read_text().split("<<'IDLE_EOF'\n", 1)[1].split("\nIDLE_EOF\n", 1)[0]
        text = text.replace("/usr/bin/systemctl", "systemctl")
        for name in ("tmp", "run", "proc"):
            text = text.replace(f"/{name}", f"{self.root}/{name}")
        self.script = self.root / "idle.sh"
        self.script.write_text(text)

    def check(self):
        environment = {**os.environ, "PATH": f"{self.root}/bin:{os.environ['PATH']}"}
        return subprocess.run(["bash", str(self.script)], env=environment, check=True,
                              capture_output=True, text=True).stdout

    def stamp(self, age_seconds):
        path = self.root / "tmp/fes-keepawake"
        path.touch()
        when = time.time() - age_seconds
        os.utime(path, (when, when))

    def test_powers_off_on_the_third_idle_check(self):
        self.assertNotIn("systemctl", self.check() + self.check())
        self.assertIn("systemctl poweroff", self.check())

    def test_a_recent_keepawake_stamp_keeps_the_host_up(self):
        self.stamp(3 * 3600)
        for _ in range(4):
            self.assertIn("busy: recent", self.check())

    def test_a_leftover_keepawake_stamp_no_longer_counts(self):
        self.stamp(5 * 3600)
        self.assertIn("idle check 1/3", self.check())


if __name__ == "__main__":
    unittest.main()
