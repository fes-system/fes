#!/bin/bash
# blackcount.sh CLAIMDIR [RUN]: #2453 black-frame count (peak luma <= 7) for every captured still (smoke, conformance,
# hold grabs) and every frame of the hold recordings (.mkv). Prints per-file counts and the black stills. A still or
# recording ffmpeg cannot read in full is reported and fails the count (exit 1) instead of counting as not black.
D=$1; H=$(readlink -f /data/de25-st-t1/kit/runs/${2:-n1})
# ymax FILE: peak luma per frame; exits 1 when ffmpeg reports any decode error (-xerror), so a partly damaged
# capture fails rather than counting only its readable frames.
ymax(){ local out; out=$(ffmpeg -v error -xerror -i "$1" -vf signalstats,metadata=print:key=lavfi.signalstats.YMAX:file=- -f null - 2>/dev/null) || return 1
  echo "$out" | awk -F= "/YMAX/{print int(\$2)}"; }
n=0; b=0; u=0
while IFS= read -r f; do n=$((n+1)); y=$(ymax "$f") && y=$(echo "$y" | head -1) || y=
  if [ -z "$y" ]; then u=$((u+1)); echo "UNREADABLE still $f"
  elif [ "$y" -le 7 ]; then b=$((b+1)); echo "BLACK still $f ymax=$y"; fi
done < <(find $D/out $H -name "*.png" -not -name "live.png" | sort)
echo "stills: $b black of $((n - u)) read; $u unreadable"
tb=0; tn=0
for v in $(find $H -name "*.mkv" | sort); do
  if ! ys=$(ymax "$v") || [ -z "$ys" ]; then u=$((u+1)); echo "UNREADABLE video $v (ffmpeg decode error)"; continue; fi
  c=$(echo "$ys" | grep -c .); k=$(echo "$ys" | awk "\$1<=7" | grep -c .)
  runs=$(echo "$ys" | awk "{if(\$1<=7){r++} else {if(r){print r; r=0}}} END{if(r)print r}" | sort -n | tail -3 | tr "\n" " ")
  echo "video $(basename $v): $k black of $c frames; longest black runs: $runs"; tb=$((tb+k)); tn=$((tn+c))
done
echo "video: $tb black of $tn frames"
[ $u -eq 0 ] || { echo "FAIL: $u captures could not be read"; exit 1; }
