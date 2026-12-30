"""Verify Dreamcast source bindings and wave RAM timing signoff."""
import hashlib
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import build, signoff
from boards.de25nano.scanout.video_outputs import MODELS
from scripts.fes_build_common import BuildError
from dreamcast_historical_sources import fitted_source


PRE_PACKED_WRAPPER = "2871bfb008a99a774c7e9747f2090e699bc3b5cf"


class DreamcastSdramSignoffTests(unittest.TestCase):
    def test_fitted_row_snoop_and_owner_connections_need_complete_evidence(self):
        m, c, bus = signoff.PVR_MACHINE, signoff.PVR_CONSOLE, signoff.BUS
        dma = m + 'c2dma|destination[11]~BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y16_N0_I76_dff'
        writer = m + 'renderer.framebuffer|write_address[11]~BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y16_N0_I9_dff'
        mux = m + 'i2063~0_R6_X70_Y18_N0_I4_dff'
        snoop, row, owner = m + 'renderer.snoop_armed', c + 'vram|row_group[11]', c + 'vram|vram_owner'
        reset = signoff.GUEST + 'fabric_reset|sync_regs[1]'
        pairs = [(dma, row), (writer, row), (mux, snoop), (reset, owner)]
        targets = [dma, writer, mux, owner]
        grants = {m + 'renderer.select_' + client for client in ('direct', 'port', 'writer', 'texture', 'scene')}
        links = {(dma, '-from', row), (writer, '-from', row), (mux, '-from', snoop), (owner, '-to', reset)}
        cones = {(source, 'OUT', sink) for source, sink in pairs} | {(sink, 'IN', source) for source, sink in pairs}
        cones.update((mux, 'IN', g) for g in grants)
        cones.update((row, 'IN', g) for g in grants)
        cones.update({(row, 'OUT', c + 'vram|captured_address[12]'), (mux, 'OUT', m + 'renderer.frame|regions|state[3]'),
                      (reset, 'IN', signoff.GUEST + 'fabric_reset|sync_regs[0]'),
                      (owner, 'OUT', m + 'renderer.frame|regions|word_ptr[2]')})
        timing = [(corner, kind, source, sink, '0.18', bus, bus) for source, sink in pairs
                  for corner in sorted(MODELS) for kind in ('setup', 'hold')]
        with tempfile.TemporaryDirectory() as directory:
            reports = Path(directory)
            def check(paths=timing, neighbors=cones, nominated=targets):
                for name, rows in [('pvr-connection-timing.tsv', paths), ('pvr-connection-cones.tsv', neighbors)]:
                    (reports / name).write_text(''.join('\t'.join(r) + '\n' for r in rows))
                links, trace, copy = signoff.verify_fitted_connections(reports, nominated, {mux: grants})
                self.assertFalse(trace)
                self.assertFalse(copy)
                return links
            self.assertEqual(check(), links)
            for paths in (timing[:-1], timing + timing[:1],
                          [(*timing[0][:4], '-0.001', bus, bus), *timing[1:]],
                          [(*timing[0][:5], signoff.CPU, bus), *timing[1:]],
                          [(timing[0][0], 'setup', row, dma, '0.2', bus, bus), *timing[1:]],
                          [(timing[0][0], 'setup', dma, row.replace('[11]', '[12]'), '0.2', bus, bus), *timing[1:]]):
                with self.subTest(paths=paths[0]), self.assertRaises(BuildError):
                    check(paths=paths)
            for missing in [(dma, 'OUT', row), (snoop, 'IN', mux), (mux, 'IN', m + 'renderer.select_texture'),
                            (row, 'IN', m + 'renderer.select_writer'), (reset, 'IN', signoff.GUEST + 'fabric_reset|sync_regs[0]'),
                            (owner, 'OUT', m + 'renderer.frame|regions|word_ptr[2]')]:
                with self.subTest(missing=missing), self.assertRaises(BuildError):
                    check(neighbors=cones-{missing})
            with self.assertRaises(BuildError):
                check(nominated=targets[1:])
            self.assertEqual(check(paths=[], neighbors=[], nominated=[]), set())

            # The independent pair matrix cannot stand in for normal point-wide
            # timing, and the exact connection must be a worst peer at least once.
            rows = []
            for target, direction, peer in sorted(links):
                for model in sorted(MODELS):
                    for side in ('-from', '-to'):
                        other = (peer if direction == side else
                                 (m + 'renderer.select_writer' if target == mux else
                                  c + 'vram|state.DONE' if target == owner else m + 'pvr_bus|owner.DMA'))
                        a, b = (target, other) if side == '-from' else (other, target)
                        for kind in ('setup', 'hold'):
                            rows.append('\t'.join((model, target, side, kind, a, b, '0.09', bus, bus)) + '\n')
            path = reports / 'pvr-tension.tsv'
            path.write_text(''.join(rows))
            self.assertEqual(signoff.verify_pvr_tension(reports, targets, {mux: grants}, connections=links),
                             dict.fromkeys(targets, '0.09'))
            with self.assertRaises(BuildError):
                signoff.verify_pvr_tension(reports, targets, {mux: grants})
            path.write_text(''.join(rows[1:]))
            with self.assertRaises(BuildError):
                signoff.verify_pvr_tension(reports, targets, {mux: grants}, connections=links)
            path.write_text(''.join(rows).replace(snoop, m + 'renderer.frame|regions|state[3]'))
            with self.assertRaisesRegex(BuildError, 'no matching worst-path'):
                signoff.verify_pvr_tension(reports, targets, {mux: grants}, connections=links)


    def test_channel0_owner_copy_matches_the_entire_original_input_cone(self):
        m = signoff.PVR_MACHINE
        owner = m + 'channel0_owner.PVR_DEVICE'
        copy = owner + '~DUPLICATE'
        inputs = {owner, copy, m + 'pvr_dma|state.REQUEST~DUPLICATE',
                  m + 'system_cpu|cpu|mem_addr[3]~DUPLICATE', m + 'system_cpu|dmac|state[0]'}
        neighbors = {(owner, 'IN'): inputs, (copy, 'IN'): inputs,
                     (owner, 'OUT'): {owner, copy}, (copy, 'OUT'): {m + 'pvr_dma|state.TRANSFER'}}
        self.assertTrue(signoff.verify_channel_owner(neighbors, [copy]))
        self.assertFalse(signoff.verify_channel_owner({}, []))
        for groups in (
            {(copy, 'IN'): inputs - {m + 'system_cpu|dmac|state[0]'}},
            {(owner, 'IN'): {owner,copy}, (copy, 'IN'): {owner,copy}},
            {(owner, 'OUT'): {owner,copy,m + 'other'}},
            {(copy, 'OUT'): {owner}},
        ):
            with self.subTest(groups=groups), self.assertRaises(BuildError):
                signoff.verify_channel_owner(neighbors | groups, [copy])

    def test_synchronized_trace_guards_have_exact_register_chains(self):
        cal, ctl = signoff.CAL_META, signoff.GUEST + 'controller_sync[0]'
        c1 = signoff.GUEST + 'controller_sync[1]'
        clock = signoff.GUEST + 'fabric_pll|machine_pll|tennm_ph2_iopll~c1cntr_reg'
        reset = signoff.GUEST + 'fabric_reset|sync_regs[1]'
        vendor = signoff.ARCH + 'lock_sync_inst|'
        d0, d1 = vendor + 'dreg[0]', vendor + 'dreg[1]'
        rows = {(cal, 'OUT'): {signoff.CAL_READY},
                (cal, 'IN'): {reset, clock, signoff.CAL + 'calibrated'},
                (signoff.CAL_READY, 'IN'): {cal, reset, clock},
                (ctl, 'IN'): {clock, reset, d1}, (ctl, 'OUT'): {c1, c1 + '~DUPLICATE'},
                (c1, 'IN'): {clock, reset, ctl}, (c1 + '~DUPLICATE', 'IN'): {clock, reset, ctl},
                (d0, 'IN'): {clock, reset, vendor + 'din_s1'}, (d0, 'OUT'): {d1},
                (d1, 'IN'): {clock, reset, d0}}
        signoff.verify_trace_guard(rows, signoff.CAL_READY)
        signoff.verify_trace_guard(rows, c1 + '~DUPLICATE')
        for guard, corrupt in [(signoff.CAL_READY, {(cal, 'OUT'): {signoff.CAL_READY, 'extra'}}),
                               (c1 + '~DUPLICATE', {(c1, 'IN'): {ctl, clock}}),
                               (c1 + '~DUPLICATE', {(ctl, 'IN'): {clock, reset, vendor + 'din_s1'}}),
                               (c1 + '~DUPLICATE', {(d0, 'OUT'): {d1, ctl}})]:
            with self.assertRaises(BuildError):
                signoff.verify_trace_guard(rows | corrupt, guard)

    def test_single_controller_trace_requires_timed_guards_and_the_matching_capture(self):
        s = signoff
        clk, rst, bus = s.HOLLY_CLOCK_NODE, s.FABRIC_RELEASE, s.BUS
        emif_input, d0, d1 = s.EMIF_LOCK + 'din_s1', s.EMIF_META, s.EMIF_READY
        c0, c1, cal0, cal1 = s.CONTROLLER_META, s.CONTROLLER_READY, s.CAL_META, s.CAL_READY
        config = s.PVR_MACHINE + 'pvr_config|'
        slot = config + 'write_slot[4]'
        scope = s.TRACE_SCOPE
        sinks = [(c1, 'fb_sof1', 0), (c1, 'ta_region', 0), (c1, 'ta_region', 18)]
        trace = {(source, f'{scope}{name}[{bit}]') for source, name, bit in sinks}
        stages = {(emif_input, d0), (d0, d1), (d1, c0), (rst, c0), (c0, c1), (cal0, cal1)}
        inputs = {emif_input: {clk, rst}, d0: {clk, rst, emif_input}, d1: {clk, rst, d0},
                  c0: {clk, rst, d1}, c1: {clk, rst, c0}, cal0: {clk, rst, s.CAL + 'calibrated'},
                  cal1: {clk, rst, cal0}}
        edges = {(node, 'IN', peer) for node, peers in inputs.items() for peer in peers}
        edges.update((source, 'OUT', sink) for source, sink in stages | trace)
        for source, name, bit in sinks:
            register = f'{scope}{name}[{bit}]'
            dest = s.TRACE_SNAPSHOT_BUSES[scope + name][0]
            peers = {clk, rst, cal1, c1, s.PVR_CONSOLE + 'boot_loader|running', slot,
                     config + 'write_slot[6]', config + 'render_pending', config + 'write_pending'}
            peers.add(f'{config}write_data[{bit}]')
            edges.update((register, 'IN', peer) for peer in peers)
            edges.add((register, 'OUT', f'{scope}{dest}[{bit}]'))
        timing = [(corner, kind, src, dst, '0.10', bus, bus) for src, dst in sorted(stages | trace)
                  for corner in sorted(MODELS) for kind in ('setup', 'hold')]
        buses = list(s.TRACE_SNAPSHOT_BUSES)
        with tempfile.TemporaryDirectory() as directory:
            reports = Path(directory)

            def check(rows=timing, cones=edges):
                for filename, data in [('pvr-connection-timing.tsv', rows), ('pvr-connection-cones.tsv', cones)]:
                    (reports / filename).write_text(''.join('\t'.join(row) + '\n' for row in data))
                return s.verify_fitted_connections(reports, [], {}, buses)

            self.assertEqual(check(), (set(), trace, False))
            # The primary capture can be critical with a replica on the same
            # first stage. Prove both full input cones and time both paths.
            copy = s.CONTROLLER_COPY
            copy_rows = [(corner, kind, c0, copy, '0.10', bus, bus)
                         for corner in MODELS for kind in ('setup', 'hold')]
            with_copy = edges | {(c0, 'OUT', copy), (rst, 'OUT', copy)} | {(copy, 'IN', peer) for peer in (c0, clk, rst)}
            self.assertEqual(check(timing + copy_rows, with_copy), (set(), trace, False))
            for rows, cones in [(timing, edges | {(rst, 'OUT', copy)}),
                                (timing + copy_rows[:-1], with_copy),
                                (timing + copy_rows, with_copy - {(copy, 'IN', rst)}),
                                (timing + copy_rows, with_copy | {(copy, 'IN', cal1)}),
                                (timing + copy_rows, with_copy | {(c0, 'OUT', copy + '2')}),
                                (timing + copy_rows, with_copy - {(c0, 'OUT', copy)})]:
                with self.assertRaises(BuildError):
                    check(rows, cones)
            for removed in [(scope + 'ta_region[18]', 'IN', config + 'write_data[18]'),
                            (scope + 'fb_sof1[0]', 'IN', config + 'render_pending'),
                            (scope + 'fb_sof1[0]', 'IN', slot),
                            (c1, 'OUT', scope + 'fb_sof1[0]')]:
                with self.subTest(removed=removed), self.assertRaises(BuildError):
                    check(cones=edges - {removed})
            for extra in [(c0, 'OUT', s.CONTROLLER_COPY), (emif_input, 'IN', 'unreviewed'),
                          (cal0, 'OUT', c1), (scope + 'ta_region[18]', 'OUT', scope + 'fb_sof1[0]')]:
                with self.subTest(extra=extra), self.assertRaises(BuildError):
                    check(cones=edges | {extra})
            for source, sink in stages:
                with self.subTest(missing=(source, sink)), self.assertRaises(BuildError):
                    check(rows=[row for row in timing if row[2:4] != (source, sink)])
            for bad in (timing[:-1], [(*timing[0][:4], '-0.001', bus, bus), *timing[1:]],
                        [(*timing[0][:-1], s.CPU), *timing[1:]],
                        [(*timing[0][:2], slot, scope + 'fb_sof1[0]', *timing[0][4:]), *timing[1:]]):
                with self.assertRaises(BuildError):
                    check(rows=bad)

            sink, pending = scope + 'ta_region[18]', config + 'render_pending'
            replica = s.RENDER_PENDING_COPY
            copied_edges = edges - {(sink, 'IN', pending)}
            copied_edges |= {(sink, 'IN', replica), (replica, 'OUT', sink), (cal1, 'OUT', sink)}
            copied_edges.update((reg, 'IN', peer) for reg in (replica, pending) for peer in (clk, rst, slot))
            new_rows = [(corner, kind, src, sink, '0.10', bus, bus) for src in (cal1, replica)
                        for corner in MODELS for kind in ('setup', 'hold')]
            def input_digest(node):
                names = sorted(peer for reg, side, peer in copied_edges if (reg, side) == (node, 'IN'))
                return hashlib.sha256(('\n'.join(names) + '\n').encode()).hexdigest()

            with patch.dict(s.CAPTURE_INPUT_SHA256, {reg: input_digest(reg) for reg in (sink, replica)}):
                self.assertEqual(check(timing + new_rows, copied_edges)[1], trace | {(cal1, sink)})
                for rows, cones in [(timing + new_rows[:-1], copied_edges),
                                    (timing + new_rows, copied_edges - {(pending, 'IN', slot)}),
                                    (timing + new_rows, copied_edges | {(sink, 'IN', c0)}),
                                    (timing + new_rows, copied_edges | {(sink, 'OUT', 'different_readout')}),
                                    (timing + new_rows, copied_edges - {(replica, 'OUT', sink)})]:
                    with self.assertRaises(BuildError):
                        check(rows, cones)

    def test_pvr_valid_trace_matches_its_complete_input_cone_and_single_host_bit(self):
        s = signoff
        src, dst = s.PVR_TRANSFER_STATE, s.AICA_PVR_VALID
        load = s.TRACE_SCOPE + 'host_readdata[16]'
        rows = [(corner, kind, src, dst, '0.10', s.BUS, s.BUS)
                for corner in MODELS for kind in ('setup', 'hold')]
        cones = [(src, 'OUT', dst), (dst, 'IN', src), (dst, 'OUT', load)]
        digest = hashlib.sha256((src + '\n').encode()).hexdigest()
        with tempfile.TemporaryDirectory() as directory, patch.dict(s.CAPTURE_INPUT_SHA256, {dst: digest}):
            reports = Path(directory)
            def check(paths, edges):
                for name, data in [('pvr-connection-timing.tsv', paths), ('pvr-connection-cones.tsv', edges)]:
                    (reports / name).write_text(''.join('\t'.join(row) + '\n' for row in data))
                return s.verify_fitted_connections(reports, [src], {})

            self.assertEqual(check(rows, cones)[0], {(src, '-from', dst)})
            for paths, edges in [(rows[:-1], cones), (rows, cones + [(dst, 'IN', 'other')]),
                                 (rows, cones + [(dst, 'OUT', 'other')]), (rows, cones[1:])]:
                with self.assertRaises(BuildError):
                    check(paths, edges)

    def test_a620_read_valid_diagnostic_needs_exact_wet_pair_and_complete_cone(self):
        s = signoff
        src, dst = s.VRAM_DONE, s.AICA_SYSTEM_RVALID
        fifo = s.GDROM_CDC + 'cmd_fifo|my_altera_avalon_dc_fifo_cmd_fifo|'
        roots = {
            src, s.PVR_CONSOLE + 'vram|stream_taken', s.PVR_CONSOLE + 'vram|single_rvalid',
            s.FABRIC_RELEASE, s.HOLLY_CLOCK_NODE, s.GDROM_CDC + 'stop_cmd_r',
            s.CONTROLLER_READY + '~DUPLICATE_C4_X72_Y20_N0_I19_dff',
            fifo + 'out_valid',
            *(f'{fifo}out_payload[{i}]' for i in (1, 2, 3, 4, 6, 7, 8, 9, 10, 11, 12, 37, 43, 44, 45)),
            *(f'{fifo}out_payload[{i}]~DUPLICATE' for i in (5, 38, 42, 44)),
        }
        paths = [(corner, kind, src, dst, '0.315', s.BUS, s.BUS)
                 for corner in MODELS for kind in ('setup', 'hold')]
        edges = [(src, 'OUT', dst), (dst, 'OUT', s.AICA_SYSTEM_RVALID_HOST)]
        edges += [(dst, 'IN', root) for root in sorted(roots)]
        with tempfile.TemporaryDirectory() as directory:
            reports = Path(directory)

            def verify(timing=paths, cone=edges, *, wet=True):
                for name, rows in (('pvr-connection-timing.tsv', timing), ('pvr-connection-cones.tsv', cone)):
                    (reports / name).write_text(''.join('\t'.join(row) + '\n' for row in rows))
                return s.verify_fitted_connections(reports, [src], {}, wet=wet)

            self.assertEqual(len(roots), 27)
            self.assertEqual(verify()[0], {(src, '-from', dst)})
            with self.assertRaises(BuildError):
                verify(wet=False)
            with self.assertRaises(BuildError):
                verify(timing=paths[:-1])
            with self.assertRaises(BuildError):
                verify(timing=[(*paths[0][:4], '-0.001', *paths[0][5:]), *paths[1:]])
            with self.assertRaises(BuildError):
                verify(timing=[(*paths[0][:-1], s.CPU), *paths[1:]])
            for cone in (edges[1:], [edges[0], *edges[2:]],
                         edges + [(dst, 'OUT', s.TRACE_SCOPE + 'host_readdata[10]')],
                         edges + [(dst, 'IN', s.PVR_CONSOLE + 'vram|system_owner')],
                         [row for row in edges if row[2] != fifo + 'out_payload[44]~DUPLICATE']):
                with self.subTest(cone=cone), self.assertRaises(BuildError):
                    verify(cone=cone)

            # Bit 106 retains the original local-ready rule. Bit 107 does
            # not gain that broad name admission or a dry nomination.
            self.assertTrue(s.pvr_live_trace_peer(src, dst.replace('[107]', '[106]')))
            self.assertFalse(s.pvr_live_trace_peer(src, dst))
            dry = s.signoff_command('sta', 'project', reports, [src], [])
            wet = s.signoff_command('sta', 'project', reports, [src], [], wet=True)
            self.assertNotIn(dst, dry)
            self.assertIn(dst, wet)

    def test_only_exact_diagnostic_snapshots_are_pipelining_advisories(self):
        names = list(signoff.TRACE_SNAPSHOT_BUSES)
        rule = 'FLP-40006 - Pipelining Registers That Might Be Recoverable'
        drc = (f'; {rule} ; Low ; {len(names)} ; 0 ; resource-usage ;\n'
               f'\nStatus: FAIL\n; {rule} ;\n'
               '; Bus Name ; Recommended Pipelining Stage Adjustment ; Minimum Average Slack of One Bit Across Bus ; Bus Width ; Waived ;\n' +
               ''.join(f'; {name} ; -1 ; 8.9 ; {signoff.TRACE_SNAPSHOT_BUSES[name][1]} ; ;\n' for name in names))
        self.assertEqual([r[0] for r in signoff.trace_snapshot_rows(drc)], names)
        self.assertEqual(signoff.trace_snapshot_rows(f'; {rule} ; Low ; 0 ; 0 ; resource-usage ;\n'), [])
        for invalid in (
            drc.replace(names[0], names[1]),
            drc.replace(names[0], names[0].replace('gdrom|', 'machine|')),
            drc.replace('25 ;', '24 ;', 1),
            drc.replace('-1 ;', '-2 ;', 1),
            drc.replace('8.9 ;', '-0.1 ;', 1),
            drc.replace(f'{len(names)} ; 0 ; resource', f'{len(names)} ; 1 ; resource'),
            drc.replace('Bus Width', 'Different Width'),
            drc.replace(names[0], signoff.TRACE_SCOPE + 'started').replace('25 ;', '32 ;', 1),
            drc.replace(names[0], signoff.TRACE_SCOPE + 'raster_start').replace('25 ;', '32 ;', 1),
        ):
            with self.assertRaises(BuildError):
                signoff.trace_snapshot_rows(invalid)

    def test_trace_bus_bits_only_feed_matching_snapshots_and_meet_timing(self):
        names = list(signoff.TRACE_SNAPSHOT_BUSES)
        source = signoff.PVR_MACHINE + 'pvr_config|write_data[13]'
        pending = signoff.TRACE_SCOPE + 'fb_pending_sof'
        bus_clk = signoff.BUS
        physical = ''.join(f'register\t{bus}\t{bus}[{i}]\t{bus}[{i}]\n'
                           f'load\t{bus}\t{bus}[{i}]\t{signoff.TRACE_SCOPE}{destination}[{i}]\n'
                           for bus, (destination, width) in signoff.TRACE_SNAPSHOT_BUSES.items() for i in range(width))

        def ingress(kind):
            return source if kind == 'hold' else signoff.RELEASES['fabric'][0]

        sta = ''.join(f'{corner}\t{bus}\t-from\t{kind}\t{bus}[0]\t{signoff.TRACE_SCOPE}{destination}[0]\t0.19\t{bus_clk}\t{bus_clk}\n'
                      f'{corner}\t{bus}\t-to\t{kind}\t{ingress(kind)}\t{bus}[13]\t0.98\t{bus_clk}\t{bus_clk}\n'
                      for bus, (destination, _) in signoff.TRACE_SNAPSHOT_BUSES.items()
                      for corner in sorted(MODELS) for kind in ('setup', 'hold'))
        with tempfile.TemporaryDirectory() as temp:
            reports = Path(temp)
            topology = reports / 'trace-snapshot-loads.tsv'
            timing = reports / 'trace-snapshot-timing.tsv'
            topology.write_text(physical)
            timing.write_text(sta)
            self.assertEqual(signoff.verify_trace_snapshot_buses(reports, names),
                             {bus: {'setup': '0.19', 'hold': '0.19'} for bus in names})
            for wrong in ('\n'.join(physical.splitlines()[1:]) + '\n',
                          physical.replace(pending + '[0]', pending + '[25]', 1),
                          physical + f'load\t{names[0]}\t{names[0]}[0]\t{signoff.PVR_MACHINE}owner\n'):
                topology.write_text(wrong)
                with self.assertRaises(BuildError):
                    signoff.verify_trace_snapshot_buses(reports, names)
            topology.write_text(physical)
            for wrong in ('\n'.join(sta.splitlines()[1:]) + '\n',
                          sta.replace('\t0.19\t', '\t-0.01\t', 1),
                          sta.replace(bus_clk, signoff.CPU, 1),
                          sta.replace(source, signoff.PVR_MACHINE + 'pvr_config|read_slot[0]', 1)):
                timing.write_text(wrong)
                with self.assertRaises(BuildError):
                    signoff.verify_trace_snapshot_buses(reports, names)
            timing.write_text('')
            with self.assertRaises(BuildError):
                signoff.verify_trace_snapshot_buses(reports, names)
            topology.write_text('')
            self.assertEqual(signoff.verify_trace_snapshot_buses(reports, []), {})

    def historical_wrapper(self, directory, **options):
        # Reproduce the admitted wrapper with its original generator and port
        # declarations. The current generator has additional ISP packing ports.
        source = build.HERE / "build.py"
        namespace = {"__file__": str(source), "__name__": "historical_dreamcast_build"}
        exec(compile(fitted_source(source, revision=PRE_PACKED_WRAPPER), str(source), "exec"), namespace)
        parse_ports = namespace["ports"]
        namespace["ports"] = lambda path, end=");": parse_ports(
            fitted_source(path, revision=PRE_PACKED_WRAPPER).decode(), end)
        namespace["prepare_system"](directory, **options)

    def check_framebuffer_row(self, project, compiled, expected):
        path = project / compiled
        rtl = path.read_text()
        self.assertNotIn('framebuffer_pixels', rtl)
        for port, width in (('framebuffer_read', ''), ('framebuffer_read_beat', '[1:0] '),
                            ('framebuffer_row_beat', '[127:0] ')):
            self.assertEqual(rtl.count(f'    wire {width}{port};'), 1)
            connection = f'.{port}({port})'
            # Both the machine and the AXI adapter must use the same net.
            self.assertEqual(rtl.count(connection), 2)
            for offset in (rtl.index(connection), rtl.rindex(connection)):
                with self.subTest(port=port, offset=offset):
                    path.write_text(rtl[:offset] + f'.{port}()' + rtl[offset + len(connection):])
                    with self.assertRaisesRegex(BuildError, 'reviewed compiled source changed'):
                        signoff.verify_reviewed_source(project, compiled, expected)
        path.write_text(rtl)
        signoff.verify_reviewed_source(project, compiled, expected)

    def test_managed_wrappers_keep_reviewed_trace_and_pcm_connections(self):
        compiled = 'dreamcast/fes_de25_dreamcast_system.sv'
        for gdrom, wip, aica, sdram in (
            (False, False, False, False),
            (True, False, False, False), (True, True, False, False),
            (True, False, True, False), (True, False, True, True),
            (True, True, True, False), (True, True, True, True),
        ):
            with self.subTest(gdrom=gdrom, wip=wip, aica=aica, sdram=sdram), tempfile.TemporaryDirectory() as temp:
                project = Path(temp)
                (project / 'dreamcast').mkdir()
                options = dict(rtc_power_on_seconds=build.GDROM_RTC if gdrom else 0,
                               board_loader=True, board_gdrom=gdrom, menu_controller=gdrom,
                               hps_boot=wip, native_aica=aica, aica_sdram=sdram)
                build.prepare_system(project / 'dreamcast', **options)
                rtl = (project / compiled).read_text()
                if aica:
                    self.assertIn('    fes_aica_boot aica (', rtl)
                    self.assertIn('.pcm_valid(unused_aica_pcm_valid)', rtl)
                self.assertEqual('.trace_ta(trace_ta)' in rtl, gdrom)
                for connection in (
                    '.read_line(texture_line)', '.texture_line(texture_line)',
                    '.pvr_region_line_available(memory_ready && !vram_fault)',
                    '.region_snoop(pvr_region_snoop)', '.pvr_region_snoop(pvr_region_snoop)',
                    '.region_snoop_line(pvr_region_snoop_line)', '.pvr_region_snoop_line(pvr_region_snoop_line)',
                ):
                    self.assertEqual(rtl.count(connection), 1, connection)
                expected = signoff.reviewed_sources(gdrom, gdrom, wip, native_aica=aica, aica_sdram=sdram)
                with self.assertRaisesRegex(BuildError, 'reviewed compiled source changed'):
                    signoff.verify_reviewed_source(project, compiled, expected[compiled])
                self.check_framebuffer_row(project, compiled, signoff.a.sha(project / compiled))
                self.historical_wrapper(project / 'dreamcast', **options)
                self.check_framebuffer_row(project, compiled, expected[compiled])

    def test_audio_profile_selection_is_exact(self):
        parameters = {'dreamcast_audio': signoff.audio.POLICY, 'core_id': 'fes.dreamcast',
                      'programming_profile': 'de25-linux-dreamcast-v1', 'hps_initialization': 'HPS FIRST',
                      'firmware_transport': 'de25-hps-boot-v1', 'gdrom_transport': 'de25-hps-readonly-v1',
                      'dreamcast_video': 'bank-b-rgb565-rgb888-xrgb8888-720p-v3',
                      'dreamcast_aica': 'fabric-arm-boot-board-sdram-v1'}
        record = {'recipe': signoff.RECIPE, 'parameters': parameters}
        self.assertTrue(signoff.record_audio(record))
        for key, value in parameters.items():
            with self.subTest(key=key):
                wrong = {**parameters, key: None}
                with self.assertRaisesRegex(BuildError, 'unknown managed Dreamcast audio'):
                    signoff.record_audio({**record, 'parameters': wrong})
        with self.assertRaises(BuildError):
            signoff.record_audio({**record, 'recipe': 'wrong.py'})
        self.assertFalse(signoff.record_audio({'parameters': {'core_id': 'fes.dreamcast'}}))
        with self.assertRaises(BuildError):
            signoff.reviewed_sources(True, False, True, native_aica=True, aica_sdram=True, aica_audio=True)

    def test_audio_preflight_seals_generated_and_captured_files(self):
        with tempfile.TemporaryDirectory() as temp:
            project = Path(temp)
            (project / 'dreamcast').mkdir()
            options = dict(rtc_power_on_seconds=build.GDROM_RTC, board_loader=True, board_gdrom=True,
                           menu_controller=True, hps_boot=True, native_aica=True, aica_sdram=True,
                           aica_audio=True)
            build.prepare_system(project / 'dreamcast', **options)
            generated = 'dreamcast/fes_de25_dreamcast_system.sv'
            self.assertIn(".MIX_AUDIO(1'b1)", (project / generated).read_text())
            with self.assertRaisesRegex(BuildError, 'reviewed compiled source changed'):
                signoff.verify_reviewed_source(project, generated, signoff.AICA_AUDIO_WRAPPERS[generated])
            self.check_framebuffer_row(project, generated, signoff.a.sha(project / generated))
            self.historical_wrapper(project / 'dreamcast', **options)
            self.check_framebuffer_row(project, generated, signoff.AICA_AUDIO_WRAPPERS[generated])
            captured = {}
            for name, path in signoff.AICA_AUDIO_INPUTS.items():
                data = name.encode()
                (project / name).write_bytes(data)
                captured[path] = hashlib.sha256(data).hexdigest()
            qsf = project / 'golden_top.qsf'
            top = 'set_global_assignment -name TOP_LEVEL_ENTITY golden_top\n'
            assignments = top + ''.join(f'set_global_assignment -name {kind} {name}\n'
                                        for name, kind in signoff.AICA_AUDIO_QSF.items())
            pin_rows = ''.join(f'set_location_assignment PIN_{pin} -to {port}\n'
                               f'set_instance_assignment -name IO_STANDARD "3.3-V LVCMOS" -to {port}\n'
                               for port, pin in signoff.audio.PINS.items())
            wet_area = {'optimization_technique': 'AREA'}
            base_qsf = assignments + pin_rows
            area_line = 'set_global_assignment -name OPTIMIZATION_TECHNIQUE AREA\n'
            for parameters, suffix, matches in (({}, '', True), (wet_area, area_line, True),
                                                (wet_area, '', False), ({}, area_line, False),
                                                (wet_area, area_line * 2, False),
                                                (wet_area, area_line.replace('AREA', 'SPEED'), False)):
                with self.subTest(parameters=parameters, suffix=suffix):
                    qsf.write_text(base_qsf + suffix)
                    if matches:
                        signoff.verify_audio_sources(project, captured, wet_parameters=parameters)
                    else:
                        with self.assertRaisesRegex(BuildError, 'synthesis technique differs'):
                            signoff.verify_audio_sources(project, captured, wet_parameters=parameters)
            qsf.write_text(base_qsf)
            # Other derived wrapper hashes are validated with real staged
            # files in the generator preflight. Use tiny bytes for tampering
            # controls instead of a whole project.
            content = lambda name: f'<ip>{name}</ip>'.encode()
            checked = set(signoff.AICA_AUDIO_WRAPPERS) | {
                'dreamcast/fes_holly_texture.sv', 'dreamcast/fes_holly_texture_cache.sv'}
            digests = {name: signoff.a.sha(project / name) if name == generated
                       else hashlib.sha256(content(name)).hexdigest() for name in checked}
            for name in checked - {generated}:
                (project / name).write_bytes(content(name))
            flags = dict(gdrom=True, live_video=True, wip=True, native_aica=True,
                         aica_sdram=True, aica_audio=True, source_inputs=captured)
            with patch.dict(signoff.AICA_AUDIO_WRAPPERS, digests):
                signoff.verify_project_sources(project, **flags)
                with self.assertRaises(BuildError):
                    signoff.verify_project_sources(project, **{**flags, 'source_inputs': {}})
                for name in checked | set(signoff.AICA_AUDIO_INPUTS):
                    with self.subTest(name=name):
                        path = project / name
                        original = path.read_bytes()
                        path.write_bytes(original + b' changed')
                        with self.assertRaisesRegex(BuildError, 'reviewed compiled source changed'):
                            signoff.verify_project_sources(project, **flags)
                        path.write_bytes(original)
                for change in (assignments.replace('dreamcast/av_pll.ip','elsewhere/av_pll.ip'),
                               assignments + 'set_global_assignment -name SDC_FILE extra/aica-audio-cdc.sdc\n',
                               assignments.replace('SDC_FILE','TEXT_FILE')):
                    qsf.write_text(change + pin_rows)
                    with self.assertRaisesRegex(BuildError, 'audio compiled assignment changed'):
                        signoff.verify_project_sources(project, **flags)
                for name, kind in (
                    ('golden_top.v', 'VERILOG_FILE'),
                    ('dreamcast/de25nano_dreamcast.sv', 'SYSTEMVERILOG_FILE'),
                    ('dreamcast/fes_de25_dreamcast_system.sv', 'SYSTEMVERILOG_FILE'),
                ):
                    expected = f'set_global_assignment -name {kind} {name}\n'
                    self.assertIn(expected, assignments)
                    redirect = f'set_global_assignment -name {kind} "elsewhere/{Path(name).name}"\n'
                    for mutation in (assignments.replace(expected, redirect), assignments + redirect,
                                     assignments + expected, assignments.replace(expected, '')):
                        with self.subTest(qsf_assignment=name, mutation=mutation):
                            qsf.write_text(mutation + pin_rows)
                            with self.assertRaisesRegex(BuildError, 'audio compiled assignment changed'):
                                signoff.verify_project_sources(project, **flags)
                for mutation in (assignments.replace(top, top.replace('golden_top', 'other_top')),
                                 assignments + top, assignments.replace(top, '')):
                    qsf.write_text(mutation + pin_rows)
                    with self.assertRaisesRegex(BuildError, 'audio top-level entity changed'):
                        signoff.verify_project_sources(project, **flags)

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
            self.assertEqual(signoff.verify_pvr_tension(reports, [target], writer_reset=None), {target: '0.012'})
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

    def test_writer_reset_only_admits_proved_direction_and_exact_fitted_targets(self):
        w = signoff.wet_pvr_reset
        targets = set(w.WRITER_TARGETS.values())
        peer = signoff.PVR_MACHINE + 'renderer.framebuffer|first_address[9]'
        b = signoff.BUS
        rows = []
        for corner in MODELS:
            for dest in targets:
                for kind in ('setup', 'hold'):
                    source = w.WRITER_SOURCE if kind == 'setup' else peer
                    rows.append((corner, dest, '-to', kind, source, dest, '0.184', b, b))
                    rows.append((corner, dest, '-from', kind, dest, peer, '0.300', b, b))
        selection = w.writer_selection(rows, wet=True)
        self.assertEqual(len(selection), 56)
        self.assertEqual(w.writer_selection(rows, wet=False), set())
        for raw in (rows[1:], rows + [rows[0]], [(*rows[0][:3], 'hold', *rows[0][4:]), *rows[1:]]):
            with self.assertRaises(ValueError):
                w.writer_selection(raw, wet=True)
        with tempfile.TemporaryDirectory() as temp:
            report = Path(temp) / 'pvr-tension.tsv'
            self.assertEqual(signoff.writer_reset_selection(report.parent, wet=False), set())
            report.write_text('')
            self.assertEqual(signoff.writer_reset_selection(report.parent, wet=True), set())
            data = ''.join('\t'.join(row) + '\n' for row in rows)
            report.write_text(data)
            self.assertEqual(signoff.writer_reset_selection(report.parent, wet=True), selection)
            with self.assertRaisesRegex(BuildError, 'leaves the Holly machine'):
                signoff.verify_pvr_tension(report.parent, targets, wet=True)
            self.assertEqual(signoff.verify_pvr_tension(report.parent, targets, wet=True, writer_reset=selection),
                             dict.fromkeys(targets, '0.184'))
            for damaged in (data.replace('\t0.184\t', '\t-0.184\t', 1), data.replace('\t' + b + '\t', '\tforeign\t', 1)):
                report.write_text(damaged)
                with self.assertRaises(BuildError):
                    signoff.verify_pvr_tension(report.parent, targets, wet=True, writer_reset=selection)

    def test_texture_source_still_matches_the_divider_review(self):
        source = (Path(__file__).resolve().parents[1] /
                  'cores/fes-common/rtl/holly/fes_holly_texture.sv')
        name = 'dreamcast/fes_holly_texture.sv'
        with tempfile.TemporaryDirectory() as temp:
            project = Path(temp)
            (project / name).parent.mkdir()
            (project / name).write_bytes(source.read_bytes())
            expected = signoff.SOURCES[name]
            with self.assertRaisesRegex(BuildError, 'reviewed compiled source changed'):
                signoff.verify_reviewed_source(project, name, expected)
            original = fitted_source(source, revision=PRE_PACKED_WRAPPER)
            (project / name).write_bytes(original)
            signoff.verify_reviewed_source(project, name, expected)
            (project / name).write_bytes(original + b'\n')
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

    def test_pvr_refill_and_c2_request_require_their_own_fitted_grants(self):
        root, machine, bus = signoff.PVR_CONSOLE, signoff.PVR_MACHINE, signoff.BUS
        suffix = '_X73_Y19_N0_I46_dff'
        alias = root + 'pvr_tables|reduce_nor_0~7_BLOCK_INPUT_MUX_PASSTHROUGH' + suffix
        vram = root + 'vram|word_address[22]~16xsyn_37_BLOCK_INPUT_MUX_PASSTHROUGH' + suffix
        refill = signoff.SAMPLER + 'cache|active_address[15]~R12_X55_Y14_N0_I2_dff'
        c2 = machine + 'c2dma|state.REQUEST~LRTM_2'
        region = signoff.PVR_MUX_REGION + 'state[3]'
        tex = machine + 'renderer.select_texture'
        pio = machine + 'renderer.select_port'
        self.assertIn('dreamcast/fes_holly_texture_cache.sv', signoff.SOURCES)
        rows = [row for corner in sorted(MODELS) for kind in ('setup', 'hold')
                for target, peer in ((alias, refill), (vram, c2)) for row in (
                    (corner, target, '-to', kind, peer, target, '0.07', bus, bus),
                    (corner, target, '-from', kind, target, region, '0.08', bus, bus),
                )]
        data = ''.join('\t'.join(row) + '\n' for row in rows)
        with tempfile.TemporaryDirectory() as temp:
            reports = Path(temp)
            timing = reports / 'pvr-tension.tsv'
            timing.write_text(data)
            cones = reports / 'pvr-mux-cones.tsv'
            endpoints = [alias, vram]
            cones.write_text(f'{alias}\t-to\t{tex}\n{alias}\t-from\t{region}\n'
                             f'{vram}\t-to\t{pio}\n{vram}\t-from\t{region}\n')
            grants = signoff.verify_pvr_mux_cones(reports, endpoints)
            self.assertEqual(signoff.verify_pvr_tension(reports, endpoints, grants), {alias: '0.07', vram: '0.07'})
            for wrong in ({}, {alias: {pio}, vram: {tex}}):
                with self.assertRaisesRegex(BuildError, 'PVR mux path leaves'):
                    signoff.verify_pvr_tension(reports, endpoints, wrong)
            for wrong in (data.replace(refill, refill.replace('[15]', '[4]'), 1),
                          data.replace(c2, c2.replace('REQUEST', 'TRANSFER'), 1),
                          data.replace(f'\t{bus}\t{bus}', f'\t{signoff.REF}\t{bus}', 1),
                          data.replace('\t0.07\t', '\t-0.01\t', 1), '\n'.join(data.splitlines()[1:]) + '\n'):
                timing.write_text(wrong)
                with self.assertRaises(BuildError):
                    signoff.verify_pvr_tension(reports, endpoints, grants)
        self.assertFalse(signoff.pvr_mux_peer(alias, refill, '-from', {tex}))
        self.assertFalse(signoff.pvr_mux_peer(vram, c2, '-from', {pio}))

    def test_c2_mode_and_vram_mirror_require_matched_fitted_cones(self):
        root, machine, bus = signoff.PVR_CONSOLE, signoff.PVR_MACHINE, signoff.BUS
        mode = machine + 'c2dma|lmmode[1]~DUPLICATE'
        addr = machine + 'c2dma|destination[23]~BLOCK_INPUT_MUX_PASSTHROUGH_X73_Y19_N0_I0_dff'
        boot = root + 'boot_loader|running'
        mirror = root + 'vram|Select_476~3_BLOCK_INPUT_MUX_PASSTHROUGH_X79_Y14_N0_I44_dff'
        grant = machine + 'renderer.select_direct~DUPLICATE_C4_X73_Y19_N0_I8_dff'
        result = root + 'vram|rdata[4]~.comb'
        matches = [(mode, '-to', boot, 'source', boot), (addr, '-from', mirror, 'source', addr),
                   (addr, '-from', mirror, 'grant', grant), (addr, '-from', mirror, 'result', result)]
        raw = ''.join('\t'.join(row) + '\n' for row in matches)
        paths = []
        for corner in sorted(MODELS):
            for kind in ('setup', 'hold'):
                paths.extend((
                    (corner, mode, '-to', kind, boot, mode, '0.20', bus, bus),
                    (corner, mode, '-from', kind, mode, addr, '0.21', bus, bus),
                    (corner, addr, '-to', kind, mode, addr, '0.22', bus, bus),
                    (corner, addr, '-from', kind, addr, mirror, '0.23', bus, bus),
                ))
        timing = ''.join('\t'.join(row) + '\n' for row in paths)
        endpoints = [mode, addr]
        with tempfile.TemporaryDirectory() as temp:
            reports = Path(temp)
            cones = reports / 'pvr-c2-cones.tsv'
            path = reports / 'pvr-tension.tsv'
            cones.write_text(raw)
            path.write_text(timing)
            links = signoff.verify_pvr_c2_cones(reports, endpoints)
            self.assertEqual(signoff.verify_pvr_tension(reports, endpoints, c2_links=links),
                             {mode: '0.20', addr: '0.22'})
            for invalid in (
                raw.replace(grant, grant.replace('select_direct', 'select_texture')),
                raw.replace(result, root + 'vram|state.DONE'),
                raw.replace(addr, addr.replace('[23]', '[24]'), 1),
                raw.replace('\t' + boot + '\n', '\t' + boot.replace('|running', '|done') + '\n'),
                '\n'.join(raw.splitlines()[:-1]) + '\n',
                raw + raw.splitlines()[1] + '\n',
            ):
                cones.write_text(invalid)
                with self.assertRaises(BuildError):
                    signoff.verify_pvr_c2_cones(reports, endpoints)
            for invalid in (
                timing.replace('\t0.23\t', '\t-0.01\t', 1),
                timing.replace(f'\t{bus}\t{bus}', f'\t{signoff.REF}\t{bus}', 1),
                '\n'.join(timing.splitlines()[1:]) + '\n',
                timing.replace(mirror, mode),
            ):
                path.write_text(invalid)
                with self.assertRaises(BuildError):
                    signoff.verify_pvr_tension(reports, endpoints, c2_links=links)
            path.write_text(timing)
            with self.assertRaises(BuildError):
                signoff.verify_pvr_tension(reports, endpoints)

    def test_pvr_transfer_checks_related_issue_clock_and_narrow_peers(self):
        cpu = signoff.CPU
        bus = signoff.BUS
        root = signoff.PVR_CONSOLE
        machine = signoff.PVR_MACHINE
        capture = machine + 'c2dma|state.TRANSFER'
        issue = machine + 'system_cpu|cpu|mem_addr[29]~LRTM'
        request = machine + 'c2dma|state.REQUEST~LRTM_2'
        start_decode = machine + 'system_cpu|cpu|mem_addr[24]'
        done = root + 'vram|state.DONE'
        trace = root + 'gdrom|aica_trace|samples_rtl_0|auto_generated|altera_syncram_impl1|ram_block2a121~reg0'
        boot = root + 'boot_loader|running'
        address = machine + 'pvr_dma|pvr_current[12]~DUPLICATE_C4_X77_Y14_N0_I16_dff'
        targets = [capture, request, done, address]
        self.assertIsNotNone(signoff.PVR_TRANSFER.fullmatch(capture))
        self.assertIsNotNone(signoff.PVR_TRANSFER.fullmatch(done))
        self.assertIsNotNone(signoff.PVR_TRANSFER.fullmatch(done + '~DUPLICATE'))
        self.assertIsNone(signoff.PVR_TRANSFER.fullmatch(done + '~UNKNOWN'))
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
        self.assertTrue(signoff.pvr_transfer_peer(done + '~DUPLICATE', live + '[106]', '-from'))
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
                    (corner, request, '-from', kind, request, machine + 'c2dma|busy', '0.30', bus, bus),
                    (corner, request, '-to', kind, start_decode, request, '0.25', cpu, bus),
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
                             {capture: '0.15', request: '0.25', done: '0.29', address: '0.40'})
            for invalid in (
                data.replace(issue, machine + 'system_cpu|cpu|mem_wdata[29]~LRTM', 1),
                data.replace(issue, machine + 'system_cpu|cpu|mem_addr[29]~UNKNOWN', 1),
                data.replace(start_decode, start_decode.replace('[24]', '[23]'), 1),
                data.replace(cpu, signoff.REF, 1),
                data.replace(trace, root + 'gdrom|cpu_addr[19]', 1),
                data.replace(boot, root + 'boot_loader|done', 1),
                data.replace('\t0.15\t', '\t-0.15\t', 1),
                '\n'.join(data.splitlines()[1:]) + '\n',
            ):
                path.write_text(invalid)
                with self.assertRaises(BuildError):
                    signoff.verify_pvr_tension(reports, targets)

    def test_cpu_send_only_times_into_both_dma_transfer_states(self):
        cpu, bus, machine = signoff.CPU, signoff.BUS, signoff.PVR_MACHINE
        send = signoff.PVR_CPU_SEND
        states = [machine + 'c2dma|state.TRANSFER', machine + 'pvr_dma|state.TRANSFER~DUPLICATE']
        data = ''.join('\t'.join(row) + '\n'
                       for corner in sorted(MODELS) for kind in ('setup', 'hold') for target in states
                       for row in ((corner, target, '-to', kind, send, target, '0.32', cpu, bus),
                                   (corner, target, '-from', kind, target, machine + 'c2dma|busy', '0.47', bus, bus)))
        with tempfile.TemporaryDirectory() as temp:
            reports = Path(temp)
            path = reports / 'pvr-tension.tsv'
            path.write_text(data)
            self.assertEqual(signoff.verify_pvr_tension(reports, states), dict.fromkeys(states, '0.32'))
            for wrong in (data.replace(send, send.replace('BUS_SEND', 'BUS_REPLY'), 1),
                          data.replace(cpu, signoff.REF, 1),
                          data.replace('\t0.32\t', '\t-0.01\t', 1)):
                path.write_text(wrong)
                with self.assertRaises(BuildError):
                    signoff.verify_pvr_tension(reports, states)
            wrong_state = machine + 'c2dma|state.IDLE'
            path.write_text(data.replace(states[0], wrong_state))
            with self.assertRaises(BuildError):
                signoff.verify_pvr_tension(reports, [wrong_state, states[1]])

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

    def test_exact_pvr_direct_line_connection_requires_matching_native_role(self):
        from boards.de25nano.dreamcast import wet_pvr_line_path as line, wet_pvr_reset

        with tempfile.TemporaryDirectory() as work:
            reports = Path(work)
            rows = []
            peer = signoff.PVR_MACHINE + 'renderer.frame|state[0]'
            for corner in signoff.video_outputs.MODELS:
                for kind in ('setup', 'hold'):
                    sink = line.SINK if corner == 'Slow fix4 0C Model' and kind == 'hold' else peer
                    rows += [[corner, line.SOURCE, '-from', kind, line.SOURCE, sink, '1.178', signoff.BUS, signoff.BUS],
                             [corner, line.SOURCE, '-to', kind, peer, line.SOURCE, '2.500', signoff.BUS, signoff.BUS]]
            (reports/'pvr-tension.tsv').write_text(''.join('\t'.join(row)+'\n' for row in rows))
            drc = ('; TMC-20602 - Endpoint Tension ; Low ; 1 ; 0 ;\nStatus: FAIL\n; TMC-20602 - Endpoint Tension ;\n' +
                   ''.join('; ' + ' ; '.join(row) + ' ;\n' for row in (wet_pvr_reset.TMC_COLUMNS, line.ADVISORY)))
            direct = signoff.direct_line_selection(drc, reports, wet=True)
            self.assertEqual(len(direct), 1)
            self.assertEqual(signoff.direct_line_selection(drc, reports, wet=False), [])
            with self.assertRaisesRegex(ValueError, 'direct grant to VRAM'):
                signoff.direct_line_selection(drc.replace(line.ADVISORY[2], '9999'), reports, wet=True)
            with self.assertRaisesRegex(ValueError, 'leaves the Holly machine'):
                signoff.verify_pvr_tension(reports, [line.SOURCE], wet=True)
            self.assertEqual(signoff.verify_pvr_tension(reports, [line.SOURCE], wet=True, direct_line=direct),
                             {line.SOURCE: '1.178'})
            wrong = [direct[0][:6] + ['1.179'] + direct[0][7:]]
            with self.assertRaisesRegex(ValueError, 'does not match the reviewed local-address path'):
                signoff.verify_pvr_tension(reports, [line.SOURCE], wet=True, direct_line=wrong)
            (reports/'pvr-tension.tsv').write_text('')
            self.assertEqual(signoff.direct_line_selection(drc, reports, wet=True), [])

    def test_audio_cdc_selection_accepts_exact_directions_width_and_unwaived_rows(self):
        from boards.de25nano.dreamcast import audio_signoff as audio

        def table(rule, severity, columns, rows):
            return (f'; {rule} - Crossing ; {severity} ; {len(rows)} ; 0 ;\n',
                    f'Status: FAIL\n; {rule} - Crossing ;\n' +
                    ''.join('; ' + ' ; '.join(row) + ' ;\n' for row in (columns, *rows)))

        def assemble(*tables):
            return ''.join(summary for summary, _ in tables) + ''.join(detail for _, detail in tables)

        audio_base = audio.BASE+'|'
        bit_columns = ['From', 'To', 'From Clock', 'To Clock', 'Reason', 'Waived']
        bit_rows = [[audio_base+start, audio_base+stop, launch, latch, 'Asynchronous transfer', '']
                    for start, stop, launch, latch in audio.CDC[:3]]
        bundle_columns = ['Source Nodes', 'Synchronization Nodes', 'From Clock', 'To Clock',
                          'Chain Length', 'CDC Type', 'Transfer Width', 'Waived']
        bundle_rows = [[audio_base+'held_sample[*]', audio_base+'pcm[*]', audio.SRC, audio.MCLK,
                        '2', 'CE-Type CDC Bus', '32', '']]
        bits = table('CDC-50002', 'High', bit_columns, bit_rows)
        bundle = table('CDC-50102', 'Low', bundle_columns, bundle_rows)
        drc = assemble(bits, bundle)
        self.assertEqual([row['id'] for row in signoff.wet_audio_cdc_rows(drc, wet=True)], ['CDC-50002', 'CDC-50102'])
        self.assertEqual(signoff.wet_audio_cdc_rows(drc, wet=False), [])
        for invalid in (drc.replace('High ; 3 ; 0', 'High ; 3 ; 1'), drc.replace('High ; 3 ; 0', 'Low ; 3 ; 0'),
                        drc.replace('|request_meta', '|request_sync'),
                        assemble(table('CDC-50002', 'High', bit_columns, [bit_rows[0]]*3), bundle),
                        drc.replace(' ; 2 ; CE-Type CDC Bus ; 32 ;', ' ; 1 ; CE-Type CDC Bus ; 32 ;'),
                        drc.replace(' ; CE-Type CDC Bus ; 32 ;', ' ; CE-Type CDC Bus ; 31 ;')):
            with self.subTest(drc=invalid), self.assertRaises(BuildError):
                signoff.wet_audio_cdc_rows(invalid, wet=True)
