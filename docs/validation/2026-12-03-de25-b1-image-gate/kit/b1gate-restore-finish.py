"""Finish B1 restore: re-snapshot, verify, HDMI MENU, rebase baseline, release FREE."""
import fcntl, importlib.util, json, os, sys
from pathlib import Path
from types import SimpleNamespace
R = Path('/data/claude-b1-gate-ecd1d566'); OLD = R / 'run-20261201T140222'; RUN = R / 'restore-20261201T140718'
spec = importlib.util.spec_from_file_location('g', R / 'gate-src/scripts/powerboat/de25-image-gate.py')
g = importlib.util.module_from_spec(spec); spec.loader.exec_module(g)
args = SimpleNamespace(out=RUN, revision='cfd40e17879e1314be5f3f275cb251c94b8503e7', pr='B1 gate restore',
                       source=R / 'gate-src', owner='Claude B1 gate (de25-b1-recovery-gate)')
gate = g.Gate(args); gate.bin = OLD / 'private-home/bin'
fds = []
for path in g.LOCKS:
    fd = os.open(path, os.O_RDWR); fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB); fds.append(fd)
last = [l for l in g.STATUS.read_text().splitlines() if l.startswith('## ')][-1]
if 'RESTORE_INCOMPLETE — B1 image gate' not in last:
    sys.exit(f'ledger last line is not my RESTORE_INCOMPLETE: {last}')
gate.baseline = json.loads(g.BASELINE.read_text())
gate.image_a = gate.baseline['image_sha256']; gate.bundle = gate.baseline['kit_sw']
gate.before = json.loads((RUN / 'out/baseline-before.json').read_text())
gate.receipt = json.loads((RUN / 'out/restore-receipt.json').read_text())
rc = 1
try:
    gate.start_api()
    after = gate.restore()
    gate.rebase_baseline(after)
    gate.receipt.pop('restore_error', None)
    gate.receipt.update(restore_verified=True, passed=True, finished_at=g.now(),
                        note='first verify failed only because baseline-before.json was not copied into this run; '
                             'copied from the failed run P0 and re-verified')
    gate.save('restore-receipt.json', gate.receipt)
    with g.STATUS.open('a') as h:
        h.write(f'\n## KIT D25 FREE (baseline verified) — de25-j8g; B1 image gate G1 FAIL (post-confirm '
                f'"data unavailable: trial" fence), restored via fes-update rollback; image={gate.image_a} '
                f'bundle={gate.bundle} restore=PASS; baseline boot_id rebased to {after["boot_id"]}; released '
                f'{g.now()}. Evidence {RUN} (failed run {OLD})\n')
    gate.log('restored and released FREE'); rc = 0
except Exception as e:
    gate.log(f'RESTORE FINISH STOPPED: {e}')
finally:
    gate.close()
    for fd in fds: os.close(fd)
sys.exit(rc)
