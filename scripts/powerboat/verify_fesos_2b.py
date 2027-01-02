#!/usr/bin/env python3
"""Verify DE25 FesOS 2B HTTP/UART smoke cleanly across U-Boot and FesOS boot paths."""
from __future__ import annotations

import argparse
import base64
from datetime import datetime
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import secrets
import select
import shlex
import shutil
import struct
import subprocess
import sys
import termios
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import zlib
import wave

def _resolve_repo_root() -> Path:
    env_repo = os.environ.get("FES_REPO")
    if env_repo and (Path(env_repo) / "scripts/de25_restore.py").is_file():
        return Path(env_repo)
    here = Path(__file__).resolve().parents[2]
    if (here / "scripts/de25_restore.py").is_file():
        return here
    for candidate in (Path("/home/deano/fes-system-main"), Path("/home/deano/fes")):
        if (candidate / "scripts/de25_restore.py").is_file():
            return candidate
    return here


REPO = _resolve_repo_root()
DEFAULT_KSSH = "/home/deano/lander-hilq/kits/kssh"
DEFAULT_RESTORE_PY = REPO / "scripts/de25_restore.py"
DEFAULT_RERECORD_PY = REPO / "scripts/powerboat/de25_boot_rerecord.py"
DEFAULT_CURRENT_JSON = Path("/home/deano/lander-hilq/current.json")
DEFAULT_HOST_BIN_FALLBACK = Path("/home/deano/.local/bin/fogcast-api")


def resolve_restore_py(explicit: str | os.PathLike | None = None) -> Path:
    if explicit:
        return Path(explicit)
    for candidate in (
        DEFAULT_RESTORE_PY,
        Path(__file__).resolve().parent / "de25_restore.py",
        Path("/home/deano/fes-system-main/scripts/de25_restore.py"),
        Path("/home/deano/fes/scripts/de25_restore.py"),
    ):
        if candidate.is_file():
            return candidate
    return DEFAULT_RESTORE_PY


def resolve_rerecord_py(explicit: str | os.PathLike | None = None) -> Path:
    if explicit:
        return Path(explicit)
    for candidate in (
        DEFAULT_RERECORD_PY,
        Path(__file__).resolve().parent / "de25_boot_rerecord.py",
        Path("/home/deano/fes/scripts/powerboat/de25_boot_rerecord.py"),
    ):
        if candidate.is_file():
            return candidate
    return DEFAULT_RERECORD_PY

UPLOAD_PATH = "/media/fat/FES/UPLOAD.BIN"
BOOTCFG_PATH = "/media/fat/FES/BOOT.CFG"
UBOOT_PATH = "/media/fat/u-boot.itb"
AGENT_JSON_PATH = "/media/fat/FES/AGENT.JSN"
AGENT_TOML_PATH = "/media/fat/fogcast/agent.toml"

BOOT_CFG_CLEARED_FESOS_RE = re.compile(r"FES_NATIVE_BOOT_CFG_CLEARED next=fesos")
BOOT_CFG_CLEARED_UBOOT_RE = re.compile(r"FES dual-boot: cleared one-shot next in FES/BOOT\.CFG")
BOOT_CFG_CLEARED_ANY_PAT = (
    r"(?:FES_NATIVE_BOOT_CFG_CLEARED next=fesos|FES dual-boot: cleared one-shot next in FES/BOOT\.CFG)"
)
AGENT_ADDR_RE = re.compile(r"FES_NATIVE_AGENT_READY[^\n]*addr=([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+(?::[0-9]+)?)")

KIT_PROFILES: dict[str, dict] = {
    "TRWU8J8G": {
        "serial": "TRWU8J8G",
        "kit": "J8G",
        "kit_id": "de25-j8g",
        "alias": "D25",
        "mac": "02:69:84:5a:00:43",
        "linux_ip": "192.168.10.119",
        "target_id": "e2a51a4f-bae2-4041-a4e4-51f6774d4e45",
        "record": Path("/home/deano/fes-hil/baselines/current-restore-de25.json"),
        "uart_dev": "/dev/serial/by-id/usb-TERASIC_DE25-Nano_TRWU8J8G-if02-port0",
        "host_port": 19918,
    },
    "TRWU8CBL": {
        "serial": "TRWU8CBL",
        "kit": "CBL",
        "kit_id": "de25-cbl",
        "alias": "CBL",
        "mac": "02:40:91:cd:2a:a5",
        "linux_ip": "192.168.10.20",
        "target_id": "bcb19027-e010-4b23-b750-e4224d36a33b",
        "record": Path("/home/deano/fes-hil/baselines/current-restore-de25-TRWU8CBL.json"),
        "uart_dev": "/dev/serial/by-id/usb-TERASIC_DE25-Nano_TRWU8CBL-if02-port0",
        "host_port": 19919,
    },
}


def now_iso() -> str:
    return datetime.now().astimezone().isoformat()


def sha_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def select_kit_profile(serial: str | None = None) -> dict:
    chosen = (serial or os.environ.get("DE25_SERIAL") or "TRWU8J8G").strip()
    prof = KIT_PROFILES.get(chosen)
    if prof is not None:
        return dict(prof)
    if not re.fullmatch(r"[A-Za-z0-9]{4,32}", chosen) or chosen in ("A", "B"):
        raise ValueError(f"unsupported DE25 serial {chosen!r}; expected one of {sorted(KIT_PROFILES)}")
    explicit = os.environ.get("DE25_RESTORE_BASELINE", "").strip()
    bdir = Path(os.environ.get("DE25_BASELINES_DIR") or "/home/deano/fes-hil/baselines")
    candidate = Path(explicit) if explicit else (bdir / f"current-restore-de25-{chosen}.json")
    if not candidate.is_file():
        raise ValueError(
            f"unsupported DE25 serial {chosen!r}; expected one of {sorted(KIT_PROFILES)} or baseline {candidate}"
        )
    data = json.loads(candidate.read_text(encoding="utf-8"))
    if data.get("serial") != chosen:
        raise ValueError(f"baseline {candidate} serial {data.get('serial')!r} does not match {chosen!r}")
    kit_id = str(data.get("kit_id") or "").strip()
    target_id = str(data.get("target_id") or "").strip()
    mac = str(data.get("mac") or os.environ.get("DE25_MAC") or "").strip().lower()
    raw_addr = str(data.get("linux_ip") or data.get("address") or data.get("ip") or os.environ.get("DE25_ADDR") or "").strip()
    if "://" in raw_addr:
        linux_ip = urllib.parse.urlparse(raw_addr).hostname or ""
    else:
        linux_ip = raw_addr.split(":", 1)[0]
    if not (kit_id and target_id and linux_ip and re.fullmatch(r"[0-9a-f]{2}(:[0-9a-f]{2}){5}", mac)):
        raise ValueError(f"baseline {candidate} missing required DE25 kit identity fields")
    short = chosen[-3:].upper()
    host_port = int(data.get("host_port") or (19900 + zlib.crc32(chosen.encode()) % 500))
    by_id_dir = os.environ.get("DE25_SERIAL_BY_ID_DIR") or "/dev/serial/by-id"
    env_uart = str(os.environ.get("DE25_UART_DEV") or "").strip()
    baseline_uart = str(data.get("uart_dev") or "").strip()
    baseline_usb = str(data.get("usb_serial") or "").strip()
    if env_uart:
        uart_dev = env_uart
    elif baseline_uart:
        uart_dev = baseline_uart
    elif baseline_usb and re.fullmatch(r"[A-Za-z0-9]{4,32}", baseline_usb):
        uart_dev = f"{by_id_dir}/usb-TERASIC_DE25-Nano_{baseline_usb}-if02-port0"
    else:
        uart_dev = f"{by_id_dir}/usb-TERASIC_DE25-Nano_{chosen}-if02-port0"
    return {
        "serial": chosen,
        "kit": short,
        "kit_id": kit_id,
        "alias": short,
        "mac": mac,
        "linux_ip": linux_ip,
        "target_id": target_id,
        "record": candidate,
        "uart_dev": uart_dev,
        "host_port": host_port,
    }


def resolve_host_bin(explicit: str | None = None, current_json: Path = DEFAULT_CURRENT_JSON) -> Path:
    if explicit:
        return Path(explicit)
    try:
        data = json.loads(current_json.read_text(encoding="utf-8"))
        host_bin = data.get("host_binary")
        if isinstance(host_bin, str) and host_bin.strip() and Path(host_bin).is_file():
            return Path(host_bin)
    except (OSError, ValueError):
        pass
    return DEFAULT_HOST_BIN_FALLBACK


def should_send_ctrl_b_fallback(uart_text_after_ready: str) -> bool:
    """Return True when no reboot trampoline, U-Boot banner, or panic appeared after FesOS booted."""
    return not any(tok in uart_text_after_ready for tok in ("FES_DUALBOOT_TRAMPOLINE", "U-Boot 2025", "panic:"))


def match_boot_cfg_cleared(uart_text: str) -> str | None:
    """Identify which boot stage logged the one-shot BOOT.CFG clear."""
    if BOOT_CFG_CLEARED_UBOOT_RE.search(uart_text):
        return "uboot"
    if BOOT_CFG_CLEARED_FESOS_RE.search(uart_text):
        return "fesos"
    return None


def validate_boot_os_cleared(boot_os: dict) -> tuple[bool, str]:
    """Verify live FesOS GET /v1/boot/os reports active=fesos with next cleared."""
    if not isinstance(boot_os, dict):
        return False, "boot/os payload must be a JSON object"
    if boot_os.get("active") != "fesos":
        return False, f"expected active='fesos', got {boot_os.get('active')!r}"
    if boot_os.get("next") != "":
        return False, f"expected cleared next='', got {boot_os.get('next')!r}"
    return True, "ok"


def validate_boot_cfg_next_cleared(boot_cfg_text: str) -> tuple[bool, str]:
    """Verify FES/BOOT.CFG preserves format=1, default=linux, and empty next=."""
    kv: dict[str, str] = {}
    for raw_line in boot_cfg_text.splitlines():
        line = raw_line.strip()
        if not line:
            continue
        if "=" not in line:
            return False, f"malformed BOOT.CFG line {line!r}"
        key, val = line.split("=", 1)
        kv[key.strip()] = val.strip()
    if kv.get("format") != "1":
        return False, f"unexpected BOOT.CFG format={kv.get('format')!r}"
    if kv.get("default") != "linux":
        return False, f"unexpected BOOT.CFG default={kv.get('default')!r}"
    if kv.get("next") != "":
        return False, f"one-shot next was not cleared: next={kv.get('next')!r}"
    return True, "ok"


def build_boot_markers(target_id: str) -> list[tuple[str, str, int]]:
    """Return ordered UART boot markers accepting either U-Boot or FesOS BOOT.CFG clear."""
    return [
        (r"FES dual-boot: attempting fesos", "attempt_fesos", 150),
        (BOOT_CFG_CLEARED_ANY_PAT, "cfg_cleared", 150),
        (r"FES_NATIVE_SMP_WORKERS online=3 a76=2", "smp_workers", 150),
        (
            r"FES_NATIVE_CPUHDMI_SELFTEST status=pass cases=(?:7|12) workers=3 a76=2 duration_us=[0-9]+",
            "cpuhdmi_selftest",
            150,
        ),
        (rf"FES_NATIVE_AGENT_READY[^\n]*target_id={re.escape(target_id)}", "agent_ready", 150),
        (r"FES_NATIVE_TENFOOT_BEGIN display=fpga-menu", "tenfoot_begin", 150),
    ]


CONTRACT5_SURFACES = (
    "load_bitstream",
    "map_granted_memory",
    "scan_out_frame",
    "read_input",
    "mount_data",
    "select_boot_slot",
    "kick_watchdog",
    "bring_up_network",
)

CONTRACT5_UART_PATTERNS = (
    ("hps_context", r"FES_NATIVE_HPS_CONTEXT PASS"),
    ("hps_io", r"FES_NATIVE_HPS_IO PASS"),
    ("pr_shell", r"FES_NATIVE_PR_SHELL_READY"),
    ("fesdata3_mounted", r"FES_NATIVE_FESDATA3_MOUNTED[^\n]*writable=true"),
    ("fesdata3_storage", r"FES_NATIVE_FESDATA3_STORAGE"),
    ("watchdog_armed", r"FES_NATIVE_WATCHDOG_ARMED"),
    ("shared_usb", r"FES_NATIVE_SHARED_USB READY"),
    ("network_dhcp", r"FES_NATIVE_NETWORK_DHCP"),
)

PNG_SIGNATURE = b"\x89PNG\r\n\x1a\n"


def _paeth_predictor(a: int, b: int, c: int) -> int:
    p = a + b - c
    pa = abs(p - a)
    pb = abs(p - b)
    pc = abs(p - c)
    if pa <= pb and pa <= pc:
        return a
    if pb <= pc:
        return b
    return c


def _row_to_rgb24(row: bytes, width: int, color_type: int, bit_depth: int, plte: bytes) -> bytes | None:
    out = bytearray(width * 3)
    if color_type == 2:
        out[:] = row[: width * 3]
    elif color_type == 6:
        for x in range(width):
            out[x * 3] = row[x * 4]
            out[x * 3 + 1] = row[x * 4 + 1]
            out[x * 3 + 2] = row[x * 4 + 2]
    elif color_type == 3:
        mask = (1 << bit_depth) - 1
        ppb = 8 // bit_depth
        n_entries = len(plte) // 3
        for x in range(width):
            byte_val = row[x // ppb]
            shift = 8 - bit_depth * ((x % ppb) + 1)
            idx = (byte_val >> shift) & mask
            if idx >= n_entries:
                return None
            out[x * 3] = plte[idx * 3]
            out[x * 3 + 1] = plte[idx * 3 + 1]
            out[x * 3 + 2] = plte[idx * 3 + 2]
    elif color_type == 0:
        for x in range(width):
            v = row[x]
            out[x * 3] = v
            out[x * 3 + 1] = v
            out[x * 3 + 2] = v
    elif color_type == 4:
        for x in range(width):
            v = row[x * 2]
            out[x * 3] = v
            out[x * 3 + 1] = v
            out[x * 3 + 2] = v
    return bytes(out)


def _decode_png_info(png_bytes: bytes) -> tuple[int, int, int, int, bytes, bytes, int, int] | None:
    if not png_bytes or len(png_bytes) < 33 or png_bytes[:8] != PNG_SIGNATURE:
        return None
    pos = 8
    total = len(png_bytes)
    width = 0
    height = 0
    bit_depth = 0
    color_type = -1
    plte = b""
    idat_parts: list[bytes] = []
    seen_ihdr = False
    seen_iend = False
    while pos + 8 <= total:
        length = struct.unpack(">I", png_bytes[pos : pos + 4])[0]
        ctype = png_bytes[pos + 4 : pos + 8]
        data_start = pos + 8
        data_end = data_start + length
        if data_end + 4 > total:
            return None
        cdata = png_bytes[data_start:data_end]
        pos = data_end + 4
        if ctype == b"IHDR":
            if length != 13 or seen_ihdr:
                return None
            width, height, bit_depth, color_type, comp, filt, interlace = struct.unpack(">IIBBBBB", cdata)
            if width <= 0 or height <= 0 or comp != 0 or filt != 0 or interlace != 0:
                return None
            seen_ihdr = True
        elif ctype == b"PLTE":
            if length == 0 or (length % 3) != 0:
                return None
            plte = cdata
        elif ctype == b"IDAT":
            idat_parts.append(cdata)
        elif ctype == b"IEND":
            seen_iend = True
            break
    if not seen_ihdr or not seen_iend or not idat_parts:
        return None
    channels_map = {0: 1, 2: 3, 3: 1, 4: 2, 6: 4}
    channels = channels_map.get(color_type)
    if channels is None:
        return None
    if color_type == 3:
        if bit_depth not in (1, 2, 4, 8) or not plte:
            return None
    elif bit_depth != 8:
        return None
    row_bytes = (width * channels * bit_depth + 7) // 8
    bpp = max(1, (channels * bit_depth + 7) // 8)
    try:
        raw = zlib.decompress(b"".join(idat_parts))
    except zlib.error:
        return None
    stride = row_bytes + 1
    if len(raw) < height * stride:
        return None
    return width, height, bit_depth, color_type, plte, raw, row_bytes, bpp


def _unfilter_png_row(src: bytes, prev: bytearray, cur: bytearray, ftype: int, row_bytes: int, bpp: int) -> bool:
    if ftype == 0:
        cur[:] = src
    elif ftype == 1:
        for i in range(row_bytes):
            left = cur[i - bpp] if i >= bpp else 0
            cur[i] = (src[i] + left) & 0xFF
    elif ftype == 2:
        for i in range(row_bytes):
            cur[i] = (src[i] + prev[i]) & 0xFF
    elif ftype == 3:
        for i in range(row_bytes):
            left = cur[i - bpp] if i >= bpp else 0
            cur[i] = (src[i] + ((left + prev[i]) >> 1)) & 0xFF
    elif ftype == 4:
        for i in range(row_bytes):
            left = cur[i - bpp] if i >= bpp else 0
            up = prev[i]
            up_left = prev[i - bpp] if i >= bpp else 0
            cur[i] = (src[i] + _paeth_predictor(left, up, up_left)) & 0xFF
    else:
        return False
    return True


def summarize_png_visible_display(png_bytes: bytes) -> dict | None:
    """Hash and count unique colors in visible non-footer rows (0..height-2) of a PNG."""
    info = _decode_png_info(png_bytes)
    if info is None:
        return None
    width, height, bit_depth, color_type, plte, raw, row_bytes, bpp = info
    if height < 2:
        return None
    stride = row_bytes + 1
    x0, x1 = (160, 1120) if width == 1280 else (0, width)
    prev = bytearray(row_bytes)
    cur = bytearray(row_bytes)
    h = hashlib.sha256()
    colors: set[bytes] = set()
    for y in range(height - 1):
        off = y * stride
        if not _unfilter_png_row(raw[off + 1 : off + stride], prev, cur, raw[off], row_bytes, bpp):
            return None
        rgb = _row_to_rgb24(cur, width, color_type, bit_depth, plte)
        if rgb is None:
            return None
        region = rgb[x0 * 3 : x1 * 3]
        h.update(region)
        if len(colors) < 64:
            for i in range(0, len(region), 3):
                colors.add(region[i : i + 3])
                if len(colors) >= 64:
                    break
        prev, cur = cur, prev
    return {
        "visible_sha256": h.hexdigest(),
        "unique_colors": len(colors),
        "width": width,
        "height": height,
    }


def extract_png_last_row_rgb24(png_bytes: bytes) -> tuple[bytes, int, int] | None:
    """Decode a non-interlaced PNG using stdlib only and return (last_row_rgb24, w, h)."""
    info = _decode_png_info(png_bytes)
    if info is None:
        return None
    width, height, bit_depth, color_type, plte, raw, row_bytes, bpp = info
    stride = row_bytes + 1
    prev = bytearray(row_bytes)
    cur = bytearray(row_bytes)
    for y in range(height):
        off = y * stride
        if not _unfilter_png_row(raw[off + 1 : off + stride], prev, cur, raw[off], row_bytes, bpp):
            return None
        prev, cur = cur, prev
    out = _row_to_rgb24(prev, width, color_type, bit_depth, plte)
    if out is None:
        return None
    return out, width, height


def _decode_dc_hybrid_footer_row(row_rgb: bytes, w: int, h: int) -> dict | None:
    if w != 1280 or h != 720 or len(row_rgb) < 40 * 3:
        return None
    words = []
    for k in range(20):
        p0 = (k * 2) * 3
        p1 = (k * 2 + 1) * 3
        w32 = (row_rgb[p0] << 24) | (row_rgb[p0 + 1] << 16) | (row_rgb[p1] << 8) | row_rgb[p1 + 2]
        words.append(w32)
    if words[0] != 0x44434859:
        return None
    out = {
        "magic": f"0x{words[0]:08x}",
        "status": words[1],
        "jit_ok": words[2],
        "irq_ok": words[3],
        "sq_ok": words[4],
        "err_code": words[5],
        "jit_ns": words[6],
        "irq_wake_ns": words[7],
        "sq_drain_ns": words[8],
        "ta_words": words[9],
        "ta_csum_got": f"0x{words[10]:08x}",
        "pres_frames": words[11],
        "game_frames": words[12],
        "game_score": words[13],
        "game_bricks": words[14],
        "vram_direct_ok": words[15],
    }
    if words[16] in (320, 640):
        out["disp_w"] = words[16]
        out["disp_h"] = words[17]
        out["live_loads"] = words[18]
        out["live_frames"] = words[19]
    return out


def decode_dc_hybrid_footer_png(png_bytes: bytes) -> dict | None:
    """Decode the lossless 20-word Dreamcast Hybrid footer from row 719 of a 1280x720 PNG."""
    res = extract_png_last_row_rgb24(png_bytes)
    if res is None:
        return None
    row_rgb, w, h = res
    return _decode_dc_hybrid_footer_row(row_rgb, w, h)


def decode_keyboard_keys(value: object) -> list[int]:
    """Decode DevInputStatus.keyboard_keys from Go's []uint8 JSON base64 wire format."""
    if value is None or value == "":
        return []
    if not isinstance(value, str):
        raise AssertionError(f"keyboard_keys must be a base64 string or omitted, got {type(value).__name__}: {value!r}")
    try:
        raw = base64.b64decode(value, validate=True)
    except ValueError as exc:
        raise AssertionError(f"invalid base64 keyboard_keys {value!r}: {exc}") from exc
    return list(raw)


def validate_contract5_diagnostics(diag_before: dict, diag_after: dict | None = None) -> dict:
    """Validate Contract 5 diagnostics fields and optional watchdog kick progression."""
    if not isinstance(diag_before, dict):
        raise AssertionError(f"diagnostics payload must be a JSON object: {diag_before!r}")

    http = diag_before.get("http") or {}
    if http.get("listening") is not True or int(http.get("total_conns", 0)) < 1:
        raise AssertionError(f"bad diagnostics http: {http}")

    storage = diag_before.get("storage") or {}
    if (
        int(storage.get("sectors", 0)) <= 0
        or int(storage.get("read_ops", 0)) <= 0
        or int(storage.get("read_errors", -1)) != 0
        or int(storage.get("write_errors", -1)) != 0
    ):
        raise AssertionError(f"bad diagnostics storage: {storage}")

    wdt_before = diag_before.get("watchdog") or {}
    if (
        wdt_before.get("started") is not True
        or wdt_before.get("running") is not True
        or wdt_before.get("stopped") is not False
        or int(wdt_before.get("period_ms", 0)) <= 0
        or int(wdt_before.get("kicks", -1)) < 0
        or int(wdt_before.get("check_failures", -1)) != 0
        or int(wdt_before.get("kick_failures", -1)) != 0
    ):
        raise AssertionError(f"bad diagnostics watchdog (before): {wdt_before}")

    inp = diag_before.get("input") or {}
    if not isinstance(inp.get("mode"), str) or not inp["mode"].strip():
        raise AssertionError(f"bad diagnostics input: {inp}")

    result = {
        "http": http,
        "storage": storage,
        "watchdog_before": wdt_before,
        "input": inp,
    }

    if diag_after is not None:
        if not isinstance(diag_after, dict):
            raise AssertionError(f"diagnostics-after payload must be a JSON object: {diag_after!r}")
        wdt_after = diag_after.get("watchdog") or {}
        if (
            wdt_after.get("running") is not True
            or wdt_after.get("stopped") is not False
            or int(wdt_after.get("check_failures", -1)) != 0
            or int(wdt_after.get("kick_failures", -1)) != 0
        ):
            raise AssertionError(f"bad diagnostics watchdog (after): {wdt_after}")
        if int(wdt_after.get("kicks", 0)) <= int(wdt_before.get("kicks", 0)):
            raise AssertionError(
                f"watchdog kicks did not advance: before={wdt_before.get('kicks')} after={wdt_after.get('kicks')}"
            )
        storage_after = diag_after.get("storage") or {}
        if int(storage_after.get("read_errors", -1)) != 0 or int(storage_after.get("write_errors", -1)) != 0:
            raise AssertionError(f"bad diagnostics storage (after): {storage_after}")
        result["watchdog_after"] = wdt_after
        result["storage_after"] = storage_after

    return result


def validate_contract5_uart_markers(uart_text: str) -> dict[str, bool]:
    """Check presence of all required Contract 5 UART boot markers."""
    return {name: bool(re.search(pat, uart_text)) for name, pat in CONTRACT5_UART_PATTERNS}


def assert_contract5_uart_markers(uart_text: str) -> dict[str, bool]:
    """Assert that every required Contract 5 UART boot marker is present."""
    markers = validate_contract5_uart_markers(uart_text)
    missing = [name for name, ok in markers.items() if not ok]
    if missing:
        raise AssertionError(f"missing Contract 5 UART markers: {', '.join(missing)}")
    return markers


def build_contract5_summary(checks: dict, uart_markers: dict[str, bool] | None = None) -> dict:
    """Evaluate all 8 ADR 0004 / Contract 5 OS surfaces from collected checks."""
    profiles = (checks.get("capabilities") or {}).get("programming_profiles") or []
    load = checks.get("load") or {}
    media = checks.get("media_unit") or {}
    frame = checks.get("display_frame") or {}
    dev_in = checks.get("dev_input") or {}
    data_p3 = checks.get("data_partition") or {}
    boot_os = checks.get("boot_os") or {}
    diag = checks.get("diagnostics") or {}
    wdt_b = diag.get("watchdog_before") or {}
    wdt_a = diag.get("watchdog_after") or {}
    http = diag.get("http") or {}
    storage = diag.get("storage") or {}

    def _uart_ok(*names: str) -> bool:
        if uart_markers is None:
            return True
        return all(uart_markers.get(n) is True for n in names)

    surfaces = {
        "load_bitstream": {
            "passed": bool(
                load.get("state") == "active"
                and load.get("core_id") == "fes.zx81"
                and media.get("inserted_state") == "ready"
                and media.get("ejected_state") == "empty"
                and _uart_ok("hps_context", "hps_io")
            ),
        },
        "map_granted_memory": {
            "passed": bool(
                "de25-hdmi-pr-shell-v1" in profiles
                and "de25-core-v2" in profiles
                and _uart_ok("pr_shell")
            ),
        },
        "scan_out_frame": {
            "passed": bool(
                frame.get("source") == "menu"
                and int(frame.get("width", 0)) > 0
                and int(frame.get("height", 0)) > 0
                and int(frame.get("sequence", 0)) >= 1
                and int(frame.get("png_bytes", 0)) >= len(PNG_SIGNATURE)
            ),
        },
        "read_input": {
            "passed": bool(
                dev_in.get("available") is True
                and dev_in.get("pressed_seen") is True
                and dev_in.get("reset_cleared") is True
                and bool((diag.get("input") or {}).get("mode"))
                and _uart_ok("shared_usb")
            ),
        },
        "mount_data": {
            "passed": bool(
                data_p3.get("available") is True
                and data_p3.get("partition_index") == 3
                and int(data_p3.get("current_bytes", 0)) > 0
                and int(data_p3.get("disk_bytes", 0)) > 0
                and int(storage.get("sectors", 0)) > 0
                and int(storage.get("read_ops", 0)) > 0
                and int(storage.get("read_errors", -1)) == 0
                and int(storage.get("write_errors", -1)) == 0
                and _uart_ok("fesdata3_mounted", "fesdata3_storage")
            ),
        },
        "select_boot_slot": {
            "passed": bool(boot_os.get("active") == "fesos" and boot_os.get("next") == ""),
        },
        "kick_watchdog": {
            "passed": bool(
                wdt_b.get("running") is True
                and wdt_a.get("running") is True
                and wdt_a.get("stopped") is False
                and int(wdt_a.get("kicks", 0)) > int(wdt_b.get("kicks", 0))
                and int(wdt_a.get("check_failures", -1)) == 0
                and int(wdt_a.get("kick_failures", -1)) == 0
                and _uart_ok("watchdog_armed")
            ),
        },
        "bring_up_network": {
            "passed": bool(
                http.get("listening") is True
                and int(http.get("total_conns", 0)) >= 1
                and _uart_ok("network_dhcp")
            ),
        },
    }
    summary = {
        "all_passed": all(entry["passed"] for entry in surfaces.values()),
        "surfaces": surfaces,
    }
    if uart_markers is not None:
        summary["uart_markers"] = dict(uart_markers)
    return summary


def parse_agent_base_url(uart_text: str) -> str | None:
    m = AGENT_ADDR_RE.search(uart_text)
    if not m:
        return None
    addr = m.group(1)
    return f"http://{addr}" if ":" in addr else f"http://{addr}:8182"


def _default_audio_recorder_cls():
    scripts_dir = str(REPO / "scripts")
    if scripts_dir not in sys.path:
        sys.path.insert(0, scripts_dir)
    from pcxt_game_audio_capture import AudioRecorder

    return AudioRecorder


def _default_network_audio_recorder_cls():
    scripts_dir = str(REPO / "scripts")
    if scripts_dir not in sys.path:
        sys.path.insert(0, scripts_dir)
    from de25_conformance import NetworkAudioRecorder

    return NetworkAudioRecorder


def _kit_has_live_hdmi_audio(profile: dict) -> bool:
    """True only if the kit is capture-capable, selected on the HDMI switch, and mapped in KIT_CAPTURE."""
    powerboat_dir = str(Path(__file__).resolve().parent)
    if powerboat_dir not in sys.path:
        sys.path.insert(0, powerboat_dir)
    import de25_pool

    scripts_dir = str(REPO / "scripts")
    if scripts_dir not in sys.path:
        sys.path.insert(0, scripts_dir)
    from pcxt_game_audio_capture import KIT_CAPTURE

    serial = profile["serial"]
    alias = profile.get("alias") or profile.get("kit", "")
    if alias not in KIT_CAPTURE:
        return False
    if not de25_pool._capture_capable_for(serial, alias, profile["kit_id"]):
        return False
    return de25_pool.hdmi_switch() == serial


def _channel_stats(chunk: list[int], rate: int, window: int) -> tuple[float, float | None]:
    mean = sum(chunk) / window
    centred = [x - mean for x in chunk]
    rms = (sum(x * x for x in centred) / window) ** 0.5
    crossings = sum(1 for a, b in zip(centred, centred[1:]) if (a < 0) != (b < 0))
    freq = crossings * rate / (2 * window) if rms >= 50 else None
    return rms, freq


def audio_windows(path: Path, window: int = 4800) -> list[tuple[float, float | None]]:
    """Return (rms, zero_crossing_hz_or_None) per 100 ms window of a 48 kHz stereo s16 WAV.

    Measures left and right channels independently and reports the louder channel so
    opposite-polarity stereo (R = -L) or single-channel audio never cancels out.
    """
    with wave.open(str(path), "rb") as f:
        if (f.getnchannels(), f.getsampwidth()) != (2, 2):
            raise ValueError("expected 16-bit stereo audio")
        rate = f.getframerate()
        raw = f.readframes(f.getnframes())
    samples = struct.unpack(f"<{len(raw) // 2}h", raw)
    left = list(samples[0::2])
    right = list(samples[1::2])
    n_frames = min(len(left), len(right))
    out: list[tuple[float, float | None]] = []
    for start in range(0, n_frames - window + 1, window):
        rms_l, freq_l = _channel_stats(left[start:start + window], rate, window)
        rms_r, freq_r = _channel_stats(right[start:start + window], rate, window)
        if rms_l >= rms_r:
            out.append((rms_l, freq_l))
        else:
            out.append((rms_r, freq_r))
    return out


def evaluate_hdmi_audio_wav(
    path: Path,
    *,
    min_rms: float,
    tone_hz: float | None = None,
    tolerance: float = 0.05,
    skip_first_windows: int = 1,
) -> tuple[bool, dict]:
    """Check that a captured HDMI WAV contains non-silent audio after window-0 startup click."""
    all_windows = audio_windows(path)
    windows = all_windows[skip_first_windows:]
    if not windows:
        return False, {"total_windows": 0, "skipped_windows": skip_first_windows, "reason": "no post-startup windows"}
    peak_rms = max(w[0] for w in windows)
    mean_rms = sum(w[0] for w in windows) / len(windows)
    loud = [w for w in windows if w[0] >= min_rms]
    info: dict = {
        "total_windows": len(windows),
        "skipped_windows": skip_first_windows,
        "peak_rms": round(peak_rms, 2),
        "mean_rms": round(mean_rms, 2),
        "loud_windows": len(loud),
        "min_rms": min_rms,
    }
    if tone_hz is None:
        return len(loud) >= 1, info
    best = run = 0
    for rms, freq in windows:
        if rms >= min_rms and freq is not None and abs(freq - tone_hz) <= tone_hz * tolerance:
            run += 1
            best = max(best, run)
        else:
            run = 0
    freqs = sorted(round(f, 2) for rms, f in windows if f is not None and rms >= min_rms)
    median_hz = freqs[len(freqs) // 2] if freqs else None
    info["tone_hz"] = tone_hz
    info["tolerance"] = tolerance
    info["held_windows"] = best
    info["median_loud_hz"] = median_hz
    return best >= 5, info


def evaluate_hdmi_silence_wav(
    path: Path,
    *,
    max_rms: float = 50.0,
    skip_first_windows: int = 1,
) -> tuple[bool, dict]:
    """Check that a captured HDMI WAV is silent after skipping the MS2109 startup-click window."""
    all_windows = audio_windows(path)
    windows = all_windows[skip_first_windows:]
    if not windows:
        return False, {"total_windows": 0, "skipped_windows": skip_first_windows, "reason": "no post-startup windows"}
    peak_rms = max(w[0] for w in windows)
    info = {
        "total_windows": len(windows),
        "skipped_windows": skip_first_windows,
        "peak_rms": round(peak_rms, 2),
        "max_rms": max_rms,
    }
    return peak_rms < max_rms, info


def build_verdict_payload(
    *,
    profile: dict,
    restore_verified: bool,
    mutated: bool,
    repo_root: Path,
    pr: str,
    head_sha: str,
    dirty: bool,
    images: dict[str, str],
    started_at: str,
    finished_at: str,
    passed: bool,
    harness_path: str,
    live_head: str = "",
    claim_token: str = "",
    score: dict | None = None,
) -> dict:
    is_notstarted = (not mutated) and isinstance(score, dict) and score.get("status") == "NOTSTARTED"
    payload: dict = {
        "kind": "de25_pool restore receipt",
        "restore_verified": bool(restore_verified),
        "kit_mutated": bool(mutated),
        "kit": profile["kit"],
        "serial": profile["serial"],
        "kit_id": profile["kit_id"],
        "at": finished_at,
        "repo": "fes-system/fes",
        "head": head_sha,
        "dirty": bool(dirty),
        "images": dict(images),
        "started_at": started_at,
        "finished_at": finished_at,
        "verdict": "NOTSTARTED" if is_notstarted else ("PASS" if passed else "FAIL"),
        "harness": harness_path,
    }
    if pr:
        payload["pr"] = int(pr) if pr.isdigit() else pr
        if not is_notstarted or live_head:
            payload["live_head"] = live_head
            payload["head_match"] = bool(live_head and live_head == head_sha)
    if claim_token:
        payload["claim_token"] = claim_token
    if score is not None:
        payload["score"] = score
    _ = repo_root
    return payload


def _paced_core_upload(body: bytes, timeout: float):
    # FesOS advertises a three-MSS receive window. A burst after a core
    # switch can leave the sender waiting for a window update. A 2 KiB
    # write spans two segments and still stalled on the 386 after PC XT.
    # Stay below one Ethernet MSS and allow the kit to drain each segment.
    chunk = 1200
    deadline = time.monotonic() + timeout
    for offset in range(0, len(body), chunk):
        if offset:
            time.sleep(0.004)
        if time.monotonic() >= deadline:
            raise TimeoutError("FesOS core upload timed out")
        yield body[offset:offset + chunk]


class Runner:
    def __init__(
        self,
        run_dir: Path,
        artifact: Path,
        fcore: Path,
        *,
        profile: dict | None = None,
        pr: str = "",
        kssh: str = DEFAULT_KSSH,
        host_bin: Path | None = None,
        restore_py: Path = DEFAULT_RESTORE_PY,
        rerecord_py: Path = DEFAULT_RERECORD_PY,
        audio_fcore: Path | None = None,
        core_pilot_fcore: Path | None = None,
        appcore_bench_fcore: Path | None = None,
        dreamcast_hybrid_fcore: Path | None = None,
        dreamcast_bios: Path | None = None,
        audio_min_rms: float = 500.0,
        audio_tone_hz: float | None = None,
        audio_tolerance: float = 0.05,
        audio_duration_s: float = 3.0,
        audio_mode: str = "auto",
        audio_recorder_cls=None,
        head_override: str = "",
        dirty_override: bool = False,
    ) -> None:
        if audio_mode not in ("auto", "hdmi", "network"):
            raise ValueError(f"invalid audio_mode {audio_mode!r}; expected auto, hdmi, or network")
        if head_override and not re.fullmatch(r"[0-9a-f]{40}", head_override):
            raise ValueError(f"invalid --head {head_override!r}; expected 40-char lowercase hex SHA")
        self.D = run_dir
        self.artifact = artifact
        self.fcore = fcore
        self.profile = dict(profile) if profile is not None else select_kit_profile()
        self.pr = pr
        self.kssh = kssh
        self.host_bin = host_bin or resolve_host_bin()
        self.restore_py = restore_py
        self.rerecord_py = rerecord_py
        self.audio_fcore = audio_fcore
        self.core_pilot_fcore = core_pilot_fcore
        self.appcore_bench_fcore = appcore_bench_fcore
        self.dreamcast_hybrid_fcore = dreamcast_hybrid_fcore
        self.dreamcast_bios = dreamcast_bios
        self.audio_min_rms = audio_min_rms
        self.audio_tone_hz = audio_tone_hz
        self.audio_tolerance = audio_tolerance
        self.audio_duration_s = audio_duration_s
        self.audio_mode = audio_mode
        self.audio_recorder_cls = audio_recorder_cls
        self.head_override = head_override
        self.dirty_override = bool(dirty_override)
        self.claim_token = os.environ.get("DE25_CLAIM_TOKEN", "").strip()

        for sub in ("logs", "kit", "private"):
            (self.D / sub).mkdir(parents=True, exist_ok=True)
        os.chmod(self.D / "private", 0o700)
        self.logf = open(self.D / "logs/runner.log", "a", buffering=1, encoding="utf-8")
        self.hostproc: subprocess.Popen | None = None
        self.cfg: str | None = None
        self.api: str | None = None
        self.uart: dict | None = None
        self.mutated = False
        self.restore_verified = False
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        self._lease_token = ""
        self._lease_stop: threading.Event | None = None
        self._lease_thread: threading.Thread | None = None

    def log(self, msg: str) -> None:
        line = f"{now_iso()} {msg}"
        print(line, flush=True)
        self.logf.write(line + "\n")

    def write_state(self, mutated: bool) -> None:
        self.mutated = bool(mutated)
        payload: dict = {"mutated": self.mutated, "at": now_iso(), "kit": self.profile["kit_id"]}
        if self.claim_token:
            payload["claim_token"] = self.claim_token
        (self.D / "state.json").write_text(json.dumps(payload) + "\n", encoding="utf-8")

    def write_verdict(
        self,
        restore_verified: bool,
        *,
        head_sha: str,
        dirty: bool,
        images: dict[str, str],
        started_at: str,
        finished_at: str,
        passed: bool,
        live_head: str = "",
        score: dict | None = None,
    ) -> None:
        payload = build_verdict_payload(
            profile=self.profile,
            restore_verified=restore_verified,
            mutated=self.mutated,
            repo_root=REPO,
            pr=self.pr,
            head_sha=head_sha,
            dirty=dirty,
            images=images,
            started_at=started_at,
            finished_at=finished_at,
            passed=passed,
            harness_path=str(Path(__file__).resolve()),
            live_head=live_head,
            claim_token=self.claim_token,
            score=score,
        )
        (self.D / "verdict.json").write_text(json.dumps(payload, indent=2) + "\n", encoding="utf-8")

    def _effective_audio_mode(self) -> str:
        if self.audio_mode in ("hdmi", "network"):
            return self.audio_mode
        if os.environ.get("DE25_VIDEO_MODE") == "network":
            return "network"
        if not _kit_has_live_hdmi_audio(self.profile):
            return "network"
        return "hdmi"

    def kssh_text(self, cmd: str, timeout: int = 60, tries: int = 3) -> str:
        last: Exception | None = None
        for i in range(tries):
            try:
                r = subprocess.run(
                    ["timeout", "-k", "5", str(timeout), self.kssh, self.profile["alias"], cmd],
                    capture_output=True,
                    timeout=timeout + 15,
                )
                if r.returncode == 0:
                    return r.stdout.decode(errors="replace")
                last = RuntimeError(f"rc={r.returncode} {r.stderr.decode(errors='replace')[:200]}")
            except subprocess.SubprocessError as exc:
                last = exc
            time.sleep(2 * (i + 1))
        assert last is not None
        raise last

    def kssh_bytes(self, cmd: str, timeout: int = 180) -> bytes:
        r = subprocess.run(
            ["timeout", "-k", "5", str(timeout), self.kssh, self.profile["alias"], cmd],
            capture_output=True,
            timeout=timeout + 15,
        )
        if r.returncode != 0:
            raise RuntimeError(f"kssh rc={r.returncode}: {r.stderr.decode(errors='replace')[:200]}")
        return r.stdout

    def kssh_put(self, path: str, data: bytes, timeout: int = 180) -> None:
        r = subprocess.run(
            ["timeout", "-k", "5", str(timeout), self.kssh, self.profile["alias"], "-i", f"cat > {shlex.quote(path)} && sync"],
            input=data,
            capture_output=True,
            timeout=timeout + 15,
        )
        if r.returncode != 0:
            raise RuntimeError(f"kssh put {path} rc={r.returncode}: {r.stderr.decode(errors='replace')[:200]}")

    def kit_sha(self, path: str) -> str:
        for i in range(4):
            out = self.kssh_text(f"sha256sum {shlex.quote(path)}", timeout=60, tries=2).split()
            if out and re.fullmatch(r"[0-9a-f]{64}", out[0]):
                return out[0]
            time.sleep(2 + i)
        raise RuntimeError(f"could not read sha256 of {path}")

    def linux_boot_id(self) -> str | None:
        try:
            b = self.kssh_text("cat /proc/sys/kernel/random/boot_id", timeout=12, tries=1).strip()
            return b if re.fullmatch(r"[0-9a-f-]{36}", b) else None
        except Exception:  # noqa: BLE001
            return None

    def start_host(self, tok: str) -> None:
        home = self.D / "private/home"
        cfg = home / ".config/fogcast/config.toml"
        cfg.parent.mkdir(parents=True, exist_ok=True)
        (home / ".local/share").mkdir(parents=True, exist_ok=True)
        cfg.write_text(
            'selected_target = "de25"\n'
            "request_timeout_seconds = 5\n"
            "upload_timeout_seconds = 60\n\n"
            "[[targets]]\n"
            'name = "de25"\n'
            "enabled = true\n"
            f'address = "http://{self.profile["linux_ip"]}:8182"\n'
            f'target_id = "{self.profile["target_id"]}"\n'
            f'agent = "{tok}"\n',
            encoding="utf-8",
        )
        cfg.chmod(0o600)
        self.cfg = str(cfg)
        self.api = f"http://127.0.0.1:{self.profile['host_port']}"
        env = dict(
            os.environ,
            HOME=str(home),
            XDG_CONFIG_HOME=str(home / ".config"),
            XDG_DATA_HOME=str(home / ".local/share"),
        )
        hostlog = open(self.D / "logs/private-host.log", "ab")
        self.hostproc = subprocess.Popen(
            [str(self.host_bin), "--config", self.cfg, "--listen", f"127.0.0.1:{self.profile['host_port']}", "--headless"],
            env=env,
            stdout=hostlog,
            stderr=subprocess.STDOUT,
        )
        for _ in range(60):
            if self.hostproc.poll() is not None:
                raise RuntimeError(f"private host exited rc={self.hostproc.returncode}")
            try:
                with self.opener.open(self.api + "/api/v1/health", timeout=5) as resp:
                    resp.read()
                    self.log(f"private host up pid={self.hostproc.pid}")
                    return
            except Exception:  # noqa: BLE001
                time.sleep(1)
        raise RuntimeError("private host not ready")

    def stop_host(self) -> None:
        if self.hostproc is not None:
            self.hostproc.terminate()
            try:
                self.hostproc.wait(10)
            except Exception:  # noqa: BLE001
                self.hostproc.kill()
            self.hostproc = None

    def host_health(self) -> dict:
        assert self.api is not None
        with self.opener.open(self.api + "/api/v1/health", timeout=15) as resp:
            return json.load(resp)

    def snapshot(self, name: str, tok: str, tries: int = 12) -> Path:
        out = self.D / "kit" / f"snapshot-{name}.json"
        agent_base = f"http://{self.profile['linux_ip']}:8182"
        last_err: Exception | None = None
        for _ in range(tries):
            try:
                native = self.kssh_text(
                    "printf 'boot_id='; cat /proc/sys/kernel/random/boot_id; printf '\\nkernel='; uname -r; "
                    "printf '\\nmac='; cat /sys/class/net/eth0/address; printf '\\nmounts\\n'; "
                    "awk '$2==\"/\" || $2==\"/media/fat\" || $2==\"/run/fogcast/fesdata3\"' /proc/mounts",
                    timeout=30,
                )
                health = self.host_health()
                conn = (health.get("target") or {}).get("connection") or {}
                mac = native.split("mac=", 1)[-1].splitlines()[0].strip()
                st_h, _, raw_h = self.http_req(agent_base, tok, "GET", "/v1/health", timeout=15.0)
                st_s, _, raw_s = self.http_req(agent_base, tok, "GET", "/v1/status", timeout=15.0)
                st_l, _, raw_l = self.http_req(agent_base, tok, "GET", "/v1/kit/lease", timeout=15.0)
                if st_h != 200 or st_s != 200 or st_l != 200:
                    raise RuntimeError(f"agent snapshot status h={st_h} s={st_s} l={st_l}")
                state = {
                    "kit": self.profile["kit_id"],
                    "serial": self.profile["serial"] if mac == self.profile["mac"] else "",
                    "target_id": conn.get("target_id"),
                    "boot_id": conn.get("boot_id"),
                    "host_health": health,
                    "agent_health": json.loads(raw_h),
                    "agent_status": json.loads(raw_s),
                    "lease": json.loads(raw_l),
                    "native_readonly": native,
                    "native_sha256": hashlib.sha256(native.encode()).hexdigest(),
                }
                if state["serial"] != self.profile["serial"] or state["target_id"] != self.profile["target_id"]:
                    raise RuntimeError(f"snapshot identity mismatch: {state}")
                out.write_text(json.dumps(state, indent=2) + "\n", encoding="utf-8")
                return out
            except Exception as exc:  # noqa: BLE001
                last_err = exc
                time.sleep(3)
        raise RuntimeError(f"snapshot {name} failed: {last_err!r}")

    def run_de25_restore(self, before: Path, after: Path, name: str) -> tuple[bool, str]:
        r = subprocess.run(
            [
                sys.executable,
                "-B",
                str(self.restore_py),
                "--baseline",
                str(self.profile["record"]),
                "--before",
                str(before),
                "--after",
                str(after),
            ],
            capture_output=True,
            text=True,
            timeout=120,
        )
        d = json.loads(r.stdout) if r.stdout.strip().startswith("{") else {}
        if self.claim_token and isinstance(d, dict):
            d["claim_token"] = self.claim_token
        (self.D / "kit" / f"{name}.json").write_text(json.dumps(d, indent=2) + "\n" if d else r.stdout, encoding="utf-8")
        checks = d.get("checks", {})
        npass = sum(1 for v in checks.values() if v)
        err = f" stderr={r.stderr.strip()[:200]!r}" if r.returncode != 0 and r.stderr.strip() else ""
        self.log(f"de25_restore {name}: rc={r.returncode} passed={d.get('passed')} {npass}/{len(checks)}{err}")
        return r.returncode == 0 and d.get("passed") is True, f"{npass}/{len(checks)}"

    def rerecord(self, before: Path, verification: Path, tag: str) -> dict:
        r = subprocess.run(
            [
                sys.executable,
                "-B",
                str(self.rerecord_py),
                "--baseline",
                str(self.profile["record"]),
                "--before",
                str(before),
                "--verification",
                str(verification),
                "--run-id",
                f"verify-fesos-2b-{tag}",
                "--evidence",
                str(self.D),
            ],
            capture_output=True,
            text=True,
            timeout=60,
        )
        (self.D / "kit" / f"boot-rerecord-{tag}.json").write_text(r.stdout + r.stderr, encoding="utf-8")
        self.log(f"de25_boot_rerecord {tag}: rc={r.returncode} {r.stdout.strip()[:200]}")
        return {"rc": r.returncode, "out": r.stdout.strip()[:400]}

    def uart_open(self) -> None:
        fd = os.open(self.profile["uart_dev"], os.O_RDWR | os.O_NOCTTY | os.O_NONBLOCK)
        attrs = termios.tcgetattr(fd)
        attrs[0] = attrs[1] = attrs[3] = 0
        attrs[2] = termios.CS8 | termios.CREAD | termios.CLOCAL
        attrs[4] = attrs[5] = termios.B115200
        termios.tcsetattr(fd, termios.TCSANOW, attrs)
        self.uart = {
            "fd": fd,
            "buf": bytearray(),
            "lock": threading.Lock(),
            "stop": threading.Event(),
            "log": open(self.D / "logs/uart.log", "ab", buffering=0),
        }
        t = threading.Thread(target=self._uart_reader, daemon=True)
        self.uart["thread"] = t
        t.start()

    def _uart_reader(self) -> None:
        u = self.uart
        assert u is not None
        while not u["stop"].is_set():
            ready, _, _ = select.select([u["fd"]], [], [], 0.2)
            if not ready:
                continue
            while True:
                try:
                    chunk = os.read(u["fd"], 65536)
                except BlockingIOError:
                    break
                if not chunk:
                    break
                with u["lock"]:
                    u["log"].write(chunk)
                    u["buf"].extend(chunk)

    def uart_close(self) -> None:
        if self.uart:
            self.uart["stop"].set()
            self.uart["thread"].join(5)
            os.close(self.uart["fd"])
            self.uart["log"].close()
            self.uart = None

    def ulen(self) -> int:
        assert self.uart is not None
        with self.uart["lock"]:
            return len(self.uart["buf"])

    def uart_text(self, start: int = 0) -> str:
        assert self.uart is not None
        with self.uart["lock"]:
            return bytes(self.uart["buf"][start:]).decode("latin1")

    def wait_for(self, pat: str, start: int, timeout: float):
        rx = re.compile(pat)
        deadline = time.time() + timeout
        while True:
            m = rx.search(self.uart_text(start))
            if m or time.time() >= deadline:
                return m
            time.sleep(0.25)

    def http_req(
        self,
        base_url: str,
        tok: str,
        method: str,
        path: str,
        body: bytes | None = None,
        headers: dict[str, str] | None = None,
        timeout: float = 30.0,
    ) -> tuple[int, dict[str, str], bytes]:
        hdrs = {"Authorization": f"Bearer {tok}"}
        if headers:
            hdrs.update(headers)
        for attempt in range(6):
            data = body
            if (
                method == "POST"
                and body
                and (
                    path == "/v1/development/core"
                    or (
                        path in (
                            "/v1/development/insert-media",
                            "/v1/development/live-media",
                            "/v1/development/media",
                        )
                        and len(body) > 16384
                    )
                )
            ):
                # The agent requires one length-delimited request and rejects
                # HTTP chunked transfer encoding. Pace large uploads below one
                # Ethernet MSS so FesOS's three-MSS receive window cannot stall.
                hdrs["Content-Length"] = str(len(body))
                data = _paced_core_upload(body, timeout)
            req = urllib.request.Request(base_url + path, data=data, headers=hdrs, method=method)
            try:
                with self.opener.open(req, timeout=timeout) as resp:
                    return resp.status, {k.lower(): v for k, v in resp.headers.items()}, resp.read()
            except urllib.error.HTTPError as exc:
                return exc.code, {k.lower(): v for k, v in exc.headers.items()}, exc.read()
            except urllib.error.URLError as exc:
                if isinstance(exc.reason, ConnectionRefusedError) and attempt < 5:
                    time.sleep(0.25)
                    continue
                raise

    def renew_lease(self, base_url: str, tok: str, lease_tok: str) -> int | None:
        try:
            rst, _, _ = self.http_req(
                base_url, tok, "POST", "/v1/kit/renew",
                body=None, headers={"X-FogCast-Kit-Lease": lease_tok}, timeout=10.0,
            )
            return rst
        except Exception:  # noqa: BLE001
            return None

    def claim_lease(self, base_url: str, tok: str, purpose: str) -> str:
        body = json.dumps({
            "request_id": secrets.token_hex(32),
            "owner": "verify-fesos-2b",
            "purpose": purpose,
        }).encode()
        st, _, raw = self.http_req(
            base_url, tok, "POST", "/v1/kit/claim",
            body=body, headers={"Content-Type": "application/json"}, timeout=15.0,
        )
        assert st == 200, f"POST /v1/kit/claim status={st} body={raw[:300]!r}"
        lease_tok = str(json.loads(raw).get("token", "") or "")
        assert lease_tok, "POST /v1/kit/claim returned no token"
        self.stop_lease_renewal()
        self._lease_token = lease_tok
        stop_ev = threading.Event()
        self._lease_stop = stop_ev

        def _renew_loop() -> None:
            delay = 15.0
            while not stop_ev.wait(delay):
                rst = self.renew_lease(base_url, tok, lease_tok)
                if rst == 200:
                    delay = 15.0
                    continue
                if rst in (401, 403, 404, 409):
                    return
                delay = 3.0

        th = threading.Thread(target=_renew_loop, daemon=True)
        self._lease_thread = th
        th.start()
        return lease_tok

    def stop_lease_renewal(self) -> None:
        if self._lease_stop is not None:
            self._lease_stop.set()
            self._lease_stop = None
        if self._lease_thread is not None:
            self._lease_thread.join(timeout=2.0)
            self._lease_thread = None

    def cleanup_return_to_linux(self, base_url: str, tok: str, owner: str = "verify-fesos-2b-cleanup") -> bool:
        """Stop any active core and request reboot back to Linux under a kit lease."""
        try:
            for attempt in range(2):
                cleanup_lease = self._lease_token or self.claim_lease(base_url, tok, owner)
                try:
                    self.http_req(
                        base_url,
                        tok,
                        "POST",
                        "/v1/stop",
                        body=None,
                        headers={"X-FogCast-Kit-Lease": cleanup_lease},
                        timeout=30.0,
                    )
                except Exception:  # noqa: BLE001
                    pass
                st_b, _, _ = self.http_req(
                    base_url,
                    tok,
                    "POST",
                    "/v1/boot/os",
                    body=json.dumps({"target": "linux", "persist": False, "reboot": True}).encode(),
                    headers={"Content-Type": "application/json", "X-FogCast-Kit-Lease": cleanup_lease},
                    timeout=15.0,
                )
                if st_b == 200:
                    return True
                if attempt == 0 and st_b in (401, 403, 409):
                    self.stop_lease_renewal()
                    self._lease_token = ""
                    continue
                return False
            return False
        except Exception:  # noqa: BLE001
            return False
        finally:
            self.stop_lease_renewal()
            self._lease_token = ""

    def exercise_fesos_http(
        self,
        base_url: str,
        tok: str,
        fcore_bytes: bytes,
        expected_pkg_id: str,
        *,
        audio_fcore_bytes: bytes | None = None,
        core_pilot_fcore_bytes: bytes | None = None,
        appcore_bench_fcore_bytes: bytes | None = None,
        dreamcast_hybrid_fcore_bytes: bytes | None = None,
        dreamcast_bios_bytes: bytes | None = None,
    ) -> dict:
        res: dict = {"base_url": base_url, "fcore_pkg_id": expected_pkg_id, "checks": {}}
        lease_tok = self.claim_lease(base_url, tok, "verify-fesos-2b")
        lease_hdr = {"X-FogCast-Kit-Lease": lease_tok}

        # 0. GET /v1/boot/os must show FesOS booted with one-shot next="" cleared.
        st_bo, _, raw_bo = self.http_req(base_url, tok, "GET", "/v1/boot/os")
        assert st_bo == 200, f"GET /v1/boot/os status={st_bo} body={raw_bo[:300]!r}"
        boot_os = json.loads(raw_bo)
        ok_bo, msg_bo = validate_boot_os_cleared(boot_os)
        assert ok_bo, f"GET /v1/boot/os invalid: {msg_bo} ({boot_os})"
        res["checks"]["boot_os"] = boot_os
        self.log(f"HTTP GET /v1/boot/os PASS active={boot_os.get('active')} next={boot_os.get('next')!r}")

        # 1. GET /v1/logs + GET /v1/diagnostics
        st, _, raw = self.http_req(base_url, tok, "GET", "/v1/logs?since=0&limit=65536&format=json")
        assert st == 200, f"GET /v1/logs json status={st} body={raw[:300]!r}"
        jlog = json.loads(raw)
        assert jlog["total_bytes"] > 0 and jlog["next_offset"] > 0, f"empty logs json: {jlog}"
        assert ("FES_NATIVE_AGENT_READY" in jlog["text"] or "FES_NATIVE_TENFOOT_BEGIN" in jlog["text"]), "missing boot marker in /v1/logs"
        prev_off = int(jlog["next_offset"])

        st, hdrs, raw_txt = self.http_req(base_url, tok, "GET", "/v1/logs?tail=512&format=text")
        assert st == 200, f"GET /v1/logs text status={st}"
        assert "text/plain" in hdrs.get("content-type", ""), f"unexpected content-type: {hdrs.get('content-type')}"
        assert len(raw_txt) > 0 and int(hdrs.get("x-fes-log-next-offset", "0")) > 0, "missing tail text or next offset header"

        st, _, raw_diag = self.http_req(base_url, tok, "GET", "/v1/diagnostics")
        assert st == 200, f"GET /v1/diagnostics status={st}"
        jdiag_before = json.loads(raw_diag)
        cl = jdiag_before.get("console_log") or {}
        assert cl.get("capacity_bytes") == 65536 and cl.get("total_bytes", 0) > 0, f"bad diagnostics console_log: {jdiag_before}"
        validate_contract5_diagnostics(jdiag_before)
        res["checks"]["logs"] = {
            "total_bytes": jlog["total_bytes"],
            "next_offset": prev_off,
            "dropped": jlog["dropped"],
            "tail_bytes": len(raw_txt),
            "diag_console_log": cl,
        }
        self.log(f"HTTP /v1/logs + /v1/diagnostics PASS total={jlog['total_bytes']} dropped={jlog['dropped']}")

        # 1b. GET /v1/storage/data-partition (Contract 5: mount_data)
        st_p3, _, raw_p3 = self.http_req(base_url, tok, "GET", "/v1/storage/data-partition")
        assert st_p3 == 200, f"GET /v1/storage/data-partition status={st_p3} body={raw_p3[:300]!r}"
        p3 = json.loads(raw_p3)
        assert (
            p3.get("available") is True
            and p3.get("partition_index") == 3
            and int(p3.get("current_bytes", 0)) > 0
            and int(p3.get("disk_bytes", 0)) > 0
        ), f"bad data-partition status: {p3}"
        res["checks"]["data_partition"] = p3
        self.log(
            f"HTTP GET /v1/storage/data-partition PASS idx={p3.get('partition_index')} "
            f"bytes={p3.get('current_bytes')}/{p3.get('disk_bytes')}"
        )

        # 2. GET /v1/capabilities
        st, _, raw_cap = self.http_req(base_url, tok, "GET", "/v1/capabilities")
        assert st == 200, f"GET /v1/capabilities status={st} body={raw_cap[:300]!r}"
        caps = json.loads(raw_cap)
        assert caps.get("platform") == "de25_nano", f"bad caps platform: {caps}"
        profiles = caps.get("programming_profiles", [])
        assert "de25-linux-computer-v1" in profiles, f"missing std profile: {caps}"
        assert "de25-hdmi-pr-shell-v1" in profiles, f"missing pr-shell profile: {caps}"
        assert "de25-core-v2" in profiles, f"missing core-v2 profile: {caps}"
        assert any(a.get("id") == "fes.computer" for a in caps.get("abis", [])), f"missing fes.computer abi: {caps}"
        res["checks"]["capabilities"] = {
            "platform": caps.get("platform"),
            "programming_profiles": profiles,
            "iface_count": len(caps.get("abis", [{}])[0].get("interfaces", [])),
        }
        self.log(f"HTTP /v1/capabilities PASS ifaces={res['checks']['capabilities']['iface_count']}")

        # 2a. Contract 5: scan_out_frame (MENU PNG capture while idle)
        st_fr, hdrs_fr, raw_fr = self.http_req(base_url, tok, "GET", "/v1/display/frame?source=auto&format=png", timeout=30.0)
        assert st_fr == 200, f"GET /v1/display/frame status={st_fr} body={raw_fr[:200]!r}"
        assert "image/png" in hdrs_fr.get("content-type", ""), f"unexpected frame content-type: {hdrs_fr.get('content-type')}"
        assert raw_fr[:8] == PNG_SIGNATURE, "display frame missing PNG signature"
        fr_source = hdrs_fr.get("x-fes-frame-source", "")
        fr_w = int(hdrs_fr.get("x-fes-frame-width", "0"))
        fr_h = int(hdrs_fr.get("x-fes-frame-height", "0"))
        fr_seq = int(hdrs_fr.get("x-fes-frame-sequence", "0"))
        assert fr_source == "menu" and fr_w > 0 and fr_h > 0 and fr_seq >= 1, (
            f"bad display frame headers: source={fr_source!r} {fr_w}x{fr_h} seq={fr_seq}"
        )
        res["checks"]["display_frame"] = {
            "source": fr_source,
            "width": fr_w,
            "height": fr_h,
            "sequence": fr_seq,
            "png_bytes": len(raw_fr),
        }
        self.log(f"HTTP GET /v1/display/frame PASS source={fr_source} {fr_w}x{fr_h} seq={fr_seq} bytes={len(raw_fr)}")

        # 2a-2. Contract 5: read_input (virtual keyboard press + reset round-trip using ScrollLock 0x47 / 71)
        st_in, _, raw_in = self.http_req(base_url, tok, "GET", "/v1/development/input")
        assert st_in == 200, f"GET /v1/development/input status={st_in} body={raw_in[:200]!r}"
        in_init = json.loads(raw_in)
        assert in_init.get("available") is True, f"development input unavailable: {in_init}"
        st_kp, _, raw_kp = self.http_req(
            base_url,
            tok,
            "POST",
            "/v1/development/input/keyboard",
            body=json.dumps({"action": "press", "usage": 71}).encode(),
            headers={**lease_hdr, "Content-Type": "application/json"},
        )
        assert st_kp == 200, f"POST /v1/development/input/keyboard status={st_kp} body={raw_kp[:200]!r}"
        in_kp = json.loads(raw_kp)
        pressed_keys = decode_keyboard_keys(in_kp.get("keyboard_keys"))
        pressed_seen = in_kp.get("available") is True and 71 in pressed_keys
        assert pressed_seen, f"pressed usage 71 not observed: {in_kp}"
        st_kr, _, raw_kr = self.http_req(
            base_url,
            tok,
            "POST",
            "/v1/development/input/reset",
            body=None,
            headers=lease_hdr,
        )
        assert st_kr == 200, f"POST /v1/development/input/reset status={st_kr} body={raw_kr[:200]!r}"
        in_kr = json.loads(raw_kr)
        reset_keys = decode_keyboard_keys(in_kr.get("keyboard_keys"))
        reset_cleared = (
            in_kr.get("available") is True
            and not reset_keys
            and int(in_kr.get("keyboard_modifiers", 0)) == 0
        )
        assert reset_cleared, f"input reset did not clear keyboard state: {in_kr}"
        res["checks"]["dev_input"] = {
            "available": True,
            "pressed_usage": 71,
            "pressed_seen": pressed_seen,
            "reset_cleared": reset_cleared,
        }
        self.log("HTTP /v1/development/input press/reset round-trip PASS")

        # 2b. POST /v1/session/cpu-hdmi validation & idle rejection
        st, _, _ = self.http_req(
            base_url,
            "wrong-token",
            "POST",
            "/v1/session/cpu-hdmi",
            body=b'{"action":"status"}',
            headers={"Content-Type": "application/json"},
        )
        assert st == 401, f"expected 401 unauth on cpu-hdmi, got {st}"
        st, _, raw_bad = self.http_req(
            base_url,
            tok,
            "POST",
            "/v1/session/cpu-hdmi",
            body=b'{"action":"bogus"}',
            headers={
                **lease_hdr,
                "Content-Type": "application/json",
                "X-FogCast-Package-ID": expected_pkg_id,
                "X-FogCast-Core-Generation": "1",
            },
        )
        assert st == 400, f"expected 400 bad action on cpu-hdmi, got {st} {raw_bad[:200]!r}"
        st, _, raw_idle = self.http_req(
            base_url,
            tok,
            "POST",
            "/v1/session/cpu-hdmi",
            body=b'{"action":"status"}',
            headers={
                **lease_hdr,
                "Content-Type": "application/json",
                "X-FogCast-Package-ID": expected_pkg_id,
                "X-FogCast-Core-Generation": "1",
            },
        )
        assert st == 409, f"expected 409 idle conflict on cpu-hdmi, got {st} {raw_idle[:200]!r}"
        res["checks"]["cpu_hdmi_idle"] = {"unauth": 401, "bad_req": 400, "idle_conflict": 409}
        self.log("HTTP /v1/session/cpu-hdmi auth/validation/idle PASS")

        # 3. POST /v1/development/core/inspect
        st, _, raw_insp = self.http_req(
            base_url,
            tok,
            "POST",
            "/v1/development/core/inspect",
            body=fcore_bytes,
            headers={"Content-Type": "application/octet-stream"},
            timeout=90.0,
        )
        assert st == 200, f"POST /v1/development/core/inspect status={st} body={raw_insp[:300]!r}"
        insp = json.loads(raw_insp)
        assert insp.get("compatible") is True, f"inspect incompatible: {insp}"
        assert insp.get("package_id") == expected_pkg_id, f"inspect pkg mismatch: {insp}"
        assert insp.get("descriptor", {}).get("core", {}).get("id") == "fes.zx81", f"unexpected core id: {insp}"
        res["checks"]["inspect"] = {
            "package_id": insp["package_id"],
            "core_id": insp["descriptor"]["core"]["id"],
            "compatible": insp["compatible"],
        }
        self.log(f"HTTP /v1/development/core/inspect PASS core={insp['descriptor']['core']['id']}")

        # 4. POST /v1/development/core
        st, _, raw_load = self.http_req(
            base_url,
            tok,
            "POST",
            "/v1/development/core",
            body=fcore_bytes,
            headers={**lease_hdr, "Content-Type": "application/octet-stream"},
            timeout=180.0,
        )
        assert st == 200, f"POST /v1/development/core status={st} body={raw_load[:400]!r}"
        load_st = json.loads(raw_load)
        cp_info = load_st.get("core_package") or {}
        assert load_st.get("state") == "active" and load_st.get("development") is True, f"bad load status: {load_st}"
        assert cp_info.get("package_id") == expected_pkg_id and cp_info.get("core_id") == "fes.zx81", f"bad core_package: {cp_info}"
        assert cp_info.get("persistence_mode") == "volatile" and int(cp_info.get("generation", 0)) >= 1, f"bad gen/persistence: {cp_info}"
        gen = int(cp_info["generation"])
        res["checks"]["load"] = {
            "state": load_st["state"],
            "development": load_st["development"],
            "generation": gen,
            "core_id": cp_info["core_id"],
            "persistence_mode": cp_info["persistence_mode"],
        }
        self.log(f"HTTP /v1/development/core PASS core={cp_info['core_id']} gen={gen}")

        # 4b. Verify non-capture core (fes.zx81) rejects /v1/session/cpu-hdmi with 409 Conflict
        st, _, raw_noncap = self.http_req(
            base_url,
            tok,
            "POST",
            "/v1/session/cpu-hdmi",
            body=b'{"action":"status"}',
            headers={
                **lease_hdr,
                "Content-Type": "application/json",
                "X-FogCast-Package-ID": expected_pkg_id,
                "X-FogCast-Core-Generation": str(gen),
            },
        )
        assert st == 409, f"expected 409 non-capture core on cpu-hdmi, got {st} {raw_noncap[:200]!r}"
        res["checks"]["cpu_hdmi_zx81_reject"] = 409
        self.log("HTTP /v1/session/cpu-hdmi non-capture rejection PASS")

        # 5. POST /v1/development/insert-media + POST /v1/development/eject-media
        bind_hdrs = {
            **lease_hdr,
            "X-FogCast-Package-ID": expected_pkg_id,
            "X-FogCast-Core-Generation": str(gen),
            "X-FogCast-Media-Unit": "0",
        }
        st, _, raw_ins = self.http_req(
            base_url,
            tok,
            "POST",
            "/v1/development/insert-media",
            body=b"\x00" * 64,
            headers={**bind_hdrs, "Content-Type": "application/octet-stream"},
            timeout=90.0,
        )
        assert st == 200, f"POST /v1/development/insert-media status={st} body={raw_ins[:300]!r}"
        ins_st = json.loads(raw_ins)
        u0_ins = [u for u in (ins_st.get("core_package") or {}).get("media_units", []) if u.get("unit") == 0]
        assert u0_ins and u0_ins[0].get("state") == "ready", f"insert-media did not become ready: {ins_st}"

        st, _, raw_ej = self.http_req(
            base_url,
            tok,
            "POST",
            "/v1/development/eject-media",
            body=None,
            headers=bind_hdrs,
            timeout=90.0,
        )
        assert st == 200, f"POST /v1/development/eject-media status={st} body={raw_ej[:300]!r}"
        ej_st = json.loads(raw_ej)
        u0_ej = [u for u in (ej_st.get("core_package") or {}).get("media_units", []) if u.get("unit") == 0]
        assert u0_ej and u0_ej[0].get("state") == "empty", f"eject-media did not become empty: {ej_st}"
        res["checks"]["media_unit"] = {"inserted_state": u0_ins[0]["state"], "ejected_state": u0_ej[0]["state"]}
        self.log("HTTP /v1/development/insert-media + eject-media PASS")

        # 6. POST /v1/stop + /v1/logs delta + POST /v1/development/reboot
        st, _, raw_stop = self.http_req(base_url, tok, "POST", "/v1/stop", body=None, headers=lease_hdr, timeout=90.0)
        assert st == 200, f"POST /v1/stop status={st} body={raw_stop[:300]!r}"
        stop_st = json.loads(raw_stop)
        assert stop_st.get("state") == "idle", f"POST /v1/stop did not return idle: {stop_st}"

        st, _, raw_delta = self.http_req(base_url, tok, "GET", f"/v1/logs?since={prev_off}&limit=65536&format=json")
        assert st == 200, f"GET /v1/logs delta status={st}"
        jdelta = json.loads(raw_delta)
        assert jdelta["next_offset"] >= prev_off and len(jdelta["text"]) > 0, f"expected new console log bytes after core load/stop: {jdelta}"
        res["checks"]["stop_and_delta_logs"] = {
            "stop_state": stop_st["state"],
            "delta_bytes": len(jdelta["text"]),
            "next_offset": jdelta["next_offset"],
        }
        self.log(f"HTTP /v1/stop + /v1/logs delta PASS delta_bytes={len(jdelta['text'])}")

        # 6b. Contract 5: second GET /v1/diagnostics proving active watchdog kick progression
        st_da, _, raw_da = self.http_req(base_url, tok, "GET", "/v1/diagnostics")
        assert st_da == 200, f"GET /v1/diagnostics (after) status={st_da}"
        jdiag_after = json.loads(raw_da)
        diag_summary = validate_contract5_diagnostics(jdiag_before, jdiag_after)
        res["checks"]["diagnostics"] = diag_summary
        res["contract5"] = build_contract5_summary(res["checks"])
        assert res["contract5"]["all_passed"] is True, f"Contract 5 HTTP checks failed: {res['contract5']}"
        self.log(
            f"HTTP Contract 5 PASS wdt_kicks={diag_summary['watchdog_before']['kicks']}->"
            f"{diag_summary['watchdog_after']['kicks']}"
        )

        if core_pilot_fcore_bytes is not None:
            self.renew_lease(base_url, tok, lease_tok)
            st_ci, _, raw_ci = self.http_req(
                base_url,
                tok,
                "POST",
                "/v1/development/core/inspect",
                body=core_pilot_fcore_bytes,
                headers={"Content-Type": "application/octet-stream"},
                timeout=90.0,
            )
            assert st_ci == 200, f"core-pilot inspect status={st_ci} body={raw_ci[:300]!r}"
            ci = json.loads(raw_ci)
            assert ci.get("compatible") is True, f"core-pilot inspect incompatible: {ci}"
            ci_desc = ci.get("descriptor") or {}
            assert ci_desc.get("format") == 6, f"core-pilot bad format: {ci_desc}"
            assert ci_desc.get("abi") == {"id": "fes.core", "major": 2, "minor": 0}, f"core-pilot bad abi: {ci_desc}"
            assert (ci_desc.get("core") or {}).get("id") == "fes.core-pilot", f"core-pilot bad core id: {ci_desc}"
            ci_slots = (ci_desc.get("media") or {}).get("slots") or []
            assert (
                len(ci_slots) == 2
                and ci_slots[0].get("transport") == "rom-load"
                and ci_slots[0].get("target_index") == 0
                and ci_slots[1].get("transport") == "removable"
                and ci_slots[1].get("target_index") == 1
            ), f"core-pilot bad media slots: {ci_slots}"
            cp_pkg_id = str(ci.get("package_id") or "")
            assert re.fullmatch(r"[0-9a-f]{64}", cp_pkg_id), f"core-pilot bad package_id: {cp_pkg_id!r}"

            st_cl, _, raw_cl = self.http_req(
                base_url,
                tok,
                "POST",
                "/v1/development/core",
                body=core_pilot_fcore_bytes,
                headers={**lease_hdr, "Content-Type": "application/octet-stream"},
                timeout=180.0,
            )
            assert st_cl == 200, f"core-pilot load status={st_cl} body={raw_cl[:400]!r}"
            cl_st = json.loads(raw_cl)
            cl_info = cl_st.get("core_package") or {}
            assert cl_st.get("state") == "active" and cl_st.get("development") is True, f"core-pilot bad load status: {cl_st}"
            assert cl_info.get("package_id") == cp_pkg_id and cl_info.get("core_id") == "fes.core-pilot", f"core-pilot bad core_package: {cl_info}"
            cp_gen = int(cl_info.get("generation", 0))
            assert cp_gen >= 1, f"core-pilot bad generation: {cl_info}"

            cp_u0_hdrs = {
                **lease_hdr,
                "X-FogCast-Package-ID": cp_pkg_id,
                "X-FogCast-Core-Generation": str(cp_gen),
                "X-FogCast-Media-Unit": "0",
            }
            st_u0_ins, _, raw_u0_ins = self.http_req(
                base_url,
                tok,
                "POST",
                "/v1/development/insert-media",
                body=b"\x55" * 256,
                headers={**cp_u0_hdrs, "Content-Type": "application/octet-stream"},
                timeout=60.0,
            )
            assert st_u0_ins >= 400, f"expected unit 0 rom-load live insert rejection, got {st_u0_ins} {raw_u0_ins[:300]!r}"
            st_s0, _, raw_s0 = self.http_req(base_url, tok, "GET", "/v1/status")
            assert st_s0 == 200 and json.loads(raw_s0).get("state") == "active", f"session did not stay active after u0 insert reject: {st_s0} {raw_s0[:200]!r}"

            st_u0_ej, _, raw_u0_ej = self.http_req(
                base_url,
                tok,
                "POST",
                "/v1/development/eject-media",
                body=None,
                headers=cp_u0_hdrs,
                timeout=60.0,
            )
            assert st_u0_ej >= 400, f"expected unit 0 rom-load live eject rejection, got {st_u0_ej} {raw_u0_ej[:300]!r}"
            st_s1, _, raw_s1 = self.http_req(base_url, tok, "GET", "/v1/status")
            assert st_s1 == 200 and json.loads(raw_s1).get("state") == "active", f"session did not stay active after u0 eject reject: {st_s1} {raw_s1[:200]!r}"

            cp_u1_hdrs = {
                **lease_hdr,
                "X-FogCast-Package-ID": cp_pkg_id,
                "X-FogCast-Core-Generation": str(cp_gen),
                "X-FogCast-Media-Unit": "1",
            }
            st_u1_a, _, raw_u1_a = self.http_req(
                base_url,
                tok,
                "POST",
                "/v1/development/insert-media",
                body=b"\x11" * 512,
                headers={**cp_u1_hdrs, "Content-Type": "application/octet-stream"},
                timeout=60.0,
            )
            assert st_u1_a == 200, f"core-pilot u1 insert-a status={st_u1_a} body={raw_u1_a[:300]!r}"
            u1_a = [u for u in (json.loads(raw_u1_a).get("core_package") or {}).get("media_units", []) if u.get("unit") == 1]
            assert u1_a and u1_a[0].get("state") == "ready", f"core-pilot u1 insert-a not ready: {raw_u1_a[:300]!r}"

            st_u1_b, _, raw_u1_b = self.http_req(
                base_url,
                tok,
                "POST",
                "/v1/development/insert-media",
                body=b"\x22" * 768,
                headers={**cp_u1_hdrs, "Content-Type": "application/octet-stream"},
                timeout=60.0,
            )
            assert st_u1_b == 200, f"core-pilot u1 swap-b status={st_u1_b} body={raw_u1_b[:300]!r}"
            u1_b = [u for u in (json.loads(raw_u1_b).get("core_package") or {}).get("media_units", []) if u.get("unit") == 1]
            assert u1_b and u1_b[0].get("state") == "ready", f"core-pilot u1 swap-b not ready: {raw_u1_b[:300]!r}"

            st_u1_ej, _, raw_u1_ej = self.http_req(
                base_url,
                tok,
                "POST",
                "/v1/development/eject-media",
                body=None,
                headers=cp_u1_hdrs,
                timeout=60.0,
            )
            assert st_u1_ej == 200, f"core-pilot u1 eject status={st_u1_ej} body={raw_u1_ej[:300]!r}"
            u1_ej = [u for u in (json.loads(raw_u1_ej).get("core_package") or {}).get("media_units", []) if u.get("unit") == 1]
            assert u1_ej and u1_ej[0].get("state") == "empty", f"core-pilot u1 eject not empty: {raw_u1_ej[:300]!r}"

            st_cs, _, raw_cs = self.http_req(base_url, tok, "POST", "/v1/stop", body=None, headers=lease_hdr, timeout=90.0)
            assert st_cs == 200 and json.loads(raw_cs).get("state") == "idle", f"core-pilot stop failed: {st_cs} {raw_cs[:300]!r}"
            self.renew_lease(base_url, tok, lease_tok)
            res["checks"]["core_pilot"] = {
                "package_id": cp_pkg_id,
                "core_id": "fes.core-pilot",
                "format": 6,
                "generation": cp_gen,
                "unit0_live_insert_status": st_u0_ins,
                "unit0_live_eject_status": st_u0_ej,
                "unit1_insert_state": u1_a[0]["state"],
                "unit1_swap_state": u1_b[0]["state"],
                "unit1_eject_state": u1_ej[0]["state"],
                "stop_state": "idle",
            }
            self.log(f"HTTP core-pilot Format 6 check PASS pkg={cp_pkg_id[:12]} u0_reject=({st_u0_ins},{st_u0_ej})")

        if appcore_bench_fcore_bytes is not None:
            self.renew_lease(base_url, tok, lease_tok)
            st_bi, _, raw_bi = self.http_req(
                base_url,
                tok,
                "POST",
                "/v1/development/core/inspect",
                body=appcore_bench_fcore_bytes,
                headers={"Content-Type": "application/octet-stream"},
                timeout=90.0,
            )
            assert st_bi == 200, f"appcore-bench inspect status={st_bi} body={raw_bi[:300]!r}"
            bi = json.loads(raw_bi)
            assert bi.get("compatible") is True, f"appcore-bench inspect incompatible: {bi}"
            bi_desc = bi.get("descriptor") or {}
            assert bi_desc.get("format") == 6, f"appcore-bench bad format: {bi_desc}"
            assert (bi_desc.get("core") or {}).get("id") == "fes.appcore-bench", f"appcore-bench bad core id: {bi_desc}"
            ab_pkg_id = str(bi.get("package_id") or "")
            assert re.fullmatch(r"[0-9a-f]{64}", ab_pkg_id), f"appcore-bench bad package_id: {ab_pkg_id!r}"

            st_bl, _, raw_bl = self.http_req(
                base_url,
                tok,
                "POST",
                "/v1/development/core",
                body=appcore_bench_fcore_bytes,
                headers={**lease_hdr, "Content-Type": "application/octet-stream"},
                timeout=180.0,
            )
            assert st_bl == 200, f"appcore-bench load status={st_bl} body={raw_bl[:400]!r}"
            bl_st = json.loads(raw_bl)
            bl_info = bl_st.get("core_package") or {}
            assert bl_st.get("state") == "active" and bl_st.get("development") is True, f"appcore-bench bad load status: {bl_st}"
            assert bl_info.get("package_id") == ab_pkg_id and bl_info.get("core_id") == "fes.appcore-bench", f"appcore-bench bad core_package: {bl_info}"

            def _decode_bench_footer(rgb: bytes, w: int, h: int) -> dict | None:
                if w != 1280 or h != 720 or len(rgb) != w * h * 3:
                    return None
                row = 719 * w * 3
                words = []
                for k in range(12):
                    p0 = row + (k * 2) * 3
                    p1 = row + (k * 2 + 1) * 3
                    w32 = (rgb[p0] << 24) | (rgb[p0 + 1] << 16) | (rgb[p1] << 8) | rgb[p1 + 2]
                    words.append(w32)
                if words[0] != 0x41424348:
                    return None
                return {
                    "magic": f"0x{words[0]:08x}",
                    "status": words[1],
                    "rounds_done": words[2],
                    "coh_xor_ok": words[3],
                    "jit_ok": words[4],
                    "eff0_steps": words[5],
                    "min_ns": words[6],
                    "p50_ns": words[7],
                    "p99_ns": words[8],
                    "max_ns": words[9],
                    "pres_frames": words[10],
                    "err_code": f"0x{words[11]:x}",
                }

            deadline = time.time() + 15.0
            metrics = None
            last_status = 0
            last_hdrs = {}
            last_body = b""
            while time.time() < deadline:
                st_bf, hdrs_bf, raw_bf = self.http_req(
                    base_url,
                    tok,
                    "GET",
                    "/v1/display/frame?source=display&format=raw",
                    timeout=10.0,
                )
                last_status = st_bf
                last_hdrs = hdrs_bf
                last_body = raw_bf[:200]
                if st_bf == 200:
                    bw = int(hdrs_bf.get("x-fes-frame-width", "0"))
                    bh = int(hdrs_bf.get("x-fes-frame-height", "0"))
                    decoded = _decode_bench_footer(raw_bf, bw, bh)
                    if decoded is not None:
                        metrics = decoded
                        if decoded["status"] in (2, 3):
                            break
                time.sleep(0.25)

            st_bp, _, raw_bp = self.http_req(
                base_url,
                tok,
                "GET",
                "/v1/display/frame?source=display&format=png",
                timeout=15.0,
            )
            if st_bp == 200 and raw_bp[:8] == PNG_SIGNATURE:
                (self.D / "appcore-bench-fesos.png").write_bytes(raw_bp)

            st_bs, _, raw_bs = self.http_req(base_url, tok, "POST", "/v1/stop", body=None, headers=lease_hdr, timeout=90.0)
            assert st_bs == 200 and json.loads(raw_bs).get("state") == "idle", f"appcore-bench stop failed: {st_bs} {raw_bs[:300]!r}"
            self.renew_lease(base_url, tok, lease_tok)

            assert metrics is not None, (
                f"appcore-bench footer never observed "
                f"(last_status={last_status} last_hdrs={last_hdrs} last_body={last_body!r})"
            )
            assert metrics["status"] == 2, f"appcore-bench status={metrics['status']} metrics={metrics}"
            assert metrics["rounds_done"] == 1024 and metrics["coh_xor_ok"] == 1024, f"appcore-bench rounds/xor mismatch: {metrics}"
            assert metrics["jit_ok"] == 1, f"appcore-bench jit check failed: {metrics}"
            assert metrics["eff0_steps"] > 0, f"appcore-bench eff0_steps == 0: {metrics}"
            res["checks"]["appcore_bench"] = {
                "package_id": ab_pkg_id,
                "core_id": "fes.appcore-bench",
                "format": 6,
                "metrics": metrics,
                "stop_state": "idle",
            }
            self.log(
                f"HTTP appcore-bench PASS pkg={ab_pkg_id[:12]} rounds={metrics['rounds_done']} "
                f"xor={metrics['coh_xor_ok']} jit={metrics['jit_ok']} eff0={metrics['eff0_steps']} "
                f"min_ns={metrics['min_ns']} p50_ns={metrics['p50_ns']} p99_ns={metrics['p99_ns']} max_ns={metrics['max_ns']}"
            )

        if dreamcast_hybrid_fcore_bytes is not None:
            self.renew_lease(base_url, tok, lease_tok)
            st_di, _, raw_di = self.http_req(
                base_url,
                tok,
                "POST",
                "/v1/development/core/inspect",
                body=dreamcast_hybrid_fcore_bytes,
                headers={"Content-Type": "application/octet-stream"},
                timeout=90.0,
            )
            assert st_di == 200, f"dreamcast-hybrid inspect status={st_di} body={raw_di[:300]!r}"
            di = json.loads(raw_di)
            assert di.get("compatible") is True, f"dreamcast-hybrid inspect incompatible: {di}"
            di_desc = di.get("descriptor") or {}
            assert di_desc.get("format") == 6, f"dreamcast-hybrid bad format: {di_desc}"
            assert (di_desc.get("core") or {}).get("id") == "fes.dreamcast-hybrid", f"dreamcast-hybrid bad core id: {di_desc}"
            dh_pkg_id = str(di.get("package_id") or "")
            assert re.fullmatch(r"[0-9a-f]{64}", dh_pkg_id), f"dreamcast-hybrid bad package_id: {dh_pkg_id!r}"

            st_dl, _, raw_dl = self.http_req(
                base_url,
                tok,
                "POST",
                "/v1/development/core",
                body=dreamcast_hybrid_fcore_bytes,
                headers={**lease_hdr, "Content-Type": "application/octet-stream"},
                timeout=180.0,
            )
            assert st_dl == 200, f"dreamcast-hybrid load status={st_dl} body={raw_dl[:400]!r}"
            dl_st = json.loads(raw_dl)
            dl_info = dl_st.get("core_package") or {}
            assert dl_st.get("state") == "active" and dl_st.get("development") is True, f"dreamcast-hybrid bad load status: {dl_st}"
            assert dl_info.get("package_id") == dh_pkg_id and dl_info.get("core_id") == "fes.dreamcast-hybrid", f"dreamcast-hybrid bad core_package: {dl_info}"
            time.sleep(1.5)

            def _decode_dc_hybrid_footer(rgb: bytes, w: int, h: int) -> dict | None:
                if w != 1280 or h != 720 or len(rgb) != w * h * 3:
                    return None
                row = 719 * w * 3
                words = []
                for k in range(20):
                    p0 = row + (k * 2) * 3
                    p1 = row + (k * 2 + 1) * 3
                    w32 = (rgb[p0] << 24) | (rgb[p0 + 1] << 16) | (rgb[p1] << 8) | rgb[p1 + 2]
                    words.append(w32)
                if words[0] != 0x44434859:
                    return None
                out = {
                    "magic": f"0x{words[0]:08x}",
                    "status": words[1],
                    "jit_ok": words[2],
                    "irq_ok": words[3],
                    "sq_ok": words[4],
                    "err_code": words[5],
                    "jit_ns": words[6],
                    "irq_wake_ns": words[7],
                    "sq_drain_ns": words[8],
                    "ta_words": words[9],
                    "ta_csum_got": f"0x{words[10]:08x}",
                    "pres_frames": words[11],
                    "game_frames": words[12],
                    "game_score": words[13],
                    "game_bricks": words[14],
                    "vram_direct_ok": words[15],
                }
                if words[16] in (320, 640):
                    out["disp_w"] = words[16]
                    out["disp_h"] = words[17]
                    out["live_loads"] = words[18]
                    out["live_frames"] = words[19]
                return out

            deadline = time.time() + 30.0
            metrics = None
            png1 = b""
            last_status = 0
            last_hdrs = {}
            last_body = b""
            while time.time() < deadline:
                try:
                    st_df, hdrs_df, raw_df = self.http_req(
                        base_url,
                        tok,
                        "GET",
                        "/v1/display/frame?source=display&format=png",
                        timeout=6.0,
                    )
                except (http.client.IncompleteRead, TimeoutError, OSError, urllib.error.URLError) as exc:
                    last_body = repr(exc).encode()[:200]
                    time.sleep(0.75)
                    continue
                last_status = st_df
                last_hdrs = hdrs_df
                last_body = raw_df[:200]
                if st_df == 200 and raw_df[:8] == PNG_SIGNATURE:
                    decoded = decode_dc_hybrid_footer_png(raw_df)
                    if decoded is not None:
                        metrics = decoded
                        png1 = raw_df
                        (self.D / "dreamcast-hybrid-fesos.png").write_bytes(png1)
                        if decoded["status"] == 3:
                            break
                        if decoded["status"] == 2 and (decoded["game_frames"] >= 5 or time.time() > deadline - 10.0):
                            break
                time.sleep(0.75)

            # Capture a second live gameplay frame after ~1.5s + Right arrow press (HID 0x4F).
            metrics2 = metrics
            png2 = b""
            if metrics is not None and metrics.get("game_frames", 0) > 0:
                try:
                    self.http_req(
                        base_url, tok, "POST", "/v1/development/input",
                        body=json.dumps({"action": "press", "usage": 0x4F}).encode(),
                        headers={"Content-Type": "application/json", **lease_hdr}, timeout=10.0,
                    )
                except Exception:
                    pass
                time.sleep(1.5)
                try:
                    self.http_req(
                        base_url, tok, "POST", "/v1/development/input",
                        body=json.dumps({"action": "reset"}).encode(),
                        headers={"Content-Type": "application/json", **lease_hdr}, timeout=10.0,
                    )
                except Exception:
                    pass
                time.sleep(0.15)
                for _ in range(5):
                    try:
                        st_d2, _hdrs_d2, raw_d2 = self.http_req(
                            base_url, tok, "GET", "/v1/display/frame?source=display&format=png", timeout=6.0,
                        )
                    except (http.client.IncompleteRead, TimeoutError, OSError, urllib.error.URLError):
                        time.sleep(0.5)
                        continue
                    if st_d2 == 200 and raw_d2[:8] == PNG_SIGNATURE:
                        png2 = raw_d2
                        (self.D / "dreamcast-hybrid-fesos-f2.png").write_bytes(png2)
                        dec2 = decode_dc_hybrid_footer_png(raw_d2)
                        if dec2 is not None:
                            metrics2 = dec2
                        break
                    time.sleep(0.5)

            # Milestone 7+9 / BIOS boot: if removable unit 0 is advertised, optionally
            # hot-load a 2 MiB Dreamcast BIOS (dc_boot.bin) through swirl -> System Menu,
            # then hot-load the standalone 640x480 textured+translucent EM_SH KOS demo ELF,
            # verify animation + input, and eject back to 320x240 Holly Breakout before stopping.
            kos_result = None
            bios_result = None
            media_units = dl_st.get("media_units") or dl_st.get("mediaUnits") or dl_info.get("media_units") or []
            has_unit0 = any(
                isinstance(u, dict) and int(u.get("unit", -1)) == 0
                for u in media_units
            )
            dl_gen = int(dl_info.get("generation", 0))
            if has_unit0 and dl_gen >= 1 and metrics is not None and metrics.get("status") == 2:
                media_hdrs = {
                    **lease_hdr,
                    "X-FogCast-Package-ID": dh_pkg_id,
                    "X-FogCast-Core-Generation": str(dl_gen),
                    "X-FogCast-Media-Unit": "0",
                }
                expected_kos_loads = 1
                if dreamcast_bios_bytes is not None:
                    assert len(dreamcast_bios_bytes) == 2 * 1024 * 1024, (
                        f"dreamcast-bios must be 2 MiB, got {len(dreamcast_bios_bytes)} bytes"
                    )
                    st_bins, _, raw_bins = self.http_req(
                        base_url,
                        tok,
                        "POST",
                        "/v1/development/insert-media",
                        body=dreamcast_bios_bytes,
                        headers={**media_hdrs, "Content-Type": "application/octet-stream"},
                        timeout=180.0,
                    )
                    assert st_bins == 200, f"dreamcast-bios insert-media failed: {st_bins} {raw_bins[:300]!r}"
                    time.sleep(1.5)

                    bios_deadline = time.time() + 90.0
                    bios_m1 = None
                    bios_vis1 = None
                    bios_png1 = b""
                    while time.time() < bios_deadline:
                        try:
                            st_bd, _hdrs_bd, raw_bd = self.http_req(
                                base_url, tok, "GET", "/v1/display/frame?source=display&format=png", timeout=6.0,
                            )
                        except (http.client.IncompleteRead, TimeoutError, OSError, urllib.error.URLError):
                            time.sleep(0.75)
                            continue
                        if st_bd == 200 and raw_bd[:8] == PNG_SIGNATURE:
                            dec_b = decode_dc_hybrid_footer_png(raw_bd)
                            if (
                                dec_b is not None
                                and dec_b.get("disp_w") == 640
                                and dec_b.get("disp_h") == 480
                                and dec_b.get("live_loads", 0) >= 1
                                and dec_b.get("live_frames", 0) >= 18
                            ):
                                vis_b = summarize_png_visible_display(raw_bd)
                                if vis_b is not None and vis_b["unique_colors"] >= 4:
                                    bios_m1 = dec_b
                                    bios_vis1 = vis_b
                                    bios_png1 = raw_bd
                                    (self.D / "dreamcast-hybrid-bios-swirl.png").write_bytes(bios_png1)
                                    break
                        time.sleep(0.75)

                    bios_m2 = None
                    bios_vis2 = None
                    bios_png2 = b""
                    if bios_m1 is not None and bios_vis1 is not None:
                        time.sleep(16.0)
                        menu_deadline = time.time() + 45.0
                        while time.time() < menu_deadline:
                            try:
                                st_bd2, _hdrs_bd2, raw_bd2 = self.http_req(
                                    base_url, tok, "GET", "/v1/display/frame?source=display&format=png", timeout=6.0,
                                )
                            except (http.client.IncompleteRead, TimeoutError, OSError, urllib.error.URLError):
                                time.sleep(0.75)
                                continue
                            if st_bd2 == 200 and raw_bd2[:8] == PNG_SIGNATURE:
                                dec_b2 = decode_dc_hybrid_footer_png(raw_bd2)
                                if dec_b2 is not None and dec_b2.get("live_frames", 0) > bios_m1.get("live_frames", 0):
                                    vis_b2 = summarize_png_visible_display(raw_bd2)
                                    if (
                                        vis_b2 is not None
                                        and vis_b2["unique_colors"] >= 4
                                        and vis_b2["visible_sha256"] != bios_vis1["visible_sha256"]
                                    ):
                                        bios_m2 = dec_b2
                                        bios_vis2 = vis_b2
                                        bios_png2 = raw_bd2
                                        (self.D / "dreamcast-hybrid-bios-menu.png").write_bytes(bios_png2)
                                        break
                            time.sleep(0.75)

                    assert bios_m1 is not None and bios_vis1 is not None, (
                        "dreamcast-hybrid BIOS visible 640x480 swirl frame never observed"
                    )
                    assert bios_m2 is not None and bios_vis2 is not None and bios_m2.get("live_frames", 0) > bios_m1.get("live_frames", 0), (
                        f"dreamcast-hybrid BIOS did not visibly advance past swirl: m1={bios_m1} m2={bios_m2}"
                    )
                    assert bios_vis1["visible_sha256"] != bios_vis2["visible_sha256"], (
                        "dreamcast-hybrid BIOS visible display rows 0..718 did not change between swirl and menu"
                    )
                    expected_kos_loads = int(bios_m2["live_loads"]) + 1
                    bios_result = {
                        "bios_bytes": len(dreamcast_bios_bytes),
                        "bios_sha256": sha_bytes(dreamcast_bios_bytes),
                        "disp_w": bios_m2["disp_w"],
                        "disp_h": bios_m2["disp_h"],
                        "live_loads": bios_m2["live_loads"],
                        "live_frames_swirl": bios_m1["live_frames"],
                        "live_frames_menu": bios_m2["live_frames"],
                        "visible_sha256_swirl": bios_vis1["visible_sha256"],
                        "visible_sha256_menu": bios_vis2["visible_sha256"],
                        "unique_colors_swirl": bios_vis1["unique_colors"],
                        "unique_colors_menu": bios_vis2["unique_colors"],
                    }

                gen_script = (
                    Path(__file__).resolve().parents[2]
                    / "sources/misteross/boards/de25nano/dreamcast_hybrid/cpu/gen_dc_kos_demo_elf.py"
                )
                kos_elf = self.D / "dc_kos_demo.elf"
                subprocess.check_call([sys.executable, str(gen_script), "--output", str(kos_elf)])
                kos_bytes = kos_elf.read_bytes()
                st_ins, _, raw_ins = self.http_req(
                    base_url,
                    tok,
                    "POST",
                    "/v1/development/insert-media",
                    body=kos_bytes,
                    headers={**media_hdrs, "Content-Type": "application/octet-stream"},
                    timeout=60.0,
                )
                assert st_ins == 200, f"dreamcast-hybrid insert-media failed: {st_ins} {raw_ins[:300]!r}"
                time.sleep(1.5)

                kos_deadline = time.time() + 30.0
                kos_m1 = None
                kos_png1 = b""
                while time.time() < kos_deadline:
                    try:
                        st_kd, _hdrs_kd, raw_kd = self.http_req(
                            base_url, tok, "GET", "/v1/display/frame?source=display&format=png", timeout=6.0,
                        )
                    except (http.client.IncompleteRead, TimeoutError, OSError, urllib.error.URLError):
                        time.sleep(0.75)
                        continue
                    if st_kd == 200 and raw_kd[:8] == PNG_SIGNATURE:
                        dec_k = decode_dc_hybrid_footer_png(raw_kd)
                        if (
                            dec_k is not None
                            and dec_k.get("disp_w") == 640
                            and dec_k.get("disp_h") == 480
                            and dec_k.get("live_loads", 0) >= expected_kos_loads
                            and dec_k.get("live_frames", 0) >= 3
                        ):
                            kos_m1 = dec_k
                            kos_png1 = raw_kd
                            (self.D / "dreamcast-hybrid-kos-640x480.png").write_bytes(kos_png1)
                            break
                    time.sleep(0.75)

                kos_m2 = kos_m1
                kos_png2 = b""
                if kos_m1 is not None:
                    try:
                        self.http_req(
                            base_url, tok, "POST", "/v1/development/input",
                            body=json.dumps({"action": "press", "usage": 0x4F}).encode(),
                            headers={"Content-Type": "application/json", **lease_hdr}, timeout=10.0,
                        )
                    except Exception:
                        pass
                    time.sleep(1.5)
                    try:
                        self.http_req(
                            base_url, tok, "POST", "/v1/development/input",
                            body=json.dumps({"action": "reset"}).encode(),
                            headers={"Content-Type": "application/json", **lease_hdr}, timeout=10.0,
                        )
                    except Exception:
                        pass
                    time.sleep(0.15)
                    for _ in range(5):
                        try:
                            st_kd2, _hdrs_kd2, raw_kd2 = self.http_req(
                                base_url, tok, "GET", "/v1/display/frame?source=display&format=png", timeout=6.0,
                            )
                        except (http.client.IncompleteRead, TimeoutError, OSError, urllib.error.URLError):
                            time.sleep(0.5)
                            continue
                        if st_kd2 == 200 and raw_kd2[:8] == PNG_SIGNATURE:
                            kos_png2 = raw_kd2
                            (self.D / "dreamcast-hybrid-kos-640x480-f2.png").write_bytes(kos_png2)
                            dec_k2 = decode_dc_hybrid_footer_png(raw_kd2)
                            if dec_k2 is not None:
                                kos_m2 = dec_k2
                            break
                        time.sleep(0.5)

                st_ej, _, raw_ej = self.http_req(
                    base_url, tok, "POST", "/v1/development/eject-media",
                    body=None, headers=media_hdrs, timeout=30.0,
                )
                assert st_ej == 200, f"dreamcast-hybrid eject-media failed: {st_ej} {raw_ej[:300]!r}"
                time.sleep(1.5)
                ej_deadline = time.time() + 30.0
                ej_disp_w = 0
                last_ej_status = 0
                last_ej_err = ""
                while time.time() < ej_deadline:
                    try:
                        st_ed, _hdrs_ed, raw_ed = self.http_req(
                            base_url, tok, "GET", "/v1/display/frame?source=display&format=png", timeout=6.0,
                        )
                    except (http.client.IncompleteRead, TimeoutError, OSError, urllib.error.URLError) as exc:
                        last_ej_err = repr(exc)
                        time.sleep(0.75)
                        continue
                    last_ej_status = st_ed
                    if st_ed == 200 and raw_ed[:8] == PNG_SIGNATURE:
                        dec_e = decode_dc_hybrid_footer_png(raw_ed)
                        if dec_e is not None:
                            ej_disp_w = int(dec_e.get("disp_w", 0))
                            if ej_disp_w == 320:
                                (self.D / "dreamcast-hybrid-post-eject.png").write_bytes(raw_ed)
                                break
                    time.sleep(0.75)

                assert kos_m1 is not None, "dreamcast-hybrid KOS 640x480 footer never observed"
                assert kos_m2 is not None and kos_m2.get("live_frames", 0) > kos_m1.get("live_frames", 0), (
                    f"dreamcast-hybrid KOS demo did not advance: m1={kos_m1} m2={kos_m2}"
                )
                assert kos_png1 and kos_png2 and kos_png1 != kos_png2, (
                    "dreamcast-hybrid KOS 640x480 PNGs did not animate"
                )
                assert ej_disp_w == 320, (
                    f"dreamcast-hybrid did not return to 320x240 after eject: "
                    f"disp_w={ej_disp_w} last_status={last_ej_status} last_err={last_ej_err!r}"
                )
                kos_result = {
                    "elf_bytes": len(kos_bytes),
                    "disp_w": kos_m2["disp_w"],
                    "disp_h": kos_m2["disp_h"],
                    "live_loads": kos_m2["live_loads"],
                    "live_frames_f1": kos_m1["live_frames"],
                    "live_frames_f2": kos_m2["live_frames"],
                    "eject_disp_w": ej_disp_w,
                }

            st_ds, _, raw_ds = self.http_req(base_url, tok, "POST", "/v1/stop", body=None, headers=lease_hdr, timeout=90.0)
            assert st_ds == 200 and json.loads(raw_ds).get("state") == "idle", f"dreamcast-hybrid stop failed: {st_ds} {raw_ds[:300]!r}"
            self.renew_lease(base_url, tok, lease_tok)

            assert metrics is not None, (
                f"dreamcast-hybrid footer never observed "
                f"(last_status={last_status} last_hdrs={last_hdrs} last_body={last_body!r})"
            )
            assert metrics["status"] == 2, f"dreamcast-hybrid status={metrics['status']} metrics={metrics}"
            assert metrics["jit_ok"] == 1, f"dreamcast-hybrid jit check failed: {metrics}"
            assert metrics["irq_ok"] == 1, f"dreamcast-hybrid irq check failed: {metrics}"
            assert metrics["sq_ok"] == 1, f"dreamcast-hybrid sq check failed: {metrics}"
            assert metrics["ta_words"] in (465, 512), f"dreamcast-hybrid ta_words mismatch: {metrics}"
            assert metrics["err_code"] == 0, f"dreamcast-hybrid err_code != 0: {metrics}"
            assert metrics.get("game_frames", 0) > 0, (
                f"dreamcast-hybrid game did not start (game_frames == 0): {metrics}"
            )
            assert metrics2 is not None and metrics2.get("game_frames", 0) > metrics["game_frames"], (
                f"dreamcast-hybrid game did not advance: f1={metrics} f2={metrics2}"
            )
            assert metrics.get("vram_direct_ok") == 1, f"dreamcast-hybrid vram_direct_ok != 1: {metrics}"
            assert png1 and png2 and png1 != png2, "dreamcast-hybrid gameplay PNGs did not animate"
            metrics = {**metrics2, "game_frames_f1": metrics["game_frames"], "animated": True}
            if bios_result is not None:
                metrics["bios_boot"] = bios_result
            if kos_result is not None:
                metrics["kos_demo"] = kos_result
            assert metrics["pres_frames"] > 0, f"dreamcast-hybrid pres_frames == 0: {metrics}"
            res["checks"]["dreamcast_hybrid"] = {
                "package_id": dh_pkg_id,
                "core_id": "fes.dreamcast-hybrid",
                "format": 6,
                "metrics": metrics,
                "stop_state": "idle",
            }
            self.log(
                f"HTTP dreamcast-hybrid PASS pkg={dh_pkg_id[:12]} jit_ok={metrics['jit_ok']} jit_ns={metrics['jit_ns']} "
                f"irq_ok={metrics['irq_ok']} irq_wake_ns={metrics['irq_wake_ns']} sq_ok={metrics['sq_ok']} "
                f"sq_drain_ns={metrics['sq_drain_ns']} ta_words={metrics['ta_words']} csum={metrics['ta_csum_got']} "
                f"pres_frames={metrics['pres_frames']}"
            )
            time.sleep(3.5)

        if audio_fcore_bytes is not None:
            effective_audio_mode = self._effective_audio_mode()
            kit_alias = self.profile["alias"]
            use_network_audio = self.audio_recorder_cls is None and effective_audio_mode == "network"
            audio_url = f"{base_url}/v1/audio/stream?format=wav"
            auth_headers = {"Authorization": f"Bearer {tok}"}

            def _make_recorder(evidence_dir: Path):
                if self.audio_recorder_cls is not None:
                    return self.audio_recorder_cls(evidence_dir, kit_alias)
                if use_network_audio:
                    net_cls = _default_network_audio_recorder_cls()
                    return net_cls(evidence_dir, audio_url, headers=auth_headers)
                return _default_audio_recorder_cls()(evidence_dir, kit_alias)

            st_al, _, raw_al = self.http_req(
                base_url,
                tok,
                "POST",
                "/v1/development/core",
                body=audio_fcore_bytes,
                headers={**lease_hdr, "Content-Type": "application/octet-stream"},
                timeout=180.0,
            )
            assert st_al == 200, f"audio core POST /v1/development/core status={st_al} body={raw_al[:400]!r}"
            al_st = json.loads(raw_al)
            assert al_st.get("state") == "active", f"audio core did not become active: {al_st}"

            skip_windows = 0 if use_network_audio else 1
            active_dir = self.D / "audio-active"
            active_dir.mkdir(parents=True, exist_ok=True)
            active_rec = _make_recorder(active_dir)
            active_started = False
            try:
                active_rec.start()
                active_started = True
                if self.audio_duration_s > 0:
                    time.sleep(self.audio_duration_s)
                active_rec.check()
            finally:
                if active_started:
                    active_rec.stop()
            active_ok, active_info = evaluate_hdmi_audio_wav(
                active_rec.path,
                min_rms=self.audio_min_rms,
                tone_hz=self.audio_tone_hz,
                tolerance=self.audio_tolerance,
                skip_first_windows=skip_windows,
            )
            assert active_ok, f"active {effective_audio_mode} core audio check failed: {active_info}"

            st_as, _, raw_as = self.http_req(base_url, tok, "POST", "/v1/stop", body=None, headers=lease_hdr, timeout=90.0)
            assert st_as == 200, f"audio core POST /v1/stop status={st_as} body={raw_as[:300]!r}"
            as_st = json.loads(raw_as)
            assert as_st.get("state") == "idle", f"audio core POST /v1/stop did not return idle: {as_st}"

            idle_dir = self.D / "audio-idle"
            idle_dir.mkdir(parents=True, exist_ok=True)
            idle_rec = _make_recorder(idle_dir)
            idle_started = False
            try:
                idle_rec.start()
                idle_started = True
                idle_wait = min(self.audio_duration_s, 2.0)
                if idle_wait > 0:
                    time.sleep(idle_wait)
                idle_rec.check()
            finally:
                if idle_started:
                    idle_rec.stop()
            idle_ok, idle_info = evaluate_hdmi_silence_wav(idle_rec.path, skip_first_windows=skip_windows)
            assert idle_ok, f"post-stop {effective_audio_mode} silence check failed: {idle_info}"

            audio_report = {
                "kit_alias": kit_alias,
                "audio_mode": effective_audio_mode,
                "active": active_info,
                "idle": idle_info,
            }
            if use_network_audio:
                audio_report["active_source"] = getattr(active_rec, "source", "")
                audio_report["idle_source"] = getattr(idle_rec, "source", "")
            res["checks"]["hdmi_audio"] = audio_report
            self.log(f"{effective_audio_mode} core audio check PASS active={active_info} idle={idle_info}")

        self.stop_lease_renewal()
        rb_uart_off = self.ulen() if self.uart is not None else 0
        try:
            st, _, raw_rb = self.http_req(
                base_url, tok, "POST", "/v1/development/reboot", body=None, headers=lease_hdr, timeout=20.0
            )
            assert st == 200, f"POST /v1/development/reboot status={st} body={raw_rb[:300]!r}"
            jrb = json.loads(raw_rb)
            assert jrb.get("state") == "idle", f"bad development/reboot response: {jrb}"
        except (
            http.client.IncompleteRead,
            http.client.RemoteDisconnected,
            TimeoutError,
            OSError,
            urllib.error.URLError,
        ) as exc:
            if self.uart is not None and self.wait_for(r"FES_NATIVE_DEV_HTTP_REBOOT", rb_uart_off, 5.0):
                jrb = {"state": "idle", "uart_confirmed": True, "transport_note": repr(exc)}
            else:
                raise
        self._lease_token = ""
        res["checks"]["dev_reboot_linux"] = jrb
        self.log("HTTP /v1/development/reboot (returning to default=linux) PASS")
        return res

    def run(self) -> int:
        started_at = now_iso()
        if self.head_override:
            head_sha = self.head_override
            dirty = self.dirty_override
        else:
            git_env = {**os.environ, "GIT_WORK_TREE": str(REPO)}
            head_sha = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=REPO, env=git_env, text=True).strip()
            dirty = bool(subprocess.check_output(["git", "status", "--porcelain"], cwd=REPO, env=git_env, text=True).strip())

        self.write_state(False)
        art_bytes = self.artifact.read_bytes()
        fcore_bytes = self.fcore.read_bytes()
        art_sha = sha_bytes(art_bytes)
        fcore_sha = sha_bytes(fcore_bytes)
        images = {
            "u-boot.itb": art_sha,
            self.fcore.name: fcore_sha,
        }
        audio_fcore_bytes: bytes | None = None
        if self.audio_fcore is not None:
            audio_fcore_bytes = self.audio_fcore.read_bytes()
            images[self.audio_fcore.name] = sha_bytes(audio_fcore_bytes)
        core_pilot_fcore_bytes: bytes | None = None
        if self.core_pilot_fcore is not None:
            core_pilot_fcore_bytes = self.core_pilot_fcore.read_bytes()
            images[self.core_pilot_fcore.name] = sha_bytes(core_pilot_fcore_bytes)
        appcore_bench_fcore_bytes: bytes | None = None
        if self.appcore_bench_fcore is not None:
            appcore_bench_fcore_bytes = self.appcore_bench_fcore.read_bytes()
            images[self.appcore_bench_fcore.name] = sha_bytes(appcore_bench_fcore_bytes)
        dreamcast_hybrid_fcore_bytes: bytes | None = None
        if self.dreamcast_hybrid_fcore is not None:
            dreamcast_hybrid_fcore_bytes = self.dreamcast_hybrid_fcore.read_bytes()
            images[self.dreamcast_hybrid_fcore.name] = sha_bytes(dreamcast_hybrid_fcore_bytes)
        dreamcast_bios_bytes: bytes | None = None
        if self.dreamcast_bios is not None:
            dreamcast_bios_bytes = self.dreamcast_bios.read_bytes()
        self.log(f"Kit={self.profile['serial']} ({self.profile['kit_id']}) Artifact={self.artifact} sha={art_sha[:12]} size={len(art_bytes)}")
        self.log(f"Test core: {self.fcore} sha={fcore_sha[:12]} size={len(fcore_bytes)}")

        try:
            ip = self.kssh_text("ip -4 -o addr show eth0", timeout=30)
            assert f" {self.profile['linux_ip']}/" in ip, f"unexpected eth0: {ip}"
            req_files = self.kssh_text(
                f"for f in {UBOOT_PATH} {UPLOAD_PATH} {BOOTCFG_PATH} {AGENT_JSON_PATH} /usr/sbin/fes-os-select; do "
                "test -e $f && echo ok:$f || echo miss:$f; done",
                timeout=30,
            )
            assert "miss:" not in req_files, f"missing dual-boot files: {req_files}"
            cfg_before = self.kssh_text(f"cat {BOOTCFG_PATH}", timeout=20).strip()
            ok_cfg_pre, msg_cfg_pre = validate_boot_cfg_next_cleared(cfg_before)
            assert ok_cfg_pre, f"bad preflight BOOT.CFG: {msg_cfg_pre} ({cfg_before!r})"
            assert os.path.exists(self.profile["uart_dev"]), f"missing UART {self.profile['uart_dev']}"

            agent_jsn = json.loads(self.kssh_text(f"cat {AGENT_JSON_PATH}", timeout=20))
            fesos_tok = agent_jsn["token"]
            toml_tok = self.kssh_text(f'grep "^token" {AGENT_TOML_PATH} | cut -d= -f2 | xargs', timeout=30).strip()
            if not re.fullmatch(r"[A-Za-z0-9._~-]{32,256}", fesos_tok):
                raise RuntimeError("invalid AGENT.JSN token")
            if not re.fullmatch(r"[A-Za-z0-9._~-]{32,256}", toml_tok):
                raise RuntimeError("invalid agent.toml token")
        except Exception as exc:  # noqa: BLE001
            self.log(f"PREFLIGHT REFUSED: {exc!r}")
            self.write_verdict(
                True,
                head_sha=head_sha,
                dirty=dirty,
                images=images,
                started_at=started_at,
                finished_at=now_iso(),
                passed=False,
                score={"status": "NOTSTARTED", "reason": repr(exc)},
            )
            return 20

        self.start_host(toml_tok)
        pre1 = self.snapshot("pre-1", toml_tok)
        pre2 = self.snapshot("pre-2", toml_tok)
        ok_pre, frac_pre = self.run_de25_restore(pre1, pre2, "restore-before")
        if not ok_pre:
            self.stop_host()
            self.write_verdict(
                True,
                head_sha=head_sha,
                dirty=dirty,
                images=images,
                started_at=started_at,
                finished_at=now_iso(),
                passed=False,
                score={"status": "NOTSTARTED", "reason": f"pre de25_restore failed {frac_pre}"},
            )
            return 20
        pre_ver = json.loads((self.D / "kit/restore-before.json").read_text(encoding="utf-8"))
        if pre_ver.get("boot_id_changed") is True:
            rr = self.rerecord(pre2, self.D / "kit/restore-before.json", "pre")
            if rr["rc"] != 0:
                self.stop_host()
                self.write_verdict(
                    True,
                    head_sha=head_sha,
                    dirty=dirty,
                    images=images,
                    started_at=started_at,
                    finished_at=now_iso(),
                    passed=False,
                    score={"status": "NOTSTARTED", "reason": "pre boot rerecord refused"},
                )
                return 20
            pre1 = self.snapshot("pre-1b", toml_tok)
            pre2 = self.snapshot("pre-2b", toml_tok)
            ok_pre, frac_pre = self.run_de25_restore(pre1, pre2, "restore-before-settled")
            if not ok_pre:
                self.stop_host()
                self.write_verdict(
                    True,
                    head_sha=head_sha,
                    dirty=dirty,
                    images=images,
                    started_at=started_at,
                    finished_at=now_iso(),
                    passed=False,
                    score={"status": "NOTSTARTED", "reason": f"settled pre de25_restore failed {frac_pre}"},
                )
                return 20

        boot0 = json.loads(pre1.read_text(encoding="utf-8"))["boot_id"]
        backups: dict[str, tuple[bytes, str]] = {}
        for kit_path, local_name in ((UPLOAD_PATH, "orig_UPLOAD.BIN"), (BOOTCFG_PATH, "orig_BOOT.CFG")):
            orig_bytes = self.kssh_bytes(f"cat {kit_path}", timeout=180)
            orig_sha = self.kit_sha(kit_path)
            assert sha_bytes(orig_bytes) == orig_sha, f"backup sha mismatch {kit_path}"
            (self.D / local_name).write_bytes(orig_bytes)
            backups[kit_path] = (orig_bytes, orig_sha)
        orig_uboot_sha = self.kit_sha(UBOOT_PATH)
        self.stop_host()

        results: dict = {"passed": False}
        http_err: Exception | None = None
        boot_off = 0
        fesos_ready_off = 0
        fesos_base_url: str | None = None
        restore_ok = False
        try:
            self.uart_open()
            assert self.linux_boot_id() == boot0, "Linux rebooted unexpectedly before FesOS deploy"
            self.write_state(True)
            self.kssh_put(UPLOAD_PATH, art_bytes)
            if self.kit_sha(UPLOAD_PATH) != art_sha:
                raise RuntimeError("UPLOAD.BIN deploy sha mismatch")
            if self.kit_sha(UBOOT_PATH) != orig_uboot_sha:
                raise RuntimeError("u-boot.itb altered unexpectedly")

            boot_off = self.ulen()
            fesos_ready_off = boot_off
            r = subprocess.run(
                ["timeout", "-k", "5", "30", self.kssh, self.profile["alias"], "/usr/sbin/fes-os-select select fesos --reboot"],
                capture_output=True,
                timeout=45,
            )
            self.log(f"fes-os-select rc={r.returncode}")

            for pat, name, to in build_boot_markers(self.profile["target_id"]):
                m = self.wait_for(pat, boot_off, to)
                self.log(f"UART {name}: {'seen' if m else 'MISSING'}")
                if not m:
                    raise RuntimeError(f"missing UART marker {name}")

            self.wait_for(r'FES_NATIVE_TENFOOT_STATE [^\n]*"loading":false', boot_off, 60)
            utext = self.uart_text(boot_off)
            cleared_by = match_boot_cfg_cleared(utext)
            if cleared_by is None:
                raise RuntimeError("missing one-shot BOOT.CFG clear evidence on UART")
            fesos_base_url = parse_agent_base_url(utext)
            if not fesos_base_url:
                raise RuntimeError("could not parse FesOS agent addr from UART")
            self.log(f"Discovered FesOS base URL: {fesos_base_url} (boot_cfg_cleared_by={cleared_by})")
            fesos_ready_off = self.ulen()

            results = self.exercise_fesos_http(
                fesos_base_url,
                fesos_tok,
                fcore_bytes,
                self.fcore.stem,
                audio_fcore_bytes=audio_fcore_bytes,
                core_pilot_fcore_bytes=core_pilot_fcore_bytes,
                appcore_bench_fcore_bytes=appcore_bench_fcore_bytes,
                dreamcast_hybrid_fcore_bytes=dreamcast_hybrid_fcore_bytes,
                dreamcast_bios_bytes=dreamcast_bios_bytes,
            )
            if "contract5" in results:
                uart_markers = assert_contract5_uart_markers(self.uart_text(boot_off))
                results["contract5"] = build_contract5_summary(results.get("checks") or {}, uart_markers)
                assert results["contract5"]["all_passed"] is True, (
                    f"Contract 5 OS-conformance gate failed: {results['contract5']}"
                )
            results["boot_cfg_cleared_by"] = cleared_by

            m_sw = self.wait_for(r"FES_NATIVE_(?:DEV_REBOOT|BOOT_SWITCH_REBOOT target=linux)", boot_off, 90)
            self.log(f"Return marker: {'seen' if m_sw else 'MISSING'}")
            t_back = time.time() + 180
            boot_new = None
            while time.time() < t_back:
                b = self.linux_boot_id()
                if b and b != boot0:
                    boot_new = b
                    break
                time.sleep(3)
            self.log(f"Linux back boot_id={boot_new}")
            if not boot_new:
                raise RuntimeError("Linux did not return cleanly")

            cfg_after = self.kssh_text(f"cat {BOOTCFG_PATH}", timeout=20).strip()
            ok_cfg_after, msg_cfg_after = validate_boot_cfg_next_cleared(cfg_after)
            assert ok_cfg_after, f"BOOT.CFG after boot invalid: {msg_cfg_after} ({cfg_after!r})"

            results["boot_cfg_after_ok"] = ok_cfg_after
            results["switch_marker"] = bool(m_sw)
            results["linux_boot_id_after"] = boot_new
            results["passed"] = bool(m_sw and boot_new and ok_cfg_after)
            (self.D / "score.json").write_text(json.dumps(results, indent=2) + "\n", encoding="utf-8")
        except Exception as exc:  # noqa: BLE001
            http_err = exc
            results["error"] = repr(exc)
            results["passed"] = False
            self.log(f"RUN ERROR: {http_err!r}")
        finally:
            try:
                if not self.linux_boot_id():
                    reboot_sent = False
                    if not fesos_base_url and self.uart is not None:
                        fesos_base_url = parse_agent_base_url(self.uart_text(boot_off))
                    if fesos_base_url:
                        reboot_sent = self.cleanup_return_to_linux(fesos_base_url, fesos_tok)
                    if not reboot_sent and self.uart is not None and (fesos_base_url or fesos_ready_off > boot_off):
                        utext_now = self.uart_text(fesos_ready_off)
                        if should_send_ctrl_b_fallback(utext_now):
                            try:
                                os.write(self.uart["fd"], b"\x02")
                            except Exception:  # noqa: BLE001
                                pass
                    t_back = time.time() + 240.0
                    while time.time() < t_back:
                        if self.linux_boot_id():
                            break
                        time.sleep(3)
            except Exception as exc:  # noqa: BLE001
                self.log(f"FINALLY LINUX RETURN ERROR: {exc!r}")
            self.uart_close()
            try:
                if self.linux_boot_id():
                    t_settle = time.time() + 180
                    while time.time() < t_settle:
                        try:
                            out = self.kssh_text(
                                f'T=$(grep "^token" {AGENT_TOML_PATH} | cut -d= -f2 | xargs); '
                                'printf "fpga="; cat /sys/class/fpga_manager/fpga0/state; '
                                'for p in health status kit/lease; do curl -sS -H "Authorization: Bearer $T" http://127.0.0.1:8182/v1/$p; echo; done',
                                timeout=30,
                                tries=1,
                            )
                            if "fpga=operating" in out and '"ready":true' in out and '"state":"idle"' in out and '"state":"free"' in out:
                                self.log("Linux agent/runtime settled")
                                break
                        except Exception:  # noqa: BLE001
                            pass
                        time.sleep(3)
                    files_ok = True
                    for kit_path, (orig_bytes, orig_sha) in backups.items():
                        if self.kit_sha(kit_path) != orig_sha:
                            self.kssh_put(kit_path, orig_bytes)
                        if self.kit_sha(kit_path) != orig_sha:
                            files_ok = False
                            self.log(f"RESTORE MISMATCH {kit_path}")
                    itb_rb = self.kit_sha(UBOOT_PATH)
                    tok_restore = self.kssh_text(f'grep "^token" {AGENT_TOML_PATH} | cut -d= -f2 | xargs', timeout=30).strip()
                    self.start_host(tok_restore)
                    post1 = self.snapshot("post-1", tok_restore)
                    post2 = self.snapshot("post-2", tok_restore)
                    rest_ok, rest_frac = self.run_de25_restore(post1, post2, "restore-after")
                    rr = None
                    post_ver = json.loads((self.D / "kit/restore-after.json").read_text(encoding="utf-8"))
                    if rest_ok and post_ver.get("boot_id_changed") is True:
                        rr = self.rerecord(post1, self.D / "kit/restore-after.json", "post")
                        post3 = self.snapshot("post-3", tok_restore)
                        post4 = self.snapshot("post-4", tok_restore)
                        rest_ok, rest_frac = self.run_de25_restore(post3, post4, "restore-after-rerecord")
                    restore_ok = files_ok and (itb_rb == orig_uboot_sha) and rest_ok and (rr is None or rr["rc"] == 0)
                    self.log(f"Restore verification: files={files_ok} itb={itb_rb == orig_uboot_sha} de25_restore={rest_ok} ({rest_frac})")
                else:
                    self.log("RESTORE SKIPPED: Linux unreachable after reboot window")
            except Exception as exc:  # noqa: BLE001
                self.log(f"RESTORE ERROR: {exc!r}")
            finally:
                self.stop_host()
                shutil.rmtree(self.D / "private", ignore_errors=True)

            self.restore_verified = restore_ok
            finished_at = now_iso()
            live_head = ""
            if self.pr:
                live_head = subprocess.check_output(
                    ["gh", "pr", "view", self.pr, "--repo", "fes-system/fes", "--json", "headRefOid", "--jq", ".headRefOid"],
                    text=True,
                    timeout=30,
                ).strip()
            self.write_verdict(
                restore_ok,
                head_sha=head_sha,
                dirty=dirty,
                images=images,
                started_at=started_at,
                finished_at=finished_at,
                passed=bool(results.get("passed") and http_err is None),
                live_head=live_head,
                score=results,
            )
        if not self.restore_verified:
            return 75
        return 0 if (results.get("passed") and http_err is None) else 2


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--artifact", required=True)
    ap.add_argument("--fcore", required=True)
    ap.add_argument("--run-dir", required=True)
    ap.add_argument("--serial", default="")
    ap.add_argument("--pr", default="")
    ap.add_argument("--head", default="", help="Override 40-char git HEAD SHA (for standalone execution outside a checkout)")
    ap.add_argument("--dirty", action="store_true", help="Mark tested tree dirty when --head is supplied")
    ap.add_argument("--restore-py", default="", help="Path to scripts/de25_restore.py")
    ap.add_argument("--rerecord-py", default="", help="Path to scripts/powerboat/de25_boot_rerecord.py")
    ap.add_argument("--kssh", default=DEFAULT_KSSH)
    ap.add_argument("--host-bin", default="")
    ap.add_argument("--audio-fcore", default="")
    ap.add_argument("--core-pilot-fcore", default="")
    ap.add_argument("--appcore-bench-fcore", default="")
    ap.add_argument("--dreamcast-hybrid-fcore", default="")
    ap.add_argument("--dreamcast-bios", default="")
    ap.add_argument("--audio-min-rms", type=float, default=500.0)
    ap.add_argument("--audio-tone-hz", type=float, default=None)
    ap.add_argument("--audio-tolerance", type=float, default=0.05)
    ap.add_argument("--audio-duration-s", type=float, default=3.0)
    ap.add_argument("--audio-mode", choices=("auto", "hdmi", "network"), default="auto")
    args = ap.parse_args()

    profile = select_kit_profile(args.serial or None)
    runner = Runner(
        Path(args.run_dir),
        Path(args.artifact),
        Path(args.fcore),
        profile=profile,
        pr=args.pr,
        kssh=args.kssh,
        host_bin=resolve_host_bin(args.host_bin or None),
        restore_py=resolve_restore_py(args.restore_py or None),
        rerecord_py=resolve_rerecord_py(args.rerecord_py or None),
        audio_fcore=Path(args.audio_fcore) if args.audio_fcore else None,
        core_pilot_fcore=Path(args.core_pilot_fcore) if args.core_pilot_fcore else None,
        appcore_bench_fcore=Path(args.appcore_bench_fcore) if args.appcore_bench_fcore else None,
        dreamcast_hybrid_fcore=Path(args.dreamcast_hybrid_fcore) if args.dreamcast_hybrid_fcore else None,
        dreamcast_bios=Path(args.dreamcast_bios) if args.dreamcast_bios else None,
        audio_min_rms=args.audio_min_rms,
        audio_tone_hz=args.audio_tone_hz,
        audio_tolerance=args.audio_tolerance,
        audio_duration_s=args.audio_duration_s,
        audio_mode=args.audio_mode,
        head_override=args.head.strip(),
        dirty_override=args.dirty,
    )
    try:
        return runner.run()
    finally:
        runner.stop_host()
        runner.uart_close()


if __name__ == "__main__":
    raise SystemExit(main())
