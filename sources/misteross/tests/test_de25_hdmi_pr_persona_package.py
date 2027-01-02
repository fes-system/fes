"""Tests for personas built against a released HDMI+PR shell and composed into its bundle.

The Quartus steps are the counting fake of the shell build-cache tests. No Quartus runs.
"""
from __future__ import annotations

import json
from pathlib import Path
import shutil
import unittest
from unittest import mock

from boards.de25nano.producers import build_hdmi_pr_persona_package as personas
from boards.de25nano.producers import build_hdmi_pr_shell_package as shell
from boards.de25nano.producers import build_hdmi_pr_shell_release as release_producer
from scripts.fes_build_common import BuildError
from scripts.input_identity import validate_identities
from tests import test_de25_hdmi_pr_shell_cache as fakes

SOURCE = ('https://example.invalid/fes.git', '1' * 40)
FAMILY_SOURCE = ('https://example.invalid/fes-family.git', '2' * 40)
REAL_RECORD = shell.create_build_record


def writable(tree: Path) -> Path:
    for path in [tree, *tree.rglob('*')]:
        path.chmod(0o755 if path.is_dir() else 0o644)
    return tree


class PersonaPackageTests(unittest.TestCase):
    def setUp(self):
        fakes.HdmiPrShellCacheTests.setUp(self)
        self.source = SOURCE
        registry = fakes.registry
        for patch in (
            # The record hashes real files, so the fixture persona borrows tracked ones.
            mock.patch.dict(registry._MODULE_PATHS, demo=registry._MODULE_PATHS['pong']),
            mock.patch.object(registry._MODULES['demo'], 'source_roots', lambda: {fakes.PONG_FILE}),
            mock.patch.object(shell, 'create_build_record', REAL_RECORD),
            mock.patch.object(shell, 'require_clean_source', lambda root, **kw: self.source),
            mock.patch.object(personas, 'quartus_lease', shell.quartus_lease),
            mock.patch.object(release_producer, 'quartus_lease', shell.quartus_lease),
        ):
            patch.start()
            self.addCleanup(patch.stop)
        self.explore = fakes.FakeExplore(self.state)

    def release(self, name='release'):
        return release_producer.release_shell(
            fakes.MISTEROSS, quartus_root='/fake', vendor_archive=self.work / 'vendor.zip',
            work=self.work / f'{name}-work', output=self.work / name, cache_dir=self.cache_dir)

    def persona(self, release, pid='pong', name=None, source=FAMILY_SOURCE):
        self.source = source
        self.explore = fakes.FakeExplore(self.state)
        name = name or pid
        try:
            return personas.build_persona(
                fakes.MISTEROSS, quartus_root='/fake', release=release, persona=pid,
                work=self.work / f'{name}-work', package_output=self.work / name)
        finally:
            self.source = SOURCE

    def test_persona_built_alone_joins_the_released_shell(self):
        release = self.release()
        document, base = personas.verify_release(release)
        self.assertEqual([entry['id'] for entry in base['personas']], ['idle'])

        packages = []
        for pid in ('pong', 'demo'):
            packages.append(self.persona(release, pid))
            # Only the persona compiles: no static shell, no idle, no project generation.
            self.assertEqual(self.explore.compiled, [f'persona_{pid}_b2'])
            self.assertEqual(self.explore.staged, [pid])
            self.assertEqual(self.explore.prepared, 0)
        pong = personas.verify_persona(packages[0])
        self.assertEqual(pong['shell'], document['shell'])
        self.assertEqual((pong['source']['repository'], pong['source']['revision']), FAMILY_SOURCE)
        inputs = json.loads((packages[0] / 'build-inputs.json').read_bytes())['source_inputs']
        self.assertIn(personas.RECIPE, inputs)
        self.assertIn(fakes.PONG_FILE, inputs)

        bundle = personas.compose(release / 'bundle', list(reversed(packages)), self.work / 'composed')
        manifest = shell.verify_bundle(bundle)
        self.assertEqual([entry['id'] for entry in manifest['personas']],
                         [pid for pid in shell.PERSONA_ORDER if pid in ('idle', 'pong', 'demo')])
        for field in ('shell', 'control_build_id', 'root_qdb_sha256', 'pof0', 'static_shell'):
            self.assertEqual(manifest[field], base[field], field)
        self.assertNotEqual(manifest['build_id'], base['build_id'])
        record = json.loads((bundle / 'build-inputs.json').read_bytes())
        validate_identities(record)
        self.assertEqual(record['dependencies'], {
            'hdmi-pr-personas/pong': FAMILY_SOURCE[1], 'hdmi-pr-personas/demo': FAMILY_SOURCE[1]})
        self.assertEqual(shell.composed_packages(record)['pong'], pong['package_id'])
        self.assertEqual((bundle / 'persona_pong.rbf').read_bytes(), (packages[0] / 'persona_pong.rbf').read_bytes())

        # A family this tree does not have: its persona still composes and verifies.
        with mock.patch.dict(shell.PERSONAS):
            del shell.PERSONAS['pong']
            shell.verify_bundle(bundle)
            again = personas.compose(release / 'bundle', packages, self.work / 'composed-elsewhere')
        self.assertEqual(shell.verify_bundle(again)['package_id'], manifest['package_id'])

        with self.assertRaisesRegex(BuildError, 'without composed personas'):
            personas.compose(bundle, packages[:1], self.work / 'twice')
        with self.assertRaisesRegex(BuildError, 'already has a persona pong'):
            personas.compose(release / 'bundle', [packages[0], packages[0]], self.work / 'duplicate')

        # The bundle must carry the package its record names.
        edited = writable(shutil.copytree(bundle, self.work / 'edited'))
        body = json.loads((edited / 'manifest.json').read_text())
        next(entry for entry in body['personas'] if entry['id'] == 'pong')['package_id'] = '0' * 64
        body['package_id'] = shell._manifest_package_id(body)
        (edited / 'manifest.json').write_text(json.dumps(body, indent=2, sort_keys=True) + '\n')
        with self.assertRaisesRegex(BuildError, 'persona package differs'):
            shell.verify_bundle(edited)

    def test_persona_for_another_shell_is_refused(self):
        first = self.release()
        package = self.persona(first)
        self.state.qdb_bytes = b'another-root-b2-qdb'
        self.cache_dir = self.work / 'other-cache'
        self.explore = fakes.FakeExplore(self.state)
        second = self.release('second')
        with self.assertRaisesRegex(BuildError, 'compiled against another static shell'):
            personas.compose(second / 'bundle', [package], self.work / 'mixed')

    def test_build_refuses_what_it_cannot_qualify(self):
        release = self.release()
        with self.assertRaisesRegex(BuildError, 'defines no HDMI\\+PR persona'):
            self.persona(release, 'idle')
        self.state.fail_rev = 'persona_pong_b2'
        with self.assertRaisesRegex(BuildError, 'failed STA timing closure'):
            self.persona(release, name='slow')
        self.assertFalse((self.work / 'slow').exists())
        self.state.fail_rev = None

        self.state.identities = {**self.state.identities, 'quartus': 'Version 26.4.0 sha256:' + 'b' * 64}
        with self.assertRaisesRegex(BuildError, 'shell release needs Quartus'):
            self.persona(release, name='newer')
        self.state.identities['quartus'] = 'Version 26.3.0 sha256:' + 'c' * 64

        damaged = shutil.copytree(release, self.work / 'damaged')
        (damaged / personas.ROOT_QDB).chmod(0o644)
        (damaged / personas.ROOT_QDB).write_bytes(b'x' * (damaged / personas.ROOT_QDB).stat().st_size)
        with self.assertRaisesRegex(BuildError, 'release file differs: root_b2.qdb'):
            self.persona(damaged, name='from-damaged')

        # Another install of the same Quartus version is accepted.
        package = self.persona(release)
        (package / 'persona_pong.rbf').chmod(0o644)
        (package / 'persona_pong.rbf').write_bytes(b'x')
        with self.assertRaisesRegex(BuildError, 'RBF size or digest differs'):
            personas.verify_persona(package)


if __name__ == '__main__':
    unittest.main()
