# SPDX-License-Identifier: MIT

import io
import math
import struct
from pathlib import Path
from tempfile import TemporaryDirectory
import wave
import unittest

import lute_trace as lute


HEADER = 'guest_tick,fabric_clock,event,value\n'


def sample(hz=lute.CLOCK_HZ, *, silent=False):
    """A 500 Hz gate driving a 20 kHz square carrier for 2,000 passes."""
    rows = []

    def emit(tick, event, value):
        rows.append(f'{tick},{tick * hz // 12_000_000},{event},{value}\n')

    emit(0, 'pit42_write', 60)
    emit(15, 'pit42_write', 0)
    value = 0
    for i in range(2001):
        tick = 600 * (i + 1)
        emit(tick - 15, 'port61_read', value)
        value = 3 if i % 40 < 20 and i < 2000 else 0
        emit(tick, 'port61_write', value)
        if value and not silent:
            emit(tick, 'speaker', 1)
            emit(tick + 300, 'speaker', 0)
    return rows


class TestTrace(unittest.TestCase):
    def analyse(self, rows, hz=lute.CLOCK_HZ):
        return lute.analyse(io.StringIO(HEADER + ''.join(rows)), hz)

    def test_dos_probes(self):
        # Gate signatures from an independent in-game capture and the
        # original WARM286 binary. No machine clock counts enter the hash.
        six = {'port61_gate_sha256': '6c150f393e46f1954a815e0f98b04de43ddb5b0e85980d1fe734b35bd3171d9f'}
        one = {'port61_gate_sha256': '1ce87550ec8f54a210c8dc588d18e44873d0be238c9183c5c393a5d9dae4d274'}
        square = {'port61_gate_sha256': 'bd1ebe1a20259d164a80aa9482ac027d7c7075e1acb163036007bd88ded66caf'}
        lute.check_probe({'notes': [six, one] * 2}, 'lute286')
        lute.check_probe({'notes': [square] * 3}, 'warm286')
        with self.assertRaisesRegex(ValueError, 'note 3'):
            lute.check_probe({'notes': [six, one, one, six]}, 'lute286')
        with self.assertRaisesRegex(ValueError, 'requires 4 notes'):
            lute.check_probe({'notes': [six, one]}, 'lute286')
        with self.assertRaisesRegex(ValueError, 'note 2'):
            lute.check_probe({'notes': [square, six, square]}, 'warm286')

    def test_speaker_and_timing(self):
        rows = sample() + ['1300000,10833333,port61_read,0\n', '1300015,10833458,port61_write,0\n']
        note, = self.analyse(rows)['notes']
        self.assertEqual(note['port61_read_write_pairs'], 2001)
        self.assertEqual(note['speaker_edges'], 2000)
        self.assertEqual(note['carrier_hz'], 20000)
        self.assertAlmostEqual(note['port_gate_pitch_hz'], 500, delta=1)
        self.assertAlmostEqual(note['speaker_pitch_hz'], 500, delta=1)
        self.assertEqual(note['read_to_write_guest_clocks'], 15)
        self.assertEqual(note['read_to_write_fabric_clocks'], 125)
        self.assertEqual(note['read_to_write_us'], 1.25)
        self.assertEqual(note['modal_write_guest_clocks'], 600)
        self.assertEqual(note['modal_write_fabric_clocks'], 5000)
        self.assertEqual(note['modal_write_us'], 50)
        self.assertEqual(note['pass_guest_clocks'],
                         {'0->0': 600, '0->3': 600, '3->0': 600, '3->3': 600})

    def test_fractional_sample_boundaries(self):
        edges = [(1, 1), (3, 0), (4, 1)]
        samples = list(lute.duty_samples(edges, 5, 0, 5, 2))
        self.assertEqual(samples, [0.6, 0.6])
        doubled = [(2 * tick, value) for tick, value in edges]
        self.assertEqual(list(lute.duty_samples(doubled, 10, 0, 10, 2)), samples)

    def test_reference_clock(self):
        original = self.analyse(sample())
        reference = self.analyse(sample(12_000_000), 12_000_000)
        delta, = lute.compare(original, reference)
        for value in delta.values():
            self.assertAlmostEqual(value, 0, delta=0.1)
        with self.assertRaisesRegex(ValueError, 'different note counts'):
            lute.compare(original, self.analyse([]))

    def test_acquisition_clock_only(self):
        rows = sample()
        hardware = [',' + row.split(',', 1)[1] for row in rows]
        trace = self.analyse(hardware)
        note, = trace['notes']
        self.assertEqual(note['median_write_us'], 50)
        self.assertEqual(note['mean_write_us'], 50)
        self.assertEqual(note['p95_write_us'], 50)
        self.assertIsNone(note['median_write_guest_clocks'])
        self.assertFalse(note['pass_guest_clocks'])
        delta, = lute.compare(self.analyse(rows), trace)
        self.assertEqual(delta['read_to_write_us'], 0)
        self.assertIsNone(delta['read_to_write_guest_clocks'])
        self.assertIsNone(delta['mean_write_guest_clocks'])
        for bad in ([rows[0]] + hardware[1:], [hardware[0]] + rows[1:]):
            with self.assertRaisesRegex(ValueError, 'partial guest clock'):
                self.analyse(bad)

    def test_gate_identity(self):
        rows = sample(silent=True)
        reference = self.analyse(rows)
        rows[3] = rows[3].replace('write,3', 'write,51')
        lute.compare(self.analyse(rows), reference)  # PIT and refresh bits may differ.
        rows[3] = rows[3].replace('write,51', 'write,50')
        with self.assertRaisesRegex(ValueError, 'note 1: different port'):
            lute.compare(self.analyse(rows), reference)

    def test_port_jitter_and_disable(self):
        rows = sample(silent=True)
        # 1,999 intervals split into 899, 800 and 300 occurrences.
        ticks = 600
        for i in range(1, 2001):
            ticks += 600 if i < 900 else 612 if i < 1700 else 624 if i < 2000 else 12000
            for index in (2 + 2*i, 3 + 2*i):
                _, _, event, value = rows[index].split(',')
                t = ticks - (15 if event.endswith('_read') else 0)
                rows[index] = f'{t},{t * 100 // 12},{event},{value}'
        note, = self.analyse(rows)['notes']
        self.assertEqual(note['modal_write_guest_clocks'], 600)
        self.assertEqual(note['median_write_guest_clocks'], 612)
        self.assertEqual(note['p95_write_guest_clocks'], 624)
        self.assertAlmostEqual(note['mean_write_guest_clocks'], (899*600 + 800*612 + 300*624) / 1999)
        self.assertEqual(note['p95_write_us'], 52)

    def test_silent_gate(self):
        report = self.analyse(sample(silent=True))
        note, = report['notes']
        self.assertEqual(note['speaker_edges'], 0)
        self.assertIsNone(note['carrier_hz'])
        self.assertIsNone(note['speaker_pitch_hz'])
        self.assertAlmostEqual(note['port_gate_pitch_hz'], 500, delta=1)
        self.assertIsNone(lute.compare(report, report)[0]['speaker_pitch_hz'])

    def test_no_note(self):
        rows = ['1,10,pit42_write,59\n', '2,20,pit42_write,0\n', '3,30,port61_write,3\n']
        self.assertEqual(self.analyse(rows)['notes'], [])

    def test_constant_tone_with_same_reload(self):
        rows = ['0,0,pit42_write,60\n', '12,100,pit42_write,0\n',
                '24,200,port61_read,32\n', '39,325,port61_write,35\n',
                '39,325,speaker,1\n', '339,2825,speaker,0\n',
                '120024,1000200,port61_read,35\n', '120039,1000325,port61_write,32\n']
        self.assertEqual(self.analyse(rows)['notes'], [])

    def test_same_edge_disable(self):
        rows = sample(silent=True)
        rows.insert(-2, '1200000,10000000,speaker,1\n')
        with self.assertRaisesRegex(ValueError, 'missing final speaker'):
            self.analyse(rows)
        rows.append('1200600,10005000,speaker,0\n')
        note, = self.analyse(rows)['notes']
        self.assertEqual(note['speaker_edges'], 2)
        self.assertIsNone(note['speaker_pitch_hz'])

    def test_wav_preserves_spacing_and_uses_speaker_edges(self):
        for silent in (False, True):
            with self.subTest(silent=silent), TemporaryDirectory() as work:
                rows = sample(silent=silent)
                # Duplicate the input 250 ms later, with a quiet interval.
                for row in rows.copy():
                    tick, clock, event, value = row.split(',')
                    rows.append(f'{int(tick)+3000000},{int(clock)+25000000},{event},{value}')
                edges = []
                report = lute.analyse(io.StringIO(HEADER + ''.join(rows)), speaker=edges)
                output = Path(work) / 'test.wav'
                lute.render(output, report, edges)
                with wave.open(str(output), 'rb') as audio:
                    self.assertEqual(audio.getparams()[:3], (1, 2, 48000))
                    self.assertEqual(audio.getnframes(), 16802)
                    self.assertEqual(any(audio.readframes(4800)), not silent)
                    audio.setpos(9600)
                    self.assertFalse(any(audio.readframes(2300)))
                    self.assertEqual(any(audio.readframes(4890)), not silent)
                with self.assertRaises(FileExistsError):
                    lute.render(output, report, edges)

    def test_recorded_pitch(self):
        # A trace at 500 Hz and a separately generated 400 Hz recording.
        # Include a silent channel and leading silence at a non-integral
        # resampling ratio. The WAV contains no information about port B.
        with TemporaryDirectory() as work:
            path = Path(work) / 'reference.wav'
            rate = 44100
            with wave.open(str(path), 'wb') as audio:
                audio.setparams((2, 2, rate, 0, 'NONE', 'not compressed'))
                audio.writeframes(bytes(4 * (rate // 10)))
                audio.writeframes(b''.join(struct.pack('<hh', 0, round(9000 * math.sin(800 * math.pi * i / rate)))
                                           for i in range(rate // 10)))
            trace = self.analyse(sample())
            a = lute.compare_recording(trace, path, ['1:0.1:0.2'])
            self.assertEqual((a['sample_rate_hz'], a['channels']), (44100, 2))
            row, = a['comparisons']
            self.assertAlmostEqual(row['recording_hz'], 400, delta=0.5)
            self.assertAlmostEqual(row['delta_hz'], 100, delta=1)
            self.assertAlmostEqual(row['delta_cents'], 1200 * math.log2(1.25), delta=3)
            for bad in ['0:0:0.1', '2:0:0.1', '1:0:0.3', '1:0.1:0.11', '1:0:0.1',
                        '1:nan:0.2', '1:0.1:0', '1:-1:0.1', '1:0']:
                with self.subTest(bad=bad), self.assertRaises(ValueError):
                    lute.compare_recording(trace, path, [bad])
            with self.assertRaisesRegex(ValueError, 'both speaker pitches'):
                lute.compare_recording(self.analyse(sample(silent=True)), path, ['1:0.1:0.2'])

    def test_recorded_round_trip(self):
        with TemporaryDirectory() as work:
            edges = []
            trace = lute.analyse(io.StringIO(HEADER + ''.join(sample())), speaker=edges)
            path = Path(work) / 'speaker.wav'
            lute.render(path, trace, edges)
            result = lute.compare_recording(trace, path, ['1:0.01:0.09'])
            self.assertAlmostEqual(result['comparisons'][0]['delta_hz'], 0, delta=1)

    def test_bad_windows(self):
        rows = sample(silent=True)
        for error, bad in [
            ('truncated', rows[:-2]), ('truncated', rows[:-1]),
            ('bad port', rows[:2] + rows[3:]),
            ('interrupted', rows[:18] + ['900000,7500000,port61_read,0\n']),
            ('speaker disable', rows[:-1] + [rows[-1].replace('write,0', 'write,3')]),
        ]:
            with self.subTest(error=error), self.assertRaisesRegex(ValueError, error):
                self.analyse(bad)

    def test_bad_input(self):
        for row in ['1,1,speaker,2', '1,1,port61_read,256', '1,1,bogus,0',
                    '1,1,speaker', '1,1,speaker,1\n2,0,speaker,0']:
            with self.subTest(row=row), self.assertRaisesRegex(ValueError, 'line'):
                self.analyse([row])


if __name__ == '__main__':
    unittest.main()
