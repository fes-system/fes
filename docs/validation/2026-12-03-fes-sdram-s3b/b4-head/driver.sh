#!/bin/bash
# s3b-b4-d25-run.sh: wait for J8G FREE, then run main's D25 runner on PR 2658 merged-head R52
# packages, retrying only when it loses the claim race.
set -u
E=/home/deano/fes-scratch/fes-sdram-s3b-b4head
RUNNER=/home/deano/fes-scratch/fes-sdram-s3b/scripts/powerboat/hil-de25-core.sh
HEAD=1e0dd45b638cbba82ce4d73f5aa1328f33ca2b6c
STATUS=/home/deano/kit-status/de25-TRWU8J8G-STATUS.md
for attempt in $(seq 1 60); do
  until [[ "$(awk '/^## /{l=$0} END{print l}' "$STATUS")" == *"KIT D25 FREE (baseline verified)"* ]]; do sleep 20; done
  D=$E/run-$(date -u +%Y%m%dT%H%M%SZ)
  echo "$D" > $E/current-run
  bash "$RUNNER" D25 2658 "$HEAD" "$E/b" "$D" > "$D.console" 2>&1
  rc=$?
  if [ "$(cat "$D/verdict" 2>/dev/null)" = NOTSTARTED ] && grep -qE 'lock busy|ledger is not FREE' "$D.console"; then
    echo "attempt $attempt lost the claim race; retrying"; rm -f $E/current-run; continue
  fi
  echo "finished rc=$rc"; exit $rc
done
echo "gave up after 60 lost races"; exit 4
