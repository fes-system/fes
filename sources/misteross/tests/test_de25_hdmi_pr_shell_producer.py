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
    def test_cache_keys_bind_installation_contents_not_path(self):
        identities = {name: 'Version 26.3.0 sha256:' + 'b' * 64
                      for name in ('quartus', 'qsys', 'ipgenerate', 'pfg')}
        static_shell = {'tools': identities}

        def keys(path, digest):
            paths = {'quartus': Path(path) / 'quartus/bin/quartus_sh'}
            execution = {'installations': {path: digest}}
            fingerprint = producer.quartus_cache_fingerprint(identities, execution, paths)
            static_key = producer.static_cache_key(static_shell, fingerprint)
            personas = [producer.persona_cache_key(producer.persona_cache_material(
                static_key, 'c' * 64, pid, {})) for pid in ('idle', 'zx81')]
            return static_key, personas

        original = keys('/host-a/quartus', 'a' * 64)
        self.assertEqual(original, keys('/host-b/quartus', 'a' * 64))
        changed = keys('/host-a/quartus', 'd' * 64)
        self.assertNotEqual(original[0], changed[0])
        for before, after in zip(original[1], changed[1]):
            self.assertNotEqual(before, after)

    def test_selected_personas_and_control_build_id(self):
        self.assertEqual(
            producer.selected_personas('sms,coleco,sg1000,pc286,apple2,c64,atari_st,riscv,pcxt,486sx,idle,spectrum,pong,zx81'),
            ('idle', 'zx81', '486sx', 'pong', 'riscv', 'spectrum', 'c64', 'pcxt', 'atari_st', 'apple2', 'pc286', 'sg1000', 'coleco', 'sms'),
        )
        self.assertEqual(producer.selected_personas(['idle', 'pong', 'riscv']), ('idle', 'pong', 'riscv'))
        self.assertEqual(producer.selected_personas(['idle', 'zx81']), ('idle', 'zx81'))
        for bad in ([], ['zx81'], ['idle', 'idle'], ['idle', 'unknown']):
            with self.subTest(bad=bad), self.assertRaises(BuildError):
                producer.selected_personas(bad)

    def test_control_build_id_follows_static_shell_not_personas(self):
        roots = producer.STATIC_SOURCE_ROOTS
        source_inputs = {
            producer.RECIPE: '1' * 64,
            producer.ABI: '2' * 64,
            producer.QUARTUS_LOCK: '3' * 64,
            producer.VENDOR_LOCK: '4' * 64,
            'boards/de25nano/hdmi_pr_shell/personas_realcore.v': '5' * 64,
            'boards/de25nano/hdmi_pr_shell/pr_audio_mux.v': '6' * 64,
            'boards/de25nano/hdmi_pr_shell/persona_zx81_wrapper.v': '7' * 64,
            'cores/fes-zx81/rtl/zx81.v': '8' * 64,
            'boards/de25nano/mister_shell/machine_pll.ip': 'a' * 64,
            'boards/de25nano/shared-rtl/fes_de25_machine_audio.v': 'b' * 64,
            'cores/fes-common/rtl/fes_audio_output.v': 'c' * 64,
            'cores/fes-common/rtl/fes_audio_i2s.v': 'd' * 64,
            'cores/fes-common/rtl/fes_menu_audio_fifo.v': 'e' * 64,
            'cores/fes-common/rtl/fes_audio_capture_fifo.v': '1' * 64,
        }
        tools = {'quartus': 'Version 26.3.0 sha256:' + 'b' * 64}
        params = {name: 'value-' + name for name in producer.STATIC_PARAMETERS}
        params.update(personas='idle,zx81', execution_sha256='9' * 64, identity_policy='design-v1')

        def cid(inputs=source_inputs, tools=tools, params=params):
            return producer.control_build_id_for(
                producer.static_shell_projection(inputs, tools, params, roots))

        base = cid()
        self.assertIsNotNone(producer.HEX32_RE.fullmatch(base))
        static = producer.static_shell_projection(source_inputs, tools, params, roots)
        self.assertNotIn('boards/de25nano/hdmi_pr_shell/persona_zx81_wrapper.v', static['source_inputs'])
        self.assertNotIn('cores/fes-zx81/rtl/zx81.v', static['source_inputs'])
        self.assertIn('boards/de25nano/hdmi_pr_shell/pr_audio_mux.v', static['source_inputs'])
        self.assertEqual(set(static['parameters']), set(producer.STATIC_PARAMETERS))

        # Persona-only changes keep the id: persona RTL, persona shell wrapper,
        # persona selection, and host-bound execution identity.
        for path in ('boards/de25nano/hdmi_pr_shell/persona_zx81_wrapper.v', 'cores/fes-zx81/rtl/zx81.v'):
            with self.subTest(persona_input=path):
                self.assertEqual(cid(inputs={**source_inputs, path: 'f' * 64}), base)
        without_zx81 = {k: v for k, v in source_inputs.items()
                        if k not in ('cores/fes-zx81/rtl/zx81.v',
                                     'boards/de25nano/hdmi_pr_shell/persona_zx81_wrapper.v')}
        self.assertEqual(cid(inputs=without_zx81), base)
        self.assertEqual(cid(params={**params, 'personas': 'idle'}), base)
        self.assertEqual(cid(params={**params, 'execution_sha256': 'e' * 64}), base)

        # Static shell changes move it: static RTL, the idle slot, the locked
        # vendor archive and Quartus, the tool identity and the build settings.
        for path in ('boards/de25nano/hdmi_pr_shell/personas_realcore.v',
                     'boards/de25nano/hdmi_pr_shell/pr_audio_mux.v',
                     'boards/de25nano/mister_shell/machine_pll.ip',
                     'boards/de25nano/shared-rtl/fes_de25_machine_audio.v',
                     'cores/fes-common/rtl/fes_audio_output.v',
                     'cores/fes-common/rtl/fes_audio_i2s.v',
                     'cores/fes-common/rtl/fes_menu_audio_fifo.v',
                     'cores/fes-common/rtl/fes_audio_capture_fifo.v',
                     producer.VENDOR_LOCK, producer.QUARTUS_LOCK, producer.RECIPE):
            with self.subTest(static_input=path):
                self.assertNotEqual(cid(inputs={**source_inputs, path: 'f' * 64}), base)
        self.assertNotEqual(cid(tools={'quartus': 'Version 26.4.0 sha256:' + 'c' * 64}), base)
        for name in ('placement', 'routing', 'device', 'interface_sha256'):
            with self.subTest(parameter=name):
                self.assertNotEqual(cid(params={**params, name: 'changed'}), base)

        with self.assertRaisesRegex(BuildError, 'vendor.lock.toml'):
            producer.static_shell_projection(
                {k: v for k, v in source_inputs.items() if k != producer.VENDOR_LOCK}, tools, params, roots)
        with self.assertRaisesRegex(BuildError, 'placement'):
            producer.static_shell_projection(
                source_inputs, tools, {k: v for k, v in params.items() if k != 'placement'}, roots)

    def test_static_shell_of_real_records_ignores_persona_selection_and_revision(self):
        identities = {k: 'Version 26.3.0 sha256:' + 'b' * 64 for k in ('quartus', 'qsys', 'ipgenerate', 'pfg')}
        execution = {'version': 2, 'toolchain': 'quartus'}
        repo = 'https://github.com/fes-system/fes.git'
        rev = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=MISTEROSS, text=True).strip()
        small = producer.create_build_record(MISTEROSS, repo, rev, identities, execution, personas=('idle', 'zx81'))
        full = producer.create_build_record(MISTEROSS, repo, '1' * 40, identities, execution)
        self.assertNotEqual(build_identity(small), build_identity(full))
        static_small = producer.static_shell_for_record(MISTEROSS, small)
        static_full = producer.static_shell_for_record(MISTEROSS, full)
        self.assertEqual(static_small, static_full)
        self.assertEqual(producer.control_build_id_for(static_small), producer.control_build_id_for(static_full))
        self.assertFalse(producer.PERSONA_ONLY_PATHS & set(static_full['source_inputs']))
        self.assertTrue(producer.PERSONA_ONLY_PATHS <= set(json.loads(full)['source_inputs']))
        for tool in producer.PERSONA_TOOL_ROOTS:
            self.assertIn(tool, json.loads(small)['source_inputs'])
            self.assertNotIn(tool, static_full['source_inputs'])
        persona_words = ('pc386', 'zx81', '486', 'pong', 'riscv', 'spectrum', 'c64', 'atari', 'apple2', 'pc286', 'sg1000', 'coleco', 'sms', 'fes_pr_')
        self.assertEqual([path for path in static_full['source_inputs']
                          if any(word in path for word in persona_words)], [])
        other_execution = {'version': 2, 'toolchain': 'quartus', 'kernel': 'other-host'}
        moved = producer.create_build_record(MISTEROSS, repo, rev, identities, other_execution, personas=('idle', 'zx81'))
        self.assertEqual(producer.static_shell_for_record(MISTEROSS, moved), static_small)
        other_tools = dict(identities, quartus='Version 26.4.0 sha256:' + 'c' * 64)
        retooled = producer.create_build_record(MISTEROSS, repo, rev, other_tools, execution, personas=('idle', 'zx81'))
        self.assertNotEqual(producer.control_build_id_for(producer.static_shell_for_record(MISTEROSS, retooled)),
                            producer.control_build_id_for(static_small))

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
        self.assertEqual(decoded['parameters']['personas'], 'idle,zx81,486sx,pong,riscv,spectrum,c64,pcxt,atari_st,apple2,pc286,sg1000,coleco,sms')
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
            'boards/de25nano/hdmi_pr_shell/persona_riscv_wrapper.v',
            'cores/pong/rtl/pong_game.sv',
            'cores/fes-pong/rtl/fes_gp.v',
            'cores/fes-pong/generated/fes_gp.vh',
            'cores/fes-riscv/rtl/fes_riscv_system.sv',
            'cores/fes-common/rtl/riscv/fes_rv32_cpu.sv',
            'cores/fes-common/rtl/fes_application_gp.v',
            'cores/fes-common/generated/fes_application.vh',
            'cores/fes-riscv/firmware/firmware.S',
            'cores/fes-riscv/firmware/firmware.lane0.hex',
            'boards/de25nano/spectrum/hdmi_pr_persona/spectrum_pr_tape_store.v',
            'boards/de25nano/spectrum/hdmi_pr_persona/persona_spectrum_wrapper.v',
            'boards/de25nano/spectrum/hdmi_pr_persona/persona_spectrum.py',
            'boards/de25nano/spectrum/derive.py',
            'boards/de25nano/shared-rtl/fes_firmware_upload.v',
            'boards/de25nano/spectrum/fes_spectrum_firmware_rom.v',
            'boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh',
            'boards/de25nano/shared-rtl/fes_de25_raw_capture.v',
            'boards/de25nano/shared-rtl/fes_de25_raw_capture_dyn.v',
            'boards/de25nano/shared-rtl/fes_de25_hps_window_capture.v',
            'boards/de25nano/shared-rtl/fes_zx81_min_core.v',
            'boards/de25nano/shared-rtl/fes_zx81_raw_capture.v',
            'boards/de25nano/shared-rtl/fes_st_med_high_capture.v',
            'boards/de25nano/hdmi_pr_shell/fes_pr_window_capture_arbiter.v',
            'cores/fes-spectrum/rtl/spectrum_machine.sv',
            'cores/fes-spectrum/rtl/spectrum_ula.sv',
            'cores/fes-common/rtl/ay/zonx_ay.v',
            'boards/de25nano/hdmi_pr_shell/c64_pr_disk_store.v',
            'boards/de25nano/hdmi_pr_shell/persona_c64_wrapper.v',
            'boards/de25nano/c64/derive.py',
            'boards/de25nano/shared-rtl/fes_c64_firmware_rom.v',
            'cores/fes-c64/rtl/c64_machine.sv',
            'cores/fes-c64/rtl/c64_vic.v',
            'cores/fes-c64/rtl/c64_d64_medium.sv',
            'cores/fes-common/rtl/cpu6502/cpu6502.v',
            'boards/de25nano/hdmi_pr_shell/pcxt_pr_window_memory.v',
            'boards/de25nano/hdmi_pr_shell/persona_pcxt_wrapper.v',
            'boards/de25nano/pcxt/derive.py',
            'boards/de25nano/shared-rtl/fes_pcxt_firmware.v',
            'cores/fes-pcxt/rtl/pcxt_machine.sv',
            'cores/fes-pcxt/vendor/mcl86/i8088.sv',
            'cores/fes-common/generated/fes_pcxt_isa.vh',
            'boards/de25nano/hdmi_pr_shell/atari_st_pr_window_memory.v',
            'boards/de25nano/hdmi_pr_shell/persona_atari_st_wrapper.v',
            'boards/de25nano/atari-st/derive.py',
            'boards/de25nano/shared-rtl/fes_st_rom_sdram.v',
            'cores/fes-atari-st/rtl/st_system.sv',
            'cores/fes-atari-st/rtl/st_machine.sv',
            'cores/fes-atari-st/rtl/st_io.sv',
            'cores/fes-atari-st/rtl/st_native_low_video.sv',
            'cores/fes-atari-st/rtl/st_floppy.sv',
            'cores/fes-common/rtl/m68000/m68000.sv',
            'cores/fes-common/rtl/m68000/m68000_pkg.sv',
            'boards/de25nano/hdmi_pr_shell/apple2_pr_firmware_rom.v',
            'boards/de25nano/hdmi_pr_shell/apple2_pr_disk_store.v',
            'boards/de25nano/hdmi_pr_shell/apple2_pr_raw_capture.v',
            'boards/de25nano/hdmi_pr_shell/persona_apple2_wrapper.v',
            'cores/fes-apple2/rtl/apple2_machine.sv',
            'cores/fes-apple2/rtl/apple2_ram.v',
            'cores/fes-apple2/rtl/apple2_disk2_card.v',
            'cores/fes-apple2/rtl/apple2_disk2_drive.v',
            'cores/fes-common/rtl/cpu6502/cpu6502.v',
            'boards/de25nano/hdmi_pr_shell/persona_pc286_wrapper.v',
            'boards/de25nano/producers/hdmi_pr_personas/persona_pc286.py',
            'cores/fes-pc286/rtl/pc286_system.sv',
            'cores/fes-pc286/firmware.lock',
            'cores/fes-pc286/firmware/fes_at286/vga.lock',
            'cores/fes-pc386/firmware/fes_at/vga.asm',
            'cores/fes-pc386/firmware/fes_at/COPYING',
            'scripts/test_fes_i386_test386.py',
            'scripts/pc286_pipeline.py',
            'boards/de25nano/hdmi_pr_shell/persona_sg1000_wrapper.v',
            'boards/de25nano/producers/hdmi_pr_personas/persona_sg1000.py',
            'cores/fes-sg1000/rtl/sg1000_machine.sv',
            'boards/de25nano/hdmi_pr_shell/persona_coleco_wrapper.v',
            'boards/de25nano/producers/hdmi_pr_personas/persona_coleco.py',
            'cores/fes-coleco/rtl/coleco_machine.sv',
            'cores/fes-coleco/rtl/coleco_reset_rom.hex',
            'boards/de25nano/hdmi_pr_shell/persona_sms_wrapper.v',
            'boards/de25nano/producers/hdmi_pr_personas/persona_sms.py',
            'cores/fes-sms/rtl/sms_machine.sv',
            'cores/fes-sms/rtl/sms_vdp.sv',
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
        static_shell = producer.static_shell_for_record(MISTEROSS, record)
        cid = producer.control_build_id_for(static_shell)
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
                static_shell=static_shell,
                personas=personas,
            )
            manifest = producer.verify_bundle(dest)
            self.assertEqual(manifest['control_build_id'], cid)
            self.assertEqual(manifest['format'], producer.BUNDLE_FORMAT)
            self.assertEqual(manifest['format'], 2)
            self.assertEqual(manifest['contract'], 'de25-hdmi-pr-shell-v1')
            self.assertEqual(manifest['static_shell'], static_shell)
            self.assertEqual(manifest['build_id'], build_identity(record))

            def rewrite_manifest(name, mutate):
                copy = root / name
                shutil.copytree(dest, copy)
                path = copy / 'manifest.json'
                body = json.loads(path.read_text())
                mutate(body)
                body.pop('package_id')
                body['package_id'] = producer._manifest_package_id(body)
                os.chmod(path, 0o644)
                path.write_text(json.dumps(body, indent=2, sort_keys=True) + '\n')
                os.chmod(path, 0o444)
                return copy

            # Old (v1) derivation from build_id under schema v2 is refused.
            old_cid = hashlib.sha256(b'fes-de25-hdmi-pr-control-v1\0' + build_identity(record).encode()).hexdigest()[:32]

            def old_derivation(body):
                body['control_build_id'] = old_cid
                for entry in body['personas']:
                    entry['selection']['control_build_id'] = old_cid
            with self.assertRaisesRegex(BuildError, 'control_build_id differs from its static shell identity'):
                producer.verify_bundle(rewrite_manifest('v2-old-derivation', old_derivation))
            # Schema v1 is refused even with the new derivation.
            with self.assertRaisesRegex(BuildError, 'format 1 is no longer accepted'):
                producer.verify_bundle(rewrite_manifest('v1-new-derivation', lambda body: body.update(format=1)))
            # Static shell must be a faithful projection of build-inputs.json.
            def forge_input(body):
                body['static_shell']['source_inputs'][producer.RECIPE] = '0' * 64
            with self.assertRaisesRegex(BuildError, 'static_shell source input differs'):
                producer.verify_bundle(rewrite_manifest('forged-static-input', forge_input))
            def forge_param(body):
                body['static_shell']['parameters']['personas'] = 'idle,zx81'
            with self.assertRaisesRegex(BuildError, 'static_shell parameter set differs'):
                producer.verify_bundle(rewrite_manifest('persona-param', forge_param))
            def drop_static(body):
                del body['static_shell']
            with self.assertRaisesRegex(BuildError, 'static_shell keys differ'):
                producer.verify_bundle(rewrite_manifest('no-static', drop_static))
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

            # Capture metadata: idle refuses capture; persona mismatch/empty refused.
            def idle_capture(body):
                for entry in body['personas']:
                    if entry['id'] == 'idle':
                        entry['capture'] = 'de25-native'
            with self.assertRaisesRegex(BuildError, 'idle persona cannot declare capture'):
                producer.verify_bundle(rewrite_manifest('idle-capture', idle_capture))

            def empty_capture(body):
                for entry in body['personas']:
                    if entry['id'] == 'zx81':
                        entry['capture'] = ''
            with self.assertRaisesRegex(BuildError, 'omitted or non-empty'):
                producer.verify_bundle(rewrite_manifest('empty-capture', empty_capture))

            def wrong_capture(body):
                for entry in body['personas']:
                    if entry['id'] == 'zx81':
                        entry['capture'] = 'pc386-native' if producer.PERSONAS['zx81'].get('capture') != 'pc386-native' else 'de25-native'
            with self.assertRaisesRegex(BuildError, 'capture mode differs'):
                producer.verify_bundle(rewrite_manifest('wrong-capture', wrong_capture))

            # Export with capture in SPEC emits it in manifest.json and verifies.
            cap_dest = root / 'sealed-capture-bundle'
            cap_personas = dict(producer.PERSONAS)
            cap_personas['zx81'] = dict(cap_personas['zx81'], capture='de25-native')
            from unittest import mock
            with mock.patch.object(producer, 'PERSONAS', cap_personas):
                producer.export_bundle(
                    cap_dest,
                    record_bytes=record,
                    signoff=signoff,
                    shell_rbf=shell_rbf,
                    persona_rbfs=prbfs,
                    root_qdb_sha256='e' * 64,
                    pof0={'region_id': producer.EXPECTED_REGION_ID, 'hash': pof_hash},
                    static_shell=static_shell,
                    personas=personas,
                )
                cap_manifest = producer.verify_bundle(cap_dest)
            by_id = {entry['id']: entry for entry in cap_manifest['personas']}
            self.assertNotIn('capture', by_id['idle'])
            self.assertEqual(by_id['zx81']['capture'], 'de25-native')

    def test_sign_and_pack_archive_roundtrip_and_refusals(self):
        if shutil.which('openssl') is None:
            self.skipTest('openssl unavailable')
        identities = {k: 'Version 26.3.0 sha256:' + 'b' * 64 for k in ('quartus', 'qsys', 'ipgenerate', 'pfg')}
        execution = {'version': 2, 'toolchain': 'quartus'}
        rev = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=MISTEROSS, text=True).strip()
        personas = ('idle', 'zx81')
        record = producer.create_build_record(MISTEROSS, 'https://github.com/fes-system/fes.git', rev,
                                              identities, execution, personas=personas)
        static_shell = producer.static_shell_for_record(MISTEROSS, record)
        cid = producer.control_build_id_for(static_shell)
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
                static_shell=static_shell,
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
        for name in ('fes_de25_pr_core_bridge.v', 'pr_shell_bus.v', 'pr_audio_mux.v',
                     'personas_realcore.v', '../spectrum/hdmi_pr_persona/spectrum_pr_tape_store.v',
                     'c64_pr_disk_store.v', 'pcxt_pr_window_memory.v',
                     'atari_st_pr_window_memory.v', 'fes_pr_window_capture_arbiter.v',
                     'apple2_pr_firmware_rom.v', 'apple2_pr_disk_store.v'):
            with self.subTest(file=Path(name).name):
                extra = []
                if name == 'fes_de25_pr_core_bridge.v':
                    extra = [
                        str(MISTEROSS / 'cores/fes-common/rtl/fes_menu_audio_fifo.v'),
                        str(MISTEROSS / 'cores/fes-common/rtl/fes_audio_capture_fifo.v'),
                    ]
                res = subprocess.run(
                    ['verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                     str((rtl_dir / name).resolve()), *extra],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='fes_de25_machine_audio.v'):
            res = subprocess.run(
                [
                    'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                    str(MISTEROSS / 'boards/de25nano/shared-rtl/fes_de25_machine_audio.v'),
                    str(MISTEROSS / 'cores/fes-common/rtl/fes_audio_output.v'),
                    str(MISTEROSS / 'cores/fes-common/rtl/fes_audio_i2s.v'),
                ],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_pcxt_wrapper.v'):
            explore = producer._load_explore(MISTEROSS)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                qsf = explore.stage_pcxt_sources(stage_root, stage_root / 'out')
                pcxt_dir = stage_root / 'fes_pcxt'
                rtl_files = [
                    str(pcxt_dir / line.split('fes_pcxt/', 1)[1])
                    for line in qsf.splitlines()
                    if 'fes_pcxt/' in line and line.endswith(('.sv', '.v'))
                ]
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall',
                        *(f'-Wno-{w}' for w in (
                            'UNUSEDSIGNAL', 'UNUSEDPARAM', 'UNOPTFLAT', 'CASEINCOMPLETE',
                            'CASEOVERLAP', 'WIDTHTRUNC', 'WIDTHEXPAND', 'SYNCASYNCNET',
                            'PINCONNECTEMPTY', 'DECLFILENAME', 'IMPLICITSTATIC', 'VARHIDDEN',
                            'CASEX', 'BLKSEQ', 'BLKANDNBLK', 'MULTITOP', 'IMPLICIT',
                            'PINMISSING', 'WIDTH', 'UNDRIVEN', 'LATCH', 'MULTIDRIVEN',
                            'COMBDLY', 'INITIALDLY', 'SELRANGE', 'TIMESCALEMOD',
                            'UNUSEDGENVAR', 'GENUNNAMED', 'ASCRANGE', 'LITENDIAN',
                            'PROCASSWIRE',
                        )),
                        f'-I{pcxt_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_pcxt',
                        *rtl_files,
                    ],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_atari_st_wrapper.v'):
            explore = producer._load_explore(MISTEROSS)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                explore.stage_atari_st_sources(stage_root, stage_root / 'out')
                st_dir = stage_root / 'fes_atari_st'
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                        '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                        '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                        '-Wno-BLKANDNBLK', '-Wno-MULTIDRIVEN', '-Wno-ALWCOMBORDER',
                        '-Wno-VARHIDDEN', '-Wno-UNOPTFLAT', '-Wno-GENUNNAMED', '-Wno-INITIALDLY', '-Wno-SYNCASYNCNET',
                        f'-I{st_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_atari_st',
                        *(str(st_dir / name) for name in (
                            'm68000_pkg.sv', 'm68000_ucode.sv', 'm68000_decode.sv', 'm68000_alu.sv',
                            'm68000_muldiv.sv', 'm68000_bus.sv', 'm68000.sv', 'st_cpu.sv',
                            'st_mfp.sv', 'st_acia.sv', 'st_ikbd.sv', 'zonx_ay.v',
                            'st_ym_mix_rom.sv', 'st_ym_mixer.sv', 'st_ym_filter.sv', 'st_ym2149.sv',
                            'st_floppy_writer.sv', 'st_floppy.sv', 'st_media_writer.sv', 'st_media_port.sv',
                            'st_io.sv', 'st_machine.sv', 'st_system.sv',
                            'st_native_low_video.sv', 'fes_st_med_high_capture.v',
                            'fes_de25_raw_capture_dyn.v', 'fes_hps_ddr_guard.v',
                            'fes_de25_hps_window_capture.v',
                            'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v',
                            'fes_st_rom_sdram.v', 'atari_st_pr_window_memory.v',
                            'fes_pr_window_capture_arbiter.v',
                            'persona_atari_st_wrapper.v',
                        )),
                    ],
                    cwd=st_dir,
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_apple2_wrapper.v'):
            explore = producer._load_explore(MISTEROSS)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                qsf = explore.stage_apple2_sources(stage_root, stage_root / 'out')
                a2_dir = stage_root / 'fes_apple2'
                rtl_files = [
                    str(a2_dir / line.split('fes_apple2/', 1)[1])
                    for line in qsf.splitlines()
                    if 'fes_apple2/' in line and line.endswith(('.sv', '.v'))
                ]
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                        '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                        '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                        '-Wno-CASEINCOMPLETE', '-Wno-CASEX', '-Wno-CASEOVERLAP', '-Wno-SYNCASYNCNET',
                        f'-I{a2_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_apple2',
                        *rtl_files,
                    ],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_c64_wrapper.v'):
            explore = producer._load_explore(MISTEROSS)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                explore.stage_c64_sources(stage_root, stage_root / 'out')
                c64_dir = stage_root / 'fes_c64'
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                        '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                        '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                        '-Wno-CASEINCOMPLETE', '-Wno-CASEX', '-Wno-CASEOVERLAP', '-Wno-SYNCASYNCNET',
                        f'-I{c64_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_c64',
                        *(str(c64_dir / name) for name in (
                            'cpu6502.v', 'cpu6502_alu.v',
                            'c64_vic_graphics_pixels.sv', 'c64_vic_sprite_pixels.sv',
                            'c64_vic_collisions.sv', 'c64_vic_fetch.sv', 'c64_vic_sprite_fetch.sv',
                            'c64_vic.v',
                            'c64_sid_envelope.sv', 'c64_sid_oscillator.sv', 'c64_sid_wave_tables.sv',
                            'c64_sid_svf.sv', 'c64_sid.v',
                            'c64_cia.v', 'c64_via.v', 'c64_drive1541.sv', 'c64_gcr_read.v',
                            'c64_d64_medium.sv', 'c64_keyboard.v', 'c64_ram.v', 'c64_color_ram.v',
                            'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v', 'fes_c64_firmware_rom.v',
                            'c64_machine.sv', 'c64_pr_disk_store.v',
                            'fes_de25_raw_capture.v', 'fes_hps_ddr_guard.v',
                            'fes_de25_hps_window_capture.v',
                            'persona_c64_wrapper.v',
                        )),
                    ],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_atari_st_wrapper.v'):
            explore = producer._load_explore(MISTEROSS)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                explore.stage_atari_st_sources(stage_root, stage_root / 'out')
                st_dir = stage_root / 'fes_atari_st'
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                        '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                        '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                        '-Wno-BLKANDNBLK', '-Wno-MULTIDRIVEN', '-Wno-ALWCOMBORDER',
                        '-Wno-VARHIDDEN', '-Wno-UNOPTFLAT', '-Wno-GENUNNAMED', '-Wno-INITIALDLY', '-Wno-SYNCASYNCNET',
                        f'-I{st_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_atari_st',
                        *(str(st_dir / name) for name in (
                            'm68000_pkg.sv', 'm68000_ucode.sv', 'm68000_decode.sv', 'm68000_alu.sv',
                            'm68000_muldiv.sv', 'm68000_bus.sv', 'm68000.sv', 'st_cpu.sv',
                            'st_mfp.sv', 'st_acia.sv', 'st_ikbd.sv', 'zonx_ay.v',
                            'st_ym_mix_rom.sv', 'st_ym_mixer.sv', 'st_ym_filter.sv', 'st_ym2149.sv',
                            'st_floppy_writer.sv', 'st_floppy.sv', 'st_media_writer.sv', 'st_media_port.sv',
                            'st_io.sv', 'st_machine.sv', 'st_system.sv',
                            'st_native_low_video.sv', 'fes_st_med_high_capture.v',
                            'fes_de25_raw_capture_dyn.v', 'fes_hps_ddr_guard.v',
                            'fes_de25_hps_window_capture.v',
                            'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v',
                            'fes_st_rom_sdram.v', 'atari_st_pr_window_memory.v',
                            'fes_pr_window_capture_arbiter.v',
                            'persona_atari_st_wrapper.v',
                        )),
                    ],
                    cwd=st_dir,
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_pong_wrapper.v'):
            explore = producer._load_explore(MISTEROSS)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                qsf = explore.stage_pong_sources(stage_root, stage_root / 'out')
                pong_dir = stage_root / 'fes_pong'
                rtl_files = [
                    str(pong_dir / line.split('fes_pong/', 1)[1])
                    for line in qsf.splitlines()
                    if 'fes_pong/' in line and line.endswith(('.sv', '.v'))
                ]
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME', '-Wno-SYNCASYNCNET',
                        f'-I{pong_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_pong',
                        *rtl_files,
                    ],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_riscv_wrapper.v'):
            explore = producer._load_explore(MISTEROSS)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                qsf = explore.stage_riscv_sources(stage_root, stage_root / 'out')
                rv_dir = stage_root / 'fes_riscv'
                rtl_files = [
                    str(rv_dir / line.split('fes_riscv/', 1)[1])
                    for line in qsf.splitlines()
                    if 'fes_riscv/' in line and line.endswith(('.sv', '.v'))
                ]
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME', '-Wno-UNUSEDSIGNAL', '-Wno-SYNCASYNCNET',
                        f'-I{rv_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_riscv',
                        *rtl_files,
                    ],
                    cwd=stage_root,
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_spectrum_wrapper.v'):
            explore = producer._load_explore(MISTEROSS)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                explore.stage_spectrum_sources(stage_root, stage_root / 'out')
                spec_dir = stage_root / 'fes_spectrum'
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                        '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                        '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ', '-Wno-SYNCASYNCNET',
                        f'-I{spec_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_spectrum',
                        *(str(spec_dir / name) for name in (
                            'fes_z80_alu.sv', 'fes_z80_engine.sv', 'fes_z80_bus.sv', 'fes_z80_nmos.sv',
                            'spectrum_contention.sv', 'spectrum_ula.sv', 'spectrum_beta.sv',
                            'spectrum_fdd.sv', 'spectrum_upd765.sv', 'spectrum_machine.sv',
                            'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v',
                            'fes_spectrum_firmware_rom.v', 'spectrum_pr_tape_store.v',
                            'spectrum_ram.v', 'spectrum_tape.v', 'spectrum_snapshot.v',
                            'spectrum_keyboard.v', 'spectrum_audio.v',
                            'fes_de25_raw_capture.v', 'fes_hps_ddr_guard.v',
                            'fes_de25_hps_window_capture.v',
                            'zonx_ay.v', 'persona_spectrum_wrapper.v',
                        )),
                    ],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_pcxt_wrapper.v'):
            explore = producer._load_explore(MISTEROSS)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                qsf = explore.stage_pcxt_sources(stage_root, stage_root / 'out')
                pcxt_dir = stage_root / 'fes_pcxt'
                rtl_files = [
                    str(pcxt_dir / line.split('fes_pcxt/', 1)[1])
                    for line in qsf.splitlines()
                    if 'fes_pcxt/' in line and line.endswith(('.sv', '.v'))
                ]
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall',
                        *(f'-Wno-{w}' for w in (
                            'UNUSEDSIGNAL', 'UNUSEDPARAM', 'UNOPTFLAT', 'CASEINCOMPLETE',
                            'CASEOVERLAP', 'WIDTHTRUNC', 'WIDTHEXPAND', 'SYNCASYNCNET',
                            'PINCONNECTEMPTY', 'DECLFILENAME', 'IMPLICITSTATIC', 'VARHIDDEN',
                            'CASEX', 'BLKSEQ', 'BLKANDNBLK', 'MULTITOP', 'IMPLICIT',
                            'PINMISSING', 'WIDTH', 'UNDRIVEN', 'LATCH', 'MULTIDRIVEN',
                            'COMBDLY', 'INITIALDLY', 'SELRANGE', 'TIMESCALEMOD',
                            'UNUSEDGENVAR', 'GENUNNAMED', 'ASCRANGE', 'LITENDIAN',
                            'PROCASSWIRE',
                        )),
                        f'-I{pcxt_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_pcxt',
                        *rtl_files,
                    ],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_atari_st_wrapper.v'):
            explore = producer._load_explore(MISTEROSS)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                explore.stage_atari_st_sources(stage_root, stage_root / 'out')
                st_dir = stage_root / 'fes_atari_st'
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                        '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                        '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                        '-Wno-BLKANDNBLK', '-Wno-MULTIDRIVEN', '-Wno-ALWCOMBORDER',
                        '-Wno-VARHIDDEN', '-Wno-UNOPTFLAT', '-Wno-GENUNNAMED', '-Wno-INITIALDLY', '-Wno-SYNCASYNCNET',
                        f'-I{st_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_atari_st',
                        *(str(st_dir / name) for name in (
                            'm68000_pkg.sv', 'm68000_ucode.sv', 'm68000_decode.sv', 'm68000_alu.sv',
                            'm68000_muldiv.sv', 'm68000_bus.sv', 'm68000.sv', 'st_cpu.sv',
                            'st_mfp.sv', 'st_acia.sv', 'st_ikbd.sv', 'zonx_ay.v',
                            'st_ym_mix_rom.sv', 'st_ym_mixer.sv', 'st_ym_filter.sv', 'st_ym2149.sv',
                            'st_floppy_writer.sv', 'st_floppy.sv', 'st_media_writer.sv', 'st_media_port.sv',
                            'st_io.sv', 'st_machine.sv', 'st_system.sv',
                            'st_native_low_video.sv', 'fes_st_med_high_capture.v',
                            'fes_de25_raw_capture_dyn.v', 'fes_hps_ddr_guard.v',
                            'fes_de25_hps_window_capture.v',
                            'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v',
                            'fes_st_rom_sdram.v', 'atari_st_pr_window_memory.v',
                            'fes_pr_window_capture_arbiter.v',
                            'persona_atari_st_wrapper.v',
                        )),
                    ],
                    cwd=st_dir,
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_apple2_wrapper.v'):
            explore = producer._load_explore(MISTEROSS)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                qsf = explore.stage_apple2_sources(stage_root, stage_root / 'out')
                a2_dir = stage_root / 'fes_apple2'
                rtl_files = [
                    str(a2_dir / line.split('fes_apple2/', 1)[1])
                    for line in qsf.splitlines()
                    if 'fes_apple2/' in line and line.endswith(('.sv', '.v'))
                ]
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                        '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                        '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                        '-Wno-CASEINCOMPLETE', '-Wno-CASEX', '-Wno-CASEOVERLAP', '-Wno-SYNCASYNCNET',
                        f'-I{a2_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_apple2',
                        *rtl_files,
                    ],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_c64_wrapper.v'):
            explore = producer._load_explore(MISTEROSS)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                explore.stage_c64_sources(stage_root, stage_root / 'out')
                c64_dir = stage_root / 'fes_c64'
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                        '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                        '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                        '-Wno-CASEINCOMPLETE', '-Wno-CASEX', '-Wno-CASEOVERLAP', '-Wno-SYNCASYNCNET',
                        f'-I{c64_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_c64',
                        *(str(c64_dir / name) for name in (
                            'cpu6502.v', 'cpu6502_alu.v',
                            'c64_vic_graphics_pixels.sv', 'c64_vic_sprite_pixels.sv',
                            'c64_vic_collisions.sv', 'c64_vic_fetch.sv', 'c64_vic_sprite_fetch.sv',
                            'c64_vic.v',
                            'c64_sid_envelope.sv', 'c64_sid_oscillator.sv', 'c64_sid_wave_tables.sv',
                            'c64_sid_svf.sv', 'c64_sid.v',
                            'c64_cia.v', 'c64_via.v', 'c64_drive1541.sv', 'c64_gcr_read.v',
                            'c64_d64_medium.sv', 'c64_keyboard.v', 'c64_ram.v', 'c64_color_ram.v',
                            'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v', 'fes_c64_firmware_rom.v',
                            'c64_machine.sv', 'c64_pr_disk_store.v',
                            'fes_de25_raw_capture.v', 'fes_hps_ddr_guard.v',
                            'fes_de25_hps_window_capture.v',
                            'persona_c64_wrapper.v',
                        )),
                    ],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_atari_st_wrapper.v'):
            explore = producer._load_explore(MISTEROSS)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                explore.stage_atari_st_sources(stage_root, stage_root / 'out')
                st_dir = stage_root / 'fes_atari_st'
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                        '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                        '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                        '-Wno-BLKANDNBLK', '-Wno-MULTIDRIVEN', '-Wno-ALWCOMBORDER',
                        '-Wno-VARHIDDEN', '-Wno-UNOPTFLAT', '-Wno-GENUNNAMED', '-Wno-INITIALDLY', '-Wno-SYNCASYNCNET',
                        f'-I{st_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_atari_st',
                        *(str(st_dir / name) for name in (
                            'm68000_pkg.sv', 'm68000_ucode.sv', 'm68000_decode.sv', 'm68000_alu.sv',
                            'm68000_muldiv.sv', 'm68000_bus.sv', 'm68000.sv', 'st_cpu.sv',
                            'st_mfp.sv', 'st_acia.sv', 'st_ikbd.sv', 'zonx_ay.v',
                            'st_ym_mix_rom.sv', 'st_ym_mixer.sv', 'st_ym_filter.sv', 'st_ym2149.sv',
                            'st_floppy_writer.sv', 'st_floppy.sv', 'st_media_writer.sv', 'st_media_port.sv',
                            'st_io.sv', 'st_machine.sv', 'st_system.sv',
                            'st_native_low_video.sv', 'fes_st_med_high_capture.v',
                            'fes_de25_raw_capture_dyn.v', 'fes_hps_ddr_guard.v',
                            'fes_de25_hps_window_capture.v',
                            'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v',
                            'fes_st_rom_sdram.v', 'atari_st_pr_window_memory.v',
                            'fes_pr_window_capture_arbiter.v',
                            'persona_atari_st_wrapper.v',
                        )),
                    ],
                    cwd=st_dir,
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_pc286_wrapper.v'):
            with tempfile.TemporaryDirectory() as temp:
                pc286_dir, rtl_files, include_flags = self._prepare_pc286_behavioral(Path(temp))
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall',
                        '-Wno-DECLFILENAME', '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL',
                        '-Wno-UNUSEDPARAM', '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND',
                        '-Wno-BLKSEQ', '-Wno-CASEINCOMPLETE', '-Wno-SYNCASYNCNET',
                        str(MISTEROSS / 'cores/fes-pc386/sim/pc386.vlt'),
                        str(MISTEROSS / 'cores/fes-pc286/sim/pc286.vlt'),
                        *include_flags,
                        f'-I{pc286_dir}',
                        '-DQUARTUS=1',
                        '--top-module', 'hdmi_pr_realcore_slot_pc286',
                        *rtl_files,
                    ],
                    cwd=pc286_dir,
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        import importlib.util
        for pid, folder, top_name in (
            ('sg1000', 'fes_sg1000', 'hdmi_pr_realcore_slot_sg1000'),
            ('coleco', 'fes_coleco', 'hdmi_pr_realcore_slot_coleco'),
            ('sms', 'fes_sms', 'hdmi_pr_realcore_slot_sms'),
        ):
            with self.subTest(file=f'persona_{pid}_wrapper.v'):
                spec = importlib.util.spec_from_file_location(
                    f'test_lint_{pid}',
                    MISTEROSS / f'boards/de25nano/producers/hdmi_pr_personas/persona_{pid}.py',
                )
                mod = importlib.util.module_from_spec(spec)
                spec.loader.exec_module(mod)
                with tempfile.TemporaryDirectory() as temp:
                    stage_root = Path(temp)
                    qsf = mod.stage_sources(stage_root, stage_root / 'out')
                    p_dir = stage_root / folder
                    rtl_files = [
                        str(p_dir / line.split(f'{folder}/', 1)[1])
                        for line in qsf.splitlines()
                        if f'{folder}/' in line and line.endswith(('.sv', '.v'))
                    ]
                    res = subprocess.run(
                        [
                            'verilator', *lint_config(), '--lint-only', '-Wall',
                            '-Wno-DECLFILENAME', '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL',
                            '-Wno-UNUSEDPARAM', '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND',
                            '-Wno-BLKSEQ', '-Wno-CASEINCOMPLETE', '-Wno-CASEOVERLAP', '-Wno-SYNCASYNCNET',
                            f'-I{p_dir}',
                            '-DQUARTUS=1',
                            '-DFES_HPS_DDR_GUARD_RESET=1',
                            '--top-module', top_name,
                            *rtl_files,
                        ],
                        cwd=stage_root,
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
    t->menu_audio_pop = 0;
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

    // 5. MENU audio FIFO CSR check at computer offset 0x0c (magic 0x4d41, push, active, clear via 0x08[0]).
    auto comp_read = [&](uint32_t addr) -> uint32_t {
        t->computer_address = addr;
        t->computer_read = 1;
        step();
        t->computer_read = 0;
        if (!t->computer_readdatavalid) fail("computer_readdatavalid missing", cyc);
        return t->computer_readdata;
    };
    auto comp_write = [&](uint32_t addr, uint32_t data) {
        t->computer_address = addr;
        t->computer_byteenable = 0xf;
        t->computer_writedata = data;
        t->computer_write = 1;
        step();
        t->computer_write = 0;
    };
    t->menu_audio_pop = 0;
    uint32_t ma_idle = comp_read(0x0c);
    if ((ma_idle >> 16) != 0x4d41U || (ma_idle & 0xfffU) != 0U || (ma_idle & (1U << 12)) == 0U)
        fail("menu_audio idle CSR mismatch", cyc);
    comp_write(0x0c, 0x12345678U);
    uint32_t ma_after = comp_read(0x0c);
    if ((ma_after & 0xfffU) != 1U || !t->menu_audio_active)
        fail("menu_audio push did not raise level/active", cyc);
    t->menu_audio_pop = 1;
    step();
    t->menu_audio_pop = 0;
    step();
    uint32_t ma_popped = comp_read(0x0c);
    if ((ma_popped & 0xfffU) != 0U || (ma_popped & (1U << 12)) == 0U || !t->menu_audio_active)
        fail("menu_audio ext_pop did not drain FIFO while keeping active high", cyc);
    for (int i = 0; i < 3; ++i) {
        t->menu_audio_pop = 1;
        step();
        t->menu_audio_pop = 0;
        step();
    }
    if (t->menu_audio_active)
        fail("menu_audio remained active after 3 drain pulses", cyc);
    comp_write(0x0c, 0x9abcdef0U);
    if (!t->menu_audio_active)
        fail("menu_audio push before clear did not raise active", cyc);
    comp_write(0x08, 1U);
    uint32_t ma_clr = comp_read(0x0c);
    if ((ma_clr & 0xfffU) != 0U || (ma_clr & (1U << 12)) == 0U || t->menu_audio_active)
        fail("menu_audio clear did not empty/silence FIFO", cyc);

    // 6. Generic audio capture FIFO CSR check at computer offsets 0x28/0x2c (magic 0x4143).
    // Step 5 pulsed menu_audio_pop 4 times; clearing 0x28 discards them before idle check.
    uint32_t ac_pre = comp_read(0x28);
    if ((ac_pre >> 16) != 0x4143U || (ac_pre & 0xfffU) != 4U)
        fail("audio_capture did not record step-5 menu_audio_pop ticks", cyc);
    comp_write(0x28, 1U);
    uint32_t ac_idle = comp_read(0x28);
    if ((ac_idle >> 16) != 0x4143U || (ac_idle & 0xfffU) != 0U || (ac_idle & (1U << 12)) == 0U)
        fail("audio_capture idle CSR mismatch", cyc);
    if (comp_read(0x2c) != 0U)
        fail("audio_capture empty pop did not return 0", cyc);
    t->audio_cap_left = 0x1234U;
    t->audio_cap_right = 0xabcdU;
    t->menu_audio_pop = 1;
    step();
    t->audio_cap_left = 0x5555U;
    t->audio_cap_right = 0xaaaaU;
    step();
    t->menu_audio_pop = 0;
    uint32_t ac_lvl = comp_read(0x28);
    if ((ac_lvl & 0xfffU) != 2U || (ac_lvl & (1U << 12)) != 0U)
        fail("audio_capture push did not raise level to 2", cyc);
    if (comp_read(0x2c) != 0x1234abcdU)
        fail("audio_capture first pop mismatch", cyc);
    if (comp_read(0x2c) != 0x5555aaaaU)
        fail("audio_capture second pop mismatch", cyc);
    if ((comp_read(0x28) & 0xfffU) != 0U || comp_read(0x2c) != 0U)
        fail("audio_capture did not drain to empty", cyc);
    t->audio_cap_left = 0x0102U;
    t->audio_cap_right = 0x0304U;
    t->menu_audio_pop = 1;
    step();
    t->menu_audio_pop = 0;
    comp_write(0x28, 1U);
    uint32_t ac_clr = comp_read(0x28);
    if ((ac_clr & 0xfffU) != 0U || (ac_clr & (1U << 12)) == 0U || (ac_clr & (1U << 14)) != 0U)
        fail("audio_capture clear did not empty FIFO", cyc);
    // Unfreeze (pr_frozen 1->0) also auto-clears capture FIFO.
    t->pr_frozen = 1;
    step(); step();
    t->menu_audio_pop = 1;
    step();
    t->menu_audio_pop = 0;
    if ((comp_read(0x28) & 0xfffU) != 1U)
        fail("audio_capture push before unfreeze failed", cyc);
    t->pr_frozen = 0;
    step(); step();
    if ((comp_read(0x28) & 0xfffU) != 0U)
        fail("audio_capture did not auto-clear on unfreeze", cyc);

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
                    str(bridge_v),
                    str(MISTEROSS / 'cores/fes-common/rtl/fes_menu_audio_fifo.v'),
                    str(MISTEROSS / 'cores/fes-common/rtl/fes_audio_capture_fifo.v'),
                    str(tb_path),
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
        explore = producer._load_explore(MISTEROSS)

        common_tb_head = r'''
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <set>
#include <vector>

static uint64_t sim_time = 0;
double sc_time_stamp() { return double(sim_time); }

static void fail(const char* msg, uint64_t tick) {
    std::fprintf(stderr, "FAIL @tick=%llu: %s\n", static_cast<unsigned long long>(tick), msg);
    std::exit(1);
}

static uint32_t read_u32(const std::vector<uint8_t>& mem, uint32_t off) {
    return uint32_t(mem[off]) | (uint32_t(mem[off + 1]) << 8) |
           (uint32_t(mem[off + 2]) << 16) | (uint32_t(mem[off + 3]) << 24);
}
'''
        pong_tb = common_tb_head + r'''
#include "Vhdmi_pr_realcore_slot_pong.h"
#include "verilated.h"

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    auto* top = new Vhdmi_pr_realcore_slot_pong;
    top->clk = 0;
    top->reset = 1;
    top->pr_req = 0; top->pr_address = 0; top->gpo = 0;
    top->win_grant_valid = 1; top->win_waitrequest = 0;
    top->win_readdatavalid = 0; top->win_writeresponsevalid = 0;
    for (int i = 0; i < 4; ++i) top->win_readdata[i] = 0;

    std::vector<uint8_t> ddr(16u * 1024u * 1024u, 0u);
    uint32_t wburst_rem = 0, wburst_addr = 0;
    uint64_t tick = 0;
    int committed_slot = -1;
    auto step_sys = [&]() {
        top->win_writeresponsevalid = 0;
        if (top->win_write) {
            const uint32_t bc = top->win_burstcount ? top->win_burstcount : 1u;
            const uint32_t addr = (wburst_rem == 0) ? (top->win_address & ~0xfu) : wburst_addr;
            if (addr + 16u > ddr.size()) fail("pong capture write out of range", tick);
            for (int w = 0; w < 4; ++w) {
                const uint32_t val = top->win_writedata[w];
                for (int b = 0; b < 4; ++b) {
                    if ((top->win_byteenable >> (w * 4 + b)) & 1u)
                        ddr[addr + w * 4 + b] = static_cast<uint8_t>((val >> (b * 8)) & 0xffu);
                }
            }
            if (wburst_rem == 0) wburst_rem = bc - 1u; else --wburst_rem;
            wburst_addr = addr + 16u;
            if (wburst_rem == 0) top->win_writeresponsevalid = 1;
            for (int s = 0; s < 3; ++s) {
                const uint32_t tr = 0x00a00000u + uint32_t(s) * 0x00200000u + 0x00200000u - 64u;
                const uint32_t seq = read_u32(ddr, tr + 0u);
                if (seq >= 1u && read_u32(ddr, tr + 44u) == 0x31495646u && read_u32(ddr, tr + 40u) == seq)
                    committed_slot = s;
            }
        }
        top->clk = 1; top->eval();
            top->clk = 0; top->eval();
        ++tick;
    };

    for (int i = 0; i < 16; ++i) step_sys();
    top->reset = 0;
    for (int i = 0; i < 16; ++i) step_sys();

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
                        (uint32_t(opcode) << 24) | (uint32_t(index) << 16) | uint32_t(arg);
        top->gpo = word;
        for (int wait = 0; wait < 200; ++wait) {
            step_sys();
            uint32_t gpi = top->gpi;
            if ((gpi & 0xff000000U) != 0xf5000000U) fail("invalid GP signature during exchange", tick);
            if (((gpi & 0x00800000U) != 0) == next_toggle) {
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
    gp_exchange(2, 0, 0);
    gp_exchange(2, 0, 1);

    for (int f = 0; f < 400000 && committed_slot < 0; ++f) step_sys();
    if (committed_slot < 0) fail("pong failed to commit FVI1 frame", tick);
    const uint32_t base = 0x00a00000u + uint32_t(committed_slot) * 0x00200000u;
    const uint32_t tr = base + 0x00200000u - 64u;
    const uint32_t dims = read_u32(ddr, tr + 4u);
    const uint32_t w = dims & 0xffffu, h = dims >> 16;
    if (w != 320u || h != 240u) fail("pong FVI1 dimensions mismatch", tick);
    if (read_u32(ddr, base + 0x1ff800u + 4u) != 0x00ffffffu) fail("pong palette[1] not white", tick);
    uint64_t nz = 0;
    for (uint32_t y = 0; y < h; ++y)
        for (uint32_t x = 0; x < w; ++x)
            if (ddr[base + y * 800u + x] != 0) ++nz;
    if (nz < 100u) fail("pong FVI1 frame has too few nonzero pixels", tick);
    std::printf("PASS pong fvi1=%ux%u slot=%d nz=%llu\n", w, h, committed_slot,
                static_cast<unsigned long long>(nz));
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
    top->clk = 0;
    top->reset = 1;
    top->pr_req = 0; top->pr_address = 0; top->gpo = 0;
    top->win_grant_valid = 1; top->win_waitrequest = 0;
    top->win_readdatavalid = 0; top->win_writeresponsevalid = 0;
    for (int i = 0; i < 4; ++i) top->win_readdata[i] = 0;

    std::vector<uint8_t> ddr(16u * 1024u * 1024u, 0u);
    uint32_t wburst_rem = 0, wburst_addr = 0;
    uint64_t tick = 0;
    int committed_slot = -1;
    uint32_t last_seq = 0;
    auto step_sys = [&]() {
        top->win_writeresponsevalid = 0;
        if (top->win_write) {
            const uint32_t bc = top->win_burstcount ? top->win_burstcount : 1u;
            const uint32_t addr = (wburst_rem == 0) ? (top->win_address & ~0xfu) : wburst_addr;
            if (addr + 16u > ddr.size()) fail("riscv capture write out of range", tick);
            for (int w = 0; w < 4; ++w) {
                const uint32_t val = top->win_writedata[w];
                for (int b = 0; b < 4; ++b) {
                    if ((top->win_byteenable >> (w * 4 + b)) & 1u)
                        ddr[addr + w * 4 + b] = static_cast<uint8_t>((val >> (b * 8)) & 0xffu);
                }
            }
            if (wburst_rem == 0) wburst_rem = bc - 1u; else --wburst_rem;
            wburst_addr = addr + 16u;
            if (wburst_rem == 0) top->win_writeresponsevalid = 1;
            for (int s = 0; s < 3; ++s) {
                const uint32_t tr = 0x00a00000u + uint32_t(s) * 0x00200000u + 0x00200000u - 64u;
                const uint32_t seq = read_u32(ddr, tr + 0u);
                if (seq > last_seq && read_u32(ddr, tr + 44u) == 0x31495646u && read_u32(ddr, tr + 40u) == seq) {
                    last_seq = seq;
                    committed_slot = s;
                }
            }
        }
        top->clk = 1; top->eval();
            top->clk = 0; top->eval();
        ++tick;
    };

    for (int i = 0; i < 16; ++i) step_sys();
    top->reset = 0;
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
                        (uint32_t(opcode) << 24) | (uint32_t(index) << 16) | uint32_t(arg);
        top->gpo = word;
        for (int wait = 0; wait < 200; ++wait) {
            step_sys();
            uint32_t gpi = top->gpi;
            if ((gpi & 0xff000000U) != 0xf5000000U) fail("invalid application GP signature", tick);
            if (((gpi & 0x00800000U) != 0) == next_toggle) {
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
    if (gp_exchange(1, 7, 0) != 0x0903U) fail("riscv caps mismatch (expected 0x0903)", tick);
    gp_exchange(2, 0, 0);
    gp_exchange(2, 0, 1);

    // Wait for a second FVI1 frame (~1.7M cycles) so firmware has finished drawing gradient+banner+box.
    for (int f = 0; f < 2200000 && last_seq < 2u; ++f) step_sys();
    if (committed_slot < 0) fail("riscv failed to commit FVI1 frame", tick);
    const uint32_t base = 0x00a00000u + uint32_t(committed_slot) * 0x00200000u;
    const uint32_t tr = base + 0x00200000u - 64u;
    const uint32_t dims = read_u32(ddr, tr + 4u);
    const uint32_t w = dims & 0xffffu, h = dims >> 16;
    if (w != 160u || h != 120u) fail("riscv FVI1 dimensions mismatch", tick);
    std::set<uint32_t> colors;
    uint64_t nz = 0;
    for (uint32_t y = 0; y < h; ++y) {
        for (uint32_t x = 0; x < w; ++x) {
            uint8_t idx = ddr[base + y * 800u + x];
            uint32_t rgb = read_u32(ddr, base + 0x1ff800u + uint32_t(idx) * 4u);
            if (rgb != 0u) {
                ++nz;
                if (colors.size() < 64u) colors.insert(rgb);
            }
        }
    }
    if (colors.size() < 8u || nz < 1000u) fail("riscv FVI1 frame missing multi-color framebuffer", tick);
    std::printf("PASS riscv fvi1=%ux%u seq=%u colors=%zu nz=%llu\n", w, h, last_seq,
                colors.size(), static_cast<unsigned long long>(nz));
    delete top;
    return 0;
}
'''

        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            pong_qsf = explore.stage_pong_sources(work, work / 'out-pong')
            pong_dir = work / 'fes_pong'
            pong_rtl = [
                str(pong_dir / line.split('fes_pong/', 1)[1])
                for line in pong_qsf.splitlines()
                if 'fes_pong/' in line and line.endswith(('.sv', '.v'))
            ]
            pong_tb_path = work / 'pong_tb.cpp'
            pong_tb_path.write_text(pong_tb, encoding='utf-8')
            subprocess.run(
                [
                    'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall', '-Wno-DECLFILENAME', '-Wno-SYNCASYNCNET',
                    f'-I{pong_dir}',
                    '-DQUARTUS=1',
                    '-DFES_HPS_DDR_GUARD_RESET=1',
                    '--top-module', 'hdmi_pr_realcore_slot_pong',
                    '--Mdir', str(work / 'obj-pong'),
                    *pong_rtl,
                    str(pong_tb_path),
                ],
                cwd=work,
                check=True, capture_output=True, text=True,
            )
            res_pong = subprocess.run(
                [str(work / 'obj-pong' / 'Vhdmi_pr_realcore_slot_pong')],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res_pong.returncode, 0, msg=res_pong.stdout + res_pong.stderr)
            self.assertIn('PASS pong', res_pong.stdout)

            rv_qsf = explore.stage_riscv_sources(work, work / 'out-rv')
            rv_dir = work / 'fes_riscv'
            rv_rtl = [
                str(rv_dir / line.split('fes_riscv/', 1)[1])
                for line in rv_qsf.splitlines()
                if 'fes_riscv/' in line and line.endswith(('.sv', '.v'))
            ]
            lane_flags = [f'-GFIRMWARE_LANE{idx}="{work / f"riscv_lane{idx}.hex"}"' for idx in range(4)]
            riscv_tb_path = work / 'riscv_tb.cpp'
            riscv_tb_path.write_text(riscv_tb, encoding='utf-8')
            subprocess.run(
                [
                    'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall', '-Wno-DECLFILENAME', '-Wno-UNUSEDSIGNAL', '-Wno-SYNCASYNCNET',
                    f'-I{rv_dir}',
                    '-DQUARTUS=1',
                    '-DFES_HPS_DDR_GUARD_RESET=1',
                    *lane_flags,
                    '--top-module', 'hdmi_pr_realcore_slot_riscv',
                    '--Mdir', str(work / 'obj-riscv'),
                    *rv_rtl,
                    str(riscv_tb_path),
                ],
                cwd=work,
                check=True, capture_output=True, text=True,
            )
            res_riscv = subprocess.run(
                [str(work / 'obj-riscv' / 'Vhdmi_pr_realcore_slot_riscv')],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res_riscv.returncode, 0, msg=res_riscv.stdout + res_riscv.stderr)
            self.assertIn('PASS riscv', res_riscv.stdout)

    def test_spectrum_pr_persona_firmware_video_and_tape_sim(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        explore = producer._load_explore(MISTEROSS)
        spec_tb = r'''
#include "Vhdmi_pr_realcore_slot_spectrum.h"
#include "Vhdmi_pr_realcore_slot_spectrum___024root.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <iterator>
#include <string>
#include <vector>

[[noreturn]] static void fail(const char* msg, uint64_t tick) {
    std::fprintf(stderr, "FAIL[spectrum] tick=%llu: %s\n", static_cast<unsigned long long>(tick), msg);
    std::exit(1);
}

static uint32_t crc32(const std::vector<uint8_t>& bytes) {
    uint32_t c = 0xffffffffu;
    for (uint8_t b : bytes) {
        c ^= b;
        for (int i = 0; i < 8; ++i) c = (c & 1u) ? (c >> 1) ^ 0xedb88320u : (c >> 1);
    }
    return c ^ 0xffffffffu;
}

static std::vector<uint8_t> read_bin(const char* path) {
    std::ifstream in(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(in), {}};
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    if (argc != 3) return 2;
    const auto firmware = read_bin(argv[1]);
    const auto tape = read_bin(argv[2]);
    if (firmware.size() != 16384 || tape.size() <= 16) fail("missing diagnostic inputs", 0);

    auto* top = new Vhdmi_pr_realcore_slot_spectrum;
    auto& root = *top->rootp;
    top->clk = 0;
    top->reset = 1;
    top->pr_req = 0;
    top->pr_address = 0;
    top->gpo = 0;
    top->win_grant_valid = 0;
    top->win_waitrequest = 0;
    top->win_grant_valid = 1;
    top->win_waitrequest = 0;
    top->win_readdata = {};
    top->win_readdatavalid = 0;
    top->win_writeresponsevalid = 0;
    top->eval();

    uint64_t next_sys = 0, next_pix = 0, tick = 0;
    uint32_t cap_writes = 0;
    uint32_t wburst_rem = 0, wburst_addr = 0;
    bool cap_magic_seen = false;
    std::vector<uint8_t> ddr(16u * 1024u * 1024u, 0u);
    auto step_tick = [&]() {
        next_sys += 5000;
        if (!top->clk) {
            top->win_writeresponsevalid = 0;
            if (top->win_write) {
                const uint32_t bc = top->win_burstcount ? top->win_burstcount : 1u;
                const uint32_t addr = (wburst_rem == 0) ? (top->win_address & ~0xfu) : wburst_addr;
                if (addr + 16u > ddr.size()) fail("capture write out of 16 MiB range", tick);
                ++cap_writes;
                for (int w = 0; w < 4; ++w) {
                    const uint32_t val = top->win_writedata[w];
                    for (int b = 0; b < 4; ++b) {
                        if ((top->win_byteenable >> (w * 4 + b)) & 1u)
                            ddr[addr + w * 4 + b] = static_cast<uint8_t>((val >> (b * 8)) & 0xffu);
                    }
                }
                if (wburst_rem == 0) wburst_rem = bc - 1u; else --wburst_rem;
                wburst_addr = addr + 16u;
                if (wburst_rem == 0) top->win_writeresponsevalid = 1;
                for (uint32_t slot = 0; slot < 3u; ++slot) {
                    const uint32_t tr = 0x00a00000u + slot * 0x00200000u + 0x00200000u - 64u + 44u;
                    const uint32_t magic = uint32_t(ddr[tr]) | (uint32_t(ddr[tr + 1]) << 8) |
                                           (uint32_t(ddr[tr + 2]) << 16) | (uint32_t(ddr[tr + 3]) << 24);
                    if (magic == 0x31495646u) cap_magic_seen = true;
                }
            }
        }
        top->clk = !top->clk;
        top->eval();
        ++tick;
    };
    auto step_sys = [&](uint64_t cycles) {
        for (uint64_t i = 0; i < cycles;) {
            step_tick();
            if (top->clk && next_sys <= next_pix + 5000) {
                // count only rising clk edges cleanly below
            }
            if (top->clk) {
                // Only advance when clk actually rose on this step_tick:
                // checked by caller via clk==1 and even transition count
                ++i;
            }
        }
    };
    (void)step_sys;
    auto run_sys_cycles = [&](uint64_t cycles) {
        int prev = top->clk;
        for (uint64_t i = 0; i < cycles;) {
            step_tick();
            if (top->clk && !prev) ++i;
            prev = top->clk;
        }
    };

    // Simulate dirty Agilex 5 PR flip-flop power-up state before slot reset.
    root.hdmi_pr_realcore_slot_spectrum__DOT__firmware__DOT__state = 2u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__firmware__DOT__armed = 1u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__firmware__DOT__begin_next = 2u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__firmware__DOT__received = 0x1234u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__firmware__DOT__acknowledged = 1u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__firmware__DOT__forwarded = 1u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__unit0_state = 3u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__gp_mailbox__DOT__begin_next = 2u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__gp_mailbox__DOT__active = 1u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__gp_mailbox__DOT__acknowledged_toggle = 1u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__gp_mailbox__DOT__response_error = 1u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__gp_mailbox__DOT__response_data = 0x0003u;
    top->gpo = 0x82000000u;
    run_sys_cycles(24);
    top->gpo = 0;
    top->reset = 0;
    run_sys_cycles(16);

    // 1. Check PR slot register ID 0xc0030006.
    top->pr_address = 0;
    top->pr_req = 1;
    bool got_id = false;
    for (int i = 0; i < 16; ++i) {
        run_sys_cycles(1);
        if (top->pr_rsp_valid) {
            if (top->pr_rsp_data != 0xc0030006u) fail("PR ID mismatch", tick);
            got_id = true;
            break;
        }
    }
    top->pr_req = 0;
    if (!got_id) fail("PR ID response missing", tick);

    // 2. GP exchange helper.
    bool toggle = false;
    auto gp = [&](uint32_t op, uint32_t idx, uint32_t arg, bool expect_err = false, uint32_t err_code = 0) -> uint16_t {
        toggle = !toggle;
        top->gpo = (toggle ? 0x80000000u : 0u) | (op << 24) | (idx << 16) | (arg & 0xffffu);
        for (int i = 0; i < 8192; ++i) {
            run_sys_cycles(1);
            const uint32_t w = top->gpi;
            if ((w >> 24) == 0xf5 && (((w >> 23) & 1u) == static_cast<uint32_t>(toggle))) {
                const bool is_err = (w & 0x400000u) != 0;
                if (expect_err) {
                    if (!is_err || (w & 0xffffu) != err_code) fail("expected GP error missing or mismatched", tick);
                    return static_cast<uint16_t>(w);
                }
                if (is_err) {
                    std::fprintf(stderr, "GP op=%u idx=%u err=%u\n", op, idx, w & 0xffffu);
                    fail("GP command rejected", tick);
                }
                return static_cast<uint16_t>(w);
            }
        }
        fail("GP exchange timed out", tick);
    };

    if (gp(1, 0, 0) != 0x4546) fail("identity magic mismatch", tick);
    if (gp(1, 4, 0) != 4) fail("ABI tag mismatch", tick);
    if (gp(1, 7, 0) != 0x302fu) fail("capabilities mismatch (expected 0x302f)", tick);
    if (gp(1, 8, 0) != 0x0000u || gp(1, 14, 0) != 0x03c0u || gp(1, 15, 0) != 0x0600u)
        fail("build_id words mismatch", tick);

    // 3. Execution release refused before firmware upload.
    gp(2, 0, 1, true, 4);

    // 4. Firmware upload (16 KiB) + commit + release.
    if (gp(29, 0, 0) != 16384u) fail("firmware bytes low mismatch", tick);
    if (gp(29, 2, 0) != 0u) fail("firmware initial state not empty", tick);
    if (gp(29, 3, 0) != 0u || gp(29, 4, 0) != 0u) fail("firmware received not reset", tick);
    const uint32_t fw_crc = crc32(firmware);
    gp(30, 0, firmware.size() & 0xffffu);
    gp(30, 1, firmware.size() >> 16);
    gp(30, 2, fw_crc & 0xffffu);
    gp(30, 3, fw_crc >> 16);
    for (size_t i = 0; i < firmware.size(); i += 2) {
        const uint16_t word = static_cast<uint16_t>(firmware[i]) |
            (static_cast<uint16_t>(firmware[i + 1]) << 8);
        gp(31, static_cast<uint32_t>((i / 2) & 0xffu), word);
    }
    gp(32, 0, 0);
    if (gp(29, 2, 0) != 2u) fail("firmware state not ready after commit", tick);
    gp(2, 0, 1);

    // 5. Upload PZX tape into BRAM unit 0 (using unaligned 7 + tail chunks).
    const uint32_t tape_crc = crc32(tape);
    gp(6, 0, tape.size() & 0xffffu);
    gp(6, 1, tape.size() >> 16);
    gp(6, 2, tape_crc & 0xffffu);
    gp(6, 3, tape_crc >> 16);
    for (size_t offset = 0, len = 7; offset < tape.size();
         offset += len, len = std::min<size_t>(512, tape.size() - offset)) {
        gp(7, 0, offset & 0xffffu);
        gp(7, 1, offset >> 16);
        gp(7, 2, len);
        for (size_t i = 0; i < len; i += 2) {
            const uint16_t lo = tape[offset + i];
            const uint16_t hi = (i + 1 < len) ? tape[offset + i + 1] : 0u;
            gp(8, static_cast<uint32_t>(i / 2), lo | (hi << 8));
        }
    }
    gp(9, 0, 0);
    if (gp(5, 5, 0) != 3u) fail("tape state did not reach ready", tick);

    // 6. Wait for FVI1 raw capture writes and turbo tape decode into $8100..$8103.
    const uint8_t expected[4] = {0xa5, 0x3c, 0x81, 0x7e};
    auto ram = [&](unsigned off) {
        return root.hdmi_pr_realcore_slot_spectrum__DOT__machine__DOT__ram__DOT__bank__BRA__1__KET____DOT__mem[off];
    };
    bool tape_decoded = false;
    for (uint64_t step_n = 0; step_n < 120000000ull; ++step_n) {
        run_sys_cycles(10000ull);
        if (ram(0x100) == expected[0] && ram(0x101) == expected[1] &&
            ram(0x102) == expected[2] && ram(0x103) == expected[3]) {
            tape_decoded = true;
            if (cap_magic_seen && cap_writes > 0) break;
        }
        if (step_n * 10000ull >= 55000000ull) fail("timed out waiting for Spectrum capture + PZX tape load", tick);
    }
    if (!cap_magic_seen || cap_writes == 0 || !tape_decoded)
        fail("Spectrum PR capture checks incomplete", tick);

    std::printf("PASS spectrum_pr_slot cap_writes=%u FVI1=1 tape_decoded=1\n", cap_writes);
    delete top;
    return 0;
}
'''
        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            explore.stage_spectrum_sources(work, work / 'out')
            spec_dir = work / 'fes_spectrum'
            diag_dir = work / 'diag'
            subprocess.run(
                [sys.executable, str(MISTEROSS / 'cores/fes-spectrum/diagnostic/firmware.py'),
                 '--output-dir', str(diag_dir)],
                check=True,
            )
            tb_path = work / 'spec_tb.cpp'
            tb_path.write_text(spec_tb, encoding='utf-8')
            subprocess.run(
                [
                    'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall', '-Wno-DECLFILENAME',
                    '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                    '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ', '-Wno-SYNCASYNCNET',
                    f'-I{spec_dir}',
                    '-DFES_HPS_DDR_GUARD_RESET=1',
                    '--top-module', 'hdmi_pr_realcore_slot_spectrum',
                    '--Mdir', str(work / 'obj-spectrum'),
                    *(str(spec_dir / name) for name in (
                        'fes_z80_alu.sv', 'fes_z80_engine.sv', 'fes_z80_bus.sv', 'fes_z80_nmos.sv',
                        'spectrum_contention.sv', 'spectrum_ula.sv', 'spectrum_beta.sv',
                        'spectrum_fdd.sv', 'spectrum_upd765.sv', 'spectrum_machine.sv',
                        'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v',
                        'fes_spectrum_firmware_rom.v', 'spectrum_pr_tape_store.v',
                        'spectrum_ram.v', 'spectrum_tape.v', 'spectrum_snapshot.v',
                        'spectrum_keyboard.v', 'spectrum_audio.v',
                        'fes_de25_raw_capture.v', 'fes_hps_ddr_guard.v',
                        'fes_de25_hps_window_capture.v',
                        'zonx_ay.v', 'persona_spectrum_wrapper.v',
                    )),
                    str(tb_path),
                ],
                check=True, capture_output=True, text=True,
            )
            res = subprocess.run(
                [str(work / 'obj-spectrum' / 'Vhdmi_pr_realcore_slot_spectrum'),
                 str(diag_dir / 'firmware.rom'), str(diag_dir / 'tape.pzx')],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
            self.assertIn('PASS spectrum_pr_slot', res.stdout)

    def test_pcxt_pr_slot_functional_sim(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        res = subprocess.run(
            [sys.executable, str(MISTEROSS / 'tests/sim_pcxt_pr.py')],
            capture_output=True, text=True, check=False,
        )
        self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
        self.assertIn('PASS[pcxt-pr]:', res.stdout)

    def test_c64_pr_persona_firmware_video_and_disk_sim(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        explore = producer._load_explore(MISTEROSS)
        c64_tb = r'''
#include "Vhdmi_pr_realcore_slot_c64.h"
#include "Vhdmi_pr_realcore_slot_c64___024root.h"
#include "verilated.h"
#include <algorithm>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <iterator>
#include <vector>

[[noreturn]] static void fail(const char* msg, uint64_t tick) {
    std::fprintf(stderr, "FAIL[c64] tick=%llu: %s\n", static_cast<unsigned long long>(tick), msg);
    std::exit(1);
}

static uint32_t crc32(const std::vector<uint8_t>& bytes) {
    uint32_t c = 0xffffffffu;
    for (uint8_t b : bytes) {
        c ^= b;
        for (int i = 0; i < 8; ++i) c = (c & 1u) ? (c >> 1) ^ 0xedb88320u : (c >> 1);
    }
    return c ^ 0xffffffffu;
}

static std::vector<uint8_t> read_bin(const char* path) {
    std::ifstream in(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(in), {}};
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    if (argc != 2) return 2;
    const auto firmware = read_bin(argv[1]);
    if (firmware.size() != 36864) fail("missing 36 KiB diagnostic C64 firmware", 0);

    std::vector<uint8_t> disk(174848u, 0u);
    disk[91554u] = 'F';
    disk[91555u] = 'E';

    auto* top = new Vhdmi_pr_realcore_slot_c64;
    auto& root = *top->rootp;
    top->clk = 0;
    top->reset = 1;
    top->pr_req = 0;
    top->pr_address = 0;
    top->gpo = 0;
    top->win_grant_valid = 0;
    top->win_waitrequest = 0;
    top->win_readdata = {};
    top->win_grant_valid = 1;
    top->win_waitrequest = 0;
    top->win_readdatavalid = 0;
    top->win_writeresponsevalid = 0;
    top->eval();

    uint64_t next_sys = 0, next_pix = 0, tick = 0;
    uint32_t cap_writes = 0;
    uint32_t wburst_rem = 0, wburst_addr = 0;
    bool cap_magic_seen = false;
    std::vector<uint8_t> ddr(16u * 1024u * 1024u, 0u);
    auto step_tick = [&]() {
        next_sys += 5000;
        if (!top->clk) {
            top->win_writeresponsevalid = 0;
            if (top->win_write) {
                const uint32_t bc = top->win_burstcount ? top->win_burstcount : 1u;
                const uint32_t addr = (wburst_rem == 0) ? (top->win_address & ~0xfu) : wburst_addr;
                if (addr + 16u > ddr.size()) fail("capture write out of 16 MiB range", tick);
                ++cap_writes;
                for (int w = 0; w < 4; ++w) {
                    const uint32_t val = top->win_writedata[w];
                    for (int b = 0; b < 4; ++b) {
                        if ((top->win_byteenable >> (w * 4 + b)) & 1u)
                            ddr[addr + w * 4 + b] = static_cast<uint8_t>((val >> (b * 8)) & 0xffu);
                    }
                }
                if (wburst_rem == 0) wburst_rem = bc - 1u; else --wburst_rem;
                wburst_addr = addr + 16u;
                if (wburst_rem == 0) top->win_writeresponsevalid = 1;
                for (uint32_t slot = 0; slot < 3u; ++slot) {
                    const uint32_t tr = 0x00a00000u + slot * 0x00200000u + 0x00200000u - 64u + 44u;
                    const uint32_t magic = uint32_t(ddr[tr]) | (uint32_t(ddr[tr + 1]) << 8) |
                                           (uint32_t(ddr[tr + 2]) << 16) | (uint32_t(ddr[tr + 3]) << 24);
                    if (magic == 0x31495646u) cap_magic_seen = true;
                }
            }
        }
        top->clk = !top->clk;
        top->eval();
        ++tick;
    };
    auto run_sys_cycles = [&](uint64_t cycles) {
        int prev = top->clk;
        for (uint64_t i = 0; i < cycles;) {
            step_tick();
            if (top->clk && !prev) ++i;
            prev = top->clk;
        }
    };

    // Simulate dirty Agilex 5 PR flip-flop power-up state + stale GP toggle before slot reset.
    root.hdmi_pr_realcore_slot_c64__DOT__firmware__DOT__state = 2u;
    root.hdmi_pr_realcore_slot_c64__DOT__firmware__DOT__armed = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__firmware__DOT__begin_next = 3u;
    root.hdmi_pr_realcore_slot_c64__DOT__firmware__DOT__received = 0x40d00004u;
    root.hdmi_pr_realcore_slot_c64__DOT__firmware__DOT__acknowledged = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__firmware__DOT__forwarded = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__exec_reset = 0u;
    root.hdmi_pr_realcore_slot_c64__DOT__unit0_state = 3u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__begin_next = 2u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__active = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__media_frozen = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__acknowledged_toggle = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__response_error = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__response_data = 0x40d0u;
    top->gpo = 0x82000000u;
    run_sys_cycles(24);
    top->gpo = 0;
    top->reset = 0;
    run_sys_cycles(16);

    // 1. Check PR slot register ID 0xc0030007.
    top->pr_address = 0;
    top->pr_req = 1;
    bool got_id = false;
    for (int i = 0; i < 16; ++i) {
        run_sys_cycles(1);
        if (top->pr_rsp_valid) {
            if (top->pr_rsp_data != 0xc0030007u) fail("PR ID mismatch", tick);
            got_id = true;
            break;
        }
    }
    top->pr_req = 0;
    if (!got_id) fail("PR ID response missing", tick);

    // 2. GP exchange helper.
    bool toggle = false;
    auto gp = [&](uint32_t op, uint32_t idx, uint32_t arg, bool expect_err = false, uint32_t err_code = 0) -> uint16_t {
        toggle = !toggle;
        top->gpo = (toggle ? 0x80000000u : 0u) | (op << 24) | (idx << 16) | (arg & 0xffffu);
        for (int i = 0; i < 8192; ++i) {
            run_sys_cycles(1);
            const uint32_t w = top->gpi;
            if ((w >> 24) == 0xf5 && (((w >> 23) & 1u) == static_cast<uint32_t>(toggle))) {
                const bool is_err = (w & 0x400000u) != 0;
                if (expect_err) {
                    if (!is_err || (w & 0xffffu) != err_code) fail("expected GP error missing or mismatched", tick);
                    return static_cast<uint16_t>(w);
                }
                if (is_err) {
                    std::fprintf(stderr, "GP op=%u idx=%u err=%u\n", op, idx, w & 0xffffu);
                    fail("GP command rejected", tick);
                }
                return static_cast<uint16_t>(w);
            }
        }
        fail("GP exchange timed out", tick);
    };

    if (gp(1, 0, 0) != 0x4546) fail("identity magic mismatch", tick);
    if (gp(1, 4, 0) != 4) fail("ABI tag mismatch", tick);
    if (gp(1, 7, 0) != 0x304fu) fail("capabilities mismatch (expected 0x304f)", tick);
    if (gp(1, 8, 0) != 0x0000u || gp(1, 14, 0) != 0x03c0u || gp(1, 15, 0) != 0x0700u)
        fail("build_id words mismatch", tick);

    // 3. Execution release refused before firmware upload.
    gp(2, 0, 1, true, 4);

    // 4. Firmware upload (36 KiB) + commit + release.
    if (gp(29, 0, 0) != 36864u) fail("firmware bytes low mismatch", tick);
    if (gp(29, 1, 0) != 0u) fail("firmware bytes high mismatch", tick);
    if (gp(29, 2, 0) != 0u) fail("firmware initial state not empty", tick);
    if (gp(29, 3, 0) != 0u || gp(29, 4, 0) != 0u) fail("firmware received not reset", tick);
    const uint32_t fw_crc = crc32(firmware);
    gp(30, 0, firmware.size() & 0xffffu);
    gp(30, 1, firmware.size() >> 16);
    gp(30, 2, fw_crc & 0xffffu);
    gp(30, 3, fw_crc >> 16);
    for (size_t i = 0; i < firmware.size(); i += 2) {
        const uint16_t word = static_cast<uint16_t>(firmware[i]) |
            (static_cast<uint16_t>(firmware[i + 1]) << 8);
        gp(31, static_cast<uint32_t>((i / 2) & 0xffu), word);
    }
    gp(32, 0, 0);
    if (gp(29, 2, 0) != 2u) fail("firmware state not ready after commit", tick);
    gp(2, 0, 1);

    // 5. Upload 174,848-byte D64 disk into BRAM unit 0 (using unaligned 7 + tail chunks).
    const uint32_t disk_crc = crc32(disk);
    gp(6, 0, disk.size() & 0xffffu);
    gp(6, 1, disk.size() >> 16);
    gp(6, 2, disk_crc & 0xffffu);
    gp(6, 3, disk_crc >> 16);
    for (size_t offset = 0, len = 7; offset < disk.size();
         offset += len, len = std::min<size_t>(512, disk.size() - offset)) {
        gp(7, 0, offset & 0xffffu);
        gp(7, 1, offset >> 16);
        gp(7, 2, len);
        for (size_t i = 0; i < len; i += 2) {
            const uint16_t lo = disk[offset + i];
            const uint16_t hi = (i + 1 < len) ? disk[offset + i + 1] : 0u;
            gp(8, static_cast<uint32_t>(i / 2), lo | (hi << 8));
        }
    }
    gp(9, 0, 0);
    if (gp(5, 5, 0) != 3u) fail("C64 disk state did not reach ready", tick);

    // 6. Wait for GCR track build from c64_pr_disk_store + FVI1 raw capture writes.
    bool medium_ready = false;
    for (uint64_t step_n = 0; step_n < 10000000ull; step_n += 10000ull) {
        run_sys_cycles(10000ull);
        if (root.hdmi_pr_realcore_slot_c64__DOT__machine__DOT__disk_medium__DOT__valid &&
            root.hdmi_pr_realcore_slot_c64__DOT__machine__DOT__disk_medium__DOT__id1 == 'F' &&
            root.hdmi_pr_realcore_slot_c64__DOT__machine__DOT__disk_medium__DOT__id2 == 'E') {
            medium_ready = true;
        }
        if (medium_ready && cap_magic_seen && cap_writes > 0) {
            break;
        }
    }
    if (!medium_ready || !cap_magic_seen || cap_writes == 0)
        fail("C64 PR capture checks incomplete", tick);

    std::printf("PASS c64_pr_slot cap_writes=%u FVI1=1 disk_medium=1\n", cap_writes);
    delete top;
    return 0;
}
'''
        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            explore.stage_c64_sources(work, work / 'out')
            c64_dir = work / 'fes_c64'
            diag_dir = work / 'diag'
            subprocess.run(
                [sys.executable, str(MISTEROSS / 'cores/fes-c64/diagnostic/firmware.py'),
                 '--without-cartridges', '--output-dir', str(diag_dir)],
                check=True,
            )
            tb_path = work / 'c64_tb.cpp'
            tb_path.write_text(c64_tb, encoding='utf-8')
            subprocess.run(
                [
                    'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall', '-Wno-DECLFILENAME',
                    '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                    '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                    '-Wno-CASEINCOMPLETE', '-Wno-CASEX', '-Wno-CASEOVERLAP', '-Wno-SYNCASYNCNET',
                    f'-I{c64_dir}',
                    '-DFES_HPS_DDR_GUARD_RESET=1',
                    '--top-module', 'hdmi_pr_realcore_slot_c64',
                    '--Mdir', str(work / 'obj-c64'),
                    *(str(c64_dir / name) for name in (
                        'cpu6502.v', 'cpu6502_alu.v',
                        'c64_vic_graphics_pixels.sv', 'c64_vic_sprite_pixels.sv',
                        'c64_vic_collisions.sv', 'c64_vic_fetch.sv', 'c64_vic_sprite_fetch.sv',
                        'c64_vic.v',
                        'c64_sid_envelope.sv', 'c64_sid_oscillator.sv', 'c64_sid_wave_tables.sv',
                        'c64_sid_svf.sv', 'c64_sid.v',
                        'c64_cia.v', 'c64_via.v', 'c64_drive1541.sv', 'c64_gcr_read.v',
                        'c64_d64_medium.sv', 'c64_keyboard.v', 'c64_ram.v', 'c64_color_ram.v',
                        'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v', 'fes_c64_firmware_rom.v',
                        'c64_machine.sv', 'c64_pr_disk_store.v',
                        'fes_de25_raw_capture.v', 'fes_hps_ddr_guard.v',
                        'fes_de25_hps_window_capture.v',
                        'persona_c64_wrapper.v',
                    )),
                    str(tb_path),
                ],
                check=True, capture_output=True, text=True,
            )
            res = subprocess.run(
                [str(work / 'obj-c64' / 'Vhdmi_pr_realcore_slot_c64'),
                 str(diag_dir / 'firmware.bin')],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
            self.assertIn('PASS c64_pr_slot', res.stdout)

    def test_atari_st_pr_persona_firmware_ddr_video_and_floppy_sim(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        explore = producer._load_explore(MISTEROSS)

        def build_atari_st_colorbar_rom() -> bytes:
            rom = bytearray(196608)
            pos = 0

            def put_w(val: int) -> None:
                nonlocal pos
                rom[pos:pos + 2] = (val & 0xFFFF).to_bytes(2, 'big')
                pos += 2

            def put_l(val: int) -> None:
                nonlocal pos
                rom[pos:pos + 4] = (val & 0xFFFFFFFF).to_bytes(4, 'big')
                pos += 4

            # Vector 0 = SP ($07FFF0), Vector 1 = PC ($FC0100)
            put_l(0x0007FFF0)
            put_l(0x00FC0100)
            for _ in range(2, 64):
                put_l(0x00FC00FE)
            pos = 0xFE
            put_w(0x60FE)  # safety loop at $FC00FE

            pos = 0x100
            # MMU 512 KiB flat mode ($FF8001=4), Low res ($FF8260=0), 50Hz PAL ($FF820A=2), base $010000
            for op, val, addr in (
                (0x13FC, 0x0004, 0x00FF8001),
                (0x13FC, 0x0000, 0x00FF8260),
                (0x13FC, 0x0002, 0x00FF820A),
                (0x13FC, 0x0001, 0x00FF8201),
                (0x13FC, 0x0000, 0x00FF8203),
            ):
                put_w(op)
                put_w(val)
                put_l(addr)

            # 16 distinct bright ST RGB333 palette entries at $FF8240..$FF825E
            palette = (
                0x113, 0x700, 0x070, 0x007, 0x770, 0x077, 0x707, 0x777,
                0x730, 0x370, 0x073, 0x037, 0x307, 0x703, 0x555, 0x257,
            )
            for idx, color in enumerate(palette):
                put_w(0x33FC)
                put_w(color)
                put_l(0x00FF8240 + idx * 2)

            # Paint 200 scanlines x 20 bitplane groups at $010000 (15 non-border bars)
            put_w(0x41F9)  # LEA $00010000.L, A0
            put_l(0x00010000)
            put_w(0x3E3C)  # MOVE.W #199, D7
            put_w(199)
            row_loop = pos
            for g in range(20):
                c = 1 + (g % 15)
                p0 = 0xFFFF if (c & 1) else 0x0000
                p1 = 0xFFFF if (c & 2) else 0x0000
                p2 = 0xFFFF if (c & 4) else 0x0000
                p3 = 0xFFFF if (c & 8) else 0x0000
                put_w(0x20FC)  # MOVE.L #((p0<<16)|p1), (A0)+
                put_w(p0)
                put_w(p1)
                put_w(0x20FC)  # MOVE.L #((p2<<16)|p3), (A0)+
                put_w(p2)
                put_w(p3)
            put_w(0x51CF)  # DBRA D7, row_loop
            disp = row_loop - pos
            put_w(disp & 0xFFFF)

            # Write completion sentinel $C0DE to RAM $0400 and spin
            put_w(0x33FC)
            put_w(0xC0DE)
            put_l(0x00000400)
            put_w(0x60FE)
            return bytes(rom)

        st_tb = r'''
#include "Vhdmi_pr_realcore_slot_atari_st.h"
#include "Vhdmi_pr_realcore_slot_atari_st___024root.h"
#include "verilated.h"
#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <fstream>
#include <iterator>
#include <set>
#include <vector>

[[noreturn]] static void fail(const char* msg, uint64_t tick) {
    std::fprintf(stderr, "FAIL[atari_st] tick=%llu: %s\n", static_cast<unsigned long long>(tick), msg);
    std::exit(1);
}

static uint32_t crc32(const std::vector<uint8_t>& bytes) {
    uint32_t c = 0xffffffffu;
    for (uint8_t b : bytes) {
        c ^= b;
        for (int i = 0; i < 8; ++i) c = (c & 1u) ? (c >> 1) ^ 0xedb88320u : (c >> 1);
    }
    return c ^ 0xffffffffu;
}

static std::vector<uint8_t> read_bin(const char* path) {
    std::ifstream in(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(in), {}};
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    if (argc != 2) return 2;
    const auto firmware = read_bin(argv[1]);
    if (firmware.size() != 196608) fail("missing 192 KiB diagnostic Atari ST firmware", 0);

    auto* top = new Vhdmi_pr_realcore_slot_atari_st;
    auto& root = *top->rootp;
    top->clk = 0;
    top->reset = 1;
    top->pr_req = 0;
    top->pr_address = 0;
    top->gpo = 0;
    top->win_grant_valid = 0;
    top->win_waitrequest = 0;
    top->win_readdata = {};
    top->win_readdatavalid = 0;
    top->win_writeresponsevalid = 0;
    top->eval();

    // 16 MiB simulated HPS DDR backing for 512 KiB ST RAM + 820 KiB floppy + 192 KiB ROM + capture ring.
    std::vector<uint8_t> ddr(0x1000000u, 0u);
    struct PendingResp {
        int delay;
        bool write;
        std::array<uint32_t, 4> data;
    };
    std::deque<PendingResp> ddr_queue;
    uint32_t wburst_rem = 0, wburst_addr = 0, cap_writes = 0;
    uint64_t next_sys = 0, next_pix = 0, tick = 0;

    auto read_beat = [&](uint32_t byte_addr) -> std::array<uint32_t, 4> {
        std::array<uint32_t, 4> beat{};
        for (int w = 0; w < 4; ++w) {
            uint32_t v = 0;
            for (int b = 0; b < 4; ++b) {
                v |= static_cast<uint32_t>(ddr[byte_addr + w * 4 + b]) << (b * 8);
            }
            beat[w] = v;
        }
        return beat;
    };
    auto write_beat = [&](uint32_t byte_addr, const VlWide<4>& wdata, uint16_t be) {
        for (int w = 0; w < 4; ++w) {
            const uint32_t v = wdata[w];
            for (int b = 0; b < 4; ++b) {
                if ((be >> (w * 4 + b)) & 1u) {
                    ddr[byte_addr + w * 4 + b] = static_cast<uint8_t>((v >> (b * 8)) & 0xffu);
                }
            }
        }
    };

    auto step_tick = [&]() {
        next_sys += 5000;
        if (!top->clk) {
            // Falling clk edge: prepare next rising clk inputs for DDR window model.
            top->win_readdatavalid = 0;
            top->win_writeresponsevalid = 0;
            if (top->win_read && top->win_write) fail("simultaneous win_read and win_write", tick);
            if ((top->win_read || top->win_write) && !top->win_grant_valid)
                fail("issued DDR transaction before win_grant_valid", tick);
            // Deterministic intermittent waitrequest backpressure.
            top->win_waitrequest = ((tick / 3) % 5 == 0) ? 1 : 0;
            if ((top->win_read || top->win_write) && !top->win_waitrequest) {
                const uint32_t bc = top->win_burstcount ? top->win_burstcount : 1u;
                const uint32_t addr = (top->win_write && wburst_rem > 0) ? wburst_addr : top->win_address;
                if (addr + 16u > ddr.size() || (addr & 0xfu) != 0)
                    fail("invalid DDR address/alignment", tick);
                if (top->win_write) {
                    write_beat(addr, top->win_writedata, top->win_byteenable);
                    if (addr >= 0x00a00000u) ++cap_writes;
                    if (wburst_rem == 0) wburst_rem = bc - 1u; else --wburst_rem;
                    wburst_addr = addr + 16u;
                    if (wburst_rem == 0) ddr_queue.push_back({2, true, {}});
                } else {
                    if (bc != 1u || wburst_rem != 0) fail("invalid read burst", tick);
                    ddr_queue.push_back({3, false, read_beat(addr)});
                }
            }
            if (!ddr_queue.empty()) {
                auto& front = ddr_queue.front();
                if (front.delay > 0) {
                    --front.delay;
                } else {
                    if (front.write) {
                        top->win_writeresponsevalid = 1;
                    } else {
                        top->win_readdatavalid = 1;
                        for (int w = 0; w < 4; ++w) top->win_readdata[w] = front.data[w];
                    }
                    ddr_queue.pop_front();
                }
            }
        }
        top->clk = !top->clk;
        top->eval();
        ++tick;
    };
    auto run_sys_cycles = [&](uint64_t cycles) {
        int prev = top->clk;
        for (uint64_t i = 0; i < cycles;) {
            step_tick();
            if (top->clk && !prev) ++i;
            prev = top->clk;
        }
    };

    // Simulate dirty Agilex 5 PR flip-flop state + stale GPO toggle before slot reset.
    root.hdmi_pr_realcore_slot_atari_st__DOT__firmware__DOT__state = 2u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__firmware__DOT__armed = 1u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__firmware__DOT__begin_next = 3u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__firmware__DOT__received = 0x12345u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__firmware__DOT__acknowledged = 1u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__firmware__DOT__forwarded = 1u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__unit0_state = 3u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__gp_mailbox__DOT__begin_next = 2u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__gp_mailbox__DOT__active = 1u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__gp_mailbox__DOT__acknowledged_toggle = 1u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__gp_mailbox__DOT__response_error = 1u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__gp_mailbox__DOT__response_data = 0x1234u;
    top->gpo = 0x82000000u;
    run_sys_cycles(24);
    top->gpo = 0;
    top->reset = 0;
    run_sys_cycles(16);

    // 1. Check PR slot register ID 0xc0030009 while win_grant_valid == 0.
    top->pr_address = 0;
    top->pr_req = 1;
    bool got_id = false;
    for (int i = 0; i < 16; ++i) {
        run_sys_cycles(1);
        if (top->pr_rsp_valid) {
            if (top->pr_rsp_data != 0xc0030009u) fail("PR ID mismatch", tick);
            got_id = true;
            break;
        }
    }
    top->pr_req = 0;
    if (!got_id) fail("PR ID response missing", tick);

    // Grant the HPS DDR window now.
    top->win_grant_valid = 1;
    run_sys_cycles(8);

    // 2. GP exchange helper.
    bool toggle = false;
    auto gp = [&](uint32_t op, uint32_t idx, uint32_t arg, bool expect_err = false, uint32_t err_code = 0) -> uint16_t {
        toggle = !toggle;
        top->gpo = (toggle ? 0x80000000u : 0u) | (op << 24) | (idx << 16) | (arg & 0xffffu);
        for (int i = 0; i < 8192; ++i) {
            run_sys_cycles(1);
            const uint32_t w = top->gpi;
            if ((w >> 24) == 0xf5 && (((w >> 23) & 1u) == static_cast<uint32_t>(toggle))) {
                const bool is_err = (w & 0x400000u) != 0;
                if (expect_err) {
                    if (!is_err || (w & 0xffffu) != err_code) fail("expected GP error missing or mismatched", tick);
                    return static_cast<uint16_t>(w);
                }
                if (is_err) {
                    std::fprintf(stderr, "GP op=%u idx=%u err=%u\n", op, idx, w & 0xffffu);
                    fail("GP command rejected", tick);
                }
                return static_cast<uint16_t>(w);
            }
        }
        fail("GP exchange timed out", tick);
    };

    if (gp(1, 0, 0) != 0x4546) fail("identity magic mismatch", tick);
    if (gp(1, 4, 0) != 4) fail("ABI tag mismatch", tick);
    if (gp(1, 7, 0) != 0x378fu) fail("capabilities mismatch (expected 0x378f)", tick);
    if (gp(1, 8, 0) != 0x0000u || gp(1, 14, 0) != 0x03c0u || gp(1, 15, 0) != 0x0900u)
        fail("build_id words mismatch", tick);

    // 3. Execution release refused before firmware upload.
    gp(2, 0, 1, true, 4);

    // 4. Upload 192 KiB firmware + commit + release.
    if (gp(29, 0, 0) != 0u || gp(29, 1, 0) != 3u) fail("firmware bytes mismatch", tick);
    if (gp(29, 2, 0) != 0u) fail("firmware initial state not empty", tick);
    if (gp(29, 3, 0) != 0u || gp(29, 4, 0) != 0u) fail("firmware received not reset", tick);
    const uint32_t fw_crc = crc32(firmware);
    gp(30, 0, firmware.size() & 0xffffu);
    gp(30, 1, firmware.size() >> 16);
    gp(30, 2, fw_crc & 0xffffu);
    gp(30, 3, fw_crc >> 16);
    for (size_t i = 0; i < firmware.size(); i += 2) {
        const uint16_t word = static_cast<uint16_t>(firmware[i]) |
            (static_cast<uint16_t>(firmware[i + 1]) << 8);
        gp(31, static_cast<uint32_t>((i / 2) & 0xffu), word);
    }
    gp(32, 0, 0);
    if (gp(29, 2, 0) != 2u) fail("firmware state not ready after commit", tick);

    // Check ROM landed big-endian in DDR window at 0x180000..0x1AFFFF.
    for (size_t i = 0; i < firmware.size(); i += 2) {
        const uint8_t lo = ddr[0x180000u + i];
        const uint8_t hi = ddr[0x180000u + i + 1];
        if (hi != firmware[i] || lo != firmware[i + 1]) fail("DDR ROM word mismatch", tick);
    }

    // 5. Release CPU execution and wait for $0400 == $C0DE + full Low-Res 16-color frame.
    gp(2, 0, 1);
    auto ddr_word = [&](uint32_t st_byte_addr) -> uint16_t {
        return static_cast<uint16_t>((ddr[st_byte_addr + 1] << 8) | ddr[st_byte_addr]);
    };
    auto read_pr = [&](uint8_t addr) -> uint32_t {
        top->pr_address = addr;
        top->pr_req = 1;
        uint32_t val = 0xffffffffu;
        for (int i = 0; i < 16; ++i) {
            run_sys_cycles(1);
            if (top->pr_rsp_valid) { val = top->pr_rsp_data; break; }
        }
        top->pr_req = 0;
        run_sys_cycles(2);
        return val;
    };
    bool cpu_done = false;
    auto has_fv56 = [&]() -> bool {
        for (uint32_t slot = 0; slot < 3u; ++slot) {
            const uint32_t tr = 0x00a00000u + slot * 0x00200000u + 0x00200000u - 64u + 44u;
            const uint32_t magic = uint32_t(ddr[tr]) | (uint32_t(ddr[tr + 1]) << 8) |
                                   (uint32_t(ddr[tr + 2]) << 16) | (uint32_t(ddr[tr + 3]) << 24);
            if (magic == 0x36355646u) return true;
        }
        return false;
    };
    for (uint64_t step_n = 0; step_n < 12000000ull; step_n += 50000ull) {
        run_sys_cycles(50000ull);
        if (ddr_word(0x400u) == 0xc0deu) {
            cpu_done = true;
            if (has_fv56() && cap_writes > 0) break;
        }
    }
    if (!cpu_done) {
        std::fprintf(stderr,
            "diag incomplete: pr_addr1=0x%08x pr_flags2=0x%08x cap3=0x%08x ram400=0x%04x vram0=0x%04x cap_w=%u\n",
            read_pr(1), read_pr(2), read_pr(3),
            static_cast<unsigned>(ddr_word(0x400u)),
            static_cast<unsigned>(ddr_word(0x10000u)),
            cap_writes);
        fail("68000 diagnostic did not complete ($0400 != $C0DE)", tick);
    }
    if (!has_fv56() || cap_writes == 0)
        fail("Atari ST raw FV56 capture missing", tick);

    // 6. Upload a 360 KiB .st floppy image while running via GP media opcodes.
    std::vector<uint8_t> disk(368640u);
    for (size_t i = 0; i < disk.size(); ++i) disk[i] = static_cast<uint8_t>(i * 7 + (i >> 9));
    const uint32_t disk_crc = crc32(disk);
    if (gp(5, 5, 0) != 1u) fail("floppy does not start empty", tick);
    gp(6, 0, disk.size() & 0xffffu);
    gp(6, 1, disk.size() >> 16);
    gp(6, 2, disk_crc & 0xffffu);
    gp(6, 3, disk_crc >> 16);
    for (size_t offset = 0; offset < disk.size(); offset += 512u) {
        gp(7, 0, offset & 0xffffu);
        gp(7, 1, offset >> 16);
        gp(7, 2, 512u);
        for (size_t i = 0; i < 512u; i += 2) {
            gp(8, static_cast<uint32_t>(i / 2), disk[offset + i] | (disk[offset + i + 1] << 8));
        }
    }
    gp(9, 0, 0);
    if (gp(5, 5, 0) != 3u) fail("floppy state did not reach ready", tick);
    for (size_t i = 0; i < disk.size(); i += 2) {
        const uint8_t lo = ddr[0x080000u + i];
        const uint8_t hi = ddr[0x080000u + i + 1];
        if (hi != disk[i] || lo != disk[i + 1]) fail("DDR floppy word mismatch", tick);
    }
    if (ddr_word(0x400u) != 0xc0deu) fail("floppy upload disturbed ST RAM", tick);

    // 7. Relative mouse + hold/release preserve uploaded firmware.
    gp(11, 1, 0x0305u);
    gp(2, 0, 0);
    if (gp(29, 2, 0) != 2u) fail("hold dropped Atari ST firmware", tick);
    gp(2, 0, 1);

    std::printf("PASS atari_st_pr_slot cap_writes=%u FV56=1\n", cap_writes);
    delete top;
    return 0;
}
'''
        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            explore.stage_atari_st_sources(work, work / 'out')
            st_dir = work / 'fes_atari_st'
            fw_path = work / 'atari_st_diag.rom'
            fw_path.write_bytes(build_atari_st_colorbar_rom())
            tb_path = work / 'atari_st_tb.cpp'
            tb_path.write_text(st_tb, encoding='utf-8')
            subprocess.run(
                [
                    'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall', '-Wno-DECLFILENAME',
                    '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                    '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                    '-Wno-BLKANDNBLK', '-Wno-MULTIDRIVEN', '-Wno-ALWCOMBORDER',
                    '-Wno-VARHIDDEN', '-Wno-UNOPTFLAT', '-Wno-GENUNNAMED', '-Wno-INITIALDLY', '-Wno-SYNCASYNCNET',
                    '--x-initial', 'unique', '--x-assign', 'unique',
                    f'-I{st_dir}',
                    '-DQUARTUS=1',
                    '-DFES_HPS_DDR_GUARD_RESET=1',
                    '--top-module', 'hdmi_pr_realcore_slot_atari_st',
                    '--Mdir', str(work / 'obj-atari-st'),
                    *(str(st_dir / name) for name in (
                        'm68000_pkg.sv', 'm68000_ucode.sv', 'm68000_decode.sv', 'm68000_alu.sv',
                        'm68000_muldiv.sv', 'm68000_bus.sv', 'm68000.sv', 'st_cpu.sv',
                        'st_mfp.sv', 'st_acia.sv', 'st_ikbd.sv', 'zonx_ay.v',
                        'st_ym_mix_rom.sv', 'st_ym_mixer.sv', 'st_ym_filter.sv', 'st_ym2149.sv',
                        'st_floppy_writer.sv', 'st_floppy.sv', 'st_media_writer.sv', 'st_media_port.sv',
                        'st_io.sv', 'st_machine.sv', 'st_system.sv',
                        'st_native_low_video.sv', 'fes_st_med_high_capture.v',
                        'fes_de25_raw_capture_dyn.v', 'fes_hps_ddr_guard.v',
                        'fes_de25_hps_window_capture.v',
                        'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v',
                        'fes_st_rom_sdram.v', 'atari_st_pr_window_memory.v',
                        'fes_pr_window_capture_arbiter.v',
                        'persona_atari_st_wrapper.v',
                    )),
                    str(tb_path),
                ],
                cwd=st_dir,
                check=True, capture_output=True, text=True,
            )
            res = subprocess.run(
                [str(work / 'obj-atari-st' / 'Vhdmi_pr_realcore_slot_atari_st'), str(fw_path)],
                cwd=st_dir,
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
            self.assertIn('PASS atari_st_pr_slot', res.stdout)

    def test_apple2_pr_persona_firmware_video_and_floppy_sim(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        explore = producer._load_explore(MISTEROSS)
        apple2_tb = r'''
#include "Vhdmi_pr_realcore_slot_apple2.h"
#include "Vhdmi_pr_realcore_slot_apple2___024root.h"
#include "verilated.h"
#include <algorithm>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <iterator>
#include <vector>

[[noreturn]] static void fail(const char* msg, uint64_t tick) {
    std::fprintf(stderr, "FAIL[apple2] tick=%llu: %s\n", static_cast<unsigned long long>(tick), msg);
    std::exit(1);
}

static uint32_t crc32(const std::vector<uint8_t>& data) {
    uint32_t c = 0xffffffffu;
    for (uint8_t b : data) {
        c ^= b;
        for (int i = 0; i < 8; ++i) c = (c & 1u) ? ((c >> 1) ^ 0xedb88320u) : (c >> 1);
    }
    return c ^ 0xffffffffu;
}

static std::vector<uint8_t> read_bin(const char* path) {
    std::ifstream in(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(in), {}};
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    if (argc != 3) return 2;
    const auto firmware = read_bin(argv[1]);
    const auto disk = read_bin(argv[2]);
    if (firmware.size() != 16384) fail("missing 16 KiB diagnostic Apple II firmware", 0);
    if (disk.size() != 143360) fail("missing 143,360 B Apple II disk", 0);

    auto* top = new Vhdmi_pr_realcore_slot_apple2;
    auto& root = *top->rootp;
    top->clk = 0;
    top->reset = 1;
    top->pr_req = 0;
    top->pr_address = 0;
    top->gpo = 0;
    top->win_grant_valid = 1;
    top->win_waitrequest = 0;
    top->win_readdata = {};
    top->win_readdatavalid = 0;
    top->win_writeresponsevalid = 0;
    top->eval();

    std::vector<uint8_t> ddr(16u * 1024u * 1024u, 0u);
    auto read_u32 = [&](uint32_t off) {
        return uint32_t(ddr[off]) | (uint32_t(ddr[off + 1]) << 8) |
               (uint32_t(ddr[off + 2]) << 16) | (uint32_t(ddr[off + 3]) << 24);
    };
    uint32_t wburst_rem = 0, wburst_addr = 0;
    uint64_t next_sys = 0, next_pix = 0, tick = 0;
    bool black_bg_seen = false, white_fg_seen = false, color_pixel_seen = false;
    bool cap_frame_seen = false;
    uint32_t last_cap_seq = 0;
    uint32_t cap_writes = 0;
    uint32_t active_px = 0;
    auto inspect_committed = [&](int s) {
        const uint32_t base = 0x00a00000u + uint32_t(s) * 0x00200000u;
        const uint32_t tr = base + 0x00200000u - 64u;
        const uint32_t dims = read_u32(tr + 4u);
        const uint32_t w = dims & 0xffffu, h = dims >> 16;
        if (w != 560u || h != 192u) fail("Apple II FVI1 dimensions mismatch", tick);
        for (uint32_t y = 0; y < h; ++y) {
            for (uint32_t x = 0; x < w; ++x) {
                const uint8_t idx = ddr[base + y * 800u + x];
                const uint32_t rgb = read_u32(base + 0x1ff800u + uint32_t(idx) * 4u) & 0xffffffu;
                ++active_px;
                if (rgb == 0x000000u) black_bg_seen = true;
                else if (rgb == 0xffffffu) white_fg_seen = true;
                else color_pixel_seen = true;
            }
        }
        cap_frame_seen = true;
    };
    auto step_tick = [&]() {
        next_sys += 5000;
        if (!top->clk) {
            top->win_writeresponsevalid = 0;
            if (top->win_write) {
                const uint32_t bc = top->win_burstcount ? top->win_burstcount : 1u;
                const uint32_t addr = (wburst_rem == 0) ? (top->win_address & ~0xfu) : wburst_addr;
                if (addr + 16u > ddr.size()) fail("Apple II capture write out of 16 MiB range", tick);
                ++cap_writes;
                for (int w = 0; w < 4; ++w) {
                    const uint32_t val = top->win_writedata[w];
                    for (int b = 0; b < 4; ++b) {
                        if ((top->win_byteenable >> (w * 4 + b)) & 1u)
                            ddr[addr + w * 4 + b] = static_cast<uint8_t>((val >> (b * 8)) & 0xffu);
                    }
                }
                if (wburst_rem == 0) wburst_rem = bc - 1u; else --wburst_rem;
                wburst_addr = addr + 16u;
                if (wburst_rem == 0) {
                    top->win_writeresponsevalid = 1;
                    for (int s = 0; s < 3; ++s) {
                        const uint32_t tr = 0x00a00000u + uint32_t(s) * 0x00200000u + 0x00200000u - 64u;
                        const uint32_t seq = read_u32(tr + 0u);
                        if (seq > last_cap_seq && read_u32(tr + 44u) == 0x31495646u && read_u32(tr + 40u) == seq) {
                            last_cap_seq = seq;
                            inspect_committed(s);
                        }
                    }
                }
            }
        }
        top->clk = !top->clk;
        top->eval();
        ++tick;
    };
    auto run_sys_cycles = [&](uint64_t cycles) {
        int prev = top->clk;
        for (uint64_t i = 0; i < cycles;) {
            step_tick();
            if (top->clk && !prev) ++i;
            prev = top->clk;
        }
    };

    // Dirty Agilex 5 PR flip-flop power-up state before slot reset.
    root.hdmi_pr_realcore_slot_apple2__DOT__firmware__DOT__state = 2u;
    root.hdmi_pr_realcore_slot_apple2__DOT__firmware__DOT__armed = 1u;
    root.hdmi_pr_realcore_slot_apple2__DOT__firmware__DOT__begin_next = 3u;
    root.hdmi_pr_realcore_slot_apple2__DOT__firmware__DOT__received = 0x1234u;
    root.hdmi_pr_realcore_slot_apple2__DOT__firmware__DOT__acknowledged = 1u;
    root.hdmi_pr_realcore_slot_apple2__DOT__firmware__DOT__forwarded = 1u;
    root.hdmi_pr_realcore_slot_apple2__DOT__exec_reset = 0u;
    root.hdmi_pr_realcore_slot_apple2__DOT__unit0_state = 3u;
    root.hdmi_pr_realcore_slot_apple2__DOT__gp_mailbox__DOT__begin_next = 2u;
    root.hdmi_pr_realcore_slot_apple2__DOT__gp_mailbox__DOT__active = 1u;
    root.hdmi_pr_realcore_slot_apple2__DOT__gp_mailbox__DOT__acknowledged_toggle = 1u;
    root.hdmi_pr_realcore_slot_apple2__DOT__gp_mailbox__DOT__response_error = 1u;
    root.hdmi_pr_realcore_slot_apple2__DOT__gp_mailbox__DOT__response_data = 0x1234u;
    top->gpo = 0x82000000u;
    run_sys_cycles(24);
    top->gpo = 0;
    top->reset = 0;
    run_sys_cycles(16);

    // 1. PR slot register ID 0xc003000a.
    top->pr_address = 0;
    top->pr_req = 1;
    bool got_id = false;
    for (int i = 0; i < 16; ++i) {
        run_sys_cycles(1);
        if (top->pr_rsp_valid) {
            if (top->pr_rsp_data != 0xc003000au) fail("PR ID mismatch", tick);
            got_id = true;
            break;
        }
    }
    top->pr_req = 0;
    if (!got_id) fail("PR ID response missing", tick);

    // 2. GP exchange helper.
    bool toggle = false;
    auto gp = [&](uint32_t op, uint32_t idx, uint32_t arg, bool expect_err = false, uint32_t err_code = 0) -> uint16_t {
        toggle = !toggle;
        top->gpo = (toggle ? 0x80000000u : 0u) | (op << 24) | (idx << 16) | (arg & 0xffffu);
        for (int i = 0; i < 8192; ++i) {
            run_sys_cycles(1);
            const uint32_t w = top->gpi;
            if ((w >> 24) == 0xf5 && (((w >> 23) & 1u) == static_cast<uint32_t>(toggle))) {
                const bool is_err = (w & 0x400000u) != 0;
                if (expect_err) {
                    if (!is_err || (w & 0xffffu) != err_code) fail("expected GP error missing or mismatched", tick);
                    return static_cast<uint16_t>(w);
                }
                if (is_err) {
                    std::fprintf(stderr, "GP op=%u idx=%u err=%u\n", op, idx, w & 0xffffu);
                    fail("GP command rejected", tick);
                }
                return static_cast<uint16_t>(w);
            }
        }
        fail("GP exchange timed out", tick);
    };

    if (gp(1, 0, 0) != 0x4546) fail("identity magic mismatch", tick);
    if (gp(1, 4, 0) != 4) fail("ABI tag mismatch", tick);
    if (gp(1, 7, 0) != 0x301fu) fail("capabilities mismatch (expected 0x301f)", tick);
    if (gp(1, 8, 0) != 0x0000u || gp(1, 14, 0) != 0x03c0u || gp(1, 15, 0) != 0x0a00u)
        fail("build_id words mismatch", tick);

    // 3. Execution release refused before firmware upload.
    gp(2, 0, 1, true, 4);

    // 4. Upload 16 KiB firmware + commit + release.
    if (gp(29, 0, 0) != 16384u || gp(29, 1, 0) != 0u) fail("firmware bytes mismatch", tick);
    if (gp(29, 2, 0) != 0u) fail("firmware initial state not empty", tick);
    const uint32_t fw_crc = crc32(firmware);
    gp(30, 0, firmware.size() & 0xffffu);
    gp(30, 1, firmware.size() >> 16);
    gp(30, 2, fw_crc & 0xffffu);
    gp(30, 3, fw_crc >> 16);
    for (size_t i = 0; i < firmware.size(); i += 2) {
        const uint16_t word = static_cast<uint16_t>(firmware[i]) |
            (static_cast<uint16_t>(firmware[i + 1]) << 8);
        gp(31, static_cast<uint32_t>((i / 2) & 0xffu), word);
    }
    gp(32, 0, 0);
    if (gp(29, 2, 0) != 2u) fail("firmware state not ready after commit", tick);
    gp(2, 0, 1);

    // 5. Upload 143,360-byte Disk II image into apple2_pr_disk_store.
    const uint32_t disk_crc = crc32(disk);
    gp(6, 0, disk.size() & 0xffffu);
    gp(6, 1, disk.size() >> 16);
    gp(6, 2, disk_crc & 0xffffu);
    gp(6, 3, disk_crc >> 16);
    for (size_t offset = 0; offset < disk.size(); offset += 512u) {
        const size_t len = std::min<size_t>(512u, disk.size() - offset);
        gp(7, 0, offset & 0xffffu);
        gp(7, 1, offset >> 16);
        gp(7, 2, static_cast<uint32_t>(len));
        for (size_t i = 0; i < len; i += 2) {
            gp(8, static_cast<uint32_t>(i / 2), disk[offset + i] | (disk[offset + i + 1] << 8));
        }
    }
    gp(9, 0, 0);
    if (gp(5, 5, 0) != 3u) fail("Apple II disk state did not reach ready", tick);

    // 6. Wait for 6502 diagnostic self-test completion ($03F0 == $11) and committed FVI1 text frame.
    bool selftest_ok = false;
    for (uint64_t step_n = 0; step_n < 16000000ull; step_n += 100000ull) {
        run_sys_cycles(100000ull);
        if (root.hdmi_pr_realcore_slot_apple2__DOT__machine__DOT__main_ram__DOT__ram[0x03f0u] == 0x11u) {
            selftest_ok = true;
            if (cap_frame_seen && black_bg_seen && white_fg_seen) break;
        }
    }
    if (!selftest_ok) fail("Apple II 6502 diagnostic self-test did not set $03F0 = $11", tick);
    if (!cap_frame_seen || !black_bg_seen || !white_fg_seen)
        fail("Apple II FVI1 text frame missing expected white-on-black pixels", tick);

    // 7. Send HID 'L' (usage 0x0f) for lo-res color mode via CDC, then 'B' (usage 0x05) to boot sector 0.
    gp(3, 0, 1u << 15);
    run_sys_cycles(250000ull);
    gp(3, 0, 0);
    bool lores_done = false;
    for (uint64_t step_n = 0; step_n < 20000000ull; step_n += 500000ull) {
        run_sys_cycles(500000ull);
        if (root.hdmi_pr_realcore_slot_apple2__DOT__machine__DOT__main_ram__DOT__ram[0x03f1u] == 0xccu &&
            color_pixel_seen) {
            lores_done = true;
            break;
        }
    }
    if (!lores_done)
        fail("Apple II HID 'L' did not complete lo-res mode ($03F1 == $CC + color pixels)", tick);

    gp(3, 0, 1u << 5);
    run_sys_cycles(250000ull);
    gp(3, 0, 0);
    bool motor_seen = false;
    bool sector0_decoded = false;
    for (uint64_t step_n = 0; step_n < 35000000ull; step_n += 500000ull) {
        run_sys_cycles(500000ull);
        if (root.hdmi_pr_realcore_slot_apple2__DOT__disk_card__DOT__motor)
            motor_seen = true;
        const uint8_t res_code = root.hdmi_pr_realcore_slot_apple2__DOT__machine__DOT__main_ram__DOT__ram[0x03f0u];
        const auto* ram = &root.hdmi_pr_realcore_slot_apple2__DOT__machine__DOT__main_ram__DOT__ram[0];
        if (res_code == 0xa5u || (ram[0x0800u] == disk[0] && ram[0x0801u] == disk[1] && ram[0x08ffu] == disk[255])) {
            sector0_decoded = true;
            break;
        }
        if ((res_code & 0xf0u) == 0xe0u) {
            std::fprintf(stderr, "Disk II boot error $%02x\n", res_code);
            fail("Apple II Disk II boot reported error", tick);
        }
    }
    if (!motor_seen) fail("Apple II Disk II motor never turned on after 'B'", tick);
    if (!sector0_decoded) fail("Apple II Disk II sector 0 was not decoded into $0800..$08FF", tick);

    std::printf("PASS apple2_pr_slot fvi1=560x192 seq=%u cap_writes=%u active_px=%u white_fg=1 black_bg=1 lores_color=1 selftest=0x11 sector0=1\n",
                last_cap_seq, cap_writes, active_px);
    delete top;
    return 0;
}
'''
        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            qsf = explore.stage_apple2_sources(work, work / 'out')
            a2_dir = work / 'fes_apple2'
            kb_text = (a2_dir / 'apple2_keyboard.v').read_text(encoding='utf-8')
            self.assertIn("reg [25:0] repeat_timer = 26'd0;", kb_text)
            self.assertIn("26'(REPEAT_DELAY_CLOCKS)", kb_text)
            self.assertNotIn("reg [24:0] repeat_timer", kb_text)
            self.assertNotIn("25'(REPEAT_DELAY_CLOCKS)", kb_text)
            diag_dir = work / 'diag'
            subprocess.run(
                [sys.executable, str(MISTEROSS / 'cores/fes-apple2/diagnostic/firmware.py'),
                 '--output-dir', str(diag_dir)],
                check=True,
            )
            tb_path = work / 'apple2_tb.cpp'
            tb_path.write_text(apple2_tb, encoding='utf-8')
            rtl_files = [
                str(a2_dir / line.split('fes_apple2/', 1)[1])
                for line in qsf.splitlines()
                if 'fes_apple2/' in line and line.endswith(('.sv', '.v'))
            ]
            subprocess.run(
                [
                    'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall', '-Wno-DECLFILENAME',
                    '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                    '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                    '-Wno-CASEINCOMPLETE', '-Wno-CASEX', '-Wno-CASEOVERLAP', '-Wno-SYNCASYNCNET',
                    '--x-initial', 'unique', '--x-assign', 'unique',
                    f'-I{a2_dir}',
                    '-DQUARTUS=1',
                    '-DFES_HPS_DDR_GUARD_RESET=1',
                    '--top-module', 'hdmi_pr_realcore_slot_apple2',
                    '--Mdir', str(work / 'obj-apple2'),
                    *rtl_files,
                    str(tb_path),
                ],
                cwd=a2_dir,
                check=True, capture_output=True, text=True,
            )
            res = subprocess.run(
                [str(work / 'obj-apple2' / 'Vhdmi_pr_realcore_slot_apple2'),
                 str(diag_dir / 'firmware.bin'), str(diag_dir / 'disk.dsk')],
                cwd=a2_dir,
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
            self.assertIn('PASS apple2_pr_slot', res.stdout)

    @staticmethod
    def _prepare_pc286_behavioral(work: Path):
        import importlib.util
        from scripts import pc286_diagnostic as diag

        def load_mod(rel: str, name: str):
            spec = importlib.util.spec_from_file_location(name, MISTEROSS / rel)
            mod = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(mod)
            return mod

        p286 = load_mod('boards/de25nano/producers/hdmi_pr_personas/persona_pc286.py', 'test_persona_pc286')
        derive = load_mod('boards/de25nano/pc386/derive.py', 'test_pc386_derive')

        stage_dir = work / 'fes_pc286'
        stage_dir.mkdir(parents=True, exist_ok=True)
        rom_hex = stage_dir / 'pc286-rom.hex'
        # At the reset vector enter protected mode and publish the resulting MSW
        # through DS's preserved real-mode cache. ROM lines are little endian.
        reset = bytes.fromhex('b8 01 00 0f 01 f0 0f 01 e0 a3 00 05 f4').ljust(16, b'\0')
        rom_hex.write_text(('0' * 32 + '\n') * 6143 + reset[::-1].hex() + '\n', encoding='utf-8')

        storage_derived, _ = derive.retarget_storage(
            (MISTEROSS / 'cores/fes-common/rtl/fes_computer_storage.v').read_bytes()
        )
        ata_derived, _ = derive.retarget_ata((MISTEROSS / 'cores/fes-pc386/rtl/pc386_ata.sv').read_bytes())
        rtc_derived, _ = derive.retarget_rtc((MISTEROSS / 'cores/fes-pc386/rtl/pc386_rtc.sv').read_bytes())
        vga_derived, _ = derive.retarget_vga(
            (MISTEROSS / 'cores/fes-pc386/rtl/pc386_vga.sv').read_bytes()
        )
        vga_scanout_derived, _ = derive.retarget_vga_scanout(
            (MISTEROSS / 'cores/fes-pc386/rtl/pc386_vga_scanout.sv').read_bytes()
        )
        derived_map = {
            'cores/fes-common/rtl/fes_computer_mailbox.v': p286.retarget_pr_computer_mailbox(
                (MISTEROSS / 'boards/de25nano/shared-rtl/fes_computer_mailbox.v').read_bytes()
            ),
            'cores/fes-common/rtl/fes_computer_storage.v': p286.retarget_pc286_storage(storage_derived),
            'cores/fes-pc386/rtl/pc386_ata.sv': ata_derived,
            'cores/fes-pc386/rtl/pc386_rtc.sv': rtc_derived,
            'cores/fes-pc386/rtl/pc386_vga.sv': vga_derived,
            'cores/fes-pc386/rtl/pc386_vga_scanout.sv': vga_scanout_derived,
            'cores/fes-pc286/rtl/pc286_at.sv': p286.retarget_pc286_at(
                (MISTEROSS / 'cores/fes-pc286/rtl/pc286_at.sv').read_bytes()
            ),
            'cores/fes-pc286/rtl/pc286_vga.sv': p286.retarget_pc286_vga(
                (MISTEROSS / 'cores/fes-pc286/rtl/pc286_vga.sv').read_bytes()
            ),
            'cores/fes-pc286/rtl/pc286_machine.sv': p286.retarget_pc286_machine(
                (MISTEROSS / 'cores/fes-pc286/rtl/pc286_machine.sv').read_bytes()
            ),
            'cores/fes-pc286/rtl/pc286_system.sv': p286.retarget_pc286_system(
                (MISTEROSS / 'cores/fes-pc286/rtl/pc286_system.sv').read_bytes(),
                rom_hex=rom_hex.as_posix(),
            ),
        }
        drop = {
            'cores/fes-pc386/rtl/pc386_presenter.sv',
            'cores/fes-pc386/rtl/pc386_plane_bridge.sv',
            'cores/fes-pc386/rtl/pc386_disk.sv',
            'cores/fes-common/rtl/fes_display_plane.v',
            'cores/fes-common/rtl/fes_display_cdc.v',
            'cores/fes-menu/rtl/fes_menu_control.v',
            'cores/fes-menu/rtl/fes_menu_video.v',
            'cores/fes-menu/rtl/fes_menu_reader.v',
        }
        rtl_files: list[str] = []
        for path in diag.CPU:
            rtl_files.append(str(MISTEROSS / path))
        for path in diag.DE10_MACHINE:
            if path in drop:
                continue
            if path in derived_map:
                out_file = stage_dir / Path(path).name
                out_file.write_bytes(derived_map[path])
                rtl_files.append(str(out_file))
            else:
                rtl_files.append(str(MISTEROSS / path))
        rtl_files.append(str(MISTEROSS / 'boards/de25nano/pc386/pc386_de25_ata_paged.sv'))

        guard_derived, _ = derive.retarget_window_guard(
            (MISTEROSS / 'cores/fes-common/rtl/fes_hps_ddr_guard.v').read_bytes()
        )
        (stage_dir / 'fes_hps_ddr_guard.v').write_bytes(guard_derived)
        rtl_files.append(str(stage_dir / 'fes_hps_ddr_guard.v'))
        for rel in (
            'boards/de25nano/pc386/fes_de25_hps_window.v',
            'boards/de25nano/pc386/fes_de25_window_arbiter.v',
            'boards/de25nano/pc386/fes_de25_window_unpack.v',
            'boards/de25nano/hdmi_pr_shell/persona_pc286_wrapper.v',
        ):
            rtl_files.append(str(MISTEROSS / rel))

        include_flags = [
            *(f'-I{MISTEROSS / inc}' for inc in diag.INCLUDES),
            f'-I{MISTEROSS / "boards/de25nano/pc386/generated"}',
        ]
        return stage_dir, rtl_files, include_flags

    def test_pc286_and_486sx_retarget_and_pc286_pr_slot_sim(self):
        import importlib.util

        def load_mod(rel: str, name: str):
            spec = importlib.util.spec_from_file_location(name, MISTEROSS / rel)
            mod = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(mod)
            return mod

        derive = load_mod('boards/de25nano/pc386/derive.py', 'test_pc386_derive_retarget')
        p486 = load_mod('boards/de25nano/producers/hdmi_pr_personas/persona_486sx.py', 'test_persona_486sx')
        p486_roots = p486.source_roots()
        for required in (
            'cores/fes-pc386/firmware/fes_at/roms.lock',
            'cores/fes-pc386/firmware/fes_at/bios.asm',
            'cores/fes-pc386/firmware/fes_at/vga.asm',
        ):
            self.assertIn(required, p486_roots)
        self.assertNotIn('scripts/build_pc386_firmware.py', p486_roots)
        self.assertEqual(p486.SPEC.get('capture'), 'pc386-native')
        machine_486, _ = derive.retarget_machine(
            (MISTEROSS / 'cores/fes-pc386/rtl/pc386_machine.sv').read_bytes()
        )
        self.assertNotIn(b'pc386_presenter presenter (', machine_486)
        self.assertIn(b'.suppress_presenter(suppress_presenter),',
                      derive.retarget_system((MISTEROSS / 'cores/fes-pc386/rtl/pc386_system.sv').read_bytes())[0])
        self.assertIn(".suppress_presenter(1'b1),",
                      (MISTEROSS / 'boards/de25nano/hdmi_pr_shell/persona_486sx_wrapper.v').read_text(encoding='utf-8'))

        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')

        pc286_tb = r'''
#include "Vhdmi_pr_realcore_slot_pc286.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>

[[noreturn]] static void fail(const char* msg, uint64_t tick) {
    std::fprintf(stderr, "FAIL[pc286] tick=%llu: %s\n", static_cast<unsigned long long>(tick), msg);
    std::exit(1);
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    auto* top = new Vhdmi_pr_realcore_slot_pc286;
    top->clk = 0;
    top->reset = 1;
    top->pr_req = 0;
    top->pr_address = 0;
    top->gpo = 0;
    top->win_grant_valid = 1;
    top->win_waitrequest = 0;
    top->win_readdata = {};
    top->win_readdatavalid = 0;
    top->win_writeresponsevalid = 0;
    top->eval();

    uint64_t tick = 0;
    bool saw_ddr_clear = false, saw_msw = false;
    std::deque<uint64_t> reads, writes;
    unsigned write_left = 0;
    auto step_cycle = [&]() {
        top->clk = 0;
        top->win_readdatavalid = !reads.empty() && reads.front() <= tick;
        if (top->win_readdatavalid) reads.pop_front();
        top->win_writeresponsevalid = !writes.empty() && writes.front() <= tick;
        if (top->win_writeresponsevalid) writes.pop_front();
        top->win_readdata = {};
        top->eval();
        if (top->win_write && top->win_address == 0x04000000u) {
            saw_ddr_clear = true;
        }
        if (top->win_read && !top->win_waitrequest) {
            uint64_t due = tick + 5;
            if (!reads.empty() && due <= reads.back()) due = reads.back() + 1;
            for (unsigned i = 0; i < top->win_burstcount; ++i) reads.push_back(due + i);
        }
        if (top->win_write && !top->win_waitrequest) {
            if (top->win_address == 0x04000500u && top->win_byteenable == 3 &&
                (top->win_writedata[0] & 0xffffu) == 0xfff1u) saw_msw = true;
            if (!write_left) write_left = top->win_burstcount;
            if (!write_left) fail("zero DDR write burst", tick);
            if (!--write_left) writes.push_back(tick + 5);
        }
        top->clk = 1;
        top->eval();
        ++tick;
    };
    auto run_sys_cycles = [&](uint64_t cycles) {
        for (uint64_t i = 0; i < cycles; ++i) step_cycle();
    };

    run_sys_cycles(16);
    top->reset = 0;
    run_sys_cycles(16);

    top->pr_address = 0;
    top->pr_req = 1;
    bool got_id = false;
    for (int i = 0; i < 16; ++i) {
        run_sys_cycles(1);
        if (top->pr_rsp_valid) {
            if (top->pr_rsp_data != 0xc003000bu) fail("PR ID mismatch", tick);
            got_id = true;
            break;
        }
    }
    top->pr_req = 0;
    if (!got_id) fail("PR ID missing", tick);

    bool toggle = false;
    auto gp = [&](uint32_t op, uint32_t idx, uint32_t arg) -> uint16_t {
        toggle = !toggle;
        top->gpo = (toggle ? 0x80000000u : 0u) | (op << 24) | (idx << 16) | (arg & 0xffffu);
        for (int i = 0; i < 8192; ++i) {
            run_sys_cycles(1);
            const uint32_t w = top->gpi;
            if ((w >> 24) == 0xf5 && (((w >> 23) & 1u) == static_cast<uint32_t>(toggle))) {
                if (w & 0x400000u) fail("GP command rejected", tick);
                return static_cast<uint16_t>(w);
            }
        }
        fail("GP exchange timed out", tick);
    };

    if (gp(1, 0, 0) != 0x4546) fail("identity magic mismatch", tick);
    if (gp(1, 4, 0) != 4) fail("ABI tag mismatch", tick);
    if (gp(1, 5, 0) != 1 || gp(1, 6, 0) != 1) fail("ABI version mismatch", tick);
    if (gp(1, 7, 0) != 0x3009u) fail("low capabilities mismatch", tick);
    if (gp(1, 16, 0) != 0x0101u) fail("high capabilities mismatch", tick);
    if (gp(1, 8, 0) != 0x0000u || gp(1, 14, 0) != 0x03c0u || gp(1, 15, 0) != 0x0b00u)
        fail("build_id words mismatch", tick);

    gp(2, 0, 0);
    gp(2, 0, 1);
    run_sys_cycles(64);
    if (!saw_ddr_clear) fail("pc286_memory did not initiate DDR clear after execution release", tick);

    for (unsigned i = 0; i < 5000000 && !saw_msw; ++i) step_cycle();
    if (!saw_msw) fail("no protected MSW write after DDR clear", tick);

    // A reconfigured slot can retain a running persona's drained=0. Hold
    // slot reset while that state is present, then attach a paged ATA disk.
    // The disk's verify write and read barrier must reach the DDR window.
    for (unsigned launch = 0; launch < 2; ++launch) {
        top->reset = 1;
        top->gpo = 0;
        run_sys_cycles(32);
        reads.clear(); writes.clear(); write_left = 0;
        top->reset = 0;
        toggle = false;
        run_sys_cycles(64);
        gp(2, 0, 0);
        if (gp(16, 5, 0) != 1) fail("ATA disk not empty on slot entry", tick);
        if (gp(16, 6, 0) != 0 || gp(16, 7, 0) != 0) fail("stale ATA flags or epoch", tick);
        gp(17, 0, 0);
        const uint16_t disk_words[] = {2048, 0, 16, 4, 32, 0, 0, 0};
        for (unsigned i = 0; i < 8; ++i) gp(22, i, disk_words[i]);
        gp(17, 0, 1);
        bool disk_ready = false;
        for (unsigned i = 0; i < 100; ++i) {
            const uint16_t state = gp(16, 5, 0);
            if (state == 3) { disk_ready = true; break; }
            if (state != 4) fail("unexpected paged disk state after slot reset", tick);
        }
        if (!disk_ready) fail("paged disk verification stuck after slot reset", tick);

        // Save and hold the machine as Linux does before switching to idle.
        // Execution reset must retain media. Only slot reset starts a new session.
        gp(2, 0, 1);
        run_sys_cycles(64);
        gp(17, 0, 3);  // Freeze
        gp(17, 0, 5);  // Saved
        gp(2, 0, 0);
        if (gp(16, 5, 0) != 3 || !(gp(16, 6, 0) & 2)) fail("lost frozen ATA disk", tick);
    }

    std::printf("PASS pc286_pr_slot id=0xc003000b caps=0x01013009 ddr_clear=1 disk_relaunch=1\n");
    delete top;
    return 0;
}
'''
        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            pc286_dir, rtl_files, include_flags = self._prepare_pc286_behavioral(work)
            tb_path = work / 'pc286_tb.cpp'
            tb_path.write_text(pc286_tb, encoding='utf-8')
            subprocess.run(
                [
                    'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall',
                    '-Wno-DECLFILENAME', '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL',
                    '-Wno-UNUSEDPARAM', '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND',
                    '-Wno-BLKSEQ', '-Wno-CASEINCOMPLETE', '-Wno-SYNCASYNCNET',
                    str(MISTEROSS / 'cores/fes-pc386/sim/pc386.vlt'),
                    str(MISTEROSS / 'cores/fes-pc286/sim/pc286.vlt'),
                    *include_flags,
                    f'-I{pc286_dir}',
                    '-DQUARTUS=1',
                    '--top-module', 'hdmi_pr_realcore_slot_pc286',
                    '--Mdir', str(work / 'obj-pc286'),
                    *rtl_files,
                    str(tb_path),
                ],
                cwd=pc286_dir,
                check=True, capture_output=True, text=True,
            )
            res = subprocess.run(
                [str(work / 'obj-pc286' / 'Vhdmi_pr_realcore_slot_pc286')],
                cwd=pc286_dir,
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
            self.assertIn('PASS pc286_pr_slot', res.stdout)

    def test_sg1000_coleco_sms_pr_slots_sim(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        import importlib.util

        def load_py(path: Path, name: str):
            spec = importlib.util.spec_from_file_location(name, path)
            mod = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(mod)
            return mod

        cases = (
            ('sg1000', 'fes_sg1000', 'hdmi_pr_realcore_slot_sg1000', '0xc003000cu', '0x4546u', '0x3153u', 3, '0x0936u', False,
             MISTEROSS / 'cores/fes-sg1000/diagnostic/generate.py'),
            ('coleco', 'fes_coleco', 'hdmi_pr_realcore_slot_coleco', '0xc003000du', '0x4546u', '0x3153u', 3, '0x097eu', False,
             MISTEROSS / 'cores/fes-coleco/diagnostic/generate.py'),
            ('sms', 'fes_sms', 'hdmi_pr_realcore_slot_sms', '0xc003000eu', '0x4546u', '0x3153u', 2, '0x011fu', True,
             MISTEROSS / 'cores/fes-sms/diagnostic/generate.py'),
        )
        for pid, folder, top_name, pr_id, magic0, magic1, abi_tag, want_caps, use_stream, diag_path in cases:
            with self.subTest(persona=pid):
                diag_mod = load_py(diag_path, f'diag_{pid}')
                rom = diag_mod.cartridge()
                mod = load_py(MISTEROSS / f'boards/de25nano/producers/hdmi_pr_personas/persona_{pid}.py', f'sim_{pid}')
                rom_bytes = ', '.join(f'0x{b:02x}' for b in rom)
                use_stream_str = 'true' if use_stream else 'false'
                tb_src = f'''
#include "V{top_name}.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <set>
#include <vector>

static void fail(const char* msg, std::uint64_t tick) {{
    std::fprintf(stderr, "FAIL[{pid}] tick=%llu: %s\\n", static_cast<unsigned long long>(tick), msg);
    std::exit(1);
}}

static std::uint32_t read_u32(const std::vector<std::uint8_t>& mem, std::uint32_t off) {{
    return std::uint32_t(mem[off]) | (std::uint32_t(mem[off + 1]) << 8) |
           (std::uint32_t(mem[off + 2]) << 16) | (std::uint32_t(mem[off + 3]) << 24);
}}

static std::uint32_t ieee_crc32(const std::uint8_t* data, std::size_t n) {{
    std::uint32_t c = 0xffffffffu;
    for (std::size_t i = 0; i < n; ++i) {{
        c ^= data[i];
        for (int b = 0; b < 8; ++b) c = (c & 1u) ? ((c >> 1) ^ 0xedb88320u) : (c >> 1);
    }}
    return c ^ 0xffffffffu;
}}

int main(int argc, char** argv) {{
    Verilated::commandArgs(argc, argv);
    auto* top = new V{top_name};
    std::uint64_t tick = 0;
    std::uint32_t pix_phase = 0;
    const std::uint8_t kRom[] = {{ {rom_bytes} }};
    const std::size_t kRomLen = sizeof(kRom);

    top->clk = 0;
    top->reset = 1;
    top->pr_req = 0;
    top->pr_address = 0;
    top->gpo = 0;
    top->win_grant_valid = 1;
    top->win_waitrequest = 0;
    for (int i = 0; i < 4; ++i) top->win_readdata[i] = 0;
    top->win_readdatavalid = 0;
    top->win_writeresponsevalid = 0;

    std::vector<std::uint8_t> ddr(16u * 1024u * 1024u, 0u);
    std::uint32_t wburst_rem = 0, wburst_addr = 0;
    std::uint32_t last_cap_seq = 0;
    int committed_slot = -1;
    std::uint64_t cap_writes = 0;
    auto service_win = [&]() {{
        top->win_writeresponsevalid = 0;
        if (top->win_write) {{
            const std::uint32_t bc = top->win_burstcount ? top->win_burstcount : 1u;
            const std::uint32_t addr = (wburst_rem == 0) ? (top->win_address & ~0xfu) : wburst_addr;
            if (addr + 16u > ddr.size()) fail("capture write out of range", tick);
            ++cap_writes;
            for (int w = 0; w < 4; ++w) {{
                const std::uint32_t val = top->win_writedata[w];
                for (int b = 0; b < 4; ++b) {{
                    if ((top->win_byteenable >> (w * 4 + b)) & 1u)
                        ddr[addr + w * 4 + b] = static_cast<std::uint8_t>((val >> (b * 8)) & 0xffu);
                }}
            }}
            if (wburst_rem == 0) wburst_rem = bc - 1u; else --wburst_rem;
            wburst_addr = addr + 16u;
            if (wburst_rem == 0) {{
                top->win_writeresponsevalid = 1;
                for (int s = 0; s < 3; ++s) {{
                    const std::uint32_t tr = 0x00a00000u + std::uint32_t(s) * 0x00200000u + 0x00200000u - 64u;
                    const std::uint32_t seq = read_u32(ddr, tr + 0u);
                    if (seq > last_cap_seq && read_u32(ddr, tr + 44u) == 0x31495646u && read_u32(ddr, tr + 40u) == seq) {{
                        last_cap_seq = seq;
                        committed_slot = s;
                    }}
                }}
            }}
        }}
    }};

    auto step_clk = [&](int n) {{
        for (int i = 0; i < n; ++i) {{
            service_win();
            top->clk = 1;
            top->eval();
                    top->clk = 0;
            top->eval();
            ++tick;
        }}
    }};

    step_clk(20);
    top->reset = 0;
    step_clk(16);

    top->pr_req = 1;
    top->pr_address = 0;
    step_clk(1);
    top->pr_req = 0;
    bool got_valid = false;
    std::uint32_t got_id = 0;
    for (int i = 0; i < 8; ++i) {{
        step_clk(1);
        if (top->pr_rsp_valid) {{
            got_valid = true;
            got_id = top->pr_rsp_data;
            break;
        }}
    }}
    if (!got_valid || got_id != {pr_id})
        fail("PR persona ID mismatch", tick);

    std::uint32_t req_bit = 0;
    auto gp = [&](std::uint8_t op, std::uint8_t idx, std::uint16_t arg) -> std::uint16_t {{
        req_bit ^= 0x80000000u;
        top->gpo = req_bit | (static_cast<std::uint32_t>(op) << 24) |
                   (static_cast<std::uint32_t>(idx) << 16) | arg;
        for (int i = 0; i < 64; ++i) {{
            step_clk(1);
            std::uint32_t obs = top->gpi;
            if ((obs & 0x00800000u) == (req_bit ? 0x00800000u : 0u)) {{
                if ((obs & 0x00400000u) != 0u) fail("GP command error response", tick);
                return static_cast<std::uint16_t>(obs & 0xffffu);
            }}
        }}
        fail("GP command timed out", tick);
        return 0;
    }};

    if (gp(1, 0, 0) != {magic0} || gp(1, 1, 0) != {magic1}) fail("GP magic mismatch", tick);
    if (gp(1, 4, 0) != {abi_tag}) fail("ABI tag mismatch", tick);
    if (gp(1, 7, 0) != {want_caps}) fail("capabilities mismatch", tick);

    gp(2, 0, 0); // HoldReset
    if ({use_stream_str}) {{
        std::uint32_t crc = ieee_crc32(kRom, kRomLen);
        std::uint16_t hdr[4] = {{
            static_cast<std::uint16_t>(kRomLen),
            static_cast<std::uint16_t>(kRomLen >> 16),
            static_cast<std::uint16_t>(crc),
            static_cast<std::uint16_t>(crc >> 16),
        }};
        for (std::uint8_t idx = 0; idx < 4; ++idx) gp(8, idx, hdr[idx]);
        for (std::size_t off = 0; off < kRomLen; off += 512) {{
            std::size_t len = (kRomLen - off < 512) ? (kRomLen - off) : 512;
            gp(9, 0, static_cast<std::uint16_t>(off));
            gp(9, 1, static_cast<std::uint16_t>(off >> 16));
            gp(9, 2, static_cast<std::uint16_t>(len));
            for (std::size_t b = 0; b < len; b += 2) {{
                std::uint16_t w = static_cast<std::uint16_t>(kRom[off + b]) |
                    ((b + 1 < len) ? static_cast<std::uint16_t>(kRom[off + b + 1]) << 8 : 0u);
                gp(10, static_cast<std::uint8_t>(b / 2), w);
            }}
        }}
        gp(11, 0, 0); // StreamCommit
    }} else {{
        gp(4, 0, static_cast<std::uint16_t>(kRomLen)); // MediaBegin
        for (std::size_t off = 0; off + 1 < kRomLen; off += 2) {{
            std::uint16_t w = static_cast<std::uint16_t>(kRom[off]) |
                (static_cast<std::uint16_t>(kRom[off + 1]) << 8);
            gp(5, 0, w);
        }}
        if (kRomLen & 1u) gp(5, 1, kRom[kRomLen - 1]);
        gp(6, 0, 0); // MediaCommit
    }}
    gp(2, 0, 1); // Release

    // Clear-VRAM warmup (~715k Z80 cycles at 3.58 MHz ~= 20M 100 MHz ticks) before display enable.
    step_clk(22000000);

    std::uint32_t warmup_seq = last_cap_seq;
    for (int tries = 0; tries < 60 && last_cap_seq == warmup_seq; ++tries) {{
        step_clk(100000);
    }}
    if (committed_slot < 0 || last_cap_seq == warmup_seq) fail("no post-warmup FVI1 frame committed", tick);
    const std::uint32_t base = 0x00a00000u + std::uint32_t(committed_slot) * 0x00200000u;
    const std::uint32_t tr = base + 0x00200000u - 64u;
    const std::uint32_t dims = read_u32(ddr, tr + 4u);
    const std::uint32_t w = dims & 0xffffu, h = dims >> 16;
    if (w != 256u || h != 192u) {{
        std::fprintf(stderr, "FAIL[{pid}] bad FVI1 dims %ux%u\\n", w, h);
        return 1;
    }}
    std::size_t nonzero_px = 0;
    std::set<std::uint32_t> colors;
    for (std::uint32_t y = 0; y < h; ++y) {{
        for (std::uint32_t x = 0; x < w; ++x) {{
            std::uint8_t idx = ddr[base + y * 800u + x];
            std::uint32_t rgb = read_u32(ddr, base + 0x1ff800u + std::uint32_t(idx) * 4u) & 0xffffffu;
            colors.insert(rgb);
            if (rgb != 0u) ++nonzero_px;
        }}
    }}
    if (colors.size() < 3 || nonzero_px < 1000) {{
        std::fprintf(stderr, "FAIL[{pid}] fvi1 colors=%zu nz=%zu seq=%u writes=%llu\\n",
            colors.size(), nonzero_px, last_cap_seq, static_cast<unsigned long long>(cap_writes));
        return 1;
    }}
    std::printf("PASS {pid}_pr_slot id=%#x caps=%#x fvi1=%ux%u seq=%u colors=%zu nz=%zu\\n",
        {pr_id}, {want_caps}, w, h, last_cap_seq, colors.size(), nonzero_px);
    delete top;
    return 0;
}}
'''
                with tempfile.TemporaryDirectory() as temp:
                    work = Path(temp)
                    qsf = mod.stage_sources(work, work / 'out')
                    p_dir = work / folder
                    rtl_files = [
                        str(p_dir / line.split(f'{folder}/', 1)[1])
                        for line in qsf.splitlines()
                        if f'{folder}/' in line and line.endswith(('.sv', '.v'))
                    ]
                    tb_path = work / f'{pid}_tb.cpp'
                    tb_path.write_text(tb_src, encoding='utf-8')
                    build = subprocess.run(
                        [
                            'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall',
                            '-Wno-DECLFILENAME', '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL',
                            '-Wno-UNUSEDPARAM', '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND',
                            '-Wno-BLKSEQ', '-Wno-CASEINCOMPLETE', '-Wno-CASEOVERLAP', '-Wno-SYNCASYNCNET',
                            f'-I{p_dir}',
                            '-DQUARTUS=1',
                            '-DFES_HPS_DDR_GUARD_RESET=1',
                            '--top-module', top_name,
                            '--Mdir', str(work / f'obj-{pid}'),
                            *rtl_files,
                            str(tb_path),
                        ],
                        cwd=work,
                        capture_output=True, text=True, check=False,
                    )
                    self.assertEqual(build.returncode, 0, msg=build.stdout + build.stderr)
                    res = subprocess.run(
                        [str(work / f'obj-{pid}' / f'V{top_name}')],
                        cwd=work,
                        capture_output=True, text=True, check=False,
                    )
                    self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
                    self.assertIn(f'PASS {pid}_pr_slot', res.stdout)

    def test_capture_window_guard_resets_under_pr_uninitialized_flops(self):
        import importlib.util
        import re
        from boards.de25nano.pc386 import derive as pc386_derive

        def load_py(path: Path, name: str):
            spec = importlib.util.spec_from_file_location(name, path)
            module = importlib.util.module_from_spec(spec)
            assert spec.loader is not None
            spec.loader.exec_module(module)
            return module

        persona_paths = {
            'zx81': MISTEROSS / 'boards/de25nano/producers/hdmi_pr_personas/persona_zx81.py',
            'spectrum': MISTEROSS / 'boards/de25nano/spectrum/hdmi_pr_persona/persona_spectrum.py',
            'c64': MISTEROSS / 'boards/de25nano/producers/hdmi_pr_personas/persona_c64.py',
            'pcxt': MISTEROSS / 'boards/de25nano/producers/hdmi_pr_personas/persona_pcxt.py',
            'atari_st': MISTEROSS / 'boards/de25nano/producers/hdmi_pr_personas/persona_atari_st.py',
        }
        for pid, ppath in persona_paths.items():
            mod = load_py(ppath, f'pr_guard_test_{pid}')
            self.assertIn('boards/de25nano/pc386/derive.py', mod.source_roots(), pid)
            with tempfile.TemporaryDirectory() as temp:
                work = Path(temp)
                qsf = mod.stage_sources(work, work / 'out')
                self.assertIn(
                    'set_global_assignment -name VERILOG_MACRO FES_HPS_DDR_GUARD_RESET=1',
                    qsf,
                    pid,
                )
                staged_guards = list(work.rglob('fes_hps_ddr_guard.v'))
                self.assertEqual(len(staged_guards), 1, f'{pid}: {staged_guards}')
                self.assertIn(
                    'input  wire                reset, hold,',
                    staged_guards[0].read_text(encoding='utf-8'),
                    pid,
                )

        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')

        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            guard_derived, _ = pc386_derive.retarget_window_guard(
                (MISTEROSS / 'cores/fes-common/rtl/fes_hps_ddr_guard.v').read_bytes()
            )
            guard_txt = guard_derived.decode('utf-8')
            guard_noinit = re.sub(r'(reg\s+(?:\[[^\]]+\]\s+)?\w+)\s*=\s*[^;]+;', r'\1;', guard_txt)
            guard_noinit = re.sub(r'initial\s+begin.*?end', '', guard_noinit, flags=re.S)
            (work / 'fes_hps_ddr_guard.v').write_text(guard_noinit, encoding='utf-8')

            cap_txt = (MISTEROSS / 'boards/de25nano/shared-rtl/fes_de25_hps_window_capture.v').read_text(encoding='utf-8')
            cap_noinit = re.sub(r'(reg\s+(?:\[[^\]]+\]\s+)?\w+)\s*=\s*[^;]+;', r'\1;', cap_txt)
            (work / 'fes_de25_hps_window_capture.v').write_text(cap_noinit, encoding='utf-8')

            tb_path = work / 'tb.cpp'
            tb_path.write_text(
                r'''
#include "Vfes_de25_hps_window_capture.h"
#include "verilated.h"
#include <cstdio>

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    auto* t = new Vfes_de25_hps_window_capture;
    auto tick = [&]() {
        t->p0_clk = 0; t->eval();
        t->p0_clk = 1; t->eval();
    };
    t->reset_n = 0; t->hold = 1; t->grant_valid = 0; t->grant_base = 0; t->fault_clear = 1;
    t->p0_address = 0x000A0000; t->p0_burstcount = 1; t->p0_write = 0; t->p0_byteenable = 0xffff;
    t->win_waitrequest = 0; t->win_writeresponsevalid = 0;
    for (int i = 0; i < 10; ++i) tick();
    t->reset_n = 1; t->grant_valid = 1; t->fault_clear = 0; t->hold = 0;
    for (int i = 0; i < 20; ++i) tick();
    if (t->p0_reset != 0 || t->p0_waitrequest != 0 || t->p0_drained != 1 ||
        t->fault_port != 0 || t->fault_no_grant != 0 || t->fault_outside != 0 || t->window_idle != 1) {
        std::fprintf(stderr, "FAIL pre: reset=%d wq=%d drained=%d fault=%d ng=%d out=%d idle=%d\n",
                     t->p0_reset, t->p0_waitrequest, t->p0_drained,
                     t->fault_port, t->fault_no_grant, t->fault_outside, t->window_idle);
        return 1;
    }
    t->p0_write = 1;
    int accepted = 0, win_writes = 0;
    for (int i = 0; i < 100; ++i) {
        tick();
        if (t->p0_write && !t->p0_waitrequest) accepted++;
        if (t->win_write && !t->win_waitrequest) { win_writes++; t->win_writeresponsevalid = 1; }
        else { t->win_writeresponsevalid = 0; }
    }
    if (accepted != 100 || win_writes != 100 || t->fault_port != 0 || t->p0_waitrequest != 0) {
        std::fprintf(stderr, "FAIL post: accepted=%d win_writes=%d wq=%d fault=%d\n",
                     accepted, win_writes, t->p0_waitrequest, t->fault_port);
        return 1;
    }
    std::printf("PASS pr_guard_reset accepted=%d win_writes=%d\n", accepted, win_writes);
    return 0;
}
''',
                encoding='utf-8',
            )
            build = subprocess.run(
                [
                    'verilator', '--cc', '--exe', '--build', '-j', '4',
                    '-DFES_HPS_DDR_GUARD_RESET=1',
                    '--x-initial', 'unique', '--x-assign', 'unique',
                    '-Wno-WIDTH', '-Wno-UNUSED',
                    '--top-module', 'fes_de25_hps_window_capture',
                    '--Mdir', str(work / 'obj'),
                    str(tb_path),
                    str(work / 'fes_de25_hps_window_capture.v'),
                    str(work / 'fes_hps_ddr_guard.v'),
                ],
                cwd=work,
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(build.returncode, 0, msg=build.stdout + build.stderr)
            for seed in (0, 1, 2):
                res = subprocess.run(
                    [str(work / 'obj' / 'Vfes_de25_hps_window_capture'), f'+verilator+rand+reset+{seed}'],
                    cwd=work,
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=f'seed={seed}: {res.stdout}{res.stderr}')
                self.assertIn('PASS pr_guard_reset accepted=100 win_writes=100', res.stdout)

    def test_session_display_wrappers_report_quiesced_menu_state(self):
        shell_dir = MISTEROSS / producer.SHELL_DIR
        expectations = (
            ('persona_sg1000_wrapper.v', 'menu_response_data'),
            ('persona_coleco_wrapper.v', 'display_response_data'),
            ('persona_riscv_wrapper.v', 'menu_response_data'),
            ('persona_apple2_wrapper.v', 'display_response_data'),
        )
        for filename, port_name in expectations:
            with self.subTest(wrapper=filename):
                text = (shell_dir / filename).read_text(encoding='utf-8')
                self.assertNotIn(f'.{port_name}(16\'d0)', text)
                self.assertIn('reg [15:0] display_rsp_data;', text)
                self.assertIn(f'.{port_name}(display_rsp_data)', text)
                self.assertRegex(
                    text,
                    r'display_rsp_data\s*<=\s*\(!reset_q\s*&&\s*display_request\s*&&\s*'
                    r'display_opcode\s*==\s*7\'h12\s*&&\s*display_index\s*==\s*8\'h09\)\s*'
                    r'\?\s*16\'h0008\s*:\s*16\'d0;',
                )


    def test_phase3_removed_video_mux_and_pixel_ports(self):
        import re
        shell_dir = MISTEROSS / producer.SHELL_DIR
        for gone in ('pr_video_mux.v', 'persona_idle_b2.sdc', 'persona_486sx_b2.sdc'):
            self.assertFalse((shell_dir / gone).exists(), msg=f'{gone} should be deleted')
        audio_mux = (shell_dir / 'pr_audio_mux.v').read_text(encoding='utf-8')
        self.assertIn('module fes_hdmi_pr_audio_mux', audio_mux)
        self.assertNotIn('pixel_clk', audio_mux)
        self.assertNotIn('machine_video', audio_mux)
        self.assertNotIn('video_active', audio_mux)

        wrappers = [
            shell_dir / 'personas_realcore.v',
            shell_dir / 'persona_zx81_wrapper.v',
            shell_dir / 'persona_486sx_wrapper.v',
            shell_dir / 'persona_pong_wrapper.v',
            shell_dir / 'persona_riscv_wrapper.v',
            MISTEROSS / 'boards/de25nano/spectrum/hdmi_pr_persona/persona_spectrum_wrapper.v',
            shell_dir / 'persona_c64_wrapper.v',
            shell_dir / 'persona_pcxt_wrapper.v',
            shell_dir / 'persona_atari_st_wrapper.v',
            shell_dir / 'persona_apple2_wrapper.v',
            shell_dir / 'persona_pc286_wrapper.v',
            shell_dir / 'persona_sg1000_wrapper.v',
            shell_dir / 'persona_coleco_wrapper.v',
            shell_dir / 'persona_sms_wrapper.v',
        ]
        for wp in wrappers:
            with self.subTest(wrapper=wp.name):
                text = wp.read_text(encoding='utf-8')
                m = re.search(r'module\s+\w+\s*(?:#\s*\(.*?\)\s*)?\((.*?)\);', text, re.S)
                self.assertIsNotNone(m, msg=f'no module header in {wp.name}')
                ports = m.group(1)
                for forbidden in ('pixel_clk', 'pixel_reset_n', 'machine_video', 'video_active'):
                    self.assertNotIn(forbidden, ports, msg=f'{wp.name} still declares {forbidden}')

        repo_root = MISTEROSS.parents[1]
        expected_iface = producer.interface_sha256() if hasattr(producer, 'interface_sha256') else producer.canonical_sha256(producer.INTERFACE_SPEC)
        for rel in (
            'sources/libmister-runtime/src/native/de25_hdmi_pr_shell.cpp',
            'sources/FogCast/internal/hdmiprshell/bundle.go',
            'platform/embedded/fesos/prshell/bundle.go',
        ):
            with self.subTest(consumer=rel):
                ctext = (repo_root / rel).read_text(encoding='utf-8')
                self.assertIn(expected_iface, ctext, msg=f'{rel} interface_sha256 pin drifted from {expected_iface}')

    def test_static_fit_only_hold_guardband_leaves_signoff_unchanged(self):
        shell_dir = MISTEROSS / producer.SHELL_DIR
        sdc = (shell_dir / 'clocks_b2_static.sdc').read_text(encoding='utf-8')
        guard = 'if {$::quartus(nameofexecutable) eq "quartus_fit"} {'
        self.assertEqual(sdc.count(guard), 1)
        block = sdc.split(guard, 1)[1].split('}', 1)[0]
        for pair in (
            '-from $static_video_clock -to $static_sys_clock 0.040',
            '-from $static_sys_clock -to $static_audio_clock 0.040',
            '-from $static_i2s_word_clock -to $static_audio_clock 0.040',
        ):
            self.assertIn(
                f'set_clock_uncertainty -hold -add -enable_same_physical_edge {pair}',
                block,
            )
        self.assertNotIn('fault_v_pix', sdc)
        self.assertNotIn('fault_h_pix', sdc)
        self.assertNotIn('fault_lane_pix', sdc)
        self.assertNotIn('fault_', sdc.split(guard, 1)[1])
        self.assertNotIn('set_min_delay', sdc.split(guard, 1)[1])
        self.assertNotIn('set_false_path', sdc.split(guard, 1)[1])
        # Verify clocks_min.sdc still enforces set_min_delay 0.000 on frame_end_meta untouched.
        clocks_min = (MISTEROSS / 'boards/de25nano/scanout/clocks_min.sdc').read_text(encoding='utf-8')
        self.assertIn('set_min_delay 0.000 -from $launches -to $captures', clocks_min)

    def test_stereo_pr_slot_audio_boundary(self):
        import re
        import shutil
        import subprocess
        import tempfile

        shell_dir = MISTEROSS / producer.SHELL_DIR
        audio_mux = (shell_dir / 'pr_audio_mux.v').read_text(encoding='utf-8')
        self.assertIn('slot_audio_left', audio_mux)
        self.assertIn('slot_audio_right', audio_mux)
        self.assertNotIn('slot_audio_sample', audio_mux)

        explore = (MISTEROSS / 'boards/de25nano/link-proof/hdmi-shell-explore/explore.py').read_text(encoding='utf-8')
        self.assertIn('.slot_audio_left(slot_audio_left),', explore)
        self.assertIn('.slot_audio_right(slot_audio_right),', explore)
        self.assertIn('.audio_left(slot_audio_left),', explore)
        self.assertIn('.audio_right(slot_audio_right)', explore)
        self.assertNotIn('slot_audio_sample', explore)

        wrappers = [
            shell_dir / 'personas_realcore.v',
            shell_dir / 'persona_zx81_wrapper.v',
            shell_dir / 'persona_486sx_wrapper.v',
            shell_dir / 'persona_pong_wrapper.v',
            shell_dir / 'persona_riscv_wrapper.v',
            MISTEROSS / 'boards/de25nano/spectrum/hdmi_pr_persona/persona_spectrum_wrapper.v',
            shell_dir / 'persona_c64_wrapper.v',
            shell_dir / 'persona_pcxt_wrapper.v',
            shell_dir / 'persona_atari_st_wrapper.v',
            shell_dir / 'persona_apple2_wrapper.v',
            shell_dir / 'persona_pc286_wrapper.v',
            shell_dir / 'persona_sg1000_wrapper.v',
            shell_dir / 'persona_coleco_wrapper.v',
            shell_dir / 'persona_sms_wrapper.v',
        ]
        for wp in wrappers:
            with self.subTest(wrapper=wp.name):
                text = wp.read_text(encoding='utf-8')
                m = re.search(r'module\s+\w+\s*(?:#\s*\(.*?\)\s*)?\((.*?)\);', text, re.S)
                self.assertIsNotNone(m, msg=f'no module header in {wp.name}')
                ports = m.group(1)
                self.assertIn('audio_left', ports, msg=f'{wp.name} missing audio_left')
                self.assertIn('audio_right', ports, msg=f'{wp.name} missing audio_right')
                self.assertNotIn('audio_sample', ports, msg=f'{wp.name} still declares audio_sample')

        sx_text = (shell_dir / 'persona_486sx_wrapper.v').read_text(encoding='utf-8')
        self.assertIn('.sample_left(sys_sample_left),', sx_text)
        self.assertIn('.sample_right(sys_sample_right),', sx_text)
        self.assertIn('audio_left   <= sys_sample_left;', sx_text)
        self.assertIn('audio_right  <= sys_sample_right;', sx_text)

        verilator = shutil.which('verilator')
        if not verilator:
            self.skipTest('verilator not installed')
        with tempfile.TemporaryDirectory(prefix='fes-pr-audio-mux-') as tmp:
            tdir = Path(tmp)
            tb = tdir / 'tb.cpp'
            tb.write_text(
                '#include "Vfes_hdmi_pr_audio_mux.h"\n'
                '#include <cstdint>\n'
                '#include <cstdlib>\n'
                '#include <iostream>\n'
                'static void tick(Vfes_hdmi_pr_audio_mux& m) {\n'
                '    m.clk_sys = 0; m.eval();\n'
                '    m.clk_sys = 1; m.eval();\n'
                '}\n'
                'static void check(bool ok, const char* msg) {\n'
                '    if (!ok) { std::cerr << "FAIL: " << msg << "\\n"; std::exit(1); }\n'
                '}\n'
                'int main() {\n'
                '    Vfes_hdmi_pr_audio_mux m;\n'
                '    m.pr_frozen = 0; m.menu_audio_active = 0; m.audio_lrclk = 0;\n'
                '    m.slot_audio_left = 0x1234; m.slot_audio_right = 0x5678;\n'
                '    m.menu_audio_left = 0xaaaa; m.menu_audio_right = 0xbbbb;\n'
                '    tick(m); tick(m);\n'
                '    check(m.latched_audio_left == 0x1234, "slot left passthrough");\n'
                '    check(m.latched_audio_right == 0x5678, "slot right passthrough");\n'
                '    check(m.menu_audio_pop == 0, "no pop while lrclk low");\n'
                '    m.pr_frozen = 1; tick(m); tick(m);\n'
                '    check(m.latched_audio_left == 0xaaaa && m.latched_audio_right == 0xbbbb, "frozen selects menu stereo");\n'
                '    m.pr_frozen = 0; m.menu_audio_active = 1; tick(m); tick(m);\n'
                '    check(m.latched_audio_left == 0xaaaa && m.latched_audio_right == 0xbbbb, "menu_audio_active selects menu stereo");\n'
                '    m.menu_audio_active = 0; tick(m); tick(m);\n'
                '    check(m.latched_audio_left == 0x1234 && m.latched_audio_right == 0x5678, "unfrozen returns slot stereo");\n'
                '    m.audio_lrclk = 1;\n'
                '    int pops = 0;\n'
                '    for (int i = 0; i < 6; ++i) { tick(m); pops += m.menu_audio_pop; }\n'
                '    check(pops == 1, "single-cycle menu_audio_pop on lrclk rising edge");\n'
                '    std::cout << "PASS\\n";\n'
                '    return 0;\n'
                '}\n',
                encoding='utf-8',
            )
            subprocess.run(
                [verilator, '--cc', '--exe', '--build', '--quiet', '-Wall',
                 '-Wno-UNUSED', '-Wno-SYNCASYNCNET', '-Wno-DECLFILENAME',
                 '--prefix', 'Vfes_hdmi_pr_audio_mux',
                 '--Mdir', str(tdir / 'obj'),
                 str(shell_dir / 'pr_audio_mux.v'), str(tb),
                 '-o', str(tdir / 'sim')],
                check=True,
            )
            out = subprocess.run([str(tdir / 'sim')], check=True, capture_output=True, text=True)
            self.assertEqual(out.stdout.strip(), 'PASS')


if __name__ == '__main__':
    unittest.main()
