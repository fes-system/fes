#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-or-later
# build_probe.sh ROM.hex OUTDIR [RAM_16K]
# The black-box probe bench (zx80_probe_tb.cpp) on the FES ZX80 machine RTL
# with a 4 KiB ROM image (one hex byte per line). RAM_16K 1 (the
# default) is 16 KiB, 0 the stock 1 KiB.
set -e
HERE=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$2"
# Both paths are relative to the caller.
ROM=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
OUT=$(cd "$2" && pwd)
# The machine keeps the ZX80 ROM at 8192, after the ZX81's.
{ echo '@2000'; cat "$ROM"; } > "$OUT/rom.hex"
cd "$HERE/../../../.."
RTL="cores/fes-common/rtl/z80/fes_z80_alu.sv cores/fes-common/rtl/z80/fes_z80_engine.sv cores/fes-common/rtl/z80/fes_z80_bus.sv cores/fes-common/rtl/z80/fes_z80_nmos.sv"
V=${VERILATOR:-verilator}
PROC=$($V -Wno-PROCASSINIT --version >/dev/null 2>&1 && echo -Wno-PROCASSINIT || true)
LINT=$(python3 scripts/verilator_waivers.py "$V")
"$V" $LINT --cc --exe --build -O3 --top-module zx81_machine -Wall \
  -Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
  -Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
  -Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
  -Wno-CASEX -Wno-BLKSEQ $PROC -CFLAGS -DRAM_16K=${3:-1} \
  "-GFIRMWARE_INIT=\"$OUT/rom.hex\"" \
  -Icores/fes-zx81/generated -Icores/fes-common/rtl/z80 -Icores/fes-zx81/rtl \
  --Mdir "$OUT" \
  cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
  $RTL cores/fes-zx81/rtl/zx81_dpram.v "$HERE/zx80_probe_tb.cpp"
echo "$OUT/Vzx81_machine"
