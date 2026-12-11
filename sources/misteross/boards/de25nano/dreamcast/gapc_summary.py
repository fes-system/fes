#!/usr/bin/env python3
"""Summarize closed GPJ1-window records by mailbox epoch and CPU gap band."""

import argparse
import csv
import json
from collections import defaultdict
from statistics import median

STARTS = (0, 75, 150)
BAND_SLOTS = 15_000_000
CPU_SLOTS_PER_MS = 200_000
DETAIL_GROUPS = {"fpu_wait": "fp_", "other_cpu": "core_"}
WAIT_NAMES = {"wait_cache_return", "wait_refill_handoff", "wait_request_setup"}


def detail_report(rows, names, groups):
    result = {}
    for parent, prefix in groups.items():
        cols = [(name, counts) for name, counts in zip(names, zip(*rows)) if name.startswith(prefix)]
        totals = list(map(sum, zip(*(counts for _, counts in cols))))
        total = sum(totals)
        result[parent] = {
            "median_ms": median(totals) / CPU_SLOTS_PER_MS,
            "buckets": [
                {"name": name, "median_ms": median(counts) / CPU_SLOTS_PER_MS,
                 "pooled_fraction_of_parent": sum(counts) / total}
                for name, counts in sorted(cols, key=lambda a: -sum(a[1])) if any(counts)
            ],
        }
    return result


def summarize(source):
    reader = csv.DictReader(source)
    header = reader.fieldnames or []
    names = [name[3:] for name in header if name.startswith("b0_")]
    required = {"mailbox_epoch", "lease", "done_request", "next_request", "holly_ticks", "dropped"}
    for band in STARTS:
        required.update(f"b{band}_{name}" for name in names)
    if len(names) != 32 or len(header) != len(set(header)) or required.difference(header):
        raise ValueError("not a GPJ1 CSV header")
    # Historical GPJ1 captures still have the original budget. A detail
    # capture must have all three complete, consistently named SH-4 bands.
    detail_names = [name[7:] for name in header if name.startswith("sh4_b0_")]
    detail_header = {name for name in header if name.startswith("sh4_b")}
    wait_names = {name for name in detail_names if name.startswith("wait_")}
    if wait_names and (wait_names != WAIT_NAMES or "core_data_wait_internal" not in detail_names):
        raise ValueError("incomplete GPJ2 internal DATA_WAIT detail header")
    groups = {**DETAIL_GROUPS, **({"core_data_wait_internal": "wait_"} if wait_names else {})}
    if detail_header and (
        len(detail_names) != 32 + len(wait_names) or not {"fp_fsrra", "core_other"}.issubset(detail_names)
        or not DETAIL_GROUPS.keys() <= set(names)
        or any(sum(n.startswith(p) for n in detail_names) != 16 for p in DETAIL_GROUPS.values())
        or detail_header != {f"sh4_b{band}_{name}" for band in STARTS for name in detail_names}
    ):
        raise ValueError("incomplete GPJ2 SH-4 detail header")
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
        data, detail = [], []
        for band in STARTS:
            need = remaining if band == 150 else min(BAND_SLOTS, remaining)
            samples = [int(row[f"b{band}_{name}"]) for name in names]
            if min(samples) < 0 or sum(samples) != need:
                raise ValueError(f"GPJ1 slot sum mismatch at line {reader.line_num} band {band} ms")
            data.append(samples)
            if detail_names:
                bins = [int(row[f"sh4_b{band}_{name}"]) for name in detail_names]
                parents = dict(zip(names, samples))
                parents.update(zip(detail_names, bins))
                for parent, prefix in groups.items():
                    if min(bins) < 0 or sum(n for k, n in zip(detail_names, bins) if k.startswith(prefix)) != parents[parent]:
                        raise ValueError(f"GPJ2 SH-4 {parent} split mismatch at line {reader.line_num} band {band} ms")
                detail.append(bins)
            remaining -= need
        by_epoch[epoch].append((ticks, dropped, data, detail))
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
            if detail_names:
                bands[start]["sh4_detail"] = detail_report(
                    [r[3][i] for r in rows if sum(r[2][i]) != 0], detail_names, groups)
        epochs[epoch] = {
            "records": len(rows),
            "median_writer_to_start_ms": median(r[0] for r in rows) / 100_000,
            "transport_drops_observed": max(r[1] for r in rows),
            "bands_by_start_ms": bands,
        }
        if detail_names:
            epochs[epoch]["sh4_detail_whole_gap"] = detail_report(
                [[sum(col) for col in zip(*r[3])] for r in rows], detail_names, groups)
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
