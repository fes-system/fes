#!/usr/bin/env python3
"""VBE on Kit D25's pc386, inside a hil-de25-core.sh operator hold (#2217).

For one claimed pc386 package it imports the `vbe` game drive (its SHA-256 and 260/16/63 geometry pinned),
makes a pc386 entry, launches it and waits for FreeDOS's C:\\>. Then:

- Fractint (banked): `fractint video=SF6`, the SuperVGA/VESA autodetect 800x600x256 mode, which draws through
  VBE bank switching. The drive adds the stock FRACTINT.CFG the zip lacks (a sidecar), so Fractint starts
  without its missing-config notice. It waits until the Mandelbrot set stops changing and fills the picture
  with colour.
  Tab must show `Video: 800x600x256`: Fractint's status screen, in text mode. Esc must return to graphics
  with the picture as it was, restored through the banked window (textsafe). Esc, Esc, y exits to DOS.
- Duke Nukem 3D (VESA 2.0 at 640x480, its linear framebuffer): `duke3d`. Build stops with a VESA error at
  the DOS prompt if the mode cannot be set. Here the attract sequence must play: colourful frames that change,
  with no DOS prompt.

Every grab is kept. It stops the session at the end and writes vbe-<model>.json.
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

SHA256 = "fa02bcf63511704a6c4137dde489cbd10f486573c2388aac10c0186722a76bfc"
CYLINDERS = 260


def colourful(frame: Path) -> float:
    """The share of sampled pixels that are neither near-black nor grey: a drawn picture, not text or blank."""
    data = rgb(frame)
    n = hits = 0
    for i in range(0, len(data) - 2, 3 * 11):
        n += 1
        r, g, b = data[i], data[i + 1], data[i + 2]
        hits += max(r, g, b) > 48 and max(r, g, b) - min(r, g, b) > 40
    return hits / n if n else 0.0


def dos_prompt(text: str) -> bool:
    return re.search(r"(?im)^\s*c[1i:][\\/n].{0,12}[>_]", text) is not None


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    for name in ("--api", "--fogcast", "--target-id", "--model"):
        ap.add_argument(name, required=True)
    ap.add_argument("--package", type=Path, required=True)
    ap.add_argument("--drive", type=Path, required=True)
    ap.add_argument("--out", type=Path, required=True)
    ap.add_argument("--video", default="/dev/v4l/by-id/fes-ms2109-hil")
    args = ap.parse_args()
    args.out.mkdir(parents=True, exist_ok=True)
    result = {"drive_sha256": SHA256, "package_id": args.package.stem, "model": args.model, "checks": {},
              "pass": False}
    smoke = Smoke(args, result)
    try:
        with args.drive.open("rb") as stream:
            require(args.drive.stat().st_size == CYLINDERS * 16 * 63 * 512 and
                    hashlib.file_digest(stream, "sha256").hexdigest() == SHA256, "vbe drive identity mismatch")
        installed = smoke.cli("core-install", str(args.package))
        require(installed.get("package_id") == smoke.package, "installed pc386 package ID mismatch")
        disk = smoke.cli("core-hard-disk-install", str(args.drive.resolve(strict=True)))
        require(disk.get("media_id") == SHA256, "imported vbe drive differs from its pinned SHA-256")
        entry = smoke.cli("core-entry", f"D25 pc386 VBE {args.model} {smoke.run_id}", smoke.package, "hard-disk",
                          SHA256)
        game = entry["game_id"]
        smoke.cli("core-disk-geometry", game, smoke.package, SHA256, f"{CYLINDERS}/16/63")
        smoke.record("vbe_disk", {"game_id": game, "sha256": SHA256, "geometry": f"{CYLINDERS}/16/63"})
        smoke.boot(game, "freedos")

        # ---- Fractint, banked -------------------------------------------------------------------------
        smoke.command("cd \\fractint")
        smoke.command("fractint video=sf6")  # key names are case-insensitive (check_vidmode_keyname)
        start = time.monotonic()
        last = []

        def drawn(frame):
            share = colourful(frame)
            last.append(rgb(frame))
            if share < 0.30 or len(last) < 2:
                return None
            delta = frame_delta(last[-2], last[-1])
            return {"colourful": round(share, 3), "delta": round(delta, 5)} if delta is not None and \
                delta < 0.002 else None

        mandel = smoke.wait_for("fractint-mandel", drawn, 240)
        smoke.record("fractint_drawn", {**mandel, "seconds": round(time.monotonic() - start, 1)})
        picture = last[-1]

        smoke.keys("tab")
        time.sleep(2.5)

        def status(frame):
            text = tesseract(frame, 6)
            match = re.search(r"video\W*(\d{3,4})\s*[x×]\s*(\d{3,4})\s*[x×]\s*(\d+)", text, re.I)
            return {"video": "x".join(match.groups()), "text": text[match.start():match.start() + 80]} \
                if match else None

        tab = smoke.wait_for("fractint-tab", status, 20)
        smoke.record("fractint_status", tab)
        require(tab["video"] == "800x600x256", f"Fractint reports {tab['video']}, not 800x600x256")

        smoke.keys("escape")
        time.sleep(3.0)
        back = smoke.frame("fractint-restored")
        restored = frame_delta(picture, rgb(back))
        smoke.record("fractint_restored", {"frame": back.name, "delta": None if restored is None else
                                           round(restored, 5), "colourful": round(colourful(back), 3)})
        require(restored is not None and restored < 0.02, f"the picture did not come back after Tab: {restored}")

        # Esc from the picture opens the main menu, where y is the Extended Options hotkey; Esc on the menu
        # asks "Exit from Fractint (y/n)?", and only that prompt takes y.
        smoke.keys("escape")
        time.sleep(2.0)
        smoke.keys("escape")
        time.sleep(2.0)

        def exit_prompt(frame):
            text = tesseract(frame, 6)
            return {"text": " ".join(text.split())[:120]} if re.search(r"exit\s+from\s+fractint", text, re.I) \
                else None

        smoke.record("fractint_exit_prompt", smoke.wait_for("fractint-exit-prompt", exit_prompt, 20))
        smoke.keys("y")
        time.sleep(3.0)

        def at_dos(frame):
            return {"text": "C:\\>"} if dos_prompt(tesseract(frame, 11)) else None

        smoke.record("fractint_exit", smoke.wait_for("fractint-exit", at_dos, 30))

        # ---- Duke Nukem 3D, VESA 2.0 at 640x480 ---------------------------------------------------------
        smoke.command("cd \\duke3d")
        smoke.command("duke3d")
        start = time.monotonic()
        time.sleep(15)
        frames = []
        for i in range(8):
            frame = smoke.frame(f"duke3d-{i:02d}")
            text = tesseract(frame, 11)
            require(not re.search(r"vesa|not\s+supported|error", text, re.I) or colourful(frame) > 0.2,
                    f"Duke Nukem 3D reported a video error: {text[:200]}")
            require(not dos_prompt(text), "Duke Nukem 3D returned to DOS")
            frames.append((frame, colourful(frame), rgb(frame)))
            if i in (2, 5):
                smoke.keys("enter")
            time.sleep(4)
        deltas = [frame_delta(a[2], b[2]) or 0.0 for a, b in zip(frames, frames[1:])]
        shares = [share for _, share, _ in frames]
        smoke.record("duke3d", {"colourful": [round(s, 3) for s in shares], "deltas": [round(d, 4) for d in deltas],
                                "seconds": round(time.monotonic() - start, 1),
                                "frames": [f.name for f, _, _ in frames]})
        require(sum(s > 0.15 for s in shares) >= 4, "Duke Nukem 3D drew too few colourful frames")
        require(sum(d > 0.01 for d in deltas) >= 3, "Duke Nukem 3D's picture did not move")
        result["pass"] = True
    except Exception as exc:
        result["error"] = str(exc)
        print(f"vbe hold failed: {exc}", flush=True)
    finally:
        if smoke.launched:
            try:
                smoke.stop("vbe_stop")
            except Exception as exc:
                result["cleanup_error"] = str(exc)
        (args.out / f"vbe-{args.model}.json").write_text(json.dumps(result, indent=2) + "\n")
    return 0 if result["pass"] else 1


if __name__ == "__main__":
    sys.exit(main())
