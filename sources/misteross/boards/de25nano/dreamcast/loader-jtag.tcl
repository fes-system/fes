# Add a JTAG-to-Avalon master to the memory's system, which ../ip/lpddr4b.tcl has
# made, in the clock domain of the memory's data port. `folder` and `system` are
# lpddr4b.tcl's. The commands of qsys-script print an error and carry on, so the
# steps are read back.
package require -exact qsys 26.3
load_system $folder/$system.qsys
set file $folder/ip/$system/${system}_loader_jtag.ip
add_component loader_jtag $file altera_jtag_avalon_master loader_jtag 19.1
load_component loader_jtag
save_component
foreach {from to} {fabric100.out_clk loader_jtag.clk reset_in.out_reset loader_jtag.clk_reset} {
    add_connection $from $to
    if {[lsearch -exact [get_connections] $from/$to] < 0} { error "no connection $from to $to" }
}
add_interface loader avalon start
set_interface_property loader EXPORT_OF loader_jtag.master
if {[string compare [get_interface_property loader EXPORT_OF] loader_jtag.master] != 0} {
    error "the system does not export the JTAG loader"
}
sync_sysinfo_parameters
save_system
