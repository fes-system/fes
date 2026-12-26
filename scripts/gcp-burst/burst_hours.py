#!/usr/bin/env python3
"""Monthly hour limit for the paid burst VM (Deano, 2026-12-24: 60 h a month).

  burst_hours.py tick    On the VM, as root, every 5 minutes. Adds the time the
                         machine was on to this month's total (UTC months).
                         Over the limit it powers off once no build is running,
                         and whatever is running GRACE_HOURS later.
  burst_hours.py count   On the VM, as root, at shutdown. Adds the time since
                         the last tick, which the next boot could not see.
  burst_hours.py watch   On a build host that can start the VM, every 5
                         minutes. Reads the VM's total and, over the limit,
                         moves each caller's gcp-burst.toml aside, so no
                         checkout, old or new, can start the VM. Puts the file
                         back when the month changes or the limit is raised.
  burst_hours.py status  Print the total and the limit.

The hours counted are the hours the machine is on, which is what is billed.
"""
from __future__ import annotations

from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess
import sys
import time

DEFAULT_LIMIT = 60.0
GRACE_HOURS = 2.0
IDLE_TICKS = 2
MAX_GAP = 900.0  # a longer gap than the timer can leave is not guessed at

VM_STATE = Path("/var/lib/fes-burst-hours/state.json")
WATCH_DIR = Path.home() / ".local/state/fes-burst-hours"
VM_HOST = "fes-gcp-burst"
CALLERS = ("local", "chip-30x0-ai-dev")
SSH = ("ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8")
CONFIG = ".config/fes/gcp-burst.toml"
ASIDE = CONFIG + ".over-monthly-limit"
BUSY = r"quartus_jobs\.py|sim_jobs\.py|/quartus/(bin|linux64)/|verilator|yosys|nextpnr|sim_fes_|ci_verilator|rsync"


def month(now: float) -> str:
    return datetime.fromtimestamp(now, timezone.utc).strftime("%Y-%m")


def load(path: Path) -> dict:
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
        return data if isinstance(data, dict) else {}
    except (OSError, ValueError):
        return {}


def save(path: Path, data: dict) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_name(path.name + ".new")
    temporary.write_text(json.dumps(data, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    os.replace(temporary, path)


def account(state: dict, now: float, uptime: float, boot: str) -> dict:
    """The state after one tick. Time since the last tick counts, or the time
    since boot when this is the first tick of a boot."""
    if state.get("boot") == boot and isinstance(state.get("last"), (int, float)):
        # The same boot was on for all of the gap, however late the timer is.
        on = max(0.0, now - state["last"])
    else:
        on = min(uptime, MAX_GAP) if state else uptime
    current = month(now)
    hours = state.get("hours", 0.0) if state.get("month") == current else 0.0
    if state.get("month") not in (None, current):
        start = datetime.fromtimestamp(now, timezone.utc).replace(
            day=1, hour=0, minute=0, second=0, microsecond=0).timestamp()
        on = min(on, now - start)
    return {**state, "month": current, "hours": round(hours + on / 3600, 4),
            "limit": float(state.get("limit", DEFAULT_LIMIT)), "last": now, "boot": boot}


def decide(state: dict, busy: bool) -> tuple[bool, dict]:
    """(power off now, the state to keep)."""
    over = state["hours"] - state["limit"]
    if over < 0:
        return False, {**state, "idle_ticks": 0}
    idle = 0 if busy else int(state.get("idle_ticks", 0)) + 1
    return idle >= IDLE_TICKS or over >= GRACE_HOURS, {**state, "idle_ticks": idle}


def counted() -> dict:
    uptime = float(Path("/proc/uptime").read_text().split()[0])
    boot = Path("/proc/sys/kernel/random/boot_id").read_text().strip()
    return account(load(VM_STATE), time.time(), uptime, boot)


def keep(state: dict) -> None:
    save(VM_STATE, state)
    VM_STATE.chmod(0o644)


def count() -> int:
    keep(counted())
    return 0


def tick() -> int:
    state = counted()
    busy = subprocess.run(["pgrep", "-f", BUSY], stdout=subprocess.DEVNULL).returncode == 0
    off, state = decide(state, busy)
    if off:
        state["idle_ticks"] = 0
    keep(state)
    line = f"{state['hours']:.1f} of {state['limit']:g} h used in {state['month']}"
    print(line + ("; powering off" if off else "; over the limit, waiting for builds"
                  if state["hours"] >= state["limit"] else ""))
    if off:
        subprocess.run(["systemctl", "poweroff"], check=False)
    return 0


def blocked(cache: dict, now: float) -> bool:
    return cache.get("month") == month(now) and cache.get("hours", 0) >= cache.get("limit", DEFAULT_LIMIT)


def on_caller(host: str, script: str) -> bool:
    command = ["sh", "-c", script] if host == "local" else [*SSH, host, script]
    try:
        return subprocess.run(command, timeout=30, stdout=subprocess.DEVNULL,
                              stderr=subprocess.DEVNULL).returncode == 0
    except (OSError, subprocess.TimeoutExpired):
        return False


def watch() -> int:
    WATCH_DIR.mkdir(parents=True, exist_ok=True)
    cache_path = WATCH_DIR / "last-seen.json"
    try:
        seen = subprocess.run([*SSH, VM_HOST, "cat", str(VM_STATE)], capture_output=True, text=True, timeout=30)
        data = json.loads(seen.stdout) if seen.returncode == 0 else None
    except (OSError, ValueError, subprocess.TimeoutExpired):
        data = None
    if isinstance(data, dict) and {"month", "hours", "limit"} <= set(data):
        save(cache_path, {key: data[key] for key in ("month", "hours", "limit")})
    if blocked(load(cache_path), time.time()):
        script = f'if [ -e "$HOME/{CONFIG}" ]; then mv -f "$HOME/{CONFIG}" "$HOME/{ASIDE}"; fi'
    else:
        script = f'if [ -e "$HOME/{ASIDE}" ]; then mv -n "$HOME/{ASIDE}" "$HOME/{CONFIG}"; fi'
    failed = [host for host in CALLERS if not on_caller(host, script)]
    if failed:
        print("burst_hours: could not update " + ", ".join(failed), file=sys.stderr)
    return 1 if failed else 0


def main(argv: list[str]) -> int:
    action = argv[0] if len(argv) == 1 else ""
    if action == "tick":
        return tick()
    if action == "count":
        return count()
    if action == "watch":
        return watch()
    if action == "status":
        state = load(VM_STATE) or load(WATCH_DIR / "last-seen.json")
        if not state:
            print("no hours recorded yet")
            return 1
        print(f"{state['month']}: {state['hours']:.1f} of {state['limit']:g} h used")
        return 0
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
