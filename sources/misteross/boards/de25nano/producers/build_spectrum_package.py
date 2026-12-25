#!/usr/bin/env python3
"""Build the standard DE25 ZX Spectrum; retain candidates and never program hardware.

The machine and its gates are in build_machine_package.py. The user's ROM is
not part of the package: it is uploaded at launch.
"""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import sys

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.producers.build_machine_package import ABI, Machine
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401

RECIPE = 'boards/de25nano/producers/build_spectrum_package.py'
MACHINE = Machine(
    recipe=RECIPE, directory='spectrum', core_id='fes.spectrum', rom_id='spectrum-firmware',
    name='ZX Spectrum', version='1.1.0',
    descriptions={
        'spectrum': 'ZX Spectrum 48K, 128K/+2, +2A/+3 or Pentagon 128 by setting, with uploaded firmware, board '
                    'SDRAM, a PZX cassette, a uPD765A +3 disk drive and a Beta 128 TR-DOS drive'},
    abi_minor=1,
    # As on DE10, the cassette unit also runs snapshot restore streams and the
    # optional interfaces name each model's formats: the +2A/+3 reads the disk
    # unit under +3DOS and the Pentagon under TR-DOS.
    interfaces=(('fes.media.spectrum-tape', 2, 0),
                ('fes.media.spectrum-disk', 1, 0),
                ('fes.media.spectrum-disk-plus3', 1, 0, False),
                ('fes.media.spectrum-disk-trdos', 1, 0, False),
                ('fes.media.spectrum-snapshot', 1, 0, False),
                ('fes.media.spectrum-snapshot-128', 1, 0, False),
                ('fes.media.spectrum-snapshot-plus3', 1, 0, False),
                ('fes.persistence.words', 1, 0),
                ('fes.machine.model', 1, 0),
                ('fes.memory.hps-ddr', 1, 0),
                ('fes.capture.de25-native', 1, 0, False)))


def _require_clean_source(root, *, identity_version=2, pinned_inputs=(RECIPE, ABI)):
    return MACHINE.require_clean_source(root)


def _authenticate_tools(root, *, cache_root=None):
    return MACHINE.authenticate(root)


create_build_record = MACHINE.create_build_record
manifest = MACHINE.manifest
build = MACHINE.build


def main(argv=None):
    MACHINE.main(__doc__, argv)


if __name__ == '__main__':
    main()
