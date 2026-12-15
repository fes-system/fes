"""Forward-only roles for Dreamcast's exact post-fit wet review inputs."""

import copy
import unittest

from scripts import input_identity as ii


BOARD = 'boards/de25nano/dreamcast/'
RECIPE = BOARD + 'managed.py'
REVIEW_NAMES = {
    'wet_routes_signoff.py', 'wet-routes.tcl',
    'wet_reset.py', 'wet-reset.tcl', 'wet-pending-reset.tcl',
    'wet_wave_reset_replica.py', 'wet-wave-reset-replica.tcl',
    'wet_sdram.py', 'wet_sdram.tcl',
    'wet_wave_cdc.py', 'wet_wave_cdc.tcl',
    'wet_pvr_reset.py', 'wet-pvr-reset.tcl',
}
REVIEW = {BOARD + name for name in REVIEW_NAMES}
COMPILER = {
    RECIPE, BOARD + 'build.py', BOARD + 'aica-sdram.sdc',
    BOARD + 'aica-wave-service-cdc.sdc', BOARD + 'fes_dreamcast_aica_wave_service.sv',
}
OTHER = {BOARD + 'signoff.py', BOARD + 'wet-future.tcl'}
WET_FINISHED_FIT_READERS = {BOARD + name for name in ('wet-pvr-folded.tcl', 'wet_pvr_folded_physical.py',
                                                    'wet_pvr_folded_function.py', 'wet_pvr_folded_startup.py',
                                                    'wet-pvr-line-path.tcl', 'wet_pvr_line_path.py',
                                                    'wet-audio-cdc-topology.tcl', 'wet_audio_cdc_topology.py',
                                                    'wet-area-routes.tcl', 'wet_area_routes.py',
                                                    'wet_area_netlist.py', 'wet_area_wave.py')}


def fields():
    return {
        'format': 2, 'revision': '1' * 40, 'recipe': RECIPE,
        'recipe_sha256': '2' * 64, 'tools': {'quartus': 'fixture'},
        'parameters': {'core_id': 'fes.dreamcast', 'seed': 4,
                       'dreamcast_wet_wip_profile': 'de25-wet-wip-v1'},
        'source_inputs': dict.fromkeys(REVIEW | COMPILER | OTHER, '2' * 64),
    }


class DreamcastWetReviewIdentityTests(unittest.TestCase):
    def test_role_table_matches_exact_postfit_files(self):
        self.assertEqual(ii.DREAMCAST_WET_REVIEW_INPUTS, REVIEW)
        for path in REVIEW:
            self.assertEqual(ii.input_role(path, ii.DESIGN_V1), 'design')
            self.assertEqual(ii.input_role(path, ii.DESIGN_V2), 'design')

    def select(self):
        f = fields()
        f['parameters'][ii.DREAMCAST_WET_REVIEW_ROLE_KEY] = ii.DREAMCAST_WET_REVIEW_ROLE_V1
        return f

    def test_historical_records_still_bind_every_checker_in_design(self):
        old = ii.with_identities(fields(), policy=ii.DESIGN_V2)
        self.assertTrue(REVIEW <= ii.projections(old)[0]['source_inputs'].keys())
        before = ii.functional_key(old)
        old['source_inputs'][BOARD + 'wet_reset.py'] = '3' * 64
        with self.assertRaisesRegex(ValueError, 'identities do not match'):
            ii.validate_identities(old)
        self.assertNotEqual(before, ii.functional_key(ii.with_identities(old, policy=ii.DESIGN_V2)))

    def test_selected_checker_edits_move_record_but_not_design_or_toolchain(self):
        f = self.select()
        base = ii.with_identities(f, policy=ii.DESIGN_V2)
        for path in sorted(REVIEW):
            with self.subTest(path=path):
                edited = copy.deepcopy(base)
                edited['revision'] = '3' * 40
                edited['source_inputs'][path] = '3' * 64
                with self.assertRaisesRegex(ValueError, 'identities do not match'):
                    ii.validate_identities(edited)
                edited = ii.with_identities(edited, policy=ii.DESIGN_V2)
                self.assertEqual(ii.functional_key(base), ii.functional_key(edited))
                for identity in ('design', 'toolchain', 'evidence'):
                    self.assertEqual(base['identities'][identity], edited['identities'][identity])
                self.assertNotEqual(base['identities']['record'], edited['identities']['record'])
                self.assertEqual(edited['source_inputs'][path], '3' * 64)

    def test_compiler_inputs_seed_and_unlisted_helpers_still_move_design(self):
        base = ii.with_identities(self.select(), policy=ii.DESIGN_V2)
        for path in sorted(COMPILER | {BOARD + 'wet-future.tcl'}):
            with self.subTest(path=path):
                edited = copy.deepcopy(base)
                edited['source_inputs'][path] = '3' * 64
                self.assertNotEqual(ii.functional_key(base),
                                    ii.functional_key(ii.with_identities(edited, policy=ii.DESIGN_V2)))
        base_design = ii.functional_key(base)
        base['parameters']['seed'] = 5
        self.assertNotEqual(base_design, ii.functional_key(ii.with_identities(base, policy=ii.DESIGN_V2)))

    def test_new_wet_readers_do_not_change_v1_requirement_or_hardware_identity(self):
        selected = self.select()
        base = ii.with_identities(selected, policy=ii.DESIGN_V2)
        self.assertTrue(WET_FINISHED_FIT_READERS.isdisjoint(ii.DREAMCAST_WET_REVIEW_INPUTS))
        for path in sorted(WET_FINISHED_FIT_READERS):
            with self.subTest(path=path):
                self.assertEqual(ii.input_role(path, ii.DESIGN_V2), 'packaging')
                added = copy.deepcopy(selected)
                added['source_inputs'][path] = '3' * 64
                qualified = ii.with_identities(added, policy=ii.DESIGN_V2)
                self.assertEqual(qualified['identities']['design'], base['identities']['design'])
                self.assertNotEqual(qualified['identities']['record'], base['identities']['record'])

    def test_selector_is_scoped_and_fails_closed(self):
        for key, value in ((ii.DREAMCAST_WET_REVIEW_ROLE_KEY, 'unknown'),
                           ('dreamcast_wet_wip_profile', 'de25-dry'),
                           ('core_id', 'fes.menu')):
            with self.subTest(key=key):
                f = self.select()
                f['parameters'][key] = value
                with self.assertRaisesRegex(ValueError, 'invalid Dreamcast wet'):
                    ii.with_identities(f, policy=ii.DESIGN_V2)
        for key, value in (('recipe', BOARD + 'build.py'), ('source_inputs', fields()['source_inputs'].copy())):
            with self.subTest(key=key):
                f = self.select()
                f[key] = value
                if key == 'source_inputs':
                    del f[key][BOARD + 'wet-pending-reset.tcl']
                with self.assertRaisesRegex(ValueError, 'invalid Dreamcast wet'):
                    ii.with_identities(f, policy=ii.DESIGN_V2)
        with self.assertRaisesRegex(ValueError, 'invalid Dreamcast wet'):
            ii.with_identities(self.select(), policy=ii.DESIGN_V1)
        with self.assertRaisesRegex(ValueError, 'require design-v2'):
            ii.validate_identities(self.select())


if __name__ == '__main__':
    unittest.main()
