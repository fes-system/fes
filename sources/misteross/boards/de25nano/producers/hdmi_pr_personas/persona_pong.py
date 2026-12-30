"""DE25 HDMI+PR persona definition and source staging for Pong (0xc0030004)."""
from __future__ import annotations

import importlib.util
from pathlib import Path
import shutil


def _load_common():
    path = Path(__file__).resolve().parent / "_common.py"
    spec = importlib.util.spec_from_file_location("de25_hdmi_pr_personas_common", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


_common = _load_common()
BOARD = _common.BOARD
SHELL_RTL = _common.SHELL_RTL
ROOT = _common.ROOT

PERSONA_ID = "pong"
SPEC = {
    "hardware_id": 0xc0030004,
    "core_id": "fes.pong",
    "revision": "persona_pong_b2",
    "entity": "hdmi_pr_realcore_slot_pong",
    "capture": "de25-native",
}
SHELL_FILES = ("persona_pong_wrapper.v",)


def source_roots() -> set[str]:
    return {
        "boards/de25nano/machine/window_guard.py",
        "boards/de25nano/shared-rtl/fes_de25_hps_window_capture.v",
        "boards/de25nano/shared-rtl/fes_de25_raw_capture.v",
        "cores/pong/rtl/pong_game.sv",
        "cores/fes-pong/rtl/fes_gp.v",
        "cores/fes-pong/generated/fes_gp.vh",
        "cores/fes-common/rtl/fes_hps_ddr_guard.v",
    }


def retarget_fes_gp_sync_reset(source: bytes) -> bytes:
    """Add synchronous PR-slot reset to fes_gp so Agilex 5 PR clears retained state."""
    replacements = (
        (b"    input  wire         clk,\n",
         b"    input  wire         clk,\n    input  wire         reset,\n", 1),
        (b"    always @(posedge clk) begin\n"
         b"        request_meta <= request_toggle;\n"
         b"        request_sync <= request_meta;\n",
         b"    always @(posedge clk) begin\n"
         b"        if (reset) begin\n"
         b"            request_meta <= 1'b0;\n"
         b"            request_sync <= 1'b0;\n"
         b"            acknowledged_toggle <= 1'b0;\n"
         b"            response_error <= 1'b0;\n"
         b"            response_data <= 16'h0000;\n"
         b"            game_reset <= 1'b1;\n"
         b"            buttons <= 8'h00;\n"
         b"            game_frozen <= 1'b0;\n"
         b"            speed_word <= 16'd1;\n"
         b"            best_rally <= 16'd0;\n"
         b"            current_rally <= 16'd0;\n"
         b"            snapshot_speed <= 16'd1;\n"
         b"            snapshot_best <= 16'd0;\n"
         b"            staged_speed <= 16'd1;\n"
         b"            staged_best <= 16'd0;\n"
         b"            staged_valid <= 2'b00;\n"
         b"            staging_open <= 1'b0;\n"
         b"            freeze_pending <= 2'd0;\n"
         b"        end else begin\n"
         b"        request_meta <= request_toggle;\n"
         b"        request_sync <= request_meta;\n", 1),
        (b"            endcase\n        end\n    end\nendmodule\n",
         b"            endcase\n        end\n        end\n    end\nendmodule\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"fes_gp sync-reset contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def stage_sources(project: Path, output: Path) -> str:
    """Stage single-clock Pong RTL + sync-reset fes_gp + FVI1 raw capture into project/fes_pong/."""
    del output
    dst = project / "fes_pong"
    dst.mkdir(parents=True, exist_ok=True)
    common_rtl = ROOT / "sources/misteross/cores/fes-common/rtl"
    (dst / "fes_gp.v").write_bytes(
        retarget_fes_gp_sync_reset((ROOT / "sources/misteross/cores/fes-pong/rtl/fes_gp.v").read_bytes())
    )
    window = _common.load(BOARD / "machine/window_guard.py", "explore_window_guard_pong")
    guard_derived, _ = window.retarget_window_guard(
        (common_rtl / "fes_hps_ddr_guard.v").read_bytes()
    )
    (dst / "fes_hps_ddr_guard.v").write_bytes(guard_derived)
    for rel in (
        ROOT / "sources/misteross/cores/pong/rtl/pong_game.sv",
        ROOT / "sources/misteross/cores/fes-pong/generated/fes_gp.vh",
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        BOARD / "shared-rtl/fes_de25_raw_capture.v",
        BOARD / "shared-rtl/fes_de25_hps_window_capture.v",
        SHELL_RTL / "persona_pong_wrapper.v",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_pong',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
        'set_global_assignment -name VERILOG_MACRO FES_HPS_DDR_GUARD_RESET=1',
        'set_global_assignment -name SYSTEMVERILOG_FILE fes_pong/pong_game.sv',
        'set_global_assignment -name SYSTEMVERILOG_FILE fes_pong/fes_gp.v',
    ]
    for v in (
        "fes_de25_raw_capture.v",
        "fes_hps_ddr_guard.v",
        "fes_de25_hps_window_capture.v",
        "persona_pong_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_pong/{v}')
    return "\n".join(qsf_lines) + "\n"
