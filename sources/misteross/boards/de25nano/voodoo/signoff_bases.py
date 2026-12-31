"""SST-1 uses the pilot's mailbox and display and the capture window from PC/XT."""
import re

from boards.de25nano.core_pilot import signoff_bases as pilot
from boards.de25nano.pcxt import signoff_bases as window
from boards.de25nano.scanout.machine_findings import E, PIXEL, advisory, nodes

TABLE = 'boards/de25nano/voodoo/signoff_bases.py'
SOURCES = {
    **pilot.SOURCES, **window.SOURCES,
    'boards/de25nano/voodoo/fes_de25_voodoo.sv':
        'f2d50d1436fa260d28c31d18ce796dc35f1d810947215355197f58e9e2f69a3f',
    'boards/de25nano/voodoo/ia32/fes_ia32_fifo.sv':
        '4fe8c38016941344ccfbaaf015cbccebe3b03e3cbeab132a9cccd6e65193826e',
    'boards/de25nano/voodoo/ia32/fes_ia32_link.sv':
        '9439e9f69df8a39334f5c4b4e9fe5cf6af084e5cfd07acf846935a722fd87164',
    'boards/de25nano/voodoo/ia32/fes_ia32_host.sv':
        '249381fc8988449936f9a378389e96ed633a1ef42ddf01a1fd14cef0fa137594',
    'boards/de25nano/voodoo/ia32/fes_ia32.sv':
        '94687923c5c069ff8f7e34d277723a82767111031a6fb9049794a8eea85f6b4f',
    'boards/de25nano/voodoo/ia32/fes_ia32_fetch.sv':
        '0901972d317d5249c9d7bc9576e749deacf57df56bf702e1bde680aaaf475430',
    'boards/de25nano/voodoo/ia32/fes_ia32_float.sv':
        'f3d96385b189c4cf294eb7680cb0c9d332d9b275846fed6df998b11753127a61',
    'boards/de25nano/voodoo/ia32/fes_ia32_real53.sv':
        'ccf1aca8273f62b4a783f588a1a5e16e840479981cabb0d924fa15c5707656e1',
    'cores/fes-common/rtl/i386/fes_x87_round.sv':
        'e642ba79dde9d898ad20259ae6ec5961ed2bfc4001f32ad2c3d3df2a84d70b01',
    'cores/fes-common/rtl/i386/fes_x87_fast.sv':
        '898a6c6b5e4ee58574a7852567d353d97e7fd7ed3e7e8f02fd3542b29f8c9241',
    'cores/fes-common/rtl/i386/fes_x87_core.sv':
        '10748faa01025cee69c530e2a2ae8a5dfa5930eb01555ff3b93cf8934a5f30be',
    'cores/fes-common/rtl/i386/fes_x87_slow.sv':
        '9a486e57ca167d8a81226f6327378e03e2b55916b381ceabca84d9981c9fed31',
    'boards/de25nano/voodoo/fes_sst1_raster.sv':
        'd82e033ca29543b095a0e50285195ea40e49bbeb3ae97c6da6483c354680521c',
    'boards/de25nano/voodoo/fes_sst1_sdram.sv':
        'f907d52741ce7fcba984f21343529ae05caaf02eee72e3dfc3779e1affeab702',
    pilot.TABLE: 'bd7b2add95c6c7ce578830df9f63d9c026f69273d91e1c7742dd070ecad9befc',
    window.TABLE: '2540a9d0d4c868ef7df0372fe5bb212918ae0ae8423fe01a13a83c37ea3cbd24',
    'boards/de25nano/voodoo/fes_sst1_scanout.sv':
        '77d4aa22c4289f943536f7b2fe34e34d1cd0b8c3e41c2cd43b46446a0b1afe56',
    'boards/de25nano/mister_shell/fpga_ddr.py':
        '0ae171608a14a6e4cc73f4a27614c027667675434f6935585d1b8aa0ca639815',
}
TOGGLE_ASSIGNMENT = ()
DISPLAY = E + re.escape('replay|display|')
RAM = 'soc_inst|subsys_periph|fes_scanout|fes_scanout|ram_pll|fes_tmu_pll_outclk0'
CPU = 'soc_inst|subsys_periph|fes_scanout|fes_scanout|ram_pll|fes_tmu_pll_outclk2'
# TMC-20602 measures placement spread. The ec11adae5 fit reported 10
# checkpoint GPR bits, 32 working GPR bits, 12 fetch controls, 3 sequencer
# bits and 52 retimed datapath registers. Quartus renumbers the copies on
# placement. Match only these groups in the single cpu_clk domain. The
# link synchronizer retains its separate counted basis and SDC checks.
GUEST = E + re.escape('guest|')
PLACED = r'(?:BLOCK_INPUT_MUX_PASSTHROUGH|[RC]\d+)_X\d+_Y\d+_N\d+_I\d+_dff'
COPY = r'(?:~(?:DUPLICATE(?:ENA_dff|_' + PLACED + r')?|ENA_dff|' + PLACED + r'))?'
GPR = r'(?:header\[(?:[4-9]|1[01])\]|processor\|gpr\[[0-7]\])\[(?:[0-9]|[12]\d|3[01])\]'
ISSUE = (r'processor\|(?:state\.(?:ISSUE|EXECUTE)|fetch\|(?:valid|'
         r'insn\.(?:op\[[0-5]\]|src_mem|dst_mem|repeat_string)))')
# The 94f572774 fit also placed an unnumbered xsyn mux. The 633046820
# fit identified the high write mask and x87 result distribution.
DATAPATH = (r'processor\|(?:(?:i\d+|add_\d+|left\[\d+\])~\d+(?:xsyn(?:_\d+)?)?|'
            r'i\d+~xsyn_\d+|reg_mask\[31\]~1)_' + PLACED)
FP_RESULT = (r'processor\|fpu\|(?:rounding\|res\.slot\[[0-2]\]|'
             r'normal\|(?:slot\[[0-2]\]|active\[3\]))(?:' + COPY + r'|~DUPLICATE_Duplicate)')
FIFO_SDC = (
    'foreach {source sink} {{wgray[*]} {wr_meta[*]} {rgray[*]} {rd_meta[*]}} {',
    '    set launches [get_registers "$base|guest|fifo|$source"]',
    '    set captures [get_registers "$base|guest|fifo|$sink"]',
    '    set heads [get_pins -compatibility_mode -nocase "$base|guest|fifo|$sink|d"]',
    '    set_false_path -from $launches -to $heads',
    '    set_net_delay -max 7.000 -from $launches -to $captures',
    '    set_data_delay 7.000 -from $launches -to $captures',
    '    set_max_skew 7.000 -from $launches -to $captures',
)
BASES = (
    # f8ad63ea5 and b902113d7 each reported one passthrough on i1570.
    # The two locations are alternatives for the same CPU cell.
    {'rule': 'TMC-20602', 'name': 'guest-passthrough', 'count': 1, 'minimum': 0, 'sdc': (),
     'qualifier': ('The fitted input mux is entirely inside fes_ia32, a single cpu_clk '
                   'domain. The register spread affects placement. All paths remain timed.'),
     'match': {0: GUEST + re.escape('processor|i1570~BLOCK_INPUT_MUX_PASSTHROUGH_') +
               r'(?:X61_Y31_N0_I31|X54_Y32_N0_I16)_dff'}},
    # The b902113d7 and b663951a6 fits distributed up to seven high
    # mask copies and seven retimed fetch controls in one placement.
    {'rule': 'TMC-20602', 'name': 'guest-mask-copies', 'count': 7, 'minimum': 0, 'sdc': (),
     'qualifier': ('The high GPR byte enable selects destination bits on cpu_clk. '
                   'These local input mux registers stay inside that clock domain.'),
     'match': {0: GUEST + re.escape('processor|reg_mask[31]~0_BLOCK_INPUT_MUX_PASSTHROUGH_') +
               r'(?:X54_Y32_N0_I21|X53_Y30_N0_I(?:21|69)|X48_Y32_N0_I13|X50_Y32_N0_I(?:44|13|0)|'
               r'X55_Y(?:27_N0_I15|31_N0_I13))_dff'}},
    {'rule': 'TMC-20602', 'name': 'guest-retimed-dispatch', 'count': 7, 'minimum': 0, 'sdc': (),
     'qualifier': ('Retimed copies of fetch valid and opcode bits 2 and 4 feed '
                   'issue control. Fetch and all consumers remain timed on cpu_clk.'),
     'match': {0: GUEST + re.escape('processor|fetch|') +
               r'(?:valid~RTM|insn\.op\[2\]~RTM(?:DUPLICATE)?|insn\.op\[4\]~RTM(?:_[12346]|DUPLICATE)?)'}},
    # In b663951a6 the fitter also retimed ECX and duplicated stack
    # and result selection controls. Keep the limits per CPU function.
    *({'rule': 'TMC-20602', 'name': 'guest-' + name, 'count': count, 'minimum': 0, 'sdc': (),
       'qualifier': reason + ' The register and its consumers stay timed on cpu_clk.',
       'match': {0: GUEST + re.escape('processor|') + pattern}}
      for name, count, reason, pattern in (
          ('retimed-ecx', 14, 'Retimed ECX bits 21, 29 and 30 feed address and operand selection.',
           r'gpr\[1\]\[(?:21|29|30)\]~RTM(?:_\d+)?(?:DUPLICATE)?(?:ENA_dff|_' + PLACED + r')?'),
          ('store-dispatch', 1, 'The decoded destination flag steers memory operations.',
           r'fetch\|insn\.dst_mem~DUPLICATE_Duplicate_2'),
          ('stack-selection', 6, 'The x87 TOP bits index the physical register map.',
           r'fpu\|(?:top\[1\]~RTM(?:_1DUPLICATE)?|top\[2\]~DUPLICATE)_Duplicate(?:_\d+)?'),
          ('rounded-valid', 1, 'Stage two marks the final result of the common x87 rounding pipeline.',
           r'fpu\|rounding\|valid\[2\]'),
          ('short-destination', 2, 'The short x87 pipeline carries the destination alongside the result.',
           r'fpu\|normal\|(?:slot\[1\]~DUPLICATE_Duplicate_4|slot\[2\]~_Duplicate)'),
          ('stack-mux', 5, 'Fitted x87 input muxes distribute the stack and forwarded result selection.',
           r'fpu\|(?:short_head~0_BLOCK_INPUT_MUX_PASSTHROUGH_X38_Y36_N0_I38|'
           r'Mux_0~2xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X38_Y36_N0_I(?:22|74)|'
           r'Mux_1~2xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X38_Y36_N0_I(?:20|37))_dff'),
      )),
    *({'rule': 'TMC-20602', 'name': 'guest-slow-' + name, 'count': 1, 'minimum': 0, 'sdc': (),
       'qualifier': ('The x87 iterative unit holds its result until consumed and prevents '
                     'a new operation while busy. Both handshakes remain timed on cpu_clk.'),
       'match': {0: GUEST + re.escape('processor|fpu|arithmetic|slow|' + node)}}
      for name, node in (('result', 'out_valid'), ('busy', 'busy~DUPLICATE'))),
    {'rule': 'TMC-20602', 'name': 'replay-raster-idle', 'count': 1, 'minimum': 0, 'sdc': (),
     'qualifier': ('The IDLE state in fes_sst1_raster controls admission of the next '
                   'primitive. The rasterizer and sequencer stay timed on machine_clk.'),
     'match': {0: E + re.escape('replay|card|card|raster|state.IDLE')}},
    {'rule': 'TMC-20602', 'name': 'guest-start', 'count': 1, 'minimum': 0, 'sdc': (),
     'qualifier': ('The 0013cd8cb fit reported the one-cycle START state. It loads the '
                   'initial registers and clears counters in the CPU clock domain. '
                   'Both the launch and the receiving registers remain timed on cpu_clk.'),
     'match': {0: GUEST + re.escape('stage.START')}},
    *(b for b in pilot.BASES if b['name'] != 'held-status-snapshot'),
    advisory('TMC-20602', 'guest-gpr-distribution', 0, GUEST + GPR + COPY,
             'Checkpoint words 4..11 load the eight integer registers on cpu_clk. Their '
             'values feed operand and address selection on that same clock. All paths stay timed.'),
    advisory('TMC-20602', 'guest-issue-distribution', 0, GUEST + ISSUE + COPY,
             'The valid, opcode, memory and repeat fields and ISSUE/EXECUTE state bits '
             'control instruction dispatch and retirement. Every consumer is on cpu_clk.'),
    advisory('TMC-20602', 'guest-datapath-placement', 0, GUEST + DATAPATH,
             'Retimed operand, write mask, adder and synthesized input mux registers in the CPU datapath. '
             'The fitter spreads their loads across the register file and execution units. '
             'The placement cells are internal to the CPU and remain timed on cpu_clk.'),
    advisory('TMC-20602', 'guest-x87-result-distribution', 0, GUEST + FP_RESULT,
             'The physical destination indices and final short-pipeline valid bit select '
             'the register file write and forward the result to dependent x87 operands. '
             'Both pipelines and every consumer run on cpu_clk and remain timed.'),
    *({'rule': 'CDC-50008', 'name': 'guest-fifo-' + pointer, 'count': 1, 'sdc': FIFO_SDC,
       'qualifier': ('Registered 14-bit Gray pointers advance by at most one entry per source '
                     'clock. Each bit crosses two destination flops. Flight and skew are bounded '
                     'to 7 ns, less than both clock periods. Stale pointers only reduce credits.'),
       'match': {0: re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|guest|fifo|' + pointer + '[*]'),
                 1: re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|guest|fifo|' + meta + '[*]'),
                 2: re.escape(src), 3: re.escape(dst), 4: '2'}}
      for pointer, meta, src, dst in (('wgray', 'wr_meta', CPU, pilot.MACHINE),
                                      ('rgray', 'rd_meta', pilot.MACHINE, CPU))),
    {'rule': 'TMC-20602', 'name': 'guest-run-distribution', 'count': 1,
     'qualifier': ('Placement advisory on the final CPU run synchronizer. Its synchronous reset '
                   'fans out across the processor. All CPU endpoints remain timed. Only the '
                   'first synchronizer D in each direction is asynchronous.'),
     'sdc': ('    guest_launch {guest|link|active} 1 {guest|link|active_sync[0]} {guest|link|active_sync[1]}',
             '    guest_running {guest|link|active_sync[1]} 1 {guest|link|return_sync[0]} {guest|link|return_sync[1]}'),
     'match': {0: E + re.escape('guest|link|active_sync[1]')}},
    {'rule': 'FLP-40006', 'name': 'guest-x87-adder-stage', 'count': 1, 'sdc': (),
     'qualifier': ('Area advisory for the first x87 arithmetic result stage. This register '
                   'aligns value and metadata with the scheduled result. Keep the shared latency.'),
     'match': {0: E + re.escape('guest|processor|fpu|arithmetic|fast|s1.meta.value')}},
    *(dict(b, sdc=tuple(line.replace('PC/XT', 'SST-1') for line in b['sdc']))
      for b in window.BASES if b['name'] in ('window-base', 'window-fault-record')),
    {'rule': 'CDC-50001', 'name': 'held-scanline-request', 'count': 9,
     'qualifier': ('The 9-bit request_y stays fixed until the response to the next toggle. '
                   'Two machine-clock synchronizer stages precede the line_y capture. '
                   'Net, data, skew and maximum delay are bounded below one cycle of either clock.'),
     'sdc': ('    row_request {replay|display|request} 1', '    row_complete {replay|display|ack} 1',
             'set_net_delay -max 10.000 -from $row_launch -to $row_latch',
             'set_data_delay 10.000 -from $row_launch -to $row_latch',
             'set_max_skew 10.000 -from $row_launch -to $row_latch',
             'set_max_delay 10.000 -from $row_launch -to $row_latch',
             'set_min_delay 0.000 -from $row_launch -to $row_latch'),
     'match': {0: nodes(DISPLAY + r'request_y\[\d+\]'), 1: nodes(DISPLAY + r'line_y\[\d+\]'),
               2: re.escape(PIXEL), 3: re.escape(pilot.MACHINE)}},
    # Quartus singles out the direction bit because the machine side also
    # uses it to qualify read completion. It is part of the held command.
    {'rule': 'CDC-50001', 'name': 'held-texture-direction', 'count': 1,
     'qualifier': ('payload[305] launches with tag. Only a mismatch between tag_sync[1] and ack '
                   'can load command[305] after two full 100 MHz cycles. The source cannot change '
                   'payload until both BL8 completions and the two-stage acknowledgement return.'),
     'sdc': ('    texture_request {sdram|tag} 1 {sdram|tag_sync[0]} {sdram|tag_sync[1]}',
             '    texture_reply {sdram|ack} 1 {sdram|ack_sync[0]} {sdram|ack_sync[1]}',
             '    texture_request {sdram|payload[*]} {sdram|command[*]} 306',
             '    set_net_delay -max 10.000 -from $launches -to $captures',
             '    set_data_delay 10.000 -from $launches -to $captures',
             '    set_min_delay 0.000 -from $launches -to $captures', *pilot.HELD_SDC),
     'match': {0: nodes(E + re.escape('sdram|payload[305]')),
               1: nodes(E + re.escape('sdram|command[305]')),
               2: re.escape(pilot.MACHINE), 3: re.escape(RAM), 4: 'Asynchronous transfer'}},
    *(dict(pilot.held_ce('held-feed-' + name, re.escape(source + '[*]'),
                         re.escape(sink + '[*]'), clocks, pilot.HELD_SDC + (line,)),
           qualifier='One outstanding access. The source holds the payload across the two-stage '
                     'toggle handshake. voodoo-clocks.sdc bounds net, data, skew and maximum delay to 10 ns.')
      for name, source, sink, clocks, line in (
          ('request', 'feed_request', 'feed_command', (pilot.SYS, pilot.MACHINE),
           '    feed_request {feed_request[*]} {feed_command[*]} 43'),
          ('reply', 'feed_reply', 'feed_result', (pilot.MACHINE, pilot.SYS),
           '    feed_reply {feed_reply[*]} {feed_result[*]} 33'))),
    # Same controller generated from Terasic's reference as the MiSTer
    # shell. Match only the IP constraint on these exact hard-block nodes.
    {'rule': 'TMC-20021', 'name': 'fpga-ddr-controller-min-delay-no-max', 'count': 1, 'sdc': (),
     'qualifier': ('The vendor LPDDR4 block sets its own minimum delay into hmc_core_reg. '
                   'The hard memory controller timing model checks setup.'),
     'match': {0: re.escape('-to [get_registers {fpga_ddr|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0*arch_0*hmc_core_reg}]'),
               1: re.escape('Min delay for this path exists but no max delay was set.'),
               2: re.escape('EMIF_Qsys_emif_ddr4a_0_emif_io96b_lpddr4_510_rplrc7y.sdc:334 (from IP)')}},
)


def select_bases(record):
    return BASES
