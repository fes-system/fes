#!/usr/bin/env python3
"""Build the DE25 fes.appcore-bench Format 6 hybrid reference & Tier B latency benchmark package."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import sys

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.producers.build_machine_package import Machine, SourceNotice
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401

RECIPE = 'boards/de25nano/producers/build_appcore_bench_package.py'
ABI = 'cores/fes-common/generated/fes_core.vh'
SOURCE_NOTICE = SourceNotice(
    license='GPL-3.0-or-later',
    summary=(
        'FES DE25 AppCore Bench RTL and appcore software follow the licence notices in their source files (GPL-3.0-or-later overall; board wrapper GPL-2.0-or-later).',
        'Full GNU GPL version 2 text: image/licenses/fes.ramtest/COPYING at the source revision below.',
    ),
)

CPU_CONFIG = {
    'abi': 'fes.appcore.v1',
    'slots': {
        'perf1': {
            'mode': 'exclusive',
            'routine': 'custom:bench_presenter',
            'scanout_role': 'presenter',
        },
        'perf0': {
            'mode': 'exclusive',
            'routine': 'custom:bench_coherent',
        },
        'eff0': {
            'mode': 'pipeline',
            'routines': [
                'fes.routine.usb_input',
                'fes.routine.audio_fifo',
                'custom:bench_io_step',
            ],
            'max_step_us': 250,
        },
    },
    'binary': {
        'file': 'appcore.elf',
        'size': 1,
        'sha256': '0' * 64,
        'scratch_bytes': 65536,
        'shared_bytes': 65536,
        'jit_bytes': 65536,
        'jit_exec_slots': ['perf0'],
    },
    'fpga_coupling': {
        'mmio_aperture': 'core-64k',
        'coherent_bytes': 262144,
    },
}

MACHINE = Machine(
    recipe=RECIPE,
    directory='appcore_bench',
    core_id='fes.appcore-bench',
    rom_id=None,
    name='AppCore Bench',
    version='1.0.0',
    guest_memory='bram',
    shell=(),
    programming_profile='de25-core-v2',
    abi_definition=ABI,
    manifest_format=6,
    abi_id='fes.core',
    abi_major=2,
    abi_minor=0,
    cpu=CPU_CONFIG,
    source_notice=SOURCE_NOTICE,
    appcore_sources=('boards/de25nano/appcore_bench/cpu/appcore_bench.c',),
    interfaces=(
        ('fes.video.scanout', 1, 0),
        ('fes.video.overlay', 1, 0),
        ('fes.fabric.video.display-plane', 1, 0),
        ('fes.audio.pcm-s16-stereo-48k', 1, 0),
        ('fes.input.gamepad', 1, 0),
        ('fes.fabric.de25-coherent-arena', 1, 0),
    ),
    descriptions={
        'default': 'DE25 fes.appcore.v1 hybrid reference core: perf1 custom presenter, perf0 Tier B coherent LDAXR+WFE latency benchmark & W^X JIT check, eff0 cooperative pipeline',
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
