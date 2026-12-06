from io import BytesIO
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import time
import unittest
from unittest.mock import patch

from scripts import archive_validation


class ArchiveValidationTests(unittest.TestCase):
    def test_collect_manifest_preserves_existing_sha256sums_and_formats_pointer(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / 'record'
            (root / 'frames').mkdir(parents=True)
            (root / 'summary.md').write_text('# Pass\n')
            (root / 'frames' / 'boot.png').write_bytes(b'pngbytes')
            (root / 'SHA256SUMS').write_text('original-record-checksum  summary.md\n')

            entries = archive_validation.collect_manifest(root)
            self.assertEqual([rel for rel, _, _ in entries], ['SHA256SUMS', 'frames/boot.png', 'summary.md'])
            sums = archive_validation.format_sha256sums(entries)
            self.assertIn('  SHA256SUMS\n', sums)
            self.assertIn('  frames/boot.png\n', sums)
            self.assertIn('  summary.md\n', sums)

            md = archive_validation.format_pointer_markdown(
                '2026-12-01-sample', 'wizball', '/beast/archive/fes-validation', entries, 'abc123',
            )
            self.assertIn('wizball:/beast/archive/fes-validation/2026-12-01-sample', md)
            self.assertIn('Files archived:** 3', md)
            self.assertIn('abc123', md)
            self.assertIn('`frames/boot.png`', md)
            self.assertIn('`summary.md`', md)

    def test_pointer_lists_runs_jsonl_even_when_truncated(self):
        entries = [(f'item-{i:03d}.bin', 10, '0' * 64) for i in range(60)]
        entries.append(('runs.jsonl', 4096, '1' * 64))
        entries.sort()
        md = archive_validation.format_pointer_markdown(
            '2026-12-02-timing', 'wizball', '/beast/archive/fes-validation', entries, 'def456',
        )
        self.assertIn('`runs.jsonl` (4,096 bytes)', md)
        self.assertIn('ARCHIVE_SHA256SUMS', md)

    def test_pointer_preserves_existing_readme_and_refuses_overwrite(self):
        real_run = subprocess.run
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            record = base / 'record'
            dest = base / 'dest'
            pointer = base / 'pointer'
            record.mkdir()
            pointer.mkdir()
            (record / 'runs.jsonl').write_text('{"ok":true}\n')
            (pointer / 'README.md').write_text('# Existing Validation Summary\n')

            def run_local_ssh(cmd, *, stdin=None, check=False, **kwargs):
                if cmd and cmd[0] == 'ssh':
                    return real_run(
                        ['sh', '-c', cmd[-1]],
                        stdin=stdin, check=check, capture_output=True,
                    )
                return real_run(cmd, stdin=stdin, check=check, **kwargs)

            with patch.object(archive_validation.subprocess, 'run', side_effect=run_local_ssh):
                res = archive_validation.archive_record(
                    record, '2026-12-02-pointer', dest=str(dest), pointer_dir=pointer,
                )

            self.assertEqual((pointer / 'README.md').read_text(), '# Existing Validation Summary\n')
            archive_md = pointer / 'ARCHIVE.md'
            self.assertTrue(archive_md.is_file())
            self.assertEqual(res['pointer_path'], str(archive_md))
            self.assertIn('`runs.jsonl`', archive_md.read_text())

            # Retrying against existing ARCHIVE.md fails before invoking SSH.
            with patch.object(archive_validation.subprocess, 'run') as mock_run:
                with self.assertRaises(FileExistsError):
                    archive_validation.archive_record(
                        record, '2026-12-02-pointer-2', dest=str(dest), pointer_dir=pointer,
                    )
            mock_run.assert_not_called()

    def test_unwritable_pointer_dir_fails_before_ssh_and_stream_failure_cleans_stage(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            record = base / 'record'
            record.mkdir()
            (record / 'data.txt').write_text('payload\n')

            # Uncreatable pointer_dir (parent is a regular file): must fail before SSH.
            file_parent = base / 'not-a-dir'
            file_parent.write_text('file\n')
            with patch.object(archive_validation.subprocess, 'run') as mock_run:
                with self.assertRaises(OSError):
                    archive_validation.archive_record(
                        record, '2026-12-02-bad-ptr', pointer_dir=file_parent / 'sub',
                    )
            mock_run.assert_not_called()

            # Streaming failure cleans up staged temp file and leaves no ARCHIVE.md.
            pdir = base / 'clean-ptr'
            with patch.object(archive_validation, '_stream_archive', side_effect=RuntimeError('ssh failed')):
                with self.assertRaises(RuntimeError):
                    archive_validation.archive_record(
                        record, '2026-12-02-ssh-fail', pointer_dir=pdir,
                    )
            self.assertEqual(list(pdir.iterdir()), [])

    def test_stream_archive_preserves_existing_sha256sums_even_on_ssh_failure(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / 'record'
            root.mkdir()
            original = 'existing-digest  data.txt\n'
            (root / 'SHA256SUMS').write_text(original)
            (root / 'data.txt').write_text('payload\n')
            streamed = bytearray()

            def fake_run(cmd, *, stdin=None, check=False, **kwargs):
                if stdin is not None:
                    streamed.extend(stdin.read())
                    raise subprocess.CalledProcessError(255, cmd)
                return subprocess.CompletedProcess(cmd, 0)

            with patch.object(archive_validation.subprocess, 'run', side_effect=fake_run):
                with self.assertRaises(subprocess.CalledProcessError):
                    archive_validation.archive_record(root, '2026-12-01-preserve')

            self.assertEqual((root / 'SHA256SUMS').read_text(), original)
            with tarfile.open(fileobj=BytesIO(bytes(streamed)), mode='r:*') as tf:
                names = set(tf.getnames())
            self.assertEqual(names, {'SHA256SUMS', 'data.txt', archive_validation.MANIFEST_NAME})

    def test_leading_dash_member_is_archived_and_extracted_as_a_file(self):
        real_run = subprocess.run
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            record = base / 'record'
            dest = base / 'dest'
            record.mkdir()
            (record / '--help').write_bytes(b'valid dash-leading member\n')

            def run_local_ssh(cmd, *, stdin=None, check=False, **kwargs):
                if cmd and cmd[0] == 'ssh':
                    return real_run(
                        ['sh', '-c', cmd[-1]],
                        stdin=stdin, check=check, capture_output=True,
                    )
                return real_run(cmd, stdin=stdin, check=check, **kwargs)

            with patch.object(archive_validation.subprocess, 'run', side_effect=run_local_ssh):
                archive_validation.archive_record(record, '2026-12-03-dash', dest=str(dest))

            extracted = dest / '2026-12-03-dash' / '--help'
            self.assertTrue(extracted.is_file())
            self.assertFalse(extracted.is_symlink())
            self.assertEqual(extracted.read_bytes(), b'valid dash-leading member\n')

    def test_concurrent_same_name_publish_fails_without_nesting_staging(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            dest = base / 'dest'
            target = dest / '2026-12-03-race'
            control = base / 'publish-control'
            bin_dir = base / 'bin'
            control.mkdir()
            bin_dir.mkdir()
            real_mv = shutil.which('mv')
            self.assertIsNotNone(real_mv)
            mv_wrapper = bin_dir / 'mv'
            mv_wrapper.write_text(
                '#!/bin/sh\n'
                'set -eu\n'
                'id=${PUBLISH_TEST_ID:?}\n'
                ': > "$PUBLISH_TEST_CONTROL/$id-ready"\n'
                'while [ ! -e "$PUBLISH_TEST_CONTROL/$id-go" ]; do sleep 0.01; done\n'
                'exec "$PUBLISH_REAL_MV" "$@"\n',
                encoding='utf-8',
            )
            mv_wrapper.chmod(0o755)

            content = b'first publisher payload\n'
            entries = [('data.txt', len(content), hashlib.sha256(content).hexdigest())]
            sums = archive_validation.format_sha256sums(entries).encode('utf-8')
            archive = BytesIO()
            with tarfile.open(fileobj=archive, mode='w') as tf:
                for name, data in (('data.txt', content), (archive_validation.MANIFEST_NAME, sums)):
                    info = tarfile.TarInfo(name)
                    info.size = len(data)
                    tf.addfile(info, BytesIO(data))
            archive_bytes = archive.getvalue()
            script = archive_validation._remote_install_script(str(target))
            env = {
                **os.environ,
                'PATH': str(bin_dir) + os.pathsep + os.environ.get('PATH', ''),
                'PUBLISH_TEST_CONTROL': str(control),
                'PUBLISH_REAL_MV': real_mv,
            }
            processes = []

            def launch(publish_id):
                proc_env = {**env, 'PUBLISH_TEST_ID': publish_id}
                proc = subprocess.Popen(
                    ['sh', '-c', script],
                    stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                    env=proc_env,
                )
                processes.append(proc)
                proc.stdin.write(archive_bytes)
                proc.stdin.close()
                return proc

            def wait_for_marker(proc, marker):
                deadline = time.monotonic() + 15
                while not marker.exists():
                    if proc.poll() is not None:
                        detail = proc.stderr.read().decode('utf-8', errors='replace')
                        self.fail(f'publisher exited before reaching publish barrier: {detail}')
                    if time.monotonic() >= deadline:
                        self.fail(f'timed out waiting for publish barrier {marker.name}')
                    time.sleep(0.01)

            def finish(proc):
                status = proc.wait(timeout=15)
                stdout = proc.stdout.read()
                stderr = proc.stderr.read()
                proc.stdout.close()
                proc.stderr.close()
                return status, stdout, stderr

            try:
                first = launch('first')
                second = launch('second')
                wait_for_marker(first, control / 'first-ready')
                wait_for_marker(second, control / 'second-ready')

                # Both passed the final existence check before either rename.
                (control / 'first-go').touch()
                first_status, _, first_stderr = finish(first)
                self.assertEqual(first_status, 0, first_stderr.decode('utf-8', errors='replace'))
                self.assertTrue((target / 'data.txt').is_file())

                (control / 'second-go').touch()
                second_status, _, second_stderr = finish(second)
                self.assertNotEqual(second_status, 0, second_stderr.decode('utf-8', errors='replace'))
                self.assertIn(b'archive publish failed: target already exists:', second_stderr)
                self.assertEqual((target / 'data.txt').read_bytes(), content)
                self.assertEqual((target / archive_validation.MANIFEST_NAME).read_bytes(), sums)
                self.assertEqual(
                    sorted(path.relative_to(target).as_posix() for path in target.rglob('*') if path.is_file()),
                    [archive_validation.MANIFEST_NAME, 'data.txt'],
                )
                self.assertEqual(list(dest.rglob('.staging-*')), [])
            finally:
                for proc in processes:
                    if proc.poll() is None:
                        proc.kill()
                        proc.wait(timeout=5)
                    for stream in (proc.stdin, proc.stdout, proc.stderr):
                        if stream is not None and not stream.closed:
                            stream.close()

    def test_atomic_publish_installs_cleanly_and_refuses_overwrite(self):
        real_run = subprocess.run
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            record = base / 'record'
            dest = base / 'dest'
            record.mkdir()
            original_sums = 'existing-digest  data.txt\n'
            (record / 'SHA256SUMS').write_text(original_sums)
            (record / 'data.txt').write_text('first payload\n')

            def run_local_ssh(cmd, *, stdin=None, check=False, **kwargs):
                if cmd and cmd[0] == 'ssh':
                    remote_cmd = cmd[-1]
                    return real_run(
                        ['sh', '-c', remote_cmd],
                        stdin=stdin, check=check, capture_output=True,
                    )
                return real_run(cmd, stdin=stdin, check=check, **kwargs)

            with patch.object(archive_validation.subprocess, 'run', side_effect=run_local_ssh):
                res = archive_validation.archive_record(record, '2026-12-01-atomic', dest=str(dest))

            target = dest / '2026-12-01-atomic'
            self.assertEqual(res['remote_dir'], str(target))
            self.assertEqual((target / 'data.txt').read_text(), 'first payload\n')
            self.assertEqual((target / 'SHA256SUMS').read_text(), original_sums)
            self.assertTrue((target / archive_validation.MANIFEST_NAME).is_file())
            self.assertEqual(list(dest.glob('.staging-*')), [])

            # Mutate local payload and retry same name: must refuse and preserve target.
            (record / 'data.txt').write_text('second payload\n')
            with patch.object(archive_validation.subprocess, 'run', side_effect=run_local_ssh):
                with self.assertRaises(subprocess.CalledProcessError):
                    archive_validation.archive_record(record, '2026-12-01-atomic', dest=str(dest))

            self.assertEqual((target / 'data.txt').read_text(), 'first payload\n')
            self.assertEqual(list(dest.glob('.staging-*')), [])

    def test_corrupt_archive_cleans_staging_and_leaves_no_target(self):
        real_run = subprocess.run
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            dest = base / 'dest'
            target = dest / '2026-12-01-corrupt'
            buf = BytesIO()
            with tarfile.open(fileobj=buf, mode='w') as tf:
                bad_data = b'tampered\n'
                info_d = tarfile.TarInfo('data.txt')
                info_d.size = len(bad_data)
                tf.addfile(info_d, BytesIO(bad_data))
                bad_sums = ('0' * 64 + '  data.txt\n').encode('utf-8')
                info_s = tarfile.TarInfo(archive_validation.MANIFEST_NAME)
                info_s.size = len(bad_sums)
                tf.addfile(info_s, BytesIO(bad_sums))
            script = archive_validation._remote_install_script(str(target))
            completed = real_run(['sh', '-c', script], input=buf.getvalue(), capture_output=True)
            self.assertNotEqual(completed.returncode, 0)
            self.assertFalse(target.exists())
            self.assertEqual(list(dest.glob('.staging-*')), [])

    def test_rejects_traversal_and_absolute_names(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / 'record'
            root.mkdir()
            (root / 'a.txt').write_text('ok\n')
            for bad in ('', '../escape', '/abs/path', 'a/../b', '.'):
                with self.subTest(name=bad):
                    with self.assertRaises(ValueError):
                        archive_validation.archive_record(root, bad, dry_run=True)

    def test_dry_run_skips_ssh_and_pointer_write(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / 'record'
            pointer = Path(tmp) / 'pointer'
            root.mkdir()
            (root / 'evidence.json').write_text('{"ok":true}\n')
            with patch.object(archive_validation.subprocess, 'run') as mock_run:
                result = archive_validation.archive_record(
                    root, '2026-12-01-dry', pointer_dir=pointer, dry_run=True,
                )
            mock_run.assert_not_called()
            self.assertTrue(result['dry_run'])
            self.assertEqual(result['file_count'], 1)
            self.assertFalse((pointer / 'README.md').exists())
            self.assertFalse((pointer / 'ARCHIVE.md').exists())


if __name__ == '__main__':
    unittest.main()
