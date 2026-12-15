#!/usr/bin/env python3
"""Boot the P5 on the DE25 AT machine and DDR window in host simulation."""
import argparse
import hashlib
import json
import os
import re
from pathlib import Path
import subprocess
import sys

CORE = Path(__file__).resolve().parents[1]
ROOT = CORE.parents[1]
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(CORE))
import at_machine
from boards.de25nano.pc386 import build, sim as board
from boards.de25nano.pcp5 import clocks, lean

sim = board.sim


def sources(output):
    # Select the motherboard without adding a 486 execution engine or read cache.
    swap = board.derived_sources(output, drop_presenter=True)
    selected = {path.name: dest.read_bytes() for path, dest in swap.items()}
    selected = lean.configure(selected)
    selected['pc386_system.sv'] = at_machine.connect(selected['pc386_system.sv'], at_machine.CONNECTION.read_bytes())
    for original, derived in swap.items():
        derived.write_bytes(selected[original.name])
    guard = output / board.COMMON_GUARD.name
    guard.write_bytes(board.derive.retarget_window_guard(board.COMMON_GUARD.read_bytes())[0])
    shared = ROOT / 'cores/fes-common/rtl/i386'
    packages = [shared/'fes_i386_pkg.sv', shared/'fes_i386_tlb.sv', *(shared/f'fes_x87_{part}.sv'
                for part in ('pkg', 'fast', 'slow', 'core', 'round', 'trans_pkg', 'trans_rom', 'trans'))]
    # pcp5_exec.sv imports the memory format type declared in pcp5_fp.sv.
    fp = CORE/'rtl/pcp5_fp.sv'
    cpu = (fp, *sorted(path for path in (CORE/'rtl').glob('*.sv') if path != fp))
    excluded = {*sim.CPU_RTL, sim.CORE / 'rtl/pc386_disk.sv', sim.CORE / 'rtl/pc386_presenter.sv',
                sim.CORE / 'rtl/pc386_snapshot.sv'}
    motherboard = [swap.get(p, p) for p in sim.SYSTEM_RTL if p not in excluded]
    return (*packages, *cpu, *motherboard, *board.DE25_RTL, guard)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--disk', type=Path, help='read-only partitioned DOS image, defaults to the locked FreeDOS disk')
    parser.add_argument('--quake-bench', action='store_true', help='build the PCP5 Quake full-disk testbench')
    parser.add_argument('--build-only', action='store_true')
    parser.add_argument('--fes-bios', choices=('probe', 'boot'),
                        help='experimental FES AT ROM with a short Setup/IDE probe or a full boot')
    parser.add_argument('--download', action='store_true', help='provision the locked firmware/disk if missing')
    parser.add_argument('--jobs', type=int, default=4)
    parser.add_argument('--clock', choices=clocks.PROFILES, default=clocks.DEFAULT_PROFILE, help='machine PLL and AT device rates')
    args = parser.parse_args()
    if args.fes_bios and args.quake_bench:
        parser.error('the Quake benchmark requires the production ROM')
    if args.fes_bios == 'probe' and (args.disk or args.build_only):
        parser.error('the BIOS probe runs its own disposable disk')
    if args.quake_bench and (not args.build_only or args.clock != 'bringup'):
        parser.error('--quake-bench requires --build-only --clock bringup')
    sim.OUTPUT = ROOT / 'build/sim/fes-pcp5'
    define = clocks.rtl_define(args.clock)
    if define:
        sim.OUTPUT /= args.clock
    if args.fes_bios:
        sim.OUTPUT /= 'fes-at'
        rom = board.at_bios().simulation_rom(sim.OUTPUT, args.download, args.jobs)
    else:
        rom = ROOT / 'build/firmware/pc386/pc386-rom.hex'
        if not rom.exists():
            sim.firmware.write_rom_hex(sim.firmware.images(args.download, args.jobs))
        build.sealer.check_rom(ROOT)
    name = 'quake-machine' if args.quake_bench else 'machine'
    selected = sources(sim.OUTPUT/(name+'-src')/'rtl')
    with clocks.select(build, args.clock) as selected_clock:
        # The status ring is on, whatever the producer's STATUS_RING:
        # system_tb checks its records.
        parameters = {**build.machine_parameters('486dx'), 'ROM_HEX': f'"{rom}"', 'I486': "1'b1",
                      'VBE': f"1'b{build.VBE}", 'STATUS_RING': "1'b1"}
    # Empty optional debug outputs are intentional on this simulation top.
    verilator = os.environ.get('VERILATOR', 'verilator')
    board_lint = [CORE/'sim/at_board.vlt']
    if sim.verilator_supports_procassinit(verilator):
        board_lint.append(CORE/'sim/at_board_5054.vlt')
    bench_flags = f'-DFES_PC386_DE25 -DFES_PCP5_QUAKE -I{CORE}/sim' if args.quake_bench else '-DFES_PC386_DE25'
    if args.quake_bench:
        selected = (*selected, CORE/'sim/quake_pc_probe.sv')
        # Freeze the paths the compiler actually reads, including the generated
        # lean motherboard. An independently rebuilt game run can compare bytes.
        def sha(path):
            return hashlib.sha256(path.read_bytes()).hexdigest()
        include_dirs = (sim.COMMON/'generated', sim.COMMON/'vendor/kf8259', sim.COMMON/'vendor/kf8253',
                        board.HERE/'generated')
        dependencies = set(selected)
        todo = list(selected)
        while todo:
            source = todo.pop()
            for include_name in re.findall(rb'(?m)^\s*`include\s+"([^"]+)"', source.read_bytes()):
                path = next((folder/os.fsdecode(include_name) for folder in (source.parent,*include_dirs)
                             if (folder/os.fsdecode(include_name)).is_file()), None)
                if path is None:
                    raise ValueError(f'unresolved Verilator include {include_name!r} in {source}')
                if path not in dependencies:
                    dependencies.add(path)
                    todo.append(path)
        inputs = [*sorted(dependencies), *board_lint, CORE/'sim/quake_system.inc', sim.CORE/'sim/system_tb.cpp',
                  sim.CORE/'sim/pc386_ddr_model.h', rom, Path(__file__)]
        digests = {p.name: sha(p) for p in inputs}
        if len(digests)!=len(inputs):
            raise ValueError('ambiguous source basename in Quake build receipt')
    sim.verilate(verilator, name, 'pc386_de25_sim', selected,
                 sim.CORE/'sim/system_tb.cpp', [], args.jobs, parameters,
                 include=(board.HERE/'generated',),
                 flags=(*map(str, board_lint), '-Wno-TIMESCALEMOD', '-Wno-PINCONNECTEMPTY',
                        f'-I{board.HERE / "generated"}', '--prefix','Vpc386_system',
                        '-CFLAGS',bench_flags), defines=('FES_PC386_DE25',) + ((define,) if define else ()))
    if args.quake_bench:
        binary = sim.OUTPUT/name/'obj/Vpc386_system'
        if any(sha(p) != digests[p.name] for p in inputs):
            raise RuntimeError('Quake motherboard input changed during compilation')
        receipt = {'model': 'pcp5', 'clock_profile': args.clock, 'clock_hz': selected_clock['hz'],
                   'binary_sha256': sha(binary), 'source_sha256': digests, 'parameters': parameters,
                   'verilator': subprocess.check_output([verilator, '--version'], text=True).strip()}
        (sim.OUTPUT/name/'quake-build.json').write_text(json.dumps(receipt, indent=2) + '\n')
    if args.build_only:
        return 0
    if args.fes_bios == 'probe':
        return board.at_bios().run_probe(sim.OUTPUT/'machine/obj/Vpc386_system', sim.OUTPUT, 'Pentium',
                                         selected_clock['hz'], args)
    if args.disk:
        disk = args.disk.resolve()
    else:
        base = sim.freedos.image(args.download, args.jobs)
        disk = sim.fixture_with(args, 'machine', 'input_test.asm', 'INPUT.COM', base)
    command = [sim.OUTPUT/'machine/obj/Vpc386_system','--disk',disk,'--clock-hz',str(selected_clock['hz'])]
    return subprocess.call(command, cwd=ROOT)


if __name__ == '__main__':
    sys.exit(main())
