# Runs while the captured GHRD peripheral system is loaded, before top reload.
# Minimal scanout variant: fes_scanout runs directly on periph_clk (100 MHz),
# eliminating fes_ctrl_cdc and fes_mem_cdc.
add_instance fes_pixel_clk altera_clock_bridge 19.2.0
set_instance_parameter_value fes_pixel_clk EXPLICIT_CLOCK_RATE 74250000
add_interface fes_scanout_pixel_clk clock sink
set_interface_property fes_scanout_pixel_clk EXPORT_OF fes_pixel_clk.in_clk
foreach {instance clock edges} {
    fes_scanout_pixel_reset fes_pixel_clk.out_clk deassert
    fes_scanout_system_reset periph_clk.out_clk deassert
} {
    add_instance $instance altera_reset_bridge 19.2.0
    set_instance_parameter_value $instance ACTIVE_LOW_RESET 1
    set_instance_parameter_value $instance SYNCHRONOUS_EDGES $edges
    set_instance_parameter_value $instance O_SYNCHRONOUS_EDGES $edges
    set_instance_parameter_value $instance NUM_RESET_OUTPUTS 1
    set_instance_parameter_value $instance USE_RESET_REQUEST 0
    add_connection $clock $instance.clk
    add_interface $instance reset sink
    set_interface_property $instance EXPORT_OF $instance.in_reset
}
add_instance fes_scanout fes_de25_min_scanout 1.0
set_instance_parameter_value fes_scanout BUILD_ID @SCANOUT_BUILD_ID@
add_connection periph_clk.out_clk fes_scanout.clk_sys
add_connection fes_scanout_system_reset.out_reset fes_scanout.reset
add_connection fes_pixel_clk.out_clk fes_scanout.pixel_clk
add_connection fes_scanout_pixel_reset.out_reset fes_scanout.pixel_reset
add_interface fes_scanout_video conduit end
set_interface_property fes_scanout_video EXPORT_OF fes_scanout.video
add_interface fes_scanout_ready conduit end
set_interface_property fes_scanout_ready EXPORT_OF fes_scanout.ready
add_interface fes_scanout_clock_fault conduit end
set_interface_property fes_scanout_clock_fault EXPORT_OF fes_scanout.clock_fault
add_instance fes_scanout_guard fes_de25_scanout_guard 1.0
add_connection periph_clk.out_clk fes_scanout_guard.clk
add_connection periph_rst_in.out_reset fes_scanout_guard.reset
add_connection pb_cpu_0.m0 fes_scanout_guard.avs
set_connection_parameter_value pb_cpu_0.m0/fes_scanout_guard.avs baseAddress @SCANOUT_BASE@
add_connection fes_scanout_guard.avm fes_scanout.avs
set_connection_parameter_value fes_scanout_guard.avm/fes_scanout.avs baseAddress 0
add_interface fes_scanout_mem avalon start
set_interface_property fes_scanout_mem EXPORT_OF fes_scanout.avm
