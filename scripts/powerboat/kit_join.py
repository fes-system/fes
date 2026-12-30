#!/usr/bin/env python3
"""Add DE25 kits in developer mode to the test pool.

One pass, meant for a timer: find the kits that announce themselves on the
network, and read each one over SSH. A DE25 Linux kit in developer mode that the
pool does not know gets a restore record, an address for ``kssh`` and a status
file. ``de25_pool.py`` then offers it to jobs that accept joined kits.

A joined kit belongs to the person who uses it, so its record is simply how that
person left it. While the kit is free and idle, each pass brings the record up
to date, and so does the pool just before a job gets the kit. A kit whose last
job could not restore it stays out of the pool until its state matches the
record again.

This never writes to a kit, and never touches a kit registered by hand. The pool
reads developer mode and hold itself before every job, so a kit that is held,
off or out of developer mode needs no change here.
"""

from __future__ import annotations

import argparse
import datetime
import fcntl
import hashlib
import http.client
import ipaddress
import json
import os
from pathlib import Path
import re
import socket
import struct
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

import de25_pool as pool


DEFAULT_ADDRESS_DIR = Path("/home/deano/lander-hilq/kits/joined")
DEFAULT_FOGCAST_SETTINGS_URL = "http://127.0.0.1:8787/api/v1/library/settings"
FOGCAST_TIMEOUT_SECONDS = 3.0
SERVICE = "_fogcast._tcp.local"
BROWSE_SECONDS = 3.0
KIT_SECONDS = 30
TARGET_ID_RE = re.compile(r"[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}")
MAC_RE = re.compile(r"[0-9a-f]{2}(:[0-9a-f]{2}){5}")
RECORD_RE = re.compile(r"current-restore-de25(-[A-Za-z0-9]+)?\.json")
SHA256_RE = re.compile(r"[0-9a-f]{64}")
# The names kssh knows by itself, and the DE10 kits' names.
RESERVED_SHORTS = {"A", "B", "D25", "J8G", "CBL"}
STATE_KEYS = ("image_sha256", "kit_sw", "boot_id", "baseline_state_sha256")

# The native block is the same text as in hil-de25-core.sh's snapshot.py, whose
# SHA-256 the restore check compares with the record. Never put the token in native or records.
PROBE = r"""
part() { printf '\n@@%s\n' "$1"; }
api() { curl -fsS -m 10 -H "Authorization: Bearer $token" "http://127.0.0.1:8182$1"; }
token=$(grep '^token' /media/fat/fogcast/agent.toml | cut -d= -f2 | xargs)
part machine; uname -m
part dev_mode; cat /media/fat/fogcast/dev-mode.json 2>/dev/null
part target_id; cat /media/fat/fogcast/target-id
part kit_sw; basename "$(readlink -f /run/fogcast/software/current)"
part agent_token; printf '%s\n' "$token"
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


def _update_record(board: dict, old: dict | None, state: dict, **fields: object) -> list[str]:
    """Write the kit's record if its state or address changed. Returns the names of what changed."""
    record = {**(old or {}), **state, **fields}
    changed = [key for key in (*STATE_KEYS, "address") if (old or {}).get(key) != record.get(key)]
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


def _valid_agent_token(value: str | None) -> str | None:
    """Return a 64-char lowercase hex agent token, or None."""
    if not isinstance(value, str):
        return None
    cleaned = value.strip()
    return cleaned if SHA256_RE.fullmatch(cleaned) else None


def _public_target(entry: dict) -> dict:
    """Copy a target dict without agent or read-only agent_configured fields."""
    return {k: v for k, v in entry.items() if k not in ("agent", "agent_configured")}


def _fogcast_diag(message: str, token: str | None = None) -> None:
    """Print a non-secret FogCast diagnostic line."""
    if token and token in message:
        message = message.replace(token, "<redacted>")
    print(f"kit_join: {message}", flush=True)


def _plan_fogcast_targets(
    existing: list[dict],
    target_id: str,
    name: str,
    target_address: str,
    token: str | None,
) -> tuple[list[dict] | None, str | None]:
    """Compute the updated FogCast targets list, or None if no PATCH is needed.

    Returns (updated_targets, skip_reason).
    """
    idx_id = next((i for i, e in enumerate(existing) if isinstance(e, dict) and e.get("target_id") == target_id), None)
    idx_name = next((i for i, e in enumerate(existing) if isinstance(e, dict) and e.get("name") == name), None)

    if idx_id is not None:
        entry = existing[idx_id]
        needs_token = entry.get("agent_configured") is False
        matches = (
            entry.get("name") == name
            and entry.get("address") == target_address
            and entry.get("enabled") is True
            and not needs_token
            and (idx_name is None or idx_name == idx_id)
        )
        if matches:
            return None, None
        if needs_token and not token:
            return None, "fogcast target add skipped: missing or invalid agent token"
        updated = {
            **_public_target(entry),
            "name": name,
            "target_id": target_id,
            "address": target_address,
            "enabled": True,
        }
        if needs_token and token:
            updated["agent"] = token
        new_targets = []
        for i, item in enumerate(existing):
            if not isinstance(item, dict):
                continue
            if i == idx_id:
                new_targets.append(updated)
            elif i == idx_name:
                continue  # Drop stale entry with the same name to avoid a duplicate-name rejection.
            else:
                new_targets.append(_public_target(item))
        return new_targets, None

    if not token:
        return None, "fogcast target add skipped: missing or invalid agent token"

    if idx_name is not None:
        entry = existing[idx_name]
        updated = {
            **_public_target(entry),
            "name": name,
            "target_id": target_id,
            "address": target_address,
            "enabled": True,
            "agent": token,
        }
        new_targets = [
            updated if i == idx_name else _public_target(item)
            for i, item in enumerate(existing)
            if isinstance(item, dict)
        ]
        return new_targets, None

    new_targets = [_public_target(item) for item in existing if isinstance(item, dict)]
    new_targets.append({
        "name": name,
        "target_id": target_id,
        "address": target_address,
        "enabled": True,
        "agent": token,
    })
    return new_targets, None


def _fogcast_request(
    url: str,
    open_url,
    timeout: float,
    valid_token: str | None,
    *,
    method: str = "GET",
    payload: bytes | None = None,
) -> bytes | None:
    """Perform a FogCast settings HTTP request, printing a non-secret diagnostic on error."""
    headers = {"Accept": "application/json"}
    if payload is not None:
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=payload, headers=headers, method=method)
    try:
        with open_url(req, timeout=timeout) as resp:
            return resp.read()
    except urllib.error.HTTPError as error:
        _fogcast_diag(f"fogcast target add failed: HTTP {error.code}", valid_token)
    except TimeoutError:
        _fogcast_diag("fogcast target add failed: timeout", valid_token)
    except urllib.error.URLError as error:
        reason = error.reason
        detail = type(reason).__name__ if isinstance(reason, BaseException) else str(reason)
        _fogcast_diag(f"fogcast target add failed: {detail}", valid_token)
    except (OSError, http.client.HTTPException) as error:
        _fogcast_diag(f"fogcast target add failed: {type(error).__name__}", valid_token)
    return None


def ensure_fogcast_target(
    target_id: str,
    name: str,
    address: str,
    token: str | None,
    *,
    settings_url: str | None = None,
    opener=None,
    timeout: float = FOGCAST_TIMEOUT_SECONDS,
) -> bool:
    """Best-effort registration of a joined DE25 kit in the local FogCast host."""
    url = settings_url or os.environ.get("FOGCAST_SETTINGS_URL") or DEFAULT_FOGCAST_SETTINGS_URL
    open_url = opener or urllib.request.urlopen
    valid_token = _valid_agent_token(token)
    target_address = address if "://" in address else f"http://{address}:8182"

    raw = _fogcast_request(url, open_url, timeout, valid_token, method="GET")
    if raw is None:
        return False
    try:
        settings = json.loads(raw.decode("utf-8"))
    except ValueError:
        _fogcast_diag("fogcast target add failed: invalid JSON", valid_token)
        return False

    if not isinstance(settings, dict) or not isinstance(settings.get("targets"), list):
        _fogcast_diag("fogcast target add failed: unexpected settings response", valid_token)
        return False

    new_targets, skip_reason = _plan_fogcast_targets(
        settings["targets"], target_id, name, target_address, valid_token
    )
    if skip_reason:
        _fogcast_diag(skip_reason, valid_token)
        return False
    if new_targets is None:
        return True

    payload = json.dumps({"targets": new_targets}).encode("utf-8")
    return _fogcast_request(
        url, open_url, timeout, valid_token, method="PATCH", payload=payload
    ) is not None


def join(target_id: str, address: str, old: dict | None) -> str:
    """Add or refresh one kit. Returns what changed, or ""."""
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
    token = None
    try:
        for lock in board["locks"]:
            lock.parent.mkdir(parents=True, exist_ok=True)
            fds.append(os.open(lock, os.O_RDWR | os.O_CREAT, 0o664))
            fcntl.flock(fds[-1], fcntl.LOCK_EX | fcntl.LOCK_NB)
        # A job may have come and gone since the kit was read.
        parts = probe(address)
        if read_state(parts, target_id) != seen:
            raise Unusable("it changed while it was read")
        token = _valid_agent_token(parts.get("agent_token"))
        now = datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds")
        status = board["status"]
        heading = pool._last_heading(status) if status.is_file() else ""
        free = not heading or pool._heading_free(board, heading)
        if re.search(r"\bKIT \S+ (HELD|HOLD)\b", heading):
            raise Unusable("its status file holds it")
        if not free and _differs(old or {}, state, seen["native"]):
            raise Unusable("its last job left it in another state than the record")
        address_file = Path(os.environ.get("DE25_JOINED_DIR") or DEFAULT_ADDRESS_DIR) / short
        if not address_file.is_file() or address_file.read_text().strip() != address:
            _write(address_file, address + "\n")
        changed = _update_record(
            board, old, state, schema=1, kit_id=board["kit_id"], serial=serial, target_id=target_id,
            address=address, mac=mac, capabilities=["ssh"],
            joined={"mac": mac, "since": old["joined"].get("since") if old else now})
        if heading and free:
            outcome = "refreshed " + ", ".join(changed) if changed else ""
        else:
            # The pool uses the kit as soon as this says FREE, so it comes last.
            line = f"\n## {board['free_marker']} — {board['kit_id']}; {'back in its recorded state' if heading else 'joined'} {now}.\n"
            if status.is_file():
                pool._append_status(status, line)
            else:
                _write(status, f"# DE25 kit {short} at {address}, joined by kit_join.py\n{line}")
            outcome = "is free again" if heading else "joined the pool"
    except BlockingIOError as error:
        raise Unusable("a job has it") from error
    finally:
        for fd in reversed(fds):
            os.close(fd)

    ensure_fogcast_target(target_id, board["kit_id"], address, token)
    return outcome


def run(found: dict[str, str]) -> int:
    """One pass over the announced kits. Trouble with one kit does not stop the others."""
    records = _records()
    failed = 0
    for target_id, address in sorted(found.items()):
        old = records.get(target_id)
        if (old is not None and not isinstance(old.get("joined"), dict)) or not ipaddress.ip_address(address).is_private:
            continue
        try:
            result = join(target_id, address, old)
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
