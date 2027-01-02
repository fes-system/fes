#!/bin/bash
# HILQ adapter: keep its unit alive while lander-watch supervises the DE25 runner.
set -euo pipefail
KIT=$1 PR=$2 HEAD=$3 BUILD=$4 RUN=$5
# POOL takes the kit de25_pool.py claimed for this job; HILQ names J8G "D25".
if [ "$KIT" = POOL ]; then
  case "${DE25_SERIAL:?POOL needs a de25_pool claim}" in TRWU8J8G) KIT=D25;; *) KIT=${DE25_SERIAL: -3}; KIT=${KIT^^};; esac
  export C_KIT=$KIT
fi
if ! [[ "$KIT" =~ ^[A-Z0-9]{2,12}$ ]] || [ "$KIT" = A ] || [ "$KIT" = B ]; then
  echo "DE25 watcher received kit=$KIT" >&2; exit 2
fi
: "${LW_REPO:?LW_REPO required}" "${LW_PR:?LW_PR required}" "${LW_HEAD:?LW_HEAD required}"
[ "$LW_REPO" = fes-system/fes ] && [ "$LW_PR" = "$PR" ] && [ "$LW_HEAD" = "$HEAD" ] || { echo "watcher identity mismatch" >&2; exit 2; }
mkdir -p "$RUN"
printf '%s\n' "$KIT" > "$RUN/claimed-kit"
# One exact-head run smokes every sealed package under a single claim; each
# package after the first may add one 1800 s smoke plus install and stop.
PACKAGES=$(grep -c '^DONE ' "$BUILD/core-build.result" 2>/dev/null || true)
[ "${PACKAGES:-0}" -ge 1 ] || PACKAGES=1
RUNNER=${HILQ_DE25_RUNNER:-${FES_NIGHTLY_HIL_DE25_CORE:-/home/deano/lander-hilq/hil-de25-core.sh}}
CAP=${HILQ_DE25_CAP:-$((10800 + (PACKAGES - 1) * 2400))}
WATCH=$("${LW_START:-/home/deano/lander-watch/bin/lw-start}" "hilq-de25-pr${PR}-${HEAD:0:8}" "$CAP" -- \
  env HILQ_D25_WATCH_JOB=1 DE25_RUN_DIR="$RUN" "$RUNNER" "$KIT" "$PR" "$HEAD" "$BUILD" "$RUN")
printf '%s\n' "$WATCH" > "$RUN/lander-watch-job.txt"
while [ ! -f "$WATCH/result.txt" ]; do sleep 2; done
cat "$WATCH/result.txt" > "$RUN/lander-watch-result.txt"
cat "$WATCH/result.txt"
# The runner only says NOTSTARTED or NEEDSSOFTWARE before it changes the kit.
# Pass its 3 on, so de25_pool can check that and release the kit instead of
# holding it for a person.
case "$(cat "$RUN/verdict" 2>/dev/null || true)" in PASS) exit 0;; NOTSTARTED|NEEDSSOFTWARE) exit 3;; *) exit 1;; esac
