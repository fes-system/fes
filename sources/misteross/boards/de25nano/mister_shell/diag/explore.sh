#!/bin/bash
# Diagnostic only (removed before the PR). $1 = run dir.
set -u
[ -n "${FES_SKIP_BUILD:-}" ] || FES_SDC_VARIANT=noin python3 boards/de25nano/mister_shell/build.py build --port boards/de25nano/mister_shell/sim/sdram_probe \
  --core-id mister.sdram-probe --vendor-archive /data/fes-vendor/de25/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip --output "$1/out" || true
P="$1/out/combined/hps/project"; O="$1/out/explore"; mkdir -p "$O"
STA=$(ls /data/altera_pro/*/quartus/bin/quartus_sta | tail -1)
T=$(pwd)/boards/de25nano/mister_shell/diag/explore.tcl
cd "$P" || exit 1
for e in ${FES_EXPS:-ccpp_off ccpp_off_in_s0}; do
  FES_SDC_VARIANT=noin FES_EXP=$e FES_OUT="$O" timeout 1800 "$STA" -t "$T" > "$O/$e.log" 2>&1; echo "$e exit $?"
done
