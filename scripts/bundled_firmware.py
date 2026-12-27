#!/usr/bin/env python3
"""Fetch and stage the firmware and disks FES ships beside its cores (#1344).

Only images whose licence or permission allows redistribution are listed
here; docs/bundled-firmware.md records why. No firmware byte enters Git or a
sealed core package. Images come from pinned archives or the open ROM
sources in this tree. The PC/XT FreeDOS boot disk is the pinned image in
this tree, checked against the packages it was assembled from.
Every image is checked by SHA-256 and
staged as its own directory (manifest.json, the image and any licence text)
that the host imports and uses by default. Users can still choose their own
image for any title.
"""
import argparse
import contextlib
import hashlib
import io
from io import BytesIO
import json
import os
from pathlib import Path
import runpy
import subprocess
import sys
import tarfile
import tempfile
import urllib.request
from zipfile import ZipFile

from recipes import shared_cache_root

ROOT = Path(__file__).resolve().parents[1]
MAX_ARCHIVE = 8 * 1024 * 1024

ARCHIVES = {
    # Debian non-free's copy of the Amstrad ROMs. Its 48.rom, 128-0/1.rom and
    # plus3-0..3.rom are the images the 2026-10-22 Spectrum kit check booted
    # (docs/validation/2026-10-22-spectrum-models-seal.md).
    'spectrum-roms': {
        'url': 'https://deb.debian.org/debian/pool/non-free/s/spectrum-roms/spectrum-roms_20081224.orig.tar.gz',
        'sha256': '1ada437a6b05c91f51b6543da7ef8b0a9043df91203700b213b68147bc2be634',
    },
    # The official EmuTOS 1.4 192 KiB images, as fetch_atari_st_emutos.py pins.
    'emutos-192k': {
        'url': 'https://downloads.sourceforge.net/project/emutos/emutos/1.4/emutos-192k-1.4.zip',
        'sha256': '59abac06a2d29b0864c5a7cfb2af65f022c337aed34188e174a9a08cc737e4bc',
    },
    # The official FreeDOS 1.4 kernel and FreeCOM packages. Each carries its
    # binaries and, in SOURCE/*/SOURCES.ZIP, their complete source.
    'freedos-kernel': {
        'url': 'https://www.ibiblio.org/pub/micro/pc-stuff/freedos/files/repositories/1.4/base/kernel.zip',
        'sha256': '43ed55fec6e795bb24e658302c7fae9eec9eb8dfeaba15734317b3f8302706d6',
    },
    'freedos-freecom': {
        'url': 'https://www.ibiblio.org/pub/micro/pc-stuff/freedos/files/repositories/1.4/base/freecom.zip',
        'sha256': '3a7cfa03cce242031926cd67b69e1fd030d1c27127885d927629945f3137b6f0',
    },
    # Debian main's TimGM6mb General MIDI SoundFont (GPL-2.0-only, DFSG-free).
    'timgm6mb': {
        'url': 'https://deb.debian.org/debian/pool/main/t/timgm6mb-soundfont/timgm6mb-soundfont_1.3.orig.tar.gz',
        'sha256': 'af8f3a00e416dfb262bcaa904a1c84df04a51b72bbc1313aed012bc754bdf99b',
    },
}

# The sentence Amstrad asked emulator authors to show (Cliff Lawson, 1999).
AMSTRAD_PERMISSION = ('Amstrad have kindly given their permission for the redistribution of '
                      'their copyrighted material but retain that copyright.')
AMSTRAD = {
    'licence': 'LicenseRef-Amstrad-ROM-permission',
    'licence_name': "Amstrad's permission to redistribute",
    'notice': ('These ROMs are copyright Amstrad and their copyright messages are unaltered. ' +
               AMSTRAD_PERMISSION + ' FES makes no charge for them.'),
}


# XT firmware is an 8 KiB system ROM plus the two public-domain character ROMs
# in the upload layout shared by the DE25 PC/XT package and simulator.
XT_ROOT = 'sources/misteross/cores/fes-pcxt/firmware'
XT_SOURCE_FILES = tuple(f'{XT_ROOT}/{name}' for name in (
    'fes_xt/bios.S', 'fes_xt/video.inc', 'fes_xt/floppy.inc', 'fes_xt/rom.lock',
    'fes_xt/fes-xt.bin', 'fes_xt/COPYING', 'hardware-dos.json',
    'cga-font-8x8.bin', 'mda-font-8x14.bin', 'THIRD-PARTY-NOTICES.md')) + (
    'sources/misteross/scripts/build_fes_xt_bios.py',
    'sources/misteross/scripts/pcxt_bios.py',
    'sources/misteross/scripts/sim_fes_pcxt.py',
)
XT_FIRMWARE = dict(kind='firmware', id='fes-xt-bios', name='FES XT BIOS',
    version='1.00', core_id='fes.pcxt-dos', rom_id='pcxt-firmware',
    file='fes-xt-bios.rom', size=73728, open_rom='pcxt',
    source_files=XT_SOURCE_FILES, licence_paths=(f'{XT_ROOT}/fes_xt/COPYING',),
    licence='GPL-3.0-only', licence_name='GNU General Public License v3',
    notice='Original FES 8088 system ROM under GPL-3.0-only with public-domain CGA and MDA fonts. '
           'The corresponding firmware source, build scripts and font provenance are listed with this image.')


FIRMWARE = (
    XT_FIRMWARE,
    # fes.spectrum's one image: the 48K, 128K and +2A/+3 ROMs, then 48 KiB left
    # blank for the Pentagon, whose ROM the user supplies.
    dict(AMSTRAD, kind='firmware', id='amstrad-spectrum', name='ZX Spectrum 48K, 128K and +2A/+3 ROMs',
         version='48K, 128K ROMs 0-1 and +3 ROMs 0-3 (spectrum-roms 20081224)',
         core_id='fes.spectrum', rom_id='spectrum-firmware', file='spectrum-family.rom',
         archive='spectrum-roms',
         members=tuple('spectrum-roms/%s.rom' % name for name in
                       ('48', '128-0', '128-1', 'plus3-0', 'plus3-1', 'plus3-2', 'plus3-3')),
         size=163840, sha256='bb74294adb4d399adb35b17501b1dc00258604bff50c223b23ebb3a3a57bf6b1'),
    dict(kind='firmware', id='emutos-192us', name='EmuTOS', version='1.4, 192 KiB US image (etos192us.img)',
         core_id='fes.atari-st', rom_id='atari-st-firmware', file='etos192us.img',
         archive='emutos-192k', members=('emutos-192k-1.4/etos192us.img',), size=196608,
         sha256='8fbbf8b44fc3e34281eaf8cda5265510e9af9ccda0e3e409111648060d244cfc',
         # The Caldera GEM files carry no "or later", so the binary is
         # GPL-2.0-only even though EmuTOS's own files allow later versions.
         licence='GPL-2.0-only', licence_name='GNU General Public License v2',
         licence_member='emutos-192k-1.4/doc/license.txt',
         notice=('EmuTOS 1.4 is free software from the EmuTOS team, distributed under the '
                 'GNU General Public License version 2. Its complete source code '
                 '(tag VERSION_1_4, commit 978e37569bff95841e42675d11fcc6799aad8483) is '
                 'published beside this image.'),
         sources=({'url': 'https://downloads.sourceforge.net/project/emutos/emutos/1.4/emutos-src-1.4.tar.gz',
                   'sha256': '98977ab2593d9ab81d6fcf9629f6781369912e3fe05c224a35147d5665749702'},)),
    # The PC/XT starts from this disk while no disk is chosen, and the host
    # copies it for each new "Starts FreeDOS" disk (Deano, 21 November 2026).
    # build_pcxt_freedos_image.py assembled it from the kernel's boot code and
    # KERNL86N.SYS and FreeCOM's COMMAND.COM; staging checks both binaries are
    # in the image byte for byte.
    dict(kind='disk', id='freedos-xt-360', name='FreeDOS boot disk',
         version='FreeDOS 1.4: kernel 2043 (8086) and FreeCOM 0.86a, 360 KiB',
         core_id='fes.pcxt-dos', file='freedos-xt-360.img', size=368640,
         tree_file='sources/misteross/cores/fes-pcxt/firmware/freedos-1.4-xt-360.img',
         sha256='140a2d0a507f7452790e73416dd4dab2c66a89e09a71e26b2ca8f95d1f3c5e5c',
         contains=(('freedos-kernel', 'BIN/KERNL86N.SYS'), ('freedos-freecom', 'BIN/COMMAND.COM')),
         licence='GPL-2.0-or-later AND GPL-2.0-only', licence_name='GNU General Public License v2',
         licence_archive='freedos-kernel', licence_member='DOC/KERNEL/COPYING',
         notice=('FreeDOS is free software. This disk holds the FreeDOS 1.4 kernel '
                 '(GPL-2.0-or-later) and the FreeCOM command shell (GPL-2.0). Their '
                 'complete source is in the FreeDOS 1.4 kernel and FreeCOM packages, '
                 'published beside this image.'),
         origin_archives=('freedos-kernel', 'freedos-freecom')),
    # Free General MIDI SoundFont for pc386 MPU-401 (TinySoundFont).
    # Compact (~5.7 MiB) GPL-2.0-only bank from Debian main; FogCast stages it
    # automatically when [midi].soundfont is not explicitly configured.
    dict(kind='soundfont', id='timgm6mb', name='TimGM6mb GM SoundFont',
         version='1.3 (Tim Brechbill, Debian timgm6mb-soundfont 1.3-5)',
         core_id='fes.pc386', file='TimGM6mb.sf2',
         archive='timgm6mb', members=('timgm6mb-soundfont_1.3/TimGM6mb.sf2',),
         size=5969788,
         sha256='c5378b62028c920cb11e4803327983fee2f2cdff5dc89c708e39da417e51c854',
         licence='GPL-2.0-only', licence_name='GNU General Public License v2',
         licence_path='sources/FogCast/licenses/spdx/GPL-2.0.txt',
         notice=('TimGM6mb General MIDI SoundFont (Copyright 2004 Tim Brechbill, '
                 '2010 David Bolton). Free software under GPL-2.0-only; the SoundFont '
                 'archive is its corresponding source.')),
)


# Stage open ROMs and the BASIC notebook for the catalog with --catalog (ADR 0014). The ZX and
# C64 objects are catalog-only. The XT BIOS also ships in kit software.
# Each manifest binds the assembled bytes to source files at --commit.
ZX81_SOURCES = (
    'sources/misteross/cores/fes-zx81/openrom/font.txt',
    'sources/misteross/scripts/build_zx81_openrom.py',
    'sources/misteross/scripts/z80asm.py',
)
ZX81_NOTICE = ('An original ROM written for FES, not derived from Sinclair\'s. It is free '
                   'software under GPL-2.0-or-later; its source is listed with it.')
C64_ROOT = 'sources/misteross/firmware/c64'
C64_LICENCES = ('LICENSE', f'{C64_ROOT}/LICENSE.microsoft', f'{C64_ROOT}/LICENSE.fes')
C64_FIRMWARE = dict(
    kind='firmware', id='fes-open-c64', name='FES Open C64',
    version='1.2', core_id='fes.c64', rom_id='c64-firmware',
    file='c64-firmware.bin', size=36864, open_rom='c64',
    source_dirs=(C64_ROOT,),
    dependencies=(f'{C64_ROOT}/characters.py', f'{C64_ROOT}/README.md',
                  'sources/misteross/scripts/build_c64_openrom.py',
                  'sources/misteross/cores/fes-c64/diagnostic/asm6502.py',
                  'sources/misteross/cores/fes-c64/diagnostic/font.py') + C64_LICENCES,
    licence_paths=C64_LICENCES, licence='GPL-3.0-or-later AND MIT',
    licence_name='GNU GPL v3 or later and MIT',
    notice='FES system ROM, character set and 1541 DOS with a port of Microsoft 6502 BASIC. '
           'Disk saves and program tapes need a compatible drive or cassette transport. '
           'BASIC copyright (c) Microsoft Corporation. FES font and assembler copyright (c) 2026 FES contributors. '
           'Programs that rely on private ROM routines or custom disk loaders may need original firmware.')
C64_NOTEBOOK = dict(
    kind='disk', id='field-notes-64', name='Field Notes 64',
    version='1.0', core_id='fes.c64', file='NOTES.d64', size=174848,
    source_files=(f'{C64_ROOT}/examples/NOTES.bas', 'sources/misteross/scripts/c64_basic_media.py', 'LICENSE'),
    licence_paths=('LICENSE',), licence='GPL-3.0-or-later', licence_name='GNU GPL v3 or later',
    notice='A BASIC notebook with eight page slots. In Your disks, make a Field Notes 64 disk. '
           'Start it and press Shift+Escape at READY. Use W to write and R to read a page.')
CATALOG_FIRMWARE = (
    XT_FIRMWARE,
    C64_FIRMWARE,
    C64_NOTEBOOK,
    # fes.zx81's one image: the 8 KiB ZX81 ROM, which the Timex models also
    # run, then the 4 KiB ZX80 ROM.
    dict(kind='firmware', id='fes-open-zx81', name='FES Open ZX81 and ZX80 ROMs',
         version='open ROMs: no trig functions, string arrays or printer yet; ZX80 SAVE does nothing yet',
         core_id='fes.zx81', rom_id='machine-rom', file='zx81-family-openrom.bin', size=12288,
         open_rom='zx81-family', dependencies=ZX81_SOURCES,
         source_dirs=('sources/misteross/cores/fes-zx81/openrom',
                      'sources/misteross/cores/fes-zx81/openrom-zx80'),
         licence='GPL-2.0-or-later', licence_name='GNU General Public License v2 or later',
         notice=ZX81_NOTICE),
)
GITHUB_RAW = 'https://raw.githubusercontent.com/fes-system/fes'


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def fetch(url, digest, cache):
    """Return the bytes at url, from cache when its digest still matches."""
    cache.mkdir(parents=True, exist_ok=True)
    path = cache / url.rsplit('/', 1)[-1]
    data = path.read_bytes() if path.is_file() else b''
    if sha256(data) != digest:
        with urllib.request.urlopen(url, timeout=120) as response:
            data = response.read(MAX_ARCHIVE + 1)
        if len(data) > MAX_ARCHIVE or sha256(data) != digest:
            raise ValueError(f'{url} does not match its pinned SHA-256')
        with tempfile.NamedTemporaryFile(dir=cache, delete=False) as temporary:
            temporary.write(data)
        os.replace(temporary.name, path)
    return data


def read_members(name, data, members):
    """Read regular members from a pinned .tar.gz or .zip archive."""
    out = []
    if name.endswith('.zip'):
        with ZipFile(BytesIO(data)) as archive:
            for member in members:
                out.append(archive.read(member))
        return out
    with tarfile.open(fileobj=BytesIO(data), mode='r:gz') as archive:
        for member in members:
            info = archive.getmember(member)
            if not info.isreg():
                raise ValueError(f'{member} is not a regular file')
            out.append(archive.extractfile(info).read())
    return out


def origin_names(entry):
    """The archives an entry's bytes come from, in manifest order."""
    return tuple(entry.get('origin_archives') or (entry['archive'],))


def build(entry, fetched, archives=ARCHIVES, root=ROOT):
    """Return the image and licence text for one entry.

    fetched maps each of the entry's archive names to the archive's bytes.
    """
    def member(name, path):
        return read_members(archives[name]['url'], fetched[name], [path])[0]

    if entry.get('tree_file'):
        image = (Path(root) / entry['tree_file']).read_bytes()
        for name, path in entry.get('contains', ()):
            if member(name, path) not in image:
                raise ValueError(f"{entry['id']} image does not hold {path} from {name}")
    else:
        image = b''.join(read_members(archives[entry['archive']]['url'], fetched[entry['archive']], entry['members'])).ljust(entry['size'], b'\xff')
    if len(image) != entry['size'] or sha256(image) != entry['sha256']:
        raise ValueError(f"{entry['id']} image does not match its pinned SHA-256")
    licence = None
    if entry.get('licence_member'):
        licence = member(entry.get('licence_archive', entry.get('archive')), entry['licence_member'])
    elif entry.get('licence_path'):
        licence = (Path(root) / entry['licence_path']).read_bytes()
    return image, licence


def git_file(root, commit, path):
    """A file's bytes at commit, which must match the working tree."""
    data = subprocess.run(['git', '-C', str(root), 'show', f'{commit}:{path}'],
                          check=True, capture_output=True).stdout
    if (Path(root) / path).read_bytes() != data:
        raise ValueError(f'{path} differs from {commit}; stage catalog files from a clean, pushed commit')
    return data


def catalog_source_files(entry, root):
    """Return all source and model-specific build inputs."""
    if 'source_files' in entry:
        return entry['source_files']
    paths = []
    for folder in entry['source_dirs']:
        paths += sorted(str(p.relative_to(root)) for p in (Path(root) / folder).iterdir()
                        if p.suffix in ('.asm', '.inc'))
    return paths + list(entry['dependencies'])


def assemble_open_rom(model, root):
    """Run the tree's assembler for one open ROM model (slow: minutes)."""
    if model == 'c64':
        builder = Path(root) / 'sources/misteross/scripts/build_c64_openrom.py'
        parts, _, _ = runpy.run_path(str(builder))['build']()
        return b''.join(parts.values())
    if model not in ('pcxt', 'zx81-family'):
        raise ValueError(f'unknown open ROM model {model}')
    sys.path.insert(0, str(Path(root) / 'sources/misteross/scripts'))
    if model == 'pcxt':
        import pcxt_bios
        return pcxt_bios.upload_image(Path(root) / 'sources/misteross')
    import build_zx81_openrom
    with tempfile.TemporaryDirectory() as out:
        with contextlib.redirect_stdout(io.StringIO()):
            return b''.join(build_zx81_openrom.build(Path(out), part) for part in ('zx81', 'zx80'))


def build_catalog_image(entry, root, commit, images):
    """Build from the verified tree and link to the exact sources on GitHub."""
    sources = [{'url': f'{GITHUB_RAW}/{commit}/{path}', 'sha256': sha256(git_file(root, commit, path))}
               for path in catalog_source_files(entry, root)]
    if entry['kind'] == 'disk':
        listing, builder, _ = entry['source_files']
        disk = runpy.run_path(str(Path(root) / builder))['disk']
        image = disk([Path(root) / listing], entry['name'])
    else:
        model = entry['open_rom']
        if model not in images:
            images[model] = assemble_open_rom(model, root)
        image = images[model]
    if len(image) != entry['size']:
        raise ValueError(f"{entry['id']} built {len(image)} bytes, want {entry['size']}")
    return image, sources[:1], sources


def stage_catalog(output, root=ROOT, commit=None, firmware=CATALOG_FIRMWARE):
    """Write each catalog-only object under output and return their manifests."""
    output = Path(output)
    if output.exists() and any(output.iterdir()):
        raise ValueError(f'{output} is not empty')
    output.mkdir(parents=True, exist_ok=True)
    commit = subprocess.run(['git', '-C', str(root), 'rev-parse', '--verify', f'{commit or "HEAD"}^{{commit}}'],
                            check=True, capture_output=True, text=True).stdout.strip()
    staged, images = [], {}
    for entry in firmware:
        image, origins, sources = build_catalog_image(entry, root, commit, images)
        keys = ['kind', 'id', 'name', 'version', 'core_id', 'file', 'licence', 'licence_name', 'notice']
        if entry['kind'] == 'firmware':
            keys.insert(5, 'rom_id')
        data = {key: entry[key] for key in keys}
        data.update(format=2, size=len(image), sha256=sha256(image), origins=origins, sources=sources)
        data['licence_file'] = 'LICENSE.txt'
        licences = entry.get('licence_paths', ('sources/FogCast/licenses/spdx/GPL-2.0.txt',))
        text = b'\n'.join(git_file(root, commit, path) for path in licences)
        files = {entry['file']: image, 'LICENSE.txt': text,
                 'manifest.json': (json.dumps(data, indent=2, ensure_ascii=False) + '\n').encode()}
        directory = output / entry['id']
        directory.mkdir()
        for name, content in files.items():
            (directory / name).write_bytes(content)
            (directory / name).chmod(0o444)
        staged.append(data)
    return staged


def manifest(entry, archives):
    keys = ['kind', 'id', 'name', 'version', 'core_id', 'file', 'size', 'sha256',
            'licence', 'licence_name', 'notice']
    if entry['kind'] == 'firmware':
        keys.insert(5, 'rom_id')
    out = {key: entry[key] for key in keys}
    out['format'] = 2
    if entry.get('licence_member') or entry.get('licence_path'):
        out['licence_file'] = 'LICENSE.txt'
    out['origins'] = [{'url': archives[n]['url'], 'sha256': archives[n]['sha256']} for n in origin_names(entry)]
    sources = entry_sources(entry, archives)
    if sources:
        out['sources'] = sources
    return out


def entry_sources(entry, archives):
    """The corresponding source: named tarballs, or the origin packages that carry it."""
    if entry.get('open_rom'):
        return []  # exact source is supplied by the stage_catalog manifest
    if entry.get('sources'):
        return [dict(s) for s in entry['sources']]
    if entry['kind'] in ('disk', 'soundfont'):
        return [{'url': archives[n]['url'], 'sha256': archives[n]['sha256']} for n in origin_names(entry)]
    return []


def stage(output, cache, firmware=FIRMWARE, archives=ARCHIVES, fetcher=fetch, root=ROOT):
    """Write each object under output and return their manifests."""
    output = Path(output)
    if output.exists() and any(output.iterdir()):
        raise ValueError(f'{output} is not empty')
    output.mkdir(parents=True, exist_ok=True)
    fetched = {}
    staged = []
    for entry in firmware:
        if entry.get('open_rom'):
            with tempfile.TemporaryDirectory(dir=output) as temp:
                staged.extend(stage_catalog(temp, root=root, firmware=(entry,)))
                os.rename(Path(temp) / entry['id'], output / entry['id'])
            continue
        for name in set(origin_names(entry)) | {n for n, _ in entry.get('contains', ())} | (
                {entry['licence_archive']} if entry.get('licence_archive') else set()):
            if name not in fetched:
                fetched[name] = fetcher(archives[name]['url'], archives[name]['sha256'], Path(cache))
        image, licence = build(entry, fetched, archives, root)
        data = manifest(entry, archives)
        directory = output / entry['id']
        directory.mkdir()
        files = {entry['file']: image, 'manifest.json': (json.dumps(data, indent=2, ensure_ascii=False) + '\n').encode()}
        if licence is not None:
            files['LICENSE.txt'] = licence
        for name, content in files.items():
            (directory / name).write_bytes(content)
            (directory / name).chmod(0o444)
        staged.append(data)
    return staged


def fetch_sources(output, cache, firmware=FIRMWARE, fetcher=fetch, archives=ARCHIVES):
    """Copy each free software image's corresponding source to output."""
    output = Path(output)
    output.mkdir(parents=True, exist_ok=True)
    written = []
    for entry in firmware:
        for source in entry_sources(entry, archives):
            path = output / source['url'].rsplit('/', 1)[-1]
            if str(path) in written:
                continue
            path.write_bytes(fetcher(source['url'], source['sha256'], Path(cache)))
            written.append(str(path))
    return written


def default_cache_dir():
    return shared_cache_root() / 'firmware'


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--output', type=Path, required=True, help='new directory for the bundled objects')
    parser.add_argument('--cache', type=Path, default=default_cache_dir())
    parser.add_argument('--sources', type=Path, help='also copy corresponding source archives here')
    parser.add_argument('--catalog', action='store_true',
                        help="stage the catalog objects (open ROMs and Field Notes 64) instead")
    parser.add_argument('--commit', help='the pushed commit the catalog files are built from (default HEAD)')
    args = parser.parse_args()
    if args.catalog:
        staged = stage_catalog(args.output, commit=args.commit)
        print(json.dumps({'output': str(args.output.resolve()), 'firmware': [{'id': m['id'], 'sha256': m['sha256']} for m in staged]}, indent=2))
        return
    staged = stage(args.output, args.cache)
    result = {'output': str(args.output.resolve()), 'firmware': [{'id': m['id'], 'sha256': m['sha256']} for m in staged]}
    if args.sources:
        result['sources'] = fetch_sources(args.sources, args.cache)
    print(json.dumps(result, indent=2))


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        raise SystemExit('bundled-firmware: ' + str(error))
