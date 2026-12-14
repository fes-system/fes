"""Reconcile logical and mapped RAM for the fresh placement."""
import hashlib
from decimal import Decimal
import os
from pathlib import Path
import sys
import json

module = Path(os.environ['M'])
sys.path[:0] = [str(module), str(module / 'scripts'), str(module / 'boards/de25nano/dreamcast')]
from boards.de25nano.dreamcast import signoff
from boards.de25nano.scanout import machine_findings

def memory_table(output, table):
    return signoff.fitter_ram_table((output / 'golden_top.fit.rpt').read_text(), table)

new = Path(os.environ['MVC_NATIVE']) / 'managed/combined/hps/project/output_files'
current = memory_table(new, 'Fitter RAM Summary')
logical_rows = json.dumps(sorted(row[:19] for row in current[1]), separators=(',', ':')).encode()
assert len(current[1]) == 195
assert hashlib.sha256(logical_rows).hexdigest() == '1dd2536cc25e698583f390b88a308bb57276cd3ec2262c7c17b41d2e0315cc53'
physical_columns, physical = memory_table(new, 'Fitter Physical RAM Information')
drc = (new / 'golden_top.tq.drc.signoff.rpt').read_text()
columns, warnings = machine_findings.table(drc, 'FLP-10000')
assert physical_columns == signoff.RAM_COLUMNS and columns == physical_columns + ['Waived']
assert len(physical) == 280 and len(warnings) == 143 and all(not row[-1] for row in warnings)
logical, reserved = {}, set()
for row in current[1]:
    if row[1] == 'MLAB':
        continue
    name, mode, *_ = row
    sites = row[21].split(', ')
    assert name not in logical and mode == 'M20K'
    if row[17] == '0':
        assert 'icache|validity|bank[' in name and len(sites) == 1
        reserved.update(sites)
    else:
        logical[name] = sites, int(row[17]), Decimal(row[18])
owners = signoff.reconcile_m20ks(logical, physical, warnings)
assert len(reserved) == 16 and len(owners) == 280 and reserved.isdisjoint(owners)
assert sum(int(row[1]) for row in physical) == 1839320
assert len(signoff.combined_lerp_dsps((new / 'golden_top.fit.rpt').read_text())) == 8
print(json.dumps(dict(logical=len(current[1]), physical=len(owners), reserved=len(reserved), findings=len(warnings))))
