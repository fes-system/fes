"""Regression checks for the retimed AICA fit and the held SDRAM handshake."""
import hashlib
from pathlib import Path
import shutil
import subprocess
from tempfile import TemporaryDirectory
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from dreamcast_historical_sources import fitted_source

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

    def test_city_renderer_and_reset_sources_match_the_fitted_revision(self):
        from boards.de25nano.dreamcast import holly_city
        self.assertEqual(wet_pvr_reset.CITY_SOURCES['fes_de25_dreamcast_system'],holly_city.SYSTEM_SHA256)
        for name in ('fes_sh4_bram_system','fes_holly_frame','fes_holly_region','fes_holly_framebuffer'):
            group = 'sh4' if name=='fes_sh4_bram_system' else 'holly'
            src = ROOT/'cores/fes-common/rtl'/group/(name+'.sv')
            self.assertEqual(hashlib.sha256(fitted_source(src)).hexdigest(),wet_pvr_reset.CITY_SOURCES[name])

    def test_tension_register_sources_are_the_reviewed_rtl(self):
        old = wet_area_routes.TENSION_SOURCES
        city = wet_area_routes.CITY_TENSION_SOURCES
        self.assertEqual(old['fes_sh4_bram_system.sv'],wet_pvr_reset.SOURCES['fes_sh4_bram_system'])
        self.assertEqual(city['fes_sh4_bram_system.sv'],wet_pvr_reset.CITY_SOURCES['fes_sh4_bram_system'])
        self.assertEqual(old['fes_dreamcast_g2.sv'],city['fes_dreamcast_g2.sv'])
        for name,digest in city.items():
            parent = BOARD if name in ('fes_dreamcast_pvr_tables.sv','fes_dreamcast_vram_axi.sv') else ROOT/'cores/fes-common/rtl/sh4'
            self.assertEqual(hashlib.sha256(fitted_source(parent/name)).hexdigest(),digest)

    def test_city_placement_counts_peer_registers_and_timing_keeps_feedback(self):
        from boards.de25nano.dreamcast import wet_pvr_folded_physical as ph
        class Net:
            raw = b'// Location: FF_X1_Y2_N0\ntennm_ff a\n// Location: FF_X3_Y6_N0\ntennm_ff b\n'
            where = {'a':raw.index(b'tennm_ff a'), 'b':raw.index(b'tennm_ff b')}
            duplicates = set()
        groups = [('a','(1, 2)','1','(3, 6)','0','0','')]
        peer = ph.mapped_geometry(Net(),{'a':{'b'}},groups)
        self.assertEqual(peer['a']['atoms'],1)
        with self.assertRaisesRegex(ValueError,'distances'):
            ph.mapped_geometry(Net(),{'a':{'a','b'}},groups)
        with self.assertRaisesRegex(ValueError,'missing City route timing'):
            wet_area_routes.city_route_timing({}, {'a'}, {'a':{'a'}}, {'a':{'a','b'}})

    def test_city_routes_require_pinned_register_classes_and_async_inventory(self):
        with TemporaryDirectory() as work:
            path = Path(work)/'routes.tsv'
            groups = [(str(i),) for i in range(60)]
            for row,msg in [('clock\t0\tx','malformed'),('clocks\t0\tcpu','clock'),
                            ('async\t0\t2673\t1','async'),('from\t99\tpeer','unexpected'),
                            ('to\t1\tpeer\nto\t1\tpeer','repeated'),('path\t0','duplicate')]:
                path.write_text(row+'\n')
                with self.subTest(row=row), self.assertRaisesRegex(ValueError,msg):
                    wet_area_routes.city_route_report(path,groups)

    def test_city_pcm_transfer_requires_matching_cdc_and_functional_roles(self):
        from boards.de25nano.dreamcast import signoff
        p = audio_cdc.BASE
        function = {'pcm_lanes': 32, 'control_chains': 3, 'source_hold_driver': p+'i14~1',
                    'held_enable': p+audio_cdc.TAKE, 'held_sync_clear': p+audio_cdc.CLEAR,
                    'capture_enable': p+audio_cdc.EQ}
        physical = {**function, 'policy': signoff.AUDIO_CDC_TOPOLOGY_POLICY}
        signoff.verify_city_audio_join(function, physical)
        for key in function:
            with self.subTest(key=key), patch.dict(physical, {key: None}):
                with self.assertRaisesRegex(signoff.a.BuildError, 'register equations disagree'):
                    signoff.verify_city_audio_join(function, physical)
        with self.assertRaisesRegex(signoff.a.BuildError, 'register equations disagree'):
            signoff.verify_city_audio_join({}, physical)
        with self.assertRaisesRegex(ValueError, 'conflicting audio fit identities'):
            audio_cdc.inspect(BOARD, area=True, city=True)
        with self.assertRaisesRegex(ValueError, 'conflicting audio fit identities'):
            audio_cdc.inspect(BOARD, road=True)

    def test_opb_audio_uses_two_phase_copies_and_replicated_pair_valid(self):
        base = audio_cdc.BASE
        request, hold = base+'request', base+'source_hold'
        valid = {base+'lock_source[1]', base+'rate|pair_valid~DUPLICATE', 'dreamcast_guest|controller_sync[1]',
                 'dreamcast_guest|calibration_sync[1]', 'dreamcast_guest|console|boot_loader|running',
                 'dreamcast_guest|fabric_reset|sync_regs[1]', 'dreamcast_guest|console|wave_service|reset_pending~DUPLICATE'}
        phases = {base+f'serializer|phase[{i}]'+('~DUPLICATE' if i in (0,5) else '') for i in range(8)}
        roots = {(request, request+'|d'): phases | {base+'ack_sync', request, base+'lock_sync'},
                 (hold, hold+'|d'): valid | {hold, base+'request_sync', base+'acknowledge'}}
        for i in range(32):
            held = base+f'held_sample[{i}]'
            roots[held,held+'|sclr'] = valid
        audio_cdc.verify_request_roots(roots, opb=True)
        for key, names in roots.items():
            for n in names:
                if n.endswith('~DUPLICATE'):
                    wrong = (names - {n}) | {n.removesuffix('~DUPLICATE')}
                    with self.subTest(key=key, copy=n), self.assertRaises(ValueError):
                        audio_cdc.verify_request_roots({**roots,key:wrong}, opb=True)

    def test_road_audio_uses_phase_copy_and_original_wave_reset(self):
        base = audio_cdc.BASE
        valid = {base + 'lock_source[1]', base + 'rate|pair_valid',
                 'dreamcast_guest|controller_sync[1]~DUPLICATE', 'dreamcast_guest|calibration_sync[1]',
                 'dreamcast_guest|console|boot_loader|running', 'dreamcast_guest|fabric_reset|sync_regs[1]',
                 'dreamcast_guest|console|wave_service|reset_pending'}
        request, hold = base + 'request', base + 'source_hold'
        roots = {(request, request + '|d'): {base + 'ack_sync', request, base + 'lock_sync'} |
                 {base + f'serializer|phase[{i}]' + ('~DUPLICATE' if i == 2 else '') for i in range(8)},
                 (hold, hold + '|d'): valid | {hold, base + 'request_sync', base + 'acknowledge'}}
        for i in range(32):
            held = base + f'held_sample[{i}]'
            roots[held, held + '|sclr'] = valid.copy()
        audio_cdc.verify_request_roots(roots)
        for key, wrong in [((request, request + '|d'), audio_cdc.PHASE_2),
                           ((hold, hold + '|d'), base + 'request'),
                           ((held, held + '|sclr'), 'dreamcast_guest|console|wave_service|reset_pending~DUPLICATE')]:
            with self.subTest(key=key), self.assertRaisesRegex(ValueError, 'wrong'):
                audio_cdc.verify_request_roots({**roots, key: roots[key] | {wrong}})

    def test_road_audio_tick_requires_lock_and_all_eight_phase_bits(self):
        b = wet_area_netlist.Decisions()
        base, phase = audio_cdc.BASE, audio_cdc.PHASE_2
        tick = base + 'serializer|sample_tick~1'
        inputs = {'clk': base + 'audio_clock|iopll_0|tennm_ph2_iopll~O_OUT_CLK0',
                  'd': base + 'serializer|add_0~6_sumout', 'clrn': base + 'lock_sync~q',
                  'asdata': 'vcc', 'aload': 'gnd', 'sload': 'gnd', 'ena': 'vcc', 'sclr': 'gnd',
                  'sclr1': 'gnd', 'devclrn': 'devclrn', 'devpor': 'devpor'}
        cells = {phase + suffix: ('tennm_ff', {'is_wysiwyg': '"true"', 'power_up': '"low"'}, {**inputs, 'q': q})
                 for suffix, q in [('', phase), ('~DUPLICATE', phase + '~DUPLICATE_q')]}
        cells[tick] = ('tennm_lcell_comb', {}, {'combout': 'pulse'})
        bits = [b.var(base + f'serializer|phase[{i}]' + ('~DUPLICATE' if i == 2 else '')) for i in range(8)]
        bits.append(b.var(base + 'lock_sync'))
        signals = {'pulse': b.both(*bits)}
        net = SimpleNamespace(b=b, cell=cells.__getitem__, signal=signals.__getitem__)
        audio_cdc.verify_sample_tick(net, tick)
        for i in range(len(bits)):
            signals['pulse'] = b.both(*bits[:i], *bits[i+1:])
            with self.subTest(i=i), self.assertRaisesRegex(ValueError, 'sample tick'):
                audio_cdc.verify_sample_tick(net, tick)
        signals['pulse'] = b.both(*bits)
        for suffix in ('', '~DUPLICATE'):
            for pin in ('clk', 'clrn', 'd'):
                with patch.dict(cells[phase + suffix][2], {pin: 'vcc'}), self.assertRaisesRegex(ValueError, 'phase register'):
                    audio_cdc.verify_sample_tick(net, tick)

    def test_disc_renderer_matches_the_fitted_revision(self):
        for name, expected in wet_pvr_reset.DISC_RENDERER.items():
            unit = 'sh4' if name == 'fes_sh4_bram_system' else 'holly'
            src = ROOT/'cores/fes-common/rtl'/unit/(name+'.sv')
            self.assertEqual(hashlib.sha256(fitted_source(src)).hexdigest(), expected)
            self.assertNotEqual(expected, wet_pvr_reset.SOURCES[name])
        self.assertEqual(set(wet_pvr_reset.DISC_RENDERER), set(wet_pvr_reset.CLEAN_RENDERER) |
                         {'fes_holly_framebuffer', 'fes_sh4_bram_system'})

    def test_area_fit_tension_sources_remain_bound_to_the_original_machine(self):
        from boards.de25nano.dreamcast import holly_city
        # Both the G2 and the framebuffer paths have moved since the saved census.
        path = ROOT/'cores/fes-common/rtl/sh4/fes_dreamcast_g2.sv'
        self.assertEqual(wet_area_routes.TENSION_SOURCES, {
            'fes_dreamcast_g2.sv': hashlib.sha256(fitted_source(path)).hexdigest(),
            'fes_sh4_bram_system.sv': wet_pvr_reset.SOURCES['fes_sh4_bram_system'],
        })
        current = hashlib.sha256(path.read_bytes()).hexdigest()
        self.assertEqual(current, holly_city.BURST_CPU_HDMI_SOURCES[holly_city.SH4 + path.name])
        self.assertNotEqual(current, wet_area_routes.TENSION_SOURCES[path.name])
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

    def test_opb_retimed_feedback_and_bus_select(self):
        # Independent LUT truth tables from the fitted netlist. Every input
        # on these three LUTs is inverted at its physical data pin.
        from functools import cache
        a, b = wet_area_routes.A, wet_area_netlist.Decisions()
        wr, clear = a+'write_access~RTM', a+'state.CLEAR~RTM'
        g = a+'arm_owner~0'
        inputs = {}
        for stem, drivers in (
            (wr, (a+'write_access~0', a+'cpu|write~0', wet_area_routes.MACHINE+'g2_bus|port_write~0',
                  a+'select_arm~0', g)),
            (clear, (a+'state.REPLY~DUPLICATE', a+'i53097~6', wet_area_routes.G+'console|wave_service|audio_muted~0',
                     a+'i53097~0', a+'i53097~5')),
        ):
            for i, name in enumerate(drivers, 1):
                inputs[stem if i == 1 else stem+'_'+str(i)] = dict(d=name, ena='vcc', sclr='gnd')
        inputs[a+'arm_owner'] = dict(d='owner', ena='vcc', sclr='gnd')
        def lut(mask, *names):
            return b.table(mask, tuple(b.invert(b.var(n)) for n in names))
        reset = b.var('reset')
        values = {
            'vcc': 1, 'gnd': 0, inputs[clear+'_3']['d']: b.invert(reset),
            inputs[wr]['d']: lut(0x00FFE2E2, wr+'_2', wr+'_4', wr+'_3', wr, wr+'_5'),
            inputs[clear+'_2']['d']: lut(0x0000FFF7, clear, clear+'_2', clear+'_5', clear+'_4', clear+'_3'),
            inputs[wr+'_4']['d']: lut(0xF0F000F0, 'unused0', 'unused1', a+'cpu|valid~0', a+'i10~0', a+'last_arm'),
            'owner': lut(0x008CFF8C, a+'last_arm', a+'cpu|valid~0', a+'i10~0', g, a+'arm_owner'),
        }
        def resolve(name):
            return False, name, (name, 'q' if name == a+'state.REPLY~DUPLICATE' else 'combout')
        net = SimpleNamespace(b=b, cutpoints={}, cell=lambda name: (None, {}, {'combout':name}),
                              signal=cache(values.__getitem__), resolve=resolve,
                              clocked=lambda name, clk: inputs.get(name, {'ena': g}))
        wet_area_routes.opb_controls(net, reset)
        for key in values.keys() - {'gnd', 'vcc'}:
            net.signal.cache_clear()
            with patch.dict(values, {key: b.invert(values[key])}), self.subTest(key=key), self.assertRaises(ValueError):
                wet_area_routes.opb_controls(net, reset)
            self.assertFalse(net.cutpoints)
        for name in inputs.keys() - {a+'arm_owner'}:
            with patch.dict(inputs[name], {'d': 'other'}), self.subTest(name=name), self.assertRaisesRegex(ValueError, 'mode'):
                wet_area_routes.opb_controls(net, reset)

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
