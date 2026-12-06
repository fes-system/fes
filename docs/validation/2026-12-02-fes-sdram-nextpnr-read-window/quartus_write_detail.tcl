# Diagnostic (#341): the Quartus window of scripts/ramtest_board_timing.tcl at
# the declared flights (C, D, R 0.1..0.7 ns), then the worst write-data and
# command setup paths at slow -40C, and hold at slow 100C, in full.
# Run with quartus_sta -t in the check build's project directory: OUT is the
# report directory.
package require ::quartus::project
package require ::quartus::sta
lassign $quartus(args) out
set tac 6.0; set toh 2.5; set tis 1.5; set tih 0.8
set cmin 0.1; set cmax 0.7; set dmin 0.1; set dmax 0.7
project_open top
create_timing_netlist
read_sdc
set memory [get_clocks {ram_clock|*general[0].gpll~PLL_OUTPUT_COUNTER|divclk}]
set source [get_clock_info -targets $memory]
create_generated_clock -name sdram_clk -source $source -master_clock $memory -divide_by 1 -invert [get_ports SDRAM_CLK]
set dq [get_ports {SDRAM_DQ[*]}]
set command [get_ports {SDRAM_A[*] SDRAM_BA[*] SDRAM_CKE SDRAM_nRAS SDRAM_nCAS SDRAM_nWE SDRAM_DQML SDRAM_DQMH}]
foreach ports [list $command $dq] {
    set_output_delay -clock sdram_clk -max [expr {$tis + $dmax - $cmin}] $ports
    set_output_delay -clock sdram_clk -min [expr {$dmin - $cmax - $tih}] $ports
}
derive_clock_uncertainty
update_timing_netlist
file mkdir $out
foreach {corner kind} {7_slow_1100mv_-40c setup 7_slow_1100mv_100c setup 7_slow_1100mv_100c hold MIN_fast_1100mv_-40c hold} {
    set_operating_conditions $corner
    update_timing_netlist
    foreach {name ports} [list write $dq command $command] {
        report_timing -$kind -to $ports -npaths 1 -detail full_path -file [file join $out "$name-$kind-$corner.rpt"]
    }
}
report_clock_transfers -file [file join $out clock-transfers.rpt]
project_close
