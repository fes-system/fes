#!/usr/bin/env python3
"""Simulate the DE25 ZX Spectrum standard component with the open diagnostic firmware."""
from pathlib import Path
import argparse
import importlib.util
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
BOARD = HERE.parent
ROOT = BOARD.parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts.verilator_waivers import lint_config  # noqa: E402
SPECTRUM = ROOT / "cores/fes-spectrum/rtl"
SHARED = BOARD / "shared-rtl"
COMMON = ROOT / "cores/fes-common"
Z80 = COMMON / "rtl/z80"
BUILD_ID = "00112233445566778899aabbccddeeff"
MODELS = {"48": [], "128": ["-DSPECTRUM_MODEL_128K=1"], "plus3": ["-DSPECTRUM_MODEL_PLUS3=1"],
          "pentagon": ["-DSPECTRUM_MODEL_PENTAGON=1"]}
# Each model's diagnostic image, RAM banks and disk controller for the bench.
FIRMWARE = {"48": "firmware.rom", "128": "firmware-32k.rom", "plus3": "firmware-64k.rom",
            "pentagon": "firmware-48k.rom"}
BENCH = {"48": "-DSPECTRUM_BANKS=3", "128": "-DSPECTRUM_BANKS=8",
         "plus3": "-DSPECTRUM_BANKS=8 -DSPECTRUM_DISK_UPD765=1",
         "pentagon": "-DSPECTRUM_BANKS=8 -DSPECTRUM_DISK_BETA=1"}
WAIVERS = ("UNUSEDSIGNAL", "UNUSEDPARAM", "UNOPTFLAT", "CASEINCOMPLETE", "CASEOVERLAP", "WIDTHTRUNC",
           "WIDTHEXPAND", "SYNCASYNCNET", "PINCONNECTEMPTY", "DECLFILENAME", "IMPLICITSTATIC",
           "VARHIDDEN", "CASEX", "BLKSEQ", "MULTITOP")


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def sources(output):
    """The compiled source set: DE10 machine files as they are, plus the DE25 derivations."""
    derive = load(HERE / "derive.py", "de25_spectrum_derive")
    machine = output / "spectrum_machine_de25.sv"
    machine.write_bytes(derive.retarget_machine((SPECTRUM / "spectrum_machine.sv").read_bytes())[0])
    derived = [machine]
    for name in derive.RAM_FILES:
        path = output / name.replace(".v", "_de25.v")
        path.write_bytes(derive.retarget_ram(name, (SPECTRUM / name).read_bytes())[0])
        derived.append(path)
    transport = output / "fes_de25_computer_transport.v"
    transport.write_bytes(derive.transport((BOARD / "zx81-hps/fes_de25_computer.v").read_bytes())[0])
    (output / "generated").mkdir(exist_ok=True)
    window_header = BOARD / "shared-rtl/generated/fes_de25_hps_window.vh"
    (output / "generated/fes_de25_hps_window.vh").write_bytes(window_header.read_bytes())
    extra = [HERE / "fes_de25_spectrum_standard.v",
             SHARED / "fes_de25_hps_window_capture.v", SHARED / "fes_de25_raw_capture.v", SHARED / "fes_de25_pcm_capture.v",
             BOARD / "shared-rtl/fes_de25_hps_window_control.v", COMMON / "rtl/fes_hps_ddr_guard.v",
             BOARD / "scanout/fes_de25_min_session_display.v", BOARD / "scanout/fes_de25_min_scanout.v"]
    return [*extra, transport, BOARD / "ramtest/sdram.v",
            HERE / "fes_spectrum_core.v", SHARED / "fes_gp_crossing.v", SHARED / "fes_firmware_upload.v",
            SHARED / "fes_media_sdram.v", HERE / "fes_spectrum_firmware_rom.v",
            SHARED / "fes_computer_mailbox.v", SHARED / "fes_menu_control.v",
            COMMON / "rtl/fes_display_cdc.v", *derived,
            *(SPECTRUM / name for name in (
                "spectrum_ula.sv", "spectrum_contention.sv", "spectrum_snapshot.v",
                "spectrum_beta.sv", "spectrum_fdd.sv", "spectrum_upd765.sv",
                "spectrum_keyboard.v", "spectrum_audio.v")),
            ROOT / "cores/fes-common/rtl/ay/zonx_ay.v",
            *(Z80 / (name + ".sv") for name in
              ("fes_z80_alu", "fes_z80_engine", "fes_z80_bus", "fes_z80_nmos"))]


def includes():
    return [SPECTRUM, COMMON / "generated", COMMON / "rtl", SHARED / "generated",
            BOARD / "zx81-hps", BOARD / "scanout", BOARD / "scanout/generated",
            BOARD / "pc386", Z80]


def run(model, build_id=BUILD_ID):
    diagnostic = ROOT / "build/diagnostics/fes-spectrum"
    subprocess.run([sys.executable, str(ROOT / "cores/fes-spectrum/diagnostic/firmware.py"),
                    "--output-dir", str(diagnostic)], cwd=ROOT, check=True)
    parent = ROOT / "build/sim/de25-spectrum"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix=f"standard-{model}-", dir=parent))
    print(f"DE25 Spectrum simulation directory: {output}", flush=True)
    firmware = diagnostic / FIRMWARE[model]
    flags = f"-O2 {BENCH[model]}"
    for i in range(4):
        offset = 32 - (i + 1) * 8
        flags += f" -DSPECTRUM_BUILD_{i}=0x{build_id[offset:offset+8]}u"
    subprocess.run(["verilator", *lint_config(), "--cc", "--exe", "--build", "-j", "4", "--public-flat-rw", "-O3",
                    "-Wall", *["-Wno-" + name for name in WAIVERS], *MODELS[model],
                    "--top-module", "fes_de25_spectrum_standard", "--Mdir", str(output),
                    "-GSDRAM_POWERUP_CYCLES=16",
                    f"-GBUILD_ID=128'h{build_id}",
                    *["-I" + str(path) for path in [output, *includes()]],
                    "-CFLAGS", flags,
                    *map(str, sources(output)), str(HERE / "standard_tb.cpp")], cwd=ROOT, check=True)
    executable = output / "Vfes_de25_spectrum_standard"
    subprocess.run([str(executable), str(firmware),
                    str(diagnostic / "tape.pzx")], cwd=output, check=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--model", choices=("all", *MODELS), default="all")
    args = parser.parse_args()
    for model in (MODELS if args.model == "all" else (args.model,)):
        run(model)


if __name__ == "__main__":
    main()
