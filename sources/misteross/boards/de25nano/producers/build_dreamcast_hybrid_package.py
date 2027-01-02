#!/usr/bin/env python3
"""Build the DE25 fes.dreamcast-hybrid Format-6 silicon bring-up core package."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import sys

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.producers.build_machine_package import Machine, SourceNotice
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401

RECIPE = 'boards/de25nano/producers/build_dreamcast_hybrid_package.py'
ABI = 'cores/fes-common/generated/fes_core.vh'
SOURCE_NOTICE = SourceNotice(
    license='GPL-3.0-or-later',
    summary=(
        'FES DE25 Dreamcast Hybrid RTL and appcore software follow the licence notices in their source files (GPL-3.0-or-later overall; board wrapper GPL-2.0-or-later).',
        'Full GNU GPL version 2 text: image/licenses/fes.ramtest/COPYING at the source revision below.',
    ),
)

CPU_CONFIG = {
    'abi': 'fes.appcore.v1',
    'slots': {
        'perf1': {
            'mode': 'exclusive',
            'routine': 'custom:dc_hybrid_presenter',
            'scanout_role': 'presenter',
        },
        'perf0': {
            'mode': 'exclusive',
            'routine': 'custom:sh4_hybrid_bringup',
        },
    },
    'binary': {
        'file': 'appcore.elf',
        'size': 1,
        'sha256': '0' * 64,
        'scratch_bytes': 524288,
        'shared_bytes': 65536,
        'jit_bytes': 4194304,
        'jit_exec_slots': ['perf0'],
    },
    'fpga_coupling': {
        'mmio_aperture': 'core-64k',
        'coherent_bytes': 262144,
        'hps_window_slice': {
            'offset': 0x02000000,
            'bytes': 32 * 1024 * 1024,
        },
    },
}

MEDIA = {
    'slots': [
        {
            'id': 'homebrew',
            'kind': 'disk',
            'transport': 'removable',
            'target_index': 0,
            'required': False,
            'hot_swap': True,
            'writable': False,
            'extensions': ['.elf', '.bin'],
            'min_bytes': 64,
            'max_bytes': 16777216,
        },
    ]
}

MACHINE = Machine(
    recipe=RECIPE,
    directory='dreamcast_hybrid',
    core_id='fes.dreamcast-hybrid',
    rom_id=None,
    name='Dreamcast Hybrid',
    version='0.1.0',
    guest_memory='hps-window',
    shell=(),
    programming_profile='de25-core-v2',
    abi_definition=ABI,
    manifest_format=6,
    abi_id='fes.core',
    abi_major=2,
    abi_minor=0,
    media=MEDIA,
    cpu=CPU_CONFIG,
    source_notice=SOURCE_NOTICE,
    appcore_sources=(
        'cores/fes-common/cpu/sh4_appcore/sh4_interp.c',
        'cores/fes-common/cpu/sh4_appcore/sh4_jit_arm64.c',
        'boards/de25nano/dreamcast_hybrid/cpu/dreamcast_hybrid_appcore.c',
    ),
    appcore_include_dirs=(
        'cores/fes-common/cpu/sh4_appcore',
        'boards/de25nano/dreamcast_hybrid/cpu',
    ),
    interfaces=(
        ('fes.video.scanout', 1, 0),
        ('fes.video.overlay', 1, 0),
        ('fes.fabric.video.display-plane', 1, 0),
        ('fes.audio.pcm-s16-stereo-48k', 1, 0),
        ('fes.input.gamepad', 1, 0),
        ('fes.storage.removable', 1, 0),
        ('fes.memory.hps-ddr', 1, 0),
        ('fes.fabric.de25-coherent-arena', 1, 0),
    ),
    descriptions={
        'default': 'DE25 Dreamcast SH-4 hybrid bring-up core: AArch64 W^X JIT SH-4 execution, real TMU0/INTC ACE5-Lite doorbell wake (LDAXR+WFE), and autonomous Tier-B coherent L3 Store Queue burst drain',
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
