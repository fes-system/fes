"""fes.cdi's reviewed signoff bases (scanout/machine_findings.py is the engine).

The standard DE25 CD-i 490 runs on fes_de25_min_scanout (minimal clk_sys
scanout) behind fes_de25_min_session_display, as the Atari ST does, so the
scanout's crossings are the ST's, bound by the same clocks_min.sdc lines
(cdi-clocks.sdc sources it). The machine's own findings are two advisories
inside the CD-i core (core|...): endpoint tension and two nets the fitter
mapped onto both a synchronous clear and a clock enable. Timing is gated
separately, and every one of them is one clock domain.

Reviewed against the first fit (012ca8391, seed 1, 20 Dec 2026): the CD-i's
window control reported no crossing rows there, so this table admits none.
"""
import re

from boards.de25nano.scanout.machine_findings import E, PIXEL, nodes, advisory

TABLE = 'boards/de25nano/cdi/signoff_bases.py'
SOURCES = {
    'boards/de25nano/scanout/fes_de25_min_scanout.v':
        '153cdc092c6c0fa6d91c13e03d718b68e930182e052114e0950620452b7fb2e9',
    'boards/de25nano/scanout/clocks_min.sdc':
        '9cdbfc75721bb1e3f76097bcf18b18a12d76c584c6c2cff5470c955c77190874',
}
TOGGLE_ASSIGNMENT = ()

SYS = 'pll_inst|iopll_0_outclk0'
MIN_SCANOUT_MEM = E + re.escape('display|memory|')
CORE = E + re.escape('core|')
# A fitter copy of a register: the name varies from fit to fit.
COPY = r'(?:~DUPLICATE|~_Duplicate_\d+)?'

MIN_SCANOUT_SDC = (
    'set fes_de25_min_scanout_base {soc_inst|subsys_periph|fes_scanout|fes_scanout|display|memory}',
    'source [file join [file dirname [info script]] clocks.sdc]',
)
MIN_SCANOUT_GRAY = ('Dual-clock M20K pixel FIFO pointer crossing in fes_de25_min_scanout.v (clk_sys 100 MHz <-> '
                    'pixel_clk 74.25 MHz): 12-bit Gray-coded write/read pointers change at most one bit per '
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
