"""Verify Dreamcast source bindings and wave RAM timing signoff."""
import json
from pathlib import Path
import tempfile
import unittest

from boards.de25nano.dreamcast import build, signoff
from boards.de25nano.scanout.video_outputs import MODELS
from scripts.fes_build_common import BuildError


class DreamcastSdramSignoffTests(unittest.TestCase):
    def test_native_aica_managed_wrappers_keep_pcm_disabled(self):
        compiled = 'dreamcast/fes_de25_dreamcast_system.sv'
        for wip in (False, True):
            for aica_sdram in (False, True):
                with self.subTest(wip=wip, aica_sdram=aica_sdram), tempfile.TemporaryDirectory() as temp:
                    project = Path(temp)
                    (project / 'dreamcast').mkdir()
                    build.prepare_system(project / 'dreamcast', build.GDROM_RTC, board_loader=True, board_gdrom=True,
                                         menu_controller=True, hps_boot=wip, native_aica=True, aica_sdram=aica_sdram)
                    wrapper = project / compiled
                    rtl = wrapper.read_text()
                    self.assertIn('    fes_aica_boot aica (', rtl)
                    self.assertIn('.pcm_valid(unused_aica_pcm_valid)', rtl)
                    expected = signoff.reviewed_sources(True, True, wip, native_aica=True, aica_sdram=aica_sdram)
                    signoff.verify_reviewed_source(project, compiled, expected[compiled])

    def test_pvr_advisories_require_fitted_nonnegative_same_clock_paths(self):
        target = signoff.PVR_MACHINE + 'pvr_mem_address[26]~1_R6_X65_Y17_N0_I16_dff'
        other = signoff.PVR_MACHINE + 'pvr_bus|ready'
        self.assertIsNotNone(signoff.PVR_TENSION_NAME.fullmatch(target))
        for port in ('c2dma|destination[23]~DUPLICATE', 'c2dma|lmmode[1]', 'renderer.select_texture'):
            self.assertIsNotNone(signoff.PVR_TENSION_NAME.fullmatch(signoff.PVR_MACHINE + port))
        self.assertIsNone(signoff.PVR_TENSION_NAME.fullmatch(other))
        d = signoff.BUS
        rows = []
        for corner in sorted(MODELS):
            for kind in ('setup', 'hold'):
                rows.append((corner, target, '-from', kind, target, other, '0.012', d, d))
                rows.append((corner, target, '-to', kind, other, target, '0.026', d, d))
        with tempfile.TemporaryDirectory() as temp:
            reports = Path(temp)
            path = reports / 'pvr-tension.tsv'
            data = ''.join('\t'.join(row) + '\n' for row in rows)
            path.write_text(data)
            self.assertEqual(signoff.verify_pvr_tension(reports, [target]), {target: '0.012'})
            for invalid in (data.replace('\t0.012\t', '\t-0.012\t', 1),
                            data.replace(d, signoff.REF, 1),
                            '\n'.join(data.splitlines()[1:]) + '\n'):
                path.write_text(invalid)
                with self.assertRaises(BuildError):
                    signoff.verify_pvr_tension(reports, [target])

    def test_pvr_grant_and_framebuffer_advisories_require_local_path_ends(self):
        prefix = signoff.PVR_MACHINE
        covered = (
            'renderer.port_bank[4]',
            'renderer.framebuffer|write_address[22]',
            'pvr_bus|pio_address[20]~C8_X76_Y18_N0_I2_dff',
            'pvr_dma|pvr_current[20]~C8_X82_Y22_N0_I3_dff',
            'renderer.select_texture~DUPLICATE_C4_X76_Y15_N0_I29_dff',
            'pvr_mem_address[6]~16xsyn_59_BLOCK_INPUT_MUX_PASSTHROUGH_X78_Y18_N0_I61_dff',
        )
        for endpoint in covered:
            self.assertIsNotNone(signoff.PVR_LOCAL_ADVISORY.fullmatch(prefix + endpoint))
        pio_address = prefix + covered[2]
        fabric_release = signoff.GUEST + 'fabric_reset|sync_regs[1]'
        self.assertTrue(signoff.pvr_local_peer(pio_address, fabric_release, '-to'))
        self.assertFalse(signoff.pvr_local_peer(pio_address, fabric_release, '-from'))
        self.assertFalse(signoff.pvr_local_peer(pio_address, signoff.CAL_META, '-to'))
        self.assertFalse(signoff.pvr_local_peer(prefix + covered[1], fabric_release, '-to'))
        for endpoint in (
            'renderer.port_bank[5]', 'renderer.framebuffer|write_address[29]',
            'renderer.framebuffer|bursts[0]', 'pvr_bus|pio_address[11]~C2_X76_Y22_N0_I21_dff',
            'pvr_dma|pvr_current[24]~C8_X82_Y22_N0_I3_dff',
            'pvr_mem_address[6]~16xsyn_59_Unknown_X78_Y18_N0_I61_dff',
        ):
            self.assertIsNone(signoff.PVR_LOCAL_ADVISORY.fullmatch(prefix + endpoint))
        target = prefix + covered[0]
        peer = prefix + 'pvr_bus|pio_address[28]'
        d = signoff.BUS
        rows = []
        for corner in sorted(MODELS):
            for kind in ('setup', 'hold'):
                rows.append((corner, target, '-from', kind, target, peer, '0.077', d, d))
                rows.append((corner, target, '-to', kind, peer, target, '2.289', d, d))
        with tempfile.TemporaryDirectory() as temp:
            reports = Path(temp)
            path = reports / 'pvr-tension.tsv'
            data = ''.join('\t'.join(row) + '\n' for row in rows)
            path.write_text(data)
            self.assertEqual(signoff.verify_pvr_tension(reports, [target]), {target: '0.077'})
            # Clock coincidence does not make an out-of-scope endpoint reviewed.
            path.write_text(data.replace(peer, signoff.GUEST + 'console|vram|system_owner', 1))
            with self.assertRaisesRegex(BuildError, 'leaves the Holly machine'):
                signoff.verify_pvr_tension(reports, [target])

    def test_texture_source_still_matches_the_divider_review(self):
        source = (Path(__file__).resolve().parents[1] /
                  'cores/fes-common/rtl/holly/fes_holly_texture.sv')
        name = 'dreamcast/fes_holly_texture.sv'
        with tempfile.TemporaryDirectory() as temp:
            project = Path(temp)
            (project / name).parent.mkdir()
            (project / name).write_bytes(source.read_bytes())
            expected = signoff.SOURCES[name]
            signoff.verify_reviewed_source(project, name, expected)
            (project / name).write_bytes(source.read_bytes() + b'\n')
            with self.assertRaisesRegex(BuildError, 'reviewed compiled source changed'):
                signoff.verify_reviewed_source(project, name, expected)

    def test_pvr_passthrough_requires_the_fitted_grant_to_region_cone(self):
        root = signoff.PVR_CONSOLE
        machine = signoff.PVR_MACHINE
        tail = 'BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y16_N0_I15_dff'
        alias = root + 'vram|word_address[22]~15xsyn_37_' + tail
        grant = machine + 'renderer.select_direct~DUPLICATE_' + tail
        dma = machine + 'system_cpu|dmac|state[2]~DUPLICATE'
        fitted_controls = (machine + 'system_cpu|dmac|channel[0]~DUPLICATE',
                           machine + 'renderer.frame|start_pending',
                           machine + 'c2dma|lmmode[1]~' + tail)
        region = signoff.PVR_MUX_REGION + 'bg_colors[2][23]'
        bus = signoff.BUS
        self.assertIsNotNone(signoff.PVR_MUX_ALIAS.fullmatch(alias))
        self.assertIsNotNone(signoff.PVR_MUX_ALIAS.fullmatch(machine + 'i2063~0_' + tail))
        self.assertIsNotNone(signoff.PVR_MUX_ALIAS.fullmatch(root + 'pvr_tables|reduce_nor_0~7_' + tail))
        self.assertIsNotNone(signoff.PVR_MUX_ALIAS.fullmatch(machine + 'i2063~0_R6_X70_Y17_N0_I16_dff'))
        self.assertIsNotNone(signoff.PVR_MUX_ALIAS.fullmatch(machine + 'pvr_mem_address[26]~0_C4_X75_Y17_N0_I8_dff'))
        self.assertIsNone(signoff.PVR_MUX_ALIAS.fullmatch(root + 'vram|system_owner~0_' + tail))
        same_bit = root + 'vram|word_address[22]~xsyn_' + tail
        self.assertTrue(signoff.pvr_mux_peer(alias, same_bit, '-from'))
        self.assertFalse(signoff.pvr_mux_peer(alias, same_bit, '-to'))
        self.assertFalse(signoff.pvr_mux_peer(alias, same_bit.replace('[22]', '[21]'), '-from'))
        self.assertTrue(signoff.pvr_mux_peer(alias, machine + 'pvr_bus|mem_rdata[11]', '-from'))
        self.assertFalse(signoff.pvr_mux_peer(alias, machine + 'pvr_bus|mem_rdata[11]', '-to'))
        self.assertTrue(signoff.pvr_mux_peer(alias, machine + 'pvr_bus|owner.PIO', '-to'))
        cones = f'{alias}\t-to\t{grant}\n{alias}\t-from\t{region}\n'
        rows = [row for corner in sorted(MODELS) for kind in ('setup', 'hold') for row in (
            (corner, alias, '-to', kind, dma, alias, '0.21', bus, bus),
            (corner, alias, '-from', kind, alias, region, '0.19', bus, bus),
        )]
        paths = ''.join('\t'.join(row) + '\n' for row in rows)
        with tempfile.TemporaryDirectory() as temp:
            reports = Path(temp)
            cone_file = reports / 'pvr-mux-cones.tsv'
            path_file = reports / 'pvr-tension.tsv'
            cone_file.write_text(cones)
            signoff.verify_pvr_mux_cones(reports, [alias])
            path_file.write_text(paths)
            self.assertEqual(signoff.verify_pvr_tension(reports, [alias]), {alias: '0.19'})
            for peer in fitted_controls:
                path_file.write_text(paths.replace(dma, peer, 1))
                self.assertEqual(signoff.verify_pvr_tension(reports, [alias]), {alias: '0.19'})
                self.assertFalse(signoff.pvr_mux_peer(alias, peer, '-from'))
            for invalid in ('', cones.splitlines()[1], cones.replace(grant, dma),
                            cones.replace(grant, fitted_controls[0]),
                            cones.replace(region, machine + 'renderer.frame|decoder|ready')):
                cone_file.write_text(invalid)
                with self.assertRaisesRegex(BuildError, 'PVR (mux cone|grant or region connection)'):
                    signoff.verify_pvr_mux_cones(reports, [alias])
            for invalid in (paths.replace(dma, machine + 'g1|rom_status[0]', 1),
                            paths.replace(dma, fitted_controls[0].replace('channel[0]', 'channel[1]'), 1),
                            paths.replace(dma, fitted_controls[2].replace('lmmode[1]', 'destination[1]'), 1),
                            paths.replace(region, machine + 'renderer.frame|decoder|ready', 1),
                            paths.replace(bus, signoff.CPU, 1),
                            paths.replace('\t0.19\t', '\t-0.01\t', 1)):
                path_file.write_text(invalid)
                with self.assertRaises(BuildError):
                    signoff.verify_pvr_tension(reports, [alias])

    def test_pvr_transfer_checks_related_issue_clock_and_narrow_peers(self):
        cpu = signoff.CPU
        bus = signoff.BUS
        root = signoff.PVR_CONSOLE
        machine = signoff.PVR_MACHINE
        capture = machine + 'c2dma|state.TRANSFER'
        issue = machine + 'system_cpu|cpu|mem_addr[29]~LRTM'
        done = root + 'vram|state.DONE'
        trace = root + 'gdrom|aica_trace|samples_rtl_0|auto_generated|altera_syncram_impl1|ram_block2a121~reg0'
        boot = root + 'boot_loader|running'
        address = machine + 'pvr_dma|pvr_current[12]~DUPLICATE_C4_X77_Y14_N0_I16_dff'
        targets = [capture, done, address]
        self.assertIsNotNone(signoff.PVR_TRANSFER.fullmatch(capture))
        self.assertIsNotNone(signoff.PVR_TRANSFER.fullmatch(done))
        retimed = machine + 'c2dma|i539~0_BLOCK_INPUT_MUX_PASSTHROUGH_X79_Y21_N0_I0_dff'
        clear = machine + 'c2dma|destination[17]~DUPLICATESCLR_dff'
        reset_peer = signoff.GUEST + 'controller_sync[1]~DUPLICATE'
        self.assertIsNotNone(signoff.PVR_TRANSFER.fullmatch(retimed))
        self.assertTrue(signoff.pvr_transfer_peer(retimed, trace, '-from'))
        self.assertFalse(signoff.pvr_transfer_peer(retimed, trace, '-to'))
        self.assertTrue(signoff.pvr_transfer_peer(clear, reset_peer, '-to'))
        self.assertTrue(signoff.pvr_transfer_peer(machine + 'c2dma|lmmode[0]', reset_peer, '-to'))
        self.assertFalse(signoff.pvr_transfer_peer(retimed, reset_peer, '-from'))
        self.assertFalse(signoff.pvr_transfer_peer(retimed, signoff.GUEST + 'loader_reset', '-to'))
        pio = machine + 'pvr_bus|pio_write'
        self.assertTrue(signoff.pvr_transfer_peer(pio, signoff.CAL_READY, '-to'))
        self.assertFalse(signoff.pvr_transfer_peer(pio, signoff.CAL_READY, '-from'))
        self.assertFalse(signoff.pvr_transfer_peer(pio, signoff.CAL_META, '-to'))
        self.assertTrue(signoff.pvr_transfer_peer(pio, boot, '-to'))
        self.assertFalse(signoff.pvr_transfer_peer(pio, boot, '-from'))
        self.assertFalse(signoff.pvr_transfer_peer(machine + 'pvr_bus|pending', boot, '-to'))
        live = root + 'gdrom|aica_trace|live_sample'
        snoop = machine + 'renderer.snoop_armed'
        direct = machine + 'renderer.select_direct~DUPLICATE_C4_X71_Y15_N0_I4_dff'
        self.assertTrue(signoff.pvr_local_peer(direct, live + '[112]', '-from'))
        self.assertTrue(signoff.pvr_transfer_peer(snoop, live + '[112]', '-from'))
        self.assertTrue(signoff.pvr_transfer_peer(done, live + '[106]', '-from'))
        self.assertFalse(signoff.pvr_local_peer(direct, live + '[112]', '-to'))
        self.assertFalse(signoff.pvr_transfer_peer(snoop, live + '[106]', '-from'))
        self.assertFalse(signoff.pvr_transfer_peer(done, live + '[112]', '-from'))
        self.assertFalse(signoff.pvr_transfer_peer(done, signoff.CAL_READY, '-to'))
        self.assertTrue(signoff.pvr_local_peer(machine + 'pvr_mem_address[6]', root + 'vram|row_group[19]', '-from'))
        self.assertFalse(signoff.pvr_local_peer(machine + 'pvr_mem_address[6]', root + 'vram|system_owner', '-from'))
        self.assertIsNone(signoff.PVR_TRANSFER.fullmatch(root + 'vram|system_owner'))
        self.assertIsNone(signoff.PVR_TRANSFER.fullmatch(machine + 'channel0_owner.G2_DEVICE'))
        rows = []
        for corner in sorted(MODELS):
            for kind in ('setup', 'hold'):
                rows.extend((
                    (corner, capture, '-from', kind, capture, machine + 'c2dma|busy', '0.20', bus, bus),
                    (corner, capture, '-to', kind, issue, capture, '0.15', cpu, bus),
                    (corner, done, '-from', kind, done, trace, '0.29', bus, bus),
                    (corner, done, '-to', kind, machine + 'addr[26]', done, '0.31', bus, bus),
                    (corner, address, '-from', kind, address, machine + 'renderer.select_writer', '0.40', bus, bus),
                    (corner, address, '-to', kind, boot, address, '0.90', bus, bus),
                ))
        with tempfile.TemporaryDirectory() as temp:
            reports = Path(temp)
            path = reports / 'pvr-tension.tsv'
            data = ''.join('\t'.join(row) + '\n' for row in rows)
            path.write_text(data)
            self.assertEqual(signoff.verify_pvr_tension(reports, targets),
                             {capture: '0.15', done: '0.29', address: '0.40'})
            for invalid in (
                data.replace(issue, machine + 'system_cpu|cpu|mem_wdata[29]~LRTM', 1),
                data.replace(issue, machine + 'system_cpu|cpu|mem_addr[29]~UNKNOWN', 1),
                data.replace(cpu, signoff.REF, 1),
                data.replace(trace, root + 'gdrom|cpu_addr[19]', 1),
                data.replace(boot, root + 'boot_loader|done', 1),
                data.replace('\t0.15\t', '\t-0.15\t', 1),
                '\n'.join(data.splitlines()[1:]) + '\n',
            ):
                path.write_text(invalid)
                with self.assertRaises(BuildError):
                    signoff.verify_pvr_tension(reports, targets)

    def test_exact_fitted_pin_and_bridge_checks_serialize(self):
        dq = [f'DRAM_DQ[{i}]' for i in range(16)]
        outputs = dq + [f'DRAM_ADDR[{i}]' for i in range(11)] + [
            'DRAM_BA[0]', 'DRAM_BA[1]', 'DRAM_CS_n[0]', 'DRAM_CS_n[1]', 'DRAM_CKE',
            'DRAM_RAS_n', 'DRAM_CAS_n', 'DRAM_WE_n', 'DRAM_LDQM', 'DRAM_UDQM',
        ]
        phy = signoff.GUEST + 'wave_phy|'
        bridge = signoff.SDRAM_BRIDGE
        rows = []
        for model in sorted(MODELS):
            for kind in ('setup', 'hold'):
                for pin in dq:
                    rows.append((model, 'sdram_input', kind, pin, phy + 'data', '1.000', 'DRAM_CLK', signoff.REF))
                for pin in outputs:
                    rows.append((model, 'sdram_output', kind, phy + 'data', pin, '1.000', signoff.REF, 'DRAM_CLK'))
                rows.append((model, 'sdram_request', kind, bridge + 'saved', bridge + 'active',
                             '1.000', signoff.BUS, signoff.REF))
                rows.append((model, 'sdram_reply', kind, bridge + 'reply', bridge + 'rdata',
                             '0.002', signoff.REF, signoff.BUS))
        with tempfile.TemporaryDirectory() as temp:
            reports = Path(temp)
            path = reports / signoff.SDRAM_REPORT
            data = ''.join('\t'.join(row) + '\n' for row in rows)
            path.write_text(data)
            receipt = json.loads(json.dumps(signoff.sdram_timing(reports)))
            self.assertEqual(len(receipt), 8)
            self.assertEqual(receipt['sdram_reply_hold'], '0.002')
            self.assertEqual(receipt['sdram_output_setup'], '1.000')
            for invalid in (data.replace('\t0.002\t', '\t-0.002\t', 1),
                            '\n'.join(data.splitlines()[1:]) + '\n'):
                path.write_text(invalid)
                with self.assertRaises(BuildError):
                    signoff.sdram_timing(reports)
