#!/usr/bin/env python3
"""Walk the #2451 slice 3 sweep outward from k=0 on Kits A and B.

Each round runs the next k on each side (minus, then plus) on the kits whose
walk on that side is still open. A kit's verdict rows (status, ERR, byte
preflight) are compared with the same rows of its k=0 passing frame; any
difference ends that kit's walk on that side (the point goes to review).
Stops at |k| = 12. Then k=0 again on both kits. Writes walk.jsonl.
"""
import json, subprocess, sys, time
from pathlib import Path
H = Path("/home/deano/fes-hil/fes-sdram-s2-hil")
REF = {"A": H / "ramtest-kitA-20261201T110354Z/capture-009.png",
       "B": H / "ramtest-kitB-20261201T110354Z/capture-009.png"}
ROWS = ((0, 35), (70, 35), (145, 35))  # status, ERR, byte preflight (y, height)
LAT = (715, 45)  # "SD F <min>": first-word minimum only; the max varies run to run

def sample(k): return 14167 + round(k * 10000 / 24)

def crop(png, y, h, w=1440):
    return subprocess.run(["ffmpeg", "-loglevel", "error", "-i", str(png), "-vf", f"crop={w}:{h}:240:{y}",
                           "-f", "rawvideo", "-pix_fmt", "gray", "-"], capture_output=True, check=True).stdout

def alike(a, b):
    # Kit B's capture adds noise of a few levels; a changed glyph moves
    # hundreds of pixels by more than 64.
    return len(a) == len(b) and not any(abs(x - y) > 64 for x, y in zip(a, b))

def last_frame(label, kit):
    log = (H / f"sweep-{kit}-{label}.log").read_text()
    d = Path(next(l.split(" ", 3)[3] for l in log.splitlines() if l.startswith("HIL STARTED")))
    return sorted(d.glob("capture-*.png"))[-1], "\"restored\": true" in log

def built(k):
    rows = [json.loads(l) for l in (H / "sweep-builds.jsonl").read_text().splitlines() if l.startswith("{")]
    return next((r["exit"] for r in rows if r["point"] == f"k{k:+d}"), None)

def run(label, s, kits):
    subprocess.run([str(H / "sweep_round_2451.sh"), label, str(s), " ".join(kits)], check=True)
    out = {}
    for kit in kits:
        frame, restored = last_frame(label, kit)
        same = all(alike(crop(frame, y, h), crop(REF[kit], y, h)) for y, h in ROWS)
        lat12 = alike(crop(frame, *LAT, w=260), crop(REF[kit], *LAT, w=260))
        out[kit] = {"verdict_rows_match_pass": same, "latency_row_matches_k0": lat12,
                    "frame": str(frame), "restored": restored}
        if not restored:
            raise SystemExit(f"kit {kit} not restored after {label}")
    return out

open_sides = {(kit, side): True for kit in "AB" for side in (-1, 1)}
log = H / "walk.jsonl"
for step in range(2, 13):
    for side in (-1, 1):
        k = side * step
        kits = [kit for kit in "AB" if open_sides[(kit, side)]]
        if not kits:
            continue
        while built(k) is None:
            time.sleep(30)
        if built(k) != 0:
            for kit in kits:
                open_sides[(kit, side)] = False
            log.open("a").write(json.dumps({"k": k, "s": sample(k), "not_measurable": "build failed"}) + "\n")
            continue
        result = run(f"k{k:+d}", sample(k), kits)
        for kit, r in result.items():
            if not r["verdict_rows_match_pass"]:
                open_sides[(kit, side)] = False
        log.open("a").write(json.dumps({"k": k, "s": sample(k), "kits": result}) + "\n")
    if not any(open_sides.values()):
        break
result = run("k+0-last", sample(0), ["A", "B"])
log.open("a").write(json.dumps({"k": 0, "s": sample(0), "last": True, "kits": result}) + "\n")
print("WALK DONE", json.dumps(open_sides and {f"{k}{s:+d}": v for (k, s), v in open_sides.items()}))
