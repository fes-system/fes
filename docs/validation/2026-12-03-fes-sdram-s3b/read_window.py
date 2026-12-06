#!/usr/bin/env python3
"""read_window.py MODEL WINDOW.tsv GRID_PS [ACTUAL_PS]: Stage B's capture phase rule, step 2, for one model.

WINDOW.tsv is read_window.tcl's report of one check fit, built at the model's
provisional read sample and capture phase (ramtest_managed/model_clocks.py at
the check fit's commit). Over every DQ pin and operating condition, S is the
least setup slack and H the least hold slack at the capture registers. Moving
the capture edge later by d changes every setup slack by +d and every hold
slack by -d, so the edge may move by any d in [-S, H]: that is the window,
empty when S + H < 0. The rule takes its middle, d = (H - S) / 2, and snaps the
capture phase to the nearest multiple of GRID_PS, the IOPLL's phase step.
ACTUAL_PS is the capture clock's phase the check fit implemented (its PLL
report), when the IOPLL could not give the provisional phase exactly; the
slacks are measured there, so the window and the shift are taken from it.

Prints one JSON object: the provisional sample and phase, S and H with the pin
and condition that set each, each pin's latest setup and earliest hold arrival,
the window in ps after the launching DRAM_CLK edge, and the chosen sample and
phase, or "empty".
"""
import csv
import importlib.util
import json
import sys
from fractions import Fraction
from pathlib import Path

CLOCKS = Path(__file__).resolve().parents[3] / 'sources/misteross/boards/de25nano/ramtest_managed/model_clocks.py'


def model_clock(model):
    spec = importlib.util.spec_from_file_location('read_window_model_clocks', CLOCKS)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.MODEL_CLOCKS[model]


def main():
    model, report, grid = sys.argv[1], Path(sys.argv[2]), Fraction(sys.argv[3])
    entry = model_clock(model)
    clk, requested = entry['clk_ps'], entry['capture_ps']
    # The analysed sample: the requested one, moved by the IOPLL's rounding of its phase.
    phase = Fraction(sys.argv[4]) if len(sys.argv) > 4 else Fraction(requested)
    sample = entry['read_sample_ps'] + (phase - requested)
    rows = list(csv.DictReader(report.open(), delimiter='\t'))
    if {int(row['pin']) for row in rows} != set(range(16)):
        raise SystemExit('the report does not cover all 16 DQ pins')
    worst = {}
    arrivals = {}
    for row in rows:
        slack_ps = Fraction(row['slack']) * 1000
        check = row['check']
        if check not in worst or slack_ps < worst[check][0]:
            worst[check] = (slack_ps, int(row['pin']), row['condition'])
        key = (check, int(row['pin']))
        arrival = (Fraction(row['arrival']) - Fraction(row['launch'])) * 1000
        pick = max if check == 'setup' else min
        arrivals[key] = pick(arrivals.get(key, arrival), arrival)
    setup, hold = worst['setup'][0], worst['hold'][0]
    result = {'model': model, 'clk_ps': clk, 'cas': entry['cas'], 'grid_ps': str(grid),
              'provisional': {'read_sample_ps': entry['read_sample_ps'], 'capture_ps': requested},
              'implemented_capture_ps': float(phase), 'analysed_read_sample_ps': float(sample),
              'setup_slack_ps': float(setup), 'setup_pin': worst['setup'][1], 'setup_condition': worst['setup'][2],
              'hold_slack_ps': float(hold), 'hold_pin': worst['hold'][1], 'hold_condition': worst['hold'][2],
              'latest_setup_arrival_ps': {pin: float(arrivals[('setup', pin)]) for pin in range(16)},
              'earliest_hold_arrival_ps': {pin: float(arrivals[('hold', pin)]) for pin in range(16)},
              'window_ps': [float(sample - setup), float(sample + hold)]}
    if setup + hold < 0:
        result['chosen'] = 'empty'
    else:
        middle = (hold - setup) / 2
        snapped = round((phase + middle) / grid) * grid
        capture = int(round(snapped))
        # The chosen sample keeps the provisional one's clock: it moves by the phase's move.
        chosen = entry['read_sample_ps'] + capture - requested
        result['chosen'] = {'read_sample_ps': chosen, 'capture_ps': capture % clk,
                            'shift_ps': float(snapped - phase), 'middle_shift_ps': float(middle)}
    print(json.dumps(result, indent=1, sort_keys=True))


if __name__ == '__main__':
    main()
