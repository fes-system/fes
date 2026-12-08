#!/usr/bin/env python3
"""Pack the DE10 image's corresponding-source archive, deterministically.

The archive holds Buildroot legal-info for the image packages and toolchain,
FES's fes_window kernel module source, and SOURCE.md, which names the exact
upstream sources of the prebuilt kernel, kernel modules and U-Boot that the
boot media carry.

    image-sources-archive.py LEGAL_INFO_DIR OUTPUT --epoch EPOCH
"""
import argparse
import io
import os
from pathlib import Path
import stat
import tarfile
import tomllib

IMAGE = Path(__file__).resolve().parents[1]
ROOT = IMAGE.parent
TOP = "fes-linux-sources"
FES_REPOSITORY = "https://github.com/fes-system/fes"
KERNEL_REPOSITORY = "https://github.com/MiSTer-devel/Linux-Kernel_MiSTer"
IMAGE_CREATOR_REPOSITORY = "https://github.com/MiSTer-devel/Linux_Image_creator_MiSTer"


def source_notice(image=IMAGE, root=ROOT):
    lock = tomllib.loads((image / "build/target-image.sources.lock.toml").read_text())
    media = tomllib.loads((root / "boot-media.lock.toml").read_text())
    kernel, creator, buildroot = lock["kernel"], lock["image_creator"], lock["buildroot"]
    return f"""# Corresponding source for the FES DE10 Linux image

## Buildroot packages and toolchain

`legal-info/` is Buildroot's `make legal-info` output for the image's
packages, built from Buildroot commit `{buildroot['commit']}`. It holds each
package's licence texts (`licenses/`), its exact source archive and the
patches applied (`sources/`, `host-sources/`), and `manifest.csv`, which lists
every package with its version and licence. The image links a prebuilt copy of
the same Buildroot toolchain, so `legal-info` was generated from the
internal-toolchain configuration of the image's defconfig, which adds gcc,
glibc, binutils and the Linux kernel headers. gcc's licence texts (`COPYING3`
and `COPYING.RUNTIME`, for the libstdc++ and libgcc the image carries) are in
its source archive under `host-sources/`, because Buildroot does not list them
separately. FES's own `mister-runtime` is built from a local checkout of
{FES_REPOSITORY} and has no archive here.

## Linux kernel and kernel modules

The boot media carry the MiSTer Linux kernel `zImage_dtb` (SHA-256
`{creator['kernel_sha256']}`) and its kernel modules (`modules.tar.gz`,
SHA-256 `{creator['modules_sha256']}`), which the image installs the
Bluetooth drivers from. Both are prebuilt by MiSTer's image creator,
{IMAGE_CREATOR_REPOSITORY}, at commit `{creator['commit']}`. Their source is the MiSTer kernel,
{KERNEL_REPOSITORY}, at commit `{kernel['commit']}`, configured with
`{kernel['defconfig']}` (kernel release `{kernel['release']}`, device tree
`{kernel['dtb']}`). It is licensed GPL-2.0.

`fes-window/` is the source of FES's `fes_window.ko` kernel module (GPL-2.0),
built against that kernel commit.

## U-Boot

The boot media carry MiSTer's `uboot.img` (upstream SHA-256
`{media['uboot_upstream']['sha256']}`) with one change: its compiled-in
default environment loads `core=idle.rbf` instead of `core=menu.rbf`, and the
legacy-image CRC-32s are recomputed. The result has SHA-256
`{media['uboot']['sha256']}`. FES makes that change with
`scripts/media_uboot.py` in {FES_REPOSITORY}. U-Boot is licensed
GPL-2.0-or-later. The upstream `uboot.img` comes from MiSTer's image creator,
{IMAGE_CREATOR_REPOSITORY}, at commit `{creator['commit']}`.
"""


def members(legal_info, fes_window):
    """(archive path, source path) for every regular file, sorted by archive path."""
    found = []
    for base, prefix in ((legal_info, "legal-info"), (fes_window, "fes-window")):
        base = Path(base)
        for path in base.rglob("*"):
            info = path.lstat()
            if stat.S_ISDIR(info.st_mode):
                continue
            if not stat.S_ISREG(info.st_mode):
                raise ValueError(f"{path}: not a regular file")
            found.append((f"{TOP}/{prefix}/{path.relative_to(base).as_posix()}", path))
    return sorted(found)


def write_archive(legal_info, output, epoch, image=IMAGE, root=ROOT):
    legal_info = Path(legal_info)
    if not (legal_info / "manifest.csv").is_file():
        raise ValueError(f"{legal_info}: no Buildroot legal-info manifest.csv")
    notice = source_notice(image, root).encode()
    entries = members(legal_info, image / "kernel/fes-window")

    def info(name, size, mode=0o644):
        item = tarfile.TarInfo(name)
        item.size, item.mtime, item.mode = size, epoch, mode
        item.uid = item.gid = 0
        item.uname = item.gname = ""
        return item

    output = Path(output)
    temporary = output.with_name(output.name + f".new.{os.getpid()}")
    try:
        # Uncompressed: the sources are already-compressed upstream archives.
        with tarfile.open(temporary, mode="w", format=tarfile.PAX_FORMAT) as archive:
            archive.addfile(info(f"{TOP}/SOURCE.md", len(notice)), io.BytesIO(notice))
            for name, path in entries:
                mode = 0o755 if path.stat().st_mode & 0o111 else 0o644
                with path.open("rb") as stream:
                    archive.addfile(info(name, path.stat().st_size, mode), stream)
        temporary.replace(output)
    finally:
        temporary.unlink(missing_ok=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("legal_info")
    parser.add_argument("output")
    parser.add_argument("--epoch", type=int, required=True)
    args = parser.parse_args()
    write_archive(args.legal_info, args.output, args.epoch)


if __name__ == "__main__":
    main()
