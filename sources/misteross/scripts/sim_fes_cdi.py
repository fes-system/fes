#!/usr/bin/env python3
"""Test the CD-i machine's processor and system controller through Verilator.

Needs no downloads, compiler cache or hardware access."""
import argparse
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
from scripts.verilator_waivers import lint_config  # noqa: E402

RTL = ROOT / 'cores/fes-cdi/rtl'
SIM = ROOT / 'cores/fes-cdi/sim'
M68070 = ROOT / 'cores/fes-common/rtl/m68070'
CPU = ('fes_68070.sv', 'fes_68070_onchip.sv', 'fes_68070_timer.sv', 'fes_68070_uart.sv', 'fes_68070_i2c.sv',
       'fes_68070_dma.sv', 'fes_68070_cpu.sv')
# case: (top module, RTL, bench)
BENCHES = {
    'mcd212': ('cdi_mcd212', (RTL / 'cdi_mcd212.sv', RTL / 'cdi_mcd212_control.sv', RTL / 'cdi_mcd212_picture.sv'), 'mcd212_tb.cpp'),
    'fmv_idct': ('cdi_fmv_idct', (RTL / 'cdi_fmv_idct.sv',), 'fmv_idct_tb.cpp'),
    'fmv_demux': ('cdi_fmv_demux', (RTL / 'cdi_fmv_demux.sv',), 'fmv_demux_tb.cpp'),
    'fmv_ctrl': ('cdi_fmv_ctrl', (RTL / 'cdi_fmv_ctrl.sv',), 'fmv_ctrl_tb.cpp'),
    'fmv_regs': ('cdi_fmv_regs', (RTL / 'cdi_fmv_regs.sv', RTL / 'cdi_fmv_wordq.sv'), 'fmv_regs_tb.cpp'),
    'fmv_board': ('cdi_fmv_board', tuple(RTL / f for f in ('cdi_fmv_board.sv', 'cdi_fmv_regs.sv', 'cdi_fmv_wordq.sv', 'cdi_fmv_video.sv',
                  'cdi_fmv_demux.sv', 'cdi_fmv_ctrl.sv', 'cdi_fmv_fifo.sv', 'cdi_fmv_parse.sv', 'cdi_fmv_recon.sv', 'cdi_fmv_idct.sv',
                  'cdi_fmv_window.sv')), 'fmv_board_tb.cpp'),
    'fmv_mp2': ('cdi_fmv_mp2', (RTL / 'cdi_fmv_mp2.sv',), 'fmv_mp2_tb.cpp'),
    'fmv_audio': ('cdi_fmv_audio', (RTL / 'cdi_fmv_audio.sv', RTL / 'cdi_fmv_demux.sv', RTL / 'cdi_fmv_fifo.sv', RTL / 'cdi_fmv_mp2.sv'), 'fmv_audio_tb.cpp'),
    'fmv_sound': ('cdi_fmv_audio', (RTL / 'cdi_fmv_audio.sv', RTL / 'cdi_fmv_demux.sv', RTL / 'cdi_fmv_fifo.sv', RTL / 'cdi_fmv_mp2.sv'), 'fmv_audio_tb.cpp'),
    'fmv_window': ('cdi_fmv_window', (RTL / 'cdi_fmv_window.sv',), 'fmv_window_tb.cpp'),
    'fmv_memory': ('cdi_fmv_memory', (RTL / 'cdi_fmv_memory.sv',), 'fmv_memory_tb.cpp'),
    'disc_ring': ('cdi_disc_ring', (RTL / 'cdi_disc_ring.sv',), 'disc_ring_tb.cpp'),
    'fmv_parse': ('cdi_fmv_parse', (RTL / 'cdi_fmv_parse.sv',), 'fmv_parse_tb.cpp'),
    'fmv_recon': ('cdi_fmv_recon', (RTL / 'cdi_fmv_recon.sv', RTL / 'cdi_fmv_idct.sv'), 'fmv_recon_tb.cpp'),
    'm48t08': ('cdi_m48t08', (RTL / 'cdi_m48t08.sv',), 'm48t08_tb.cpp'),
    'hc05i8_host': ('cdi_hc05i8_host', (RTL / 'cdi_hc05i8_host.sv',), 'hc05i8_host_tb.cpp'),
    'slave': ('cdi_slave', (RTL / 'cdi_slave.sv', RTL / 'cdi_hc05i8_host.sv'), 'slave_tb.cpp'),
    'pointer': ('cdi_pointer', (RTL / 'cdi_pointer.sv',), 'pointer_tb.cpp'),
    'cd': ('cdi_cd_top', (SIM / 'cdi_cd_top.sv', RTL / 'cdi_slave.sv', RTL / 'cdi_hc05i8_host.sv', RTL / 'cdi_drive.sv', RTL / 'cdi_mcd221.sv', RTL / 'cdi_adpcm.sv'), 'cd_tb.cpp'),
    'machine': ('cdi_machine', (RTL / 'cdi_machine.sv', RTL / 'cdi_mcd212.sv', RTL / 'cdi_mcd212_control.sv', RTL / 'cdi_mcd212_picture.sv', RTL / 'cdi_m48t08.sv', RTL / 'cdi_hc05i8_host.sv', RTL / 'cdi_slave.sv', RTL / 'cdi_mcd221.sv', RTL / 'cdi_adpcm.sv', RTL / 'cdi_drive.sv',
                *(M68070 / name for name in CPU)),
                'machine_tb.cpp'),
}
# Parameters a unit bench sets (the control unit's clock: a million, for short periods).
PARAMS = {'fmv_ctrl': {'HZ': 1000000}, 'fmv_regs': {'HZ': 1000000}, 'fmv_audio': {'HZ': 1000000}, 'fmv_sound': {'HZ': 30000000}}
# Arguments a unit bench is run with (the decoder's benches read the window from its RTL; the audio's
# bench checks its sound at the player's clock).
ARGS = {'fmv_mp2': (str(RTL / 'cdi_fmv_mp2.sv'),), 'fmv_sound': ('sound', '30000000', str(RTL / 'cdi_fmv_mp2.sv'))}
# The disc ring's bench links the runtime's own CD service and reads the ring's layout.
RUNTIME = ROOT.parent / 'libmister-runtime/src'
GENERATED = ROOT / 'cores/fes-common/generated'
LINKED = {'disc_ring': (RUNTIME / 'native/atapi_cd.cpp',)}
INCLUDES = {'disc_ring': (f'-I{GENERATED}',)}
CXXFLAGS = {'disc_ring': f' -I{RUNTIME} -D_FILE_OFFSET_BITS=64'}
PARAMS['pointer'] = {'REST': 1000}
PARAMS['disc_ring'] = {'BASE': "32'h30000000", 'RETRY_CLOCKS': 1000000}
MACHINE = BENCHES['machine'][1]
SDRAM_RTL = ROOT / 'cores/fes-common/rtl/sdram'
SDRAM_SIM = ROOT / 'cores/fes-common/sim/sdram'
# cdi_core on the DE25's board SDRAM at 90 MHz, CAS 3: the part numbers from
# the part tables, and a read sample near the 100 MHz CAS 3 row's 15583 ps (a
# board figure, not yet measured at 90 MHz) where the PLL can put the capture
# clock: 245 steps of its 3060 MHz VCO's eighth, 10008 ps.
CORE_CLK_PS = 11111
CORE_READ_SAMPLE_PS = 15564
CORE_STEPS = 8


# The CDI 490's FMV board, in the player bench (cdi_490 in place of cdi_core).
FMV = tuple(RTL / f for f in ('cdi_490.sv', 'cdi_fmv_memory.sv', 'cdi_fmv_board.sv', 'cdi_fmv_regs.sv', 'cdi_fmv_wordq.sv',
                              'cdi_fmv_video.sv', 'cdi_fmv_demux.sv', 'cdi_fmv_ctrl.sv', 'cdi_fmv_fifo.sv', 'cdi_fmv_parse.sv',
                              'cdi_fmv_recon.sv', 'cdi_fmv_idct.sv', 'cdi_fmv_window.sv', 'cdi_fmv_audio.sv', 'cdi_fmv_mp2.sv'))


def core_build(verilator, output, player=False):
    import scripts.sim_fes_sdram as sdram
    parts, boards = sdram.load_parts()
    capture = ((2 * 3 - 1) * CORE_CLK_PS // 2 + CORE_READ_SAMPLE_PS) % CORE_CLK_PS   # as fes_sdram_de25 has it
    spec = sdram.case('cdi-core', 'de25-board', 'de25-board', CORE_CLK_PS, de25_phy=1,
                      override={'CAS': 3, 'READ_SAMPLE_PS': CORE_READ_SAMPLE_PS, 'CAPTURE_PS': capture,
                                'BANK_LOW': 0, 'REFRESH_POSTPONE': 8})
    params, _ = sdram.parameters(spec, parts, boards)
    params['STEPS'] = CORE_STEPS
    declared = set(re.findall(r'\b([A-Z][A-Z0-9_]*) = ', (SIM / 'cdi_core_bench.sv').read_text()))
    cap_step = round(capture * CORE_STEPS / CORE_CLK_PS) % CORE_STEPS or CORE_STEPS
    subprocess.run([
        verilator, *lint_config(verilator),
        *((str(SDRAM_SIM / 'verilator.vlt'),) if lint_config(verilator) else ()),
        '--cc', '--exe', '--build', '-j', '4', '-Wall', '-Wno-WIDTHEXPAND', '-Wno-WIDTHTRUNC',
        '-Wno-BLKSEQ', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM', '-Wno-DECLFILENAME', '-Wno-VARHIDDEN',
        '--top-module', 'cdi_core_bench', '--Mdir', str(output), *(('+define+PLAYER',) if player else ()),
        *(f'-G{k}={v}' for k, v in params.items() if k in declared),
        *(str(path) for path in MACHINE), str(RTL / 'cdi_memory.sv'), str(RTL / 'cdi_core.sv'),
        *((str(path) for path in FMV) if player else ()),
        str(SDRAM_RTL / 'fes_sdram.v'), str(SDRAM_RTL / 'fes_sdram_de25.v'),
        str(SDRAM_SIM / 'fes_sdram_chip.v'), str(SDRAM_SIM / 'fes_sdram_bench.v'),
        str(SIM / 'cdi_core_bench.sv'), str(SIM / 'core_tb.cpp'),
        '-CFLAGS', f'-O2 -std=c++17 -DSTEPS={CORE_STEPS} -DCAP_STEP={cap_step}' + (' -DPLAYER' if player else ''),
    ], check=True)
    return output / 'Vcdi_core_bench'


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--verilator', default='verilator')
    parser.add_argument('--case', choices=(*BENCHES, 'core', 'player'), action='append')
    args = parser.parse_args(argv)
    for case in args.case or (*BENCHES, 'core', 'player'):
        output = ROOT / 'build/sim/fes-cdi' / case
        output.mkdir(parents=True, exist_ok=True)
        if case in ('core', 'player'):
            print('CD-i ' + ('core' if case == 'core' else 'player (cdi_490)') + ' bench:', flush=True)
            subprocess.run([str(core_build(args.verilator, output, player=case == 'player'))], check=True)
            continue
        top, rtl, bench = BENCHES[case]
        print('CD-i ' + case + ' bench:', flush=True)
        subprocess.run([
            args.verilator, *lint_config(args.verilator), '--cc', '--exe', '--build', '-j', '2', '-Wall',
            '--top-module', top, '--Mdir', str(output),
            *(f'-G{k}={v}' for k, v in PARAMS.get(case, {}).items()), *INCLUDES.get(case, ()),
            *(str(path) for path in rtl), str(SIM / bench), *(str(path) for path in LINKED.get(case, ())),
            '-CFLAGS', '-O2 -std=c++17' + CXXFLAGS.get(case, ''),
        ], check=True)
        subprocess.run([str(output / ('V' + top)), *ARGS.get(case, ())], check=True)
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
