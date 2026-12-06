#!/bin/sh
# One slice 3 round: sweep_round_2451.sh LABEL SAMPLE_PS KITS ("A B", "A" or "B").
# Runs the point on each kit in parallel, then writes sheet-LABEL.png: each
# kit's last frame cropped to the verdict rows (status, ERR, byte preflight)
# and the SDRAM latency row, Kit A above Kit B.
H=/home/deano/fes-hil/fes-sdram-s2-hil
cd $H
P=$H/sweep-s$2.fcore
[ -f "$P" ] || cp /home/deano/fes-scratch/fes-sdram-phase-sweep/sources/misteross/build/fes-ramtest-quartus-100-s$2/comparison.fcore "$P"
for k in $3; do
  if grep -q '"restored": true' sweep-$k-$1.log 2>/dev/null; then continue; fi
  ./sweep_point_2451.sh $k $2 $1 > sweep-$k-$1.log 2>&1 &
done
wait
inputs=""; filters=""; n=0
for k in $3; do
  dir=$(sed -n 's/^HIL STARTED [AB] //p' sweep-$k-$1.log)
  last=$(ls $dir/capture-*.png | tail -n 1)
  inputs="$inputs -i $last"
  filters="$filters[$n:v]split[a$n][b$n];[a$n]crop=1440:185:240:0[t$n];[b$n]crop=1440:45:240:715[l$n];[t$n][l$n]vstack[k$n];"
  n=$((n+1))
done
stack=""; i=0; while [ $i -lt $n ]; do stack="$stack[k$i]"; i=$((i+1)); done
if [ $n -gt 1 ]; then filters="$filters${stack}vstack=inputs=$n,scale=960:-1[out]"; else filters="${filters}[k0]scale=960:-1[out]"; fi
ffmpeg -loglevel error -y $inputs -filter_complex "$filters" -map "[out]" sheet-$1.png
for k in $3; do grep -h FINISHED sweep-$k-$1.log | sed 's/.*"kit": "\([AB]\)".*"restored": \(true\|false\).*/kit \1 restored \2/'; done
