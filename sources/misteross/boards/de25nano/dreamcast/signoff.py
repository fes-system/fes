"""Source-bound review of the additional managed Dreamcast signoff rows."""

import hashlib
import json
from pathlib import Path
import re
import shutil
import subprocess

from boards.de25nano.dreamcast import (
    audio, audio_signoff, build, wet_pvr_reset, wet_reset, wet_routes_signoff, wet_sdram,
)
from boards.de25nano.package.export_core_package import encode_build_record
from boards.de25nano.scanout import async_inputs as a, machine_findings, video_outputs

HERE = Path(__file__).resolve().parent
POLICY = 'de25-dreamcast-sidecar-signoff-v11'
RECIPE = 'boards/de25nano/dreamcast/managed.py'
WET_WIP_KEY = 'dreamcast_wet_wip_profile'
WET_WIP_PROFILE = 'de25-wet-wip-v1'
WET_WIP_SEED = 4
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
           'trace-snapshot-loads.tsv', 'trace-snapshot-timing.tsv', 'pvr-connection-cones.tsv', 'pvr-connection-timing.tsv'}
SDRAM_REPORT = 'sdram-paths.tsv'
CAL_META = GUEST + 'calibration_sync[0]'
CAL_READY = GUEST + 'calibration_sync[1]'
PVR_CONSOLE = GUEST + 'console|'
PVR_MACHINE = PVR_CONSOLE + 'machine|'
TRACE_SCOPE = PVR_CONSOLE + 'gdrom|'
TRACE_SNAPSHOT_BUSES = {
    TRACE_SCOPE + 'fb_sof1': ('fb_pending_sof', 25),
    TRACE_SCOPE + 'ta_region': ('ta_pending_region', 23),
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
WAVE_RELEASE = GUEST + 'wave_reset|sync_regs[1]'
WAVE_CLEAR_CLOCKS = {PVR_CONSOLE + f'wave_service|{bank}_rst[{bit}]': clock
                     for bank, clock in (('fab', BUS), ('sd', REF)) for bit in (0, 1)}
WAVE_CLEAR_REPORT = 'wet-fabric-clear.tsv'
PVR_TRANSFER_STATE = PVR_MACHINE + 'pvr_dma|state.TRANSFER'
AICA_PVR_VALID = TRACE_SCOPE + 'aica_trace|live_sample[112]'
VRAM_DONE = PVR_CONSOLE + 'vram|state.DONE'
AICA_SYSTEM_RVALID = TRACE_SCOPE + 'aica_trace|live_sample[107]'
AICA_SYSTEM_RVALID_HOST = TRACE_SCOPE + 'host_other_readdata[11]'
WET_PVR_CONNECTIONS = {(VRAM_DONE, AICA_SYSTEM_RVALID): '-from'}
PVR_CONNECTIONS = {
    (PVR_MACHINE + 'c2dma|destination[11]~BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y16_N0_I76_dff', PVR_ROW_BIT): '-from',
    (PVR_MACHINE + 'renderer.framebuffer|write_address[11]~BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y16_N0_I9_dff',
     PVR_ROW_BIT): '-from',
    (PVR_SNOOP_MUX, PVR_MACHINE + 'renderer.snoop_armed'): '-from',
    (FABRIC_RELEASE, PVR_OWNER): '-to',
    (PVR_TRANSFER_STATE, AICA_PVR_VALID): '-from',
}

PVR_CONFIG = PVR_MACHINE + 'pvr_config|'
TRACE_WRITE_SLOT = PVR_CONFIG + 'write_slot[4]'
RENDER_PENDING_COPY = PVR_CONFIG + 'render_pending~DUPLICATE'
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
# These sources implement the PVR word decode and GD-ROM captures in the
# single-controller-register fit. Both project copies must carry the reviewed
# bytes when that topology is used.
TRACE_WRITE_SOURCES = {
    'dreamcast/fes_dreamcast_pvr_config.sv': 'b1562d9a957266ef2280e2ed9045a0303999581a373d3d1631ca3e9275023e69',
    'dreamcast/fes_holly_frame.sv': '22d669267f8a10ce7d6b3742d2f98595639dadae2ba6767b762ef424b6610a29',
    'dreamcast/fes_sh4_bram_system.sv': 'a81baa92dd2b5981efa20569cf433518c9f8475433de293f0e0df27b0d975242',
    'dreamcast/fes_dreamcast_gdrom.sv': '0c0f1787aabeb70e8cf08a5b06e0f9378f4da25b8a238dcd6df06738d74fd0a7',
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
# The wet wrapper maps system_rvalid to trace flag 11. The ordinary
# VRAM-ready flag (bit 106) remains on its pre-existing review path.
AICA_SYSTEM_RVALID_SOURCES = {
    'dreamcast/fes_de25_dreamcast_system.sv': 'e010f63d828421da2d154b39923634ae83af6634cad5c5920a064fdfe3cd03f2',
    'dreamcast/fes_dreamcast_gdrom.sv': '4499256599c9f2510870f1a478d10c3f519c488ec28a27ff11de27841aac55fc',
    'dreamcast/fes_dreamcast_aica_trace.sv': AICA_VALID_SOURCES['dreamcast/fes_dreamcast_aica_trace.sv'],
    'dreamcast/fes_dreamcast_vram_axi.sv': 'a1a71fd69dc42e85ff8952ddf86b08f1834768d4d3cc6756d692afeb77eb5f67',
}
REPLICATED_TRACE_CONNECTIONS = {
    (CAL_READY, TRACE_SCOPE + 'fb_sof1[15]'), (CAL_READY, TRACE_SCOPE + 'ta_region[18]'),
    (CONTROLLER_READY, TRACE_SCOPE + 'fb_sof1[15]'),
}
# Reviewed complete register-to-register input cones, including the routed
# aliases of write-slot decode and frame-begin. Match the complete fitted
# enable and data inputs before accepting an alternate worst peer.
CAPTURE_INPUT_SHA256 = {
    TRACE_SCOPE + 'fb_sof1[15]': 'f07402de6c30899576081888676bb8d68246ff9469d221d288976a5b6ea9e036',
    TRACE_SCOPE + 'ta_region[18]': '099ab672d819753ddddfa781414bc319b946e798b0a3dc053787744053e66abb',
    AICA_PVR_VALID: 'd9ba3d30e6c61823405b46041c322342adfb89da658743c6c14598737711306f',
    # Exact a620 seed-4 native cone: D roots for stream reply + scalar
    # read-valid, and the complete GD-ROM command selector/enable cone.
    AICA_SYSTEM_RVALID: '97e389c04d1166bfb7e632f544613356e688d64efd60732966b7cdc35b6432cb',
    RENDER_PENDING_COPY: '2cdbb649da6b41105dbcf1065241bfc38f1143f7e2415f88dcdfdb711bd28d01',
}
TRACE_CONNECTIONS = {
    (CAL_READY, TRACE_SCOPE + 'fb_sof1[22]'), (CONTROLLER_COPY, TRACE_SCOPE + 'fb_sof1[8]'),
    (CAL_READY, TRACE_SCOPE + 'ta_region[0]'), (CAL_READY, TRACE_SCOPE + 'ta_region[16]'),
    (CONTROLLER_READY, TRACE_SCOPE + 'fb_sof1[0]'),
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
# VQ can select that same divider. The initial operands can skip exact
# leading digits before iteration, with the same full_load boundary.
# The Q13 adjustment runs in texture address generation after the
# divide. The fitted divider load inventory is still checked.
SOURCES = {
    'dreamcast/clocks.sdc': 'a5683509e1f198a93f666a22e00365df8f312d29b5f597b929bda92aab1b60f4',
    'dreamcast/de25nano_dreamcast.sv': '80584fa03e794da7f43e40cb23b9dbd39577f6829f84016f55e4c3556fb1926d',
    'dreamcast/fes_de25_dreamcast_system.sv': '48d088db6841a9163565f0ec8c68e218fe60623c75e033fbd396366514ba9f10',
    'dreamcast/axil_driver_calibration.sv': 'e859792d2200835ee81b01d05637f0d03eb7a1f8583b183d96cbe58bd22ffa0c',
    'dreamcast/fes_holly_texture.sv': '3b0e0714ee74a559ba0cb4e0f6657c4b22f2c27fe46c461bb0a61aaa20ec158e',
    'dreamcast/fes_holly_texture_cache.sv': '2352c78caed5c29c8ec492b6db4b7b23f75d7d9717bf66b87d664b519406a9cf',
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
    'dreamcast/fes_de25_dreamcast_system.sv': '5fe2def29147c5c7d74a5bd7afb77a1df6c1e1df34a9b9e9d3605f0e12f97485',
}

NATIVE_AICA_WRAPPERS = {
    # AICA, its wave port and the diagnostic probes stay on the Holly clock.
    'dreamcast/fes_de25_dreamcast_system.sv': 'e332118fb5fc763231da28e1a19bd94962ad7e5fa1f4f37afd8c756dd6666710',
}
NATIVE_AICA_SOURCES = ('fes_aica_boot.sv', 'fes_aica_boot_io.sv', 'fes_aica_arm_boot.sv', 'fes_aica_mixer.sv')
SDRAM_WRAPPERS = {
    'dreamcast/de25nano_dreamcast.sv': 'b70b5aaea8e05784f4aa6011693adaee542e096dd7ad7f222ebc6af888276ab8',
    'dreamcast/fes_de25_dreamcast_system.sv': '723c50cf408a90f46e4d819874833ad8f34b0313a8b3f588437a0a1ad9eccde3',
}
SDRAM_RESET = GUEST + 'wave_reset|sync_regs[0]'
SDRAM_BRIDGE = GUEST + 'console|wave_memory|'
SDRAM_PLL = GUEST + 'fabric_pll|machine_pll|tennm_ph2_iopll~pll_ctrl_reg'
WET_LOCK_HEAD = GUEST + 'guest_audio|lock_source[0]'
WET_LOCK_PLL = GUEST + 'guest_audio|audio_clock|iopll_0|tennm_ph2_iopll~pll_ctrl_reg'

LIVE_VIDEO_WRAPPERS = {
    'dreamcast/de25nano_dreamcast.sv': 'fb4c773e32ffefd72c53bc1b05783d59ad0f0d190ac2e335a641573ba053001a',
}

# WIP puts firmware open/readback and guest HOLD/RUN on the existing Holly
# clock, behind the same Avalon bridge. Its separate wrapper retains the
# diagnostic JTAG path until the runtime claims the firmware loader.
# The native-AICA wrappers connect only unused PCM outputs. The dry mixer
# remains disabled in these compiled profiles.
WIP_WRAPPERS = {
    'dreamcast/fes_de25_dreamcast_system.sv': 'd78432e9136625896801c868ee7de4831ebf1ff14b029c124ec35b8e6774df6d',
}
WIP_AICA_WRAPPERS = {
    False: {'dreamcast/fes_de25_dreamcast_system.sv':
            '8399ef43b96a296c49df5d11cb16597d4dbe3dddfdd3e9fe41d6f7ee929950e8'},
    True: {'dreamcast/fes_de25_dreamcast_system.sv':
           '251efbb1d2e98bba57337fcdabb9766ce311ef6d9a9828db349aa48adfa3423f'},
}

# Prepared by the canonical managed audio generator with the locked Terasic
# archive. Includes the sole managed-shell HDMI output ownership switch;
# the two derived guest wrappers and PLL are profile-specific byte seals.
AICA_AUDIO_WRAPPERS = {
    'golden_top.v': '3f39a5420ac6f13dee9cb4639fe9c1c7ea63d672368c60f8e5126bedec70da6a',
    'dreamcast/de25nano_dreamcast.sv': '13924e781852bd0f616945d3dacb2e7bc700a821961f3d8949230c1ec6d0fa08',
    'dreamcast/fes_de25_dreamcast_system.sv': 'f923cccef094673ca3bf55624a080cbf2f388e172606f60901e0fada4232349f',
    'dreamcast/av_pll.ip': 'cb8aa1bb3910b7b50d86c25c4980a8be7267715c9505e727648056b6b0f28179',
}
AICA_AUDIO_INPUTS = {
    'dreamcast/fes_dreamcast_audio.sv': 'boards/de25nano/dreamcast/fes_dreamcast_audio.sv',
    'dreamcast/fes_dreamcast_audio_rate.sv': 'boards/de25nano/dreamcast/fes_dreamcast_audio_rate.sv',
    'dreamcast/fes_audio_i2s.v': 'cores/fes-common/rtl/fes_audio_i2s.v',
    'dreamcast/aica-audio-cdc.sdc': 'boards/de25nano/dreamcast/aica-audio-cdc.sdc',
}
AICA_AUDIO_QSF = {
    'golden_top.v': 'VERILOG_FILE',
    'dreamcast/de25nano_dreamcast.sv': 'SYSTEMVERILOG_FILE',
    'dreamcast/fes_de25_dreamcast_system.sv': 'SYSTEMVERILOG_FILE',
    'dreamcast/av_pll.ip': 'IP_FILE',
    'dreamcast/fes_dreamcast_audio.sv': 'SYSTEMVERILOG_FILE',
    'dreamcast/fes_dreamcast_audio_rate.sv': 'SYSTEMVERILOG_FILE',
    'dreamcast/fes_audio_i2s.v': 'VERILOG_FILE',
    'dreamcast/aica-audio-cdc.sdc': 'SDC_FILE',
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


def reset_rows(drc, aica_sdram=False, *, wet=False):
    _, rows = machine_findings.table(drc, 'RDC-50003')
    admitted = []
    for clock, count, heads, sources in ROWS:
        if aica_sdram and clock == REF:
            count, heads, sources = '3', heads | {SDRAM_RESET}, sources | {SDRAM_PLL}
        if wet and clock == BUS:
            count, heads, sources = '5', heads | {WET_LOCK_HEAD}, sources | {WET_LOCK_PLL}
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


def review_wet_fabric_clear(reports):
    roots, paths = {}, {}
    for line in (reports / WAVE_CLEAR_REPORT).read_text().splitlines():
        row = line.split('\t')
        require(len(row) == 9, 'invalid wet fabric clear witness row')
        role, target, clear, source, model, kind, launch, latch, delay = row
        require(target in WAVE_CLEAR_CLOCKS and clear in {target + '|clrn', target + '|aclr'},
                'unexpected wet fabric clear pin')
        if role == 'fanin':
            key = target, clear
            terms = roots.setdefault(key, set())
            require(not any((model, kind, launch, latch, delay)) and
                    source in {FABRIC_RELEASE, WAVE_RELEASE} and source not in terms,
                    'unexpected wet fabric clear root')
            terms.add(source)
        else:
            key = model, kind, target
            require(role == 'path' and model in video_outputs.MODELS and kind in ('recovery', 'removal') and
                    source == FABRIC_RELEASE and launch == BUS and latch == WAVE_CLEAR_CLOCKS[target] and key not in paths,
                    'unexpected exact-pin fabric reset timing row')
            paths[key] = (clear, a.number(delay, 'wet fabric clear ' + kind))
    if not roots and not paths:
        return {}
    selected = {target: clear for target, clear in roots}
    require(len(roots) == len(WAVE_CLEAR_CLOCKS) and selected.keys() == WAVE_CLEAR_CLOCKS.keys() and
            all(terms == {FABRIC_RELEASE, WAVE_RELEASE} for terms in roots.values()) and
            set(paths) == {(model, kind, target) for model in video_outputs.MODELS
                           for kind in ('recovery', 'removal') for target in WAVE_CLEAR_CLOCKS} and
            all(clear == selected[target] for (_, _, target), (clear, _) in paths.items()),
            'incomplete exact-pin wet fabric clear coverage')
    return {key: value for key, (_, value) in paths.items()}


def review_reports(reports, gdrom=False, *, wet=False, fabric_clear_copy_timing=None):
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
    wave_paths = review_wet_fabric_clear(reports) if wet else {}
    wave_clocks = dict(WAVE_CLEAR_CLOCKS)
    if fabric_clear_copy_timing is not None:
        expected = {(corner, kind) for corner in video_outputs.MODELS for kind in ('recovery', 'removal')}
        require(wet and set(fabric_clear_copy_timing) == {f'{corner}/{kind}' for corner, kind in expected},
                'incomplete authenticated fabric clear replica timing')
        wave_paths.update({(corner, kind, wet_reset.F_COPY):
                           a.number(fabric_clear_copy_timing[f'{corner}/{kind}'], 'fabric clear replica ' + kind)
                           for corner, kind in expected})
        wave_clocks[wet_reset.F_COPY] = BUS
    wave_seen = set()
    for model, name, kind, source, target, slack, launch, latch in report_rows(reports, 'paths.tsv', 8):
        key = model, name, kind, target
        require(model in video_outputs.MODELS and key not in seen, 'unexpected or duplicate timing path')
        if name == 'bank_b':
            require(kind in ('setup', 'hold') and (source, target) == (BANK_SOURCE, BANK_TARGET) and
                    launch == latch == BUS, 'unexpected Bank B hard-IP path')
        else:
            wave_key = model, kind, target
            wave_clear = name == 'fabric' and latch == wave_clocks.get(target) and wave_key in wave_paths
            require(name in RELEASES and kind in ('recovery', 'removal') and source == RELEASES[name][0] and
                    launch == RELEASES[name][2] and target in loads[name] and
                    (latch == launch or (name == 'hdmi_config' and latch == 'adv7513_config' and
                                         target.startswith('fes_video_inst|hdmi_config|')) or wave_clear),
                    'unexpected reset timing path')
            if wave_clear:
                require(a.number(slack, name + ' ' + kind) == wave_paths[wave_key],
                        'exact-pin and full fabric clear timing disagree')
                wave_seen.add(wave_key)
        seen.add(key)
        endpoints[name].add(target)
        value = a.number(slack, name + ' ' + kind)
        minimum[name, kind] = min(minimum.get((name, kind), value), value)
    expected = {(model, name, kind, target) for model in video_outputs.MODELS
                for name, targets in endpoints.items() for target in targets
                for kind in (('setup', 'hold') if name == 'bank_b' else ('recovery', 'removal'))}
    require(all(endpoints.values()) and seen == expected, 'incomplete per-corner reset or Bank B timing')
    require(wave_seen == set(wave_paths), 'unmatched physical fabric clear witnesses')
    fabric = endpoints['fabric'] - {target for _, _, target in wave_seen}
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


def trace_snapshot_rows(drc, *, wet=False):
    count = unwaived_violations(drc, 'FLP-40006')
    if not count:
        return []
    columns, rows = machine_findings.table(drc, 'FLP-40006')
    require(columns == ['Bus Name', 'Recommended Pipelining Stage Adjustment',
                        'Minimum Average Slack of One Bit Across Bus', 'Bus Width', 'Waived'] and
            len(rows) == count and all(len(row) == len(columns) for row in rows) and
            len({row[0] for row in rows}) == count, 'changed render trace snapshot bus finding inventory')
    if wet:
        rows, _ = wet_routes_signoff.split_flp_rows(drc)
    require(all(bus in TRACE_SNAPSHOT_BUSES and stages == '-1' and width == str(TRACE_SNAPSHOT_BUSES[bus][1]) and
                not waived and a.number(slack, 'render trace snapshot advisory') >= 0
                for bus, stages, slack, width, waived in rows), 'unexpected recoverable pipeline advisory')
    return rows


def trace_snapshot_input(source):
    return source == RELEASES['fabric'][0] or TRACE_ADDRESS_WRITE.fullmatch(source) is not None


def verify_trace_snapshot_buses(reports, buses, connections=()):
    # Each address bit may feed only its matching STARTRENDER snapshot.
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
        require(extra or (direction == '-from' and (bus, source, sink) in edges) or
                (direction == '-to' and (bus, sink) in roots and trace_snapshot_input(source)),
                'render trace snapshot bus path leaves its reviewed endpoints')
        value = a.number(slack, 'render trace snapshot ' + kind)
        require(value >= 0, 'negative render trace snapshot slack')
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
        verify_trace_guard(neighbors, CONTROLLER_READY)
        verify_trace_guard(neighbors, CAL_READY)
        return
    single_controller = source == CONTROLLER_READY
    controller = CONTROLLER_READY if single_controller else CONTROLLER_COPY
    require({HOLLY_CLOCK_NODE, FABRIC_RELEASE, CAL_READY, controller, PVR_CONSOLE + 'boot_loader|running',
             PVR_CONFIG + 'write_slot[6]'} <= inputs, 'trace bit lacks the fitted clock, run and write guards')
    if single_controller:
        verify_trace_guard(neighbors, CONTROLLER_READY)
        verify_trace_guard(neighbors, CAL_READY)
        require({PVR_CONFIG + 'write_pending', PVR_CONFIG + 'render_pending', TRACE_WRITE_SLOT} <= inputs,
                'trace bit lacks its registered PVR write decode')
    # Readiness gates the registered write strobe. The matching software
    # register bit must supply data through the decoded write slot.
    require(PVR_CONFIG + 'write_data[' + bit in inputs, 'guest-ready path lacks matching address data')
    if not single_controller:
        verify_trace_guard(neighbors, source)


def pvr_connections(wet):
    return PVR_CONNECTIONS | WET_PVR_CONNECTIONS if wet else PVR_CONNECTIONS


def verify_fitted_connections(reports, endpoints, mux_grants, trace_buses=(), *, wet=False):
    # Pair timing covers only the named PVR or trace connection and its required
    # synchronizer stages. Other registers sharing a fanout are not eligible.
    timed = {}
    links, trace_pairs = set(), set()
    stage_pairs = {pair for trace in TRACE_CONNECTIONS for pair in trace_stages(*trace)}
    pvr_pairs = pvr_connections(wet)
    for line in (reports / 'pvr-connection-timing.tsv').read_text().splitlines():
        row = line.split('\t')
        require(len(row) == 7, 'malformed exact PVR connection timing')
        corner, kind, source, sink, slack, launch, latch = row
        pair = source, sink
        require(corner in video_outputs.MODELS and kind in ('setup', 'hold') and launch == latch == BUS,
                'unreviewed fitted connection clock or corner')
        if pair in pvr_pairs:
            direction = pvr_pairs[pair]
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

    required_stages = {pair for trace in trace_pairs for pair in trace_stages(*trace)}
    replicated = trace_pairs & REPLICATED_TRACE_CONNECTIONS
    replicated_captures = {sink for _, sink in replicated}
    terminals = {node for pair in timed for node in pair}
    if replicated:
        terminals.add(RENDER_PENDING_COPY.removesuffix('~DUPLICATE'))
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
    for source, sink in timed:
        inputs = neighbors.get((sink, 'IN'), set())
        outputs = neighbors.get((source, 'OUT'), set())
        require(source in inputs and sink in outputs, 'missing directed connection in the fitted PVR cones')
        if (source, sink) in stage_pairs:
            continue
        if (source, sink) in trace_pairs:
            verify_trace_connection(neighbors, source, sink, replicated_captures)
        elif sink == AICA_PVR_VALID:
            # The live G2 trace samples PVR valid at bit 112. That bit feeds
            # only bit 16 of the GD-ROM host's diagnostic read port.
            verify_capture_inputs(neighbors, sink)
            require(neighbors.get((sink, 'OUT')) == {TRACE_SCOPE + 'host_readdata[16]'},
                    'AICA PVR-valid sample feeds a different load')
        elif sink == AICA_SYSTEM_RVALID:
            # Streamed reply valid reads from DONE through stream_taken,
            # ORed with registered single_rvalid. The fitted sample must
            # retain the full data/enable cone and feed only its host bit.
            verify_capture_inputs(neighbors, sink)
            require(neighbors.get((sink, 'OUT')) == {AICA_SYSTEM_RVALID_HOST},
                    'system read-valid sample feeds a non-diagnostic load')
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


def verify_pvr_tension(reports, endpoints, mux_grants=None, c2_links=(), connections=(), owner_copy=False, *, wet=False):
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
    pvr_pairs = pvr_connections(wet)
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
        proved_connection = link in connections and pvr_pairs.get((source, sink)) == direction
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


def review_findings(drc, loads, pvr_endpoints, *, wet_endpoints=()):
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
                        row[0] in pvr_endpoints or row[0] in wet_endpoints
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


AICA_WET_WRAPPERS = {
    # Generated wrapper with the selected G2/PCM/ARM and wave service wiring.
    'dreamcast/fes_de25_dreamcast_system.sv': 'e010f63d828421da2d154b39923634ae83af6634cad5c5920a064fdfe3cd03f2',
    'dreamcast/fes_holly_texture.sv': build.holly_gouraud.SAMPLER_SHA256,
}


def reviewed_sources(gdrom, live_video, wip=False, *, native_aica=False, aica_sdram=False, aica_audio=False,
                     wet=False):
    require(not aica_audio or all((gdrom, live_video, wip, native_aica, aica_sdram)),
            'AICA audio only applies to the managed live Dreamcast SDRAM profile')
    return (SOURCES | (GDROM_WRAPPERS if gdrom else {}) | (LIVE_VIDEO_WRAPPERS if live_video else {}) |
            (WIP_WRAPPERS if wip else {}) | (NATIVE_AICA_WRAPPERS if native_aica else {}) |
            (SDRAM_WRAPPERS if aica_sdram else {}) |
            (WIP_AICA_WRAPPERS[aica_sdram] if wip and native_aica else {}) |
            (AICA_AUDIO_WRAPPERS if aica_audio else {}) | (AICA_WET_WRAPPERS if wet else {}))


def verify_reviewed_source(project, name, expected):
    path = project / name
    require(path.is_file() and not path.is_symlink() and a.sha(path) == expected,
            'reviewed compiled source changed: ' + name)


def record_wet_profile(record):
    p = record['parameters']
    if WET_WIP_KEY not in p:
        return False
    selected = {
        WET_WIP_KEY: WET_WIP_PROFILE, 'seed': WET_WIP_SEED, 'cpu_clock_hz': 200_000_000,
        'holly_clock_hz': 100_000_000, 'dreamcast_aica_wet_dsp': 'experimental-g2-wet-v1',
        'dreamcast_aica_wave_service': 'experimental-open-dma-v1',
        'dreamcast_gdrom_snapshot_storage': build.GDROM_SNAPSHOT_STORAGE,
        'dreamcast_scanout_reset': 'first-lock-split-v1',
        'dreamcast_response_fifo': 'dreamcast-scanout-response-m20k-v1',
        'dreamcast_hps_read_fifo': 'dreamcast-hps-read-response-ram-v1',
        'sh4_mmu_cam_storage': build.MMU_CAM_POLICY,
        build.ICACHE_VALIDITY_KEY: build.ICACHE_VALIDITY_POLICY,
        build.ICACHE_VALIDITY_SHA_KEY: build.ICACHE_VALIDITY_RTL_SHA256,
        'holly_stream_reciprocal': build.HOLLY_RECIPROCAL_POLICY,
        'holly_stream_reciprocal_sampler_sha256': build.holly_reciprocal.SAMPLER_SHA256,
        build.holly_gouraud.KEY: build.HOLLY_GOURAUD_POLICY,
        build.holly_gouraud.OUTPUT_KEY: build.holly_gouraud.SAMPLER_SHA256,
        'linux_dma': True,
    }
    require(all(type(p.get(key)) is type(value) and p.get(key) == value for key, value in selected.items()),
            'unknown fixed wet WIP profile inputs')
    return True


def record_audio(record):
    parameters = record['parameters']
    wet = record_wet_profile(record)
    require('dreamcast_gapc_diagnostic' not in parameters, 'GAPC cannot be packaged or sealed')
    require(wet or not {'sh4_icache_validity_storage', 'sh4_icache_validity_rtl_sha256'} & parameters.keys(),
            'I-cache validity TDP cannot be packaged or sealed')
    require(wet or 'sh4_mmu_cam_storage' not in parameters, 'MMU CAM M20K cannot be packaged or sealed')
    require(wet or not {'holly_stream_reciprocal', 'holly_stream_reciprocal_sampler_sha256'} & parameters.keys(),
            'Holly stream reciprocal cannot be packaged or sealed')
    require(wet or not {'holly_gouraud_reciprocal', 'holly_gouraud_reciprocal_sampler_sha256'} & parameters.keys(),
            'Holly Gouraud reciprocal cannot be packaged or sealed')
    require(not {'gdrom_copy_publish', 'gdrom_copy_publish_rtl_sha256'} & parameters.keys(),
            'GD-ROM copy-on-publish cannot be packaged or sealed')
    require(not {'aica_live_trace_ram', 'aica_live_trace_rtl_sha256'} & parameters.keys(),
            'AICA live trace RAM cannot be packaged or sealed')
    require(wet or not {'dreamcast_aica_wet_dsp', 'dreamcast_aica_wave_service'} & parameters.keys(),
            'experimental wet DSP cannot be packaged')
    if not wet and 'dreamcast_audio' not in parameters:
        return False
    expected = {
        'dreamcast_audio': audio.POLICY, 'core_id': 'fes.dreamcast',
        'programming_profile': 'de25-linux-dreamcast-v1', 'hps_initialization': 'HPS FIRST',
        'firmware_transport': 'de25-hps-boot-v1', 'gdrom_transport': 'de25-hps-readonly-v1',
        'dreamcast_video': 'bank-b-rgb565-xrgb8888-720p-v2', 'dreamcast_aica': 'fabric-arm-boot-board-sdram-v1',
    }
    require(record.get('recipe') == RECIPE and parameters.get('standard_core', False) is False and
            all(parameters.get(key) == value for key, value in expected.items()),
            'unknown managed Dreamcast audio selection')
    return True


def require_wet_admission(record, timing, payload, *, wip, live_video):
    timing = timing or {}
    review = timing.get('async_input_review', {}).get('dreamcast_sidecar_review', {})
    seal = review.get('wet_fit', {})
    require(wip and live_video and timing.get('package_timing_admission') is True and
            seal.get('record_sha256') == hashlib.sha256(encode_build_record(record)).hexdigest() and
            seal.get('payload_sha256') == a.sha(payload) and
            seal.get('proof_policies') == {name: helper.POLICY for name, helper in wet_review_jobs().items()},
            'fixed wet WIP profile has no fitted package admission for this record and payload')


def verify_audio_sources(project, source_inputs):
    require(isinstance(source_inputs, dict), 'missing captured audio source map')
    compiled_sources = {name: source_inputs.get(src) for name, src in AICA_AUDIO_INPUTS.items()}
    for name, digest in compiled_sources.items():
        verify_reviewed_source(project, name, digest)
    qsf_path = project / 'golden_top.qsf'
    require(qsf_path.is_file() and not qsf_path.is_symlink(), 'missing or linked audio QSF')
    qsf = qsf_path.read_text()
    audio.check_pins(qsf)
    # Resolve exact staged assignments and disallow multiple selections of
    # the same named source at another path or assignment type.
    assignments = re.findall(r'^[ \t]*set_global_assignment[ \t]+-name[ \t]+(\S+)[ \t]+'
                             r'(?:"([^"\n]+)"|([^ \t\n]+))(?=[ \t\n]|$)', qsf, re.M)
    assignments = [(kind, quoted or bare) for kind, quoted, bare in assignments]
    require([value for kind, value in assignments if kind == 'TOP_LEVEL_ENTITY'] == ['golden_top'],
            'audio top-level entity changed')
    for compiled, kind in AICA_AUDIO_QSF.items():
        selected = [(t, value) for t, value in assignments if Path(value).name == Path(compiled).name]
        require(selected == [(kind, compiled)], 'audio compiled assignment changed: ' + compiled)
    return compiled_sources


def verify_project_sources(project, *, gdrom, live_video, wip=False, native_aica=False, aica_sdram=False,
                           aica_audio=False, source_inputs=None, wet=False):
    sources = reviewed_sources(gdrom, live_video, wip, native_aica=native_aica,
                               aica_sdram=aica_sdram, aica_audio=aica_audio, wet=wet)
    names = ('dreamcast/de25nano_dreamcast.sv', 'dreamcast/fes_de25_dreamcast_system.sv',
             'dreamcast/fes_holly_texture.sv', 'dreamcast/fes_holly_texture_cache.sv')
    if aica_audio:
        names += tuple(name for name in AICA_AUDIO_WRAPPERS if name not in names)
    for name in names:
        verify_reviewed_source(project, name, sources[name])
    if aica_audio:
        verify_audio_sources(project, source_inputs)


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
    aica_audio = record_audio(record)
    wet = record_wet_profile(record)
    sources = reviewed_sources(gdrom, live_video, wip, native_aica=native_aica,
                               aica_sdram=aica_sdram, aica_audio=aica_audio, wet=wet)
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
        'dreamcast/fes_holly_page_epoch_table.sv': 'cores/fes-common/rtl/holly/fes_holly_page_epoch_table.sv',
        'dreamcast/fes_holly_batch_epoch_watch.sv': 'cores/fes-common/rtl/holly/fes_holly_batch_epoch_watch.sv',
        'dreamcast/fes_holly_vertex_batch_payload.sv': 'cores/fes-common/rtl/holly/fes_holly_vertex_batch_payload.sv',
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
    if wet:
        for module in build.AICA_WET_RTL:
            name = module + '.sv'
            board_inputs['dreamcast/' + name] = 'cores/fes-common/rtl/sh4/' + name
        for name in (*(module + '.sv' for module in build.AICA_SERVICE_RTL),
                     build.AICA_SERVICE_CONSTRAINTS, build.GDROM_SNAPSHOT_RTL):
            board_inputs['dreamcast/' + name] = 'boards/de25nano/dreamcast/' + name
    for compiled, source in board_inputs.items():
        path = project / compiled
        require(path.is_file() and not path.is_symlink() and a.sha(path) == inputs.get(source),
                'compiled reset/transfer RTL differs from the build record: ' + compiled)
    # The advisory proof below is only for the existing synchronous PVR bus.
    for source in ('fes_sh4.sv', 'fes_sh4_bram_system.sv', 'fes_sh4_dcache.sv',
                   'fes_sh7091.sv', 'fes_sh7091_bus.sv', 'fes_dreamcast_peripheral_bus.sv',
                   'fes_dreamcast_sq_stage.sv',
                   'fes_dreamcast_pvr_dma.sv', 'fes_dreamcast_c2dma.sv'):
        name = 'dreamcast/' + source
        verify_reviewed_source(project, name, inputs.get('cores/fes-common/rtl/sh4/' + source))
    binding = {'fit': a.bindings(directory), 'sources': sources, 'policy_sha256': a.sha(__file__),
               'tcl_sha256': a.sha(HERE / 'signoff.tcl')}
    if gdrom:
        binding['gdrom_reset_derivation_sha256'] = a.sha(project.parent / 'shared-resets.json')
    if aica_sdram:
        binding['sdram_constraints_sha256'] = a.sha(project / 'dreamcast/aica-sdram.sdc')
    if aica_audio:
        binding['audio_sources_sha256'] = verify_audio_sources(project, inputs)
    if wet:
        binding[WET_WIP_KEY] = WET_WIP_PROFILE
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


def signoff_command(tool, project, reports, pvr, trace_buses, *, wet=False):
    aliases = [target for target in pvr if PVR_MUX_ALIAS.fullmatch(target)]
    trace_banks = [field for bus in trace_buses for field in (bus, str(TRACE_SNAPSHOT_BUSES[bus][1]))]
    pairs = []
    for (source, sink), direction in pvr_connections(wet).items():
        target = source if direction == '-from' else sink
        if target in pvr:
            pairs.extend((target, source, sink, 'none'))
    for source, sink in sorted(TRACE_CONNECTIONS):
        bus = sink.rpartition('[')[0]
        if bus in trace_buses:
            stages = ' '.join(node for pair in trace_stages(source, sink) for node in pair)
            pairs.extend((bus, source, sink, stages or 'none'))
    return [str(tool), '-t', str(HERE / 'signoff.tcl'), str(project), str(reports), str(len(aliases)),
            str(len(trace_buses)), str(len(pairs) // 4), 'wet' if wet else 'ordinary', *pairs, *trace_banks, *aliases,
            *(target for target in pvr if target not in aliases)]


def wet_review_jobs():
    from boards.de25nano.dreamcast import wet_wave_cdc
    return {'mix-routes': wet_routes_signoff, 'reset-roles': wet_reset, 'wave-pins': wet_sdram,
            'wave-cdc': wet_wave_cdc, 'pvr-reset': wet_pvr_reset}


def wet_copy_bindings(directory, copied):
    # TimeQuest refreshes these four report caches in a private copy. The
    # original and every other fitted DB byte stay exact, including the STA
    # summary, DRC, and payload. The copy is fully compared before each query.
    cache_base = '_compiler/golden_top/_flat/26.3.0/_all/1/'
    cache_files = {cache_base + name for name in ('report.cmp.model', 'report.cmp.rdb',
                                                  'report.taw.model', 'report.taw.rdb')}
    copied = copied.resolve()

    def checked(path):
        value = bindings(path)
        if Path(path).resolve() != copied:
            return value
        original = bindings(directory)
        old, new = (entry['fit']['compiled_database'] for entry in (original, value))
        require(old.keys() == new.keys() and
                all(old[name] == new[name] for name in old.keys() - cache_files),
                'wet TimeQuest copy changed outside the known report caches')
        return value | {'fit': value['fit'] | {'compiled_database': old}}

    return checked


def collect_wet(directory, output, tool):
    selected = output / 'wet'
    selected.mkdir()
    original = bindings(directory)
    for role, helper in wet_review_jobs().items():
        root = selected / role
        root.mkdir()
        copied = root / 'project-inputs'
        shutil.copytree(directory, copied)
        shutil.copyfile(directory.parent / 'build-inputs.json', root / 'build-inputs.json')
        require(bindings(copied) == original, 'wet TimeQuest input copy differs from the original fit')
        helper.collect(directory, copied, root / 'review', tool, wet_copy_bindings(directory, copied))
    return {role: a.sha(selected / role / 'review/receipt.json') for role in wet_review_jobs()}


def verify_wet(directory, output, tool, expected):
    roles = wet_review_jobs()
    selected = output / 'wet'
    require(isinstance(expected, dict) and set(expected) == set(roles) and
            not selected.is_symlink() and {p.name for p in selected.iterdir()} == set(roles),
            'missing or unexpected fixed wet proof inventory')
    proofs = {}
    for role, helper in roles.items():
        root = selected / role
        result = root / 'review'
        receipt = result / 'receipt.json'
        require(not root.is_symlink() and not result.is_symlink() and a.sha(receipt) == expected[role],
                'fixed wet proof receipt changed: ' + role)
        copied = root / 'project-inputs'
        proofs[role] = helper.verify(directory, copied, result, tool, wet_copy_bindings(directory, copied))
        require(proofs[role]['policy'] == helper.POLICY and a.sha(receipt) == expected[role],
                'fixed wet proof policy or receipt changed: ' + role)
    verify_wave_clear_join(proofs['reset-roles'], proofs['wave-cdc']['timed_arcs'])
    return proofs


def verify_wave_clear_join(reset, cdc):
    """Require both same-fit witnesses for any replica used in wave CDC."""
    copy = wet_reset.F_COPY
    native = reset.get('fabric_clear_replica')
    require(cdc.get('fabric_clear_copy_used') == (copy if native is not None else None),
            'wave CDC fabric replica disagrees with the verified reset-pin proof')
    if native is not None:
        require(copy in native['sites'] and
                native['q_loads'][copy]['sdram'] == sum(src == copy for src in cdc['fabric_live_d_sources'].values()),
                'wave CDC live reset receivers disagree with the physical reset-copy census')


def collect(directory, review, quartus_sta):
    directory = Path(directory).resolve()
    output = Path(review) / 'dreamcast-sidecar'
    output.mkdir()
    reports = output / 'reports'
    reports.mkdir()
    fit = bindings(directory)
    wet = WET_WIP_KEY in fit
    dry_sdram = not wet and 'sdram_constraints_sha256' in fit
    tool = Path(quartus_sta).resolve()
    digest = a.sha(tool)
    audio_receipt = None
    if 'audio_sources_sha256' in fit:
        audio_receipt = audio_signoff.collect(directory, output / 'audio', tool, fit, bindings)
    # The MENU STA queries can write local database state. Start the common
    # Dreamcast query from a fresh private copy, apart from both audio queries.
    copied = output / 'project-inputs'
    shutil.copytree(directory, copied)
    shutil.copyfile(directory.parent / 'build-inputs.json', output / 'build-inputs.json')
    require(bindings(copied) == fit, 'private review copy differs from the fitted database')
    drc = (directory / 'combined/hps/project/output_files/golden_top.tq.drc.signoff.rpt').read_text()
    command = signoff_command(tool, copied / 'combined/hps/project', reports, pvr_tension_endpoints(drc),
                              [row[0] for row in trace_snapshot_rows(drc, wet=wet)], wet=wet)
    with (output / 'quartus-sta.log').open('wb') as stream:
        # Keep every corner and both path directions even when a denser
        # fit reports many more endpoints. The managed job still has its
        # own cap in addition to this bounded STA subprocess.
        subprocess.run(command, stdout=stream, stderr=subprocess.STDOUT, check=True, timeout=600)
    require(bindings(directory) == fit and a.sha(tool) == digest, 'fit or tool changed during review')
    receipt = {'bindings': fit, 'tool_sha256': digest, 'command': command,
               'reports_sha256': {name: a.sha(reports / name) for name in
                                  REPORTS | ({SDRAM_REPORT} if dry_sdram else set()) |
                                  ({WAVE_CLEAR_REPORT} if wet else set())}}
    if audio_receipt is not None:
        receipt['audio_receipt_sha256'] = audio_receipt
    if wet:
        receipt['wet_receipts_sha256'] = collect_wet(directory, output, tool)
        require(bindings(directory) == fit and a.sha(tool) == digest, 'fit or tool changed during wet review')
    (output / 'receipt.json').write_text(json.dumps(receipt, indent=2, sort_keys=True) + '\n')


def verify(directory, review):
    directory = Path(directory).resolve()
    output = Path(review) / 'dreamcast-sidecar'
    reports = output / 'reports'
    receipt = json.loads((output / 'receipt.json').read_text())
    tool = Path(receipt['command'][0])
    drc = (directory / 'combined/hps/project/output_files/golden_top.tq.drc.signoff.rpt').read_text()
    fit = bindings(directory)
    wet = WET_WIP_KEY in fit
    pvr = pvr_tension_endpoints(drc)
    trace_rows = trace_snapshot_rows(drc, wet=wet)
    trace_buses = [row[0] for row in trace_rows]
    require(receipt['bindings'] == fit and a.sha(tool) == receipt['tool_sha256'] and
            receipt['command'] == signoff_command(tool, output / 'project-inputs/combined/hps/project', reports,
                                                  pvr, trace_buses, wet=wet),
            'fit, tool or command changed')
    require(('wet_receipts_sha256' in receipt) == wet, 'missing or unexpected native wet proofs')
    aica_audio = 'audio_sources_sha256' in receipt['bindings']
    require(('audio_receipt_sha256' in receipt) == aica_audio, 'missing or unexpected native audio proof')
    aica_sdram = 'sdram_constraints_sha256' in receipt['bindings']
    dry_sdram = aica_sdram and not wet
    names = REPORTS | ({SDRAM_REPORT} if dry_sdram else set()) | ({WAVE_CLEAR_REPORT} if wet else set())
    require({p.name for p in reports.iterdir()} == names and
            all(p.is_file() and not p.is_symlink() for p in reports.iterdir()) and
            receipt['reports_sha256'] == {name: a.sha(reports / name) for name in names}, 'changed fitted reports')
    gdrom = 'gdrom_reset_derivation_sha256' in receipt['bindings']
    wet_proofs = verify_wet(directory, output, tool, receipt['wet_receipts_sha256']) if wet else {}
    replica = wet_proofs['reset-roles'].get('fabric_clear_replica') if wet else None
    replica_clear_timing = replica['fabric_clear_slack_ns'] if replica is not None else None
    loads, timing = review_reports(reports, gdrom, wet=wet, fabric_clear_copy_timing=replica_clear_timing)
    require(report_rows(reports, 'bank-b-ready.tsv', 2) == [[CAL_META, CAL_READY]],
            'Bank B calibration first stage does not feed exactly one second stage')
    mux_grants = verify_pvr_mux_cones(reports, pvr)
    c2_links = verify_pvr_c2_cones(reports, pvr)
    connections, trace_connections, owner_copy = verify_fitted_connections(
        reports, pvr, mux_grants, trace_buses, wet=wet)
    pvr_timing = verify_pvr_tension(reports, pvr, mux_grants, c2_links, connections, owner_copy, wet=wet)
    trace_timing = verify_trace_snapshot_buses(reports, trace_buses, trace_connections)
    trace_sources = {source for source, _ in trace_connections}
    witnessed_sources = {}
    if trace_sources & {CONTROLLER_COPY, CONTROLLER_READY}:
        witnessed_sources.update(EMIF_READY_SOURCES)
    if CONTROLLER_READY in trace_sources:
        witnessed_sources.update(TRACE_WRITE_SOURCES)
    if trace_connections & REPLICATED_TRACE_CONNECTIONS:
        witnessed_sources.update(EMIF_READY_SOURCES | TRACE_WRITE_SOURCES | REPLICATED_TRACE_SOURCES)
    if (PVR_TRANSFER_STATE, '-from', AICA_PVR_VALID) in connections:
        witnessed_sources.update(AICA_VALID_SOURCES)
    if (VRAM_DONE, '-from', AICA_SYSTEM_RVALID) in connections:
        witnessed_sources.update(AICA_SYSTEM_RVALID_SOURCES)
    for tree in (Path(directory), output / 'project-inputs'):
        for name, digest in witnessed_sources.items():
            verify_reviewed_source(tree / 'combined/hps/project', name, digest)
    wet_endpoints = set()
    if wet:
        wet_endpoints.update((wet_reset.P, wet_reset.WR, wet_reset.F, wet_proofs['pvr-reset']['role']))
        if 'wide_pending_replica' in wet_proofs['reset-roles']:
            wet_endpoints.add(wet_reset.PD)
        if replica is not None:
            wet_endpoints.add(wet_reset.F_COPY)
    findings = review_findings(drc, loads, pvr_timing, wet_endpoints=wet_endpoints)
    if wet:
        wet_row = wet_proofs['mix-routes']['advisory']
        if wet_row is not None:
            trace_rows = trace_rows + [wet_row]
    if trace_rows:
        findings.append({'id': 'FLP-40006', 'violations': len(trace_rows), 'basis': POLICY, 'rows': trace_rows})
    aica_timing = audio_signoff.verify(Path(directory) / 'combined/hps/project', output / 'audio',
                                     tool, receipt['audio_receipt_sha256']) if aica_audio else None
    return {'policy': POLICY, 'receipt_sha256': a.sha(output / 'receipt.json'),
            **({'aica_audio_timing': aica_timing} if aica_audio else {}),
            'reset_rows': reset_rows(drc, aica_sdram, wet=wet), 'findings': findings,
            'worst_slack_ns': timing, 'pvr_tension_worst_slack_ns': pvr_timing,
            **({'render_trace_snapshot_worst_slack_ns': trace_timing} if trace_buses else {}),
            **({'aica_sdram_worst_slack_ns': sdram_timing(reports)} if dry_sdram else {}),
            **({'wet_fit': {'record_sha256': fit['fit']['build_record_sha256'],
                            'payload_sha256': fit['fit']['artifacts']['linux-boot.core.rbf'],
                            'proof_policies': {role: value['policy'] for role, value in wet_proofs.items()}},
                'wet_proofs': wet_proofs} if wet else {})}
