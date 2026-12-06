"""Synthetic Git tests for the diagnostic source-view materializer.

The view is evidence preparation only; these tests do not establish immutable
execution, source-read enforcement, sealing, or hardware acceptance.
"""
import argparse
from contextlib import redirect_stderr, redirect_stdout
import errno
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import shutil
import stat
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import patch

MODULE = Path(__file__).resolve().parents[1]
TOOL = MODULE / 'tools' / 'source_view.py'
SOURCE_PATH = 'sources/misteross'
ROOTS = ('cores/common/rtl', 'scripts/runner.py')


def load_tool(name):
    spec = importlib.util.spec_from_file_location(name, TOOL)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def supported():
    module = load_tool('source_view_capability_probe')
    try:
        module._capabilities()
    except module.SourceViewError:
        return False
    return shutil.which('git') is not None


def git_environment():
    environment = {key: value for key, value in os.environ.items() if not key.startswith('GIT_')}
    environment.update(GIT_CONFIG_NOSYSTEM='1', GIT_CONFIG_GLOBAL=os.devnull,
                       GIT_TERMINAL_PROMPT='0', GIT_OPTIONAL_LOCKS='0',
                       GIT_LITERAL_PATHSPECS='1')
    return environment


def git(repo, *args):
    return subprocess.check_output(['git', '-C', str(repo), *args], text=True,
                                   env=git_environment()).strip()


class UnsupportedFacilitiesTests(unittest.TestCase):
    def test_create_fails_cleanly_without_required_facilities(self):
        # Import before changing platform to avoid affecting stdlib imports.
        probe = '''
import importlib.util, sys
path, missing = sys.argv[1:3]
spec = importlib.util.spec_from_file_location('source_view_cli_probe', path)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
if missing == 'platform':
    sys.platform = 'unsupported-test-platform'
elif missing == 'O_PATH':
    sys.platform = 'linux'
    if hasattr(module.os, 'O_PATH'):
        delattr(module.os, 'O_PATH')
else:
    # Arrange every earlier capability as available so each selected missing
    # link/unlink facility reaches its own guard on any host platform.
    sys.platform = 'linux'
    for attribute in ('O_PATH', 'O_NOFOLLOW', 'O_DIRECTORY'):
        if not hasattr(module.os, attribute):
            setattr(module.os, attribute, 0)
    if not hasattr(module.os, 'link'):
        module.os.link = lambda *args, **kwargs: None
    module.os.supports_dir_fd = {module.os.open, module.os.mkdir, module.os.link,
                                 module.os.unlink, module.os.stat}
    module.os.supports_follow_symlinks = {module.os.link, module.os.stat}
    module.os.supports_fd = {module.os.scandir}
    if missing == 'link-dir-fd':
        module.os.supports_dir_fd.remove(module.os.link)
    elif missing == 'link-follow-symlinks':
        module.os.supports_follow_symlinks.remove(module.os.link)
    else:
        module.os.supports_dir_fd.remove(module.os.unlink)
raise SystemExit(module.main(sys.argv[3:]))
'''
        with tempfile.TemporaryDirectory(prefix='fes-source-view-unsupported-') as tmp:
            for missing in ('platform', 'O_PATH', 'link-dir-fd',
                            'link-follow-symlinks', 'unlink-dir-fd'):
                with self.subTest(missing=missing):
                    bundle = Path(tmp) / ('bundle-' + missing)
                    result = subprocess.run(
                        [sys.executable, '-B', '-c', probe, str(TOOL), missing, 'create',
                         '--repository', str(Path(tmp) / 'not-a-repository'),
                         '--revision', 'a' * 40, '--source-path', SOURCE_PATH,
                         '--root', 'scripts/runner.py', '--output', str(bundle)],
                        capture_output=True, text=True, timeout=30,
                    )
                    self.assertNotEqual(result.returncode, 0, result.stdout)
                    self.assertIn('required Linux descriptor-safe facilities are unavailable', result.stderr)
                    self.assertEqual(result.stdout, '')
                    self.assertFalse(bundle.exists())


@unittest.skipUnless(supported(), 'requires Git and Linux descriptor-safe facilities')
class SourceViewTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix='fes-source-view-test-')
        self.addCleanup(temporary.cleanup)
        self.base = Path(temporary.name)
        self.repo = self.base / 'repo'
        self.repo.mkdir()
        git(self.repo, 'init', '-q')
        git(self.repo, 'config', 'user.name', 'Fixture')
        git(self.repo, 'config', 'user.email', 'fixture@example.invalid')
        module = self.repo / SOURCE_PATH
        files = {
            'cores/common/rtl/first.v': b'module first; endmodule\n',
            'cores/common/rtl/second.v': b'module second; endmodule\n',
            'cores/excluded/secret.v': b'not selected\n',
            'scripts/runner.py': b'#!/usr/bin/env python3\nprint("fixture")\n',
            'scripts/not-selected.py': b'not selected\n',
        }
        for name, data in files.items():
            target = module / name
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(data)
        (module / 'scripts/runner.py').chmod(0o755)
        git(self.repo, 'add', '.')
        git(self.repo, 'commit', '-qm', 'fixture source')
        self.revision = git(self.repo, 'rev-parse', 'HEAD')
        self.module = module
        self.serial = 0

    def fresh_bundle(self):
        self.serial += 1
        return self.base / f'bundle-{self.serial}'

    def call(self, *args):
        return subprocess.run([sys.executable, '-B', str(TOOL), *map(str, args)],
                              cwd=self.base, capture_output=True, text=True, timeout=30)

    def create(self, bundle=None, *, revision=None, source_path=SOURCE_PATH, roots=ROOTS):
        bundle = bundle or self.fresh_bundle()
        args = ['create', '--repository', self.repo, '--revision', revision or self.revision,
                '--source-path', source_path]
        for root in roots:
            args += ['--root', root]
        args += ['--output', bundle]
        return self.call(*args), bundle

    def valid_bundle(self):
        result, bundle = self.create()
        self.assertEqual(result.returncode, 0, result.stderr)
        try:
            info = json.loads(result.stdout)
        except (json.JSONDecodeError, TypeError) as exc:
            self.fail(f'create did not return JSON: {exc}: {result.stdout!r}')
        self.assertEqual(info['classification'], 'diagnostic-not-for-build')
        self.assertEqual(info['revision'], self.revision)
        self.assertEqual(Path(info['bundle']).resolve(), bundle.resolve())
        receipt = (bundle / 'receipt.json').read_bytes()
        digest = hashlib.sha256(receipt).hexdigest()
        self.assertEqual(info['receipt_sha256'], digest)
        return bundle, digest, receipt

    def verify(self, bundle, digest, *, revision=None, repository=None):
        return self.call('verify', '--repository', repository or self.repo,
                         '--revision', revision or self.revision, '--bundle', bundle,
                         '--receipt-sha256', digest)

    def assert_rejected_create(self, *, revision=None, source_path=SOURCE_PATH, roots=ROOTS):
        result, bundle = self.create(revision=revision, source_path=source_path, roots=roots)
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertFalse((bundle / 'receipt.json').exists(), result.stderr)

    def assert_rejected_verify(self, bundle, digest):
        result = self.verify(bundle, digest)
        self.assertNotEqual(result.returncode, 0, result.stdout)

    def test_deterministic_receipts_exact_selected_view_and_verification(self):
        one, one_digest, one_receipt = self.valid_bundle()
        two, two_digest, two_receipt = self.valid_bundle()
        self.assertEqual(one_digest, two_digest)
        self.assertEqual(one_receipt, two_receipt)
        self.assertEqual(json.loads(one_receipt), json.loads(two_receipt))
        self.assertFalse((one / 'view/.git').exists())
        self.assertFalse((one / 'view/cores/excluded').exists())
        self.assertFalse((one / 'view/scripts/not-selected.py').exists())
        self.assertEqual((one / 'view/cores/common/rtl/first.v').read_bytes(),
                         (self.module / 'cores/common/rtl/first.v').read_bytes())
        self.assertEqual((one / 'view/scripts/runner.py').read_bytes(),
                         (self.module / 'scripts/runner.py').read_bytes())
        self.assertEqual(stat.S_IMODE((one / 'view/cores/common/rtl/first.v').stat().st_mode), 0o444)
        self.assertEqual(stat.S_IMODE((one / 'view/scripts/runner.py').stat().st_mode), 0o555)
        for directory in (one / 'view', one / 'view/cores', one / 'view/cores/common',
                          one / 'view/cores/common/rtl', one / 'view/scripts'):
            self.assertEqual(stat.S_IMODE(directory.stat().st_mode), 0o555, directory)
        self.assertFalse(os.path.samefile(one / 'view/cores/common/rtl/first.v',
                                          self.module / 'cores/common/rtl/first.v'))
        result = self.verify(one, one_digest)
        self.assertEqual(result.returncode, 0, result.stderr)
        info = json.loads(result.stdout)
        self.assertEqual(info['classification'], 'diagnostic-not-for-build')
        self.assertEqual(info['revision'], self.revision)
        self.assertEqual(info['receipt_sha256'], one_digest)

    def test_receipt_matches_existing_closure_with_markdown_and_overlapping_roots(self):
        from scripts.export_core_package import POLICY, source_input_closure

        plain = self.module / 'cores/common/rtl/notes.md'
        executable = self.module / 'cores/common/rtl/helper.markdown'
        plain.write_bytes(b'ordinary documentation\n')
        executable.write_bytes(b'#!/bin/sh\nexit 0\n')
        executable.chmod(0o755)
        git(self.repo, 'add', '.')
        git(self.repo, 'commit', '-qm', 'add Markdown fixtures')
        revision = git(self.repo, 'rev-parse', 'HEAD')
        roots = ('scripts/runner.py', 'cores/common/rtl/first.v', 'cores/common/rtl')
        with patch.dict(os.environ, git_environment(), clear=True):
            expected = source_input_closure(self.module, list(roots), policy=POLICY)

        result, bundle = self.create(revision=revision, roots=roots)
        self.assertEqual(result.returncode, 0, result.stderr)
        receipt = json.loads((bundle / 'receipt.json').read_bytes())
        selected = {path: entry['sha256'] for path, entry in receipt['files'].items()}
        self.assertEqual(receipt['selection_policy'], 'compiler-markdown-v1')
        self.assertEqual(receipt['roots'], sorted(roots))
        self.assertEqual(selected, expected)
        self.assertNotIn('cores/common/rtl/notes.md', selected)
        self.assertIn('cores/common/rtl/helper.markdown', selected)
        self.assertFalse((bundle / 'view/cores/common/rtl/notes.md').exists())
        self.assertTrue((bundle / 'view/cores/common/rtl/helper.markdown').is_file())

    def test_root_with_only_excluded_markdown_is_rejected(self):
        directory = self.module / 'cores/docs-only'
        directory.mkdir(parents=True)
        (directory / 'notes.md').write_bytes(b'ordinary documentation\n')
        (directory / 'guide.markdown').write_bytes(b'more documentation\n')
        git(self.repo, 'add', '.')
        git(self.repo, 'commit', '-qm', 'add documentation-only root')
        revision = git(self.repo, 'rev-parse', 'HEAD')
        for root in ('cores/docs-only', 'cores/docs-only/notes.md'):
            with self.subTest(root=root):
                self.assert_rejected_create(revision=revision, roots=(root, 'scripts/runner.py'))

    def test_excessive_depth_is_rejected_for_root_and_selected_git_path(self):
        deep = '/'.join(['d'] * 65)
        target = self.module / deep / 'input.v'
        target.parent.mkdir(parents=True)
        target.write_bytes(b'module deep; endmodule\n')
        git(self.repo, 'add', '.')
        git(self.repo, 'commit', '-qm', 'add deeply nested file')
        revision = git(self.repo, 'rev-parse', 'HEAD')
        for root in (deep, 'd'):
            with self.subTest(root=root):
                self.assert_rejected_create(revision=revision, roots=(root,))

    def test_invalid_revisions_source_paths_and_roots_fail_without_receipt(self):
        for revision in ('HEAD', self.revision[:12], '0' * 40, 'g' * 40):
            with self.subTest(revision=revision):
                self.assert_rejected_create(revision=revision)
        for path in ('../outside', '/absolute', 'sources/../misteross', 'sources/misteross/'):
            with self.subTest(source_path=path):
                self.assert_rejected_create(source_path=path)
        for root in ('../outside', '/absolute', 'cores/../scripts', 'cores//common', 'cores\\common'):
            with self.subTest(root=root):
                self.assert_rejected_create(roots=(root,))
        self.assert_rejected_create(roots=('cores/missing',))

    def test_existing_output_directory_file_and_symlink_are_preserved(self):
        directory = self.base / 'existing-dir'
        directory.mkdir()
        sentinel = directory / 'sentinel'
        sentinel.write_text('preserve directory')
        result, _ = self.create(directory)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(sentinel.read_text(), 'preserve directory')
        self.assertFalse((directory / 'receipt.json').exists())
        existing_file = self.base / 'existing-file'
        existing_file.write_text('preserve file')
        result, _ = self.create(existing_file)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(existing_file.read_text(), 'preserve file')
        alias = self.base / 'existing-alias'
        alias.symlink_to(directory, target_is_directory=True)
        result, _ = self.create(alias)
        self.assertNotEqual(result.returncode, 0)
        self.assertTrue(alias.is_symlink())
        self.assertEqual(sentinel.read_text(), 'preserve directory')

    def test_create_rejects_nonprivate_parent_and_preserves_sentinel(self):
        parent = self.base / 'nonprivate-parent'
        parent.mkdir()
        parent.chmod(0o755)
        sentinel = parent / 'sentinel'
        sentinel.write_text('preserve parent')
        bundle = parent / 'new-bundle'
        try:
            result, _ = self.create(bundle)
            self.assertNotEqual(result.returncode, 0, result.stdout)
            self.assertFalse(bundle.exists())
            self.assertEqual(sentinel.read_text(), 'preserve parent')
        finally:
            parent.chmod(0o700)

    def test_verify_rejects_bundle_after_parent_becomes_nonprivate(self):
        bundle, digest, receipt = self.valid_bundle()
        parent = bundle.parent
        parent.chmod(0o755)
        try:
            self.assert_rejected_verify(bundle, digest)
            self.assertEqual((bundle / 'receipt.json').read_bytes(), receipt)
        finally:
            parent.chmod(0o700)

    def test_verify_rejects_bad_receipt_digest_and_revision_even_with_same_inputs(self):
        bundle, digest, _ = self.valid_bundle()
        for wrong in ('0' * 64, 'g' * 64, digest[:20]):
            with self.subTest(digest=wrong):
                self.assert_rejected_verify(bundle, wrong)
        self.assertNotEqual(self.verify(bundle, digest, revision='HEAD').returncode, 0)
        outside = self.module / 'cores/excluded/secret.v'
        outside.write_bytes(b'different excluded file\n')
        git(self.repo, 'add', '.')
        git(self.repo, 'commit', '-qm', 'change excluded file')
        later = git(self.repo, 'rev-parse', 'HEAD')
        self.assertNotEqual(later, self.revision)
        self.assertNotEqual(self.verify(bundle, digest, revision=later).returncode, 0)

    def test_verify_rejects_receipt_change_even_if_supplied_digest_is_updated(self):
        bundle, digest, raw = self.valid_bundle()
        receipt = bundle / 'receipt.json'
        receipt.chmod(0o644)
        receipt.write_bytes(raw + b' ')
        receipt.chmod(0o444)
        new_digest = hashlib.sha256(receipt.read_bytes()).hexdigest()
        self.assert_rejected_verify(bundle, digest)
        self.assert_rejected_verify(bundle, new_digest)

    def test_verify_reconstructs_git_even_for_canonical_rehashed_receipt(self):
        bundle, _, raw = self.valid_bundle()
        data = json.loads(raw)
        path = sorted(data['files'])[0]
        original = data['files'][path]['sha256']
        data['files'][path]['sha256'] = '0' * 64 if original != '0' * 64 else '1' * 64
        encoded = (json.dumps(data, ensure_ascii=True, sort_keys=True, separators=(',', ':')) + '\n').encode('ascii')
        receipt = bundle / 'receipt.json'
        receipt.chmod(0o644)
        receipt.write_bytes(encoded)
        receipt.chmod(0o444)
        digest = hashlib.sha256(encoded).hexdigest()
        result = self.verify(bundle, digest)
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertIn('receipt differs from the selected Git commit', result.stderr)

    def test_parent_check_failure_leaves_no_published_receipt(self):
        module = load_tool('source_view_parent_failure')
        bundle = self.fresh_bundle()

        def fail_after_staging(parent, parent_fd):
            self.assertTrue((bundle / 'view/cores/common/rtl/first.v').is_file())
            self.assertTrue((bundle / '.receipt.pending').is_file())
            raise module.SourceViewError('injected parent-check failure')

        args = ['create', '--repository', str(self.repo), '--revision', self.revision,
                '--source-path', SOURCE_PATH]
        for root in ROOTS:
            args += ['--root', root]
        args += ['--output', str(bundle)]
        stdout, stderr = io.StringIO(), io.StringIO()
        with patch.object(module, '_check_parent', side_effect=fail_after_staging), \
             redirect_stdout(stdout), redirect_stderr(stderr):
            status = module.main(args)
        self.assertNotEqual(status, 0)
        self.assertEqual(stdout.getvalue(), '')
        self.assertIn('injected parent-check failure', stderr.getvalue())
        pending = bundle / '.receipt.pending'
        self.assertTrue(pending.is_file())
        self.assertEqual(pending.stat().st_nlink, 1)
        self.assertFalse((bundle / 'receipt.json').exists())
        digest = hashlib.sha256(pending.read_bytes()).hexdigest()
        self.assert_rejected_verify(bundle, digest)

    def test_failed_receipt_link_or_unlink_leaves_unverifiable_bundle(self):
        for failure in ('link', 'unlink'):
            with self.subTest(failure=failure):
                module = load_tool('source_view_' + failure + '_failure')
                bundle = self.fresh_bundle()
                args = argparse.Namespace(repository=str(self.repo), revision=self.revision,
                                          source_path=SOURCE_PATH, roots=list(ROOTS), output=str(bundle))
                original_unlink = module.os.unlink

                def fail_pending(path, *args, **kwargs):
                    if path == '.receipt.pending':
                        raise PermissionError(errno.EACCES, 'injected unlink failure')
                    return original_unlink(path, *args, **kwargs)

                injected = (patch.object(module.os, 'link',
                                         side_effect=PermissionError(errno.EACCES, 'injected link failure'))
                            if failure == 'link' else
                            patch.object(module.os, 'unlink', side_effect=fail_pending))
                with injected, self.assertRaises(PermissionError):
                    # Direct invocation keeps mocked os.link from changing
                    # the preceding capability check's identity membership.
                    module._create(args, time.monotonic() + 30)
                pending = bundle / '.receipt.pending'
                receipt = bundle / 'receipt.json'
                self.assertTrue((bundle / 'view/cores/common/rtl/first.v').is_file())
                self.assertTrue(pending.is_file())
                if failure == 'link':
                    self.assertFalse(receipt.exists())
                    self.assertEqual(pending.stat().st_nlink, 1)
                else:
                    self.assertTrue(receipt.is_file())
                    self.assertTrue(os.path.samefile(pending, receipt))
                    self.assertEqual(pending.stat().st_nlink, 2)
                    self.assertEqual(receipt.stat().st_nlink, 2)
                digest = hashlib.sha256(pending.read_bytes()).hexdigest()
                self.assert_rejected_verify(bundle, digest)

    def test_verify_rejects_missing_extra_and_special_members(self):
        for kind in ('missing', 'extra-file', 'extra-dir', 'fifo'):
            if kind == 'fifo' and not hasattr(os, 'mkfifo'):
                continue
            with self.subTest(kind=kind):
                bundle, digest, _ = self.valid_bundle()
                directory = bundle / 'view/cores/common/rtl'
                directory.chmod(0o755)
                if kind == 'missing':
                    (directory / 'first.v').unlink()
                elif kind == 'extra-file':
                    (directory / 'extra.v').write_bytes(b'extra')
                elif kind == 'extra-dir':
                    (directory / 'extra').mkdir()
                else:
                    os.mkfifo(directory / 'extra-fifo')
                directory.chmod(0o555)
                self.assert_rejected_verify(bundle, digest)

    def test_verify_rejects_changed_bytes_file_or_directory_modes(self):
        for kind in ('content', 'file-mode', 'directory-mode'):
            with self.subTest(kind=kind):
                bundle, digest, _ = self.valid_bundle()
                source = bundle / 'view/cores/common/rtl/first.v'
                if kind == 'content':
                    source.chmod(0o644)
                    source.write_bytes(b'module changed; endmodule\n')
                    source.chmod(0o444)
                elif kind == 'file-mode':
                    source.chmod(0o644)
                else:
                    source.parent.chmod(0o755)
                self.assert_rejected_verify(bundle, digest)

    def test_verify_rejects_same_content_external_hardlink_and_symlink(self):
        for kind in ('hardlink', 'symlink'):
            with self.subTest(kind=kind):
                bundle, digest, _ = self.valid_bundle()
                source = bundle / 'view/cores/common/rtl/first.v'
                external = self.base / f'external-{kind}'
                if kind == 'hardlink':
                    os.link(source, external)
                    self.assertGreater(source.stat().st_nlink, 1)
                else:
                    external.write_bytes(source.read_bytes())
                    source.parent.chmod(0o755)
                    source.unlink()
                    source.symlink_to(external)
                    source.parent.chmod(0o555)
                self.assert_rejected_verify(bundle, digest)

    def test_git_symlink_and_gitlink_in_selected_root_are_rejected(self):
        symlink = self.module / 'cores/common/rtl/link.v'
        symlink.symlink_to('first.v')
        git(self.repo, 'add', '.')
        git(self.repo, 'commit', '-qm', 'add tracked symlink')
        self.assert_rejected_create(revision=git(self.repo, 'rev-parse', 'HEAD'))
        git(self.repo, 'reset', '--hard', self.revision)
        git(self.repo, 'update-index', '--add', '--cacheinfo',
            f'160000,{self.revision},{SOURCE_PATH}/cores/common/rtl/submodule')
        git(self.repo, 'commit', '-qm', 'add gitlink')
        self.assert_rejected_create(revision=git(self.repo, 'rev-parse', 'HEAD'))

    def test_case_colliding_tracked_paths_are_rejected(self):
        # Populate Git's index directly so this fixture works even on a
        # case-insensitive filesystem that cannot materialize both names.
        source = self.module / 'cores/common/rtl/first.v'
        oid = git(self.repo, 'hash-object', '-w', str(source))
        for name in ('Case.v', 'case.v'):
            path = f'{SOURCE_PATH}/cores/common/rtl/{name}'
            git(self.repo, 'update-index', '--add', '--cacheinfo', f'100644,{oid},{path}')
        git(self.repo, 'commit', '-qm', 'add colliding tracked paths')
        self.assert_rejected_create(revision=git(self.repo, 'rev-parse', 'HEAD'))


if __name__ == '__main__':
    unittest.main()
