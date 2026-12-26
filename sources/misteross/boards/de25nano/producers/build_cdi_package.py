#!/usr/bin/env python3
"""Build the standard DE25 CD-i 490; retain candidates and never program hardware.

The machine and its gates are in build_machine_package.py. The 490's ROMs
are not part of the package: the system ROM and the FMV board's ROM are
uploaded at launch as one 640 KiB image. The disc is the runtime's CD
service on unit 3 (fes.media.atapi-cd, with no ATA disk), so the endpoint
answers fes.computer 1.1. The player has no keyboard, but the runtime's
standard shell requires one, so the mailbox reports it and the core ignores
it. Until the pointer interface exists there are no gamepad ports.
"""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import sys

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.producers.build_machine_package import ABI, Machine
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401

RECIPE = 'boards/de25nano/producers/build_cdi_package.py'
MACHINE = Machine(
    recipe=RECIPE, directory='cdi', core_id='fes.cdi', rom_id='cdi-firmware',
    name='CD-i 490', version='0.1.0',
    descriptions={
        'cdi490': 'Standard DE25 Philips CD-i 490 with its Digital Video board, uploaded 640 KiB '
                  'system and FMV firmware, board SDRAM and a CD drive served from HPS DDR'},
    shell=('fes.video.fixed-720p60', 'fes.keyboard.hid', 'fes.audio.pcm-s16-stereo-48k', 'fes.video.session-display',
           'fes.fabric.video.display-plane'),
    interfaces=(('fes.memory.hps-ddr', 1, 0), ('fes.media.atapi-cd', 1, 0),
                ('fes.capture.de25-native', 1, 0, False)),
    abi_minor=1)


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
