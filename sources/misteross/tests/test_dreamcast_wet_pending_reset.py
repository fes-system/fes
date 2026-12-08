"""Asset-free wide pending-reset gates; native receipts are replayed separately."""
import hashlib
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import wet_reset as wet


class WetPendingResetTests(unittest.TestCase):
    def setUp(self):
        stack = tempfile.TemporaryDirectory()
        self.addCleanup(stack.cleanup)
        self.root = Path(stack.name)
        self.cmp = []
        self.timing = []
        self.loads = {}
        original_load = wet.WAVE_REG + 'accepted_load'
        callers = {wet.P: [original_load], wet.PD: [original_load, wet.WAVE_REG + 'another_load']}
        for i, n in enumerate((wet.P, wet.PD), 1):
            values = wet.WIDE_Q_ROLES[n]
            self.cmp.extend([('REG', n, i, 'FF', f'FF_X1_Y1_N{i}'), ('NODE', n, i, n, 'FF'),
                             ('FUNC', n, i, 0, 'Q', n, ''), ('QCOUNT', n, 0, len(values))])
            for j, (name, kind, pin) in enumerate(sorted(values)):
                self.cmp.append(('QEDGE', n, 0, 100+i+j, j, name, kind, pin))
            for idx, (pin, (root, signal)) in enumerate(wet.WIDE_INPUT_SIGNALS.items()):
                self.cmp.append(('IN', n, i, idx, pin, '', '0', '0', '0', 20+idx, 0, root, signal))
            if n == wet.P:
                self.cmp.append(('IN', n, i, 7, 'ENA', '', '0', '0', '0', '', '', '', ''))
            self.timing += [('TQREG', n, 'tennm_ff'), ('CLK', n, wet.H, 10, '0 5'),
                            ('ASYNC', n, 1000, 0)]
            self.timing += [('OUTFAN', n, dest) for dest in callers[n]]
            self.timing += [('INFAN', n, r) for r in sorted(wet.LOGICAL_PEND_INPUTS)]
            clock = wet.MPLL + '~c1cntr_reg'
            source = wet.G + 'calibration_sync[1]'
            for k, roots in (
                ('clk', [clock]), ('d', [source]),
                ('sclr', [wet.F, wet.G + 'fabric_reset|sync_regs[1]', wet.WR]),
            ):
                self.timing.append(('INPUT_PIN', n, n+'|'+k, k))
                self.timing.extend(('PIN_ROOT', n, n+'|'+k, x) for x in roots)
            for corner in sorted(wet.CORNERS):
                for kind in ('setup', 'hold'):
                    for role, src, dst in [('incoming', source, n), ('data', source, n),
                                           ('outgoing', n, original_load)]:
                        self.timing += [('COUNT', corner, role, n, kind, 1),
                                        ('TIMING', corner, role, n, kind, src, dst, wet.H, wet.H, '0.001',
                                         f'{src};{src}|q;{dst}|d;{dst}')]
            self.loads[n] = (len(callers[n]), hashlib.sha256(
                ('\n'.join(sorted(callers[n])) + '\n').encode()).hexdigest())

    def write(self, name, rows):
        (self.root/name).write_text(''.join('\t'.join(map(str, row)) + '\n' for row in rows))

    def verify(self):
        self.write('cmp.tsv', self.cmp)
        self.write('timing.tsv', self.timing)
        with patch.object(wet, 'WIDE_LOADS', self.loads):
            return wet.verify_wide_pending(self.root)

    def test_complete_native_shaped_wide_role(self):
        result = self.verify()
        self.assertEqual(result['advisory'], wet.PD)
        self.assertEqual(result['timing_count'], 48)
        self.assertEqual(result['direct_physical_Q_load_counts'], {wet.P: 1, wet.PD: 5})

    def test_active_enable_or_changed_synchronous_clear_is_rejected(self):
        original = self.cmp.copy()
        for pin in ('ENA', 'SCLR'):
            with self.subTest(pin=pin):
                self.cmp = [(*r[:9], 99, 0, 'changed', 'changed') if r[0]=='IN' and r[1]==wet.P and r[4]==pin else r
                            for r in original]
                with self.assertRaisesRegex(ValueError, 'different physical wide reset input driver or polarity'):
                    self.verify()

    def test_internal_scope_name_alone_does_not_authorize_new_load(self):
        self.timing.append(('OUTFAN', wet.PD, wet.WAVE_REG + 'unreviewed_local_load'))
        with self.assertRaisesRegex(ValueError, 'unreviewed complete wide reset terminal inventory'):
            self.verify()

    def test_bad_numeric_role_and_async_census_rejected(self):
        original = self.timing.copy()
        for tag in ('TIMING', 'ASYNC'):
            with self.subTest(tag=tag):
                i = next(i for i, row in enumerate(original) if row[0] == tag)
                self.timing = original.copy()
                row = original[i]
                self.timing[i] = (*row[:-2], '-0.001', row[-1]) if tag == 'TIMING' else (*row[:-1], 1)
                with self.assertRaisesRegex(ValueError, 'negative or malformed timing path|async physical endpoints incomplete'):
                    self.verify()

    def test_advisory_requires_exact_canonical_source_and_no_waiver(self):
        original, copy = self.root/'managed', self.root/'copy'
        leaf = 'dreamcast/fes_dreamcast_aica_wave_service.sv'
        data = b'fixture wave reset source'
        sha = hashlib.sha256(data).hexdigest()
        record = {'source_inputs': {wet.WIDE_SVC_SOURCE: sha}}
        cols = ['Register Name', 'Register Location', 'Number of Endpoints', 'Waived']
        row = [wet.PD, '(85, 26)', wet.WIDE_DRC_COUNT, '']
        for d in (original, copy):
            project = d / wet.PROJECT
            for f, payload in ((wet.WIDE_DRC, wet.PD.encode()), (leaf, data)):
                p = project/f
                p.parent.mkdir(parents=True, exist_ok=True)
                p.write_bytes(payload)
        with patch.object(wet, 'WIDE_SVC_SHA', sha), patch.object(wet.machine_findings, 'table', return_value=(cols, [row])):
            self.assertEqual(wet.wide_pending_advisory(original, copy, record)['row'], row)
            row[-1] = 'yes'
            with self.assertRaisesRegex(ValueError, 'unreviewed or waived'):
                wet.wide_pending_advisory(original, copy, record)
            row[-1] = ''
            (copy / wet.PROJECT / leaf).write_bytes(b'different source')
            with self.assertRaisesRegex(ValueError, 'changed wide reset pending source function'):
                wet.wide_pending_advisory(original, copy, record)
