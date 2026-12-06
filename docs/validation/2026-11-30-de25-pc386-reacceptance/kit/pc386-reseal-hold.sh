#!/bin/bash
# Operator hold inside hil-pc386-reseal.sh's J8G claim: #2424/#2430 conformance
# and the #2405 pc386 acceptance corpus (WfW, U7 BG, U7 SI, U6, DOOM, Wolf3D)
# against the runner's private host. The runner owns claim, software and restore.
set -uo pipefail
R=/data/de25-pc386-reseal
C=$HOLD_D/corpus
mkdir -p "$C"
env FES_PC386_DRIVES=/home/deano/fes-drives/pc386 HOLD_WAD=$R/tmp/DOOM.WAD \
  PYTHONPATH="$HOLD_SRC/scripts:$HOLD_SRC/sources/misteross" \
  timeout -k 30 7200 python3 "$R/run_corpus.py" \
    --api "$HOLD_API" --fogcast "$HOLD_FOGCAST" --config "$HOLD_CONFIG" \
    --status-file "$HOLD_STATUS" --owner Claude-pc386-reseal --package "$HOLD_PKG" \
    --video /dev/v4l/by-id/fes-ms2109-hil --out "$C" \
    --kssh /home/deano/lander-hilq/kits/kssh --kssh-single "$R/kssh-de25.sh" \
    --phases CONF,C,B1,B2,B3,B4,B5
rc=$?
echo "corpus rc=$rc"
[ "$rc" = 0 ] && touch "$C/corpus-pass"
exit "$rc"
