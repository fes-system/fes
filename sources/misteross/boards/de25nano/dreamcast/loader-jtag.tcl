# Export a JTAG-to-Avalon master in the same clock domain as the LPDDR4 adapter.
add_instance loader_jtag altera_jtag_avalon_master 19.1
add_connection fabric100.out_clk loader_jtag.clk
add_connection reset_in.out_reset loader_jtag.clk_reset
add_interface loader avalon start
set_interface_property loader EXPORT_OF loader_jtag.master
