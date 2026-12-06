"""Finish the B1 gate rerun restore with the host-sync fix (gate head 6f7842e2)."""
import fcntl, importlib.util, json, os, sys
from pathlib import Path
from types import SimpleNamespace
R = Path('/data/claude-b1-gate-ecd1d566'); RUN = R / 'rerun-20261203T145644'
spec = importlib.util.spec_from_file_location('g', R / 'gate-src/scripts/powerboat/de25-image-gate.py')
g = importlib.util.module_from_spec(spec); spec.loader.exec_module(g)
args = SimpleNamespace(out=RUN, revision='e6bbdd6507b09a1b48aa41d22fa2eab96fca2aec', pr='B1 gate rerun',
                       source=R / 'gate-src', owner='Claude B1 gate (de25-b1-recovery-gate)')
gate = g.Gate(args); gate.bin = RUN / 'private-home/bin'
fds = []
for path in g.LOCKS:
    fd = os.open(path, os.O_RDWR); fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB); fds.append(fd)
last = [l for l in g.STATUS.read_text().splitlines() if l.startswith('## ')][-1]
if 'RESTORE_INCOMPLETE — B1 image gate head e6bbdd65' not in last:
    sys.exit(f'ledger last line is not my RESTORE_INCOMPLETE: {last[:120]}')
gate.baseline = json.loads(g.BASELINE.read_text())
gate.image_a = gate.baseline['image_sha256']; gate.bundle = gate.baseline['kit_sw']
gate.before = json.loads((RUN / 'out/baseline-before.json').read_text())
gate.receipt = json.loads((RUN / 'out/gate-receipt.json').read_text())
first_error = gate.receipt.get('restore_error')
rc = 1
try:
    gate.start_api()
    after = gate.restore()
    gate.rebase_baseline(after)
    gate.receipt.pop('restore_error', None)
    gate.receipt.update(restore_verified=True, passed=gate.receipt.get('gate_error') is None, finished_at=g.now(),
                        restore_first_attempt={'error': first_error, 'cause': 'private host still reported the G3 trial '
                                               'boot 55cce0b2 while the kernel was on fallback boot 398fee8c',
                                               'fix': 'gate 6f7842e2 waits for the host to follow the kernel boot'})
    gate.save('gate-receipt.json', gate.receipt)
    with g.STATUS.open('a') as h:
        h.write(f'\n## KIT D25 FREE (baseline verified) — de25-j8g; B1 image gate PASS (G1 update, G2 rollback, G3 '
                f'trial watchdog fallback) head=e6bbdd65 (restore finish 6f7842e2) image={gate.image_a} '
                f'bundle={gate.bundle} restore=PASS; baseline boot_id rebased to {after["boot_id"]}; D25 baseline is '
                f'now A2+N from main de5d12e2 (moved 2026-12-03, see previous entries); released {g.now()}. Evidence {RUN}\n')
    gate.log('rerun restore verified and released FREE'); rc = 0
except Exception as e:
    gate.log(f'RERUN RESTORE FINISH STOPPED: {type(e).__name__}: {e}')
finally:
    gate.close()
    for fd in fds: os.close(fd)
sys.exit(rc)
