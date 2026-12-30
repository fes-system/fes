#!/usr/bin/env python3
"""Record the conditions a kit job ran under: CPU, network and open streams.

A dropped frame or lost sound block can come from the change under test or from
something else that was using the kit, such as a live monitor page. This writes
down the "something else" for every job, so a glitch can be explained later
without a rerun.

    hil_conditions.py --kit CBL --out DIR --while-pid PID

It samples every few seconds until PID ends or it gets SIGTERM, and leaves:

- ``DIR/samples.jsonl``: one timestamped row per sample and source.
- ``DIR/conditions.json``: means, peaks and the connections seen, with a
  one-line ``summary``.

There are two sources. ``host`` rows come from ``ss`` on this machine and cost
the kit nothing: every TCP connection from here to the kit, the program that
owns it and its rate. ``kit`` rows come from one small shell loop on the kit
over a single SSH session: CPU, load, network totals, busiest processes and
connections from other machines. A kit without a Linux shell (FesOS) or one
that is rebooting has no ``kit`` rows for that time, and the summary says so.

It only reads. It never claims a kit: start it from the job that holds one.
"""

from __future__ import annotations

import argparse
import datetime
import json
import os
from pathlib import Path
import queue
import re
import signal
import subprocess
import sys
import threading
import time
from typing import Iterable


DEFAULT_KSSH = Path("/home/deano/lander-hilq/kits/kssh")
INTERVAL_SECONDS = 5.0
RECONNECT_SECONDS = 15.0
# The live monitor and other clients read the kit's streams from its agent.
AGENT_PORT = 8182
# A connection that carries this much is a stream, not requests and replies.
STREAM_BYTES_PER_SECOND = 100_000
TOP_PROCESSES = 5

# One block per sample, closed by "E". Kernel threads are left out.
KIT_LOOP = r"""
echo "A $SSH_CONNECTION"
while :; do
  read up idle < /proc/uptime; echo "T $up"
  read line < /proc/stat; echo "S $line"
  read line < /proc/loadavg; echo "L $line"
  [ -s /run/fogcast/quiet ] && read agent < /run/fogcast/quiet-ready && [ -d "/proc/$agent" ] &&
    read line < /run/fogcast/quiet && echo "Q $line"
  sed -n 's/^ *\([^ :]*\): */N \1 /p' /proc/net/dev
  cat /proc/net/tcp /proc/net/tcp6 2>/dev/null | awk '$4=="01"{print "C",$2,$3}'
  cat /proc/[0-9]*/stat 2>/dev/null | awk '{
    pid=$1; name=$0; sub(/^[^(]*\(/,"",name); sub(/\)[^)]*$/,"",name); gsub(/ /,"_",name)
    rest=$0; sub(/^.*\) /,"",rest); split(rest,f," ")
    if (f[2]!=2 && f[12]+f[13]>0) print "P",pid,f[12]+f[13],name }'
  echo E
  sleep %INTERVAL% || exit
done
"""


def now() -> str:
    return datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="milliseconds")


def parse_ss(text: str) -> list[dict]:
    """Connections from ``ss -tinpH``: a header line, then an indented detail line."""
    rows: list[dict] = []
    open_row = False
    for line in text.splitlines():
        if line[:1].isspace():
            if open_row:
                for key, field in (("bytes_sent", "sent"), ("bytes_received", "received")):
                    match = re.search(rf"\b{key}:(\d+)", line)
                    if match:
                        rows[-1][field] = int(match.group(1))
            continue
        fields = line.split()
        open_row = len(fields) >= 5 and fields[0] == "ESTAB"
        if not open_row:
            continue
        owner = re.search(r'\(\("([^"]+)",pid=(\d+)', line)
        rows.append({
            "local": fields[3], "port": int(fields[4].rpartition(":")[2]),
            "program": owner.group(1) if owner else "unknown",
            "pid": int(owner.group(2)) if owner else None,
            "sent": 0, "received": 0,
        })
    return rows


class HostRates:
    """Turns the byte counters of successive ``ss`` samples into rates."""

    def __init__(self) -> None:
        self._last: dict[str, tuple[float, int, int]] = {}

    def update(self, at: float, rows: list[dict]) -> list[dict]:
        seen, out = {}, []
        for row in rows:
            key = row["local"]
            seen[key] = (at, row["sent"], row["received"])
            before = self._last.get(key)
            # No rate the first time: the counters cover the whole connection.
            rate_to = rate_from = None
            if before and at > before[0] and row["sent"] >= before[1] and row["received"] >= before[2]:
                span = at - before[0]
                rate_to = round((row["sent"] - before[1]) / span)
                rate_from = round((row["received"] - before[2]) / span)
            out.append({"local": key, "port": row["port"], "program": row["program"], "pid": row["pid"],
                        "to_kit_bps": rate_to, "from_kit_bps": rate_from})
        self._last = seen
        return out


def _address(raw: str) -> tuple[str, int]:
    """Decode one /proc/net/tcp address ("5400A8C0:1FF6")."""
    host, _, port = raw.partition(":")
    data = bytes.fromhex(host)
    if len(data) == 16:
        if data[:8] != bytes(8) or data[8:12] != bytes.fromhex("0000ffff")[::-1]:
            words = b"".join(data[i:i + 4][::-1] for i in range(0, 16, 4))
            return ":".join(words[i:i + 2].hex() for i in range(0, 16, 2)), int(port, 16)
        data = data[12:]
    return ".".join(str(b) for b in reversed(data)), int(port, 16)


class KitSamples:
    """Turns the kit loop's lines into rows. CPU and rates need two samples."""

    def __init__(self) -> None:
        self.client = self.address = None
        self._block: list[list[str]] = []
        self._last: dict | None = None

    def feed(self, line: str) -> dict | None:
        fields = line.split()
        if not fields:
            return None
        if fields[0] == "A" and len(fields) >= 5:
            self.client, self.address = fields[1], fields[3]
            return None
        if fields[0] != "E":
            self._block.append(fields)
            return None
        block, self._block = self._block, []
        try:
            return self._row(block)
        except (ValueError, IndexError):
            return None  # a block cut short by a reboot

    def _row(self, block: list[list[str]]) -> dict | None:
        at = cpu = load = quiet_until = None
        received = sent = 0
        processes: dict[tuple[str, str], int] = {}
        others = []
        for fields in block:
            kind = fields[0]
            if kind == "T":
                at = float(fields[1])
            elif kind == "S":
                ticks = [int(value) for value in fields[2:10]]
                cpu = (sum(ticks), ticks[3] + ticks[4])
            elif kind == "L":
                load = float(fields[1])
            elif kind == "Q":
                quiet_until = float(fields[1])
            elif kind == "N" and fields[1] != "lo":
                received += int(fields[2])
                sent += int(fields[10])
            elif kind == "P":
                processes[fields[1], fields[3]] = int(fields[2])
            elif kind == "C":
                port = _address(fields[1])[1]
                remote = _address(fields[2])[0]
                if remote not in ("127.0.0.1", "0000:0000:0000:0000:0000:0000:0000:0001", self.client, self.address):
                    others.append({"remote": remote, "port": port})
        if at is None or cpu is None:
            return None
        before, self._last = self._last, {"at": at, "cpu": cpu, "received": received, "sent": sent,
                                          "processes": processes}
        row = {"uptime": at, "load": load, "quiet": quiet_until is not None and quiet_until > at, "other_connections": others,
               "cpu_percent": None, "received_bps": None, "sent_bps": None, "busiest": []}
        if before is None or at <= before["at"] or cpu[0] <= before["cpu"][0]:
            return row
        span, total = at - before["at"], cpu[0] - before["cpu"][0]
        row["cpu_percent"] = round(100 * (1 - (cpu[1] - before["cpu"][1]) / total), 1)
        if received >= before["received"] and sent >= before["sent"]:
            row["received_bps"] = round((received - before["received"]) / span)
            row["sent_bps"] = round((sent - before["sent"]) / span)
        # A process that started since the last sample has used all its ticks since then.
        used = {key: ticks - before["processes"].get(key, 0) for key, ticks in processes.items()}
        row["busiest"] = [{"name": key[1], "cpu_percent": round(100 * ticks / total, 1)}
                          for key, ticks in sorted(used.items(), key=lambda item: -item[1])[:TOP_PROCESSES]
                          if ticks > 0]
        return row


def _spread(values: Iterable[float | None]) -> dict | None:
    known = [value for value in values if value is not None]
    return {"mean": round(sum(known) / len(known), 1), "peak": max(known)} if known else None


def _mb(rate: float) -> str:
    return f"{rate / 1e6:.2f} MB/s"


def summarise(rows: list[dict], kit: str, interval: float) -> dict:
    """Means, peaks and connections for a whole job, and one line for people."""
    kit_rows = [row for row in rows if row["source"] == "kit"]
    host_rows = [row for row in rows if row["source"] == "host"]
    out = {
        "schema": "fes.kit-conditions.v1", "kit": kit, "interval_seconds": interval,
        "started": rows[0]["time"] if rows else None, "ended": rows[-1]["time"] if rows else None,
        "kit_samples": len(kit_rows), "host_samples": len(host_rows),
        "kit_cpu_percent": _spread(row["cpu_percent"] for row in kit_rows),
        "kit_load": _spread(row["load"] for row in kit_rows),
        "kit_sent_bps": _spread(row["sent_bps"] for row in kit_rows),
        "kit_received_bps": _spread(row["received_bps"] for row in kit_rows),
        "host_load": _spread(row["load"] for row in host_rows),
    }
    clients: dict[tuple[str, int, int], dict] = {}
    for row in host_rows:
        for item in row["connections"]:
            client = clients.setdefault((item["program"], item["pid"], item["port"]), {
                "program": item["program"], "pid": item["pid"], "port": item["port"],
                "first": row["time"], "last": row["time"], "stream_samples": 0,
                "from_kit_peak_bps": 0, "to_kit_peak_bps": 0})
            client["last"] = row["time"]
            client["from_kit_peak_bps"] = max(client["from_kit_peak_bps"], item["from_kit_bps"] or 0)
            client["to_kit_peak_bps"] = max(client["to_kit_peak_bps"], item["to_kit_bps"] or 0)
            if item["port"] == AGENT_PORT and (item["from_kit_bps"] or 0) >= STREAM_BYTES_PER_SECOND:
                client["stream_samples"] += 1
    out["host_connections"] = sorted(clients.values(), key=lambda item: -item["from_kit_peak_bps"])
    out["other_machines"] = sorted({(item["remote"], item["port"])
                                    for row in kit_rows for item in row["other_connections"]})
    out["other_machines"] = [{"remote": remote, "port": port} for remote, port in out["other_machines"]]

    parts = []
    if out["kit_cpu_percent"]:
        parts.append(f"kit CPU {out['kit_cpu_percent']['mean']:.0f}% (peak {out['kit_cpu_percent']['peak']:.0f}%)")
    if out["kit_sent_bps"]:
        parts.append(f"kit sent {_mb(out['kit_sent_bps']['mean'])} (peak {_mb(out['kit_sent_bps']['peak'])})")
    out["quiet_samples"] = sum(row["quiet"] for row in kit_rows)
    if out["quiet_samples"]:
        parts.append(f"quiet mode in {out['quiet_samples']} of {len(kit_rows)} samples")
    if not kit_rows:
        parts.append("no samples from the kit itself")
    streams = [item for item in out["host_connections"] if item["stream_samples"]]
    parts.append("streams: " + (", ".join(
        f"{item['program']} up to {_mb(item['from_kit_peak_bps'])} "
        f"in {item['stream_samples']} of {len(host_rows)} samples" for item in streams)
        if streams else "none seen" if host_rows else "not checked"))
    if out["other_machines"]:
        parts.append("also connected: " + ", ".join(
            f"{item['remote']} to port {item['port']}" for item in out["other_machines"]))
    out["summary"] = "; ".join(parts)
    return out


def _children(pid: int) -> list[int]:
    try:
        return [int(item) for item in Path(f"/proc/{pid}/task/{pid}/children").read_text().split()]
    except (OSError, ValueError):
        return []


def _end(process: subprocess.Popen) -> None:
    """End kssh's ssh first, so that kssh itself still removes its temporary file."""
    if process.poll() is None:
        for child in _children(process.pid):
            try:
                os.kill(child, signal.SIGTERM)
            except OSError:
                pass
        try:
            process.wait(timeout=2)
        except subprocess.TimeoutExpired:
            try:
                os.killpg(process.pid, signal.SIGKILL)
            except OSError:
                pass
            process.wait()
    process.stdout.close()


class Recorder:
    def __init__(self, kit: str, out: Path, kssh: Path, interval: float = INTERVAL_SECONDS,
                 reconnect: float = RECONNECT_SECONDS) -> None:
        self.kit, self.out, self.kssh = kit, out, kssh
        self.interval, self.reconnect = interval, reconnect
        self.address: str | None = None
        self.stop = threading.Event()
        self._rows: queue.SimpleQueue = queue.SimpleQueue()

    def _put(self, source: str, row: dict) -> None:
        self._rows.put({"time": now(), "source": source, **row})

    def _kit_once(self) -> None:
        loop = KIT_LOOP.replace("%INTERVAL%", f"{self.interval:g}")
        process = subprocess.Popen([str(self.kssh), self.kit, loop], stdin=subprocess.DEVNULL,
                                   stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                   text=True, errors="replace", start_new_session=True)
        lines: queue.SimpleQueue = queue.SimpleQueue()

        def read() -> None:
            try:
                for line in process.stdout:
                    lines.put(line)
            except ValueError:
                pass  # closed by _end
            lines.put(None)

        reader = threading.Thread(target=read, daemon=True)
        reader.start()
        samples = KitSamples()
        # A kit that reboots leaves ssh waiting for ever, so silence ends the session.
        silence = max(4 * self.interval, 15.0)
        last = time.monotonic()
        try:
            while not self.stop.is_set() and time.monotonic() - last < silence:
                try:
                    line = lines.get(timeout=0.2)
                except queue.Empty:
                    continue
                if line is None:
                    return
                last = time.monotonic()
                row = samples.feed(line)
                self.address = samples.address or self.address
                if row is not None:
                    self._put("kit", row)
        finally:
            _end(process)
            reader.join(timeout=2)

    def _kit_loop(self) -> None:
        while not self.stop.is_set():
            try:
                self._kit_once()
            except OSError as exc:
                print(f"hil_conditions: cannot run {self.kssh}: {exc}", file=sys.stderr, flush=True)
            self.stop.wait(self.reconnect)

    def _host_loop(self) -> None:
        rates = HostRates()
        while not self.stop.is_set():
            if self.address:
                try:
                    found = subprocess.run(["ss", "-tinpH", "dst", self.address], stdin=subprocess.DEVNULL,
                                           capture_output=True, text=True, errors="replace", timeout=10)
                    if found.returncode == 0:
                        self._put("host", {"load": round(os.getloadavg()[0], 2),
                                           "connections": rates.update(time.monotonic(), parse_ss(found.stdout))})
                except (OSError, subprocess.TimeoutExpired):
                    pass
            self.stop.wait(self.interval)

    def run(self, alive) -> dict:
        self.out.mkdir(parents=True, exist_ok=True)
        threads = [threading.Thread(target=target, daemon=True) for target in (self._kit_loop, self._host_loop)]
        for thread in threads:
            thread.start()
        rows = []
        with (self.out / "samples.jsonl").open("w") as stream:
            def drain() -> None:
                while not self._rows.empty():
                    row = self._rows.get()
                    rows.append(row)
                    stream.write(json.dumps(row, separators=(",", ":")) + "\n")
                stream.flush()
            while not self.stop.wait(0.5):
                drain()
                if not alive():
                    self.stop.set()
            for thread in threads:
                thread.join(timeout=5)
            drain()
        result = summarise(rows, self.kit, self.interval)
        partial = self.out / ".conditions.json.tmp"
        partial.write_text(json.dumps(result, indent=2) + "\n")
        partial.replace(self.out / "conditions.json")
        return result


def _start_time(pid: int) -> str | None:
    """A process's start time, which tells it from a later one with the same number."""
    try:
        return Path(f"/proc/{pid}/stat").read_text().rpartition(")")[2].split()[19]
    except (OSError, IndexError):
        return None


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--kit", required=True, help="the kit's name for kssh, such as A, B, D25, CBL, or a joined kit's short name")
    parser.add_argument("--out", required=True, type=Path, help="directory for samples.jsonl and conditions.json")
    parser.add_argument("--while-pid", required=True, type=int, help="record until this process ends")
    args = parser.parse_args(argv)
    recorder = Recorder(args.kit, args.out, Path(os.environ.get("DE25_KSSH") or DEFAULT_KSSH))
    for number in (signal.SIGTERM, signal.SIGINT):
        signal.signal(number, lambda *_: recorder.stop.set())
    started = _start_time(args.while_pid)
    result = recorder.run(lambda: started is not None and _start_time(args.while_pid) == started)
    print(result["summary"], flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
