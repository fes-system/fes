# TimeQuest pass over a retained RAM tester Quartus fit: the SDRAM pin
# window with the chip's datasheet numbers and declared board flights.
# Driven by scripts/ramtest_board_timing.py; does not refit.
#   quartus_sta -t ramtest_board_timing.tcl OUT READ_MC TAC TOH TIS TIH CMIN CMAX DMIN DMAX RMIN RMAX
package require ::quartus::project
package require ::quartus::sta
if {[llength $quartus(args)] != 12} { error "expected 12 arguments, got [llength $quartus(args)]" }
lassign $quartus(args) out read_mc tac toh tis tih cmin cmax dmin dmax rmin rmax
foreach value [lrange $quartus(args) 2 end] {
    if {![string is double -strict $value]} { error "not a number: $value" }
}
if {![string is integer -strict $read_mc] || $read_mc < 1} { error "read multicycle must be a positive integer" }

project_open top
create_timing_netlist
read_sdc

proc one {collection what} {
    if {[get_collection_size $collection] != 1} { error "expected one $what, got [get_collection_size $collection]" }
    return $collection
}
proc some {collection what count} {
    if {[get_collection_size $collection] != $count} { error "expected $count $what, got [get_collection_size $collection]" }
    return $collection
}

set memory [one [get_clocks {ram_clock|*general[0].gpll~PLL_OUTPUT_COUNTER|divclk}] "memory clock"]
set source [get_clock_info -targets $memory]
# altddio_out drives 0 while the clock is high and 1 while it is low, so the
# chip's rising edge follows the memory clock's falling edge. The fitted path
# to the pad becomes this clock's latency.
create_generated_clock -name sdram_clk -source $source -master_clock $memory -divide_by 1 -invert \
    [one [get_ports SDRAM_CLK] "SDRAM_CLK port"]

set dq [some [get_ports {SDRAM_DQ[*]}] "DQ ports" 16]
set command [some [get_ports {SDRAM_A[*] SDRAM_BA[*] SDRAM_CKE SDRAM_nRAS SDRAM_nCAS SDRAM_nWE SDRAM_DQML SDRAM_DQMH}] \
    "command/address ports" 21]
set ncs [one [get_ports SDRAM_nCS] "nCS port"]
set capture [some [get_registers {*|dq_capture[*]}] "DQ capture registers" 16]
set dq_data [some [get_registers {*|dq_out_p[*]}] "DQ data registers" 16]
set dq_oe [get_registers {*|dq_oe_p*}]
if {[get_collection_size $dq_oe] < 1} { error "no DQ output-enable register" }

set_input_delay -clock sdram_clk -max [expr {$tac + $cmax + $rmax}] $dq
set_input_delay -clock sdram_clk -min [expr {$toh + $cmin + $rmin}] $dq
foreach ports [list $command $ncs $dq] {
    set_output_delay -clock sdram_clk -max [expr {$tis + $dmax - $cmin}] $ports
    set_output_delay -clock sdram_clk -min [expr {$dmin - $cmax - $tih}] $ports
}
# The read word is taken READ_MC capture edges after the chip edge that
# launches it; hold stays one edge before that.
set_multicycle_path -setup -end -from $dq -to $capture $read_mc
derive_clock_uncertainty
update_timing_netlist

file mkdir $out
set fh [open [file join $out groups.tsv] w]
puts $fh "corner\tgroup\tkind\tpaths\tslack_ns\tfrom\tto\trelationship_ns"
proc emit {fh corner group kind paths} {
    set count [get_collection_size $paths]
    if {$count == 0} { puts $fh "$corner\t$group\t$kind\t0\t\t\t\t"; return }
    set worst ""
    foreach_in_collection p $paths {
        if {$worst eq "" || [get_path_info $p -slack] < [get_path_info $worst -slack]} { set worst $p }
    }
    puts $fh [join [list $corner $group $kind $count [get_path_info $worst -slack] \
        [get_node_info -name [get_path_info $worst -from]] [get_node_info -name [get_path_info $worst -to]] \
        [get_path_info $worst -clock_relationship]] \t]
}
foreach corner [get_available_operating_conditions] {
    set_operating_conditions $corner
    update_timing_netlist
    foreach kind {setup hold} {
        emit $fh $corner read $kind [get_timing_paths -$kind -from $dq -to $capture -npaths 1000 -nworst 1 -pairs_only]
        emit $fh $corner write_data $kind [get_timing_paths -$kind -from $dq_data -to $dq -npaths 1000 -nworst 1 -pairs_only]
        emit $fh $corner write_oe $kind [get_timing_paths -$kind -from $dq_oe -to $dq -npaths 1000 -nworst 1 -pairs_only]
        emit $fh $corner command $kind [get_timing_paths -$kind -to $command -npaths 1000 -nworst 1 -pairs_only]
        emit $fh $corner ncs $kind [get_timing_paths -$kind -to $ncs -npaths 1000 -nworst 1 -pairs_only]
    }
    report_ucp -file [file join $out "ucp-[string map {{ } _} $corner].rpt"]
}
close $fh
report_sdc -file [file join $out constraints.rpt]
report_clocks -file [file join $out clocks.rpt]
project_close
