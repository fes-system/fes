#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Measure Ultima VI lute windows from a complete digital speaker CSV.

Use guest_tick for CPU clocks and fabric_clock for acquisition ticks at
--clock-hz. Record every PIT2 write, port 61h read/write and speaker edge.
Missing speaker instrumentation is indistinguishable from silence. Compare
only traces with the same keys in the same order. Deltas are test minus
reference. An empty note list returns 1, invalid or partial input returns 2.
"""

import argparse
from collections import Counter
import csv
import json
from math import sqrt
from statistics import median

CLOCK_HZ = 100_000_000
AUDIO_HZ = 12_000
PAIRS = 2001


def pitch(edges, hz):
    """Integrate logic levels, then find the first strong autocorrelation peak."""
    if len(edges) < 2 or (edges[-1][0] - edges[0][0]) * 25 < hz:
        return None
    start = now = edges[0][0]
    level = i = 0
    data = []
    for n in range(1, (edges[-1][0] - start) * AUDIO_HZ // hz + 1):
        end = start + n * hz // AUDIO_HZ
        high, origin = 0, now
        while i < len(edges) and edges[i][0] <= end:
            clock, value = edges[i]
            high += (clock - now) * level
            now, level = clock, value
            i += 1
        data.append((high + (end - now) * level) / (end - origin))
        now = end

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


def events(stream):
    rows = csv.reader(stream, strict=True)
    if next(rows, []) != ['guest_tick', 'fabric_clock', 'event', 'value']:
        raise ValueError('wrong speaker CSV header')
    guest = clock = 0
    previous = None
    for row in rows:
        try:
            t, c, event, v = row
            t, c, v = int(t), int(c), int(v)
            if t < guest or c < clock:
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
    # Independent modes, since one guest interval can span two acquisition counts.
    read, write = [], []
    for index in (0, 1):
        read.append(median(w[index] - r[index] for r, w in zip(reads, writes)))
        periods_seen = Counter(b[index] - a[index] for a, b in zip(writes, writes[1:-1]))
        write.append(periods_seen.most_common(1)[0][0])
    # The low path jumps over the high path. Separate both steady states
    # and transitions, leaving out the final speaker-disable instruction.
    paths = {}
    for a, b in zip(writes, writes[1:-1]):
        paths.setdefault(f'{a[2] & 3}->{b[2] & 3}', Counter())[b[0] - a[0]] += 1
    return {
        'pass_guest_clocks': {k: v.most_common(1)[0][0] for k, v in paths.items()},
        'reload_fabric_clock': start, 'last_port_write_fabric_clock': writes[-1][1],
        'note_length_ms': (writes[-1][1] - writes[0][1]) * 1000 / hz,
        'port61_read_write_pairs': len(reads), 'speaker_edges': len(edges),
        'carrier_hz': hz / median(periods) if periods else None,
        'port_gate_pitch_hz': pitch(gate, hz), 'speaker_pitch_hz': pitch(edges, hz),
        'read_to_write_guest_clocks': read[0], 'read_to_write_fabric_clocks': read[1],
        'read_to_write_us': read[1] * 1_000_000 / hz,
        'modal_write_guest_clocks': write[0], 'modal_write_fabric_clocks': write[1],
        'modal_write_us': write[1] * 1_000_000 / hz,
    }


def analyse(stream, hz=CLOCK_HZ):
    if hz < 40_000:
        raise ValueError('acquisition clock too slow for PIT2')
    notes = []
    low = start = None
    for event, value, tick, clock in events(stream):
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


def compare(test, reference):
    if len(test['notes']) != len(reference['notes']):
        raise ValueError('different note counts, cannot compare in order')
    fields = ('speaker_pitch_hz', 'port_gate_pitch_hz', 'carrier_hz', 'read_to_write_us',
              'modal_write_us', 'read_to_write_guest_clocks', 'modal_write_guest_clocks')
    return [{k: a[k] - b[k] if a[k] is not None and b[k] is not None else None for k in fields}
            for a, b in zip(test['notes'], reference['notes'])]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('trace')
    parser.add_argument('--clock-hz', type=int, default=CLOCK_HZ)
    parser.add_argument('--reference')
    parser.add_argument('--reference-hz', type=int)
    args = parser.parse_args()
    if args.reference_hz is not None and not args.reference:
        parser.error('--reference-hz requires --reference')
    try:
        with open(args.trace, encoding='ascii', newline='') as stream:
            result = analyse(stream, args.clock_hz)
        if args.reference:
            hz = CLOCK_HZ if args.reference_hz is None else args.reference_hz
            with open(args.reference, encoding='ascii', newline='') as stream:
                result['reference'] = analyse(stream, hz)
            result['deltas'] = compare(result, result['reference'])
    except (ValueError, csv.Error, OSError) as error:
        parser.error(str(error))
    print(json.dumps(result, indent=2))
    return 0 if result['notes'] else 1


if __name__ == '__main__':
    raise SystemExit(main())
