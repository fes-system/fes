# The I/O PLL generates related 200 MHz CPU and 100 MHz Holly/bus clocks.
# The EMIF generates its own PHY clocks from the board reference.
create_clock -name board_ref50 -period 20.000 [get_ports CLOCK0_50]
derive_clock_uncertainty

# Reset synchronizers assert asynchronously and release on their own clocks.
foreach dc_reset_chain {fabric_reset calibration_reset} {
    set dc_reset_pins [get_pins -compatibility_mode -nocase -nowarn "${dc_reset_chain}|sync_regs*|clrn"]
    if {[get_collection_size $dc_reset_pins] == 0} {
        set dc_reset_pins [get_pins -compatibility_mode -nocase -nowarn "${dc_reset_chain}|sync_regs*|aclr"]
    }
    if {[get_collection_size $dc_reset_pins] != 2} {
        error "Expected two asynchronous reset pins in $dc_reset_chain"
    }
    set_false_path -to $dc_reset_pins
}
