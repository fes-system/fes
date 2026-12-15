#!/usr/bin/env python3
"""Reassemble an offline Holly replay from a Flycast TA list and render state."""

import argparse
import re
import shutil
import struct
from pathlib import Path


# Registers latched by Holly at TA_LIST_INIT. The region, background,
# framebuffer, fog and palette still belong to STARTRENDER.
TA_CONFIG = (0x49, 0x4A, 0x4B, 0x4C, 0x4F, 0x50, 0x59)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("capture", type=Path, help="prefix of .pvr_regs, .vram64, .ta-<context> and optional .ta_regs")
    parser.add_argument("scene", type=Path, help="new prefix for .events and .vram64")
    args = parser.parse_args()
    capture, scene = args.capture, args.scene
    files = sorted(capture.parent.glob(capture.name + ".ta-*"))
    if len(files) != 1:
        parser.error("expected a single TA context")
    packets = files[0].read_bytes()
    vram = Path(str(capture) + ".vram64")
    pvr = Path(str(capture) + ".pvr_regs").read_bytes()
    if not packets or len(packets) % 32 or vram.stat().st_size != 8 << 20:
        parser.error("expected aligned TA packets and 8 MiB VRAM")
    if len(pvr) < 0x400:
        parser.error("PVR register image must include all 128 fog-table words at 0x200–0x3fc")
    regs = list(struct.unpack_from("<128I", pvr))

    # A game can prepare the next list before starting this render. The
    # context in the packet filename is Flycast's original TA_OL_BASE.
    context = files[0].name.removeprefix(capture.name + ".ta-")
    if not re.fullmatch(r"[0-9a-fA-F]{1,8}", context):
        parser.error("expected a hexadecimal TA context address")
    init = Path(str(capture) + ".ta_regs")
    if init.exists():
        image = init.read_bytes()
        if len(image) < 0x200:
            parser.error("TA register image must include the first 0x200 bytes of PVR registers")
        list_regs = struct.unpack_from("<128I", image)
        for index in TA_CONFIG:
            regs[index] = list_regs[index]
    if regs[0x49] != int(context, 16):
        parser.error("TA_OL_BASE differs from the packet context, supply matching TA_LIST_INIT registers in .ta_regs")

    # Flycast does not write the TA's ISP parameters into guest VRAM.
    # Its STARTRENDER snapshot does contain the CPU's background strip,
    # sometimes at the address where this replay begins reconstructing ISP
    # data. Leave that block intact and let Holly generate its pointers from
    # the next aligned position in the same ISP allocation.
    bg = regs[0x23]
    original_isp = regs[0x4A]
    if ((bg >> 24) & 7) == 1:
        bg_start = (regs[8] & 0x700000) + (((bg >> 3) & 0x1FFFFF) * 4)
        bg_end = bg_start + 60 + (bg & 7) * 16
        if original_isp < bg_end and bg_start <= regs[0x4C]:
            relocated = (bg_end + 31) & ~31
            if relocated >= regs[0x4C] or (relocated ^ original_isp) & 0x700000:
                parser.error("background overlaps the ISP allocation without room in its bank")
            regs[0x4A] = relocated
            print(f"Preserved guest background at {bg_start:#08x}; replay ISP starts at {relocated:#08x}")

    shutil.copyfile(vram, Path(str(scene) + ".vram64"))
    with Path(str(scene) + ".events").open("w") as events:
        for index, value in enumerate(regs):
            if index not in (5, 0x51, 0x58):
                print(f"S {index:x} {value:x}", file=events)
        for index, (value,) in enumerate(struct.iter_unpack("<I", pvr[0x200:0x400])):
            print(f"F {index:x} {value & 0xFFFF:x}", file=events)
        if len(pvr) >= 0x2000:
            for index, (value,) in enumerate(struct.iter_unpack("<I", pvr[0x1000:0x2000])):
                print(f"P {index:x} {value:x}", file=events)
        print("R 2 51 80000000", file=events)
        for index, (word,) in enumerate(struct.iter_unpack("<I", packets)):
            print(f"T {4 + 2*index:x} {word:x} {int(index % 8 == 7)}", file=events)
        print(f"R {4 + len(packets)//2:x} 5 1", file=events)


if __name__ == "__main__":
    main()
