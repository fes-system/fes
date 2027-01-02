"""fes.mister-shell's reviewed signoff bases (scanout/machine_findings.py is the engine).

Every MiSTer port compiles the same shell, so these bases admit the shell's
own findings for every port: its named crossings and the upstream hps_io it
supplies, and reviewed advisories for the min-scanout menu reply hold and
constant crop control (Deano, 16 Dec 2026). A port's findings inside its own core (emu) are in its own table,
fes/signoff.toml in the port's fork (Deano, 11 and 21 Dec 2026). Each crossing basis
quotes the mister-shell-clocks.sdc lines that bound its rows, as compiled
into the project, and says what qualifies them.
"""
import re

from boards.de25nano.scanout.machine_findings import E, advisory, nodes

TABLE = 'boards/de25nano/mister_shell/signoff_bases.py'
SHELL = 'boards/de25nano/mister_shell/'
# The bases' arguments rest on these files; the record pins them (build.py SOURCES).
SOURCES = {
    'boards/de25nano/mister_shell/fes_mister_ddram.v':
        'b4b6c008dd17c16fbe00a86a3c5a1350eb7cccc6c1edcb21176efaae175b0302',
    'boards/de25nano/mister_shell/fes_mister_window.v':
        'db13b061241969c6741e79392aea6bdfc47b6379b2e0521c67a0dd25e1ffb0b5',
    'cores/fes-common/rtl/fes_hps_ddr_guard.v':
        '583572b89a4b4a645981e57e7af3c7ae7e29fe7386814452a1dab150523d8ebf',
    'boards/de25nano/shared-rtl/fes_de25_hps_window_control.v':
        'e908ff30afeec9e1ea0fc51a7c85afe8d8a572b81a1604c1dde09e859ed695bf',
    'boards/de25nano/scanout/fes_de25_min_scanout.v':
        '85686f93f74118decbea2d0cdb4c56cdbd4b5bb669ee8c4ce98fde8151fec39c',
    'boards/de25nano/scanout/clocks_min.sdc':
        'c2f96fb2cb2de6bf6bbbef9a65cc94fd5b184720fdc2212ebf875b6830ff0c93',
}
TOGGLE_ASSIGNMENT = ()

SYS = re.escape('pll_inst|iopll_0_outclk0')
MACHINE = re.escape('fes_machine_pll|machine_pll_refclk')
PIXEL = re.escape('fes_video_inst|video_clock|iopll_0_outclk0')
WINDOW = E + re.escape('window_control|')
MIN_SCANOUT_MEM = E + re.escape('display|memory|')
MIN_SCANOUT_SDC = (
    'set fes_de25_min_scanout_base {soc_inst|subsys_periph|fes_scanout|fes_scanout|display|memory}',
    'source [file join [file dirname [info script]] clocks.sdc]',
)
# The core's clocks are its own IOPLLs' outputs, as the shell names each PLL
# module's IOPLL (pll, and pll2 when the core has one) in the plan build.py
# picks: the plain IOPLL, or the HVIO one of divider modulation and
# reconfiguration (u_hvio).
CORE = E + r'emu\|pll2?\|(?:fes_mister_core_pll2?|u_hvio\|fes_mister_core_pll2?_hvio)_outclk\d+'
# A port instantiates the shell's hps_io directly in emu or at JTFRAME's
# u_frame|u_hps_io. The SDC requires exactly one video_calc in either case.
CALC = E + r'emu\|(?:[A-Za-z_][A-Za-z0-9_]*|u_frame\|u_hps_io)\|video_calc\|'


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
CALC_WORDS_SDC = ('set_false_path -from $calc_words -to $calc_dout',
                  '    set_clock_groups -asynchronous -group $core_pll_clocks -group $core_pll2_clocks')

GP_REPLY = ('Core to transport: the GP reply word. fes_mister_gp_crossing.v loads reply_payload only while '
            'reply_toggle equals its synchronised echo, flips the toggle, and holds the word until the '
            'transport has copied it: gpi takes reply_payload only when the two-stage reply_sync has seen the '
            'new toggle. The bundle is bounded to 10 ns of flight and skew, less than the two-stage delay. '
            'Its width is the bits the core drives (the SDC requires 17 to 32 registers).')
GP_REQUEST = ('Transport to core: the GP request word. fes_mister_gp_crossing.v loads request_payload only while '
              'request_toggle equals its synchronised echo, flips the toggle, and holds the word until the core '
              'has copied it: core_gpo takes request_payload only when the two-stage request_sync has seen the '
              'new toggle (request_seen differs from it). Quartus reports this as a CE-type transfer under '
              'request_seen and lists its skew and delays as unconstrained, but the held bundle\'s own '
              'set_net_delay, set_data_delay, set_max_skew and set_max_delay of 10 ns cover every '
              'request_payload to core_gpo path, which is less than the two-stage delay. Some fits report it '
              '(a GBA fit on 19 Dec 2026, 21 bits wide) and others do not.')
PICTURE_SIZE = ('Machine to transport: the picture size. fes_mister_capture.v holds pic_w_r/pic_h_r '
                'steady while pic_valid_r is high; fes_mister_transport.v copies them into picture_q '
                'only while the two-stage picture_valid_sync is high. The bundle is bounded to 10 ns '
                'of flight and skew.')
CAPTURE_DESC = ('Core to machine: held line descriptor bundle (desc_eof, desc_bank, desc_y, desc_w, '
                'desc_h, desc_beats, desc_interlaced, desc_field). fes_mister_capture.v loads desc_* after any M20K write settles and '
                'only flips wr_toggle afterward, holding desc_* until machine_clk finishes streaming '
                'the line and flips rd_ack back. Bounded to 10 ns net/data/skew/max delay, with -hold 1 '
                'because the core IOPLL clock tree arrives 3-5 ns after CLOCK1_50.')
AUDIO_SAMPLE = ('Core to machine: held audio sample bundle (core_signed, core_left, core_right, core_mix). '
                'fes_de25_mister_shell.v loads core_* in io_clk only while audio_toggle equals '
                'its synchronised echo audio_ack_sync[1] and flips audio_toggle afterward, holding '
                'all 35 bits until machine_clk copies them into signed_q/left_q/right_q/mix_q after '
                'two-stage audio_toggle_sync and flips audio_seen back. Bounded to 10 ns '
                'net/data/skew/max delay, with -hold 1 because the core IOPLL clock tree '
                'arrives 3-5 ns after CLOCK1_50.')
ASPECT = ('Core to transport: the picture shape and rotation (fes.mister-shell 1.8 and 1.9). '
          'fes_mister_aspect.v loads core_shape in CLK_VIDEO, from two equal samples in a row, only while '
          'core_toggle equals its synchronised echo ack_sync[1] and flips core_toggle in the same edge, holding '
          'all 28 bits until clk_sys has copied them into shape_q after the two-stage toggle_sync and echoed the '
          'toggle in seen. Bounded to 10 ns '
          'net/data/skew/max delay, with -hold 1 because the core IOPLL clock tree arrives 3-5 ns after '
          'CLOCK1_50; setup is bounded by set_max_delay.')
FILE_COUNT = ('Transport to core: the file burst\'s bank word counts (fes.mister-shell 1.6). '
              'fes_mister_file_burst.v writes count_a or count_b in clk_sys with the bank\'s FILE_COMMIT and '
              'flips that bank\'s commit toggle in the same write; the transport refuses FILE_DATA and '
              'FILE_COMMIT to a bank until its done toggle has returned, so the count stays held from the '
              'commit until the bank has drained. The core clock copies each count every clock into held_a '
              'and held_b with no logic between, which Quartus lists as a bus of unsynchronised registers, '
              'but the drain reads held_a/held_b only after the two-stage commit_a_sync/commit_b_sync has '
              'seen the toggle, more than two core clocks after the count settled. Bounded to 10 ns '
              'net/data/skew/max delay, with -hold 1 because the core IOPLL clock tree arrives 3-5 ns '
              'after CLOCK1_50.')
WINDOW_BASE = ('Peripheral to machine: the grant base. fes_de25_hps_window_control.v writes base_lo only '
               'while granted is clear, so base_lo is settled long before granted crosses granted_sync '
               'and base_machine copies it. Bounded to 10 ns of flight and skew.')
WINDOW_FAULT = ('Machine to peripheral: the held fault record. fes_de25_hps_window_control.v launches '
                'fault_launch alongside fault_request until fault_ack returns. Bounded to 10 ns of '
                'flight and skew.')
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
CALC_INPUTS = ('Core and output raster to clk_100 (the shell\'s clk_sys): hps_io video_calc samples the core\'s '
               'vs/hs/de and the output vsync into vs_sync, hs_sync, de_sync and vs_hdmi_sync, each the first '
               'stage of a two-register synchroniser, only its D pin asynchronous (Deano, 11 Dec 2026). Upstream '
               'cuts these clock groups whole.')
CALC_WORDS = ('clk_100 to the core\'s clock: video_calc\'s measurement words, read into dout when the host asks '
              'over UIO. As upstream, a read that lands on an update may tear one word, and the host reads again '
              'on a resolution change (Deano, 11 Dec 2026). In a core with a second PLL the raster\'s own words '
              '(vid_int, vid_nres, vid_hcnt, ...) are on that PLL\'s clock and cross to dout the same way, between '
              'the two asynchronous clock groups; with one PLL they are timed. Once a mode has settled they hold '
              'still, but for vid_int, which alternates in an interlaced one. Every dout bit takes words of both '
              'kinds, and its row names at most five of their registers: which ones changes from fit to fit, so a '
              'row may show either clock (N64, 24 Dec 2026).')
GP_HOLD = ('The GP bundles\' hold is checked one receiving edge earlier: each capture is enabled only after '
           'the toggle\'s two-stage synchroniser (Deano, 11 Dec 2026). Their setup is bounded by set_max_delay, '
           'which overrides a setup multicycle, so none is set.')
CAPTURE_HOLD = ('The line descriptor bundle\'s hold is checked one receiving edge earlier: fes_mister_capture.v '
                'captures rd_* only after the two-stage rd_toggle_sync synchroniser, while desc_* stays held '
                'until rd_ack returns. A core IOPLL behind CLOCK1_50 moves its edges later, so hold is '
                'checked one CLOCK1_50 edge earlier; setup is bounded by set_max_delay.')
AUDIO_HOLD = ('The audio sample bundle\'s hold is checked one receiving edge earlier: fes_de25_mister_shell.v '
              'captures {left_q, right_q, signed_q, mix_q} only after the two-stage audio_toggle_sync synchroniser, '
              'while {core_left, core_right, core_signed, core_mix} stays held until audio_seen echoes back. A core '
              'IOPLL behind CLOCK1_50 moves its edges later, so hold is checked one CLOCK1_50 edge '
              'earlier; setup is bounded by set_max_delay.')
AUDIO_NO_MIN = (AUDIO_HOLD + ' A core whose PLL runs from the FPGA memory\'s reference pin (fpga_ddr.py) has '
                'no such row: Quartus sees no relation between that pin and CLOCK1_50. The constraint is there '
                'all the same, and mister-shell-clocks.sdc stops when the bundle\'s endpoints change.')
RESET_FANOUT = ('Lint advisory: the peripheral reset synchroniser\'s output drives the display memory\'s '
                'asynchronous clear and control logic. '
                'This is the board\'s shared reset; the counts move from fit to fit.')
DDRAM_POINTER_HOLD = ('The DDRAM FIFOs\' Gray-coded pointers (fes_mister_ddram.v cmd_fifo, wdata_fifo, rdata_fifo: '
                      'wgray and rgray into their *_sync0 first stages) cross as bundles bounded by set_max_skew 5 ns '
                      'and a 10 ns net, data and max delay, as the shell\'s other held bundles. Hold is checked one '
                      'receiving edge earlier: a pointer taken an edge early is one more whole cycle of lag, which the '
                      'Gray rule allows, and a core IOPLL behind CLOCK1_50 moves its edges later. A core that ties '
                      'DDRAM_* off has none of these rows; one that drives them has all six, as '
                      'mister-shell-clocks.sdc requires of each pointer\'s endpoints.')
FPGA_DDR_CONTROLLER = ('Only a port whose DDRAM is the board\'s FPGA-only LPDDR4 (fes/ddram.toml, fpga_ddr.py) has this '
                       'row; every other port has none. It is the memory controller IP\'s own constraint, in the SDC '
                       'Quartus generates with the IP: a minimum delay into the hard memory controller\'s core '
                       'registers, whose setup the hard block\'s own timing model checks. The shell writes no '
                       'constraint on that path and does not change the IP\'s. The row is matched by its exact text and '
                       'generated file and line, so a controller Quartus generates differently is reviewed again.')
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


def shell_storage(name, array, bits, percent, blocks, qualifier):
    """Only the named fragments of the window and DDRAM queues when fitted as M20Ks."""
    ram = array + '_rtl_0|auto_generated|altera_syncram_impl1|ALTERA_SYNCRAM'
    return {'rule': 'FLP-10000', 'name': name, 'count': blocks, 'minimum': 0, 'sdc': (),
            'match': {0: r'M20K_X\d+_Y\d+_N\d+', 1: str(bits), 2: re.escape(percent), 3: E + re.escape(ram)},
            'qualifier': qualifier}


# The fitter can use logic or block RAM. Linked GBA mapped both queues to M20Ks.
WINDOW_DATA = ('The two-entry fes_hps_ddr_guard at window port 0 holds 128 bits per command. '
               'Three 80-bit fragments and one 16-bit fragment hold those 256 bits. '
               'FLP-10000 reports unused capacity in those blocks.')


BASES = (
    crossing('CDC-50001', 'gp-reply', reg('gp_crossing|reply_payload[*]'), reg('gp_crossing|gpi[*]'),
             (CORE, SYS), None, BUNDLE_SDC, GP_REPLY),
    # One row or none: which fits report it varies (GP_REQUEST).
    {**crossing('CDC-50003', 'gp-request', reg('gp_crossing|request_payload[*]'), reg('gp_crossing|core_gpo[*]'),
                (SYS, CORE), 1, BUNDLE_SDC, GP_REQUEST), 'minimum': 0},
    crossing('CDC-50001', 'capture-desc',
             '(?:%s|%s|%s|%s|%s|%s|%s|%s)' % (reg('capture|desc_eof'), reg('capture|desc_bank'),
                                        reg('capture|desc_y[*]'), reg('capture|desc_w[*]'),
                                        reg('capture|desc_h[*]'), reg('capture|desc_beats[*]'),
                                        reg('capture|desc_interlaced'), reg('capture|desc_field')),
             '(?:%s|%s|%s|%s|%s|%s|%s|%s)' % (reg('capture|rd_eof'), reg('capture|rd_bank'),
                                        reg('capture|rd_y[*]'), reg('capture|rd_w[*]'),
                                        reg('capture|rd_h[*]'), reg('capture|rd_beats[*]'),
                                        reg('capture|rd_interlaced'), reg('capture|rd_field')),
             (CORE, MACHINE), None, BUNDLE_SDC, CAPTURE_DESC),
    crossing('CDC-50001', 'picture-size', '(?:%s|%s)' % (reg('capture|pic_w_r[*]'), reg('capture|pic_h_r[*]')),
             reg('transport|picture_q[*]'), (MACHINE, SYS), 20, BUNDLE_SDC, PICTURE_SIZE),
    crossing('CDC-50001', 'audio-sample',
             '(?:%s|%s|%s|%s)' % (reg('core_signed'), reg('core_left[*]'), reg('core_right[*]'), reg('core_mix[*]')),
             '(?:%s|%s|%s|%s)' % (reg('signed_q'), reg('left_q[*]'), reg('right_q[*]'), reg('mix_q[*]')),
             (CORE, MACHINE), None, BUNDLE_SDC, AUDIO_SAMPLE),
    crossing('CDC-50001', 'aspect', reg('aspect|core_shape[*]'), reg('aspect|shape_q[*]'),
             (CORE, SYS), None, BUNDLE_SDC, ASPECT),
    crossing('CDC-50006', 'file-count-a', reg('file_burst|count_a[*]'), reg('file_burst|held_a[*]'),
             (SYS, CORE), 1, BUNDLE_SDC, FILE_COUNT),
    crossing('CDC-50006', 'file-count-b', reg('file_burst|count_b[*]'), reg('file_burst|held_b[*]'),
             (SYS, CORE), 1, BUNDLE_SDC, FILE_COUNT),
    crossing('CDC-50001', 'window-base', WINDOW + r'base_lo\[\d+\](?:~DUPLICATE)?',
             WINDOW + r'base_machine\[\d+\]', (SYS, MACHINE), None, BUNDLE_SDC, WINDOW_BASE),
    crossing('CDC-50001', 'window-fault-record', WINDOW + r'fault_launch\[\d+\]',
             WINDOW + r'machine_fault\[\d+\]', (MACHINE, SYS), None, BUNDLE_SDC, WINDOW_FAULT),
    crossing('CDC-50001', 'video-calc-core-raster', E + r'emu\|.+', CALC + '(?:vs|hs|de)_sync' + COPY,
             (CORE, SYS), 3, CALC_HEAD_SDC, CALC_INPUTS),
    crossing('CDC-50001', 'video-calc-output-vsync', MIN_SCANOUT_MEM + 'video_vs' + COPY, CALC + 'vs_hdmi_sync' + COPY,
             (PIXEL, SYS), 1, CALC_HEAD_SDC, CALC_INPUTS),
    crossing('CDC-50001', 'video-calc-words',
             CALC + r'vid_(?:htime|vtime|pix|vtime_hdmi|int|nres|hcnt|vcnt|ccnt|pixrep|de_h|de_v|fclks)'
                    r'\[(?:\d+|\*)\]' + COPY,
             CALC + r'dout\[(?:\d+|\*)\]' + COPY, (nodes('(?:%s|%s)' % (SYS, CORE)), CORE), 16,
             CALC_WORDS_SDC, CALC_WORDS),
    # The fitter reports these two status crossings in some fits and treats them as
    # synchronised in others (an NES fit on 16 Dec 2026 reported neither); each is
    # reviewed for 0 or 1 rows, and its constraint is required either way (Deano, 16 Dec 2026).
    {**crossing('CDC-50001', 'min-scanout-frame-started-ok', MIN_SCANOUT_MEM + 'frame_started_ok_pix',
                MIN_SCANOUT_MEM + 'frame_started_ok_cap', (PIXEL, SYS), 1, MIN_SCANOUT_SDC,
                MIN_SCANOUT_FRAME_STATUS), 'minimum': 0},
    {**crossing('CDC-50001', 'min-scanout-frame-underflow', MIN_SCANOUT_MEM + 'frame_underflow_pix',
                MIN_SCANOUT_MEM + 'frame_underflow_cap', (PIXEL, SYS), 1, MIN_SCANOUT_SDC,
                MIN_SCANOUT_FRAME_STATUS), 'minimum': 0},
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
    # Quartus Pro reports the crop crossing under CDC-50102 or, in a fit that leaves arm_crop_sys
    # unduplicated, under CDC-50002; each basis admits 0..1 rows (#622, as #614 for CDC-50001).
    {'rule': 'CDC-50102', 'name': 'min-scanout-arm-crop', 'count': 1, 'minimum': 0, 'sdc': MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_CROP,
     'match': {0: nodes(MIN_SCANOUT_MEM + 'arm_crop_sys'),
               1: nodes(MIN_SCANOUT_MEM + 'armed_crop_pix'),
               2: SYS, 3: PIXEL}},
    {'rule': 'CDC-50002', 'name': 'min-scanout-arm-crop-single-path', 'count': 1, 'minimum': 0,
     'sdc': MIN_SCANOUT_SDC, 'qualifier': MIN_SCANOUT_CROP_SINGLE_PATH,
     'match': {0: nodes(MIN_SCANOUT_MEM + 'arm_crop_sys'),
               1: nodes(MIN_SCANOUT_MEM + 'armed_crop_pix'),
               2: SYS, 3: PIXEL, 4: re.escape('Asynchronous transfer')}},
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
    {'rule': 'TMC-20019', 'name': 'file-count-hold-multicycle', 'count': 1,
     'sdc': ('        set_multicycle_path -hold -end 1 -from $launches -to $captures',), 'qualifier': FILE_COUNT,
     'match': {0: r'-from \[get_registers \{\{' + re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|file_burst|')
               + r'count_a\[\*\]\} .*',
               1: re.escape('Hold multicycle for this path exists but no setup multicycle was set.')}},
    {'rule': 'TMC-20019', 'name': 'capture-desc-hold-multicycle', 'count': 1,
     'sdc': ('        set_multicycle_path -hold -end 1 -from $launches -to $captures',), 'qualifier': CAPTURE_HOLD,
     'match': {0: r'-from \[get_registers \{' + re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|capture|')
               + r'desc_eof .*',
               1: re.escape('Hold multicycle for this path exists but no setup multicycle was set.')}},
    {'rule': 'TMC-20021', 'name': 'capture-desc-max-delay-no-min', 'count': 1,
     'sdc': ('    set_max_delay 10.000 -from $launches -to $captures',), 'qualifier': CAPTURE_HOLD,
     'match': {0: r'-from \[get_registers \{' + re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|capture|')
               + r'desc_eof .*',
               1: re.escape('Max delay for this path exists but no min delay was set.')}},
    {'rule': 'TMC-20019', 'name': 'audio-sample-hold-multicycle', 'count': 1,
     'sdc': ('        set_multicycle_path -hold -end 1 -from $launches -to $captures',), 'qualifier': AUDIO_HOLD,
     'match': {0: r'-from \[get_registers \{' + re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|')
               + r'core_signed .*',
               1: re.escape('Hold multicycle for this path exists but no setup multicycle was set.')}},
    {'rule': 'TMC-20021', 'name': 'audio-sample-max-delay-no-min', 'count': 1, 'minimum': 0,
     'sdc': ('    set_max_delay 10.000 -from $launches -to $captures',), 'qualifier': AUDIO_NO_MIN,
     'match': {0: r'-from \[get_registers \{' + re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|')
               + r'core_signed .*',
               1: re.escape('Max delay for this path exists but no min delay was set.')}},
    {'rule': 'TMC-20019', 'name': 'aspect-hold-multicycle', 'count': 1,
     'sdc': ('        set_multicycle_path -hold -end 1 -from $launches -to $captures',), 'qualifier': ASPECT,
     'match': {0: r'-from \[get_registers \{+' + re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|aspect|')
               + r'core_shape\[\*\]\}+\] -to .*',
               1: re.escape('Hold multicycle for this path exists but no setup multicycle was set.')}},
    {'rule': 'TMC-20019', 'name': 'ddram-pointer-hold-multicycle', 'count': 6, 'minimum': 0,
     'sdc': ('            set_multicycle_path -hold -end 1 -from $launches -to $captures',),
     'qualifier': DDRAM_POINTER_HOLD,
     'match': {0: r'-from \[get_registers \{' + re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|ddram|')
               + r'(?:cmd|wdata|rdata)_fifo\|[wr]gray\[\*\]\}\] -to .*',
               1: re.escape('Hold multicycle for this path exists but no setup multicycle was set.')}},
    {'rule': 'TMC-20021', 'name': 'ddram-pointer-max-delay-no-min', 'count': 6, 'minimum': 0,
     'sdc': ('            set_max_delay 10.000 -from $launches -to $captures',),
     'qualifier': DDRAM_POINTER_HOLD,
     'match': {0: r'-from \[get_registers \{' + re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|ddram|')
               + r'(?:cmd|wdata|rdata)_fifo\|[wr]gray\[\*\]\}\] -to .*',
               1: re.escape('Max delay for this path exists but no min delay was set.')}},
    {'rule': 'TMC-20021', 'name': 'fpga-ddr-controller-min-delay-no-max', 'count': 1, 'minimum': 0, 'sdc': (),
     'qualifier': FPGA_DDR_CONTROLLER,
     'match': {0: re.escape('-to [get_registers {fpga_ddr|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0*arch_0*hmc_core_reg}]'),
               1: re.escape('Min delay for this path exists but no max delay was set.'),
               2: re.escape('EMIF_Qsys_emif_ddr4a_0_emif_io96b_lpddr4_510_57dosrq.sdc:334 (from IP)')}},
    {'rule': 'LNT-30010', 'name': 'peripheral-reset-fanout', 'count': None, 'sdc': (), 'qualifier': RESET_FANOUT,
     'match': {0: re.escape('soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain_out')}},
    advisory('FLP-10000', 'f2sdram-win-cdc-cmd-rsp', 3, nodes(
        r'(?:' + re.escape('soc_inst|subsys_periph|fes_win_cdc|fes_win_cdc|cmd_fifo|') + r'[^ ]+|'
        + re.escape('soc_inst|subsys_periph|fes_win_cdc|fes_win_cdc|rsp_fifo|') + r'[^ ]+)(?:\|[^ ]+)?'),
        'Platform Designer mm_ccb clock-crossing FIFOs for fes_win_cdc.'),
    shell_storage('window-command-wide', 'window|port0|command_writedata', 80, '0.4', 3, WINDOW_DATA),
    shell_storage('window-command-tail', 'window|port0|command_writedata', 16, '0.1', 1, WINDOW_DATA),
    shell_storage('window-tag-beats', 'window|tag_beats', 128, '0.6', 1,
                  'fes_mister_window stores an eight-bit beat count for each of the 16 outstanding reads. '
                  'FLP-10000 reports unused capacity when the fitter puts the 128 bits in a block RAM.'),
    shell_storage('window-tag-last-low', 'window|tag_last_low_rtl', 32, '0.2', 1,
                  'The 16 read tags in fes_mister_window hold first-high and last-low flags for masking '
                  'the half-words at both ends. This 32-bit block reports unused M20K capacity.'),
    shell_storage('ddram-command', 'ddram|cmd_fifo|memory', 384, '1.9', 1,
                  'The 16-entry command FIFO in fes_mister_ddram uses dual-clock M20K storage. '
                  'This mapping uses 24 bits per entry in one block. The finding concerns unused capacity.'),
    shell_storage('ddram-write-data', 'ddram|wdata_fifo|memory', 1536, '7.5', 1,
                  'The 64-entry packed write FIFO in fes_mister_ddram uses dual-clock M20K storage. '
                  'This block holds a 24-bit slice of each entry. The finding concerns unused capacity.'),
    {'rule': 'TMC-20602', 'name': 'ddram-read-ready-tension', 'count': 1, 'minimum': 0, 'sdc': (),
     'match': {0: E + re.escape('ddram|ddram_dout_ready')},
     'qualifier': 'fes_mister_ddram registers the read-ready pulse on ddram_clk for a returned beat or '
                  'a retained line hit. It enables the core to consume the word. TMC-20602 reports the '
                  'spread of the endpoints downstream of this register. The routed setup and hold checks '
                  'still apply, and the FIFO pointer crossings are reviewed separately.'},
    MENU_REPLY_PIPELINE,
)


# Ninja-Kun's 24 MHz clk_sys is the first flip-flop divider of its 48 MHz
# core PLL. These exact compiled constraints bind its clock name and phase to
# that divider; accepting the name does not add a timing exception.
NINJA_CLOCK_SDC = (
    '    0 ninja_clk24 1 2',
    '    set divider_reg [get_registers "${base}|emu|GameCore|clkgen|CLKDIV\\[$index\\]"]',
    '    set divider_source [get_pins -compatibility_mode -nocase "${base}|emu|GameCore|clkgen|CLKDIV\\[$index\\]|clk"]',
    '    create_generated_clock -name $name -source $divider_source -edges [list $first [expr {$first + $half}] [expr {$first + 2 * $half}]] $divider_reg',
)
NINJA_CLOCK_BASES = frozenset(('gp-reply', 'file-count-a', 'file-count-b', 'video-calc-words'))


def select_bases(record):
    """Choose the exact port-specific mapping without changing crossing bounds."""
    core_id = record['parameters']['core_id']
    if core_id == 'mister.ninjakun':
        chosen = []
        for basis in BASES:
            if basis['name'] not in NINJA_CLOCK_BASES:
                chosen.append(basis)
                continue
            item = dict(basis)
            item['match'] = dict(basis['match'])
            for column in (2, 3):
                if column in item['match']:
                    item['match'][column] = item['match'][column].replace(CORE, '(?:' + CORE + '|ninja_clk24)')
            item['sdc'] = (*basis['sdc'], *NINJA_CLOCK_SDC)
            chosen.append(item)
        return tuple(chosen)
    fit = {'mister.megacd': 'Mega-CD framebuffer', 'mister.saturn': 'Saturn video burst'}.get(core_id)
    if fit is None:
        return BASES
    command = shell_storage(
        f'ddram-{core_id.removeprefix("mister.")}-command', 'ddram|cmd_fifo|memory', 416, '2', 1,
        f'The {fit} fit retains 26 of the 38 bits per command in fes_mister_ddram. '
        'The 16 entries occupy one dual-clock M20K. FLP-10000 reports unused capacity in that block.')
    return tuple(command if basis['name'] == 'ddram-command' else basis for basis in BASES)
