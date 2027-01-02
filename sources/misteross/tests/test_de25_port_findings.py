"""MiSTer port signoff tables (scanout/machine_findings.py PORT_POLICY)."""
from pathlib import Path
import tempfile
import re
import unittest

from boards.de25nano.scanout import machine_findings as m

E = 'soc_inst|subsys_periph|fes_scanout|fes_scanout|'
LOOP = ('Status: Failed\n'
        '; TMC-20017 - Loops Detected ; High ; 1 ;\n'
        '; TMC-20017 - Loops Detected ;\n'
        '; Starting node ; Loop size ; Waived ;\n'
        '; %s ; 137 ; ;\n')


class PortTableTests(unittest.TestCase):
    def table(self, text):
        self.text = text

    BASIS = ('version = 1\n[[basis]]\nrule = "TMC-20017"\nname = "loop"\ncount = 1\n'
             'match = { 0 = \'%s\', 1 = \'\\d+\' }\nqualifier = "reviewed"\n')

    def test_a_port_basis_admits_its_own_rows_inside_emu(self):
        self.table(self.BASIS % '<emu>mycore\\|lc\\|combout')
        drc = LOOP % (E + 'emu|mycore|lc|combout')
        entries = m.review(drc, '', m.port_bases('mister.demo', self.text), m.PORT_POLICY)
        self.assertEqual([(e['id'], e['groups'][0]['rows'], e['basis']) for e in entries],
                         [('TMC-20017', 1, m.PORT_POLICY)])

    def test_a_port_basis_cannot_name_nodes_outside_emu(self):
        self.table(self.BASIS % (m.re.escape(E) + 'scaler\\|lc\\|combout'))
        drc = LOOP % (E + 'scaler|lc|combout')
        with self.assertRaisesRegex(m.BuildError, 'inside emu'):
            m.review(drc, '', m.port_bases('mister.demo', self.text), m.PORT_POLICY)

    PIPELINE = ('Status: Failed\n'
                '; FLP-40006 - Pipelining Registers That Might Be Recoverable ; Low ; 1 ;\n'
                '; FLP-40006 - Pipelining Registers That Might Be Recoverable ;\n'
                '; Bus Name ; Recommended Pipelining Stage Adjustment ; '
                'Minimum Average Slack of One Bit Across Bus ; Bus Width ; Waived ;\n'
                '; %s ; -1 ; 45.92 ; 28 ; ;\n')
    PIPELINE_BASIS = ('version = 1\n[[basis]]\nrule = "FLP-40006"\nname = "bus"\ncount = 1\n'
                      'match = { 0 = \'%s\' }\nqualifier = "reviewed"\n')

    def test_a_port_basis_names_a_bus_inside_emu(self):
        self.table(self.PIPELINE_BASIS % '<emu>mycore\\|bits')
        entries = m.review(self.PIPELINE % (E + 'emu|mycore|bits'), '', m.port_bases('mister.demo', self.text), m.PORT_POLICY)
        self.assertEqual([(e['id'], e['groups'][0]['rows']) for e in entries], [('FLP-40006', 1)])
        self.table(self.PIPELINE_BASIS % (m.re.escape(E) + 'scaler\\|bits'))
        with self.assertRaisesRegex(m.BuildError, 'inside emu'):
            m.review(self.PIPELINE % (E + 'scaler|bits'), '', m.port_bases('mister.demo', self.text), m.PORT_POLICY)

    SMALL_RAM = ('Status: Failed\n'
                 '; FLP-10000 - Physical RAM with Utilization Below Threshold ; Medium ; 1 ;\n'
                 '; FLP-10000 - Physical RAM with Utilization Below Threshold ;\n'
                 '; Physical RAM Location ; Physical RAM Usage Bits ; Physical RAM Usage Percentage ; '
                 'Logical RAM Name ; Waived ;\n'
                 '; M20K_X12_Y40_N0 ; 256 ; 1.25 ; %s ; ;\n')
    SMALL_RAM_BASIS = ('version = 1\n[[basis]]\nrule = "FLP-10000"\nname = "ram"\ncount = 1\n'
                       'match = { 3 = \'%s\' }\nqualifier = "reviewed"\n')

    def test_a_port_basis_names_a_small_ram_inside_emu(self):
        self.table(self.SMALL_RAM_BASIS % '<emu>mycore\\|ram\\|.*')
        drc = self.SMALL_RAM % (E + 'emu|mycore|ram|altera_syncram_impl1|ALTERA_SYNCRAM')
        entries = m.review(drc, '', m.port_bases('mister.demo', self.text), m.PORT_POLICY)
        self.assertEqual([(e['id'], e['groups'][0]['rows']) for e in entries], [('FLP-10000', 1)])
        self.table(self.SMALL_RAM_BASIS % (m.re.escape(E) + 'scaler\\|.*'))
        with self.assertRaisesRegex(m.BuildError, 'inside emu'):
            m.review(self.SMALL_RAM % (E + 'scaler|store'), '', m.port_bases('mister.demo', self.text), m.PORT_POLICY)

    TENSION = ('Status: Failed\n'
               '; TMC-20602 - Registers with High Timing Path Endpoint Tension ; Low ; %d ;\n'
               '; TMC-20602 - Registers with High Timing Path Endpoint Tension ;\n'
               '; Register Name ; Register Location ; Number of Endpoints ; Endpoint Centroid ; '
               'Average Distance of Endpoints to Centroid ; Total Distance of Endpoints to Centroid (Tension) ; '
               'Waived ;\n')
    TENSION_ROW = '; %s ; (57, 35) ; 11297 ; (75, 25) ; 28 ; 325383 ; ;\n'
    TENSION_BASIS = ('version = 1\n[[basis]]\nrule = "TMC-20602"\nname = "tension"\n'
                     'match = { 0 = \'%s\' }\nqualifier = "reviewed"\n')

    def test_shell_tension_covers_only_the_ddram_read_ready_register_once(self):
        from boards.de25nano.mister_shell import signoff_bases as shell
        name = E + 'ddram|ddram_dout_ready'
        row = self.TENSION_ROW % name
        [entry] = m.review(self.TENSION % 1 + row, '', shell.BASES, m.PORT_POLICY)
        self.assertEqual([(g['name'], g['rows']) for g in entry['groups']], [('ddram-read-ready-tension', 1)])
        for other in (E + 'ddram|ddram_busy', E + 'emu|ddram|ddram_dout_ready', name + '_next'):
            with self.subTest(other=other), self.assertRaisesRegex(m.BuildError, 'matches 0 bases'):
                m.review(self.TENSION % 1 + self.TENSION_ROW % other, '', shell.BASES, m.PORT_POLICY)
        with self.assertRaisesRegex(m.BuildError, 'covers 2 rows'):
            m.review(self.TENSION % 2 + row + row, '', shell.BASES, m.PORT_POLICY)

    def test_a_tension_basis_names_registers_inside_emu_without_a_count(self):
        self.table(self.TENSION_BASIS % '<emu>mycore\\|pc\\[\\d+\\]')
        for rows in (1, 3):
            drc = self.TENSION % rows + ''.join(self.TENSION_ROW % (E + 'emu|mycore|pc[%d]' % i) for i in range(rows))
            entries = m.review(drc, '', m.port_bases('mister.demo', self.text), m.PORT_POLICY)
            self.assertEqual([(e['id'], e['groups'][0]['rows']) for e in entries], [('TMC-20602', rows)])
        drc = self.TENSION % 1 + self.TENSION_ROW % (E + 'emu|mycore|sp')
        with self.assertRaisesRegex(m.BuildError, 'matches 0 bases'):
            m.review(drc, '', m.port_bases('mister.demo', self.text), m.PORT_POLICY)
        self.table(self.TENSION_BASIS % (m.re.escape(E) + 'scaler\\|acc'))
        with self.assertRaisesRegex(m.BuildError, 'inside emu'):
            m.review(self.TENSION % 1 + self.TENSION_ROW % (E + 'scaler|acc'), '', m.port_bases('mister.demo', self.text),
                     m.PORT_POLICY)

    def test_only_tension_and_pipelining_may_leave_out_their_count(self):
        self.table(self.BASIS.replace('count = 1\n', '') % '<emu>x')
        with self.assertRaisesRegex(m.BuildError, 'basis fields'):
            m.port_bases('mister.demo', self.text)
        # A pipelining hint present in some fits only: none, or one, row.
        self.table(self.PIPELINE_BASIS.replace('count = 1\n', '') % '<emu>mycore\\|bits')
        [basis] = m.port_bases('mister.demo', self.text)
        self.assertIsNone(basis['count'])
        [entry] = m.review(self.PIPELINE % (E + 'emu|mycore|bits'), '', m.port_bases('mister.demo', self.text), m.PORT_POLICY)
        self.assertEqual(entry['groups'][0]['rows'], 1)

    def test_a_port_basis_may_name_the_fewest_rows_some_fits_report(self):
        self.table(self.BASIS.replace('count = 1\n', 'count = 2\nminimum = 1\n') % '<emu>mycore\\|lc\\|combout')
        [basis] = m.port_bases('mister.demo', self.text)
        self.assertEqual((basis['count'], basis['minimum']), (2, 1))
        [entry] = m.review(LOOP % (E + 'emu|mycore|lc|combout'), '', [basis], m.PORT_POLICY)
        self.assertEqual(entry['groups'][0]['rows'], 1)
        two = ('Status: Failed\n; TMC-20017 - Loops Detected ; High ; 3 ;\n; TMC-20017 - Loops Detected ;\n'
               '; Starting node ; Loop size ; Waived ;\n' + '; %s ; 137 ; ;\n' % (E + 'emu|mycore|lc|combout') * 3)
        with self.assertRaisesRegex(m.BuildError, 'covers 3 rows, reviewed 1..2'):
            m.review(two, '', [basis], m.PORT_POLICY)
        for minimum in ('-1', '2', '"1"', 'true'):
            with self.subTest(minimum=minimum):
                self.table(self.BASIS.replace('count = 1\n', 'count = 2\nminimum = %s\n' % minimum) % '<emu>x')
                with self.assertRaisesRegex(m.BuildError, 'minimum is a whole number below its count'):
                    m.port_bases('mister.demo', self.text)

    def test_a_port_basis_may_cover_a_row_some_fits_leave_out(self):
        self.table(self.BASIS.replace('count = 1\n', 'count = 1\nminimum = 0\n') % '<emu>mycore\\|lc\\|combout')
        [basis] = m.port_bases('mister.demo', self.text)
        self.assertEqual((basis['count'], basis['minimum']), (1, 0))
        rest = m.advisory('TMC-20017', 'rest', 0, m.re.escape(E + 'other'), 'test')
        report = ('Status: Failed\n; TMC-20017 - Loops Detected ; High ; %d ;\n; TMC-20017 - Loops Detected ;\n'
                  '; Starting node ; Loop size ; Waived ;\n')
        row, other = '; %s ; 137 ; ;\n' % (E + 'emu|mycore|lc|combout'), '; %s ; 137 ; ;\n' % (E + 'other')
        for rows, covered in ((other, 0), (row + other, 1)):
            [entry] = m.review(report % rows.count('\n') + rows, '', [basis, rest], m.PORT_POLICY)
            self.assertEqual(entry['groups'][0]['rows'], covered)
        with self.assertRaisesRegex(m.BuildError, 'covers 2 rows, reviewed 0..1'):
            m.review(report % 3 + row * 2 + other, '', [basis, rest], m.PORT_POLICY)

    def test_a_port_table_needs_exact_counts_and_its_version(self):
        for text, message in ((self.BASIS.replace('count = 1', 'count = 0') % '<emu>x', 'exact and positive'),
                              (self.BASIS.replace('version = 1', 'version = 2') % '<emu>x', 'version 1'),
                              (self.BASIS.replace('qualifier = "reviewed"', 'qualifier = " "') % '<emu>x',
                               'no qualifier')):
            with self.subTest(message=message):
                self.table(text)
                with self.assertRaisesRegex(m.BuildError, message):
                    m.port_bases('mister.demo', self.text)

    def test_a_port_without_a_table_has_no_bases(self):
        with tempfile.TemporaryDirectory() as directory:
            self.assertIsNone(m.port_table_bytes(directory))
            (Path(directory) / m.PORT_TABLE).parent.mkdir()
            (Path(directory) / m.PORT_TABLE).write_text(self.BASIS % '<emu>x')
            self.assertEqual(len(m.port_bases('mister.demo', m.port_table_bytes(directory))), 1)
            (Path(directory) / m.PORT_TABLE).unlink()
            (Path(directory) / m.PORT_TABLE).symlink_to('/dev/null')
            with self.assertRaisesRegex(m.BuildError, 'is a link'):
                m.port_table_bytes(directory)
        with self.assertRaisesRegex(m.BuildError, 'no reviewed table'):
            m.port_bases('mister.other', None)
        with self.assertRaisesRegex(m.BuildError, 'not a MiSTer port'):
            m.port_bases('fes.spectrum', self.BASIS % '<emu>x')


class PortFindingsTests(unittest.TestCase):
    """The review reads the table the build copied into its project, checked against the record."""

    def run_findings(self, copy, digest, synthesis='Quartus Prime Synthesis was successful.\n', *,
                     core_id='mister.demo', drc='Status: Passed\n'):
        import hashlib
        import json
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory) / 'out'
            project = output / 'combined/hps/project'
            (project / 'fes_mailbox').mkdir(parents=True)
            (output / m.SDC).write_text('')
            if synthesis is not None:
                (output / m.SYNTHESIS).parent.mkdir()
                (output / m.SYNTHESIS).write_text(synthesis)
            if copy is not None:
                (output / m.PORT_TABLE_COPY).write_text(copy)
            shell = m.table_module(m.PORT_SHELL_TABLE, 'de25_mister_shell_signoff_bases')
            inputs = dict(shell.SOURCES)
            inputs[shell.TABLE] = hashlib.sha256((m.HERE.parents[2] / shell.TABLE).read_bytes()).hexdigest()
            record = {'parameters': {'core_id': core_id, 'signoff_findings_review_policy': m.PORT_POLICY,
                                     'port_signoff_sha256': digest},
                      'source_inputs': inputs}
            (Path(directory) / 'build-inputs.json').write_text(json.dumps(record))
            return m.findings(output, drc)

    def test_ddram_command_mapping_follows_the_recorded_port(self):
        import hashlib
        table = 'version = 1\n'
        digest = hashlib.sha256(table.encode()).hexdigest()
        node = E + 'ddram|cmd_fifo|memory_rtl_0|auto_generated|altera_syncram_impl1|ALTERA_SYNCRAM'

        def findings(core_id, rows):
            drc = (f'; FLP-10000 - RAM usage ; Medium ; {len(rows)} ; 0 ; area ;\n'
                   'Status: Failed\n; FLP-10000 - RAM usage ;\n'
                   '; Physical RAM Location ; Physical RAM Usage Bits ; Physical RAM Usage Percentage ; '
                   'Logical RAM Name ; Waived ;\n' +
                   ''.join(f'; M20K_X29_Y{35+i}_N0 ; {bits} ; {pct} ; {path} ; {waiver} ;\n'
                           for i, (bits, pct, path, waiver) in enumerate(rows)))
            return self.run_findings(table, digest, core_id=core_id, drc=drc)

        wide = (416, '2', node, '')
        narrow = (384, '1.9', node, '')
        for port, expected, other in (('mister.megacd', wide, narrow), ('mister.saturn', wide, narrow),
                                      ('mister.fes-pce', narrow, wide), ('mister.megacd-test', narrow, wide),
                                      ('mister.saturn-test', narrow, wide), ('mister.ninjakun', narrow, wide)):
            [entry] = findings(port, [expected])
            self.assertEqual(entry['violations'], 1)
            if expected == wide:
                [used] = [g for g in entry['groups'] if g['rows']]
                self.assertEqual(used['name'], f'ddram-{port.removeprefix("mister.")}-command')
            for rows in ([other], [narrow, wide], [expected, expected], [(expected[0], other[1], node, '')]):
                with self.subTest(port=port, rows=rows), self.assertRaises(m.BuildError):
                    findings(port, rows)
        for changed in ((417, '2', node, ''), (416, '2', node.replace('cmd_fifo', 'wdata_fifo'), ''),
                        (416, '2', node.replace('ddram|', 'emu|ddram|'), ''), (416, '2', node, 'yes')):
            for port in ('mister.megacd', 'mister.saturn'):
                with self.subTest(port=port, row=changed), self.assertRaises(m.BuildError):
                    findings(port, [changed])

    def test_the_copy_must_be_the_table_the_record_pinned(self):
        import hashlib
        table = 'version = 1\n'
        self.assertEqual(self.run_findings(table, hashlib.sha256(table.encode()).hexdigest()), [])
        with self.assertRaisesRegex(m.BuildError, 'not the one the record captured'):
            self.run_findings(table + '\n', hashlib.sha256(table.encode()).hexdigest())
        with self.assertRaisesRegex(m.BuildError, 'kept no copy'):
            self.run_findings(None, hashlib.sha256(table.encode()).hexdigest())

    # Lines of the Pac-Man synthesis report of 2026-12-22, paths shortened: the
    # shell's audio capture registers read as nothing on the kit.
    SHELL = 'File: /b/ip/fes_de25_mister_shell_10/synth/fes_de25_mister_shell.v Line: '
    LATE = ('    Warning (16746): Verilog HDL warning at fes_de25_mister_shell.v(602): audio_cap_csr is already '
            'implicitly declared on line 139. All attributes, including initial values will be ignored. ' + SHELL + '602\n')
    UNDRIVEN = ('    Warning (16788): Net "audio_cap_csr[31]" does not have a driver at '
                'fes_de25_mister_shell.v(139) ' + SHELL + '139\n')
    PORT = ('    Warning (16788): Net "SS_MAPB_BACK[63]" does not have a driver at ppu.sv(34) '
            'File: /b/ip/fes_de25_mister_shell_10/synth/port/rtl/ppu.sv Line: 34\n')

    def test_a_net_that_lost_its_driver_in_synthesis_is_refused(self):
        import hashlib
        table = 'version = 1\n'
        digest = hashlib.sha256(table.encode()).hexdigest()
        # Upstream cores leave unused nets undriven; those pass.
        listed = '; 16788 ; Warning ; 1     ;\n'
        self.assertEqual(self.run_findings(table, digest, self.PORT + listed), [])
        late_in_port = self.LATE.replace('/synth/', '/synth/port/')
        for text, message in ((self.LATE, '16746 .*audio_cap_csr is already implicitly declared'),
                              (late_in_port, '16746 '), (self.UNDRIVEN, '16788 Net "audio_cap_csr'),
                              (self.PORT + self.UNDRIVEN, '16788 Net "audio_cap_csr'),
                              ('; 16746 ; Warning ; 3     ;\n', '16746 listed without its message'),
                              (None, 'missing/linked synthesis report')):
            with self.subTest(text=text), self.assertRaisesRegex(m.BuildError, message):
                self.run_findings(table, digest, text)


BUS = E + 'display|control|response_data'
PIPELINE = ['Bus Name', 'Recommended Pipelining Stage Adjustment',
            'Minimum Average Slack of One Bit Across Bus', 'Bus Width', 'Waived']


def flp_report(rows):
    rule = 'FLP-40006 - Pipelining Registers That Might Be Recoverable'
    body = ''.join('; ' + ' ; '.join(row) + ' ;\n' for row in rows)
    return (f'; {rule} ; Low ; {len(rows)} ; 0 ; resource-usage ;\n'
            f'Status: FAIL\n; {rule} ;\n; ' + ' ; '.join(PIPELINE) + ' ;\n' + body)


# M20K use depends on the window mapping and whether the port uses DDRAM.
STORAGE = {'window-command-wide': 3, 'window-command-tail': 1, 'window-tag-beats': 1,
           'window-tag-last-low': 1, 'ddram-command': 1, 'ddram-write-data': 1}


class ShellStorageTests(unittest.TestCase):
    def test_only_the_reviewed_mappings_and_counts_match(self):
        shell = m.table_module(m.PORT_SHELL_TABLE, 'de25_mister_shell_signoff_window_storage')
        bases = [b for b in shell.BASES if b["rule"] == "FLP-10000"]
        suffix = "_rtl_0|auto_generated|altera_syncram_impl1|ALTERA_SYNCRAM"

        def report(rows):
            return (f"; FLP-10000 - RAM usage ; Low ; {len(rows)} ; 0 ; area ;\n"
                    "Status: Failed\n"
                    "; FLP-10000 - RAM usage ;\n"
                    "; Physical RAM Location ; Physical RAM Usage Bits ; Physical RAM Usage Percentage ; "
                    "Logical RAM Name ; Waived ;\n" +
                    "".join(f"; M20K_X65_Y{44+i}_N0 ; {bits} ; {percent} ; {E}{node}{suffix} ; ;\n"
                            for i, (bits, percent, node) in enumerate(rows)))

        wide = (80, "0.4", "window|port0|command_writedata")
        tail = (16, "0.1", "window|port0|command_writedata")
        tag = (128, "0.6", "window|tag_beats")
        mask = (32, "0.2", "window|tag_last_low_rtl")
        cmd = (384, "1.9", "ddram|cmd_fifo|memory")
        data = (1536, "7.5", "ddram|wdata_fifo|memory")
        mapped = [tail, wide, wide, wide, tag, mask, cmd, data]
        entries = m.review(report(mapped), "", bases, m.PORT_POLICY)
        self.assertEqual(entries[0]["violations"], 8)
        self.assertEqual({g["name"]: g["rows"] for g in entries[0]["groups"] if g["rows"]},
                         STORAGE)
        m.review(report([tag]), "", bases, m.PORT_POLICY)
        for extra in (wide, tail, tag, mask, cmd, data, (80, "0.4", "window|port1|command_writedata"),
                      (80, "0.4", "window|tag_beats"), (128, "0.6", "window|other")):
            with self.subTest(extra=extra), self.assertRaises(m.BuildError):
                m.review(report(mapped + [extra]), "", bases, m.PORT_POLICY)
        for bits, percent, node in (mask, cmd, data):
            for wrong in ((bits + 1, percent, node), (bits, "1.0", node), (bits, percent, "emu|" + node),
                          (bits, percent, "ddram|rdata_fifo|memory")):
                with self.subTest(wrong=wrong), self.assertRaises(m.BuildError):
                    m.review(report([wrong]), "", bases, m.PORT_POLICY)
        for changed in (report(mapped).replace(E, E + "emu|"),
                        report(mapped).replace("M20K", "MLAB"), report(mapped).replace("0.4", "0.5")):
            with self.assertRaises(m.BuildError):
                m.review(changed, "", bases, m.PORT_POLICY)

class MenuReplyHoldTests(unittest.TestCase):
    def setUp(self):
        self.shell = m.table_module(m.PORT_SHELL_TABLE, 'de25_mister_shell_signoff_menu_reply')
        self.basis = self.shell.MENU_REPLY_PIPELINE

    def test_the_menu_reply_hold_is_one_advisory_row(self):
        self.assertEqual(self.basis['rule'], 'FLP-40006')
        self.assertIsNone(self.basis['count'])
        self.assertEqual(self.basis['sdc'], ())
        self.assertEqual(self.basis['match'][1], '-1')
        self.assertEqual(self.basis['match'][3], '16')
        self.assertIn('2026-12-16', self.basis['qualifier'])
        self.assertIn('9.219', self.basis['qualifier'])
        self.assertIn(self.basis, self.shell.BASES)
        row = [BUS, '-1', '9.219', '16', '']
        [entry] = m.review(flp_report([row]), '', self.shell.BASES, m.PORT_POLICY)
        self.assertEqual(entry['id'], 'FLP-40006')
        self.assertEqual(entry['violations'], 1)
        self.assertEqual([(g['name'], g['rows']) for g in entry['groups'] if g['rows']],
                         [('min-scanout-menu-reply-hold', 1)])
        duplicate = [BUS + '~DUPLICATE', '-1', '8.5', '16', '']
        [again] = m.review(flp_report([duplicate]), '', (self.basis,), m.PORT_POLICY)
        self.assertEqual(again['groups'][0]['rows'], 1)

    def test_another_bus_width_or_recommendation_stays_unreviewed(self):
        for row in ([BUS.replace('response_data', 'response_valid'), '-1', '9.219', '1', ''],
                    [E + 'display|crossing|response_data', '-1', '9.219', '16', ''],
                    [BUS, '-2', '9.219', '16', ''],
                    [BUS, '-1', '9.219', '15', ''],
                    [BUS + '[0]', '-1', '9.219', '1', '']):
            with self.subTest(row=row), self.assertRaisesRegex(m.BuildError, 'matches 0 bases'):
                m.review(flp_report([row]), '', self.shell.BASES, m.PORT_POLICY)


CDC_COLUMNS = ['From', 'To', 'From Clock', 'To Clock', 'Synchronizer Chain Length', 'Waived']
CDC_50002_COLUMNS = ['From', 'To', 'From Clock', 'To Clock', 'Reason', 'Waived']
CDC_50102_COLUMNS = ['Source Nodes', 'Synchronization Nodes', 'From Clock', 'To Clock',
                     'Chain Length', 'CDC Type', 'Transfer Width', 'Waived']


def cdc_report(rows, *, rule='CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized', columns=CDC_COLUMNS):
    body = ''.join('; ' + ' ; '.join(row) + ' ;\n' for row in rows)
    return (f'; {rule} ; High ; {len(rows)} ; 0 ; synchronizer ;\n'
            f'Status: FAIL\n; {rule} ;\n; ' + ' ; '.join(columns) + ' ;\n' + body)


class FrameStatusTests(unittest.TestCase):
    OPTIONAL_CROSSINGS = {
        'min-scanout-frame-started-ok': 'CDC-50001',
        'min-scanout-frame-underflow': 'CDC-50001',
        'min-scanout-arm-crop': 'CDC-50102',
        'min-scanout-arm-crop-single-path': 'CDC-50002',
        # The GP request word's CE-type row is reported by some fits and not others (signoff_bases.GP_REQUEST).
        'gp-request': 'CDC-50003',
    }

    def setUp(self):
        self.shell = m.table_module(m.PORT_SHELL_TABLE, 'de25_mister_shell_signoff_frame_status')
        self.by_name = {basis['name']: basis for basis in self.shell.BASES}

    # The DDRAM Gray pointers' held-bundle exceptions are reported in some
    # fits and not others, 0..6 rows each.
    DDRAM = {'ddram-pointer-hold-multicycle': 'TMC-20019', 'ddram-pointer-max-delay-no-min': 'TMC-20021'}

    # The LPDDR4 controller's own constraint is there only in a port whose
    # DDRAM is the FPGA's memory (fes/ddram.toml), one row.
    FPGA_DDR = {'fpga-ddr-controller-min-delay-no-max': 'TMC-20021'}

    # The audio bundle's constraint has no row in a port whose core PLL runs from
    # the FPGA memory's reference pin (signoff_bases.AUDIO_NO_MIN), one row in every other.
    AUDIO = {'audio-sample-max-delay-no-min': 'TMC-20021'}
    TENSION = {'ddram-read-ready-tension': 'TMC-20602'}

    def test_only_these_reviewed_rows_may_be_absent(self):
        self.assertEqual({b['name'] for b in self.shell.BASES if 'minimum' in b},
                         set(self.OPTIONAL_CROSSINGS) | set(self.DDRAM) | set(self.FPGA_DDR)
                         | set(self.AUDIO) | set(self.TENSION) | set(STORAGE))
        for name, count in STORAGE.items():
            basis = self.by_name[name]
            self.assertEqual((basis['rule'], basis['minimum'], basis['count']), ('FLP-10000', 0, count))
        for name, rule in (self.FPGA_DDR | self.AUDIO | self.TENSION).items():
            basis = self.by_name[name]
            self.assertEqual((basis['rule'], basis['minimum'], basis['count']), (rule, 0, 1))
        for name, rule in self.DDRAM.items():
            basis = self.by_name[name]
            self.assertEqual((basis['rule'], basis['minimum'], basis['count']), (rule, 0, 6))
        for name, rule in self.OPTIONAL_CROSSINGS.items():
            basis = self.by_name[name]
            self.assertEqual((basis['rule'], basis['minimum'], basis['count']), (rule, 0, 1))

    def _assert_covers_none_or_one(self, basis, row, other, *, rule_title, columns):
        rest = m.advisory(basis['rule'], 'rest', 0, re.escape(other[0]), 'test')
        sdc = '\n'.join(basis['sdc'])
        for rows, covered in (([other], 0), ([row, other], 1)):
            [entry] = m.review(cdc_report(rows, rule=rule_title, columns=columns), sdc, (basis, rest), m.PORT_POLICY)
            self.assertEqual(entry['groups'][0]['rows'], covered)
        with self.assertRaisesRegex(m.BuildError, 'covers 2 rows, reviewed 0..1'):
            m.review(cdc_report([row, row], rule=rule_title, columns=columns), sdc, (basis, rest), m.PORT_POLICY)
        with self.assertRaisesRegex(m.BuildError, 'constraint not in the compiled SDC'):
            m.review(cdc_report([other], rule=rule_title, columns=columns), '', (basis, rest), m.PORT_POLICY)

    def test_a_frame_status_basis_covers_none_or_one_row_never_two(self):
        basis = self.by_name['min-scanout-frame-started-ok']
        mem = E + 'display|memory|'
        pixel, sys_clock = (basis['match'][i].replace('\\', '') for i in (2, 3))
        row = [mem + 'frame_started_ok_pix', mem + 'frame_started_ok_cap', pixel, sys_clock, '2', '']
        other = [mem + 'other_pix', mem + 'other_cap', pixel, sys_clock, '2', '']
        self._assert_covers_none_or_one(
            basis, row, other,
            rule_title='CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized',
            columns=CDC_COLUMNS,
        )

    def test_the_crop_crossing_bases_cover_none_or_one_row_never_two(self):
        mem = E + 'display|memory|'
        for name, rule_title, columns, tail in (
            ('min-scanout-arm-crop', 'CDC-50102 - Synchronizer after CDC Topology with Control Signal',
             CDC_50102_COLUMNS, ['2', 'CE-Type CDC Bus', '1', '']),
            ('min-scanout-arm-crop-single-path', 'CDC-50002 - Asynchronous Transfer Without Synchronizer',
             CDC_50002_COLUMNS, ['Asynchronous transfer', '']),
        ):
            basis = self.by_name[name]
            sys_clock, pixel = (basis['match'][i].replace('\\', '') for i in (2, 3))
            row = [mem + 'arm_crop_sys', mem + 'armed_crop_pix', sys_clock, pixel, *tail]
            other = [mem + 'other_sys', mem + 'other_pix', sys_clock, pixel, *tail]
            with self.subTest(basis=name):
                self._assert_covers_none_or_one(basis, row, other, rule_title=rule_title, columns=columns)


if __name__ == '__main__':
    unittest.main()
