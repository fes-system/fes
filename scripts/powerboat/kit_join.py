#!/usr/bin/env python3
"""Add DE25 kits in developer mode to the test pool.

One pass, meant for a timer: find the kits that announce themselves on the
network, and read each one over SSH. A DE25 Linux kit in developer mode that the
pool does not know gets a restore record, an address for ``kssh`` and a status
file. ``de25_pool.py`` then offers it to jobs that accept joined kits.
When exactly one unbound local DE25 USB-serial device matches the kit, this
records that verified console so a ``--needs-serial --joined-kits`` job can
use it.

A joined kit belongs to the person who uses it, so its record is simply how that
person left it. While the kit is free and idle, each pass brings the record up
to date, and so does the pool just before a job gets the kit. A kit whose last
job could not restore it stays out of the pool until its state matches the
record again.

A clean install gives a kit a new target ID, network address and name, and
nothing it reports says which board it is. So no new kit joins while a joined
kit that is held is silent: it may be that kit, set up again.

This never writes to a kit, and never touches a kit registered by hand. The pool
reads developer mode and hold itself before every job, so a kit that is held,
off or out of developer mode needs no change here.
"""

from __future__ import annotations

import argparse
import datetime
import fcntl
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import secrets
import select
import socket
import struct
import subprocess
import sys
import tempfile
import termios
import time

import de25_pool as pool


DEFAULT_ADDRESS_DIR = Path("/home/deano/lander-hilq/kits/joined")
SERVICE = "_fogcast._tcp.local"
BROWSE_SECONDS = 3.0
KIT_SECONDS = 30
SERIAL_MATCH_TIMEOUT = 2.0
SERIAL_MATCH_GRACE = 0.15
SERIAL_WRITE_SECONDS = 10
SERIAL_MAX_BYTES = 65536
TARGET_ID_RE = re.compile(r"[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}")
MAC_RE = re.compile(r"[0-9a-f]{2}(:[0-9a-f]{2}){5}")
RECORD_RE = re.compile(r"current-restore-de25(-[A-Za-z0-9]+)?\.json")
SHA256_RE = re.compile(r"[0-9a-f]{64}")
# The names kssh knows by itself, and the DE10 kits' names.
RESERVED_SHORTS = {"A", "B", "D25", "J8G", "CBL"}
STATE_KEYS = ("image_sha256", "kit_sw", "boot_id", "baseline_state_sha256")

# The native block is the same text as in hil-de25-core.sh's snapshot.py, whose
# SHA-256 the restore check compares with the record. The token stays on the kit.
PROBE = r"""
part() { printf '\n@@%s\n' "$1"; }
api() { curl -fsS -m 10 -H "Authorization: Bearer $token" "http://127.0.0.1:8182$1"; }
token=$(grep '^token' /media/fat/fogcast/agent.toml | cut -d= -f2 | xargs)
part machine; uname -m
part dev_mode; cat /media/fat/fogcast/dev-mode.json 2>/dev/null
part target_id; cat /media/fat/fogcast/target-id
part kit_sw; basename "$(readlink -f /run/fogcast/software/current)"
part health; api /v1/health
part status; api /v1/status
part lease; api /v1/kit/lease
part native
printf 'boot_id='; cat /proc/sys/kernel/random/boot_id; printf '\nkernel='; uname -r; printf '\nmac='; cat /sys/class/net/eth0/address; printf '\nmounts\n'; awk '$2=="/" || $2=="/media/fat" || $2=="/run/fogcast/fesdata3"' /proc/mounts
"""


class Unusable(Exception):
    """Why a kit does not join, or keeps its present record, in this pass."""


def _skip_name(data: bytes, at: int) -> int:
    while True:
        length = data[at]
        if length >= 0xC0:
            return at + 2
        at += 1 + length
        if length == 0:
            return at


def announced_target(data: bytes) -> str | None:
    """The target_id in a DNS-SD answer, or None."""
    try:
        questions, *answers = struct.unpack_from("!4H", data, 4)
        at = 12
        for _ in range(questions):
            at = _skip_name(data, at) + 4
        for _ in range(sum(answers)):
            at = _skip_name(data, at)
            kind, _, _, size = struct.unpack_from("!HHIH", data, at)
            at += 10
            end = at + size
            while kind == 16 and at < end:
                text = data[at + 1:at + 1 + data[at]].decode("ascii", "replace")
                at += 1 + data[at]
                if text.startswith("target_id=") and TARGET_ID_RE.fullmatch(text[10:]):
                    return text[10:]
            at = end
    except (IndexError, struct.error):
        pass
    return None


def browse(seconds: float = BROWSE_SECONDS) -> dict[str, str]:
    """Address by target_id of every kit that answers. Two addresses for one ID: neither."""
    name = b"".join(bytes([len(label)]) + label.encode() for label in SERVICE.split(".")) + b"\0"
    # 0x8000 asks for an answer to this socket instead of to the whole network.
    query = struct.pack("!6H", 0, 0, 1, 0, 0, 0) + name + struct.pack("!2H", 12, 0x8001)
    found: dict[str, set[str]] = {}
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
        sock.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_TTL, 255)
        for _ in range(2):
            sock.sendto(query, ("224.0.0.251", 5353))
            deadline = time.monotonic() + seconds / 2
            while (left := deadline - time.monotonic()) > 0:
                sock.settimeout(left)
                try:
                    data, (address, _) = sock.recvfrom(9000)
                except TimeoutError:
                    break
                target = announced_target(data)
                if target:
                    found.setdefault(target, set()).add(address)
    return {target: addresses.pop() for target, addresses in found.items() if len(addresses) == 1}


def probe(address: str, script: str = PROBE) -> dict[str, str]:
    """Read one kit over SSH, without changing it."""
    kssh = os.environ.get("DE25_KSSH") or str(pool.DEFAULT_KSSH)
    try:
        result = subprocess.run([kssh, address, script], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                stderr=subprocess.DEVNULL, timeout=KIT_SECONDS)
    except (OSError, subprocess.TimeoutExpired) as error:
        raise Unusable("it does not answer over SSH") from error
    if result.returncode:
        raise Unusable("it does not answer over SSH")
    parts = {}
    for part in result.stdout.decode(errors="replace").split("\n@@")[1:]:
        key, _, value = part.partition("\n")
        parts[key] = value
    return parts


def _object(parts: dict[str, str], key: str) -> dict:
    try:
        value = json.loads(parts.get(key, ""))
    except ValueError:
        value = None
    if not isinstance(value, dict):
        raise Unusable(f"it gave no {key.replace('_', ' ')}")
    return value


def read_state(parts: dict[str, str], target_id: str) -> dict:
    """The record fields, MAC and native text of an idle DE25 kit in developer mode."""
    if parts.get("machine", "").strip() != "aarch64":
        raise Unusable("it is not a DE25 kit running Linux")
    if parts.get("target_id", "").strip() != target_id:
        raise Unusable("it announces another ID than it has")
    if _object(parts, "dev_mode").get("enabled") is not True:
        raise Unusable("developer mode is off")
    health = _object(parts, "health")
    if (health.get("ready") is not True or _object(parts, "lease").get("state") != "free"
            or _object(parts, "status").get("state") != "idle"):
        raise Unusable("it is in use")
    native = parts.get("native", "")
    fields = dict(line.split("=", 1) for line in native.splitlines()[:6] if "=" in line)
    state = {
        "image_sha256": str((health.get("artifacts") or {}).get("image_sha256")),
        "kit_sw": parts.get("kit_sw", "").strip(),
        "boot_id": str(health.get("boot_id")),
        "baseline_state_sha256": hashlib.sha256(native.encode()).hexdigest(),
        "mac": fields.get("mac", ""),
        "native": native,
    }
    if not (SHA256_RE.fullmatch(state["image_sha256"]) and SHA256_RE.fullmatch(state["kit_sw"])
            and MAC_RE.fullmatch(state["mac"]) and fields.get("boot_id") == state["boot_id"]):
        raise Unusable("its image, software, network or boot identity is missing")
    return state


def _records() -> dict[str, dict]:
    """The pool's restore records by target_id."""
    records = {}
    for path in sorted(pool.baselines_dir().glob("current-restore-de25*.json")):
        if not RECORD_RE.fullmatch(path.name):  # a backup of a record
            continue
        try:
            record = json.loads(path.read_text())
        except (OSError, ValueError):
            continue
        if isinstance(record, dict) and record.get("target_id"):
            records[record["target_id"]] = record
    return records


def _ledger_holds(status: Path) -> bool:
    heading = pool._last_heading(status) if status.is_file() else ""
    return bool(re.search(r"\bKIT \S+ (HELD|HOLD)\b", heading))


def _check_new_kit(records: dict[str, dict], found: dict[str, str]) -> None:
    for record in records.values():
        if (isinstance(record.get("joined"), dict) and record["target_id"] not in found
                and _ledger_holds(pool.kit_status_dir() / f"joined-de25-{record.get('serial')}-STATUS.md")):
            raise Unusable(f"it may be {record.get('kit_id')} set up again, which is held and silent; "
                           "release that hold if this is another kit")


def _write(path: Path, text: str) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, temp = tempfile.mkstemp(prefix=f".{path.name}.", suffix=".tmp", dir=path.parent)
    try:
        with os.fdopen(fd, "w") as stream:
            stream.write(text)
        os.chmod(temp, 0o664)
        os.replace(temp, path)
    except BaseException:
        Path(temp).unlink(missing_ok=True)
        raise


def _differs(old: dict, new: dict, native: str) -> bool:
    """Whether more than a restart separates the kit from its record.

    Like de25_restore.py: only the boot ID in the native state may have changed.
    """
    recorded = native.replace(f"boot_id={new['boot_id']}\n", f"boot_id={old.get('boot_id')}\n", 1)
    return (any(old.get(key) != new[key] for key in ("image_sha256", "kit_sw"))
            or old.get("baseline_state_sha256") != hashlib.sha256(recorded.encode()).hexdigest())


def _validate_serial_binding(serial: str, target_id: str, records: dict[str, dict],
                             boards: dict[str, dict], *,
                             usb_serial: str = "", uart_dev: str = "") -> tuple[str, str]:
    """Validate an explicit or preserved USB-serial binding without guessing by tty index."""
    usb = usb_serial.strip()
    dev = uart_dev.strip()
    if not usb and not dev:
        return "", ""
    if usb and not re.fullmatch(r"[A-Za-z0-9]{4,32}", usb):
        raise Unusable(f"invalid USB serial {usb!r}")
    if dev:
        match = pool._SERIAL_BY_ID_RE.match(Path(dev).name)
        if not match:
            raise Unusable(f"USB-serial device {dev} does not match expected DE25-Nano by-id format")
        dev_usb = match.group(1)
        if usb and usb.upper() != dev_usb.upper():
            raise Unusable(f"USB serial {usb} does not match device {dev} ({dev_usb})")
        usb = dev_usb
    else:
        dev = str(pool.serial_device_path(usb))
    if not Path(dev).exists():
        raise Unusable(f"local USB-serial device {dev} does not exist")
    dev_real = os.path.realpath(dev)
    for other_serial, other in boards.items():
        if other_serial == serial:
            continue
        if other_serial.upper() == usb.upper():
            raise Unusable(f"USB serial {usb} belongs to kit {other_serial}")
        other_dev = str(other.get("uart_dev") or "").strip()
        if other_dev and (other_dev == dev or os.path.realpath(other_dev) == dev_real):
            raise Unusable(f"USB-serial device {dev} is already bound to kit {other_serial}")
    for other_tid, rec in records.items():
        if other_tid == target_id or not isinstance(rec, dict):
            continue
        other_usb = str(rec.get("usb_serial") or "").strip()
        other_dev = str(rec.get("uart_dev") or "").strip()
        if other_usb and other_usb.upper() == usb.upper():
            raise Unusable(f"USB serial {usb} is already bound to {rec.get('serial') or other_tid}")
        if other_dev and (other_dev == dev or os.path.realpath(other_dev) == dev_real):
            raise Unusable(f"USB-serial device {dev} is already bound to {rec.get('serial') or other_tid}")
    return usb, dev


def _drain_fd(fd: int, limit: int = SERIAL_MAX_BYTES) -> None:
    drained = 0
    while drained < limit:
        try:
            chunk = os.read(fd, min(4096, limit - drained))
        except (BlockingIOError, InterruptedError):
            break
        except OSError:
            break
        if not chunk:
            break
        drained += len(chunk)


def match_serial_console(address: str, candidates: dict[str, Path], *,
                         status_dir: Path | None = None,
                         held_locks: set[Path] | None = None,
                         timeout: float = SERIAL_MATCH_TIMEOUT) -> tuple[str, str]:
    """Correlate a joined kit over SSH with a single local DE25 USB-serial device.

    Writes a random nonce to ``/dev/ttyS0`` on the kit while holding each unbound
    candidate's ``de25-<USB_SERIAL>-UART.lock`` non-blocking. Returns
    ``(usb_serial, uart_dev)`` only when exactly one candidate observes the nonce.
    """
    if not candidates:
        return "", ""
    sdir = status_dir or pool.kit_status_dir()
    already_held = {p.resolve() for p in (held_locks or ())}
    opened: dict[int, tuple[str, Path]] = {}
    buffers: dict[int, bytearray] = {}
    lock_fds: list[int] = []
    try:
        for usb_serial, path in sorted(candidates.items()):
            lock_path = sdir / f"de25-{usb_serial}-UART.lock"
            lfd: int | None = None
            if lock_path.resolve() not in already_held:
                try:
                    lock_path.parent.mkdir(parents=True, exist_ok=True)
                    lfd = os.open(lock_path, os.O_RDWR | os.O_CREAT, 0o664)
                except OSError:
                    continue
                try:
                    fcntl.flock(lfd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except BlockingIOError:
                    os.close(lfd)
                    continue
            try:
                dfd = os.open(path, os.O_RDONLY | os.O_NOCTTY | os.O_NONBLOCK)
            except OSError:
                if lfd is not None:
                    os.close(lfd)
                continue
            try:
                if os.isatty(dfd):
                    attrs = termios.tcgetattr(dfd)
                    attrs[0] = attrs[1] = attrs[3] = 0
                    attrs[2] = termios.CS8 | termios.CREAD | termios.CLOCAL
                    attrs[4] = attrs[5] = termios.B115200
                    termios.tcsetattr(dfd, termios.TCSANOW, attrs)
                _drain_fd(dfd)
            except (OSError, termios.error):
                os.close(dfd)
                if lfd is not None:
                    os.close(lfd)
                continue
            if lfd is not None:
                lock_fds.append(lfd)
            opened[dfd] = (usb_serial, path)
            buffers[dfd] = bytearray()
        if not opened:
            return "", ""
        token = f"FES_SERIAL_MATCH_{secrets.token_hex(8)}"
        token_bytes = token.encode("ascii")
        kssh = os.environ.get("DE25_KSSH") or str(pool.DEFAULT_KSSH)
        try:
            result = subprocess.run(
                [kssh, address, f"printf '\\n{token}\\n' > /dev/ttyS0"],
                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL, timeout=SERIAL_WRITE_SECONDS,
            )
        except (OSError, subprocess.TimeoutExpired):
            return "", ""
        if result.returncode != 0:
            return "", ""
        matched: set[str] = set()
        deadline = time.monotonic() + timeout
        open_fds = list(opened)
        while open_fds:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                break
            try:
                readable, _, _ = select.select(open_fds, [], [], remaining)
            except (OSError, ValueError):
                break
            for fd in readable:
                usb_serial, _ = opened[fd]
                buf = buffers[fd]
                try:
                    chunk = os.read(fd, 4096)
                except (BlockingIOError, InterruptedError):
                    continue
                except OSError:
                    open_fds.remove(fd)
                    continue
                if not chunk:
                    open_fds.remove(fd)
                    continue
                if len(buf) < SERIAL_MAX_BYTES:
                    buf.extend(chunk[:SERIAL_MAX_BYTES - len(buf)])
                if usb_serial not in matched and token_bytes in buf:
                    matched.add(usb_serial)
                    deadline = min(deadline, time.monotonic() + SERIAL_MATCH_GRACE)
        if len(matched) == 1:
            usb_serial = next(iter(matched))
            return usb_serial, str(candidates[usb_serial])
        return "", ""
    finally:
        for dfd in reversed(list(opened)):
            try:
                os.close(dfd)
            except OSError:
                pass
        for lfd in reversed(lock_fds):
            try:
                fcntl.flock(lfd, fcntl.LOCK_UN)
                os.close(lfd)
            except OSError:
                pass


def _candidate_usb_serials(serial: str, target_id: str, records: dict[str, dict],
                           boards: dict[str, dict]) -> dict[str, Path]:
    """Return local DE25 USB-serial paths not owned by any other registered or joined kit."""
    reserved: set[str] = set()
    for other_serial, other in boards.items():
        if other_serial == serial:
            continue
        if not other.get("joined"):
            reserved.add(other_serial.upper())
        other_usb = str(other.get("usb_serial") or "").strip()
        if other_usb:
            reserved.add(other_usb.upper())
        other_dev = str(other.get("uart_dev") or "").strip()
        if other_dev:
            match = pool._SERIAL_BY_ID_RE.match(Path(other_dev).name)
            if match:
                reserved.add(match.group(1).upper())
    for other_tid, rec in records.items():
        if other_tid == target_id or not isinstance(rec, dict):
            continue
        other_usb = str(rec.get("usb_serial") or "").strip()
        if other_usb:
            reserved.add(other_usb.upper())
        other_dev = str(rec.get("uart_dev") or "").strip()
        if other_dev:
            match = pool._SERIAL_BY_ID_RE.match(Path(other_dev).name)
            if match:
                reserved.add(match.group(1).upper())
    return {
        usb: path
        for usb, path in pool.discover_local_usb_serials().items()
        if usb.upper() not in reserved
    }


def _update_record(board: dict, old: dict | None, state: dict, **fields: object) -> list[str]:
    """Write the kit's record if its state or address changed. Returns the names of what changed."""
    record = {**(old or {}), **state, **fields}
    for key in ("usb_serial", "uart_dev"):
        if key in fields and not fields[key]:
            record.pop(key, None)
    changed = [key for key in (*STATE_KEYS, "address", "usb_serial", "uart_dev")
               if (old or {}).get(key) != record.get(key)]
    if changed:
        now = datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds")
        record.update(verified_at_utc=now, source="kit_join.py: the state its owner left it in")
        _write(Path(board["restore_baseline"]), json.dumps(record, indent=2, sort_keys=True) + "\n")
    return changed


def renew(board: dict) -> str:
    """Bring a free kit's record up to date for the job that is about to get it.

    The caller holds the kit's locks. Its person may have changed the kit since the
    last pass. Returns what changed, or "".
    """
    old = json.loads(Path(board["restore_baseline"]).read_text())
    seen = read_state(probe(old["address"]), old["target_id"])
    if old["joined"].get("mac") != seen["mac"]:
        raise Unusable(f"its network address {seen['mac']} is not the recorded {old['joined'].get('mac')}")
    return ", ".join(_update_record(board, old, {key: seen[key] for key in STATE_KEYS}))


def join(target_id: str, address: str, records: dict[str, dict], found: dict[str, str],
         *, usb_serial: str = "", uart_dev: str = "") -> str:
    """Add or refresh one kit. Returns what changed, or ""."""
    old = records.get(target_id)
    if old is None:
        _check_new_kit(records, found)
    seen = read_state(probe(address), target_id)
    state = {key: seen[key] for key in STATE_KEYS}
    mac = seen["mac"]
    if old is not None and old["joined"].get("mac") != mac:
        raise Unusable(f"its network address {mac} is not the recorded {old['joined'].get('mac')}")
    # A kit cannot read its board's USB serial number, so it gets one from its MAC.
    serial = old["serial"] if old else "NET" + mac.replace(":", "")[-6:].upper()
    boards = pool.discover_boards()
    board = boards.get(serial) or pool._build_board(serial, pool.kit_status_dir(), joined=True)
    short = board["short"]
    if old is None and (short in RESERVED_SHORTS or short in {other["short"] for other in boards.values()}):
        raise Unusable(f"the short name {short} is taken")

    fds = []
    try:
        for lock in board["locks"]:
            lock.parent.mkdir(parents=True, exist_ok=True)
            fds.append(os.open(lock, os.O_RDWR | os.O_CREAT, 0o664))
            fcntl.flock(fds[-1], fcntl.LOCK_EX | fcntl.LOCK_NB)
        # A job may have come and gone since the kit was read.
        if read_state(probe(address), target_id) != seen:
            raise Unusable("it changed while it was read")
        now = datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds")
        status = board["status"]
        heading = pool._last_heading(status) if status.is_file() else ""
        free = not heading or pool._heading_free(board, heading)
        if _ledger_holds(status):
            raise Unusable("its status file holds it")
        if not free and _differs(old or {}, state, seen["native"]):
            raise Unusable("its last job left it in another state than the record")
        address_file = Path(os.environ.get("DE25_JOINED_DIR") or DEFAULT_ADDRESS_DIR) / short
        if not address_file.is_file() or address_file.read_text().strip() != address:
            _write(address_file, address + "\n")
        if usb_serial or uart_dev:
            bound_usb, bound_dev = _validate_serial_binding(
                serial, target_id, records, boards, usb_serial=usb_serial, uart_dev=uart_dev)
        else:
            prev_usb = str((old or {}).get("usb_serial") or "").strip()
            prev_dev = str((old or {}).get("uart_dev") or "").strip()
            bound_usb, bound_dev = "", ""
            if old is not None and (prev_usb or prev_dev) and old.get("boot_id") == state["boot_id"]:
                try:
                    bound_usb, bound_dev = _validate_serial_binding(
                        serial, target_id, records, boards, usb_serial=prev_usb, uart_dev=prev_dev)
                except Unusable:
                    bound_usb, bound_dev = "", ""
            if not bound_dev:
                cand_usb, cand_dev = match_serial_console(
                    address, _candidate_usb_serials(serial, target_id, records, boards),
                    status_dir=pool.kit_status_dir(), held_locks=set(board["locks"]))
                if cand_dev:
                    try:
                        bound_usb, bound_dev = _validate_serial_binding(
                            serial, target_id, records, boards, usb_serial=cand_usb, uart_dev=cand_dev)
                    except Unusable:
                        bound_usb, bound_dev = "", ""
        caps = ["ssh", "serial"] if bound_dev else ["ssh"]
        changed = _update_record(
            board, old, state, schema=1, kit_id=board["kit_id"], serial=serial, target_id=target_id,
            address=address, mac=mac, capabilities=caps,
            joined={"mac": mac, "since": old["joined"].get("since") if old else now},
            usb_serial=bound_usb, uart_dev=bound_dev)
        if heading and free:
            return "refreshed " + ", ".join(changed) if changed else ""
        # The pool uses the kit as soon as this says FREE, so it comes last.
        line = f"\n## {board['free_marker']} — {board['kit_id']}; {'back in its recorded state' if heading else 'joined'} {now}.\n"
        if status.is_file():
            pool._append_status(status, line)
        else:
            _write(status, f"# DE25 kit {short} at {address}, joined by kit_join.py\n{line}")
        return "is free again" if heading else "joined the pool"
    except BlockingIOError as error:
        raise Unusable("a job has it") from error
    finally:
        for fd in reversed(fds):
            os.close(fd)


def run(found: dict[str, str]) -> int:
    """One pass over the announced kits. Trouble with one kit does not stop the others."""
    records = _records()
    failed = 0
    for target_id, address in sorted(found.items()):
        old = records.get(target_id)
        if (old is not None and not isinstance(old.get("joined"), dict)) or not ipaddress.ip_address(address).is_private:
            continue
        try:
            result = join(target_id, address, records, found)
            records = _records()
        except Unusable as reason:
            result = f"left as it is: {reason}"
        except (OSError, ValueError, KeyError) as error:
            failed = 1
            result = f"failed: {error!r}"
        if result:
            print(f"kit_join: {old['kit_id'] if old else target_id} at {address} {result}", flush=True)
    return failed


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--list", action="store_true", help="only list the kits that answer on the network")
    args = parser.parse_args(argv)
    found = browse()
    if args.list:
        print(json.dumps(found, indent=2, sort_keys=True))
        return 0
    return run(found)


if __name__ == "__main__":
    sys.exit(main())
