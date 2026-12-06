#!/bin/bash
# Each affected core's Yosys netlist, BUILD_ID pinned to 32 zeros, at the PR
# base and head, one shared tool install. No GPU, no route.
#   claude_kbevents_cond1.sh <p1|p2> <core...>
set -u
PASS="$1"; shift
D=/data/claude-kbevents/d12
CACHE=/home/deano/fes/out/cache/misteross-toolchains
OUT="$D/cond1-$PASS"; mkdir -p "$OUT"
for core in "$@"; do for SIDE in base head; do
  name="${core#fes.}"; dest="$OUT/$name-$SIDE"
  if [ -f "$dest/netlist.json" ]; then echo "SKIP $core $SIDE"; continue; fi
  python3 "$D/netlist_digest.py" --tree "$D/$SIDE/sources/misteross" --core "$core" \
      --cache-root "$CACHE" --out "$dest" > "$OUT/$name-$SIDE.log" 2>&1
  echo "$core $SIDE $PASS rc=$? $(date -u +%T)"
done; done
