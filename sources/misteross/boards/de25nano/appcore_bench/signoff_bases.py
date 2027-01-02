"""fes.appcore-bench's reviewed signoff bases (scanout/machine_findings.py is the engine).

Pure-BRAM DE25 fes.core 2.0 pilot on fes_de25_min_scanout with zero board SDRAM
and zero HPS DDR window. Starts with the shared min-scanout and held-CE CDC bases
matching ramtest_managed/signoff_bases.py.
"""
import re

from boards.de25nano.scanout.machine_findings import E, PIXEL, nodes

TABLE = 'boards/de25nano/appcore_bench/signoff_bases.py'
SOURCES = {
    'boards/de25nano/scanout/fes_de25_min_scanout.v':
        '41e694d6102aae3e0f0d9c785ea4e97168016d8f8d981ce38598d613760f0f9e',
    'boards/de25nano/scanout/clocks_min.sdc':
        '99cef3206ff8c1e0a751cc8da08ccbb0ea4d37f36f98162086417c9148a0e235',
}
TOGGLE_ASSIGNMENT = ()

SYS = 'pll_inst|iopll_0_outclk0'
MACHINE = 'fes_machine_pll|machine_pll_outclk0'
MIN_SCANOUT_MEM = E + re.escape('display|memory|')
MIN_SCANOUT_SDC = (
    'set fes_de25_min_scanout_base {soc_inst|subsys_periph|fes_scanout|fes_scanout|display|memory}',
    'source [file join [file dirname [info script]] clocks.sdc]',
)
MIN_SCANOUT_GRAY = ('Dual-clock M20K pixel FIFO pointer crossing in fes_de25_min_scanout.v (clk_sys 100 MHz <-> '
                    'pixel_clk 74.25 MHz): 13-bit Gray-coded write/read pointers change at most one bit per '
                    'source clock and cross two-stage synchronisers (wr_gray_sync0/1, rd_gray_sync0/1). '
                    'clocks_min.sdc cuts launch->stage0 D and bounds total net_delay, data_delay and max_skew '
                    'within 8.000 ns (under one 9.9 ns 100 MHz clock).')
MIN_SCANOUT_CROP = ('Sys to pixel held crop control in fes_de25_min_scanout.v: arm_crop_sys is captured only on '
                    'the clk_sys frame-arm edge that flips frame_arm_toggle_sys, held steady across the '
                    'frame-arm toggle round trip, and sampled into armed_crop_pix two pixel clocks after '
                    'frame_arm_sync reaches stage 2 (before active raster starts). clocks_min.sdc bounds net, '
                    'data, skew and max delay to 9.500 ns.')
MIN_SCANOUT_CROP_SINGLE_PATH = (MIN_SCANOUT_CROP + ' One path may be reported under CDC-50002 rather than '
                                'CDC-50102 when arm_crop_sys is unduplicated.')
MIN_SCANOUT_FAULT = ('Pixel to sys held fault-coordinate metadata in fes_de25_min_scanout.v: latched on first '
                     'underflow and held across the frame_end_toggle_pix synchroniser.')
MIN_SCANOUT_FRAME_STATUS = ('Pixel to sys 1-bit held frame-status flag in fes_de25_min_scanout.v: updated '
                            'strictly before toggling frame_started_toggle_pix / frame_end_toggle_pix.')
HELD_SDC = ('    set_max_skew 10.000 -from $launches -to $captures',
            '    set_max_delay 10.000 -from $launches -to $captures')
SNAPSHOT_SDC = ('set_max_skew 10.000 -from $launch -to $captures',
                'set_max_delay 10.000 -from $launch -to $captures')
HELD_CE = ('Held bundle under its toggle-handshake synchronised control, bounded to 10 ns net, data, skew and '
           'max delay in appcore-bench-clocks.sdc.')


def held_ce(name, sources, sinks, clocks, sdc):
    return {'rule': 'CDC-50003', 'name': name, 'count': 1, 'minimum': 0, 'sdc': sdc,
            'qualifier': HELD_CE,
            'match': {0: nodes(E + sources), 1: nodes(E + sinks),
                      2: re.escape(clocks[0]), 3: re.escape(clocks[1])}}


BASES = (
    held_ce('held-display-command-argument', re.escape('display|crossing|payload[*]'),
            re.escape('display|crossing|pixel_argument[*]'), (MACHINE, SYS), HELD_SDC),
    held_ce('held-display-command-index', re.escape('display|crossing|payload[*]'),
            re.escape('display|crossing|pixel_index[*]'), (MACHINE, SYS), HELD_SDC),
    held_ce('held-display-command-opcode', re.escape('display|crossing|payload[*]'),
            re.escape('display|crossing|pixel_opcode[*]'), (MACHINE, SYS), HELD_SDC),
    held_ce('held-display-reply-data', re.escape('display|crossing|returned_payload[*]'),
            re.escape('display|crossing|response_data[*]'), (SYS, MACHINE), HELD_SDC),
    held_ce('held-display-reply-error', re.escape('display|crossing|returned_payload[*]'),
            re.escape('display|crossing|response_error'), (SYS, MACHINE), HELD_SDC),
    held_ce('held-gp-reply', re.escape('gp_crossing|reply_payload[*]'),
            re.escape('gp_crossing|gpi[*]'), (MACHINE, SYS), HELD_SDC),
    held_ce('held-gp-request', re.escape('gp_crossing|request_payload[*]'),
            re.escape('gp_crossing|machine_gpo[*]'), (SYS, MACHINE), HELD_SDC),
    {'rule': 'CDC-50001', 'name': 'held-status-snapshot', 'count': 149, 'minimum': 0, 'sdc': SNAPSHOT_SDC,
     'qualifier': ('Toggle-acknowledged 149-bit status snapshot bundle in fes_de25_appcore_bench_standard.v '
                   '(machine_clk -> pixel_clk): held steady from status_toggle until status_ack returns, '
                   'and sampled two synchronised pixel clocks later. appcore-bench-clocks.sdc bounds net, '
                   'data, skew and max delay to 10.000 ns.'),
     'match': {0: nodes(E + r'status_payload\[\d+\]'),
               1: nodes(E + r'status_video\|snapshot\[\d+\]'),
               2: re.escape(MACHINE), 3: re.escape(PIXEL)}},
    {'rule': 'CDC-50001', 'name': 'min-scanout-frame-started-ok', 'count': 1, 'minimum': 0, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_FRAME_STATUS,
     'match': {0: nodes(MIN_SCANOUT_MEM + 'frame_started_ok_pix'),
               1: nodes(MIN_SCANOUT_MEM + 'frame_started_ok_cap'),
               2: re.escape(PIXEL), 3: re.escape(SYS)}},
    {'rule': 'CDC-50001', 'name': 'min-scanout-frame-underflow', 'count': 1, 'minimum': 0, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_FRAME_STATUS,
     'match': {0: nodes(MIN_SCANOUT_MEM + 'frame_underflow_pix'),
               1: nodes(MIN_SCANOUT_MEM + 'frame_underflow_cap'),
               2: re.escape(PIXEL), 3: re.escape(SYS)}},
    {'rule': 'CDC-50008', 'name': 'min-scanout-wr-gray', 'count': 1, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_GRAY,
     'match': {0: nodes(MIN_SCANOUT_MEM + r'wr_gray_sys\[\*\]'),
               1: nodes(MIN_SCANOUT_MEM + r'wr_gray_sync0\[\*\]'),
               2: re.escape(SYS), 3: re.escape(PIXEL), 4: '2'}},
    {'rule': 'CDC-50008', 'name': 'min-scanout-rd-gray', 'count': 1, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_GRAY,
     'match': {0: nodes(MIN_SCANOUT_MEM + r'rd_gray_pix\[\*\]'),
               1: nodes(MIN_SCANOUT_MEM + r'rd_gray_sync0\[\*\]'),
               2: re.escape(PIXEL), 3: re.escape(SYS), 4: '2'}},
    {'rule': 'CDC-50102', 'name': 'min-scanout-arm-crop', 'count': 1, 'minimum': 0, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_CROP,
     'match': {0: nodes(MIN_SCANOUT_MEM + 'arm_crop_sys'),
               1: nodes(MIN_SCANOUT_MEM + 'armed_crop_pix'),
               2: re.escape(SYS), 3: re.escape(PIXEL)}},
    {'rule': 'CDC-50002', 'name': 'min-scanout-arm-crop-single-path', 'count': 1, 'minimum': 0,
     'sdc': MIN_SCANOUT_SDC, 'qualifier': MIN_SCANOUT_CROP_SINGLE_PATH,
     'match': {0: nodes(MIN_SCANOUT_MEM + 'arm_crop_sys'),
               1: nodes(MIN_SCANOUT_MEM + 'armed_crop_pix'),
               2: re.escape(SYS), 3: re.escape(PIXEL), 4: re.escape('Asynchronous transfer')}},
    {'rule': 'CDC-50102', 'name': 'min-scanout-fault-h', 'count': 1, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_FAULT,
     'match': {0: nodes(MIN_SCANOUT_MEM + r'fault_h_pix\[\*\]'),
               1: nodes(MIN_SCANOUT_MEM + r'fault_h_cap\[\*\]'),
               2: re.escape(PIXEL), 3: re.escape(SYS)}},
    {'rule': 'CDC-50102', 'name': 'min-scanout-fault-lane', 'count': 1, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_FAULT,
     'match': {0: nodes(MIN_SCANOUT_MEM + r'fault_lane_pix\[\*\]'),
               1: nodes(MIN_SCANOUT_MEM + r'fault_lane_cap\[\*\]'),
               2: re.escape(PIXEL), 3: re.escape(SYS)}},
    {'rule': 'CDC-50102', 'name': 'min-scanout-fault-v', 'count': 1, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_FAULT,
     'match': {0: nodes(MIN_SCANOUT_MEM + r'fault_v_pix\[\*\]'),
               1: nodes(MIN_SCANOUT_MEM + r'fault_v_cap\[\*\]'),
               2: re.escape(PIXEL), 3: re.escape(SYS)}},
)


def toggle_assignment(record: dict) -> tuple[str, ...]:
    return TOGGLE_ASSIGNMENT


def select_bases(record: dict) -> tuple[dict, ...]:
    return BASES
