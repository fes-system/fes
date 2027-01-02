#!/usr/bin/env python3
"""Verilator functional bench for Stage B2 PC/XT PR persona (hdmi_pr_realcore_slot_pcxt)."""
from pathlib import Path
import importlib.util
import shutil
import subprocess
import sys
import tempfile

TESTS = Path(__file__).resolve().parent
ROOT = TESTS.parent
BOARD = ROOT / "boards/de25nano"
SHELL = BOARD / "hdmi_pr_shell"
PERSONA = BOARD / "pcxt/hdmi_pr_persona"
CORE = ROOT / "cores/fes-pcxt"
COMMON = ROOT / "cores/fes-common"
SHARED = BOARD / "shared-rtl"

WAIVERS = (
    "UNUSEDSIGNAL", "UNUSEDPARAM", "UNOPTFLAT", "CASEINCOMPLETE", "CASEOVERLAP",
    "WIDTHTRUNC", "WIDTHEXPAND", "SYNCASYNCNET", "PINCONNECTEMPTY", "DECLFILENAME",
    "IMPLICITSTATIC", "VARHIDDEN", "CASEX", "BLKSEQ", "BLKANDNBLK", "MULTITOP",
    "IMPLICIT", "PINMISSING", "WIDTH", "UNDRIVEN", "LATCH", "MULTIDRIVEN", "COMBDLY",
    "INITIALDLY", "SELRANGE", "TIMESCALEMOD", "UNUSEDGENVAR", "GENUNNAMED",
    "ASCRANGE", "LITENDIAN", "PROCASSWIRE",
)
OPTIONAL_WAIVERS = ("PROCASSINIT", "SIMILARNAME")

MACHINE_FILES = (
    "rtl/pcxt_isa_bridge.sv", "rtl/pcxt_isa_boundary.sv", "rtl/pcxt_isa_endpoint.sv",
    "expansions/pcxt_isa_probe.sv", "expansions/pcxt_6845.sv", "expansions/pcxt_display_card.sv",
    "expansions/pcxt_cga_card.sv", "expansions/pcxt_mda_card.sv", "expansions/pcxt_hercules_card.sv",
    "expansions/pcxt_fdc_card.sv", "rtl/pcxt_display_bus.sv",
    "vendor/kf8255/KF8255.sv", "vendor/kf8255/KF8255_Control_Logic.sv",
    "vendor/kf8255/KF8255_Group.sv", "vendor/kf8255/KF8255_Port.sv", "vendor/kf8255/KF8255_Port_C.sv",
    "rtl/pcxt_xtio.sv", "rtl/pcxt_xt_keyboard.sv", "rtl/pcxt_speaker.sv", "rtl/pcxt_motherboard.sv",
    "rtl/pcxt_logic_operand1_mux.sv",
    "vendor/mcl86/mcl86_adder.sv", "vendor/mcl86/mcl86_eu_core.sv",
    "vendor/mcl86/mcl86_biu_max.sv", "vendor/mcl86/mcl86_ucode.sv", "vendor/mcl86/i8088.sv",
    "rtl/pcxt_cpu_bus.sv", "rtl/pcxt_cpu.sv", "rtl/pcxt_machine.sv",
    "rtl/pcxt_machine_settings.sv", "rtl/pcxt_disk_loader.sv",
    "rtl/pcxt_sector_writer.sv", "rtl/pcxt_media_arbiter.sv",
    "rtl/pcxt_media_writer.sv", "rtl/pcxt_media.sv", "rtl/pcxt_boot_media_gate.sv",
    "rtl/pcxt_hid_keyboard.sv", "rtl/pcxt_xt_keyboard_bat.sv",
)
COMMON_FILES = (
    "vendor/kf8259/KF8259.sv", "vendor/kf8259/KF8259_Bus_Control_Logic.sv",
    "vendor/kf8259/KF8259_Control_Logic.sv", "vendor/kf8259/KF8259_In_Service.sv",
    "vendor/kf8259/KF8259_Interrupt_Request.sv", "vendor/kf8259/KF8259_Priority_Resolver.sv",
    "vendor/kf8253/KF8253.sv", "vendor/kf8253/KF8253_Control_Logic.sv", "vendor/kf8253/KF8253_Counter.sv",
    "rtl/fes_dma8237.sv",
)


def load_derive(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def main():
    derive = load_derive(BOARD / "pcxt/derive.py", "pcxt_derive")
    window = load_derive(BOARD / "machine/window_guard.py", "window_guard")
    rom_files = derive.control_rom((CORE / "vendor/mcl86/mcl86_ucode.mem").read_bytes())

    parent = ROOT / "build/sim/de25-hdmi-pr-pcxt"
    parent.mkdir(parents=True, exist_ok=True)
    work = Path(tempfile.mkdtemp(prefix="pcxt-pr-", dir=parent))
    try:
        for name, data in rom_files.items():
            (work / name).write_bytes(data)
        guard_derived, _ = window.retarget_window_guard(
            (COMMON / "rtl/fes_hps_ddr_guard.v").read_bytes()
        )
        (work / "fes_hps_ddr_guard.v").write_bytes(guard_derived)

        sources = [
            PERSONA / "persona_pcxt_wrapper.v",
            PERSONA / "pcxt_pr_window_memory.v",
            SHELL / "fes_pr_window_capture_arbiter.v",
            SHELL / "fes_pr_firmware_upload.v",
            SHELL / "fes_pr_computer_mailbox.v",
            SHARED.parent / "pcxt/fes_pcxt_firmware.v",
            SHARED / "fes_de25_raw_capture_dyn.v",
            SHARED / "fes_de25_hps_window_capture.v",
            work / "fes_hps_ddr_guard.v",
            *(CORE / path for path in MACHINE_FILES),
            *(COMMON / path for path in COMMON_FILES),
        ]
        includes = [
            work,
            SHELL,
            SHARED,
            SHARED / "generated",
            BOARD / "pcxt",
            COMMON / "generated",
            COMMON / "rtl",
            COMMON / "vendor/kf8253",
            COMMON / "vendor/kf8259",
            CORE / "vendor/kf8255",
        ]
        extra = [
            w for w in OPTIONAL_WAIVERS
            if subprocess.run(["verilator", f"-Wno-{w}", "--version"],
                              stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0
        ]
        subprocess.run(
            ["verilator", "--cc", "--exe", "--build", "-j", "4", "-O3", "-Wall",
             *["-Wno-" + w for w in (*WAIVERS, *extra)],
             "-DFES_HPS_DDR_GUARD_RESET=1",
             "--top-module", "hdmi_pr_realcore_slot_pcxt",
             "--Mdir", str(work),
             *["-I" + str(p) for p in includes],
             "-CFLAGS", "-O2",
             *map(str, sources),
             str(TESTS / "sim_pcxt_pr_tb.cpp")],
            cwd=work, check=True,
        )
        subprocess.run([str(work / "Vhdmi_pr_realcore_slot_pcxt")], cwd=work, check=True)
    finally:
        shutil.rmtree(work, ignore_errors=True)


if __name__ == "__main__":
    main()
