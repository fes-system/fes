#!/bin/bash
# zx81-release-verify.sh (env RD, HH): a corpus run that stopped before any kit change but left its IN USE line. Verify the D25 baseline with the runner's own snapshot, restore verifier and MENU
# capture, through a FogCast API built from origin/main, and log FREE only if every check passes.
set -u
D=${RD:?}; HH=${HH:?}; KS=/home/deano/kit-status; STATUS=$KS/de25-TRWU8J8G-STATUS.md
BASE=/home/deano/fes-hil/baselines/current-restore-de25.json; SB=/home/deano/codex-jobs/de25-kit-parity-p3-20261116/wt
M=0276160601af20700c61ced68d2036e24fa87684; WT=/data/claude-zx81-z1z4/fogmain-rv
SWAP_HOME=$D/private-home; API=127.0.0.1:19790; V=$D/out/release-verify; mkdir -p $V
log(){ echo "$(date -Is) $*" | tee -a $V/release.log; }
cleanup(){ [ -n "${HP:-}" ] && { kill $HP 2>/dev/null; wait $HP 2>/dev/null; }; git -C $SB worktree remove --force $WT >/dev/null 2>&1; }
trap cleanup EXIT
last=$(awk '/^## /{l=$0} END{print l}' $STATUS)
[[ "$last" == *"KIT D25 IN USE"*"PR zx81-corpus, head ${HH:0:8}"* ]] || { log "ledger is not my K11 claim: $last"; exit 2; }
git -C $SB worktree add --detach $WT $M > $V/worktree.log 2>&1 || { log "worktree failed"; exit 3; }
(cd $WT/sources/FogCast && GOFLAGS='-mod=readonly -buildvcs=false' timeout 900 go build -buildvcs=false -o $SWAP_HOME/bin/fogcast-api-main ./cmd/fogcast-api) > $V/build.log 2>&1 || { log "build failed"; exit 3; }
env HOME=$SWAP_HOME XDG_CONFIG_HOME=$SWAP_HOME/.config XDG_DATA_HOME=$SWAP_HOME/.local/share \
  $SWAP_HOME/bin/fogcast-api-main --config $SWAP_HOME/.config/fogcast/config.toml --listen $API --headless > $V/host.log 2>&1 & HP=$!
for i in $(seq 1 60); do curl --noproxy '*' -fsS http://$API/api/v1/health -o $V/health.json 2>/dev/null && break; sleep 1; done
[ -s $V/health.json ] || { log "main-built host did not become ready"; exit 3; }
sed -n '/^cat > "\$D\/snapshot.py" <<.PY.$/,/^PY$/p' /data/de25-zx81-corpus/hil-zx-corpus-k5.sh | sed '1d;$d' > $V/snapshot.py
python3 $V/snapshot.py http://$API D25 $V/before.json || { log "snapshot 1 failed"; exit 3; }
sleep 5
python3 $V/snapshot.py http://$API D25 $V/after.json || { log "snapshot 2 failed"; exit 3; }
python3 $WT/scripts/de25_restore.py --baseline $BASE --before $V/before.json --after $V/after.json > $V/restore-verification.json \
  || { log "restore verification FAILED; ledger stays claimed"; cat $V/restore-verification.json >> $V/release.log; exit 4; }
ok=0
for a in $(seq 1 12); do
  [ $a = 1 ] || sleep 5
  f=$V/menu-$a.png; o=$V/menu-$a.txt
  timeout -k 3s 15s ffmpeg -nostdin -hide_banner -loglevel error -f v4l2 -i /dev/v4l/by-id/fes-ms2109-hil -vf 'select=gte(n\,10)' -frames:v 1 -threads 1 $f >/dev/null 2>&1 && [ -s $f ] || continue
  timeout -k 3s 10s tesseract $f stdout --psm 11 > $o 2>/dev/null || continue
  s=$(<$o); grep -Eiq '\bRoom[[:space:]]+failed\b' <<< "${s//$'\n'/ }" && continue
  if { grep -iwq FES $o && grep -Eiq '^[[:space:]]*Home[[:space:]]*$' $o; } || { grep -Eiq '^[[:space:]]*FES[[:space:]|]+Library[[:space:]]*$' $o && grep -iwq Home $o; } || grep -Eiq '\bWelcome[[:space:]]+to[[:space:]]+FES\b' $o; then
    log "MENU verified in $f"; ok=1; break; fi
done
[ $ok = 1 ] || { log "MENU not verified; ledger stays claimed"; exit 4; }
exec 8>$KS/de25-TRWU8J8G-STATUS.lock 9>$KS/de25-TRWU8J8G-STATUS.md.lock
flock -w 60 8 && flock -w 60 9 || { log "ledger locks busy"; exit 5; }
printf '\n## KIT D25 FREE (baseline verified) — de25-j8g; exact-head=%s corpus run stopped before any kit change; baseline re-verified read-only (restore verifier + MENU) restore=PASS; released %s. Evidence %s\n' "$HH" "$(date -Is)" "$D" >> $STATUS
echo NOTSTARTED > $D/verdict
log "released FREE"
