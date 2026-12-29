#!/bin/bash
# Compile-only fit of the fast 680x0 alone, its pins virtual: fit.sh OUTPUT PERIOD_NS SEED [name=value parameters]. Runs under a Quartus lease; QUARTUS_ROOTDIR is set.
set -eu
here=$(cd "$(dirname "$0")" && pwd); out=$1 period=$2 seed=$3; shift 3
q=$QUARTUS_ROOTDIR/bin; [ -x "$q/quartus_syn" ] || q=$QUARTUS_ROOTDIR/quartus/bin
mkdir -p "$out"; cp "$here"/../../rtl/fast68k/*.sv "$out"; cd "$out"
cat > fit.sdc <<S
create_clock -name clk -period $period [get_ports clk]
derive_clock_uncertainty
set_false_path -from [remove_from_collection [all_inputs] [get_ports clk]]
set_false_path -to [all_outputs]
S
echo 'PROJECT_REVISION = "fit"' > fit.qpf
{ cat <<S
set_global_assignment -name FAMILY "Agilex 5"
set_global_assignment -name DEVICE A5EB013BB23BE4SCS
set_global_assignment -name TOP_LEVEL_ENTITY fast68k
set_global_assignment -name PROJECT_OUTPUT_DIRECTORY output_files
set_global_assignment -name NUM_PARALLEL_PROCESSORS 8
set_global_assignment -name SEED $seed
set_global_assignment -name SDC_FILE fit.sdc
set_global_assignment -name OPTIMIZATION_MODE "HIGH PERFORMANCE EFFORT"
set_instance_assignment -name IO_STANDARD "1.1-V" -to clk
S
for f in fast68k_pkg fast68k_ram fast68k_front fast68k_decode fast68k_alu fast68k_slow fast68k_mem fast68k_seq fast68k; do echo "set_global_assignment -name SYSTEMVERILOG_FILE $f.sv"; done
for p in "$@"; do echo "set_parameter -name ${p%=*} ${p#*=}"; done
for p in rst i_req 'i_addr[*]' i_ack i_valid 'i_data[*]' d_req d_we 'd_addr[*]' 'd_wdata[*]' d_ack d_valid 'd_data[*]' u_req u_we 'u_addr[*]' 'u_size[*]' 'u_wdata[*]' u_ack u_err 'u_rdata[*]' i_nc 'look[*]' look_nc 'ipl[*]' reset_out halted retired 'events[*]'; do
  echo "set_instance_assignment -name VIRTUAL_PIN ON -to {$p}"; done; } > fit.qsf
cat > paths.tcl <<'S'
project_open fit
create_timing_netlist
read_sdc
update_timing_netlist
set low 1000; set lowname ""
foreach_in_collection c [get_available_operating_conditions] {
    set_operating_conditions $c
    update_timing_netlist
    set name [get_operating_conditions_info -display_name $c]
    foreach r [get_clock_fmax_info] {puts "FMAX $name: $r"}
    foreach_in_collection p [get_timing_paths -setup -npaths 1] {
        set slack [get_path_info -slack $p]; puts "SETUP $slack"
        if {$slack < $low} {set low $slack; set lowname $name}
    }
    foreach_in_collection p [get_timing_paths -hold -npaths 1] {puts "HOLD [get_path_info -slack $p]"}
}
foreach_in_collection c [get_available_operating_conditions] {
    if {[get_operating_conditions_info -display_name $c] eq $lowname} {
        set_operating_conditions $c
        update_timing_netlist
        foreach_in_collection p [get_timing_paths -setup -npaths 1500 -nworst 1] {
            puts "PATH [format %.3f [get_path_info -slack $p]] [get_node_info -name [get_path_info -from $p]] -> [get_node_info -name [get_path_info -to $p]] levels [get_path_info -num_logic_levels $p]"
        }
    }
}
S
for step in "quartus_syn fit" "quartus_fit fit" "quartus_sta fit" "quartus_sta -t paths.tcl"; do
  echo "== $step $(date +%T)"; "$q"/$step > "log.${step// /_}" 2>&1 || { grep -E "Error" "log.${step// /_}" | head -30; exit 1; }
done
grep -E "^(FMAX|SETUP|HOLD)" "log.quartus_sta_-t_paths.tcl" || tail -20 "log.quartus_sta_-t_paths.tcl"
grep -hE "ALMs needed|Total dedicated logic registers|M20K blocks|DSP Blocks Needed|MLAB" output_files/fit.fit.rpt | sort -u | head -60
# The worst path between each pair of registers, bit numbers left out.
grep ^PATH "log.quartus_sta_-t_paths.tcl" | sed -E 's/\[[0-9]+\]//g; s/_BLOCK_INPUT[A-Za-z0-9_]*//g; s/~[A-Za-z0-9_]+//g; s/ram_block([0-9])a[0-9]+/ram_block\1a/g' | awk '{k=$3" "$5; if(!(k in s)||$2<s[k]){s[k]=$2;l[k]=$7} n[k]++} END{for(k in s) print "GROUP",s[k],k,"levels",l[k],"count",n[k]}' | sort -k2 -n | head -45
grep -A6 "(25637)" log.quartus_syn_fit | cut -c1-200                 # memories that were left out, and which
grep -hE "\((16788|10230|13469|12161|332060)\)" log.quartus_syn_fit | cut -c1-200 | sort | uniq -c | head -30
