"""Verify Dreamcast source bindings and wave RAM timing signoff."""
import json
from pathlib import Path
import tempfile
import unittest

from boards.de25nano.dreamcast import signoff
from boards.de25nano.scanout.video_outputs import MODELS
from scripts.fes_build_common import BuildError


class DreamcastSdramSignoffTests(unittest.TestCase):
    def test_pvr_advisories_require_fitted_nonnegative_same_clock_paths(self):
        target = signoff.PVR_MACHINE + 'pvr_mem_address[26]~1_R6_X65_Y17_N0_I16_dff'
        other = signoff.PVR_MACHINE + 'pvr_bus|ready'
        self.assertIsNotNone(signoff.PVR_TENSION_NAME.fullmatch(target))
        for port in ('c2dma|destination[23]~DUPLICATE', 'c2dma|lmmode[1]', 'renderer.select_texture'):
            self.assertIsNotNone(signoff.PVR_TENSION_NAME.fullmatch(signoff.PVR_MACHINE + port))
        self.assertIsNone(signoff.PVR_TENSION_NAME.fullmatch(other))
        d = signoff.BUS
        rows = []
        for corner in sorted(MODELS):
            for kind in ('setup', 'hold'):
                rows.append((corner, target, '-from', kind, target, other, '0.012', d, d))
                rows.append((corner, target, '-to', kind, other, target, '0.026', d, d))
        with tempfile.TemporaryDirectory() as temp:
            reports = Path(temp)
            path = reports / 'pvr-tension.tsv'
            data = ''.join('\t'.join(row) + '\n' for row in rows)
            path.write_text(data)
            self.assertEqual(signoff.verify_pvr_tension(reports, [target]), {target: '0.012'})
            for invalid in (data.replace('\t0.012\t', '\t-0.012\t', 1),
                            data.replace(d, signoff.REF, 1),
                            '\n'.join(data.splitlines()[1:]) + '\n'):
                path.write_text(invalid)
                with self.assertRaises(BuildError):
                    signoff.verify_pvr_tension(reports, [target])

    def test_texture_source_still_matches_the_divider_review(self):
        source = (Path(__file__).resolve().parents[1] /
                  'cores/fes-common/rtl/holly/fes_holly_texture.sv')
        name = 'dreamcast/fes_holly_texture.sv'
        with tempfile.TemporaryDirectory() as temp:
            project = Path(temp)
            (project / name).parent.mkdir()
            (project / name).write_bytes(source.read_bytes())
            expected = signoff.SOURCES[name]
            signoff.verify_reviewed_source(project, name, expected)
            (project / name).write_bytes(source.read_bytes() + b'\n')
            with self.assertRaisesRegex(BuildError, 'reviewed compiled source changed'):
                signoff.verify_reviewed_source(project, name, expected)

    def test_exact_fitted_pin_and_bridge_checks_serialize(self):
        dq = [f'DRAM_DQ[{i}]' for i in range(16)]
        outputs = dq + [f'DRAM_ADDR[{i}]' for i in range(11)] + [
            'DRAM_BA[0]', 'DRAM_BA[1]', 'DRAM_CS_n[0]', 'DRAM_CS_n[1]', 'DRAM_CKE',
            'DRAM_RAS_n', 'DRAM_CAS_n', 'DRAM_WE_n', 'DRAM_LDQM', 'DRAM_UDQM',
        ]
        phy = signoff.GUEST + 'wave_phy|'
        bridge = signoff.SDRAM_BRIDGE
        rows = []
        for model in sorted(MODELS):
            for kind in ('setup', 'hold'):
                for pin in dq:
                    rows.append((model, 'sdram_input', kind, pin, phy + 'data', '1.000', 'DRAM_CLK', signoff.REF))
                for pin in outputs:
                    rows.append((model, 'sdram_output', kind, phy + 'data', pin, '1.000', signoff.REF, 'DRAM_CLK'))
                rows.append((model, 'sdram_request', kind, bridge + 'saved', bridge + 'active',
                             '1.000', signoff.BUS, signoff.REF))
                rows.append((model, 'sdram_reply', kind, bridge + 'reply', bridge + 'rdata',
                             '0.002', signoff.REF, signoff.BUS))
        with tempfile.TemporaryDirectory() as temp:
            reports = Path(temp)
            path = reports / signoff.SDRAM_REPORT
            data = ''.join('\t'.join(row) + '\n' for row in rows)
            path.write_text(data)
            receipt = json.loads(json.dumps(signoff.sdram_timing(reports)))
            self.assertEqual(len(receipt), 8)
            self.assertEqual(receipt['sdram_reply_hold'], '0.002')
            self.assertEqual(receipt['sdram_output_setup'], '1.000')
            for invalid in (data.replace('\t0.002\t', '\t-0.002\t', 1),
                            '\n'.join(data.splitlines()[1:]) + '\n'):
                path.write_text(invalid)
                with self.assertRaises(BuildError):
                    signoff.sdram_timing(reports)
