"""Unit, sign-off, bundle, and RTL lint tests for the DE25 persistent HDMI+PR shell producer."""
from __future__ import annotations

import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

MISTEROSS = Path(__file__).resolve().parents[1]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from boards.de25nano.package.export_core_package import build_identity  # noqa: E402
from boards.de25nano.producers import build_hdmi_pr_shell_package as producer  # noqa: E402
from scripts.fes_build_common import BuildError  # noqa: E402


def _fake_revisions(personas=('idle', 'zx81', '486sx'), *, pof_hash='a' * 64):
    revs = {
        'pr_base_b2': {
            'status': 'pass',
            'sta_rows': 120,
            'sta_worst_slack': 0.25,
            'sta_negative_rows': [],
            'critical_warnings': 0,
            'pfg': {'sof': {'region_id': producer.EXPECTED_REGION_ID, 'hash': pof_hash}},
        }
    }
    for name in personas:
        rev = producer.PERSONAS[name]['revision']
        revs[rev] = {
            'status': 'pass',
            'sta_rows': 120,
            'sta_worst_slack': 0.12,
            'sta_negative_rows': [],
            'critical_warnings': 0,
            'root_partition_reused': True,
            'pfg': {
                'slot0_rbf': {
                    'integrity': 'OK',
                    'device': producer.DEVICE,
                    'region_id': producer.EXPECTED_REGION_ID,
                    'hash': pof_hash,
                }
            },
        }
    return revs


class ProducerUnitTests(unittest.TestCase):
    def test_selected_personas_and_control_build_id(self):
        self.assertEqual(producer.selected_personas('486sx,idle,zx81'), ('idle', 'zx81', '486sx'))
        self.assertEqual(producer.selected_personas(['idle', 'zx81']), ('idle', 'zx81'))
        for bad in ([], ['zx81'], ['idle', 'idle'], ['idle', 'unknown']):
            with self.subTest(bad=bad), self.assertRaises(BuildError):
                producer.selected_personas(bad)
        cid_a = producer.control_build_id_for('1' * 32)
        cid_b = producer.control_build_id_for('2' * 32)
        self.assertEqual(cid_a, producer.control_build_id_for('1' * 32))
        self.assertNotEqual(cid_a, cid_b)
        self.assertIsNotNone(producer.HEX32_RE.fullmatch(cid_a))
        with self.assertRaises(BuildError):
            producer.control_build_id_for('0' * 32)

    def test_create_build_record_deterministic_and_validated(self):
        identities = {k: 'Version 26.3.0 Build 114 10/14/2026 SC Pro Edition sha256:' + 'b' * 64
                      for k in ('quartus', 'qsys', 'ipgenerate', 'pfg')}
        execution = {'version': 2, 'toolchain': 'quartus'}
        rev = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=MISTEROSS, text=True).strip()
        repo = 'https://github.com/fes-system/fes.git'
        a = producer.create_build_record(MISTEROSS, repo, rev, identities, execution)
        b = producer.create_build_record(MISTEROSS, repo, rev, identities, execution)
        self.assertEqual(a, b)
        decoded = json.loads(a)
        self.assertEqual(decoded['parameters']['contract'], producer.CONTRACT)
        self.assertEqual(decoded['parameters']['personas'], 'idle,zx81,486sx')
        with self.assertRaises(BuildError):
            producer.create_build_record(MISTEROSS, repo, rev, identities, execution, placement='bad-region')

    def test_signoff_check_enforces_timing_reuse_pof0_and_integrity(self):
        personas = ('idle', 'zx81')
        ok = producer.signoff_check(_fake_revisions(personas), personas)
        self.assertTrue(ok['package_timing_admission'])

        neg = _fake_revisions(personas)
        neg['persona_zx81_b2']['sta_worst_slack'] = -0.05
        neg['persona_zx81_b2']['sta_negative_rows'] = [{'slack': '-0.050'}]
        with self.assertRaisesRegex(BuildError, 'STA timing'):
            producer.signoff_check(neg, personas)

        no_reuse = _fake_revisions(personas)
        no_reuse['persona_idle_b2']['root_partition_reused'] = False
        with self.assertRaisesRegex(BuildError, 'root_partition'):
            producer.signoff_check(no_reuse, personas)

        bad_pof = _fake_revisions(personas)
        bad_pof['persona_zx81_b2']['pfg']['slot0_rbf']['hash'] = 'c' * 64
        with self.assertRaisesRegex(BuildError, 'POF0'):
            producer.signoff_check(bad_pof, personas)

    def test_export_and_verify_bundle_roundtrip_and_tamper_refusals(self):
        identities = {k: 'Version 26.3.0 sha256:' + 'b' * 64 for k in ('quartus', 'qsys', 'ipgenerate', 'pfg')}
        execution = {'version': 2, 'toolchain': 'quartus'}
        rev = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=MISTEROSS, text=True).strip()
        personas = ('idle', 'zx81')
        record = producer.create_build_record(MISTEROSS, 'https://github.com/fes-system/fes.git', rev,
                                              identities, execution, personas=personas)
        bid = build_identity(record)
        cid = producer.control_build_id_for(bid)
        pof_hash = 'd' * 64
        signoff = producer.signoff_check(_fake_revisions(personas, pof_hash=pof_hash), personas)

        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            shell_rbf = root / 'src-shell.rbf'
            shell_rbf.write_bytes(b'synthetic-shell-core-rbf')
            prbfs = {}
            for pid in personas:
                p = root / f'src-{pid}.rbf'
                p.write_bytes(f'synthetic-{pid}-rbf'.encode())
                prbfs[pid] = p
            dest = root / 'sealed-bundle'
            producer.export_bundle(
                dest,
                record_bytes=record,
                signoff=signoff,
                shell_rbf=shell_rbf,
                persona_rbfs=prbfs,
                root_qdb_sha256='e' * 64,
                pof0={'region_id': producer.EXPECTED_REGION_ID, 'hash': pof_hash},
                control_build_id=cid,
                personas=personas,
            )
            manifest = producer.verify_bundle(dest)
            self.assertEqual(manifest['control_build_id'], cid)
            self.assertEqual([p['id'] for p in manifest['personas']], ['idle', 'zx81'])

            # Tamper with a copy -> must fail closed.
            bad = root / 'tampered'
            shutil.copytree(dest, bad)
            target = bad / 'persona_zx81.rbf'
            os.chmod(target, 0o644)
            target.write_bytes(b'corrupted')
            os.chmod(target, 0o444)
            with self.assertRaisesRegex(BuildError, 'RBF differs'):
                producer.verify_bundle(bad)

            # Writable file must be refused.
            writable = root / 'writable'
            shutil.copytree(dest, writable)
            os.chmod(writable / 'manifest.json', 0o644)
            with self.assertRaisesRegex(BuildError, 'writable'):
                producer.verify_bundle(writable)

            # Extra unexpected file must be refused.
            extra = root / 'extra'
            shutil.copytree(dest, extra)
            (extra / 'rogue.txt').write_text('x')
            os.chmod(extra / 'rogue.txt', 0o444)
            with self.assertRaisesRegex(BuildError, 'file set differs'):
                producer.verify_bundle(extra)

    def test_promoted_shell_rtl_passes_verilator_lint(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        rtl_dir = MISTEROSS / producer.SHELL_DIR
        for name in ('fes_de25_pr_core_bridge.v', 'pr_shell_bus.v', 'pr_video_mux.v', 'personas_realcore.v'):
            with self.subTest(file=name):
                res = subprocess.run(
                    ['verilator', '--lint-only', '-Wall', '-Wno-DECLFILENAME', str(rtl_dir / name)],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)


if __name__ == '__main__':
    unittest.main()
