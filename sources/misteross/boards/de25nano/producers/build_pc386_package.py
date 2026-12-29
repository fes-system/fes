#!/usr/bin/env python3
"""Build the standard DE25 pc386; retain candidates and never program hardware.

The machine and its gates are in build_machine_package.py. Its memory is a
window in HPS DDR (fes.fabric.de25-hps-window), and its BIOS and VGA BIOS are
linked in the netlist, as fes_at/roms.lock pins them. The package is format 2,
with no ROM map. The pc386 lock's Yosys elaborates the machine; --cache-root
names its toolchain cache and --gpu-router the lock slot that authenticates
it. Nothing routes on a GPU.
"""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"
import hashlib
import json
from pathlib import Path
import sys
import tomllib

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.package.core_package import encode_manifest
from boards.de25nano.producers.build_machine_package import ABI, BuildError, Machine
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401
from scripts.pc386_quartus import INTERFACES

RECIPE = 'boards/de25nano/producers/build_pc386_package.py'
SEEDS = {'486dx': 3, '486sx': 1}
ROOT = Path(__file__).resolve().parents[3]
SOURCE_REPOSITORY = 'https://github.com/fes-system/fes'
FIRMWARE = 'cores/fes-pc386/firmware/fes_at'
GPL_TEXT = ('GNU GPL version 3', f'{FIRMWARE}/COPYING')
INLINE_LICENCES = (
    ('opl2_fpga (LGPL-3.0-or-later)', 'cores/fes-pc386/vendor/opl2_fpga/COPYING.LESSER'),
    ('KF8253 (MIT)', 'cores/fes-common/vendor/kf8253/LICENSE'),
    ('KF8259 (MIT)', 'cores/fes-common/vendor/kf8259/LICENSE'),
)
LICENCES = (GPL_TEXT, *INLINE_LICENCES)
MAX_RUNTIME_NOTICE_BYTES = 16 * 1024


class Pc386Machine(Machine):
    def selected_spec(self, root, fes_bios):
        # Both registered 486 models link the same ROM pair.
        spec = super().selected_spec(root, fes_bios=True)
        spec.SOURCES.update({
            'sources/misteross/scripts/build_pc386_firmware.py',
            'sources/misteross/scripts/test_fes_i386_test386.py',
            *(f'sources/misteross/{path}' for _, path in LICENCES),
        })
        return spec

    def manifest(self, record, payload):
        fields = tomllib.loads(super().manifest(record, payload).decode('utf-8'))
        build = json.loads(record)
        revision = build['revision']
        source_url = f'{SOURCE_REPOSITORY}/tree/{revision}'
        file_url = f'{SOURCE_REPOSITORY}/blob/{revision}/sources/misteross'
        notice_sections = [
            'FES pc386 RTL follows the licence notices in its source files.',
            'FES AT BIOS, Super VGA BIOS and FES Console glyphs are GPL-3.0-only.',
            f'Corresponding source for this build: {source_url}',
            f'Download the exact source archive: {SOURCE_REPOSITORY}/archive/{revision}.tar.gz',
            f'Firmware, font generator, ROM lock and build instructions: {source_url}/sources/misteross/{FIRMWARE}',
            f'Package build recipe: {file_url}/{RECIPE}',
        ]
        licence_texts = {}
        for label, path in LICENCES:
            licence = (ROOT / path).read_bytes()
            if hashlib.sha256(licence).hexdigest() != build['source_inputs'].get(path):
                raise BuildError(f'pc386 licence text differs from the build record: {path}')
            licence_texts[path] = licence.decode('utf-8')
            notice_sections.append(f'Full {label} text: {file_url}/{path}')
        for label, path in INLINE_LICENCES:
            notice_sections.append(f'{label}\n{licence_texts[path]}')
        notice = '\n\n'.join(notice_sections)
        # Match MaxSourceNotice in FogCast and libmister-runtime, which echo
        # the descriptor as JSON. The GPL text alone exceeds this limit.
        if len(json.dumps(notice, ensure_ascii=False).encode('utf-8')) - 2 > MAX_RUNTIME_NOTICE_BYTES:
            raise BuildError('pc386 licence notice exceeds the runtime limit of 16384 JSON-escaped bytes')
        fields['source'] = {
            'license': 'GPL-3.0-only',
            'repository': SOURCE_REPOSITORY,
            'revision': revision,
            'notice': notice,
        }
        return encode_manifest(fields)


# The board uses fes.computer 1.1 with demand-paged ATA and AT floppy drives.
# It adds the paged-ATA and optional native-capture interfaces to the shared
# pc386 interface set.
MACHINE = Pc386Machine(
    recipe=RECIPE, directory='pc386', core_id='fes.pc386', rom_id=None,
    name='FES pc386', version='0.1.0',
    descriptions={'486dx': 'Standard DE25 pc386: the i486DX (fes_i486dx_cpu: the 486 identity, the 387 on, '
                           '8 KiB two-way L1I, 16 KiB four-way L1D, load forwarding, scaled-index late forwarding), '
                           'the FES AT BIOS and Super VGA BIOS, all memory in a window in HPS DDR.',
                  '486sx': 'Standard DE25 pc386: fes_i386_cpu as a 486SX (I486 = 1) with no 387, the FES AT '
                           'BIOS and Super VGA BIOS, all memory in a window in HPS DDR. Development only.'},
    interfaces=tuple((name, 1, 0) for name in INTERFACES) + (
        ('fes.fabric.de25-ata-paged', 1, 0), ('fes.capture.pc386-native', 1, 0, False),
        ('fes.fabric.pc386-serial', 1, 0, False),
        ('fes.fabric.pc386-net', 1, 0, False)),
    shell=(), abi_minor=1, gpu_router='OFF')


def _require_clean_source(root, *, identity_version=2, pinned_inputs=(RECIPE, ABI)):
    return MACHINE.require_clean_source(root)


def _authenticate_tools(root, *, cache_root=None):
    return MACHINE.authenticate(root, cache_root=cache_root)


def default_seed(model=None):
    selected = model or next(iter(SEEDS))
    if selected not in SEEDS:
        raise BuildError('pc386 has no model ' + str(selected))
    return SEEDS[selected]


def create_build_record(*arguments, model=None, seed=None, **keywords):
    if seed is None:
        seed = default_seed(model)
    return MACHINE.create_build_record(*arguments, model=model, seed=seed, **keywords)


manifest = MACHINE.manifest


def build(*arguments, model=None, seed=None, **keywords):
    if seed is None:
        seed = default_seed(model)
    return MACHINE.build(*arguments, model=model, seed=seed, **keywords)


def main(argv=None):
    argv = list(sys.argv[1:] if argv is None else argv)
    if not any(argument == '--seed' or argument.startswith('--seed=') for argument in argv):
        model = None
        for index, argument in enumerate(argv):
            if argument == '--model' and index + 1 < len(argv):
                model = argv[index + 1]
            elif argument.startswith('--model='):
                model = argument.split('=', 1)[1]
        if model is None or model in SEEDS:
            argv += ['--seed', str(default_seed(model))]
    MACHINE.main(__doc__, argv)


if __name__ == '__main__':
    main()
