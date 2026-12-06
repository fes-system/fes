#!/usr/bin/env python3
"""z6manual.py CLAIM RUN: the K7 driver (z6manual_k7.py) for any claim; z6manual_k2.py with at least 5 minutes of play (sums answered right and wrong in turn
until 300 s after RUN) and the 20 s cadence capture taken while answers are typed. Z6 on Kit D25 driven from the analysis host: each screen is a hold grab, cropped and
point-sampled to 256x192 on Powerboat (ffmpeg neighbor), decoded here with the open ZX80 character set; answers
are typed through the hold's zx op. Writes z6-RUN.json next to this script's runs."""
import json, re, subprocess, sys, time, os
CLAIM, RUN = sys.argv[1], sys.argv[2]
HOLD = f'/data/de25-zx81-corpus/{CLAIM}/hold'
KIT = '/data/claude-zx81corpus/eightyone'
OUT = os.environ.get('Z6_OUT', os.getcwd())   # analysis-host directory for grabs and the run JSON
def ssh(c): return subprocess.run(['ssh', 'powerboat', c], capture_output=True, text=True, check=True).stdout
def op(*ops):
    q = ' '.join("'" + json.dumps(o) + "'" for o in ops)
    out = ssh(f'cd /data/de25-zx81-corpus && kit2/cmd.py {CLAIM}/hold {q}')
    return [json.loads(l) for l in out.splitlines() if l.strip()]
def screen(name):
    op({'op': 'grab', 'name': name})
    ssh(f'cd {HOLD}/fr && ffmpeg -v error -y -i {name}.png -vf "crop=768:576:577:286,scale=256:192:flags=neighbor,format=gray" {name}.pgm')
    subprocess.run(['scp', '-q', f'powerboat:{HOLD}/fr/{name}.pgm', f'{OUT}/{name}.pgm'], check=True)
    out = subprocess.run(['docker', 'run', '--rm', '--network', 'none', '-v', f'{OUT}:/o', '-v', f'{KIT}/kit:/k:ro',
                          '-v', f'{KIT}/cs:/cs:ro', 'fes-eightyone-wine:3', 'python3', '/k/zxstate.py', 'grid', f'/o/{name}.pgm',
                          '/cs/open80.cs', '--zx80'], capture_output=True, text=True, check=True).stdout
    return [l[1:-1] for l in out.splitlines()]
def typ(v):
    keys = [['shift', 'j'] if ch == '-' else ch for ch in str(v)] + ['Return']
    op({'op': 'zx', 'keys': keys, 'gap': 0.4})
    time.sleep(1.5)
pk = {l.split()[0]: l.split()[1].rsplit('/', 1)[1][:-6] for l in ssh(f'cat {HOLD}/packages').splitlines()}
st = json.loads(ssh(f'cat {HOLD}/cases.json'))
mid = st.get('media', {}).get('cmwd-add.o')
if not mid:
    mid = json.loads(op({'op': 'cli', 'args': ['core-media-install', '/data/de25-zx81-corpus/private/cmwd-add.o']})[-1]['result']['out'])['media_id']
rec = {'run': RUN}
g = json.loads(op({'op': 'cli', 'args': ['core-entry', f'ZX corpus {CLAIM} z6 r{RUN}', pk['fes.zx81-zx80'], 'cassette', mid]})[-1]['result']['out'])['game_id']
rec['game_id'] = g
rec['launch'] = op({'op': 'launch', 'game_id': g}, {'op': 'sleep', 's': 20})[0]['result']
op({'op': 'zx', 'keys': ['w', 'Return']}, {'op': 'sleep', 's': 12})
rec['loaded'] = [l for l in screen(f'm{RUN}-loaded') if l.strip()][:3]
op({'op': 'zx', 'keys': ['r', 'Return']}, {'op': 'sleep', 's': 3})
rec['audio'] = op({'op': 'audio_start', 'name': f'z6r{RUN}-play', 's': 420})[-1].get('result')
t_run = time.monotonic()
rec['answers'] = []
i = 0
while time.monotonic() - t_run < 300 or i < 2:
    kind = 'right' if i % 2 == 0 else 'wrong'
    s = '\n'.join(screen(f'm{RUN}-{i:02d}-q'))
    m = re.search(r'WHAT IS \((-?\d+)([+-])(\d+)I\) \+ \((-?\d+)([+-])(\d+)I\)', s)
    if not m:
        rec['answers'].append({'i': i, 'kind': kind, 'error': 'no sum', 'screen': s.splitlines()}); break
    a, bs, b, c, ds, d = m.groups()
    E = int(a) + int(c); F = int(b) * (1 if bs == '+' else -1) + int(d) * (1 if ds == '+' else -1)
    re_ans = E if kind == 'right' else E + 1
    if i == 2:
        # cadence: 20 s of video while this sum is answered and the next one appears
        rec['video'] = op({'op': 'video_start', 'name': f'z6r{RUN}-cadence', 's': 20})[-1].get('result')
    typ(re_ans); typ(F); time.sleep(2)
    if i == 2:
        op({'op': 'zx', 'keys': ['Return']}); time.sleep(16)
        rec['video_stop'] = op({'op': 'video_stop'})[-1].get('result')
        rec['answers'].append({'i': i, 'kind': kind, 'sum': m.group(0), 'expected': [E, F], 'answered': [re_ans, F], 'screen_after': 'in cadence video'})
        i += 1
        continue
    after = [l.strip() for l in screen(f'm{RUN}-{i:02d}-a') if l.strip()]
    rec['answers'].append({'i': i, 'kind': kind, 'sum': m.group(0), 'expected': [E, F], 'answered': [re_ans, F], 'screen_after': after,
                           't': round(time.monotonic() - t_run, 1)})
    op({'op': 'zx', 'keys': ['Return']}); time.sleep(2)
    i += 1
rec['play_seconds'] = round(time.monotonic() - t_run, 1)
rec['audio_stop'] = op({'op': 'audio_stop'})[-1].get('result')
rec['stop'] = op({'op': 'stop'}, {'op': 'sleep', 's': 5}, {'op': 'session'})[-1]['result'].get('state')
op({'op': 'launch', 'game_id': g}, {'op': 'sleep', 's': 20})
rec['relaunch_boot'] = [l for l in screen(f'm{RUN}-relaunch-boot') if l.strip()]
op({'op': 'zx', 'keys': ['w', 'Return']}, {'op': 'sleep', 's': 12}, {'op': 'zx', 'keys': ['a', 'Return']}, {'op': 'sleep', 's': 3})
rec['relaunch_list'] = [l for l in screen(f'm{RUN}-relaunch-list') if l.strip()][:4]
rec['stop2'] = op({'op': 'stop'}, {'op': 'sleep', 's': 5}, {'op': 'session'})[-1]['result'].get('state')
json.dump(rec, open(f'{OUT}/z6-{CLAIM}-r{RUN}.json', 'w'), indent=1)
print(json.dumps(rec, indent=1))
