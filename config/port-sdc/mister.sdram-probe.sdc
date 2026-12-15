# mister.sdram-probe read capture (min-scanout fes.mister-shell fixture,
# sim/sdram_probe). The shell forwards SDRAM_CLK inverted and times a CAS-2
# read to DRAM_CLK with the IS42/45VM16320G window, tAC <= 8 ns and
# tOH >= 2.1 ns (mister-shell-clocks.sdc). Without a reviewed port
# constraint that read is timed to the next edge and fails.
#
# This probe's clk is fes_mister_core_pll_outclk0 at 50 MHz. The next
# rising edge is 10 ns after the DRAM_CLK edge that launches the word, and
# the probe samples SDRAM_DQ on that edge, straight into the compare that
# writes probe|status (rtl/probe.sv). The DE25's clock-out plus that 8 ns
# access time put the word's window past that edge: the same reason
# claude/mister-probe-retune gives for not treating a CAS-2 sample as a
# synchronous input of the default next edge. The reported failure is that
# path, DRAM_DQ into emu|probe|status in fes_mister_core_pll_outclk0
# (setup about -8.1 ns, TNS about -16.2, two bits). Hold on it was clean,
# and every other domain closed.
#
# claude/mister-probe-retune (77e8ed59) and claude/mister-probe-retune-k1
# (fe4500e9) have the same port SDC. It false-paths a different probe's
# CLK_50M synchronisers (passed_sync, retuned_sync, gate_sync, locked_50,
# and the picture-clock copies). Those registers are not in this netlist,
# so cutting them would abort STA. The capture register here is
# probe|status (two bits). failed_index is the write-only index of the
# same compare and is cut only when synthesis keeps all eight bits.
#
# From the DRAM_DQ ports only. Command, address, mask and write data stay
# on the shell's DRAM_CLK output delays. Other paths into status stay
# timed. The kit test checks that the sample sees the word.

set dq [get_ports {DRAM_DQ[*]}]
if {[get_collection_size $dq] != 16} {error "mister.sdram-probe DRAM_DQ pins changed"}

# Names stay in braces: a double-quoted [*] is a Tcl command substitution.
foreach {name count} {
    probe|status[*] 2
} {
    set capture [get_registers -nowarn "${base}|emu|${name}"]
    if {[get_collection_size $capture] != $count} {error "mister.sdram-probe read-capture register $name changed"}
    set_false_path -from $dq -to $capture
}
set failed_name {probe|failed_index[*]}
set failed [get_registers -nowarn "${base}|emu|${failed_name}"]
set failed_n [get_collection_size $failed]
if {$failed_n != 0 && $failed_n != 8} {error "mister.sdram-probe read-capture register probe|failed_index changed"}
if {$failed_n == 8} {
    set_false_path -from $dq -to $failed
}
