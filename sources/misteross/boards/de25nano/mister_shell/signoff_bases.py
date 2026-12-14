"""fes.mister-shell's reviewed signoff bases (scanout/machine_findings.py is the engine).

Every MiSTer port compiles the same shell, so these bases admit the shell's
own findings for every port: its named crossings and the upstream hps_io it
supplies. A port's findings inside its own core (emu) are in its own table,
config/port-signoff/<core_id>.toml (Deano, 11 Dec 2026). Each crossing basis
quotes the mister-shell-clocks.sdc lines that bound its rows, as compiled
into the project, and says what qualifies them.
"""
import re

from boards.de25nano.scanout.machine_findings import E, nodes

TABLE = 'boards/de25nano/mister_shell/signoff_bases.py'
SHELL = 'boards/de25nano/mister_shell/'
# The bases' arguments rest on these files; the record pins them (build.py SOURCES).
SOURCES = {}
TOGGLE_ASSIGNMENT = ()

SYS = re.escape('pll_inst|iopll_0_outclk0')
PIXEL = re.escape('fes_video_inst|video_clock|iopll_0_outclk0')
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
DISPLAY_REPLY = ('Pixel to transport: the session display\'s reply word, held by the display behind its '
                 'response toggle and copied once the two-stage response_sync has seen it (a CE-type bus). '
                 'The bundle is bounded to 10 ns of flight and skew.')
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
RESET_FANOUT = ('Lint advisory: the peripheral reset synchroniser\'s output drives the display memory\'s '
                'asynchronous clear, the scaler\'s synchronous clear and, through its logic, clock enables. '
                'This is the board\'s shared reset; the counts move from fit to fit.')

BASES = (
    crossing('CDC-50001', 'gp-reply', reg('gp_crossing|reply_payload[*]'), reg('gp_crossing|gpi[*]'),
             (CORE, SYS), None, BUNDLE_SDC, GP_REPLY),
    crossing('CDC-50001', 'picture-size', '(?:%s|%s)' % (reg('scaler|src_w[*]'), reg('scaler|src_h[*]')),
             reg('transport|picture_q[*]'), (PIXEL, SYS), 24, BUNDLE_SDC, PICTURE_SIZE),
    crossing('CDC-50001', 'video-calc-core-raster', E + r'emu\|.+', CALC + '(?:vs|hs|de)_sync' + COPY,
             (CORE, SYS), 3, CALC_HEAD_SDC, CALC_INPUTS),
    crossing('CDC-50001', 'video-calc-output-vsync', reg('display|compositor|video[*]'), CALC + 'vs_hdmi_sync' + COPY,
             (PIXEL, SYS), 1, CALC_HEAD_SDC, CALC_INPUTS),
    crossing('CDC-50001', 'video-calc-words', CALC + r'vid_(?:htime|vtime|pix|vtime_hdmi)\[(?:\d+|\*)\]' + COPY,
             CALC + r'dout\[(?:\d+|\*)\]' + COPY, (SYS, CORE), 16, CALC_WORDS_SDC, CALC_WORDS),
    crossing('CDC-50002', 'picture-publish', reg('scaler|pub_toggle'), reg('scaler|pub_sync[*]'),
             (CORE, PIXEL), 1, FIRST_STAGE_SDC, PUBLISH),
    {'rule': 'CDC-50102', 'name': 'display-reply', 'count': 2, 'sdc': BUNDLE_SDC, 'qualifier': DISPLAY_REPLY,
     'match': {0: nodes(reg('display|crossing|returned_payload[*]')),
               1: nodes('(?:%s|%s)' % (reg('display|crossing|response_data[*]'), reg('display|crossing|response_error'))),
               2: PIXEL, 3: SYS, 5: re.escape('CE-Type CDC Bus')}},
    {'rule': 'TMC-20019', 'name': 'gp-hold-multicycle', 'count': 2,
     'sdc': ('        set_multicycle_path -hold -end 1 -from $launches -to $captures',), 'qualifier': GP_HOLD,
     'match': {0: r'-from \[get_registers \{\{' + re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|gp_crossing|')
               + r'(?:request|reply)_payload\[\*\]\}\}\] -to .*',
               1: re.escape('Hold multicycle for this path exists but no setup multicycle was set.')}},
    {'rule': 'LNT-30010', 'name': 'peripheral-reset-fanout', 'count': 1, 'sdc': (), 'qualifier': RESET_FANOUT,
     'match': {0: re.escape('soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain_out')}},
)
