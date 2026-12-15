#!/usr/bin/env python3
"""Simulate the DE25 Commodore 64 standard component with the open diagnostic firmware and disk."""
import argparse
from pathlib import Path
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
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts.verilator_waivers import lint_config  # noqa: E402
C64 = ROOT / "cores/fes-c64/rtl"
SHARED = BOARD / "shared-rtl"
COMMON = ROOT / "cores/fes-common"
WAIVERS = ("UNUSEDSIGNAL", "UNUSEDPARAM", "UNOPTFLAT", "CASEINCOMPLETE", "CASEOVERLAP", "WIDTHTRUNC",
           "WIDTHEXPAND", "SYNCASYNCNET", "PINCONNECTEMPTY", "DECLFILENAME", "IMPLICITSTATIC",
           "VARHIDDEN", "CASEX", "BLKSEQ", "MULTITOP", "UNDRIVEN")


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def sources(output, native):
    """The compiled source set: DE10 machine files as they are, plus the DE25 derivations."""
    build = load(HERE / "build.py", "de25_c64_build_sources")
    model = "nativepal" if native else "pal"
    captured = build.board.capture(build, native=native, model=model)
    staged, _, _ = build.board.component_files(build, captured, native=native, model=model)
    paths = []
    for name, data in staged.items():
        path = output / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
        if path.suffix in (".sv", ".v"):
            paths.append(path)
    return paths


def includes(native=False):
    paths = [C64, COMMON / "generated", COMMON / "rtl", SHARED / "generated",
             BOARD / "zx81-hps", BOARD / "scanout", BOARD / "scanout/generated"]
    if not native:
        paths.append(BOARD / "pc386/generated")
    return paths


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


def main():
    install_signal_handlers()
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--native", action="store_true")
    native = parser.parse_args().native
    diagnostic = ROOT / "build/diagnostics/fes-c64-de25"
    diagnostic.mkdir(parents=True, exist_ok=True)
    # The DE25 sockets are vacant, so the firmware skips its cartridge stages.
    run_phase("c64-diagnostic-firmware",
              [sys.executable, str(ROOT / "cores/fes-c64/diagnostic/firmware.py"),
               "--output-dir", str(diagnostic), "--without-cartridges"],
              cwd=ROOT)
    run_phase("c64-diagnostic-disk",
              [sys.executable, str(ROOT / "cores/fes-c64/diagnostic/disk.py"),
               "--output", str(diagnostic / "disk.d64"), "--hex-output", str(diagnostic / "disk.hex")],
              cwd=ROOT)
    parent = ROOT / "build/sim/de25-c64"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="standard-", dir=parent))
    print(f"DE25 C64 simulation directory: {output}", flush=True)
    link, defines, flags = [], [], "-O2"
    if native:
        firmware = ROOT.parents[1] / "platform/embedded/firmware"
        flags += f" -DC64_NATIVE -I{firmware}"
        defines = ["-DFES_DE25_NATIVE_C64=1", "-Wno-PINMISSING"]
        objects = []
        for name in ("nano_fabric_stop", "nano_probe_stop"):
            obj = output / (name + ".o")
            run_phase(f"c64-native-cc-{name}",
                      ["cc", "-std=c11", "-Wall", "-Wextra", "-Werror", "-I", str(firmware),
                       "-c", str(firmware / (name + ".c")), "-o", str(obj)])
            objects.append(str(obj))
        link = ["-LDFLAGS", " ".join(objects)]
    staged_sources = sources(output, native)
    run_phase("c64-standard-build",
              ["verilator", *lint_config(), "--cc", "--exe", "--build", "-j", "4", "--public-flat-rw", "-O3",
               "-Wall", *["-Wno-" + name for name in WAIVERS],
               *defines, "--top-module", "fes_de25_c64_standard", "--Mdir", str(output),
               "-GBUILD_ID=128'h00112233445566778899aabbccddeeff", "-GSDRAM_POWERUP_CYCLES=16",
               *["-I" + str(path) for path in ([output] + includes(native))],
               "-CFLAGS", flags, *link,
               *map(str, staged_sources), str(HERE / "standard_tb.cpp")],
              cwd=ROOT)
    run_phase("c64-standard-sim",
              [str(output / "Vfes_de25_c64_standard"), str(diagnostic / "firmware.bin"),
               str(diagnostic / "disk.d64")],
              cwd=output)
    # The DE10 frame-store bench against the derived store: page handoff at
    # several producer rates, reader coherence and every stored address.
    frame = output / "frame"
    frame.mkdir()
    derive = load(HERE / "derive.py", "de25_c64_frame_derive")
    store = frame / "c64_frame_store.sv"
    store.write_bytes(derive.retarget_frame_store((C64 / "c64_frame_store.sv").read_bytes(), native=native)[0])
    run_phase("c64-frame-build",
              ["verilator", *lint_config(), "--cc", "--exe", "--build", "-O2", "-Wall",
               *["-Wno-" + name for name in WAIVERS], "-Wno-MULTIDRIVEN",
               "--top-module", "c64_frame_store", "--Mdir", str(frame), str(store),
               str(ROOT / "cores/fes-c64/sim/frame_tb.cpp")],
              cwd=ROOT)
    run_phase("c64-frame-sim", [str(frame / "Vc64_frame_store")], cwd=frame)


if __name__ == "__main__":
    try:
        main()
    except _Terminated as exc:
        raise SystemExit(128 + exc.signum)
