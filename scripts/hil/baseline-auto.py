#!/usr/bin/env python3
"""Poll main once. Busy work defers; failed/interrupted candidates never retry.

No GitHub writes. State is fsynced before starting a candidate, so loss of the
service cannot create a retry loop. Both timers invoke this same service.
"""
import contextlib
import fcntl
import sys

import baseline as b
from hil_paths import promotion_paths


def busy():
    units = b.run(['systemctl', '--user', 'list-units', '--plain', '--no-legend',
                   '--state=active,activating,deactivating', 'hilq-run-*'], check=True)
    if units.stdout.strip():
        return 'kit run unit active'
    # Include non-queue owners and runs that have not yet updated STATUS.
    with contextlib.ExitStack() as stack:
        for path in [b.hstate('hilq.lock'), b.SHARED_LOCK, *b.LOCKS.values()]:
            lock = stack.enter_context(path.open('a'))
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                return f'lock held: {path}'
        for kit in b.LOCKS:
            if not b.free(kit):
                return f'kit {kit} reserved in STATUS'
    return None


def poll():
    statefile = b.hstate('baseline-auto.json')
    state = b.read(statefile) if statefile.exists() else {'candidates': {}}
    candidates = state.setdefault('candidates', {})
    # A RUNNING record surviving the operation lock is an interrupted attempt.
    for candidate in candidates.values():
        if candidate['status'] == 'RUNNING':
            candidate.update(status='FAIL', reason='interrupted; automatic retry suppressed', finished_at=b.now())
            state['last_result'] = 'FAIL'
            b.atomic(statefile, state)
    reason = busy()
    if reason:
        b.log('AUTO_WAIT', reason=reason)
        return 0
    b.run(['git', '-C', b.REPO, 'fetch', 'origin', 'main'])
    head = b.git('rev-parse', 'origin/main')
    # Only the published baseline establishes which source was deployed and
    # smoke-tested. Old state may have advanced last_checked_sha before a
    # failed or interrupted candidate, so it cannot establish that boundary.
    since = b.read(b.CUR)['host_commit']
    if head in candidates and candidates[head]['status'] in ('FAIL', 'RUNNING'):
        b.log('AUTO_STOP_AFTER_FAIL', revision=head, state=str(statefile))
        return 0
    # A rewrite is not an ordinary promotion; leave the kits untouched.
    b.run(['git', '-C', b.REPO, 'merge-base', '--is-ancestor', since, head])
    paths = promotion_paths(b.git('diff', '--name-only', since, head).splitlines()) if since != head else []
    if not paths:
        state.update(last_checked_sha=head, checked_at=b.now(), last_result='SKIP')
        b.atomic(statefile, state)
        b.log('AUTO_SKIP', revision=head, since=since, reason='no relevant paths or already promoted')
        return 0
    candidate = dict(status='RUNNING', since=since, paths=paths, started_at=b.now())
    candidates[head] = candidate
    state['last_result'] = 'RUNNING'
    b.atomic(statefile, state)
    output = b.hstate(f'baseline-auto-{head}.log')
    try:
        result = b.run([b.Q / 'post-merge-promote.sh', head, '--since', since,
                        '--held-operation-lock', str(b.OPERATION_LOCK)], check=False,
                       pass_fds=(b.OPERATION_LOCK,), output=output)
        if result.returncode == 75:
            # No deployment attempted: fetch raced a new main tip.
            del candidates[head]
            state.update(last_checked_sha=since, last_result='WAIT')
            b.atomic(statefile, state)
            b.log('AUTO_WAIT', revision=head, reason='main advanced before deployment')
            return 0
        if result.returncode:
            raise RuntimeError(f'post-merge-promote exited {result.returncode}; {output}')
        if b.read(b.CUR)['host_commit'] != head:
            raise RuntimeError(f'post-merge returned without publishing {head}; {output}')
    except BaseException as exc:
        candidate.update(status='FAIL', reason=str(exc), finished_at=b.now(), evidence=str(output))
        state['last_result'] = 'FAIL'
        b.atomic(statefile, state)
        b.log('AUTO_FAIL', revision=head, reason=str(exc), state=str(statefile))
        return 1
    candidate.update(status='PASS', finished_at=b.now(), evidence=str(output))
    state.update(last_checked_sha=head, checked_at=b.now(), last_result='PASS')
    b.atomic(statefile, state)
    b.log('AUTO_PASS', revision=head, state=str(statefile))
    return 0


def main():
    b.hstate().mkdir(parents=True, exist_ok=True)
    try:
        with b.operation_lock() as fd:
            previous = b.OPERATION_LOCK
            try:
                b.OPERATION_LOCK = fd
                return poll()
            finally:
                b.OPERATION_LOCK = previous
    except BlockingIOError:
        b.log('AUTO_WAIT', reason='promote/rollback/check already active')
        return 0
    except Exception as exc:
        b.log('AUTO_CHECK_FAIL', reason=str(exc))
        return 1


if __name__ == '__main__':
    sys.exit(main())
