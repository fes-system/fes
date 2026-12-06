#!/usr/bin/env python3
"""Receive the native stream directly into a 256 MiB pool; a writer drains it to stdout.

The limit includes partially filled receive and active write buffers. TCP socket
autotuning stays enabled. Diagnostics and the remote reader profile go to stderr.
"""
import collections
import ipaddress
import json
import os
import shlex
import signal
import socket
import stat
import subprocess
import sys
import threading
import time

CHUNK = 1024 * 1024
SLOTS = 256
now = time.monotonic


class Spool:
    def __init__(self, write, sync, slots=SLOTS, chunk=CHUNK):
        self.write, self.sync = write, sync
        self.chunk = chunk
        self.free = collections.deque(bytearray(chunk) for _ in range(slots))
        self.pending = collections.deque()
        self.condition = threading.Condition()
        self.eof = self.cancelled = False
        self.failure = None
        self.queued = 0
        self.stats = dict(pool_bytes=slots * chunk, chunk_bytes=chunk, received=0, written=0,
                          queue_peak_bytes=0, writer_calls=0, writer_max_ms=0, writer_over_50ms=0,
                          writer_over_250ms=0, writer_stall_ms=0, queue_wait_max_ms=0,
                          queue_wait_calls=0, recv_gap_max_ms=0, sync_ms=0)
        self.worker = threading.Thread(target=self._drain, daemon=True, name="native-spool")

    def _drain(self):
        try:
            while True:
                with self.condition:
                    self.condition.wait_for(lambda: self.pending or self.cancelled or self.eof)
                    if self.cancelled:
                        return
                    if not self.pending:
                        break
                    buf, length = self.pending.popleft()
                view = memoryview(buf)[:length]
                while view:
                    start = now()
                    count = self.write(view)
                    elapsed = (now() - start) * 1000
                    if not count:
                        raise OSError("spool write made no progress")
                    s = self.stats
                    s["writer_calls"] += 1
                    s["written"] += count
                    s["writer_max_ms"] = max(s["writer_max_ms"], elapsed)
                    if elapsed >= 50:
                        s["writer_over_50ms"] += 1
                        s["writer_stall_ms"] += elapsed
                    if elapsed >= 250:
                        s["writer_over_250ms"] += 1
                    view = view[count:]
                with self.condition:
                    self.queued -= length
                    self.free.append(buf)
                    self.condition.notify_all()
            start = now()
            self.sync()
            self.stats["sync_ms"] = (now() - start) * 1000
        except BaseException as exc:
            with self.condition:
                self.failure = exc
                self.condition.notify_all()

    def _check(self, deadline):
        if self.failure is not None:
            raise RuntimeError(f"spool writer failed: {self.failure}") from self.failure
        if now() >= deadline:
            raise TimeoutError("receiver deadline exceeded")

    def cancel(self):
        with self.condition:
            self.cancelled = True
            self.condition.notify_all()

    def receive(self, conn, deadline, idle=10, flush=20):
        self.worker.start()
        conn.settimeout(.25)
        last_read = now()
        while True:
            with self.condition:
                self._check(deadline)
                if not self.free:
                    start = now()
                    self.stats["queue_wait_calls"] += 1
                    while not self.free:
                        self._check(min(deadline, start + idle))
                        self.condition.wait(.25)
                    elapsed = (now() - start) * 1000
                    self.stats["queue_wait_max_ms"] = max(self.stats["queue_wait_max_ms"], elapsed)
                buf = self.free.popleft()
            used = 0
            end = False
            while used < self.chunk:
                self._check(min(deadline, last_read + idle))
                try:
                    count = conn.recv_into(memoryview(buf)[used:])
                except socket.timeout:
                    continue
                if not count:
                    end = True
                    break
                tick = now()
                self.stats["recv_gap_max_ms"] = max(self.stats["recv_gap_max_ms"], (tick-last_read)*1000)
                last_read = tick
                used += count
                self.stats["received"] += count
            with self.condition:
                if used:
                    self.pending.append((buf, used))
                    self.queued += used
                    self.stats["queue_peak_bytes"] = max(self.stats["queue_peak_bytes"], self.queued)
                self.eof = end
                self.condition.notify_all()
            if end:
                break
        self.worker.join(max(0, min(flush, deadline - now())))
        self._check(deadline)
        if self.worker.is_alive():
            raise TimeoutError("spool writer drain deadline exceeded")
        if self.stats["received"] != self.stats["written"]:
            raise RuntimeError("received and written byte counts differ")


def stop_process(proc):
    # Only this invocation's dedicated local wrapper/SSH process group.
    if proc.poll() is None:
        for sig, grace in ((signal.SIGTERM, 2), (signal.SIGKILL, 2)):
            try:
                os.killpg(proc.pid, sig)
            except ProcessLookupError:
                pass
            try:
                proc.wait(timeout=grace)
                return
            except subprocess.TimeoutExpired:
                continue


def run(ssh, machine, remote):
    peer = socket.gethostbyname(machine)
    route = subprocess.check_output(["ip", "-j", "route", "get", peer], text=True, timeout=3)
    address = json.loads(route)[0]["prefsrc"]
    if not all(ipaddress.IPv4Address(ip).is_private for ip in (peer, address)):
        raise ValueError("capture probe requires the private kit LAN")
    tokens = shlex.split(remote)
    duration = int(tokens[tokens.index("--seconds") + 1]) if "--seconds" in tokens else 10
    if not 1 <= duration <= 1800:
        raise ValueError("invalid capture duration")
    output = sys.stdout.fileno()
    sync = (lambda: os.fdatasync(output)) if stat.S_ISREG(os.fstat(output).st_mode) else (lambda: None)
    spool = Spool(lambda data: os.write(output, data), sync)
    start = now()
    proc = None
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as listener:
        try:
            listener.bind((address, 0))
            listener.listen(1)
            listener.settimeout(.25)
            command = f"{remote} --tcp-output {shlex.quote(address)} {listener.getsockname()[1]}"
            proc = subprocess.Popen([ssh, command], stdout=subprocess.DEVNULL, start_new_session=True)
            while True:
                try:
                    conn, origin = listener.accept()
                    break
                except socket.timeout:
                    if proc.poll() is not None:
                        raise RuntimeError(f"reader exited before connect (status {proc.returncode})")
                    if now() >= start + 8:
                        raise TimeoutError("reader did not connect")
            with conn:
                if origin[0] != peer:
                    raise RuntimeError(f"unexpected capture source {origin[0]}")
                listener.close()
                spool.receive(conn, start + duration + 40)
            return proc.wait(timeout=8)
        finally:
            spool.cancel()
            if proc is not None:
                stop_process(proc)
            stats = {**spool.stats, "sender_status": proc.returncode if proc else None,
                     "wall_seconds": now()-start}
            print(json.dumps({"host_receiver": stats}), file=sys.stderr, flush=True)


def cancel(signum, frame):
    raise SystemExit(128 + signum)


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, cancel)
    signal.signal(signal.SIGINT, cancel)
    try:
        rc = run(*sys.argv[1:])
    except (IndexError, OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"buffered capture: {exc}", file=sys.stderr)
        sys.exit(1)
    sys.exit(rc if rc >= 0 else 128 - rc)
