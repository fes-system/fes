#!/usr/bin/env python3
"""Assemble a Zero-QSPI DE25-Nano Linux + TamaGo dual-boot SD card image."""
import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import shutil
import stat
import struct
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT / "platform/embedded"))
import experiment

FDT_MAGIC = 0xD00DFEED
FDT_BEGIN_NODE = 1
FDT_END_NODE = 2
FDT_PROP = 3
FDT_NOP = 4
FDT_END = 9

SECTOR_SIZE = 512
MAX_FIT_BYTES = 16 << 20
MAX_SPLASH_BYTES = 8 << 20
MAX_STAGING_BYTES = 80 << 20
BOOT_CFG_MAX_BYTES = 256
MANIFEST_NAME = "dualboot-image.json"
IMAGE_NAME = "de25-nano-dualboot.img"

PROTECTED_STAGING_DESTS = {
    "u-boot.itb",
    "fes/linux.itb",
    "fes/upload.bin",
    "fes/upload.bak",
    "fes/upload.new",
    "fes/boot.cfg",
    "fes/trial.cfg",
    "fes/recovery.json",
    "fes/bootchain.json",
    "boot.scr.uimg",
    "splash.rbf",
    "image",
    "socfpga_agilex5_de25_nano.dtb",
    "idle.rbf",
}


def sha256_bytes(data):
    return hashlib.sha256(data).hexdigest()


def sha256_file(path):
    h = hashlib.sha256()
    with Path(path).open("rb") as f:
        while True:
            chunk = f.read(1 << 20)
            if not chunk:
                break
            h.update(chunk)
    return h.hexdigest()


def read_regular(path, limit):
    path = Path(path)
    if any(p.is_symlink() for p in (path, *path.parents)) or not stat.S_ISREG(path.stat().st_mode):
        raise ValueError(f"regular non-symlink file required: {path}")
    size = path.stat().st_size
    if not 0 < size <= limit:
        raise ValueError(f"file size {size} outside (0, {limit}]: {path}")
    return path.read_bytes()


def _cstr(buf, offset):
    if offset < 0 or offset >= len(buf):
        raise ValueError("FDT string offset out of bounds")
    end = buf.find(b"\x00", offset)
    if end < 0:
        raise ValueError("unterminated FDT string")
    return buf[offset:end].decode("utf-8", errors="strict"), end + 1


def parse_fdt(raw):
    """Parse a Flattened Device Tree (FIT) blob into {node_path: {prop_name: bytes}}."""
    if len(raw) < 40 or len(raw) > MAX_FIT_BYTES:
        raise ValueError(f"FIT size {len(raw)} outside [40, {MAX_FIT_BYTES}]")
    (
        magic,
        totalsize,
        off_struct,
        off_strings,
        _off_mem_rsvmap,
        version,
        last_comp_version,
        _boot_cpuid,
        size_strings,
        size_struct,
    ) = struct.unpack_from(">10I", raw, 0)
    if magic != FDT_MAGIC:
        raise ValueError(f"invalid FDT magic: {magic:#x}")
    if totalsize < 40 or totalsize > len(raw):
        raise ValueError(f"invalid FDT totalsize {totalsize} (have {len(raw)})")
    if version < 16 or last_comp_version > version:
        raise ValueError(f"unsupported FDT version {version}/{last_comp_version}")
    if off_struct < 40 or (off_struct & 3) != 0 or size_struct == 0 or off_struct + size_struct > totalsize:
        raise ValueError("invalid FDT struct block bounds")
    if off_strings < 40 or off_strings + size_strings > totalsize:
        raise ValueError("invalid FDT strings block bounds")

    struct_blk = raw[off_struct : off_struct + size_struct]
    strings_blk = raw[off_strings : off_strings + size_strings]
    nodes = {}
    stack = []
    pos = 0
    saw_end = False

    while pos + 4 <= len(struct_blk):
        (tok,) = struct.unpack_from(">I", struct_blk, pos)
        pos += 4
        if tok == FDT_BEGIN_NODE:
            name, raw_next = _cstr(struct_blk, pos)
            pos = (raw_next + 3) & ~3
            if pos > len(struct_blk):
                raise ValueError("FDT node name exceeds struct block")
            if not stack:
                if name != "":
                    raise ValueError("FDT root node must be unnamed")
                path = "/"
            elif stack[-1] == "/":
                path = "/" + name
            else:
                path = stack[-1] + "/" + name
            stack.append(path)
            nodes.setdefault(path, {})
        elif tok == FDT_END_NODE:
            if not stack:
                raise ValueError("unexpected FDT_END_NODE")
            stack.pop()
        elif tok == FDT_PROP:
            if not stack or pos + 8 > len(struct_blk):
                raise ValueError("invalid FDT_PROP header")
            plen, nameoff = struct.unpack_from(">2I", struct_blk, pos)
            pos += 8
            pname, _ = _cstr(strings_blk, nameoff)
            if not pname:
                raise ValueError("empty FDT property name")
            if pos + plen > len(struct_blk):
                raise ValueError(f"truncated FDT property {pname}")
            val = struct_blk[pos : pos + plen]
            pos = (pos + plen + 3) & ~3
            if pos > len(struct_blk):
                raise ValueError(f"FDT property {pname} alignment exceeds struct block")
            nodes[stack[-1]][pname] = val
        elif tok == FDT_NOP:
            continue
        elif tok == FDT_END:
            if stack:
                raise ValueError("unclosed FDT nodes at FDT_END")
            saw_end = True
            break
        else:
            raise ValueError(f"unknown FDT token {tok:#x}")

    if not saw_end:
        raise ValueError("missing FDT_END token")
    if "/images" not in nodes and not any(k.startswith("/images/") for k in nodes):
        raise ValueError("FIT image lacks /images node")
    return nodes


def prop_u32(nodes, node_path, prop_name):
    val = nodes.get(node_path, {}).get(prop_name)
    if val is None or len(val) != 4:
        return None
    return struct.unpack_from(">I", val, 0)[0]


def validate_linux_fit(raw):
    nodes = parse_fdt(raw)
    if prop_u32(nodes, "/configurations/board-0", "fes,dualboot-selector") == 1:
        raise ValueError("original /u-boot.itb is already a dual-boot selector FIT")
    return nodes


def _resolve_uboot_fit(uboot_dir):
    build_dir = uboot_dir / "build"
    if build_dir.is_symlink():
        raise ValueError(f"symlink not allowed in U-Boot build directory: {build_dir}")
    nested = build_dir / "u-boot.itb"
    flat = uboot_dir / "u-boot.itb"
    has_nested = nested.exists() or nested.is_symlink()
    has_flat = flat.exists() or flat.is_symlink()
    if has_nested and has_flat:
        raise ValueError(f"ambiguous U-Boot FIT layout (both build/u-boot.itb and u-boot.itb present): {uboot_dir}")
    return nested if has_nested else flat


def validate_selector_build(selector_dir):
    selector_dir = Path(selector_dir)
    if selector_dir.is_symlink() or not selector_dir.is_dir():
        raise ValueError(f"selector U-Boot directory required: {selector_dir}")
    receipt = json.loads(read_regular(selector_dir / "result.json", 4 << 20).decode())
    sel = receipt.get("dualboot_selector")
    if not isinstance(sel, dict) or sel.get("scope") != "fes-dualboot-selector-v1":
        raise ValueError("selector result.json lacks valid dualboot_selector metadata")
    fit_path = _resolve_uboot_fit(selector_dir)
    fit_data = read_regular(fit_path, MAX_FIT_BYTES)
    if receipt.get("fit_sha256") != sha256_bytes(fit_data) or receipt.get("fit_size") != len(fit_data):
        raise ValueError("selector u-boot.itb differs from result.json")
    nodes = parse_fdt(fit_data)
    if "/images/atf" not in nodes or "/images/uboot" not in nodes:
        raise ValueError("selector FIT missing /images/atf or /images/uboot")
    if prop_u32(nodes, "/configurations/board-0", "fes,dualboot-selector") != 1:
        raise ValueError("selector FIT lacks fes,dualboot-selector=<1>")
    return fit_data, receipt


def validate_tamago_fit(raw, receipt=None):
    nodes = parse_fdt(raw)
    cfg = nodes.get("/configurations/board-0")
    if cfg is None:
        raise ValueError("TamaGo FIT missing /configurations/board-0")
    if prop_u32(nodes, "/configurations/board-0", "fes,dualboot-selector") == 1:
        raise ValueError("TamaGo FIT unexpectedly marked as dual-boot selector")
    cold_chain = cfg.get("fes,cold-chain")
    atf_sha = cfg.get("fes,atf-sha256")
    atf_size = prop_u32(nodes, "/configurations/board-0", "fes,atf-size")
    entry_sha = cfg.get("fes,entry-sha256")
    entry_size = prop_u32(nodes, "/configurations/board-0", "fes,entry-size")
    fw_ocram = prop_u32(nodes, "/configurations/board-0", "fes,firmware-ocram")
    if not cold_chain or len(cold_chain) != 32:
        raise ValueError("TamaGo FIT missing 32-byte fes,cold-chain")
    if not atf_sha or len(atf_sha) != 32 or not atf_size:
        raise ValueError("TamaGo FIT missing fes,atf-sha256 / fes,atf-size")
    if not entry_sha or len(entry_sha) != 32 or not entry_size:
        raise ValueError("TamaGo FIT missing fes,entry-sha256 / fes,entry-size")
    if fw_ocram is None:
        raise ValueError("TamaGo FIT missing fes,firmware-ocram")
    meta = {
        "cold_chain_sha256": cold_chain.hex(),
        "atf_sha256": atf_sha.hex(),
        "atf_size": atf_size,
        "entry_sha256": entry_sha.hex(),
        "entry_size": entry_size,
        "firmware_ocram": fw_ocram,
    }
    if receipt is not None:
        if receipt.get("fit_sha256") != sha256_bytes(raw) or receipt.get("fit_size") != len(raw):
            raise ValueError("TamaGo u-boot.itb differs from result.json")
        if receipt.get("bl31_sha256") and meta["atf_sha256"] != receipt["bl31_sha256"]:
            raise ValueError("TamaGo FIT fes,atf-sha256 differs from receipt bl31_sha256")
    return meta


def validate_tamago_build(tamago_dir):
    tamago_dir = Path(tamago_dir)
    if tamago_dir.is_symlink() or not tamago_dir.is_dir():
        raise ValueError(f"TamaGo U-Boot directory required: {tamago_dir}")
    receipt = json.loads(read_regular(tamago_dir / "result.json", 4 << 20).decode())
    if not isinstance(receipt.get("native_handoff"), dict):
        raise ValueError("TamaGo result.json lacks native_handoff")
    fit_data = read_regular(_resolve_uboot_fit(tamago_dir), MAX_FIT_BYTES)
    meta = validate_tamago_fit(fit_data, receipt)
    return fit_data, receipt, meta


def parse_mbr(image_path):
    image_path = Path(image_path)
    if image_path.is_symlink() or not stat.S_ISREG(image_path.stat().st_mode):
        raise ValueError(f"regular SD image file required: {image_path}")
    size = image_path.stat().st_size
    if size < 4096 or size % SECTOR_SIZE != 0:
        raise ValueError(f"invalid SD image size {size}")
    total_sectors = size // SECTOR_SIZE
    with image_path.open("rb") as f:
        mbr = f.read(SECTOR_SIZE)
    if len(mbr) != SECTOR_SIZE or mbr[510:512] != b"\x55\xaa":
        raise ValueError("invalid MBR boot signature")

    entries = []
    for idx in range(4):
        off = 446 + idx * 16
        boot_ind = mbr[off]
        ptype = mbr[off + 4]
        start_lba, sectors = struct.unpack_from("<II", mbr, off + 8)
        if ptype == 0 or sectors == 0:
            continue
        if start_lba == 0 or start_lba + sectors > total_sectors:
            raise ValueError(f"MBR partition {idx + 1} out of image bounds")
        entries.append({"index": idx + 1, "bootable": boot_ind, "type": ptype, "start_lba": start_lba, "sectors": sectors})

    if not entries or entries[0]["index"] != 1 or entries[0]["type"] not in (0x0B, 0x0C):
        raise ValueError("MBR partition 1 must be FAT32 (type 0x0b or 0x0c)")
    linux_parts = [e for e in entries[1:] if e["type"] == 0x83]
    if not linux_parts:
        raise ValueError("dual-boot Linux image must contain at least one Linux ext partition (type 0x83)")

    ordered = sorted(entries, key=lambda e: e["start_lba"])
    for a, b in zip(ordered, ordered[1:]):
        if a["start_lba"] + a["sectors"] > b["start_lba"]:
            raise ValueError(f"overlapping MBR partitions {a['index']} and {b['index']}")
    return {"total_sectors": total_sectors, "image_bytes": size, "partitions": entries, "fat_partition": entries[0]}


def non_fat_digests(image_path, layout):
    p1 = layout["fat_partition"]
    p1_off = p1["start_lba"] * SECTOR_SIZE
    p1_end = (p1["start_lba"] + p1["sectors"]) * SECTOR_SIZE
    total = layout["image_bytes"]

    def hash_range(start_b, end_b):
        h = hashlib.sha256()
        with Path(image_path).open("rb") as f:
            f.seek(start_b)
            rem = end_b - start_b
            while rem > 0:
                chunk = f.read(min(rem, 1 << 20))
                if not chunk:
                    raise ValueError("unexpected EOF hashing non-FAT image range")
                h.update(chunk)
                rem -= len(chunk)
        return h.hexdigest()

    parts = {}
    for e in layout["partitions"]:
        if e["index"] == 1:
            continue
        parts[str(e["index"])] = {
            "type": f"{e['type']:#04x}",
            "start_lba": e["start_lba"],
            "sectors": e["sectors"],
            "sha256": hash_range(e["start_lba"] * SECTOR_SIZE, (e["start_lba"] + e["sectors"]) * SECTOR_SIZE),
        }
    return {
        "prefix_sha256": hash_range(0, p1_off),
        "suffix_sha256": hash_range(p1_end, total),
        "partitions": parts,
    }


def load_tamago_staging(staging_dir):
    staging_dir = Path(staging_dir)
    if staging_dir.is_symlink() or not staging_dir.is_dir():
        raise ValueError(f"regular staging directory required: {staging_dir}")
    payload = {}
    for path in sorted(staging_dir.rglob("*")):
        if path.is_symlink():
            raise ValueError(f"symlink not allowed in TamaGo staging: {path}")
        if path.is_dir():
            continue
        rel = path.relative_to(staging_dir).as_posix()
        parts = PurePosixPath(rel).parts
        if (not parts or parts[0] != "FES" or len(parts) < 2 or
                any(p in (".", "..", "") or p.endswith(".") or "/" in p for p in parts)):
            raise ValueError(f"TamaGo staging files must live beneath FES/: {rel}")
        for seg in parts:
            if not all(c.isalnum() or c in "_-." for c in seg):
                raise ValueError(f"invalid character in staged filename: {rel}")
        data = read_regular(path, 64 << 20)
        key_cf = rel.casefold()
        if key_cf in PROTECTED_STAGING_DESTS:
            raise ValueError(f"staging cannot overwrite protected dual-boot path: {rel}")
        if key_cf in {k.casefold() for k in payload}:
            raise ValueError(f"case-ambiguous staging filename: {rel}")
        payload[rel] = data
    if sum(len(v) for v in payload.values()) > MAX_STAGING_BYTES:
        raise ValueError(f"TamaGo staging exceeds {MAX_STAGING_BYTES} bytes")
    return payload


def load_boot_splash(path):
    """Read and validate an HPS-first FPGA boot splash .core.rbf."""
    data = read_regular(path, MAX_SPLASH_BYTES)
    if len(data) < 4 or (len(data) & 3) != 0:
        raise ValueError(f"boot splash must be at least 4 bytes and 32-bit aligned: {path}")
    return data


def load_sealed_boot_splash():
    """Load and verify the committed sealed HPS-first DE25 boot splash."""
    if str(ROOT) not in sys.path:
        sys.path.insert(0, str(ROOT))
    from scripts import de25_boot_script

    splash_path, _ = de25_boot_script.sealed_splash(ROOT)
    return load_boot_splash(splash_path)


def resolve_boot_splash(orig_by_cf, *, boot_splash=None, no_boot_splash=False):
    """Resolve /splash.rbf payload (explicit override, preserved, or sealed default)."""
    if boot_splash is not None and no_boot_splash:
        raise ValueError("--boot-splash and --no-boot-splash are mutually exclusive")
    if boot_splash is not None:
        if "splash.rbf" in orig_by_cf:
            raise ValueError(f"Linux SD image already contains {orig_by_cf['splash.rbf']}")
        return load_boot_splash(Path(boot_splash).resolve())
    if no_boot_splash or "splash.rbf" in orig_by_cf:
        return None
    return load_sealed_boot_splash()


def canonical_boot_cfg(default_os):
    if default_os not in ("linux", "tamago"):
        raise ValueError(f"invalid default OS: {default_os}")
    raw = f"format=1\ndefault={default_os}\nnext=\n".encode("ascii")
    if len(raw) > BOOT_CFG_MAX_BYTES:
        raise ValueError("canonical BOOT.CFG exceeds bound")
    return raw


def run_tool(argv, *, check=True):
    return subprocess.run(
        [str(a) for a in argv],
        stdin=subprocess.DEVNULL,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        check=check,
        timeout=120,
    )


def list_fat_entries(fat_spec):
    """Return sorted relative POSIX file paths (case-preserved) and dirs on the FAT image."""
    files = []
    dirs = set()
    queue = [""]
    seen_dirs = {""}
    while queue:
        cur = queue.pop(0)
        target = "::/" + cur if cur else "::/"
        res = run_tool(["mdir", "-a", "-b", "-i", fat_spec, target], check=False)
        if res.returncode != 0:
            stderr = res.stderr.decode(errors="replace")
            if "File not found" in stderr and cur == "":
                continue
            raise ValueError(f"mdir failed on {target}: {stderr}")
        for line in res.stdout.decode(errors="replace").splitlines():
            line = line.strip()
            if not line or line.endswith("/.") or line.endswith("/.."):
                continue
            if not line.startswith("::/"):
                continue
            rel = line[3:]
            if rel.endswith("/"):
                d = rel.rstrip("/")
                if d and d not in seen_dirs:
                    seen_dirs.add(d)
                    dirs.add(d)
                    queue.append(d)
            else:
                files.append(rel)
    return sorted(files), sorted(dirs)


def read_fat_file(fat_spec, rel_path, scratch_path):
    run_tool(["mcopy", "-n", "-o", "-i", fat_spec, "::/" + rel_path, scratch_path])
    return Path(scratch_path).read_bytes()


def verify_fat_fsck(disk_path, layout, scratch_dir):
    p1 = layout["fat_partition"]
    p1_img = Path(scratch_dir) / "p1.fat"
    p1_off = p1["start_lba"] * SECTOR_SIZE
    p1_bytes = p1["sectors"] * SECTOR_SIZE
    with Path(disk_path).open("rb") as src, p1_img.open("wb") as dst:
        src.seek(p1_off)
        rem = p1_bytes
        while rem > 0:
            chunk = src.read(min(rem, 4 << 20))
            if not chunk:
                raise ValueError("unexpected EOF extracting FAT partition")
            dst.write(chunk)
            rem -= len(chunk)
    res = run_tool(["fsck.fat", "-n", p1_img], check=False)
    if res.returncode != 0:
        raise ValueError(
            "fsck.fat failed:\n"
            + res.stdout.decode(errors="replace")
            + res.stderr.decode(errors="replace")
        )


def ensure_fat_dir(fat_spec, rel_dir, existing_dirs_cf):
    parts = PurePosixPath(rel_dir).parts
    acc = ""
    for part in parts:
        acc = part if not acc else acc + "/" + part
        if acc.casefold() not in existing_dirs_cf:
            run_tool(["mmd", "-i", fat_spec, "::/" + acc])
            existing_dirs_cf.add(acc.casefold())


def assemble(
    linux_image,
    selector_uboot_build,
    tamago_uboot_build,
    output,
    *,
    tamago_staging=None,
    default_os="linux",
    boot_splash=None,
    no_boot_splash=False,
):
    experiment.require_experiment()
    if boot_splash is not None and no_boot_splash:
        raise ValueError("--boot-splash and --no-boot-splash are mutually exclusive")
    linux_image = Path(linux_image).resolve()
    selector_uboot_build = Path(selector_uboot_build).resolve()
    tamago_uboot_build = Path(tamago_uboot_build).resolve()
    output = Path(output).resolve()
    if ".." in Path(output).parts or output.is_symlink() or output.exists():
        raise ValueError(f"output must be a fresh non-symlink directory: {output}")

    layout = parse_mbr(linux_image)
    before_non_fat = non_fat_digests(linux_image, layout)
    selector_fit, selector_receipt = validate_selector_build(selector_uboot_build)
    tamago_fit, tamago_receipt, tamago_meta = validate_tamago_build(tamago_uboot_build)
    staged_files = load_tamago_staging(tamago_staging.resolve()) if tamago_staging else {}
    boot_cfg = canonical_boot_cfg(default_os)

    output.mkdir(mode=0o755, parents=True)
    disk = output / IMAGE_NAME
    shutil.copyfile(linux_image, disk)
    fat_offset = layout["fat_partition"]["start_lba"] * SECTOR_SIZE
    fat_spec = f"{disk}@@{fat_offset}"

    with tempfile.TemporaryDirectory(prefix="fes-dualboot-assemble-") as tmp:
        scratch = Path(tmp)
        orig_files, orig_dirs = list_fat_entries(fat_spec)
        orig_by_cf = {f.casefold(): f for f in orig_files}
        if "u-boot.itb" not in orig_by_cf:
            raise ValueError("Linux SD image FAT partition lacks /u-boot.itb")
        for protected in ("fes/linux.itb", "fes/upload.bin", "fes/boot.cfg"):
            if protected in orig_by_cf:
                raise ValueError(f"Linux SD image already contains {orig_by_cf[protected]}")
        splash_bytes = resolve_boot_splash(
            orig_by_cf, boot_splash=boot_splash, no_boot_splash=no_boot_splash
        )

        linux_fit_name = orig_by_cf["u-boot.itb"]
        linux_fit = read_fat_file(fat_spec, linux_fit_name, scratch / "linux-uboot.itb")
        validate_linux_fit(linux_fit)

        preserved_linux_files = {}
        for idx, rel in enumerate(orig_files):
            if rel.casefold() == "u-boot.itb":
                continue
            if rel.casefold() in {k.casefold() for k in staged_files}:
                raise ValueError(f"TamaGo staging collides with existing Linux file: {rel}")
            data = read_fat_file(fat_spec, rel, scratch / f"orig-{idx}")
            preserved_linux_files[rel] = {"bytes": len(data), "sha256": sha256_bytes(data)}

        dirs_cf = {d.casefold() for d in orig_dirs}
        ensure_fat_dir(fat_spec, "FES", dirs_cf)
        for rel in staged_files:
            parent = PurePosixPath(rel).parent.as_posix()
            if parent not in (".", ""):
                ensure_fat_dir(fat_spec, parent, dirs_cf)

        dualboot_writes = {
            "u-boot.itb": selector_fit,
            "FES/LINUX.ITB": linux_fit,
            "FES/UPLOAD.BIN": tamago_fit,
            "FES/BOOT.CFG": boot_cfg,
        }
        if splash_bytes is not None:
            dualboot_writes["splash.rbf"] = splash_bytes
        writes = {
            **dualboot_writes,
            **staged_files,
        }
        for idx, (rel, data) in enumerate(sorted(writes.items())):
            src = scratch / f"write-{idx}"
            src.write_bytes(data)
            run_tool(["mcopy", "-o", "-i", fat_spec, src, "::/" + rel])
            rb = read_fat_file(fat_spec, rel, scratch / f"readback-{idx}")
            if rb != data:
                raise ValueError(f"FAT readback mismatch on {rel}")

        for idx, rel in enumerate(sorted(preserved_linux_files)):
            rb = read_fat_file(fat_spec, rel, scratch / f"preserve-rb-{idx}")
            if sha256_bytes(rb) != preserved_linux_files[rel]["sha256"]:
                raise ValueError(f"preserved Linux file changed during assembly: {rel}")

        verify_fat_fsck(disk, layout, scratch)

    after_non_fat = non_fat_digests(disk, layout)
    if after_non_fat != before_non_fat:
        raise ValueError("non-FAT partition or MBR region mutated during FAT assembly")

    manifest_inputs = {
        "linux_image_sha256": sha256_file(linux_image),
        "selector_uboot_fit_sha256": sha256_bytes(selector_fit),
        "tamago_uboot_fit_sha256": sha256_bytes(tamago_fit),
        "tamago_staging_sha256": {
            rel: sha256_bytes(data) for rel, data in sorted(staged_files.items())
        },
    }
    if splash_bytes is not None:
        manifest_inputs["boot_splash_sha256"] = sha256_bytes(splash_bytes)

    manifest = {
        "format": 1,
        "status": "assembled",
        "classification": "Zero-QSPI Dual-Boot SD card image; off-board structural build only",
        "default_os": default_os,
        "image_file": IMAGE_NAME,
        "image_bytes": disk.stat().st_size,
        "image_sha256": sha256_file(disk),
        "layout": layout,
        "non_fat_digests": after_non_fat,
        "inputs": manifest_inputs,
        "selector": selector_receipt["dualboot_selector"],
        "tamago_handoff": tamago_meta,
        "dualboot_files": {
            rel: {"bytes": len(data), "sha256": sha256_bytes(data)}
            for rel, data in sorted(dualboot_writes.items())
        },
        "tamago_staged_files": {
            rel: {"bytes": len(data), "sha256": sha256_bytes(data)}
            for rel, data in sorted(staged_files.items())
        },
        "preserved_linux_files": preserved_linux_files,
        "limitations": [
            "off-board structural assembly; hardware dual-boot switch/fallback acceptance on Kit D25 / DE25-Nano pending",
        ],
    }
    (output / MANIFEST_NAME).write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n")
    return manifest


def parse_args(description):
    parser = argparse.ArgumentParser(description=description)
    parser.add_argument("--linux-image", required=True, type=Path)
    parser.add_argument("--selector-uboot-build", required=True, type=Path)
    parser.add_argument("--tamago-uboot-build", required=True, type=Path)
    parser.add_argument("--tamago-staging", type=Path)
    splash_group = parser.add_mutually_exclusive_group()
    splash_group.add_argument("--boot-splash", type=Path)
    splash_group.add_argument("--no-boot-splash", action="store_true")
    parser.add_argument("--default-os", choices=("linux", "tamago"), default="linux")
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    return dict(
        linux_image=args.linux_image,
        selector_uboot_build=args.selector_uboot_build,
        tamago_uboot_build=args.tamago_uboot_build,
        tamago_staging=args.tamago_staging,
        boot_splash=args.boot_splash,
        no_boot_splash=args.no_boot_splash,
        default_os=args.default_os,
        output=args.output,
    )


def main():
    args = parse_args(__doc__)
    manifest = assemble(**args)
    print("Assembled dual-boot SD image:", args["output"], manifest["image_sha256"])


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, json.JSONDecodeError, subprocess.SubprocessError) as error:
        raise SystemExit("Dual-boot image assembly failed: " + str(error))
