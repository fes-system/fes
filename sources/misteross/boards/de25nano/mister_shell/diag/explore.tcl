# Diagnostic only (removed before the PR): what Quartus 26.3's STA makes of the
# switched core clocks. Run from the built project with FES_EXP set.
project_open golden_top
if {[string match "ccpp_off*" $::env(FES_EXP)]} {
    set_global_assignment -name TIMING_ANALYZER_DO_CCPP_REMOVAL OFF
}
create_timing_netlist
read_sdc
set exp $::env(FES_EXP)
set out [open "$::env(FES_OUT)/$exp.txt" w]
proc say {s} {global out; puts $out $s; flush $out}
say "exp $exp"
if {$exp eq "list"} {
    foreach_in_collection p [get_pins -compatibility_mode -nowarn "*|emu|pll|switch_0|*"] {say "pin [get_node_info -name $p]"}
    foreach_in_collection c [get_clocks *] {say "clock [get_clock_info -name $c] targets [query_collection -all [get_clock_info -targets $c]]"}
    update_timing_netlist
    report_timing -to [get_ports {DRAM_ADDR[0]}] -setup -npaths 2 -detail full_path -file "$::env(FES_OUT)/out_path.rpt"
    report_timing -from [get_ports {DRAM_ADDR[0]}] -setup -npaths 1 -detail full_path -file "$::env(FES_OUT)/dummy.rpt"
    report_timing -to [get_clocks {*pll_s0*}] -from [get_clocks {*pll_s1*}] -npaths 2 -detail full_path -file "$::env(FES_OUT)/cross.rpt"
    report_clocks -file "$::env(FES_OUT)/clocks.rpt"
    say done
    exit
}
if {$exp eq "fails"} {
    update_timing_netlist
    foreach c [list "*pll_s1*outclk0" "*pll_s0*outclk0" "fes_machine_pll|machine_pll_refclk"] {
        report_timing -to_clock [get_clocks $c] -setup -npaths 6 -detail full_path -file "$::env(FES_OUT)/fails_[string map {* x | _} $c].rpt"
    }
    report_clock_transfers -setup -file "$::env(FES_OUT)/transfers.rpt"
    say done
    exit
}
set data [get_ports {DRAM_DQ[*]}]
if {$exp eq "in_s0" || $exp eq "ccpp_off_in_s0"} {
    set_input_delay -clock DRAM_CLK_s0 -max 8.0 -add_delay $data
} elseif {$exp eq "in_s0_minonly"} {
    set_input_delay -clock DRAM_CLK_s0 -min 2.1 -add_delay $data
} elseif {$exp eq "in_core"} {
    # input delay against the core's own clock rather than the forwarded pin clock
    set_input_delay -clock [get_clocks {*pll_s0*outclk0}] -max 8.0 -add_delay $data
} elseif {$exp eq "in_ref"} {
    set_input_delay -clock [get_clocks {*machine*}] -max 8.0 -add_delay [get_ports {DRAM_DQ[0]}]
}
say "delays set"
update_timing_netlist
say "updated"
report_timing -from $data -setup -npaths 3 -detail full_path -file "$::env(FES_OUT)/$exp.rpt"
say done
if {[string match "ccpp_off*" $exp]} {
    report_timing -to [get_ports {DRAM_ADDR[0]}] -setup -npaths 1 -detail full_path -file "$::env(FES_OUT)/$exp.out.rpt"
    create_timing_summary -setup -file "$::env(FES_OUT)/$exp.setup.rpt"
    create_timing_summary -hold -file "$::env(FES_OUT)/$exp.hold.rpt"
}
