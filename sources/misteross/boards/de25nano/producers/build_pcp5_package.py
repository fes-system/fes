#!/usr/bin/env python3
"""Build the DE25 fes.pcp5; retain candidates and never program hardware.

The machine is the lean DE25 AT motherboard with the executable P5 CPU
(boards/de25nano/pcp5/build.py) at the 61.437908 MHz bring-up clock. Its
memory is a window in HPS DDR (fes.fabric.de25-hps-window) and its BIOS and
VGA BIOS are linked in the netlist, as firmware.lock pins them: the package is
format 2, with no ROM map. The machine and its gates are build_machine_package.py's;
the signoff findings are pc386's reviewed bases plus the P5's advisories
(pcp5/signoff_bases.py). --cache-root names the pc386 lock's toolchain cache
and --gpu-router the lock slot that authenticates its Yosys. Nothing routes on
a GPU.

The package has one model and is sealed at fitter seed 2, the seed of the
reviewed 7c1149083 bring-up fit, unless --seed names another.
"""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import sys

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.producers.build_machine_package import ABI, Machine
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401
from scripts.pc386_quartus import INTERFACES

RECIPE = 'boards/de25nano/producers/build_pcp5_package.py'
SEED = 2
MACHINE = Machine(
    recipe=RECIPE, directory='pcp5', core_id='fes.pcp5', rom_id=None,
    name='FES pcp5', version='0.1.0',
    descriptions={'pcp5': 'DE25 Pentium-class PC: the P5 CPU (U/V integer pipes, x87, L1 caches and paging) on the '
                          'lean pc386 AT motherboard (no EMS board or floppy controller) at the 61.44 MHz bring-up '
                          'clock, the Bochs BIOS and LGPL VGABios, all memory in a window in HPS DDR. '
                          'Development only.'},
    interfaces=tuple((name, 1, 0) for name in INTERFACES if name != 'fes.media.pc-floppy') + (
        ('fes.fabric.de25-ata-paged', 1, 0), ('fes.capture.pc386-native', 1, 0, False)),
    shell=(), abi_minor=1, gpu_router='OFF')
# One package: the seal plan names it by its core ID alone (fes.pcp5, the slug
# de25_pc386_smoke.py requires), and --model selects the machine's one model.
MODELS = ()


def _require_clean_source(root, *, identity_version=2, pinned_inputs=(RECIPE, ABI)):
    return MACHINE.require_clean_source(root)


def _authenticate_tools(root, *, cache_root=None):
    return MACHINE.authenticate(root, cache_root=cache_root)


def create_build_record(*arguments, seed=SEED, **keywords):
    return MACHINE.create_build_record(*arguments, seed=seed, **keywords)


manifest = MACHINE.manifest
build = MACHINE.build


def main(argv=None):
    argv = list(sys.argv[1:] if argv is None else argv)
    if not any(argument == '--seed' or argument.startswith('--seed=') for argument in argv):
        argv += ['--seed', str(SEED)]
    MACHINE.main(__doc__, argv)


if __name__ == '__main__':
    main()
