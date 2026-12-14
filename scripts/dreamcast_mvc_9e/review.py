"""Report identities and sense checks shared by the fitted proof."""
from collections import Counter
from decimal import Decimal
import eq
import reset76
from probe import *

def check(condition, reason):
    if not condition:
        raise ValueError(reason)

def reports(group, task):
    root = B / group / task
    data = json.loads((root / 'receipt.json').read_text())
    folder = root / 'reports'
    check(data['exit']==0 and data['tool']==sha(tool)==sha(tool.with_name('quartus')), 'native tool '+task)
    if task != 'eda':
        check(len(data['collector']) == 64, 'missing collector identity '+task)
    check(data['reports']==inv(folder) and data['reports'], 'raw files '+task)
    return folder

def reset(path):
    findings=mf.table(q,'TMC-20602')[1]
    check([tuple(row) for row in findings if row[0] in (rr.P,rr.PD)]==[reset76.COMBINED_DRC], 'reset placement')
    return reset76.inspect(path,wide_pending=True,wide_layout=reset76.COMBINED_LAYOUT,hps_only=True)
