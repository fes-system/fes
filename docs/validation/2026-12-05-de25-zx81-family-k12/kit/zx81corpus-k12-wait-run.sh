#!/bin/bash
# zx81corpus-k12-wait-run.sh RUN HEAD (packages in G: the PR 2610 reseal at b041c4ad): run the ZX81-family corpus claim (main's hil-de25-core.sh at HEAD with the operator hold from
# make-runner.py; smoke + conformance of the four sealed packages, then the hold) once Kit D25 logs FREE. Retries
# when another job wins the lock. Never takes a claimed kit: the runner itself checks the ledger under both locks.
R=/data/de25-zx81-corpus; RUN=${1-}; H=${2-}
[[ "$RUN" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || { echo "bad RUN" >&2; exit 2; }
[[ "$H" =~ ^[0-9a-f]{40}$ ]] || { echo "full HEAD required" >&2; exit 2; }
for attempt in $(seq 1 120); do
  until awk '/^## /{l=$0} END{exit !(l ~ /KIT D25 FREE \(baseline verified\)/)}' /home/deano/kit-status/de25-TRWU8J8G-STATUS.md; do sleep 30; done
  D=$R/$RUN-a$attempt
  [ -e "$D" ] && { echo "refusing to overwrite $D" >&2; exit 1; }
  mkdir -p "$D"; ln -sfn "$D" "$R/$RUN"
  ZX_HOLD_DRIVER=$R/kit2/zx_drv.py ZX_HOLD_CAP=${ZX_HOLD_CAP:-14400} "$R/hil-zx-corpus-k5.sh" D25 zx81-corpus "$H" "$R/G" "$D" > "$D.log" 2>&1
  if [ "$(cat "$D/verdict" 2>/dev/null)" = NOTSTARTED ] && grep -q 'lock busy\|is not FREE' "$D.log"; then sleep 60; continue; fi
  break
done
echo done > "$R/$RUN.finished"
