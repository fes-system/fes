// SPDX-License-Identifier: GPL-3.0-or-later
// The CD-i player for a board: cdi_machine with its memories in one SDRAM
// (cdi_memory) and the board-level devices it has no part for answered
// here. Board-neutral: a board's shell owns the clocks, the SDRAM
// controller and its PHY, loading the ROM, the disc, the pointer, and turning
// the picture and sound into what its display and audio take.
//
// Clocks: `clk` is the machine's (30 MHz for a PAL player), `mem_clk` the
// SDRAM controller's, a whole multiple of it from the same PLL with their
// rising edges together (90 MHz). The machine is held in reset while
// `reset` is up or the controller is not ready.
//
// The board's devices: the CD and audio block, the slave and the clock and
// non-volatile RAM are in the machine. The rest of h300000-h3FFFFF reads
// zero. Nothing answers an address at or above h800000 with the slot below
// empty, so the MCD212's watchdog ends it in a bus error. CHOICE:
// nothing answers the MCD212's CSIO (h4FFC00-h4FFFDF), as no device there is
// known on the CDI 490; its watchdog ends such a cycle.
//
// The digital-video slot. With `slot_fitted` low it is empty and the
// player is as before. With it high, a board in it (the CDI 490's FMV board)
// answers every processor cycle at or above h800000 through slot_*, held
// until slot_ack (slot_err, with slot_ack, ends it in a bus error; slot_err
// alone does nothing), and the level 4
// interrupt acknowledge (`slot_iack`), whose vector is the low byte of
// slot_rdata. It drives IN4N (`slot_irq`) and the 68070's DMA channel 2:
// `slot_dreq` is REQ2N's request and `slot_done` DONEN; `slot_dack` is
// ACK2N, and a memory-to-device operand is on `slot_ddata` while
// `slot_dack` and `slot_dtc` are both up. `slot_dlast` is up for a
// channel's last operand. When channel 2 reads the board's own memory,
// `slot_dtc` is up only in the clock the board acknowledges that read, and
// `slot_ddata` is then the board's own `slot_rdata`: a board must take the
// operand there, and must not make `slot_ack` wait on `slot_dtc`.
// CHOICE: RDYN stays low, as for the CD block. `slot_reset` is up whenever
// the processor is held in reset, by `reset`, by the SDRAM not yet ready or
// by the slave's reset of the player.
//
// The clock and calendar is given a pulse each CLOCK_HZ clocks; 0 stops it.
module cdi_core #(
    parameter int CLOCK_HZ = 30000000,
    parameter int CD_FRAME_CLOCKS = 400000     // a 75th of a second in clocks
) (
    input  logic        clk,
    input  logic        mem_clk,
    input  logic        reset,

    // Loading the system ROM (halfwords h00000-h3FFFF) and the FMV board's
    // (from h40000), while `reset` is up.
    input  logic        load_valid,
    input  logic [19:0] load_addr,             // halfwords
    input  logic [15:0] load_data,
    output logic        load_ready,

    // The SDRAM controller (fes_sdram, BURST 1), on mem_clk.
    input  logic        mem_ready,
    output logic        req_valid,
    input  logic        req_ready,
    output logic        req_write,
    output logic [25:0] req_addr,
    output logic [15:0] req_wdata,
    output logic [1:0]  req_be,
    input  logic        rd_valid,
    input  logic [15:0] rd_data,
    output logic        refresh_allow,
    input  logic [3:0]  refresh_owed,

    input  logic        pal,
    input  logic [31:0] pointer_x, pointer_y,
    input  logic [3:0]  pointer_buttons,
    input  logic [1:0]  pointer_offscreen,
    input  logic [1:0]  pointer_relative, pointer_move,
    input  logic signed [31:0] pointer_dx, pointer_dy,
    input  logic        disc_present,
    input  logic [19:0] disc_frames,
    input  logic [23:0] disc_leadout,
    output logic        media_req,
    output logic [19:0] media_frame,
    input  logic        media_valid,
    input  logic [7:0]  media_data,
    output logic        tray_open,

    output logic [7:0]  red, green, blue,
    output logic        hsync, vsync, hblank, vblank,
    output logic        ext_video,         // the MCD212's VSD: the slot's picture shows here
    output logic        pixel_ce,
    output logic        audio_ce,
    output logic signed [15:0] audio_left, audio_right,

    input  logic        slot_fitted,
    output logic        slot_reset,
    output logic        slot_req, slot_iack, slot_we, slot_word,
    output logic [23:0] slot_addr,
    output logic [15:0] slot_wdata,
    input  logic        slot_ack, slot_err,
    input  logic [15:0] slot_rdata,
    input  logic        slot_irq, slot_dreq, slot_done,
    output logic        slot_dack, slot_dtc, slot_dlast,
    output logic [15:0] slot_ddata,

    // The FMV board's memories, in its region of the SDRAM (cdi_memory's
    // board port, for cdi_fmv_memory); tie brd_valid low with no board.
    input  logic        brd_valid,
    output logic        brd_ready,
    input  logic        brd_we,
    input  logic [21:0] brd_addr,
    input  logic [1:0]  brd_be,
    input  logic [15:0] brd_wdata,
    output logic        brd_rvalid,
    output logic [15:0] brd_rdata,

    // What went wrong, until reset: a channel's words late (the picture may
    // be wrong), the MCD212's queue overrun. ram_wait and rom_wait: the
    // processor waits for a word this clock.
    output logic        ram_late, queue_full,
    output logic        ram_wait, rom_wait,
    output logic        halted, stopped
);
    wire machine_reset = reset || !mem_ready;

    logic        ram_req, ram_bank, ram_we, ram_word, ram_ack, ram_rvalid, ram_refresh, ram_soon, ram_near, ram_channel;
    logic [20:0] ram_addr;
    logic [2:0]  ram_count;
    logic [15:0] ram_rdata, rom_rdata, bus_wdata;
    logic        rom_cs, rom_ready, bus_req, bus_we, bus_word, board_cs;
    logic [19:0] rom_addr;
    logic [31:0] bus_addr;
    logic [2:0]  bus_fc;
    logic        scl_low, sda_low;

    // A pulse each second for the clock.
    logic [31:0] second_count = 32'd0;
    wire second = CLOCK_HZ != 0 && second_count == 32'(CLOCK_HZ - 1);
    always_ff @(posedge clk)
        if (machine_reset || second) second_count <= 32'd0;
        else second_count <= second_count + 32'd1;

    // Outside the machine's devices: the board's block, and the slot.
    wire acknowledge = bus_fc == 3'd7;
    assign slot_req = slot_fitted && bus_req &&
                      (acknowledge ? bus_addr[3:1] == 3'd4 : bus_addr >= 32'h00800000);
    assign slot_iack = acknowledge;
    assign slot_we = bus_we;
    assign slot_word = bus_word;
    assign slot_addr = bus_addr[23:0];
    assign slot_wdata = bus_wdata;
    wire ext_ack = bus_req && board_cs || slot_req && slot_ack;
    wire ext_err = slot_req && slot_err;

    /* verilator lint_off PINCONNECTEMPTY */
    cdi_machine #(.CD_FRAME_CLOCKS(CD_FRAME_CLOCKS)) machine (
        .clk, .reset(machine_reset),
        .ram_req, .ram_bank, .ram_addr, .ram_count, .ram_we, .ram_word, .ram_ack, .ram_rvalid, .ram_rdata,
        .ram_late, .ram_wait, .ram_refresh, .ram_soon, .ram_near, .ram_channel,
        .rom_cs, .rom_addr, .rom_rdata, .rom_ready, .rom_wait,
        .io_cs(), .io_ack(1'b0), .io_rdata(16'h0000),
        .bank1(1'b1), .bank2(1'b1),
        .bus_req, .bus_we, .bus_word, .bus_addr, .bus_wdata, .bus_fc, .bus_dma(),
        .ext_ack, .ext_err, .ext_rdata(slot_req ? slot_rdata : 16'h0000), .ext_avec(1'b0),
        .board_cs, .ciap_cs(), .nvram_cs(), .slave_cs(),
        .second,
        .in4_n(!(slot_fitted && slot_irq)), .in5_n(1'b1), .nmi_n(1'b1),
        .pal,
        .pointer_x, .pointer_y, .pointer_buttons, .pointer_offscreen,
        .pointer_relative, .pointer_move, .pointer_dx, .pointer_dy,
        .disc_present, .disc_frames, .disc_leadout,
        .media_req, .media_frame, .media_valid, .media_data, .tray_open,
        .audio_ce, .audio_left, .audio_right,
        .uart_tick(1'b1), .i2c_tick(1'b1),
        .t1_in(1'b0), .t2_in(1'b0), .t1_out(), .t2_out(), .t1_oe(), .t2_oe(),
        .rxd(1'b1), .cts_n(1'b0), .txd(),
        .scl_in(!scl_low), .sda_in(!sda_low), .scl_low, .sda_low,
        .req2_n(!(slot_fitted && slot_dreq)), .rdy_n(1'b0), .done_n(!(slot_fitted && slot_done)),
        .ack1(), .ack2(slot_dack), .dtc(slot_dtc), .done_low(slot_dlast), .dma_rdata(slot_ddata),
        .video_irq(), .da(), .pa(),
        .instr1_valid(), .instr2_valid(), .instr1(), .instr2(), .instr1_dca(), .instr2_dca(),
        .red, .green, .blue, .hsync, .vsync, .hblank, .vblank, .ext_video, .pixel_ce,
        .player_reset(slot_reset), .halted, .stopped
    );
    /* verilator lint_on PINCONNECTEMPTY */

    cdi_memory memory (
        .clk, .mem_clk, .reset(machine_reset),
        .ram_req, .ram_bank, .ram_addr, .ram_count, .ram_we, .ram_word, .ram_wdata(bus_wdata),
        .ram_ack, .ram_rvalid, .ram_rdata, .ram_refresh, .ram_soon, .ram_near, .ram_channel,
        .rom_cs, .rom_addr, .bus_req, .bus_we, .bus_word, .rom_rdata, .rom_ready,
        .load_valid, .load_addr, .load_data, .load_ready,
        .queue_full,
        .brd_valid, .brd_ready, .brd_we, .brd_addr, .brd_be, .brd_wdata, .brd_rvalid, .brd_rdata,
        .mem_ready, .req_valid, .req_ready, .req_write, .req_addr, .req_wdata, .req_be,
        .rd_valid, .rd_data, .refresh_allow, .refresh_owed
    );
endmodule
