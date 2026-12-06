"""Build a PC Engine CD diagnostic from a local System Card and IPL sector."""
import argparse
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

SECTOR_BYTES = 2048
BIOS_BYTES = 256 * 1024


def build(output: Path, bios: Path, ipl: Path) -> None:
    firmware = bios.read_bytes()
    bootstrap = ipl.read_bytes()
    if len(firmware) != BIOS_BYTES:
        raise ValueError("expected a headerless Japanese System Card")
    if len(bootstrap) != SECTOR_BYTES:
        raise ValueError("expected the first 2048-byte data sector of a PC Engine CD")
    source = Path(__file__).resolve().parents[1] / "diagnostics/mister-pce"
    with TemporaryDirectory() as temporary:
        obj = Path(temporary) / "diagnostic.o"
        binary = Path(temporary) / "diagnostic.bin"
        subprocess.run(["ca65", "-D", "TEST_CD=1", str(source / "hucard.s"), "-o", str(obj)], check=True)
        subprocess.run(["ld65", "-C", str(source / "cd.cfg"), "-o", str(binary), str(obj)], check=True)
        payload = binary.read_bytes()

    # The System Card loads sector 1 into $3000. Zero extra load sectors
    # select an entry point within that RAM sector, expressed as an offset.
    header = bytearray(128)
    header[6] = 0x80
    header[8:13] = bytes(range(5))
    identity = b"PC Engine CD-ROM SYSTEM\0Copyright HUDSON SOFT / NEC Home Electronics,Ltd.\0"
    header[32:32 + len(identity)] = identity
    disc = bootstrap + header + payload
    output.write_bytes(b"FESPCD1\0" + firmware + disc)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    parser.add_argument("--bios", type=Path, required=True)
    parser.add_argument("--ipl", type=Path, required=True)
    args = parser.parse_args()
    build(args.output, args.bios, args.ipl)
