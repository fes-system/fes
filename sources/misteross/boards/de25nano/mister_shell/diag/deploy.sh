#!/bin/bash
# Diagnostic only (removed before the PR): HVIO-reconfigurable IOPLLs' loop settings for given counters.
set -u
O="$1/out/deploy"; mkdir -p "$O"; cd "$O"
D=$(ls /data/altera_pro/*/qsys/bin/ip-deploy | tail -1)
for spec in "a 134 3 26 52 104" "b 143 3 28 56 112" "c 189 5 22 44 88"; do
  set -- $spec
  "$D" --component-name=altera_iopll --output-name=p_$1 --family="Agilex 5" --part=A5EB013BB23BE4SCS --output-directory="$O" \
    --component-parameter=gui_reference_clock_frequency=50.0 --component-parameter=gui_use_coreclk=true \
    --component-parameter="gui_pll_mode=Integer-N PLL" --component-parameter=gui_operation_mode=direct \
    --component-parameter=gui_number_of_clocks=3 --component-parameter=gui_use_locked=true \
    --component-parameter=gui_en_hvio_reconf=true --component-parameter=gui_en_adv_params=true \
    --component-parameter=gui_multiply_factor=$2 --component-parameter=gui_divide_factor_n=$3 \
    --component-parameter=gui_divide_factor_c0=$4 --component-parameter=gui_divide_factor_c1=$5 \
    --component-parameter=gui_divide_factor_c2=$6 > deploy_$1.log 2>&1
  echo "== $1 deploy $?"
  QG=$(ls /data/altera_pro/*/qsys/bin/qsys-generate | tail -1)
  "$QG" p_$1.ip --synthesis=VERILOG --output-directory="$O/gen_$1" --family="Agilex 5" --part=A5EB013BB23BE4SCS > gen_$1.log 2>&1
  echo "gen $?"
  grep -h -E "^ *(multiply_factor|m_cnt_hi_div|m_cnt_lo_div|n_cnt_hi_div|n_cnt_lo_div|pll_cp_current|pll_bwctrl|pll_ripplecap_ctrl|c_cnt_hi_div[0-2]|c_cnt_lo_div[0-2]|c_cnt_odd_div_duty_en[0-2]|gui_pll_bandwidth_preset|output_clock_frequency[0-2]|pll_vco_freq_band[^ ]*) " $(find "$O/gen_$1" -name "*all_ip_params.tcl") | sort -u
done
