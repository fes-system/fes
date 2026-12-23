from dataclasses import replace
from pathlib import Path
import re
import sys
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'scripts'))

import core_ownership
import recipes


def cells():
    for board in recipes.BOARDS:
        for core, recipe in recipes.load_recipes(board=board).items():
            yield board, core, recipe


class OwnershipTest(unittest.TestCase):
    def test_every_registered_cell_owns_existing_paths(self):
        for board, core, recipe in cells():
            with self.subTest(board=board, core=core):
                paths = core_ownership.owned_paths(recipe)
                self.assertIn('sources/misteross/' + recipe.producer_script, paths)
                self.assertIn('sources/misteross/' + recipe.lock_path, paths)
                for path in paths:
                    self.assertTrue((ROOT / path).exists(), path)

    def test_shared_rtl_is_not_owned(self):
        for board, core, recipe in cells():
            for path in core_ownership.owned_paths(recipe):
                self.assertFalse(path.startswith('sources/misteross/cores/fes-common'), (board, core, path))

    def test_pcp5_owns_the_pc386_firmware_it_links(self):
        paths = core_ownership.owned_paths(recipes.recipe_for('fes.pcp5', board='de25-nano'))
        self.assertIn('sources/misteross/cores/fes-pc386/firmware', paths)
        self.assertIn('sources/misteross/cores/fes-pcp5', paths)
        self.assertIn('sources/misteross/boards/de25nano/pcp5', paths)

    def test_board_paths_add_to_the_core(self):
        de25 = core_ownership.owned_paths(recipes.recipe_for('fes.spectrum', board='de25-nano'))
        de10 = core_ownership.owned_paths(recipes.recipe_for('fes.spectrum'))
        self.assertIn('sources/misteross/boards/de25nano/spectrum', de25)
        self.assertNotIn('sources/misteross/boards/de25nano/spectrum', de10)
        self.assertIn('sources/misteross/cores/fes-spectrum', de25)

    def test_unknown_core_and_escaping_paths_are_refused(self):
        recipe = recipes.recipe_for('fes.menu')
        with self.assertRaisesRegex(ValueError, 'no ownership'):
            core_ownership.owned_paths(replace(recipe, core_id='fes.unknown'))
        with self.assertRaisesRegex(ValueError, 'invalid owned path'):
            core_ownership.owned_paths(recipe, {'version': 1, 'cores': {'fes.menu': ['../outside']}})

    def test_recipe_digest_ignores_acceptance_only(self):
        recipe = recipes.recipe_for('fes.menu')
        digest = core_ownership.recipe_digest(recipe)
        self.assertEqual(digest, core_ownership.recipe_digest(replace(recipe, hil_kits=('A',), hil_check='x')))
        self.assertNotEqual(digest, core_ownership.recipe_digest(replace(recipe, producer_arguments=('--x',))))


class ContractTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.registry = core_ownership.contract_registry()
        cls.manifest = {'abi': {'id': 'fes.application', 'major': 1, 'minor': 0},
                        'interfaces': [{'id': 'fes.gamepad', 'major': 1, 'minor': 0, 'required': True}],
                        'target': {'platform': 'de10_nano', 'programming_profile': 'fes-gp-v1'}}

    def test_current_majors_are_compatible_whatever_the_minor(self):
        self.assertEqual(core_ownership.incompatibilities(self.manifest, self.registry), [])
        newer_minor = dict(self.manifest, abi={'id': 'fes.application', 'major': 1, 'minor': 99})
        self.assertEqual(core_ownership.incompatibilities(newer_minor, self.registry), [])

    def test_major_changes_and_missing_profiles_are_incompatible(self):
        cases = (
            dict(self.manifest, abi={'id': 'fes.application', 'major': 2, 'minor': 0}),
            dict(self.manifest, interfaces=[{'id': 'fes.gamepad', 'major': 9, 'minor': 0, 'required': True}]),
            dict(self.manifest, target={'platform': 'de10_nano', 'programming_profile': 'retired-v0'}),
        )
        for manifest in cases:
            with self.subTest(manifest=manifest):
                self.assertTrue(core_ownership.incompatibilities(manifest, self.registry))

    def test_every_interface_a_producer_declares_is_offered(self):
        # An unlisted interface reads as withdrawn and rebuilds its cores every night.
        misteross = ROOT / 'sources/misteross'
        declared = re.compile(r"""['"](fes\.(?:capture|expansion|joystick|media|fabric|video)\.[a-z0-9.-]*[a-z0-9])['"]""")
        missing = {}
        for folder in ('scripts', 'boards', 'cores'):
            for path in (misteross / folder).rglob('*.py'):
                name = path.relative_to(misteross).as_posix()
                if 'test' in name:
                    continue
                for interface in declared.findall(path.read_text()):
                    if interface not in self.registry['interfaces']:
                        missing.setdefault(interface, set()).add(name)
        self.assertEqual(missing, {})

    def test_a_package_declaring_contractless_interfaces_is_kept(self):
        manifest = dict(self.manifest, interfaces=[
            {'id': 'fes.expansion.coleco-bus', 'major': 2, 'minor': 0, 'required': False},
            {'id': 'fes.capture.de25-native', 'major': 1, 'minor': 0, 'required': False}])
        self.assertEqual(core_ownership.incompatibilities(manifest, self.registry), [])
        manifest['interfaces'][0]['major'] = 1
        self.assertEqual(len(core_ownership.incompatibilities(manifest, self.registry)), 1)


if __name__ == '__main__':
    unittest.main()
