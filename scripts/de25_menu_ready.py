#!/usr/bin/env python3
"""Decide whether a restored DE25 MENU is up from a machine marker.

The pass/fail gate is the runtime status JSON, then a serial console line.
Framebuffer OCR and pixel reads are not inputs. A first-run or onboarding
screen is restored when the display is up: this check does not look at pixels.

One ready status sample has ``menu_display.available``, ``live.enabled``,
``live.faulted`` false, ``live.recovery_abandoned`` not true,
``live.scanout_frame`` equal to ``matching``, and a displayed sequence above
zero. Two ready polls settle when the later sequence is equal or greater.

The serial line is ``FES_MENU_READY seq=<n> package=<id>``, printed by
tenfoot when the menu first displays, including the first-run screen.
A restore accepts that line only from bytes written after the pre-restore
log boundary, and only when ``package`` is the baseline menu package.
"""

from __future__ import annotations

import argparse
import json
from pathlib import Path
import re
import sys


READY_LINE = re.compile(r"FES_MENU_READY seq=([1-9][0-9]*) package=([A-Za-z0-9._:-]+)")


def _menu(doc: object) -> dict | None:
    if not isinstance(doc, dict):
        return None
    menu = doc.get("menu_display")
    if isinstance(menu, dict):
        return menu
    if "available" in doc and "live" in doc:
        return doc
    return None


def _positive_int(value: object) -> int | None:
    if isinstance(value, bool) or not isinstance(value, int) or value <= 0:
        return None
    return value


def ready_sequence(doc: object) -> int | None:
    """Displayed sequence when this one status sample says the menu is up."""
    menu = _menu(doc)
    if menu is None or menu.get("available") is not True:
        return None
    live = menu.get("live")
    if not isinstance(live, dict):
        return None
    if live.get("enabled") is not True or live.get("faulted") is not False:
        return None
    if live.get("recovery_abandoned") is True:
        return None
    if live.get("scanout_frame") != "matching":
        return None
    if "displayed_sequence" in live:
        seq = _positive_int(live.get("displayed_sequence"))
    else:
        seq = _positive_int(menu.get("displayed_sequence"))
    if seq is None:
        return None
    if "displayed_sequence" in menu:
        top = _positive_int(menu.get("displayed_sequence"))
        if top is None:
            return None
    return seq


def _unknown_candidate(doc: object) -> int | None:
    """LAN-663: displayed sequence when a sample is healthy but scanout_frame is "unknown".

    FogCast documents "unknown" as "no measurement describes the frame now on
    the display" and treats only "mismatched" as a loss. Such a sample counts
    only together with a later sample whose sequence advanced (see
    statuses_settled).
    """
    menu = _menu(doc)
    if menu is None or menu.get("available") is not True:
        return None
    live = menu.get("live")
    if not isinstance(live, dict):
        return None
    if live.get("enabled") is not True or live.get("faulted") is not False:
        return None
    if live.get("recovery_abandoned") is True:
        return None
    if live.get("scanout_frame") != "unknown":
        return None
    if "displayed_sequence" in live:
        seq = _positive_int(live.get("displayed_sequence"))
    else:
        seq = _positive_int(menu.get("displayed_sequence"))
    if seq is None:
        return None
    if "displayed_sequence" in menu:
        top = _positive_int(menu.get("displayed_sequence"))
        if top is None:
            return None
    return seq


def _scanout_mismatched(doc: object) -> bool:
    menu = _menu(doc)
    if menu is None:
        return False
    live = menu.get("live")
    return isinstance(live, dict) and live.get("scanout_frame") == "mismatched"


def statuses_settled(docs: list[object]) -> tuple[bool, str]:
    """True when two ready polls are stable or the sequence advanced.

    Not-ready samples are skipped. The latest two ready polls decide.
    LAN-663: a healthy sample whose scanout_frame is "unknown" also counts,
    but only when the displayed sequence advanced from the previous counted
    poll. Any "mismatched" sample fails the status check.
    """
    if any(_scanout_mismatched(doc) for doc in docs):
        return False, "scanout_frame mismatched"
    ready: list[tuple[int, bool]] = []
    for doc in docs:
        seq = ready_sequence(doc)
        if seq is not None:
            ready.append((seq, False))
            continue
        seq = _unknown_candidate(doc)
        if seq is not None:
            ready.append((seq, True))
    if len(ready) < 2:
        return False, "fewer than two ready status polls"
    (previous, prev_unknown), (current, cur_unknown) = ready[-2], ready[-1]
    if current < previous:
        return False, f"displayed_sequence went from {previous} to {current}"
    if (prev_unknown or cur_unknown) and current == previous:
        return False, f"scanout_frame unknown and displayed_sequence stalled at {current}"
    if prev_unknown or cur_unknown:
        return True, f"displayed_sequence {previous} then {current} (scanout_frame unknown, advancing)"
    return True, f"displayed_sequence {previous} then {current}"


def serial_ready(text: str, *, after_seq: int = 0, package: str | None = None) -> tuple[bool, str]:
    """True when a menu-ready line is new enough and for the restored package.

    ``after_seq`` drops a line at or below the last sequence seen before the
    restore. The runner does not use that as its age check: a restarted
    tenfoot prints the marker once with a displayed sequence that may be
    lower than the one from before the restore. The runner instead passes
    only the bytes written after the pre-restore log boundary, and sets
    ``package`` to the menu package id captured while the kit was still on
    that baseline. ``package is None`` skips the package check. An empty
    package rejects every line, so a missing baseline id cannot match a
    stale or candidate marker.
    """
    accepted: list[tuple[str, str]] = []
    for seq, pkg in READY_LINE.findall(text or ""):
        if int(seq) <= after_seq:
            continue
        if package is not None and pkg != package:
            continue
        accepted.append((seq, pkg))
    if not accepted:
        if package == "":
            return False, "no baseline menu package to match"
        return False, "no new FES_MENU_READY line for the restored package"
    seq, pkg = accepted[-1]
    return True, f"FES_MENU_READY seq={seq} package={pkg}"


def _status_faulted(doc: object) -> bool:
    menu = _menu(doc)
    if menu is None:
        return False
    live = menu.get("live")
    if not isinstance(live, dict):
        return False
    return live.get("faulted") is True or live.get("recovery_abandoned") is True


def judge(docs: list[object], serial_text: str = "", *, after_seq: int = 0,
          package: str | None = None, serial_if_not_ready: bool = False) -> tuple[bool, str]:
    """Status JSON first. A sample that was read and is not ready fails closed.

    The serial marker covers a missing status only, unless
    ``serial_if_not_ready`` is set. The fes.menu smoke sets that while it
    waits for the first present: a readable ``displayed_sequence`` of 0 is
    the menu still starting, and a ``FES_MENU_READY`` line written after
    that check's own log boundary is enough. A faulted or abandoned sample
    stays a failure. The caller must already have dropped bytes from before
    the boundary.
    """
    ready, detail = statuses_settled(docs)
    if any(_status_faulted(doc) for doc in docs):
        return False, "faulted or abandoned menu status"
    if ready:
        return True, detail
    if any(_scanout_mismatched(doc) for doc in docs):
        return False, detail  # LAN-663: a mismatched scanout is never covered by the serial marker
    if any(isinstance(doc, dict) for doc in docs) and not serial_if_not_ready:
        return False, detail
    if serial_text:
        return serial_ready(serial_text, after_seq=after_seq, package=package)
    return False, detail


def _load_statuses(path: Path) -> list[object]:
    docs: list[object] = []
    for line in path.read_text(errors="replace").splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            docs.append(json.loads(line))
        except json.JSONDecodeError:
            docs.append(None)
    return docs


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--statuses", type=Path, help="JSON lines of runtime status samples")
    parser.add_argument("--serial", type=Path, help="console or supervisor log text")
    parser.add_argument("--after-seq", type=int, default=0,
                        help="ignore FES_MENU_READY lines at or below this sequence")
    parser.add_argument("--package", default=None,
                        help="accept only this restored baseline menu package id")
    parser.add_argument("--serial-if-not-ready", action="store_true",
                        help="accept a serial marker when status was read but is not ready")
    args = parser.parse_args(argv)
    docs = _load_statuses(args.statuses) if args.statuses and args.statuses.is_file() else []
    serial_text = ""
    if args.serial and args.serial.is_file():
        serial_text = args.serial.read_text(errors="replace")
    ready, detail = judge(docs, serial_text, after_seq=args.after_seq, package=args.package,
                          serial_if_not_ready=args.serial_if_not_ready)
    print(detail)
    return 0 if ready else 1


if __name__ == "__main__":
    sys.exit(main())
