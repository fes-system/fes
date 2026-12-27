// SPDX-License-Identifier: GPL-3.0-or-later
// The CDI 490 for a board: cdi_core with the FMV board (cdi_fmv_board) in
// its digital-video slot, the board's memories in the player's SDRAM
// through cdi_fmv_memory and cdi_memory's board port, and the picture out
// of the board's switch (the FMV plane where the MCD212's VSD asks).
// Board-neutral, as cdi_core: a board's shell owns the clocks, the SDRAM
// controller and its PHY, loading the ROMs, the disc and the pointer.
//
// The ROMs: the load port takes the system ROM's 256K halfwords at
// h00000-h3FFFF and the FMV board's 64K at h40000-h4FFFF.
//
// CLOCK_HZ is cdi_core's: the calendar's second, in clocks (0 stops it).
// HZ is this clock's rate in Hz, for the board's timers and picture
// timing, whatever the calendar is given.
//
// The board's flags, until reset: `fmv_late` (a line of the window not read
// in time), `fmv_overrun` (a stream word, or an audio byte, dropped), `fmv_gave_up` (a register
// cycle answered at its wait limit), `fmv_error` (the stream broke the
// decoder's rules).
//
// The sound: the MCD221's and the board's MPEG audio (cdi_fmv_audio), each
// held between its samples, summed and limited to 16 bits (CHOICE: as the
// player mixes the two, with the board's volume registers h20C and h20E
// kept as storage and not applied: what they do is not known); `audio_ce`
// with a sample of either.
module cdi_490 #(
    parameter int CLOCK_HZ = 30000000,
    parameter int HZ = 30000000,
    parameter int CD_FRAME_CLOCKS = 400000
) (
    input  logic        clk,
    input  logic        mem_clk,
    input  logic        reset,

    input  logic        load_valid,
    input  logic [19:0] load_addr,             // halfwords
    input  logic [15:0] load_data,
    output logic        load_ready,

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
    output logic        pixel_ce,
    output logic        audio_ce,
    output logic signed [15:0] audio_left, audio_right,

    output logic        ram_late, queue_full,
    output logic        ram_wait, rom_wait,
    output logic        halted, stopped,
    output logic        fmv_late, fmv_overrun, fmv_gave_up, fmv_error
);
    // The slot. Its reset is the processor's, the slave's reset of the player among them; the board's
    // memories, in the SDRAM, keep their contents.
    logic        board_reset;
    logic        slot_req, slot_iack, slot_we, slot_word, slot_ack, slot_err, slot_irq, slot_dreq, slot_done;
    logic        slot_dack, slot_dtc, slot_dlast;
    logic [23:0] slot_addr;
    logic [15:0] slot_wdata, slot_rdata, slot_ddata;
    // The board's memories.
    logic        brd_valid, brd_ready, brd_we, brd_rvalid;
    logic [21:0] brd_addr;
    logic [1:0]  brd_be;
    logic [15:0] brd_wdata, brd_rdata;
    // The MCD212's picture.
    logic [7:0]  mcd_red, mcd_green, mcd_blue;
    logic        ext_video;

    cdi_core #(.CLOCK_HZ(CLOCK_HZ), .CD_FRAME_CLOCKS(CD_FRAME_CLOCKS)) core (
        .clk, .mem_clk, .reset,
        .load_valid, .load_addr, .load_data, .load_ready,
        .mem_ready, .req_valid, .req_ready, .req_write, .req_addr, .req_wdata, .req_be, .rd_valid, .rd_data, .refresh_allow, .refresh_owed,
        .pal, .pointer_x, .pointer_y, .pointer_buttons, .pointer_offscreen,
        .pointer_relative, .pointer_move, .pointer_dx, .pointer_dy,
        .disc_present, .disc_frames, .disc_leadout, .media_req, .media_frame, .media_valid, .media_data, .tray_open,
        .red(mcd_red), .green(mcd_green), .blue(mcd_blue), .hsync, .vsync, .hblank, .vblank, .ext_video, .pixel_ce,
        .audio_ce(base_ce), .audio_left(base_left), .audio_right(base_right),
        .slot_fitted(1'b1), .slot_reset(board_reset), .slot_req, .slot_iack, .slot_we, .slot_word, .slot_addr, .slot_wdata,
        .slot_ack, .slot_err, .slot_rdata, .slot_irq, .slot_dreq, .slot_done,
        .slot_dack, .slot_dtc, .slot_dlast, .slot_ddata,
        .brd_valid, .brd_ready, .brd_we, .brd_addr, .brd_be, .brd_wdata, .brd_rvalid, .brd_rdata,
        .ram_late, .queue_full, .ram_wait, .rom_wait, .halted, .stopped
    );

    logic        mem_req, mem_we, mem_word, mem_ack;
    logic [23:0] mem_addr;
    logic [15:0] mem_wdata, mem_rdata;
    logic        rd_req, rd_ack, rd_valid_d, wr_req, wr_ack, win_rd_req, win_rd_ack, win_rd_valid;
    logic [23:0] rd_addr, wr_addr, win_rd_addr;
    logic [3:0]  rd_len, win_rd_len;
    logic [15:0] rd_data_d, wr_data, win_rd_data;
    // The picture stores, h40000 halfwords apart from h100000 in the board's region.
    localparam logic [6:0][23:0] STORE_BASE = {24'h280000, 24'h240000, 24'h200000, 24'h1C0000, 24'h180000, 24'h140000, 24'h100000};
    // The sound, the base player's and the board's.
    logic        base_ce, pcm_ce, board_overrun, audio_overflow;
    logic signed [15:0] base_left, base_right, pcm_left, pcm_right;
    // The audio's.
    logic        a_in_valid, a_in_ready, a_write, a_drained, mapped;
    logic [7:0]  a_in_data;
    logic [13:0] a_off;
    logic [15:0] a_value, a_set;
    logic [31:0] a_avr;
    logic [4:0]  a_current;
    logic [32:0] map_scr;
    logic [14:0] map_clock;
    /* verilator lint_off PINCONNECTEMPTY */
    cdi_fmv_board #(.HZ(HZ)) board (
        .clk, .reset(board_reset),
        .slot_req, .slot_iack, .slot_we, .slot_word, .slot_addr, .slot_wdata, .slot_ack, .slot_err, .slot_rdata,
        .slot_irq, .slot_dreq, .slot_done, .slot_dack, .slot_dtc, .slot_dlast, .slot_ddata,
        .overrun(board_overrun), .gave_up(fmv_gave_up),
        .mem_req, .mem_we, .mem_word, .mem_addr, .mem_wdata, .mem_ack, .mem_rdata,
        .store_base(STORE_BASE),
        .rd_req, .rd_addr, .rd_len, .rd_ack, .rd_valid(rd_valid_d), .rd_data(rd_data_d),
        .wr_req, .wr_addr, .wr_data, .wr_ack,
        .win_rd_req, .win_rd_addr, .win_rd_len, .win_rd_ack, .win_rd_valid, .win_rd_data,
        .pixel_ce, .hblank, .vblank, .vsync, .ext_video, .in_red(mcd_red), .in_green(mcd_green), .in_blue(mcd_blue),
        .red, .green, .blue, .late(fmv_late),
        .a_in_valid, .a_in_ready, .a_in_data, .a_write, .a_off, .a_value, .a_set, .a_avr, .a_current, .a_drained,
        .mapped, .map_scr, .map_clock,
        .stalls_table(), .stalls_store(), .pairing_error(), .error(fmv_error)
    );
    /* verilator lint_on PINCONNECTEMPTY */
    /* verilator lint_off PINCONNECTEMPTY */
    cdi_fmv_audio #(.HZ(HZ)) audio (
        .clk, .reset(board_reset),
        .in_valid(a_in_valid), .in_ready(a_in_ready), .in_data(a_in_data), .a_write, .a_off, .a_value,
        .mapped, .map_scr, .map_clock, .a_set, .a_avr, .a_current, .drained(a_drained),
        .pcm_ce, .pcm_left, .pcm_right, .overflow(audio_overflow), .starved()
    );
    /* verilator lint_on PINCONNECTEMPTY */
    assign fmv_overrun = board_overrun || audio_overflow;
    function automatic logic signed [15:0] mix(input logic signed [15:0] a, input logic signed [15:0] b);
        logic signed [16:0] t;
        t = 17'(a) + 17'(b);
        return t > 17'sd32767 ? 16'sd32767 : t < -17'sd32768 ? -16'sd32768 : 16'(t);
    endfunction
    always_ff @(posedge clk) begin
        audio_ce <= base_ce || pcm_ce;
        audio_left <= mix(base_left, pcm_left);
        audio_right <= mix(base_right, pcm_right);
        if (reset) begin audio_ce <= 1'b0; audio_left <= '0; audio_right <= '0; end
    end
    cdi_fmv_memory memory (
        .clk, .reset(board_reset),
        .mem_req, .mem_we, .mem_word, .mem_addr, .mem_wdata, .mem_ack, .mem_rdata,
        .rd_req, .rd_addr, .rd_len, .rd_ack, .rd_valid(rd_valid_d), .rd_data(rd_data_d),
        .wr_req, .wr_addr, .wr_data, .wr_ack,
        .win_rd_req, .win_rd_addr, .win_rd_len, .win_rd_ack, .win_rd_valid, .win_rd_data,
        .brd_valid, .brd_ready, .brd_we, .brd_addr, .brd_be, .brd_wdata, .brd_rvalid, .brd_rdata
    );
endmodule
