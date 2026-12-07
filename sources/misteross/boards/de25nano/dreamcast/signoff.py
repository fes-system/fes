"""Source-bound review of the additional managed Dreamcast signoff rows."""

import hashlib
import json
from pathlib import Path
import re
import shutil
import subprocess

from boards.de25nano.scanout import async_inputs as a, machine_findings, video_outputs

HERE = Path(__file__).resolve().parent
POLICY = 'de25-dreamcast-sidecar-signoff-v14'
RECIPE = 'boards/de25nano/dreamcast/managed.py'
GUEST = 'dreamcast_guest|'
CAL = GUEST + 'calibration|'
JTAG = GUEST + 'memory|loader_jtag|loader_jtag|'
STREAM = JTAG + 'jtag_phy_embedded_in_jtag_master|normal.jtag_dc_streaming|'
CONTROLLER = JTAG + 'rst_controller|alt_rst_sync_uq1|'
FIFO = STREAM + 'sink_crosser|alt_rst_req_sync_in_rst|'
SENSE = STREAM + 'jtag_streaming|clock_sense_reset_n_synchronizer|'
CPU = GUEST + 'fabric_pll|machine_pll_outclk0'
BUS = GUEST + 'fabric_pll|machine_pll_outclk1'
REF = 'fes_video_inst|video_clock|iopll_0_refclk'
SDM = 'auto_fab_0|alt_sld_fab_0|alt_sld_fab_0|configresetfabric|conf_reset_src|ag.sdm_gpo_out_user_reset~internal_ctrl_clock.reg'
JTAG_IP = 'dreamcast/ip/dreamcast_emif_b/dreamcast_emif_b_loader_jtag/'
JTAG_STREAM_IP = JTAG_IP + 'altera_jtag_dc_streaming_191/synth/'
JTAG_RESET_IP = JTAG_IP + 'altera_reset_controller_1925/synth/'
BANK = GUEST + 'memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0'
ARCH = BANK + '|emif_arch_top|arch_emif_0.arch0_1ch_per_io.arch_0|'
BANK_CAL = BANK + '|emif_arch_top|io0.calip_0|cal_0|cal_arch_0|'
BANK_SOURCE = ARCH + 'wrapper_fahmc_wide|gen_hmc_c2p_fa.fa_c2p_hmc~hmc_fa_reg'
BANK_TARGET = ARCH + 'wrapper_hmc_wide|gen_tennm_wide.hmc~hmc_core_reg'
BANK_SDC = 'EMIF_Qsys_emif_ddr4a_0_emif_io96b_lpddr4_510_rplrc7y.sdc'
SAMPLER = GUEST + 'console|machine|renderer.frame|raster|texture_raster.sampler|'
DIVIDE_LOAD = SAMPLER + 'full_load'
TRACE_ALIAS_REPORT = 'trace-alias-witness.tsv'
SOFT_RESET_REPORT = 'pvr-soft-reset-witness.tsv'
REPORTS = {'loads.tsv', 'paths.tsv', 'divider.tsv', 'gdrom-release-copy.tsv',
           'pvr-tension.tsv', 'pvr-mux-cones.tsv', 'pvr-c2-cones.tsv', 'bank-b-ready.tsv',
           'trace-snapshot-loads.tsv', 'trace-snapshot-timing.tsv', 'pvr-connection-cones.tsv', 'pvr-connection-timing.tsv',
           'pvr-capture-pins.tsv', TRACE_ALIAS_REPORT, SOFT_RESET_REPORT}
SDRAM_REPORT = 'sdram-paths.tsv'
CAL_META = GUEST + 'calibration_sync[0]'
CAL_READY = GUEST + 'calibration_sync[1]'
PVR_CONSOLE = GUEST + 'console|'
PVR_MACHINE = PVR_CONSOLE + 'machine|'
SOFT_RESET_DISPLAY = PVR_MACHINE + 'pvr_display|'
SOFT_RESET_LOGICAL = SOFT_RESET_DISPLAY + 'soft_reset[1]'
SOFT_RESET_ALIAS = SOFT_RESET_LOGICAL + '~C4_X99_Y22_N0_I0_dff'
SOFT_RESET_DATA = SOFT_RESET_DISPLAY + 'write_data[1]'
SOFT_RESET_REGION = PVR_MACHINE + 'renderer.frame|regions|state[1]'
SOFT_RESET_IRQ = PVR_MACHINE + 'root_bus|normal_status[2]'
SOFT_RESET_LOAD_DIGEST = '29835e9bed828609cd5e06097f9f20cae4a83ce2c0b3c6e575a198cf91d73f94'
# Rated for the existing synchronous display SOFTRESET word, the frame's
# ISP abort path and its render-event route to the root-bus status bit.
SOFT_RESET_SOURCES = {
    'dreamcast/fes_dreamcast_pvr_display.sv': '81e8315b375fa8212b91fc8c2c0452aad628ecb9f1dbcbb2ff9df5b585b9ab26',
    'dreamcast/fes_sh4_bram_system.sv': '5b5fb62043fd88d097e4c8148d0afc5faf7941fe8afc339e91d521b19f9a6ffe',
    'dreamcast/fes_holly_frame.sv': 'c43ce0e3a650490e5b9530576c42a7a567d8d597823d503c1f5eb19e5fa6329f',
    'dreamcast/fes_holly_region.sv': '353e47579e6ace957b9725941e10ca4388527366d09ee28508c00e52cf111a6e',
    'dreamcast/fes_holly_framebuffer.sv': 'fa5e1f42ef70e21cc917643310c1d74badb48e46fecded75acfa430a5da866f2',
    'dreamcast/fes_dreamcast_root_bus.sv': 'e775f372e7962a7a1dc5385ff6f001a1fc422b737cce9e00bb94c38b66b1ebc2',
    'dreamcast/fes_de25_dreamcast_system.sv': '3c86bff577f5b8bf5b0aefe3389643a1d509948170cdd19f0642b93229562f18',
}
TRACE_SCOPE = PVR_CONSOLE + 'gdrom|'
STARTED = TRACE_SCOPE + 'started'
STARTED_BITS = 'started-bits.tsv'
STARTED_PEERS = 'started-peers.tsv'
STARTED_REPORTS = {STARTED_BITS, STARTED_PEERS}
STARTED_DECODER = PVR_MACHINE + 'renderer.frame|decoder|state[3]'
# The diagnostic timestamp captures the cycle counter on frame_begin.
# The decoder idle signal qualifies that edge. Bind its source, capture and
# consumer RTL to the observed, exactly named fitted decoder enable path.
STARTED_SOURCES = {
    'dreamcast/fes_holly_frame.sv': 'c43ce0e3a650490e5b9530576c42a7a567d8d597823d503c1f5eb19e5fa6329f',
    'dreamcast/fes_holly_ta.sv': '12b278b7ce49e75d6eeccb8848b115db161e543cf85f8ac289baff9baebbee7d',
    'dreamcast/fes_sh4_bram_system.sv': '5b5fb62043fd88d097e4c8148d0afc5faf7941fe8afc339e91d521b19f9a6ffe',
    'dreamcast/fes_dreamcast_gdrom.sv': '152b84f98fa5ddbf813dbe03a46c87cfd4d383555d908fc580f05ea4b5ab29c6',
    'dreamcast/fes_dreamcast_pvr_config.sv': 'fcca19f5f0a3b20593b5f8e5a55f81f40acd019dd0c97493e7422091a57577ed',
}
TRACE_SNAPSHOT_BUSES = {
    TRACE_SCOPE + 'fb_sof1': ('fb_pending_sof', 25),
    TRACE_SCOPE + 'ta_region': ('ta_pending_region', 23),
    STARTED: ('retired_raster[1]', 32),
}
# These locations identify the actual D/enable branches in the reviewed
# fitted project. A matching name is insufficient to identify their data.
TRACE_SLOT_5 = PVR_MACHINE + 'pvr_config|write_slot[5]~C4_X76_Y21_N0_I28_dff'
TRACE_SLOT_0 = PVR_MACHINE + 'pvr_config|write_slot[0]~C4_X77_Y22_N0_I26_dff'
TRACE_SLOT_ORIGINS = {TRACE_SLOT_5: (5, PVR_MACHINE + 'addr[7]~DUPLICATE'),
                      TRACE_SLOT_0: (0, PVR_MACHINE + 'addr[2]~DUPLICATE')}
TRACE_IDLE_COPY = PVR_MACHINE + 'renderer.frame|decoder|state[2]~DUPLICATE'
TRACE_PENDING_COPY = PVR_MACHINE + 'renderer.frame|start_pending~DUPLICATE'
TRACE_ALIAS_PAIRS = {
    (TRACE_IDLE_COPY, STARTED + '[4]'): 'ena',
    (TRACE_IDLE_COPY, STARTED + '[14]'): 'ena',
    (TRACE_PENDING_COPY, STARTED + '[4]'): 'ena',
    (TRACE_SLOT_5, TRACE_SCOPE + 'fb_sof1[24]'): 'd',
    (TRACE_SLOT_0, TRACE_SCOPE + 'ta_region[20]'): 'ena',
    (TRACE_SLOT_0, TRACE_SCOPE + 'ta_region[0]'): 'ena',
}
# Complete fitted D/enable cones for these five captures, independently of
# the individual timed paths. These fingerprints include the other slot
# decode bits and the matching register's own write/clear branches.
TRACE_ALIAS_CAPTURE_PINS = {
    STARTED + '[4]': ('036651e01cc5e3aa488fd615ff812d71a3f88580cae41d173e943d2108cec062',
                      '8083d09551a7f58a731c3f01be45c8f8a1e90c4dc2e50f43daaae1284382b63c'),
    STARTED + '[14]': ('f3033c6772e346ffd2a76d44a5767e5b3b9e502440e0086ab953c528aec18333',
                       '8083d09551a7f58a731c3f01be45c8f8a1e90c4dc2e50f43daaae1284382b63c'),
    TRACE_SCOPE + 'fb_sof1[24]': ('93c226931d0a2f8f3d5ba268382a614dc315e7e908ef6c80b7e36dade589573d',
                                 'e8f981be10103dad9c5b4f39be18628910e71ea61f3af1333732539c2f8a8827'),
    TRACE_SCOPE + 'ta_region[20]': ('339e909a365405993c51710212b4a13751f938caca8710268e0dc0824b9a3c4f',
                                   'f785b1637f3fa73c26628c350ed79413ecc296298e15fa7784705885eaf13970'),
    TRACE_SCOPE + 'ta_region[0]': ('6fc2ba9963f9d8e6f1e8de79f701c8e3dc8464cb50b877107811c19f6cc71405',
                                  'f785b1637f3fa73c26628c350ed79413ecc296298e15fa7784705885eaf13970'),
}
TRACE_ALIAS_SOURCES = STARTED_SOURCES | {
    'dreamcast/fes_de25_dreamcast_system.sv': '3c86bff577f5b8bf5b0aefe3389643a1d509948170cdd19f0642b93229562f18',
}
TRACE_ADDRESS_WRITE = re.compile(re.escape(PVR_MACHINE) +
    r'pvr_config\|(?:write_slot\[[0-6]\]|write_data\[(?:[0-9]|[12]\d|3[01])\])'
    r'(?:~(?:DUPLICATE|DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X\d+_Y\d+_N\d+_I\d+_dff))?')
PVR_TENSION_NAME = re.compile(re.escape(PVR_MACHINE) +
    r'(?:pvr_bus\|(?:owner\.(?:PIO|DMA|IDLE)|pio_address\[\d+\])|'
    r'pvr_dma\|pvr_current\[\d+\]|c2dma\|(?:destination\[\d+\]|lmmode\[[01]\])|'
    r'pvr_mem_address\[\d+\]|renderer\.select_(?:port|direct|writer|texture|scene))'
    r'(?:~(?:DUPLICATE|(?:DUPLICATE_|\d+_)?'
    r'(?:BLOCK_INPUT_MUX_PASSTHROUGH|R\d+)_X\d+_Y\d+_N\d+_I\d+_dff))?')
# Physically fitted aliases of the same PVR address/owner registers, and
# the address registers feeding the writer and the grant-stage bank mux.
# These additional cases require local endpoints on both ends as well
# as the all-corner, bidirectional setup/hold evidence below.
PVR_LOCAL_ADVISORY = re.compile(re.escape(PVR_MACHINE) +
    r'(?:(?:pvr_bus\|pio_address\[(?:[2-9]|1\d|2[0-8])\]|'
    r'pvr_dma\|pvr_current\[(?:[0-9]|1\d|2[0-3])\]|'
    r'pvr_mem_address\[(?:[0-9]|1\d|2[0-8])\]|'
    r'renderer\.select_(?:port|direct|writer|texture|scene))'
    r'~(?:(?:DUPLICATE_)?C[48]|\d+xsyn_\d+_BLOCK_INPUT_MUX_PASSTHROUGH)'
    r'_X\d+_Y\d+_N\d+_I\d+_dff|'
    r'(?:renderer\.port_bank\[[0-4]\]|renderer\.framebuffer\|write_address\[(?:[0-9]|1\d|2[0-8])\])'
    r'(?:~(?:DUPLICATE|(?:DUPLICATE_|\d+_|\d+xsyn_\d+_)?'
    r'(?:BLOCK_INPUT_MUX_PASSTHROUGH|C[48]|R\d+)_X\d+_Y\d+_N\d+_I\d+_dff))?)')
# Hyper-Retiming can leave a shared PVR mux register named for the ALM
# passthrough it occupies rather than for the RTL signal that it carries.
# These names only nominate candidates. The fitted cone and the timed
# paths must identify the grant-to-region transfer independently.
PVR_MUX_ALIAS = re.compile(re.escape(PVR_CONSOLE) +
    r'(?:(?:machine\|i\d+|pvr_tables\|reduce_nor_\d+|vram\|word_address\[(?:[2-9]|1\d|2[0-4])\])'
    r'~(?:(?:\d+(?:xsyn_\d+)?|xsyn(?:_\d+)?|DUPLICATE)_)?(?:BLOCK_INPUT_MUX_PASSTHROUGH|C[48]|R\d+)|'
    r'machine\|pvr_mem_address\[(?:[0-9]|1\d|2[0-8])\]~\d+_C[48])_X\d+_Y\d+_N\d+_I\d+_dff')
PVR_MUX_REGION = PVR_MACHINE + 'renderer.frame|regions|'
# Quartus can retime the local DMA channel selector, pending frame command,
# and C2 layout mode into the same shared mux. These RTL sources are bound
# below. Retain the independent fitted renderer-grant and region-load cone
# proof, and require these peers to launch on the Holly bus clock.
PVR_MUX_DATA = re.compile(re.escape(PVR_MACHINE) +
    r'(?:(?:system_cpu\|dmac\|state\[[0-3]\]|pvr_bus\|owner\.(?:IDLE|PIO|DMA)|'
    r'system_cpu\|dmac\|channel\[0\]|renderer\.frame\|(?:decoder\|state\[[0-3]\]|start_pending))'
    r'(?:~DUPLICATE)?|'
    r'c2dma\|lmmode\[1\](?:~(?:DUPLICATE|BLOCK_INPUT_MUX_PASSTHROUGH_X\d+_Y\d+_N\d+_I\d+_dff))?|'
    r'renderer\.texture_write_word\[(?:[2-9]|1\d|2[0-4])\]'
    r'(?:~(?:DUPLICATE|(?:DUPLICATE_)?(?:BLOCK_INPUT_MUX_PASSTHROUGH|C[48]|R\d+)'
    r'_X\d+_Y\d+_N\d+_I\d+_dff))?)')
PVR_MUX_READBACK = re.compile(re.escape(PVR_MACHINE) + r'pvr_bus\|mem_rdata\[(?:[0-9]|[12]\d|3[01])\](?:~DUPLICATE)?')
PVR_MUX_REFILL_WORD = re.compile(re.escape(SAMPLER) +
    r'cache\|active_address\[(?:[5-9]|1\d|2[0-2])\]~R\d+_X\d+_Y\d+_N\d+_I\d+_dff')
PVR_MUX_C2_REQUEST = re.compile(re.escape(PVR_MACHINE) + r'c2dma\|state\.REQUEST(?:~LRTM(?:_\d+)?)?')
PVR_C2_START_DECODE = re.compile(re.escape(PVR_MACHINE) + r'system_cpu\|cpu\|mem_addr\[24\]')
# Select registered transfer paths, not a particular placement's retimer
# names. C2 DMA is one synchronous, source-bound instance. State, address
# and data copies still need the same fitted proof as the original registers.
PVR_TRANSFER = re.compile(re.escape(PVR_CONSOLE) +
    r'(?:machine\|(?:c2dma\|[^|]+|channel0_owner\.PVR_DEVICE|'
    r'wdata\[(?:[0-9]|[12]\d|3[01])\]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X\d+_Y\d+_N\d+_I\d+_dff|'
    r'pvr_mem_address\[(?:[0-9]|1\d|2[0-8])\]~\d+xsyn_\d+_(?:C[48]|R\d+)_X\d+_Y\d+_N\d+_I\d+_dff|'
    r'pvr_dma\|state\.TRANSFER(?:~DUPLICATE)?|pvr_bus\|(?:pending|pio_write)(?:~DUPLICATE)?|'
    r'renderer\.(?:framebuffer\|write_valid|snoop_armed)(?:~DUPLICATE)?)|'
    r'pvr_tables\|pending|vram\|(?:state\.DONE(?:~DUPLICATE)?|vram_owner))')
PVR_CPU_CAPTURE = re.compile(re.escape(PVR_MACHINE) +
    r'(?:c2dma\|state\.(?:IDLE|TRANSFER)(?:~DUPLICATE)?|'
    r'channel0_owner\.PVR_DEVICE|pvr_dma\|state\.TRANSFER(?:~DUPLICATE)?)')
PVR_CPU_ISSUE = re.compile(re.escape(PVR_MACHINE) +
    r'system_cpu\|cpu\|(?:mem_addr\[(?:[0-9]|[12]\d|3[01])\]|mem_wstrb\[[0-3]\])(?:~(?:DUPLICATE|LRTM))?')
PVR_CPU_SEND = PVR_MACHINE + 'system_cpu|cpu|bus_state.BUS_SEND'
PVR_SEND_CAPTURE = {PVR_MACHINE + name for name in ('c2dma|state.TRANSFER', 'pvr_dma|state.TRANSFER')}
PVR_BOOT_GUARD = re.compile(re.escape(PVR_MACHINE) +
    r'pvr_dma\|pvr_current\[12\]~DUPLICATE_C4_X\d+_Y\d+_N\d+_I\d+_dff')
PVR_GDROM_SNAPSHOT = re.compile(re.escape(PVR_CONSOLE) + r'gdrom\|c2_snapshot\[\d+\]')
PVR_VRAM_TRACE = re.compile(re.escape(PVR_CONSOLE) +
    r'gdrom\|aica_trace\|samples_rtl_0\|auto_generated\|altera_syncram_impl1\|ram_block2a\d+~reg0')
PVR_VRAM_ROW = re.compile(re.escape(PVR_CONSOLE) + r'vram\|row_group\[\d+\]')
PVR_SYNC_RESET_PEERS = {GUEST + name for name in ('controller_sync[1]', 'calibration_sync[1]', 'fabric_reset|sync_regs[1]')}
PVR_PIO_CAPTURES = {PVR_MACHINE + 'pvr_bus|' + name for name in ('pio_write', 'pending')}
PVR_C2_VRAM_ALIAS = re.compile(re.escape(PVR_CONSOLE) +
    r'vram\|(?:Select_\d+|i\d+)~\d+_(?:BLOCK_INPUT_MUX_PASSTHROUGH|C[48])_X\d+_Y\d+_N\d+_I\d+_dff')
PVR_C2_VRAM_RESULT = re.compile(re.escape(PVR_CONSOLE) +
    r'vram\|(?:rdata\[(?:[0-9]|[12]\d|3[01])\]|captured_address\[(?:[0-9]|1\d|2[0-4])\])(?:~\.comb)?')

# These *placed* endpoints nominate only the particular directed connection.
# Each also needs its fitted register witnesses and independent pair timing.
PVR_ROW_BIT = PVR_CONSOLE + 'vram|row_group[11]'
PVR_SNOOP_MUX = PVR_MACHINE + 'i2063~0_R6_X70_Y18_N0_I4_dff'
PVR_OWNER = PVR_CONSOLE + 'vram|vram_owner'
CHANNEL_OWNER = PVR_MACHINE + 'channel0_owner.PVR_DEVICE'
CHANNEL_OWNER_COPY = CHANNEL_OWNER + '~DUPLICATE'
PVR_READY_WORD = re.compile(re.escape(PVR_MUX_REGION + 'word_ptr[2]') +
                            r'(?:~BLOCK_INPUT_MUX_PASSTHROUGH_X\d+_Y\d+_N\d+_I\d+_dff)?')
FABRIC_RELEASE = GUEST + 'fabric_reset|sync_regs[1]'
PVR_TRANSFER_STATE = PVR_MACHINE + 'pvr_dma|state.TRANSFER'
AICA_PVR_VALID = TRACE_SCOPE + 'aica_trace|live_sample[112]'
PVR_CONNECTIONS = {
    (PVR_MACHINE + 'c2dma|destination[11]~BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y16_N0_I76_dff', PVR_ROW_BIT): '-from',
    (PVR_MACHINE + 'renderer.framebuffer|write_address[11]~BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y16_N0_I9_dff',
     PVR_ROW_BIT): '-from',
    (PVR_SNOOP_MUX, PVR_MACHINE + 'renderer.snoop_armed'): '-from',
    (FABRIC_RELEASE, PVR_OWNER): '-to',
    (PVR_TRANSFER_STATE, AICA_PVR_VALID): '-from',
}
PVR_CAPTURE_ADDRESS = PVR_CONSOLE + 'vram|captured_address[22]'
PVR_CAPTURE_TABLE = PVR_CONSOLE + 'pvr_tables|pending'
PVR_CAPTURE_AICA_MEMORY = (TRACE_SCOPE + 'aica_trace|samples_rtl_0|auto_generated|altera_syncram_impl1|'
                           'ram_block2a0~reg0')
PVR_CAPTURE_LMMODE = PVR_MACHINE + 'c2dma|lmmode[1]~BLOCK_INPUT_MUX_PASSTHROUGH_X79_Y16_N0_I40_dff'
PVR_CAPTURE_PORT_BANK = PVR_MACHINE + 'renderer.port_bank'
PVR_CAPTURE_ROUTES = {
    (PVR_CAPTURE_LMMODE, PVR_CAPTURE_ADDRESS): 'vram',
    (PVR_CAPTURE_PORT_BANK + '[0]~DUPLICATE', PVR_CAPTURE_ADDRESS): 'vram',
    (PVR_MACHINE + 'renderer.select_texture~DUPLICATE_C4_X79_Y16_N0_I33_dff', PVR_CAPTURE_ADDRESS): 'vram',
    (PVR_CAPTURE_PORT_BANK + '[2]', PVR_CAPTURE_TABLE): 'table',
    (PVR_MACHINE + 'renderer.select_port~C4_X80_Y16_N0_I6_dff', AICA_PVR_VALID): 'aica-trace',
    **{(f'{PVR_CAPTURE_PORT_BANK}[{i}]', PVR_CAPTURE_AICA_MEMORY): 'aica-trace' for i in range(1, 5)},
    (PVR_CPU_SEND, PVR_MACHINE + 'c2dma|state.IDLE~DUPLICATE'): 'cpu-issue',
    (PVR_CPU_SEND, CHANNEL_OWNER): 'cpu-issue',
}
PVR_CONNECTIONS.update({pair: '-to' if route == 'cpu-issue' else '-from'
                        for pair, route in PVR_CAPTURE_ROUTES.items()})

# Complete sets of input and output registers from the reviewed fitted
# connections. A fitter replica must keep the same lineage and consumers.
PVR_CAPTURE_CONES = {
    AICA_PVR_VALID:
        ('c7df968626bd9f668e34266e870f38b60b53ccad442d087dd2c91c799f1bcc08',
         'f8bd28887fe03bb78ba92c238d98288b2b72255fd31c18cdd3162c508df84d7a'),
    PVR_CAPTURE_AICA_MEMORY:
        ('11e55d6e3e31ec46a7c67811ff6e482337fa459f13519792ee44891bee390414',
         '72717cdb5cede2167e23f3fa24d5a4a431bf7464bd12afdbac1d1529783d9dc2'),
    PVR_CAPTURE_LMMODE:
        ('4edfd88eae4ac13c4c92ef57adb3a68a6342b369ebc11213fb2109bdab6fabc5',
         '61112d02c8f30f7253322889b1566f13f09e6af1fc9620de880c4c185be247a3'),
    PVR_MACHINE + 'c2dma|state.IDLE~DUPLICATE':
        ('77d330420408cf31e2260922b8c801eb34bd6bb5d5a3d2b8e36886eb7a7fb336',
         '66e546155b82aa624d20153d41966e5b7c6bb5a45ef65ec0911797e25f1201ed'),
    CHANNEL_OWNER:
        ('f1d4775a68e0fbbc66079e2ffdeb063b90aef9924499046b6aa6ceefcca2bef3',
         'bc5b0a5d06cb3276c59744090306eeb6b94b58c27476a390973534467c4f39cc'),
    PVR_MACHINE + 'renderer.port_bank[0]~DUPLICATE':
        ('dd57df93385ac077d211dea8c1b9024edd060984088f8cde82728fa1d541fdd7',
         '61112d02c8f30f7253322889b1566f13f09e6af1fc9620de880c4c185be247a3'),
    PVR_MACHINE + 'renderer.port_bank[1]':
        ('d348c7cef82c3bc2503056da0fd95cdfab0dd282f01afb12042f715678c4c9f2',
         '7a6f723b5bce02be5be3a5b56b0f57701c1ef3cb614ac04f7eaae72963ec7fe9'),
    PVR_MACHINE + 'renderer.port_bank[2]':
        ('bf882a0b36613a8108f7da5d58060482ce0037f0e74819ee8021799c41e81bd2',
         '7a6f723b5bce02be5be3a5b56b0f57701c1ef3cb614ac04f7eaae72963ec7fe9'),
    PVR_MACHINE + 'renderer.port_bank[3]':
        ('d1226ac9bf3f6280f6710cf4cbfe631c0ab1430e87cb9bde2d3c02ea3b100236',
         '7a6f723b5bce02be5be3a5b56b0f57701c1ef3cb614ac04f7eaae72963ec7fe9'),
    PVR_MACHINE + 'renderer.port_bank[4]':
        ('6f84ba9ee4214219274b6c7b97fc0a0309d31456ab3b4a0ef0f45311ff6568b9',
         '7a6f723b5bce02be5be3a5b56b0f57701c1ef3cb614ac04f7eaae72963ec7fe9'),
    PVR_MACHINE + 'renderer.select_port~C4_X80_Y16_N0_I6_dff':
        ('c82e61bb1189ac5e3a390d1f43d7b256754679c7e82d9dfdcb92aa4ed87673ce',
         '3604e4b03ab209afad6e1686b620665560998a1226df159275c9bea44fcffb16'),
    PVR_MACHINE + 'renderer.select_texture~DUPLICATE_C4_X79_Y16_N0_I33_dff':
        ('575d3a28b16a9a801e65f90c7ab37e510c13785464c1eba0b2aa5f855d72381c',
         '61112d02c8f30f7253322889b1566f13f09e6af1fc9620de880c4c185be247a3'),
    PVR_CPU_SEND:
        ('6bb5e0ac462d03be1e8e54e929e1113ffba93fc08e80c197c2eec59e49779e6b',
         'f6d04b9a30bb7ee604be14558dbe36e427707496d3c81064256d90a0ff4c6fe1'),
    PVR_CAPTURE_TABLE:
        ('3b15849b213a0221c97e750fee341c4a05b4473fa6b8c027457183d526531471',
         'ba2855cf53858ee993cdbeae0be0ce74bf4efd83290855a79a101b2e076d7268'),
    PVR_CAPTURE_ADDRESS:
        ('3fe739ed6f504dfac70425c39094ba90f423667e2dc3adb13c8d6917ebe9c616',
         '8d170fbfb5d11192f24173cc5083777e1f963f7cdb693e7aabfc4e30c8f6ca88'),
}

PVR_CAPTURE_SOURCES = {
    'dreamcast/fes_sh4_bram_system.sv': '5b5fb62043fd88d097e4c8148d0afc5faf7941fe8afc339e91d521b19f9a6ffe',
    'dreamcast/fes_de25_dreamcast_system.sv': '3c86bff577f5b8bf5b0aefe3389643a1d509948170cdd19f0642b93229562f18',
}
PVR_CAPTURE_ROUTE_SOURCES = {
    'vram': {
        'dreamcast/fes_dreamcast_c2dma.sv': 'dfb1dfc8dab93850d2901b2b92bf7d4c7d2d55324d903d425dbbfb616ce4ef55',
        'dreamcast/fes_dreamcast_vram_axi.sv': '8cb258257a2bd4e2116c63120c9ed34558aaa2b7871a800343fbb52fe9ae71a6',
    },
    'table': {
        'dreamcast/fes_dreamcast_pvr_tables.sv': '68ac8a01e5a125b50c8157d7983e9ddb315b027bdf19a29f2a15702eb02132db',
    },
    'aica-trace': {
        'dreamcast/fes_dreamcast_aica_trace.sv': '71edb7ef12265c19a1e17c0ac7980c737c0f829fe7842d1d5214c2732981fe2f',
        'dreamcast/fes_dreamcast_gdrom.sv': '152b84f98fa5ddbf813dbe03a46c87cfd4d383555d908fc580f05ea4b5ab29c6',
    },
    'cpu-issue': {
        'dreamcast/fes_sh4.sv': '4ddb5f418f070d425c0e5e5c7a056830075fad52a53d21427bc16eacd4198bc8',
        'dreamcast/fes_sh7091.sv': '6eec52e5f8ea54048588fb036262b2fba6544d1351a6d2878ef2346a289ef808',
        'dreamcast/fes_sh7091_dmac.sv': 'fbeeb0f10a752ff6e6766a7445a692ec7982c285d133a3fd25dc4d2bfe26c181',
        'dreamcast/fes_dreamcast_c2dma.sv': 'dfb1dfc8dab93850d2901b2b92bf7d4c7d2d55324d903d425dbbfb616ce4ef55',
        'dreamcast/fes_dreamcast_pvr_dma.sv': 'ac304f605127c7bb117b4c41b868df9226c5e25899dcff257c1219288ae2ab7f',
    },
}

TRACE_DECODER = PVR_MACHINE + 'renderer.frame|decoder|state[0]'
PVR_CONFIG = PVR_MACHINE + 'pvr_config|'
TRACE_WRITE_SLOT = PVR_CONFIG + 'write_slot[4]'
RENDER_PENDING_COPY = PVR_CONFIG + 'render_pending~DUPLICATE'
DECODER_SECOND_COPY = PVR_MACHINE + 'renderer.frame|decoder|state[1]~DUPLICATE'
TICKS_28_COPY = TRACE_SCOPE + 'ticks[28]~DUPLICATE'
CONTROLLER_META = GUEST + 'controller_sync[0]'
CONTROLLER_READY = GUEST + 'controller_sync[1]'
CONTROLLER_COPY = CONTROLLER_READY + '~DUPLICATE'
EMIF_LOCK = ARCH + 'lock_sync_inst|'
EMIF_META, EMIF_READY = EMIF_LOCK + 'dreg[0]', EMIF_LOCK + 'dreg[1]'
EMIF_LOCK_INPUT = EMIF_LOCK + 'din_s1'
HOLLY_CLOCK_NODE = GUEST + 'fabric_pll|machine_pll|tennm_ph2_iopll~c1cntr_reg'
EMIF_READY_IP = 'dreamcast/ip/EMIF_Qsys/EMIF_Qsys_emif_ddr4a_0/emif_io96b_lpddr4_510/synth/'
EMIF_READY_SOURCES = {
    EMIF_READY_IP + 'io96b_0/io0_EMIF_Qsys_emif_ddr4a_0_emif_io96b_lpddr4_510_rplrc7y_io96b_top.sv':
        'c825d70bb8263a15802504eb6e17bbbbd999bb7688b288c578dbfeb8646ee1d0',
    EMIF_READY_IP + 'altera_std_synchronizer_nocut.v':
        '2426021d9930d3180478a304b76ec825efcc9c1984140dc5cf85e48e7164a9dd',
}
# These sources implement the PVR word decode, frame-begin event and GD-ROM
# captures in the single-controller-register fit. Both project copies must
# carry the reviewed bytes when that topology is used.
TRACE_WRITE_SOURCES = {
    'dreamcast/fes_dreamcast_pvr_config.sv': 'fcca19f5f0a3b20593b5f8e5a55f81f40acd019dd0c97493e7422091a57577ed',
    'dreamcast/fes_holly_frame.sv': '22d669267f8a10ce7d6b3742d2f98595639dadae2ba6767b762ef424b6610a29',
    'dreamcast/fes_sh4_bram_system.sv': 'a81baa92dd2b5981efa20569cf433518c9f8475433de293f0e0df27b0d975242',
    'dreamcast/fes_dreamcast_gdrom.sv': '152b84f98fa5ddbf813dbe03a46c87cfd4d383555d908fc580f05ea4b5ab29c6',
}
REPLICATED_TRACE_SOURCES = {
    'dreamcast/fes_holly_ta.sv': '12b278b7ce49e75d6eeccb8848b115db161e543cf85f8ac289baff9baebbee7d',
}
AICA_VALID_SOURCES = {
    'dreamcast/fes_de25_dreamcast_system.sv': '55c4b0adec8d2ee529809258412478f21d8ce4645910d614c6eca52c1ec340bd',
    'dreamcast/fes_sh4_bram_system.sv': TRACE_WRITE_SOURCES['dreamcast/fes_sh4_bram_system.sv'],
    'dreamcast/fes_dreamcast_pvr_dma.sv': 'ac304f605127c7bb117b4c41b868df9226c5e25899dcff257c1219288ae2ab7f',
    'dreamcast/fes_dreamcast_aica_trace.sv': '71edb7ef12265c19a1e17c0ac7980c737c0f829fe7842d1d5214c2732981fe2f',
}
REPLICATED_TRACE_CONNECTIONS = {
    (CAL_READY, TRACE_SCOPE + 'fb_sof1[15]'), (CAL_READY, TRACE_SCOPE + 'ta_region[18]'),
    (CONTROLLER_READY, TRACE_SCOPE + 'fb_sof1[15]'),
    (DECODER_SECOND_COPY, TRACE_SCOPE + 'started[26]'), (TICKS_28_COPY, TRACE_SCOPE + 'started[28]'),
}
# Reviewed complete register-to-register input cones, including the routed
# aliases of write-slot decode and frame-begin. Match the complete fitted
# enable and data inputs before accepting an alternate worst peer.
CAPTURE_INPUT_SHA256 = {
    TRACE_SCOPE + 'fb_sof1[15]': 'f07402de6c30899576081888676bb8d68246ff9469d221d288976a5b6ea9e036',
    TRACE_SCOPE + 'ta_region[18]': '099ab672d819753ddddfa781414bc319b946e798b0a3dc053787744053e66abb',
    TRACE_SCOPE + 'started[26]': '9fdf482112c0a94177f2c3741b8b9634b8e947e15c700aa89f76e7c0efcf55fc',
    TRACE_SCOPE + 'started[28]': 'adef9de524abfa308d2b96c33b63995bd32001a0b679872dfdeb6c384c6c3e24',
    AICA_PVR_VALID: 'd9ba3d30e6c61823405b46041c322342adfb89da658743c6c14598737711306f',
    RENDER_PENDING_COPY: '2cdbb649da6b41105dbcf1065241bfc38f1143f7e2415f88dcdfdb711bd28d01',
    DECODER_SECOND_COPY: '130efe71656bebabc6f0cefd3439c71396db64db8d231ebfe4dee536eb3acecf',
    TICKS_28_COPY: '3e19941502f297f5486a66c8f1a7256263a1722cced59de6130c8c9cffde7a18',
}
TRACE_CONNECTIONS = {
    (TRACE_DECODER, TRACE_SCOPE + 'started[25]'), (TRACE_DECODER, TRACE_SCOPE + 'started[26]'),
    (CAL_READY, TRACE_SCOPE + 'fb_sof1[22]'), (CONTROLLER_COPY, TRACE_SCOPE + 'fb_sof1[8]'),
    (CAL_READY, TRACE_SCOPE + 'ta_region[0]'), (CAL_READY, TRACE_SCOPE + 'ta_region[16]'),
    (TRACE_WRITE_SLOT, TRACE_SCOPE + 'started[0]'), (TRACE_WRITE_SLOT, TRACE_SCOPE + 'started[28]'),
    (TRACE_WRITE_SLOT, TRACE_SCOPE + 'started[29]'), (CONTROLLER_READY, TRACE_SCOPE + 'fb_sof1[0]'),
    (CONTROLLER_READY, TRACE_SCOPE + 'ta_region[0]'), (CONTROLLER_READY, TRACE_SCOPE + 'ta_region[18]'),
} | REPLICATED_TRACE_CONNECTIONS
# Extra same-clock timing is conditional on the corresponding guard actually
# being a reported peer. The asynchronous EMIF reset retains its separately
# checked recovery/removal paths.
CONTROLLER_STAGES = ((EMIF_META, EMIF_READY), (EMIF_READY, CONTROLLER_META),
                     (FABRIC_RELEASE, CONTROLLER_META), (CONTROLLER_META, CONTROLLER_READY))
TRACE_WRITE_STAGES = ((EMIF_LOCK_INPUT, EMIF_META), *CONTROLLER_STAGES, (CAL_META, CAL_READY))
GUARD_STAGES = {
    CAL_READY: ((CAL_META, CAL_READY),),
    CONTROLLER_COPY: (*CONTROLLER_STAGES, (CONTROLLER_META, CONTROLLER_COPY)),
    CONTROLLER_READY: TRACE_WRITE_STAGES,
    TRACE_WRITE_SLOT: TRACE_WRITE_STAGES,
}


def trace_stages(source, sink):
    if (source, sink) in REPLICATED_TRACE_CONNECTIONS:
        return (*TRACE_WRITE_STAGES, (RENDER_PENDING_COPY, sink))
    return GUARD_STAGES.get(source, ())

# The generated system returns the existing VRAM beat to Holly and wires
# the bridge's registered physical write snoop on the same clock.
# The bridge reset controller, local clock-sense reset, and the clock
# crosser's reset-request handshake are generated by the same pinned IP.
# The calibration sequencer uses only the Bank B configuration bus.
# The registered full_load initializes the divider and captures its sign on a clock edge.
# VQ can select that same divider. Its mip/address/cache logic does not add
# asynchronous loads or change the full_load register's consumers.
SOURCES = {
    'dreamcast/clocks.sdc': 'a5683509e1f198a93f666a22e00365df8f312d29b5f597b929bda92aab1b60f4',
    'dreamcast/de25nano_dreamcast.sv': '80584fa03e794da7f43e40cb23b9dbd39577f6829f84016f55e4c3556fb1926d',
    'dreamcast/fes_de25_dreamcast_system.sv': '081499326fd07505dd05e7fe20fe161076a908c21c410e23792aedca71203a89',
    'dreamcast/axil_driver_calibration.sv': 'e859792d2200835ee81b01d05637f0d03eb7a1f8583b183d96cbe58bd22ffa0c',
    'dreamcast/fes_holly_texture.sv': 'e8c07344c0a0feee0e67394557485632c671bfdccc923f7d0fb79a115fe0c245',
    'dreamcast/fes_holly_texture_cache.sv': '120ca656828e435c848b1e6d2be77f7748cd0138dbdc70cc95193aeb91e83346',
    'dreamcast/dreamcast_emif_b/synth/dreamcast_emif_b.v': '0e3f9fb4535abe6aa2698e07014f08c149c53f089037dc4774f1e4de490b8c41',
    JTAG_IP + 'synth/dreamcast_emif_b_loader_jtag.v': 'b90ba15ff9b9bbfd6800cde92a5a28a73d22875c2eba325d9c2c07a05016a232',
    JTAG_STREAM_IP + 'altera_jtag_streaming.v': 'd7c7e9dbccda46eb184c2570748ef0096a3645defeabc72ba048a1f8ce2799dc',
    JTAG_STREAM_IP + 'altera_jtag_dc_streaming.v': 'a5b2a3a4b82d7189c14d64b4676afc50f36a31e7a1c3918eda54dd18d42e5dad',
    JTAG_STREAM_IP + 'altera_avalon_st_clock_crosser.v': 'd304c0b0f7b3df7ed62ac040ede4500782edd0a4298751edac55c1e4d5bfb576',
    JTAG_STREAM_IP + 'altera_avalon_st_jtag_interface.v': '0f1c80eb575b191831fc607796e0e0ee3d0f91e010367ecfd1d61e70b3c8adf9',
    JTAG_STREAM_IP + 'altera_avalon_st_jtag_interface.sdc': 'cac36d552c963acf54fa79b8cf14c211e99d449f45f5e87b095bb4ba1fa91e40',
    JTAG_STREAM_IP + 'altera_reset_synchronizer.v': 'fb9064f342f7216aa6a26d2449af296541dc7b7ddc7fc535c386a5ac380c2f67',
    JTAG_RESET_IP + 'altera_reset_controller.v': '53f3798a85e6d6982e95c307906718f7bc2e190b6b68b116931e87d29c6ee276',
    JTAG_RESET_IP + 'altera_reset_controller.sdc': '5ee450b6da0e63a0f1f805401370c13de7fefa7122bf066c940f30fbbbfe8166',
    JTAG_RESET_IP + 'altera_reset_synchronizer.v': '00ab6af552953e87cb43cd5205a997f1657eef7bf252e3064ece684874197c6a',
    'dreamcast/ip/EMIF_Qsys/EMIF_Qsys_emif_ddr4a_0/emif_io96b_lpddr4_510/synth/' + BANK_SDC:
        '43611a9c8df379bcc12a1e74c06d3f12d0422fdbe88a2bef7617a3fb08602af9',
}
GDROM_WRAPPERS = {
    'dreamcast/de25nano_dreamcast.sv': 'ce59b6882316e3c6972402bc139e574eaea6377f54abc5457bca39d6cbe3e007',
    # The boot and framebuffer traces and 239-line enable stay on the existing Holly clock.
    # The reviewed resets, clock crossings and G2/AICA wiring are unchanged.
    'dreamcast/fes_de25_dreamcast_system.sv': 'c5e411ce491c3a6d6beed1a6e017cde312af0dd1ecee217379e0dce428708a8d',
}

NATIVE_AICA_WRAPPERS = {
    # AICA, its wave port and the diagnostic probes stay on the Holly clock.
    'dreamcast/fes_de25_dreamcast_system.sv': 'b88064916cd1bcad316db456edfe38d83e5d8895d8c67e13a9476b1237c44ac9',
}
NATIVE_AICA_SOURCES = ('fes_aica_boot.sv', 'fes_aica_boot_io.sv', 'fes_aica_arm_boot.sv', 'fes_aica_mixer.sv')
SDRAM_WRAPPERS = {
    'dreamcast/de25nano_dreamcast.sv': 'b70b5aaea8e05784f4aa6011693adaee542e096dd7ad7f222ebc6af888276ab8',
    'dreamcast/fes_de25_dreamcast_system.sv': 'a1909f72b7a26360837692b2cd23c26b6ae90c6a37b5d138857bea1b97c2d485',
}
SDRAM_RESET = GUEST + 'wave_reset|sync_regs[0]'
SDRAM_BRIDGE = GUEST + 'console|wave_memory|'
SDRAM_PLL = GUEST + 'fabric_pll|machine_pll|tennm_ph2_iopll~pll_ctrl_reg'

LIVE_VIDEO_WRAPPERS = {
    'dreamcast/de25nano_dreamcast.sv': 'fb4c773e32ffefd72c53bc1b05783d59ad0f0d190ac2e335a641573ba053001a',
}

# WIP puts firmware open/readback and guest HOLD/RUN on the existing Holly
# clock, behind the same Avalon bridge. Its separate wrapper retains the
# diagnostic JTAG path until the runtime claims the firmware loader.
# The native-AICA wrappers connect only unused PCM outputs. The dry mixer
# remains disabled in these compiled profiles.
WIP_WRAPPERS = {
    'dreamcast/fes_de25_dreamcast_system.sv': '2e25360cfd90d8e4a40a46a91f56f26614b10388563a9cc881fd1c2ba765e861',
}
WIP_AICA_WRAPPERS = {
    False: {'dreamcast/fes_de25_dreamcast_system.sv':
            '7d414784d4cbb973088505378fc7660af89897080bd715f01768ee17e3309170'},
    True: {'dreamcast/fes_de25_dreamcast_system.sv':
           '3c86bff577f5b8bf5b0aefe3389643a1d509948170cdd19f0642b93229562f18'},
}

ROWS = (
    (BUS, '4', {GUEST + 'fabric_reset|sync_regs[0]', CONTROLLER + 'altera_reset_synchronizer_int_chain[1]',
                FIFO + 'altera_reset_synchronizer_int_chain[1]', SENSE + 'din_s1'},
     {GUEST + 'fabric_pll|machine_pll|tennm_ph2_iopll~pll_ctrl_reg', SDM,
      GUEST + 'fabric_reset|sync_regs[1]', STREAM + 'synchronizer|dreg[1]',
      STREAM + 'jtag_streaming|clock_sense_reset_n'}),
    (REF, '2', {GUEST + 'calibration_reset|sync_regs[0]', 'fes_video_inst|config_reset|sync_regs[0]'},
     {'fes_video_inst|video_clock|iopll_0|tennm_ph2_iopll~pll_ctrl_reg', SDM,
      'fes_top_reset_inst|sync_regs[1]'}),
)

# Each release's consumers must stay in their original block. The local
# fabric release also feeds synchronous enables and the EMIF lock synchronizer.
RELEASES = {
    'fabric': (GUEST + 'fabric_reset|sync_regs[1]', GUEST, BUS),
    'calibration': (GUEST + 'calibration_reset|sync_regs[1]', (CAL, BANK_CAL), REF),
    'hdmi_config': ('fes_video_inst|config_reset|sync_regs[1]', 'fes_video_inst|', REF),
    'jtag_controller': (CONTROLLER + 'altera_reset_synchronizer_int_chain_out', JTAG, BUS),
    'jtag_fifo': (FIFO + 'altera_reset_synchronizer_int_chain_out', STREAM + 'sink_crosser|', BUS),
    'jtag_clock': (SENSE + 'dreg[6]', STREAM + 'jtag_streaming|', BUS),
}
GDROM_FABRIC = 'soc_inst|subsys_periph|'
GDROM_CDC = GDROM_FABRIC + 'fes_gdrom_cdc|fes_gdrom_cdc|'
GDROM_RELEASE_PIPE = GDROM_FABRIC + 'gdrom_holly_reset_sync|release_pipe'
GDROM_LOCAL_RELEASE = {f'{GDROM_RELEASE_PIPE}[{stage}]' for stage in range(5)}
GDROM_RELEASE_COPY = GDROM_RELEASE_PIPE + '[4]~DUPLICATE'
GDROM_REMOTE_SAMPLE = GDROM_FABRIC + 'gdrom_periph_reset_sync|release_pipe[0]'
JTAG_SYNC_INPUTS = {STREAM + path for path in (
    'jtag_streaming|reset_to_sample_synchronizer|din_s1',
    'sink_crosser|alt_rst_req_sync_out_rst|altera_reset_synchronizer_int_chain[0]',
    'sink_crosser|alt_rst_req_sync_out_rst|altera_reset_synchronizer_int_chain[1]',
    'sink_crosser|alt_rst_req_sync_out_rst|altera_reset_synchronizer_int_chain_out',
    'source_crosser|crosser|synchronizer|din_s1',
    'synchronizer|din_s1', 'synchronizer|dreg[0]', 'synchronizer|dreg[1]',
)}


def require(condition, message):
    a.require(condition, 'Dreamcast sidecar: ' + message)


def reset_rows(drc, aica_sdram=False):
    _, rows = machine_findings.table(drc, 'RDC-50003')
    admitted = []
    for clock, count, heads, sources in ROWS:
        if aica_sdram and clock == REF:
            count, heads, sources = '3', heads | {SDRAM_RESET}, sources | {SDRAM_PLL}
        matches = [row for row in rows if row[:2] == [clock, count] and not row[4] and
                   sorted(row[2].split()) == sorted(heads) and sorted(row[3].split()) == sorted(sources)]
        require(len(matches) == 1, 'reset domains, heads or sources changed')
        admitted.append(matches[0])
    return admitted


def report_rows(reports, name, width):
    rows = [line.split('\t') for line in (reports / name).read_text().splitlines()]
    require(rows and all(len(row) == width for row in rows), 'invalid ' + name)
    return rows


def review_gdrom_release_copy(reports, present):
    report = 'gdrom-release-copy.tsv'
    if not present:
        require(not (reports / report).read_text(), 'unexpected GD-ROM reset copy topology')
        return
    endpoints = {GDROM_RELEASE_PIPE + '[4]', GDROM_RELEASE_COPY}
    inputs = {GDROM_RELEASE_PIPE + '[3]', RELEASES['fabric'][0],
              GUEST + 'fabric_pll|machine_pll|tennm_ph2_iopll~c1cntr_reg'}
    fanin = {name: set() for name in endpoints}
    fanout = {name: set() for name in endpoints}
    for endpoint, direction, node in report_rows(reports, report, 3):
        require(endpoint in endpoints and direction in ('from', 'to'), 'unexpected GD-ROM reset copy row')
        (fanin if direction == 'from' else fanout)[endpoint].add(node)
    require(all(nodes == inputs for nodes in fanin.values()) and
            all(nodes and all(node.startswith((GDROM_CDC + 'cmd_fifo|', GDROM_CDC + 'rsp_fifo|'))
                              for node in nodes) for nodes in fanout.values()),
            'GD-ROM reset copy has different sources or non-FIFO loads')


def review_reports(reports, gdrom=False):
    loads = {name: set() for name in RELEASES}
    for name, source, target in report_rows(reports, 'loads.tsv', 3):
        gdrom_load = (gdrom and name == 'fabric' and
                      (target.startswith(GDROM_CDC) or target in GDROM_LOCAL_RELEASE or
                       target in (GDROM_REMOTE_SAMPLE, GDROM_RELEASE_COPY)))
        require(name in RELEASES and source == RELEASES[name][0] and
                (target.startswith(RELEASES[name][1]) or gdrom_load) and
                target not in loads[name], 'new or duplicate reset load ' + target)
        loads[name].add(target)
    require(all(loads.values()), 'empty reset fanout')
    gdrom_copy_present = GDROM_RELEASE_COPY in loads['fabric']
    review_gdrom_release_copy(reports, gdrom_copy_present)

    endpoints = {name: set() for name in (*RELEASES, 'bank_b')}
    seen, minimum = set(), {}
    for model, name, kind, source, target, slack, launch, latch in report_rows(reports, 'paths.tsv', 8):
        key = model, name, kind, target
        require(model in video_outputs.MODELS and key not in seen, 'unexpected or duplicate timing path')
        if name == 'bank_b':
            require(kind in ('setup', 'hold') and (source, target) == (BANK_SOURCE, BANK_TARGET) and
                    launch == latch == BUS, 'unexpected Bank B hard-IP path')
        else:
            require(name in RELEASES and kind in ('recovery', 'removal') and source == RELEASES[name][0] and
                    launch == RELEASES[name][2] and target in loads[name] and
                    (latch == launch or (name == 'hdmi_config' and latch == 'adv7513_config' and
                                         target.startswith('fes_video_inst|hdmi_config|'))), 'unexpected reset timing path')
        seen.add(key)
        endpoints[name].add(target)
        value = a.number(slack, name + ' ' + kind)
        minimum[name, kind] = min(minimum.get((name, kind), value), value)
    expected = {(model, name, kind, target) for model in video_outputs.MODELS
                for name, targets in endpoints.items() for target in targets
                for kind in (('setup', 'hold') if name == 'bank_b' else ('recovery', 'removal'))}
    require(all(endpoints.values()) and seen == expected, 'incomplete per-corner reset or Bank B timing')
    fabric = endpoints['fabric']
    emif = {ARCH + 'lock_sync_inst|' + name for name in ('din_s1', 'dreg[0]', 'dreg[1]')}
    if gdrom:
        gdrom_local_release = GDROM_LOCAL_RELEASE | ({GDROM_RELEASE_COPY} if gdrom_copy_present else set())
        fifo_endpoints = {target for target in fabric if target.startswith(GDROM_CDC)}
        require(GDROM_REMOTE_SAMPLE in loads['fabric'] and gdrom_local_release <= fabric and
                all(any(target.startswith(GDROM_CDC + fifo + '|') for target in fifo_endpoints)
                    for fifo in ('cmd_fifo', 'rsp_fifo')),
                'missing GD-ROM reset ingress or same-clock FIFO recovery and removal')
        fabric = fabric - fifo_endpoints - gdrom_local_release
    require(endpoints['calibration'] == loads['calibration'] and endpoints['jtag_fifo'] == loads['jtag_fifo'] and
            endpoints['jtag_clock'] == loads['jtag_clock'] and
            loads['jtag_controller'] - endpoints['jtag_controller'] == JTAG_SYNC_INPUTS and
            fabric == emif,
            'incomplete local asynchronous-reset coverage')
    divider = report_rows(reports, 'divider.tsv', 2)
    require(len({target for _, target in divider}) == len(divider) and
            all(source == DIVIDE_LOAD and target.startswith(SAMPLER) for source, target in divider),
            'divider stage has duplicate or nonlocal loads')
    loads['divider'] = {target for _, target in divider}
    return loads, {name: {k: str(v) for (owner, k), v in sorted(minimum.items()) if owner == name}
                   for name in endpoints}


def unwaived_violations(drc, rule):
    summary = re.findall(r'^; ' + rule + r' - [^;]+;\s+\w+\s*;\s*(\d+)\s*;\s*(\d+)\s*;', drc, re.M)
    require(len(summary) == 1 and summary[0][1] == '0', 'missing or waived rule ' + rule)
    return int(summary[0][0])


def pvr_tension_endpoints(drc):
    if not unwaived_violations(drc, 'TMC-20602'):
        return []
    _, rows = machine_findings.table(drc, 'TMC-20602')
    return sorted({row[0] for row in rows
                   if row[0] in (CHANNEL_OWNER_COPY, SOFT_RESET_ALIAS)
                   or PVR_TENSION_NAME.fullmatch(row[0]) or PVR_LOCAL_ADVISORY.fullmatch(row[0])
                   or PVR_TRANSFER.fullmatch(row[0]) or PVR_MUX_ALIAS.fullmatch(row[0])})


def trace_snapshot_rows(drc):
    count = unwaived_violations(drc, 'FLP-40006')
    if not count:
        return []
    columns, rows = machine_findings.table(drc, 'FLP-40006')
    require(columns == ['Bus Name', 'Recommended Pipelining Stage Adjustment',
                        'Minimum Average Slack of One Bit Across Bus', 'Bus Width', 'Waived'] and
            len(rows) == count and all(len(row) == len(columns) for row in rows) and
            len({row[0] for row in rows}) == count, 'changed render trace snapshot bus finding inventory')
    require(all(bus in TRACE_SNAPSHOT_BUSES and stages == '-1' and
                (width == str(TRACE_SNAPSHOT_BUSES[bus][1]) or (bus, width) == (STARTED, '31')) and
                not waived and a.number(slack, 'render trace snapshot advisory') >= 0
                for bus, stages, slack, width, waived in rows), 'unexpected recoverable pipeline advisory')
    return rows


def needs_started_bits(rows):
    return any(row[0] == STARTED and row[3] == '31' for row in rows)


def verify_started_bits(reports):
    # FLP-40006 counts potential register removals, not the physical bus
    # width. Prove the exact counter lineage and each of the 32 data paths.
    counters = {f'{TRACE_SCOPE}ticks[{i}]' for i in range(32)}
    stages = {f'{STARTED}[{i}]' for i in range(32)}
    lineage = {}
    data_inputs = {}
    decoder_fanin = set()
    for role, original, peer in report_rows(reports, STARTED_PEERS, 3):
        if role == 'decoder':
            require(original in stages and peer == STARTED_DECODER and original not in decoder_fanin,
                    'unexpected or repeated timestamp decoder fan-in')
            decoder_fanin.add(original)
            continue
        require(original in counters and peer in (original, original + '~DUPLICATE'),
                'unexpected timestamp counter register')
        if role == 'data':
            require(original not in data_inputs, 'ambiguous timestamp counter source')
            data_inputs[original] = peer
        else:
            members = lineage.setdefault((original, role), set())
            require(role in ('original', 'family') and peer not in members, 'invalid timestamp lineage')
            members.add(peer)
    require(data_inputs.keys() == counters, 'incomplete timestamp data-source inventory')
    for name, physical in data_inputs.items():
        family = lineage.get((name, 'family'), set())
        require(lineage.get((name, 'original')) == {name} and {name, physical} <= family,
                'missing timestamp duplication provenance')

    pending = {(model, str(i), role, kind) for model in video_outputs.MODELS for i in range(32)
               for role in ('data-in', 'data-out', 'worst-in', 'worst-out') for kind in ('setup', 'hold')}
    bit_paths = {}
    for model, bit, role, kind, source, sink, pin, slack, launch, latch in report_rows(reports, STARTED_BITS, 10):
        key = model, bit, role, kind
        require(key in pending and launch == latch == BUS, 'duplicate, unexpected or wrongly clocked timestamp bit path')
        pending.remove(key)
        stage = f'{STARTED}[{bit}]'
        counter = data_inputs[f'{TRACE_SCOPE}ticks[{bit}]']
        retired = f'{TRACE_SCOPE}retired_raster[1][{bit}]'
        data_in = (source, sink, pin) == (counter, stage, 'd')
        control_in = (source, sink, pin) == (PVR_MACHINE + 'pvr_config|write_slot[6]', stage, 'ena')
        decoder_in = (source, sink, pin) == (STARTED_DECODER, stage, 'ena') and stage in decoder_fanin
        if role == 'worst-in':
            expected = data_in or control_in or decoder_in
        elif role == 'data-in':
            expected = data_in
        else:
            expected = (source, sink, pin) == (stage, retired, '-')
        require(expected, 'unexpected timestamp bit endpoints or pin')
        value = a.number(slack, 'timestamp bit ' + kind)
        require(value >= 0, 'negative timestamp bit slack')
        bit_paths.setdefault((model, bit, kind), {})[role] = (value, source, sink, pin)
    require(not pending, 'incomplete individual timestamp bit timing')

    worst_paths = {}
    for (model, _, kind), roles in bit_paths.items():
        require(roles['worst-out'] == roles['data-out'], 'retired timestamp differs from its only timed load')
        worst, data = roles['worst-in'], roles['data-in']
        require(worst[0] <= data[0] and (worst[1:] != data[1:] or worst == data),
                'timestamp worst input disagrees with its directed data path')
        for direction, role in (('-to', 'worst-in'), ('-from', 'worst-out')):
            value, source, sink, _ = roles[role]
            worst_paths.setdefault((model, direction, kind), []).append((value, source, sink))
    # Tie endpoints can vary between a whole-bus analysis and per-bit ATP.
    # A whole-bus path still has to attain the independently measured minimum.
    bus_worst = set()
    for (model, direction, kind), paths in worst_paths.items():
        minimum = min(value for value, _, _ in paths)
        bus_worst.update((model, direction, kind, source, sink, value)
                         for value, source, sink in paths if value == minimum)
    return bus_worst


def trace_snapshot_input(bus, source, sink):
    if bus == TRACE_SCOPE + 'started':
        return (source == sink.replace(TRACE_SCOPE + 'started', TRACE_SCOPE + 'ticks', 1) or
                source == PVR_MACHINE + 'pvr_config|write_slot[6]')
    return source == RELEASES['fabric'][0] or TRACE_ADDRESS_WRITE.fullmatch(source) is not None


def verify_trace_aliases(reports):
    observed = {(row[4], row[5]) for row in report_rows(reports, 'trace-snapshot-timing.tsv', 9)
                if row[2] == '-to' and (row[4], row[5]) in TRACE_ALIAS_PAIRS}
    sources = {source for source, _ in observed}
    sinks = {sink for _, sink in observed}
    duplicates = {source: source.removesuffix('~DUPLICATE') for source in sources
                  if source in (TRACE_IDLE_COPY, TRACE_PENDING_COPY)}
    aliases = sources & TRACE_SLOT_ORIGINS.keys()
    captures = {}
    for sink in sinks:
        bus, _, bit = sink.rpartition('[')
        logical = (TRACE_SCOPE + 'ticks[' if bus == STARTED else PVR_CONFIG + 'write_data[') + bit
        physical = logical + '~DUPLICATE' if bus == STARTED else logical
        consumer = TRACE_SCOPE + TRACE_SNAPSHOT_BUSES[bus][0] + '[' + bit
        captures[sink] = (logical, physical, consumer)
    cells = {node: 'tennm_ff' for node in sinks | sources | set(duplicates.values())}
    cells.update(dict.fromkeys(aliases, 'tennm_ff_hipi'))
    lineage = set()
    for derived, original in [*duplicates.items(), *((physical, logical) for logical, physical, _ in captures.values())]:
        lineage.update({('original', original, original), ('family', original, original), ('family', original, derived)})
    loads = {(sink, consumer) for sink, (_, _, consumer) in captures.items()}
    routes = {pair: TRACE_ALIAS_PAIRS[pair] for pair in observed}
    routes.update({(TRACE_SLOT_ORIGINS[source][1], source): 'd' for source in aliases})
    for sink, (_, physical, consumer) in captures.items():
        routes[physical, sink] = routes[sink, consumer] = 'd'
    expected = {(corner, kind, source, sink) for corner in video_outputs.MODELS for kind in ('setup', 'hold')
                for source, sink in routes}
    origins = {node: ('clk', 'd', 'sclr') for node in sources - aliases | set(duplicates.values())}
    origins.update({alias: ('clk', 'd') for alias in aliases})
    origins.update({sink: ('clk', 'd', 'ena', 'sclr') for sink in sinks})
    pin_keys = {(node, pin) for node, pins in origins.items() for pin in pins}
    roots = {}
    evidence = {}
    for line in (reports / TRACE_ALIAS_REPORT).read_text().splitlines():
        row = tuple(line.split('\t'))
        if len(row) == 3 and row[0] == 'cell':
            _, node, cell = row
            require(cells.pop(node, None) == cell, 'unexpected or repeated trace alias cell')
        elif len(row) == 4 and row[0] == 'lineage':
            require(row[1:] in lineage, 'unexpected or repeated trace register lineage')
            lineage.remove(row[1:])
        elif len(row) == 3 and row[0] == 'load':
            require(row[1:] in loads, 'unexpected load of the trace alias capture')
            loads.remove(row[1:])
        elif len(row) == 4 and row[0] == 'root':
            _, node, pin, peer = row
            peers = roots.setdefault((node, pin), set())
            require((node, pin) in pin_keys and peer and peer not in peers, 'unexpected or repeated trace alias pin root')
            peers.add(peer)
        else:
            require(len(row) == 10 and row[0] == 'path', 'malformed trace alias path')
            _, corner, kind, source, sink, pin, slack, launch, latch, path = row
            key = corner, kind, source, sink
            points = path.split(';')
            require(key in expected and launch == latch == BUS, 'unexpected trace alias timing clock or endpoint')
            require(pin == routes[source, sink] and points[:2] == [source, source + '|q']
                    and points[-2:] == [sink + '|' + pin, sink], 'wrong trace alias data or enable pin')
            minimum = a.number(slack, 'trace alias ' + kind)
            require(minimum >= 0, 'negative trace alias timing')
            if sink in aliases:
                slot, address = TRACE_SLOT_ORIGINS[sink]
                comb = f'{PVR_CONFIG}write_slot[{slot}]~.comb'
                require(source == address and points[2:-2] == [comb + '|d', comb + '|q'],
                        'retimed slot does not carry its matching address bit through the registered write gate')
            if sink in captures and pin == 'd' and not sink.startswith(STARTED):
                bit = sink[sink.rindex('['):]
                require(PVR_CONFIG + 'render_data' + bit + '|combout' in points,
                        'trace address data is not the matching software payload and slot mask')
            if (source, sink) in observed:
                evidence[corner, '-to', kind, source, sink] = minimum
            expected.remove(key)
    require(not cells and not lineage and not loads and not expected and roots.keys() == pin_keys,
            'incomplete trace alias cell, root, lineage or timing evidence')
    require(all(roots[node, 'clk'] == {HOLLY_CLOCK_NODE} for node in origins), 'trace alias not on the fitted Holly clock')
    for copy, original in duplicates.items():
        require(all(roots[copy, pin] == roots[original, pin] for pin in origins[copy]),
                'trace decoder or frame-pending copy differs from its fitted original')
    controls = {CAL_READY, CONTROLLER_READY, FABRIC_RELEASE, PVR_CONSOLE + 'boot_loader|running'}
    write_gate = controls | {PVR_MACHINE + 'external_memory.request_state.SEND'} | {
        PVR_MACHINE + f'wstrb[{i}]' for i in range(4)}
    for alias in aliases:
        require(roots[alias, 'd'] == write_gate | {TRACE_SLOT_ORIGINS[alias][1]},
                'changed retimed slot data or registered write cone')
    for sink, (_, physical, _) in captures.items():
        require(roots[sink, 'sclr'] == controls and physical in roots[sink, 'd'],
                'changed trace capture clear or payload pin')
        for pin, digest in zip(('d', 'ena'), TRACE_ALIAS_CAPTURE_PINS[sink]):
            actual = hashlib.sha256(('\n'.join(sorted(roots[sink, pin])) + '\n').encode()).hexdigest()
            require(actual == digest, 'changed fitted trace capture ' + pin + ' cone')
    require(all(source in roots[sink, routes[source, sink]] for source, sink in observed),
            'observed trace alias does not feed the claimed capture pin')
    return evidence


def verify_trace_snapshot_buses(reports, buses, connections=(), timestamp_worst=None, alias_timing=None):
    # Each bit may feed only its matching diagnostic snapshot. Address bits
    # preserve the STARTRENDER registers, and each cycle-counter bit preserves
    # the retired raster's identity until the framebuffer write completes.
    edges = {(bus, f'{bus}[{i}]', f'{TRACE_SCOPE}{destination}[{i}]')
             for bus in buses for destination, width in (TRACE_SNAPSHOT_BUSES[bus],) for i in range(width)}
    roots = {(bus, driver) for bus, driver, _ in edges}
    inventory = {('register', bus, driver, driver) for bus, driver in roots}
    inventory |= {('load', *edge) for edge in edges}
    for line in (reports / 'trace-snapshot-loads.tsv').read_text().splitlines():
        row = tuple(line.split('\t'))
        require(row in inventory, 'unexpected load of a render trace snapshot register')
        inventory.remove(row)
    require(not inventory, 'incomplete render trace snapshot register or load inventory')

    pending = {(corner, bus, direction, kind) for corner in video_outputs.MODELS for bus in buses
               for direction in ('-from', '-to') for kind in ('setup', 'hold')}
    seen_connections = set()
    minimum = {}
    for line in (reports / 'trace-snapshot-timing.tsv').read_text().splitlines():
        row = line.split('\t')
        require(len(row) == 9, 'malformed render trace snapshot bus path')
        corner, bus, direction, kind, source, sink, slack, launch, latch = row
        key = corner, bus, direction, kind
        require(key in pending and launch == latch == BUS, 'unexpected render trace snapshot bus clock or corner')
        pair = source, sink
        extra = direction == '-to' and (bus, sink) in roots and pair in TRACE_CONNECTIONS and pair in connections
        if extra:
            seen_connections.add(pair)
        value = a.number(slack, 'render trace snapshot ' + kind)
        require(value >= 0, 'negative render trace snapshot slack')
        alias_key = corner, direction, kind, source, sink
        if bus == STARTED and timestamp_worst is not None:
            require((corner, direction, kind, source, sink, value) in timestamp_worst,
                    'timestamp bus differs from individual bit minimum or endpoints')
        elif alias_timing is not None and alias_key in alias_timing:
            require(alias_timing[alias_key] == value, 'trace alias differs from the original worst path')
        else:
            require(extra or (direction == '-from' and (bus, source, sink) in edges) or
                    (direction == '-to' and (bus, sink) in roots and trace_snapshot_input(bus, source, sink)),
                    'render trace snapshot bus path leaves its reviewed endpoints')
        minimum[bus, kind] = min(minimum.get((bus, kind), value), value)
        pending.remove(key)
    require(not pending and seen_connections == set(connections), 'incomplete or unused render trace snapshot timing')
    return {bus: {kind: str(minimum[bus, kind]) for kind in ('setup', 'hold')} for bus in buses}


def pvr_mux_grant(peer):
    return peer.startswith(PVR_MACHINE + 'renderer.select_') and bool(
        PVR_TENSION_NAME.fullmatch(peer) or PVR_LOCAL_ADVISORY.fullmatch(peer))


def pvr_mux_peer(target, peer, direction, fitted_grants=()):
    if direction == '-to':
        if pvr_mux_grant(peer) or PVR_MUX_DATA.fullmatch(peer):
            return True
        # A retimed table input may carry a texture refill address, and a
        # VRAM address mux input may carry the C2 device request. Require the
        # respective client grant in this alias's independently fitted cone.
        if target.startswith(PVR_CONSOLE + 'pvr_tables|reduce_nor_') and PVR_MUX_REFILL_WORD.fullmatch(peer):
            return PVR_MACHINE + 'renderer.select_texture' in fitted_grants
        if target.startswith(PVR_CONSOLE + 'vram|word_address[') and PVR_MUX_C2_REQUEST.fullmatch(peer):
            return any(PVR_MACHINE + 'renderer.select_' + client in fitted_grants for client in ('port', 'direct'))
        return False
    # One physical copy can feed the next retimed copy of the same VRAM
    # address bit. The other endpoints are the region walk and PIO result.
    same_word = (target.startswith(PVR_CONSOLE + 'vram|word_address[') and
                 peer.partition('~')[0] == target.partition('~')[0] and
                 PVR_MUX_ALIAS.fullmatch(peer))
    return peer.startswith(PVR_MUX_REGION) or bool(PVR_MUX_READBACK.fullmatch(peer) or same_word)


def verify_pvr_mux_cones(reports, endpoints):
    expected = {(target, direction) for target in endpoints if PVR_MUX_ALIAS.fullmatch(target)
                for direction in ('-from', '-to')}
    seen = set()
    grants = {}
    for line in (reports / 'pvr-mux-cones.tsv').read_text().splitlines():
        row = line.split('\t')
        require(len(row) == 3, 'malformed fitted PVR mux cone')
        target, direction, peer = row
        key = target, direction
        require(key in expected and (pvr_mux_grant(peer) if direction == '-to'
                                    else peer.startswith(PVR_MUX_REGION)),
                'unexpected fitted PVR mux cone')
        seen.add(key)
        if direction == '-to':
            grants.setdefault(target, set()).add(peer.partition('~')[0])
    require(seen == expected, 'missing fitted PVR grant or region connection')
    return grants


def pvr_trace_peer(peer):
    return bool(PVR_GDROM_SNAPSHOT.fullmatch(peer) or PVR_VRAM_TRACE.fullmatch(peer))


def pvr_live_trace_peer(target, peer):
    # The source-bound GD-ROM live snapshot also samples the same bus flags.
    # Bit 112 is PVR valid; bit 106 is system ready, fed by VRAM completion.
    tracer = PVR_CONSOLE + 'gdrom|aica_trace|live_sample'
    if peer == tracer + '[112]':
        return (target.partition('~')[0] in {PVR_MACHINE + 'renderer.select_direct',
                                              PVR_MACHINE + 'renderer.snoop_armed'})
    return peer == tracer + '[106]' and target.removesuffix('~DUPLICATE') == PVR_CONSOLE + 'vram|state.DONE'


def pvr_local_peer(target, peer, direction):
    if peer.startswith(PVR_MACHINE):
        return True
    if direction == '-to':
        # The PIO address capture is enabled only out of the synchronous
        # machine reset, including when Quartus moves the address register.
        pio_address = target.startswith(PVR_MACHINE + 'pvr_bus|pio_address[')
        return ((pio_address and peer.removesuffix('~DUPLICATE') in PVR_SYNC_RESET_PEERS) or
                (bool(PVR_BOOT_GUARD.fullmatch(target)) and peer == PVR_CONSOLE + 'boot_loader|running'))
    if target.startswith(PVR_MACHINE + 'renderer.select_'):
        return pvr_trace_peer(peer) or pvr_live_trace_peer(target, peer)
    if target.startswith(PVR_MACHINE + 'pvr_mem_address['):
        return bool(PVR_VRAM_ROW.fullmatch(peer))
    return False


def pvr_transfer_peer(target, peer, direction):
    if peer.startswith(PVR_MACHINE):
        return True
    if direction == '-from' and (pvr_trace_peer(peer) or pvr_live_trace_peer(target, peer)):
        return True
    # C2 and the PIO capture use the same synchronous machine reset. Fit
    # can push it into the capture's clear, enable or data inputs.
    if direction == '-to' and (target.startswith(PVR_MACHINE + 'c2dma|') or
                               target.removesuffix('~DUPLICATE') in PVR_PIO_CAPTURES):
        return (peer.removesuffix('~DUPLICATE') in PVR_SYNC_RESET_PEERS or
                (target.removesuffix('~DUPLICATE') == PVR_MACHINE + 'pvr_bus|pio_write' and
                 peer == PVR_CONSOLE + 'boot_loader|running'))
    if target.startswith(PVR_CONSOLE + 'pvr_tables|'):
        return peer == PVR_CONSOLE + 'pvr_tables|pending'
    if target.startswith(PVR_CONSOLE + 'vram|'):
        return peer.startswith(PVR_CONSOLE + 'vram|')
    return False


def pvr_c2_link(target, direction, peer):
    if not PVR_TENSION_NAME.fullmatch(target):
        return None
    if (direction == '-to' and target.startswith(PVR_MACHINE + 'c2dma|lmmode[') and
            peer == PVR_CONSOLE + 'boot_loader|running'):
        return 'boot'
    if (direction == '-from' and target.startswith(PVR_MACHINE + 'c2dma|destination[23]') and
            PVR_C2_VRAM_ALIAS.fullmatch(peer)):
        return 'mirror'
    return None


def verify_pvr_c2_cones(reports, endpoints):
    # LMMODE is reset by the synchronous guest RUN guard. Bit 23 is the
    # upper VRAM-aperture reject, not the LMMODE/aperture selector (bit 24).
    # A retimed reject/payload mux must still receive the DMA address and
    # direct grant, and drive the bound adapter's captured address or data.
    point_set = set(endpoints)
    links = {}
    for line in (reports / 'pvr-c2-cones.tsv').read_text().splitlines():
        row = line.split('\t')
        require(len(row) == 5, 'malformed fitted C2 cone')
        target, direction, peer, role, node = row
        key = target, direction, peer
        route = pvr_c2_link(*key)
        require(target in point_set and route is not None, 'unexpected fitted C2 link')
        evidence = links.setdefault(key, {})
        nodes = evidence.setdefault(role, set())
        require(node not in nodes, 'duplicate fitted C2 cone node')
        nodes.add(node)
        if route == 'boot':
            require(role == 'source' and node == peer, 'C2 mode does not take the guest RUN guard')
        else:
            require((role == 'source' and node == target) or
                    (role == 'grant' and pvr_mux_grant(node) and
                     node.partition('~')[0] == PVR_MACHINE + 'renderer.select_direct') or
                    (role == 'result' and PVR_C2_VRAM_RESULT.fullmatch(node)),
                    'C2 VRAM alias is outside the direct aperture transfer')
    for key, evidence in links.items():
        required = {'source'} if pvr_c2_link(*key) == 'boot' else {'source', 'grant', 'result'}
        require(set(evidence) == required, 'incomplete fitted C2 transfer cone')
    return set(links)


def verify_channel_owner(neighbors, endpoints):
    if CHANNEL_OWNER_COPY not in endpoints:
        return False
    original = neighbors.get((CHANNEL_OWNER, 'IN'), set())
    copy = neighbors.get((CHANNEL_OWNER_COPY, 'IN'), set())
    # Both copies must implement the same registered selection, including the
    # feedback, SH-4 register write decode and DMA request. Compare all inputs.
    require(original == copy and {CHANNEL_OWNER, CHANNEL_OWNER_COPY, PVR_MACHINE + 'pvr_dma|state.REQUEST~DUPLICATE',
            PVR_MACHINE + 'system_cpu|cpu|mem_addr[3]~DUPLICATE', PVR_MACHINE + 'system_cpu|dmac|state[0]'} <= original,
            'channel-0 VRAM owner copy differs from the original register input cone')
    require(neighbors.get((CHANNEL_OWNER, 'OUT')) == {CHANNEL_OWNER, CHANNEL_OWNER_COPY} and
            PVR_MACHINE + 'pvr_dma|state.TRANSFER' in neighbors.get((CHANNEL_OWNER_COPY, 'OUT'), ()),
            'channel-0 VRAM owner copy lacks the original feedback or DMA transfer')
    return True


def verify_trace_guard(neighbors, guard):
    fixed = {FABRIC_RELEASE, HOLLY_CLOCK_NODE}
    if guard == CAL_READY:
        require(neighbors.get((CAL_META, 'IN')) == fixed | {CAL + 'r_cal_done_rst_n'} and
                neighbors.get((CAL_META, 'OUT')) == {CAL_READY} and
                neighbors.get((CAL_READY, 'IN')) == fixed | {CAL_META}, 'changed calibration synchronizer')
        return
    require(guard in (CONTROLLER_COPY, CONTROLLER_READY), 'unknown trace-ready guard')
    stages = neighbors.get((CONTROLLER_META, 'OUT'), set())
    require(stages in ({CONTROLLER_READY}, {CONTROLLER_READY, CONTROLLER_COPY}) and guard in stages,
            'unexpected controller-ready synchronizer fanout')
    if guard == CONTROLLER_READY:
        require(neighbors.get((EMIF_LOCK_INPUT, 'IN')) == fixed and
                neighbors.get((EMIF_LOCK_INPUT, 'OUT')) == {EMIF_META}, 'changed EMIF lock input')
    require(neighbors.get((EMIF_META, 'IN')) == fixed | {EMIF_LOCK_INPUT} and
            neighbors.get((EMIF_META, 'OUT')) == {EMIF_READY} and neighbors.get((EMIF_READY, 'IN')) == fixed | {EMIF_META}
            and neighbors.get((CONTROLLER_META, 'IN')) == fixed | {EMIF_READY} and
            all(neighbors.get((stage, 'IN')) == fixed | {CONTROLLER_META} for stage in stages),
            'changed EMIF or controller-ready synchronizer')


def verify_capture_inputs(neighbors, node):
    inputs = neighbors.get((node, 'IN'), set())
    digest = hashlib.sha256(('\n'.join(sorted(inputs)) + '\n').encode()).hexdigest()
    require(digest == CAPTURE_INPUT_SHA256[node], 'changed fitted input cone: ' + node)


def verify_capture_copy(neighbors, node):
    verify_capture_inputs(neighbors, node)
    require(neighbors[node, 'IN'] == neighbors.get((node.removesuffix('~DUPLICATE'), 'IN')),
            'trace replica inputs differ from its original: ' + node)


def verify_trace_connection(neighbors, source, sink, replicated_captures):
    inputs = neighbors[sink, 'IN']
    bus, _, bit = sink.rpartition('[')
    destination = TRACE_SCOPE + TRACE_SNAPSHOT_BUSES[bus][0] + '[' + bit
    require(neighbors.get((sink, 'OUT')) == {destination}, 'trace bit feeds a different load')
    if ((source, sink) in REPLICATED_TRACE_CONNECTIONS or
            ((source, sink) == (CONTROLLER_READY, TRACE_SCOPE + 'ta_region[18]') and sink in replicated_captures)):
        verify_capture_inputs(neighbors, sink)
        verify_capture_copy(neighbors, RENDER_PENDING_COPY)
        if source in (DECODER_SECOND_COPY, TICKS_28_COPY):
            verify_capture_copy(neighbors, source)
        verify_trace_guard(neighbors, CONTROLLER_READY)
        verify_trace_guard(neighbors, CAL_READY)
        return
    single_controller = source in (TRACE_WRITE_SLOT, CONTROLLER_READY)
    controller = CONTROLLER_READY if single_controller else CONTROLLER_COPY
    require({HOLLY_CLOCK_NODE, FABRIC_RELEASE, CAL_READY, controller, PVR_CONSOLE + 'boot_loader|running',
             PVR_CONFIG + 'write_slot[6]'} <= inputs, 'trace bit lacks the fitted clock, run and write guards')
    if single_controller:
        verify_trace_guard(neighbors, CONTROLLER_READY)
        verify_trace_guard(neighbors, CAL_READY)
        require({PVR_CONFIG + 'write_pending', PVR_CONFIG + 'render_pending', TRACE_WRITE_SLOT} <= inputs,
                'trace bit lacks its registered PVR write decode')
    if source in (TRACE_DECODER, TRACE_WRITE_SLOT):
        # TA decoder availability gates raster begin. The probe still samples
        # the matching free-running counter bit when the frame actually begins.
        tick = TRACE_SCOPE + 'ticks[' + bit + ('~DUPLICATE' if bit in ('25]', '28]') else '')
        require(tick in inputs, 'frame-begin path lacks matching timestamp data')
        if source == TRACE_WRITE_SLOT:
            require({TRACE_DECODER, PVR_MACHINE + 'renderer.frame|start_pending'} <= inputs,
                    'write-slot timestamp lacks the frame-begin controls')
    else:
        # Readiness gates the guest's registered write strobe. Data must come
        # from the same software register bit, through the decoded write slot.
        require(PVR_CONFIG + 'write_data[' + bit in inputs, 'guest-ready path lacks matching address data')
        if not single_controller:
            verify_trace_guard(neighbors, source)


def pvr_connection_clocks(pair):
    return (CPU, BUS) if PVR_CAPTURE_ROUTES.get(pair) == 'cpu-issue' else (BUS, BUS)


def verify_pvr_capture_evidence(reports, captures, neighbors):
    # Each newly reviewed path must arrive at the recorded physical pin
    # at every corner. The two endpoints' complete fitted neighborhoods
    # bind the registered source and destination, including fitter replicas.
    pending = {(corner, kind, source, sink) for source, sink in captures
               for corner in video_outputs.MODELS for kind in ('setup', 'hold')}
    for corner, kind, source, sink, pin in report_rows(reports, 'pvr-capture-pins.tsv', 5):
        key = corner, kind, source, sink
        # A registered port-bank change can trigger a diagnostic sample.
        # That path must reach the trace block's write enable, not RAM data.
        expect_pin = 'portawe' if sink == PVR_CAPTURE_AICA_MEMORY else 'd'
        require(key in pending and pin == expect_pin, 'unexpected exact PVR capture pin')
        pending.remove(key)
    require(not pending, 'incomplete exact PVR capture pin timing')
    for node in {node for pair in captures for node in pair}:
        reviewed = PVR_CAPTURE_CONES.get(node)
        require(reviewed is not None, 'unreviewed fitted PVR capture register: ' + node)
        for side, expected in zip(('IN', 'OUT'), reviewed, strict=True):
            peers = neighbors.get((node, side), set())
            actual = hashlib.sha256('\n'.join(sorted(peers)).encode()).hexdigest()
            require(actual == expected, 'changed fitted PVR capture cone: ' + node)
    if (PVR_CAPTURE_LMMODE, PVR_CAPTURE_ADDRESS) in captures:
        # DMA destination[25] selects the committed LMMODE. The direct grant
        # uses it as the layout select between address bits 21 and 22.
        require(PVR_MACHINE + 'c2dma|lmmode[1]~DUPLICATE' in neighbors[PVR_CAPTURE_LMMODE, 'IN'] and
                {PVR_MACHINE + name for name in ('c2dma|destination[25]', 'c2dma|destination[21]~DUPLICATE',
                                                 'c2dma|destination[22]', 'renderer.select_direct~DUPLICATE')}
                <= neighbors[PVR_CAPTURE_ADDRESS, 'IN'], 'missing fitted C2 layout register or direct address grant')


def verify_fitted_connections(reports, endpoints, mux_grants, trace_buses=()):
    # Pair timing covers only the named PVR or trace connection and its required
    # synchronizer stages. Other registers sharing a fanout are not eligible.
    timed = {}
    links, trace_pairs = set(), set()
    stage_pairs = {pair for trace in TRACE_CONNECTIONS for pair in trace_stages(*trace)}
    for line in (reports / 'pvr-connection-timing.tsv').read_text().splitlines():
        row = line.split('\t')
        require(len(row) == 7, 'malformed exact PVR connection timing')
        corner, kind, source, sink, slack, launch, latch = row
        pair = source, sink
        require(corner in video_outputs.MODELS and kind in ('setup', 'hold') and
                (launch, latch) == pvr_connection_clocks(pair),
                'unreviewed fitted connection clock or corner')
        if pair in PVR_CONNECTIONS:
            direction = PVR_CONNECTIONS[pair]
            target, peer = (source, sink) if direction == '-from' else (sink, source)
            require(target in endpoints, 'exact PVR connection has no nominated endpoint')
            links.add((target, direction, peer))
        elif pair in TRACE_CONNECTIONS:
            require(sink.rpartition('[')[0] in trace_buses, 'trace connection has no nominated bus')
            trace_pairs.add(pair)
        else:
            require(pair in stage_pairs, 'unreviewed exact fitted connection')
        corners = timed.setdefault(pair, set())
        require((corner, kind) not in corners, 'duplicate exact PVR connection timing')
        corners.add((corner, kind))
        value = a.number(slack, 'exact PVR connection ' + kind)
        if pair in PVR_CAPTURE_ROUTES:
            require(value >= 0, 'negative fitted PVR capture slack')
    expected = {(c, k) for c in video_outputs.MODELS for k in ('setup', 'hold')}
    require(all(checks == expected for checks in timed.values()), 'incomplete exact PVR connection timing')

    required_stages = {pair for trace in trace_pairs for pair in trace_stages(*trace)}
    replicated = trace_pairs & REPLICATED_TRACE_CONNECTIONS
    replicated_captures = {sink for _, sink in replicated}
    terminals = {node for pair in timed for node in pair}
    if replicated:
        terminals.add(RENDER_PENDING_COPY.removesuffix('~DUPLICATE'))
        terminals.update(source.removesuffix('~DUPLICATE') for source, _ in replicated
                         if source in (DECODER_SECOND_COPY, TICKS_28_COPY))
    if CHANNEL_OWNER_COPY in endpoints:
        terminals.update((CHANNEL_OWNER, CHANNEL_OWNER_COPY))
    neighbors = {}
    for line in (reports / 'pvr-connection-cones.tsv').read_text().splitlines():
        row = line.split('\t')
        require(len(row) == 3, 'malformed exact PVR register cone')
        node, side, peer = row
        require(node in terminals and side in ('IN', 'OUT') and peer, 'unexpected exact PVR register cone')
        edges = neighbors.setdefault((node, side), set())
        require(peer not in edges, 'duplicate exact PVR register neighbor')
        edges.add(peer)
    if ((CONTROLLER_META, CONTROLLER_READY) in required_stages and
            any(node == CONTROLLER_COPY or CONTROLLER_COPY in peers for (node, _), peers in neighbors.items())):
        required_stages.add((CONTROLLER_META, CONTROLLER_COPY))
    require(stage_pairs.intersection(timed) == required_stages, 'incomplete or unused guard stage timing')
    captures = PVR_CAPTURE_ROUTES.keys() & timed.keys()
    if captures or (reports / 'pvr-capture-pins.tsv').exists():
        verify_pvr_capture_evidence(reports, captures, neighbors)
    for source, sink in timed:
        inputs = neighbors.get((sink, 'IN'), set())
        outputs = neighbors.get((source, 'OUT'), set())
        require(source in inputs and sink in outputs, 'missing directed connection in the fitted PVR cones')
        if (source, sink) in stage_pairs:
            continue
        if (source, sink) in trace_pairs:
            verify_trace_connection(neighbors, source, sink, replicated_captures)
        elif (source, sink) in captures:
            continue
        elif sink == AICA_PVR_VALID:
            # The live G2 trace samples PVR valid at bit 112. That bit feeds
            # only bit 16 of the GD-ROM host's diagnostic read port.
            verify_capture_inputs(neighbors, sink)
            require(neighbors.get((sink, 'OUT')) == {TRACE_SCOPE + 'host_readdata[16]'},
                    'AICA PVR-valid sample feeds a different load')
        elif sink == PVR_ROW_BIT:
            # Both client addresses reach the shared PVR bus. Only a granted
            # framebuffer burst captures its address in row_group.
            grants = {p.partition('~')[0] for p in inputs if pvr_mux_grant(p)}
            row_sources = {start for start, end in PVR_CONNECTIONS if end == sink}
            require(row_sources <= inputs and
                    all(PVR_MACHINE + 'renderer.select_' + client in grants for client in ('direct', 'writer')) and
                    PVR_CONSOLE + 'vram|captured_address[12]' in neighbors.get((sink, 'OUT'), set()),
                    'missing fitted burst address path or client grant')
        elif source == PVR_SNOOP_MUX:
            grants = {p.partition('~')[0] for p in neighbors.get((source, 'IN'), ()) if pvr_mux_grant(p)}
            clients = {PVR_MACHINE + 'renderer.select_' + c for c in ('port', 'direct', 'writer', 'texture', 'scene')}
            require(grants == clients == mux_grants.get(source) and PVR_MUX_REGION + 'state[3]' in outputs,
                    'snoop connection is outside the fitted grant and region cone')
        else:
            require(GUEST + 'fabric_reset|sync_regs[0]' in neighbors.get((source, 'IN'), ()) and
                    any(PVR_READY_WORD.fullmatch(p) for p in neighbors.get((sink, 'OUT'), ())),
                    'VRAM owner lacks the fabric release stage or functional ready consumer')
    return links, trace_pairs, verify_channel_owner(neighbors, endpoints)


def verify_soft_reset(reports, endpoints):
    rows = (reports / SOFT_RESET_REPORT).read_text().splitlines()
    if SOFT_RESET_ALIAS not in endpoints:
        require(not rows, 'unscheduled PVR SOFTRESET proof')
        return {}
    comb = SOFT_RESET_LOGICAL + '~.comb'
    roles = {
        ('-from', 'setup'): (SOFT_RESET_ALIAS, SOFT_RESET_REGION,
                             PVR_MACHINE + 'renderer.frame|aborting|combout'),
        ('-from', 'hold'): (SOFT_RESET_ALIAS, SOFT_RESET_IRQ,
                            PVR_MACHINE + 'root_bus|i945~0|combout'),
        ('-to', 'setup'): (FABRIC_RELEASE, SOFT_RESET_ALIAS, comb + '|ena'),
        ('-to', 'hold'): (SOFT_RESET_DATA, SOFT_RESET_ALIAS, comb + '|d'),
        ('data-in', 'setup'): (SOFT_RESET_DATA, SOFT_RESET_ALIAS, comb + '|d'),
        ('data-in', 'hold'): (SOFT_RESET_DATA, SOFT_RESET_ALIAS, comb + '|d'),
    }
    expected = {(corner, purpose, kind) for corner in video_outputs.MODELS for purpose, kind in roles}
    roots, fanout, timing = {}, set(), {}
    cell_seen = async_seen = False
    for line in rows:
        row = tuple(line.split('\t'))
        if len(row) == 3 and row[0] == 'cell':
            require(not cell_seen and row[1:] == (SOFT_RESET_ALIAS, 'tennm_ff_hipi'), 'wrong fitted SOFTRESET cell')
            cell_seen = True
        elif len(row) == 4 and row[0] == 'root':
            _, node, pin, peer = row
            peers = roots.setdefault(pin, set())
            require(node == SOFT_RESET_ALIAS and pin in ('clk', 'd') and peer and peer not in peers,
                    'unexpected fitted SOFTRESET pin root')
            peers.add(peer)
        elif len(row) == 3 and row[0] == 'load':
            _, node, peer = row
            require(node == SOFT_RESET_ALIAS and peer.startswith(PVR_CONSOLE) and peer not in fanout,
                    'unexpected or repeated SOFTRESET load')
            fanout.add(peer)
        elif len(row) == 4 and row[0] == 'async':
            _, node, inventory, count = row
            require(not async_seen and node == SOFT_RESET_ALIAS and inventory.isdecimal() and int(inventory) > 0
                    and count == '0', 'unproved or nonempty SOFTRESET asynchronous pin fanout')
            async_seen = True
        else:
            require(len(row) == 11 and row[0] == 'path', 'malformed fitted SOFTRESET path')
            _, corner, purpose, kind, source, sink, pin, slack, launch, latch, path = row
            key = corner, purpose, kind
            require(key in expected and launch == latch == BUS, 'unexpected SOFTRESET path clock or corner')
            expected_source, expected_sink, waypoint = roles[purpose, kind]
            points = path.split(';')
            require((source, sink, pin) == (expected_source, expected_sink, 'd')
                    and points[:2] == [source, source + '|q']
                    and points[-2:] == [sink + '|d', sink] and waypoint in points[2:-2],
                    'wrong fitted SOFTRESET data, abort or render-event path')
            if sink == SOFT_RESET_ALIAS:
                require(points[-4:-2] == [waypoint, comb + '|q'], 'missing SOFTRESET bit-one write branch')
            value = a.number(slack, 'SOFTRESET ' + kind)
            timing[corner, purpose, kind] = (source, sink, value)
            expected.remove(key)
    require(cell_seen and async_seen and not expected, 'incomplete fitted SOFTRESET cell, async inventory or timing')
    controls = {FABRIC_RELEASE, CAL_READY, CONTROLLER_COPY, PVR_CONSOLE + 'boot_loader|running'}
    data_roots = controls | {SOFT_RESET_DATA, SOFT_RESET_DISPLAY + 'write_pending'} | {
        SOFT_RESET_DISPLAY + f'write_slot[{bit}]' for bit in range(8)}
    require(roots == {'clk': {HOLLY_CLOCK_NODE}, 'd': data_roots}, 'changed SOFTRESET word decode or bit data')
    digest = hashlib.sha256(('\n'.join(sorted(fanout)) + '\n').encode()).hexdigest()
    require(len(fanout) == 9171 and digest == SOFT_RESET_LOAD_DIGEST
            and {SOFT_RESET_REGION, SOFT_RESET_IRQ} <= fanout, 'changed fitted SOFTRESET load inventory')
    for corner in video_outputs.MODELS:
        require(timing[corner, 'data-in', 'hold'] == timing[corner, '-to', 'hold'] and
                timing[corner, '-to', 'setup'][2] <= timing[corner, 'data-in', 'setup'][2],
                'SOFTRESET bit-one data timing disagrees with its worst paths')
    return {key: value for key, value in timing.items() if key[1] != 'data-in'}


def verify_pvr_tension(reports, endpoints, mux_grants=None, c2_links=(), connections=(), owner_copy=False,
                        soft_reset_timing=None):
    # Each fitted advisory must have setup and hold in both directions at
    # every corner. The only other clock pair is the related SH-4 issue
    # clock into the named bus-side DMA captures. Never accept a cut or
    # absent path, or infer a relationship from the endpoint name alone.
    require(owner_copy == (CHANNEL_OWNER_COPY in endpoints), 'channel-0 owner replica lacks fitted proof')
    if owner_copy:
        endpoints = set(endpoints) | {CHANNEL_OWNER}
    expected = {(corner, target, direction, kind) for corner in video_outputs.MODELS for target in endpoints
                for direction in ('-from', '-to') for kind in ('setup', 'hold')}
    local = {target for target in endpoints if PVR_LOCAL_ADVISORY.fullmatch(target)}
    aliases = {target for target in endpoints if PVR_MUX_ALIAS.fullmatch(target)}
    mux_grants = mux_grants or {}
    used_c2_links = set()
    used_connections = set()
    minimum = {}
    for line in (reports / 'pvr-tension.tsv').read_text().splitlines():
        row = line.split('\t')
        require(len(row) == 9, 'malformed PVR bus path')
        corner, target, direction, kind, source, sink, slack, launch, latch = row
        key = corner, target, direction, kind
        require(key in expected and target == (source if direction == '-from' else sink),
                'unexpected PVR bus path')
        same_bus = launch == latch == BUS
        # The C2 START write tests CPU address bit 24. The synchronous CPU
        # SEND state also drives the valid input of both DMA register decodes.
        capture = CHANNEL_OWNER if owner_copy and sink == CHANNEL_OWNER_COPY else sink
        timed_issue = (direction == '-to' and launch == CPU and latch == BUS and
                       ((PVR_CPU_ISSUE.fullmatch(source) and PVR_CPU_CAPTURE.fullmatch(capture)) or
                        (PVR_C2_START_DECODE.fullmatch(source) and PVR_MUX_C2_REQUEST.fullmatch(sink)) or
                        (source == PVR_CPU_SEND and sink.removesuffix('~DUPLICATE') in PVR_SEND_CAPTURE)))
        peer = sink if direction == '-from' else source
        link = target, direction, peer
        pair = source, sink
        proved_connection = link in connections and PVR_CONNECTIONS.get(pair) == direction
        require(same_bus or timed_issue or
                (proved_connection and (launch, latch) == pvr_connection_clocks(pair)),
                'unexpected PVR bus clock pair')
        if proved_connection:
            require((launch, latch) == pvr_connection_clocks(pair), 'reviewed PVR connection changed clocks')
            used_connections.add(link)
        if target in local and not proved_connection:
            require(same_bus and pvr_local_peer(target, peer, direction),
                    'PVR grant or framebuffer address path leaves the Holly machine')
        transfer = CHANNEL_OWNER if owner_copy and target == CHANNEL_OWNER_COPY else target
        if PVR_TRANSFER.fullmatch(transfer) and not proved_connection:
            if same_bus and link in c2_links and pvr_c2_link(*link):
                used_c2_links.add(link)
            else:
                require(pvr_transfer_peer(target, peer, direction), 'PVR transfer path leaves its reviewed endpoints')
        if target in aliases and not proved_connection:
            require(same_bus and pvr_mux_peer(target, peer, direction, mux_grants.get(target, ())),
                    'PVR mux path leaves the reviewed grant-to-region transfer')
        expected.remove(key)
        slack = a.number(slack, 'PVR bus ' + kind)
        require(slack >= 0, 'negative PVR bus path slack')
        if target == SOFT_RESET_ALIAS:
            require(soft_reset_timing is not None and
                    soft_reset_timing.get((corner, direction, kind)) == (source, sink, slack),
                    'SOFTRESET witness differs from the original worst path')
        minimum[target] = min(minimum.get(target, slack), slack)
    require(not expected, 'missing fitted PVR bus paths')
    require(used_connections == set(connections), 'fitted PVR connection has no matching worst-path report')
    require(used_c2_links == set(c2_links), 'fitted C2 cone has no matching timed path')
    return {name: str(slack) for name, slack in minimum.items()}


def review_findings(drc, loads, pvr_endpoints):
    findings = []
    for rule in ('TMC-20021', 'RES-50010', 'TMC-20602', 'LNT-30010'):
        count = unwaived_violations(drc, rule)
        if not count:
            continue
        _, rows = machine_findings.table(drc, rule)
        require(len(rows) == count and len({row[0] for row in rows}) == count and
                all(not row[-1] for row in rows), 'changed signoff rows for ' + rule)
        if rule == 'TMC-20021':
            require(rows == [[f'-to [get_registers {{{BANK}*arch_0*hmc_core_reg}}]',
                              'Min delay for this path exists but no max delay was set.',
                              BANK_SDC + ':334 (from IP)', '']], 'Bank B exception changed')
        elif rule == 'RES-50010':
            require(all(row[0] in loads['calibration'] and row[1:] == [RELEASES['calibration'][0], REF, REF, '']
                        for row in rows), 'a constant-reset warning escaped the calibration sequencer')
        elif rule == 'TMC-20602':
            prefixes = tuple(GUEST + name for name in ('console|machine|system_cpu|', 'console|machine|renderer.frame|'))
            control = {RELEASES['fabric'][0], GUEST + 'controller_sync[1]', GUEST + 'calibration_sync[1]',
                       GUEST + 'console|boot_loader|running'}
            require(all(row[0].startswith(prefixes) or row[0].removesuffix('~DUPLICATE') in control or
                        row[0] in pvr_endpoints
                        for row in rows), 'an endpoint-tension warning escaped the reviewed sidecar paths')
        else:
            require(len(rows) == 1 and len(rows[0]) == 8, 'unexpected divider control rows')
            driver, async_pin, clear, enable, async_count, clear_count, enable_count, _ = rows[0]
            # Placement may duplicate synchronous loads. Require the same
            # local source and signal roles and no asynchronous reset loads.
            require(driver == DIVIDE_LOAD and async_pin == '--' and async_count == '0' and
                    clear.endswith('|SCLR') and clear.removesuffix('|SCLR') in loads['divider'] and
                    enable.endswith('|ENA') and enable.removesuffix('|ENA') in loads['divider'] and
                    clear_count.isdecimal() and enable_count.isdecimal() and
                    0 < int(clear_count) <= len(loads['divider']) and 0 < int(enable_count) <= len(loads['divider']),
                    'the divider stage has an unreviewed reset or enable load')
        findings.append({'id': rule, 'violations': count, 'basis': POLICY, 'rows': rows})
    return findings


def reviewed_sources(gdrom, live_video, wip=False, *, native_aica=False, aica_sdram=False):
    return (SOURCES | (GDROM_WRAPPERS if gdrom else {}) | (LIVE_VIDEO_WRAPPERS if live_video else {}) |
            (WIP_WRAPPERS if wip else {}) | (NATIVE_AICA_WRAPPERS if native_aica else {}) |
            (SDRAM_WRAPPERS if aica_sdram else {}) |
            (WIP_AICA_WRAPPERS[aica_sdram] if wip and native_aica else {}))


def verify_reviewed_source(project, name, expected):
    path = project / name
    require(path.is_file() and not path.is_symlink() and a.sha(path) == expected,
            'reviewed compiled source changed: ' + name)


def verify_project_sources(project, *, gdrom, live_video, wip=False, native_aica=False, aica_sdram=False):
    sources = reviewed_sources(gdrom, live_video, wip, native_aica=native_aica, aica_sdram=aica_sdram)
    for name in ('dreamcast/de25nano_dreamcast.sv', 'dreamcast/fes_de25_dreamcast_system.sv',
                 'dreamcast/fes_holly_texture.sv', 'dreamcast/fes_holly_texture_cache.sv'):
        verify_reviewed_source(project, name, sources[name])


def bindings(directory):
    require(a.managed_dreamcast(directory), 'review requested outside the managed Dreamcast recipe')
    directory = Path(directory)
    project = directory / 'combined/hps/project'
    record = json.loads((directory.parent / 'build-inputs.json').read_bytes())
    gdrom = record['parameters'].get('gdrom_transport') == 'de25-hps-readonly-v1'
    live_video = record['parameters'].get('dreamcast_video') == 'bank-b-rgb565-xrgb8888-720p-v2'
    wip = record['parameters'].get('core_id') == 'fes.dreamcast'
    aica = record['parameters'].get('dreamcast_aica')
    aica_sdram = aica == 'fabric-arm-boot-board-sdram-v1'
    native_aica = aica == 'fabric-arm-boot-bank-b-v1' or aica_sdram
    sources = reviewed_sources(gdrom, live_video, wip, native_aica=native_aica, aica_sdram=aica_sdram)
    for name, expected in sources.items():
        verify_reviewed_source(project, name, expected)
    inputs = record['source_inputs']
    board_inputs = {
        'dreamcast/fes_de25_top_reset.v': 'boards/de25nano/hps/fes_de25_top_reset.v',
        'dreamcast/bank-b-ready.sdc': 'boards/de25nano/dreamcast/bank-b-ready.sdc',
        'dreamcast/fes_dreamcast_loader.sv': 'boards/de25nano/dreamcast/fes_dreamcast_loader.sv',
        'dreamcast/fes_dreamcast_pvr_tables.sv': 'boards/de25nano/dreamcast/fes_dreamcast_pvr_tables.sv',
        'dreamcast/fes_dreamcast_vram_axi.sv': 'boards/de25nano/dreamcast/fes_dreamcast_vram_axi.sv',
        'dreamcast/fes_holly_framebuffer.sv': 'cores/fes-common/rtl/holly/fes_holly_framebuffer.sv',
        'dreamcast/fes_holly_frame.sv': 'cores/fes-common/rtl/holly/fes_holly_frame.sv',
        'dreamcast/fes_holly_region_line.sv': 'cores/fes-common/rtl/holly/fes_holly_region_line.sv',
        'dreamcast/fes_holly_region.sv': 'cores/fes-common/rtl/holly/fes_holly_region.sv',
        'dreamcast/fes_holly_ta.sv': 'cores/fes-common/rtl/holly/fes_holly_ta.sv',
        'dreamcast/fes_sh7091_dmac.sv': 'cores/fes-common/rtl/sh4/fes_sh7091_dmac.sv',
    }
    if gdrom:
        board_inputs.update({
            'dreamcast/fes_dreamcast_aica_trace.sv': 'boards/de25nano/dreamcast/fes_dreamcast_aica_trace.sv',
            'dreamcast/fes_dreamcast_menu_controller.sv': 'boards/de25nano/dreamcast/fes_dreamcast_menu_controller.sv',
            'dreamcast/fes_dreamcast_gdrom.sv': 'boards/de25nano/dreamcast/fes_dreamcast_gdrom.sv',
            'dreamcast/gdrom-resets.sdc': 'boards/de25nano/dreamcast/gdrom-resets.sdc',
            'fes_mailbox/fes_dreamcast_gdrom_port.v': 'boards/de25nano/dreamcast/fes_dreamcast_gdrom_port.v',
            'fes_mailbox/fes_dreamcast_gdrom_port_hw.tcl': 'boards/de25nano/dreamcast/fes_dreamcast_gdrom_port_hw.tcl',
        })
        from boards.de25nano.scanout import shared_resets
        shared_resets.verify(project.parent)
    if live_video:
        for name in ('fes_dreamcast_scanout.sv', 'fes_dreamcast_video_read.sv', 'live-video.sdc'):
            board_inputs['dreamcast/' + name] = 'boards/de25nano/dreamcast/' + name
    if wip:
        name = 'fes_dreamcast_hps_boot.sv'
        board_inputs['dreamcast/' + name] = 'boards/de25nano/dreamcast/' + name
    if native_aica:
        for name in NATIVE_AICA_SOURCES:
            board_inputs['dreamcast/' + name] = 'cores/fes-common/rtl/sh4/' + name
    if aica_sdram:
        for name in ('fes_dreamcast_wave_sdram.sv', 'aica-sdram.sdc'):
            board_inputs['dreamcast/' + name] = 'boards/de25nano/dreamcast/' + name
        for name in ('fes_sdram.v', 'fes_sdram_de25.v'):
            board_inputs['dreamcast/' + name] = 'cores/fes-common/rtl/sdram/' + name
    for compiled, source in board_inputs.items():
        path = project / compiled
        require(path.is_file() and not path.is_symlink() and a.sha(path) == inputs.get(source),
                'compiled reset/transfer RTL differs from the build record: ' + compiled)
    # The advisory proof below is only for the existing synchronous PVR bus.
    for source in ('fes_sh4.sv', 'fes_sh4_bram_system.sv', 'fes_dreamcast_peripheral_bus.sv', 'fes_dreamcast_pvr_dma.sv',
                   'fes_dreamcast_c2dma.sv'):
        name = 'dreamcast/' + source
        verify_reviewed_source(project, name, inputs.get('cores/fes-common/rtl/sh4/' + source))
    binding = {'fit': a.bindings(directory), 'sources': sources, 'policy_sha256': a.sha(__file__),
               'tcl_sha256': a.sha(HERE / 'signoff.tcl')}
    if gdrom:
        binding['gdrom_reset_derivation_sha256'] = a.sha(project.parent / 'shared-resets.json')
    if aica_sdram:
        binding['sdram_constraints_sha256'] = a.sha(project / 'dreamcast/aica-sdram.sdc')
    return binding


def sdram_timing(reports):
    dq = {f'DRAM_DQ[{i}]' for i in range(16)}
    # A11/A12 are wired to zero in the hash-bound board wrapper. The SDC
    # still covers the entire pinout. All driven outputs must show paths.
    outputs = dq | {f'DRAM_{bus}[{i}]' for bus, width in [('ADDR', 11), ('BA', 2), ('CS_n', 2)]
                    for i in range(width)}
    outputs |= {'DRAM_CKE', 'DRAM_RAS_n', 'DRAM_CAS_n', 'DRAM_WE_n', 'DRAM_LDQM', 'DRAM_UDQM'}
    phases = ('sdram_input', 'sdram_output', 'sdram_request', 'sdram_reply')
    expected = {(corner, phase, kind): set() for corner in video_outputs.MODELS for phase in phases
                for kind in ('setup', 'hold')}
    minimum = {}
    for model, phase, kind, source, target, slack, launch, latch in report_rows(reports, SDRAM_REPORT, 8):
        require((model, phase, kind) in expected, 'unknown SDRAM path category')
        seen = expected[model, phase, kind]
        if phase == 'sdram_input':
            require(source in dq and launch == 'DRAM_CLK' and target.startswith(GUEST + 'wave_phy|'),
                    'unexpected AICA SDRAM input path')
            seen.add(source)
        elif phase == 'sdram_output':
            require(target in outputs and latch == 'DRAM_CLK' and source.startswith(GUEST + 'wave_phy|'),
                    'unexpected AICA SDRAM output path')
            seen.add(target)
        else:
            require(source.startswith(SDRAM_BRIDGE) and target.startswith(SDRAM_BRIDGE) and
                    (launch, latch) == ((BUS, REF) if phase == 'sdram_request' else (REF, BUS)),
                    'unexpected AICA SDRAM bridge path')
            seen.add(target)
        value = a.number(slack, phase + ' ' + kind)
        require(value >= 0, 'negative AICA SDRAM path slack')
        minimum[phase, kind] = min(minimum.get((phase, kind), value), value)
    require(all(seen == dq if phase == 'sdram_input' else
                seen == outputs if phase == 'sdram_output' else seen
                for (_, phase, _), seen in expected.items()), 'incomplete AICA SDRAM pin or bridge timing')
    return {f'{phase}_{kind}': str(value) for (phase, kind), value in minimum.items()}


def signoff_command(tool, project, reports, pvr, trace_buses):
    aliases = [target for target in pvr if PVR_MUX_ALIAS.fullmatch(target)]
    trace_banks = [field for bus in trace_buses for field in (bus, str(TRACE_SNAPSHOT_BUSES[bus][1]))]
    pairs = []
    for (source, sink), direction in PVR_CONNECTIONS.items():
        target = source if direction == '-from' else sink
        if target in pvr:
            pairs.extend((target, source, sink, 'capture' if (source, sink) in PVR_CAPTURE_ROUTES else 'none'))
    for source, sink in sorted(TRACE_CONNECTIONS):
        bus = sink.rpartition('[')[0]
        if bus in trace_buses:
            stages = ' '.join(node for pair in trace_stages(source, sink) for node in pair)
            pairs.extend((bus, source, sink, stages or 'none'))
    return [str(tool), '-t', str(HERE / 'signoff.tcl'), str(project), str(reports), str(len(aliases)),
            str(len(trace_buses)), str(len(pairs) // 4), *pairs, *trace_banks, *aliases,
            *(target for target in pvr if target not in aliases)]


def collect(directory, review, quartus_sta):
    directory = Path(directory).resolve()
    output = Path(review) / 'dreamcast-sidecar'
    output.mkdir()
    reports = output / 'reports'
    reports.mkdir()
    fit = bindings(directory)
    # The common MENU STA queries can write local database state to their
    # own copy. Start this query from the unmodified fitted project.
    copied = output / 'project-inputs'
    shutil.copytree(directory, copied)
    shutil.copyfile(directory.parent / 'build-inputs.json', output / 'build-inputs.json')
    require(bindings(copied) == fit, 'private review copy differs from the fitted database')
    tool = Path(quartus_sta).resolve()
    digest = a.sha(tool)
    drc = (directory / 'combined/hps/project/output_files/golden_top.tq.drc.signoff.rpt').read_text()
    trace_rows = trace_snapshot_rows(drc)
    extras = STARTED_REPORTS if needs_started_bits(trace_rows) else set()
    if extras:
        (reports / STARTED_BITS).touch(exist_ok=False)
    command = signoff_command(tool, copied / 'combined/hps/project', reports, pvr_tension_endpoints(drc),
                              [row[0] for row in trace_rows])
    with (output / 'quartus-sta.log').open('wb') as stream:
        # Keep every corner and both path directions even when a denser
        # fit reports many more endpoints. The managed job still has its
        # own cap in addition to this bounded STA subprocess.
        subprocess.run(command, stdout=stream, stderr=subprocess.STDOUT, check=True, timeout=600)
    require(bindings(directory) == fit and a.sha(tool) == digest, 'fit or tool changed during review')
    receipt = {'bindings': fit, 'tool_sha256': digest, 'command': command,
               'reports_sha256': {name: a.sha(reports / name) for name in
                                  REPORTS | extras | ({SDRAM_REPORT} if 'sdram_constraints_sha256' in fit else set())}}
    (output / 'receipt.json').write_text(json.dumps(receipt, indent=2, sort_keys=True) + '\n')


def verify(directory, review):
    output = Path(review) / 'dreamcast-sidecar'
    reports = output / 'reports'
    receipt = json.loads((output / 'receipt.json').read_text())
    tool = receipt['command'][0]
    drc = (Path(directory) / 'combined/hps/project/output_files/golden_top.tq.drc.signoff.rpt').read_text()
    pvr = pvr_tension_endpoints(drc)
    trace_rows = trace_snapshot_rows(drc)
    trace_buses = [row[0] for row in trace_rows]
    require(receipt['bindings'] == bindings(directory) and a.sha(tool) == receipt['tool_sha256'] and
            receipt['command'] == signoff_command(tool, output / 'project-inputs/combined/hps/project', reports,
                                                  pvr, trace_buses),
            'fit, tool or command changed')
    aica_sdram = 'sdram_constraints_sha256' in receipt['bindings']
    names = REPORTS | ({SDRAM_REPORT} if aica_sdram else set())
    if needs_started_bits(trace_rows):
        names |= STARTED_REPORTS
    require({p.name for p in reports.iterdir()} == names and
            all(p.is_file() and not p.is_symlink() for p in reports.iterdir()) and
            receipt['reports_sha256'] == {name: a.sha(reports / name) for name in names}, 'changed fitted reports')
    gdrom = 'gdrom_reset_derivation_sha256' in receipt['bindings']
    loads, timing = review_reports(reports, gdrom)
    require(report_rows(reports, 'bank-b-ready.tsv', 2) == [[CAL_META, CAL_READY]],
            'Bank B calibration first stage does not feed exactly one second stage')
    mux_grants = verify_pvr_mux_cones(reports, pvr)
    c2_links = verify_pvr_c2_cones(reports, pvr)
    connections, trace_connections, owner_copy = verify_fitted_connections(reports, pvr, mux_grants, trace_buses)
    soft_reset = verify_soft_reset(reports, pvr)
    pvr_timing = verify_pvr_tension(reports, pvr, mux_grants, c2_links, connections, owner_copy, soft_reset)
    timestamp_worst = None
    if needs_started_bits(trace_rows):
        for tree in (Path(directory), output / 'project-inputs'):
            for name, digest in STARTED_SOURCES.items():
                verify_reviewed_source(tree / 'combined/hps/project', name, digest)
        timestamp_worst = verify_started_bits(reports)
    trace_aliases = verify_trace_aliases(reports)
    trace_timing = verify_trace_snapshot_buses(reports, trace_buses, trace_connections, timestamp_worst, trace_aliases)
    trace_sources = {source for source, _ in trace_connections}
    witnessed_sources = {}
    if trace_sources & {CONTROLLER_COPY, CONTROLLER_READY, TRACE_WRITE_SLOT}:
        witnessed_sources.update(EMIF_READY_SOURCES)
    if trace_sources & {CONTROLLER_READY, TRACE_WRITE_SLOT}:
        witnessed_sources.update(TRACE_WRITE_SOURCES)
    if trace_connections & REPLICATED_TRACE_CONNECTIONS:
        witnessed_sources.update(EMIF_READY_SOURCES | TRACE_WRITE_SOURCES | REPLICATED_TRACE_SOURCES)
    if (PVR_TRANSFER_STATE, '-from', AICA_PVR_VALID) in connections:
        witnessed_sources.update(AICA_VALID_SOURCES)
    capture_sources = set()
    for pair, route in PVR_CAPTURE_ROUTES.items():
        source, sink = pair
        direction = PVR_CONNECTIONS[pair]
        link = (source, direction, sink) if direction == '-from' else (sink, direction, source)
        if link in connections:
            capture_sources.update(PVR_CAPTURE_SOURCES.items())
            capture_sources.update(PVR_CAPTURE_ROUTE_SOURCES[route].items())
    for tree in (Path(directory), output / 'project-inputs'):
        for name, digest in witnessed_sources.items():
            verify_reviewed_source(tree / 'combined/hps/project', name, digest)
        # A capture witness can never replace an older source requirement.
        for name, digest in sorted(capture_sources):
            verify_reviewed_source(tree / 'combined/hps/project', name, digest)
        if trace_aliases:
            for name, digest in TRACE_ALIAS_SOURCES.items():
                verify_reviewed_source(tree / 'combined/hps/project', name, digest)
        if soft_reset:
            for name, digest in SOFT_RESET_SOURCES.items():
                verify_reviewed_source(tree / 'combined/hps/project', name, digest)
    findings = review_findings(drc, loads, pvr_timing)
    if trace_rows:
        findings.append({'id': 'FLP-40006', 'violations': len(trace_rows), 'basis': POLICY, 'rows': trace_rows})
    return {'policy': POLICY, 'receipt_sha256': a.sha(output / 'receipt.json'),
            'reset_rows': reset_rows(drc, aica_sdram), 'findings': findings,
            'worst_slack_ns': timing, 'pvr_tension_worst_slack_ns': pvr_timing,
            **({'render_trace_snapshot_worst_slack_ns': trace_timing} if trace_rows else {}),
            **({'aica_sdram_worst_slack_ns': sdram_timing(reports)} if aica_sdram else {})}
