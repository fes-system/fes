"""Exercise timer restoration with stub systemctl and installer commands."""
import os
from pathlib import Path
import signal
import subprocess
import tempfile
import time
import unittest


SCRIPT = Path(__file__).resolve().parents[1] / 'scripts/hil/adopt-baseline-auto.sh'
REGULAR = 'lander-baseline-promote.timer'
NIGHTLY = 'lander-baseline-nightly.timer'


class BaselineAdoptTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.bin = self.root / 'bin'
        self.bin.mkdir()
        # Executed through timeout, so the wrapper never contacts systemd.
        systemctl = self.bin / 'systemctl'
        systemctl.write_text('''#!/bin/sh
set -eu
[ "$1" = --user ]; action=$2; unit=$3
printf '%s %s\\n' "$action" "$unit" >> "$FES_TEST_DIR/log"
case "$action" in
 show) cat "$FES_TEST_DIR/$unit" ;;
 stop) printf inactive > "$FES_TEST_DIR/$unit" ;;
 start)
   if [ "${FES_TEST_FAIL_START:-}" = "$unit" ]; then exit 1; fi
   printf active > "$FES_TEST_DIR/$unit" ;;
 *) exit 2 ;;
esac
''')
        systemctl.chmod(0o755)
        python = self.bin / 'python3'
        python.write_text('''#!/bin/sh
set -eu
[ -e /proc/self/fd/9 ]
printf 'installer %s\\n' "$*" >> "$FES_TEST_DIR/log"
case "${FES_TEST_INSTALL:-}" in
 dryfail) exit 7 ;;
 applyfail) case " $* " in *' --apply '*) exit 7 ;; esac ;;
 block) /usr/bin/sleep 1 ;;
esac
''')
        python.chmod(0o755)
        getent = self.bin / 'getent'
        getent.write_text('''#!/bin/sh
printf 'tester:x:1000:1000::%s:/bin/bash\\n' "$FES_TEST_DIR"
''')
        getent.chmod(0o755)
        (self.root / 'fes-hil/hilq-state').mkdir(parents=True)
        self.env = dict(os.environ, PATH=str(self.bin) + ':' + os.environ['PATH'],
                        FES_TEST_DIR=str(self.root))
        self.state(REGULAR, 'active')
        self.state(NIGHTLY, 'active')

    def state(self, unit, value):
        (self.root / unit).write_text(value)

    def status(self, unit):
        return (self.root / unit).read_text()

    def run_wrapper(self, **env):
        return subprocess.run(['bash', str(SCRIPT), 'a' * 64, 'b' * 64],
                              env=dict(self.env, **env), text=True, capture_output=True, timeout=15)

    def test_success_restores_only_previously_active_timers(self):
        self.state(NIGHTLY, 'inactive')
        result = self.run_wrapper()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.status(REGULAR), 'active')
        self.assertEqual(self.status(NIGHTLY), 'inactive')
        log = (self.root / 'log').read_text()
        self.assertNotIn(f'start {NIGHTLY}', log)
        self.assertEqual(log.count('installer '), 2)
        self.assertNotIn('stop lander-baseline-promote.service', log)

    def test_install_failure_restores_both_timers_and_returns_failure(self):
        for failure in ('dryfail', 'applyfail'):
            with self.subTest(failure=failure):
                result = self.run_wrapper(FES_TEST_INSTALL=failure)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(self.status(REGULAR), 'active')
                self.assertEqual(self.status(NIGHTLY), 'active')

    def test_restoration_failure_is_reported_and_other_timer_is_restored(self):
        result = self.run_wrapper(FES_TEST_FAIL_START=REGULAR)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(f'FAILED to restore {REGULAR}', result.stderr)
        self.assertEqual(self.status(NIGHTLY), 'active')

    def test_term_restores_both_timers(self):
        process = subprocess.Popen(['bash', str(SCRIPT), 'a' * 64, 'b' * 64],
                                   env=dict(self.env, FES_TEST_INSTALL='block'),
                                   text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        try:
            limit = time.monotonic() + 5
            while time.monotonic() < limit:
                if (self.root / 'log').exists() and 'installer ' in (self.root / 'log').read_text():
                    break
                time.sleep(.02)
            else:
                self.fail('installer fixture did not start')
            os.kill(process.pid, signal.SIGTERM)
            _, stderr = process.communicate(timeout=10)
            self.assertNotEqual(process.returncode, 0, stderr)
            self.assertEqual(self.status(REGULAR), 'active')
            self.assertEqual(self.status(NIGHTLY), 'active')
        finally:
            if process.poll() is None:
                process.kill()
                process.wait()

    def test_two_wrappers_cannot_interleave_timer_state(self):
        first = subprocess.Popen(['bash', str(SCRIPT), 'a' * 64, 'b' * 64],
                                 env=dict(self.env, FES_TEST_INSTALL='block'),
                                 text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        try:
            limit = time.monotonic() + 5
            while time.monotonic() < limit:
                if (self.root / 'log').exists() and 'installer ' in (self.root / 'log').read_text():
                    break
                time.sleep(.02)
            else:
                self.fail('first installer fixture did not start')
            second = self.run_wrapper()
            self.assertNotEqual(second.returncode, 0)
            self.assertIn('another baseline poller adoption is active', second.stderr)
            _, stderr = first.communicate(timeout=10)
            self.assertEqual(first.returncode, 0, stderr)
            self.assertEqual(self.status(REGULAR), 'active')
            self.assertEqual(self.status(NIGHTLY), 'active')
        finally:
            if first.poll() is None:
                first.kill()
                first.wait()

    def test_unexpected_timer_state_refuses_before_mutation(self):
        self.state(REGULAR, 'failed')
        result = self.run_wrapper()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.status(REGULAR), 'failed')
        self.assertEqual(self.status(NIGHTLY), 'active')
        self.assertNotIn('stop ', (self.root / 'log').read_text())


if __name__ == '__main__':
    unittest.main()
