"""Audit the new placement's native path coverage and clock-domain identities."""
import csv
from collections import Counter
import hashlib
from itertools import product
from decimal import Decimal
import json
from pathlib import Path
import os

root = Path(os.environ['B']) / 'proof3'
bus = 'dreamcast_guest|fabric_pll|machine_pll_outclk1'
cpu = bus[:-1] + '0'
models = ('Slow fix4 100C Model', 'Slow fix4 0C Model', 'Slow fix4a 0C Model', 'Fast fix4 0C Model')
kinds = ('setup','hold')

def digest(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()

def verified_report(task, report):
    parent = root / task
    proof = json.loads((parent / 'receipt.json').read_bytes())
    folder = parent / 'reports'
    assert proof['exit'] == 0 and proof['reports'] == {p.name:digest(p) for p in folder.iterdir()}
    assert len(proof['collector']) == 64
    with (folder / report).open() as stream:
        return list(csv.reader(stream, delimiter='\t'))

def margin(number):
    value = Decimal(number)
    assert value.is_finite() and value >= 0
    return value

def path(a,z,detail):
    points=detail.split(';')
    assert points[0]==a and points[-1]==z and len(points)>=4
    if z.endswith('~reg0'):
        assert points[-2].startswith(tuple(z.removesuffix('~reg0') + '|port' + bus for bus in ('a','b'))),(a,z,points[-2])
    else:
        assert points[-2].startswith(z + '|'),(a,z,points[-2])

directed = verified_report('directed','paths.tsv')
srcs = set(Path(__file__).with_name('extra.txt').read_text().splitlines())
assert len(srcs)==60
clocks={}
seen=[]
margins=[]
for row in directed:
    if row[0]=='clock':
        _, name, clk = row
        assert name in srcs and name not in clocks
        clocks[name]=clk
        continue
    model,name,side,kind,a,z,fc,tc,slack,detail=row
    assert side in {'from','to'} and (a if side=='from' else z)==name
    assert (fc if side=='from' else tc)==clocks[name]
    seen.append((model,name,side,kind))
    margins.append(margin(slack))
    path(a,z,detail)
assert set(clocks)==srcs
assert Counter(seen)==Counter(product(models,srcs,('from','to'),kinds))
print('Directed',len(seen),min(margins))
rows = verified_report('links','pairs.tsv')
pairs = [tuple(row.split('\t')) for row in Path(__file__).with_name('pairs.txt').read_text().splitlines()]
assert len(pairs)==len(set(pairs))==35
seen=[]
margins=[]
for tag,*row in rows:
    if tag!='path': continue
    model,role,name,kind,a,z,fc,tc,slack,detail=row
    if role!='paired':continue
    index=int(name)
    assert pairs[index]==(a,z)
    assert fc in (bus,cpu) and tc in (bus,cpu)
    path(a,z,detail)
    seen.append((model,kind,index))
    margins.append(margin(slack))
assert Counter(seen)==Counter(product(models,kinds,range(len(pairs))))
print('Paired',len(seen),min(margins))
