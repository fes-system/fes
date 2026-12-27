#!/usr/bin/env python3
"""The Verilator lint configuration simulation builds pass after their sources.

sim/verilator-5054.vlt waives, file by file or signal by signal, lint that
Verilator 5.054 raises on code 5.032 accepted. Older releases reject a
configuration naming a rule they do not know, so the file goes only to a
Verilator that knows all of RULES. A core family keeps the waivers of its own
sources in cores/fes-<family>/sim/verilator-5054.vlt. Run as a script, it prints the arguments
for the Makefile.
"""
from __future__ import annotations

import functools
import os
from pathlib import Path
import shlex
import shutil
import subprocess
import sys

# Fleet hosts queue Verilator compiles; --version probes stay unleased.
try:
    from scripts import verilator_tools as _verilator_lease  # noqa: F401
except ImportError:
    _verilator_lease = None

ROOT = Path(__file__).resolve().parents[1]
CONFIG = ROOT / 'sim/verilator-5054.vlt'
RULES = ('PROCASSINIT', 'SIMILARNAME', 'UNOPTPUBLIC', 'ALWNEVER', 'UNDRIVEN', 'MULTIDRIVEN')


@functools.cache
def lint_config(verilator: str = 'verilator') -> tuple[str, ...]:
    probe = [verilator, *(f'-Wno-{rule}' for rule in RULES), '--version']
    known = subprocess.run(probe, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0
    return (str(CONFIG), *map(str, sorted(ROOT.glob('cores/fes-*/sim/verilator-5054.vlt')))) if known else ()


def path_env(scratch: Path, base_env: dict[str, str] | None = None) -> dict[str, str]:
    """Environment whose `verilator` on PATH applies lint_config without modifying sealed child scripts."""
    env = dict(os.environ if base_env is None else base_env)
    real = shutil.which('verilator', path=env.get('PATH'))
    if not real:
        return env
    flags = lint_config(real)
    if not flags:
        return env
    bin_dir = Path(scratch) / '.verilator-bin'
    bin_dir.mkdir(parents=True, exist_ok=True)
    wrapper = bin_dir / 'verilator'
    quoted = ' '.join(shlex.quote(flag) for flag in flags)
    wrapper.write_text(f'#!/bin/sh\nexec {shlex.quote(real)} {quoted} "$@"\n')
    wrapper.chmod(0o755)
    companion = Path(real).resolve().with_name('verilator_bin')
    link = bin_dir / 'verilator_bin'
    if companion.is_file() and not link.exists():
        link.symlink_to(companion)
    env['PATH'] = f'{bin_dir}{os.pathsep}{env.get("PATH", "")}'
    return env


if __name__ == '__main__':
    print(' '.join(lint_config(*sys.argv[1:2])))
