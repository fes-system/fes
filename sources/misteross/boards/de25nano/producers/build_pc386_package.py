#!/usr/bin/env python3
"""Build the standard DE25 pc386; retain candidates and never program hardware.

The machine and its gates are in build_machine_package.py. Its memory is a
window in HPS DDR (fes.fabric.de25-hps-window), and its BIOS and VGA BIOS are
linked in the netlist, as fes_at/roms.lock pins them. The package is format 2,
with no ROM map. The pc386 lock's Yosys elaborates the machine; --cache-root
names its toolchain cache and --gpu-router the lock slot that authenticates
it. Nothing routes on a GPU.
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

RECIPE = 'boards/de25nano/producers/build_pc386_package.py'


class Pc386Machine(Machine):
    def selected_spec(self, root, fes_bios):
        # Both registered 486 models link the same ROM pair.
        spec = super().selected_spec(root, fes_bios=True)
        spec.SOURCES.update({
            'sources/misteross/scripts/build_pc386_firmware.py',
            'sources/misteross/scripts/test_fes_i386_test386.py',
        })
        return spec


# The board uses fes.computer 1.1 with demand-paged ATA and AT floppy drives.
# It adds the paged-ATA and optional native-capture interfaces to the shared
# pc386 interface set.
MACHINE = Pc386Machine(
    recipe=RECIPE, directory='pc386', core_id='fes.pc386', rom_id=None,
    name='FES pc386', version='0.1.0',
    descriptions={'486sx': 'Standard DE25 pc386: fes_i386_cpu as a 486SX (I486 = 1) with no 387, the Bochs '
                           'BIOS and LGPL VGABios, all memory in a window in HPS DDR. Development only.',
                  '486dx': 'Standard DE25 pc386: the i486DX (fes_i486dx_cpu: the 486 identity, the 387 on, '
                           '8 KiB two-way L1I, 16 KiB four-way L1D, no load forwarding), the Bochs BIOS and LGPL VGABios, all memory '
                           'in a window in HPS DDR. Development only.'},
    interfaces=tuple((name, 1, 0) for name in INTERFACES) + (
        ('fes.fabric.de25-ata-paged', 1, 0), ('fes.capture.pc386-native', 1, 0, False)),
    shell=(), abi_minor=1, gpu_router='OFF')


def _require_clean_source(root, *, identity_version=2, pinned_inputs=(RECIPE, ABI)):
    return MACHINE.require_clean_source(root)


def _authenticate_tools(root, *, cache_root=None):
    return MACHINE.authenticate(root, cache_root=cache_root)


create_build_record = MACHINE.create_build_record
manifest = MACHINE.manifest
build = MACHINE.build


def main(argv=None):
    MACHINE.main(__doc__, argv)


if __name__ == '__main__':
    main()
