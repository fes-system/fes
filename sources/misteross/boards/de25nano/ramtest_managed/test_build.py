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
    def test_sweep_top_keeps_the_reviewed_audio_wiring_and_wires_the_capture_bus(self):
        # The audio review (scanout/audio_reference.py) takes the machine PLL with
        # the model's pll_outputs and the audio wrapper as one block; a sweep
        # model's pll_outputs carry the capture clock and its reconfiguration bus.
        spec = load('de25_ramtest_spec', HERE / 'build.py')
        for model in ('sweep100c2', 'sweep100c3', 'sweep112c3', 'fixed126c3'):
            with self.subTest(model=model):
                top = ' '.join(spec.board.top_after(spec, model).split())
                block = ' '.join(('machine_pll fes_machine_pll ( .refclk(CLOCK1_50), .rst(!top_reset_n), '
                                  '.outclk_0(machine_clk), .outclk_1(machine_audio_clk), ' +
                                  spec.CLOCKS.MODEL_CLOCKS[model]['pll_outputs'] +
                                  ' .locked(machine_pll_locked) ); fes_de25_machine_audio fes_audio_inst (').split())
                self.assertEqual(top.count(block), 1)
                self.assertEqual(top.count('machine_pll fes_'), 1)
                self.assertIn('.outclk_2(machine_sdram_cap_clk), .core_avl_clk(machine_sdram_cap_clk), '
                              '.core_avl_address(capture_pll_avl_address)', top)
                self.assertIn('.fes_scanout_sdram_pll_locked(machine_pll_locked),', top)

    def test_fixed_model_samples_its_pll_phase_and_never_sweeps(self):
        # fixed126c3: the IP's 2540 ps on output 2 is the PHY's clock 4, phase 8,
        # 14443 ps after the launching DRAM_CLK edge; the header fixes that cell.
        spec = load('de25_ramtest_spec', HERE / 'build.py')
        self.assertNotIn('sweep120c3', spec.MODELS)
        self.assertNotIn('sweep126c3', spec.MODELS)
        timing = spec.sdram_timing('fixed126c3')
        self.assertEqual(timing['fixed'], {'clock': 4, 'phase': 8, 'sample_ps': 14443, 'step_ps': 317})
        self.assertIsNone(spec.sdram_timing('sweep100c3')['fixed'])
        header = spec.sdram_header('fixed126c3').decode()
        for line in ('`define FES_RAMTEST_SDRAM_SWEEP 1', '`define FES_RAMTEST_FIXED_CLOCK 4',
                     '`define FES_RAMTEST_FIXED_PHASE 8', "`define FES_RAMTEST_FIXED_SAMPLE_BCD 20'h14443",
                     "`define FES_RAMTEST_FIXED_STEP_BCD 20'h00317"):
            self.assertIn(line, header)
        self.assertNotIn('FIXED', spec.sdram_header('sweep112c3').decode())
        self.assertEqual(spec.model_clock('fixed126c3')['pll_parameters']['gui_phase_shift2'], '2540.0')
        self.assertIn(b'DRAM_CLK DDIO changed', spec.sdram_constraints('fixed126c3'))
        self.assertIn(b'DRAM_CLK DDIO changed', spec.sdram_constraints('sweep100c3'))
        # A fixed-PHY model never queries the DDIO it lacks (Design Assistant TMC-20026).
        fixed = spec.sdram_constraints('sdram')
        self.assertNotIn(b'dram_clk_ddio', fixed)
        self.assertIn(b'create_generated_clock -name DRAM_CLK -source $machine_clock_source', fixed)
        self.assertIn(b'create_generated_clock -name DRAM_CLK -source $dram_clk_ddio',
                      spec.sdram_constraints('fixed126c3'))
        entry = spec.CLOCKS.MODEL_CLOCKS['fixed126c3']
        try:
            spec.CLOCKS.MODEL_CLOCKS['fixed126c3'] = dict(entry, fixed={'clock': 4, 'phase': 9})
            with self.assertRaisesRegex(ValueError, 'fixed capture cell'):
                spec.sdram_timing('fixed126c3')
            spec.CLOCKS.MODEL_CLOCKS['fixed126c3'] = dict(entry, fixed={'clock': 6, 'phase': 8})
            with self.assertRaisesRegex(ValueError, 'fixed capture cell'):
                spec.sdram_timing('fixed126c3')
        finally:
            spec.CLOCKS.MODEL_CLOCKS['fixed126c3'] = entry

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
