#!/usr/bin/env python3
"""Windows 95 OSR2.5 on Kit D25's pc386 486SX, inside a hil-de25-core.sh operator hold (#2548 step 3).

It imports the win95-osr2 drive (its SHA-256 and 260/16/63 geometry pinned), makes a pc386 entry on the
claimed package, launches it, and waits for the drive's MS-DOS 7.1 prompt. Then it types `win` and grabs
HDMI until the desktop shows: at least 35% of the frame is the Windows 95 teal in two grabs in a row (the
icon labels OCR reads are recorded, not required: the text is small after scaling). Then Ctrl+Esc must open
the Start menu: OCR reads "Shut Down", or the picture changes and Esc puts it back. Every grab is kept.
It stops the session at the end, and writes win95.json.
"""
import argparse
import hashlib
import json
from pathlib import Path
import re
import sys
import time

from de25_conformance import frame_delta, rgb, tesseract
from de25_pc386_smoke import Smoke, require

SHA256 = "4365ef010f2a13e1f4f4fbf73eb50f8ff96904b9b47849364c95c0231a835c55"
CYLINDERS = 260
# The Windows 95 default desktop colour, RGB 0,128,128 in the guest's palette. The bench's frames read
# 85,170,170 from the VGA DAC at 6 bits; Kit D25's HDMI capture reads it as 62,203,198. So a wide band.
TEAL = ((0, 140), (100, 240), (100, 240))
ICONS = ("Recycle", "Computer", "Network", "Inbox", "Internet")


def teal_fraction(frame: Path) -> float:
    data = rgb(frame)
    n = hits = 0
    for i in range(0, len(data) - 2, 3 * 7):
        n += 1
        r, g, b = data[i], data[i + 1], data[i + 2]
        hits += TEAL[0][0] <= r <= TEAL[0][1] and TEAL[1][0] <= g <= TEAL[1][1] and TEAL[2][0] <= b <= TEAL[2][1] \
            and abs(g - b) < 30
    return hits / n if n else 0.0


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    for name in ("--api", "--fogcast", "--target-id"):
        ap.add_argument(name, required=True)
    ap.add_argument("--package", type=Path, required=True)
    ap.add_argument("--drive", type=Path, required=True)
    ap.add_argument("--out", type=Path, required=True)
    ap.add_argument("--video", default="/dev/v4l/by-id/fes-ms2109-hil")
    args = ap.parse_args()
    args.out.mkdir(parents=True, exist_ok=True)
    result = {"drive_sha256": SHA256, "package_id": args.package.stem, "checks": {}, "pass": False}
    smoke = Smoke(args, result)
    t = {}
    try:
        with args.drive.open("rb") as stream:
            require(args.drive.stat().st_size == CYLINDERS * 16 * 63 * 512 and
                    hashlib.file_digest(stream, "sha256").hexdigest() == SHA256, "win95-osr2 drive identity mismatch")
        installed = smoke.cli("core-install", str(args.package))
        require(installed.get("package_id") == smoke.package, "installed pc386 package ID mismatch")
        disk = smoke.cli("core-hard-disk-install", str(args.drive.resolve(strict=True)))
        require(disk.get("media_id") == SHA256, "imported win95-osr2 differs from its pinned SHA-256")
        entry = smoke.cli("core-entry", f"D25 pc386 Windows 95 {smoke.run_id}", smoke.package, "hard-disk", SHA256)
        game = entry["game_id"]
        smoke.cli("core-disk-geometry", game, smoke.package, SHA256, f"{CYLINDERS}/16/63")
        smoke.record("win95_disk", {"game_id": game, "sha256": SHA256, "geometry": f"{CYLINDERS}/16/63"})

        # Launch, as Smoke.boot does, but wait for the MS-DOS 7.1 prompt instead of FreeDOS's.
        smoke.launched = True
        t["launch"] = time.monotonic()
        response = smoke.host.req("/api/v1/session/launch", {"game_id": game, "target": "de25"}, timeout=180)
        require(response.get("state") == "active", f"launch failed: {response}")
        live = smoke.host.req("/api/v1/session")
        core = live.get("core_package") or {}
        require(live.get("state") == "active" and live.get("game_id") == game and
                live.get("target_id") == args.target_id and core.get("package_id") == smoke.package,
                f"expected the requested pc386 entry active: {live}")
        smoke.session = smoke.host.input_session()
        require(smoke.session, "pc386 HID session unavailable")

        def prompt(frame):
            text = tesseract(frame, 11)
            return {"session": live["id"]} if re.search(r"windows\s*95", text, re.I) and re.search(
                r"(?im)^\s*c[1i:][\\/n].{0,3}[>_]", text) else None

        smoke.record("dos_prompt", {**smoke.wait_for("dos", prompt, 120),
                                    "seconds_after_launch": round(time.monotonic() - t["launch"], 1)})

        smoke.command("win")
        t["win"] = time.monotonic()

        seen = []

        def desktop(frame):
            teal = teal_fraction(frame)
            seen.append(teal >= 0.35)
            if not (len(seen) >= 2 and seen[-1] and seen[-2]):
                return None
            text = tesseract(frame, 11)
            return {"teal": round(teal, 3), "icons": [word for word in ICONS if word.lower() in text.lower()]}

        found = smoke.wait_for("desktop", desktop, 240)
        smoke.record("desktop", {**found, "seconds_after_win": round(time.monotonic() - t["win"], 1)})
        time.sleep(10)
        settled = smoke.frame("desktop-settled")
        words = tesseract(settled, 11).lower()
        smoke.record("desktop_settled", {"teal": round(teal_fraction(settled), 3), "frame": settled.name,
                                         "icons": [word for word in ICONS if word.lower() in words]})

        smoke.keys("ctrl+escape")
        time.sleep(2.0)
        before = rgb(settled)

        def start_menu(frame):
            text = tesseract(frame, 11)
            words = [w for w in ("Shut Down", "Programs", "Settings", "Run") if w.lower() in text.lower()]
            delta = frame_delta(before, rgb(frame)) or 0.0
            return {"ocr": words, "delta": round(delta, 4)} if words or delta > 0.01 else None

        menu = smoke.wait_for("start-menu", start_menu, 20)
        smoke.keys("escape")
        time.sleep(2.0)
        closed = smoke.frame("start-menu-closed")
        back = frame_delta(before, rgb(closed))
        smoke.record("start_menu", {**menu, "closed_delta": None if back is None else round(back, 4)})
        require(menu["ocr"] or (back is not None and back < menu["delta"] / 2),
                "the Start menu was neither read nor closed back to the desktop")
        result["pass"] = True
    except Exception as exc:
        result["error"] = str(exc)
        print(f"win95 hold failed: {exc}", flush=True)
    finally:
        if smoke.launched:
            try:
                smoke.stop("win95_stop")
            except Exception as exc:
                result["cleanup_error"] = str(exc)
        (args.out / "win95.json").write_text(json.dumps(result, indent=2) + "\n")
    return 0 if result["pass"] else 1


if __name__ == "__main__":
    sys.exit(main())
