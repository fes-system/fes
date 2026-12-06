#!/bin/bash
# B1 gate rerun on the A2+N baseline: wait for the B2 build, then retry until D25 is FREE.
R=/data/claude-b1-gate-ecd1d566
cd $R
while ! grep -q "ALL DONE\|FAIL" build-main-b.log; do sleep 30; done
grep -q "ALL DONE" build-main-b.log || { echo "B2 build failed" > rerun-final.txt; exit 1; }
B2=$(cat card-main-b/release-b.path)
cd $R/gate-src
for attempt in $(seq 1 480); do
  OUT=$R/rerun-$(date +%Y%m%dT%H%M%S)
  python3 scripts/powerboat/de25-image-gate.py --release-b "$B2" --source $R/gate-src --revision e6bbdd6507b09a1b48aa41d22fa2eab96fca2aec --out $OUT --owner "Claude B1 gate (de25-b1-recovery-gate)" --pr "B1 gate rerun (fes#2329; A2+N baseline from main de5d12e2)" > $R/rerun-attempt.log 2>&1
  rc=$?
  if [ $rc != 3 ]; then echo "gate exit $rc evidence $OUT" > $R/rerun-final.txt; cp $R/rerun-attempt.log $OUT/gate-stdout.log; exit $rc; fi
  rm -rf $OUT
  sleep 60
done
echo "gave up waiting for FREE" > $R/rerun-final.txt
