#!/bin/bash
# de25-seal-remote.sh PR FULLHEAD SELECTION [KIND]
set -u
PR=$1 H=$2 SELECTION=$3 K=${4:-core}
Q=${SEAL_Q:-/home/deano/lander-hilq}; B=$Q/builds/$PR-${H:0:8}
RW=${DE25_REMOTE_ROOT:-/home/deano/fes-hil-work}; RB=$RW/hilq/builds/$PR-${H:0:8}
REMOTE_REPO=${DE25_REMOTE_REPO:-$RW/fes}; LOCAL_REPO=${DE25_LOCAL_REPO:-/home/deano/hil-assets/de25-source/wt}
# FES main on Powerboat is the source for org trial builds.
if [[ "$SELECTION" == de25:org-* ]]; then LOCAL_REPO=${DE25_ORG_LOCAL_REPO:-/home/deano/fes}; fi
HOST=${SEAL_HOST:-fes-build-3090}; QUARTUS_PRO=${DE25_QUARTUS_PRO:-/data/altera_pro/26.3/quartus}
# The rented build host of docs/design/quartus-hosts.md. Same layout as $HOST, except for the toolchains.
HETZNER=${SEAL_HETZNER_HOST:-fes-hetzner}; HETZNER_TOOLROOT=${DE25_HETZNER_TOOLROOT:-/home/deano/fes-toolchain-cache}
VENDOR=/data/fes-vendor/de25/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip
SEAL_CAP=${DE25_SEAL_CAP:-27000}; WAIT_CAP=${DE25_SEAL_WAIT_CAP:-2400}; WAIT_SLEEP=${DE25_SEAL_WAIT_SLEEP:-30}
SSH=(ssh -n -o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=30)
export QUARTUS_PRO VENDOR SEAL_CAP Q PR H SELECTION K LOCAL_REPO REMOTE_REPO
if [[ "$SELECTION" == de25:org-* ]]; then
  if [ -d "$B" ]; then
    [ -f "$B/OWNER" ] && grep -q '^owner: hilq / FES /' "$B/OWNER" || { echo "unowned trial directory $B" >&2; exit 1; }
  else
    mkdir -p "$B"
    printf 'owner: hilq / FES / org trial\npurpose: fork PR DE25 trial\ncreated: %s\nwhen: queue evidence retention permits cleanup\n' "$(date +%F)" > "$B/OWNER"
  fi
fi
mkdir -p "$B/logs" "$B/package-out"
fail(){ echo "FAIL $1" > "$B/seal.result"; echo "FAIL $1" > "$B/core-build.result"; [[ "$K" == core || "$K" == de25-core ]] && echo "FAIL $1" > "$B/build.result"; finish_record FAIL "$1"; exit 1; }
stamp(){ date --iso-8601=seconds; }
record_event(){ if ! python3 - "$B/job-record.json" "$1" "$2" <<'PY'
import json, os, sys
p, key, value = sys.argv[1:]
try: d=json.load(open(p))
except Exception: d={"producers": [], "probes": []}
d[key]=value
t=p+".tmp"
with open(t,"w") as f: json.dump(d,f,indent=2); f.write("\n")
os.replace(t,p)
PY
  then echo "WARN: could not write job-record event $1" >> "$B/logs/seal.log"; fi
}
finish_record(){
  record_event seal_end "$(stamp)"
  if [[ "$1" == FAIL ]]; then record_event result "FAIL ${2:-}"; else record_event result "$1"; [[ -z "${2:-}" ]] || record_event result_lines "$2"; fi
}
[[ "$SELECTION" =~ ^de25:[A-Za-z0-9@.,_-]+$ ]] || fail "invalid DE25 selection $SELECTION"
[[ "$H" =~ ^[0-9a-f]{40}$ ]] || fail "full exact HEAD required"
QUEUE_ENTER=$(stamp)
python3 - "$B/job-record.json" "$QUEUE_ENTER" <<'PY'
import json,sys
json.dump({"queue_enter":sys.argv[2],"probes":[],"producers":[]},open(sys.argv[1],"w"),indent=2)
PY
HB="$Q/heartbeats/de25-$PR-${H:0:8}.heartbeat"; mkdir -p "$Q/heartbeats"
(while :; do date -Is > "$HB"; sleep 30; done) & HB_PID=$!
trap 'kill "$HB_PID" 2>/dev/null || true' EXIT
echo RUNNING > "$B/seal.result"; rm -f "$B/core-build.result"; [[ "$K" != core && "$K" != de25-core ]] || rm -f "$B/build.result"

# This probe takes no leases. License expiry is the fifth FlexLM field after the feature name;
# the preceding 2027.10 field is the license version, not its expiry.
PROBE='set -eu
q=${QUARTUS_ROOTDIR:-/data/altera_pro/26.3/quartus}; b=${DE25_PROBE_BUILD:-/home/deano/lander-hilq}
[ -x "$q/bin/quartus_sh" ] || { echo quartus_sh-missing; exit 11; }
v=$("$q/bin/quartus_sh" --version 2>&1); echo "$v" | grep -Eq "Version 26[.]3([. ]).*Pro Edition" || { echo quartus-version-not-pro-26.3; exit 12; }
mem=$(awk "/^MemAvailable:/ {print \$2}" /proc/meminfo); [ "$mem" -ge 10485760 ] || { echo "memory-${mem}kib"; exit 13; }
disk=$(df --output=avail -B1 "$b" | tail -1 | tr -dc 0-9); [ "$disk" -ge 32212254720 ] || { echo "disk-${disk}bytes"; exit 14; }
lic=${LM_LICENSE_FILE:-$HOME/.altera.quartus/quartus2_lic.dat}; lic=${lic%%:*}; [ -r "$lic" ] || { echo "license-unreadable:$lic"; exit 15; }
python3 - "$lic" <<"PYLIC"
import datetime,re,sys
s=open(sys.argv[1],errors="replace").read(); today=datetime.date.today(); good=False
for line in s.splitlines():
 t=line.split()
 if len(t)>5 and t[0] in ("FEATURE","INCREMENT") and t[1]=="quartus_agilex5e":
  exp=t[4]
  if exp.lower()=="permanent": good=True
  else:
   try: good |= datetime.datetime.strptime(exp,"%d-%b-%Y").date() >= today
   except ValueError:
    try: good |= datetime.datetime.strptime(exp,"%d-%b-%y").date() >= today
    except ValueError: pass
if not good: print("license-expired-or-no-agilex5e-feature"); sys.exit(16)
PYLIC
printf "OK mem_kib=%s disk_bytes=%s license=%s\n" "$mem" "$disk" "$lic"'

declare -A PROBE_RESULT PROBE_MEM PROBE_OK
declare -A PREFLIGHT_DONE
HOSTS=("$HOST"); [[ "$HETZNER" == "$HOST" ]] || HOSTS+=("$HETZNER"); HOSTS+=(powerboat)
is_remote(){ [[ "$1" != powerboat ]]; }
remote_toolroot(){ if [[ "$1" == "$HETZNER" ]]; then printf '%s\n' "$HETZNER_TOOLROOT"; else printf '%s\n' "$RW/toolchains"; fi; }
probe_summary(){ local out="3090=${PROBE_RESULT[$HOST]:-unknown}; Powerboat=${PROBE_RESULT[powerboat]:-unknown}"
  [[ "$HETZNER" == "$HOST" ]] || out+="; Hetzner=${PROBE_RESULT[$HETZNER]:-unknown}"
  printf '%s\n' "$out"
}
host_excluded(){ local h=${1,,} item items=()
  local raw=${DE25_EXCLUDE_HOSTS:-}
  raw=${raw//,/ }
  read -ra items <<<"$raw"
  for item in "${items[@]+"${items[@]}"}"; do
    [ "${item,,}" = "$h" ] && return 0
  done
  return 1
}
probe_host(){ local h=$1 out rc
  if host_excluded "$h"; then
    PROBE_RESULT[$h]="excluded (DE25_EXCLUDE_HOSTS=${DE25_EXCLUDE_HOSTS:-})"
    PROBE_OK[$h]=0
    PROBE_MEM[$h]=0
    return 0
  fi
  record_event probe_time_"$h" "$(stamp)"
  if is_remote "$h"; then out=$("${SSH[@]}" "$h" "QUARTUS_ROOTDIR='$QUARTUS_PRO' DE25_PROBE_BUILD='$RW/hilq' bash -c $(printf '%q' "$PROBE")" 2>&1); rc=$?
  else out=$(QUARTUS_ROOTDIR="$QUARTUS_PRO" DE25_PROBE_BUILD="$Q" bash -c "$PROBE" 2>&1); rc=$?; fi
  PROBE_RESULT[$h]="$out"; PROBE_OK[$h]=0; PROBE_MEM[$h]=0
  if [ "$rc" -eq 0 ]; then PROBE_OK[$h]=1; PROBE_MEM[$h]=$(sed -n 's/.*mem_kib=\([0-9]*\).*/\1/p' <<<"$out"); fi
  if ! python3 - "$B/job-record.json" "$h" "$out" "$rc" "$(stamp)" <<'PY'
import json,sys,os
p,h,out,rc,at=sys.argv[1:]; d=json.load(open(p)); d["probes"].append({"host":h,"at":at,"ok":rc=="0","result":out.strip()}); t=p+".tmp"; json.dump(d,open(t,"w"),indent=2); os.replace(t,p)
PY
  then echo "WARN: could not write job-record probe for $h" >> "$B/logs/seal.log"; fi
}

run_host(){ local h=$1 phase=$2
  if is_remote "$h"; then "${SSH[@]}" "$h" "cd '$RW/hilq' && env QUARTUS_ROOTDIR='$QUARTUS_PRO' FES_DE25_VENDOR_ARCHIVE='$VENDOR' SEAL_Q='$RW/hilq' SEAL_R='$REMOTE_REPO' SEAL_TOOLROOT='$(remote_toolroot "$h")' DE25_SEAL_PHASE='$phase' bash ./de25-seal-auto.sh '$PR' '$H' '$SELECTION' '$K'"
  else
    (cd "$Q" && QUARTUS_ROOTDIR="$QUARTUS_PRO" FES_DE25_VENDOR_ARCHIVE="$VENDOR" SEAL_Q="$Q" SEAL_R="$LOCAL_REPO" SEAL_TOOLROOT="$Q/toolchains" DE25_SEAL_PHASE="$phase" bash ./de25-seal-auto.sh "$PR" "$H" "$SELECTION" "$K")
  fi
}
copy_runner(){ local h=$1
  if is_remote "$h"; then
    if [[ "$SELECTION" == de25:org-* ]]; then
      "${SSH[@]}" "$h" "if [ -d '$RB' ]; then [ -f '$RB/OWNER' ] && grep -q '^owner: hilq / FES /' '$RB/OWNER'; else exit 0; fi" || return 1
    fi
    "${SSH[@]}" "$h" "mkdir -p '$RW/hilq' && rm -f '$RB/seal.result' '$RB/core-build.result' '$RB/build.result'"
    rsync -a "$Q/de25-seal-auto.sh" "$Q/org_trial_runner.py" "$h:$RW/hilq/" </dev/null
  else
    mkdir -p "$Q/builds/$PR-${H:0:8}"
    # A failed clone is logged here; the seal's own preflight then refuses.
    [[ "$SELECTION" == de25:org-* ]] || bash "$Q/de25-source-clone.sh" "$LOCAL_REPO" >> "$B/logs/seal.log" 2>&1 || true
  fi
}
# Fork trials leave no source or fit tree behind, whether they passed or not.
TRIAL_HOSTS=()
cleanup_trials(){ local h
  for h in "${TRIAL_HOSTS[@]+"${TRIAL_HOSTS[@]}"}"; do
    if is_remote "$h"; then "${SSH[@]}" "$h" "python3 '$RW/hilq/org_trial_runner.py' cleanup '$RB' '$REMOTE_REPO'"
    else python3 "$Q/org_trial_runner.py" cleanup "$B" "$LOCAL_REPO"; fi >> "$B/logs/seal.log" 2>&1 || echo "WARN: trial cleanup failed on $h" >> "$B/logs/seal.log"
  done
}
trap 'cleanup_trials; kill "$HB_PID" 2>/dev/null || true' EXIT
acquire_and_fit(){ local h=$1 rc output QH WH BH
  grep -q '"lock_wait_start"' "$B/job-record.json" 2>/dev/null || record_event lock_wait_start "$(stamp)"
  if is_remote "$h"; then QH="$RW/hilq"; WH="$RW/hilq/builds/$PR-${H:0:8}/wt-seal"; BH="$RB"
  else QH="$Q"; WH="$Q/builds/$PR-${H:0:8}/wt-seal"; BH="$B"; fi
  local OUTER=$(( SEAL_CAP + WAIT_CAP + 180 ))
  local CAP_MIN=$(( (SEAL_CAP + WAIT_CAP) / 60 + 1 ))
  local STAY=""
  # The exact head's quartus_jobs.py run takes the host's Quartus Pro lease
  # slot with admission, memory booking, stage tracking, subreaper and time cap;
  # producers inherit that lease (ancestor slot). --stay keeps the seal on the
  # host that already holds this worktree; older heads lack the flag.
  if is_remote "$h"; then
    "${SSH[@]}" "$h" "test -f '$WH/sources/misteross/scripts/quartus_jobs.py'" 2>/dev/null || {
      rc=$?
      [ "$rc" -eq 255 ] && return 75
      fail "unsupported exact head $H on $h: missing sources/misteross/scripts/quartus_jobs.py"
    }
    "${SSH[@]}" "$h" "mkdir -p '$BH/quartus-lease'" 2>/dev/null || true
    "${SSH[@]}" "$h" "cd '$WH/sources/misteross' && python3 scripts/quartus_jobs.py run --help" 2>/dev/null | grep -q -- '--stay' && STAY="--stay"
    output=$("${SSH[@]}" "$h" "cd '$WH/sources/misteross' && timeout --signal=TERM --kill-after=60 '$OUTER' env QUARTUS_ROOTDIR='$QUARTUS_PRO' FES_DE25_VENDOR_ARCHIVE='$VENDOR' SEAL_Q='$QH' SEAL_R='$REMOTE_REPO' SEAL_TOOLROOT='$(remote_toolroot "$h")' DE25_SEAL_PHASE=fit FES_QUARTUS_RUN_DIR='$BH/quartus-lease' python3 scripts/quartus_jobs.py run --edition pro $STAY --label 'de25-seal-$PR-${H:0:8}' --cap-minutes '$CAP_MIN' -- bash '$QH/de25-seal-auto.sh' '$PR' '$H' '$SELECTION' '$K'" 2>&1); rc=$?
  else
    [ -f "$WH/sources/misteross/scripts/quartus_jobs.py" ] || \
      fail "unsupported exact head $H on $h: missing sources/misteross/scripts/quartus_jobs.py"
    mkdir -p "$BH/quartus-lease"
    (cd "$WH/sources/misteross" && python3 scripts/quartus_jobs.py run --help) 2>/dev/null | grep -q -- '--stay' && STAY="--stay"
    output=$( (cd "$WH/sources/misteross" && timeout --signal=TERM --kill-after=60 "$OUTER" env QUARTUS_ROOTDIR="$QUARTUS_PRO" FES_DE25_VENDOR_ARCHIVE="$VENDOR" SEAL_Q="$QH" SEAL_R="$LOCAL_REPO" SEAL_TOOLROOT="$Q/toolchains" DE25_SEAL_PHASE=fit FES_QUARTUS_RUN_DIR="$BH/quartus-lease" python3 scripts/quartus_jobs.py run --edition pro $STAY --label "de25-seal-$PR-${H:0:8}" --cap-minutes "$CAP_MIN" -- bash "$QH/de25-seal-auto.sh" "$PR" "$H" "$SELECTION" "$K") 2>&1); rc=$?
  fi
  [ "$rc" -eq 75 ] && return 75
  [ "$rc" -eq 76 ] && return 75
  if [ "$rc" -eq 124 ] && grep -q 'nothing was started' <<<"$output"; then
    return 75
  fi
  [ "$rc" -eq 0 ] && record_event lock_acquired "$(stamp)"
  [ "$rc" -ne 0 ] && printf '%s\n' "$output" >&2
  return "$rc"
}
has_license_119013(){ local h=$1 result=$2 dir=$3 pattern='Error (119013): Current license file does not support the A5EB013BB23BE4SCS device' f
  [[ "$result" == *"$pattern"* ]] && return 0
  if [[ "$h" != powerboat ]]; then
    grep -RFqs "$pattern" "$dir" 2>/dev/null && return 0
  else
    for f in "$dir"/de25-quartus-*.log "$dir"/retained-compile.log; do
      [ -f "$f" ] && grep -Fqs "$pattern" "$f" && return 0
    done
  fi
  return 1
}

DEADLINE=$(( $(date +%s) + WAIT_CAP )); ATTEMPTED_LICENSE_HOST=""; LICENSE_RETRIED=0
while :; do
  for h in "${HOSTS[@]}"; do probe_host "$h"; done
  ELIGIBLE=()
  for h in "${HOSTS[@]}"; do
    ! host_excluded "$h" && [ "${PROBE_OK[$h]:-0}" = 1 ] && ELIGIBLE+=("$h")
  done
  if [ "${#ELIGIBLE[@]}" -eq 0 ]; then
    ALL_EXCLUDED=1; for h in "${HOSTS[@]}"; do host_excluded "$h" || ALL_EXCLUDED=0; done
    [ "$ALL_EXCLUDED" = 0 ] || fail "no eligible DE25 host: $(probe_summary)"
    [ "$(date +%s)" -lt "$DEADLINE" ] || fail "no eligible DE25 host: $(probe_summary)"
    echo "waiting for eligible DE25 host: $(probe_summary)" >> "$B/logs/seal.log"
  else
    # Hetzner first whenever it can take the job, as quartus_jobs.py pick does;
    # then the other two by free memory, Powerboat on a tie.
    ORDER=(); REST=()
    for h in "${ELIGIBLE[@]}"; do if [[ "$h" == "$HETZNER" && "$h" != "$HOST" ]]; then ORDER+=("$h"); else REST+=("$h"); fi; done
    if [ "${#REST[@]}" -eq 2 ] && [ "${PROBE_MEM[$HOST]}" -le "${PROBE_MEM[powerboat]}" ]; then REST=(powerboat "$HOST"); fi
    ORDER+=("${REST[@]+"${REST[@]}"}")
    for h in "${ORDER[@]}"; do
      if host_excluded "$h"; then continue; fi
      if [ -n "$ATTEMPTED_LICENSE_HOST" ] && [ "$h" = "$ATTEMPTED_LICENSE_HOST" ]; then continue; fi
      if [ "${PREFLIGHT_DONE[$h]:-0}" != 1 ]; then
        host_start=$(stamp); copy_runner "$h" || fail "runner setup failed on $h"
        [[ "$SELECTION" != de25:org-* ]] || TRIAL_HOSTS+=("$h")
        record_event host_selected "$h"; record_event preflight_start "$host_start"
        run_host "$h" preflight >"$B/logs/preflight-$h.log" 2>&1; prc=$?
        record_event preflight_end "$(stamp)"
        if [ "$prc" -ne 0 ]; then
          if is_remote "$h"; then pfail=$("${SSH[@]}" "$h" "cat '$RB/seal.result'" 2>/dev/null); else pfail=$(cat "$B/seal.result" 2>/dev/null || true); fi
          fail "preflight failed on $h: ${pfail:-$(tail -n1 "$B/logs/preflight-$h.log")}"
        fi
        PREFLIGHT_DONE[$h]=1
      fi
      acquire_and_fit "$h"; frc=$?
      if [ "$frc" -eq 75 ]; then continue; fi
      if is_remote "$h"; then
        rsync -a "$h:$RB/logs/" "$B/logs/remote/" </dev/null
        rsync -a "$h:$RB/de25-plan.json" "$h:$RB/de25-jobs.tsv" "$B/" </dev/null 2>/dev/null || echo "WARN: could not copy remote plan metadata" >> "$B/logs/seal.log"
        rsync -a "$h:$RB/job-record.json" "$B/job-record-remote.json" </dev/null 2>/dev/null || echo "WARN: could not copy remote job-record.json" >> "$B/logs/seal.log"
        if [ -s "$B/job-record-remote.json" ]; then if ! python3 - "$B/job-record.json" "$B/job-record-remote.json" <<'PY'
import json,os,sys
p,r=sys.argv[1:]; d=json.load(open(p)); remote=json.load(open(r)); d["producers"]=remote.get("producers",[]); t=p+".tmp"; json.dump(d,open(t,"w"),indent=2); os.replace(t,p)
PY
        then echo "WARN: could not merge remote job-record.json" >> "$B/logs/seal.log"; fi
        fi
        r=$("${SSH[@]}" "$h" "cat '$RB/seal.result'" 2>/dev/null)
        license_log_dir="$B/logs/remote"
        rm -f "$B/logs/remote/retained-compile.log"
        # Lander 2026-12-03 (fes#2536): the 119013 line lives only in the retained compile.log named in seal.result; copy it so the other-host license retry can see it.
        retained=$(printf %s "$r" | grep -o "retained [^ ]*compile[.]log" | head -n1 | cut -d" " -f2)
        [ -z "$retained" ] || rsync -a "$h:$retained" "$B/logs/remote/retained-compile.log" </dev/null 2>/dev/null || true
      else
        r=$(cat "$B/seal.result" 2>/dev/null || true)
        license_log_dir="$B/logs"
        rm -f "$B/logs/retained-compile.log"
        retained=$(printf %s "$r" | grep -o "retained [^ ]*compile[.]log" | head -n1 | cut -d" " -f2)
        [ -z "$retained" ] || [ ! -f "$retained" ] || cp -p "$retained" "$B/logs/retained-compile.log" 2>/dev/null || true
      fi
      if [[ "$r" != DONE* ]] && has_license_119013 "$h" "$r" "$license_log_dir"; then
        other=""; for cand in "${ORDER[@]}"; do if [[ "$cand" != "$h" ]] && ! host_excluded "$cand"; then other=$cand; break; fi; done
        if [ "$LICENSE_RETRIED" = 1 ] || [ -z "$other" ] || [ "${PROBE_OK[$other]:-0}" != 1 ]; then
          fail "DE25 Quartus Pro license rejected on $h (119013); no eligible untried host"
        fi
        echo "DE25 Pro license rejected on $h; retrying once on another eligible host" | tee -a "$B/logs/seal.log"
        if ! is_remote "$h"; then
          cp "$B/seal.result" "$B/logs/local-pro-license-failure.result" 2>/dev/null || true
          echo RUNNING > "$B/seal.result"
          rm -f "$B/core-build.result"
          [[ "$K" != core && "$K" != de25-core ]] || rm -f "$B/build.result"
        fi
        ATTEMPTED_LICENSE_HOST=$h; LICENSE_RETRIED=1; continue
      fi
      [ "$frc" -eq 0 ] || fail "DE25 Quartus Pro build failed on $h (rc=$frc): $(printf '%s' "${r:-no seal.result}" | head -n1)"
      break
    done
    [ -n "${r:-}" ] && [[ "$r" == DONE* ]] && break
    [ "$(date +%s)" -lt "$DEADLINE" ] || fail "no free seal slot before deadline: $(probe_summary)"
  fi
  [ "$LICENSE_RETRIED" = 1 ] && continue
  sleep "$WAIT_SLEEP"
done

# Copy and verify every package, preserving the public result-file contract.
LINES=()
while read -r STATE RF SH SLUG EXTRA; do
  [ "$STATE" = DONE ] && [[ "$SH" =~ ^[0-9a-f]{64}$ ]] && [[ "$SLUG" =~ ^fes\.[a-z0-9][a-z0-9._-]*$ ]] && [ -z "$EXTRA" ] || fail "malformed DE25 seal line: $STATE $RF $SH $SLUG"
  if is_remote "${h:-powerboat}"; then mkdir -p "$B/package-out/$SLUG"; O=$B/package-out/$SLUG/$(basename "$RF"); rsync -a "$h:$RF" "$O" </dev/null || fail "copy back $RF"
  else O=$RF; fi
  [ -f "$O" ] && [ "$(sha256sum "$O" | cut -c1-64)" = "$SH" ] || fail "sha mismatch after copy-back ($SLUG)"
  LINES+=("DONE $O $SH $SLUG")
done <<<"$r"
[ "${#LINES[@]}" -ge 1 ] || fail "DE25 seal reported no packages"
printf '%s\n' "${LINES[@]}" > "$B/core-build.result"
[[ "$K" != core && "$K" != de25-core ]] || printf '%s\n' "${LINES[@]}" > "$B/build.result"
printf '%s\n' "${LINES[@]}" > "$B/seal.result"
printf 'DE25 Quartus Pro 26.3 seal (%s, %s): %s\n' "$SELECTION" "${h:-unknown}" "${LINES[*]}" >> "$B/logs/seal.log"
finish_record DONE "${LINES[*]}"
