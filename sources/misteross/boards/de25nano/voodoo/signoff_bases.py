"""SST-1 uses the pilot's mailbox and display and the capture window from PC/XT."""
import re

from boards.de25nano.core_pilot import signoff_bases as pilot
from boards.de25nano.pcxt import signoff_bases as window
from boards.de25nano.scanout.machine_findings import E, PIXEL, nodes

TABLE = 'boards/de25nano/voodoo/signoff_bases.py'
SOURCES = {
    **pilot.SOURCES, **window.SOURCES,
    'boards/de25nano/voodoo/fes_de25_voodoo.sv':
        'f2d50d1436fa260d28c31d18ce796dc35f1d810947215355197f58e9e2f69a3f',
    'boards/de25nano/voodoo/ia32/fes_ia32_fifo.sv':
        '4fe8c38016941344ccfbaaf015cbccebe3b03e3cbeab132a9cccd6e65193826e',
    'boards/de25nano/voodoo/ia32/fes_ia32_link.sv':
        '9439e9f69df8a39334f5c4b4e9fe5cf6af084e5cfd07acf846935a722fd87164',
    'cores/fes-common/rtl/i386/fes_x87_fast.sv':
        '898a6c6b5e4ee58574a7852567d353d97e7fd7ed3e7e8f02fd3542b29f8c9241',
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
    *(b for b in pilot.BASES if b['name'] != 'held-status-snapshot'),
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
