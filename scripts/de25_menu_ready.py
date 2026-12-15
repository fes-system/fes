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


def statuses_settled(docs: list[object]) -> tuple[bool, str]:
    """True when two ready polls are stable or the sequence advanced.

    Not-ready samples are skipped. The latest two ready polls decide.
    """
    ready: list[int] = []
    for doc in docs:
        seq = ready_sequence(doc)
        if seq is not None:
            ready.append(seq)
    if len(ready) < 2:
        return False, "fewer than two ready status polls"
    previous, current = ready[-2], ready[-1]
    if current < previous:
        return False, f"displayed_sequence went from {previous} to {current}"
    return True, f"displayed_sequence {previous} then {current}"


def serial_ready(text: str) -> tuple[bool, str]:
    """True when the console text contains a menu-ready line."""
    found = READY_LINE.findall(text or "")
    if not found:
        return False, "no FES_MENU_READY line"
    seq, package = found[-1]
    return True, f"FES_MENU_READY seq={seq} package={package}"


def judge(docs: list[object], serial_text: str = "") -> tuple[bool, str]:
    """Status JSON first. A sample that was read and is not ready fails closed.

    The serial marker covers a missing status only. An old console line must
    not override a status the kit just returned.
    """
    ready, detail = statuses_settled(docs)
    if ready:
        return True, detail
    if any(isinstance(doc, dict) for doc in docs):
        return False, detail
    if serial_text:
        return serial_ready(serial_text)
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
    args = parser.parse_args(argv)
    docs = _load_statuses(args.statuses) if args.statuses and args.statuses.is_file() else []
    serial_text = ""
    if args.serial and args.serial.is_file():
        serial_text = args.serial.read_text(errors="replace")
    ready, detail = judge(docs, serial_text)
    print(detail)
    return 0 if ready else 1


if __name__ == "__main__":
    sys.exit(main())
