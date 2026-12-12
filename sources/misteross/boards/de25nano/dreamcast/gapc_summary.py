#!/usr/bin/env python3
"""Summarize closed GPJ1-window records by mailbox epoch and CPU gap band."""

import argparse
import csv
import json
from collections import Counter, defaultdict
from statistics import mean, median

STARTS = (0, 75, 150)
BAND_SLOTS = 15_000_000
CPU_SLOTS_PER_MS = 200_000
DETAIL_GROUPS = {"fpu_wait": "fp_", "other_cpu": "core_"}
WAIT_NAMES = {"wait_cache_return", "wait_refill_handoff", "wait_request_setup"}
ACTIVITY = ("retire_callback", "retire_outside", "callback_entries",
            "ifill_started", "ifill_completed", "ifill_cancelled")
ROUTINES = ("8c141b96", "8c155ab0", "8c126df4", "8c1418ae")
PC_COUNTS = tuple(f"{prefix}_{pc}" for pc in ROUTINES for prefix in ("pc", "entry")) + ("pc_other",)
TIMING = ("vblank_in_last_slot", "vblank_in_irq_slot", "vblank_in_shared_irq_slot",
          "vblank_in_w1c_slot", "vblank_in_retire_callback", "vblank_in_retire_outside")
PC_STRIDE, PC_CAPACITY = 8192, 256
PC_FIELDS = tuple(f"late_pc_{i}" for i in range(PC_CAPACITY))


def late_pcs(row, line):
    """Reconstruct which outside retirements were selected before the cut."""
    population = int(row["sh4_b150_retire_outside"])
    seq = int(row["sequence"])
    if not 0 <= seq <= 0xffffffff:
        raise ValueError(f"invalid GPJ2 sequence at line {line}")
    x = ((seq - 1) & 0xffffffff) | 0x80000000
    result = []
    for i, field in enumerate(PC_FIELDS):
        x ^= (x << 13) & 0xffffffff
        x ^= x >> 17
        x ^= (x << 5) & 0xffffffff
        pc = int(row[field])
        if i * PC_STRIDE + (x & (PC_STRIDE - 1)) < population:
            if (not 0 <= pc <= 0xffffffff or pc & 1 or 0x8c12cb98 <= pc <= 0x8c12cbb2
                    or 0x8c12cbb8 <= pc <= 0x8c12cbbe):
                raise ValueError(f"invalid GPJ2 outside PC at line {line}")
            result.append(pc)
        elif pc:
            raise ValueError(f"stale GPJ2 PC sample at line {line}")
    if len(result) != int(row["late_pc_count"]):
        raise ValueError(f"wrong GPJ2 PC sample count at line {line}")
    return population, result


def pc_report(rows):
    # A truncated prefix is unsuitable for a whole-band comparison.
    complete = [(n, pcs) for n, pcs in rows if n <= PC_CAPACITY * PC_STRIDE]
    pcs = Counter(pc for _, samples in complete for pc in samples)
    pages = Counter()
    for pc, count in pcs.items():
        pages[pc & ~4095] += count
    return {
        "complete_windows": len(complete),
        "truncated_windows_excluded": len(rows) - len(complete),
        "outside_retired": sum(n for n, _ in complete),
        "sample_count": sum(pcs.values()),
        "top_pc_samples": {f"{pc:08x}": n for pc, n in pcs.most_common(20)},
        "page_samples_4k": {f"{pc:08x}": n for pc, n in pages.most_common()},
    }


def activity_report(rows, names):
    """Events are counts, even when they coincide with another CPU owner."""
    counts = ACTIVITY + PC_COUNTS if "pc_other" in names else ACTIVITY
    data = {k: [r[names.index(k)] for r in rows] for k in counts}
    retired = sum(data["retire_callback"]) + sum(data["retire_outside"])
    starts = sum(data["ifill_started"])
    outcomes = sum(data["ifill_completed"]) + sum(data["ifill_cancelled"])
    return {
        "records": len(rows),
        "median_counts": {k: median(v) for k, v in data.items()},
        "mean_counts": {k: mean(v) for k, v in data.items()},
        "pooled_callback_fraction": sum(data["retire_callback"]) / retired if retired else None,
        "pooled_fill_starts_per_1000_retired": 1000 * starts / retired if retired else None,
        "pooled_cancelled_fraction_of_outcomes": sum(data["ifill_cancelled"]) / outcomes if outcomes else None,
    }


def compare_gaps(rows, totals, names):
    groups = {}
    for label, lo, hi in (("180_to_under_190_ms", 180, 190), ("at_least_220_ms", 220, float("inf"))):
        selected = [v for (ticks, *_), v in zip(rows, totals) if lo*100_000 <= ticks < hi*100_000]
        groups[label] = activity_report(selected, names) if selected else {"records": 0}
    near, long = groups.values()
    if near["records"] and long["records"]:
        delta = {k: value - near["mean_counts"][k] for k, value in long["mean_counts"].items()}
        delta["retired"] = delta["retire_callback"] + delta["retire_outside"]
        groups["long_minus_near_mean_counts"] = delta
    return groups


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


def vblank_sample(row, line, length):
    """Match the pinned VBT1 reader. Timestamps are one-based, with zero for absent."""
    stamp = [int(row[name]) for name in TIMING]
    assertion, unique, shared, clear, inside, outside = stamp
    events = [int(row[f"events_{i}"]) for i in range(8)]
    invalid = any(n < 0 or n > (length // 2 if i < 4 else length) for i, n in enumerate(events))
    invalid |= events[5] + events[6] > events[4] or (unique != 0 and unique == shared)
    for slot, i in zip(stamp, (0, 5, 6, 2)):
        n = events[i]
        invalid |= bool(n) != bool(slot) or not n <= slot <= length
        if slot and i < 4:
            invalid |= slot % 2 == 0 or 2 * n > slot + 1
    total_in, total_out = (sum(int(row[f"sh4_b{b}_retire_{k}"]) for b in STARTS)
                           for k in ("callback", "outside"))
    invalid |= not (0 <= inside <= total_in and 0 <= outside <= total_out)
    if assertion:
        invalid |= inside + outside > length - assertion + 1
        invalid |= total_in + total_out - inside - outside >= assertion
    else:
        invalid |= inside + outside != 0
    if invalid:
        raise ValueError(f"invalid GPJ2 VBlank timing at line {line}")
    return length, events[0], assertion, unique, shared, clear, inside, outside


def vblank_report(samples):
    # Raw assertion and acknowledgement are independent observations. A
    # shared source or stale acknowledgement cannot identify the handler.
    status, delays = Counter(), defaultdict(list)
    for length, count, assertion, unique, shared, clear, inside, outside in samples:
        if not assertion:
            status["no_assertion"] += 1
            continue
        delays["earlier_assertions"].append(count - 1)
        delays["done_to_last_assertion_ms"].append((assertion - 1) / CPU_SLOTS_PER_MS)
        delays["last_assertion_to_start_ms"].append((length + 1 - assertion) / CPU_SLOTS_PER_MS)
        delays["retire_callback_since_last_assertion"].append(inside)
        delays["retire_outside_since_last_assertion"].append(outside)
        if shared >= assertion:
            status["shared_irq"] += 1
        elif unique <= assertion or clear <= unique:
            status["incomplete_order"] += 1
        else:
            status["ordered"] += 1
            delays["assertion_to_irq_ms"].append((unique - assertion) / CPU_SLOTS_PER_MS)
            delays["irq_to_w1c_ms"].append((clear - unique) / CPU_SLOTS_PER_MS)
            delays["irq_to_start_ms"].append((length + 1 - unique) / CPU_SLOTS_PER_MS)
            delays["w1c_to_start_ms"].append((length + 1 - clear) / CPU_SLOTS_PER_MS)
    return {"records": len(samples), "classification": dict(status),
            "medians": {key: median(values) for key, values in delays.items()}}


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
    events = set(detail_names).intersection(ACTIVITY)
    pc_fields = {name for name in header if name.startswith("late_pc_")}
    routines = {name for name in detail_names if name.startswith(("pc_", "entry_"))}
    timing = {name for name in header if name.startswith("vblank_in_")}
    if timing and (not routines or timing != set(TIMING) or
                   any(f"events_{i}" not in header for i in range(8))):
        raise ValueError("incomplete GPJ2 VBlank timing header")
    if routines and (routines != set(PC_COUNTS) or not events or pc_fields):
        raise ValueError("incomplete or mixed GPJ2 PC range header")
    if pc_fields and (pc_fields != {"late_pc_count", *PC_FIELDS} or not events or "sequence" not in header):
        raise ValueError("incomplete GPJ2 late PC header")
    if events and (events != set(ACTIVITY) or not wait_names or "retire" not in names):
        raise ValueError("incomplete GPJ2 callback and I-cache detail header")
    if wait_names and (wait_names != WAIT_NAMES or "core_data_wait_internal" not in detail_names):
        raise ValueError("incomplete GPJ2 internal DATA_WAIT detail header")
    groups = {**DETAIL_GROUPS, **({"core_data_wait_internal": "wait_"} if wait_names else {})}
    if detail_header and (
        len(detail_names) != 32 + len(wait_names) + len(events) + len(routines)
        or not {"fp_fsrra", "core_other"}.issubset(detail_names)
        or not DETAIL_GROUPS.keys() <= set(names)
        or any(sum(n.startswith(p) for n in detail_names) != 16 for p in DETAIL_GROUPS.values())
        or detail_header != {f"sh4_b{band}_{name}" for band in STARTS for name in detail_names}
    ):
        raise ValueError("incomplete GPJ2 SH-4 detail header")
    by_epoch = defaultdict(list)
    pc_rows = defaultdict(list)
    vblank_rows = defaultdict(list)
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
        balance = low = high = 0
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
                if events:
                    inside, outside, entries, started, completed, cancelled = (parents[k] for k in ACTIVITY)
                    if inside + outside != parents["retire"] or entries > inside:
                        raise ValueError(f"GPJ2 retire split mismatch at line {reader.line_num} band {band} ms")
                    if routines:
                        classified = parents["pc_other"] + sum(parents[f"pc_{pc}"] for pc in ROUTINES)
                        if classified != outside or any(parents[f"entry_{pc}"] > parents[f"pc_{pc}"] for pc in ROUTINES):
                            raise ValueError(f"GPJ2 outside PC split mismatch at line {reader.line_num} band {band} ms")
                    balance += started - completed - cancelled
                    low, high = min(low, balance), max(high, balance)
                    if high - low > 1 or started + completed + cancelled > need:
                        raise ValueError(f"GPJ2 impossible I-cache fills at line {reader.line_num} band {band} ms")
                detail.append(bins)
            remaining -= need
        if timing:
            vblank_rows[epoch].append(vblank_sample(row, reader.line_num, 2 * ticks))
        if pc_fields:
            pc_rows[epoch].append((ticks, late_pcs(row, reader.line_num)))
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
                samples = [r[3][i] for r in rows if sum(r[2][i]) != 0]
                bands[start]["sh4_detail"] = detail_report(samples, detail_names, groups)
                if events:
                    bands[start]["activity"] = activity_report(samples, detail_names)
        epochs[epoch] = {
            "records": len(rows),
            "median_writer_to_start_ms": median(r[0] for r in rows) / 100_000,
            "transport_drops_observed": max(r[1] for r in rows),
            "bands_by_start_ms": bands,
        }
        if timing:
            epochs[epoch]["vblank_in"] = vblank_report(vblank_rows[epoch])
        if detail_names:
            totals = [[sum(col) for col in zip(*r[3])] for r in rows]
            epochs[epoch]["sh4_detail_whole_gap"] = detail_report(totals, detail_names, groups)
            if events:
                epochs[epoch]["activity_whole_gap"] = activity_report(totals, detail_names)
                epochs[epoch]["activity_by_gap_duration"] = compare_gaps(rows, totals, detail_names)
                if routines:
                    # Include empty bands as zero so deltas add back to the
                    # whole gap even if one cohort ends before a cut.
                    epochs[epoch]["activity_by_gap_duration_and_band_ms"] = {
                        start: compare_gaps(rows, [r[3][i] for r in rows], detail_names)
                        for i, start in enumerate(STARTS)
                    }
                if pc_fields:
                    epochs[epoch]["outside_pc_after_150_ms"] = {
                        "stride": PC_STRIDE,
                        "all": pc_report([v for _, v in pc_rows[epoch]]),
                        "180_to_under_190_ms": pc_report([v for t, v in pc_rows[epoch] if 18_000_000 <= t < 19_000_000]),
                        "at_least_220_ms": pc_report([v for t, v in pc_rows[epoch] if t >= 22_000_000]),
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
