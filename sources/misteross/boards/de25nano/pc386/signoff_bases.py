"""pc386's reviewed signoff bases (scanout/machine_findings.py is the engine).

Each crossing basis names its rows, the pc386-clocks.sdc lines that bound
them, and the synchroniser or handshake that qualifies them. SOURCES pins
the shared RTL those arguments rest on, as the record captured it, so a
change to a handshake forces the bases to be reviewed again. This file is
in pc386's source closure only.
"""
import re

from boards.de25nano.scanout.machine_findings import S, E, MACHINE, PIXEL, nodes, advisory

# A fitter copy of a register keeps its name with a suffix. The recorded fits'
# reports and timing.tsv files spell it ~DUPLICATE, or ~_Duplicate with no
# number, a number (~_Duplicate1, ~_Duplicate0) or an underscored one
# (~_Duplicate_2), and the fitter stacks a further copy as a bare DUPLICATE
# (~_Duplicate1DUPLICATE, ~_Duplicate_1DUPLICATE, ~_DuplicateDUPLICATE). No
# recorded name mixes ~DUPLICATE with ~_Duplicate, so COPY takes one or the
# other. The fit picks which, so a basis that names a register admits each of
# those spellings of a copy of it, and no other name. Deano accepted fitter
# copies of the names the bases accept on 24 Nov 2026 (#2187), when a fit
# reported cpu_biu_reset~_Duplicate.
COPY = r'(?:~DUPLICATE|~_Duplicate(?:_?\d+)?(?:DUPLICATE)?)?'


def lint(name, driver_pattern, qualifier):
    # machine_findings.lint admits only ~_Duplicate_N; it is in every DE25 machine's closure, so the
    # pc386 table builds its own rather than move their BUILD_IDs.
    return {'rule': 'LNT-30010', 'name': name, 'count': None, 'sdc': (), 'qualifier': qualifier,
            'match': {0: S + driver_pattern}}

TABLE = 'boards/de25nano/pc386/signoff_bases.py'
# The SX enables the native VGA trailer and PCM publisher, both in the
# machine clock domain. The trailer precedes the existing completed-frame
# publication and does not change its payload, ownership or CDC handshake.
# pc386_gameport, 16-bit DMA2 ch5, SB16 DSP 4.05 + CT1745 mixer, the stereo
# mixer, and pc386_atapi all run synchronously in clk and add zero new CDC
# crossings. Each fit checks its reported crossings against the same constraints
# and bases.
# pc386_at_core and pc386_machine pass the synchronous cd_hold wire to pc386_atapi and pc386_cdda without altering any CDC handshake.
# pc386_cdda, CT1745 CD-audio mixer gains, and stereo CD-DA mixing run synchronously in clk and add zero new CDC crossings.
# pc386_uart (COM1 NS16550A, 3F8h-3FFh, IRQ 4) runs synchronously in clk with logic-only FIFOs and adds zero new CDC crossings.
# 15/16-bpp VBE direct-color scanout runs synchronously in clk with zero new CDC crossings.
# OPL3 (YMF262, 388h-38Bh, SB base+0..3/8..9, stereo L/R into pc386_mixer) runs synchronously in clk with zero new CDC crossings.
# pc386_mpu401 (UART mode, 330h-331h, IRQ 2/9) and pc386_mpu401_bridge (HPS DDR MIDI/PCM transport, 2 M10Ks) run synchronously in clk and add zero new CDC crossings.
# gameport_mode[1:0] (fes.pc386.machine word 7) is synchronous in clk and adds zero new CDC crossings.
SOURCES = {
    'cores/fes-common/rtl/i386/fes_i386_cpu.sv': '0db4e61844acc19b3c949f731615f9c4bd6688449c8b78b952b8c62e03ef5e75',
    'cores/fes-pc386/rtl/pc386_at_core.sv': '2f7380a2f8fe68012e3e7f180d29eb4103b30ffa57d220215ba35fa1f34c5eb9',
    'cores/fes-pc386/rtl/pc386_vga_scanout.sv': '0df7651f7ee211089218c3b7f03c807632b64b87147c008056a5760073b5884b',
    'cores/fes-pc386/rtl/pc386_machine.sv': 'c95ece1a48f018c7fb5005741bb70878ca517174a2fdeccf11dffd058d85c282',
    'cores/fes-pc386/rtl/pc386_io.sv': '2fdd7aedbb19c3f542636018b3fe920e6bb6540cd28c8abed6e8520ea20ca8f2',
    'cores/fes-pc386/rtl/pc386_audio.sv': 'f248e38aac9674fb0ce7436aa295654733287b3696685135e23de30f4eca84ab',
    'cores/fes-common/rtl/fes_build_id_rom.v': '782982df49e6d0c7dfacabdc15eea75c3dcfb40005b38dafc3098fdcb1aeff88',
    'boards/de25nano/shared-rtl/fes_de25_hps_window_control.v':
        'e908ff30afeec9e1ea0fc51a7c85afe8d8a572b81a1604c1dde09e859ed695bf',
    'boards/de25nano/scanout/fes_de25_min_scanout.v':
        'fdf4fb6ff0914e6f2d8039e32c936111b51b7c9099cb4b0151e3f8ef9e620222',
    'boards/de25nano/scanout/clocks_min.sdc':
        '536df4b2c4d24e82711a08d34d13705996ebc11589eede9a3d5fe2309b988daa',
}


# The constraints each window crossing basis quotes, verbatim from pc386-clocks.sdc.
def bundle_sdc(maximum):
    return (f'    set_net_delay -max {maximum} -from $launches -to $captures',
            f'    set_data_delay {maximum} -from $launches -to $captures',
            f'    set_max_skew {maximum} -from $launches -to $captures',
            f'    set_max_delay {maximum} -from $launches -to $captures',
            '    set_min_delay 0.000 -from $launches -to $captures')


MACHINE_BUNDLE_LIMIT_SDC = (
    'set machine_clock [get_clocks -nowarn {fes_machine_pll|machine_pll_outclk0}]',
    'if {[get_collection_size $machine_clock] != 1} {',
    '    error "DE25 pc386 machine clock is missing or ambiguous"',
    'set machine_period [get_clock_info -period $machine_clock]',
    'set machine_bundle_max_ns [format %.3f [expr {min(10.0, (floor($machine_period * 1000.0) - 1.0) / 1000.0)}]]',
)
TOGGLE_ASSIGNMENT = ()
RAM = ('Area advisory: a small logical RAM placed alone in a physical M20K. These are the machine '
       'netlist\'s cache tags and probes, VGA, keyboard-controller, RTC, CMOS and FDC tables and OPL2 '
       'banks; the window guards\' two-bank command stores (fes_hps_ddr_guard) and the arbiter\'s unpack '
       'FIFOs; and the window bridge\'s four-deep command FIFO (Platform Designer mm_ccb). Area is '
       'bounded by the fit\'s resource report, not by this rule.')
FLP_486DX_CACHE_AREA = ('Area advisory: a small logical RAM alone in a physical M20K. These rows appeared '
                        'on the 6da96048 486DX seed-1 fit after main\'s #2598 486DX read cache grew from '
                        '128 to 256 KiB, with this PR\'s F2SDRAM write_rsp_fifo kept in block RAM. Area is '
                        'bounded by the fit\'s resource report, not by this rule. The 43 fes_scanout and '
                        '5 fes_win_cdc rows remain under the existing reviewed small-rams basis.')
F2SDRAM_WRITE_RSP_FIFO = re.escape(
    'soc_inst|mm_interconnect_0|subsys_hps_f2sdram_adapter_axi4_sub_agent|write_rsp_fifo|'
    'my_altera_avalon_sc_fifo_wr|infer_mem_rtl_0|auto_generated|altera_syncram_impl1|ALTERA_SYNCRAM')
TENSION = ('Placement advisory: registers in the machine netlist with many endpoints spread across the '
           'CPU. The named ones are fes_i386_cpu control registers (stall, drain, wait, reset and fault '
           'flags) and the machine reset; the others are auto-named machine-netlist registers. Every clock '
           'meets setup, hold, recovery and removal at every corner, which the gate requires separately. '
           'A fitter copy of a named register (~_Duplicate_N) is the same register: Deano accepted that '
           'spelling on 23 Nov 2026 (#2036), when the fit at dfacd28e1 split cpu_biu_reset and reported '
           'cpu_biu_reset~_Duplicate_2 (6,484 endpoints) where the fit at 3401bb193 reported the undivided '
           'register (8,001 endpoints); the same copy is reviewed under LNT-30010 biu-reset. '
           'machine_at_decoder_state, _phase and _cycle_port are pc386_io.sv\'s I/O cycle state, phase counter '
           'and latched port (the AT core\'s port decoder), and audio_dsp_write is the register on pc386_audio.sv\'s '
           'Sound Blaster DSP (pc386_sb) write input; all are machine-clock registers. Deano admitted them on 24 Nov 2026 (#2187), when '
           'the i486DX slice-1 fit (seed 1) reported them and their ~DUPLICATE copies.')
CPU_CONTROL_STEM = (r'(?:cpu_[a-z0-9_]+|reset|_\d+_|machine_at_decoder_(?:state|phase|cycle_port)|audio_dsp_write)'
                    r'(?:\[\d+\])?')
CPU_CONTROL_TENSION = advisory('TMC-20602', 'cpu-control-tension', 0, S + CPU_CONTROL_STEM + COPY, TENSION)

# A fitted location identifies a TimeQuest register to prove, even when the
# fitter changes the generated stem across seeds. The row/column classes are
# the general routing resources reported for the DE25's Agilex 5 device.
# The non-location forms are fitter enable/clear derivatives.
RETIMED_LOCATION = (r'(?:BLOCK_INPUT_MUX_PASSTHROUGH|C1|C4|C8|R0|R1|R2|R4|R6|R12)'
                    r'_X(?P<x>[0-9]+)_Y(?P<y>[0-9]+)_N[0-9]+_I[0-9]+_dff')
# The qualifier only selects a candidate for the per-fit TimeQuest proof.
# The proof establishes the register's topology and timing.
RETIMED_STEM = (r'(?:[A-Za-z][A-Za-z0-9_]*|_[0-9]+_)(?:\[[0-9]+\])?~'
                r'(?:_?[A-Za-z0-9]+(?:_[A-Za-z0-9]+)*_)?')
RETIMED_ENABLE_CLEAR = r'(?:cpu_[a-z0-9_]+|_[0-9]+_)(?:\[[0-9]+\])?~(?:DUPLICATE)?(?:ENA|SCLR)_dff'
# The C28 DX fits reported indexed and unindexed mixed duplicate spellings
# for CPU controls and decoder state. Both forms require live fitted proof.
RETIMED_TENSION_NODES = S + ('(?:' + RETIMED_STEM + RETIMED_LOCATION + '|' + RETIMED_ENABLE_CLEAR
                             + '|' + CPU_CONTROL_STEM + r'~DUPLICATE_Duplicate(?:_[0-9]+)?'
                             + '|' + CPU_CONTROL_STEM + r'~DUPLICATE\.rtm_bwd_[0-9]+)')
RETIMED_TENSION = ('Fitter-placement advisory, both models (#2263). A located name must agree with its reported '
                   'register X/Y location. Every reported register needs exact unique '
                   'TimeQuest ownership on the machine clock and only machine-clock data keepers '
                   'in both directions. All four fitted corners must have nonnegative worst incoming '
                   'and outgoing setup and hold slack, no inter-clock or cut setup or hold paths, '
                   'and asynchronous structure limited to each register\'s own Q arc. '
                   'Normal and false-path queries must find zero outgoing recovery and removal paths. '
                   'The detailed unconstrained-path report must exclude every subject. '
                   'The ordinary timing and CDC analyses still apply.')
RETIMED_CONTROL_TENSION = advisory('TMC-20602', 'retimed-machine-control-tension', 0,
                                   RETIMED_TENSION_NODES, RETIMED_TENSION)
# The window control block's held bundles (fes_de25_hps_window_control.v),
# between the board's peripheral clock (clk_sys, 100 MHz) and the machine
# clock. Their rows depend on the design and not on the seed: every seed of
# #2036's own fits reports neither, and every seed of some designs built on it
# reports the same nine base bits. So these two bases bind their rows by name
# and clock and record the count, as the advisories do, rather than pinning it.
SYS = 'pll_inst|iopll_0_outclk0'
WINDOW = E + re.escape('window_control|')
WINDOW_BASE_SDC = (
    '    window_base {window_control|base_lo[*] window_control|base_lo[*]~DUPLICATE*} '
    '{window_control|base_machine[*]} 20 64 20 32',
    '    window_granted {window_control|granted} {window_control|granted_sync[0]} 1',
    '    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]',
    '    set_false_path -from $launches -to $first_d',
    *MACHINE_BUNDLE_LIMIT_SDC, *bundle_sdc('$machine_bundle_max_ns'))
WINDOW_FAULT_SDC = (
    '    window_fault_record {window_control|fault_launch[*]} {window_control|machine_fault[*]} 5 5 5 5',
    '    window_fault_request {window_control|fault_request} {window_control|fault_request_sync[0]} 1',
    '    window_fault_ack {window_control|fault_ack} {window_control|fault_ack_sync[0]} 1',
    '    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]',
    '    set_false_path -from $launches -to $first_d',
    *MACHINE_BUNDLE_LIMIT_SDC, *bundle_sdc('$machine_bundle_max_ns'))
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
MIN_SCANOUT_CROP_SINGLE_PATH = (MIN_SCANOUT_CROP + ' When the fitter leaves arm_crop_sys unduplicated, '
                                'Quartus Pro 26.3 ignores set_max_skew on its one path (Warning 332182) and '
                                'reports the crossing under CDC-50002, not CDC-50102; the net, data and max '
                                'delay bounds still hold it. One rule or the other carries it (#622).')
MIN_SCANOUT_FAULT = ('Pixel to sys held fault-coordinate metadata in fes_de25_min_scanout.v: fault_h_pix, '
                     'fault_v_pix and fault_lane_pix are latched on the first underflow in pixel_clk and stay '
                     'constant while the sticky fault flag is held across the frame_end_toggle_pix synchroniser; '
                     'clk_sys captures *_cap only after frame_end_sync completes two-stage synchronisation. '
                     'clocks_min.sdc bounds net, data, skew and max delay to 9.500 ns.')
# The minimal scanout's two pixel-to-sys frame-status flags, reviewed as the
# other fes_de25_min_scanout.v boards review them (mister_shell/signoff_bases.py).
# The fitter reports them in some fits and treats them as synchronised in others
# (PCP5 08636994 seed 11 reported frame_underflow alone), so each is reviewed for
# 0 or 1 rows; clocks_min.sdc's frame_start_ok and frame_end_meta groups bound
# both. Deano approved this form for PCP5 on 17 Dec 2026.
MIN_SCANOUT_FRAME_STATUS = (
    'Pixel to sys 1-bit held frame-status flag in fes_de25_min_scanout.v: '
    'frame_started_ok_pix and frame_underflow_pix are updated strictly before toggling '
    'frame_started_toggle_pix or frame_end_toggle_pix, held steady across the toggle '
    'synchroniser round trip, and sampled into *_cap on the clk_sys edge edge-detecting '
    'two-stage synchronisation. clocks_min.sdc bounds frame_start_ok and frame_end_meta '
    'net, data, skew and max delay to 9.500 ns.')
BIU_RESET = ('fes_i386_cpu\'s BIU reset, a machine-clock register: it drives synchronous clears, and the '
             'synthesis netlist also uses it in clock enables (fetch prediction). It is not an '
             'asynchronous reset; its paths are timed in the machine clock. In the post-fit atom database '
             'for 486DX seed 1 at b840b088, cpu_biu_reset~_Duplicate_2.comb is a bypassed FF whose '
             'non-inverting input comes from a copy of the BIU reset register with the same data and clock '
             'as the original, and whose output drives the reported cache-clear and fetch-prediction loads. '
             'In the post-fit atom database for 486DX at 5895a025 (#2599), cpu_biu_reset~_Duplicate.comb '
             'is the same structure: a bypassed FF whose only, non-inverting input is the Q of '
             'cpu_biu_reset~_Duplicate_3, which has the original\'s D source and machine clock; TimeQuest '
             'reports a positive-unate D-to-Q arc through it; it drives the interrupt-take and cache '
             'clears and the fetch-prediction enable. Deano accepted that spelling on 3 Dec 2026 (#2599). '
             'Those measurements do not establish other fitted spellings: either .comb alias below is '
             'admitted only after the registered producer proves that exact fitted node as a unique '
             'machine-clock register with the live retimed-topology and timing checks.')
# Only these observed passthrough spellings are candidates. Each must also pass the live fitted proof;
# other .comb nodes may be actual logic.
BIU_RESET_FIT_PROOF = r'cpu_biu_reset~_Duplicate(?:_2)?\.comb'
BIU_RESET_DRIVER = r'cpu_biu_reset(?:' + COPY + r'|~_Duplicate\.comb|~_Duplicate_2\.comb)'
MACHINE_RESET = ('pc386_system\'s machine reset, a machine-clock register fed by the board\'s reset '
                 'synchroniser: it drives asynchronous clears (8259 masks), synchronous clears and, '
                 'through the netlist, RTC clock enables. Its recovery and removal are timed in the '
                 'machine clock.')

BUILD_ID_ROM = ('Area advisory: the build ID is four 32-bit words in a block RAM of its own (fes_build_id_rom.v), '
                'once behind the display\'s identity port and once behind the machine\'s. An M20K is the only '
                'storage whose contents Quartus can replace after the fit, which keeps the ID out of placement '
                'and routing, so FLP-10000 reports the unused capacity of both. scripts/build_id_rom.py checks '
                'them in the fitted RAM summary. Area is bounded by the fit\'s resource report, not by this rule.')

BASES = (
    {'rule': 'CDC-50001', 'name': 'window-base', 'count': None, 'sdc': WINDOW_BASE_SDC,
     'qualifier': WINDOW_BASE,
     # Only the launches window_base's SDC collects (base_lo[*] and base_lo[*]~DUPLICATE*), and of
     # those only the spelling the recorded fits use; a ~_Duplicate copy would sit outside the bounds.
     'match': {0: nodes(WINDOW + r'base_lo\[\d+\](?:~DUPLICATE)?'), 1: nodes(WINDOW + r'base_machine\[\d+\]'),
               2: re.escape(SYS), 3: re.escape(MACHINE)}},
    {'rule': 'CDC-50001', 'name': 'window-fault-record', 'count': None, 'sdc': WINDOW_FAULT_SDC,
     'qualifier': WINDOW_FAULT,
     # window_fault_record's SDC collects fault_launch[*] alone, so no copy is admitted.
     'match': {0: nodes(WINDOW + r'fault_launch\[\d+\]'), 1: nodes(WINDOW + r'machine_fault\[\d+\]'),
               2: re.escape(MACHINE), 3: re.escape(SYS)}},
    {**lint('biu-reset', BIU_RESET_DRIVER, BIU_RESET),
     'fit_proof': S + BIU_RESET_FIT_PROOF},
    lint('machine-reset', 'reset' + COPY, MACHINE_RESET),
    advisory('FLP-10000', 'small-rams', 3, nodes(
        '(?:' + S + r'[^|]+|' + E + r'window\|port[0-2]\|command_[a-z]+_rtl_\d+|' + E + r'arbiter\|unpack[12]\|[^ ]+|'
        + re.escape('soc_inst|subsys_periph|fes_win_cdc|fes_win_cdc|cmd_fifo|') + r'[^ ]+)(?:\|[^ ]+)?'), RAM),
    advisory('FLP-10000', 'f2sdram-write-rsp-fifo', 3, nodes(F2SDRAM_WRITE_RSP_FIFO), FLP_486DX_CACHE_AREA),
    {**advisory('FLP-10000', 'build-id-rom', 3, E + r'(?:display\|memory\|)?' + re.escape(
        'build_id_rom|agilex.rom|auto_generated|altera_syncram_impl1|ALTERA_SYNCRAM'), BUILD_ID_ROM),
     'count': 2, 'minimum': 0},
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
    *({'rule': 'CDC-50001', 'name': 'min-scanout-' + name, 'count': 1, 'minimum': 0, 'sdc': MIN_SCANOUT_SDC,
       'qualifier': MIN_SCANOUT_FRAME_STATUS,
       'match': {0: nodes(MIN_SCANOUT_MEM + flag + '_pix'), 1: nodes(MIN_SCANOUT_MEM + flag + '_cap'),
                 2: re.escape(PIXEL), 3: re.escape(SYS)}}
      for name, flag in (('frame-started-ok', 'frame_started_ok'), ('frame-underflow', 'frame_underflow'))),
    CPU_CONTROL_TENSION,
    RETIMED_CONTROL_TENSION,
)

def toggle_assignment(record: dict) -> tuple[str, ...]:
    """Return the SDC toggle assignment list for this build record."""
    return ()


def select_bases(record: dict) -> tuple[dict, ...]:
    """Return the timing signoff basis table matching this build record."""
    return BASES
