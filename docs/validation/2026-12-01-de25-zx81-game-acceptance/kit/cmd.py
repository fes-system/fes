#!/usr/bin/env python3
"""cmd.py DIR 'json' ['json'...]: append commands to DIR/commands.jsonl, wait for their acks, print them."""
import json, sys, time
from pathlib import Path
d = Path(sys.argv[1]); cmds, acks = d/'commands.jsonl', d/'acks.jsonl'
n0 = len(cmds.read_text().splitlines()) if cmds.exists() else 0
with cmds.open('a') as f:
    for a in sys.argv[2:]: json.loads(a); f.write(a + '\n')
want = n0 + len(sys.argv) - 2
while True:
    got = [json.loads(l) for l in acks.read_text().splitlines()] if acks.exists() else []
    if got and got[-1]['n'] >= want: break
    time.sleep(0.2)
for g in got:
    if g['n'] > n0: print(json.dumps(g))
