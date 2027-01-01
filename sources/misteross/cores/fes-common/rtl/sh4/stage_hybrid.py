"""Stage hybrid SH-4 AppCore wrappers for fes_sh7091.sv and fes_sh4_bram_system.sv.

Leaves the canonical sealed fes.dreamcast RTL files untouched in-tree so their
SHA256 digests stay pinned, and writes bridge-enabled copies into <output_dir>.
"""
from pathlib import Path
import sys

HERE = Path(__file__).resolve().parent


def replace_once(text: str, old: str, new: str, label: str) -> str:
    count = text.count(old)
    if count != 1:
        raise ValueError(f"{label}: expected 1 match, found {count}")
    return text.replace(old, new, 1)


def stage_sh7091(text: str) -> str:
    text = replace_once(
        text,
        "    output logic [3:0]  fault,\n"
        "    output logic [31:0] fault_pc,\n"
        "    output logic [31:0] trace_channel2\n"
        ");",
        "    output logic [3:0]  fault,\n"
        "    output logic [31:0] fault_pc,\n"
        "    input  logic        bridge_write,\n"
        "    input  logic        bridge_read,\n"
        "    input  logic [5:0]  bridge_addr,\n"
        "    input  logic [31:0] bridge_wdata,\n"
        "    output logic [31:0] bridge_rdata,\n"
        "    output logic        bridge_rvalid,\n"
        "    output logic [31:0] bridge_status,\n"
        "    output logic [31:0] trace_channel2\n"
        ");",
        "fes_sh7091.sv ports",
    )
    text = replace_once(
        text,
        "    fes_sh4 #(.POST_TA_SQ(POST_TA_SQ), .RESET_PC(RESET_PC), .RESET_CCR(RESET_CCR),",
        "    fes_sh4_bridge #(.POST_TA_SQ(POST_TA_SQ), .RESET_PC(RESET_PC), .RESET_CCR(RESET_CCR),",
        "fes_sh7091.sv cpu module",
    )
    text = replace_once(
        text,
        "        .retired(core_retired), .retired_pc, .fault(core_fault), .fault_pc\n    );",
        "        .retired(core_retired), .retired_pc, .fault(core_fault), .fault_pc,\n"
        "        .bridge_write, .bridge_read, .bridge_addr, .bridge_wdata, .bridge_rdata, .bridge_rvalid, .bridge_status\n"
        "    );",
        "fes_sh7091.sv cpu bridge ports",
    )
    return text


def stage_bram_system(text: str) -> str:
    text = replace_once(
        text,
        "    output logic [32:0] trace_fb_register,\n"
        "    output logic [95:0] trace_c2dma\n"
        ");",
        "    output logic [32:0] trace_fb_register,\n"
        "    input  logic        bridge_write,\n"
        "    input  logic        bridge_read,\n"
        "    input  logic [5:0]  bridge_addr,\n"
        "    input  logic [31:0] bridge_wdata,\n"
        "    output logic [31:0] bridge_rdata,\n"
        "    output logic        bridge_rvalid,\n"
        "    output logic [31:0] bridge_status,\n"
        "    output logic [95:0] trace_c2dma\n"
        ");",
        "fes_sh4_bram_system.sv ports",
    )
    text = replace_once(
        text,
        "        .retired, .retired_pc, .fault, .fault_pc, .trace_channel2\n    );",
        "        .bridge_write, .bridge_read, .bridge_addr, .bridge_wdata, .bridge_rdata, .bridge_rvalid, .bridge_status,\n"
        "        .retired, .retired_pc, .fault, .fault_pc, .trace_channel2\n"
        "    );",
        "fes_sh4_bram_system.sv system_cpu bridge ports",
    )
    return text


def stage(output_dir: Path) -> None:
    output_dir.mkdir(parents=True, exist_ok=True)
    sh7091 = (HERE / "fes_sh7091.sv").read_text(encoding="utf-8")
    bram = (HERE / "fes_sh4_bram_system.sv").read_text(encoding="utf-8")
    (output_dir / "fes_sh7091.sv").write_text(stage_sh7091(sh7091), encoding="utf-8")
    (output_dir / "fes_sh4_bram_system.sv").write_text(stage_bram_system(bram), encoding="utf-8")


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit(f"usage: {sys.argv[0]} <output_dir>")
    stage(Path(sys.argv[1]))
