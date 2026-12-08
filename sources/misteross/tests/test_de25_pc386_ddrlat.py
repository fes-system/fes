"""The DE25 pc386 --diagnostic ddrlat switch: off, the build stages what it staged; on, only the CPU changes."""
from pathlib import Path
from unittest import mock
import importlib.util
import struct
import sys
import unittest
import zlib

ROOT = Path(__file__).resolve().parents[1]
REPOSITORY = ROOT.parents[1]
sys.path.insert(0, str(ROOT))
from boards.de25nano.producers import build_pc386_package as producer  # noqa: E402


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def captured(spec):
    return {path: (REPOSITORY / path).read_bytes() for path in spec.SOURCES}


class Switch(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.standard = producer.MACHINE.spec(ROOT)
        cls.diagnostic = producer.Diagnostic('ddrlat', ROOT).spec(ROOT)

    def test_the_standard_build_names_nothing_of_the_probe(self):
        spec = self.standard
        self.assertEqual(tuple(spec.MODELS), ('486sx', '486dx'))
        self.assertFalse([path for path in spec.SOURCES if 'ddrlat' in path])
        self.assertFalse(hasattr(spec, 'DIAGNOSTIC'))
        self.assertNotIn('diagnostic', spec.record_parameters(ROOT, '486sx'))
        for model in spec.MODELS:
            files, _, derived = spec.elaboration(captured(spec), model)
            self.assertFalse([name for name in (*files, *derived) if 'ddrlat' in name])
            self.assertNotIn(b'ddrlat', files['pc386_system.sv'])

    def test_the_diagnostic_changes_the_cpu_and_nothing_else(self):
        standard, diagnostic = self.standard, self.diagnostic
        self.assertEqual(tuple(diagnostic.MODELS), ('486sx',))
        self.assertEqual(diagnostic.SOURCES - standard.SOURCES,
                         {'sources/misteross/boards/de25nano/pc386/ddrlat.py',
                          'sources/misteross/cores/fes-pc386/rtl/pc386_ddrlat_cpu.sv'})
        self.assertFalse(standard.SOURCES - diagnostic.SOURCES)
        before, cpu, _ = standard.elaboration(captured(standard), '486sx')
        after, probe_cpu, derived = diagnostic.elaboration(captured(diagnostic), '486sx')
        self.assertIsNone(cpu)
        self.assertIsNone(probe_cpu)
        self.assertEqual(set(after) - set(before), {'pc386_ddrlat_cpu.sv'})
        self.assertEqual({name for name in before if before[name] != after[name]}, {'pc386_system.sv'})
        self.assertEqual(after['pc386_system.sv'],
                         before['pc386_system.sv'].replace(b'    fes_i386_cpu #(', b'    pc386_ddrlat_cpu #('))
        self.assertEqual(after['pc386_system.sv'].count(b'pc386_ddrlat_cpu'), 1)
        self.assertEqual(derived['pc386_system_ddrlat_cpu']['changes'][0]['count'], 1)
        self.assertEqual(standard.machine_parameters('486sx'), diagnostic.machine_parameters('486sx'))
        record = diagnostic.record_parameters(ROOT, '486sx')
        self.assertEqual(record.pop('diagnostic'), 'ddrlat')
        self.assertEqual(record, standard.record_parameters(ROOT, '486sx'))
        with self.assertRaises(ValueError):
            diagnostic.elaboration(captured(diagnostic), '486dx')

    def test_the_probe_has_the_cpu_port_list(self):
        def ports(path, module):
            text = (ROOT / path).read_text().split('module ' + module + ' ', 1)[1].split('\n);\n', 1)[0]
            text = text.split('\n) (\n', 1)[1]
            return [' '.join(line.split('//')[0].replace(',', ' ').split())
                    for line in text.splitlines() if line.split('//')[0].strip()]
        self.assertEqual(ports('cores/fes-pc386/rtl/pc386_ddrlat_cpu.sv', 'pc386_ddrlat_cpu'),
                         ports('cores/fes-common/rtl/i386/fes_i386_cpu.sv', 'fes_i386_cpu'))

    def test_main_selects_the_machine(self):
        with mock.patch.object(producer.Machine, 'main', autospec=True) as main:
            producer.main(['--model', '486sx', '--compile-only'])
            self.assertIs(main.call_args.args[0], producer.MACHINE)
            self.assertEqual(main.call_args.args[2], ['--model', '486sx', '--compile-only'])
            producer.main(['--model', '486sx', '--diagnostic', 'ddrlat', '--compile-only'])
            self.assertIsInstance(main.call_args.args[0], producer.Diagnostic)
            self.assertEqual(main.call_args.args[2], ['--model', '486sx', '--compile-only'])
            producer.main(['--diagnostic=ddrlat'])
            self.assertEqual(main.call_args.args[2], [])
        machine = producer.Diagnostic('ddrlat', ROOT)
        self.assertEqual(tuple(machine.descriptions), ('486sx',))
        self.assertEqual((machine.recipe, machine.core_id), (producer.RECIPE, 'fes.pc386'))


class Decoder(unittest.TestCase):
    def test_a_record_round_trips_and_a_damaged_one_is_refused(self):
        decode = load(REPOSITORY / 'scripts/de25_ddrlat_decode.py', 'de25_ddrlat_decode_test')
        record = bytearray(decode.RECORD_BYTES)
        decode.HEADER.pack_into(record, 0, decode.MAGIC, 1, 16, 6, 256, 7, 1, 4, 1, 1000, 300, 256, 39, 47000,
                                3, 12, 0, 0, 0, 2160, 5, 0x100000, 0x1000000, 0)
        decode.STATS.pack_into(record, decode.STATS_AT, 3, 21, 300, 343)
        struct.pack_into('<I', record, 512 + 4 * 21, 2)
        struct.pack_into('<I', record, 512 + 4 * 255, 1)
        struct.pack_into('<I', record, len(record) - 4, zlib.crc32(bytes(record[:-4])))
        (found,) = decode.scan(bytes(512) + bytes(record) + bytes(512))
        self.assertEqual((found['window'], found['phase'], found['beats_per_read']), (7, 1, 4))
        first = decode.summary(found)['histograms']['first']
        self.assertEqual((first['count'], first['min'], first['max'], first['overflow']), (3, 21, 300, 1))
        self.assertEqual(first['percentiles'], {'50': 21, '90': 255, '99': 255, '99.9': 255})
        self.assertAlmostEqual(decode.summary(found)['clock_hz'], 9.4e9 / 78)
        self.assertAlmostEqual(first['min_ns'], 21 * 78 / 9.4)
        record[600] ^= 1
        self.assertEqual(list(decode.scan(bytes(record))), [])


if __name__ == '__main__':
    unittest.main()
