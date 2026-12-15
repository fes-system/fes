"""Verify every TMC-20602 register and its required timing grid."""
from collections import Counter
import csv
from decimal import Decimal
from itertools import product
import json
import os
from pathlib import Path
import sys

module = Path(os.environ['M'])
sys.path[:0] = [str(module), str(module / 'scripts'), str(module / 'boards/de25nano/dreamcast')]
from boards.de25nano.dreamcast import signoff, wet_reset
from boards.de25nano.scanout import machine_findings

native = Path(os.environ['MVC_NATIVE']) / 'managed/combined/hps/project/output_files'
drc = (native / 'golden_top.tq.drc.signoff.rpt').read_text()
columns, findings = machine_findings.table(drc, 'TMC-20602')
names = {row[0] for row in findings}
anchors = set(signoff.pvr_tension_endpoints(drc))
outbound = {name for name in names - anchors if not name.startswith(
            (signoff.PVR_MACHINE + 'system_cpu|', signoff.PVR_MACHINE + 'renderer.frame|'))}
assert len(names) == len(findings) == 462 and all(not row[-1] for row in findings)
assert len(anchors) == 90 and len(outbound) == 60
proof = Path(os.environ['B']) / 'proof/tension'
assert (proof / 'regs.txt').read_text().splitlines() == sorted(names)
assert (proof / 'extra.txt').read_text().splitlines() == sorted(outbound)
roles = list(csv.reader((proof / 'reports/roles.tsv').open(), delimiter='\t'))
for tag in ('register', 'clock'):
    assert Counter(row[1] for row in roles if row[0] == tag) == Counter(names)
for tag, name, *value in roles:
    assert tag in {'register', 'clock', 'in', 'out'} and name in names
    if tag != 'register':
        assert len(value) == 1 and value[0]
    if tag in {'in', 'out'}:
        assert name in outbound
actual = []
slacks = []
for corner, kind, name, side, slack, source, target in csv.reader(
        (proof / 'reports/timing.tsv').open(), delimiter='\t'):
    assert side in {'to','from'} and (source if side == 'from' else target) == name and source and target
    margin = Decimal(slack)
    assert margin.is_finite() and margin >= 0
    slacks.append(margin)
    actual.append((corner, kind, name, side))
expected = [(corner, kind, name, side)
            for corner, kind in product(wet_reset.CORNERS, ('setup', 'hold'))
            for side, selected in [('to', names), ('from', outbound)] for name in selected]
assert Counter(actual) == Counter(expected)
print(json.dumps(dict(registers=len(names), endpoint_paths=len(actual), worst_slack_ns=str(min(slacks)))))
