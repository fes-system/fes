// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_core on the DE25's board SDRAM, for simulation only: the shared
// fes_sdram bench (the controller inside the real DE25 PHY, fes_sdram_de25,
// and two timing-checking chip models) stands for the board. The timing
// parameters come from the part tables, through scripts/sim_fes_cdi.py.
// The processor's bus is brought out so the bench can read what the program
// writes, the digital-video slot so a bench can fit a board in it, and the
// port for the board's memories; the
// player's other connections are the bench's.
module cdi_core_bench #(
    parameter integer CLK_PS = 11111,
    parameter integer CAS = 3,
    parameter integer OPEN_ROW = 1,
    parameter integer BANK_LOW = 0,
    parameter integer READ_SAMPLE_PS = 15564,
    parameter integer CAPTURE_PS = 10028,
    parameter integer STEPS = 8,
    parameter integer REFRESH_POSTPONE = 8,
    parameter integer T_RCD_PS = 22500, T_RP_PS = 22500, T_RAS_PS = 45000, T_RC_PS = 67500,
    parameter integer T_RRD_PS = 15000, T_WR_PS = 15000, T_RFC_PS = 80000, T_MRD_PS = 0,
    parameter integer T_MRD_CK = 2, T_REFI_PS = 7800000, T_INIT_PS = 100000000,
    parameter integer INIT_CKE_LOW = 0, EMRS = 1, EMRS_BA = 2, EMRS_VALUE = 0,
    parameter integer M_T_RCD_PS = 22500, M_T_RP_PS = 22500, M_T_RAS_PS = 45000,
    parameter integer M_T_RAS_MAX_PS = 100000000, M_T_RC_PS = 67500, M_T_RRD_PS = 15000,
    parameter integer M_T_WR_PS = 15000, M_T_RFC_PS = 80000, M_T_MRD_PS = 0, M_T_MRD_CK = 2,
    parameter integer M_T_INIT_PS = 100000000, M_T_REFI_PS = 7812500, M_INIT_ORDER = 0,
    parameter integer CLOCK_HZ = 0
) (
    input  logic        clk,               // the machine's
    input  logic        mem_clk, cap_clk, step_clk,
    input  logic        reset,             // the machine's
    input  logic        mem_reset,         // the board's: the controller starts once it falls
    input  logic        load_valid,
    input  logic [19:0] load_addr,
    input  logic [15:0] load_data,
    output logic        load_ready,
    output logic        mem_ready,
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
    output logic        audio_ce,
    output logic signed [15:0] audio_left, audio_right,
    output logic [7:0]  red, green, blue,
    output logic        hsync, vsync, hblank, vblank, ext_video, pixel_ce,
    output logic        ram_late, queue_full, ram_wait, rom_wait, halted, stopped,
    output logic        bus_req, bus_we, bus_word, bus_done,
    output logic [31:0] bus_addr,
    output logic [2:0]  bus_fc,
    output logic        bus_rom,           // the cycle is a ROM read
    output logic [19:0] rom_addr,
    output logic [15:0] bus_rdata,         // what the processor is given
    output logic [15:0] bus_wdata,
    output logic [31:0] violations, refreshes, refresh_outside,
    output logic [31:0] refresh_forced,    // refreshes the controller started outside the window, as it was owed too many
    output logic [3:0]  owed_most,         // the most refreshes the controller was ever owed
    // A channel slot under way, its clock, and whether its words are all in.
    output logic        channel_slot,
    output logic [3:0]  slot_clock,
    output logic        slot_words_in,
    // The digital-video slot, as cdi_core has it.
    input  logic        dv_fitted,
    output logic        dv_req, dv_iack, dv_we, dv_word,
    output logic [23:0] dv_addr,
    output logic [15:0] dv_wdata,
    input  logic        dv_ack, dv_err,
    input  logic [15:0] dv_rdata,
    input  logic        dv_irq, dv_dreq, dv_done,
    output logic        dv_dack, dv_dtc, dv_dlast,
    output logic [15:0] dv_ddata,
    // cdi_memory's port for the FMV board's memories.
    input  logic        brd_valid,
    output logic        brd_ready,
    input  logic        brd_we,
    input  logic [21:0] brd_addr,
    input  logic [1:0]  brd_be,
    input  logic [15:0] brd_wdata,
    output logic        brd_rvalid,
    output logic [15:0] brd_rdata,
    // With PLAYER: the board's flags (cdi_490's).
    output logic        fmv_late, fmv_overrun, fmv_gave_up, fmv_error,
    output logic        fmv_vtim            // the board's VISR bit 8 (its VTIM timer)
);
    logic        req_valid, req_ready, req_write, rd_valid, refresh_allow;
    logic [25:0] req_addr;
    logic [15:0] req_wdata;
    logic [1:0]  req_be;
    logic [127:0] rd_data;

    /* verilator lint_off PINCONNECTEMPTY */
`ifdef PLAYER
    // The CDI 490 (cdi_490): the core with the FMV board in its slot; the
    // bench's slot and board port are not used.
    cdi_490 #(.CLOCK_HZ(CLOCK_HZ)) player (
        .clk, .mem_clk, .reset,
        .load_valid, .load_addr, .load_data, .load_ready,
        .mem_ready, .req_valid, .req_ready, .req_write, .req_addr, .req_wdata, .req_be,
        .rd_valid, .rd_data(rd_data[15:0]), .refresh_allow, .refresh_owed(board.owed),
        .pal, .pointer_x, .pointer_y, .pointer_buttons, .pointer_offscreen,
        .pointer_relative, .pointer_move, .pointer_dx, .pointer_dy,
        .disc_present, .disc_frames, .disc_leadout,
        .media_req, .media_frame, .media_valid, .media_data, .tray_open,
        .red, .green, .blue, .hsync, .vsync, .hblank, .vblank, .pixel_ce,
        .audio_ce, .audio_left, .audio_right,
        .ram_late, .queue_full, .ram_wait, .rom_wait, .halted, .stopped,
        .fmv_late, .fmv_overrun, .fmv_gave_up, .fmv_error
    );
    assign ext_video = player.ext_video;
    assign fmv_vtim = player.board.regs.visr[8];
    assign {dv_req, dv_iack, dv_we, dv_word, dv_addr, dv_wdata, dv_dack, dv_dtc, dv_dlast, dv_ddata} = '0;
    assign {brd_ready, brd_rvalid, brd_rdata} = '0;
`define CORE player.core
`else
    assign {fmv_late, fmv_overrun, fmv_gave_up, fmv_error, fmv_vtim} = '0;
    cdi_core #(.CLOCK_HZ(CLOCK_HZ)) core (
        .clk, .mem_clk, .reset,
        .load_valid, .load_addr, .load_data, .load_ready,
        .mem_ready, .req_valid, .req_ready, .req_write, .req_addr, .req_wdata, .req_be,
        .rd_valid, .rd_data(rd_data[15:0]), .refresh_allow, .refresh_owed(board.owed),
        .pal, .pointer_x, .pointer_y, .pointer_buttons, .pointer_offscreen,
        .pointer_relative, .pointer_move, .pointer_dx, .pointer_dy,
        .disc_present, .disc_frames, .disc_leadout,
        .media_req, .media_frame, .media_valid, .media_data, .tray_open,
        .red, .green, .blue, .hsync, .vsync, .hblank, .vblank, .ext_video, .pixel_ce,
        .audio_ce, .audio_left, .audio_right,
        .slot_fitted(dv_fitted), .slot_reset(), .slot_req(dv_req), .slot_iack(dv_iack), .slot_we(dv_we), .slot_word(dv_word),
        .slot_addr(dv_addr), .slot_wdata(dv_wdata), .slot_ack(dv_ack), .slot_err(dv_err), .slot_rdata(dv_rdata),
        .slot_irq(dv_irq), .slot_dreq(dv_dreq), .slot_done(dv_done),
        .slot_dack(dv_dack), .slot_dtc(dv_dtc), .slot_dlast(dv_dlast), .slot_ddata(dv_ddata),
        .brd_valid, .brd_ready, .brd_we, .brd_addr, .brd_be, .brd_wdata, .brd_rvalid, .brd_rdata,
        .ram_late, .queue_full, .ram_wait, .rom_wait, .halted, .stopped
    );
`define CORE core
`endif

    fes_sdram_bench #(
        .CLK_PS(CLK_PS), .CAS(CAS), .BURST(1), .OPEN_ROW(OPEN_ROW), .BANK_LOW(BANK_LOW),
        .ROW_W(13), .COL_W(10), .BANK_W(2), .CS_COUNT(2), .CS_BROADCAST(1), .ENCODED_CS(0),
        .DQM_ON_ADDR(0), .SHARED_DQM(0), .DE25_PHY(1), .READ_SAMPLE_PS(READ_SAMPLE_PS),
        .CAPTURE_PS(CAPTURE_PS), .STEPS(STEPS), .REFRESH_POSTPONE(REFRESH_POSTPONE), .REFRESH_WINDOW(1),
        .T_RCD_PS(T_RCD_PS), .T_RP_PS(T_RP_PS), .T_RAS_PS(T_RAS_PS), .T_RC_PS(T_RC_PS),
        .T_RRD_PS(T_RRD_PS), .T_WR_PS(T_WR_PS), .T_RFC_PS(T_RFC_PS), .T_MRD_PS(T_MRD_PS),
        .T_MRD_CK(T_MRD_CK), .T_REFI_PS(T_REFI_PS), .T_INIT_PS(T_INIT_PS),
        .INIT_CKE_LOW(INIT_CKE_LOW), .EMRS(EMRS), .EMRS_BA(EMRS_BA), .EMRS_VALUE(EMRS_VALUE),
        .M_T_RCD_PS(M_T_RCD_PS), .M_T_RP_PS(M_T_RP_PS), .M_T_RAS_PS(M_T_RAS_PS),
        .M_T_RAS_MAX_PS(M_T_RAS_MAX_PS), .M_T_RC_PS(M_T_RC_PS), .M_T_RRD_PS(M_T_RRD_PS),
        .M_T_WR_PS(M_T_WR_PS), .M_T_RFC_PS(M_T_RFC_PS), .M_T_MRD_PS(M_T_MRD_PS),
        .M_T_MRD_CK(M_T_MRD_CK), .M_T_INIT_PS(M_T_INIT_PS), .M_T_REFI_PS(M_T_REFI_PS),
        .M_INIT_ORDER(M_INIT_ORDER)
    ) board (
        .clk(mem_clk), .cap_clk, .step_clk, .reset(mem_reset), .ready(mem_ready),
        .req_valid, .req_ready, .req_write, .req_addr({6'd0, req_addr}),
        .req_wdata({112'd0, req_wdata}), .req_be({14'd0, req_be}),
        .rd_valid, .rd_data, .wr_ack(), .stop(1'b0), .refresh_allow, .refresh_outside, .busy(),
        .fault(4'd0), .fault_chip(2'd0), .violations, .refreshes, .activates(), .columns(),
        .pin_cs_n(), .pin_ras_n(), .pin_cas_n(), .pin_we_n(), .pin_dq_oe(), .pin_dqm()
    );
    /* verilator lint_on PINCONNECTEMPTY */

    assign bus_req = `CORE.machine.bus_req;
    assign bus_we = `CORE.machine.bus_we;
    assign bus_word = `CORE.machine.bus_word;
    assign bus_done = `CORE.machine.bus_ack || `CORE.machine.bus_err;
    assign bus_addr = `CORE.machine.bus_addr;
    assign bus_fc = `CORE.machine.bus_fc;
    assign bus_rom = `CORE.machine.rom_cs && !`CORE.machine.bus_we;
    assign rom_addr = `CORE.machine.rom_addr;
    assign bus_rdata = `CORE.machine.bus_rdata;
    // As the shared bench counts refresh_outside: the refresh starting while
    // the window was shut, on the clock before.
    logic ref_active_q = 1'b0, allow_q = 1'b0;
    initial refresh_forced = 32'd0;
    initial owed_most = 4'd0;
    always_ff @(posedge mem_clk) begin
        ref_active_q <= board.ref_active;
        allow_q <= refresh_allow;
        if (board.ref_active && !ref_active_q && !allow_q) refresh_forced <= refresh_forced + 32'd1;
        if (board.owed > owed_most) owed_most <= board.owed;
    end

    assign channel_slot = `CORE.machine.video.slot == 2'd1;
    assign slot_clock = `CORE.machine.video.slot_clock;
    assign slot_words_in = `CORE.machine.video.got == `CORE.machine.video.want;
    assign bus_wdata = `CORE.machine.bus_wdata;
endmodule
