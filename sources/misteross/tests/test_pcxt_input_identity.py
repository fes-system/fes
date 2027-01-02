"""Which changes to the PC/XT's Quartus recipe move its design or toolchain identity."""
import copy
import unittest

from scripts import build_fes_pcxt_quartus as pcxt_quartus
from scripts.input_identity import with_identities
from tests.test_identity_report import fields


class PcxtInputIdentityTests(unittest.TestCase):
    def test_quartus_recipe_version_drift_is_toolchain_only(self):
        recipe = {'version': 'Quartus Lite 17.0', 'seeds': [1, 2, 3], 'threads': 2}
        before = with_identities(fields())
        before['parameters'].update(pcxt_quartus.quartus_recipe_parameters(recipe))
        before = with_identities(before)
        changed = dict(recipe, version='Quartus Lite 17.1')
        after = copy.deepcopy(before)
        after['parameters'].update(pcxt_quartus.quartus_recipe_parameters(changed))
        after = with_identities(after)
        self.assertEqual(before['identities']['design'], after['identities']['design'])
        self.assertNotEqual(before['identities']['toolchain'], after['identities']['toolchain'])

    def test_quartus_first_seed_drift_moves_design_identity(self):
        recipe = {'version': 'Quartus Lite 17.0', 'seeds': [1, 2, 3], 'threads': 2}
        before = with_identities(fields())
        before['parameters'].update(pcxt_quartus.quartus_recipe_parameters(recipe))
        before = with_identities(before)
        changed = dict(recipe, seeds=[4, 2, 3])
        after = copy.deepcopy(before)
        after['parameters'].update(pcxt_quartus.quartus_recipe_parameters(changed))
        after = with_identities(after)
        self.assertNotEqual(before['identities']['design'], after['identities']['design'])
        self.assertEqual(before['identities']['toolchain'], after['identities']['toolchain'])

    def test_quartus_thread_count_is_toolchain_metadata(self):
        recipe = {'version': 'Quartus Lite 17.0', 'seeds': [1, 2, 3], 'threads': 2}
        before = with_identities(fields())
        before['parameters'].update(pcxt_quartus.quartus_recipe_parameters(recipe))
        before = with_identities(before)
        changed = dict(recipe, threads=4)
        after = copy.deepcopy(before)
        after['parameters'].update(pcxt_quartus.quartus_recipe_parameters(changed))
        after = with_identities(after)
        self.assertEqual(before['identities']['design'], after['identities']['design'])
        self.assertNotEqual(before['identities']['toolchain'], after['identities']['toolchain'])


if __name__ == '__main__':
    unittest.main()
