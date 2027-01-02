#!/usr/bin/env python3
"""Build the DE25 managed board-SDRAM tester; never program hardware."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import sys

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.producers.build_machine_package import ABI, Machine, SourceNotice
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401

RECIPE = 'boards/de25nano/producers/build_ramtest_package.py'
SOURCE_NOTICE = SourceNotice(
    license='GPL-2.0-or-later',
    summary=(
        'FES DE25 RAM Tester RTL is licensed under GPL-2.0-or-later (recipients may choose GPL version 2 or a later version).',
        'Full GNU GPL version 2 text: image/licenses/fes.ramtest/COPYING at the source revision below.',
    ),
)
MACHINE = Machine(
    recipe=RECIPE, directory='ramtest_managed', core_id='fes.ramtest', rom_id=None,
    name='RAM Tester', version='1.0.0', interfaces=(),
    source_notice=SOURCE_NOTICE,
    descriptions={'sdram': 'DE25 128 MiB board SDRAM test; both LPDDR banks are not tested',
                  'sdram100c2': 'DE25 128 MiB board SDRAM test at 100 MHz, CAS 2; both LPDDR banks are not tested',
                  'sdram100c3': 'DE25 128 MiB board SDRAM test at 100 MHz, CAS 3; both LPDDR banks are not tested',
                  'sdram133c3': 'DE25 128 MiB board SDRAM test at 133.333 MHz, CAS 3; both LPDDR banks are not tested',
                  'sweep100c2': 'DE25 board SDRAM read-window sweep at 100 MHz, CAS 2; diagnostic, not for cores',
                  'sweep100c3': 'DE25 board SDRAM read-window sweep at 100 MHz, CAS 3; diagnostic, not for cores',
                  'sweep112c3': 'DE25 board SDRAM read-window sweep at 112 MHz, CAS 3; diagnostic, not for cores',
                  'fixed126c3': 'DE25 board SDRAM at 126 MHz, CAS 3, fixed capture phase; diagnostic, not for cores'})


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
