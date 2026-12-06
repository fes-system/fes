"""tetobj.py RUN...: the 1K Tetris objective from a run's 1 s snapshots (256x192), self-referenced, no digit
decoding. Restart after a loss: the well (rows 8-183, x 8-63) loses more than 1792 dark pixels within 2 s, more
than the four full rows (4 x 448) any clear can remove. Line clear: the score field (top 8 rows, x 0-39) leaves
the run's first snapshot (score 0000) by more than 4 pixels."""
import os, sys, json
from PIL import Image
def field(im, box):
    x0, y0, x1, y1 = box; p = im.load()
    return [1 if p[x, y] < 128 else 0 for y in range(y0, y1) for x in range(x0, x1)]
out = {}
for r in sys.argv[1:]:
    fs = sorted(os.listdir(f'play/{r}/snaps')); ts = [float(f[5:-4]) for f in fs]
    ims = [Image.open(f'play/{r}/snaps/{f}') for f in fs]
    s0 = field(ims[0], (0, 0, 40, 8))
    scored = [sum(a != b for a, b in zip(field(im, (0, 0, 40, 8)), s0)) > 4 for im in ims]
    well = [sum(field(im, (8, 8, 64, 184))) for im in ims]
    restarts = [round(ts[i]) for i in range(2, len(ims)) if max(well[i-2:i]) - well[i] > 1792]
    restarts = [t for k, t in enumerate(restarts) if k == 0 or t - restarts[k-1] > 3]
    score_on = [round(ts[i]) for i in range(1, len(ims)) if scored[i] and not scored[i-1]]
    out[r] = {'snaps': len(ims), 'seconds': round(ts[-1] - ts[0]), 'restarts': len(restarts),
              'restart_t': restarts, 'score_left_zero_t': score_on, 'seconds_scored': sum(scored)}
    print(r, json.dumps(out[r]))
json.dump(out, open('tetobj.json', 'w'), indent=1)
