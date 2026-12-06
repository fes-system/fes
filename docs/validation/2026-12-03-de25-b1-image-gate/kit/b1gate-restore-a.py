"""B1 gate: restore Kit D25 to baseline A + cbf468 after the G1 fence (Deano approved)."""
import fcntl, importlib.util, json, os, sys, time, subprocess
from pathlib import Path
from types import SimpleNamespace
R = Path('/data/claude-b1-gate-ecd1d566')
OLD = R / 'run-20261201T140222'
spec = importlib.util.spec_from_file_location('g', R / 'gate-src/scripts/powerboat/de25-image-gate.py')
g = importlib.util.module_from_spec(spec); spec.loader.exec_module(g)
out = R / ('restore-' + time.strftime('%Y%m%dT%H%M%S'))
args = SimpleNamespace(out=out, revision='cfd40e17879e1314be5f3f275cb251c94b8503e7', pr='B1 gate restore',
                       source=R / 'gate-src', owner='Claude B1 gate (de25-b1-recovery-gate)')
gate = g.Gate(args)
gate.bin = OLD / 'private-home/bin'
fds = []
for path in g.LOCKS:
    fd = os.open(path, os.O_RDWR); fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB); fds.append(fd)
last = [l for l in g.STATUS.read_text().splitlines() if l.startswith('## ')][-1]
if 'RESTORE_INCOMPLETE — B1 image gate' not in last:
    sys.exit(f'ledger last line is not my RESTORE_INCOMPLETE: {last}')
gate.baseline = json.loads(g.BASELINE.read_text())
gate.image_a = gate.baseline['image_sha256']; gate.bundle = gate.baseline['kit_sw']
gate.before = json.loads((OLD / 'out/baseline-before.json').read_text())
gate.receipt.update(gate='de25-b1-image-gate-restore', image_a=gate.image_a, bundle=gate.bundle,
                    failed_run=str(OLD))
def observe():
    u = gate.appliance(); s = gate.software(); l = gate.agent('/v1/kit/lease'); h = gate.agent('/v1/health')
    return {'t': round(time.monotonic() - t0, 1), 'boot': u.get('boot_id'), 'image': u.get('image_sha256'),
            'good': u.get('good'), 'previous': u.get('previous'), 'trial': u.get('trial'),
            'pending_img': u.get('pending'), 'selected': s.get('selected'), 'active': s.get('active_bundle'),
            'sw_pending': (s.get('pending') or {}).get('phase'), 'storage_error': s.get('storage_error'),
            'lease': l.get('state'), 'ready': h.get('ready')}
obs = []
def poll(label, ok, seconds=600):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        try:
            o = observe()
        except Exception as e:
            o = {'t': round(time.monotonic() - t0, 1), 'error': str(e)[:200]}
        if not obs or {k: v for k, v in o.items() if k != 't'} != {k: v for k, v in obs[-1].items() if k != 't'}:
            obs.append(o); gate.log(f'{label} {json.dumps(o)}'); gate.save('restore-observations.json', obs)
        if 'error' not in o and ok(o):
            return o
        time.sleep(5)
    raise g.GateError(f'{label}: did not reach target state; last {obs[-1]}')
try:
    gate.start_api()
    t0 = time.monotonic()
    first = observe(); obs.append(first); gate.log(f'start {json.dumps(first)}')
    if first['image'] != gate.image_a:
        if first['previous'] != gate.image_a:
            raise g.GateError('A is not Previous; refusing')
        r = gate.tool('fes-update', '--action', 'rollback', stderr='rollback-fes-update.log')
        gate.save('rollback-fes-update.json', r); gate.log('rollback accepted and confirmed')
    A = gate.image_a
    o = poll('image', lambda o: o['image'] == A and o['good'] == A and not o['trial'] and not o['pending_img']
             and not o['sw_pending'] and o['lease'] in ('free', 'recovery-required', 'blocked'), 900)
    # give the post-confirm refresh time to finish
    try:
        o = poll('software', lambda o: o['selected'] == gate.bundle and o['active'] == gate.bundle
                 and o['lease'] == 'free' and o['ready'] is True and not o['storage_error'] and not o['sw_pending'], 300)
    except g.GateError:
        o = obs[-1]
        if o.get('lease') != 'free' or o.get('sw_pending'):
            raise g.GateError(f'software not idle/free on A, not activating: {o}')
        gen = gate.software().get('generation')
        gate.log(f'activating {gate.bundle}')
        r = gate.tool('fes-software', '--action', 'activate', '--candidate', gate.bundle,
                      '--requester', 'B1 gate restore', stderr='activate.log')
        gate.save('activate.json', r)
        o = poll('activated', lambda o: o['selected'] == gate.bundle and o['active'] == gate.bundle
                 and o['lease'] == 'free' and o['ready'] is True and not o['storage_error'] and not o['sw_pending'], 600)
    after = gate.restore()
    gate.rebase_baseline(after)
    gate.receipt.update(restore_verified=True, passed=True, finished_at=g.now())
    gate.save('restore-receipt.json', gate.receipt)
    with g.STATUS.open('a') as h:
        h.write(f'\n## KIT D25 FREE (baseline verified) — de25-j8g; B1 image gate G1 FAIL (post-confirm trial/prepare '
                f'fence), restored via fes-update rollback; image={gate.image_a} bundle={gate.bundle} restore=PASS; '
                f'baseline boot_id rebased to {after["boot_id"]}; released {g.now()}. Evidence {out} (failed run {OLD})\n')
    gate.log('restored and released FREE'); rc = 0
except Exception as e:
    gate.receipt.update(restore_verified=False, restore_error=f'{type(e).__name__}: {e}', finished_at=g.now())
    gate.save('restore-receipt.json', gate.receipt)
    gate.log(f'RESTORE STOPPED: {e}'); rc = 1
finally:
    gate.close()
    for fd in fds: os.close(fd)
sys.exit(rc)
