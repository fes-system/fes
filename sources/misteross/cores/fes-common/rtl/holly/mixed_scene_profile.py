"""Summarize the mixed scene's exact-kit Dreamcast frame-profile CSV."""

import argparse
import csv
import json
import statistics as stats
from collections import Counter, defaultdict

PHASES = ('floor', 'glass', 'mixed', 'foliage')
TICKS_PER_MS = 100_000
FIELD_TICKS = 100_000_000 / 60
MASK = 0xffffffff


def tick_delta(a, b):
    return (b - a) & MASK


def summarize(rows, first, phase_frames, phase_count, buffer):
    completed = {r['frame']: r for r in rows if r['frame'] >= first}
    phase = lambda r: ((r['frame'] - first) // phase_frames) % phase_count
    counters = defaultdict(list)
    for frame, r in sorted(completed.items()):
        # Skip the phase edges so a cross-phase submission never contaminates a group.
        if (frame - first) % phase_frames not in range(2, phase_frames - 2):
            continue
        render = tick_delta(r['start'], r['done']) / TICKS_PER_MS
        if render > 1000 or frame + 1 not in completed:
            continue
        next_start = completed[frame + 1]['start']
        gap = tick_delta(r['done'], next_start) / TICKS_PER_MS
        if gap <= 1000:
            counters[phase(r)].append((render, r['divisions'] / TICKS_PER_MS,
                                       r['texture_stalls'] / TICKS_PER_MS,
                                       r['write_stalls'] / TICKS_PER_MS, gap))

    flips = defaultdict(list)
    last_scan = last_buffer = last_flip = None
    for r in rows:
        if r['scan'] == last_scan:
            continue
        last_scan = r['scan']
        page = buffer.get(r['field_address'] & 0xffffff)
        if page is None or page == last_buffer:
            continue
        last_buffer = page
        if r['frame'] >= first:
            if last_flip and phase(last_flip) == phase(r) and (r['frame'] - first) % phase_frames > 2:
                flips[phase(r)].append(tick_delta(last_flip['scan_tick'], r['scan_tick']))
            last_flip = r

    report = {}
    for p in range(phase_count):
        intervals = flips[p]
        if len(counters[p]) < 10 or len(intervals) < 10 or not all(intervals):
            raise ValueError(f'insufficient complete samples for {PHASES[p]}')
        render, division, texture, writer, gap = zip(*counters[p])
        counts = Counter(round(t / FIELD_TICKS) for t in intervals)
        report[PHASES[p]] = {
            'completions': len(render), 'mean_render_ms': stats.mean(render),
            'p95_render_ms': stats.quantiles(render, n=20, method='inclusive')[18],
            'mean_divider_ms': stats.mean(division), 'mean_texture_stall_ms': stats.mean(texture),
            'mean_writer_stall_ms': stats.mean(writer), 'mean_done_to_next_start_ms': stats.mean(gap),
            'visible_flips_per_second': 100_000_000 / stats.mean(intervals),
            'flip_intervals': len(intervals), 'fields_between_flips': dict(sorted(counts.items())),
        }
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('csv', type=argparse.FileType())
    parser.add_argument('--first-frame', type=int, required=True, help='first output of the guest workload')
    parser.add_argument('--phase-frames', type=int, default=120)
    parser.add_argument('--foliage', action='store_true')
    parser.add_argument('--pages', required=True, nargs=2, type=lambda s: int(s, 0),
                        help='the two first-field framebuffer bases, in the observed PVR address space')
    args = parser.parse_args()
    rows = [{k: int(v) for k, v in r.items()} for r in csv.DictReader(args.csv)]
    buffer = {base + field * 1280: index for index, base in enumerate(args.pages) for field in range(2)}
    print(json.dumps(summarize(rows, args.first_frame, args.phase_frames, 3 + args.foliage, buffer), indent=2))


if __name__ == '__main__':
    main()
