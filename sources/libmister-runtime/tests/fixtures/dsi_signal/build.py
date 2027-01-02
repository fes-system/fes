# SPDX-License-Identifier: GPL-3.0-or-later
"""Build the original Signal Match development title with a public AES test key."""
import argparse
import hashlib
from pathlib import Path
import struct
import subprocess
import tempfile


def volume():
    image = bytearray(65536)
    image[:11] = b"\xeb\x3c\x90FES     "
    struct.pack_into("<HBHBHHBHHH", image, 11, 512, 1, 1, 2, 32, 128, 0xf8, 1, 1, 1)
    image[510:512] = b"\x55\xaa"
    for start in (512, 1024):
        image[start:start+5] = bytes.fromhex("f8ffffff0f")
    image[1536:1547] = b"SCORE   DAT"
    image[1547] = 0x20
    struct.pack_into("<HI", image, 1536+26, 2, 1)
    image[2560] = 255
    return image


def build(output, cross):
    image = bytearray(0x4000)
    image[:16] = b"SIGNAL MATCHKFSE"
    image[18] = 3
    image[28] = 3
    image[0x380:0x390] = b"FES-CTR-TITLE-01"
    struct.pack_into("<4I", image, 0x230, 0x4b465345, 0x30004, 65536, 0)
    with tempfile.TemporaryDirectory() as work:
        tmp = Path(work)
        (tmp/"OWNER").write_text("owner: FES Signal Match builder\npurpose: ARM objects\nwhen: after linking\n")
        for cpu, base, dest, entry, extra, counter in (
                (9, 0x02000000, 0x02c20000, 0x20, 0x1c0, 0x390),
                (7, 0x03800000, 0x02e80000, 0x30, 0x1d0, 0x3a0)):
            subprocess.run([cross+"as", "-o", tmp/"cpu.o", Path(__file__).with_name(f"arm{cpu}.S")], check=True)
            subprocess.run([cross+"ld", f"-Ttext={dest:#x}", "-o", tmp/"cpu.elf", tmp/"cpu.o"], check=True)
            subprocess.run([cross+"objcopy", "-O", "binary", "-j", ".text", tmp/"cpu.elf", tmp/"cpu.bin"], check=True)
            text = (tmp/"cpu.bin").read_bytes()
            # The NTR entry is only a trampoline. All game and save logic is encrypted.
            struct.pack_into("<4I", image, entry, len(image), base, base, 8)
            image.extend(struct.pack("<2I", 0xe51ff004, dest))
            iv = hashlib.sha256(bytes([cpu])+text).digest()[:16]
            image[counter:counter+16] = iv
            struct.pack_into("<4I", image, extra, len(image), 0, dest, len(text))
            image.extend(subprocess.check_output(["openssl","enc","-aes-128-ctr","-nosalt",
                         "-K",b"FES-CTR-TEST-001".hex(),"-iv",iv.hex()], input=text))
    struct.pack_into("<I", image, 0x3b0, len(image))
    image.extend(volume())
    struct.pack_into("<2I", image, 0x80, len(image), 0x4000)
    output.write_bytes(image)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    parser.add_argument("--cross", default="arm-none-eabi-")
    args = parser.parse_args()
    build(args.output, args.cross)
