#!/usr/bin/env python3
"""Assemble a vendor U-Boot FIT around a locally built experimental BL31.

This produces files only. It does not program flash, alter media, or supply
an EL1 handoff for the native runtime.
"""
import argparse
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import sys
import re
import shutil
import subprocess
import tarfile
import zlib

import build_terasic
import prepare_tfa

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from experiment import require_experiment
UBOOT_REVISION = "d0f8813fd6bf8191d49c8b8d2035ffd2ae10c413"


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def git(repo, *args):
    return subprocess.check_output(["git", "-C", str(repo), *args],
                                   env=dict(os.environ, GIT_OPTIONAL_LOCKS="0", GIT_NO_LAZY_FETCH="1"))


def private_path(path):
    path = path.absolute()
    return (".." not in path.parts and path.is_relative_to(ROOT / "out") and
            not any(p.is_symlink() for p in (path, *path.parents)))


def checked_bl31(bl31_build, cold_profile=None, *, require_sdm_trng=False, jitter_mode=None):
    receipt_path = bl31_build / "result.json"
    component = bl31_build / "source/build/agilex5/release/bl31.bin"
    elf = bl31_build / "source/build/agilex5/release/bl31/bl31.elf"
    if any(p.is_symlink() for p in (receipt_path, component, elf, *elf.parents)):
        raise ValueError("BL31 component or receipt is a symlink")
    receipt_bytes = receipt_path.read_bytes()
    receipt = json.loads(receipt_bytes)
    if cold_profile is None:
        if receipt.get("bridge_mode") != "strict":
            raise ValueError("U-Boot packaging requires the strict bridge mode; owned-unready is a firmware component only")
    else:
        want_workers = bool(cold_profile.get('worker_cpus', False))
        binding = receipt.get('owned_bridge_binding', {})
        if (receipt.get('bridge_mode')!='owned-cold-serial' or receipt.get('native_boot_profile')!=cold_profile or
                binding.get('boot_proof_installed') is not True or
                binding.get('secondary_release_locked') is not (not want_workers) or
                bool(binding.get('worker_cpus', False)) is not want_workers):
            raise ValueError('native boot requires the matched owned cold serial SPL/BL31 profile')
    blob = component.read_bytes()
    image_elf = elf.read_bytes()
    if (receipt.get("status") != "built" or receipt.get("reference_revision") != prepare_tfa.TERASIC_REVISION or
            receipt.get("reference_git_blob") != prepare_tfa.TERASIC_BLOB or
            receipt.get("reset_reference_git_blob") != prepare_tfa.TERASIC_RESET_BLOB or not blob or
            receipt.get("bl31_bin_size") != len(blob) or receipt.get("bl31_bin_sha256") != hashlib.sha256(blob).hexdigest() or
            receipt.get("bl31_elf_sha256") != hashlib.sha256(image_elf).hexdigest()):
        raise ValueError("BL31 component differs from its pinned vendor build receipt")
    if jitter_mode or "cpu_jitter" in receipt:
        import nano_boot_jitter
        binding = receipt.get("cpu_jitter")
        if (require_sdm_trng or "boot_entropy" in receipt or not isinstance(binding, dict) or
                jitter_mode != binding.get("mode") or not cold_profile or not cold_profile.get("firmware_mmu") or
                binding != nano_boot_jitter.verify(bl31_build / "source", image_elf, jitter_mode, binding.get("installed"))):
            raise ValueError("matched CPU jitter firmware and explicit mode required")
    if require_sdm_trng or "boot_entropy" in receipt:
        import nano_trng
        binding = receipt.get("boot_entropy")
        if (not isinstance(binding, dict) or not cold_profile or not cold_profile.get("sdm_input_transfer")
                or binding != nano_trng.verify(image_elf, bl31_build / "source", binding.get("installed"),
                                           after_menu=bool(cold_profile and cold_profile.get("mac_c64_scope_supplier")))):
            raise ValueError("matched SDM entropy component required")
    ram = build_terasic.nano_firmware_ram.checked(cold_profile)
    entry, segments = build_terasic.bl31_load_segments(image_elf,firmware_ram=ram,
        cold_chain=cold_profile['chain_sha256'] if ram else None)
    if ram is not None:
        binding=receipt.get('owned_bridge_binding',{}).get('firmware_ram')
        if not isinstance(binding,dict) or binding.get('contract')!=ram or binding.get('chain_sha256')!=cold_profile['chain_sha256']:
            raise ValueError('matched early EL3 memory reservation binding required')
        build_terasic.nano_firmware_ram.verify_installed(bl31_build/'source',binding)
    import nano_firmware_mmu
    if nano_firmware_mmu.checked(cold_profile) is not None:
        binding=receipt.get('owned_bridge_binding',{}).get('firmware_mmu')
        if binding is None:raise ValueError('selected MMU install binding missing')
        nano_firmware_mmu.verify_installed(bl31_build/'source',binding)
        proof=nano_firmware_mmu.verify_live_image(image_elf,cold_profile['chain_sha256'],worker_cpus=bool(cold_profile.get('worker_cpus', False)))
        if receipt.get('firmware_mmu_proof')!=proof:raise ValueError('selected MMU ELF proof differs')
    import nano_capability_profile
    nano_capability_profile.verify_installed(bl31_build/"source",receipt.get("owned_bridge_binding",{}).get("capability_observation"),cold_profile)
    import nano_sdm_fault_profile
    nano_sdm_fault_profile.verify_installed(bl31_build/"source",receipt.get("owned_bridge_binding",{}).get("sdm_fault64"),cold_profile)
    if receipt.get("sdm_fault64_proof")!=nano_sdm_fault_profile.verify_image(image_elf,cold_profile):
        raise ValueError("fault64 ELF proof differs")
    import nano_sdm_input_profile
    nano_sdm_input_profile.verify_installed(bl31_build/"source",receipt.get("owned_bridge_binding",{}).get("sdm_input_transfer"),cold_profile)
    if receipt.get("sdm_input_proof")!=nano_sdm_input_profile.verify_image(image_elf,cold_profile):
        raise ValueError("SDM input transfer ELF proof differs")
    import nano_sdm_probe_profile
    nano_sdm_probe_profile.verify_installed(bl31_build/"source",receipt.get("owned_bridge_binding",{}).get("sdm_arm_probe"),cold_profile)
    if receipt.get("sdm_arm_probe_proof")!=nano_sdm_probe_profile.verify_image(image_elf,cold_profile):
        raise ValueError("SDM arm ELF proof differs")
    if receipt.get("capability_observation_proof")!=nano_capability_profile.verify_image(image_elf,cold_profile):
        raise ValueError("capability ELF proof differs")
    if receipt.get("bl31_entry") != entry or receipt.get("bl31_load_segments") != [list(s) for s in segments]:
        raise ValueError("BL31 ELF memory ranges differ from its receipt")
    sources = (HERE / "build_terasic.py", HERE / "prepare_tfa.py", HERE / "generated/fes_embedded_control.hpp",
               prepare_tfa.DIAG_HEADER, prepare_tfa.DIAG_HELPERS,
               HERE/'nano_firmware_ram.py',HERE/'nano_firmware_entry.inc',HERE/'nano_firmware_ram.h')
    if any(receipt.get("producer_sources", {}).get(str(p.relative_to(ROOT))) != sha(p) for p in sources):
        raise ValueError("BL31 producer sources differ from its receipt")
    if cold_profile is not None:
        header_text = (bl31_build / 'source/plat/intel/soc/common/include/fes_nano_cold_profile.h').read_text()
        want_dma = '#define FES_NANO_SD_DMA ' + str(int(bool(cold_profile.get('sd_dma', False)))) + '\n'
        if want_dma not in header_text:
            raise ValueError('BL31 header differs from expected FES_NANO_SD_DMA selection')
        want_shared_sd = bool(cold_profile.get('sd_shared', False))
        want_shared_sd_line = '#define FES_NANO_SD_SHARED ' + str(int(want_shared_sd)) + '\n'
        if want_shared_sd_line not in header_text:
            raise ValueError('BL31 header differs from expected FES_NANO_SD_SHARED selection')
        want_workers = bool(cold_profile.get('worker_cpus', False))
        want_workers_line = '#define FES_NANO_WORKER_CPUS ' + str(int(want_workers)) + '\n'
        if want_workers_line not in header_text:
            raise ValueError('BL31 header differs from expected FES_NANO_WORKER_CPUS selection')
        syms = build_terasic.nano_firmware_ram.symbols(image_elf)
        if cold_profile.get('sd_dma', False) and 'fes_nano_sd_platform_enable_dma' not in syms:
            raise ValueError('selected SD DMA BL31 is missing fes_nano_sd_platform_enable_dma')
        if want_shared_sd and 'fes_nano_sd_init_shared' not in syms:
            raise ValueError('selected shared-SD BL31 is missing fes_nano_sd_init_shared')
        has_worker_admit = 'fes_nano_platform_worker_cpu_on_admit' in syms
        if want_workers and not has_worker_admit:
            raise ValueError('selected worker-CPU BL31 is missing fes_nano_platform_worker_cpu_on_admit')
        if not want_workers and has_worker_admit:
            raise ValueError('non-worker BL31 unexpectedly exports fes_nano_platform_worker_cpu_on_admit')
        if any(sha(ROOT/name)!=expected for name,expected in receipt['producer_sources'].items()):
            raise ValueError('cold BL31 producer sources differ')
        sources=tuple(ROOT/name for name in receipt['producer_sources'])
    return receipt_path, receipt_bytes, receipt, component, blob, sources, elf, image_elf, segments


def check_uboot_load(segments, size):
    """Check the initial U-Boot FIT payload against BL31's live ELF ranges."""
    start = 0x80200000
    if not size or start + size > 0xc0000000:
        raise ValueError("U-Boot load is outside the Nano's 1 GiB DRAM window")
    if any(start < end and begin < start + size for begin, end in segments):
        raise ValueError("U-Boot FIT payload overlaps BL31 loaded memory")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--reference-repo", required=True, type=Path)
    parser.add_argument("--bl31-build", type=Path,
                        help="completed build_terasic.py output in this worktree (required unless --dualboot-selector)")
    parser.add_argument("--cross-prefix", required=True)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--jobs", type=int, default=2)
    parser.add_argument("--dualboot-selector", action="store_true",
                        help="build Zero-QSPI Dual-Boot Selector U-Boot FIT wrapping --trampoline-build")
    parser.add_argument("--trampoline-build", type=Path,
                        help="completed dualboot trampoline build output under out/ (requires --dualboot-selector)")
    entropy = parser.add_mutually_exclusive_group()
    entropy.add_argument("--nano-sdm-trng", action="store_true", help="require the linked hardware boot entropy service in the selected BL31")
    entropy.add_argument("--nano-jitter", choices=("capture", "seed"),
                         help="measure CPU timing jitter or supply conditioned bytes at the verified EL3 handoff")
    parser.add_argument("--native-entry-build", type=Path,
                        help="bind the dedicated serial-only Nano handoff to this entry image")
    parser.add_argument("--native-autoboot", action="store_true",
                        help="start the selected paired native launcher after a two-second UART abort window")
    parser.add_argument("--nano-firmware-ocram", action="store_true",
                        help="require the selected matched SPL/EL3/native OCRAM reservation")
    parser.add_argument("--network-recovery", action="store_true",
                        help="separate vendor Ethernet/TFTP and SD-writing recovery loader; manual prompt only")
    parser.add_argument("--recovery-reset-nonce",
                        help="explicit 128-bit nonce for a separate read-only recovery SPL reset-entry witness")
    parser.add_argument("--network-return-trace", action="store_true",
                        help="explicit recovery-only bounded return observations; separate diagnostic artifact")
    parser.add_argument("--nano-firmware-mmu", action="store_true", help="selected late EL3 private-cache profile and writeback diagnostic")
    parser.add_argument("--nano-capability-observe",action="store_true",help="explicit read-only capability diagnostic in the matched cold chain")
    parser.add_argument("--nano-sdm-arm-probe",action="store_true",help="terminal first-configuration SMMU arm-and-park diagnostic; submits no SDM data")
    parser.add_argument("--nano-sdm-fault64",action="store_true",help="explicit one-DATA-64 bounded fault capture; terminal diagnostic only")
    parser.add_argument("--nano-sdm-input-transfer",action="store_true",help="full verified source transfer, terminal before activation; retained diagnostic")
    parser.add_argument("--nano-sdm-source-rearm",action="store_true",help="explicit matched repeated-load source-release/rearm prototype; requires --nano-sdm-input-transfer")
    parser.add_argument("--nano-mac-table-trial",action="store_true",help="under the secure retirement lock, verify an inactive MAC table and restore the SDM base")
    parser.add_argument("--nano-mac-coexistence-trial",action="store_true",help="check private NS translation across a real Secure MENU display under MAC reset")
    parser.add_argument("--nano-mac-c64-scope-supplier",action="store_true",
                        help="add a read-only, sealed C64 control scope to the matched MENU MAC")
    parser.add_argument("--nano-mac-menu-supplier",action="store_true",help="attach the matched private MAC lease only after a real published MENU frame")
    parser.add_argument("--nano-mac-handoff",action="store_true",help="verify retained SDM boundaries for a prospective MAC domain; requires source rearm and PIO SD")
    parser.add_argument("--nano-sdm-source-recovery",action="store_true",help="explicit completed-source terminal cold-reset diagnostic; requires source rearm")
    parser.add_argument("--nano-worker-cpus",action="store_true",help="require the matched secondary worker CPU policy in BL31")
    parser.add_argument("--nano-shared-sd",action="store_true",help="require the matched concurrent PIO SD policy in BL31")
    parser.add_argument("--nano-pr-shell",action="store_true",help="require persistent HDMI+PR shell support in BL31")
    args = parser.parse_args()
    if args.dualboot_selector:
        if args.trampoline_build is None or args.bl31_build is not None or args.native_entry_build is not None or args.network_recovery or args.native_autoboot or args.nano_sdm_trng or args.nano_jitter:
            parser.error("dualboot selector requires --trampoline-build and is separate from BL31/native/recovery builds")
    else:
        if args.trampoline_build is not None:
            parser.error("--trampoline-build requires --dualboot-selector")
        if args.bl31_build is None:
            parser.error("--bl31-build is required unless --dualboot-selector is set")
    if args.nano_jitter and not (args.nano_firmware_mmu and args.nano_sdm_input_transfer):
        parser.error("CPU jitter requires the matched secure MMU and launcher handoff")
    if args.nano_mac_table_trial and not args.nano_mac_handoff:parser.error("table trial requires explicit MAC handoff")
    if args.nano_mac_coexistence_trial and not args.nano_mac_table_trial:parser.error("coexistence trial requires explicit MAC table trial")
    if args.nano_mac_c64_scope_supplier and not args.nano_mac_menu_supplier:
        parser.error("C64 MAC scope requires the matched MENU supplier")
    if args.nano_mac_menu_supplier and not args.nano_mac_coexistence_trial:parser.error("MENU MAC supplier requires explicit coexistence trial")
    if args.nano_mac_handoff and not args.nano_sdm_source_rearm:parser.error("MAC handoff requires explicit source rearm")
    if args.nano_sdm_source_recovery and not args.nano_sdm_source_rearm:parser.error("terminal cold recovery requires explicit source rearm")
    if args.nano_sdm_source_rearm and not args.nano_sdm_input_transfer:parser.error("source rearm requires selected SDM input transfer")
    if args.nano_sdm_input_transfer and (args.nano_sdm_fault64 or args.nano_sdm_arm_probe):parser.error("SDM diagnostic modes are mutually exclusive")
    if args.nano_sdm_input_transfer and (args.native_entry_build is None or not args.nano_firmware_mmu or not args.nano_capability_observe):
        parser.error("SDM input transfer requires the complete mapped capability diagnostic")
    if args.nano_sdm_fault64 and args.nano_sdm_arm_probe:parser.error("fault64 and arm-only modes are mutually exclusive")
    if args.nano_sdm_fault64 and (args.native_entry_build is None or not args.nano_firmware_mmu or not args.nano_capability_observe):
        parser.error("fault64 requires the matched mapped capability diagnostic")
    if args.nano_sdm_arm_probe and (args.native_entry_build is None or not args.nano_firmware_mmu or not args.nano_capability_observe):
        parser.error("SDM arm probe requires the matched mapped capability diagnostic")
    if args.nano_capability_observe and (args.native_entry_build is None or not args.nano_firmware_mmu):
        parser.error("capability observation requires the matched cold entry and firmware MMU")
    if args.native_autoboot and args.native_entry_build is None:
        parser.error('native autoboot requires --native-entry-build')
    if args.nano_firmware_mmu and not args.nano_firmware_ocram:
        parser.error("firmware MMU requires --nano-firmware-ocram")
    if args.recovery_reset_nonce is not None:
        if not args.network_recovery or args.network_return_trace:
            parser.error("reset-entry witness requires the separate plain network recovery profile")
        spec=importlib.util.spec_from_file_location('fes_recovery_reset_probe',HERE.parent/'nano/recovery_reset_probe.py')
        reset_probe=importlib.util.module_from_spec(spec);spec.loader.exec_module(reset_probe)
        try: reset_probe.checked_nonce(args.recovery_reset_nonce)
        except ValueError as error: parser.error(str(error))
    if args.network_return_trace and not args.network_recovery:
        parser.error("network return observations require the separate network recovery profile")
    if args.network_recovery and args.native_entry_build is not None:
        parser.error("network recovery and native handoff are separate boot profiles")
    if args.nano_firmware_ocram and args.native_entry_build is None:
        parser.error('OCRAM firmware requires the exact cold native entry')
    if args.nano_worker_cpus and args.native_entry_build is None:
        parser.error('worker CPUs require --native-entry-build')
    if args.nano_shared_sd and args.native_entry_build is None:
        parser.error('shared SD requires --native-entry-build')
    if args.nano_pr_shell and not (args.nano_mac_menu_supplier and args.nano_shared_sd):
        parser.error('PR shell requires --nano-mac-menu-supplier and --nano-shared-sd')
    repo = args.reference_repo.resolve()
    output = args.output.absolute()
    if not private_path(output) or output.exists():
        parser.error("output must be a fresh private path under this worktree's out/")
    if not Path(args.cross_prefix).is_absolute() or not args.cross_prefix.endswith("-") or not 1 <= args.jobs <= 16:
        parser.error("cross prefix must be absolute and end in '-'; jobs must be 1..16")
    cold_profile=None
    trampoline_build = None
    trampoline_receipt = None
    trampoline_receipt_path = None
    trampoline_receipt_bytes = None
    if args.dualboot_selector:
        trampoline_build = args.trampoline_build.absolute()
        if not private_path(trampoline_build) or not trampoline_build.is_dir():
            parser.error("trampoline build must be a private directory under out/")
        trampoline_receipt_path = trampoline_build / "result.json"
        component = trampoline_build / "dualboot-trampoline.bin"
        elf = trampoline_build / "dualboot-trampoline.elf"
        if any(p.is_symlink() for p in (trampoline_receipt_path, component, elf)):
            raise ValueError("trampoline artifact is a symlink")
        trampoline_receipt_bytes = trampoline_receipt_path.read_bytes()
        trampoline_receipt = json.loads(trampoline_receipt_bytes)
        blob = component.read_bytes()
        image_elf = elf.read_bytes()
        if (trampoline_receipt.get("status") != "built" or
                trampoline_receipt.get("scope") != "fes-dualboot-trampoline-v1" or
                not blob or trampoline_receipt.get("trampoline_bin_size") != len(blob) or
                trampoline_receipt.get("trampoline_bin_sha256") != hashlib.sha256(blob).hexdigest() or
                trampoline_receipt.get("trampoline_elf_sha256") != hashlib.sha256(image_elf).hexdigest()):
            raise ValueError("trampoline receipt differs from selected artifacts")
        receipt_path = trampoline_receipt_path
        receipt_bytes = trampoline_receipt_bytes
        receipt = {"bridge_mode": "dualboot-trampoline"}
        sources = tuple(ROOT / name for name in trampoline_receipt["sources"])
        if any(sha(p) != expected for p, expected in zip(sources, trampoline_receipt["sources"].values())):
            raise ValueError("trampoline sources changed")
        segments = [[0x40000, 0x4C000]]
    else:
        bl31_build = args.bl31_build.absolute()
        if not private_path(bl31_build) or not bl31_build.is_dir():
            parser.error("BL31 build must be a private path under this worktree's out/")
        if args.native_entry_build is not None:
            spec=importlib.util.spec_from_file_location('fes_nano_cold_profile',HERE.parent/'nano/cold_profile.py')
            cold=importlib.util.module_from_spec(spec);spec.loader.exec_module(cold)
            cold_profile=cold.make(args.native_entry_build.absolute(),firmware_ram=args.nano_firmware_ocram,firmware_mmu=args.nano_firmware_mmu,capability_observe=args.nano_capability_observe,sdm_arm_probe=args.nano_sdm_arm_probe,sdm_fault64=args.nano_sdm_fault64,sdm_input_transfer=args.nano_sdm_input_transfer,sdm_source_rearm=args.nano_sdm_source_rearm,sdm_source_recovery=args.nano_sdm_source_recovery,mac_handoff=args.nano_mac_handoff,mac_table_trial=args.nano_mac_table_trial,mac_coexistence_trial=args.nano_mac_coexistence_trial,mac_menu_supplier=args.nano_mac_menu_supplier,mac_c64_scope_supplier=args.nano_mac_c64_scope_supplier,worker_cpus=args.nano_worker_cpus,shared_sd=args.nano_shared_sd,pr_shell=args.nano_pr_shell)
        receipt_path, receipt_bytes, receipt, component, blob, sources, elf, image_elf, segments = checked_bl31(bl31_build,cold_profile,require_sdm_trng=args.nano_sdm_trng, jitter_mode=args.nano_jitter)
    revision = git(repo, "rev-parse", "--verify", "HEAD^{commit}").decode().strip()
    if revision != UBOOT_REVISION or git(repo, "status", "--porcelain", "--untracked-files=all"):
        raise ValueError("Terasic U-Boot checkout must be clean and at the pinned revision")
    epoch = git(repo, "show", "-s", "--format=%ct", revision).decode().strip()
    if not epoch.isdigit():
        raise ValueError("invalid source timestamp")
    env = {key: os.environ[key] for key in ("PATH", "LD_LIBRARY_PATH", "PYTHONPATH", "SWIG_LIB", "TMPDIR") if key in os.environ}
    env.update(LC_ALL="C", SOURCE_DATE_EPOCH=epoch)
    tools = {}
    for name in ("gcc", "ld", "as", "ar", "objcopy", "objdump", "readelf", "nm"):
        path = Path(args.cross_prefix + name).resolve()
        if not path.is_file() or not os.access(path, os.X_OK):
            raise ValueError("missing executable cross tool " + name)
        tools[name] = {"path": str(path), "sha256": sha(path)}
    make = Path(shutil.which("make", path=env.get("PATH")) or "").resolve()
    if not make.is_file():
        raise ValueError("missing make")
    tools["make"] = {"path": str(make), "sha256": sha(make)}
    for name in ("python3", "dtc", "fdtget", "swig", "bison", "flex", "gcc"):
        path = Path(shutil.which(name, path=env.get("PATH")) or "").resolve()
        if not path.is_file():
            raise ValueError("missing host build tool " + name)
        tools["host_" + name] = {"path": str(path), "sha256": sha(path)}
    for name, option in (("cc1", "-print-prog-name=cc1"), ("libgcc", "-print-libgcc-file-name")):
        path = Path(subprocess.check_output([args.cross_prefix + "gcc", option], env=env, text=True).strip()).resolve()
        if not path.is_file():
            raise ValueError("missing compiler component " + name)
        tools[name] = {"path": str(path), "sha256": sha(path)}
    compiler_version = subprocess.check_output([args.cross_prefix + "gcc", "-v"], env=env, stderr=subprocess.STDOUT, text=True)
    actual_gcc = re.findall(r"(?m)^COLLECT_GCC=(.+)$", compiler_version)
    if len(actual_gcc) != 1 or not Path(actual_gcc[0]).is_file():
        raise ValueError("cannot identify underlying cross compiler")
    actual = Path(actual_gcc[0]).resolve()
    tools["gcc_binary"] = {"path": str(actual), "sha256": sha(actual)}
    producer_hash = sha(Path(__file__).resolve())
    require_experiment()
    output.mkdir(parents=True)
    build = output / "build"
    build.mkdir()
    (build / "bl31.bin").write_bytes(blob)
    native = None
    recovery = None
    recovery_hash = None
    recovery_sources = None
    return_trace = None
    return_sources = None
    reset_entry_probe = None
    if args.network_recovery:
        recovery_path = HERE.parent / "nano/recovery.py"
        spec = importlib.util.spec_from_file_location("fes_nano_recovery", recovery_path)
        recovery = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(recovery)
        recovery_hash = sha(recovery_path)
        if args.network_return_trace:
            return_trace_path = HERE.parent / 'nano/recovery_return_trace.py'
            spec = importlib.util.spec_from_file_location('fes_nano_recovery_return_trace', return_trace_path)
            return_trace = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(return_trace)
            return_trace_hash = sha(return_trace_path)
    selector = None
    selector_info = None
    if args.dualboot_selector:
        trampoline_build_mod = importlib.util.spec_from_file_location(
            "fes_dualboot_trampoline_build",
            HERE.parent / "dualboot/trampoline/build.py",
        )
        tmod = importlib.util.module_from_spec(trampoline_build_mod)
        trampoline_build_mod.loader.exec_module(tmod)
        tmod.verify_elf(Path(tools["readelf"]["path"]), elf)
        sel_spec = importlib.util.spec_from_file_location(
            "fes_dualboot_selector_prep",
            HERE.parent / "dualboot/uboot/prepare_selector.py",
        )
        selector = importlib.util.module_from_spec(sel_spec)
        sel_spec.loader.exec_module(selector)
    build_repo = repo
    if args.native_entry_build is not None or recovery is not None or selector is not None:
        build_repo = output / "source"
        build_repo.mkdir()
        with tarfile.open(fileobj=io.BytesIO(git(repo, "archive", revision))) as archive:
            archive.extractall(build_repo, filter="data")
    if selector is not None:
        selector_info = selector.prepare(build_repo, hashlib.sha256(blob).hexdigest(), len(blob))
    if recovery is not None:
        recovery_sources = recovery.prepare_phy_sources(build_repo)
        if args.recovery_reset_nonce is not None:
            reset_entry_probe = reset_probe.prepare(build_repo,args.recovery_reset_nonce)
        if return_trace is not None:
            return_sources = return_trace.prepare(build_repo)
    if args.native_entry_build is not None:
        entry_build = args.native_entry_build.absolute()
        if not private_path(entry_build):
            raise ValueError("native entry must be a private build under out/")
        spec = importlib.util.spec_from_file_location("fes_nano_prepare", HERE.parent / "nano/prepare_uboot.py")
        nano_prepare = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(nano_prepare)
        native = nano_prepare.prepare(build_repo, entry_build, hashlib.sha256(blob).hexdigest(), len(blob),firmware_ram=args.nano_firmware_ocram,firmware_mmu=args.nano_firmware_mmu,autoboot=args.native_autoboot,capability_observe=args.nano_capability_observe,sdm_arm_probe=args.nano_sdm_arm_probe,sdm_fault64=args.nano_sdm_fault64,sdm_input_transfer=args.nano_sdm_input_transfer,sdm_source_rearm=args.nano_sdm_source_rearm,sdm_source_recovery=args.nano_sdm_source_recovery,mac_handoff=args.nano_mac_handoff,mac_table_trial=args.nano_mac_table_trial,mac_coexistence_trial=args.nano_mac_coexistence_trial,mac_menu_supplier=args.nano_mac_menu_supplier,mac_c64_scope_supplier=args.nano_mac_c64_scope_supplier,worker_cpus=args.nano_worker_cpus,shared_sd=args.nano_shared_sd,pr_shell=args.nano_pr_shell)
        if native['cold_boot_profile']!=cold_profile: raise ValueError('SPL and BL31 cold chain differ')
        (build/'fes-entry.img').write_bytes((entry_build/'entry.img').read_bytes())
    commands = []
    def run(label, argv):
        argv = [str(x) for x in argv]
        commands.append(argv)
        with (output / (label + ".log")).open("wb") as log:
            subprocess.run(argv, cwd=ROOT, env=env, stdout=log, stderr=subprocess.STDOUT, check=True)
    base = [make, "-C", build_repo, "O=" + str(build), "CROSS_COMPILE=" + args.cross_prefix]
    run("defconfig", [*base, "socfpga_agilex5_de25_nano_defconfig"])
    if selector is not None:
        configure = [build_repo / "scripts/config", "--file", build / ".config"]
        for name in selector.DISABLE:
            run("selector-disable-" + name, [*configure, "-d", name])
        for name in selector.ENABLE:
            run("selector-enable-" + name, [*configure, "-e", name])
        run("selector-bootcmd", [*configure, "--set-str", "BOOTCOMMAND", "fesdualboot"])
        run("selector-bootdelay", [*configure, "--set-val", "BOOTDELAY", "0"])
        run("selector-localversion", [*configure, "--set-str", "LOCALVERSION", "-fes-dualboot"])
        run("selector-olddefconfig", [*base, "olddefconfig"])
    if recovery is not None:
        configure = [build_repo / "scripts/config", "--file", build / ".config"]
        for name in recovery.DISABLE:
            run("recovery-disable-" + name, [*configure, "-d", name])
        for name in recovery.ENABLE:
            run("recovery-enable-" + name, [*configure, "-e", name])
        run("recovery-bootcmd", [*configure, "--set-str", "BOOTCOMMAND", ""])
        run("recovery-bootdelay", [*configure, "--set-val", "BOOTDELAY", "-1"])
        run("recovery-localversion", [*configure, "--set-str", "LOCALVERSION", recovery.LOCALVERSION])
        run("recovery-olddefconfig", [*base, "olddefconfig"])
    if native is not None:
        configure = [build_repo / "scripts/config", "--file", build / ".config"]
        for name in nano_prepare.DISABLE:
            run("config-disable-" + name, [*configure, "-d", name])
        for name in nano_prepare.ENABLE:
            run("config-enable-" + name, [*configure, "-e", name])
        run("config-bootcmd", [*configure, "--set-str", "BOOTCOMMAND", "fesboot"])
        run("config-bootdelay", [*configure, "--set-val", "BOOTDELAY", str(native['startup']['bootdelay'])])
        run("config-localversion", [*configure, "--set-str", "LOCALVERSION", "-fes-nano-" + native["build_id"]])
        run('config-experimental-fit',[*configure,'--set-str','SPL_FS_LOAD_PAYLOAD_NAME',cold.EXPERIMENTAL_FILE])
        run("olddefconfig", [*base, "olddefconfig"])
    config = (build / ".config").read_text()
    if selector is not None and (any("CONFIG_" + name + "=y\n" in config for name in selector.DISABLE) or
                                 any("CONFIG_" + name + "=y\n" not in config for name in selector.ENABLE) or
                                 'CONFIG_BOOTCOMMAND="fesdualboot"\n' not in config):
        enabled = [name for name in selector.DISABLE if 'CONFIG_' + name + '=y\n' in config]
        missing = [name for name in selector.ENABLE if 'CONFIG_' + name + '=y\n' not in config]
        raise ValueError("dualboot selector bootloader options differ: excluded=" + repr(enabled) + " missing=" + repr(missing))
    if native is not None:
        nano_prepare.startup.check_config(native['startup'],config)
    if recovery is not None:
        recovery.check(config)
    if ("CONFIG_SPL_ATF=y\n" not in config or "CONFIG_CMD_ELF=y\n" not in config or
            "# CONFIG_ARMV8_SWITCH_TO_EL1 is not set\n" not in config):
        raise ValueError("unexpected vendor bootloader configuration")
    if native is not None and (any("CONFIG_" + name + "=y\n" in config for name in nano_prepare.DISABLE) or
                               any("CONFIG_" + name + "=y\n" not in config for name in nano_prepare.ENABLE)):
        enabled=[name for name in nano_prepare.DISABLE if 'CONFIG_'+name+'=y\n' in config]
        missing=[name for name in nano_prepare.ENABLE if 'CONFIG_'+name+'=y\n' not in config]
        raise ValueError("serial-only bootloader options differ: excluded="+repr(enabled)+" missing="+repr(missing))
    if native is not None and any(line not in config for line in (
            'CONFIG_SPL_BSS_START_ADDR=0xbff00000\n','CONFIG_SPL_BSS_MAX_SIZE=0x100000\n',
            'CONFIG_SPL_ATF_NO_PLATFORM_PARAM=y\n','# CONFIG_SPL_ATF_LOAD_IMAGE_V2 is not set\n')):
        raise ValueError('native ATF argument/BSS configuration differs from its compiled handoff descriptor')
    run("build", [*base, "-j", str(args.jobs)])
    fit = build / "u-boot.itb"
    spl = build / "spl/u-boot-spl-dtb.hex"
    dump = build / "tools/dumpimage"
    if not fit.is_file() or not fit.stat().st_size or not spl.is_file() or not spl.stat().st_size or not dump.is_file():
        raise ValueError("missing vendor U-Boot output")
    if native is not None:
        sealed_fit=fit.read_bytes()
        if not 0<len(sealed_fit)<=cold.MAX_FIT_SIZE:raise ValueError('experimental FIT exceeds the upload/seal bound')
        digest=hashlib.sha256(sealed_fit).hexdigest()
        (build_repo/'arch/arm/mach-socfpga/fes_nano_fit_seal.h').write_text(
            '#define FES_NANO_SEALED_FIT_SIZE '+str(len(sealed_fit))+'UL\n#define FES_NANO_SEALED_FIT_SHA {'+
            ','.join('0x'+digest[i:i+2] for i in range(0,64,2))+'}\n')
        run('seal-spl',[*base,'-j',str(args.jobs),'spl/u-boot-spl-dtb.hex'])
        if fit.read_bytes()!=sealed_fit:raise ValueError('FIT changed while sealing SPL')
        native['sealed_fit_sha256']=digest
        native['sealed_fit_size']=len(sealed_fit)
        native['experimental_fit_path']=cold.EXPERIMENTAL_FILE
    run("fit-info", [dump, "-l", fit])
    info = (output / "fit-info.log").read_text()
    positions = re.findall(r"(?m)^ Image (\d+) \(atf\)$", info)
    if len(positions) != 1 or not re.search(r"(?m)^\s+Firmware:\s+atf\s*$", info):
        raise ValueError("FIT does not select exactly one ATF image")
    fdtget = tools["host_fdtget"]["path"]
    def prop(node, name):
        return subprocess.check_output([fdtget, "-t", "s", str(fit), node, name], env=env, text=True).strip()
    names = subprocess.check_output([fdtget, "-l", str(fit), "/images"], env=env, text=True).splitlines()
    expected_names=["uboot", "atf", "fdt-0"]+(['fes-entry'] if native else [])
    if (names != expected_names or int(positions[0]) != names.index("atf") or
            prop("/configurations", "default") != "board-0" or
            prop("/configurations/board-0", "firmware") != "atf" or
            prop("/configurations/board-0", "loadables") != ("uboot fes-entry" if native else "uboot") or
            prop("/configurations/board-0", "fdt") != "fdt-0" or
            prop("/images/atf", "type") != "firmware" or prop("/images/atf", "arch") != "arm64"):
        raise ValueError("unexpected FIT image selection")
    for name, address in (("atf", 0x80000000), ("uboot", 0x80200000)):
        recorded = subprocess.check_output([fdtget, "-t", "x", str(fit), "/images/" + name, "load"], env=env, text=True).strip()
        if int(recorded, 16) != address:
            raise ValueError("unexpected FIT load address: " + name)
    parts = {}
    for index, name in enumerate(names):
        extracted = output / ("extracted-bl31.bin" if name == "atf" else "extracted-" + name + ".bin")
        run("fit-extract-" + name, [dump, "-T", "flat_dt", "-p", str(index), "-o", extracted, fit])
        if prop("/images/" + name + "/hash", "algo") != "crc32":
            raise ValueError("unsupported FIT checksum")
        recorded = subprocess.check_output([fdtget, "-t", "x", str(fit), "/images/" + name + "/hash", "value"], env=env, text=True).strip()
        data = extracted.read_bytes()
        if not data or int(recorded, 16) != zlib.crc32(data):
            raise ValueError("FIT component checksum differs: " + name)
        parts[name] = {"sha256": hashlib.sha256(data).hexdigest(), "size": len(data), "crc32": recorded}
        if name == "atf" and data != blob:
            raise ValueError("FIT ATF bytes differ from the selected BL31 component")
        if name == "uboot":
            check_uboot_load(segments, len(data))
    board_model = subprocess.check_output([fdtget, "-t", "s", str(output / "extracted-fdt-0.bin"), "/", "model"], env=env, text=True).strip()
    if selector is not None:
        marker = int(subprocess.check_output([fdtget, "-t", "x", str(fit), "/configurations/board-0", "fes,dualboot-selector"], env=env, text=True).strip(), 16)
        if marker != 1:
            raise ValueError("selector FIT lacks fes,dualboot-selector=1")
    if native is not None:
        nano_prepare.startup.check_dtb(native['startup'],output/'extracted-fdt-0.bin')
        if (parts['fes-entry']['sha256']!=native['entry_image_sha256'] or
                (output/'extracted-fes-entry.bin').read_bytes()!=(entry_build/'entry.img').read_bytes() or
                int(subprocess.check_output([fdtget,'-t','x',str(fit),'/images/fes-entry','load'],env=env,text=True).strip(),16)!=0x96080000):
            raise ValueError('preloaded native FIT entry differs')
        symbols=subprocess.check_output([args.cross_prefix+'nm','-S',str(build/'spl/u-boot-spl')],env=env,text=True)
        record_symbol=re.findall(r'(?m)^([0-9a-f]+) ([0-9a-f]+) [dD] fes_nano_spl_record$',symbols)
        if len(record_symbol)!=1 or not 0x1000<=int(record_symbol[0][0],16)<0x40000-int(record_symbol[0][1],16):
            raise ValueError('SPL cold record is not within loaded OCRAM data')
        def prop_bytes(node, name):
            raw = subprocess.check_output([fdtget, '-t', 'bx', str(fit), node, name], env=env, text=True).strip()
            return bytes(int(tok, 16) for tok in raw.split()).hex()
        def prop_u32(node, name):
            return int(subprocess.check_output([fdtget, '-t', 'x', str(fit), node, name], env=env, text=True).strip(), 16)
        entry_raw_size = (entry_build / 'entry.img').stat().st_size
        want_fw_ocram = 1 if cold_profile.get('firmware_ram') is not None else 0
        if (prop_bytes('/configurations/board-0', 'fes,cold-chain') != cold_profile['chain_sha256'] or
                prop_bytes('/configurations/board-0', 'fes,atf-sha256') != hashlib.sha256(blob).hexdigest() or
                prop_u32('/configurations/board-0', 'fes,atf-size') != len(blob) or
                prop_bytes('/configurations/board-0', 'fes,entry-sha256') != native['entry_image_sha256'] or
                prop_u32('/configurations/board-0', 'fes,entry-size') != entry_raw_size or
                prop_u32('/configurations/board-0', 'fes,firmware-ocram') != want_fw_ocram):
            raise ValueError('FIT dual-boot handoff metadata differs from native build inputs')
        native['spl_record_address']=int(record_symbol[0][0],16)
        native['spl_record_size']=int(record_symbol[0][1],16)
    if board_model != "SoCFPGA Agilex5 Terasic DE25-Nano":
        raise ValueError("FIT device tree is not the expected Nano model")
    if return_trace is not None:
        console_route=return_trace.check_console(fdtget,build/'u-boot.dtb',env=env)
        if return_trace.check_console(fdtget,output/'extracted-fdt-0.bin',env=env)!=console_route:
            raise ValueError('compiled and FIT trace console routes differ')
    if (component.read_bytes() != blob or elf.read_bytes() != image_elf or receipt_path.read_bytes() != receipt_bytes or
            sha(Path(__file__).resolve()) != producer_hash or
            git(repo, "rev-parse", "HEAD^{commit}").decode().strip() != revision or
            git(repo, "status", "--porcelain", "--untracked-files=all") or
            any(sha(Path(v["path"])) != v["sha256"] for v in tools.values()) or
            (trampoline_receipt is None and any(receipt["producer_sources"][str(p.relative_to(ROOT))] != sha(p) for p in sources)) or
            (trampoline_receipt is not None and any(trampoline_receipt["sources"][str(p.relative_to(ROOT))] != sha(p) for p in sources))):
        raise ValueError("U-Boot build inputs changed")
    report = {"status": "built", "classification": "off-board Terasic U-Boot FIT and SPL; no native handoff or hardware acceptance",
              "bl31_bridge_mode":receipt['bridge_mode'],
              "uboot_revision": revision, "uboot_tree": git(repo, "rev-parse", revision + "^{tree}").decode().strip(),
              "bl31_sha256": hashlib.sha256(blob).hexdigest(), "bl31_receipt_sha256": sha(receipt_path),
              "fit_sha256": sha(fit), "fit_size": fit.stat().st_size, "spl_sha256": sha(spl), "spl_size": spl.stat().st_size,
              "fit_atf_index": int(positions[0]), "fit_atf_verified": True, "fit_components": parts,
              "bl31_load_segments": segments, "uboot_initial_load_nonoverlap": True,
              "device_tree_model": board_model, "cross_tools": tools,
              "producer_sha256": producer_hash,
              "compiler_version": compiler_version, "environment": env, "commands": commands,
              "limitations": ["FIT and SPL are not paired with an FPGA phase-one image",
                              "default bootelf is not an EL1/cache/ownership handoff",
                              "no native payload, media image, firmware signature or board test"]}
    if native is not None:
        if any(sha(ROOT / name) != expected for name, expected in native["producer_sources"].items()):
            raise ValueError("Nano handoff producer source changed during build")
        report["classification"] = "off-board serial-only Nano U-Boot/SPL with executable handoff gate; hardware not run"
        report["native_handoff"] = native
        report['firmware_mmu_proof']=receipt.get('firmware_mmu_proof')
        report["config_sha256"] = sha(build / ".config")
        report["limitations"] = ["live memory/CPU/peripheral gate has not been executed on a Nano",
                                 "requires this exact SPL paired to FPGA SOF and this exact FIT on test media",
                                 "source-derived serial probe only; no native SD, USB, network, display or programming"]
    if recovery is not None:
        if sha(recovery_path) != recovery_hash:
            raise ValueError("recovery profile changed during compilation")
        if return_trace is None:
            recovery.check_phy_sources(build_repo, recovery_sources)
        else:
            if sha(return_trace_path) != return_trace_hash:
                raise ValueError('recovery return observation source changed during compilation')
            return_trace.check_phy_sources(build_repo, return_sources, recovery_sources, recovery)
        recovery_symbols=subprocess.check_output([tools['readelf']['path'],'-Ws',build/'u-boot'],env=env,text=True,timeout=30)
        recovery.check_linked(recovery_symbols)
        if return_trace is not None:
            return_trace.check_linked(recovery_symbols)
            report['network_return_trace'] = dict(profile_sha256=return_trace_hash,
                sources=return_sources, source_inverse_verified=True, phases=len(return_trace.PHASES),
                UART_poll_limit=100000, string_byte_limit=96, hardware_qualified=False,
                default_recovery_profile_compatible=False,console_route=console_route,
                compiled_fdt_sha256=sha(build/'u-boot.dtb'),fit_fdt_sha256=sha(output/'extracted-fdt-0.bin'))
        report['uboot_elf_sha256']=sha(build/'u-boot')
        report["classification"] = "off-board Nano Ethernet/SD-writing recovery U-Boot; no native handoff or board acceptance"
        report["network_recovery"] = {"profile_sha256": recovery_hash, "manual_prompt": True,
                                       "automatic_writes": False, "random_mac": False,
                                       "sd_dma": False, "native_handoff": False,
                                       "phy":recovery.PHY, "phy_driver_linked":True,
                                       "phy_sources":recovery_sources}
        report["config_sha256"] = sha(build / ".config")
        report["limitations"] = ["requires matching SPL/SOF and explicit test-card preparation",
                                  "Ethernet PHY/link, supplied stable MAC and SD writes remain untested on Nano",
                                  "SD writes are manual U-Boot commands; no atomic update/rollback implementation",
                                  "JTAG can recover a loader; no direct JTAG SD block writer is supplied"]
        if return_trace is not None:
            report['classification'] = 'off-board recovery return-observation diagnostic; not accepted by the default recovery package validator'
            report['limitations'].append('requires separate trace-aware package/delivery validation before any hardware test')
    if reset_entry_probe is not None:
        reset_probe.check_sources(build_repo,reset_entry_probe)
        reset_symbols=subprocess.check_output(['readelf','-Ws',build/'spl/u-boot-spl'],text=True,timeout=30)
        reset_probe.check_linked(reset_symbols)
        reset_probe.check_state(reset_symbols)
        spec=importlib.util.spec_from_file_location('fes_reset_sof_hps',HERE.parent/'nano/sof_hps.py')
        reset_sof=importlib.util.module_from_spec(spec);spec.loader.exec_module(reset_sof)
        reset_image=reset_sof.decode_hex(spl.read_bytes())
        reset_probe.check_binary(reset_image,args.recovery_reset_nonce)
        reset_loaded=reset_probe.check_elf_image((build/'spl/u-boot-spl').read_bytes(),reset_image,reset_symbols)
        spec=importlib.util.spec_from_file_location('fes_reset_console',HERE.parent/'nano/recovery_return_trace.py')
        reset_console=importlib.util.module_from_spec(spec);spec.loader.exec_module(reset_console)
        reset_route=reset_console.check_console(fdtget,build/'u-boot.dtb',env=env)
        if reset_console.check_console(fdtget,output/'extracted-fdt-0.bin',env=env)!=reset_route:
            raise ValueError('reset probe compiled and FIT UART routes differ')
        report['reset_entry_probe']=dict(reset_entry_probe,
            producer_sha256=sha(HERE.parent/'nano/recovery_reset_probe.py'),
            spl_elf_sha256=sha(build/'spl/u-boot-spl'), loaded_image=reset_loaded,
            console_route=reset_route, compiled_fdt_sha256=sha(build/'u-boot.dtb'),
            fit_fdt_sha256=sha(output/'extracted-fdt-0.bin'))
        report['limitations'].append('reset-entry witness is diagnostic-only; fresh hardware recovery and protected-card admission remain unqualified')
    if selector is not None:
        report["classification"] = "off-board Zero-QSPI Dual-Boot Selector U-Boot FIT (EL3 trampoline + selector); hardware not run"
        report["dualboot_selector"] = selector_info
        report["uboot_elf_sha256"] = sha(build / "u-boot")
        report["config_sha256"] = sha(build / ".config")
        report["limitations"] = [
            "live Zero-QSPI dual-boot selection and Linux/TamaGo handoff have not been executed on a Nano",
            "requires FES/LINUX.ITB and optional FES/UPLOAD.BIN on FAT32 partition 1",
        ]
    (output / "result.json").write_text(json.dumps(report, indent=2, sort_keys=True) + "\n")
    print("Built experimental FIT:", fit)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, json.JSONDecodeError, subprocess.SubprocessError) as error:
        raise SystemExit("Terasic U-Boot build: " + str(error))
