#!/usr/bin/env python3
"""Compare the FES source=raw PNG with a verified P6 replay at native RGB565 precision."""
import argparse
import hashlib
import json
from pathlib import Path
import struct
import subprocess
import sys

SIZE = (640, 480)
HEADER = b"P6\n640 480\n255\n"


def unpack_png(path):
    with path.open("rb") as png:
        header = png.read(24)
    if (header[:16] != b"\x89PNG\r\n\x1a\n\0\0\0\rIHDR" or len(header) != 24 or
            struct.unpack(">II", header[16:]) != SIZE):
        raise ValueError(f"{path}: expected an unscaled 640x480 raw PNG")
    return subprocess.run(["ffmpeg", "-nostdin", "-loglevel", "error", "-xerror", "-f", "png_pipe",
                           "-i", str(path.resolve()), "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "rgb24", "-"],
                          check=True, stdout=subprocess.PIPE, timeout=30).stdout


def rgb565(rgb):
    if len(rgb) != 3 * SIZE[0] * SIZE[1]:
        raise ValueError("incomplete or oversized frame")
    result = bytearray()
    for r, g, b in zip(rgb[0::3], rgb[1::3], rgb[2::3]):
        result.extend(((g << 3 & 0xe0) | (b >> 3), (r & 0xf8) | (g >> 5)))
    return result


def compare(reference, observed):
    with reference.open("rb") as src:
        if src.read(len(HEADER)) != HEADER:
            raise ValueError("expected a 640x480 P6 frame from run.py")
        expected = rgb565(src.read(3 * SIZE[0] * SIZE[1] + 1))
    actual = rgb565(observed)
    count = 0
    first = None
    if actual != expected:
        for i in range(0, len(actual), 2):
            if actual[i:i+2] != expected[i:i+2]:
                if first is None:
                    y, x = divmod(i // 2, SIZE[0])
                    first = {"x": x, "y": y, "expected": expected[i:i+2][::-1].hex(),
                             "actual": actual[i:i+2][::-1].hex()}
                count += 1
    return {"pixels": len(actual) // 2, "mismatches": count, "first": first,
            "expected_rgb565le_sha256": hashlib.sha256(expected).hexdigest(),
            "observed_rgb565le_sha256": hashlib.sha256(actual).hexdigest()}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("reference", type=Path)
    parser.add_argument("capture", type=Path)
    args = parser.parse_args()
    result = compare(args.reference, unpack_png(args.capture))
    print(json.dumps(result, indent=2))
    return int(result["mismatches"] != 0)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        sys.exit(f"SST-1: {error}")
