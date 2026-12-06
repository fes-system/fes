"""B1 gate: move Kit D25 baseline from A+cbf468 to A'+N built from main (Deano approved 2026-12-03).

Software before image: install and activate N on A, then fes-update to A'.
Writes a new current-restore-de25.json (old one backed up) and releases FREE.
"""
import argparse, fcntl, importlib.util, json, os, shutil, subprocess, sys, time
from pathlib import Path
from types import SimpleNamespace
R = Path('/data/claude-b1-gate-ecd1d566')
p = argparse.ArgumentParser()
p.add_argument('--release-a2', type=Path, required=True)
p.add_argument('--bundle', type=Path, required=True)
p.add_argument('--main', required=True)
a = p.parse_args()
spec = importlib.util.spec_from_file_location('g', R / 'gate-src/scripts/powerboat/de25-image-gate.py')
g = importlib.util.module_from_spec(spec); spec.loader.exec_module(g)
rev = subprocess.check_output(['git', '-C', str(R / 'gate-src'), 'rev-parse', 'HEAD'], text=True).strip()
out = R / ('baseline-move-' + time.strftime('%Y%m%dT%H%M%S'))
args = SimpleNamespace(out=out, revision=rev, pr='B1 gate baseline move', source=R / 'gate-src',
                       owner='Claude B1 gate (de25-b1-recovery-gate)', release_b=a.release_a2)
gate = g.Gate(args)
gate.prepare()
image_a2 = gate.image_b
old = dict(gate.baseline)
fds = []
for path in g.LOCKS:
    fd = os.open(path, os.O_RDWR | os.O_CREAT, 0o664)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except BlockingIOError:
        print('lock held'); sys.exit(3)
    fds.append(fd)
last = [l for l in g.STATUS.read_text().splitlines() if l.startswith('## ')][-1]
if 'KIT D25 FREE (baseline verified)' not in last:
    print(f'ledger not FREE: {last[:120]}'); sys.exit(3)
with g.STATUS.open('a') as h:
    h.write(f'\n## KIT D25 IN USE (de25-j8g) — owner {args.owner}, PR B1 gate (fes#2329), head {rev}, scope B1 '
            f'baseline move (Deano approved 2026-12-03): install+activate bundle built from main {a.main}, then '
            f'fes-update to image {image_a2} from the same main; new baseline record; evidence {out}; started {g.now()}.\n')
gate.claimed = True
gate.log('claimed Kit D25 for baseline move')
obs = []
def poll(label, ok, seconds=600):
    t0 = time.monotonic(); end = t0 + seconds
    while time.monotonic() < end:
        try:
            u = gate.appliance(); s = gate.software(); l = gate.agent('/v1/kit/lease'); hh = gate.agent('/v1/health')
            o = {'label': label, 't': round(time.monotonic() - t0, 1), 'boot': u.get('boot_id'), 'image': u.get('image_sha256'),
                 'good': u.get('good'), 'trial': u.get('trial'), 'pending_img': u.get('pending'),
                 'selected': s.get('selected'), 'active': s.get('active_bundle'),
                 'sw_pending': (s.get('pending') or {}).get('phase'), 'storage_error': s.get('storage_error'),
                 'lease': l.get('state'), 'ready': hh.get('ready')}
        except Exception as e:
            o = {'label': label, 't': round(time.monotonic() - t0, 1), 'error': str(e)[:200]}
        if not obs or {k: v for k, v in o.items() if k != 't'} != {k: v for k, v in obs[-1].items() if k != 't'}:
            obs.append(o); gate.log(json.dumps(o)); gate.save('move-observations.json', obs)
        if 'error' not in o and ok(o):
            return o
        time.sleep(5)
    raise g.GateError(f'{label}: timeout; last {obs[-1]}')
released = False
try:
    gate.start_api()
    gate.preflight()  # on A + cbf468
    rel = gate.tool('fes-software', '--action', 'install', '--bundle', str(a.bundle), stderr='install.log')
    gate.save('install.json', rel); n = rel['id']; gate.log(f'installed bundle {n}')
    gate.save('activate.json', gate.tool('fes-software', '--action', 'activate', '--candidate', n,
                                         '--requester', 'B1 gate baseline move', stderr='activate.log'))
    poll('activate-N-on-A', lambda o: o['image'] == gate.image_a and o['selected'] == n and o['active'] == n
         and not o['sw_pending'] and o['lease'] == 'free' and o['ready'] is True and not o['storage_error'])
    started = time.monotonic()
    gate.save('update-a2.json', gate.tool('fes-update', '--action', 'update', '--board', 'de25-nano',
                                          '--release', str(a.release_a2), stderr='update-a2.log'))
    gate.bundle = n
    status, elapsed = gate.settle('a2', image_a2, started)   # fails fast on recovery-required
    gate.log(f'A2 settled in {elapsed:.1f}s')
    if not gate.capture_menu():
        raise g.GateError('MENU not verified on HDMI after move')
    time.sleep(20)
    after = gate.snapshot('baseline-after.json')
    stamp = time.strftime('%Y%m%dT%H%M%SZ', time.gmtime())
    backup = g.BASELINE.with_name(f'current-restore-de25.before-b1-baseline-move-{stamp}.json')
    shutil.copy2(g.BASELINE, backup)
    record = dict(old)
    record.update(image_sha256=image_a2, kit_sw=n, boot_id=after['boot_id'],
                  baseline_state_sha256=after['native_sha256'], parent_baseline=str(backup),
                  evidence=str(out), verified_at_utc=g.now(), verified_restore_evidence=str(out),
                  source=f'B1 gate baseline move (Deano approved 2026-12-03): image and kit-software bundle built '
                         f'from fetched main {a.main}; release {a.release_a2}')
    tmp = g.BASELINE.with_name(g.BASELINE.name + '.b1move.tmp'); tmp.write_text(json.dumps(record, indent=2, sort_keys=True) + '\n')
    os.replace(tmp, g.BASELINE)
    check = gate.snapshot('baseline-check.json')
    v = subprocess.run([sys.executable, str(args.source / 'scripts/de25_restore.py'), '--baseline', str(g.BASELINE),
                        '--before', str(out / 'out/baseline-after.json'), '--after', str(out / 'out/baseline-check.json')],
                       capture_output=True, text=True)
    (out / 'out/restore-verification.json').write_text(v.stdout + v.stderr)
    if v.returncode != 0:
        raise g.GateError('new baseline does not verify; record left updated, kit held')
    with g.STATUS.open('a') as h:
        h.write(f'\n## KIT D25 FREE (baseline verified) — de25-j8g; NEW BASELINE image={image_a2} bundle={n} '
                f'(built from main {a.main}; B1 gate baseline move, Deano approved); previous baseline '
                f'image={old["image_sha256"]} bundle={old["kit_sw"]} backed up as {backup}; boot_id {after["boot_id"]}; '
                f'restore=PASS; released {g.now()}. Evidence {out}\n')
    released = True; gate.log('baseline moved and released FREE')
except Exception as e:
    gate.log(f'BASELINE MOVE STOPPED: {type(e).__name__}: {e}')
    with g.STATUS.open('a') as h:
        h.write(f'\n## KIT D25 RESTORE_INCOMPLETE — B1 baseline move stopped ({type(e).__name__}); owner {args.owner} '
                f'holds it. Keep D25 out of dispatch. Evidence {out}\n')
finally:
    gate.close()
    for fd in fds: os.close(fd)
sys.exit(0 if released else 1)
