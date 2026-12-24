#!/usr/bin/env python3
"""Print the DE25 kit-software base folder that fits a source checkout.

usage: de25_sw_base.py SOURCE_CHECKOUT [BASES_FOLDER]

kit_software.py accepts a base only if its kernel was built from exactly the
kernel source record of the checkout (image/kernel/de25-platform/source.json).
Heads with different records are in flight at the same time, so the bases are
kept side by side as managed-factory-* and the head's own record picks one.
Exit 1 if none fits: that head's kernel needs a base of its own first.
Keep this file next to an installed copy of hil-de25-core.sh.
"""
import hashlib
import json
from pathlib import Path
import sys

RECORD = 'image/kernel/de25-platform/source.json'
BASES = Path('/home/deano/hil-assets/de25-kit-software-base')


def select(source, bases=BASES):
    record = (Path(source) / RECORD).read_bytes()
    wanted = json.loads(record)
    found = sorted(path for path in Path(bases).glob('managed-factory-*') if path.is_dir())
    for path in found:
        if json.loads((path / 'kernel/kernel-build.json').read_text()).get('suppliers') == wanted:
            return path
    raise ValueError(f'no DE25 base in {bases} was built from the kernel record this head wants: {RECORD} '
                     f'sha256 {hashlib.sha256(record).hexdigest()}, kernel_revision {wanted.get("kernel_revision")}, '
                     f'patch_sha256 {wanted.get("patch_sha256")}; '
                     f'looked at: {", ".join(path.name for path in found) or "none"}')


if __name__ == '__main__':
    try:
        print(select(*sys.argv[1:3]))
    except (OSError, ValueError, TypeError) as error:
        sys.exit(f'de25_sw_base: {error}')
