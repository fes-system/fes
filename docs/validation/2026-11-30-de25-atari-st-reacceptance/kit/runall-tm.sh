#!/bin/bash
# runall-tm.sh RUN HOLD OUT: Xenon and Terramex rerun in one hold: entries, Xenon (1500 s recording), Terramex (two launches), records, then quit the hold.
R=$1; H=$2; OUT=$3; cd /data/de25-st-t1/kit; ln -sfn $H runs/$R
note(){ echo "$(date +%T) $*" | tee -a runs/$R/notes.txt; }
python3 setup-entries.py $H $OUT $R > runs/$R/setup.log 2>&1 || { note setup failed; ./cmd.py $H "{\"op\":\"quit\"}"; exit 1; }
note setup done
./case-xenon.sh $R 1500 > runs/$R/case-xenon.log 2>&1
./case-tm.sh $R 660 > runs/$R/case-tm.log 2>&1
./records.sh $R 90 > runs/$R/records.txt 2>&1
note all cases done
./cmd.py $H "{\"op\":\"quit\"}" > /dev/null
