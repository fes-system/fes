#!/usr/bin/env python3
"""Generate and verify deterministic DE25-Nano U-Boot FIT boot scripts with splash support."""
from __future__ import annotations

import argparse
import hashlib
import json
from pathlib import Path
import stat
import struct
import zlib

try:
    from . import de25_boot_contract as contract
except ImportError:
    import de25_boot_contract as contract


SPLASH_FILENAME = "splash.rbf"
SPLASH_FAT_NAME = "SPLASH  RBF"
SPLASH_LOAD_ADDR = "${kernel_addr_r}"
SPLASH_FPGA_DEVICE = 0
MAX_SPLASH_BYTES = 16 << 20
SEALED_SPLASH_REL = Path("sources/misteross/sealed/fes-de25-splash.core.rbf")
SEALED_SPLASH_SUMMARY_REL = Path(
    "sources/misteross/sealed/fes-de25-splash.build-summary.json"
)

BOOT_SCRIPT_TEXT = (
    'echo "Trying to boot Linux from device ${target}";\n'
    'if test ${target} = "mmc0"; then\n'
    '        echo "Found kernel in mmc0";\n'
    '        mmc rescan;\n'
    + contract.START_ORDER_CHECK
    + contract.SPLASH_UNLESS_FPGA_FIRST +
    '        fatload mmc 0:1 ${kernel_addr_r} Image;\n'
    '        fatload mmc 0:1 ${fdt_addr_r} socfpga_agilex5_de25_nano.dtb;\n'
    + contract.NO_MANAGER_IF_FPGA_FIRST +
    '        setenv bootargs "console=ttyS0,115200 root=${mmcroot} rw rootwait panic=30";\n'
    '        booti ${kernel_addr_r} - ${fdt_addr_r};\n'
    '        exit;\n'
    'fi\n'
)


def _word(value: int) -> bytes:
    return struct.pack(">I", value)


def _padded(data: bytes) -> bytes:
    return data + bytes(-len(data) % 4)


def _encode_fdt(root: tuple[str, tuple[tuple[str, bytes], ...], tuple]) -> bytes:
    """Encode a deterministic version-17 FDT blob with no timestamps."""
    names = bytearray()
    offsets: dict[str, int] = {}

    def encode_node(item: tuple[str, tuple[tuple[str, bytes], ...], tuple]) -> bytes:
        name, properties, children = item
        data = _word(1) + _padded(name.encode("ascii") + b"\0")
        for key, value in properties:
            if key not in offsets:
                offsets[key] = len(names)
                names.extend(key.encode("ascii") + b"\0")
            data += _word(3) + _word(len(value)) + _word(offsets[key]) + _padded(value)
        return data + b"".join(encode_node(child) for child in children) + _word(2)

    structure = encode_node(root) + _word(9)
    tree_offset = 56
    names_offset = tree_offset + len(structure)
    total = names_offset + len(names)
    header = struct.pack(
        ">10I",
        0xD00DFEED,
        total,
        tree_offset,
        names_offset,
        40,
        17,
        16,
        0,
        len(names),
        len(structure),
    )
    return header + bytes(16) + structure + bytes(names)


def encode_fit(script_text: str) -> bytes:
    """Encode a script as a deterministic U-Boot FIT, without checking the script."""
    script_bytes = script_text.encode("ascii")
    crc = struct.pack(">I", zlib.crc32(script_bytes) & 0xFFFFFFFF)
    root = (
        "",
        (
            ("description", b"FES DE25-Nano Linux boot script\0"),
            ("#address-cells", _word(1)),
        ),
        (
            (
                "images",
                (("default", b"script\0"),),
                (
                    (
                        "script",
                        (
                            ("description", b"FES DE25-Nano Linux U-Boot splash script\0"),
                            ("type", b"script\0"),
                            ("compression", b"none\0"),
                            ("data", script_bytes),
                        ),
                        (
                            (
                                "hash-1",
                                (
                                    ("algo", b"crc32\0"),
                                    ("value", crc),
                                ),
                                (),
                            ),
                        ),
                    ),
                ),
            ),
        ),
    )
    return _encode_fdt(root)


def build_fit(script_text: str = BOOT_SCRIPT_TEXT) -> bytes:
    """Build and self-verify a deterministic U-Boot FIT boot.scr.uimg payload."""
    script_bytes = script_text.encode("ascii")
    blob = encode_fit(script_text)
    nodes, images = contract.fit_images(blob)
    if contract.strings(nodes["/images"]["default"]) != ["script"]:
        raise ValueError("generated boot script FIT default differs")
    if images["script"]["type"] != "script" or images["script"]["data"] != script_bytes:
        raise ValueError("generated boot script FIT payload differs")
    handoff = contract.inspect_boot_script(
        script_text, "/dev/mmcblk0p2", allow_boot_splash=True
    )
    if not handoff.get("boot_splash", {}).get("enabled"):
        raise ValueError("generated boot script lacks splash contract")
    return blob


def validate_splash_file(path: Path) -> tuple[int, str]:
    """Verify a regular non-symlink DE25 splash core.rbf within bounds."""
    path = Path(path)
    if any(parent.is_symlink() for parent in (path, *path.parents)):
        raise ValueError(f"boot splash must not be or traverse a symlink: {path}")
    info = path.lstat()
    if not stat.S_ISREG(info.st_mode):
        raise ValueError(f"boot splash must be a regular file: {path}")
    if not 0 < info.st_size <= MAX_SPLASH_BYTES:
        raise ValueError(f"boot splash size {info.st_size} outside (0, {MAX_SPLASH_BYTES}]: {path}")
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1 << 20), b""):
            digest.update(chunk)
    return info.st_size, digest.hexdigest()


def _is_64_hex(value: object) -> bool:
    return isinstance(value, str) and len(value) == 64 and all(
        c in "0123456789abcdef" for c in value
    )


def sealed_splash(root: Path) -> tuple[Path, dict]:
    """Return and verify the in-tree sealed HPS-first DE25 boot splash."""
    root = Path(root).resolve()
    summary_path = root / SEALED_SPLASH_SUMMARY_REL
    for parent in (summary_path, *summary_path.parents):
        if parent.is_symlink():
            raise ValueError(
                f"sealed splash summary must not be or traverse a symlink: {summary_path}"
            )
    info = summary_path.lstat()
    if not stat.S_ISREG(info.st_mode):
        raise ValueError(f"sealed splash summary must be a regular file: {summary_path}")
    summary = json.loads(summary_path.read_text(encoding="utf-8"))
    if not isinstance(summary, dict):
        raise ValueError("sealed splash summary must be a JSON object")
    if summary.get("board") != "de25_nano" or summary.get("hps_initialization") != "HPS FIRST":
        raise ValueError("sealed splash summary board or HPS initialization differs")
    rbf = summary.get("rbf")
    if not isinstance(rbf, dict) or rbf.get("path") != SEALED_SPLASH_REL.name:
        raise ValueError("sealed splash summary rbf entry differs")
    expected_size = rbf.get("size")
    expected_sha = rbf.get("sha256")
    if type(expected_size) is not int or expected_size <= 0 or not _is_64_hex(expected_sha):
        raise ValueError("sealed splash summary rbf size or sha256 invalid")

    splash_path = root / SEALED_SPLASH_REL
    actual_size, actual_sha = validate_splash_file(splash_path)
    if (actual_size, actual_sha) != (expected_size, expected_sha):
        raise ValueError(
            f"sealed DE25 splash digest or size mismatch: expected ({expected_size}, {expected_sha}), "
            f"got ({actual_size}, {actual_sha})"
        )
    return splash_path, summary


def verify_fit_bytes(data: bytes) -> dict:
    """Verify an existing boot.scr.uimg matches the deterministic DE25 splash script."""
    expected = build_fit()
    if data != expected:
        raise ValueError("boot script differs from deterministic DE25 splash FIT")
    return {
        "size": len(data),
        "sha256": hashlib.sha256(data).hexdigest(),
        "splash_filename": SPLASH_FILENAME,
        "fpga_device": SPLASH_FPGA_DEVICE,
        "load_addr": SPLASH_LOAD_ADDR,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    subparsers = parser.add_subparsers(dest="command", required=True)
    build_cmd = subparsers.add_parser("build", help="write deterministic splash boot.scr.uimg")
    build_cmd.add_argument("--output", required=True, type=Path)
    verify_cmd = subparsers.add_parser("verify", help="verify an existing splash boot.scr.uimg")
    verify_cmd.add_argument("--script", required=True, type=Path)
    args = parser.parse_args(argv)
    try:
        if args.command == "build":
            output = Path(args.output)
            if output.exists() or output.is_symlink():
                raise ValueError(f"boot script output already exists: {output}")
            output.parent.mkdir(parents=True, exist_ok=True)
            data = build_fit()
            with output.open("xb") as stream:
                stream.write(data)
            summary = verify_fit_bytes(data)
            summary["output"] = str(output)
        else:
            script = Path(args.script)
            if script.is_symlink() or not script.is_file():
                raise ValueError(f"boot script must be a regular file: {script}")
            summary = verify_fit_bytes(script.read_bytes())
            summary["script"] = str(script)
        print(json.dumps(summary, indent=2, sort_keys=True))
        return 0
    except (OSError, ValueError, KeyError, struct.error, UnicodeError) as error:
        parser.exit(1, f"de25-boot-script: {error}\n")


if __name__ == "__main__":
    raise SystemExit(main())
