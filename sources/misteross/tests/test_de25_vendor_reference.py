"""Vendor-profile drift controls; synthetic project files are not FPGA evidence."""
import json
import shutil
from pathlib import Path
import tempfile
import unittest
from unittest import mock
import zipfile
import xml.etree.ElementTree as ET

from boards.de25nano.dreamcast import audio
from boards.de25nano.scanout import vendor_reference as reference


class VendorReferenceTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.project = Path(self.temporary.name)
        self.expected = json.loads((Path(__file__).parent /
            'fixtures/de25_vendor_hdmi_profile.json').read_text())
        (self.project / 'fes_combined').mkdir()
        (self.project / 'fes_mailbox').mkdir()
        (self.project / 'output_files').mkdir()
        assignments, fitted = [], []
        for name, pin in self.expected['pins'].items():
            assignments += [f'set_location_assignment PIN_{pin["pin"]} -to {name}',
                            f'set_instance_assignment -name IO_STANDARD "{pin["standard"]}" -to {name}']
            fitted.append(f'{name} : {pin["pin"]} : output : {pin["standard"]} : bank voltage : bank')
        (self.project / 'golden_top.qsf').write_text('\n'.join(assignments) + '\n' +
            'set_global_assignment -name IP_FILE fes_combined/sys_pll.ip\n')
        (self.project / 'output_files/golden_top.pin').write_text('\n'.join(fitted) + '\n')
        ns = 'http://www.accellera.org/XMLSchema/IPXACT/1685-2014'
        extension = 'http://www.altera.com/XMLSchema/IPXact2014/extensions'
        root = ET.Element('component')
        params = ET.SubElement(ET.SubElement(root, '{' + extension + '}altera_module_parameters'),
                               '{' + ns + '}parameters')
        for name, value in self.expected['pll_parameters'].items():
            param = ET.SubElement(params, '{' + ns + '}parameter', parameterId=name)
            ET.SubElement(param, '{' + ns + '}value').text = value
        (self.project / 'fes_combined/sys_pll.ip').write_bytes(ET.tostring(root))
        (self.project / 'sys_pll.ip').write_bytes(ET.tostring(root))
        (self.project / 'fes_mailbox/fes_de25_scanout_board.v').write_text(
            'sys_pll video_clock (.refclk(CLOCK0_50), .outclk_0(pixel_clk));\n'
            'assign HDMI_TX_CLK = ~pixel_clk;\n')
        (self.project / 'fes_mailbox/board.v').write_text(
            'sys_pll video_clock (.refclk(CLOCK0_50), .outclk_0(pixel_clk));\n'
            'assign HDMI_TX_CLK = pixel_clk;\n')
        config = reference.HDMI_CONFIG.read_bytes()
        (self.project / 'fes_mailbox' / reference.HDMI_CONFIG.name).write_bytes(config)
        self.expected['hdmi_config_sha256'] = reference.sha(config)

    def validate(self, core='fes.menu'):
        return reference.validate_project(self.project, self.expected, core)

    def test_the_two_supported_cores_bind_the_complete_reference_profile(self):
        for core in ('fes.menu', 'fes.zx81'):
            qsf = self.project / 'golden_top.qsf'
            if core == 'fes.zx81':
                qsf.write_text(qsf.read_text().replace('IP_FILE fes_combined/sys_pll.ip',
                                                       'IP_FILE sys_pll.ip'))
            result = self.validate(core)
            self.assertEqual(len(result['pins']), 37)
            self.assertEqual(len(result['transmitter_lut']), 33)
            self.assertFalse(result['independent_pcb_timing_qualified'])
            self.assertFalse(result['hardware_acceptance'])

    def test_dreamcast_wip_checks_the_managed_menu_hdmi_shell(self):
        self.assertEqual(self.validate('fes.dreamcast'), self.validate('fes.menu'))
        with self.assertRaises(reference.BuildError):
            self.validate('fes.dreamcast-other')
        qsf = self.project / 'golden_top.qsf'
        qsf.write_text(qsf.read_text().replace('IP_FILE fes_combined/sys_pll.ip', 'IP_FILE sys_pll.ip'))
        with self.assertRaisesRegex(reference.BuildError, 'checked video PLL'):
            self.validate('fes.dreamcast')

    def test_standard_computer_selects_the_same_checked_board_clock_shell(self):
        for core in ('fes.zx81', 'fes.zx80', 'fes.ts1000', 'fes.ts1500', 'fes.spectrum128', 'fes.ramtest'):
            result=reference.validate_project(self.project,self.expected,core,standard_core=True)
            self.assertEqual(len(result['pins']),37)
            self.assertFalse(result['hardware_acceptance'])
        for core in ('fes.menu', 'fes.spectrum128-other'):
            with self.assertRaises(reference.BuildError):
                reference.validate_project(self.project,self.expected,core,standard_core=True)

    def test_a_native_family_computer_selects_the_same_shell(self):
        from scripts import core_family
        families = {'fes.example': {'input_profile': 'computer'}, 'fes.example-display': {'input_profile': 'scanout'}}
        with mock.patch.object(core_family, 'de25_cores', return_value=families):
            self.assertEqual(reference.validate_project(self.project, self.expected, 'fes.example', standard_core=True),
                             reference.validate_project(self.project, self.expected, 'fes.zx81', standard_core=True))
            for core in ('fes.example-display', 'fes.example-other', 'fes.menu'):
                with self.assertRaisesRegex(reference.BuildError, 'unsupported standard-core'):
                    reference.validate_project(self.project, self.expected, core, standard_core=True)
        with mock.patch.object(core_family, 'de25_cores', side_effect=core_family.FamilyError('two families')):
            with self.assertRaisesRegex(reference.BuildError, 'two families'):
                reference.validate_project(self.project, self.expected, 'fes.example', standard_core=True)

    def test_the_selected_core_must_compile_the_checked_pll(self):
        qsf = self.project / 'golden_top.qsf'
        original = qsf.read_text()
        for text in [original.replace('IP_FILE fes_combined/sys_pll.ip', 'IP_FILE sys_pll.ip'),
                     original.replace('IP_FILE fes_combined/sys_pll.ip', 'IP_FILE other.ip'),
                     original + 'set_global_assignment -name IP_FILE sys_pll.ip\n']:
            qsf.write_text(text)
            with self.assertRaises(reference.BuildError):
                self.validate()
        qsf.write_text(original.replace('IP_FILE fes_combined/sys_pll.ip', 'IP_FILE sys_pll.ip'))
        (self.project / 'sys_pll.ip').unlink()
        with self.assertRaises(FileNotFoundError):
            self.validate('fes.zx81')

    def test_source_and_actual_fitted_pin_drift_are_rejected_independently(self):
        for name, before, after in [
            ('golden_top.qsf', 'PIN_DJ24', 'PIN_DJ23'),
            ('golden_top.qsf', '"1.1-V" -to HDMI_TX_CLK', '"3.3-V LVCMOS" -to HDMI_TX_CLK'),
            ('output_files/golden_top.pin', 'DJ24', 'DJ23'),
            ('output_files/golden_top.pin', 'HDMI_TX_CLK', 'OTHER_CLOCK'),
        ]:
            path = self.project / name
            original = path.read_text()
            self.assertIn(before, original)
            try:
                path.write_text(original.replace(before, after))
                with self.assertRaises(reference.BuildError):
                    self.validate()
            finally:
                path.write_text(original)
        path = self.project / 'golden_top.qsf'
        path.write_text(path.read_text() + 'set_location_assignment PIN_DJ24 -to HDMI_TX_CLK\n')
        with self.assertRaises(ValueError):
            self.validate()

    def test_frequency_phase_duty_cycle_and_forwarding_are_not_approximated(self):
        path = self.project / 'fes_combined/sys_pll.ip'
        original = path.read_bytes()
        for parameter, value in [('gui_output_clock_frequency0', '65.0'),
                                 ('gui_phase_shift0', '180.0'), ('gui_duty_cycle0', '40.0')]:
            root = ET.fromstring(original)
            for element in root.iter():
                if element.get('parameterId') == parameter:
                    next(iter(element)).text = value
            path.write_bytes(ET.tostring(root))
            with self.assertRaises(reference.BuildError):
                self.validate()
        path.write_bytes(original)
        path = self.project / 'fes_mailbox/fes_de25_scanout_board.v'
        original = path.read_text()
        for before, after in [('= ~pixel_clk;', '= pixel_clk;'),
                              ('(CLOCK0_50)', '(CLOCK2_50)')]:
            path.write_text(original.replace(before, after))
            with self.assertRaises(reference.BuildError):
                self.validate()

    def test_every_transmitter_write_and_its_order_are_required(self):
        path = self.project / 'fes_mailbox/fes_de25_scanout_hdmi_config.v'
        original = path.read_text()
        for text in [original.replace("16'hba60", "16'hba20"),
                     original.replace("        6'd0:  setting = 16'h96f6;", ''),
                     original.replace("6'd1: ", "6'd2: "),
                     original + "\n6'd0: setting = 16'h0000;"]:
            self.assertNotEqual(text, original)
            path.write_text(text)
            with self.assertRaises(reference.BuildError):
                self.validate()

    def test_stereo_requires_exact_profile_and_captured_derivation(self):
        path = self.project / 'managed'
        parameters = {'core_id': 'fes.dreamcast', 'hdmi_output_policy': reference.POLICY,
                      'dreamcast_audio': audio.POLICY, 'programming_profile': 'de25-linux-dreamcast-v1',
                      'hps_initialization': 'HPS FIRST', 'firmware_transport': 'de25-hps-boot-v1',
                      'gdrom_transport': 'de25-hps-readonly-v1',
                      'dreamcast_video': 'bank-b-rgb565-rgb888-xrgb8888-720p-v3',
                      'dreamcast_aica': 'fabric-arm-boot-board-sdram-v1'}
        derivation = 'boards/de25nano/dreamcast/audio.py'
        record = {'recipe': 'boards/de25nano/dreamcast/managed.py', 'parameters': parameters,
                  'source_inputs': {derivation: reference.sha(Path(audio.__file__).read_bytes())}}
        record_path = self.project / 'build-inputs.json'
        with mock.patch.object(reference, 'profile', return_value=self.expected) as profile, \
                mock.patch.object(reference, 'validate_project') as validate:
            record_path.write_text(json.dumps(record))
            reference.project_reference(path, {})
            profile.assert_called_once_with({}, stereo=audio)
            validate.assert_called_once_with(path / 'combined/hps/project', self.expected,
                                             'fes.dreamcast', standard_core=False)
            for key, value in (('core_id', 'fes.menu'), ('dreamcast_audio', False),
                               ('dreamcast_aica', 'other'), ('dreamcast_video', 'other'),
                               ('programming_profile', 'other'), ('standard_core', True)):
                record_path.write_text(json.dumps({**record, 'parameters': {**parameters, key: value}}))
                with self.assertRaisesRegex(reference.BuildError, 'unsupported Dreamcast transmitter'):
                    reference.project_reference(path, {})
            record_path.write_text(json.dumps({**record, 'source_inputs': {derivation: '0' * 64}}))
            with self.assertRaisesRegex(reference.BuildError, 'differs from captured source'):
                reference.project_reference(path, {})
            del parameters['dreamcast_audio']
            profile.reset_mock()
            record_path.write_text(json.dumps(record))
            reference.project_reference(path, {})
            profile.assert_called_once_with({}, stereo=None)

    def test_stereo_profile_derives_only_the_selected_three_rows(self):
        project = self.project / 'fes_mailbox'
        config = project / audio.HDMI_CONFIG
        original = config.read_bytes()
        members = {name: b'locked test member' for name in reference.MEMBERS}
        with mock.patch.object(reference, 'MEMBERS', {n: reference.sha(x) for n, x in members.items()}), \
                mock.patch.object(reference, 'pins', return_value=self.expected['pins']), \
                mock.patch.object(reference.display, 'expected_pll', return_value=self.expected['pll_parameters']):
            silent = reference.profile(members)
            stereo = reference.profile(members, stereo=audio)
        self.assertNotIn('transmitter_audio', silent)
        writes = [(index, stock, derived) for index, (stock, derived) in enumerate(
            zip(silent['transmitter_lut'], stereo['transmitter_lut'], strict=True)) if stock != derived]
        self.assertEqual(writes, [(6, '0cbc', '0c84'), (16, '7307', '7301'), (17, '761f', '7600')])
        self.assertEqual(stereo['transmitter_audio'], {
            'policy': audio.POLICY, 'original_config_sha256': reference.sha(original),
            'stereo_config_sha256': reference.sha(audio.stereo_config(original))})
        with self.assertRaises(reference.BuildError):
            reference.validate_project(self.project, stereo, 'fes.dreamcast')
        config.write_bytes(audio.stereo_config(original))
        self.assertEqual(reference.validate_project(self.project, stereo, 'fes.dreamcast')['transmitter_audio'],
                         stereo['transmitter_audio'])
        with self.assertRaises(reference.BuildError):
            self.validate('fes.dreamcast')
        with self.assertRaisesRegex(reference.BuildError, 'differs from the checked source'):
            config.write_bytes(config.read_bytes() + b'\n// unreviewed circuit source change\n')
            reference.validate_project(self.project, stereo, 'fes.dreamcast')

    def test_stereo_collect_verify_round_trip_with_real_files(self):
        # Build a synthetic resource ZIP. Replace only the test trust anchors,
        # not any verifier, parser, or filesystem operation under test.
        stock_lut = self.expected['transmitter_lut']
        qsf = (self.project / 'golden_top.qsf').read_bytes()
        stock_device = b'<ipxact:value>A5EB013BB23BE4SR1</ipxact:value>'
        own = {key: before for key, (before, _) in reference.display.OWN_PLL_SETTINGS.items()}
        params = {key: value for key, value in {**self.expected['pll_parameters'], **own}.items() if value is not None}
        pll = (b'<component xmlns:ipxact="http://www.accellera.org/XMLSchema/IPXACT/1685-2014" '
               b'xmlns:a="http://www.altera.com/XMLSchema/IPXact2014/extensions">'
               b'<a:altera_module_parameters><ipxact:parameters>' +
               b''.join(f'<ipxact:parameter parameterId="{key}"><ipxact:value>{value}</ipxact:value>'
                        '</ipxact:parameter>'.encode() for key, value in params.items()) +
               b'</ipxact:parameters></a:altera_module_parameters>' + stock_device + b'</component>')
        self.assertEqual(pll.count(stock_device), 2)
        members = {'Demonstration/FPGA/Golden_top/golden_top.qsf': qsf,
                   reference.PREFIX + 'golden_top.qsf': qsf,
                   reference.PREFIX + 'sys_pll.ip': pll}
        archive = self.project / 'vendor.zip'
        with zipfile.ZipFile(archive, 'w') as package:
            for name, data in members.items():
                package.writestr(name, data)

        root = self.project / 'managed'
        tree = root / 'combined/hps/project'
        tree.mkdir(parents=True)
        for name in ('golden_top.qsf', 'output_files', 'fes_combined', 'fes_mailbox'):
            src = self.project / name
            if src.is_dir():
                shutil.copytree(src, tree / name)
            else:
                shutil.copyfile(src, tree / name)
        self.assertEqual(reference.display.expected_pll(pll), self.expected['pll_parameters'])

        parameters = {'core_id': 'fes.dreamcast', 'hdmi_output_policy': reference.POLICY,
                      'programming_profile': 'de25-linux-dreamcast-v1',
                      'hps_initialization': 'HPS FIRST', 'firmware_transport': 'de25-hps-boot-v1',
                      'gdrom_transport': 'de25-hps-readonly-v1',
                      'dreamcast_video': 'bank-b-rgb565-rgb888-xrgb8888-720p-v3',
                      'dreamcast_aica': 'fabric-arm-boot-board-sdram-v1'}
        derivation = 'boards/de25nano/dreamcast/audio.py'
        record = {'recipe': 'boards/de25nano/dreamcast/managed.py', 'parameters': parameters,
                  'source_inputs': {derivation: reference.sha(Path(audio.__file__).read_bytes())}}
        record_path = root.parent / 'build-inputs.json'
        stock_receipt = self.project / 'stock-review'
        stereo_receipt = self.project / 'stereo-review'
        config = tree / 'fes_mailbox' / audio.HDMI_CONFIG
        stock = config.read_bytes()

        with mock.patch.object(reference, 'MEMBERS', {n: reference.sha(b) for n, b in members.items()}), \
                mock.patch.object(reference, 'ARCHIVE_SHA256', reference.sha(archive.read_bytes())):
            record_path.write_text(json.dumps(record))
            silent = reference.collect(root, stock_receipt, archive)
            self.assertEqual(reference.verify(root, stock_receipt), silent)
            self.assertNotIn('transmitter_audio', silent)
            self.assertEqual(silent['transmitter_lut'], stock_lut)
            self.assertFalse(silent['hardware_acceptance'])
            silent_json = (stock_receipt / 'receipt.json').read_bytes()

            parameters['dreamcast_audio'] = audio.POLICY
            record_path.write_text(json.dumps(record))
            stereo = audio.stereo_config(stock)
            config.write_bytes(stereo)
            result = reference.collect(root, stereo_receipt, archive)
            self.assertEqual(reference.verify(root, stereo_receipt), result)
            self.assertEqual(result['transmitter_audio']['stereo_config_sha256'], reference.sha(stereo))
            self.assertFalse(result['hardware_acceptance'])
            for name, data in members.items():
                self.assertEqual((stereo_receipt / 'vendor' / name).read_bytes(), data)

            def rejects(path, altered, error):
                original = path.read_bytes()
                try:
                    path.write_bytes(altered)
                    with self.assertRaisesRegex(reference.BuildError, error):
                        reference.verify(root, stereo_receipt)
                finally:
                    path.write_bytes(original)

            rejects(config, stereo + b'\n// unreviewed fabric edit\n', 'checked source')
            rejects(config, stock, 'transmitter values')
            rejects(record_path, json.dumps({**record, 'parameters': {
                **parameters, 'dreamcast_audio': 'wrong-audio-policy'}}).encode(),
                'unsupported Dreamcast transmitter')
            rejects(record_path, json.dumps({**record, 'parameters': {
                **parameters, 'hdmi_output_policy': 'wrong-board-policy'}}).encode(),
                'did not select the vendor board')
            rejects(record_path, json.dumps({**record, 'source_inputs': {derivation: '0' * 64}}).encode(),
                    'differs from captured source')
            rejects(stereo_receipt / 'receipt.json', json.dumps({**result, 'hardware_acceptance': True}).encode(),
                    'reference or fitted artifact changed')
            archive_member = reference.PREFIX + 'sys_pll.ip'
            rejects(stereo_receipt / 'vendor' / archive_member, pll + b'\n',
                    'differ from the locked resource')
            self.assertEqual(reference.verify(root, stereo_receipt), result)

            ds = dict(core_id='fes.nds', model='nds', programming_profile='de25-linux-computer-v1',
                      standard_core=True, minimal_scanout=True, expansion_socket=False,
                      hps_initialization='HPS FIRST', hdmi_output_policy=reference.POLICY,
                      machine_clock_hz=100000000, system_clock_hz=100000000, audio_clock_requested_hz=12288000,
                      audio_clock_reference_policy=reference.NDS_AUDIO_POLICY)
            nds = {**record, 'recipe': reference.NDS_RECIPE, 'parameters': ds}
            record_path.write_text(json.dumps(nds))
            ds_receipt = self.project / 'ds-review'
            with mock.patch.object(reference, 'native_family_computer', return_value=True):
                checked = reference.collect(root, ds_receipt, archive)
                self.assertEqual(reference.verify(root, ds_receipt), checked)
                self.assertEqual(checked['transmitter_lut'], result['transmitter_lut'])
                self.assertEqual(checked['transmitter_audio']['policy'], reference.NDS_AUDIO_POLICY)
                with self.assertRaises(reference.BuildError):
                    reference.verify(root, stereo_receipt)
                config.write_bytes(stock)
                with self.assertRaisesRegex(reference.BuildError, 'transmitter values'):
                    reference.verify(root, ds_receipt)
                config.write_bytes(stereo)
                for changed in ({'recipe': record['recipe']}, {'source_inputs': {derivation: '0' * 64}},
                                *({'parameters': {**ds, key: value}} for key, value in (
                                    ('core_id', 'fes.menu'), ('model', 'other'), ('standard_core', 1),
                                    ('machine_clock_hz', 50000000), ('dreamcast_audio', audio.POLICY),
                                    ('audio_clock_reference_policy', audio.POLICY)))):
                    record_path.write_text(json.dumps({**nds, **changed}))
                    with self.subTest(change=changed), self.assertRaises(reference.BuildError):
                        reference.verify(root, ds_receipt)
            del parameters['dreamcast_audio']
            record_path.write_text(json.dumps(record))
            config.write_bytes(stock)
            self.assertEqual(reference.verify(root, stock_receipt), silent)
            self.assertEqual((stock_receipt / 'receipt.json').read_bytes(), silent_json)
            with self.assertRaisesRegex(reference.BuildError, 'reference or fitted artifact changed'):
                reference.verify(root, stereo_receipt)

    def test_a_forged_or_partial_vendor_snapshot_is_not_a_reference(self):
        for members in ({}, {name: b'changed vendor source' for name in reference.MEMBERS}):
            with self.assertRaises(reference.BuildError):
                reference.profile(members)
        archive = self.project / 'wrong.zip'
        archive.write_bytes(b'not the locked vendor ZIP')
        with self.assertRaises(reference.BuildError):
            reference.collect(self.project, self.project / 'review', archive)

    def test_mode_1080p_menu_validates_two_output_148_5_mhz_ddio_profile(self):
        expected_1080 = json.loads(json.dumps(self.expected))
        expected_1080['pll_parameters'].update({
            'gui_number_of_clocks': '2',
            'gui_output_clock_frequency0': '148.5',
            'gui_actual_output_clock_frequency0': '148.5',
            'gui_output_clock_frequency1': '148.5',
            'gui_actual_output_clock_frequency1': '148.5',
            'gui_ps_units1': 'ps',
            'gui_phase_shift1': f'{reference.display.PLL_1080P_PHASE_PS}.0',
            'gui_actual_phase_shift1': f'{reference.display.PLL_1080P_PHASE_PS}.0',
            'gui_duty_cycle1': '50.0',
        })
        ns = 'http://www.accellera.org/XMLSchema/IPXACT/1685-2014'
        extension = 'http://www.altera.com/XMLSchema/IPXact2014/extensions'
        root = ET.Element('component')
        params = ET.SubElement(ET.SubElement(root, '{' + extension + '}altera_module_parameters'),
                               '{' + ns + '}parameters')
        for name, value in expected_1080['pll_parameters'].items():
            param = ET.SubElement(params, '{' + ns + '}parameter', parameterId=name)
            ET.SubElement(param, '{' + ns + '}value').text = value
        (self.project / 'fes_combined/sys_pll.ip').write_bytes(ET.tostring(root))
        qsf = self.project / 'golden_top.qsf'
        qsf.write_text(qsf.read_text() + 'set_global_assignment -name VERILOG_MACRO "FES_DE25_MODE_1080P=1"\n')
        (self.project / 'fes_mailbox/fes_de25_scanout_board.v').write_text(
            'sys_pll video_clock (.refclk(CLOCK0_50), .outclk_0(pixel_clk), .outclk_1(pixel_clk_out));\n'
            'tennm_ph2_ddio_out hdmi_clk_ddio (.datainhi(clk_div), .datainlo(~clk_div), '
            '.dataout(HDMI_TX_CLK), .clk(pixel_clk_out));\n')
        result = reference.validate_project(self.project, expected_1080, 'fes.menu', mode_1080p=True)
        self.assertEqual(result['pll_parameters']['gui_output_clock_frequency0'], '148.5')
        with self.assertRaises(reference.BuildError):
            reference.validate_project(self.project, expected_1080, 'fes.zx81', mode_1080p=True)


if __name__ == '__main__':
    unittest.main()
