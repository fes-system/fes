"""Host-only tests for the separate video-part read observer."""
import json
import hashlib
import importlib.util
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from scripts.export_core_package import POLICY, source_input_closure
from scripts.functional_execution import source_roots_for_inputs
from scripts.source_closure import covered


ROOT = Path(__file__).resolve().parents[1]
OBSERVER = ROOT / 'tools' / 'audit_video_part_reads.py'
SPEC = importlib.util.spec_from_file_location('audit_video_part_reads', OBSERVER)
OBSERVER_MODULE = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(OBSERVER_MODULE)


class VideoPartReadObserverTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.base = Path(self.temp.name)
        self.root = self.base / 'source'
        (self.root / 'scripts').mkdir(parents=True)
        (self.root / 'scripts' / '__init__.py').write_text('')
        (self.root / 'scripts' / 'helper.py').write_text('VALUE = 42\n')
        (self.root / 'src').mkdir()
        (self.root / 'src' / 'input.v').write_text('module test; endmodule\n')
        (self.root / 'src' / 'notes.md').write_text('metadata\n')
        self.script = self.root / 'scripts' / 'build_video_part.py'

    def run_observer(self, *arguments, output=None, producer='coleco'):
        output = output or self.base / 'observations'
        result = subprocess.run(
            [sys.executable, '-B', str(OBSERVER), '--producer', producer,
             '--root', str(self.root), '--output', str(output), '--', *arguments],
            cwd=self.base, text=True, capture_output=True, check=False,
        )
        return result, output

    def test_actual_entry_imports_reads_lists_and_passes_arguments(self):
        capture = self.base / 'args.json'
        self.script.write_text('''
import json, os, sys
from pathlib import Path
from scripts import helper
root = Path(sys.argv[sys.argv.index('--root') + 1])
assert helper.VALUE == 42
(root / 'src' / 'input.v').read_text()
(root / 'src' / 'notes.md').read_text()
os.listdir(root / 'src')
Path(sys.argv[sys.argv.index('--capture') + 1]).write_text(json.dumps(sys.argv))
''')
        result, output = self.run_observer('--capture', str(capture), '--variant', 'scanlines')
        self.assertEqual(result.returncode, 0, result.stderr)
        args = json.loads(capture.read_text())
        self.assertEqual(args[1:], ['--root', str(self.root), '--capture', str(capture),
                                    '--variant', 'scanlines'])
        records = [json.loads(line) for line in (output / 'python-reads.jsonl').read_text().splitlines()]
        self.assertTrue(any(row.get('event') == 'read' and row.get('path') == 'scripts/helper.py'
                            for row in records), records)
        self.assertTrue(any(row.get('event') == 'read' and row.get('path') == 'src/input.v'
                            for row in records), records)
        self.assertTrue(any(row.get('event') == 'read' and row.get('path') == 'src/notes.md'
                            for row in records), records)
        self.assertTrue(any(row.get('event') == 'list' and row.get('path') == 'src'
                            for row in records), records)
        self.assertEqual((output / 'compiler-reads.jsonl').read_text(), '')
        receipt = json.loads((output / 'result.json').read_text())
        self.assertEqual(receipt['status'], 'completed')
        self.assertEqual(receipt['producer_args'], ['--capture', str(capture), '--variant', 'scanlines'])

    def test_failure_keeps_original_error_and_marks_incomplete(self):
        self.script.write_text('raise RuntimeError("diagnostic sentinel")\n')
        result, output = self.run_observer()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('diagnostic sentinel', result.stderr)
        self.assertEqual(json.loads((output / 'result.json').read_text())['status'], 'failed')

    @unittest.skipUnless(Path('/proc/self/fd').is_dir(), 'requires Linux procfs fd links')
    def test_pipe_and_socket_fds_are_not_reported_as_source_files(self):
        self.script.write_text('''
import os, socket
fd, writer = os.pipe()
with os.fdopen(fd, 'rb'):
    pass
os.close(writer)
first, second = socket.socketpair()
with os.fdopen(first.detach(), 'rb'):
    pass
second.close()
fd = os.open('src/input.v', os.O_RDONLY)
with os.fdopen(fd, 'rb') as source:
    assert source.read()
fd = os.open('src', os.O_RDONLY)
try:
    os.listdir(fd)
finally:
    os.close(fd)
''')
        result, output = self.run_observer()
        self.assertEqual(result.returncode, 0, result.stderr)
        events = [json.loads(line) for line in (output / 'python-reads.jsonl').read_text().splitlines()]
        for prefix in ('pipe:[', 'socket:['):
            self.assertTrue(any(row.get('event') == 'unresolved-fd' and
                                row.get('target', '').startswith(prefix) and
                                isinstance(row.get('fd'), int) for row in events), events)
            self.assertFalse(any(row.get('path', '').startswith(prefix) for row in events), events)
        self.assertIn({'event': 'read', 'path': 'src/input.v'}, events)
        self.assertIn({'event': 'list', 'path': 'src'}, events)

    def test_unresolved_fd_and_anonymous_target_are_retained(self):
        with patch.object(OBSERVER_MODULE.os, 'readlink', side_effect=OSError):
            self.assertEqual(OBSERVER_MODULE._source_event('open', (123, 'r', 0), self.root),
                             {'event': 'unresolved-fd', 'fd': 123})
        with patch.object(OBSERVER_MODULE.os, 'readlink', return_value='anon_inode:[eventpoll]'):
            self.assertEqual(OBSERVER_MODULE._source_event('open', (123, 'r', 0), self.root),
                             {'event': 'unresolved-fd', 'fd': 123,
                              'target': 'anon_inode:[eventpoll]'})

    def test_existing_compiler_trace_recorder_writes_separate_log(self):
        for name in ('compiler_read_audit.py', 'input_identity.py'):
            shutil.copy2(ROOT / 'scripts' / name, self.root / 'scripts' / name)
        trace = self.base / 'trace'
        trace.mkdir()
        (trace / 'open.1').write_text(
            f'openat(AT_FDCWD, "input.v", O_RDONLY) = 3<{self.root}/src/input.v>\n'
            '+++ exited with 0 +++\n'
        )
        self.script.write_text('''
import sys
from pathlib import Path
from scripts.compiler_read_audit import verify_traces
root = Path(sys.argv[sys.argv.index('--root') + 1])
trace = Path(sys.argv[sys.argv.index('--trace') + 1])
verify_traces(trace, root)
''')
        result, output = self.run_observer('--trace', str(trace))
        self.assertEqual(result.returncode, 0, result.stderr)
        events = [json.loads(line) for line in (output / 'compiler-reads.jsonl').read_text().splitlines()]
        self.assertEqual(events, [{'event': 'read', 'path': 'src/input.v'}])

    def test_real_source_closure_hashing_is_tagged_without_hiding_real_reads(self):
        for name in ('compiler_read_audit.py', 'input_identity.py', 'source_repository.py',
                     'core_package.py', 'rfc3986_validator.py', 'export_core_package.py'):
            shutil.copy2(ROOT / 'scripts' / name, self.root / 'scripts' / name)
        inputs = self.root / 'inputs'
        inputs.mkdir()
        (inputs / 'enumeration-only.v').write_text('enumeration\n')
        (inputs / 'actual.v').write_text('actual\n')
        subprocess.run(['git', '-C', str(self.root), 'init', '-q'], check=True)
        subprocess.run(['git', '-C', str(self.root), 'add', 'inputs'], check=True)
        self.script.write_text('''
import sys
from pathlib import Path
from scripts.export_core_package import source_input_closure, POLICY
root = Path(sys.argv[sys.argv.index('--root') + 1])
source_input_closure(root, ['inputs'], policy=POLICY)
(root / 'inputs' / 'actual.v').read_text()
''')
        result, output = self.run_observer()
        self.assertEqual(result.returncode, 0, result.stderr)
        events = [json.loads(line) for line in (output / 'python-reads.jsonl').read_text().splitlines()]
        self.assertIn({'event': 'read', 'path': 'inputs/enumeration-only.v',
                       'purpose': 'identity-enumeration'}, events)
        self.assertIn({'event': 'read', 'path': 'inputs/actual.v',
                       'purpose': 'identity-enumeration'}, events)
        self.assertIn({'event': 'read', 'path': 'inputs/actual.v'}, events)
        self.assertNotIn({'event': 'read', 'path': 'inputs/enumeration-only.v'}, events)

    def test_real_producer_help_runs_through_unchanged_entrypoints(self):
        for producer, script in (('coleco', 'build_video_part.py'),
                                 ('atari-st', 'build_atari_st_video_part.py')):
            with self.subTest(producer=producer):
                output = self.base / (producer + '-actual')
                result = subprocess.run(
                    [sys.executable, '-B', str(OBSERVER), '--producer', producer,
                     '--root', str(ROOT), '--output', str(output), '--', '--help'],
                    text=True, capture_output=True, check=False,
                )
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn('--variant', result.stdout)
                receipt = json.loads((output / 'result.json').read_text())
                self.assertEqual(receipt['status'], 'completed')
                self.assertEqual(receipt['producer_sha256'],
                                 hashlib.sha256((ROOT / 'scripts' / script).read_bytes()).hexdigest())
                records = [json.loads(line) for line in (output / 'python-reads.jsonl').read_text().splitlines()]
                self.assertTrue(any(row.get('event') == 'read' and row.get('path') == 'scripts/' + script
                                    for row in records), records)

    def test_escaping_alias_is_visible_and_does_not_prevent_the_read(self):
        outside = self.base / 'external.v'
        outside.write_text('external\n')
        (self.root / 'src' / 'alias.v').symlink_to(outside)
        self.script.write_text("from pathlib import Path\nPath('src/alias.v').read_text()\n")
        result, output = self.run_observer()
        self.assertEqual(result.returncode, 0, result.stderr)
        records = [json.loads(line) for line in (output / 'python-reads.jsonl').read_text().splitlines()]
        self.assertIn({'event': 'read', 'path': 'src/alias.v',
                       'resolved_outside_root': str(outside)}, records)

    def test_rejects_root_override_and_existing_or_internal_output(self):
        self.script.write_text('')
        result, output = self.run_observer('--root', '/elsewhere')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('source root only', result.stderr)
        self.assertFalse(output.exists())
        internal = self.root / 'observations'
        result, _ = self.run_observer(output=internal)
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(internal.exists())
        output.mkdir()
        sentinel = output / 'preserve'
        sentinel.write_text('unchanged')
        result, _ = self.run_observer(output=output)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(sentinel.read_text(), 'unchanged')

    def test_real_entrypoints_reject_every_root_abbreviation(self):
        for producer in ('coleco', 'atari-st'):
            for spelling in ('--r', '--ro', '--roo', '--root'):
                for joined in (False, True):
                    with self.subTest(producer=producer, spelling=spelling, joined=joined):
                        output = self.base / (producer + spelling + str(joined))
                        override = [spelling + '=/elsewhere'] if joined else [spelling, '/elsewhere']
                        result = subprocess.run(
                            [sys.executable, '-B', str(OBSERVER), '--producer', producer,
                             '--root', str(ROOT), '--output', str(output), '--', *override, '--help'],
                            text=True, capture_output=True, check=False,
                        )
                        self.assertNotEqual(result.returncode, 0)
                        self.assertIn('source root only', result.stderr)
                        self.assertFalse(output.exists())

    def test_refuses_inherited_source_audit_bypass_modes(self):
        self.script.write_text('')
        for name in ('FES_SOURCE_CLOSURE_BROAD', 'FES_SOURCE_CLOSURE_RECORD_ONLY',
                     'FES_SOURCE_CLOSURE_AUDIT'):
            with self.subTest(variable=name), patch.dict(os.environ, {name: '1'}):
                result, output = self.run_observer()
                self.assertNotEqual(result.returncode, 0)
                self.assertIn('unset ' + name, result.stderr)
                self.assertFalse(output.exists())

    @unittest.skipUnless(os.environ.get('FES_TEST_REAL_TRACE') == '1',
                         'live strace is an explicit integration check')
    def test_live_compiler_trace_records_read_and_listing(self):
        for name in ('compiler_read_audit.py', 'input_identity.py'):
            shutil.copy2(ROOT / 'scripts' / name, self.root / 'scripts' / name)
        self.script.write_text('''
import subprocess, sys
from pathlib import Path
from scripts.compiler_read_audit import audited_run
root = Path(sys.argv[sys.argv.index('--root') + 1])
program = 'import os,sys; from pathlib import Path; p=Path(sys.argv[1]); p.read_text(); os.listdir(p.parent)'
audited_run([sys.executable, '-I', '-B', '-c', program, str(root / 'src' / 'input.v')],
            source_root=root, timeout=20, stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=True)
''')
        result, output = self.run_observer()
        self.assertEqual(result.returncode, 0, result.stderr)
        events = [json.loads(line) for line in (output / 'compiler-reads.jsonl').read_text().splitlines()]
        self.assertIn({'event': 'read', 'path': 'src/input.v'}, events)
        self.assertIn({'event': 'list', 'path': 'src'}, events)

    def test_tool_and_test_files_do_not_enter_broad_video_source_roots(self):
        from scripts import build_video_part, build_atari_st_video_part

        for inputs in (build_video_part.INPUTS, build_video_part.NATIVE_INPUTS,
                       build_atari_st_video_part.INPUTS):
            roots = source_roots_for_inputs(inputs)
            self.assertFalse(covered('tools/audit_video_part_reads.py', roots), roots)
            self.assertFalse(covered('tests/test_audit_video_part_reads.py', roots), roots)
        git = ['git', '-C', str(self.root), '-c', 'user.name=Fixture',
               '-c', 'user.email=fixture@example.invalid']
        (self.root / 'cores' / 'fes-common').mkdir(parents=True)
        source = self.root / 'cores' / 'fes-common' / 'part.v'
        source.write_text('module part; endmodule\n')
        self.script.write_text('# real producer\n')
        subprocess.run([*git, 'init', '-q'], check=True)
        subprocess.run([*git, 'add', '.'], check=True)
        subprocess.run([*git, 'commit', '-qm', 'baseline'], check=True)
        roots = source_roots_for_inputs(['cores/fes-common/part.v'])
        before = source_input_closure(self.root, roots, policy=POLICY)
        for prefix in ('tools', 'tests'):
            (self.root / prefix).mkdir()
            (self.root / prefix / 'observer.py').write_text('# diagnostic only\n')
        subprocess.run([*git, 'add', 'tools', 'tests'], check=True)
        subprocess.run([*git, 'commit', '-qm', 'observation tooling'], check=True)
        after = source_input_closure(self.root, roots, policy=POLICY)
        self.assertEqual(before, after)


if __name__ == '__main__':
    unittest.main()
