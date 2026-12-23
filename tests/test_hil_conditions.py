from __future__ import annotations

import json
import os
from pathlib import Path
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

import hil_conditions as conditions  # noqa: E402


def block(uptime, user, idle, sent, connections=(), processes=(), quiet=()):
    return [f"T {uptime}", f"S cpu {user} 0 0 {idle} 0 0 0 0 0 0", "L 0.50 0.40 0.30 1/90 1200",
            "N lo 5 0 0 0 0 0 0 0 5 0", f"N eth0 100 0 0 0 0 0 0 0 {sent} 0",
            *(f"Q {until} job" for until in quiet),
            *(f"C {local} {remote}" for local, remote in connections),
            *(f"P {pid} {ticks} {name}" for pid, ticks, name in processes), "E"]


def ss_output(received):
    return ("ESTAB 0 0 192.168.10.202:42416 192.168.10.20:8182 users:((\"fogcast-api\",pid=77,fd=13))\n"
            f"\t cubic wscale:7,7 bytes_sent:900 bytes_acked:901 bytes_received:{received} segs_out:1\n"
            "FIN-WAIT-2 0 0 192.168.10.202:47576 192.168.10.20:22\n\t cubic bytes_received:5\n")


class KitConditionsTests(unittest.TestCase):
    def test_kit_samples(self) -> None:
        samples = conditions.KitSamples()
        feed = lambda lines: [row for row in map(samples.feed, lines) if row]  # noqa: E731
        self.assertEqual(feed(["A 192.168.10.202 5000 192.168.10.20 22"]), [])
        first, = feed(block(10, 100, 900, 1000, processes=[(7, 50, "mister-runtime")]))
        self.assertIsNone(first["cpu_percent"])
        row, = feed(block(15, 200, 1200, 5_001_000, processes=[(7, 90, "mister-runtime"), (9, 20, "scan")],
                          connections=[("140AA8C0:1FF6", "CA0AA8C0:9C40"),    # the host itself
                                       ("140AA8C0:1F90", "A60AA8C0:9C41"),    # another machine
                                       ("0100007F:1FF6", "0100007F:9C42")]))
        self.assertEqual((row["cpu_percent"], row["sent_bps"]), (25.0, 1_000_000))
        self.assertEqual(row["busiest"], [{"name": "mister-runtime", "cpu_percent": 10.0},
                                          {"name": "scan", "cpu_percent": 5.0}])
        self.assertEqual(row["other_connections"], [{"remote": "192.168.10.166", "port": 8080}])

    def test_reboot_gives_no_false_rates(self) -> None:
        samples = conditions.KitSamples()
        rows = [row for line in block(500, 100, 900, 9000) + ["T 3", "S cpu", "E"] + block(5, 10, 20, 50)
                if (row := samples.feed(line))]
        self.assertEqual([row["cpu_percent"] for row in rows], [None, None])

    def test_quiet_mode_is_recorded(self) -> None:
        samples, rows = conditions.KitSamples(), []
        for lines in (block(10, 1, 9, 0, quiet=[90]), block(15, 2, 18, 0, quiet=[90]), block(20, 3, 27, 0, quiet=[19])):
            rows += [{"time": "t", "source": "kit", **row} for row in map(samples.feed, lines) if row]
        self.assertEqual([row["quiet"] for row in rows], [True, True, False])
        self.assertIn("quiet mode in 2 of 3 samples", conditions.summarise(rows, "CBL", 5)["summary"])

    def test_addresses(self) -> None:
        self.assertEqual(conditions._address("A60AA8C0:1F90"), ("192.168.10.166", 8080))
        self.assertEqual(conditions._address("0000000000000000FFFF0000A60AA8C0:1F90"), ("192.168.10.166", 8080))
        self.assertEqual(conditions._address("00000000000000000000000001000000:0016"),
                         ("0000:0000:0000:0000:0000:0000:0000:0001", 22))

    def test_a_stream_is_named_in_the_summary(self) -> None:
        rates, rows = conditions.HostRates(), []
        for second, received in ((0, 1_000_000), (5, 14_000_000), (10, 27_000_000)):
            rows.append({"time": f"t{second}", "source": "host", "load": 1.0,
                         "connections": rates.update(second, conditions.parse_ss(ss_output(received)))})
        self.assertIsNone(rows[0]["connections"][0]["from_kit_bps"])
        result = conditions.summarise(rows, "CBL", 5)
        client, = result["host_connections"]
        self.assertEqual((client["program"], client["from_kit_peak_bps"], client["stream_samples"]),
                         ("fogcast-api", 2_600_000, 2))
        self.assertIn("no samples from the kit itself", result["summary"])
        self.assertIn("streams: fogcast-api up to 2.60 MB/s in 2 of 3 samples", result["summary"])

    def test_nothing_sampled_is_not_reported_as_quiet(self) -> None:
        self.assertIn("streams: not checked", conditions.summarise([], "CBL", 5)["summary"])


class RecorderProcessTests(unittest.TestCase):
    def setUp(self) -> None:
        tmp = tempfile.TemporaryDirectory(prefix="fes-conditions-")
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.kssh = self.root / "kssh"
        # Runs the real kit loop here, and keeps kssh's own cleanup after ssh ends.
        self.kssh.write_text(f"#!/bin/sh\ntouch {self.root}/known-hosts\n"
                             "SSH_CONNECTION='127.0.0.1 1 127.0.0.1 22' sh -c \"$2\"\n"
                             f"rm {self.root}/known-hosts\n")
        self.kssh.chmod(0o755)

    def start(self, pid: int) -> subprocess.Popen:
        code = ("import sys; import hil_conditions as c; c.INTERVAL_SECONDS = 0.2; "
                "c.Recorder.__init__.__defaults__ = (0.2, 0.2); sys.exit(c.main())")
        process = subprocess.Popen(
            [sys.executable, "-c", code, "--kit", "CBL", "--out", str(self.root / "out"), "--while-pid", str(pid)],
            env={**os.environ, "PYTHONPATH": str(SCRIPTS_POWERBOAT), "DE25_KSSH": str(self.kssh)},
            stdout=subprocess.PIPE, text=True)
        self.addCleanup(process.stdout.close)
        self.addCleanup(process.wait)
        self.addCleanup(process.kill)
        return process

    def wait_for_kit_rows(self) -> None:
        samples = self.root / "out/samples.jsonl"
        deadline = time.monotonic() + 20
        while time.monotonic() < deadline:
            if samples.is_file() and samples.read_text().count('"source":"kit"') >= 3:
                return
            time.sleep(0.05)
        self.fail("no kit samples")

    def check_finished(self, process: subprocess.Popen) -> None:
        self.assertEqual(process.wait(timeout=15), 0)
        result = json.loads((self.root / "out/conditions.json").read_text())
        self.assertGreaterEqual(result["kit_samples"], 3)
        self.assertIsNotNone(result["kit_cpu_percent"])
        self.assertIn("kit CPU", process.stdout.read())
        self.assertFalse((self.root / "known-hosts").exists())

    def test_ends_with_the_job_even_if_it_was_killed(self) -> None:
        job = subprocess.Popen(["sleep", "60"])
        self.addCleanup(job.wait)
        self.addCleanup(job.kill)
        process = self.start(job.pid)
        self.wait_for_kit_rows()
        self.assertIsNone(process.poll())
        job.kill()
        job.wait()
        self.check_finished(process)

    def test_ends_when_told(self) -> None:
        process = self.start(os.getpid())
        self.wait_for_kit_rows()
        process.send_signal(signal.SIGTERM)
        self.check_finished(process)


if __name__ == "__main__":
    unittest.main()
