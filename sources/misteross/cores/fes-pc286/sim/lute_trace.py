#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Measure Ultima VI lute windows from a complete digital speaker CSV.

Use guest_tick for CPU clocks and fabric_clock for acquisition ticks at
--clock-hz. Leave the entire guest_tick column empty if only the acquisition
clock is available. Record every PIT2 write, port 61h read/write and speaker edge.
Missing speaker instrumentation is indistinguishable from silence. Compare
only traces with the same keys in the same order. Deltas are test minus
reference. An empty note list returns 1, invalid or partial input returns 2.
"""

import argparse
from collections import Counter
import csv
import hashlib
import json
from math import ceil, exp, isfinite, log2, pi, sqrt
import struct
import wave
from statistics import median

CLOCK_HZ = 100_000_000
AUDIO_HZ = 12_000
PAIRS = 2001


def duty_samples(edges, hz, start, end, rate):
    """Integrate edge times in each sample rather than subsampling the carrier."""
    if hz < rate:
        raise ValueError('acquisition clock slower than sample rate')
    # In units of 1/(hz * rate) seconds an acquisition tick spans
    # 'rate' units and every audio sample spans exactly 'hz' units.
    # Rounding endpoints to acquisition ticks biases comparisons
    # between instruments with different sample rates.
    now = start * rate
    level = i = 0
    for _ in range((end - start) * rate // hz):
        stop = now + hz
        high = 0
        while i < len(edges) and edges[i][0] * rate <= stop:
            tick, value = edges[i]
            clock = tick * rate
            high += (clock - now) * level
            now, level = clock, value
            i += 1
        yield (high + (stop - now) * level) / hz
        now = stop


def render(path, report, edges):
    """48 kHz listening copy. Preserve the time between measured notes."""
    hz = report['clock_hz']
    start = report['notes'][0]['reload_fabric_clock']
    end = report['notes'][-1]['last_port_write_fabric_clock']
    selected = [(t, v) for t, v in edges if start <= t <= end]
    rate = 48_000
    if hz < rate or (end - start) * rate // hz > (2**32 - 37) // 2:
        raise ValueError('acquisition rate or duration outside the WAV range')
    dc_decay = exp(-2 * pi * 60 / rate)
    low_pass = 1 - exp(-2 * pi * 5000 / rate)
    dc = low = 0.0
    data = bytearray()
    with open(path, 'xb') as out, wave.open(out, 'wb') as audio:
        audio.setparams((1, 2, rate, 0, 'NONE', 'not compressed'))
        for duty in duty_samples(selected, hz, start, end, rate):
            dc = dc_decay * dc + (1 - dc_decay) * duty
            low += low_pass * (duty - dc - low)
            data += struct.pack('<h', round(25_000 * low))
            if len(data) == 8192:
                audio.writeframesraw(data)
                data.clear()
        audio.writeframes(data)


def pitch(edges, hz):
    """Integrate logic levels, then find the first strong autocorrelation peak."""
    if len(edges) < 2 or (edges[-1][0] - edges[0][0]) * 25 < hz:
        return None
    return sample_pitch(list(duty_samples(edges, hz, edges[0][0], edges[-1][0], AUDIO_HZ)))


def sample_pitch(data):
    """Estimate the audible pitch from at least 40 ms sampled at AUDIO_HZ."""
    # Smooth the residual PIT carrier. Search 160–1500 Hz and interpolate
    # around a local peak to avoid quantising pitch to whole sample lags.
    wave = [sum(data[i:i+5]) / 5 for i in range(len(data) - 4)]
    mean = sum(wave) / len(wave)
    wave = [x - mean for x in wave]
    lo, hi = AUDIO_HZ // 1500, AUDIO_HZ // 160
    scores = {}
    for lag in range(lo - 1, hi + 2):
        a, b = wave[:-lag], wave[lag:]
        norm = sqrt(sum(x*x for x in a) * sum(y*y for y in b))
        scores[lag] = sum(x*y for x, y in zip(a, b)) / norm if norm else 0
    peaks = [i for i in range(lo, hi + 1) if scores[i-1] < scores[i] >= scores[i+1]]
    best = max((scores[i] for i in peaks), default=0)
    if best <= 0.45:
        return None
    i = next(i for i in peaks if scores[i] >= 0.8 * best)
    left, top, right = scores[i-1], scores[i], scores[i+1]
    return AUDIO_HZ / (i + 0.5 * (left - right) / (left - 2*top + right))


def compare_recording(test, path, windows):
    """Compare selected notes to PCM audio. Only the digital trace has bus data."""
    comparisons = []
    with wave.open(str(path), 'rb') as audio:
        rate, channels = audio.getframerate(), audio.getnchannels()
        if audio.getsampwidth() != 2 or channels not in (1, 2) or rate < AUDIO_HZ:
            raise ValueError('expected mono or stereo 16-bit PCM WAV at 12 kHz or higher')
        for window in windows:
            try:
                note, begin, end = window.split(':')
                note, begin, end = int(note), float(begin), float(end)
            except ValueError as error:
                raise ValueError('expected NOTE:START:END with times in seconds') from error
            if not 1 <= note <= len(test['notes']):
                raise ValueError(f'no trace note {note} (numbering starts at 1)')
            if not (isfinite(begin) and isfinite(end) and 0 <= begin < end <= audio.getnframes() / rate):
                raise ValueError(f'window outside recording: {window}')
            start, stop = round(begin * rate), round(end * rate)
            count = stop - start
            if count * 25 < rate or count > rate:
                raise ValueError('select 40 ms to 1 s of a single steady note')
            audio.setpos(start)
            raw = audio.readframes(count)
            if len(raw) != count * channels * 2:
                raise ValueError('truncated WAV window')
            # Integrate each input frame over its share of a 12 kHz sample.
            # The common clock also handles 44.1 kHz without rounding drift.
            frames = struct.iter_unpack('<h' if channels == 1 else '<hh', raw)
            levels = [(i * AUDIO_HZ, sum(frame) / channels) for i, frame in enumerate(frames)]
            data = list(duty_samples(levels, rate * AUDIO_HZ, 0, count * AUDIO_HZ, AUDIO_HZ))
            reference = sample_pitch(data)
            measured = test['notes'][note - 1]['speaker_pitch_hz']
            if reference is None or measured is None:
                raise ValueError(f'could not resolve both speaker pitches for {window}')
            comparisons.append({
                'trace_note': note, 'start_s': start / rate, 'end_s': stop / rate,
                'recording_hz': reference, 'trace_hz': measured,
                'delta_hz': measured - reference, 'delta_cents': 1200 * log2(measured / reference),
            })
    return {'sample_rate_hz': rate, 'channels': channels, 'comparisons': comparisons}


def events(stream):
    rows = csv.reader(stream, strict=True)
    if next(rows, []) != ['guest_tick', 'fabric_clock', 'event', 'value']:
        raise ValueError('wrong speaker CSV header')
    guest = clock = 0
    has_guest = previous = None
    for row in rows:
        try:
            t, c, event, v = row
            if has_guest is None:
                has_guest = bool(t)
            if has_guest != bool(t):
                raise ValueError('partial guest clock column')
            t, c, v = int(t) if has_guest else None, int(c), int(v)
            if (has_guest and t < guest) or c < clock:
                raise ValueError('clocks moved backwards')
            if event not in ('pit42_write', 'pit43_write', 'port61_read', 'port61_write', 'speaker'):
                raise ValueError('unknown event')
            if not 0 <= v <= (1 if event == 'speaker' else 255):
                raise ValueError('invalid level or byte')
            if event == 'speaker':
                if v == previous:
                    raise ValueError('repeated speaker level')
                previous = v
            guest, clock = t, c
        except ValueError as error:
            raise ValueError(f'line {rows.line_num}: {error}') from error
        yield event, v, t, c


def intervals(reads, writes, index):
    """Report the 2,000 passes, excluding the separate disable pair."""
    if writes[0][index] is None:
        return dict.fromkeys(('read_to_write', 'modal_write', 'median_write', 'mean_write', 'p95_write'))
    delays = [w[index] - r[index] for r, w in zip(reads[:-1], writes[:-1])]
    periods = [b[index] - a[index] for a, b in zip(writes, writes[1:-1])]
    return {
        'read_to_write': median(delays),
        'modal_write': Counter(periods).most_common(1)[0][0],
        'median_write': median(periods),
        'mean_write': sum(periods) / len(periods),
        'p95_write': sorted(periods)[ceil(0.95 * len(periods)) - 1],
    }


def measure(start, reads, writes, edges, hz):
    gate = []
    level = 0
    for _, clock, value in writes:
        if ((value >> 1) & 1) != level:
            level ^= 1
            gate.append((clock, level))
    if writes[-1][2] & 3:
        raise ValueError(f'no final speaker disable after reload at {start}')
    if edges and edges[-1][1]:
        raise ValueError(f'missing final speaker falling edge after reload at {start}')
    if not gate:
        raise ValueError(f'no gate modulation after reload at {start}')

    rises = [clock for clock, value in edges if value]
    # The PIT2 divisor is 60. Ignore periods spanning closed gate intervals.
    periods = [b-a for a, b in zip(rises, rises[1:]) if 48*hz <= (b-a)*1_000_000 <= 55*hz]
    # Include the final disable in the gate identity. The upper bits
    # include PIT and refresh state and can vary with sampling phase.
    signature = hashlib.sha256(bytes(value & 3 for _, _, value in writes)).hexdigest()
    stats = {}
    for index, units in enumerate(('guest_clocks', 'fabric_clocks')):
        for label, value in intervals(reads, writes, index).items():
            stats[f'{label}_{units}'] = value
            if index == 1:
                stats[f'{label}_us'] = value * 1_000_000 / hz
    # Separate the high and low paths and the two transitions.
    paths = {}
    if writes[0][0] is not None:
        for a, b in zip(writes, writes[1:-1]):
            paths.setdefault(f'{a[2] & 3}->{b[2] & 3}', Counter())[b[0] - a[0]] += 1
    return {
        **stats, 'port61_gate_sha256': signature,
        'pass_guest_clocks': {k: v.most_common(1)[0][0] for k, v in paths.items()},
        'reload_fabric_clock': start, 'last_port_write_fabric_clock': writes[-1][1],
        'note_length_ms': (writes[-1][1] - writes[0][1]) * 1000 / hz,
        'port61_read_write_pairs': len(reads), 'speaker_edges': len(edges),
        'carrier_hz': hz / median(periods) if periods else None,
        'port_gate_pitch_hz': pitch(gate, hz), 'speaker_pitch_hz': pitch(edges, hz),
    }


def analyse(stream, hz=CLOCK_HZ, speaker=None):
    if hz < 40_000:
        raise ValueError('acquisition clock too slow for PIT2')
    notes = []
    low = start = None
    for event, value, tick, clock in events(stream):
        if speaker is not None and event == 'speaker':
            speaker.append((clock, value))
        if start is not None:
            # Include a speaker transition sampled on the final OUT edge.
            if len(writes) == PAIRS and (clock > last or event != 'speaker'):
                notes.append(measure(start, reads, writes, edges, hz))
                start = None
            elif (clock - last) * 250 > hz or event == 'pit42_write':
                # A continuous beep (e.g. at_video.S) also programs 60,
                # but holds the gate high instead of running the port loop.
                if len(reads) == len(writes) == 1 and (writes[0][2] & 3) == 3:
                    start = None
                else:
                    raise ValueError(f'interrupted lute window at {start} after {len(writes)} pairs')
        if event == 'pit42_write':
            # Consecutive low/high divisor bytes, including the silent BIOS
            # control where PIT2 mode 3 was never selected.
            if low is not None and value == 0 and (clock - low) * 10_000 <= hz:
                start = last = clock
                reads, writes, edges = [], [], []
            low = clock if value == 60 else None
        elif event == 'pit43_write' and value >> 6 == 2:
            if start is not None:
                raise ValueError(f'PIT2 reprogrammed during window at {start}')
            low = None
        elif start is not None and event == 'speaker':
            edges.append((clock, value))
        elif start is not None and event.startswith('port61_'):
            expect_read = len(reads) == len(writes)
            if (event == 'port61_read') != expect_read or clock <= last:
                raise ValueError(f'bad port 61h sequence at {clock}')
            (reads if expect_read else writes).append((tick, clock, value))
            last = clock
    if start is not None:
        if len(writes) != PAIRS:
            raise ValueError(f'truncated lute window at {start} after {len(writes)} pairs')
        notes.append(measure(start, reads, writes, edges, hz))
    return {'clock_hz': hz, 'notes': notes}


def check_probe(result, probe):
    """Check all gate bits against the DOS probe, independently of timing."""
    if probe == 'warm286':
        square = bytes(3 if remaining & 16 else 0 for remaining in range(2000, 0, -1))
        expected = [square] * 3
    elif probe == 'lute286':
        # Phase advances before the comparison, threshold after it.
        expected = [bytes(3 if ((i + 1) * step & 0xffff) > ((20000 - 20 * i) & 0xffff) else 0
                          for i in range(2000)) for step in (2620, 1558)] * 2
    else:
        raise ValueError(f'unknown probe {probe}')
    if len(result['notes']) != len(expected):
        raise ValueError(f'{probe} requires {len(expected)} notes')
    for i, (note, gates) in enumerate(zip(result['notes'], expected), start=1):
        # The last read/write pair turns the speaker off.
        if note['port61_gate_sha256'] != hashlib.sha256(gates + bytes([0])).hexdigest():
            raise ValueError(f'{probe} note {i}: different port 61h gate sequence')


def compare(test, reference):
    if len(test['notes']) != len(reference['notes']):
        raise ValueError('different note counts, cannot compare in order')
    for i, (a, b) in enumerate(zip(test['notes'], reference['notes']), start=1):
        if a['port61_gate_sha256'] != b['port61_gate_sha256']:
            raise ValueError(f'note {i}: different port 61h gate sequence')
    fields = ('speaker_pitch_hz', 'port_gate_pitch_hz', 'carrier_hz',
              'read_to_write_us', 'read_to_write_guest_clocks',
              'modal_write_us', 'modal_write_guest_clocks',
              'median_write_us', 'median_write_guest_clocks',
              'mean_write_us', 'mean_write_guest_clocks',
              'p95_write_us', 'p95_write_guest_clocks')
    return [{k: a[k] - b[k] if a[k] is not None and b[k] is not None else None for k in fields}
            for a, b in zip(test['notes'], reference['notes'])]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('trace')
    parser.add_argument('--clock-hz', type=int, default=CLOCK_HZ)
    parser.add_argument('--wav', help='save a new 48 kHz WAV from the measured speaker signal')
    parser.add_argument('--probe', choices=('warm286', 'lute286'),
                        help='check the number, order and port 61h gate values of the DOS probe')
    parser.add_argument('--reference')
    parser.add_argument('--reference-hz', type=int)
    parser.add_argument('--reference-wav', help='recording for a pitch-only comparison')
    parser.add_argument('--window', action='append', metavar='NOTE:START:END',
                        help='1-based trace note and WAV start/end seconds, repeat for more notes')
    args = parser.parse_args()
    if bool(args.reference_wav) != bool(args.window):
        parser.error('use --reference-wav and --window together')
    if args.reference_hz is not None and not args.reference:
        parser.error('--reference-hz requires --reference')
    try:
        with open(args.trace, encoding='ascii', newline='') as stream:
            speaker = [] if args.wav else None
            result = analyse(stream, args.clock_hz, speaker)
        if args.probe:
            check_probe(result, args.probe)
            result['verified_probe'] = args.probe
        if args.reference:
            hz = CLOCK_HZ if args.reference_hz is None else args.reference_hz
            with open(args.reference, encoding='ascii', newline='') as stream:
                result['reference'] = analyse(stream, hz)
            result['deltas'] = compare(result, result['reference'])
        if args.reference_wav:
            result['audio_reference'] = compare_recording(result, args.reference_wav, args.window)
        if args.wav and result['notes']:
            render(args.wav, result, speaker)
    except (ValueError, csv.Error, OSError, EOFError, wave.Error) as error:
        parser.error(str(error))
    print(json.dumps(result, indent=2))
    return 0 if result['notes'] else 1


if __name__ == '__main__':
    raise SystemExit(main())
