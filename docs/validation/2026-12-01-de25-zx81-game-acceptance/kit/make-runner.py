#!/usr/bin/env python3
"""make-runner.py MAIN_RUNNER OUT: copy main's scripts/powerboat/hil-de25-core.sh and add the ZX81-family corpus
operator hold after every package's smoke and conformance, before the final Stop and the baseline restore. The hold
runs ZX_HOLD_DRIVER against the runner's private host until it quits or ZX_HOLD_CAP seconds pass. Nothing else in
the runner changes: its claim, exact-head software, smoke, conformance, restore and MENU check stay as on main."""
import sys
src = open(sys.argv[1]).read()
anchor = 'PASS=$ALL_PASS\n'
assert src.count(anchor) == 1, 'anchor not unique'
hold = '''# ZX81-family game corpus (Claude, de25 tier 1): after every package's smoke and
# conformance, hold the claim for the operator driver until it quits or ZX_HOLD_CAP.
if [ -n "${ZX_HOLD_DRIVER:-}" ] && [ "$SW_READY" = 1 ]; then
  curl --noproxy '*' -sS --max-time 30 -H 'Content-Type: application/json' -d '{"target":"de25"}' "http://$API/api/v1/session/stop" > "$D/out/stop-before-hold.json" 2>/dev/null || true
  mkdir -p "$D/hold"
  for i in "${!PKGS[@]}"; do printf '%s %s %s\\n' "${SLUGS[$i]}" "${PKGS[$i]}" "${PKG_SHAS[$i]}"; done > "$D/hold/packages"
  touch "$D/HOLD-READY"
  echo "operator hold start $(date -Is)" | tee -a "$D/logs/driver.log"
  set +e
  C_API="http://$API" C_FOGCAST="$PRIVATE_FOGCAST" timeout --signal=TERM --kill-after=60 "${ZX_HOLD_CAP:-14400}" python3 "$ZX_HOLD_DRIVER" D25 "$D/hold" >"$D/logs/hold.log" 2>&1
  echo "operator hold end rc=$? $(date -Is)" | tee -a "$D/logs/driver.log"
  set -e
  rm -f "$D/HOLD-READY"
fi
'''
out = src.replace(anchor, hold + anchor)
open(sys.argv[2], 'w').write(out)
