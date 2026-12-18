#!/usr/bin/env python3
"""Cross-compile and verify the EL3 Dual-Boot Trampoline in OCRAM."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys

HERE = Path(__file__).resolve().parent
DUALBOOT_DIR = HERE.parent
FW_DIR = DUALBOOT_DIR.parent / "firmware"
ROOT = HERE.parents[3]

sys.path.insert(0, str(DUALBOOT_DIR.parent))
from experiment import require_experiment

OCRAM_BASE = 0x40000
OCRAM_IMAGE_LIMIT = 0x4A000
MAX_BIN_BYTES = 0xA000


def sha_bytes(data):
    return hashlib.sha256(data).hexdigest()


def sha_file(path):
    return sha_bytes(Path(path).read_bytes())


def verify_elf(readelf, elf_path):
    secs = subprocess.check_output([str(readelf), "-S", "-W", str(elf_path)],
                                   text=True, timeout=30)
    syms = subprocess.check_output([str(readelf), "-s", "-W", str(elf_path)],
                                   text=True, timeout=30)
    for line in syms.splitlines():
        fields = line.split()
        if len(fields) >= 8 and fields[6] == "UND":
            raise ValueError("undefined symbol in trampoline ELF: " + line.strip())
    checked_sections = {}
    for line in secs.splitlines():
        line = line.strip()
        if not line.startswith("["):
            continue
        idx_end = line.find("]")
        if idx_end < 0:
            continue
        rest = line[idx_end + 1:].split()
        if len(rest) < 6:
            continue
        name, _typ, addr_hex, _off, size_hex = rest[0], rest[1], rest[2], rest[3], rest[4]
        flags = rest[6] if len(rest) > 6 else ""
        if "A" not in flags:
            continue
        addr = int(addr_hex, 16)
        size = int(size_hex, 16)
        if size == 0:
            continue
        if addr < OCRAM_BASE or addr + size > OCRAM_IMAGE_LIMIT:
            raise ValueError(
                f"trampoline section {name} [{hex(addr)}, {hex(addr + size)}) "
                f"escapes OCRAM window [{hex(OCRAM_BASE)}, {hex(OCRAM_IMAGE_LIMIT)})"
            )
        if name in (".dynamic", ".dynsym", ".dynstr", ".interp", ".rela.dyn", ".got.plt"):
            raise ValueError("trampoline ELF must be static non-PIE (found " + name + ")")
        checked_sections[name] = {"addr": addr, "size": size}
    if ".text" not in checked_sections:
        raise ValueError("trampoline ELF lacks .text section")
    return checked_sections


def resolve_cross_tool(cross_prefix, suffix):
    candidate = cross_prefix + suffix
    if "/" in candidate:
        path = Path(candidate).resolve()
        if not path.is_file() or not os.access(path, os.X_OK):
            raise ValueError("missing executable cross tool: " + candidate)
        return path
    found = shutil.which(candidate)
    if not found:
        raise ValueError("missing cross tool on PATH: " + candidate)
    return Path(found).resolve()


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cross-prefix", default="aarch64-linux-gnu-",
                        help="AArch64 cross toolchain prefix (e.g. aarch64-linux-gnu-)")
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args(argv)

    require_experiment()
    output = args.output.absolute()
    if output.exists() or output.is_symlink():
        raise ValueError("trampoline output already exists: " + str(output))
    if not output.is_relative_to(ROOT / "out") or ".." in output.parts:
        raise ValueError("trampoline output must be a fresh directory beneath out/")

    gcc = resolve_cross_tool(args.cross_prefix, "gcc")
    objcopy = resolve_cross_tool(args.cross_prefix, "objcopy")
    readelf = resolve_cross_tool(args.cross_prefix, "readelf")

    sources = (
        DUALBOOT_DIR / "dualboot_abi.h",
        HERE / "trampoline_core.h",
        HERE / "trampoline_core.c",
        HERE / "trampoline_splash.h",
        HERE / "trampoline_splash.c",
        HERE / "trampoline.c",
        HERE / "trampoline.S",
        HERE / "trampoline.ld",
        FW_DIR / "nano_cold.h",
        FW_DIR / "nano_cold.c",
        FW_DIR / "nano_cold_mmio.inc",
        FW_DIR / "nano_boot.h",
        FW_DIR / "nano_bridges.h",
        FW_DIR / "nano_firmware_ram.h",
    )
    source_digests = {str(p.relative_to(ROOT)): sha_file(p) for p in sources}

    output.mkdir(parents=True)
    elf = output / "dualboot-trampoline.elf"
    binary = output / "dualboot-trampoline.bin"

    cflags = [
        "-std=c11", "-O2", "-ffreestanding", "-nostdlib",
        "-fno-pic", "-fno-pie", "-mcmodel=small",
        "-mgeneral-regs-only", "-mstrict-align",
        "-Wall", "-Wextra", "-Werror",
        "-fno-tree-loop-distribute-patterns",
        "-I" + str(DUALBOOT_DIR),
        "-I" + str(HERE),
        "-I" + str(FW_DIR),
    ]
    c_and_s = [
        str(HERE / "trampoline.S"),
        str(HERE / "trampoline.c"),
        str(HERE / "trampoline_core.c"),
        str(HERE / "trampoline_splash.c"),
        str(FW_DIR / "nano_cold.c"),
    ]
    cmd = [
        str(gcc), *cflags, *c_and_s,
        "-static", "-no-pie",
        "-Wl,-T," + str(HERE / "trampoline.ld"),
        "-Wl,-n",
        "-Wl,--build-id=none",
        "-o", str(elf),
    ]
    subprocess.run(cmd, check=True, timeout=60)
    subprocess.run([str(objcopy), "-O", "binary", str(elf), str(binary)],
                   check=True, timeout=30)

    payload = binary.read_bytes()
    if not 16 <= len(payload) <= MAX_BIN_BYTES:
        raise ValueError(f"trampoline binary size {len(payload)} out of bounds")
    sections = verify_elf(readelf, elf)

    if any(sha_file(ROOT / name) != digest for name, digest in source_digests.items()):
        raise ValueError("trampoline source changed during build")

    record = {
        "status": "built",
        "format": 1,
        "scope": "fes-dualboot-trampoline-v1",
        "ocram_base": OCRAM_BASE,
        "ocram_image_limit": OCRAM_IMAGE_LIMIT,
        "trampoline_bin_size": len(payload),
        "trampoline_bin_sha256": sha_bytes(payload),
        "trampoline_elf_sha256": sha_file(elf),
        "sections": sections,
        "sources": source_digests,
    }
    (output / "result.json").write_text(json.dumps(record, indent=2, sort_keys=True) + "\n")
    print("Built dual-boot EL3 trampoline:", binary)
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        raise SystemExit("Dual-boot trampoline build: " + str(exc))
