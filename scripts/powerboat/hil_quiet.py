#!/usr/bin/env python3
"""Keep a kit in quiet mode while a performance test runs on it.

    hil_quiet.py --kit CBL --name psx-frames --while-pid PID

A quiet kit refuses live monitor streams and puts off its background work
(sources/FogCast/internal/kitquiet). ``de25_pool.py --quiet`` starts this next
to the job it runs; start it only from a job that holds the kit.

Quiet mode always ends with the job. The kit's file says when quiet mode ends,
90 seconds ahead, and one SSH session moves that on every 20 seconds. PID
ending, SIGTERM, or this program being killed closes the session's input, and
the kit removes the file at once. If the connection is lost instead, the file
runs out by itself. A restart of the kit clears it, and this sets it again.

It prints ``quiet`` once the kit has the file and its agent has said that it
obeys it. Older kit software does not, so it runs on as usual.
"""

from __future__ import annotations

import argparse
import os
from pathlib import Path
import re
import select
import signal
import subprocess
import sys
import time

from hil_conditions import DEFAULT_KSSH, _end, _start_time


# Both belong to sources/FogCast/internal/kitquiet, which allows 120 s ahead.
QUIET_FILE = "/run/fogcast/quiet"
QUIET_SECONDS = 90
RENEW_SECONDS = 20.0
ANSWER_SECONDS = 15.0
RETRY_SECONDS = 5.0

# Each line of input renews the file. End of input, or none for 60 s, removes
# it, unless a newer session has written its own.
KIT_SCRIPT = r"""
f=%FILE%
renew() {
  read up idle < /proc/uptime
  mine="$((${up%%.*} + %SECONDS%)) %NAME%"
  mkdir -p "${f%/*}" && echo "$mine" > "$f.$$" && mv -f "$f.$$" "$f" || return 1
  if read agent < "$f-ready" && [ -d "/proc/$agent" ]; then echo quiet; else echo ignored; fi
}
renew || exit 1
while read -t 60 line; do renew || break; done
[ "$(cat "$f" 2>/dev/null)" = "$mine" ] && rm -f "$f"
exit 0
"""


def kit_script(name: str) -> str:
    """The script for the kit. The name goes into a double-quoted string, so only plain characters stay."""
    plain = re.sub(r"[^A-Za-z0-9 ._:/#-]", "", name).strip()[:32] or "a test job"
    return (KIT_SCRIPT.replace("%FILE%", QUIET_FILE).replace("%SECONDS%", str(QUIET_SECONDS))
            .replace("%NAME%", plain))


class Keeper:
    def __init__(self, kit: str, name: str, kssh: Path) -> None:
        self.command = [str(kssh), kit, "-i", kit_script(name)]
        # A plain flag: a signal handler that sets an Event hangs when the signal
        # comes while this same thread holds the Event's lock.
        self.stop = False
        self.announced = False

    def _answer(self, process: subprocess.Popen) -> bytes:
        """The kit's line for a renewal, or nothing when the session ended or hangs."""
        deadline = time.monotonic() + ANSWER_SECONDS
        while not self.stop and time.monotonic() < deadline:
            if select.select([process.stdout], [], [], 0.2)[0]:
                # The kit answers each renewal with one short line.
                return os.read(process.stdout.fileno(), 4096)
        return b""

    def _session(self, alive) -> None:
        process = subprocess.Popen(self.command, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                   stderr=subprocess.DEVNULL, bufsize=0, start_new_session=True)
        try:
            while answer := self._answer(process):
                if b"quiet" in answer and not self.announced:
                    self.announced = True
                    print("quiet", flush=True)
                until = time.monotonic() + RENEW_SECONDS
                while time.monotonic() < until:
                    time.sleep(0.2)
                    if self.stop or not alive():
                        self.stop = True
                        return
                process.stdin.write(b"\n")
        except BrokenPipeError:
            pass  # the session ended; run() starts another
        finally:
            process.stdin.close()
            try:
                process.wait(timeout=5)  # the kit removes the file
            except subprocess.TimeoutExpired:
                pass
            _end(process)

    def run(self, alive) -> None:
        while not self.stop and alive():
            try:
                self._session(alive)
            except OSError as exc:
                print(f"hil_quiet: {exc}", file=sys.stderr, flush=True)
            until = time.monotonic() + RETRY_SECONDS
            while not self.stop and time.monotonic() < until:
                time.sleep(0.2)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--kit", required=True, help="the kit's name for kssh, such as A, B, D25, CBL, or a joined kit's short name")
    parser.add_argument("--name", required=True, help="the job's name, shown on the monitor page")
    parser.add_argument("--while-pid", required=True, type=int, help="stay quiet until this process ends")
    args = parser.parse_args(argv)
    keeper = Keeper(args.kit, args.name, Path(os.environ.get("DE25_KSSH") or DEFAULT_KSSH))

    def stop(*_) -> None:
        keeper.stop = True

    for number in (signal.SIGTERM, signal.SIGINT):
        signal.signal(number, stop)
    started = _start_time(args.while_pid)
    keeper.run(lambda: started is not None and _start_time(args.while_pid) == started)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
