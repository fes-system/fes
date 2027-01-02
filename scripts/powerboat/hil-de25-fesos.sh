#!/bin/bash
# Exact-head bare-metal FesOS Contract 5 HIL runner for a serial-attached DE25 kit.
# Usage: hil-de25-fesos.sh KIT PR FULLHEAD BUILD_DIR RUN_DIR
# Exit codes: 0=PASS, 3=NOTSTARTED (preflight refused before touching kit), 75=restore unverified, 1=FAIL.
set -Eeuo pipefail

KIT=$1 PR=$2 HEAD=$3 BUILD=$4 RUN=$5
POLICY_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
[[ "$HEAD" =~ ^[0-9a-f]{40}$ ]] || { echo "full exact 40-hex HEAD required" >&2; exit 2; }
if ! [[ "$KIT" =~ ^[A-Z0-9]{2,12}$ ]] || [ "$KIT" = A ] || [ "$KIT" = B ]; then
  echo "DE25 FesOS runner refuses kit $KIT" >&2
  exit 2
fi

mkdir -p "$RUN/logs"
LOG=$RUN/logs/driver.log
notstarted() {
  local msg=$1
  echo "DONE verdict=NOTSTARTED $msg" | tee -a "$LOG"
  printf 'NOTSTARTED\n' > "$RUN/verdict"
  exit 3
}

case "$KIT" in
  D25) SERIAL=TRWU8J8G ;;
  CBL) SERIAL=TRWU8CBL ;;
  *)
    if [ -n "${DE25_SERIAL:-}" ]; then
      SERIAL=$DE25_SERIAL
    else
      BDIR=${DE25_BASELINES_DIR:-/home/deano/fes-hil/baselines}
      MATCHES=("$BDIR"/current-restore-de25-*"$KIT".json)
      if [ "${#MATCHES[@]}" -ne 1 ] || [ ! -f "${MATCHES[0]}" ]; then
        notstarted "no unique restore baseline for kit $KIT"
      fi
      SERIAL=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("serial",""))' "${MATCHES[0]}")
      [ -n "$SERIAL" ] || notstarted "missing serial in baseline ${MATCHES[0]}"
    fi
    ;;
esac

if [ "${DE25_POOL_HELD:-0}" = 1 ]; then
  if [ "${DE25_SERIAL:-}" != "$SERIAL" ]; then
    notstarted "DE25_SERIAL mismatch (got=${DE25_SERIAL:-unset} want=$SERIAL)"
  fi
  if [ -n "${DE25_RUN_DIR:-}" ]; then
    RUN_CANON=$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$RUN")
    ENV_CANON=$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$DE25_RUN_DIR")
    if [ "$RUN_CANON" != "$ENV_CANON" ]; then
      notstarted "DE25_RUN_DIR mismatch (got=$ENV_CANON want=$RUN_CANON)"
    fi
  fi
fi

ARTIFACT=$BUILD/UPLOAD.BIN
[ -s "$ARTIFACT" ] || notstarted "missing UPLOAD.BIN at $ARTIFACT"

META=$BUILD/fesos-build.json
[ -f "$META" ] || notstarted "missing fesos-build.json at $META"
META_ERR=$(python3 - "$ARTIFACT" "$META" "$HEAD" <<'PY'
import hashlib, json, sys
art, meta_path, head = sys.argv[1:4]
try:
    meta = json.loads(open(meta_path, encoding="utf-8").read())
except (OSError, ValueError) as exc:
    print(f"unreadable fesos-build.json: {exc}")
    raise SystemExit(1)
if meta.get("head") != head:
    print(f"fesos-build.json head mismatch ({meta.get('head')} != {head})")
    raise SystemExit(1)
got = hashlib.sha256(open(art, "rb").read()).hexdigest()
want = meta.get("sha256", "")
if not want or got != want:
    print(f"UPLOAD.BIN sha256 mismatch ({got} != {want})")
    raise SystemExit(1)
PY
) || notstarted "$META_ERR"

BY_ID_DIR=${DE25_SERIAL_BY_ID_DIR:-/dev/serial/by-id}
if [ -n "${DE25_UART_DEV:-}" ]; then
  UART_DEV=$DE25_UART_DEV
else
  BASELINE_PATH=${DE25_RESTORE_BASELINE:-}
  if [ -z "$BASELINE_PATH" ]; then
    BDIR=${DE25_BASELINES_DIR:-/home/deano/fes-hil/baselines}
    CANDIDATE="$BDIR/current-restore-de25-${SERIAL}.json"
    [ -f "$CANDIDATE" ] && BASELINE_PATH=$CANDIDATE
  fi
  UART_DEV=""
  if [ -n "$BASELINE_PATH" ] && [ -f "$BASELINE_PATH" ]; then
    UART_DEV=$(python3 - "$BASELINE_PATH" "$BY_ID_DIR" <<'PY'
import json, re, sys
path, by_id = sys.argv[1:3]
try:
    data = json.loads(open(path, encoding="utf-8").read())
except (OSError, ValueError):
    data = {}
uart_dev = str(data.get("uart_dev") or "").strip()
usb_serial = str(data.get("usb_serial") or "").strip()
if uart_dev:
    print(uart_dev)
elif usb_serial and re.fullmatch(r"[A-Za-z0-9]{4,32}", usb_serial):
    print(f"{by_id}/usb-TERASIC_DE25-Nano_{usb_serial}-if02-port0")
PY
)
  fi
  [ -n "$UART_DEV" ] || UART_DEV=$BY_ID_DIR/usb-TERASIC_DE25-Nano_${SERIAL}-if02-port0
fi
[ -e "$UART_DEV" ] || notstarted "missing local USB-serial device $UART_DEV"
export DE25_UART_DEV="$UART_DEV"

FCORE=${FESOS_TEST_FCORE:-/home/deano/fes-hil/k72-gate/packages/zx81/030f3c26dd3527ab95494faba4898194f8bb6b992b8fb689ed25c95520770f23.fcore}
[ -f "$FCORE" ] || notstarted "missing test fcore at $FCORE"

VERIFY_PY=${FESOS_VERIFY_PY:-$POLICY_DIR/verify_fesos_2b.py}
[ -f "$VERIFY_PY" ] || notstarted "missing verify_fesos_2b.py at $VERIFY_PY"

CMD=(
  python3 -u "$VERIFY_PY"
  --artifact "$ARTIFACT"
  --fcore "$FCORE"
  --run-dir "$RUN"
  --serial "$SERIAL"
  --head "$HEAD"
  --kssh "${DE25_KSSH:-/home/deano/lander-hilq/kits/kssh}"
  --audio-mode "${FESOS_AUDIO_MODE:-auto}"
)
if [[ "$PR" =~ ^[0-9]+$ ]] && [ "$PR" -gt 0 ]; then
  CMD+=(--pr "$PR")
fi
[ -z "${FESOS_HOST_BIN:-}" ] || CMD+=(--host-bin "$FESOS_HOST_BIN")
[ -z "${FESOS_APPCORE_BENCH_FCORE:-}" ] || CMD+=(--appcore-bench-fcore "$FESOS_APPCORE_BENCH_FCORE")
[ -z "${FESOS_DREAMCAST_HYBRID_FCORE:-}" ] || CMD+=(--dreamcast-hybrid-fcore "$FESOS_DREAMCAST_HYBRID_FCORE")
[ -z "${FESOS_DREAMCAST_BIOS:-}" ] || CMD+=(--dreamcast-bios "$FESOS_DREAMCAST_BIOS")
[ -z "${FESOS_RESTORE_PY:-}" ] || CMD+=(--restore-py "$FESOS_RESTORE_PY")
[ -z "${FESOS_RERECORD_PY:-}" ] || CMD+=(--rerecord-py "$FESOS_RERECORD_PY")

echo "START fesos-hil kit=$KIT serial=$SERIAL pr=$PR head=$HEAD artifact=$ARTIFACT" | tee -a "$LOG"
set +e
"${CMD[@]}" 2>&1 | tee -a "$LOG"
vrc=${PIPESTATUS[0]}
set -e

case "$vrc" in
  0)
    printf 'PASS\n' > "$RUN/verdict"
    echo "DONE verdict=PASS kit=$KIT serial=$SERIAL head=$HEAD" | tee -a "$LOG"
    exit 0
    ;;
  20)
    printf 'NOTSTARTED\n' > "$RUN/verdict"
    echo "DONE verdict=NOTSTARTED preflight refused (verify_fesos_2b rc=20)" | tee -a "$LOG"
    exit 3
    ;;
  75)
    printf 'FAIL\n' > "$RUN/verdict"
    echo "DONE verdict=FAIL restore_verified=false (verify_fesos_2b rc=75)" | tee -a "$LOG"
    exit 75
    ;;
  *)
    printf 'FAIL\n' > "$RUN/verdict"
    echo "DONE verdict=FAIL verify_fesos_2b rc=$vrc" | tee -a "$LOG"
    exit 1
    ;;
esac
