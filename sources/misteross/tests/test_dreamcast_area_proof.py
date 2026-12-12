"""Regression checks for the retimed AICA fit and the held SDRAM handshake."""
import hashlib
from pathlib import Path
import shutil
import subprocess
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import wet_area_netlist, wet_area_routes, wet_pvr_reset, wet_reset, wet_routes_signoff
from boards.de25nano.dreamcast import wet_audio_cdc_topology as audio_cdc

ROOT = Path(__file__).resolve().parents[1]
BOARD = ROOT/'boards/de25nano/dreamcast'


class AreaFit(unittest.TestCase):
    def test_decision_order_and_lut_pin_order(self):
        b = wet_area_netlist.Decisions()
        a,c = b.var('a'),b.var('c')
        self.assertEqual(b.both(a,c),b.both(c,a))
        self.assertEqual(b.table(0b1100,(a,c)),c)
        self.assertEqual(b.table(0b1010,(a,c)),a)
        self.assertNotEqual(b.select(a,c,0),b.select(a,c,1))
        self.assertEqual(b.support(b.select(a,c,c)),{'c'})

    def test_area_reader_requires_exact_fitted_payload(self):
        for raw,expected in [(wet_routes_signoff.AREA_RBF,True),('0'*64,False)]:
            fit = {'fit':{'artifacts':{'linux-boot.core.rbf':raw}}}
            self.assertEqual(wet_routes_signoff.area_fit(fit),expected)
        self.assertFalse(wet_routes_signoff.area_fit({}))

    def test_disc_renderer_is_the_compiled_source(self):
        for name, expected in wet_pvr_reset.DISC_RENDERER.items():
            unit = 'sh4' if name == 'fes_sh4_bram_system' else 'holly'
            src = ROOT/'cores/fes-common/rtl'/unit/(name+'.sv')
            self.assertEqual(hashlib.sha256(src.read_bytes()).hexdigest(), expected)
            self.assertNotEqual(expected, wet_pvr_reset.SOURCES[name])
        self.assertEqual(set(wet_pvr_reset.DISC_RENDERER), set(wet_pvr_reset.CLEAN_RENDERER) |
                         {'fes_holly_framebuffer', 'fes_sh4_bram_system'})

    def test_area_fit_tension_sources_remain_bound_to_the_original_machine(self):
        # The saved area-fit cone census cannot sign off the new palette and
        # framebuffer paths. Its G2 source is still shared with the new build.
        path = ROOT/'cores/fes-common/rtl/sh4/fes_dreamcast_g2.sv'
        self.assertEqual(wet_area_routes.TENSION_SOURCES, {
            'fes_dreamcast_g2.sv': hashlib.sha256(path.read_bytes()).hexdigest(),
            'fes_sh4_bram_system.sv': wet_pvr_reset.SOURCES['fes_sh4_bram_system'],
        })
        self.assertNotEqual(wet_area_routes.TENSION_SOURCES['fes_sh4_bram_system.sv'],
                            wet_pvr_reset.DISC_RENDERER['fes_sh4_bram_system'])

    def test_audio_guard_masks_depend_on_the_bound_physical_pins(self):
        guards = ((audio_cdc.EQ, ('DATAD', 'DATAE'), 0xFF0000FFFF0000FF),
                  (audio_cdc.TAKE, ('DATAC', 'DATAE'), 0x0F0FF0F00F0FF0F0),
                  (audio_cdc.EQ, ('DATAC', 'DATAE'), 0xF0F00F0FF0F00F0F),
                  (audio_cdc.TAKE, ('DATAB', 'DATAC'), 0x3C3C3C3C3C3C3C3C))
        for lut, pins, mask in guards:
            with self.subTest(lut=lut):
                audio_cdc.verify_guard(lut, pins, mask)
                with self.assertRaisesRegex(ValueError, 'truth table'):
                    audio_cdc.verify_guard(lut, pins, mask ^ (1 << 43))
                with self.assertRaisesRegex(ValueError, 'truth table'):
                    audio_cdc.verify_guard(lut, ('DATAA', pins[1]), mask)

    def test_another_saved_record_cannot_use_the_historical_reader(self):
        record = {'recipe':'recipe', 'abi_definition':'abi', 'repository':'repo', 'revision':'old'}
        with patch('boards.de25nano.package.export_core_package.verify_record_source_at_revision', return_value=record), \
             patch('boards.de25nano.producers.build_menu_package.require_clean_source', return_value=('repo','new')), \
             self.assertRaisesRegex(ValueError, 'unknown historical area-fit record'):
            wet_area_routes.reader_record(b'unrelated build record', [])

    def test_unqualified_reset_layout_rejects_extra_group_load(self):
        p = wet_reset
        edges = {(p.P,'in'):p.PEND_INPUTS,(p.PD,'in'):p.PEND_INPUTS,
                 (p.PD,'out'):{p.P,p.PD,p.WAVE_REG+'group|sealed'}}
        with self.assertRaisesRegex(ValueError,'unexpected destinations'):
            p.verify_reset_cones(edges)
        with self.assertRaisesRegex(ValueError,'different area-fit'):
            p.verify_reset_cones(edges,area_pending=True)

    @unittest.skipUnless(shutil.which('verilator') and shutil.which('c++'), 'Verilator and C++ required')
    def test_stalled_reads_writes_and_reset_at_each_handshake_state(self):
        tb = ROOT/'tests/fixtures/dreamcast_wave_handshake_tb.sv'
        with TemporaryDirectory() as work:
            subprocess.run(['verilator','--binary','--assert','--timing','--top-module','wave_handshake_tb',
                            '--Mdir',work,'-j','2','-Wno-fatal',tb,BOARD/'fes_dreamcast_wave_service_bridge.sv'],
                           check=True,capture_output=True,timeout=180)
            for phase in (0,1):
                proc = subprocess.run([Path(work)/'Vwave_handshake_tb',f'+phase={phase}'],
                                      check=True,capture_output=True,text=True,timeout=20)
                self.assertIn(f'PASS phase={phase} completed=110 reset_cases=85',proc.stdout)
