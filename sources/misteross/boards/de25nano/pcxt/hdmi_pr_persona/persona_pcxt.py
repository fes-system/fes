"""DE25 HDMI+PR persona definition and source staging for PC/XT DOS (0xc0030008).

The PC family owns this directory (ADR 0013), persona wrapper included. The
family's fes/core.toml names this module so the shell build finds it.
"""
from __future__ import annotations

import importlib.util
from pathlib import Path
import shutil


def _load_common():
    path = Path(__file__).resolve().parents[2] / "producers/hdmi_pr_personas/_common.py"
    spec = importlib.util.spec_from_file_location("de25_hdmi_pr_personas_common", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


_common = _load_common()
BOARD = _common.BOARD
SHELL_RTL = _common.SHELL_RTL
ROOT = _common.ROOT
load = _common.load
HERE = Path(__file__).resolve().parent

PERSONA_ID = "pcxt"
SPEC = {
    "hardware_id": 0xc0030008,
    "core_id": "fes.pcxt-dos",
    "revision": "persona_pcxt_b2",
    "entity": "hdmi_pr_realcore_slot_pcxt",
    "capture": "de25-native",
}
SHELL_FILES = (
    "fes_pr_window_capture_arbiter.v",
    "fes_pr_computer_mailbox.v",
    "fes_pr_firmware_upload.v",
)


def source_roots() -> set[str]:
    return {
        "boards/de25nano/pcxt/derive.py",
        "boards/de25nano/pcxt/hdmi_pr_persona",
        "boards/de25nano/machine/window_guard.py",
        "boards/de25nano/shared-rtl/fes_computer_mailbox.v",
        "boards/de25nano/shared-rtl/fes_firmware_upload.v",
        "boards/de25nano/shared-rtl/fes_pcxt_firmware.v",
        "boards/de25nano/shared-rtl/fes_de25_raw_capture_dyn.v",
        "boards/de25nano/shared-rtl/fes_de25_hps_window_capture.v",
        "boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh",
        "cores/fes-pcxt/rtl",
        "cores/fes-pcxt/expansions",
        "cores/fes-pcxt/vendor/kf8255",
        "cores/fes-pcxt/vendor/mcl86",
        "cores/fes-common/vendor/kf8253",
        "cores/fes-common/vendor/kf8259",
        "cores/fes-common/rtl/fes_dma8237.sv",
        "cores/fes-common/rtl/fes_hps_ddr_guard.v",
        "cores/fes-common/generated/fes_computer.vh",
        "cores/fes-common/generated/fes_pcxt_isa.vh",
    }


def stage_sources(project: Path, output: Path) -> str:
    """Stage Stage B2 PC/XT DOS PR persona RTL (HPS DDR window + dynamic raw FVI1 capture) into project/fes_pcxt/."""
    del output
    dst = project / "fes_pcxt"
    dst.mkdir(parents=True, exist_ok=True)
    pcxt_derive = load(BOARD / "pcxt/derive.py", "explore_pcxt_derive")
    pcxt_root = ROOT / "sources/misteross/cores/fes-pcxt"
    common_root = ROOT / "sources/misteross/cores/fes-common"

    for name, data in pcxt_derive.control_rom((pcxt_root / "vendor/mcl86/mcl86_ucode.mem").read_bytes()).items():
        (dst / name).write_bytes(data)
        if name.endswith(".mem"):
            (project / name).write_bytes(data)

    common_sv = (
        "vendor/kf8259/KF8259.sv",
        "vendor/kf8259/KF8259_Bus_Control_Logic.sv",
        "vendor/kf8259/KF8259_Control_Logic.sv",
        "vendor/kf8259/KF8259_In_Service.sv",
        "vendor/kf8259/KF8259_Interrupt_Request.sv",
        "vendor/kf8259/KF8259_Priority_Resolver.sv",
        "vendor/kf8253/KF8253.sv",
        "vendor/kf8253/KF8253_Control_Logic.sv",
        "vendor/kf8253/KF8253_Counter.sv",
        "rtl/fes_dma8237.sv",
    )
    machine_sv = (
        "rtl/pcxt_isa_bridge.sv",
        "rtl/pcxt_isa_boundary.sv",
        "rtl/pcxt_isa_endpoint.sv",
        "expansions/pcxt_isa_probe.sv",
        "expansions/pcxt_6845.sv",
        "expansions/pcxt_display_card.sv",
        "expansions/pcxt_cga_card.sv",
        "expansions/pcxt_mda_card.sv",
        "expansions/pcxt_hercules_card.sv",
        "expansions/pcxt_fdc_card.sv",
        "rtl/pcxt_display_bus.sv",
        "vendor/kf8255/KF8255.sv",
        "vendor/kf8255/KF8255_Control_Logic.sv",
        "vendor/kf8255/KF8255_Group.sv",
        "vendor/kf8255/KF8255_Port.sv",
        "vendor/kf8255/KF8255_Port_C.sv",
        "rtl/pcxt_xtio.sv",
        "rtl/pcxt_xt_keyboard.sv",
        "rtl/pcxt_speaker.sv",
        "rtl/pcxt_motherboard.sv",
        "rtl/pcxt_logic_operand1_mux.sv",
        "vendor/mcl86/mcl86_adder.sv",
        "vendor/mcl86/mcl86_eu_core.sv",
        "vendor/mcl86/mcl86_biu_max.sv",
        "vendor/mcl86/mcl86_ucode.sv",
        "vendor/mcl86/i8088.sv",
        "rtl/pcxt_cpu_bus.sv",
        "rtl/pcxt_cpu.sv",
        "rtl/pcxt_machine.sv",
        "rtl/pcxt_machine_settings.sv",
        "rtl/pcxt_disk_loader.sv",
        "rtl/pcxt_sector_writer.sv",
        "rtl/pcxt_media_arbiter.sv",
        "rtl/pcxt_media_writer.sv",
        "rtl/pcxt_media.sv",
        "rtl/pcxt_boot_media_gate.sv",
        "rtl/pcxt_hid_keyboard.sv",
        "rtl/pcxt_xt_keyboard_bat.sv",
    )
    headers = (
        common_root / "generated/fes_computer.vh",
        common_root / "generated/fes_pcxt_isa.vh",
        BOARD / "shared-rtl/generated/fes_firmware_upload.vh",
        pcxt_root / "vendor/kf8255/KF8255_Definitions.svh",
        common_root / "vendor/kf8253/KF8253_Definitions.svh",
        common_root / "vendor/kf8259/KF8259_Common_Package.svh",
    )
    pr_shared_sv = (
        SHELL_RTL / "fes_pr_computer_mailbox.v",
        SHELL_RTL / "fes_pr_firmware_upload.v",
    )
    shared_inc = (
        BOARD / "shared-rtl/fes_computer_mailbox.v",
        BOARD / "shared-rtl/fes_firmware_upload.v",
    )
    shared_v = (
        BOARD / "shared-rtl/fes_pcxt_firmware.v",
        BOARD / "shared-rtl/fes_de25_raw_capture_dyn.v",
        BOARD / "shared-rtl/fes_de25_hps_window_capture.v",
    )
    slot_v = (
        HERE / "pcxt_pr_window_memory.v",
        SHELL_RTL / "fes_pr_window_capture_arbiter.v",
        HERE / "persona_pcxt_wrapper.v",
    )
    for rel in (
        *headers,
        *shared_inc,
        *pr_shared_sv,
        *shared_v,
        *slot_v,
        *(common_root / p for p in common_sv),
        *(pcxt_root / p for p in machine_sv),
    ):
        shutil.copyfile(rel, dst / rel.name)

    window = load(BOARD / "machine/window_guard.py", "explore_window_guard")
    guard_derived, _ = window.retarget_window_guard(
        (common_root / "rtl/fes_hps_ddr_guard.v").read_bytes()
    )
    (dst / "fes_hps_ddr_guard.v").write_bytes(guard_derived)
    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_pcxt',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
        'set_global_assignment -name VERILOG_MACRO FES_HPS_DDR_GUARD_RESET=1',
    ]
    for sv in (
        *(Path(p).name for p in common_sv),
        *(Path(p).name for p in machine_sv),
        *(p.name for p in pr_shared_sv),
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_pcxt/{sv}')
    for v in (*shared_v, dst / "fes_hps_ddr_guard.v", *slot_v):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_pcxt/{v.name}')
    qsf_lines.append('set_instance_assignment -name MAX_FANOUT 256 -to slot_inst|machine_reset')
    qsf_lines.append('set_instance_assignment -name AUTO_CLOCK_ENABLE_RECOGNITION OFF -to slot_inst|machine|cpu|cpu|u_biu_core')
    return "\n".join(qsf_lines) + "\n"
