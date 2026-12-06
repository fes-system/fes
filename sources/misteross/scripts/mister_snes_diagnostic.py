"""Build the original FES NTSC LoROM controller, audio and SRAM diagnostics."""
import argparse
from pathlib import Path
import struct
import subprocess
from tempfile import TemporaryDirectory


def build(output: Path, battery: bool) -> None:
    source = Path(__file__).resolve().parents[1] / "diagnostics/mister-snes"
    with TemporaryDirectory() as directory:
        obj = Path(directory) / "lorom.o"
        rom = Path(directory) / "lorom.sfc"
        options = ["-D", "BATTERY=1"] if battery else []
        subprocess.run(["ca65", *options, "-o", obj, source / "lorom.s"], check=True)
        subprocess.run(["ld65", "-C", source / "lorom.cfg", "-o", rom, obj], check=True)
        data = bytearray(rom.read_bytes())
    checksum = sum(data) & 0xffff
    struct.pack_into("<HH", data, 0x7fdc, checksum ^ 0xffff, checksum)
    with output.open("xb") as stream:
        stream.write(data)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    parser.add_argument("--battery", action="store_true")
    args = parser.parse_args()
    build(args.output, args.battery)
