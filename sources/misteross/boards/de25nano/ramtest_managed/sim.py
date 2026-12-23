#!/usr/bin/env python3
"""Exercise the managed SDRAM control, status raster and real three-clock shell."""
from pathlib import Path
import importlib.util
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
LOCAL = HERE.parent / 'ramtest/managed'
ROOT = HERE.parents[2]


def load():
    spec = importlib.util.spec_from_file_location('ramtest_board_spec', HERE / 'build.py')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def check_frames(directory):
    """Read each result frame with the HIL screen check: only PASS passes, each state reads as itself,
    and the error count crosses with the detail snapshot."""
    spec = importlib.util.spec_from_file_location('ramtest_boot_screen', ROOT.parents[1] / 'scripts/de25_boot_screen.py')
    screen = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(screen)
    for state in screen.RAMTEST_RESULTS:
        ok, detail = screen.ramtest_screen((directory / f'frame-{state}.rgb').read_bytes())
        if ok != (state == 'pass') or not detail.startswith(f'SDRAM 128 MiB {state};') or \
                not detail.endswith('errors 0000002A'):
            raise SystemExit(f'RAM Tester {state} screen read as {ok} {detail!r}')
    print('PASS status raster: the HIL screen check reads all five result frames', flush=True)


def run():
    parent = ROOT / 'build/sim/de25-ramtest-managed'
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix='run-', dir=parent))
    board = load()
    files, _, _ = board.board.component_files(board, board.board.capture(board))
    staged = output / 'component'
    for name, data in files.items():
        path = staged / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
    waivers = ('UNUSEDSIGNAL', 'UNUSEDPARAM', 'UNOPTFLAT', 'CASEINCOMPLETE', 'CASEOVERLAP', 'WIDTHTRUNC',
               'WIDTHEXPAND', 'SYNCASYNCNET', 'PINCONNECTEMPTY', 'DECLFILENAME', 'IMPLICITSTATIC',
               'VARHIDDEN', 'CASEX', 'BLKSEQ', 'MULTITOP')
    # The scan and mailbox intentionally retain power-up state across reset to
    # fail closed on a lost transport epoch. Newer Verilator calls that
    # PROCASSINIT; only pass its targeted waiver when the installed tool knows it.
    procassinit = subprocess.run(['verilator', '-Wno-PROCASSINIT', '--version'],
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0
    base = ['verilator', '--cc', '--exe', '--build', '-j', '2', '-Wall',
            *['-Wno-' + warning for warning in waivers],
            *(['-Wno-PROCASSINIT'] if procassinit else []),
            '-I' + str(staged), '-I' + str(staged / 'generated')]
    cases = (
        ('scan', 'fes_de25_managed_ram_scan', ['-GTEST_BYTES=32', '-GMAX_BURST=1', '-GTIMEOUT=16', '-GLATENCY_SAMPLES=1'],
         ['fes_de25_managed_ram_scan.v', 'fes_de25_ram_scan.v'], 'scan_control_tb.cpp'),
        ('high-address', 'fes_de25_ram_scan', ['-GDATA_W=16', '-GTIMEOUT=64', '-GLATENCY_SAMPLES=16',
         '-GCHECK_ADDRESS_HIGH=1', '-CFLAGS', '-O2 -DDATA_W=16 -DCHECK_ADDR_HIGH=1'],
         ['fes_de25_ram_scan.v'], '../scan_tb.cpp'),
        ('hold', 'fes_de25_ramtest_hold_guard', [], ['fes_de25_ramtest_hold_guard.v'], 'hold_guard_tb.cpp'),
        ('hold-scan', 'fes_de25_ramtest_hold_scan_harness', [],
         ['fes_de25_ramtest_hold_guard.v', 'fes_de25_managed_ram_scan.v', 'fes_de25_ram_scan.v',
          'fes_computer_mailbox.v'], 'hold_scan_tb.cpp'),
        ('video', 'fes_de25_ramtest_video', [], ['fes_de25_ramtest_video.v', 'ram_font.v'],
         'status_video_tb.cpp'),
        # A 100 MHz sweep model's screen: three rows of 30 eye cells under the scan's text.
        ('video-sweep', 'fes_de25_ramtest_video', ['-GSWEEP_CELLS=90', '-GSWEEP_ROW_CELLS=30', '-GSWEEP_CLOCK_MIN=2',
                                                   '-CFLAGS', '-O2 -DSWEEP_CELLS=90'],
         ['fes_de25_ramtest_video.v', 'ram_font.v'], 'status_video_tb.cpp'),
        # A fixed-capture model's screen: no eye, its one sample.
        ('video-fixed', 'fes_de25_ramtest_video', ['-GSWEEP_CELLS=75', '-GSWEEP_ROW_CELLS=25', '-GSWEEP_CLOCK_MIN=3',
                                                   '-GFIXED=1', '-CFLAGS', '-O2 -DSWEEP_CELLS=75'],
         ['fes_de25_ramtest_video.v', 'ram_font.v'], 'status_video_tb.cpp'),
        # The sweep's capture clock: live whole-VCO steps of the machine PLL's counter (capture_step.v).
        ('capture-step', 'fes_de25_capture_step', ['-GRETRY_CYCLES=20'], [], 'capture_step_tb.cpp'),
        # The bench's SDRAM answers on the falling machine clock: the
        # 52.222 MHz CAS-2 timing with the capture on the inverted clock, at
        # any model.
        ('standard', 'fes_de25_ramtest_standard', ['--public-flat-rw', '-GSDRAM_POWERUP_CYCLES=16', '-GSDRAM_TEST_BYTES=4096',
                                                   '-GSDRAM_CLK_PS=19148', '-GSDRAM_CAS=2',
                                                   '-GSDRAM_READ_SAMPLE_PS=19148', '-GSDRAM_CAPTURE_PS=9574'],
         sorted(p.name for p in staged.glob('*.v')), 'standard_tb.cpp'),
    )
    for name, top, flags, inputs, bench in cases:
        mdir = output / name
        print('DE25 managed RAM test simulation:', name, flush=True)
        subprocess.run(base + ['--top-module', top, '--Mdir', str(mdir), *flags,
                              *([str(LOCAL / 'hold_scan_harness.v')] if name == 'hold-scan' else []),
                              *([str(LOCAL / 'capture_step.v')] if name == 'capture-step' else []),
                              *[str(staged / source) for source in inputs], str(LOCAL / bench)], check=True)
        subprocess.run([str(mdir / ('V' + top))], check=True, cwd=mdir)
        if name == 'video':
            check_frames(mdir)
    sweep(base, output)
    print('Simulation outputs:', output, flush=True)


# The read-window sweep against the board SDRAM model (sweep_bench.v): rate,
# CAS latency, where the model's one-clock read window is centred after the
# launching DRAM_CLK edge, the phase steps per clock (the capture counter's C)
# and the phase the capture clock starts at.
SWEEPS = (('sweep-100c2', 10000, 2, 17500, 30, 7), ('sweep-100c3', 10000, 3, 14000, 30, 0),
          ('sweep-112c3', 8928, 3, 13000, 25, 19))


def sweep(base, output):
    common = ROOT / 'cores/fes-common'
    sources = [LOCAL / 'sweep_bench.v', LOCAL / 'sweep_control.v',
               *[common / 'rtl/sdram' / name for name in
                 ('fes_sdram_de25_avalon.v', 'fes_sdram_de25_sweep.v', 'fes_sdram_de25.v', 'fes_sdram.v')],
               common / 'sim/sdram/fes_sdram_chip.v', LOCAL / 'sweep_tb.cpp']
    for name, clk_ps, cas, sample_ps, steps, initial in SWEEPS:
        cells = 3 * steps
        mdir = output / name
        print('DE25 managed RAM test simulation:', name, flush=True)
        parameters = {'CLK_PS': clk_ps, 'CAS': cas, 'PHASE_STEPS': steps, 'CLOCK_MIN': cas,
                      'CLOCK_MAX': cas + 2, 'READ_SAMPLE_PS': sample_ps, 'INITIAL': initial}
        defines = ' '.join(f'-D{key}={parameters[key]}' for key in
                           ('PHASE_STEPS', 'CLOCK_MIN', 'CLK_PS', 'CAS', 'READ_SAMPLE_PS'))
        subprocess.run(base + ['--top-module', 'fes_de25_ramtest_sweep_bench', '--Mdir', str(mdir),
                               *[f'-G{key}={value}' for key, value in parameters.items()],
                               '-CFLAGS', f'-O2 {defines} -DCELLS={cells}', *map(str, sources)], check=True)
        subprocess.run([str(mdir / 'Vfes_de25_ramtest_sweep_bench')], check=True, cwd=mdir)


if __name__ == '__main__':
    run()
