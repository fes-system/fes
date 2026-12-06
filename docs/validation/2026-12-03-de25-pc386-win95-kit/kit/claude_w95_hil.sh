#!/bin/bash
# claude_w95_hil.sh: once the exact-main 486sx seal is DONE, run main's D25 runner with the Windows 95 hold
# (hil-w95.sh) when the ledger says FREE. The runner takes both locks and the claim itself. Only a busy kit
# is retried; any other outcome stops for a person to read.
S=/data/claude-w95-seal; R=$S/run; HEAD=1e159339e07ddf70533db0f10d6e94242324effc
B=$S/hilq/builds/baseline-w95-${HEAD:0:8}
LEDGER=/home/deano/kit-status/de25-TRWU8J8G-STATUS.md
until grep -q '^DONE ' "$B/core-build.result" 2>/dev/null; do
  grep -q '^FAIL' "$B/core-build.result" 2>/dev/null && { echo "seal failed" >> $R/attempts.log; exit 4; }
  sleep 60
done
for attempt in $(seq 1 200); do
  until tail -n 1 "$LEDGER" | grep -q "KIT D25 FREE (baseline verified)"; do sleep 60; done
  D=$R/run-$attempt; mkdir -p "$D"
  bash $R/scripts/hil-w95.sh D25 2548 $HEAD $B "$D" > "$D/runner.log" 2>&1
  rc=$?
  echo "attempt $attempt rc=$rc verdict=$(cat "$D/verdict" 2>/dev/null) $(date -Is)" >> $R/attempts.log
  if [ "$(cat "$D/verdict" 2>/dev/null)" = NOTSTARTED ] && grep -qE "lock busy|ledger is not FREE" "$D/runner.log"; then sleep 120; continue; fi
  break
done
echo "DONE $(date -Is)" >> $R/attempts.log
