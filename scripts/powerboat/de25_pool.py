#!/usr/bin/env python3
"""Capability-aware physical-board selection and FIFO lease queue for DE25 kits.

DE25 kits are equivalent (Deano, 2026-12-10, fes#133): boards are discovered
dynamically from ``DE25_KIT_STATUS_DIR`` (default ``/home/deano/kit-status``)
using ``de25-<SERIAL>-STATUS.md`` files for lab kits and
``joined-de25-<SERIAL>-STATUS.md`` files for kits that joined by themselves.
The live pool is the lab kits J8G and CBL plus any joined kits; more can
join or leave. The first free capable board is used. HDMI capture is only
on J8G (``TRWU8J8G``). DE25 kits share a single physical HDMI switch.
Capture defaults to J8G. Jobs that ask for physical HDMI capture
(``--needs-video yes`` or ``hdmi``) go to the capture kit and wait for it.
``--kit`` on a non-capture kit with HDMI is refused while capture is
elsewhere. Jobs that omit ``--needs-video`` default to network frame
capture, which works on any DE25 kit running the FES runtime. Jobs that
declare ``needs_video`` = no prefer a free kit without capture, leaving
the capture kit free for HDMI. Record a moved switch with
``DE25_HDMI_SWITCH=<SHORT|SERIAL>``, or a one-word file ``DE25_HDMI_SWITCH``
next to this module. A video job is never put on a kit without capture.

Physical capture capability is tracked per kit via ``board["capture_capable"]``:
new discovered kits default to capture-capable, while ``DEFAULT_NO_CAPTURE_SERIALS``
marks ``TRWU8CBL`` (CBL) capture-incapable (USB fault since 2026-12-15).
``hdmi_switch()`` only ever returns a capture-capable kit and falls back to
J8G (or the first capture-capable kit) if ``DE25_HDMI_SWITCH`` names an
incapable kit. Runtime overrides (comma/space-separated short names, serials,
or ``kit_id``s), in order of precedence:

1. ``DE25_CAPTURE_KITS`` (when non-empty): explicit allowlist of the only
   capture-capable kits (overrides ``DE25_NO_CAPTURE_KITS`` and the default).
2. ``DE25_NO_CAPTURE_KITS`` (when set in the environment, including ``""`` to
   clear the default): overrides ``DEFAULT_NO_CAPTURE_SERIALS``.
3. ``DEFAULT_NO_CAPTURE_SERIALS`` (``TRWU8CBL`` only).

Callers passing ``--wait`` join a file-backed FIFO ticket queue under
``DE25_QUEUE_DIR`` (default ``/home/deano/fes-hil/locks/de25-queue``). Each waiter
holds an exclusive ``flock`` on its own ticket file, so crashed or ``SIGKILL``ed
waiters are pruned automatically with zero daemon processes.

A FREE kit is also asked for its developer mode before it is claimed: a kit
whose person holds it, or who left developer mode, takes no new job. The kit's
screen shows ``--owner`` while the job runs.

``kit_join.py`` adds kits in developer mode by itself. A joined kit has no
HDMI capture and no runner that knows it by name, so it takes only jobs that
pass ``--joined-kits`` or name it with ``--kit``. It has a local USB-serial
console only when its restore record names a verified ``uart_dev`` that
exists on this host; ``kit_join.py`` binds that console automatically. Its
ledger is ``joined-de25-<SERIAL>-STATUS.md``, which older copies of this file
do not see: they would give it to any job.

Every job's conditions (kit CPU, network and open streams) are recorded by
``hil_conditions.py`` next to this module, in ``DE25_CONDITIONS_DIR`` (default
``/home/deano/fes-hil/conditions``) and as ``conditions.json`` in the job's run
directory. A recorder that fails never fails the job.

``--quiet`` is for performance tests: ``hil_quiet.py`` makes the kit pause live
monitor streams and background work until the job ends, however it ends.
"""

from __future__ import annotations

import argparse
from collections.abc import Mapping
from contextlib import contextmanager
import datetime
import fcntl
import itertools
import json
import os
from pathlib import Path
import re
import secrets
import select
import shlex
import shutil
import signal
import stat
import subprocess
import sys
import tempfile
import threading
import time
from typing import Iterable


DEFAULT_KIT_STATUS_DIR = Path("/home/deano/kit-status")
DEFAULT_LOCKS_DIR = Path("/home/deano/fes-hil/locks")
DEFAULT_BASELINES_DIR = Path("/home/deano/fes-hil/baselines")
DEFAULT_KSSH = Path("/home/deano/lander-hilq/kits/kssh")
# Both paths belong to sources/FogCast/internal/kitdev.
DEV_MODE_FILE = "/media/fat/fogcast/dev-mode.json"
DEV_USER_FILE = "/run/fogcast/dev-user"
# The kit's software writes the second one while its Menu is on the display (platform/internal/kitsoftware).
KIT_SOFTWARE_DIR = "/run/fogcast/software"
MENU_READY_FILE = KIT_SOFTWARE_DIR + "/launcher-ready.json"
MENU_DOWN = "its Menu is not up"
KIT_ANSWER_SECONDS = 5
DEFAULT_KEEP_OUT_SECONDS = 60.0
DEFAULT_CONDITIONS_DIR = Path("/home/deano/fes-hil/conditions")
CONDITIONS_KEPT_PER_KIT = 60
CONDITIONS_STOP_SECONDS = 15
QUIET_START_SECONDS = 20
QUIET_STOP_SECONDS = 15
DEFAULT_SWITCH_SERIAL = "TRWU8J8G"
DEFAULT_SERIALS = ("TRWU8J8G", "TRWU8CBL")
DEFAULT_NO_CAPTURE_SERIALS = frozenset({"TRWU8CBL"})  # CBL HDMI capture unusable: USB fault since 2026-12-15
DEFAULT_SERIAL_BY_ID_DIR = Path("/dev/serial/by-id")
SHORT_OVERRIDES: dict[str, str] = {}
_RECOVERY_GUIDANCE = ("Wait for automated recovery (usually about 15 minutes). "
                      "Request a manual power cycle only if no reboot path remains.")
_STATUS_FILE_RE = re.compile(r"^(joined-)?de25-([A-Za-z0-9]+)-STATUS\.md$")


def _parse_kit_tokens(raw: str) -> set[str]:
    return {tok.upper() for tok in re.split(r"[\s,]+", raw.strip()) if tok}


def _capture_capable_for(serial: str, short: str, kit_id: str,
                         board_flag: object = None) -> bool:
    """Resolve whether a DE25 board can physically capture HDMI."""
    tokens = {serial.upper(), short.upper(), kit_id.upper()}
    cap_env = os.environ.get("DE25_CAPTURE_KITS")
    if cap_env is not None and cap_env.strip():
        return bool(tokens & _parse_kit_tokens(cap_env))
    no_cap_env = os.environ.get("DE25_NO_CAPTURE_KITS")
    if no_cap_env is not None:
        return not bool(tokens & _parse_kit_tokens(no_cap_env))
    if board_flag is not None:
        return bool(board_flag)
    return serial.upper() not in {s.upper() for s in DEFAULT_NO_CAPTURE_SERIALS}


def serial_by_id_dir(override: str | os.PathLike | None = None) -> Path:
    """Directory holding ``usb-TERASIC_DE25-Nano_<SERIAL>-if02-port0`` links."""
    if override is not None:
        return Path(override)
    raw = os.environ.get("DE25_SERIAL_BY_ID_DIR")
    return Path(raw) if raw else DEFAULT_SERIAL_BY_ID_DIR


def serial_device_path(serial: str, by_id_dir: str | os.PathLike | None = None) -> Path:
    """Expected local USB-serial device path for a DE25 board."""
    return serial_by_id_dir(by_id_dir) / f"usb-TERASIC_DE25-Nano_{serial}-if02-port0"


_SERIAL_BY_ID_RE = re.compile(r"^usb-TERASIC_DE25-Nano_([A-Za-z0-9]+)-if02-port0$")


def discover_local_usb_serials(by_id_dir: str | os.PathLike | None = None) -> dict[str, Path]:
    """Return ``{usb_serial: path}`` for local DE25-Nano ``if02-port0`` devices."""
    directory = serial_by_id_dir(by_id_dir)
    found: dict[str, Path] = {}
    try:
        entries = sorted(directory.iterdir(), key=lambda p: p.name) if directory.is_dir() else []
    except OSError:
        return {}
    for entry in entries:
        match = _SERIAL_BY_ID_RE.match(entry.name)
        if match:
            found[match.group(1)] = entry
    return found


def _baseline_serial_binding(path: str) -> tuple[str, str]:
    """Return (usb_serial, uart_dev) recorded in a kit baseline JSON, or ('', '')."""
    try:
        data = json.loads(Path(path).read_text(encoding="utf-8"))
    except (OSError, ValueError, TypeError):
        return "", ""
    if not isinstance(data, dict):
        return "", ""
    raw_usb = str(data.get("usb_serial") or "").strip()
    raw_dev = str(data.get("uart_dev") or "").strip()
    if raw_dev:
        if not raw_usb:
            match = _SERIAL_BY_ID_RE.match(Path(raw_dev).name)
            if match:
                raw_usb = match.group(1)
        return raw_usb, raw_dev
    if raw_usb and re.fullmatch(r"[A-Za-z0-9]{4,32}", raw_usb):
        return raw_usb, str(serial_device_path(raw_usb))
    return "", ""


def has_serial_console(name: str, boards: Mapping[str, dict] | None = None) -> bool:
    """Return True if board ``name`` has a local USB-serial console on this host."""
    active = boards if boards is not None else _boards()
    board = active.get(name, {})
    joined_uart_dev = str(board.get("uart_dev") or "").strip()
    if board.get("joined") and not joined_uart_dev:
        return False
    short = _short_for(name, active)
    kit_id = str(board.get("kit_id") or f"de25-{short.lower()}")
    tokens = {name.upper(), short.upper(), kit_id.upper()}
    allow_env = os.environ.get("DE25_SERIAL_KITS")
    if allow_env is not None and allow_env.strip():
        return bool(tokens & _parse_kit_tokens(allow_env))
    deny_env = os.environ.get("DE25_NO_SERIAL_KITS")
    if deny_env is not None and (tokens & _parse_kit_tokens(deny_env)):
        return False
    if board.get("serial_capable") is not None:
        return bool(board["serial_capable"])
    if "serial" in (board.get("capabilities") or ()):
        return True
    try:
        if joined_uart_dev:
            return Path(joined_uart_dev).exists()
        return serial_device_path(name).exists()
    except OSError:
        return False


def kit_status_dir(override: str | os.PathLike | None = None) -> Path:
    """Directory storing lab ``de25-<SERIAL>-STATUS.md`` and joined ``joined-de25-<SERIAL>-STATUS.md`` ledgers."""
    if override is not None:
        return Path(override)
    raw = os.environ.get("DE25_KIT_STATUS_DIR")
    return Path(raw) if raw else DEFAULT_KIT_STATUS_DIR


def locks_dir(override: str | os.PathLike | None = None) -> Path:
    """Directory storing per-kit ``de25-<short>.lock`` files."""
    if override is not None:
        return Path(override)
    raw = os.environ.get("DE25_LOCKS_DIR")
    return Path(raw) if raw else DEFAULT_LOCKS_DIR


def baselines_dir(override: str | os.PathLike | None = None) -> Path:
    """Directory storing ``current-restore-de25-<SERIAL>.json`` files."""
    if override is not None:
        return Path(override)
    raw = os.environ.get("DE25_BASELINES_DIR")
    return Path(raw) if raw else DEFAULT_BASELINES_DIR


def short_name(serial: str) -> str:
    """Short display name for a DE25 board serial (override or last 3 chars)."""
    if serial in SHORT_OVERRIDES:
        return SHORT_OVERRIDES[serial]
    token = serial.strip()
    return (token[-3:] if len(token) >= 3 else token).upper()


def _restore_baseline_path(serial: str, bdir: Path) -> str:
    candidate = bdir / f"current-restore-de25-{serial}.json"
    try:
        if not candidate.exists() and serial == "TRWU8J8G":
            legacy = bdir / "current-restore-de25.json"
            if legacy.exists():
                return str(legacy)
    except OSError:
        pass
    return str(candidate)


def _joined_mac(path: str) -> str:
    """The MAC address that kit_join.py recorded, or "" which no kit has."""
    try:
        return str(json.loads(Path(path).read_text())["joined"]["mac"])
    except (OSError, ValueError, KeyError, TypeError):
        return ""


def _build_board(serial: str, status_dir: Path,
                 ldir: Path | None = None,
                 bdir: Path | None = None, *, joined: bool = False) -> dict:
    short = short_name(serial)
    kit_id = f"de25-{short.lower()}"
    resolved_ldir = ldir if ldir is not None else locks_dir()
    restore_baseline = _restore_baseline_path(serial, bdir if bdir is not None else baselines_dir())
    usb_serial, uart_dev = _baseline_serial_binding(restore_baseline) if joined else ("", "")
    locks = (
        status_dir / f"de25-{serial}-STATUS.lock",
        status_dir / f"de25-{serial}-STATUS.md.lock",
        status_dir / f"de25-{serial}-UART.lock",
        resolved_ldir / f"de25-{short.lower()}.lock",
    )
    if joined and usb_serial:
        usb_lock = status_dir / f"de25-{usb_serial}-UART.lock"
        if usb_lock not in locks:
            locks = locks + (usb_lock,)
    return {
        "kit_id": kit_id,
        "short": short,
        "serial": serial,
        "usb_serial": usb_serial,
        "uart_dev": uart_dev,
        "joined": {"mac": _joined_mac(restore_baseline)} if joined else None,
        "capture_capable": not joined and _capture_capable_for(serial, short, kit_id),
        "capabilities": frozenset({"ssh", "network_video"}),  # hdmi_capture and serial are dynamic: see board_capabilities()
        "status": status_dir / f"{'joined-' if joined else ''}de25-{serial}-STATUS.md",
        "locks": locks,
        "free_marker": "KIT D25 FREE (baseline verified)",
        "free_markers": ("KIT D25 FREE (baseline verified)", "KIT D25 FREE (Linux image verified)"),
        "restore_baseline": restore_baseline,
    }


def discover_boards(status_dir: str | os.PathLike | None = None) -> dict[str, dict]:
    """Discover DE25 boards from lab ``de25-<SERIAL>-STATUS.md`` and joined
    ``joined-de25-<SERIAL>-STATUS.md`` files in ``status_dir``.

    When neither ``status_dir`` nor ``DE25_KIT_STATUS_DIR`` is set and
    ``DEFAULT_KIT_STATUS_DIR`` does not exist (for example in host unit tests),
    fall back to ``DEFAULT_SERIALS`` so capability-routing checks still work.
    """
    explicit = status_dir is not None or bool(os.environ.get("DE25_KIT_STATUS_DIR"))
    sdir = kit_status_dir(status_dir)
    ldir = locks_dir()
    bdir = baselines_dir()
    try:
        entries = sorted(sdir.iterdir(), key=lambda p: p.name) if sdir.is_dir() else None
    except OSError:
        entries = None
    if entries is not None:
        joined_by_serial: dict[str, bool] = {}
        for entry in entries:
            match = _STATUS_FILE_RE.fullmatch(entry.name)
            try:
                is_file = entry.is_file()
            except OSError:
                is_file = False
            if match and is_file:
                # A kit registered by hand wins over a file for the same serial.
                joined_by_serial[match.group(2)] = bool(match.group(1)) and joined_by_serial.get(match.group(2), True)
        return {serial: _build_board(serial, sdir, ldir, bdir, joined=joined)
                for serial, joined in sorted(joined_by_serial.items())}
    if explicit:
        return {}
    return {serial: _build_board(serial, sdir, ldir, bdir) for serial in DEFAULT_SERIALS}


class _BoardsView(Mapping):
    """Dynamic read-only mapping of discovered DE25 boards keyed by serial."""

    def __getitem__(self, key: str) -> dict:
        return discover_boards()[key]

    def __iter__(self):
        return iter(discover_boards())

    def __len__(self) -> int:
        return len(discover_boards())

    def __contains__(self, key: object) -> bool:
        return key in discover_boards()

    def copy(self) -> dict[str, dict]:
        return discover_boards()

    def __repr__(self) -> str:
        return repr(discover_boards())


class _ShortView(Mapping):
    """Dynamic read-only mapping from DE25 board serial to short display name."""

    def _data(self) -> dict[str, str]:
        return {
            serial: board.get("short") or short_name(serial)
            for serial, board in _boards().items()
        }

    def __getitem__(self, key: str) -> str:
        data = self._data()
        if key in data:
            return data[key]
        if key in SHORT_OVERRIDES:
            return SHORT_OVERRIDES[key]
        raise KeyError(key)

    def __iter__(self):
        return iter(self._data())

    def __len__(self) -> int:
        return len(self._data())

    def __contains__(self, key: object) -> bool:
        return key in self._data() or key in SHORT_OVERRIDES

    def __repr__(self) -> str:
        return repr(self._data())


_BOARDS_VIEW = _BoardsView()
BOARDS: Mapping[str, dict] = _BOARDS_VIEW
_SHORT_VIEW = _ShortView()
SHORT: Mapping[str, str] = _SHORT_VIEW
SWITCH_FILE = Path(__file__).resolve().parent / "DE25_HDMI_SWITCH"
DEFAULT_QUEUE_DIR = Path("/home/deano/fes-hil/locks/de25-queue")
DEFAULT_POLL_SECONDS = 2.0
_TICKET_SEQ = itertools.count()

# Deano: J8G is out of dispatch until he says otherwise (Dec 7 2026). Set DE25_ALLOW_J8G=1 only with his OK.
OUT_OF_DISPATCH = set()  # J8G back in dispatch: Deano via Bob 2026-12-08 20:29 Sofia


def _boards() -> Mapping[str, dict]:
    """Return active boards mapping: explicit override if patched, else live discovery."""
    if BOARDS is not _BOARDS_VIEW:
        return BOARDS
    return discover_boards()


def _short_for(serial: str, boards: Mapping[str, dict] | None = None) -> str:
    if SHORT is not _SHORT_VIEW and serial in SHORT:
        return SHORT[serial]
    active = boards if boards is not None else _boards()
    board = active.get(serial)
    if board and board.get("short"):
        return str(board["short"])
    return short_name(serial)


def queue_dir(override: str | os.PathLike | None = None) -> Path:
    """Directory storing FIFO ticket files and queue.lock."""
    if override is not None:
        return Path(override)
    raw = os.environ.get("DE25_QUEUE_DIR")
    return Path(raw) if raw else DEFAULT_QUEUE_DIR


def _poll_seconds(override: float | None = None) -> float:
    if override is not None:
        return max(0.01, float(override))
    return _seconds("DE25_QUEUE_POLL_SECONDS", DEFAULT_POLL_SECONDS)


def _seconds(variable: str, default: float) -> float:
    try:
        return max(0.01, float(os.environ.get(variable) or default))
    except ValueError:
        return default


def is_capture_capable(name: str, boards: Mapping[str, dict] | None = None) -> bool:
    """Return True if board ``name`` is physically capable of HDMI capture."""
    active = boards if boards is not None else _boards()
    board = active.get(name, {})
    if board.get("joined"):
        return False
    short = _short_for(name, active)
    kit_id = str(board.get("kit_id") or f"de25-{short.lower()}")
    return _capture_capable_for(name, short, kit_id, board.get("capture_capable"))


def _default_capture_switch(boards: Mapping[str, dict]) -> str:
    """Return J8G when capture-capable, else the first capture-capable board."""
    if DEFAULT_SWITCH_SERIAL in boards and is_capture_capable(DEFAULT_SWITCH_SERIAL, boards):
        return DEFAULT_SWITCH_SERIAL
    for serial in boards:
        if is_capture_capable(serial, boards):
            return serial
    return DEFAULT_SWITCH_SERIAL


def hdmi_switch(boards: Mapping[str, dict] | None = None) -> str:
    """Serial of the board the shared HDMI capture switch is routed to (default J8G).

    Only capture-capable kits can be selected. Unset, empty, J8G and TRWU8J8G
    select J8G (when capture-capable). Any discovered capture-capable board's
    short name, serial or kit_id selects that board. The environment wins over
    the switch file. Any unknown or capture-incapable value falls back to J8G
    (or the first capture-capable board).
    """
    raw = os.environ.get("DE25_HDMI_SWITCH")
    if not raw:
        try:
            raw = SWITCH_FILE.read_text()
        except OSError:
            raw = ""
    token = raw.strip().upper()
    active = boards if boards is not None else _boards()
    if token:
        for serial, board in active.items():
            if token in (
                serial.upper(),
                _short_for(serial, active).upper(),
                str(board.get("kit_id", "")).upper(),
            ):
                if is_capture_capable(serial, active):
                    return serial
                return _default_capture_switch(active)
        if token in ("CBL", "TRWU8CBL") and is_capture_capable("TRWU8CBL", active):
            return "TRWU8CBL"
    return _default_capture_switch(active)


def board_capabilities(name: str, switch: str | None = None,
                       boards: Mapping[str, dict] | None = None) -> frozenset:
    active = boards if boards is not None else _boards()
    caps = set(active[name]["capabilities"])
    if has_serial_console(name, active):
        caps.add("serial")
    else:
        caps.discard("serial")
    sw = switch or hdmi_switch(active)
    if name == sw and is_capture_capable(name, active):
        caps.add("hdmi_capture")
    return frozenset(caps)


def _normalize_video_need(needs_video: bool | str | None) -> str:
    """Normalize a job's video requirement into 'hdmi', 'network', or 'none'.

    Unset/None defaults to network frame capture so any DE25 kit can take
    the job. Explicit True / yes / hdmi still require physical HDMI capture.
    """
    if needs_video is None:
        return "network"
    if needs_video is True:
        return "hdmi"
    if needs_video is False:
        return "none"
    if isinstance(needs_video, str):
        val = needs_video.strip().lower()
        if val in ("yes", "hdmi"):
            return "hdmi"
        if val == "network":
            return "network"
        if val in ("no", "none"):
            return "none"
    raise ValueError(f"invalid needs_video value: {needs_video!r}")


def eligible_boards(needs_video: bool | str | None = None, switch: str | None = None,
                    boards: Mapping[str, dict] | None = None, *, joined_kits: bool = False,
                    needs_serial: bool = False) -> tuple[str, ...]:
    """Return board order for a job; unspecified needs default to network capture.

    ``joined_kits`` adds the kits that joined by themselves when HDMI capture
    is not required, before the capture kit. A ``needs_serial`` job still
    requires a local USB-serial console, including a verified binding on a
    joined kit.
    """
    mode = _normalize_video_need(needs_video)
    active = boards if boards is not None else _boards()
    sw = switch or hdmi_switch(active)
    needed = {"ssh"}
    if mode == "hdmi":
        needed.add("hdmi_capture")
    elif mode == "network":
        needed.add("network_video")
    if needs_serial:
        needed.add("serial")
    allow_joined = joined_kits and mode != "hdmi"
    names = [
        n for n in active
        if (not active[n].get("joined") or allow_joined)
        and needed <= board_capabilities(n, sw, boards=active)
    ]
    if mode != "hdmi":
        # Keep known non-capture kits first, joined kits next, and the HDMI capture kit last.
        names.sort(key=lambda n: ("hdmi_capture" in board_capabilities(n, sw, boards=active), bool(active[n].get("joined"))))
    return tuple(names)


def choose_board(needs_video: bool | str | None = None,
                 available: Iterable[str] | None = None,
                 switch: str | None = None,
                 boards: Mapping[str, dict] | None = None,
                 *,
                 joined_kits: bool = False,
                 needs_serial: bool = False) -> str | None:
    """Choose the first free capable board; DE25 kits are otherwise equivalent."""
    active = boards if boards is not None else _boards()
    free = set(available) if available is not None else set(active)
    return next(
        (name for name in eligible_boards(needs_video, switch, boards=active,
                                          joined_kits=joined_kits, needs_serial=needs_serial)
         if name in free),
        None,
    )


def refusal(needs_video: bool | str | None, available: Iterable[str],
            switch: str | None = None,
            boards: Mapping[str, dict] | None = None,
            *,
            joined_kits: bool = False,
            needs_serial: bool = False) -> str:
    """Why a video or serial job gets no board although another DE25 kit is free ('' if none)."""
    mode = _normalize_video_need(needs_video)
    active = boards if boards is not None else _boards()
    sw = switch or hdmi_switch(active)
    free = set(available)
    if choose_board(needs_video, free, sw, boards=active,
                    joined_kits=joined_kits, needs_serial=needs_serial) is not None:
        return ""
    if needs_serial and free:
        eligible_pool = [n for n in active if not active[n].get("joined") or joined_kits]
        serial_free = [n for n in eligible_pool if n in free and has_serial_console(n, active)]
        if not serial_free:
            serial_busy = [n for n in eligible_pool if n not in free and has_serial_console(n, active)]
            nonserial_free = [n for n in eligible_pool if n in free and not has_serial_console(n, active)]
            if not serial_busy:
                return "serial job waits: no DE25 kit on this host has a local USB-serial console."
            busy_shorts = ", ".join(_short_for(n, active) for n in serial_busy)
            if nonserial_free:
                free_shorts = ", ".join(_short_for(n, active) for n in nonserial_free)
                verb = "is" if len(nonserial_free) == 1 else "are"
                return (f"serial job waits: no free DE25 kit has a local USB-serial console on this host "
                        f"({free_shorts} {verb} free without USB-serial); waiting for {busy_shorts}.")
            return f"serial job waits: local USB-serial kit(s) busy; waiting for {busy_shorts}."
    if mode != "hdmi":
        return ""
    others = [n for n in active if n in free and n != sw]
    for n in sorted(free):
        if n != sw and n not in others:
            others.append(n)
    if not others:
        return ""
    sw_short = _short_for(sw, active)
    capable_others = [n for n in others if is_capture_capable(n, active)]
    incapable_others = [n for n in others if not is_capture_capable(n, active)]
    if not capable_others:
        if len(incapable_others) == 1:
            incap_serial = incapable_others[0]
            incap_short = _short_for(incap_serial, active)
            reason = (
                f" ({incap_short} HDMI capture unusable: USB fault)"
                if incap_serial.upper() in {s.upper() for s in DEFAULT_NO_CAPTURE_SERIALS}
                else ""
            )
            return (f"video job waits: HDMI capture is on {sw_short}, which is busy; "
                    f"{incap_short} is free but cannot capture{reason}. Waiting for {sw_short} to be free.")
        incap_shorts = ", ".join(_short_for(n, active) for n in incapable_others)
        return (f"video job waits: HDMI capture is on {sw_short}, which is busy; "
                f"{incap_shorts} are free but cannot capture. Waiting for {sw_short} to be free.")
    target_short = _short_for(capable_others[0], active)
    if len(capable_others) == 1 and not incapable_others:
        return (f"video job waits: HDMI capture is on {sw_short} (busy); {target_short} is free but has no capture. "
                f"Deano must flip the shared HDMI switch to {target_short}, then set DE25_HDMI_SWITCH={target_short} "
                f"(or write it to {SWITCH_FILE}); nothing flips it automatically")
    if len(capable_others) == 1:
        incap_shorts = ", ".join(_short_for(n, active) for n in incapable_others)
        return (f"video job waits: HDMI capture is on {sw_short} (busy); {target_short} is free without capture "
                f"({incap_shorts} also free but cannot capture). "
                f"Deano must flip the shared HDMI switch to {target_short}, then set DE25_HDMI_SWITCH={target_short} "
                f"(or write it to {SWITCH_FILE}); nothing flips it automatically")
    capable_shorts = ", ".join(_short_for(n, active) for n in capable_others)
    extra = (
        f" ({', '.join(_short_for(n, active) for n in incapable_others)} also free but cannot capture)"
        if incapable_others
        else ""
    )
    return (f"video job waits: HDMI capture is on {sw_short} (busy); {capable_shorts} are free but have no capture{extra}. "
            f"Deano must flip the shared HDMI switch to {target_short} (or another free capture-capable kit), "
            f"then set DE25_HDMI_SWITCH={target_short} (or write it to {SWITCH_FILE}); nothing flips it automatically")


def _lock_held(path: Path) -> bool:
    """Read /proc/locks without acquiring a kit lock or disturbing its holder."""
    if not path.exists():
        return False
    st = path.stat()
    wanted = (os.major(st.st_dev), os.minor(st.st_dev), st.st_ino)
    try:
        rows = Path("/proc/locks").read_text().splitlines()
    except FileNotFoundError:
        fd = os.open(path, os.O_RDONLY)
        try:
            fcntl.flock(fd, fcntl.LOCK_SH | fcntl.LOCK_NB)
            fcntl.flock(fd, fcntl.LOCK_UN)
            return False
        except BlockingIOError:
            return True
        finally:
            os.close(fd)
    except OSError:
        return False
    for row in rows:
        if "->" in row.split():
            continue
        for token in row.split():
            parts = token.split(":")
            if len(parts) != 3:
                continue
            try:
                key = (int(parts[0], 16), int(parts[1], 16), int(parts[2]))
            except ValueError:
                continue
            if key == wanted:
                return True
    return False


def _heading_free(board: dict, heading: str) -> bool:
    """True if the last ledger heading is any accepted FREE marker for the board."""
    if not heading:
        return False
    # Bob 2026-12-10: a deliberate HELD keep-out (kit_hold.py) is never free, like a claim.
    state = re.search(r"\bKIT \S+ (FREE|IN USE|HELD|HOLD|RESTORE_INCOMPLETE|CLAIMED)\b", heading)
    if state and state.group(1) in ("HELD", "HOLD"):
        return False
    return any(m in heading for m in board.get("free_markers", (board["free_marker"],)))


_KEEP_OUT_SEEN: dict[str, str] = {}


def _on_kit(board: dict, command: str) -> str | None:
    """Run one short command on the kit; None when that did not succeed."""
    kssh = Path(os.environ.get("DE25_KSSH") or DEFAULT_KSSH)
    if not kssh.is_file():
        return None
    try:
        result = subprocess.run([str(kssh), short_name(board["serial"]), command], stdin=subprocess.DEVNULL,
                                stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=KIT_ANSWER_SECONDS)
    except (OSError, subprocess.TimeoutExpired):
        return None
    return result.stdout.decode(errors="replace") if result.returncode == 0 else None


def _keep_out(board: dict, fresh: bool = False) -> str:
    """The kit's own no to new jobs (_ask_keep_out), asked at most once a minute by all waiting jobs together.

    A no is kept next to the kit's ledger for every process to read. A yes and a
    Menu that is down are never kept, so a claim always follows a fresh yes.
    """
    note = board["status"].with_name(f"de25-{board['serial']}-KEEP-OUT.txt")
    if not fresh:
        try:
            age, reason = time.time() - note.stat().st_mtime, note.read_text().strip()
            if reason and 0 <= age < _seconds("DE25_KEEP_OUT_SECONDS", DEFAULT_KEEP_OUT_SECONDS):
                return reason
        except OSError:
            pass
    reason = _ask_keep_out(board)
    try:
        if reason and reason != MENU_DOWN:
            draft = note.with_name(f".{note.name}.{os.getpid()}")
            draft.write_text(reason + "\n")
            draft.replace(note)
        else:
            note.unlink(missing_ok=True)
    except OSError:
        pass  # Not kept: the next job asks the kit again.
    return reason


def _ask_keep_out(board: dict) -> str:
    """Why the kit itself keeps new jobs off, or "" to go on: its developer mode, or a Menu that is down.

    The person at the kit sets this on its screen (docs/kit-sharing.md). A kit
    without the file predates developer mode and stays in the pool. A kit that
    does not answer is left to the job's own identity check. The Menu can stop
    while the ledger still says FREE; it is also down for some seconds while the
    kit's software starts. An image without that software has no Menu to check.

    A joined kit is in the pool only because of its developer mode, so it must
    answer, from the recorded board: another one may have its address now.
    """
    read = (f"[ ! -d {KIT_SOFTWARE_DIR} ] || [ -e {MENU_READY_FILE} ] || echo menu-down; "
            f"if [ -e {DEV_MODE_FILE} ]; then cat {DEV_MODE_FILE}; fi")
    joined = board.get("joined")
    if joined:
        read = f'[ "$(cat /sys/class/net/eth0/address)" = {shlex.quote(joined["mac"])} ] && {{ {read}; }}'
    answer = _on_kit(board, read)
    if answer is None:
        return "it does not answer" if joined else ""
    menu = MENU_DOWN if answer.startswith("menu-down\n") else ""
    answer = answer.removeprefix("menu-down\n")
    if not answer.strip():
        return "developer mode is off" if joined else menu
    try:
        mode = json.loads(answer)
    except ValueError:
        mode = None
    if not isinstance(mode, dict):
        return "its developer mode file is unreadable"
    if mode.get("enabled") is not True:
        return "developer mode is off"
    return "held by the person at the kit" if mode.get("hold") is True else menu


def _note_keep_out(board: dict, reason: str) -> None:
    """Say once per change why a free kit is passed over."""
    if _KEEP_OUT_SEEN.get(board["serial"], "") != reason:
        _KEEP_OUT_SEEN[board["serial"]] = reason
        if reason:
            print(f"de25_pool: {short_name(board['serial'])} is not taking jobs: {reason}", file=sys.stderr, flush=True)


def _renew_record(board: dict) -> None:
    """Let the job that just got a joined kit find it as its person left it.

    ``kit_join.py`` updates the record every few minutes. A kit released sooner after a
    change would fail the job's own check, and then stay out of the pool. If the kit
    cannot be read now, the old record stays and that check decides.
    """
    if not board.get("joined"):
        return
    try:
        import kit_join  # It imports this module.
        changed = kit_join.renew(board)
    except Exception as error:  # noqa: BLE001 - the job must still run and release the kit
        print(f"de25_pool: {board['kit_id']}: its record stays as it was: {error}", file=sys.stderr, flush=True)
        return
    if changed:
        print(f"de25_pool: {board['kit_id']}: renewed its record: {changed}", file=sys.stderr, flush=True)


def _show_user(board: dict, owner: str | None) -> None:
    """Name the job on the kit's Home screen, or clear the name."""
    if owner is None:
        _on_kit(board, f"rm -f {DEV_USER_FILE}")
    else:
        _on_kit(board, f"mkdir -p {DEV_USER_FILE.rpartition('/')[0]} && "
                       f"printf '%s\\n' {shlex.quote(owner)} > {DEV_USER_FILE}")


def _start_conditions(board: dict) -> tuple[subprocess.Popen, Path] | None:
    """Record what else uses the kit while the job runs; None when that is not possible."""
    recorder = Path(__file__).resolve().parent / "hil_conditions.py"
    if not recorder.is_file() or not Path(os.environ.get("DE25_KSSH") or DEFAULT_KSSH).is_file():
        return None
    name = short_name(board["serial"])
    kit_dir = Path(os.environ.get("DE25_CONDITIONS_DIR") or DEFAULT_CONDITIONS_DIR) / name
    try:
        kit_dir.mkdir(parents=True, exist_ok=True)
        for old in sorted(path for path in kit_dir.iterdir() if path.is_dir())[:-(CONDITIONS_KEPT_PER_KIT - 1)]:
            shutil.rmtree(old, ignore_errors=True)
        out = kit_dir / f"{datetime.datetime.now(datetime.timezone.utc):%Y%m%dT%H%M%S.%fZ}"
        # It ends with this process even if this process is killed. Popen gives
        # it none of the claim's lock descriptors, so it can never hold the kit.
        process = subprocess.Popen(
            [sys.executable, str(recorder), "--kit", name, "--out", str(out), "--while-pid", str(os.getpid())],
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            close_fds=True, start_new_session=True)
    except OSError as exc:
        print(f"de25_pool: conditions are not recorded: {exc}", file=sys.stderr, flush=True)
        return None
    return process, out


def _start_quiet(board: dict, owner: str | None) -> subprocess.Popen | None:
    """Put the kit in quiet mode, and wait a moment for it to say so."""
    # Like the recorder, it ends with this process and holds no claim lock.
    try:
        process = subprocess.Popen(
            [sys.executable, str(Path(__file__).resolve().parent / "hil_quiet.py"),
             "--kit", short_name(board["serial"]), "--name", owner or "a test job", "--while-pid", str(os.getpid())],
            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
            close_fds=True, start_new_session=True)
    except OSError as exc:
        print(f"de25_pool: quiet mode did not start: {exc}", file=sys.stderr, flush=True)
        return None
    ready = select.select([process.stdout], [], [], QUIET_START_SECONDS)[0] and process.stdout.readline()
    print("de25_pool: " + ("the kit is in quiet mode" if ready else
                           "WARNING: the kit did not confirm quiet mode (its software may be too old); the job runs without it for now"),
          file=sys.stderr, flush=True)
    return process


def _stop_quiet(process: subprocess.Popen | None) -> None:
    if process is None:
        return
    process.terminate()
    try:
        process.wait(timeout=QUIET_STOP_SECONDS)
    except subprocess.TimeoutExpired:
        process.kill()  # closes its session's input, which also ends quiet mode
        process.wait()
    process.stdout.close()


def _stop_conditions(recording: tuple[subprocess.Popen, Path] | None, command: list[str]) -> None:
    """End the recording before the kit is released, and leave its summary with the job."""
    if recording is None:
        return
    process, out = recording
    process.terminate()
    try:
        process.wait(timeout=CONDITIONS_STOP_SECONDS)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait()
    try:
        result = json.loads((out / "conditions.json").read_text())
        print(f"de25_pool: conditions: {result['summary']} ({out})", file=sys.stderr, flush=True)
        run_dir, _ = _resolve_job_run_dirs(command)
        if run_dir is not None and run_dir.is_dir():
            shutil.copyfile(out / "conditions.json", run_dir / "conditions.json")
    except (OSError, ValueError, KeyError, TypeError) as exc:
        print(f"de25_pool: conditions were not recorded: {exc}", file=sys.stderr, flush=True)


def available_boards() -> tuple[str, ...]:
    """Return currently FREE boards with the required locks unheld."""
    result = []
    for name, board in _boards().items():
        if name in OUT_OF_DISPATCH:
            continue
        try:
            headings = [line for line in board["status"].read_text().splitlines()
                        if line.startswith("## ")]
        except OSError:
            continue
        if not headings or not _heading_free(board, headings[-1]):
            continue
        if any(_lock_held(lock) for lock in board["locks"]):
            continue
        result.append(name)
    return tuple(result)


def check() -> dict:
    """Policy checks with synthetic availability and switch, independent of live claims."""
    j8g, cbl, new = "TRWU8J8G", "TRWU8CBL", "TRWU8NEW"
    both = (j8g, cbl)
    three = (j8g, cbl, new)
    synthetic = {s: _build_board(s, DEFAULT_KIT_STATUS_DIR) for s in three}
    two_only = {s: synthetic[s] for s in both}
    two_only_cbl_capable = {
        j8g: dict(synthetic[j8g], capture_capable=True),
        cbl: dict(synthetic[cbl], capture_capable=True),
    }
    incap_refusal = refusal(True, (cbl,), j8g, boards=two_only)
    cap_refusal = refusal(True, (cbl, new), j8g, boards=synthetic)
    joined = "NET254461"
    serial_j8g_only = {
        j8g: dict(synthetic[j8g], serial_capable=True),
        cbl: dict(synthetic[cbl], serial_capable=False),
        joined: dict(_build_board(joined, DEFAULT_KIT_STATUS_DIR, joined=True), serial_capable=True),
    }
    serial_both = {
        j8g: dict(synthetic[j8g], serial_capable=True),
        cbl: dict(synthetic[cbl], serial_capable=True),
    }
    serial_refusal = refusal(False, (cbl,), j8g, boards=serial_j8g_only, needs_serial=True)
    checks = {
        "video_picks_j8g": choose_board(True, both, j8g, boards=two_only) == j8g,
        "undeclared_defaults_to_network": choose_board(None, both, j8g, boards=two_only) == cbl,
        "nonvideo_prefers_kit_without_capture": choose_board(False, both, j8g, boards=two_only) == cbl,
        "nonvideo_uses_j8g_when_cbl_busy": choose_board(False, (j8g,), j8g, boards=two_only) == j8g,
        "nonvideo_uses_cbl_when_j8g_busy": choose_board(False, (cbl,), j8g, boards=two_only) == cbl,
        "video_never_uses_cbl_while_switch_on_j8g": choose_board(True, (cbl,), j8g, boards=two_only) is None,
        "undeclared_uses_cbl_while_switch_on_j8g": choose_board(None, (cbl,), j8g, boards=two_only) == cbl,
        "video_kit_cbl_refused": _ticket_candidates(True, "CBL", j8g, boards=two_only) == (),
        "undeclared_kit_cbl_allowed": _ticket_candidates(None, "CBL", j8g, boards=two_only) == (cbl,),
        "nonvideo_kit_cbl_allowed": _ticket_candidates(False, "CBL", j8g, boards=two_only) == (cbl,),
        "cbl_incapable_by_default": (
            not is_capture_capable(cbl, two_only)
            and is_capture_capable(j8g, two_only)
            and is_capture_capable(new, synthetic)
        ),
        "incapable_kit_never_gets_capture": choose_board(True, (cbl,), cbl, boards=two_only) is None,
        "refusal_with_only_incapable_free_waits_for_capture_kit": (
            "J8G" in incap_refusal
            and "CBL" in incap_refusal
            and "flip the shared HDMI switch" not in incap_refusal
            and "DE25_HDMI_SWITCH" not in incap_refusal
        ),
        "refusal_advises_flip_when_capture_capable_free": (
            "flip the shared HDMI switch to NEW" in cap_refusal
            and "DE25_HDMI_SWITCH=NEW" in cap_refusal
        ),
        "no_refusal_when_capture_kit_free": refusal(True, both, j8g, boards=two_only) == "",
        "cbl_switch_video_picks_cbl": choose_board(True, both, cbl, boards=two_only_cbl_capable) == cbl,
        "cbl_switch_video_never_uses_j8g": choose_board(True, (j8g,), cbl, boards=two_only_cbl_capable) is None,
        "cbl_switch_nonvideo_prefers_j8g": choose_board(False, both, cbl, boards=two_only_cbl_capable) == j8g,
        "nonvideo_uses_third_kit_when_cbl_busy": choose_board(False, (j8g, new), j8g, boards=synthetic) == new,
        "video_never_uses_third_kit_while_switch_on_j8g": choose_board(True, (cbl, new), j8g, boards=synthetic) is None,
        "nonvideo_kit_third_allowed": _ticket_candidates(False, "NEW", j8g, boards=synthetic) == (new,),
        "third_kit_switch_video_picks_third": choose_board(True, three, new, boards=synthetic) == new,
        "network_video_prefers_non_capture_kit": choose_board("network", both, j8g, boards=two_only) == cbl,
        "network_video_uses_j8g_when_cbl_busy": choose_board("network", (j8g,), j8g, boards=two_only) == j8g,
        "network_video_kit_cbl_allowed": _ticket_candidates("network", "CBL", j8g, boards=two_only) == (cbl,),
        "network_video_no_refusal_when_only_cbl_free": refusal("network", (cbl,), j8g, boards=two_only) == "",
        "hdmi_alias_requires_capture": choose_board("hdmi", (cbl,), j8g, boards=two_only) is None,
        "serial_job_picks_serial_kit_when_cbl_has_no_serial": (
            choose_board(False, both, j8g, boards=serial_j8g_only, needs_serial=True) == j8g
        ),
        "serial_job_waits_when_only_nonserial_kit_free": (
            choose_board(False, (cbl,), j8g, boards=serial_j8g_only, needs_serial=True) is None
            and "CBL" in serial_refusal
            and "J8G" in serial_refusal
            and "USB-serial" in serial_refusal
        ),
        "serial_job_refuses_nonserial_kit_flag": (
            _ticket_candidates(False, "CBL", j8g, boards=serial_j8g_only, needs_serial=True) == ()
        ),
        "serial_job_prefers_noncapture_serial_kit_when_both_attached": (
            choose_board(False, both, j8g, boards=serial_both, needs_serial=True) == cbl
        ),
        "nonserial_job_still_uses_cbl_without_serial": (
            choose_board(False, both, j8g, boards=serial_j8g_only, needs_serial=False) == cbl
            and choose_board("network", both, j8g, boards=serial_j8g_only, needs_serial=False) == cbl
        ),
        "serial_job_excludes_joined_kit": (
            joined not in eligible_boards(False, j8g, boards=serial_j8g_only, joined_kits=True, needs_serial=True)
            and _ticket_candidates(False, joined, j8g, boards=serial_j8g_only, joined_kits=True, needs_serial=True) == ()
        ),
    }
    return {"passed": all(checks.values()), "checks": checks}


def _last_heading(path: Path) -> str:
    headings = [line for line in path.read_text().splitlines() if line.startswith("## ")]
    return headings[-1] if headings else ""


def _append_status(path: Path, text: str) -> None:
    current = path.read_text()
    fd, tmp = tempfile.mkstemp(prefix="." + path.name + ".", suffix=".tmp", dir=path.parent)
    try:
        with os.fdopen(fd, "w") as stream:
            stream.write(current + text)
            stream.flush()
            os.fsync(stream.fileno())
        os.chmod(tmp, path.stat().st_mode & 0o7777)
        os.replace(tmp, path)
        dfd = os.open(path.parent, os.O_RDONLY)
        try:
            os.fsync(dfd)
        finally:
            os.close(dfd)
    finally:
        try:
            os.unlink(tmp)
        except FileNotFoundError:
            pass


def _foreign_claim_token(doc: dict, claim_token: str | None) -> bool:
    """True when ``doc`` carries a non-empty ``claim_token`` from another invocation."""
    if not isinstance(claim_token, str) or not claim_token.strip():
        return False
    tok = doc.get("claim_token")
    return isinstance(tok, str) and bool(tok.strip()) and tok.strip() != claim_token.strip()


def _has_matching_claim_token(doc: dict, claim_token: str | None) -> bool:
    """True when ``doc`` carries a ``claim_token`` equal to ``claim_token``."""
    if not isinstance(claim_token, str) or not claim_token.strip():
        return False
    tok = doc.get("claim_token")
    return isinstance(tok, str) and bool(tok.strip()) and tok.strip() == claim_token.strip()


def _read_claim_token_file(path: Path) -> tuple[str | None, str]:
    """Read a claim-token file fail-closed: missing -> (None, ''), unreadable/empty -> error."""
    try:
        st = os.lstat(path)
    except FileNotFoundError:
        return None, ""
    except OSError:
        return None, f"{path.name} unreadable"
    if not stat.S_ISREG(st.st_mode):
        return None, f"{path.name} unreadable"
    try:
        text = path.read_text(encoding="utf-8").strip()
    except (OSError, UnicodeDecodeError):
        return None, f"{path.name} unreadable"
    if not text:
        return None, f"{path.name} unreadable"
    return text, ""


def _snapshot_run_dir(run_dir: Path | None) -> dict[str, bool]:
    """Record whether verdict.json / state.json already exist before the job runs."""
    if run_dir is None:
        return {"verdict": False, "state": False}
    snap: dict[str, bool] = {}
    for key, fname in (("verdict", "verdict.json"), ("state", "state.json")):
        try:
            os.lstat(run_dir / fname)
            snap[key] = True
        except FileNotFoundError:
            snap[key] = False
        except OSError:
            snap[key] = True
    return snap


def _unverified_mutation(board: dict, run_dir: Path | str | None, *,
                         claim_token: str | None = None,
                         pre_existing_verdict: bool = False) -> str:
    """Why a run directory shows a kit change without a verified restore ('' if none)."""
    if not run_dir:
        return ""
    state_path = Path(run_dir) / "state.json"
    try:
        os.lstat(state_path)
    except FileNotFoundError:
        return ""
    except OSError:
        return "state.json unreadable"
    state = _read_json(state_path)
    if state is None:
        return "state.json unreadable"
    if state.get("mutated") is not True:
        return ""
    if _verified_restore(board, run_dir, claim_token=claim_token,
                         pre_existing_verdict=pre_existing_verdict):
        return ""
    verdict = _read_json(Path(run_dir) / "verdict.json")
    if verdict is None:
        return "state.json mutated=true and no verdict.json"
    if _foreign_claim_token(verdict, claim_token) or (
        pre_existing_verdict and not _has_matching_claim_token(verdict, claim_token)
    ):
        return "state.json mutated=true and verdict.json is stale"
    if verdict.get("restore_verified") is not True:
        return "state.json mutated=true and restore_verified is not true"
    if "head_match" in verdict and verdict["head_match"] is not True:
        return "state.json mutated=true and head_match is not true"
    return "state.json mutated=true and verdict.json does not match this kit"


def _read_json(path: Path) -> dict | None:
    try:
        data = json.loads(path.read_text())
    except (OSError, ValueError):
        return None
    return data if isinstance(data, dict) else None


def _explicitly_unmutated(run_dir: Path | str | None, *,
                          claim_token: str | None = None,
                          pre_existing_state: bool = False) -> bool:
    """True only when ``state.json`` explicitly records ``mutated: false`` for this claim."""
    if not run_dir:
        return False
    state = _read_json(Path(run_dir) / "state.json")
    if not isinstance(state, dict) or state.get("mutated") is not False:
        return False
    if _foreign_claim_token(state, claim_token):
        return False
    if pre_existing_state and not _has_matching_claim_token(state, claim_token):
        return False
    return True


def _kit_tokens(board: dict) -> set[str]:
    serial = board["serial"]
    return {serial, board["kit_id"], _short_for(serial)}


_NAME_SERIAL = re.compile(r"^(\S+)\s*\((\S+)\)$")


def _names_this_kit(value: str, accept: set[str]) -> bool:
    """True when ``value`` names this kit, alone or as ``NAME (SERIAL)``.

    Both halves of ``NAME (SERIAL)`` must name this kit, so ``J8G (TRWU8CBL)``
    matches neither kit.
    """
    if value in accept:
        return True
    match = _NAME_SERIAL.match(value)
    return bool(match) and match.group(1) in accept and match.group(2) in accept


def _verdict_matches_kit(board: dict, verdict: dict) -> bool:
    """True when every kit identity the verdict names is this board.

    A verdict with ``restore_verified`` and no kit identity does not match:
    a reused run directory must not free the wrong kit.
    """
    named = []
    for key in ("serial", "kit", "kit_id", "board"):
        value = verdict.get(key)
        if isinstance(value, str) and value.strip():
            named.append(value.strip())
    if not named:
        return False
    accept = _kit_tokens(board)
    return all(_names_this_kit(value, accept) for value in named)


def _verified_restore(board: dict, run_dir: Path | str | None, *,
                      claim_token: str | None = None,
                      pre_existing_verdict: bool = False) -> bool:
    """True when ``verdict.json`` says this kit's restore was verified for this claim."""
    if not run_dir:
        return False
    verdict = _read_json(Path(run_dir) / "verdict.json")
    if not verdict or verdict.get("restore_verified") is not True:
        return False
    if _foreign_claim_token(verdict, claim_token):
        return False
    if pre_existing_verdict and not _has_matching_claim_token(verdict, claim_token):
        return False
    if "head_match" in verdict and verdict["head_match"] is not True:
        return False
    return _verdict_matches_kit(board, verdict)


def _never_claimed_or_mutated(run_dir: Path | str | None) -> bool:
    """True when the job left no claim and no mutation.

    A missing run directory or a missing ``state.json`` recorded nothing, so
    the job never claimed or mutated the kit. An unreadable ``state.json`` is
    not that proof. ``claimed: true`` or ``mutated: true`` did touch it.
    """
    if not run_dir:
        return True
    path = Path(run_dir) / "state.json"
    try:
        os.lstat(path)
    except FileNotFoundError:
        return True
    except OSError:
        return False
    state = _read_json(path)
    if state is None:
        return False
    return state.get("claimed") is not True and state.get("mutated") is not True


def _free_line(board: dict, end: str, note: str = "") -> str:
    line = f"\n## {board['free_marker']} \u2014 {board['kit_id']}; de25-pool-run ended {end}"
    if note:
        return f"{line}; {note}.\n"
    return f"{line}.\n"


_MENU_READY_RE = re.compile(r"FES_MENU_READY seq=([1-9][0-9]*) package=([A-Za-z0-9._:-]+)")


def _menu_display(doc: object) -> dict | None:
    """Mirror scripts/de25_menu_ready.py:_menu."""
    if not isinstance(doc, dict):
        return None
    menu = doc.get("menu_display")
    if isinstance(menu, dict):
        return menu
    if "available" in doc and "live" in doc:
        return doc
    return None


def _menu_status_hard_failure(doc: object) -> str | None:
    """Hard-failure check mirroring _status_faulted and _scanout_mismatched in scripts/de25_menu_ready.py."""
    menu = _menu_display(doc)
    if menu is None:
        return None
    live = menu.get("live")
    if not isinstance(live, dict):
        return None
    if live.get("faulted") is True:
        return "live.faulted=true"
    if live.get("recovery_abandoned") is True:
        return "live.recovery_abandoned=true"
    if live.get("scanout_frame") == "mismatched":
        return "live.scanout_frame=mismatched"
    return None


def _check_menu_statuses(evidence_dir: Path) -> tuple[bool, str]:
    """Fail-closed hard-failure check on ``<evidence_dir>/statuses.jsonl``."""
    statuses = evidence_dir / "statuses.jsonl"
    if not statuses.is_file():
        return False, f"{evidence_dir.name}/statuses.jsonl missing"
    try:
        raw = statuses.read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError):
        return False, f"{evidence_dir.name}/statuses.jsonl unreadable"
    for line in raw.splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            doc = json.loads(line)
        except ValueError:
            return False, f"{evidence_dir.name}/statuses.jsonl unreadable"
        failure = _menu_status_hard_failure(doc)
        if failure:
            return False, f"{evidence_dir.name}/statuses.jsonl has {failure}"
    return True, ""


def _list_menu_evidence_dirs(run_dir: Path) -> tuple[list[Path] | None, str]:
    """Enumerate ``out/restore-menu.*`` directories fail-closed."""
    out_dir = run_dir / "out"
    try:
        os.lstat(out_dir)
    except FileNotFoundError:
        return [], ""
    except OSError:
        return None, "out/ unreadable"
    try:
        with os.scandir(out_dir) as entries:
            candidates = sorted(
                (entry for entry in entries if entry.name.startswith("restore-menu.")),
                key=lambda entry: entry.name,
            )
    except OSError:
        return None, "out/ unreadable"
    dirs: list[Path] = []
    for entry in candidates:
        try:
            st = os.stat(entry.path)
        except OSError:
            return None, f"{entry.name} unreadable"
        if stat.S_ISDIR(st.st_mode):
            dirs.append(Path(entry.path))
    return dirs, ""


def _check_job_menu_statuses(run_dir: Path, *, claim_token: str | None = None) -> tuple[bool, list[Path], str]:
    """Scan ``out/restore-menu.*`` dirs for hard menu failures, scoped to this claim."""
    evidence_dirs, err = _list_menu_evidence_dirs(run_dir)
    if evidence_dirs is None:
        return False, [], err
    matching_dirs: list[Path] = []
    for evidence_dir in evidence_dirs:
        dir_token, tok_err = _read_claim_token_file(evidence_dir / "claim-token.txt")
        if tok_err:
            return False, [], f"{evidence_dir.name}/{tok_err}"
        if claim_token and dir_token is not None and dir_token != claim_token:
            continue
        ok, detail = _check_menu_statuses(evidence_dir)
        if not ok:
            return False, [], detail
        if claim_token and dir_token == claim_token:
            matching_dirs.append(evidence_dir)
    return True, matching_dirs, ""


def _resolve_job_run_dirs(command=None) -> tuple[Path | None, str]:
    """Resolve explicit job run directories ($DE25_RUN_DIR and --run-dir), failing closed on ambiguity."""
    raw_dirs: list[str] = []
    env_dir = os.environ.get("DE25_RUN_DIR")
    if env_dir:
        if not env_dir.strip():
            return None, "malformed DE25_RUN_DIR"
        raw_dirs.append(env_dir)
    args = [str(a) for a in (command or [])]
    i = 0
    while i < len(args):
        arg = args[i]
        if arg == "--run-dir":
            if i + 1 >= len(args) or not args[i + 1].strip():
                return None, "malformed --run-dir argument"
            raw_dirs.append(args[i + 1])
            i += 2
            continue
        if arg.startswith("--run-dir="):
            val = arg.split("=", 1)[1]
            if not val.strip():
                return None, "malformed --run-dir argument"
            raw_dirs.append(val)
        i += 1
    canonical: dict[tuple[str, str], Path] = {}
    for raw in raw_dirs:
        try:
            resolved = Path(raw).resolve(strict=True)
        except FileNotFoundError:
            normalized = raw.rstrip("/") or raw
            canonical[("missing", normalized)] = Path(raw)
            continue
        except OSError as exc:
            return None, f"run directory {raw!r} unreadable ({exc})"
        if not resolved.is_dir():
            return None, f"run directory {raw!r} is not a directory"
        canonical[("existing", str(resolved))] = resolved
    if len(canonical) > 1:
        return None, f"ambiguous run directories declared ({len(canonical)} distinct paths)"
    if not canonical:
        return None, ""
    return next(iter(canonical.values())), ""


def _verification_kit_error(board: dict, ver: dict, label: str) -> str:
    accept = _kit_tokens(board)
    for key in ("serial", "kit_id"):
        value = ver.get(key)
        if value is not None and value not in accept:
            return f"{label} names another kit ({key}={value})"
    if ver.get("serial") is None and ver.get("kit_id") is None:
        return f"{label} names no kit"
    return ""


def _release_veto_reason(board: dict, run_dir: Path | None, run_dir_error: str, *,
                         claim_token: str | None = None) -> str:
    """Fail-closed veto across all release paths (menu hard failures, failed verification, bad verdict)."""
    if run_dir_error:
        return run_dir_error
    if run_dir is None:
        return ""
    try:
        st = os.stat(run_dir)
    except FileNotFoundError:
        return ""
    except OSError:
        return "run directory unreadable"
    if not stat.S_ISDIR(st.st_mode):
        return f"run directory {str(run_dir)!r} is not a directory"
    ok, _, detail = _check_job_menu_statuses(run_dir, claim_token=claim_token)
    if not ok:
        return detail
    for rel in ("out/restore-verification.json", "kit/restore-after-rerecord.json", "kit/restore-after.json"):
        path = run_dir / rel
        try:
            os.lstat(path)
        except FileNotFoundError:
            continue
        except OSError:
            return f"{rel} unreadable"
        ver = _read_json(path)
        if ver is None:
            return f"{rel} unreadable"
        if _foreign_claim_token(ver, claim_token):
            continue
        if ver.get("passed") is not True:
            return f"{rel} not passed"
        checks = ver.get("checks")
        if not isinstance(checks, dict) or not checks or not all(v is True for v in checks.values()):
            return f"{rel} checks not all true"
        kit_err = _verification_kit_error(board, ver, rel)
        if kit_err:
            return kit_err
    verdict_path = run_dir / "verdict.json"
    try:
        os.lstat(verdict_path)
        verdict_exists = True
    except FileNotFoundError:
        verdict_exists = False
    except OSError:
        return "verdict.json unreadable"
    if verdict_exists:
        verdict = _read_json(verdict_path)
        if verdict is None:
            return "verdict.json unreadable"
        if not _foreign_claim_token(verdict, claim_token):
            if verdict.get("restore_verified") is False:
                return "verdict.json says restore_verified=false"
            has_kit_field = any(
                isinstance(verdict.get(k), str) and verdict[k].strip()
                for k in ("serial", "kit", "kit_id", "board")
            )
            if verdict.get("restore_verified") is True:
                if "head_match" in verdict and verdict["head_match"] is not True:
                    return "verdict.json head_match is not true"
                if not _verdict_matches_kit(board, verdict):
                    return "verdict.json names another or no kit"
            elif has_kit_field and not _verdict_matches_kit(board, verdict):
                return "verdict.json names another kit"
    return ""


def _restore_evidence(board: dict, run_dir: Path, *,
                      claim_token: str | None = None) -> tuple[bool, str]:
    """LAN-663: True only when this invocation's own evidence proves the kit was restored.

    Requires a non-empty ``claim_token`` and all of: a restore verification
    (``out/restore-verification.json``, ``kit/restore-after-rerecord.json``, or
    ``kit/restore-after.json``) stamped with ``claim_token``, ``passed=true``,
    every check true, ``boot_id_changed=false``, identical ``boot_ids``, and
    naming this kit (any applicable failing or unreadable verification file
    rejects); no hard-failure status sample in any applicable
    ``out/restore-menu.*/statuses.jsonl``; and either a valid kit-bound
    ``de25_pool restore receipt`` stamped with ``claim_token`` or a
    ``FES_MENU_READY`` line for the baseline menu package
    (``out/menu-baseline-package.txt`` with matching
    ``out/menu-baseline-package.claim``) in a post-restore serial capture
    stamped with ``claim_token``. Anything missing, stale, unreadable,
    failing, or contradictory is not verified.
    """
    if not isinstance(claim_token, str) or not claim_token.strip():
        return False, "missing claim token"
    selected_ver: dict | None = None
    for rel in ("out/restore-verification.json", "kit/restore-after-rerecord.json", "kit/restore-after.json"):
        path = run_dir / rel
        try:
            os.lstat(path)
        except FileNotFoundError:
            continue
        except OSError:
            return False, f"{rel} unreadable"
        doc = _read_json(path)
        if doc is None:
            return False, f"{rel} unreadable"
        if _foreign_claim_token(doc, claim_token):
            continue
        if doc.get("passed") is not True:
            return False, f"{rel} not passed"
        checks = doc.get("checks")
        if not isinstance(checks, dict) or not checks or not all(v is True for v in checks.values()):
            return False, f"{rel} checks not all true"
        kit_err = _verification_kit_error(board, doc, rel)
        if kit_err:
            return False, kit_err
        if _has_matching_claim_token(doc, claim_token) and selected_ver is None:
            selected_ver = doc
    if selected_ver is None:
        return False, "no restore verification matching claim_token"
    if selected_ver.get("boot_id_changed") is not False:
        return False, "boot_id changed or not recorded"
    ids = selected_ver.get("boot_ids")
    if not isinstance(ids, dict):
        return False, "boot ids missing"
    boot_vals = [ids.get(k) for k in ("before", "after", "baseline")]
    if not all(isinstance(v, str) and v for v in boot_vals):
        return False, "boot ids incomplete"
    if len(set(boot_vals)) != 1:
        return False, "boot ids differ"
    state = None
    state_path = run_dir / "state.json"
    try:
        os.lstat(state_path)
        state_exists = True
    except FileNotFoundError:
        state_exists = False
    except OSError:
        return False, "state.json unreadable"
    if state_exists:
        state = _read_json(state_path)
        if state is None:
            return False, "state.json unreadable"
    current_verdict = None
    verdict_path = run_dir / "verdict.json"
    try:
        os.lstat(verdict_path)
        verdict_exists = True
    except FileNotFoundError:
        verdict_exists = False
    except OSError:
        return False, "verdict.json unreadable"
    if verdict_exists:
        verdict = _read_json(verdict_path)
        if verdict is None:
            return False, "verdict.json unreadable"
        if not _foreign_claim_token(verdict, claim_token):
            current_verdict = verdict
            if current_verdict.get("restore_verified") is False:
                return False, "verdict.json says restore_verified=false"
            has_kit_field = any(
                isinstance(current_verdict.get(k), str) and current_verdict[k].strip()
                for k in ("serial", "kit", "kit_id", "board")
            )
            if has_kit_field and not _verdict_matches_kit(board, current_verdict):
                return False, "verdict.json names another kit"
    # Keep this mutated-state guard above the restore-receipt early return so a
    # mutated run can never bypass verdict/token/kit-identity validation.
    if state and not _foreign_claim_token(state, claim_token) and state.get("mutated") is True:
        if (
            not current_verdict
            or current_verdict.get("restore_verified") is not True
            or not _has_matching_claim_token(current_verdict, claim_token)
            or not _verdict_matches_kit(board, current_verdict)
        ):
            return False, "mutated run lacks verified kit-bound restore verdict for this claim"
    ok, matching_evidence_dirs, detail = _check_job_menu_statuses(run_dir, claim_token=claim_token)
    if not ok:
        return False, detail
    if current_verdict and current_verdict.get("kind") == "de25_pool restore receipt":
        if not _has_matching_claim_token(current_verdict, claim_token):
            return False, "restore receipt missing matching claim_token"
        if current_verdict.get("restore_verified") is not True or not _verdict_matches_kit(board, current_verdict):
            return False, "restore receipt missing verification or names another kit"
        if "head_match" in current_verdict and current_verdict["head_match"] is not True:
            return False, "restore receipt head mismatch"
        return True, "restore receipt and verification passed, boot_id unchanged"
    base_claim, base_claim_err = _read_claim_token_file(run_dir / "out/menu-baseline-package.claim")
    if base_claim_err:
        return False, base_claim_err
    if base_claim != claim_token:
        return False, "no baseline menu package for this claim"
    base_file = run_dir / "out/menu-baseline-package.txt"
    try:
        os.lstat(base_file)
    except FileNotFoundError:
        return False, "no baseline menu package"
    except OSError:
        return False, "menu-baseline-package.txt unreadable"
    try:
        base_pkg = base_file.read_text(encoding="utf-8").strip()
    except (OSError, UnicodeDecodeError):
        return False, "menu-baseline-package.txt unreadable"
    if not base_pkg:
        return False, "no baseline menu package"
    for evidence_dir in matching_evidence_dirs:
        serial = evidence_dir / "serial.txt"
        if not serial.is_file():
            continue
        try:
            text = serial.read_text(errors="replace")
        except OSError:
            continue
        for _seq, pkg in _MENU_READY_RE.findall(text):
            if pkg == base_pkg:
                return True, f"restore verification passed, boot_id unchanged, {evidence_dir.name} has FES_MENU_READY"
    return False, "no FES_MENU_READY marker after the restore"


def _release_text(board: dict, name: str, rc, end: str, command=None, *,
                  claim_token: str | None = None,
                  pre_existing: dict[str, bool] | None = None) -> str:
    """Ledger entry written when a pool job exits. FREE only when nothing is left unrestored.

    A non-zero job rc is not itself a restore failure. ``verdict.json`` with
    ``restore_verified: true`` for this kit releases FREE and records ``job_rc``
    separately. A preflight exit (rc=3) that never claimed or mutated the kit
    is unmutated. A real unverified change stays ``RESTORE_INCOMPLETE``.
    """
    last = _last_heading(board["status"])
    run_dir, run_dir_error = _resolve_job_run_dirs(command)
    veto = _release_veto_reason(board, run_dir, run_dir_error, claim_token=claim_token)
    if _heading_free(board, last):
        if veto:
            return (f"\n## KIT D25 RESTORE_INCOMPLETE \u2014 {board['kit_id']}; de25-pool-run ended {end} rc={rc}; "
                    f"child wrote FREE but restore evidence failed ({veto}). "
                    f"{_RECOVERY_GUIDANCE}\n")
        return ""  # the child runner already verified restore and released FREE
    # LAN-663 (Deano 2026-12-17): a non-zero job rc is not a restore failure when
    # this invocation's own evidence proves the restore (verification all-pass,
    # boot_id unchanged, menu-ready marker after the restore). This also covers a
    # RESTORE_INCOMPLETE the runner wrote itself (for example the restored-MENU
    # check failing on scanout_frame "unknown"). Anything short of that proof
    # keeps the old behaviour.
    if rc not in (0, None) and ("RESTORE_INCOMPLETE" in last or "IN USE" in last):
        if not run_dir_error and run_dir is not None:
            job_ok, job_detail = _restore_evidence(board, run_dir, claim_token=claim_token)
            if job_ok:
                return _free_line(board, end, f"job rc={rc}, restore verified ({job_detail})")
    if "RESTORE_INCOMPLETE" in last:
        return ""  # the runner already marked the kit; never write FREE over it
    pre_verdict = bool((pre_existing or {}).get("verdict"))
    pre_state = bool((pre_existing or {}).get("state"))
    verified = False if veto else _verified_restore(
        board, run_dir, claim_token=claim_token, pre_existing_verdict=pre_verdict,
    )
    preflight = False if veto else (rc == 3 and _never_claimed_or_mutated(run_dir))
    reason = ""
    if veto:
        reason = veto
    elif verified or preflight:
        reason = ""
    elif rc is None:
        reason = "pool interrupted before the child exited"
    elif rc == 75:
        reason = "child exited rc=75 (runner reports no verified restore)"
    elif unverified := _unverified_mutation(
        board, run_dir, claim_token=claim_token, pre_existing_verdict=pre_verdict,
    ):
        reason = unverified
    elif rc != 0 and not _explicitly_unmutated(
        run_dir, claim_token=claim_token, pre_existing_state=pre_state,
    ):
        reason = "child exited non-zero without verified restore or explicit no-mutation state"
    if reason:
        return (f"\n## KIT D25 RESTORE_INCOMPLETE \u2014 {board['kit_id']}; de25-pool-run ended {end} rc={rc}; "
                f"{reason}. {_RECOVERY_GUIDANCE}\n")
    if verified and rc not in (0, None):
        return _free_line(board, end, f"restore_verified=true job_rc={rc}")
    if preflight:
        return _free_line(board, end, "preflight rc=3 before claim or mutation")
    return _free_line(board, end)


@contextmanager
def _queue_mutex(qdir: Path):
    """Short-lived exclusive mutex over FIFO queue metadata."""
    qdir.mkdir(parents=True, exist_ok=True)
    lock_path = qdir / "queue.lock"
    fd = os.open(lock_path, os.O_RDWR | os.O_CREAT, 0o664)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX)
        yield
    finally:
        try:
            fcntl.flock(fd, fcntl.LOCK_UN)
        finally:
            os.close(fd)


def _read_ticket(path: Path) -> dict:
    try:
        data = json.loads(path.read_text())
        if isinstance(data, dict):
            data.setdefault("id", path.stem)
            return data
    except (OSError, ValueError):
        pass
    return {"id": path.stem, "needs_video": None, "only": None}


def _prune_dead_tickets(qdir: Path, own_id: str | None = None) -> list[dict]:
    """Under queue.lock, remove stale tickets from exited processes and return live tickets sorted FIFO."""
    live: list[dict] = []
    if not qdir.is_dir():
        return live
    for path in sorted(qdir.glob("*.json")):
        if own_id is not None and path.stem == own_id:
            live.append(_read_ticket(path))
            continue
        tfd = -1
        try:
            tfd = os.open(path, os.O_RDONLY)
            fcntl.flock(tfd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except FileNotFoundError:
            continue
        except BlockingIOError:
            live.append(_read_ticket(path))
            continue
        except OSError:
            live.append(_read_ticket(path))
            continue
        finally:
            if tfd >= 0:
                try:
                    fcntl.flock(tfd, fcntl.LOCK_UN)
                except OSError:
                    pass
                os.close(tfd)
        # Lock succeeded -> owner exited or crashed; discard stale ticket.
        try:
            path.unlink()
        except FileNotFoundError:
            pass
    live.sort(key=lambda item: item["id"])
    return live


def _matches_only(serial: str, only: str, boards: Mapping[str, dict]) -> bool:
    norm = only.strip().upper()
    board = boards.get(serial, {})
    return norm in (
        serial.upper(),
        _short_for(serial, boards).upper(),
        str(board.get("kit_id", "")).upper(),
    )


def _ticket_candidates(needs_video: bool | None, only: str | None,
                       switch: str | None = None,
                       boards: Mapping[str, dict] | None = None, *, joined_kits: bool = False,
                       needs_serial: bool = False) -> tuple[str, ...]:
    active = boards if boards is not None else _boards()
    names = tuple(
        n for n in eligible_boards(
            needs_video, switch, boards=active,
            joined_kits=joined_kits or only is not None,
            needs_serial=needs_serial,
        )
        if n not in OUT_OF_DISPATCH
    )
    if only is not None:
        names = tuple(n for n in names if _matches_only(n, only, active))
    return names


def _board_reserved_by_earlier(board_name: str, my_id: str | None, tickets: list[dict],
                               switch: str | None = None) -> bool:
    """True when a live queued ticket ahead of ``my_id`` can use ``board_name``."""
    sw = switch or hdmi_switch()
    for ticket in tickets:
        tid = ticket.get("id", "")
        if my_id is not None and tid >= my_id:
            break
        if board_name in _ticket_candidates(
            ticket.get("needs_video"), ticket.get("only"), sw,
            joined_kits=ticket.get("joined_kits") is True,
            needs_serial=ticket.get("needs_serial") is True,
        ):
            return True
    return False


def _create_ticket(qdir: Path, needs_video: bool | None, only: str | None,
                   owner: str | None, command: list[str], joined_kits: bool = False,
                   needs_serial: bool = False) -> tuple[str, Path, int]:
    """Create and exclusively flock a monotonic FIFO ticket under queue.lock."""
    pid = os.getpid()
    while True:
        seq = next(_TICKET_SEQ)
        tid = f"{time.time_ns():020d}-{seq:06d}-{pid:07d}"
        path = qdir / f"{tid}.json"
        try:
            fd = os.open(path, os.O_RDWR | os.O_CREAT | os.O_EXCL, 0o664)
        except FileExistsError:
            continue
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            payload = {
                "id": tid,
                "pid": pid,
                "owner": owner,
                "needs_video": needs_video,
                "needs_serial": bool(needs_serial),
                "only": only,
                "joined_kits": joined_kits,
                "created_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds"),
                "command": command[:8],
            }
            os.ftruncate(fd, 0)
            os.write(fd, (json.dumps(payload, sort_keys=True) + "\n").encode())
            os.fsync(fd)
            return tid, path, fd
        except Exception:
            os.close(fd)
            try:
                path.unlink()
            except FileNotFoundError:
                pass
            raise


def _drop_ticket(path: Path | None, fd: int | None) -> None:
    if path is not None:
        try:
            path.unlink()
        except FileNotFoundError:
            pass
    if fd is not None and fd >= 0:
        try:
            fcntl.flock(fd, fcntl.LOCK_UN)
        except OSError:
            pass
        try:
            os.close(fd)
        except OSError:
            pass


def queue_status(qdir_override: str | os.PathLike | None = None) -> dict:
    """Read-only inspection of live queued waiters and current DE25 kit availability."""
    qdir = queue_dir(qdir_override)
    waiters: list[dict] = []
    if qdir.is_dir():
        for path in sorted(qdir.glob("*.json")):
            if _lock_held(path):
                waiters.append(_read_ticket(path))
    boards = _boards()
    reasons = {name: _keep_out(boards[name], fresh=True) for name in available_boards()}
    sw = hdmi_switch()
    return {
        "queue_dir": str(qdir),
        "hdmi_switch": _short_for(sw),
        "available": tuple(name for name, reason in reasons.items() if not reason),
        "not_taking_jobs": {_short_for(name): reason for name, reason in reasons.items() if reason},
        "waiters": waiters,
    }


def _try_acquire_board(names: tuple[str, ...], my_id: str | None, live_tickets: list[dict],
                       menu_down_ok: bool = False, fresh: bool = False):
    """Try to lock the first eligible unreserved FREE board; returns ``(name, board, fds)`` or ``None``."""
    active = _boards()
    sw = hdmi_switch(active)
    for name in names:
        if name in OUT_OF_DISPATCH:
            continue
        reserved = _board_reserved_by_earlier(name, my_id, live_tickets, sw)
        if reserved and not menu_down_ok:
            continue
        board = active[name]
        fds: list[int] = []
        claimed = False
        try:
            for lock in board["locks"]:
                lock.parent.mkdir(parents=True, exist_ok=True)
                fd = os.open(lock, os.O_RDWR | os.O_CREAT, 0o664)
                try:
                    fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except BlockingIOError:
                    os.close(fd)
                    raise
                fds.append(fd)
            if not _heading_free(board, _last_heading(board["status"])):
                continue
            keep_out = _keep_out(board, fresh)
            if keep_out == MENU_DOWN and menu_down_ok:
                keep_out = ""  # The earlier jobs cannot have this kit before it is repaired.
            elif reserved:
                continue
            _note_keep_out(board, keep_out)
            if keep_out:
                continue
            claimed = True
            return name, board, fds
        except BlockingIOError:
            continue
        finally:
            if not claimed:
                for fd in reversed(fds):
                    try:
                        fcntl.flock(fd, fcntl.LOCK_UN)
                        os.close(fd)
                    except OSError:
                        pass
    return None


@contextmanager
def _sigterm_as_system_exit():
    """Let SIGTERM unwind finally blocks when running on the main thread."""
    if threading.current_thread() is not threading.main_thread():
        yield
        return
    previous = signal.getsignal(signal.SIGTERM)
    def _handle(signum, frame):
        raise SystemExit(128 + signum)
    signal.signal(signal.SIGTERM, _handle)
    try:
        yield
    finally:
        signal.signal(signal.SIGTERM, previous)


def run_job(needs_video: bool | None, command: list[str], only: str | None = None, *,
            wait: bool = False, wait_timeout: float = 0.0, owner: str | None = None,
            queue_dir_override: str | os.PathLike | None = None,
            poll_seconds: float | None = None, quiet: bool = False, joined_kits: bool = False,
            menu_down_ok: bool = False, needs_serial: bool = False) -> int:
    """Claim the first eligible free board (or wait in FIFO queue when ``wait=True``) and run ``command``."""
    if not command:
        raise ValueError("--run requires a command after --")
    initial_names = _ticket_candidates(
        needs_video, only, joined_kits=joined_kits, needs_serial=needs_serial,
    )
    if only is not None and not initial_names:
        active = _boards()
        matched = [s for s in active if _matches_only(s, only, active)]
        sw = hdmi_switch(active)
        sw_short = _short_for(sw, active)
        if not matched:
            print(f"refused: unknown DE25 kit {only!r}", file=sys.stderr)
            return 4
        target_short = _short_for(matched[0], active)
        detail = ""
        if needs_serial and not has_serial_console(matched[0], active):
            if active[matched[0]].get("joined"):
                detail = f" ({target_short} is a joined kit with no local USB-serial console)"
            else:
                detail = f" (no local USB-serial console at {serial_device_path(matched[0])})"
        elif _normalize_video_need(needs_video) == "hdmi" and matched[0] != sw:
            if is_capture_capable(matched[0], active):
                detail = (
                    f" (HDMI capture is on {sw_short}; Deano must flip the shared switch to {target_short} "
                    f"and set DE25_HDMI_SWITCH={target_short})"
                )
            elif matched[0].upper() in {s.upper() for s in DEFAULT_NO_CAPTURE_SERIALS}:
                detail = f" (HDMI capture is on {sw_short}; {target_short} cannot capture: USB fault)"
            else:
                detail = f" (HDMI capture is on {sw_short}; {target_short} cannot capture)"
        print(f"refused: {only} cannot take this job{detail}", file=sys.stderr)
        return 4

    qdir = queue_dir(queue_dir_override)
    interval = _poll_seconds(poll_seconds)
    deadline = (time.monotonic() + float(wait_timeout)) if wait and wait_timeout and wait_timeout > 0 else None

    if not wait:
        with _queue_mutex(qdir):
            live_tickets = _prune_dead_tickets(qdir)
            claim = _try_acquire_board(initial_names, None, live_tickets, menu_down_ok, fresh=True)
        if claim is None:
            print("no free DE25 board satisfies the declared capabilities", file=sys.stderr)
            note = refusal(needs_video, available_boards(), joined_kits=joined_kits, needs_serial=needs_serial)
            if note:
                print(note, file=sys.stderr)
            return 3
        return _execute_claimed(claim, needs_video, owner, command, quiet, needs_serial=needs_serial)

    ticket_id = None
    ticket_path = None
    ticket_fd = None
    claim = None
    last_status_msg = None
    with _sigterm_as_system_exit():
        try:
            with _queue_mutex(qdir):
                ticket_id, ticket_path, ticket_fd = _create_ticket(
                    qdir, needs_video, only, owner, command, joined_kits, needs_serial=needs_serial)
            while True:
                names = _ticket_candidates(
                    needs_video, only, joined_kits=joined_kits, needs_serial=needs_serial,
                )
                with _queue_mutex(qdir):
                    live_tickets = _prune_dead_tickets(qdir, own_id=ticket_id)
                    claim = _try_acquire_board(names, ticket_id, live_tickets, menu_down_ok)
                    if claim is not None:
                        _drop_ticket(ticket_path, ticket_fd)
                        ticket_path = None
                        ticket_fd = None
                        break
                    pos = next((idx for idx, item in enumerate(live_tickets, start=1) if item["id"] == ticket_id), 1)
                    total = len(live_tickets)
                if deadline is not None and time.monotonic() >= deadline:
                    print(f"timed out after {wait_timeout}s waiting in DE25 FIFO queue (ticket {ticket_id})",
                          file=sys.stderr)
                    return 124
                note = refusal(needs_video, available_boards(), joined_kits=joined_kits, needs_serial=needs_serial)
                msg = f"de25_pool: waiting in FIFO queue ({pos}/{total}, ticket={ticket_id})" + (f": {note}" if note else "")
                if msg != last_status_msg:
                    print(msg, file=sys.stderr, flush=True)
                    last_status_msg = msg
                sleep_for = interval if deadline is None else min(interval, max(0.01, deadline - time.monotonic()))
                time.sleep(sleep_for)
        finally:
            if ticket_path is not None or ticket_fd is not None:
                try:
                    with _queue_mutex(qdir):
                        _drop_ticket(ticket_path, ticket_fd)
                except OSError:
                    _drop_ticket(ticket_path, ticket_fd)

    assert claim is not None
    return _execute_claimed(claim, needs_video, owner, command, quiet, needs_serial=needs_serial)


def _execute_claimed(claim: tuple[str, dict, list[int]], needs_video: bool | None,
                     owner: str | None, command: list[str], quiet: bool = False,
                     *, needs_serial: bool = False) -> int:
    name, board, fds = claim
    try:
        _renew_record(board)
        stamp = datetime.datetime.now().astimezone().isoformat(timespec="seconds")
        owner_tag = f"; requested_by={owner}" if owner else ""
        serial_tag = "; needs_serial=True" if needs_serial else ""
        _append_status(
            board["status"],
            f"\n## KIT D25 IN USE ({name}) \u2014 owner de25-pool-run; needs_video={needs_video}{serial_tag}{owner_tag}; started {stamp}.\n",
        )
        claim_token = f"{board['serial']}-{time.time_ns()}-{os.getpid()}-{secrets.token_hex(8)}"
        pre_run_dir, pre_err = _resolve_job_run_dirs(command)
        pre_existing = {"verdict": True, "state": True} if pre_err else _snapshot_run_dir(pre_run_dir)
        env = os.environ.copy()
        mode = _normalize_video_need(needs_video)
        env.update({
            "DE25_KIT_ID": board["kit_id"],
            "DE25_SERIAL": board["serial"],
            "DE25_CAPABILITIES": ",".join(sorted(board_capabilities(name))),
            "DE25_RESTORE_BASELINE": board["restore_baseline"],
            "DE25_VIDEO_MODE": mode,
            "DE25_NEEDS_SERIAL": "1" if needs_serial else "0",
            "DE25_POOL_HELD": "1",
            "DE25_QUIET": "1" if quiet else "0",
            "DE25_CLAIM_TOKEN": claim_token,
        })
        if owner:
            env["DE25_POOL_OWNER"] = owner
        if board.get("uart_dev"):
            env["DE25_UART_DEV"] = str(board["uart_dev"])
        print(json.dumps({
            "selected": name,
            "needs_video": needs_video,
            "needs_serial": bool(needs_serial),
            "owner": owner,
            "capabilities": sorted(board_capabilities(name)),
            "claim_token": claim_token,
            "command": command,
        }), flush=True)
        result = None
        _show_user(board, owner or "a test job")
        recording = quieting = None
        try:
            if quiet:
                quieting = _start_quiet(board, owner)
            recording = _start_conditions(board)
            try:
                result = subprocess.run(command, env=env).returncode
            except OSError as exc:
                print(f"de25_pool: could not start command: {exc}", file=sys.stderr)
                result = 127
        finally:
            try:
                try:
                    _stop_conditions(recording, command)
                finally:
                    _stop_quiet(quieting)
            finally:
                _show_user(board, None)
                end = datetime.datetime.now().astimezone().isoformat(timespec="seconds")
                _append_status(
                    board["status"],
                    _release_text(board, name, result, end, command,
                                  claim_token=claim_token, pre_existing=pre_existing),
                )
        return result
    finally:
        for fd in reversed(fds):
            try:
                fcntl.flock(fd, fcntl.LOCK_UN)
                os.close(fd)
            except OSError:
                pass


def main(argv: list[str] | None = None) -> int:
    raw_argv = list(sys.argv[1:] if argv is None else argv)
    run_cmd: list[str] | None = None
    if "--run" in raw_argv:
        idx = raw_argv.index("--run")
        run_cmd = raw_argv[idx + 1:]
        if run_cmd[:1] == ["--"]:
            run_cmd = run_cmd[1:]
        raw_argv = raw_argv[:idx]

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="run capability routing checks")
    parser.add_argument("--queue", action="store_true", help="inspect live FIFO queue waiters (read-only)")
    parser.add_argument("--needs-video", choices=("yes", "no", "network", "hdmi"), default=None,
                        help="job requirement; omitted or network allows any DE25 kit, yes/hdmi requires physical HDMI capture")
    parser.add_argument("--kit", default=None,
                        help="optional: restrict --run to one DE25 kit (short name, serial, or kit id); a video job on a non-capture kit is refused")
    parser.add_argument("--wait", action="store_true",
                        help="wait in FIFO queue until an eligible DE25 kit is free")
    parser.add_argument("--wait-timeout", type=float, default=0.0,
                        help="seconds to wait in FIFO queue before returning exit 124 (0 = wait indefinitely)")
    parser.add_argument("--owner", default=None,
                        help="optional owner label recorded in the queue ticket and claim line")
    parser.add_argument("--quiet", action="store_true",
                        help="for performance tests: the kit pauses monitor streams and background work until the job ends")
    parser.add_argument("--joined-kits", action="store_true",
                        help="the job may also use a kit that joined by itself: no HDMI capture; serial only with a verified local USB-serial binding")
    parser.add_argument("--needs-serial", action="store_true",
                        help="require a DE25 kit whose USB-serial console is attached to this host (/dev/serial/by-id/)")
    parser.add_argument("--menu-down-ok", action="store_true",
                        help="the job repairs a kit: claim it even when its Menu is not up")
    parser.add_argument("--run", nargs=argparse.REMAINDER,
                        help="claim a board and run the command after --")
    args = parser.parse_args(raw_argv)
    if args.check:
        result = check()
        print(json.dumps(result, indent=2, sort_keys=True))
        return 0 if result["passed"] else 1
    if args.queue:
        print(json.dumps(queue_status(), indent=2, sort_keys=True))
        return 0
    if args.needs_video is None:
        need: bool | str | None = None
    elif args.needs_video == "yes":
        need = True
    elif args.needs_video == "no":
        need = False
    else:
        need = args.needs_video
    if run_cmd is not None:
        return run_job(
            need, run_cmd, args.kit,
            wait=args.wait, wait_timeout=args.wait_timeout, owner=args.owner, quiet=args.quiet,
            joined_kits=args.joined_kits, menu_down_ok=args.menu_down_ok,
            needs_serial=args.needs_serial,
        )
    free = available_boards()
    out = {
        "needs_video": need,
        "needs_serial": bool(args.needs_serial),
        "hdmi_switch": _short_for(hdmi_switch()),
        "available": free,
        "selected": next(
            iter(n for n in _ticket_candidates(
                need, args.kit, joined_kits=args.joined_kits, needs_serial=args.needs_serial,
            ) if n in free),
            None,
        ),
    }
    note = refusal(need, free, joined_kits=args.joined_kits, needs_serial=args.needs_serial)
    if note:
        out["note"] = note
    print(json.dumps(out, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
