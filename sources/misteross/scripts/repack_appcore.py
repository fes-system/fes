#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Repackage a sealed .fcore with a fes.appcore.v1 [cpu] table and appcore.elf.

Preserves core.rbf and build.id unchanged (zero Quartus rebuild). Converts
format 2/6 DE25 packages into a canonical content-addressed format-6 .fcore.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import sys
import tempfile
import tomllib
from pathlib import Path

HERE = Path(__file__).resolve().parent
MISTEROSS = HERE.parent
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from boards.de25nano.package.core_package import (
    PackageError,
    _ustar_header,
    encode_manifest,
    package_identity,
    read_package,
)
from scripts.build_appcore_elf import build_appcore_elf
from scripts.core_package import APPCORE_ELF_FILE, validate_appcore_member


def _build_archive(manifest: bytes, payload: bytes, appcore: bytes | None) -> bytes:
    chunks: list[bytes] = []
    members = [("manifest.toml", manifest), ("core.rbf", payload)]
    if appcore is not None:
        members.append((APPCORE_ELF_FILE, appcore))
    for name, body in members:
        chunks.append(_ustar_header(name, len(body)))
        chunks.append(body)
        pad = (-len(body)) & 511
        if pad:
            chunks.append(b"\0" * pad)
    chunks.append(b"\0" * 1024)
    return b"".join(chunks)


def repack_package(
    base_package: Path,
    cpu_config: dict,
    destination: Path,
    *,
    appcore_elf: Path | None = None,
    c_sources: tuple[Path, ...] | list[Path] = (),
    include_dirs: tuple[Path, ...] | list[Path] = (),
    extra_cflags: tuple[str, ...] | list[str] = (),
    cc: str | None = None,
    core_id: str | None = None,
    name: str | None = None,
    description: str | None = None,
    version: str | None = None,
) -> dict:
    if appcore_elf is not None and c_sources:
        raise ValueError("specify either appcore_elf or c_sources, not both")

    pkg = read_package(Path(base_package))
    if pkg.fields["target"]["platform"] != "de25_nano":
        raise PackageError("repack_appcore requires a de25_nano package")
    if pkg.fields["format"] == 3 or any(
        iface.get("id") == "fes.fabric.firmware-upload"
        for iface in pkg.fields.get("interfaces", ())
    ):
        raise PackageError(
            "format-3 firmware-upload packages cannot be repacked to format 6"
        )
    if pkg.fields["format"] not in (2, 6):
        raise PackageError(f"unsupported base package format {pkg.fields['format']}")

    fields = json.loads(json.dumps(pkg.fields))
    fields["format"] = 6
    # Remove format 3/4/5-only keys if upgrading a base package.
    for old_key in ("rom", "roms", "rom_map", "static_expansion"):
        fields.pop(old_key, None)
    if core_id is not None:
        fields["core"]["id"] = core_id
    if name is not None:
        fields["core"]["name"] = name
    if description is not None:
        fields["core"]["description"] = description
    if version is not None:
        fields["core"]["version"] = version

    cpu = json.loads(json.dumps(cpu_config))
    if "cpu" in cpu and len(cpu) == 1 and isinstance(cpu["cpu"], dict):
        cpu = cpu["cpu"]

    appcore_bytes: bytes | None = None
    with tempfile.TemporaryDirectory(prefix="fes-repack-appcore-") as td:
        if c_sources:
            elf_path = Path(td) / APPCORE_ELF_FILE
            build_appcore_elf(
                list(c_sources),
                elf_path,
                include_dirs=list(include_dirs),
                extra_cflags=list(extra_cflags),
                cc=cc,
            )
            appcore_bytes = elf_path.read_bytes()
        elif appcore_elf is not None:
            appcore_bytes = Path(appcore_elf).read_bytes()

    if appcore_bytes is not None:
        binary = dict(cpu.get("binary", {}))
        binary["file"] = APPCORE_ELF_FILE
        binary["size"] = len(appcore_bytes)
        binary["sha256"] = hashlib.sha256(appcore_bytes).hexdigest()
        binary.setdefault("scratch_bytes", 0)
        binary.setdefault("shared_bytes", 0)
        cpu["binary"] = binary
    fields["cpu"] = cpu

    manifest = encode_manifest(fields)
    if appcore_bytes is not None:
        validate_appcore_member(fields, appcore_bytes, PackageError)
    new_id = package_identity(
        manifest, pkg.payload_bytes, None, format_version=6, appcore=appcore_bytes
    )
    archive_bytes = _build_archive(manifest, pkg.payload_bytes, appcore_bytes)

    dest = Path(destination)
    dest.mkdir(parents=True, exist_ok=True)
    archive_path = dest / f"{new_id}.fcore"
    archive_path.write_bytes(archive_bytes)
    # Re-read through strict validator before reporting success.
    verified = read_package(archive_path)
    if verified.package_id != new_id:
        raise PackageError("repacked package identity mismatch")
    meta = {
        "package_id": verified.package_id,
        "archive": str(archive_path),
        "base_package_id": pkg.package_id,
        "build_id": verified.fields["build"]["id"],
        "rbf_sha256": verified.fields["payload"]["sha256"],
        "appcore_sha256": hashlib.sha256(appcore_bytes).hexdigest() if appcore_bytes is not None else None,
        "appcore_size": len(appcore_bytes) if appcore_bytes is not None else 0,
    }
    meta_path = dest / f"{new_id}.repack.json"
    meta_path.write_text(json.dumps(meta, indent=2, sort_keys=True) + "\n")
    return meta


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", required=True, type=Path, help="sealed base .fcore archive or dir")
    parser.add_argument("--cpu-toml", required=True, type=Path, help="TOML file containing [cpu] table")
    parser.add_argument("--output", required=True, type=Path, help="destination directory")
    src = parser.add_mutually_exclusive_group()
    src.add_argument("--appcore-elf", type=Path, help="prebuilt appcore.elf")
    src.add_argument("--src", dest="c_sources", action="append", type=Path, default=[], help="C source to compile into appcore.elf")
    parser.add_argument("-I", "--include", dest="include_dirs", action="append", type=Path, default=[])
    parser.add_argument("--cflag", dest="extra_cflags", action="append", default=[])
    parser.add_argument("--cc", help="explicit aarch64-linux-gnu-gcc path or name")
    parser.add_argument("--core-id")
    parser.add_argument("--name")
    parser.add_argument("--description")
    parser.add_argument("--version")
    args = parser.parse_args(argv)
    try:
        cpu_config = tomllib.loads(args.cpu_toml.read_text(encoding="utf-8"))
        info = repack_package(
            args.base,
            cpu_config,
            args.output,
            appcore_elf=args.appcore_elf,
            c_sources=args.c_sources,
            include_dirs=args.include_dirs,
            extra_cflags=args.extra_cflags,
            cc=args.cc,
            core_id=args.core_id,
            name=args.name,
            description=args.description,
            version=args.version,
        )
    except (OSError, ValueError, RuntimeError, PackageError) as exc:
        print(f"repack-appcore: {exc}", file=sys.stderr)
        return 1
    print(json.dumps(info, indent=2, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
