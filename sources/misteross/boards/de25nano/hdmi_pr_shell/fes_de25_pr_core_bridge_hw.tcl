package require -exact qsys 20.1
set_module_property NAME fes_de25_pr_core_bridge
set_module_property VERSION 1.0
set_module_property DISPLAY_NAME "FES DE25 PR Core DDR+GP Bridge"
set_module_property DESCRIPTION "Freeze-isolated GP mailbox and 256 MiB HPS DDR F2SDRAM window bridge for dynamic PR cores."
set_module_property GROUP "FES/Diagnostics"
set_module_property AUTHOR FES
set_module_property INSTANTIATE_IN_SYSTEM_MODULE true
set_module_property EDITABLE false
add_fileset QUARTUS_SYNTH QUARTUS_SYNTH
set_fileset_property QUARTUS_SYNTH TOP_LEVEL fes_de25_pr_core_bridge
add_fileset_file fes_de25_pr_core_bridge.v VERILOG PATH fes_de25_pr_core_bridge.v TOP_LEVEL_FILE
add_fileset_file fes_menu_audio_fifo.v VERILOG PATH fes_menu_audio_fifo.v
add_fileset_file fes_audio_capture_fifo.v VERILOG PATH fes_audio_capture_fifo.v

add_parameter BUILD_ID STD_LOGIC_VECTOR 0
set_parameter_property BUILD_ID WIDTH 128
set_parameter_property BUILD_ID HDL_PARAMETER true

add_interface clk clock sink
add_interface_port clk clk clk Input 1
add_interface reset reset sink
set_interface_property reset associatedClock clk
set_interface_property reset synchronousEdges DEASSERT
add_interface_port reset reset_n reset_n Input 1

add_interface computer avalon end
set_interface_property computer associatedClock clk
set_interface_property computer associatedReset reset
set_interface_property computer addressUnits SYMBOLS
set_interface_property computer bitsPerSymbol 8
set_interface_property computer explicitAddressSpan 64
set_interface_property computer maximumPendingReadTransactions 1
set_interface_property computer maximumPendingWriteTransactions 1
set_interface_property computer minimumResponseLatency 1
set_interface_property computer readLatency 0
set_interface_property computer readWaitTime 0
set_interface_property computer writeWaitTime 0
set_interface_property computer waitrequestAllowance 0
set_interface_property computer setupTime 0
set_interface_property computer holdTime 0
set_interface_property computer timingUnits Cycles
set_interface_property computer isMemoryDevice false
set_interface_property computer isNonVolatileStorage false
add_interface_port computer computer_address address Input 6
add_interface_port computer computer_read read Input 1
add_interface_port computer computer_write write Input 1
add_interface_port computer computer_byteenable byteenable Input 4
add_interface_port computer computer_writedata writedata Input 32
add_interface_port computer computer_readdata readdata Output 32
add_interface_port computer computer_readdatavalid readdatavalid Output 1
add_interface_port computer computer_writeresponsevalid writeresponsevalid Output 1
add_interface_port computer computer_response response Output 2
add_interface_port computer computer_waitrequest waitrequest Output 1

add_interface win_ctrl avalon end
set_interface_property win_ctrl associatedClock clk
set_interface_property win_ctrl associatedReset reset
set_interface_property win_ctrl addressUnits SYMBOLS
set_interface_property win_ctrl bitsPerSymbol 8
set_interface_property win_ctrl explicitAddressSpan 64
set_interface_property win_ctrl maximumPendingReadTransactions 1
set_interface_property win_ctrl maximumPendingWriteTransactions 1
set_interface_property win_ctrl minimumResponseLatency 1
set_interface_property win_ctrl readLatency 0
set_interface_property win_ctrl readWaitTime 0
set_interface_property win_ctrl writeWaitTime 0
set_interface_property win_ctrl waitrequestAllowance 0
set_interface_property win_ctrl setupTime 0
set_interface_property win_ctrl holdTime 0
set_interface_property win_ctrl timingUnits Cycles
set_interface_property win_ctrl isMemoryDevice false
set_interface_property win_ctrl isNonVolatileStorage false
add_interface_port win_ctrl win_ctrl_address address Input 6
add_interface_port win_ctrl win_ctrl_read read Input 1
add_interface_port win_ctrl win_ctrl_write write Input 1
add_interface_port win_ctrl win_ctrl_byteenable byteenable Input 4
add_interface_port win_ctrl win_ctrl_writedata writedata Input 32
add_interface_port win_ctrl win_ctrl_readdata readdata Output 32
add_interface_port win_ctrl win_ctrl_readdatavalid readdatavalid Output 1
add_interface_port win_ctrl win_ctrl_writeresponsevalid writeresponsevalid Output 1
add_interface_port win_ctrl win_ctrl_response response Output 2
add_interface_port win_ctrl win_ctrl_waitrequest waitrequest Output 1

add_interface win avalon start
set_interface_property win associatedClock clk
set_interface_property win associatedReset reset
foreach {key value} {addressUnits SYMBOLS bitsPerSymbol 8 burstcountUnits WORDS
    maximumPendingReadTransactions 32 maximumPendingWriteTransactions 16 waitrequestAllowance 0
    linewrapBursts false burstOnBurstBoundariesOnly false doStreamReads false doStreamWrites false} {
    set_interface_property win $key $value
}
add_interface_port win win_address address Output 32
add_interface_port win win_burstcount burstcount Output 8
add_interface_port win win_read read Output 1
add_interface_port win win_write write Output 1
add_interface_port win win_writedata writedata Output 128
add_interface_port win win_byteenable byteenable Output 16
add_interface_port win win_waitrequest waitrequest Input 1
add_interface_port win win_readdata readdata Input 128
add_interface_port win win_readdatavalid readdatavalid Input 1
add_interface_port win win_writeresponsevalid writeresponsevalid Input 1
add_interface_port win win_response response Input 2

add_interface pr_freeze conduit end
set_interface_property pr_freeze associatedClock clk
set_interface_property pr_freeze associatedReset reset
add_interface_port pr_freeze pr_frozen frozen Input 1

add_interface slot conduit end
set_interface_property slot associatedClock clk
set_interface_property slot associatedReset reset
foreach {port direction width} {slot_gpo Output 32 slot_gpi Input 32 slot_win_address Input 28 slot_win_burstcount Input 8 slot_win_read Input 1 slot_win_write Input 1 slot_win_writedata Input 128 slot_win_byteenable Input 16 slot_win_waitrequest Output 1 slot_win_readdata Output 128 slot_win_readdatavalid Output 1 slot_win_writeresponsevalid Output 1 slot_grant_valid Output 1} {
    add_interface_port slot $port $port $direction $width
}

add_interface menu_audio conduit end
set_interface_property menu_audio associatedClock clk
set_interface_property menu_audio associatedReset reset
foreach {port direction width} {menu_audio_pop Input 1 menu_audio_left Output 16 menu_audio_right Output 16 menu_audio_active Output 1} {
    add_interface_port menu_audio $port $port $direction $width
}

add_interface audio_capture conduit end
set_interface_property audio_capture associatedClock clk
set_interface_property audio_capture associatedReset reset
foreach {port direction width} {audio_cap_left Input 16 audio_cap_right Input 16} {
    add_interface_port audio_capture $port $port $direction $width
}
