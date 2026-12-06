#!/bin/bash
# claude_vbe_hil.sh: run the PR head's D25 runner with the VBE hold (hil-vbe.sh) on both sealed pc386
# packages of #2599 when the ledger says FREE. The runner takes both locks and the claim itself. Only a busy
# kit is retried; any other outcome stops for a person to read.
S=/data/claude-vbe-seal; R=$S/run; HEAD=df9197d7c38a51dd9d06e1e9f29bbbf822d384e9
B=$S/hilq/builds/2599-${HEAD:0:8}
LEDGER=/home/deano/kit-status/de25-TRWU8J8G-STATUS.md
grep -q '^DONE ' "$B/core-build.result" || { echo "seal not done" >> $R/attempts.log; exit 4; }
for attempt in $(seq 12 200); do
  until tail -n 1 "$LEDGER" | grep -q "KIT D25 FREE (baseline verified)"; do sleep 60; done
  D=$R/run-$attempt; mkdir -p "$D"
  bash $R/scripts/hil-vbe.sh D25 2599 $HEAD $B "$D" > "$D/runner.log" 2>&1
  rc=$?
  echo "attempt $attempt rc=$rc verdict=$(cat "$D/verdict" 2>/dev/null) $(date -Is)" >> $R/attempts.log
  if [ "$(cat "$D/verdict" 2>/dev/null)" = NOTSTARTED ] && grep -qE "lock busy|ledger is not FREE" "$D/runner.log"; then sleep 120; continue; fi
  break
done
echo "DONE $(date -Is)" >> $R/attempts.log
