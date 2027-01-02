"""scripts/yosys_netlist.py: the one Yosys netlist program (#1581 S4).

The Yosys case runs only when FES_YOSYS names a Yosys whose rename -unescape
has DeanoC/yosys#75 (the pc386 lock's, once it pins that fix)."""
import json
import os
from pathlib import Path
import shutil
import tempfile
import unittest

from scripts import pc386_quartus as pc386
from scripts import quartus_fes_pcxt as pcxt
from scripts import test_fes_i386_lockstep as lockstep
from scripts import yosys_netlist

ROOT = Path(__file__).resolve().parents[1]
FIXTURE = ROOT / 'tests/fixtures/pcxt-elaboration-programs.json'
YOSYS = shutil.which(os.environ.get('FES_YOSYS', '')) if os.environ.get('FES_YOSYS') else None


class ProgramTest(unittest.TestCase):
    def test_pcxt_programs_match_the_reviewed_profile_snapshots(self):
        # Reviewed programs with roots /S, /W and /L. CAS-3 adds the shared
        # retention module and explicitly selects it in both package profiles.
        golden = json.loads(FIXTURE.read_text())
        library = Path('/L/megafunction_bb.v')
        rendered = {
            'board': pcxt.elaboration(Path('/S'), Path('/W'), library),
            'package': pcxt.elaboration(Path('/S'), Path('/W'), library, package_profile=True, build_id='0' * 31 + '1'),
            'dos': pcxt.elaboration(Path('/S'), Path('/W'), library, package_profile=True, build_id='ab' * 16,
                                    dos_profile=True),
        }
        self.assertEqual(rendered, golden)

    def test_the_seal_program_unescapes_in_the_same_run(self):
        program = yosys_netlist.program(yosys_netlist.SEAL, top='t', sources=('a.sv',), netlist='n.v',
                                        parameters={'X': 1})
        self.assertEqual(program, 'read_verilog -sv a.sv; hierarchy -top t -chparam X 1; proc -norom; flatten; '
                                  'opt -purge; memory_collect; memory_map t:$mem_v2 r:WR_PORTS>1 %i a:ramstyle %d; '
                                  'opt -purge; attrmap -remove src; attrmap -remove hdlname; rename -unescape; '
                                  'write_verilog n.v')

    def test_the_canonical_program_leaves_out_what_a_call_adds(self):
        canonical = yosys_netlist.canonical(yosys_netlist.SEAL)
        for placeholder in yosys_netlist.PLACEHOLDERS.values():
            self.assertIn(placeholder, canonical)
        self.assertNotIn('fes_i386', canonical)
        # One digest for the seal and the lockstep, whatever top, sources and rates they pass.
        self.assertRegex(yosys_netlist.program_sha256(yosys_netlist.SEAL), '^[0-9a-f]{64}$')

    def test_bad_names_are_refused(self):
        with self.assertRaises(yosys_netlist.NetlistError):
            yosys_netlist.program(yosys_netlist.SEAL, top='a;b', sources=(), netlist='n.v')
        with self.assertRaises(yosys_netlist.NetlistError):
            yosys_netlist.program(yosys_netlist.SEAL, top='t', sources=(), netlist='n.v', parameters={'X;': 1})
        with self.assertRaises(yosys_netlist.NetlistError):
            yosys_netlist.program(yosys_netlist.SEAL, top='t', sources=(), netlist='n.v', includes=('a b',))
        with self.assertRaises(ValueError):
            yosys_netlist.Recipe(memory_policy='none', attributes='keep')

    def test_the_cpu_is_one_list(self):
        self.assertEqual(pc386.MACHINE_SOURCES[:len(yosys_netlist.CPU_SOURCES)], yosys_netlist.CPU_SOURCES)
        self.assertEqual(lockstep.CPU_RTL, tuple(Path(p).name for p in yosys_netlist.CPU_SOURCES))
        for path in yosys_netlist.CPU_SOURCES:
            self.assertTrue((ROOT / path).is_file(), path)

    def test_the_cpu_source_digest_covers_content(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / 'a.sv').write_text('module a; endmodule\n')
            first = yosys_netlist.cpu_source_sha256(root, ('a.sv',))
            (root / 'a.sv').write_text('module a(); endmodule\n')
            self.assertNotEqual(first, yosys_netlist.cpu_source_sha256(root, ('a.sv',)))

    def test_the_pcxt_closure_reads_the_helper_without_the_tool_authenticator(self):
        self.assertIn(Path('scripts/yosys_netlist.py'), pcxt.input_paths(ROOT))
        text = (ROOT / 'scripts/yosys_netlist.py').read_text()
        self.assertNotIn('\nfrom scripts import fes_build_common', text)

    def test_flattened_names_read_hdlname(self):
        netlist = ('  (* hdlname = "cpu ex_out" *)\n'
                   '  wire [1:0] cpu_ex_out;\n'
                   '  (* hdlname = "cpu ex out" *)\n'
                   '  (* keep = 32\'d1 *)\n'
                   '  wire cpu_ex_out_1;\n'
                   '  (* hdlname = "u0 pal" *)\n'
                   '  reg [7:0] u0_pal [3:0];\n'
                   '  wire clk;\n'
                   '  (* hdlname = "dangling" *)\n'
                   '  assign clk = 1\'b0;\n'
                   '  wire later;\n')
        self.assertEqual(yosys_netlist.flattened_names(netlist),
                         {'cpu_ex_out': 'cpu.ex_out', 'cpu_ex_out_1': 'cpu.ex.out', 'u0_pal': 'u0.pal'})

    def test_the_oracle_keeps_hdlname_and_nothing_else_differs(self):
        from scripts import pc386_cpu_quartus as oracle
        self.assertEqual(yosys_netlist.canonical(oracle.RECIPE),
                         yosys_netlist.canonical(yosys_netlist.SEAL).replace('attrmap -remove hdlname; ', ''))

    def test_function_results_are_ranked_per_call_site(self):
        # Two Yosys builds of one lock gave the same logic with a different counter.
        def netlist(a, b, c):
            return (f'  wire [15:0] u_decode_func_rtl_sb_sv_178_{a}__result;\n'
                    f'  wire [3:0] u_mask_func_rtl_pr_sv_9_{b}__result;\n'
                    f'  wire [3:0] u_mask_func_rtl_pr_sv_9_{c}__result;\n'
                    f'  assign u_decode_func_rtl_sb_sv_178_{a}__result[15:8] = x + _01605_;\n'
                    f'  assign y = u_mask_func_rtl_pr_sv_9_{c}__result | u_mask_func_rtl_pr_sv_9_{b}__result;\n')
        one, count = yosys_netlist.canonical_function_results(netlist(59008, 9998, 10002))
        two, _ = yosys_netlist.canonical_function_results(netlist(58996, 9990, 9995))
        self.assertEqual(count, 3)
        self.assertEqual(one, two)
        self.assertIn('u_decode_func_rtl_sb_sv_178_fn0__result[15:8] = x + _01605_;', one)
        # Ranked by number, not by text: 9998 comes before 10002.
        self.assertIn('assign y = u_mask_func_rtl_pr_sv_9_fn1__result | u_mask_func_rtl_pr_sv_9_fn0__result;', one)

    def test_function_result_ranks_never_reuse_a_name(self):
        with self.assertRaises(yosys_netlist.NetlistError):
            yosys_netlist.canonical_function_results('wire a_func_f_sv_1_fn0__result; wire a_func_f_sv_1_7__result;')
        self.assertEqual(yosys_netlist.canonical_function_results('wire plain;'), ('wire plain;', 0))


@unittest.skipUnless(YOSYS, 'set FES_YOSYS to a Yosys with DeanoC/yosys#75')
class YosysTest(unittest.TestCase):
    def test_the_seal_program_writes_plain_names_for_colliding_hierarchy(self):
        with tempfile.TemporaryDirectory() as temporary:
            work = Path(temporary)
            # cpu.ex.t and cpu.ex_t both map to cpu_ex_t; the memory cpu.pal is escaped too.
            (work / 'top.sv').write_text(
                'module ex(input logic i, output logic out); (* keep *) logic t; assign t = ~i; assign out = t;'
                ' endmodule\n'
                'module cpu(input logic clk, input logic i, input logic [1:0] a, output logic o,'
                ' output logic [7:0] q);\n'
                '  (* keep *) logic ex_t; logic r; ex ex (.i(i), .out(r)); assign ex_t = r ^ i; assign o = ex_t;\n'
                '  logic [7:0] pal [0:3];\n'
                '  always_ff @(posedge clk) pal[a] <= {8{i}};\n'
                '  assign q = pal[a];\n'
                'endmodule\n'
                'module top(input logic clk, input logic i, input logic [1:0] a, output logic o,'
                ' output logic [7:0] q);\n'
                '  cpu cpu (.clk(clk), .i(i), .a(a), .o(o), .q(q));\n'
                'endmodule\n')
            netlist = yosys_netlist.seal_netlist(YOSYS, work / 'out', work, sources=('top.sv',), top='top')
            text = netlist.read_text()
            self.assertRegex(text, r'wire cpu_ex_t;')
            self.assertRegex(text, r'wire cpu_ex_t_1;')
            self.assertRegex(text, r'reg \[7:0\] cpu_pal \[3:0\];')
            self.assertNotIn('\\cpu.', text)
            self.assertEqual((work / 'out/top.ys').read_text().strip(), yosys_netlist.program(
                yosys_netlist.SEAL, top='top', sources=[str(work / 'top.sv')],
                includes=[str(work / p) for p in yosys_netlist.PC386_INCLUDES],
                netlist='top.netlist.v'))


if __name__ == '__main__':
    unittest.main()
