#!/bin/bash
# Operator hold inside hil-pc386-reseal-a.sh: #2405 Phase A (fes.persistence.words) on the reseal package,
# then an 8-minute continuous Serpent Isle HDMI recording for #2453.
set -uo pipefail
R=/data/de25-pc386-reseal
A=$HOLD_D/phase-a
S=$HOLD_D/sirec
mkdir -p "$A" "$S"
env FES_PC386_DRIVES=/home/deano/fes-drives/pc386 PYTHONPATH="$HOLD_SRC/scripts:$HOLD_SRC/sources/misteross" \
  timeout -k 30 1500 python3 "$R/phase_a_only.py" --api "$HOLD_API" --fogcast "$HOLD_FOGCAST" \
    --package "$HOLD_PKG" --video /dev/v4l/by-id/fes-ms2109-hil --out "$A" --kssh /home/deano/lander-hilq/kits/kssh
rc=$?
echo "phase-a rc=$rc"
[ "$rc" = 0 ] && touch "$A/phase-a-pass"
env FES_PC386_DRIVES=/home/deano/fes-drives/pc386 HOLD_WAD=$R/tmp/DOOM.WAD PYTHONPATH="$HOLD_SRC/scripts:$HOLD_SRC/sources/misteross" \
  timeout -k 30 1800 python3 "$R/sirec.py" --api "$HOLD_API" --fogcast "$HOLD_FOGCAST" \
    --package "$HOLD_PKG" --video /dev/v4l/by-id/fes-ms2109-hil --out "$S" --kssh /home/deano/lander-hilq/kits/kssh --seconds 480
src=$?
echo "sirec rc=$src"
# Either failure fails the hold, so a lost recording cannot leave a PASS verdict.
[ "$rc" = 0 ] && [ "$src" = 0 ]
