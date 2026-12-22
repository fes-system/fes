#!/usr/bin/env python3
"""Pack an unprovisioned SD card image as a public download.

Takes a finished card image, refuses it if it carries anything that belongs to
one card, and writes a new directory holding NAME.img.xz, NAME.img.xz.sha256
and release.json. It uploads nothing and writes no block device.
"""
import argparse
import hashlib
import json
import lzma
import mmap
from pathlib import Path
import re
import shutil
import struct
import subprocess
import tempfile

SECTOR = 512
# The second partition tells the boards apart: U-Boot's A2 partition on DE10,
# the ext4 bootstrap on DE25.
BOARD_LAYOUTS = {'de10-nano': [0x0C, 0xA2], 'de25-nano': [0x0B, 0x83]}
# FAT is case-insensitive, so compare lower-case paths.
PRIVATE_FILES = {'fogcast/agent.toml', 'fogcast/launcher.json', 'fogcast/target-id',
                 'fes/agent.jsn', 'fes/bootseed.bin'}
PRIVATE_DIRECTORIES = ('fogcast/ssh/',)
BOOT_ENVIRONMENT = 'linux/u-boot.txt'
# Matched against the raw image, so a deleted file is found too.
CREDENTIAL = re.compile(rb'(?:token[ \t]*=[ \t]*"[!-~]{16,}?"|token"[ \t]*:[ \t]*"[!-~]{16,}?")')
VERSION = re.compile(r'[0-9A-Za-z][0-9A-Za-z.+-]{0,63}')
REVISION = re.compile(r'[0-9a-f]{40}')


def regular(path):
    path = Path(path)
    if path.is_symlink() or not path.is_file():
        raise ValueError(f'regular non-symlink file required: {path}')
    return path


def partitions(image):
    """Return (type, first sector, sectors) for the image's MBR entries."""
    size = image.stat().st_size
    with image.open('rb') as stream:
        mbr = stream.read(SECTOR)
    if size % SECTOR or len(mbr) != SECTOR or mbr[510:] != b'\x55\xaa':
        raise ValueError('not a whole-card image with an MBR')
    found = []
    for offset in range(446, 510, 16):
        kind, start, count = mbr[offset + 4], *struct.unpack_from('<II', mbr, offset + 8)
        if kind == 0 and count == 0:
            continue
        if start == 0 or count == 0 or (start + count) * SECTOR > size:
            raise ValueError('an MBR partition lies outside the image')
        found.append((kind, start, count))
    return found


def mtools(*arguments):
    result = subprocess.run([str(a) for a in arguments], stdin=subprocess.DEVNULL, capture_output=True,
                            env={'PATH': '/usr/local/bin:/usr/bin:/bin:/opt/homebrew/bin', 'LC_ALL': 'C.UTF-8'})
    if result.returncode:
        raise ValueError(f'{arguments[0]} failed: ' + result.stderr.decode(errors='replace').strip())
    return result.stdout


def check_fat(image, start):
    fat = f'{image}@@{start * SECTOR}'
    listing = mtools('mdir', '-a', '-/', '-b', '-i', fat, '::/').decode('utf-8', 'surrogateescape')
    paths = [line.strip().removeprefix('::/') for line in listing.splitlines() if line.strip()]
    if not paths:
        raise ValueError('the card FAT is empty')
    for path in paths:
        name = path.lower()
        if name in PRIVATE_FILES or (name.startswith(PRIVATE_DIRECTORIES) and not name.endswith('/')):
            raise ValueError(f'the image belongs to one card: it contains {path}')
        if name == BOOT_ENVIRONMENT and re.search(rb'(?m)^\s*ethaddr=', mtools('mtype', '-i', fat, '::/' + path)):
            raise ValueError(f'the image belongs to one card: {path} sets an Ethernet address')


def check_credentials(image):
    with image.open('rb') as stream, mmap.mmap(stream.fileno(), 0, access=mmap.ACCESS_READ) as data:
        at = data.find(b'token')
        while at >= 0:
            if CREDENTIAL.match(data[at:at + 512]):
                raise ValueError(f'the image contains a credential at byte {at}')
            at = data.find(b'token', at + 5)


def check_image(image, board):
    layout = partitions(image)
    if [kind for kind, _, _ in layout] != BOARD_LAYOUTS[board]:
        raise ValueError(f'partition table is not a new {board} card: a download has no data partition')
    check_fat(image, layout[0][1])
    check_credentials(image)


def digest(path):
    with Path(path).open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def pack(image, board, version, revision, output, *, preset=6):
    image, output = regular(image), Path(output).absolute()
    if board not in BOARD_LAYOUTS:
        raise ValueError(f'unknown board: {board}')
    if not VERSION.fullmatch(version) or not REVISION.fullmatch(revision):
        raise ValueError('version or source revision is malformed')
    if output.exists() or output.is_symlink():
        raise ValueError(f'output already exists: {output}')
    check_image(image, board)
    image_sha256 = digest(image)
    name = f'fes-{board}-{version}.img.xz'
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='.card-download-', dir=output.parent) as temporary:
        bundle = Path(temporary) / 'bundle'
        bundle.mkdir()
        packed = bundle / name
        with image.open('rb') as source, lzma.open(packed, 'wb', preset=preset) as target:
            shutil.copyfileobj(source, target, 1 << 20)
        # What a user will flash must be exactly what was checked above.
        with lzma.open(packed, 'rb') as stream:
            if hashlib.file_digest(stream, 'sha256').hexdigest() != image_sha256:
                raise ValueError('the image changed while it was packed')
        packed_sha256 = digest(packed)
        (bundle / (name + '.sha256')).write_text(f'{packed_sha256}  {name}\n')
        release = {'format': 1, 'kind': 'fes-card-download', 'board': board, 'version': version,
                   'source_revision': revision,
                   'image': {'size': image.stat().st_size, 'sha256': image_sha256},
                   'download': {'file': name, 'size': packed.stat().st_size, 'sha256': packed_sha256}}
        (bundle / 'release.json').write_text(json.dumps(release, indent=2, sort_keys=True) + '\n')
        bundle.rename(output)
    return release


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--image', required=True, type=Path, help='card.img built with --unprovisioned')
    parser.add_argument('--board', required=True, choices=sorted(BOARD_LAYOUTS))
    parser.add_argument('--version', required=True)
    parser.add_argument('--revision', required=True, help='FES commit the image was built from')
    parser.add_argument('--output', required=True, type=Path, help='new directory')
    args = parser.parse_args()
    try:
        release = pack(args.image, args.board, args.version, args.revision, args.output)
    except (OSError, ValueError) as error:
        parser.exit(1, f'card download: {error}\n')
    print(args.output / release['download']['file'])


if __name__ == '__main__':
    main()
