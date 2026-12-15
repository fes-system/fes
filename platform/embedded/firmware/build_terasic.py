#!/usr/bin/env python3
"""Build the experimental contained BL31 from the pinned Terasic DE25 tree.

The output is a firmware component only. This command does not create a boot
image, write media, access a board, or establish a safe boot handoff.
"""
import argparse
import hashlib
import io
import importlib.util
import json
import os
from pathlib import Path
import sys
import shutil
import struct
import subprocess
import tarfile

import prepare_tfa
import nano_firmware_ram

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from experiment import require_experiment


def digest(data):
    return hashlib.sha256(data).hexdigest()


def git(repo, *args):
    return subprocess.check_output(["git", "-C", str(repo), *args],
                                   env=dict(os.environ, GIT_OPTIONAL_LOCKS="0", GIT_NO_LAZY_FETCH="1"))


def extract_archive(data, output):
    """Accept only ordinary source files from the pinned commit's Git archive."""
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:") as archive:
        for member in archive:
            path = Path(member.name)
            if (path.is_absolute() or ".." in path.parts or not path.parts or
                    not (member.isdir() or member.isfile())):
                raise ValueError("unsupported path or entry in vendor Git archive")
            target = output / path
            if member.isdir():
                target.mkdir(parents=True, exist_ok=True)
                continue
            target.parent.mkdir(parents=True, exist_ok=True)
            with archive.extractfile(member) as source, target.open("xb") as dest:
                shutil.copyfileobj(source, dest)
            target.chmod(member.mode & 0o777)


def bl31_load_segments(image_elf, *, firmware_ram=None, cold_chain=None):
    """Return the actual loaded memory ranges of an Agilex5 BL31 ELF."""
    if (len(image_elf) < 64 or image_elf[:6] != b"\x7fELF\x02\x01" or
            struct.unpack_from("<H", image_elf, 18)[0] != 183):
        raise ValueError("expected an AArch64 BL31 ELF")
    entry = struct.unpack_from("<Q", image_elf, 24)[0]
    phoff = struct.unpack_from("<Q", image_elf, 32)[0]
    phsize, count = struct.unpack_from("<HH", image_elf, 54)
    if phsize != 56 or not count or phoff + phsize * count > len(image_elf):
        raise ValueError("invalid BL31 program header table")
    executable = False
    segments = []
    selected = firmware_ram is not None
    if selected and (json.dumps(firmware_ram,sort_keys=True)!=json.dumps(nano_firmware_ram.CONTRACT,sort_keys=True) or
            image_elf[:7]!=b'\x7fELF\x02\x01\x01' or struct.unpack_from('<HHI',image_elf,16)!=(2,183,1)):
        raise ValueError('explicit matched firmware RAM contract and static ELF required')
    for i in range(count):
        kind, flags, offset, va, pa, filesz, memsz, _ = struct.unpack_from("<IIQQQQQQ", image_elf, phoff + i * phsize)
        if kind == 3:
            raise ValueError("BL31 must not contain an ELF interpreter")
        if kind != 1:
            continue
        low = selected and va == nano_firmware_ram.BASE and filesz == 0 and flags == 6 and va+memsz <= nano_firmware_ram.LIMIT
        ddr = va >= 0x80000000 and va+memsz <= (0x80200000 if selected else 0x82000000)
        if (va != pa or not (low or ddr) or
                not memsz or filesz > memsz or offset + filesz > len(image_elf)):
            raise ValueError("BL31 load segment exceeds the vendor firmware bounds")
        if flags & ~7 or any(va < end and begin < va+memsz for begin,end in segments):
            raise ValueError('unsupported or overlapping BL31 load segment')
        executable |= bool(flags & 1) and va <= entry < va + filesz
        segments.append((va, va + memsz))
    if not executable:
        raise ValueError("BL31 entry is outside an executable load segment")
    if selected:
        nano_firmware_ram.validate_elf(image_elf,segments,cold_chain)
    return entry, segments


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--reference-repo", required=True, type=Path,
                        help="clean checkout of the pinned Terasic TF-A revision")
    parser.add_argument("--cross-prefix", required=True,
                        help="absolute AArch64 GNU cross-tool prefix ending in '-'")
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--jobs", type=int, default=2)
    parser.add_argument("--nano-owned-bridges", action="store_true", help="controlled SiP variant; boot remains NOT_READY without trusted proof")
    entropy = parser.add_mutually_exclusive_group()
    entropy.add_argument("--nano-sdm-trng", action="store_true", help="fill a finite hardware-entropy pool before entering the matched native launcher")
    entropy.add_argument("--nano-jitter", choices=("capture", "seed"),
                         help="measure CPU timing jitter or supply conditioned bytes at the verified EL3 handoff")
    parser.add_argument("--nano-cold-serial-entry", type=Path, help="opt-in actual SPL/BL31 cold serial producer, bound to this native entry build")
    parser.add_argument("--nano-firmware-ocram", action="store_true", help="experimental matched shared-ROM SPL/EL3/native OCRAM reservation")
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
    parser.add_argument("--nano-worker-cpus",action="store_true",help="opt-in secondary worker CPU PSCI release after cold-boot proof")
    parser.add_argument("--nano-shared-sd",action="store_true",help="opt-in concurrent PIO SD lease alongside active FPGA cores and confirmed Ethernet")
    parser.add_argument("--nano-pr-shell",action="store_true",help="opt-in persistent HDMI+PR shell SMMU and partial configuration support")
    args = parser.parse_args()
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
    if args.nano_sdm_input_transfer and (args.nano_cold_serial_entry is None or not args.nano_firmware_mmu or not args.nano_capability_observe):
        parser.error("SDM input transfer requires the complete mapped capability diagnostic")
    if args.nano_sdm_fault64 and args.nano_sdm_arm_probe:parser.error("fault64 and arm-only modes are mutually exclusive")
    if args.nano_sdm_fault64 and (args.nano_cold_serial_entry is None or not args.nano_firmware_mmu or not args.nano_capability_observe):
        parser.error("fault64 requires the matched mapped capability diagnostic")
    if args.nano_sdm_arm_probe and (args.nano_cold_serial_entry is None or not args.nano_firmware_mmu or not args.nano_capability_observe):
        parser.error("SDM arm probe requires the matched mapped capability diagnostic")
    if args.nano_capability_observe and (args.nano_cold_serial_entry is None or not args.nano_firmware_mmu):
        parser.error("capability observation requires the matched cold entry and firmware MMU")
    if args.nano_firmware_mmu and not args.nano_firmware_ocram:
        parser.error("firmware MMU requires --nano-firmware-ocram")
    if args.nano_cold_serial_entry is not None and not args.nano_owned_bridges:
        parser.error("cold serial boot requires --nano-owned-bridges")
    if args.nano_sdm_trng and not args.nano_sdm_input_transfer:
        parser.error("SDM boot entropy requires the sealed input-transfer mailbox and private firmware mapping")
    if args.nano_firmware_ocram and args.nano_cold_serial_entry is None:
        parser.error('OCRAM firmware requires the exact cold native entry')
    if args.nano_worker_cpus and args.nano_cold_serial_entry is None:
        parser.error('worker CPUs require --nano-cold-serial-entry')
    if args.nano_shared_sd and args.nano_cold_serial_entry is None:
        parser.error('shared SD requires --nano-cold-serial-entry')
    if args.nano_pr_shell and not (args.nano_mac_menu_supplier and args.nano_shared_sd):
        parser.error('PR shell requires --nano-mac-menu-supplier and --nano-shared-sd')
    cold = cold_profile = None
    if args.nano_cold_serial_entry is not None:
        entry_path=args.nano_cold_serial_entry.absolute()
        if ('..' in entry_path.parts or not entry_path.is_relative_to(ROOT/'out') or any(p.is_symlink() for p in (entry_path,*entry_path.parents))):
            parser.error('cold entry must be private under out/')
        spec=importlib.util.spec_from_file_location('fes_nano_cold_profile',HERE.parent/'nano/cold_profile.py')
        cold=importlib.util.module_from_spec(spec);spec.loader.exec_module(cold)
        cold_profile=cold.make(entry_path,firmware_ram=args.nano_firmware_ocram,firmware_mmu=args.nano_firmware_mmu,capability_observe=args.nano_capability_observe,sdm_arm_probe=args.nano_sdm_arm_probe,sdm_fault64=args.nano_sdm_fault64,sdm_input_transfer=args.nano_sdm_input_transfer,sdm_source_rearm=args.nano_sdm_source_rearm,sdm_source_recovery=args.nano_sdm_source_recovery,mac_handoff=args.nano_mac_handoff,mac_table_trial=args.nano_mac_table_trial,mac_coexistence_trial=args.nano_mac_coexistence_trial,mac_menu_supplier=args.nano_mac_menu_supplier,mac_c64_scope_supplier=args.nano_mac_c64_scope_supplier,worker_cpus=args.nano_worker_cpus,shared_sd=args.nano_shared_sd,pr_shell=args.nano_pr_shell)
    repo = args.reference_repo.resolve()
    output = args.output.absolute()
    if (".." in output.parts or any(p.is_symlink() for p in (output, *output.parents)) or
            not output.is_relative_to(ROOT / "out") or output.exists()):
        parser.error("output must be a fresh private directory beneath this worktree's out/")
    prefix = Path(args.cross_prefix)
    if not prefix.is_absolute() or not args.cross_prefix.endswith("-") or not 1 <= args.jobs <= 16:
        parser.error("cross prefix must be absolute and end in '-'; jobs must be 1..16")
    tools = {}
    for name in ("gcc", "ld", "as", "ar", "objcopy", "objdump"):
        path = Path(args.cross_prefix + name).resolve()
        if not path.is_file() or not os.access(path, os.X_OK):
            parser.error("missing executable cross tool " + name)
        tools[name] = {"path": str(path), "sha256": digest(path.read_bytes())}
    revision = git(repo, "rev-parse", "--verify", "HEAD^{commit}").decode().strip()
    if revision != prepare_tfa.TERASIC_REVISION or git(repo, "status", "--porcelain", "--untracked-files=all"):
        raise ValueError("Terasic TF-A checkout must be clean and at the pinned revision")
    tree = git(repo, "rev-parse", revision + "^{tree}").decode().strip()
    epoch = git(repo, "show", "-s", "--format=%ct", revision).decode().strip()
    if not epoch.isdigit():
        raise ValueError("invalid source timestamp")
    env = {key: os.environ[key] for key in ("PATH", "LD_LIBRARY_PATH", "GCC_EXEC_PREFIX", "COMPILER_PATH", "TMPDIR")
           if key in os.environ}
    env.update(LC_ALL="C", SOURCE_DATE_EPOCH=epoch)
    make = Path(shutil.which("make", path=env.get("PATH")) or "").resolve()
    if not make.is_file():
        raise ValueError("missing make")
    tools["make"] = {"path": str(make), "sha256": digest(make.read_bytes())}
    for name, option in (("cc1", "-print-prog-name=cc1"), ("libgcc", "-print-libgcc-file-name")):
        selected = subprocess.check_output([args.cross_prefix + "gcc", option], env=env, text=True).strip()
        path = Path(selected).resolve()
        if not path.is_file():
            raise ValueError("missing selected compiler component " + name)
        tools[name] = {"path": str(path), "sha256": digest(path.read_bytes())}
    archive = git(repo, "archive", "--format=tar", revision)
    require_experiment()
    output.mkdir(parents=True)
    source = output / "source"
    source.mkdir()
    extract_archive(archive, source)
    producer_inputs = (HERE.parent / "experiment.py", Path(__file__).resolve(), HERE / "prepare_tfa.py", HERE / "generated/fes_embedded_control.hpp",
                       prepare_tfa.DIAG_HEADER, prepare_tfa.DIAG_HELPERS)
    if args.nano_owned_bridges:
        import prepare_nano_owned
        producer_inputs += tuple(prepare_nano_owned.inputs())
    producer_inputs += (HERE.parent/'nano/fault_status.py',HERE.parent/'nano/runtime_startup.py',HERE.parent/'nano/call_trace.py',HERE/'nano_firmware_ram.py',HERE/'nano_firmware_runtime.py',HERE/'nano_firmware_call.py',HERE/'nano_firmware_percpu.py',HERE/'nano_firmware_runtime.inc',HERE/'nano_firmware_entry.inc',HERE/'nano_firmware_fault.inc',HERE/'nano_firmware_decode.inc',HERE/'nano_firmware_cache.inc',HERE/'nano_firmware_exit_cache.inc',HERE/'nano_firmware_ram.h')
    if args.nano_sdm_trng:
        import nano_trng
        producer_inputs += (Path(nano_trng.__file__), nano_trng.SOURCE)
    if args.nano_jitter:
        import nano_boot_jitter
        producer_inputs += tuple(nano_boot_jitter.inputs(args.nano_jitter))
    if cold is not None:
        producer_inputs += tuple(cold.sources())
    frozen = {str(p.relative_to(ROOT)): digest(p.read_bytes()) for p in producer_inputs}
    target = source / prepare_tfa.SOURCE
    original = target.read_bytes()
    blob, profile = prepare_tfa.source_identity(original)
    if blob != prepare_tfa.TERASIC_BLOB or profile != "terasic-de25-v2.12":
        raise ValueError("pinned tree does not contain the reviewed Terasic service")
    owned = prepare_nano_owned.install(source,cold_profile,cold.header(cold_profile) if cold else None) if args.nano_owned_bridges else None
    patched = target.read_bytes() if owned else prepare_tfa.contained_source(original)
    target.write_bytes(patched)
    reset_target = source / prepare_tfa.RESET_SOURCE
    reset_original = git(repo, "show", revision + ":" + prepare_tfa.RESET_SOURCE)
    reset_patched = reset_target.read_bytes() if owned else prepare_tfa.contained_terasic_reset(reset_original)
    reset_target.write_bytes(reset_patched)
    diag_header = source / prepare_tfa.DIAG_HEADER_SOURCE
    diag_header.write_bytes(prepare_tfa.DIAG_HEADER.read_bytes())
    label = "fes-terasic-contained-" + revision[:12]
    if owned:
        label = "fes-nano-owned-unready-" + revision[:12]
    # The exported source is inside the FES worktree. Do not let TF-A's
    # default git-describe walk up into FES and embed an unrelated revision.
    command = [str(make), "-j", str(args.jobs), "PLAT=agilex5", "BUILD_STRING=" + label,
               "CROSS_COMPILE=" + args.cross_prefix, "bl31"]
    if args.nano_sdm_trng:
        trng_install = nano_trng.install(source, after_menu=args.nano_mac_c64_scope_supplier)
        command.append("TRNG_SUPPORT=1")
    if args.nano_jitter:
        jitter_install = nano_boot_jitter.install(source, args.nano_jitter)
        if args.nano_jitter == "seed":
            command.append("TRNG_SUPPORT=1")
    if args.nano_firmware_ocram:command.append('SEPARATE_NOBITS_REGION=1')
    with (output / "build.log").open("wb") as log:
        subprocess.run(command, cwd=source, env=env, stdout=log, stderr=subprocess.STDOUT, check=True)
    component = source / "build/agilex5/release/bl31.bin"
    elf = source / "build/agilex5/release/bl31/bl31.elf"
    image, image_elf = component.read_bytes(), elf.read_bytes()
    if not image or label.encode() not in image:
        raise ValueError("expected nonempty Agilex5 BL31 and AArch64 ELF")
    entry, segments = bl31_load_segments(image_elf,
        firmware_ram=nano_firmware_ram.checked(cold_profile),
        cold_chain=cold_profile['chain_sha256'] if args.nano_firmware_ocram else None)
    nano_firmware_ram.verify_installed(source,owned.get('firmware_ram') if owned else None)
    import nano_firmware_mmu
    mmu_proof=None
    import nano_capability_profile
    nano_capability_profile.verify_installed(source,owned.get("capability_observation") if owned else None,cold_profile)
    capability_proof=nano_capability_profile.verify_image(image_elf,cold_profile)
    import nano_sdm_probe_profile
    nano_sdm_probe_profile.verify_installed(source,owned.get("sdm_arm_probe") if owned else None,cold_profile)
    sdm_probe_proof=nano_sdm_probe_profile.verify_image(image_elf,cold_profile)
    import nano_sdm_fault_profile
    nano_sdm_fault_profile.verify_installed(source,owned.get("sdm_fault64") if owned else None,cold_profile)
    sdm_fault_proof=nano_sdm_fault_profile.verify_image(image_elf,cold_profile)
    import nano_sdm_input_profile
    nano_sdm_input_profile.verify_installed(source,owned.get("sdm_input_transfer") if owned else None,cold_profile)
    sdm_input_proof=nano_sdm_input_profile.verify_image(image_elf,cold_profile)
    if cold_profile is not None:
        header_text = (source / 'plat/intel/soc/common/include/fes_nano_cold_profile.h').read_text()
        want_dma = '#define FES_NANO_SD_DMA ' + str(int(bool(cold_profile.get('sd_dma', False)))) + '\n'
        if want_dma not in header_text:
            raise ValueError('BL31 header is missing expected FES_NANO_SD_DMA selection')
        want_shared_sd = bool(cold_profile.get('sd_shared', False))
        want_shared_sd_line = '#define FES_NANO_SD_SHARED ' + str(int(want_shared_sd)) + '\n'
        if want_shared_sd_line not in header_text:
            raise ValueError('BL31 header is missing expected FES_NANO_SD_SHARED selection')
        mk_text = (source / prepare_nano_owned.MAKEFILE).read_text()
        if ('TF_CFLAGS += -DFES_NANO_SD_SHARED=1\n' in mk_text) != want_shared_sd:
            raise ValueError('BL31 platform.mk is missing expected FES_NANO_SD_SHARED TF_CFLAGS selection')
        want_workers = bool(cold_profile.get('worker_cpus', False))
        want_workers_line = '#define FES_NANO_WORKER_CPUS ' + str(int(want_workers)) + '\n'
        if want_workers_line not in header_text:
            raise ValueError('BL31 header is missing expected FES_NANO_WORKER_CPUS selection')
        syms = nano_firmware_ram.symbols(image_elf)
        if cold_profile.get('sd_dma', False) and 'fes_nano_sd_platform_enable_dma' not in syms:
            raise ValueError('selected SD DMA BL31 is missing fes_nano_sd_platform_enable_dma')
        if want_shared_sd and 'fes_nano_sd_init_shared' not in syms:
            raise ValueError('selected shared-SD BL31 is missing fes_nano_sd_init_shared')
        has_worker_admit = 'fes_nano_platform_worker_cpu_on_admit' in syms
        if want_workers and not has_worker_admit:
            raise ValueError('selected worker-CPU BL31 is missing fes_nano_platform_worker_cpu_on_admit')
        if not want_workers and has_worker_admit:
            raise ValueError('non-worker BL31 unexpectedly exports fes_nano_platform_worker_cpu_on_admit')
    if nano_firmware_mmu.checked(cold_profile) is not None:
        binding=owned.get('firmware_mmu') if owned else None
        if binding is None:raise ValueError('selected MMU install binding missing')
        nano_firmware_mmu.verify_installed(source,binding)
        mmu_proof=nano_firmware_mmu.verify_live_image(image_elf,cold_profile['chain_sha256'],worker_cpus=bool(cold_profile.get('worker_cpus', False)))
    if owned and owned.get("configuration_start_observer") is not None:
        import nano_start_trace
        if digest((source / nano_start_trace.SOURCE).read_bytes()) != owned["configuration_start_observer"]["generated_sha256"]:
            raise ValueError("bound configuration START source changed during compilation")
    if owned and owned.get("configuration_mailbox_observer") is not None:
        import nano_mailbox
        binding = owned["configuration_mailbox_observer"]
        if (digest((source / nano_mailbox.SOURCE).read_bytes()) != binding["generated_sha256"] or
                digest((source / nano_mailbox.HEADER).read_bytes()) != binding["header_sha256"] or
                digest((source / nano_mailbox.HEADER).with_name("nano_mailbox_observe.h").read_bytes()) != binding["observer_header_sha256"]):
            raise ValueError("bound mailbox observation source changed during compilation")
    if (target.read_bytes() != patched or reset_target.read_bytes() != reset_patched or
            diag_header.read_bytes() != prepare_tfa.DIAG_HEADER.read_bytes() or
            revision != git(repo, "rev-parse", "HEAD^{commit}").decode().strip() or
            git(repo, "status", "--porcelain", "--untracked-files=all") or
            frozen != {str(p.relative_to(ROOT)): digest(p.read_bytes()) for p in producer_inputs} or
            any(digest(Path(value["path"]).read_bytes()) != value["sha256"] for value in tools.values())):
        raise ValueError("build inputs changed during compilation")
    report = {"status": "built", "classification": "contained Terasic Agilex5 BL31 component; no boot or hardware acceptance",
              "reference_revision": revision, "reference_tree": tree,
              "archive_sha256": digest(archive), "reference_git_blob": blob,
              "reference_sha256": digest(original), "patched_sha256": digest(patched),
              "reset_reference_git_blob": prepare_tfa.TERASIC_RESET_BLOB,
              "reset_reference_sha256": digest(reset_original), "reset_patched_sha256": digest(reset_patched),
              "sdm_input_proof":sdm_input_proof,"sdm_fault64_proof":sdm_fault_proof,"sdm_arm_probe_proof":sdm_probe_proof,"capability_observation_proof": capability_proof, "producer_sources": frozen, "cross_tools": tools, "command": command, "environment": env,
              "bl31_bin_sha256": digest(image), "bl31_bin_size": len(image),
              "bl31_elf_sha256": digest(image_elf), "bl31_entry": entry, "bl31_load_segments": segments, "build_label": label,
              "limitations": ["not a complete HPS-first boot chain or board handoff",
                              "vendor SPL, U-Boot, CPU entry, memory ownership and physical containment remain unqualified",
                              "firmware source transformation is not a signature or production attestation"]}
    report["bridge_mode"] = "owned-unready" if owned else "strict"
    report['firmware_mmu_proof']=mmu_proof
    if args.nano_sdm_trng:
        report['boot_entropy'] = nano_trng.verify(image_elf, source, trng_install, after_menu=args.nano_mac_c64_scope_supplier)
    if args.nano_jitter:
        report["cpu_jitter"] = nano_boot_jitter.verify(source, image_elf, args.nano_jitter, jitter_install)
    if owned:
        report["owned_bridge_binding"] = owned
        report["classification"] = "controlled owned Nano BL31 component; boot proof unavailable, service remains NOT_READY; no board acceptance"
    if cold is not None:
        if cold.make(entry_path,firmware_ram=args.nano_firmware_ocram,firmware_mmu=args.nano_firmware_mmu,capability_observe=args.nano_capability_observe,sdm_arm_probe=args.nano_sdm_arm_probe,sdm_fault64=args.nano_sdm_fault64,sdm_input_transfer=args.nano_sdm_input_transfer,sdm_source_rearm=args.nano_sdm_source_rearm,sdm_source_recovery=args.nano_sdm_source_recovery,mac_handoff=args.nano_mac_handoff,mac_table_trial=args.nano_mac_table_trial,mac_coexistence_trial=args.nano_mac_coexistence_trial,mac_menu_supplier=args.nano_mac_menu_supplier,mac_c64_scope_supplier=args.nano_mac_c64_scope_supplier,worker_cpus=args.nano_worker_cpus,shared_sd=args.nano_shared_sd,pr_shell=args.nano_pr_shell)!=cold_profile: raise ValueError('cold chain changed during build')
        report['bridge_mode']='owned-cold-serial'
        report['native_boot_profile']=cold_profile
        report['classification']='source-bound cold serial SPL record consumer and master-stop provider; no physical qualification'
    (output / "result.json").write_text(json.dumps(report, indent=2, sort_keys=True) + "\n")
    print("Built experimental BL31:", component)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.SubprocessError, tarfile.TarError, struct.error) as error:
        raise SystemExit("Terasic firmware build: " + str(error))
