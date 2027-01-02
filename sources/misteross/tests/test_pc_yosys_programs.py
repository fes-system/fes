"""What the PC machines ask of scripts/yosys_netlist.py, fes's one Yosys netlist program."""
import json
from pathlib import Path
import unittest

from scripts import pc386_quartus as pc386
from scripts import quartus_fes_pcxt as pcxt
from scripts import yosys_netlist

ROOT = Path(__file__).resolve().parents[1]
FIXTURE = ROOT / 'tests/fixtures/pcxt-elaboration-programs.json'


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

    def test_the_pcxt_closure_reads_the_helper_without_the_tool_authenticator(self):
        self.assertIn(Path('scripts/yosys_netlist.py'), pcxt.input_paths(ROOT))
        text = (ROOT / 'scripts/yosys_netlist.py').read_text()
        self.assertNotIn('\nfrom scripts import fes_build_common', text)

    def test_pc386_reads_the_cpu_first(self):
        self.assertEqual(pc386.MACHINE_SOURCES[:len(yosys_netlist.CPU_SOURCES)], yosys_netlist.CPU_SOURCES)

    def test_the_seal_and_the_lockstep_read_the_cpu_with_one_yosys(self):
        import tomllib
        locks = [tomllib.loads((ROOT / lock).read_text())['tool']['yosys'] for lock in (pc386.LOCK, yosys_netlist.LOCK)]
        self.assertEqual(locks[0]['commit'], locks[1]['commit'])

    def test_the_oracle_keeps_hdlname_and_nothing_else_differs(self):
        from scripts import pc386_cpu_quartus as oracle
        self.assertEqual(yosys_netlist.canonical(oracle.RECIPE),
                         yosys_netlist.canonical(yosys_netlist.SEAL).replace('attrmap -remove hdlname; ', ''))


if __name__ == '__main__':
    unittest.main()
