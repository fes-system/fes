#!/usr/bin/env python3
"""count_black.py RUNDIR: #2453 black-frame count for one Kit D25 claim.

A frame is black when its peak luma is 7 or below (the #2453 rule), measured
full range: each frame is scaled to full-range grey first, so limited-range
black (Y=16, which bare signalstats reports for a black RGB still or a TV-range
recording) counts as 0 and is not missed. Every PNG
under RUNDIR that is a full 1920x1080 HDMI capture counts (OCR crops and other
derived images are skipped); every .mkv recording counts frame by frame. A
capture ffmpeg cannot decode in full fails the count (exit 1) instead of
counting as not black. Prints JSON: the black stills, and per recording its
frame count, black frames and black runs (start frame, length).
"""
import json
import subprocess
import sys
from pathlib import Path

BLACK = 7


def peaks(path: Path) -> list[tuple[int, int, int]]:
    """(width, height, YMAX) per decoded frame; raises on any decode error."""
    r = subprocess.run(
        ["ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height",
         "-of", "csv=p=0", str(path)], capture_output=True, text=True, timeout=60)
    if r.returncode or not r.stdout.strip():
        raise ValueError(f"ffprobe: {r.stderr.strip()[-200:]}")
    w, h = (int(v) for v in r.stdout.strip().split(",")[:2])
    r = subprocess.run(
        ["ffmpeg", "-nostdin", "-v", "error", "-xerror", "-i", str(path), "-vf",
         "scale=out_range=full,format=gray,signalstats,metadata=print:key=lavfi.signalstats.YMAX:file=-", "-f", "null", "-"],
        capture_output=True, text=True, timeout=3600)
    ys = [int(float(line.split("=", 1)[1])) for line in r.stdout.splitlines() if "YMAX" in line]
    if r.returncode or not ys:
        raise ValueError(f"ffmpeg: {r.stderr.strip()[-200:] or 'no frames'}")
    return [(w, h, y) for y in ys]


def runs(ys: list[int]) -> list[tuple[int, int]]:
    out, start = [], None
    for i, y in enumerate(ys + [255]):
        if y <= BLACK and start is None:
            start = i
        elif y > BLACK and start is not None:
            out.append((start, i - start))
            start = None
    return out


root = Path(sys.argv[1])
stills, black, skipped, errors, videos = 0, [], 0, [], []
for p in sorted(root.rglob("*.png")):
    try:
        frames = peaks(p)
    except (ValueError, subprocess.TimeoutExpired) as e:
        errors.append({"file": str(p.relative_to(root)), "error": str(e)})
        continue
    w, h, y = frames[0]
    if (w, h) != (1920, 1080):
        skipped += 1
        continue
    stills += 1
    if y <= BLACK:
        black.append({"frame": str(p.relative_to(root)), "ymax": y})
for v in sorted(root.rglob("*.mkv")):
    try:
        ys = [y for _, _, y in peaks(v)]
    except (ValueError, subprocess.TimeoutExpired) as e:
        errors.append({"file": str(v.relative_to(root)), "error": str(e)})
        continue
    rs = runs(ys)
    videos.append({"file": str(v.relative_to(root)), "frames": len(ys), "black": sum(n for _, n in rs), "runs": rs})
print(json.dumps({"root": str(root), "rule": f"peak luma <= {BLACK} (#2453)", "stills": stills,
                  "derived_skipped": skipped, "black_stills": black, "recordings": videos, "errors": errors}, indent=2))
sys.exit(1 if errors else 0)
