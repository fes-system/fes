"""fes.c64's reviewed signoff bases (scanout/machine_findings.py is the engine).

The standard DE25 Commodore 64 PAL model runs on fes_de25_min_scanout (minimal
clk_sys scanout) and the HPS DDR raw-frame capture window
(fes_de25_hps_window_control + fes_de25_raw_capture). Each crossing basis
names its rows, the c64-clocks.sdc / clocks_min.sdc lines that bound them, and
the synchroniser or handshake that qualifies them.
"""
import re

from boards.de25nano.scanout.machine_findings import E, PIXEL, nodes, advisory

TABLE = 'boards/de25nano/c64/signoff_bases.py'
SOURCES = {
    'boards/de25nano/shared-rtl/fes_de25_hps_window_control.v':
        'e908ff30afeec9e1ea0fc51a7c85afe8d8a572b81a1604c1dde09e859ed695bf',
    'boards/de25nano/scanout/fes_de25_min_scanout.v':
        'fdf4fb6ff0914e6f2d8039e32c936111b51b7c9099cb4b0151e3f8ef9e620222',
    'boards/de25nano/scanout/clocks_min.sdc':
        '1f91823522dbe396ca2090de205347a54a1dc11dcfdb07568779b45a47844adb',
}
TOGGLE_ASSIGNMENT = ()

SYS = 'pll_inst|iopll_0_outclk0'
MACHINE = 'fes_machine_pll|machine_pll_outclk0'
WINDOW = E + re.escape('window_control|')
MIN_SCANOUT_MEM = E + re.escape('display|memory|')


def bundle_sdc(maximum):
    return (f'    set_net_delay -max {maximum} -from $launches -to $captures',
            f'    set_data_delay {maximum} -from $launches -to $captures',
            f'    set_max_skew {maximum} -from $launches -to $captures',
            f'    set_max_delay {maximum} -from $launches -to $captures',
            '    set_min_delay 0.000 -from $launches -to $captures')


MACHINE_BUNDLE_LIMIT_SDC = (
    'set machine_clock [get_clocks -nowarn {fes_machine_pll|machine_pll_outclk0}]',
    'if {[get_collection_size $machine_clock] != 1} {',
    '    error "DE25 C64 machine clock is missing or ambiguous"',
    'set machine_period [get_clock_info -period $machine_clock]',
    'set machine_bundle_max_ns [format %.3f [expr {min(10.0, (floor($machine_period * 1000.0) - 1.0) / 1000.0)}]]',
)

WINDOW_BASE_SDC = (
    '    window_base {window_control|base_lo[*] window_control|base_lo[*]~DUPLICATE*} {window_control|base_machine[*]} 20 64 20 32',
    '    window_granted {window_control|granted} {window_control|granted_sync[0]} 1',
    '    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]',
    '    set_false_path -from $launches -to $first_d',
    *MACHINE_BUNDLE_LIMIT_SDC,
    *bundle_sdc('$machine_bundle_max_ns'),
)
WINDOW_FAULT_SDC = (
    '    window_fault_record {window_control|fault_launch[*]} {window_control|machine_fault[*]} 5 5 5 5',
    '    window_fault_request {window_control|fault_request} {window_control|fault_request_sync[0]} 1',
    '    window_fault_ack {window_control|fault_ack} {window_control|fault_ack_sync[0]} 1',
    '    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]',
    '    set_false_path -from $launches -to $first_d',
    *MACHINE_BUNDLE_LIMIT_SDC,
    *bundle_sdc('$machine_bundle_max_ns'),
)

WINDOW_BASE = ('Peripheral to machine: the grant base. fes_de25_hps_window_control.v writes base_lo only while '
               'granted is clear (a write while granted answers SLVERR), and sets granted from a separate '
               'command write, so base_lo is still from at least one clk_sys clock (10 ns) before granted '
               'launches until granted is cleared. granted is a level into a two-stage machine-clock '
               'synchroniser (granted_sync, its launch into stage 0 a named false path); the machine side '
               'copies base_lo into base_machine only on the clock where granted_sync[1] is first seen set '
               '(granted_sync[1] && !grant_seen), at least two machine clocks (more than the bundle bound) after '
               'granted reaches stage 0. The bundle paths are bounded to 10 ns or one machine period '
               'rounded down, whichever is shorter. Net and data delay and skew are bounded so the copy '
               'samples a settled base. A fitter copy of a base_lo bit (~DUPLICATE) is '
               'the same register, as the SDC collection says. clk_sys\'s reset clears base_lo and granted '
               'together. The machine-domain reset clears granted_sync and grant_seen even with its clock stopped, '
               'so the old base cannot authorize traffic after a fabric reset.')
WINDOW_FAULT = ('Machine to peripheral: the fault record (port bits and reason). fes_de25_hps_window_control.v '
                'launches it from fault_launch, which copies the held record every machine clock, on the same '
                'machine edge that launches its request toggle (fault_request); the held record changes only '
                'after clk_sys\'s acknowledge (fault_ack) has crossed back through fault_ack_sync. The request '
                'enters a two-stage clk_sys synchroniser (fault_request_sync, its launch into stage 0 a named '
                'false path), and clk_sys copies fault_launch into machine_fault only on the clock where '
                'fault_request_sync[1] differs from fault_request_seen, at least two clk_sys clocks (20 ns) after '
                'the request reaches stage 0. The bundle paths are bounded to 10 ns or one machine period '
                'rounded down, whichever is shorter.')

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
MIN_SCANOUT_CROP_SINGLE_PATH = (MIN_SCANOUT_CROP + ' When the fitter leaves arm_crop_sys unduplicated, '
                                'Quartus Pro 26.3 ignores set_max_skew on its one path (Warning 332182) and '
                                'reports the crossing under CDC-50002, not CDC-50102; the net, data and max '
                                'delay bounds still hold it. One rule or the other carries it (#622).')
MIN_SCANOUT_FAULT = ('Pixel to sys held fault-coordinate metadata in fes_de25_min_scanout.v: fault_h_pix, '
                     'fault_v_pix and fault_lane_pix are latched on the first underflow in pixel_clk and stay '
                     'constant while the sticky fault flag is held across the frame_end_toggle_pix synchroniser; '
                     'clk_sys captures *_cap only after frame_end_sync completes two-stage synchronisation. '
                     'clocks_min.sdc bounds net, data, skew and max delay to 9.500 ns.')
MIN_SCANOUT_FRAME_STATUS = (
    'Pixel to sys 1-bit held frame-status flag in fes_de25_min_scanout.v: '
    'frame_started_ok_pix and frame_underflow_pix are updated strictly before toggling '
    'frame_started_toggle_pix or frame_end_toggle_pix, held steady across the toggle '
    'synchroniser round trip, and sampled into *_cap on the clk_sys edge edge-detecting '
    'two-stage synchronisation. clocks_min.sdc bounds frame_start_ok and frame_end_meta '
    'net, data, skew and max delay to 9.500 ns.')

VIC_COLOR_ADDRESS_HOLD = (
    'Area advisory, fes.c64 (PR #892 hilq fes.c64-pal seal, all_reported_timing_pass true): '
    'c64_vic.color_address[0:2] (18-bit wide after DE25 frame-address retargeting) is an intentional '
    '3-stage cycle-alignment pipeline matching the VIC pixel and color lookup latency (c64_vic.v:363-390). '
    'The reviewed row is this one bus, 18 bits, recommended adjustment -1, with 18.421 ns of minimum '
    'average slack. Removing a stage would misalign color writes relative to VIC pixel writes; area is '
    'bounded by the fit\'s resource report, not by this rule.')
VIC_COLOR_ADDRESS_PIPELINE = advisory(
    'FLP-40006', 'c64-vic-color-address-pipeline', 0,
    E + re.escape('core|machine|vic|color_address'), VIC_COLOR_ADDRESS_HOLD)
VIC_COLOR_ADDRESS_PIPELINE['match'][1] = '-1'
VIC_COLOR_ADDRESS_PIPELINE['match'][3] = '18'

BASES = (
    {'rule': 'CDC-50001', 'name': 'window-base', 'count': None, 'sdc': WINDOW_BASE_SDC,
     'qualifier': WINDOW_BASE,
     'match': {0: nodes(WINDOW + r'base_lo\[\d+\](?:~DUPLICATE)?'), 1: nodes(WINDOW + r'base_machine\[\d+\]'),
               2: re.escape(SYS), 3: re.escape(MACHINE)}},
    {'rule': 'CDC-50001', 'name': 'window-fault-record', 'count': None, 'sdc': WINDOW_FAULT_SDC,
     'qualifier': WINDOW_FAULT,
     'match': {0: nodes(WINDOW + r'fault_launch\[\d+\]'), 1: nodes(WINDOW + r'machine_fault\[\d+\]'),
               2: re.escape(MACHINE), 3: re.escape(SYS)}},
    # Quartus reports these two status crossings in some fits and treats them as
    # synchronised in others; each is reviewed for 0 or 1 rows while clocks_min.sdc
    # bounds both (Deano, 16-17 Dec 2026; #548).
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
    # Quartus Pro reports the crop crossing under CDC-50102 or, in a fit that leaves arm_crop_sys
    # unduplicated, under CDC-50002; each basis admits 0..1 rows (#622, as #614 for CDC-50001).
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
    advisory('FLP-10000', 'f2sdram-win-cdc-cmd-rsp', 3, nodes(
        r'(?:' + re.escape('soc_inst|subsys_periph|fes_win_cdc|fes_win_cdc|cmd_fifo|') + r'[^ ]+|'
        + re.escape('soc_inst|subsys_periph|fes_win_cdc|fes_win_cdc|rsp_fifo|') + r'[^ ]+)(?:\|[^ ]+)?'),
        'Platform Designer mm_ccb clock-crossing FIFOs for fes_win_cdc.'),
    VIC_COLOR_ADDRESS_PIPELINE,
)


def toggle_assignment(record: dict) -> tuple[str, ...]:
    """C64 minimal-scanout builds do not require toggle synchronizer QSF rules."""
    return TOGGLE_ASSIGNMENT


def select_bases(record: dict) -> tuple[dict, ...]:
    """Return the reviewed timing signoff bases for fes.c64 minimal-scanout builds."""
    return BASES
