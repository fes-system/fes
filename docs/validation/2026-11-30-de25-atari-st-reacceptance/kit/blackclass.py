#!/usr/bin/env python3
"""blackclass.py MKV...: per recording, frames and black frames (peak luma <= 7, #2453), and black runs split into
those within 600 frames of a long (60+ frame) run, as at a launch or Stop, and isolated ones. Frame indices only."""
import subprocess, sys
for v in sys.argv[1:]:
    out = subprocess.run(["ffmpeg", "-v", "error", "-i", v, "-vf", "signalstats,metadata=print:key=lavfi.signalstats.YMAX:file=-",
                          "-f", "null", "-"], capture_output=True, text=True).stdout
    ys = [int(float(l.split("=")[1])) for l in out.splitlines() if "YMAX" in l]
    runs, s = [], None
    for i, y in enumerate(ys + [255]):
        if y <= 7 and s is None: s = i
        elif y > 7 and s is not None: runs.append((s, i - s)); s = None
    longs = [r for r in runs if r[1] >= 60]
    iso = [r for r in runs if r[1] < 60 and all(abs(r[0] - l[0]) > 600 for l in longs)]
    print("%s frames %d black %d runs %d long %d isolated %d %s" % (v.rsplit("/", 1)[1], len(ys), sum(r[1] for r in runs),
          len(runs), len(longs), len(iso), [(a, n) for a, n in iso][:30]))
