#!/bin/bash
# blackruns.sh MKV...: frame rate, then every black run (peak luma <= 7) as start-second and length in frames.
for v in "$@"; do
  fps=$(ffprobe -v error -select_streams v:0 -show_entries stream=avg_frame_rate -of csv=p=0 "$v")
  echo "== $(basename $v) fps=$fps"
  ffmpeg -v error -i "$v" -vf signalstats,metadata=print:key=lavfi.signalstats.YMAX:file=- -f null - 2>/dev/null |
    awk -F= -v fps="$fps" "BEGIN{split(fps,a,\"/\"); r=a[1]/(a[2]?a[2]:1)} /YMAX/{y=int(\$2); if(y<=7){if(!n)s=i; n++} else {if(n){printf \"%.1fs %d\\n\", s/r, n; n=0}} i++} END{if(n)printf \"%.1fs %d (end)\\n\", s/r, n}"
done
