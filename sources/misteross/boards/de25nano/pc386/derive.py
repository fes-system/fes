"""DE25 derivations of the unchanged DE10 pc386 machine sources.

The DE10 machine carries its own session-display plane (fes_display_plane
behind pc386_plane_bridge), which reads the launcher slots from window offset
0 on DDR port 2. A DE25 machine shows its picture through the board's
fes_de25_session_display instead, which owns the scanout's own grant. So the
plane comes out of pc386_machine: video is the presenter's 720p word, the
plane's port-2 requester is idle, and pc386_system carries the mailbox's
display opcodes out to the board in place of into the machine.

The DE25 package enables both the demand-paged ATA disk and the DE10 AT floppy
drives (A: 3.5" 1.44M and B: 5.25" 1.2M, unit-1 and unit-2 storage endpoints),
booting A: then C:.

For the 486DX model, retarget_system_cpu then points pc386_system's CPU at the
DE25's i486DX, fes_i486dx_cpu (i486dx/derive.py); the 486SX keeps fes_i386_cpu.
CPU-HDMI owns DE25 display scanout, so retarget_machine and retarget_system
unconditionally drop the fabric presenter and status snapshot.

Each derivation fails if its anchor moves. A removed block is pinned by its
SHA-256, so a change inside it fails too.
"""
import hashlib

PLANE_START = b"    wire plane_hold, plane_ddr_reset"
PLANE_END = b"    pc386_port2 port2 (\n"
PLANE_SHA256 = "82cf4a29b9c26d4a57803219896a57407a4cf41394451ecbbc602f67787c982a"
PLANE_AFTER = (b"    // DE25: the board's fes_de25_session_display blends the launcher over\n"
               b"    // this word, so the machine's video is the presenter's, and the plane's\n"
               b"    // port-2 requester is idle.\n"
               b"    assign video = presenter_video;\n"
               b"    assign plane_underflows = 32'd0;\n"
               b"    assign {display_response_valid, display_response_error, display_response_data} = 18'd0;\n"
               b"    assign display_quiesced = 1'b1;\n"
               b"    wire [28:0] bridge_address = 29'd0;\n"
               b"    wire [7:0] bridge_burstcount = 8'd0;\n"
               b"    wire bridge_read = 1'b0;\n"
               b"    wire bridge_waitrequest, bridge_readdatavalid;\n"
               b"\n")
MACHINE = (
    (PLANE_START, PLANE_END, PLANE_SHA256, PLANE_AFTER),
)
MACHINE_PAGED = (
    (b"    input wire [5:0] disk_spt,\n",
     b"    input wire [5:0] disk_spt,\n    input wire [1:0] disk_translation,\n", 1),
    (b"    output wire [23:0] disk_address,\n",
     b"    output wire [33:0] disk_address,\n", 1),
    (b"    input wire disk_ready, disk_rvalid,\n",
     b"    input wire disk_ready, disk_rvalid, disk_error,\n", 1),
    (b"        .disk_heads(disk_heads), .disk_spt(disk_spt),\n",
     b"        .disk_heads(disk_heads), .disk_spt(disk_spt), .disk_translation(disk_translation),\n", 1),
    (b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata),\n",
     b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_error(disk_error), .disk_rdata(disk_rdata),\n", 1),
)

SYSTEM_WIRES_BEFORE = (b"    wire display_request, display_response_valid, display_response_error, display_quiesced;\n"
                       b"    wire [6:0] display_opcode;\n"
                       b"    wire [7:0] display_index;\n"
                       b"    wire [15:0] display_argument, display_response_data;\n")
SYSTEM_PORTS_BEFORE = (b"    // The plane's output, in pixel_clk\n"
                       b"    output wire [27:0] video,\n")
SYSTEM_PORTS_AFTER = (b"    // The presenter's 720p word, in pixel_clk; the board blends the launcher\n"
                      b"    // over it (fes_de25_session_display)\n"
                      b"    output wire [27:0] video,\n"
                      b"    // The mailbox's session-display opcodes, to the board's display\n"
                      b"    output wire display_request,\n"
                      b"    output wire [6:0] display_opcode,\n"
                      b"    output wire [7:0] display_index,\n"
                      b"    output wire [15:0] display_argument,\n"
                      b"    input wire display_response_valid, display_response_error,\n"
                      b"    input wire [15:0] display_response_data,\n"
                      b"    input wire display_quiesced,\n"
                      b"    input wire suppress_presenter,\n"
                      b"    input wire compact_index8,\n"
                      b"    input wire beacon_valid,\n"
                      b"    input wire [31:0] beacon_word,\n")
SYSTEM_MACHINE_BEFORE = (b"        .display_request(display_request), .display_opcode(display_opcode), .display_index(display_index),\n"
                         b"        .display_argument(display_argument), .display_response_valid(display_response_valid),\n"
                         b"        .display_response_error(display_response_error), .display_response_data(display_response_data),\n"
                         b"        .display_quiesced(display_quiesced), .video(video),\n")
SYSTEM_MACHINE_AFTER = (b"        .display_request(1'b0), .display_opcode(7'd0), .display_index(8'd0),\n"
                        b"        /* verilator lint_off PINCONNECTEMPTY */\n"
                        b"        .display_argument(16'd0), .display_response_valid(),\n"
                        b"        .display_response_error(), .display_response_data(),\n"
                        b"        .display_quiesced(),\n"
                        b"        /* verilator lint_on PINCONNECTEMPTY */\n"
                        b"        .suppress_presenter(suppress_presenter),\n"
                        b"        .compact_index8(compact_index8),\n"
                        b"        .beacon_valid(beacon_valid), .beacon_word(beacon_word),\n"
                        b"        .video(video),\n")
# With no plane or presenter its underflow/shown counts are zero, so the
# counter snapshot is omitted cleanly.
SYSTEM_SNAPSHOT_BEFORE = (b"    pc386_snapshot #(.W(96)) pixel_counts (\n"
                          b"        .source_clk(pixel_clk), .value({frames_shown, plane_underflows, present_underflows}),\n"
                          b"        .clk(clk), .snapshot({frames_shown_sys, plane_underflows_sys, present_underflows_sys})\n"
                          b"    );\n")
SYSTEM_SNAPSHOT_NO_PRESENTER = (
    b"    /* verilator lint_off UNUSEDSIGNAL */\n"
    b"    wire pixel_counts_unused = ^{frames_shown, plane_underflows, present_underflows};\n"
    b"    /* verilator lint_on UNUSEDSIGNAL */\n"
    b"    assign {frames_shown_sys, plane_underflows_sys, present_underflows_sys} = 96'd0;\n"
)
SYSTEM = ((SYSTEM_WIRES_BEFORE, b"", 1), (SYSTEM_PORTS_BEFORE, SYSTEM_PORTS_AFTER, 1),
          (SYSTEM_MACHINE_BEFORE, SYSTEM_MACHINE_AFTER, 1), (SYSTEM_SNAPSHOT_BEFORE, SYSTEM_SNAPSHOT_NO_PRESENTER, 1),
          (b"    wire [5:0] disk_spt;\n",
           b"    wire [5:0] disk_spt;\n    wire [1:0] disk_translation;\n", 1),
          (b"        .disk_heads(disk_heads), .disk_spt(disk_spt), .disk_crc(disk_crc),\n",
           b"        .disk_heads(disk_heads), .disk_spt(disk_spt), .disk_translation(disk_translation), .disk_crc(disk_crc),\n", 1),
          (b"    wire [23:0] disk_address;\n",
           b"    wire [33:0] disk_address;\n", 1),
          (b"    wire disk_valid, disk_write, disk_ready, disk_rvalid;\n",
           b"    wire disk_valid, disk_write, disk_ready, disk_rvalid, disk_error;\n", 1),
          (b"        .disk_heads(disk_heads), .disk_spt(disk_spt),\n",
           b"        .disk_heads(disk_heads), .disk_spt(disk_spt), .disk_translation(disk_translation),\n", 1),
          (b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata),\n",
           b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_error(disk_error), .disk_rdata(disk_rdata),\n", 2),
          (b"    pc386_disk disk (\n",
           b"    pc386_de25_ata_paged disk (\n", 1))

MACHINE_SERIAL = (
    (b"    wire mpu_read, mpu_write, mpu_waitrequest, mpu_readdatavalid;\n",
     b"    wire mpu_read, mpu_write, mpu_waitrequest, mpu_readdatavalid;\n"
     b"    wire [28:0] ser_address;\n"
     b"    wire ser_read, ser_write, ser_waitrequest, ser_readdatavalid;\n"
     b"    wire [63:0] ser_writedata;\n"
     b"    wire [7:0] ser_byteenable;\n"
     b"    wire uart_tx_valid, uart_dtr, uart_rts, uart_rx_valid, uart_rx_ready;\n"
     b"    wire uart_cts, uart_dsr, uart_ri, uart_dcd, uart_turbo_baud;\n"
     b"    wire [7:0] uart_tx_byte, uart_rx_byte;\n", 1),
    (b"        .mpu_uart_mode(mpu_uart_mode),\n",
     b"        .mpu_uart_mode(mpu_uart_mode),\n"
     b"        .uart_tx_valid(uart_tx_valid), .uart_tx_byte(uart_tx_byte),\n"
     b"        .uart_dtr(uart_dtr), .uart_rts(uart_rts),\n"
     b"        .uart_rx_valid(uart_rx_valid), .uart_rx_byte(uart_rx_byte), .uart_rx_ready(uart_rx_ready),\n"
     b"        .uart_cts(uart_cts), .uart_dsr(uart_dsr), .uart_ri(uart_ri), .uart_dcd(uart_dcd),\n"
     b"        .uart_turbo_baud(uart_turbo_baud),\n", 1),
    (b"        .midi_left(midi_left), .midi_right(midi_right)\n    );\n",
     b"        .midi_left(midi_left), .midi_right(midi_right)\n    );\n"
     b"\n"
     b"    /* verilator lint_off PINCONNECTEMPTY */\n"
     b"    pc386_uart_bridge uart_bridge (\n"
     b"        .clk(clk), .reset(port2_reset), .hold(cd_hold), .busy_out(),\n"
     b"        .tx_valid(uart_tx_valid), .tx_byte(uart_tx_byte), .dtr_in(uart_dtr), .rts_in(uart_rts),\n"
     b"        .rx_valid(uart_rx_valid), .rx_byte(uart_rx_byte), .rx_ready(uart_rx_ready),\n"
     b"        .cts_out(uart_cts), .dsr_out(uart_dsr), .ri_out(uart_ri), .dcd_out(uart_dcd),\n"
     b"        .turbo_baud_out(uart_turbo_baud),\n"
     b"        .mem_address(ser_address), .mem_read(ser_read), .mem_write(ser_write),\n"
     b"        .mem_writedata(ser_writedata), .mem_byteenable(ser_byteenable),\n"
     b"        .mem_waitrequest(ser_waitrequest), .mem_readdatavalid(ser_readdatavalid),\n"
     b"        .mem_readdata(p2_readdata)\n"
     b"    );\n"
     b"    /* verilator lint_on PINCONNECTEMPTY */\n", 1),
    (b"        .mpu_waitrequest(mpu_waitrequest), .mpu_readdatavalid(mpu_readdatavalid),\n",
     b"        .mpu_waitrequest(mpu_waitrequest), .mpu_readdatavalid(mpu_readdatavalid),\n"
     b"        .ser_address(ser_address), .ser_read(ser_read), .ser_write(ser_write),\n"
     b"        .ser_writedata(ser_writedata), .ser_byteenable(ser_byteenable),\n"
     b"        .ser_waitrequest(ser_waitrequest), .ser_readdatavalid(ser_readdatavalid),\n", 1),
)

AT_CORE = (
    (b"    output wire mpu_uart_mode,\n",
     b"    output wire mpu_uart_mode,\n"
     b"    // COM1 NS16550A UART (3F8h-3FFh, IRQ 4) bridge side\n"
     b"    output wire uart_tx_valid,\n"
     b"    output wire [7:0] uart_tx_byte,\n"
     b"    output wire uart_dtr,\n"
     b"    output wire uart_rts,\n"
     b"    input wire uart_rx_valid,\n"
     b"    input wire [7:0] uart_rx_byte,\n"
     b"    output wire uart_rx_ready,\n"
     b"    input wire uart_cts,\n"
     b"    input wire uart_dsr,\n"
     b"    input wire uart_ri,\n"
     b"    input wire uart_dcd,\n"
     b"    input wire uart_turbo_baud,\n"
     b"    // Paravirtualized Ethernet frame ring (300h-30Fh, IRQ 10) bridge side\n"
     b"    output wire net_access,\n"
     b"    output wire net_write,\n"
     b"    output wire net_word,\n"
     b"    output wire [3:0] net_address,\n"
     b"    output wire [15:0] net_wdata,\n"
     b"    input wire [15:0] net_rdata,\n"
     b"    input wire net_irq,\n", 1),
    (b"    /* verilator lint_off PINCONNECTEMPTY */\n"
     b"    pc386_uart #(.US_N(US_N), .US_D(US_D)) uart (\n"
     b"        .clk(clk), .reset(reset),\n"
     b"        .access(access && select_uart), .write(cycle_write), .address(port[2:0]),\n"
     b"        .wdata(cycle_wdata[7:0]), .rdata(uart_data), .irq(irq4),\n"
     b"        .rx_valid(1'b0), .rx_byte(8'h00),\n"
     b"        .cts_in(1'b0), .dsr_in(1'b0), .ri_in(1'b0), .dcd_in(1'b0),\n"
     b"        .tx_valid(), .tx_byte(), .dtr_out(), .rts_out()\n"
     b"    );\n"
     b"    /* verilator lint_on PINCONNECTEMPTY */\n",
     b"    pc386_uart #(.US_N(US_N), .US_D(US_D)) uart (\n"
     b"        .clk(clk), .reset(reset),\n"
     b"        .access(access && select_uart), .write(cycle_write), .address(port[2:0]),\n"
     b"        .wdata(cycle_wdata[7:0]), .rdata(uart_data), .irq(irq4),\n"
     b"        .rx_valid(uart_rx_valid), .rx_byte(uart_rx_byte), .rx_ready(uart_rx_ready),\n"
     b"        .cts_in(uart_cts), .dsr_in(uart_dsr), .ri_in(uart_ri), .dcd_in(uart_dcd),\n"
     b"        .turbo_baud(uart_turbo_baud),\n"
     b"        .tx_valid(uart_tx_valid), .tx_byte(uart_tx_byte),\n"
     b"        .dtr_out(uart_dtr), .rts_out(uart_rts)\n"
     b"    );\n", 1),
    (b"    wire select_mpu401 = io_cycle && port[15:1] == 15'h0198;\n",
     b"    wire select_mpu401 = io_cycle && port[15:1] == 15'h0198;\n"
     b"    wire select_net = io_cycle && port[15:4] == 12'h030;\n", 1),
    (b"        .irq(device_irq | {irq15, irq14, 1'b0, irq12, 2'b00, irq9, irq8, 1'b0, irq6, 1'b0, irq4, 2'b00, irq1, pit_out0}),\n",
     b"        .irq(device_irq | {irq15, irq14, 1'b0, irq12, 1'b0, net_irq, irq9, irq8, 1'b0, irq6, 1'b0, irq4, 2'b00, irq1, pit_out0}),\n", 1),
    (b"    assign sound_access = access && select_sound;\n",
     b"    assign sound_access = access && select_sound;\n"
     b"    assign net_access = access && select_net;\n"
     b"    assign net_write = cycle_write;\n"
     b"    assign net_word = cycle_word;\n"
     b"    assign net_address = port[3:0];\n"
     b"    assign net_wdata = cycle_wdata;\n", 1),
    (b"        else if (select_mpu401) cycle_rdata = {8'hff, mpu401_data};\n",
     b"        else if (select_mpu401) cycle_rdata = {8'hff, mpu401_data};\n"
     b"        else if (select_net) cycle_rdata = net_rdata;\n", 1),
    (b"    input wire [5:0] disk_spt,\n",
     b"    input wire [5:0] disk_spt,\n    input wire [1:0] disk_translation,\n", 1),
    (b"    output wire [23:0] disk_address,\n",
     b"    output wire [33:0] disk_address,\n", 1),
    (b"    input wire disk_ready, disk_rvalid,\n",
     b"    input wire disk_ready, disk_rvalid, disk_error,\n", 1),
    (b"        .disk_heads({3'b000, disk_heads}), .disk_spt({2'b00, disk_spt}),\n",
     b"        .disk_heads({3'b000, disk_heads}), .disk_spt({2'b00, disk_spt}), .disk_translation(disk_translation),\n", 1),
    (b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata),\n",
     b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_error(disk_error), .disk_rdata(disk_rdata),\n", 1),
)

IO_NET = (
    (b"    wire next_word = !next_inta && (next_port == 16'h01f0 || next_port == 16'h0170 || next_dispi) && next_remaining >= 2;\n",
     b"    wire next_word = !next_inta && (next_port == 16'h01f0 || next_port == 16'h0170 || next_port == 16'h0304 || next_dispi) && next_remaining >= 2;\n", 1),
)

MACHINE_NET = (
    (b"    wire mpu_read, mpu_write, mpu_waitrequest, mpu_readdatavalid;\n",
     b"    wire mpu_read, mpu_write, mpu_waitrequest, mpu_readdatavalid;\n"
     b"    wire [28:0] net_address;\n"
     b"    wire net_read, net_write, net_waitrequest, net_readdatavalid;\n"
     b"    wire [63:0] net_writedata;\n"
     b"    wire [7:0] net_byteenable;\n"
     b"    wire net_io_access, net_io_write, net_io_word, net_irq;\n"
     b"    wire [3:0] net_io_address;\n"
     b"    wire [15:0] net_io_wdata, net_io_rdata;\n", 1),
    (b"        .mpu_uart_mode(mpu_uart_mode),\n",
     b"        .mpu_uart_mode(mpu_uart_mode),\n"
     b"        .net_access(net_io_access), .net_write(net_io_write), .net_word(net_io_word),\n"
     b"        .net_address(net_io_address), .net_wdata(net_io_wdata), .net_rdata(net_io_rdata),\n"
     b"        .net_irq(net_irq),\n", 1),
    (b"        .midi_left(midi_left), .midi_right(midi_right)\n    );\n",
     b"        .midi_left(midi_left), .midi_right(midi_right)\n    );\n"
     b"\n"
     b"    /* verilator lint_off PINCONNECTEMPTY */\n"
     b"    pc386_net_bridge net_bridge (\n"
     b"        .clk(clk), .reset(port2_reset), .hold(cd_hold), .busy_out(),\n"
     b"        .io_access(net_io_access), .io_write(net_io_write), .io_word(net_io_word),\n"
     b"        .io_addr(net_io_address), .io_wdata(net_io_wdata), .io_rdata(net_io_rdata),\n"
     b"        .irq_out(net_irq),\n"
     b"        .mem_address(net_address), .mem_read(net_read), .mem_write(net_write),\n"
     b"        .mem_writedata(net_writedata), .mem_byteenable(net_byteenable),\n"
     b"        .mem_waitrequest(net_waitrequest), .mem_readdatavalid(net_readdatavalid),\n"
     b"        .mem_readdata(p2_readdata)\n"
     b"    );\n"
     b"    /* verilator lint_on PINCONNECTEMPTY */\n", 1),
    (b"        .mpu_waitrequest(mpu_waitrequest), .mpu_readdatavalid(mpu_readdatavalid),\n",
     b"        .mpu_waitrequest(mpu_waitrequest), .mpu_readdatavalid(mpu_readdatavalid),\n"
     b"        .net_address(net_address), .net_read(net_read), .net_write(net_write),\n"
     b"        .net_writedata(net_writedata), .net_byteenable(net_byteenable),\n"
     b"        .net_waitrequest(net_waitrequest), .net_readdatavalid(net_readdatavalid),\n", 1),
)

PORT2_NET = (
    (b"    output wire mpu_readdatavalid,\n",
     b"    output wire mpu_readdatavalid,\n"
     b"    // Paravirt Ethernet bridge: single-beat reads and writes\n"
     b"    input wire [28:0] net_address,\n"
     b"    input wire net_read, net_write,\n"
     b"    input wire [63:0] net_writedata,\n"
     b"    input wire [7:0] net_byteenable,\n"
     b"    output wire net_waitrequest,\n"
     b"    output wire net_readdatavalid,\n", 1),
    (b"    localparam [3:0] PLANE = 4'd0, PRESENT = 4'd1, CAPTURE = 4'd2, EMS = 4'd3, AUX = 4'd4, FDC = 4'd5, ATAPI = 4'd6, CDDA = 4'd7, MPU = 4'd8;\n",
     b"    localparam [3:0] PLANE = 4'd0, PRESENT = 4'd1, CAPTURE = 4'd2, EMS = 4'd3, AUX = 4'd4, FDC = 4'd5, ATAPI = 4'd6, CDDA = 4'd7, MPU = 4'd8, NET = 4'd9;\n", 1),
    (b"    wire mpu_asks = mpu_read || mpu_write;\n",
     b"    wire mpu_asks = mpu_read || mpu_write;\n"
     b"    wire net_asks = net_read || net_write;\n", 1),
    (b"    wire [3:0] storage_choice =\n"
     b"        (storage_rr == 3'd0) ? (aux_asks ? AUX : fdc_asks ? FDC : atapi_asks ? ATAPI : cdda_asks ? CDDA : MPU) :\n"
     b"        (storage_rr == 3'd1) ? (fdc_asks ? FDC : atapi_asks ? ATAPI : cdda_asks ? CDDA : mpu_asks ? MPU : AUX) :\n"
     b"        (storage_rr == 3'd2) ? (atapi_asks ? ATAPI : cdda_asks ? CDDA : mpu_asks ? MPU : aux_asks ? AUX : FDC) :\n"
     b"        (storage_rr == 3'd3) ? (cdda_asks ? CDDA : mpu_asks ? MPU : aux_asks ? AUX : fdc_asks ? FDC : ATAPI) :\n"
     b"                               (mpu_asks ? MPU : aux_asks ? AUX : fdc_asks ? FDC : atapi_asks ? ATAPI : CDDA);\n",
     b"    wire [3:0] storage_choice =\n"
     b"        (storage_rr == 3'd0) ? (aux_asks ? AUX : fdc_asks ? FDC : atapi_asks ? ATAPI : cdda_asks ? CDDA : mpu_asks ? MPU : NET) :\n"
     b"        (storage_rr == 3'd1) ? (fdc_asks ? FDC : atapi_asks ? ATAPI : cdda_asks ? CDDA : mpu_asks ? MPU : net_asks ? NET : AUX) :\n"
     b"        (storage_rr == 3'd2) ? (atapi_asks ? ATAPI : cdda_asks ? CDDA : mpu_asks ? MPU : net_asks ? NET : aux_asks ? AUX : FDC) :\n"
     b"        (storage_rr == 3'd3) ? (cdda_asks ? CDDA : mpu_asks ? MPU : net_asks ? NET : aux_asks ? AUX : fdc_asks ? FDC : ATAPI) :\n"
     b"        (storage_rr == 3'd4) ? (mpu_asks ? MPU : net_asks ? NET : aux_asks ? AUX : fdc_asks ? FDC : atapi_asks ? ATAPI : CDDA) :\n"
     b"                               (net_asks ? NET : aux_asks ? AUX : fdc_asks ? FDC : atapi_asks ? ATAPI : cdda_asks ? CDDA : MPU);\n", 1),
    (b"               aux_asks || fdc_asks || atapi_asks || cdda_asks || mpu_asks;\n",
     b"               aux_asks || fdc_asks || atapi_asks || cdda_asks || mpu_asks || net_asks;\n", 1),
    (b"                      owner == CDDA ? cdda_address : owner == MPU ? mpu_address : aux_address;\n",
     b"                      owner == CDDA ? cdda_address : owner == MPU ? mpu_address : owner == NET ? net_address : aux_address;\n", 1),
    (b"                        owner == MPU ? (mpu_write ? 8'd1 : mpu_burstcount) :\n",
     b"                        owner == MPU ? (mpu_write ? 8'd1 : mpu_burstcount) :\n"
     b"                        owner == NET ? 8'd1 :\n", 1),
    (b"                              owner == MPU ? mpu_read : owner == AUX && aux_read);\n",
     b"                              owner == MPU ? mpu_read : owner == NET ? net_read : owner == AUX && aux_read);\n", 1),
    (b"                               owner == CDDA ? cdda_write : owner == MPU ? mpu_write :\n",
     b"                               owner == CDDA ? cdda_write : owner == MPU ? mpu_write : owner == NET ? net_write :\n", 1),
    (b"                       owner == MPU ? mpu_writedata : owner == EMS ? ems_writedata : capture_writedata;\n",
     b"                       owner == MPU ? mpu_writedata : owner == NET ? net_writedata : owner == EMS ? ems_writedata : capture_writedata;\n", 1),
    (b"                        owner == MPU ? mpu_byteenable : owner == EMS ? ems_byteenable : 8'hff;\n",
     b"                        owner == MPU ? mpu_byteenable : owner == NET ? net_byteenable : owner == EMS ? ems_byteenable : 8'hff;\n", 1),
    (b"    assign mpu_waitrequest = !(granted && owner == MPU) || waitrequest;\n",
     b"    assign mpu_waitrequest = !(granted && owner == MPU) || waitrequest;\n"
     b"    assign net_waitrequest = !(granted && owner == NET) || waitrequest;\n", 1),
    (b"    assign mpu_readdatavalid = readdatavalid && head[11:8] == MPU;\n",
     b"    assign mpu_readdatavalid = readdatavalid && head[11:8] == MPU;\n"
     b"    assign net_readdatavalid = readdatavalid && head[11:8] == NET;\n", 1),
    (b"                    else if (choice == MPU) storage_rr <= 3'd0;\n",
     b"                    else if (choice == MPU) storage_rr <= 3'd5;\n"
     b"                    else if (choice == NET) storage_rr <= 3'd0;\n", 1),
)

STORAGE_PAGED = (
    (b'`include "fes_computer.vh"\n',
     b'`include "fes_computer.vh"\n`include "fes_de25_ata_paged.vh"\n', 1),
    (b"    output reg  [5:0]   disk_spt,\n",
     b"    output reg  [5:0]   disk_spt,\n    output reg  [1:0]   disk_translation,\n", 1),
    (b"    localparam [31:0] MAX_BYTES = `FES_COMPUTER_ATA_DISK_MAX_BYTES;\n",
     b"    localparam [31:0] MAX_BYTES = `FES_DE25_ATA_PAGED_MAX_BYTES;\n", 1),
    (b"    localparam [31:0] MAX_SECTORS = `FES_COMPUTER_ATA_DISK_MAX_SECTORS;\n",
     b"    localparam [31:0] MAX_SECTORS = `FES_DE25_ATA_PAGED_MAX_SECTORS;\n", 1),
    (b"    reg [15:0] staged_size_lo, staged_size_hi, staged_cylinders, staged_heads, staged_spt, staged_crc_lo;\n",
     b"    reg [15:0] staged_size_lo, staged_size_hi, staged_cylinders, staged_heads, staged_spt, staged_crc_lo;\n"
     b"    reg [1:0] staged_translation;\n", 1),
    (b"        disk_state = EMPTY; disk_sectors = 32'd0; disk_cylinders = 16'd0; disk_heads = 5'd0; disk_spt = 6'd0;\n",
     b"        disk_state = EMPTY; disk_sectors = 32'd0; disk_cylinders = 16'd0; disk_heads = 5'd0; disk_spt = 6'd0;\n"
     b"        disk_translation = 2'd0; staged_translation = 2'd0;\n", 1),
    (b"                disk_sectors <= 32'd0; disk_cylinders <= 16'd0; disk_heads <= 5'd0; disk_spt <= 6'd0;\n",
     b"                disk_sectors <= 32'd0; disk_cylinders <= 16'd0; disk_heads <= 5'd0; disk_spt <= 6'd0;\n"
     b"                disk_translation <= 2'd0;\n", 1),
    (b"                                    disk_sectors <= 32'd0; disk_cylinders <= 16'd0; disk_heads <= 5'd0;\n"
     b"                                    disk_spt <= 6'd0;\n",
     b"                                    disk_sectors <= 32'd0; disk_cylinders <= 16'd0; disk_heads <= 5'd0;\n"
     b"                                    disk_spt <= 6'd0; disk_translation <= 2'd0;\n", 1),
    (b"                                    disk_heads <= staged_heads[4:0];\n"
     b"                                    disk_spt <= staged_spt[5:0];\n",
     b"                                    disk_heads <= staged_heads[4:0];\n"
     b"                                    disk_spt <= staged_spt[5:0];\n"
     b"                                    disk_translation <= staged_translation;\n", 1),
    (b"                                // Word 7, reserved; Commit takes all eight.\n"
     b"                                if (argument != 16'd0) reply(1'b1, E_ARGUMENT);\n"
     b"                                else begin staged_count <= 4'd8; reply(1'b0, 16'd0); end\n",
     b"                                // Word 7 bits 1:0 carry CMOS 39h BIOS translation (fes.fabric.de25-ata-paged).\n"
     b"                                if (argument[15:2] != 14'd0) reply(1'b1, E_ARGUMENT);\n"
     b"                                else begin staged_translation <= argument[1:0]; staged_count <= 4'd8; reply(1'b0, 16'd0); end\n", 1),
)

ATA_DIRTY_BEFORE = (
    b"    // Dirty map: a sector store marks its chunk in two clocks, ahead of dirty_index.\n"
    b"    reg mark_read, mark_write;\n"
    b"    reg clearing = 1'b1;                 // from configuration, and after dirty_clear\n"
    b"    reg host_read;                       // last clock's map read was dirty_index's, with no write\n"
    b"    reg [6:0] mark_index;\n"
    b"    reg [6:0] clear_index = 7'd0;\n"
    b"    reg [3:0] mark_bit;\n"
    b"    wire [15:0] dirty_read;\n"
    b"    wire dirty_write = clearing || mark_write;\n"
    b"    assign dirty_clearing = clearing;\n"
    b"    assign writer_busy = queued != 2'b00 || store_state != ENGINE_IDLE || mark_read || mark_write;\n"
    b"    assign fenced = frozen && !writer_busy && !(phase == WRITE && drq);\n"
    b"    assign written = mark_write;\n"
    b"    pc386_ram #(.WIDTH(16), .DEPTH(128)) dirty (\n"
    b"        .clk(clk), .write(dirty_write), .waddress(clearing ? clear_index : mark_index),\n"
    b"        .wdata(clearing ? 16'h0000 : dirty_read | (16'h0001 << mark_bit)), .wbyteenable(1'b1),\n"
    b"        .read(1'b1), .raddress(mark_read ? mark_index : dirty_index), .rdata(dirty_read)\n"
    b"    );\n"
)
ATA_DIRTY_AFTER = (
    b"    // DE25 demand-paged ATA: the runtime tracks dirty 64 KiB chunks in software.\n"
    b"    reg sector_written;\n"
    b"    assign dirty_clearing = 1'b0;\n"
    b"    assign writer_busy = queued != 2'b00 || store_state != ENGINE_IDLE || sector_written;\n"
    b"    assign fenced = frozen && !writer_busy && !(phase == WRITE && drq);\n"
    b"    assign written = sector_written;\n"
)
ATA_DIRTY_TICK_BEFORE = (
    b"        host_read <= !mark_read && !dirty_write;\n"
    b"        if (clearing) dirty_word <= 16'h0000;\n"
    b"        else if (host_read) dirty_word <= dirty_read;\n"
    b"        if (clearing) begin\n"
    b"            clear_index <= clear_index + 1'b1;\n"
    b"            if (clear_index == 7'd127) clearing <= 0;\n"
    b"        end\n"
    b"        if (dirty_clear) begin clearing <= 1; clear_index <= 0; end\n"
)
ATA_DIRTY_TICK_AFTER = b"        dirty_word <= 16'h0000;\n"
ATA_PAGED = (
    (b"    output reg [23:0] disk_address,\n",
     b"    output reg [33:0] disk_address,\n", 1),
    (b"    input wire disk_rvalid,\n",
     b"    input wire disk_rvalid,\n    input wire disk_error,\n", 1),
    (b"    localparam [7:0] ABRT = 8'h04, IDNF = 8'h10;\n",
     b"    localparam [7:0] ABRT = 8'h04, IDNF = 8'h10, UNC = 8'h40;\n", 1),
    (b"    reg [1:0] loaded, queued;            // per half: fetched for reading / waiting to be stored\n",
     b"    reg [1:0] loaded, queued;            // per half: fetched for reading / waiting to be stored\n"
     b"    reg [1:0] fetch_err;\n"
     b"    reg write_err;\n", 1),
    (ATA_DIRTY_BEFORE, ATA_DIRTY_AFTER, 1),
    (ATA_DIRTY_TICK_BEFORE, ATA_DIRTY_TICK_AFTER, 1),
    (b"            loaded <= 0; queued <= 0; fetch_left <= 0; fetch_lba <= 0; store_lba <= 0;\n",
     b"            loaded <= 0; queued <= 0; fetch_err <= 2'b00; write_err <= 1'b0;\n"
     b"            fetch_left <= 0; fetch_lba <= 0; store_lba <= 0;\n", 1),
    (b"            mark_read <= 0; mark_write <= 0; mark_index <= 0; mark_bit <= 0;\n",
     b"            sector_written <= 0;\n", 1),
    (b"            mark_write <= mark_read;\n"
     b"            mark_read <= 0;\n",
     b"            sector_written <= 0;\n", 1),
    (b"                    disk_address <= {fetch_lba[17:0], fetch_word};\n",
     b"                    disk_address <= {fetch_lba, fetch_word};\n", 1),
    (b"                    if (disk_rvalid) begin\n"
     b"                        fetch_word <= fetch_word + 1'b1;\n",
     b"                    if (disk_error) begin\n"
     b"                        fetch_err[fetch_half] <= 1'b1;\n"
     b"                        fetch_left <= 0;\n"
     b"                        fetch_word <= 0;\n"
     b"                        fetch_state <= ENGINE_IDLE;\n"
     b"                    end else if (disk_rvalid) begin\n"
     b"                        fetch_word <= fetch_word + 1'b1;\n", 1),
    (b"                    if (disk_rvalid) begin\n"
     b"                        fetch_state <= ENGINE_IDLE;\n"
     b"                        fetch_word <= 0;\n"
     b"                    end\n",
     b"                    if (disk_rvalid || disk_error) begin\n"
     b"                        fetch_state <= ENGINE_IDLE;\n"
     b"                        fetch_word <= 0;\n"
     b"                    end\n", 1),
    (b"                ENGINE_IDLE: if (store_start) begin\n",
     b"                ENGINE_IDLE: if (store_start && !write_err) begin\n", 1),
    (b"                    disk_address <= {store_lba[17:0], store_word};\n",
     b"                    disk_address <= {store_lba, store_word};\n", 1),
    (b"                default: if (disk_valid && disk_ready) begin\n"
     b"                    disk_valid <= 0;\n"
     b"                    store_word <= store_word + 1'b1;\n"
     b"                    if (store_word == 6'd63) begin\n"
     b"                        queued[store_half] <= 0;\n"
     b"                        mark_read <= 1; mark_index <= store_lba[17:11]; mark_bit <= store_lba[10:7];\n"
     b"                        store_half <= !store_half;\n"
     b"                        store_lba <= store_lba + 1'b1;\n"
     b"                        store_state <= ENGINE_IDLE;\n"
     b"                    end else store_state <= ENGINE_ISSUE;\n"
     b"                end\n",
     b"                default: if (disk_valid && disk_ready) begin\n"
     b"                    disk_valid <= 0;\n"
     b"                    if (disk_error) begin\n"
     b"                        queued <= 2'b00;\n"
     b"                        store_word <= 0;\n"
     b"                        store_state <= ENGINE_IDLE;\n"
     b"                        write_err <= 1'b1;\n"
     b"                    end else begin\n"
     b"                        store_word <= store_word + 1'b1;\n"
     b"                        if (store_word == 6'd63) begin\n"
     b"                            queued[store_half] <= 0;\n"
     b"                            sector_written <= 1;\n"
     b"                            store_half <= !store_half;\n"
     b"                            store_lba <= store_lba + 1'b1;\n"
     b"                            store_state <= ENGINE_IDLE;\n"
     b"                        end else store_state <= ENGINE_ISSUE;\n"
     b"                    end\n"
     b"                end\n", 1),
    (b"                    if (left == 1) begin\n"
     b"                        drq <= 0; phase <= IDLE; pending_interrupt <= 1;\n"
     b"                    end else if (block_left == 1 || queued[!half]) begin\n",
     b"                    if (left == 1) begin\n"
     b"                        drq <= 0; busy <= 1;\n"
     b"                    end else if (block_left == 1 || queued[!half] || write_err) begin\n", 1),
    (b"                DRAIN: if (queued == 0 && store_state == ENGINE_IDLE) phase <= ADDRESS;\n",
     b"                DRAIN: if (queued == 0 && store_state == ENGINE_IDLE) begin\n"
     b"                    if (opcode == 8'he7) begin\n"
     b"                        busy <= 0; pending_interrupt <= 1; phase <= IDLE;\n"
     b"                    end else phase <= ADDRESS;\n"
     b"                end\n", 1),
    (b"                        loaded <= 0; fetch_half <= 0; store_half <= 0;\n",
     b"                        loaded <= 0; fetch_err <= 2'b00; write_err <= 1'b0; fetch_half <= 0; store_half <= 0;\n", 1),
    (b"                READ: if (busy && loaded[half]) begin\n"
     b"                    busy <= 0; drq <= 1;\n"
     b"                    if (announce) pending_interrupt <= 1;\n"
     b"                end\n",
     b"                READ: if (busy && fetch_err[half]) begin\n"
     b"                    busy <= 0; drq <= 0; err <= 1; error <= UNC; pending_interrupt <= 1;\n"
     b"                    phase <= IDLE; fetch_err <= 2'b00;\n"
     b"                end else if (busy && loaded[half]) begin\n"
     b"                    busy <= 0; drq <= 1;\n"
     b"                    if (announce) pending_interrupt <= 1;\n"
     b"                end\n", 1),
    (b"                WRITE: if (busy && !queued[half] && !frozen) begin\n"
     b"                    busy <= 0; drq <= 1;\n"
     b"                    if (announce) pending_interrupt <= 1;\n"
     b"                end\n",
     b"                WRITE: if (busy && write_err) begin\n"
     b"                    queued <= 2'b00; busy <= 0; drq <= 0; err <= 1; error <= ABRT;\n"
     b"                    pending_interrupt <= 1; phase <= IDLE; write_err <= 0;\n"
     b"                end else if (busy && queued == 0 && store_state == ENGINE_IDLE) begin\n"
     b"                    if (left == 0) begin\n"
     b"                        busy <= 0; pending_interrupt <= 1; phase <= IDLE;\n"
     b"                    end else if (!frozen) begin\n"
     b"                        busy <= 0; drq <= 1;\n"
     b"                        if (announce) pending_interrupt <= 1;\n"
     b"                    end\n"
     b"                end\n", 1),
    (b"                    else begin busy <= 0; err <= 0; phase <= IDLE; end\n",
     b"                    else if (store_state == ENGINE_IDLE) begin\n"
     b"                        busy <= 0; err <= 0; write_err <= 0; phase <= IDLE;\n"
     b"                    end\n", 1),
    (b"                        fetch_left <= 0; loaded <= 0;\n",
     b"                        fetch_left <= 0; loaded <= 0; fetch_err <= 2'b00; write_err <= 1'b0;\n", 1),
    (b"                            8'b0001????, 8'b0111????, 8'hef, 8'he7,\n",
     b"                            8'he7: begin busy <= 1; phase <= DRAIN; end\n"
     b"                            8'b0001????, 8'b0111????, 8'hef,\n", 1),
    (b"                loaded <= 0;\n                fetch_left <= 0;\n",
     b"                loaded <= 0;\n                fetch_err <= 2'b00;\n                fetch_left <= 0;\n", 1),
    (b"                        if (disk_rvalid) begin\n"
     b"                            // The response already arrived this cycle.\n",
     b"                        if (disk_rvalid || disk_error) begin\n"
     b"                            // The response already arrived this cycle.\n", 1),
    (b"                    ENGINE_ABORT: if (disk_rvalid) begin\n",
     b"                    ENGINE_ABORT: if (disk_rvalid || disk_error) begin\n", 1),
    (b"    wire unused = ^{features, word, wdata[15:8], sectors[31:28], left[8], guest_lba};\n",
     b"    wire unused = ^{features, word, wdata[15:8], sectors[31:28], left[8], guest_lba, dirty_index, dirty_clear};\n", 1),
)

RTC_PAGED = (
    (b"    input wire [7:0] disk_heads, disk_spt,\n",
     b"    input wire [7:0] disk_heads, disk_spt,\n    input wire [1:0] disk_translation,\n", 1),
    (b"            7'd24: begin config_address = 8'h39; config_value = 8'h00; end          // ATA translation: none\n",
     b"            7'd24: begin config_address = 8'h39; config_value = disk_present ? {6'd0, disk_translation} : 8'h00; end\n", 1),
)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def _record(source, result, changes):
    return {"source_sha256": sha(source), "derived_sha256": sha(result), "changes": changes}


MACHINE_EXTRA = (
    (b"    output wire [27:0] presenter_video\n);",
     b"    output wire [27:0] presenter_video,\n"
     b"    input wire suppress_presenter,\n"
     b"    input wire compact_index8,\n"
     b"    input wire beacon_valid,\n"
     b"    input wire [31:0] beacon_word\n);", 1),
    (b"        .cap_writedata(capture_writedata), .cap_waitrequest(capture_waitrequest),\n",
     b"        .cap_writedata(capture_writedata), .cap_waitrequest(capture_waitrequest),\n"
     b"        .compact_index8(compact_index8),\n"
     b"        .beacon_valid(beacon_valid), .beacon_word(beacon_word),\n", 1),
)

PRESENTER_START = b'    (* async_reg = "true" *) reg [1:0] pixel_reset_sync;\n'
PRESENTER_END = b"    // DE25: the board's fes_de25_session_display"
PRESENTER_SHA256 = "c8bd7cd097957b6c75194b24b1b044e83a1f9ec49685fe2a9724012878b209e1"
PRESENTER_AFTER = (
    b'    // DE25 pc386/pcp5: CPU HDMI owns display scanout; keep only pure-black 720p60\n'
    b'    // CEA-861 timing and 3-slot capture buffer rotation without the presenter.\n'
    b'    (* async_reg = "true" *) reg [1:0] timing_reset_sync;\n'
    b'    always @(posedge pixel_clk) timing_reset_sync <= {timing_reset_sync[0], !pixel_locked};\n'
    b'    wire timing_reset = timing_reset_sync[1];\n'
    b'    initial timing_reset_sync = 2\'b11;\n'
    b'\n'
    b'    reg [10:0] timing_h;\n'
    b'    reg [9:0] timing_v;\n'
    b'    reg [27:0] timing_video;\n'
    b'    always @(posedge pixel_clk) begin\n'
    b'        if (timing_reset) begin\n'
    b'            timing_h <= 11\'d0;\n'
    b'            timing_v <= 10\'d0;\n'
    b'            timing_video <= 28\'h8000000;\n'
    b'        end else begin\n'
    b'            timing_h <= (timing_h == 11\'d1649) ? 11\'d0 : (timing_h + 11\'d1);\n'
    b'            if (timing_h == 11\'d1649)\n'
    b'                timing_v <= (timing_v == 10\'d749) ? 10\'d0 : (timing_v + 10\'d1);\n'
    b'            timing_video <= {1\'b1,\n'
    b'                             timing_v >= 10\'d725 && timing_v < 10\'d730,\n'
    b'                             timing_h >= 11\'d1390 && timing_h < 11\'d1430,\n'
    b'                             timing_h < 11\'d1280 && timing_v < 10\'d720,\n'
    b'                             24\'d0};\n'
    b'        end\n'
    b'    end\n'
    b'    assign presenter_video = timing_video;\n'
    b'    assign present_buffer = (frame_buffer == 2\'d0) ? 2\'d2 :\n'
    b'                            (frame_buffer == 2\'d1) ? 2\'d0 : 2\'d1;\n'
    b'    wire [28:0] present_address = 29\'d0;\n'
    b'    wire [7:0] present_burstcount = 8\'d0;\n'
    b'    wire present_read = 1\'b0;\n'
    b'    wire present_waitrequest, present_readdatavalid;\n'
    b'    assign present_underflows = 32\'d0;\n'
    b'    assign frames_shown = 32\'d0;\n'
    b'    /* verilator lint_off UNUSEDSIGNAL */\n'
    b'    wire presenter_unused = ^{suppress_presenter, present_waitrequest, present_readdatavalid};\n'
    b'    /* verilator lint_on UNUSEDSIGNAL */\n'
    b'\n'
)


def retarget_machine(source):
    """pc386_machine without its display plane or presenter, with 28-bit paged ATA disk ports."""
    result, changes = source, []
    for start, end, pinned, after in (*MACHINE, (PRESENTER_START, PRESENTER_END, PRESENTER_SHA256, PRESENTER_AFTER)):
        if result.count(start) != 1 or result.count(end) != 1:
            raise ValueError("pc386 machine boundary changed")
        first, last = result.index(start), result.index(end)
        removed = result[first:last]
        if first > last or sha(removed) != pinned:
            raise ValueError("pc386 machine block changed")
        result = result[:first] + after + result[last:]
        changes.append({"removed_sha256": pinned, "removed_bytes": len(removed), "after": after.decode()})
    for before, after, count in (*MACHINE_PAGED, *MACHINE_EXTRA, *MACHINE_SERIAL, *MACHINE_NET):
        if result.count(before) != count:
            raise ValueError("pc386 machine anchor changed")
        result = result.replace(before, after)
        changes.append({"before": before.decode(), "after": after.decode(), "count": count})
    return result, _record(source, result, changes)


def retarget_system(source):
    """pc386_system with board display opcodes, demand-paged ATA, AT floppy support, and no snapshot."""
    return _apply_replacements(source, SYSTEM, "pc386 system adaptation contract")


def retarget_at_core(source):
    """pc386_at_core with DE25 demand-paged ATA, COM1 UART, and paravirt Ethernet I/O wiring."""
    return _apply_replacements(source, AT_CORE, "DE25 pc386 AT core")


def retarget_io(source):
    """pc386_io with 16-bit isa16 cycle decoding on net DATA port 0x304."""
    return _apply_replacements(source, IO_NET, "DE25 pc386 IO decoder")


UART_SERIAL = (
    (b"    output wire       dtr_out,\n    output wire       rts_out\n);",
     b"    output wire       dtr_out,\n    output wire       rts_out,\n"
     b"    output wire       rx_ready,\n    input  wire       turbo_baud\n);", 1),
    (b"    wire bit_tick = baud_base_tick && (baud_cnt == 16'd0);\n",
     b"    wire bit_tick = turbo_baud ? us_tick : (baud_base_tick && (baud_cnt == 16'd0));\n", 1),
    (b"    wire rx_pop  = rd_rbr && (rx_count != 5'd0) && !rx_clr;\n",
     b"    assign rx_ready = fcr_en ? (rx_count < 5'd12) : (rx_count == 5'd0);\n"
     b"    wire rx_pop  = rd_rbr && (rx_count != 5'd0) && !rx_clr;\n", 1),
)


def retarget_uart(source):
    """pc386_uart with rx_ready backpressure and turbo_baud mode for DE25 serial bridge."""
    return _apply_replacements(source, UART_SERIAL, "DE25 pc386 UART")


PORT2_BRIDGES = (
    (b"    output wire mpu_readdatavalid,\n    // Port 2\n",
     b"    output wire mpu_readdatavalid,\n"
     b"    // COM1 serial bridge: single-beat reads and writes\n"
     b"    input wire [28:0] ser_address,\n"
     b"    input wire ser_read, ser_write,\n"
     b"    input wire [63:0] ser_writedata,\n"
     b"    input wire [7:0] ser_byteenable,\n"
     b"    output wire ser_waitrequest,\n"
     b"    output wire ser_readdatavalid,\n"
     b"    // Paravirtualized Ethernet frame ring bridge: single-beat reads and writes\n"
     b"    input wire [28:0] net_address,\n"
     b"    input wire net_read, net_write,\n"
     b"    input wire [63:0] net_writedata,\n"
     b"    input wire [7:0] net_byteenable,\n"
     b"    output wire net_waitrequest,\n"
     b"    output wire net_readdatavalid,\n"
     b"    // Port 2\n", 1),
    (b"    localparam [3:0] PLANE = 4'd0, PRESENT = 4'd1, CAPTURE = 4'd2, EMS = 4'd3, AUX = 4'd4, FDC = 4'd5, ATAPI = 4'd6, CDDA = 4'd7, MPU = 4'd8;\n",
     b"    localparam [3:0] PLANE = 4'd0, PRESENT = 4'd1, CAPTURE = 4'd2, EMS = 4'd3, AUX = 4'd4, FDC = 4'd5, ATAPI = 4'd6, CDDA = 4'd7, MPU = 4'd8, SER = 4'd9, NET = 4'd10;\n", 1),
    (b"    wire mpu_asks = mpu_read || mpu_write;\n",
     b"    wire mpu_asks = mpu_read || mpu_write;\n"
     b"    wire ser_asks = ser_read || ser_write;\n"
     b"    wire net_asks = net_read || net_write;\n", 1),
    (b"    wire [3:0] storage_choice =\n"
     b"        (storage_rr == 3'd0) ? (aux_asks ? AUX : fdc_asks ? FDC : atapi_asks ? ATAPI : cdda_asks ? CDDA : MPU) :\n"
     b"        (storage_rr == 3'd1) ? (fdc_asks ? FDC : atapi_asks ? ATAPI : cdda_asks ? CDDA : mpu_asks ? MPU : AUX) :\n"
     b"        (storage_rr == 3'd2) ? (atapi_asks ? ATAPI : cdda_asks ? CDDA : mpu_asks ? MPU : aux_asks ? AUX : FDC) :\n"
     b"        (storage_rr == 3'd3) ? (cdda_asks ? CDDA : mpu_asks ? MPU : aux_asks ? AUX : fdc_asks ? FDC : ATAPI) :\n"
     b"                               (mpu_asks ? MPU : aux_asks ? AUX : fdc_asks ? FDC : atapi_asks ? ATAPI : CDDA);\n",
     b"    wire [3:0] storage_choice =\n"
     b"        (storage_rr == 3'd0) ? (aux_asks ? AUX : fdc_asks ? FDC : atapi_asks ? ATAPI : cdda_asks ? CDDA : mpu_asks ? MPU : ser_asks ? SER : NET) :\n"
     b"        (storage_rr == 3'd1) ? (fdc_asks ? FDC : atapi_asks ? ATAPI : cdda_asks ? CDDA : mpu_asks ? MPU : ser_asks ? SER : net_asks ? NET : AUX) :\n"
     b"        (storage_rr == 3'd2) ? (atapi_asks ? ATAPI : cdda_asks ? CDDA : mpu_asks ? MPU : ser_asks ? SER : net_asks ? NET : aux_asks ? AUX : FDC) :\n"
     b"        (storage_rr == 3'd3) ? (cdda_asks ? CDDA : mpu_asks ? MPU : ser_asks ? SER : net_asks ? NET : aux_asks ? AUX : fdc_asks ? FDC : ATAPI) :\n"
     b"        (storage_rr == 3'd4) ? (mpu_asks ? MPU : ser_asks ? SER : net_asks ? NET : aux_asks ? AUX : fdc_asks ? FDC : atapi_asks ? ATAPI : CDDA) :\n"
     b"        (storage_rr == 3'd5) ? (ser_asks ? SER : net_asks ? NET : aux_asks ? AUX : fdc_asks ? FDC : atapi_asks ? ATAPI : cdda_asks ? CDDA : MPU) :\n"
     b"                               (net_asks ? NET : aux_asks ? AUX : fdc_asks ? FDC : atapi_asks ? ATAPI : cdda_asks ? CDDA : mpu_asks ? MPU : SER);\n", 1),
    (b"               aux_asks || fdc_asks || atapi_asks || cdda_asks || mpu_asks;\n",
     b"               aux_asks || fdc_asks || atapi_asks || cdda_asks || mpu_asks || ser_asks || net_asks;\n", 1),
    (b"                      owner == CDDA ? cdda_address : owner == MPU ? mpu_address : aux_address;\n",
     b"                      owner == CDDA ? cdda_address : owner == MPU ? mpu_address : owner == SER ? ser_address : owner == NET ? net_address : aux_address;\n", 1),
    (b"                        owner == MPU ? (mpu_write ? 8'd1 : mpu_burstcount) :\n",
     b"                        owner == MPU ? (mpu_write ? 8'd1 : mpu_burstcount) :\n"
     b"                        (owner == SER || owner == NET) ? 8'd1 :\n", 1),
    (b"                              owner == MPU ? mpu_read : owner == AUX && aux_read);\n",
     b"                              owner == MPU ? mpu_read : owner == SER ? ser_read : owner == NET ? net_read : owner == AUX && aux_read);\n", 1),
    (b"                               owner == CDDA ? cdda_write : owner == MPU ? mpu_write :\n",
     b"                               owner == CDDA ? cdda_write : owner == MPU ? mpu_write : owner == SER ? ser_write : owner == NET ? net_write :\n", 1),
    (b"                       owner == MPU ? mpu_writedata : owner == EMS ? ems_writedata : capture_writedata;\n",
     b"                       owner == MPU ? mpu_writedata : owner == SER ? ser_writedata : owner == NET ? net_writedata : owner == EMS ? ems_writedata : capture_writedata;\n", 1),
    (b"                        owner == MPU ? mpu_byteenable : owner == EMS ? ems_byteenable : 8'hff;\n",
     b"                        owner == MPU ? mpu_byteenable : owner == SER ? ser_byteenable : owner == NET ? net_byteenable : owner == EMS ? ems_byteenable : 8'hff;\n", 1),
    (b"    assign mpu_waitrequest = !(granted && owner == MPU) || waitrequest;\n",
     b"    assign mpu_waitrequest = !(granted && owner == MPU) || waitrequest;\n"
     b"    assign ser_waitrequest = !(granted && owner == SER) || waitrequest;\n"
     b"    assign net_waitrequest = !(granted && owner == NET) || waitrequest;\n", 1),
    (b"    assign mpu_readdatavalid = readdatavalid && head[11:8] == MPU;\n",
     b"    assign mpu_readdatavalid = readdatavalid && head[11:8] == MPU;\n"
     b"    assign ser_readdatavalid = readdatavalid && head[11:8] == SER;\n"
     b"    assign net_readdatavalid = readdatavalid && head[11:8] == NET;\n", 1),
    (b"                    else if (choice == MPU) storage_rr <= 3'd0;\n",
     b"                    else if (choice == MPU) storage_rr <= 3'd5;\n"
     b"                    else if (choice == SER) storage_rr <= 3'd6;\n"
     b"                    else if (choice == NET) storage_rr <= 3'd0;\n", 1),
)


def retarget_port2(source):
    """pc386_port2 with single-beat COM1 serial and paravirt Ethernet bridge clients."""
    return _apply_replacements(source, PORT2_BRIDGES, "DE25 pc386 port 2")


def _apply_replacements(source, replacements, label):
    result = source
    for before, after, count in replacements:
        if result.count(before) != count:
            raise ValueError(f"{label} anchor changed: {before!r}")
        result = result.replace(before, after)
    return result, _record(source, result, [{"before": b.decode(), "after": a.decode(), "count": n}
                                            for b, a, n in replacements])


def retarget_storage(source):
    """fes_computer_storage for DE25 demand-paged ATA (up to 2 GiB and CMOS 39h translation)."""
    return _apply_replacements(source, STORAGE_PAGED, "DE25 pc386 storage")


def retarget_ata(source):
    """pc386_ata with full 28-bit LBA disk_address and no 128 MiB dirty-map M10K."""
    return _apply_replacements(source, ATA_PAGED, "DE25 pc386 ATA")


def retarget_rtc(source):
    """pc386_rtc writing CMOS 39h from committed ATA translation mode."""
    return _apply_replacements(source, RTC_PAGED, "DE25 pc386 RTC")


RAM_M20K = (
    (b'            (* ramstyle = "MLAB, no_rw_check" *) reg [WIDTH-1:0] memory [0:DEPTH-1];\n',
     b'            (* ramstyle = "M10K" *) reg [WIDTH-1:0] memory [0:DEPTH-1];\n', 1),
)


def retarget_ram(source):
    """DE25 pc386: place pc386_ram MLAB instances in M20K (via M10K->M20K) to free LABs."""
    return _apply_replacements(source, RAM_M20K, "DE25 pc386 RAM")


def retarget_window_guard(source, *, writedata_m20k=False):
    """Discard an old bus epoch when the DE25 response path is reset."""
    pinned = "583572b89a4b4a645981e57e7af3c7ae7e29fe7386814452a1dab150523d8ebf"
    if sha(source) != pinned:
        raise ValueError("review the DE25 reset against the changed DDR guard")
    changes = (
        (b"    input  wire                hold,", b"    input  wire                reset, hold,"),
        (b"    localparam integer BE_W = DATA_W / 8;\n",
         b"    localparam integer BE_W = DATA_W / 8;\n"
         b"\n"
         b"    // The PLL may stop across the entire HPS reset pulse. Hold the\n"
         b"    // guard in reset through the first two local clock edges.\n"
         b"    (* async_reg = \"true\" *) reg [1:0] reset_pipe = 2'b11;\n"
         b"    always @(posedge clk or posedge reset)\n"
         b"        if (reset) reset_pipe <= 2'b11;\n"
         b"        else reset_pipe <= {reset_pipe[0], 1'b0};\n"
         b"    wire reset_pending = reset_pipe[1];\n"),
        (b"assign m_read = present", b"assign m_read = ~reset_pending & present"),
        (b"assign m_write = present", b"assign m_write = ~reset_pending & present"),
        (b"assign waitrequest = skid", b"assign waitrequest = reset_pending | skid"),
        (b"wire filler = finishing", b"wire filler = ~reset_pending & finishing"),
        (b"        readdatavalid <= returned & ~hold & ~draining;\n",
         b"        readdatavalid <= returned & ~hold & ~draining;\n"
         b"        // The bridge also resets, so this epoch will never receive its responses.\n"
         b"        if (reset_pending) begin\n"
         b"            head <= 1'b0; tail <= 1'b0; present <= 1'b0; skid <= 1'b0;\n"
         b"            beats_owed <= 8'd0; owed_zero <= 1'b1; owed_one <= 1'b0;\n"
         b"            reads_owed <= 12'd0; finishing <= 1'b0; draining <= 1'b0;\n"
         b"            returned <= 1'b0; readdatavalid <= 1'b0;\n"
         b"        end\n"),
    )
    if writedata_m20k:
        changes += (
            (b"    reg [DATA_W-1:0] command_writedata [0:1];\n",
             b'    (* ramstyle = "M20K" *) reg [DATA_W-1:0] command_writedata [0:1];\n'),
        )
    result = source
    for before, after in changes:
        if result.count(before) != 1:
            raise ValueError("DE25 DDR guard reset anchor changed")
        result = result.replace(before, after)
    return result, _record(source, result, [{"before": b.decode(), "after": a.decode()} for b, a in changes])


# The 486DX model's CPU is the DE25's i486DX (i486dx/derive.py), fes_i386_cpu's DE25-only
# derivation, which keeps its parameters and ports.
SYSTEM_CPU_BEFORE = b"    fes_i386_cpu #(.GOV_N(GOV_N), .GOV_D(GOV_D), .I486(I486)) cpu (\n"
SYSTEM_CPU_AFTER = b"    fes_i486dx_cpu #(.GOV_N(GOV_N), .GOV_D(GOV_D), .I486(I486)) cpu (\n"


# The physical read cache sits after the firmware ROM and before the guarded
# DDR window. Both the ROM and cache must have delivered their final response
# before the machine may be held.
ROM_PORT = b"""        .m_address(p0_address), .m_burstcount(p0_burstcount), .m_read(p0_read), .m_write(p0_write),
        .m_writedata(p0_writedata), .m_byteenable(p0_byteenable), .m_waitrequest(p0_waitrequest),
        .m_readdata(p0_readdata), .m_readdatavalid(p0_readdatavalid), .idle(rom_idle)
    );"""
READ_CACHE_WIRES = b"""    wire [27:0] ram_address;
    wire [7:0] ram_burstcount;
    wire ram_read, ram_write, ram_waitrequest, ram_readdatavalid;
    wire [127:0] ram_writedata, ram_readdata;
    wire [15:0] ram_byteenable;
    wire rom_port_idle, read_cache_idle;
    assign rom_idle = rom_port_idle && read_cache_idle;

"""
READ_CACHE_PORT = b"""
    fes_i486dx_read_cache #(.INDEX_BITS(13), .RAM_MIB(RAM_MIB), .MAX_BURST(2), .BANK_HIGH_INDEX(1'b1), .NEXT_LINE_PREFETCH(1'b1)) read_cache (
        .clk(clk), .reset(p0_reset), .invalidate(cpu_reset || flush_done),
        .address(ram_address), .burstcount(ram_burstcount), .read(ram_read), .write(ram_write),
        .writedata(ram_writedata), .byteenable(ram_byteenable), .waitrequest(ram_waitrequest),
        .readdata(ram_readdata), .readdatavalid(ram_readdatavalid),
""" + ROM_PORT.replace(b".idle(rom_idle)", b".idle(read_cache_idle)")


def retarget_system_cpu(source):
    """Use the private 486DX CPU and its guest RAM read cache."""
    rom = b"    pc386_rom #(.ROM_HEX(ROM_HEX)) rom ("
    changes = [(SYSTEM_CPU_BEFORE, SYSTEM_CPU_AFTER), (rom, READ_CACHE_WIRES + rom),
               (ROM_PORT, ROM_PORT.replace(b"(p0_", b"(ram_").replace(b".idle(rom_idle)", b".idle(rom_port_idle)")
                + READ_CACHE_PORT)]
    result = source
    for before, after in changes:
        if result.count(before) != 1:
            raise ValueError("DE25 DX system anchor changed: " + before.decode())
        result = result.replace(before, after)
    return result, _record(source, result, [{"before": b.decode(), "after": a.decode(), "count": 1}
                                          for b, a in changes])


VGA_UPSTREAM = "cores/fes-pc386/rtl/pc386_vga.sv"
VGA_UPSTREAM_SHA256 = "8bf65ea96ef86af99700741114832f9324ebed5d29780df72338c9d42b34a250"
VGA_EDITS = (
    (b"    input wire cap_waitrequest,\n",
     b"    input wire cap_waitrequest,\n"
     b"    input wire compact_index8,\n"
     b"    input wire beacon_valid,\n"
     b"    input wire [31:0] beacon_word,\n", 1),
    (b"    wire scan_request;\n"
     b"    wire [17:0] scan_beat;\n"
     b"    reg clear_active, clear_wrapped;\n"
     b"    reg [17:0] clear_beat;\n"
     b"    reg [4:0] clear_left;\n"
     b"    wire clear_done = clear_beat == 18'd0 && clear_wrapped;\n"
     b"    wire scan_grant = scan_request && !p1_read && !p1_write && !draining_active && !clear_active;\n"
     b"    reg draining_active;\n"
     b"    wire cpu_read_issue = engine == E_READ_ISSUE && !p1_read && !p1_write && !scan_request;\n"
     b"    wire owner_full, owner_empty, owner_scan;\n"
     b"    wire [4:0] owner_fill;\n"
     b"    wire [2:0] owner_beats;\n"
     b"    reg [2:0] owner_count;\n"
     b"    pc386_fifo #(.WIDTH(4), .DEPTH(16)) owners (\n"
     b"        .clk(clk), .reset(reset),\n"
     b"        .push(scan_grant || cpu_read_issue),\n"
     b"        .din(scan_grant ? 4'b1001 : {1'b0, read_beat_count}),\n"
     b"        .full(owner_full), .pop(p1_readdatavalid && owner_count + 3'd1 == owner_beats),\n"
     b"        .dout({owner_scan, owner_beats}), .empty(owner_empty), .count(owner_fill)\n"
     b"    );\n",
     b"    wire scan_request;\n"
     b"    wire [17:0] scan_beat;\n"
     b"    wire [5:0] scan_burst;\n"
     b"    reg clear_active, clear_wrapped;\n"
     b"    reg [17:0] clear_beat;\n"
     b"    reg [4:0] clear_left;\n"
     b"    wire clear_done = clear_beat == 18'd0 && clear_wrapped;\n"
     b"    wire owner_full, owner_empty, owner_scan;\n"
     b"    wire scan_grant = scan_request && !p1_read && !p1_write && !draining_active && !clear_active && !owner_full;\n"
     b"    reg draining_active;\n"
     b"    wire cpu_read_issue = engine == E_READ_ISSUE && !p1_read && !p1_write && !scan_request;\n"
     b"    wire [4:0] owner_fill;\n"
     b"    wire [5:0] owner_beats;\n"
     b"    reg [5:0] owner_count;\n"
     b"    pc386_fifo #(.WIDTH(7), .DEPTH(16)) owners (\n"
     b"        .clk(clk), .reset(reset),\n"
     b"        .push(scan_grant || cpu_read_issue),\n"
     b"        .din(scan_grant ? {1'b1, scan_burst} : {1'b0, 3'b0, read_beat_count}),\n"
     b"        .full(owner_full), .pop(p1_readdatavalid && owner_count + 6'd1 == owner_beats),\n"
     b"        .dout({owner_scan, owner_beats}), .empty(owner_empty), .count(owner_fill)\n"
     b"    );\n", 1),
    (b"            if (p1_readdatavalid) owner_count <= owner_count + 3'd1 == owner_beats ? 3'd0 : owner_count + 3'd1;\n"
     b"            if (p1_read && !p1_waitrequest) p1_read <= 0;\n"
     b"            if (scan_grant) begin\n"
     b"                p1_read <= 1; p1_address <= VRAM_BASE + {11'b0, scan_beat}; p1_burstcount <= 8'd1;\n",
     b"            if (p1_readdatavalid) owner_count <= owner_count + 6'd1 == owner_beats ? 6'd0 : owner_count + 6'd1;\n"
     b"            if (p1_read && !p1_waitrequest) p1_read <= 0;\n"
     b"            if (scan_grant) begin\n"
     b"                p1_read <= 1; p1_address <= VRAM_BASE + {11'b0, scan_beat}; p1_burstcount <= {2'b0, scan_burst};\n", 1),
    (b"    // ---- Scanout, DAC and capture ---------------------------------------------\n",
     b"    // ---- On-chip Plane-2 Font Shadow RAM (64 KiB, two 32K x 8 banks) ---------\n"
     b"    wire font_shadow_read;\n"
     b"    wire [15:0] font_shadow_addr;\n"
     b"    wire [7:0] font_shadow_data;\n"
     b"    wire font_shadow_cpu_write = word_accept && word_offset[18:16] == 3'b000 && group_enables[2];\n"
     b"    wire font_shadow_clear_write = clear_active && !p1_waitrequest && clear_beat[17:15] == 3'b000;\n"
     b"    wire font_shadow_write_lo = (font_shadow_cpu_write && !word_offset[0]) || font_shadow_clear_write;\n"
     b"    wire font_shadow_write_hi = (font_shadow_cpu_write && word_offset[0]) || font_shadow_clear_write;\n"
     b"    wire [14:0] font_shadow_waddr = font_shadow_clear_write ? clear_beat[14:0] : word_offset[15:1];\n"
     b"    wire [7:0] font_shadow_wdata = font_shadow_clear_write ? 8'd0 : write_word[23:16];\n"
     b"    wire font_shadow_read_lo = font_shadow_read && !font_shadow_addr[0];\n"
     b"    wire font_shadow_read_hi = font_shadow_read && font_shadow_addr[0];\n"
     b"    wire font_shadow_col_lo = font_shadow_write_lo && font_shadow_waddr == font_shadow_addr[15:1];\n"
     b"    wire font_shadow_col_hi = font_shadow_write_hi && font_shadow_waddr == font_shadow_addr[15:1];\n"
     b"    wire [7:0] font_shadow_rdata_lo, font_shadow_rdata_hi;\n"
     b"    pc386_ram #(.WIDTH(8), .DEPTH(32768), .BYTES(1)) font_shadow_lo (\n"
     b"        .clk(clk), .write(font_shadow_write_lo), .waddress(font_shadow_waddr), .wdata(font_shadow_wdata),\n"
     b"        .wbyteenable(1'b1), .read(font_shadow_read_lo && !font_shadow_col_lo),\n"
     b"        .raddress(font_shadow_addr[15:1]), .rdata(font_shadow_rdata_lo)\n"
     b"    );\n"
     b"    pc386_ram #(.WIDTH(8), .DEPTH(32768), .BYTES(1)) font_shadow_hi (\n"
     b"        .clk(clk), .write(font_shadow_write_hi), .waddress(font_shadow_waddr), .wdata(font_shadow_wdata),\n"
     b"        .wbyteenable(1'b1), .read(font_shadow_read_hi && !font_shadow_col_hi),\n"
     b"        .raddress(font_shadow_addr[15:1]), .rdata(font_shadow_rdata_hi)\n"
     b"    );\n"
     b"    reg font_shadow_half_q, font_shadow_byp_q;\n"
     b"    reg [7:0] font_shadow_byp_data_q;\n"
     b"    always @(posedge clk) begin\n"
     b"        if (reset) begin\n"
     b"            font_shadow_half_q <= 1'b0;\n"
     b"            font_shadow_byp_q <= 1'b0;\n"
     b"            font_shadow_byp_data_q <= 8'd0;\n"
     b"        end else if (font_shadow_read) begin\n"
     b"            font_shadow_half_q <= font_shadow_addr[0];\n"
     b"            font_shadow_byp_q <= font_shadow_addr[0] ? font_shadow_col_hi : font_shadow_col_lo;\n"
     b"            font_shadow_byp_data_q <= font_shadow_wdata;\n"
     b"        end\n"
     b"    end\n"
     b"    assign font_shadow_data = font_shadow_byp_q ? font_shadow_byp_data_q :\n"
     b"                              (font_shadow_half_q ? font_shadow_rdata_hi : font_shadow_rdata_lo);\n"
     b"\n"
     b"    // ---- Scanout, DAC and capture ---------------------------------------------\n", 1),
    (b"        .fetch_request(scan_request), .fetch_beat(scan_beat), .fetch_grant(scan_grant),\n"
     b"        .fetch_valid(scan_response), .fetch_data(p1_readdata),\n",
     b"        .fetch_request(scan_request), .fetch_beat(scan_beat), .fetch_burst(scan_burst), .fetch_grant(scan_grant),\n"
     b"        .fetch_valid(scan_response), .fetch_data(p1_readdata),\n"
     b"        .font_shadow_read(font_shadow_read), .font_shadow_addr(font_shadow_addr), .font_shadow_data(font_shadow_data),\n", 1),
    (b"        .cap_writedata(cap_writedata), .cap_waitrequest(cap_waitrequest),\n",
     b"        .cap_writedata(cap_writedata), .cap_waitrequest(cap_waitrequest),\n"
     b"        .compact_index8(compact_index8),\n"
     b"        .beacon_valid(beacon_valid), .beacon_word(beacon_word),\n", 1),
)


def retarget_vga(source: bytes) -> tuple[bytes, dict]:
    """pc386_vga with DE25 HDMI raster beacon pass-through, Port-1 scanout bursts, and plane-2 font shadow RAM."""
    if sha(source) != VGA_UPSTREAM_SHA256:
        raise ValueError("pc386_vga upstream changed; review beacon pass-through")
    return _apply_replacements(source, VGA_EDITS, "DE25 pc386 VGA")


VGA_SCANOUT_UPSTREAM = "cores/fes-pc386/rtl/pc386_vga_scanout.sv"
VGA_SCANOUT_UPSTREAM_SHA256 = "0df7651f7ee211089218c3b7f03c807632b64b87147c008056a5760073b5884b"
VGA_SCANOUT_EDITS = (
    (b"    output wire fetch_request,\n"
     b"    output wire [17:0] fetch_beat,\n"
     b"    input wire fetch_grant,\n"
     b"    input wire fetch_valid,\n"
     b"    input wire [63:0] fetch_data,\n",
     b"    output wire fetch_request,\n"
     b"    output wire [17:0] fetch_beat,\n"
     b"    output wire [5:0] fetch_burst,\n"
     b"    input wire fetch_grant,\n"
     b"    input wire fetch_valid,\n"
     b"    input wire [63:0] fetch_data,\n"
     b"    output wire font_shadow_read,\n"
     b"    output wire [15:0] font_shadow_addr,\n"
     b"    input wire [7:0] font_shadow_data,\n", 1),
    (b"    // Font reads queue as characters arrive.\n"
     b"    wire font_queue_full, font_queue_empty;\n"
     b"    wire [4:0] font_queue_count;\n"
     b"    wire [7:0] font_column;\n"
     b"    wire [15:0] font_address;\n"
     b"    reg font_push;\n"
     b"    reg [7:0] font_push_column;\n"
     b"    reg [15:0] font_push_address;\n"
     b"    wire font_issue, column_issue;\n"
     b"    pc386_fifo #(.WIDTH(24), .DEPTH(16)) font_queue (\n"
     b"        .clk(clk), .reset(reset), .push(font_push), .din({font_push_column, font_push_address}),\n"
     b"        .full(font_queue_full), .pop(font_issue), .dout({font_column, font_address}),\n"
     b"        .empty(font_queue_empty), .count(font_queue_count)\n"
     b"    );\n"
     b"    // Outstanding reads: {font, half, column}\n"
     b"    wire [4:0] outstanding;\n"
     b"    wire tags_full, tags_empty;\n"
     b"    wire tag_font, tag_half;\n"
     b"    wire [7:0] tag_column;\n"
     b"    wire [4:0] chars_in_flight_bound = outstanding + font_queue_count;\n"
     b"    // The VGA fetcher's grant and response; VBE's fetcher has them in VBE frames.\n"
     b"    wire old_grant = fetch_grant && !vbe;\n"
     b"    wire old_valid = fetch_valid && !vbe;\n"
     b"    assign font_issue = old_grant && !font_queue_empty;\n"
     b"    assign column_issue = old_grant && font_queue_empty;\n"
     b"    pc386_fifo #(.WIDTH(10), .DEPTH(16)) tags (\n"
     b"        .clk(clk), .reset(reset), .push(old_grant),\n"
     b"        .din(font_issue ? {1'b1, font_address[0], font_column} : {1'b0, column_address[0], f_column}),\n"
     b"        .full(tags_full), .pop(old_valid), .dout({tag_font, tag_half, tag_column}), .empty(tags_empty),\n"
     b"        .count(outstanding)\n"
     b"    );\n"
     b"    wire columns_left = busy && f_column < f_columns;\n"
     b"    wire old_request = (!font_queue_empty || (columns_left && (!f_text || chars_in_flight_bound < 5'd15)))\n"
     b"                       && outstanding < 5'd12;\n"
     b"    wire [14:0] old_beat = !font_queue_empty ? font_address[15:1] : column_address[15:1];\n"
     b"    // VBE's fetcher: beats in order into its own buffer (up to 201 beats/line at 800 x 16 bpp).\n"
     b"    reg v_busy, v_slot;\n"
     b"    reg [17:0] v_first;                 // the line's first beat\n"
     b"    reg [7:0] v_count, v_issued, v_received;\n"
     b"    reg [2:0] slot_low [0:1];           // the line's first byte within its first beat\n"
     b"    wire [7:0] v_outstanding = v_issued - v_received;\n"
     b"    wire v_request = v_busy && v_issued != v_count && v_outstanding < 8'd12;\n"
     b"    assign fetch_request = vbe ? v_request : old_request;\n"
     b"    assign fetch_beat = vbe ? v_first + {10'b0, v_issued} : {3'b0, old_beat};\n"
     b"\n"
     b"    wire [31:0] response_word = tag_half ? fetch_data[63:32] : fetch_data[31:0];\n"
     b"    wire map_a = response_word[11];   // attribute bit 3 selects character map A\n"
     b"    wire [2:0] map_index = map_a ? {char_map[5], char_map[3:2]} : {char_map[4], char_map[1:0]};\n"
     b"    wire [15:0] map_base = {map_index[1:0], map_index[2], 13'b0};\n"
     b"\n"
     b"    // ---- Line buffer ----------------------------------------------------------------\n"
     b"    reg [7:0] display_column;\n"
     b"    reg display_slot;\n"
     b"    wire [31:0] buffer_word;\n"
     b"    wire [7:0] buffer_font;\n"
     b"    pc386_ram #(.WIDTH(32), .DEPTH(256)) words (\n"
     b"        .clk(clk), .write(old_valid && !tag_font), .waddress({f_slot, tag_column[6:0]}), .wdata(response_word),\n"
     b"        .wbyteenable(1'b1), .read(1'b1), .raddress({display_slot, display_column[6:0]}), .rdata(buffer_word)\n"
     b"    );\n"
     b"    pc386_ram #(.WIDTH(8), .DEPTH(256)) fonts (\n"
     b"        .clk(clk), .write(old_valid && tag_font), .waddress({f_slot, tag_column[6:0]}), .wdata(response_word[23:16]),\n"
     b"        .wbyteenable(1'b1), .read(1'b1), .raddress({display_slot, display_column[6:0]}), .rdata(buffer_font)\n"
     b"    );\n"
     b"\n"
     b"    // VBE line addresses: line 0 starts at the latched start; a new source\n"
     b"    // row (every line, or every other one doubled) adds the line offset.\n"
     b"    reg [20:0] v_line_address, pending_vaddress;\n"
     b"    reg v_second;                        // the doubled line of a row\n"
     b"    reg [20:0] v_start;                  // vbe_start as latched\n"
     b"    wire vbe_switch = line_end && fetch_target == 0 && !busy && !v_busy && !pending_valid && outstanding == 0 &&\n"
     b"                      v_outstanding == 0;\n",
     b"    // DE25: burst VGA fetches (up to 32 beats in sequential word mode or paired byte/dword mode) and on-chip font shadow lookup.\n"
     b"    wire [7:0] cols_left = f_columns - f_column;\n"
     b"    wire [13:0] wrap_room = 14'h2000 - {1'b0, c_value[12:0]};\n"
     b"    wire word_seq_ok = (count_shift == 2'd0) && !crtc20[6] && !crtc23[6] && crtc23[0] && crtc23[1];\n"
     b"    wire [7:0] seq_cap = (wrap_room > 14'd32) ? 8'd32 : wrap_room[7:0];\n"
     b"    wire [7:0] seq_min = (cols_left < seq_cap) ? cols_left : seq_cap;\n"
     b"    wire byte_seq_ok = !f_text && (crtc20[6] || crtc23[6]) && (count_shift == 2'd0) &&\n"
     b"                       crtc23[0] && crtc23[1] && !c_value[0] && !f_column[0] && (cols_left >= 8'd2);\n"
     b"    wire [16:0] byte_wrap_cols = 17'h10000 - {1'b0, c_value};\n"
     b"    wire [15:0] byte_wrap_pairs = byte_wrap_cols[16:1];\n"
     b"    wire [6:0] byte_pair_cap = (byte_wrap_pairs > 16'd32) ? 7'd32 : byte_wrap_pairs[6:0];\n"
     b"    wire [6:0] byte_pair_min = (cols_left[7:1] < byte_pair_cap) ? cols_left[7:1] : byte_pair_cap;\n"
     b"    wire old_pair = byte_seq_ok;\n"
     b"    wire [5:0] old_burst = old_pair ? byte_pair_min[5:0] :\n"
     b"                           (word_seq_ok && seq_min != 8'd0) ? seq_min[5:0] : 6'd1;\n"
     b"    wire [4:0] outstanding;\n"
     b"    wire tags_full, tags_empty;\n"
     b"    wire tag_pair, tag_half;\n"
     b"    wire [7:0] tag_col;\n"
     b"    wire [5:0] tag_burst;\n"
     b"    reg [5:0] resp_idx;\n"
     b"    reg [6:0] old_out_beats;\n"
     b"    wire old_grant = fetch_grant && !vbe;\n"
     b"    wire old_valid = fetch_valid && !vbe;\n"
     b"    wire resp_last = resp_idx + 6'd1 == tag_burst;\n"
     b"    wire [7:0] resp_col = tag_pair ? (tag_col + {1'b0, resp_idx, 1'b0}) : (tag_col + {2'b0, resp_idx});\n"
     b"    wire [15:0] cur_delta = cursor_location - c_value;\n"
     b"    pc386_fifo #(.WIDTH(16), .DEPTH(16)) tags (\n"
     b"        .clk(clk), .reset(reset), .push(old_grant),\n"
     b"        .din({old_pair, column_address[0], f_column, old_burst}),\n"
     b"        .full(tags_full), .pop(old_valid && resp_last), .dout({tag_pair, tag_half, tag_col, tag_burst}), .empty(tags_empty),\n"
     b"        .count(outstanding)\n"
     b"    );\n"
     b"    wire columns_left = busy && f_column < f_columns;\n"
     b"    wire old_request = columns_left && !tags_full && ({1'b0, old_out_beats} + {2'b0, old_burst} <= 8'd64);\n"
     b"    wire [14:0] old_beat = column_address[15:1];\n"
     b"    // VBE's fetcher: bursts in order into its own buffer.\n"
     b"    reg v_busy, v_slot;\n"
     b"    reg [17:0] v_first;                 // the line's first beat\n"
     b"    reg [7:0] v_count, v_issued, v_received;\n"
     b"    reg [2:0] slot_low [0:1];           // the line's first byte within its first beat\n"
     b"    wire [7:0] v_outstanding = v_issued - v_received;\n"
     b"    wire [7:0] v_rem = v_count - v_issued;\n"
     b"    wire [5:0] v_burst = (v_rem > 8'd32) ? 6'd32 : v_rem[5:0];\n"
     b"    wire v_request = v_busy && v_issued != v_count && ({1'b0, v_outstanding} + {3'b0, v_burst} <= 9'd64);\n"
     b"    assign fetch_request = vbe ? v_request : old_request;\n"
     b"    assign fetch_beat = vbe ? v_first + {10'b0, v_issued} : {3'b0, old_beat};\n"
     b"    assign fetch_burst = vbe ? v_burst : old_burst;\n"
     b"\n"
     b"    wire [31:0] response_word = tag_half ? fetch_data[63:32] : fetch_data[31:0];\n"
     b"    wire map_a = response_word[11];   // attribute bit 3 selects character map A\n"
     b"    wire [2:0] map_index = map_a ? {char_map[5], char_map[3:2]} : {char_map[4], char_map[1:0]};\n"
     b"    wire [15:0] map_base = {map_index[1:0], map_index[2], 13'b0};\n"
     b"    assign font_shadow_read = old_valid && f_text;\n"
     b"    assign font_shadow_addr = map_base + {3'b0, response_word[7:0], f_row};\n"
     b"    reg font_wr_valid, font_wr_slot;\n"
     b"    reg [6:0] font_wr_col;\n"
     b"\n"
     b"    // ---- Line buffer ----------------------------------------------------------------\n"
     b"    reg [7:0] display_column;\n"
     b"    reg display_slot;\n"
     b"    reg display_col_odd;\n"
     b"    wire [63:0] words_rdata;\n"
     b"    wire [31:0] buffer_word = display_col_odd ? words_rdata[63:32] : words_rdata[31:0];\n"
     b"    wire [7:0] buffer_font;\n"
     b"    pc386_ram #(.WIDTH(64), .DEPTH(128), .BYTES(8)) words (\n"
     b"        .clk(clk), .write(old_valid), .waddress({f_slot, resp_col[6:1]}),\n"
     b"        .wdata(tag_pair ? fetch_data : {response_word, response_word}),\n"
     b"        .wbyteenable(tag_pair ? 8'hff : (resp_col[0] ? 8'hf0 : 8'h0f)),\n"
     b"        .read(1'b1), .raddress({display_slot, display_column[6:1]}), .rdata(words_rdata)\n"
     b"    );\n"
     b"    pc386_ram #(.WIDTH(8), .DEPTH(256)) fonts (\n"
     b"        .clk(clk), .write(font_wr_valid), .waddress({font_wr_slot, font_wr_col}), .wdata(font_shadow_data),\n"
     b"        .wbyteenable(1'b1), .read(1'b1), .raddress({display_slot, display_column[6:0]}), .rdata(buffer_font)\n"
     b"    );\n"
     b"\n"
     b"    // VBE line addresses: line 0 starts at the latched start; a new source\n"
     b"    // row (every line, or every other one doubled) adds the line offset.\n"
     b"    reg [20:0] v_line_address, pending_vaddress;\n"
     b"    reg v_second;                        // the doubled line of a row\n"
     b"    reg [20:0] v_start;                  // vbe_start as latched\n"
     b"    wire vbe_switch = line_end && fetch_target == 0 && !busy && !v_busy && !pending_valid &&\n"
     b"                      old_out_beats == 7'd0 && !font_wr_valid && v_outstanding == 0;\n", 1),
    (b"    always @(posedge clk) begin\n"
     b"        font_push <= 0;\n"
     b"        if (reset) begin\n"
     b"            v_busy <= 0; v_slot <= 0; v_first <= 0; v_count <= 0; v_issued <= 0; v_received <= 0;\n"
     b"            slot_low[0] <= 0; slot_low[1] <= 0; v_line_address <= 0; pending_vaddress <= 0; v_second <= 0;\n"
     b"            busy <= 0; f_slot <= 0; f_text <= 0; f_base <= 0; f_row <= 0; f_column <= 0; f_columns <= 0;\n"
     b"            f_received <= 0; f_expected <= 0; f_cursor <= 8'h80;\n"
     b"            pending_valid <= 0; pending_slot <= 0; pending_split <= 0; pending_base <= 0; pending_row <= 0;\n"
     b"            line_base <= 0; line_row <= 0; line_double <= 0; line_split <= 0; fetched_line <= 0;\n"
     b"            fetch_slot <= 0; slot_done[0] <= 0; slot_done[1] <= 0;\n"
     b"            slot_row[0] <= 0; slot_row[1] <= 0; slot_split[0] <= 0; slot_split[1] <= 0;\n"
     b"            slot_cursor[0] <= 8'h80; slot_cursor[1] <= 8'h80;\n"
     b"            font_push_column <= 0; font_push_address <= 0;\n"
     b"        end else begin\n"
     b"            if (fetch_trigger) begin\n"
     b"                pending_vaddress <= v_next_address;\n"
     b"                v_line_address <= v_next_address;\n"
     b"                v_second <= fetch_target != 0 && vbe_double_y && !v_second;\n"
     b"                line_base <= next_base; line_row <= next_row; line_double <= next_double;\n"
     b"                line_split <= next_split; fetched_line <= fetch_target;\n"
     b"                pending_valid <= 1; pending_slot <= !fetch_slot; pending_base <= next_base;\n"
     b"                pending_row <= next_row; pending_split <= next_split;\n"
     b"                fetch_slot <= !fetch_slot;\n"
     b"                slot_done[!fetch_slot] <= 0;\n"
     b"            end\n"
     b"            if (vbe && !v_busy && pending_valid && !fetch_trigger) begin\n"
     b"                v_busy <= 1; pending_valid <= 0;\n"
     b"                v_slot <= pending_slot;\n"
     b"                v_first <= pending_vaddress[20:3];\n"
     b"                v_count <= v_span[10:3];\n"
     b"                v_issued <= 0; v_received <= 0;\n"
     b"                slot_low[pending_slot] <= pending_vaddress[2:0];\n"
     b"            end\n"
     b"            if (vbe && fetch_grant) v_issued <= v_issued + 8'd1;\n"
     b"            if (vbe && fetch_valid) v_received <= v_received + 8'd1;\n"
     b"            if (v_busy && v_issued == v_count && v_received == v_count) begin\n"
     b"                v_busy <= 0;\n"
     b"                slot_done[v_slot] <= 1;\n"
     b"            end\n"
     b"            if (!vbe && !busy && pending_valid && !fetch_trigger) begin\n"
     b"                busy <= 1; pending_valid <= 0;\n"
     b"                f_slot <= pending_slot; f_base <= pending_base; f_row <= pending_row;\n"
     b"                f_column <= 0; f_columns <= columns; f_received <= 0; f_text <= text;\n"
     b"                f_expected <= text ? {columns, 1'b0} : {1'b0, columns};\n"
     b"                f_cursor <= 8'h80;\n"
     b"                slot_row[pending_slot] <= pending_row;\n"
     b"                slot_split[pending_slot] <= pending_split;\n"
     b"            end\n"
     b"            if (column_issue) begin\n"
     b"                f_column <= f_column + 8'd1;\n"
     b"                if (c_value == cursor_location && f_cursor[7]) f_cursor <= f_column;\n"
     b"            end\n"
     b"            if (old_valid) begin\n"
     b"                f_received <= f_received + 9'd1;\n"
     b"                if (!tag_font && f_text) begin\n"
     b"                    font_push <= 1;\n"
     b"                    font_push_column <= tag_column;\n"
     b"                    font_push_address <= map_base + {3'b0, response_word[7:0], f_row};\n"
     b"                end\n"
     b"            end\n"
     b"            if (busy && f_column == f_columns && f_received == f_expected && !font_push) begin\n",
     b"    always @(posedge clk) begin\n"
     b"        font_wr_valid <= 1'b0;\n"
     b"        if (reset) begin\n"
     b"            v_busy <= 0; v_slot <= 0; v_first <= 0; v_count <= 0; v_issued <= 0; v_received <= 0;\n"
     b"            slot_low[0] <= 0; slot_low[1] <= 0; v_line_address <= 0; pending_vaddress <= 0; v_second <= 0;\n"
     b"            busy <= 0; f_slot <= 0; f_text <= 0; f_base <= 0; f_row <= 0; f_column <= 0; f_columns <= 0;\n"
     b"            f_received <= 0; f_expected <= 0; f_cursor <= 8'h80;\n"
     b"            pending_valid <= 0; pending_slot <= 0; pending_split <= 0; pending_base <= 0; pending_row <= 0;\n"
     b"            line_base <= 0; line_row <= 0; line_double <= 0; line_split <= 0; fetched_line <= 0;\n"
     b"            fetch_slot <= 0; slot_done[0] <= 0; slot_done[1] <= 0;\n"
     b"            slot_row[0] <= 0; slot_row[1] <= 0; slot_split[0] <= 0; slot_split[1] <= 0;\n"
     b"            slot_cursor[0] <= 8'h80; slot_cursor[1] <= 8'h80;\n"
     b"            resp_idx <= 6'd0; old_out_beats <= 7'd0;\n"
     b"            font_wr_valid <= 1'b0; font_wr_slot <= 1'b0; font_wr_col <= 7'd0;\n"
     b"            display_col_odd <= 1'b0;\n"
     b"        end else begin\n"
     b"            display_col_odd <= display_column[0];\n"
     b"            old_out_beats <= old_out_beats + (old_grant ? {1'b0, old_burst} : 7'd0) - (old_valid ? 7'd1 : 7'd0);\n"
     b"            if (fetch_trigger) begin\n"
     b"                pending_vaddress <= v_next_address;\n"
     b"                v_line_address <= v_next_address;\n"
     b"                v_second <= fetch_target != 0 && vbe_double_y && !v_second;\n"
     b"                line_base <= next_base; line_row <= next_row; line_double <= next_double;\n"
     b"                line_split <= next_split; fetched_line <= fetch_target;\n"
     b"                pending_valid <= 1; pending_slot <= !fetch_slot; pending_base <= next_base;\n"
     b"                pending_row <= next_row; pending_split <= next_split;\n"
     b"                fetch_slot <= !fetch_slot;\n"
     b"                slot_done[!fetch_slot] <= 0;\n"
     b"            end\n"
     b"            if (vbe && !v_busy && pending_valid && !fetch_trigger) begin\n"
     b"                v_busy <= 1; pending_valid <= 0;\n"
     b"                v_slot <= pending_slot;\n"
     b"                v_first <= pending_vaddress[20:3];\n"
     b"                v_count <= v_span[10:3];\n"
     b"                v_issued <= 0; v_received <= 0;\n"
     b"                slot_low[pending_slot] <= pending_vaddress[2:0];\n"
     b"            end\n"
     b"            if (vbe && fetch_grant) v_issued <= v_issued + {2'b0, v_burst};\n"
     b"            if (vbe && fetch_valid) v_received <= v_received + 8'd1;\n"
     b"            if (v_busy && v_issued == v_count && v_received == v_count) begin\n"
     b"                v_busy <= 0;\n"
     b"                slot_done[v_slot] <= 1;\n"
     b"            end\n"
     b"            if (!vbe && !busy && pending_valid && !fetch_trigger) begin\n"
     b"                busy <= 1; pending_valid <= 0;\n"
     b"                f_slot <= pending_slot; f_base <= pending_base; f_row <= pending_row;\n"
     b"                f_column <= 0; f_columns <= columns; f_received <= 0; f_text <= text;\n"
     b"                f_expected <= {1'b0, columns};\n"
     b"                f_cursor <= 8'h80;\n"
     b"                slot_row[pending_slot] <= pending_row;\n"
     b"                slot_split[pending_slot] <= pending_split;\n"
     b"            end\n"
     b"            if (old_grant) begin\n"
     b"                f_column <= f_column + (old_pair ? {1'b0, old_burst, 1'b0} : {2'b0, old_burst});\n"
     b"                if (f_cursor[7] && c_value <= cursor_location && cur_delta < {10'b0, old_burst})\n"
     b"                    f_cursor <= f_column + {2'b0, cur_delta[5:0]};\n"
     b"            end\n"
     b"            if (old_valid) begin\n"
     b"                f_received <= f_received + (tag_pair ? 9'd2 : 9'd1);\n"
     b"                resp_idx <= resp_last ? 6'd0 : resp_idx + 6'd1;\n"
     b"                if (f_text) begin\n"
     b"                    font_wr_valid <= 1'b1;\n"
     b"                    font_wr_slot <= f_slot;\n"
     b"                    font_wr_col <= resp_col[6:0];\n"
     b"                end\n"
     b"            end\n"
     b"            if (busy && f_column == f_columns && f_received == f_expected && !font_wr_valid) begin\n", 1),
    (b"    wire unused_tags = ^{tags_full, tags_empty};\n",
     b"    wire unused_tags = ^{tags_full, tags_empty, outstanding, resp_col[7], cur_delta[15:6], byte_wrap_cols[0], byte_pair_min[6]};\n", 1),
    (b"    wire trailer_ready;\n"
     b"    wire source_sof = dot && line_end && vnext == 0;\n"
     b"    wire begin_capture = source_sof && writer_idle && !frame_open && !frame_end_pending && trailer_ready;\n",
     b"    reg slot_index8, sof_black, sof_dac_8bit;\n"
     b"    reg [5:0] midframe_fallback;\n"
     b"    reg [2:0] byte_lane;\n"
     b"    reg [55:0] pack_bytes;\n"
     b"    wire trailer_ready;\n"
     b"    wire trailer_sof_ok;\n"
     b"    wire index8_pal_ready;\n"
     b"    wire source_sof = dot && line_end && vnext == 0;\n"
     b"    wire begin_capture = source_sof && writer_idle && !frame_open && !frame_end_pending && trailer_sof_ok;\n", 1),
    (b"    input wire cap_waitrequest,\n",
     b"    input wire cap_waitrequest,\n"
     b"    input wire compact_index8,\n"
     b"    input wire beacon_valid,\n"
     b"    input wire [31:0] beacon_word,\n", 1),
    (b"            frame_end_pending <= 0; frame_open <= 0; frame_valid <= 0; capture_active <= 0;\n"
     b"            descriptor_pending <= 0; line_close_wait <= 0; line_abort_pending <= 0; capture_drops <= 0;\n"
     b"            frame_buffer <= 0; frame_width <= 0; frame_height <= 0; frame_sequence <= 0;\n"
     b"        end else begin\n",
     b"            frame_end_pending <= 0; frame_open <= 0; frame_valid <= 0; capture_active <= 0;\n"
     b"            slot_index8 <= 0; sof_black <= 0; sof_dac_8bit <= 0; midframe_fallback <= 0; byte_lane <= 0; pack_bytes <= 0;\n"
     b"            descriptor_pending <= 0; line_close_wait <= 0; line_abort_pending <= 0; capture_drops <= 0;\n"
     b"            frame_buffer <= 0; frame_width <= 0; frame_height <= 0; frame_sequence <= 0;\n"
     b"        end else begin\n"
     b"            if (slot_index8 && ((dac_write && frame_open && !frame_end_pending) ||\n"
     b"                                (frame_open && !frame_end_pending && (dac_8bit != sof_dac_8bit)) ||\n"
     b"                                (capture_pixel && (b_black != sof_black)))) begin\n"
     b"                midframe_fallback <= 6'd63;\n"
     b"            end\n", 1),
    (b"            if (capture_pixel) begin\n"
     b"                pixel_x <= pixel_x + 10'd1;\n"
     b"                if (pair) begin\n"
     b"                    beat_push <= 1; beat_data <= {pixel_word, low_pixel};\n"
     b"                end else low_pixel <= pixel_word;\n"
     b"                pair <= !pair;\n"
     b"            end\n"
     b"            // Pipeline latency: a line's last pixel leaves stage C two dots\n"
     b"            // after its last display dot, well before the line ends.\n"
     b"            if (line_closing && frame_open) begin\n"
     b"                if (line_capturing && (capture_active || line_abort_pending || beat_dropped)) begin\n"
     b"                    if (capture_active && pair && !beat_dropped) begin\n"
     b"                        beat_push <= 1;\n"
     b"                        beat_data <= {32'd0, low_pixel};\n"
     b"                    end\n"
     b"                    // Resolve a final padded beat's accept/drop result on the\n"
     b"                    // following clock before recording the accepted beat count.\n"
     b"                    line_close_wait <= 1;\n"
     b"                    if (line_abort_pending || beat_dropped) line_abort_pending <= 0;\n"
     b"                    if (capture_line == 0) width_seen <= pixel_x;\n"
     b"                    capture_line <= capture_line + 10'd1;\n"
     b"                end\n"
     b"                pair <= 0; pixel_x <= 0;\n"
     b"                if (vnext >= vde) frame_end_pending <= 1;\n"
     b"            end\n",
     b"            if (capture_pixel) begin\n"
     b"                pixel_x <= pixel_x + 10'd1;\n"
     b"                if (slot_index8) begin\n"
     b"                    case (byte_lane)\n"
     b"                        3'd0: pack_bytes[7:0] <= dac_index;\n"
     b"                        3'd1: pack_bytes[15:8] <= dac_index;\n"
     b"                        3'd2: pack_bytes[23:16] <= dac_index;\n"
     b"                        3'd3: pack_bytes[31:24] <= dac_index;\n"
     b"                        3'd4: pack_bytes[39:32] <= dac_index;\n"
     b"                        3'd5: pack_bytes[47:40] <= dac_index;\n"
     b"                        3'd6: pack_bytes[55:48] <= dac_index;\n"
     b"                        default: begin\n"
     b"                            beat_push <= 1;\n"
     b"                            beat_data <= {dac_index, pack_bytes};\n"
     b"                            pack_bytes <= 56'd0;\n"
     b"                        end\n"
     b"                    endcase\n"
     b"                    byte_lane <= byte_lane + 3'd1;\n"
     b"                end else begin\n"
     b"                    if (pair) begin\n"
     b"                        beat_push <= 1; beat_data <= {pixel_word, low_pixel};\n"
     b"                    end else low_pixel <= pixel_word;\n"
     b"                    pair <= !pair;\n"
     b"                end\n"
     b"            end\n"
     b"            // Pipeline latency: a line's last pixel leaves stage C two dots\n"
     b"            // after its last display dot, well before the line ends.\n"
     b"            if (line_closing && frame_open) begin\n"
     b"                if (line_capturing && (capture_active || line_abort_pending || beat_dropped)) begin\n"
     b"                    if (capture_active && !beat_dropped && (slot_index8 ? (byte_lane != 3'd0) : pair)) begin\n"
     b"                        beat_push <= 1;\n"
     b"                        beat_data <= slot_index8 ? {8'd0, pack_bytes} : {32'd0, low_pixel};\n"
     b"                    end\n"
     b"                    // Resolve a final padded beat's accept/drop result on the\n"
     b"                    // following clock before recording the accepted beat count.\n"
     b"                    line_close_wait <= 1;\n"
     b"                    if (line_abort_pending || beat_dropped) line_abort_pending <= 0;\n"
     b"                    if (capture_line == 0) width_seen <= pixel_x;\n"
     b"                    capture_line <= capture_line + 10'd1;\n"
     b"                end\n"
     b"                pair <= 0; byte_lane <= 0; pack_bytes <= 56'd0; pixel_x <= 0;\n"
     b"                if (vnext >= vde) frame_end_pending <= 1;\n"
     b"            end\n", 1),
    (b"            if (source_sof) begin\n"
     b"                if (begin_capture) begin\n"
     b"                    capture_line <= 0;\n"
     b"                    width_seen <= 0;\n"
     b"                    line_beats <= 0;\n"
     b"                    pair <= 0;\n"
     b"                    pixel_x <= 0;\n"
     b"                    // A buffer that is neither the newest complete one nor\n"
     b"                    // the presenter's; the old writer has fully drained.\n"
     b"                    capture_buffer <= next_capture_buffer;\n"
     b"                    frame_open <= 1;\n"
     b"                    frame_valid <= 1;\n"
     b"                    capture_active <= 1;\n"
     b"                end else capture_active <= 0;\n"
     b"            end\n",
     b"            if (source_sof) begin\n"
     b"                if (midframe_fallback != 6'd0) midframe_fallback <= midframe_fallback - 6'd1;\n"
     b"                if (begin_capture) begin\n"
     b"                    capture_line <= 0;\n"
     b"                    width_seen <= 0;\n"
     b"                    line_beats <= 0;\n"
     b"                    pair <= 0;\n"
     b"                    byte_lane <= 0;\n"
     b"                    pack_bytes <= 56'd0;\n"
     b"                    pixel_x <= 0;\n"
     b"                    // A buffer that is neither the newest complete one nor\n"
     b"                    // the presenter's; the old writer has fully drained.\n"
     b"                    capture_buffer <= next_capture_buffer;\n"
     b"                    slot_index8 <= NATIVE_CAPTURE && compact_index8 && !(vbe && vbe_direct) &&\n"
     b"                                   (midframe_fallback == 6'd0) && index8_pal_ready;\n"
     b"                    sof_black <= vbe ? !vbe_bpp_ok : screen_off;\n"
     b"                    sof_dac_8bit <= dac_8bit;\n"
     b"                    frame_open <= 1;\n"
     b"                    frame_valid <= 1;\n"
     b"                    capture_active <= 1;\n"
     b"                end else capture_active <= 0;\n"
     b"            end\n", 1),
    (b"                // Line l starts at beat 400 l: 512 l - 128 l + 16 l.\n"
     b"                pixel_address <= CAPTURE_BASE + {9'b0, capture_buffer, 18'b0} +\n"
     b"                               {10'b0, write_line, 9'b0} - {12'b0, write_line, 7'b0} + {15'b0, write_line, 4'b0} +\n"
     b"                               {20'b0, write_beat};\n",
     b"                // Line l starts at beat 400 l (BGRX8888) or beat 100 l (INDEX8: 64 l + 32 l + 4 l).\n"
     b"                pixel_address <= CAPTURE_BASE + {9'b0, capture_buffer, 18'b0} +\n"
     b"                               (slot_index8\n"
     b"                                ? ({13'b0, write_line, 6'b0} + {14'b0, write_line, 5'b0} + {17'b0, write_line, 2'b0})\n"
     b"                                : ({10'b0, write_line, 9'b0} - {12'b0, write_line, 7'b0} + {15'b0, write_line, 4'b0})) +\n"
     b"                               {20'b0, write_beat};\n", 1),
    (b"            if (frame_end_pending && writer_idle) begin\n",
     b"            if (frame_end_pending && writer_idle && trailer_ready) begin\n", 1),
    (b"    wire [8:0] burst = line_known ? (line_left > 9'd16 ? 9'd16 : line_left) : 9'd16;\n"
     b"    wire can_burst = !pixel_write && (line_known ? (line_left != 0 && ready_beats >= burst) : ready_beats >= 9'd16);\n",
     b"    wire trailer_want;\n"
     b"    wire [8:0] burst = line_known ? (line_left > 9'd16 ? 9'd16 : line_left) : 9'd16;\n"
     b"    wire can_burst = !pixel_write && !trailer_want && (line_known ? (line_left != 0 && ready_beats >= {1'b0, burst}) : ready_beats >= 10'd16);\n", 1),
    # A BGRX8888 frame fills 128 beats in about 19 us of stalled writes. The
    # same two M20Ks hold 512, which rides out about 98 us.
    (b"    wire [7:0] beat_count;\n", b"    wire [9:0] beat_count;\n", 1),
    (b"    pc386_fifo #(.WIDTH(64), .DEPTH(128)) beats (\n", b"    pc386_fifo #(.WIDTH(64), .DEPTH(512)) beats (\n", 1),
    (b"    wire [8:0] ready_beats = {1'b0, beat_count};\n", b"    wire [9:0] ready_beats = beat_count;\n", 1),
    (b"        localparam [2:0] CLEAR_SLOTS = 0, IDLE = 1, INVALIDATE = 2, STAMP = 3, SIGNATURE = 4, COMMIT = 5;\n"
     b"        reg [2:0] state;\n"
     b"        reg [1:0] slot;\n"
     b"        reg [31:0] token;\n"
     b"        reg [63:0] stamp;\n"
     b"        reg rectangular;\n"
     b"        reg [31:0] crc;\n",
     b"        localparam [3:0] CLEAR_SLOTS = 0, CLEAR_PROG = 1, CLEAR_FMT = 2, CLEAR_BEACON = 3, IDLE = 4,\n"
     b"                         INVALIDATE = 5, INVALIDATE_PROG = 6, PALETTE_LOAD0 = 7, PALETTE_LOAD1 = 8,\n"
     b"                         PALETTE_WRITE = 9, FORMAT = 10, PROGRESS = 11, BEACON = 12,\n"
     b"                         STAMP = 13, SIGNATURE = 14, COMMIT = 15;\n"
     b"        reg [3:0] state;\n"
     b"        reg [1:0] slot;\n"
     b"        reg [31:0] token;\n"
     b"        reg [63:0] stamp;\n"
     b"        reg rectangular;\n"
     b"        reg [31:0] crc;\n"
     b"        reg [9:0] progress_line;\n"
     b"        reg beacon_pending;\n"
     b"        reg [31:0] beacon_latched;\n"
     b"        reg [6:0] pal_beat;\n"
     b"        reg [31:0] pal_lo_word;\n"
     b"        wire [7:0] pal_read_idx = (state == PALETTE_LOAD0) ? {pal_beat, 1'b0} : {pal_beat, 1'b1};\n"
     b"        reg dac_dirty, sync_busy, sync_wr_valid;\n"
     b"        reg [7:0] sync_idx, sync_wr_idx;\n"
     b"        assign index8_pal_ready = !dac_dirty && !sync_busy && !sync_wr_valid && !dac_write;\n"
     b"        wire [23:0] dac_cap_rgb, dac_snap_rgb, dac_crc_rgb;\n"
     b"        pc386_ram #(.WIDTH(24), .DEPTH(256)) dac_cap (\n"
     b"            .clk(clk), .write(dac_write), .waddress(dac_write_index), .wdata(dac_write_data),\n"
     b"            .wbyteenable(1'b1), .read(1'b1), .raddress(sync_idx), .rdata(dac_cap_rgb)\n"
     b"        );\n"
     b"        pc386_ram #(.WIDTH(24), .DEPTH(256)) dac_snap (\n"
     b"            .clk(clk), .write(sync_wr_valid), .waddress(sync_wr_idx), .wdata(dac_cap_rgb),\n"
     b"            .wbyteenable(1'b1), .read(1'b1), .raddress(pal_read_idx), .rdata(dac_snap_rgb)\n"
     b"        );\n"
     b"        pc386_ram #(.WIDTH(24), .DEPTH(256)) dac_crc (\n"
     b"            .clk(clk), .write(sync_wr_valid), .waddress(sync_wr_idx), .wdata(dac_cap_rgb),\n"
     b"            .wbyteenable(1'b1), .read(1'b1), .raddress(dac_index), .rdata(dac_crc_rgb)\n"
     b"        );\n"
     b"        wire [31:0] pal_word = sof_black ? 32'd0 : sof_dac_8bit ? {8'd0, dac_snap_rgb} :\n"
     b"                               {8'd0, widen(dac_snap_rgb[23:18]), widen(dac_snap_rgb[15:10]), widen(dac_snap_rgb[7:2])};\n"
     b"        wire [31:0] fmt_magic = slot_index8 ? 32'h31495646 : 32'h31435646;\n"
     b"        wire [9:0] vde_clamped = vde > 11'd600 ? 10'd600 : vde[9:0];\n"
     b"        wire progress_due = frame_open && !frame_end_pending && width_seen != 10'd0 &&\n"
     b"                            ((progress_line == 10'd0 && write_line >= 10'd1) ||\n"
     b"                             (write_line >= progress_line + 10'd16));\n"
     b"        assign trailer_want = progress_due || (beacon_pending && !frame_end_pending);\n"
     b"        // A source start-of-frame may begin capture while a 1-beat BEACON write is in flight;\n"
     b"        // the trailer then goes straight to INVALIDATE when that write completes.\n"
     b"        reg sof_invalidate;\n"
     b"        assign trailer_sof_ok = state == IDLE || state == BEACON;\n", 1),
    (b"        wire [31:0] crc_input = crc ^ pixel_word;\n",
     b"        wire [31:0] index8_crc_word = sof_black ? 32'd0 : sof_dac_8bit ? {8'd0, dac_crc_rgb} :\n"
     b"                                      {8'd0, widen(dac_crc_rgb[23:18]), widen(dac_crc_rgb[15:10]), widen(dac_crc_rgb[7:2])};\n"
     b"        wire [31:0] crc_input = crc ^ (slot_index8 ? index8_crc_word : pixel_word);\n", 1),
    (b"        assign trailer_ready = state == IDLE;\n"
     b"        assign pixel_waitrequest = !trailer_ready || cap_waitrequest;\n"
     b"        assign cap_write = trailer_ready ? pixel_write : !reset;\n"
     b"        assign cap_burstcount = trailer_ready ? pixel_burstcount : 8'd1;\n"
     b"        wire [28:0] address = TRAILER + {9'b0, slot, 18'b0};\n"
     b"        assign cap_address = trailer_ready ? pixel_address :\n"
     b"                             state == STAMP ? address + 29'd1 :\n"
     b"                             state == SIGNATURE ? address + 29'd2 : address;\n"
     b"        assign cap_writedata = trailer_ready ? beat_head :\n"
     b"                               state == STAMP ? stamp :\n"
     b"                               state == SIGNATURE ? {~crc, 32'h31435646} :\n"
     b"                               state == COMMIT ? {6'b0, frame_height, 6'b0, frame_width, token} : 64'b0;\n"
     b"\n"
     b"        always @(posedge clk) begin\n"
     b"            if (reset) begin\n"
     b"                state <= CLEAR_SLOTS;\n"
     b"                slot <= 0;\n"
     b"                stamp <= 0;\n"
     b"                rectangular <= 0;\n"
     b"                crc <= 32'hffffffff;\n"
     b"            end else begin\n"
     b"                if (begin_capture) begin\n"
     b"                    slot <= next_capture_buffer;\n"
     b"                    token <= token == 32'hffffffff ? 32'd1 : token + 32'd1;\n"
     b"                    stamp <= system_clocks;\n"
     b"                    crc <= 32'hffffffff;\n"
     b"                    rectangular <= 1;\n"
     b"                end else if (capture_pixel) crc <= next_crc;\n"
     b"                if (line_closing && frame_open && capture_line != 0 && line_capturing && pixel_x != width_seen)\n"
     b"                    rectangular <= 0;\n"
     b"                case (state)\n"
     b"                    CLEAR_SLOTS: if (!cap_waitrequest) begin\n"
     b"                        if (slot == 2) state <= IDLE;\n"
     b"                        else slot <= slot + 2'd1;\n"
     b"                    end\n"
     b"                    IDLE: if (begin_capture) state <= INVALIDATE;\n"
     b"                          else if (frame_end_pending && writer_idle && frame_valid && rectangular &&\n"
     b"                                   width_seen != 0 && capture_line != 0) state <= STAMP;\n"
     b"                    INVALIDATE: if (!cap_waitrequest) state <= IDLE;\n"
     b"                    STAMP: if (!cap_waitrequest) state <= SIGNATURE;\n"
     b"                    SIGNATURE: if (!cap_waitrequest) state <= COMMIT;\n"
     b"                    COMMIT: if (!cap_waitrequest) state <= IDLE;\n"
     b"                    default: state <= CLEAR_SLOTS;\n"
     b"                endcase\n"
     b"            end\n"
     b"        end\n"
     b"    end else begin: hdmi_capture_only\n",
     b"        wire state_writes_bus = (state != IDLE && state != PALETTE_LOAD0 && state != PALETTE_LOAD1);\n"
     b"        assign trailer_ready = state == IDLE;\n"
     b"        assign pixel_waitrequest = !trailer_ready || cap_waitrequest;\n"
     b"        assign cap_write = trailer_ready ? pixel_write : (!reset && state_writes_bus);\n"
     b"        assign cap_burstcount = trailer_ready ? pixel_burstcount : 8'd1;\n"
     b"        wire [28:0] slot_base_beat = CAPTURE_BASE + {9'b0, slot, 18'b0};\n"
     b"        wire [28:0] address = TRAILER + {9'b0, slot, 18'b0};\n"
     b"        assign cap_address = trailer_ready ? pixel_address :\n"
     b"                             (state == CLEAR_BEACON || state == BEACON) ? TRAILER + 29'd4 :\n"
     b"                             (state == CLEAR_PROG || state == INVALIDATE_PROG || state == PROGRESS) ? address + 29'd3 :\n"
     b"                             (state == CLEAR_FMT || state == FORMAT) ? address + 29'd5 :\n"
     b"                             state == PALETTE_WRITE ? slot_base_beat + 29'h3ff00 + {22'b0, pal_beat} :\n"
     b"                             state == STAMP ? address + 29'd1 :\n"
     b"                             state == SIGNATURE ? address + 29'd2 : address;\n"
     b"        assign cap_writedata = trailer_ready ? beat_head :\n"
     b"                               state == PALETTE_WRITE ? {pal_word, pal_lo_word} :\n"
     b"                               state == FORMAT ? {fmt_magic, token} :\n"
     b"                               state == PROGRESS ? {1'b1, frame_valid, vde_clamped, width_seen, write_line, token} :\n"
     b"                               state == BEACON ? {32'h52415354, beacon_latched} :\n"
     b"                               state == STAMP ? stamp :\n"
     b"                               state == SIGNATURE ? {~crc, fmt_magic} :\n"
     b"                               state == COMMIT ? {6'b0, frame_height, 6'b0, frame_width, token} : 64'b0;\n"
     b"\n"
     b"        always @(posedge clk) begin\n"
     b"            if (reset) begin\n"
     b"                state <= CLEAR_SLOTS;\n"
     b"                slot <= 0;\n"
     b"                stamp <= 0;\n"
     b"                rectangular <= 0;\n"
     b"                crc <= 32'hffffffff;\n"
     b"                progress_line <= 10'd0;\n"
     b"                beacon_pending <= 1'b0;\n"
     b"                beacon_latched <= 32'd0;\n"
     b"                sof_invalidate <= 1'b0;\n"
     b"                dac_dirty <= 1'b1;\n"
     b"                sync_busy <= 1'b0;\n"
     b"                sync_wr_valid <= 1'b0;\n"
     b"                sync_idx <= 8'd0;\n"
     b"                sync_wr_idx <= 8'd0;\n"
     b"                pal_beat <= 7'd0;\n"
     b"                pal_lo_word <= 32'd0;\n"
     b"            end else begin\n"
     b"                sync_wr_valid <= 1'b0;\n"
     b"                if (sync_busy) begin\n"
     b"                    sync_wr_valid <= 1'b1;\n"
     b"                    sync_wr_idx <= sync_idx;\n"
     b"                    if (sync_idx == 8'd255) sync_busy <= 1'b0;\n"
     b"                    else sync_idx <= sync_idx + 8'd1;\n"
     b"                end else if (!(frame_open && slot_index8) && !frame_end_pending && !begin_capture &&\n"
     b"                             dac_dirty && !sync_wr_valid) begin\n"
     b"                    sync_busy <= 1'b1;\n"
     b"                    sync_idx <= 8'd0;\n"
     b"                    dac_dirty <= 1'b0;\n"
     b"                end\n"
     b"                if (dac_write) dac_dirty <= 1'b1;\n"
     b"                if (beacon_valid) begin\n"
     b"                    beacon_pending <= 1'b1;\n"
     b"                    beacon_latched <= beacon_word;\n"
     b"                end else if (state == BEACON && !cap_waitrequest) begin\n"
     b"                    beacon_pending <= 1'b0;\n"
     b"                end\n"
     b"                if (begin_capture) begin\n"
     b"                    slot <= next_capture_buffer;\n"
     b"                    token <= token == 32'hffffffff ? 32'd1 : token + 32'd1;\n"
     b"                    stamp <= system_clocks;\n"
     b"                    crc <= 32'hffffffff;\n"
     b"                    rectangular <= 1;\n"
     b"                    progress_line <= 10'd0;\n"
     b"                end else if (capture_pixel) crc <= next_crc;\n"
     b"                if (line_closing && frame_open && capture_line != 0 && line_capturing && pixel_x != width_seen)\n"
     b"                    rectangular <= 0;\n"
     b"                case (state)\n"
     b"                    CLEAR_SLOTS: if (!cap_waitrequest) state <= CLEAR_PROG;\n"
     b"                    CLEAR_PROG: if (!cap_waitrequest) state <= CLEAR_FMT;\n"
     b"                    CLEAR_FMT: if (!cap_waitrequest) begin\n"
     b"                        if (slot == 2) begin slot <= 0; state <= CLEAR_BEACON; end\n"
     b"                        else begin slot <= slot + 2'd1; state <= CLEAR_SLOTS; end\n"
     b"                    end\n"
     b"                    CLEAR_BEACON: if (!cap_waitrequest) state <= IDLE;\n"
     b"                    IDLE: if (begin_capture) state <= INVALIDATE;\n"
     b"                          else if (frame_end_pending && writer_idle && frame_valid && rectangular &&\n"
     b"                                   width_seen != 0 && capture_line != 0) state <= STAMP;\n"
     b"                          else if (progress_due && !pixel_write) state <= PROGRESS;\n"
     b"                          else if (beacon_pending && !pixel_write && !frame_end_pending && !source_sof) state <= BEACON;\n"
     b"                    INVALIDATE: if (!cap_waitrequest) state <= INVALIDATE_PROG;\n"
     b"                    INVALIDATE_PROG: if (!cap_waitrequest) begin\n"
     b"                        if (slot_index8) begin pal_beat <= 7'd0; state <= PALETTE_LOAD0; end\n"
     b"                        else state <= FORMAT;\n"
     b"                    end\n"
     b"                    PALETTE_LOAD0: state <= PALETTE_LOAD1;\n"
     b"                    PALETTE_LOAD1: begin pal_lo_word <= pal_word; state <= PALETTE_WRITE; end\n"
     b"                    PALETTE_WRITE: if (!cap_waitrequest) begin\n"
     b"                        if (pal_beat == 7'd127) state <= FORMAT;\n"
     b"                        else begin pal_beat <= pal_beat + 7'd1; state <= PALETTE_LOAD0; end\n"
     b"                    end\n"
     b"                    FORMAT: if (!cap_waitrequest) state <= IDLE;\n"
     b"                    PROGRESS: if (!cap_waitrequest) begin progress_line <= write_line; state <= IDLE; end\n"
     b"                    BEACON: begin\n"
     b"                        if (begin_capture) sof_invalidate <= 1'b1;\n"
     b"                        if (!cap_waitrequest) begin\n"
     b"                            state <= (sof_invalidate || begin_capture) ? INVALIDATE : IDLE;\n"
     b"                            sof_invalidate <= 1'b0;\n"
     b"                        end\n"
     b"                    end\n"
     b"                    STAMP: if (!cap_waitrequest) state <= SIGNATURE;\n"
     b"                    SIGNATURE: if (!cap_waitrequest) state <= COMMIT;\n"
     b"                    COMMIT: if (!cap_waitrequest) state <= IDLE;\n"
     b"                    default: state <= CLEAR_SLOTS;\n"
     b"                endcase\n"
     b"            end\n"
     b"        end\n"
     b"    end else begin: hdmi_capture_only\n"
     b"        wire unused_beacon = ^{compact_index8, beacon_valid, beacon_word, sof_dac_8bit};\n"
     b"        assign index8_pal_ready = 1'b0;\n"
     b"        assign trailer_want = 1'b0;\n"
     b"        assign trailer_sof_ok = 1'b1;\n", 1),
)


def retarget_vga_scanout(source: bytes) -> tuple[bytes, dict]:
    """pc386_vga_scanout with DE25 stripe progress watermarks (TRAILER+3) and raster beacon (TRAILER+4)."""
    if sha(source) != VGA_SCANOUT_UPSTREAM_SHA256:
        raise ValueError("pc386_vga_scanout upstream changed; review trailer derivations")
    return _apply_replacements(source, VGA_SCANOUT_EDITS, "DE25 pc386 VGA scanout")
