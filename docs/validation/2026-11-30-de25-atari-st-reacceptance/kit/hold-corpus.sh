#!/bin/bash
# hold-corpus.sh: when the claim opens its hold, run every corpus case (runall.sh, run n1) inside it.
R=/data/de25-st-2481
until [ -e $R/current ] && [ -e "$(cat $R/current)/HOLD-READY" ]; do [ -e $R/claim.finished ] && exit 0; sleep 10; done
D=$(cat $R/current); /data/de25-st-t1/kit/runall.sh n1 $D/hold $D/out
