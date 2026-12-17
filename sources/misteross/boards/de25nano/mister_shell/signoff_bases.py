"""fes.mister-shell's reviewed signoff bases (scanout/machine_findings.py is the engine).

Every MiSTer port compiles the same shell, so these bases admit the shell's
own findings for every port: its named crossings and the upstream hps_io it
supplies, and reviewed advisories for the min-scanout menu reply hold and
constant crop control (Deano, 16 Dec 2026). A port's findings inside its own core (emu) are in its own table,
config/port-signoff/<core_id>.toml (Deano, 11 Dec 2026). Each crossing basis
quotes the mister-shell-clocks.sdc lines that bound its rows, as compiled
into the project, and says what qualifies them.
"""
import re

from boards.de25nano.scanout.machine_findings import E, advisory, nodes

TABLE = 'boards/de25nano/mister_shell/signoff_bases.py'
SHELL = 'boards/de25nano/mister_shell/'
# The bases' arguments rest on these files; the record pins them (build.py SOURCES).
SOURCES = {
    'boards/de25nano/scanout/fes_de25_min_scanout.v':
        '0eb532e5dd90e711809826184bdacb5f6c30354e8a38924f4f26fc62364c6dc2',
    'boards/de25nano/scanout/clocks_min.sdc':
        '419a90d4d2520cd414c5873db5dba13f82699b2ebf9534b71d75679b9cc923dd',
}
TOGGLE_ASSIGNMENT = ()

SYS = re.escape('pll_inst|iopll_0_outclk0')
PIXEL = re.escape('fes_video_inst|video_clock|iopll_0_outclk0')
MIN_SCANOUT_MEM = E + re.escape('display|memory|')
MIN_SCANOUT_SDC = (
    'set fes_de25_min_scanout_base {soc_inst|subsys_periph|fes_scanout|fes_scanout|display|memory}',
    'source [file join [file dirname [info script]] clocks.sdc]',
)
# The core's clocks are its own IOPLL's outputs, as the shell names that IOPLL
# in each plan build.py picks: the single IOPLL, the cascade's second stage
# (u_s2) or the HVIO IOPLL of divider modulation and reconfiguration (u_hvio).
CORE = E + (r'emu\|pll\|(?:fes_mister_core_pll|u_s2\|fes_mister_core_pll_s2|u_hvio\|fes_mister_core_pll_hvio)'
            r'_outclk\d+')
# A port names its hps_io instance; it is one level below emu.
CALC = E + r'emu\|[A-Za-z_][A-Za-z0-9_]*\|video_calc\|'


# A fitter copy of a register keeps its name with a suffix, spelled as the
# pc386 table records (signoff_bases.COPY there): the fit picks which.
COPY = r'(?:~DUPLICATE|~_Duplicate(?:_?\d+)?(?:DUPLICATE)?)?'


def reg(name):
    """One shell register, or any bit of it when the name ends in [*], or a fitter copy of it."""
    if name.endswith('[*]'):
        return E + re.escape(name[:-3]) + r'\[(?:\d+|\*)\]' + COPY
    return E + re.escape(name) + COPY


def crossing(rule, name, sources, sinks, clocks, count, sdc, qualifier):
    return {'rule': rule, 'name': name, 'count': count, 'sdc': sdc, 'qualifier': qualifier,
            'match': {0: nodes(sources), 1: nodes(sinks), 2: clocks[0], 3: clocks[1]}}


BUNDLE_SDC = ('    set_net_delay -max 10.000 -from $launches -to $captures',
              '    set_data_delay 10.000 -from $launches -to $captures',
              '    set_max_skew 10.000 -from $launches -to $captures',
              '    set_max_delay 10.000 -from $launches -to $captures')
FIRST_STAGE_SDC = ('    set_false_path -from $launches -to $first_d',)
CALC_HEAD_SDC = ('    set_false_path -to $calc_head',)
CALC_WORDS_SDC = ('set_false_path -from $calc_words -to $calc_dout',)

GP_REPLY = ('Core to transport: the GP reply word. fes_mister_gp_crossing.v loads reply_payload only while '
            'reply_toggle equals its synchronised echo, flips the toggle, and holds the word until the '
            'transport has copied it: gpi takes reply_payload only when the two-stage reply_sync has seen the '
            'new toggle. The bundle is bounded to 10 ns of flight and skew, less than the two-stage delay. '
            'Its width is the bits the core drives (the SDC requires 17 to 32 registers).')
PICTURE_SIZE = ('Pixel to transport: the picture size. fes_mister_scaler.v holds src_w/src_h while its valid is '
                'high; fes_mister_transport.v copies them into picture_q only while the two-stage '
                'picture_valid_sync is high. The bundle is bounded to 10 ns of flight and skew.')
PUBLISH = ('Core to pixel: the scaler\'s publish toggle into its three-stage pub_sync synchroniser, the '
           'first stage\'s D pin a false path. The design assistant asks for a skew bound on a one-bit toggle.')
MIN_SCANOUT_GRAY = ('Dual-clock M20K pixel FIFO pointer crossing in fes_de25_min_scanout.v (clk_sys 100 MHz <-> '
                    'pixel_clk 74.25 MHz): 10-bit Gray-coded write/read pointers change at most one bit per '
                    'source clock and cross two-stage synchronisers (wr_gray_sync0/1, rd_gray_sync0/1). '
                    'clocks_min.sdc cuts launch->stage0 D and bounds total net_delay, data_delay and max_skew '
                    'within 8.000 ns (under one 9.9 ns 100 MHz clock).')
MIN_SCANOUT_CROP = ('Sys to pixel held crop control in fes_de25_min_scanout.v: arm_crop_sys is captured only on '
                    'the clk_sys frame-arm edge that flips frame_arm_toggle_sys, held steady across the '
                    'frame-arm toggle round trip, and sampled into armed_crop_pix two pixel clocks after '
                    'frame_arm_sync reaches stage 2 (before active raster starts). clocks_min.sdc bounds net, '
                    'data, skew and max delay to 9.500 ns.')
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
CALC_INPUTS = ('Core and output raster to clk_100 (the shell\'s clk_sys): hps_io video_calc samples the core\'s '
               'vs/hs/de and the output vsync into vs_sync, hs_sync, de_sync and vs_hdmi_sync, each the first '
               'stage of a two-register synchroniser, only its D pin asynchronous (Deano, 11 Dec 2026). Upstream '
               'cuts these clock groups whole.')
CALC_WORDS = ('clk_100 to the core\'s clock: video_calc\'s measurement words, read into dout when the host asks '
              'over UIO. As upstream, a read that lands on an update may tear one word, and the host reads again '
              'on a resolution change (Deano, 11 Dec 2026).')
GP_HOLD = ('The GP bundles\' hold is checked one receiving edge earlier: each capture is enabled only after '
           'the toggle\'s two-stage synchroniser (Deano, 11 Dec 2026). Their setup is bounded by set_max_delay, '
           'which overrides a setup multicycle, so none is set.')
PICTURE_HOLD = ('The picture geometry\'s hold is checked one receiving edge earlier: fes_mister_scaler.v holds '
                'pub_width/pub_height/pub_aspect for a whole source frame after pub_toggle, and copies them into '
                'next_w/next_h/next_aspect only after the three-stage pub_sync. A first IOPLL in front of a '
                'retunable core moves its clock edges by several ns (Deano, 17 Dec 2026). Setup is bounded by '
                'set_max_delay, which overrides a setup multicycle, so none is set.')
RESET_FANOUT = ('Lint advisory: the peripheral reset synchroniser\'s output drives the display memory\'s '
                'asynchronous clear, the scaler\'s synchronous clear and, through its logic, clock enables. '
                'This is the board\'s shared reset; the counts move from fit to fit.')
MENU_REPLY_HOLD = (
    'Area advisory, mister.sdram-probe (Deano reviewed and approved it on 2026-12-16): '
    'fes_menu_control.response_data is a deliberate hold, written in the same cycle as response_valid '
    'and sampled by fes_display_cdc into returned_payload. In this shell both sides of that CDC are '
    'clk_sys. The reviewed row is this one register, 16 bits, recommended adjustment -1, with 9.219 ns '
    'of minimum average slack. Removing the register would change every session display. Area is bounded '
    'by the fit\'s resource report, not by this rule.')
MENU_REPLY_PIPELINE = advisory(
    'FLP-40006', 'min-scanout-menu-reply-hold', 0,
    E + re.escape('display|control|response_data') + COPY, MENU_REPLY_HOLD)
MENU_REPLY_PIPELINE['match'][1] = '-1'
MENU_REPLY_PIPELINE['match'][3] = '16'

ARM_CROP_HOLD = (
    'Reset advisory, mister.sdram-probe (Deano reviewed and approved it on 2026-12-16): '
    'fes_de25_mister_shell.v ties the session display crop_960 to 0; its min-scanout '
    'instance leaves CROP_RESET_SYNC at its default 0. The g_arm_crop_async branch '
    'asynchronously clears arm_crop_sys to 0 on reset_n and otherwise only loads crop_960, '
    'so this held crop control is constant by construction in the shell. It is not a '
    'stuck reset synchroniser and its value does not affect reset release. From and to '
    'clock are the same clk_sys.')
ARM_CROP_CONSTANT = advisory(
    'RES-50010', 'min-scanout-arm-crop-constant', 0,
    E + re.escape('display|memory|arm_crop_sys') + COPY, ARM_CROP_HOLD)
ARM_CROP_CONSTANT['match'][1] = re.escape(
    'soc_inst|rst_controller_002|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain_out')
ARM_CROP_CONSTANT['match'][2] = SYS
ARM_CROP_CONSTANT['match'][3] = SYS

BASES = (
    crossing('CDC-50001', 'gp-reply', reg('gp_crossing|reply_payload[*]'), reg('gp_crossing|gpi[*]'),
             (CORE, SYS), None, BUNDLE_SDC, GP_REPLY),
    crossing('CDC-50001', 'picture-size', '(?:%s|%s)' % (reg('scaler|src_w[*]'), reg('scaler|src_h[*]')),
             reg('transport|picture_q[*]'), (PIXEL, SYS), 24, BUNDLE_SDC, PICTURE_SIZE),
    crossing('CDC-50001', 'video-calc-core-raster', E + r'emu\|.+', CALC + '(?:vs|hs|de)_sync' + COPY,
             (CORE, SYS), 3, CALC_HEAD_SDC, CALC_INPUTS),
    crossing('CDC-50001', 'video-calc-output-vsync', reg('video_mux[*]'), CALC + 'vs_hdmi_sync' + COPY,
             (PIXEL, SYS), 1, CALC_HEAD_SDC, CALC_INPUTS),
    crossing('CDC-50001', 'video-calc-words', CALC + r'vid_(?:htime|vtime|pix|vtime_hdmi)\[(?:\d+|\*)\]' + COPY,
             CALC + r'dout\[(?:\d+|\*)\]' + COPY, (SYS, CORE), 16, CALC_WORDS_SDC, CALC_WORDS),
    # The fitter reports these two status crossings in some fits and treats them as
    # synchronised in others (an NES fit on 16 Dec 2026 reported neither); each is
    # reviewed for 0 or 1 rows, and its constraint is required either way (Deano, 16 Dec 2026).
    {**crossing('CDC-50001', 'min-scanout-frame-started-ok', MIN_SCANOUT_MEM + 'frame_started_ok_pix',
                MIN_SCANOUT_MEM + 'frame_started_ok_cap', (PIXEL, SYS), 1, MIN_SCANOUT_SDC,
                MIN_SCANOUT_FRAME_STATUS), 'minimum': 0},
    {**crossing('CDC-50001', 'min-scanout-frame-underflow', MIN_SCANOUT_MEM + 'frame_underflow_pix',
                MIN_SCANOUT_MEM + 'frame_underflow_cap', (PIXEL, SYS), 1, MIN_SCANOUT_SDC,
                MIN_SCANOUT_FRAME_STATUS), 'minimum': 0},
    crossing('CDC-50002', 'picture-publish', reg('scaler|pub_toggle'), reg('scaler|pub_sync[*]'),
             (CORE, PIXEL), 1, FIRST_STAGE_SDC, PUBLISH),
    {'rule': 'CDC-50008', 'name': 'min-scanout-wr-gray', 'count': 1, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_GRAY,
     'match': {0: nodes(MIN_SCANOUT_MEM + r'wr_gray_sys\[\*\]'),
               1: nodes(MIN_SCANOUT_MEM + r'wr_gray_sync0\[\*\]'),
               2: SYS, 3: PIXEL, 4: '2'}},
    {'rule': 'CDC-50008', 'name': 'min-scanout-rd-gray', 'count': 1, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_GRAY,
     'match': {0: nodes(MIN_SCANOUT_MEM + r'rd_gray_pix\[\*\]'),
               1: nodes(MIN_SCANOUT_MEM + r'rd_gray_sync0\[\*\]'),
               2: PIXEL, 3: SYS, 4: '2'}},
    {'rule': 'CDC-50102', 'name': 'min-scanout-arm-crop', 'count': 1, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_CROP,
     'match': {0: nodes(MIN_SCANOUT_MEM + 'arm_crop_sys'),
               1: nodes(MIN_SCANOUT_MEM + 'armed_crop_pix'),
               2: SYS, 3: PIXEL}},
    {'rule': 'CDC-50102', 'name': 'min-scanout-fault-h', 'count': 1, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_FAULT,
     'match': {0: nodes(MIN_SCANOUT_MEM + r'fault_h_pix\[\*\]'),
               1: nodes(MIN_SCANOUT_MEM + r'fault_h_cap\[\*\]'),
               2: PIXEL, 3: SYS}},
    {'rule': 'CDC-50102', 'name': 'min-scanout-fault-lane', 'count': 1, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_FAULT,
     'match': {0: nodes(MIN_SCANOUT_MEM + r'fault_lane_pix\[\*\]'),
               1: nodes(MIN_SCANOUT_MEM + r'fault_lane_cap\[\*\]'),
               2: PIXEL, 3: SYS}},
    {'rule': 'CDC-50102', 'name': 'min-scanout-fault-v', 'count': 1, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_FAULT,
     'match': {0: nodes(MIN_SCANOUT_MEM + r'fault_v_pix\[\*\]'),
               1: nodes(MIN_SCANOUT_MEM + r'fault_v_cap\[\*\]'),
               2: PIXEL, 3: SYS}},
    {'rule': 'TMC-20019', 'name': 'gp-hold-multicycle', 'count': 2,
     'sdc': ('        set_multicycle_path -hold -end 1 -from $launches -to $captures',), 'qualifier': GP_HOLD,
     'match': {0: r'-from \[get_registers \{\{' + re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|gp_crossing|')
               + r'(?:request|reply)_payload\[\*\]\}\}\] -to .*',
               1: re.escape('Hold multicycle for this path exists but no setup multicycle was set.')}},
    {'rule': 'TMC-20019', 'name': 'picture-geometry-hold-multicycle', 'count': 1,
     'sdc': ('        set_multicycle_path -hold -end 1 -from $launches -to $captures',), 'qualifier': PICTURE_HOLD,
     'match': {0: r'-from \[get_registers \{\{' + re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|scaler|')
               + r'pub_width\[\*\]\} .*',
               1: re.escape('Hold multicycle for this path exists but no setup multicycle was set.')}},
    {'rule': 'LNT-30010', 'name': 'peripheral-reset-fanout', 'count': 1, 'sdc': (), 'qualifier': RESET_FANOUT,
     'match': {0: re.escape('soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain_out')}},
    MENU_REPLY_PIPELINE,
    ARM_CROP_CONSTANT,
)
