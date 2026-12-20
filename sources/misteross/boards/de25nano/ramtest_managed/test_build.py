"""Managed SDRAM tester's source and package boundaries, with no vendor tools."""
from pathlib import Path
import importlib.util
import json
import tempfile
import tomllib
import unittest

HERE = Path(__file__).resolve().parent


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class ManagedRamtestBuildTests(unittest.TestCase):
    def test_sweep_top_keeps_the_reviewed_audio_wiring_and_adds_a_capture_pll(self):
        # The audio review (scanout/audio_reference.py) takes the machine PLL with
        # the model's pll_outputs and the audio wrapper as one block; a sweep
        # model's capture PLL comes after it and owns the reconfiguration bus.
        spec = load('de25_ramtest_spec', HERE / 'build.py')
        for model in ('sweep100c2', 'sweep100c3'):
            with self.subTest(model=model):
                top = ' '.join(spec.board.top_after(spec, model).split())
                block = ' '.join(('machine_pll fes_machine_pll ( .refclk(CLOCK1_50), .rst(!top_reset_n), '
                                  '.outclk_0(machine_clk), .outclk_1(machine_audio_clk), ' +
                                  spec.CLOCKS.MODEL_CLOCKS[model]['pll_outputs'] +
                                  ' .locked(machine_pll_locked) ); fes_de25_machine_audio fes_audio_inst (').split())
                self.assertEqual(top.count(block), 1)
                self.assertEqual(top.count('machine_pll fes_capture_pll ( .refclk(CLOCK1_50),'), 1)
                self.assertIn('.outclk_2(machine_sdram_cap_clk), .locked(capture_pll_locked), '
                              '.core_avl_clk(machine_clk), .core_avl_address(capture_pll_avl_address)', top)
                self.assertIn('.fes_scanout_sdram_pll_locked(capture_pll_locked),', top)

    def test_component_contains_real_scan_controller_and_managed_transport(self):
        spec = load('de25_ramtest_spec', HERE / 'build.py')
        sources = spec.board.capture(spec)
        files, derived, _ = spec.board.component_files(spec, sources)
        tcl = files['fes_de25_ramtest_standard_hw.tcl']
        for name in ('fes_de25_ramtest_standard.v', 'fes_de25_ram_scan.v', 'fes_sdram.v',
                     'fes_sdram_de25.v', 'fes_sdram_de25_avalon.v', 'fes_de25_managed_ram_scan.v',
                     'fes_de25_ramtest_hold_guard.v', 'fes_de25_ramtest_video.v',
                     'fes_de25_computer_transport.v'):
            self.assertIn(name, files)
            self.assertIn(name.encode(), tcl)
        tcl_tokens = set(tcl.decode().replace('{', ' ').replace('}', ' ').split())
        for name in ('fes_de25_min_scanout.v', 'fes_de25_min_session_display.v'):
            self.assertIn(name, tcl_tokens)
        for legacy in ('fes_de25_scanout.v', 'fes_de25_session_display.v',
                       'fes_menu_video.v', 'fes_menu_reader_de25.v', 'fes_display_plane.v'):
            self.assertNotIn(legacy, files)
            self.assertNotIn(legacy, tcl_tokens)
        self.assertIn('fes_de25_computer_transport.v', derived)
        # The board SDRAM is on fes_sdram (#2451 S3), not the old controller.
        self.assertNotIn('fes_de25_sdram.v', files)
        self.assertNotIn(b'fes_de25_sdram.v', tcl)
        self.assertIn(b'fes_sdram_de25_avalon #(', files['fes_de25_ramtest_standard.v'])
        self.assertIn(b'fes_de25_min_session_display #(', files['fes_de25_ramtest_standard.v'])
        params = spec.record_parameters(None)
        self.assertEqual(params['sdram_test_bytes'], 128 * 1024 * 1024)
        self.assertEqual(params['signoff_findings_review_policy'], spec.SIGNOFF_POLICY)
        self.assertFalse(spec.board.has_window(spec))

    def test_package_declares_standard_shell_not_hps_tester(self):
        import sys
        sys.path.insert(0, str(HERE.parents[2]))
        from boards.de25nano.producers.build_ramtest_package import MACHINE
        record = {'repository': 'https://example.invalid/repo', 'revision': '1'*40,
                  'recipe_sha256': '2'*64, 'tools': {'quartus': 'test'},
                  'parameters': {'core_id': 'fes.ramtest', 'model': 'sdram',
                                 'guest_memory': 'board-sdram',
                                 'programming_profile': 'de25-linux-computer-v1'},
                  'identities': {'design': {'id': '3'*32}}}
        with tempfile.TemporaryDirectory() as directory:
            payload = Path(directory) / 'core.rbf'
            payload.write_bytes(b'synthetic manifest validation only')
            manifest = tomllib.loads(MACHINE.manifest(json.dumps(record).encode(), payload).decode())
        self.assertEqual(manifest['abi']['id'], 'fes.computer')
        self.assertEqual(manifest['format'], 2)
        names = {item['id'] for item in manifest['interfaces']}
        self.assertIn('fes.video.session-display', names)
        self.assertNotIn('fes.memory.hps-ddr', names)
        self.assertNotIn('fes.fabric.de25-hps-window', names)
        self.assertNotIn('fes.fabric.firmware-upload', names)


if __name__ == '__main__':
    unittest.main()
