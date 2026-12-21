"""Host-only closure, key, and read-audit checks."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from scripts.compiler_read_audit import ReadAuditError, python_source_guard, verify_traces
from scripts.functional_execution import AuditedRoots, source_roots_for_inputs, source_roots_for_producer
from scripts.source_closure import ROOT, covered, imports, load_manifest, minimize
from scripts.closure_tools.manifest import check, derive, static, main
from scripts import export_core_package as exporter
from tests import test_export_core_package as fixtures


class ManifestTests(unittest.TestCase):
    def test_parse_and_static(self):
        manifest = load_manifest()
        self.assertIn('build_fes_pong', manifest)
        self.assertEqual(manifest['build_fes_pong'], sorted(set(manifest['build_fes_pong'])))
        roots = static('build_fes_pong')
        for expected in ('scripts/build_fes_pong.py', 'scripts/functional_execution.py',
                         'cores/fes-pong/toolchain.lock', 'scripts/pnr_recipe.py',
                         'cores/fes-pong/generated'):
            self.assertTrue(any(expected == root or expected.startswith(root + '/') for root in roots))
        self.assertFalse(any('/sim/' in root or root.endswith('/sim') for root in roots))
        self.assertFalse(any(root.startswith('cores/fes-common/sim') for root in roots))

    def test_session_display_closures_exclude_menu_producer(self):
        from scripts.closure_tools.manifest import required

        manifest = load_manifest()
        display_sources = {
            'cores/fes-menu/rtl/fes_menu_control.v',
            'cores/fes-menu/rtl/fes_menu_reader.v',
            'cores/fes-menu/rtl/fes_menu_video.v',
        }
        for producer in ('build_fes_spectrum_oss', 'build_fes_zx81_oss'):
            roots = manifest[producer]
            self.assertNotIn('scripts/build_fes_menu.py', roots, producer)
            self.assertTrue(display_sources <= required(producer), producer)
            for source in display_sources:
                self.assertTrue(any(source == root or source.startswith(root + '/') for root in roots),
                                (producer, source))

    def test_pcxt_quartus_captures_the_complete_core_and_board_inputs(self):
        from scripts import build_fes_pcxt_quartus as producer
        roots = producer.source_roots(ROOT)
        for path in producer.board.input_paths(ROOT):
            self.assertTrue(covered(str(path), roots), path)
        self.assertIn('cores/fes-pcxt', roots)
        self.assertIn(producer.RECIPE, roots)

    def test_manifest_rejects_unsorted_or_escaping_roots(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp)/'manifest.json'
            for roots in (['scripts/z.py', 'scripts/a.py'], ['../outside']):
                path.write_text(json.dumps({'build_fes_pong':roots}))
                with self.assertRaises(ValueError): load_manifest(path)

    def test_family_closures_live_beside_their_family(self):
        self.assertNotIn('build_fes_spectrum_oss', json.loads((ROOT / 'scripts/source_closures.json').read_text()))
        self.assertIn('build_fes_spectrum_oss', json.loads((ROOT / 'cores/fes-spectrum/source_closures.json').read_text()))
        self.assertIn('build_fes_spectrum_oss', load_manifest())
        with tempfile.TemporaryDirectory() as temp:
            tree = Path(temp) / 'sources/misteross'
            (tree / 'scripts').mkdir(parents=True)
            (tree / 'cores/fes-demo/fes').mkdir(parents=True)
            (tree / 'cores/fes-demo/fes/core.toml').write_text('')
            (Path(temp) / 'config').mkdir()
            (Path(temp) / 'config/core-recipes.toml').write_text(
                'families = ["sources/misteross/cores/fes-demo/fes/core.toml"]\n')
            fes = tree / 'scripts/source_closures.json'
            fes.write_text(json.dumps({'build_fes_pong': ['cores/fes-pong/rtl']}))
            family = tree / 'cores/fes-demo/source_closures.json'
            family.write_text(json.dumps({'build_fes_demo_oss': ['cores/fes-demo/rtl', 'scripts/build_fes_demo_oss.py']}))
            self.assertEqual(sorted(load_manifest(fes)), ['build_fes_demo_oss', 'build_fes_pong'])
            family.write_text(json.dumps({'build_fes_pong': ['cores/fes-demo/rtl']}))
            with self.assertRaisesRegex(ValueError, 'declared twice'):
                load_manifest(fes)
            family.write_text(json.dumps({'build_fes_demo_oss': ['scripts/build_fes_demo_oss.py']}))
            with self.assertRaisesRegex(ValueError, 'family directory'):
                load_manifest(fes)

    def test_record_command_passes_explicit_record_mode(self):
        with tempfile.TemporaryDirectory() as temp, patch('sys.argv', [
            'source_closure.py', 'record', '--producer', 'build_fes_pong',
            '--record', str(Path(temp)/'reads.jsonl'), '--record-only'
        ]), patch('scripts.closure_tools.manifest.subprocess.run') as launched:
            main()
            environment = launched.call_args.kwargs['env']
            self.assertEqual(environment['FES_SOURCE_CLOSURE_RECORD_ONLY'], '1')
            self.assertEqual(environment['FES_SOURCE_READ_RECORD'], str(Path(temp)/'reads.jsonl'))

    def test_fallback_and_manifest_mode(self):
        pins = ['scripts/build_fes_pong.py', 'cores/fes-pong/rtl/top.v']
        self.assertEqual(source_roots_for_producer('missing_producer', pins), source_roots_for_inputs(pins))
        self.assertIs(type(source_roots_for_producer('missing_producer', pins)), list)
        self.assertIsInstance(source_roots_for_producer('build_fes_pong', pins), AuditedRoots)
        with patch.dict(os.environ, {'FES_SOURCE_CLOSURE_BROAD': '1'}):
            self.assertEqual(source_roots_for_producer('build_fes_pong', pins), source_roots_for_inputs(pins))
        with patch.dict(os.environ, {'FES_SOURCE_CLOSURE_AUDIT': '1'}):
            # Audit mode keeps the narrowed roots (same record, same build ID).
            self.assertEqual(source_roots_for_producer('build_fes_pong', pins),
                             source_roots_for_producer('build_fes_pong', pins))
            self.assertIsInstance(source_roots_for_producer('build_fes_pong', pins), AuditedRoots)

    def test_maintenance_is_not_a_producer_dependency(self):
        maintenance = 'scripts/toolchain_cache_maintenance.py'
        verifier = 'scripts/toolchain_cache.py'
        for name, roots in load_manifest().items():
            with self.subTest(producer=name):
                self.assertIn(verifier, imports(name))
                self.assertNotIn(maintenance, imports(name))
                self.assertFalse(any(covered(maintenance, [root]) for root in roots))
                self.assertTrue(any(covered(verifier, [root]) for root in roots))

    def test_toolchain_recipe_files_are_in_every_closure(self):
        # Tool authentication hashes these into the toolchain cache key under the guard.
        from scripts.source_closure import TOOLCHAIN_RECIPE_FILES as RECIPE_FILES
        from scripts.closure_tools.manifest import required
        from scripts import toolchain_cache
        # Tool authentication reads the build driver, launcher and lockfile reader.
        self.assertEqual(RECIPE_FILES, ('scripts/bootstrap-build.sh', 'scripts/bootstrap-build.py', 'scripts/lockfile.py', 'scripts/toolchain_cache.py'))
        self.assertIn("'scripts' / 'bootstrap-build.sh'", Path(toolchain_cache.__file__).read_text().replace('"', "'"))
        manifest = load_manifest()
        for name, roots in manifest.items():
            self.assertTrue(set(RECIPE_FILES) <= required(name), name)
            for path in RECIPE_FILES:
                self.assertTrue(any(path == r or path.startswith(r + '/') for r in roots), (name, path))
        self.assertEqual(check(), len(manifest))

    def test_main_module_picks_the_same_roots_as_the_import(self):
        # Producers write their sidecar record when run as __main__; FES derives the
        # canonical record by importing scripts.<producer>. The roots must agree.
        import sys, types
        from scripts.functional_execution import producer_name
        pins = ['scripts/build_fes_pong.py', 'cores/fes-pong/rtl/top.v']
        for name in load_manifest():
            main_module = types.ModuleType('__main__')
            main_module.__file__ = str(ROOT / 'scripts' / (name + '.py'))
            with patch.dict(sys.modules, {'__main__': main_module}):
                self.assertEqual(producer_name('__main__', ROOT), name)
                self.assertEqual(source_roots_for_producer('__main__', pins),
                                 source_roots_for_producer('scripts.' + name, pins), name)
                self.assertIsInstance(source_roots_for_producer('__main__', pins), AuditedRoots)
        for outside in (None, '/elsewhere/scripts/build_fes_pong.py', str(ROOT / 'build_fes_pong.py')):
            main_module = types.ModuleType('__main__')
            if outside: main_module.__file__ = outside
            with patch.dict(sys.modules, {'__main__': main_module}):
                self.assertIsNone(producer_name('__main__', ROOT))
                self.assertIs(type(source_roots_for_producer('__main__', pins)), list)

    def test_declared_inputs_stay_in_audited_roots(self):
        from scripts.build_fes_coleco_socket_v2 import VIDEO_INPUTS, NATIVE_VIDEO_INPUTS
        for inputs in (VIDEO_INPUTS, NATIVE_VIDEO_INPUTS):
            roots = source_roots_for_producer('build_fes_coleco_socket_v2', inputs)
            self.assertIsInstance(roots, AuditedRoots)
            for path in inputs:
                self.assertTrue(any(path == r or path.startswith(r + '/') for r in roots), path)
        roots = source_roots_for_producer('build_fes_coleco_socket_v2', VIDEO_INPUTS)
        self.assertIn('cores/fes-common/generated/fes_video_part.vh', roots)
        self.assertEqual(roots, sorted(roots))

    def test_minimize_and_derive(self):
        files = {'scripts/a.py', 'scripts/b.py', 'scripts/other/c.py'}
        self.assertEqual(minimize({'scripts/a.py'}, set(), files), ['scripts/a.py'])
        self.assertEqual(minimize({'scripts/a.py', 'scripts/b.py'}, set(), files), ['scripts/a.py', 'scripts/b.py'])
        self.assertEqual(minimize({'scripts/a.py', 'scripts/b.py'}, {'scripts'}, files), ['scripts'])
        with tempfile.TemporaryDirectory() as temp:
            record = Path(temp) / 'reads.jsonl'
            record.write_text(json.dumps({'event':'read','path':'scripts/build_fes_pong.py'})+'\n')
            roots = derive('build_fes_pong', [record])
            self.assertIn('cores/fes-pong/toolchain.lock', roots)
            self.assertIn('scripts/pnr_recipe.py', roots)

    def test_check_rejects_missing_import_and_sim(self):
        roots = static('build_fes_pong')
        missing = [root for root in roots if root != 'scripts/functional_execution.py']
        with self.assertRaisesRegex(ValueError, 'missing required source'):
            check(manifest={'build_fes_pong': missing})
        with self.assertRaisesRegex(ValueError, 'forbidden simulation'):
            check(manifest={'build_fes_pong': sorted(roots + ['cores/fes-common/sim'])})


class GuardTests(unittest.TestCase):
    def test_python_read_and_listing(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp); (root/'in').mkdir(); (root/'out').mkdir(); (root/'build').mkdir()
            (root/'in/a.v').write_text('a'); (root/'out/b.v').write_text('b')
            (root/'out/__pycache__').mkdir()
            (root/'out/b.py').write_text('pass')
            (root/'out/__pycache__/b.cpython-314.pyc').write_bytes(b'bytecode')
            with python_source_guard(root, AuditedRoots(['in'])):
                self.assertEqual((root/'in/a.v').read_text(), 'a')
                self.assertEqual(os.listdir(root/'in'), ['a.v'])
                with self.assertRaises(ReadAuditError): (root/'out/b.v').read_text()
                with self.assertRaises(ReadAuditError): os.listdir(root/'out')
                with self.assertRaises(ReadAuditError):
                    (root/'out/__pycache__/b.cpython-314.pyc').read_bytes()
                (root/'build/output').write_text('x')
                self.assertEqual((root/'build/output').read_text(), 'x')

    def test_audit_mode_records_instead_of_enforcing(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp); (root/'in').mkdir(); (root/'out').mkdir()
            (root/'in/a.v').write_text('a'); (root/'out/b.v').write_text('b')
            log = root/'reads.jsonl'
            with patch.dict(os.environ, {'FES_SOURCE_CLOSURE_AUDIT': '1', 'FES_SOURCE_READ_RECORD': str(log)}):
                with python_source_guard(root, AuditedRoots(['in'])):
                    self.assertEqual((root/'out/b.v').read_text(), 'b')
            self.assertIn({'event': 'read', 'path': 'out/b.v'}, [json.loads(l) for l in log.read_text().splitlines()])
            with python_source_guard(root, AuditedRoots(['in'])):
                with self.assertRaises(ReadAuditError): (root/'out/b.v').read_text()

    def test_dir_fd_relative_opens_are_not_source_reads(self):
        # shutil.rmtree opens children with os.open(name, dir_fd=...); the audit
        # event has no dir_fd, so the name resolves against the working directory.
        import shutil
        with tempfile.TemporaryDirectory() as temp, tempfile.TemporaryDirectory() as scratch:
            root = Path(temp); (root/'in').mkdir(); (root/'out').mkdir()
            (root/'out/b.v').write_text('b')
            (Path(scratch)/'probe/CMakeFiles/inner').mkdir(parents=True)
            (Path(scratch)/'probe/CMakeFiles/inner/x').write_text('x')
            cwd = os.getcwd(); os.chdir(root)
            try:
                with python_source_guard(root, AuditedRoots(['in'])):
                    shutil.rmtree(Path(scratch)/'probe')
                    self.assertFalse((Path(scratch)/'probe').exists())
                    with self.assertRaises(ReadAuditError): open('out/b.v').read()
                    with self.assertRaises(ReadAuditError): os.close(os.open('out/b.v', os.O_RDONLY))
            finally:
                os.chdir(cwd)

    def test_fresh_checkout_build_dir_does_not_list_source_root(self):
        # A producer's first run in a checkout without build/ creates it inside
        # the guard. Without settling the import root first, the next import
        # that misses sys.modules lists the root: "source list ... : .".
        child = r'''
import importlib, os, sys
from pathlib import Path
from unittest.mock import patch
root, other = (Path(path).resolve() for path in sys.argv[1:3])
sys.path[:0] = [str(root)]; sys.path.append(str(other))
import primed  # FileFinder caches the root listing before any guard.
from scripts import compiler_read_audit as audit, functional_execution
from scripts.functional_execution import AuditedRoots

def produce(root, identity_version=2):
    (root / 'build').mkdir(exist_ok=True)  # As _prepare_output does.
    return importlib.import_module(sys.argv[3]).VALUE

namespace = {'PINNED_INPUTS': ('in/a.v',), 'importlib': importlib, 'sys': sys}
producer = audit.guard_functional_source(
    type(produce)(produce.__code__, namespace, 'produce', produce.__defaults__))
with patch.object(functional_execution, 'producer_name', return_value='build_fake'), \
        patch.object(functional_execution, 'source_roots_for_producer',
                     return_value=AuditedRoots(['in'])):
    if sys.argv[4] == 'unsettled':
        with audit.python_source_guard(root, AuditedRoots(['in'])):
            produce(root)
    else:
        print(producer(root))
'''
        with tempfile.TemporaryDirectory() as temp:
            base = Path(temp)
            for case, expected in (('unsettled', 'source list outside audited closure: .'),
                                   ('guarded', 'late-import')):
                root, other = base / case / 'root', base / case / 'other'
                (root / 'in').mkdir(parents=True); other.mkdir()
                (root / 'in/a.v').write_text('a'); (root / 'primed.py').write_text('')
                (other / f'late_{case}.py').write_text("VALUE = 'late-import'\n")
                result = subprocess.run(
                    [sys.executable, '-c', child, str(root), str(other), f'late_{case}', case],
                    cwd=ROOT, env=dict(os.environ, PYTHONPATH=str(ROOT), PYTHONDONTWRITEBYTECODE='1'),
                    capture_output=True, text=True)
                self.assertIn(expected, result.stdout + result.stderr, case)
                self.assertEqual(result.returncode != 0, case == 'unsettled', result.stderr)

    def test_compiler_trace_open(self):
        with tempfile.TemporaryDirectory() as temp:
            root=Path(temp); (root/'in').mkdir(); (root/'out').mkdir(); (root/'trace').mkdir()
            (root/'in/a.v').write_text('a'); (root/'out/b.v').write_text('b')
            trace=root/'trace/open.1'
            def write(path):
                trace.write_text(f'openat(AT_FDCWD, "x", O_RDONLY) = 3<{path}>\n+++ exited with 0 +++\n')
            write(root/'in/a.v'); verify_traces(root/'trace', root, ['in'])
            write(root/'out/b.v')
            with self.assertRaisesRegex(ReadAuditError, 'outside audited closure'):
                verify_traces(root/'trace', root, ['in'])

    def test_compiler_listing_and_record_only(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp); (root/'out').mkdir(); (root/'trace').mkdir()
            trace = root/'trace/open.1'
            trace.write_text(f'getdents64(3<{root}/out>, /* 2 entries */, 32768) = 48\n+++ exited with 0 +++\n')
            with self.assertRaisesRegex(ReadAuditError, 'outside audited closure'):
                verify_traces(root/'trace', root, ['in'])
            record = root/'reads.jsonl'
            with patch.dict(os.environ, {'FES_SOURCE_READ_RECORD':str(record),
                                          'FES_SOURCE_CLOSURE_RECORD_ONLY':'1'}):
                verify_traces(root/'trace', root, ['in'])
            self.assertEqual(json.loads(record.read_text().splitlines()[0]),
                             {'event':'list', 'path':'out'})


class RecordTests(unittest.TestCase):
    setUp = fixtures.ExportCorePackageTests.setUp
    tearDown = fixtures.ExportCorePackageTests.tearDown

    def git(self, *args):
        return fixtures._run('git', *args, cwd=self.repo)

    def test_audited_fields_and_narrowed_bytes(self):
        fields = dict(self.record_fields, dependencies={}, revision=self.revision)
        broad = exporter.functional_record_fields(self.repo, fields, ['abi', 'scripts'], {'gpu_device':0},
                                                    pinned_inputs=['scripts/build.py','abi/fes-gp.json'])
        fallback = exporter.functional_record_fields(self.repo, fields,
            source_roots_for_producer('missing_producer', ['scripts/build.py','abi/fes-gp.json']),
            {'gpu_device':0}, pinned_inputs=['scripts/build.py','abi/fes-gp.json'])
        self.assertEqual(exporter.encode_build_record(broad), exporter.encode_build_record(fallback))
        narrow = exporter.functional_record_fields(self.repo, fields,
            AuditedRoots(['abi/fes-gp.json', 'scripts/build.py']), {'gpu_device':0},
            pinned_inputs=['scripts/build.py','abi/fes-gp.json'])
        self.assertEqual(narrow['parameters']['source_closure_mode'], 'audited-v1')
        before = narrow['source_inputs']
        (self.repo/'scripts/unrelated.py').write_text('x')
        self.git('add','-A'); self.git('commit','-qm','unrelated')
        later = exporter.functional_record_fields(self.repo, fields,
            AuditedRoots(['abi/fes-gp.json', 'scripts/build.py']), {'gpu_device':0},
            pinned_inputs=['scripts/build.py','abi/fes-gp.json'])
        self.assertEqual(before, later['source_inputs'])
        (self.repo/'scripts/build.py').write_text('changed')
        self.git('add','-A'); self.git('commit','-qm','input')
        changed = exporter.functional_record_fields(self.repo, fields,
            AuditedRoots(['abi/fes-gp.json', 'scripts/build.py']), {'gpu_device':0},
            pinned_inputs=['scripts/build.py','abi/fes-gp.json'])
        self.assertNotEqual(before, changed['source_inputs'])

    def test_helper_and_lock_invalidate_but_unrelated_shared_sim_does_not(self):
        (self.repo/'scripts/helper.py').write_text('one')
        (self.repo/'toolchain.lock').write_text('one')
        sim = self.repo/'cores/fes-common/sim/unused.cpp'
        sim.parent.mkdir(parents=True); sim.write_text('one')
        self.git('add','-A'); self.git('commit','-qm','closure fixture')
        fields = dict(self.record_fields, dependencies={}, revision=self.git('rev-parse','HEAD'))
        roots = AuditedRoots(['abi/fes-gp.json', 'scripts/build.py', 'scripts/helper.py', 'toolchain.lock'])
        def inputs():
            return exporter.functional_record_fields(self.repo, fields, roots, {'gpu_device':0},
                       pinned_inputs=['scripts/build.py','abi/fes-gp.json'])['source_inputs']
        before = inputs()
        sim.write_text('two'); self.git('add','-A'); self.git('commit','-qm','sim')
        self.assertEqual(before, inputs())
        for relative in ('scripts/helper.py', 'toolchain.lock'):
            path = self.repo/relative; path.write_text('two')
            self.git('add','-A'); self.git('commit','-qm','edit')
            changed = inputs()
            self.assertNotEqual(before, changed)
            before = changed
