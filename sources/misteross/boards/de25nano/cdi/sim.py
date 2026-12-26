#!/usr/bin/env python3
"""Simulate the DE25 CD-i standard component through its computer slave.

The component (the shell, the player and the board SDRAM controller) runs
against two timing-checking SDRAM chip models, with the chips' timing from
the part tables and the read sample of scripts/sim_fes_cdi.py's core bench.
"""
from pathlib import Path
import re
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
BOARD = HERE.parent
ROOT = BOARD.parents[1]
SHARED = BOARD / "shared-rtl"
COMMON = ROOT / "cores/fes-common"
sys.path.insert(0, str(ROOT))
import scripts.sim_fes_cdi as cdi  # noqa: E402
import scripts.sim_fes_sdram as sdram  # noqa: E402
sys.path.insert(0, str(ROOT / "scripts"))
import verilator_config  # noqa: E402
sys.path.insert(0, str(BOARD / "machine"))
import transport as computer_transport  # noqa: E402
import importlib.util  # noqa: E402
_spec = importlib.util.spec_from_file_location("pc386_derive", BOARD / "pc386/derive.py")
pc386_derive = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(pc386_derive)
WAIVERS = ("WIDTH", "TIMESCALEMOD", "MULTIDRIVEN", "INITIALDLY", "ALWCOMBORDER", "UNOPTFLAT",
           "BLKANDNBLK", "CASEINCOMPLETE", "CASEOVERLAP", "PINCONNECTEMPTY", "DECLFILENAME",
           "UNUSEDSIGNAL", "UNUSEDPARAM", "SYNCASYNCNET", "IMPLICITSTATIC", "VARHIDDEN", "CASEX",
           "BLKSEQ", "MULTITOP", "PINMISSING", "UNDRIVEN", "GENUNNAMED", "WIDTHEXPAND", "WIDTHTRUNC")


def sources(output):
    (output / "generated").mkdir(exist_ok=True)
    (output / "generated/fes_de25_hps_window.vh").write_bytes(
        (BOARD / "shared-rtl/generated/fes_de25_hps_window.vh").read_bytes())
    transport = output / "fes_de25_computer_transport.v"
    guard = output / "fes_hps_ddr_guard.v"
    guard.write_bytes(pc386_derive.retarget_window_guard((COMMON / "rtl/fes_hps_ddr_guard.v").read_bytes())[0])
    transport.write_bytes(computer_transport.transport((BOARD / "zx81-hps/fes_de25_computer.v").read_bytes())[0])
    return [HERE / "cdi_standard_bench.sv", HERE / "fes_de25_cdi_standard.v", transport,
            SHARED / "fes_cdi_core.sv", SHARED / "fes_gp_crossing.v", SHARED / "fes_firmware_upload.v",
            SHARED / "fes_computer_mailbox.v", SHARED / "fes_menu_control.v",
            SHARED / "fes_de25_hps_window_capture.v", SHARED / "fes_de25_raw_capture_dyn.v",
            BOARD / "pc386/fes_de25_hps_window.v", BOARD / "pc386/fes_de25_window_arbiter.v",
            BOARD / "pc386/fes_de25_window_unpack.v", cdi.RTL / "cdi_disc_ring.sv",
            ROOT / "cores/fes-pc386/rtl/pc386_atapi_media.sv", cdi.RUNTIME / "native/atapi_cd.cpp",
            ROOT / "cores/fes-pc386/rtl/pc386_native_pcm.sv", cdi.RUNTIME / "linux/audio_tap.cpp",
            BOARD / "shared-rtl/fes_de25_hps_window_control.v", guard,
            BOARD / "scanout/fes_de25_min_session_display.v", BOARD / "scanout/fes_de25_min_scanout.v",
            COMMON / "rtl/fes_display_cdc.v",
            *cdi.MACHINE, cdi.RTL / "cdi_pointer.sv", cdi.RTL / "cdi_memory.sv", cdi.RTL / "cdi_core.sv", *cdi.FMV,
            cdi.SDRAM_RTL / "fes_sdram.v", cdi.SDRAM_RTL / "fes_sdram_de25.v",
            cdi.SDRAM_SIM / "fes_sdram_chip.v", HERE / "standard_tb.cpp"]


def includes(output):
    return [output, COMMON / "generated", COMMON / "rtl", SHARED / "generated", BOARD / "zx81-hps",
            BOARD / "scanout", BOARD / "scanout/generated", BOARD / "pc386"]


def plain_verilog(sources, output):
    """Parse each file the component adds as VERILOG as Verilog-2005, as Quartus
    compiles it: the bench builds everything as SystemVerilog, which would pass
    a SystemVerilog cast that Quartus refuses."""
    tcl = (HERE / "fes_de25_cdi_standard_hw.tcl").read_text()
    names = {"fes_de25_cdi_standard.v"}
    for block in re.findall(r"foreach file \{([^}]*)\} \{\s*add_fileset_file \$file VERILOG PATH", tcl):
        names |= set(block.split())
    by_name = {Path(path).name: Path(path) for path in sources}
    missing = names - set(by_name)
    if missing:
        raise SystemExit("de25 cd-i standard: VERILOG files the sim does not build: " + ", ".join(sorted(missing)))
    for name in sorted(names):
        result = subprocess.run(["verilator", "--lint-only", "--language", "1364-2005", "-Wno-fatal",
                                 *("-I" + str(path) for path in includes(output)), str(by_name[name])],
                                capture_output=True, text=True)
        # The include path also finds the modules it instances, some of them
        # SystemVerilog: only this file's own errors count.
        errors = [line for line in result.stderr.splitlines()
                  if line.startswith("%Error: " + str(by_name[name]) + ":")
                  and "Cannot find file containing module" not in line]
        if errors:
            raise SystemExit("de25 cd-i standard: " + name + " is not Verilog-2005:\n" + "\n".join(errors))


def run():
    parts, boards = sdram.load_parts()
    capture = ((2 * 3 - 1) * cdi.CORE_CLK_PS // 2 + cdi.CORE_READ_SAMPLE_PS) % cdi.CORE_CLK_PS
    spec = sdram.case("cdi-standard", "de25-board", "de25-board", cdi.CORE_CLK_PS, de25_phy=1,
                      override={"CAS": 3, "READ_SAMPLE_PS": cdi.CORE_READ_SAMPLE_PS, "CAPTURE_PS": capture,
                                "BANK_LOW": 0, "REFRESH_POSTPONE": 8})
    params, _ = sdram.parameters(spec, parts, boards)
    params["STEPS"] = cdi.CORE_STEPS
    declared = set(re.findall(r"\b([A-Z][A-Z0-9_]*) = ", (HERE / "cdi_standard_bench.sv").read_text()))
    cap_step = round(capture * cdi.CORE_STEPS / cdi.CORE_CLK_PS) % cdi.CORE_STEPS or cdi.CORE_STEPS
    parent = ROOT / "build/sim/de25-cdi"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="standard-", dir=parent))
    files = sources(output)
    plain_verilog(files, output)
    subprocess.run(["verilator", "--cc", "--exe", "--build", "-j", "8", "-O3",
                    *["-Wno-" + name for name in WAIVERS if verilator_config.knows("verilator", name)],
                    "--no-assert-case", "--top-module", "cdi_standard_bench", "--Mdir", str(output),
                    "-GBUILD_ID=128'h00112233445566778899aabbccddeeff",
                    *(f"-G{k}={v}" for k, v in params.items() if k in declared),
                    *["-I" + str(path) for path in includes(output)],
                    "-CFLAGS", f"-O2 -std=c++17 -DSTEPS={cdi.CORE_STEPS} -DCAP_STEP={cap_step} "
                    f"-I{cdi.RUNTIME} -I{cdi.RUNTIME.parent / 'include'} -D_FILE_OFFSET_BITS=64 -pthread", "-LDFLAGS", "-pthread",
                    *map(str, files)], check=True, cwd=ROOT)
    subprocess.run([str(output / "Vcdi_standard_bench")], check=True, cwd=output)


if __name__ == "__main__":
    run()
