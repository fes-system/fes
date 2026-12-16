#!/usr/bin/env python3
"""FreeDOS to the prompt on the DE25 pc386 machine, through the board's window.

system_tb (cores/fes-pc386/sim) on pc386_de25_sim: the derived pc386_system
(derive.py: no display plane), the model --model names as the producer
builds its CPU: the 486SX (I486, the default) or the i486DX (I486,
X87_PRESENT and i486dx/derive.py's CPU),
behind fes_de25_hps_window's guards, rebase and bounds and
fes_de25_window_arbiter, built with FES_PC386_DE25. Supports the
system suite, FLOPTEST.COM (floppy), and A: floppy boot (floppy-boot)
across the board's paged-ATA and AT floppy storage endpoints. Host-only:
no kit, package or routed result.

    python3 boards/de25nano/pc386/sim.py [--model 486sx|486dx] [--suite system|floppy|floppy-boot] [--download] [--jobs N]
"""
from pathlib import Path
import argparse
import importlib
import importlib.util
import json
import os
import re
import subprocess
import sys

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(HERE))
from scripts import build_pc386_freedos_image as freedos  # noqa: E402
from scripts import sim_fes_pc386 as sim  # noqa: E402
import derive  # noqa: E402

# pc386/build.py's I486, read from its source so the bench needs none of the producer's imports.
I486 = int(re.search(r'^I486 = (\d)$', (HERE / 'build.py').read_text(), re.M).group(1))
i486dx = importlib.import_module('i486dx.derive')
MODELS = ('486sx', '486dx')

COMMON_GUARD = ROOT / 'cores/fes-common/rtl/fes_hps_ddr_guard.v'
DE25_RTL = (HERE / 'pc386_de25_ata_paged.sv',
            HERE / 'fes_de25_hps_window.v', HERE / 'fes_de25_window_arbiter.v', HERE / 'fes_de25_window_unpack.v',
            HERE / 'fes_de25_pc386_standard.v', HERE / 'sim/pc386_de25_sim.sv')


def derived_sources(output: Path, model: str = MODELS[0], *, drop_presenter: bool = False) -> dict[Path, Path]:
    """The DE10 files derive.py changes, written for this build, including the re-armed presenter when present;
    for DE25 486SX pc386 the presenter is omitted when drop_presenter is set, and for 486DX its pc386_system's CPU is retargeted."""
    output.mkdir(parents=True, exist_ok=True)
    rtl = ROOT / 'cores/fes-pc386/rtl'
    common = ROOT / 'cores/fes-common/rtl'
    result = {}
    for name, step in (('pc386_machine.sv', derive.retarget_machine), ('pc386_system.sv', derive.retarget_system),
                       ('pc386_at_core.sv', derive.retarget_at_core), ('pc386_ata.sv', derive.retarget_ata),
                       ('pc386_rtc.sv', derive.retarget_rtc), ('pc386_vga.sv', derive.retarget_vga),
                       ('pc386_vga_scanout.sv', derive.retarget_vga_scanout)):
        kwargs = {'drop_presenter': drop_presenter} if name in ('pc386_machine.sv', 'pc386_system.sv') else {}
        data, _ = step((rtl / name).read_bytes(), **kwargs)
        if model == '486dx' and name == 'pc386_system.sv':
            data, _ = derive.retarget_system_cpu(data)
        (output / name).write_bytes(data)
        result[rtl / name] = output / name
    storage_data, _ = derive.retarget_storage((common / 'fes_computer_storage.v').read_bytes())
    (output / 'fes_computer_storage.v').write_bytes(storage_data)
    result[common / 'fes_computer_storage.v'] = output / 'fes_computer_storage.v'
    if not drop_presenter:
        presenter = ROOT / derive.PRESENTER_UPSTREAM
        guarded, _ = derive.retarget_presenter_loaded(presenter.read_bytes())
        result[presenter] = output / presenter.name
        result[presenter].write_bytes(guarded)
    if model == '486dx':
        for old, new in zip(sim.CPU_RTL, i486dx.sim_sources(output.parent / 'i486dx', ROOT, rename=True)):
            if old != new:
                result[old] = new
    return result


def at_bios():
    return importlib.import_module('cores.fes-pc386.firmware.fes_at.build')


def system_testbench(args) -> Path:
    """system_tb on pc386_de25_sim, at the model's own DE25 rates, as sim.system_testbench builds pc386_system."""
    existing = sim.OUTPUT / 'system' / 'obj' / 'Vpc386_system'
    if getattr(args, 'reuse_binary', False) and existing.is_file():
        return existing
    # The producer's own module, loaded here and not at import: it brings the board and the toolchain with it.
    spec = importlib.util.spec_from_file_location('de25_pc386_build', HERE / 'build.py')
    build = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(build)
    if getattr(args, 'fes_bios', False):
        rom = at_bios().simulation_rom(sim.OUTPUT, args.download, args.jobs)
    else:
        images = sim.firmware.images(args.download, args.jobs)
        rom = sim.firmware.write_rom_hex(images)
    # The model's parameters as the producer elaborates them (build.py machine_parameters: its guest rates at
    # its own machine clock, the CPU identity, VBE, and for the 486DX the 387), except that the top declares
    # I486 and VBE as bits; pc386_de25_sim passes them to pc386_system (tests/test_de25_i486dx.py elaborates
    # them). The 486SX's X87_PRESENT is pc386_system's own 0, which the producer leaves unset; the bench's top
    # defaults to 1, so the bench sets it for both models.
    # The status ring is on, whatever the producer's STATUS_RING: system_tb checks its records.
    parameters = {**build.machine_parameters(args.model), 'ROM_HEX': f'"{rom}"', 'I486': f"1'b{I486}",
                  'VBE': f"1'b{build.VBE}", 'X87_PRESENT': 1 if args.model == '486dx' else 0,
                  'STATUS_RING': "1'b1"}
    # Under rtl/, so the bench's .vlt waivers for those files apply as they do on the DE10.
    swap = derived_sources(sim.OUTPUT / 'derived' / 'rtl', args.model, drop_presenter=True)
    missing = set(swap) - set(sim.SYSTEM_RTL)
    if missing:
        raise sim.SimError(f'derived files are not in the system RTL: {sorted(map(str, missing))}')
    guard = COMMON_GUARD
    derived_guard = sim.OUTPUT / 'derived' / 'rtl' / guard.name
    derived_guard.write_bytes(derive.retarget_window_guard(guard.read_bytes())[0])
    excluded = {
        ROOT / 'cores/fes-pc386/rtl/pc386_disk.sv',
        ROOT / derive.PRESENTER_UPSTREAM,
        ROOT / 'cores/fes-pc386/rtl/pc386_snapshot.sv',
    }
    rtl = tuple(swap.get(path, path) for path in sim.SYSTEM_RTL if path not in excluded) + DE25_RTL + (derived_guard,)
    board_lint = ()
    if args.model == '486dx':
        rtl += (HERE / 'i486dx' / build.DX_READ_CACHE,)
        board_lint = ('-Wno-UNUSEDPARAM',)
        if getattr(args, 'fes_bios', False):
            board_lint += (str(HERE / 'fes_at.vlt'),)
    sim.verilate(args.verilator, 'system', 'pc386_de25_sim', rtl, sim.CORE / 'sim/system_tb.cpp', [], args.jobs,
                 parameters, include=(HERE / 'generated',),
                 flags=(*board_lint, '-Wno-TIMESCALEMOD', '-Wno-SYNCASYNCNET', f'-I{HERE / "generated"}',
                        '--prefix', 'Vpc386_system', '-CFLAGS', '-DFES_PC386_DE25'),
                 defines=('FES_PC386_DE25',))
    return sim.OUTPUT / 'system' / 'obj' / 'Vpc386_system'


# The bench runs FINAL_WINDOW_FRAMES 720p frame times after the input exercise and
# the gate wants all but one of their rasters, so a late freeze cannot pass.
FINAL_WINDOW_FRAMES = 4
FINAL_WINDOW_RASTERS = FINAL_WINDOW_FRAMES - 1


def raster_completed_after_prompt(frame: dict, *, require_lit: bool) -> bool:
    """Require 720p raster completion after the prompt and input exercise; presenter-removed DE25 models output pure black."""
    prompt_rasters = frame.get('prompt_rasters', -1)
    final_rasters = frame.get('final_rasters', -1)
    completed = (0 <= prompt_rasters <= final_rasters
                 and frame.get('rasters', 0) - final_rasters >= FINAL_WINDOW_RASTERS)
    if require_lit:
        return completed and frame.get('nonblack', 0) >= 10000
    return completed and frame.get('nonblack', -1) == 0


def lit_raster_completed_after_prompt(frame: dict) -> bool:
    """Require the picture live at the end: after the prompt and the input
    exercise, the bench's final window completed the expected rasters, the last lit."""
    return raster_completed_after_prompt(frame, require_lit=True)


def black_raster_completed_after_prompt(frame: dict) -> bool:
    """Require pure-black 720p timing completion in the final window when the presenter is removed."""
    return raster_completed_after_prompt(frame, require_lit=False)


def run_at_model_clock(args) -> dict:
    """sim.run_system with the model's machine clock in place of the DE10's. run_system passes
    pc386_quartus.SYSTEM_CLOCK_HZ (61.44 MHz) to system_tb as --clock-hz, which system_tb takes for the
    system/pixel clock ratio, its timeouts and its reported seconds; at the 486SX's 92.16 MHz that is wrong
    by 1.5x. The shared module is DE10 evidence and stays as it is, so the clock is substituted here for the
    run and restored."""
    from scripts import pc386_quartus as producer
    spec = importlib.util.spec_from_file_location('de25_pc386_build_clock', HERE / 'build.py')
    build = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(build)
    shared = producer.SYSTEM_CLOCK_HZ
    producer.SYSTEM_CLOCK_HZ = build.model_clock(args.model)['hz']
    try:
        # Check BOTH paged ATA readiness and the held launch floppy.
        return sim.run_system(args, expect_floppy=True, expect_crc=False)
    finally:
        producer.SYSTEM_CLOCK_HZ = shared


def _nonbootable_floppy(source: Path, dest: Path) -> Path:
    """Copy a formatted floppy image with its 0x55AA boot signature zeroed so
    Bochs BIOS falls through from A: (boot_device=1) to C: cleanly while preserving
    the FAT12 BPB and volume label."""
    data = bytearray(source.read_bytes())
    data[510:512] = b'\x00\x00'
    dest.parent.mkdir(parents=True, exist_ok=True)
    dest.write_bytes(data)
    return dest


def _run_de25_system_tb(args, suite: str, command_args: list[str], *, expect_write_test: bool = True) -> dict:
    spec = importlib.util.spec_from_file_location('de25_pc386_build_clock', HERE / 'build.py')
    build = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(build)
    clock_hz = build.model_clock(args.model)['hz']
    testbench = system_testbench(args)
    directory = sim.OUTPUT / suite
    directory.mkdir(parents=True, exist_ok=True)
    command = [str(testbench), '--clock-hz', str(clock_hz), '--limit-seconds', str(args.limit_seconds), *command_args]
    log = directory / f'{suite}.log'
    with log.open('w') as stream:
        run = subprocess.run(command, cwd=directory, stdout=stream, stderr=subprocess.PIPE, text=True)
        stream.write(run.stderr)
    raw_log = log.read_text()
    report = sim.parse_system(raw_log)
    report['command'] = [str(Path(arg).relative_to(ROOT)) if arg.startswith(str(ROOT)) else arg for arg in command]
    report['exit'] = run.returncode
    failures = sim.system_failures(report, expect_floppy=True, expect_crc=False)
    if not expect_write_test:
        failures = [f for f in failures
                    if f != "the bench did not give the boot its disk write (the fixture's AUTOEXEC.BAT)"]
    report['failures'] = failures
    report['raw_log'] = raw_log
    return report


def run_de25_floppy(args) -> dict:
    """Run FLOPTEST.COM on DE25 pc386 with paged ATA and both A:/B: floppy drives."""
    base = freedos.image(args.download, args.jobs)
    suite = 'floppy'
    disk = sim.fixture_with(args, suite, 'floppy_test.asm', 'FLOPTEST.COM', base)
    disk1 = _nonbootable_floppy(freedos.image(args.download, args.jobs, 'floppy-a'),
                                sim.OUTPUT / suite / 'floppy-a-noboot.img')
    disk2 = freedos.image(args.download, args.jobs, 'floppy-a2')
    disk_b = freedos.image(args.download, args.jobs, 'floppy-b')
    disk_b360 = freedos.image(args.download, args.jobs, 'floppy-b360')
    written = sim.OUTPUT / suite / 'floppy-b-out.img'
    if written.exists():
        written.unlink()
    print(f'Running DE25 {args.model} FLOPTEST.COM across A: and B:', flush=True)
    report = _run_de25_system_tb(
        args, suite,
        ['--disk', str(disk), '--floppy', f'1:{disk1}', '--floppy', f'2:{disk_b}',
         '--floppy-out', f'2:{written}',
         '--swap', f'SWAP 1=1:{disk2}:wp', '--swap', f'SWAP 2=1:{disk1}',
         '--swap', f'SWAP 3=2:{disk_b360}', '--swap', f'SWAP 4=2:{disk_b}',
         '--exercise-input', '0', '--run-command', 'floptest', '--expect-debug', 'FLOPPY DONE'],
    )
    lines = report.pop('raw_log').splitlines()
    debug_lines = [line[6:] for line in lines if line.startswith('DEBUG ')]
    checks = [line for line in debug_lines if line.startswith('FLOPPY ')]
    report['failures'] += [line for line in checks if not line.endswith(' ok')]
    names = [line.split()[1] for line in checks if len(line.split()) >= 2]
    if names != list(sim.FLOPPY_CHECKS):
        report['failures'].append(f'FLOPTEST.COM ran {names}, expected {list(sim.FLOPPY_CHECKS)}')
    swaps = [line for line in lines if line.startswith('SWAP ')]
    if len(swaps) != 4:
        report['failures'].append(f'expected four swaps, system_tb made {len(swaps)}: {swaps}')
    try:
        bytes_written = written.read_bytes()
    except OSError as error:
        bytes_written = b''
        report['failures'].append(f'system_tb wrote no B: image: {error}')
    if bytes_written:
        sector = bytes_written[sim.FLOPPY_WRITE_LBA * 512:(sim.FLOPPY_WRITE_LBA + 1) * 512]
        if sector != sim.FLOPPY_WRITE_PATTERN * 32:
            report['failures'].append(f'B: sector {sim.FLOPPY_WRITE_LBA} lacks expected pattern: {sector[:32]!r}')
        if len(bytes_written) != disk_b.stat().st_size:
            report['failures'].append(f'B: output size {len(bytes_written)} != {disk_b.stat().st_size}')
        if bytes_written[:512] != disk_b.read_bytes()[:512]:
            report['failures'].append('B: boot sector changed')
    report['floppy_checks'] = checks
    report['swaps'] = swaps
    return report


def run_de25_floppy_boot(args) -> dict:
    """Boot the FreeDOS 1.44M floppy in A: on DE25 pc386 and run DIR."""
    suite = 'floppy-boot'
    disk = freedos.image(args.download, args.jobs, 'boot')
    floppy = freedos.image(args.download, args.jobs, 'floppy-boot')
    print(f'Booting DE25 {args.model} FreeDOS floppy in A:', flush=True)
    report = _run_de25_system_tb(
        args, suite,
        ['--disk', str(disk), '--write-test', '0', '--floppy', f'1:{floppy}',
         '--prompt', 'A:\\>', '--exercise-input', '0',
         '--run-command', 'dir', '--expect-screen', 'FDBOOT', '--expect-screen', 'bytes free'],
        expect_write_test=False,
    )
    report.pop('raw_log', None)
    screen = report.get('screen') or []
    if not any('A:\\>' in row for row in screen):
        report['failures'].append('floppy boot never reached A:\\> prompt')
    if not any('FDBOOT' in row for row in screen):
        report['failures'].append('DIR did not show volume label FDBOOT')
    return report


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--model', choices=MODELS, default=MODELS[0], help='the producer model to build (default 486sx)')
    parser.add_argument('--suite', choices=('system', 'floppy', 'floppy-boot'), default='system',
                        help='the DE25 system suite to run (default system)')
    parser.add_argument('--fes-bios', choices=('probe', 'boot'),
                        help='experimental FES AT ROM with a short Setup/IDE probe or a full boot')
    parser.add_argument('--download', action='store_true')
    parser.add_argument('--jobs', type=int, default=min(os.cpu_count() or 2, 16))
    parser.add_argument('--verilator', default=os.environ.get('VERILATOR', 'verilator'))
    parser.add_argument('--limit-seconds', type=float, default=None)
    parser.add_argument('--reuse-binary', action='store_true',
                        help='reuse an already-built Vpc386_system without rewriting derived RTL')
    args = parser.parse_args()
    args.limit_seconds = args.limit_seconds or sim.default_limit_seconds(args.suite)
    args.rebuild_image, args.preset, args.frequency, args.turbo = False, 0, 0, 0
    sim.OUTPUT = ROOT / ('build/sim/de25-pc386' if args.model == MODELS[0] else 'build/sim/de25-pc386-' + args.model)
    if args.fes_bios:
        sim.OUTPUT /= 'fes-at'
    if args.fes_bios == 'probe':
        from boards.de25nano.pc386 import build
        return at_bios().run_probe(system_testbench(args), sim.OUTPUT, args.model.upper(),
                                    build.model_clock(args.model)['hz'], args)
    sim.system_testbench = system_testbench
    try:
        if args.suite == 'floppy':
            report = run_de25_floppy(args)
        elif args.suite == 'floppy-boot':
            report = run_de25_floppy_boot(args)
        else:
            report = run_at_model_clock(args)
    except (sim.SimError, OSError, subprocess.CalledProcessError) as error:
        print(f'FAIL de25 {args.suite}: {error}', file=sys.stderr)
        return 1
    # The presenter is removed on both DE25 models: pure-black 720p timing
    # completion after the prompt and input exercise.
    frame = report.get('frame') or {}
    if not black_raster_completed_after_prompt(frame):
        report['failures'].append(f'no pure-black 720p raster completed in the final window: {frame}')
    (sim.OUTPUT / args.suite).mkdir(parents=True, exist_ok=True)
    (sim.OUTPUT / args.suite / 'report.json').write_text(json.dumps(report, indent=2) + '\n')
    for row in report['screen']:
        print('|' + row + '|')
    print('STATUS', report['status'])
    for check in report['record_checks']:
        print('CHECK', 'PASS' if check['pass'] else 'FAIL', check['check'])
    print('FRAME', report.get('frame'))
    print('END', report['end'])
    for failure in report['failures']:
        print('FAILURE', failure)
    print(('FAIL' if report['failures'] else 'PASS') + f' de25 {args.suite}')
    return 1 if report['failures'] else 0


if __name__ == '__main__':
    sys.exit(main())
