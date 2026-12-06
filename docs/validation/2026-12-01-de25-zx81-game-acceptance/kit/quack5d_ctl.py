#!/usr/bin/env python3
"""quack5d_ctl.py (kit2): Quack! player for Kit D25, a bang-bang controller tuned from the flaptest probes on the
kit (a Space tap every 0.2 s climbs, every 0.4 s sinks). Uses quack_ctl.analyse for the duck and the pipe gap.

- Front end (more than front_ink dark samples, as zxstate.py classifies it): tap every frontend_gap s.
- No duck, or a picture unchanged for still_s (TAP TO FLY, GAME OVER): tap every idle_gap s.
- After each of the first front_returns deaths: no taps for after_death s, so the game returns to its front end.
  After later deaths: a tap restart_wait s after GAME OVER, so play goes on without the front end.
- Flight starts only after a tap on a still screen, so a static TAP TO FLY is not taken for a death.
- In flight: tap when the duck's top is below the target (the gap's middle minus `above`), at most every
  `min_gap` s.
Returns the tap count and the deaths seen (a still picture after flight)."""
import json, os, threading, time
from quack_ctl import analyse, W


def play(src, press, deadline, args):
    log = open(os.path.join(args['out'], 'quack5-ctl.jsonl'), 'a')
    t0 = args.get('t0', 0.0)
    n, last_tap, last_change, prev = 0, 0.0, time.monotonic(), None
    stats = {'taps': 0, 'stills': 0}
    flying = False
    armed = False      # a tap was sent on a still screen (TAP TO FLY): the next motion is flight
    quiet_until = 0.0

    def tap(hold):
        threading.Thread(target=press, args=(['space'], hold), daemon=True).start()
        stats['taps'] += 1

    while time.monotonic() < deadline:
        r = src.next(n, 0.5)
        if not r:
            continue
        n, t, fr = r
        now = time.monotonic()
        if now < quiet_until:
            prev = fr
            continue
        if prev is None or fr != prev:
            last_change = now
        prev = fr
        ink = sum(1 for i in range(0, W * 192, 7) if fr[i] < 128)
        if ink > args.get('front_ink', 1380):
            if now - last_tap > args.get('frontend_gap', 1.5):
                tap(args.get('idle_hold', 0.15)); last_tap = now
            continue
        duck, gap, score, in_game, groups = analyse(fr)
        if duck is None or now - last_change > args.get('still_s', 1.5):
            if flying:
                stats['stills'] += 1
                log.write(json.dumps({'t': round(now - t0, 2), 'ev': 'still'}) + '\n'); log.flush()
                flying = armed = False
                if stats['stills'] <= args.get('front_returns', 1 << 30):
                    quiet_until = now + args.get('after_death', 14)   # left alone, the game goes back to its front end
                    continue
                last_tap = now - args.get('idle_gap', 2.0) + args.get('restart_wait', 1.5)   # restart from GAME OVER
                continue
            if now - last_tap > args.get('idle_gap', 2.0):
                tap(args.get('idle_hold', 0.15)); last_tap = now; armed = True
            continue
        if not armed:
            continue
        flying = True
        target = ((gap[0] + gap[1]) // 2 if gap else 80) - args.get('above', 6)
        if duck[0] > target and now - last_tap >= args.get('min_gap', 0.2):
            tap(args.get('flap_hold', 0.08)); last_tap = now
    log.write(json.dumps({'t': round(time.monotonic() - t0, 2), 'ev': 'end', **stats}) + '\n'); log.flush()
    return stats
