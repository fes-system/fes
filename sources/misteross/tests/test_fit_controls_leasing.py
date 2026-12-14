"""The saved fit controls run only while private work and Quartus leases are held."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock


ROOT = Path(__file__).resolve().parents[1]
CONTROLS = ROOT / 'docs/validation/2026-11-29-de25-pcxt-fit-controls'


class FitControlsLeaseTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.base = Path(self.tmp.name)
        self.root = self.base / 'fixture'
        self.controls = self.root / 'docs/validation/2026-11-29-de25-pcxt-fit-controls'
        self.controls.mkdir(parents=True)
        scripts = self.root / 'scripts'
        scripts.mkdir()
        self.outputs = self.base / 'output'
        self.src = self.base / 'input'
        self.src.mkdir()
        (self.src / 'golden_top.qsf').write_text('set_global_assignment -name NUM_PARALLEL_PROCESSORS 8\n')
        (self.src / 'output_files').mkdir()
        self.bin = self.base / 'bin'
        self.bin.mkdir()
        self.slot = self.base / 'private-pro.lock'
        self.invocations = self.base / 'invocations.jsonl'
        self.wrapper = self.base / 'wrappers.jsonl'
        self.delay = self.base / 'delay'
        self.started = self.base / 'started'
        self.release = self.base / 'release'
        self.fail_marker = self.base / 'fail'
        self.cap = self.base / 'cap'
        self.shim = self.base / 'shim.so'
        self.shim.write_text('test-only invalid preload file')

        # Run the real wrapper with private pools and admission state. It
        # launches a fake fitter and never touches a real shared host lease.
        (scripts / 'quartus_jobs.py').write_text(f'''import json, sys
sys.path.insert(0, {str(ROOT)!r})
from scripts import quartus_jobs as jobs, quartus_tools as tools
tools.LEASE_POOLS = {{}}
tools.DEFAULT_POOL = {{"pro": ({str(self.slot)!r},), "lite": ({str(self.slot)!r},)}}
jobs.ADMISSION_LOCK = {str(self.base / 'admission.lock')!r}
jobs.ADMISSION_WAITERS = {str(self.base / 'waiters')!r}
jobs.RUNS_ROOT = __import__('pathlib').Path({str(self.base / 'runs')!r})
jobs._mem_available_kib = lambda: 500 * 1024 ** 2
jobs.shutil.disk_usage = lambda path: __import__('types').SimpleNamespace(free=100 * 2**30)
jobs.KILL_GRACE_SECONDS = 0.2
run = jobs.run
def checked_run(*args, **kwargs):
    with open({str(self.wrapper)!r}, 'a') as stream:
        stream.write(json.dumps({{"args": args, "cap": kwargs.get("cap_seconds")}}) + "\\n")
    if __import__('pathlib').Path({str(self.cap)!r}).exists():
        kwargs['cap_seconds'] = 0.5
    return run(*args, **kwargs)
jobs.run = checked_run
raise SystemExit(jobs.main(sys.argv[1:]))
''')
        for name in ('taskset', 'setarch'):
            self._executable(self.bin / name, '#!/bin/sh\nshift 2\nexec "$@"\n')
        self._executable(self.bin / 'quartus_fit', f'''#!/usr/bin/python3
import fcntl, json, os, pathlib, sys, time
slot = os.open({str(self.slot)!r}, os.O_RDWR)
try:
    fcntl.flock(slot, fcntl.LOCK_EX | fcntl.LOCK_NB)
    held = False
except BlockingIOError:
    held = True
with open({str(self.invocations)!r}, 'a') as stream:
    stream.write(json.dumps({{"held": held, "argv": sys.argv[1:], "env": dict(os.environ)}}) + "\\n")
pathlib.Path({str(self.started)!r}).touch()
if pathlib.Path({str(self.fail_marker)!r}).exists():
    raise SystemExit(9)
if pathlib.Path({str(self.delay)!r}).exists():
    while not pathlib.Path({str(self.release)!r}).exists(): time.sleep(0.05)
out = pathlib.Path('output_files'); out.mkdir(exist_ok=True)
for suffix in ('fit.place.rpt', 'fit.route.rpt', 'fit.plan.rpt', 'fit.summary'):
    (out / ('golden_top.' + suffix)).write_text('ALMs used in final placement ; 10\\n')
print('Processing started fake')
''')
        for name in ('fes2182-detfit.sh', 'fes2182-planonce3.sh'):
            text = (CONTROLS / name).read_text()
            text = text.replace('/data/projects/fes-de25-pc386/d12/A6-pcxt/signoff/combined/hps/project', str(self.src))
            text = text.replace('/data/projects/fes-2182', str(self.outputs))
            text = text.replace('/data/altera_pro/26.3/quartus/bin', str(self.bin))
            text = text.replace(f'{self.outputs}/shim/fes2182_detshim3.so', str(self.shim))
            text = text.replace('PATH=/usr/bin:/bin', f'PATH={self.bin}:/usr/bin:/bin')
            (self.controls / name).write_text(text)

    def _executable(self, path, text):
        path.write_text(text)
        path.chmod(0o755)

    def _environment(self, **extra):
        env = dict(os.environ, PATH=f'{self.bin}:/usr/bin:/bin', **extra)
        env.pop('FES_QUARTUS_RUN_DIR', None)
        env.pop('FES_QUARTUS_NOTIFY', None)
        return env

    def _run(self, name, **extra):
        env = self._environment(**extra)
        started = time.monotonic()
        try:
            return subprocess.run(['bash', str(self.controls / name)], env=env, text=True, capture_output=True, timeout=80)
        except subprocess.TimeoutExpired as exc:
            elapsed = time.monotonic() - started
            invocations = len(self._records(self.invocations)) if self.invocations.exists() else 0
            results_files = sorted(self.outputs.glob('*/results.txt'))
            results_text = '\n'.join(f'{p.parent.name}: {p.read_text()}' for p in results_files)
            stdout = exc.stdout.decode(errors='replace') if isinstance(exc.stdout, bytes) else (exc.stdout or '')
            stderr = exc.stderr.decode(errors='replace') if isinstance(exc.stderr, bytes) else (exc.stderr or '')
            self.fail(
                f'{name} timed out after {elapsed:.2f}s (limit={exc.timeout}s, '
                f'invocations={invocations})\nresults:\n{results_text[-1000:]}\n'
                f'stdout tail:\n{stdout[-1000:]}\nstderr tail:\n{stderr[-1000:]}'
            )

    def _records(self, path):
        return [json.loads(line) for line in path.read_text().splitlines()]

    def test_real_wrapper_holds_private_lease_and_passes_controlled_command(self):
        result = self._run('fes2182-detfit.sh', OUT='test', REPS='1', CPU='3')
        self.assertEqual(result.returncode, 0, result.stderr)
        fitter = self._records(self.invocations)
        wrapper = self._records(self.wrapper)
        self.assertEqual(len(fitter), 1)
        self.assertTrue(fitter[0]['held'])
        self.assertEqual(fitter[0]['env']['LD_PRELOAD'], str(self.shim))
        self.assertEqual(fitter[0]['env']['LANG'], 'C')
        self.assertEqual(fitter[0]['env']['PATH'], f'{self.bin}:/usr/bin:/bin')
        self.assertNotIn('FES_QUARTUS_RUN_DIR', fitter[0]['env'])
        self.assertEqual(wrapper[0]['args'][:2], ['pro', ''])
        self.assertEqual(wrapper[0]['cap'], 240 * 60)
        argv = wrapper[0]['args'][2]
        for expected in ('env', '-i', f'LD_PRELOAD={self.shim}', 'taskset', '-c', '3', 'setarch', 'x86_64', '-R'):
            self.assertIn(expected, argv)
        self.assertEqual(Path(argv[argv.index('-R') + 1]).name, 'quartus_fit')
        self.assertIn('--read_settings_files=on', fitter[0]['argv'])
        self.assertIn('--write_settings_files=off', fitter[0]['argv'])

    def test_plan_and_place_use_pro_lease_and_stop_before_reports_on_failure(self):
        result = self._run('fes2182-planonce3.sh')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn('automatic prune', result.stderr)
        records = self._records(self.invocations)
        self.assertEqual(len(records), 12)
        self.assertTrue(all(item['held'] for item in records))
        self.assertEqual(sum('--plan' in item['argv'] for item in records), 4)
        self.assertEqual(sum('--place' in item['argv'] for item in records), 8)
        self.fail_marker.touch()
        result = self._run('fes2182-planonce3.sh')
        self.assertEqual(result.returncode, 9, result.stderr)
        self.assertIn('fit failed; reports not read', (self.outputs / 'fit-planonce3/results.txt').read_text())
        self.assertEqual(len(self._records(self.invocations)), 13)

    def test_existing_outer_pro_lease_does_not_deadlock_nested_wrapper(self):
        code = f"""import sys
sys.path.insert(0, {str(ROOT)!r})
from scripts import quartus_jobs as jobs, quartus_tools as tools
tools.LEASE_POOLS = {{}}
tools.DEFAULT_POOL = {{'pro': ({str(self.slot)!r},), 'lite': ({str(self.slot)!r},)}}
jobs.ADMISSION_LOCK = {str(self.base / 'admission.lock')!r}
jobs.ADMISSION_WAITERS = {str(self.base / 'waiters')!r}
jobs.RUNS_ROOT = __import__('pathlib').Path({str(self.base / 'runs')!r})
jobs._mem_available_kib = lambda: 500 * 1024 ** 2
jobs.shutil.disk_usage = lambda path: __import__('types').SimpleNamespace(free=100 * 2**30)
raise SystemExit(jobs.run('pro', 'outer', ['bash', {str(self.controls / 'fes2182-detfit.sh')!r}],
                          sample_seconds=0.2, cap_seconds=15))
"""
        env = self._environment(OUT='nested', REPS='1')
        result = subprocess.run([sys.executable, '-c', code], env=env, text=True,
                                capture_output=True, timeout=25)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertTrue(self._records(self.invocations)[0]['held'])

    def test_same_output_is_locked_during_fit_and_timeout_stops_before_reports(self):
        self.delay.touch()
        env = self._environment(OUT='busy', REPS='1')
        first = subprocess.Popen(['bash', str(self.controls / 'fes2182-detfit.sh')], env=env,
                                 text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        try:
            deadline = time.monotonic() + 30
            while not self.started.exists() and first.poll() is None and time.monotonic() < deadline:
                time.sleep(0.05)
            self.assertTrue(self.started.exists())
            sentinel = self.outputs / 'busy/project/sentinel'
            sentinel.write_text('still present')
            second = self._run('fes2182-detfit.sh', OUT='busy', REPS='1')
            self.assertEqual(second.returncode, 75, second.stderr)
            self.assertEqual(sentinel.read_text(), 'still present')
            self.release.touch()
            _, stderr = first.communicate(timeout=30)
            self.assertEqual(first.returncode, 0, stderr)
        finally:
            self.release.touch()
            if first.poll() is None:
                first.terminate()
                first.wait(timeout=10)
        self.release.unlink()
        self.started.unlink()
        self.cap.touch()
        capped = self._run('fes2182-detfit.sh', OUT='capped', REPS='1')
        self.assertEqual(capped.returncode, 124, capped.stderr)
        self.assertIn('fit failed; reports not read', (self.outputs / 'capped/results.txt').read_text())

    def test_run_timeout_reports_diagnostics(self):
        run_out = self.outputs / 'fit-planonce3'
        run_out.mkdir(parents=True, exist_ok=True)
        (run_out / 'results.txt').write_text('plan failed early\n')
        timeout_exc = subprocess.TimeoutExpired(
            cmd=['bash', 'fes2182-planonce3.sh'],
            timeout=80,
            output='out-line\n',
            stderr='err-line\n',
        )
        with mock.patch.object(subprocess, 'run', side_effect=timeout_exc):
            with self.assertRaises(self.failureException) as ctx:
                self._run('fes2182-planonce3.sh')
        msg = str(ctx.exception)
        self.assertIn('timed out after', msg)
        self.assertIn('invocations=0', msg)
        self.assertIn('fit-planonce3: plan failed early', msg)
        self.assertIn('out-line', msg)
        self.assertIn('err-line', msg)


if __name__ == '__main__':
    unittest.main()
