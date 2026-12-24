import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import textwrap
import unittest

from scripts import runtime_tests

ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / 'sources/libmister-runtime/tests/incremental_build_test.sh'
HEADERS = ('include/libmister-runtime/runtime.h', 'src/native/artifacts.hpp',
           'src/native/hardware.hpp', 'src/native/linux/mmio.hpp',
           'src/daemon/protocol.hpp', 'src/linux/production_hardware.hpp',
           'tests/support/fake_hardware.hpp')


class RuntimeChecks(unittest.TestCase):
    def test_selection_keeps_build_and_uncertain_inputs_exhaustive(self):
        source = 'sources/libmister-runtime/src/native/hardware.cpp'
        for paths, full, target in (
            ([source], False, 'test-routine'),
            ([source, 'docs/development.md'], False, 'test-routine'),
            (['sources/libmister-runtime/tests/unit/input_test.cpp'], False, 'test-routine'),
            ([source], True, 'test'), (None, False, 'test'), ([], False, 'test'),
            (['<new-branch>'], False, 'test'),
            ([source, 'sources/libmister-runtime/Makefile'], False, 'test'),
            ([source, 'sources/libmister-runtime/tests/incremental_build_test.sh'], False, 'test'),
            ([source, 'scripts/runtime_tests.py'], False, 'test'),
            ([source, 'third_party/vendor.hpp'], False, 'test'),
            (['sources/libmister-runtime/src/../Makefile'], False, 'test'),
            ([source, 'unknown'], False, 'test')):
            with self.subTest(paths=paths, full=full):
                self.assertEqual(runtime_tests.command(paths, 3, full)['argv'],
                                 ['make', '-j3', target])

    def test_incremental_build_target_requires_the_functional_suite(self):
        makefile = (ROOT / 'sources/libmister-runtime/Makefile').read_text()
        target = re.search(r'(?m)^incremental-build-test:\s*(.*)$', makefile)
        self.assertIsNotNone(target)
        self.assertIn('run-tests', target.group(1).split())

    def test_runtime_test_targets_run_archive_audit_without_hardcoded_count(self):
        makefile = (ROOT / 'sources/libmister-runtime/Makefile').read_text()
        for name in ('test-routine', 'test'):
            with self.subTest(target=name):
                match = re.search(rf'(?m)^{name}:[^\n]*\n((?:\t[^\n]*\n)+)', makefile)
                self.assertIsNotNone(match)
                recipe = match.group(1).splitlines()
                active_idx = next((i for i, line in enumerate(recipe) if '$(MAKE) active-tree-test' in line), None)
                audit_idx = next((i for i, line in enumerate(recipe) if '$(MAKE) archive-audit' in line), None)
                self.assertIsNotNone(active_idx)
                self.assertIsNotNone(audit_idx)
                self.assertGreater(audit_idx, active_idx)
        audit = re.search(r'(?m)^archive-audit:[^\n]*\n((?:\t[^\n]*\n)+)', makefile)
        self.assertIsNotNone(audit)
        self.assertIsNone(re.search(r'member_count["\']?\s*(?:==|=|-eq)\s*["\']?\d+', audit.group(1)))

    def test_production_hardware_overrides_every_hardware_virtual_method(self):
        runtime_h = (ROOT / 'sources/libmister-runtime/include/libmister-runtime/runtime.h').read_text()
        prod_cpp = (ROOT / 'sources/libmister-runtime/src/linux/production_hardware.cpp').read_text()
        hw_block = runtime_h.split('class Hardware {', 1)[1].split('\n};', 1)[0]
        hw_methods = set(re.findall(r'\bvirtual\s+[^(\n~]+\b(\w+)\s*\(', hw_block))
        ph_block = prod_cpp.split('class ProductionHardware', 1)[1].split('\n};', 1)[0]
        ph_overrides = set(re.findall(r'\b(\w+)\s*\([^)]*\)\s*(?:const\s*)?override', ph_block))
        self.assertTrue(hw_methods)
        self.assertEqual(hw_methods - ph_overrides, set())
        self.assertIn('ServiceConsole', ph_overrides)
        self.assertIn('hardware_->ServiceConsole(lines)', ph_block)

    def fixture(self, root, dependent=True, stale=False):
        for header in HEADERS:
            path = root / header
            path.parent.mkdir(parents=True, exist_ok=True)
            path.touch()
            os.utime(path, (100, 100))
        binary = root / 'binary'
        binary.write_text('#!/bin/sh\nexit 0\n')
        binary.chmod(0o755)
        os.utime(binary, (50 if stale else 200, 50 if stale else 200))
        (root / 'Makefile').write_text('binary: ' + (' '.join(HEADERS) if dependent else '') +
                                      '\n\t@echo rebuilt >> mutations\n')

    def test_dependency_query_detects_missing_edges_and_stale_baseline_without_mutation(self):
        for dependent, stale, success in ((True, False, True), (False, False, False),
                                         (True, True, False)):
            with self.subTest(dependent=dependent, stale=stale), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                self.fixture(root, dependent, stale)
                before = {p: p.stat().st_mtime_ns for p in root.rglob('*') if p.is_file()}
                result = subprocess.run(['bash', str(SCRIPT), '--check-only', str(root), 'binary'],
                                        capture_output=True, text=True)
                self.assertEqual(result.returncode == 0, success, result.stdout + result.stderr)
                self.assertEqual(before, {p: p.stat().st_mtime_ns for p in before})
                self.assertFalse((root / 'mutations').exists())

    def test_real_header_rebuild_preserves_edges_without_rerunning_functional_cases(self):
        for dependent in (True, False):
            with self.subTest(dependent=dependent), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                self.fixture(root, dependent)
                executable = '#!/bin/sh\necho ran >> executions\n'
                (root / 'binary').write_text(executable)
                (root / 'binary-source').write_text(executable)
                os.utime(root / 'binary', (200, 200))
                (root / 'Makefile').write_text(
                    'binary: ' + (' '.join(HEADERS) if dependent else '') +
                    '\n\tcp binary-source binary\n\tchmod +x binary\n' +
                    '\t@echo rebuilt >> builds\n' +
                    'run-tests: binary\n\t./binary\n')
                subprocess.run(['make', 'run-tests'], cwd=root, check=True, capture_output=True)
                before = {header: (root / header).stat().st_mtime_ns for header in HEADERS}
                result = subprocess.run(['bash', str(SCRIPT), str(root), 'binary'],
                                        capture_output=True, text=True)
                self.assertEqual(result.returncode == 0, dependent, result.stdout + result.stderr)
                self.assertEqual((root / 'executions').read_text().splitlines(), ['ran'])
                self.assertEqual(before, {header: (root / header).stat().st_mtime_ns for header in HEADERS})
                if dependent:
                    self.assertEqual((root / 'builds').read_text().splitlines(), ['rebuilt'])
                else:
                    self.assertIn('did not rebuild test binary', result.stderr)
                    self.assertFalse((root / 'builds').exists())

    def test_workflow_executes_shared_selection_and_propagates_make_failure(self):
        workflow = (ROOT / '.github/workflows/check.yml').read_text()
        runtime = workflow.split('  runtime:\n', 1)[1].split('  contracts:\n', 1)[0]
        script = textwrap.dedent(re.search(r'        run: \|\n(.*)', runtime, re.S).group(1))
        for paths, target in ((['sources/libmister-runtime/src/runtime.cpp'], 'test-routine'),
                              (['sources/libmister-runtime/Makefile'], 'test'),
                              (['<new-branch>'], 'test')):
            for status in (0, 7):
                with self.subTest(paths=paths, status=status), tempfile.TemporaryDirectory() as tmp:
                    root = Path(tmp)
                    make = root / 'make'
                    make.write_text('#!/bin/sh\nprintf "%s\\n" "$*" > "$COMMAND_LOG"\nexit "$MAKE_STATUS"\n')
                    make.chmod(0o755)
                    selection = root / 'fes-ci-plan'
                    selection.mkdir()
                    (selection / 'changed-paths.json').write_text(json.dumps(paths))
                    result = subprocess.run(['bash', '-e', '-c', script], cwd=ROOT,
                        capture_output=True, text=True, env={**os.environ,
                        'PATH': str(root) + os.pathsep + os.environ['PATH'],
                        'RUNNER_TEMP': str(root), 'MAKE_STATUS': str(status),
                        'COMMAND_LOG': str(root / 'commands')})
                    self.assertEqual(result.returncode, status)
                    self.assertEqual((root / 'commands').read_text().strip(), '-j2 ' + target)
                    self.assertEqual(json.loads(result.stdout)['status'],
                                     'passed' if status == 0 else 'failed')
