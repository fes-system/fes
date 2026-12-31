#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Compile and validate a freestanding fes.appcore.v1 AArch64 PIE ELF."""

from __future__ import annotations

import argparse
import hashlib
import json
import shutil
import subprocess
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
MISTEROSS = HERE.parent
REPO = MISTEROSS.parents[1]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from scripts.core_package import validate_appcore_elf

DEFAULT_LDS = HERE / "appcore.lds"
DEFAULT_RT_C = HERE / "appcore_rt.c"
DEFAULT_APPCORE_INC = REPO / "sources/FogCast/appcore/include"


def find_aarch64_cc(explicit: str | None = None) -> str:
    if explicit:
        found = shutil.which(explicit) if "/" not in explicit else (explicit if Path(explicit).is_file() else None)
        if not found:
            raise FileNotFoundError(f"AArch64 compiler not found: {explicit}")
        return found
    for name in ("aarch64-linux-gnu-gcc", "aarch64-linux-gnu-gcc-14", "aarch64-linux-gnu-gcc-13"):
        found = shutil.which(name)
        if found:
            return found
    raise FileNotFoundError("no aarch64-linux-gnu-gcc compiler found on PATH")


def build_appcore_elf(
    sources: list[Path] | tuple[Path, ...],
    output: Path,
    *,
    include_dirs: list[Path] | tuple[Path, ...] = (),
    extra_cflags: list[str] | tuple[str, ...] = (),
    cc: str | None = None,
    linker_script: Path = DEFAULT_LDS,
    include_rt: bool = True,
) -> dict:
    if not sources:
        raise ValueError("at least one C source file is required")
    compiler = find_aarch64_cc(cc)
    out_path = Path(output).resolve()
    out_path.parent.mkdir(parents=True, exist_ok=True)
    cmd = [
        compiler,
        "-std=c11",
        "-O2",
        "-fPIC",
        "-ffreestanding",
        "-fno-builtin",
        "-mno-outline-atomics",
        "-fno-stack-protector",
        "-fno-unwind-tables",
        "-fno-asynchronous-unwind-tables",
        "-fno-common",
        "-fvisibility=hidden",
        "-Wall",
        "-Wextra",
        "-Werror",
        f"-I{DEFAULT_APPCORE_INC}",
        *(f"-I{Path(d).resolve()}" for d in include_dirs),
        *extra_cflags,
        "-nostdlib",
        "-Wl,-shared,--no-dynamic-linker,-Bsymbolic,--no-undefined,--build-id=none,-z,norelro,-z,max-page-size=4096,-z,common-page-size=4096",
        f"-Wl,-T,{Path(linker_script).resolve()}",
        *(str(Path(s).resolve()) for s in sources),
    ]
    if include_rt:
        cmd.append(str(DEFAULT_RT_C))
    cmd.extend(["-o", str(out_path)])
    proc = subprocess.run(cmd, text=True, capture_output=True)
    if proc.returncode != 0:
        raise RuntimeError(
            f"appcore.elf build failed (exit {proc.returncode}):\n"
            f"cmd: {' '.join(cmd)}\n{proc.stderr or proc.stdout}"
        )
    data = out_path.read_bytes()
    exports = validate_appcore_elf(data)
    return {
        "file": str(out_path),
        "size": len(data),
        "sha256": hashlib.sha256(data).hexdigest(),
        "exports": exports,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("-o", "--output", required=True, type=Path, help="output appcore.elf path")
    parser.add_argument("-I", "--include", dest="include_dirs", action="append", type=Path, default=[])
    parser.add_argument("--cflag", dest="extra_cflags", action="append", default=[])
    parser.add_argument("--cc", help="explicit aarch64-linux-gnu-gcc path or name")
    parser.add_argument("--linker-script", type=Path, default=DEFAULT_LDS)
    parser.add_argument("--no-rt", action="store_true", help="omit appcore_rt.c freestanding mem* helpers")
    parser.add_argument("sources", nargs="+", type=Path)
    args = parser.parse_args(argv)
    try:
        info = build_appcore_elf(
            args.sources,
            args.output,
            include_dirs=args.include_dirs,
            extra_cflags=args.extra_cflags,
            cc=args.cc,
            linker_script=args.linker_script,
            include_rt=not args.no_rt,
        )
    except (OSError, ValueError, RuntimeError) as exc:
        print(f"build-appcore-elf: {exc}", file=sys.stderr)
        return 1
    print(json.dumps(info, indent=2, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
