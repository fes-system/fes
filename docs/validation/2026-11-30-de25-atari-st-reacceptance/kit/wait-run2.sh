#!/bin/bash
# wait-run.sh: exact-main 3f0965af ST claim (smoke + conformance + Terramex rerun hold) once Kit D25 is FREE; one dir per attempt.
R=/data/de25-st-2481; H=3f0965afa5a8b4b8900fcee31f2432c316982d00; B=/data/de25-st-2481/seal/builds/baseline-st2481-3f0965af
for attempt in $(seq 1 60); do
  until awk "/^## /{l=\$0} END{exit !(l ~ /KIT D25 FREE \\(baseline verified\\)/)}" /home/deano/kit-status/de25-TRWU8J8G-STATUS.md; do sleep 30; done
  D=$R/claim-b$attempt; mkdir -p $D; echo $D > $R/current2
  ST_HOLD_DRIVER=/data/de25-st-t1/kit/st_drv.py ST_HOLD_CAP=14400 "$R/hil-st-corpus.sh" D25 st-reaccept-2481 "$H" "$B" "$D" > "$D.log" 2>&1
  if [ "$(cat "$D/verdict" 2>/dev/null)" = NOTSTARTED ] && grep -q "lock busy\|is not FREE" "$D.log"; then sleep 60; continue; fi
  break
done
echo done > "$R/claim2.finished"
