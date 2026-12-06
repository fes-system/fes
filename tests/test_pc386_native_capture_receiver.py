"""Host-only coverage of the buffered socket-to-file capture receiver."""
import hashlib
import importlib.util
import json
from pathlib import Path
import shlex
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest

SCRIPT = Path(__file__).resolve().parents[1] / "scripts/pc386_native_capture_receiver.py"
spec = importlib.util.spec_from_file_location("pc386_native_capture_receiver", SCRIPT)
receiver = importlib.util.module_from_spec(spec)
spec.loader.exec_module(receiver)
BLOCK = bytes(range(256)) * 256


class SpoolTests(unittest.TestCase):
    def test_slow_partial_writes_fill_pool_and_preserve_bytes(self):
        accepted = []

        def write(data):
            if not accepted:
                time.sleep(.30)
            size = min(len(data), 32821)
            accepted.append(bytes(data[:size]))
            return size

        spool = receiver.Spool(write, lambda: None, slots=4, chunk=len(BLOCK))
        payload = BLOCK * 40 + b"bounded tail"
        sender, reader = socket.socketpair()

        def send():
            with sender:
                sender.sendall(payload)

        worker = threading.Thread(target=send)
        worker.start()
        try:
            with reader:
                spool.receive(reader, time.monotonic() + 5)
        finally:
            spool.cancel()
            worker.join(2)
        self.assertEqual(b"".join(accepted), payload)
        self.assertEqual(spool.stats["queue_peak_bytes"], 4 * len(BLOCK))
        self.assertGreaterEqual(spool.stats["queue_wait_calls"], 1)
        self.assertGreaterEqual(spool.stats["writer_over_250ms"], 1)
        self.assertEqual(spool.stats["received"], len(payload))
        self.assertEqual(spool.stats["written"], len(payload))

    def test_idle_stream_times_out_and_releases_writer(self):
        sender, reader = socket.socketpair()
        spool = receiver.Spool(len, lambda: None, slots=2, chunk=len(BLOCK))
        with sender, reader:
            try:
                with self.assertRaises(TimeoutError):
                    spool.receive(reader, time.monotonic() + 4, idle=.3)
            finally:
                spool.cancel()
                spool.worker.join(2)
        self.assertFalse(spool.worker.is_alive())


@unittest.skipUnless(sys.platform.startswith("linux") and shutil.which("ip"),
                     "receiver uses Linux ip route and fdatasync")
class ReceiverTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.folder = Path(folder.name)
        self.wrapper = self.folder / "loopback-sender"
        self.wrapper.write_text("""#!/usr/bin/env python3
from pathlib import Path
import shlex
import socket
import sys
import time

args = shlex.split(sys.argv[1])
assert args[-3] == "--tcp-output" and args[-2] == "127.0.0.1"
with socket.create_connection((args[-2], int(args[-1])), timeout=5) as stream:
    if args[0] == "idle":
        Path(args[1]).touch()
        time.sleep(30)
    else:
        block = bytes(range(256)) * 8192
        for _ in range(48):
            stream.sendall(block)
        stream.sendall(b"final tail")
sys.exit(19 if args[0] == "fail" else 0)
""")
        self.wrapper.chmod(0o700)

    def command(self, mode):
        return [sys.executable, SCRIPT, self.wrapper, "127.0.0.1", mode + " --seconds 2"]

    def test_regular_file_byte_identity_and_remote_exit(self):
        expected = hashlib.sha256()
        for _ in range(48 * 32):
            expected.update(BLOCK)
        expected.update(b"final tail")

        for mode, code in (("pass", 0), ("fail", 19)):
            with self.subTest(mode=mode):
                path = self.folder / "raw"
                with path.open("wb") as out:
                    result = subprocess.run(self.command(mode), stdout=out, stderr=subprocess.PIPE, timeout=12)
                self.assertEqual(result.returncode, code, result.stderr)
                actual = hashlib.sha256()
                with path.open("rb") as raw:
                    for chunk in iter(lambda: raw.read(1 << 20), b""):
                        actual.update(chunk)
                self.assertEqual(actual.digest(), expected.digest())
                report = json.loads(result.stderr)["host_receiver"]
                self.assertEqual(report["received"], path.stat().st_size)
                self.assertEqual(report["written"], path.stat().st_size)
                self.assertEqual(report["sender_status"], code)

    def test_spool_write_failure(self):
        with open("/dev/full", "wb") as out:
            result = subprocess.run(self.command("pass"), stdout=out, stderr=subprocess.PIPE, timeout=12)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"spool writer failed", result.stderr)

    def test_terminate_active_capture(self):
        marker = self.folder / "connected"
        process = subprocess.Popen(self.command("idle " + shlex.quote(str(marker))),
                                   stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        try:
            deadline = time.monotonic() + 5
            while not marker.exists() and process.poll() is None and time.monotonic() < deadline:
                time.sleep(.01)
            self.assertTrue(marker.exists(), "sender failed to connect")
            process.terminate()
            error = process.communicate(timeout=5)[1]
            self.assertEqual(process.returncode, 143, error)
            self.assertIn(b"host_receiver", error)
        finally:
            if process.poll() is None:
                process.kill()
                process.communicate(timeout=5)


if __name__ == "__main__":
    unittest.main()
