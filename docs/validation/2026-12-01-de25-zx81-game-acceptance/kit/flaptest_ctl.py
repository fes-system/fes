#!/usr/bin/env python3
"""flaptest_ctl.py (kit2 diagnostic): does a Quack! flap register on Kit D25? Taps Space every `start_gap` s until
`start_s`, then every `period` s with `hold`; logs the duck's top y (dark pixels in its columns 30-48, y 8-165)
for every frame to flaptest.jsonl, with each tap time."""
import json, os, threading, time
W = 256
def duck_top(fr):
    ys = [y for y in range(8, 166) for x in range(30, 48) if fr[y * W + x] < 128]
    return min(ys) if ys else None
def play(src, press, deadline, args):
    log = open(os.path.join(args['out'], 'flaptest.jsonl'), 'a'); t0 = args.get('t0', 0.0)
    n, last, taps = 0, 0.0, 0
    while time.monotonic() < deadline:
        r = src.next(n, 0.5)
        if not r: continue
        n, t, fr = r
        now = time.monotonic(); el = now - t0
        gap = args.get('start_gap', 1.5) if el < args.get('start_s', 20) else args.get('period', 0.4)
        tap = now - last >= gap
        if tap:
            threading.Thread(target=press, args=(['space'], args.get('hold', 0.12)), daemon=True).start()
            last = now; taps += 1
        log.write(json.dumps({'t': round(el, 3), 'y': duck_top(fr), 'tap': tap}) + '\n')
    log.flush()
    return {'taps': taps}
