#!/usr/bin/env python3
"""zx_drv.py KIT OUT: ZX81-family DE25 game-acceptance driver (adapted from the Atari ST corpus driver,
docs/validation/2026-11-29-de25-atari-st-game-acceptance/kit/st_drv.py) through the hil-de25-core.sh private host
(C_API, default 127.0.0.1:19789) on Kit D25. Adds `zx` (ZX81 key names and shifted keys) and `play` (a closed-loop
controller from zxlive/slicer_ctl/quack_ctl/maths_ctl on the live HDMI capture, cropped to the 256x192 picture).
Reads JSON commands appended to OUT/commands.jsonl, acks to OUT/acks.jsonl. The host owns the kit lease for the
session; on quit, error, SIGTERM or 30 min idle it stops the session. Never prints a token.
ops: launch game_id | stop | session | key k [mods] [hold] | down k | up k | type text | joy b [hold] | jdown b | jup b |
     mouse dx dy [buttons] [n] [gap] | insert game_id media_id | click [button] | dclick | grab name | video_start name s | video_stop |
     audio_start name | audio_stop | sleep s | zx keys... | play module seconds crop args | quit"""
import json, os, signal, subprocess, sys, time, urllib.request, urllib.error, hashlib
from pathlib import Path
KIT, OUT = sys.argv[1], Path(sys.argv[2]); OUT.mkdir(parents=True, exist_ok=True); (OUT/'fr').mkdir(exist_ok=True)
API = os.environ.get('C_API', 'http://127.0.0.1:19789'); TARGET = {'D25': 'de25', 'A': 'dev', 'B': 'kit2'}[KIT]; FOGCAST = os.environ['C_FOGCAST']
VIDEO = {'D25': '/dev/v4l/by-id/fes-ms2109-hil', 'A': '/dev/v4l/by-id/fes-shadowcast-hil', 'B': '/dev/v4l/by-id/fes-4kpro-hil'}[KIT]
AUDIO = {'D25': 'hw:CARD=MS2109,DEV=0', 'A': 'hw:CARD=S3', 'B': 'hw:CARD=D4KPRO'}[KIT]
CMDS, ACKS, LOG = OUT/'commands.jsonl', OUT/'acks.jsonl', (OUT/'driver.log').open('a'); CMDS.touch()
HID = {**{chr(97+i): 4+i for i in range(26)}, **{str(i): 0x1e+i-1 for i in range(1, 10)}, '0': 0x27, 'enter': 0x28, 'esc': 0x29,
       'backspace': 0x2a, 'tab': 0x2b, 'space': 0x2c, '-': 0x2d, '=': 0x2e, '[': 0x2f, ']': 0x30, '\\': 0x31, ';': 0x33, "'": 0x34,
       '`': 0x35, ',': 0x36, '.': 0x37, '/': 0x38, **{f'f{i}': 0x3a+i-1 for i in range(1, 11)}, 'delete': 0x4c, 'right': 0x4f,
       'left': 0x50, 'down': 0x51, 'up': 0x52, 'help': 0x44, 'undo': 0x45, 'lctrl': 0xe0, 'lshift': 0xe1, 'lalt': 0xe2, 'rshift': 0xe5}
SHIFTED = dict(zip('!@#$%^&*()_+{}|:"~<>?', '1234567890-=[]\\;\'`,./'))
JOY = {'up': 100, 'down': 101, 'left': 102, 'right': 103, 'fire': 104, 'b': 105, 'start': 106, 'select': 107}
class Term(BaseException): pass
signal.signal(signal.SIGTERM, lambda *a: (_ for _ in ()).throw(Term()))
def log(*p):
    l = time.strftime('%F %T ') + ' '.join(map(str, p)); print(l, flush=True); LOG.write(l+'\n'); LOG.flush()
def req(method, path, body=None, timeout=420):
    data = json.dumps(body).encode() if body is not None else None
    r = urllib.request.Request(API+path, data=data, method=method, headers={'Content-Type': 'application/json'} if data else {})
    o = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    try:
        return json.loads(o.open(r, timeout=timeout).read() or b'{}')
    except urllib.error.HTTPError as e:
        raise RuntimeError(f'{method} {path}: HTTP {e.code} {e.read()[:300].decode(errors="replace")}')
def ev(device, kind, action, code, value=0, player=0):
    return req('POST', '/api/v1/session/input/event', {'event': {'Player': player, 'Device': device, 'Kind': kind, 'Action': action, 'Code': code, 'Value': value}}, 20)
def key(k, down): ev(0, 0, 1 if down else 0, 0x1000 + HID[k])
def tap(k, mods=(), hold=0.08, gap=0.12):
    for m in mods: key(m, True)
    key(k, True); time.sleep(hold); key(k, False)
    for m in reversed(mods): key(m, False)
    time.sleep(gap)
def mouse(dx, dy, b): ev(2, 4, 3, b, __import__('struct').unpack('<i', __import__('struct').pack('<HH', dx & 0xffff, dy & 0xffff))[0])
def capture(args, dest, t=20):
    for i in range(4):
        cmd = ['timeout', '-k', '5', str(t), 'ffmpeg', '-loglevel', 'error', '-y', '-f', 'v4l2'] + (['-input_format', 'mjpeg'] if i % 2 else []) + ['-i', VIDEO, *args, str(dest)]
        if subprocess.run(cmd, capture_output=True).returncode == 0 and dest.exists() and dest.stat().st_size > 2000: return True
        time.sleep(1)
    return False
state = {'video': None, 'audio': None, 'live': False}
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
ZXKEY = {'Return': 'enter', 'shift': 'lshift', 'space': 'space'}
def zx_press(keys, hold=0.08):
    """Press ZX keys (EightyOne/xdotool names) together for `hold` seconds; logs the down and up times."""
    ks = [ZXKEY.get(k, k) for k in keys]
    td = time.monotonic()
    for k in ks: key(k, True)
    time.sleep(max(0.0, hold - (time.monotonic() - td)))
    for k in reversed(ks): key(k, False)
    state.setdefault('presses', []).append({'keys': keys, 'down': round(td - state.get('play_t0', 0), 4), 'up': round(time.monotonic() - state.get('play_t0', 0), 4)})
def run(op):
    n = op['op']
    if n == 'launch':
        t0 = time.monotonic(); r = req('POST', '/api/v1/session/launch', {'game_id': op['game_id'], 'target': TARGET}); state['live'] = True
        return {'seconds': round(time.monotonic()-t0, 1), 'reply': {k: r.get(k) for k in ('state', 'session_id', 'generation', 'target', 'game_id') if k in r}}
    if n == 'stop':
        t0 = time.monotonic(); r = req('POST', '/api/v1/session/stop', {'target': TARGET}); state['live'] = False
        return {'seconds': round(time.monotonic()-t0, 1), 'reply': {k: r.get(k) for k in ('state', 'reason') if k in r}}
    if n == 'session': return req('GET', '/api/v1/session', timeout=30)
    if n == 'key': tap(op['k'], tuple(op.get('mods', ())), op.get('hold', 0.08)); return {}
    if n in ('down', 'up'): key(op['k'], n == 'down'); return {}
    if n == 'type':
        for c in op['text']:
            if c == ' ': tap('space')
            elif c == '\n': tap('enter')
            elif c.isupper(): tap(c.lower(), ('lshift',))
            elif c in SHIFTED: tap(SHIFTED[c], ('lshift',))
            else: tap(c)
            time.sleep(op.get('gap', 0.12))
        return {}
    if n == 'joy':
        ev(1, 1, 1, JOY[op['b']], 0, op.get('player', 0)); time.sleep(op.get('hold', 0.1)); ev(1, 1, 0, JOY[op['b']], 0, op.get('player', 0)); return {}
    if n in ('jdown', 'jup'): ev(1, 1, 1 if n == 'jdown' else 0, JOY[op['b']], 0, op.get('player', 0)); return {}
    if n == 'mouse':
        for _ in range(op.get('n', 1)): mouse(op.get('dx', 0), op.get('dy', 0), op.get('buttons', 0)); time.sleep(op.get('gap', 0.02))
        return {}
    if n == 'click':
        b = op.get('button', 1); mouse(0, 0, b); time.sleep(op.get('hold', 0.1)); mouse(0, 0, 0); return {}
    if n == 'dclick':
        for _ in range(2): mouse(0, 0, 1); time.sleep(0.07); mouse(0, 0, 0); time.sleep(0.09)
        return {}
    if n == 'grab':
        d = OUT/'fr'/f"{op['name']}.png"; ok = capture(['-vf', 'select=gte(n\\,10)', '-frames:v', '1'], d)
        return {'ok': ok, 'sha256': hashlib.sha256(d.read_bytes()).hexdigest() if ok else None}
    if n == 'video_start':
        raw = OUT/f"{op['name']}.mkv"
        state['video'] = (raw, subprocess.Popen(['timeout', '-k', '5', str(int(op['s'])+30), 'ffmpeg', '-loglevel', 'error', '-y', '-f', 'v4l2', '-i', VIDEO, '-t', str(op['s']), '-vf', 'scale=640:360', '-r', str(op.get('fps', 60)), '-c:v', 'libx264', '-preset', 'ultrafast', '-crf', '23', str(raw)], stderr=(OUT/f"{op['name']}-ffmpeg.txt").open('w')))
        return {'file': raw.name}
    if n == 'video_stop':
        if not state['video']: return {}
        raw, p = state['video']; state['video'] = None
        try: p.wait(timeout=900)
        except subprocess.TimeoutExpired: p.kill()
        return {'file': raw.name, 'bytes': raw.stat().st_size if raw.exists() else 0}
    if n == 'audio_start':
        wav = OUT/f"{op['name']}.wav"
        state['audio'] = (wav, subprocess.Popen(['timeout', '-k', '5', str(op.get('s', 900)), 'ffmpeg', '-loglevel', 'error', '-y', '-f', 'alsa', '-ac', '2', '-ar', '48000', '-i', AUDIO, str(wav)]))
        return {'file': wav.name}
    if n == 'audio_stop':
        if not state['audio']: return {}
        wav, p = state['audio']; state['audio'] = None; p.send_signal(signal.SIGINT)
        try: p.wait(timeout=20)
        except subprocess.TimeoutExpired: p.kill()
        return {'file': wav.name, 'bytes': wav.stat().st_size if wav.exists() else 0}
    if n == 'insert':
        t0 = time.monotonic(); p = subprocess.run([FOGCAST, '--api', API, '--json', 'insert-library-disk', op['game_id'], op['media_id']], capture_output=True, text=True, timeout=500)
        return {'rc': p.returncode, 'seconds': round(time.monotonic()-t0, 1), 'out': p.stdout[-700:], 'err': p.stderr[-300:]}
    if n == 'sleep': time.sleep(op['s']); return {}
    if n == 'zx':
        for item in op['keys']:
            ks = item if isinstance(item, list) else [item]
            zx_press(ks, op.get('hold', 0.12)); time.sleep(op.get('gap', 0.35))
        return {}
    if n == 'play':
        import importlib, zxlive
        if state['video']: raise RuntimeError('video recorder still running')
        d = OUT/'play'/op['name']; d.mkdir(parents=True, exist_ok=True)
        rec = str(d/'live.gray') if op.get('record_window') else None
        t0 = time.monotonic(); state['play_t0'] = t0; state['presses'] = []
        (d/'snaps').mkdir(exist_ok=True)
        src = zxlive.FrameSource(zxlive.v4l2_cmd(VIDEO, op['crop']), record=rec, window=op.get('record_window'), t0=t0,
                                 snap_dir=str(d/'snaps'), snap_every=op.get('snap_every', 2))
        try:
            mod = importlib.import_module(op['module'])
            res = mod.play(src, zx_press, t0 + op['seconds'], dict(op.get('args', {}), out=str(d), t0=t0))
        finally:
            src.close()
        meta = {'frames': src.n, 'seconds': round(time.monotonic() - t0, 2), 'presses': state['presses'],
                'rec_t': [round(x - t0, 4) for x in src.rec_times]}
        (d/'play.json').write_text(json.dumps({'op': op, 'result': res, **meta}, indent=1))
        return {'result': res, 'frames': src.n, 'seconds': meta['seconds']}
    if n == 'cli':
        t0 = time.monotonic(); p = subprocess.run([FOGCAST, '--api', API, '--json', *op['args']], capture_output=True, text=True, timeout=600)
        return {'rc': p.returncode, 'seconds': round(time.monotonic()-t0, 1), 'out': p.stdout[-1500:], 'err': p.stderr[-400:]}
    if n == 'get': return req('GET', op['path'], timeout=60)
    if n == 'post': return req('POST', op['path'], op.get('body', {}), timeout=op.get('timeout', 420))
    if n == 'put': return req('PUT', op['path'], op.get('body', {}), timeout=60)
    raise RuntimeError(f'unknown op {n}')
def main():
    done, idle = 0, time.monotonic()
    try:
        while True:
            lines = CMDS.read_text().splitlines()
            if done >= len(lines):
                if time.monotonic() - idle > 2700: raise RuntimeError('no command for 45 minutes')
                time.sleep(0.3); continue
            line = lines[done]; done += 1
            if not line.strip(): continue
            op = json.loads(line)
            if op['op'] == 'quit': ACKS.open('a').write(json.dumps({'n': done, 'op': 'quit'})+'\n'); break
            log('run', done, line)
            try: a = run(op)
            except Exception as e: a = {'error': f'{type(e).__name__}: {e}'}
            log('done', done, json.dumps(a)[:500]); ACKS.open('a').write(json.dumps({'n': done, 'op': op['op'], 't': time.strftime('%T'), 'result': a})+'\n'); idle = time.monotonic()
    finally:
        for f in ('video_stop', 'audio_stop'):
            try: run({'op': f})
            except Exception as e: log('cleanup', f, e)
        if state['live']:
            try: log('cleanup stop', json.dumps(run({'op': 'stop'})))
            except Exception as e: log('cleanup stop FAILED', e)
main()
