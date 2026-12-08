#!/usr/bin/env python3
"""Decode the DE25 pc386 DDR port 0 latency probe's records into JSON.

The probe (sources/misteross/cores/fes-pc386/rtl/pc386_ddrlat_cpu.sv, built
by build_pc386_package.py --diagnostic ddrlat) writes one 8 KiB record a
window to its ATA disk. Give this the disk image, or the files or directory
of a saved-disk delta (its 64 KiB chunks): every 512-byte boundary of every
file is tried for a record, and one counts only if its CRC-32 holds. A record
found twice is taken from the last file that has it.

Every count is in machine clocks; the JSON gives each in nanoseconds too, at
the clock the record itself names (100 kHz * GOV_D / GOV_N).
"""
from __future__ import annotations

import argparse
from fractions import Fraction
import json
from pathlib import Path
import struct
import sys
import zlib

MAGIC = b"FESDLAT1"
FORMAT = 1
SECTOR = 512
RECORD_SECTORS = 16
RECORD_BYTES = SECTOR * RECORD_SECTORS
HISTOGRAMS = ("first", "gap2", "gap3", "gap4", "total", "stall")
BINS = 256
PHASES = {0: "single beat, one in flight", 1: "4-beat burst, one in flight", 2: "4-beat burst, two outstanding"}
HEADER = struct.Struct("<8sHHHHIHBBQIIIIIIIIIIIIII")
STATS = struct.Struct("<IHHQ")
STATS_AT = 0x60
PERCENTILES = (50, 90, 99, 99.9)


class RecordError(ValueError):
    pass


def parse(record):
    """One record's fields, in clocks. Raises RecordError unless it is a whole, intact record."""
    if len(record) != RECORD_BYTES or record[:8] != MAGIC:
        raise RecordError("not a ddrlat record")
    if zlib.crc32(record[:-4]) != struct.unpack("<I", record[-4:])[0]:
        raise RecordError("ddrlat record CRC mismatch")
    (_, version, sectors, histograms, bins, window, phase, beats_per_read, outstanding, start, run, nominal,
     gov_n, gov_d, commands, beats, data_errors, clashes, refused, lba, seed, low, high, strays) = HEADER.unpack_from(record)
    if (version, sectors, histograms, bins) != (FORMAT, RECORD_SECTORS, len(HISTOGRAMS), BINS):
        raise RecordError("ddrlat record of another format: version %d" % version)
    if not gov_n or not gov_d:
        raise RecordError("ddrlat record names no clock")
    result = {"window": window, "phase": phase, "phase_name": PHASES.get(phase, "unknown"),
              "beats_per_read": beats_per_read, "outstanding": outstanding, "start_clock": start,
              "run_clocks": run, "window_clocks": nominal, "gov_n": gov_n, "gov_d": gov_d,
              "commands": commands, "beats": beats, "data_errors": data_errors,
              "histogram_clashes": clashes, "records_refused": refused, "record_lba": lba,
              "lfsr_seed": seed, "guest_low": low, "guest_high": high, "stray_beats": strays, "histograms": {}}
    for index, name in enumerate(HISTOGRAMS):
        count, minimum, maximum, total = STATS.unpack_from(record, STATS_AT + STATS.size * index)
        counts = list(struct.unpack_from("<%dI" % BINS, record, SECTOR * (1 + 2 * index)))
        result["histograms"][name] = {"count": count, "min": minimum if count else None,
                                      "max": maximum if count else None, "sum": total, "bins": counts}
    return result


def scan(data):
    """Every intact record in a file's bytes, at 512-byte boundaries."""
    at = data.find(MAGIC)
    while at >= 0:
        if at % SECTOR == 0:
            try:
                yield parse(data[at:at + RECORD_BYTES])
            except RecordError:
                pass
        at = data.find(MAGIC, at + 1)


def files(paths):
    for path in map(Path, paths):
        if path.is_dir():
            yield from sorted(item for item in path.rglob("*") if item.is_file())
        else:
            yield path


def records(paths):
    """The records of these files and directories, by window."""
    found = {}
    for path in files(paths):
        for record in scan(path.read_bytes()):
            found[record["window"]] = record
    return [found[window] for window in sorted(found)]


def clock_hz(record):
    return Fraction(100_000 * record["gov_d"], record["gov_n"])


def percentile(counts, count, percent):
    """The smallest bin holding the percent'th sample; 255 means 255 clocks or more."""
    need, seen = Fraction(count) * Fraction(str(percent)) / 100, 0
    for value, samples in enumerate(counts):
        seen += samples
        if samples and seen >= need:
            return value
    return None


def summary(record):
    """A record with its clock and every statistic in nanoseconds beside the clocks."""
    hz = clock_hz(record)
    ns = float(Fraction(1_000_000_000) / hz)
    result = {**record, "clock_hz": float(hz), "clock_ns": ns, "run_seconds": float(record["run_clocks"] / hz),
              "histograms": {}}
    for name, histogram in record["histograms"].items():
        count, counts = histogram["count"], histogram["bins"]
        entry = {**histogram, "overflow": counts[BINS - 1], "bins_sum": sum(counts)}
        if count:
            mean = histogram["sum"] / count
            entry.update(mean=mean, mean_ns=mean * ns, min_ns=histogram["min"] * ns, max_ns=histogram["max"] * ns,
                         percentiles={str(p): percentile(counts, count, p) for p in PERCENTILES})
            entry["percentiles_ns"] = {p: None if v is None else v * ns for p, v in entry["percentiles"].items()}
        result["histograms"][name] = entry
    return result


def faults(record):
    """What in a record says the measurement is not to be trusted."""
    found = []
    for name in ("data_errors", "histogram_clashes", "stray_beats"):
        if record[name]:
            found.append("%s = %d" % (name, record[name]))
    for name, histogram in record["histograms"].items():
        if sum(histogram["bins"]) != histogram["count"]:
            found.append(name + " bins do not sum to its count")
    if record["histograms"]["first"]["count"] != record["commands"]:
        found.append("first-beat samples differ from commands")
    if record["commands"] * record["beats_per_read"] != record["beats"]:
        found.append("beats differ from commands * beats_per_read")
    return found


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("paths", nargs="+", type=Path, help="disk image, delta chunk files or a directory of them")
    parser.add_argument("--output", type=Path, help="write the JSON here instead of stdout")
    args = parser.parse_args(argv)
    decoded = [summary(record) for record in records(args.paths)]
    for record in decoded:
        record["faults"] = faults(record)
    text = json.dumps({"format": "fes-ddrlat-v1", "records": decoded}, indent=1, sort_keys=True) + "\n"
    if args.output:
        args.output.write_text(text)
    else:
        sys.stdout.write(text)
    if not decoded:
        print("de25-ddrlat: no record found", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
