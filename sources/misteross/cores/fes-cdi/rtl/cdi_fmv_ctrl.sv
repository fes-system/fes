// SPDX-License-Identifier: GPL-3.0-or-later
// The MPEG-1 video decoder's control: which picture is decoded where, and
// when each is shown. It sits between the system demux (cdi_fmv_demux) and
// the stream buffer that feeds the parser (cdi_fmv_parse), and looks at the
// video stream as it goes in:
//   - the sequence header's size, aspect, rate and buffer size, and each
//     group's time code, as the registers give them, as they arrive;
//   - each picture: its temporal reference and type, and its time, from the
//     PTS of the packet its start code begins in (ISO 11172-1 2.4.4.2), or
//     else from its group's (a PTS fixes the time of reference 0, and the
//     pictures before it in the group are timed then);
//   - a picture is complete at the next picture, group or sequence start
//     code, or the sequence end, and goes into a table in stream order.
// The parser takes the table's pictures in order. One is decoded once fewer
// than three pictures are being decoded or decoded and not shown, into a
// store no one needs: not the picture shown, the one on the plane (taken at
// a field's start), one being decoded or decoded, the newer reference, or
// the older one unless an I or P picture is next (it lets the older go, as
// it starts: decoded or not). That is at most six, so of seven stores one
// is always free. With the display on, once a picture period (the rate's,
// at 90 kHz, counted on this clock) the decoded picture with the earliest
// time is shown; with none, the period is empty (a shorter period after a
// new sequence can bring two at once: each is shown in turn). A step shows
// one picture and stops the periods: the decoded picture with the earliest
// time, once the decoder is ahead as far as it goes (three decoded, or all
// it has), waited for if there is none yet, and never an empty period. When a group
// header comes, the group before's pictures still without a time will never
// have one: they are let go (one not yet decoded is decoded first, as it may
// be a reference), so the decoder never waits on them.
//
// For the registers: whether the stream buffer has room (the bytes from the
// first picture not yet being decoded, or the one still arriving, are under
// the buffer size), and on request the run of pictures that follow on from
// the next to be shown a period apart (within 2 ticks), as its newest's time
// on the driver's clock (the PTS against the last pack's SCR and the clock
// the driver gave just after it) and its length less one.
//
// CHOICE, all of it: the chip's documents give none of this. The rules are
// the board model's, made from the drivers' use of the registers (fmvdrv's
// start test reads the run; the stores follow the standard's references).
// Where the RTL has limits the model has not: a table of 32 pictures and 32
// time stamps. The stream waits while a finished picture has no place in
// the table (the periods go on, and free places); a time stamp with none is
// dropped, the oldest first. Each is counted; on the discs neither comes.
module cdi_fmv_ctrl #(
    parameter int HZ = 30_000_000            // this clock
) (
    input  logic        clk,
    input  logic        reset,
    // From the registers.
    input  logic        flush,               // forget the stream (the picture shown stays)
    input  logic        clear_shown,         // forget the picture shown: the plane has none from the next field
    input  logic        display_on,
    input  logic        display_off,
    input  logic        display_step,        // show one picture, and stop there
    input  logic        field_start,
    input  logic        clock_given,         // the driver's clock (register 98), x32 ticks of 22.5 kHz
    input  logic [14:0] clock_value,
    // From the demux.
    input  logic        pack,
    input  logic [32:0] scr,
    input  logic        es_in_valid,
    output logic        es_in_ready,
    input  logic [7:0]  es_in_data,
    input  logic        es_in_pts_valid,
    input  logic [32:0] es_in_pts,
    // To the stream buffer.
    output logic        es_out_valid,
    input  logic        es_out_ready,
    output logic [7:0]  es_out_data,
    // The parser and reconstruction.
    input  logic        pic_valid,
    input  logic [2:0]  pic_type,
    input  logic [9:0]  pic_tref,
    input  logic        pic_noseq,           // a picture with no sequence to decode it in
    output logic        pic_go,
    output logic        pic_refs_ok,
    input  logic        pic_done,
    input  logic        pic_decoded,
    input  logic [5:0]  mbw,
    input  logic [5:0]  mbh,
    output logic [2:0]  cur_store,
    output logic [2:0]  fwd_store,
    output logic [2:0]  bwd_store,
    // The display.
    output logic        shown_valid,         // a picture with a store is shown
    output logic [2:0]  shown_store,
    output logic        plane_valid,         // the picture the plane shows this field
    output logic [2:0]  plane_store,
    output logic        show,                // one clock: a picture shown
    output logic [2:0]  show_type,
    output logic        empty,               // one clock: a period with none
    // For the registers.
    output logic        have_seq,
    output logic [11:0] width,
    output logic [11:0] height,
    output logic [3:0]  aspect,
    output logic [3:0]  rate,
    output logic [11:0] period90,            // the picture period in 90 kHz ticks, 0 for none
    output logic [4:0]  tc_h,
    output logic [5:0]  tc_m,
    output logic [5:0]  tc_s,
    output logic [5:0]  tc_p,
    output logic        tc_drop,
    output logic        room,
    output logic        settled,             // the bytes taken are all in the registers (no header or picture end in hand)
    output logic        mapped,              // the driver's clock is tied to a pack's SCR:
    output logic [32:0] map_scr,             //   that SCR
    output logic [14:0] map_clock,           //   and the clock given for it
    input  logic        run_req,
    output logic        run_done,            // one clock, with the run
    output logic        run_any,
    output logic [14:0] run_a0,
    output logic [15:0] run_a4,
    // Counted limits (expected 0).
    output logic [15:0] stalls_table,
    output logic [15:0] stalls_store,
    output logic        pairing_error        // the parser's picture is not the table's
);
    localparam int N = 32;

    // ------------------------------------------------------------------
    // The rate's period (ISO 11172-2 2.4.3.2, picture_rate), at 90 kHz.
    always_comb begin
        unique case (rate)
            4'd1: period90 = 12'd3754;
            4'd2: period90 = 12'd3750;
            4'd3: period90 = 12'd3600;
            4'd4: period90 = 12'd3003;
            4'd5: period90 = 12'd3000;
            4'd6: period90 = 12'd1800;
            4'd7: period90 = 12'd1502;
            4'd8: period90 = 12'd1500;
            default: period90 = 12'd0;
        endcase
    end

    // ------------------------------------------------------------------
    // The table, a ring in stream order from the oldest picture not yet
    // shown. A time is 36 bits signed; negative is none.
    localparam logic [1:0] WAITING = 2'd0, DECODING = 2'd1, DECODED = 2'd2, GONE = 2'd3;
    logic [1:0]  e_state [N];
    logic [9:0]  e_tref [N];
    logic [2:0]  e_type [N];
    logic signed [35:0] e_pts [N];
    logic        e_groupless [N];
    logic        e_drop [N];                 // never to be shown: decoded (it may be a reference), then let go
    logic        e_store_valid [N];
    logic [2:0]  e_store [N];
    logic [31:0] e_start [N];
    logic [4:0]  head, tail, next_go;        // next_go: the next to decode
    logic [5:0]  count;                      // entries head..tail
    logic [1:0]  active;                     // decoding or decoded, not shown

    // Time stamps waiting for their picture: the stream byte their packet's
    // payload began at.
    logic [31:0] q_at [N];
    logic [32:0] q_pts [N];
    logic [4:0]  q_head, q_tail;
    logic [5:0]  q_count;

    // ------------------------------------------------------------------
    // The scanner's state.
    logic [31:0] es_pos;
    logic [23:0] shift;                      // the last three bytes
    logic        code_on;                    // collecting a header after a start code
    logic [7:0]  code;
    logic [3:0]  hdr_n;
    logic [63:0] hdr;
    logic [31:0] code_at;
    logic        pic_open;
    logic [9:0]  cur_tref;
    logic [2:0]  cur_type;
    logic signed [35:0] cur_pts;
    logic [31:0] cur_start;
    logic signed [35:0] gop_base;
    logic [21:0] vbv;                        // bytes
    logic [32:0] pack_scr;
    logic        pack_open;

    // Work the scanner hands to the sequencer (the stream waits meanwhile):
    // a header (its code, its bytes, where its start code was), a picture ended.
    logic        do_header, do_finish;
    logic [7:0]  hcode;
    /* verilator lint_off UNUSEDSIGNAL */
    logic [63:0] hbytes;                     // (a picture header uses two bytes, a group's four)
    /* verilator lint_on UNUSEDSIGNAL */
    logic [31:0] hat;
    logic        cur_groupless, retime_first;
    logic [5:0]  waiting;                    // complete pictures not yet decoding

    assign es_out_data = es_in_data;
    logic        busy;                       // the sequencer is working

    // held(): from the first picture not yet decoding, or the one arriving.
    logic [31:0] first_held;
    always_comb begin
        first_held = es_pos;
        if (waiting != 6'd0) first_held = e_start[next_go];
        else if (pic_open) first_held = cur_start;
        room = !have_seq || (es_pos - first_held) < 32'(vbv);
    end

    // ------------------------------------------------------------------
    // The sequencer: one job at a time, a table entry a clock.
    typedef enum logic [3:0] {S_IDLE, S_PTS, S_RETIME, S_PUSH, S_SHOW, S_SHOWN, S_CLEARG,
                              S_RUN_MIN, S_RUN_NEXT, S_RUN_END} seq_t;
    seq_t sq;
    logic [5:0]  i;                          // entries scanned
    logic [4:0]  at;                         // ring index
    logic [1:0]  ticks;                      // periods come and not yet shown (a shorter period can bring two at once)
    logic        step_pending;               // a step asked and not yet shown
    logic        step_ready;                 // there is a picture for a step
    logic        looked;                     // step_ready is this idle spell's
    logic        run_pending;
    logic        best_valid;
    logic [4:0]  best;
    logic signed [35:0] best_pts;
    logic signed [35:0] run_cur;
    logic [15:0] run_after;
    logic [1:0]  run_dup;                    // copies of the candidate seen (saturates)

    // The stream waits while the sequencer works, and in the clock it starts
    // a period or a run (what came before that is all in the table first).
    logic        scan_stall, step_now;
    assign step_now = step_pending && step_ready;
    assign scan_stall = busy || do_header || do_finish || (sq == S_IDLE && (ticks != 2'd0 || step_now || run_pending));
    // (a picture end waiting for a place in a full table does not count: the registers do not wait on it, as
    // the stream itself waits until a period frees a place)
    assign settled = !do_header && !(do_finish && count != 6'(N)) &&
                     sq != S_PTS && sq != S_RETIME && sq != S_PUSH && sq != S_CLEARG;
    assign es_out_valid = es_in_valid && !scan_stall;
    assign es_in_ready = es_out_ready && !scan_stall;
    logic [21:0] tp;                         // tref x period
    logic signed [35:0] run_gap;             // the candidate's distance from a period on
    assign run_gap = best_pts - run_cur - $signed({24'd0, period90});

    // The display clock.
    logic        displaying;
    logic signed [47:0] show_acc;
    logic [47:0] per;
    assign per = 48'(period90) * 48'(HZ);

    // The decoder's references.
    logic        older_valid, newer_valid;
    logic [2:0]  older, newer;
    logic [11:0] older_size, newer_size;
    logic        decoding_valid;
    logic [4:0]  decoding;                   // the entry being decoded

    // A store no one needs, for the picture next_go.
    logic [6:0]  used;
    logic        free_valid;
    logic [2:0]  free_store;
    always_comb begin
        used = '0;
        if (shown_valid) used[shown_store] = 1'b1;
        if (plane_valid) used[plane_store] = 1'b1;
        if (newer_valid) used[newer] = 1'b1;
        if (older_valid && pic_type != 3'd1 && pic_type != 3'd2) used[older] = 1'b1;   // (kept unless an I or P picture is next)
        for (int k = 0; k < N; ++k) begin
            logic [4:0] off;                 // (5 bits: the ring wraps)
            off = 5'(k) - head;
            if ((e_state[k] == DECODING || e_state[k] == DECODED) && e_store_valid[k] && {1'b0, off} < count) used[e_store[k]] = 1'b1;
        end
        free_valid = 1'b0; free_store = '0;
        for (int k = 6; k >= 0; --k) if (!used[k]) begin free_valid = 1'b1; free_store = 3'(k); end
    end

    // Can the parser's picture start?
    logic        go_ready, go_needs_store;
    always_comb begin
        go_needs_store = !pic_noseq;
        go_ready = pic_valid && !decoding_valid && active < 2'd3 && waiting != 6'd0
                   && (!go_needs_store || free_valid) && !flush;
        pic_refs_ok = pic_type == 3'd1
                   || (pic_type == 3'd2 && newer_valid && newer_size == {mbw, mbh})
                   || (pic_type == 3'd3 && newer_valid && older_valid && newer_size == {mbw, mbh} && older_size == {mbw, mbh});
    end
    assign pic_go = go_ready;
    assign fwd_store = pic_type == 3'd2 ? newer : older;
    assign bwd_store = newer;

    // clock_of(t) >> 5 for A0: the driver's clock at a time stamp.
    logic [14:0] a0_of;
    /* verilator lint_off UNUSEDSIGNAL */
    always_comb begin
        logic [32:0] d;
        logic signed [33:0] sd, q;
        logic [31:0] c;
        d = 33'(run_cur) - map_scr;
        sd = d[32] ? $signed({1'b1, d}) : $signed({1'b0, d});
        q = sd < 0 ? -((-sd) >>> 2) : sd >>> 2;
        c = 32'({map_clock, 5'd0}) + 32'(q);
        a0_of = c[19:5];
    end
    /* verilator lint_on UNUSEDSIGNAL */

    always_ff @(posedge clk) begin
        logic drop_done, drop_group;         // one let go as its decoding ends; one let go at a group's end
        logic tick, untick;                  // a period comes; one is taken
        tick = 1'b0; untick = 1'b0;
        show <= 1'b0; empty <= 1'b0; run_done <= 1'b0;
        if (run_req) run_pending <= 1'b1;

        // ---- The display clock: off (or a flush), then on, as one register write gives them.
        if (flush || display_off || display_step) displaying <= 1'b0;
        if (flush || display_off || display_on) step_pending <= 1'b0;
        if (display_step && !display_on) step_pending <= 1'b1;
        if (display_on && !(displaying && !flush && !display_off)) begin
            displaying <= 1'b1;
            show_acc <= $signed(per) - $signed(48'd1800 * 48'(HZ));
        end else if (displaying && period90 != 12'd0) begin
            if (show_acc + 48'sd90000 >= $signed(per)) begin
                show_acc <= show_acc + 48'sd90000 - $signed(per);
                tick = 1'b1;
            end else show_acc <= show_acc + 48'sd90000;
        end
        if (field_start) begin plane_valid <= shown_valid; plane_store <= shown_store; end

        // ---- Packs and the driver's clock.
        // (a clock given with a pack in the same clock is for the pack before)
        if (clock_given && pack_open) begin map_scr <= pack_scr; map_clock <= clock_value; mapped <= 1'b1; pack_open <= 1'b0; end
        if (pack) begin pack_scr <= scr; pack_open <= 1'b1; end

        // ---- The parser takes a picture; ends one.
        if (pic_go) begin
            if (e_tref[next_go] != pic_tref || e_type[next_go] != pic_type) pairing_error <= 1'b1;
            e_state[next_go] <= DECODING;
            e_store_valid[next_go] <= !pic_noseq;
            e_store[next_go] <= free_store;
            cur_store <= free_store;
            decoding_valid <= 1'b1; decoding <= next_go;
            next_go <= next_go + 5'd1;
            waiting <= waiting - 6'd1;
            // An I or P picture lets the older reference go, decoded or not (the model's rule).
            if (pic_type == 3'd1 || pic_type == 3'd2) older_valid <= 1'b0;
        end
        if (pic_valid && !pic_noseq && !free_valid && !decoding_valid && active < 2'd3 && waiting != 6'd0 && stalls_store != 16'hFFFF)
            stalls_store <= stalls_store + 16'd1;
        drop_done = 1'b0; drop_group = 1'b0;
        if (pic_done && decoding_valid) begin
            e_state[decoding] <= e_drop[decoding] ? GONE : DECODED;
            drop_done = e_drop[decoding];
            decoding_valid <= 1'b0;
            if (pic_decoded && (e_type[decoding] == 3'd1 || e_type[decoding] == 3'd2)) begin
                older_valid <= newer_valid; older <= newer; older_size <= newer_size;
                newer_valid <= 1'b1; newer <= e_store[decoding]; newer_size <= {mbw, mbh};
            end
        end

        // ---- The scanner: a byte into the stream buffer.
        if (es_in_valid && es_in_ready) begin
            logic [31:0] sh;                 // the last four
            logic [3:0]  n;
            logic [63:0] h;
            sh = {shift, es_in_data};
            shift <= sh[23:0];
            es_pos <= es_pos + 32'd1;
            if (es_in_pts_valid) begin
                if (q_count == 6'(N)) begin q_head <= q_head + 5'd1; if (stalls_table != 16'hFFFF) stalls_table <= stalls_table + 16'd1; end   // the oldest dropped
                q_at[q_tail] <= es_pos; q_pts[q_tail] <= es_in_pts; q_tail <= q_tail + 5'd1;
                if (q_count != 6'(N)) q_count <= q_count + 6'd1;
            end
            // A header's bytes, then the work it gives.
            n = hdr_n; h = hdr;
            if (code_on && hdr_n < 4'd8) begin
                h = {hdr[55:0], es_in_data}; n = hdr_n + 4'd1;
                hdr <= h; hdr_n <= n;
                if (n == 4'd8 || (code == 8'h00 && n == 4'd2)) begin
                    code_on <= 1'b0; do_header <= 1'b1; hcode <= code; hbytes <= h; hat <= code_at;
                end
            end
            if (sh[31:8] == 24'h000001 && !(sh[7:0] <= 8'hAF && sh[7:0] != 8'h00)) begin
                if (pic_open && (sh[7:0] == 8'h00 || sh[7:0] == 8'hB3 || sh[7:0] == 8'hB8 || sh[7:0] == 8'hB7)) do_finish <= 1'b1;
                code_on <= 1'b1; code <= sh[7:0]; hdr_n <= '0; code_at <= es_pos - 32'd3;
            end
        end

        // ---- The sequencer.
        unique case (sq)
            S_IDLE: begin
                busy <= 1'b0;
                if (do_header) begin
                    do_header <= 1'b0;
                    unique case (hcode)
                        8'hB3: begin
                            width <= hbytes[63:52]; height <= hbytes[51:40];
                            aspect <= hbytes[39:36]; rate <= hbytes[35:32];
                            vbv <= 22'(hbytes[12:3]) * 22'd2048;
                            have_seq <= 1'b1;
                        end
                        8'hB8: begin
                            tc_drop <= hbytes[63]; tc_h <= hbytes[62:58]; tc_m <= hbytes[57:52];
                            tc_s <= hbytes[50:45]; tc_p <= hbytes[44:39];
                            gop_base <= -36'sd1;
                            sq <= S_CLEARG; i <= '0; at <= head; busy <= 1'b1;
                        end
                        8'h00: begin
                            cur_tref <= hbytes[15:6]; cur_type <= hbytes[5:3]; cur_pts <= -36'sd1; cur_start <= hat;
                            pic_open <= 1'b1;
                            sq <= S_PTS; busy <= 1'b1;
                        end
                        default: ;
                    endcase
                end else if (do_finish && count != 6'(N)) begin
                    do_finish <= 1'b0;
                    pic_open <= 1'b0;
                    busy <= 1'b1;
                    tp <= 22'(cur_tref) * 22'(period90);
                    sq <= S_RETIME; i <= '0; at <= head; retime_first <= 1'b1;
                end else if (ticks != 2'd0) begin
                    untick = 1'b1; busy <= 1'b1;
                    best_valid <= 1'b0; i <= '0; at <= head; sq <= S_SHOW;
                end else if (step_now) begin
                    step_pending <= display_step && !display_on; busy <= 1'b1;
                    best_valid <= 1'b0; i <= '0; at <= head; sq <= S_SHOW;
                end else if (run_pending && (!step_pending || looked)) begin   // (a step looks first: runs back to back would keep it out)
                    run_pending <= 1'b0; busy <= 1'b1;
                    best_valid <= 1'b0; run_dup <= '0; i <= '0; at <= head; sq <= S_RUN_MIN;
                end else if (count != 6'd0 && e_state[head] == GONE) begin
                    head <= head + 5'd1; count <= count - 6'd1;   // the ring's head past what has been shown
                end else if (do_finish) begin
                    // The table full: the picture waits for a period to free a place (the periods go on).
                    if (stalls_table != 16'hFFFF) stalls_table <= stalls_table + 16'd1;
                end
            end
            // The packet's time stamp for the picture: the last whose payload
            // began at or before its start code.
            S_PTS: begin
                if (q_count != 6'd0 && q_at[q_head] <= cur_start) begin
                    cur_pts <= 36'(q_pts[q_head]);
                    q_head <= q_head + 5'd1; q_count <= q_count - 6'd1;
                end else sq <= S_IDLE;
            end
            // The picture complete: its time, and the group's pictures before it.
            S_RETIME: begin
                if (retime_first) begin
                    retime_first <= 1'b0;
                    if (cur_pts >= 0) gop_base <= cur_pts - 36'(tp);
                    else if (gop_base >= 0) cur_pts <= gop_base + 36'(tp);
                    else cur_groupless <= 1'b1;
                    if (cur_pts < 0) begin sq <= S_PUSH; end
                end else if (i == count) sq <= S_PUSH;
                else begin
                    if (e_groupless[at] && e_state[at] != GONE) begin
                        e_pts[at] <= gop_base + 36'(22'(e_tref[at]) * 22'(period90));
                        e_groupless[at] <= 1'b0;
                    end
                    i <= i + 6'd1; at <= at + 5'd1;
                end
            end
            S_PUSH: begin
                e_state[tail] <= WAITING; e_tref[tail] <= cur_tref; e_type[tail] <= cur_type;
                e_pts[tail] <= cur_pts; e_groupless[tail] <= cur_groupless; e_start[tail] <= cur_start; e_drop[tail] <= 1'b0;
                e_store_valid[tail] <= 1'b0;
                tail <= tail + 5'd1; count <= count + 6'd1; waiting <= waiting + 6'd1 - (pic_go ? 6'd1 : 6'd0);
                cur_groupless <= 1'b0;
                sq <= S_IDLE;
            end
            S_CLEARG: begin
                if (i == count) sq <= S_IDLE;
                else begin
                    // A picture of the group before still untimed will never be shown: let it go,
                    // or (not yet decoded: it may be a reference) let it go when it is.
                    if (e_groupless[at] && e_state[at] != GONE) begin
                        if (e_state[at] == DECODED || (pic_done && decoding_valid && decoding == at)) begin
                            e_state[at] <= GONE; drop_group = 1'b1;
                        end else e_drop[at] <= 1'b1;
                    end
                    e_groupless[at] <= 1'b0; i <= i + 6'd1; at <= at + 5'd1;
                end
            end
            // A period: the decoded picture with the earliest time.
            S_SHOW: begin
                if (i == count) sq <= S_SHOWN;
                else begin
                    if (e_state[at] == DECODED && e_pts[at] >= 0 && (!best_valid || e_pts[at] < best_pts)) begin
                        best_valid <= 1'b1; best <= at; best_pts <= e_pts[at];
                    end
                    i <= i + 6'd1; at <= at + 5'd1;
                end
            end
            S_SHOWN: begin
                if (best_valid) begin
                    show <= 1'b1; show_type <= e_type[best];
                    shown_valid <= e_store_valid[best]; shown_store <= e_store[best];
                    e_state[best] <= GONE;
                end else empty <= 1'b1;
                sq <= S_IDLE;
            end
            // The run: the earliest time, then each next in order a period on.
            S_RUN_MIN: begin
                if (i == count) begin
                    if (!best_valid) begin run_any <= 1'b0; run_a4 <= '0; run_done <= 1'b1; sq <= S_IDLE; end
                    else begin
                        run_any <= 1'b1; run_cur <= best_pts; run_after <= '0;
                        if (run_dup > 2'd1) sq <= S_RUN_END;
                        else begin best_valid <= 1'b0; run_dup <= '0; i <= '0; at <= head; sq <= S_RUN_NEXT; end
                    end
                end else begin
                    if (e_state[at] != GONE && e_pts[at] >= 0) begin
                        if (!best_valid || e_pts[at] < best_pts) begin best_valid <= 1'b1; best_pts <= e_pts[at]; run_dup <= 2'd1; end
                        else if (e_pts[at] == best_pts && run_dup != 2'd3) run_dup <= run_dup + 2'd1;
                    end
                    i <= i + 6'd1; at <= at + 5'd1;
                end
            end
            S_RUN_NEXT: begin
                if (i == count) begin
                    if (best_valid && run_gap <= 36'sd2 && run_gap >= -36'sd2) begin
                        run_cur <= best_pts; run_after <= run_after + 16'd1;
                        if (run_dup > 2'd1) sq <= S_RUN_END;
                        else begin best_valid <= 1'b0; run_dup <= '0; i <= '0; at <= head; end
                    end else sq <= S_RUN_END;
                end else begin
                    if (e_state[at] != GONE && e_pts[at] >= 0 && e_pts[at] > run_cur) begin
                        if (!best_valid || e_pts[at] < best_pts) begin best_valid <= 1'b1; best_pts <= e_pts[at]; run_dup <= 2'd1; end
                        else if (e_pts[at] == best_pts && run_dup != 2'd3) run_dup <= run_dup + 2'd1;
                    end
                    i <= i + 6'd1; at <= at + 5'd1;
                end
            end
            S_RUN_END: begin
                run_a0 <= a0_of; run_a4 <= run_after; run_done <= 1'b1;
                sq <= S_IDLE;
            end
            default: sq <= S_IDLE;
        endcase
        if (tick && !untick && ticks != 2'd3) ticks <= ticks + 2'd1;
        else if (untick && !tick) ticks <= ticks - 2'd1;
        begin
            // Something decoded with a time, and the decoder as far ahead as it goes (as the table stood in an
            // idle clock: nothing between it and the scan takes a decoded picture away).
            logic timed;
            timed = 1'b0;
            for (int k = 0; k < N; ++k) begin
                logic [4:0] off;
                off = 5'(k) - head;
                if (e_state[k] == DECODED && !e_pts[k][35] && {1'b0, off} < count) timed = 1'b1;
            end
            looked <= sq == S_IDLE;
            step_ready <= sq == S_IDLE && timed && !decoding_valid && (active == 2'd3 || waiting == 6'd0);
        end
        active <= active + (pic_go ? 2'd1 : 2'd0) - (sq == S_SHOWN && best_valid ? 2'd1 : 2'd0)
                  - (drop_done ? 2'd1 : 2'd0) - (drop_group ? 2'd1 : 2'd0);

        if (clear_shown) shown_valid <= 1'b0;
        if (reset || flush) begin
            sq <= S_IDLE; busy <= 1'b0; head <= '0; tail <= '0; next_go <= '0; count <= '0; active <= '0; waiting <= '0;
            q_head <= '0; q_tail <= '0; q_count <= '0;
            code_on <= 1'b0; pic_open <= 1'b0; do_header <= 1'b0; do_finish <= 1'b0; cur_groupless <= 1'b0;
            have_seq <= 1'b0; gop_base <= -36'sd1; mapped <= 1'b0; pack_open <= 1'b0;
            shift <= '1;                     // (a start code cut by a flush is none, as for the parser)
            older_valid <= 1'b0; newer_valid <= 1'b0; decoding_valid <= 1'b0;
            ticks <= '0; run_pending <= 1'b0; step_ready <= 1'b0;
        end
        if (reset) begin
            es_pos <= '0; displaying <= 1'b0; shown_valid <= 1'b0; plane_valid <= 1'b0; pairing_error <= 1'b0;
            step_pending <= 1'b0; looked <= 1'b0;
            stalls_table <= '0; stalls_store <= '0; width <= '0; height <= '0; aspect <= '0; rate <= '0;
            tc_h <= '0; tc_m <= '0; tc_s <= '0; tc_p <= '0; tc_drop <= 1'b0; vbv <= '0; map_scr <= '0; map_clock <= '0;
        end
    end
endmodule
