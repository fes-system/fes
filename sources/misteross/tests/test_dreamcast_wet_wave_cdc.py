"""Asset-free scoped wet-wave CDC receipt verification."""
from pathlib import Path
import tempfile
import unittest

from boards.de25nano.dreamcast import wet_wave_cdc as wave


class WetWaveCDCTests(unittest.TestCase):
    def setUp(self):
        stack=tempfile.TemporaryDirectory()
        self.addCleanup(stack.cleanup)
        self.root=Path(stack.name)
        self.files=[]

    def emit(self,path,rows):
        (self.root/path).write_text(''.join('\t'.join(map(str,row))+'\n' for row in rows))

    def paths(self):
        arcs=wave.expected_arcs()+[('bridge_control_release',wave.SRC,wave.BASE+'~DUPLICATE','holly','holly')]
        return [(c,k,role,s,d,wave.CLOCKS[x],wave.CLOCKS[y],'0.001')
                for c in sorted(wave.CORNERS) for k in sorted(wave.KINDS) for role,s,d,x,y in arcs]

    def full(self,c,k):
        text=f'Report Timing: Found 2 {k} paths (0 violated).\n'
        for i,sink in enumerate(sorted(wave.OUTPUTS),1):
            text+=f'Path #{i}: {k.capitalize()} slack is 0.001\n'
            for name,value in [('From Node',wave.SRC),('To Node',sink),('Launch Clock',wave.H),
                               ('Latch Clock',wave.H),('Worst-Case Operating Conditions',c),
                               ('SDC Exception','No SDC Exception on Path'),('Slack','0.001')]:
                text+=f'; {name} ; {value} ;\n'
            text+='; Data Arrival Path ;\n'
            text+=f'; 0 ; 0 ; RR ; CELL ; 1 ; FF_X10_Y10_N0 ; ALM Register ; {wave.SRC}|q ;\n'
            text+=f'; 0 ; 0 ; RR ; CELL ; 1 ; FF_X10_Y11_N{i} ; ALM Register ; {sink}|d ;\n'
            text+='; Data Required Path ;\n; Statistics ;\n'
        return text

    def make_paths(self):
        header=('corner','kind','role','source','sink','from_clock','to_clock','slack_ns')
        self.emit('paths.tsv',[header,*self.paths()])
        self.emit('clocks.tsv',[('role','clock','period_ns','waveform','master','targets'),
                                ('ref50',wave.REF,20,'0 10','','CLOCK0_50'),
                                ('holly',wave.H,10,'0 5',wave.PLL+'|ref_clk0','{'+wave.PLL+'|out_clk[1]}')])
        self.manifest=[('corner','kind','file')]
        for i,c in enumerate(sorted(wave.CORNERS)):
            for k in sorted(wave.KINDS):
                name=f'reply-{i}-{k}.rpt'
                self.manifest.append((c,k,name))
                (self.root/name).write_text(self.full(c,k))
        self.emit('reply-reports.tsv',self.manifest)
        (self.root/'exceptions.rpt').write_text('Report Exceptions Summary\n')
        (self.root/'ignored.rpt').write_text('No constraints were ignored.\n')

    def test_exact_native_arc_roles_and_sites_reject_changed_d_pin(self):
        self.make_paths()
        summary=wave.review_paths(self.root)
        self.assertEqual((summary['arcs'],summary['rows']),(71,568))
        self.assertEqual(len(summary['sites']),2)
        file=self.root/self.manifest[-1][-1]
        file.write_text(file.read_text().replace(wave.BASE+'|d',wave.BASE+'|ena'))
        with self.assertRaisesRegex(ValueError,'missing exact physical reply register endpoint'):
            wave.review_paths(self.root)

    def test_missing_replica_and_wrong_clock(self):
        self.make_paths()
        p=self.root/'paths.tsv'
        lines=p.read_text().splitlines()
        p.write_text('\n'.join(l for l in lines if '~DUPLICATE' not in l)+'\n')
        with self.assertRaisesRegex(ValueError,'incomplete exact fitted wave arcs'):
            wave.review_paths(self.root)
        p.write_text('\n'.join(lines)+'\n')
        p=self.root/'clocks.tsv'
        p.write_text(p.read_text().replace('CLOCK0_50','CLOCK1_50'))
        with self.assertRaisesRegex(ValueError,'wrong fitted wave clock'):
            wave.review_paths(self.root)

    def skew_text(self):
        data=''
        for c in sorted(wave.CORNERS):
            data+=f'; Max Skew Summary {c} ;\n'
            for (s,d),limit in wave.skew_limits().items():
                data+=f'; set_max_skew ; {limit-1}.000 ; {limit}.000 ; 1.000 ; [get_registers {{{s}[*]}}] ; [get_registers {{{d}[*]}}] ; ; ; ; {wave.CONSTRAINT}:11 ;\n'
        return data

    def test_exact_skew_limit_malformed_row_and_corner_coverage(self):
        text=self.skew_text()
        self.assertEqual(len(wave.skew_rows(text)),24)
        with self.assertRaisesRegex(ValueError,'wrong applicable Gray max skew'):
            wave.skew_rows(text.replace('8.000','9.000',1))
        with self.assertRaisesRegex(ValueError,'incomplete exact Gray max-skew'):
            wave.skew_rows('\n'.join(text.splitlines()[:-1]))

    def test_ignored_constraint_is_rejected(self):
        self.make_paths()
        (self.root/'ignored.rpt').write_text('unexpected ignored CDC constraint\n')
        with self.assertRaisesRegex(ValueError,'unreviewed ignored CDC constraint'):
            wave.review_paths(self.root)
