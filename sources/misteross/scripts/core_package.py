#!/usr/bin/env python3
"""Validate and inspect FES core packages."""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import stat
import struct
import sys
import tarfile
import tomllib
from dataclasses import dataclass
from pathlib import Path

if __package__ in (None, ""):
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from scripts.rfc3986_validator import validate_rfc3986


MAX_MANIFEST_SIZE = 65_536
MAX_PAYLOAD_SIZE = 33_554_432
MAX_ARCHIVE_SIZE = 33 * 1024 * 1024
MAX_ARCHIVE_SIZE_V3 = 65 * 1024 * 1024
MAX_ROM_MAP_SIZE = 33_554_432
# The bound of fes.fabric.firmware-upload (FesFirmwareUploadMaxBytes), and that
# of a ROM patched into the bitstream: the 256 blocks a ROM map can name.
MAX_UPLOAD_ROM_SIZE = 1024 * 1024
MAX_PATCHED_ROM_SIZE = 256 * 1024
MAX_SOURCE_NOTICE = 16 * 1024
PACKAGE_DOMAIN = b"FES-CORE-PACKAGE-2\n"
ID_RE = re.compile(r"[a-z][a-z0-9_.-]{0,95}\Z")
HEX32_RE = re.compile(r"[0-9a-f]{32}\Z")
HEX40_RE = re.compile(r"[0-9A-Fa-f]{40}\Z")
HEX64_RE = re.compile(r"[0-9a-f]{64}\Z")
SEMVER_RE = re.compile(
    r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)"
    r"(?:-(?:0|[1-9][0-9]*|[0-9A-Za-z-]*[A-Za-z-][0-9A-Za-z-]*)"
    r"(?:\.(?:0|[1-9][0-9]*|[0-9A-Za-z-]*[A-Za-z-][0-9A-Za-z-]*))*)?"
    r"(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?\Z"
)


class PackageError(ValueError):
    """Raised when a core package fails closed validation."""


@dataclass(frozen=True)
class CorePackage:
    manifest_bytes: bytes
    fields: dict
    payload_bytes: bytes
    package_id: str
    rom_map_bytes: bytes | None = None
    appcore_bytes: bytes | None = None


def package_identity(manifest: bytes, payload: bytes, rom_map: bytes | None = None,
                     *, format_version: int | None = None, appcore: bytes | None = None) -> str:
    """Hash exact members using their format-specific domain."""

    if not isinstance(manifest, bytes) or not isinstance(payload, bytes):
        raise TypeError("manifest and payload must be bytes")
    digest = hashlib.sha256()
    if rom_map is not None and not isinstance(rom_map, bytes):
        raise TypeError("rom map must be bytes")
    if appcore is not None and not isinstance(appcore, bytes):
        raise TypeError("appcore must be bytes")
    if format_version is None:
        format_version = 6 if appcore is not None else 2 if rom_map is None else 3
    if format_version not in (2, 3, 4, 6):
        raise PackageError("identity members do not match format")
    if (format_version in (3, 4)) != (rom_map is not None):
        raise PackageError("identity members do not match format")
    if appcore is not None and format_version != 6:
        raise PackageError("identity members do not match format")
    digest.update(f"FES-CORE-PACKAGE-{format_version}\n".encode())
    digest.update(struct.pack("<Q", len(manifest)))
    digest.update(manifest)
    digest.update(struct.pack("<Q", len(payload)))
    digest.update(payload)
    extra = appcore if appcore is not None else rom_map
    if extra is not None:
        digest.update(struct.pack("<Q", len(extra)))
        digest.update(extra)
    return digest.hexdigest()


def _exact_dict(value: object, required: set[str], optional: set[str], field: str) -> dict:
    if not isinstance(value, dict):
        raise PackageError(f"{field} must be a TOML table")
    keys = set(value)
    missing = required - keys
    unknown = keys - required - optional
    if missing:
        raise PackageError(f"{field} is missing required fields: {', '.join(sorted(missing))}")
    if unknown:
        raise PackageError(f"{field} has unknown fields: {', '.join(sorted(unknown))}")
    return value


def _string(value: object, field: str, *, nonempty: bool = False, max_bytes: int | None = None) -> str:
    if not isinstance(value, str):
        raise PackageError(f"{field} must be a TOML string")
    if any(ord(char) < 32 or 127 <= ord(char) <= 159 for char in value):
        raise PackageError(f"{field} contains a control character")
    if nonempty and not value:
        raise PackageError(f"{field} must not be empty")
    if max_bytes is not None and len(value.encode("utf-8")) > max_bytes:
        raise PackageError(f"{field} exceeds {max_bytes} UTF-8 bytes")
    return value


def _identifier(value: object, field: str) -> str:
    value = _string(value, field)
    if ID_RE.fullmatch(value) is None:
        raise PackageError(f"{field} is not a valid identifier")
    return value


def _integer(value: object, field: str, minimum: int, maximum: int) -> int:
    if type(value) is not int or not minimum <= value <= maximum:
        raise PackageError(f"{field} must be a TOML integer from {minimum} through {maximum}")
    return value


def _versioned_contract(value: object, field: str) -> dict:
    table = _exact_dict(value, {"id", "major", "minor"}, set(), field)
    _identifier(table["id"], f"{field}.id")
    _integer(table["major"], f"{field}.major", 1, 65_535)
    _integer(table["minor"], f"{field}.minor", 0, 65_535)
    return table


def _repository(value: object) -> str:
    value = _string(value, "build.repository", nonempty=True)
    if validate_rfc3986(value, rule="URI") is None:
        raise PackageError("build.repository must be a valid RFC 3986 URI")
    if not value.startswith("https://"):
        raise PackageError("build.repository must be HTTPS without credentials")
    authority = re.split(r"[/?#]", value[len("https://") :], maxsplit=1)[0]
    if not authority or "@" in authority:
        raise PackageError("build.repository must be HTTPS without credentials")
    return value


def _validate_fields(fields: object, payload: bytes | None) -> dict:
    format_version = fields.get("format") if isinstance(fields, dict) else None
    if type(format_version) is not int or format_version not in (2, 3, 4, 6):
        raise PackageError("format must be the TOML integer 2, 3, 4 or 6")
    root = _exact_dict(
        fields,
        {"format", "core", "target", "payload", "abi", "interfaces", "build"} |
        ({"rom"} if format_version == 3 else {"roms", "rom_map"} if format_version == 4 else set()),
        {"source", "media", "firmware", "cpu"} if format_version == 6 else {"source"},
        "manifest",
    )
    if format_version == 6:
        if "media" in root:
            validate_media(root["media"], PackageError)
        if "firmware" in root:
            validate_firmware(root["firmware"], PackageError)

    core = _exact_dict(root["core"], {"id", "name", "description", "version"}, {"system"}, "core")
    _identifier(core["id"], "core.id")
    _string(core["name"], "core.name", nonempty=True, max_bytes=128)
    _string(core["description"], "core.description", max_bytes=2_048)
    version = _string(core["version"], "core.version", nonempty=True)
    if SEMVER_RE.fullmatch(version) is None:
        raise PackageError("core.version must be a SemVer release")
    if "system" in core:
        _identifier(core["system"], "core.system")

    target = _exact_dict(root["target"], {"platform", "device", "programming_profile"}, set(), "target")
    _identifier(target["platform"], "target.platform")
    _string(target["device"], "target.device", nonempty=True)
    _identifier(target["programming_profile"], "target.programming_profile")
    cyclone_v = target["platform"] == "de10_nano" and target["device"] == "5CSEBA6U23I7"
    # Nano format 3 retains a separately delivered held ROM. It cannot use
    # Cyclone V frame destinations or format 4's two-source patch recipe.
    nano = format_version in (2, 3, 6) and target["platform"] == "de25_nano" and target["device"] == "A5EB013BB23BE4SCS"
    if not cyclone_v and not nano:
        raise PackageError("unsupported core package target")
    if format_version == 6 and "cpu" in root:
        validate_cpu(root["cpu"], target["platform"], target["device"], PackageError,
                     interfaces=root.get("interfaces", []))

    payload_fields = _exact_dict(root["payload"], {"file", "size", "sha256"}, set(), "payload")
    if payload_fields["file"] != "core.rbf":
        raise PackageError("payload.file must be core.rbf")
    declared_size = _integer(payload_fields["size"], "payload.size", 1, MAX_PAYLOAD_SIZE)
    declared_digest = _string(payload_fields["sha256"], "payload.sha256")
    if HEX64_RE.fullmatch(declared_digest) is None:
        raise PackageError("payload.sha256 must be 64 lowercase hexadecimal characters")
    if payload is not None:
        if len(payload) != declared_size:
            raise PackageError("payload size does not match manifest")
        if hashlib.sha256(payload).hexdigest() != declared_digest:
            raise PackageError("payload digest does not match manifest")

    if format_version == 3:
        rom = _exact_dict(root["rom"], {"id", "role", "source_size", "file", "size", "sha256"}, set(), "rom")
        _identifier(rom["id"], "rom.id")
        if rom["role"] not in ("firmware", "cartridge"):
            raise PackageError("rom.role must be firmware or cartridge")
        source_size = _integer(rom["source_size"], "rom.source_size", 1024, MAX_UPLOAD_ROM_SIZE)
        if source_size % 1024:
            raise PackageError("rom.source_size must be divisible by 1024")
        if rom["file"] != "rom-map.json":
            raise PackageError("rom.file must be rom-map.json")
        _integer(rom["size"], "rom.size", 1, MAX_ROM_MAP_SIZE)
        if HEX64_RE.fullmatch(_string(rom["sha256"], "rom.sha256")) is None:
            raise PackageError("rom.sha256 must be lowercase SHA256")
    if format_version == 4:
        roms = root["roms"]
        if not isinstance(roms, list) or len(roms) != 2:
            raise PackageError("format 4 requires two ROM sources")
        total, seen_ids = 0, set()
        for index, role in enumerate(("firmware", "cartridge")):
            field = f"roms[{index}]"
            rom = _exact_dict(roms[index], {"id", "role", "source_size", "source_offset"}, set(), field)
            identifier = _identifier(rom["id"], field + ".id")
            if identifier in seen_ids or rom["role"] != role:
                raise PackageError("duplicate ROM ID or unordered roles")
            seen_ids.add(identifier)
            size = _integer(rom["source_size"], field + ".source_size", 1024, 262144)
            offset = _integer(rom["source_offset"], field + ".source_offset", 0, 261120)
            if size % 1024 or offset != total:
                raise PackageError("ROM source sizes/offsets must be contiguous 1 KiB blocks")
            total += size
        if total > 262144:
            raise PackageError("combined ROM source exceeds 256 KiB")
        rom_map = _exact_dict(root["rom_map"], {"file", "size", "sha256"}, set(), "rom_map")
        if rom_map["file"] != "rom-map.json":
            raise PackageError("rom_map.file must be rom-map.json")
        _integer(rom_map["size"], "rom_map.size", 1, MAX_ROM_MAP_SIZE)
        if HEX64_RE.fullmatch(_string(rom_map["sha256"], "rom_map.sha256")) is None:
            raise PackageError("rom_map.sha256 must be lowercase SHA256")

    _versioned_contract(root["abi"], "abi")
    interfaces = root["interfaces"]
    if not isinstance(interfaces, list):
        raise PackageError("interfaces must be an array of tables")
    seen: set[str] = set()
    for index, value in enumerate(interfaces):
        field = f"interfaces[{index}]"
        interface = _exact_dict(value, {"id", "major", "minor", "required"}, set(), field)
        identifier = _identifier(interface["id"], f"{field}.id")
        _integer(interface["major"], f"{field}.major", 1, 65_535)
        _integer(interface["minor"], f"{field}.minor", 0, 65_535)
        if type(interface["required"]) is not bool:
            raise PackageError(f"{field}.required must be a TOML Boolean")
        if identifier in seen:
            raise PackageError(f"duplicate interface id: {identifier}")
        seen.add(identifier)

    build = _exact_dict(root["build"], {"id", "repository", "revision", "recipe_sha256", "toolchain"}, set(), "build")
    build_id = _string(build["id"], "build.id")
    if HEX32_RE.fullmatch(build_id) is None:
        raise PackageError("build.id must be 32 lowercase hexadecimal characters")
    _repository(build["repository"])
    revision = _string(build["revision"], "build.revision")
    if HEX40_RE.fullmatch(revision) is None:
        raise PackageError("build.revision must be a full 40-hex Git commit")
    recipe_digest = _string(build["recipe_sha256"], "build.recipe_sha256")
    if HEX64_RE.fullmatch(recipe_digest) is None:
        raise PackageError("build.recipe_sha256 must be 64 lowercase hexadecimal characters")
    _string(build["toolchain"], "build.toolchain", nonempty=True, max_bytes=1_024)
    if "source" in root:
        source = _exact_dict(root["source"], {"license", "repository", "revision", "notice"},
                             {"upstream_repository", "upstream_revision"}, "source")
        _string(source["license"], "source.license", nonempty=True, max_bytes=512)
        _repository(source["repository"])
        if HEX40_RE.fullmatch(_string(source["revision"], "source.revision")) is None:
            raise PackageError("source.revision must be a full 40-hex Git commit")
        if ("upstream_repository" in source) != ("upstream_revision" in source):
            raise PackageError("source.upstream_repository and upstream_revision go together")
        if "upstream_repository" in source:
            _repository(source["upstream_repository"])
            if HEX40_RE.fullmatch(_string(source["upstream_revision"], "source.upstream_revision")) is None:
                raise PackageError("source.upstream_revision must be a full 40-hex Git commit")
        notice = source["notice"]
        if not isinstance(notice, str) or not notice:
            raise PackageError("source.notice must not be empty")
        if any((ord(char) < 32 and char not in "\n\t") or 127 <= ord(char) <= 159 for char in notice):
            raise PackageError("source.notice contains a control character")
        if len(json.dumps(notice, ensure_ascii=False).encode("utf-8")) - 2 > MAX_SOURCE_NOTICE:
            raise PackageError(f"source.notice exceeds {MAX_SOURCE_NOTICE} JSON-escaped bytes")
    if format_version == 3 and root["rom"]["source_size"] > MAX_PATCHED_ROM_SIZE and not (
            nano and _nano_rom_encoding(interfaces) == 'gp-firmware-upload-v1'):
        raise PackageError("a ROM over 256 KiB requires fes.fabric.firmware-upload 1.0")
    if nano and format_version == 3:
        if root['rom']['role'] != 'firmware' or root['rom']['size'] > 1024:
            raise PackageError('Nano requires a bounded firmware ROM map')
        encoding = _nano_rom_encoding(interfaces)
        if encoding == 'cpu-csr-v1' and root['rom']['source_size'] not in (4096,8192):
            raise PackageError('Nano held ROM is exactly 4 or 8 KiB')
    return root


def _nano_rom_encoding(interfaces) -> str:
    """The map encoding fixed by a Nano package's one required ROM transport."""
    declared = {entry['id'] for entry in interfaces}
    transports = {'fes.embedded.rom': 'cpu-csr-v1', 'fes.fabric.firmware-upload': 'gp-firmware-upload-v1'}
    selected = [name for name in transports if name in declared]
    if len(selected) != 1 or {'id':selected[0],'major':1,'minor':0,'required':True} not in interfaces:
        raise PackageError('Nano ROM requires exactly one firmware transport interface at 1.0')
    return transports[selected[0]]


def _decode_manifest(manifest: bytes, payload: bytes | None) -> dict:
    if not 1 <= len(manifest) <= MAX_MANIFEST_SIZE:
        raise PackageError(f"manifest size must be 1 through {MAX_MANIFEST_SIZE} bytes")
    try:
        text = manifest.decode("utf-8")
    except UnicodeDecodeError as exc:
        raise PackageError("manifest must be valid UTF-8") from exc
    try:
        fields = tomllib.loads(text)
    except tomllib.TOMLDecodeError as exc:
        raise PackageError("manifest is not valid TOML") from exc
    return _validate_fields(fields, payload)


def validate_rom_map(data: bytes, fields: dict) -> dict:
    """Validate sealed map structure and bindings without decoding FPGA frames."""
    rom = fields["rom"] if fields["format"] == 3 else fields["rom_map"]
    source_size = (rom["source_size"] if fields["format"] == 3 else
                   sum(entry["source_size"] for entry in fields["roms"]))
    if len(data) != rom["size"] or hashlib.sha256(data).hexdigest() != rom["sha256"]:
        raise PackageError("ROM map size or digest does not match manifest")

    def pairs(items):
        result = {}
        for key, value in items:
            if key in result:
                raise PackageError("duplicate ROM map key")
            result[key] = value
        return result

    def reject_number(value):
        raise PackageError("ROM map numbers must be integers")

    try:
        mapping = json.loads(data.decode("utf-8"), object_pairs_hook=pairs,
                             parse_float=reject_number, parse_constant=reject_number)
    except (UnicodeDecodeError, ValueError, RecursionError) as exc:
        raise PackageError("ROM map must be valid UTF-8 JSON with unique keys") from exc
    nano = fields['format'] == 3 and fields['target']['platform'] == 'de25_nano'
    _exact_dict(mapping, {"format", "device", "encoding", "base_sha256", "source_size"} | (set() if nano else {'blocks'}), set(), "ROM map")
    if type(mapping["format"]) is not int or mapping["format"] != 1:
        raise PackageError("unsupported ROM map format")
    if mapping["device"] != fields["target"]["device"] or mapping["encoding"] != (
            _nano_rom_encoding(fields['interfaces']) if nano else 'm10k-1024x10-v1'):
        raise PackageError("unsupported ROM map device or encoding")
    if mapping["base_sha256"] != fields["payload"]["sha256"]:
        raise PackageError("ROM map base digest mismatch")
    if type(mapping["source_size"]) is not int or mapping["source_size"] != source_size:
        raise PackageError("ROM map source size mismatch")
    if nano:
        if len(data) > 1024:
            raise PackageError('held ROM map exceeds its bound')
        return mapping
    blocks = mapping["blocks"]
    if not isinstance(blocks, list) or len(blocks) != source_size // 1024:
        raise PackageError("ROM map block count differs from source size")
    bels, sources = set(), set()
    destinations = bytearray((7605 * 7024 + 7) // 8)
    for block in blocks:
        _exact_dict(block, {"bel", "source_offset", "word_bits"}, set(), "ROM block")
        bel = _string(block["bel"], "ROM BEL", nonempty=True, max_bytes=64)
        if bel in bels:
            raise PackageError("duplicate ROM BEL")
        bels.add(bel)
        offset = _integer(block["source_offset"], "ROM source offset", 0, source_size - 1024)
        if offset % 1024 or offset in sources:
            raise PackageError("invalid or overlapping ROM source range")
        sources.add(offset)
        words = block["word_bits"]
        if not isinstance(words, list) or len(words) != 256:
            raise PackageError("ROM block must have 256 words")
        for word in words:
            if not isinstance(word, list) or len(word) != 40:
                raise PackageError("ROM word must have 40 destinations")
            for bit in word:
                _integer(bit, "ROM destination", 32 * 7605, 7605 * 7024 - 1)
                index, mask = bit // 8, 1 << (bit % 8)
                if destinations[index] & mask:
                    raise PackageError("overlapping ROM destinations")
                destinations[index] |= mask
    return mapping


def _toml_string(value: str) -> str:
    return json.dumps(value, ensure_ascii=False)


def encode_manifest(fields: dict) -> bytes:
    """Encode validated package fields as deterministic UTF-8 TOML."""

    root = _validate_fields(fields, None)
    core, target, payload, abi, build = (root[name] for name in ("core", "target", "payload", "abi", "build"))
    lines = [
        f"format = {root['format']}",
    ]
    if not root["interfaces"]:
        lines.append("interfaces = []")
    lines.extend([
        "",
        "[core]",
        f"id = {_toml_string(core['id'])}",
        f"name = {_toml_string(core['name'])}",
        f"description = {_toml_string(core['description'])}",
        f"version = {_toml_string(core['version'])}",
    ])
    if "system" in core:
        lines.append(f"system = {_toml_string(core['system'])}")
    lines.extend([
        "",
        "[target]",
        f"platform = {_toml_string(target['platform'])}",
        f"device = {_toml_string(target['device'])}",
        f"programming_profile = {_toml_string(target['programming_profile'])}",
        "",
        "[payload]",
        f"file = {_toml_string(payload['file'])}",
        f"size = {payload['size']}",
        f"sha256 = {_toml_string(payload['sha256'])}",
        "",
        "[abi]",
        f"id = {_toml_string(abi['id'])}",
        f"major = {abi['major']}",
        f"minor = {abi['minor']}",
    ])
    for interface in root["interfaces"]:
        lines.extend([
            "",
            "[[interfaces]]",
            f"id = {_toml_string(interface['id'])}",
            f"major = {interface['major']}",
            f"minor = {interface['minor']}",
            f"required = {'true' if interface['required'] else 'false'}",
        ])
    lines.extend([
        "",
        "[build]",
        f"id = {_toml_string(build['id'])}",
        f"repository = {_toml_string(build['repository'])}",
        f"revision = {_toml_string(build['revision'])}",
        f"recipe_sha256 = {_toml_string(build['recipe_sha256'])}",
        f"toolchain = {_toml_string(build['toolchain'])}",
    ])
    if root["format"] == 3:
        lines.extend(["", "[rom]"])
        for key in ("id", "role", "source_size", "file", "size", "sha256"):
            value = root["rom"][key]
            lines.append(f"{key} = {_toml_string(value) if isinstance(value, str) else value}")
    if root["format"] == 4:
        for rom in root["roms"]:
            lines.extend(["", "[[roms]]"])
            for key in ("id", "role", "source_size", "source_offset"):
                value = rom[key]
                lines.append(f"{key} = {_toml_string(value) if isinstance(value, str) else value}")
        lines.extend(["", "[rom_map]"])
        for key in ("file", "size", "sha256"):
            value = root["rom_map"][key]
            lines.append(f"{key} = {_toml_string(value) if isinstance(value, str) else value}")
    if "source" in root:
        lines.extend(["", "[source]"])
        for key in ("license", "repository", "revision", "upstream_repository", "upstream_revision", "notice"):
            if key in root["source"]:
                lines.append(f"{key} = {_toml_string(root['source'][key])}")
    if root["format"] == 6:
        lines.extend(encode_format6_tables(root, _toml_string))
    encoded = ("\n".join(lines) + "\n").encode("utf-8")
    if len(encoded) > MAX_MANIFEST_SIZE:
        raise PackageError(f"encoded manifest exceeds {MAX_MANIFEST_SIZE} bytes")
    return encoded


def _read_fd(fd: int, size: int, maximum: int, field: str) -> bytes:
    if not 1 <= size <= maximum:
        raise PackageError(f"{field} size must be 1 through {maximum} bytes")
    chunks: list[bytes] = []
    remaining = size
    while remaining:
        chunk = os.read(fd, min(remaining, 1024 * 1024))
        if not chunk:
            raise PackageError(f"{field} was truncated while reading")
        chunks.append(chunk)
        remaining -= len(chunk)
    if os.read(fd, 1):
        raise PackageError(f"{field} grew while reading")
    return b"".join(chunks)


def _read_directory(path: Path) -> tuple[bytes, bytes, bytes | None, bytes | None]:
    flags = os.O_RDONLY | os.O_DIRECTORY | getattr(os, "O_CLOEXEC", 0) | getattr(os, "O_NOFOLLOW", 0)
    try:
        directory_fd = os.open(path, flags)
    except OSError as exc:
        raise PackageError(f"cannot open package directory: {path}") from exc
    try:
        names = set(os.listdir(directory_fd))
        if names not in (
            {"manifest.toml", "core.rbf"},
            {"manifest.toml", "core.rbf", "rom-map.json"},
            {"manifest.toml", "core.rbf", "appcore.elf"},
        ):
            raise PackageError("package directory has unexpected members")
        values: list[bytes] = []
        members = [("manifest.toml", MAX_MANIFEST_SIZE), ("core.rbf", MAX_PAYLOAD_SIZE)]
        if "rom-map.json" in names:
            members.append(("rom-map.json", MAX_ROM_MAP_SIZE))
        elif "appcore.elf" in names:
            members.append(("appcore.elf", MAX_APPCORE_ELF_BYTES))
        for name, maximum in members:
            try:
                fd = os.open(
                    name,
                    os.O_RDONLY | getattr(os, "O_CLOEXEC", 0) | getattr(os, "O_NOFOLLOW", 0),
                    dir_fd=directory_fd,
                )
            except OSError as exc:
                raise PackageError(f"cannot open package member: {name}") from exc
            try:
                metadata = os.fstat(fd)
                if not stat.S_ISREG(metadata.st_mode):
                    raise PackageError(f"package member must be a regular file: {name}")
                values.append(_read_fd(fd, metadata.st_size, maximum, name))
            finally:
                os.close(fd)
        if set(os.listdir(directory_fd)) != names:
            raise PackageError("package directory changed while reading")
        return (
            values[0],
            values[1],
            values[2] if "rom-map.json" in names else None,
            values[2] if "appcore.elf" in names else None,
        )
    finally:
        os.close(directory_fd)


def _parse_octal_size(header: bytes, field: str) -> int:
    raw = header[124:136]
    if re.fullmatch(b"[0-7]{11}\0", raw) is None:
        raise PackageError(f"{field} archive size is not canonical octal")
    return int(raw[:-1], 8)


def _ustar_header(name: str, size: int) -> bytes:
    info = tarfile.TarInfo(name)
    info.mode = 0o644
    info.uid = 0
    info.gid = 0
    info.size = size
    info.mtime = 0
    info.type = tarfile.REGTYPE
    info.linkname = ""
    info.uname = ""
    info.gname = ""
    return info.tobuf(format=tarfile.USTAR_FORMAT, encoding="ascii", errors="strict")


def _read_archive(path: Path) -> tuple[bytes, bytes, bytes | None, bytes | None]:
    flags = os.O_RDONLY | getattr(os, "O_CLOEXEC", 0) | getattr(os, "O_NOFOLLOW", 0)
    try:
        fd = os.open(path, flags)
    except OSError as exc:
        raise PackageError(f"cannot open package archive: {path}") from exc
    try:
        metadata = os.fstat(fd)
        if not stat.S_ISREG(metadata.st_mode):
            raise PackageError("package archive must be a regular non-symlink file")
        data = _read_fd(fd, metadata.st_size, MAX_ARCHIVE_SIZE_V3, "archive")
    finally:
        os.close(fd)

    offset = 0
    values: list[bytes] = []
    members = [("manifest.toml", MAX_MANIFEST_SIZE), ("core.rbf", MAX_PAYLOAD_SIZE)]
    has_appcore = False
    fields = None
    for name, maximum in members:
        if offset + 512 > len(data):
            raise PackageError(f"archive is missing the {name} header")
        header = data[offset : offset + 512]
        size = _parse_octal_size(header, name)
        if not 1 <= size <= maximum:
            raise PackageError(f"{name} size must be 1 through {maximum} bytes")
        if header != _ustar_header(name, size):
            raise PackageError(f"{name} header is not canonical restricted ustar")
        offset += 512
        padded_size = (size + 511) & ~511
        if offset + padded_size > len(data):
            raise PackageError(f"archive member {name} is truncated")
        values.append(data[offset : offset + size])
        if any(data[offset + size : offset + padded_size]):
            raise PackageError(f"archive member {name} has nonzero padding")
        offset += padded_size
        if name == "manifest.toml":
            fields = _decode_manifest(values[0], None)
            if fields["format"] in (3, 4):
                members.append(("rom-map.json", MAX_ROM_MAP_SIZE))
            elif fields["format"] == 6 and "binary" in fields.get("cpu", {}):
                members.append((APPCORE_ELF_FILE, MAX_APPCORE_ELF_BYTES))
                has_appcore = True
            elif len(data) > MAX_ARCHIVE_SIZE:
                raise PackageError("format-2 archive exceeds 33 MiB")
    if data[offset:] != b"\0" * 1024:
        raise PackageError("archive must end with exactly two zero blocks")
    rom_map = values[2] if fields is not None and fields["format"] in (3, 4) else None
    appcore = values[2] if has_appcore else None
    return values[0], values[1], rom_map, appcore


def read_package(path: Path) -> CorePackage:
    """Read and validate an exact format-2/3/4/6 directory or restricted .fcore archive."""

    path = Path(path)
    try:
        metadata = path.lstat()
    except OSError as exc:
        raise PackageError(f"cannot inspect package path: {path}") from exc
    if stat.S_ISLNK(metadata.st_mode):
        raise PackageError("package path must not be a symlink")
    if stat.S_ISDIR(metadata.st_mode):
        manifest, payload, rom_map, appcore = _read_directory(path)
    elif stat.S_ISREG(metadata.st_mode):
        manifest, payload, rom_map, appcore = _read_archive(path)
    else:
        raise PackageError("package path must be a directory or regular archive")
    fields = _decode_manifest(manifest, payload)
    if (fields["format"] in (3, 4)) != (rom_map is not None):
        raise PackageError("package members do not match declared format")
    if rom_map is not None:
        validate_rom_map(rom_map, fields)
    wants_appcore = fields["format"] == 6 and "binary" in fields.get("cpu", {})
    if wants_appcore != (appcore is not None):
        raise PackageError("appcore.elf member does not match [cpu.binary]")
    if appcore is not None:
        validate_appcore_member(fields, appcore, PackageError)
    return CorePackage(
        manifest,
        fields,
        payload,
        package_identity(manifest, payload, rom_map, format_version=fields["format"], appcore=appcore),
        rom_map,
        appcore,
    )


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    subparsers = parser.add_subparsers(dest="command", required=True)
    inspect_parser = subparsers.add_parser("inspect", help="inspect a package directory or .fcore")
    inspect_parser.add_argument("path", type=Path)
    arguments = parser.parse_args(argv)
    try:
        package = read_package(arguments.path)
        print(json.dumps({"manifest": package.fields, "package_id": package.package_id}, indent=2, sort_keys=True))
    except (OSError, PackageError) as exc:
        print(f"core-package: {exc}", file=sys.stderr)
        return 1
    return 0



# ---- Format 6 declarative [media] and [firmware] slots (ADR 0016) ----

MAX_MEDIA_SLOTS = 8
MAX_MEDIA_SLOT_BYTES = 943_718_400
MAX_MEDIA_EXTENSIONS = 32
MAX_FIRMWARE_SLOTS = 8
MAX_FIRMWARE_FILES = 8
MAX_FIRMWARE_EXTENSIONS = 16
MAX_FIRMWARE_CANDIDATES = 8
MAX_FIRMWARE_SIZES = 8
MAX_FIRMWARE_FILE_BYTES = 16 << 20
MAX_FIRMWARE_CANDIDATE_LEN = 128

VALID_MEDIA_KINDS = frozenset({"cartridge", "disk", "floppy", "hard_disk", "disc", "cassette", "romset"})
VALID_MEDIA_TRANSPORTS = frozenset({"rom-load", "removable", "block", "mister-ioctl", "mister-sd"})
VALID_FIRMWARE_DELIVERIES = frozenset({"rom-link", "rom-load", "mister-ioctl", "mister-neogeo-pack", "mister-snes-chip", "mister-snes-chip-optional"})

_F6_IDENT_RE = re.compile(r"[a-z][a-z0-9_.-]{0,95}\Z")
_EXT_RE = re.compile(r"\.[a-z0-9]{1,15}\Z")


def _check_ident(value: object, field: str, err_cls) -> str:
    if not isinstance(value, str) or _F6_IDENT_RE.fullmatch(value) is None:
        raise err_cls(f"{field} is not a valid identifier")
    return value


def _check_int(value: object, field: str, lo: int, hi: int, err_cls) -> int:
    if type(value) is not int or not lo <= value <= hi:
        raise err_cls(f"{field} must be an integer between {lo} and {hi}")
    return value


def _check_bool(value: object, field: str, err_cls) -> bool:
    if type(value) is not bool:
        raise err_cls(f"{field} must be a boolean")
    return value


def _check_unique_exts(value: object, field: str, limit: int, err_cls) -> list[str]:
    if not isinstance(value, list) or len(value) > limit:
        raise err_cls(f"{field} must be a list of at most {limit} extensions")
    seen: set[str] = set()
    out: list[str] = []
    for item in value:
        if not isinstance(item, str) or _EXT_RE.fullmatch(item) is None:
            raise err_cls(f"invalid {field} entry {item!r}")
        if item in seen:
            raise err_cls(f"duplicate {field} entry {item!r}")
        seen.add(item)
        out.append(item)
    return out


def _valid_candidate(name: object) -> bool:
    if not isinstance(name, str) or not 1 <= len(name.encode("utf-8")) <= MAX_FIRMWARE_CANDIDATE_LEN:
        return False
    if name in (".", "..") or ".." in name:
        return False
    for ch in name:
        code = ord(ch)
        if ch in ("/", "\\") or code < 32 or 127 <= code <= 159:
            return False
    return True


def _f6_exact_keys(table: object, required: set[str], optional: set[str], field: str, err_cls) -> dict:
    if not isinstance(table, dict):
        raise err_cls(f"{field} must be a TOML table")
    missing = required - set(table)
    unknown = set(table) - required - optional
    if missing:
        raise err_cls(f"{field} is missing required fields: {', '.join(sorted(missing))}")
    if unknown:
        raise err_cls(f"{field} has unknown fields: {', '.join(sorted(unknown))}")
    return table


def validate_media(value: object, err_cls=ValueError) -> dict:
    media = _f6_exact_keys(value, {"slots"}, set(), "media", err_cls)
    slots = media["slots"]
    if not isinstance(slots, list) or not 1 <= len(slots) <= MAX_MEDIA_SLOTS:
        raise err_cls(f"media.slots must contain 1 through {MAX_MEDIA_SLOTS} slots")
    seen: set[str] = set()
    for i, raw in enumerate(slots):
        field = f"media.slots[{i}]"
        slot = _f6_exact_keys(
            raw,
            {"id", "kind", "transport", "target_index", "required", "hot_swap", "writable", "min_bytes", "max_bytes"},
            {"extensions", "format", "icon"},
            field,
            err_cls,
        )
        sid = _check_ident(slot["id"], f"{field}.id", err_cls)
        if sid in seen:
            raise err_cls(f"duplicate media slot id {sid}")
        seen.add(sid)
        if slot["kind"] not in VALID_MEDIA_KINDS:
            raise err_cls(f"invalid {field}.kind")
        if slot["transport"] not in VALID_MEDIA_TRANSPORTS:
            raise err_cls(f"invalid {field}.transport")
        _check_int(slot["target_index"], f"{field}.target_index", 0, 255, err_cls)
        _check_bool(slot["required"], f"{field}.required", err_cls)
        _check_bool(slot["hot_swap"], f"{field}.hot_swap", err_cls)
        _check_bool(slot["writable"], f"{field}.writable", err_cls)
        lo = _check_int(slot["min_bytes"], f"{field}.min_bytes", 1, MAX_MEDIA_SLOT_BYTES, err_cls)
        _check_int(slot["max_bytes"], f"{field}.max_bytes", lo, MAX_MEDIA_SLOT_BYTES, err_cls)
        if "extensions" in slot:
            _check_unique_exts(slot["extensions"], f"{field}.extensions", MAX_MEDIA_EXTENSIONS, err_cls)
        if "format" in slot:
            _check_ident(slot["format"], f"{field}.format", err_cls)
        if "icon" in slot:
            _check_ident(slot["icon"], f"{field}.icon", err_cls)
    return media


def validate_firmware(value: object, err_cls=ValueError) -> dict:
    fw = _f6_exact_keys(value, {"slots"}, set(), "firmware", err_cls)
    slots = fw["slots"]
    if not isinstance(slots, list) or not 1 <= len(slots) <= MAX_FIRMWARE_SLOTS:
        raise err_cls(f"firmware.slots must contain 1 through {MAX_FIRMWARE_SLOTS} slots")
    seen_slots: set[str] = set()
    for i, raw in enumerate(slots):
        field = f"firmware.slots[{i}]"
        slot = _f6_exact_keys(raw, {"id", "required", "delivery", "files"}, {"when_extensions", "region_keyed"}, field, err_cls)
        sid = _check_ident(slot["id"], f"{field}.id", err_cls)
        if sid in seen_slots:
            raise err_cls(f"duplicate firmware slot id {sid}")
        seen_slots.add(sid)
        _check_bool(slot["required"], f"{field}.required", err_cls)
        if slot["delivery"] not in VALID_FIRMWARE_DELIVERIES:
            raise err_cls(f"invalid {field}.delivery")
        if "when_extensions" in slot:
            _check_unique_exts(slot["when_extensions"], f"{field}.when_extensions", MAX_FIRMWARE_EXTENSIONS, err_cls)
        if "region_keyed" in slot:
            _check_bool(slot["region_keyed"], f"{field}.region_keyed", err_cls)
        files = slot["files"]
        if not isinstance(files, list) or not 1 <= len(files) <= MAX_FIRMWARE_FILES:
            raise err_cls(f"{field}.files must contain 1 through {MAX_FIRMWARE_FILES} entries")
        multi = len(files) > 1
        seen_roles: set[str] = set()
        for j, fraw in enumerate(files):
            ff = f"{field}.files[{j}]"
            fobj = _f6_exact_keys(fraw, {"role", "target_index", "sizes"}, {"candidates"}, ff, err_cls)
            role = _check_ident(fobj["role"], f"{ff}.role", err_cls)
            if role in seen_roles:
                raise err_cls(f"duplicate firmware file role {role} in slot {sid}")
            seen_roles.add(role)
            _check_int(fobj["target_index"], f"{ff}.target_index", 0, 255, err_cls)
            cands = fobj.get("candidates")
            if multi and not cands:
                raise err_cls(f"{ff}.candidates is required for multi-file firmware slot {sid}")
            if cands is not None:
                if not isinstance(cands, list) or len(cands) > MAX_FIRMWARE_CANDIDATES:
                    raise err_cls(f"{ff}.candidates must be a list of at most {MAX_FIRMWARE_CANDIDATES} entries")
                seen_cands: set[str] = set()
                for cand in cands:
                    if not _valid_candidate(cand) or cand in seen_cands:
                        raise err_cls(f"invalid or duplicate {ff}.candidates entry {cand!r}")
                    seen_cands.add(cand)
            sizes = fobj["sizes"]
            if not isinstance(sizes, list) or not 1 <= len(sizes) <= MAX_FIRMWARE_SIZES:
                raise err_cls(f"{ff}.sizes must contain 1 through {MAX_FIRMWARE_SIZES} entries")
            seen_sizes: set[int] = set()
            for sz in sizes:
                _check_int(sz, f"{ff}.sizes", 1, MAX_FIRMWARE_FILE_BYTES, err_cls)
                if sz in seen_sizes:
                    raise err_cls(f"duplicate {ff}.sizes entry {sz}")
                seen_sizes.add(sz)
    return fw


def encode_format6_tables(root: dict, toml_string) -> list[str]:
    lines: list[str] = []
    if "media" in root:
        for slot in root["media"]["slots"]:
            lines.extend([
                "",
                "[[media.slots]]",
                f"id = {toml_string(slot['id'])}",
                f"kind = {toml_string(slot['kind'])}",
                f"transport = {toml_string(slot['transport'])}",
                f"target_index = {slot['target_index']}",
                f"required = {'true' if slot['required'] else 'false'}",
                f"hot_swap = {'true' if slot['hot_swap'] else 'false'}",
                f"writable = {'true' if slot['writable'] else 'false'}",
            ])
            if slot.get("extensions"):
                lines.append("extensions = [" + ", ".join(toml_string(e) for e in slot["extensions"]) + "]")
            lines.append(f"min_bytes = {slot['min_bytes']}")
            lines.append(f"max_bytes = {slot['max_bytes']}")
            if slot.get("format"):
                lines.append(f"format = {toml_string(slot['format'])}")
            if slot.get("icon"):
                lines.append(f"icon = {toml_string(slot['icon'])}")
    if "firmware" in root:
        for slot in root["firmware"]["slots"]:
            lines.extend([
                "",
                "[[firmware.slots]]",
                f"id = {toml_string(slot['id'])}",
                f"required = {'true' if slot['required'] else 'false'}",
                f"delivery = {toml_string(slot['delivery'])}",
            ])
            if slot.get("when_extensions"):
                lines.append("when_extensions = [" + ", ".join(toml_string(e) for e in slot["when_extensions"]) + "]")
            if slot.get("region_keyed"):
                lines.append("region_keyed = true")
            for fobj in slot["files"]:
                lines.extend([
                    "",
                    "[[firmware.slots.files]]",
                    f"role = {toml_string(fobj['role'])}",
                    f"target_index = {fobj['target_index']}",
                ])
                if fobj.get("candidates"):
                    lines.append("candidates = [" + ", ".join(toml_string(c) for c in fobj["candidates"]) + "]")
                lines.append("sizes = [" + ", ".join(str(sz) for sz in fobj["sizes"]) + "]")
    if "cpu" in root:
        cpu = root["cpu"]
        lines.extend(["", "[cpu]", f"abi = {toml_string(cpu['abi'])}"])
        slots = cpu.get("slots")
        if slots:
            for name in ("perf1", "perf0", "eff0"):
                if name not in slots:
                    continue
                slot = slots[name]
                lines.extend(["", f"[cpu.slots.{name}]", f"mode = {toml_string(slot['mode'])}"])
                if slot["mode"] == "exclusive":
                    lines.append(f"routine = {toml_string(slot['routine'])}")
                    if slot.get("scanout_role"):
                        lines.append(f"scanout_role = {toml_string(slot['scanout_role'])}")
                elif slot["mode"] == "pipeline":
                    lines.append("routines = [" + ", ".join(toml_string(r) for r in slot["routines"]) + "]")
                    if "max_step_us" in slot:
                        lines.append(f"max_step_us = {slot['max_step_us']}")
        if "binary" in cpu:
            b = cpu["binary"]
            lines.extend([
                "",
                "[cpu.binary]",
                f"file = {toml_string(b['file'])}",
                f"size = {b['size']}",
                f"sha256 = {toml_string(b['sha256'])}",
                f"scratch_bytes = {b['scratch_bytes']}",
                f"shared_bytes = {b['shared_bytes']}",
            ])
            if b.get("jit_bytes", 0) > 0:
                lines.append(f"jit_bytes = {b['jit_bytes']}")
            if b.get("jit_exec_slots"):
                lines.append("jit_exec_slots = [" + ", ".join(toml_string(s) for s in b["jit_exec_slots"]) + "]")
        if "fpga_coupling" in cpu:
            fc = cpu["fpga_coupling"]
            lines.extend(["", "[cpu.fpga_coupling]"])
            if fc.get("mmio_aperture"):
                lines.append(f"mmio_aperture = {toml_string(fc['mmio_aperture'])}")
            if fc.get("burst_window"):
                lines.append("burst_window = true")
            if fc.get("coherent_bytes", 0) > 0:
                lines.append(f"coherent_bytes = {fc['coherent_bytes']}")
            if "hps_window_slice" in fc:
                ws = fc["hps_window_slice"]
                lines.extend([
                    "",
                    "[cpu.fpga_coupling.hps_window_slice]",
                    f"offset = {ws['offset']}",
                    f"bytes = {ws['bytes']}",
                ])
            for irq in fc.get("fpga_irqs", []):
                lines.extend([
                    "",
                    "[[cpu.fpga_coupling.fpga_irqs]]",
                    f"line = {irq['line']}",
                    f"target = {toml_string(irq['target'])}",
                    f"trigger = {toml_string(irq['trigger'])}",
                    f"mode = {toml_string(irq['mode'])}",
                ])
    return lines


APP_CORE_ABI = "fes.appcore.v1"
APPCORE_ELF_FILE = "appcore.elf"
APPCORE_ABI_VERSION = 1
MAX_APPCORE_ELF_BYTES = 4 << 20
MAX_APPCORE_IMAGE_BYTES = 8 << 20
MAX_SCRATCH_BYTES = 8 << 20
MAX_SHARED_BYTES = 4 << 20
MAX_JIT_BYTES = 16 << 20
MAX_COMBINED_ARENA_BYTES = 16 << 20
MIN_COHERENT_BYTES = 256 << 10
MAX_COHERENT_BYTES = 2 << 20
MIN_HPS_WINDOW_OFFSET = 0x0200_0000
MAX_HPS_WINDOW_END = 0x1000_0000
MAX_FPGA_IRQS = 8
PAGE_SIZE = 4096
VALID_CPU_SLOT_NAMES = ("perf1", "perf0", "eff0")
VALID_CPU_SLOT_MODES = {"off", "exclusive", "pipeline"}
ROUTINE_HDMI_SCANOUT = "fes.routine.hdmi_scanout"
ROUTINE_HDMI_HELPER = "fes.routine.hdmi_helper"
ROUTINE_USB_INPUT = "fes.routine.usb_input"
ROUTINE_AUDIO_FIFO = "fes.routine.audio_fifo"
VALID_BUILTIN_ROUTINES = {
    ROUTINE_HDMI_SCANOUT,
    ROUTINE_HDMI_HELPER,
    ROUTINE_USB_INPUT,
    ROUTINE_AUDIO_FIFO,
    "fes.routine.ata_paged",
    "fes.routine.atapi_cd",
}
_CUSTOM_ROUTINE_RE = re.compile(r"custom:([a-z_][a-z0-9_]{0,63})\Z")
_EXPORT_NAME_RE = re.compile(r"[a-z_][a-z0-9_]{0,63}\Z")
MAX_PIPELINE_ROUTINES = 8
MIN_PIPELINE_STEP_US = 10
MAX_PIPELINE_STEP_US = 2000


def _is_custom_routine(routine: str) -> bool:
    return isinstance(routine, str) and _CUSTOM_ROUTINE_RE.fullmatch(routine) is not None


def _is_allowed_routine(routine: str) -> bool:
    return isinstance(routine, str) and (routine in VALID_BUILTIN_ROUTINES or _is_custom_routine(routine))


def _slot_has_routine(slot: dict, routine: str) -> bool:
    if slot["mode"] == "exclusive":
        return slot["routine"] == routine
    if slot["mode"] == "pipeline":
        return routine in slot["routines"]
    return False


def _is_pow2(val: int) -> bool:
    return val > 0 and (val & (val - 1)) == 0


def validate_cpu(value: object, platform: str, device: str, err_cls=ValueError, *, interfaces=None) -> dict:
    if platform != "de25_nano" or device != "A5EB013BB23BE4SCS":
        raise err_cls("cpu declaration requires de25_nano target")
    cpu = _f6_exact_keys(value, {"abi"}, {"slots", "binary", "fpga_coupling"}, "cpu", err_cls)
    if cpu["abi"] != APP_CORE_ABI:
        raise err_cls(f"unsupported cpu.abi {cpu['abi']!r}")
    declared: dict[str, dict] = {}
    if "slots" in cpu:
        slots = _f6_exact_keys(cpu["slots"], set(), set(VALID_CPU_SLOT_NAMES), "cpu.slots", err_cls)
        if not slots:
            raise err_cls("cpu.slots must declare at least one slot")
        for name in VALID_CPU_SLOT_NAMES:
            if name not in slots:
                continue
            field = f"cpu.slots.{name}"
            slot = _f6_exact_keys(
                slots[name], {"mode"}, {"routine", "routines", "max_step_us", "scanout_role"}, field, err_cls
            )
            mode = slot["mode"]
            if not isinstance(mode, str) or mode not in VALID_CPU_SLOT_MODES:
                raise err_cls(f"invalid {field}.mode")
            if "scanout_role" in slot:
                if name != "perf1":
                    raise err_cls(f"{field}.scanout_role is allowed only on perf1")
                if slot["scanout_role"] not in ("", "presenter"):
                    raise err_cls(f"invalid {field}.scanout_role")
                if slot["scanout_role"] == "presenter" and (
                    mode != "exclusive" or not _is_custom_routine(slot.get("routine", ""))
                ):
                    raise err_cls(f"{field}.scanout_role presenter requires exclusive custom: routine")
            if mode == "off":
                for forbidden in ("routine", "routines", "max_step_us", "scanout_role"):
                    if forbidden in slot:
                        raise err_cls(f"{field} mode off cannot specify {forbidden}")
            elif mode == "exclusive":
                if "routine" not in slot or not _is_allowed_routine(slot["routine"]):
                    raise err_cls(f"invalid {field}.routine")
                for forbidden in ("routines", "max_step_us"):
                    if forbidden in slot:
                        raise err_cls(f"{field} mode exclusive cannot specify {forbidden}")
            elif mode == "pipeline":
                for forbidden in ("routine", "scanout_role"):
                    if forbidden in slot:
                        raise err_cls(f"{field} mode pipeline cannot specify {forbidden}")
                routines = slot.get("routines")
                if not isinstance(routines, list) or not 1 <= len(routines) <= MAX_PIPELINE_ROUTINES:
                    raise err_cls(f"{field}.routines must contain 1 through {MAX_PIPELINE_ROUTINES} entries")
                seen: set[str] = set()
                for r in routines:
                    if not _is_allowed_routine(r):
                        raise err_cls(f"invalid {field}.routines entry {r!r}")
                    if r == ROUTINE_HDMI_HELPER:
                        raise err_cls(f"{field}.routines cannot include {ROUTINE_HDMI_HELPER}")
                    if r in seen:
                        raise err_cls(f"duplicate {field}.routines entry {r!r}")
                    seen.add(r)
                if "max_step_us" in slot:
                    _check_int(slot["max_step_us"], f"{field}.max_step_us", MIN_PIPELINE_STEP_US, MAX_PIPELINE_STEP_US, err_cls)
            declared[name] = slot

    perf1 = declared.get("perf1", {"mode": "exclusive", "routine": ROUTINE_HDMI_SCANOUT})
    eff0 = declared.get("eff0", {"mode": "pipeline", "routines": [ROUTINE_USB_INPUT, ROUTINE_AUDIO_FIFO]})
    if "perf0" in declared:
        perf0 = declared["perf0"]
    elif _slot_has_routine(perf1, ROUTINE_HDMI_SCANOUT) or _slot_has_routine(eff0, ROUTINE_HDMI_SCANOUT):
        perf0 = {"mode": "exclusive", "routine": ROUTINE_HDMI_HELPER}
    else:
        perf0 = {"mode": "off"}

    seen_global: dict[str, str] = {}
    has_scanout = False
    has_helper = False
    uses_custom = False
    slot_map = {"perf1": perf1, "perf0": perf0, "eff0": eff0}
    for name, slot in slot_map.items():
        rlist = [slot["routine"]] if slot["mode"] == "exclusive" else slot.get("routines", [])
        for r in rlist:
            if r in seen_global:
                raise err_cls(f"routine {r} assigned to both {seen_global[r]} and {name}")
            seen_global[r] = name
            if r == ROUTINE_HDMI_SCANOUT:
                has_scanout = True
            if r == ROUTINE_HDMI_HELPER:
                has_helper = True
            if _is_custom_routine(r):
                uses_custom = True
    if has_helper and not has_scanout:
        raise err_cls(f"{ROUTINE_HDMI_HELPER} requires {ROUTINE_HDMI_SCANOUT} on another slot")
    if perf1.get("scanout_role") == "presenter" and (has_scanout or has_helper):
        raise err_cls(
            f"perf1 scanout_role presenter cannot be combined with {ROUTINE_HDMI_SCANOUT} or {ROUTINE_HDMI_HELPER}"
        )

    if uses_custom and "binary" not in cpu:
        raise err_cls("cpu.binary is required when any slot uses a custom: routine")
    if not uses_custom and "binary" in cpu:
        raise err_cls("cpu.binary is forbidden when no slot uses a custom: routine")
    if "binary" in cpu:
        b = _f6_exact_keys(
            cpu["binary"],
            {"file", "size", "sha256", "scratch_bytes", "shared_bytes"},
            {"jit_bytes", "jit_exec_slots"},
            "cpu.binary",
            err_cls,
        )
        if b["file"] != APPCORE_ELF_FILE:
            raise err_cls(f"cpu.binary.file must be {APPCORE_ELF_FILE}")
        _check_int(b["size"], "cpu.binary.size", 1, MAX_APPCORE_ELF_BYTES, err_cls)
        if not isinstance(b["sha256"], str) or HEX64_RE.fullmatch(b["sha256"]) is None:
            raise err_cls("invalid cpu.binary.sha256")
        scratch = _check_int(b["scratch_bytes"], "cpu.binary.scratch_bytes", 0, MAX_SCRATCH_BYTES, err_cls)
        shared = _check_int(b["shared_bytes"], "cpu.binary.shared_bytes", 0, MAX_SHARED_BYTES, err_cls)
        jit = _check_int(b.get("jit_bytes", 0), "cpu.binary.jit_bytes", 0, MAX_JIT_BYTES, err_cls)
        if scratch % PAGE_SIZE or shared % PAGE_SIZE or jit % PAGE_SIZE:
            raise err_cls("cpu.binary arena sizes must be 4096-byte aligned")
        if scratch + shared + jit > MAX_COMBINED_ARENA_BYTES:
            raise err_cls(f"cpu.binary combined arenas exceed {MAX_COMBINED_ARENA_BYTES}")
        if jit > 0:
            exec_slots = b.get("jit_exec_slots")
            if not isinstance(exec_slots, list) or not exec_slots:
                raise err_cls("cpu.binary.jit_exec_slots is required when jit_bytes > 0")
            seen_exec: set[str] = set()
            for es in exec_slots:
                if not isinstance(es, str) or es not in VALID_CPU_SLOT_NAMES:
                    raise err_cls(f"invalid cpu.binary.jit_exec_slots entry {es!r}")
                if es in seen_exec:
                    raise err_cls(f"duplicate cpu.binary.jit_exec_slots entry {es!r}")
                target_slot = slot_map[es]
                target_routines = (
                    [target_slot["routine"]]
                    if target_slot["mode"] == "exclusive"
                    else target_slot.get("routines", [])
                )
                if not any(_is_custom_routine(r) for r in target_routines):
                    raise err_cls(f"cpu.binary.jit_exec_slots entry {es!r} must run a custom: routine")
                seen_exec.add(es)
        elif "jit_exec_slots" in b and b["jit_exec_slots"]:
            raise err_cls("cpu.binary.jit_exec_slots is forbidden when jit_bytes == 0")

    if "fpga_coupling" in cpu:
        fc = _f6_exact_keys(
            cpu["fpga_coupling"],
            set(),
            {"mmio_aperture", "burst_window", "hps_window_slice", "coherent_bytes", "fpga_irqs"},
            "cpu.fpga_coupling",
            err_cls,
        )
        if "mmio_aperture" in fc and fc["mmio_aperture"] not in ("", "core-64k"):
            raise err_cls("invalid cpu.fpga_coupling.mmio_aperture")
        if "burst_window" in fc and type(fc["burst_window"]) is not bool:
            raise err_cls("cpu.fpga_coupling.burst_window must be a boolean")
        if "hps_window_slice" in fc:
            ws = _f6_exact_keys(fc["hps_window_slice"], {"offset", "bytes"}, set(), "cpu.fpga_coupling.hps_window_slice", err_cls)
            off = _check_int(ws["offset"], "cpu.fpga_coupling.hps_window_slice.offset", MIN_HPS_WINDOW_OFFSET, MAX_HPS_WINDOW_END - PAGE_SIZE, err_cls)
            sz = _check_int(ws["bytes"], "cpu.fpga_coupling.hps_window_slice.bytes", PAGE_SIZE, MAX_HPS_WINDOW_END, err_cls)
            if off % PAGE_SIZE or sz % PAGE_SIZE or off + sz > MAX_HPS_WINDOW_END:
                raise err_cls("invalid cpu.fpga_coupling.hps_window_slice alignment or bounds")
            has_iface = any(
                isinstance(i, dict) and i.get("id") == "fes.fabric.de25-hps-window" and i.get("major") == 1
                for i in (interfaces or [])
            )
            if not has_iface:
                raise err_cls("cpu.fpga_coupling.hps_window_slice requires fes.fabric.de25-hps-window 1.x")
        if "coherent_bytes" in fc:
            cb = _check_int(fc["coherent_bytes"], "cpu.fpga_coupling.coherent_bytes", 0, MAX_COHERENT_BYTES, err_cls)
            if cb != 0 and (cb < MIN_COHERENT_BYTES or not _is_pow2(cb)):
                raise err_cls("cpu.fpga_coupling.coherent_bytes must be 0 or power-of-two in 256KiB..2MiB")
            if cb != 0:
                if "binary" not in cpu:
                    raise err_cls("cpu.fpga_coupling.coherent_bytes requires a custom: routine and cpu.binary")
                has_coh_iface = any(
                    isinstance(i, dict) and i.get("id") == "fes.fabric.de25-coherent-arena" and i.get("major") == 1
                    for i in (interfaces or [])
                )
                if not has_coh_iface:
                    raise err_cls("cpu.fpga_coupling.coherent_bytes requires fes.fabric.de25-coherent-arena 1.x")
        if "fpga_irqs" in fc:
            irqs = fc["fpga_irqs"]
            if not isinstance(irqs, list) or len(irqs) > MAX_FPGA_IRQS:
                raise err_cls(f"cpu.fpga_coupling.fpga_irqs must contain 0 through {MAX_FPGA_IRQS} entries")
            seen_lines: set[int] = set()
            for idx, item in enumerate(irqs):
                irq = _f6_exact_keys(item, {"line", "target", "trigger", "mode"}, set(), f"cpu.fpga_coupling.fpga_irqs[{idx}]", err_cls)
                line = _check_int(irq["line"], f"fpga_irqs[{idx}].line", 0, 63, err_cls)
                if line in seen_lines:
                    raise err_cls(f"duplicate fpga_irqs line {line}")
                seen_lines.add(line)
                target = irq["target"]
                if target not in slot_map:
                    raise err_cls(f"invalid fpga_irqs[{idx}].target")
                if slot_map[target]["mode"] == "off":
                    raise err_cls(f"fpga_irqs[{idx}] targets off slot {target}")
                if irq["trigger"] not in ("edge", "level"):
                    raise err_cls(f"invalid fpga_irqs[{idx}].trigger")
                if irq["mode"] not in ("wfi", "vector"):
                    raise err_cls(f"invalid fpga_irqs[{idx}].mode")
    return cpu


def _find_seg(segments: list[tuple[int, int, int, int, int]], vaddr: int, size: int):
    end = vaddr + size
    if end < vaddr:
        return None
    for seg in segments:
        if vaddr >= seg[1] and end <= seg[1] + seg[3]:
            return seg
    return None


def _vaddr_to_off(segments: list[tuple[int, int, int, int, int]], vaddr: int, size: int):
    end = vaddr + size
    if end < vaddr:
        return None
    for off, va, filesz, _memsz, _flags in segments:
        if vaddr >= va and end <= va + filesz:
            return off + (vaddr - va)
    return None


def validate_appcore_elf(data: bytes, err_cls=ValueError) -> dict[str, dict[str, int]]:
    """Validate all 7 ADR 0020 §6 admission rules on appcore.elf."""
    if len(data) < 64 or len(data) > MAX_APPCORE_ELF_BYTES:
        raise err_cls("appcore.elf size out of bounds")
    if data[:4] != b"\x7fELF" or data[4] != 2 or data[5] != 1:
        raise err_cls("appcore.elf must be ELF64 little-endian")
    e_type, e_machine = struct.unpack_from("<HH", data, 16)
    if e_machine != 183 or e_type != 3:
        raise err_cls("appcore.elf must be EM_AARCH64 ET_DYN")
    e_phoff, e_shoff = struct.unpack_from("<QQ", data, 32)
    e_phentsize, e_phnum, e_shentsize, e_shnum, e_shstrndx = struct.unpack_from("<HHHHH", data, 54)
    if e_phnum == 0 or e_phentsize < 56 or e_phoff + e_phnum * e_phentsize > len(data):
        raise err_cls("appcore.elf invalid program headers")
    segments: list[tuple[int, int, int, int, int]] = []
    dyn_seg = None
    for i in range(e_phnum):
        p_type, p_flags, p_offset, p_vaddr, _p_paddr, p_filesz, p_memsz = struct.unpack_from(
            "<IIQQQQQ", data, e_phoff + i * e_phentsize
        )
        if p_type == 3:
            raise err_cls("appcore.elf PT_INTERP is forbidden")
        if p_type == 1:
            if (p_flags & 3) == 3:
                raise err_cls("appcore.elf PT_LOAD violates W^X")
            if p_filesz > p_memsz or p_offset + p_filesz > len(data):
                raise err_cls("appcore.elf PT_LOAD out of bounds")
            if p_memsz > 0:
                segments.append((p_offset, p_vaddr, p_filesz, p_memsz, p_flags))
        elif p_type == 2:
            if p_offset + p_filesz > len(data):
                raise err_cls("appcore.elf PT_DYNAMIC out of bounds")
            dyn_seg = (p_offset, p_filesz)
    if not segments:
        raise err_cls("appcore.elf has no PT_LOAD segments")
    segments.sort(key=lambda s: s[1])
    min_va = segments[0][1]
    if min_va % PAGE_SIZE:
        raise err_cls("appcore.elf lowest PT_LOAD not page aligned")
    max_va = 0
    page_perms: dict[int, int] = {}
    for idx, (_off, va, _fs, ms, fl) in enumerate(segments):
        if idx > 0 and va < segments[idx - 1][1] + segments[idx - 1][3]:
            raise err_cls("appcore.elf overlapping PT_LOAD segments")
        max_va = max(max_va, va + ms)
        perm = 1 if (fl & 1) else (2 if (fl & 2) else 4)
        for p in range(va & ~(PAGE_SIZE - 1), (va + ms + PAGE_SIZE - 1) & ~(PAGE_SIZE - 1), PAGE_SIZE):
            if p in page_perms and page_perms[p] != perm:
                raise err_cls("appcore.elf conflicting page permissions")
            page_perms[p] = perm
    if max_va - min_va > MAX_APPCORE_IMAGE_BYTES:
        raise err_cls("appcore.elf virtual span exceeds limit")

    sections = []
    if e_shnum > 0:
        if e_shentsize < 64 or e_shoff + e_shnum * e_shentsize > len(data) or e_shstrndx >= e_shnum:
            raise err_cls("appcore.elf invalid section headers")
        str_off, str_sz = struct.unpack_from("<QQ", data, e_shoff + e_shstrndx * e_shentsize + 24)
        if str_off + str_sz > len(data):
            raise err_cls("appcore.elf shstrtab out of bounds")
        shstr = data[str_off : str_off + str_sz]
        for i in range(e_shnum):
            base = e_shoff + i * e_shentsize
            name_off, sh_type, sh_flags, sh_addr, sh_offset, sh_size, sh_link, sh_info, sh_align, sh_entsize = struct.unpack_from(
                "<IIQQQQIIQQ", data, base
            )
            if sh_type != 8 and sh_offset + sh_size > len(data):
                raise err_cls("appcore.elf section out of bounds")
            end = shstr.find(b"\0", name_off)
            sname = shstr[name_off:end].decode("ascii", "replace") if name_off < len(shstr) and end >= 0 else ""
            sections.append((sname, sh_type, sh_addr, sh_offset, sh_size, sh_entsize))

    relocs: dict[int, int] = {}

    def add_rela(r_off: int, r_info: int, r_addend: int) -> None:
        r_type = r_info & 0xFFFFFFFF
        if r_type == 0:
            return
        if r_type != 1027:
            raise err_cls("appcore.elf forbidden relocation type")
        if r_off % 8:
            raise err_cls("appcore.elf unaligned relocation")
        seg = _find_seg(segments, r_off, 8)
        if seg is None or (seg[4] & 2) == 0 or (seg[4] & 1) != 0:
            raise err_cls("appcore.elf relocation outside writable non-exec PT_LOAD")
        if r_addend < min_va or r_addend >= max_va:
            raise err_cls("appcore.elf relocation addend out of image bounds")
        relocs.setdefault(r_off, r_addend)

    dyn_rela = (0, 0, 0)
    if dyn_seg is not None:
        d_off, d_sz = dyn_seg
        if d_sz % 16:
            raise err_cls("appcore.elf malformed PT_DYNAMIC")
        ra, rs, re_sz = 0, 0, 0
        for pos in range(d_off, d_off + d_sz, 16):
            tag, val = struct.unpack_from("<qQ", data, pos)
            if tag == 0:
                break
            if tag == 1:
                raise err_cls("appcore.elf DT_NEEDED is forbidden")
            if tag == 22 or (tag == 30 and (val & 4)):
                raise err_cls("appcore.elf textrel is forbidden")
            if tag == 7:
                ra = val
            elif tag == 8:
                rs = val
            elif tag == 9:
                re_sz = val
        dyn_rela = (ra, rs, re_sz)
    if dyn_rela[1] > 0:
        if dyn_rela[2] != 24 or dyn_rela[1] % 24:
            raise err_cls("appcore.elf malformed DT_RELA")
        foff = _vaddr_to_off(segments, dyn_rela[0], dyn_rela[1])
        if foff is None:
            raise err_cls("appcore.elf DT_RELA out of PT_LOAD")
        for pos in range(foff, foff + dyn_rela[1], 24):
            ro, ri, rad = struct.unpack_from("<QQq", data, pos)
            add_rela(ro, ri, rad)

    export_sec = None
    for sname, sh_type, sh_addr, sh_offset, sh_size, sh_entsize in sections:
        if sh_type == 9:
            raise err_cls("appcore.elf SHT_REL is forbidden")
        if sh_type == 4 and sh_size > 0:
            ent = sh_entsize or 24
            if ent != 24 or sh_size % 24:
                raise err_cls("appcore.elf malformed SHT_RELA")
            for pos in range(sh_offset, sh_offset + sh_size, 24):
                ro, ri, rad = struct.unpack_from("<QQq", data, pos)
                add_rela(ro, ri, rad)
        elif sh_type in (2, 11):
            ent = sh_entsize or 24
            if ent != 24 or sh_size % 24:
                raise err_cls("appcore.elf malformed symtab")
            for pos in range(sh_offset + 24, sh_offset + sh_size, 24):
                shndx = struct.unpack_from("<H", data, pos + 6)[0]
                if shndx == 0:
                    raise err_cls("appcore.elf undefined external symbol")
        if sname == ".fes_appcore_exports":
            if export_sec is not None:
                raise err_cls("appcore.elf duplicate .fes_appcore_exports")
            export_sec = (sh_addr, sh_size)
    if export_sec is None or export_sec[1] == 0 or export_sec[1] % 16 or export_sec[1] // 16 > 64:
        raise err_cls("appcore.elf missing or invalid .fes_appcore_exports")
    if _vaddr_to_off(segments, export_sec[0], export_sec[1]) is None:
        raise err_cls("appcore.elf .fes_appcore_exports not backed by PT_LOAD")

    def resolve_ptr(va: int) -> int:
        if va in relocs:
            return relocs[va]
        foff = _vaddr_to_off(segments, va, 8)
        if foff is None:
            raise err_cls("appcore.elf pointer field out of bounds")
        return struct.unpack_from("<Q", data, foff)[0]

    exports: dict[str, dict[str, int]] = {}
    for i in range(export_sec[1] // 16):
        ea = export_sec[0] + i * 16
        name_ptr = resolve_ptr(ea)
        vt_ptr = resolve_ptr(ea + 8)
        seg = _find_seg(segments, name_ptr, 1)
        if seg is None:
            raise err_cls("appcore.elf export name out of bounds")
        noff = seg[0] + (name_ptr - seg[1])
        nend = data.find(b"\0", noff, min(seg[0] + seg[2], noff + 65))
        if nend < 0:
            raise err_cls("appcore.elf export name unterminated")
        name = data[noff:nend].decode("ascii", "strict")
        if _EXPORT_NAME_RE.fullmatch(name) is None or name in exports:
            raise err_cls(f"appcore.elf invalid or duplicate export {name!r}")
        voff = _vaddr_to_off(segments, vt_ptr, 48)
        if voff is None:
            raise err_cls("appcore.elf export vtable out of bounds")
        abi_ver, flags = struct.unpack_from("<II", data, voff)
        if abi_ver != APPCORE_ABI_VERSION:
            raise err_cls("appcore.elf unsupported export abi_version")
        fns = {}
        for idx, label in enumerate(("init", "run", "step", "quiesce", "on_irq")):
            fn = resolve_ptr(vt_ptr + 8 + idx * 8)
            if fn != 0:
                if fn % 4:
                    raise err_cls("appcore.elf unaligned routine pointer")
                fseg = _find_seg(segments, fn, 4)
                if fseg is None or (fseg[4] & 1) == 0:
                    raise err_cls("appcore.elf routine pointer outside executable PT_LOAD")
            fns[label] = fn
        fns["flags"] = flags
        exports[name] = fns
    return exports


def validate_appcore_member(fields: dict, elf_bytes: bytes, err_cls=ValueError) -> dict[str, dict[str, int]]:
    b = fields["cpu"]["binary"]
    if len(elf_bytes) != b["size"] or hashlib.sha256(elf_bytes).hexdigest() != b["sha256"]:
        raise err_cls("appcore.elf size or digest does not match manifest")
    exports = validate_appcore_elf(elf_bytes, err_cls)
    slots_decl = fields["cpu"].get("slots", {})
    perf1 = slots_decl.get("perf1", {"mode": "exclusive", "routine": ROUTINE_HDMI_SCANOUT})
    eff0 = slots_decl.get("eff0", {"mode": "pipeline", "routines": [ROUTINE_USB_INPUT, ROUTINE_AUDIO_FIFO]})
    if "perf0" in slots_decl:
        perf0 = slots_decl["perf0"]
    elif _slot_has_routine(perf1, ROUTINE_HDMI_SCANOUT) or _slot_has_routine(eff0, ROUTINE_HDMI_SCANOUT):
        perf0 = {"mode": "exclusive", "routine": ROUTINE_HDMI_HELPER}
    else:
        perf0 = {"mode": "off"}
    vec_slots = {
        irq["target"]
        for irq in fields["cpu"].get("fpga_coupling", {}).get("fpga_irqs", [])
        if irq["mode"] == "vector"
    }
    for name, slot in (("perf1", perf1), ("perf0", perf0), ("eff0", eff0)):
        if slot["mode"] == "exclusive" and _is_custom_routine(slot["routine"]):
            ename = slot["routine"][7:]
            if ename not in exports or exports[ename]["run"] == 0:
                raise err_cls(f"appcore.elf missing exclusive run() export {ename!r}")
            if name in vec_slots and exports[ename]["on_irq"] == 0:
                raise err_cls(f"appcore.elf export {ename!r} missing on_irq()")
        elif slot["mode"] == "pipeline":
            for r in slot["routines"]:
                if _is_custom_routine(r):
                    ename = r[7:]
                    if ename not in exports or exports[ename]["step"] == 0:
                        raise err_cls(f"appcore.elf missing pipeline step() export {ename!r}")
                    if name in vec_slots and exports[ename]["on_irq"] == 0:
                        raise err_cls(f"appcore.elf export {ename!r} missing on_irq()")
    return exports


def build_format6_archive(fields: dict, payload: bytes, appcore: bytes | None = None) -> bytes:
    """Build a canonical 2- or 3-member format-6 .fcore archive."""
    manifest = encode_manifest(fields)
    if appcore is not None:
        validate_appcore_member(fields, appcore, PackageError)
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


def reseal_format6_appcore(archive_path: Path, appcore: bytes, *, cpu: dict | None = None) -> bytes:
    """Reseal only appcore.elf (and optional cpu table) inside a format-6 archive."""
    pkg = read_package(archive_path)
    if pkg.fields["format"] != 6:
        raise PackageError("reseal requires a format-6 archive")
    fields = json.loads(json.dumps(pkg.fields))
    if cpu is not None:
        fields["cpu"] = json.loads(json.dumps(cpu))
    if "cpu" not in fields or "binary" not in fields["cpu"]:
        raise PackageError("reseal requires [cpu.binary]")
    fields["cpu"]["binary"]["file"] = APPCORE_ELF_FILE
    fields["cpu"]["binary"]["size"] = len(appcore)
    fields["cpu"]["binary"]["sha256"] = hashlib.sha256(appcore).hexdigest()
    return build_format6_archive(fields, pkg.payload_bytes, appcore)


if __name__ == "__main__":
    sys.exit(main())
