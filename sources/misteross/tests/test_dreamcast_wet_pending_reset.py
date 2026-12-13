"""Asset-free wide pending-reset gates; native receipts are replayed separately."""
import hashlib
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import wet_reset as wet


class WetPendingResetTests(unittest.TestCase):
    def test_combined_reset_feedback_is_only_on_the_original(self):
        loads, outputs, clear_copy, site = wet.wide_layout_roles(wet.COMBINED_LAYOUT)
        self.assertEqual((loads[wet.P][0], loads[wet.PD][0], site), (2, 9433, '(79, 27)'))
        self.assertFalse(clear_copy)
        self.assertEqual(set(outputs), {wet.P, wet.PD})
        self.assertEqual(wet.COMBINED_DATA & {wet.P, wet.PD}, {wet.P, wet.PD})
        self.assertEqual(len(wet.COMBINED_INPUTS), 22)
        for feedback in ({wet.P}, {wet.PD}, {wet.P,wet.PD,wet.F}):
            edges = {(wet.P, 'in'): wet.COMBINED_INPUTS, (wet.PD, 'in'): wet.COMBINED_INPUTS,
                     (wet.P, 'out'): feedback}
            with self.assertRaisesRegex(ValueError, 'unexpected combined reset'):
                wet.verify_reset_cones(edges, combined=True, wide_pending=True, hps_only=True)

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

    def test_replicated_clear_layout_requires_native_pending_pair_geometry(self):
        shared = {wet.WAVE_REG + f'common[{i}]' for i in range(4215)}
        terminals = {wet.P: shared | {wet.P, wet.PD},
                     wet.PD: shared | {wet.WAVE_REG + f'copy_only[{i}]' for i in range(5388)}}
        luts = {wet.P: [
            ('group|i1916~0', 'DATAD'), ('storeq|i1223~0', 'DATAA'),
            ('i14~0', 'DATAC'), ('storeq|accept_post~0', 'DATAF')],
            wet.PD: [('storeq|snoop~2xsyn', 'DATAC'), ('audio_muted~0', 'DATAD')]}
        cmp = []
        timing = []
        existing_load = wet.WAVE_REG + 'accepted_load'
        for row in self.cmp:
            tag, role, *fields = row
            if tag == 'REG':
                cmp.append((*row[:-1], 'FF_X88_Y25_N2' if role == wet.P else 'FF_X88_Y25_N1'))
            elif tag == 'QCOUNT':
                cmp.append((*row[:-1], len(luts[role])))
                cmp.extend(('QEDGE', role, 0, 100+i, i, wet.WAVE_REG+leaf, 'LCELL_COMB', pin)
                           for i, (leaf, pin) in enumerate(luts[role]))
            elif tag != 'QEDGE':
                cmp.append(row)
        for row in self.timing:
            tag, *fields = row
            if tag == 'OUTFAN':
                continue
            if tag == 'PIN_ROOT' and fields[-1] == wet.F:
                row = (*row[:-1], wet.F_COPY)
            if tag == 'TIMING':
                if fields[1] == 'outgoing':
                    row = tuple((v.replace(existing_load, wet.WAVE_REG + 'common[0]') if isinstance(v, str) else v)
                                for v in row)
                row = (*row[:-2], '1.283' if fields[3] == 'setup' else '0.148', row[-1])
            timing.append(row)
        timing[:0] = [('OUTFAN', role, node) for role, nodes in terminals.items() for node in sorted(nodes)]
        census = {role: (len(nodes), hashlib.sha256(('\n'.join(sorted(nodes))+'\n').encode()).hexdigest())
                  for role, nodes in terminals.items()}

        def verify(cmp_rows=cmp, timing_rows=timing):
            self.write('cmp.tsv', cmp_rows)
            self.write('timing.tsv', timing_rows)
            with patch.object(wet, 'REPLICATED_CLEAR_LOADS', census):
                return wet.verify_wide_pending(self.root, layout=wet.REPLICATED_CLEAR_LAYOUT)

        result = verify()
        self.assertEqual(result['direct_physical_Q_load_counts'], {wet.P: 4, wet.PD: 2})
        self.assertEqual({k: v['count'] for k, v in result['terminal_loads'].items()}, {wet.P: 4217, wet.PD: 9603})
        self.assertEqual(result['minimum_ns'], {'setup': '1.283', 'hold': '0.148'})

        wrong_site = [(*row[:-1], 'FF_X89_Y25_N1') if row[:2] == ('REG', wet.PD) else row for row in cmp]
        with self.assertRaisesRegex(ValueError, 'placement differs'):
            verify(cmp_rows=wrong_site)
        loose_q = [(*row[:-3], wet.WAVE_REG + 'unreviewed', *row[-2:])
                   if row[0:2] == ('QEDGE', wet.PD) and row[-3].endswith('audio_muted~0') else row for row in cmp]
        with self.assertRaisesRegex(ValueError, 'unreviewed direct wide reset Q load'):
            verify(cmp_rows=loose_q)
        root = ('PIN_ROOT', wet.PD, wet.PD + '|sclr', wet.F_COPY)
        self.assertIn(root, timing)
        for wrong in ([row for row in timing if row != root],
                      [(*row[:-1], wet.F) if row == root else row for row in timing]):
            with self.assertRaisesRegex(ValueError, 'unexpected physical clock or synchronous-clear roots'):
                verify(timing_rows=wrong)
        with self.assertRaisesRegex(ValueError, 'terminal redistribution differs'):
            verify(timing_rows=[row for row in timing if row != ('OUTFAN', wet.P, wet.PD)])
        with self.assertRaisesRegex(ValueError, 'unreviewed complete wide reset terminal inventory'):
            verify(timing_rows=timing + [('OUTFAN', wet.PD, wet.WAVE_REG + 'unreviewed_local_load')])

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
            row[1:3] = ['(88, 25)', '9539']
            self.assertEqual(wet.wide_pending_advisory(original, copy, record)['layout'],
                             wet.REPLICATED_CLEAR_LAYOUT)
            for loc, count in (('(89, 25)', '9539'), ('(88, 25)', '9538')):
                row[1:3] = [loc, count]
                with self.subTest(location=loc, endpoints=count), self.assertRaisesRegex(ValueError, 'unreviewed or waived'):
                    wet.wide_pending_advisory(original, copy, record)
            row[1:3] = ['(88, 25)', '9539']
            (copy / wet.PROJECT / leaf).write_bytes(b'different source')
            with self.assertRaisesRegex(ValueError, 'changed wide reset pending source function'):
                wet.wide_pending_advisory(original, copy, record)

    def test_direct_clear_layout_joins_exact_site_q_roles_and_scope(self):
        cmp_rows = []
        for row in self.cmp:
            tag, role, *fields = row
            if tag == 'REG':
                cmp_rows.append((*row[:-1], 'FF_X84_Y25_N38' if role == wet.P else 'FF_X84_Y25_N37'))
            elif tag == 'QCOUNT':
                keys = wet.DIRECT_CLEAR_Q[role]
                cmp_rows.append((*row[:-1], len(keys)))
                cmp_rows.extend(('QEDGE', role, 0, 100+i, i, *edge) for i, edge in enumerate(sorted(keys)))
            elif tag != 'QEDGE':
                cmp_rows.append(row)

        def verify(cmp=cmp_rows, timing=self.timing):
            self.write('cmp.tsv', cmp)
            self.write('timing.tsv', timing)
            with patch.object(wet, 'DIRECT_CLEAR_LOADS', self.loads):
                return wet.verify_wide_pending(self.root, layout=wet.DIRECT_CLEAR_LAYOUT)

        result = verify()
        self.assertEqual(result['timing_count'], 48)
        self.assertEqual(result['direct_physical_Q_load_counts'], {wet.P: 1, wet.PD: 3})
        wrong_site = [(*r[:-1], 'FF_X83_Y25_N37') if r[:2] == ('REG', wet.PD) else r for r in cmp_rows]
        with self.assertRaisesRegex(ValueError, 'placement differs'):
            verify(cmp=wrong_site)
        wrong_clear = [(*r[:-1], wet.F_COPY) if r[0] == 'PIN_ROOT' and r[-1] == wet.F else r
                       for r in self.timing]
        with self.assertRaisesRegex(ValueError, 'synchronous-clear roots'):
            verify(timing=wrong_clear)
        changed_terminal = [(*r[:-1], wet.WAVE_REG + 'unreviewed')
                            if r[:2] == ('OUTFAN', wet.PD) and r[-1].endswith('another_load') else r
                            for r in self.timing]
        with self.assertRaisesRegex(ValueError, 'unreviewed complete wide reset terminal inventory'):
            verify(timing=changed_terminal)

    def test_direct_clear_advisory_binds_full_row(self):
        original, copy = self.root/'managed', self.root/'copy'
        leaf = 'dreamcast/fes_dreamcast_aica_wave_service.sv'
        source = b'exact fixture wave reset source'
        digest = hashlib.sha256(source).hexdigest()
        for directory in (original, copy):
            for name, data in ((wet.WIDE_DRC, wet.PD.encode()), (leaf, source)):
                path = directory/wet.PROJECT/name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(data)
        columns = ['Register Name', 'Register Location', 'Number of Endpoints', 'Endpoint Centroid',
                   'Average Distance of Endpoints to Centroid', 'Total Distance of Endpoints to Centroid', 'Waived']
        row = list(wet.DIRECT_CLEAR_DRC)
        record = {'source_inputs': {wet.WIDE_SVC_SOURCE: digest}}
        with patch.object(wet, 'WIDE_SVC_SHA', digest), patch.object(wet.machine_findings, 'table', return_value=(columns, [row])):
            self.assertEqual(wet.wide_pending_advisory(original, copy, record)['layout'], wet.DIRECT_CLEAR_LAYOUT)
            for column, value in ((1, '(85, 25)'), (2, '9950'), (3, '(103, 21)'), (4, '17'), (5, '168216'), (6, 'Yes')):
                before, row[column] = row[column], value
                with self.subTest(column=column), self.assertRaisesRegex(ValueError, 'unreviewed or waived'):
                    wet.wide_pending_advisory(original, copy, record)
                row[column] = before

    def test_city_reset_exact_roots_feedback_and_controller_copy(self):
        names = wet.CITY_INPUTS
        self.assertEqual(len(names),28)
        self.assertTrue(wet.pending_roots(names, True))
        self.assertFalse(wet.pending_roots(names, False))
        self.assertFalse(wet.pending_roots(wet.LOGICAL_PEND_INPUTS, True))
        for name in names:
            self.assertFalse(wet.pending_roots(names - {name}, True))
        replacements = {wet.CITY_CONTROLLER_COPY:wet.G+'controller_sync[1]~OTHER',
                        wet.PD:wet.P+'~DUPLICATE_1',
                        wet.WAVE_REG+'bridge|host_state.IDLE~LRTM':wet.WAVE_REG+'bridge|host_state.IDLE'}
        for name,other in replacements.items():
            with self.subTest(name=name):
                self.assertFalse(wet.pending_roots((names-{name})|{other}, True))
        self.assertEqual(wet.wide_terminal_digest(wet.PENDING_NODES),wet.CITY_WIDE_LOADS[wet.P])
        self.assertEqual(wet.wide_layout_roles(wet.CITY_WIDE_LAYOUT),
                         (wet.CITY_WIDE_LOADS,wet.CITY_WIDE_Q,False,wet.CITY_WIDE_DRC[1]))

    def test_road_reset_uses_the_original_for_mute_and_copy_for_group_seal(self):
        names = wet.ROAD_INPUTS
        self.assertTrue(wet.pending_roots(names, False, True))
        self.assertFalse(wet.pending_roots(names, True))
        self.assertFalse(wet.pending_roots(wet.CITY_INPUTS, False, True))
        for n in names:
            with self.subTest(root=n):
                self.assertFalse(wet.pending_roots(names-{n}, False, True))
        seal = wet.WAVE_REG+'group|sealed'
        self.assertEqual(wet.wide_terminal_digest({wet.P,wet.PD,seal,seal+'~DUPLICATE'}),
                         wet.ROAD_WIDE_LOADS[wet.PD])
        self.check_seal_and_mute(wet.ROAD_WIDE_LAYOUT, wet.ROAD_WIDE_SITES, wet.ROAD_WIDE_Q)

    def test_opb_original_only_drives_group_seal(self):
        names = wet.OPB_INPUTS
        self.assertTrue(wet.pending_roots(names, False, opb=True))
        self.assertFalse(wet.pending_roots(names, True, opb=True))
        self.assertFalse(wet.pending_roots(names, False, road=True))
        for name in wet.OPB_INPUT_COPIES:
            changed = (names - {name+'~DUPLICATE'}) | {name}
            with self.subTest(root=name):
                self.assertFalse(wet.pending_roots(changed, False, opb=True))
        seal = wet.WAVE_REG+'group|sealed'
        self.assertEqual(wet.wide_terminal_digest({seal,seal+'~DUPLICATE'}), wet.OPB_WIDE_LOADS[wet.P])
        self.assertEqual({name for name, _, _ in wet.OPB_WIDE_Q[wet.PD]},
                         {wet.WAVE_REG+'audio_muted~0', wet.WAVE_REG+'i14~0'})
        self.check_seal_and_mute(wet.OPB_WIDE_LAYOUT, wet.OPB_WIDE_SITES, wet.OPB_WIDE_Q)

    def check_seal_and_mute(self, layout, sites, loads):
        cmp = []
        for r in self.cmp:
            if r[0]=='REG':
                cmp.append((*r[:-1],sites[r[1]]))
            elif r[0]=='QCOUNT':
                q = loads[r[1]]
                cmp.append((*r[:-1],len(q)))
                cmp.extend(('QEDGE',r[1],0,100+i,i,*leaf) for i,leaf in enumerate(sorted(q)))
            elif r[0]!='QEDGE':
                cmp.append(r)
        path=self.root/'cmp.tsv'
        text=''.join('\t'.join(map(str,row))+'\n' for row in cmp)
        path.write_text(text)
        wet.wide_cmp(path,layout=layout)
        for old,new in ((sites[wet.P],'FF_X88_Y25_N20'),('audio_muted~0','audio_muted~1'),
                        ('group|i1916~1','group|i1916~0'),('DATAE','DATAB')):
            self.assertIn(old,text)
            path.write_text(text.replace(old,new))
            with self.assertRaises(ValueError):
                wet.wide_cmp(path,layout=layout)

    def test_city_reset_rejects_a_different_fit_even_with_expected_advisory_name(self):
        for root in (self.root/'original',self.root/'copy'):
            report = root/wet.PROJECT/wet.WIDE_DRC
            report.parent.mkdir(parents=True)
            report.write_text('; '+' ; '.join(wet.CITY_WIDE_DRC)+' ;')
        with self.assertRaisesRegex(ValueError,'wrong City pending DRC'):
            wet.wide_pending_advisory(self.root/'original',self.root/'copy',{},city=True)
        with self.assertRaisesRegex(ValueError,'wrong OPB pending DRC'):
            wet.wide_pending_advisory(self.root/'original',self.root/'copy',{},opb=True)

    def test_b99d_direct_copy_not_replicated_and_disjoint_arm_partition(self):
        caller = wet.G + 'console|aica|cpu|fixture'
        cmp = []
        timing = self.timing.copy()
        for r in self.cmp:
            if r[0] == 'REG':
                cmp.append((*r[:-1], wet.B99D_WIDE_SITES[r[1]]))
            elif r[0] == 'QCOUNT':
                q = wet.B99D_WIDE_Q[r[1]]
                cmp.append((*r[:-1], len(q)))
                cmp.extend(('QEDGE', r[1], 0, 100+i, i, *leaf) for i, leaf in enumerate(sorted(q)))
            elif r[0] != 'QEDGE':
                cmp.append(r)
        timing.extend(('OUTFAN', wet.P, v) for v in (wet.P,wet.PD,caller))
        loads = {role: wet.wide_terminal_digest({r[-1] for r in timing if r[:2]==('OUTFAN',role)})
                 for role in wet.PENDING_NODES}
        def verify(c=cmp,t=timing):
            self.write('cmp.tsv', c)
            self.write('timing.tsv', t)
            with patch.object(wet,'B99D_WIDE_LOADS',loads), patch.object(
                    wet,'B99D_WIDE_ORIGINAL_ONLY',wet.wide_terminal_digest({wet.P,wet.PD,caller})):
                return wet.verify_wide_pending(self.root, layout=wet.B99D_WIDE_LAYOUT)
        self.assertEqual(verify()['direct_physical_Q_load_counts'],{wet.P:2,wet.PD:2})
        for rejected, pattern in (
            ([r for r in timing if r != ('OUTFAN',wet.P,caller)] +
                [('OUTFAN',wet.P,wet.G+'console|aica|cpu|different')], 'original terminal redistribution'),
            ([(r[:-1]+(wet.F_COPY,)) if r[0]=='PIN_ROOT' and r[-1]==wet.F else r for r in timing],
             'synchronous-clear roots'),
            (timing[:-1], 'original terminal redistribution'),
        ):
            with self.subTest(pattern=pattern), self.assertRaisesRegex(ValueError,pattern):
                verify(t=rejected)
        changed = [(*r[:-1],'FF_X85_Y26_N54') if r[:2]==('REG',wet.P) else r for r in cmp]
        with self.assertRaisesRegex(ValueError,'unknown b99d pending pair FF sites'):
            verify(c=changed)

    def test_b99d_advisory_binds_unwaived_table_copies_and_consumer_sources(self):
        from boards.de25nano.dreamcast.wet_pvr_reset import TMC_COLUMNS

        original, copy = self.root / 'managed', self.root / 'copy'
        names = {wet.WIDE_SVC_SOURCE, *wet.B99D_WIDE_SOURCES}
        payloads = {name: name.encode() for name in names}
        digests = {name: hashlib.sha256(data).hexdigest() for name, data in payloads.items()}
        sources = {name: digests[name] for name in wet.B99D_WIDE_SOURCES}
        record = {'source_inputs': digests.copy()}
        row = list(wet.B99D_WIDE_DRC)

        def write_reports(count=1, waived=0):
            drc = (f'; TMC-20602 - Registers with High Timing Path Endpoint Tension ; Low ; {count} ; {waived} ;\n'
                   f'; {wet.PD} ;\n').encode()
            for root in (original, copy):
                project = root / wet.PROJECT
                path = project / wet.WIDE_DRC
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(drc)
                for name, data in payloads.items():
                    leaf = project / 'dreamcast' / Path(name).name
                    leaf.parent.mkdir(exist_ok=True)
                    leaf.write_bytes(data)

        write_reports()
        with patch.object(wet, 'WIDE_SVC_SHA', digests[wet.WIDE_SVC_SOURCE]), \
                patch.object(wet, 'B99D_WIDE_SOURCES', sources), \
                patch.object(wet.machine_findings, 'table', return_value=(TMC_COLUMNS, [row])):
            selected = wet.wide_pending_advisory(original, copy, record)
            self.assertEqual(selected['layout'], wet.B99D_WIDE_LAYOUT)
            self.assertEqual(selected['reviewed_consumer_sources_sha256'], sources)

            for count, waived in ((2, 0), (1, 1)):
                write_reports(count, waived)
                with self.subTest(count=count, waived=waived), self.assertRaisesRegex(
                        ValueError, 'complete unwaived TMC inventory'):
                    wet.wide_pending_advisory(original, copy, record)

            write_reports()
            target = copy / wet.PROJECT / wet.WIDE_DRC
            target.write_bytes(target.read_bytes() + b'\n')
            with self.assertRaisesRegex(ValueError, 'copied DRC differs'):
                wet.wide_pending_advisory(original, copy, record)

            write_reports()
            changed = next(iter(sources))
            record['source_inputs'][changed] = '0' * 64
            with self.assertRaisesRegex(ValueError, 'changed b99d wide reset consumer source'):
                wet.wide_pending_advisory(original, copy, record)

            record['source_inputs'][changed] = digests[changed]
            (copy / wet.PROJECT / 'dreamcast' / Path(changed).name).write_bytes(b'different source')
            with self.assertRaisesRegex(ValueError, 'changed b99d wide reset consumer source'):
                wet.wide_pending_advisory(original, copy, record)
