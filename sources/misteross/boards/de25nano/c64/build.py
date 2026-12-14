#!/usr/bin/env python3
"""Integrate the standard Commodore 64 into the managed DE25 GHRD (see ../machine/board.py)."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import importlib.util
import sys

HERE = Path(__file__).resolve().parent
BOARD = "sources/misteross/boards/de25nano/"
CORE = "sources/misteross/cores/fes-c64/rtl/"
COMMON = "sources/misteross/cores/fes-common/"
CPU = COMMON + "rtl/cpu6502/"
NAME = "C64"
DIRECTORY = "c64"
CORE_ID = "fes.c64"
COMPONENT = "fes_de25_c64_standard"
SDC = BOARD + "c64/c64-clocks.sdc"
MODELS = {"pal": None, "nativepal": "FES_DE25_NATIVE_C64"}
# The exact image the upload endpoint takes: BASIC, KERNAL, character and
# 1541 ROMs in c64_rom's order.
FIRMWARE_BYTES = {model: 36864 for model in MODELS}
# Synthesis choices in unchanged DE10 sources that the signoff lint refuses.
# The SID keeps state through a warm reset (the oscillators' phase, as reSID
# does), so its reset is also a hold; mapped onto register clock enables, its
# one reset register drives both synchronous clears and enables (LNT-30010).
# The SID's holds are built in logic instead.
ASSIGNMENTS = (
    ("AUTO_CLOCK_ENABLE_RECOGNITION", "OFF", "core|machine|sid"),
)
# Qsys writes the same peripheral subsystem as for the Spectrum component:
# the two components have the same interfaces. See ../spectrum/build.py.
PARENT_SHA256 = "a08edf0b098e0ddb583a98963efa6bcce1735fc41a0a28c4a9019e2eb27f1ca8"
# C64 machine sources compiled as they are on the DE10. The opt-in reSID
# filter chain is not selected by the package (RESID_FILTER is off), so its
# Cyclone V ROM primitives are not part of the design.
MACHINE_FILES = ("c64_vic_graphics_pixels.sv", "c64_vic_sprite_pixels.sv",
                 "c64_vic_collisions.sv", "c64_vic_fetch.sv", "c64_vic_sprite_fetch.sv",
                 "c64_sid.v", "c64_sid_envelope.sv", "c64_sid_oscillator.sv", "c64_sid_wave_tables.sv",
                 "c64_sid_svf.sv", "c64_cia.v", "c64_drive1541.sv", "c64_via.v", "c64_gcr_read.v",
                 "c64_keyboard.v",
                 "c64_bus.vh", "c64_timing.vh", "c64_sid_combined_waves.vh", "c64_sid_8580_waves.vh", "c64_sid_svf_tables.vh")
CPU_FILES = ("cpu6502.v", "cpu6502_alu.v")
SHARED_FILES = ("fes_c64_core.v", "fes_c64_firmware_rom.v", "fes_media_sdram.v")
WINDOW_SHARED_FILES = ("fes_de25_hps_window_capture.v", "fes_de25_raw_capture.v")
COMMON_FILES = ("derive.py", "build.py")


def is_native_model(model=None):
    return model == "nativepal"


def has_window(model=None):
    return not is_native_model(model)


def minimal_scanout(model=None):
    return not is_native_model(model)


def sdc(model=None):
    return BOARD + "c64/" + ("c64-native-clocks.sdc" if is_native_model(model) else "c64-clocks.sdc")


def sources(model=None):
    base = (
        {BOARD + "c64/" + name for name in COMMON_FILES} |
        {BOARD + "shared-rtl/" + name for name in SHARED_FILES} |
        {CORE + name for name in MACHINE_FILES + ("c64_machine.sv", "c64_vic.v", "c64_ram.v",
                                                 "c64_color_ram.v", "c64_d64_medium.sv")} |
        {BOARD + "ramtest/sdram.v"} |
        {CPU + name for name in CPU_FILES}
    )
    if is_native_model(model):
        return base | {
            BOARD + "c64/" + name
            for name in ("fes_de25_c64_native.v", "fes_de25_c64_native_hw.tcl",
                         "c64-native-clocks.sdc", "fes_de25_c64_picker.v")
        } | {CORE + "c64_frame_store.sv", BOARD + "spectrum/derive.py", NATIVE_HEADER}
    return base | {
        BOARD + "c64/" + name
        for name in ("fes_de25_c64_standard.v", "fes_de25_c64_standard_hw.tcl",
                     "c64-clocks.sdc", "signoff_bases.py")
    } | {BOARD + "shared-rtl/" + name for name in WINDOW_SHARED_FILES} | {
        BOARD + "pc386/fes_de25_hps_window_control.v",
        BOARD + "pc386/generated/fes_de25_hps_window.vh",
        COMMON + "rtl/fes_hps_ddr_guard.v",
    }


NATIVE_HEADER = "sources/misteross/prototypes/de25_board_control/generated/fes_de25_computer.vh"
NATIVE_SOURCES = {BOARD + "spectrum/derive.py", BOARD + "c64/fes_de25_c64_picker.v", NATIVE_HEADER}
SOURCES = sources("pal")


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


board = load(HERE.parent / "machine/board.py", "de25_c64_machine_board")


def component_files(sources, *, native=False):
    """The machine's own component files; the board adds the shared shell."""
    derive = board.module(sources, BOARD + "c64/derive.py", "c64_selected_derive")
    files, derived = {}, {}
    if native:
        files["fes_de25_c64_standard.v"] = sources[BOARD + "c64/fes_de25_c64_native.v"]
        files["fes_de25_c64_standard_hw.tcl"] = sources[BOARD + "c64/fes_de25_c64_native_hw.tcl"]
    else:
        for name in ("fes_de25_c64_standard.v", "fes_de25_c64_standard_hw.tcl"):
            files[name] = sources[BOARD + "c64/" + name]
        for name in WINDOW_SHARED_FILES:
            files[name] = sources[BOARD + "shared-rtl/" + name]
        files["fes_de25_hps_window_control.v"] = sources[BOARD + "pc386/fes_de25_hps_window_control.v"]
        files["fes_hps_ddr_guard.v"] = sources[COMMON + "rtl/fes_hps_ddr_guard.v"]
        files["generated/fes_de25_hps_window.vh"] = sources[BOARD + "pc386/generated/fes_de25_hps_window.vh"]
    for name in SHARED_FILES:
        files[name] = sources[BOARD + "shared-rtl/" + name]
    for name in MACHINE_FILES:
        files[name] = sources[CORE + name]
    for name in CPU_FILES:
        files[name] = sources[CPU + name]
    files["c64_machine_de25.sv"], derived["c64_machine_de25.sv"] = derive.retarget_machine(
        sources[CORE + "c64_machine.sv"], native=native)
    for name in derive.RAM_FILES:
        target = name.replace(".v", "_de25.v")
        files[target], derived[target] = derive.retarget_ram(name, sources[CORE + name])
    files["c64_d64_medium_de25.sv"], derived["c64_d64_medium_de25.sv"] = derive.retarget_medium(
        sources[CORE + "c64_d64_medium.sv"])
    files["fes_de25_sdram.v"] = sources[BOARD + "ramtest/sdram.v"]
    if native:
        files["c64_vic.v"] = sources[CORE + "c64_vic.v"]
        files["c64_frame_store_de25.sv"], derived["c64_frame_store_de25.sv"] = derive.retarget_frame_store(
            sources[CORE + "c64_frame_store.sv"], native=True)
    else:
        files["c64_vic_de25.v"], derived["c64_vic_de25.v"] = derive.retarget_vic(sources[CORE + "c64_vic.v"])
    files["fes_de25_computer_transport.v"], derived["fes_de25_computer_transport.v"] = derive.transport(
        sources[BOARD + "zx81-hps/fes_de25_computer.v"])
    if native:
        spectrum = board.module(sources, BOARD + "spectrum/derive.py", "c64_native_fetch_transport")
        transport, record = spectrum.transport(sources[BOARD + "zx81-hps/fes_de25_computer.v"], native=True)
        name = "fes_de25_computer_transport.v"
        files[name] = transport.replace(b"FES_DE25_NATIVE_SPECTRUM48", b"FES_DE25_NATIVE_C64")
        derived[name] = dict(record, derived_sha256=derive.sha(files[name]))
        files["cpu6502.v"], derived["cpu6502.v"] = derive.retarget_cpu(sources[CPU + "cpu6502.v"])
        header = "generated/fes_native_de25_computer.vh"
        files[header] = sources[NATIVE_HEADER]
        tcl = "fes_de25_c64_standard_hw.tcl"
        files[tcl] += b"\nadd_fileset_file generated/fes_native_de25_computer.vh VERILOG_INCLUDE PATH generated/fes_native_de25_computer.vh\n"
        name = "fes_de25_c64_picker.v"
        files[name] = sources[BOARD + "c64/" + name]
        files[tcl] += b"add_fileset_file fes_de25_c64_picker.v SYSTEM_VERILOG PATH fes_de25_c64_picker.v\n"
    return files, derived


def project_files(sources):
    return {}


def native_controls(build_id, payload_sha256):
    """Reuse the fixed native aperture inventory, with the C64 ROM size."""
    import json
    spectrum = load(HERE.parent / "spectrum/build.py", "c64_native_control_map")
    fields = json.loads(spectrum.native_controls(build_id, payload_sha256))
    fields.update(scope="de25-native-c64-controls-v1", firmware_bytes=FIRMWARE_BYTES["nativepal"])
    return (json.dumps(fields, sort_keys=True, separators=(",", ":")) + "\n").encode()


if __name__ == "__main__":
    board.main(sys.modules[__name__])
