"""Owner-kernel source identity, shared by the kernel producer and every image build.

Standard library only, with no import-time side effects: scripts/build.py imports
this as __main__ before native_dev, so it must not touch sys.path or load an
image builder.
"""
from __future__ import annotations

import hashlib
import json
from pathlib import Path
import stat
import subprocess

PROFILE = 'image/kernel/de25-platform'
DRIVER = 'image/kernel/de25-dma'
PERSISTENT_SHELL_CONTRACT = 'de25-hdmi-pr-shell-v1'


def _regular(path):
    path = Path(path)
    if not stat.S_ISREG(path.lstat().st_mode):
        raise ValueError(f'expected a regular, non-symlink file: {path}')
    return path


def _digest(path):
    value = hashlib.sha256()
    with Path(path).open('rb') as stream:
        for block in iter(lambda: stream.read(8 << 20), b''):
            value.update(block)
    return value.hexdigest()


def source_digests(source):
    """Digest the committed owner-kernel platform and driver files, by repository path."""
    source = Path(source)
    names = subprocess.run(['git', '-C', str(source), 'ls-files', '-z', '--', PROFILE, DRIVER],
                           check=True, capture_output=True).stdout.decode().split('\0')
    return {name: _digest(source / name) for name in sorted(filter(None, names))}


def kernel_matches_tree(directory, root):
    """Refuse an owner kernel whose recorded driver/platform sources differ from this tree.

    The kernel producer writes inputs.json beside kernel-build.json. Its source_sha256 must
    equal source_digests(root) and its revision must be the one kernel-build.json records.
    A kernel built before a runtime/kernel ABI change (for example OWNER_WINDOW_REAP) is
    refused here, at image build, instead of failing on the kit.
    """
    directory, root = Path(directory), Path(root)
    record = json.loads(_regular(directory / 'kernel-build.json').read_text())
    try:
        inputs = json.loads(_regular(directory / 'inputs.json').read_text())
    except (OSError, ValueError) as error:
        raise ValueError('owner kernel lacks its producer inputs.json; rebuild it from this tree') from error
    if inputs.get('fes_revision') != record.get('fes_revision'):
        raise ValueError('owner kernel inputs.json and kernel-build.json name different revisions')
    recorded = inputs.get('source_sha256')
    if not isinstance(recorded, dict):
        raise ValueError('owner kernel inputs.json lacks source digests')
    current = source_digests(root)
    if recorded != current:
        changed = sorted(name for name in set(recorded) | set(current) if recorded.get(name) != current.get(name))
        raise ValueError('owner kernel driver sources differ from this tree: ' + ', '.join(changed[:8])
                         + (' ...' if len(changed) > 8 else ''))
    if (record.get('static_expansion_enabled') is not True or
            record.get('hdmi_pr_shell_contract') != PERSISTENT_SHELL_CONTRACT or
            inputs.get('static_expansion_enabled') is not True):
        raise ValueError(
            'owner kernel lacks persistent HDMI+PR shell capability '
            '(de25-hdmi-pr-shell-v1); rebuild with de25_kernel_platform.py'
        )
    return record
