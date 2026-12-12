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

from extract import SOURCES, checked, chunks


def mismatches(log):
    extra = {}
    pattern = (r'opcode [0-9a-f]+ ([0-9a-f]{40}) \(case \d+\) T=(\d+): '
               r'one extra Ti before Ts, remainder matched')
    for line in log.splitlines():
        if line.startswith('opcode '):
            match = re.fullmatch(pattern, line)
            if not match or match[1] in extra:
                raise ValueError(f'not a unique one-clock mismatch: {line}')
            extra[match[1]] = int(match[2])
    count = re.search(r'(\d+)/(\d+) silicon captures match, (\d+) differences', log)
    if not count or int(count[2]) != 82063 or int(count[1]) + len(extra) != 82063 or int(count[3]) != len(extra):
        raise ValueError('expected one complete --sweep replay with only extra idle differences')
    return extra


def inspect(directory, extra):
    revoked = set(checked(directory / 'revocation_list.txt').decode('ascii').splitlines())
    groups = defaultdict(Counter)
    padding = Counter()
    seen = set()
    for name in SOURCES:
        if not name.endswith('.MOO.gz') or name[:2] in ('88', '89', '8A', '8B'):
            continue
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
    parser.add_argument('log', type=Path, help='combined stdout and stderr of one --sweep replay')
    args = parser.parse_args()
    groups, padding = inspect(args.captures, mismatches(args.log.read_text()))
    print('First differing status, edge, rows, address sample changes (bits:rows)')
    for (status, edge), counts in sorted(groups.items()):
        print(f'{status:x} {edge} {sum(counts.values())}', ' '.join(f'{k}:{v}' for k, v in sorted(counts.items())))
    print('IN AL,00h by number of set bits in the last prefetched word after HLT')
    print('bits   T8   T9')
    for bits in sorted({b for b, _ in padding}):
        print(f'{bits:4} {padding[bits, 8]:4} {padding[bits, 9]:4}')


if __name__ == '__main__':
    main()
