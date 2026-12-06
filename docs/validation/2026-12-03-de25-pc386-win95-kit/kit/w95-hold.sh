#!/bin/bash
# Operator hold inside hil-w95.sh (#2548 step 3): Windows 95 OSR2.5 from the win95-osr2 drive on the claimed
# pc386 486SX package, to the desktop and its Start menu (win95_hold.py).
set -uo pipefail
R=/data/claude-w95-seal/run
PYTHONPATH="$HOLD_SRC/scripts" timeout -k 30 1500 python3 "$R/win95_hold.py" --api "$HOLD_API" \
  --fogcast "$HOLD_FOGCAST" --target-id "$HOLD_TARGET_ID" --package "$HOLD_PKG" \
  --drive /data/claude-w95-seal/drives/win95-osr2.img --out "$HOLD_D/win95" --video /dev/v4l/by-id/fes-ms2109-hil
rc=$?
echo "win95 rc=$rc"
exit $rc
