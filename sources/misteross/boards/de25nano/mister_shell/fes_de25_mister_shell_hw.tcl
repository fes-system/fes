package require -exact qsys 20.1
# fes.mister-shell 1.3: one MiSTer core's emu behind the managed board. The
# shell's build.py writes the port's files where the marker is: the HDL its
# files.qip lists, its other HDL as includes, its memory images, and the
# shell's own sys/ and build_id.v in place of upstream's.
set_module_property NAME fes_de25_mister_shell
set_module_property VERSION 1.0
set_module_property DISPLAY_NAME "FES DE25 MiSTer shell"
set_module_property GROUP FES
set_module_property AUTHOR FES
set_module_property INSTANTIATE_IN_SYSTEM_MODULE true
set_module_property EDITABLE false
add_parameter BUILD_ID STD_LOGIC_VECTOR 0x0
set_parameter_property BUILD_ID WIDTH 128
set_parameter_property BUILD_ID HDL_PARAMETER true
set_parameter_property BUILD_ID AFFECTS_GENERATION false
# SDRAM_CHIPS (1.7): the board SDRAM chips the core addresses. build.py
# writes the port's value from its reviewed SDRAM table (chips, default 1).
add_parameter SDRAM_CHIPS INTEGER 1
set_parameter_property SDRAM_CHIPS ALLOWED_RANGES {1 2}
set_parameter_property SDRAM_CHIPS HDL_PARAMETER true
set_parameter_property SDRAM_CHIPS AFFECTS_GENERATION false
add_fileset QUARTUS_SYNTH QUARTUS_SYNTH
set_fileset_property QUARTUS_SYNTH TOP_LEVEL fes_de25_mister_shell
add_fileset_file fes_de25_mister_shell.v VERILOG PATH fes_de25_mister_shell.v TOP_LEVEL_FILE
foreach file {fes_mister_transport.v fes_mister_uart_rx.v fes_mister_audio_lowpass.v fes_mister_dc_blocker.v fes_mister_gp_crossing.v fes_mister_hps_link.v fes_mister_file_burst.v fes_mister_capture.v
    fes_mister_aspect.v fes_mister_ddram.v fes_mister_ddram_stats.v fes_mister_window.v
    fes_de25_hps_window_capture.v fes_de25_hps_window_control.v fes_hps_ddr_guard.v fes_de25_raw_capture_dyn.v
    fes_audio_capture_fifo.v fes_de25_min_scanout.v fes_display_cdc.v} {
    add_fileset_file $file VERILOG PATH $file
}
# The portable display sources use SystemVerilog sized casts and typed
# parameters under a .v name too.
foreach file {fes_de25_min_session_display.v fes_menu_control.v} {
    add_fileset_file $file SYSTEM_VERILOG PATH $file
}
foreach file {fes_mister_shell.vh fes_de25_scanout.vh fes_de25_hps_window.vh} {
    add_fileset_file generated/$file VERILOG_INCLUDE PATH generated/$file
}
# Portable shared RTL includes these by basename, as the DE10 build's include
# path does. Qsys must emit them beside that RTL, rather than in generated/.
foreach file {fes_application.vh fes_display_plane.vh} {
    add_fileset_file $file VERILOG_INCLUDE PATH generated/$file
}
# fes.mister-shell port files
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
    computer computer_ clk_sys system_reset 6 64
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
# The 128-bit HPS DDR window master in machine_clk: capture writes and, from
# 1.4, the core's DDRAM reads and writes.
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
add_interface_port audio audio_left left Output 16
add_interface_port audio audio_right right Output 16
add_interface_port audio exec_reset reset Output 1
# The core's SDRAM_* on the board's SDRAM pins. The core drives DQ and its
# output enable itself, so DQ is one inout to the pins; the masks are
# DRAM_LDQM and DRAM_UDQM. With one chip cs_n[1] holds the second chip
# deselected; with two (1.7) the core's nCS picks a chip, as on MiSTer's
# 128 MB module: cs_n[0] = nCS, cs_n[1] = ~nCS.
add_interface sdram conduit end
foreach {port role direction width} {dram_clk clk Output 1 dram_cke cke Output 1 dram_addr addr Output 13
    dram_ba ba Output 2 dram_cs_n cs_n Output 2 dram_dqm dqm Output 2 dram_ras_n ras_n Output 1
    dram_cas_n cas_n Output 1 dram_we_n we_n Output 1 dram_dq dq Bidir 16} {
    add_interface_port sdram $port $role $direction $width
}
# Read-only diagnostic observations. These never become a second production
# control or memory interface.
add_interface observations conduit end
foreach {port direction width} {video Output 28 ui_active Output 1 display_faulted Output 1 display_quiesced Output 1} {
    add_interface_port observations $port $port $direction $width
    set_port_property $port TERMINATION true
}
