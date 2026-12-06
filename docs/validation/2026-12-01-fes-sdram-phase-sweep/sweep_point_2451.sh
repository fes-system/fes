#!/bin/sh
# Run one slice 3 sweep point on one kit: sweep_point_2451.sh KIT SAMPLE_PS LABEL
set -e
H=/home/deano/fes-hil/fes-sdram-s2-hil
B=/home/deano/fes-scratch/fes-sdram-phase-sweep/sources/misteross/build/fes-ramtest-quartus-100-s$2
P=$H/sweep-s$2.fcore
[ -f "$P" ] || { echo "missing $P (the round copies it)"; exit 1; }
# Wait until the kit's status file reads FREE; never take a claimed kit.
until tail -n 20 /home/deano/kit-status/kit$1-STATUS.md | grep '^## ' | tail -n 1 | grep -q "KIT $1 FREE"; do sleep 60; done
cd $H && exec python3 ramtest_s2_trial.py --kit $1 --frames 10 --package "$P" --label "sweep-$3-s$2" --source "ab6210d86+ (#2451 slice 3 phase sweep, Quartus check build, read sample $2 ps)"
