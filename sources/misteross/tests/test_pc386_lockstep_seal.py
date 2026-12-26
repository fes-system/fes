import fcntl
import importlib.util
import json
from pathlib import Path
import tempfile
import sys
import unittest
from unittest import mock
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'cores/fes-pc386/tools'))

spec = importlib.util.spec_from_file_location('candidate',
    Path(__file__).resolve().parents[1] / 'cores/fes-pc386/tools/build_pc386_with_lockstep.py')
candidate = importlib.util.module_from_spec(spec)
spec.loader.exec_module(candidate)
import pc386_owned_job


class OrchestratorTest(unittest.TestCase):
    def setUp(self):
        # These short fake commands use /tmp, not the production build disk.
        disk = mock.patch.object(pc386_owned_job.shutil, 'disk_usage', return_value=mock.Mock(free=40 * 1024**3))
        disk.start()
        self.addCleanup(disk.stop)
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        (self.root / 'scripts').mkdir()
        self.runner = self.root / 'scripts/test_fes_i386_lockstep.py'
        self.i486_runner = self.root / 'scripts/test_fes_i486_lockstep.py'
        self.sealer = self.root / 'cores/fes-pc386/tools/build_pc386_product.py'
        self.launcher = self.sealer.parent / 'pc386_run_lockstep.py'
        self.sealer.parent.mkdir(parents=True)
        self.firmware = self.root / 'cores/fes-pc386/firmware/fes_at/build.py'
        self.firmware.parent.mkdir(parents=True)
        self.firmware.write_text('''import json,sys
from pathlib import Path
root=Path.cwd(); (root/'firmware-args.json').write_text(json.dumps(sys.argv[1:]))
with (root/'events').open('a') as f: f.write('firmware\\n')
if (root/'firmware-fails').exists(): raise SystemExit(9)
''')
        # The stock runners; the core's launcher runs them in a private directory.
        self.runner.write_text('raise AssertionError("the launcher runs the suite")')
        self.i486_runner.write_text('raise AssertionError("the launcher runs the 486 suite")')
        self.launcher.write_text('''import json,sys
from pathlib import Path
root=Path.cwd(); args=sys.argv[1:]; out=Path(args[args.index('--output')+1]); args=args[2:]
(root/'suite-args.json').write_text(json.dumps(args))
with (root/'events').open('a') as f: f.write('suite\\n')
mode=(root/'mode').read_text() if (root/'mode').exists() else 'pass'
if mode != 'missing': (out/'report.json').write_text('fresh')
if mode == 'fail': raise SystemExit(7)
''')
        self.sealer.write_text('''import json,sys
from pathlib import Path
root=Path.cwd(); args=sys.argv[1:]
assert Path(args[args.index('--lockstep-report')+1]).read_text() == 'fresh'
with (root/'events').open('a') as f: f.write('seal\\n')
(root/'seal-args.json').write_text(json.dumps(args))
''')

    def run_build(self, **kw):
        opts = dict(cache_root=None, gpu_router=None, seed=None, package_output=None)
        opts.update(kw)
        return candidate.build(self.root, **opts)

    def test_fresh_full_netlist_report_passes_to_the_producer(self):
        self.assertEqual(self.run_build(cache_root=Path('/cache'), gpu_router='CUDA', seed=4,
                                        package_output=Path('/packages')), 0)
        suite = json.loads((self.root/'suite-args.json').read_text())
        seal = json.loads((self.root/'seal-args.json').read_text())
        # The seal checks the ROM hex but never writes it, so the firmware
        # recipe runs first (#1984 S1).
        self.assertEqual(json.loads((self.root/'firmware-args.json').read_text()), ['--rom'])
        self.assertEqual((self.root/'events').read_text().splitlines(), ['firmware', 'suite', 'seal'])
        self.assertEqual(suite, ['--netlist', '--cache-root', '/cache', '--gpu-router', 'CUDA'])
        report = Path(seal[seal.index('--lockstep-report') + 1])
        self.assertEqual(report.parent.parent, self.root / 'build/sim/fes-i386-lockstep-runs')
        self.assertEqual(seal, ['--root', str(self.root), '--lockstep-report', str(report), '--cache-root', '/cache',
                                '--gpu-router', 'CUDA', '--seed', '4', '--package-output', '/packages'])

    def test_download_does_not_change_the_suite_selection(self):
        self.assertEqual(self.run_build(download=True), 0)
        self.assertEqual(json.loads((self.root / 'suite-args.json').read_text()), ['--netlist', '--download'])
        self.assertTrue((self.root / 'seal-args.json').exists())

    def test_off_router_propagates_to_suite_and_seal(self):
        self.assertEqual(self.run_build(cache_root=Path('/cache'), gpu_router='OFF', seed=4), 0)
        self.assertEqual(json.loads((self.root / 'suite-args.json').read_text()),
                         ['--netlist', '--cache-root', '/cache', '--gpu-router', 'OFF'])
        seal = json.loads((self.root / 'seal-args.json').read_text())
        self.assertEqual(seal[seal.index('--gpu-router') + 1], 'OFF')

    def test_each_run_forwards_its_own_fresh_report(self):
        self.assertEqual(self.run_build(download=True, gpu_router='CUDA'), 0)
        self.assertEqual(json.loads((self.root/'firmware-args.json').read_text()), ['--rom', '--download'])
        self.assertEqual((self.root/'events').read_text().splitlines(), ['firmware', 'suite', 'seal'])
        suite = json.loads((self.root / 'suite-args.json').read_text())
        self.assertEqual(suite, ['--netlist', '--download', '--gpu-router', 'CUDA'])
        args = json.loads((self.root / 'seal-args.json').read_text())
        self.assertEqual(args[args.index('--gpu-router') + 1], 'CUDA')
        first = Path(args[args.index('--lockstep-report') + 1])
        self.assertTrue(first.is_file())
        self.assertEqual(self.run_build(download=True, gpu_router='CUDA'), 0)
        args = json.loads((self.root / 'seal-args.json').read_text())
        second = Path(args[args.index('--lockstep-report') + 1])
        self.assertNotEqual(first, second)
        self.assertEqual(first.read_text(), 'fresh')
        self.assertEqual(second.read_text(), 'fresh')
        self.assertEqual(self.run_build(download=False), 0)
        self.assertEqual(json.loads((self.root/'firmware-args.json').read_text()), ['--rom'])

    def test_product_firmware_failure_stops_before_lockstep_and_seal(self):
        self.launcher.write_text('raise AssertionError("must not run")')
        (self.root / 'firmware-fails').write_text('fail')
        self.assertEqual(self.run_build(download=True), 9)
        self.assertEqual((self.root/'events').read_text().splitlines(), ['firmware'])
        self.assertFalse((self.root/'suite-args.json').exists())
        self.assertFalse((self.root/'seal-args.json').exists())

    def test_product_firmware_timeout_stops_before_lockstep_and_seal(self):
        self.launcher.write_text('raise AssertionError("must not run")')
        with mock.patch.object(pc386_owned_job, 'run', side_effect=TimeoutError) as run:
            self.assertEqual(self.run_build(download=True), 124)
        self.assertEqual(run.call_count, 1)
        self.assertEqual(run.call_args.kwargs['timeout'], 15 * 60)
        self.assertFalse((self.root/'events').exists())

    def test_product_refuses_symlinked_firmware_before_any_command(self):
        self.launcher.write_text('raise AssertionError("must not run")')
        target = self.root / 'outside.py'
        target.write_text('raise AssertionError("must not run")')
        self.firmware.unlink()
        self.firmware.symlink_to(target)
        with self.assertRaisesRegex(ValueError, 'non-symlinked'):
            self.run_build(download=True)
        self.assertFalse((self.root/'events').exists())

    def test_product_build_lock_rejects_a_concurrent_owner(self):
        directory = self.root / 'build/sim'
        directory.mkdir(parents=True)
        with (directory / '.pc386-product.lock').open('wb') as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            with self.assertRaisesRegex(ValueError, 'another pc386 product build'):
                self.run_build()
        self.assertFalse((self.root / 'suite-args.json').exists())

    def test_product_launcher_preserves_stock_suite_arguments_and_output(self):
        tools = self.root / 'cores/fes-pc386/tools'
        source = Path(__file__).resolve().parents[1] / 'cores/fes-pc386/tools/pc386_run_lockstep.py'
        launcher = tools / source.name
        launcher.write_bytes(source.read_bytes())
        (self.root / 'scripts/__init__.py').write_text('')
        self.runner.write_text('''import json,sys
from pathlib import Path
class State: pass
OUTPUT=Path('/unused')
oracle=State(); oracle.BUILD=Path('/shared-oracle')
vectors=State(); vectors.OUTPUT=Path('/shared-vectors')
def main():
    oracle.BUILD.mkdir(exist_ok=True); (oracle.BUILD/'new').write_text('oracle')
    vectors.OUTPUT.mkdir(exist_ok=True); (vectors.OUTPUT/'new').write_text('corpus')
    (OUTPUT/'report.json').write_text(json.dumps({'arguments':sys.argv[1:],
        'oracle':str(oracle.BUILD), 'vectors':str(vectors.OUTPUT)}))
    return 0
''')
        self.i486_runner.write_text('''import json,sys
from pathlib import Path
class State: pass
OUTPUT=Path('/unused-i486')
oracle=State(); oracle.BUILD=Path('/shared-oracle'); oracle.OUTPUT=Path('/shared-oracle-l4')
def main():
    OUTPUT.mkdir(parents=True, exist_ok=True)
    oracle.OUTPUT.mkdir(parents=True, exist_ok=True); (oracle.OUTPUT/'new').write_text('l4')
    (OUTPUT/'report.json').write_text(json.dumps({'arguments':sys.argv[1:],
        'oracle_build':str(oracle.BUILD), 'oracle_out':str(oracle.OUTPUT)}))
    return 0
''')
        shared_oracle = self.root / 'build/sim/fes-i386-oracle'
        shared_corpus = self.root / 'build/sim/fes-i386-vectors'
        for directory in (shared_oracle, shared_corpus):
            directory.mkdir(parents=True)
            (directory / 'sentinel').write_text('untouched')
        output = self.root / 'build/sim/fes-i386-lockstep-runs/run-first'
        output.mkdir(parents=True, mode=0o700)
        import subprocess
        args = [sys.executable, str(launcher), '--output', str(output), '--netlist', '--download',
                '--gpu-router', 'CUDA']
        subprocess.run(args, cwd=self.root, check=True)
        report = json.loads((output / 'report.json').read_text())
        self.assertEqual(report['arguments'], ['--netlist', '--download', '--gpu-router', 'CUDA'])
        self.assertEqual(report['oracle'], str(output / 'oracle'))
        self.assertEqual(report['vectors'], str(output / 'vectors'))
        self.assertEqual(report['i486']['arguments'],
                         ['--identity', '486sx', '--netlist', '--download', '--gpu-router', 'CUDA'])
        self.assertEqual(report['i486']['oracle_build'], str(output / 'oracle'))
        self.assertEqual(report['i486']['oracle_out'], str(output / 'oracle/bin-level4'))
        self.assertEqual((shared_oracle / 'sentinel').read_text(), 'untouched')
        self.assertEqual((shared_corpus / 'sentinel').read_text(), 'untouched')
        refused = subprocess.run(args, cwd=self.root, capture_output=True)
        self.assertNotEqual(refused.returncode, 0)
        self.assertTrue((output / 'report.json').is_file())

    def test_failure_or_missing_report_never_launches_sealer(self):
        for mode in ('fail', 'missing'):
            with self.subTest(mode=mode):
                (self.root/'mode').write_text(mode)
                if mode == 'fail': self.assertEqual(self.run_build(), 7)
                else:
                    with self.assertRaisesRegex(ValueError, 'did not write a regular report'):
                        self.run_build()
                self.assertFalse((self.root/'seal-args.json').exists())

    def test_symlinked_runner_launcher_or_sealer_is_refused_before_execution(self):
        for path in (self.runner, self.i486_runner, self.launcher, self.sealer):
            with self.subTest(name=path.name):
                saved = path.read_bytes()
                marker = self.root / 'escaped'
                target = self.root / 'outside.py'
                target.write_text(f"from pathlib import Path; Path({str(marker)!r}).write_text('bad')")
                path.unlink()
                path.symlink_to(target)
                with self.assertRaisesRegex(ValueError, 'non-symlinked'):
                    self.run_build()
                self.assertFalse(marker.exists())
                self.assertFalse((self.root / 'events').exists())
                self.assertFalse((self.root / 'build/sim/fes-i386-lockstep-runs').exists())
                path.unlink()
                path.write_bytes(saved)

    def test_invalid_seed_fails_before_running_the_suite(self):
        for seed in (0, -1, 0x80000000, True):
            with self.subTest(seed=seed), self.assertRaisesRegex(ValueError, 'Quartus seed'):
                self.run_build(seed=seed)
        self.assertFalse((self.root/'events').exists())
        self.assertFalse((self.root/'build/sim/fes-i386-lockstep-runs').exists())

if __name__ == '__main__': unittest.main()
