# The private diagnostic MMIO window only exports a fabric-side conduit.
# The standard managed shell owns all traffic into HPS DDR.
add_instance fes_gdrom_clock altera_clock_bridge 19.2.0
set_instance_parameter_value fes_gdrom_clock EXPLICIT_CLOCK_RATE 100000000
add_instance fes_gdrom_reset altera_reset_bridge 19.2.0
set_instance_parameter_value fes_gdrom_reset ACTIVE_LOW_RESET 1
set_instance_parameter_value fes_gdrom_reset SYNCHRONOUS_EDGES deassert
set_instance_parameter_value fes_gdrom_reset O_SYNCHRONOUS_EDGES deassert
set_instance_parameter_value fes_gdrom_reset NUM_RESET_OUTPUTS 1
set_instance_parameter_value fes_gdrom_reset USE_RESET_REQUEST 0
add_connection fes_gdrom_clock.out_clk fes_gdrom_reset.clk
add_instance fes_gdrom_cdc mm_ccb 19.4.1
foreach {name value} {
    DATA_WIDTH 32 SYMBOL_WIDTH 8 ADDRESS_WIDTH 6 USE_AUTO_ADDRESS_WIDTH 0
    ADDRESS_UNITS SYMBOLS MAX_BURST_SIZE 1 COMMAND_FIFO_DEPTH 4 RESPONSE_FIFO_DEPTH 4
    MASTER_SYNC_DEPTH 2 SLAVE_SYNC_DEPTH 2 ENABLE_RESPONSE 1 SYNC_RESET 0 PIPELINE_ENABLE 0
} {
    set_instance_parameter_value fes_gdrom_cdc $name $value
}
add_connection periph_clk.out_clk fes_gdrom_cdc.s0_clk
add_connection periph_rst_in.out_reset fes_gdrom_cdc.s0_reset
add_connection fes_gdrom_clock.out_clk fes_gdrom_cdc.m0_clk
add_connection fes_gdrom_reset.out_reset fes_gdrom_cdc.m0_reset
add_connection pb_cpu_0.m0 fes_gdrom_cdc.s0
set_connection_parameter_value pb_cpu_0.m0/fes_gdrom_cdc.s0 baseAddress 0x10400
add_instance fes_gdrom_port fes_dreamcast_gdrom_port 1.0
add_connection fes_gdrom_clock.out_clk fes_gdrom_port.clk
add_connection fes_gdrom_reset.out_reset fes_gdrom_port.reset
add_connection fes_gdrom_cdc.m0 fes_gdrom_port.avs
set_connection_parameter_value fes_gdrom_cdc.m0/fes_gdrom_port.avs baseAddress 0
add_interface fes_gdrom_clk clock sink
set_interface_property fes_gdrom_clk EXPORT_OF fes_gdrom_clock.in_clk
add_interface fes_gdrom_reset reset sink
set_interface_property fes_gdrom_reset EXPORT_OF fes_gdrom_reset.in_reset
add_interface fes_gdrom_media conduit end
set_interface_property fes_gdrom_media EXPORT_OF fes_gdrom_port.endpoint
