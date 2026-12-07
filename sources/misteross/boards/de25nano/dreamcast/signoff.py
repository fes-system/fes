"""Source-bound review of the additional managed Dreamcast signoff rows."""

import json
from pathlib import Path
import re
import shutil
import subprocess

from boards.de25nano.scanout import async_inputs as a, machine_findings, video_outputs

HERE = Path(__file__).resolve().parent
POLICY = 'de25-dreamcast-sidecar-signoff-v11'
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
REPORTS = {'loads.tsv', 'paths.tsv', 'divider.tsv', 'gdrom-release-copy.tsv',
           'pvr-tension.tsv', 'pvr-mux-cones.tsv', 'pvr-c2-cones.tsv', 'bank-b-ready.tsv',
           'trace-snapshot-loads.tsv', 'trace-snapshot-timing.tsv', 'pvr-connection-cones.tsv', 'pvr-connection-timing.tsv', 'trace-address.tsv'}
SDRAM_REPORT = 'sdram-paths.tsv'
CAL_META = GUEST + 'calibration_sync[0]'
CAL_READY = GUEST + 'calibration_sync[1]'
PVR_CONSOLE = GUEST + 'console|'
PVR_MACHINE = PVR_CONSOLE + 'machine|'
TRACE_SCOPE = PVR_CONSOLE + 'gdrom|'
STARTED = TRACE_SCOPE + 'started'
STARTED_REPORT = 'started-bits.tsv'
STARTED_PEERS = 'started-peers.tsv'
FRAME_SCOPE = PVR_MACHINE + 'renderer.frame|'
STARTED_CONTEXT = FRAME_SCOPE + 'pending.isp_base[20]'
STARTED_GUARDS = {FRAME_SCOPE + name for name in ('init_pending', 'submit_context[0]', 'active_context[0]')} | {STARTED_CONTEXT}
# The frame context gates reset_lists, hence frame_begin and the timestamp
# capture enable. The compiled board wrapper that connects the two blocks
# is already pinned by bindings() for the selected profile.
STARTED_SOURCES = {
    'dreamcast/fes_holly_frame.sv': 'f4ff6de60595462b9bfada42eb83230e23d4caa3ed774f70b61369371cc058a3',
    'dreamcast/fes_sh4_bram_system.sv': '1dd726edc35541fd7f48fdd590ce34f9ff7e0cf19152cc274a5d67c7dfd460d2',
    'dreamcast/fes_dreamcast_gdrom.sv': '4249dab837a3a9283e7d5dfe6f35d2964e46e132ebd71a81b9e3f52e6444bc07',
}
TRACE_SNAPSHOT_BUSES = {
    TRACE_SCOPE + 'fb_sof1': ('fb_pending_sof', 25),
    TRACE_SCOPE + 'ta_region': ('ta_pending_region', 23),
    TRACE_SCOPE + 'started': ('retired_raster[1]', 32),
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
# The two adapter registers below have different roles. The aperture mux
# selects a byte layout, while the capture enable follows the granted DMA
# request and the renderer's completed write snoop.
PVR_APERTURE_MUX = PVR_CONSOLE + 'vram|word_address[22]~xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y16_N0_I34_dff'
PVR_ADDRESS_COPY = PVR_CONSOLE + 'vram|captured_address[13]~DUPLICATE'
PVR_CAPTURE_SOURCES = {
    PVR_APERTURE_MUX: {PVR_MACHINE + name for name in (
        'c2dma|destination[25]~BLOCK_INPUT_MUX_PASSTHROUGH_X59_Y18_N0_I64_dff',
        'c2dma|lmmode[0]~DUPLICATE', 'c2dma|lmmode[1]~C4_X58_Y18_N0_I3_dff',
        'renderer.port_bank[0]~BLOCK_INPUT_MUX_PASSTHROUGH_X59_Y18_N0_I68_dff')},
    PVR_ADDRESS_COPY: {PVR_MACHINE + name for name in (
        'c2dma|state.IDLE~DUPLICATE', 'c2dma|state.TRANSFER',
        'pvr_dma|state.TRANSFER', 'renderer.snoop_armed')},
}
PVR_CONNECTIONS = {
    **{(source, sink): '-from' for sink, sources in PVR_CAPTURE_SOURCES.items() for source in sorted(sources)},
    (PVR_MACHINE + 'c2dma|destination[11]~BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y16_N0_I76_dff', PVR_ROW_BIT): '-from',
    (PVR_MACHINE + 'renderer.framebuffer|write_address[11]~BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y16_N0_I9_dff',
     PVR_ROW_BIT): '-from',
    (PVR_SNOOP_MUX, PVR_MACHINE + 'renderer.snoop_armed'): '-from',
    (FABRIC_RELEASE, PVR_OWNER): '-to',
}

TRACE_DECODER = PVR_MACHINE + 'renderer.frame|decoder|state[0]'
CONTROLLER_META = GUEST + 'controller_sync[0]'
CONTROLLER_READY = GUEST + 'controller_sync[1]'
CONTROLLER_COPY = CONTROLLER_READY + '~DUPLICATE'
EMIF_LOCK = ARCH + 'lock_sync_inst|'
EMIF_META, EMIF_READY = EMIF_LOCK + 'dreg[0]', EMIF_LOCK + 'dreg[1]'
HOLLY_CLOCK_NODE = GUEST + 'fabric_pll|machine_pll|tennm_ph2_iopll~c1cntr_reg'
EMIF_READY_IP = 'dreamcast/ip/EMIF_Qsys/EMIF_Qsys_emif_ddr4a_0/emif_io96b_lpddr4_510/synth/'
EMIF_READY_SOURCES = {
    EMIF_READY_IP + 'io96b_0/io0_EMIF_Qsys_emif_ddr4a_0_emif_io96b_lpddr4_510_rplrc7y_io96b_top.sv':
        'c825d70bb8263a15802504eb6e17bbbbd999bb7688b288c578dbfeb8646ee1d0',
    EMIF_READY_IP + 'altera_std_synchronizer_nocut.v':
        '2426021d9930d3180478a304b76ec825efcc9c1984140dc5cf85e48e7164a9dd',
}
# Two routed register bits in the GD-ROM diagnostic recorder. The additional
# readiness paths require the physical address-bit and synchronous clear proof.
SHADOW_FB = TRACE_SCOPE + 'fb_sof1[11]'
SHADOW_TA = TRACE_SCOPE + 'ta_region[13]'
SHADOW_PAIRS = {(CAL_READY, SHADOW_FB), (CONTROLLER_COPY, SHADOW_FB), (CAL_READY, SHADOW_TA)}
SHADOW_CONFIG = PVR_MACHINE + 'pvr_config|'
SHADOW_SLOT = SHADOW_CONFIG + 'write_slot[6]'
SHADOW_ADDRESS = PVR_MACHINE + 'addr[8]~DUPLICATE'
SHADOW_ALIASES = tuple(SHADOW_SLOT + name for name in (
    '~BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y27_N0_I75_dff',
    '~BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y25_N0_I43_dff',
    '~BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y23_N0_I53_dff',
    '~C4_X49_Y25_N0_I30_dff'))
# Physical slot roots present on both shadow bits. D and ENA share ten
# inputs for bits 0..5. They differ on the remaining register branches.
SHADOW_SHARED_SLOTS = {SHADOW_CONFIG + 'write_slot' + suffix for suffix in (
    '[0]~C4_X54_Y23_N0_I8_dff', '[0]~DUPLICATE', '[1]', '[2]~DUPLICATE',
    '[3]~BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y27_N0_I9_dff', '[3]~C4_X52_Y23_N0_I15_dff',
    '[4]~BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y27_N0_I77_dff', '[4]~R4_X50_Y27_N0_I14_dff',
    '[5]~BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y25_N0_I46_dff', '[5]~C4_X51_Y23_N0_I36_dff')}
SHADOW_DATA_SLOTS = {SHADOW_CONFIG + 'write_slot' + suffix for suffix in (
    '[2]', '[3]~C4_X52_Y27_N0_I14_dff', '[4]~C4_X51_Y27_N0_I18_dff')}
SHADOW_ENABLE_SLOT5 = SHADOW_CONFIG + 'write_slot[5]~BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y23_N0_I52_dff'
SHADOW_ENABLE_SLOT4 = {
    SHADOW_FB: SHADOW_CONFIG + 'write_slot[4]~BLOCK_INPUT_MUX_PASSTHROUGH_X48_Y26_N0_I49_dff',
    SHADOW_TA: SHADOW_CONFIG + 'write_slot[4]~BLOCK_INPUT_MUX_PASSTHROUGH_X46_Y27_N0_I35_dff',
}
SHADOW_SOURCES = {
    'de25nano_dreamcast.sv': 'b70b5aaea8e05784f4aa6011693adaee542e096dd7ad7f222ebc6af888276ab8',
    'fes_de25_dreamcast_system.sv': '55c4b0adec8d2ee529809258412478f21d8ce4645910d614c6eca52c1ec340bd',
    'fes_dreamcast_gdrom.sv': '4249dab837a3a9283e7d5dfe6f35d2964e46e132ebd71a81b9e3f52e6444bc07',
    'fes_sh4_bram_system.sv': '1dd726edc35541fd7f48fdd590ce34f9ff7e0cf19152cc274a5d67c7dfd460d2',
    'fes_dreamcast_pvr_config.sv': 'fcca19f5f0a3b20593b5f8e5a55f81f40acd019dd0c97493e7422091a57577ed',
    'fes_dreamcast_loader.sv': '4e9f27c99cd25f3ff34312de47ff6733c79034ed9398521939f5fe27485c9113',
}
TRACE_CONNECTIONS = SHADOW_PAIRS | {
    (TRACE_DECODER, TRACE_SCOPE + 'started[25]'), (TRACE_DECODER, TRACE_SCOPE + 'started[26]'),
    (CAL_READY, TRACE_SCOPE + 'fb_sof1[22]'), (CONTROLLER_COPY, TRACE_SCOPE + 'fb_sof1[8]'),
    (CAL_READY, TRACE_SCOPE + 'ta_region[0]'), (CAL_READY, TRACE_SCOPE + 'ta_region[16]'),
}
# Extra same-clock timing is conditional on the corresponding guard actually
# being a reported peer. The asynchronous EMIF reset retains its separately
# checked recovery/removal paths.
GUARD_STAGES = {
    CAL_READY: ((CAL_META, CAL_READY),),
    CONTROLLER_COPY: ((EMIF_META, EMIF_READY), (EMIF_READY, CONTROLLER_META), (FABRIC_RELEASE, CONTROLLER_META),
                      (CONTROLLER_META, CONTROLLER_READY), (CONTROLLER_META, CONTROLLER_COPY)),
}

# The bridge reset controller, local clock-sense reset, and the clock
# crosser's reset-request handshake are generated by the same pinned IP.
# The calibration sequencer uses only the Bank B configuration bus.
# The registered full_load initializes the divider and captures its sign on a clock edge.
# VQ can select that same divider. Its mip/address/cache logic does not add
# asynchronous loads or change the full_load register's consumers.
SOURCES = {
    'dreamcast/clocks.sdc': 'a5683509e1f198a93f666a22e00365df8f312d29b5f597b929bda92aab1b60f4',
    'dreamcast/de25nano_dreamcast.sv': '80584fa03e794da7f43e40cb23b9dbd39577f6829f84016f55e4c3556fb1926d',
    'dreamcast/fes_de25_dreamcast_system.sv': '16ac9d45453d2eb79e588d17d56c9922f066c85eef395614219d613da2718f13',
    'dreamcast/axil_driver_calibration.sv': 'e859792d2200835ee81b01d05637f0d03eb7a1f8583b183d96cbe58bd22ffa0c',
    'dreamcast/fes_holly_texture.sv': '41d495ad6da691347f415a5de494539685839e88373160c5b0bf1d91b0eaaad3',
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
    'dreamcast/fes_de25_dreamcast_system.sv': '2dbcdf086c5a2cf3b63138334a0d51aa16df23c7dff206e75bb0d75f2526b9d9',
}

NATIVE_AICA_WRAPPERS = {
    # AICA, its wave port and the diagnostic probes stay on the Holly clock.
    'dreamcast/fes_de25_dreamcast_system.sv': '86bd56a24cbe91b08a01c096ac17e29fdc634d875bee55f87f76c8967b813a58',
}
NATIVE_AICA_SOURCES = ('fes_aica_boot.sv', 'fes_aica_boot_io.sv', 'fes_aica_arm_boot.sv', 'fes_aica_mixer.sv')
SDRAM_WRAPPERS = {
    'dreamcast/de25nano_dreamcast.sv': 'b70b5aaea8e05784f4aa6011693adaee542e096dd7ad7f222ebc6af888276ab8',
    'dreamcast/fes_de25_dreamcast_system.sv': 'fc00d09aca32fcc052c915538e365f90fd2f2f2113e4741425c188d50f6f3e69',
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
    'dreamcast/fes_de25_dreamcast_system.sv': '2ed98da736b51ac3c16e6e7af3ec968213246ac42f11e13f4c4e736b5ae693f9',
}
WIP_AICA_WRAPPERS = {
    False: {'dreamcast/fes_de25_dreamcast_system.sv':
            '7f4d3806306767bc3f15aa8436cfe387adb34df264969318174ba37234aa868d'},
    True: {'dreamcast/fes_de25_dreamcast_system.sv':
           '55c4b0adec8d2ee529809258412478f21d8ce4645910d614c6eca52c1ec340bd'},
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
                   if row[0] == CHANNEL_OWNER_COPY or PVR_TENSION_NAME.fullmatch(row[0]) or PVR_LOCAL_ADVISORY.fullmatch(row[0])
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


def verify_started_bits(reports, connections=()):
    # The advisory counts a subset of the 32 registers already proved by
    # verify_trace_snapshot_buses. Authenticate the individual data paths
    # and the worst paths in each direction, at every corner, in addition.
    counters = {f'{TRACE_SCOPE}ticks[{i}]' for i in range(32)}
    guards = {(f'{STARTED}[{i}]', guard) for i in range(32) for guard in STARTED_GUARDS}
    lineage = {}
    data_inputs = {}
    for role, original, peer in report_rows(reports, STARTED_PEERS, 3):
        if role == 'guard':
            require((original, peer) in guards, 'unexpected or repeated timestamp context guard')
            guards.remove((original, peer))
            continue
        require(original in counters, 'unexpected timestamp source')
        if role == 'data':
            require(original not in data_inputs and peer in (original, original + '~DUPLICATE'),
                    'missing or ambiguous timestamp counter source')
            data_inputs[original] = peer
        else:
            members = lineage.setdefault((original, role), set())
            require(role in ('original', 'family') and peer not in members and
                    peer in (original, original + '~DUPLICATE'), 'invalid timestamp lineage')
            members.add(peer)
    require(not guards and data_inputs.keys() == counters, 'incomplete timestamp context or data-source inventory')
    for name in counters:
        require(lineage.get((name, 'original')) == {name} and name in lineage.get((name, 'family'), set()),
                'missing or ambiguous original timestamp register')
    for name, physical in data_inputs.items():
        require(physical in lineage[name, 'family'], 'timestamp source lacks fitted duplication provenance')
    bit_paths = {}
    worst_paths = {}
    pending = {(model, str(i), role, kind) for model in video_outputs.MODELS for i in range(32)
               for role in ('data-in', 'data-out', 'context-in', 'worst-in', 'worst-out') for kind in ('setup', 'hold')}
    for model, bit, role, kind, source, sink, pin, slack, launch, latch in report_rows(reports, STARTED_REPORT, 10):
        key = model, bit, role, kind
        require(key in pending and launch == latch == BUS, 'duplicate, unexpected or wrongly clocked timestamp bit path')
        pending.remove(key)
        stage = f'{STARTED}[{bit}]'
        counter = f'{TRACE_SCOPE}ticks[{bit}]'
        retired = f'{TRACE_SCOPE}retired_raster[1][{bit}]'
        data_in = (source, sink, pin) == (data_inputs[counter], stage, 'd')
        context_in = (source, sink, pin) == (STARTED_CONTEXT, stage, 'ena')
        if role == 'worst-in':
            paired = sink == stage and (source, sink) in TRACE_CONNECTIONS and (source, sink) in connections
            expected = data_in or context_in or paired
        elif role == 'data-in':
            expected = data_in
        elif role == 'context-in':
            expected = context_in
        else:
            expected = (source, sink, pin) == (stage, retired, '-')
        require(expected, 'unexpected timestamp bit endpoints')
        value = a.number(slack, 'timestamp bit ' + kind)
        bit_paths.setdefault((model, bit, kind), {})[role] = (value, source, sink, pin)
        if role in ('worst-in', 'worst-out'):
            direction = '-to' if role == 'worst-in' else '-from'
            worst_paths.setdefault((model, direction, kind), []).append((value, source, sink))
    require(not pending, 'incomplete individual timestamp bit timing')
    for roles in bit_paths.values():
        require(roles['worst-out'] == roles['data-out'], 'retired timestamp differs from its only timed load')
        worst = roles['worst-in']
        for directed in (roles['data-in'], roles['context-in']):
            require(worst[0] <= directed[0] and (worst[1:] != directed[1:] or worst == directed),
                    'timestamp worst input disagrees with directed paths')
    # A whole-bus worst path must also be the worst for its bit. Quartus
    # may pick any endpoint tied for the reported minimum.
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


def verify_trace_snapshot_buses(reports, buses, connections=(), timestamp_worst=None):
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
        if bus == STARTED and timestamp_worst is not None:
            require((corner, direction, kind, source, sink, value) in timestamp_worst,
                    'timestamp bus differs from individual bit minimum or endpoints')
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
    else:
        require(guard == CONTROLLER_COPY and neighbors.get((EMIF_META, 'IN')) == fixed | {EMIF_LOCK + 'din_s1'} and
                neighbors.get((EMIF_META, 'OUT')) == {EMIF_READY} and neighbors.get((EMIF_READY, 'IN')) == fixed | {EMIF_META}
                and neighbors.get((CONTROLLER_META, 'IN')) == fixed | {EMIF_READY} and
                neighbors.get((CONTROLLER_META, 'OUT')) == {CONTROLLER_READY, CONTROLLER_COPY} and
                neighbors.get((CONTROLLER_READY, 'IN')) == neighbors.get((CONTROLLER_COPY, 'IN')) == fixed | {CONTROLLER_META},
                'changed EMIF or controller-ready synchronizer')


def verify_shadow_roles(reports, guards):
    # A logical write_slot[6] register does not survive this fit. Its four
    # physical branches all take the same address[8] output through the
    # D/Q bypass of one slot cell. Check this before accepting any branch.
    cells = {}
    roots = {}
    arrivals = {}
    for line in (reports / 'trace-address.tsv').read_text().splitlines():
        fields = line.split('\t')
        if len(fields) == 3 and fields[0] == 'cell':
            _, node, atom = fields
            require(node not in cells, 'duplicate trace address cell')
            cells[node] = atom
        elif len(fields) == 4 and fields[0] == 'root':
            _, node, pin, peer = fields
            group = roots.setdefault((node, pin), set())
            require(peer and peer not in group, 'duplicate or empty trace address pin source')
            group.add(peer)
        else:
            require(len(fields) == 9 and fields[0] == 'path', 'malformed trace address evidence')
            _, model, kind, src, dst, slack, launch, latch, points = fields
            key = model, kind, src, dst
            require(launch == latch == BUS and key not in arrivals, 'unexpected trace address clock or duplicate path')
            arrivals[key] = (points.split(';'), a.number(slack, 'trace address ' + kind))
    targets = {sink for _, sink in guards}
    aliases = set(SHADOW_ALIASES) if targets else set()
    require(cells == {node: 'tennm_ff' for node in targets} | {node: 'tennm_ff_hipi' for node in aliases},
            'changed routed trace address cells')
    controls = {FABRIC_RELEASE, CAL_READY, CONTROLLER_COPY, PVR_CONSOLE + 'boot_loader|running'}
    writes = controls | {SHADOW_ADDRESS, PVR_MACHINE + 'external_memory.request_state.SEND'} | {
        PVR_MACHINE + f'wstrb[{n}]' for n in range(4)}
    pin_keys = {(node, pin) for node in aliases for pin in ('clk', 'd')} | {
        (node, pin) for node in targets for pin in ('clk', 'd', 'ena', 'sclr')}
    require(set(roots) == pin_keys and all(roots[n, 'clk'] == {HOLLY_CLOCK_NODE} for n in cells) and
            all(roots[n, 'd'] == writes for n in aliases), 'changed trace address clock, data bit or write strobes')
    routes = {(SHADOW_ADDRESS, alias): ('d', 'd') for alias in aliases}
    for target in targets:
        bit = target[target.rindex('['):]
        payload = SHADOW_CONFIG + 'write_data' + bit
        bus = target[:target.rindex('[')]
        pending = TRACE_SCOPE + TRACE_SNAPSHOT_BUSES[bus][0] + bit
        require(roots[target, 'sclr'] == controls, 'changed synchronous clear of trace address bit')
        # Trace the whole slot decode and strobe as well as the mask's bit 31.
        # Only D receives the address payload. Only ENA takes render_pending.
        common = controls | SHADOW_SHARED_SLOTS | {SHADOW_CONFIG + 'write_pending', SHADOW_CONFIG + 'write_data[31]'}
        data = common | SHADOW_DATA_SLOTS | {payload, SHADOW_ALIASES[0], SHADOW_ALIASES[1], SHADOW_ALIASES[3]}
        enable = common | set(SHADOW_ALIASES[:3]) | {
            SHADOW_CONFIG + 'render_pending', SHADOW_ENABLE_SLOT5, SHADOW_ENABLE_SLOT4[target]}
        require(roots[target, 'd'] == data and roots[target, 'ena'] == enable,
                'changed fitted write-slot, mask or payload cone')
        guard_pins = ('d', 'ena') if target == SHADOW_FB else ('ena', 'd')
        routes.update({(source, target): guard_pins for source, sink in guards if sink == target})
        routes.update({(alias, target): pins for alias, pins in
                       zip(SHADOW_ALIASES, (guard_pins, guard_pins, ('ena', 'ena'), ('d', 'd')))})
        routes[payload, target] = routes[target, pending] = ('d', 'd')
    observed = {}
    for (source, sink), pins in routes.items():
        for model in video_outputs.MODELS:
            for kind, pin in zip(('setup', 'hold'), pins):
                key = model, kind, source, sink
                require(key in arrivals, 'missing directed trace address timing')
                points, slack = arrivals.pop(key)
                require(points[:2] == [source, source + '|q'] and points[-2:] == [sink + '|' + pin, sink],
                        'wrong trace address source or arrival pin')
                if source == SHADOW_ADDRESS:
                    require(points[2:-2] == [SHADOW_SLOT + '~.comb|d', SHADOW_SLOT + '~.comb|q'],
                            'write_slot branch does not carry the same bus address bit')
                elif sink in targets and pin == 'd' and source not in aliases:
                    bit = sink[sink.rindex('['):]
                    require(SHADOW_CONFIG + 'render_data' + bit + '|combout' in points,
                            'shadow D does not receive the masked software address bit')
                if (source, sink) in guards:
                    observed[key] = slack
    require(not arrivals, 'unused directed trace address timing')
    return observed


def verify_trace_connection(neighbors, source, sink, proved_guards=()):
    inputs = neighbors[sink, 'IN']
    bus, _, bit = sink.rpartition('[')
    destination = TRACE_SCOPE + TRACE_SNAPSHOT_BUSES[bus][0] + '[' + bit
    require(neighbors.get((sink, 'OUT')) == {destination}, 'trace bit feeds a different load')
    slot = set(SHADOW_ALIASES) if (source, sink) in proved_guards else {PVR_MACHINE + 'pvr_config|write_slot[6]'}
    require(slot | {HOLLY_CLOCK_NODE, FABRIC_RELEASE, CAL_READY, CONTROLLER_COPY,
                    PVR_CONSOLE + 'boot_loader|running'} <= inputs, 'trace bit lacks the fitted clock, run and write guards')
    if source == TRACE_DECODER:
        # TA decoder availability gates raster begin. The probe still samples
        # the matching free-running counter bit when the frame actually begins.
        tick = TRACE_SCOPE + 'ticks[' + bit + ('~DUPLICATE' if bit == '25]' else '')
        require(tick in inputs, 'decoder path lacks matching timestamp data')
    else:
        # Readiness gates the guest's registered write strobe. Data must come
        # from the same software register bit, through the decoded write slot.
        require(PVR_MACHINE + 'pvr_config|write_data[' + bit in inputs, 'guest-ready path lacks matching address data')
        verify_trace_guard(neighbors, source)


def verify_fitted_connections(reports, endpoints, mux_grants, trace_buses=()):
    # Pair timing covers only the named PVR or trace connection and its required
    # synchronizer stages. Other registers sharing a fanout are not eligible.
    timed = {}
    links, trace_pairs = set(), set()
    stage_pairs = {pair for stages in GUARD_STAGES.values() for pair in stages}
    for line in (reports / 'pvr-connection-timing.tsv').read_text().splitlines():
        row = line.split('\t')
        require(len(row) == 7, 'malformed exact PVR connection timing')
        corner, kind, source, sink, slack, launch, latch = row
        pair = source, sink
        require(corner in video_outputs.MODELS and kind in ('setup', 'hold') and launch == latch == BUS,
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
        a.number(slack, 'exact PVR connection ' + kind)
    expected = {(c, k) for c in video_outputs.MODELS for k in ('setup', 'hold')}
    require(all(checks == expected for checks in timed.values()), 'incomplete exact PVR connection timing')

    required_stages = {pair for source, _ in trace_pairs for pair in GUARD_STAGES.get(source, ())}
    require(stage_pairs.intersection(timed) == required_stages, 'incomplete or unused guard stage timing')
    terminals = {node for pair in timed for node in pair}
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
    guards = trace_pairs & SHADOW_PAIRS
    if guards or (reports / 'trace-address.tsv').exists():
        arrivals = verify_shadow_roles(reports, guards)
        for row in (reports / 'trace-snapshot-timing.tsv').read_text().splitlines() if guards else ():
            corner, _, direction, kind, source, sink, slack, _, _ = row.split('\t')
            if (source, sink) in guards:
                require(direction == '-to' and arrivals[corner, kind, source, sink] == a.number(slack, 'trace snapshot'),
                        'trace address worst path differs from its independent timing')
    for source, sink in timed:
        inputs = neighbors.get((sink, 'IN'), set())
        outputs = neighbors.get((source, 'OUT'), set())
        require(source in inputs and sink in outputs, 'missing directed connection in the fitted PVR cones')
        if (source, sink) in stage_pairs:
            continue
        if (source, sink) in trace_pairs:
            verify_trace_connection(neighbors, source, sink, guards)
        elif sink == PVR_ROW_BIT:
            # Both client addresses reach the shared PVR bus. Only a granted
            # framebuffer burst captures its address in row_group.
            grants = {p.partition('~')[0] for p in inputs if pvr_mux_grant(p)}
            row_sources = {start for start, end in PVR_CONNECTIONS if end == sink}
            require(row_sources <= inputs and
                    all(PVR_MACHINE + 'renderer.select_' + client in grants for client in ('direct', 'writer')) and
                    PVR_CONSOLE + 'vram|captured_address[12]' in neighbors.get((sink, 'OUT'), set()),
                    'missing fitted burst address path or client grant')
        elif sink in PVR_CAPTURE_SOURCES:
            # LMMODE[destination[25]] or port_bank[0] supplies address[24],
            # selecting linear/interleaved layout. Transfer valid and the
            # write snoop gate capture. Both address bits reach the RAM cache
            # tag and the guest side of the AXI read arbiter.
            grants = {p.partition('~')[0] for p in inputs if pvr_mux_grant(p)}
            bit = '22' if sink == PVR_APERTURE_MUX else '13'
            captured = PVR_CONSOLE + 'vram|captured_address[' + bit + ']'
            loads = neighbors.get((sink, 'OUT'), set())
            require(PVR_CAPTURE_SOURCES[sink] <= inputs and HOLLY_CLOCK_NODE in inputs and
                    {PVR_MACHINE + 'renderer.select_direct', PVR_MACHINE + 'renderer.select_port'} <= grants and
                    {GUEST + 'video_read_port|address[' + bit + ']', PVR_CONSOLE + 'vram|ram_line_tag[' + bit + ']'} <= loads,
                    'incomplete fitted VRAM grant, capture or read address cone')
            if sink == PVR_APERTURE_MUX:
                require(captured + '~.comb' in loads, 'VRAM aperture mux lacks its same-bit address capture')
            else:
                require(captured in inputs and PVR_CONSOLE + 'vram|state.IDLE' in inputs,
                        'VRAM capture copy lacks its original address or idle guard')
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


def verify_pvr_tension(reports, endpoints, mux_grants=None, c2_links=(), connections=(), owner_copy=False):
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
        require(same_bus or timed_issue, 'unexpected PVR bus clock pair')
        peer = sink if direction == '-from' else source
        link = target, direction, peer
        proved_connection = link in connections and PVR_CONNECTIONS.get((source, sink)) == direction
        if proved_connection:
            require(same_bus, 'reviewed PVR connection leaves the Holly clock')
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
            pairs.extend((target, source, sink, 'none'))
    for source, sink in sorted(TRACE_CONNECTIONS):
        bus = sink.rpartition('[')[0]
        if bus in trace_buses:
            stages = ' '.join(node for pair in GUARD_STAGES.get(source, ()) for node in pair)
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
    extra = {STARTED_REPORT, STARTED_PEERS} if needs_started_bits(trace_rows) else set()
    if extra:
        (reports / STARTED_REPORT).touch(exist_ok=False)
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
                                  REPORTS | extra | ({SDRAM_REPORT} if 'sdram_constraints_sha256' in fit else set())}}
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
        names = names | {STARTED_REPORT, STARTED_PEERS}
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
    pvr_timing = verify_pvr_tension(reports, pvr, mux_grants, c2_links, connections, owner_copy)
    timestamp_worst = None
    if needs_started_bits(trace_rows):
        for tree in (Path(directory), output / 'project-inputs'):
            for name, digest in STARTED_SOURCES.items():
                verify_reviewed_source(tree / 'combined/hps/project', name, digest)
        timestamp_worst = verify_started_bits(reports, trace_connections)
    trace_timing = verify_trace_snapshot_buses(reports, trace_buses, trace_connections, timestamp_worst)
    if trace_connections & SHADOW_PAIRS:
        for tree in (Path(directory), output / 'project-inputs'):
            for name, digest in SHADOW_SOURCES.items():
                verify_reviewed_source(tree / 'combined/hps/project', 'dreamcast/' + name, digest)
    if any(source == CONTROLLER_COPY for source, _ in trace_connections):
        for tree in (Path(directory), output / 'project-inputs'):
            for name, digest in EMIF_READY_SOURCES.items():
                verify_reviewed_source(tree / 'combined/hps/project', name, digest)
    findings = review_findings(drc, loads, pvr_timing)
    if trace_rows:
        findings.append({'id': 'FLP-40006', 'violations': len(trace_rows), 'basis': POLICY, 'rows': trace_rows})
    return {'policy': POLICY, 'receipt_sha256': a.sha(output / 'receipt.json'),
            'reset_rows': reset_rows(drc, aica_sdram), 'findings': findings,
            'worst_slack_ns': timing, 'pvr_tension_worst_slack_ns': pvr_timing,
            **({'render_trace_snapshot_worst_slack_ns': trace_timing} if trace_rows else {}),
            **({'aica_sdram_worst_slack_ns': sdram_timing(reports)} if aica_sdram else {})}
