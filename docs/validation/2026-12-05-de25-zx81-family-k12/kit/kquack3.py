#!/usr/bin/env python3
"""kquack2.py SNAPDIR REFDIR: Quack! game states from Kit D25 snapshots (256x192 PGM, open-ROM display).

States come from pixel signatures taken from three reference kit snapshots in REFDIR (front.pgm, taptofly.pgm,
gameover.pgm), not from an ink count, because the open ROM's grey graphic characters differ from Sinclair's:
- front end: the bottom text row (y 184-191) matches front.pgm's (the in-game row reads WWW.BOBS-STUFF.CO.UK);
- TAP TO FLY / GAME OVER: the message box (x 80-176, y 72-96) matches the reference at >= 97% of pixels;
- hiscore: the HISCORE digit block (x 224-255, y 144-175) on TAP TO FLY screens, which show no pipes; a change
  there means a game scored a new best.
Counts entries into each state; a game is a TAP TO FLY entry, a death a GAME OVER entry."""
import glob, json, os, sys
W = 256
def load(p):
    d = open(p, 'rb').read(); return d[-W * 192:]
def bits(fr, x0, x1, y0, y1): return bytes(1 if fr[y * W + x] < 128 else 0 for y in range(y0, y1) for x in range(x0, x1))
def match(a, b): return sum(1 for u, v in zip(a, b) if u == v) / len(a)
snaps, refs = sys.argv[1], sys.argv[2]
# The run's own first snapshot is the front end (a fresh load): its grey dither samples in the run's own
# crop phase, which a reference from another claim's crop does not (K12: 79% against K2's reference).
FIRST = sorted(glob.glob(os.path.join(snaps, 'snap-*.pgm')), key=lambda f: float(os.path.basename(f)[5:-4]))[0]
FRONT = bits(load(FIRST), 0, W, 184, 192)
BOX = {k: bits(load(os.path.join(refs, f'{k}.pgm')), 80, 176, 72, 96) for k in ('taptofly', 'gameover')}
def t_of(f): return float(os.path.basename(f)[5:-4])
seq = []
for f in sorted(glob.glob(os.path.join(snaps, 'snap-*.pgm')), key=t_of):
    fr = load(f)
    if match(bits(fr, 0, W, 184, 192), FRONT) >= 0.97: st = 'front'
    else:
        box = bits(fr, 80, 176, 72, 96)
        st = next((k for k, v in BOX.items() if match(box, v) >= 0.97), 'play')
    seq.append((t_of(f), st, bits(fr, 224, 256, 144, 176).hex() if st == 'taptofly' else None))
entries = {}
for (ta, a, _), (tb, b, _) in zip(seq, seq[1:]):
    if a != b: entries[b] = entries.get(b, 0) + 1
his = []
for t, st, h in seq:
    if h and (not his or his[-1][1] != h): his.append((t, h))
print(json.dumps({'snapshots': len(seq), 'first_t': seq[0][0] if seq else None, 'last_t': seq[-1][0] if seq else None,
                  'entries': entries, 'hiscore_signatures': len(his), 'hiscore_change_times': [round(t, 1) for t, _ in his[1:]],
                  'states': {s: sum(1 for x in seq if x[1] == s) for s in ('front', 'taptofly', 'play', 'gameover')}}))
