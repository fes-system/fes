// SPDX-License-Identifier: GPL-3.0-or-later
// The MPEG-1 video decoder, from the system stream to the picture stores:
// cdi_fmv_demux takes the chosen video stream out, cdi_fmv_ctrl reads its
// headers and times as they go into the stream buffer (cdi_fmv_fifo) and
// chooses where and when each picture is decoded and shown, cdi_fmv_parse
// and cdi_fmv_recon decode them into seven stores in the memory port.
// The registers, the window and the mixing are outside: this takes their
// strobes and gives their status.
module cdi_fmv_video #(
    parameter int HZ = 30_000_000,
    parameter int BUFFER_LOG2 = 17          // the stream buffer: 128 KiB (the VBV is at most 40 KiB on the discs)
) (
    input  logic        clk,
    input  logic        reset,
    // The registers' strobes.
    input  logic [7:0]  stream_id,
    input  logic        flush,
    input  logic        clear_shown,
    input  logic        display_on,
    input  logic        display_off,
    input  logic        display_step,
    input  logic        field_start,
    input  logic        clock_given,
    input  logic [14:0] clock_value,
    // The system stream, a byte at a time.
    input  logic        in_valid,
    output logic        in_ready,
    input  logic [7:0]  in_data,
    output logic        ended,
    // The stores.
    input  logic [6:0][23:0] store_base,
    output logic        rd_req,
    output logic [23:0] rd_addr,
    output logic [3:0]  rd_len,
    input  logic        rd_ack,
    input  logic        rd_valid,
    input  logic [15:0] rd_data,
    output logic        wr_req,
    output logic [23:0] wr_addr,
    output logic [15:0] wr_data,
    input  logic        wr_ack,
    // The display.
    output logic        shown_valid,
    output logic [2:0]  shown_store,
    output logic        plane_valid,
    output logic [2:0]  plane_store,
    output logic [5:0]  plane_mbw,           // the plane's picture: its stores' layout and its size, as decoded
    output logic [5:0]  plane_mbh,
    output logic [11:0] plane_width,
    output logic [11:0] plane_height,
    output logic        show,
    output logic [2:0]  show_type,
    output logic        empty,
    // For the registers.
    output logic        have_seq,
    output logic [11:0] width,
    output logic [11:0] height,
    output logic [3:0]  aspect,
    output logic [3:0]  rate,
    output logic [11:0] period90,
    output logic [4:0]  tc_h,
    output logic [5:0]  tc_m,
    output logic [5:0]  tc_s,
    output logic [5:0]  tc_p,
    output logic        tc_drop,
    output logic        room,
    output logic        drained,            // the bytes given are all in the registers' state (see cdi_fmv_regs)
    output logic        mapped,             // the driver's clock tied to a pack (cdi_fmv_ctrl), for the audio
    output logic [32:0] map_scr,
    output logic [14:0] map_clock,
    input  logic        run_req,
    output logic        run_done,
    output logic        run_any,
    output logic [14:0] run_a0,
    output logic [15:0] run_a4,
    output logic [15:0] stalls_table,
    output logic [15:0] stalls_store,
    output logic        pairing_error,
    output logic        error
);
    // Demux to control.
    logic dm_valid, dm_ready, dm_pts_valid, pack;
    logic [7:0] dm_data;
    logic [32:0] dm_pts, scr;
    /* verilator lint_off PINCONNECTEMPTY */
    cdi_fmv_demux demux (
        .clk, .reset(reset || flush), .stream_id,
        .in_valid, .in_ready, .in_data,
        .out_valid(dm_valid), .out_ready(dm_ready), .out_data(dm_data), .out_pts_valid(dm_pts_valid), .out_pts(dm_pts),
        .pack, .scr, .ended, .end_code()
    );
    /* verilator lint_on PINCONNECTEMPTY */
    // Control to the stream buffer to the parser.
    logic fi_valid, fi_ready, fo_valid, fo_ready;
    logic [7:0] fi_data, fo_data;
    cdi_fmv_fifo #(.DEPTH_LOG2(BUFFER_LOG2)) buffer (
        .clk, .reset(reset || flush),
        .in_valid(fi_valid), .in_ready(fi_ready), .in_data(fi_data),
        .out_valid(fo_valid), .out_ready(fo_ready), .out_data(fo_data)
    );
    // The parser.
    logic pic_valid, pic_noseq, pic_go, pic_refs_ok, pic_done, pic_decoded;
    logic [2:0] pic_type;
    logic [9:0] pic_tref;
    logic [5:0] mbw, mbh;
    logic [2:0] cur_store, fwd_store, bwd_store;
    logic q_we, q_intra;
    logic [5:0] q_index;
    logic [7:0] q_value;
    logic mb_valid, mb_ready, mb_blank, mb_intra, mb_fwd, mb_bwd;
    logic [5:0] mb_x, mb_y, mb_pattern;
    logic [4:0] mb_qscale;
    logic signed [12:0] mb_fx, mb_fy, mb_bx, mb_by;
    logic coef_valid, coef_ready, coef_dc, coef_last, coef_abandon;
    logic [5:0] coef_index;
    logic signed [11:0] coef_level;
    logic recon_busy;
    logic settled;                      // the control has no header or picture end in hand
    /* verilator lint_off UNUSEDSIGNAL */
    logic parse_have_seq;               // (the registers take the sequence from the control, as it arrives)
    /* verilator lint_on UNUSEDSIGNAL */
    logic [11:0] parse_width, parse_height;
    cdi_fmv_parse parse (
        .clk, .reset, .flush,
        .es_valid(fo_valid), .es_ready(fo_ready), .es_data(fo_data),
        .have_seq(parse_have_seq), .width(parse_width), .height(parse_height), .mbw, .mbh,
        .pic_valid, .pic_type, .pic_tref, .pic_noseq, .pic_go, .pic_refs_ok, .pic_done, .pic_decoded, .error,
        .q_we, .q_intra, .q_index, .q_value,
        .mb_valid, .mb_ready, .mb_x, .mb_y, .mb_blank, .mb_intra, .mb_fwd, .mb_bwd, .mb_fx, .mb_fy, .mb_bx, .mb_by,
        .mb_qscale, .mb_pattern,
        .coef_valid, .coef_ready, .coef_index, .coef_level, .coef_dc, .coef_last, .coef_abandon,
        .recon_busy
    );
    cdi_fmv_recon reconstruct (
        .clk, .reset, .drop(flush),
        .mbw, .mbh, .store_base, .cur_store, .fwd_store, .bwd_store,
        .q_we, .q_intra, .q_index, .q_value,
        .mb_valid, .mb_ready, .mb_x, .mb_y, .mb_blank, .mb_intra, .mb_fwd, .mb_bwd, .mb_fx, .mb_fy, .mb_bx, .mb_by,
        .mb_qscale, .mb_pattern,
        .coef_valid, .coef_ready, .coef_index, .coef_level, .coef_dc, .coef_last, .coef_abandon,
        .rd_req, .rd_addr, .rd_len, .rd_ack, .rd_valid, .rd_data,
        .wr_req, .wr_addr, .wr_data, .wr_ack, .busy(recon_busy)
    );
    cdi_fmv_ctrl #(.HZ(HZ)) ctrl (
        .clk, .reset, .flush, .clear_shown, .display_on, .display_off, .display_step, .field_start, .clock_given, .clock_value,
        .pack, .scr,
        .es_in_valid(dm_valid), .es_in_ready(dm_ready), .es_in_data(dm_data), .es_in_pts_valid(dm_pts_valid), .es_in_pts(dm_pts),
        .es_out_valid(fi_valid), .es_out_ready(fi_ready), .es_out_data(fi_data),
        .pic_valid, .pic_type, .pic_tref, .pic_noseq, .pic_go, .pic_refs_ok, .pic_done, .pic_decoded, .mbw, .mbh,
        .cur_store, .fwd_store, .bwd_store,
        .shown_valid, .shown_store, .plane_valid, .plane_store, .show, .show_type, .empty,
        .have_seq, .width, .height, .aspect, .rate, .period90, .tc_h, .tc_m, .tc_s, .tc_p, .tc_drop,
        .room, .settled, .mapped, .map_scr, .map_clock, .run_req, .run_done, .run_any, .run_a0, .run_a4,
        .stalls_table, .stalls_store, .pairing_error
    );
    // Drained: no byte held in the demux, none taken in the last two clocks (a pack header's last byte gives
    // its pack a clock later, and the control takes the pack the clock after that), and the control settled.
    logic [1:0] took;
    always_ff @(posedge clk) took <= reset || flush ? 2'b00 : {took[0], in_valid && in_ready};
    assign drained = !dm_valid && took == 2'b00 && settled;
    // Each store's picture's layout and size, from the parser's sequence when the picture was given a store
    // (the clock after pic_go, when cur_store has it). A picture with no sequence has no store (cur_store
    // may name one in use), so it records nothing.
    logic        went;
    logic [5:0]  st_mbw [7], st_mbh [7];
    logic [11:0] st_width [7], st_height [7];
    always_ff @(posedge clk) begin
        went <= pic_go && !pic_noseq && !reset;
        if (went) begin st_mbw[cur_store] <= mbw; st_mbh[cur_store] <= mbh; st_width[cur_store] <= parse_width; st_height[cur_store] <= parse_height; end
    end
    assign plane_mbw = st_mbw[plane_store];
    assign plane_mbh = st_mbh[plane_store];
    assign plane_width = st_width[plane_store];
    assign plane_height = st_height[plane_store];
endmodule
