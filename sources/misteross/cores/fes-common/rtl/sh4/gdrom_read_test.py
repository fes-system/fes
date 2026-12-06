"""Exercise the GDI track files, G1 and SH7091 with the split-clock BIOS probe."""
import os
import struct
import subprocess
import sys
from pathlib import Path


def main(build, nm):
    image = build / "gdrom-read.gdi"
    raw_header = b"\x00" + b"\xff" * 10 + b"\x00\x00\x02\x00\x01"
    with (build / "gdrom-read-low.bin").open("wb") as track:
        for sector in range(3):
            track.write(raw_header)
            for word in range(sector * 512, (sector + 1) * 512):
                track.write(struct.pack("<I", 0x76540000 + word))
            track.write(bytes(2352 - len(raw_header) - 2048))
    (build / "gdrom-read-audio.raw").write_bytes(bytes(2352))
    (build / "gdrom-read-high.bin").write_bytes(bytes(2048))
    image.write_text(
        '3\n1 0 4 2352 gdrom-read-low.bin 0\n2 3 0 2352 gdrom-read-audio.raw 0\n'
        '3 45000 4 2048 gdrom-read-high.bin 0\n',
        encoding="ascii",
    )
    symbols = subprocess.check_output([nm, build / "gdrom_read.o"], text=True)
    offset, = [int(line.split()[0], 16) for line in symbols.splitlines() if line.endswith(" pass")]
    # At the cycle cap either instruction of the terminal branch can have retired.
    loop = [0xac000000 + offset + delay for delay in (0, 2)]
    model = build / "bios-lpddr4"
    # The guest checks every DMA word through the shared LPDDR4 port.
    result = subprocess.run(
        [model / "Vfes_de25_dreamcast_system", build / "gdrom_read.bin", "400000"],
        cwd=model, env={**os.environ, "BIOS_GDROM_IMAGE": str(image)}, text=True,
        stdout=subprocess.PIPE, check=False,
    )
    print(result.stdout, end="")
    if result.returncode != 5 or not any(f"last PC {pc:08x}," in result.stdout for pc in loop):
        raise SystemExit("SH-4 did not reach the verified DMA completion loop")
    print("GD-ROM GDI two-sector guest DMA PASS")


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve(), sys.argv[2])
