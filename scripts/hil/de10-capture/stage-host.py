#!/usr/bin/env python3
"""Stage already built FogCast CLI/API whose build directory belongs to the selected revision."""
import argparse
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

here = Path(__file__).resolve().parent
repo = here.parents[2]
args = argparse.ArgumentParser(description=__doc__)
args.add_argument('head')
args.add_argument('binaries', type=Path)
a = args.parse_args()
source = a.binaries.resolve()
head = subprocess.check_output(['git', '-C', repo, 'rev-parse', 'HEAD'], text=True).strip()
if a.head != head or source.name != 'host-'+head[:10]:
    raise SystemExit('host build location/source revision mismatch')
files = {}
for line in (source/'host-bin.sha256').read_text().splitlines():
    m = re.fullmatch(r'([a-f0-9]{64})  (.+)', line)
    if not m:
        raise SystemExit('malformed host build receipt')
    name = Path(m[2])
    selected = (source/name).resolve()
    if selected.parent != source or selected.name in files:
        raise SystemExit('unexpected binary location or duplicate')
    files[selected.name] = m[1]
if set(files) != {'fogcast', 'fogcast-api'}:
    raise SystemExit('expected exactly two sealed host binaries')
with tempfile.TemporaryDirectory(dir=here, prefix='.stage-') as temporary:
    stage = Path(temporary)
    for name, expected in files.items():
        shutil.copy2(source/name, stage/name)
        with (stage/name).open('rb') as f:
            if not os.access(stage/name,os.X_OK) or hashlib.file_digest(f, 'sha256').hexdigest() != expected:
                raise SystemExit('host binary digest or mode mismatch')
    (stage/'host-bin.sha256').write_text(''.join(d+'  '+n+'\n' for n,d in sorted(files.items())))
    (stage/'host-source-commit').write_text(head+'\n')
    (here/'host-source-commit').unlink(missing_ok=True)
    for name in (*files, 'host-bin.sha256','host-source-commit'):
        (stage/name).replace(here/name)
print('private host and CLI validated for',head)
