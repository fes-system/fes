#!/bin/bash
# Quartus Pro synthesis of each DE25 machine that builds the shared mailbox,
# from a clean checkout of the PR head. Generation takes the Pro lease itself;
# quartus_syn runs under quartus_jobs.py. No fit, no timing, no programming file.
#   claude_kbevents_de25_synth.sh <machine>:<model> ...
set -u
D=/data/claude-kbevents/d12
T=$D/head25/sources/misteross
Q=/data/altera_pro/26.3
Z=/data/fes-de25-1297-9b36e4729/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip
export QUARTUS_ROOTDIR=$Q/quartus
for cell in "$@"; do
  m=${cell%%:*}; model=${cell##*:}; out=$D/de25/$m-$model; mkdir -p $D/de25
  if [ -f "$out/synth.rc" ]; then echo "SKIP $cell"; continue; fi
  rm -rf "$out"
  ( cd $T && python3 boards/de25nano/$m/build.py generate --vendor-archive $Z --output "$out" \
      --model "$model" --quartus-root $Q ) > $D/de25/$m-$model.generate.log 2>&1
  rc=$?; echo "$cell generate rc=$rc $(date -u +%T)"
  [ $rc -ne 0 ] && continue
  ( cd "$out/combined/hps/project" && python3 $T/scripts/quartus_jobs.py run --edition pro \
      --label "claude-kbevents DE25 $cell synthesis" -- $Q/quartus/bin/quartus_syn golden_top ) \
      > $D/de25/$m-$model.synth.log 2>&1
  rc=$?; echo $rc > "$out/synth.rc"; echo "$cell synth rc=$rc $(date -u +%T)"
done
