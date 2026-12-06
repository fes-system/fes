"""The operator installer only changes a private fixture in these tests."""
import contextlib
import fcntl
import importlib.util
from pathlib import Path
import subprocess
import sys
import tempfile
import types
import unittest
from unittest.mock import patch


SCRIPT = Path(__file__).resolve().parents[1] / 'scripts/hil/install-baseline-auto.py'
spec = importlib.util.spec_from_file_location('fes_baseline_installer', SCRIPT)
installer = importlib.util.module_from_spec(spec)
spec.loader.exec_module(installer)


class BaselineInstallTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.source = self.root / 'reviewed.py'
        self.source.write_bytes(b'print("new poller")\n')
        self.target = self.root / 'baseline-auto.py'
        self.target.write_bytes(b'print("old poller")\n')
        self.target.chmod(0o664)
        self.old = self.target.read_bytes()
        self.new = self.source.read_bytes()
        self.old_hash = installer.digest(self.old)
        self.new_hash = installer.digest(self.new)
        self.lock = self.root / 'operation.lock'
        self.baseline = types.SimpleNamespace(Q=self.root)
        @contextlib.contextmanager
        def operation_lock():
            with self.lock.open('a') as handle:
                fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
                yield handle.fileno()
        self.baseline.operation_lock = operation_lock
        self.quiescent = patch.object(installer, 'require_quiescent')
        self.check_quiescence = self.quiescent.start()
        self.addCleanup(self.quiescent.stop)
        self.poller_check = patch.object(installer, 'require_no_pollers')
        self.poller_check.start()
        self.addCleanup(self.poller_check.stop)

    def install(self, **kwargs):
        return installer.install(self.baseline, self.source, self.new_hash, self.old_hash, **kwargs)

    def test_dry_run_changes_no_operator_files(self):
        result = self.install()
        self.assertEqual(result['result'], 'dry-run')
        self.assertEqual(self.target.read_bytes(), self.old)
        self.assertEqual(list(self.root.glob('*.pre-2556-*')), [])

    def test_apply_installs_reviewed_bytes_and_preserves_backup_and_mode(self):
        result = self.install(apply=True)
        self.assertEqual(result['result'], 'installed')
        self.assertEqual(self.target.read_bytes(), self.new)
        self.assertEqual(self.target.stat().st_mode & 0o777, 0o664)
        backup = Path(result['backup'])
        self.assertEqual(backup.read_bytes(), self.old)
        self.assertEqual(backup.stat().st_mode & 0o777, 0o600)
        self.assertEqual(list(self.root.glob('.baseline-auto-install-*')), [])

    def test_stale_review_hash_or_malformed_source_fails_without_changes(self):
        self.target.write_bytes(b'changed elsewhere\n')
        with self.assertRaisesRegex(ValueError, 'differs from the reviewed hash'):
            self.install(apply=True)
        self.assertEqual(self.target.read_bytes(), b'changed elsewhere\n')
        self.assertEqual(list(self.root.glob('*.pre-2556-*')), [])
        self.target.write_bytes(self.old)
        self.source.write_bytes(b'def invalid(:\n')
        with self.assertRaises(SyntaxError):
            installer.install(self.baseline, self.source, installer.digest(self.source.read_bytes()),
                              self.old_hash, apply=True)
        self.assertEqual(self.target.read_bytes(), self.old)

    def test_active_operation_prevents_install(self):
        with self.baseline.operation_lock():
            with self.assertRaises(BlockingIOError):
                self.install(apply=True)
        self.assertEqual(self.target.read_bytes(), self.old)
        self.assertEqual(list(self.root.glob('*.pre-2556-*')), [])

    def test_symlink_target_is_refused(self):
        self.target.unlink()
        self.target.symlink_to(self.source)
        with self.assertRaisesRegex(ValueError, 'regular file'):
            self.install(apply=True)
        self.assertEqual(self.source.read_bytes(), self.new)
        self.assertTrue(self.target.is_symlink())

    def test_owner_mismatch_is_refused(self):
        with patch.object(installer.os, 'geteuid', return_value=self.target.stat().st_uid + 1):
            with self.assertRaisesRegex(ValueError, 'owner and group'):
                self.install(apply=True)
        self.assertEqual(self.target.read_bytes(), self.old)

    def test_already_installed_is_noop(self):
        self.target.write_bytes(self.new)
        result = installer.install(self.baseline, self.source, self.new_hash, self.new_hash, apply=True)
        self.assertEqual(result['result'], 'already-installed')
        self.assertEqual(list(self.root.glob('*.pre-2556-*')), [])

    def test_quiescence_lost_before_replacement_preserves_old_poller(self):
        self.check_quiescence.side_effect = [None, RuntimeError('service started')]
        with self.assertRaisesRegex(RuntimeError, 'service started'):
            self.install(apply=True)
        self.assertEqual(self.target.read_bytes(), self.old)
        self.assertEqual(list(self.root.glob('.baseline-auto-install-*')), [])
        backups = list(self.root.glob('*.pre-2556-*'))
        self.assertEqual(len(backups), 1)
        self.assertEqual(backups[0].read_bytes(), self.old)


class QuiescenceTests(unittest.TestCase):
    def test_idle_job_representations_are_accepted_and_real_jobs_rejected(self):
        target = Path('/home/tester/lander-hilq/baseline-auto.py')

        def result(unit, job):
            triggers = ' '.join(installer.TIMERS) if unit == installer.SERVICE else ''
            command = f'{{ path=/usr/bin/python3 ; argv[]=/usr/bin/python3 {target} ; ignore_errors=no ; }}'
            return subprocess.CompletedProcess(
                [], 0,
                f'LoadState=loaded\nActiveState=inactive\nJob={job}\n'
                f'TriggeredBy={triggers}\nExecStart={command}\n', '')

        accepted = ('', '(0, "/")', "( 0 , '/' )", '0 /', '0 "/"')
        for job in accepted:
            with self.subTest(job=job):
                with patch.object(installer.subprocess, 'run',
                                  side_effect=lambda args, job=job, **_: result(args[3], job)):
                    installer.require_quiescent(target)

        for job in ('12', '863814', '12 /org/freedesktop/systemd1/job/12'):
            with self.subTest(job=job):
                with patch.object(installer.subprocess, 'run',
                                  side_effect=lambda args, job=job, **_: result(args[3], job)):
                    with self.assertRaises(RuntimeError):
                        installer.require_quiescent(target)

    def test_only_stopped_units_without_jobs_or_unknown_triggers_are_accepted(self):
        target = Path('/home/tester/lander-hilq/baseline-auto.py')
        def result(unit):
            triggers = ' '.join(installer.TIMERS) if unit == installer.SERVICE else ''
            command = f'{{ path=/usr/bin/python3 ; argv[]=/usr/bin/python3 {target} ; ignore_errors=no ; }}'
            return subprocess.CompletedProcess([], 0, f'LoadState=loaded\nActiveState=inactive\nJob=\nTriggeredBy={triggers}\nExecStart={command}\n', '')
        with patch.object(installer.subprocess, 'run', side_effect=lambda args, **_: result(args[3])):
            installer.require_quiescent(target)
        for field in ('ActiveState=active', 'Job=12', 'LoadState=not-found', 'TriggeredBy=unexpected.timer',
                      'ExecStart={ path=/usr/bin/python3 ; argv[]=/usr/bin/python3 /tmp/other.py ; }',
                      f'ExecStart={{ argv[]=/usr/bin/python3 {target} ; }} {{ argv[]=/tmp/other ; }}'):
            with self.subTest(field=field):
                def bad(args, **_):
                    value = result(args[3]).stdout
                    name = field.split('=', 1)[0]
                    value = '\n'.join(field if line.startswith(name + '=') else line
                                      for line in value.splitlines()) + '\n'
                    return subprocess.CompletedProcess([], 0, value, '')
                with patch.object(installer.subprocess, 'run', side_effect=bad):
                    with self.assertRaises(RuntimeError):
                        installer.require_quiescent(target)

    def test_operator_home_uses_nss_identity(self):
        with patch.object(installer.pwd, 'getpwuid', return_value=types.SimpleNamespace(pw_dir='/nss/home')):
            self.assertEqual(installer.operator_home(), Path('/nss/home'))

    def test_installer_requires_the_canonical_adoption_lock_fd(self):
        with tempfile.TemporaryDirectory() as temporary:
            home = Path(temporary)
            lock = home / 'fes-hil/hilq-state/baseline-auto-adopt.lock'
            lock.parent.mkdir(parents=True)
            lock.touch()
            with self.assertRaisesRegex(RuntimeError, 'wrapper-held adoption lock'):
                installer.require_adoption_lock(home, fd=-1)
            with lock.open('a') as handle:
                fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
                installer.require_adoption_lock(home, fd=handle.fileno())
            different = home / 'different.lock'
            with different.open('w') as handle:
                with self.assertRaisesRegex(RuntimeError, 'does not match'):
                    installer.require_adoption_lock(home, fd=handle.fileno())

    def test_direct_cli_apply_without_wrapper_is_refused(self):
        result = subprocess.run([sys.executable, str(SCRIPT), '--expected-source-sha256', 'a' * 64,
                                 '--expected-installed-sha256', 'b' * 64, '--apply'],
                                capture_output=True, text=True, timeout=10)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('wrapper-held adoption lock is required', result.stderr)

    def test_direct_poller_process_with_relative_path_is_rejected(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            target = root / 'baseline-auto.py'
            target.write_bytes(b'')
            proc = root / 'proc'
            pid = proc / '123'
            pid.mkdir(parents=True)
            (pid / 'cmdline').write_bytes(b'python3\0baseline-auto.py\0')
            (pid / 'cwd').symlink_to(root)
            with self.assertRaisesRegex(RuntimeError, 'PID 123'):
                installer.require_no_pollers(target, proc=proc)
            (pid / 'cmdline').write_bytes(b'python3\0another.py\0')
            installer.require_no_pollers(target, proc=proc)
            (pid / 'cwd').unlink()
            with self.assertRaisesRegex(RuntimeError, 'cannot inspect process 123'):
                installer.require_no_pollers(target, proc=proc)


if __name__ == '__main__':
    unittest.main()
