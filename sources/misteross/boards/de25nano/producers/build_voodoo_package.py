#!/usr/bin/env python3
"""Build a native DE25 SST-1 replay .fcore with an optional ROM-load command stream."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import sys

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.producers.build_machine_package import Machine
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401

RECIPE = 'boards/de25nano/producers/build_voodoo_package.py'
ABI = 'cores/fes-common/generated/fes_core.vh'
MACHINE = Machine(
    recipe=RECIPE, directory='voodoo', core_id='fes.voodoo', rom_id=None,
    name='Voodoo Graphics replay', version='0.1.0', shell=(),
    programming_profile='de25-core-v2', abi_definition=ABI,
    manifest_format=6, abi_id='fes.core', abi_major=2, abi_minor=0,
    media={'slots': [{
        'id': 'replay', 'kind': 'cartridge', 'transport': 'rom-load', 'target_index': 0,
        'required': False, 'hot_swap': False, 'writable': False, 'extensions': ['.sst'],
        'min_bytes': 8, 'max_bytes': 65536,
    }]},
    interfaces=(
        ('fes.video.scanout', 1, 0), ('fes.video.overlay', 1, 0),
        ('fes.fabric.video.display-plane', 1, 0), ('fes.audio.pcm-s16-stereo-48k', 1, 0),
        ('fes.input.gamepad', 1, 0), ('fes.storage.rom-load', 1, 0),
        ('fes.memory.hps-ddr', 1, 0), ('fes.capture.de25-native', 1, 0, False),
    ),
    descriptions={'default': 'DE25 SST-1 graphics diagnostic. Draws the built-in triangle or one '
                             'uploaded register stream into FPGA LPDDR4 B with 640x480 raw capture.'},
)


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
