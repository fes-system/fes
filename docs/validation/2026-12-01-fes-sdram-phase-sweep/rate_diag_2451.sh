#!/bin/sh
# Slice 3 rate diagnostics (Quartus check builds at d7c9b1207, #2542 fix), after the #2542 seal runs.
H=/home/deano/fes-hil/fes-sdram-s2-hil
until grep -q "PLLGRID KITS DONE" $H/pllgrid-seal-kits.log; do sleep 60; done
cd $H
for M in 50 120 133; do
  for K in A B; do
    until tail -n 20 /home/deano/kit-status/kit$K-STATUS.md | grep '^## ' | tail -n 1 | grep -q "KIT $K FREE"; do sleep 60; done
    python3 ramtest_s2_trial.py --kit $K --frames 10 --package $H/rate-$M-d7c9b1207.fcore --label rate-$M-d7c9b1207 --source "d7c9b1207 (#2451 slice 3 rate diagnostic, Quartus check build, $M MHz)"
    echo "RATE $M KIT $K EXIT $?"
  done
done
echo RATE DIAG DONE
