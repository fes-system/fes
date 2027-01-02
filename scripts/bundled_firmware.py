#!/usr/bin/env python3
"""Fetch and stage the firmware and disks FES ships beside its cores (#1344).

Only images whose licence or permission allows redistribution are listed
here; docs/bundled-firmware.md records why. No firmware byte enters Git or a
sealed core package. Images come from pinned archives or, for the PC/XT,
pinned files in the PC family's repository; its FreeDOS boot disk is also
checked against the packages it was assembled from.
Every image is checked by SHA-256 and
staged as its own directory (manifest.json, the image and any licence text)
that the host imports and uses by default. Users can still choose their own
image for any title.
"""
import argparse
import hashlib
from io import BytesIO
import json
import os
from pathlib import Path
import posixpath
import subprocess
import sys
import tarfile
import tempfile
import tomllib
import urllib.request
from zipfile import ZipFile

from recipes import shared_cache_root

ROOT = Path(__file__).resolve().parents[1]
MAX_ARCHIVE = 8 * 1024 * 1024

# The fes-pc commit both PC/XT images and their source files are read at.
PC_COMMIT = '0000000000000000000000000000000000000000'
PC_RAW = f'https://raw.githubusercontent.com/fes-system/fes-pc/{PC_COMMIT}'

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
    # The PC family's two images, built and checked in its own repository.
    'fes-xt-bios': {
        'url': f'{PC_RAW}/cores/fes-pcxt/firmware/fes-xt-bios.rom',
        'sha256': 'fce9f8f60d0f5f8b2a7f695c4524045b81b784eb4e966d4ea2c0587c7c27df53',
    },
    'freedos-xt-360': {
        'url': f'{PC_RAW}/cores/fes-pcxt/firmware/freedos-1.4-xt-360.img',
        'sha256': '140a2d0a507f7452790e73416dd4dab2c66a89e09a71e26b2ca8f95d1f3c5e5c',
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


# The files the FES XT BIOS image is built from, as its family's fes/firmware.toml lists them.
XT_SOURCES = (
    ('cores/fes-pcxt/firmware/fes_xt/bios.S', 'c84c4345ea65e002386994a912bd4a786bade2aa5fe5e04e9ebb50a381800eb3'),
    ('cores/fes-pcxt/firmware/fes_xt/video.inc', '891da098dc5fd625a1bef26c371b1aa083e71d3de5d8b56af207fedb6ba32b6d'),
    ('cores/fes-pcxt/firmware/fes_xt/floppy.inc', '0ee6c87922601f2852a8b807b764ace8ca9b4bbaa645c964f75b320800720e69'),
    ('cores/fes-pcxt/firmware/fes_xt/rom.lock', 'c2c11e40d6969ef1adb01f04b6361ef0a8234a37bf27018d80a5b35cfd84ae07'),
    ('cores/fes-pcxt/firmware/fes_xt/fes-xt.bin', '2c238a94749763bf992d2e3265fb286355a38b70bfd3bd30280776b8761a8865'),
    ('cores/fes-pcxt/firmware/fes_xt/COPYING', '3972dc9744f6499f0f9b2dbf76696f2ae7ad8af9b23dde66d6af86c9dfb36986'),
    ('cores/fes-pcxt/firmware/hardware-dos.json', '785a843fcd7ae5d3c64593f6f0ad9a73860b12bc60e96f1d0929925248a5507e'),
    ('cores/fes-pcxt/firmware/cga-font-8x8.bin', '75c79a7e7fa423dda67ec6d6d76cec86b63f85677726368750c75b0920ddf319'),
    ('cores/fes-pcxt/firmware/mda-font-8x14.bin', '657ca6588b6bf729f0ed71a3d3c781a465bd30cdfb11eb5fc7e27594c0717ea1'),
    ('cores/fes-pcxt/firmware/THIRD-PARTY-NOTICES.md', '01b230431fe4fac27d41f372542426ebdafe66ba532f576415b67a82c4685da1'),
    ('scripts/build_pcxt_bios.py', 'cc38d8f0b72a91ab79453f9d2121976ed8ec4c07d685cd5eda0cc8c73cfd28c7'),
    ('scripts/pcxt_bios.py', '79a7b77b209b4c2a66d48702ae3792635beaf90de904d36cbb38dae58a037ccd'),
    ('scripts/sim_fes_pcxt.py', 'a6c49613800223c1c78bd6e9b79d2a71e77c8b00bd4a00334f50816c384c061b'),
)


FIRMWARE = (
    # An 8 KiB system ROM plus two public-domain character ROMs, in the layout
    # the PC/XT takes as its firmware upload.
    dict(kind='firmware', id='fes-xt-bios', name='FES XT BIOS', version='1.00',
         core_id='fes.pcxt-dos', rom_id='pcxt-firmware', file='fes-xt-bios.rom',
         archive='fes-xt-bios', size=73728, sha256=ARCHIVES['fes-xt-bios']['sha256'],
         licence='GPL-3.0-only', licence_name='GNU General Public License v3',
         licence_path='sources/FogCast/licenses/spdx/GPL-3.0.txt',
         notice=('Original FES 8088 system ROM under GPL-3.0-only with public-domain CGA and MDA fonts. '
                 'The corresponding firmware source, build scripts and font provenance are listed with this image.'),
         sources=tuple({'url': f'{PC_RAW}/{path}', 'sha256': digest} for path, digest in XT_SOURCES)),
    # fes.spectrum's one image: the 48K, 128K and +2A/+3 ROMs, then 48 KiB left
    # blank for the Pentagon, whose ROM the user supplies.
    dict(AMSTRAD, kind='firmware', id='amstrad-spectrum', name='ZX Spectrum 48K, 128K and +2A/+3 ROMs',
         version='48K, 128K ROMs 0-1 and +3 ROMs 0-3 (spectrum-roms 20081224)',
         core_id='fes.spectrum', rom_id='spectrum-firmware', file='spectrum-family.rom',
         archive='spectrum-roms',
         members=tuple('spectrum-roms/%s.rom' % name for name in
                       ('48', '128-0', '128-1', 'plus3-0', 'plus3-1', 'plus3-2', 'plus3-3')),
         size=163840, sha256='bb74294adb4d399adb35b17501b1dc00258604bff50c223b23ebb3a3a57bf6b1'),
    # The UK image, because it starts the ST at 50 Hz. The US image starts it at 60 Hz,
    # where protected European disks wait for ever: Rob Northen's Copylock loops until
    # bit 1 of $ff820a says 50 Hz.
    dict(kind='firmware', id='emutos-192uk', name='EmuTOS', version='1.4, 192 KiB UK image (etos192uk.img)',
         core_id='fes.atari-st', rom_id='atari-st-firmware', file='etos192uk.img',
         archive='emutos-192k', members=('emutos-192k-1.4/etos192uk.img',), size=196608,
         sha256='2d6f3f6f304c9ba340aff8d47ba72b274ae29b8fbe6214138846dada97edf0f3',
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
         archive='freedos-xt-360', sha256=ARCHIVES['freedos-xt-360']['sha256'],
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


# --catalog stages the open ROMs the tree's core families declare (ADR 0014),
# each bound to its source files at --commit: see family_firmware.
GITHUB = 'https://github.com/'
GITHUB_RAW = 'https://raw.githubusercontent.com/fes-system/fes'
MISTEROSS = 'sources/misteross'
FAMILY_FIRMWARE = 'fes/firmware.toml'  # beside a family's fes/core.toml
FAMILY_TEXT = ('id', 'name', 'version', 'core_id', 'rom_id', 'file', 'builder', 'licence', 'licence_name', 'notice')
FAMILY_LISTS = ('sources', 'licence_files')


def tree_path(name):
    """A declaration's path, which is from sources/misteross, as a path from the tree's root."""
    path = posixpath.normpath(posixpath.join(MISTEROSS, name))
    if posixpath.isabs(path) or path.split('/')[0] == '..':
        raise ValueError(f'{name} is outside the tree')
    return path


def read_family_firmware(text, name, core_ids):
    """The catalog ROMs and disks a family declares for its cores."""
    document = tomllib.loads(text)
    if not document or set(document) - {'firmware', 'disk'}:
        raise ValueError(f'{name}: want [[firmware]] and [[disk]] tables only')
    entries = []
    for kind in ('firmware', 'disk'):
        rows = document.get(kind, [])
        if not isinstance(rows, list) or (kind in document and not rows):
            raise ValueError(f'{name}: {kind} must be a nonempty array of tables')
        text_fields = FAMILY_TEXT if kind == 'firmware' else tuple(k for k in FAMILY_TEXT if k != 'rom_id')
        for row in rows:
            if not isinstance(row, dict) or set(row) != {*text_fields, *FAMILY_LISTS, 'size'}:
                raise ValueError(f"{name}: a {kind} table has exactly {', '.join((*text_fields, 'size', *FAMILY_LISTS))}")
            if any(not isinstance(row[key], str) or not row[key] for key in text_fields) or type(row['size']) is not int:
                raise ValueError(f'{name}: size is a number and the other single values are text')
            if any(not isinstance(row[key], list) or not row[key] or not all(isinstance(v, str) for v in row[key])
                   for key in FAMILY_LISTS):
                raise ValueError(f"{name}: {' and '.join(FAMILY_LISTS)} are lists of paths")
            if any(Path(row[key]).name != row[key] or row[key] in ('.', '..') for key in ('id', 'file')):
                raise ValueError(f'{name}: id and file are plain names')
            if row['core_id'] not in core_ids:
                raise ValueError(f"{name}: {row['core_id']} is not one of the family's cores")
            entry = dict(row, kind=kind, builder=tree_path(row['builder']),
                         family_sources=tuple(map(tree_path, row['sources'])),
                         licence_paths=tuple(map(tree_path, row['licence_files'])))
            del entry['sources'], entry['licence_files']
            entries.append(entry)
    return entries


def family_firmware(root):
    """The open ROMs of the families listed in the tree's recipe registry."""
    root, entries = Path(root), []
    for listed in tomllib.loads((root / 'config/core-recipes.toml').read_text()).get('families', []):
        contract = root / listed
        path = contract.parents[1] / FAMILY_FIRMWARE
        if path.is_file():
            entries += read_family_firmware(path.read_text(), str(path.relative_to(root)),
                                            tomllib.loads(contract.read_text())['cores'])
    return entries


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

    if 'members' not in entry:
        image = fetched[entry['archive']]  # the pinned file is the image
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
        raise ValueError(f'{path} differs from {commit}; stage open ROMs from a clean, pushed commit')
    return data


def open_rom_files(entry, root):
    """Return a family image's source files; a folder stands for its assembler files."""
    paths = []
    for name in entry['family_sources']:
        path = Path(root) / name
        paths += [name] if path.is_file() else sorted(
            f'{name}/{p.name}' for p in path.iterdir() if p.suffix in ('.asm', '.inc'))
    return paths


def assemble_family_rom(builder, root):
    """Run a family's own builder, which writes the whole image to --image."""
    with tempfile.TemporaryDirectory() as out:
        image = Path(out) / 'image.bin'
        subprocess.run([sys.executable, str((Path(root) / builder).resolve()), '--image', str(image)],
                       cwd=Path(root) / MISTEROSS, stdout=subprocess.DEVNULL, check=True)
        return image.read_bytes()


def source_urls(root, commit):
    """Return path -> URL for a tree's files at commit.

    An assembled tree's own commit is on no server. Its files come from the
    family's repository and, for the rest, from fes at fes_ref.
    """
    import native_core
    record_path = Path(root) / native_core.RECORD
    if not record_path.is_file():
        return lambda path: f'{GITHUB_RAW}/{commit}/{path}'
    record = json.loads(record_path.read_text())
    if not record['repository'].startswith(GITHUB):
        raise ValueError(f"{record['repository']} is not on GitHub, so its sources have no public URL")
    family = record['repository'].removesuffix('.git').replace(GITHUB, 'https://raw.githubusercontent.com/', 1)
    owned = {f'{MISTEROSS}/{path}': path for path in record['files']}
    return lambda path: (f"{family}/{record['commit']}/{owned[path]}" if path in owned
                         else f"{GITHUB_RAW}/{record['fes_ref']}/{path}")


def build_open_rom(entry, root, commit):
    """Assemble an open ROM from the tree and return its image and the
    manifest's origins and sources (the commit's files on GitHub)."""
    url = source_urls(root, commit)
    sources = [{'url': url(path), 'sha256': sha256(git_file(root, commit, path))}
               for path in open_rom_files(entry, root)]
    git_file(root, commit, entry['builder'])
    image = assemble_family_rom(entry['builder'], root)
    if len(image) != entry['size']:
        raise ValueError(f"{entry['id']} built {len(image)} bytes, want {entry['size']}")
    return image, sources[:1], sources


def stage_catalog(output, root=ROOT, commit=None, firmware=None):
    """Write each catalog-only object under output and return their manifests."""
    firmware = family_firmware(root) if firmware is None else firmware
    output = Path(output)
    if output.exists() and any(output.iterdir()):
        raise ValueError(f'{output} is not empty')
    output.mkdir(parents=True, exist_ok=True)
    commit = subprocess.run(['git', '-C', str(root), 'rev-parse', '--verify', f'{commit or "HEAD"}^{{commit}}'],
                            check=True, capture_output=True, text=True).stdout.strip()
    staged = []
    for entry in firmware:
        if entry['kind'] not in ('firmware', 'disk') or (entry['kind'] == 'disk' and 'rom_id' in entry):
            raise ValueError('catalog object must be a firmware ROM or a disk without rom_id')
        image, origins, sources = build_open_rom(entry, root, commit)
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
        for name in {entry['archive'], *origin_names(entry)} | {n for n, _ in entry.get('contains', ())} | (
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
                        help="stage the catalog-only objects (FES's open ROMs, built from this tree) instead")
    parser.add_argument('--commit', help='the pushed commit the open ROMs are built from (default HEAD)')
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
