package require -exact qsys 20.1
set_module_property NAME fes_dreamcast_gdrom_port
set_module_property VERSION 1.0
set_module_property DISPLAY_NAME "FES Dreamcast diagnostic host registers"
set_module_property GROUP "FES/Diagnostics"
set_module_property INSTANTIATE_IN_SYSTEM_MODULE true
set_module_property EDITABLE false
add_fileset QUARTUS_SYNTH QUARTUS_SYNTH
set_fileset_property QUARTUS_SYNTH TOP_LEVEL fes_dreamcast_gdrom_port
add_fileset_file fes_dreamcast_gdrom_port.v VERILOG PATH fes_dreamcast_gdrom_port.v TOP_LEVEL_FILE
add_interface clk clock sink
add_interface_port clk clk clk Input 1
add_interface reset reset sink
set_interface_property reset associatedClock clk
set_interface_property reset synchronousEdges DEASSERT
add_interface_port reset reset_n reset_n Input 1
add_interface avs avalon end
set_interface_property avs associatedClock clk
set_interface_property avs associatedReset reset
set_interface_property avs addressUnits SYMBOLS
set_interface_property avs bitsPerSymbol 8
set_interface_property avs explicitAddressSpan 64
set_interface_property avs maximumPendingReadTransactions 1
set_interface_property avs maximumPendingWriteTransactions 1
set_interface_property avs minimumResponseLatency 1
set_interface_property avs readLatency 0
set_interface_property avs readWaitTime 0
set_interface_property avs writeWaitTime 0
set_interface_property avs waitrequestAllowance 0
set_interface_property avs isMemoryDevice false
add_interface endpoint conduit end
set_interface_property endpoint associatedClock clk
set_interface_property endpoint associatedReset reset
foreach {role direction width} {
    address Input 6 read Input 1 write Input 1 byteenable Input 4 writedata Input 32
    readdata Output 32 readdatavalid Output 1 writeresponsevalid Output 1
} {
    add_interface_port avs $role $role $direction $width
    set reverse [expr {$direction eq "Input" ? "Output" : "Input"}]
    add_interface_port endpoint host_$role $role $reverse $width
}
add_interface_port avs response response Output 2
add_interface_port avs waitrequest waitrequest Output 1
# The clock bridge issues single-beat accesses and carries Avalon debugaccess.
add_interface_port avs burstcount burstcount Input 1
add_interface_port avs debugaccess debugaccess Input 1
