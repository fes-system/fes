#!/usr/bin/env python3
"""slicer5_ctl.py (kit): slicer4_ctl.py for the NTSC TS1000. Its 15 Hz bars move every second 30 fps capture
frame, so the tick phase cannot be seen and the calibration's zero-delay band starts early (K9 z4: R = 0.09 and 0.13 s,
the first zero, against a band out to 0.13 s). R is the middle of the zero-delay band instead of its first point.
slicer4_ctl.py (kit): slicer3_ctl.py that crosses only from the middle columns args mid (default [3, 6]): on Kit D25
the edge column (0) lost or stalled 96 of 144 crossings in z2r1 while column 4 crossed 4 of 5, so the player first steps
sideways in its empty row; and waits args respawn seconds (default 1.0) after a lost player before acting.
slicer3_ctl.py (kit): slicer2_ctl.py with the crossing hold args hold (ticks, default 2.0), the widest gap when
none is min_w wide, and args probe: sweep holds from row 1 and log where each crossing ends.
slicer2_ctl.py: slicer_ctl.py crossing only gaps at least args min_w cells wide (default 4) and
letting the player settle args settle ticks (default 3) before the next decision; the kit input path jitters by
about a tick at 30 fps. Otherwise as slicer_ctl.py: closed-loop player for Adrian Pilko's 1K Slicer (ZX81/TS1000).

Field: columns 0-9; bars on even rows 2-20 rotate one cell per game tick
(4 frames), alternating direction by row; the player sits in odd rows. A key
held at a tick acts at that tick: N moves the player one row down, Z/M one
column. Entering a solid cell loses the player. So crossing a bar is N held
over tick k (into the bar's gap) and tick k+1 (down to the empty row below),
released before tick k+2.

Ticks are numbered as the tracker sees bars shift; t(j) = a + j*P is fitted to
the observed shift times. R is the round trip between a key going down and
the frame that shows its effect: a press whose hold starts at t(k) - x is read
at tick k when R <= x < R + P. R is found with sideways moves in the empty top
row (no risk), sweeping x; then each crossing holds N from t(k) - R - P/2 to
t(k) - R + 3P/2.

play(src, press, deadline, args) runs until deadline and returns a summary.
press(keys, hold) sends one key press (blocking for hold seconds).
args: charset, period (guess), out, t0, die_at.
"""
import json, os, threading, time
import zxlive

V_INV, V = 59 + 128, 59
TXT = ' ' * 28 + '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ'


class Tracker:
    def __init__(self, src, glyphs, period):
        self.src, self.g, self.P = src, glyphs, period
        self.n = 0
        self.tick = 0
        self.obs = []            # (tick, time) since the last freeze
        self.segments = []       # earlier runs of ticks, for the pooled period
        self.bars, self.dirs = {}, {}
        self.player = None
        self.player_tick = 0
        self.lost = False
        self.t = 0.0

    def update(self, timeout=0.5):
        r = self.src.next(self.n, timeout)
        if not r:
            return False
        self.n, t, fr = r
        self.t = t
        W = zxlive.W

        def dark(row, col, y, x):
            return fr[(row * 8 + y) * W + col * 8 + x] < 128
        cur = {row: tuple(1 if dark(row, c, 3, 3) and dark(row, c, 0, 0) else 0 for c in range(10))
               for row in range(2, 21, 2)}
        shifted = False
        if not self.bars:
            self.bars = dict(cur)
        else:
            # A tick is when most bar rows show the same rotation of the last tick's patterns. A torn frame (some
            # rows old, some new, as a 50 fps grab of a 60 Hz picture gives) is not a tick. Directions are learnt
            # per row from the rotations seen.
            best_m, best_n, best_d = 0, 0, {}
            for m in (1, 2, 3):
                n, dd = 0, {}
                for row, pat in cur.items():
                    old = self.bars[row]
                    if pat == old:
                        continue
                    for d in ((self.dirs[row],) if row in self.dirs else (1, -1)):
                        k = (m * d) % 10
                        if old[k:] + old[:k] == pat:
                            n += 1
                            dd[row] = d
                            break
                if n > best_n:
                    best_m, best_n, best_d = m, n, dd
            if best_n >= 6:
                for row, d in best_d.items():
                    self.dirs[row] = d
                for row in cur:
                    d = self.dirs.get(row)
                    old = self.bars[row]
                    if row in best_d or d is None:
                        self.bars[row] = cur[row]
                    else:
                        k = (best_m * d) % 10
                        self.bars[row] = old[k:] + old[:k]
                self.tick += best_m - 1
                self.missed = getattr(self, 'missed', 0) + best_m - 1
                shifted = True
            elif best_n < 3 and sum(1 for r in cur if cur[r] != self.bars[r]) >= 6:
                self.bars = dict(cur)    # a new screen (restart or landing): take it as it is
        if shifted:
            if self.obs and t - self.obs[-1][1] > 3 * self.P:
                if len(self.obs) >= 8:
                    self.segments.append(self.obs)
                    self.segments = self.segments[-6:]
                self.obs = []                      # bars froze (a lost player): refit
            self.tick += 1
            self.obs.append((self.tick, t))
            self.obs = self.obs[-60:]
        # player: an inverse V (dark corner, light centre column of the V) in an odd row; text rows
        # have several lit cells, the player row has one
        found = None
        lost = False
        for row in range(1, 22, 2):
            if row == 21:   # the floor: lower half blocks; a landed player shows a dark top-left corner
                landed = sum(1 for c in range(10) if dark(row, c, 0, 0))
                if landed > getattr(self, 'landed', 0):
                    self.landings = getattr(self, 'landings', 0) + landed - getattr(self, 'landed', 0)
                self.landed = landed
                continue
            lit = [c for c in range(10) if any(dark(row, c, y, x) for y, x in ((0, 0), (2, 1), (4, 6), (6, 3)))]
            if len(lit) >= 4:
                lost = True
            elif lit and found is None:
                found = (row, lit[0])
        if found and found != self.player:
            self.player_tick = self.tick
        if found:
            self.player = found
        self.lost = lost
        return True

    def ready(self):
        return (len(self.obs) >= 8 and all(r in self.dirs for r in range(2, 21, 2))
                and self.t - self.obs[-1][1] < 2.5 * self.P)

    def fit(self):
        sxx = sxy = 0.0
        for seg in self.segments + [self.obs[-60:]]:
            if len(seg) < 8:
                continue
            mj = sum(j for j, _ in seg) / len(seg)
            mt = sum(t for _, t in seg) / len(seg)
            sxx += sum((j - mj) ** 2 for j, _ in seg)
            sxy += sum((j - mj) * (t - mt) for j, t in seg)
        if sxx > 200:
            self.P = sxy / sxx
        res = sorted(t - j * self.P for j, t in self.obs[-30:])
        self.a = res[len(res) // 2]
        return self.a

    def time_of(self, j):
        return self.a + j * self.P

    def next_after(self, t):
        return int((t - self.a) / self.P) + 1

    def pattern_at(self, row, j):
        p, d = self.bars[row], self.dirs[row]
        k = ((j - self.tick) * d) % 10
        return p[k:] + p[:k]


def play(src, press, deadline, args):
    g = zxlive.glyph_table(open(args['charset'], 'rb').read())
    tr = Tracker(src, g, args.get('period', 0.08))
    log = open(os.path.join(args['out'], 'slicer-ctl.jsonl'), 'a')
    t0 = args.get('t0', 0.0)

    def L(**kw):
        kw['t'] = round(time.monotonic() - t0, 3)
        log.write(json.dumps(kw) + '\n')
        log.flush()

    def pump(until):
        while time.monotonic() < until:
            tr.update(min(0.05, max(0.001, until - time.monotonic())))

    class _Th:
        def __init__(self, th):
            self.th = th

        def join(self, timeout=None):
            end = time.monotonic() + (timeout or 5)
            while self.th.is_alive() and time.monotonic() < end:
                tr.update(0.02)

    def send(start, hold, keys):
        pump(start)
        th = threading.Thread(target=press, args=(keys, hold), daemon=True)
        th.start()
        return _Th(th)

    end = time.monotonic() + 8
    while time.monotonic() < end and not tr.ready():
        tr.update()
    tr.fit()
    L(ev='start', period=round(tr.P, 5), ticks=tr.tick, player=tr.player)

    # --- calibrate R ------------------------------------------------------------------------
    P = tr.P
    xs = [i * P / 8 for i in range(0, 17)]
    results = []
    for x in xs:
        for attempt in range(3):
            pump(time.monotonic() + 0.3)
            if tr.player and tr.player[0] == 1 and not tr.lost and tr.ready():
                break
        if not (tr.player and tr.player[0] == 1):
            continue
        tr.fit()
        c0 = tr.player[1]
        key = ['m'] if c0 < 5 else ['z']
        k = tr.next_after(time.monotonic() + x + 2 * P)
        th = send(tr.time_of(k) - x, 0.85 * P, key)
        pump(tr.time_of(k) + 4 * P)
        th.join(1)
        moved_tick = tr.player_tick if tr.player and tr.player[1] != c0 else None
        results.append({'x': round(x, 4), 'k': k, 'm': moved_tick, 'd': (moved_tick - k) if moved_tick else None})
    hits = [r['x'] for r in results if r['d'] == 0]
    R = sorted(hits)[len(hits) // 2] if hits else args.get('R', 0.06)
    L(ev='calibrated', R=round(R, 4), period=round(tr.P, 5), sweep=results)

    def reset_to_top(until):
        """Lose the current player on purpose (enter a solid cell) to get a fresh one at the top."""
        while time.monotonic() < until:
            tr.update()
            if tr.lost:
                continue
            if tr.player and tr.player[0] == 1 and tr.ready():
                return True
            if tr.player and tr.player[0] > 1 and tr.ready():
                r, c = tr.player
                tr.fit()
                k0 = tr.next_after(time.monotonic() + R + tr.P)
                for k in range(k0, k0 + 20):
                    if all(tr.pattern_at(r + 1, k + i)[c] == 1 for i in (-1, 0, 1)):
                        send(tr.time_of(k) - R - tr.P / 2, 0.85 * tr.P, ['n']).join(1)
                        break
                pump(time.monotonic() + 1.0)
        return False

    min_w = args.get('min_w', 4)

    def gap_ahead(row, c, k0):
        """First gap at column c of a bar row from tick k0 at least min_w wide: (start tick, width)."""
        for k in range(k0, k0 + 40):
            if tr.pattern_at(row, k)[c] == 0 and tr.pattern_at(row, k - 1)[c] == 1:
                w = 0
                while w < 10 and tr.pattern_at(row, k + w)[c] == 0:
                    w += 1
                if w >= min_w:
                    return k, w
        best = (None, 0)
        for k in range(k0, k0 + 40):
            if tr.pattern_at(row, k)[c] == 0 and tr.pattern_at(row, k - 1)[c] == 1:
                w = 0
                while w < 10 and tr.pattern_at(row, k + w)[c] == 0:
                    w += 1
                if w > best[1]:
                    best = (k, w)
        return best

    dbg = {}

    def cross(r, c, delta, hold):
        tr.fit()
        P = tr.P
        s_, w = gap_ahead(r + 1, c, tr.next_after(time.monotonic() + R + 3 * P))
        if s_ is None:
            return None
        k = s_ + (w - 1) // 2 + int(round(delta))
        dbg.update(tick=tr.tick, bar=''.join(map(str, tr.bars[r + 1])), d=tr.dirs[r + 1], s=s_, k=k,
                   lead=round(tr.time_of(k) - time.monotonic(), 3), a=round(tr.a - t0, 3), nobs=len(tr.obs),
                   last_obs=round(tr.obs[-1][1] - t0, 3) if tr.obs else None)
        send(tr.time_of(k) - R - P / 2, hold * P, ['n']).join(2)
        pump(tr.time_of(k + 2) + R)
        return w

    delta = args.get('delta_ticks', 0)
    L(ev='delta', delta=delta)

    stats = {'crossings': 0, 'deaths': 0, 'bottoms': 0, 'max_row': 0, 'deliberate_death': False,
             'R': round(R, 4), 'delta': round(delta, 4)}
    die_at = deadline - args.get('die_at', 40)
    reset_to_top(deadline)
    if args.get('probe'):
        results = []
        for h in args['probe']:
            for _ in range(args.get('probe_n', 6)):
                if not reset_to_top(time.monotonic() + 15):
                    continue
                pump(time.monotonic() + 0.5)
                if not (tr.player and tr.player[0] == 1) or tr.lost:
                    continue
                r, c = tr.player
                w = cross(r, c, delta, h)
                rows = []
                end = time.monotonic() + 1.5
                lost = False
                while time.monotonic() < end:
                    tr.update()
                    lost |= tr.lost
                    if tr.player and (not rows or rows[-1] != tr.player[0]):
                        rows.append(tr.player[0])
                res = {'hold': h, 'w': w, 'rows': rows, 'lost': lost}
                results.append(res)
                L(ev='probe', **res)
        return {'probe': results}
    while time.monotonic() < deadline:
        tr.update()
        if tr.lost:
            stats['deaths'] += 1
            L(ev='lost', player=tr.player)
            while tr.lost and time.monotonic() < deadline:
                tr.update()
            pump(min(deadline, time.monotonic() + args.get('respawn', 1.0)))
            continue
        if not tr.player or not tr.ready():
            continue
        r, c = tr.player
        stats['max_row'] = max(stats['max_row'], r)
        if time.monotonic() > die_at and not stats['deliberate_death']:
            stats['deliberate_death'] = True
            L(ev='deliberate', player=[r, c])
            reset_to_top(time.monotonic() + 5)
            continue
        lo, hi = args.get('mid', [3, 6])
        if not lo <= c <= hi:
            tr.fit()
            k = tr.next_after(time.monotonic() + R + 2 * tr.P)
            send(tr.time_of(k) - R - tr.P / 2, 0.85 * tr.P, ['m'] if c < lo else ['z']).join(1)
            pump(tr.time_of(k + 2) + R)
            stats['steps'] = stats.get('steps', 0) + 1
            continue
        w = cross(r, c, delta, args.get('hold', 2.0))
        before = stats['bottoms']
        stats['bottoms'] = getattr(tr, 'landings', 0)
        ok = bool(tr.player and tr.player[0] == r + 2 and not tr.lost) or (r + 2 > 20 and stats['bottoms'] > before)
        if r + 2 > 20 and stats['bottoms'] > before:
            L(ev='bottom', landed=getattr(tr, 'landed', 0))
            tr.player = None
        stats['crossings'] += ok
        pump(time.monotonic() + args.get('settle', 3) * tr.P)
        L(ev='cross', frm=[r, c], w=w, now=tr.player, ok=ok, lost=tr.lost, dbg=dict(dbg))
    stats['period'] = round(tr.P, 5)
    stats['missed_ticks'] = getattr(tr, 'missed', 0)
    stats['dir_flips'] = getattr(tr, 'flips', 0)
    L(ev='end', **stats)
    return stats
