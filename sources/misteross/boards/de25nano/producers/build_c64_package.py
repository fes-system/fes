#!/usr/bin/env python3
"""Build the standard DE25 Commodore 64; retain candidates and never program hardware.

The machine and its gates are in build_machine_package.py. The user's BASIC,
KERNAL, character and 1541 ROMs are not part of the package: they are
uploaded at launch as one 36 KiB image.
"""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import sys

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.producers.build_machine_package import ABI, Machine, SourceNotice
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401

RECIPE = 'boards/de25nano/producers/build_c64_package.py'
CPU6502_NOTICE = (
    'verilog-6502 (Arlet Ottens)\n'
    'verilog model of 6502 CPU.\n'
    '\n'
    '(C) Arlet Ottens, <arlet@c-scape.nl>\n'
    '\n'
    'Feel free to use this code in any project (commercial or not), as long as you\n'
    'keep this message, and the copyright notice. This code is provided "as is",\n'
    'without any warranties of any kind.'
)
SOURCE_NOTICE = SourceNotice(
    license='GPL-3.0-or-later',
    summary=(
        'FES Commodore 64 RTL follows the licence notices in its source files (GPL-3.0-or-later overall).',
        'Includes verilog-6502 (Arlet Ottens, https://github.com/Arlet/verilog-6502 commit e930327ffecc5062bfce70bbcfba2bbfa6de6e4c).',
        'Includes reSID-derived SID RTL (Dag Lem, GPL-2.0-or-later) and VICE 3.10-derived CIA RTL (GPL-2.0-or-later).',
        'User BASIC, KERNAL, character and 1541 ROMs are uploaded at launch and are not part of this package.',
    ),
    licences=(
        ('reSID-derived SID (GPL-2.0-or-later)', 'cores/fes-c64/rtl/c64_sid.COPYING'),
        ('VICE-derived CIA (GPL-2.0-or-later)', 'cores/fes-c64/rtl/c64_cia.COPYING'),
    ),
    provenance_links=(
        ('verilog-6502 notes and provenance', 'cores/fes-common/rtl/cpu6502/README.md'),
    ),
    inline_notices=(CPU6502_NOTICE,),
    extra_verified=('cores/fes-common/rtl/cpu6502/cpu6502.v',),
)
MACHINE = Machine(
    recipe=RECIPE, directory='c64', core_id='fes.c64', rom_id='c64-firmware',
    name='Commodore 64', version='1.1.0',
    descriptions={
        'c64': 'Commodore 64 or 64C for PAL, NTSC, early NTSC or PAL-N by setting, with uploaded 36 KiB '
               'firmware, a native 1541 and a D64 in board SDRAM'},
    abi_minor=1,
    interfaces=(('fes.media.c64-disk', 1, 0),
                ('fes.persistence.words', 1, 0),
                ('fes.machine.model', 1, 0),
                ('fes.memory.hps-ddr', 1, 0),
                ('fes.capture.de25-native', 1, 0, False)),
    guest_memory='fabric-bram',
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
