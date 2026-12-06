#!/bin/bash
set -euo pipefail
export LC_ALL=C
HIL=$(cd "$(dirname "$0")" && pwd)
FES=$(cd "$HIL/../../.." && pwd)
CHECK_ONLY=0
if [[ ${1:-} == --check-only ]]; then CHECK_ONLY=1; shift; fi
if [[ $# != 3 && $# != 4 ]]; then echo "usage: $0 [--check-only] SEALED.fcore SOFTWARE.tar SEAL-EVIDENCE.json [existing-claim-directory]" >&2; exit 2; fi
umask 077
PKG=$(realpath "$1")
SW=$(realpath "$2")
CAND=$(python3 "$HIL/managed.py" id "$SW")
[[ "$CAND" =~ ^[0-9a-f]{64}$  ]] || exit 2
HEAD=$(git -C "$FES" rev-parse HEAD)
HEAD_SHORT=$(git -C "$FES" rev-parse --short HEAD)
OWNER=codex-pc386-managed-soak
QUAL_CASE=${FES_QUAL_CASE:-normal}
[[ "$QUAL_CASE" =~ ^(normal|normal-1|normal-2|loaded)$ ]]
OUT="$HIL/kit-b-$HEAD_SHORT-$(date +%Y%m%dT%H%M%S)-$QUAL_CASE"
STATUS="$HOME/kit-status/kitB-STATUS.md"
[[ -r "${FES_QUAL_CONFIG:?}" && -x "${FES_QUAL_SOFTWARE_CLIENT:?}" ]]
available=$(df -B1 --output=avail "$HIL" | tail -n 1)
(( available >= 105*1024*1024*1024 )) || { echo 'Insufficient disk for managed recording and shared reserve' >&2; exit 4; }
SEAL_EVIDENCE=$(realpath "$3")
IDENTITY=$(python3 "$HIL/exact_artifacts.py" "$PKG" "$SEAL_EVIDENCE")
FES_PC386_PACKAGE_ID=$(jq -er '.package_id' <<<"$IDENTITY")
FES_PC386_ARCHIVE_SHA256=$(jq -er '.archive_sha256' <<<"$IDENTITY")
FES_PC386_BUILD_ID=$(jq -er '.build_id' <<<"$IDENTITY")
export FES_PC386_PACKAGE_ID FES_PC386_ARCHIVE_SHA256 FES_PC386_BUILD_ID
RECEIPT="$(dirname "$SW")/receipt.json"
SOFTWARE_HEAD=$(jq -er '.source_commit' "$RECEIPT")
[[ "$SOFTWARE_HEAD" =~ ^[0-9a-f]{40}$ && "$(jq -er '.bundle.id' "$RECEIPT")" == "$CAND" ]] || exit 4
[[ "$SOFTWARE_HEAD" == "$HEAD" && -z "$(git -C "$FES" status --porcelain)" ]]
[[ "$(cat "$HIL/host-source-commit")" == "$HEAD" ]]
(cd "$HIL" && sha256sum --check --strict --status host-bin.sha256)
TAR_SHA=$(jq -er '.artifacts."bundle.tar".sha256' "$RECEIPT")
[[ "$TAR_SHA" =~ ^[0-9a-f]{64}$ ]] || exit 4
echo "$TAR_SHA  $SW" | sha256sum --check --status || exit 4
READER_SHA=$(jq -er '.bundle.manifest.files[] | select(.path=="bin/pc386-native-capture-reader") | .sha256' "$RECEIPT")
[[ "$READER_SHA" =~ ^[0-9a-f]{64}$ ]] || exit 4
if [ ! -s "$PKG" ]; then
    echo "Missing sealed package" >&2
    exit 2
fi
MODULE_VERSION=$(jq -er '.window_driver.version' "$RECEIPT")
[[ "$MODULE_VERSION" =~ ^[0-9a-f]{16}$ ]]
[[ -x "$HIL/kit-b-ssh" && -x "$HIL/fogcast" && -x "$HIL/fogcast-api" ]]
if [[ $CHECK_ONLY == 1 ]]; then
    printf 'Local preflight passed: head=%s package=%s RBF=%s software=%s\n' "$HEAD" "$FES_PC386_PACKAGE_ID" "$(jq -r .payload_sha256 <<<"$IDENTITY")" "$CAND"
    exit 0
fi
[[ -n "$HEAD" && "$(realpath "$HIL")" == /home/* && "$(df --output=source "$HIL" | tail -1)" == "$(df --output=source "$HOME" | tail -1)" ]] || exit 4
exec 6>"$HOME/fes-hil/locks/lander-kitB.lock"
exec 7>"$HOME/fes-hil/locks/kitB.lock"
exec 8>"$HOME/kit-status/kitB.lock"
exec 9>"$STATUS.lock"
for fd in 6 7 8 9; do
    flock -n "$fd" || exit 3
done
latest=$(rg 'KIT B (FREE|IN USE|HOLD|HELD|CLAIMED|RESTORE_INCOMPLETE)' "$STATUS" | tail -n 1)
if [[ $# == 4 ]]; then
    OUT=$(realpath "$4")
    [[ "$OUT" == "$HIL/kit-b-$HEAD_SHORT-"* && -d "$OUT" && -d "$OUT/harness" ]]
    [[ "$latest" == *"KIT B IN USE: $OWNER "* && "$latest" == *"at head $HEAD, package $(basename "$PKG" .fcore); "* && "$latest" == *"; evidence $OUT" ]]
    [[ ! -e "$OUT/candidate-intent.json" && ! -e "$OUT/session" && ! -e "$OUT/resume-preflight.log" ]]
    [[ "$latest" =~ restore\ to\ image\ ([0-9a-f]{64})\ and\ bundle\ ([0-9a-f]{64})\; ]]
    IMAGE=${BASH_REMATCH[1]}
    BUNDLE=${BASH_REMATCH[2]}
    date -Iseconds > "$OUT/resume-preflight.log"
    for old in before-boot.txt before-bundle.txt before.json; do
        if [[ -e "$OUT/$old" ]]; then mv "$OUT/$old" "$OUT/preflight-first-$old"; fi
    done
    mkdir "$OUT/resume-harness"
    cp -p "$HIL"/{kit-b-guard.sh,run-hil.py,managed.py,named-baseline.py,stall_helper.py,capture_profiles.py,queue_timeline.py,stream_audit.py,private_host.py,host_stall.py,host_load.py,exact_artifacts.py,host-source-commit,host-bin.sha256} "$OUT/resume-harness/"
    (cd "$OUT/resume-harness" && sha256sum *.py *.sh) > "$OUT/resume-harness/inputs.sha256"
else
    if [[ "$latest" != *"KIT B FREE"* ]]; then echo 'Kit B unavailable' >&2; exit 3; fi
    read -r IMAGE BUNDLE < <(python3 "$HIL/named-baseline.py" "$STATUS")
    [[ "$IMAGE" =~ ^[0-9a-f]{64}$ && "$BUNDLE" =~ ^[0-9a-f]{64}$ ]]
    [[ "$CAND" != "$BUNDLE" ]] || exit 4
    printf '\n## %s KIT B IN USE: %s — 30-minute managed DE10 FogCast pc386 capture diagnostic at head %s, package %s; restore to image %s and bundle %s; evidence %s\n' "$(date -Iseconds)" "$OWNER" "$HEAD" "$(basename "$PKG" .fcore)" "$IMAGE" "$BUNDLE" "$OUT" >> "$STATUS"
    mkdir "$OUT"
    mkdir "$OUT/harness"
    cp -p "$HIL"/{kit-b-guard.sh,run-hil.py,managed.py,named-baseline.py,stall_helper.py,capture_profiles.py,queue_timeline.py,stream_audit.py,private_host.py,host_stall.py,host_load.py,exact_artifacts.py,host-source-commit,host-bin.sha256} "$OUT/harness/"
    (cd "$OUT/harness" && sha256sum *.py *.sh) > "$OUT/harness/inputs.sha256"
fi
printf '%s\n' "$IDENTITY" > "$OUT/seal-identities.json"
cp -- "$RECEIPT" "$OUT/software-receipt.json"
control=$(mktemp -d "/tmp/.ssh.managed-capture-$$.XXXXXXXX")
export FES_E2E_SSH_CONTROL="$control/c"
touch "$OUT/heartbeat"
(while sleep 30; do date -Iseconds > "$OUT/heartbeat"; done) &
BEAT=$!
close_runner() {
    "$HIL/kit-b-ssh" --close-control || :
    rmdir "$control" 2>/dev/null || :
    kill "$BEAT" 2>/dev/null || :
    wait "$BEAT" 2>/dev/null || :
}
trap close_runner EXIT

snapshot() {
    local okay=0
    for attempt in 1 2 3; do
      if "$HIL/kit-b-ssh" 'set -e
R=/media/fat/fogcast/releases
cat /proc/sys/kernel/random/boot_id
cat "$R/state.json"
sed -n "s/.*\(usb-storage.quirks=[^ ]*\).*/\1/p" /proc/cmdline
sha256sum /media/fat/idle.rbf /media/fat/linux/u-boot.txt /media/fat/fogcast/launcher.json /usr/share/mister-runtime/idle.rbf' > "$OUT/$1-boot.txt"; then okay=1; break; fi
      sleep 2
    done
    [[ $okay == 1 ]] || return 1
    timeout 60 "$FES_QUAL_SOFTWARE_CLIENT" --action status > "$OUT/$1-bundle.txt" || return 1
    python3 - "$OUT" "$1" "$IMAGE" "$BUNDLE" <<'PY'
import json
from pathlib import Path
import sys
out = Path(sys.argv[1])
run, image, bundle = sys.argv[2:]
boot_id, rest = (out / f"{run}-boot.txt").read_text().split("\n", 1)
envelope, consumed = json.JSONDecoder().raw_decode(rest)
state, hashes = envelope["payload"], rest[consumed:]
sw_raw = (out / f"{run}-bundle.txt").read_text()
sw, _ = json.JSONDecoder().raw_decode(sw_raw[sw_raw.index("{"):])
if (state["good"] != image or state.get("pending") or sw.get("active_bundle") != bundle
        or sw.get("selected") != bundle or sw.get("pending")
        or "usb-storage.quirks=152d:0583:i" not in hashes or len(boot_id) != 36):
    raise SystemExit("Kit B is off its named restore target")
(out / f"{run}.json").write_text(json.dumps({
    "boot_id": boot_id,
    "state": state,
    "hashes": hashes.strip(),
    "software": {key: sw.get(key) for key in ("active_bundle", "selected", "pending", "base_identity")},
}, sort_keys=True))
PY
}
if ! snapshot before || ! python3 "$HIL/managed.py" ready "$BUNDLE"; then
    printf -- '- %s %s: initial named baseline could not be verified; claim retained.\n' "$(date -Iseconds)" "$OWNER" >> "$STATUS"
    exit 4
fi
capture_log() {
    "$HIL/kit-b-ssh" 'cd /run/fogcast/software && test -r supervisor.log &&
        for log in supervisor.log.1 supervisor.log; do
          if test -r "$log"; then grep -E "pc386 capture:|\"profile\":\"pc386-(capture|queue)-v1\"" "$log" || :; fi
        done'
}
capture_log > "$OUT/reader-log-before.txt" 2> "$OUT/reader-log-before.err" || :
rc=0
ran=0
if python3 "$HIL/managed.py" candidate "$OUT" "$BUNDLE" "$CAND" "$SW" > "$OUT/install-activate.log" 2>&1 &&
   "$HIL/kit-b-ssh" 'cat /sys/module/fes_window/version' > "$OUT/loaded-window-version.txt" &&
   [[ "$(tr -d '\r\n' < "$OUT/loaded-window-version.txt")" == "$MODULE_VERSION" ]] &&
   "$HIL/kit-b-ssh" 'sha256sum /run/fogcast/software/current/bin/pc386-native-capture-reader' > "$OUT/loaded-reader-sha256.txt" &&
   [[ "$(awk '{print $1}' "$OUT/loaded-reader-sha256.txt")" == "$READER_SHA" ]]; then
    ran=1
    load=()
    if [[ "$QUAL_CASE" == loaded ]]; then load=(--load); fi
    timeout --kill-after=120s 80m python3 "$HIL/run-hil.py" --source "$FES" --kit B --owner "$OWNER" --package "$PKG" --out "$OUT/session" "${load[@]}" > "$OUT/session.log" 2>&1 || rc=$?
else
    rc=6
fi
capture_log > "$OUT/reader-log-after.txt" 2> "$OUT/reader-log-after.err" || :
session_idle=1
if [[ $ran == 1 ]]; then
    python3 - "$OUT/session/result.json" <<'ENDPY' || session_idle=0
import json,sys
after=json.load(open(sys.argv[1]))["after"]
if after != {"agent":"idle","lease":"free","left":[],"recovery_required":False,"rebooted":False}: sys.exit(1)
ENDPY
fi
if [[ $session_idle == 0 ]]; then
    printf -- '- %s %s: session cleanup not verified; claim retained for owner recovery. Evidence %s\n' "$(date -Iseconds)" "$OWNER" "$OUT" >> "$STATUS"
    echo "Restore incomplete: session recovery required. Evidence $OUT" >&2
    exit 5
fi
if python3 "$HIL/managed.py" restore "$OUT" "$BUNDLE" "$CAND" > "$OUT/restore.log" 2>&1 && snapshot after && cmp "$OUT/before.json" "$OUT/after.json" && python3 "$HIL/managed.py" ready "$BUNDLE"; then
    printf '\n## %s KIT B FREE — %s completed (rc=%s); verified image %s and bundle %s, no reboot, idle and lease-free; evidence %s\n' "$(date -Iseconds)" "$OWNER" "$rc" "$IMAGE" "$BUNDLE" "$OUT" >> "$STATUS"
else
    printf -- '- %s %s: named restore not verified; claim retained. Evidence %s\n' "$(date -Iseconds)" "$OWNER" "$OUT" >> "$STATUS"
    echo "Restore incomplete: claim retained. Evidence $OUT" >&2
    exit 5
fi
# Drop all kit locks before independent host decoding. No kit calls follow here.
close_runner
trap - EXIT
exec 6>&- 7>&- 8>&- 9>&-
if [[ -f "$OUT/session/result.json" ]]; then
    python3 "$HIL/queue_timeline.py" "$OUT" > "$OUT/queue-timelines.json" 2> "$OUT/queue-timeline.err" || { if [[ $rc == 0 ]]; then rc=9; fi; }
    for label in first retry; do
        if [[ -f "$OUT/session/$label-publication.json" ]]; then
            if timeout --kill-after=10s 45m python3 "$HIL/stream_audit.py" "$OUT/session" --case "$label" > "$OUT/$label-audit.log" 2>&1; then
                tail -n 1 "$OUT/$label-audit.log" | jq -e . > "$OUT/$label-audit.json"
            else
                rc=7
            fi
        fi
    done
    if [[ $rc == 0 ]]; then
        python3 "$HIL/capture_profiles.py" "$OUT" > "$OUT/correlated-profiles.json" 2> "$OUT/profile-check.err" || rc=8
    fi
fi
printf '%s\n' "$rc" > "$OUT/final-exit-code"
printf 'HIL rc=%s restore=verified evidence=%s\n' "$rc" "$OUT"
exit "$rc"
