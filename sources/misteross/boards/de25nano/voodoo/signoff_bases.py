"""SST-1 uses the pilot's mailbox and display and the capture window from PC/XT."""
import re

from boards.de25nano.core_pilot import signoff_bases as pilot
from boards.de25nano.pcxt import signoff_bases as window
from boards.de25nano.scanout.machine_findings import E, PIXEL, nodes

TABLE = 'boards/de25nano/voodoo/signoff_bases.py'
SOURCES = {
    **pilot.SOURCES, **window.SOURCES,
    pilot.TABLE: 'bd7b2add95c6c7ce578830df9f63d9c026f69273d91e1c7742dd070ecad9befc',
    window.TABLE: '2540a9d0d4c868ef7df0372fe5bb212918ae0ae8423fe01a13a83c37ea3cbd24',
    'boards/de25nano/voodoo/fes_sst1_scanout.sv':
        '204e954065db14656bfb73477249cc0dbf2f9e453e02b93953a3324eedb0b199',
    'boards/de25nano/mister_shell/fpga_ddr.py':
        'ed9f212098d1731a6906f374e51987a0587de3e6ebb10e4c7ecc32d633e2b256',
}
TOGGLE_ASSIGNMENT = ()
DISPLAY = E + re.escape('replay|display|')
BASES = (
    *(b for b in pilot.BASES if b['name'] != 'held-status-snapshot'),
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
