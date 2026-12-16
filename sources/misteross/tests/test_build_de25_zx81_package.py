"""Canonical standard ZX81 identity/contract and fail-closed profile selection.

Temporary Git/ELF/report markers below exercise source and manifest boundaries;
they are deliberately unqualified and never stand in for a compiled package.
"""
import importlib.util
import json
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import tomllib
import unittest
from unittest import mock
from boards.de25nano.producers import build_zx81_package as producer
from boards.de25nano.producers import build_zx81_static_package as static
from boards.de25nano.package.export_core_package import build_identity,verify_record_source_at_revision

ROOT=Path(__file__).resolve().parents[1]


class ZX81ProducerTests(unittest.TestCase):
    def setUp(self):
        self.temp=tempfile.TemporaryDirectory(prefix='de25-zx81-producer-test-')
        self.addCleanup(self.temp.cleanup);self.root=Path(self.temp.name)
        data={producer.RECIPE:b'# fixture recipe\n',producer.ABI:b'fixture ABI',
              'boards/de25nano/producers/__init__.py':b'',
              'boards/de25nano/producers/build_menu_package.py':b'# common helper fixture\n',
              'boards/de25nano/producers/build_zx81_static_package.py':b'# static helper fixture\n',
              'cores/fes-zx81/rtl/machine.v':b'fixture machine',
              'cores/fes-common/rtl/z80/engine.sv':b'fixture CPU',
              'boards/de25nano/fixture.v':b'fixture board',
              'boards/de25nano/build.py':b'# selected DE25 Quartus helper\n',
              'boards/de25nano/quartus.lock':b'[quartus]\nversion = "26.3.0"\n',
              'boards/de25nano/package/core_package.py':b'# package helper fixture\n',
              'boards/de25nano/package/export_core_package.py':b'# export helper fixture\n',
              'cores/fes-menu/rtl/fixture.v':b'fixture reader',
              'cores/fes-splash/rtl/fixture.v':b'fixture display'}
        for root in (*producer.SOURCE_ROOTS, *producer.STATIC_SOURCE_ROOTS):
            path=Path(root)
            name=root if path.suffix else f'{root}/fixture.v'
            data.setdefault(name,b'# source closure fixture\n')
        data.update({name:b'fixture shared library' for name in producer.COMMON_LIBRARY_INPUTS})
        data.update({name:b'# fitted review fixture\n' for name in (*producer.REVIEW_INPUTS, *producer.STATIC_REVIEW_INPUTS)})
        data.update({name:b'# static review fixture\n' for name in static.REVIEW_INPUTS})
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
        self.assertEqual(value['parameters']['internal_ram_kib'],1)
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
        self.assertEqual(manifest['abi'],{'id':'fes.computer','major':1,'minor':0})
        self.assertEqual({v['id'] for v in manifest['interfaces']},
                         {'fes.video.fixed-720p60','fes.keyboard.hid','fes.gamepad.ports',
                          'fes.audio.pcm-s16-stereo-48k','fes.media.zx81-tape','fes.media.zx81-tape-write',
                          'fes.video.session-display','fes.fabric.video.display-plane','fes.fabric.de25-scanout',
                          'fes.memory.hps-ddr','fes.fabric.de25-hps-window','fes.capture.de25-native'})
        capture = next(i for i in manifest['interfaces'] if i['id']=='fes.capture.de25-native')
        self.assertFalse(capture['required'])
        self.assertEqual(next(i['minor'] for i in manifest['interfaces'] if i['id']=='fes.fabric.de25-scanout'),3)
        self.assertNotIn('roms',manifest)

    def test_de25_tape_payloads_are_capped_before_the_16k_wrap(self):
        # TS1000/TS1500 (and the shared ZX81-family mailbox) must not admit
        # .p images of 16,376-16,384 bytes: zx81_machine.sv loads non-ZX80
        # tapes at tape_addr+8 in a 14-bit address.
        self.assertEqual(producer.DE25_ZX81_TAPE_MAX_BYTES, 0x3FF7)
        self.assertLess(producer.DE25_ZX81_TAPE_MAX_BYTES, 16376)
        self.assertLess(producer.DE25_ZX81_TAPE_MAX_BYTES, 16384)
        root = Path(__file__).resolve().parents[1]
        for core_rel, wrap_rel in (
            ("boards/de25nano/shared-rtl/fes_zx81_core.v", "boards/de25nano/zx81-hps/fes_de25_zx81_standard.v"),
            ("boards/de25nano/shared-rtl/fes_zx81_min_core.v", "boards/de25nano/zx81-hps/fes_de25_zx81_min_standard.v"),
        ):
            core = (root / core_rel).read_text()
            self.assertIn("parameter [31:0] UNIT0_MAX", core)
            self.assertIn(".UNIT0_MAX(UNIT0_MAX)", core)
            wrapper = (root / wrap_rel).read_text()
            self.assertIn('`include "fes_computer.vh"', wrapper)
            self.assertNotIn('`include "generated/fes_computer.vh"', wrapper)
            zx80_branch = re.search(r"`ifdef ZX81_MODEL_ZX80(?P<branch>.*?)`else", wrapper, re.S)
            self.assertIsNotNone(zx80_branch)
            self.assertIn("`ifndef FES_COMPUTER_ZX81_TAPE_MAX_BYTES", zx80_branch["branch"])
            self.assertIn("`error", zx80_branch["branch"])
            self.assertIn("FES_COMPUTER_ZX81_TAPE_MAX_BYTES is not defined", zx80_branch["branch"])
            self.assertIn(".UNIT0_MAX(`FES_COMPUTER_ZX81_TAPE_MAX_BYTES - 1)", zx80_branch["branch"])
            self.assertIn(".UNIT0_MAX(`FES_DE25_COMPUTER_ZX81_TAPE_MAX_BYTES)", wrapper)
        wrapper = (root / "boards/de25nano/zx81-hps/fes_de25_zx81_min_standard.v").read_text()
        zx80_branch = re.search(r"`ifdef ZX81_MODEL_ZX80(?P<branch>.*?)`else", wrapper, re.S)
        tape_header = root / "boards/de25nano/zx81-hps/generated/fes_computer.vh"
        de25_header = root / "boards/de25nano/zx81-hps/generated/fes_de25_computer.vh"
        self.assertRegex(tape_header.read_text(), r"`define FES_COMPUTER_ZX81_TAPE_MAX_BYTES 32'h00004000\b")
        self.assertRegex(de25_header.read_text(), r"`define FES_DE25_COMPUTER_ZX81_TAPE_MAX_BYTES 32'h00003ff7\b")

        def defined_hex(path, name):
            match = re.search(rf"`define {name} 32'h([0-9a-fA-F]+)\b", path.read_text())
            self.assertIsNotNone(match, f"{name} must be a 32-bit hex define in {path}")
            return int(match[1], 16)

        macros = {
            "FES_COMPUTER_ZX81_TAPE_MAX_BYTES": defined_hex(
                tape_header, "FES_COMPUTER_ZX81_TAPE_MAX_BYTES"),
            "FES_DE25_COMPUTER_ZX81_TAPE_MAX_BYTES": defined_hex(
                de25_header, "FES_DE25_COMPUTER_ZX81_TAPE_MAX_BYTES"),
        }

        def evaluate_unit0_max(expression):
            rewritten = expression
            for name, value in macros.items():
                rewritten = rewritten.replace("`" + name, str(value))
            if re.search(r"[^0-9+\-*/()\s]", rewritten):
                self.fail(f"UNIT0_MAX expression is not a closed macro form: {expression}")
            return eval(rewritten, {"__builtins__": {}}, {})

        # Elaborated numeric values, not just the source expressions.
        # Evaluate the included defines here so fpga-producer CI (no Verilator)
        # still gates 16383 (ZX80) and 16375 (ZX81/Timex). When Verilator is
        # present, also elaborate the exact wrapper expressions to XML.
        verilator = shutil.which("verilator")
        for model_define, expected in (("ZX81_MODEL_ZX80", 16383), (None, 16375)):
            with self.subTest(model=model_define or "zx81-timex"):
                with tempfile.TemporaryDirectory(prefix="de25-zx81-unit0-max-") as tmp:
                    tmp_path = Path(tmp)
                    branch = (zx80_branch["branch"] if model_define else
                              re.search(r"`else(?P<branch>.*?)`endif", wrapper, re.S)["branch"])
                    guard = re.search(r"`ifndef FES_COMPUTER_ZX81_TAPE_MAX_BYTES.*?`endif", branch, re.S)
                    expression = re.search(r"\.UNIT0_MAX\(([^)]+)\)", branch)
                    self.assertIsNotNone(expression)
                    self.assertEqual(evaluate_unit0_max(expression[1]), expected)
                    if verilator is None:
                        continue
                    generated = tmp_path / "generated"
                    generated.mkdir()
                    shutil.copy2(tape_header, tmp_path / "fes_computer.vh")
                    shutil.copy2(de25_header, generated / "fes_de25_computer.vh")
                    source = tmp_path / "unit0_max_probe.sv"
                    source.write_text(
                        '`include "generated/fes_de25_computer.vh"\n'
                        '`include "fes_computer.vh"\n'
                        + ("`define ZX81_MODEL_ZX80 1\n" if model_define else "")
                        + (guard[0] + "\n" if guard else "")
                        + "module unit0_max_probe;\n"
                        + "localparam [31:0] UNIT0_MAX = " + expression[1] + ";\n"
                        + "endmodule\n")
                    elaborated = tmp_path / "unit0_max.json"
                    subprocess.run([verilator, "--json-only", "--json-only-output", str(elaborated),
                                    "--top-module", "unit0_max_probe", "-Wno-fatal",
                                    "-I" + str(tmp_path), str(source)],
                                   check=True, capture_output=True, text=True)
                    values = []
                    for module in json.loads(elaborated.read_text()).get("modulesp", []):
                        for var in module.get("stmtsp", []):
                            if var.get("type") != "VAR" or var.get("name") != "UNIT0_MAX":
                                continue
                            for const in var.get("valuep", []):
                                if const.get("type") != "CONST":
                                    continue
                                match = re.fullmatch(r"32's?h([0-9a-fA-F_]+)", const.get("name", ""))
                                if match:
                                    values.append(int(match[1].replace("_", ""), 16))
                    self.assertIn(expected, values)

    def test_each_model_builds_its_stock_ram_not_16k(self):
        # 1K titles keep code and display inside the 1 KiB mirror and fail on a
        # 16 KiB machine, on either ROM. The producer record, the DE25 RTL and the
        # audio-clock exception must all name each model's stock RAM.
        from boards.de25nano.producers import review_audio_clocks as fitted
        stock={'zx81':1,'zx80':1,'ts1000':2,'ts1500':16}
        self.assertEqual({k:m.ram_kib for k,m in producer.MACHINES.items()},stock)
        self.assertEqual(fitted.STANDARD_RAM_KIB,{producer.MACHINES[k].core_id:v for k,v in stock.items()})
        rtl=(ROOT/'boards/de25nano/shared-rtl/zx81_machine.sv').read_text()
        sizes=re.search(r"`ifdef ZX81_MODEL_TS1500\s+localparam integer INTERNAL_RAM_WORDS = (\d+);.*?"
                        r"`elsif ZX81_MODEL_TS1000\s+localparam integer INTERNAL_RAM_WORDS = (\d+);.*?"
                        r"`else\s+localparam integer INTERNAL_RAM_WORDS = (\d+);",rtl,re.S)
        self.assertIsNotNone(sizes)
        # ZX81 and ZX80 take the `else branch.
        self.assertEqual([int(n)//1024 for n in sizes.groups()],[stock['ts1500'],stock['ts1000'],stock['zx81']])
        self.assertEqual(stock['zx80'],stock['zx81'])
        builtin=re.search(r"begin : builtin_ram(?P<body>.*?)end endgenerate",rtl,re.S)
        self.assertIsNotNone(builtin)
        self.assertIn('.ADDRWIDTH(INTERNAL_RAM_WIDTH), .NUMWORDS(INTERNAL_RAM_WORDS)',builtin['body'])
        self.assertNotIn('16384',builtin['body'])
        self.assertNotRegex(builtin['body'],r'ADDRWIDTH\(14\)')

    def test_each_model_is_its_own_package_identity_and_contract(self):

        self.assertEqual(producer.MODELS,('zx81','zx80','ts1000','ts1500'))
        payload=self.root/'core.rbf';payload.write_bytes(b'unqualified payload fixture')
        ids=set()
        for key in producer.MODELS:
            with self.subTest(model=key):
                raw=producer.create_build_record(self.root,'https://github.com/fes-system/fes',self.revision,
                                                 self.tools,self.execution,self.captured,model=key)
                fields=verify_record_source_at_revision(self.root,raw)
                machine=producer.MACHINES[key]
                self.assertEqual((fields['parameters']['core_id'],fields['parameters']['model']),(machine.core_id,key))
                self.assertEqual(fields['parameters']['internal_ram_kib'],machine.ram_kib)
                ids.add(build_identity(raw))
                manifest=tomllib.loads(producer.manifest(raw,payload).decode())
                self.assertEqual((manifest['core']['id'],manifest['core']['name']),(machine.core_id,machine.name))
                media=[i['id'] for i in manifest['interfaces'] if i['id'].startswith('fes.media.')]
                self.assertEqual(media,['fes.media.zx81-tape']+(['fes.media.zx81-tape-write'] if key!='zx80' else []))
                changed=json.loads(raw);changed['parameters']['core_id']='fes.zx81' if key!='zx81' else 'fes.zx80'
                with self.assertRaisesRegex(producer.BuildError,'does not match'):
                    producer.manifest(json.dumps(changed).encode(),payload)
        self.assertEqual(len(ids),4)
        with self.assertRaisesRegex(producer.BuildError,'must be one of'):
            producer.create_build_record(self.root,'https://github.com/fes-system/fes',self.revision,
                                         self.tools,self.execution,self.captured,model='zx82')

    def test_model_selection_refuses_before_any_build(self):
        with mock.patch.object(producer,'computer',side_effect=AssertionError('builder ran')):
            with self.assertRaisesRegex(producer.BuildError,'must be one of'):
                producer.build(quartus_root='',vendor_archive=None,model='spectrum')
            with self.assertRaisesRegex(producer.BuildError,'ZX81 only'):
                producer.build(quartus_root='',vendor_archive=Path('unopened.zip'),static_expansion=True,model='zx80')
        with self.assertRaises(SystemExit):
            producer.main(['--model','zx82'])

    def test_cli_and_wrong_pinned_inputs_refuse_before_any_build(self):
        with mock.patch.object(producer,'computer',side_effect=AssertionError('builder ran')):
            with self.assertRaisesRegex(producer.BuildError,'requires --vendor-archive'):
                producer.build(quartus_root='',vendor_archive=None)
            with self.assertRaisesRegex(producer.BuildError,'pinned recipe'):
                producer._require_clean_source(self.root,pinned_inputs=('foreign','ABI'))
            with self.assertRaisesRegex(producer.BuildError,'must be one of'):
                producer._require_clean_source(self.root,model='spectrum')

    def test_source_check_takes_the_recipe_model_option(self):
        with mock.patch.object(producer,'require_clean_source',return_value='checked') as check:
            for model in producer.MODELS:
                self.assertEqual(producer._require_clean_source(self.root,model=model),'checked')
        self.assertEqual(check.call_count,len(producer.MODELS))

    def test_static_record_has_independent_control_identity_and_no_constant_pcm_policy(self):
        def record(controller='1' * 32, placement='X2 Y7 X26 Y12'):
            return static.create_build_record(self.root, 'https://github.com/fes-system/fes', self.revision,
                self.tools, self.execution, self.captured, control_build_id=controller,
                placement=placement, routing='X1 Y6 X27 Y13')
        raw = record(); fields = verify_record_source_at_revision(self.root, raw)
        p = fields['parameters']
        self.assertEqual(p['programming_profile'], static.PROGRAMMING_PROFILE)
        self.assertTrue(p['expansion_socket'])
        self.assertEqual(p['static_default_persona_id'], 0xc001a001)
        self.assertEqual(p['signoff_policy'], static.SIGNOFF_POLICY)
        self.assertTrue(set(static.REVIEW_INPUTS) <= set(fields['source_inputs']))
        self.assertNotEqual(build_identity(raw), p['static_control_build_id'])
        for name in ('audio_clock_reference_policy', 'hdmi_output_policy', 'internal_ram_kib'):
            self.assertNotIn(name, p)
        self.assertNotEqual(build_identity(raw), build_identity(record('2' * 32)))
        self.assertNotEqual(build_identity(raw), build_identity(record(placement='X3 Y7 X26 Y12')))
        with self.assertRaises(producer.BuildError): record('not-an-id')
        with self.assertRaises(producer.BuildError): record(placement='X2 Y7 X26 Y12; ignored')

    def test_static_manifest_post_fit_seals_do_not_change_the_functional_id(self):
        record = static.create_build_record(self.root, 'https://github.com/fes-system/fes', self.revision,
            self.tools, self.execution, self.captured, control_build_id='1' * 32,
            placement='X2 Y7 X26 Y12', routing='X1 Y6 X27 Y13')
        base = self.root / 'core.rbf'; base.write_bytes(b'synthetic base, never deploy')
        persona = self.root / 'persona.rbf'; persona.write_bytes(b'synthetic empty persona, never deploy')
        shell = dict(control_build_id='1' * 32, root_qdb_sha256='2' * 64,
            interface_sha256='3' * 64, clock_reset_sha256='4' * 64, vendor_pof={'hash': '5' * 64})
        first = static.manifest(record, base, persona, {'shell': shell})
        fields = tomllib.loads(first.decode())
        self.assertEqual(fields['format'], 5)
        self.assertEqual(fields['build']['id'], build_identity(record))
        self.assertEqual(fields['static_expansion']['control_build_id'], '1' * 32)
        self.assertEqual(fields['target']['programming_profile'], static.PROGRAMMING_PROFILE)
        self.assertEqual([i for i in fields['interfaces'] if i['id'] == 'fes.expansion.zx81-bus'],
                         [dict(id='fes.expansion.zx81-bus', major=2, minor=0, required=False)])
        shell['root_qdb_sha256'] = '6' * 64
        second = static.manifest(record, base, persona, {'shell': shell})
        self.assertNotEqual(first, second)
        self.assertEqual(tomllib.loads(second.decode())['build']['id'], fields['build']['id'])

    def test_static_selection_requires_explicit_regions_before_any_build(self):
        with mock.patch.object(static, 'builder', side_effect=AssertionError('builder ran')):
            with self.assertRaisesRegex(producer.BuildError, 'placement and --routing'):
                producer.build(quartus_root='', vendor_archive=Path('unopened.zip'), static_expansion=True)
        with self.assertRaisesRegex(producer.BuildError, 'require --static-expansion'):
            producer.build(quartus_root='', vendor_archive=None, placement='X2 Y7 X26 Y12')

    def test_capture_contains_the_real_profile_and_hdmi_helpers(self):
        captured=producer.computer(ROOT).capture_standard_board()
        for name in ('zx81-hps/managed_bram.py','scanout/hdmi_inputs.py','scanout/build.py','hps/build.py',
                     'zx81-hps/fes_de25_zx81_min_standard.v','zx81-hps/fes_de25_audio.v',
                     'zx81-hps/standard-min-clocks.sdc','shared-rtl/fes_zx81_min_core.v',
                     'shared-rtl/fes_zx81_raw_capture.v','scanout/fes_de25_min_scanout.v'):
            key='sources/misteross/boards/de25nano/'+name
            self.assertEqual(captured[key],(ROOT/'boards/de25nano'/name).read_bytes())


if __name__=='__main__':unittest.main()
