"""Unit, sign-off, bundle, and RTL lint tests for the DE25 persistent HDMI+PR shell producer."""
from __future__ import annotations

import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest

MISTEROSS = Path(__file__).resolve().parents[1]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from boards.de25nano.package.export_core_package import build_identity  # noqa: E402
from boards.de25nano.producers import build_hdmi_pr_shell_package as producer  # noqa: E402
from scripts.fes_build_common import BuildError  # noqa: E402
from scripts.verilator_waivers import lint_config  # noqa: E402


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
        self.assertEqual(
            producer.selected_personas('riscv,486sx,idle,pong,zx81'),
            ('idle', 'zx81', '486sx', 'pong', 'riscv'),
        )
        self.assertEqual(producer.selected_personas(['idle', 'pong', 'riscv']), ('idle', 'pong', 'riscv'))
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
        self.assertEqual(decoded['parameters']['personas'], 'idle,zx81,486sx,pong,riscv')
        closure = set(decoded['source_inputs'])
        from boards.de25nano.pc386 import build as pc386_build
        from boards.de25nano.zx81 import firmware as zx81_firmware
        from scripts import pc386_quartus
        for src in pc386_quartus.MACHINE_SOURCES:
            self.assertIn(src, closure)
        for src in pc386_build.SOURCES:
            rel = src[len('sources/misteross/'):] if src.startswith('sources/misteross/') else src
            self.assertIn(rel, closure)
        for src in zx81_firmware.INPUTS:
            rel = src[len('sources/misteross/'):] if src.startswith('sources/misteross/') else src
            self.assertIn(rel, closure)
        for required in (
            'cores/fes-common/rtl/i386/fes_i386_cpu.sv',
            'cores/fes-pc386/toolchain.lock',
            'scripts/build_pc386_firmware.py',
            'boards/de25nano/link-proof/fpga/shell.v',
            'boards/de25nano/quartus.lock',
            'boards/de25nano/hdmi_pr_shell/persona_pong_wrapper.v',
            'boards/de25nano/hdmi_pr_shell/persona_pong_b2.sdc',
            'boards/de25nano/hdmi_pr_shell/persona_riscv_wrapper.v',
            'boards/de25nano/hdmi_pr_shell/persona_riscv_b2.sdc',
            'cores/pong/rtl/pong_game.sv',
            'cores/fes-pong/rtl/fes_gp.v',
            'cores/fes-pong/generated/fes_gp.vh',
            'cores/fes-common/rtl/fes_video_720p.v',
            'boards/de25nano/shared-rtl/fes_gp_crossing.v',
            'cores/fes-riscv/rtl/fes_riscv_system.sv',
            'cores/fes-common/rtl/riscv/fes_rv32_cpu.sv',
            'cores/fes-common/rtl/fes_application_gp.v',
            'cores/fes-common/generated/fes_application.vh',
            'cores/fes-riscv/firmware/firmware.S',
            'cores/fes-riscv/firmware/firmware.lane0.hex',
        ):
            self.assertIn(required, closure)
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

    def test_sign_and_pack_archive_roundtrip_and_refusals(self):
        if shutil.which('openssl') is None:
            self.skipTest('openssl unavailable')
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

            priv1 = root / 'key1.pem'
            pub1 = root / 'key1.pub.pem'
            priv2 = root / 'key2.pem'
            pub2 = root / 'key2.pub.pem'
            subprocess.run(['openssl', 'genpkey', '-algorithm', 'ED25519', '-out', str(priv1)], check=True)
            subprocess.run(['openssl', 'pkey', '-in', str(priv1), '-pubout', '-out', str(pub1)], check=True)
            subprocess.run(['openssl', 'genpkey', '-algorithm', 'ED25519', '-out', str(priv2)], check=True)
            subprocess.run(['openssl', 'pkey', '-in', str(priv2), '-pubout', '-out', str(pub2)], check=True)
            _, pub1_hex, key1_id = producer._private_key_pubkey(priv1)

            # Unsigned bundle must fail when require_signature=True or trusted key passed.
            with self.assertRaisesRegex(BuildError, 'lacks signature.json'):
                producer.verify_bundle(dest, verify_keys=[pub1], require_signature=True)
            with self.assertRaisesRegex(BuildError, 'requires at least one --verify-key'):
                producer.verify_bundle(dest, require_signature=True)

            signed_dir = root / 'signed-bundle'
            producer.sign_bundle(dest, signed_dir, priv1)
            verified_manifest = producer.verify_bundle(signed_dir, verify_keys=[pub1], require_signature=True)
            self.assertEqual(verified_manifest['control_build_id'], cid)
            verified_hex = producer.verify_bundle(signed_dir, verify_keys=[pub1_hex], require_signature=True)
            self.assertEqual(verified_hex['package_id'], verified_manifest['package_id'])
            sig_doc = json.loads((signed_dir / 'signature.json').read_text())
            self.assertEqual(sig_doc['key_id'], key1_id)

            # Wrong key must fail.
            with self.assertRaisesRegex(BuildError, 'not in trusted keys'):
                producer.verify_bundle(signed_dir, verify_keys=[pub2], require_signature=True)

            # Deterministic .fhshell packing + verification.
            arc1 = root / 'shell-1.fhshell'
            arc2 = root / 'shell-2.fhshell'
            producer.pack_archive(dest, arc1, signing_key=priv1)
            producer.pack_archive(dest, arc2, signing_key=priv1)
            self.assertEqual(arc1.read_bytes(), arc2.read_bytes())
            self.assertEqual(
                producer.verify_archive(arc1, verify_keys=[pub1_hex], require_signature=True)['package_id'],
                verified_manifest['package_id'],
            )
            with self.assertRaisesRegex(BuildError, 'not in trusted keys'):
                producer.verify_archive(arc1, verify_keys=[pub2], require_signature=True)

            # Tampered signature or metadata must fail.
            bad_sig_dir = root / 'bad-sig'
            shutil.copytree(signed_dir, bad_sig_dir)
            sig_file = bad_sig_dir / 'signature.json'
            os.chmod(sig_file, 0o644)
            bad_doc = json.loads(sig_file.read_text())
            bad_doc['package_id'] = 'f' * 64
            sig_file.write_text(json.dumps(bad_doc, indent=2, sort_keys=True) + '\n')
            os.chmod(sig_file, 0o444)
            with self.assertRaisesRegex(BuildError, 'signature.json metadata or digest bindings differ'):
                producer.verify_bundle(bad_sig_dir)

            # Archive member traversal or non-regular file must fail.
            bad_arc = root / 'traversal.fhshell'
            with tarfile.open(bad_arc, 'w', format=tarfile.USTAR_FORMAT) as tf:
                sym = tarfile.TarInfo(name='evil')
                sym.type = tarfile.SYMTYPE
                sym.linkname = '/etc/passwd'
                tf.addfile(sym)
            with self.assertRaisesRegex(BuildError, 'not a regular file'):
                producer.verify_archive(bad_arc)

    def test_promoted_shell_rtl_passes_verilator_lint(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        rtl_dir = MISTEROSS / producer.SHELL_DIR
        for name in ('fes_de25_pr_core_bridge.v', 'pr_shell_bus.v', 'pr_video_mux.v', 'personas_realcore.v'):
            with self.subTest(file=name):
                res = subprocess.run(
                    ['verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME', str(rtl_dir / name)],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_pong_wrapper.v'):
            res = subprocess.run(
                [
                    'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                    f'-I{MISTEROSS / "cores/fes-pong/generated"}',
                    f'-I{MISTEROSS / "cores/fes-common/generated"}',
                    '--top-module', 'hdmi_pr_realcore_slot_pong',
                    str(MISTEROSS / 'cores/pong/rtl/pong_game.sv'),
                    str(MISTEROSS / 'cores/fes-common/rtl/fes_video_720p.v'),
                    str(MISTEROSS / 'cores/fes-pong/rtl/fes_gp.v'),
                    str(MISTEROSS / 'boards/de25nano/shared-rtl/fes_gp_crossing.v'),
                    str(rtl_dir / 'persona_pong_wrapper.v'),
                ],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_riscv_wrapper.v'):
            res = subprocess.run(
                [
                    'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME', '-Wno-UNUSEDSIGNAL',
                    f'-I{MISTEROSS / "cores/fes-common/generated"}',
                    '--top-module', 'hdmi_pr_realcore_slot_riscv',
                    str(MISTEROSS / 'cores/fes-common/rtl/riscv/fes_rv32_alu.sv'),
                    str(MISTEROSS / 'cores/fes-common/rtl/riscv/fes_rv32_csr.sv'),
                    str(MISTEROSS / 'cores/fes-common/rtl/riscv/fes_rv32_cpu.sv'),
                    str(MISTEROSS / 'cores/fes-riscv/rtl/fes_riscv_lane_ram.sv'),
                    str(MISTEROSS / 'cores/fes-riscv/rtl/fes_riscv_system.sv'),
                    str(MISTEROSS / 'cores/fes-common/rtl/fes_video_720p.v'),
                    str(MISTEROSS / 'cores/fes-common/rtl/fes_application_gp.v'),
                    str(MISTEROSS / 'boards/de25nano/shared-rtl/fes_gp_crossing.v'),
                    str(rtl_dir / 'persona_riscv_wrapper.v'),
                ],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

    def test_pr_core_bridge_registered_waitrequest_and_bounds_sim(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        bridge_v = MISTEROSS / producer.SHELL_DIR / 'fes_de25_pr_core_bridge.v'
        tb_cpp = r'''
#include "Vfes_de25_pr_core_bridge.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <vector>

struct Beat {
    uint32_t addr;
    uint8_t burst;
    bool read;
    bool write;
    uint32_t w0, w1, w2, w3;
    uint16_t be;
};

static uint64_t sim_time = 0;
double sc_time_stamp() { return double(sim_time); }

static void fail(const char* msg, uint64_t cyc) {
    std::fprintf(stderr, "FAIL @cyc=%llu: %s\n", static_cast<unsigned long long>(cyc), msg);
    std::exit(1);
}

static uint32_t win_ctrl_read(Vfes_de25_pr_core_bridge* t, uint8_t addr, uint64_t& cyc) {
    t->win_ctrl_address = addr;
    t->win_ctrl_read = 1;
    t->win_ctrl_write = 0;
    t->clk = 0; t->eval(); sim_time += 5;
    t->clk = 1; t->eval(); sim_time += 5; cyc++;
    t->win_ctrl_read = 0;
    t->clk = 0; t->eval(); sim_time += 5;
    uint32_t val = t->win_ctrl_readdata;
    if (!t->win_ctrl_readdatavalid) fail("win_ctrl_readdatavalid missing", cyc);
    t->clk = 1; t->eval(); sim_time += 5; cyc++;
    return val;
}

static void win_ctrl_write(Vfes_de25_pr_core_bridge* t, uint8_t addr, uint32_t data, uint64_t& cyc) {
    t->win_ctrl_address = addr;
    t->win_ctrl_byteenable = 0xf;
    t->win_ctrl_writedata = data;
    t->win_ctrl_write = 1;
    t->win_ctrl_read = 0;
    t->clk = 0; t->eval(); sim_time += 5;
    t->clk = 1; t->eval(); sim_time += 5; cyc++;
    t->win_ctrl_write = 0;
    t->clk = 0; t->eval(); sim_time += 5;
    if (!t->win_ctrl_writeresponsevalid || t->win_ctrl_response != 0)
        fail("win_ctrl_write failed", cyc);
    t->clk = 1; t->eval(); sim_time += 5; cyc++;
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    auto* t = new Vfes_de25_pr_core_bridge;
    uint64_t cyc = 0;

    auto step = [&](bool pulse_rvalid = false, uint32_t r0 = 0, bool pulse_wresp = false) {
        t->win_readdatavalid = pulse_rvalid ? 1 : 0;
        t->win_readdata[0] = r0; t->win_readdata[1] = 0; t->win_readdata[2] = 0; t->win_readdata[3] = 0;
        t->win_writeresponsevalid = pulse_wresp ? 1 : 0;
        t->clk = 0; t->eval(); sim_time += 5;
        t->clk = 1; t->eval(); sim_time += 5; cyc++;
    };

    t->reset_n = 0;
    t->pr_frozen = 1;
    t->win_waitrequest = 0;
    t->slot_win_read = 0;
    t->slot_win_write = 0;
    t->slot_win_burstcount = 1;
    for (int i = 0; i < 4; ++i) {
        step();
        if (t->slot_win_waitrequest != 1) fail("waitrequest must stay 1 during reset", cyc);
    }
    t->reset_n = 1;
    step();
    step();
    if (t->slot_win_waitrequest != 1) fail("waitrequest must stay 1 while frozen/ungranted", cyc);

    // 1. Grant window while frozen, verify ungranted stay-blocked before unfreeze, then unfreeze.
    const uint32_t base_lo = 0x30000000U;
    win_ctrl_write(t, 0x10, base_lo, cyc);
    win_ctrl_write(t, 0x14, 0, cyc);
    win_ctrl_write(t, 0x18, 0x10000000U, cyc);
    win_ctrl_write(t, 0x1c, 1, cyc);
    win_ctrl_write(t, 0x20, 0, cyc);
    win_ctrl_write(t, 0x0c, 1, cyc); // WIN_CMD_GRANT
    step();
    if (t->slot_win_waitrequest != 1) fail("waitrequest must stay 1 while pr_frozen=1", cyc);

    t->pr_frozen = 0;
    step();
    step();
    step();
    if (t->slot_win_waitrequest != 0) fail("waitrequest must drop to 0 after grant + unfreeze", cyc);
    if (t->slot_grant_valid != 1) fail("slot_grant_valid must assert", cyc);

    // 2. Back-to-back reads and 4-beat writes under alternating/random win_waitrequest backpressure.
    std::vector<Beat> tx;
    for (uint32_t i = 0; i < 6; ++i) {
        tx.push_back(Beat{0x00100000U + i * 0x40U, 2, true, false, 0, 0, 0, 0, 0xffff});
    }
    for (uint32_t b = 0; b < 4; ++b) {
        tx.push_back(Beat{0x00200000U + b * 0x10U, 4, false, true, 0xa000U + b, 0xb000U + b, 0, 0, uint16_t(0x00ffU + b)});
    }
    for (uint32_t b = 0; b < 4; ++b) {
        tx.push_back(Beat{0x00300000U + b * 0x10U, 4, false, true, 0xc000U + b, 0, 0, 0, 0xffff});
    }

    std::vector<Beat> captured;
    size_t idx = 0;
    uint32_t rbeats_owed = 0, wresp_owed = 0, write_rem = 0;
    for (int tick = 0; tick < 80; ++tick) {
        t->win_waitrequest = ((tick % 3) == 1 || (tick % 5) == 2) ? 1 : 0;
        if (idx < tx.size()) {
            const auto& b = tx[idx];
            t->slot_win_address = b.addr;
            t->slot_win_burstcount = b.burst;
            t->slot_win_read = b.read ? 1 : 0;
            t->slot_win_write = b.write ? 1 : 0;
            t->slot_win_writedata[0] = b.w0;
            t->slot_win_writedata[1] = b.w1;
            t->slot_win_writedata[2] = b.w2;
            t->slot_win_writedata[3] = b.w3;
            t->slot_win_byteenable = b.be;
        } else {
            t->slot_win_read = 0;
            t->slot_win_write = 0;
        }
        t->clk = 0; t->eval(); sim_time += 5;
        bool up_accept = (idx < tx.size()) && (t->slot_win_waitrequest == 0);
        bool dn_accept = (t->win_read || t->win_write) && (t->win_waitrequest == 0);
        if (t->win_read && t->win_write) fail("win_read and win_write both high", cyc);
        if (dn_accept) {
            captured.push_back(Beat{
                t->win_address, uint8_t(t->win_burstcount), t->win_read != 0, t->win_write != 0,
                t->win_writedata[0], t->win_writedata[1], t->win_writedata[2], t->win_writedata[3],
                uint16_t(t->win_byteenable)
            });
            if (t->win_read) rbeats_owed += t->win_burstcount;
            if (t->win_write) {
                if (write_rem == 0) {
                    wresp_owed++;
                    write_rem = t->win_burstcount - 1;
                } else {
                    write_rem--;
                }
            }
        }
        t->win_readdatavalid = (rbeats_owed > 0) ? 1 : 0;
        if (rbeats_owed > 0) rbeats_owed--;
        t->win_writeresponsevalid = (wresp_owed > 0 && (tick & 1) == 0) ? 1 : 0;
        if (t->win_writeresponsevalid) wresp_owed--;
        t->clk = 1; t->eval(); sim_time += 5; cyc++;
        if (up_accept) idx++;
    }
    t->slot_win_read = 0; t->slot_win_write = 0; t->win_waitrequest = 0;
    t->win_readdatavalid = 0; t->win_writeresponsevalid = 0;
    for (int i = 0; i < 8; ++i) step();
    if (idx != tx.size()) fail("not all upstream beats accepted", cyc);
    if (captured.size() != tx.size()) fail("downstream beat count mismatch", cyc);
    for (size_t i = 0; i < tx.size(); ++i) {
        if (captured[i].addr != base_lo + tx[i].addr ||
            captured[i].burst != tx[i].burst ||
            captured[i].read != tx[i].read ||
            captured[i].write != tx[i].write ||
            captured[i].w0 != tx[i].w0 ||
            captured[i].be != tx[i].be) {
            fail("captured downstream beat mismatch", cyc);
        }
    }
    uint32_t st = win_ctrl_read(t, 0x08, cyc);
    if ((st & 0x2U) == 0) fail("window_idle must be 1 after traffic completes", cyc);

    // 3. Out-of-bounds burst: must NOT forward to F2SDRAM, latches fault_outside (bit 9).
    t->slot_win_address = 0x0ffffff0U;
    t->slot_win_burstcount = 2;
    t->slot_win_read = 1;
    t->slot_win_write = 0;
    for (int i = 0; i < 8; ++i) {
        step();
        if (t->win_read || t->win_write) fail("OOB read must never forward to F2SDRAM", cyc);
    }
    t->slot_win_read = 0;
    if (t->slot_win_waitrequest != 1) fail("waitrequest must latch high on fault_outside", cyc);
    uint32_t flt = win_ctrl_read(t, 0x24, cyc);
    if ((flt & (1U << 9)) == 0) fail("WIN_FAULT bit 9 (fault_outside) missing", cyc);
    t->pr_frozen = 1;
    step(); step();
    win_ctrl_write(t, 0x0c, 2, cyc); // WIN_CMD_CLEAR

    // 4a. Mid-write-burst freeze with queued beat: 4-beat write, freeze after beat 0 leaves in_fifo -> beats 2,3 padded with be=0.
    win_ctrl_write(t, 0x0c, 1, cyc); // re-grant
    t->pr_frozen = 0;
    step(); step(); step();
    int total_writes = 0, padded_writes = 0;
    bool beat0_seen = false, wresp_sent = false;
    for (int tick = 0; tick < 20; ++tick) {
        if (tick < 4 && !t->pr_frozen) {
            t->slot_win_address = 0x00400000U + uint32_t(tick) * 0x10U;
            t->slot_win_burstcount = 4;
            t->slot_win_write = 1;
            t->slot_win_writedata[0] = 0xdeadbeefU;
            t->slot_win_byteenable = 0xffff;
        } else {
            t->slot_win_write = 0;
        }
        t->clk = 0; t->eval(); sim_time += 5;
        if (t->win_write && !t->win_waitrequest) {
            total_writes++;
            if (t->win_byteenable == 0) padded_writes++;
            if (!beat0_seen) {
                beat0_seen = true;
                t->pr_frozen = 1; // freeze mid-burst on the very next cycle
            }
        }
        bool fire_wresp = (beat0_seen && total_writes == 4 && !wresp_sent);
        t->win_writeresponsevalid = fire_wresp ? 1 : 0;
        if (fire_wresp) wresp_sent = true;
        t->clk = 1; t->eval(); sim_time += 5; cyc++;
    }
    t->win_writeresponsevalid = 0;
    step(); step();
    if (total_writes != 4 || padded_writes != 2) fail("mid-burst freeze did not emit 2 post-freeze padding beats", cyc);
    st = win_ctrl_read(t, 0x08, cyc);
    if ((st & 0x2U) == 0) fail("window_idle must be 1 after padded burst completes", cyc);
    win_ctrl_write(t, 0x0c, 2, cyc); // WIN_CMD_CLEAR

    // 4b. Mid-write-burst freeze after beat 0 with upstream gap: must emit 3 zero-be padding beats.
    win_ctrl_write(t, 0x0c, 1, cyc);
    t->pr_frozen = 0;
    step(); step(); step();
    total_writes = 0; padded_writes = 0; beat0_seen = false; wresp_sent = false;
    for (int tick = 0; tick < 20; ++tick) {
        if (tick == 0) {
            t->slot_win_address = 0x00410000U;
            t->slot_win_burstcount = 4;
            t->slot_win_write = 1;
            t->slot_win_writedata[0] = 0xcafebabeU;
            t->slot_win_byteenable = 0xffff;
        } else {
            t->slot_win_write = 0;
        }
        t->clk = 0; t->eval(); sim_time += 5;
        if (t->win_write && !t->win_waitrequest) {
            total_writes++;
            if (t->win_byteenable == 0) padded_writes++;
            if (!beat0_seen) {
                beat0_seen = true;
                t->pr_frozen = 1;
            }
        }
        bool fire_wresp = (beat0_seen && total_writes == 4 && !wresp_sent);
        t->win_writeresponsevalid = fire_wresp ? 1 : 0;
        if (fire_wresp) wresp_sent = true;
        t->clk = 1; t->eval(); sim_time += 5; cyc++;
    }
    t->win_writeresponsevalid = 0;
    step(); step();
    if (total_writes != 4 || padded_writes != 3) fail("mid-burst freeze after gap did not emit 3 padding beats", cyc);
    st = win_ctrl_read(t, 0x08, cyc);
    if ((st & 0x2U) == 0) fail("window_idle must be 1 after 4b padded burst", cyc);
    win_ctrl_write(t, 0x0c, 2, cyc);

    // 5. Ungranted access while unfrozen: never forwards, latches fault_no_grant (bit 8).
    t->pr_frozen = 0;
    step(); step();
    t->slot_win_address = 0x00001000U;
    t->slot_win_burstcount = 1;
    t->slot_win_write = 1;
    for (int i = 0; i < 6; ++i) {
        step();
        if (t->win_read || t->win_write) fail("ungranted write must never forward", cyc);
    }
    t->slot_win_write = 0;
    flt = win_ctrl_read(t, 0x24, cyc);
    if ((flt & (1U << 8)) == 0) fail("WIN_FAULT bit 8 (fault_no_grant) missing", cyc);

    std::printf("PASS\n");
    delete t;
    return 0;
}
'''
        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            tb_path = work / 'pr_core_bridge_tb.cpp'
            tb_path.write_text(tb_cpp, encoding='utf-8')
            subprocess.run(
                [
                    'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall',
                    '--top-module', 'fes_de25_pr_core_bridge',
                    '--Mdir', str(work / 'obj'),
                    str(bridge_v), str(tb_path),
                ],
                check=True, capture_output=True, text=True,
            )
            res = subprocess.run(
                [str(work / 'obj' / 'Vfes_de25_pr_core_bridge')],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
            self.assertIn('PASS', res.stdout)

    def test_pong_and_riscv_personas_dual_clock_gp_and_video_sim(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        fw_dir = MISTEROSS / 'cores/fes-riscv/firmware'
        subprocess.run([sys.executable, str(fw_dir / 'assemble.py'), '--check'], cwd=fw_dir.parent, check=True)
        rtl_dir = MISTEROSS / producer.SHELL_DIR

        common_tb_head = r'''
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <set>

static uint64_t sim_time = 0;
double sc_time_stamp() { return double(sim_time); }

static void fail(const char* msg, uint64_t tick) {
    std::fprintf(stderr, "FAIL @tick=%llu: %s\n", static_cast<unsigned long long>(tick), msg);
    std::exit(1);
}
'''
        pong_tb = common_tb_head + r'''
#include "Vhdmi_pr_realcore_slot_pong.h"
#include "verilated.h"

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    auto* top = new Vhdmi_pr_realcore_slot_pong;
    top->clk = 0; top->pixel_clk = 0;
    top->reset = 1; top->pixel_reset_n = 0;
    top->pr_req = 0; top->pr_address = 0; top->gpo = 0;
    top->win_grant_valid = 0; top->win_waitrequest = 1;
    top->win_readdatavalid = 0; top->win_writeresponsevalid = 0;
    for (int i = 0; i < 4; ++i) top->win_readdata[i] = 0;

    uint64_t sys_acc = 0, pix_acc = 0;
    auto step_ps = [&](uint64_t ps) {
        sys_acc += ps;
        pix_acc += ps;
        // 100 MHz (10000 ps period -> 5000 ps half) vs 74.25 MHz (~13468 ps -> 6734 ps half)
        if (sys_acc >= 5000) { sys_acc -= 5000; top->clk ^= 1; }
        if (pix_acc >= 6734) { pix_acc -= 6734; top->pixel_clk ^= 1; }
        top->eval();
        sim_time += ps;
    };
    uint64_t tick = 0;
    auto step_sys = [&]() {
        bool prev = top->clk;
        for (int k = 0; k < 20; ++k) {
            step_ps(2500);
            tick++;
            if (!prev && top->clk) break;
            prev = top->clk;
        }
    };

    auto step_pixel = [&]() {
        bool prev = top->pixel_clk;
        for (int k = 0; k < 20; ++k) {
            step_ps(3367);
            if (!prev && top->pixel_clk) break;
            prev = top->pixel_clk;
        }
    };

    for (int i = 0; i < 16; ++i) step_sys();
    top->reset = 0;
    for (int i = 0; i < 4; ++i) step_sys();
    top->pixel_reset_n = 1;
    for (int i = 0; i < 16; ++i) step_sys();

    // Verify PR slot ID read at address 0
    top->pr_address = 0; top->pr_req = 1;
    step_sys();
    top->pr_req = 0;
    bool got_id = false;
    for (int i = 0; i < 8; ++i) {
        if (top->pr_rsp_valid) {
            if (top->pr_rsp_data != 0xc0030004U) fail("unexpected pong PERSONA_ID", tick);
            got_id = true;
            break;
        }
        step_sys();
    }
    if (!got_id) fail("missing pr_rsp_valid for pong", tick);

    if ((top->gpi & 0xff000000U) != 0xf5000000U) fail("missing initial FES_GP signature", tick);

    bool next_toggle = true;
    auto gp_exchange = [&](uint8_t opcode, uint8_t index, uint16_t arg) -> uint16_t {
        uint32_t word = (next_toggle ? 0x80000000U : 0U) |
                        (uint32_t(opcode) << 24) |
                        (uint32_t(index) << 16) |
                        uint32_t(arg);
        top->gpo = word;
        for (int wait = 0; wait < 200; ++wait) {
            step_sys();
            uint32_t gpi = top->gpi;
            if ((gpi & 0xff000000U) != 0xf5000000U) fail("invalid GP signature during exchange", tick);
            bool ack = (gpi & 0x00800000U) != 0;
            if (ack == next_toggle) {
                if (gpi & 0x00400000U) fail("GP command rejected with error bit", tick);
                next_toggle = !next_toggle;
                return uint16_t(gpi & 0xffffU);
            }
        }
        fail("GP exchange timed out", tick);
        return 0;
    };

    if (gp_exchange(1, 0, 0) != 0x4546U) fail("pong MAGIC0 mismatch", tick);
    if (gp_exchange(1, 1, 0) != 0x3153U) fail("pong MAGIC1 mismatch", tick);
    if (gp_exchange(1, 7, 0) != 0x000fU) fail("pong caps mismatch", tick);
    gp_exchange(2, 0, 0); // HOLD_RESET
    gp_exchange(2, 0, 1); // RELEASE

    uint64_t active_pixels = 0, de_seen = 0, hs_seen = 0, vs_seen = 0, nonzero_pixels = 0;
    for (int f = 0; f < 1300000; ++f) {
        step_pixel();
        uint32_t mv = top->machine_video;
        bool de = (mv & (1U << 24)) != 0;
        bool hs = (mv & (1U << 25)) != 0;
        bool vs = (mv & (1U << 26)) != 0;
        uint32_t rgb = mv & 0xffffffU;
        if (top->video_active && de) {
            active_pixels++;
            if (rgb != 0) nonzero_pixels++;
        }
        if (hs) hs_seen++;
        if (vs) vs_seen++;
        if (de) de_seen++;
        if (active_pixels > 900000 && nonzero_pixels > 200 && hs_seen > 0 && vs_seen > 0) break;
    }
    if (de_seen == 0 || hs_seen == 0 || vs_seen == 0 || nonzero_pixels < 200)
        fail("pong failed to render active 720p pixels", tick);
    std::printf("PASS pong active_px=%llu nonzero_px=%llu\n",
                static_cast<unsigned long long>(active_pixels),
                static_cast<unsigned long long>(nonzero_pixels));
    delete top;
    return 0;
}
'''

        riscv_tb = common_tb_head + r'''
#include "Vhdmi_pr_realcore_slot_riscv.h"
#include "verilated.h"

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    auto* top = new Vhdmi_pr_realcore_slot_riscv;
    top->clk = 0; top->pixel_clk = 0;
    top->reset = 1; top->pixel_reset_n = 0;
    top->pr_req = 0; top->pr_address = 0; top->gpo = 0;
    top->win_grant_valid = 0; top->win_waitrequest = 1;
    top->win_readdatavalid = 0; top->win_writeresponsevalid = 0;
    for (int i = 0; i < 4; ++i) top->win_readdata[i] = 0;

    uint64_t sys_acc = 0, pix_acc = 0;
    auto step_ps = [&](uint64_t ps) {
        sys_acc += ps;
        pix_acc += ps;
        if (sys_acc >= 5000) { sys_acc -= 5000; top->clk ^= 1; }
        if (pix_acc >= 6734) { pix_acc -= 6734; top->pixel_clk ^= 1; }
        top->eval();
        sim_time += ps;
    };
    uint64_t tick = 0;
    auto step_sys = [&]() {
        bool prev = top->clk;
        for (int k = 0; k < 20; ++k) {
            step_ps(2500);
            tick++;
            if (!prev && top->clk) break;
            prev = top->clk;
        }
    };

    auto step_pixel = [&]() {
        bool prev = top->pixel_clk;
        for (int k = 0; k < 20; ++k) {
            step_ps(3367);
            if (!prev && top->pixel_clk) break;
            prev = top->pixel_clk;
        }
    };

    for (int i = 0; i < 16; ++i) step_sys();
    top->reset = 0;
    for (int i = 0; i < 4; ++i) step_sys();
    top->pixel_reset_n = 1;
    for (int i = 0; i < 16; ++i) step_sys();

    top->pr_address = 0; top->pr_req = 1;
    step_sys();
    top->pr_req = 0;
    bool got_id = false;
    for (int i = 0; i < 8; ++i) {
        if (top->pr_rsp_valid) {
            if (top->pr_rsp_data != 0xc0030005U) fail("unexpected riscv PERSONA_ID", tick);
            got_id = true;
            break;
        }
        step_sys();
    }
    if (!got_id) fail("missing pr_rsp_valid for riscv", tick);

    if ((top->gpi & 0xff000000U) != 0xf5000000U) fail("missing initial FES_APPLICATION signature", tick);

    bool next_toggle = true;
    auto gp_exchange = [&](uint8_t opcode, uint8_t index, uint16_t arg) -> uint16_t {
        uint32_t word = (next_toggle ? 0x80000000U : 0U) |
                        (uint32_t(opcode) << 24) |
                        (uint32_t(index) << 16) |
                        uint32_t(arg);
        top->gpo = word;
        for (int wait = 0; wait < 200; ++wait) {
            step_sys();
            uint32_t gpi = top->gpi;
            if ((gpi & 0xff000000U) != 0xf5000000U) fail("invalid application GP signature", tick);
            bool ack = (gpi & 0x00800000U) != 0;
            if (ack == next_toggle) {
                if (gpi & 0x00400000U) fail("application GP command rejected", tick);
                next_toggle = !next_toggle;
                return uint16_t(gpi & 0xffffU);
            }
        }
        fail("application GP exchange timed out", tick);
        return 0;
    };

    if (gp_exchange(1, 0, 0) != 0x4546U) fail("riscv MAGIC0 mismatch", tick);
    if (gp_exchange(1, 1, 0) != 0x3153U) fail("riscv MAGIC1 mismatch", tick);
    if (gp_exchange(1, 7, 0) != 0x0003U) fail("riscv caps mismatch", tick);
    gp_exchange(2, 0, 0); // HOLD_RESET
    gp_exchange(2, 0, 1); // RELEASE

    std::set<uint32_t> colors;
    uint64_t de_seen = 0, hs_seen = 0, vs_seen = 0, nonzero_pixels = 0;
    // Step ~1.8M pixel_clk cycles (~1.45 frames at 74.25 MHz) so firmware draws gradient+border+banner and scans out.
    for (int f = 0; f < 1800000; ++f) {
        step_pixel();
        uint32_t mv = top->machine_video;
        bool de = (mv & (1U << 24)) != 0;
        bool hs = (mv & (1U << 25)) != 0;
        bool vs = (mv & (1U << 26)) != 0;
        uint32_t rgb = mv & 0xffffffU;
        if (top->video_active && de) {
            if (rgb != 0) {
                nonzero_pixels++;
                if (colors.size() < 32) colors.insert(rgb);
            }
        }
        if (hs) hs_seen++;
        if (vs) vs_seen++;
        if (de) de_seen++;
        if (de_seen > 1100000 && colors.size() >= 16 && nonzero_pixels > 50000 && hs_seen > 0 && vs_seen > 0)
            break;
    }
    if (de_seen == 0 || hs_seen == 0 || vs_seen == 0 || colors.size() < 8 || nonzero_pixels < 1000)
        fail("riscv failed to render multi-color 720p framebuffer", tick);
    std::printf("PASS riscv colors=%zu nonzero_px=%llu\n",
                colors.size(), static_cast<unsigned long long>(nonzero_pixels));
    delete top;
    return 0;
}
'''

        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            pong_tb_path = work / 'pong_tb.cpp'
            pong_tb_path.write_text(pong_tb, encoding='utf-8')
            subprocess.run(
                [
                    'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall', '-Wno-DECLFILENAME',
                    f'-I{MISTEROSS / "cores/fes-pong/generated"}',
                    f'-I{MISTEROSS / "cores/fes-common/generated"}',
                    '--top-module', 'hdmi_pr_realcore_slot_pong',
                    '--Mdir', str(work / 'obj-pong'),
                    str(MISTEROSS / 'cores/pong/rtl/pong_game.sv'),
                    str(MISTEROSS / 'cores/fes-common/rtl/fes_video_720p.v'),
                    str(MISTEROSS / 'cores/fes-pong/rtl/fes_gp.v'),
                    str(MISTEROSS / 'boards/de25nano/shared-rtl/fes_gp_crossing.v'),
                    str(rtl_dir / 'persona_pong_wrapper.v'),
                    str(pong_tb_path),
                ],
                check=True, capture_output=True, text=True,
            )
            res_pong = subprocess.run(
                [str(work / 'obj-pong' / 'Vhdmi_pr_realcore_slot_pong')],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res_pong.returncode, 0, msg=res_pong.stdout + res_pong.stderr)
            self.assertIn('PASS pong', res_pong.stdout)

            lane_flags = []
            for idx in range(4):
                raw_lines = (fw_dir / f'firmware.lane{idx}.hex').read_text().splitlines()
                padded = '\n'.join([*raw_lines, *(['00'] * (8192 - len(raw_lines)))]) + '\n'
                p = work / f'riscv_lane{idx}.hex'
                p.write_text(padded, encoding='utf-8')
                lane_flags.append(f'-GFIRMWARE_LANE{idx}="{p}"')

            riscv_tb_path = work / 'riscv_tb.cpp'
            riscv_tb_path.write_text(riscv_tb, encoding='utf-8')
            subprocess.run(
                [
                    'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall', '-Wno-DECLFILENAME', '-Wno-UNUSEDSIGNAL',
                    f'-I{MISTEROSS / "cores/fes-common/generated"}',
                    *lane_flags,
                    '--top-module', 'hdmi_pr_realcore_slot_riscv',
                    '--Mdir', str(work / 'obj-riscv'),
                    str(MISTEROSS / 'cores/fes-common/rtl/riscv/fes_rv32_alu.sv'),
                    str(MISTEROSS / 'cores/fes-common/rtl/riscv/fes_rv32_csr.sv'),
                    str(MISTEROSS / 'cores/fes-common/rtl/riscv/fes_rv32_cpu.sv'),
                    str(MISTEROSS / 'cores/fes-riscv/rtl/fes_riscv_lane_ram.sv'),
                    str(MISTEROSS / 'cores/fes-riscv/rtl/fes_riscv_system.sv'),
                    str(MISTEROSS / 'cores/fes-common/rtl/fes_video_720p.v'),
                    str(MISTEROSS / 'cores/fes-common/rtl/fes_application_gp.v'),
                    str(MISTEROSS / 'boards/de25nano/shared-rtl/fes_gp_crossing.v'),
                    str(rtl_dir / 'persona_riscv_wrapper.v'),
                    str(riscv_tb_path),
                ],
                check=True, capture_output=True, text=True,
            )
            res_riscv = subprocess.run(
                [str(work / 'obj-riscv' / 'Vhdmi_pr_realcore_slot_riscv')],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res_riscv.returncode, 0, msg=res_riscv.stdout + res_riscv.stderr)
            self.assertIn('PASS riscv', res_riscv.stdout)


if __name__ == '__main__':
    unittest.main()
