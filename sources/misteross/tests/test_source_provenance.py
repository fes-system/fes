"""Real Git/format-1 export checks; no Quartus, synthesis or kit execution."""
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile
import tomllib
import types
import unittest
from unittest.mock import patch

from scripts import build_fes_pong, source_provenance, export_core_package as exporter
from scripts.core_package import encode_manifest, read_package

ROOT = Path(__file__).resolve().parents[1]


def create_build_record(root, repository, revision, tools):
    """A format-1 record, the form Quartus check builds write."""
    context = source_provenance.context(root)
    def named(name, path):
        return {name: context.qualify(path), name + '_sha256': hashlib.sha256((Path(root) / path).read_bytes()).hexdigest()}
    return exporter.encode_build_record({
        'format': 1, 'repository': repository, 'revision': revision,
        **named('recipe', ORACLE.RECIPE), **named('abi_definition', ORACLE.ABI_DEFINITION),
        'dependencies': {}, 'tools': dict(tools), 'parameters': {'seed': 1}})


ORACLE = types.SimpleNamespace(
    __name__='fixture oracle', RECIPE=build_fes_pong.RECIPE, ABI_DEFINITION=build_fes_pong.ABI_DEFINITION,
    PINNED_INPUTS=build_fes_pong.PINNED_INPUTS, create_build_record=create_build_record,
    require_clean_source=lambda root: source_provenance.require_clean_source(root, build_fes_pong.PINNED_INPUTS))
PRODUCERS = [ORACLE]


def git(root, *args):
    return subprocess.check_output(['git', '-C', str(root), *args], text=True).strip()


class SourceProvenanceTests(unittest.TestCase):
    def fixture(self, producer, nested):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        repo = Path(temporary.name)
        module = repo / 'sources/misteross' if nested else repo
        module.mkdir(parents=True, exist_ok=True)
        git(repo, 'init', '-q')
        git(repo, 'config', 'user.name', 'Fixture')
        git(repo, 'config', 'user.email', 'fixture@example.invalid')
        git(repo, 'remote', 'add', 'origin', 'https://example.invalid/fes.git')
        (repo / '.gitignore').write_text('build/\n')
        for name in producer.PINNED_INPUTS:
            target = module / name
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes((ROOT / name).read_bytes())
        if nested:
            for name in getattr(producer, 'PARENT_CONFIG', ()):
                target = repo / name
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes((ROOT.parents[1] / name).read_bytes())
        git(repo, 'add', '.')
        git(repo, 'commit', '-qm', 'source')
        return repo, module

    def require(self, producer, module):
        if producer.__name__.endswith('_demo'):
            return producer.require_clean_source(module, producer.PINNED_INPUTS)
        return producer.require_clean_source(module)

    def export_inputs(self, producer, repo, module):
        origin, revision = self.require(producer, module)
        record = producer.create_build_record(module, origin, revision, {'compiler': 'fixture'})
        fields = json.loads(record)
        output = module / 'build/fixture'
        output.mkdir(parents=True)
        payload = b'synthetic non-hardware payload'
        rbf = output / 'core.rbf'
        rbf.write_bytes(payload)
        (output / 'build-inputs.json').write_bytes(record)
        manifest = tomllib.loads((ROOT / 'tests/fixtures/core-bundle-v2/manifests/valid-basic.toml').read_text())
        manifest['payload'].update(size=len(payload), sha256=hashlib.sha256(payload).hexdigest())
        manifest['build'].update(repository=origin, revision=revision,
                                 recipe_sha256=fields['recipe_sha256'], id=exporter.build_identity(record))
        return fields, encode_manifest(manifest), rbf

    def test_oracles_export_qualified_records(self):
        for producer in PRODUCERS:
            for nested in (True,):
                with self.subTest(producer=producer.__name__, nested=nested):
                    repo, module = self.fixture(producer, nested)
                    fields, manifest, rbf = self.export_inputs(producer, repo, module)
                    prefix = 'sources/misteross/' if nested else ''
                    self.assertEqual(fields['format'], 1)
                    self.assertNotIn('source_path', fields)
                    self.assertEqual(fields['recipe'], prefix + producer.RECIPE)
                    self.assertEqual(fields['abi_definition'], prefix + producer.ABI_DEFINITION)
                    self.assertEqual(fields['revision'], git(repo, 'rev-parse', 'HEAD'))
                    self.assertEqual(fields['repository'], git(repo, 'remote', 'get-url', 'origin'))
                    self.assertEqual(fields['dependencies'], {})
                    self.assertEqual(exporter.encode_build_record(fields), (rbf.parent / 'build-inputs.json').read_bytes())
                    package = exporter.export_package(manifest, rbf, module / 'build/packages')
                    self.assertEqual(read_package(package).fields['build']['revision'], fields['revision'])

    def test_whole_repository_dirty_rejected_by_each_producer_and_exporter(self):
        for producer in PRODUCERS:
            with self.subTest(producer=producer.__name__):
                repo, module = self.fixture(producer, True)
                _, manifest, rbf = self.export_inputs(producer, repo, module)
                (repo / 'unrelated-parent-edit').write_text('dirty')
                with self.assertRaisesRegex(ValueError, 'clean'):
                    self.require(producer, module)
                with self.assertRaisesRegex(ValueError, 'clean'):
                    exporter.export_package(manifest, rbf, module / 'build/packages')

    def test_final_export_rejects_changed_head_and_removes_publication(self):
        repo, module = self.fixture(PRODUCERS[0], True)
        _, manifest, rbf = self.export_inputs(PRODUCERS[0], repo, module)
        original = exporter._write_sealed
        changed = False
        def write(path, data):
            nonlocal changed
            original(path, data)
            if not changed:
                changed = True
                git(repo, 'commit', '--allow-empty', '-qm', 'concurrent source advance')
        with patch.object(exporter, '_write_sealed', side_effect=write):
            with self.assertRaisesRegex(ValueError, 'pinned revision'):
                exporter.export_package(manifest, rbf, module / 'build/packages')
        self.assertEqual(list((module / 'build/packages').iterdir()), [])

    def test_wrong_nested_path_symlink_and_embedded_checkout_rejected(self):
        repo, module = self.fixture(PRODUCERS[0], True)
        wrong = repo / 'sources/other'
        wrong.mkdir()
        with self.assertRaisesRegex(ValueError, 'exact sources/misteross'):
            source_provenance.context(wrong)
        link = repo / 'link'
        link.symlink_to(module, target_is_directory=True)
        with self.assertRaisesRegex(ValueError, 'symlink'):
            source_provenance.context(link)
        git(module, 'init', '-q')
        with self.assertRaisesRegex(ValueError, 'exact sources/misteross'):
            source_provenance.context(module)

    def test_gitlink_not_accepted_as_module_tree(self):
        repo, module = self.fixture(PRODUCERS[0], True)
        revision = git(repo, 'rev-parse', 'HEAD')
        git(repo, 'rm', '-r', '--cached', 'sources/misteross')
        git(repo, 'update-index', '--add', '--cacheinfo', '160000,' + revision + ',sources/misteross')
        git(repo, 'commit', '-qm', 'gitlink')
        with self.assertRaisesRegex(ValueError, 'tracked module tree'):
            source_provenance.context(module)
