#!/usr/bin/env python3
"""Hold, release and show the shared kits' ledger state on Powerboat.

A HELD heading is a deliberate keep-out: bench work, a card swap, an operator
investigation. It is not a failure, so it never uses RESTORE_INCOMPLETE. Every
scheduler treats HELD as not free, exactly like a claim, and an expired hold
stays HELD (status flags it) until someone releases it.

    kit_hold.py status [--json]
    kit_hold.py hold KIT --owner NAME --reason TEXT [--until ISO | --for 2h] [--force]
    kit_hold.py release KIT --owner NAME (--unchanged | --verified EVIDENCE) [--force]

KIT is A, B, J8G (also D25, TRWU8J8G), CBL (also TRWU8CBL) or a kit that joined
the pool by itself (kit_join.py), by its short name or serial. Releasing a hold
someone else owns needs --force. `--unchanged` is only accepted when the kit was
FREE before the hold; it re-issues that FREE heading. Otherwise verify the kit's
baseline and pass the evidence with --verified. A write takes the kit's ledger
locks without waiting and refuses if any kit lock is held by a running job.

A hold on a joined kit also covers the same board after a clean install, although
the kit then has another ID and network address: see kit_join.py.
"""
from __future__ import annotations

import argparse
import datetime as dt
import fcntl
import json
import os
from pathlib import Path
import re
import sys
import tempfile

HOME = Path(os.environ.get("KIT_HOLD_HOME") or Path.home())
KS = HOME / "kit-status"
FHL = HOME / "fes-hil/locks"
SOFIA = dt.timezone(dt.timedelta(hours=2))  # Powerboat runs Europe/Sofia; ledgers use local time


def _kits() -> dict[str, dict]:
    kits = {}
    for k in ("A", "B"):
        kits[k] = {"label": k, "kit_id": f"kit{k}", "status": KS / f"kit{k}-STATUS.md",
                   "write_locks": (KS / f"kit{k}.lock", KS / f"kit{k}-STATUS.md.lock"),
                   "locks": (KS / f"kit{k}.lock", KS / f"kit{k}-STATUS.md.lock", FHL / f"lander-kit{k}.lock",
                             FHL / f"kit{k}.lock", HOME / f"tmp/lander-kit{k}.lock")}
    # A joined kit's ledger has another name, but its locks do not (de25_pool.py).
    joined = {p.name[len("joined-de25-"):-len("-STATUS.md")]: p for p in sorted(KS.glob("joined-de25-*-STATUS.md"))}
    de25 = {"TRWU8J8G": KS / "de25-TRWU8J8G-STATUS.md", "TRWU8CBL": KS / "de25-TRWU8CBL-STATUS.md"}
    for serial, status in {**joined, **de25}.items():
        name = serial[-3:].upper()
        base = KS / f"de25-{serial}-STATUS"
        kits[name] = {"label": "D25", "kit_id": f"de25-{name.lower()}", "serial": serial, "status": status,
                      "write_locks": (Path(f"{base}.lock"), Path(f"{base}.md.lock")),
                      "locks": (Path(f"{base}.lock"), Path(f"{base}.md.lock"), KS / f"de25-{serial}-UART.lock",
                                FHL / f"de25-{name.lower()}.lock")}
    return kits


KITS = _kits()
ALIASES = {"D25": "J8G", "KITA": "A", "KITB": "B",
           **{info["serial"].upper(): name for name, info in KITS.items() if "serial" in info}}
STATE_RE = re.compile(r"\bKIT (\S+) (FREE|IN USE|HELD|HOLD|RESTORE_INCOMPLETE|CLAIMED)\b")
HELD_RE = re.compile(r"\bKIT \S+ HELD \((?P<kit>[^)]*)\) — owner (?P<owner>[^;]*); reason (?P<reason>[^;]*); "
                     r"until (?P<until>\S+); held (?P<held>\S+?)\.?$")
BAD_TEXT = re.compile(r"\b(?:FREE|RESTORE_INCOMPLETE|IN USE|HELD|HOLD)\b|[;|\n\r]", re.I)


class Refused(Exception):
    pass


def kit(name: str) -> tuple[str, dict]:
    key = ALIASES.get(name.upper(), name.upper())
    if key not in KITS:
        raise Refused(f"unknown kit {name!r}; use {', '.join(KITS)}")
    return key, KITS[key]


def headings(path: Path) -> list[str]:
    try:
        return [line for line in path.read_text(errors="replace").splitlines() if line.startswith("## ")]
    except FileNotFoundError:
        return []


def heading_state(heading: str) -> str:
    """The state token of a ledger heading: the first `KIT <label> <STATE>` in it."""
    m = STATE_RE.search(heading)
    if not m:
        return "UNKNOWN"
    return "HELD" if m.group(2) == "HOLD" else m.group(2)


def is_held(heading: str) -> bool:
    return heading_state(heading) == "HELD"


def parse_hold(heading: str) -> dict | None:
    m = HELD_RE.search(heading)
    return m.groupdict() if m else None


def now() -> dt.datetime:
    return dt.datetime.now(SOFIA)


def held_lock_ids() -> set | None:
    """(major, minor, inode) of every flock in /proc/locks; never acquires anything."""
    try:
        rows = Path("/proc/locks").read_text().splitlines()
    except OSError:
        return None
    ids = set()
    for row in rows:
        for field in row.split():
            parts = field.split(":")
            if len(parts) == 3 and all(p for p in parts):
                try:
                    ids.add((int(parts[0], 16), int(parts[1], 16), int(parts[2])))
                except ValueError:
                    pass
    return ids


def lock_held(path: Path, held: set | None) -> bool:
    try:
        st = os.stat(path)
    except FileNotFoundError:
        return False
    if held is not None:
        return (os.major(st.st_dev), os.minor(st.st_dev), st.st_ino) in held
    fd = os.open(path, os.O_RDONLY)
    try:
        fcntl.flock(fd, fcntl.LOCK_SH | fcntl.LOCK_NB)
        fcntl.flock(fd, fcntl.LOCK_UN)
        return False
    except BlockingIOError:
        return True
    finally:
        os.close(fd)


def describe(name: str, info: dict, at: dt.datetime | None = None) -> dict:
    heads = headings(info["status"])
    last = heads[-1] if heads else ""
    state = heading_state(last) if last else "UNKNOWN"
    held = held_lock_ids()
    out = {"kit": name, "state": state, "heading": last[3:300],
           "locks_held": [str(p) for p in info["locks"] if lock_held(p, held)]}
    if state == "HELD":
        hold = parse_hold(last) or {}
        out.update({k: hold.get(k) for k in ("owner", "reason", "until", "held")})
        until = hold.get("until")
        if until and until != "none":
            try:
                out["expired"] = dt.datetime.fromisoformat(until) <= (at or now())
            except ValueError:
                out["expired"] = None
    return out


def status_lines(at: dt.datetime | None = None) -> list[str]:
    lines = []
    for name, info in KITS.items():
        d = describe(name, info, at)
        if d["state"] == "HELD":
            flag = " EXPIRED" if d.get("expired") else ""
            detail = f"owner {d.get('owner')}; reason {d.get('reason')}; until {d.get('until')}{flag}"
        else:
            detail = d["heading"][:160]
        locks = f" [locks held: {', '.join(Path(p).name for p in d['locks_held'])}]" if d["locks_held"] else ""
        lines.append(f"{name:4} {d['state']:18} {detail}{locks}")
    return lines


def _append(path: Path, text: str) -> None:
    with path.open("a") as handle:
        handle.write(text)
        handle.flush()
        os.fsync(handle.fileno())


class LedgerLocks:
    """Take the kit's ledger locks without waiting; refuse when any kit lock is held."""

    def __init__(self, info: dict):
        self.info = info
        self.fds: list[int] = []

    def __enter__(self):
        held = held_lock_ids()
        busy = [p for p in self.info["locks"] if lock_held(p, held)]
        if busy:
            raise Refused("kit lock held by a running job: " + ", ".join(str(p) for p in busy))
        for path in self.info["write_locks"]:
            path.parent.mkdir(parents=True, exist_ok=True)
            fd = os.open(path, os.O_RDWR | os.O_CREAT, 0o664)
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                os.close(fd)
                self.__exit__()
                raise Refused(f"kit lock held by a running job: {path}")
            self.fds.append(fd)
        return self

    def __exit__(self, *exc):
        for fd in self.fds:
            try:
                fcntl.flock(fd, fcntl.LOCK_UN)
            finally:
                os.close(fd)
        self.fds = []


def _clean(label: str, value: str) -> str:
    value = " ".join(value.split())
    if not value or len(value) > 240 or BAD_TEXT.search(value):
        raise Refused(f"{label} must be 1-240 characters without ';', '|' or the words FREE, IN USE, HELD, HOLD, RESTORE_INCOMPLETE")
    return value


def _until(args, at: dt.datetime) -> str:
    if args.until and args.duration:
        raise Refused("use --until or --for, not both")
    if args.until:
        value = dt.datetime.fromisoformat(args.until)
        if value.tzinfo is None:
            value = value.replace(tzinfo=SOFIA)
        return value.isoformat(timespec="seconds")
    if args.duration:
        m = re.fullmatch(r"(\d+)([mhd])", args.duration)
        if not m:
            raise Refused("--for takes e.g. 30m, 4h or 2d")
        delta = {"m": dt.timedelta(minutes=1), "h": dt.timedelta(hours=1), "d": dt.timedelta(days=1)}[m.group(2)]
        return (at + int(m.group(1)) * delta).isoformat(timespec="seconds")
    return "none"


def hold(args) -> str:
    name, info = kit(args.kit)
    owner = _clean("owner", args.owner)
    reason = _clean("reason", args.reason)
    at = now()
    until = _until(args, at)
    with LedgerLocks(info):
        heads = headings(info["status"])
        last = heads[-1] if heads else ""
        state = heading_state(last) if last else "UNKNOWN"
        current = parse_hold(last) if state == "HELD" else None
        renew = current is not None and current["owner"] == owner
        if state != "FREE" and not renew and not args.force:
            raise Refused(f"{name} is {state}, not FREE; only the holder may renew a hold, "
                          f"and holding a kit in any other state needs --force. Last: {last[:160]}")
        line = (f"\n## KIT {info['label']} HELD ({info['kit_id']}) — owner {owner}; reason {reason}; "
                f"until {until}; held {at.isoformat(timespec='seconds')}.\n")
        _append(info["status"], line)
    return line.strip()


def release(args) -> str:
    name, info = kit(args.kit)
    owner = _clean("owner", args.owner)
    if bool(args.unchanged) == bool(args.verified):
        raise Refused("pass exactly one of --unchanged or --verified EVIDENCE")
    if args.verified and not Path(args.verified).exists():
        raise Refused(f"evidence path does not exist: {args.verified}")
    at = now()
    with LedgerLocks(info):
        heads = headings(info["status"])
        last = heads[-1] if heads else ""
        if not is_held(last):
            raise Refused(f"{name} is not HELD. Last: {last[:160]}")
        current = parse_hold(last) or {"owner": "?"}
        if current["owner"] != owner and not args.force:
            raise Refused(f"{name} is held by {current['owner']}; releasing someone else's hold needs --force")
        index = len(heads) - 1
        while index >= 0 and is_held(heads[index]):
            index -= 1
        before = heads[index] if index >= 0 else ""
        forced = f" (forced over holder {current['owner']})" if current["owner"] != owner else ""
        stamp = at.isoformat(timespec="seconds")
        if args.unchanged:
            if heading_state(before) != "FREE":
                raise Refused(f"{name} was {heading_state(before)} before the hold, so --unchanged cannot "
                              "release it; verify the baseline and pass --verified EVIDENCE")
            line = (f"\n{before} | hold by {current['owner']} released by {owner}{forced}; "
                    f"kit unchanged during the hold; released {stamp}.\n")
        else:
            line = (f"\n## KIT {info['label']} FREE (baseline verified) — {info['kit_id']}; hold by "
                    f"{current['owner']} released by {owner}{forced}; baseline verified, evidence "
                    f"{args.verified}; released {stamp}.\n")
        _append(info["status"], line)
    return line.strip()


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = parser.add_subparsers(dest="command", required=True)
    st = sub.add_parser("status")
    st.add_argument("--json", action="store_true")
    h = sub.add_parser("hold")
    h.add_argument("kit")
    h.add_argument("--owner", required=True)
    h.add_argument("--reason", required=True)
    h.add_argument("--until")
    h.add_argument("--for", dest="duration")
    h.add_argument("--force", action="store_true")
    r = sub.add_parser("release")
    r.add_argument("kit")
    r.add_argument("--owner", required=True)
    r.add_argument("--unchanged", action="store_true")
    r.add_argument("--verified")
    r.add_argument("--force", action="store_true")
    args = parser.parse_args(argv)
    try:
        if args.command == "status":
            if args.json:
                print(json.dumps([describe(n, i) for n, i in KITS.items()], indent=2))
            else:
                print("\n".join(status_lines()))
        elif args.command == "hold":
            print(hold(args))
        else:
            print(release(args))
    except Refused as error:
        print(f"refused: {error}", file=sys.stderr)
        return 3
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
