"""MiSTer port signoff tables (scanout/machine_findings.py PORT_POLICY)."""
from pathlib import Path
import tempfile
import unittest
from unittest import mock

from boards.de25nano.scanout import machine_findings as m

E = 'soc_inst|subsys_periph|fes_scanout|fes_scanout|'
LOOP = ('Status: Failed\n'
        '; TMC-20017 - Loops Detected ; High ; 1 ;\n'
        '; TMC-20017 - Loops Detected ;\n'
        '; Starting node ; Loop size ; Waived ;\n'
        '; %s ; 137 ; ;\n')


class PortTableTests(unittest.TestCase):
    def table(self, text):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        root = Path(directory.name)
        (root / m.PORT_TABLES).mkdir(parents=True)
        (root / m.PORT_TABLES / 'mister.demo.toml').write_text(text)
        patcher = mock.patch.object(m, 'REPOSITORY', root)
        patcher.start()
        self.addCleanup(patcher.stop)

    BASIS = ('version = 1\n[[basis]]\nrule = "TMC-20017"\nname = "loop"\ncount = 1\n'
             'match = { 0 = \'%s\', 1 = \'\\d+\' }\nqualifier = "reviewed"\n')

    def test_a_port_basis_admits_its_own_rows_inside_emu(self):
        self.table(self.BASIS % '<emu>mycore\\|lc\\|combout')
        drc = LOOP % (E + 'emu|mycore|lc|combout')
        entries = m.review(drc, '', m.port_bases('mister.demo'), m.PORT_POLICY)
        self.assertEqual([(e['id'], e['groups'][0]['rows'], e['basis']) for e in entries],
                         [('TMC-20017', 1, m.PORT_POLICY)])

    def test_a_port_basis_cannot_name_nodes_outside_emu(self):
        self.table(self.BASIS % (m.re.escape(E) + 'scaler\\|lc\\|combout'))
        drc = LOOP % (E + 'scaler|lc|combout')
        with self.assertRaisesRegex(m.BuildError, 'inside emu'):
            m.review(drc, '', m.port_bases('mister.demo'), m.PORT_POLICY)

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
        entries = m.review(self.PIPELINE % (E + 'emu|mycore|bits'), '', m.port_bases('mister.demo'), m.PORT_POLICY)
        self.assertEqual([(e['id'], e['groups'][0]['rows']) for e in entries], [('FLP-40006', 1)])
        self.table(self.PIPELINE_BASIS % (m.re.escape(E) + 'scaler\\|bits'))
        with self.assertRaisesRegex(m.BuildError, 'inside emu'):
            m.review(self.PIPELINE % (E + 'scaler|bits'), '', m.port_bases('mister.demo'), m.PORT_POLICY)

    TENSION = ('Status: Failed\n'
               '; TMC-20602 - Registers with High Timing Path Endpoint Tension ; Low ; %d ;\n'
               '; TMC-20602 - Registers with High Timing Path Endpoint Tension ;\n'
               '; Register Name ; Register Location ; Number of Endpoints ; Endpoint Centroid ; '
               'Average Distance of Endpoints to Centroid ; Total Distance of Endpoints to Centroid (Tension) ; '
               'Waived ;\n')
    TENSION_ROW = '; %s ; (57, 35) ; 11297 ; (75, 25) ; 28 ; 325383 ; ;\n'
    TENSION_BASIS = ('version = 1\n[[basis]]\nrule = "TMC-20602"\nname = "tension"\n'
                     'match = { 0 = \'%s\' }\nqualifier = "reviewed"\n')

    def test_a_tension_basis_names_registers_inside_emu_without_a_count(self):
        self.table(self.TENSION_BASIS % '<emu>mycore\\|pc\\[\\d+\\]')
        for rows in (1, 3):
            drc = self.TENSION % rows + ''.join(self.TENSION_ROW % (E + 'emu|mycore|pc[%d]' % i) for i in range(rows))
            entries = m.review(drc, '', m.port_bases('mister.demo'), m.PORT_POLICY)
            self.assertEqual([(e['id'], e['groups'][0]['rows']) for e in entries], [('TMC-20602', rows)])
        drc = self.TENSION % 1 + self.TENSION_ROW % (E + 'emu|mycore|sp')
        with self.assertRaisesRegex(m.BuildError, 'matches 0 bases'):
            m.review(drc, '', m.port_bases('mister.demo'), m.PORT_POLICY)
        self.table(self.TENSION_BASIS % (m.re.escape(E) + 'scaler\\|acc'))
        with self.assertRaisesRegex(m.BuildError, 'inside emu'):
            m.review(self.TENSION % 1 + self.TENSION_ROW % (E + 'scaler|acc'), '', m.port_bases('mister.demo'),
                     m.PORT_POLICY)

    def test_only_tension_and_pipelining_may_leave_out_their_count(self):
        self.table(self.BASIS.replace('count = 1\n', '') % '<emu>x')
        with self.assertRaisesRegex(m.BuildError, 'basis fields'):
            m.port_bases('mister.demo')
        # A pipelining hint present in some fits only: none, or one, row.
        self.table(self.PIPELINE_BASIS.replace('count = 1\n', '') % '<emu>mycore\\|bits')
        [basis] = m.port_bases('mister.demo')
        self.assertIsNone(basis['count'])
        [entry] = m.review(self.PIPELINE % (E + 'emu|mycore|bits'), '', m.port_bases('mister.demo'), m.PORT_POLICY)
        self.assertEqual(entry['groups'][0]['rows'], 1)

    def test_a_port_table_needs_exact_counts_and_its_version(self):
        for text, message in ((self.BASIS.replace('count = 1', 'count = 0') % '<emu>x', 'exact and positive'),
                              (self.BASIS.replace('version = 1', 'version = 2') % '<emu>x', 'version 1'),
                              (self.BASIS.replace('qualifier = "reviewed"', 'qualifier = " "') % '<emu>x',
                               'no qualifier')):
            with self.subTest(message=message):
                self.table(text)
                with self.assertRaisesRegex(m.BuildError, message):
                    m.port_bases('mister.demo')

    def test_a_port_without_a_table_has_no_digest_and_no_bases(self):
        self.table(self.BASIS % '<emu>x')
        self.assertIsNone(m.port_table_sha256('mister.other'))
        with self.assertRaisesRegex(m.BuildError, 'no reviewed table'):
            m.port_bases('mister.other')
        with self.assertRaisesRegex(m.BuildError, 'not a MiSTer port'):
            m.port_table('fes.spectrum')


if __name__ == '__main__':
    unittest.main()
