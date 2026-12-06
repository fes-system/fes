#!/bin/bash
# Operator hold inside hil-vbe.sh (#2217): Fractint (banked) and Duke Nukem 3D (VESA 2.0, LFB) from the vbe
# drive on one claimed pc386 package (vbe_hold.py). HOLD_MODEL names the package's CPU model.
set -uo pipefail
R=/data/claude-vbe-seal/run
PYTHONPATH="$HOLD_SRC/scripts" timeout -k 30 900 python3 "$R/vbe_hold.py" --api "$HOLD_API" \
  --fogcast "$HOLD_FOGCAST" --target-id "$HOLD_TARGET_ID" --package "$HOLD_PKG" --model "$HOLD_MODEL" \
  --drive /home/deano/fes-drives/pc386/fa02bcf63511704a6c4137dde489cbd10f486573c2388aac10c0186722a76bfc.img \
  --out "$HOLD_D/vbe-$HOLD_MODEL" --video /dev/v4l/by-id/fes-ms2109-hil
rc=$?
echo "vbe $HOLD_MODEL rc=$rc"
exit $rc
