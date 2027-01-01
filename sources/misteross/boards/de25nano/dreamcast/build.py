#!/usr/bin/env python3
"""Prepare the DE25 Dreamcast LPDDR4 board diagnostic and its AXI simulation."""
from argparse import ArgumentParser
from hashlib import sha256
from importlib.util import module_from_spec, spec_from_file_location
import json
from pathlib import Path
import re
import shutil
import sys

HERE = Path(__file__).resolve().parent
MISTEROSS = HERE.parents[2]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from scripts.quartus_tools import quartus_lease  # noqa: E402
from boards.de25nano.dreamcast import aica_live_trace, audio, gdrom_copy_publish, holly_city, holly_gouraud, holly_reciprocal  # noqa: E402
from boards.de25nano.ip import lpddr4b as LPDDR4B  # noqa: E402

RTL = MISTEROSS / "cores/fes-common/rtl"
PROJECT = "de25nano_dreamcast"
SYSTEM = "fes_de25_dreamcast_system"
AXI = "fes_dreamcast_vram_axi"
LOADER = "fes_dreamcast_loader"
HPS_BOOT = "fes_dreamcast_hps_boot"
# Opt-in wet variant: the HPS boot aperture is the loader's only host and the
# bank B system has no JTAG-to-Avalon master.
LOADER_HOST_KEY = "dreamcast_loader_host"
LOADER_HOST_HPS_ONLY = "hps-boot-only-v1"
PVR_TABLES = "fes_dreamcast_pvr_tables"
GDROM = "fes_dreamcast_gdrom"
AICA_TRACE = "fes_dreamcast_aica_trace"
AICA_RTL = ("fes_aica_boot", "fes_aica_boot_io", "fes_aica_arm_boot", "fes_aica_mixer", "fes_aica_cdda")
AICA_WET_RTL = ("fes_aica_boot_wet", "wet_voice_mixer", "fes_aica_attack_divide",
                "observed_aica_dsp", "aica_dsp_regs", "banked_dsp",
                "mixs_epoch_ram", "aica_wet_pcm")
WAVE = "fes_dreamcast_wave_sdram"
AICA_SERVICE_RTL = ("fes_dreamcast_aica_wave_service", "fes_aica_wave_store_queue",
                    "fes_aica_wave_lookahead", "fes_wave_dc_fifo", "fes_dreamcast_wave_service_bridge", "aica_g2_unit_combine")
AICA_SERVICE_PORTS = {'voice_probe': None, 'voice_demand': None, 'voice_word': '20:2', 'voice_slot': '5:0', 'voice_wanted': '63:0', 'voice_playing': '63:0', 'voice_begin': None, 'voice_save': None, 'voice_pos': '15:0', 'voice_held': None, 'voice_cache_write': None, 'voice_cache_invalidate': None, 'voice_cfg': None, 'voice_cfg_slot': '5:0', 'voice_cfg_low': None, 'voice_cfg_mask': '1:0', 'voice_cfg_data': '15:0', 'dsp_idle_hint': None, 'dsp_active_hint': None, 'dsp_cfg_hint': None, 'dsp_bank_hint': '2:0', 'dsp_addr_hint': '8:0', 'dsp_data_hint': '31:0', 'dsp_base_hint': '19:0', 'dsp_length_hint': '15:0', 'dsp_dec_hint': '15:0', 'wave_owner': '1:0', 'wave_voice_owned': None, 'arm_store_pending': None, 'arm_store_line': '16:0', 'g2_store_pending': None, 'g2_store_line': '16:0', 'frame_start': None, 'frame_terminal': None}
AICA_SERVICE_CONSTRAINTS = "aica-wave-service-cdc.sdc"
GDROM_SNAPSHOT_RTL = "fes_dreamcast_profile_m20k.sv"
HOLLY_RECIPROCAL_POLICY = "de25-exact-stream-uv-reciprocal-v1"
HOLLY_RECIPROCAL_MACRO = "set_global_assignment -name VERILOG_MACRO FES_DE25_HOLLY_STREAM_RECIPROCAL=1"
HOLLY_SAMPLER_RTL = "fes_holly_texture.sv"
HOLLY_RECIPROCAL_ROM = "uv-reciprocal.hex"
HOLLY_GOURAUD_POLICY = "de25-exact-stream-gouraud-reciprocal-v1"
HOLLY_GOURAUD_MACRO = "set_global_assignment -name VERILOG_MACRO FES_DE25_HOLLY_GOURAUD_RECIPROCAL=1"
HOLLY_GOURAUD_ROM = "color-seeds.hex"
MMU_OFF_KEY = "sh4_mmu_translation"
MMU_OFF_POLICY = "direct-addressing-v1"
MMU_OFF_MACRO = "set_global_assignment -name VERILOG_MACRO FES_DC_MMU_OFF=1"
MMU_CAM_POLICY = "de25-explicit-32x2x33-m20k-v1"
MMU_CAM_MACRO = "set_global_assignment -name VERILOG_MACRO FES_DE25_MMU_CAM_M20K=1"
MMU_CAM_RTL = "fes_sh4_mmu.sv"
ICACHE_VALIDITY_KEY = "sh4_icache_validity_storage"
ICACHE_VALIDITY_SHA_KEY = "sh4_icache_validity_rtl_sha256"
ICACHE_VALIDITY_POLICY = "de25-explicit-256x9-epoch-tdp-m20k-v1"
ICACHE_VALIDITY_MACRO = "set_global_assignment -name VERILOG_MACRO FES_DE25_ICACHE_VALIDITY_TDP=1"
ICACHE_VALIDITY_RTL = "fes_sh4_icache.sv"
ICACHE_VALIDITY_RTL_SHA256 = "6193b3deaeb55bc35a1b57512a6229913e0cce20d963231f80e06608b3fed11f"
GDROM_SNAPSHOT_MACRO = "set_global_assignment -name VERILOG_MACRO FES_DE25_GDROM_SNAPSHOT_M20K=1"
GDROM_SNAPSHOT_STORAGE = "de25-grouped-read-18-bank-m20k-v2"
GAPC_MACRO = "set_global_assignment -name VERILOG_MACRO FES_DC_GAPC_DIAGNOSTIC=1"
# The lean GD-ROM endpoint keeps the transport, menu controller, 239-line
# control and three live counters. It has no fitted review and cannot be sealed.
LEAN_TELEMETRY_KEY = "dreamcast_lean_telemetry"
LEAN_TELEMETRY_POLICY = "de25-gdrom-live-counters-v1"
LEAN_TELEMETRY_MACRO = "set_global_assignment -name VERILOG_MACRO FES_DC_LEAN_TELEMETRY=1"
# The SH7091 keeps the user break registers and has no comparator, probe wait
# or break exception. It has no fitted review and cannot be sealed.
NO_USER_BREAK_KEY = "dreamcast_user_break"
NO_USER_BREAK_POLICY = "sh7091-ubc-registers-only-v1"
NO_USER_BREAK_MACRO = "set_global_assignment -name VERILOG_MACRO FES_DC_NO_USER_BREAK=1"
# SCI and SCIF as register stubs: the DE25 image connects neither port. This
# variant has no fitted review and cannot be sealed.
STUB_SERIAL_KEY = "dreamcast_sh7091_serial"
STUB_SERIAL_POLICY = "sci-scif-register-stub-v1"
STUB_SERIAL_MACRO = "set_global_assignment -name VERILOG_MACRO FES_DC_STUB_SERIAL=1"
GAPC_PROFILE = "gapc-owned-related-domains-v1"
GAPC_RTL = ("gapc_roles", "fes_dreamcast_gap_related", "fes_dreamcast_gap_bridge",
            "fes_dreamcast_gap_histogram", "fes_dreamcast_gap_cpu_profile", "fes_dreamcast_gap_cpu_transport")
GAPC_MACHINE = ("trace_ext_cpu_owner", "trace_gapk_offer", "trace_gapk_push",
                "trace_gapk_ack", "trace_gapk_abort", "trace_gapk_cpu_roles", "trace_gapk_irq_sources",
                "trace_gapk_irq_take", "trace_gapk_sleep_exit", "trace_gapk_bus_phase", "trace_gapk_w1c")
GAPC_MAILBOX = ("diag_trace_value", "diag_holly_tick", "diag_select_trace", "diag_selected_index", "diag_trace_index")
SDRAM_RTL = ("fes_sdram.v", "fes_sdram_de25.v")
SDRAM_PHY = {
    "phy_initialized": ("input", ""), "req_valid": ("output", ""), "req_write": ("output", ""),
    "req_addr": ("output", "[22:0]"), "req_wdata": ("output", "[127:0]"), "req_be": ("output", "[15:0]"),
    "req_ready": ("input", ""), "rd_valid": ("input", ""), "wr_ack": ("input", ""),
    "phy_busy": ("input", ""), "rd_data": ("input", "[127:0]"),
}
SDRAM_PINS = {
    "DRAM_CLK": ("output", ""), "DRAM_CKE": ("output", ""), "DRAM_ADDR": ("output", "[12:0]"),
    "DRAM_BA": ("output", "[1:0]"), "DRAM_CS_n": ("output", "[1:0]"), "DRAM_RAS_n": ("output", ""),
    "DRAM_CAS_n": ("output", ""), "DRAM_WE_n": ("output", ""), "DRAM_DQ": ("inout", "[15:0]"),
    "DRAM_UDQM": ("output", ""), "DRAM_LDQM": ("output", ""),
}
MENU_CONTROLLER = "fes_dreamcast_menu_controller"
SCANOUT = "fes_dreamcast_scanout"
VIDEO_READ = "fes_dreamcast_video_read"
LIVE_VIDEO = {
    "video_pixel_clk": ("input", ""), "video_vs": ("input", ""),
    "video_stream_ready": ("input", ""),
    "guest_video_select": ("output", ""), "guest_video_de": ("output", ""),
    "guest_video_rgb": ("output", "[23:0]"),
}
GDROM_RTC = 2427285600
CORE = "fes_sh4_bram_system"
PREFIX = "emif_lpddr4b_"
# The board's FPGA-only LPDDR4: a system that ../ip/lpddr4b.tcl makes, and our
# reader of its calibration status.
MEMORY = "dreamcast_emif_b"
MEMORY_HZ = 100_000_000
# What the JTAG loader host adds to that system.
LOADER_SCRIPT = "loader-jtag.tcl"
LOADER_IP = f"ip/{MEMORY}/{MEMORY}_loader_jtag.ip"
CALIBRATION = "fes_mister_lpddr_calibration"
CALIBRATION_STATUS = "27'h5000400"
_AXI = {"addr": "[29:0]", "burst": "[1:0]", "id": "[6:0]", "len": "[7:0]", "lock": "", "qos": "[3:0]",
        "size": "[2:0]", "valid": "", "user": "[13:0]", "prot": "[2:0]"}
MEMORY_PORTS = {
    "fabric100_clk": ("input", ""), "control50_clk": ("input", ""), "reset_reset_n": ("input", ""),
    **{PREFIX + name: spec for name, spec in {
        "ref_clk_clk": ("input", ""),
        **{f"s0_axi4_{channel}{name}": ("input", width) for channel in ("aw", "ar") for name, width in _AXI.items()},
        "s0_axi4_awready": ("output", ""), "s0_axi4_arready": ("output", ""),
        "s0_axi4_wdata": ("input", "[255:0]"), "s0_axi4_wstrb": ("input", "[31:0]"),
        "s0_axi4_wlast": ("input", ""), "s0_axi4_wvalid": ("input", ""), "s0_axi4_wready": ("output", ""),
        "s0_axi4_bready": ("input", ""), "s0_axi4_bid": ("output", "[6:0]"), "s0_axi4_bresp": ("output", "[1:0]"),
        "s0_axi4_bvalid": ("output", ""),
        "s0_axi4_rready": ("input", ""), "s0_axi4_rdata": ("output", "[255:0]"), "s0_axi4_rid": ("output", "[6:0]"),
        "s0_axi4_rlast": ("output", ""), "s0_axi4_rresp": ("output", "[1:0]"), "s0_axi4_rvalid": ("output", ""),
        "s0_axi4_ctrl_ready_reset_n": ("output", ""), "s0_axi4lite_reset_n_reset_n": ("input", ""),
        **{f"s0_axi4lite_{channel}{name}": spec for channel in ("aw", "ar") for name, spec in (
            ("addr", ("input", "[26:0]")), ("prot", ("input", "[2:0]")),
            ("valid", ("input", "")), ("ready", ("output", "")))},
        "s0_axi4lite_wdata": ("input", "[31:0]"), "s0_axi4lite_wstrb": ("input", "[3:0]"),
        "s0_axi4lite_wvalid": ("input", ""), "s0_axi4lite_wready": ("output", ""),
        "s0_axi4lite_bready": ("input", ""), "s0_axi4lite_bresp": ("output", "[1:0]"),
        "s0_axi4lite_bvalid": ("output", ""),
        "s0_axi4lite_rready": ("input", ""), "s0_axi4lite_rdata": ("output", "[31:0]"),
        "s0_axi4lite_rresp": ("output", "[1:0]"), "s0_axi4lite_rvalid": ("output", ""),
        "mem_mem_cs": ("output", ""), "mem_mem_ca": ("output", "[5:0]"), "mem_mem_cke": ("output", ""),
        "mem_mem_dq": ("inout", "[31:0]"), "mem_mem_dqs_t": ("inout", "[3:0]"),
        "mem_mem_dqs_c": ("inout", "[3:0]"), "mem_mem_dmi": ("inout", "[3:0]"),
        "mem_ck_mem_ck_t": ("output", ""), "mem_ck_mem_ck_c": ("output", ""),
        "mem_reset_n_mem_reset_n": ("output", ""), "oct_oct_rzqin": ("input", "")}.items()}}
OVERRIDE = {"ext_mem_valid", "ext_mem_ready", "ext_mem_line_done", "ext_mem_rvalid", "ext_mem_rdata",
            "ext_mem_read_line", "ext_mem_read_aligned", "ext_mem_held", "ext_mem_held_addr", "ext_mem_r_last", "ext_mem_pair", "ext_mem_first", "ext_mem_partner",
            "ext_mem_full", "ext_mem_payload",
            "ext_mem_bundle", "ext_mem_victim", "ext_mem_preview", "ext_mem_narrow", "ext_mem_map",
            "pvr_mem_ready", "pvr_mem_rdata", "pvr_mem_valid", "pvr_mem_write",
            "pvr_mem_address", "pvr_mem_mask", "pvr_mem_wdata", "pvr_mem_pio", "pvr_mem_last"}


def load(path, name):
    spec = spec_from_file_location(name, path)
    module = module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def ports(path, end=");"):
    text = path.read_text() if isinstance(path, Path) else path
    header = text.split(end, 1)[0]
    declarations = {}
    for match in re.finditer(r"^\s*(input|output|inout)\s+(?:logic|wire)?\s*(\[[^\]]+\])?\s*([^;/\n]+)", header, re.M):
        direction, width, names = match.groups()
        for name in names.strip().rstrip(",").split(","):
            name = name.strip()
            if name in {"g2_retire_pending=1'b0", "g2_retired=1'b0"}:
                name = name.partition("=")[0]
            if not re.fullmatch(r"\w+", name) or name in declarations:
                raise ValueError(f"Unexpected port declaration {name!r}")
            declarations[name] = direction, width or ""
    if not declarations:
        raise ValueError("Missing module ports")
    return declarations


def declare(name, direction, width):
    return " ".join(part for part in (direction, "wire", width, name) if part)


def header(name, signals):
    return f"module {name}(\n" + ",\n".join(
        f"    {declare(port, *spec)}" for port, spec in signals.items()) + "\n);\n"


def wire(name, spec):
    return "    wire " + (spec[1] + " " if spec[1] else "") + name + ";\n"


def instance(module, name, connections, parameters="", *, before=None):
    """Emit named connections, grouping related burst sidebands with their channel."""
    groups = dict(before or {})
    if module in (AXI, SYSTEM):
        if connections.pop("axi_arlen") != "axi_arlen":
            raise ValueError("unexpected AXI read length connection")
        groups["axi_araddr"] = ".axi_arlen, "
    if not groups.keys() <= connections.keys():
        raise ValueError("missing port for burst sideband")
    return f"    {module}{parameters} {name} (\n" + ",\n".join(
        f"        {groups.get(port, '')}.{port}({signal})"
        for port, signal in connections.items()) + "\n    );\n"


def rtl_source(name):
    """Use the same canonical source for staging and the managed input record."""
    group = "holly" if name.startswith("fes_holly") or name == "narrow_vote_pipe.sv" else "sh4"
    return RTL / group / name


def local_wram_bus(exposed_axi):
    """Keep the original single-ID AXI port and the guest response order."""
    # Address and payload handshakes remain independent. AR length, AR
    # address and R control pass through to the existing scanout mux.
    write = ("awaddr", "awlen", "awvalid", "awready", "wdata", "wstrb", "wvalid",
             "wready", "wlast", "bresp", "bvalid", "bready")
    adapter = {"axi_" + k: "wram_" + k for k in (*write, "arvalid", "arready")}
    text = "".join(wire(name, exposed_axi[port]) for port, name in adapter.items())
    text += """
    wire adapter_idle, adapter_fault;
    wire [1:0] wram_clean_error;
    assign idle = adapter_idle && !wram_cleaning;
    assign vram_fault = adapter_fault || (|wram_clean_error);
"""
    text += instance("fes_dreamcast_wram_local", "wram_local", {
        "clk": "clk", "reset": "reset || memory_reset", "memory_ready": "memory_ready",
        "allocate": "running && !vram_fault", "clean_error": "wram_clean_error", "cleaning": "wram_cleaning",
        "wram_prefix": "wram_prefix", "wram_pixels": "wram_pixels", "wram_source": "wram_source",
        "wram_overlay": "wram_overlay", "wram_line": "wram_line",
        "wram_row_ready": "wram_row_ready",
        **{"s_" + port[4:]: name for port, name in adapter.items()},
        "s_araddr": "axi_araddr", "s_rready": "axi_rready",
        **{"p_" + k: "axi_" + k for k in (*write, "arvalid", "arready", "rvalid", "rlast", "rdata")},
    })
    return text, adapter


def prepare_system(directory, rtc_power_on_seconds=0, *, board_loader=False, board_gdrom=False,
                   menu_controller=False, hps_boot=False, native_aica=False, aica_sdram=False, aica_audio=False, aica_wet_dsp=False, aica_wave_service=False, gapc_diagnostic=False,
                   jtag_loader=True, marvel_trace=False, write_gather=False, local_wram=False):
    if local_wram and not (board_loader and hps_boot and not jtag_loader):
        raise ValueError("Local WRAM requires the HPS-only boot loader")
    if gapc_diagnostic and not (board_loader and board_gdrom):
        raise ValueError("GAPC requires the board GD-ROM mailbox")
    if not jtag_loader and not hps_boot:
        raise ValueError("Only the HPS boot aperture can replace the JTAG loader")
    if hps_boot and not (board_loader and board_gdrom):
        raise ValueError("The HPS boot aperture needs the board loader and GD-ROM window")
    if native_aica and not board_gdrom:
        raise ValueError("The fabric AICA diagnostic needs the board GD-ROM endpoint")
    if aica_sdram and not native_aica:
        raise ValueError("The board SDRAM route needs fabric AICA")
    if aica_wave_service and not aica_wet_dsp:
        raise ValueError("AICA wave service requires experimental wet DSP")
    if aica_wet_dsp and not aica_audio:
        raise ValueError("Wet DSP requires live AICA audio")
    if aica_audio and not aica_sdram:
        raise ValueError("Live AICA audio requires board SDRAM")
    core = ports(RTL / "sh4" / (CORE + ".sv"))
    gapc_machine = {name: core.pop(name, None) for name in GAPC_MACHINE}
    adapter = ports(HERE / (AXI + ".sv"))
    isp_pack_ports = ("pvr_mem_pack_next", "pvr_mem_pack_prefetch", "pvr_mem_pack_data", "pvr_mem_pack_mask")
    for port in isp_pack_ports:
        direction = "input" if port in ("pvr_mem_pack_next", "pvr_mem_pack_prefetch") else "output"
        peer = "output" if direction == "input" else "input"
        width = {"pvr_mem_pack_next": "[1:0]", "pvr_mem_pack_prefetch": "[1:0]",
                 "pvr_mem_pack_data": "[127:0]",
                 "pvr_mem_pack_mask": "[15:0]"}[port]
        if core[port] != (direction, width) or adapter[port] != (peer, width):
            raise ValueError("inconsistent ISP pack port: " + port)
    scene_ports = ("pvr_bin_select", "pvr_texture_select", "pvr_bin_pending", "pvr_bin_done",
                   "pvr_bin_unretired", "pvr_row_inflight", "pvr_row_retire",
                   "pvr_region_offer", "pvr_texture_offer", "pvr_region_line_tag",
                   "pvr_hint_valid", "pvr_hint_taken", "pvr_hint_address")
    for port in scene_ports:
        direction, width = core.pop(port)
        expected = {"pvr_hint_address": "[28:0]", "pvr_region_line_tag": "[22:4]"}.get(port, "")
        peer = "input" if direction == "output" else "output"
        if width != expected or adapter[port.removeprefix("pvr_")] != (peer, width):
            raise ValueError("inconsistent scene port: " + port)
    exposed_axi = {}
    for name in adapter:
        if name == "axi_araddr":
            exposed_axi["axi_arlen"] = adapter["axi_arlen"]
        if name.startswith("axi_"):
            exposed_axi[name] = adapter[name]
    loader = ports(HERE / (LOADER + ".sv")) if board_loader else {}
    host = {name: spec for name, spec in loader.items() if name.startswith("host_")}
    # Without the JTAG master the loader bus stays inside this wrapper.
    host_ports = host if jtag_loader else {}
    extras = {"memory_ready": ("input", ""), "vram_fault": ("output", ""), **exposed_axi}
    if board_loader:
        extras["memory_reset"] = ("input", "")
    if aica_sdram:
        extras.update(sdram_clk=("input", ""), sdram_reset=("input", ""))
        extras.update({"sdram_" + name: spec for name, spec in SDRAM_PHY.items()})
    if aica_audio:
        extras.update(audio.PCM)
    gdrom = ports(HERE / (GDROM + ".sv")) if board_gdrom else {}
    media = {"gdrom_" + name.removeprefix("host_"): spec
             for name, spec in gdrom.items() if name.startswith("host_")}
    exposed_core = {name: spec for name, spec in core.items() if name not in (
        "trace_c2dma", "trace_render", "trace_ta", "trace_fb_register", "trace_video_events", "framebuffer_write",
        "framebuffer_read", "framebuffer_read_beat", "framebuffer_row_beat", "framebuffer_last_lane", "texture_line", "pvr_region_line_available", "pvr_region_snoop", "pvr_region_snoop_line",
        "ext_mem_read_line", "ext_mem_read_aligned", "ext_mem_held", "ext_mem_held_addr", "ext_mem_r_last", "ext_mem_pair", "ext_mem_first", "ext_mem_partner",
        "ext_mem_full", "ext_mem_payload", "ext_mem_line_done",
        "ext_mem_bundle", "ext_mem_victim", "ext_mem_preview", "ext_mem_narrow", "ext_mem_map", "gd_task_ready", *isp_pack_ports)}
    if board_gdrom:
        extras["scanout_latch"] = ("input", "")
        extras["scanout_239_enable"] = ("output", "")
    exposed_core.pop("g2_retire_pending")
    exposed_core.pop("g2_retired")
    text = header(SYSTEM, {**exposed_core, **extras, **host_ports, **media})
    if marvel_trace:
        text += "    wire [3:0] mvc_bus;\n    wire [1:0] trace_vram_read;\n"
    text += wire("trace_c2dma" if board_gdrom else "unused_trace_c2dma", core["trace_c2dma"])
    text += wire("trace_render" if board_gdrom else "unused_trace_render", core["trace_render"])
    text += wire("trace_ta" if board_gdrom else "unused_trace_ta", core["trace_ta"])
    text += wire("trace_fb_register" if board_gdrom else "unused_trace_fb_register", core["trace_fb_register"])
    text += wire("trace_video_events" if board_gdrom else "unused_trace_video_events", core["trace_video_events"])
    for name in ("framebuffer_write", "framebuffer_read", "framebuffer_read_beat", "framebuffer_row_beat",
                 "framebuffer_last_lane", "texture_line", "pvr_region_snoop", "pvr_region_snoop_line"):
        text += wire(name, core[name])
    for name in sorted(OVERRIDE):
        text += wire("core_" + name, core[name])
    text += """    wire pvr_bin_select, pvr_texture_select, pvr_bin_pending, pvr_bin_done, pvr_bin_unretired;
    wire pvr_row_inflight, pvr_row_retire, pvr_region_offer, pvr_texture_offer;
    wire [22:4] pvr_region_line_tag;
    wire pvr_hint_valid, pvr_hint_taken;
    wire [28:0] pvr_hint_address;
"""
    for name in isp_pack_ports:
        if core[name][1] != adapter[name][1]:
            raise ValueError("inconsistent ISP payload: " + name)
        text += wire(name, core[name])
    text += """
    wire select_vram = core_pvr_mem_address[28:24] == 5'h04 ||
                       core_pvr_mem_address[28:24] == 5'h05;
    // Other external addresses (including the GD drive) retain their device bus.
    wire select_ram = core_ext_mem_map[0];
    wire select_rom = core_ext_mem_map[1];
    wire select_flash = core_ext_mem_map[2];
    wire select_system = select_ram || select_rom || select_flash;
    // The SH-4 handles operand RAM internally while it is enabled. Requests
    // in its window that reach this bus complete with zero or discard writes.
    wire select_disabled_ocr = ext_mem_addr[31:26] == 6'b011111;
"""
    if marvel_trace:
        text += """\
    // The TA polygon FIFO and its mirror are write-only (Sega table 2-3).
    // For ordinary reads use Flycast's zero result. This is a compatibility
    // policy. No read is sent to the FIFO and store queue traffic is unchanged.
    wire polygon_read = (ext_mem_addr[28:26] == 3'b100) &&
                        (ext_mem_addr[24:23] == 2'b00) && !(|ext_mem_wstrb);
    // No device answers reads in this P0 mirror of Area 7. As in Flycast,
    // return zero. Keep the operand RAM window and P4 registers distinct.
    wire area7_read = ext_mem_addr[31:26] == 6'b001111 && !(|ext_mem_wstrb);
    wire local_zero = select_disabled_ocr || polygon_read || area7_read;
    reg local_zero_rvalid;
    always @(posedge clk)
        local_zero_rvalid <= !reset && core_ext_mem_valid &&
                               local_zero && !(|ext_mem_wstrb);
    wire external_ready = local_zero || ext_mem_ready;
    wire external_rvalid = local_zero_rvalid || ext_mem_rvalid;
    wire [31:0] external_rdata = local_zero_rvalid ? 32'b0 : ext_mem_rdata;
"""
    else:
        text += """\
    reg disabled_ocr_rvalid;
    always @(posedge clk)
        disabled_ocr_rvalid <= !reset && core_ext_mem_valid &&
                               select_disabled_ocr && !(|ext_mem_wstrb);
    wire external_ready = select_disabled_ocr || ext_mem_ready;
    wire external_rvalid = disabled_ocr_rvalid || ext_mem_rvalid;
    wire [31:0] external_rdata = disabled_ocr_rvalid ? 32'b0 : ext_mem_rdata;
"""
    local_access = "local_zero" if marvel_trace else "select_disabled_ocr"
    text += f"""\
    wire system_ready, system_rvalid, system_r_last;
    assign core_ext_mem_r_last = !system_rvalid || system_r_last;
    wire [31:0] system_rdata;
    assign ext_mem_valid = core_ext_mem_valid && !select_system && !{local_access};
    assign core_ext_mem_ready = select_system ? system_ready : external_ready;
    assign core_ext_mem_rvalid = system_rvalid || external_rvalid;
    assign core_ext_mem_rdata = system_rvalid ? system_rdata : external_rdata;
    wire vram_ready;
    wire [31:0] vram_rdata;
"""
    if board_loader:
        text += """
    wire select_pvr_table, pvr_table_ready;
    wire [31:0] pvr_table_rdata;
    assign pvr_mem_valid = core_pvr_mem_valid && !select_vram && !select_pvr_table;
    assign core_pvr_mem_ready = select_vram ? vram_ready : select_pvr_table ? pvr_table_ready : pvr_mem_ready;
    assign core_pvr_mem_rdata = select_vram ? vram_rdata : select_pvr_table ? pvr_table_rdata : pvr_mem_rdata;
"""
        text += instance(PVR_TABLES, "pvr_tables", {
            "clk": "clk", "reset": "reset || memory_reset",
            "valid": "core_pvr_mem_valid", "write": "core_pvr_mem_write",
            "address": "core_pvr_mem_address[28:2]", "mask": "core_pvr_mem_mask", "wdata": "core_pvr_mem_wdata",
            "selected": "select_pvr_table", "ready": "pvr_table_ready", "rdata": "pvr_table_rdata",
        })
    else:
        text += """
    assign pvr_mem_valid = core_pvr_mem_valid && !select_vram;
    assign core_pvr_mem_ready = select_vram ? vram_ready : pvr_mem_ready;
    assign core_pvr_mem_rdata = select_vram ? vram_rdata : pvr_mem_rdata;
"""
    wave_ports = {name: "'0" for name in adapter if name.startswith("wave_") and adapter[name][0] == "input"}
    for name in ("wave_ready", "wave_rdata"):
        wave_ports[name] = name if native_aica and not aica_sdram else "unused_" + name
        text += wire(wave_ports[name], adapter[name])
    if native_aica and not aica_sdram:
        for name, spec in adapter.items():
            if name in wave_ports and spec[0] == "input":
                text += wire(name, spec)
                wave_ports[name] = name
    aica_ports = wave_ports
    if aica_sdram:
        aica_ports = {name: name for name in wave_ports}
        for name in aica_ports:
            text += wire(name, adapter[name])
    if board_gdrom:
        text = text.replace(f"""    assign ext_mem_valid = core_ext_mem_valid && !select_system && !{local_access};
    assign core_ext_mem_ready = select_system ? system_ready : external_ready;
    assign core_ext_mem_rvalid = system_rvalid || external_rvalid;
    assign core_ext_mem_rdata = system_rvalid ? system_rdata : external_rdata;
""", f"""\
    wire select_gdrom = core_ext_mem_map[3];
    wire gd_pio_ready, gd_pio_rvalid, gd_input_valid, gd_input_ready, gd_g2_ready;
    wire [1:0] gd_irq;
    wire [31:0] gd_pio_rdata, gd_input_data, gd_g2_rdata;
    assign ext_mem_valid = core_ext_mem_valid && !select_system && !select_gdrom && !{local_access};
    assign core_ext_mem_ready = select_system ? system_ready : select_gdrom ? gd_pio_ready : external_ready;
    assign core_ext_mem_rvalid = system_rvalid || gd_pio_rvalid || external_rvalid;
    assign core_ext_mem_rdata = system_rvalid ? system_rdata : gd_pio_rvalid ? gd_pio_rdata : external_rdata;
""")
    for name in ("pvr_mem_address", "pvr_mem_mask", "pvr_mem_wdata", "pvr_mem_write",
                 "pvr_mem_pio", "pvr_mem_last"):
        text += f"    assign {name} = core_{name};\n"
    parameters = ".EXTERNAL_MEMORY(1), .INTERNAL_HOLLY(1), .DOUBLE_CPU_CLOCK(1), .STREAM_WRAM_REFILL(1)"
    parameters += ", .COMBINE_ISP_WRITES(1)"
    if board_loader:
        parameters += ", .ONE_HOT_STAGE(1)"
    if rtc_power_on_seconds:
        parameters += f", .AICA_RTC_POWER_ON_SECONDS(32'd{rtc_power_on_seconds})"
    machine_ports = {name: "core_" + name if name in OVERRIDE else name for name in core}
    machine_ports["gd_task_ready"] = "gd_pio_ready" if board_gdrom else "core_ext_mem_ready"
    if gapc_diagnostic:
        if any(spec is None for spec in gapc_machine.values()) or not set(GAPC_MAILBOX) <= gdrom.keys():
            raise ValueError("missing GAPC owned-domain ports")
        machine_ports.update({name: name for name in GAPC_MACHINE})
        text += "".join(wire(name, spec) for name, spec in gapc_machine.items())
        text += "".join(wire(name, gdrom[name]) for name in GAPC_MAILBOX)
        text += """
    wire [2:0] trace_wram_phase;
    wire [6:0] trace_wram_events;
    wire unused_trace_wram_write;
    wire unused_trace_wram_event_bits = &{1'b0,trace_wram_events[5:0]};
"""

    if not aica_wave_service:
        machine_ports.pop("g2_retire_pending")
        machine_ports.pop("g2_retired")
    machine_ports["pvr_region_line_available"] = "memory_ready && !vram_fault"
    if not board_gdrom:
        machine_ports["trace_render"] = "unused_trace_render"
        machine_ports["trace_ta"] = "unused_trace_ta"
        machine_ports["trace_fb_register"] = "unused_trace_fb_register"
        machine_ports["trace_c2dma"] = "unused_trace_c2dma"
        machine_ports["trace_video_events"] = "unused_trace_video_events"
    loader_ports = {name: "'0" for name in adapter if name.startswith("loader_") and adapter[name][0] == "input"}
    if board_loader:
        loader_memory = {"memory_valid": "loader_valid", "memory_write": "loader_write",
                         "memory_word": "loader_word", "memory_mask": "loader_mask",
                         "memory_wdata": "loader_wdata", "memory_done": "loader_ready",
                         "memory_started": "loader_started", "memory_idle": "idle"}
        loader_ports = {name: name for name in loader_memory.values()}
        for name in loader_ports:
            text += wire(name, adapter[name])
        text += "    wire running;\n"
        boot_host = {name: name for name in host}
        if hps_boot:
            boot_host = {name: "boot_" + name for name in host}
            for name, spec in host.items():
                text += wire(boot_host[name], spec)
            text += """
    wire hps_boot_selected, hps_boot_owner, hps_boot_read, hps_boot_write;
    wire hps_boot_rvalid, hps_boot_wvalid, media_rvalid, media_wvalid;
    wire [31:0] hps_boot_addr, hps_boot_data, hps_boot_result, media_result;
"""
            if jtag_loader:
                text += """    assign boot_host_address = hps_boot_owner ? hps_boot_addr : host_address;
    assign boot_host_writedata = hps_boot_owner ? hps_boot_data : host_writedata;
    assign boot_host_byteenable = hps_boot_owner ? 4'hf : host_byteenable;
    assign boot_host_read = hps_boot_owner ? hps_boot_read : host_read;
    assign boot_host_write = hps_boot_owner ? hps_boot_write : host_write;
    assign host_waitrequest = hps_boot_owner || boot_host_waitrequest;
    assign host_readdatavalid = !hps_boot_owner && boot_host_readdatavalid;
    assign host_readdata = boot_host_readdata;
"""
            else:
                # The stager requests the loader only after its claim, and
                # the loader ignores the address and data of an idle bus.
                text += """    wire unused_hps_boot_owner = hps_boot_owner;
    assign boot_host_address = hps_boot_addr;
    assign boot_host_writedata = hps_boot_data;
    assign boot_host_byteenable = 4'hf;
    assign boot_host_read = hps_boot_read;
"""
                if local_wram:
                    # A stop may land during a background write. Hold a
                    # following command until B, including a failed B.
                    text += """    wire wram_cleaning;
    wire wait_wram = !running && wram_cleaning && hps_boot_write && hps_boot_addr == 8;
    assign boot_host_write = hps_boot_write && !wait_wram;
"""
                else:
                    text += "    assign boot_host_write = hps_boot_write;\n"
            text += """    assign gdrom_readdatavalid = hps_boot_rvalid || media_rvalid;
    assign gdrom_writeresponsevalid = hps_boot_wvalid || media_wvalid;
    assign gdrom_readdata = hps_boot_rvalid ? hps_boot_result : media_result;
"""
            text += instance(HPS_BOOT, "hps_boot", {
                "clk": "clk", "reset": "reset", "address": "gdrom_address",
                "read": "gdrom_read", "write": "gdrom_write", "mask": "gdrom_byteenable",
                "wdata": "gdrom_writedata", "selected": "hps_boot_selected", "owner": "hps_boot_owner",
                "rvalid": "hps_boot_rvalid", "wvalid": "hps_boot_wvalid", "rdata": "hps_boot_result",
                "loader_address": "hps_boot_addr", "loader_wdata": "hps_boot_data",
                "loader_read": "hps_boot_read", "loader_write": "hps_boot_write",
                "loader_wait": "boot_host_waitrequest || wait_wram" if local_wram else "boot_host_waitrequest",
                "loader_valid": "boot_host_readdatavalid",
                "loader_rdata": "boot_host_readdata",
                "loader_busy": "host_read || host_write || running" if jtag_loader else "running",
            })
        machine_ports["reset"] = "reset || memory_reset || !memory_ready || !running"
        loader_ready, loader_data = "memory_ready", "vram_rdata"
        if aica_sdram:
            # The loader's wave-clear token shares a logical namespace with
            # the old adapter, not its physical Bank B backing. Keep the
            # selected target through completion, after Avalon drops valid.
            if aica_wave_service:
                text += """
    wire loader_sdram = loader_word[24:21] == 4'b0110;
    wire sdram_initialized, sdram_idle, sdram_started, sdram_done;
    wire [31:0] sdram_rdata;
    wire select_sdram_loader = loader_valid && loader_sdram;
    wire aica_service_muted, unused_wave_service_ack, local_voice_ready;
    wire aica_direct_ready, group_route, group_ready, external_wave_invalidate;
    wire g2_retire_pending,g2_retired;
    wire [31:0] local_voice_data;
    wire sdram_loader_owner = sdram_done;
    wire boot_memory_ready = memory_ready && sdram_initialized;
"""
                for name, width in AICA_SERVICE_PORTS.items():
                    text += wire(name, ("output", f"[{width}]" if width else ""))
                text += instance(AICA_SERVICE_RTL[0], "wave_service", {
                    "clk": "clk", "bridge_reset": "reset", "sdram_clk": "sdram_clk", "sdram_reset": "sdram_reset",
                    "audio_reset": machine_ports["reset"], "audio_muted": "aica_service_muted",
                    "powered_reset_ack": "unused_wave_service_ack",
                    "combine_enable": "1'b1", "g2_valid": "g2_valid", "g2_pio": "g2_pio",
                    "g2_write": "g2_write", "g2_last": "g2_last",
                    "g2_abort": "(" + machine_ports["reset"] + ") || (|g2_timeout)",
                    "g2_retire_pending": "g2_retire_pending", "g2_retired": "g2_retired",
                    "g2_address": "g2_address", "g2_mask": "g2_mask", "g2_wdata": "g2_wdata",
                    "group_route": "group_route", "group_ready": "group_ready",
                    "external_wave_invalidate": "external_wave_invalidate",
                    "look_enable": "1'b1", "store_enable": "1'b1",
                    "valid": "wave_valid", "write": "wave_write", "word_address": "wave_word",
                    "mask": "wave_mask", "wdata": "wave_wdata", "done": "wave_ready", "rdata": "wave_rdata",
                    "loader_valid": "select_sdram_loader", "loader_write": "loader_write",
                    "loader_word": "loader_word[20:2]", "loader_mask": "loader_mask", "loader_data": "loader_wdata",
                    "loader_started": "sdram_started", "loader_done": "sdram_done", "loader_rdata": "sdram_rdata",
                    "idle": "sdram_idle", "initialized": "sdram_initialized",
                    "local_voice_ready": "local_voice_ready", "local_voice_data": "local_voice_data",
                    **{name: name for name in AICA_SERVICE_PORTS if name not in ("frame_start", "frame_terminal")},
                    **{name: "sdram_" + name for name in SDRAM_PHY},
                })
            else:
                text += """
    wire loader_sdram = loader_word[24:21] == 4'b0110;
    wire sdram_initialized, sdram_idle, sdram_started, sdram_done;
    wire [31:0] sdram_rdata;
    wire select_sdram_loader = loader_valid && loader_sdram;
    reg sdram_loader_owner;
    always @(posedge clk)
        if (reset) sdram_loader_owner <= 0;
        else if (sdram_started) sdram_loader_owner <= select_sdram_loader;
    assign wave_ready = sdram_done && !sdram_loader_owner;
    assign wave_rdata = sdram_rdata;
    wire boot_memory_ready = memory_ready && sdram_initialized;
"""
                text += instance(WAVE, "wave_memory", {
                    "clk": "clk", "reset": "reset", "sdram_clk": "sdram_clk", "sdram_reset": "sdram_reset",
                    "valid": "select_sdram_loader || wave_valid",
                    "write": "select_sdram_loader ? loader_write : wave_write",
                    "word_address": "select_sdram_loader ? loader_word[20:2] : wave_word",
                    "mask": "select_sdram_loader ? loader_mask : wave_mask",
                    "wdata": "select_sdram_loader ? loader_wdata : wave_wdata",
                    "started": "sdram_started", "done": "sdram_done", "idle": "sdram_idle",
                    "initialized": "sdram_initialized", "rdata": "sdram_rdata",
                    **{name: "sdram_" + name for name in SDRAM_PHY},
                })
            loader_ports["loader_valid"] = "loader_valid && !loader_sdram"
            loader_memory.update(
                memory_started="loader_started || (sdram_started && select_sdram_loader)",
                memory_done="loader_ready || (sdram_done && sdram_loader_owner)",
                memory_idle="idle && sdram_idle",
            )
            # The loader registers SDRAM readiness into running and drops it
            # if either memory stops. Do not send the raw wave PHY status to
            # the entire console's reset tree.
            loader_ready = "boot_memory_ready"
            loader_data = "sdram_loader_owner && sdram_done ? sdram_rdata : vram_rdata"
        text += instance(LOADER, "boot_loader", {
            "clk": "clk", "reset": "reset", "memory_reset": "memory_reset",
            "memory_ready": loader_ready, "memory_fault": "vram_fault",
            "fb_control": "pvr_fb_read_control", "fb_size": "pvr_fb_read_size",
            "fb_address": "pvr_fb_read_address", "fb_field": "pvr_field_number",
            "running": "running", "memory_rdata": loader_data, **loader_memory,
            **boot_host,
        }, " #(.CLEAR_WAVE(1))" if native_aica else "")
    else:
        for name in ("loader_started", "loader_ready", "idle"):
            loader_ports[name] = "unused_" + name
            text += wire(loader_ports[name], adapter[name])
    if board_gdrom:
        if not board_loader:
            raise ValueError("The board GD-ROM endpoint needs the firmware loader")
        machine_ports.update(gd_dmarq="gd_input_valid", gd_rx_valid="gd_input_valid",
                             gd_rx_data="gd_input_data", gd_rx_ready="gd_input_ready",
                             g2_ready="gd_g2_ready", g2_rdata="gd_g2_rdata",
                             g2_hardware_trigger="{g2_hardware_trigger[3:1], 1'b1}",
                             holly_external_level="holly_external_level | {2'b0, gd_irq}")
        # The HPS AICA storage has no full FIFO. The G2 bridge still waits
        # for each real mailbox acknowledgment before retiring a word.
        text += "    wire unused_external_aica_trigger = g2_hardware_trigger[0];\n"
        text += "    assign gd_rx_ready = gd_input_ready;\n"
        text += "    wire unused_external_devices = &{1'b0, gd_dmarq, gd_rx_valid, gd_rx_data, g2_ready, g2_rdata};\n"
        controller = {}
        for port in ("maple_tx_ready", "maple_rx_valid", "maple_rx_last", "maple_rx_data"):
            signal = "guest_" + port if menu_controller else "unused_" + port
            text += wire(signal, gdrom[port])
            controller[port] = signal
            if menu_controller:
                machine_ports[port] = signal
        for port in ("maple_tx_valid", "maple_tx_last", "maple_cancel", "maple_port", "maple_tx_operation", "maple_tx_data", "maple_rx_ready"):
            controller[port] = port if menu_controller else "'0"
        if menu_controller:
            text += """
    wire unused_external_controller = &{1'b0, maple_tx_ready, maple_rx_valid, maple_rx_last, maple_rx_data};
"""
        gd_g2 = {name: name for name in ("g2_valid", "g2_pio", "g2_write", "g2_address", "g2_mask", "g2_wdata")}
        aica_trace = dict.fromkeys(("aica_native", "aica_running", "aica_fault", "aica_release",
                                    "aica_pc", "aica_mailbox", "aica_fault_op"), "'0")
        gd_g2_ready, gd_g2_rdata = "gd_g2_ready", "gd_g2_rdata"
        sample = "cdda_sample" if aica_audio else "unused_cdda_sample"
        text += f"    wire [31:0] {sample};\n"
        if native_aica:
            text += """
    wire aica_selected, aica_ready, aica_main_irq, aica_reset, aica_fault;
    wire [31:0] aica_rdata, aica_pc, aica_mailbox, aica_fault_op;
    wire mailbox_g2_ready;
    wire [31:0] mailbox_g2_rdata;
"""
            if aica_wave_service:
                text += "    assign aica_ready=group_route ? group_ready : aica_direct_ready;\n"
            if not aica_audio:
                text += """    wire unused_aica_pcm_valid, unused_aica_pcm_overrun, unused_cdda_tick;
    wire [15:0] unused_aica_pcm_left, unused_aica_pcm_right;
"""
            text += """\
    wire aica_release = aica_selected && aica_ready && g2_valid && g2_pio && g2_write &&
                        (&g2_mask) && g2_address == 29'h00702c00 && g2_wdata == 32'h00000300;
    assign gd_g2_ready = aica_selected ? aica_ready : mailbox_g2_ready;
    assign gd_g2_rdata = aica_selected ? aica_rdata : mailbox_g2_rdata;
"""
            pcm = {name: name if aica_audio else "unused_aica_" + name
                   for name in audio.PCM if name != "pcm_reset"}
            reset_aica = "aica_service_muted" if aica_wave_service else machine_ports["reset"]
            wet_service_connections = {}
            if aica_wet_dsp:
                wet_service_connections = {
                    **{name: name if aica_wave_service else "" for name in AICA_SERVICE_PORTS},
                    "local_voice_ready": "local_voice_ready" if aica_wave_service else "1'b0",
                    "local_voice_data": "local_voice_data" if aica_wave_service else "32'b0",
                    "g2_dma_allow": "1'b1",  # No unbounded experimental admission gate in generated hardware.
                    "external_wave_invalidate": "external_wave_invalidate" if aica_wave_service else "1'b0",
                }
            if aica_audio:
                text += "    wire cdda_tick;\n"
                text += f"    assign pcm_reset = {reset_aica};\n"
            aica_g2 = {**gd_g2, "g2_valid": "g2_valid && !group_route"} if aica_wave_service else gd_g2
            text += instance(AICA_WET_RTL[0] if aica_wet_dsp else AICA_RTL[0], "aica", {
                "clk": "clk", "reset": reset_aica, **aica_g2, **wet_service_connections,
                "g2_selected": "aica_selected", "g2_ready": "aica_direct_ready" if aica_wave_service else "aica_ready", "g2_rdata": "aica_rdata",
                "main_irq": "aica_main_irq", "arm_reset": "aica_reset",
                "arm_fault": "aica_fault", "arm_pc": "aica_pc", "arm_mailbox": "aica_mailbox",
                "arm_fault_op": "aica_fault_op", **aica_ports, **pcm,
                "cdda_sample": "cdda_sample" if aica_audio else "32'b0",
                "cdda_tick": "cdda_tick" if aica_audio else "unused_cdda_tick",
            }, (" #(.MIX_AUDIO(1'b1), .WET_DSP(1'b1), .WAVE_SERVICE(1'b1))" if aica_wave_service else
                " #(.MIX_AUDIO(1'b1), .WET_DSP(1'b1))" if aica_wet_dsp else
                " #(.MIX_AUDIO(1'b1))" if aica_audio else ""))
            machine_ports["holly_external_level"] = "holly_external_level | {2'b0, aica_main_irq, gd_irq[0]}"
            text += "    wire unused_aica_mailbox_irq = gd_irq[1];\n"
            gd_g2["g2_valid"] = "g2_valid && !aica_selected"
            gd_g2_ready, gd_g2_rdata = "mailbox_g2_ready", "mailbox_g2_rdata"
            aica_trace = {name: name for name in aica_trace}
            aica_trace.update(aica_native="1'b1", aica_running="running && !aica_reset")
        text += instance(GDROM, "gdrom", {
            "cdda_enabled": "1'b1" if aica_audio else "1'b0",
            "cdda_tick": "cdda_tick" if aica_audio else "1'b0",
            "cdda_sample": sample,
            **({name: name for name in GAPC_MAILBOX} if gapc_diagnostic else {}),
            **controller,
            "clk": "clk", "reset": "reset", "running": "running && !memory_reset && memory_ready",
            "cpu_clk": "cpu_clk", "trace_retired_pc": "retired_pc", "trace_fault_pc": "fault_pc",
            "trace_fault": "fault", "trace_bus_address": "ext_mem_addr", "trace_bus_rdata": "core_ext_mem_rdata",
            "trace_render": "trace_render", "scanout_latch": "scanout_latch",
            "trace_fb_register": "trace_fb_register", "trace_ta": "trace_ta",
            "trace_video_events": "trace_video_events", "trace_fb_control": "pvr_fb_read_control",
            "trace_fb_size": "pvr_fb_read_size", "scanout_239_enable": "scanout_239_enable",
            "scanout_address": "pvr_fb_read_address", "scanout_field": "pvr_field_number",
            "trace_c2dma": "trace_c2dma",
            **({"mvc_bus": "mvc_bus", "trace_vram_read": "trace_vram_read"} if marvel_trace else {}),
            "trace_bus_flags": "{" + ", ".join((
                "core_ext_mem_valid ? ext_mem_rmask : 4'b0", "core_ext_mem_valid ? ext_mem_wstrb : 4'b0",
                "running", "memory_ready", "core_pvr_mem_ready && core_pvr_mem_valid", "core_pvr_mem_valid",
                "axi_rready", "axi_rvalid", "axi_arready && axi_arvalid", "axi_arvalid",
                "system_rvalid", "system_ready", "select_gdrom",
                "core_ext_mem_valid && select_flash", "core_ext_mem_valid && select_system",
                "g2_valid && g2_write", "g2_valid && g2_pio", "gd_g2_ready", "g2_valid",
                "core_ext_mem_rvalid", "core_ext_mem_valid && core_ext_mem_ready", "core_ext_mem_valid",
            )) + "}",
            "pio_valid": "select_gdrom", "pio_address": "ext_mem_addr[28:0]",
            "pio_mask": "(|ext_mem_wstrb) ? ext_mem_wstrb : ext_mem_rmask",
            "pio_write": "|ext_mem_wstrb", "pio_wdata": "ext_mem_wdata",
            "pio_ready": "gd_pio_ready", "pio_rvalid": "gd_pio_rvalid", "pio_rdata": "gd_pio_rdata",
            **gd_g2, **aica_trace,
            "g2_ready": gd_g2_ready, "g2_rdata": gd_g2_rdata,
            "irq": "gd_irq", "dma_valid": "gd_input_valid", "dma_ready": "gd_input_ready", "dma_data": "gd_input_data",
            **{"host_" + name.removeprefix("gdrom_"): name for name in media},
            **({
            "host_read": "gdrom_read && !hps_boot_selected",
            "host_write": "gdrom_write && !hps_boot_selected",
            "host_readdata": "media_result", "host_readdatavalid": "media_rvalid",
            "host_writeresponsevalid": "media_wvalid",
            } if hps_boot else {}),
        })
    if gapc_diagnostic:
        text += """
    wire trace_gap_reset=reset || memory_reset || !memory_ready || !running;
    fes_dreamcast_gap_related gapc (
        .holly_clk(clk),.cpu_clk,.reset(trace_gap_reset),.abort(trace_gapk_abort),
        .cpu_bus_edge(trace_gapk_bus_phase),.holly_tick(diag_holly_tick),
        .accepted_start(trace_fb_register[32] && trace_fb_register[31:25]==7'h05),
        .raster_begin(trace_render[0]),.raster_end(trace_render[5]),
        .writer_done(trace_render[1]),.wram_phase(trace_wram_phase),
        .wram_bad(trace_wram_events[6]),.sq_offer(trace_gapk_offer),.sq_push(trace_gapk_push),
        .sq_bridge_ack(trace_gapk_ack),
        .cpu_roles(trace_gapk_cpu_roles),
        .holly_events({trace_gapk_w1c,trace_video_events[3:2]}),
        .irq_take(trace_gapk_irq_take),
        .vblank(trace_gapk_irq_sources[1]),.other(trace_gapk_irq_sources[0]),
        .sleep_exit(trace_gapk_sleep_exit),
        .select_trace(diag_select_trace),.selected_index(diag_selected_index),
        .trace_index(diag_trace_index),.trace_value(diag_trace_value)
    );
"""
    text += instance(CORE, "machine", machine_ports, f" #({parameters})", before={
        "pvr_mem_pack_next": (
            ".pvr_bin_select, .pvr_texture_select, .pvr_bin_pending, .pvr_bin_done, .pvr_bin_unretired,\n"
            "        .pvr_row_inflight, .pvr_row_retire,\n"
            "        .pvr_region_offer, .pvr_texture_offer, .pvr_region_line_tag,\n"
            "        .pvr_hint_valid, .pvr_hint_taken, .pvr_hint_address,\n        ")})
    scene = (
        ".bin_select(pvr_bin_select), .bin_pending(pvr_bin_pending),\n"
        "        .bin_done(pvr_bin_done), .bin_unretired(pvr_bin_unretired),\n"
        "        .row_inflight(pvr_row_inflight), .row_retire(pvr_row_retire),\n"
        "        .region_offer(pvr_region_offer), .texture_offer(pvr_texture_offer),\n"
        "        .region_line_tag(pvr_region_line_tag),\n"
        "        .texture_select(pvr_texture_select), .hint_valid(pvr_hint_valid),\n"
        "        .hint_address(pvr_hint_address), .hint_taken(pvr_hint_taken), .hint_ar(),\n        ")
    if marvel_trace and not gapc_diagnostic:
        scene += (".sys_cpu_owner(1'b0), .trace_wram_phase(), .trace_wram_write(),\n"
                  "        .trace_wram_events(), ")
        scene += ".trace_gather_b(),\n        " if write_gather else "\n        "
    bus = {name: name for name in exposed_axi}
    for name, width in (("wram_prefix", "[255:0]"), ("wram_pixels", "[127:0]"),
                        ("wram_source", "[1:0]")):
        if adapter.get(name) != ("output", width):
            raise ValueError("unexpected local WRAM payload port " + name)
        bus[name] = name if local_wram else "unused_" + name
        text += wire(bus[name], adapter[name])
    for name, width in (("wram_overlay", "[8:0]"), ("wram_line", "[255:0]")):
        if adapter.get(name) != ("input", width):
            raise ValueError("unexpected local WRAM read port " + name)
        if local_wram:
            text += wire(name, adapter[name])
            bus[name] = name
        else:
            bus[name] = "9'd0" if name == "wram_overlay" else "unused_wram_prefix"
    if adapter.get("wram_row_ready") != ("input", ""):
        raise ValueError("unexpected local WRAM row handshake")
    if local_wram:
        text += wire("wram_row_ready", adapter["wram_row_ready"])
        bus["wram_row_ready"] = "wram_row_ready"
    else:
        bus["wram_row_ready"] = "axi_wready"
    if local_wram:
        bridge, local = local_wram_bus(exposed_axi)
        text += bridge
        bus.update(local)
        loader_ports["idle"] = "adapter_idle"
    text += instance(AXI, "vram", {
        **({"mvc_bus": "mvc_bus", "trace_vram_read": "trace_vram_read"} if marvel_trace else {}),
        "clk": "clk", "reset": "reset || memory_reset" if board_loader else "reset",
        "memory_ready": "memory_ready",
        "framebuffer_write": "framebuffer_write", "framebuffer_last_lane": "framebuffer_last_lane",
        "framebuffer_read": "framebuffer_read", "framebuffer_read_beat": "framebuffer_read_beat",
        "framebuffer_row_beat": "framebuffer_row_beat",
        "valid": "core_pvr_mem_valid && select_vram", "write": "core_pvr_mem_write",
        "address": "core_pvr_mem_address", "mask": "core_pvr_mem_mask", "wdata": "core_pvr_mem_wdata",
        **{name: name for name in isp_pack_ports},
        "sys_valid": "core_ext_mem_valid && select_system", "sys_ram": "select_ram",
        "sys_read_aligned": "core_ext_mem_read_aligned",
        "sys_held": "core_ext_mem_held", "sys_held_addr": "core_ext_mem_held_addr",
        "sys_read_line": "core_ext_mem_read_line", "sys_r_last": "system_r_last",
        "sys_full": "core_ext_mem_full", "sys_payload": "core_ext_mem_payload",
        "sys_pair": "core_ext_mem_pair", "sys_first": "core_ext_mem_first",
        "sys_partner": "core_ext_mem_partner",
        "sys_bundle": "core_ext_mem_bundle", "sys_victim": "core_ext_mem_victim",
        "sys_preview": "core_ext_mem_preview", "sys_narrow": "core_ext_mem_narrow",
        **({"sys_cpu_owner": "trace_ext_cpu_owner", "trace_wram_phase": "trace_wram_phase",
            "trace_wram_events": "trace_wram_events", "trace_wram_write": "unused_trace_wram_write"}
           if gapc_diagnostic else {}),

        "sys_flash": "select_flash", "sys_address": "ext_mem_addr[23:0]",
        "sys_mask": "ext_mem_wstrb", "sys_wdata": "ext_mem_wdata",
        "sys_line_done": "core_ext_mem_line_done",
        "sys_ready": "system_ready", "sys_rvalid": "system_rvalid", "sys_rdata": "system_rdata",
        "ready": "vram_ready", "fault": "adapter_fault" if local_wram else "vram_fault",
        "rdata": "vram_rdata", "read_line": "texture_line",
        "region_snoop": "pvr_region_snoop", "region_snoop_line": "pvr_region_snoop_line",
        **loader_ports, **wave_ports, **bus,
    }, before={"sys_valid": scene})
    (directory / (SYSTEM + ".sv")).write_text(text + "endmodule\n")
    return exposed_core, {**extras, **host_ports, **media}


def board_top(directory, core, extras, *, managed=False, live_video=False, aica_sdram=False,
              aica_audio=False, wet_audio_ref=False):
    if wet_audio_ref and not (managed and aica_audio):
        raise ValueError("the wet audio reference requires managed Dreamcast audio")
    emif = MEMORY_PORTS
    ramtest = load(HERE.parent / "ramtest/build.py", "de25_ramtest_tools")
    lpddr = {PREFIX + name: pin for name, pin in ramtest.LPDDR4B_PINS.items()}
    physical = {"CLOCK0_50": ("input", "")}
    if wet_audio_ref:
        physical["CLOCK1_50"] = ("input", "")
    physical.update({pin: emif[name] for name, pin in lpddr.items()})
    if aica_sdram:
        physical.update(SDRAM_PINS)
    if aica_audio:
        physical.update(dict.fromkeys(audio.PINS, ("output", "")))
    outputs = {name: spec for name, spec in core.items() if spec[0] == "output"}
    outputs["vram_fault"] = ("output", "")
    virtual = {} if managed else outputs
    if managed:
        physical["ninit_done"] = ("input", "")
    media = {name: spec for name, spec in extras.items() if name.startswith("gdrom_")}
    if media:
        media.update(gdrom_clk=("output", ""), gdrom_reset_n=("output", ""))
    video = LIVE_VIDEO if live_video else {}
    audio_status = dict.fromkeys(audio.STATUS, ("output", "")) if aica_audio else {}
    text = header(PROJECT, {**physical, **virtual, **media, **video, **audio_status})
    if not managed:
        text += "    wire ninit_done;\n    agilex_reset_release configuration_reset (.ninit_done(ninit_done));\n"
    text += """
    wire clk, cpu_clk, pll_locked, fabric_reset_n, calibration_reset_n;
    wire calibrated, controller_ready;
    (* async_reg = "true" *) reg [1:0] calibration_sync;
    (* async_reg = "true" *) reg [1:0] controller_sync;

    reg peripheral_tick;
    always @(posedge clk)
        if (!fabric_reset_n) peripheral_tick <= 0;
        else peripheral_tick <= !peripheral_tick;

    always @(posedge clk) begin
        if (!fabric_reset_n) begin
            calibration_sync <= 0;
            controller_sync <= 0;
        end else begin
            calibration_sync <= {calibration_sync[0], calibrated};
            controller_sync <= {controller_sync[0], controller_ready};
        end
    end
    wire memory_ready = calibration_sync[1] && controller_sync[1];

    machine_pll fabric_pll (.refclk(CLOCK0_50), .rst(ninit_done), .outclk_0(cpu_clk), .outclk_1(clk), .locked(pll_locked));
    fes_de25_top_reset fabric_reset (
        .clk(clk), .ninit_done(ninit_done), .pll_locked(pll_locked), .reset_n(fabric_reset_n)
    );
    fes_de25_top_reset calibration_reset (
        .clk(CLOCK0_50), .ninit_done(ninit_done), .pll_locked(1'b1), .reset_n(calibration_reset_n)
    );
"""
    if media:
        text += """
    assign gdrom_clk = clk;
    assign gdrom_reset_n = fabric_reset_n;
    // The retail BIOS tests the shared pull-up on VA0 PORT0/PORT1.
    wire [19:0] gpio_out, gpio_oe;
    wire va0_gpio_pair_low = |(gpio_oe[1:0] & ~gpio_out[1:0]);
    wire [19:0] gpio_in = {18'h3ffff, {2{!va0_gpio_pair_low}}};
    reg [6:0] pvr_phase;
    reg [26:0] rtc_phase;
    wire pvr_reference_tick = pvr_phase >= 7'd73;
    wire rtc_tick = rtc_phase >= 27'd99967232;
    // Preserve video timing and the AICA RTC reference while headless.
    always @(posedge clk) begin
        if (!fabric_reset_n) begin
            pvr_phase <= 0;
            rtc_phase <= 0;
        end else begin
            pvr_phase <= pvr_reference_tick ? pvr_phase - 7'd73 : pvr_phase + 7'd27;
            rtc_phase <= rtc_tick ? rtc_phase - 27'd99967232 : rtc_phase + 27'd32768;
        end
    end
"""
    if aica_sdram:
        text += """
    wire wave_reset_n, dram_dq_oe;
    wire [15:0] dram_dq_o;
    wire [12:0] wave_dram_address;
    // The 2 MiB aperture and the initialization commands never use A11/12.
    assign DRAM_ADDR = {2'b0, wave_dram_address[10:0]};
    assign DRAM_DQ = dram_dq_oe ? dram_dq_o : 16'bz;
    fes_de25_top_reset wave_reset (
        .clk(CLOCK0_50), .ninit_done(ninit_done), .pll_locked(pll_locked), .reset_n(wave_reset_n)
    );
"""
        for name, spec in SDRAM_PHY.items():
            text += wire("sdram_" + name, spec)
        text += instance("fes_sdram_de25", "wave_phy", {
            # The shared PHY now takes a separate capture clock. At 50 MHz
            # use the same falling edge, also driven out to the SDRAM chips.
            "clk": "CLOCK0_50", "cap_clk": "~CLOCK0_50", "reset": "!wave_reset_n",
            "ready": "sdram_phy_initialized",
            **{name: "sdram_" + name for name in SDRAM_PHY if name not in ("phy_initialized", "phy_busy")},
            # Audio uses the default refresh scheduler at all times.
            "stop": "1'b0", "refresh_allow": "1'b1", "refresh_owed": "", "busy": "sdram_phy_busy",
            **{role: "DRAM_" + pin for role, pin in (
                ("dram_clk", "CLK"), ("dram_cke", "CKE"), ("dram_ba", "BA"),
                ("dram_cs_n", "CS_n"), ("dram_ras_n", "RAS_n"), ("dram_cas_n", "CAS_n"), ("dram_we_n", "WE_n"))},
            "dram_addr": "wave_dram_address", "dram_dqm": "{DRAM_UDQM, DRAM_LDQM}",
            "dq_i": "DRAM_DQ", "dq_o": "dram_dq_o", "dq_oe": "dram_dq_oe",
        }, " #(.CLK_PS(20000), .BURST(8), .READ_SAMPLE_PS(20000), .CAPTURE_PS(10000))")
    for name, spec in extras.items():
        if name.startswith(("axi_", "host_")):
            text += wire(name, spec)
    # The headless readback guest uses no external devices. Give idle inputs
    # defined levels until the board has media, video and controller endpoints.
    console_ports = {name: "'0" for name, (direction, _) in core.items() if direction == "input"}
    for name in ("gpio_in", "sci_rxd", "scif_rxd", "scif_cts_n", "holly_frame_ready"):
        console_ports[name] = "'1"
    if managed:
        console_ports.update({name: "" for name in outputs})
    if media:
        console_ports.update(pvr_reference_tick="pvr_reference_tick", rtc_tick="rtc_tick",
                             gpio_in="gpio_in", gpio_out="gpio_out", gpio_oe="gpio_oe")
    if live_video:
        text += "    wire scanout_latch, scanout_239_enable;\n"
        for name in ("pvr_fb_read_control", "pvr_fb_read_size", "pvr_fb_read_address"):
            text += wire(name, core[name])
            console_ports[name] = name
    if aica_audio:
        text += "".join(wire(name, spec) for name, spec in audio.PCM.items() if name not in audio_status)
        audio_ports = {
            name: name for name in ("CLOCK0_50", "ninit_done", "clk", *audio.PINS, "pcm_reset", "pcm_valid",
                                    "pcm_left", "pcm_right", "rate_underflow", "rate_overflow")
        }
        if wet_audio_ref:
            audio_ports["CLOCK0_50"] = "CLOCK1_50"
        text += instance(audio.MODULE, "guest_audio", audio_ports)
        console_ports.update({name: name for name in audio.PCM})
    text += instance(SYSTEM, "console", {
        **console_ports,
        **({"scanout_latch": "scanout_latch" if live_video else "1'b0",
            "scanout_239_enable": "scanout_239_enable" if live_video else ""} if media else {}),
        "clk": "clk", "cpu_clk": "cpu_clk", "bus_tick": "1'b1",
        "peripheral_tick": "peripheral_tick", "watchdog_tick": "peripheral_tick",
        "reset": "!fabric_reset_n",
        "memory_ready": "memory_ready", "memory_reset": "!controller_sync[1]",
        **({"sdram_clk": "CLOCK0_50", "sdram_reset": "!wave_reset_n",
            **{"sdram_" + name: "sdram_" + name for name in SDRAM_PHY}} if aica_sdram else {}),
        **{name: name for name in virtual},
        **{name: name for name in extras if name.startswith(("axi_", "host_", "gdrom_"))},
    })
    axi_prefix = PREFIX + "s0_axi4_"
    lite_prefix = PREFIX + "s0_axi4lite_"
    addr_constants = {"awaddr": "{5'b0, axi_awaddr}", "araddr": "{5'b0, axi_araddr}",
                      "awsize": "3'd5", "arsize": "3'd5", "awburst": "2'b01",
                      "arburst": "2'b01"}
    emif_ports = {"fabric100_clk": "clk", "control50_clk": "CLOCK0_50",
                  "reset_reset_n": "fabric_reset_n",
                  lite_prefix + "reset_n_reset_n": "calibration_reset_n",
                  axi_prefix + "ctrl_ready_reset_n": "controller_ready", **lpddr,
                  **{"loader_" + name.removeprefix("host_"): name for name in extras if name.startswith("host_")}}
    # The calibration port is only ever read, at one address: the rest is tied off.
    cal_ports = {"clk": "CLOCK0_50", "reset_n": "calibration_reset_n", "calibrated": "calibrated",
                 "rdata_calibrated": "cal_rdata[0]"}
    for name, (direction, width) in emif.items():
        if name in emif_ports:
            continue
        if name.startswith(axi_prefix):
            field = name.removeprefix(axi_prefix)
            if "axi_" + field in extras or field in addr_constants:
                emif_ports[name] = addr_constants.get(field, "axi_" + field)
            else:
                emif_ports[name] = "'0" if direction == "input" else ""
        elif name.startswith(lite_prefix):
            field = name.removeprefix(lite_prefix)
            if field in ("arvalid", "arready", "rdata", "rvalid", "rready"):
                text += wire("cal_" + field, (direction, width))
                emif_ports[name] = "cal_" + field
                if field != "rdata":
                    cal_ports[field] = "cal_" + field
            elif field == "araddr":
                emif_ports[name] = CALIBRATION_STATUS
            else:
                emif_ports[name] = "'0" if direction == "input" else ""
    if live_video:
        # Keep the existing guest write channel and route only the AXI AR/R
        # handshakes through the framebuffer reader's arbiter.
        read_signals = {
            "araddr": "memory_address", "arlen": "memory_length", "arvalid": "memory_valid",
            "arready": "memory_ready", "rvalid": "memory_response_valid",
            "rready": "memory_response_ready",
        }
        for signal in read_signals:
            net = "video_axi_" + signal
            text += wire(net, emif[axi_prefix + signal] if signal == "arlen" else extras["axi_" + signal])
            emif_ports[axi_prefix + signal] = "{5'b0, " + net + "}" if signal == "araddr" else net
        text += """\
    wire video_read, video_ready, video_fault;
    wire [22:4] video_address;
    wire [7:0] video_beats_after_first;
    wire [127:0] video_pixels;
    wire video_memory_reset = !fabric_reset_n || !controller_sync[1];
"""
        text += instance(VIDEO_READ, "video_read_port", {
            "clk": "clk", "reset": "video_memory_reset",
            "guest_address": "axi_araddr", "guest_valid": "axi_arvalid",
            "guest_ready": "axi_arready", "guest_response_ready": "axi_rready",
            "guest_response_valid": "axi_rvalid",
            **{name: name for name in ("video_read", "video_address", "video_beats_after_first", "video_ready", "video_fault", "video_pixels")},
            **{port: "video_axi_" + signal for signal, port in read_signals.items()},
            "memory_last": "axi_rlast", "memory_response": "axi_rresp", "memory_data": "axi_rdata",
        }, before={"guest_address": ".guest_length(axi_arlen), "})
        text += instance(SCANOUT, "scanout", {
            "scanout_latch": "scanout_latch", "memory_clk": "clk", "memory_reset": "video_memory_reset",
            "scanout_239_enable": "scanout_239_enable",
            "fb_enable": "pvr_fb_read_control[0]", "fb_depth": "pvr_fb_read_control[3:2]",
            "fb_size": "pvr_fb_read_size[29:0]", "fb_address": "pvr_fb_read_address",
            "memory_read": "video_read", "memory_address": "video_address",
            "memory_beats_after_first": "video_beats_after_first",
            "memory_ready": "video_ready", "memory_fault": "video_fault", "memory_pixels": "video_pixels",
            "pixel_clk": "video_pixel_clk", "hdmi_vs": "video_vs", "pixel_stream_ready": "video_stream_ready",
            "video_select": "guest_video_select", "video_de": "guest_video_de", "video_rgb": "guest_video_rgb",
        })
    text += instance(MEMORY, "memory", emif_ports)
    text += instance(CALIBRATION, "calibration", cal_ports)
    (directory / (PROJECT + ".sv")).write_text(text + "endmodule\n")
    return physical, virtual, media


def make_ip(hps, qsys, directory, logs, *, reset_release=False, aica_audio=False, jtag_loader=True):
    """Make the memory's system and the IP files that prepare() left to the installed Quartus."""
    display = load(HERE.parent / "display/build.py", "de25_display_tools")
    names = [*(("agilex_reset_release",) if reset_release else ()), *(("av_pll",) if aica_audio else ())]
    if names:
        hps.run_logged(display.ip_file_command(qsys, directory, *names), directory, logs / "ip-files.log")
    if aica_audio:
        audio.check_pll(directory / "av_pll.ip", display)
    hps.run_logged(LPDDR4B.command(qsys, directory, MEMORY, MEMORY_HZ), directory, logs / "emif-generation.log")
    LPDDR4B.check(directory, MEMORY)
    if jtag_loader:
        command = LPDDR4B.command(qsys, directory, MEMORY, MEMORY_HZ)
        command[-1] = "--script=" + str(directory.resolve() / LOADER_SCRIPT)
        hps.run_logged(command, directory, logs / "loader-generation.log")
        if not (directory / LOADER_IP).is_file():
            raise ValueError("Platform Designer made no JTAG loader for the LPDDR4 system")


def machine_pll_bytes(pll, display):
    for old, new, count in ((b"52.222222", b"200.0", 1), (b"12.287582", b"100.0", 1),
                            (b"52222222", b"200000000", 2), (b"12287582", b"100000000", 2)):
        if pll.count(old) != count:
            raise ValueError("Two-output PLL template changed")
        pll = pll.replace(old, new)
    params = display.pll_parameters(pll)
    expected = {"gui_number_of_clocks": "2", "gui_output_clock_frequency0": "200.0",
                "gui_output_clock_frequency1": "100.0", "gui_phase_shift0": "0.0",
                "gui_phase_shift1": "0.0", "gui_reference_clock_frequency": "50.0"}
    if any(params.get(k) != v for k, v in expected.items()):
        raise ValueError("Invalid Dreamcast PLL configuration")
    return pll


def icache_validity_record(digest):
    if not isinstance(digest, str) or not re.fullmatch(r"[a-f0-9]{64}", digest) or digest != ICACHE_VALIDITY_RTL_SHA256:
        raise ValueError("unreviewed Dreamcast I-cache validity RTL")
    return {ICACHE_VALIDITY_KEY: ICACHE_VALIDITY_POLICY, ICACHE_VALIDITY_SHA_KEY: digest}


def prepare(directory, *, managed=False, board_gdrom=False, live_video=False, native_aica=False,
            aica_sdram=False, hps_boot=False, aica_audio=False, aica_wet_dsp=False, aica_wave_service=False, gapc_diagnostic=False,
            mmu_cam_m20k=False, mmu_off=False, icache_validity_tdp=False, holly_stream_reciprocal=False, holly_gouraud_reciprocal=False, gdrom_copy_publish_storage=False,
            aica_live_trace_ram=False, wet_audio_ref=False, city_renderer=False, jtag_loader=True, lean_telemetry=False, no_user_break=False, stub_serial=False):
    if mmu_off and (mmu_cam_m20k or not (managed and wet_audio_ref and city_renderer and lean_telemetry and not jtag_loader)):
        raise ValueError("MMU-off requires the managed lean City diagnostic without a CAM")
    if not jtag_loader and not (managed and hps_boot and wet_audio_ref):
        raise ValueError("Removing the JTAG loader requires the wet managed HPS boot profile")
    if lean_telemetry and (not (managed and board_gdrom and wet_audio_ref) or gapc_diagnostic or
                           gdrom_copy_publish_storage or aica_live_trace_ram):
        raise ValueError("lean telemetry requires the wet managed profile without another GD-ROM diagnostic")
    if no_user_break and not (managed and wet_audio_ref):
        raise ValueError("no user break requires the wet managed profile")
    if stub_serial and not (managed and wet_audio_ref):
        raise ValueError("serial stubs require the wet managed profile")
    if city_renderer and not (managed and wet_audio_ref and holly_gouraud_reciprocal):
        raise ValueError("City Escape requires the wet managed Gouraud profile")
    if aica_live_trace_ram and not (managed and board_gdrom and hps_boot and aica_audio and aica_wet_dsp and aica_wave_service):
        raise ValueError("AICA live trace RAM requires the private managed wet wave profile")
    if gdrom_copy_publish_storage and not (managed and board_gdrom and aica_wave_service):
        raise ValueError("GD-ROM copy-on-publish requires the private managed wave profile")
    if holly_gouraud_reciprocal and not (managed and holly_stream_reciprocal):
        raise ValueError("Holly Gouraud reciprocal requires the private managed streaming sampler")
    if holly_stream_reciprocal and not managed:
        raise ValueError("Holly stream reciprocal requires a private managed Dreamcast project")
    if icache_validity_tdp and not managed:
        raise ValueError("I-cache validity TDP requires a private managed Dreamcast project")
    if mmu_cam_m20k and not managed:
        raise ValueError("MMU CAM M20K requires a private managed Dreamcast project")
    if gapc_diagnostic and not (managed and board_gdrom and hps_boot):
        raise ValueError("GAPC requires the private managed boot project")
    if aica_audio and not (managed and hps_boot and live_video and aica_sdram):
        raise ValueError("Live AICA audio needs the managed boot, video, and board SDRAM profile")
    hps = load(HERE.parent / "hps/build.py", "de25_hps_tools")
    display = load(HERE.parent / "display/build.py", "de25_display_tools")
    core, extras = prepare_system(directory, GDROM_RTC if board_gdrom else 0,
                                  board_loader=True, board_gdrom=board_gdrom, menu_controller=board_gdrom,
                                  hps_boot=hps_boot, native_aica=native_aica, aica_sdram=aica_sdram,
                                  aica_audio=aica_audio, aica_wet_dsp=aica_wet_dsp, aica_wave_service=aica_wave_service,
                                  gapc_diagnostic=gapc_diagnostic,
                                  **({"marvel_trace": True, "write_gather": city_renderer,
                                      "local_wram": city_renderer and mmu_off} if lean_telemetry else {}),
                                  **({} if jtag_loader else {"jtag_loader": False}))
    # Reuse the board's two-output, zero-phase I/O PLL wrapper and update
    # its requested frequencies and exported interface metadata together.
    (directory / "machine_pll.ip").write_bytes(
        machine_pll_bytes((HERE.parent / "machine/machine_pll.ip").read_bytes(), display))
    for name in (LPDDR4B.SCRIPT, "ip_files.tcl"):
        shutil.copyfile(HERE.parent / "ip" / name, directory / name)
    if jtag_loader:
        shutil.copyfile(HERE / LOADER_SCRIPT, directory / LOADER_SCRIPT)
    physical, virtual, media = board_top(directory, core, extras, managed=managed, live_video=live_video, aica_sdram=aica_sdram, aica_audio=aica_audio,
                                  wet_audio_ref=wet_audio_ref)
    files = [PROJECT + ".sv", SYSTEM + ".sv", AXI + ".sv", LOADER + ".sv", PVR_TABLES + ".sv",
             "fes_dreamcast_flash.sv", "fes_de25_top_reset.v", CALIBRATION + ".v"]
    if board_gdrom:
        for module in (GDROM, AICA_TRACE, MENU_CONTROLLER, *((HPS_BOOT,) if hps_boot else ())):
            name = module + ".sv"
            files.append(name)
            if aica_live_trace_ram and name == aica_live_trace.RTL:
                (directory / name).write_bytes(aica_live_trace.derive((HERE / name).read_bytes()))
            elif gdrom_copy_publish_storage and name == gdrom_copy_publish.RTL:
                (directory / name).write_bytes(gdrom_copy_publish.derive((HERE / name).read_bytes()))
            else:
                shutil.copyfile(HERE / name, directory / name)
    if gapc_diagnostic:
        for module in GAPC_RTL:
            name = module + ".sv"
            files.append(name)
            shutil.copyfile(HERE / name, directory / name)
    if live_video:
        for module in (SCANOUT, VIDEO_READ):
            name = module + ".sv"
            files.append(name)
            shutil.copyfile(HERE / name, directory / name)
    if native_aica:
        for module in (*AICA_RTL, *(AICA_WET_RTL if aica_wet_dsp else ())):
            name = module + ".sv"
            files.append(name)
            shutil.copyfile(RTL / "sh4" / name, directory / name)
    if aica_sdram:
        name = WAVE + ".sv"
        files.extend((name, *SDRAM_RTL))
        shutil.copyfile(HERE / name, directory / name)
        for name in SDRAM_RTL:
            shutil.copyfile(RTL / "sdram" / name, directory / name)
    if aica_wave_service:
        files.append(GDROM_SNAPSHOT_RTL)
        shutil.copyfile(HERE / GDROM_SNAPSHOT_RTL, directory / GDROM_SNAPSHOT_RTL)
        for module in AICA_SERVICE_RTL:
            name = module + ".sv"
            files.append(name)
            shutil.copyfile(HERE / name, directory / name)
    if aica_audio:
        audio.stage(directory, HERE, RTL)
        files.extend(audio.RTL)
    shutil.copyfile(HERE / "fes_dreamcast_flash.sv", directory / "fes_dreamcast_flash.sv")
    shutil.copyfile(HERE / (AXI + ".sv"), directory / (AXI + ".sv"))
    shutil.copyfile(HERE / (LOADER + ".sv"), directory / (LOADER + ".sv"))
    shutil.copyfile(HERE / (PVR_TABLES + ".sv"), directory / (PVR_TABLES + ".sv"))
    shutil.copyfile(HERE.parent / "hps/fes_de25_top_reset.v", directory / "fes_de25_top_reset.v")
    shutil.copyfile(HERE.parent / "mister_shell" / (CALIBRATION + ".v"), directory / (CALIBRATION + ".v"))
    shutil.copyfile(HERE / "clocks.sdc", directory / "clocks.sdc")
    rtl_files = re.findall(r"^set_global_assignment -name SYSTEMVERILOG_FILE (\S+)$",
                           (RTL / "sh4" / (CORE + ".qsf")).read_text(), re.M)
    for name in (*rtl_files, "fes_sh4_fsca.hex"):
        source = rtl_source(name)
        target = directory / name
        if holly_stream_reciprocal and name == HOLLY_SAMPLER_RTL:
            sampler = holly_reciprocal.derive(source.read_bytes())
            if holly_gouraud_reciprocal:
                sampler = holly_gouraud.derive(sampler)
            target.write_bytes(holly_city.derive_sampler(sampler) if city_renderer else sampler)
        else:
            shutil.copyfile(source, target)
    if holly_stream_reciprocal:
        rom = (RTL / "holly" / HOLLY_RECIPROCAL_ROM).read_bytes()
        if sha256(rom).hexdigest() != holly_reciprocal.ROM_SHA256:
            raise ValueError("Holly reciprocal ROM differs from reviewed bytes")
        (directory / HOLLY_RECIPROCAL_ROM).write_bytes(rom)
    if holly_gouraud_reciprocal:
        rom = (RTL / "holly" / HOLLY_GOURAUD_ROM).read_bytes()
        if sha256(rom).hexdigest() != holly_gouraud.ROM_SHA256:
            raise ValueError("Holly Gouraud ROM differs from reviewed bytes")
        (directory / HOLLY_GOURAUD_ROM).write_bytes(rom)
    if city_renderer:
        holly_city.stage_assets(directory, RTL / "holly")
    pins = []
    for line in (HERE.parent / "hps/golden_top.qsf").read_text().splitlines():
        match = re.search(r" -to (\w+)(?:\[\d+\])?(?:\s|$)", line)
        if match and match[1] in physical:
            pins.append(line)
    if not all(any(re.search(rf" -to {pin}(?:\[|\s|$)", line) for line in pins)
               for pin in physical if pin != "ninit_done"):
        raise ValueError("Missing pinned DE25 LPDDR4 pin assignments")
    qsf = [
        'set_global_assignment -name FAMILY "Agilex 5"',
        'set_global_assignment -name DEVICE A5EB013BB23BE4SCS',
        f'set_global_assignment -name TOP_LEVEL_ENTITY {PROJECT}',
        'set_global_assignment -name NUM_PARALLEL_PROCESSORS 4',
        'set_global_assignment -name PROJECT_OUTPUT_DIRECTORY output_files',
        'set_global_assignment -name STRATIXV_CONFIGURATION_SCHEME "ACTIVE SERIAL X4"',
        'set_global_assignment -name DEVICE_INITIALIZATION_CLOCK OSC_CLK_1_125MHZ',
        'set_global_assignment -name SDC_FILE clocks.sdc',
        'set_global_assignment -name QSYS_FILE dreamcast_emif_b.qsys',
        *(f'set_global_assignment -name IP_FILE {name}' for name in
          ("machine_pll.ip", "agilex_reset_release.ip", *LPDDR4B.ip_files(MEMORY),
           *((LOADER_IP,) if jtag_loader else ()))),
        *(["set_global_assignment -name IP_FILE av_pll.ip"] if aica_audio else []),
        *([MMU_CAM_MACRO] if mmu_cam_m20k else []),
        *([MMU_OFF_MACRO] if mmu_off else []),
        *([ICACHE_VALIDITY_MACRO] if icache_validity_tdp else []),
        *([HOLLY_RECIPROCAL_MACRO] if holly_stream_reciprocal else []),
        *([HOLLY_GOURAUD_MACRO] if holly_gouraud_reciprocal else []),
        *([GDROM_SNAPSHOT_MACRO] if aica_wave_service else []),
        *([gdrom_copy_publish.MACRO] if gdrom_copy_publish_storage else []),
        *([GAPC_MACRO] if gapc_diagnostic else []),
        *([LEAN_TELEMETRY_MACRO] if lean_telemetry else []),
        *([NO_USER_BREAK_MACRO] if no_user_break else []),
        *([STUB_SERIAL_MACRO] if stub_serial else []),
        *(f'set_global_assignment -name {"VERILOG" if name.endswith(".v") else "SYSTEMVERILOG"}_FILE {name}'
          for name in (*files, *rtl_files)),
        *pins,
        *(f'set_instance_assignment -name VIRTUAL_PIN ON -to {name}{"[*]" if width else ""}'
          for name, (_, width) in virtual.items()),
    ]
    if city_renderer:
        qsf.extend(holly_city.CITY_MACROS)
        qsf.extend(f"set_global_assignment -name SYSTEMVERILOG_FILE {name}" for name in holly_city.RTL)
        qsf.extend(f"set_global_assignment -name IP_FILE {name}" for name in holly_city.IP_INPUTS)
    (directory / (PROJECT + ".qsf")).write_text("\n".join(qsf) + "\n")
    (directory / (PROJECT + ".qpf")).write_text(f'PROJECT_REVISION = "{PROJECT}"\n')
    (directory / "inputs.json").write_text(json.dumps({
        **({"sh4_mmu_cam_storage": MMU_CAM_POLICY} if mmu_cam_m20k else {}),
        **({MMU_OFF_KEY: MMU_OFF_POLICY} if mmu_off else {}),
        **(icache_validity_record(sha256((directory / ICACHE_VALIDITY_RTL).read_bytes()).hexdigest())
           if icache_validity_tdp else {}),
        **({"holly_stream_reciprocal": HOLLY_RECIPROCAL_POLICY} if holly_stream_reciprocal else {}),
        **({holly_gouraud.KEY: HOLLY_GOURAUD_POLICY} if holly_gouraud_reciprocal else {}),
        **({holly_city.KEY: holly_city.POLICY} if city_renderer else {}),
        **(aica_live_trace.record_fields() if aica_live_trace_ram else {}),
        **({gdrom_copy_publish.KEY: gdrom_copy_publish.POLICY} if gdrom_copy_publish_storage else {}),
        **({"gapc_diagnostic": GAPC_PROFILE} if gapc_diagnostic else {}),
        **({} if jtag_loader else {LOADER_HOST_KEY: LOADER_HOST_HPS_ONLY}),
        **({LEAN_TELEMETRY_KEY: LEAN_TELEMETRY_POLICY} if lean_telemetry else {}),
        **({NO_USER_BREAK_KEY: NO_USER_BREAK_POLICY} if no_user_break else {}),
        **({STUB_SERIAL_KEY: STUB_SERIAL_POLICY} if stub_serial else {}),
        "source_sha256": {name: sha256((directory / name).read_bytes()).hexdigest()
                          for name in (*files, *rtl_files, "fes_sh4_fsca.hex", "clocks.sdc", LPDDR4B.SCRIPT, "ip_files.tcl",
                                       *((LOADER_SCRIPT,) if jtag_loader else ()),
                                       "machine_pll.ip", PROJECT + ".qsf",
                                       *((HOLLY_RECIPROCAL_ROM,) if holly_stream_reciprocal else ()),
                                       *((HOLLY_GOURAUD_ROM,) if holly_gouraud_reciprocal else ()),
                                       *((*holly_city.RTL, *holly_city.IP_INPUTS, holly_city.VIEWPORT)
                                         if city_renderer else ()))},
    }, indent=2) + "\n")
    return hps, physical, media


def main():
    parser = ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("sim", "project", "build"))
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--quartus-root", default="/data/altera_pro/26.3/quartus")
    parser.add_argument("--rtc-power-on-seconds", type=int, default=0,
                        help="Initial AICA RTC value for simulation, in seconds since 1950-01-01")
    parser.add_argument("--board-loader", action="store_true", help="Include the board loader in simulation")
    parser.add_argument("--board-gdrom", action="store_true", help="Simulate the board GD-ROM mailbox and boot loader")
    parser.add_argument("--native-aica", action="store_true", help="Simulate the fabric AICA boot endpoint")
    parser.add_argument("--aica-sdram", action="store_true", help="Use the board SDRAM wave-memory route in simulation")
    parser.add_argument("--menu-controller", action="store_true", help="Use the physical shell's Maple endpoint in simulation")
    parser.add_argument("--hps-boot", action="store_true", help="Simulate the opt-in HPS firmware loader")
    parser.add_argument("--no-jtag-loader", action="store_true",
                        help="Simulate the HPS firmware loader without the JTAG host bus")
    parser.add_argument("--gapc-diagnostic", action="store_true", help="Include the private owned-domain GAPC simulation")
    args = parser.parse_args()
    if args.gapc_diagnostic and (args.action != "sim" or not args.board_gdrom):
        parser.error("--gapc-diagnostic requires sim --board-gdrom")
    if args.hps_boot and (args.action != "sim" or not args.board_gdrom):
        parser.error("--hps-boot requires sim --board-gdrom")
    if args.no_jtag_loader and not args.hps_boot:
        parser.error("--no-jtag-loader requires --hps-boot")
    if args.menu_controller and (args.action != "sim" or not args.board_gdrom):
        parser.error("--menu-controller requires sim --board-gdrom")
    if args.native_aica and (args.action != "sim" or not args.board_gdrom):
        parser.error("--native-aica requires sim --board-gdrom")
    if args.aica_sdram and not args.native_aica:
        parser.error("--aica-sdram requires --native-aica")
    if not 0 <= args.rtc_power_on_seconds <= 0xffffffff:
        parser.error("--rtc-power-on-seconds must fit in 32 unsigned bits")
    output = args.output.resolve()
    if args.action == "sim":
        output.mkdir(parents=True, exist_ok=True)
        prepare_system(output, args.rtc_power_on_seconds, board_loader=args.board_loader or args.board_gdrom,
                       board_gdrom=args.board_gdrom, menu_controller=args.menu_controller, native_aica=args.native_aica,
                       aica_sdram=args.aica_sdram, hps_boot=args.hps_boot, gapc_diagnostic=args.gapc_diagnostic,
                       **({"jtag_loader": False} if args.no_jtag_loader else {}))
        return
    if args.board_gdrom:
        parser.error("--board-gdrom is only supported in simulation")
    if args.rtc_power_on_seconds:
        parser.error("--rtc-power-on-seconds is only supported in simulation")
    output.mkdir(parents=True, exist_ok=False)
    hps, _, _ = prepare(output)
    if args.action == "build":
        with quartus_lease("pro", label=PROJECT):
            tools = load(HERE.parent / "build.py", "de25_quartus_tools")
            tool, version = tools.locate_quartus(args.quartus_root)
            (output / "quartus-version.txt").write_text(version + "\n")
            make_ip(hps, tool.parents[2] / "qsys/bin/qsys-script", output, output, reset_release=True)
            hps.run_logged([tool.with_name("quartus_ipgenerate"), "--generate_project_ip_files",
                            "--synthesis=verilog", PROJECT], output, output / "ip-generation.log")
            hps.run_logged([tool, "--flow", "compile", PROJECT], output, output / "compile.log")


if __name__ == "__main__":
    main()
