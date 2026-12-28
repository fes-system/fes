from dataclasses import asdict, make_dataclass, replace
from pathlib import Path
import re
import subprocess
import sys
import unittest
from unittest.mock import patch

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
                if recipe.producer_module != core_ownership.PORT_PRODUCER:
                    self.assertIn('sources/misteross/' + recipe.producer_script, paths)
                self.assertIn('sources/misteross/' + recipe.lock_path, paths)
                for path in paths:
                    self.assertTrue((ROOT / path).exists(), path)

    def test_shared_rtl_is_not_owned(self):
        for board, core, recipe in cells():
            for path in core_ownership.owned_paths(recipe):
                self.assertFalse(path.startswith('sources/misteross/cores/fes-common'), (board, core, path))

    def test_a_port_owns_only_the_board_lock(self):
        # The generic producer is shared by every port, so it reaches each at its next build.
        port = replace(recipes.recipe_for('fes.pcxt-dos', board='de25-nano'), core_id='mister.demo',
                       producer_module=core_ownership.PORT_PRODUCER)
        self.assertEqual(core_ownership.owned_paths(port), ['sources/misteross/' + port.lock_path])

    def test_review_tables_docs_and_benches_rebuild_nothing(self):
        kept = ('boards/de25nano/pcxt/signoff_bases.py', 'boards/de25nano/pcxt/README.md',
                'boards/de25nano/pcxt/sim.py', 'boards/de25nano/pcxt/standard_tb.cpp',
                'boards/de25nano/pcxt/test_build.py', 'cores/fes-pcxt/sim/machine_top.sv')
        built = ('boards/de25nano/pcxt/build.py', 'cores/fes-pc386/rtl/pc386_ata.sv',
                 'cores/fes-pc286/sim/bootstrap.S', 'cores/fes-pcxt/sim/freedos.lock',
                 'boards/de25nano/quartus.lock')
        for path in kept:
            self.assertTrue(core_ownership.not_built('sources/misteross/' + path), path)
        for path in built:
            self.assertFalse(core_ownership.not_built('sources/misteross/' + path), path)
        # A change to a machine's signoff table alone (as in PR 829) rebuilds nothing of it.
        changed = 'sources/misteross/boards/de25nano/pcxt/signoff_bases.py\nsources/misteross/cores/fes-pcxt/rtl/x.sv\n'
        with patch.object(core_ownership.subprocess, 'run',
                          return_value=subprocess.CompletedProcess([], 0, stdout=changed)):
            self.assertEqual(core_ownership.owned_changes(recipes.recipe_for('fes.pcxt-dos', board='de25-nano'), 'a', 'b'),
                             ['sources/misteross/cores/fes-pcxt/rtl/x.sv'])

    def test_pcp5_owns_the_pc386_firmware_it_links(self):
        paths = core_ownership.owned_paths(recipes.recipe_for('fes.pcp5', board='de25-nano'))
        self.assertIn('sources/misteross/cores/fes-pc386/firmware', paths)
        self.assertIn('sources/misteross/cores/fes-pcp5', paths)
        self.assertIn('sources/misteross/boards/de25nano/pcp5', paths)

    def test_cdi_owns_its_core_board_directory_and_shell(self):
        paths = core_ownership.owned_paths(recipes.recipe_for('fes.cdi', board='de25-nano'))
        self.assertEqual(paths, ['sources/misteross/' + path for path in (
            'boards/de25nano/cdi', 'boards/de25nano/producers/build_cdi_package.py',
            'boards/de25nano/quartus.lock', 'boards/de25nano/shared-rtl/fes_cdi_core.sv', 'cores/fes-cdi')])

    def test_board_paths_add_to_the_core(self):
        de25 = core_ownership.owned_paths(recipes.recipe_for('fes.ramtest', board='de25-nano'))
        de10 = core_ownership.owned_paths(recipes.recipe_for('fes.ramtest'))
        self.assertIn('sources/misteross/boards/de25nano/ramtest', de25)
        self.assertNotIn('sources/misteross/boards/de25nano/ramtest', de10)
        self.assertIn('sources/misteross/cores/fes-ramtest', de25)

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

    def test_video_part_only_changes_recipes_that_use_it(self):
        digest = core_ownership.recipe_digest
        for board in recipes.BOARDS:
            with self.subTest(board=board):
                recipe = replace(recipes.recipe_for('fes.pcxt-dos', board=board), video_part=None)
                previous = asdict(recipe)
                del previous['video_part']
                old = make_dataclass('PreviousRecipe', previous)(**previous)
                self.assertEqual(digest(old), digest(recipe))
                part = replace(recipe, video_part={'placer_seed': 1})
                self.assertNotEqual(digest(recipe), digest(part))
                self.assertNotEqual(digest(part), digest(replace(recipe, video_part={'placer_seed': 2})))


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
        declared = re.compile(r"""['"](fes\.(?:arcade|audio|capture|expansion|joystick|keyboard|media|memory|fabric|video)\.[a-z0-9.-]*[a-z0-9])['"]""")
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
