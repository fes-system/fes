"""The combined ZX81 and PR RAM-pack Quartus profile, without a vendor archive."""
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest

BOARD = Path(__file__).resolve().parents[1] / 'boards/de25nano/link-proof'


def builder():
    spec = importlib.util.spec_from_file_location('combined_zx81_recipe_test', BOARD/'build.py')
    b = importlib.util.module_from_spec(spec); spec.loader.exec_module(b)
    b.PROFILE = b.load_profile(BOARD/'zx81-computer/profile.py')
    return b


class CombinedComputerTests(unittest.TestCase):
    def test_selected_source_closure_and_profile_drift(self):
        b=builder();frozen=b.capture()
        required=('zx81-hps/fes_de25_computer.v','zx81-hps/video.v','link-proof/zx81-ram/personas.v','link-proof/zx81-ram/timing.tcl','link-proof/zx81-computer/profile.py')
        for name in required:self.assertIn('sources/misteross/boards/de25nano/'+name,frozen['files'])
        self.assertNotEqual(b.PROFILE.identity,b.INTERFACE['name'])
        b.PROFILE.selected_source_bytes+=b'\n'
        with self.assertRaisesRegex(b.BuildError,'profile source changed'):b.capture()

    def test_identity_binding_updates_both_endpoints_and_source_receipt(self):
        b=builder()
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp); project=root/'project';mailbox=project/'fes_mailbox';mailbox.mkdir(parents=True)
            (mailbox/'video.v').write_bytes(b'actual selected RTL')
            (project/'sys_pll.ip').write_bytes(b'captured PLL')
            (project/'golden_top.v').write_bytes(b'captured top')
            (project/'integrate-mailbox.tcl').write_bytes(b'captured integration')
            receipt=root/'inputs.json';receipt.write_text(json.dumps({'computer':{'build_id':'old'}}))
            b.PROFILE.bind_identity(project,'0123456789abcdef'*2)
            result=json.loads(receipt.read_text())['computer']
            self.assertEqual(result['build_id'],'0123456789abcdef'*2)
            self.assertTrue(result['external_ram'])
            self.assertEqual(result['source_sha256'],{'video.v':b.sha(b'actual selected RTL')})
            self.assertEqual(set(b.PROFILE.extra_project_inputs(project)),{project/'sys_pll.ip',project/'integrate-mailbox.tcl',mailbox/'video.v'})

    def test_internal_design_assistant_failure_stops_before_personas(self):
        b=builder()
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp);reports=root/'output_files';reports.mkdir()
            report=reports/'base.tq.drc.signoff.rpt'
            external='; TMC-20012 - Missing Output Delay Constraint ; High ; 30 ; 0 ;\n'
            report.write_text(external)
            self.assertEqual(len(b.design_assistant_findings(root,'base')),1)
            for row in ('; CDC-50001 - Unsynchronized Transfer ; High ; 1 ; 0 ;\n',
                        '; RES-50001 - Unsynchronized Reset ; High ; 1 ; 0 ;\n',
                        '; LNT-30023 - Reset Polarity ; Medium ; 1 ; 1 ;\n'):
                report.write_text(external+row)
                with self.assertRaises(b.BuildError):b.design_assistant_findings(root,'base')
