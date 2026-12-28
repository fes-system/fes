"""Source-bound review of the additional managed Dreamcast signoff rows."""

from collections import defaultdict
from decimal import Decimal
import hashlib
from itertools import product
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess

from boards.de25nano.dreamcast import (
    audio, audio_signoff, build, holly_city, wet_hps_compat, wet_pvr_reset, wet_reset, wet_routes_signoff, wet_sdram,
)
from boards.de25nano.package.export_core_package import encode_build_record
from boards.de25nano.scanout import async_inputs as a, machine_findings, video_outputs
from scripts.input_identity import DESIGN_V2, DREAMCAST_WET_REVIEW_ROLE_KEY, DREAMCAST_WET_REVIEW_ROLE_V1

HERE = Path(__file__).resolve().parent
POLICY = 'de25-dreamcast-sidecar-signoff-v11'
RECIPE = 'boards/de25nano/dreamcast/managed.py'
WET_WIP_KEY = 'dreamcast_wet_wip_profile'
WET_WIP_PROFILE = 'de25-wet-wip-v1'
PLAYABLE_KEY = 'dreamcast_playable'
PLAYABLE_PROFILE = 'de25-cpu-hdmi-gdi-v1'
WET_OPTIMIZATION_TECHNIQUE = 'AREA'
WET_WIP_SEED = 4
LOADER_HOST_KEY = build.LOADER_HOST_KEY
LOADER_HOST_HPS_ONLY = build.LOADER_HOST_HPS_ONLY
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
AREA_SNOOP_MUX = PVR_MACHINE + 'i2072~0_BLOCK_INPUT_MUX_PASSTHROUGH_X71_Y23_N0_I45_dff'
WET_PVR_CONNECTIONS = {(VRAM_DONE, AICA_SYSTEM_RVALID): '-from',
                       (AREA_SNOOP_MUX, PVR_MACHINE + 'renderer.snoop_armed'): '-from'}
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
# divide. Offset alpha joins the common high-bit test for skipping
# digits. The registered divider load and fitted inventory checks stay the same.
# The framebuffer now transfers a row in four 128-bit beats. The two
# fitted wet profiles select their own wrapper digests in reviewed_sources.
SOURCES = {
    'dreamcast/clocks.sdc': 'a5683509e1f198a93f666a22e00365df8f312d29b5f597b929bda92aab1b60f4',
    'dreamcast/de25nano_dreamcast.sv': '80584fa03e794da7f43e40cb23b9dbd39577f6829f84016f55e4c3556fb1926d',
    'dreamcast/fes_de25_dreamcast_system.sv': '9bb93562f46581354f2ca94f6a27b9830c42c2836de9966ffdbf3d92c2189051',
    'dreamcast/axil_driver_calibration.sv': 'e859792d2200835ee81b01d05637f0d03eb7a1f8583b183d96cbe58bd22ffa0c',
    'dreamcast/fes_holly_texture.sv': '786133195381bb468914076289093fb8b449d175a888a397fb4178eab375ca89',
    'dreamcast/fes_holly_texture_cache.sv': '16dc420c7dbad38fee595019267176d87c293f632f477b448819cde4d2a839e1',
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
    'dreamcast/fes_de25_dreamcast_system.sv': '93d3e690f2c40b886368606896584b18a94d4f2417ebbfceeecb9494cd33e1a3',
}

NATIVE_AICA_WRAPPERS = {
    # AICA, its wave port and the diagnostic probes stay on the Holly clock.
    'dreamcast/fes_de25_dreamcast_system.sv': '745922197473d2d09c98cc030ce405898353d474b244d929a533d18e02f6c59b',
}
NATIVE_AICA_SOURCES = ('fes_aica_boot.sv', 'fes_aica_boot_io.sv', 'fes_aica_arm_boot.sv', 'fes_aica_mixer.sv', 'fes_aica_cdda.sv')
SDRAM_WRAPPERS = {
    'dreamcast/de25nano_dreamcast.sv': 'b70b5aaea8e05784f4aa6011693adaee542e096dd7ad7f222ebc6af888276ab8',
    'dreamcast/fes_de25_dreamcast_system.sv': '775b9b96753b1b36458da6ec694b314c4e59b0e3de5adf790f306c1d8ee9c668',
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
    'dreamcast/fes_de25_dreamcast_system.sv': 'ca2c511c11b70c7441de5b5773848f78cb9543ce89170f049e670d507ca4b9a1',
}
WIP_AICA_WRAPPERS = {
    False: {'dreamcast/fes_de25_dreamcast_system.sv':
            'cd46901aebbf55589055768baa3a03928d19378860c5b62320a61a71ccb2f055'},
    True: {'dreamcast/fes_de25_dreamcast_system.sv':
           '8e551acd0a6537875ee3a478f9d5becfe55085f3cc1c8df04ebebffffd2bb858'},
}

# Opt-in wet variant without the bank B JTAG master. The HPS boot stager
# drives the loader bus directly and neither wrapper exports a host bus.
# These bind staging only. The variant has no fitted review.
HPS_ONLY_LOADER_WRAPPERS = {
    'dreamcast/de25nano_dreamcast.sv': 'bc495b13f4056e1e592b72331d90e03abca4b4be4b5dca1bd7db50d42d4501de',
    'dreamcast/fes_de25_dreamcast_system.sv': holly_city.HPS_ONLY_SYSTEM_SHA256,
}
HPS_ONLY_LOADER_REVIEW = 'HPS-only loader variant has no fitted signoff for this build record'

# Prepared by the canonical managed audio generator with the locked Terasic
# archive. Includes the sole managed-shell HDMI output ownership switch;
# the two derived guest wrappers and PLL are profile-specific byte seals.
AICA_AUDIO_WRAPPERS = {
    'golden_top.v': '3f39a5420ac6f13dee9cb4639fe9c1c7ea63d672368c60f8e5126bedec70da6a',
    'dreamcast/de25nano_dreamcast.sv': '13924e781852bd0f616945d3dacb2e7bc700a821961f3d8949230c1ec6d0fa08',
    'dreamcast/fes_de25_dreamcast_system.sv': 'aaf22b3ab25265acd7e2e758758964650b71900c1f0ce9be3f17bd3348fac570',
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


# The HPS-only fit uses the configuration reset primitive without an SLD hub.
HPS_SDM = ('auto_fab_0|alt_sld_fab_0|alt_sld_fab_0|agilexconfigreset|user_reset|'
           'sdm_gpo_out_user_reset~internal_ctrl_clock.reg')
HPS_RELEASES = {name: RELEASES[name] for name in ('fabric', 'calibration', 'hdmi_config')}


def reset_rows(drc, aica_sdram=False, *, wet=False, hps_only=False):
    require(not hps_only or (wet and aica_sdram), 'HPS-only reset outside the wet profile')
    _, rows = machine_findings.table(drc, 'RDC-50003')
    admitted = []
    for clock, count, heads, sources in ROWS:
        if aica_sdram and clock == REF:
            count, heads, sources = '3', heads | {SDRAM_RESET}, sources | {SDRAM_PLL}
        if wet and clock == BUS:
            count, heads, sources = '5', heads | {WET_LOCK_HEAD}, sources | {WET_LOCK_PLL}
        if hps_only:
            if clock == BUS:
                count = '2'
                heads = {GUEST + 'fabric_reset|sync_regs[0]', WET_LOCK_HEAD}
                sources = {SDRAM_PLL, WET_LOCK_PLL, HPS_SDM}
            else:
                sources = (sources - {SDM}) | {HPS_SDM}
            require(sum(row[0] == clock for row in rows) == 1, 'unexpected extra reset domain row')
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


def review_reports(reports, gdrom=False, *, wet=False, fabric_clear_copy_timing=None, city_links=None,
                   hps_only=False):
    require(not hps_only or (wet and gdrom), 'HPS-only release outside the wet profile')
    releases = HPS_RELEASES if hps_only else RELEASES
    if city_links is not None:
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import CityLinks as c
        require(wet and gdrom and city_links['registers']==c.roles, 'wrong City GD-ROM read proof')
    loads = {name: set() for name in releases}
    for name, source, target in report_rows(reports, 'loads.tsv', 3):
        gdrom_load = (gdrom and name == 'fabric' and
                      (target.startswith(GDROM_CDC) or target in GDROM_LOCAL_RELEASE or
                       target in (GDROM_REMOTE_SAMPLE, GDROM_RELEASE_COPY) or
                       (city_links is not None and target==c.cmd)))
        require(name in releases and source == releases[name][0] and
                (target.startswith(releases[name][1]) or gdrom_load) and
                target not in loads[name], 'new or duplicate reset load ' + target)
        loads[name].add(target)
    require(all(loads.values()), 'empty reset fanout')
    if city_links is not None:
        require(c.cmd in loads['fabric'], 'missing City host read on fabric reset')
    gdrom_copy_present = GDROM_RELEASE_COPY in loads['fabric']
    review_gdrom_release_copy(reports, gdrom_copy_present)

    endpoints = {name: set() for name in (*releases, 'bank_b')}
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
            require(name in releases and kind in ('recovery', 'removal') and source == releases[name][0] and
                    launch == releases[name][2] and target in loads[name] and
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
    if not hps_only:
        require(endpoints['jtag_fifo'] == loads['jtag_fifo'] and endpoints['jtag_clock'] == loads['jtag_clock'] and
                loads['jtag_controller'] - endpoints['jtag_controller'] == JTAG_SYNC_INPUTS,
                'incomplete local asynchronous-reset coverage')
    require(endpoints['calibration'] == loads['calibration'] and fabric == emif,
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


def verify_pvr_mux_cones(reports, endpoints, *, combined=False):
    expected = {(target, direction) for target in endpoints if PVR_MUX_ALIAS.fullmatch(target)
                for direction in ('-from', '-to')}
    # Two registered G2 decodes reach the region table without a renderer
    # grant. Require their own address equations and timed input pairs.
    rows = (reports / 'pvr-mux-cones.tsv').read_text().splitlines()
    if combined:
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import CombinedLinks as c, inventory
        require(inventory(rows)==(75, '1cdf5ac1a402836bfae961fb2ce19079820aa7670096ba1c397a22276e9fb09f') and
                {n for n,_ in expected}==set(c.decodes+c.banks), 'changed combined region or grant cone')
        for n in c.decodes:
            expected.remove((n,'-to'))
    seen = set()
    grants = {}
    for line in rows:
        row = line.split('\t')
        require(len(row) == 3, 'malformed fitted PVR mux cone')
        target, direction, peer = row
        key = target, direction
        grant = pvr_mux_grant(peer)
        if combined:
            grant = re.fullmatch(re.escape(PVR_MACHINE) +
                                 r'renderer\.select_(?:writer|scene|direct|port|texture)~'
                                 r'(?:RTM(?:_1)?)?(?:DUPLICATE)?_Duplicate(?:_\d+)?',peer)
        require(key in expected and (grant if direction == '-to'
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


def verify_channel_owner(neighbors, endpoints, *, road_links=None, opb=False, combined=False):
    if CHANNEL_OWNER_COPY not in endpoints:
        return False
    original = neighbors.get((CHANNEL_OWNER, 'IN'), set())
    copy = neighbors.get((CHANNEL_OWNER_COPY, 'IN'), set())
    if road_links is not None:
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import OpbLinks, RoadLinks, inventory
        c = OpbLinks if opb else RoadLinks
        # Compare every edge against the independent paired-path report.
        # The transfer uses the original on road and the replica on OPB.
        owners = {n:{k:list(inventory(neighbors.get((n,side),()))) for k,side in (('from','IN'),('to','OUT'))}
                  for n in (c.owner,c.copy)}
        if combined:
            require(not opb and owners==road_links['owners'] and original==copy and len(original)==342 and
                    {c.owner,c.copy,PVR_MACHINE+'pvr_dma|state.REQUEST',PVR_MACHINE+'system_cpu|cpu|bus_state.BUS_SEND',
                     PVR_MACHINE+'system_cpu|dmac|state[0]~DUPLICATE'}<=original and
                    {c.owner,c.copy}<=neighbors[c.owner,'OUT'] and
                    {c.owner,c.copy,PVR_MACHINE+'pvr_dma|state.TRANSFER',PVR_MACHINE+'pvr_dma|state.TRANSFER~DUPLICATE'}<=neighbors[c.copy,'OUT'] and
                    len(neighbors[c.owner,'OUT'])==11 and len(neighbors[c.copy,'OUT'])==9834,
                    'joint channel owner fanout, feedback or replica differs')
            return True
        if opb:
            require(owners==road_links['owners'] and original==copy and len(original)==348 and
                    {c.owner,PVR_MACHINE+'pvr_dma|state.REQUEST',PVR_MACHINE+'system_cpu|dmac|state[0]'}<=original and
                    {c.owner,c.copy}<=neighbors[c.owner,'OUT'] and c.transfer in neighbors[c.copy,'OUT'] and
                    len(neighbors[c.owner,'OUT'])==11 and len(neighbors[c.copy,'OUT'])==9906,
                    'OPB channel owner fanout, feedback or replica differs')
            return True
        require(owners==road_links['owners'] and original==copy and len(original)==329 and
                {c.owner,c.copy,c.transfer}<=neighbors.get((c.owner,'OUT'),set()) and
                len(neighbors[c.owner,'OUT'])==183 and len(neighbors.get((c.copy,'OUT'),()))==9971,
                'road channel owner fanout, feedback or replica differs')
        return True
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


def verify_fitted_connections(reports, endpoints, mux_grants, trace_buses=(), *, wet=False, city_links=None, road=False, opb=False, disc=False, combined=False):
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
            if city_links is None:
                verify_capture_inputs(neighbors, sink)
                host = AICA_SYSTEM_RVALID_HOST
            else:
                from boards.de25nano.dreamcast.wet_pvr_folded_physical import CityLinks as c
                require(wet and city_links['registers']==c.roles and sink==c.sample and
                        inputs==c.data|c.guards()|{HOLLY_CLOCK_NODE}, 'wrong City live trace inputs')
                host = c.readmux
            require(neighbors.get((sink, 'OUT'))=={host}, 'system read-valid sample feeds a non-diagnostic load')
        elif sink == PVR_ROW_BIT:
            # Both client addresses reach the shared PVR bus. Only a granted
            # framebuffer burst captures its address in row_group.
            grants = {p.partition('~')[0] for p in inputs if pvr_mux_grant(p)}
            row_sources = {start for start, end in PVR_CONNECTIONS if end == sink}
            require(row_sources <= inputs and
                    all(PVR_MACHINE + 'renderer.select_' + client in grants for client in ('direct', 'writer')) and
                    PVR_CONSOLE + 'vram|captured_address[12]' in neighbors.get((sink, 'OUT'), set()),
                    'missing fitted burst address path or client grant')
        elif source in (PVR_SNOOP_MUX, AREA_SNOOP_MUX):
            grants = {p.partition('~')[0] for p in neighbors.get((source, 'IN'), ()) if pvr_mux_grant(p)}
            clients = {PVR_MACHINE + 'renderer.select_' + c for c in ('port', 'direct', 'writer', 'texture', 'scene')}
            require(grants == clients == mux_grants.get(source) and PVR_MUX_REGION + 'state[3]' in outputs,
                    'snoop connection is outside the fitted grant and region cone')
        else:
            require(GUEST + 'fabric_reset|sync_regs[0]' in neighbors.get((source, 'IN'), ()) and
                    any(PVR_READY_WORD.fullmatch(p) for p in neighbors.get((sink, 'OUT'), ())),
                    'VRAM owner lacks the fabric release stage or functional ready consumer')
    if combined:
        require(wet and not (road or opb or disc) and city_links is not None and not timed
                and CHANNEL_OWNER_COPY not in endpoints, 'unexpected combined common connections')
        return links, trace_pairs, verify_channel_owner(neighbors,endpoints,road_links=city_links,combined=True)
    if disc:
        require(wet and not (road or opb) and city_links is not None and not timed and
                CHANNEL_OWNER_COPY not in endpoints, 'unexpected disc common connection')
        return links, trace_pairs, verify_channel_owner(neighbors,endpoints)
    if opb:
        require(wet and not road and city_links is not None and set(timed)=={(FABRIC_RELEASE,PVR_OWNER)} and
                CHANNEL_OWNER_COPY in endpoints, 'unexpected OPB common connections')
        return links, trace_pairs, verify_channel_owner(neighbors,endpoints,road_links=city_links,opb=True)
    if road:
        require(wet and city_links is not None and not timed and CHANNEL_OWNER_COPY in endpoints,
                'unexpected road common connections')
        return links, trace_pairs, verify_channel_owner(neighbors,endpoints,road_links=city_links)
    if city_links is not None:
        require((VRAM_DONE,'-from',AICA_SYSTEM_RVALID) in links, 'missing City diagnostic read connection')
    return links, trace_pairs, verify_channel_owner(neighbors, endpoints)


def city_bus_timings(links, grants, *, road=False, opb=False, disc=False, combined=False):
    """Match the exact peers nominated by the common bus report."""
    if links is None:
        return {}
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import CityLinks as c
    clients = {PVR_MACHINE+'renderer.select_'+n for n in ('direct','port','scene','texture','writer')}
    if combined:
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import CombinedLinks as r
        require(links['controller']==r.ready and links['paths']==568 and links['pairs']==25 and
                links['async_loads']==0 and grants=={n:clients for n in r.banks},
                'combined PVR bus or renderer grant mismatch')
        result = {tuple(row[:4]):tuple(row[4:]) for row in links['bus']}
        require(len(result)==len(links['bus'])==60 and {v[:2] for v in result.values()}==set(r.pairs_for_fit()[:18]),
                'combined register pair coverage differs')
        return result
    if disc:
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import DiscLinks as r
        require(not (road or opb) and links['registers']==r.roles and links['controller']==r.ready and
                links['paths']==736 and links['readback_paths']==136 and links['reply']['pins']==512 and
                links['reply']['reply_paths']==1416 and links['async_loads']==0 and
                set(grants)==set(r.muxes) and all(grants[n]==clients for n in r.muxes),
                'disc register, response or renderer grant mismatch')
        result = {tuple(row[:4]):tuple(row[4:]) for row in links['bus']}
        require(len(result)==len(links['bus'])==51 and {v[:2] for v in result.values()}==set(r.bus),
                'disc paired timing coverage differs')
        return result
    if road or opb:
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import RoadLinks, OpbLinks
        r = OpbLinks if opb else RoadLinks
        selected = (r.bank,r.snoop,r.table,r.third) if opb else (r.bank,r.snoop,r.table)
        require(links['registers']==r.roles and links['controller']==r.ready and links['paths']==(728 if opb else 552) and
                links['readback_paths']==160 and links['reply']['pins']==512 and
                links['reply']['reply_paths']==(1136 if opb else 1144) and links['async_loads']==0 and
                all(grants.get(n)==clients for n in selected), 'bus register, response or renderer grant mismatch')
        result = {tuple(row[:4]):tuple(row[4:]) for row in links['bus']}
        require(len(result)==len(links['bus'])==(68 if opb else 50) and {v[:2] for v in result.values()}==set(r.bus),
                'road bus timing coverage differs')
        return result
    require(links['registers']==c.roles and links['controller']==c.ready and links['paths']==360 and
            links['reply_bits']==32 and links['async_loads']==0 and grants.get(c.bank)==grants.get(c.snoop)==clients,
            'City bus register or renderer grant mismatch')
    slacks = links['mux_slack_ns']
    require(set(slacks)=={corner+'/'+name+'/'+kind for corner in video_outputs.MODELS for name in c.mux_pairs
                          for kind in ('setup','hold')}, 'incomplete City paired bus timings')
    result = {}
    for name,(src,dst) in c.mux_pairs.items():
        direction = '-from' if name=='arm' else '-to'
        kind = 'setup' if name in c.issue or name in ('bank','snoop') else 'hold'
        target = src if direction=='-from' else dst
        for corner in video_outputs.MODELS:
            result[corner,target,direction,kind] = (src,dst,slacks[corner+'/'+name+'/'+kind],
                                                  CPU if name in c.issue else BUS,BUS)
    return result


def verify_pvr_tension(reports, endpoints, mux_grants=None, c2_links=(), connections=(), owner_copy=False, *,
                       wet=False, writer_reset=(), direct_line=(), city_links=None, road=False, opb=False, disc=False, combined=False):
    # Each fitted advisory must have setup and hold in both directions at
    # every corner. The only other clock pair is the related SH-4 issue
    # clock into the named bus-side DMA captures. Never accept a cut or
    # absent path, or infer a relationship from the endpoint name alone.
    require(owner_copy == (CHANNEL_OWNER_COPY in endpoints), 'channel-0 owner replica lacks fitted proof')
    if writer_reset is None:
        writer_reset = ()  # No writer-reset proof was selected for this fit.
    if owner_copy:
        endpoints = set(endpoints) | {CHANNEL_OWNER}
    expected = {(corner, target, direction, kind) for corner in video_outputs.MODELS for target in endpoints
                for direction in ('-from', '-to') for kind in ('setup', 'hold')}
    local = {target for target in endpoints if PVR_LOCAL_ADVISORY.fullmatch(target)}
    aliases = {target for target in endpoints if PVR_MUX_ALIAS.fullmatch(target)}
    mux_grants = mux_grants or {}
    used_c2_links = set()
    used_connections = set()
    used_writer = set()
    used_direct_line = set()
    if combined:
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import CombinedLinks
        require(wet and not (road or opb or disc) and city_links is not None, 'missing combined bus proof')
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import inventory
        rows = (reports / 'pvr-tension.tsv').read_text().splitlines()
        require(aliases==set(CombinedLinks.banks) and len(rows)==496 and
                sum(line.split('\t')[1] in aliases for line in rows)==48,
                'changed renderer bank setup or hold coverage')
        issue_pairs = CombinedLinks.pairs_for_fit()[13:14]
    elif road or opb or disc:
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import RoadLinks, DiscLinks
        require(wet and sum((road,opb,disc))==1 and city_links is not None, 'missing or ambiguous paired bus proof')
        issue_pairs = DiscLinks.issue if disc else RoadLinks.issue
    bus_paths = city_bus_timings(city_links,mux_grants,road=road,opb=opb,disc=disc,combined=combined)
    direct_line = {tuple(row[:4]): tuple(row[4:]) for row in direct_line}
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
        if key in bus_paths and bus_paths[key][3]==CPU:
            require(wet and direction=='-to' and kind=='setup' and
                    ((source,sink) in issue_pairs if road or opb or disc or combined else PVR_CPU_CAPTURE.fullmatch(sink)) and
                    tuple(row[4:])==bus_paths[key], 'different fitted SH-4 issue path')
            timed_issue = True
        require(same_bus or timed_issue, 'unexpected PVR bus clock pair')
        peer = sink if direction == '-from' else source
        link = target, direction, peer
        proved_connection = link in connections and pvr_pairs.get((source, sink)) == direction
        if proved_connection:
            require(same_bus, 'reviewed PVR connection leaves the Holly clock')
            used_connections.add(link)
        if key in bus_paths:
            require(wet and not proved_connection and tuple(row[4:])==bus_paths.pop(key),
                    'City bus path differs from the independent corner measurement')
            proved_connection = True
        if key in direct_line:
            from boards.de25nano.dreamcast import wet_pvr_line_path as line

            require(wet and same_bus and target in local and direction == '-from' and
                    (source, sink) == (line.SOURCE, line.SINK) and direct_line[key] == tuple(row[4:]),
                    'PVR direct line proof does not match the reviewed local-address path')
            used_direct_line.add(key)
        elif key in writer_reset:
            require(wet and same_bus and target in local and direction == '-to' and kind == 'setup' and
                    source == wet_pvr_reset.WRITER_SOURCE and target in wet_pvr_reset.WRITER_TARGETS.values(),
                    'framebuffer writer proof does not match the reviewed setup peer')
            used_writer.add(key)
        elif target in local and not proved_connection:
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
    require(not bus_paths, 'unused paired City bus proof')
    require(not expected, 'missing fitted PVR bus paths')
    require(used_connections == set(connections), 'fitted PVR connection has no matching worst-path report')
    require(used_c2_links == set(c2_links), 'fitted C2 cone has no matching timed path')
    require(used_writer == set(writer_reset), 'fitted writer proof has no matching worst-path report')
    require(used_direct_line == set(direct_line), 'fitted PVR direct line proof has no matching worst-path report')
    return {name: str(slack) for name, slack in minimum.items()}


# The City implementation trades block RAM for logic. FLP-10000 is a
# utilization advisory. The individual locations, packing and resource
# totals below belong only to the same compiled City database and image.
CITY_RAM_REPORTS = {
    wet_routes_signoff.COMBINED_RECORD: (
        '4ca737236c22b7a6d7d2bf33ebe4d35a242a908b4b1dcf8ff434da407edfcd92',
        'ef768b9f4a528bc92c847ca3511405088e594e2a6c20d47df398389cde8c8b3a'),
    # Each record binds the two native reports from a single placement.
    wet_routes_signoff.CITY_RECORD: (
        '5115335f0b455c63f1d1bd105b9c07794badc70e56b50e50a84adb8045b93579',
        '3d246c79618a7fd56e4282322794a3765f84f2966b3c1df8048e2e451062c131'),
    wet_routes_signoff.ROAD_RECORD: (
        'c5b7eb80a6e4bef23787bd27ae49d5fb49232fcb863bf9822b9c33278afb4674',
        '2d29e802ced1b1b00955219669c058f42661f5a642cd1ddc30c2b406ec25779d'),
    wet_routes_signoff.OPB_RECORD: (
        '9e7a924f70a8ef677818d6ae68f566b405aab5d1863a2dc5ece782a83fca1dbd',
        '1f14198b5f979cb27b4246f3007c0796a858d5373707ef4a776ab510f47189e6'),
    wet_routes_signoff.DISC_RECORD: (
        'e37ef3ab9f3731da357271747209db51878b7b34d37502692cb224b21d9ea905',
        '7999ceaa0b94a28e538633c5d24b80f493d08ed1af375f8c4369021a11e40587'),
}
CITY_RAM_GROUPS = {
    # Under-10% M20Ks, followed by implemented bits in those blocks.
    GUEST + 'console|machine|renderer.frame|': (58, 24120),
    GUEST + 'console|machine|renderer.framebuffer|': (8, 1024),
    GUEST + 'console|machine|system_cpu|': (43, 8928),
    GUEST + 'console|gdrom|': (25, 14672),
    GUEST + 'console|wave_service|': (22, 10392),
    GUEST + 'console|aica|': (7, 4736),
    GUEST + 'memory|emif_lpddr4b|': (7, 8288),
    GUEST + 'memory|loader_jtag|': (1, 512),
    'soc_inst|subsys_periph|': (9, 2360),
    'soc_inst|mm_interconnect_0|': (2, 768),
}
RAM_COLUMNS = ['Physical RAM Location', 'Physical RAM Usage Bits',
               'Physical RAM Usage Percentage', 'Logical RAM Name']


def fitter_ram_table(text, title):
    sections = re.split(r'^; ' + re.escape(title) + r' +;$', text, flags=re.M)
    require(len(sections) == 2, 'missing or duplicate ' + title)
    rows = [[x.strip() for x in line.split(';')[1:-1]]
            for line in sections[1].split('\n\n', 1)[0].splitlines() if line.startswith(';')]
    require(rows and all(len(r) == len(rows[0]) for r in rows), 'malformed ' + title)
    return rows[0], rows[1:]


def reconcile_m20ks(logical, physical, warnings):
    # A logical memory can span several blocks. A physical site can hold
    # halves of two memories. Check capacity and bit conservation for each
    # connected set of memories, including the GD-ROM snapshot banks.
    owners = defaultdict(set)
    for name, (sites, bits, blocks) in logical.items():
        require(sites and len(set(sites)) == len(sites) and bits > 0, 'invalid logical M20K')
        for site in sites:
            owners[site].add(name)
    sizes, expected = {}, {}
    for site, raw_bits, percent, names in physical:
        require(site in owners and site not in sizes and re.fullmatch(r'M20K_X\d+_Y\d+_N0', site),
                'unmapped or duplicate physical M20K')
        occupants = names.split(', ')
        require(1 <= len(occupants) <= 2 and len(occupants) == len(owners[site]) and
                set(occupants) == owners[site], 'physical M20K owners differ')
        bits = int(raw_bits)
        rate = format(Decimal(bits) * 100 / 20480, '.1f')
        require(0 < bits <= 20480 and percent == rate, 'wrong physical M20K occupancy')
        sizes[site] = bits
        if bits < 2048:
            expected[site] = [site, raw_bits, rate.removesuffix('.0'), names, '']
    require(sizes.keys() == owners.keys(), 'missing physical M20K')
    for sites, _, blocks in logical.values():
        require(sum(Decimal(1) / len(owners[s]) for s in sites) == blocks,
                'wrong M20K allocation per logical RAM')
    pending = set(logical)
    while pending:
        stack, group, sites = [pending.pop()], set(), set()
        while stack:
            name = stack.pop()
            group.add(name)
            for site in logical[name][0]:
                sites.add(site)
                for other in owners[site] & pending:
                    pending.remove(other)
                    stack.append(other)
        require(sum(sizes[s] for s in sites) == sum(logical[n][1] for n in group),
                'physical and logical M20K bit totals differ')
    require(sorted(expected.values()) == sorted(warnings), 'FLP-10000 differs from fitted occupancy')
    return owners


def city_ram_finding(fit, project, drc):
    combined = wet_routes_signoff.combined_fit(fit)
    record = (wet_routes_signoff.COMBINED_RECORD if combined else
              wet_routes_signoff.OPB_RECORD if wet_routes_signoff.opb_fit(fit) else
              wet_routes_signoff.city_record(fit))
    require(record in CITY_RAM_REPORTS, 'M20K resource review requires the exact City fit')
    fitter_sha, drc_sha = CITY_RAM_REPORTS[record]
    report = project / 'output_files/golden_top.fit.rpt'
    require(report.is_file() and not report.is_symlink(), 'missing or linked City fitter report')
    data = report.read_bytes()
    require(hashlib.sha256(data).hexdigest() == fitter_sha and
            hashlib.sha256(drc.encode()).hexdigest() == drc_sha and
            fit['fit']['artifacts'].get('project/output_files/golden_top.tq.drc.signoff.rpt') == drc_sha,
            'City RAM reports differ from the fitted image')
    return check_city_ram_tables(data.decode(), drc, combined=combined,
                                 disc=record == wet_routes_signoff.DISC_RECORD)


def check_city_ram_tables(text, drc, *, disc=False, combined=False):
    require(not (disc and combined), 'ambiguous City RAM profile')
    header, summary = fitter_ram_table(text, 'Fitter RAM Summary')
    columns, physical = fitter_ram_table(text, 'Fitter Physical RAM Information')
    warning_columns, rows = machine_findings.table(drc, 'FLP-10000')
    expected_groups = CITY_RAM_GROUPS
    if combined:
        # Project the reviewed disc RAM inventory onto the surviving owners.
        # The first 19 columns include mode, both ports, implementation bits
        # and fractional allocation. Physical placement is checked below.
        rows_digest = hashlib.sha256(json.dumps(sorted(row[:19] for row in summary),
                                                separators=(',', ':')).encode()).hexdigest()
        require(rows_digest == '332bd55062c9efa6201aa9fb50b47e89c67332b168db012402c4672246683c62',
                'changed combined City logical RAM inventory')
        removed = {GUEST + 'console|gdrom|', GUEST + 'memory|loader_jtag|'}
        expected_groups = {name: counts for name, counts in CITY_RAM_GROUPS.items() if name not in removed}
        expected_groups.update({
            GUEST + 'console|machine|renderer.frame|': (52, 22648),
            GUEST + 'console|machine|system_cpu|': (41, 8704),
            GUEST + 'console|aica|': (8, 4928),
        })
    summary_count = 199 if combined else 222 if disc else 217
    warning_count = 149 if combined else 182
    logical_count = 162 if combined else 185 if disc else 181
    occupied = 294 if combined else 317 if disc else 313
    paired = 2 if combined else 15
    bits_used = 2002152 if combined else 1807384 if disc else 1774616
    palette = {GUEST + 'console|machine|renderer.frame|raster|texture_raster.sampler|'
               f'palette_bytes[{i}].entries_rtl_rtl_0|auto_generated|altera_syncram_impl1|ALTERA_SYNCRAM'
               for i in range(4)} if disc else set()
    if combined:
        palette = {GUEST + 'console|machine|renderer.frame|raster|texture_raster.sampler|'
                   'palette_rtl_0|auto_generated|altera_syncram_impl1|ALTERA_SYNCRAM'}
    require(len(header) == 29 and header[:2] == ['Name', 'Type'] and
            header[17:19] == ['Implementation Bits', 'M20K blocks'] and header[21] == 'Location' and
            columns == RAM_COLUMNS and warning_columns == RAM_COLUMNS + ['Waived'] and
            len(summary) == summary_count and len(physical) == occupied and
            unwaived_violations(drc, 'FLP-10000') == len(rows) == warning_count, 'wrong City RAM report geometry')
    # Quartus lists the 16 explicit I-cache valid banks in the allocation
    # summary with zero implementation bits and omits them from the physical
    # usage table. Account for their sites separately from the populated blocks.
    banks = {GUEST + f'console|machine|system_cpu|cpu|icache|validity|bank[{i}].ram|'
             'auto_generated|altera_syncram_impl1|ALTERA_SYNCRAM' for i in range(16)}
    reserved, logical = set(), {}
    for row in summary:
        if row[1] == 'MLAB':
            continue
        name, sites = row[0], row[21].split(', ')
        require(row[1] == 'M20K' and name not in logical, 'wrong RAM type or duplicate logical RAM')
        if name in banks:
            require(row[2] == 'True Dual Port' and row[4:6] == ['16', '1'] and
                    row[17:19] == ['0', '1.000'] and len(sites) == 1, 'wrong I-cache validity RAM')
            banks.remove(name)
            reserved.add(sites[0])
        else:
            if combined and name in palette:
                require(row[2:8] == ['Simple Dual Port', 'Single Clock', '1024', '32', '1024', '32'] and
                        row[17:19] == ['32768', '2.000'] and len(sites) == len(set(sites)) == 2,
                        'wrong packed City palette RAM')
            elif name in palette:
                require(row[2:8] == ['Simple Dual Port', 'Single Clock', '1024', '8', '1024', '8'] and
                        row[17:19] == ['8192', '1.000'] and len(sites) == 1, 'wrong City palette byte RAM')
            logical[name] = sites, int(row[17]), Decimal(row[18])
    owners = reconcile_m20ks(logical, physical, rows)
    require(palette <= logical.keys() and all(owners[site] == {name} for name in palette for site in logical[name][0]),
            'missing or shared City palette byte bank')
    require(not banks and len(reserved) == 16 and reserved.isdisjoint(owners) and
            len(logical) == logical_count and len(owners) == occupied and
            sum(len(names) == 2 for names in owners.values()) == paired and
            sum(int(r[1]) for r in physical) == bits_used, 'City RAM inventory changed')
    totals = defaultdict(lambda: [0, 0])
    for site, bits, _, _, _ in rows:
        groups = [prefix for prefix in expected_groups if all(n.startswith(prefix) for n in owners[site])]
        require(len(groups) == 1, 'unexpected M20K resource warning')
        totals[groups[0]][0] += 1
        totals[groups[0]][1] += int(bits)
    require({k: tuple(v) for k, v in totals.items()} == expected_groups,
            'City M20K utilization by subsystem differs')
    return {'id': 'FLP-10000', 'violations': len(rows), 'basis': 'de25-city-m20k-utilization-v1',
            'fitter_sha256': hashlib.sha256(text.encode()).hexdigest(),
            'drc_sha256': hashlib.sha256(drc.encode()).hexdigest(), 'rows': rows,
            'allocated_m20ks': len(owners) + len(reserved), 'reserved_validity_banks': sorted(reserved),
            'under_ten_percent_blocks_and_bits': dict(totals)}


def combined_lerp_dsps(text):
    """Account for each channel of the two bilinear passes, including packed outputs."""
    columns, rows = fitter_ram_table(text, 'Fixed Point DSP Register Packing Details')
    require(len(rows) == 118 and len({row[0] for row in rows}) == len(rows) and
            columns[:3] == ['Name', 'Mode', 'Register Usage'] and columns[25:26] == ['Output Register'] and
            columns[5:10] == ['AX/CoefSelA', 'AY/ScanIn', 'AZ', 'BX/CoefSelB', 'BY/ScanIn'],
            'unexpected combined City DSP inventory')
    selected = {}
    for axis in ('filter_sum', 'vertical_sum'):
        for lane in range(4):
            signal = SAMPLER + f'{axis}[{lane}][5..12]'
            # Quartus can retime the final vertical lane across the multiply
            # and pack the next blended_texel register into the output.
            blended = SAMPLER + f'blended_texel[{8*lane}..{8*lane+7}]'
            matches = [row for row in rows if row[0].startswith(SAMPLER) and
                       row[1:3] == ['Sum of two 18x18', 'partially registered'] and
                       (row[25] == signal or (axis == 'vertical_sum' and row[25] == blended and
                                              all(row[i] == signal for i in (5, 6, 8, 9))))]
            require(len(matches) == 1, 'missing or duplicated sampler DSP for ' + signal)
            selected[signal] = matches[0][0]
    require(len(set(selected.values())) == 8, 'shared combined sampler DSP')
    return selected


def combined_area_resources(project):
    output = project / 'output_files'
    report = output / 'golden_top.fit.rpt'
    drc = output / 'golden_top.tq.drc.signoff.rpt'
    require(all(p.is_file() and not p.is_symlink() for p in (report, drc)), 'missing combined City reports')
    text = report.read_bytes().decode()
    finding = check_city_ram_tables(text, drc.read_bytes().decode(), combined=True)
    return {'fitter_sha256': finding['fitter_sha256'], 'drc_sha256': finding['drc_sha256'],
            'allocated_m20ks': finding['allocated_m20ks'], 'lerp_dsps': combined_lerp_dsps(text)}


def review_findings(drc, loads, pvr_endpoints, *, wet_endpoints=(), raster_control=None):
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
        elif raster_control is not None:
            require(rows == [raster_control] and raster_control == RoadControllerPhysicalProof.CONTROL_ROW,
                    'mixed raster control differs from the verified native loads')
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
    'golden_top.v': 'd5a79e410e65e0c97bee37a70c618442a9e1f87875f3bbb75ff18a792e839056',
    'dreamcast/de25nano_dreamcast.sv': '2d9f52aab1af4fb8a8a593fe7234303483f605e4c949eb73b5449bce300f938e',
    # Generated wrapper with the selected G2/PCM/ARM and wave service wiring.
    'dreamcast/fes_de25_dreamcast_system.sv': 'e010f63d828421da2d154b39923634ae83af6634cad5c5920a064fdfe3cd03f2',
    # Historical non-City fitted sampler. A new derivation needs a fitted review.
    'dreamcast/fes_holly_texture.sv': '4c1a525af92de385c8eb54c2eaba3808d9662783e498349f7c485edd6734a112',
}


def reviewed_sources(gdrom, live_video, wip=False, *, native_aica=False, aica_sdram=False, aica_audio=False,
                     wet=False, city_renderer=False):
    require(not city_renderer or all((wet, gdrom, live_video, wip, native_aica, aica_sdram, aica_audio)),
            'City Escape requires the fixed wet WIP profile')
    require(not aica_audio or all((gdrom, live_video, wip, native_aica, aica_sdram)),
            'AICA audio only applies to the managed live Dreamcast SDRAM profile')
    return (SOURCES | (GDROM_WRAPPERS if gdrom else {}) | (LIVE_VIDEO_WRAPPERS if live_video else {}) |
            (WIP_WRAPPERS if wip else {}) | (NATIVE_AICA_WRAPPERS if native_aica else {}) |
            (SDRAM_WRAPPERS if aica_sdram else {}) |
            (WIP_AICA_WRAPPERS[aica_sdram] if wip and native_aica else {}) |
            (AICA_AUDIO_WRAPPERS if aica_audio else {}) | (AICA_WET_WRAPPERS if wet else {}) |
            (holly_city.SIDECAR_SOURCES if city_renderer else {}))


def verify_reviewed_source(project, name, expected):
    path = project / name
    require(path.is_file() and not path.is_symlink() and a.sha(path) == expected,
            'reviewed compiled source changed: ' + name)


# The fitted reviews were authored on the full SCI and SCIF.
STUB_SERIAL_REVIEW = 'the serial stub variant has no fitted signoff'


def record_hps_only_loader(record):
    p = record['parameters']
    if LOADER_HOST_KEY not in p:
        return False
    require(p[LOADER_HOST_KEY] == LOADER_HOST_HPS_ONLY and p.get(WET_WIP_KEY) == WET_WIP_PROFILE,
            'unknown loader host selection')
    return True


def record_playable_profile(record):
    """Validate synthesis inputs. A package also needs its own fitted admission."""
    require(record['parameters'].get(PLAYABLE_KEY) == PLAYABLE_PROFILE and record_audio(record),
            'expected a playable Dreamcast build')
    return True


def record_wet_profile(record, *, diagnostic_only=False):
    p = record['parameters']
    playable = PLAYABLE_KEY in p
    if playable:
        require(not diagnostic_only and p.get(WET_WIP_KEY) == WET_WIP_PROFILE and
                p.get('identity_policy') == DESIGN_V2 and record.get('format') == 2 and
                holly_city.soul_combat_sources(record['source_inputs']) in holly_city.BURST_SOURCE_VARIANTS,
                'playable Dreamcast requires the fixed burst renderer and ordinary review')
        # A marker added to an existing measurement is not a new design.
        encode_build_record(record)
    city_keys = {holly_city.KEY, holly_city.TA_RESET_KEY, 'holly_city_sampler_sha256'}
    if WET_WIP_KEY not in p:
        require(not city_keys.intersection(p), 'City Escape requires the fixed wet WIP profile')
        return False
    selected = {
        WET_WIP_KEY: WET_WIP_PROFILE, 'seed': WET_WIP_SEED, 'cpu_clock_hz': 200_000_000,
        'dreamcast_hps_io_compatibility': wet_hps_compat.POLICY,
        'holly_clock_hz': 100_000_000, 'dreamcast_aica_wet_dsp': 'experimental-g2-wet-v1',
        'dreamcast_aica_wave_service': 'experimental-open-dma-v1',
        'dreamcast_gdrom_snapshot_storage': build.GDROM_SNAPSHOT_STORAGE,
        'dreamcast_scanout_reset': 'first-lock-split-v1',
        'minimal_scanout': True,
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
    if playable or "dreamcast_cpu_capture" in p:
        from boards.de25nano.dreamcast import cpu_capture
        require((playable or diagnostic_only) and p.get(cpu_capture.KEY) == cpu_capture.POLICY
                and build.MMU_OFF_KEY in p, 'CPU HDMI requires the private MMU-off measurement')
        selected['dreamcast_hps_read_fifo'] = cpu_capture.FIFO_POLICY
        selected[cpu_capture.WRITE_FIFO_KEY] = cpu_capture.WRITE_FIFO_POLICY
    else:
        require('dreamcast_hps_write_fifo' not in p, 'write FIFO storage requires the CPU HDMI profile')
    require(p.get('minimal_scanout') is True and 'dreamcast_response_fifo' not in p,
            'Dreamcast wet profile requires minimal_scanout without the CDC response FIFO')
    if build.MMU_OFF_KEY in p:
        require((playable or diagnostic_only) and p.get(build.MMU_OFF_KEY) == build.MMU_OFF_POLICY and
                "sh4_mmu_cam_storage" not in p and holly_city.KEY in p and
                p.get("dreamcast_lean_telemetry") == build.LEAN_TELEMETRY_POLICY and
                record_hps_only_loader(record),
                "MMU-off requires the private lean City measurement profile")
        del selected["sh4_mmu_cam_storage"]
        selected[build.MMU_OFF_KEY] = build.MMU_OFF_POLICY
    if city_keys.intersection(p):
        selected.update(holly_city.record_fields(record.get('source_inputs', {}),
                                                 preserve_ta_reset=holly_city.TA_RESET_KEY in p))
    soul_picker = (p.get('minimal_scanout') is True and
                   p.get('dreamcast_lean_telemetry') == 'de25-gdrom-live-counters-v1' and
                   record_hps_only_loader(record) and holly_city.soul_combat_source(record['source_inputs']))
    if holly_city.SOUL_COMBAT_ROUTE_KEY in p or soul_picker:
        require(soul_picker, 'invalid Soul combat routability profile')
        selected[holly_city.SOUL_COMBAT_ROUTE_KEY] = holly_city.SOUL_COMBAT_ROUTE_VALUE
    if 'optimization_technique' in p:
        selected['optimization_technique'] = WET_OPTIMIZATION_TECHNIQUE
    if playable:
        selected.update({
            PLAYABLE_KEY: PLAYABLE_PROFILE, cpu_capture.KEY: cpu_capture.POLICY,
            DREAMCAST_WET_REVIEW_ROLE_KEY: DREAMCAST_WET_REVIEW_ROLE_V1,
            LOADER_HOST_KEY: LOADER_HOST_HPS_ONLY, build.LEAN_TELEMETRY_KEY: build.LEAN_TELEMETRY_POLICY,
            'dreamcast_soul_hold_closure': True, 'optimization_technique': WET_OPTIMIZATION_TECHNIQUE,
            'system_clock_hz': 100_000_000, 'pixel_clock_hz': 74_250_000, 'rtc_power_on_seconds': build.GDROM_RTC,
            'f2sdram_master_profile': 'scanout-only', 'identity_policy': DESIGN_V2,
            **holly_city.record_fields(record['source_inputs'], preserve_ta_reset=True),
        })
        # The launcher has one peripheral set. Even a disabled diagnostic
        # selector or a new, unreviewed parameter changes this contract.
        shell = {
            'device', 'execution_sha256', 'fabric_initiator_policy', 'fifo_reset_sharing',
            'fitter_density_packing_effort', 'hdmi_output_policy', 'hdmi_output_reset_review_policy',
            'hdmi_video_timing_policy', 'optimization_mode', 'reset_release_timing', 'signoff_policy',
            'source_closure_policy', 'threads', 'toolchain_pins',
        }
        selected.update(AUDIO_INPUTS)
        for key, value in (
            (build.NO_USER_BREAK_KEY, build.NO_USER_BREAK_POLICY),
            (build.STUB_SERIAL_KEY, build.STUB_SERIAL_POLICY),
        ):
            if key in p:
                selected[key] = value
        require(p.keys() == selected.keys() | shell, 'unexpected playable Dreamcast options')
    require(all(type(p.get(key)) is type(value) and p.get(key) == value for key, value in selected.items()),
            'unknown fixed wet WIP profile inputs')
    return True



# Private diagnostic. Only the exact frozen build can request this reader.
MVC_RECORD = '809d63daaebed610efe655e9042481fe658d7e8788ddf599f36b618daa16486e'
MVC_PAYLOAD = '1b3d13789c047b78d6015b39bc7b9265f150bbd565b710334db5dad3c5b60a8a'
MVC_RESULT = '50d399a42faea89a0c62d43f9a406a15a0cc09586797d5bd3d85926e7ac13ed2'
MVC_POLICY = 'de25-dreamcast-mvc2-9e9bf5c85-v1'


def mvc_record(record):
    return (record['parameters'].get('minimal_scanout') is True and
            hashlib.sha256(encode_build_record(record)).hexdigest() == MVC_RECORD)


def mvc_sources(record):
    sources = record['source_inputs']
    require(all(sources.get(k) == v for k, v in holly_city.MVC2_POLYGON_READ_SOURCES.items()), 'MVC2 inputs changed')
    expected = holly_city.fitted_source_hashes(sources)
    expected['dreamcast/' + holly_city.SYSTEM_RTL] = holly_city.MVC2_SYSTEM_VARIANTS[1][1]
    return expected


def mvc_ledger(result, drc):
    findings = []
    ledger = result['offline_rule_checks']
    require(len(ledger) == 14 and sum(result['findings'].values()) == 721 and
            set(ledger) == set(result['findings']), 'MVC2 rule census changed')
    for rule, item in sorted(ledger.items()):
        columns, rows = machine_findings.table(drc, rule)
        raw = json.dumps([columns, *rows], separators=(',', ':')).encode()
        require(hashlib.sha256(raw).hexdigest() == item['table_sha256'] and
                len(rows) == item['rows'] == result['findings'][rule] and all(not row[-1] for row in rows),
                'MVC2 detail table changed: ' + rule)
        # Native MENU verifies these three jointly with the board reports.
        if rule not in {'RDC-50003', 'TMC-20011', 'TMC-20012'}:
            findings.append(dict(id=rule, violations=len(rows), basis=item['review'],
                                 columns=columns, rows=rows, table_sha256=item['table_sha256']))
    return findings


def verify_mvc(directory, review):
    review = Path(review)
    evidence = review / 'dreamcast-sidecar' / 'mvc-poly'
    replay = Path(__file__).resolve().parents[5] / 'scripts/dreamcast_mvc_9e/replay.py'
    record = (directory.parent / 'build-inputs.json').read_bytes()
    fields = json.loads(record)
    require(mvc_record(fields) and
            record == encode_build_record(fields) and record_audio(fields), 'wrong MVC2 fit')
    receipt = review / 'receipt.json'
    require(a.sha(receipt) == '49d4a6d9306e7c58838395655b0c81acf3ed0345ad09062c57b629f9157e21e4',
            'changed MVC2 native review')
    before = a.bindings(directory)
    project = directory / CONTROLLER_PROJECT
    payload = project.parent / 'linux-boot.core.rbf'
    sources = mvc_sources(fields)
    for name, digest in sources.items():
        verify_reviewed_source(project, name, digest)
    verify_audio_sources(project, fields['source_inputs'], wet_parameters=fields['parameters'])
    command = json.loads(receipt.read_bytes())['command']
    tool = Path(command[0])
    require(tool.is_absolute() and tool.name == 'quartus_sta' and tool.parent.name == 'bin',
            'invalid MVC native STA tool')
    quartus_root = tool.parents[2]
    import sys
    raw = subprocess.check_output(
        [sys.executable, '-B', replay, directory, evidence, quartus_root],
        timeout=660, env={'PATH': os.defpath + ':/usr/local/bin'})
    require(hashlib.sha256(raw).hexdigest() == MVC_RESULT, 'MVC2 replay mismatch')
    result = json.loads(raw)
    require(result['offline_review'] == 'PASS' and result['timing'] == 180 and
            result['build_record'] == MVC_RECORD and result['payload'] == a.sha(payload) == MVC_PAYLOAD and
            result['revision'] == fields['revision'], 'MVC2 evidence mismatch')
    drc = (project / 'output_files/golden_top.tq.drc.signoff.rpt').read_text()
    hps = wet_hps_compat.verify_fitted(
        project.parent, evidence / 'proof/hps/reports', tool.with_name('quartus_pfg'),
        record, receipt_sha256='7bd1dee21f635aa52a5c59997f774278687e75449ce674f7522e57f755d00f90')
    observations = result['audio']
    require(before == a.bindings(directory), 'MVC2 fitted inputs changed during review')
    return dict(policy=MVC_POLICY, replay_sha256=MVC_RESULT, evidence=result,
                reset_rows=reset_rows(drc, True, wet=True, hps_only=True), findings=mvc_ledger(result, drc),
                aica_audio_timing=dict(policy=audio_signoff.POLICY, **observations),
                wet_fit=dict(record_sha256=MVC_RECORD, payload_sha256=MVC_PAYLOAD,
                             city_compiled_sha256=sources, hps_io_compatibility=hps,
                             proof_policies={'mvc2': MVC_POLICY}))


AUDIO_INPUTS = {
    'dreamcast_audio': audio.POLICY, 'core_id': 'fes.dreamcast',
    'programming_profile': 'de25-linux-dreamcast-v1', 'hps_initialization': 'HPS FIRST',
    'firmware_transport': 'de25-hps-boot-v1', 'gdrom_transport': 'de25-hps-readonly-v1',
    'dreamcast_video': 'bank-b-rgb565-rgb888-xrgb8888-720p-v3', 'dreamcast_aica': 'fabric-arm-boot-board-sdram-v1',
}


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
    require(record.get('recipe') == RECIPE and parameters.get('standard_core', False) is False and
            all(parameters.get(key) == value for key, value in AUDIO_INPUTS.items()),
            'unknown managed Dreamcast audio selection')
    return True


# Reader da6e93857 verified the retained seed-4 fit of 0944a43cc. Bind
# the whole report, including native receipt hashes, independently of JSON
# formatting. A new review or placement needs its own admission decision.
COMBINED_TIMING = '49529497f07b03e07690e27ab25019be8bb56e117930c527e8119d3f8f656fb4'


def require_wet_admission(record, timing, payload, *, wip, live_video):
    require(build.STUB_SERIAL_KEY not in record['parameters'], STUB_SERIAL_REVIEW)
    timing = timing or {}
    combined = record_hps_only_loader(record)
    mvc = mvc_record(record)
    if mvc:
        report = json.dumps(timing, sort_keys=True, separators=(',', ':'), allow_nan=False).encode()
        require(combined and record_wet_profile(record) and
                hashlib.sha256(report).hexdigest() == '2f1cf411a8f242cf71d3e04c706b30866917ee6d25d1487580474ff1aa9a1d46' and
                payload is not None and a.sha(payload) == MVC_PAYLOAD and
                timing['all_reported_timing_pass'] and len(timing['timing_checks']) == 180 and
                not timing['unreviewed_failed_rules'] and all(row['waived'] == 0 for row in timing['rules']),
                'MVC2 expected exact reviewed diagnostic fit and payload')
    elif combined:
        require(hashlib.sha256(encode_build_record(record)).hexdigest() == wet_routes_signoff.COMBINED_RECORD
                and combined_area_record(record), HPS_ONLY_LOADER_REVIEW)
        report = json.dumps(timing, sort_keys=True, separators=(',', ':'), allow_nan=False).encode()
        require(hashlib.sha256(report).hexdigest() == COMBINED_TIMING and
                payload is not None and a.sha(payload) == wet_routes_signoff.COMBINED_RBF,
                'combined City report or payload differs from the reviewed fit')
    review = timing.get('async_input_review', {}).get('dreamcast_sidecar_review', {})
    seal = review.get('wet_fit', {})
    if mvc:
        require(review.get('policy') == MVC_POLICY and review.get('replay_sha256') == MVC_RESULT,
                'wrong MVC2 evidence')
    policies = {'mvc2': MVC_POLICY} if mvc else {name: helper.POLICY for name, helper in wet_review_jobs().items()}
    require(wip and live_video and timing.get('package_timing_admission') is True and
            seal.get('record_sha256') == hashlib.sha256(encode_build_record(record)).hexdigest() and
            seal.get('payload_sha256') == a.sha(payload) and
            seal.get('proof_policies') == policies,
            'fixed wet WIP profile has no fitted package admission for this record and payload')
    city = holly_city.KEY in record['parameters']
    expected = holly_city.fitted_source_hashes(record['source_inputs']) if city else {}
    if mvc:
        expected = mvc_sources(record)
    elif combined:
        expected['dreamcast/' + holly_city.SYSTEM_RTL] = holly_city.HPS_ONLY_SYSTEM_SHA256
    require(('city_compiled_sha256' in seal) == city and
            (not city or seal['city_compiled_sha256'] == expected),
            'City Escape fitted sources and native DSP IP differ from the package record')
    wet_hps_compat.verify_payload(seal.get('hps_io_compatibility'), encode_build_record(record), payload)
    return combined


def verify_audio_sources(project, source_inputs, *, wet_parameters=None):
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
    if wet_parameters is not None:
        # The first wet fits used the synthesis default. Bind each record to
        # its own compiled QSF so a missing or added override fails review.
        expected = [WET_OPTIMIZATION_TECHNIQUE] if 'optimization_technique' in wet_parameters else []
        require([value for kind, value in assignments if kind == 'OPTIMIZATION_TECHNIQUE'] == expected,
                'wet synthesis technique differs from the build record')
    require([value for kind, value in assignments if kind == 'TOP_LEVEL_ENTITY'] == ['golden_top'],
            'audio top-level entity changed')
    for compiled, kind in AICA_AUDIO_QSF.items():
        selected = [(t, value) for t, value in assignments if Path(value).name == Path(compiled).name]
        require(selected == [(kind, compiled)], 'audio compiled assignment changed: ' + compiled)
    return compiled_sources


def verify_project_sources(project, *, gdrom, live_video, wip=False, native_aica=False, aica_sdram=False,
                           aica_audio=False, source_inputs=None, wet=False, city_renderer=False, jtag_loader=True):
    sources = reviewed_sources(gdrom, live_video, wip, native_aica=native_aica,
                               aica_sdram=aica_sdram, aica_audio=aica_audio, wet=wet, city_renderer=city_renderer)
    if not jtag_loader:
        require(wet, 'removing the JTAG loader requires the fixed wet WIP profile')
        sources = sources | HPS_ONLY_LOADER_WRAPPERS
    if (city_renderer and wet and source_inputs and holly_city.soul_combat_sources(source_inputs) in
            (holly_city.SOUL_ISP_PACK_SOURCES, holly_city.SOUL_PERSPECTIVE_SOURCES,
             holly_city.SOUL_REGION_SERVICE_SOURCES, holly_city.SOUL_LEAN_AICA_SOURCES,
             holly_city.MAIN_CPU_HDMI_SOURCES)):
        sources['dreamcast/' + holly_city.SYSTEM_RTL] = holly_city.board_source_hashes(
            source_inputs, hps_only_loader=not jtag_loader)[holly_city.SYSTEM_RTL]
    names = ('dreamcast/de25nano_dreamcast.sv', 'dreamcast/fes_de25_dreamcast_system.sv',
             'dreamcast/fes_holly_texture.sv', 'dreamcast/fes_holly_texture_cache.sv')
    if aica_audio:
        names += tuple(name for name in AICA_AUDIO_WRAPPERS if name not in names)
    for name in names:
        verify_reviewed_source(project, name, sources[name])
    if aica_audio:
        verify_audio_sources(project, source_inputs)


# Only the joint City variant has this source and reset topology. Individual
# measurement profiles have separate guards. This is not package admission.
HPS_EMIF = 'dreamcast/dreamcast_emif_b/synth/dreamcast_emif_b.v'
HPS_EMIF_SHA256 = 'ad93e0af2abdb0216eb9b2f1144d33ff4a8de368376ad77d30699433ff93a904'


def combined_area_record(record):
    p = record['parameters']
    if build.LEAN_TELEMETRY_KEY not in p:
        require(not record_hps_only_loader(record), HPS_ONLY_LOADER_REVIEW)
        return False
    require(record_hps_only_loader(record) and p[build.LEAN_TELEMETRY_KEY] == build.LEAN_TELEMETRY_POLICY
            and holly_city.KEY in p and holly_city.TA_RESET_KEY in p and record_wet_profile(record),
            'lean telemetry has no fitted review outside combined HPS-only City')
    return True


def combined_area_sources(project, sources):
    # The shell still contains jtag_subsys. Only the Bank B master is absent.
    local = project / 'dreamcast'
    receipt = json.loads((project.parent / 'inputs.json').read_bytes())['dreamcast']
    for data in (receipt, receipt['board_inputs']):
        require(data.get(LOADER_HOST_KEY) == LOADER_HOST_HPS_ONLY and
                data.get(build.LEAN_TELEMETRY_KEY) == build.LEAN_TELEMETRY_POLICY,
                'wrong combined area staging receipt')
    for qsf in (project / 'golden_top.qsf', local / 'de25nano_dreamcast.qsf'):
        text = qsf.read_text()
        require([line for line in text.splitlines() if 'FES_DC_LEAN_TELEMETRY' in line] ==
                [build.LEAN_TELEMETRY_MACRO] and 'loader_jtag' not in text and 'jtag.sdc' not in text,
                'wrong combined area QSF')
    require(not any(os.path.lexists(path) for path in
                    (local / 'loader-jtag.tcl', project / JTAG_IP, project / (JTAG_IP.rstrip('/') + '.ip'))) and
            'loader-jtag.tcl' not in receipt['board_inputs']['source_sha256'] and
            not re.search('loader[-_]jtag', (local / 'prepare-emif.tcl').read_text()),
            'unexpected Bank B JTAG loader')
    return {name: digest for name, digest in sources.items() if not name.startswith(JTAG_IP)} | {
        HPS_EMIF: HPS_EMIF_SHA256, **HPS_ONLY_LOADER_WRAPPERS}


def bindings(directory):
    require(a.managed_dreamcast(directory), 'review requested outside the managed Dreamcast recipe')
    directory = Path(directory)
    project = directory / 'combined/hps/project'
    record = json.loads((directory.parent / 'build-inputs.json').read_bytes())
    # The fitted reviews were authored for the SH-4 with its break controller.
    require(build.NO_USER_BREAK_KEY not in record['parameters'], 'no user break has no fitted review')
    require(build.STUB_SERIAL_KEY not in record['parameters'], STUB_SERIAL_REVIEW)
    combined = combined_area_record(record)
    gdrom = record['parameters'].get('gdrom_transport') == 'de25-hps-readonly-v1'
    live_video = record['parameters'].get('dreamcast_video') == 'bank-b-rgb565-rgb888-xrgb8888-720p-v3'
    wip = record['parameters'].get('core_id') == 'fes.dreamcast'
    aica = record['parameters'].get('dreamcast_aica')
    aica_sdram = aica == 'fabric-arm-boot-board-sdram-v1'
    native_aica = aica == 'fabric-arm-boot-bank-b-v1' or aica_sdram
    aica_audio = record_audio(record)
    wet = record_wet_profile(record)
    city = holly_city.KEY in record['parameters']
    sources = reviewed_sources(gdrom, live_video, wip, native_aica=native_aica,
                               aica_sdram=aica_sdram, aica_audio=aica_audio, wet=wet, city_renderer=city)
    if combined:
        sources = combined_area_sources(project, sources)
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
        binding['audio_sources_sha256'] = verify_audio_sources(
            project, inputs, wet_parameters=record['parameters'] if wet else None)
    if wet:
        binding[WET_WIP_KEY] = WET_WIP_PROFILE
    if combined:
        receipt = json.loads(holly_city.checked_file(project.parent, 'inputs.json').read_bytes())['dreamcast']
        binding['city_compiled_sha256'] = (holly_city.verify_stage(project, record, receipt, hps_only_loader=True)
                                           | holly_city.verify_generated_ip(project))
        binding['combined_area_resources'] = combined_area_resources(project)
        binding[LOADER_HOST_KEY] = LOADER_HOST_HPS_ONLY
        binding[build.LEAN_TELEMETRY_KEY] = build.LEAN_TELEMETRY_POLICY
    elif city:
        binding['city_compiled_sha256'] = holly_city.verify_fitted_sources(project, record)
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


def signoff_command(tool, project, reports, pvr, trace_buses, *, wet=False, hps_only=False):
    require(not hps_only or (wet and not trace_buses), 'invalid HPS-only City review query')
    profile = 'wet-hps' if hps_only else 'wet' if wet else 'ordinary'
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
            str(len(trace_buses)), str(len(pairs) // 4), profile, *pairs, *trace_banks, *aliases,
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
    fit = bindings(directory)
    if wet_routes_signoff.opb_fit(fit):
        verify_opb_wave_join(proofs)
    if wet_routes_signoff.area_fit(fit):
        from boards.de25nano.dreamcast import wet_wave_cdc as wave
        handshake = proofs['mix-routes']['wave_handshake']
        release = proofs['wave-cdc']['timed_arcs']['request']
        pending = proofs['reset-roles']['area_pending_receivers']
        require(release['source'] == wave.REQ_COPY and release['d'] == wave.REQ_STAGE0+'|d' and
                wave.REQ_RELEASE+'~DUPLICATE' in handshake['state_and_level_replicas'] and
                handshake['bulk_live_release'] == wave.BULK_LIVE_RELEASE+'~DUPLICATE' and
                wet_reset.P in handshake['pending_reset_replicas'] and
                wet_reset.WAVE_REG+'group|sealed~DUPLICATE' in pending,
                'wave CDC, reset roles and fitted transition proof disagree')
    verify_wave_clear_join(proofs['reset-roles'], proofs['wave-cdc']['timed_arcs'])
    return proofs


def verify_opb_wave_join(proofs):
    from boards.de25nano.dreamcast import wet_wave_cdc as wave

    handshake = proofs['mix-routes']['wave_handshake']
    pending = handshake['pending']
    physical = proofs['reset-roles']['wide_pending_replica']
    timed = proofs['wave-cdc']['timed_arcs']
    release = timed['request']
    copies = handshake['state_and_level_replicas']
    require(physical['drc_binding']['layout'] == wet_reset.OPB_WIDE_LAYOUT and
            physical['advisory'] == wet_reset.PD and
            physical['data_sources'] == pending['data_sources'] == sorted(wet_reset.OPB_DATA_ROOTS) and
            pending['controller_receiver'] == GUEST+'controller_sync[1]' and
            pending['bridge_idle_inputs'] == [wave.REQ_BRIDGE+'host_state.IDLE'],
            'OPB pending reset and fitted control proof disagree')
    require(release['source'] == handshake['request_source'] == wave.REQ_COPY and
            release['d'] == wave.REQ_STAGE0+'|d' and wave.REQ_COPY in copies and
            wave.REQ_RELEASE+'~DUPLICATE' not in copies and wave.BASE+'~DUPLICATE' not in copies and
            timed['bulk_live_release'] == handshake['bulk_live_release'] == wave.BULK_LIVE_RELEASE and
            timed['bulk_completion_source'] == handshake['bulk_completion_source'] == wave.PREFIX+'bulk_completion',
            'OPB wave request, release or completion disagrees with fitted transitions')


def verify_city_wave_join(controller, proofs):
    from boards.de25nano.dreamcast import wet_wave_cdc as wave
    require(controller is not None, 'missing City fitted transition proof')
    handshake = controller['function']['wave_handshake']
    release = proofs['wave-cdc']['timed_arcs']['request']
    copies = handshake['state_and_level_replicas']
    pending = handshake['pending']
    physical = proofs['reset-roles']['wide_pending_replica']
    if controller['function'].get('policy') == DiscControllerFunctionalProof.POLICY:
        timed = proofs['wave-cdc']['timed_arcs']
        host = handshake['retimed_host']
        mix, routes = controller['function']['mixer'], proofs['mix-routes']
        require(mix['controller']==pending['controller_receiver'] and
                mix['verified_bank_bits']==routes['three_route_register_banks_bits']==144 and
                mix['transitions']==576 and routes['exact_route_output_mappings']==432 and
                routes['timing_rows']==3456 and
                routes['validated_source_replicas']==[wet_routes_signoff.IDLE+wet_routes_signoff.COPY] and
                set(routes['validated_source_replicas'])<=set(mix['validated_source_replicas']),
                'disc mixer timing and functional proof disagree')
        require(physical['drc_binding']['layout']==wet_reset.DISC_WIDE_LAYOUT and
                physical['advisory']==wet_reset.P and
                physical['data_sources']==pending['data_sources']==sorted(wet_reset.DISC_DATA_ROOTS) and
                pending['controller_receiver']==wet_reset.DISC_CONTROLLER_COPY and
                pending['controller_receiver'] in controller['function']['active_stage1'] and
                set(pending['bridge_idle_inputs'])==wet_reset.DISC_BRIDGE_IDLE and
                wet_reset.DISC_BRIDGE_IDLE | wet_reset.DISC_OWNER_INPUTS <= set(host['state_registers']) and
                set(handshake['pending_reset_replicas'])==wet_reset.DISC_INPUT_COPIES,
                'disc pending reset and fitted control proof disagree')
        require(release['source']==host['request_source']==handshake['request_source']==wave.REQ_BASE and
                release['d']==wave.REQ_STAGE0+'|d' and wave.REQ_COPY not in copies and
                wave.REQ_RELEASE+'~DUPLICATE' not in copies and wave.BASE+'~DUPLICATE' in copies and
                timed['bulk_live_release']==handshake['bulk_live_release']==wave.BULK_LIVE_RELEASE and
                timed['bulk_completion_source']==handshake['bulk_completion_source']==wave.PREFIX+'bulk_completion',
                'disc wave CDC and fitted transition proof disagree')
        return
    if controller['function'].get('policy') == RoadControllerFunctionalProof.POLICY:
        timed = proofs['wave-cdc']['timed_arcs']
        require(physical['drc_binding']['layout']==wet_reset.ROAD_WIDE_LAYOUT and
                physical['advisory']==wet_reset.P and
                physical['data_sources']==pending['data_sources']==sorted(wet_reset.ROAD_DATA_ROOTS) and
                pending['controller_receiver']==wet_reset.ROAD_CONTROLLER_COPY and
                pending['controller_receiver'] in controller['function']['active_stage1'] and
                pending['bridge_idle_inputs']==[wave.REQ_BRIDGE+'host_state.IDLE'] and
                wave.REQ_BRIDGE+'host_state.IDLE~DUPLICATE' in copies,
                'road pending reset and fitted control proof disagree')
        require(release['source']==handshake['request_source']==wave.REQ_COPY and
                release['d']==wave.REQ_STAGE0+'|d' and wave.REQ_COPY in copies and
                wave.REQ_RELEASE+'~DUPLICATE' not in copies and
                handshake['bulk_live_release']==timed['bulk_live_release']==wave.BULK_LIVE_RELEASE+'~DUPLICATE' and
                handshake['bulk_completion_source']==timed['bulk_completion_source']==wave.PREFIX+'bulk_completion' and
                wet_reset.P in handshake['pending_reset_replicas'],
                'road wave CDC and fitted transition proof disagree')
        return
    require(physical['drc_binding']['layout']==wet_reset.CITY_WIDE_LAYOUT and
            physical['data_sources']==pending['data_sources']==sorted(wet_reset.CITY_DATA_ROOTS) and
            pending['controller_receiver']==wet_reset.CITY_CONTROLLER_COPY and
            pending['controller_receiver'] in controller['function']['active_stage1'] and
            set(pending['bridge_idle_inputs'])==wet_reset.CITY_BRIDGE_IDLE and
            wet_reset.CITY_BRIDGE_IDLE<=set(handshake['retimed_host']['state_registers']),
            'City pending reset and fitted control proof disagree')
    require(release['source'] == handshake['retimed_host']['request_source'] == wave.REQ_COPY and
            release['d'] == wave.REQ_STAGE0+'|d' and wave.REQ_COPY in copies and
            wave.REQ_RELEASE+'~DUPLICATE' not in copies and
            handshake['bulk_live_release'] == wave.BULK_LIVE_RELEASE and
            wet_reset.P in handshake['pending_reset_replicas'],
            'City wave CDC and fitted transition proof disagree')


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


class ControllerPhysicalProof:
    """Exact a620 folded carrier identity; never a functional or seal decision."""
    G = "dreamcast_guest|"
    STAGE = G + "controller_sync[0]"
    BASE = G + "controller_sync[1]"
    CARRIER = BASE + "~DUPLICATE.comb"
    ALIAS = BASE + "~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y25_N0_I35_dff"
    RESET = G + "fabric_reset|sync_regs[1]"
    WIRE = RESET + "~_wirecell"
    LUT = G + "video_memory_reset~0"
    PLL = G + "fabric_pll|machine_pll|tennm_ph2_iopll"
    CLOCK_ROOT = PLL + "~c1cntr_reg"
    CLOCK = G + "fabric_pll|machine_pll_outclk1"
    ATOMS = {STAGE, BASE, CARRIER, ALIAS, RESET, WIRE, LUT, PLL}
    LOADS = (6162, "6629b35b09351295f1092408f39b7b87347e0735ce7959a21196a6dea69edb05")
    TMC_COLUMNS = ["Register Name", "Register Location", "Number of Endpoints", "Endpoint Centroid",
                   "Average Distance of Endpoints to Centroid", "Total Distance of Endpoints to Centroid (Tension)", "Waived"]
    ROLES = {"data": STAGE, "reset": RESET, "out": ALIAS}
    TIMING_KEYS = frozenset(product(wet_reset.CORNERS, ROLES, ('setup', 'hold')))

    @classmethod
    def need(cls, ok, message):
        if not ok:
            raise ValueError("controller ready: " + message)

    @classmethod
    def contents(cls, path):
        path = Path(path)
        cls.need(path.is_file() and not path.is_symlink(), "missing or linked report")
        return path.read_bytes()

    @classmethod
    def load_digest(cls, rows):
        return hashlib.sha256("".join("\t".join(x) + "\n" for x in sorted(rows)).encode()).hexdigest()

    @classmethod
    def advisory(cls, drc):
        """Select the exact unwaived folded pair, or leave legacy roots alone."""
        text = cls.contents(drc).decode()
        # Clean and older fits need not have a TMC-20602 detail table. Only
        # exact row-shaped decorated controller names activate this proof.
        named = set(re.findall(r"^;[ \t]*(" + re.escape(cls.BASE) +
                                         r"[^;\s]*)[ \t]*;", text, re.M))
        decorated = named - {cls.BASE, cls.BASE + "~DUPLICATE"}
        if not decorated:
            return None
        replicas = ControllerReplicaPhysicalProof
        replica_aliases = {r[0] for r in replicas.DRC_ROWS} - {replicas.LAB}
        city = next((p for p in (CityControllerPhysicalProof, RoadControllerPhysicalProof,
                                 DiscControllerPhysicalProof)
                     if decorated == {r[0] for r in p.DRC_ROWS} - {p.LAB}), None)
        cls.need(city is not None or decorated in ({cls.ALIAS}, replica_aliases), "unknown controller fitted alias")
        counts = re.findall(r"^; TMC-20602 - [^;]+; Low\s*;\s*(\d+)\s*;\s*(\d+)\s*;", text, re.M)
        cls.need(len(counts) == 1 and counts[0][1] == "0" and counts[0][0] != "0",
                 "malformed or waived native DRC inventory")
        columns, rows = machine_findings.table(text, "TMC-20602")
        cls.need(columns == cls.TMC_COLUMNS and counts[0][0] == str(len(rows))
                 and all(len(x) == len(columns) for x in rows) and len({r[0] for r in rows}) == len(rows)
                 and all(not row[-1] for row in rows), "malformed or waived native DRC inventory")
        related = [row for row in rows if row[0].startswith(cls.BASE)]
        if city:
            cls.need(a.sha(drc) == city.DRC_SHA, "unknown City controller report")
            return city.selection(related)
        if decorated == replica_aliases:
            return replicas.selection(related)
        expected = {(cls.BASE, "(72, 25)", "37622", "(62, 24)", "35", "1344088", ""),
                    (cls.ALIAS, "(72, 25)", str(cls.LOADS[0]), "(67, 20)", "18", "115803", "")}
        cls.need(len(related) == 2 and {tuple(row) for row in related} == expected,
             "DRC does not name exact unwaived controller base and alias")
        return next(row for row in related if row[0] == cls.ALIAS)

    @classmethod
    def report_names(cls):
        return {"native.tsv"} | {f"arc-{i:02d}.rpt" for i in range(len(cls.TIMING_KEYS))}

    @classmethod
    def inspect(cls, report_dir, drc):
        """Check physical identity and timing. Does not settle bypass Boolean polarity."""
        out = Path(report_dir)
        cls.need(out.is_dir() and not out.is_symlink() and {p.name for p in out.iterdir()} == cls.report_names(),
             "unexpected report inventory")
        groups = defaultdict(list)
        widths = {
            "ATOM": 4, "INPUT": 7, "KEY": 3, "OUTPUT": 6, "PIN": 2, "ROOT": 2, "CLOCK": 3,
            "QCOUNT": 1, "Q": 2, "ASYNC": 1, "STA": 3, "EDGE": 6, "TIME": 15, "POINT": 7,
        }
        for line in cls.contents(out / "native.tsv").decode().splitlines():
            category, *row = line.split("\t")
            cls.need(len(row) == widths.get(category, -1), "unknown or malformed native row")
            groups[category].append(tuple(row))

        def rows(role):
            z = groups[role]
            cls.need(len(set(z)) == len(z), "duplicate " + role + " row")
            return set(z)

        atoms = {}
        locations = {}
        for net, atom, kind, site in rows("ATOM"):
            cls.need(net not in atoms and atom.isdecimal() and bool(site), "ambiguous atom identity")
            atoms[net], locations[net] = (atom, kind), site
        cls.need(atoms.keys() == cls.ATOMS and len({a for a, _ in atoms.values()}) == len(cls.ATOMS)
             and len(set(locations.values())) == len(cls.ATOMS), "changed physical atom inventory")
        aid = lambda net: atoms[net][0]
        cls.need(all(atoms[x][1] == "FF" for x in (cls.STAGE, cls.BASE, cls.CARRIER, cls.ALIAS, cls.RESET))
             and atoms[cls.WIRE][1] == atoms[cls.LUT][1] == "LCELL_COMB"
             and atoms[cls.PLL][1] == "IOPLL", "changed physical atom kind")
        cls.need(locations[cls.ALIAS] == "BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y25_N0_I35",
             "changed literal physical alias")
        flags = {(n, key): v for n, key, v in rows("KEY")}
        cls.need(len(flags) == len(rows("KEY")), "physical key redefined")
        expected = {(n, k): "0" for n in (cls.STAGE, cls.BASE, cls.CARRIER, cls.ALIAS, cls.RESET)
                    for k in ("BOOL_FF_IS_BYPASSED", "BOOL_IS_LATCH", "BOOL_IS_TRANSPARENT", "BOOL_IS_TBFF")}
        expected[cls.CARRIER, "BOOL_FF_IS_BYPASSED"] = "1"
        expected[cls.ALIAS, "ENUM_PHYS_MODE"] = "HIPI"
        expected[cls.WIRE, "oport_lutmask"] = "FF00FF00FF00FF00"
        expected[cls.LUT, "oport_lutmask"] = "F0F00000F0F"
        expected[cls.PLL, "oport_51"] = cls.PLL + "~O_OUT_CLK1"
        cls.need(flags == expected, "changed bypass, primitive mode, or literal LUT mask")

        pins = defaultdict(set)
        for n, index, mode, src, inv, gnd, vcc in rows("INPUT"):
            pins[n].add((index, mode, src, inv, gnd, vcc))
        def i(index, mode, net, port=0):
            return (str(index), mode, f"{aid(net)} {port}", "0", "0", "0")
        clock = i(0, "CLK", cls.PLL, 51)
        base_inputs = {clock, i(1, "D", cls.STAGE), i(5, "SCLR", cls.WIRE)}
        # An unconnected ENA is present on the literal LAB base only.
        cls.need(pins == {
            cls.BASE: base_inputs | {("7", "ENA", "", "0", "0", "0")}, cls.CARRIER: base_inputs,
            cls.ALIAS: {clock, i(1, "D", cls.CARRIER)}, cls.WIRE: {i(3, "DATAD", cls.RESET)},
            cls.LUT: {i(2, "DATAC", cls.RESET), i(4, "DATAE", cls.ALIAS)},
        }, "wrong physical CLK, D, SCLR, or reset LUT input pins")
        cls.need(rows("OUTPUT") == {
            (cls.ALIAS, "0", "Q", cls.ALIAS, aid(cls.LUT), "4"),
            (cls.CARRIER, "0", "Q", cls.CARRIER, aid(cls.ALIAS), "1"),
        }, "missing physical carrier or exact sole alias Q consumer")
        cls.need(rows("STA") == {
            (cls.ALIAS, "tennm_ff_hipi", locations[cls.ALIAS]),
            (cls.CARRIER, "tennm_ff", locations[cls.CARRIER]),
        }, "changed TimeQuest alias or bypassed carrier role")
        cls.need(rows("PIN") == {(cls.ALIAS, cls.ALIAS + "|" + p) for p in ("d", "clk")},
             "changed TimeQuest input pins")
        cls.need(rows("ROOT") == {(cls.ALIAS + "|d", cls.STAGE), (cls.ALIAS + "|d", cls.RESET), (cls.ALIAS + "|clk", cls.CLOCK_ROOT)},
             "changed folded D or PLL root")
        cls.need(rows("CLOCK") == {(cls.ALIAS, cls.CLOCK, "10.000"), (cls.STAGE, cls.CLOCK, "10.000"),
                              (cls.RESET, cls.CLOCK, "10.000")}, "changed clock binding")
        cls.need(rows("EDGE") == {
            (cls.STAGE + "|q", cls.CARRIER + "|d", "synchronous", "IC", "0", "positive"),
            (cls.CARRIER + "|d", cls.CARRIER + "|q", "asynchronous", "CELL", "0", "positive"),
            (cls.CARRIER + "|sclr", cls.CARRIER + "|q", "asynchronous", "CELL", "0", "unknown"),
            (cls.CARRIER + "|q", cls.ALIAS + "|d", "synchronous", "IC", "0", "negative"),
            (cls.ALIAS + "|q", cls.LUT + "|datae", "synchronous", "IC", "0", "positive"),
        }, "changed, disabled, or unsupported TimeQuest edge/polarity")
        loads = rows("Q")
        cls.need(rows("ASYNC") == {("0",)} and rows("QCOUNT") == {(str(len(loads)),)}
             and (len(loads), cls.load_digest(loads)) == cls.LOADS and all(c == cls.CLOCK for _, c in loads)
             and len({n for n, _ in loads}) == len(loads), "changed complete synchronous load inventory")
        drc_row = cls.advisory(drc)
        cls.need(drc_row is not None, "physical folded evidence has no exact DRC selection")

        arcs = {}
        files = set()
        for c, role, kind, source, target, fc, tc, launch, latch, finv, tinv, multicycle, slack, count, file in rows("TIME"):
            key = (c, role, kind)
            cls.need(key in cls.TIMING_KEYS and key not in arcs and source == cls.ROLES[role] and count == "1"
                 and fc == tc == cls.CLOCK and finv == tinv == "0" and multicycle == "1 1 0 0"
                 and Decimal(latch) - Decimal(launch) == (10 if kind == "setup" else 0)
                 and re.fullmatch(r"[+]?[0-9]+(?:\.[0-9]+)?", slack),
                 "wrong corner, clock edge, path count, or negative slack")
            cls.need((role == "out" and (target, cls.CLOCK) in loads) or
                 (role != "out" and target in (cls.ALIAS, cls.ALIAS + "|d")), "wrong timing terminal")
            cls.need(file in cls.report_names() - {"native.tsv"} and file not in files, "unbound full timing detail")
            detail = cls.contents(out / file).decode()
            path = list(re.finditer(r'^Path #1: ' + kind.capitalize() + r' slack is ([+-]?[0-9]+(?:\.[0-9]+)?)[ \t]*$', detail, re.M))
            cls.need(len(path) == 1 and Decimal(path[0][1]) == Decimal(slack), 'wrong exact timing path summary')
            header = detail[path[0].end():].split('\n; Statistics', 1)[0]
            def field(name):
                vals = re.findall(r"^;\s*" + re.escape(name) + r"\s*;\s*([^;\n]+?)\s*;", header, re.M)
                cls.need(len(vals) == 1, "missing or ambiguous full timing detail " + name)
                return vals[0]
            cls.need(len(re.findall(r"^Report Timing: Found 1 " + kind + r" paths? \(0 violated\)\.", detail, re.M)) == 1
                 and field("Worst-Case Operating Conditions") == c and field("From Node") == source
                 and field("To Node") in ({target} if role == "out" else {cls.ALIAS, cls.ALIAS + "|d"})
                 and field("Launch Clock") == fc and field("Latch Clock") == tc
                 and Decimal(field("Slack")) == Decimal(slack) and field("SDC Exception") == "No SDC Exception on Path",
                 "full detail disagreement or exception")
            files.add(file)
            arcs[key] = Decimal(slack)
        cls.need(arcs.keys() == cls.TIMING_KEYS and files | {"native.tsv"} == cls.report_names(), "incomplete four-corner timing grid")

        point_groups = defaultdict(dict)
        for c, role, kind, ix, node, typ, site in rows("POINT"):
            key = (c, role, kind)
            cls.need(key in cls.TIMING_KEYS and ix.isdecimal() and int(ix) not in point_groups[key],
                 "unknown or duplicate native arrival point")
            point_groups[key][int(ix)] = (node, typ, site)
        cls.need(point_groups.keys() == cls.TIMING_KEYS, "missing complete fitted arrival points")
        for key, group in point_groups.items():
            _, role, _ = key
            cls.need(set(group) == set(range(len(group))), "non-contiguous arrival points")
            arrival = [group[i] for i in range(len(group))]
            if role == "out":
                cls.need((cls.ALIAS + "|q", "utco", locations[cls.ALIAS]) in arrival, "outgoing path not clocked by exact alias")
                continue
            pin = "|d" if role == "data" else "|sclr"
            source = cls.ROLES[role]
            required = [(source + "|q", "utco", locations[source])]
            if role == "reset":
                required += [(cls.WIRE + "|datad", "ic", locations[cls.WIRE]), (cls.WIRE + "|combout", "cell", locations[cls.WIRE])]
            required += [(cls.CARRIER + pin, "ic", locations[cls.CARRIER]),
                         (cls.CARRIER + "|q", "cell", locations[cls.CARRIER]),
                         (cls.ALIAS + "|d", "ic", locations[cls.ALIAS])]
            cls.need(all(p in arrival for p in required) and [arrival.index(p) for p in required] ==
                 sorted(arrival.index(p) for p in required)
                 and sum(p[1] == "utco" for p in arrival) == 1, "reset/data path did not traverse one bypass before active alias")
        return {"advisory": drc_row, "candidate": cls.ALIAS, "clock": cls.CLOCK, "q_loads": len(loads),
                "timed_arcs": len(arcs), "minimum_ns": {k: str(min(v for key, v in arcs.items() if key[2] == k))
                                                       for k in ("setup", "hold")},
                "physical_stage_identity": True}


class ControllerFunctionalProof:
    """One exact fitted layout, not a generic Agilex or four-state simulator."""

    POLICY = "de25-wet-controller-a620-functional-v1"
    VO_SHA = "8a1a3fcc2cf73cbca18041ce9079920d25d3114e91384d2e026c26dfc4270d8c"
    VO_BYTES = 245870054
    ATOMS_REL = "quartus/eda/fv_lib/verilog/tennm/tennm_atoms.sv"
    ATOMS_SHA = "207a74c1be7834ce3982e8e8105d7e91a0c1ff694149992d9d1b04d2a8b976de"
    PRIMS_REL = "ip/altera/ethernet/intel_eth_gts/example_project/common/altera_primitives.v"
    PRIMS_SHA = "8d4e5b0f7bc9b3baf28a832081058d599833b719ed8de4b055780c91079b15cf"
    G = "dreamcast_guest|"
    C0 = G + "controller_sync[0]"
    C1 = G + "controller_sync[1]"
    CARRIER = C1 + "~DUPLICATE.comb"
    ALIAS = C1 + "~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y25_N0_I35_dff"
    RELEASE = G + "fabric_reset|sync_regs[1]"
    WIRE = RELEASE + "~_wirecell"
    VIDEO = G + "video_memory_reset~0"
    TERMINAL = G + "console|vram|i899"
    CLOCK = G + "fabric_pll|machine_pll|tennm_ph2_iopll~O_OUT_CLK1"
    IDLE = G + "console|vram|state.IDLE~DUPLICATE_q"
    NAMES = (RELEASE, C0, C1, CARRIER, ALIAS, WIRE, VIDEO, TERMINAL)
    CARRIER_SINKS = frozenset(map((G + "controller_sync[1]~DUPLICATE").__add__, (
        "_BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y25_N0_I35_dff",
        "_BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y25_N0_I15_dff",
        "_BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y25_N0_I20_dff",
        "_R6_X77_Y24_N0_I5_dff", "_R6_X73_Y25_N0_I9_dff",
        "_C4_X70_Y20_N0_I19_dff", "_C4_X72_Y20_N0_I19_dff", "_C4_X72_Y21_N0_I19_dff",
    )))
    # Digest of canonical [primitive, sorted parameters, sorted ports] records,
    # including constants, empty outputs, escaped net/bit names and polarity.
    CONE_SHA = "6e2c95508859f7db79ed10e09acfd54162b8a4361588504e6afb23cea58fc066"

    @staticmethod
    def _need(ok, what):
        if not ok:
            raise ValueError("controller fitted functional proof: " + what)

    @staticmethod
    def _open(path):
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW
                                 | os.O_NONBLOCK)
        try:
            if not stat.S_ISREG(os.fstat(fd).st_mode):
                raise ValueError("controller fitted functional proof: not a regular file")
            return os.fdopen(fd, "rb")
        except BaseException:
            os.close(fd)
            raise

    @classmethod
    def _sections(cls, stream):
        """Read full bytes once, retaining only bounded Quartus instance records."""
        digest = hashlib.sha256()
        size = 0
        prefix, active, found = [], None, {}
        start = re.compile(rb"\s*(tennm_ff|tennm_lcell_comb)\s*#\(\s*$")
        wanted = set(cls.NAMES) | cls.CARRIER_SINKS
        names = {name.encode(): name for name in wanted}
        named = re.compile(rb"\s*\\(\S+)\s+\(\s*$")
        connection = re.compile(
            rb"^\.([a-z0-9_]+)\(\s*(~?)\\([^\s()]+)\s+(\[\d+\])?\s*\)\s*[,)]")
        protected = {n.encode() for n in (cls.C0, cls.C1, cls.RELEASE, cls.CARRIER + "_q",
                     cls.ALIAS + "_q", cls.VIDEO + "_combout", cls.WIRE + "_combout",
                     cls.TERMINAL + "~combout")}
        direct = {(cls.CARRIER + "_q").encode(): (cls.CARRIER_SINKS, b"d"),
                  (cls.ALIAS + "_q").encode(): ({cls.VIDEO}, b"datae")}
        drivers, uses, assignment = {}, {net: set() for net in direct}, b""
        local_mentions = {n.split(b"[", 1)[0] for n in protected}
        for raw in iter(lambda: stream.readline(1 << 20), b""):
            cls._need(len(raw) < 1 << 20, "overlong VO line")
            digest.update(raw)
            size += len(raw)
            line = raw.split(b"//", 1)[0].strip()
            if assignment or line.startswith((b"assign ", b"defparam ")):
                assignment += b" " + line
                cls._need(len(assignment) < 1 << 20, "overlong VO assignment")
                if b";" in line:
                    cls._need(not any(b"\\" + n in assignment for n in local_mentions),
                              "unexpected assignment or parameter override in fitted cone")
                    assignment = b""
            if line.startswith(b".") and b"dreamcast_guest|" in line:
                edge = connection.match(line)
                if edge:
                    net = edge[3] + (edge[4] or b"")
                    if net in protected and edge[1] in (b"q", b"combout", b"sumout", b"cout", b"shareout"):
                        cls._need(active is not None and net not in drivers and not edge[2],
                                  "unknown or duplicate fitted cone driver")
                        drivers[net] = active
                    elif net in direct:
                        users, port = direct[net]
                        cls._need(active in users and active not in uses[net] and edge[1] == port,
                                  "unexpected immediate carrier or alias consumer")
                        uses[net].add(active)
            if active is not None:
                if line:
                    body.append(line)
                    cls._need(len(body) <= 64, "overlong fitted instance")
                    if line.endswith(b");"):
                        found[active] = cls._instance(b" ".join(body).decode("ascii"), active)
                        active = None
                continue
            if start.fullmatch(line):
                prefix = [line]
                continue
            match = named.fullmatch(line) if line.startswith(b"\\") else None
            if match and match[1] in names:
                active = names[match[1]]
                cls._need(active not in found and prefix, "missing or repeated literal fitted instance")
                body = [*prefix, line]
                prefix = []
            elif prefix and line.startswith(b".") and len(prefix) < 12:
                prefix.append(line)
            elif line:
                prefix = []
        cls._need(active is None and not assignment and found.keys() == wanted and
                  drivers.keys() == protected and all(uses[net] == users for net, (users, _) in direct.items()) and
                  all(found[n][0] == "tennm_ff" and found[n][2].get("d", "").lstrip("~") == cls.CARRIER + "_q"
                      for n in cls.CARRIER_SINKS),
                  "incomplete fitted cone or direct connectivity")
        return {name: found[name] for name in cls.NAMES}, digest.hexdigest(), size

    @classmethod
    def _instance(cls, text, name):
        m = re.fullmatch(
            r"(tennm_ff|tennm_lcell_comb)\s*#\((.*?)\)\s*\\"
            + re.escape(name) + r"\s+\((.*)\);", text)
        cls._need(m is not None, "malformed exact fitted instance " + name)
        def fields(body, pattern, normalize):
            out, offset = {}, 0
            token = re.compile(r"\s*\.([a-z0-9_]+)\s*\((" + pattern + r")\)\s*(,|$)")
            while offset < len(body):
                t = token.match(body, offset)
                cls._need(t is not None and t[1] not in out, "unknown or repeated instance field " + name)
                out[t[1]] = normalize(t[2])
                offset = t.end()
                cls._need(bool(t[3]) == (offset < len(body)), "misframed instance field " + name)
            return out
        params = fields(m[2], r'\s*(?:"[a-z_]+"|64\x27h[0-9A-Fa-f]{16})\s*', str.strip)
        pins = fields(m[3], r"\s*(?:~?\\[^\s()]+\s+(?:\[\d+\])?|gnd|vcc|devclrn|devpor)?\s*",
                      lambda value: re.sub(r"\s+", "", value).replace("\\", ""))
        return [m[1], params, pins]

    @classmethod
    def _models(cls, model, primitives):
        hashes, model_text = {}, {}
        for role, path, expected in (("tennm_atoms", model, cls.ATOMS_SHA),
                                     ("altera_primitives", primitives, cls.PRIMS_SHA)):
            with cls._open(Path(path)) as stream:
                raw = stream.read(4 << 20)
            actual = hashlib.sha256(raw).hexdigest()
            cls._need(len(raw) < 4 << 20 and actual == expected, "unreviewed vendor model: " + role)
            hashes[role] = actual
            model_text[role] = raw.decode("utf-8")
        indexes = re.findall(
            r"combout_tmp = lut_mask\[\{([a-z_, ]+)\}\];", model_text["tennm_atoms"])
        cls._need(len(indexes) == 1, "vendor LUT index equation missing")
        order = tuple(x.strip().removesuffix("_in") for x in reversed(indexes[0].split(",")))
        cls._need(order == tuple("data" + char for char in "abcdef"), "wrong vendor LUT indexing")
        primitive = re.findall(
            r"^primitive PRIM_GDFF_LOW \(.*?^endprimitive", model_text["altera_primitives"],
            re.MULTILINE | re.DOTALL)
        cls._need(len(primitive) == 1, "vendor dffeas table missing")
        edge_rows = re.findall(
            r"^\s*([01?])\s+\(01\)\s+1\s+0\s+0\s+0\s+\?\s+([01])\s+([0?])\s+\?\s*:\s*\?\s*:\s*([01]);",
            primitive[0], re.MULTILINE)
        ff_table = {}
        for d, sclr in product((0, 1), repeat=2):
            bits = [int(q) for data, clear, sload, q in edge_rows
                    if data in ("?", str(d)) and clear == str(sclr) and sload in ("?", "0")]
            cls._need(len(bits) == 1, "unresolved enabled rising-edge vendor primitive entry")
            ff_table[d, sclr] = bits[0]
        return hashes, order, ff_table

    @classmethod
    def _evaluate(cls, cells, order, ff_table):
        # Reductions of the pinned tennm_ff, dffeas/PRIM_GDFF_LOW and
        # tennm_lcell_comb normal-mode equations. Exact instance pin, parameter
        # and mode records below authenticate these reductions before use.
        def value(expr, signals):
            if expr in ("gnd", "vcc", "devclrn", "devpor"):
                return int(expr != "gnd")
            invert = expr.startswith("~")
            return signals[expr[1:] if invert else expr] ^ invert

        def lut(name, signals):
            _, params, pins = cells[name]
            index = sum(value(pins[port], signals) << idx for idx, port in enumerate(order))
            signals[pins["combout"]] = int(params["lut_mask"][4:], 16) >> index & 1

        def ff_data(name, signals, *, bypass=False):
            _, params, pins = cells[name]
            d = value(pins["d"], signals)
            sclr = value(pins["sclr"], signals) | value(pins["sclr1"], signals)
            # ena=1, power is good, no async load or clear on the four
            # controller FFs, no synchronous load; the low dffeas branch.
            return (d & (1 ^ sclr)) if bypass else ff_table[d, sclr]

        def combinational(signals):
            for name in (cls.WIRE,):
                lut(name, signals)
            carrier = cells[cls.CARRIER][2]
            signals[carrier["q"]] = ff_data(cls.CARRIER, signals, bypass=True)
            for name in (cls.VIDEO, cls.TERMINAL):
                lut(name, signals)

        term = cells[cls.TERMINAL][2]["combout"]
        video = cells[cls.VIDEO][2]["combout"]
        alias_q = cells[cls.ALIAS][2]["q"]
        controller = cells[cls.C0][2]["d"]
        rows = []
        # An arbitrary state of the intended synchronizer is permitted after
        # its reset edge. Induct on alias_q == base_q, sampling both sides.
        for release, ready_in, idle, stage0, base in product((0, 1), repeat=5):
            signals = {cls.RELEASE: release, controller: ready_in, cls.IDLE: idle,
                       cls.C0: stage0, cls.C1: base, alias_q: base}
            combinational(signals)
            before = signals[video], signals[term]
            cls._need(before == (release & base, 1 ^ (release & base & idle)),
                      "wrong pre-edge fitted VRAM reset polarity")
            nxt = {cells[name][2]["q"]: ff_data(name, signals)
                   for name in (cls.C0, cls.C1, cls.ALIAS)}
            cls._need(nxt == {cls.C0: release & ready_in, cls.C1: release & stage0,
                              alias_q: release & stage0}, "wrong fitted state or extra active edge")
            signals.update(nxt)
            combinational(signals)
            after = signals[video], signals[term]
            cls._need(after == (release & stage0, 1 ^ (release & stage0 & idle)),
                      "wrong post-edge fitted VRAM reset polarity")
            rows.append([release, ready_in, idle, stage0, base, *before, *after, *nxt.values()])
        # With release=0 the same recurrence drives all three physical active
        # FFs to 0 regardless of pre-reset independent power-up values.
        for ready_in, idle, stage0, base, alias in product((0, 1), repeat=5):
            signals = {cls.RELEASE: 0, controller: ready_in, cls.IDLE: idle,
                       cls.C0: stage0, cls.C1: base, alias_q: alias}
            combinational(signals)
            cls._need(all(ff_data(n, signals) == 0 for n in (cls.C0, cls.C1, cls.ALIAS)),
                      "reset fails to establish alias equivalence from independent state")
        return rows

    @staticmethod
    def _canonical_digest(value):
        return hashlib.sha256(json.dumps(
            value, sort_keys=True, separators=(",", ":"), ensure_ascii=True).encode()).hexdigest()

    @classmethod
    def inspect(cls, vo, model, primitives=None):
        """Consume the full VO of the caller-authenticated successful final export."""
        model = Path(model)
        if primitives is None:
            relative = Path(cls.ATOMS_REL)
            cls._need(tuple(model.parts[-len(relative.parts):]) == relative.parts,
                      "cannot locate companion primitive model in audited installation")
            primitives = model.parents[len(relative.parts)-1] / cls.PRIMS_REL
        with cls._open(Path(vo)) as stream:
            cells, digest, size = cls._sections(stream)
        cone = cls._canonical_digest(cells)
        cls._need(cone == cls.CONE_SHA, "changed exact fitted controller instances or pin mapping")
        models, order, ff_table = cls._models(model, primitives)
        rows = cls._evaluate(cells, order, ff_table)
        return {"policy": cls.POLICY, "functional_polarity_proven": True,
                "vo_sha256": digest, "vo_bytes": size,
                "model_sha256": models, "connected_instances_sha256": cone,
                "alias": cls.ALIAS, "terminal": cls.TERMINAL, "cases": len(rows),
                "audited_carrier_d_consumers": sorted(cls.CARRIER_SINKS),
                "reset_establishment_cases": 32, "transition_table_sha256": cls._canonical_digest(rows)}


class ControllerReplicaFunctionalProof(ControllerFunctionalProof):
    """Functional proof for the explicit b99d seven-copy fitted layout."""

    POLICY = "de25-wet-controller-b99d-functional-v1"
    CONE_SHA = "75196575549f104315353d7231224ec3ef8775b8442c2af5bd4a76abb51a1a42"

    CITY = False
    ROAD = False
    MASKED = False
    VIDEO_LOADS = (17, 33)

    @classmethod
    def _roles(cls):
        from types import SimpleNamespace
        G = ControllerFunctionalProof.G
        C0, C1 = ControllerFunctionalProof.C0, ControllerFunctionalProof.C1
        RELEASE = ControllerFunctionalProof.RELEASE
        WIRE, VIDEO = ControllerFunctionalProof.WIRE, ControllerFunctionalProof.VIDEO
        CARRIER = C1 + "~.comb"
        LAB = C1 + "~DUPLICATE"
        RESET_HIPI = C1 + "~R6_X65_Y21_N0_I9_dff"
        VIDEO_CLEAR = VIDEO + "_Duplicate"
        TERMINAL = ControllerFunctionalProof.TERMINAL
        READY_IN = G + "memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0|emif_arch_top|arch_emif_0.arch0_1ch_per_io.arch_0|lock_sync_inst|dreg[1]"
        FABRIC_CLOCK = ControllerFunctionalProof.CLOCK
        BYPASS_Q = CARRIER + "_q"
        HIPI = tuple(C1 + "~" + role + "_dff" for role in (
            "C4_X64_Y17_N0_I17", "C4_X64_Y26_N0_I18",
            "BLOCK_INPUT_MUX_PASSTHROUGH_X64_Y25_N0_I15",
            "BLOCK_INPUT_MUX_PASSTHROUGH_X64_Y25_N0_I69",
            "R6_X53_Y25_N0_I19", "R6_X65_Y21_N0_I9",
        ))
        READY = LAB
        IDLE = G + "console|vram|state.IDLE"
        if cls.MASKED:
            TERMINAL = G + "console|vram|i516"
            HIPI = tuple(C1 + "~_Duplicate" + suffix for suffix in ("", "_1", "_2", "_3"))
            READY, RESET_HIPI = HIPI[0], HIPI[3]
        elif cls.ROAD:
            TERMINAL = G + "console|vram|i417"
            HIPI = tuple(C1 + "~BLOCK_INPUT_MUX_PASSTHROUGH_" + site + "_dff" for site in (
                "X64_Y21_N0_I1", "X64_Y21_N0_I31", "X70_Y25_N0_I6",
                "X70_Y25_N0_I8", "X70_Y25_N0_I30", "X70_Y25_N0_I51"))
            READY, RESET_HIPI = HIPI[4], HIPI[3]
        elif cls.CITY:
            # The original register is the LAB site. All HIPI registers
            # sample the bypassed duplicate. The two video LUTs use
            # different HIPIs, including before the first active edge.
            LAB, CARRIER, TERMINAL = C1, C1 + "~DUPLICATE.comb", G + "console|vram|i417"
            BYPASS_Q = CARRIER + "_q"
            block = C1 + "~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_"
            READY = block + "X64_Y27_N0_I6_dff"
            RESET_HIPI = block + "X69_Y24_N0_I31_dff"
            HIPI = tuple(block + xyz + "_dff" for xyz in (
                "X64_Y27_N0_I27", "X64_Y27_N0_I6", "X64_Y27_N0_I71", "X64_Y27_N0_I72",
                "X67_Y27_N0_I8", "X69_Y24_N0_I31", "X74_Y25_N0_I6", "X94_Y23_N0_I34",
            )) + (C1 + "~DUPLICATE_C4_X82_Y30_N0_I4_dff", C1 + "~DUPLICATE_R4_X66_Y27_N0_I11_dff")
        ACTIVE = (LAB, *HIPI)
        FFS = (C0, CARRIER, *ACTIVE)
        Q = {name: name if name in (C0, C1) else name + "_q" for name in FFS}
        LUTS = (WIRE, VIDEO, VIDEO_CLEAR, TERMINAL)
        WIRE_Q = WIRE + "_combout"
        VID_Q = VIDEO + "_combout"
        VCLEAR_Q = VIDEO_CLEAR + "_combout"
        SAFE_FF = {"aload": "gnd", "asdata": "vcc", "clk": FABRIC_CLOCK, "clrn": "vcc",
                   "devclrn": "devclrn", "devpor": "devpor", "ena": "vcc", "sclr1": "gnd", "sload": "gnd"}
        D_AND_CLEAR = {C0: (READY_IN, WIRE_Q), LAB: (C0, WIRE_Q), CARRIER: (C0, WIRE_Q),
                       **{name: (BYPASS_Q, "gnd") for name in HIPI}}
        REQUIRED = set((*FFS, RELEASE, *LUTS))
        PROTECTED_NODES = set(Q.values()) | {RELEASE, WIRE_Q, VID_Q, VCLEAR_Q, TERMINAL + "~combout"}
        DRIVERS = {
            **{out: (name, "q") for name, out in Q.items()},
            RELEASE: (RELEASE, "q"),
            **{out: (name, "combout") for name, out in zip(LUTS, (WIRE_Q, VID_Q, VCLEAR_Q, TERMINAL + "~combout"))},
        }
        if cls.MASKED:
            # Both LUTs implement active-high release AND the old data.
            # The carrier is transparent. Only the four HIPIs take its Q.
            LUTS += (cls.MASK0, cls.MASK1)
            for name in (cls.MASK0, cls.MASK1):
                REQUIRED.add(name)
                PROTECTED_NODES.add(name + "_combout")
                DRIVERS[name + "_combout"] = name, "combout"
            REQUIRED.add(READY_IN)
            PROTECTED_NODES.add(READY_IN)
            DRIVERS[READY_IN] = READY_IN, "q"
            for name in (C0, LAB, CARRIER):
                D_AND_CLEAR[name] = (cls.MASK0 if name == C0 else cls.MASK1) + "_combout", "gnd"
        idle_q, duplicate_q = IDLE + "~q", IDLE + "~DUPLICATE_q"
        if cls.CITY:
            for name, net in ((IDLE, idle_q), (IDLE + "~DUPLICATE", duplicate_q)):
                REQUIRED.add(name)
                PROTECTED_NODES.add(net)
                DRIVERS[net] = name, "q"
            if not (cls.ROAD or cls.MASKED):
                idle_q = duplicate_q
        if cls.ROAD:
            REQUIRED.update(cls.control_loads())
            REQUIRED.update(G + "console|vram|" + name for name, _ in cls.TERMINAL_PINS)
            for name, port, suffix in ((cls.CONTEXT, "combout", "~combout"),
                                       (cls.INVERT, "combout", "_combout"), (cls.LOAD, "q", "_q")):
                REQUIRED.add(name)
                PROTECTED_NODES.add(name + suffix)
                DRIVERS[name + suffix] = name, port
        return SimpleNamespace(
            IDLE_Q=idle_q, READY=READY, G=G, C0=C0, RELEASE=RELEASE, WIRE=WIRE, VIDEO=VIDEO, CARRIER=CARRIER, LAB=LAB,
            RESET_HIPI=RESET_HIPI, VIDEO_CLEAR=VIDEO_CLEAR, TERMINAL=TERMINAL,
            READY_IN=READY_IN, BYPASS_Q=BYPASS_Q, HIPI=HIPI, ACTIVE=ACTIVE, FFS=FFS,
            Q=Q, LUTS=LUTS, WIRE_Q=WIRE_Q, VID_Q=VID_Q, VCLEAR_Q=VCLEAR_Q,
            SAFE_FF=SAFE_FF, D_AND_CLEAR=D_AND_CLEAR, REQUIRED=REQUIRED,
            PROTECTED_NODES=PROTECTED_NODES, DRIVERS=DRIVERS,
        )

    @classmethod
    def _sections(cls, vo):
        from collections import defaultdict
        roles = cls._roles()
        protected = {name.encode(): name for name in roles.PROTECTED_NODES}
        protected_prefix = re.compile(rb"\\(?:" + b"|".join(map(re.escape, protected)) + rb")(?:\s*\[\d+\])?(?=[\s\W]|$)")
        # A vector index in the VO can be separated from its escaped scalar prefix.
        refs = re.compile(rb"^\.([a-z0-9_]+)\(\s*(~?)\\([^\s()]+)\s+(\[\d+\])?\s*\)\s*[,)]")
        start = re.compile(rb"(tennm_ff|tennm_lcell_comb)\s*#\(\s*$")
        named = re.compile(rb"\\(\S+)\s+\(\s*$")
        drivers, uses, cells = {}, defaultdict(list), {}
        prefix, assignment = [], b""
        current = active = None
        h, size = hashlib.sha256(), 0
        with ControllerFunctionalProof._open(Path(vo)) as stream:
            for index, raw in enumerate(iter(lambda: stream.readline(1 << 20), b""), 1):
                cls._need(len(raw) < 1 << 20, "overlong VO line")
                h.update(raw)
                size += len(raw)
                line = raw.split(b"//", 1)[0].strip()
                if assignment or line.startswith((b"assign ", b"defparam ")):
                    assignment += b" " + line
                    cls._need(len(assignment) < 1 << 20, "overlong VO assignment")
                    if b";" in line:
                        flattened = re.sub(rb"([^\s])\s+(\[\d+\])", rb"\1\2", assignment)
                        cls._need(not protected_prefix.search(flattened), f"unexpected cone override at line {index}")
                        assignment = b""
                if line.startswith(b".") and b"dreamcast_guest|" in line:
                    r = refs.match(line)
                    if r:
                        net = protected.get(r[3] + (r[4] or b""))
                        if net:
                            port = r[1].decode("ascii")
                            cls._need(current is not None, f"unscoped cone edge for {net}")
                            if port in ("q", "combout", "sumout", "cout", "shareout"):
                                cls._need(net not in drivers and not r[2], "multiple or inverted cone drivers")
                                drivers[net] = (current, port)
                            else:
                                uses[net].append((current, port, bool(r[2])))
                if active is not None:
                    if line:
                        body.append(line)
                        cls._need(len(body) <= 64, "overlong fitted instance")
                        if line.endswith(b");"):
                            cells[active] = ControllerFunctionalProof._instance(b" ".join(body).decode("ascii"), active)
                            active = current = None
                    continue
                if start.fullmatch(line):
                    prefix = [line]
                    current = None
                    continue
                n = named.fullmatch(line) if line.startswith(b"\\") else None
                if n:
                    current = n[1].decode("ascii")
                    if current in roles.REQUIRED:
                        cls._need(current not in cells and prefix, f"missing or repeated instance {current}")
                        active = current
                        body = [*prefix, line]
                    prefix = []
                elif prefix and line.startswith(b".") and len(prefix) < 12:
                    prefix.append(line)
                elif line:
                    prefix = []
                    if line.endswith(b");"):
                        current = None
        cls._need(active is None and not assignment and cells.keys() == roles.REQUIRED and drivers == roles.DRIVERS,
             "incomplete cone or unexpected driver")
        cls._need(sorted(uses[roles.BYPASS_Q]) == sorted((name, "d", False) for name in roles.HIPI),
             "unexpected fitted EDA carrier fanout")
        return cells, uses, h.hexdigest(), size

    @classmethod
    def _evaluate(cls, cells, model):
        roles = cls._roles()
        _, order, ff_table = model
        for name in roles.FFS:
            primitive, params, pins = cells[name]
            want = {"is_wysiwyg": '"true"', "power_up": '"dont_care"'}
            if name == roles.CARRIER:
                want["bypassed"] = '"true"'
            d, sclr = roles.D_AND_CLEAR[name]
            cls._need(primitive == "tennm_ff" and params == want and pins == roles.SAFE_FF | {"d": d, "q": roles.Q[name], "sclr": sclr},
                 "unexpected fitted FF mode, inactive controls, clock, data or clear: " + name)
        if cls.MASKED:
            for name, clrn in ((roles.RELEASE, "~" + roles.G + "fabric_reset|async_reset_n~combout"),
                               (roles.READY_IN, roles.RELEASE)):
                kind, params, pins = cells[name]
                cls._need(kind == "tennm_ff" and params == {"is_wysiwyg": '"true"', "power_up": '"dont_care"'}
                          and pins == roles.SAFE_FF | {"d": name[:-3] + "[0]", "q": name,
                                                       "sclr": "gnd", "clrn": clrn},
                          "wrong fabric release or EMIF lock stage")
        for name in roles.LUTS:
            primitive, params, pins = cells[name]
            cls._need(primitive == "tennm_lcell_comb" and set(params) == {"extended_lut", "lut_mask", "shared_arith"}
                 and params["extended_lut"] == params["shared_arith"] == '"off"'
                 and all(pins[k] == "gnd" for k in ("cin", "sharein", "datag", "datah"))
                 and all(pins[k] == "" for k in ("cout", "shareout", "sumout")), "unreviewed LUT mode")
        idle_candidates = {v.removeprefix("~") for v in cells[roles.TERMINAL][2].values()} - {"gnd", "vcc", "", roles.TERMINAL + "~combout", roles.VID_Q}
        cls._need(idle_candidates == {roles.IDLE_Q}, "changed VRAM terminal source")
        if cls.CITY:
            idle = roles.G + "console|vram|state.IDLE"
            for name, out in ((idle, idle + "~q"), (idle + "~DUPLICATE", idle + "~DUPLICATE_q")):
                kind, params, pins = cells[name]
                cls._need(kind == "tennm_ff" and params == {"is_wysiwyg": '"true"', "power_up": '"low"'}
                          and pins == roles.SAFE_FF | {"d": roles.G + "console|vram|" + cls.IDLE_D,
                                                       "sclr": "gnd", "q": out},
                          "changed VRAM idle or duplicate driver")
        idle_input = idle_candidates.pop()

        def value(expr, signals):
            if expr in ("gnd", "vcc"):
                return int(expr == "vcc")
            return signals[expr.removeprefix("~")] ^ expr.startswith("~")

        def lut(name, signals):
            _, params, pins = cells[name]
            index = sum(value(pins[port], signals) << idx for idx, port in enumerate(order))
            v = (int(params["lut_mask"][4:], 16) >> index) & 1
            signals[pins["combout"]] = v
            return v

        def video(signals):
            return tuple(lut(n, signals) for n in (roles.VIDEO, roles.VIDEO_CLEAR, roles.TERMINAL))

        def advance(signals):
            lut(roles.WIRE, signals)
            cls._need(signals[roles.WIRE_Q] == (1 ^ signals[roles.RELEASE]), "fabric SCLR polarity")
            if cls.MASKED:
                for name, source in ((cls.MASK0, roles.READY_IN), (cls.MASK1, roles.C0)):
                    cls._need(lut(name, signals) == signals[roles.RELEASE] & signals[source],
                              "changed controller data/reset equation")
            # Enabled, non-load mode for tennm_ff, verified above. Vendor bypass
            # branch is ena ? (~sclr_in && d) : q_out, separate from dffeas.
            cp = cells[roles.CARRIER][2]
            signals[cp["q"]] = value(cp["d"], signals) & (1 ^ value(cp["sclr"], signals))
            return {roles.Q[n]: ff_table[value(cells[n][2]["d"], signals), value(cells[n][2]["sclr"], signals)]
                    for n in (roles.C0, *roles.ACTIVE)}

        rows = []
        for release, ready_in, stage0, idle, *old in product((0, 1), repeat=4+len(roles.ACTIVE)):
            signals = {roles.RELEASE: release, roles.READY_IN: ready_in, roles.C0: stage0, idle_input: idle,
                       **dict(zip((roles.Q[n] for n in roles.ACTIVE), old, strict=True))}
            before = video(signals)
            ready_before = release & signals[roles.Q[roles.READY]]
            reset_before = 1 ^ (release & signals[roles.Q[roles.RESET_HIPI]])
            cls._need(before == (ready_before, reset_before, 1 ^ (ready_before & idle)),
                 "fitted pre-edge video/LAB polarity")
            nxt = advance(signals)
            cls._need(nxt == {roles.C0: release & ready_in, **{roles.Q[n]: release & stage0 for n in roles.ACTIVE}},
                 "stage-1 copies do not update together from old stage0")
            signals.update(nxt)
            after = video(signals)
            expected_ready = release & stage0
            cls._need(after == (expected_ready, 1 ^ expected_ready, 1 ^ (expected_ready & idle)),
                 "fitted post-edge video/LAB polarity")
            rows.append([release, ready_in, stage0, idle, *old, *before, *nxt.values(), *after])
        return rows

    @classmethod
    def inspect(cls, vo, model, physical_video_receivers):
        """Call only after the literal DRC + CMP + four-corner proof passes.

        physical_video_receivers maps "ena" and "sclr" to the exact noninverted
        CMP receiver name sets of the nominal ready and separate reset LUTs.
        Use distinct evidence to derive these sets, never reuse VO-derived sets.
        """
        roles = cls._roles()
        cells, uses, digest, size = cls._sections(vo)
        required = {"ena", "sclr"}
        if cls.CITY:
            required.add("loads")
            cls._check_loads(roles, uses, physical_video_receivers.get("loads"))
        if cls.ROAD:
            required.add("road_loads")
            nets = (roles.IDLE_Q, roles.IDLE_Q.removesuffix("~q") + "~DUPLICATE_q",
                    roles.TERMINAL + "~combout", cls.LOAD + "_q")
            loads = sorted([roles.DRIVERS[net][0], sink, pin] for net in nets for sink, pin, _ in uses[net])
            cls._need(loads == physical_video_receivers.get("road_loads"), "road CMP and VO loads differ")
            cls.check_controls(roles, cells, uses)
        cls._need(set(physical_video_receivers) == required, "missing physical video receiver roles")
        for out, port, count in ((roles.VID_Q, "ena", cls.VIDEO_LOADS[0]),
                                 (roles.VCLEAR_Q, "sclr", cls.VIDEO_LOADS[1])):
            edges = [(node, neg) for node, pin, neg in uses[out] if pin == port]
            cls._need(len(edges) == count and all(not neg for _, neg in edges) and
                 {node for node, _ in edges} == set(physical_video_receivers[port]),
                 "CMP/EDA video receiver inventory or polarity differs")
        cone = ControllerFunctionalProof._canonical_digest(cells)
        cls._need(cone == cls.CONE_SHA,
             "changed exact fitted controller instances or pin mapping")
        model = Path(model)
        rel = Path(ControllerFunctionalProof.ATOMS_REL)
        cls._need(model.parts[-len(rel.parts):] == rel.parts, "unexpected model path")
        models = ControllerFunctionalProof._models(model, model.parents[len(rel.parts) - 1] / ControllerFunctionalProof.PRIMS_REL)
        rows = cls._evaluate(cells, models)
        return {"policy": cls.POLICY,
                "functional_polarity_proven": True, "vo_sha256": digest, "vo_bytes": size,
                "model_sha256": models[0], "connected_instances_sha256": cone,
                "active_stage1": sorted(roles.ACTIVE), "terminal": roles.TERMINAL, "cases": len(rows),
                "audited_carrier_d_consumers": sorted(roles.HIPI), "reset_establishment_cases": len(rows) // 2,
                "transition_table_sha256": ControllerFunctionalProof._canonical_digest(rows)}


class CityControllerFunctionalProof(ControllerReplicaFunctionalProof):
    """The FP32 fit distributes ready and synchronous clear on separate HIPIs."""

    CITY = True
    VIDEO_LOADS = (17, 35)
    IDLE_D = "i8611~2_combout"
    TERMINAL_PINS = (("i450~0", "datad"), ("i450~1", "datad"), ("i450~2", "datae"),
                     ("i450~3", "dataa"), ("i446~1xsyn", "datah"), ("i447~0", "dataa"))
    POLICY = "de25-wet-controller-city-functional-v1"
    CONE_SHA = "01a75de056934556e217190c567e19355c2eb05fd6d62cac06194952f7c3b9db"

    @classmethod
    def _check_loads(cls, r, uses, physical):
        outputs = r.Q | {r.VIDEO: r.VID_Q, r.VIDEO_CLEAR: r.VCLEAR_Q}
        if cls.MASKED:
            outputs.update({name: name + "_combout" for name in (cls.MASK0, cls.MASK1)})
            for net in (r.IDLE_Q, r.IDLE_Q.removesuffix("~q") + "~DUPLICATE_q", r.TERMINAL + "~combout"):
                outputs[r.DRIVERS[net][0]] = net
        edges = sorted([name, sink, port] for name, net in outputs.items()
                       for sink, port, _ in uses[net])
        cls._need(edges == physical and all(not neg for net in outputs.values()
                  for _, port, neg in uses[net] if port in ("d", "ena", "sclr")),
                  "different City physical and functional loads")
        # The terminal is active low and all of its receivers invert it.
        vram = cls.G + "console|vram|"
        cls._need(sorted(uses[r.TERMINAL + "~combout"]) == sorted((vram+n, pin, True) for n, pin in cls.TERMINAL_PINS),
                  "wrong City VRAM terminal receivers or polarity")


class DiscControllerFunctionalProof(CityControllerFunctionalProof):
    """The disc placement gates both synchronizer inputs in LUTs instead of SCLR."""

    MASKED = True
    MASK0 = ControllerFunctionalProof.G + "i14~1"
    MASK1 = ControllerFunctionalProof.G + "i14~0"
    VIDEO_LOADS = (17, 37)
    IDLE_D = "i9973~0_combout"
    TERMINAL_PINS = (("i545~3", "datad"), ("i546~0", "datae"), ("i549~0", "datae"),
                     ("i549~1", "datad"), ("i549~2", "datad"), ("i549~3", "dataa"))
    POLICY = "de25-wet-controller-disc-functional-v1"
    CONE_SHA = "6839b090dca3e8e93e5e0fb9a0b17c6da37e4c4b16e618b46f779f43a1994a13"


class RoadControllerFunctionalProof(CityControllerFunctionalProof):
    """The projected-road fit uses the original idle Q and a bypassed stage feeding six HIPIs."""

    ROAD = True
    POLICY = "de25-wet-controller-road-functional-v1"
    CONE_SHA = "b5555310b0571da94532c471f31d2ff6f803f56fdc508f5923e1e80192c29524"
    IDLE_D = "i8611~0_combout"
    VIDEO_LOADS = (18, 32)
    TERMINAL_PINS = (("i450~0", "datae"), ("i450~1", "dataa"), ("i450~2", "datac"),
                     ("i450~3", "dataa"), ("i446~1xsyn", "datac"), ("i446~2", "datae"),
                     ("i447~0", "datac"))
    RASTER = "dreamcast_guest|console|machine|renderer.frame|raster|"
    CONTEXT = RASTER + "load_context"
    INVERT = CONTEXT + "~xsyn"
    LOAD = INVERT + "_R6_X32_Y23_N0_I5_dff"

    @classmethod
    def control_loads(cls):
        prefix = cls.RASTER + "texture_raster."
        controls = {f"{prefix}geom_{axis}_center[{bit}]~.comb": "sclr"
                    for axis, bits in (("u", (1, 3, 5, 7, 9, 11, 15)), ("v", (13, 14, 17))) for bit in bits}
        for lane, bits in enumerate(((0, 1, 4, 5, 8, 9, 11, 13, 16, 19, 20, 22, 23),
                                     (0, 11, 19, 21, 23), (4, 5, 9, 12, 13, 15, 16, 18, 19, 20, 23))):
            for bit in bits:
                controls[f"{prefix}depth[{lane}][{bit}]~.comb"] = "ena"
        for lane, bit in ((0, 11), (0, 23), (2, 5)):
            controls[f"{prefix}depth[{lane}][{bit}]~DUPLICATE.comb"] = "ena"
        return controls

    @classmethod
    def check_controls(cls, r, cells, uses):
        # LNT-30010 names the *registered* output. Its D is an inverted
        # copy of the active-low context LUT. Only that Q feeds this group.
        context, data, q = cls.CONTEXT + "~combout", cls.INVERT + "_combout", cls.LOAD + "_q"
        kind, params, pins = cells[cls.INVERT]
        cls._need(kind == "tennm_lcell_comb" and params == {
            "extended_lut": '"off"', "shared_arith": '"off"', "lut_mask": "64'hF0F0F0F0F0F0F0F0"} and
            pins["datac"] == "~" + context and pins["combout"] == data, "wrong raster control polarity")
        kind, params, pins = cells[cls.LOAD]
        cls._need(kind == "tennm_ff" and params == {"is_wysiwyg": '"true"', "power_up": '"dont_care"'} and
                  pins == r.SAFE_FF | {"d": data, "sclr": "gnd", "q": q},
                  "wrong registered raster control")
        controls = cls.control_loads()
        cls._need(sorted(uses[q]) == sorted((n, k, False) for n, k in controls.items()),
                  "unexpected raster clear or enable fanout")
        for n, port in controls.items():
            kind, params, pins = cells[n]
            ena = q if port == "ena" else n.split("[")[0] + "[0]~0_combout"
            want = r.SAFE_FF | {"ena": ena, "sclr": q if port == "sclr" else "gnd"}
            cls._need(kind == "tennm_ff" and params == {"is_wysiwyg": '"true"', "power_up": '"low"',
                      "bypassed": '"true"'} and pins.keys() == want.keys() | {"d", "q"} and
                      all(pins[k] == v for k, v in want.items()), "changed raster control receiver " + n)


class ControllerReplicaPhysicalProof(ControllerPhysicalProof):
    """Literal b99d placement, native input roles and two-clock timing proof."""

    LAYOUT = "direct-and-bypassed-replicas-v1"
    LAB = ControllerPhysicalProof.BASE + "~DUPLICATE"
    CARRIER = ControllerPhysicalProof.BASE + "~.comb"
    C100 = ControllerPhysicalProof.CLOCK
    C200 = C100.removesuffix("1") + "0"
    DRC_ROWS = (
        (LAB, "(64, 25)", "32353", "(70, 25)", "31", "1006601", ""),
        (ControllerPhysicalProof.BASE + "~R6_X53_Y25_N0_I19_dff", "(53, 25)", "14945", "(42, 17)", "27", "412629", ""),
        (ControllerPhysicalProof.BASE + "~C4_X64_Y17_N0_I17_dff", "(64, 17)", "5228", "(75, 31)", "21", "114934", ""),
    )
    Q_SHA = "c828bd6f24b5977d90a231ba1a8e96aa849869811c65879a5fd86a3e3c5f31a9"
    TEXT_REPORTS = {"controller-cmp.tsv", "controller-grid.tsv"}
    PATH_COUNT = 176
    FUNCTION = ControllerReplicaFunctionalProof
    WIRE_PIN = "datae"

    @classmethod
    def selection(cls, related):
        cls.need(len(related) == len(cls.DRC_ROWS) and {tuple(r) for r in related} == set(cls.DRC_ROWS),
                 "unknown replicated controller DRC identity")
        return {"layout": cls.LAYOUT, "rows": [list(r) for r in cls.DRC_ROWS]}

    @classmethod
    def report_names(cls):
        return cls.TEXT_REPORTS | {f"path-{i:03d}.rpt" for i in range(cls.PATH_COUNT)}

    @classmethod
    def _rows(cls, path, widths):
        groups = defaultdict(list)
        for line in cls.contents(path).decode().splitlines():
            category, *row = line.split("\t")
            cls.need(len(row) == widths.get(category, -1), f"malformed controller {category} evidence")
            groups[category].append(tuple(row))
        cls.need(groups.keys() == widths.keys() and all(len(v) == len(set(v)) for v in groups.values()),
                 "missing or duplicate controller native rows")
        return {key: set(value) for key, value in groups.items()}

    @classmethod
    def inspect_cmp(cls, path):
        r = cls.FUNCTION._roles()
        rows = cls._rows(path, {"ATOM": 3, "KEY": 3, "INPUT": 9, "OUTPUT": 6, "SINK": 6})
        sites = {r.C0: "FF_X75_Y7_N35", r.CARRIER: "FF_X64_Y25_N28", r.LAB: "FF_X64_Y25_N29",
                 r.RELEASE: "FF_X81_Y27_N16", r.WIRE: "MLABCELL_X84_Y35_N48",
                 r.VIDEO: "LABCELL_X64_Y25_N21", r.VIDEO_CLEAR: "MLABCELL_X72_Y17_N21",
                 **{h: h.removeprefix(cls.BASE + "~").removesuffix("_dff") for h in r.HIPI}}
        if cls.FUNCTION.ROAD:
            sites = {r.C0: "FF_X73_Y10_N49", r.CARRIER: "FF_X70_Y25_N10", r.LAB: "FF_X70_Y25_N11",
                     r.RELEASE: "FF_X70_Y25_N16", r.WIRE: "LABCELL_X89_Y37_N51",
                     r.VIDEO: "MLABCELL_X70_Y25_N21", r.VIDEO_CLEAR: "MLABCELL_X70_Y25_N6",
                     **{h: h.removeprefix(cls.BASE + "~").removesuffix("_dff") for h in r.HIPI}}
        elif cls.FUNCTION.CITY:
            sites = {r.C0: "FF_X84_Y8_N4", r.CARRIER: "FF_X64_Y27_N11", r.LAB: "FF_X64_Y27_N10",
                     r.RELEASE: "FF_X64_Y27_N31", r.WIRE: "LABCELL_X85_Y36_N48",
                     r.VIDEO: "LABCELL_X64_Y27_N3", r.VIDEO_CLEAR: "LABCELL_X69_Y24_N18",
                     **{h: h.removeprefix(cls.BASE + "~DUPLICATE_").removesuffix("_dff") for h in r.HIPI}}
        ffs = {*r.FFS, r.RELEASE}
        cls.need(rows["ATOM"] == {(n, "FF" if n in ffs else "LCELL_COMB", s) for n, s in sites.items()},
                 "different controller CMP register family or site")
        keys = {(n, key, "0") for n in ffs for key in ("BOOL_IS_LATCH", "BOOL_IS_TRANSPARENT", "BOOL_IS_TBFF")}
        keys |= {(n, "BOOL_FF_IS_BYPASSED", str(int(n == r.CARRIER))) for n in ffs}
        keys |= {(n, "ENUM_PHYS_MODE", "HIPI" if n in r.HIPI else "LAB") for n in ffs}
        cls.need(rows["KEY"] == keys, "different controller physical primitive mode")

        def pin(name, index, mode, src="", port="", *, inv="0", signal=None):
            return name, str(index), mode, src, str(port), src if signal is None else signal, inv, "0", "0"

        reset_signal = cls.G + "fabric_reset|async_reset_n"
        inputs = {pin(n, 0, "CLK", cls.PLL, 51, signal=cls.PLL + "~O_OUT_CLK1") for n in ffs}
        inputs |= {pin(r.C0, 1, "D", r.READY_IN, 0),
                   pin(r.RELEASE, 1, "D", cls.G + "fabric_reset|sync_regs[0]", 0),
                   pin(r.RELEASE, 3, "CLRN", reset_signal, 0, inv="1"),
                   pin(r.C0, 7, "ENA"), pin(r.LAB if r.LAB == cls.BASE else r.CARRIER, 7, "ENA")}
        inputs |= {pin(n, 1, "D", r.C0, 0) for n in (r.LAB, r.CARRIER)}
        inputs |= {pin(n, 1, "D", r.CARRIER, 0) for n in r.HIPI}
        inputs |= {pin(n, 5, "SCLR", r.WIRE, 0) for n in (r.C0, r.LAB, r.CARRIER)}
        if cls.FUNCTION.ROAD:
            inputs |= {pin(r.WIRE, 2, "DATAC", r.RELEASE, 0), pin(r.VIDEO, 3, "DATAD", r.READY, 0),
                       pin(r.VIDEO, 2, "DATAC", r.RELEASE, 0), pin(r.VIDEO_CLEAR, 2, "DATAC", r.RESET_HIPI, 0),
                       pin(r.VIDEO_CLEAR, 4, "DATAE", r.RELEASE, 0)}
            cls.need(rows["INPUT"] == inputs, "wrong road controller clock, data, clear or video LUT driver")
            return sites, cls.check_fanout(r, rows)
        if cls.FUNCTION.CITY:
            inputs |= {pin(r.WIRE, 3, "DATAD", r.RELEASE, 0), pin(r.VIDEO, 3, "DATAD", r.READY, 0),
                       pin(r.VIDEO, 2, "DATAC", r.RELEASE, 0), pin(r.VIDEO_CLEAR, 2, "DATAC", r.RELEASE, 0),
                       pin(r.VIDEO_CLEAR, 3, "DATAD", r.RESET_HIPI, 0)}
            cls.need(rows["INPUT"] == inputs, "wrong City controller clock, data, clear or video LUT driver")
            return sites, cls.check_fanout(r, rows)
        inputs |= {pin(r.WIRE, 4, "DATAE", r.RELEASE, 0), pin(r.VIDEO, 3, "DATAD", r.LAB, 0),
                   pin(r.VIDEO, 4, "DATAE", r.RELEASE, 0),
                   pin(r.VIDEO_CLEAR, 2, "DATAC", r.RESET_HIPI, 0), pin(r.VIDEO_CLEAR, 3, "DATAD", r.RELEASE, 0)}
        cls.need(rows["INPUT"] == inputs, "changed controller D, PLL, clear or video LUT driver")

        counts = {r.C0: 2, r.CARRIER: 6, r.LAB: 12, r.RELEASE: 217, **dict(zip(r.HIPI, (3, 1, 1, 1, 1, 2), strict=True))}
        outputs = {(n, "0", "Q", n, "", str(c)) for n, c in counts.items()}
        outputs |= {(n, "0", "COMBOUT", n, mask, str(count)) for n, mask, count in (
            (r.WIRE, "FFFF0000FFFF0000", 812), (r.VIDEO, "FF000000FF", 83), (r.VIDEO_CLEAR, "FFF0FFF0FFF0FFF0", 33))}
        cls.need(rows["OUTPUT"] == outputs, "different controller CMP output or video LUT truth mask")
        sinks = defaultdict(set)
        for name, out, pin_index, peer, kind, port in rows["SINK"]:
            cls.need(out == "0" and pin_index.isdecimal(), "bad controller output pin")
            sinks[name].add((pin_index, peer, kind, port))
        cls.need(sinks.keys() == {r.CARRIER, r.VIDEO, r.VIDEO_CLEAR} and
                 sinks[r.CARRIER] == {("1", h, "FF", "D") for h in r.HIPI} and
                 (len(sinks[r.VIDEO]), cls.load_digest(sinks[r.VIDEO])) ==
                 (83, "5e193e0aefbe4de98b293847feb98e800ec9f3563584a780cf2c7deacd7be02e") and
                 (len(sinks[r.VIDEO_CLEAR]), cls.load_digest(sinks[r.VIDEO_CLEAR])) ==
                 (33, "32a08a85f9d0394995e4f69f7cb6390fa07b7b61a99ad324ee8e9a34174a669a"),
                 "different complete controller CMP fanout")
        return sites, {"ena": sorted(p for _, p, k, f in sinks[r.VIDEO] if (k, f) == ("FF", "ENA")),
                       "sclr": sorted(p for _, p, k, f in sinks[r.VIDEO_CLEAR] if (k, f) == ("FF", "SCLR"))}

    @classmethod
    def _check_report(cls, path, corner, kind, src, dst, fc, tc, slack, *, data_points=None):
        text = cls.contents(path).decode()
        matches = list(re.finditer(r"^Path #1: " + kind.capitalize() +
                                   r" slack is ([+-]?[0-9]+(?:\.[0-9]+)?)[ \t]*$", text, re.M))
        cls.need(len(matches) == 1 and Decimal(matches[0][1]) == slack, "different controller detailed slack")
        header = text[matches[0].end():].split("\n; Statistics", 1)[0]
        for field, expected in (("From Node", src), ("To Node", dst), ("Launch Clock", fc), ("Latch Clock", tc),
                                ("Worst-Case Operating Conditions", corner), ("SDC Exception", "No SDC Exception on Path")):
            actual = re.findall(r"^;\s*" + re.escape(field) + r"\s*;\s*([^;\n]+?)\s*;", header, re.M)
            cls.need(actual == [expected], "different controller detailed " + field)
        cls.need(len(re.findall(r"^Report Timing: Found 1 " + kind + r" paths? \(0 violated\)\.", text, re.M)) == 1,
                 "missing controller detailed timing coverage")
        if data_points is not None:
            arrival = text.split('; Data Arrival Path', 1)[-1].split('; Data Required Path', 1)[0]
            rows = [line.split(';') for line in arrival.splitlines() if line.startswith(';')]
            starts = [i for i, row in enumerate(rows) if len(row) == 10 and row[8].strip() == 'data path']
            cls.need(len(starts) == 1, 'missing or repeated detailed data path')
            actual = [(row[8].strip(), row[4].strip().lower(), row[6].strip())
                      for row in rows[starts[0]+1:] if len(row) == 10]
            cls.need(actual == data_points, 'detailed data path differs from native clear points')

    @classmethod
    def inspect(cls, directory, drc):
        directory = Path(directory)
        cls.need(directory.is_dir() and not directory.is_symlink() and
                 {p.name for p in directory.iterdir()} == cls.report_names(), "unexpected replica report inventory")
        core_reports = cls.TEXT_REPORTS | {f"path-{i:03d}.rpt" for i in range(cls.PATH_COUNT)}
        advisory = ControllerPhysicalProof.advisory(drc)
        cls.need(advisory == cls.selection(cls.DRC_ROWS), "replica evidence lacks exact DRC selection")
        sites, receivers = cls.inspect_cmp(directory / "controller-cmp.tsv")
        r = cls.FUNCTION._roles()
        rows = cls._rows(directory / "controller-grid.tsv", {
            "Q": 3, "QCOUNT": 2, "ASYNC": 2, "CORNER": 1, "PATH": 16, "POINT": 5, "TOTAL": 1,
            **({"CLOCK": 4, "ROOT": 3} if cls.FUNCTION.CITY else {}),
        })
        if cls.FUNCTION.CITY:
            cls.need(rows["CLOCK"] == {(n, cls.C100, "tennm_ff" if n == r.LAB else "tennm_ff_hipi", sites[n])
                                      for n in r.ACTIVE} and
                     rows["ROOT"] == ({(n, "clk", cls.CLOCK_ROOT) for n in r.ACTIVE} |
                                      {(n, "d", r.C0) for n in r.ACTIVE} |
                                      {(n, "sclr" if n == r.LAB and not cls.FUNCTION.MASKED else "d", r.RELEASE) for n in r.ACTIVE}),
                     "different City register clocks, locations or roots")
        corners = set(wet_reset.CORNERS)
        kinds = {"setup", "hold"}
        expected = {(c, n, role, clock, k) for n in r.ACTIVE
                    for c, (role, clock), k in product(corners, [("data", cls.C100), ("reset", cls.C100), ("out", cls.C100)]
                                                      + ([("out", cls.C200)] if n == r.LAB else []), kinds)}
        if cls.FUNCTION.MASKED:
            expected.update((c, r.C0, role, cls.C100, k)
                            for c, role, k in product(corners, ("data", "reset"), kinds))
            cls.need(cls.load_digest(rows["POINT"]) == cls.POINT_SHA, "different controller timing points")
        cls.need(len(expected) == cls.PATH_COUNT and rows["TOTAL"] == {(str(cls.PATH_COUNT),)} and
                 rows["CORNER"] == {(c,) for c in corners}, "changed replica path scope")
        loads = defaultdict(set)
        for root, leaf, clock in rows["Q"]:
            loads[root, clock].add(leaf)
        cls.need(cls.load_digest(rows["Q"]) == cls.Q_SHA and
                 set(loads) == {(n, cls.C100) for n in r.ACTIVE} | {(r.LAB, cls.C200)} and
                 rows["QCOUNT"] == {(n, str(sum(len(z) for (a0, _), z in loads.items() if a0 == n))) for n in r.ACTIVE}
                 and rows["ASYNC"] == {(n, "0") for n in r.ACTIVE}, "different complete controller TimeQuest fanout")
        points = defaultdict(dict)
        for file, ordinal, node, kind, site in rows["POINT"]:
            cls.need(ordinal.isdecimal() and int(ordinal) not in points[file], "invalid controller path point")
            points[file][int(ordinal)] = (node, kind, site)

        minima, seen, files = {}, set(), set()
        for c, n, role, clock, k, src, dst, fc, tc, launch, latch, finv, tinv, multicycle, slack, f in rows["PATH"]:
            key = c, n, role, clock, k
            cls.need(key in expected and key not in seen and f in core_reports - cls.TEXT_REPORTS and f not in files
                     and re.fullmatch(r"[+]?[0-9]+(?:\.[0-9]+)?", slack), "unknown or negative raw controller path")
            age = (10 if clock == cls.C100 else 5) if k == "setup" else 0
            data_source = r.READY_IN if n == r.C0 else r.C0
            want_source = data_source if role == "data" else r.RELEASE if role == "reset" else n
            cls.need(src == want_source and fc == cls.C100 and tc == clock and finv == tinv == "0" and multicycle == "1 1 0 0"
                     and Decimal(latch) - Decimal(launch) == age, "wrong controller related-clock edge")
            need_points = [(src + "|q", "utco", sites[src])]
            if role == "out":
                cls.need(dst in loads[n, clock], "outgoing controller report names a different sink clock partition")
            elif cls.FUNCTION.MASKED:
                cls.need(dst in (n, n + "|d"), "controller gated data path missed D")
                need_points += cls.gated_points(r, sites, n, role)
            else:
                cls.need(dst in (n, n + "|d", n + "|sclr"), "controller path did not reach its actual FF")
                pin = "|d"
                if role == "reset":
                    need_points += [(r.WIRE + "|" + cls.WIRE_PIN, "ic", sites[r.WIRE]), (r.WIRE + "|combout", "cell", sites[r.WIRE])]
                    pin = "|sclr"
                if n in r.HIPI:
                    need_points += [(r.CARRIER + pin, "ic", sites[r.CARRIER]), (r.CARRIER + "|q", "cell", sites[r.CARRIER])]
                    pin = "|d"
                need_points += [(n + pin, "ic", sites[n])]
            detail = points[f]
            cls.need(set(detail) == set(range(len(detail))), "missing native controller arrival point")
            arrival = [detail[i] for i in range(len(detail))]
            cls.need(all(x in arrival for x in need_points) and
                     [arrival.index(x) for x in need_points] == sorted(arrival.index(x) for x in need_points) and
                     sum(x[1] == "utco" for x in arrival) == 1, "extra active stage or wrong controller arrival topology")
            value = Decimal(slack)
            cls._check_report(directory / f, c, k, src, dst, fc, tc, value)
            minima[k] = min(minima.get(k, value), value)
            seen.add(key)
            files.add(f)
        cls.need(seen == expected and set(points) == files and files | cls.TEXT_REPORTS == core_reports,
                 "incomplete controller fit timing proof")
        return {"advisory": advisory, "candidates": sorted(r[0] for r in advisory["rows"]),
                "active_stage1": sorted(r.ACTIVE), "carrier_sinks": sorted(r.HIPI), "video_receivers": receivers,
                "physical_stage_identity": True, "timed_arcs": len(seen),
                "minimum_ns": {key: str(value) for key, value in minima.items()}}


class CityControllerPhysicalProof(ControllerReplicaPhysicalProof):
    """Native City layout with one LAB and ten active routing registers."""

    FUNCTION = CityControllerFunctionalProof
    WIRE_PIN = "datad"
    LAYOUT = "city-direct-and-bypassed-replicas-v1"
    LAB = ControllerPhysicalProof.BASE
    CARRIER = LAB + "~DUPLICATE.comb"
    BLOCK = LAB + "~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_"
    DRC_ROWS = (
        (LAB, "(64, 27)", "31185", "(55, 27)", "28", "887674", ""),
        (BLOCK + "X64_Y27_N0_I27_dff", "(64, 27)", "18435", "(41, 19)", "25", "476841", ""),
        (BLOCK + "X67_Y27_N0_I8_dff", "(67, 27)", "13268", "(45, 22)", "24", "330408", ""),
        (BLOCK + "X64_Y27_N0_I6_dff", "(64, 27)", "12244", "(59, 20)", "24", "300634", ""),
        (BLOCK + "X94_Y23_N0_I34_dff", "(94, 23)", "9800", "(102, 21)", "15", "156135", ""),
    )
    DRC_SHA = CITY_RAM_REPORTS[wet_routes_signoff.CITY_RECORD][1]
    Q_SHA = "9a8b57a193ff04cd4ad1223acc15bee28905fc19ba4db8c224f5120ae264f582"
    PATH_COUNT = 272
    SINKS = (151, "68682964fde33296977ae4dbf5d2b276acbfc9dfc6a71b4f2dd0d7ff77832e5a")

    @classmethod
    def output_rows(cls, r):
        counts = {r.C0: 2, r.CARRIER: 10, r.LAB: 3, r.RELEASE: 188,
                  **{n: 5 if n.endswith("_R4_X66_Y27_N0_I11_dff") else 1 for n in r.HIPI}}
        outputs = {(n, "0", "Q", n, "", str(c)) for n, c in counts.items()}
        outputs |= {(n, "0", "COMBOUT", n, mask, str(count)) for n, mask, count in (
            (r.WIRE, "FF00FF00FF00FF00", 807), (r.VIDEO, "F000F000F000F", 87),
            (r.VIDEO_CLEAR, "FFF0FFF0FFF0FFF0", 35))}
        return outputs

    @classmethod
    def check_fanout(cls, r, rows):
        cls.need(rows["OUTPUT"] == cls.output_rows(r) and
                 (len(rows["SINK"]), cls.load_digest(rows["SINK"])) == cls.SINKS,
                 "changed City controller output, video mask or sink")
        ff = defaultdict(list)
        loads = []
        for n, out, index, peer, kind, port in rows["SINK"]:
            loads.append([n, peer, port.lower()])
            if kind == "FF":
                ff[n, port].append(peer)
        cls.need(sorted(ff[r.C0, "D"]) == sorted((r.LAB, r.CARRIER)) and
                 sorted(ff[r.CARRIER, "D"]) == sorted(r.HIPI), "wrong City controller stage")
        return {"ena": sorted(ff[r.VIDEO, "ENA"]), "sclr": sorted(ff[r.VIDEO_CLEAR, "SCLR"]),
                "loads": sorted(loads)}


class DiscControllerPhysicalProof(ControllerReplicaPhysicalProof):
    """Five active copies fed by a shared LUT, including the low-fanout clear copy."""

    FUNCTION = DiscControllerFunctionalProof
    LAYOUT = "city-disc-gated-data-replicas-v1"
    LAB = ControllerReplicaPhysicalProof.LAB
    COPY = ControllerPhysicalProof.BASE + "~_Duplicate"
    DRC_ROWS = (
        (LAB, "(66, 31)", "40729", "(64, 25)", "34", "1390441", ""),
        (COPY + "_2", "(66, 31)", "17541", "(41, 20)", "24", "436043", ""),
        (COPY, "(66, 31)", "11839", "(58, 21)", "22", "269237", ""),
        (COPY + "_1", "(62, 22)", "7357", "(39, 19)", "22", "168334", ""),
    )
    DRC_SHA = CITY_RAM_REPORTS[wet_routes_signoff.DISC_RECORD][1]
    Q_SHA = "e7210484c999daf789db58f16bdc0afdacac73a78f10550dea8dc71fc4d1eac4"
    POINT_SHA = "78be71d94056b2f741f1b516c57c370754ed878f379927bbacf302be72991fe4"
    CMP_SHA = "8cd94ff2deba198f123969f4635f525c9e7d125b106cd7da75bd650844500d24"
    PATH_COUNT = 144

    @classmethod
    def report_names(cls):
        return super().report_names() | {'polarity-cmp.tsv', 'polarity-grid.tsv'} | DiscClearProof.FILES

    @classmethod
    def inspect_cmp(cls, path):
        r = cls.FUNCTION._roles()
        rows = cls._rows(path, {"ATOM": 3, "KEY": 3, "INPUT": 9, "OUTPUT": 6, "SINK": 6})
        cls.need(cls.load_digest((key, *row) for key, group in rows.items() for row in group) == cls.CMP_SHA,
                 "changed disc placement, physical controls or fanout")
        # Require both D masks and all five paths to use the old stage-0 Q,
        # with no second active register in the transparent carrier path.
        sites = {n: site for n, _, site in rows["ATOM"]}
        ffs = {n for n, kind, _ in rows["ATOM"] if kind == "FF"}
        idle = cls.G + "console|vram|state.IDLE"
        cls.need(ffs == {*r.FFS, r.RELEASE, r.READY_IN, idle, idle + "~DUPLICATE"} and
                 all((n, "BOOL_FF_IS_BYPASSED", str(int(n == r.CARRIER))) in rows["KEY"] and
                     (n, "ENUM_PHYS_MODE", "HIPI" if n in r.HIPI else "LAB") in rows["KEY"] for n in ffs),
                 "wrong disc controller or idle storage mode")
        drivers = {(name, port): source for name, _, port, source, _, _, _, _, _ in rows["INPUT"]}
        wanted = {(n, "CLK"): cls.PLL for n in ffs}
        wanted.update({
            (cls.FUNCTION.MASK0, "DATAE"): r.READY_IN, (cls.FUNCTION.MASK0, "DATAC"): r.RELEASE,
            (cls.FUNCTION.MASK1, "DATAA"): r.C0, (cls.FUNCTION.MASK1, "DATAC"): r.RELEASE,
            (r.C0, "D"): cls.FUNCTION.MASK0, (r.LAB, "D"): cls.FUNCTION.MASK1,
            (r.CARRIER, "D"): cls.FUNCTION.MASK1, **{(n, "D"): r.CARRIER for n in r.HIPI},
            (r.VIDEO, "DATAD"): r.READY, (r.VIDEO, "DATAC"): r.RELEASE,
            (r.VIDEO_CLEAR, "DATAA"): r.RESET_HIPI, (r.VIDEO_CLEAR, "DATAC"): r.RELEASE,
            (r.TERMINAL, "DATAA"): r.VIDEO, (r.TERMINAL, "DATAD"): idle,
        })
        cls.need(wanted.items() <= drivers.items() and
                 all((n, "SCLR") not in drivers and (n, "ENA") not in drivers for n in r.FFS),
                 "wrong disc gated reset or ready source")
        edges = sorted([n, peer, port.lower()] for n, _, _, peer, _, port in rows["SINK"])
        return sites, {"loads": edges,
                       "ena": sorted(p for n, p, k in edges if n == r.VIDEO and k == "ena"),
                       "sclr": sorted(p for n, p, k in edges if n == r.VIDEO_CLEAR and k == "sclr")}

    @classmethod
    def gated_points(cls, r, sites, n, role):
        mask = cls.FUNCTION.MASK0 if n == r.C0 else cls.FUNCTION.MASK1
        pin = "datac" if role == "reset" else "datae" if n == r.C0 else "dataa"
        points = [(mask + "|" + pin, "ic", sites[mask]), (mask + "|combout", "cell", sites[mask])]
        if n in r.HIPI:
            points += [(r.CARRIER + "|d", "cell", sites[r.CARRIER]), (r.CARRIER + "|q", "cell", sites[r.CARRIER])]
        return [*points, (n + "|d", "ic" if n in r.HIPI else "cell", sites[n])]


class DiscClearProof:
    """LNT-30023 on 32a1804e6. These two selectors implement zero-data muxes."""

    MACHINE = GUEST + 'console|machine|'
    POST = MACHINE + 'system_cpu|bus_mux|state.POST'
    BG = MACHINE + 'renderer.frame|regions|state[5]~RTM'
    MASK = MACHINE + 'unused_mem_rmask'
    COUNT = MACHINE + 'system_cpu|bus_mux|written'
    MATERIAL = MACHINE + 'renderer.frame|raster|texture_raster.active_material'
    DEPTH = MACHINE + 'renderer.frame|raster|constant_depth'
    INVERTERS = {POST: (POST + '~xsyn', 'datab'), BG: (MACHINE + 'renderer.frame|regions|bg~0RTINV', 'datae')}
    # Keyed by the immediate driver of SCLR, including both inversion LUTs.
    # Only the named bits were mapped to this port. Other bits use data LUTs.
    GROUPS = {
        POST: (POST, MASK, {0, 1, 2, 3}, 4),
        INVERTERS[POST][0]: (POST, COUNT, {1, 2}, 3),
        BG: (BG, MATERIAL, {*range(20), 71, *range(76, 85)}, 34),
        INVERTERS[BG][0]: (BG, DEPTH, {0, 3, 6, 7, 10, 11, 14, 15, 16, 18, 19, 20, 27}, 15),
    }
    HEADER = ['Driver', 'Non-Inverted Signal', 'Number of Non-Inverted Signals',
              'Inverted Signal', 'Number of Inverted Signals', 'Waived']
    ROWS = [
        [POST, MASK + '[0]|SCLR', '4', COUNT + '[1]|SCLR', '3', ''],
        [BG, MATERIAL + '[17]~.comb|SCLR', '34', DEPTH + '[3]|SCLR', '15', ''],
    ]
    CMP_SHA = '088b0e70aef4316da37e3868d252832596216d1425f430d2655585eae32cc08b'
    CONE_SHA = '8bc6376b2994787ed9d7f9a8b9df0f864f1863bb07497e88177600f0373b1e03'
    POINT_SHA = '7fde4403ada0dac50d6a3638eba546b4d74af5130dbce3cb08d4e031882aa009'
    DRC_SHA = DiscControllerPhysicalProof.DRC_SHA
    SINKS, DIRECT, CARRIERS, CELLS = 145, 56, 19, 204
    CENSUS = ('2688', '16813')
    PATHS = SINKS * 2 * len(wet_reset.CORNERS)
    FILES = {f'path-{i:03d}.rpt' for i in range(DiscControllerPhysicalProof.PATH_COUNT,
                                               DiscControllerPhysicalProof.PATH_COUNT + PATHS)}

    @classmethod
    def check_drc(cls, text):
        require(hashlib.sha256(text.encode()).hexdigest() == cls.DRC_SHA and
                unwaived_violations(text, 'LNT-30023') == len(cls.ROWS) and
                machine_findings.table(text, 'LNT-30023') == (cls.HEADER, cls.ROWS),
                'unverified reset polarity report, drivers or load counts')

    @classmethod
    def placement(cls, directory):
        proof = DiscControllerPhysicalProof
        cmp = proof._rows(directory / 'polarity-cmp.tsv', {'DRIVER': 4, 'LOAD': 10, 'PIN': 6})
        digest = proof.load_digest((k, *row) for k, group in cmp.items() for row in group)
        require(digest == cls.CMP_SHA, 'changed clear inventory or physical driver')
        sites = {name: site for root, name, kind, site in cmp['DRIVER']}
        require(cmp['DRIVER'] == {(root, name, 'FF' if name == root else 'LCELL_COMB', sites[name])
                                  for name, (root, *_) in cls.GROUPS.items()}, 'wrong clear driver type')
        pins = {(n, port): src for n, port, src, inv, gnd, vcc in cmp['PIN'] if inv == gnd == vcc == '0'}
        require(len(pins) == len(cmp['PIN']), 'inverted, constant or duplicate clear cell input')
        sinks, carriers = {}, set()
        for root, pin, name, kind, site, mode, bypass, latch, transparent, tbff in cmp['LOAD']:
            require(name not in sites and (kind, latch, transparent, tbff) == ('FF', '0', '0', '0') and
                    (mode, bypass) in ({('LAB', '0'), ('LAB', '1')} if name == pin else {('HIPI', '0')}),
                    'unexpected synchronous clear storage mode')
            sites[name] = site
            sinks[name] = root, pin
            if bypass == '1':
                carriers.add(name)
        direct = {n for n, (_, pin) in sinks.items() if n == pin}
        require(len(sinks) == cls.SINKS and len(direct) == cls.DIRECT and len(carriers) == cls.CARRIERS and
                carriers == {p for n, (_, p) in sinks.items() if n != p} and
                pins.keys() == (set(product(sinks, ('CLK', 'D'))) | set(product(direct, ('ENA', 'SCLR')))) and
                all(pins[n, 'CLK'] == proof.PLL for n in sinks) and
                all(pins[n, 'D'] == p and sinks[p] == (root, p) for n, (root, p) in sinks.items() if n != p),
                'missing synchronous pin, bypass link or common clock')
        for src, (root, family, bits, count) in cls.GROUPS.items():
            loads = {n for n in direct if pins[n, 'SCLR'] == src}
            indexed = [re.fullmatch(re.escape(family) + r'\[(\d+)\](?:~(?:DUPLICATE)?(?:\.comb)?)?', n)
                       for n in loads]
            require(len(loads) == count and all(sinks[n] == (root, n) for n in loads) and
                    all(indexed) and {int(m[1]) for m in indexed} == bits, 'wrong clear family, bit or polarity')
        return sites, sinks, pins, carriers

    @staticmethod
    def mask_equation(b, selector, clear, zero_when_high):
        # The authenticated tennm_ff has sclr_over_ena=false. For a bypassed
        # cell the enabled value also drives Q before the edge. When disabled
        # the bypass mux selects the retained FF. Quantify over D, ENA and the
        # prior value independently so even a stalled cycle must preserve it.
        data, enable, old = map(b.var, ('clear-data', 'clear-enable', 'clear-held'))
        actual = b.select(enable, b.both(b.invert(clear), data), old)
        masked = b.select(selector, 0, data) if zero_when_high else b.select(selector, data, 0)
        require(actual == b.select(enable, masked, old), 'clear is not the selected zero-data mux')

    @classmethod
    def equations(cls, net, sinks, pins, carriers):
        clock = ControllerFunctionalProof.CLOCK
        cells = set(cls.GROUPS)
        for root in cls.INVERTERS:
            q = net.clocked(root, clock)
            require((q['ena'], q['sclr']) == ('vcc', 'gnd') and net.cell(root)[1]['power_up'] == '"low"',
                    'unexpected clear selector state')
            inverted, _, drive = net.resolve(q['d'])
            require(not inverted and drive and drive[1] == 'combout', 'missing selector D logic')
            cells.add(drive[0])
        for name, (root, pin) in sinks.items():
            q = net.clocked(name, clock, bypass=name in carriers)
            cells.add(name)
            for port in (('D', 'SCLR', 'ENA') if pin == name else ('D',)):
                inverse, _, driver = net.resolve(q[port.lower()])
                require(not inverse and driver and driver[0] == pins[name, port] and driver[1] in ('q', 'combout'),
                        'clear CMP input differs from final netlist')
                cells.add(driver[0])
            if pin == name:
                # A posted packet has no read lanes. The word counter starts
                # at zero on entry, then accepts increments while posting.
                # A background triangle omits texture metadata and uses its
                # constant depth. Ordinary geometry clears that depth.
                positive = pins[name, 'SCLR'] == root
                cls.mask_equation(net.b, net.b.var(root), net.signal(q['sclr']), positive)
            else:
                require((q['ena'], q['sclr'], q['d']) == ('vcc', 'gnd', net.cell(pin)[2]['q']),
                        'unverified storage after a bypassed clear')
        # Bind the exact data/enable sources as well as both selector D LUTs,
        # all primitive modes, inversion masks, pin polarities and bypass links.
        cone = {n: net.cell(n) for n in cells}
        digest = hashlib.sha256(json.dumps(cone, sort_keys=True, separators=(',', ':')).encode()).hexdigest()
        require(len(cells) == cls.CELLS and digest == cls.CONE_SHA, 'changed clear mux cone or enable equation')
        return digest


    @classmethod
    def timing(cls, directory, sites, sinks, pins):
        proof = DiscControllerPhysicalProof
        grid = proof._rows(directory / 'polarity-grid.tsv', {
            'CENSUS': 2, 'ROOT': 3, 'END': 4, 'FROM': 2, 'PATH': 16, 'POINT': 5})
        require(grid['CENSUS'] == {cls.CENSUS} and
                grid['ROOT'] == {(root, BUS, '0') for root in cls.INVERTERS} and
                grid['END'] == {(n, BUS, 'tennm_ff' if pin == n else 'tennm_ff_hipi', sites[n])
                                for n, (_, pin) in sinks.items()} and
                grid['FROM'] == {(pin, root) for root, pin in sinks.values()},
                'extra async load, wrong clock or changed clear driver')
        points = defaultdict(dict)
        for file, ordinal, node, kind, site in grid['POINT']:
            require(ordinal.isdecimal() and int(ordinal) not in points[file], 'duplicate clear arrival point')
            points[file][int(ordinal)] = (node, kind, site)
        require(points.keys() == cls.FILES and
                proof.load_digest(grid['POINT']) == cls.POINT_SHA,
                'changed clear arrival sites or files')
        expected = set(product(wet_reset.CORNERS, sinks, ('setup', 'hold')))
        files, minima = set(), {}
        for c, root, pin, clock, k, src, dst, fc, tc, launch, latch, finv, tinv, multicycle, slack, f in grid['PATH']:
            key = c, dst, k
            require(key in expected and f in cls.FILES and f not in files and sinks[dst] == (root, pin) and
                    root == src and clock == fc == tc == BUS and finv == tinv == '0' and multicycle == '1 1 0 0' and
                    launch == '0.000' and latch == ('10.000' if k == 'setup' else '0.000') and
                    re.fullmatch(r'[+]?[0-9]+(?:\.[0-9]+)?', slack), 'wrong or negative clear path')
            expected.remove(key)
            files.add(f)
            value = Decimal(slack)
            minima[k] = min(minima.get(k, value), value)
            route = [(root, 'none', sites[root]), (root + '|q', 'utco', sites[root])]
            if pins[pin, 'SCLR'] != root:
                inv, port = cls.INVERTERS[root]
                route += [(inv + '|' + port, 'ic', sites[inv]), (inv + '|combout', 'cell', sites[inv])]
                if root == cls.BG:
                    bit = int(pin.removeprefix(cls.DEPTH + '[').split(']')[0])
                    output = 15 if bit in {11, 14, 16, 20, 27} else 14
                    pad = cls.DEPTH_PAD if hasattr(cls, 'DEPTH_PAD') else f'laboutb[{output}]'
                    route.append((inv + '~cw_ml_mlab/' + pad, 'cell', sites[inv]))
            route.append((pin + '|sclr', 'ic', sites[pin]))
            if pin != dst:
                route += [(pin + '|q', 'cell', sites[pin]), (dst + '|d', 'ic', sites[dst])]
            route.append((dst, 'cell', sites[dst]))
            require(points[f] == dict(enumerate(route)), 'clear path missed its SCLR or downstream storage')
            proof._check_report(directory / f, c, k, root, dst, BUS, BUS, value, data_points=route[1:])
        require(not expected and files == cls.FILES, 'incomplete four-corner clear timing coverage')
        return {key: str(value) for key, value in minima.items()}

    @classmethod
    def inspect(cls, directory, drc, net):
        cls.check_drc(drc)
        sites, sinks, pins, carriers = cls.placement(directory)
        cone = cls.equations(net, sinks, pins, carriers)
        minima = cls.timing(directory, sites, sinks, pins)
        return {'drivers': cls.ROWS, 'cmp_sha256': cls.CMP_SHA, 'cone_sha256': cone,
                'clear_pins': len({pin for _, pin in sinks.values()}), 'bypassed': len(carriers),
                'hyper_registers': sum(name != pin for name, (_, pin) in sinks.items()),
                'timed_arcs': cls.PATHS, 'minimum_ns': minima, 'async_loads': 0}

    @classmethod
    def finding(cls, drc, controller):
        # The controller receipt is replayed from both private native copies
        # before any finding can consume its polarity proof.
        cls.check_drc(drc)
        proof = controller['function']['polarity']
        require(proof['drivers'] == cls.ROWS and proof['cone_sha256'] == cls.CONE_SHA and
                proof['cmp_sha256'] == cls.CMP_SHA and proof['timed_arcs'] == cls.PATHS and
                (proof['clear_pins'], proof['bypassed'], proof['hyper_registers'], proof['async_loads']) ==
                (56, 19, 89, 0), 'incomplete clear proof')
        return {'id': 'LNT-30023', 'violations': 2, 'basis': POLICY, 'rows': cls.ROWS,
                'controller_receipt_sha256': controller['receipt_sha256']}


class CombinedClearProof(DiscClearProof):
    """0944a43cc uses both bus POST and the retimed background selector."""

    DRC_SHA = CITY_RAM_REPORTS[wet_routes_signoff.COMBINED_RECORD][1]
    POST, MASK, COUNT = DiscClearProof.POST, DiscClearProof.MASK, DiscClearProof.COUNT
    BG = DiscClearProof.MACHINE + 'renderer.frame|regions|state[3]~RTM'
    MATERIAL, DEPTH = DiscClearProof.MATERIAL, DiscClearProof.DEPTH
    DEPTH_PAD = 'laboutt[9]'
    INVERTERS = {POST: (POST + '~xsyn', 'dataa'), BG: (DiscClearProof.INVERTERS[DiscClearProof.BG][0], 'datac')}
    GROUPS = {
        POST: (POST, MASK, {0, 1, 2, 3}, 4),
        INVERTERS[POST][0]: (POST, COUNT, {1}, 2),
        BG: (BG, MATERIAL, {*range(1, 10), 11, *range(13, 19), 74, 77, 80}, 20),
        INVERTERS[BG][0]: (BG, DEPTH, {20, 24}, 2),
    }
    ROWS = [[POST, MASK + '[0]|SCLR', '4', COUNT + '[1]|SCLR', '2', ''],
            [BG, MATERIAL + '[17]|SCLR', '20', DEPTH + '[20]|SCLR', '2', '']]
    CMP_SHA = 'a43d79dea0a04f66995df17b0e0204f20a8dab837857e17896dbe2339176c6ff'
    POINT_SHA = 'dcb83905f582a18d159ad2dbcd8924df674eb43ceac4aa1f1945f8bda04ff6da'
    CONE_SHA = 'a418dd145bc20bdd16d8828a8f2e11f9ba295ee034533d5208dbb406f2fd67e3'
    SINKS, DIRECT, CARRIERS, CELLS = 56, 28, 6, 92
    CENSUS = ('2340', '14352')
    PATHS = SINKS * 2 * len(wet_reset.CORNERS)
    FILES = {f'path-{i:03d}.rpt' for i in range(PATHS)}


class RoadControllerPhysicalProof(CityControllerPhysicalProof):
    """Exact ae1c892b fit. The registered duplicate drives both guest clocks."""

    FUNCTION = RoadControllerFunctionalProof
    WIRE_PIN = "datac"
    LAYOUT = "city-road-direct-and-bypassed-replicas-v1"
    LAB = ControllerReplicaPhysicalProof.LAB
    CARRIER = ControllerReplicaPhysicalProof.CARRIER
    BLOCK = ControllerPhysicalProof.BASE + "~BLOCK_INPUT_MUX_PASSTHROUGH_"
    DRC_ROWS = (
        (LAB, "(70, 25)", "43238", "(62, 24)", "34", "1505402", ""),
        (BLOCK + "X70_Y25_N0_I6_dff", "(70, 25)", "12715", "(44, 21)", "23", "297667", ""),
        (BLOCK + "X70_Y25_N0_I30_dff", "(70, 25)", "12099", "(60, 21)", "23", "284645", ""),
        (BLOCK + "X64_Y21_N0_I1_dff", "(64, 21)", "7560", "(39, 18)", "22", "170607", ""),
    )
    DRC_SHA = CITY_RAM_REPORTS[wet_routes_signoff.ROAD_RECORD][1]
    Q_SHA = "89feac077345abb05c8b2a34386eae4f4358cc8b8dd6ed6414e2aef450a0e85a"
    PATH_COUNT = 176
    SINKS = (147, "ad0fc64a011929a6e84d1e7f0b991c40232864f7bfbb191919f25f3e48a7c14f")
    IDLE = ControllerPhysicalProof.G + "console|vram|state.IDLE"
    SITES = {IDLE: "FF_X72_Y19_N20", IDLE + "~DUPLICATE": "FF_X72_Y19_N19",
             FUNCTION.LOAD: "R6_X32_Y23_N0_I5"}
    EXTRA_PATHS = 48
    CMP_SHA = "9648029bd6cdca4ad38bf5559aa808ed07051e3ae9b38a9e1720c5b37cc0ccaf"
    END_SHA = "59f6dc709a3be3766354e3a39bb4e9e0b07aae541c097038dd416dedecaa0b68"
    POINT_SHA = "c830c91089fc217503b6ea1100d6dd293b9d53960fe0a9246a860ecde7189d6f"
    CONTROL_ROW = [FUNCTION.LOAD, "--",
                   FUNCTION.RASTER + "texture_raster.geom_v_center[17]~.comb|SCLR",
                   FUNCTION.RASTER + "texture_raster.depth[1][19]~.comb|ENA", "0", "10", "32", ""]

    @classmethod
    def output_rows(cls, r):
        counts = {r.C0: 2, r.CARRIER: 6, r.LAB: 13, r.RELEASE: 188, **dict.fromkeys(r.HIPI, 1)}
        return {(n, "0", "Q", n, "", str(c)) for n, c in counts.items()} | {
            (r.WIRE, "0", "COMBOUT", r.WIRE, "F0F0F0F0F0F0F0F0", "793"),
            (r.VIDEO, "0", "COMBOUT", r.VIDEO, "F000F000F000F", "88"),
            (r.VIDEO_CLEAR, "0", "COMBOUT", r.VIDEO_CLEAR, "FFFFF0F0FFFFF0F0", "32")}

    @classmethod
    def report_names(cls):
        return super().report_names() | {"road-cmp.tsv", "road-grid.tsv"} | cls.extra_files()

    @classmethod
    def extra_files(cls):
        return {f"path-{i:03d}.rpt" for i in range(cls.PATH_COUNT, cls.PATH_COUNT + cls.EXTRA_PATHS)}

    @classmethod
    def road_loads(cls, path):
        raw = cls._rows(path, {"ATOM": 3, "KEY": 3, "INPUT": 9, "OUTPUT": 6, "SINK": 6, "CONTROL": 6})
        roles = cls.FUNCTION._roles()
        controls = cls.FUNCTION.control_loads()
        # All 42 receivers are bypassed FF primitives. The upstream HIPI
        # is the only active register on this branch of load_context.
        loads = sorted([n, peer, pin.lower()] for n, _, _, peer, _, pin in raw["SINK"])
        cls.need(sorted((peer, port) for n, peer, port in loads if n == cls.FUNCTION.LOAD)
                 == sorted(controls.items()) and
                 len(raw["CONTROL"]) == len(controls) and
                 {v[0] for v in raw["CONTROL"]} == controls.keys() and
                 all(v[2:] == ("1", "0", "0", "0") for v in raw["CONTROL"]),
                 "different raster enable, clear, bypass or pin inversion")
        cls.need(sorted((peer, pin) for n, peer, pin in loads if n == roles.TERMINAL) ==
                 sorted((cls.G + "console|vram|" + n, pin) for n, pin in cls.FUNCTION.TERMINAL_PINS),
                 "different fitted VRAM terminal consumers")
        cls.need(all((n, "FF", site) in raw["ATOM"] and
                     (n, "BOOL_FF_IS_BYPASSED", "0") in raw["KEY"] for n, site in cls.SITES.items()) and
                 cls.load_digest((key, *row) for key, group in raw.items() for row in group) == cls.CMP_SHA,
                 "changed idle, terminal or raster native inventory")
        return loads

    @classmethod
    def road_timing(cls, directory):
        raw = cls._rows(directory / "road-grid.tsv", {"CLOCK": 4, "ASYNC": 2, "COUNT": 3,
                        "END": 4, "CORNER": 1, "PATH": 16, "POINT": 5, "TOTAL": 1})
        expected = set(product(wet_reset.CORNERS, cls.SITES, ("in", "out"), ("setup", "hold")))
        cls.need(raw["CLOCK"] == {(n, cls.C100, "tennm_ff_hipi" if n == cls.FUNCTION.LOAD else "tennm_ff", site)
                                  for n, site in cls.SITES.items()} and
                 raw["ASYNC"] == {(n, "0") for n in cls.SITES} and
                 raw["TOTAL"] == {(str(cls.PATH_COUNT + len(expected)),)} and
                 raw["CORNER"] == {(c,) for c in wet_reset.CORNERS}, "changed idle or raster register clocks")
        ends = defaultdict(set)
        for root, direction, peer, clock in raw["END"]:
            ends[root, direction].add((peer, clock))
        cls.need(cls.load_digest(raw["END"]) == cls.END_SHA and
                 raw["COUNT"] == {(n, d, str(len(values))) for (n, d), values in ends.items()},
                 "changed complete idle or raster timing fanout")
        points = defaultdict(dict)
        for filename, ordinal, node, kind, site in raw["POINT"]:
            cls.need(ordinal.isdecimal() and int(ordinal) not in points[filename], "invalid road timing point")
            points[filename][int(ordinal)] = node, kind, site
        files = cls.extra_files()
        minima = {}
        cls.need(set(points) == files and cls.load_digest(raw["POINT"]) == cls.POINT_SHA,
                 "different road timing point inventory")
        for c, n, direction, domain, k, src, dst, fc, tc, launch, latch, finv, tinv, mc, slack, f in raw["PATH"]:
            key = c, n, direction, k
            cls.need(key in expected and f in files and domain == fc == tc == cls.C100 and
                     finv == tinv == "0" and mc == "1 1 0 0" and re.fullmatch(r"[+]?\d+(?:\.\d+)?", slack) and
                     launch == "0.000" and latch == ("10.000" if k == "setup" else "0.000"),
                     "invalid road timing arc")
            expected.remove(key)
            files.remove(f)
            incoming = direction == "in"
            target, peer = (dst, src) if incoming else (src, dst)
            detail = points[f]
            pin = n + ("|d" if incoming else "|q")
            cls.need(target == n and (peer, cls.C100) in ends[n, direction] and
                     set(detail) == set(range(len(detail))) and
                     [(node, site) for node, _, site in detail.values() if node == pin] == [(pin, cls.SITES[n])] and
                     [node for node, kind, _ in detail.values() if kind == "utco"] == [src + "|q"],
                     "wrong road physical timing endpoint")
            value = Decimal(slack)
            cls._check_report(directory / f, c, k, src, dst, fc, tc, value)
            minima[k] = min(minima.get(k, value), value)
        cls.need(not expected and not files, "missing road setup or hold report")
        return {"timed_arcs": len(raw["PATH"]), "async_loads": 0, "endpoints": len(raw["END"]),
                "minimum_ns": {key: str(value) for key, value in minima.items()}}

    @classmethod
    def inspect(cls, directory, drc):
        physical = super().inspect(directory, drc)
        text = cls.contents(drc).decode()
        cls.need(unwaived_violations(text, "LNT-30010") == 1 and
                 machine_findings.table(text, "LNT-30010")[1] == [cls.CONTROL_ROW],
                 "unexpected raster mixed control warning")
        physical["video_receivers"]["road_loads"] = cls.road_loads(directory / "road-cmp.tsv")
        physical["road_timing"] = cls.road_timing(directory)
        physical["raster_control"] = cls.CONTROL_ROW
        return physical


CONTROLLER_PROOF_POLICY = 'de25-wet-controller-ready-v1'
CONTROLLER_PROJECT = Path('combined/hps/project')
CONTROLLER_VO = Path('simulation/questa/golden_top.vo')


def controller_proof_type(fit, selected):
    if not isinstance(selected, dict):
        proof = ControllerPhysicalProof
    else:
        proof = {p.LAYOUT: p for p in (ControllerReplicaPhysicalProof, CityControllerPhysicalProof,
                                      RoadControllerPhysicalProof, DiscControllerPhysicalProof)}.get(selected['layout'])
        require(proof is not None, 'unknown controller replica layout')
    expected = {CityControllerPhysicalProof: wet_routes_signoff.CITY_RECORD,
                RoadControllerPhysicalProof: wet_routes_signoff.ROAD_RECORD,
                DiscControllerPhysicalProof: wet_routes_signoff.DISC_RECORD}.get(proof)
    require(expected == wet_routes_signoff.city_record(fit), 'City controller report and hardware identity differ')
    return proof


def controller_selection(fit, drc):
    selected = ControllerPhysicalProof.advisory(drc)
    controller_proof_type(fit, selected)
    return selected


def controller_eda_binding(directory, exported):
    """Normalize only the known Quartus 26.3 messages and log of a private EDA copy."""
    before, after = bindings(directory), bindings(exported)
    old, new = (entry['fit']['compiled_database'] for entry in (before, after))
    base = '_compiler/golden_top/_flat/26.3.0/'
    message = base + 'legacy/1/golden_top.eda.qmsgdb'
    report_only = {message, base + 'legacy/1/runlog.db',
                   base + '_all/1/report.cmp.model', base + '_all/1/report.cmp.rdb'}
    added, removed = new.keys() - old.keys(), old.keys() - new.keys()
    changed = {name for name in old.keys() & new.keys() if old[name] != new[name]}
    require(not removed and added <= {message} and changed <= report_only and
            after | {'fit': after['fit'] | {'compiled_database': old}} == before,
            'controller EDA export changed fitted state outside its known diagnostics')
    return {'added': {name: new[name] for name in sorted(added)},
            'changed': {name: [old[name], new[name]] for name in sorted(changed)}}


def fitted_eda_command(tool):
    return [str(tool.with_name('quartus_eda').resolve(strict=True)), 'golden_top', '-c', 'golden_top',
            '--simulation', '--tool=modelsim', '--format=verilog', '--read_settings_files=on', '--write_settings_files=off']


def controller_commands(tool, output, advisory=None):
    project = output / 'eda-inputs' / CONTROLLER_PROJECT
    mode = 'controller-ready-replicas' if isinstance(advisory, dict) else 'controller-ready'
    if isinstance(advisory, dict) and advisory['layout'] == CityControllerPhysicalProof.LAYOUT:
        mode = 'controller-ready-city'
    if isinstance(advisory, dict) and advisory['layout'] == RoadControllerPhysicalProof.LAYOUT:
        mode = 'controller-ready-road'
    if isinstance(advisory, dict) and advisory['layout'] == DiscControllerPhysicalProof.LAYOUT:
        mode = 'controller-ready-disc'
    native = [str(tool), '-t', str(HERE / 'signoff.tcl'),
              str(output / 'sta-inputs' / CONTROLLER_PROJECT), str(output / 'reports'), mode]
    eda = fitted_eda_command(tool)
    model = tool.parent.parent / 'eda/fv_lib/verilog/tennm/tennm_atoms.sv'
    return native, eda, project, model


def controller_tool_inputs(tool, eda_tool, model, *, city=False, disc=False):
    model_root = model.parents[len(Path(ControllerFunctionalProof.ATOMS_REL).parts) - 1]
    paths = (tool, eda_tool, model, model_root / ControllerFunctionalProof.PRIMS_REL,
             Path(__file__), HERE / 'signoff.tcl')
    if city:
        paths += (HERE / 'wet_area_netlist.py', HERE / 'wet_area_wave.py', HERE / 'wet_wave_cdc.py',
                  HERE / 'wet_audio_cdc_topology.py', HERE / 'wet_reset.py')
    if disc:
        paths += (HERE / 'wet_area_routes.py', HERE / 'wet_routes_signoff.py', HERE / 'wet-routes.tcl')
    require(all(path.is_file() and not path.is_symlink() for path in paths),
            'missing or linked controller tool/model inputs')
    return {str(path): a.sha(path) for path in paths}


def controller_proof_receipt(directory, output, tool, advisory):
    fit = bindings(directory)
    sta_copy, eda_copy = (output / name for name in ('sta-inputs', 'eda-inputs'))
    require(not output.is_symlink() and output.is_dir() and
            all(path.is_dir() and not path.is_symlink() for path in (sta_copy, eda_copy)) and
            wet_copy_bindings(directory, sta_copy)(sta_copy) == fit,
            'controller timing proof is not bound to the exact selected fit')
    eda_diagnostics = controller_eda_binding(directory, eda_copy)
    native, eda, project, model = controller_commands(tool, output, advisory)
    eda_log = output / 'eda.log'
    require(all(path.is_file() and not path.is_symlink() for path in (eda_log, output / 'native.log')),
            'missing or linked controller native logs')
    text = eda_log.read_text()
    require('Info (16677): Loading final database.' in text and
            all(f'Loading "final" snapshot for partition "{part}".' in text
                for part in ('root_partition', 'auto_fab_0')) and
            f'Generated file golden_top.vo in folder "{project / CONTROLLER_VO.parent}/"' in text and
            'Quartus Prime EDA Netlist Writer was successful. 0 errors, 0 warnings' in text,
            'missing successful fitted EDA export provenance')
    reports = output / 'reports'
    drc = directory / CONTROLLER_PROJECT / 'output_files/golden_top.tq.drc.signoff.rpt'
    require(ControllerPhysicalProof.advisory(drc) == advisory, 'controller physical nomination changed')
    replicated = isinstance(advisory, dict)
    proof_type = controller_proof_type(fit, advisory)
    city = wet_routes_signoff.city_fit(fit)
    report_hashes = {name: a.sha(reports / name) for name in sorted(proof_type.report_names())}
    physical = proof_type.inspect(reports, drc)
    vo = project / CONTROLLER_VO
    require(vo.is_file() and vo.resolve() == vo, 'missing or linked fitted controller Verilog export')
    vo_sha = a.sha(vo)
    if replicated:
        function = proof_type.FUNCTION.inspect(vo, model, physical['video_receivers'])
        role_matches = (physical['candidates'] == sorted(r[0] for r in advisory['rows']) and
                        set(physical['candidates']) <= set(function['active_stage1']) and
                        physical['active_stage1'] == function['active_stage1'] and
                        physical['carrier_sinks'] == function['audited_carrier_d_consumers'])
    else:
        function = ControllerFunctionalProof.inspect(vo, model)
        role_matches = physical['candidate'] == function['alias'] == advisory[0]
    require(physical['advisory'] == advisory and role_matches and
            physical['physical_stage_identity'] is True and function['functional_polarity_proven'] is True and
            function['vo_sha256'] == vo_sha,
            'controller physical and functional proofs did not establish the nominated role')
    if city:
        # Use the same authenticated final EDA export for the retimed wave
        # bridge and its SDRAM peer. The timing receipt is joined below.
        from boards.de25nano.dreamcast import wet_area_netlist, wet_area_wave, wet_audio_cdc_topology
        model_root = model.parents[len(Path(ControllerFunctionalProof.ATOMS_REL).parts) - 1]
        net = wet_area_netlist.Netlist(vo, model, model_root / ControllerFunctionalProof.PRIMS_REL)
        try:
            require(net.digest == vo_sha, 'City wave handshake used a different netlist')
            if proof_type is DiscControllerPhysicalProof:
                from boards.de25nano.dreamcast import wet_area_routes as mixer
                clear_sources = {
                    'fes_sh7091_bus.sv': mixer.CITY_TENSION_SOURCES['fes_sh7091_bus.sv'],
                    'fes_sh4_bram_system.sv': mixer.CITY_TENSION_SOURCES['fes_sh4_bram_system.sv'],
                    'fes_holly_region.sv': '09fbb92deb11e8a227353736816786078e41367757f39de00275dcd953350a18',
                    'fes_holly_opaque.sv': '35ceb1f10cbd6feac56ab516d8c487bc4126b46664ac11a4e8a37d26005c3dc2',
                }
                for tree in (directory, sta_copy, eda_copy):
                    for name, digest in (mixer.OPB_SOURCES | clear_sources).items():
                        verify_reviewed_source(tree/'combined/hps/project','dreamcast/'+name,digest)
                function['reader'] = mixer.disc_reader((directory.parent/'build-inputs.json').read_bytes())
                function['polarity'] = DiscClearProof.inspect(reports, drc.read_text(), net)
                function['mixer'] = mixer.disc_function(net)
            function['wave_handshake'] = wet_area_wave.inspect(
                net, city=proof_type is CityControllerPhysicalProof, road=proof_type is RoadControllerPhysicalProof,
                disc=proof_type is DiscControllerPhysicalProof)
            function['audio_transfer'] = wet_audio_cdc_topology.inspect_city_function(
                net, road=proof_type is RoadControllerPhysicalProof, disc=proof_type is DiscControllerPhysicalProof)
        finally:
            net.close()
    require(a.sha(vo) == vo_sha and bindings(directory) == fit and
            all(a.sha(reports / name) == digest for name, digest in report_hashes.items()),
            'controller fitted evidence changed while verifying')
    return {'policy': CONTROLLER_PROOF_POLICY, 'bindings': fit, 'advisory': advisory,
            'commands': {'native': native, 'eda': eda, 'eda_workdir': str(project)},
            'tool_inputs_sha256': controller_tool_inputs(
                tool, Path(eda[0]), model, city=city, disc=proof_type is DiscControllerPhysicalProof),
            'report_sha256': report_hashes, 'vo_sha256': vo_sha, 'eda_diagnostics': eda_diagnostics,
            'logs_sha256': {name: a.sha(output / name) for name in ('native.log', 'eda.log')},
            'physical': physical, 'function': function}


def collect_controller_proof(directory, output, tool, advisory):
    output.mkdir()
    before = bindings(directory)
    for leaf in ('sta-inputs', 'eda-inputs'):
        shutil.copytree(directory, output / leaf)
    shutil.copyfile(directory.parent / 'build-inputs.json', output / 'build-inputs.json')
    require(all(bindings(output / leaf) == before for leaf in ('sta-inputs', 'eda-inputs')),
            'controller proof copies differ from the selected fitted inputs')
    native, eda, project, model = controller_commands(tool, output, advisory)
    inputs = controller_tool_inputs(tool, Path(eda[0]), model, city=wet_routes_signoff.city_fit(before),
                                    disc=wet_pvr_reset.disc_fit(before))
    for command, logname, wd in ((native, 'native.log', None), (eda, 'eda.log', project)):
        with (output / logname).open('xb') as log:
            subprocess.run(command, cwd=wd, stdout=log, stderr=subprocess.STDOUT, check=True, timeout=600)
    receipt = controller_proof_receipt(directory, output, tool, advisory)
    require(receipt['bindings'] == before and receipt['tool_inputs_sha256'] == inputs,
            'controller fit, model or native tool changed during collection')
    path = output / 'receipt.json'
    with path.open('x') as stream:
        stream.write(json.dumps(receipt, sort_keys=True, indent=2) + '\n')
    return a.sha(path)


def verify_controller_proof(directory, output, tool, advisory, digest):
    path = output / 'receipt.json'
    require(not output.is_symlink() and output.is_dir() and
            {p.name for p in output.iterdir()} == {'build-inputs.json', 'eda-inputs', 'sta-inputs', 'eda.log',
                                                 'native.log', 'reports', 'receipt.json'} and a.sha(path) == digest,
            'controller proof inventory or receipt binding changed')
    actual = controller_proof_receipt(directory, output, tool, advisory)
    require(json.loads(path.read_bytes()) == actual and a.sha(path) == digest,
            'controller receipt differs from fitted physical and functional evidence')
    return {'policy': CONTROLLER_PROOF_POLICY, 'receipt_sha256': digest, 'advisory': advisory,
            'physical': actual['physical'], 'function': actual['function']}


def writer_reset_command(tool, output):
    return [str(tool), '-t', str(HERE / 'wet-pvr-reset.tcl'), str(output / 'project-inputs' / CONTROLLER_PROJECT),
            str(output / 'reports'), 'writer-capture']


def writer_reset_selection(reports, *, wet):
    if not wet:
        return set()
    # The common collector writes this file even when there are no PVR
    # advisories. Keep that valid empty case on the ordinary proof path.
    rows = (line.split('\t') for line in (reports / 'pvr-tension.tsv').read_text().splitlines())
    return wet_pvr_reset.writer_selection(rows, wet=True)


def writer_reset_receipt(directory, output, tool, selection):
    project = output / 'project-inputs'
    before = bindings(directory)
    require(project.is_dir() and not project.is_symlink() and wet_copy_bindings(directory, project)(project) == before,
            'writer reset proof is not bound to the exact selected fit')
    original = wet_pvr_reset.writer_input_bindings(directory, tool)
    require(wet_pvr_reset.writer_input_bindings(project, tool) == original,
            'writer reset fitted copy does not match the selected sources')
    reports = output / 'reports'
    attestation = {name: wet_pvr_reset.sha(reports / name) for name in sorted(wet_pvr_reset.WRITER_REPORTS)}
    proof = wet_pvr_reset.inspect_writer(reports)
    require(set(proof['targets']) == {target for _, target, _, _ in selection} and
            attestation == {name: wet_pvr_reset.sha(reports / name) for name in attestation} and
            bindings(directory) == before and wet_copy_bindings(directory, project)(project) == before,
            'writer reset proof or fitted bytes changed while verifying')
    return {'policy': wet_pvr_reset.WRITER_POLICY, 'bindings': before, 'inputs': original,
            'command': writer_reset_command(tool, output), 'selected_timing': sorted(map(list, selection)),
            'native_log_sha256': wet_pvr_reset.sha(output / 'native.log'), 'reports_sha256': attestation, 'proof': proof}


def collect_writer_reset(directory, output, tool, selection):
    output.mkdir()
    before = bindings(directory)
    inputs = wet_pvr_reset.writer_input_bindings(directory, tool)
    project = output / 'project-inputs'
    shutil.copytree(directory, project)
    shutil.copyfile(directory.parent / 'build-inputs.json', output / 'build-inputs.json')
    require(bindings(project) == before and wet_pvr_reset.writer_input_bindings(project, tool) == inputs,
            'writer reset proof copy differs from the selected fitted inputs')
    with (output / 'native.log').open('xb') as log:
        subprocess.run(writer_reset_command(tool, output), stdout=log, stderr=subprocess.STDOUT, check=True, timeout=600)
    receipt = writer_reset_receipt(directory, output, tool, selection)
    require(receipt['bindings'] == before and receipt['inputs'] == inputs, 'fitted writer inputs changed during collection')
    path = output / 'receipt.json'
    with path.open('x') as stream:
        stream.write(json.dumps(receipt, sort_keys=True, indent=2) + '\n')
    return a.sha(path)


def verify_writer_reset(directory, output, tool, selection, digest):
    path = output / 'receipt.json'
    require(output.is_dir() and not output.is_symlink() and
            {p.name for p in output.iterdir()} == {'build-inputs.json', 'project-inputs', 'reports', 'native.log', 'receipt.json'} and
            wet_pvr_reset.sha(path) == digest, 'writer reset proof receipt inventory changed')
    actual = writer_reset_receipt(directory, output, tool, selection)
    require(json.loads(path.read_bytes()) == actual and wet_pvr_reset.sha(path) == digest, 'writer reset receipt differs')
    return {'receipt_sha256': digest, **actual['proof']}


def direct_line_selection(drc, reports, *, wet):
    if not wet:
        return []
    from boards.de25nano.dreamcast import wet_pvr_line_path as line

    paths = [line.split('\t') for line in (reports/'pvr-tension.tsv').read_text().splitlines()]
    require(all(len(row) == 9 for row in paths), 'malformed PVR bus path')
    selected = [row for row in paths
                if row[1] == line.SOURCE and row[2] == '-from' and row[4:6] == [line.SOURCE, line.SINK]]
    if selected:
        cols, rows = machine_findings.table(drc, 'TMC-20602')
        require(cols == wet_pvr_reset.TMC_COLUMNS and
                [row for row in rows if row[0] == line.SOURCE] == [list(line.ADVISORY)] and
                len({tuple(row[:4]) for row in selected}) == len(selected) and
                all(row[0] in video_outputs.MODELS and row[3] in ('setup', 'hold') and
                    row[7:] == [BUS, BUS] for row in selected),
                'unexpected direct grant to VRAM line-address advisory or clock')
    return selected


DIRECT_LINE_SOURCES = {
    'dreamcast/fes_de25_dreamcast_system.sv': AICA_SYSTEM_RVALID_SOURCES['dreamcast/fes_de25_dreamcast_system.sv'],
    'dreamcast/fes_dreamcast_vram_axi.sv': AICA_SYSTEM_RVALID_SOURCES['dreamcast/fes_dreamcast_vram_axi.sv'],
    'dreamcast/fes_sh4_bram_system.sv': wet_pvr_reset.SOURCES['fes_sh4_bram_system'],
}


def direct_line_inputs(directory, tool):
    project = directory/'combined/hps/project'
    for name, digest in DIRECT_LINE_SOURCES.items():
        verify_reviewed_source(project, name, digest)
    return {'sources': DIRECT_LINE_SOURCES, 'tool': a.sha(tool), 'signoff': a.sha(Path(__file__)),
            'verifier': a.sha(HERE/'wet_pvr_line_path.py'), 'collector': a.sha(HERE/'wet-pvr-line-path.tcl')}


def direct_line_command(tool, output):
    return [str(tool), '-t', str(HERE/'wet-pvr-line-path.tcl'),
            str(output/'project-inputs/combined/hps/project'), str(output/'reports')]


def direct_line_receipt(directory, output, tool, selection):
    from boards.de25nano.dreamcast import wet_pvr_line_path as line

    project = output/'project-inputs'
    before = bindings(directory)
    bound_copy = wet_copy_bindings(directory, project)
    inputs = direct_line_inputs(directory, tool)
    require(project.is_dir() and not project.is_symlink() and
            bound_copy(project) == before and direct_line_inputs(project, tool) == inputs,
            'direct line path was not queried from an exact fitted copy')
    reports = output/'reports'
    require(reports.is_dir() and not reports.is_symlink() and
            all(path.is_file() and not path.is_symlink() for path in reports.iterdir()),
            'missing or linked direct line evidence')
    hashes = {path.name: a.sha(path) for path in sorted(reports.iterdir())}
    native = a.sha(output/'native.log')
    proof = line.inspect(reports)
    require(all(a.number(slack, 'common direct line timing') ==
                a.number(proof['slack_ns'][corner][kind], 'direct pin timing')
                for corner, _, _, kind, _, _, slack, _, _ in selection),
            'direct line proof slack differs from the original worst pair')
    require(hashes == {path.name: a.sha(path) for path in sorted(reports.iterdir())} and
            native == a.sha(output/'native.log') and bindings(directory) == before and
            bound_copy(project) == before and direct_line_inputs(directory, tool) == inputs,
            'direct line physical evidence changed during verification')
    return {'bindings': before, 'inputs': inputs, 'command': direct_line_command(tool, output),
            'native_log_sha256': native, 'reports_sha256': hashes, 'selection': selection, 'proof': proof}


def collect_direct_line(directory, output, tool, selection):
    output.mkdir()
    inputs = direct_line_inputs(directory, tool)
    project = output/'project-inputs'
    shutil.copytree(directory, project)
    shutil.copyfile(directory.parent/'build-inputs.json', output/'build-inputs.json')
    before = bindings(directory)
    require(bindings(project) == before and direct_line_inputs(project, tool) == inputs,
            'direct line private copy differs before collection')
    with (output/'native.log').open('xb') as log:
        subprocess.run(direct_line_command(tool, output), stdout=log, stderr=subprocess.STDOUT, check=True, timeout=600)
    receipt = direct_line_receipt(directory, output, tool, selection)
    require(receipt['bindings'] == before and receipt['inputs'] == inputs,
            'direct line selected fit or collector changed during extraction')
    path = output/'receipt.json'
    with path.open('x') as stream:
        stream.write(json.dumps(receipt, sort_keys=True, indent=2)+'\n')
    return a.sha(path)


def verify_direct_line(directory, output, tool, selection, digest):
    path = output/'receipt.json'
    require(output.is_dir() and not output.is_symlink() and
            {entry.name for entry in output.iterdir()} == {'build-inputs.json', 'project-inputs', 'reports',
                                                          'native.log', 'receipt.json'} and a.sha(path) == digest,
            'missing or unexpected direct line sidecar or receipt')
    actual = direct_line_receipt(directory, output, tool, selection)
    require(json.loads(path.read_bytes()) == actual and a.sha(path) == digest, 'changed direct line proof receipt')
    return actual['proof']


def wet_audio_cdc_rows(drc, *, wet):
    """Select only the exact independently constrained fitted audio roles."""
    if not wet:
        return []
    audio = audio_signoff.BASE
    policies = (
        ('CDC-50002', 'High', ['From', 'To', 'From Clock', 'To Clock', 'Reason', 'Waived'],
         {(audio+'|'+source, audio+'|'+sink, launch, latch, 'Asynchronous transfer', '')
          for source, sink, launch, latch in audio_signoff.CDC[:3]}),
        ('CDC-50102', 'Low', ['Source Nodes', 'Synchronization Nodes', 'From Clock', 'To Clock',
                             'Chain Length', 'CDC Type', 'Transfer Width', 'Waived'],
         {(audio+'|held_sample[*]', audio+'|pcm[*]', audio_signoff.SRC, audio_signoff.MCLK,
           '2', 'CE-Type CDC Bus', '32', '')}),
    )
    selected = []
    for rule, severity, columns, expected in policies:
        count = unwaived_violations(drc, rule)
        summary = re.findall(r'^; '+rule+r' - [^;]+;\s*(\w+)\s*;\s*\d+\s*;\s*0\s*;', drc, re.M)
        require(summary == [severity], 'unexpected Dreamcast audio CDC severity')
        if not count:
            continue
        cols, rows = machine_findings.table(drc, rule)
        require(cols == columns and count == len(rows) == len(expected) and set(map(tuple, rows)) == expected,
                'unexpected Dreamcast audio CDC topology finding: '+rule)
        selected.append({'id': rule, 'violations': count, 'rows': rows})
    return selected


AUDIO_CDC_TOPOLOGY_POLICY = 'de25-wet-audio-cdc-native-v1'


def audio_cdc_inputs(directory, tool):
    original = audio_signoff.original_inputs(directory/'combined/hps/project')
    return {'audio': original, 'tool': a.sha(tool), 'signoff': a.sha(Path(__file__)),
            'collector': a.sha(HERE/'wet-audio-cdc-topology.tcl'), 'verifier': a.sha(HERE/'wet_audio_cdc_topology.py')}


def audio_cdc_command(tool, output):
    return [str(tool), '-t', str(HERE/'wet-audio-cdc-topology.tcl'),
            str(output/'project-inputs/combined/hps/project'), str(output/'reports')]


def audio_cdc_receipt(directory, output, tool, findings, timing_digest):
    from boards.de25nano.dreamcast import wet_audio_cdc_topology

    project = output/'project-inputs'
    before = bindings(directory)
    check_copy = wet_copy_bindings(directory, project)
    inputs = audio_cdc_inputs(directory, tool)
    timing_receipt = output.parent/'audio/receipt.json'
    require(a.sha(timing_receipt) == timing_digest and project.is_dir() and not project.is_symlink() and
            check_copy(project) == before and audio_cdc_inputs(project, tool) == inputs,
            'audio CDC topology and audio timing do not use the same fitted inputs')
    reports = output/'reports'
    require(reports.is_dir() and not reports.is_symlink() and {p.name for p in reports.iterdir()} == {'timing.tsv', 'physical.tsv'},
            'unexpected fitted Dreamcast audio CDC report inventory')

    def report_hashes():
        return {name: a.sha(reports/name) for name in ('timing.tsv', 'physical.tsv')}

    hashes = report_hashes()
    log = a.sha(output/'native.log')
    record = wet_routes_signoff.city_record(before)
    proof = wet_audio_cdc_topology.inspect(reports, area=wet_routes_signoff.area_fit(before),
                                           city=record is not None, road=record == wet_routes_signoff.ROAD_RECORD,
                                           opb=wet_routes_signoff.opb_fit(before),
                                           disc=record == wet_routes_signoff.DISC_RECORD,
                                           combined=wet_routes_signoff.combined_fit(before))
    require(proof.get('control_chains') == 3 and proof.get('pcm_lanes') == 32 and
            report_hashes() == hashes and a.sha(output/'native.log') == log and
            a.sha(timing_receipt) == timing_digest and bindings(directory) == before and
            check_copy(project) == before and audio_cdc_inputs(directory, tool) == inputs,
            'incomplete or changed fitted audio CDC topology or timing evidence')
    return {'policy': AUDIO_CDC_TOPOLOGY_POLICY, 'bindings': before, 'inputs': inputs,
            'command': audio_cdc_command(tool, output), 'native_log_sha256': log, 'reports_sha256': hashes,
            'audio_timing_receipt_sha256': timing_digest, 'findings': findings, 'proof': proof}


def verify_city_audio_join(function, topology):
    keys = {'control_chains', 'pcm_lanes', 'held_enable', 'capture_enable', 'held_sync_clear', 'source_hold_driver'}
    require(topology is not None and set(function) == keys and
            all(topology.get(k) == function[k] for k in keys),
            'City PCM topology and fitted register equations disagree')


def collect_audio_cdc(directory, output, tool, findings, timing_digest):
    output.mkdir()
    project = output/'project-inputs'
    shutil.copytree(directory, project)
    shutil.copyfile(directory.parent/'build-inputs.json', output/'build-inputs.json')
    before = bindings(directory)
    inputs = audio_cdc_inputs(directory, tool)
    require(bindings(project) == before and audio_cdc_inputs(project, tool) == inputs,
            'audio CDC private copy differs before collection')
    with (output/'native.log').open('xb') as log:
        subprocess.run(audio_cdc_command(tool, output), stdout=log, stderr=subprocess.STDOUT, check=True, timeout=600)
    receipt = audio_cdc_receipt(directory, output, tool, findings, timing_digest)
    require(receipt['bindings'] == before and receipt['inputs'] == inputs, 'audio CDC fit or proof inputs changed')
    path = output/'receipt.json'
    with path.open('x') as stream:
        stream.write(json.dumps(receipt, sort_keys=True, indent=2)+'\n')
    return a.sha(path)


def verify_audio_cdc(directory, output, tool, findings, audio_timing, digest):
    path = output/'receipt.json'
    require(audio_timing and audio_timing.get('policy') == audio_signoff.POLICY and
            audio_timing.get('net_delay_pairs') == 35 and audio_timing.get('fitted_corner_count') == 4 and
            audio_timing.get('effective_exception_paths') == 420 and audio_timing.get('skew_corners') == 4,
            'audio CDC findings lack full independent fitted timing proof')
    require(output.is_dir() and not output.is_symlink() and
            {entry.name for entry in output.iterdir()} == {'build-inputs.json', 'project-inputs', 'reports',
                                                          'native.log', 'receipt.json'} and a.sha(path) == digest,
            'missing or unexpected audio CDC proof receipt')
    actual = audio_cdc_receipt(directory, output, tool, findings, audio_timing['receipt_sha256'])
    require(json.loads(path.read_bytes()) == actual and a.sha(path) == digest, 'changed fitted audio CDC proof receipt')
    return {**actual['proof'], 'policy': AUDIO_CDC_TOPOLOGY_POLICY, 'receipt_sha256': digest}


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
    drc_path = directory / 'combined/hps/project/output_files/golden_top.tq.drc.signoff.rpt'
    drc = drc_path.read_text()
    controller = controller_selection(fit, drc_path) if wet else None
    command = signoff_command(tool, copied / 'combined/hps/project', reports, pvr_tension_endpoints(drc),
                              [row[0] for row in trace_snapshot_rows(drc, wet=wet)], wet=wet,
                              hps_only=LOADER_HOST_KEY in fit)
    with (output / 'quartus-sta.log').open('wb') as stream:
        # Keep every corner and both path directions even when a denser
        # fit reports many more endpoints. The managed job still has its
        # own cap in addition to this bounded STA subprocess.
        dense = (wet_pvr_reset.road_fit(fit) or wet_routes_signoff.opb_fit(fit) or
                 wet_routes_signoff.city_record(fit)==wet_routes_signoff.DISC_RECORD)
        seconds = wet_pvr_reset.ROAD_QUERY_SECONDS if dense else 600
        subprocess.run(command, stdout=stream, stderr=subprocess.STDOUT, check=True, timeout=seconds)
    require(bindings(directory) == fit and a.sha(tool) == digest, 'fit or tool changed during review')
    receipt = {'bindings': fit, 'tool_sha256': digest, 'command': command,
               'reports_sha256': {name: a.sha(reports / name) for name in
                                  REPORTS | ({SDRAM_REPORT} if dry_sdram else set()) |
                                  ({WAVE_CLEAR_REPORT} if wet else set())}}
    if audio_receipt is not None:
        receipt['audio_receipt_sha256'] = audio_receipt
    if wet:
        canonical = (directory.parent / 'build-inputs.json').read_bytes()
        wet_hps_compat.collect(directory / 'combined/hps', output / 'hps-io-compatibility',
                               tool.with_name('quartus_pfg'), canonical)
        receipt['hps_io_compatibility_sha256'] = a.sha(output / 'hps-io-compatibility/receipt.json')
        receipt['wet_receipts_sha256'] = collect_wet(directory, output, tool)
        if controller is not None:
            receipt['controller_ready_sha256'] = collect_controller_proof(directory, output / 'controller-ready',
                                                                         tool, controller)
        writer = writer_reset_selection(reports, wet=wet)
        if writer:
            receipt['writer_reset_sha256'] = collect_writer_reset(directory, output / 'writer-reset', tool, writer)
        direct_line = direct_line_selection(drc, reports, wet=True)
        if direct_line:
            receipt['direct_line_sha256'] = collect_direct_line(directory, output/'direct-line', tool, direct_line)
        audio_cdc = wet_audio_cdc_rows(drc, wet=True)
        if audio_cdc:
            require(audio_receipt, 'wet audio CDC has no independently collected audio timing receipt')
            receipt['audio_cdc_sha256'] = collect_audio_cdc(directory, output/'audio-cdc', tool, audio_cdc, audio_receipt)
        require(bindings(directory) == fit and a.sha(tool) == digest, 'fit or tool changed during wet review')
    (output / 'receipt.json').write_text(json.dumps(receipt, indent=2, sort_keys=True) + '\n')


def verify(directory, review):
    directory = Path(directory).resolve()
    build_record = directory.parent / 'build-inputs.json'
    if build_record.is_file() and a.sha(build_record) == MVC_RECORD:
        return verify_mvc(directory, review)
    output = Path(review) / 'dreamcast-sidecar'
    reports = output / 'reports'
    receipt = json.loads((output / 'receipt.json').read_text())
    tool = Path(receipt['command'][0])
    drc_path = directory / 'combined/hps/project/output_files/golden_top.tq.drc.signoff.rpt'
    drc = drc_path.read_text()
    fit = bindings(directory)
    wet = WET_WIP_KEY in fit
    controller = controller_selection(fit, drc_path) if wet else None
    require(('controller_ready_sha256' in receipt) == (controller is not None) and
            (controller is not None or not os.path.lexists(output / 'controller-ready')),
            'missing or unexpected wet controller proof')
    pvr = pvr_tension_endpoints(drc)
    trace_rows = trace_snapshot_rows(drc, wet=wet)
    trace_buses = [row[0] for row in trace_rows]
    require(receipt['bindings'] == fit and a.sha(tool) == receipt['tool_sha256'] and
            receipt['command'] == signoff_command(tool, output / 'project-inputs/combined/hps/project', reports,
                                                  pvr, trace_buses, wet=wet, hps_only=LOADER_HOST_KEY in fit),
            'fit, tool or command changed')
    require(('wet_receipts_sha256' in receipt) == wet, 'missing or unexpected native wet proofs')
    require(('hps_io_compatibility_sha256' in receipt) == wet,
            'missing or unexpected native HPS I/O compatibility proof')
    hps_io_compatibility = None
    if wet:
        canonical = (directory.parent / 'build-inputs.json').read_bytes()
        hps_io_compatibility = wet_hps_compat.verify_fitted(directory / 'combined/hps',
            output / 'hps-io-compatibility', tool.with_name('quartus_pfg'), canonical,
            receipt_sha256=receipt['hps_io_compatibility_sha256'])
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
    road = wet_pvr_reset.road_fit(fit)
    opb = wet_routes_signoff.opb_fit(fit)
    disc = wet_routes_signoff.city_record(fit)==wet_routes_signoff.DISC_RECORD
    combined = wet_routes_signoff.combined_fit(fit)
    city_links = (wet_proofs['pvr-reset']['folded_layout']['physical']['connections']
                  if wet_routes_signoff.city_fit(fit) or opb or combined else None)
    loads, timing = review_reports(reports, gdrom, wet=wet, fabric_clear_copy_timing=replica_clear_timing,
                                   city_links=None if road or opb or disc or combined else city_links,
                                   hps_only=LOADER_HOST_KEY in fit)
    require(report_rows(reports, 'bank-b-ready.tsv', 2) == [[CAL_META, CAL_READY]],
            'Bank B calibration first stage does not feed exactly one second stage')
    mux_grants = verify_pvr_mux_cones(reports, pvr, combined=combined)
    c2_links = verify_pvr_c2_cones(reports, pvr)
    connections, trace_connections, owner_copy = verify_fitted_connections(
        reports, pvr, mux_grants, trace_buses, wet=wet, city_links=city_links, road=road, opb=opb, disc=disc, combined=combined)
    writer = writer_reset_selection(reports, wet=wet)
    require(('writer_reset_sha256' in receipt) == bool(writer) and
            (writer or not os.path.lexists(output / 'writer-reset')), 'missing or unexpected writer reset proof')
    writer_reset = verify_writer_reset(directory, output / 'writer-reset', tool, writer,
                                       receipt['writer_reset_sha256']) if writer else None
    direct_line = direct_line_selection(drc, reports, wet=wet)
    require(('direct_line_sha256' in receipt) == bool(direct_line) and
            (direct_line or not os.path.lexists(output/'direct-line')), 'missing or unexpected direct line path proof')
    direct_line_proof = verify_direct_line(directory, output/'direct-line', tool, direct_line,
                                          receipt['direct_line_sha256']) if direct_line else None
    pvr_timing = verify_pvr_tension(reports, pvr, mux_grants, c2_links, connections, owner_copy, wet=wet,
                                    writer_reset=writer, direct_line=direct_line, city_links=city_links, road=road, opb=opb, disc=disc, combined=combined)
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
        if city_links is not None:
            witnessed_sources.update({
                'dreamcast/fes_de25_dreamcast_system.sv': wet_pvr_reset.CITY_SOURCES['fes_de25_dreamcast_system'],
                'dreamcast/fes_dreamcast_gdrom.sv': 'e66bbd426e4b47b2a1d9f340c26531f299cdad2ccdcd408fcd62f2578e0910cf',
                'dreamcast/fes_dreamcast_vram_axi.sv': '83e07cedef9a4c2514f2855a7c657946d5d72b6433165cdc05e5bfaa55b09e87',
                'dreamcast/fes_sh4.sv': '1d3b9038f43d85f2e593e682648287be18d177cbda617e3db99c82efd32b2e49',
                'dreamcast/fes_dreamcast_c2dma.sv': 'dfb1dfc8dab93850d2901b2b92bf7d4c7d2d55324d903d425dbbfb616ce4ef55',
                'dreamcast/fes_sh7091_dmac.sv': 'b382babc66e7a13c0a5ff83e2292dfc22e6e8655f3615745ddc05110d0a1e3ed',
                'dreamcast/fes_dreamcast_pvr_dma.sv': 'ac304f605127c7bb117b4c41b868df9226c5e25899dcff257c1219288ae2ab7f',
            })
    for tree in (Path(directory), output / 'project-inputs'):
        for name, digest in witnessed_sources.items():
            verify_reviewed_source(tree / 'combined/hps/project', name, digest)
    wet_endpoints = set()
    if wet:
        wet_endpoints.update((wet_reset.P, wet_reset.WR, wet_reset.F))
        if wet_routes_signoff.area_fit(fit):
            wet_endpoints.update(wet_proofs['mix-routes']['tension']['endpoints'])
        pvr_proof = wet_proofs['pvr-reset']
        if wet_routes_signoff.city_fit(fit) or combined:
            require(wet_pvr_reset.city_pair(pvr_proof['advisory'],road=road,disc=disc,combined=combined) and
                    pvr_proof['roles']==[row[0] for row in pvr_proof['advisory']],
                    'City PVR reset proof does not cover both advisory groups')
            wet_endpoints.update(pvr_proof['roles'])
        elif wet_routes_signoff.opb_fit(fit):
            require(wet_pvr_reset.opb_groups(pvr_proof['advisory']) and
                    pvr_proof['roles']==[row[0] for row in pvr_proof['advisory']],
                    'OPB PVR reset proof does not cover all three advisory groups')
            wet_endpoints.update(pvr_proof['roles'])
        elif pvr_proof['role'] is not None:
            wet_endpoints.add(pvr_proof['role'])
        if 'wide_pending_replica' in wet_proofs['reset-roles']:
            wet_endpoints.add(wet_proofs['reset-roles']['wide_pending_replica']['advisory'])
        if replica is not None:
            wet_endpoints.add(wet_reset.F_COPY)
    controller_ready = None
    if controller is not None:
        controller_ready = verify_controller_proof(directory, output / 'controller-ready', tool, controller,
                                                   receipt['controller_ready_sha256'])
        verified = controller_ready['physical']
        wet_endpoints.update(verified['candidates'] if isinstance(controller, dict) else [verified['candidate']])
    if wet_routes_signoff.city_fit(receipt['bindings']) or opb or combined:
        if opb or combined:
            # Both width-fit controller receivers also require direct stage-zero timing.
            startup = wet_proofs['pvr-reset']['folded_layout']['startup']
            require(controller_ready is None and startup['reset_edge_before_observation'],
                    'unexpected OPB controller layout or missing startup reset')
            active = {CONTROLLER_READY}
            if combined:
                active.add(CONTROLLER_READY+'~DUPLICATE')
                require(active<=set(city_links['registers']), 'untimed controller copy')
        else:
            verify_city_wave_join(controller_ready, wet_proofs)
            active = set(controller_ready['function']['active_stage1'])
        reviewed = wet_proofs['pvr-reset']['folded_layout']['physical']['routes']
        route_names = set(reviewed['endpoints'])
        route_count = 72 if combined else 55 if disc else 48 if opb else 47 if road else 60
        require(len(route_names)==route_count and route_names.isdisjoint(wet_endpoints|set(pvr_timing)) and
                reviewed['timing_rows']==route_count*16 and reviewed['async_loads']==0 and
                (set(reviewed['controllers'])==active if opb or combined else set(reviewed['controllers'])<=active),
                'incomplete City routing coverage or unproved controller stage')
        wet_endpoints.update(route_names)
        if disc:
            require(set(city_links['controllers'])==active, 'disc bus has an unproved controller stage')
        require(city_links['controller'] in active,
                'City VRAM owner uses an unproved controller stage')
    findings = review_findings(drc, loads, pvr_timing, wet_endpoints=wet_endpoints,
                               raster_control=controller_ready['physical'].get('raster_control')
                               if controller_ready else None)
    if wet_routes_signoff.city_fit(fit) or wet_routes_signoff.opb_fit(fit) or wet_routes_signoff.combined_fit(fit):
        findings.append(city_ram_finding(fit, directory / 'combined/hps/project', drc))
    if wet_routes_signoff.combined_fit(fit):
        CombinedClearProof.check_drc(drc)
        mixer = wet_proofs['mix-routes']
        clear = mixer['polarity']
        require(clear['drivers'] == CombinedClearProof.ROWS and clear['cmp_sha256'] == CombinedClearProof.CMP_SHA and
                clear['cone_sha256'] == CombinedClearProof.CONE_SHA and clear['timed_arcs'] == CombinedClearProof.PATHS and
                (clear['clear_pins'], clear['bypassed'], clear['hyper_registers'], clear['async_loads']) == (28,6,28,0),
                'incomplete combined POST and region clear proof')
        findings.append({'id':'LNT-30023', 'violations':2, 'basis':POLICY, 'rows':CombinedClearProof.ROWS,
                         'mixer_receipt_sha256':mixer['receipt_sha256']})
    if disc:
        findings.append(DiscClearProof.finding(drc, controller_ready))
    if wet:
        wet_row = wet_proofs['mix-routes']['advisory']
        if wet_row is not None:
            trace_rows = trace_rows + [wet_row]
    if trace_rows:
        findings.append({'id': 'FLP-40006', 'violations': len(trace_rows), 'basis': POLICY, 'rows': trace_rows})
    aica_timing = audio_signoff.verify(Path(directory) / 'combined/hps/project', output / 'audio',
                                     tool, receipt['audio_receipt_sha256']) if aica_audio else None
    audio_cdc = wet_audio_cdc_rows(drc, wet=wet)
    require(('audio_cdc_sha256' in receipt) == bool(audio_cdc) and
            (audio_cdc or not os.path.lexists(output/'audio-cdc')), 'missing or unexpected wet audio CDC proof')
    audio_cdc_proof = None
    if audio_cdc:
        audio_cdc_proof = verify_audio_cdc(directory, output/'audio-cdc', tool, audio_cdc, aica_timing,
                                          receipt['audio_cdc_sha256'])
        findings.extend({**finding, 'basis': AUDIO_CDC_TOPOLOGY_POLICY,
                         'topology_receipt_sha256': audio_cdc_proof['receipt_sha256'],
                         'timing_receipt_sha256': aica_timing['receipt_sha256']} for finding in audio_cdc)
    if wet_routes_signoff.city_fit(fit):
        verify_city_audio_join(controller_ready['function']['audio_transfer'], audio_cdc_proof)
    if wet_routes_signoff.opb_fit(fit) or combined:
        verify_city_audio_join(wet_proofs['mix-routes']['audio_transfer'], audio_cdc_proof)
    return {'policy': POLICY, 'receipt_sha256': a.sha(output / 'receipt.json'),
            **({'aica_audio_timing': aica_timing} if aica_audio else {}),
            **({'audio_cdc_topology_proof': audio_cdc_proof} if audio_cdc_proof else {}),
            **({'controller_ready_proof': controller_ready} if controller_ready else {}),
            **({'writer_reset_proof': writer_reset} if writer_reset else {}),
            **({'direct_line_path_proof': direct_line_proof} if direct_line_proof else {}),
            'reset_rows': reset_rows(drc, aica_sdram, wet=wet, hps_only=LOADER_HOST_KEY in fit), 'findings': findings,
            'worst_slack_ns': timing, 'pvr_tension_worst_slack_ns': pvr_timing,
            **({'render_trace_snapshot_worst_slack_ns': trace_timing} if trace_buses else {}),
            **({'aica_sdram_worst_slack_ns': sdram_timing(reports)} if dry_sdram else {}),
            **({'wet_fit': {'record_sha256': fit['fit']['build_record_sha256'],
                            'payload_sha256': fit['fit']['artifacts']['linux-boot.core.rbf'],
                            'proof_policies': {role: value['policy'] for role, value in wet_proofs.items()},
                            'hps_io_compatibility': hps_io_compatibility,
                            **({'city_compiled_sha256': fit['city_compiled_sha256']}
                               if 'city_compiled_sha256' in fit else {})},
                'wet_proofs': wet_proofs} if wet else {})}
