import json
import unittest
from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from boards.de25nano.dreamcast import wet_hps_compat as hps


class WetHPSCompatibilityTests(unittest.TestCase):
    def setUp(self):
        self.version = '26.3.0 Build 114'
        self.tools = {name: f'Version {self.version} test fixture sha256:' + h * 64
                      for name, h in (('quartus', '1'), ('pfg', '2'), ('pfg_native', '3'))}
        self.revision = '4' * 40
        self.build_id = '5' * 32
        self.record = self.encoded(dict(revision=self.revision, tools=self.tools))
        self.asm = (f'; HPS IO hash ; {hps.TARGET.upper()} ;\n'
                    '; Checksum ; 0x0810A21E ;\n').encode()
        self.phase1 = self.phase('HPIO Section\nHPS Section\n')
        self.phase2 = self.phase('IO Section\nCORE Section\nSOF file checksum: 0x0810A21E\n')

    @staticmethod
    def encoded(obj):
        return json.dumps(obj).encode()

    def phase(self, sections):
        return (f'Device name: {hps.DEVICE}\nJTAG ID: {hps.IDCODE}\n'
                f'HPS IO hash: {hps.TARGET.upper()}\n'
                f'Software version: Quartus Prime Version {self.version}\n'
                f'HPS/FPGA configuration order: HPS_FIRST\n{sections}').encode()

    def test_require_the_locked_hps_first_pair(self):
        self.assertEqual(hps.evidence(self.asm, self.phase1, self.phase2, tool_identity=self.tools['quartus']),
                         self.version)
        changed = self.phase2.replace(hps.TARGET.upper().encode(), b'F' * 64)
        for phase in (changed, self.phase1, self.phase2.replace(b'HPS_FIRST', b'FPGA_FIRST')):
            with self.subTest(phase=phase), self.assertRaises(ValueError):
                hps.evidence(self.asm, self.phase1, phase, tool_identity=self.tools['quartus'])
        self.assertEqual(hps.tool_identities(self.record)[2], {'launcher': '2' * 64, 'native': '3' * 64})
        self.tools.pop('pfg_native')
        with self.assertRaisesRegex(ValueError, 'missing authenticated native'):
            hps.tool_identities(self.encoded(dict(tools=self.tools)))

    def test_equal_hps_hash_does_not_make_another_fit_the_same(self):
        files = {path: path.encode() for path in hps.ARTIFACTS}
        files[hps.ASM] = self.asm
        files[hps.INPUTS] = self.encoded(dict(fes_revision=self.revision, scanout=dict(build_id=self.build_id)))

        def d(name):
            return hps.digest(files[name])

        shared = dict(fes_revision=self.revision, inputs_sha256=d(hps.INPUTS))
        files[hps.BUILD] = self.encoded(dict(shared, artifact=hps.SOF, sha256=d(hps.SOF),
            scanout=dict(build_id=self.build_id), scanout_generation_sha256=d(hps.GENERATION),
            report_sha256={name.removeprefix('project/'): d(name) for name in (hps.ASM, hps.STA)},
            generated_handoff_and_sdc_sha256={'ghrd_timing.sdc': d(hps.SDC)}))
        files[hps.PROGRAMMING] = self.encoded(dict(shared, hps_initialization='HPS FIRST',
            format=1, classification='unadmitted-HPS-first-scanout', scanout_build_id=self.build_id,
            generation_sha256=d(hps.GENERATION), compiled_sof_sha256=d(hps.SOF),
            artifacts={n: dict(sha256=d(n), size=len(files[n])) for n in (hps.PHASE1, hps.CORE)}))
        hps.join_lineage(files, self.phase2, self.record)
        another = self.phase2.replace(b'0810A21E', b'0210A21E')
        with self.assertRaisesRegex(ValueError, 'different assembler SOF'):
            hps.join_lineage(files, another, self.record)
        for path in (hps.CORE, hps.PHASE1, hps.STA, hps.SOF, hps.SDC):
            with self.subTest(path=path), self.assertRaisesRegex(ValueError, 'lineage|conversion receipt'):
                hps.join_lineage(files | {path: b'wrong build'}, self.phase2, self.record)
