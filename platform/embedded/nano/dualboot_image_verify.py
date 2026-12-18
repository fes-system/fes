#!/usr/bin/env python3
"""Verify an assembled Zero-QSPI DE25-Nano dual-boot SD card image without mutating it."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile

import dualboot_image as image


def verify(
    linux_image,
    selector_uboot_build,
    tamago_uboot_build,
    output,
    *,
    tamago_staging=None,
    boot_splash=None,
    no_boot_splash=False,
    default_os="linux",
):
    image.experiment.require_experiment()
    if boot_splash is not None and no_boot_splash:
        raise ValueError("--boot-splash and --no-boot-splash are mutually exclusive")
    linux_image = Path(linux_image).resolve()
    selector_uboot_build = Path(selector_uboot_build).resolve()
    tamago_uboot_build = Path(tamago_uboot_build).resolve()
    output = Path(output).resolve()
    if output.is_symlink() or not output.is_dir():
        raise ValueError(f"dual-boot output directory missing: {output}")

    manifest_path = output / image.MANIFEST_NAME
    manifest = json.loads(image.read_regular(manifest_path, 8 << 20).decode())
    if manifest.get("format") != 1 or manifest.get("status") != "assembled":
        raise ValueError("invalid dualboot-image.json format")

    disk = output / image.IMAGE_NAME
    if disk.is_symlink() or not disk.is_file():
        raise ValueError(f"dual-boot image file missing: {disk}")
    disk_bytes = disk.stat().st_size
    disk_sha = image.sha256_file(disk)
    if manifest.get("image_bytes") != disk_bytes or manifest.get("image_sha256") != disk_sha:
        raise ValueError("dual-boot image size or SHA-256 differs from manifest")

    layout = image.parse_mbr(disk)
    if layout != manifest.get("layout"):
        raise ValueError("dual-boot MBR geometry differs from manifest")

    linux_layout = image.parse_mbr(linux_image)
    if linux_layout != layout:
        raise ValueError("dual-boot layout differs from source Linux SD image")

    expected_non_fat = image.non_fat_digests(linux_image, linux_layout)
    actual_non_fat = image.non_fat_digests(disk, layout)
    if actual_non_fat != expected_non_fat or actual_non_fat != manifest.get("non_fat_digests"):
        raise ValueError("non-FAT partition or MBR bytes differ from source Linux image")

    selector_fit, selector_receipt = image.validate_selector_build(selector_uboot_build)
    tamago_fit, _tamago_receipt, tamago_meta = image.validate_tamago_build(tamago_uboot_build)
    staged_files = image.load_tamago_staging(tamago_staging.resolve()) if tamago_staging else {}
    boot_cfg = image.canonical_boot_cfg(default_os)

    if manifest.get("default_os") != default_os:
        raise ValueError(f"manifest default_os={manifest.get('default_os')!r}, want {default_os!r}")
    if manifest.get("selector") != selector_receipt["dualboot_selector"]:
        raise ValueError("manifest selector receipt differs from selector build")
    if manifest.get("tamago_handoff") != tamago_meta:
        raise ValueError("manifest tamago_handoff differs from TamaGo FIT")

    fat_offset = layout["fat_partition"]["start_lba"] * image.SECTOR_SIZE
    fat_spec = f"{disk}@@{fat_offset}"
    with tempfile.TemporaryDirectory(prefix="fes-dualboot-verify-") as tmp:
        scratch = Path(tmp)
        actual_files, _actual_dirs = image.list_fat_entries(fat_spec)
        actual_by_cf = {f.casefold(): f for f in actual_files}

        linux_fat_offset = linux_layout["fat_partition"]["start_lba"] * image.SECTOR_SIZE
        linux_fat_spec = f"{linux_image}@@{linux_fat_offset}"
        orig_files, _ = image.list_fat_entries(linux_fat_spec)
        orig_by_cf = {f.casefold(): f for f in orig_files}
        if "u-boot.itb" not in orig_by_cf:
            raise ValueError("source Linux SD image lacks /u-boot.itb")
        splash_bytes = image.resolve_boot_splash(
            orig_by_cf, boot_splash=boot_splash, no_boot_splash=no_boot_splash
        )

        expected_inputs = {
            "linux_image_sha256": image.sha256_file(linux_image),
            "selector_uboot_fit_sha256": image.sha256_bytes(selector_fit),
            "tamago_uboot_fit_sha256": image.sha256_bytes(tamago_fit),
            "tamago_staging_sha256": {
                rel: image.sha256_bytes(data) for rel, data in sorted(staged_files.items())
            },
        }
        if splash_bytes is not None:
            expected_inputs["boot_splash_sha256"] = image.sha256_bytes(splash_bytes)
        if manifest.get("inputs") != expected_inputs:
            raise ValueError("manifest inputs differ from current build artifacts")

        dualboot_expected = {
            "u-boot.itb": selector_fit,
            "FES/LINUX.ITB": None,
            "FES/UPLOAD.BIN": tamago_fit,
            "FES/BOOT.CFG": boot_cfg,
        }
        if splash_bytes is not None:
            dualboot_expected["splash.rbf"] = splash_bytes
        linux_fit = image.read_fat_file(linux_fat_spec, orig_by_cf["u-boot.itb"], scratch / "src-linux-uboot.itb")
        image.validate_linux_fit(linux_fit)
        dualboot_expected["FES/LINUX.ITB"] = linux_fit

        for rel, expected_data in sorted(dualboot_expected.items()):
            cf = rel.casefold()
            if cf not in actual_by_cf:
                raise ValueError(f"dual-boot FAT image missing {rel}")
            actual_data = image.read_fat_file(fat_spec, actual_by_cf[cf], scratch / ("db-" + cf.replace("/", "_")))
            if actual_data != expected_data:
                raise ValueError(f"dual-boot payload differs on FAT partition: {rel}")
            rec = manifest.get("dualboot_files", {}).get(rel)
            if rec != {"bytes": len(expected_data), "sha256": image.sha256_bytes(expected_data)}:
                raise ValueError(f"manifest dualboot_files entry differs for {rel}")

        for idx, (rel, expected_data) in enumerate(sorted(staged_files.items())):
            cf = rel.casefold()
            if cf not in actual_by_cf:
                raise ValueError(f"dual-boot FAT image missing staged file {rel}")
            actual_data = image.read_fat_file(fat_spec, actual_by_cf[cf], scratch / f"staged-{idx}")
            if actual_data != expected_data:
                raise ValueError(f"staged file differs on FAT partition: {rel}")
            if manifest.get("tamago_staged_files", {}).get(rel) != {
                "bytes": len(expected_data),
                "sha256": image.sha256_bytes(expected_data),
            }:
                raise ValueError(f"manifest tamago_staged_files differs for {rel}")

        preserved = manifest.get("preserved_linux_files", {})
        expected_preserved = {}
        for idx, rel in enumerate(orig_files):
            if rel.casefold() == "u-boot.itb":
                continue
            src_data = image.read_fat_file(linux_fat_spec, rel, scratch / f"src-linux-{idx}")
            expected_preserved[rel] = {"bytes": len(src_data), "sha256": image.sha256_bytes(src_data)}
            if rel.casefold() not in actual_by_cf:
                raise ValueError(f"dual-boot FAT image lost Linux file: {rel}")
            dst_data = image.read_fat_file(fat_spec, actual_by_cf[rel.casefold()], scratch / f"dst-linux-{idx}")
            if dst_data != src_data:
                raise ValueError(f"preserved Linux file tampered: {rel}")
        if preserved != expected_preserved:
            raise ValueError("manifest preserved_linux_files differs from source Linux image")

        expected_cf = (
            {k.casefold() for k in dualboot_expected}
            | {k.casefold() for k in staged_files}
            | {k.casefold() for k in expected_preserved}
        )
        if set(actual_by_cf) != expected_cf:
            extra = sorted(set(actual_by_cf) - expected_cf)
            missing = sorted(expected_cf - set(actual_by_cf))
            raise ValueError(f"unexpected FAT entry delta: extra={extra} missing={missing}")

        image.verify_fat_fsck(disk, layout, scratch)

    return disk_sha


if __name__ == "__main__":
    try:
        digest = verify(**image.parse_args(__doc__))
    except (OSError, ValueError, KeyError, json.JSONDecodeError, subprocess.SubprocessError) as error:
        raise SystemExit("Dual-boot image verification failed: " + str(error))
    print("Verified dual-boot SD image:", digest)
