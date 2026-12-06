#!/usr/bin/env python3
"""quack_ctl.py: closed-loop player for Bob's Stuff Quack! (TS1500 16K), a tap-to-flap game.

The duck flies at a fixed x (about pixels 30-48); pipes scroll in from the
right and reach the top border and the ground (y 168); a tap lifts the duck.
Each frame: pipe columns are those dark at y=2; the duck is the dark pixels in
its columns that are not pipe columns; the target is the middle of the gap of
the nearest pipe whose right edge is still ahead of the duck's tail. A tap is
sent when the duck's top is below the target (with a short refractory time).
Outside a game (front end, TAP TO FLY, GAME OVER) it taps every few seconds.

The score is the large digit block at the top right: its pixels are compared
with the block seen at the start of each game; a change means a point.

play(src, press, deadline, args) returns a summary; args: out, t0, gain.
"""
import json, os, time

W = 256
DUCK_X = (30, 48)
GROUND = 166


def analyse(fr):
    def dark(x, y):
        return fr[y * W + x] < 128
    pipes = [x for x in range(0, 220) if dark(x, 2) and dark(x, 20)]
    groups = []
    for x in pipes:
        if groups and x - groups[-1][1] <= 2:
            groups[-1][1] = x
        else:
            groups.append([x, x])
    gaps = []
    for x0, x1 in groups:
        if x1 - x0 < 6:
            continue
        x = (x0 + x1) // 2
        run, best, start = 0, (0, 0, 0), 0
        for y in range(0, GROUND):
            if not dark(x, y) and not dark(min(x1, x0 + 2), y):
                if run == 0:
                    start = y
                run += 1
                if run > best[0]:
                    best = (run, start, y)
            else:
                run = 0
        if best[0] >= 24:
            gaps.append((best[1], best[2], x0 - 5, x1 + 5))
    ys = []
    for x in range(*DUCK_X):
        inside = [g for g in gaps if g[2] <= x <= g[3]]
        lo, hi = (inside[0][0] + 1, inside[0][1]) if inside else (8, GROUND)
        if any(g[2] <= x <= g[3] for g in gaps) or not any(x0 - 5 <= x <= x1 + 5 for x0, x1 in groups):
            ys.extend(y for y in range(lo, hi) if dark(x, y))
    duck = (min(ys), max(ys)) if ys else None
    gap = next((g for g in gaps if g[3] >= DUCK_X[0]), None)
    score = bytes(1 if dark(x, y) else 0 for y in range(8, 40) for x in range(224, 256))
    in_game = sum(score) > 0
    return duck, gap, score, in_game, groups


def play(src, press, deadline, args):
    log = open(os.path.join(args['out'], 'quack-ctl.jsonl'), 'a')
    t0 = args.get('t0', 0.0)

    def L(**kw):
        kw['t'] = round(time.monotonic() - t0, 3)
        log.write(json.dumps(kw) + '\n')
        log.flush()

    import threading
    n = 0
    last_tap = 0.0
    last_idle_tap = 0.0
    stats = {'games': 0, 'max_score_changes': 0, 'taps': 0, 'deaths': 0}
    game_score0 = None
    score_changes = 0
    last_score = None
    last_duck = None
    last_pipes = 0.0
    quiet_until = 0.0
    still = 0
    prev_duck_y = None
    lead = args.get('lead', 6)
    while time.monotonic() < deadline:
        r = src.next(n, 0.5)
        if not r:
            continue
        n, t, fr = r
        duck, gap, score, in_game, groups = analyse(fr)
        now = time.monotonic()
        if duck:
            still = still + 1 if duck == last_duck else 0
            last_duck = duck
        if score != last_score:
            if last_score is not None and in_game and game_score0 is not None:
                score_changes += 1
            last_score = score
        if groups:
            last_pipes = now
        if now < quiet_until:
            continue
        if now - last_pipes > 3.0 and now - last_idle_tap > 2.5 and not groups:
            threading.Thread(target=press, args=(['space'], 0.1), daemon=True).start()
            last_idle_tap = now
            stats['taps'] += 1
            continue
        if not gap and not groups and duck and still > 90:
            # frozen picture: game over or front end; tap to go on
            if now - last_idle_tap > 2.5:
                threading.Thread(target=press, args=(['space'], 0.1), daemon=True).start()
                last_idle_tap = now
                stats['taps'] += 1
            continue
        if not duck:
            if now - last_idle_tap > 2.5:
                threading.Thread(target=press, args=(['space'], 0.1), daemon=True).start()
                last_idle_tap = now
            continue
        top = duck[0]
        target = 72 if not gap else (gap[0] + gap[1]) // 2 - 8
        vy = 0 if prev_duck_y is None else top - prev_duck_y
        prev_duck_y = top
        limit = (gap[1] if gap else 120) - args.get('margin', 10)
        dec = duck[1] + lead >= limit and vy >= 0 and now - last_tap > args.get('refractory', 0.25)
        if args.get('trace'):
            L(ev='f', top=top, bot=duck[1], target=target, gap=gap, tap=dec)
        if dec:
            threading.Thread(target=press, args=(['space'], 0.06), daemon=True).start()
            last_tap = now
            stats['taps'] += 1
        if still == 120:
            quiet_until = now + args.get('frontend_wait', 14)
            stats['deaths'] += 1
            L(ev='still', duck=duck, score_changes=score_changes)
            score_changes = 0
    L(ev='end', **stats)
    return stats
