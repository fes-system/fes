#!/bin/bash
# case-xenon.sh RUN [CAP]: Xenon (joystick) inside a hold: launch, title, fire, 11 min of xplay with a frame a minute,
# Stop, relaunch, fire. Recording RUN-x-play, audio RUN-x-audio, each capped at CAP seconds (1080).
R=$1; CAP=${2:-1080}; cd /data/de25-st-t1/kit; O=runs/$R; F=$O/fr; mkdir -p $F
note(){ echo "$(date +%T) $*" | tee -a $O/notes.txt; }
snap(){ cp $O/live.png $F/$R-$1.png; }
G=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["entries"]["xenon"]["game_id"])' $O/gids.json)
T0=$(date +%s); ./vrec.sh $R $R-x-play $CAP > /dev/null 2>&1 & VP=$!; for i in $(seq 30); do [ $(stat -c %Y runs/$R/live.png 2>/dev/null || echo 0) -gt $T0 ] && break; sleep 1; done
./cmd.py $O "{\"op\":\"audio_start\",\"name\":\"$R-x-audio\",\"s\":$CAP}" > /dev/null
./cmd.py $O '{"op":"stop"}' "{\"op\":\"launch\",\"game_id\":\"$G\"}" '{"op":"sleep","s":25}' > /dev/null; snap x-title; note xenon launched
./cmd.py $O '{"op":"joy","b":"fire","hold":0.2}' '{"op":"sleep","s":4}' > /dev/null; snap x-start; note xenon play start
( for i in $(seq 1 11); do sleep 60; snap x-p$(printf %02d $i); done ) & python3 xplay.py $R 660; wait; note xenon play end
./cmd.py $O '{"op":"stop"}' '{"op":"sleep","s":5}' > /dev/null; snap x-stopped; note stopped
./cmd.py $O "{\"op\":\"launch\",\"game_id\":\"$G\"}" '{"op":"sleep","s":25}' > /dev/null; snap x-relaunch-title
./cmd.py $O '{"op":"joy","b":"fire","hold":0.2}' '{"op":"sleep","s":6}' > /dev/null; snap x-relaunch-start; note relaunch fire
./cmd.py $O '{"op":"stop"}' '{"op":"audio_stop"}' > /dev/null; kill $VP; wait $VP 2>/dev/null; sleep 2; note xenon done
