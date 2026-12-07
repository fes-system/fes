"""Verify Dreamcast source bindings and wave RAM timing signoff."""
import json
from pathlib import Path
import tempfile
import unittest

from boards.de25nano.dreamcast import build, signoff
from boards.de25nano.scanout.video_outputs import MODELS
from scripts.fes_build_common import BuildError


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


    def test_vram_aperture_and_capture_connections_need_their_grants_and_address_bit(self):
        m, c, g = signoff.PVR_MACHINE, signoff.PVR_CONSOLE, signoff.GUEST
        aperture, capture = signoff.PVR_APERTURE_MUX, signoff.PVR_ADDRESS_COPY
        sources = signoff.PVR_CAPTURE_SOURCES
        pairs = [(source, sink) for sink in (aperture, capture) for source in sorted(sources[sink])]
        endpoints = [source for source, _ in pairs]
        links = {(source, '-from', sink) for source, sink in pairs}
        edges = {(a, 'OUT', b) for a, b in pairs} | {(b, 'IN', a) for a, b in pairs}
        for sink, bit in ((aperture, '22'), (capture, '13')):
            edges.update(((sink, 'IN', signoff.HOLLY_CLOCK_NODE), (sink, 'IN', m + 'renderer.select_direct'),
                          (sink, 'IN', m + 'renderer.select_port'), (sink, 'OUT', g + 'video_read_port|address[' + bit + ']'),
                          (sink, 'OUT', c + 'vram|ram_line_tag[' + bit + ']')))
        edges.update(((aperture, 'OUT', c + 'vram|captured_address[22]~.comb'),
                      (capture, 'IN', c + 'vram|captured_address[13]'),
                      (capture, 'IN', c + 'vram|state.IDLE')))
        times = [(corner, kind, a, b, '0.14', signoff.BUS, signoff.BUS) for a, b in pairs
                 for corner in sorted(MODELS) for kind in ('setup', 'hold')]
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)

            def validate(cones, paths):
                for file, rows in [('pvr-connection-cones.tsv', cones), ('pvr-connection-timing.tsv', paths)]:
                    (root / file).write_text(''.join('\t'.join(row) + '\n' for row in rows))
                return signoff.verify_fitted_connections(root, endpoints, {})[0]

            self.assertEqual(validate(edges, times), links)
            # A missing aperture selector, DMA/snoop gate, direct/port grant,
            # clock or matching address bit must fail independently.
            for edge in sorted(edges):
                with self.subTest(missing=edge), self.assertRaises(BuildError):
                    validate(edges - {edge}, times)
            for invalid in (times[1:], [(*times[0][:-2], signoff.CPU, signoff.BUS), *times[1:]],
                            [(*times[0][:3], capture, *times[0][4:]), *times[1:]],
                            [(*times[0][:4], '-0.01', *times[0][5:]), *times[1:]]):
                with self.assertRaises(BuildError):
                    validate(edges, invalid)

    def test_shadow_readiness_requires_the_routed_slot_bit_and_pin_roles(self):
        for shadow in (signoff.SHADOW_FB, signoff.SHADOW_TA):
            with self.subTest(shadow=shadow):
                self.check_shadow_readiness(shadow)

    def check_shadow_readiness(self, shadow):
        m, g = signoff.PVR_MACHINE, signoff.PVR_CONSOLE
        slots = signoff.SHADOW_ALIASES
        guard = signoff.CAL_READY
        address, slot = signoff.SHADOW_ADDRESS, signoff.SHADOW_SLOT
        field, bit = shadow.rsplit('[', 1)
        payload = signoff.SHADOW_CONFIG + 'write_data[' + bit
        pending = signoff.TRACE_SCOPE + signoff.TRACE_SNAPSHOT_BUSES[field][0] + '[' + bit
        mask = signoff.SHADOW_CONFIG + 'render_data[' + bit + '|combout'
        controls = {guard, signoff.FABRIC_RELEASE, signoff.CONTROLLER_COPY, g + 'boot_loader|running'}
        writes = controls | {address, m + 'external_memory.request_state.SEND', *(m + f'wstrb[{i}]' for i in range(4))}
        rows = []
        for node in (shadow, *slots):
            rows.append(('cell', node, 'tennm_ff' if node == shadow else 'tennm_ff_hipi'))
            pins = {'clk': {signoff.HOLLY_CLOCK_NODE}, 'd': writes}
            if node == shadow:
                common = controls | signoff.SHADOW_SHARED_SLOTS | {
                    signoff.SHADOW_CONFIG + 'write_pending', signoff.SHADOW_CONFIG + 'write_data[31]'}
                pins.update(d=common | signoff.SHADOW_DATA_SLOTS | {payload, slots[0], slots[1], slots[3]},
                            ena=common | set(slots[:3]) | {signoff.SHADOW_CONFIG + 'render_pending',
                                signoff.SHADOW_ENABLE_SLOT5, signoff.SHADOW_ENABLE_SLOT4[shadow]}, sclr=controls)
            rows.extend(('root', node, pin, peer) for pin, peers in pins.items() for peer in sorted(peers))
        guard_pins = ('d', 'ena') if shadow == signoff.SHADOW_FB else ('ena', 'd')
        routes = {(address, peer): ('d', 'd') for peer in slots}
        routes.update({(peer, shadow): pins for peer, pins in
                       zip(slots, (guard_pins, guard_pins, ('ena', 'ena'), ('d', 'd')))})
        routes.update({(guard, shadow): guard_pins, (payload, shadow): ('d', 'd'), (shadow, pending): ('d', 'd')})
        for (source, sink), pins in routes.items():
            for model in MODELS:
                for mode, pin in zip(('setup', 'hold'), pins):
                    middle = []
                    if source == address:
                        middle = [slot + '~.comb|d', slot + '~.comb|q']
                    elif source in (guard, payload) and pin == 'd':
                        middle = [mask]
                    points = ';'.join([source, source + '|q', *middle, sink + '|' + pin, sink])
                    rows.append(('path', model, mode, source, sink, '0.211', signoff.BUS, signoff.BUS, points))
        evidence = ''.join('\t'.join(row) + '\n' for row in rows)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            def check(text):
                (root / 'trace-address.tsv').write_text(text)
                return signoff.verify_shadow_roles(root, {(guard, shadow)})
            self.assertEqual(len(check(evidence)), 8)
            for pin in ('d', 'ena'):
                slot1 = '\t'.join(('root', shadow, pin, signoff.SHADOW_CONFIG + 'write_slot[1]'))
                for replacement in (slot1 + '~unrelated', slot1 + '\n' + slot1 + '~unrelated'):
                    with self.subTest(pin=pin, replacement=replacement), self.assertRaises(BuildError):
                        check(evidence.replace(slot1 + '\n', replacement + '\n'))
            other = signoff.SHADOW_TA if shadow == signoff.SHADOW_FB else signoff.SHADOW_FB
            with self.assertRaises(BuildError):
                check(evidence.replace(signoff.SHADOW_ENABLE_SLOT4[shadow], signoff.SHADOW_ENABLE_SLOT4[other]))
            data_slot = signoff.SHADOW_CONFIG + 'write_slot[4]~C4_X51_Y27_N0_I18_dff'
            with self.assertRaises(BuildError):
                check(evidence.replace(data_slot, signoff.SHADOW_ENABLE_SLOT4[shadow]))
            for old, new in (('~.comb|q;', '~.comb|wrong;'), ('root\t' + slots[0] + '\td\t' + address,
                               'root\t' + slots[0] + '\td\t' + address.replace('[8]', '[9]')),
                              ('\tsclr\t' + guard, '\tsclr\t' + payload),
                              (mask + ';', signoff.SHADOW_CONFIG + 'render_data[12]|combout;'),
                              (shadow + '|ena;', shadow + '|d;'), (slots[0] + '|d;', slots[0] + '|ena;'),
                              ('tennm_ff_hipi', 'tennm_ff'), ('\t0.211\t', '\t-0.001\t'),
                              ('\t' + signoff.BUS + '\t', '\t' + signoff.CPU + '\t')):
                with self.subTest(old=old), self.assertRaises(BuildError):
                    check(evidence.replace(old, new, 1))
            for invalid in (evidence.split('\n', 1)[1], evidence[:evidence.rstrip().rindex('\n')+1],
                            evidence + '\t'.join(rows[-1]) + '\n'):
                with self.assertRaises(BuildError):
                    check(invalid)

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
                (cal, 'IN'): {reset, clock, signoff.CAL + 'r_cal_done_rst_n'},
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

    def test_decoder_trace_edge_keeps_the_matching_latched_cycle_bit(self):
        src, dst = signoff.TRACE_DECODER, signoff.TRACE_SCOPE + 'started[25]'
        tick = signoff.TRACE_SCOPE + 'ticks[25]~DUPLICATE'
        load = signoff.TRACE_SCOPE + 'retired_raster[1][25]'
        inputs = {src, tick, signoff.HOLLY_CLOCK_NODE, signoff.FABRIC_RELEASE, signoff.CAL_READY,
                  signoff.CONTROLLER_COPY, signoff.PVR_CONSOLE+'boot_loader|running', signoff.PVR_MACHINE+'pvr_config|write_slot[6]'}
        timing = [(corner, kind, src, dst, '0.2', signoff.BUS, signoff.BUS)
                  for corner in MODELS for kind in ('setup', 'hold')]
        cones = {(dst, 'IN', n) for n in inputs} | {(src,'OUT',dst), (dst,'OUT',load)}
        with tempfile.TemporaryDirectory() as directory:
            reports = Path(directory)
            def check(rows=timing, edges=cones, buses=(signoff.TRACE_SCOPE+'started',)):
                for filename, data in [('pvr-connection-timing.tsv', rows), ('pvr-connection-cones.tsv', edges)]:
                    (reports / filename).write_text(''.join('\t'.join(r)+'\n' for r in data))
                return signoff.verify_fitted_connections(reports, [], {}, buses)
            self.assertEqual(check(), (set(), {(src,dst)}, False))
            for edges in [cones-{(dst,'IN',tick)}, cones-{(src,'OUT',dst)}, cones|{(dst,'OUT','other')},
                          cones-{(dst,'IN',signoff.FABRIC_RELEASE)}]:
                with self.assertRaises(BuildError):
                    check(edges=edges)
            for rows in [timing[:-1], timing+timing[:1],
                         [(*timing[0][:2],signoff.CAL_META,dst,*timing[0][4:]), *timing[1:]]]:
                with self.assertRaises(BuildError):
                    check(rows=rows)
            with self.assertRaises(BuildError):
                check(buses=())

    def test_only_exact_diagnostic_snapshots_are_pipelining_advisories(self):
        names = list(signoff.TRACE_SNAPSHOT_BUSES)
        rule = 'FLP-40006 - Pipelining Registers That Might Be Recoverable'
        drc = (f'; {rule} ; Low ; 3 ; 0 ; resource-usage ;\n'
               f'\nStatus: FAIL\n; {rule} ;\n'
               '; Bus Name ; Recommended Pipelining Stage Adjustment ; Minimum Average Slack of One Bit Across Bus ; Bus Width ; Waived ;\n' +
               ''.join(f'; {name} ; -1 ; 8.9 ; {signoff.TRACE_SNAPSHOT_BUSES[name][1]} ; ;\n' for name in names))
        self.assertEqual([r[0] for r in signoff.trace_snapshot_rows(drc)], names)
        self.assertEqual(signoff.trace_snapshot_rows(f'; {rule} ; Low ; 0 ; 0 ; resource-usage ;\n'), [])
        shorter = drc.replace('32 ;', '31 ;')
        self.assertTrue(signoff.needs_started_bits(signoff.trace_snapshot_rows(shorter)))
        self.assertFalse(signoff.needs_started_bits(signoff.trace_snapshot_rows(drc)))
        for invalid in (
            drc.replace('32 ;', '30 ;'),
            drc.replace(names[0], names[1]),
            drc.replace(names[0], names[0].replace('gdrom|', 'machine|')),
            drc.replace('25 ;', '24 ;', 1),
            drc.replace('-1 ;', '-2 ;', 1),
            drc.replace('8.9 ;', '-0.1 ;', 1),
            drc.replace('3 ; 0 ; resource', '3 ; 1 ; resource'),
            drc.replace('Bus Width', 'Different Width'),
        ):
            with self.assertRaises(BuildError):
                signoff.trace_snapshot_rows(invalid)

    def test_trace_bus_bits_only_feed_matching_snapshots_and_meet_timing(self):
        names = list(signoff.TRACE_SNAPSHOT_BUSES)
        started = signoff.TRACE_SCOPE + 'started'
        ticks = signoff.TRACE_SCOPE + 'ticks'
        source = signoff.PVR_MACHINE + 'pvr_config|write_data[13]'
        pending = signoff.TRACE_SCOPE + 'fb_pending_sof'
        bus_clk = signoff.BUS
        physical = ''.join(f'register\t{bus}\t{bus}[{i}]\t{bus}[{i}]\n'
                           f'load\t{bus}\t{bus}[{i}]\t{signoff.TRACE_SCOPE}{destination}[{i}]\n'
                           for bus, (destination, width) in signoff.TRACE_SNAPSHOT_BUSES.items() for i in range(width))

        def ingress(bus, kind):
            if bus == started:
                return ticks + '[13]' if kind == 'hold' else signoff.PVR_MACHINE + 'pvr_config|write_slot[6]'
            return source if kind == 'hold' else signoff.RELEASES['fabric'][0]

        sta = ''.join(f'{corner}\t{bus}\t-from\t{kind}\t{bus}[0]\t{signoff.TRACE_SCOPE}{destination}[0]\t0.19\t{bus_clk}\t{bus_clk}\n'
                      f'{corner}\t{bus}\t-to\t{kind}\t{ingress(bus, kind)}\t{bus}[13]\t0.98\t{bus_clk}\t{bus_clk}\n'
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
                          sta.replace(ticks + '[13]', ticks + '[14]', 1),
                          sta.replace(source, signoff.PVR_MACHINE + 'pvr_config|read_slot[0]', 1)):
                timing.write_text(wrong)
                with self.assertRaises(BuildError):
                    signoff.verify_trace_snapshot_buses(reports, names)
            timing.write_text('')
            with self.assertRaises(BuildError):
                signoff.verify_trace_snapshot_buses(reports, names)
            topology.write_text('')
            self.assertEqual(signoff.verify_trace_snapshot_buses(reports, []), {})

    def test_partial_advisory_requires_timing_for_every_physical_timestamp_bit(self):
        rows = []
        for model in MODELS:
            for bit in range(32):
                stage = f'{signoff.STARTED}[{bit}]'
                counter = f'{signoff.TRACE_SCOPE}ticks[{bit}]'
                retired = f'{signoff.TRACE_SCOPE}retired_raster[1][{bit}]'
                for role, source, sink, pin in [
                        ('data-in', counter, stage, 'd'), ('worst-in', counter, stage, 'd'),
                        ('context-in', signoff.STARTED_CONTEXT, stage, 'ena'),
                        ('data-out', stage, retired, '-'), ('worst-out', stage, retired, '-')]:
                    for kind in ('setup', 'hold'):
                        slack = '0.09' if bit in (2, 3) else '0.15'
                        rows.append('\t'.join((model, str(bit), role, kind, source, sink, pin, slack, signoff.BUS, signoff.BUS)))
        with tempfile.TemporaryDirectory() as temp:
            reports = Path(temp)
            family_rows = [f'guard\t{signoff.STARTED}[{i}]\t{guard}'
                           for i in range(32) for guard in signoff.STARTED_GUARDS]
            for name in [f'{signoff.TRACE_SCOPE}ticks[{i}]' for i in range(32)]:
                family_rows += ['\t'.join((role, name, name)) for role in ('original', 'family')]
                family_rows.append('\t'.join(('data', name, name)))
            family = '\n'.join(family_rows)
            topology = reports / signoff.STARTED_PEERS
            topology.write_text(family)
            destination = reports / signoff.STARTED_REPORT
            destination.write_text('\n'.join(rows))
            worst = signoff.verify_started_bits(reports)
            bus = signoff.STARTED
            retired = signoff.TRACE_SCOPE + 'retired_raster[1]'
            (reports / 'trace-snapshot-loads.tsv').write_text(''.join(
                f'register\t{bus}\t{bus}[{i}]\t{bus}[{i}]\nload\t{bus}\t{bus}[{i}]\t{retired}[{i}]\n'
                for i in range(32)))
            summary = ''.join(
                f'{model}\t{bus}\t-to\t{kind}\t{signoff.TRACE_SCOPE}ticks[2]\t{bus}[2]\t0.090\t{signoff.BUS}\t{signoff.BUS}\n'
                f'{model}\t{bus}\t-from\t{kind}\t{bus}[3]\t{retired}[3]\t0.090\t{signoff.BUS}\t{signoff.BUS}\n'
                for model in MODELS for kind in ('setup', 'hold'))
            timing = reports / 'trace-snapshot-timing.tsv'
            timing.write_text(summary)
            self.assertEqual(signoff.verify_trace_snapshot_buses(reports, [bus], timestamp_worst=worst)[bus],
                             {'setup': '0.090', 'hold': '0.090'})
            for invalid in (summary.replace('0.090', '0.08', 1),
                            summary.replace('0.090', '0.15', 1),
                            summary.replace('ticks[2]', 'ticks[1]', 1).replace(f'{bus}[2]', f'{bus}[1]', 1),
                            summary.replace(f'{bus}[3]', f'{bus}[1]', 1).replace(f'{retired}[3]', f'{retired}[1]', 1),
                            summary.replace(f'{retired}[3]\t0.090', f'{retired}[3]\t0.100', 1)):
                timing.write_text(invalid)
                with self.assertRaisesRegex(BuildError, 'individual bit minimum or endpoints'):
                    signoff.verify_trace_snapshot_buses(reports, [bus], timestamp_worst=worst)
            counter = signoff.TRACE_SCOPE + 'ticks[1]'
            duplicate = counter + '~DUPLICATE'
            selected = family.replace(f'data\t{counter}\t{counter}', f'data\t{counter}\t{duplicate}')
            topology.write_text(selected)
            destination.write_text('\n'.join(rows).replace(counter, duplicate))
            with self.assertRaises(BuildError):
                signoff.verify_started_bits(reports)
            topology.write_text(selected + f'\nfamily\t{counter}\t{duplicate}')
            signoff.verify_started_bits(reports)
            for invalid in (family.replace('active_context[0]', 'active_context[1]', 1),
                            family.partition('\n')[2], family + '\n' + family_rows[0],
                            family + f'\nfamily\t{counter}\t{signoff.TRACE_SCOPE}ticks[7]'):
                topology.write_text(invalid)
                with self.assertRaises(BuildError):
                    signoff.verify_started_bits(reports)
            topology.write_text(family)
            context_in = rows[2].replace(signoff.TRACE_SCOPE + 'ticks[0]', signoff.STARTED_CONTEXT, 1)
            destination.write_text('\n'.join([*rows[:2], context_in.replace('\td\t', '\tena\t'), *rows[3:]]))
            signoff.verify_started_bits(reports)
            # The full-width bus can prove a decoder path to bit 25 separately.
            # The partial-width advisory requires the measured per-bit sources.
            for pin in ('ena', 'unexpected_pin'):
                invalid = [line.replace(signoff.TRACE_SCOPE + 'ticks[25]', signoff.TRACE_DECODER)
                           .replace('\td\t', f'\t{pin}\t') if '\t25\tworst-in\tsetup\t' in line else line
                           for line in rows]
                destination.write_text('\n'.join(invalid))
                with self.assertRaisesRegex(BuildError, 'unexpected timestamp bit endpoints'):
                    signoff.verify_started_bits(reports)
            for invalid in (rows[:-1], rows + rows[:1],
                            [*rows[:2], context_in, *rows[3:]],
                            [*rows[:4], rows[4].replace('\tena\t', '\td\t'), *rows[5:]],
                            [*rows[:4], rows[4].replace('pending.isp_base[20]', 'pending.isp_base[21]'), *rows[5:]],
                            [rows[0].replace('ticks[0]', 'ticks[1]'), *rows[1:]],
                            [rows[0].replace('0.15', '-0.1'), *rows[1:]],
                            [rows[0].replace('0.15', '0.14'), *rows[1:]],
                            [*rows[:4], rows[4].replace('0.15', '0.12'), *rows[5:]],
                            [*rows[:6], rows[6].replace('0.15', '0.12'), *rows[7:]],
                            [rows[0].replace(signoff.BUS, signoff.CPU, 1), *rows[1:]]):
                destination.write_text('\n'.join(invalid))
                with self.assertRaises(BuildError):
                    signoff.verify_started_bits(reports)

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
                build.prepare_system(project / 'dreamcast', build.GDROM_RTC if gdrom else 0,
                                     board_loader=True, board_gdrom=gdrom, menu_controller=gdrom,
                                     hps_boot=wip, native_aica=aica, aica_sdram=sdram)
                rtl = (project / compiled).read_text()
                if aica:
                    self.assertIn('    fes_aica_boot aica (', rtl)
                    self.assertIn('.pcm_valid(unused_aica_pcm_valid)', rtl)
                self.assertEqual('.trace_ta(trace_ta)' in rtl, gdrom)
                expected = signoff.reviewed_sources(gdrom, gdrom, wip, native_aica=aica, aica_sdram=sdram)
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
