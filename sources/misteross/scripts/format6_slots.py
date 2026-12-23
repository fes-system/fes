"""Shared validation and TOML encoding for .fcore format 6 [media] and [firmware] (ADR 0016)."""
from __future__ import annotations

import re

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
VALID_FIRMWARE_DELIVERIES = frozenset({"rom-link", "rom-load", "mister-ioctl", "mister-neogeo-pack"})

_IDENT_RE = re.compile(r"[a-z][a-z0-9_.-]{0,95}\Z")
_EXT_RE = re.compile(r"\.[a-z0-9]{1,15}\Z")


def _check_ident(value: object, field: str, err_cls) -> str:
    if not isinstance(value, str) or _IDENT_RE.fullmatch(value) is None:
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


def _exact_keys(table: object, required: set[str], optional: set[str], field: str, err_cls) -> dict:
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
    media = _exact_keys(value, {"slots"}, set(), "media", err_cls)
    slots = media["slots"]
    if not isinstance(slots, list) or not 1 <= len(slots) <= MAX_MEDIA_SLOTS:
        raise err_cls(f"media.slots must contain 1 through {MAX_MEDIA_SLOTS} slots")
    seen: set[str] = set()
    for i, raw in enumerate(slots):
        field = f"media.slots[{i}]"
        slot = _exact_keys(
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
    fw = _exact_keys(value, {"slots"}, set(), "firmware", err_cls)
    slots = fw["slots"]
    if not isinstance(slots, list) or not 1 <= len(slots) <= MAX_FIRMWARE_SLOTS:
        raise err_cls(f"firmware.slots must contain 1 through {MAX_FIRMWARE_SLOTS} slots")
    seen_slots: set[str] = set()
    for i, raw in enumerate(slots):
        field = f"firmware.slots[{i}]"
        slot = _exact_keys(raw, {"id", "required", "delivery", "files"}, {"when_extensions", "region_keyed"}, field, err_cls)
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
            fobj = _exact_keys(fraw, {"role", "target_index", "sizes"}, {"candidates"}, ff, err_cls)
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
    return lines
