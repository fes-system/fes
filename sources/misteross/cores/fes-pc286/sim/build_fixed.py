#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Build a local FAT16 disk for the native 286 AT boot test. Never distribute it."""

import argparse
import hashlib
import os
from pathlib import Path
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT))
from scripts import build_pc386_freedos_image as at
from scripts import build_pcxt_freedos_image as xt


def build(output: Path, download: bool) -> None:
    if output.is_symlink() or not output.resolve().is_relative_to(ROOT / 'build'):
        raise at.ImageError('the test image must stay under the ignored build directory')
    floppy = ROOT / 'cores/fes-pcxt' / xt.lock()['package_image']['file']
    xt.validate_selected_image(floppy.read_bytes())

    # Fetch the locked VBR source and its include without building a 386 kernel.
    pins = at.lock()['packages']
    boot = {k: v for k, v in pins['kernel'].items() if k not in ('source_tree', 'build')}
    boot_asm = at.package('kernel', boot, download) / boot['boot_asm']
    fdisk = at.package('fdisk', pins['fdisk'], download)
    nasm = at.test386.nasm(download, 4)

    # Use all 260 cylinders in the 128 MiB ATA window. The last CHS needs bit 8.
    total = at.MAX_CYLINDERS * at.HEADS * at.SPT
    start = at.PARTITION_START
    sectors = total - start
    mbr = bytearray(512)
    mbr[:446] = at.mbr_code(fdisk / 'SOURCE/FDISK/bootnorm.c')
    mbr[446:462] = (b'\x80' + at.chs(start) + b'\x06' + at.chs(total - 1) +
                    start.to_bytes(4, 'little') + sectors.to_bytes(4, 'little'))
    mbr[510:] = b'\x55\xaa'

    output.parent.mkdir(parents=True, exist_ok=True)
    env = dict(os.environ, MTOOLS_SKIP_CHECK='1', MTOOLSRC='/dev/null',
               SOURCE_DATE_EPOCH=str(at.FILE_TIME), TZ='UTC')
    with tempfile.TemporaryDirectory(dir=output.parent) as temp:
        work = Path(temp)
        disk = work / 'disk.img'
        with disk.open('wb') as image:
            image.write(mbr)
            image.truncate(total * 512)
        volume = f'{disk}@@{start * 512}'
        at.mtools('mformat', '-i', volume, '-h', str(at.HEADS), '-s', str(at.SPT),
                  '-c', str(at.CLUSTER_SECTORS), '-H', str(start), '-T', str(sectors),
                  '-N', f'{at.VOLUME_SERIAL:08x}', '-v', 'FREEDOS', '::', env=env)

        # Install the FreeDOS FAT16 loader around mformat's BPB, as SYS does.
        vbr = bytearray(at.boot_sector(boot_asm, nasm, work))
        with disk.open('r+b') as image:
            image.seek(start * 512 + 0x0b)
            vbr[0x0b:0x3e] = image.read(0x3e - 0x0b)
            if vbr[0x36:0x3e] != b'FAT16   ' or vbr[0x0d] != at.CLUSTER_SECTORS:
                raise at.ImageError('unexpected FAT16 filesystem geometry')
            vbr[0x24] = 0x80
            image.seek(start * 512)
            image.write(vbr)

        for name in xt.FILES:
            path = work / name
            if name == 'FDCONFIG.SYS':
                path.write_bytes(b'SWITCHES=/F\r\nSHELL=C:\\COMMAND.COM /P\r\n')
            else:
                at.mtools('mcopy', '-i', str(floppy), '::' + name, str(path), env=env)
            os.utime(path, (at.FILE_TIME, at.FILE_TIME))
            at.mtools('mcopy', '-m', '-i', volume, str(path), '::' + name, env=env)
        disk.replace(output)
    with output.open('rb') as image:
        print(output, hashlib.file_digest(image, 'sha256').hexdigest())


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--download', action='store_true', help='fetch pinned boot sources and NASM if missing')
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    try:
        build(args.output, args.download)
    except (at.ImageError, xt.ImageError, at.test386.Test386Error, OSError, subprocess.CalledProcessError) as error:
        parser.exit(1, f'{error}\n')
