"""Source-context identity and omission failures, without programming hardware."""
import importlib.util
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest

from entry_payload_fixture import bind_payload
from unittest.mock import Mock, patch
import xml.etree.ElementTree as ET
import zipfile

ROOT = Path(__file__).resolve().parents[1]
NANO = ROOT/'platform/embedded/nano'
spec = importlib.util.spec_from_file_location('test_hps_context', NANO/'hps_context.py')
context = importlib.util.module_from_spec(spec)
spec.loader.exec_module(context)
spec = importlib.util.spec_from_file_location('test_hps_cold', NANO/'cold_profile.py')
cold = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cold)
GOLDEN = ROOT/'platform/embedded/tamago/nativefabric/testdata/hps-context.json'


class HPSContextTests(unittest.TestCase):
    def test_cold_identity_covers_owned_firmware_installer_inputs(self):
        # Compare the two real producer inventories in a fresh interpreter;
        # future installer additions must enter the matched chain identity.
        script = """
import sys
from pathlib import Path
root=Path(sys.argv[1])
sys.path[:0]=[str(root/'platform/embedded/nano'),str(root/'platform/embedded/firmware')]
import cold_profile,prepare_nano_owned
missing=set(prepare_nano_owned.inputs())-set(cold_profile.sources())
assert not missing, 'owned firmware omitted from boot identity: '+str(sorted(missing))
"""
        result=subprocess.run([sys.executable,'-c',script,str(ROOT)],capture_output=True,text=True)
        self.assertEqual(result.returncode,0,result.stdout+result.stderr)

    def setUp(self):
        self.descriptor = json.loads(GOLDEN.read_bytes())
        self.record = {'program': 'hpsio', 'hps_project': 'sealed-project',
                       'hps_context': self.descriptor,
                       'hps_context_sha256': context.digest(self.descriptor)}

    def test_configuration_mapping_binds_actual_core_bytes_and_separate_memory(self):
        chunk=0xfffc0;raw=(bytes(range(256))*((chunk+128+255)//256))[:chunk+128]
        descriptor=dict(self.descriptor,core_sha256=hashlib.sha256(raw).hexdigest(),core_size=len(raw))
        with tempfile.TemporaryDirectory() as directory:
            project=Path(directory)
            payload=project/'board/hps/packages'/descriptor['package_id']/'core.rbf'
            payload.parent.mkdir(parents=True);payload.write_bytes(raw)
            with patch.object(context,'_derive',return_value=descriptor):
                mapping=context._configuration(project)
                self.assertEqual(mapping['core_size'],len(raw))
                self.assertEqual(mapping['core_sha256'],hashlib.sha256(raw).hexdigest())
                self.assertEqual(mapping['core_sha384'],hashlib.sha384(raw).hexdigest())
                self.assertEqual(mapping['chunk_bytes'],chunk)
                self.assertEqual(mapping['chunk_sha384'],[hashlib.sha384(raw[:chunk]).hexdigest(),hashlib.sha384(raw[chunk:]).hexdigest()])
                self.assertEqual((mapping['base'],mapping['base']+mapping['size']),(0x94800000,0x95000000))
                payload.write_bytes(raw[:-4]+b'bad!')
                with self.assertRaisesRegex(ValueError,'sealed core'):
                    context._configuration(project)
            archive=project/'package.fcore';archive.write_bytes(b'canonical archive fixture')
            receipt={'path':str(archive),'size':archive.stat().st_size,'sha256':hashlib.sha256(archive.read_bytes()).hexdigest()}
            with patch.object(context,'configuration',return_value=mapping),patch.object(context,'_worker',return_value=receipt):
                self.assertEqual(context.package_archive(project,mapping),archive.read_bytes())
                archive.write_bytes(b'changed after validation')
                with self.assertRaisesRegex(ValueError,'changed after verification'):
                    context.package_archive(project,mapping)
                with self.assertRaisesRegex(ValueError,'map differs'):
                    context.package_archive(project,dict(mapping,base=0))
            payload.unlink();payload.symlink_to(project/'untrusted.rbf')
            with patch.object(context,'_derive',return_value=descriptor):
                with self.assertRaisesRegex(ValueError,'symlink'):
                    context._configuration(project)
            ddr=dict(descriptor,programming_profile='de25-embedded-hps-first-ddr-diagnostic-v1',
                     control_abi=0x10203041,package_id='d'*64,build_id='e'*32)
            params={'reader_memory_backend':'hps-ddr','reader_memory_base':0x95000000,'reader_memory_bytes':8192}
            build=project/'board/hps/build-inputs.json'
            build.write_text(json.dumps({'parameters':params}))
            with patch.object(context,'_derive',return_value=ddr):
                memory=context._reader_memory(project)
                self.assertEqual(context.encode(memory),(ROOT/'platform/embedded/tamago/nativefabric/testdata/hps-reader-memory.json').read_bytes())
                self.assertEqual((memory['cpu_base'],memory['bus_base'],memory['bytes']), (0x95000000,0x95000000,8192))
                self.assertEqual((memory['arena_base'],memory['arena_bytes']),(0x95000000,2<<20))
                for key,value in (('reader_memory_backend','onchip'),('reader_memory_base',0x95001000),
                                  ('reader_memory_base',0x94000000),('reader_memory_bytes',4096),('reader_memory_bytes',True)):
                    build.write_text(json.dumps({'parameters':dict(params,**{key:value})}))
                    with self.subTest(key=key,value=value),self.assertRaisesRegex(ValueError,'fixed sealed'):
                        context._reader_memory(project)
                build.write_text(json.dumps({'parameters':params}))
                for key,value in (('control_abi',0x10203040),('programming_profile','de25-embedded-ddr-diagnostic-v1')):
                    with patch.object(context,'_derive',return_value=dict(ddr,**{key:value})),self.assertRaises(ValueError):
                        context._reader_memory(project)
            with patch.object(context,'_derive',return_value=self.descriptor):
                self.assertIsNone(context._reader_memory(project))

    def test_configuration_receipt_requires_its_dedicated_source_and_map(self):
        mapping={'format':1,'base':0x94800000,'size':8<<20,'core_size':128,
                 'chunk_bytes':65536,'core_sha384':hashlib.sha384(bytes(128)).hexdigest(),
                 'chunk_sha384':[hashlib.sha384(bytes(128)).hexdigest()]}
        record=dict(self.record,program='fpgaload',hps_configuration=mapping,
                    hps_configuration_sha256=context.digest(mapping))
        with patch.object(context,'checked_control',return_value={'qualified-source':True}),patch.object(context,'configuration',return_value=mapping):
            self.assertEqual(context.checked_configuration(record),mapping)
            for key in ('hps_configuration','hps_configuration_sha256'):
                missing=dict(record);missing.pop(key)
                with self.subTest(key=key),self.assertRaises(ValueError):context.checked_configuration(missing)
            for changed in (dict(record,program='hpsio'),
                            dict(record,hps_configuration_sha256='0'*64),
                            dict(record,hps_configuration=dict(mapping,base=0x94000000))):
                with self.assertRaises(ValueError):context.checked_configuration(changed)
        self.assertIsNone(context.checked_configuration({'program':'hpsio'}))
        with self.assertRaises(ValueError):context.checked_configuration({'program':'fpgaload'})
        memory=json.loads((ROOT/'platform/embedded/tamago/nativefabric/testdata/hps-reader-memory.json').read_bytes())
        record.update(hps_reader_memory=memory,hps_reader_memory_sha256=context.digest(memory))
        with patch.object(context,'checked_configuration',return_value=mapping),patch.object(context,'reader_memory',return_value=memory):
            self.assertEqual(context.checked_reader_memory(record),memory)
            entry=dict(record,native_program=record['program']);entry.pop('program')
            self.assertEqual(context.checked_reader_memory(entry,'native_program'),memory)
            for key in ('hps_reader_memory','hps_reader_memory_sha256'):
                changed=dict(record);changed.pop(key)
                with self.subTest(key=key),self.assertRaises(ValueError):context.checked_reader_memory(changed)
            for changed in (dict(record,program='hpsio'),dict(record,hps_reader_memory_sha256='f'*64),
                            dict(record,hps_reader_memory=dict(memory,bus_base=0x15000000))):
                with self.subTest(changed=changed),self.assertRaises(ValueError):context.checked_reader_memory(changed)
        with patch.object(context,'checked_configuration',return_value=mapping),patch.object(context,'reader_memory',return_value=None):
            self.assertIsNone(context.checked_reader_memory(dict(self.record,program='fpgaload')))
            with self.assertRaises(ValueError):context.checked_reader_memory(record)
        self.assertIsNone(context.checked_reader_memory({'program':'hpsio'}))
        ddr=dict(self.descriptor,programming_profile='de25-embedded-hps-first-ddr-diagnostic-v1',control_abi=0x10203041,
                 package_id=memory['package_id'],build_id=memory['build_id'])
        header_profile={'sd_pio':True,'chain_sha256':'a'*64,'owner_seed':1,'entry_image_sha256':'b'*64,'entry_image_size':128,
                        'hps_context':ddr,'hps_context_sha256':context.digest(ddr),
                        'hps_control':{'cpu_base':0x20010400,'span':256,'fabric_stop':{'scope':'sealed-ddr-master-stop-v1',
                            'probe_cpu_base':0x20010100,'probe_span':128,'maintenance':'held-reset-from-configuration'}},'hps_control_sha256':'c'*64,
                        'hps_configuration':dict(mapping,core_sha384='d'*96),
                        'hps_reader_memory':memory,'hps_reader_memory_sha256':context.digest(memory)}
        header_profile['cpu_mapping']=context.cpu_mapping(header_profile['hps_control'],header_profile['hps_configuration'],memory)
        header_profile['cpu_mapping_sha256']=context.digest(header_profile['cpu_mapping'])
        header=cold.header({'boot_fit': dict(cold.fit_layout.CONTRACT), **(header_profile)} )
        for key,value in (('cpu_mapping',None),('cpu_mapping_sha256','0'*64),
                          ('cpu_mapping',dict(header_profile['cpu_mapping'],format=True)),
                          ('cpu_mapping',dict(header_profile['cpu_mapping'],dma_base=0x94000000))):
            with self.subTest(cpu_contract=key,value=value),self.assertRaises(ValueError):
                cold.header({'boot_fit': dict(cold.fit_layout.CONTRACT), **(dict(header_profile,**{key:value}))} )
        self.assertIn('#define FES_NANO_READER_CPU_BASE 0x95000000ULL',header)
        self.assertIn('#define FES_NANO_READER_BUS_BASE 0x95000000ULL',header)
        self.assertIn('#define FES_NANO_READER_ARENA_BYTES 2097152U',header)
        self.assertIn('#define FES_NANO_PROBE_CPU_BASE 0x20010100UL',header)
        self.assertIn('#define FES_NANO_PROBE_SPAN 128U',header)
        self.assertIn('#define FES_NANO_DDR_READ_DIAGNOSTIC 0',header)
        active={'format':1,'scope':'sealed-cold-ddr-read-v1','package_id':ddr['package_id'],'build_id':ddr['build_id'],
                'reader_memory_sha256':context.digest(memory),'control_map_sha256':'c'*64,
                'adapter_source_sha256':'a'*64,'adapter_generated_sha256':'b'*64,
                'arcache':2,'arprot':3,'aruser':224,'read_bytes':32,'open_mask':8,'close_mask':10}
        active_profile=dict(header_profile,hps_ddr_read=active,hps_ddr_read_sha256=context.digest(active))
        self.assertIn('#define FES_NANO_DDR_READ_DIAGNOSTIC 1',cold.header({'boot_fit': dict(cold.fit_layout.CONTRACT), **(active_profile)} ))
        self.assertIn('#define FES_NANO_DDR_READ_ATTRS_VERIFIED 1',cold.header({'boot_fit': dict(cold.fit_layout.CONTRACT), **(active_profile)} ))
        for key,value in (('arcache',15),('arprot',2),('aruser',0),('read_bytes',8192),('open_mask',13),
                          ('close_mask',2),('format',True),('adapter_source_sha256','0'*64),('reader_memory_sha256','f'*64)):
            changed=dict(active,**{key:value})
            with self.subTest(key=key),self.assertRaises(ValueError):
                cold.header({'boot_fit': dict(cold.fit_layout.CONTRACT), **(dict(active_profile,hps_ddr_read=changed,hps_ddr_read_sha256=context.digest(changed)))} )
        for key,value in (('sd_pio',False),('hps_control',None),('hps_configuration',None),
                          ('hps_context',self.descriptor),('hps_reader_memory_sha256','0'*64)):
            with self.subTest(key=key),self.assertRaises(ValueError):cold.header({'boot_fit': dict(cold.fit_layout.CONTRACT), **(dict(header_profile,**{key:value}))} )
        for stop in (None,{},dict(header_profile['hps_control']['fabric_stop'],probe_cpu_base=0x20010400),
                     dict(header_profile['hps_control']['fabric_stop'],maintenance='reset-unobserved')):
            with self.subTest(stop=stop),self.assertRaisesRegex(ValueError,'complete master stop map'):
                cold.header({'boot_fit': dict(cold.fit_layout.CONTRACT), **(dict(header_profile,hps_control=dict(header_profile['hps_control'],fabric_stop=stop)))} )
        with tempfile.TemporaryDirectory() as temp:
            entry=Path(temp);image=entry/'entry.img';image.write_bytes(bytes(64))
            receipt={'status':'built','target':'de25-nano','entry_image_address':0x96080000,
                     'ram_start':0x84000000,'ram_end':0x94000000,'uart_base':0x10c02100,
                     'entry_image_sha256':cold.sha(image),'entry_image_size':64,'native_program':'fpgaload',
                     'firmware_profile_sha256':cold.sha(NANO/'sd-profile.json'),'sources':{},
                     'native_build_sources':{'platform/embedded/tamago/build.py':cold.sha(NANO.parent/'tamago/build.py')}}
            bind_payload(entry,receipt)
            config_range=[mapping['base'],mapping['base']+mapping['size']]
            memory_range=[memory['arena_base'],memory['arena_base']+memory['arena_bytes']]
            with patch.object(cold.hps_context,'checked',return_value=ddr), \
                    patch.object(cold.hps_context,'checked_control',return_value={'compiled':True}), \
                    patch.object(cold.hps_context,'checked_configuration',return_value=mapping), \
                    patch.object(cold.hps_context,'checked_reader_memory',return_value=memory), \
                    patch.object(cold.hps_context,'checked_cpu_mapping',return_value=header_profile['cpu_mapping']):
                for exclusion in (None,[memory['cpu_base'],memory['cpu_base']+memory['bytes']],memory_range):
                    receipt['staging_exclusions']=[config_range]+([exclusion] if exclusion else [])
                    (entry/'result.json').write_text(json.dumps(receipt))
                    if exclusion==memory_range:self.assertEqual(cold.entry(entry)[0],image)
                    else:
                        with self.assertRaisesRegex(ValueError,'reader arena'):cold.entry(entry)

    def test_active_ddr_requires_complete_generated_vendor_adapter_and_receipt(self):
        with tempfile.TemporaryDirectory() as temp:
            project=Path(temp);hps=project/'board/hps';source=hps/'project'
            tcl=source/'custom_ip/f2sdram_adapter/f2sdram_adapter_hw.tcl';tcl.parent.mkdir(parents=True)
            generated=source/'hps_subsys/ip/hps_subsys/f2sdram_adapter/f2sdram_adapter_10/synth/f2sdram_adapter_f2sdram_adapter_10_fixture.v'
            generated.parent.mkdir(parents=True)
            template="\nmodule ${output_name};\nassign man_arcache = 4'h2;\nassign man_arprot = 3'b011;\nassign man_aruser = 8'hE0;\nendmodule"
            raw=('set verilog_code {'+template+'\n}\n\nadd_fileset_file fixture\n').encode()
            tcl.write_bytes(raw)
            expected=template.replace('${output_name}',generated.stem)+'\n';generated.write_text(expected)
            archive=project/'board/vendor.zip'
            with zipfile.ZipFile(archive,'w') as z:
                z.writestr('Demonstration/SoC_FPGA/GHRD/custom_ip/f2sdram_adapter/f2sdram_adapter_hw.tcl',raw)
            vendor=hashlib.sha256(archive.read_bytes()).hexdigest()
            proof=context._ddr_adapter(project,vendor)
            self.assertEqual((proof['arcache'],proof['arprot'],proof['aruser']),(2,3,224))
            for changed in (expected.replace("4'h2","4'hf"),expected+'assign man_aruser = 0;\n',expected.replace('endmodule','wire changed;\nendmodule')):
                generated.write_text(changed)
                with self.assertRaisesRegex(ValueError,'complete vendor template'):context._ddr_adapter(project,vendor)
            generated.write_text(expected);tcl.write_bytes(raw+b'# edited\n')
            with self.assertRaisesRegex(ValueError,'source differs'):context._ddr_adapter(project,vendor)
            tcl.write_bytes(raw)
            with self.assertRaisesRegex(ValueError,'archive differs'):context._ddr_adapter(project,'0'*64)
            generated.rename(generated.with_suffix('.saved'));generated.symlink_to(generated.with_suffix('.saved'))
            with self.assertRaisesRegex(ValueError,'private bounded'):context._ddr_adapter(project,vendor)
        active={'format':1,'scope':'sealed-cold-ddr-read-v1'}
        record={'program':'fpgaload','hps_project':'sealed','hps_ddr_read':active,'hps_ddr_read_sha256':context.digest(active)}
        with patch.object(context,'checked_reader_memory',return_value={'pinned':True}),patch.object(context,'ddr_read',return_value=active):
            self.assertEqual(context.checked_ddr_read(record),active)
            for changed in (dict(record,program='hpsio'),dict(record,hps_ddr_read=None),
                            dict(record,hps_ddr_read_sha256='f'*64),dict(record,hps_ddr_read={'format':2})):
                with self.assertRaises(ValueError):context.checked_ddr_read(changed)
        self.assertIsNone(context.checked_ddr_read({'program':'fpgaload'}))

    def test_canonical_descriptor_matches_both_consumers(self):
        self.assertEqual(context.encode(self.descriptor), GOLDEN.read_bytes())
        self.assertEqual(context.digest(self.descriptor),
                         '94da3557f175eae05144d70937c3afceda20c6c9f9ca9d25155535da3e0814fc')
        with patch.object(context, 'derive', return_value=self.descriptor) as derive:
            self.assertEqual(context.checked(self.record), self.descriptor)
            derive.assert_called_once_with('sealed-project')
        header = cold.header({'boot_fit': dict(cold.fit_layout.CONTRACT), **({'sd_pio': False, 'chain_sha256': 'a'*64,
                              'owner_seed': 1, 'entry_image_sha256': 'b'*64,
                              'entry_image_size': 128,
                              'hps_context_sha256': self.record['hps_context_sha256']})} )
        digest = self.record['hps_context_sha256']
        self.assertIn('#define FES_NANO_HPS_CONTEXT_SHA {'+
                      ','.join('0x'+digest[i:i+2] for i in range(0, 64, 2))+'}', header)
        boot={'sd_pio':False,'smmu_observe':True,'chain_sha256':'a'*64,'owner_seed':1,
              'entry_image_sha256':'b'*64,'entry_image_size':128}
        self.assertIn('#define FES_NANO_SMMU_BOOT_OBSERVE 1',cold.header({'boot_fit': dict(cold.fit_layout.CONTRACT), **(boot)} ))
        for changed in (dict(boot,sd_pio=True),dict(boot,hps_context=self.descriptor),
                        dict(boot,smmu_observe=1),dict(boot,smmu_observe='yes')):
            with self.assertRaises(ValueError):cold.header({'boot_fit': dict(cold.fit_layout.CONTRACT), **(changed)} )
        # Isolate only the already-verified project inputs. Exercise the actual
        # descriptor builder so a DDR package cannot regain the on-chip label.
        (ROOT/'out').mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT/'out') as temp:
            project=Path(temp);hps=project/'board/hps';hps.mkdir(parents=True)
            (hps/'hps-first-pair.json').write_text(json.dumps(self.descriptor))
            (hps/'build-inputs.json').write_text(json.dumps({'revision':self.descriptor['overlay_revision']}))
            for profile,abi in (('de25-embedded-hps-first-diagnostic-v1',0x10203040),
                                ('de25-embedded-hps-first-ddr-diagnostic-v1',0x10203041)):
                source={'embedded_control':dict(build_inputs_sha256='a'*64,control_abi=abi,
                                               peripheral_offset=0x10400,span=256),
                        'board_fes_revision':self.descriptor['board_revision']}
                fields={'abi':{'id':self.descriptor['abi'],'major':1,'minor':0},
                        'target':{'programming_profile':profile},'core':{'id':self.descriptor['core_id']}}
                select=Mock(return_value=profile)
                seal=SimpleNamespace(PLATFORM='de25_nano',DEVICE=self.descriptor['device'],
                                     boot_order=lambda _: 'HPS FIRST',profile_for=select,
                                     read_package=lambda _: SimpleNamespace(fields=fields))
                verifier=SimpleNamespace(inputs_for=lambda _: (source,None,None),sha=lambda _:self.descriptor['raw_sof_sha256'])
                with patch.dict(sys.modules,seal=seal),patch.object(sys,'path',sys.path[:]), \
                        patch.object(context.importlib.util,'spec_from_file_location',return_value=SimpleNamespace(loader=SimpleNamespace(exec_module=lambda _:None))), \
                        patch.object(context.importlib.util,'module_from_spec',return_value=verifier):
                    result=context._derive(project)
                    self.assertEqual((result['programming_profile'],result['control_abi']),(profile,abi))
                    select.assert_called_once_with(source)
                    fields['target']['programming_profile']='wrong-backend'
                    with self.assertRaisesRegex(ValueError,'profile differs'):context._derive(project)

    def test_native_receipt_key_and_source_or_digest_changes_reject(self):
        entry = dict(self.record)
        entry['native_program'] = entry.pop('program')
        with patch.object(context, 'derive', return_value=self.descriptor):
            self.assertEqual(context.checked(entry, program_key='native_program'), self.descriptor)
            for key, value in (('hps_context_sha256', 'f'*64),
                               ('hps_context', dict(self.descriptor, package_id='f'*64)),
                               ('program', 'probe')):
                with self.subTest(key=key), self.assertRaises(ValueError):
                    context.checked(dict(self.record, **{key: value}))
            changed = dict(self.descriptor, hps_io_hash='f'*64)
            with patch.object(context, 'derive', return_value=changed):
                with self.assertRaises(ValueError):
                    context.checked(self.record)

    def test_partial_or_omitted_context_cannot_claim_context_program(self):
        for key in ('hps_context', 'hps_context_sha256', 'hps_project'):
            partial = dict(self.record)
            del partial[key]
            with self.subTest(key=key), self.assertRaises(ValueError):
                context.checked(partial)
        with self.assertRaises(ValueError):
            context.checked({'program': 'hpsio'})
        with patch.object(context, 'derive', side_effect=AssertionError('unexpected project access')):
            self.assertIsNone(context.checked({'program': 'probe'}))

    def test_retired_window_profile_is_rejected_before_building(self):
        self.assertNotIn('de25-embedded-hps-first-window-diagnostic-v1', context.SUPPORTED_PROFILES)
        spec = importlib.util.spec_from_file_location('test_tamago_build', ROOT/'platform/embedded/tamago/build.py')
        builder = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(builder)
        retired = dict(self.descriptor, programming_profile='de25-embedded-hps-first-window-diagnostic-v1',
                       control_abi=0x10203042)
        (ROOT/'out').mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT/'out') as temp:
            project = Path(temp)/'retired-window-project'
            project.mkdir()
            output = Path(temp)/'not-created'
            for program in ('hpsio', 'usbcheck', 'fpgaload'):
                profile = NANO/('sd-profile.json' if program == 'fpgaload' else 'probe-profile.json')
                args = SimpleNamespace(program=program, board='de25-nano', profile=profile,
                                       hps_first_project=project, output=output,
                                       compiler=Path('/bin/false'), module_cache=Path('/absent'),
                                       interactive=False, disk=None, qemu=None, display=None,
                                       package_id=None,
                                       usb_input='boot-keyboard' if program == 'usbcheck' else None,
                                       initial_tape=False, shared_core_shell=False,
                                       spectrum48_build=None, spectrum48_package=None,
                                       spectrum48_rom=None, spectrum48_tape=None)
                with self.subTest(program=program), patch.dict(os.environ, {'FES_EXPERIMENTAL_DE25_EMBEDDED': '1'}), \
                     patch.object(context, 'derive', return_value=retired):
                    spec_orig = importlib.util.spec_from_file_location
                    def fake_spec(name, path, *a, **kw):
                        if Path(path) == NANO/'hps_context.py':
                            return SimpleNamespace(loader=SimpleNamespace(exec_module=lambda m: None))
                        return spec_orig(name, path, *a, **kw)
                    with patch.object(importlib.util, 'spec_from_file_location', side_effect=fake_spec), \
                         patch.object(importlib.util, 'module_from_spec', return_value=context):
                        with self.assertRaisesRegex(ValueError, 'retired'):
                            builder.build(args)
                self.assertFalse(output.exists())

    def test_cli_rejects_wrong_board_program_and_missing_project_before_output(self):
        with tempfile.TemporaryDirectory() as temp:
            output = Path(temp)/'not-created'
            common = [sys.executable, str(ROOT/'platform/embedded/tamago/run.py'),
                      '--compiler', '/bin/false', '--output', str(output)]
            for args in (['hpsio'], ['fpgaload'],
                         ['tenfoot','--board','de25-nano','--profile',str(NANO/'smmu-profile.json')],
                         ['hpsio', '--board', 'de25-nano', '--profile', str(NANO/'probe-profile.json')],
                         ['fpgaload', '--board', 'de25-nano', '--profile', str(NANO/'sd-profile.json')],
                         ['fpgaload', '--board', 'de25-nano', '--profile', str(NANO/'sd-profile.json'),
                          '--computer-control', '--computer-reload', '--computer-storage-return', '--selected-programs'],
                         ['hpsio', '--board', 'de25-nano', '--profile', str(NANO/'sd-profile.json'),
                          '--hps-first-project', 'absent'],
                         ['probe', '--board', 'de25-nano', '--profile', str(NANO/'probe-profile.json'),
                          '--hps-first-project', 'absent']):
                with self.subTest(args=args):
                    result = subprocess.run(common+args, env=dict(os.environ,FES_EXPERIMENTAL_DE25_EMBEDDED="1"), capture_output=True, text=True, timeout=10)
                    self.assertEqual(result.returncode, 2, result.stderr)
                    self.assertNotIn("FES_EXPERIMENTAL_DE25_EMBEDDED", result.stderr)
                    self.assertFalse(output.exists())

    def test_invalid_project_cannot_change_a_callers_firmware_imports(self):
        # The FPGA verifier's sys.path edits previously caused the following
        # firmware import to resolve the wrong verify.py during a real build.
        source = '''
import sys
import tempfile
from pathlib import Path
sys.path.insert(0, 'platform/embedded/nano')
import hps_context
before = sys.path[:]
(Path('out')).mkdir(exist_ok=True)
with tempfile.TemporaryDirectory(dir='out') as broken:
    try:hps_context.derive(broken)
    except (ValueError, OSError):pass
    else:raise AssertionError('invalid project accepted')
assert before == sys.path
sys.path.insert(0, 'platform/embedded/firmware')
import prepare_nano_owned
assert callable(prepare_nano_owned.function)
'''
        subprocess.run([sys.executable, '-c', source], cwd=ROOT,
                       env=dict(os.environ, PYTHONPATH=str(ROOT/'out/nano-bridge-diag-test-python')),
                       check=True, capture_output=True, timeout=15)

    def test_control_route_decoder_requires_compiler_hashes_exact_route_and_no_overlap(self):
        # These two connections are copied from the actual compiler handoff.
        # Only the decoder is under test; the project seal is explicitly mocked.
        fixture=ROOT/'tests/fixtures/nano/control-route.xml'
        for fault in ('pass','file','compiler','bridge','offset','overlap','duplicate','span','width'):
            with self.subTest(fault=fault), tempfile.TemporaryDirectory() as temp:
                project=Path(temp);hps=project/'board/hps';(hps/'project/qsys_top').mkdir(parents=True)
                xml=ET.fromstring(fixture.read_bytes())
                lw=next(c for c in xml if c.get('start')=='subsys_hps_agilex_hps.lwhps2fpga')
                endpoint=next(c for c in xml if c.get('start')=='subsys_periph_pb_cpu_0.m0')
                def parameter(c,name):return next(p.find('value') for p in c.findall('parameter') if p.get('name')==name)
                address_map=ET.fromstring(parameter(lw,'addressMapSysInfo').text)
                slot=next(s for s in address_map if s.get('name')=='subsys_periph.fes_embedded.avs')
                if fault=='bridge':parameter(lw,'baseAddress').text='0x100000'
                if fault=='offset':parameter(endpoint,'baseAddress').text='0x10500'
                if fault=='overlap':ET.SubElement(address_map,'slave',name='overlap',start='0x10440',end='0x10480')
                if fault=='duplicate':xml.append(ET.fromstring(ET.tostring(lw)))
                if fault=='span':slot.set('end','0x10600')
                if fault=='width':slot.set('datawidth','64')
                parameter(lw,'addressMapSysInfo').text=ET.tostring(address_map,encoding='unicode')
                raw=ET.tostring(xml);digest=hashlib.sha256(raw).hexdigest()
                (hps/'project/qsys_top/qsys_top.sopcinfo').write_bytes(raw+(b' ' if fault=='file' else b''))
                (hps/'generation.json').write_text(json.dumps({'top_system_handoff':'qsys_top/qsys_top.sopcinfo','sha256':digest}))
                (hps/'build.json').write_text(json.dumps({'generated_handoff_and_sdc_sha256':{
                    'qsys_top/qsys_top.sopcinfo':'f'*64 if fault=='compiler' else digest}}))
                with patch.object(context,'_derive',return_value=self.descriptor):
                    if fault=='pass':
                        mapping=context._control(project)
                        self.assertEqual(mapping['cpu_base'],0x20010400)
                        self.assertEqual(mapping['span'],256)
                        self.assertEqual(mapping['handoff_sha256'],digest)
                    else:
                        with self.assertRaises(ValueError):context._control(project)
        for fault in ('pass','inventory','probe-route','probe-base','probe-span','probe-width'):
            with self.subTest(ddr=fault),tempfile.TemporaryDirectory() as temp:
                project=Path(temp);hps=project/'board/hps';(hps/'project/qsys_top').mkdir(parents=True)
                xml=ET.fromstring(fixture.read_bytes())
                route=ET.fromstring(ET.tostring(next(c for c in xml if c.get('start')=='subsys_periph_pb_cpu_0.m0')))
                route.set('end','subsys_periph_fes_ddr_probe.avs')
                parameter(route,'baseAddress').text='0x10200' if fault=='probe-route' else '0x10100'
                xml.append(route)
                lw=next(c for c in xml if c.get('start')=='subsys_hps_agilex_hps.lwhps2fpga')
                address_map=ET.fromstring(parameter(lw,'addressMapSysInfo').text)
                probe=next(s for s in address_map if s.get('name')=='subsys_periph.fes_ddr_probe.avs')
                if fault=='probe-base':probe.set('start','0x10104')
                if fault=='probe-span':probe.set('end','0x10184')
                if fault=='probe-width':probe.set('datawidth','64')
                parameter(lw,'addressMapSysInfo').text=ET.tostring(address_map,encoding='unicode')
                raw=ET.tostring(xml);digest=hashlib.sha256(raw).hexdigest()
                (hps/'project/qsys_top/qsys_top.sopcinfo').write_bytes(raw)
                (hps/'generation.json').write_text(json.dumps({'top_system_handoff':'qsys_top/qsys_top.sopcinfo','sha256':digest}))
                (hps/'build.json').write_text(json.dumps({'generated_handoff_and_sdc_sha256':{'qsys_top/qsys_top.sopcinfo':digest}}))
                ddr=dict(self.descriptor,programming_profile='de25-embedded-hps-first-ddr-diagnostic-v1',control_abi=0x10203041)
                with patch.object(context,'_derive',return_value=ddr),patch.object(context,'_fabric_stop_inventory',
                        side_effect=ValueError('inventory differs') if fault=='inventory' else None) as inventory:
                    if fault=='pass':
                        m=context._control(project)
                        self.assertEqual(m['fabric_stop'],{'scope':'sealed-ddr-master-stop-v1','probe_cpu_base':0x20010100,
                                                         'probe_span':128,'maintenance':'held-reset-from-configuration'})
                    else:
                        with self.assertRaises(ValueError):context._control(project)
                    inventory.assert_called_once_with(project)

    def test_control_map_cannot_be_added_omitted_or_changed_outside_dedicated_image(self):
        mapping=json.loads((ROOT/'platform/embedded/tamago/nativefabric/testdata/hps-control.json').read_bytes())
        record=dict(self.record,program='fpgaload',hps_control=mapping,hps_control_sha256=context.digest(mapping))
        with patch.object(context,'derive',return_value=self.descriptor),patch.object(context,'control',return_value=mapping):
            self.assertEqual(context.checked_control(record),mapping)
            for changed in (dict(record,program='hpsio'),dict(record,hps_control=None),
                            dict(record,hps_control_sha256='f'*64),
                            dict(record,hps_control=dict(mapping,cpu_base=0xff210400))):
                with self.subTest(changed=changed),self.assertRaises(ValueError):context.checked_control(changed)
            with self.assertRaises(ValueError):context.checked_control(dict(self.record,program='fpgaload'))
            with self.assertRaises(ValueError):context.checked({'program':'fpgaload'})
            self.assertIsNone(context.checked_control(self.record))
        header=cold.header({'boot_fit': dict(cold.fit_layout.CONTRACT), **({'sd_pio':False,'chain_sha256':'a'*64,'owner_seed':1,
                            'entry_image_sha256':'b'*64,'entry_image_size':128,
                            'hps_context':self.descriptor,'hps_context_sha256':context.digest(self.descriptor),
                            'hps_control':mapping,'hps_control_sha256':context.digest(mapping)})} )
        self.assertIn('#define FES_NANO_CONTROL_PROBE 1',header)
        self.assertIn('#define FES_NANO_CONTROL_BASE 0x20010400UL',header)
        self.assertIn('#define FES_NANO_CONTROL_BUILD {0x0ea033e5U,0xbddf4c77U,0x1d14a2bbU,0xe25bb65aU}',header)

    def test_computer_accepts_ip_10_and_11_with_abi_minor_header_0_or_1(self):
        def make_project(root, version, abi_minor_hdr, create_ip_dir=True):
            project = Path(root)
            hps = project/'board/hps'
            local = hps/'project/fes_mailbox'
            (local/'generated').mkdir(parents=True)
            (hps/'project/qsys_top').mkdir(parents=True)
            ip_dir = 'fes_de25_computer_11' if version == '1.1' else 'fes_de25_computer_10'
            periph = hps/'project/peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_computer'
            (periph/'synth').mkdir(parents=True)
            if create_ip_dir:
                (periph/ip_dir/'synth/generated').mkdir(parents=True)

            files = {
                'fes_de25_computer.v': (
                    "module fes_de25_computer;\n"
                    "fes_computer_mailbox #(\n"
                    "  .ENABLE_KEYBOARD(1),\n"
                    "  .ENABLE_ZX81_TAPE(1),\n"
                    "  .MEDIA_AW(14),\n"
                    "  .UNIT0_MIN(`FES_COMPUTER_ZX81_TAPE_MIN_BYTES),\n"
                    "  .UNIT0_MAX(`FES_DE25_COMPUTER_ZX81_TAPE_MAX_BYTES)\n"
                    ") gp_mailbox();\n"
                    "endmodule\n"
                ),
                'fes_de25_computer_hw.tcl': f"set_module_property VERSION {version}\n",
                'fes_computer_mailbox.v': "module fes_computer_mailbox; endmodule\n",
                'generated/fes_de25_computer.vh': (
                    "`define FES_DE25_COMPUTER_PERIPHERAL_OFFSET 32'h00010300\n"
                    "`define FES_DE25_COMPUTER_SPAN 32'h00000020\n"
                    "`define FES_DE25_COMPUTER_VERSION 32'h00010001\n"
                    "`define FES_DE25_COMPUTER_FETCH_COUNT_OFFSET 32'h00000018\n"
                    "`define FES_DE25_COMPUTER_FETCH_ADDRESS_OFFSET 32'h0000001c\n"
                ),
                'generated/fes_computer.vh': f"`define FES_COMPUTER_ABI_MINOR 32'h{abi_minor_hdr:08x}\n",
            }
            hashes = {}
            for name, content in files.items():
                raw = content.encode()
                (local/name).write_bytes(raw)
                hashes[name] = hashlib.sha256(raw).hexdigest()
                if create_ip_dir and name in ('fes_de25_computer.v', 'generated/fes_de25_computer.vh'):
                    (periph/ip_dir/'synth'/name).write_bytes(raw)

            wrapper = periph/'synth/peripheral_subsys_fes_computer.v'
            wrapper.write_text("module peripheral_subsys_fes_computer;\nfes_de25_computer #(.EXTERNAL_RAM(0)) fes_computer();\nendmodule\n")
            (hps/'inputs.json').write_text(json.dumps({
                'computer': {'new_dma_master': False, 'source_sha256': hashes}
            }))

            addr_map = (
                "<address-map>"
                "<slave name='subsys_periph.fes_computer.avs' start='0x10300' end='0x10320' datawidth='32' />"
                "</address-map>"
            )
            xml_text = f"""<?xml version='1.0' encoding='utf-8'?>
<EnsembleReport>
  <module name="subsys_periph_fes_computer" path="subsys_periph.fes_computer" kind="fes_de25_computer" version="{version}" />
  <connection kind="avalon" start="subsys_hps_agilex_hps.lwhps2fpga" end="subsys_periph_pb_cpu_0.s0">
    <parameter name="addressMapSysInfo"><value>{ET.tostring(ET.Element('x'), encoding='unicode')}</value></parameter>
  </connection>
  <connection kind="avalon" start="subsys_periph_pb_cpu_0.m0" end="subsys_periph_fes_computer.avs">
    <parameter name="baseAddress"><value>0x00010300</value></parameter>
  </connection>
  <connection kind="reset" start="subsys_periph_periph_rst_in.out_reset" end="subsys_periph_fes_computer.reset" />
  <connection kind="clock" start="subsys_periph_periph_clk.out_clk" end="subsys_periph_fes_computer.clk">
    <parameter name="clockRateSysInfo"><value>100000000</value></parameter>
  </connection>
  <connection kind="clock" start="subsys_periph_fes_computer_pixel_clk.out_clk" end="subsys_periph_fes_computer.pixel_clk">
    <parameter name="clockRateSysInfo"><value>74250000</value></parameter>
  </connection>
</EnsembleReport>"""
            root_xml = ET.fromstring(xml_text)
            lw = root_xml.find("./connection[@start='subsys_hps_agilex_hps.lwhps2fpga']")
            lw.find("./parameter[@name='addressMapSysInfo']/value").text = addr_map
            sopc_raw = ET.tostring(root_xml)
            (hps/'project/qsys_top/qsys_top.sopcinfo').write_bytes(sopc_raw)
            control_map = {
                'architectural_lw_base': 0x20000000,
                'bridge_base': 0,
                'handoff_sha256': hashlib.sha256(sopc_raw).hexdigest(),
            }
            return project, control_map

        for version, abi_minor_hdr in (('1.0', 0), ('1.1', 1)):
            with self.subTest(version=version, abi_minor_hdr=abi_minor_hdr), tempfile.TemporaryDirectory() as tmp:
                project, control_map = make_project(tmp, version, abi_minor_hdr)
                with patch.object(context, '_control', return_value=control_map), \
                        patch.object(context, '_derive', return_value=self.descriptor):
                    result = context._computer(project)
                self.assertEqual(result['abi_minor'], 0)
                self.assertEqual(result['capabilities'], 0x803)
                self.assertEqual(result['cpu_base'], 0x20010300)

        with self.subTest(reject='abi_minor_2'), tempfile.TemporaryDirectory() as tmp:
            project, control_map = make_project(tmp, '1.1', 2)
            with patch.object(context, '_control', return_value=control_map), \
                    patch.object(context, '_derive', return_value=self.descriptor), \
                    self.assertRaisesRegex(ValueError, 'CSR/ABI version'):
                context._computer(project)

        with self.subTest(reject='module_version_1_2'), tempfile.TemporaryDirectory() as tmp:
            project, control_map = make_project(tmp, '1.2', 1)
            with patch.object(context, '_control', return_value=control_map), \
                    patch.object(context, '_derive', return_value=self.descriptor), \
                    self.assertRaisesRegex(ValueError, 'endpoint/version'):
                context._computer(project)

        with self.subTest(reject='missing_ip_11_dir'), tempfile.TemporaryDirectory() as tmp:
            project, control_map = make_project(tmp, '1.1', 1, create_ip_dir=False)
            with patch.object(context, '_control', return_value=control_map), \
                    patch.object(context, '_derive', return_value=self.descriptor), \
                    self.assertRaises((ValueError, OSError)):
                context._computer(project)


if __name__ == '__main__':
    unittest.main()
