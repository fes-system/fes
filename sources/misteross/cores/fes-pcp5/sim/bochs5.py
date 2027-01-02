#!/usr/bin/env python3
"""Compile and run the PCP5 RTL lockstep against the stock, pre-MMX Bochs Pentium."""
from __future__ import annotations

import argparse
import fcntl
import hashlib
import inspect
import json
import os
from pathlib import Path
import shlex
import shutil
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT))
from scripts import fes_i386_oracle as shared

FLAGS = tuple('--enable-cpu-level=5' if flag.startswith('--enable-cpu-level=') else flag
              for flag in shared.BOCHS_CONFIGURE)
LIBRARIES = ('cpu/libcpu.a', 'cpu/fpu/libfpu.a', 'cpu/softfloat3e/libsoftfloat.a', 'cpu/cpudb/libcpudb.a')


def digest(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def oracle(jobs: int, download: bool) -> tuple[Path, list[Path]]:
    """Cache level 5 privately; changes to any source/tool input select a fresh directory."""
    root = ROOT / 'build/sim/fes-pcp5/bochs5'
    root.mkdir(parents=True, exist_ok=True)
    with (root / 'source.lock').open('w') as source_lock:
        fcntl.flock(source_lock, fcntl.LOCK_EX)
        source = shared.bochs_source(download)
    compiler = shared._compiler()
    key = shared._inputs_key(inspect.getsource(oracle), shared.PROVISIONER_SHA256,
                             shared.BOCHS_REVISION, FLAGS, LIBRARIES, shared.CXXFLAGS, compiler,
                             subprocess.check_output([compiler, '--version']),
                             *(digest(shared.SIM / name) for name in shared.ORACLE_SOURCES),
                             digest(HERE / 'bochs5-adapter.patch'))
    directory = root / key
    with (root / (key + '.lock')).open('w') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if not directory.is_dir():
            with tempfile.TemporaryDirectory(dir=root) as temporary:
                stage = Path(temporary) / 'artifact'
                tree = stage / 'bochs'
                shutil.copytree(source / 'bochs', tree)
                instrument = tree / 'instrument/fes'
                instrument.mkdir()
                shutil.copy2(tree / 'instrument/stubs/Makefile.in', instrument / 'Makefile.in')
                shutil.copy2(shared.SIM / 'bochs/instrument.h', instrument)
                log = root / (key + '.build.log')
                log.write_text('')
                print('Building pinned Bochs CPU level 5 with the pentium model', flush=True)
                shared._run(['./configure', *FLAGS, 'CXX=' + compiler], tree, log)
                for library in LIBRARIES:
                    archive = Path(library)
                    shared._run(['make', '-j', str(jobs), archive.name], tree / archive.parent, log)
                adapter = stage / 'bochs_oracle.cpp'
                shutil.copy2(shared.SIM / adapter.name, adapter)
                shared._run(['patch', '--fuzz=0', '--no-backup-if-mismatch', str(adapter),
                             str(HERE / 'bochs5-adapter.patch')], stage, log)
                includes = [f'-I{tree}', f'-I{instrument}', f'-I{shared.SIM}']
                for src, obj in ((tree / 'gui/paramtree.cc', 'paramtree.o'), (adapter, 'adapter.o')):
                    shared._run([compiler, *shared.CXXFLAGS, *includes, '-c', str(src),
                                 '-o', str(stage / obj)], stage, log)
                stage.rename(directory)
    tree = directory / 'bochs'
    inputs = [directory/'adapter.o', directory/'paramtree.o', *(tree/lib for lib in LIBRARIES)]
    return directory, inputs


def vga_library(directory: Path) -> Path:
    """Isolate Bochs VGA's stand-alone platform globals from the CPU oracle's globals."""
    tree = directory / 'bochs'
    sim = ROOT / 'cores/fes-pc386/sim'
    sources = [tree/'iodev/display/vgacore.cc', tree/'iodev/display/vga.cc', tree/'iodev/display/ddc.cc',
               tree/'gui/gui.cc', tree/'gui/paramtree.cc', sim/'vga_reference.cpp']
    headers = [sim/'vga_reference.h', sim/'pc386_presenter_model.h']
    key = shared._inputs_key(inspect.getsource(vga_library), directory.name, *(digest(p) for p in sources + headers))
    cache = directory.parent / ('vga-' + key)
    cache.mkdir(exist_ok=True)
    lib = cache / 'libpcp5_bochs_vga.so'
    with (cache / 'build.lock').open('w') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if not lib.is_file():
            exports = cache / 'vga.map'
            exports.write_text('{ global: extern "C++" { "pc386::make_vga_reference(bool)"; }; local: *; };\n')
            with tempfile.TemporaryDirectory(dir=cache) as stage:
                output = Path(stage) / lib.name
                subprocess.run([shared._compiler(), '-std=c++17', '-O2', '-fPIC', '-shared', '-Wl,-z,defs',
                                '-Wl,--version-script=' + str(exports), f'-I{tree}', f'-I{tree}/instrument/fes',
                                f'-I{tree}/gui', f'-I{tree}/iodev', f'-I{sim}', *sources, '-o', output], check=True)
                output.rename(lib)
    return lib


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--download', action='store_true', help='fetch the pinned Bochs revision if missing')
    group = parser.add_mutually_exclusive_group()
    group.add_argument('--cmps', action='store_true', help='check both CMPS operands, REP exits and restart')
    group.add_argument('--stores', action='store_true', help='check real-mode STOS and register/immediate arithmetic on memory')
    group.add_argument('--divide', action='store_true', help='check real-mode DIV/IDIV and divide-error delivery')
    group.add_argument('--string-io', action='store_true', help='check Pentium INS and OUTS through the AT ISA sequencer')
    group.add_argument('--mode-controls', action='store_true', help='check live 16-bit DPMI control state and mode entry/exit')
    group.add_argument('--v86', action='store_true', help='check virtual 8086 entry, exits, IOPL traps and the I/O bitmap')
    group.add_argument('--census', action='store_true', help='run every flat ring-0 32-bit instruction form on the Pentium oracle and the RTL')
    group.add_argument('--census-paged', action='store_true', help='run every flat ring-0 32-bit instruction form with paging on, on the Pentium oracle and the RTL')
    group.add_argument('--census16', action='store_true', help='run every 16-bit protected-mode instruction form on the Pentium oracle and the RTL')
    group.add_argument('--census-real', action='store_true', help='run every real-mode instruction form on the Pentium oracle and the RTL')
    group.add_argument('--census-user16', action='store_true', help='run every ring-3 16-bit instruction form on the Pentium oracle and the RTL')
    group.add_argument('--census-v86', action='store_true', help='run every virtual 8086 instruction form on the Pentium oracle and the RTL')
    group.add_argument('--descriptor', action='store_true', help='check protected selector loads, table bounds and cache rights')
    group.add_argument('--dos-helpers', action='store_true', help='check real-mode instructions used after the FreeDOS banner')
    group.add_argument('--kernel', action='store_true', help='check real-mode kernel far jumps and selector loads')
    group.add_argument('--helpers', action='store_true', help='check BIOS stack, LOOP, rotates and sign extension')
    group.add_argument('--scas', action='store_true', help='check real-mode SCAS, REP exits, restart and register NOT')
    group.add_argument('--movs', action='store_true', help='check real-mode MOVS, precise faults and REP interrupt restart')
    group.add_argument('--compare', action='store_true', help='check masked x87 comparisons and FNSTSW AX')
    group.add_argument('--fp32', action='store_true', help='check masked FST and FSTP m32real against the Pentium')
    group.add_argument('--boot', action='store_true', help='check the reset sequencer and protected-mode transition')
    parser.add_argument('--boot-disk', action='store_true', help='run the system/VGA ROMs with the locked read-only FreeDOS disk')
    parser.add_argument('--bios', type=Path, help='locked 64 KiB Bochs system ROM; used with --boot')
    parser.add_argument('--vgabios', type=Path, help='locked VGA option ROM, default next to --bios')
    parser.add_argument('--high-clock', action='store_true', help='build the RTL the packages build, the high-clock variant')
    parser.add_argument('--jobs', type=int, default=4)
    parser.add_argument('--build-only', action='store_true', help='build the independent oracle only')
    args = parser.parse_args()
    if args.boot_disk and not args.boot:
        parser.error('--boot-disk requires --boot')
    if (args.bios or args.vgabios) and not args.boot:
        parser.error('--bios is used with --boot')
    if args.jobs < 1:
        parser.error('--jobs must be positive')
    directory, inputs = oracle(args.jobs, args.download)
    if args.build_only:
        return
    sim = ROOT / 'build/sim/fes-pcp5'
    rtl = [HERE.parent / 'rtl/pcp5_uv.sv']
    top = 'pcp5_uv'
    label = 'bochs5-uv'
    test = HERE / 'bochs5_uv_tb.cpp'
    arguments = []
    verilator_options = []
    headers = []
    at_test = args.census or args.census_paged or args.census16 or args.census_real or args.census_user16 or args.census_v86 or args.v86 or args.mode_controls or args.dos_helpers or args.kernel or args.movs or args.scas or args.helpers or args.string_io or args.divide or args.stores or args.cmps
    if args.boot or args.fp32 or args.compare or at_test:
        common = ROOT / 'cores/fes-common/rtl/i386'
        arithmetic = [common / ('fes_x87_' + name + '.sv') for name in
                      ('pkg', 'fast', 'slow', 'core', 'round', 'trans_pkg', 'trans_rom', 'trans')]
        if args.compare:
            rtl = [*arithmetic, HERE.parent/'rtl/pcp5_fp.sv']
        else:
            rtl = [*arithmetic, *rtl, HERE.parent/'rtl/pcp5_fp.sv', HERE.parent/'rtl/pcp5_exec.sv']
    if args.descriptor:
        rtl = [HERE.parent/'rtl/pcp5_descriptor.sv']
        test, top, label = HERE/'bochs5_descriptor_tb.cpp', 'pcp5_descriptor', 'bochs5-descriptor'
    if args.compare:
        test, top, label = HERE/'bochs5_compare_tb.cpp', 'pcp5_fp', 'bochs5-compare'
    if args.fp32:
        test, top, label = HERE/'bochs5_fp32_tb.cpp', 'pcp5_exec', 'bochs5-fp32'
    if args.compare or args.fp32:
        rtl.append(HERE/'bochs5_x87_deposit.vlt')
    if args.boot or at_test:
        rtl.append(common/'fes_i386_pkg.sv')
        rtl.extend(HERE.parent/'rtl'/name for name in (
            'pcp5_divide.sv', 'pcp5_descriptor.sv', 'pcp5_gate32.sv', 'pcp5_task32.sv', 'pcp5_boot16.sv', 'pcp5_system_exec.sv',
            'pcp5_page_walk.sv', 'pcp5_page_map.sv', 'pcp5_ram.sv', 'pcp5_cached_exec.sv',
            'pcp5_at_memory.sv', 'pcp5_at_cpu.sv'))
    if at_test:
        pic = ROOT/'cores/fes-common/vendor/kf8259'
        verilator_options = ['-I' + str(pic)]
        headers = sorted(pic.glob('*.svh'))
        rtl.extend([ROOT/'cores/fes-pc386/sim/pc386.vlt', ROOT/'cores/fes-pc386/rtl/pc386_io.sv',
                    ROOT/'cores/fes-pc386/rtl/pc386_pic.sv', *sorted(pic.glob('*.sv')), HERE/'at_irq_probe.sv'])
        test, top = HERE/'bochs5_strings_tb.cpp', 'at_irq_probe'
        mode = next(name for name in ('census', 'census_paged', 'census16', 'census_real', 'census_user16', 'census_v86', 'v86', 'mode_controls', 'dos_helpers', 'kernel', 'helpers', 'scas', 'movs', 'string_io', 'divide', 'stores', 'cmps') if getattr(args, name)).replace('_', '-')
        label = 'bochs5-' + mode
        arguments = [mode]
    if args.boot:
        from scripts import build_pc386_firmware as firmware
        rom = args.bios if args.bios else firmware.images(args.download, args.jobs)['bios']
        lock = json.loads((ROOT/'cores/fes-pc386/firmware/firmware.lock').read_text())['images']['bios']
        if rom.stat().st_size != lock['bytes'] or digest(rom) != lock['sha256']:
            parser.error('BIOS differs from the pc386 firmware lock')
        vga = args.vgabios or rom.with_name('pc386-vgabios.bin')
        vga_lock = json.loads((ROOT/'cores/fes-pc386/firmware/firmware.lock').read_text())['images']['vgabios']
        if vga.stat().st_size != vga_lock['bytes'] or digest(vga) != vga_lock['sha256']:
            parser.error('VGA BIOS differs from the pc386 firmware lock')
        inputs.append(vga_library(directory))
        arguments = [str(rom.resolve()), str(vga.resolve())]
        rtl = [*rtl, *(ROOT/'cores/fes-pc386/rtl'/name for name in ('pc386_rate.sv', 'pc386_kbc.sv', 'pc386_sysctl.sv',
                                                           'pc386_ram.sv', 'pc386_io.sv', 'pc386_ata.sv', 'pc386_vga_scanout.sv', 'pc386_vga.sv')),
               HERE/'pcp5_boot_probe.sv']
        # pc386_kbc includes the generated fes.computer opcodes.
        verilator_options.append('-I' + str(ROOT/'cores/fes-common/generated'))
        test = HERE/'bochs5_boot_tb.cpp'
        top = 'pcp5_boot_probe'
        label = 'bochs5-boot'
        if args.boot_disk:
            from scripts import build_pc386_freedos_image as freedos
            import at_system
            disk = freedos.image(args.download, args.jobs)
            if digest(disk) != 'ebe980026a3fe6fd771a4a3303c9de052248b149dd82b0f4189623f4579a8b7e':
                parser.error('PCP5 boot disk differs from its measured FreeDOS fixture')
            label += '-disk'
            board_sources = at_system.sources(sim/'bochs5-boot-disk-src')
            # Only the verifier reads this file. Guest memory receives every
            # boot sector and kernel byte through real ATA port transactions.
            with disk.open('rb') as stream:
                partition = int.from_bytes(stream.read(512)[454:458], 'little')
            kernel = sim/'bochs5-boot-disk-src/KERNEL.SYS'
            with kernel.open('wb') as target:
                subprocess.run(['mtype', '-b', '-i', f'{disk}@@{partition*512}', '::KERNEL.SYS'],
                               check=True, stdout=target)
            if digest(kernel) != freedos.lock()['packages']['kernel']['build']['sha256']:
                parser.error('KERNEL.SYS extracted from the disk differs from freedos.lock')
            arguments.extend([str(disk), str(kernel)])
            rtl.append(next(path for path in board_sources if path.name=='pc386_rtc.sv'))
            board_parameters = at_system.build.machine_parameters('486dx')
            disk_parameters = {name: board_parameters[name] for name in ('RTC_N', 'RTC_D', 'ATA_RESET_CLOCKS')}
            verilator_options.extend(['-DPCP5_DISK_BOOT', *(f'-G{k}={v}' for k, v in disk_parameters.items())])
    if args.high_clock:
        verilator_options.append('-DPCP5_HIGH_CLOCK')
        label += '-high-clock'
    obj = sim / (label + '-obj')
    command = [os.environ.get('VERILATOR', 'verilator'), '--cc', '--exe', '--build', '-j', str(args.jobs),
               *verilator_options, '--top-module', top, '--Mdir', str(obj), '-CFLAGS', f'-I{shared.SIM} -I{directory}/bochs -I{directory}/bochs/instrument/fes -I{ROOT}/cores/fes-pc386/sim',
               '-LDFLAGS', shlex.join([str(p) for p in inputs]), *[str(p) for p in rtl], str(test), str(HERE / 'bochs5_platform.cpp')]
    receipt = {'source_revision': shared.BOCHS_REVISION, 'cpu_model': 'pentium', 'cpu_level': 5,
               'configure': FLAGS, 'build_key': directory.name, 'rtl_sha256': {p.name: digest(p) for p in rtl + headers},
               'test_sha256': {p.name: digest(p) for p in
                               (test, HERE/'bochs5_platform.cpp', Path(__file__))},
               'linked_sha256': {p.name: digest(p) for p in inputs}}
    if args.boot:
        receipt['test_sha256']['bochs5_boot_disk.h'] = digest(HERE/'bochs5_boot_disk.h')
        if args.boot_disk:
            receipt['board_parameters'] = disk_parameters
            receipt['disk_sha256'] = digest(disk)
            receipt['kernel_sha256'] = digest(kernel)
        receipt['test_sha256']['bochs5_boot_video.h'] = digest(HERE/'bochs5_boot_video.h')
        receipt['test_sha256']['refill.h'] = digest(HERE/'refill.h')
        receipt['test_sha256']['pc386_ddr_model.h'] = digest(ROOT/'cores/fes-common/sim/i386/pc386_ddr_model.h')
        receipt['bios_sha256'] = digest(rom)
        receipt['vgabios_sha256'] = digest(vga)
    elif at_test:
        for header in ('bochs5_bios_helpers.h', 'bochs5_divide_cases.h', 'bochs5_memory_alu.h', 'bochs5_kernel.h', 'bochs5_frame_helpers.h', 'bochs5_dos_helpers.h', 'bochs5_mode_helpers.h', 'bochs5_v86.h', 'bochs5_census.h', 'refill.h'):
            receipt['test_sha256'][header] = digest(HERE/header)
    elif not (args.fp32 or args.compare or args.descriptor):
        receipt['test_sha256']['uv_sim.h'] = digest(HERE/'uv_sim.h')
    subprocess.run(command, cwd=sim, check=True)
    if args.boot_disk and any(digest(p) != receipt['rtl_sha256'][p.name] for p in rtl):
        raise RuntimeError('RTL changed while compiling the Bochs boot-disk probe')
    result = subprocess.run([str(obj / ('V'+top)), *arguments], text=True, capture_output=True)
    print(result.stdout, end='')
    print(result.stderr, end='', file=sys.stderr)
    result.check_returncode()
    receipt['result'] = json.loads(result.stdout)
    (sim / (label + '.json')).write_text(json.dumps(receipt, indent=2) + '\n')


if __name__ == '__main__':
    main()
