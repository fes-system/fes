#!/usr/bin/env python3
import re,sys
from pathlib import Path
lines=[line for line in Path(sys.argv[1]).read_text().splitlines() if re.search(r'\bKIT B (FREE|IN USE|HELD|HOLD|CLAIMED|RESTORE_INCOMPLETE)\b',line)]
full=r'([a-f0-9]{64})(?![a-f0-9])'
def identities(line):
    image=re.search(r'\b(?:image|OS)\s+(?:good\s+)?'+full,line)
    bundle=re.search(r'\b(?:bundle|overlay)\s+'+full,line)
    return (image[1],bundle[1]) if image and bundle else None
if not lines or 'KIT B FREE' not in lines[-1]: raise SystemExit('latest state is not free')
result=identities(lines[-1])
if not result:
    if len(lines)<3 or 'baseline restored' not in lines[-1] or 'KIT B IN USE' not in lines[-2]:
        raise SystemExit('latest FREE does not identify its restore')
    image=re.search(r'\bimage good ([a-f0-9]{8,64})\b',lines[-2])
    bundle=re.search(r'\bsw active ([a-f0-9]{8,64})\b',lines[-2])
    ticket=r'\blander-hilq B fes#(\S+) @ ([a-f0-9]+)\b'
    owner_a,owner_b=(re.search(ticket,s) for s in lines[-2:])
    if not (image and bundle and owner_a and owner_b and owner_a.groups()==owner_b.groups()):
        raise SystemExit('abbreviated restore is not bound to the preceding claim')
    for line in reversed(lines[:-2]):
        if 'KIT B FREE' in line:
            result=identities(line)
            if result: break
    if not result or not result[0].startswith(image[1]) or not result[1].startswith(bundle[1]):
        raise SystemExit('last full named baseline disagrees with current restore')
print(*result)
