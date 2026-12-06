"""Build the original FES mapper-0 and battery-backed MMC1 diagnostics."""
import argparse
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def build(output: Path, battery: bool) -> None:
    source = Path(__file__).resolve().parents[1] / "diagnostics/mister-nes"
    with TemporaryDirectory() as directory:
        obj = Path(directory) / "ntsc.o"
        prg = Path(directory) / "ntsc.prg"
        options = ["-D", "BATTERY=1"] if battery else []
        subprocess.run(["ca65", *options, "-o", obj, source / "ntsc.s"], check=True)
        subprocess.run(["ld65", "-C", source / "ntsc.cfg", "-o", prg, obj], check=True)
        code = prg.read_bytes()
    header = bytearray(b"NES\x1a" + bytes([2, 1]) + bytes(10))
    if battery:
        header[6:8] = bytes([0x12, 0x08])
        header[10] = 0x70  # NES 2.0 NVRAM shift for 8 KiB, no volatile RAM.
    chr_data = bytearray(8192)
    for color in range(1, 4):
        low = 0xff if color & 1 else 0
        high = 0xff if color & 2 else 0
        chr_data[color * 16:(color + 1) * 16] = bytes([low] * 8 + [high] * 8)
    with output.open("xb") as rom:
        rom.write(header + code + chr_data)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    parser.add_argument("--battery", action="store_true")
    args = parser.parse_args()
    build(args.output, args.battery)
