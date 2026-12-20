"""fes.ramtest's reviewed signoff bases (scanout/machine_findings.py is the engine).

The managed DE25 RAM Tester runs on fes_de25_min_scanout (minimal clk_sys
scanout) with zero HPS DDR window. Each crossing basis names its rows, the
clocks_min.sdc lines that bound them, and the synchroniser or handshake that
qualifies them. The read-window sweep models add their capture clock's
crossings; their constraints are the ones ramtest_managed/build.py writes into
ramtest-sdram.sdc, which ramtest-clocks.sdc sources, so build.py is a cited
source.
"""
import re

from boards.de25nano.scanout.machine_findings import E, PIXEL, nodes

TABLE = 'boards/de25nano/ramtest_managed/signoff_bases.py'
SOURCES = {
    'boards/de25nano/scanout/fes_de25_min_scanout.v':
        '153cdc092c6c0fa6d91c13e03d718b68e930182e052114e0950620452b7fb2e9',
    'boards/de25nano/scanout/clocks_min.sdc':
        '9cdbfc75721bb1e3f76097bcf18b18a12d76c584c6c2cff5470c955c77190874',
    'boards/de25nano/ramtest_managed/build.py': 'bdecb05ab4228a289e455949a163f29e7c5a44cb7020c535d3a44178756fb22b',
}
TOGGLE_ASSIGNMENT = ()

SYS = 'pll_inst|iopll_0_outclk0'
MIN_SCANOUT_MEM = E + re.escape('display|memory|')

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

SWEEP_PHY = E + re.escape('sdram|sweep.phy|')
CAPTURE = 'fes_capture_pll|machine_pll_outclk2'
MACHINE = 'fes_machine_pll|machine_pll_outclk0'
SWEEP_SDC = ('source [file join [file dirname [info script]] ramtest-sdram.sdc]',)
SWEEP_READ_INPUTS = ('Sweep models only (owner\'s decision, 2026-12-19): the DQ pins into the read-capture '
                     'registers are not timed (set_false_path -from $sdram_data -to $sdram_capture in '
                     'ramtest-sdram.sdc), because where the word can be sampled is what the sweep measures on '
                     'the kit at every capture phase. The capture clock comes from fes_capture_pll, so the tool '
                     'sees it as unrelated to DRAM_CLK.')
SWEEP_HANDOFF = ('Sweep models only (owner\'s decision, 2026-12-20): fes_sdram_de25_sweep hands each captured '
                 'word to the machine clock at a rising edge (rise_q) or a falling edge then a rising edge '
                 '(fall_q), chosen from the phase so it lands half a clock to a whole clock after the capture '
                 'edge, and the word holds for a whole clock. ramtest-sdram.sdc holds every handoff path to '
                 'set_max_delay of half a clock and set_min_delay 0, which then hold at every phase. Both '
                 'clocks come from CLOCK1_50 through two PLLs, which the tool sees as unrelated.')

HELD_SDC = ('    set_max_skew 10.000 -from $launches -to $captures',
            '    set_max_delay 10.000 -from $launches -to $captures')
SNAPSHOT_SDC = ('set_max_skew 10.000 -from $launch -to $captures',
                'set_max_delay 10.000 -from $launch -to $captures')
HELD_CE = ('Reviewed and approved by Deano on 2026-12-20. Quartus reports this held bundle as a CE-type '
           'transfer under its handshake\'s synchronised control and lists some of its skew and delays as '
           'unconstrained, in fits whose machine clock is not a whole ratio of the other clock (first seen '
           'with the 112 MHz sweep). The bundle\'s own set_net_delay, set_data_delay, set_max_skew and '
           'set_max_delay of 10 ns in ramtest-clocks.sdc cover every path, less than the two-stage control '
           'delay, and the payload is held from its toggle until the acknowledgement returns, as the MiSTer '
           'shell\'s gp-request basis. 0 or 1 rows per fit.')


def held_ce(name, sources, sinks, clocks, sdc, note=''):
    return {'rule': 'CDC-50003', 'name': name, 'count': 1, 'minimum': 0, 'sdc': sdc,
            'qualifier': HELD_CE + note,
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
    held_ce('held-detail-snapshot', re.escape('scanner|detail_payload[*]'),
            re.escape('status_video|detail[*]'), (MACHINE, PIXEL), SNAPSHOT_SDC),
    held_ce('held-sweep-result', re.escape('sweep_result[*]'),
            re.escape('status_video|sweep_view.sweep[*]'), (MACHINE, PIXEL), SWEEP_SDC + SNAPSHOT_SDC,
            ' Sweep models only: the result is held from sweep_result_valid until reset; ramtest-sdram.sdc '
            'bounds it the same way.'),
    {'rule': 'CDC-50001', 'name': 'sweep-read-inputs', 'count': 16, 'minimum': 0, 'sdc': SWEEP_SDC,
     'qualifier': SWEEP_READ_INPUTS,
     'match': {0: re.escape('DRAM_DQ[') + r'\d+\]', 1: nodes(SWEEP_PHY + r'dq_capture\[\d+\]'),
               2: re.escape('DRAM_CLK'), 3: re.escape(CAPTURE)}},
    {'rule': 'CDC-50001', 'name': 'sweep-handoff-rise', 'count': 16, 'minimum': 0, 'sdc': SWEEP_SDC,
     'qualifier': SWEEP_HANDOFF,
     'match': {0: nodes(SWEEP_PHY + r'dq_capture\[\d+\]'), 1: nodes(SWEEP_PHY + r'rise_q\[\d+\]'),
               2: re.escape(CAPTURE), 3: re.escape(MACHINE)}},
    {'rule': 'CDC-50002', 'name': 'sweep-capture-lock', 'count': 1, 'minimum': 0, 'sdc': SWEEP_SDC,
     'qualifier': ('Sweep models only: fes_capture_pll\'s lock, a level, enters fes_de25_capture_pll_phase '
                   'through a two-stage machine-clock synchroniser (lock_sync); ramtest-sdram.sdc cuts the '
                   'first stage\'s D pin alone. The phase setter acts on the lock only after both stages, and '
                   'times out if it does not return.'),
     'match': {0: re.escape('fes_capture_pll|machine_pll|tennm_ph2_iopll~pll_ctrl_reg'),
               1: nodes(E + re.escape('capture_phase|lock_sync[0]')), 3: re.escape(MACHINE)}},
    {'rule': 'CDC-50007', 'name': 'sweep-handoff-fall', 'count': 1, 'minimum': 0, 'sdc': SWEEP_SDC,
     'qualifier': SWEEP_HANDOFF,
     'match': {0: nodes(SWEEP_PHY + r'dq_capture\[\*\]'), 1: nodes(SWEEP_PHY + r'fall_q\[\*\]'),
               2: re.escape(CAPTURE), 3: re.escape(MACHINE) + r'(?: \(INVERTED\))?'}},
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
)


def toggle_assignment(record: dict) -> tuple[str, ...]:
    """RAM Tester minimal-scanout builds do not require toggle synchronizer QSF rules."""
    return TOGGLE_ASSIGNMENT


def select_bases(record: dict) -> tuple[dict, ...]:
    """Return the reviewed timing signoff bases for fes.ramtest minimal-scanout builds."""
    return BASES
