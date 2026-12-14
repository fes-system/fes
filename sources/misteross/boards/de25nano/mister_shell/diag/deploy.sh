#!/bin/bash
# Diagnostic only (removed before the PR): an HVIO-reconfigurable IOPLL's parameters.
set -u
O="$1/out/deploy"; mkdir -p "$O"; cd "$O"
D=$(ls /data/altera_pro/*/qsys/bin/ip-deploy | tail -1)
for spec in "ntsc 85.909088 42.954544 21.477272" "pal 85.12548 42.56274 21.28137"; do
  set -- $spec
  "$D" --component-name=altera_iopll --output-name=p_$1 --family="Agilex 5" --part=A5EB013BB23BE4SCS --output-directory="$O" \
    --component-parameter=gui_reference_clock_frequency=50.0 --component-parameter=gui_use_coreclk=true \
    --component-parameter="gui_pll_mode=Integer-N PLL" --component-parameter=gui_operation_mode=direct \
    --component-parameter=gui_number_of_clocks=3 --component-parameter=gui_use_locked=true \
    --component-parameter=gui_en_hvio_reconf=true \
    --component-parameter=gui_output_clock_frequency0=$2 --component-parameter=gui_output_clock_frequency1=$3 \
    --component-parameter=gui_output_clock_frequency2=$4 > deploy_$1.log 2>&1
  echo "$1 deploy $?"
  QG=$(ls /data/altera_pro/*/qsys/bin/qsys-generate | tail -1)
  [ -n "$QG" ] && "$QG" p_$1.ip --synthesis=VERILOG --output-directory="$O/gen_$1" --family="Agilex 5" --part=A5EB013BB23BE4SCS > gen_$1.log 2>&1; echo "$1 gen $?"
done
ls -R "$O" | head -50
