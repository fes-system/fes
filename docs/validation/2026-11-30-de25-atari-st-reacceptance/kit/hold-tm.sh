#!/bin/bash
# hold-tm.sh: when the second claim opens its hold, run the Xenon and Terramex rerun (runall-tm.sh, run n2) inside it.
R=/data/de25-st-2481
until [ -e $R/current2 ] && [ -e "$(cat $R/current2)/HOLD-READY" ]; do [ -e $R/claim2.finished ] && exit 0; sleep 10; done
D=$(cat $R/current2); /data/de25-st-t1/kit/runall-tm.sh n2 $D/hold $D/out
