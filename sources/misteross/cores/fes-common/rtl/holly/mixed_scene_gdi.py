"""Wrap an independently built Holly scene payload in the diagnostic GDI."""

import argparse
import hashlib
from pathlib import Path
import shutil
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / 'sh4'))
from gdrom_boot_test import BIOS_SHA256, make_flash, make_image  # noqa: E402


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--bios', type=Path, required=True)
    parser.add_argument('--bootstrap', type=Path, required=True)
    parser.add_argument('--iso-tool', default='genisoimage')
    parser.add_argument('payload', type=Path)
    parser.add_argument('output', type=Path)
    args = parser.parse_args()
    bios = args.bios.read_bytes()
    if hashlib.sha256(bios).hexdigest() != BIOS_SHA256:
        parser.error('the fixture requires the Japanese retail v1.004 BIOS')
    args.output.mkdir(parents=True, exist_ok=False)
    make_image(bios, args.payload.read_bytes(), args.bootstrap.read_bytes(), args.iso_tool,
               args.output / 'gdrom-boot.gdi')
    (args.output / 'gdrom-boot-flash.bin').write_bytes(make_flash(2427285600))
    shutil.copyfile(args.payload, args.output / 'mixed.bin')


if __name__ == '__main__':
    main()
