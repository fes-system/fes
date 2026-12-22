"""fes.cdi's reviewed signoff bases (scanout/machine_findings.py is the engine).

The standard DE25 CD-i 490 runs on fes_de25_min_scanout (minimal clk_sys
scanout) behind fes_de25_min_session_display, as the Atari ST does, so the
scanout's crossings are the ST's, bound by the same clocks_min.sdc lines
(cdi-clocks.sdc sources it). The machine's own findings are two advisories
inside the CD-i core (core|...): endpoint tension and two nets the fitter
mapped onto both a synchronous clear and a clock enable. Timing is gated
separately, and every one of them is one clock domain.

The first fit (012ca8391, seed 1, 20 Dec 2026) reported no window control
crossing. The fit of 27f86ab3b (22 Dec 2026) reported two bits of the grant
base, base_lo[16] and base_lo[22]: the crossing the ST's table reviews, held
by the same handshake and bounded by the same lines in cdi-clocks.sdc. Deano
admitted it on 22 Dec 2026. The window's fault record has not been reported
and is not admitted.
"""
import re

from boards.de25nano.scanout.machine_findings import E, MACHINE, PIXEL, nodes, advisory

TABLE = 'boards/de25nano/cdi/signoff_bases.py'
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
WINDOW = E + re.escape('window_control|')
MIN_SCANOUT_MEM = E + re.escape('display|memory|')
CORE = E + re.escape('core|')
# A fitter copy of a register: the name varies from fit to fit.
COPY = r'(?:~DUPLICATE|~_Duplicate_\d+)?'

WINDOW_BASE_SDC = (
    '    window_base {window_control|base_lo[*] window_control|base_lo[*]~DUPLICATE*} {window_control|base_machine[*]} 20 64 20 32',
    '    window_granted {window_control|granted} {window_control|granted_sync[0]} 1',
    '    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]',
    '    set_false_path -from $launches -to $first_d',
    'set machine_clock [get_clocks -nowarn {fes_machine_pll|machine_pll_outclk0}]',
    'if {[get_collection_size $machine_clock] != 1} {',
    '    error "DE25 CD-i machine clock is missing or ambiguous"',
    'set machine_period [get_clock_info -period $machine_clock]',
    'set machine_bundle_max_ns [format %.3f [expr {min(10.0, (floor($machine_period * 1000.0) - 1.0) / 1000.0)}]]',
    '    set_net_delay -max $machine_bundle_max_ns -from $launches -to $captures',
    '    set_data_delay $machine_bundle_max_ns -from $launches -to $captures',
    '    set_max_skew $machine_bundle_max_ns -from $launches -to $captures',
    '    set_max_delay $machine_bundle_max_ns -from $launches -to $captures',
    '    set_min_delay 0.000 -from $launches -to $captures',
)
MIN_SCANOUT_SDC = (
    'set fes_de25_min_scanout_base {soc_inst|subsys_periph|fes_scanout|fes_scanout|display|memory}',
    'source [file join [file dirname [info script]] clocks.sdc]',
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

TENSION = ('Placement advisory inside the CD-i core: a register whose endpoints are spread across the '
           'device (the machine reset, the SDRAM controller\'s ready, the FMV parser\'s macroblock valid, '
           'or a fitter copy of one). Every such path is a single-clock path that the timing report '
           'checks; the setup and hold slacks gate the package, not this count.')
FMV_RUN_END = ('cdi_fmv_ctrl.sv: the sequencer state S_RUN_END loads run_a4 (run_a4 <= run_after) and the '
               'synthesis maps that onto run_a4\'s synchronous clear and clock enable. One machine-clock '
               'domain, no asynchronous reset.')
PICTURE_PAIR = ('cdi_mcd212_picture.sv: pair_valid enables the decode step (sub <= sub + 1 while a pixel pair is '
                'held) and the synthesis maps it onto sub\'s synchronous clear and clock enable. One '
                'machine-clock domain, no asynchronous reset.')


def lint(name, driver, qualifier):
    """One driver, and no asynchronous reset: a later fit where it reaches an async clear is not admitted."""
    return {'rule': 'LNT-30010', 'name': name, 'count': None, 'sdc': (), 'qualifier': qualifier,
            'match': {0: CORE + re.escape(driver) + COPY, 1: '--'}}


BASES = (
    # Quartus reports some, all or none of the base bits from fit to fit, so the rows are bound
    # by name and clock and counted, as in the other tables, and not pinned to a number.
    {'rule': 'CDC-50001', 'name': 'window-base', 'count': None, 'sdc': WINDOW_BASE_SDC,
     'qualifier': WINDOW_BASE,
     'match': {0: nodes(WINDOW + r'base_lo\[\d+\](?:~DUPLICATE)?'), 1: nodes(WINDOW + r'base_machine\[\d+\]'),
               2: re.escape(SYS), 3: re.escape(MACHINE)}},
    # Quartus reports these two status crossings in some fits and treats them as
    # synchronised in others; each is reviewed for 0 or 1 rows, as the ST's.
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
    # The crop crossing comes under CDC-50102, or under CDC-50002 in a fit that
    # leaves arm_crop_sys unduplicated; each basis admits 0..1 rows (#622).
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
    advisory('TMC-20602', 'cdi-core-tension', 0, CORE + r'[^ ]+', TENSION),
    lint('fmv-run-end', 'player|board|video|ctrl|sq.S_RUN_END', FMV_RUN_END),
    lint('picture-pair-valid', 'player|core|machine|video|picture|pair_valid', PICTURE_PAIR),
)


def select_bases(record: dict) -> tuple[dict, ...]:
    """The reviewed timing signoff bases for the standard DE25 CD-i."""
    return BASES
