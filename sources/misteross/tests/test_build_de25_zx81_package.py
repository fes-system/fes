"""Canonical standard ZX81 identity/contract and fail-closed profile selection.

Temporary Git/ELF/report markers below exercise source and manifest boundaries;
they are deliberately unqualified and never stand in for a compiled package.
"""
import dataclasses
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import tempfile
import tomllib
import unittest
from unittest import mock
from boards.de25nano.producers import build_c64_package as c64, build_zx81_package as producer
from boards.de25nano.package.export_core_package import build_identity,verify_record_source_at_revision
from scripts import quartus_tools

ROOT=Path(__file__).resolve().parents[1]


class ZX81ProducerTests(unittest.TestCase):
    def setUp(self):
        self.temp=tempfile.TemporaryDirectory(prefix='de25-zx81-producer-test-')
        self.addCleanup(self.temp.cleanup);self.root=Path(self.temp.name)
        data={producer.RECIPE:b'# fixture recipe\n',producer.ABI:b'fixture ABI',
              'boards/de25nano/producers/__init__.py':b'',
              'boards/de25nano/producers/build_menu_package.py':b'# common helper fixture\n',
              'cores/fes-zx81/rtl/machine.v':b'fixture machine',
              'cores/fes-common/rtl/z80/engine.sv':b'fixture CPU',
              'boards/de25nano/fixture.v':b'fixture board',
              'boards/de25nano/build.py':b'# selected DE25 Quartus helper\n',
              'boards/de25nano/quartus.lock':b'[quartus]\nversion = "26.3.0"\n',
              'boards/de25nano/package/core_package.py':b'# package helper fixture\n',
              'boards/de25nano/package/export_core_package.py':b'# export helper fixture\n',
              'cores/fes-menu/rtl/fixture.v':b'fixture reader',
              'cores/fes-splash/rtl/fixture.v':b'fixture display'}
        for root in producer.SOURCE_ROOTS:
            path=Path(root)
            name=root if path.suffix else f'{root}/fixture.v'
            data.setdefault(name,b'# source closure fixture\n')
        data.update({name:b'fixture shared library' for name in producer.COMMON_LIBRARY_INPUTS})
        data.update({name:b'# fitted review fixture\n' for name in producer.REVIEW_INPUTS})
        for name,value in data.items():
            p=self.root/name;p.parent.mkdir(parents=True,exist_ok=True);p.write_bytes(value)
        for command in (['git','init','-q'],['git','add','.'],
                        ['git','-c','user.name=Test','-c','user.email=test@example.invalid','commit','-qm','fixture']):
            subprocess.run(command,cwd=self.root,check=True)
        self.revision=subprocess.check_output(['git','rev-parse','HEAD'],cwd=self.root,text=True).strip()
        self.captured={'sources/misteross/'+name:value for name,value in data.items()}
        self.tools={name:'explicit fixture '+name for name in ('quartus','qsys','ipgenerate','pfg')}
        self.execution={'toolchain':'quartus','fixture':True}

    def record(self):
        return producer.create_build_record(self.root,'https://github.com/fes-system/fes',self.revision,
                                             self.tools,self.execution,self.captured)

    def test_record_binds_standard_machine_and_allocated_memory_bridge(self):
        record=self.record();value=verify_record_source_at_revision(self.root,record)
        self.assertEqual(value['parameters']['core_id'],'fes.zx81')
        self.assertEqual(value['parameters']['fabric_initiator_policy'],producer.FABRIC)
        self.assertEqual((value['parameters']['f2s_data_width'],value['parameters']['f2sdram_data_width']),(0,128))
        self.assertEqual(value['parameters']['f2sdram_master_profile'],'scanout+window')
        self.assertEqual(value['parameters']['guest_memory'],'hps-window')
        self.assertEqual(value['parameters']['window_contract'],'fes.fabric.de25-hps-window 1.0')
        self.assertTrue(value['parameters']['minimal_scanout'])
        self.assertEqual(value['parameters']['minimal_scanout_cdc_review_policy'],producer.min_scanout_findings.POLICY)
        self.assertEqual(value['parameters']['standard_scanout_reset'],producer.async_inputs.output_reset.SPLIT_RELEASE)
        self.assertEqual(value['parameters']['hps_initialization'],'HPS FIRST')
        self.assertTrue(value['parameters']['standard_core'])
        self.assertEqual(value['parameters']['programming_profile'],'de25-linux-computer-v1')
        self.assertEqual(value['parameters']['internal_ram_kib'],16)
        self.assertFalse(value['parameters']['expansion_socket'])
        self.assertEqual(value['parameters']['reset_timing_policy'],producer.common.TIMED_RESET_RELEASE)
        changed=dict(self.tools,quartus='changed actual compiler')
        other=producer.create_build_record(self.root,'https://github.com/fes-system/fes',self.revision,changed,self.execution,self.captured)
        self.assertEqual(build_identity(record),build_identity(other))
        self.assertNotEqual(json.loads(record)['identities']['toolchain'],json.loads(other)['identities']['toolchain'])
        name='sources/misteross/cores/fes-common/rtl/z80/engine.sv';self.captured[name]=b'changed'
        with self.assertRaisesRegex(producer.BuildError,'differs from canonical closure'):self.record()

    def test_manifest_matches_standard_allocated_session_contract(self):
        payload=self.root/'core.rbf';payload.write_bytes(b'unqualified payload fixture')
        manifest=tomllib.loads(producer.manifest(self.record(),payload).decode())
        self.assertEqual(manifest['format'],2)
        self.assertEqual(manifest['target'],{'platform':'de25_nano','device':producer.DEVICE,'programming_profile':'de25-linux-computer-v1'})
        self.assertEqual(manifest['abi'],{'id':'fes.computer','major':1,'minor':1})
        self.assertEqual((manifest['core']['id'],manifest['core']['name']),('fes.zx81','ZX81'))
        self.assertNotIn('model',json.loads(self.record())['parameters'])
        self.assertEqual({v['id'] for v in manifest['interfaces']},
                         {'fes.video.fixed-720p60','fes.keyboard.hid','fes.gamepad.ports',
                          'fes.audio.pcm-s16-stereo-48k','fes.media.zx81-tape','fes.media.zx81-tape-write',
                          'fes.persistence.words','fes.machine.model',
                          'fes.video.session-display','fes.fabric.video.display-plane','fes.fabric.de25-scanout',
                          'fes.memory.hps-ddr','fes.fabric.de25-hps-window','fes.capture.de25-native'})
        capture = next(i for i in manifest['interfaces'] if i['id']=='fes.capture.de25-native')
        self.assertFalse(capture['required'])
        self.assertEqual(next(i['minor'] for i in manifest['interfaces'] if i['id']=='fes.fabric.de25-scanout'),3)
        self.assertNotIn('roms',manifest)
        changed=json.loads(self.record());changed['parameters']['core_id']='fes.zx80'
        with self.assertRaisesRegex(producer.BuildError,'another core'):
            producer.manifest(json.dumps(changed).encode(),payload)

    def test_de25_tape_payloads_are_capped_before_the_16k_wrap(self):
        # zx81_machine.sv loads non-ZX80 tapes at tape_addr+8 in a 14-bit
        # address, so .p images of 16,376-16,384 bytes must not be admitted.
        self.assertEqual(producer.DE25_ZX81_TAPE_MAX_BYTES,16384-9)
        core=(ROOT/'boards/de25nano/zx81/rtl/fes_zx81_min_core.v').read_text()
        self.assertIn('parameter [31:0] UNIT0_MAX',core)
        self.assertIn('.UNIT0_MAX(UNIT0_MAX)',core)
        wrapper=(ROOT/'boards/de25nano/zx81/hps/fes_de25_zx81_min_standard.v').read_text()
        self.assertEqual(re.findall(r'\.UNIT0_MAX\((.*)\)',wrapper),['`FES_DE25_COMPUTER_ZX81_TAPE_MAX_BYTES'])
        header=(ROOT/'boards/de25nano/shared-rtl/generated/fes_de25_computer.vh').read_text()
        value=re.search(r"`define FES_DE25_COMPUTER_ZX81_TAPE_MAX_BYTES 32'h([0-9a-f]+)\b",header)
        self.assertEqual(int(value[1],16),producer.DE25_ZX81_TAPE_MAX_BYTES)

    def test_core_offers_every_model_and_memory_named_in_its_options(self):
        core=(ROOT/'boards/de25nano/zx81/rtl/fes_zx81_min_core.v').read_text()
        limits=re.search(r"fes_machine_model #\(\.MODEL_MAX\(4'd(\d+)\), \.MEMORY_MAX\(4'd(\d+)\)\)",core)
        options=json.loads((ROOT/'cores/fes-zx81/fes/options.json').read_text())['options']
        self.assertEqual([[c['value'] for c in option['choices']] for option in options],
                         [list(range(int(value)+1)) for value in limits.groups()])
        self.assertIn(".model(model[1:0]), .ram_16k(memory_size == 4'd0),",core)

    def test_cli_and_wrong_pinned_inputs_refuse_before_any_build(self):
        with mock.patch.object(producer,'computer',side_effect=AssertionError('builder ran')):
            with self.assertRaisesRegex(producer.BuildError,'requires --vendor-archive'):
                producer.build(quartus_root='',vendor_archive=None)
            with self.assertRaisesRegex(producer.BuildError,'pinned recipe'):
                producer._require_clean_source(self.root,pinned_inputs=('foreign','ABI'))

    def test_capture_contains_the_real_profile_and_hdmi_helpers(self):
        captured=producer.computer(ROOT).capture_standard_board()
        for name in ('scanout/hdmi_inputs.py','scanout/build.py','hps/build.py',
                     'zx81/hps/fes_de25_zx81_min_standard.v','zx81/hps/fes_de25_audio.v',
                     'zx81/hps/standard-min-clocks.sdc','zx81/rtl/fes_zx81_min_core.v',
                     'zx81/rtl/fes_zx81_raw_capture.v','scanout/fes_de25_min_scanout.v'):
            key='sources/misteross/boards/de25nano/'+name
            self.assertEqual(captured[key],(ROOT/'boards/de25nano'/name).read_bytes())

    def test_authenticate_tools_resolves_board_quartus_locator_regardless_of_builder_depth(self):
        fake_root = self.root.resolve() / 'quartus-install'
        quartus_sh = fake_root / 'quartus/bin/quartus_sh'
        quartus_ipgen = fake_root / 'quartus/bin/quartus_ipgenerate'
        quartus_pfg = fake_root / 'quartus/bin/quartus_pfg'
        qsys_script = fake_root / 'qsys/bin/qsys-script'
        for path in (quartus_sh, quartus_ipgen, quartus_pfg, qsys_script):
            path.parent.mkdir(parents=True, exist_ok=True)
        quartus_sh.write_text('#!/bin/sh\necho "Version 26.3.0 Build 114 10/14/2026 SC Pro Edition"\n')
        for path in (quartus_ipgen, quartus_pfg, qsys_script):
            path.write_text('#!/bin/sh\nexit 0\n')
        for path in (quartus_sh, quartus_ipgen, quartus_pfg, qsys_script):
            path.chmod(stat.S_IRWXU)
        fake_sha = hashlib.sha256(quartus_sh.read_bytes()).hexdigest()
        real_load_lock = quartus_tools.load_quartus_lock

        def load_fake_lock(repo_root, lock_path):
            lock = real_load_lock(repo_root, lock_path)
            return dataclasses.replace(lock, quartus_sh_sha256=fake_sha)

        with mock.patch.dict(os.environ, {'QUARTUS_ROOTDIR': str(fake_root)}), \
                mock.patch.object(quartus_tools, 'load_quartus_lock', side_effect=load_fake_lock):
            zx81_tools = producer._authenticate_tools(ROOT)
            menu_tools = producer.common._authenticate_tools(ROOT)
            c64_tools = c64._authenticate_tools(ROOT)
        expected_paths = {
            'quartus': quartus_sh,
            'qsys': qsys_script,
            'ipgenerate': quartus_ipgen,
            'pfg': quartus_pfg,
        }
        for tools in (zx81_tools, menu_tools, c64_tools):
            self.assertEqual({name: tool.path for name, tool in tools.items()}, expected_paths)
            self.assertTrue(all(tool.identity.startswith('Version 26.3.0 Build 114 10/14/2026 SC Pro Edition sha256:')
                                for tool in tools.values()))
        with self.assertRaisesRegex(producer.BuildError, 'Quartus rebuild unavailable'):
            producer.common.authenticate_tools(producer.computer(ROOT), '')


if __name__=='__main__':unittest.main()
