#!/bin/bash
# Kit D25 exact-head runs: RUN PR HEAD, one after another. Waits for FREE; retries if another job wins the lock.
R=/data/de25-zx81fam
one() {
  RUN=$1 PR=$2 H=$3
  for attempt in $(seq 1 40); do
    until awk '/^## /{l=$0} END{exit !(l ~ /KIT D25 FREE \(baseline verified\)/)}' /home/deano/kit-status/de25-TRWU8J8G-STATUS.md; do sleep 60; done
    rm -rf "$R/$RUN"; mkdir -p "$R/$RUN"
    "$R/hil-main-13eff0c.sh" D25 "$PR" "$H" "$R/B-hdmi" "$R/$RUN" > "$R/$RUN.log" 2>&1
    if [ "$(cat "$R/$RUN/verdict" 2>/dev/null)" = NOTSTARTED ] && grep -q 'lock busy\|is not FREE' "$R/$RUN.log"; then sleep 120; continue; fi
    break
  done
  echo done > "$R/$RUN.finished"
}
one H3 zx81fam-hdmi 13eff0c06d663342b5fa8bd76583ddf92b746e19
