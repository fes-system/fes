"""Bounded same-filesystem load for the managed DE10 capture qualification."""
import json
import os
import tempfile
import threading
import time

MIB = 1024 * 1024
RATE = 16 * MIB
CHUNK = 2 * MIB
SPAN = 256 * MIB


class HostLoad:
    def __init__(self, directory, enabled):
        self.directory = directory
        self.enabled = enabled
        self.signal = threading.Event()
        self.thread = threading.Thread(target=self._run, daemon=True)
        self.started = None
        self.error = None
        self.stats = None

    def start(self):
        self.started = time.monotonic()
        self.thread.start()

    def finish(self, qualification=False):
        if self.started is None:
            return
        self.signal.set()
        self.thread.join(20)
        if self.thread.is_alive():
            raise RuntimeError("host load failed to stop")
        if self.error is not None:
            raise RuntimeError("host load failed") from self.error
        if qualification and self.enabled:
            s = self.stats
            if s["elapsed_s"] < 1790 or s["write_bytes"] / s["elapsed_s"] < .75 * RATE:
                raise RuntimeError("loaded soak did not sustain the declared I/O load")

    def _run(self):
        try:
            # One file, recycled in place. O_DSYNC makes this compete at the
            # disk, not just for dirty pages in the host's page cache.
            with tempfile.TemporaryFile(dir=self.directory) as holder:
                if self.enabled:
                    # Open exactly this anonymous scratch file with O_DSYNC.
                    fd = os.open(f"/proc/self/fd/{holder.fileno()}", os.O_WRONLY | os.O_DSYNC)
                    data = bytes(CHUNK)
                else:
                    fd = None
                try:
                    self._sample(fd, data if fd is not None else None)
                finally:
                    if fd is not None:
                        os.close(fd)
        except Exception as exc:
            self.error = exc

    def _sample(self, fd, data):
        written = 0
        sample_at = self.started
        raw = self.directory / "first-wire.raw"
        with (self.directory / "host-timeline.jsonl").open("x", buffering=1) as log:
            while not self.signal.is_set():
                now = time.monotonic()
                if now >= sample_at:
                    try:
                        wire = raw.stat().st_size
                    except FileNotFoundError:
                        wire = 0
                    print(json.dumps({"elapsed_s": round(now - self.started, 3),
                          "host_monotonic_ns": time.monotonic_ns(), "raw_bytes": wire,
                          "load_write_bytes": written}), file=log)
                    sample_at = now + 1
                if now - self.started > 1860:
                    raise TimeoutError("qualification exceeded host load cap")
                if fd is not None:
                    if os.pwrite(fd, data, written % SPAN) != CHUNK:
                        raise OSError("short bounded load write")
                    written += CHUNK
                    self.signal.wait(max(0, CHUNK / RATE - (time.monotonic() - now)))
                else:
                    self.signal.wait(.25)
        self.stats = {"enabled": self.enabled, "rate_cap_bytes_s": RATE if self.enabled else 0,
                      "write_bytes": written, "elapsed_s": round(time.monotonic() - self.started, 3),
                      "scratch_bytes": SPAN if self.enabled else 0}
        (self.directory / "host-load.json").write_text(json.dumps(self.stats, indent=2) + "\n")
