#!/usr/bin/env python3
"""Simulate the DE25 PC/XT standard component with GLaBIOS and the FreeDOS floppy.

Checks firmware upload, HPS capture window grants, BIOS POST from SDRAM, FVI1
(640x200 CGA + palette + RAST beacon) raw-frame capture in HPS DDR, CPU-HDMI GP
control, and the FreeDOS floppy upload; `--dos` boots FreeDOS to its `A:\\>`
prompt.
"""
from pathlib import Path
import argparse
import importlib.util
import os
import signal
import subprocess
import sys
import tempfile
import time

HERE = Path(__file__).resolve().parent
BOARD = HERE.parent
ROOT = BOARD.parents[1]
SHARED = BOARD / "shared-rtl"
COMMON = ROOT / "cores/fes-common"
PCXT = ROOT / "cores/fes-pcxt"
sys.path.insert(0, str(ROOT / "scripts"))
import verilator_config  # noqa: E402
WAIVERS = ("WIDTH", "TIMESCALEMOD", "MULTIDRIVEN", "INITIALDLY", "ALWCOMBORDER", "UNOPTFLAT",
           "BLKANDNBLK", "CASEINCOMPLETE", "CASEOVERLAP", "PINCONNECTEMPTY", "DECLFILENAME",
           "UNUSEDSIGNAL", "UNUSEDPARAM", "SYNCASYNCNET", "IMPLICITSTATIC", "VARHIDDEN", "CASEX",
           "BLKSEQ", "MULTITOP", "PINMISSING", "UNDRIVEN", "GENUNNAMED", "SELRANGE", "CMPCONST",
           "PROCASSINIT")


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def firmware_image():
    """The upload image: GLaBIOS top-aligned in the F0000 window, then CGA and MDA fonts."""
    sys.path.insert(0, str(ROOT / "scripts"))
    import pcxt_bios
    import sim_fes_pcxt
    lock = pcxt_bios.json.loads((PCXT / "firmware/hardware-dos.json").read_text())
    bios = pcxt_bios.checked_file(PCXT / lock["bios"]["file"], lock["bios"])
    return pcxt_bios.firmware_window(bios) + sim_fes_pcxt.cga_font() + sim_fes_pcxt.mda_font()


def floppy():
    sys.path.insert(0, str(ROOT / "scripts"))
    import pcxt_bios
    lock = pcxt_bios.json.loads((PCXT / "firmware/hardware-dos.json").read_text())
    return pcxt_bios.checked_file(PCXT / lock["floppy"]["file"], lock["floppy"])


def sources(output):
    """The compiled source set: DE10 machine files as they are, plus the DE25 derivations."""
    build = load(HERE / "build.py", "de25_pcxt_build")
    derive = load(HERE / "derive.py", "de25_pcxt_derive")
    st = load(BOARD / "atari-st/derive.py", "de25_pcxt_st_derive")
    (output / "generated").mkdir(exist_ok=True)
    (output / "generated/fes_de25_hps_window.vh").write_bytes(
        (BOARD / "shared-rtl/generated/fes_de25_hps_window.vh").read_bytes()
    )
    for name, data in derive.control_rom((ROOT.parent.parent / build.UCODE).read_bytes()).items():
        (output / name).write_bytes(data)
    sdram = output / "sdram_addon_port_de25.v"
    sdram.write_bytes(st.retarget_sdram((ROOT / "cores/fes-ramtest/rtl/sdram_addon_port.v").read_bytes())[0])
    pcxt_sys = output / "pcxt_system_de25.sv"
    pcxt_sys.write_bytes(derive.strip_unused_video((PCXT / "rtl/pcxt_system.sv").read_bytes())[0])
    transport = output / "fes_de25_computer_transport.v"
    transport.write_bytes(st.transport((BOARD / "zx81-hps/fes_de25_computer.v").read_bytes())[0])
    return [HERE / "fes_de25_pcxt_standard.v", transport, sdram, pcxt_sys,
            ROOT / "cores/fes-ramtest/rtl/sdram_cas3_capture.v",
            SHARED / "fes_pcxt_core.v", SHARED / "fes_pcxt_firmware.v", SHARED / "fes_gp_crossing.v",
            SHARED / "fes_firmware_upload.v", SHARED / "fes_computer_mailbox.v",
            SHARED / "fes_menu_control.v",
            SHARED / "fes_de25_hps_window_capture.v", SHARED / "fes_de25_raw_capture_dyn.v",
            BOARD / "shared-rtl/fes_de25_hps_window_control.v", COMMON / "rtl/fes_hps_ddr_guard.v",
            BOARD / "scanout/fes_de25_min_session_display.v", BOARD / "scanout/fes_de25_min_scanout.v",
            COMMON / "rtl/fes_display_cdc.v",
            *(verilator_config.config("verilator", lint, output)
              for lint in (PCXT / "sim/chipset.vlt", PCXT / "sim/cpu.vlt")),
            *(PCXT / name for name in build.MACHINE_FILES),
            *(COMMON / name for name in build.COMMON_FILES)]


def includes(output):
    return [output, COMMON / "generated", COMMON / "rtl", SHARED / "generated", BOARD / "zx81-hps",
            BOARD / "scanout", BOARD / "scanout/generated", BOARD / "pc386",
            PCXT / "vendor/kf8255", COMMON / "vendor/kf8253", COMMON / "vendor/kf8259"]


def _stop_child(proc, own_group):
    """Stop the owned child process (or its isolated process group) and reap it."""
    deadline = time.monotonic() + 2.0
    try:
        if own_group:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=max(0.0, deadline - time.monotonic()))
                except subprocess.TimeoutExpired:
                    proc.kill()
        else:
            try:
                os.killpg(proc.pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
            while time.monotonic() < deadline:
                if proc.poll() is not None:
                    try:
                        os.killpg(proc.pid, 0)
                    except ProcessLookupError:
                        break
                time.sleep(0.05)
            try:
                os.killpg(proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            for _ in range(40):
                try:
                    os.killpg(proc.pid, 0)
                except ProcessLookupError:
                    break
                time.sleep(0.05)
    finally:
        if proc.poll() is None:
            try:
                proc.kill()
            except ProcessLookupError:
                pass
        proc.wait()


class _Terminated(BaseException):
    def __init__(self, signum):
        super().__init__(signum)
        self.signum = signum


def _handle_term(signum, _frame):
    raise _Terminated(signum)


def install_signal_handlers():
    signal.signal(signal.SIGTERM, _handle_term)
    signal.signal(signal.SIGINT, _handle_term)


def run_phase(phase, cmd, *, cwd=None):
    """Run one simulation phase with explicit timing and owned-child cleanup."""
    print(f"[phase] {phase}: start", flush=True)
    started = time.monotonic()
    own_group = os.getpgid(0) == os.getpid()
    proc = subprocess.Popen(cmd, cwd=cwd, start_new_session=not own_group)
    try:
        returncode = proc.wait()
    except BaseException as exc:
        _stop_child(proc, own_group)
        elapsed = time.monotonic() - started
        reason = f"signal {exc.signum}" if isinstance(exc, _Terminated) else type(exc).__name__
        print(f"[phase] {phase}: aborted after {elapsed:.2f}s ({reason})", file=sys.stderr, flush=True)
        raise
    elapsed = time.monotonic() - started
    if returncode:
        print(f"[phase] {phase}: failed rc={returncode} after {elapsed:.2f}s", file=sys.stderr, flush=True)
        raise subprocess.CalledProcessError(returncode, cmd)
    print(f"[phase] {phase}: ok in {elapsed:.2f}s", flush=True)


def run(dos=False):
    parent = ROOT / "build/sim/de25-pcxt"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="standard-", dir=parent))
    print(f"DE25 PC/XT simulation directory: {output}", flush=True)
    (output / "firmware.bin").write_bytes(firmware_image())
    (output / "floppy.img").write_bytes(floppy())
    pcxt_sources = sources(output)
    run_phase("pcxt-standard-build",
              ["verilator", "--cc", "--exe", "--build", "-j", "4", "--public-flat-rw", "-O3",
               *["-Wno-" + name for name in WAIVERS if verilator_config.knows("verilator", name)],
               "--top-module", "fes_de25_pcxt_standard", "--Mdir", str(output),
               "-GBUILD_ID=128'h00112233445566778899aabbccddeeff",
               *["-I" + str(path) for path in includes(output)],
               "-CFLAGS", "-O2 -std=c++17", *map(str, pcxt_sources),
               str(HERE / "standard_tb.cpp")],
              cwd=ROOT)
    run_phase("pcxt-standard-sim",
              [str(output / "Vfes_de25_pcxt_standard"), str(output / "firmware.bin"),
               str(output / "floppy.img"), *(["dos"] if dos else [])],
              cwd=output)


def main():
    install_signal_handlers()
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dos", action="store_true", help="boot FreeDOS to its prompt")
    arguments = parser.parse_args()
    run(arguments.dos)


if __name__ == "__main__":
    try:
        main()
    except _Terminated as exc:
        raise SystemExit(128 + exc.signum)
