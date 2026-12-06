#!/bin/bash
# Run the pc386 reseal HIL (smoke + conformance + #2405 Phase A hold) once Kit D25 is FREE.
# Each attempt gets its own directory A1-<n>; nothing is deleted. A lost lock race retries.
R=/data/de25-pc386-reseal
H=3f0965afa5a8b4b8900fcee31f2432c316982d00
for attempt in $(seq 1 60); do
  until awk "/^## /{l=\$0} END{exit !(l ~ /KIT D25 FREE \\(baseline verified\\)/)}" /home/deano/kit-status/de25-TRWU8J8G-STATUS.md; do sleep 60; done
  RUN=A1-$attempt
  mkdir -p "$R/$RUN"
  ln -sfn "$R/$RUN" "$R/A1"
  "$R/hil-pc386-reseal-a.sh" D25 pc386-reseal-2481 "$H" "$R/B" "$R/$RUN" > "$R/$RUN.log" 2>&1
  if [ "$(cat "$R/$RUN/verdict" 2>/dev/null)" = NOTSTARTED ] && grep -q "lock busy\|is not FREE" "$R/$RUN.log"; then sleep $((60 + RANDOM % 120)); continue; fi
  break
done
echo "$RUN" > "$R/A1.finished"
