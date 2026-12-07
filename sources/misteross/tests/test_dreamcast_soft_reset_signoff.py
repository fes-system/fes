"""Refuse unproved asynchronous or fitted data/control uses of ISP SOFTRESET."""
import hashlib
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import signoff as s
from boards.de25nano.scanout.video_outputs import MODELS
from scripts.fes_build_common import BuildError


class SoftResetSignoffTests(unittest.TestCase):
    def test_only_exact_fitted_soft_reset_pin_and_worst_paths(self):
        target = s.SOFT_RESET_ALIAS
        comb = s.SOFT_RESET_LOGICAL + '~.comb'
        data = s.SOFT_RESET_DATA
        clock = s.BUS
        controls = {s.FABRIC_RELEASE, s.CAL_READY, s.CONTROLLER_COPY, s.PVR_CONSOLE + 'boot_loader|running'}
        roots = controls | {data, s.SOFT_RESET_DISPLAY + 'write_pending'} | {
            s.SOFT_RESET_DISPLAY + f'write_slot[{bit}]' for bit in range(8)}
        loads = {s.SOFT_RESET_REGION, s.SOFT_RESET_IRQ} | {
            s.PVR_CONSOLE + f'fixture_node[{i}]' for i in range(9169)}
        digest = hashlib.sha256(('\n'.join(sorted(loads)) + '\n').encode()).hexdigest()
        rows = [('cell', target, 'tennm_ff_hipi'), ('root', target, 'clk', s.HOLLY_CLOCK_NODE),
                ('async', target, '712', '0')]
        rows.extend(('root', target, 'd', root) for root in sorted(roots))
        rows.extend(('load', target, node) for node in sorted(loads))
        roles = {
            ('-from', 'setup'): (target, s.SOFT_RESET_REGION, [s.PVR_MACHINE + 'renderer.frame|aborting|combout'], '0.21'),
            ('-from', 'hold'): (target, s.SOFT_RESET_IRQ, [s.PVR_MACHINE + 'root_bus|i945~0|combout'], '0.15'),
            ('-to', 'setup'): (s.FABRIC_RELEASE, target, [comb + '|ena', comb + '|q'], '0.3'),
            ('-to', 'hold'): (data, target, [comb + '|d', comb + '|q'], '0.4'),
            ('data-in', 'setup'): (data, target, [comb + '|d', comb + '|q'], '0.5'),
            ('data-in', 'hold'): (data, target, [comb + '|d', comb + '|q'], '0.4'),
        }
        paths = []
        for model in sorted(MODELS):
            for (direction, kind), (source, sink, interior, slack) in roles.items():
                points = ';'.join([source, source + '|q', *interior, sink + '|d', sink])
                rows.append(('path', model, direction, kind, source, sink, 'd', slack, clock, clock, points))
                if direction != 'data-in':
                    paths.append((model, target, direction, kind, source, sink, slack, clock, clock))

        with tempfile.TemporaryDirectory() as temp, patch.object(s, 'SOFT_RESET_LOAD_DIGEST', digest):
            reports = Path(temp)

            def write(name, rows):
                (reports / name).write_text(''.join('\t'.join(row) + '\n' for row in rows))

            write(s.SOFT_RESET_REPORT, rows)
            write('pvr-tension.tsv', paths)
            captured = s.verify_soft_reset(reports, [target])
            self.assertEqual(len(captured), 16)
            self.assertEqual(s.verify_pvr_tension(reports, [target], soft_reset_timing=captured), {target: '0.15'})
            with self.assertRaisesRegex(BuildError, 'SOFTRESET witness differs'):
                s.verify_pvr_tension(reports, [target])
            with self.assertRaisesRegex(BuildError, 'unscheduled'):
                s.verify_soft_reset(reports, [])

            data_path = next(i for i, row in enumerate(rows) if row[:1] == ('path',) and row[2:4] == ('data-in', 'setup'))
            from_path = next(i for i, row in enumerate(rows) if row[:1] == ('path',) and row[2:4] == ('-from', 'setup'))
            root_row = next(i for i, row in enumerate(rows) if row[:3] == ('root', target, 'd') and row[3] == data)
            mutations = (
                (2, 2, '0', 'asynchronous pin fanout'),
                (2, 3, '1', 'asynchronous pin fanout'),
                (data_path, 6, 'ena', 'wrong fitted SOFTRESET'),
                (data_path, 10, rows[data_path][10].replace(comb + '|d', comb + '|ena'), 'wrong fitted SOFTRESET'),
                (from_path, 8, s.CPU, 'SOFTRESET path clock'),
                (from_path, 7, '-0.01', 'nonpassing SOFTRESET'),
                (root_row, 3, s.SOFT_RESET_DISPLAY + 'write_data[0]', 'word decode or bit data'),
            )
            for index, field, value, message in mutations:
                with self.subTest(field=field, value=value):
                    mutated = list(rows[index])
                    mutated[field] = value
                    write(s.SOFT_RESET_REPORT, [*rows[:index], tuple(mutated), *rows[index + 1:]])
                    with self.assertRaisesRegex(BuildError, message):
                        s.verify_soft_reset(reports, [target])
            for index, error in ((2, 'incomplete'), (from_path, 'incomplete'),
                                 (next(i for i, row in enumerate(rows) if row[0] == 'load'), 'load inventory')):
                write(s.SOFT_RESET_REPORT, rows[:index] + rows[index + 1:])
                with self.assertRaisesRegex(BuildError, error):
                    s.verify_soft_reset(reports, [target])
            changed = list(paths[0])
            changed[6] = '0.22'
            write('pvr-tension.tsv', [tuple(changed), *paths[1:]])
            with self.assertRaisesRegex(BuildError, 'SOFTRESET witness differs'):
                s.verify_pvr_tension(reports, [target], soft_reset_timing=captured)


if __name__ == '__main__':
    unittest.main()
