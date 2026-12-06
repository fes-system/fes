#!/usr/bin/env python3
"""cases.py HOLD RUN [CASES]: the ZX81-family corpus inside one Kit D25 operator hold (zx_drv.py).

For each case and run: a fresh library entry with the tape as its cassette, launch, LOAD, a 20 s cadence video,
the scripted or closed-loop play (the same pattern or controller as the EightyOne reference), Stop, then a relaunch
of the same entry: cold boot grab, LOAD again, grab, Stop. Calibrates the picture crop per video standard first
(PRINT of 32 X's). Writes HOLD/cases.json as it goes and leaves the hold running (quit is sent by hand). HOLD/PAUSE stops it before the next case. Prints no ROM or media identity.
"""
import json, os, subprocess, sys, time
from pathlib import Path

H = Path(sys.argv[1]); RUN = sys.argv[2]
ONLY = sys.argv[3].split(',') if len(sys.argv) > 3 else None
K = Path("/data/de25-zx81-corpus/kit2"); P = Path('/data/de25-zx81-corpus/private')
OUT = H / 'cases.json'
state = json.loads(OUT.read_text()) if OUT.exists() else {'entries': {}, 'crop': {}, 'runs': {}}


def save():
    OUT.write_text(json.dumps(state, indent=1))


def cmd(*ops):
    out = subprocess.run([str(K / 'cmd.py'), str(H), *map(json.dumps, ops)], capture_output=True, text=True,
                         check=True).stdout
    return [json.loads(l) for l in out.splitlines() if l.strip()]


def one(op):
    return cmd(op)[-1].get('result', {})


def cli(*args):
    a = one({'op': 'cli', 'args': list(args)})
    if a.get('rc') != 0:
        raise SystemExit(f'cli {args[0]} rc={a.get("rc")}: {a.get("out", "")[:300]} {a.get("err", "")[:200]}')
    return json.loads(a['out'])


def note(*m):
    line = time.strftime('%T ') + ' '.join(map(str, m))
    print(line, flush=True)
    with open(H / 'cases.log', 'a') as f:
        f.write(line + '\n')


pk = {}
for line in (H / 'packages').read_text().splitlines():
    slug, path, sha = line.split()
    pk[slug] = Path(path).stem
MODEL = {'zx81': 'fes.zx81-zx81', 'zx80': 'fes.zx81-zx80', 'ts1000': 'fes.zx81-ts1000', 'ts1500': 'fes.zx81-ts1500'}
LOAD81 = ['j', ['shift', 'p'], ['shift', 'p'], 'Return']
LOAD80 = ['w', 'Return']
CASES = {
    'z1': ('zx81', 'tetris1k.p', 'pattern'), 'z2': ('zx81', 'slicer1k.p', 'slicer'),
    'z3': ('ts1000', 'tetris1k.p', 'pattern'), 'z4': ('ts1000', 'slicer1k.p', 'slicer'),
    'z5': ('ts1500', 'quack.p', 'quack'), 'z6': ('zx80', 'cmwd-add.o', 'maths'),
    # Controller tuning only, never a corpus case: sweep the slicer crossing hold from row 1.
    'p2': ('zx81', 'slicer1k.p', 'slicer-probe'),
    # Controller tuning only: sweep the slicer crossing hold from row 1 on the NTSC TS1000.
    'p4': ('ts1000', 'slicer1k.p', 'slicer-probe'),
    # Controller tuning only: the Z2 setup under another key, so a tuning run never stands in for Z2.
    't2': ('zx81', 'slicer1k.p', 'slicer'),
}
CS = {'zx81': str(K / 'open81.cs'), 'ts1000': str(K / 'open81.cs'), 'ts1500': str(K / 'open81.cs'),
      'zx80': str(K / 'open80.cs')}
PERIOD = {'zx81': 0.08, 'zx80': 0.08, 'ts1000': 4 / 59.94, 'ts1500': 4 / 59.94}

media = state.setdefault('media', {})


def media_id(name):
    if name not in media:
        media[name] = cli('core-media-install', str(P / name))['media_id']
        save()
    return media[name]


def entry(key, model, tape):
    if key not in state['entries']:
        args = [f'ZX corpus {key} {RUN}', pk[MODEL[model]]]
        if tape:
            args += ['cassette', media_id(tape)]
        state['entries'][key] = cli('core-entry', *args)['game_id']
        save()
    return state['entries'][key]


def launch(gid, tape=None):
    r = one({'op': 'launch', 'game_id': gid})
    time.sleep(20)
    if tape:
        # the ZX81-family .p goes in live, as the conformance does; the ZX80 .o is the entry's cassette
        r = {'launch': r, 'change_tape': one({'op': 'cli', 'args': ['change-tape', media_id(tape)]})}
        time.sleep(3)
    s = one({'op': 'session'})
    return {'launch': r, 'session': {k: s.get(k) for k in ('state', 'game_id', 'units', 'media') if k in s}}


def stop():
    r = one({'op': 'stop'})
    time.sleep(5)
    s = one({'op': 'session'})
    return {'stop': r, 'after': s.get('state')}


# Geometry every good calibration has measured on this 720p output (K10): a dropped key in the calibration line
# (one X short, or no NEWLINE) shifts sx or zeroes sy and misaligns every read that follows (K12, K12s3).
SX, SY = 3.0039, 2.9891


def calib_ok(c):
    return c.get('sx') is not None and c.get('sy') is not None and abs(c['sx'] - SX) < 0.02 and abs(c['sy'] - SY) < 0.02


def calibrate(model):
    if model in state['crop']:
        return state['crop'][model]
    tries = []
    for attempt in range(3):
        gid = entry(f'cal-{model}-{attempt}' if attempt else f'cal-{model}', model, None)
        rec = {'launch': launch(gid)}
        cmd({'op': 'zx', 'keys': ['p', ['shift', 'p']] + ['x'] * 32 + [['shift', 'p'], 'Return'], 'gap': 0.25})
        time.sleep(3)
        name = f'cal-{model}' + (f'-{attempt}' if attempt else '')
        one({'op': 'grab', 'name': name})
        c = subprocess.run(['python3', str(K / 'calib.py'), str(H / 'fr' / f'{name}.png')], capture_output=True,
                           text=True)
        rec['calib'] = json.loads(c.stdout) if c.returncode == 0 else {'error': c.stderr[-400:]}
        rec['stop'] = stop()
        tries.append(rec)
        if calib_ok(rec['calib']):
            break
        note('calibration rejected', model, attempt, {k: rec['calib'].get(k) for k in ('sx', 'sy', 'ink_x')})
    else:
        if model == 'ts1000' and state['crop'].get('ts1500'):
            # The TS1500 crop (same NTSC geometry), moved by where this model's own paper edge sits: the paper
            # is found even when the typed line drops keys, and the picture can sit a few pixels apart (K12s6).
            crop = list(state['crop']['ts1500'])
            own, ref = rec['calib'].get('paper'), state['runs'].get('cal-ts1500', {}).get('calib', {}).get('paper')
            if own and ref:
                crop[0] += own[0] - ref[0]
                crop[1] += own[1] - ref[1]
            rec['calib_rejected'] = {'tries': len(tries), 'used': 'ts1500 crop moved by the paper offset',
                                     'paper_offset': [own[0] - ref[0], own[1] - ref[1]] if own and ref else None}
            rec['calib']['crop'] = crop
        else:
            raise RuntimeError(f'{model}: no calibration with sx {SX} and sy {SY} in {len(tries)} tries')
    rec['tries'] = len(tries)
    state['crop'][model] = rec['calib'].get('crop')
    state['runs'][f'cal-{model}'] = rec
    save()
    note('calibrated', model, rec['calib'])
    return state['crop'][model]


def run_case(case, r):
    key = f'{case}r{r}'
    if key in state['runs'] and state['runs'][key].get('done'):
        return
    model, tape, kind = CASES[case]
    if kind == 'maths':
        # Z6 runs from the analysis host (z6manual.py CLAIM RUN): the plan's 5 minutes of play, decoded with the
        # open ZX80 character set there. K9 ran it here with a 60 s controller that read no sums.
        raise ValueError('z6 is z6manual.py, not cases.py')
    crop = state['crop'].get(model) or state['crop'].get('zx81')
    gid = entry(key, model, tape)
    rec = {'case': case, 'run': r, 'model': model, 'game_id': gid, 'package_id': pk[MODEL[model]],
           'started': time.strftime('%FT%T%z')}
    state['runs'][key] = rec
    save()
    note('start', key)
    live = tape if model != 'zx80' else None
    rec['launch'] = launch(gid, live)
    one({'op': 'grab', 'name': f'{key}-boot'})
    cmd({'op': 'zx', 'keys': LOAD80 if model == 'zx80' else LOAD81})
    time.sleep(12 if model != 'ts1500' else 20)
    one({'op': 'grab', 'name': f'{key}-loaded'})
    if kind == 'maths':
        cmd({'op': 'zx', 'keys': ['r', 'Return']})
        time.sleep(3)
    rec['video'] = cmd({'op': 'video_start', 'name': f'{key}-cadence', 's': 20})[-1].get('result')
    time.sleep(22)
    rec['video_stop'] = one({'op': 'video_stop'})
    time.sleep(2)
    if kind == 'pattern':
        play = {'op': 'play', 'name': key, 'module': 'pattern_ctl', 'seconds': 330, 'crop': crop, 'snap_every': 1, 'record_window': [60, 80],
                'args': {'pattern': 'oqoopwppp', 'gap': 0.45, 'hold': 0.1}}
    else:
        if kind == 'slicer':
            # Per-model controller and hold: SLICER_CTL_TS1000 / SLICER_HOLD_TS1000 override SLICER_CTL / SLICER_HOLD.
            ctl = os.environ.get('SLICER_CTL_' + model.upper(), os.environ.get('SLICER_CTL', 'slicer3_ctl'))
            hold = float(os.environ.get('SLICER_HOLD_' + model.upper(), os.environ.get('SLICER_HOLD', '2.0')))
            play = {'op': 'play', 'name': key, 'module': ctl, 'seconds': 336, 'crop': crop, 'snap_every': 5,
                    'record_window': [60, 80],
                    'args': {'charset': CS[model], 'period': PERIOD[model], 'die_at': 60, 'min_w': 4, 'settle': 3,
                             'hold': hold}}
        elif kind == 'slicer-probe':
            probe = [float(h) for h in os.environ.get('SLICER_PROBE', '1.0,1.25,1.5,1.75,2.0').split(',')]
            play = {'op': 'play', 'name': key, 'module': os.environ.get('SLICER_PROBE_CTL', 'slicer3_ctl'), 'seconds': 420,
                    'crop': crop, 'snap_every': 5,
                    'args': {'charset': CS[model], 'period': PERIOD[model], 'die_at': 1, 'min_w': 4, 'settle': 3,
                             'probe': probe, 'probe_n': int(os.environ.get('SLICER_PROBE_N', '8'))}}
        elif kind == 'quack':
            play = {'op': 'play', 'name': key, 'module': 'quack5d_ctl', 'seconds': 800, 'crop': crop, 'snap_every': 1, 'record_window': [300, 320],
                    'args': {'after_death': 14, 'front_returns': 1}}
        else:
            raise AssertionError(kind)
    rec['audio'] = one({'op': 'audio_start', 'name': f'{key}-play', 's': play['seconds'] + 60})
    rec['play'] = one(play)
    rec['audio_stop'] = one({'op': 'audio_stop'})
    one({'op': 'grab', 'name': f'{key}-end'})
    rec['stop'] = stop()
    rec['relaunch'] = launch(gid, live)
    one({'op': 'grab', 'name': f'{key}-relaunch-boot'})
    cmd({'op': 'zx', 'keys': LOAD80 if model == 'zx80' else LOAD81})
    time.sleep(12 if model != 'ts1500' else 20)
    if kind == 'maths':
        cmd({'op': 'zx', 'keys': ['a', 'Return']})
        time.sleep(3)
    one({'op': 'grab', 'name': f'{key}-relaunch-loaded'})
    rec['stop2'] = stop()
    rec['done'] = time.strftime('%FT%T%z')
    save()
    note('done', key, json.dumps(rec['play'])[:300])


for m in ('zx81', 'ts1500', 'ts1000'):
    calibrate(m)
if ONLY == ['cal']:
    raise SystemExit(0)
order = ONLY or ['z1', 'z2', 'z3', 'z4', 'z5']
SKIP = set(filter(None, os.environ.get('SKIP', '').split(',')))
PAUSE = H / 'PAUSE'   # a safe point: touch it and the next case does not start (no log matching)
for r in range(1, 1 + int(os.environ.get('REPS', '2'))):
    for case in order:
        if f'{case}r{r}' in SKIP:   # done in an earlier claim of the same packages (a paused run resumed)
            continue
        if PAUSE.exists():
            note('paused before', case, r)
            raise SystemExit(3)
        try:
            run_case(case, r)
        except Exception as e:
            note('case failed', case, r, repr(e))
            try:
                stop()
            except Exception:
                pass
note('all cases done')
