#!/usr/bin/env python3
"""Build the opt-in, unbooted DE25 permanent-owner kernel and base DTB."""
from __future__ import annotations

import argparse
import datetime
import difflib
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
from scripts import de25_kernel_sources as sources
from scripts import de25_kernel_test as dep
PROFILE = "image/kernel/de25-platform"
DTB = "intel/socfpga_agilex5_de25_nano.dtb"
RELEASE = "6.12.11-fes-de25-owner"
STATIC_CONTRACT = "de25-cold-persona-retained-v1"
PERSISTENT_SHELL_CONTRACT = "de25-hdmi-pr-shell-v1"
ENABLED = ("FES_DE25_DMA", "FES_DE25_DMA_PLATFORM", "OF_OVERLAY", "OF_CONFIGFS",
           "CONFIGFS_FS", "FPGA", "FPGA_MGR_STRATIX10_SOC", "FPGA_BRIDGE",
           "FPGA_REGION", "OF_FPGA_REGION", "INTEL_STRATIX10_SERVICE", "ARM_SMMU_V3",
           "IOMMU_DEFAULT_DMA_STRICT", "DMA_CMA", "OF",
           "FTRACE", "TRACEPOINTS", "TRACING", "EVENT_TRACING", "DYNAMIC_DEBUG",
           "RFKILL", "BT", "BT_BREDR", "BT_LE", "BT_RFCOMM", "BT_RFCOMM_TTY", "BT_HIDP",
           "BT_HCIBTUSB", "BT_HCIBTUSB_BCM", "BT_HCIBTUSB_RTL", "BT_INTEL", "BT_BCM", "BT_RTL",
           "INPUT_EVDEV", "INPUT_UINPUT", "UHID", "HID_GENERIC", "USB_HID")
# PS4 and PS5 pads. The driver depends on the multicolor LED class, which the
# vendor configuration builds as a module. Only a new kernel build requires
# these: verify_config also reads the kernels of images that are kept, such as
# the DE25 kit software base, and those stay usable without them.
PAD_DRIVERS = ("LEDS_CLASS_MULTICOLOR", "HID_PLAYSTATION", "PLAYSTATION_FF")
# FUSE, built in so /dev/fuse exists: FES mounts network-share games folders
# through it. New kernel builds only, for the same reason as PAD_DRIVERS.
SHARE_MOUNTS = ("FUSE_FS",)
# USB drives for games. Large sticks and drives come formatted as exFAT; NTFS
# goes through ntfs-3g and FUSE, and FAT and ext4 are in the vendor
# configuration. UAS is the fast mode of newer USB 3 drives. NLS_UTF8 is for
# mounts that name utf8 as their character set.
USB_DRIVES = ("EXFAT_FS", "USB_UAS", "NLS_UTF8")
# The other pads the DE10 kernel supports, for USB and Bluetooth. The first row
# is Xbox, Switch and PS3; the second is Steam, Wii and adapters whose buttons
# or second player are wrong without their own driver. INPUT_JOYSTICK only
# opens the menu that holds the Xbox driver.
MORE_PADS = ("INPUT_JOYSTICK", "JOYSTICK_XPAD", "JOYSTICK_XPAD_FF", "JOYSTICK_XPAD_LEDS",
             "HID_NINTENDO", "NINTENDO_FF", "HID_SONY", "SONY_FF",
             "HID_STEAM", "HID_WIIMOTE", "HID_DRAGONRISE", "HID_GEMBIRD", "HID_ICADE",
             "HID_MAYFLASH", "HID_PANTHERLORD", "HID_RETRODE", "HID_SAITEK",
             "HID_SMARTJOYPLUS", "HID_XINMO")
# Keyboards and mice the DE10 kernel supports whose keys, buttons or wheel are
# wrong or missing with the generic driver.
KEYBOARDS_AND_MICE = ("HID_CORSAIR", "HID_ELECOM", "HID_HOLTEK", "HID_KEYTOUCH", "HID_KYE",
                      "HID_LENOVO", "HID_MAGICMOUSE", "HID_ORTEK", "HID_PRIMAX",
                      "HID_SPEEDLINK", "HID_SUNPLUS")
NEW_BUILD_ONLY = (*PAD_DRIVERS, *SHARE_MOUNTS, *USB_DRIVES, *MORE_PADS, *KEYBOARDS_AND_MICE)
DISABLED = ("LOCALVERSION_AUTO", "FES_DE25_DMA_KUNIT_TEST")
# All non-FPGA users of the pinned service controller, including FCS consumers
# which can select its HAL. A client reference is not an idle-transaction proof.
CONTAINMENT_EXCLUDED = ("SENSORS_SOC64", "INTEL_STRATIX10_RSU",
                        "ALTERA_SOCFPGA_FCS_HAL", "ALTERA_SOCFPGA_CONFIG",
                        "CRYPTO_DEV_INTEL_FCS", "CRYPTO_DEV_ALTERA_FCS")


# Physical memory the F2SDRAM firewall admits from the fabric, read on J8G:
# region 0 only, 0x80100000..0xbfffffff (docs/validation/
# 2026-11-01-de25-allocated-scanout/route-readonly.log, TBU2NOC_FW), less the
# vendor tree's no-map service buffer at 0x80000000..0x81ffffff. End exclusive.
WINDOW_POOL_RANGE = (0x82000000, 0xc0000000)
# Exactly one 256 MiB window. A reserved pool the page allocator never holds:
# on Kit D25 a reusable 272 MiB pool failed every 256 MiB allocation on page
# migration (#2214). The scanout allocates from the global CMA again.
WINDOW_POOL_BYTES = 0x10000000
WINDOW_POOL_ALIGNMENT = 0x400000


def window_constants(header):
    text = Path(header).read_text()
    values = {}
    for name in ("PERIPHERAL_OFFSET", "CONTROL_SPAN", "SPAN"):
        found = re.findall(r"^#define FES_DE25_HPS_WINDOW_" + name + r" (0x[0-9a-fA-F]+)U$", text, re.M)
        if len(found) != 1:
            raise ValueError("missing generated window constant: " + name)
        values[name] = int(found[0], 16)
    return values


def write_json(path, data):
    Path(path).write_text(json.dumps(data, indent=2, sort_keys=True) + "\n")


def apply_profile(kernel, profile):
    kernel, profile = Path(kernel), Path(profile)
    record = json.loads((profile / "source.json").read_text())
    if record["format"] != 1 or record["kernel_revision"] != dep.selected_lock()["revision"]:
        raise ValueError("kernel profile revision differs from locked vendor source")
    patch = profile / "permanent-suppliers.patch"
    if dep.digest(patch) != record["patch_sha256"]:
        raise ValueError("supplier patch differs from its source record")
    for name, row in record["files"].items():
        path = kernel / name
        expected = row["before_sha256"]
        if path.is_symlink() or (path.exists() if expected is None else
                                 not path.is_file() or dep.digest(path) != expected):
            raise ValueError("supplier input differs: " + name)
    for name, sha in record["unchanged_supplier_sources"].items():
        if dep.digest(kernel / name) != sha:
            raise ValueError("unchanged supplier source differs: " + name)
    dep.checked(["patch", "--batch", "--forward", "--fuzz=0", "-p1", "--input", patch.resolve()], cwd=kernel)
    for name, row in record["files"].items():
        if dep.digest(kernel / name) != row["after_sha256"]:
            raise ValueError("supplier result differs: " + name)
    return record


def owner_fragment(generated):
    """The base tree's permanent owner node and its window pool, from the generated headers."""
    header = (Path(generated) / "fes_de25_scanout.h").read_text()
    def constant(name):
        values = re.findall(r"^#define FES_DE25_SCANOUT_" + name + r" (0x[0-9a-f]+)U$", header, re.M)
        if len(values) != 1:
            raise ValueError("missing generated constant: " + name)
        return int(values[0], 16)
    address = constant("ARCHITECTURAL_LW_BASE") + constant("PERIPHERAL_OFFSET")
    window = window_constants(Path(generated) / "fes_de25_hps_window.h")
    # The owner's second reg is the HPS window's control block. Its storage
    # is a reserved pool pinned where the F2SDRAM firewall admits the fabric
    # (WINDOW_POOL_RANGE): its own compatible, so no generic handler binds it,
    # neither reusable (migration) nor no-map (the DMA API maps its pages).
    fragment = ("\n/* FES permanent owner candidate: no access until a known profile loads. */\n"
                "/ {\n\treserved-memory {\n"
                "\t\tfes_de25_window_pool: fes-window-pool {\n"
                '\t\t\tcompatible = "fes,de25-window-pool";\n'
                "\t\t\tsize = <0 0x%x>;\n"
                "\t\t\talignment = <0 0x%x>;\n"
                "\t\t\talloc-ranges = <0 0x%x 0 0x%x>;\n\t\t};\n\t};\n"
                "\tfes_de25_scanout: dma-owner@%x {\n"
                '\t\tcompatible = "fes,de25-dma";\n'
                "\t\treg = <0 0x%x 0 0x%x>, <0 0x%x 0 0x%x>;\n"
                "\t\tiommus = <&smmu %d>;\n"
                "\t\tmemory-region = <&fes_de25_window_pool>;\n"
                "\t\tfes,fpga-region = <&{/fpga-region}>;\n\t};\n};\n") % (
                    WINDOW_POOL_BYTES, WINDOW_POOL_ALIGNMENT, WINDOW_POOL_RANGE[0],
                    WINDOW_POOL_RANGE[1] - WINDOW_POOL_RANGE[0],
                    address, address, constant("CONTROL_SPAN"),
                    constant("ARCHITECTURAL_LW_BASE") + window["PERIPHERAL_OFFSET"], window["CONTROL_SPAN"],
                    constant("SMMU_STREAM_ID"))
    if WINDOW_POOL_BYTES != window["SPAN"]:
        raise ValueError("window pool is not exactly one window")
    return fragment


def integrate(kernel, source):
    record = apply_profile(kernel, source / PROFILE)
    target = kernel / dep.KERNEL_DRIVER
    shutil.copytree(source / dep.DRIVER, target)
    for name, text in {
        "drivers/misc/Kconfig": '\nsource "drivers/misc/fes-de25-dma/Kconfig"\n',
        "drivers/misc/Makefile": '\nobj-$(CONFIG_FES_DE25_DMA) += fes-de25-dma/\n',
    }.items():
        path = kernel / name
        if "fes-de25-dma" in path.read_text():
            raise ValueError("kernel already contains owner integration")
        path.write_text(path.read_text() + text)
    tree = kernel / "arch/arm64/boot/dts/intel/socfpga_agilex5_de25_nano.dts"
    tree.write_text(tree.read_text() + owner_fragment(source / dep.DRIVER / "generated"))
    return record


def static_expansion_mode(record):
    enabled = record.get("static_expansion_enabled", False)
    if (type(enabled) is not bool
            or record.get("static_expansion_contract") != (STATIC_CONTRACT if enabled else None)
            or record.get("hdmi_pr_shell_contract") != (PERSISTENT_SHELL_CONTRACT if enabled else None)):
        raise ValueError("invalid static-expansion kernel contract")
    return enabled


def containment_mode(record):
    enabled = record.get("sdm_containment_enabled", False)
    if type(enabled) is not bool:
        raise ValueError("invalid SDM containment kernel mode")
    return enabled


def verify_config(text, static_expansion=False, sdm_containment=False):
    for name in ENABLED:
        if "CONFIG_" + name + "=y\n" not in text:
            raise ValueError("required built-in setting missing: " + name)
    for name in DISABLED:
        # Invisible symbols can be absent when their dependency is disabled.
        # Any assigned value is refused; canonical false is absent or not-set.
        if re.search(r"^CONFIG_" + name + r"=", text, re.M):
            raise ValueError("forbidden configuration enabled: " + name)
    if 'CONFIG_LOCALVERSION="-fes-de25-owner"\n' not in text:
        raise ValueError("kernel release suffix differs")
    values = re.findall(r"^CONFIG_FES_DE25_STATIC_EXPANSION=(.*)$", text, re.M)
    if values != (["y"] if static_expansion else []):
        raise ValueError("kernel static-expansion configuration differs from requested mode")
    values = re.findall(r"^CONFIG_FES_DE25_SDM_CONTAINMENT=(.*)$", text, re.M)
    if values != (["y"] if sdm_containment else []):
        raise ValueError("kernel SDM containment configuration differs from requested mode")
    if sdm_containment:
        for name in CONTAINMENT_EXCLUDED:
            if re.search(r"^CONFIG_" + name + r"=", text, re.M):
                raise ValueError("SDM containment requires exclusive FPGA service: " + name)


def verify_new_build_settings(text):
    for name in NEW_BUILD_ONLY:
        if "CONFIG_" + name + "=y\n" not in text:
            raise ValueError("required built-in setting for new builds missing: " + name)


def inside(jobs, revision, static_expansion=False, sdm_containment=False):
    work, export = Path("/build"), Path("/export")
    kernel, build, sdk = work / "linux", work / "kernel-build", work / "sdk"
    dep.checked(["cp", "-a", "/kernel-input", kernel])
    profile = integrate(kernel, ROOT)
    # Compile the DTB verifier before the long kernel build. It links the exact
    # pinned libfdt implementation rather than inventing a second FDT parser.
    verifier = work / "verify-tree"
    libfdt = kernel / "scripts/dtc/libfdt"
    dep.checked(["gcc", "-std=gnu11", "-Wall", "-Wextra", "-I" + str(libfdt),
                 ROOT / PROFILE / "verify_tree.c", *sorted(libfdt.glob("*.c")), "-o", verifier])
    sdk.mkdir()
    dep.checked(["tar", "-xzf", "/image/aarch64-sdk.tar.gz", "--strip-components=1", "-C", sdk])
    dep.checked([sdk / "relocate-sdk.sh"])
    build.mkdir()
    vendor = export / "vendor.config"
    config = build / ".config"
    shutil.copyfile(vendor, config)
    change = [kernel / "scripts/config", "--file", config, "--set-str", "LOCALVERSION", "-fes-de25-owner"]
    for name in (*ENABLED, *NEW_BUILD_ONLY):
        change.extend(("--enable", name))
    for name in DISABLED:
        change.extend(("--disable", name))
    if sdm_containment:
        for name in CONTAINMENT_EXCLUDED:
            change.extend(("--disable", name))
    change.extend(("--enable" if static_expansion else "--disable", "FES_DE25_STATIC_EXPANSION"))
    change.extend(("--enable" if sdm_containment else "--disable", "FES_DE25_SDM_CONTAINMENT"))
    dep.checked(change)
    env = dict(os.environ, LC_ALL="C", TZ="UTC", KBUILD_BUILD_USER="FES",
               KBUILD_BUILD_HOST="de25-owner", KBUILD_BUILD_VERSION="1",
               KBUILD_BUILD_TIMESTAMP="2026-10-31 00:00:00 UTC")
    prefix = sdk / "bin/aarch64-buildroot-linux-gnu-"
    command = ["make", "-C", kernel, "O=" + str(build), "ARCH=arm64",
               "CROSS_COMPILE=" + str(prefix), "LOCALVERSION=", "DTC_FLAGS=-@"]
    dep.checked([*command, "olddefconfig"], env=env)
    shutil.copyfile(config, export / "configured.config")
    verify_config(config.read_text(), static_expansion, sdm_containment)
    verify_new_build_settings(config.read_text())
    dep.checked([*command, "-j" + str(jobs), "Image", DTB], env=env)
    if dep.config_from_image((build / "arch/arm64/boot/Image").read_bytes()) != config.read_bytes():
        raise ValueError("built Image configuration differs from selected configuration")
    release = subprocess.check_output([*map(str, command), "-s", "kernelrelease"], env=env, text=True).strip().splitlines()[-1]
    if release != RELEASE:
        raise ValueError("built kernel release differs")
    dtb = build / "arch/arm64/boot/dts" / DTB
    dep.checked([verifier, dtb])
    symbols = (build / "System.map").read_text()
    for name in ("fes_de25_owner_probe", "fes_de25_dma_create", "s10_probe", "of_fpga_region_probe",
                 "simple_pm_bus_probe", "hci_register_dev", "btusb_probe", "rfkill_register",
                 "uhid_misc_init", "uinput_misc_init", "ps_probe", "xpad_probe",
                 "nintendo_hid_probe", "sony_probe", "exfat_fill_super", "uas_probe",
                 "ddebug_proc_open", "ddebug_exec_queries"):
        if not re.search(r" [tT] " + name + r"(?:\.[^\s]+)?$", symbols, re.M):
            raise ValueError("required built-in symbol missing: " + name)
    files = {"Image": build / "arch/arm64/boot/Image", "kernel.config": config,
             "System.map": build / "System.map", "vmlinux.symvers": build / "vmlinux.symvers",
             "de25-owner.dtb": dtb}
    result = {"format": 1, "classification": "unbooted opt-in permanent-owner kernel preparation",
              "fes_revision": revision, "kernel": dep.selected_lock(), "release": release,
              "suppliers": profile, "candidate_enabled": True, "normal_runtime_admission": "closed",
              "static_expansion_enabled": static_expansion,
              "sdm_containment_enabled": sdm_containment,
              "hardware_acceptance": "not-run", "modules": "FPGA/owner and USB Bluetooth/HID built-in; no vendor modules reused",
              "compiler": subprocess.check_output([str(prefix) + "gcc", "--version"], text=True).splitlines()[0], "files": {}}
    if static_expansion:
        result["static_expansion_contract"] = STATIC_CONTRACT
        result["hdmi_pr_shell_contract"] = PERSISTENT_SHELL_CONTRACT
    for name, path in files.items():
        shutil.copyfile(path, export / name)
        result["files"][name] = {"sha256": dep.digest(export / name), "size": path.stat().st_size}
    (export / "config.diff").write_text("".join(difflib.unified_diff(vendor.read_text().splitlines(True),
        config.read_text().splitlines(True), fromfile="locked-vendor.config", tofile="owner-candidate.config")))
    write_json(export / "kernel-build.json", result)
    print("DE25_PERMANENT_OWNER_KERNEL_BUILD_PASS", flush=True)


def run_container(argv, runtime, name, output, cap):
    if subprocess.run([runtime, "container", "inspect", name], stdout=subprocess.DEVNULL,
                      stderr=subprocess.DEVNULL).returncode == 0:
        raise ValueError("owned container name already exists; inspect the existing job")
    started = time.monotonic()
    child = subprocess.Popen(list(map(str, argv)))
    while True:
        code = child.poll()
        state = "running" if code is None else ("passed" if code == 0 else "failed")
        record = {"state": state, "container": name, "pid": child.pid, "time_cap_seconds": cap,
                  "elapsed_seconds": round(time.monotonic() - started, 1),
                  "heartbeat_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(), "returncode": code}
        write_json(output / "build-job.json", record)
        print(json.dumps(record), flush=True)
        if code is not None:
            if code:
                raise ValueError("candidate kernel build failed")
            return
        try:
            child.wait(timeout=min(30, max(.01, cap - (time.monotonic() - started))))
        except subprocess.TimeoutExpired:
            if time.monotonic() - started < cap:
                continue
            subprocess.run([runtime, "stop", "--time", "10", name], timeout=30, check=True)
            child.wait(timeout=30)
            record.update(state="timed-out", returncode=124)
            write_json(output / "build-job.json", record)
            raise ValueError("candidate kernel build reached its time cap")


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cache", type=Path, required=False)
    parser.add_argument("--image-output", type=Path)
    parser.add_argument("--output", type=Path)
    parser.add_argument("--jobs", type=int, default=8)
    parser.add_argument("--time-cap", type=int, default=7200)
    parser.add_argument("--container-runtime", default="docker")
    parser.add_argument(
        "--static-expansion",
        action=argparse.BooleanOptionalAction,
        default=True,
        help="enable CONFIG_FES_DE25_STATIC_EXPANSION and the de25-hdmi-pr-shell-v1 contract (default: enabled; pass --no-static-expansion to disable)",
    )
    parser.add_argument("--sdm-containment", action="store_true",
                        help="prepare the unqualified kernel-epoch SDM stream block; no reset or buffer-reuse authority")
    parser.add_argument("--inside", help=argparse.SUPPRESS)
    args = parser.parse_args(argv)
    if not 1 <= args.jobs <= 16 or not 60 <= args.time_cap <= 7200:
        parser.error("jobs must be 1..16 and time cap 60..7200 seconds")
    try:
        if args.inside:
            if ROOT != Path("/src") or not re.fullmatch(r"[a-f0-9]{40}", args.inside):
                raise ValueError("internal build requires isolated committed source")
            inside(args.jobs, args.inside, args.static_expansion, args.sdm_containment)
            return 0
        if not all((args.cache, args.image_output, args.output)):
            parser.error("--cache, --image-output and a new --output are required")
        lock = dep.selected_lock()
        cache = dep.fetch_kernel(args.cache, lock)
        lane = dep.image_builder()
        revision, source = lane.snapshot()
        output, image = args.output.resolve(), args.image_output.resolve()
        if output == image or output in image.parents or image in output.parents:
            raise ValueError("kernel output and image inputs must be separate")
        if shutil.disk_usage(output.parent).free < 30 << 30:
            raise ValueError("kernel build requires at least 30 GiB free")
        output.mkdir(parents=True, exist_ok=False)
        if dep.digest(image / "aarch64-sdk.tar.gz") != lock["sdk_sha256"]:
            raise ValueError("SDK differs from locked producer")
        vendor_image = image / "vendor-boot/Image"
        if dep.digest(vendor_image) != lock["vendor_image_sha256"]:
            raise ValueError("vendor Image differs from lock")
        config = dep.config_from_image(vendor_image.read_bytes())
        if hashlib.sha256(config).hexdigest() != lock["vendor_config_sha256"]:
            raise ValueError("vendor configuration differs from lock")
        (output / "vendor.config").write_bytes(config)
        kernel = output / "kernel-input"
        dep.extract_kernel(cache, lock["revision"], kernel)
        volume = "fes-de25-owner-kernel-" + hashlib.sha256(str(output).encode()).hexdigest()[:16]
        builder = dep.locked_builder(args.container_runtime, lock, volume)
        write_json(output / "inputs.json", {"fes_revision": revision, "kernel": lock,
            "builder_execution_reference": builder,
            "static_expansion_enabled": args.static_expansion,
            "sdm_containment_enabled": args.sdm_containment,
            "source_sha256": sources.source_digests(source),
            "runner_sha256": dep.digest(source / "scripts/de25_kernel_platform.py")})
        name = volume
        command = [args.container_runtime, "run", "--rm", "--name", name, "--network", "none",
                   "--platform", "linux/amd64", "--user", f"{os.getuid()}:{os.getgid()}", "--ulimit", "core=0:0",
                   "--volume", f"{source}:/src:ro", "--volume", f"{image}:/image:ro",
                   "--volume", f"{kernel}:/kernel-input:ro", "--mount",
                   f"type=volume,src={volume},dst=/build,volume-nocopy",
                   "--volume", f"{output}:/export", builder, "python3", "/src/scripts/de25_kernel_platform.py",
                   "--inside", revision, "--jobs", args.jobs,
                   "--static-expansion" if args.static_expansion else "--no-static-expansion",
                   *(["--sdm-containment"] if args.sdm_containment else [])]
        run_container(command, args.container_runtime, name, output, args.time_cap)
        return 0
    except (OSError, ValueError, KeyError, subprocess.SubprocessError) as error:
        parser.exit(1, "de25-kernel-platform: " + str(error) + "\n")


if __name__ == "__main__":
    raise SystemExit(main())
