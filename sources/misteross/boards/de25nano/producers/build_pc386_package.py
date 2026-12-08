#!/usr/bin/env python3
"""Build the standard DE25 pc386; retain candidates and never program hardware.

The machine and its gates are in build_machine_package.py. Its memory is a
window in HPS DDR (fes.fabric.de25-hps-window), and its BIOS and VGA BIOS are
linked in the netlist, as firmware.lock pins them: the package is format 2,
with no ROM map. The pc386 lock's Yosys elaborates the machine; --cache-root
names its toolchain cache and --gpu-router the lock slot that authenticates
it. Nothing routes on a GPU.

--diagnostic ddrlat builds the 486SX with the DDR port 0 latency probe in the
CPU's place (boards/de25nano/pc386/ddrlat.py); it is never a release.
"""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"
import argparse
import importlib.util
from pathlib import Path
import sys

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.producers.build_machine_package import ABI, Machine
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401
from scripts.pc386_quartus import INTERFACES

RECIPE = 'boards/de25nano/producers/build_pc386_package.py'
# The board uses fes.computer 1.1 and exposes only the ATA disk. It adds the
# window and scanout interfaces to the shared pc386 interface set.
MACHINE = Machine(
    recipe=RECIPE, directory='pc386', core_id='fes.pc386', rom_id=None,
    name='FES pc386', version='0.1.0',
    descriptions={'486sx': 'Standard DE25 pc386: fes_i386_cpu as a 486SX (I486 = 1) with no 387, the Bochs '
                           'BIOS and LGPL VGABios, all memory in a window in HPS DDR. Development only.',
                  '486dx': 'Standard DE25 pc386: the i486DX (fes_i486dx_cpu: the 486 identity, the 387 on, '
                           '8 KiB two-way L1I, 16 KiB four-way L1D, no load forwarding), the Bochs BIOS and LGPL VGABios, all memory '
                           'in a window in HPS DDR. Development only.'},
    interfaces=tuple((name, 1, 0) for name in INTERFACES if name != 'fes.media.pc-floppy') + (
        ('fes.fabric.de25-ata-paged', 1, 0),),
    model_interfaces={'486sx': (('fes.capture.pc386-native', 1, 0, False),)},
    shell=(), abi_minor=1, gpu_router='OFF')


def _require_clean_source(root, *, identity_version=2, pinned_inputs=(RECIPE, ABI)):
    return MACHINE.require_clean_source(root)


def _authenticate_tools(root, *, cache_root=None):
    return MACHINE.authenticate(root, cache_root=cache_root)


create_build_record = MACHINE.create_build_record
manifest = MACHINE.manifest
build = MACHINE.build


DIAGNOSTICS = {'ddrlat': 'boards/de25nano/pc386/ddrlat.py'}


class Diagnostic(Machine):
    """The pc386 with a diagnostic's patch applied to its board spec each time it is loaded."""

    def __init__(self, name, root):
        path = Path(root) / DIAGNOSTICS[name]
        loaded = importlib.util.spec_from_file_location('de25_pc386_diagnostic_' + name, path)
        self.patch = importlib.util.module_from_spec(loaded)
        loaded.loader.exec_module(self.patch)
        super().__init__(
            recipe=RECIPE, directory='pc386', core_id='fes.pc386', rom_id=None,
            name='FES pc386 ' + name, version=MACHINE.version,
            descriptions={self.patch.MODEL: self.patch.DESCRIPTION}, interfaces=MACHINE.interfaces,
            model_interfaces=MACHINE.model_interfaces, shell=(), abi_minor=1, gpu_router='OFF')

    def spec(self, root):
        return self.patch.apply(super().spec(root))


def main(argv=None):
    selector = argparse.ArgumentParser(add_help=False)
    selector.add_argument('--diagnostic', choices=tuple(DIAGNOSTICS))
    selector.add_argument('--root', type=Path)
    selected, _ = selector.parse_known_args(argv)
    if selected.diagnostic is None:
        return MACHINE.main(__doc__, argv)
    argv = list(sys.argv[1:] if argv is None else argv)
    at = next(n for n, word in enumerate(argv) if word.startswith('--diagnostic'))
    del argv[at:at + (1 if '=' in argv[at] else 2)]
    Diagnostic(selected.diagnostic, selected.root or Path(__file__).resolve().parents[3]).main(__doc__, argv)


if __name__ == '__main__':
    main()
