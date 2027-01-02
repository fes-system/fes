#!/usr/bin/env python3
"""Run the i386 CPU's lockstep suites with the simulation compiler CI pins.

The same suites a sealer takes its evidence from, in a size a CI runner can
finish: test_fes_i386_lockstep.py (the directed cases and random programs of
the 386 with its 387) and test_fes_i486_lockstep.py (the 486 cases at both CPU
identities and random programs at the 486SX's). The corpus taken from a real
386 stays with the sealer's own run: it is large, and its download needs
GitHub's API, whose unauthenticated limit a CI runner shares. The suites here
need no toolchain cache: the compiler is the `verilator` named here, which
must be a scripts/ci_verilator.sh install of the revision the i386 lock pins.
Its path is not authenticated and the run is not the default suite, so no
sealer accepts the reports this leaves in build/sim.

The pinned oracle (Bochs) is fetched on first use.
"""
from __future__ import annotations

import argparse
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
from unittest import mock

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from scripts import i386_verilator, lockfile
from scripts import test_fes_i386_lockstep as i386
from scripts import test_fes_i486_lockstep as i486

ROOT = Path(__file__).resolve().parents[1]
# Per tier: seeds, then programs a seed of the random, protected-mode, task,
# debug and undefined sets. The full tier is the suites' own sizes.
TIERS = {'smoke': (2, 200, 100, 50, 50, 50), 'full': (16, 2000, 500, 250, 250, 250)}


def compiler(name: str) -> i386_verilator.LockedVerilator:
    """name's Verilator, which must be built from the i386 lock's commit."""
    found = shutil.which(name)
    if found is None:
        raise i386_verilator.VerilatorError(f'no Verilator: {name}')
    path = Path(found).resolve()
    commit = lockfile.load_lock(ROOT / i386_verilator.LOCK)['verilator'].commit
    marker = path.parents[1] / 'source-revision'
    built = marker.read_text().strip() if marker.is_file() else None
    if built != commit:
        raise i386_verilator.VerilatorError(f'{path} is built from {built or "an unknown revision"}, the i386 lock pins '
                                            f'{commit}; build it with scripts/ci_verilator.sh')
    environment = {key: value for key, value in os.environ.items() if key != 'VERILATOR_ROOT'}
    version = subprocess.run([str(path), '--version'], env=environment, capture_output=True, text=True, check=True)
    return i386_verilator.LockedVerilator(path=path, commit=commit, version=version.stdout.strip(),
                                          sha256=hashlib.sha256(path.read_bytes()).hexdigest(),
                                          install='not authenticated')


def run(suite, verilator: i386_verilator.LockedVerilator, arguments: list[str]) -> int:
    with mock.patch.object(i386_verilator, 'locate', return_value=verilator), \
            mock.patch.object(sys, 'argv', [suite.__file__, *arguments]):
        return suite.main()


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--tier', choices=tuple(TIERS), default='full')
    parser.add_argument('--verilator', default='verilator')
    args = parser.parse_args(argv)
    try:
        verilator = compiler(args.verilator)
    except i386_verilator.VerilatorError as error:
        print('i386 simulation:', error, file=sys.stderr)
        return 2
    seeds, *programs = TIERS[args.tier]
    sizes = ['--random-seeds', str(seeds)]
    for option, count in zip(('random', 'pm', 'task', 'debug', 'undefined'), programs):
        sizes += [f'--{option}-programs', str(count)]
    with tempfile.TemporaryDirectory() as directory:
        # A corpus of no files, so that the suite runs everything else. Its own
        # --download would fetch the corpus too, so the oracle comes first.
        i386.oracle.link_inputs(os.cpu_count() or 2, download=True)
        (Path(directory) / 'revocation_list.txt').touch()
        results = [run(i386, verilator, ['--corpus', directory, *sizes]),
                   run(i486, verilator, ['--download', *sizes])]
    return max(results)


if __name__ == '__main__':
    raise SystemExit(main())
