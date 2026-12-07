"""Confirm the fitted trace alias proof rejects substituted pin roles and timing."""
import hashlib
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import signoff as s
from boards.de25nano.scanout.video_outputs import MODELS
from scripts.fes_build_common import BuildError


class TraceAliasSignoffTests(unittest.TestCase):
    def test_exact_fitted_trace_roles(self):
        started = s.STARTED + '[4]'
        framebuffer = s.TRACE_SCOPE + 'fb_sof1[24]'
        region = s.TRACE_SCOPE + 'ta_region[20]'
        idle = s.TRACE_IDLE_COPY
        decoder = idle.removesuffix('~DUPLICATE')
        controls = {s.CAL_READY, s.CONTROLLER_READY, s.FABRIC_RELEASE, s.PVR_CONSOLE + 'boot_loader|running'}
        write_gate = controls | {s.PVR_MACHINE + 'external_memory.request_state.SEND'} | {
            s.PVR_MACHINE + f'wstrb[{i}]' for i in range(4)}
        physical = {started: s.TRACE_SCOPE + 'ticks[4]~DUPLICATE',
                    framebuffer: s.PVR_CONFIG + 'write_data[24]', region: s.PVR_CONFIG + 'write_data[20]'}
        pending = {started: s.TRACE_SCOPE + 'retired_raster[1][4]',
                   framebuffer: s.TRACE_SCOPE + 'fb_pending_sof[24]', region: s.TRACE_SCOPE + 'ta_pending_region[20]'}
        roles = {(idle, started): 'ena', (s.TRACE_SLOT_5, framebuffer): 'd',
                 (s.TRACE_SLOT_0, region): 'ena'}
        roots = {(node, 'clk'): {s.HOLLY_CLOCK_NODE}
                 for node in (*physical, decoder, idle, s.TRACE_SLOT_5, s.TRACE_SLOT_0)}
        for node in (decoder, idle):
            roots[node, 'd'] = {s.PVR_MACHINE + 'renderer.frame|decoder|state[0]'}
            roots[node, 'sclr'] = controls
        for node, (_, address) in s.TRACE_SLOT_ORIGINS.items():
            roots[node, 'd'] = write_gate | {address}
        for source, sink in roles:
            roots[sink, 'sclr'] = controls
            roots[sink, 'd'] = {physical[sink]}
            roots[sink, 'ena'] = {s.PVR_CONFIG + 'render_pending'}
            roots[sink, roles[source, sink]].add(source)

        def digest(peers):
            return hashlib.sha256(('\n'.join(sorted(peers)) + '\n').encode()).hexdigest()

        capture_hashes = {node: tuple(digest(roots[node, pin]) for pin in ('d', 'ena')) for node in physical}
        rows = [('cell', node, 'tennm_ff_hipi' if node in s.TRACE_SLOT_ORIGINS else 'tennm_ff')
                for node in sorted({node for node, _ in roots})]
        rows.extend(('root', node, pin, peer) for (node, pin), peers in roots.items() for peer in sorted(peers))
        rows.extend(('load', node, consumer) for node, consumer in pending.items())
        lineage = set()
        for derived in (idle, *physical.values()):
            original = derived.removesuffix('~DUPLICATE')
            lineage.update({('lineage', 'original', original, original), ('lineage', 'family', original, original),
                            ('lineage', 'family', original, derived)})
        rows.extend(sorted(lineage))
        routes = dict(roles)
        routes.update({(address, alias): 'd' for alias, (_, address) in s.TRACE_SLOT_ORIGINS.items()})
        routes.update({(source, node): 'd' for node, source in physical.items()})
        routes.update({(node, consumer): 'd' for node, consumer in pending.items()})
        clock = s.BUS
        observations = []
        for (source, sink), pin in routes.items():
            inner = []
            if sink in s.TRACE_SLOT_ORIGINS:
                slot = s.TRACE_SLOT_ORIGINS[sink][0]
                comb = f'{s.PVR_CONFIG}write_slot[{slot}]~.comb'
                inner = [comb + '|d', comb + '|q']
            elif sink in (framebuffer, region) and pin == 'd':
                inner = [s.PVR_CONFIG + 'render_data' + sink[sink.rindex('['):] + '|combout']
            points = ';'.join([source, source + '|q', *inner, sink + '|' + pin, sink])
            for model in sorted(MODELS):
                for kind in ('setup', 'hold'):
                    rows.append(('path', model, kind, source, sink, pin, '0.2', clock, clock, points))
                if (source, sink) in roles:
                    observations.append((model, sink[:sink.rindex('[')], '-to', 'setup', source, sink,
                                         '0.2', clock, clock))
        with tempfile.TemporaryDirectory() as temp, patch.dict(s.TRACE_ALIAS_CAPTURE_PINS, capture_hashes):
            reports = Path(temp)

            def write(name, ordered_rows):
                (reports / name).write_text(''.join('\t'.join(row) + '\n' for row in ordered_rows))

            write('trace-snapshot-timing.tsv', observations)
            write(s.TRACE_ALIAS_REPORT, rows)
            self.assertEqual(len(s.verify_trace_aliases(reports)), len(roles) * len(MODELS) * 2)

            paths = [i for i, row in enumerate(rows) if row[0] == 'path']
            alias_d = next(i for i in paths if rows[i][3:5] == (s.TRACE_SLOT_5, framebuffer))
            alias_ena = next(i for i in paths if rows[i][3:5] == (s.TRACE_SLOT_0, region))
            slot_d = next(i for i in paths if rows[i][4] == s.TRACE_SLOT_5)
            decoder_root = next(i for i, row in enumerate(rows) if row[:3] == ('root', idle, 'd'))
            capture_root = next(i for i, row in enumerate(rows) if row[:3] == ('root', framebuffer, 'ena'))
            mutations = (
                (alias_d, 5, 'ena'), (alias_ena, 5, 'd'), (alias_ena, 6, '-0.01'), (alias_ena, 7, s.CPU),
                (slot_d, 9, rows[slot_d][9].replace('write_slot[5]~.comb', 'write_slot[0]~.comb')),
                (decoder_root, 3, s.PVR_MACHINE + 'renderer.frame|decoder|state[1]'),
                (capture_root, 3, s.PVR_CONFIG + 'write_pending'),
            )
            for index, field, value in mutations:
                with self.subTest(field=field, value=value):
                    mutated = list(rows[index])
                    mutated[field] = value
                    write(s.TRACE_ALIAS_REPORT, [*rows[:index], tuple(mutated), *rows[index + 1:]])
                    with self.assertRaises(BuildError):
                        s.verify_trace_aliases(reports)
            for missing in (paths[0], next(i for i, row in enumerate(rows) if row[0] == 'lineage')):
                write(s.TRACE_ALIAS_REPORT, rows[:missing] + rows[missing + 1:])
                with self.assertRaises(BuildError):
                    s.verify_trace_aliases(reports)
            write(s.TRACE_ALIAS_REPORT, rows + [('load', framebuffer, pending[region])])
            with self.assertRaises(BuildError):
                s.verify_trace_aliases(reports)


if __name__ == '__main__':
    unittest.main()
