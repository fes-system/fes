#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Prepare the public/private save volumes for a DSiWare title in a local title tree."""
import argparse
import os
from pathlib import Path
import stat
import struct
import subprocess
import tempfile


def create_volume(path, size):
    def existing():
        try:
            info = path.lstat()
        except FileNotFoundError:
            return False
        if not stat.S_ISREG(info.st_mode) or info.st_size != size:
            raise ValueError(f"unexpected save type or length: {path}")
        return True

    if existing():
        return
    with tempfile.NamedTemporaryFile(dir=path.parent, prefix=".format-") as image:
        image.truncate(size)
        sectors = size // 512
        subprocess.run(["mformat", "-i", image.name, "-T", str(sectors),
                        "-h", "1", "-s", "1", "-r", "2" if size < 0x8c000 else "32",
                        "::"], check=True)
        os.fsync(image.fileno())
        try:
            os.link(image.name, path)
        except FileExistsError:
            existing()
        directory = os.open(path.parent, os.O_DIRECTORY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)


def prepare(title, root):
    with title.open("rb") as stream:
        header = stream.read(0x240)
    if len(header) < 0x240 or header[0x12] != 3:
        raise ValueError("expected a DSiWare header")
    ident, category, public, private = struct.unpack_from("<4I", header, 0x230)
    if category != 0x30004 or not ident:
        raise ValueError("expected an installed DSiWare title ID")
    sizes = (public, private)
    if any(n and (n < 8192 or n > 128 << 20 or n % 512) for n in sizes):
        raise ValueError("unsupported save volume size")
    directory = root / "title" / f"{category:08x}" / f"{ident:08x}" / "data"
    directory.mkdir(parents=True, exist_ok=True)
    for name, size in zip(("public.sav", "private.sav"), sizes):
        if size:
            create_volume(directory / name, size)
    return directory


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("title", type=Path)
    parser.add_argument("root", type=Path, help="host directory for the installed-title tree")
    args = parser.parse_args()
    print(prepare(args.title, args.root))
