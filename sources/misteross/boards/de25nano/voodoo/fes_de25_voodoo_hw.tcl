package require -exact qsys 20.1
set_module_property NAME fes_de25_voodoo
set_module_property VERSION 1.0
set_module_property DISPLAY_NAME "FES DE25 Voodoo Graphics replay"
set_module_property GROUP FES
set_module_property AUTHOR FES
set_module_property INSTANTIATE_IN_SYSTEM_MODULE true
set_module_property EDITABLE false
add_parameter BUILD_ID STD_LOGIC_VECTOR 0x0
set_parameter_property BUILD_ID WIDTH 128
set_parameter_property BUILD_ID HDL_PARAMETER true
set_parameter_property BUILD_ID AFFECTS_GENERATION false
add_fileset QUARTUS_SYNTH QUARTUS_SYNTH
set_fileset_property QUARTUS_SYNTH TOP_LEVEL fes_de25_voodoo
add_fileset_file fes_de25_voodoo.sv SYSTEM_VERILOG PATH fes_de25_voodoo.sv TOP_LEVEL_FILE
foreach file {fes_sdram.v fes_sdram_de25.v fes_de25_computer_transport.v fes_gp_crossing.v
    fes_de25_min_scanout.v fes_display_cdc.v fes_de25_hps_window_capture.v
    fes_de25_hps_window_control.v fes_hps_ddr_guard.v fes_de25_raw_capture_dyn.v} {
    add_fileset_file $file VERILOG PATH $file
}
foreach file {fes_core_mailbox.v fes_de25_min_session_display.v fes_menu_control.v
    fes_x87_pkg.sv fes_x87_fast.sv fes_x87_slow.sv fes_x87_core.sv fes_x87_round.sv
    fes_ia32_pkg.sv fes_ia32_decode.sv fes_ia32_fetch.sv fes_ia32_cache.sv fes_ia32_alu.sv
    fes_ia32_divide.sv fes_ia32_fdiv53.sv fes_ia32_real53.sv
    fes_ia32_float.sv fes_ia32_cd.sv fes_ia32.sv
    fes_ia32_fifo.sv fes_ia32_link.sv fes_ia32_host.sv fes_ia32_ring.sv
    fes_sst1_pkg.sv fes_sst1_fifo.sv fes_sst1_plane.sv fes_sst1_spans.sv fes_sst1_slice.sv fes_sst1_p8.sv fes_sst1_texture.sv
    fes_sst1_raster.sv fes_sst1.sv fes_sst1_de25.sv fes_sst1_sequencer.sv
    fes_sst1_cartridge.sv fes_sst1_dma.sv fes_sst1_stream.sv fes_sst1_scanout.sv fes_sst1_managed.sv fes_sst1_sdram.sv} {
    add_fileset_file $file SYSTEM_VERILOG PATH $file
}
foreach file {fes_de25_computer.vh fes_de25_scanout.vh fes_de25_hps_window.vh} {
    add_fileset_file generated/$file VERILOG_INCLUDE PATH generated/$file
}
foreach file {fes_core.vh fes_computer.vh fes_application.vh fes_display_plane.vh} {
    add_fileset_file $file VERILOG_INCLUDE PATH generated/$file
}
foreach {clock port reset reset_port} {clk_sys clk_sys system_reset reset_n pixel_clk pixel_clk pixel_reset pixel_reset_n
        machine_clk machine_clk machine_reset machine_reset_n} {
    add_interface $clock clock sink
    add_interface_port $clock $port clk Input 1
    add_interface $reset reset sink
    set_interface_property $reset associatedClock $clock
    set_interface_property $reset synchronousEdges DEASSERT
    add_interface_port $reset $reset_port reset_n Input 1
}
add_interface reset reset sink
set_interface_property reset associatedClock clk_sys
set_interface_property reset synchronousEdges DEASSERT
add_interface_port reset scanout_reset_n reset_n Input 1
foreach {name prefix clock reset bits span} {
    computer computer_ clk_sys system_reset 5 32
    feed feed_ clk_sys system_reset 5 32
    window window_ clk_sys system_reset 6 64
    avs scanout_ clk_sys reset 7 128
} {
    add_interface $name avalon end
    set_interface_property $name associatedClock $clock
    set_interface_property $name associatedReset $reset
    set_interface_property $name explicitAddressSpan $span
    foreach {key value} {addressUnits SYMBOLS bitsPerSymbol 8
        maximumPendingReadTransactions 1 maximumPendingWriteTransactions 1 minimumResponseLatency 1
        readLatency 0 readWaitTime 0 writeWaitTime 0 waitrequestAllowance 0 setupTime 0 holdTime 0
        timingUnits Cycles isMemoryDevice false} {
        set_interface_property $name $key $value
    }
    add_interface_port $name ${prefix}address address Input $bits
    foreach {signal direction width} {read Input 1 write Input 1
        byteenable Input 4 writedata Input 32 readdata Output 32 readdatavalid Output 1
        waitrequest Output 1 writeresponsevalid Output 1 response Output 2} {
        add_interface_port $name ${prefix}${signal} $signal $direction $width
    }
}
add_interface avm avalon start
set_interface_property avm associatedClock clk_sys
set_interface_property avm associatedReset reset
foreach {key value} {addressUnits SYMBOLS bitsPerSymbol 8 burstcountUnits WORDS maximumPendingReadTransactions 16
    waitrequestAllowance 0 linewrapBursts false burstOnBurstBoundariesOnly false doStreamReads false doStreamWrites false} {
    set_interface_property avm $key $value
}
foreach {signal direction width} {address Output 32 burstcount Output 7 read Output 1 byteenable Output 16
    waitrequest Input 1 readdata Input 128 readdatavalid Input 1 response Input 2} {
    add_interface_port avm avm_$signal $signal $direction $width
}
# 128-bit HPS DDR command and capture window master in machine_clk.
foreach {name width} {win 128} {
    add_interface $name avalon start
    set_interface_property $name associatedClock machine_clk
    set_interface_property $name associatedReset machine_reset
    foreach {key value} {addressUnits SYMBOLS bitsPerSymbol 8 burstcountUnits WORDS
        maximumPendingReadTransactions 32 maximumPendingWriteTransactions 16 waitrequestAllowance 0 linewrapBursts false
        burstOnBurstBoundariesOnly false doStreamReads false doStreamWrites false} {
        set_interface_property $name $key $value
    }
    foreach {signal direction bits} [list address Output 32 burstcount Output 8 read Output 1 write Output 1 \
            writedata Output $width byteenable Output [expr {$width / 8}] waitrequest Input 1 \
            readdata Input $width readdatavalid Input 1 writeresponsevalid Input 1 response Input 2] {
        add_interface_port $name ${name}_$signal $signal $direction $bits
    }
}
add_interface video conduit end
foreach {port role width} {video_rgb rgb 24 video_de de 1 video_hs hs 1 video_vs vs 1} {
    add_interface_port video $port $role Output $width
}
add_interface ready conduit end
add_interface_port ready video_ready export Input 1
add_interface_port ready stream_ready stream_ready Input 1
add_interface clock_fault conduit end
add_interface_port clock_fault clock_fault export Input 1
add_interface audio conduit end
set_interface_property audio associatedClock machine_clk
add_interface_port audio audio_sample sample Output 16
add_interface_port audio exec_reset reset Output 1
add_interface observations conduit end
foreach {port direction width} {video Output 28 ui_active Output 1 display_faulted Output 1 display_quiesced Output 1} {
    add_interface_port observations $port $port $direction $width
    set_port_property $port TERMINATION true
}

add_interface sdram conduit end
add_interface_port sdram sdram_clk clk Output 1
add_interface_port sdram sdram_cke cke Output 1
add_interface_port sdram sdram_addr addr Output 13
add_interface_port sdram sdram_ba ba Output 2
add_interface_port sdram sdram_cs_n cs_n Output 2
add_interface_port sdram sdram_dqm dqm Output 2
add_interface_port sdram sdram_ras_n ras_n Output 1
add_interface_port sdram sdram_cas_n cas_n Output 1
add_interface_port sdram sdram_we_n we_n Output 1
add_interface_port sdram sdram_dq_i dq_i Input 16
add_interface_port sdram sdram_dq_o dq_o Output 16
add_interface_port sdram sdram_dq_oe dq_oe Output 1

add_interface fpga_ddr conduit end
add_interface_port fpga_ddr fpga_ddr_refclk refclk Input 1
foreach {name dir width} {
    clk Output 1
    calibrated Input 1
    controller_ready Input 1
    port_reset_n Output 1
    awvalid Output 1
    awready Input 1
    awaddr Output 30
    awlen Output 8
    wvalid Output 1
    wready Input 1
    wdata Output 256
    wstrb Output 32
    wlast Output 1
    bvalid Input 1
    bready Output 1
    arvalid Output 1
    arready Input 1
    araddr Output 30
    arlen Output 8
    rvalid Input 1
    rready Output 1
    rdata Input 256
    bresp Input 2
    rresp Input 2
    rlast Input 1
} {
    add_interface_port fpga_ddr fpga_ddr_${name} $name $dir $width
}
