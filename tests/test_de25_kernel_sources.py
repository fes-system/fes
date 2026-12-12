import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

from scripts import de25_kernel_sources as sources

class KernelTreeTests(unittest.TestCase):
    """An IMAGE_KERNEL built from other driver sources is refused before any image work."""

    def tree(self, root):
        for name, data in (('image/kernel/de25-dma/de25_dma.h', b'#define FES_DE25_DMA_OWNER_WINDOW_REAP 1\n'),
                           ('image/kernel/de25-dma/de25_dma_owner.c', b'owner\n'),
                           ('image/kernel/de25-platform/source.json', b'{}\n')):
            path = root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data)
        subprocess.run(['git', 'init', '-q', str(root)], check=True)
        subprocess.run(['git', '-C', str(root), 'add', '-A'], check=True)  # the producer digests tracked files

    def kernel(self, root, tree, revision='a' * 40, inputs_revision=None, write_inputs=True):
        kernel = root / 'kernel'
        kernel.mkdir()
        (kernel / 'kernel-build.json').write_text(json.dumps({'fes_revision': revision}))
        if write_inputs:
            sources = {name: hashlib.sha256((tree / name).read_bytes()).hexdigest()
                       for name in ('image/kernel/de25-dma/de25_dma.h', 'image/kernel/de25-dma/de25_dma_owner.c',
                                    'image/kernel/de25-platform/source.json')}
            (kernel / 'inputs.json').write_text(json.dumps({'fes_revision': inputs_revision or revision,
                                                            'source_sha256': sources}))
        return kernel

    def test_matching_driver_sources_are_accepted(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            tree = root / 'tree'
            self.tree(tree)
            record = sources.kernel_matches_tree(self.kernel(root, tree), tree)
            self.assertEqual(record['fes_revision'], 'a' * 40)

    def test_untracked_files_beside_the_driver_are_not_sources(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            tree = root / 'tree'
            self.tree(tree)
            kernel = self.kernel(root, tree)
            (tree / 'image/kernel/de25-dma/de25_dma.o').write_bytes(b'kunit build output')
            sources.kernel_matches_tree(kernel, tree)

    def test_changed_added_or_removed_driver_source_is_refused(self):
        for change in ('edit', 'add', 'remove'):
            with self.subTest(change=change), tempfile.TemporaryDirectory() as temp:
                root = Path(temp)
                tree = root / 'tree'
                self.tree(tree)
                kernel = self.kernel(root, tree)
                target = tree / 'image/kernel/de25-dma/de25_dma_owner.c'
                if change == 'edit':
                    target.write_bytes(b'owner with WINDOW_REAP\n')
                elif change == 'add':
                    (tree / 'image/kernel/de25-dma/new.c').write_bytes(b'new\n')
                else:
                    target.unlink()
                subprocess.run(['git', '-C', str(tree), 'add', '-A'], check=True)
                with self.assertRaisesRegex(ValueError, 'differ from this tree.*de25-dma'):
                    sources.kernel_matches_tree(kernel, tree)

    def test_kernel_without_producer_inputs_or_with_other_revision_is_refused(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            tree = root / 'tree'
            self.tree(tree)
            with self.assertRaisesRegex(ValueError, 'lacks its producer inputs.json'):
                sources.kernel_matches_tree(self.kernel(root, tree, write_inputs=False), tree)
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            tree = root / 'tree'
            self.tree(tree)
            with self.assertRaisesRegex(ValueError, 'different revisions'):
                sources.kernel_matches_tree(self.kernel(root, tree, inputs_revision='b' * 40), tree)


class GuardImportTests(unittest.TestCase):
    def test_importing_the_guard_leaves_sys_path_and_build_untouched(self):
        root = Path(__file__).resolve().parents[1]
        code = ("import sys; before = list(sys.path); "
                "from scripts import de25_kernel_sources; "
                "assert sys.path == before, sys.path[:3]; assert 'build' not in sys.modules")
        result = subprocess.run([sys.executable, '-c', code], cwd=root, capture_output=True, text=True,
                                env=dict(os.environ, PYTHONPATH=str(root)))
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_de25_source_build_entrypoint_reaches_native_dev(self):
        # Run scripts/build.py as __main__ with a kernel the guard accepts, and stop it at
        # native_dev's first check: the import of `build` there must resolve to this script.
        root = Path(__file__).resolve().parents[1]
        with tempfile.TemporaryDirectory() as temp:
            kernel = Path(temp) / 'kernel'
            kernel.mkdir()
            (kernel / 'kernel-build.json').write_text(json.dumps({'fes_revision': 'a' * 40}))
            (kernel / 'inputs.json').write_text(json.dumps({'fes_revision': 'a' * 40,
                                                            'source_sha256': sources.source_digests(root)}))
            result = subprocess.run([sys.executable, 'scripts/build.py', 'build', '--board', 'de25-nano',
                                     '--profile', 'de25-nano', '--kernel', str(kernel), '--sdk', '/nonexistent-sdk',
                                     '--de25-image', '/nonexistent-base'],
                                    cwd=root, capture_output=True, text=True, env=dict(os.environ, IMAGE_PASSES='1'))
        self.assertNotEqual(result.returncode, 0)
        self.assertNotIn('ImportError', result.stderr)
        self.assertNotIn('cannot import name', result.stderr)
