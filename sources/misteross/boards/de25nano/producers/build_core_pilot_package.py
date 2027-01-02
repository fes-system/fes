#!/usr/bin/env python3
"""Build the DE25 fes.core 2.0 Format 6 multi-media pilot package; never program hardware."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import sys

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.producers.build_machine_package import Machine, SourceNotice
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401

RECIPE = 'boards/de25nano/producers/build_core_pilot_package.py'
ABI = 'cores/fes-common/generated/fes_core.vh'
SOURCE_NOTICE = SourceNotice(
    license='GPL-2.0-or-later',
    summary=(
        'FES DE25 Core Pilot RTL is licensed under GPL-2.0-or-later (recipients may choose GPL version 2 or a later version).',
        'Full GNU GPL version 2 text: image/licenses/fes.ramtest/COPYING at the source revision below.',
    ),
)

MEDIA = {
    'slots': [
        {
            'id': 'cartridge',
            'kind': 'cartridge',
            'transport': 'rom-load',
            'target_index': 0,
            'required': False,
            'hot_swap': False,
            'writable': False,
            'extensions': ['.bin'],
            'min_bytes': 16,
            'max_bytes': 16384,
        },
        {
            'id': 'disk',
            'kind': 'disk',
            'transport': 'removable',
            'target_index': 1,
            'required': False,
            'hot_swap': True,
            'writable': False,
            'extensions': ['.img'],
            'min_bytes': 16,
            'max_bytes': 16384,
        },
    ]
}

MACHINE = Machine(
    recipe=RECIPE,
    directory='core_pilot',
    core_id='fes.core-pilot',
    rom_id=None,
    name='Core Pilot',
    version='1.0.0',
    guest_memory='bram',
    shell=(),
    programming_profile='de25-core-v2',
    abi_definition=ABI,
    manifest_format=6,
    abi_id='fes.core',
    abi_major=2,
    abi_minor=0,
    media=MEDIA,
    source_notice=SOURCE_NOTICE,
    interfaces=(
        ('fes.video.scanout', 1, 0),
        ('fes.video.overlay', 1, 0),
        ('fes.fabric.video.display-plane', 1, 0),
        ('fes.audio.pcm-s16-stereo-48k', 1, 0),
        ('fes.input.gamepad', 1, 0),
        ('fes.storage.rom-load', 1, 0),
        ('fes.storage.removable', 1, 0),
    ),
    descriptions={
        'default': 'DE25 fes.core 2.0 Format 6 pilot core: unit-0 rom-load, unit-1 removable hot-swap, overlay, gamepad, 48 kHz audio',
    },
)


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
