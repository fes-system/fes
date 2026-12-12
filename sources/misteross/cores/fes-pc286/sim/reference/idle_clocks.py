#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Inspect the raw address samples around extra idle clocks in a strict replay.

Initial code bytes include speculative reads after HLT. These statistics
describe correlations in the capture set. They do not predict CPU timing.
"""
import argparse
from collections import Counter, defaultdict
import gzip
from pathlib import Path
import re
import struct

from extract import SOURCES, SWEEP_FILES, checked, chunks


def address_break(samples):
    """First non-code Ts losing the address lead after a fetch or write.

    Use only the address, phase and status pins. An operand read can
    independently end the lead, so stop at the first discontinuity even
    when it follows a read. No emulator results enter this classifier.
    """
    if [s[8] for s in samples[:8]] != [1, 2] * 4 or any(s[7] != 13 for s in samples[:8:2]):
        raise ValueError('unexpected prefetch sequence')
    if samples[1][1] != samples[2][1]:
        return None  # The second address first appeared on Ts.
    previous = 13
    for i, sample in enumerate(samples):
        if sample[8] != 1:
            continue
        if sample[7] != 13 and sample[1] != samples[i-1][1]:
            if previous in (13, 6, 10) and samples[i-1][1] == 0xffffff:
                return i
            return None
        previous = sample[7]
    return None


def predict(directory, table):
    """Select the pinned raw records by hash, ignoring the table's projected cycles."""
    wanted = set()
    opcodes = set()
    with table.open() as stream:
        for line in stream:
            if line.startswith('#'):
                continue
            opcode, _, digest, _ = line.split(maxsplit=3)
            if digest in wanted:
                raise ValueError('duplicate test hash')
            wanted.add(digest)
            opcodes.add(opcode.upper())
    count = len(wanted)
    if count not in (82063, 17510, 35000, 29091):
        raise ValueError('expected a complete sweep, MOV or port table')
    revoked = set(checked(directory / 'revocation_list.txt').decode('ascii').splitlines())
    predicted = {}
    unusual = []
    port_b = set()
    for name in SOURCES:
        if not name.endswith('.MOO.gz') or name[:2] not in opcodes:
            continue
        for tag, record in chunks(gzip.decompress(checked(directory / name))):
            if tag != b'TEST':
                continue
            fields = dict(chunks(record[4:]))
            digest = fields[b'HASH'].hex()
            if digest not in wanted or digest in revoked or b'EXCP' in fields:
                continue
            wanted.remove(digest)
            samples = list(struct.iter_unpack('<BIBBBBHBBBB', fields[b'CYCL'][4:]))
            # Keep raw command strobes and HALT addresses independent
            # of the lead test. Flag suspected data errors, never drop them.
            for i, sample in enumerate(samples):
                if sample[8] != 1:
                    continue
                address, status = sample[1], sample[7]
                if status in (9, 10):
                    if address == 0x61:
                        port_b.add(digest)
                    command = 4 if status == 9 else 1
                    if samples[i+1][4] != command:
                        unusual.append(f'{digest} T={i+1} I/O command {samples[i+1][4]}, expected {command}')
                if status == 4 and address != 2:
                    unusual.append(f'{digest} T={i} HALT address {address:06X}h')
            edge = address_break(samples)
            if edge is not None:
                predicted[digest] = edge
    if wanted:
        raise ValueError(f'{len(wanted)} hashes missing from pinned non-exception captures')
    return count, predicted, unusual, port_b


def mismatches(log, expected=82063):
    extra, other = {}, {}
    pattern = r'opcode [0-9a-f]+ ([0-9a-f]{40}) \(case \d+\) T=(\d+): (.+)'
    for line in log.splitlines():
        if line.startswith('opcode '):
            match = re.fullmatch(pattern, line)
            if not match or match[1] in extra or match[1] in other:
                raise ValueError(f'not a unique cycle mismatch: {line}')
            if match[3] == 'one extra Ti before Ts, remainder matched':
                extra[match[1]] = int(match[2])
            else:
                other[match[1]] = line
    counts = re.findall(r'(\d+)/(\d+) silicon captures match, (\d+) differences', log)
    failed = len(extra) + len(other)
    if counts != [(str(expected - failed), str(expected), str(failed))]:
        raise ValueError('expected one complete replay')
    return extra, other


def inspect(directory, extra):
    revoked = set(checked(directory / 'revocation_list.txt').decode('ascii').splitlines())
    groups = defaultdict(Counter)
    padding = Counter()
    seen = set()
    for name in SWEEP_FILES:
        for tag, record in chunks(gzip.decompress(checked(directory / name))):
            if tag != b'TEST':
                continue
            fields = dict(chunks(record[4:]))
            digest = fields[b'HASH'].hex()
            if digest in revoked or b'EXCP' in fields:
                continue
            port_zero = fields[b'BYTS'][4:] == b'\xe4\x00\xf4'
            if not port_zero and digest not in extra:
                continue
            # Raw samples include the *unlatched* bus on Tc and Ti.
            samples = list(struct.iter_unpack('<BIBBBBHBBBB', fields[b'CYCL'][4:]))
            if port_zero:
                if [s[8] for s in samples[:8]] != [1, 2] * 4 or any(s[7] != 13 for s in samples[:8:2]):
                    raise ValueError('unexpected prefetch sequence')
                ts = next(i for i, s in enumerate(samples) if s[8] == 1 and s[7] == 9)
                padding[samples[7][6].bit_count(), ts] += 1
            if digest not in extra:
                continue
            i = extra[digest]
            if samples[i][8] != 1 or i < 2:
                raise ValueError('mismatch does not name a Ts')
            # Count transitions at the last Tc and the first divergent
            # Ts separately. A released address can sample as FFFFFFh.
            start = i - 1
            while start and samples[start][8] == 0:
                start -= 1
            if start == 0 or samples[start][8] != 2 or samples[start-1][8] != 1:
                raise ValueError('missing preceding transfer')
            for edge, k in (('Tc', start), ('Ts', i)):
                changed = (samples[k][1] ^ samples[k-1][1]).bit_count()
                groups[samples[i][7], edge][changed] += 1
            seen.add(digest)
    if seen != set(extra):
        raise ValueError('replay digest missing from pinned captures')
    return groups, padding


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('captures', type=Path)
    parser.add_argument('log', type=Path, nargs='?', help='combined stdout and stderr of one replay')
    parser.add_argument('--table', type=Path, help='predict from raw pins for a full capture table')
    args = parser.parse_args()
    if args.table:
        count, predicted, unusual, port_b = predict(args.captures, args.table)
        if not args.log:
            for digest, edge in sorted(predicted.items()):
                print(digest, edge)
            return
        actual, other = mismatches(args.log.read_text(), count)
        hits = len(predicted.items() & actual.items())
        print(f'{count} captures, {len(actual)} one-clock and {len(other)} other differences, '
              f'{len(predicted)} pin predictions, {hits} matching hashes and clocks')
        failed = set(actual) | set(other)
        print(f'{len(port_b)} port 61h records, {len(port_b & failed)} strict differences')
        for line in unusual:
            print('raw', line)
        for line in other.values():
            print(line)
        if other or actual != predicted:
            raise SystemExit('pin pattern does not account for the entire replay')
        return
    if not args.log:
        parser.error('supply a sweep log or --table')
    extra, other = mismatches(args.log.read_text())
    if other:
        raise ValueError('expected only extra idle differences')
    groups, padding = inspect(args.captures, extra)
    print('First differing status, edge, rows, address sample changes (bits:rows)')
    for (status, edge), counts in sorted(groups.items()):
        print(f'{status:x} {edge} {sum(counts.values())}', ' '.join(f'{k}:{v}' for k, v in sorted(counts.items())))
    print('IN AL,00h by number of set bits in the last prefetched word after HLT')
    print('bits   T8   T9')
    for bits in sorted({b for b, _ in padding}):
        print(f'{bits:4} {padding[bits, 8]:4} {padding[bits, 9]:4}')


if __name__ == '__main__':
    main()
