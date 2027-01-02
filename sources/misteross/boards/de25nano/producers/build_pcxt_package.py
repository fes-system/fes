#!/usr/bin/env python3
"""Build the standard DE25 PC/XT DOS machine; retain candidates and never program hardware.

The machine and its gates are in build_machine_package.py. FES XT BIOS and the
CGA/MDA fonts are not part of the package: they are uploaded at launch as one
73,728-byte image: the 64 KiB system ROM window, the 4 KiB CGA font, and
the 4 KiB MDA font.
"""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"
import hashlib
from pathlib import Path
import sys

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.producers.build_machine_package import ABI, Machine, SourceNotice
from scripts.pcxt_bios import upload_image
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401

RECIPE = 'boards/de25nano/producers/build_pcxt_package.py'
SOURCE_NOTICE = SourceNotice(
    license='GPL-3.0-only',
    summary=(
        'FES PC/XT RTL follows the licence notices in its source files (GPL-2.0-or-later).',
        'Includes MCL86 8088 (MIT RTL; GPL-3.0 unmarked microcode image), KF8253 (MIT), KF8259 (MIT) and KF8255 (MIT).',
        'FES XT BIOS (GPL-3.0-only) and public-domain CGA/MDA fonts are uploaded at launch and are not part of this package.',
    ),
    licences=(
        ('FES XT BIOS (GPL-3.0-only)', 'cores/fes-pcxt/firmware/fes_xt/COPYING'),
        ('MCL86 microcode (GPL-3.0)', 'cores/fes-pcxt/vendor/mcl86/LICENSE'),
    ),
    inline_licences=(
        ('KF8253 (MIT)', 'cores/fes-common/vendor/kf8253/LICENSE'),
        ('KF8259 (MIT)', 'cores/fes-common/vendor/kf8259/LICENSE'),
        ('KF8255 (MIT)', 'cores/fes-pcxt/vendor/kf8255/LICENSE'),
    ),
    provenance_links=(
        ('MCL86 provenance and upstream commit', 'cores/fes-pcxt/vendor/mcl86/README.md'),
    ),
)
# The DE10 package's identity and interfaces: the PC/XT floppy and its write
# extension are fes.computer 1.1 interfaces.
class PcxtMachine(Machine):
    def selected_spec(self, root, fes_bios):
        spec = super().selected_spec(root, fes_bios)
        firmware = 'sources/misteross/cores/fes-pcxt/firmware/'
        spec.SOURCES.update(firmware + name for name in (
            'fes_xt/bios.S', 'fes_xt/video.inc', 'fes_xt/floppy.inc',
            'fes_xt/fes-xt.bin', 'fes_xt/rom.lock', 'fes_xt/COPYING',
            'hardware-dos.json', 'cga-font-8x8.bin', 'mda-font-8x14.bin'))
        spec.SOURCES.update('sources/misteross/scripts/' + name for name in (
            'build_fes_xt_bios.py', 'pcxt_bios.py', 'sim_fes_pcxt.py'))
        return spec

    def memory_parameters(self, root, spec, model):
        parameters = super().memory_parameters(root, spec, model)
        image = upload_image(root)
        parameters['fes_xt_upload_sha256'] = hashlib.sha256(image).hexdigest()
        return parameters


MACHINE = PcxtMachine(
    recipe=RECIPE, directory='pcxt', core_id='fes.pcxt-dos', rom_id='pcxt-firmware',
    name='FES PC/XT FreeDOS', version='0.1.0',
    descriptions={
        'xt': 'Standard DE25 PC/XT with uploaded FES XT BIOS, CGA/MDA fonts, board SDRAM, '
              'a writable 360 KiB floppy, CGA/MDA/Hercules video selection, and the XT keyboard'},
    interfaces=(('fes.media.pcxt-floppy', 1, 0), ('fes.media.pcxt-floppy-write', 1, 0),
                ('fes.persistence.words', 1, 0), ('fes.pcxt.machine', 1, 0),
                ('fes.memory.hps-ddr', 1, 0), ('fes.capture.de25-native', 1, 0, False)),
    abi_minor=1,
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
