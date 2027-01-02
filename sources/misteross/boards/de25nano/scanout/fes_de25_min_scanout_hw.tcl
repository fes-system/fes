package require -exact qsys 20.1
set_module_property NAME fes_de25_min_scanout
set_module_property VERSION 1.0
set_module_property DISPLAY_NAME "FES DE25 minimal clock-sys scanout"
set_module_property GROUP "FES/Diagnostics"
set_module_property AUTHOR "FES"
set_module_property INSTANTIATE_IN_SYSTEM_MODULE true
set_module_property EDITABLE false

add_parameter BUILD_ID STD_LOGIC_VECTOR 0x0
set_parameter_property BUILD_ID WIDTH 128
set_parameter_property BUILD_ID HDL_PARAMETER true
set_parameter_property BUILD_ID AFFECTS_GENERATION false

add_parameter COMPLETE_FRAME_ACK BOOLEAN false
set_parameter_property COMPLETE_FRAME_ACK HDL_PARAMETER true
set_parameter_property COMPLETE_FRAME_ACK VISIBLE false

add_parameter FIFO_ADDR_BITS INTEGER 12
set_parameter_property FIFO_ADDR_BITS HDL_PARAMETER true
set_parameter_property FIFO_ADDR_BITS VISIBLE false

add_parameter CROP_RESET_SYNC BOOLEAN true
set_parameter_property CROP_RESET_SYNC HDL_PARAMETER true
set_parameter_property CROP_RESET_SYNC VISIBLE false

add_parameter ENABLE_1080P BOOLEAN false
set_parameter_property ENABLE_1080P HDL_PARAMETER true
set_parameter_property ENABLE_1080P VISIBLE false

add_fileset QUARTUS_SYNTH QUARTUS_SYNTH
set_fileset_property QUARTUS_SYNTH TOP_LEVEL fes_de25_min_scanout
add_fileset_file fes_de25_min_scanout.v VERILOG PATH fes_de25_min_scanout.v TOP_LEVEL_FILE
add_fileset_file generated/fes_de25_scanout.vh VERILOG_INCLUDE PATH generated/fes_de25_scanout.vh

add_interface clk_sys clock sink
add_interface_port clk_sys clk_sys clk Input 1
add_interface reset reset sink
set_interface_property reset associatedClock clk_sys
set_interface_property reset synchronousEdges DEASSERT
add_interface_port reset reset_n reset_n Input 1

add_interface pixel_clk clock sink
add_interface_port pixel_clk pixel_clk clk Input 1
add_interface pixel_reset reset sink
set_interface_property pixel_reset associatedClock pixel_clk
set_interface_property pixel_reset synchronousEdges DEASSERT
add_interface_port pixel_reset pixel_reset_n reset_n Input 1

add_interface avs avalon end
set_interface_property avs associatedClock clk_sys
set_interface_property avs associatedReset reset
set_interface_property avs addressUnits SYMBOLS
set_interface_property avs bitsPerSymbol 8
set_interface_property avs explicitAddressSpan 128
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
add_interface_port avs address address Input 7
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
set_interface_property avm associatedClock clk_sys
set_interface_property avm associatedReset reset
set_interface_property avm addressUnits SYMBOLS
set_interface_property avm bitsPerSymbol 8
set_interface_property avm burstcountUnits WORDS
set_interface_property avm maximumPendingReadTransactions 16
set_interface_property avm waitrequestAllowance 0
set_interface_property avm linewrapBursts false
set_interface_property avm burstOnBurstBoundariesOnly false
set_interface_property avm doStreamReads false
set_interface_property avm doStreamWrites false
add_interface_port avm avm_address address Output 32
add_interface_port avm avm_burstcount burstcount Output 7
add_interface_port avm avm_read read Output 1
add_interface_port avm avm_byteenable byteenable Output 16
add_interface_port avm avm_waitrequest waitrequest Input 1
add_interface_port avm avm_readdata readdata Input 128
add_interface_port avm avm_readdatavalid readdatavalid Input 1
add_interface_port avm avm_response response Input 2

add_interface video conduit end
add_interface_port video video_rgb rgb Output 24
add_interface_port video video_de de Output 1
add_interface_port video video_hs hs Output 1
add_interface_port video video_vs vs Output 1

add_interface clock_fault conduit end
add_interface_port clock_fault clock_fault export Input 1

add_interface ready conduit end
add_interface_port ready display_ready export Input 1
add_interface_port ready stream_ready stream_ready Input 1

add_interface video_mode conduit end
add_interface_port video_mode video_mode mode Output 2
set_module_property ELABORATION_CALLBACK elaborate
proc elaborate {} {
    if {![get_parameter_value ENABLE_1080P]} {
        set_port_property video_mode TERMINATION true
    }
}

add_interface session conduit end
foreach {port direction width} {
    crop_960 Input 1 hdmi_vsync_toggle Output 1 hdmi_line16_toggle Output 1
    scanout_running Output 1 scanout_drained Output 1 scanout_pending Output 1
    scanout_sequence Output 32 scanout_underflows Output 32 scanout_errors Output 32
} {
    add_interface_port session $port $port $direction $width
    set_port_property $port TERMINATION true
    if {$direction eq "Input"} {set_port_property $port TERMINATION_VALUE 0}
}
