"""Pause only the harness's own private fogcast-api after verified native frames.

with HostReceiverStall(host_proc, host_exe, recording_dir, evidence_path) as stall:
    stall.wait_for_stream(timeout=12)
    with stall.pause(seconds=6):
        # An independent physical HDMI grab can run here.

The watchdog resumes on timeout, error or harness disappearance. The harness
checks its live kit lease, host terminal state, absence of the failed MKV, and
successful next recording in the original session. This module has no kit I/O.
"""
import contextlib
import json
import os
from pathlib import Path
import select
import signal
import socket
import stat
import struct
import subprocess
import sys
import time
import zlib

HEADER = struct.Struct("<4sHHQQ")
CLOCK = time.monotonic


def save(path, data):
    tmp = path.with_name(path.name + ".tmp")
    with tmp.open("w") as handle:
        json.dump(data, handle, indent=2)
        handle.write("\n")
    os.replace(tmp, path)


def process_state(pid):
    # Remove the potentially space-containing comm field before parsing.
    fields = Path(f"/proc/{pid}/stat").read_text().rsplit(") ", 1)[1].split()
    return fields[0], int(fields[1]), fields[19]


def rx_queues(pid):
    inodes = set()
    for fd in Path(f"/proc/{pid}/fd").iterdir():
        try:
            link = os.readlink(fd)
        except FileNotFoundError:
            continue
        if link.startswith("socket:["):
            inodes.add(link[8:-1])
    queues = {}
    for name in ("tcp", "tcp6"):
        for line in Path(f"/proc/{pid}/net/{name}").read_text().splitlines()[1:]:
            row = line.split()
            inode = row[9]
            if inode in inodes and row[3] in ("01", "08"):
                queues[inode] = {"rx_bytes": int(row[4].split(":")[1], 16), "state": row[3],
                                 "local_port": int(row[1].split(":")[1], 16),
                                 "remote_port": int(row[2].split(":")[1], 16)}
    return queues


def warmup(raw):
    """Read a bounded prefix; fs contains the authenticated data, with ticket removed."""
    video = audio = total = 0
    first_pts = last_pts = None
    last_seq = {}
    with raw.open("rb") as stream:
        while total < 512 and (video < 8 or audio < 8):
            head = stream.read(HEADER.size)
            if len(head) != HEADER.size:
                return None
            kind, w, h, seq, pts = HEADER.unpack(head)
            if kind == b"FVC2" and (w, h) == (320, 400):
                crc = stream.read(4)
                pixels = stream.read(w * h * 4)
                if len(crc) != 4 or len(pixels) != w * h * 4:
                    return None
                if zlib.crc32(pixels) != int.from_bytes(crc, "little"):
                    raise ValueError("bad warm-up FVC2 CRC")
                video += 1
                first_pts = pts if first_pts is None else first_pts
                last_pts = pts
            elif kind == b"FAC1" and (w, h) == (256, 0):
                if len(stream.read(w * 2)) != w * 2:
                    return None
                audio += 1
            else:
                raise ValueError("unexpected native stream warm-up record")
            if not seq or (kind in last_seq and seq != last_seq[kind] + 1):
                raise ValueError("warm-up capture sequence gap")
            last_seq[kind] = seq
            total += 1
    if video >= 8 and audio >= 8:
        return dict(video_crc_frames=video, pcm_blocks=audio, first_video_pts_ns=first_pts,
                    last_video_pts_ns=last_pts)
    return None


class HostReceiverStall:
    def __init__(self, host_proc, host_exe, recording_dir, evidence_path):
        if not isinstance(host_proc, subprocess.Popen):
            raise TypeError("require the direct subprocess.Popen returned by launching private fogcast-api")
        self.proc = host_proc
        self.exe = Path(host_exe).resolve(strict=True)
        self.recording_dir = Path(recording_dir).resolve(strict=True)
        self.path = Path(evidence_path)
        self.pidfd = None
        self.raw = None
        self.data = {"pid": host_proc.pid, "exe": str(self.exe)}

    def _owned(self):
        pid = self.proc.pid
        if self.proc.poll() is not None:
            raise RuntimeError("private host already exited")
        state, parent, start = process_state(pid)
        if parent != os.getpid() or state in "TtZX" or not self.exe.samefile(f"/proc/{pid}/exe"):
            raise RuntimeError("private host is not the live direct child/executable supplied")
        return start

    def __enter__(self):
        if self.exe.name not in ("fogcast-api", "fogcast-api-linux-amd64"):
            raise ValueError("expected an explicit private fogcast-api executable")
        self.pidfd = os.pidfd_open(self.proc.pid)
        try:
            self.data["start_ticks"] = self._owned()
        except BaseException:
            os.close(self.pidfd)
            self.pidfd = None
            raise
        return self

    def __exit__(self, *_):
        os.close(self.pidfd)
        self.pidfd = None

    def _raw_stream(self):
        for fd in Path(f"/proc/{self.proc.pid}/fd").iterdir():
            try:
                path = Path(os.readlink(fd))
                if (path.name == "stream" and path.parent.name.startswith(".pc386-")
                        and path.parent.parent == self.recording_dir and stat.S_ISREG(fd.stat().st_mode)
                        and path.samefile(fd)):
                    return path
            except FileNotFoundError:
                continue
        return None

    def wait_for_stream(self, timeout=12):
        deadline = CLOCK() + timeout
        while CLOCK() < deadline:
            self._owned()
            self.raw = self._raw_stream()
            if self.raw and self.raw.stat().st_size >= 4 << 20:
                evidence = warmup(self.raw)
                if evidence:
                    self.data.update(warmup=evidence, raw=str(self.raw))
                    save(self.path, self.data)
                    return evidence
            time.sleep(.05)
        raise TimeoutError("no active CRC-checked native A/V stream from private host")

    @contextlib.contextmanager
    def pause(self, seconds=6):
        if not 4 <= seconds <= 8 or self.pidfd is None or not self.raw:
            raise ValueError("require active host, verified stream and a 4..8 second pause")
        if self._owned() != self.data["start_ticks"] or self._raw_stream() != self.raw:
            raise RuntimeError("recording or process changed before injection")
        warm_bytes = self.raw.stat().st_size
        growth_deadline = CLOCK() + 2
        while self.raw.stat().st_size < warm_bytes + (1 << 20):
            if self.proc.poll() is not None or CLOCK() >= growth_deadline:
                raise RuntimeError("stream stopped advancing before injection")
            time.sleep(.01)
        self.data.update(warm_bytes=warm_bytes, before_raw_bytes=self.raw.stat().st_size,
                         before_sockets=rx_queues(self.proc.pid))
        end = CLOCK() + seconds
        # The independent process receives an existing pidfd. Only this child can
        # be resumed, even if its PID is later reused. EOF resumes it on harness death.
        host, guard = socket.socketpair()
        log = self.path.with_name(self.path.name + ".watchdog")
        with host, guard:
            watcher = subprocess.Popen([sys.executable, __file__, "--watch", str(self.pidfd),
                                         str(guard.fileno()), str(self.proc.pid), str(seconds), str(log)],
                                        pass_fds=(self.pidfd, guard.fileno()), start_new_session=True,
                                        stdin=subprocess.DEVNULL)
            guard.close()
            host.settimeout(2)
            try:
                if host.recv(1) != b"S":
                    raise RuntimeError("watchdog did not confirm private host stopped")
                self.data["pause_confirmed_monotonic"] = CLOCK()
                end = self.data["pause_confirmed_monotonic"] + seconds
                yield self
                self.data["probe_finished_monotonic"] = CLOCK()
                # Preserve the full timeout even when the physical grab finishes quickly.
                remaining = end + 2 - CLOCK()
                watcher.wait(timeout=max(1, remaining))
            finally:
                host.close()
                try:
                    watcher.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    watcher.kill()
                    watcher.wait(timeout=2)
                # A killed watchdog cannot strand even this private host.
                try:
                    signal.pidfd_send_signal(self.pidfd, signal.SIGCONT)
                except ProcessLookupError:
                    pass
                if log.exists():
                    self.data["watchdog"] = json.loads(log.read_text())
                    baseline = self.data["before_sockets"]
                    backlog = []
                    for sample in self.data["watchdog"]["samples"]:
                        for inode, tcp in sample["sockets"].items():
                            if inode in baseline:
                                growth = tcp["rx_bytes"] - baseline[inode]["rx_bytes"]
                                backlog.append((growth, inode, tcp))
                    if backlog:
                        growth, inode, tcp = max(backlog, key=lambda entry: entry[0])
                        self.data["largest_rx_growth"] = dict(tcp, inode=inode, growth_bytes=growth)
                self.data["after_state"] = process_state(self.proc.pid)[0] if self.proc.poll() is None else "exited"
                self.data["resume_monotonic"] = CLOCK()
                save(self.path, self.data)
            observed = self.data.get("watchdog", {})
            if watcher.returncode or not observed.get("continued") or observed.get("duration", 0) < seconds - .15:
                raise RuntimeError("watchdog did not verify full bounded stopping interval")
            if self.data.get("largest_rx_growth", {}).get("growth_bytes", 0) < 65536:
                raise RuntimeError("no established host socket demonstrated a receiver backlog of at least 64 KiB")
            if self.data["probe_finished_monotonic"] > observed["continue_monotonic"]:
                raise RuntimeError("physical observation extended beyond verified host pause")


def watchdog(fd, control, pid, seconds, evidence):
    sock = socket.socket(fileno=control)
    report = {"samples": []}
    stopped = False
    try:
        # Abort before stopping if harness disappeared before the watchdog was scheduled.
        if select.select([sock], [], [], 0)[0]:
            raise RuntimeError("harness gone before injection")
        # Mark ownership before SIGSTOP to guarantee SIGCONT on asynchronous exceptions.
        stopped = True
        signal.pidfd_send_signal(fd, signal.SIGSTOP)
        deadline = CLOCK() + 1
        while process_state(pid)[0] not in ("T", "t"):
            if CLOCK() >= deadline:
                raise TimeoutError("private host did not stop")
            time.sleep(.005)
        start = CLOCK()
        report["stop_monotonic"] = start
        sock.sendall(b"S")
        while CLOCK() < start + seconds:
            state = process_state(pid)[0]
            if state not in ("T", "t"):
                raise RuntimeError("private host resumed prematurely")
            report["samples"].append({"elapsed": CLOCK() - start, "state": state, "sockets": rx_queues(pid)})
            if select.select([sock], [], [], max(0, min(.2, start + seconds - CLOCK())))[0]:
                report["harness_closed"] = True
                break
    finally:
        if stopped:
            report["continue_monotonic"] = CLOCK()
            signal.pidfd_send_signal(fd, signal.SIGCONT)
            report["continued"] = True
            report["duration"] = report["continue_monotonic"] - report.get("stop_monotonic", report["continue_monotonic"])
        sock.close()
        save(evidence, report)


if __name__ == "__main__":
    if len(sys.argv) != 7 or sys.argv[1] != "--watch":
        raise SystemExit("Import HostReceiverStall from the harness owning the private host process.")
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
    watchdog(int(sys.argv[2]), int(sys.argv[3]), int(sys.argv[4]), float(sys.argv[5]), Path(sys.argv[6]))
