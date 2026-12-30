"""The CD-i's DE25 machine, package and signoff table against the shared DE25 rules (ADR 0013)."""
from pathlib import Path
import tomllib
import unittest

from boards.de25nano.package.export_core_package import verify_record_source_at_revision
from boards.de25nano.producers import build_cdi_package as cdi
from tests import (test_build_de25_machine_package as machine_package, test_de25_machine_findings as findings,
                   test_de25_quartus_tools, test_de25nano_machines)

ROOT = Path(__file__).resolve().parents[1]
CdiDerivations = test_de25nano_machines.suite('de25_cdi_build_tests', 'cdi')
SHELL = findings.S.replace('system|', '')


class CdiQuartusToolLookupTests(test_de25_quartus_tools.QuartusToolLookupTests):
    producers = (cdi,)


class CdiPackageTest(machine_package.MachineProducerFixture):
    PRODUCERS = (cdi,)

    def test_cdi_declares_exactly_what_its_mailbox_reports(self):
        payload = self.root / 'core.rbf'
        payload.write_bytes(b'unqualified payload fixture')
        self.addCleanup(payload.unlink)
        record = self.record(cdi, 'cdi490')
        parameters = verify_record_source_at_revision(self.root, record)['parameters']
        self.assertEqual((parameters['core_id'], parameters['rom_id'], parameters['model']),
                         ('fes.cdi', 'cdi-firmware', 'cdi490'))
        self.assertEqual((parameters['firmware_delivery'], parameters['firmware_bytes']),
                         ('gp-firmware-upload-v1', 655360))
        self.assertEqual(parameters['guest_memory'], 'hps-window')
        self.assertEqual(parameters['machine_clock_hz'], 30000000)
        manifest = tomllib.loads(cdi.manifest(record, payload).decode())
        self.assertEqual(manifest['abi'], {'id': 'fes.computer', 'major': 1, 'minor': 1})
        interfaces = {i['id']: i for i in manifest['interfaces']}
        self.assertEqual(set(interfaces), {
            'fes.video.fixed-720p60', 'fes.keyboard.hid', 'fes.gamepad.ports', 'fes.mouse.relative',
            'fes.audio.pcm-s16-stereo-48k', 'fes.video.session-display',
            'fes.fabric.video.display-plane', 'fes.fabric.de25-scanout', 'fes.fabric.firmware-upload',
            'fes.memory.hps-ddr', 'fes.media.atapi-cd', 'fes.fabric.de25-hps-window', 'fes.capture.de25-native'})
        self.assertEqual({name for name, i in interfaces.items() if not i['required']}, {'fes.capture.de25-native'})
        # The runtime admits the package only if its required capability
        # interfaces are exactly the mailbox's: the words the DE25 sim reads.
        masks = {}
        for line in (ROOT / machine_package.shared.ABI).read_text().splitlines():
            parts = line.split()
            if len(parts) == 3 and parts[1].startswith('FES_COMPUTER_INTERFACE_') and \
                    parts[1].endswith('_CAPABILITY_MASK'):
                name = parts[1][len('FES_COMPUTER_INTERFACE_'):-len('_CAPABILITY_MASK')]
                masks[name] = int(parts[2].split("'h")[1], 16)
        word = 0
        for name, interface in interfaces.items():
            key = name.removeprefix('fes.').replace('.', '_').replace('-', '_').upper()
            if interface['required'] and key in masks:
                word |= masks[key]
        self.assertEqual((word & 0xffff, word >> 16), (0x310f, 0x0200))


class CdiFindingsTest(unittest.TestCase):
    def test_cdi_admits_the_window_base_and_not_the_fault_record(self):
        table = findings.mf.bases('fes.cdi')
        sdc = (ROOT / 'boards/de25nano/cdi/cdi-clocks.sdc').read_text()
        self.assertEqual(table.WINDOW_BASE, findings.TABLE.WINDOW_BASE)
        w = SHELL + 'window_control|'
        # The rows of 27f86ab3b's fit, verbatim.
        base = [[w + f'base_lo[{i}]', w + f'base_machine[{i}]', findings.TABLE.SYS, findings.MACHINE, 'Asynchronous transfer', '']
                for i in (16, 22)]
        underflow = [SHELL + 'display|memory|frame_underflow_pix',
                     SHELL + 'display|memory|frame_underflow_cap',
                     findings.PIXEL, findings.TABLE.SYS, 'Asynchronous transfer', '']

        def groups(rows):
            [entry] = findings.mf.review(findings.report({'CDC-50001': (findings.CDC, rows)}), sdc, table.BASES)
            return {group['name']: group['rows'] for group in entry['groups']}

        self.assertEqual(groups([underflow])['window-base'], 0)
        self.assertEqual(groups([underflow] + base)['window-base'], 2)
        unreviewed = {
            'the fault record': [w + 'fault_launch[0]', w + 'machine_fault[0]', findings.MACHINE, findings.TABLE.SYS],
            'the base in reverse': [w + 'base_lo[16]', w + 'base_machine[16]', findings.MACHINE, findings.TABLE.SYS],
            'the base from the pixel clock': [w + 'base_lo[16]', w + 'base_machine[16]', findings.PIXEL, findings.MACHINE],
            'the base into another sink': [w + 'base_lo[3]', SHELL + 'arbiter|w_address[3]',
                                           findings.TABLE.SYS, findings.MACHINE],
            'a copy outside the SDC bundle': [w + 'base_lo[16]~_Duplicate', w + 'base_machine[16]',
                                              findings.TABLE.SYS, findings.MACHINE],
        }
        for label, row in unreviewed.items():
            with self.subTest(label), self.assertRaisesRegex(findings.mf.BuildError, 'matches 0 bases'):
                groups(base + [row + ['Asynchronous transfer', '']])
        for line in table.WINDOW_BASE_SDC:
            with self.subTest(line), self.assertRaisesRegex(
                    findings.mf.BuildError, 'window-base constraint not in the compiled SDC'):
                findings.mf.review(findings.report({'CDC-50001': (findings.CDC, base)}), sdc.replace(line + '\n', ''), table.BASES)


if __name__ == '__main__':
    unittest.main()
