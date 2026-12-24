#!/usr/bin/env python3
"""Boot the real ZX81 on the DE25 shell with digital board-boundary models."""
from pathlib import Path
import subprocess
import sys
import tempfile
import time

from build import retarget_ram, retarget_video
import firmware

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts.verilator_waivers import lint_config  # noqa: E402
ZX81 = ROOT / "cores/fes-zx81/rtl"
SHARED_RTL = HERE.parent / "shared-rtl"
Z80 = ROOT / "cores/fes-common/rtl/z80"


def main():
    parent = ROOT / "build/sim/de25-zx81"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="board-", dir=parent))
    ram = output / "zx81_dpram_de25.v"
    video = output / "zx81_video_720p_de25.v"
    ram.write_bytes(retarget_ram((ZX81 / "zx81_dpram.v").read_bytes())[0])
    video.write_bytes(retarget_video((ZX81 / "zx81_video_720p.v").read_bytes())[0])
    captured = {name: (ROOT.parents[1] / name).read_bytes() for name in firmware.INPUTS}
    generated, record = firmware.generate(captured, output / "firmware")
    (output / "zx8x.hex").write_bytes(generated["zx8x.hex"])
    (output / "zx81_firmware.hpp").write_bytes(firmware.simulation_header(record))
    sources = [HERE / "top.v", HERE / "sim_models.v",
               HERE.parent / "hps/fes_de25_top_reset.v",
               HERE / "keyboard.v", SHARED_RTL / "zx81_machine_clock.v",
               SHARED_RTL / "zx81_machine.sv", ram, video]
    sources += [Z80 / (name + ".sv") for name in
                ("fes_z80_alu", "fes_z80_engine", "fes_z80_bus", "fes_z80_nmos")]
    # QUARTUS is deliberately absent: the real RAM's matching registered-read
    # behavioral branch loads the assembled first-party ROM. No CPU/firmware model.
    subprocess.run(["verilator", *lint_config(), "--cc", "--exe", "--build", "-j", "2",
                    "--public-flat-rw", "-O3", "--top-module", "de25nano_zx81",
                    "-Wno-UNOPTFLAT", "-Wno-CASEINCOMPLETE", "-Wno-WIDTHTRUNC",
                    "-Wno-WIDTHEXPAND", "-Wno-PINCONNECTEMPTY", "-Wno-IMPLICITSTATIC",
                    "-Wno-CASEX", "-I" + str(ZX81), "-I" + str(Z80),
                    "-CFLAGS", "-O2 -I" + str(output), "--Mdir", str(output),
                    *map(str, sources), str(HERE / "board_tb.cpp")],
                   cwd=ROOT, check=True)
    started = time.monotonic()
    subprocess.run([str(output / "Vde25nano_zx81")], cwd=output, check=True)
    print(f"DE25 ZX81 board simulation elapsed: {time.monotonic() - started:.3f} seconds", flush=True)


if __name__ == "__main__":
    main()
