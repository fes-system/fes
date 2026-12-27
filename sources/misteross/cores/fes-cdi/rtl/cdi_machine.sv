// SPDX-License-Identifier: GPL-3.0-or-later
// A CD-i player's processor and system controller: the SCC68070 and the
// MCD212, with the memories and the board's devices outside. The board is
// the Philips CDI 490's, as far as its system ROM and the documents show
// it. See ../README.md for what is and is not here, and for the sources.
//
// The board's devices are at h300000 (CD and audio), h310000 (the slave
// processor) and h320000 (the clock and non-volatile RAM): the port
// addresses in the system ROM's device descriptors. That is inside the
// MCD212's DRAM range, so the board's decoder must deselect the MCD212
// there.
// The clock and non-volatile RAM is here: an M48T08 on the upper data
// byte, so its bytes are at the even addresses of h320000-h32FFFF and
// repeat every h4000. The ROM's driver reads and writes it so, and looks
// for the repeat at h324010. An odd byte address there is not answered.
// CHOICE: the part is the M48T08 of the CDI 210's parts list; the 490's
// own is not documented. A word read's lower byte is ones.
// The slave processor is cdi_slave: an MC68HC05i8's M68000 interface on the
// lower data byte, RS4-RS1 on A4-A1, so its registers are the odd addresses
// h310001-h31001F, and a stand-in for its program. Its interrupt is IN2N,
// answered with an autovector, as the ROM's vector 26 says. Its channel D
// goes to cdi_drive, a stand-in for the drive, which sends its frames to
// the MCD221. The MCD221's interrupt is INT2N and its DMA request REQ1N, as
// the ROM programs them (level 4 for INT2, DMA channel 1); the disc is on
// the `disc_*` and `media_*` ports.
// CHOICE: it answers at every odd address and every word of
// h310000-h31FFFF.
// `board_cs` is the rest of the block, for devices outside.
// CHOICE: it does so for all of h300000-h3FFFFF. The decoder's equations
// are not published; the CDI 210's decoder works on A23-A15.
//
// The MCD212's INT drives INT1N: the ROM's video driver sets INT1's level
// in LIR, and its CD driver sets INT2's. INT2N, the slave's IN2N and the
// digital-video slot's IN4N are ports.
//
// CHOICE: the MCD212 is selected for everything else below h800000, and
// everything above is the `ext_*` ports'.
//
// The slave's reset request resets the player as `reset` does, for 16
// clocks, all but the DRAM and the non-volatile RAM, which keep their
// contents. `player_reset` is that reset and `reset` together, for a board
// in the digital-video slot. CHOICE: how long the real reset lasts is not known; 16 clocks
// is more than any part here needs.
//
// CHOICE: the processor's RESET instruction does not reset the MCD212. An
// interrupt acknowledge cycle is kept from the MCD212, so its watchdog does
// not end one that nothing answers.
module cdi_machine #(
    parameter int CD_FRAME_CLOCKS = 400000 // a 75th of a second in clocks
) (
    input  logic        clk,
    input  logic        reset,

    // The DRAM: 16 bits wide, in two banks, in the MCD212's slots (see
    // cdi_mcd212): a request of up to four words, its words in order.
    output logic        ram_req,
    output logic        ram_bank,
    output logic [20:0] ram_addr,
    output logic [2:0]  ram_count,
    output logic        ram_we, ram_word,  // not bus_we and bus_word: the MCD212 reads the DRAM for itself too
    input  logic        ram_ack,
    input  logic        ram_rvalid,
    input  logic [15:0] ram_rdata,
    output logic        ram_late,          // a channel slot's words came late: the picture may be wrong
    output logic        ram_wait,          // the processor waits for a late word this clock
    output logic        ram_refresh,       // the memory may start a refresh now
    output logic        ram_soon,          // a channel slot may start within four clocks
    output logic        ram_near,          // a channel slot may start within eight clocks
    output logic        ram_channel,       // or one is asking for its words
    output logic        rom_cs,
    output logic [19:0] rom_addr,
    input  logic [15:0] rom_rdata,
    input  logic        rom_ready,         // the word read is on rom_rdata
    output logic        rom_wait,          // the processor waits for a ROM word this clock
    output logic        io_cs,
    input  logic        io_ack,
    input  logic [15:0] io_rdata,
    input  logic        bank1, bank2,

    // The processor's bus, for the memories and devices above.
    output logic        bus_req,
    output logic        bus_we,
    output logic        bus_word,
    output logic [31:0] bus_addr,
    output logic [15:0] bus_wdata,
    output logic [2:0]  bus_fc,
    output logic        bus_dma,
    input  logic        ext_ack,           // a device outside the MCD212's selects answers
    input  logic        ext_err,
    input  logic [15:0] ext_rdata,
    input  logic        ext_avec,
    output logic        board_cs,          // h300000-h3FFFFF less the three below: answered through ext_*
    output logic        ciap_cs,
    output logic        nvram_cs,
    output logic        slave_cs,
    input  logic        second,            // one clk each second, for the clock

    input  logic        in4_n, in5_n, nmi_n,

    input  logic        pal,               // the player's video standard, as the slave reports it
    // Two pointers, as cdi_slave has them: absolute, as fes.pointer.absolute gives them, or relative.
    input  logic [31:0] pointer_x, pointer_y,
    input  logic [3:0]  pointer_buttons,
    input  logic [1:0]  pointer_offscreen,
    input  logic [1:0]  pointer_relative, pointer_move,
    input  logic signed [31:0] pointer_dx, pointer_dy,
    // The disc: one data track of `disc_frames` frames from 00:02:00, its
    // lead-out's time in BCD, and each frame's 2352 bytes when asked for.
    input  logic        disc_present,
    input  logic [19:0] disc_frames,
    input  logic [23:0] disc_leadout,
    output logic        media_req,
    output logic [19:0] media_frame,
    input  logic        media_valid,
    input  logic [7:0]  media_data,
    output logic        tray_open,

    // Sound from the MCD221: a stereo sample each time `audio_ce` is high, 37.8 kHz.
    output logic        audio_ce,
    output logic signed [15:0] audio_left, audio_right,

    input  logic        uart_tick, i2c_tick,
    input  logic        t1_in, t2_in,
    output logic        t1_out, t2_out, t1_oe, t2_oe,
    input  logic        rxd, cts_n,
    output logic        txd,
    input  logic        scl_in, sda_in,
    output logic        scl_low, sda_low,
    input  logic        req2_n, rdy_n, done_n,
    output logic        ack1, ack2, dtc, done_low,
    output logic [15:0] dma_rdata,         // the bus's read data: a memory-to-device operand when dtc is up

    output logic        video_irq,
    output logic        da, pa,
    // Every instruction the MCD212's ICA and DCA controllers carry out.
    output logic        instr1_valid, instr2_valid,
    output logic [31:0] instr1, instr2,
    output logic        instr1_dca, instr2_dca,
    // The picture: one line behind `da`, a `pixel_ce` for each double-resolution pixel.
    output logic [7:0]  red, green, blue,
    output logic        hsync, vsync, hblank, vblank,
    output logic        ext_video,         // the MCD212's VSD: the slot's picture shows here
    output logic        pixel_ce,
    output logic        player_reset,
    output logic        halted, stopped
);
    logic       reset_request;
    logic [4:0] reset_left;                // clocks of the slave's reset still to come
    assign player_reset = reset || reset_left != 5'd0;
    always_ff @(posedge clk)
        if (reset) reset_left <= 5'd0;
        else if (reset_request) reset_left <= 5'd16;
        else if (reset_left != 5'd0) reset_left <= reset_left - 5'd1;

    logic        bus_ack, bus_err, video_ack, video_err;
    logic [15:0] bus_rdata, video_rdata;
    wire acknowledge = bus_fc == 3'b111;
    wire block = !acknowledge && bus_addr[31:20] == 12'h003;
    assign board_cs = block && bus_addr[19:16] > 4'h2;
    assign ciap_cs = block && bus_addr[19:16] == 4'h0;
    logic        ciap_ack;
    logic [15:0] ciap_rdata;
    logic        ciap_irq, ciap_req, rx_valid, rx_q, rx_end;
    logic [15:0] ciap_dma;
    logic [7:0]  rx_data;
    cdi_mcd221 #(.FRAME_CLOCKS(CD_FRAME_CLOCKS)) ciap (
        .clk, .reset(player_reset), .cs(bus_req && ciap_cs), .we(bus_we), .addr(bus_addr[13:1]), .wdata(bus_wdata),
        .ack(ciap_ack), .rdata(ciap_rdata), .irq(ciap_irq),
        .dma_req(ciap_req), .dma_ack(ack1), .dma_dtc(dtc), .dma_done(done_low), .dma_wdata(ciap_dma), .dma_rdata(bus_rdata),
        .rx_valid, .rx_q, .rx_data, .rx_end, .audio_ce, .audio_left, .audio_right
    );
    logic       drive_send, drive_sent, drive_ready, drive_take;
    logic [7:0] drive_wdata, drive_rdata;
    cdi_drive #(.FRAME_CLOCKS(CD_FRAME_CLOCKS)) drive (
        .clk, .reset(player_reset), .send(drive_send), .wdata(drive_wdata), .sent(drive_sent), .ready(drive_ready),
        .rdata(drive_rdata), .take(drive_take), .rx_valid, .rx_q, .rx_data, .rx_end,
        .disc_present, .disc_frames, .disc_leadout, .media_req, .media_frame, .media_valid, .media_data, .tray_open
    );
    assign nvram_cs = block && bus_addr[19:16] == 4'h2 && (bus_word || !bus_addr[0]);
    assign slave_cs = block && bus_addr[19:16] == 4'h1 && (bus_word || bus_addr[0]);
    logic       slave_ack, slave_irq;
    logic [7:0] slave_host_rdata;
    cdi_slave slave (
        .clk, .reset(player_reset), .cs(bus_req && slave_cs), .we(bus_we), .rs(bus_addr[4:1]), .wdata(bus_wdata[7:0]),
        .ack(slave_ack), .rdata(slave_host_rdata), .irq(slave_irq),
        .pal, .pointer_x, .pointer_y, .pointer_buttons, .pointer_offscreen,
        .pointer_relative, .pointer_move, .pointer_dx, .pointer_dy,
        .drive_send, .drive_wdata, .drive_sent, .drive_ready, .drive_rdata, .drive_take,
        .reset_request
    );
    // IACK2N goes to AVN: the level 2 acknowledge is answered with an autovector.
    wire iack2 = bus_req && acknowledge && bus_addr[3:1] == 3'd2;
    logic       nvram_ack;
    logic [7:0] nvram_rdata;
    cdi_m48t08 nvram (
        .clk, .second, .cs(bus_req && nvram_cs), .we(bus_we), .addr(bus_addr[13:1]),
        .wdata(bus_word ? bus_wdata[15:8] : bus_wdata[7:0]), .ack(nvram_ack), .rdata(nvram_rdata)
    );
    wire video_cs = !acknowledge && bus_addr[31:23] == 9'd0 && !block;

    // verilator lint_off PINCONNECTEMPTY
    fes_68070 cpu (
        .clk, .reset(player_reset),
        .bus_req, .bus_we, .bus_word, .bus_addr, .bus_wdata, .bus_fc, .bus_lock(), .bus_dma,
        .bus_ack, .bus_err, .bus_rdata, .bus_avec(ext_avec || iack2),
        .in2_n(!slave_irq), .in4_n, .in5_n, .nmi_n, .int1_n(!video_irq), .int2_n(!ciap_irq),
        .timer_tick(timer_count == 8'd191), .uart_tick, .i2c_tick, .t1_in, .t2_in, .t1_out, .t2_out, .t1_oe, .t2_oe,
        .rxd, .cts_n, .txd, .scl_in, .sda_in, .scl_low, .sda_low,
        .req1_n(!ciap_req), .req2_n, .rdy_n, .done_n, .dma_wdata(ciap_dma), .ack1, .ack2, .dtc, .done_low,
        .reset_out(), .halted, .stopped, .boundary(), .fault()
    );

    // The 68070's timer counts periods of 96 of its clocks, and its clock is
    // half of this one. The CDI 490's timer driver agrees: its reload values
    // for a 10 ms tick, hFA4E, hF9E6 and hF9DB, are 1458, 1562 and 1573
    // periods, which at 192 clocks each are 10 ms of 28, 30 and 30.2097 MHz.
    logic [7:0] timer_count;
    always_ff @(posedge clk) timer_count <= player_reset || timer_count == 8'd191 ? 8'd0 : timer_count + 8'd1;

    cdi_mcd212 video (
        .clk, .reset(player_reset), .bank1, .bank2,
        .req(bus_req && !acknowledge), .cs(video_cs), .we(bus_we), .word(bus_word), .addr(bus_addr[22:0]),
        .wdata(bus_wdata), .other_ack(ext_ack || nvram_ack || slave_ack || ciap_ack),
        .ack(video_ack), .err(video_err), .rdata(video_rdata),
        .ram_req, .ram_bank, .ram_addr, .ram_count, .ram_we, .ram_word, .ram_ack, .ram_rvalid, .ram_rdata, .ram_late, .ram_wait, .ram_refresh, .ram_soon, .ram_near, .ram_channel,
        .rom_cs, .rom_addr, .rom_rdata, .rom_ready, .rom_wait, .io_cs, .io_ack, .io_rdata,
        .irq(video_irq),
        .da, .pa, .line_start(), .line(),
        .dcr1(), .dcr2(), .ddr1(), .ddr2(), .vsr1(), .vsr2(), .dcp1(), .dcp2(), .standard(),
        .instr1_valid, .instr2_valid, .instr1, .instr2, .instr1_dca, .instr2_dca,
        .red, .green, .blue, .hsync, .vsync, .hblank, .vblank, .ext_video, .pixel_ce
    );
    // verilator lint_on PINCONNECTEMPTY

    assign bus_ack = ext_ack || nvram_ack || slave_ack || ciap_ack || iack2 || video_ack;
    assign bus_err = ext_ack ? ext_err : nvram_ack || slave_ack || ciap_ack || iack2 ? 1'b0 : video_err;
    assign dma_rdata = bus_rdata;
    assign bus_rdata = ext_ack ? ext_rdata : nvram_ack ? (bus_word ? {nvram_rdata, 8'hff} : {8'd0, nvram_rdata}) :
                       slave_ack ? {8'hff, slave_host_rdata} : ciap_ack ? ciap_rdata : video_rdata;
endmodule
