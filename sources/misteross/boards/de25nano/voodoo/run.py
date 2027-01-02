#!/usr/bin/env python3
"""Build the SST-1 bench, run the offline suite, optionally replay four local Glide captures."""
import argparse
import hashlib
import os
from pathlib import Path
import re
import struct
import subprocess
import sys

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT))
from scripts import verilator_tools  # noqa: E402
from boards.de25nano.voodoo import build as machine  # noqa: E402

RTL = ("fes_sst1_pkg.sv", "fes_sst1_fifo.sv", "fes_sst1_plane.sv", "fes_sst1_spans.sv",
       "fes_sst1_slice.sv", "fes_sst1_p8.sv", "fes_sst1_texture.sv", "fes_sst1_raster.sv", "fes_sst1.sv", "fes_sst1_de25.sv")
PLAYER = ("fes_sst1_sequencer.sv", "fes_sst1_player.sv", "fes_sst1_rom_de25.sv")
TOP = "fes_sst1_tb"

# Captures are external inputs, never fetched by the build. Prefix lengths
# precede the first TMU0 upload. The last column pins the full RGB565 replay
# expanded to a P6 file, not a reference image from original hardware.
CAPTURES = {
    "test02": (1377, "1407c84a9d666ea84a10d849f6098c0f2b5582bb06d4865b017adbaeaa4eb06a",
               "f7f04590314c5db29afa094e2ef2e1ca4a7f1c574159fd1b9eb3c66b3db01eb3"),
    "test04": (392, "2e2da2ef09491a924bc15bde31ae52f1127a619483499e41a6afc4ebe91c36e9",
               "e607eb7dadfd2a188a66a95c96a6f96afc05dff8728dced7f7e7c33ffaa0088b"),
    "test16": (2175, "0f2b08f80311b8aaa287515185c0343592e68bb2aef53020df11f61a586126cd",
               "bfffafe56fba20ecda286f2f99f46cd2ae61d1dbad3d779a5cfa63ceabfa167d"),
    "test28": (413, "1c2ac801662b15d240e89d1137811f5a273604e43d36de02a86795243bddffaa",
               "de41fb575e06f3d3630b5a527ade61ec58e0194d430973c657019a6eb40dfdf8"),
}


def verify(path, expected):
    with path.open('rb') as src:
        actual = hashlib.file_digest(src, 'sha256').hexdigest()
    if actual != expected:
        raise ValueError(f"{path}: expected SHA-256 {expected}, got {actual}")


def read_rom(rom):
    with rom.open("rb") as src:
        image = src.read(8192 * 15 + 1)
    if not re.fullmatch(rb"(?:[a-f0-9]{5}[048c][a-f0-9]{8}\n){1,8192}", image):
        raise ValueError("expected 1 to 8192 aligned 56-bit replay words from --rom-out")
    return image


def cartridge(rom):
    """Pack a checked replay ROM into little-endian SST-1 BAR records."""
    return b"".join(struct.pack("<II", int(word[:6], 16), int(word[6:], 16))
                    for word in read_rom(rom).splitlines())


def replay_rom(exe, src, dest, image=None):
    subprocess.run([exe, "--trace", src, "--rom-out", dest], check=True, timeout=120)
    options = ["--image", image] if image else []
    subprocess.run([exe, "--trace", src, "--rom-in", dest, *options], check=True, timeout=120)


def check_cartridge(board, rom, image, *, fifty=False):
    pending = rom.with_suffix(".sst.pending")
    pending.write_bytes(cartridge(rom))
    subprocess.run([board, image, pending, "50" if fifty else "60"], check=True, timeout=180)
    dest = rom.with_suffix(".sst")
    pending.replace(dest)
    print(f"Verified cartridge -> {dest}", flush=True)


def write_capture(src, commands):
    header = struct.pack("<16I", 0x564f4f44, 1, 1, 4, 4, 1, 0, 0, 0, 0, 0, len(commands), 0, 0, 0, 0)
    src.write_bytes(header + b"".join(struct.pack("<6I", 0, 0, min(a >> 22, 2)*2, a, d & 0xffffffff, n)
                                      for a, d, n in commands))


def expect_rejection(exe, reason, *args):
    result = subprocess.run([exe, *args], capture_output=True, timeout=30, text=True)
    if result.returncode != 1 or reason not in result.stderr:
        raise ValueError(f"expected {reason!r} from {args}, got {result.returncode} {result.stderr}")


def offline_rom(exe, out):
    # A full 8192-word ROM from a small RLE input. A clear blocks dequeue
    # long enough to fill the FIFO. The final swap must wait for retrace.
    commands = [(0x110, 0x4201, 1), (0x118, 640, 1), (0x11c, 480, 1),
                (0x148, 0x1e90ff, 1), (0x124, 0, 1), (0x120, 0, 8186), (0x128, 1, 1)]
    src = out / "clear.bin"
    write_capture(src, commands)
    replay_rom(exe, src, out / "clear.hex", out / "clear.ppm")

    # A self-contained, fixed-point first frame. Coordinates are in 1/16
    # pixels, colours and per-pixel derivatives are in units of 1/4096.
    commands = [(0x110, 0x4301), (0x118, 640), (0x11c, 480), (0x148, 0), (0x124, 0),
                (0x104, 1 << 26),
                (0x08, 320*16), (0x0c, 48*16), (0x10, 64*16), (0x14, 432*16),
                (0x18, 576*16), (0x1c, 432*16),
                (0x20, 255*4096), (0x24, 0), (0x28, 0),
                (0x40, 0), (0x44, -2040), (0x48, 2040),
                (0x60, -2720), (0x64, 1360), (0x68, 1360),
                (0x80, 1 << 31), (0x128, 1)]
    src = out / "triangle.bin"
    write_capture(src, [(a, d, 1) for a, d in commands])
    image = out / "triangle.ppm"
    replay_rom(exe, src, out / "triangle.hex", image)
    # Independent pixel-centre evaluation of the three gradients with the
    # full 4x4 Bayer matrix, including its low bit before RGB565 truncation.
    verify(image, "4b17f162bd222f5bff0e3cb9715fbe1830e195358d32ae116ff874e945341676")
    print(f"Offline triangle -> {image}", flush=True)
    expect_rejection(exe, "ROM does not match", "--trace", src, "--rom-in", out / "clear.hex")
    overflow = out / "oversized.bin"
    write_capture(overflow, [(0x120, 0, 8193)])
    expect_rejection(exe, "at most 8192", "--trace", overflow, "--rom-out", out / "oversized.hex")


def palette_depth(exe, board, out):
    # Two intersecting depth planes. Palette replacement changes the
    # second triangle without invalidating the cached checkerboard.
    commands = [(0x110, 0x4601), (0x118, 640), (0x11c, 480), (0x148, 0x102038),
                (0x130, 65535), (0x124, 0), (0x114, 0x10), (0x432100, 0x07e0f800),
                (0x104, 0x0c000005), (0x304, 20 + 20*64), (0x300, 0x80000500)]
    for y in range(8):
        for x in (0, 4):
            commands.append((0x8a0000 + y*512 + x, 0x01000100 if y%2 else 0x00010001))
    commands += [(0x300, 0x0c261506), (0x110, 0x4731), (0x54, 2 << 18), (0x78, 2 << 18),
                 (0x334, 0x800855cc), (0x338, 0x805dfbe5),
                 (8, 112*16), (12, 96*16), (16, 480*16), (20, 96*16),
                 (24, 288*16), (28, 400*16), (0x2c, 200<<12), (0x4c, 1<<12), (0x80, 0),
                 (0x334, 0x80cf2455), (0x338, 0x80ffbf40),
                 (8, 360*16), (12, 64*16), (16, 168*16), (20, 352*16),
                 (24, 544*16), (28, 352*16), (0x2c, 400<<12), (0x4c, 0),
                 (0x80, 1<<31), (0x128, 1)]
    src, rom, image = (out / ("palette-depth." + ext) for ext in ("bin", "hex", "ppm"))
    write_capture(src, [(a, d, 1) for a, d in commands])
    replay_rom(exe, src, rom, image)
    check_cartridge(board, rom, image)


def live_texture(exe, out):
    # Self-contained tile stream. It must read SDRAM alongside LPDDR scanout.
    commands = [(0x110, 0x4201), (0x118, 640), (0x11c, 480), (0x148, 0x263e58),
                (0x124, 0), (0x104, 0x0c000005), (0x30c, 0), (0x304, 20 + 20*64),
                (0x300, 0x80000200)]
    for y in range(8):
        for x in (0, 4):
            value = sum(((x + i + y*8)*4) << (8*i) for i in range(4))
            commands.append((0x8a0000 + y*512 + x, value))
    commands += [(0x300, 0x0c261200), (8, 160*16), (12, 144*16), (16, 480*16),
                 (20, 144*16), (24, 160*16), (28, 336*16), (0x54, 2 << 18),
                 (0x78, 2 << 18), (0x80, 0), (0x128, 1)]
    src, rom = out / "tile.bin", out / "tile.hex"
    write_capture(src, [(a, d, 1) for a, d in commands])
    replay_rom(exe, src, rom, out / "tile.ppm")
    (out / "tile.sst").write_bytes(cartridge(rom))


def compile_sim(cmd, log):
    with log.open("w") as f:
        result = subprocess.run(cmd, stdout=f, stderr=subprocess.STDOUT, timeout=300)
    if result.returncode:
        print("\n".join(log.read_text().splitlines()[-40:]), file=sys.stderr)
        raise ValueError(f"Verilator failed, see {log}")


def span_sim(verilator, out):
    dest = out / "spans"
    if not dest.exists():
        dest.mkdir()
        (dest / "OWNER").write_text("owner: FES / DE25 Voodoo simulation / run.py\n"
                                    "purpose: clipped triangle edges and row handshakes\n"
                                    "when: simulation results no longer needed\n")
    cmd = [verilator, "-Wall", "--assert", "--cc", "--exe", "--build", "-j", "2",
           "--Mdir", str(dest), "--top-module", "fes_sst1_spans", "-CFLAGS", "-std=c++17 -O2",
           HERE / "fes_sst1_spans.sv", HERE / "sim/spans.cpp"]
    compile_sim(cmd, dest / "build.log")
    subprocess.run([dest / "Vfes_sst1_spans"], check=True, timeout=60)


def cpu_sim(verilator, out):
    dest = out / "ia32"
    if not dest.exists():
        dest.mkdir()
        (dest / "OWNER").write_text("owner: FES / DE25 Voodoo simulation / run.py\n"
                                    "purpose: flat protected-mode CPU test\n"
                                    "when: simulation results no longer needed\n")
    cmd = [verilator, "-Wall", "-Wno-UNUSEDSIGNAL", "--assert", "--cc", "--exe",
           "--build", "-j", "2", "--Mdir", str(dest), "--top-module", "fes_sst1_dma",
           "-CFLAGS", "-std=c++17 -O2", HERE / "ia32/fes_ia32_ring.sv",
           HERE / "fes_sst1_dma.sv", HERE / "sim/guest_memory.cpp"]
    compile_sim(cmd, dest / "guest-memory-build.log")
    subprocess.run([dest / "Vfes_sst1_dma"], check=True, timeout=60)
    obj = dest / "guest.o"
    program = dest / "test.bin"
    subprocess.run(["as", "--32", "-o", obj, HERE / "ia32/test.S"], check=True, timeout=30)
    subprocess.run(["objcopy", "-O", "binary", "-j", ".text", obj, program], check=True, timeout=30)
    cmd = [verilator, "-Wall", "-Wno-UNUSEDSIGNAL", "--assert", "--cc", "--exe",
           "--build", "-j", "2", "--Mdir", str(dest), "--top-module", "fes_ia32",
           "-CFLAGS", "-std=c++17 -O2",
           *[ROOT.parents[1] / path for path in machine.IA32], HERE / "ia32/test.cpp"]
    compile_sim(cmd, dest / "build.log")
    subprocess.run([dest / "Vfes_ia32", program], check=True, timeout=60)

    cmd = [verilator, "--assert", "--cc", "--exe", "--build", "-j", "2",
           "--Mdir", str(dest), "--top-module", "fes_ia32_link", "-CFLAGS", "-std=c++17 -O2",
           HERE / "ia32/fes_ia32_link.sv", HERE / "sim/status.cpp"]
    compile_sim(cmd, dest / "status-build.log")
    subprocess.run([dest / "Vfes_ia32_link"], check=True, timeout=30)

    # Test the polled timer across the complete host handshake, including
    # a swap that stays blocked for more than two wall-clock ticks.
    cmd = [verilator, "--assert", "--cc", "--exe", "--build", "-j", "2",
           "--Mdir", str(dest), "--top-module", "tb_timer", "-CFLAGS", "-std=c++17 -O2",
           *[ROOT.parents[1] / path for path in machine.IA32],
           HERE / "sim/tb_timer.sv", HERE / "sim/timer.cpp"]
    compile_sim(cmd, dest / "timer-build.log")
    subprocess.run([dest / "Vtb_timer"], check=True, timeout=150)

    # Check values, tags, precision flags and result-port contention
    # independently of the instruction-level test.
    cmd = [verilator, "-Wall", "-Wno-UNUSEDSIGNAL", "--assert", "--cc", "--exe",
           "--build", "-j", "2", "--Mdir", str(dest), "--top-module", "fes_ia32_real53",
           "-CFLAGS", "-std=c++17 -O2 -frounding-math -ffp-contract=off -UNDEBUG",
           *[ROOT.parents[1] / path for path in machine.IA32
             if path.endswith(("fes_x87_pkg.sv", "fes_ia32_fdiv53.sv", "fes_ia32_real53.sv"))],
           HERE / "ia32/real53.cpp"]
    compile_sim(cmd, dest / "real53-build.log")
    subprocess.run([dest / "Vfes_ia32_real53"], check=True, timeout=60)


def board_sim(verilator, out):
    # Stage the same component files the board recipe hands to Qsys.
    staged = out / "board"
    if not staged.exists():
        staged.mkdir()
        (staged / "OWNER").write_text("owner: FES / DE25 Voodoo simulation / run.py\n"
                                      "purpose: managed component simulation\n"
                                      "when: simulation results no longer needed\n")
    files, _, _ = machine.board.component_files(machine, machine.board.capture(machine))
    for name, data in files.items():
        path = staged / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
    ordered = tuple(Path(path).name for path in machine.IA32) + machine.CARD
    other = sorted(name for name in files if name.endswith((".v", ".sv")) and name not in ordered)
    cmd = [verilator, "--assert", "--cc", "--exe", "--build", "-j", "2",
           "--Mdir", str(staged), "--top-module", machine.COMPONENT, "-CFLAGS", "-std=c++17 -O2",
           "-I" + str(staged), "-I" + str(staged / "generated"),
           *[staged / name for name in (*ordered, *other)], HERE / "sim" / "fes_tmu_pll.sv", HERE / "sim" / "board.cpp"]
    compile_sim(cmd, staged / "build.log")
    return staged / ("V" + machine.COMPONENT)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--verilator", default=os.environ.get("VERILATOR", "verilator"))
    parser.add_argument("--build-dir", type=Path, default=ROOT / "build/sim/de25-voodoo")
    inputs = parser.add_mutually_exclusive_group()
    inputs.add_argument("--cpu-only", action="store_true", help="test only the standalone IA-32 processor")
    inputs.add_argument("--captures", type=Path, help="directory containing test02/04/16/28.bin")
    inputs.add_argument("--trace", type=Path, help="verify a local v1 trace and export a .sst cartridge")
    inputs.add_argument("--bar", type=Path, help="replay a private DOSBox-X tap prefix")
    parser.add_argument("--records", type=int, help="number of raw BAR writes to replay")
    args = parser.parse_args()
    if args.bar is not None:
        if args.records is None or not 1 <= args.records <= 16*1024*1024:
            parser.error("--bar requires --records between 1 and 16777216")
    elif args.records is not None:
        parser.error("--records requires --bar")
    if verilator_tools.lease_required() and not verilator_tools.held_verilator_lease():
        parser.error("run through scripts/verilator_jobs.py on this host")
    out = args.build_dir.resolve()
    if not out.exists():
        out.mkdir(parents=True)
        (out / "OWNER").write_text("owner: FES / DE25 Voodoo simulation / run.py\n"
                                   "purpose: local Verilator products and replay images\n"
                                   "when: simulation results no longer needed\n")
    if args.cpu_only or not (args.bar or args.trace):
        cpu_sim(args.verilator, out)
        if args.cpu_only:
            return
        span_sim(args.verilator, out)
    cmd = [args.verilator, "-Wall", "--assert", "--cc", "--exe", "--build", "-j", "2",
           "--Mdir", str(out), "--top-module", TOP, "-CFLAGS", "-std=c++17 -O2",
           *[HERE / name for name in RTL + PLAYER], HERE / "sim" / (TOP + ".sv"),
           *[HERE / "sim" / name for name in ("replay.cpp", "reference.cpp", "tests.cpp")]]
    compile_sim(cmd, out / "build.log")
    exe = out / ("V" + TOP)
    if args.bar is not None:
        subprocess.run([exe, "--bar", args.bar, "--records", str(args.records)], check=True, timeout=3600)
        return
    board = board_sim(args.verilator, out)
    if args.trace:
        with args.trace.open("rb") as src:
            name = hashlib.file_digest(src, "sha256").hexdigest()
        rom, image = out / (name + ".hex"), out / (name + ".ppm")
        if args.trace.resolve() in (rom.with_suffix(".sst").resolve(), rom.with_suffix(".sst.pending").resolve()):
            raise ValueError("output would overwrite the input trace")
        replay_rom(exe, args.trace, rom, image)
        check_cartridge(board, rom, image)
        return
    subprocess.run([exe], check=True, timeout=120)
    offline_rom(exe, out)
    for mode in ("built-in", "faults"):
        subprocess.run([board, out / "triangle.ppm", mode], check=True, timeout=180)
    check_cartridge(board, out / "triangle.hex", out / "triangle.ppm")
    check_cartridge(board, out / "clear.hex", out / "clear.ppm", fifty=True)
    subprocess.run([board, out / "triangle.ppm", "application"], check=True, timeout=240)
    palette_depth(exe, board, out)
    live_texture(exe, out)
    for rate in ("50", "60"):
        subprocess.run([board, out / "triangle.ppm", "live", rate], check=True, timeout=180)
    subprocess.run([board, out / "triangle.ppm", "dma", "60"], check=True, timeout=180)
    if args.captures:
        for name, (prefix, digest, image_digest) in CAPTURES.items():
            src = args.captures / (name + ".bin")
            verify(src, digest)
            image = out / (name + ".ppm")
            print(f"{src} -> {image}", flush=True)
            for options in (["--fifo-only"], ["--records", str(prefix)]):
                subprocess.run([exe, "--trace", src, *options], check=True, timeout=120)
            replay_rom(exe, src, out / (name + ".hex"), image)
            verify(image, image_digest)
            check_cartridge(board, out / (name + ".hex"), image)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        sys.exit(f"SST-1: {error}")
