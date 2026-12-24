"""Stage Dreamcast hardware in the managed DE25 shell."""
from argparse import ArgumentParser
from contextlib import ExitStack
import hashlib
import json
from pathlib import Path
import os
import re
import shutil
import subprocess
from tempfile import TemporaryDirectory
import tomllib
import xml.etree.ElementTree as ET

import build as dreamcast

from boards.de25nano.package.core_package import encode_manifest  # noqa: E402
from boards.de25nano.dreamcast import audio, cpu_capture, holly_city, signoff  # noqa: E402
from boards.de25nano.package.export_core_package import (  # noqa: E402
    build_identity, encode_build_record, export_package,
)
from boards.de25nano.producers import build_menu_package as menu  # noqa: E402
from boards.de25nano.scanout import output_reset  # noqa: E402
from boards.de25nano.scanout.shared_resets import checked_file, instance_ports  # noqa: E402
from scripts.input_identity import (  # noqa: E402
    DESIGN_V2, DREAMCAST_WET_REVIEW_ROLE_KEY, DREAMCAST_WET_REVIEW_ROLE_V1, with_identities,
)

ROOT = dreamcast.MISTEROSS
BOARD = "boards/de25nano/"
QUARTUS_NEEDS_VENDOR = "de25"
RECIPE = BOARD + "dreamcast/managed.py"
OPTIMIZATION_MODE = "HIGH PERFORMANCE EFFORT WITH MAXIMUM PLACEMENT EFFORT"
FITTER_DENSITY_PACKING_EFFORT = "HIGH"
SOUL_HOLD_KEY = "dreamcast_soul_hold_closure"
SOUL_HOLD_ASSIGNMENT = "set_global_assignment -name TDC_AGGRESSIVE_HOLD_CLOSURE_EFFORT ON"
GAPC_RECORD_KEY = "dreamcast_gapc_diagnostic"
GAPC_AV_PLL_KEY = "dreamcast_gapc_audio_pll_sha256"
WET_WIP_KEY = signoff.WET_WIP_KEY
WET_WIP_PROFILE = signoff.WET_WIP_PROFILE
WET_AUDIO_PLL_SITES = {
    "fes_video_inst|video_clock|iopll_0|tennm_ph2_iopll": "IOPLL_X63_Y0_N91",
    "dreamcast_guest|guest_audio|audio_clock|iopll_0|tennm_ph2_iopll": "IOPLL_X106_Y53_N346",
}
WET_WIP_SEED = signoff.WET_WIP_SEED
WET_WIP_FLAGS = (
    "wip", "gdrom", "live_video", "native_aica", "aica_sdram", "aica_audio",
    "aica_wet_dsp", "aica_wave_service", "mmu_cam_m20k", "icache_validity_tdp",
    "holly_stream_reciprocal", "holly_gouraud_reciprocal",
)
WET_WIP_EXCLUDED = ("gapc_diagnostic", "gdrom_copy_publish", "gdrom_copy_publish_storage", "aica_live_trace_ram")
LOADER_HOST_KEY = signoff.LOADER_HOST_KEY
LOADER_HOST_HPS_ONLY = signoff.LOADER_HOST_HPS_ONLY
JTAG_LOADER_IP = "dreamcast_emif_b_loader_jtag"


def validate_wet_wip_profile(profile, seed, options, *, action=None, package=False):
    mmu_off = options.get("mmu_off", False)
    if options.get("playable") and not (
            options.get("cpu_hdmi") and mmu_off and options.get("city_preserve_ta_reset") and
            not options.get("stub_serial") and not options.get("no_user_break")):
        raise ValueError("the playable core requires CPU HDMI, TA reset, full serial and user break logic")
    if mmu_off and (profile != WET_WIP_PROFILE or options.get("mmu_cam_m20k") or package or
                    action not in (None, "project", "synth") or
                    not (options.get("city_renderer", options.get("holly_city")) and
                         options.get("lean_telemetry") and
                         (options.get("jtag_loader") is False or options.get("no_jtag_loader")))):
        raise ValueError("MMU-off requires the lean minimal City project or synthesis with the HPS-only loader")
    if profile is not None and (profile != WET_WIP_PROFILE or seed != WET_WIP_SEED or
            not all(options.get(flag) is True for flag in WET_WIP_FLAGS
                    if not (mmu_off and flag == "mmu_cam_m20k")) or
            any(options.get(flag, False) for flag in WET_WIP_EXCLUDED) or
            action not in (None, "project", "synth", "build") or package != (action == "build")):
        raise ValueError("the fixed wet WIP profile requires its exact project, synthesis or reviewed build options")

# Observed in the locked Quartus 26.3 managed projects. No arbitrary
# assignment, comment, path, or source reordering is admitted.
GAPC_NATIVE_LAST = 'set_global_assignment -name LAST_QUARTUS_VERSION "25.1.1 Pro Edition"'
GAPC_NATIVE_OLD_OPT = 'set_global_assignment -name OPTIMIZATION_MODE "HIGH PERFORMANCE EFFORT WITH MAXIMUM PLACEMENT EFFORT"'
GAPC_NATIVE_OPT = (
    'set_global_assignment -name OPTIMIZATION_MODE "HIGH PERFORMANCE EFFORT" -comment "Use High Performance Effort optimization mode when optimizing for performance. High Performance Effort with Maximum Placement Effort optimization mode has been deprecated and will be removed in 27.1.1."',
    'set_global_assignment -name GLOBAL_PLACEMENT_EFFORT "MAXIMUM EFFORT"',
)
GAPC_NATIVE_IP = (
    'set_global_assignment -name IP_FILE dreamcast/ip/dreamcast_emif_b/dreamcast_emif_b_fabric100.ip',
    'set_global_assignment -name IP_FILE dreamcast/ip/dreamcast_emif_b/dreamcast_emif_b_control50.ip',
    'set_global_assignment -name IP_FILE dreamcast/ip/dreamcast_emif_b/dreamcast_emif_b_loader_jtag.ip',
    'set_global_assignment -name IP_FILE peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_mailbox.ip',
    'set_global_assignment -name IP_FILE peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_pixel_clk.ip',
    'set_global_assignment -name IP_FILE peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_scanout_pixel_reset.ip',
    'set_global_assignment -name IP_FILE peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_scanout_system_reset.ip',
    'set_global_assignment -name IP_FILE peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_scanout.ip',
    'set_global_assignment -name IP_FILE peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_scanout_guard.ip',
    'set_global_assignment -name IP_FILE peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_gdrom_clock.ip',
    'set_global_assignment -name IP_FILE peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_gdrom_reset.ip',
    'set_global_assignment -name IP_FILE peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_gdrom_cdc.ip',
    'set_global_assignment -name IP_FILE peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_gdrom_port.ip',
    'set_global_assignment -name IP_FILE ip/qsys_top/qsys_top_fes_scanout_top_reset.ip',
    'set_global_assignment -name IP_FILE ip/qsys_top/qsys_top_fes_scanout_pixel_clock.ip',
    'set_global_assignment -name IP_FILE ip/qsys_top/qsys_top_fes_gdrom_top_clock.ip',
    'set_global_assignment -name IP_FILE ip/qsys_top/qsys_top_fes_gdrom_top_reset.ip',
)
CAPTURE_BRIDGE_IP = ('set_global_assignment -name IP_FILE '
                     'peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_win_cdc.ip')
# These compiled files own its sampled ports or serve its tagged MMIO page.
GAPC_PORT_SOURCES = tuple(
    "cores/fes-common/rtl/sh4/" + name + ".sv" for name in (
        "fes_sh4", "fes_sh4_bram_system", "fes_sh7091", "fes_sh7091_bus",
        "fes_sh7091_intc", "fes_dreamcast_root_bus",
    )
) + tuple(BOARD + "dreamcast/" + name + ".sv" for name in (
    *dreamcast.GAPC_RTL, "fes_dreamcast_gdrom", "fes_dreamcast_vram_axi",
))

RESET_SDCS = (
    "dreamcast/ip/EMIF_Qsys/EMIF_Qsys_emif_ddr4a_0/altera_reset_controller_1925/synth/altera_reset_controller.sdc",
    "dreamcast/ip/dreamcast_emif_b/dreamcast_emif_b_loader_jtag/altera_reset_controller_1925/synth/altera_reset_controller.sdc",
)


def reset_sdcs(*, jtag_loader=True):
    """Without the JTAG master only the bank B reset controller is generated."""
    return RESET_SDCS if jtag_loader else tuple(name for name in RESET_SDCS if JTAG_LOADER_IP not in name)


HPS_READ_FIFO_POLICY = "dreamcast-hps-read-response-ram-v1"
HPS_NI = "qsys_top/altera_merlin_axi_slave_ni_19135/synth/"
HPS_READ_FIFO_WRAPPER = HPS_NI + "qsys_top_altera_merlin_axi_slave_ni_altera_avalon_sc_fifo_19135_vfga2oi.v"
HPS_READ_FIFO_SOURCE_HASHES = {
    HPS_READ_FIFO_WRAPPER: "1a809a5ad7109f32416416f0c9290c12be52aa98b098f471c91b770249f4aeb7",
    HPS_NI + "qsys_top_altera_merlin_axi_slave_ni_19135_p6utb6i.sv":
        "6839a3a5353c280f84287e960519c79ba73baf406925d8d19d04e12fce38293a",
    "qsys_top/altera_mm_interconnect_1920/synth/qsys_top_altera_mm_interconnect_1920_gxfm4ny.v":
        "730d7a7f470d77ecf720a3221b0bd157f061ba81fa323ca823e61d8083da592c",
    "qsys_top/altera_avalon_sc_fifo_1932/synth/qsys_top_altera_avalon_sc_fifo_1932_22gxxgi.v":
        "c564a429fc05dd521d9000ba7c696247266d952ab33103849f7e95dbc38b9881",
}


def build_record(scanout, repository, revision, tools, execution, seed, gdrom=False, live_video=False,
                 wip=False, *, native_aica=False, aica_sdram=False, aica_audio=False, aica_wet_dsp=False, aica_wave_service=False, gapc_diagnostic=False, synthesis_entrypoint_sha256=None, gapc_av_pll_sha256=None,
                 mmu_cam_m20k=False, mmu_off=False, stub_serial=False, icache_validity_tdp=False, holly_stream_reciprocal=False, holly_gouraud_reciprocal=False, gdrom_copy_publish_storage=False, aica_live_trace_ram=False,
                 wet_wip_profile=None, pfg_native_identity=None, city_renderer=False, city_preserve_ta_reset=False,
                 jtag_loader=True, lean_telemetry=False, no_user_break=False, cpu_hdmi=False, playable=False):
    validate_wet_wip_profile(wet_wip_profile, seed, locals())
    if cpu_hdmi and not mmu_off:
        raise ValueError("CPU HDMI requires the MMU-off profile")
    if not jtag_loader and wet_wip_profile is None:
        raise ValueError("removing the JTAG loader requires the fixed wet WIP profile")
    if lean_telemetry and wet_wip_profile is None:
        raise ValueError("lean telemetry requires the fixed wet WIP profile")
    if no_user_break and wet_wip_profile is None:
        raise ValueError("no user break requires the fixed wet WIP profile")
    if stub_serial and wet_wip_profile is None:
        raise ValueError("serial stubs require the fixed wet WIP profile")
    if city_renderer and wet_wip_profile is None:
        raise ValueError("City Escape source record requires the wet profile")
    if city_preserve_ta_reset and not city_renderer:
        raise ValueError("TA reset preservation requires the City renderer")
    if (pfg_native_identity is not None and not isinstance(pfg_native_identity, str) or
            (wet_wip_profile is not None) != (pfg_native_identity is not None)):
        raise ValueError("only the fixed wet profile requires the native PFG identity")
    if aica_live_trace_ram and not (wip and gdrom and aica_audio and aica_wet_dsp and aica_wave_service):
        raise ValueError("AICA live trace RAM requires the private managed wet wave profile")
    if gdrom_copy_publish_storage and not (gdrom and aica_wave_service):
        raise ValueError("GD-ROM copy-on-publish requires the managed wave profile")
    if holly_gouraud_reciprocal and not holly_stream_reciprocal:
        raise ValueError("Holly Gouraud reciprocal requires the streaming sampler")
    if gapc_diagnostic and not all((wip, gdrom, live_video, native_aica, aica_sdram, aica_audio)):
        raise ValueError("GAPC requires the managed boot, video, and audio diagnostic")
    if wet_wip_profile is not None:
        captured = scanout.capture(revision, minimal_scanout=True, dreamcast_minimal_sdc=True)
    else:
        captured = scanout.capture(revision, minimal_scanout=True)
    fields = json.loads(menu.create_build_record(ROOT, repository, revision, tools, execution, captured))
    for key in ("edid", "minimal_scanout", "minimal_scanout_cdc_review_policy", "menu_scanout_reset"):
        fields["parameters"].pop(key, None)
    if gdrom:
        fields["parameters"]["fifo_reset_sharing"] = menu.SHARED_FIFO_RESETS
    sh4 = dreamcast.RTL / "sh4"
    core_qsf = sh4 / (dreamcast.CORE + ".qsf")
    rtl_files = re.findall(r"^set_global_assignment -name SYSTEMVERILOG_FILE (\S+)$", core_qsf.read_text(), re.M)
    rtl_paths = [dreamcast.rtl_source(name) for name in rtl_files]
    source_roots = [*menu.SOURCE_ROOTS, BOARD + "dreamcast", BOARD + "ramtest/build.py", BOARD + "ramtest/emif-b.tcl",
                    BOARD + "machine/machine_pll.ip",
                    *(str(path.relative_to(ROOT)) for path in (*rtl_paths, core_qsf, sh4 / "fes_sh4_fsca.hex"))]
    if native_aica:
        source_roots.extend(str((sh4 / (name + ".sv")).relative_to(ROOT)) for name in dreamcast.AICA_RTL)
    if aica_sdram:
        source_roots.extend("cores/fes-common/rtl/sdram/" + name for name in dreamcast.SDRAM_RTL)
    if aica_wet_dsp and not aica_audio:
        raise ValueError("Wet DSP requires the diagnostic live AICA audio profile")
    if aica_wet_dsp:
        source_roots.extend(str((sh4 / (name + ".sv")).relative_to(ROOT))
                            for name in dreamcast.AICA_WET_RTL)
    if aica_audio:
        source_roots.append("cores/fes-common/rtl/fes_audio_i2s.v")
    if holly_stream_reciprocal:
        source_roots.append("cores/fes-common/rtl/holly/" + dreamcast.HOLLY_RECIPROCAL_ROM)
    if holly_gouraud_reciprocal:
        source_roots.append("cores/fes-common/rtl/holly/" + dreamcast.HOLLY_GOURAUD_ROM)
    if city_renderer:
        source_roots.extend(holly_city.ROOTS)
        source_roots.append(holly_city.HOLLY + holly_city.BURST_FOOTPRINTS)
    if cpu_hdmi:
        source_roots.extend(BOARD + path for path in (
            "machine/board.py", "shared-rtl/fes_de25_hps_window_control.v",
            "shared-rtl/generated/fes_de25_hps_window.vh"))
        fields["parameters"][cpu_capture.KEY] = cpu_capture.POLICY
        fields["parameters"][cpu_capture.WRITE_FIFO_KEY] = cpu_capture.WRITE_FIFO_POLICY
    roots, closure = menu.captured_source_closure(ROOT, source_roots, captured, RECIPE, menu.REVIEW_INPUTS)
    if city_renderer:
        fields["parameters"].update(holly_city.record_fields(closure, preserve_ta_reset=city_preserve_ta_reset))
    fields.update(recipe=RECIPE, recipe_sha256=closure[RECIPE], source_roots=roots, source_inputs=closure)
    fields["parameters"].update(diagnostic="dreamcast-lpddr4-readback", cpu_clock_hz=200000000,
                                holly_clock_hz=100000000, seed=seed, optimization_mode=OPTIMIZATION_MODE,
                                fitter_density_packing_effort=FITTER_DENSITY_PACKING_EFFORT)
    if holly_stream_reciprocal:
        prefix = "cores/fes-common/rtl/holly/"
        required = {prefix + dreamcast.HOLLY_SAMPLER_RTL, prefix + dreamcast.HOLLY_RECIPROCAL_ROM,
                    *(BOARD + "dreamcast/" + name for name in dreamcast.holly_reciprocal.SOURCES)}
        if not required <= closure.keys():
            raise ValueError("Holly reciprocal source closure is incomplete")
        fields["parameters"].update(holly_stream_reciprocal=dreamcast.HOLLY_RECIPROCAL_POLICY,
                                    holly_stream_reciprocal_sampler_sha256=dreamcast.holly_reciprocal.SAMPLER_SHA256)
    if holly_gouraud_reciprocal:
        gouraud = dreamcast.holly_gouraud
        required = {BOARD + "dreamcast/" + name for name in gouraud.SOURCES}
        if (not required <= closure.keys() or
                closure.get(prefix + dreamcast.HOLLY_GOURAUD_ROM) != gouraud.ROM_SHA256):
            raise ValueError("Holly Gouraud source closure is incomplete or changed")
        fields["parameters"].update({gouraud.KEY: dreamcast.HOLLY_GOURAUD_POLICY,
                                     gouraud.OUTPUT_KEY: gouraud.SAMPLER_SHA256})
    if aica_live_trace_ram:
        trace = dreamcast.aica_live_trace
        prefix = BOARD + "dreamcast/"
        if (closure.get(prefix + trace.RTL) != trace.RAW_SHA256 or
                closure.get(prefix + dreamcast.GDROM_SNAPSHOT_RTL) != trace.WRAPPER_SHA256 or
                prefix + trace.DERIVATION not in closure):
            raise ValueError("AICA live trace source closure is incomplete or changed")
        fields["parameters"].update(trace.record_fields())
    if gdrom_copy_publish_storage:
        copy_publish = dreamcast.gdrom_copy_publish
        prefix = BOARD + "dreamcast/"
        if (closure.get(prefix + copy_publish.RTL) != copy_publish.RAW_SHA256 or
                not {prefix + name for name in copy_publish.SOURCES} <= closure.keys()):
            raise ValueError("GD-ROM copy-on-publish source closure is incomplete or changed")
        fields["parameters"].update({copy_publish.KEY: copy_publish.POLICY,
                                     copy_publish.OUTPUT_KEY: copy_publish.OUTPUT_SHA256})
    if mmu_cam_m20k:
        fields["parameters"]["sh4_mmu_cam_storage"] = dreamcast.MMU_CAM_POLICY
    if mmu_off:
        fields["parameters"][dreamcast.MMU_OFF_KEY] = dreamcast.MMU_OFF_POLICY
    if icache_validity_tdp:
        source = "cores/fes-common/rtl/sh4/" + dreamcast.ICACHE_VALIDITY_RTL
        fields["parameters"].update(dreamcast.icache_validity_record(closure.get(source)))
    if gdrom:
        fields["parameters"].update(gdrom_transport="de25-hps-readonly-v1", rtc_power_on_seconds=dreamcast.GDROM_RTC)
    if live_video:
        fields["parameters"]["dreamcast_video"] = "bank-b-rgb565-rgb888-xrgb8888-720p-v3"
    if wip:
        fields["parameters"].pop("diagnostic")
        fields["parameters"].update(core_id="fes.dreamcast", programming_profile="de25-linux-dreamcast-v1",
                                    firmware_transport="de25-hps-boot-v1")
    if native_aica:
        fields["parameters"]["dreamcast_aica"] = ("fabric-arm-boot-board-sdram-v1" if aica_sdram
                                                 else "fabric-arm-boot-bank-b-v1")
    if aica_sdram:
        fields["parameters"]["dreamcast_scanout_reset"] = output_reset.SPLIT_RELEASE
    if aica_audio:
        fields["parameters"]["dreamcast_audio"] = audio.POLICY
    if aica_wave_service:
        if not aica_wet_dsp:
            raise ValueError("AICA wave service requires experimental wet DSP")
        fields["parameters"]["dreamcast_aica_wave_service"] = "experimental-open-dma-v1"
        fields["parameters"]["dreamcast_gdrom_snapshot_storage"] = (
            dreamcast.gdrom_copy_publish.SNAPSHOT_STORAGE if gdrom_copy_publish_storage else dreamcast.GDROM_SNAPSHOT_STORAGE)
    fields["parameters"]["minimal_scanout"] = True
    # The wet sidecar reviews the Dreamcast reset and audio crossings
    # together with its dedicated fitted scanout constraints.
    if wet_wip_profile is None:
        fields["parameters"]["minimal_scanout_cdc_review_policy"] = menu.min_scanout_findings.POLICY
    if aica_wet_dsp:
        fields["parameters"]["dreamcast_aica_wet_dsp"] = "experimental-g2-wet-v1"
    if wip and gdrom and live_video and native_aica and aica_sdram:
        fields["parameters"]["dreamcast_hps_read_fifo"] = cpu_capture.FIFO_POLICY if cpu_hdmi else HPS_READ_FIFO_POLICY
    if gapc_diagnostic:
        if not isinstance(synthesis_entrypoint_sha256, str) or not re.fullmatch(r"[a-f0-9]{64}", synthesis_entrypoint_sha256):
            raise ValueError("GAPC requires an authenticated synthesis entrypoint")
        fields["tools"]["quartus_syn"] = "sha256:" + synthesis_entrypoint_sha256
        if not isinstance(gapc_av_pll_sha256, str) or not re.fullmatch(r"[a-f0-9]{64}", gapc_av_pll_sha256):
            raise ValueError("GAPC requires the pinned archive audio PLL digest")
        fields["parameters"][GAPC_AV_PLL_KEY] = gapc_av_pll_sha256
        if not set(GAPC_PORT_SOURCES) <= closure.keys():
            raise ValueError("GAPC source closure is incomplete")
        fields["parameters"][GAPC_RECORD_KEY] = dreamcast.GAPC_PROFILE
    if wet_wip_profile is not None:
        # The shared MENU builder validates its four standard tool identities.
        # The native PFG executable is additional Dreamcast evidence only.
        fields["tools"]["pfg_native"] = pfg_native_identity
        fields["parameters"][WET_WIP_KEY] = wet_wip_profile
        fields["parameters"]["optimization_technique"] = signoff.WET_OPTIMIZATION_TECHNIQUE
        if lean_telemetry and not jtag_loader and holly_city.soul_combat_source(closure):
            fields["parameters"][holly_city.SOUL_COMBAT_ROUTE_KEY] = holly_city.SOUL_COMBAT_ROUTE_VALUE
            fields["parameters"][SOUL_HOLD_KEY] = True
        fields["parameters"]["dreamcast_hps_io_compatibility"] = signoff.wet_hps_compat.POLICY
        fields["parameters"][DREAMCAST_WET_REVIEW_ROLE_KEY] = DREAMCAST_WET_REVIEW_ROLE_V1
    if not jtag_loader:
        fields["parameters"][LOADER_HOST_KEY] = LOADER_HOST_HPS_ONLY
    if lean_telemetry:
        fields["parameters"][dreamcast.LEAN_TELEMETRY_KEY] = dreamcast.LEAN_TELEMETRY_POLICY
    if no_user_break:
        fields["parameters"][dreamcast.NO_USER_BREAK_KEY] = dreamcast.NO_USER_BREAK_POLICY
    if stub_serial:
        fields["parameters"][dreamcast.STUB_SERIAL_KEY] = dreamcast.STUB_SERIAL_POLICY
    if playable:
        fields["parameters"][signoff.PLAYABLE_KEY] = signoff.PLAYABLE_PROFILE
    fields = with_identities(fields, root=ROOT, policy=DESIGN_V2)
    if playable:
        signoff.record_playable_profile(fields)
    return encode_build_record(fields)


def hps_read_fifo_storage(scanout, directory, *, apply=False):
    project = directory / "project"
    wrapper = checked_file(project, HPS_READ_FIFO_WRAPPER)
    original_path = checked_file(directory, "dreamcast-hps-read-fifo-original.v")
    original = (wrapper if apply else original_path).read_bytes()
    # The generated parent selects the registered 16-entry read queue
    # (447 bits with minimal scanout). Change only the inner FIFO
    # parameter to leave the AXI NI's separate R-channel logic and
    # write queue on their existing paths.
    for path, digest in HPS_READ_FIFO_SOURCE_HASHES.items():
        source = original if path == HPS_READ_FIFO_WRAPPER else checked_file(project, path).read_bytes()
        if hashlib.sha256(source).hexdigest() != digest:
            raise ValueError(f"Dreamcast HPS read FIFO generated source differs: {path}")
    derived = scanout.replace_once(original.decode(), ".USE_MEMORY_BLOCKS   (USE_MEMORY_BLOCKS),",
                                   ".USE_MEMORY_BLOCKS   (1),").encode()
    generation_path = directory / "generation.json"
    generation = json.loads(generation_path.read_text())
    key = "dreamcast_hps_read_fifo"
    receipt = {"policy": HPS_READ_FIFO_POLICY, "instance": "read_rsp_fifo.my_altera_avalon_sc_fifo_rd",
               "path": HPS_READ_FIFO_WRAPPER, "source_sha256": HPS_READ_FIFO_SOURCE_HASHES,
               "compiled_sha256": hashlib.sha256(derived).hexdigest()}
    if apply:
        if key in generation:
            raise ValueError("Dreamcast HPS read FIFO already selected")
        with original_path.open("xb") as output:
            output.write(original)
        wrapper.write_bytes(derived)
        generation[key] = receipt
        generation_path.write_text(json.dumps(generation, indent=2, sort_keys=True) + "\n")
    elif wrapper.read_bytes() != derived or generation.get(key) != receipt:
        raise ValueError("Dreamcast HPS read FIFO source or generation receipt differs")


def integrate_gdrom(scanout, hps, project, top, media, *, cpu_hdmi=False):
    path = project / "integrate-mailbox.tcl"
    for name in ("fes_dreamcast_gdrom_port.v", "fes_dreamcast_gdrom_port_hw.tcl"):
        shutil.copyfile(dreamcast.HERE / name, project / "fes_mailbox" / name)
    child = (dreamcast.HERE / "gdrom-integrate.tcl").read_text()
    if cpu_hdmi:
        child = scanout.replace_once(child, "baseAddress 0x10400", "baseAddress 0x10440")
    script = scanout.replace_once(path.read_text(), "save_system $peripheral_system\n\n# Refresh",
                                  child + "\nsave_system $peripheral_system\n\n# Refresh")
    parent = """
add_instance fes_gdrom_top_clock altera_clock_bridge 19.2.0
set_instance_parameter_value fes_gdrom_top_clock EXPLICIT_CLOCK_RATE 100000000
add_instance fes_gdrom_top_reset altera_reset_bridge 19.2.0
set_instance_parameter_value fes_gdrom_top_reset ACTIVE_LOW_RESET 1
# The sidecar fabric_reset output already releases on its Holly clock.
set_instance_parameter_value fes_gdrom_top_reset SYNCHRONOUS_EDGES deassert
set_instance_parameter_value fes_gdrom_top_reset O_SYNCHRONOUS_EDGES deassert
set_instance_parameter_value fes_gdrom_top_reset NUM_RESET_OUTPUTS 1
set_instance_parameter_value fes_gdrom_top_reset USE_RESET_REQUEST 0
add_connection fes_gdrom_top_clock.out_clk fes_gdrom_top_reset.clk
add_connection fes_gdrom_top_clock.out_clk subsys_periph.fes_gdrom_clk
add_connection fes_gdrom_top_reset.out_reset subsys_periph.fes_gdrom_reset
add_interface fes_gdrom_clk clock sink
set_interface_property fes_gdrom_clk EXPORT_OF fes_gdrom_top_clock.in_clk
add_interface fes_gdrom_reset reset sink
set_interface_property fes_gdrom_reset EXPORT_OF fes_gdrom_top_reset.in_reset
add_interface fes_gdrom_media conduit end
set_interface_property fes_gdrom_media EXPORT_OF subsys_periph.fes_gdrom_media
"""
    anchor = "save_system " + hps.tcl_word(project / "qsys_top.qsys") + "\n"
    path.write_text(scanout.replace_once(script, anchor, parent + anchor))

    nets = "".join(dreamcast.wire(name, spec) for name, spec in media.items())
    ports = {f"fes_gdrom_media_{name.removeprefix('gdrom_')}": name
             for name in media if name not in ("gdrom_clk", "gdrom_reset_n")}
    ports.update(fes_gdrom_clk_clk="gdrom_clk", fes_gdrom_reset_reset_n="gdrom_reset_n")
    connection = "".join(f"    .{port}({net}),\n" for port, net in ports.items())
    return scanout.replace_once(top, "qsys_top soc_inst (\n", nets + "qsys_top soc_inst (\n" + connection)


def verify_gdrom_route(project, hps, *, cpu_hdmi=False):
    sopc = ET.parse(project / "qsys_top/qsys_top.sopcinfo")
    gdrom_offset = 0x10440 if cpu_hdmi else 0x10400
    for master, slave, offset in (
            ("subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_gdrom_cdc.s0", gdrom_offset),
            ("subsys_periph_fes_gdrom_cdc.m0", "subsys_periph_fes_gdrom_port.avs", 0)):
        routes = [c for c in sopc.findall("connection") if c.get("end") == slave]
        if (len(routes) != 1 or routes[0].get("kind") != "avalon" or routes[0].get("start") != master or
                int(routes[0].findtext("parameter[@name='baseAddress']/value") or "-1", 0) != offset):
            raise ValueError("Dreamcast GD-ROM LW bridge route differs")
    master = "subsys_periph_fes_scanout.avm"
    window = "subsys_periph_fes_win_cdc.m0" if cpu_hdmi else None
    handoff = hps.verify_scanout_memory_handoff(project, window, scanout_master=master)
    regions = [r for r in handoff["peripheral_slave_map"] if r["base"] == gdrom_offset]
    if (len(regions) != 1 or regions[0]["name"] != "subsys_periph.fes_gdrom_port.avs" or
            regions[0]["span"] != 64):
        raise ValueError("Dreamcast GD-ROM HPS-visible range differs")
    top = (project / "qsys_top/synth/qsys_top.v").read_text()
    periph = instance_ports(top, "subsys_periph")
    if (periph.get("fes_scanout_pixel_reset_reset_n") != "~rst_controller_001_reset_out_reset" or
            periph.get("fes_scanout_system_reset_reset_n") != "~rst_controller_002_reset_out_reset" or
            periph.get("fes_gdrom_reset_reset_n") != "fes_gdrom_top_reset_out_reset_reset"):
        raise ValueError("Dreamcast GD-ROM changed the generated reset controller bindings")
    child = (project / "peripheral_subsys/peripheral_subsys/synth/peripheral_subsys.v").read_text()
    bridge = instance_ports(child, "fes_gdrom_cdc")
    port = instance_ports(child, "fes_gdrom_port")
    signals = ("address", "read", "write", "byteenable", "writedata", "readdata", "readdatavalid",
               "writeresponsevalid", "waitrequest", "response", "burstcount", "debugaccess")
    if any(not port.get(name) or port[name] != bridge.get("m0_" + name) for name in signals):
        raise ValueError("Dreamcast GD-ROM endpoint must attach directly to the clock bridge")


def holly_reciprocal_qsf(local_qsf, shell_qsf, *, selected):
    """Carry the reviewed sampler selector across the managed QSF merge."""
    macro = dreamcast.HOLLY_RECIPROCAL_MACRO
    name = macro.partition("VERILOG_MACRO ")[2].partition("=")[0]
    expected = [macro] if selected else []
    if [line for line in local_qsf.splitlines() if name in line] != expected or name in shell_qsf:
        raise ValueError("unexpected managed Dreamcast Holly reciprocal macro")
    return expected


def holly_gouraud_qsf(local_qsf, shell_qsf, *, selected):
    """Preserve exactly the diagnostic Gouraud marker and reject shell injection."""
    macro = dreamcast.HOLLY_GOURAUD_MACRO
    name = macro.partition("VERILOG_MACRO ")[2].partition("=")[0]
    expected = [macro] if selected else []
    if [line for line in local_qsf.splitlines() if name in line] != expected or name in shell_qsf:
        raise ValueError("unexpected managed Dreamcast Holly Gouraud macro")
    return expected


def verify_holly_reciprocal_inputs(project, fields, *, staged_qsf=None, previous_qsf=None):
    """Bind the compiled sampler, project and CWD-relative ROM to the design record."""
    key = "holly_stream_reciprocal"
    rtl = dreamcast.HOLLY_SAMPLER_RTL
    rom = dreamcast.HOLLY_RECIPROCAL_ROM
    source_prefix = "cores/fes-common/rtl/holly/"
    local = project / "dreamcast"
    receipt = json.loads((project.parent / "inputs.json").read_text())["dreamcast"]
    board = receipt["board_inputs"]
    policy = fields["parameters"].get(key)
    if policy not in (None, dreamcast.HOLLY_RECIPROCAL_POLICY):
        raise ValueError("unknown managed Dreamcast Holly reciprocal identity")
    selected = policy is not None
    for data in (fields["parameters"], receipt, board):
        if data.get(key) != policy or (key in data) != selected:
            raise ValueError("mismatched managed Dreamcast Holly reciprocal identity")

    gouraud = dreamcast.holly_gouraud
    params = fields["parameters"]
    gouraud_policy = params.get(gouraud.KEY)
    gouraud_selected = gouraud_policy is not None
    if gouraud_selected and (not selected or gouraud_policy != dreamcast.HOLLY_GOURAUD_POLICY):
        raise ValueError("unexpected managed Dreamcast Holly Gouraud identity")
    for data in (params, receipt, board):
        if (data.get(gouraud.KEY) != gouraud_policy or
                (gouraud.KEY in data) != gouraud_selected):
            raise ValueError("mismatched managed Dreamcast Holly Gouraud identity")

    city_selected = holly_city.KEY in params
    if city_selected and not gouraud_selected:
        raise ValueError("City Escape sampler requires the exact Gouraud source")
    if not city_selected and any(holly_city.KEY in data for data in (receipt, board)):
        raise ValueError("unselected staged City Escape sources")
    city_hashes = holly_city.verify_stage(
        project, fields, receipt,
        **({"hps_only_loader": True} if signoff.record_hps_only_loader(fields) else {})) if city_selected else {}
    def read(path):
        if not path.is_file() or path.is_symlink():
            raise ValueError("missing or linked managed Dreamcast Holly reciprocal input: " + str(path))
        return path.read_bytes()

    local_qsf_name = dreamcast.PROJECT + ".qsf"
    local_qsf = read(local / local_qsf_name)
    combined_qsf = read(project / "golden_top.qsf")
    for data, prefix in ((local_qsf, ""), (combined_qsf, "dreamcast/")):
        qsf = data.decode()
        holly_reciprocal_qsf(qsf, "", selected=selected)
        holly_gouraud_qsf(qsf, "", selected=gouraud_selected)
        holly_city.city_assignments(qsf, "", selected=city_selected)
        expected = "set_global_assignment -name SYSTEMVERILOG_FILE " + prefix + rtl
        if [line for line in qsf.splitlines() if rtl in line] != [expected]:
            raise ValueError("unexpected managed Dreamcast Holly sampler assignment")
    sampler_sha = hashlib.sha256(read(local / rtl)).hexdigest()
    sources = fields["source_inputs"]
    city_sha = (holly_city.burst_sampler(sources)[1] if params.get(holly_city.BURST_KEY) == holly_city.BURST_POLICY
                else holly_city.SAMPLER_SHA256)
    stock_sha = sources.get(source_prefix + rtl)
    derived_key = "holly_stream_reciprocal_sampler_sha256"
    derive = dreamcast.holly_reciprocal
    if sampler_sha != board["source_sha256"].get(rtl):
        raise ValueError("managed Dreamcast Holly sampler differs from staged receipt")
    if selected:
        if (stock_sha != derive.STOCK_SHA256 or fields["parameters"].get(derived_key) != derive.SAMPLER_SHA256 or
                sampler_sha != (city_sha if city_selected else
                                gouraud.SAMPLER_SHA256 if gouraud_selected else derive.SAMPLER_SHA256)):
            raise ValueError("managed Dreamcast Holly reciprocal sampler differs from reviewed derivation")
        for name in derive.SOURCES:
            if sources.get(BOARD + "dreamcast/" + name) != hashlib.sha256(read(dreamcast.HERE / name)).hexdigest():
                raise ValueError("managed Dreamcast Holly reciprocal derivation differs from canonical input: " + name)
    elif sampler_sha != stock_sha or derived_key in fields["parameters"]:
        raise ValueError("managed Dreamcast stock Holly sampler differs from canonical input")
    color = dreamcast.HOLLY_GOURAUD_ROM
    color_paths = (local / color, project / color)
    gouraud_hashes = {}
    if gouraud_selected:
        if params.get(gouraud.OUTPUT_KEY) != gouraud.SAMPLER_SHA256:
            raise ValueError("unexpected managed Dreamcast Holly Gouraud derivation identity")
        for name in gouraud.SOURCES:
            if sources.get(BOARD + "dreamcast/" + name) != hashlib.sha256(read(dreamcast.HERE / name)).hexdigest():
                raise ValueError("managed Dreamcast Holly Gouraud derivation differs from canonical input: " + name)
        if receipt.get(gouraud.ROM_PATH_KEY) != color:
            raise ValueError("unexpected managed Dreamcast Holly Gouraud ROM path")
        if (sources.get(source_prefix + color) != gouraud.ROM_SHA256 or
                board["source_sha256"].get(color) != gouraud.ROM_SHA256 or
                any(hashlib.sha256(read(path)).hexdigest() != gouraud.ROM_SHA256 for path in color_paths)):
            raise ValueError("managed Dreamcast Holly Gouraud ROM differs from canonical input")
        gouraud_hashes = {f"dreamcast/{color}": gouraud.ROM_SHA256, color: gouraud.ROM_SHA256}
    elif (gouraud.OUTPUT_KEY in params or gouraud.ROM_PATH_KEY in receipt or
          source_prefix + color in sources or color in board["source_sha256"] or
          any(path.exists() or path.is_symlink() for path in color_paths)):
        raise ValueError("unselected managed Dreamcast Holly Gouraud input")
    if not selected:
        if (source_prefix + rom in sources or rom in board["source_sha256"] or
                "holly_stream_reciprocal_rom_path" in receipt or
                any(path.exists() or path.is_symlink() for path in (local / rom, project / rom))):
            raise ValueError("unselected managed Dreamcast Holly reciprocal ROM")
        return {}

    if receipt.get("holly_stream_reciprocal_rom_path") != rom:
        raise ValueError("unexpected managed Dreamcast Holly reciprocal ROM path")
    rom_sha = hashlib.sha256(read(project / rom)).hexdigest()
    if (rom_sha != derive.ROM_SHA256 or rom_sha != sources.get(source_prefix + rom) or
            rom_sha != board["source_sha256"].get(rom) or
            rom_sha != hashlib.sha256(read(local / rom)).hexdigest()):
        raise ValueError("managed Dreamcast Holly reciprocal ROM differs from canonical input")

    initial_qsf = combined_qsf if staged_qsf is None else staged_qsf
    initial_sha = hashlib.sha256(initial_qsf).hexdigest()
    local_sha = hashlib.sha256(local_qsf).hexdigest()
    if initial_sha != receipt.get("qsf_sha256") or local_sha != board["source_sha256"].get(local_qsf_name):
        raise ValueError("managed Dreamcast Holly reciprocal staged QSF digest changed")
    gapc_native_qsf(initial_qsf, combined_qsf, previous=previous_qsf,
                    cpu_hdmi=params.get(cpu_capture.KEY) == cpu_capture.POLICY,
                    playable=signoff.PLAYABLE_KEY in params)
    return {f"dreamcast/{rtl}": sampler_sha, f"dreamcast/{rom}": rom_sha, rom: rom_sha,
            "staged_golden_top.qsf": initial_sha, f"dreamcast/{local_qsf_name}": local_sha,
            **gouraud_hashes, **city_hashes}


def mmu_cam_qsf(local_qsf, shell_qsf, *, selected):
    """Carry the reviewed MMU storage selector across the managed QSF merge."""
    macro = dreamcast.MMU_CAM_MACRO
    macro_name = macro.partition("VERILOG_MACRO ")[2].partition("=")[0]
    expected = [macro] if selected else []
    if [line for line in local_qsf.splitlines() if macro_name in line] != expected or macro_name in shell_qsf:
        raise ValueError("unexpected managed Dreamcast MMU CAM macro")
    return expected


def mmu_off_qsf(local_qsf, shell_qsf, *, selected):
    macro = dreamcast.MMU_OFF_MACRO
    name = macro.partition("VERILOG_MACRO ")[2].partition("=")[0]
    expected = [macro] if selected else []
    if [line for line in local_qsf.splitlines() if name in line] != expected or name in shell_qsf:
        raise ValueError("unexpected managed Dreamcast MMU-off macro")
    return expected


def verify_mmu_cam_inputs(project, fields):
    """Verify which storage implementation and RTL byte stream enter Quartus."""
    rtl_name = dreamcast.MMU_CAM_RTL
    source_path = "cores/fes-common/rtl/sh4/" + rtl_name
    local = project / "dreamcast"
    receipt = json.loads((project.parent / "inputs.json").read_text())["dreamcast"]
    board = receipt["board_inputs"]
    policy = fields["parameters"].get("sh4_mmu_cam_storage")
    if policy not in (None, dreamcast.MMU_CAM_POLICY):
        raise ValueError("unknown managed Dreamcast MMU CAM storage identity")
    selected = policy is not None
    translation = fields["parameters"].get(dreamcast.MMU_OFF_KEY)
    if translation not in (None, dreamcast.MMU_OFF_POLICY) or (selected and translation is not None):
        raise ValueError("unknown or conflicting Dreamcast MMU translation selection")
    for parameters in (fields["parameters"], receipt, board):
        if (parameters.get(dreamcast.MMU_OFF_KEY) != translation or
                (dreamcast.MMU_OFF_KEY in parameters) != (translation is not None)):
            raise ValueError("mismatched managed Dreamcast MMU translation identity")
        if (parameters.get("sh4_mmu_cam_storage") != policy or
                ("sh4_mmu_cam_storage" in parameters) != selected):
            raise ValueError("mismatched managed Dreamcast MMU CAM storage identity")

    for path, prefix in ((local / (dreamcast.PROJECT + ".qsf"), ""), (project / "golden_top.qsf", "dreamcast/")):
        qsf = path.read_text()
        mmu_cam_qsf(qsf, "", selected=selected)
        mmu_off_qsf(qsf, "", selected=translation is not None)
        expected = "set_global_assignment -name SYSTEMVERILOG_FILE " + prefix + rtl_name
        if [line for line in qsf.splitlines() if rtl_name in line] != [expected]:
            raise ValueError("unexpected managed Dreamcast MMU CAM source assignment")
    rtl = local / rtl_name
    if not rtl.is_file() or rtl.is_symlink():
        raise ValueError("missing or linked managed Dreamcast MMU CAM source")
    digest = menu.sha(rtl)
    if digest != fields["source_inputs"].get(source_path) or digest != board["source_sha256"].get(rtl_name):
        raise ValueError("managed Dreamcast MMU CAM source differs from canonical input")
    if translation is not None:
        cpu = project / "dreamcast/fes_sh4.sv"
        cpu_digest = fields["source_inputs"].get("cores/fes-common/rtl/sh4/fes_sh4.sv")
        if (not cpu.is_file() or cpu.is_symlink() or menu.sha(cpu) != cpu_digest or
                board["source_sha256"].get(cpu.name) != cpu_digest):
            raise ValueError("managed Dreamcast MMU-off CPU source differs from canonical input")
    return digest


def icache_validity_qsf(local_qsf, shell_qsf, *, selected):
    macro = dreamcast.ICACHE_VALIDITY_MACRO
    name = macro.partition("VERILOG_MACRO ")[2].partition("=")[0]
    expected = [macro] if selected else []
    if [line for line in local_qsf.splitlines() if name in line] != expected or name in shell_qsf:
        raise ValueError("unexpected managed Dreamcast I-cache validity macro")
    return expected


def verify_icache_validity_inputs(project, fields, *, staged_qsf=None, previous_qsf=None):
    """Check I-cache selector, exact compiled source, and optional native QSF transition."""
    project = Path(project)
    local = project / "dreamcast"
    rtl = dreamcast.ICACHE_VALIDITY_RTL
    source = "cores/fes-common/rtl/sh4/" + rtl
    keys = {dreamcast.ICACHE_VALIDITY_KEY, dreamcast.ICACHE_VALIDITY_SHA_KEY}

    def blob(path):
        if not path.is_file() or path.is_symlink() or path.resolve() != path.absolute():
            raise ValueError("missing or linked Dreamcast I-cache validity input: " + str(path))
        return path.read_bytes()

    parameters = fields["parameters"]
    inputs = json.loads(blob(project.parent / "inputs.json"))
    receipt = inputs["dreamcast"]
    board = receipt["board_inputs"]
    selected = dreamcast.ICACHE_VALIDITY_KEY in parameters
    identity = receipt.get("icache_validity_build_id")
    if identity is not None and (not selected or identity != build_identity(encode_build_record(fields)) or
                                 inputs["scanout"].get("build_id") != identity):
        raise ValueError("managed Dreamcast I-cache staged BUILD_ID differs from canonical synthesis identity")
    digest = hashlib.sha256(blob(local / rtl)).hexdigest()
    marker = dreamcast.icache_validity_record(digest) if selected else {}
    for location in (parameters, receipt, board):
        if {key: location[key] for key in keys & location.keys()} != marker:
            raise ValueError("mismatched managed Dreamcast I-cache validity identity")
    if digest != fields["source_inputs"].get(source) or digest != board["source_sha256"].get(rtl):
        raise ValueError("managed Dreamcast I-cache source differs from canonical input")

    name = dreamcast.PROJECT + ".qsf"
    local_qsf = blob(local / name)
    combined_qsf = blob(project / "golden_top.qsf")
    if hashlib.sha256(local_qsf).hexdigest() != board["source_sha256"].get(name):
        raise ValueError("managed Dreamcast I-cache local QSF differs from staged input")
    for data, prefix in ((local_qsf, ""), (combined_qsf, "dreamcast/")):
        qsf = data.decode()
        icache_validity_qsf(qsf, "", selected=selected)
        expected = "set_global_assignment -name SYSTEMVERILOG_FILE " + prefix + rtl
        if [line for line in qsf.splitlines() if rtl in line] != [expected]:
            raise ValueError("unexpected managed Dreamcast I-cache source assignment")
    if staged_qsf is not None:
        if hashlib.sha256(staged_qsf).hexdigest() != receipt.get("qsf_sha256"):
            raise ValueError("managed Dreamcast I-cache staged QSF digest changed")
        gapc_native_qsf(staged_qsf, combined_qsf, previous=previous_qsf,
                        cpu_hdmi=parameters.get(cpu_capture.KEY) == cpu_capture.POLICY,
                        playable=signoff.PLAYABLE_KEY in parameters)
    elif previous_qsf is not None:
        raise ValueError("I-cache native QSF verification requires the staged QSF")
    return digest


def gdrom_snapshot_qsf(local_qsf, shell_qsf, *, selected):
    """Carry the only reviewed diagnostic macro across the managed QSF merge."""
    macro = dreamcast.GDROM_SNAPSHOT_MACRO
    macro_name = macro.partition("VERILOG_MACRO ")[2].partition("=")[0]
    local = [line for line in local_qsf.splitlines() if macro_name in line]
    if local != ([macro] if selected else []) or macro_name in shell_qsf:
        raise ValueError("unexpected Dreamcast GD-ROM profile storage macro")
    return local


def gdrom_copy_publish_qsf(local_qsf, shell_qsf, *, selected):
    macro = dreamcast.gdrom_copy_publish.MACRO
    name = macro.partition("VERILOG_MACRO ")[2].partition("=")[0]
    expected = [macro] if selected else []
    if [line for line in local_qsf.splitlines() if name in line] != expected or name in shell_qsf:
        raise ValueError("unexpected managed Dreamcast GD-ROM copy-on-publish macro")
    return expected


def verify_gdrom_copy_publish_inputs(project, fields, *, staged_qsf=None, previous_qsf=None):
    """Bind the compiled derived endpoint, hard bank wrapper, and staged assignment."""
    copy_publish = dreamcast.gdrom_copy_publish
    params = fields["parameters"]
    src = fields["source_inputs"]
    prefix = BOARD + "dreamcast/"
    local = project / "dreamcast"
    receipt = json.loads((project.parent / "inputs.json").read_text())["dreamcast"]
    board = receipt["board_inputs"]
    selected = copy_publish.KEY in params
    if not selected:
        if (copy_publish.RECORD_KEYS & receipt.keys() or copy_publish.OUTPUT_KEY in params or
                copy_publish.RECORD_KEYS & board.keys()):
            raise ValueError("unselected managed Dreamcast GD-ROM copy-on-publish identity")
    elif (params.get(copy_publish.KEY) != copy_publish.POLICY or
            params.get(copy_publish.OUTPUT_KEY) != copy_publish.OUTPUT_SHA256 or
            params.get("dreamcast_gdrom_snapshot_storage") != copy_publish.SNAPSHOT_STORAGE or
            receipt.get("gdrom_snapshot_storage") != copy_publish.SNAPSHOT_STORAGE or
            receipt.get(copy_publish.KEY) != copy_publish.POLICY or
            receipt.get(copy_publish.OUTPUT_KEY) != copy_publish.OUTPUT_SHA256 or
            board.get(copy_publish.KEY) != copy_publish.POLICY or
            src.get(prefix + copy_publish.RTL) != copy_publish.RAW_SHA256):
        raise ValueError("wrong managed Dreamcast GD-ROM copy-on-publish identity")

    def read(path):
        if not path.is_file() or path.is_symlink():
            raise ValueError("missing or linked GD-ROM copy-on-publish input: " + str(path))
        return path.read_bytes()

    def sha(data):
        return hashlib.sha256(data).hexdigest()

    local_qsf_name = dreamcast.PROJECT + ".qsf"
    local_qsf = read(local / local_qsf_name)
    combined_qsf = read(project / "golden_top.qsf")
    for data, assignment_prefix in ((local_qsf, ""), (combined_qsf, "dreamcast/")):
        qsf = data.decode()
        gdrom_copy_publish_qsf(qsf, "", selected=selected)
        if selected:
            gdrom_snapshot_qsf(qsf, "", selected=True)
            for name in (copy_publish.RTL, dreamcast.GDROM_SNAPSHOT_RTL):
                expected = "set_global_assignment -name SYSTEMVERILOG_FILE " + assignment_prefix + name
                if [line for line in qsf.splitlines() if name in line] != [expected]:
                    raise ValueError("unexpected managed Dreamcast GD-ROM assignment: " + name)
    if not selected:
        rtl = local / copy_publish.RTL
        if rtl.is_file() and sha(read(rtl)) == copy_publish.OUTPUT_SHA256:
            raise ValueError("unselected managed Dreamcast derived GD-ROM source")
        return {}

    for name in copy_publish.SOURCES:
        if sha(read(dreamcast.HERE / name)) != src.get(prefix + name):
            raise ValueError("managed Dreamcast GD-ROM derivation differs from captured source")
    hashes = {}
    for name, pin in ((copy_publish.RTL, copy_publish.OUTPUT_SHA256),
                      (dreamcast.GDROM_SNAPSHOT_RTL, src.get(prefix + dreamcast.GDROM_SNAPSHOT_RTL))):
        digest = sha(read(local / name))
        if digest != pin or digest != board["source_sha256"].get(name):
            raise ValueError("managed Dreamcast GD-ROM compiled input differs from reviewed bytes: " + name)
        hashes[f"dreamcast/{name}"] = digest
    initial_qsf = combined_qsf if staged_qsf is None else staged_qsf
    initial_sha = sha(initial_qsf)
    local_sha = sha(local_qsf)
    if initial_sha != receipt.get("qsf_sha256") or local_sha != board["source_sha256"].get(local_qsf_name):
        raise ValueError("managed Dreamcast GD-ROM staged QSF digest changed")
    gapc_native_qsf(initial_qsf, combined_qsf, previous=previous_qsf)
    return {**hashes, "staged_golden_top.qsf": initial_sha, f"dreamcast/{local_qsf_name}": local_sha}


def verify_aica_live_trace_inputs(project, fields, *, staged_qsf=None, previous_qsf=None, build_id=None):
    """Check selected staged bytes, existing snapshot assignments, and QSF phases."""
    trace = dreamcast.aica_live_trace
    params = fields["parameters"]
    src = fields["source_inputs"]
    prefix = BOARD + "dreamcast/"
    local = project / "dreamcast"
    receipt = json.loads((project.parent / "inputs.json").read_text())
    dc = receipt["dreamcast"]
    board = dc["board_inputs"]
    expected = trace.record_fields()
    def read(path):
        if not path.is_file() or path.is_symlink():
            raise ValueError("missing or linked AICA live trace input: " + str(path))
        return path.read_bytes()
    def digest(raw):
        return hashlib.sha256(raw).hexdigest()

    if not trace.RECORD_KEYS & params.keys():
        if (trace.RECORD_KEYS & (dc.keys() | board.keys()) or
                "aica_live_trace_build_id" in dc or
                digest(read(local / trace.RTL)) != trace.RAW_SHA256):
            raise ValueError("unselected AICA live trace identity or source differs")
        return {}
    if (any(m.get(k) != h for m in (params, dc, board) for k, h in expected.items()) or
            params.get("dreamcast_gdrom_snapshot_storage") != dreamcast.GDROM_SNAPSHOT_STORAGE or
            dc.get("gdrom_snapshot_storage") != dreamcast.GDROM_SNAPSHOT_STORAGE):
        raise ValueError("wrong AICA live trace diagnostic identity")
    if (build_id is not None and (dc.get("aica_live_trace_build_id") != build_id or
            receipt["scanout"].get("build_id") != build_id)):
        raise ValueError("wrong AICA live trace synthesis BUILD_ID")
    for n, h in ((trace.RTL, trace.RAW_SHA256), (dreamcast.GDROM_SNAPSHOT_RTL, trace.WRAPPER_SHA256),
                 (trace.DERIVATION, src.get(prefix + trace.DERIVATION))):
        if digest(read(dreamcast.HERE / n)) != h or src.get(prefix + n) != h:
            raise ValueError("AICA live trace canonical input differs: " + n)

    qsf_name = dreamcast.PROJECT + ".qsf"
    local_qsf = read(local / qsf_name)
    actual = read(project / "golden_top.qsf")
    initial = actual if staged_qsf is None else staged_qsf
    if (digest(initial) != dc.get("qsf_sha256") or
            digest(local_qsf) != board["source_sha256"].get(qsf_name)):
        raise ValueError("AICA live trace QSF staging digest changed")
    for qsf, component_prefix in ((local_qsf.decode(), ""), (actual.decode(), "dreamcast/")):
        gdrom_snapshot_qsf(qsf, "", selected=True)
        for name in (trace.RTL, dreamcast.GDROM_SNAPSHOT_RTL):
            expected_line = "set_global_assignment -name SYSTEMVERILOG_FILE " + component_prefix + name
            if [line for line in qsf.splitlines() if name in line] != [expected_line]:
                raise ValueError("unexpected AICA live trace project assignment: " + name)
    gapc_native_qsf(initial, actual, previous=previous_qsf)
    compiled = {}
    for n, h in ((trace.RTL, trace.OUTPUT_SHA256), (dreamcast.GDROM_SNAPSHOT_RTL, trace.WRAPPER_SHA256)):
        if digest(read(local / n)) != h or board["source_sha256"].get(n) != h:
            raise ValueError("AICA live trace compiled input differs: " + n)
        compiled["dreamcast/" + n] = h
    return {**compiled, "staged_golden_top.qsf": digest(initial), "dreamcast/" + qsf_name: digest(local_qsf)}


def lean_telemetry_qsf(local_qsf, shell_qsf, *, selected):
    macro = dreamcast.LEAN_TELEMETRY_MACRO
    name = macro.partition("VERILOG_MACRO ")[2].partition("=")[0]
    local = [line for line in local_qsf.splitlines() if name in line]
    if local != ([macro] if selected else []) or name in shell_qsf:
        raise ValueError("unexpected Dreamcast lean telemetry macro")
    return local


def verify_lean_telemetry_inputs(project, fields):
    """Bind the lean GD-ROM selection to the record, both receipts and both QSFs."""
    key, policy = dreamcast.LEAN_TELEMETRY_KEY, dreamcast.LEAN_TELEMETRY_POLICY
    receipt = json.loads((project.parent / "inputs.json").read_text())["dreamcast"]
    selected = key in fields["parameters"]
    marker = {key: policy} if selected else {}
    for location in (fields["parameters"], receipt, receipt["board_inputs"]):
        if {name: location[name] for name in location.keys() & {key}} != marker:
            raise ValueError("mismatched managed Dreamcast lean telemetry identity")
    for path in (project / "dreamcast" / (dreamcast.PROJECT + ".qsf"), project / "golden_top.qsf"):
        if not path.is_file() or path.is_symlink():
            raise ValueError("missing or linked lean telemetry QSF: " + str(path))
        lean_telemetry_qsf(path.read_text(), "", selected=selected)
    return selected


def no_user_break_qsf(local_qsf, shell_qsf, *, selected):
    macro = dreamcast.NO_USER_BREAK_MACRO
    name = macro.partition("VERILOG_MACRO ")[2].partition("=")[0]
    local = [line for line in local_qsf.splitlines() if name in line]
    if local != ([macro] if selected else []) or name in shell_qsf:
        raise ValueError("unexpected Dreamcast no user break macro")
    return local


def verify_no_user_break_inputs(project, fields):
    """Bind the register-only user break selection to the record, both receipts and both QSFs."""
    key, policy = dreamcast.NO_USER_BREAK_KEY, dreamcast.NO_USER_BREAK_POLICY
    receipt = json.loads((project.parent / "inputs.json").read_text())["dreamcast"]
    selected = key in fields["parameters"]
    marker = {key: policy} if selected else {}
    for location in (fields["parameters"], receipt, receipt["board_inputs"]):
        if {name: location[name] for name in location.keys() & {key}} != marker:
            raise ValueError("mismatched managed Dreamcast no user break identity")
    for path in (project / "dreamcast" / (dreamcast.PROJECT + ".qsf"), project / "golden_top.qsf"):
        if not path.is_file() or path.is_symlink():
            raise ValueError("missing or linked no user break QSF: " + str(path))
        no_user_break_qsf(path.read_text(), "", selected=selected)
    return selected


def stub_serial_qsf(local_qsf, shell_qsf, *, selected):
    macro = dreamcast.STUB_SERIAL_MACRO
    name = macro.partition("VERILOG_MACRO ")[2].partition("=")[0]
    local = [line for line in local_qsf.splitlines() if name in line]
    if local != ([macro] if selected else []) or name in shell_qsf:
        raise ValueError("unexpected Dreamcast serial stub macro")
    return local


def verify_stub_serial_inputs(project, fields):
    """Bind the serial stub selection to the record, both receipts and both QSFs."""
    key, policy = dreamcast.STUB_SERIAL_KEY, dreamcast.STUB_SERIAL_POLICY
    receipt = json.loads((project.parent / "inputs.json").read_text())["dreamcast"]
    selected = key in fields["parameters"]
    marker = {key: policy} if selected else {}
    for location in (fields["parameters"], receipt, receipt["board_inputs"]):
        if {name: location[name] for name in location.keys() & {key}} != marker:
            raise ValueError("mismatched managed Dreamcast serial stub identity")
    for path in (project / "dreamcast" / (dreamcast.PROJECT + ".qsf"), project / "golden_top.qsf"):
        if not path.is_file() or path.is_symlink():
            raise ValueError("missing or linked serial stub QSF: " + str(path))
        stub_serial_qsf(path.read_text(), "", selected=selected)
    return selected


def gapc_qsf(local_qsf, shell_qsf, *, selected):
    gapc_macro = dreamcast.GAPC_MACRO
    gapc_macro_name = gapc_macro.partition("VERILOG_MACRO ")[2].partition("=")[0]
    gapc_lines = [line for line in local_qsf.splitlines() if gapc_macro_name in line]
    if gapc_lines != ([gapc_macro] if selected else []) or gapc_macro_name in shell_qsf:
        raise ValueError("unexpected Dreamcast GAPC macro")
    return gapc_lines



def gapc_native_qsf(staged, actual, *, previous=None, cpu_hdmi=False, playable=False):
    """Admit only the observed, monotonic native rewrite of an exact staged QSF."""
    selected_ips = GAPC_NATIVE_IP
    if cpu_hdmi:
        index = next(i for i, line in enumerate(selected_ips) if line.endswith("/qsys_top_fes_scanout_top_reset.ip"))
        selected_ips = (*selected_ips[:index], CAPTURE_BRIDGE_IP, *selected_ips[index:])
    lines = staged.decode().split("\n")
    if lines[-1] != "":
        raise ValueError("GAPC initial QSF lacks its staged line terminator")
    lines.pop()
    if (lines.count(GAPC_NATIVE_LAST) != 1 or lines.count(GAPC_NATIVE_OLD_OPT) != 1 or
            set(lines) & set((*GAPC_NATIVE_OPT, *GAPC_NATIVE_IP, CAPTURE_BRIDGE_IP))):
        raise ValueError("unexpected GAPC initial QSF normalization inputs")

    def reviewed_delta(native):
        after = native.decode().split("\n")
        if after[-1] != "":
            raise ValueError("unexpected native GAPC QSF change")
        after.pop()
        last_removed = GAPC_NATIVE_LAST not in after
        opt_normalized = GAPC_NATIVE_OLD_OPT not in after
        ip_files = tuple(line for line in selected_ips if line in after)
        removed = ({GAPC_NATIVE_LAST} if last_removed else set()) | (
            {GAPC_NATIVE_OLD_OPT} if opt_normalized else set())
        expected = [line for line in lines if line not in removed]
        if opt_normalized:
            expected.extend(GAPC_NATIVE_OPT)
        expected.extend(ip_files)
        if after != expected:
            raise ValueError("unexpected native GAPC QSF change")
        return last_removed, opt_normalized, ip_files

    # For the burst profile the producer groups the exact original block
    # after native IP generation. Match both whole-file identities and still
    # check every byte of the Quartus delta against the original selection.
    block, staged_hash, fitted_hash = burst_assignments(playable)
    if playable and not (cpu_hdmi and staged.endswith(block)):
        raise ValueError("missing playable Dreamcast assignments")
    if staged.endswith(block) and cpu_hdmi:
        if hashlib.sha256(staged).hexdigest() != staged_hash:
            raise ValueError("unexpected staged burst QSF")
        if actual != staged:
            if hashlib.sha256(actual).hexdigest() != fitted_hash:
                raise ValueError("unexpected burst QSF after native generation")
            lines = lines[:-len(block.splitlines())]
            actual = actual.removesuffix(block)
            if previous is not None:
                if hashlib.sha256(previous).hexdigest() != fitted_hash:
                    raise ValueError("unexpected pre-synthesis burst QSF")
                previous = previous.removesuffix(block)
    last, opt, files = reviewed_delta(actual)
    if previous is not None:
        old_last, old_opt, old_files = reviewed_delta(previous)
        if (old_last and not last) or (old_opt and not opt) or not set(old_files) <= set(files):
            raise ValueError("native GAPC QSF normalization regressed")


BURST_STAGED_QSF = "c9e22ab55a8728c104d08c1b9089ddc42522f4d0dc4f1065454597166324bc29"
BURST_FITTED_QSF = "3106f05dc6b35862b4f459f47f7ea939b2d25c167dc5f94925f9e619f7af195f"
PLAYABLE_STAGED_QSF = "c51fbf1b908fc30de9162a66a0b96ecea4fd2e4cc472352f8a9cb2acde3f2a16"
PLAYABLE_FITTED_QSF = "5e27bf5f14142669773c270e03d052b2774766e464156704771af5931b82e6b2"


def burst_assignments(playable):
    block = ("\n".join(holly_city.BURST_SETTINGS) + "\n").encode()
    if playable:
        block = b"set_global_assignment -name VERILOG_MACRO FES_DC_PLAYABLE=1\n" + block
        return block, PLAYABLE_STAGED_QSF, PLAYABLE_FITTED_QSF
    return block, BURST_STAGED_QSF, BURST_FITTED_QSF


def order_burst_settings(path, staged, *, playable=False):
    """Keep the original group intact at the end, following all generated IPs."""
    block, staged_hash, fitted_hash = burst_assignments(playable)
    native = path.read_bytes()
    if (hashlib.sha256(staged).hexdigest() != staged_hash or
            not staged.endswith(block) or staged.count(block) != 1 or native.count(block) != 1):
        raise ValueError("burst settings changed during IP generation")
    base = native.replace(block, b"")
    gapc_native_qsf(staged.removesuffix(block), base, cpu_hdmi=True)
    ordered = base + block
    if hashlib.sha256(ordered).hexdigest() != fitted_hash:
        raise ValueError("generated burst constraints differ from frozen project")
    path.write_bytes(ordered)


def authenticate_gapc_synthesis(synthesis, quartus_identity):
    expected = quartus_identity.rpartition(" sha256:")[2]
    if (not re.fullmatch(r"[a-f0-9]{64}", expected) or not synthesis.is_file() or
            synthesis.is_symlink() or not os.access(synthesis, os.X_OK) or menu.sha(synthesis) != expected):
        raise ValueError("GAPC quartus_syn must match the pinned executable Quartus wrapper")
    return expected


def gapc_audio_pll_bytes(archive):
    hps = dreamcast.load(dreamcast.HERE.parent / "hps/build.py", "de25_hps_tools")
    if hps.digest(archive) != hps.lock()["archive"]["sha256"]:
        raise ValueError("GAPC audio PLL requires the locked vendor archive")
    display = dreamcast.load(dreamcast.HERE.parent / "display/build.py", "de25_display_tools")
    return audio.pll_bytes(archive, display)


def prepare(scanout, output, archive, revision, seed, package_build_id=None, gdrom=False, live_video=False,
            wip=False, *, native_aica=False, aica_sdram=False, aica_audio=False, aica_wet_dsp=False, aica_wave_service=False, gapc_diagnostic=False, gapc_build_id=None,
            mmu_cam_m20k=False, mmu_off=False, stub_serial=False, icache_validity_tdp=False, icache_validity_build_id=None, holly_stream_reciprocal=False, holly_gouraud_reciprocal=False,
            holly_gouraud_build_id=None, gdrom_copy_publish_storage=False, gdrom_copy_publish_build_id=None,
            aica_live_trace_ram=False, aica_live_trace_build_id=None, wet_wip_profile=None, city_renderer=False,
            city_preserve_ta_reset=False, jtag_loader=True, lean_telemetry=False, no_user_break=False, cpu_hdmi=False,
            playable=False):
    validate_wet_wip_profile(wet_wip_profile, seed, locals(), package=package_build_id is not None)
    if not jtag_loader and wet_wip_profile is None:
        raise ValueError("removing the JTAG loader requires the fixed wet WIP profile")
    if lean_telemetry and wet_wip_profile is None:
        raise ValueError("lean telemetry requires the fixed wet WIP profile")
    if no_user_break and wet_wip_profile is None:
        raise ValueError("no user break requires the fixed wet WIP profile")
    if stub_serial and wet_wip_profile is None:
        raise ValueError("serial stubs require the fixed wet WIP profile")
    if city_preserve_ta_reset and not city_renderer:
        raise ValueError("TA reset preservation requires the City renderer")
    if city_renderer and (wet_wip_profile is None or package_build_id is not None):
        raise ValueError("City Escape project generation uses the wet profile without a package ID")
    if aica_live_trace_ram and not (wip and gdrom and aica_audio and aica_wet_dsp and aica_wave_service and
                                    package_build_id is None):
        raise ValueError("AICA live trace RAM requires a private non-package wet wave project")
    if aica_live_trace_build_id is not None and (not aica_live_trace_ram or
            not re.fullmatch(r"[a-f0-9]{32}", aica_live_trace_build_id) or any(
                other not in (None, aica_live_trace_build_id)
                for other in (gapc_build_id, holly_gouraud_build_id, gdrom_copy_publish_build_id, icache_validity_build_id))):
        raise ValueError("invalid private AICA live trace synthesis identity")
    if icache_validity_tdp and package_build_id is not None:
        raise ValueError("I-cache validity TDP requires a private non-package managed project")
    if icache_validity_build_id is not None and (not icache_validity_tdp or
            not re.fullmatch(r"[a-f0-9]{32}", icache_validity_build_id) or any(
                other not in (None, icache_validity_build_id)
                for other in (gapc_build_id, holly_gouraud_build_id, gdrom_copy_publish_build_id))):
        raise ValueError("invalid private I-cache validity synthesis identity")
    if gdrom_copy_publish_storage and not (gdrom and aica_wave_service and package_build_id is None):
        raise ValueError("GD-ROM copy-on-publish requires a private non-package managed wave project")
    if gdrom_copy_publish_build_id is not None and (not gdrom_copy_publish_storage or
            not re.fullmatch(r"[a-f0-9]{32}", gdrom_copy_publish_build_id) or
            holly_gouraud_build_id not in (None, gdrom_copy_publish_build_id) or
            gapc_build_id not in (None, gdrom_copy_publish_build_id)):
        raise ValueError("invalid private GD-ROM copy-on-publish synthesis identity")
    if holly_gouraud_reciprocal and not holly_stream_reciprocal:
        raise ValueError("Holly Gouraud reciprocal requires the streaming sampler")
    if holly_gouraud_reciprocal and package_build_id is not None:
        raise ValueError("Holly Gouraud reciprocal cannot export a package")
    if gapc_diagnostic and (not (wip and gdrom and aica_audio) or package_build_id is not None):
        raise ValueError("GAPC requires a private non-package managed audio project")
    if holly_gouraud_build_id is not None and (not holly_gouraud_reciprocal or
            not re.fullmatch(r"[a-f0-9]{32}", holly_gouraud_build_id) or
            gapc_build_id not in (None, holly_gouraud_build_id)):
        raise ValueError("invalid private Holly Gouraud synthesis identity")
    if gapc_build_id is not None and (not gapc_diagnostic or not re.fullmatch(r"[a-f0-9]{32}", gapc_build_id)):
        raise ValueError("invalid private GAPC synthesis identity")
    output.mkdir(parents=True, exist_ok=False)
    staging = output / "board-inputs"
    staging.mkdir()
    _, ports, media = dreamcast.prepare(staging, archive, managed=True, board_gdrom=gdrom, live_video=live_video,
                                       hps_boot=wip, native_aica=native_aica, aica_sdram=aica_sdram, aica_audio=aica_audio, aica_wet_dsp=aica_wet_dsp, aica_wave_service=aica_wave_service,
                                       gapc_diagnostic=gapc_diagnostic, mmu_cam_m20k=mmu_cam_m20k, mmu_off=mmu_off, stub_serial=stub_serial,
                                       icache_validity_tdp=icache_validity_tdp,
                                       holly_stream_reciprocal=holly_stream_reciprocal,
                                       holly_gouraud_reciprocal=holly_gouraud_reciprocal,
                                       gdrom_copy_publish_storage=gdrom_copy_publish_storage,
                                       aica_live_trace_ram=aica_live_trace_ram,
                                       **({"wet_audio_ref": True} if wet_wip_profile is not None else {}),
                                       **({"city_renderer": True} if city_renderer else {}),
                                       **({} if jtag_loader else {"jtag_loader": False}),
                                       **({"lean_telemetry": True} if lean_telemetry else {}),
                                       **({"no_user_break": True} if no_user_break else {}))
    if cpu_hdmi:
        cpu_capture.stage_board(dreamcast, scanout, staging)
    inputs_path = staging / "inputs.json"
    if city_preserve_ta_reset:
        data = json.loads(inputs_path.read_bytes())
        data[holly_city.TA_RESET_KEY] = holly_city.TA_RESET_POLICY
        inputs_path.write_text(json.dumps(data, indent=2) + "\n")
    inputs = inputs_path.read_bytes()
    build_id = (package_build_id or icache_validity_build_id or gapc_build_id or
                holly_gouraud_build_id or gdrom_copy_publish_build_id or aica_live_trace_build_id or
                hashlib.sha256(revision.encode() + inputs + str(seed).encode() +
                               (b"\x00" + wet_wip_profile.encode() if wet_wip_profile else b"")).hexdigest()[:32])
    selected, combined, hps, display = scanout.prepare(
        archive, output / "managed", revision, hps_first=True, linux_dma=True, package_build_id=build_id,
        minimal_scanout=True, window=cpu_hdmi,
        **({"dreamcast_minimal_sdc": True} if wet_wip_profile is not None else {}))
    directory = selected / "combined/hps"
    project = directory / "project"
    local = project / "dreamcast"
    staging.rename(local)
    emif_script = local / "prepare-emif.tcl"
    script = emif_script.read_text()
    for filename in ("EMIF_Qsys.qsys", *(("loader-jtag.tcl",) if jtag_loader else ()), "dreamcast_emif_b.qsys"):
        script = scanout.replace_once(script, filename, hps.tcl_word(local / filename))
    emif_script.write_text(script)

    # Both top-level designs use the pinned board clock and bank B pins. Use
    # the managed shell's assignments and connect its existing reset-release IP.
    top_path = project / "golden_top.v"
    top = scanout.replace_once(top_path.read_text(), "//`define ENABLE_LPDDR4B", "`define ENABLE_LPDDR4B")
    if gdrom:
        top = integrate_gdrom(scanout, hps, project, top, media, **({"cpu_hdmi": True} if cpu_hdmi else {}))
    video = {}
    if cpu_hdmi:
        top = cpu_capture.integrate(dreamcast, scanout, hps, project, top)
        video = {name: name for name in cpu_capture.sidecar_ports()}
    elif live_video:
        video = {
            "video_pixel_clk": "scanout_pixel_clk", "video_vs": "scanout_vs",
            "video_stream_ready": "scanout_stream_ready",
        }
        for name, spec in dreamcast.LIVE_VIDEO.items():
            if spec[0] == "output":
                video[name] = name
        top = scanout.replace_once(top, "wire scanout_de, scanout_hs, scanout_vs;",
                                  "wire scanout_de, scanout_hs, scanout_vs;\n" +
                                  "".join(dreamcast.wire(name, dreamcast.LIVE_VIDEO[name])
                                          for name in video if video[name] == name))
        top = scanout.replace_once(top, ".video_rgb(scanout_rgb), .video_de(scanout_de),",
                                  ".video_rgb(guest_video_select ? guest_video_rgb : scanout_rgb), "
                                  ".video_de(guest_video_select ? guest_video_de : scanout_de),")
    audio_status = {}
    if aica_audio:
        # The scanout shell still supplies video and configures the transmitter.
        # Disconnect its silent pins before the Dreamcast sidecar takes ownership.
        for pin in audio.PINS:
            top = scanout.replace_once(top, f".{pin}({pin})", f".{pin}()")
        audio_status = {name: "dreamcast_" + name for name in audio.STATUS}
    sidecar = "".join(f'    (* keep = "true" *) wire {net};\n' for net in audio_status.values())
    clock_connection = {"CLOCK1_50": "CLOCK1_50"} if wet_wip_profile is not None else {}
    sidecar += dreamcast.instance(dreamcast.PROJECT, "dreamcast_guest",
                                   {**clock_connection, **{name: name for name in ports | media},
                                    **({"ninit_done": "fabric_reset_requested"} if cpu_hdmi else {}),
                                    **video, **audio_status})
    top_path.write_text(scanout.replace_once(top, "\nendmodule", "\n" + sidecar + "\nendmodule"))
    qsf_path = project / "golden_top.qsf"
    qsf = scanout.replace_once(qsf_path.read_text(), "set_global_assignment -name SEED 1\n",
                               f"set_global_assignment -name SEED {seed}\n")
    if aica_audio:
        audio.check_pins(qsf)
    for name in ports:
        if name != "ninit_done" and not re.search(rf"-name.* -to {name}(?:\[|\s|$)", qsf, re.M):
            raise ValueError("managed board shell lacks a Dreamcast pin assignment: " + name)
    local_qsf = (local / (dreamcast.PROJECT + ".qsf")).read_text()
    files = re.findall(r"^set_global_assignment -name (IP_FILE|QSYS_FILE|SYSTEMVERILOG_FILE|VERILOG_FILE) (\S+)$",
                       local_qsf, re.M)
    assignments = [f"set_global_assignment -name {kind} dreamcast/{name}" for kind, name in files
                   if name not in {"agilex_reset_release.ip", "fes_de25_top_reset.v"}]
    if city_renderer:
        if not (cpu_hdmi and mmu_off and lean_telemetry and city_preserve_ta_reset and not jtag_loader):
            raise ValueError("the burst City renderer requires the CPU HDMI MMU-off profile")
        # Group its compilation unit with the rest of the burst settings.
        footprint = holly_city.BURST_SETTINGS[3]
        if assignments.count(footprint) != 1:
            raise ValueError("missing or duplicate Holly footprints source")
        assignments.remove(footprint)
    assignments.extend(mmu_cam_qsf(local_qsf, qsf, selected=mmu_cam_m20k))
    assignments.extend(mmu_off_qsf(local_qsf, qsf, selected=mmu_off))
    assignments.extend(icache_validity_qsf(local_qsf, qsf, selected=icache_validity_tdp))
    assignments.extend(holly_reciprocal_qsf(local_qsf, qsf, selected=holly_stream_reciprocal))
    assignments.extend(holly_gouraud_qsf(local_qsf, qsf, selected=holly_gouraud_reciprocal))
    assignments.extend(holly_city.city_assignments(local_qsf, qsf, selected=city_renderer))
    assignments.extend(gdrom_snapshot_qsf(local_qsf, qsf, selected=aica_wave_service))
    assignments.extend(gdrom_copy_publish_qsf(local_qsf, qsf, selected=gdrom_copy_publish_storage))
    assignments.extend(gapc_qsf(local_qsf, qsf, selected=gapc_diagnostic))
    assignments.extend(lean_telemetry_qsf(local_qsf, qsf, selected=lean_telemetry))
    assignments.extend(no_user_break_qsf(local_qsf, qsf, selected=no_user_break))
    assignments.extend(stub_serial_qsf(local_qsf, qsf, selected=stub_serial))
    clocks = (local / "clocks.sdc").read_text()
    clocks = scanout.replace_once(clocks, "create_clock -name board_ref50 -period 20.000 [get_ports CLOCK0_50]\n", "")
    clocks = scanout.replace_once(clocks, "foreach dc_reset_chain {fabric_reset calibration_reset}",
                                  "foreach dc_reset_chain {dreamcast_guest|fabric_reset dreamcast_guest|calibration_reset}")
    (local / "clocks.sdc").write_text(clocks)
    assignments.append(f'set_global_assignment -name OPTIMIZATION_MODE "{OPTIMIZATION_MODE}"')
    if wet_wip_profile is not None:
        assignments.append(f"set_global_assignment -name OPTIMIZATION_TECHNIQUE {signoff.WET_OPTIMIZATION_TECHNIQUE}")
    if wet_wip_profile is not None and lean_telemetry and not jtag_loader:
        gdrom_sha = hashlib.sha256((local / "fes_dreamcast_gdrom.sv").read_bytes()).hexdigest()
        soul_route = (any(gdrom_sha == sources[holly_city.SOUL_COMBAT_GDROM] for sources in
                          (holly_city.SOUL_PERSPECTIVE_SOURCES, holly_city.SOUL_REGION_SERVICE_SOURCES,
                           holly_city.BURST_CPU_HDMI_SOURCES)) or
                      holly_city.soul_combat_source({holly_city.SOUL_COMBAT_GDROM: gdrom_sha}))
    else:
        soul_route = False
    if soul_route:
        assignments.append(f"set_global_assignment -name {holly_city.SOUL_COMBAT_ROUTE_SETTING} "
                           f"{holly_city.SOUL_COMBAT_ROUTE_VALUE}")
        # Target short register paths in the dense Soul combat build.
        assignments.append(SOUL_HOLD_ASSIGNMENT)
    assignments.append(f"set_global_assignment -name FITTER_DENSITY_PACKING_EFFORT {FITTER_DENSITY_PACKING_EFFORT}")
    assignments.append("set_global_assignment -name SDC_FILE dreamcast/clocks.sdc")
    # Keep both calibration synchronizer stages intact. In a dense fit
    # Quartus otherwise replicates stage 1, giving stage 0 two destinations.
    assignments.extend((
        "set_instance_assignment -name PRESERVE_FOR_DEBUG_ENABLE ON -to dreamcast_guest",
        "set_instance_assignment -name PRESERVE_FOR_DEBUG ON -to {dreamcast_guest|calibration_sync[0]}",
        "set_instance_assignment -name PRESERVE_FOR_DEBUG ON -to {dreamcast_guest|calibration_sync[1]}",
        "set_global_assignment -name SDC_FILE dreamcast/bank-b-ready.sdc",
    ))
    shutil.copyfile(dreamcast.HERE / "bank-b-ready.sdc", local / "bank-b-ready.sdc")
    if gdrom:
        shutil.copyfile(dreamcast.HERE / "gdrom-resets.sdc", local / "gdrom-resets.sdc")
        assignments.append("set_global_assignment -name SDC_FILE dreamcast/gdrom-resets.sdc")
    if cpu_hdmi:
        shutil.copyfile(dreamcast.HERE / "cpu-capture.sdc", local / "cpu-capture.sdc")
        assignments.append("set_global_assignment -name SDC_FILE dreamcast/cpu-capture.sdc")
    elif live_video:
        shutil.copyfile(dreamcast.HERE / "live-video.sdc", local / "live-video.sdc")
        assignments.append("set_global_assignment -name SDC_FILE dreamcast/live-video.sdc")
    if aica_sdram:
        shutil.copyfile(dreamcast.HERE / "aica-sdram.sdc", local / "aica-sdram.sdc")
        assignments.append("set_global_assignment -name SDC_FILE dreamcast/aica-sdram.sdc")
    if aica_wave_service:
        constraint = dreamcast.AICA_SERVICE_CONSTRAINTS
        shutil.copyfile(dreamcast.HERE / constraint, local / constraint)
        assignments.append("set_global_assignment -name SDC_FILE dreamcast/" + constraint)
    if aica_audio:
        shutil.copyfile(dreamcast.HERE / audio.CDC_CONSTRAINTS, local / audio.CDC_CONSTRAINTS)
        assignments.append("set_global_assignment -name SDC_FILE dreamcast/" + audio.CDC_CONSTRAINTS)
    if jtag_loader:
        # These constraints only have objects while the fabric holds a JTAG node.
        assignments.append("set_global_assignment -name SDC_FILE jtag.sdc")
    qsf = qsf + "\n" + "\n".join(assignments) + "\n"
    if cpu_hdmi:
        # Bind the combined reset profile before requesting the wet fabric helper.
        path = directory / "inputs.json"
        draft = json.loads(path.read_text())
        draft["dreamcast"] = {cpu_capture.KEY: cpu_capture.POLICY}
        path.write_text(json.dumps(draft, indent=2, sort_keys=True) + "\n")
    if wet_wip_profile is not None:
        qsf = wet_audio_locations(qsf)
        scanout.managed_fabric_helper(directory).add_wet_audio_reference(project)
    if city_preserve_ta_reset:
        qsf += "\n".join(holly_city.TA_RESET_ASSIGNMENTS) + "\n"
    if wet_wip_profile is not None:
        # Keep each HDMI bit on its own terminal output register. Moving
        # logic across the gate also changes its asynchronous reset loads.
        for bit in range(24):
            target = f"{{fes_video_inst|HDMI_TX_D[{bit}]}}"
            qsf += f"set_instance_assignment -name PRESERVE_REGISTER -to {target} ON\n"
            qsf += f"set_instance_assignment -name ALLOW_REGISTER_RETIMING -to {target} OFF\n"
    if city_renderer:
        qsf += burst_assignments(playable)[0].decode()
    holly_city.verify_reset_assignments(qsf, selected=city_preserve_ta_reset)
    qsf_path.write_text(qsf)
    shutil.copyfile(local / "fes_sh4_fsca.hex", project / "fes_sh4_fsca.hex")
    if holly_stream_reciprocal:
        # The sampler uses a literal $readmemh basename. Quartus runs in project.
        rom = dreamcast.HOLLY_RECIPROCAL_ROM
        shutil.copyfile(local / rom, project / rom)
    if holly_gouraud_reciprocal:
        rom = dreamcast.HOLLY_GOURAUD_ROM
        shutil.copyfile(local / rom, project / rom)

    if city_renderer:
        rom = dreamcast.holly_city.VIEWPORT
        shutil.copyfile(local / rom, project / rom)

    receipt_path = directory / "inputs.json"
    receipt = json.loads(receipt_path.read_text())
    receipt["scanout"]["compiled_top_sha256"] = hps.digest(top_path)
    receipt["dreamcast"] = {"board_inputs": json.loads(inputs), "clock_constraints_sha256": hps.digest(local / "clocks.sdc"),
                            "emif_script_sha256": hps.digest(emif_script),
                            "qsf_sha256": hps.digest(qsf_path), "memory": "dedicated FPGA LPDDR4 B",
                            "host_access": "separate JTAG loader; managed HPS initiators unchanged" if jtag_loader else
                                           "HPS boot aperture only, no fabric JTAG loader; managed HPS initiators unchanged"}
    if cpu_hdmi:
        receipt["dreamcast"]["host_access"] = "HPS boot mailbox and the granted CPU HDMI writer"
        receipt["dreamcast"][cpu_capture.KEY] = cpu_capture.POLICY
        if playable:
            receipt["dreamcast"][signoff.PLAYABLE_KEY] = signoff.PLAYABLE_PROFILE
        for name in ("fes_de25_min_scanout.v", "fes_de25_min_scanout_hw.tcl",
                     "fes_de25_hps_window_control.v", "generated/fes_de25_hps_window.vh"):
            receipt["scanout"]["source_sha256"][name] = hps.digest(project / "fes_mailbox" / name)
        receipt["scanout"]["rendered_integration_sha256"] = hps.digest(project / "integrate-mailbox.tcl")
    if not jtag_loader:
        receipt["dreamcast"][LOADER_HOST_KEY] = LOADER_HOST_HPS_ONLY
    if wet_wip_profile is not None:
        receipt["dreamcast"][WET_WIP_KEY] = wet_wip_profile
    if holly_stream_reciprocal:
        receipt["dreamcast"]["holly_stream_reciprocal"] = dreamcast.HOLLY_RECIPROCAL_POLICY
        receipt["dreamcast"]["holly_stream_reciprocal_rom_path"] = dreamcast.HOLLY_RECIPROCAL_ROM
    if holly_gouraud_reciprocal:
        receipt["dreamcast"][dreamcast.holly_gouraud.KEY] = dreamcast.HOLLY_GOURAUD_POLICY
        receipt["dreamcast"][dreamcast.holly_gouraud.ROM_PATH_KEY] = dreamcast.HOLLY_GOURAUD_ROM
    if city_renderer:
        city = dreamcast.holly_city
        receipt["dreamcast"][city.KEY] = city.POLICY
        if city_preserve_ta_reset:
            receipt["dreamcast"][city.TA_RESET_KEY] = city.TA_RESET_POLICY
        receipt["dreamcast"]["city_viewport_sha256"] = hps.digest(project / city.VIEWPORT)
    if mmu_cam_m20k:
        receipt["dreamcast"]["sh4_mmu_cam_storage"] = dreamcast.MMU_CAM_POLICY
    if mmu_off:
        receipt["dreamcast"][dreamcast.MMU_OFF_KEY] = dreamcast.MMU_OFF_POLICY
    if icache_validity_tdp:
        receipt["dreamcast"].update(dreamcast.icache_validity_record(hps.digest(local / dreamcast.ICACHE_VALIDITY_RTL)))
        if icache_validity_build_id is not None:
            receipt["dreamcast"]["icache_validity_build_id"] = icache_validity_build_id
    if lean_telemetry:
        receipt["dreamcast"][dreamcast.LEAN_TELEMETRY_KEY] = dreamcast.LEAN_TELEMETRY_POLICY
    if no_user_break:
        receipt["dreamcast"][dreamcast.NO_USER_BREAK_KEY] = dreamcast.NO_USER_BREAK_POLICY
    if stub_serial:
        receipt["dreamcast"][dreamcast.STUB_SERIAL_KEY] = dreamcast.STUB_SERIAL_POLICY
    if gapc_diagnostic:
        receipt["dreamcast"]["gapc_diagnostic"] = dreamcast.GAPC_PROFILE
        if gapc_build_id is not None:
            receipt["dreamcast"]["gapc_build_id"] = gapc_build_id

    if gdrom_copy_publish_storage:
        copy_publish = dreamcast.gdrom_copy_publish
        receipt["dreamcast"][copy_publish.KEY] = copy_publish.POLICY
        receipt["dreamcast"][copy_publish.OUTPUT_KEY] = copy_publish.OUTPUT_SHA256
    if aica_live_trace_ram:
        receipt["dreamcast"].update(dreamcast.aica_live_trace.record_fields())
        if aica_live_trace_build_id is not None:
            receipt["dreamcast"]["aica_live_trace_build_id"] = aica_live_trace_build_id
    if aica_wave_service:
        receipt["dreamcast"]["gdrom_snapshot_storage"] = (
            dreamcast.gdrom_copy_publish.SNAPSHOT_STORAGE if gdrom_copy_publish_storage else dreamcast.GDROM_SNAPSHOT_STORAGE)
    if gdrom:
        receipt["dreamcast"]["gdrom_integration_sha256"] = hps.digest(project / "integrate-mailbox.tcl")
        receipt["scanout"]["shared_fifo_resets"] = scanout.SHARED_FIFO_RESETS
    if aica_sdram:
        receipt["dreamcast"]["aica_wave_memory"] = "2 MiB board SDRAM, 50 MHz, shared DE25 PHY"
        board = project / "fes_mailbox/fes_de25_scanout_board.v"
        board.write_text(output_reset.separate_scanout_reset(board.read_text()))
        receipt["scanout"]["source_sha256"][board.name] = hps.digest(board)
        receipt["scanout"]["split_first_lock"] = True
    if aica_audio:
        receipt["dreamcast"]["aica_audio"] = audio.configure_transmitter(project, receipt)
        receipt["dreamcast"]["aica_audio"]["cdc_constraints_sha256"] = hps.digest(local / audio.CDC_CONSTRAINTS)
    receipt_path.write_text(json.dumps(receipt, indent=2, sort_keys=True) + "\n")
    return scanout, selected, combined, hps, display, local


def verify_gapc_synthesis_inputs(project, record, *, staged_qsf=None, previous_qsf=None):
    """Bind the compiled GAPC overlay, not a seal or fitter admission."""
    fields = json.loads(record)
    parameters = fields["parameters"]
    if (fields.get("format") != 2 or not isinstance(fields.get("identities"), dict) or
            parameters.get(GAPC_RECORD_KEY) != dreamcast.GAPC_PROFILE or
            (parameters.get("cpu_clock_hz"), parameters.get("holly_clock_hz")) != (200_000_000, 100_000_000)):
        raise ValueError("missing canonical GAPC policy or clock identity")
    if not re.fullmatch(r"sha256:[a-f0-9]{64}", fields.get("tools", {}).get("quartus_syn", "")):
        raise ValueError("missing canonical GAPC synthesis entrypoint")
    source_inputs = fields["source_inputs"]
    if encode_build_record(fields) != record:
        raise ValueError("GAPC synthesis record is not canonical")

    def blob(path):
        if not path.is_file() or path.is_symlink():
            raise ValueError("missing or linked GAPC synthesis input: " + str(path))
        return path.read_bytes()

    def digest(data):
        return hashlib.sha256(data).hexdigest()

    local = project / "dreamcast"
    inputs = json.loads(blob(project.parent / "inputs.json"))
    receipt = inputs["dreamcast"]
    board = receipt["board_inputs"]
    identity = build_identity(record)
    integrate = blob(project / "integrate-mailbox.tcl")
    build_ids = re.findall(r"^set_instance_parameter_value fes_scanout BUILD_ID (\S+)$",
                           integrate.decode(), re.M)
    if inputs["scanout"].get("build_id") != identity or build_ids != ["0x" + identity]:
        raise ValueError("GAPC staged mailbox BUILD_ID differs from canonical synthesis identity")
    staged = board["source_sha256"]
    if (receipt.get("gapc_diagnostic") != dreamcast.GAPC_PROFILE or
            board.get("gapc_diagnostic") != dreamcast.GAPC_PROFILE or
            receipt.get("gapc_build_id") != identity):
        raise ValueError("GAPC staging receipt is not bound to the synthesis identity")
    local_name = dreamcast.PROJECT + ".qsf"
    local_qsf = blob(local / local_name)
    qsf = blob(project / "golden_top.qsf")
    for data in (local_qsf, qsf):
        gapc_qsf(data.decode(), "", selected=True)
    initial_qsf = qsf if staged_qsf is None else staged_qsf
    if staged.get(local_name) != digest(local_qsf) or receipt.get("qsf_sha256") != digest(initial_qsf):
        raise ValueError("GAPC staged QSF digest changed")
    gapc_native_qsf(initial_qsf, qsf, previous=previous_qsf)
    board_sdcs = ["bank-b-ready.sdc", "gdrom-resets.sdc", "live-video.sdc", "aica-sdram.sdc"]
    if parameters.get("dreamcast_aica_wave_service"):
        board_sdcs.append(dreamcast.AICA_SERVICE_CONSTRAINTS)
    board_sdcs.append(audio.CDC_CONSTRAINTS)
    sdc_files = ["ghrd_timing.sdc", "fes_mailbox/fes_de25_top.sdc", "fes_mailbox/clocks.sdc",
                 "dreamcast/clocks.sdc", *("dreamcast/"+name for name in board_sdcs), "jtag.sdc"]
    if (re.findall(r"^.*-name SDC_FILE[^\n]*$", local_qsf.decode(), re.M) !=
            ["set_global_assignment -name SDC_FILE clocks.sdc"] or
            re.findall(r"^.*-name SDC_FILE[^\n]*$", qsf.decode(), re.M) !=
            ["set_global_assignment -name SDC_FILE "+name for name in sdc_files]):
        raise ValueError("unexpected GAPC compiled SDC list")
    shell_top = digest(blob(project / "golden_top.v"))
    if shell_top != inputs["scanout"]["compiled_top_sha256"]:
        raise ValueError("GAPC staged shell wrapper changed")
    hashes = {"staged_golden_top.qsf": digest(initial_qsf), "golden_top.v": shell_top,
              "dreamcast/" + local_name: digest(local_qsf), "integrate-mailbox.tcl": digest(integrate)}

    def assigned(qsf_text, kind, expected, basename):
        lines = [line for line in qsf_text.splitlines()
                 if ("-name " + kind) in line and basename in line]
        if lines != [f"set_global_assignment -name {kind} {expected}"]:
            raise ValueError("unexpected GAPC compiled assignment for " + basename)

    for original in GAPC_PORT_SOURCES:
        name = Path(original).name
        actual = digest(blob(local / name))
        if actual != source_inputs.get(original) or actual != staged.get(name):
            raise ValueError("GAPC staged source differs from canonical input: " + original)
        assigned(local_qsf.decode(), "SYSTEMVERILOG_FILE", name, name)
        assigned(qsf.decode(), "SYSTEMVERILOG_FILE", "dreamcast/" + name, name)
        hashes["dreamcast/" + name] = actual
    for name in (dreamcast.SYSTEM + ".sv", dreamcast.PROJECT + ".sv", "machine_pll.ip", "av_pll.ip"):
        actual = digest(blob(local / name))
        if actual != staged.get(name):
            raise ValueError("GAPC generated wrapper or PLL digest changed: " + name)
        kind = "IP_FILE" if name.endswith(".ip") else "SYSTEMVERILOG_FILE"
        assigned(qsf.decode(), kind, "dreamcast/" + name, name)
        hashes["dreamcast/" + name] = actual
    display = dreamcast.load(dreamcast.HERE.parent / "display/build.py", "de25_display_tools")
    source_pll = blob(dreamcast.HERE.parent / "machine/machine_pll.ip")
    if (digest(source_pll) != source_inputs.get(BOARD + "machine/machine_pll.ip") or
            blob(local / "machine_pll.ip") != dreamcast.machine_pll_bytes(source_pll, display)):
        raise ValueError("GAPC machine PLL differs from the canonical 200/100 MHz transform")
    if hashes["dreamcast/av_pll.ip"] != parameters.get(GAPC_AV_PLL_KEY):
        raise ValueError("GAPC audio PLL differs from the canonical locked archive transform")
    clocks = digest(blob(local / "clocks.sdc"))
    source_clocks = blob(dreamcast.HERE / "clocks.sdc")
    original = BOARD + "dreamcast/clocks.sdc"
    reference = source_clocks.replace(
        b"create_clock -name board_ref50 -period 20.000 [get_ports CLOCK0_50]\n", b"").replace(
        b"foreach dc_reset_chain {fabric_reset calibration_reset}",
        b"foreach dc_reset_chain {dreamcast_guest|fabric_reset dreamcast_guest|calibration_reset}")
    if (digest(source_clocks) != source_inputs.get(original) or
            clocks != receipt["clock_constraints_sha256"] or clocks != digest(reference)):
        raise ValueError("GAPC staged clocks changed")
    assigned(qsf.decode(), "SDC_FILE", "dreamcast/clocks.sdc", "dreamcast/clocks.sdc")
    hashes["dreamcast/clocks.sdc"] = clocks
    for name in board_sdcs:
        original = BOARD + "dreamcast/" + name
        actual = digest(blob(local / name))
        if actual != source_inputs.get(original):
            raise ValueError("GAPC staged SDC differs from canonical input: " + original)
        assigned(qsf.decode(), "SDC_FILE", "dreamcast/" + name, "dreamcast/" + name)
        hashes["dreamcast/" + name] = actual
    return hashes


def gapc_presyn_files(project, qsf):
    """Pin reviewed generated IP and all assigned SDC bytes after IP verification."""
    def hash_file(path):
        file = project / path
        if not file.is_file() or file.is_symlink() or file.resolve() != file.absolute():
            raise ValueError("missing or linked GAPC generated input: " + path)
        return menu.sha(file)

    sdcs = re.findall(r"^set_global_assignment -name SDC_FILE (\S+)$", qsf.decode(), re.M)
    return {path: hash_file(path) for path in (
        *sdcs, *RESET_SDCS, *(line.split()[-1] for line in GAPC_NATIVE_IP),
    )}



def wet_audio_locations(qsf, *, staged=False):
    for pin in ('set_location_assignment PIN_V16  -to CLOCK1_50',
                'set_instance_assignment -name IO_STANDARD "3.3-V LVCMOS" -to CLOCK1_50',
                'set_global_assignment -name HPS_INITIALIZATION "HPS FIRST"'):
        if qsf.splitlines().count(pin) != 1:
            raise ValueError("the wet audio reference requires the stock V16 and HPS-first assignments")
    ref_locs = re.findall(r"""(?m)^[ \t]*set_location_assignment[ \t]+(\S+)[ \t]+-to[ \t]+['"{]?CLOCK1_50['"}]?[ \t]*$""", qsf)
    if ref_locs != ["PIN_V16"]:
        raise ValueError("the wet audio reference has conflicting CLOCK1_50 locations")
    for atom, site in WET_AUDIO_PLL_SITES.items():
        assignment = f"set_location_assignment {site} -to {{{atom}}}"
        matches = [line.strip() for line in qsf.splitlines() if
                   re.match(r"[ \t]*set_location_assignment[ \t]", line) and
                   (atom in line or re.search(r"\b" + site + r"\b", line))]
        if matches != ([assignment] if staged else []):
            raise ValueError("wet PLL location assignment changed or is ambiguous: " + atom)
    if staged:
        return qsf
    return qsf + "\n# Keep video outside the HPS I/O bank and move audio to CLOCK1_50.\n" + "".join(
        f"set_location_assignment {site} -to {{{atom}}}\n"
        for atom, site in WET_AUDIO_PLL_SITES.items())


def verify_loader_host(project, fields, receipt, qsf):
    """Bind the loader's host selection to the record, receipts and staged project."""
    local = project / "dreamcast"
    board = receipt["board_inputs"]
    hps_only = signoff.record_hps_only_loader(fields)
    expected = LOADER_HOST_HPS_ONLY if hps_only else None
    if any(data.get(LOADER_HOST_KEY) != expected or (LOADER_HOST_KEY in data) == (not hps_only)
           for data in (receipt, board)):
        raise ValueError("mismatched Dreamcast loader host selection")
    script = (local / "prepare-emif.tcl").read_text()
    jtag_sdc = [line for line in qsf.splitlines() if re.search(r"-name\s+SDC_FILE\s+jtag\.sdc\s*$", line)]
    staged = {
        "script": "loader-jtag.tcl" in script or "loader_jtag" in script,
        "file": (local / "loader-jtag.tcl").exists() or (local / "loader-jtag.tcl").is_symlink(),
        "receipt": "loader-jtag.tcl" in board["source_sha256"],
        "sdc": jtag_sdc == ["set_global_assignment -name SDC_FILE jtag.sdc"],
    }
    if any(present == hps_only for present in staged.values()) or (hps_only and (jtag_sdc or JTAG_LOADER_IP in qsf)):
        raise ValueError("staged Dreamcast JTAG loader differs from the selected loader host")
    # The wrapper exports the loader bus only for the bank B JTAG master.
    for name, port in ((dreamcast.SYSTEM, "    input wire host_read,\n"),
                       (dreamcast.PROJECT, "        .loader_read(host_read),\n")):
        if (local / (name + ".sv")).read_text().count(port) != (0 if hps_only else 1):
            raise ValueError("compiled Dreamcast loader bus differs from the selected loader host")


def verify_wet_wip_inputs(project, fields):
    """Bind the profile selection and stock trace across the native stages."""
    inputs = json.loads((project.parent / "inputs.json").read_text())
    receipt = inputs["dreamcast"]
    identity = build_identity(encode_build_record(fields))
    tcl = (project / "integrate-mailbox.tcl").read_text()
    if (fields["parameters"].get("minimal_scanout") is not True or
            inputs["scanout"].get("minimal_scanout") is not True):
        raise ValueError("scanout selection differs from the wet build record")
    if signoff.PLAYABLE_KEY in fields["parameters"] or signoff.PLAYABLE_KEY in receipt:
        profile = signoff.record_playable_profile(fields)
        if receipt.get(signoff.PLAYABLE_KEY) != signoff.PLAYABLE_PROFILE:
            raise ValueError("playable Dreamcast staging profile changed")
        if hashlib.sha256((project / "golden_top.qsf").read_bytes()).hexdigest() not in (
                PLAYABLE_STAGED_QSF, PLAYABLE_FITTED_QSF):
            raise ValueError("playable Dreamcast assignments changed")
    else:
        profile = signoff.record_wet_profile(fields, diagnostic_only=True)
    if (not profile or
            receipt.get(WET_WIP_KEY) != WET_WIP_PROFILE or
            inputs["scanout"].get("build_id") != identity or
            re.findall(r"^set_instance_parameter_value fes_scanout BUILD_ID (\S+)$", tcl, re.M) != ["0x" + identity]):
        raise ValueError("wrong fixed wet WIP profile staging identity")
    if fields["parameters"].get(cpu_capture.KEY) == cpu_capture.POLICY:
        cpu_capture.check_wave_phy(project)
    qsf = (project / "golden_top.qsf").read_text()
    route = fields["parameters"].get(holly_city.SOUL_COMBAT_ROUTE_KEY)
    settings = re.findall(rf"^set_global_assignment -name {holly_city.SOUL_COMBAT_ROUTE_SETTING} (\S+)$",
                          qsf, re.M)
    if settings != ([] if route is None else [route]):
        raise ValueError("Soul combat routability setting differs from the native build record")
    hold = fields["parameters"].get(SOUL_HOLD_KEY, False)
    hold_settings = [line for line in qsf.splitlines()
                     if "TDC_AGGRESSIVE_HOLD_CLOSURE_EFFORT" in line]
    if (type(hold) is not bool or (hold and route != holly_city.SOUL_COMBAT_ROUTE_VALUE) or
            hold_settings != ([SOUL_HOLD_ASSIGNMENT] if hold else [])):
        raise ValueError("Soul combat hold closure setting differs from the native build record")
    wet_audio_locations(qsf, staged=True)
    verify_loader_host(project, fields, receipt, qsf)
    verify_lean_telemetry_inputs(project, fields)
    verify_no_user_break_inputs(project, fields)
    verify_stub_serial_inputs(project, fields)
    trace = dreamcast.aica_live_trace
    verify_aica_live_trace_inputs(project, fields)
    signoff.verify_reviewed_source(project, "dreamcast/" + trace.RTL, trace.RAW_SHA256)


def build(args, scanout, archive, output):
    wet_wip_profile = getattr(args, "wet_wip_profile", None)
    cpu_hdmi = getattr(args, "cpu_hdmi", False)
    wet = wet_wip_profile is not None
    city_renderer = getattr(args, "holly_city", False)
    city_preserve_ta_reset = getattr(args, "city_preserve_ta_reset", False)
    jtag_loader = not getattr(args, "no_jtag_loader", False)
    loader_option = {} if jtag_loader else {"jtag_loader": False}
    if not jtag_loader and not wet:
        raise ValueError("removing the JTAG loader requires the fixed wet WIP profile")
    lean_telemetry = getattr(args, "lean_telemetry", False)
    no_user_break = getattr(args, "no_user_break", False)
    stub_serial = getattr(args, "stub_serial", False)
    if city_renderer and not wet:
        raise ValueError("City Escape compilation requires the fixed wet WIP profile")
    if lean_telemetry and not wet:
        raise ValueError("lean telemetry requires the fixed wet WIP profile")
    if no_user_break and not wet:
        raise ValueError("no user break requires the fixed wet WIP profile")
    if stub_serial and not wet:
        raise ValueError("serial stubs require the fixed wet WIP profile")
    if wet:
        validate_wet_wip_profile(wet_wip_profile, args.seed, vars(args), action=args.action, package=args.package)
    aica_live_trace_ram = getattr(args, "aica_live_trace_ram", False)
    if aica_live_trace_ram and not (args.wip and args.gdrom and args.aica_audio and args.aica_wet_dsp and
                                    args.aica_wave_service and args.action == "synth" and not args.package):
        raise ValueError("AICA live trace RAM requires wet wave synthesis and cannot export a package")
    gdrom_copy_publish_storage = getattr(args, "gdrom_copy_publish", False)
    if gdrom_copy_publish_storage and not (args.gdrom and args.aica_wave_service and
                                           args.action == "synth" and not args.package):
        raise ValueError("GD-ROM copy-on-publish requires wave synthesis and cannot export a package")
    holly_gouraud_reciprocal = getattr(args, "holly_gouraud_reciprocal", False)
    if holly_gouraud_reciprocal and not wet and (not args.holly_stream_reciprocal or args.action != "synth" or args.package):
        raise ValueError("Holly Gouraud reciprocal requires the streaming sampler and cannot export a package")
    if args.holly_stream_reciprocal and not wet and (args.action != "synth" or args.package):
        raise ValueError("Holly stream reciprocal is synthesis-only and cannot export a package")
    icache_validity_tdp = getattr(args, "icache_validity_tdp", False)
    if icache_validity_tdp and not wet and (args.action != "synth" or args.package):
        raise ValueError("I-cache validity TDP is synthesis-only and cannot export a package")
    if args.mmu_cam_m20k and not wet and (args.action != "synth" or args.package):
        raise ValueError("MMU CAM M20K is synthesis-only and cannot export a package")
    if args.gapc_diagnostic and (args.action != "synth" or args.package):
        raise ValueError("GAPC is synthesis-only and cannot export a package")
    if args.aica_wet_dsp and not wet and (args.package or args.action == "build"):
        raise ValueError("experimental wet DSP supports project and synthesis only")
    repository, revision = menu.require_clean_source(ROOT, pinned_inputs=(RECIPE, menu.ABI))
    if args.package and not output.is_relative_to(ROOT):
        raise ValueError("a managed package build must remain inside misteross")
    with dreamcast.quartus_lease("pro", label="de25-dreamcast-managed"), ExitStack() as scratch:
        home = scratch.enter_context(TemporaryDirectory(prefix="dreamcast-build-home-", dir=output.parent))
        tools, identities = menu.authenticate_tools(scanout, args.quartus_root)
        pfg_native_identity = None
        if wet:
            pfg = signoff.wet_hps_compat.pfg_digests(tools["pfg"])
            quartus_version, launcher_digest = identities["pfg"].rsplit(" sha256:", 1)
            if pfg["launcher"] != launcher_digest:
                raise ValueError("the wet PFG launcher changed after toolchain authentication")
            pfg_native_identity = quartus_version + " sha256:" + pfg["native"]
        synthesis = tools["quartus"].with_name("quartus_syn") if args.action == "synth" else None
        if args.gapc_diagnostic:
            synthesis_sha = authenticate_gapc_synthesis(synthesis, identities["quartus"])
            gapc_av_pll_sha = hashlib.sha256(gapc_audio_pll_bytes(archive)).hexdigest()
        else:
            synthesis_sha = menu.sha(synthesis) if synthesis is not None else None
            gapc_av_pll_sha = None
        env = menu.execution_environment(Path(home), tools, license_file=args.license_file)
        execution = menu.execution_inputs(tools, env)
        record_args = (scanout, repository, revision, identities, execution, args.seed, args.gdrom, args.live_video, args.wip)
        record_options = dict(native_aica=args.native_aica, aica_sdram=args.aica_sdram, aica_audio=args.aica_audio,
                              aica_wet_dsp=args.aica_wet_dsp, aica_wave_service=args.aica_wave_service,
                              gapc_diagnostic=args.gapc_diagnostic, synthesis_entrypoint_sha256=synthesis_sha,
                              gapc_av_pll_sha256=gapc_av_pll_sha, mmu_cam_m20k=args.mmu_cam_m20k, mmu_off=getattr(args, "mmu_off", False), stub_serial=getattr(args, "stub_serial", False),
                              icache_validity_tdp=icache_validity_tdp, holly_stream_reciprocal=args.holly_stream_reciprocal,
                              holly_gouraud_reciprocal=holly_gouraud_reciprocal, gdrom_copy_publish_storage=gdrom_copy_publish_storage,
                              aica_live_trace_ram=aica_live_trace_ram, wet_wip_profile=wet_wip_profile,
                              pfg_native_identity=pfg_native_identity, city_renderer=city_renderer,
                              city_preserve_ta_reset=city_preserve_ta_reset, **loader_option,
                              **({"lean_telemetry": True} if lean_telemetry else {}),
                              **({"no_user_break": True} if no_user_break else {}),
                              **({"cpu_hdmi": True} if cpu_hdmi else {}))
        if getattr(args, "playable", False):
            if args.action != "synth" or args.package:
                raise ValueError("playable synthesis requires independent package admission")
            record_options["playable"] = True
        record = build_record(*record_args, **record_options)
        with menu.controlled_environment(env):
            identity = build_identity(record)
            scanout, selected, combined, hps, display, local = prepare(
                scanout, output, archive, revision, args.seed,
                package_build_id=None if (args.gapc_diagnostic or holly_gouraud_reciprocal or
                                          gdrom_copy_publish_storage or icache_validity_tdp or aica_live_trace_ram) else identity,
                icache_validity_tdp=icache_validity_tdp,
                icache_validity_build_id=identity if icache_validity_tdp else None,
                gapc_build_id=identity if args.gapc_diagnostic else None,
                holly_gouraud_build_id=identity if holly_gouraud_reciprocal else None,
                gapc_diagnostic=args.gapc_diagnostic,
                gdrom=args.gdrom, live_video=args.live_video, wip=args.wip,
                native_aica=args.native_aica, aica_sdram=args.aica_sdram, aica_audio=args.aica_audio, aica_wet_dsp=args.aica_wet_dsp, aica_wave_service=args.aica_wave_service,
                mmu_cam_m20k=args.mmu_cam_m20k, mmu_off=getattr(args, "mmu_off", False), stub_serial=getattr(args, "stub_serial", False), holly_stream_reciprocal=args.holly_stream_reciprocal,
                holly_gouraud_reciprocal=holly_gouraud_reciprocal,
                gdrom_copy_publish_storage=gdrom_copy_publish_storage,
                gdrom_copy_publish_build_id=identity if gdrom_copy_publish_storage else None,
                aica_live_trace_ram=aica_live_trace_ram,
                aica_live_trace_build_id=identity if aica_live_trace_ram else None,
                wet_wip_profile=wet_wip_profile, city_renderer=city_renderer,
                city_preserve_ta_reset=city_preserve_ta_reset, **loader_option,
                **({"lean_telemetry": True} if lean_telemetry else {}),
                **({"no_user_break": True} if no_user_break else {}),
                **({"cpu_hdmi": True} if cpu_hdmi else {}),
                **({"playable": True} if getattr(args, "playable", False) else {}))
            fields = json.loads(record)
            if wet_wip_profile is not None:
                verify_wet_wip_inputs(local.parent, fields)
            mmu_cam_sha = verify_mmu_cam_inputs(local.parent, fields)
            qsf_path = local.parent / "golden_top.qsf"
            track_qsf = (args.gapc_diagnostic or args.holly_stream_reciprocal or
                         gdrom_copy_publish_storage or icache_validity_tdp or aica_live_trace_ram)
            staged_qsf = qsf_path.read_bytes() if track_qsf else None
            if icache_validity_tdp:
                icache_sha = verify_icache_validity_inputs(local.parent, fields, staged_qsf=staged_qsf)
                cached_receipt = json.loads((local.parent.parent / "inputs.json").read_text())["dreamcast"]
                if cached_receipt.get("icache_validity_build_id") != identity:
                    raise ValueError("missing canonical I-cache validity staging identity")
            if aica_live_trace_ram:
                trace_inputs = verify_aica_live_trace_inputs(local.parent, fields, staged_qsf=staged_qsf, build_id=identity)
            copy_publish_inputs = verify_gdrom_copy_publish_inputs(local.parent, fields, staged_qsf=staged_qsf)
            holly_inputs = verify_holly_reciprocal_inputs(local.parent, fields, staged_qsf=staged_qsf)
            if args.gapc_diagnostic:
                gapc_inputs = verify_gapc_synthesis_inputs(local.parent, record, staged_qsf=staged_qsf)
            if args.package:
                # Check the reviewed wrappers and sampler before spending a Pro
                # slot on fitting. Signoff still checks the fitted database.
                signoff.verify_project_sources(local.parent, gdrom=args.gdrom, live_video=args.live_video,
                                               wip=args.wip, native_aica=args.native_aica,
                                               aica_sdram=args.aica_sdram, aica_audio=args.aica_audio,
                                               source_inputs=fields["source_inputs"] if args.aica_audio else None,
                                               wet=wet, city_renderer=city_renderer, **loader_option)
            (output / "build-inputs.json").write_bytes(record)
            (output / "execution.json").write_text(json.dumps(execution, indent=2, sort_keys=True) + "\n")
            version = identities["quartus"].split(" sha256:")[0]
            hps.run_logged([tools["qsys"], "--quartus-project=golden_top", "--script=dreamcast/prepare-emif.tcl"],
                           local.parent, output / "emif-generation.log")
            managed_clock_options = {"wet_audio_ref": True} if wet else {}
            scanout.generate(selected, combined, hps, display, tools["quartus"], version,
                             extra_reset_sdcs=reset_sdcs(**loader_option), **managed_clock_options)
            if fields["parameters"].get(holly_city.BURST_KEY) == holly_city.BURST_POLICY:
                order_burst_settings(qsf_path, staged_qsf, playable=signoff.PLAYABLE_KEY in fields["parameters"])
            if wet_wip_profile is not None:
                verify_wet_wip_inputs(local.parent, fields)
            verify_mmu_cam_inputs(local.parent, fields)
            if icache_validity_tdp:
                verify_icache_validity_inputs(local.parent, fields, staged_qsf=staged_qsf)
            parameters = fields["parameters"]
            fifo_recipes = (
                (cpu_capture.WRITE_FIFO_KEY, cpu_capture.WRITE_FIFO_POLICY, cpu_capture.write_response_storage),
                ("dreamcast_hps_read_fifo", HPS_READ_FIFO_POLICY, hps_read_fifo_storage),
            )
            generated_fifos = [storage for key, policy, storage in fifo_recipes if parameters.get(key) == policy]
            for storage in generated_fifos:
                storage(scanout, selected / "combined/hps", apply=True)
                storage(scanout, selected / "combined/hps")
            if args.gdrom:
                verify_gdrom_route(local.parent, hps, **({"cpu_hdmi": True} if cpu_hdmi else {}))
            if cpu_hdmi:
                proof = cpu_capture.verify_generated(dreamcast, scanout, hps, local.parent)
                (output / "cpu-hdmi-window.json").write_text(json.dumps(proof, indent=2, sort_keys=True) + "\n")
            if aica_live_trace_ram and verify_aica_live_trace_inputs(
                    local.parent, fields, staged_qsf=staged_qsf, build_id=identity) != trace_inputs:
                raise ValueError("AICA live trace inputs changed during IP generation")
            if verify_holly_reciprocal_inputs(local.parent, fields, staged_qsf=staged_qsf) != holly_inputs:
                raise ValueError("Holly reciprocal inputs changed during IP generation")
            city_ip = holly_city.verify_generated_ip(local.parent) if city_renderer else {}
            if verify_gdrom_copy_publish_inputs(local.parent, fields, staged_qsf=staged_qsf) != copy_publish_inputs:
                raise ValueError("GD-ROM copy-on-publish inputs changed during IP generation")
            if synthesis is not None:
                if track_qsf:
                    presyn_qsf = qsf_path.read_bytes()
                if icache_validity_tdp:
                    verify_icache_validity_inputs(local.parent, fields, staged_qsf=staged_qsf)
                if args.gapc_diagnostic:
                    if verify_gapc_synthesis_inputs(local.parent, record, staged_qsf=staged_qsf) != gapc_inputs:
                        raise ValueError("GAPC compiled inputs changed during IP generation")
                    generated_inputs = gapc_presyn_files(local.parent, presyn_qsf)
                    authenticate_gapc_synthesis(synthesis, identities["quartus"])
                hps.run_logged([synthesis, "golden_top"], local.parent, output / "synthesis.log")
                if wet_wip_profile is not None:
                    verify_wet_wip_inputs(local.parent, fields)
                verify_mmu_cam_inputs(local.parent, fields)
                for storage in generated_fifos:
                    storage(scanout, selected / "combined/hps")
                if aica_live_trace_ram and verify_aica_live_trace_inputs(
                        local.parent, fields, staged_qsf=staged_qsf, previous_qsf=presyn_qsf,
                        build_id=identity) != trace_inputs:
                    raise ValueError("AICA live trace inputs changed during synthesis")
                if gdrom_copy_publish_storage and verify_gdrom_copy_publish_inputs(local.parent, fields, staged_qsf=staged_qsf, previous_qsf=presyn_qsf) != copy_publish_inputs:
                    raise ValueError("GD-ROM copy-on-publish inputs changed during synthesis")
                previous_qsf = presyn_qsf if args.holly_stream_reciprocal else None
                if verify_holly_reciprocal_inputs(local.parent, fields, staged_qsf=staged_qsf,
                                                 previous_qsf=previous_qsf) != holly_inputs:
                    raise ValueError("Holly reciprocal inputs changed during synthesis")
                if city_renderer and holly_city.verify_generated_ip(local.parent) != city_ip:
                    raise ValueError("City Escape floating-point IP changed during synthesis")
                if track_qsf:
                    postsyn_qsf = qsf_path.read_bytes()
                if icache_validity_tdp:
                    verify_icache_validity_inputs(local.parent, fields, staged_qsf=staged_qsf,
                                                  previous_qsf=presyn_qsf)
                if args.gapc_diagnostic:
                    if verify_gapc_synthesis_inputs(local.parent, record, staged_qsf=staged_qsf,
                                                    previous_qsf=presyn_qsf) != gapc_inputs:
                        raise ValueError("GAPC compiled inputs changed during synthesis")
                    if gapc_presyn_files(local.parent, postsyn_qsf) != generated_inputs:
                        raise ValueError("GAPC native IP or SDC bytes changed during synthesis")
                    authenticate_gapc_synthesis(synthesis, identities["quartus"])
                reports = {path.name: hps.digest(path) for path in (local.parent / "output_files").glob("golden_top.syn.*")
                           if path.suffix in (".rpt", ".summary") and path.is_file() and path.stat().st_size}
                if "golden_top.syn.rpt" not in reports:
                    raise ValueError("Quartus produced no AICA synthesis report")
                # Tool HOME may be a non-ignored sibling of the build output.
                scratch.close()
                if menu.require_clean_source(ROOT, pinned_inputs=(RECIPE, menu.ABI)) != (repository, revision):
                    raise ValueError("Dreamcast build source changed during synthesis")
                if menu.sha(synthesis) != synthesis_sha:
                    raise ValueError("Quartus synthesis entrypoint changed during synthesis")
                (output / "synthesis.json").write_text(json.dumps({
                    "revision": revision, "profile": audio.POLICY, "quartus": identities["quartus"],
                    "synthesis_entrypoint_sha256": synthesis_sha,
                    "build_inputs_sha256": hashlib.sha256(record).hexdigest(), "reports_sha256": reports,
                    **({cpu_capture.WRITE_FIFO_KEY: cpu_capture.write_response_storage(
                        scanout, selected / "combined/hps")} if cpu_hdmi else {}),
                    **({WET_WIP_KEY: wet_wip_profile, "wet_wip_build_id": identity}
                       if wet_wip_profile is not None else {}),
                    **({"mmu_cam_input_sha256": mmu_cam_sha} if args.mmu_cam_m20k else {}),
                    **({holly_city.KEY: holly_city.POLICY, "city_fp_generated_sha256": city_ip}
                       if city_renderer else {}),
                    **({dreamcast.LEAN_TELEMETRY_KEY: dreamcast.LEAN_TELEMETRY_POLICY} if lean_telemetry else {}),
                    **({dreamcast.NO_USER_BREAK_KEY: dreamcast.NO_USER_BREAK_POLICY} if no_user_break else {}),
                    **({dreamcast.STUB_SERIAL_KEY: dreamcast.STUB_SERIAL_POLICY} if stub_serial else {}),
                    **({**dreamcast.icache_validity_record(icache_sha),
                        "icache_validity_input_sha256": icache_sha,
                        "icache_validity_build_id": identity,
                        "icache_validity_qsf_phase_sha256": {
                            stage: hashlib.sha256(data).hexdigest() for stage, data in
                            (("staged", staged_qsf), ("pre_syn", presyn_qsf), ("post_syn", postsyn_qsf))
                        }} if icache_validity_tdp else {}),
                    **({"holly_reciprocal_compiled_sha256": holly_inputs,
                        "holly_reciprocal_qsf_phase_sha256": {
                            stage: hashlib.sha256(data).hexdigest() for stage, data in
                            (("staged", staged_qsf), ("pre_syn", presyn_qsf), ("post_syn", postsyn_qsf))
                        }} if args.holly_stream_reciprocal else {}),
                    **({**dreamcast.aica_live_trace.record_fields(), "aica_live_trace_build_id": identity,
                        "aica_live_trace_compiled_sha256": trace_inputs,
                        "aica_live_trace_qsf_phase_sha256": {
                            stage: hashlib.sha256(data).hexdigest() for stage, data in
                            (("staged", staged_qsf), ("pre_syn", presyn_qsf), ("post_syn", postsyn_qsf))
                        }} if aica_live_trace_ram else {}),
                    **({"gdrom_copy_publish_compiled_sha256": copy_publish_inputs,
                        "gdrom_copy_publish_qsf_phase_sha256": {
                            stage: hashlib.sha256(data).hexdigest() for stage, data in
                            (("staged", staged_qsf), ("pre_syn", presyn_qsf), ("post_syn", postsyn_qsf))
                        }} if gdrom_copy_publish_storage else {}),
                    "scope": "synthesis only, no fitting, timing signoff, or bitstream",
                    **({"gapc_diagnostic": dreamcast.GAPC_PROFILE, "gapc_build_id": identity,
                        "gapc_compiled_sha256": gapc_inputs, "gapc_generated_sha256": generated_inputs,
                        "gapc_qsf_phase_sha256": {
                            stage: hashlib.sha256(data).hexdigest() for stage, data in
                            (("staged", staged_qsf), ("pre_syn", presyn_qsf), ("post_syn", postsyn_qsf))
                        }} if args.gapc_diagnostic else {}),
                }, indent=2, sort_keys=True) + "\n")
                return
            prefit_qsf = qsf_path.read_bytes() if wet else None
            scanout.compile_project(selected, hps, display, tools["quartus"],
                                    extra_reset_sdcs=reset_sdcs(**loader_option), **managed_clock_options)
            if wet:
                verify_wet_wip_inputs(local.parent, fields)
                if city_renderer and holly_city.verify_generated_ip(local.parent) != city_ip:
                    raise ValueError("City Escape native DSP inputs changed during fitting")
                verify_mmu_cam_inputs(local.parent, fields)
                verify_icache_validity_inputs(local.parent, fields, staged_qsf=staged_qsf, previous_qsf=prefit_qsf)
                if verify_gdrom_copy_publish_inputs(local.parent, fields, staged_qsf=staged_qsf,
                                                   previous_qsf=prefit_qsf) != copy_publish_inputs:
                    raise ValueError("GD-ROM copy-on-publish inputs changed during fitting")
            if verify_holly_reciprocal_inputs(local.parent, fields, staged_qsf=staged_qsf,
                                             previous_qsf=prefit_qsf) != holly_inputs:
                raise ValueError("Holly reciprocal inputs changed during fitting")
            for storage in generated_fifos:
                storage(scanout, selected / "combined/hps")
            if args.gdrom:
                verify_gdrom_route(local.parent, hps)
            timing_path = output / "timing.json"
            timing = menu.timing_evidence(selected)
            timing_path.write_text(json.dumps(timing, indent=2, sort_keys=True) + "\n")
            dreamcast_clocks = {f"dreamcast_guest|fabric_pll|machine_pll_outclk{index}" for index in (0, 1)}
            if args.aica_sdram:
                dreamcast_clocks.add("DRAM_CLK")
            measured = {(check["clock"], check["type"]) for check in timing["timing_checks"]}
            if not {(clock, kind) for clock in dreamcast_clocks for kind in ("Setup", "Hold")} <= measured:
                raise ValueError("missing setup or hold for a Dreamcast clock; retained timing.json")
            if args.package and not timing["all_reported_timing_pass"]:
                raise ValueError("managed Dreamcast timing did not meet the clock targets; retained timing.json")
            if not args.package:
                return
            if stub_serial:
                # The fitted reviews were authored on the full serial controllers.
                # Stop before them instead of collecting a partial proof.
                raise ValueError("serial stub fit met timing but has no fitted review: "
                                 "no signoff or package; retained timing.json")
            if lean_telemetry:
                # Only the retained 0146e2914 fit has a reviewed record.
                # A fresh compile cannot inherit its placement or admission.
                raise ValueError("lean telemetry fit met timing but has no fitted review: "
                                 "no signoff or package; retained timing.json")
            if not jtag_loader:
                # The fitted reviews still name the JTAG master's reset chains,
                # IP sources and RAM. Stop before them until they are re-authored.
                print("fitted the Dreamcast HPS-only loader variant for measurement; "
                      "it has no fitted signoff and exports no package", flush=True)
                return
            if no_user_break:
                # The fitted reviews were authored for the SH-4 with its break
                # controller. Stop before them instead of collecting a partial proof.
                raise ValueError("no user break fit met timing but has no fitted review: "
                                 "no signoff or package; retained timing.json")
            review = menu.async_inputs.collect(selected, tools["quartus"].with_name("quartus_sta"), vendor_archive=archive)
            signoff.collect(selected, review, tools["quartus"].with_name("quartus_sta"))
            timing = menu.timing_evidence(selected, async_review=review)
            timing_path.write_text(json.dumps(timing, indent=2, sort_keys=True) + "\n")
        if not timing["package_timing_admission"]:
            raise ValueError("managed Dreamcast timing/signoff did not admit a package; retained timing.json")
        # No Quartus invocation follows. Remove its private HOME before checking
        # the same source closure again, without ignoring any checkout files.
        scratch.close()
        if (menu.require_clean_source(ROOT, pinned_inputs=(RECIPE, menu.ABI)) != (repository, revision) or
                build_record(*record_args, **record_options) != record):
            raise ValueError("Dreamcast build source changed during fitting")
        if wet:
            _, _, expected_pfg = signoff.wet_hps_compat.tool_identities(record)
            if signoff.wet_hps_compat.pfg_digests(tools["pfg"]) != expected_pfg:
                raise ValueError("the wet PFG executable changed before package export")
        payload = output / "core.rbf"
        shutil.copyfile(selected / "combined/hps/linux-boot.core.rbf", payload)
        proof = {"timing": timing} if wet else {}
        print(export_package(package_manifest(record, payload, wip=args.wip, live_video=args.live_video, **proof),
                             payload, output / "packages"), flush=True)


def package_manifest(record, payload, *, wip, live_video, timing=None):
    fields = json.loads(record)
    if {cpu_capture.KEY, signoff.PLAYABLE_KEY} & fields["parameters"].keys():
        raise ValueError("CPU HDMI records require independent package admission")
    wet = signoff.record_wet_profile(fields)
    combined = wet and signoff.require_wet_admission(fields, timing, payload, wip=wip, live_video=live_video)
    if dreamcast.LEAN_TELEMETRY_KEY in fields["parameters"] and combined is not True:
        raise ValueError("lean telemetry records cannot export a package")
    if dreamcast.NO_USER_BREAK_KEY in fields["parameters"]:
        raise ValueError("no user break records cannot export a package")
    if dreamcast.STUB_SERIAL_KEY in fields["parameters"]:
        raise ValueError("serial stub records cannot export a package")
    if dreamcast.aica_live_trace.RECORD_KEYS & fields["parameters"].keys():
        raise ValueError("AICA live trace diagnostic records cannot export a package")
    if dreamcast.gdrom_copy_publish.RECORD_KEYS & fields["parameters"].keys():
        raise ValueError("GD-ROM copy-on-publish diagnostic records cannot export a package")
    if not wet and dreamcast.holly_gouraud.RECORD_KEYS & fields["parameters"].keys():
        raise ValueError("Holly Gouraud reciprocal diagnostic records cannot export a package")
    if GAPC_RECORD_KEY in fields["parameters"]:
        raise ValueError("GAPC diagnostic records cannot export a package")
    if not wet and {"holly_stream_reciprocal", "holly_stream_reciprocal_sampler_sha256"} & fields["parameters"].keys():
        raise ValueError("Holly stream reciprocal diagnostic records cannot export a package")
    if not wet and {dreamcast.ICACHE_VALIDITY_KEY, dreamcast.ICACHE_VALIDITY_SHA_KEY} & fields["parameters"].keys():
        raise ValueError("I-cache validity TDP diagnostic records cannot export a package")
    if not wet and "sh4_mmu_cam_storage" in fields["parameters"]:
        raise ValueError("MMU CAM M20K diagnostic records cannot export a package")
    signoff.record_audio(fields)
    manifest = tomllib.loads(menu.manifest(record, payload).decode())
    if wip:
        manifest["core"].update(id="fes.dreamcast", system="dc", name="Dreamcast (DE25 WIP)", version="0.1.0",
                                description="Experimental opt-in DE25 Dreamcast with user BIOS and read-only GDI")
        manifest["target"]["programming_profile"] = "de25-linux-dreamcast-v1"
        manifest["interfaces"] = [i for i in manifest["interfaces"] if i["id"] != "fes.video.menu-display"]
        manifest["interfaces"].append(dict(id="fes.gamepad.ports", major=1, minor=0, required=True))
    else:
        manifest["core"].update(name="FES Menu Display with Dreamcast Diagnostic",
                                description=("Managed DE25 MENU with live Dreamcast framebuffer scanout" if live_video else
                                             "Managed DE25 MENU with a headless Dreamcast LPDDR4 readback diagnostic"))
    return encode_manifest(manifest)


def parse_args(argv=None):
    parser = ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("project", "build", "synth"))
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--vendor-archive", required=True, type=Path)
    parser.add_argument("--quartus-root", default="/data/altera_pro/26.3/quartus")
    parser.add_argument("--seed", type=int)
    parser.add_argument("--license-file", type=Path)
    parser.add_argument("--package", action="store_true", help="Export a private volatile-load package after signoff")
    parser.add_argument("--gdrom", action="store_true", help="Add the private HPS read-only GD-ROM transport")
    parser.add_argument("--native-aica", action="store_true", help="Enable the fabric ARM/AICA boot endpoint")
    parser.add_argument("--aica-sdram", action="store_true", help="Route the fabric AICA wave memory to board SDRAM")
    parser.add_argument("--aica-wave-service", action="store_true", help="Enable experimental wave-service synthesis diagnostic")
    parser.add_argument("--aica-wet-dsp", action="store_true", help="Enable experimental wet DSP in the audio diagnostic only")
    parser.add_argument("--aica-audio", action="store_true", help="Enable verified dry AICA stereo in the managed Dreamcast build")
    parser.add_argument("--live-video", action="store_true", help="Enable Bank B RGB565, RGB888 and XRGB8888 live HDMI scanout")
    parser.add_argument("--wip", action="store_true", help="Build the opt-in fes.dreamcast WIP profile")
    parser.add_argument("--gapc-diagnostic", action="store_true", help="Select GAPC for private project staging or synthesis only")
    parser.add_argument("--icache-validity-tdp", action="store_true",
                        help="Select experimental SH-4 I-cache validity RAM for project or synthesis only")
    parser.add_argument("--mmu-off", action="store_true", help="Compile out translation in the lean City diagnostic")
    parser.add_argument("--mmu-cam-m20k", action="store_true", help="Select experimental SH-4 MMU hard CAM for project or synthesis only")
    parser.add_argument("--holly-stream-reciprocal", action="store_true",
                        help="Select experimental exact Holly UV reciprocal for project or synthesis only")
    parser.add_argument("--holly-gouraud-reciprocal", action="store_true",
                        help="Select experimental exact Holly Gouraud reciprocal with the streaming sampler")
    parser.add_argument("--gdrom-copy-publish", action="store_true",
                        help="Select experimental exact GD-ROM copy-on-publish storage for managed wave synthesis")
    parser.add_argument("--aica-live-trace-ram", action="store_true",
                        help="Select the exact live AICA trace RAM for a private wet wave project or synth")
    parser.add_argument("--wet-wip-profile", choices=(WET_WIP_PROFILE,),
                        help="Select the fixed wet WIP design and its fitted signoff for build")
    parser.add_argument("--holly-city", action="store_true",
                        help="Select the City Escape renderer in the fixed wet profile")
    parser.add_argument("--city-preserve-ta-reset", action="store_true",
                        help="Measure the one-bit PVR TA reset preservation assignment")
    parser.add_argument("--no-jtag-loader", action="store_true",
                        help="Omit the bank B JTAG loader master from the fixed wet profile; fits without signoff or a package")
    parser.add_argument("--lean-telemetry", action="store_true",
                        help="Fit the wet profile without the GD-ROM profile, history and trace captures; no package")
    parser.add_argument("--no-user-break", action="store_true",
                        help="Fit the wet profile with the SH-4 user break registers and no break logic; no package")
    parser.add_argument("--stub-serial", action="store_true",
                        help="Fit the wet profile with SCI and SCIF as register stubs; no signoff or package")
    parser.add_argument("--cpu-hdmi", action="store_true",
                        help="Select the fixed-slot CPU HDMI writer in the managed MMU-off profile")
    parser.add_argument("--playable", action="store_true",
                        help="Select the CPU HDMI library core without the render-history recorder")
    args = parser.parse_args(argv)
    if args.playable and (args.action not in {"project", "synth"} or args.package or not args.cpu_hdmi or
                          not args.city_preserve_ta_reset or args.stub_serial or args.no_user_break):
        parser.error("--playable requires CPU HDMI staging or synthesis with TA reset, full serial and user break logic")
    if args.cpu_hdmi:
        args.mmu_off = True
    wet = args.wet_wip_profile is not None
    if args.mmu_off and (not (wet and args.holly_city and
                                  args.lean_telemetry and args.no_jtag_loader) or
                         args.action not in {"project", "synth"}):
        parser.error("--mmu-off requires lean minimal City project or synthesis with the HPS-only loader")
    if args.no_jtag_loader and not wet:
        parser.error("--no-jtag-loader requires --wet-wip-profile")
    if args.lean_telemetry and not wet:
        parser.error("--lean-telemetry requires --wet-wip-profile")
    if args.no_user_break and not wet:
        parser.error("--no-user-break requires --wet-wip-profile")
    if args.stub_serial and not wet:
        parser.error("--stub-serial requires --wet-wip-profile")
    if args.city_preserve_ta_reset and not args.holly_city:
        parser.error("--city-preserve-ta-reset requires --holly-city")
    if args.holly_city and not wet:
        parser.error("--holly-city requires --wet-wip-profile")
    if wet:
        if (args.package or args.seed not in (None, WET_WIP_SEED) or
                any(getattr(args, flag, False) for flag in (*WET_WIP_FLAGS, *WET_WIP_EXCLUDED))):
            parser.error("--wet-wip-profile cannot be combined with individual design options or --package")
        for flag in WET_WIP_FLAGS:
            setattr(args, flag, not (args.mmu_off and flag == "mmu_cam_m20k"))
        args.seed = WET_WIP_SEED
    elif args.seed is None:
        args.seed = 1
    if args.aica_live_trace_ram and (not (args.wip and args.aica_wave_service) or
            args.action not in {"project", "synth"} or args.package):
        parser.error("--aica-live-trace-ram requires --wip --aica-wave-service with project or synth without --package")
    if args.gdrom_copy_publish and (not args.aica_wave_service or
            args.action not in {"project", "synth"} or args.package):
        parser.error("--gdrom-copy-publish requires --aica-wave-service with project or synth without --package")
    if args.holly_gouraud_reciprocal and not wet and (not args.holly_stream_reciprocal or
            args.action not in {"project", "synth"} or args.package):
        parser.error("--holly-gouraud-reciprocal requires --holly-stream-reciprocal with project or synth without --package")
    if args.holly_stream_reciprocal and not wet and (args.action not in {"project", "synth"} or args.package):
        parser.error("--holly-stream-reciprocal requires project or synth without --package")
    if args.icache_validity_tdp and not wet and (args.action not in {"project", "synth"} or args.package):
        parser.error("--icache-validity-tdp requires project or synth without --package")
    if args.mmu_cam_m20k and not wet and (args.action not in {"project", "synth"} or args.package):
        parser.error("--mmu-cam-m20k requires project or synth without --package")
    if args.gapc_diagnostic and (args.action not in {"project", "synth"} or args.package or not (args.wip and args.aica_audio)):
        parser.error("--gapc-diagnostic requires project or synth with --wip --aica-audio and without --package")
    if args.aica_wave_service and not args.aica_wet_dsp:
        parser.error("--aica-wave-service requires --aica-wet-dsp")
    if args.aica_wet_dsp and not args.aica_audio:
        parser.error("--aica-wet-dsp requires --aica-audio")
    if args.aica_wet_dsp and not wet and (args.action == "build" or args.package):
        parser.error("--aica-wet-dsp supports project and synthesis only")
    if args.aica_audio and not (args.wip and args.aica_sdram and args.native_aica):
        parser.error("--aica-audio requires --wip --native-aica --aica-sdram")
    if args.aica_audio and args.package and args.action != "build":
        parser.error("an AICA audio package requires the build action")
    if args.action == "synth" and not args.aica_audio:
        parser.error("synth is for the --aica-audio diagnostic")
    if args.wip:
        args.gdrom = args.live_video = True
        args.package = (args.action == "build" if wet else
                        (not args.aica_audio or args.action == "build") and not (
                            args.mmu_cam_m20k or args.holly_stream_reciprocal or args.icache_validity_tdp))
    if args.live_video and not args.gdrom:
        parser.error("--live-video requires --gdrom for the guest display timing")
    if args.native_aica and not args.gdrom:
        parser.error("--native-aica requires --gdrom for the remaining G2 host devices")
    if args.aica_sdram and not args.native_aica:
        parser.error("--aica-sdram requires --native-aica")
    if not 1 <= args.seed < 2**31:
        parser.error("the fitter seed must be a positive 32-bit signed integer")
    return args


def main():
    args = parse_args()
    scanout = menu.scanout(ROOT)
    output, archive = args.output.resolve(), args.vendor_archive.resolve()
    if args.action in ("build", "synth"):
        build(args, scanout, archive, output)
    else:
        revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=dreamcast.HERE, text=True).strip()
        prepare(scanout, output, archive, revision, args.seed, gdrom=args.gdrom, live_video=args.live_video, wip=args.wip,
                native_aica=args.native_aica, aica_sdram=args.aica_sdram, aica_audio=args.aica_audio, aica_wet_dsp=args.aica_wet_dsp, aica_wave_service=args.aica_wave_service,
                gapc_diagnostic=args.gapc_diagnostic, mmu_cam_m20k=args.mmu_cam_m20k, mmu_off=getattr(args, "mmu_off", False), stub_serial=getattr(args, "stub_serial", False),
                icache_validity_tdp=args.icache_validity_tdp,
                holly_stream_reciprocal=args.holly_stream_reciprocal,
                holly_gouraud_reciprocal=args.holly_gouraud_reciprocal,
                gdrom_copy_publish_storage=args.gdrom_copy_publish,
                aica_live_trace_ram=args.aica_live_trace_ram,
                wet_wip_profile=args.wet_wip_profile,
                **({"city_renderer": True} if args.holly_city else {}),
                **({"city_preserve_ta_reset": True} if args.city_preserve_ta_reset else {}),
                **({"jtag_loader": False} if args.no_jtag_loader else {}),
                **({"lean_telemetry": True} if args.lean_telemetry else {}),
                **({"no_user_break": True} if args.no_user_break else {}),
                **({"cpu_hdmi": True} if args.cpu_hdmi else {}),
                **({"playable": True} if args.playable else {}))


if __name__ == "__main__":
    main()
