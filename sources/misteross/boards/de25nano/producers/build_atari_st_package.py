#!/usr/bin/env python3
"""Build the standard DE25 Atari 520ST; retain candidates and never program hardware.

The machine and its gates are in build_machine_package.py. The user's TOS is
not part of the package: it is uploaded at launch.
"""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import sys

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.producers.build_machine_package import ABI, Machine, SourceNotice
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401

RECIPE = 'boards/de25nano/producers/build_atari_st_package.py'
SOURCE_NOTICE = SourceNotice(
    license='GPL-3.0-or-later',
    summary=(
        'FES Atari ST RTL follows the licence notices in its source files (GPL-3.0-or-later overall).',
        'Includes FX68K 68000 (Jorge Cwik, GPL-3.0-or-later, https://github.com/ijor/fx68k commit 0602ee4627b10f301298f2673d826cdd6baa9327).',
        'Includes YM2149 volume tables from Hatari v2.5.0 (GPL-2.0-or-later; data measured by Paulo Simoes, Copyright 2012 Paulo Simoes).',
        'User TOS or EmuTOS firmware is uploaded at launch and is not part of this package.',
    ),
    licences=(
        ('FX68K (GPL-3.0-or-later)', 'cores/fes-common/rtl/fx68k/LICENSE'),
        ('Hatari YM2149 volume table (GPL-2.0-or-later)', 'cores/fes-atari-st/data/GPL-2.0.txt'),
    ),
    provenance=(
        ('FX68K upstream provenance', 'cores/fes-common/rtl/fx68k/source.json'),
        ('Hatari YM2149 provenance', 'cores/fes-atari-st/data/source.json'),
    ),
)
MACHINE = Machine(
    recipe=RECIPE, directory='atari-st', core_id='fes.atari-st', rom_id='atari-st-firmware',
    name='Atari 520ST', version='1.0.0',
    descriptions={
        '520st': 'Standard DE25 Atari 520ST with uploaded 192 KiB firmware, board SDRAM, '
                 'a writable variable-geometry floppy and a relative mouse'},
    interfaces=(('fes.mouse.relative', 1, 0), ('fes.media.atari-st-floppy', 1, 0),
                ('fes.media.atari-st-floppy-write', 1, 0), ('fes.media.atari-st-floppy-geometry', 1, 0),
                ('fes.memory.hps-ddr', 1, 0), ('fes.capture.de25-native', 1, 0, False)),
    source_notice=SOURCE_NOTICE)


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
