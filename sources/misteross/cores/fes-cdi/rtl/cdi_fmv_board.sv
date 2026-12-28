// SPDX-License-Identifier: GPL-3.0-or-later
// The CDI 490's FMV board in the digital-video slot, as cdi_core's slot_*
// ports have it: the registers (cdi_fmv_regs), the video decoder
// (cdi_fmv_video), the window that shows its pictures where the MCD212
// asks (cdi_fmv_window, with the 490's switch) and the board's address
// decode. Its memories are the shell's, through the mem_* port: a
// processor cycle there, as it came, held until mem_ack. The picture
// stores are on two ports of their own: the decoder's (rd_*, wr_*) and
// the window's reads (win_rd_*), which have a line's time to be answered
// and should go first.
//
// The decode (the board model's; CHOICE, from the drivers and the ROM's
// own tests, as the board's documents are not to hand):
//   hD00000-hDFFFFF  the extension RAM (1 MB)           mem_*
//   hE01000-hE01007  eight byte latches (as written)
//   hE04000-hE07FFF  the MCD270's registers               cdi_fmv_regs
//   hE40000-hE5FFFF  the board's ROM (a write is taken and dropped)  mem_*
//   hE80000-hEFFFFF  the board's RAM, once GCR (hE040DA) is written  mem_*
// and a bus error for every other address and for the RAM before that.
// The level 4 acknowledge is the registers' (their ICR's vector).
// CHOICE: DONEN stays up, as nothing on the board ends a channel.
module cdi_fmv_board #(
    parameter int HZ = 30_000_000,
    parameter int BUFFER_LOG2 = 17
) (
    input  logic        clk,
    input  logic        reset,
    // The slot.
    input  logic        slot_req,
    input  logic        slot_iack,
    input  logic        slot_we,
    input  logic        slot_word,
    input  logic [23:0] slot_addr,
    input  logic [15:0] slot_wdata,
    output logic        slot_ack,
    output logic        slot_err,
    output logic [15:0] slot_rdata,
    output logic        slot_irq,
    output logic        slot_dreq,
    output logic        slot_done,
    input  logic        slot_dack,
    input  logic        slot_dtc,
    /* verilator lint_off UNUSEDSIGNAL */
    input  logic        slot_dlast,          // (nothing on the board ends a channel)
    /* verilator lint_on UNUSEDSIGNAL */
    input  logic [15:0] slot_ddata,
    output logic        overrun,
    output logic        gave_up,
    // The board's memories (ROM, RAM, extension RAM).
    output logic        mem_req,
    output logic        mem_we,
    output logic        mem_word,
    output logic [23:0] mem_addr,
    output logic [15:0] mem_wdata,
    input  logic        mem_ack,
    input  logic [15:0] mem_rdata,
    // The decoder's picture stores.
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
    output logic        win_rd_req,
    output logic [23:0] win_rd_addr,
    output logic [3:0]  win_rd_len,
    input  logic        win_rd_ack,
    input  logic        win_rd_valid,
    input  logic [15:0] win_rd_data,
    // The MCD212's picture in, and the 490's switch's out (in the same clock).
    input  logic        pixel_ce,
    input  logic        hblank,
    input  logic        vblank,
    input  logic        vsync,
    input  logic        ext_video,
    input  logic [7:0]  in_red,
    input  logic [7:0]  in_green,
    input  logic [7:0]  in_blue,
    output logic [7:0]  red,
    output logic [7:0]  green,
    output logic [7:0]  blue,
    output logic        late,
    // The audio (cdi_fmv_audio, beside the board): its stream, its register writes, its status,
    // and the video's map of the driver's clock, which it times its start by.
    output logic        a_in_valid,
    input  logic        a_in_ready,
    output logic [7:0]  a_in_data,
    output logic        a_write,
    output logic [13:0] a_off,
    output logic [15:0] a_value,
    input  logic [15:0] a_set,
    input  logic [31:0] a_avr,
    input  logic [4:0]  a_current,
    input  logic        a_drained,
    output logic        mapped,
    output logic [32:0] map_scr,
    output logic [14:0] map_clock,
    // Counts and faults, for a bench.
    output logic [15:0] stalls_table,
    output logic [15:0] stalls_store,
    output logic        pairing_error,
    output logic        error
);
    // HZ is the clock's rate: with none, every timer would tick each clock.
    if (HZ <= 0) begin : hz_given
        $error("cdi_fmv_board: HZ must be the clock's rate in Hz");
    end

    // ---- The decode.
    wire is_regs  = slot_addr >= 24'hE04000 && slot_addr <= 24'hE07FFF;
    wire is_latch = slot_addr >= 24'hE01000 && slot_addr <= 24'hE01007;
    wire is_rom   = slot_addr >= 24'hE40000 && slot_addr <= 24'hE5FFFF;
    wire is_ram   = slot_addr >= 24'hE80000 && slot_addr <= 24'hEFFFFF;
    wire is_ext   = slot_addr >= 24'hD00000 && slot_addr <= 24'hDFFFFF;
    logic ram_on;
    wire to_regs = slot_req && (slot_iack || is_regs);
    wire to_mem  = slot_req && !slot_iack && (is_ext || (is_ram && ram_on) || (is_rom && !slot_we));

    // ---- The registers.
    logic        r_ack;
    logic [15:0] r_rdata;
    logic [7:0]  v_stream_id;
    logic        v_flush, v_clear_shown, v_display_on, v_display_off, v_display_step, v_clock_given, v_in_valid, v_in_ready, v_drained;
    logic [14:0] v_clock_value;
    logic [7:0]  v_in_data;
    logic        v_show, v_empty, v_room, v_run_req, v_run_done, v_run_any;
    logic [2:0]  v_show_type;
    logic [11:0] v_width, v_height, v_period90;
    logic [3:0]  v_aspect, v_rate;
    logic [4:0]  v_tc_h;
    logic [5:0]  v_tc_m, v_tc_s, v_tc_p;
    logic        v_tc_drop;
    logic [14:0] v_run_a0;
    logic [15:0] v_run_a4;
    logic [15:0] border_r, border_g, border_b, win_y, win_x, win_h, win_w, src_y, src_x;
    logic        field_start;               // from the window, a clock after vsync rises
    cdi_fmv_regs #(.HZ(HZ)) regs (
        .clk, .reset,
        .sel(to_regs && !slot_iack), .iack(to_regs && slot_iack), .we(slot_we), .word(slot_word),
        .addr(slot_addr[13:0]), .wdata(slot_wdata), .ack(r_ack), .rdata(r_rdata),
        .dreq(slot_dreq), .dack(slot_dack), .dtc(slot_dtc), .ddata(slot_ddata), .irq(slot_irq), .ram_on, .overrun, .gave_up,
        .border_r, .border_g, .border_b, .win_y, .win_x, .win_h, .win_w, .src_y, .src_x,
        .v_stream_id, .v_flush, .v_clear_shown, .v_display_on, .v_display_off, .v_display_step, .v_clock_given, .v_clock_value,
        .v_in_valid, .v_in_ready, .v_in_data, .v_drained,
        .v_show, .v_show_type, .v_empty, .field_start, .v_width, .v_height, .v_aspect, .v_rate, .v_period90,
        .v_tc_h, .v_tc_m, .v_tc_s, .v_tc_p, .v_tc_drop, .v_room,
        .v_run_req, .v_run_done, .v_run_any, .v_run_a0, .v_run_a4,
        .a_in_valid, .a_in_ready, .a_in_data, .a_write, .a_off, .a_value, .a_set, .a_avr, .a_current, .a_drained
    );

    // ---- The video decoder.
    /* verilator lint_off UNUSEDSIGNAL */
    logic shown_valid, have_seq, ended;
    logic [2:0] shown_store;
    /* verilator lint_on UNUSEDSIGNAL */
    logic plane_valid;
    logic [2:0] plane_store;
    logic [5:0] plane_mbw, plane_mbh;
    logic [11:0] plane_width, plane_height;
    cdi_fmv_video #(.HZ(HZ), .BUFFER_LOG2(BUFFER_LOG2)) video (
        .clk, .reset, .stream_id(v_stream_id), .flush(v_flush), .clear_shown(v_clear_shown), .display_on(v_display_on), .display_off(v_display_off), .display_step(v_display_step),
        .field_start, .clock_given(v_clock_given), .clock_value(v_clock_value),
        .in_valid(v_in_valid), .in_ready(v_in_ready), .in_data(v_in_data), .ended,
        .store_base, .rd_req, .rd_addr, .rd_len, .rd_ack, .rd_valid, .rd_data, .wr_req, .wr_addr, .wr_data, .wr_ack,
        .shown_valid, .shown_store, .plane_valid, .plane_store, .plane_mbw, .plane_mbh, .plane_width, .plane_height,
        .show(v_show), .show_type(v_show_type), .empty(v_empty),
        .have_seq, .width(v_width), .height(v_height), .aspect(v_aspect), .rate(v_rate),
        .period90(v_period90), .tc_h(v_tc_h), .tc_m(v_tc_m), .tc_s(v_tc_s), .tc_p(v_tc_p), .tc_drop(v_tc_drop),
        .room(v_room), .drained(v_drained), .mapped, .map_scr, .map_clock, .run_req(v_run_req), .run_done(v_run_done), .run_any(v_run_any),
        .run_a0(v_run_a0), .run_a4(v_run_a4),
        .stalls_table, .stalls_store, .pairing_error, .error
    );

    // ---- The window and the switch.
    cdi_fmv_window window (
        .clk, .reset, .pixel_ce, .hblank, .vblank, .vsync, .ext_video, .in_red, .in_green, .in_blue,
        .red, .green, .blue, .field_start, .late,
        .border_r, .border_g, .border_b, .win_y, .win_x, .win_h, .win_w, .src_y, .src_x,
        .plane_valid, .plane_store, .plane_mbw, .plane_mbh, .plane_width, .plane_height, .store_base,
        .rd_req(win_rd_req), .rd_addr(win_rd_addr), .rd_len(win_rd_len), .rd_ack(win_rd_ack),
        .rd_valid(win_rd_valid), .rd_data(win_rd_data)
    );

    // ---- The memories, the latches, and what nothing answers.
    assign mem_req = to_mem;
    assign mem_we = slot_we;
    assign mem_word = slot_word;
    assign mem_addr = slot_addr;
    assign mem_wdata = slot_wdata;
    logic [7:0] latch [8];
    logic       own_ack, own_err;            // the latches, a ROM write and a bus error: the clock after
    logic [15:0] own_rdata;
    always_ff @(posedge clk) begin
        own_ack <= 1'b0; own_err <= 1'b0;
        if (slot_req && !slot_iack && !to_mem && !is_regs && !own_ack) begin
            own_ack <= 1'b1;
            own_rdata <= 16'hFFFF;
            if (is_latch) begin
                if (slot_we) latch[slot_addr[2:0]] <= slot_wdata[7:0];
                own_rdata <= {8'd0, slot_we ? slot_wdata[7:0] : latch[slot_addr[2:0]]};
            end else if (!is_rom) own_err <= 1'b1;
        end
        if (reset) begin own_ack <= 1'b0; own_err <= 1'b0; end
    end
    assign slot_ack = r_ack || (to_mem && mem_ack) || own_ack;
    assign slot_err = own_err;
    assign slot_rdata = r_ack ? r_rdata : own_ack ? own_rdata : mem_rdata;
    assign slot_done = 1'b0;
endmodule
