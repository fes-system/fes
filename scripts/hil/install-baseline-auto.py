#!/usr/bin/env python3
"""Install the reviewed baseline poller on Powerboat; dry-run by default.

The caller supplies reviewed hashes for both the repo source and installed
poller. The existing promotion operation lock serializes the replacement with
all cooperating promotion, rollback and poller processes. No candidate state,
service, kit or promotion is changed by this command.
"""
import argparse
import ast
import datetime
import fcntl
import hashlib
import json
import os
from pathlib import Path
import pwd
import re
import shlex
import stat
import subprocess
import sys
import tempfile


SHA256 = re.compile(r'^[0-9a-f]{64}$')
SERVICE = 'lander-baseline-promote.service'
TIMERS = ('lander-baseline-promote.timer', 'lander-baseline-nightly.timer')


def job_is_idle(value):
    """Recognize systemd's empty-job marker in its supported text forms."""
    if not value.strip():
        return True
    value = value.strip()
    if value.startswith('(') and value.endswith(')'):
        value = value[1:-1].strip()
    elif '(' in value or ')' in value:
        return False
    return re.fullmatch(r'''0\s*,?\s*(?:/|"/"|'/')''', value) is not None


def operator_home():
    return Path(pwd.getpwuid(os.geteuid()).pw_dir)


def require_adoption_lock(home, fd=9):
    lock = home / 'fes-hil/hilq-state/baseline-auto-adopt.lock'
    try:
        opened = os.fstat(fd)
        expected = lock.lstat()
        if (not stat.S_ISREG(expected.st_mode) or
                (opened.st_dev, opened.st_ino) != (expected.st_dev, expected.st_ino)):
            raise RuntimeError('adoption lock does not match the canonical lock file')
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except (OSError, ValueError) as error:
        raise RuntimeError('wrapper-held adoption lock is required') from error


def require_quiescent(target):
    """Refuse cutover unless the service and its known timers are stopped."""
    for unit in (SERVICE, *TIMERS):
        result = subprocess.run(
            ['systemctl', '--user', 'show', unit, '--no-pager',
             '--property=LoadState,ActiveState,Job,TriggeredBy,ExecStart'],
            check=True, capture_output=True, text=True, timeout=10)
        fields = dict(line.split('=', 1) for line in result.stdout.splitlines())
        if (fields.get('LoadState') != 'loaded' or fields.get('ActiveState') != 'inactive'
                or not job_is_idle(fields.get('Job', ''))):
            raise RuntimeError(f'{unit} is not inactive with no pending job')
        if unit == SERVICE and set(fields.get('TriggeredBy', '').split()) != set(TIMERS):
            raise RuntimeError('promoter trigger set changed; review cutover')
        if unit == SERVICE:
            commands = re.findall(r'argv\[\]=([^;]+?)\s*;', fields.get('ExecStart', ''))
            if len(commands) != 1 or shlex.split(commands[0]) != ['/usr/bin/python3', str(target)]:
                raise RuntimeError('promoter ExecStart does not match the expected poller')


def require_no_pollers(target, proc=Path('/proc')):
    """Reject live direct script invocations as well as the systemd unit."""
    resolved_target = target.resolve(strict=True)
    for process in proc.iterdir():
        if not process.name.isdecimal():
            continue
        try:
            arguments = (process / 'cmdline').read_bytes().split(b'\0')
            for value in arguments[1:]:
                if not value or value.startswith(b'-') or not value.endswith(b'.py'):
                    continue
                path = Path(os.fsdecode(value))
                if not path.is_absolute():
                    path = (process / 'cwd').resolve(strict=True) / path
                if path.resolve() == resolved_target:
                    raise RuntimeError(f'direct baseline poller still running: PID {process.name}')
        except FileNotFoundError as error:
            # A process that exited cannot start the poller, but a live PID
            # whose command or working directory is unavailable is unknown.
            if process.exists():
                raise RuntimeError(f'cannot inspect process {process.name}') from error


def digest(data):
    return hashlib.sha256(data).hexdigest()


def read_regular(path):
    metadata = path.lstat()
    if not stat.S_ISREG(metadata.st_mode):
        raise ValueError(f'{path} must be a regular file, not a symlink')
    return path.read_bytes(), metadata


def fsync_dir(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def install(b, source, expected_source, expected_installed, *, apply=False):
    if not SHA256.fullmatch(expected_source) or not SHA256.fullmatch(expected_installed):
        raise ValueError('expected hashes must be full lowercase SHA-256 values')
    source = Path(source)
    target = b.Q / 'baseline-auto.py'
    with b.operation_lock():
        require_quiescent(target)
        require_no_pollers(target)
        new, _ = read_regular(source)
        old, old_stat = read_regular(target)
        if old_stat.st_uid != os.geteuid() or old_stat.st_gid != os.getegid():
            raise ValueError('installed poller owner and group must match the operator')
        if digest(new) != expected_source or digest(old) != expected_installed:
            raise ValueError('source or installed poller differs from the reviewed hash')
        ast.parse(new, filename=str(source))
        result = {'source_sha256': expected_source, 'installed_sha256': expected_installed,
                  'target': str(target)}
        if new == old:
            return dict(result, result='already-installed')
        if not apply:
            return dict(result, result='dry-run')

        stamp = datetime.datetime.now(datetime.timezone.utc).strftime('%Y%m%dT%H%M%S.%fZ')
        backup = target.with_name(f'{target.name}.pre-2556-{stamp}-{os.getpid()}')
        fd = os.open(backup, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, 'wb') as out:
            out.write(old)
            out.flush()
            os.fsync(out.fileno())
        fsync_dir(target.parent)
        if read_regular(backup)[0] != old or stat.S_IMODE(backup.stat().st_mode) != 0o600:
            raise RuntimeError(f'backup verification failed: {backup}')

        # A non-cooperating writer could ignore the operation lock. Refuse a
        # replacement if either input changed while the backup was created.
        if read_regular(source)[0] != new or read_regular(target)[0] != old:
            raise RuntimeError(f'input changed while preparing install; backup={backup}')
        temporary = None
        try:
            fd, name = tempfile.mkstemp(prefix='.baseline-auto-install-', dir=target.parent)
            temporary = Path(name)
            with os.fdopen(fd, 'wb') as out:
                os.fchmod(out.fileno(), stat.S_IMODE(old_stat.st_mode))
                out.write(new)
                out.flush()
                os.fsync(out.fileno())
            if read_regular(temporary)[0] != new:
                raise RuntimeError('staged poller differs from reviewed source')
            if read_regular(source)[0] != new or read_regular(target)[0] != old:
                raise RuntimeError(f'input changed before replacement; backup={backup}')
            require_quiescent(target)
            require_no_pollers(target)
            os.replace(temporary, target)
            temporary = None
            fsync_dir(target.parent)
        finally:
            if temporary is not None:
                temporary.unlink(missing_ok=True)
        if read_regular(target)[0] != new:
            raise RuntimeError(f'installed poller verification failed; backup={backup}')
        return dict(result, result='installed', backup=str(backup))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--expected-source-sha256', required=True)
    parser.add_argument('--expected-installed-sha256', required=True)
    parser.add_argument('--apply', action='store_true')
    args = parser.parse_args()
    home = operator_home()
    require_adoption_lock(home)
    operator_dir = home / 'lander-hilq'
    sys.path.insert(0, str(operator_dir))
    import baseline as b
    if b.Q.resolve() != operator_dir.resolve():
        raise RuntimeError('baseline module is not the expected Powerboat operator')
    source = Path(__file__).with_name('baseline-auto.py')
    print(json.dumps(install(b, source, args.expected_source_sha256,
                             args.expected_installed_sha256, apply=args.apply), sort_keys=True))


if __name__ == '__main__':
    main()
