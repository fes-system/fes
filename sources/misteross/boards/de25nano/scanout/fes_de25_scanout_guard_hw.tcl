package require -exact qsys 20.1
set_module_property NAME fes_de25_scanout_guard
set_module_property VERSION 1.0
set_module_property DISPLAY_NAME "FES DE25 bounded system-clock scanout control"
set_module_property GROUP "FES/Diagnostics"
set_module_property AUTHOR "FES"
set_module_property INSTANTIATE_IN_SYSTEM_MODULE true
set_module_property EDITABLE false
add_parameter EDID BOOLEAN false
set_parameter_property EDID HDL_PARAMETER true
set_parameter_property EDID VISIBLE false
add_fileset QUARTUS_SYNTH QUARTUS_SYNTH
set_fileset_property QUARTUS_SYNTH TOP_LEVEL fes_de25_scanout_guard
add_fileset_file fes_de25_scanout_guard.v VERILOG PATH fes_de25_scanout_guard.v TOP_LEVEL_FILE
add_fileset_file generated/fes_de25_scanout.vh VERILOG_INCLUDE PATH generated/fes_de25_scanout.vh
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
set_interface_property avs explicitAddressSpan 256
set_interface_property avs maximumPendingReadTransactions 1
set_interface_property avs maximumPendingWriteTransactions 1
set_interface_property avs minimumResponseLatency 1
set_interface_property avs readLatency 0
set_interface_property avs readWaitTime 0
set_interface_property avs writeWaitTime 0
set_interface_property avs waitrequestAllowance 0
set_interface_property avs setupTime 0
set_interface_property avs holdTime 0
set_interface_property avs timingUnits Cycles
set_interface_property avs isMemoryDevice false
add_interface_port avs address address Input 8
add_interface_port avs read read Input 1
add_interface_port avs write write Input 1
add_interface_port avs byteenable byteenable Input 4
add_interface_port avs writedata writedata Input 32
add_interface_port avs readdata readdata Output 32
add_interface_port avs readdatavalid readdatavalid Output 1
add_interface_port avs waitrequest waitrequest Output 1
add_interface_port avs writeresponsevalid writeresponsevalid Output 1
add_interface_port avs response response Output 2
add_interface avm avalon start
set_interface_property avm associatedClock clk
set_interface_property avm associatedReset reset
set_interface_property avm addressUnits SYMBOLS
set_interface_property avm bitsPerSymbol 8
set_interface_property avm maximumPendingReadTransactions 1
set_interface_property avm maximumPendingWriteTransactions 1
set_interface_property avm waitrequestAllowance 0
add_interface_port avm avm_address address Output 7
add_interface_port avm avm_read read Output 1
add_interface_port avm avm_byteenable byteenable Output 4
add_interface_port avm avm_waitrequest waitrequest Input 1
add_interface_port avm avm_readdata readdata Input 32
add_interface_port avm avm_readdatavalid readdatavalid Input 1
add_interface_port avm avm_response response Input 2

add_interface_port avm avm_write write Output 1
add_interface_port avm avm_writedata writedata Output 32
add_interface_port avm avm_writeresponsevalid writeresponsevalid Input 1

add_interface edid conduit end
add_interface_port edid edid_serial serial Input 1
set_module_property ELABORATION_CALLBACK elaborate
proc elaborate {} {
    if {![get_parameter_value EDID]} {
        set_port_property edid_serial TERMINATION true
        set_port_property edid_serial TERMINATION_VALUE 1
    }
}
