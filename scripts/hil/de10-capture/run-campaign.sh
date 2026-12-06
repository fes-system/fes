#!/bin/bash
# Run three separate managed Kit B claims from one exact software snapshot.
set -euo pipefail
umask 077
src=$(cd "$(dirname "$0")" && pwd)
repo=$(git -C "$src" rev-parse --show-toplevel)
[[ $# == 4 ]] || { echo "usage: $0 SEALED.fcore bundle.tar seal-evidence.json HOST_BUILD_DIR" >&2; exit 2; }
pkg=$(realpath -e "$1")
bundle=$(realpath -e "$2")
seal=$(realpath -e "$3")
host=$(realpath -e "$4")
head=$(git -C "$repo" rev-parse HEAD)
[[ -z "$(git -C "$repo" status --porcelain)" ]]
[[ -x "${FES_QUAL_KIT_SSH:?}" && -x "${FES_QUAL_SOFTWARE_CLIENT:?}" && -r "${FES_QUAL_CONFIG:?}" ]]
export FES_QUAL_CONFIG FES_QUAL_SOFTWARE_CLIENT
out="$repo/out/de10-capture-qualification"
stage="$out/hil-prep"
mkdir -p "$stage"
exec 5>"$out/campaign.lock"
flock -n 5
for f in "$src"/*.py "$src"/kit-b-guard.sh; do cp -p "$f" "$stage/"; done
ln -sfn "$(realpath -e "$FES_QUAL_KIT_SSH")" "$stage/kit-b-ssh"
python3 "$stage/stage-host.py" "$head" "$host"
"$stage/kit-b-guard.sh" --check-only "$pkg" "$bundle" "$seal"
campaign=$(mktemp -d "$out/campaign-${head:0:9}-XXXXXXXX")
printf '%s\n' "$campaign"
printf '%s\n' "$head" > "$campaign/head"
(while sleep 30; do date -Iseconds > "$campaign/heartbeat"; done) &
beat=$!
trap 'kill "$beat" 2>/dev/null || :; wait "$beat" 2>/dev/null || :' EXIT

compress_wire() {
    local raw="$1/session/first-wire.raw" audit="$1/first-audit.json" sha actual partial
    [[ -f "$raw" && ! -L "$raw" ]] || return 1
    sha=$(jq -er .wire_sha256 "$audit")
    [[ "$sha" =~ ^[0-9a-f]{64}$ && ! -e "$raw.zst" ]]
    partial="$raw.zst.partial"
    [[ ! -e "$partial" ]]
    timeout --kill-after=15s 30m nice -n 8 zstd -q -1 -T2 "$raw" -o "$partial"
    actual=$(timeout --kill-after=15s 30m bash -o pipefail -c 'zstd -qdc "$1" | sha256sum' _ "$partial")
    [[ "${actual%% *}" == "$sha" ]]
    mv -T -- "$partial" "$raw.zst"
    sha256sum -- "$raw.zst" > "$1/compressed-wire.sha256"
    printf '%s  first-wire.raw\n' "$sha" > "$1/decompressed-wire.sha256"
    rm -- "$raw"
}

for mode in normal-1 normal-2 loaded; do
    printf '%s %s\n' "$(date -Iseconds)" "$mode" | tee -a "$campaign/progress.log"
    # rc 3 is a busy kit with no claim or board contact. A real failure stops
    # the campaign so its evidence can be handled before a new hardware attempt.
    deadline=$((SECONDS + 3600))
    while true; do
        rc=0
        FES_QUAL_CASE="$mode" "$stage/kit-b-guard.sh" "$pkg" "$bundle" "$seal" >> "$campaign/$mode.log" 2>&1 || rc=$?
        if [[ $rc != 3 || $SECONDS -ge $deadline ]]; then break; fi
        sleep 30
    done
    cat "$campaign/$mode.log"
    [[ $rc == 0 ]] || exit "$rc"
    run=$(sed -n 's/^HIL rc=0 restore=verified evidence=//p' "$campaign/$mode.log")
    [[ "$run" == "$stage"/kit-b-*-"$mode" && -d "$run" ]]
    cmp -- "$run/before.json" "$run/after.json"
    if [[ "${FES_QUAL_COMPRESS_WIRE:-0}" == 1 ]]; then compress_wire "$run"; fi
    printf '%s\n' "$run" > "$campaign/$mode.run"
done
python3 "$stage/campaign_report.py" "$campaign" > "$campaign/result.json"
printf 'PASS %s\n' "$campaign/result.json"
