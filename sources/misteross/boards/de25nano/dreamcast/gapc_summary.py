#!/usr/bin/env python3
"""Summarize closed GPJ1 records by mailbox epoch and CPU gap band."""

import argparse
import csv
import json
from collections import defaultdict
from statistics import median

STARTS = (0, 75, 150)
BAND_SLOTS = 15_000_000
CPU_SLOTS_PER_MS = 200_000


def summarize(source):
    reader = csv.DictReader(source)
    header = reader.fieldnames or []
    names = [name[3:] for name in header if name.startswith("b0_")]
    required = {"mailbox_epoch", "lease", "done_request", "next_request", "holly_ticks", "dropped"}
    for band in STARTS:
        required.update(f"b{band}_{name}" for name in names)
    if len(names) != 32 or len(header) != len(set(header)) or required.difference(header):
        raise ValueError("not a GPJ1 CSV header")
    by_epoch = defaultdict(list)
    last_lease = 0
    for row in reader:
        if None in row or any(v is None for v in row.values()):
            raise ValueError(f"torn CSV at line {reader.line_num}")
        epoch, lease, done, next_request, ticks, dropped = (
            int(row[k]) for k in ("mailbox_epoch", "lease", "done_request", "next_request", "holly_ticks", "dropped")
        )
        if not (lease > last_lease and 0 < ticks <= 50_000_000 and 0 <= done <= 0xffffffff and
                next_request == ((done + 1) & 0xffffffff) and dropped >= 0):
            raise ValueError(f"bad GPJ1 interval at line {reader.line_num}")
        last_lease = lease
        remaining = ticks * 2
        data = []
        for band in STARTS:
            need = remaining if band == 150 else min(BAND_SLOTS, remaining)
            samples = [int(row[f"b{band}_{name}"]) for name in names]
            if min(samples) < 0 or sum(samples) != need:
                raise ValueError(f"GPJ1 slot sum mismatch at line {reader.line_num} band {band} ms")
            data.append(samples)
            remaining -= need
        by_epoch[epoch].append((ticks, dropped, data))
    if not by_epoch:
        raise ValueError("no complete GPJ1 intervals")

    epochs = {}
    for epoch, rows in by_epoch.items():
        bands = {}
        for i, start in enumerate(STARTS):
            active = [r[2][i] for r in rows if sum(r[2][i]) != 0]
            if not active:
                continue
            total = sum(map(sum, active))
            ranked = sorted(zip(names, zip(*active)), key=lambda a: -sum(a[1]))
            bands[start] = {
                "records": len(active),
                "median_duration_ms": median(map(sum, active)) / CPU_SLOTS_PER_MS,
                "buckets": [
                    {"name": name, "median_ms": median(counts) / CPU_SLOTS_PER_MS,
                     "pooled_fraction": sum(counts) / total}
                    for name, counts in ranked if any(counts)
                ],
            }
        epochs[epoch] = {
            "records": len(rows),
            "median_writer_to_start_ms": median(r[0] for r in rows) / 100_000,
            "transport_drops_observed": max(r[1] for r in rows),
            "bands_by_start_ms": bands,
        }
    return {"scope": "Exclusive GPJ1 CPU slots. Do not add the independent legacy AXI/SQ marginals.",
            "mailbox_epochs": epochs}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("capture", type=argparse.FileType("r"))
    args = parser.parse_args()
    try:
        with args.capture:
            report = summarize(args.capture)
    except ValueError as exc:
        parser.exit(2, f"{exc}\n")
    print(json.dumps(report, indent=2))


if __name__ == "__main__":
    main()
