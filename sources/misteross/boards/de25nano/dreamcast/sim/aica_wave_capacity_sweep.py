#!/usr/bin/env python3
"""Sweep the wave-service deadline bench in +measure mode.

Prints one row per workload and service: the speculative lookahead on
("look") and off ("off"), or the next-line prototype binary ("nextline").
A sample period is 2,267 Holly clocks. "dropped" counts periods that
published no PCM out of the scored ticks (after a 4-tick warm-up).
"""
import argparse
import itertools
import re
import subprocess
import sys

VOICES = (8, 16, 24, 32, 48, 64)
PHASES = (("stagger", "+stagger"), ("aligned", ""))
SETS = (("spread", "+spread"), ("shared", ""))
DSP = (("none", ""), ("stores16", "+dsp_stores"), ("read12store4", "+ring_traffic"))
FIELDS = ("dropped", "mixer_busy", "join_refused", "mix_worst", "publish_worst",
          "stall_worst", "stall_run_worst", "cold_dropped", "pcm_wrong",
          "violations", "bridge_reads", "look_issues", "next_line_fetches")


def measure(binary, extra, look, voices, flags, ticks):
    command = [binary, "+measure", f"+look_enable={look}", f"+voices={voices}",
               f"+ticks={ticks}", *extra, *(flag for flag in flags if flag)]
    done = subprocess.run(command, capture_output=True, text=True, check=False)
    lines = [line for line in done.stdout.splitlines() if line.startswith("MEASURE ")]
    if done.returncode or len(lines) != 1:
        sys.exit(f"{' '.join(command)} failed:\n{done.stdout[-2000:]}{done.stderr[-2000:]}")
    row = dict(re.findall(r"(\w+)=(\S+)", lines[0]))
    if int(row["look_issues"]) and not look:
        sys.exit("lookahead issued SDRAM reads while disabled")
    return row


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("binary")
    parser.add_argument("--ticks", type=int, default=256)
    parser.add_argument("--modes", default="1,0", help="look_enable values, comma separated")
    parser.add_argument("extra", nargs="*", help="extra plusargs for every run")
    args = parser.parse_args()
    modes = [int(mode) for mode in args.modes.split(",")]
    print(f"# ticks={args.ticks} period=2267 extra={' '.join(args.extra) or '-'}")
    print("voices phase sets dsp service " + " ".join(FIELDS))
    for voices, phase, sets, dsp in itertools.product(VOICES, PHASES, SETS, DSP):
        for look in modes:
            row = measure(args.binary, args.extra, look, voices,
                          (phase[1], sets[1], dsp[1]), args.ticks)
            service = "nextline" if row["next_line"] == "1" else "look" if look else "off"
            print(voices, phase[0], sets[0], dsp[0], service,
                  " ".join(row[field] for field in FIELDS), flush=True)


if __name__ == "__main__":
    main()
