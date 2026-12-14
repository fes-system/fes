#!/usr/bin/env python3
"""Package a native ELF in an experimental U-Boot handoff image.

This produces an ordinary file only. Nano output requires an explicit firmware
profile and remains unqualified until its physical handoff is established.
"""
import argparse
import base64
import ctypes
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import sys
import re
import shutil
import shlex
import struct
import subprocess

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from experiment import require_experiment
QEMU_IMAGE_ADDRESS = 0x58080000
QEMU_RAM_START, QEMU_RAM_END = 0x40000000, 0x50000000
QEMU_UART_BASE = 0x09000000
_codec_spec = importlib.util.spec_from_file_location('fes_entry_payload', HERE / 'payload.py')
payload_codec = importlib.util.module_from_spec(_codec_spec)
_codec_spec.loader.exec_module(payload_codec)
_cache_spec = importlib.util.spec_from_file_location('fes_entry_cache_model', HERE/'cache_model.py')
cache_model = importlib.util.module_from_spec(_cache_spec)
_cache_spec.loader.exec_module(cache_model)


def usb_control_option(receipt):
    spec=importlib.util.spec_from_file_location('fes_entry_usb_selection',HERE.parent/'nano/usb_selection.py')
    selection=importlib.util.module_from_spec(spec);spec.loader.exec_module(selection)
    selected,shared=selection.mode(receipt)
    command=receipt.get('command',[])
    try:tokens=shlex.split(command[command.index('-ldflags')+1])
    except (ValueError,IndexError,TypeError,AttributeError):
        if selected:raise ValueError('USB lease requires its native link assignment') from None
        tokens=[]
    options=[(i,word) for i,word in enumerate(tokens) if 'main.expectedUSBControl' in word]
    inputs=[(i,word) for i,word in enumerate(tokens) if 'main.expectedUSBInput' in word]
    protocol=receipt.get('usb_input')
    if selected:
        if (len(options)!=1 or options[0][1]!='main.expectedUSBControl='+('owned-shared-usb-pio-v1' if shared else 'owned-usb-pio-v1') or
                options[0][0]==0 or tokens[options[0][0]-1]!='-X' or command[-1]!='./cmd/'+receipt['program']):
            raise ValueError('USB lease differs from the exact selected native link command')
        if (protocol not in selection.protocols(shared) or len(inputs)!=1 or
                inputs[0][1]!='main.expectedUSBInput='+protocol or inputs[0][0]==0 or tokens[inputs[0][0]-1]!='-X'):
            raise ValueError('USB input differs from the exact selected native link command')
    elif options or inputs or protocol is not None:
        raise ValueError('unselected USB lease/input appears in the native link command')
    return selected


def menu_present_option(receipt, memory, access):
    selected=receipt.get('menu_present',False)
    if (type(selected) is not bool or selected!=(access is not None) or
            selected and (memory is None or memory.get('scope')!='sealed-cold-menu-reader-memory-v1')):
        raise ValueError('menu presentation requires its complete two-slot memory and read contract')
    command=receipt.get('command',[])
    try:tokens=shlex.split(command[command.index('-ldflags')+1])
    except (ValueError,IndexError,AttributeError,TypeError):
        raise ValueError('menu presentation requires the native link command') from None
    assignments={'main.expectedMenuPresent':'1', 'main.expectedMenuReadMap':
                 base64.b64encode((json.dumps(access,sort_keys=True,separators=(',',':'))+'\n').encode()).decode()}
    for name,value in assignments.items():
        options=[(i,word) for i,word in enumerate(tokens) if name in word]
        if selected:
            if len(options)!=1 or options[0][1]!=name+'='+value or options[0][0]==0 or tokens[options[0][0]-1]!='-X':
                raise ValueError('menu presentation differs from the exact native link assignments')
        elif options:raise ValueError('unselected menu presentation appears in the native link command')
    return selected


def compiled_menu_option(receipt, companion):
    return compiled_program_option(receipt, companion, 'main.expectedCompiledMenuProgram')


def compiled_program_option(receipt, companion, name):
    command=receipt.get('command',[])
    try:tokens=shlex.split(command[command.index('-ldflags')+1])
    except (ValueError,IndexError,AttributeError,TypeError):
        raise ValueError('compiled program requires the native link command') from None
    options=[(i,word) for i,word in enumerate(tokens) if name in word]
    if companion is None:
        if options:raise ValueError('unselected compiled program appears in the native link command')
        return None
    value=base64.b64encode((json.dumps(companion,sort_keys=True,separators=(',',':'))+'\n').encode()).decode()
    if len(options)!=1 or options[0][1]!=name+'='+value or options[0][0]==0 or tokens[options[0][0]-1]!='-X':
        raise ValueError('compiled program differs from its exact native link assignment')
    return companion


class Segment(ctypes.Structure):
    _fields_ = [(name, ctypes.c_uint64) for name in ("address", "memory_size", "file_offset", "file_size")]


class Plan(ctypes.Structure):
    _fields_ = [("entry", ctypes.c_uint64), ("count", ctypes.c_uint32), ("segments", Segment * 16)]


def sha(data):
    return hashlib.sha256(data).hexdigest()


def validate_staging(start, end, lower, upper, excluded):
    """The temporary vectors and stack must survive until Go takes ownership."""
    if (start < lower or end <= start or end > upper or
            any(start < other_end and other_start < end for other_start, other_end in excluded)):
        raise ValueError("loader staging must be disjoint from Go RAM and every declared firmware/device reservation")


def tenfoot_serial_option(receipt):
    selected=receipt.get('tenfoot_serial',False)
    if (type(selected) is not bool or selected and
            (receipt.get('selected_programs') is not True or receipt.get('computer_reload') is not True or
             receipt.get('computer_storage_return') is not True or receipt.get('hps_computer') is None)):
        raise ValueError('serial Tenfoot requires selected computer control, rearming and owned SD return')
    command=receipt.get('command',[])
    try:tokens=shlex.split(command[command.index('-ldflags')+1])
    except (ValueError,IndexError,AttributeError,TypeError):
        raise ValueError('serial Tenfoot requires the native link command') from None
    tags=[word for word in command if word.startswith('-tags')]
    if selected and tags!=['-tags=de25nano,de25tenfootserial'] or not selected and any('de25tenfootserial' in word for word in tags):
        raise ValueError('serial Tenfoot differs from its explicit build tags')
    options=[(i,word) for i,word in enumerate(tokens) if 'main.expectedTenfootSerial' in word]
    if selected:
        if len(options)!=1 or options[0][1]!='main.expectedTenfootSerial=1' or options[0][0]==0 or tokens[options[0][0]-1]!='-X':
            raise ValueError('serial Tenfoot differs from the native link assignment')
    elif options:raise ValueError('unselected serial Tenfoot appears in the native link command')
    return selected


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--target", choices=("qemu", "de25-nano"), default="qemu")
    parser.add_argument("--payload", required=True, type=Path, help="static AArch64 native ELF")
    parser.add_argument("--nano-build", type=Path, help="Nano native cross-build receipt directory")
    parser.add_argument("--profile", type=Path, help="explicit Nano firmware handoff JSON")
    parser.add_argument("--image-address", type=lambda value: int(value, 0),
                        help="explicit Nano U-Boot load address, 2 MiB aligned base plus 0x80000")
    parser.add_argument("--cross-prefix", required=True, help="absolute GNU AArch64 prefix ending in -")
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    payload, output = args.payload.absolute(), args.output.absolute()
    if (".." in output.parts or any(p.is_symlink() for p in (output, *output.parents)) or
            not output.is_relative_to(ROOT / "out") or output.exists()):
        parser.error("output must be a fresh non-symlink directory beneath this worktree's out/")
    if payload.is_symlink() or not payload.is_file() or payload.stat().st_size > 32 * 1024 * 1024:
        parser.error("payload must be a regular ELF of at most 32 MiB")
    if not Path(args.cross_prefix).is_absolute() or not args.cross_prefix.endswith("-"):
        parser.error("cross-prefix must be absolute and end in -")
    profile_bytes = receipt_bytes = None
    native_sources = None
    native_context = native_io = native_cpu_map = native_control = native_configuration = native_reader_memory = native_ddr_read = native_computer = native_rom = native_program_platform = None
    native_selected_programs = False
    native_menu_program = native_spectrum_program = None
    native_ethernet = None
    native_shared_shell = False
    native_de25_standard = False
    native_agent_controllable = False
    native_tenfoot_serial = False
    native_initial_tape = False
    native_tape_memory = None
    native_reload = False
    native_storage_return = False
    native_menu_read = None
    native_menu_present = False
    native_usb_control = False
    native_sd_adma2 = False
    native_sd_dma_base = native_sd_dma_bytes = 0
    if args.target == "qemu":
        if args.nano_build or args.profile or args.image_address is not None:
            parser.error("Nano receipt, profile and load address are only valid with --target de25-nano")
        image_address, ram_start, ram_end, uart_base = QEMU_IMAGE_ADDRESS, QEMU_RAM_START, QEMU_RAM_END, QEMU_UART_BASE
        staging_lower, staging_upper = 0x58000000, 0x5c000000
        exclusions = [(ram_start, ram_end)]
    else:
        if args.nano_build is None or args.profile is None or args.image_address is None:
            parser.error("Nano output requires its cross-build receipt, explicit profile and load address")
        profile_path = args.profile.resolve(strict=True)
        receipt_path = args.nano_build.resolve(strict=True) / "result.json"
        profile_bytes, receipt_bytes = profile_path.read_bytes(), receipt_path.read_bytes()
        profile, receipt = json.loads(profile_bytes), json.loads(receipt_bytes)
        nano_builder = HERE.parent / "tamago/build.py"
        spec = importlib.util.spec_from_file_location("fes_nano_build", nano_builder)
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        start, size, link, _, _, network, display, fpga, uart = module.profile_constants(profile)
        module.validate_native_elf(payload.read_bytes(), start, size, link)
        if (receipt["status"] != "cross-built" or receipt["board"] != "de25-nano" or
                receipt["firmware_profile_sha256"] != sha(profile_bytes) or receipt["elf_sha256"] != sha(payload.read_bytes()) or
                receipt["source_sha256"].get(str(nano_builder.relative_to(ROOT))) != sha(nano_builder.read_bytes())):
            raise ValueError("Nano ELF/profile does not match its cross-build receipt")
        native_ethernet = module.launcher_ethernet.checked(receipt, payload.read_bytes())
        if native_ethernet:
            network = module.launcher_ethernet.board_network()
        native_sources=receipt["source_sha256"]
        context_spec=importlib.util.spec_from_file_location('fes_entry_hps_context',HERE.parent/'nano/hps_context.py')
        hps=importlib.util.module_from_spec(context_spec);context_spec.loader.exec_module(hps)
        native_context=hps.checked(receipt)
        native_io=hps.checked_hps_io(receipt)
        native_usb_control=usb_control_option(receipt)
        if native_usb_control and any(token not in payload.read_bytes() for token in
                (b"FES_NATIVE_SHARED_USB READY" if receipt.get("usb_shared",False) else b"FES_NATIVE_USB READY",b"usbcontrol.Open",{'gamepad':b"OpenGamepadWithControl",'boot-keyboard':b"OpenKeyboardWithControl",'multi':b"OpenMultiWithControl"}[receipt['usb_input']])):
            raise ValueError("selected USB driver/client path is absent from the native ELF")
        native_control=hps.checked_control(receipt)
        native_configuration=hps.checked_configuration(receipt)
        native_reader_memory=hps.checked_reader_memory(receipt)
        native_cpu_map=hps.checked_cpu_mapping(receipt)
        native_ddr_read=hps.checked_ddr_read(receipt)
        native_menu_read=hps.checked_menu_read(receipt)
        native_menu_present=menu_present_option(receipt,native_reader_memory,native_menu_read)
        native_computer=hps.checked_computer(receipt)
        native_rom=hps.checked_rom(receipt)
        native_program_platform=hps.checked_program_platform(receipt)
        native_menu_program=compiled_menu_option(receipt,hps.checked_menu_program(receipt))
        native_spectrum_program = compiled_program_option(
            receipt, hps.spectrum48.checked(receipt), 'main.expectedCompiledSpectrum48')
        native_shared_shell = hps.spectrum48.shared_shell(receipt)
        native_de25_standard = receipt.get('de25_standard_cores', False)
        if type(native_de25_standard) is not bool:
            raise ValueError('DE25 standard cores selection must be boolean')
        native_pr_shell = receipt.get('pr_shell', False)
        if type(native_pr_shell) is not bool:
            raise ValueError('PR shell selection must be boolean')
        native_agent_controllable = receipt.get('agent_controllable', False)
        if type(native_agent_controllable) is not bool:
            raise ValueError('agent controllable selection must be boolean')
        command = receipt['command']
        tokens = shlex.split(command[command.index('-ldflags')+1])
        shell_options = [i for i, word in enumerate(tokens) if 'main.expectedSharedCoreShell' in word]
        expected = ['-X', 'main.expectedSharedCoreShell=1']
        if len(shell_options) != int(native_shared_shell) or any(
                i == 0 or tokens[i-1:i+1] != expected for i in shell_options):
            raise ValueError('shared core shell differs from the exact native link assignment')
        de25_std_options = [i for i, word in enumerate(tokens) if 'main.expectedDE25StandardCores' in word]
        expected_de25_std = ['-X', 'main.expectedDE25StandardCores=1']
        if len(de25_std_options) != int(native_de25_standard) or any(
                i == 0 or tokens[i-1:i+1] != expected_de25_std for i in de25_std_options):
            raise ValueError('DE25 standard cores differs from the exact native link assignment')
        pr_shell_options = [i for i, word in enumerate(tokens) if 'main.expectedHdmiPrShell' in word]
        expected_pr_shell = ['-X', 'main.expectedHdmiPrShell=1']
        if len(pr_shell_options) != int(native_pr_shell) or any(
                i == 0 or tokens[i-1:i+1] != expected_pr_shell for i in pr_shell_options):
            raise ValueError('PR shell differs from the exact native link assignment')
        ctrl_options = [i for i, word in enumerate(tokens) if 'main.expectedAgentControllable' in word]
        expected_ctrl = ['-X', 'main.expectedAgentControllable=1']
        if len(ctrl_options) != int(native_agent_controllable) or any(
                i == 0 or tokens[i-1:i+1] != expected_ctrl for i in ctrl_options):
            raise ValueError('agent controllable selection differs from the exact native link assignment')
        if native_spectrum_program is not None and (
                not native_menu_program or base64.b64encode(hps.encode(native_spectrum_program)) not in payload.read_bytes()):
            raise ValueError('compiled Spectrum companion differs from the native ELF')

        native_selected_programs=receipt.get('selected_programs',False)
        native_reload=receipt.get('computer_reload',False)
        native_storage_return=receipt.get('computer_storage_return',False)
        native_tenfoot_serial=tenfoot_serial_option(receipt)
        native_initial_tape=hps.initial_tape.linked(receipt)
        native_tape_memory=hps.initial_tape.checked_memory(receipt)
        if native_tape_memory is not None and native_tape_memory != hps.initial_tape.staging_layout(
                native_cpu_map, profile['reserved'], dict(base=args.image_address, bytes=16 << 20)):
            raise ValueError('initial tape storage differs from the complete entry layout')
        if native_initial_tape and any(value not in payload.read_bytes() for value in
                (b'initialTapeCPU.LoadInitialTape', b'InitialTapeArena).PublishInitialTape')):
            raise ValueError('initial tape supplier/publication path is absent from native ELF')
        if native_tenfoot_serial and any(value not in payload.read_bytes() for value in
                (b'FES_NATIVE_TENFOOT_BEGIN ',b'ProgramBackend).RoundTrip',b'tenfoot.RunPlatform',b'ProgramSerialPlatform).Next')):
            raise ValueError('serial Tenfoot is absent from the selected native ELF')
        if native_menu_present and any(value not in payload.read_bytes() for value in
                (b'FES_NATIVE_FPGA_MENU_PRESENT FRAME ',b'FES_NATIVE_FPGA_MENU_PRESENT PASS ',
                 b'NewMenuHPSContextVerifier',b'MenuSession).PresentFrame',b'MenuSession).Close')):
            raise ValueError('menu presentation is absent from the selected native ELF')
        command=receipt.get('command',[])
        flags=command[command.index('-ldflags')+1] if isinstance(command,list) and '-ldflags' in command and command.index('-ldflags')+1<len(command) else ''
        if not isinstance(flags,str) or native_reload!=('-X main.expectedComputerReload=1' in flags):
            raise ValueError('computer reload selection differs from the native link command')
        if native_storage_return!=('-X main.expectedComputerStorageReturn=1' in flags):
            raise ValueError('computer storage-return selection differs from the native link command')
        if native_selected_programs!=('-X main.expectedSelectedPrograms=1' in flags):
            raise ValueError('selected program mode differs from the native link command')
        native_sd_adma2 = receipt.get('sd_adma2', False)
        if type(native_sd_adma2) is not bool:
            raise ValueError('SD ADMA2 selection must be boolean')
        if native_sd_adma2 != ('-X main.expectedSDADMA2=1' in flags):
            raise ValueError('SD ADMA2 selection differs from the native link command')
        control_service = profile['sd_control']['service'] if isinstance(profile.get('sd_control'), dict) else None
        if native_sd_adma2 and control_service != 'fes-owned-sd-dma-v1':
            raise ValueError('SD ADMA2 requires a DMA-capable firmware profile (fes-owned-sd-dma-v1)')
        if not native_sd_adma2 and control_service == 'fes-owned-sd-dma-v1':
            raise ValueError('DMA firmware profile requires --sd-adma2')
        native_sd_shared = receipt.get('sd_shared', False)
        if type(native_sd_shared) is not bool:
            raise ValueError('SD shared selection must be boolean')
        if native_sd_shared != ('-X main.expectedSDShared=1' in flags):
            raise ValueError('SD shared selection differs from the native link command')
        if native_sd_shared and (native_sd_adma2 or control_service != 'fes-owned-sd-pio-v1'):
            raise ValueError('SD shared requires a PIO firmware profile (fes-owned-sd-pio-v1) without SD ADMA2')
        native_sd_dma_base, native_sd_dma_bytes = module.device_dma_layout(
            native_sd_adma2, start, size, profile, native_configuration, native_cpu_map, native_tape_memory, network, display, fpga)
        if native_sd_adma2 and (receipt.get('sd_dma_base') != native_sd_dma_base or receipt.get('sd_dma_bytes') != native_sd_dma_bytes):
            raise ValueError('SD ADMA2 DMA window differs from the native cross-build receipt')
        if not native_sd_adma2 and (receipt.get('sd_dma_base', 0) != 0 or receipt.get('sd_dma_bytes', 0) != 0):
            raise ValueError('unselected SD ADMA2 DMA window in native cross-build receipt')
        if native_context is not None and base64.b64encode(hps.encode(native_context)) not in payload.read_bytes():
            raise ValueError('HPS context is absent from the selected native ELF')
        if native_io is not None and base64.b64encode(hps.encode(native_io)) not in payload.read_bytes():
            raise ValueError('HPS I/O map is absent from the selected native ELF')
        if native_control is not None and base64.b64encode(hps.encode(native_control)) not in payload.read_bytes():
            raise ValueError('control map is absent from the selected native ELF')
        if native_configuration is not None and base64.b64encode(hps.encode(native_configuration)) not in payload.read_bytes():
            raise ValueError('configuration map is absent from the selected native ELF')
        if native_reader_memory is not None and base64.b64encode(hps.encode(native_reader_memory)) not in payload.read_bytes():
            raise ValueError('reader memory map is absent from the selected native ELF')
        if native_menu_program is not None and base64.b64encode(hps.encode(native_menu_program)) not in payload.read_bytes():
            raise ValueError('native compiled menu selection differs from its linked payload')
        if native_ddr_read is not None and base64.b64encode(hps.encode(native_ddr_read)) not in payload.read_bytes():
            raise ValueError('DDR read contract is absent from the selected native ELF')
        if native_menu_read is not None and base64.b64encode(hps.encode(native_menu_read)) not in payload.read_bytes():
            raise ValueError('menu access contract is absent from the selected native ELF')
        if native_computer is not None and base64.b64encode(hps.encode(native_computer)) not in payload.read_bytes():
            raise ValueError('computer control contract is absent from the selected native ELF')
        if native_rom is not None and base64.b64encode(hps.encode(native_rom)) not in payload.read_bytes():
            raise ValueError('ROM resource contract is absent from the selected native ELF')
        if native_program_platform is not None and base64.b64encode(hps.encode(native_program_platform)) not in payload.read_bytes():
            raise ValueError('program platform is absent from the selected native ELF')
        if native_configuration is not None:
            package=hps.package_archive(receipt['hps_project'],native_configuration)
            if (receipt.get('configuration_core_sha256')!=native_configuration['core_sha256'] or
                    receipt.get('configuration_package_sha256')!=sha(package) or
                    receipt.get('configuration_package_size')!=len(package) or
                    (args.nano_build/'package.fcore').read_bytes()!=package):
                raise ValueError('native package archive differs from the sealed build source')
        def check_native_sources():
            if not native_sources:raise ValueError("missing Nano selected-source proof")
            for name,expected in native_sources.items():
                path=ROOT/name
                if (Path(name).is_absolute() or '..' in Path(name).parts or
                        not path.resolve().is_relative_to(ROOT) or sha(path.read_bytes())!=expected):
                    raise ValueError("Nano selected source changed: "+name)
        check_native_sources()
        image_address, ram_start, ram_end = args.image_address, start, start + size
        uart_base = 0x10c02000 + uart * 0x100
        staging_lower, staging_upper = 0x80000000, 0xc0000000
        exclusions = [(ram_start, ram_end)] + [(r["start"], r["start"] + r["size"]) for r in profile["reserved"]]
        if native_configuration is not None:
            exclusions.append((native_configuration['base'],native_configuration['base']+native_configuration['size']))
        if native_tape_memory is not None:
            exclusions.append((native_tape_memory['base'],native_tape_memory['base']+native_tape_memory['bytes']))
        if native_reader_memory is not None:
            exclusions.append((native_cpu_map['reader_base'],native_cpu_map['reader_base']+native_cpu_map['reader_bytes']))
        if native_sd_adma2:
            exclusions.append((native_sd_dma_base, native_sd_dma_base + native_sd_dma_bytes))
        for arena, base, size_key in ((network, "dma_start", "dma_size"),
                                      (display, "base", "size"), (fpga, "base", "size")):
            if arena:
                exclusions.append((arena[base], arena[base] + arena[size_key]))
        if image_address % 0x200000 != 0x80000:
            raise ValueError("Nano image address must be a 2 MiB base plus 0x80000")
        validate_staging(image_address, image_address + 1, staging_lower, staging_upper, exclusions)
    env = {key: os.environ[key] for key in ("PATH", "LD_LIBRARY_PATH", "GCC_EXEC_PREFIX", "COMPILER_PATH", "TMPDIR")
           if key in os.environ}
    env.update(LC_ALL="C", SOURCE_DATE_EPOCH="0")
    tools = {}
    for name in ("gcc", "as", "ld", "objcopy", "nm"):
        path = Path(args.cross_prefix + name).resolve()
        if not path.is_file() or not os.access(path, os.X_OK):
            parser.error("missing cross tool " + name)
        tools[name] = {"path": str(path), "sha256": sha(path.read_bytes())}
    host_cc = Path(shutil.which("cc", path=env.get("PATH")) or "").resolve()
    if not host_cc.is_file():
        parser.error("missing host C compiler")
    tools["host_cc"] = {"path": str(host_cc), "sha256": sha(host_cc.read_bytes())}
    cc1 = Path(subprocess.check_output([args.cross_prefix + "gcc", "-print-prog-name=cc1"], env=env, text=True).strip()).resolve()
    if not cc1.is_file():
        parser.error("missing compiler cc1")
    tools["cc1"] = {"path": str(cc1), "sha256": sha(cc1.read_bytes())}
    files = [HERE / name for name in ("build.py", "entry.S", "entry.c", "entry.ld", "elf_plan.c", "elf_plan.h",
                                     "payload.c", "payload.h", "payload.py", "memory.c", "memory.h", "crc32.c", "crc32.h",
                                     "map.c", "map.h", "cache.c", "cache_model.py")]
    files.extend(sorted((HERE / 'vendor/puff').iterdir()))
    if args.target == "de25-nano":
        files.append(nano_builder)
        files.append(HERE.parent/'nano/hps_context.py')
        files.append(HERE.parent/'nano/usb_selection.py')
        files.append(HERE.parent/'nano/initial_tape.py')
        if native_context is not None:files.extend(hps.inputs())
        if native_spectrum_program is not None or native_shared_shell:files.append(Path(hps.spectrum48.__file__))
    files.append(HERE.parent / "experiment.py")
    frozen = {str(path.relative_to(ROOT)): sha(path.read_bytes()) for path in files}
    payload_bytes = payload.read_bytes()
    packed = payload_codec.encode(payload_bytes)
    decode_base, decode_capacity = payload_codec.workspace(ram_start, ram_end)
    require_experiment()
    output.mkdir(parents=True)
    (output / "payload.elf").write_bytes(payload_bytes)
    (output / "payload.gz").write_bytes(packed)
    (output / "payload.S").write_text('.section .payload,"a"\n.global __payload_start, __payload_end\n'
                                       '__payload_start:\n.incbin "payload.gz"\n__payload_end:\n')
    commands = []
    def run(label, command, *, host=False):
        command = [str(value) for value in command]
        commands.append(command)
        selected_env = dict(env)
        if host:
            selected_env.pop("GCC_EXEC_PREFIX", None)
            selected_env.pop("COMPILER_PATH", None)
        with (output / (label + ".log")).open("wb") as log:
            subprocess.run(command, cwd=output, env=selected_env, stdout=log, stderr=subprocess.STDOUT, check=True)
    common = [args.cross_prefix + "gcc", "-ffreestanding", "-fno-builtin", "-fno-stack-protector",
              "-fno-unwind-tables", "-fno-asynchronous-unwind-tables", "-mgeneral-regs-only", "-mstrict-align", "-fstack-usage", "-O2",
              *( ["-DFES_ENTRY_QEMU_DIAGNOSTIC"] if args.target == "qemu" else [] ),
              "-DFES_ENTRY_RAM_START=" + hex(ram_start),
              "-DFES_ENTRY_RAM_END=" + hex(ram_end), "-DFES_ENTRY_UART_BASE=" + hex(uart_base),
              "-I" + str(HERE), "-I" + str(HERE / "vendor/puff")]
    parts = (HERE / "entry.S", HERE / "entry.c", HERE / "elf_plan.c", HERE / "payload.c", HERE / "memory.c", HERE / "crc32.c", HERE / "map.c", HERE / "cache.c",
             HERE / "vendor/puff/puff.c", output / "payload.S")
    for index, source in enumerate(parts):
        run("compile-" + str(index), [*common, "-c", source, "-o", output / ("part-" + str(index) + ".o")])
    elf, raw = output / "entry.elf", output / "entry.img"
    host_lib = output / "elf_plan.so"
    run("host-plan-build", [host_cc, "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror", "-shared", "-fPIC",
                            "-ffreestanding", "-fno-builtin", "-I" + str(HERE), "-I" + str(HERE / 'vendor/puff'),
                            HERE / "elf_plan.c", HERE / 'payload.c', HERE / 'crc32.c', HERE / 'map.c', HERE / 'memory.c',
                            HERE / 'vendor/puff/puff.c', "-o", host_lib], host=True)
    symbols, cache_tables, cache_crc = cache_model.link(run, args.cross_prefix+'gcc', args.cross_prefix+'nm', env,
        [output/('part-'+str(i)+'.o') for i in range(len(parts))], HERE/'entry.ld', image_address,
        host_lib, ram_start, ram_end, uart_base, output)
    run("objcopy", [args.cross_prefix + "objcopy", "-O", "binary", elf, raw])
    required = ("_start", "__image_start", "__image_end", "__payload_start", "__payload_end", "__stack_top", "fes_entry_vectors")
    if any(name not in symbols for name in required):
        raise ValueError("entry ELF is missing required symbols")
    blob = raw.read_bytes()
    begin, end = symbols["__payload_start"] - image_address, symbols["__payload_end"] - image_address
    if (symbols["_start"] != image_address or symbols["__image_start"] != image_address or
            symbols["__image_end"] != image_address + len(blob) or end - begin != len(packed) or
            not 0 <= begin < end <= len(blob) or blob[begin:end] != packed or
            symbols["fes_entry_vectors"] % 2048 or symbols["__stack_top"] % 16 or len(blob) < 64 or
            struct.unpack_from("<Q", blob, 8)[0] != 0x80000 or
            struct.unpack_from("<Q", blob, 16)[0] != len(blob) or
            struct.unpack_from("<Q", blob, 24)[0] != 8 or blob[56:60] != b"ARM\x64"):
        raise ValueError("entry image layout or arm64 Image header differs from the diagnostic contract")
    validate_staging(image_address, image_address + len(blob), staging_lower, staging_upper, exclusions)
    library = ctypes.CDLL(str(host_lib))
    unpack = library.fes_entry_unpack
    unpack.argtypes = [ctypes.c_void_p, ctypes.c_uint64, ctypes.c_void_p, ctypes.c_uint64, ctypes.POINTER(ctypes.c_uint64)]
    encoded = (ctypes.c_uint8 * len(packed)).from_buffer_copy(packed)
    data = (ctypes.c_uint8 * len(payload_bytes))()
    written = ctypes.c_uint64()
    if (unpack(encoded, len(packed), data, len(payload_bytes), ctypes.byref(written)) != 1 or
            written.value != len(payload_bytes) or bytes(data) != payload_bytes):
        raise ValueError('freestanding gzip decoder differs from the selected native ELF')
    validate = library.fes_entry_plan_decoded_elf
    validate.argtypes = [ctypes.c_void_p, *([ctypes.c_uint64] * 7), ctypes.POINTER(Plan)]
    plan = Plan()
    if validate(data, len(payload_bytes), ram_start, ram_end, image_address, image_address + len(blob),
                decode_base, decode_capacity, ctypes.byref(plan)) != 1:
        raise ValueError("native ELF overlaps the loader, decode scratch or reserved RAM")
    stack = []
    for usage in sorted(output.glob('*.su')):
        for line in usage.read_text().splitlines():
            name, size, kind = line.rsplit('\t', 2)
            if kind != 'static' or not size.isdecimal():
                raise ValueError('unbounded entry decoder stack use')
            stack.append(dict(function=name, bytes=int(size)))
    # Sum every C frame conservatively, including mutually exclusive paths;
    # leave headroom for the fixed assembly exception save area.
    if not stack or sum(row['bytes'] for row in stack) + 1024 > 16384:
        raise ValueError('entry decoder exceeds the existing16KiB loader stack')
    if (payload.read_bytes() != payload_bytes or frozen != {str(path.relative_to(ROOT)): sha(path.read_bytes()) for path in files} or
            any(sha(Path(value["path"]).read_bytes()) != value["sha256"] for value in tools.values()) or
            (profile_bytes is not None and (profile_path.read_bytes() != profile_bytes or receipt_path.read_bytes() != receipt_bytes))):
        raise ValueError("entry build inputs changed")
    if native_sources is not None:check_native_sources()
    result = {**({"launcher_ethernet": native_ethernet} if native_ethernet else {}),
              "status": "built", "target": args.target,
              "classification": ("QEMU-only arm64 U-Boot handoff; not a Nano boot image" if args.target == "qemu" else
                                 "unqualified Nano handoff candidate; profile obligations and hardware unverified"),
              "payload_sha256": sha(payload_bytes), "entry_image_sha256": sha(blob), "entry_elf_sha256": sha(elf.read_bytes()),
              "entry_image_address": image_address, "entry_image_size": len(blob), "payload_offset": begin,
              "payload_size": len(payload_bytes), "payload_encoding": payload_codec.ENCODING,
              "payload_stored_size": len(packed), "payload_stored_sha256": sha(packed),
              "decode_base": decode_base, "decode_capacity": decode_capacity,
              "crc32_implementation": "arm64-ieee-crc32-aligned64-v1", "crc32_feature_required": True,
              "segment_copy": "aligned64-with-bounded-byte-edges-v1",
              "temporary_cache": "owned-el2-identity-v1", "cache_map_address": symbols['fes_entry_tables'],
              "cache_map_bytes": len(cache_tables), "cache_map_crc32": cache_crc, "cache_map_sha256": sha(cache_tables),
              "host_plan_sha256": sha(host_lib.read_bytes()),
              "stack_usage": stack, "native_entry": plan.entry,
              "objects": {"part-"+str(i)+".o": sha((output/("part-"+str(i)+".o")).read_bytes()) for i in range(len(parts))},
              "segments": [{name: getattr(plan.segments[i], name) for name, _ in Segment._fields_} for i in range(plan.count)],
              "ram_start": ram_start, "ram_end": ram_end, "uart_base": uart_base,
              "staging_start": image_address, "staging_end": image_address + len(blob),
              "staging_exclusions": exclusions,
              "firmware_profile_sha256": sha(profile_bytes) if profile_bytes is not None else None,
              "native_build_sha256": sha(receipt_bytes) if receipt_bytes is not None else None,
              "native_build_sources": native_sources,
              "native_program":receipt['program'] if receipt_bytes is not None else None,
              "configuration_retained":receipt.get("configuration_retained",False) if args.target=='de25-nano' else False,
              "usb_control":native_usb_control,"usb_shared":receipt.get("usb_shared",False) if args.target=='de25-nano' else False,"usb_input":receipt.get('usb_input') if args.target=='de25-nano' else None,
              "hps_context":native_context,
              "hps_context_sha256":hps.digest(native_context) if native_context is not None else None,
              "hps_io":native_io,
              "hps_io_sha256":hps.digest(native_io) if native_io is not None else None,
              "cpu_mapping":native_cpu_map,
              "cpu_mapping_sha256":hps.digest(native_cpu_map) if native_cpu_map is not None else None,
              "hps_control":native_control,
              "hps_control_sha256":hps.digest(native_control) if native_control is not None else None,
              "hps_configuration":native_configuration,
              "hps_configuration_sha256":hps.digest(native_configuration) if native_configuration is not None else None,
              "hps_reader_memory":native_reader_memory,
              "hps_reader_memory_sha256":hps.digest(native_reader_memory) if native_reader_memory is not None else None,
              "hps_ddr_read":native_ddr_read,
              "hps_ddr_read_sha256":hps.digest(native_ddr_read) if native_ddr_read is not None else None,
              "hps_computer":native_computer,
              "hps_computer_sha256":hps.digest(native_computer) if native_computer is not None else None,
              "hps_rom":native_rom,
              "hps_rom_sha256":hps.digest(native_rom) if native_rom is not None else None,
              "computer_reload":native_reload,
              "menu_present":native_menu_present,"hps_menu_read":native_menu_read,
              "hps_menu_read_sha256":hps.digest(native_menu_read) if native_menu_read else None,
              "computer_storage_return":native_storage_return,
              "selected_programs":native_selected_programs,"tenfoot_serial":native_tenfoot_serial,"initial_tape":native_initial_tape,
              "initial_tape_memory":native_tape_memory,
              "initial_tape_memory_sha256":hps.initial_tape.memory_digest(native_tape_memory) if native_tape_memory else None,
              **({"shared_core_shell": True} if native_shared_shell else {}),
              **({"de25_standard_cores": True} if native_de25_standard else {}),
              **({"pr_shell": True} if native_pr_shell else {}),
              **({"agent_controllable": True} if native_agent_controllable else {}),
              **({"sd_adma2": True, "sd_dma_base": native_sd_dma_base, "sd_dma_bytes": native_sd_dma_bytes} if native_sd_adma2 else {}),
              **({"sd_shared": True} if native_sd_shared else {}),
              **({"spectrum48_program": native_spectrum_program,
                  "spectrum48_program_sha256": hps.digest(native_spectrum_program)} if native_spectrum_program else {}),
              "hps_menu_project":receipt.get('hps_menu_project'),"hps_menu_program":native_menu_program,
              "hps_menu_program_sha256":hps.digest(native_menu_program) if native_menu_program else None,
              "hps_program_platform":native_program_platform,
              "hps_program_platform_sha256":hps.digest(native_program_platform) if native_program_platform is not None else None,
              "hps_project":receipt['hps_project'] if native_context is not None else None,
              "sources": frozen, "tools": tools, "environment": env, "commands": commands,
              "limitations": ["no physical Nano, DDR, peripheral, DMA, bridge or reset proof",
                              "payload hashes are not signatures; U-Boot device quiescence is a separate obligation",
                              "all other CPUs and DMA masters must already be quiescent"]}
    (output / "result.json").write_text(json.dumps(result, indent=2, sort_keys=True) + "\n")
    print("Built", args.target, "entry image:", raw)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, subprocess.SubprocessError, struct.error) as error:
        raise SystemExit("native entry build: " + str(error))
