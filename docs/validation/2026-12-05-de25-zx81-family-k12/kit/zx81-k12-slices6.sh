#!/bin/bash
# zx81-k12-slices6.sh (Z1 r2: the plan wants two launches per case; Z4 r3: r1 reached part of the objective) (analysis host): finish K12 (packages in G, head 2a103339) in short Kit D25 claims so other
# users can take the kit between them. Per slice: wait until the ledger is FREE (baseline verified) and at least GAP
# seconds have passed since our own last release; run the claim (zx81corpus-k12-wait-run.sh: smoke + conformance,
# then the hold); in the hold run only this slice's cases; quit; the runner restores A' + N and logs FREE; then a
# plain (non-##) note line under our FREE line says K12 is paused between slices. Never takes a claimed kit: the
# runner checks the ledger under both locks. Each slice's evidence: /data/de25-zx81-corpus/K12s<N>-a*.
# Stop between slices: touch $HERE/K12-slices/STOP.
set -u
R=/data/de25-zx81-corpus; HERE=$(cd "$(dirname "$0")" && pwd); H=2a1033399bb299cfca3e5c7e388250b4bf0ab436
OUT=$HERE/K12-slices; mkdir -p "$OUT"; DONE=$OUT/done; touch "$DONE"; grep -q z1r1 "$DONE" || printf 'z1r1\nz2r1\n' >> "$DONE"
GAP=${GAP:-600}; STATUS=/home/deano/kit-status/de25-TRWU8J8G-STATUS.md
SLICES=("z1r2 z4r3")
ALL="z1r1 z2r1 z3r1 z4r1 z5r1 z1r2 z2r2 z3r2 z4r2 z5r2 z1r3 z2r3 z3r3 z4r3 z5r3"
log() { echo "$(date '+%F %T') $*" | tee -a "$OUT/slices.log"; }
pb() { ssh -n powerboat "$@"; }
# The 10-minute gap also counts from a release made by an earlier driver.
last_release=$(stat -c %Y $(ls -t "$OUT"/s[0-9]*/PAUSED.txt 2>/dev/null | head -1) 2>/dev/null || echo 0); n=$(ls -d "$OUT"/s[0-9]* 2>/dev/null | wc -l)
for slice in "${SLICES[@]}"; do
  todo=$(for k in $slice; do grep -qx "$k" "$DONE" || echo "$k"; done | xargs)
  [ -n "$todo" ] || continue
  [ -e "$OUT/STOP" ] && { log "STOP before slice [$todo]"; exit 0; }
  # The next slice name unused both here and on Powerboat (a reused name finds the old run's .finished).
  n=$((n + 1)); while [ -e "$OUT/s$n" ] || pb "test -e $R/K12s$n || test -e $R/K12s$n.finished"; do n=$((n + 1)); done
  RUN=K12s$n; SO=$OUT/s$n; mkdir -p "$SO"
  while :; do
    now=$(date +%s)
    if [ $((now - last_release)) -ge "$GAP" ] && \
       pb "awk '/^## /{l=\$0} END{exit !(l ~ /KIT D25 FREE \\(baseline verified\\)/)}' $STATUS"; then break; fi
    sleep 60
  done
  log "slice $n [$todo]: claiming as $RUN"
  # setsid -f with every fd redirected: the ssh returns at once (a backgrounded && list kept the channel open).
  pb "cd $R; setsid -f kit2/zx81corpus-k12-wait-run.sh $RUN $H > $RUN-wait.out 2>&1 < /dev/null"
  until pb "test -e $R/$RUN/HOLD-READY || test -e $R/$RUN.finished"; do sleep 30; done
  if pb "test -e $R/$RUN.finished"; then
    D=$(pb "readlink -f $R/$RUN"); log "slice $n: run finished before the hold: $(pb "cat $D/verdict")"
    # An early stop (before the before-snapshot, so no kit change) can leave our IN USE line: release it through
    # the read-only verified path (kssh sometimes times out in the banner exchange, so retry), then start over.
    if pb "awk '/^## /{l=\$0} END{exit !(l ~ /KIT D25 IN USE/ && index(l, \"$D\"))}' $STATUS"; then
      pb "test -e $D/out/baseline-before.json" && { log "slice $n: IN USE left after the before-snapshot: needs operator restore"; exit 2; }
      for a in 1 2 3 4 5; do
        pb "cd /data/claude-zx81-z1z4 && RD=$D HH=$H timeout 1500 bash ./zx81-release-verify.sh > $D.release-$a.out 2>&1"; rc=$?
        [ $rc = 3 ] || break; sleep 30
      done
      [ $rc = 0 ] || { log "slice $n: verified release failed rc=$rc; ledger stays claimed"; exit 2; }
      log "slice $n: early stop released FREE (verified)"
    fi
    [ "${RESTARTS:-0}" -lt 3 ] || { log "three early stops in a row; stopping"; exit 1; }
    sleep "$GAP"; RESTARTS=$(( ${RESTARTS:-0} + 1 )) exec bash "$0"
  fi
  log "slice $n: hold ready ($(pb "readlink -f $R/$RUN"))"
  ok=1
  for m in zx81 zx80 ts1000 ts1500; do
    v=$(pb "python3 -c \"import json;print(json.load(open('$R/$RUN/out/fes.zx81-$m/conformance/conformance.json'))['verdict'])\"" 2>/dev/null)
    [ "$v" = PASS ] || { ok=0; log "slice $n: conformance $m ${v:-missing}"; }
  done
  if [ $ok = 1 ]; then
    pb "cd $R && python3 kit2/cases.py $R/$RUN/hold $RUN cal" >> "$SO/cases.log" 2>&1
    for k in $todo; do
      case $k in
        z6r*) r=${k#z6r}; Z6_OUT="$SO" python3 "$HERE/z6manual.py" "$RUN" "$r" > "$SO/z6-r$r.out" 2>&1; rc=$?
              log "slice $n: $k rc=$rc"; [ $rc = 0 ] && echo "$k" >> "$DONE" ;;
      esac
    done
    cs=$(for k in $todo; do case $k in z6*) ;; *) echo "${k%r*}";; esac; done | sort -u | paste -sd,)
    if [ -n "$cs" ]; then
      skip=$(for k in $ALL; do [[ " $todo " == *" $k "* ]] || echo "$k"; done | paste -sd,)
      pb "cd $R && REPS=3 SKIP=$skip SLICER_CTL=slicer4_ctl SLICER_HOLD=2.0 SLICER_CTL_TS1000=slicer5_ctl SLICER_HOLD_TS1000=1.75 python3 kit2/cases.py $R/$RUN/hold $RUN $cs" >> "$SO/cases.log" 2>&1
      for k in $todo; do
        case $k in z6*) continue;; esac
        d=$(pb "python3 -c \"import json;print(bool(json.load(open('$R/$RUN/hold/cases.json'))['runs'].get('$k',{}).get('done')))\"" 2>/dev/null)
        log "slice $n: $k done=$d"; [ "$d" = True ] && echo "$k" >> "$DONE"
      done
    fi
  fi
  pb "timeout 120 python3 $R/kit2/cmd.py $R/$RUN/hold '{\"op\":\"quit\"}'" >> "$SO/cases.log" 2>&1
  until pb "test -e $R/$RUN.finished"; do sleep 30; done
  D=$(pb "readlink -f $R/$RUN"); last_release=$(date +%s)
  rel=$(pb "grep -c 'J8G released FREE' $D/logs/driver.log")
  done_list=$(paste -sd, "$DONE"); left=$(for k in z6r1 z6r2 z1r2 z4r3; do grep -qx "$k" "$DONE" || echo "$k"; done | paste -sd,)
  if [ "$rel" = 1 ]; then
    note="K12 paused between slices (slice $n, $RUN, evidence $D); done: $done_list; left: ${left:-none}"
    # A plain line under our own FREE section only (never a ## line: the last ## line is the kit's state).
    pb "exec 8>/home/deano/kit-status/de25-TRWU8J8G-STATUS.lock 9>/home/deano/kit-status/de25-TRWU8J8G-STATUS.md.lock; flock -w 60 8 && flock -w 60 9 && \
        awk '/^## /{l=\$0} END{exit !(l ~ /KIT D25 FREE \\(baseline verified\\)/ && index(l, \"$D\"))}' $STATUS && printf '%s\n' '$note' >> $STATUS" \
      && log "slice $n: released FREE, ledger note added" || log "slice $n: released FREE (someone claimed first; note only in $SO)"
    echo "$note" > "$SO/PAUSED.txt"
  else
    log "slice $n: runner did not release FREE; stopping"; exit 2
  fi
done
log "K12 complete: $(paste -sd, "$DONE")"
