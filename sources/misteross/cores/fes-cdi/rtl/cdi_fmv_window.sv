// SPDX-License-Identifier: GPL-3.0-or-later
// The FMV plane's window and the CDI 490's switch: the decoded picture
// shown where the MCD212 asks for the outside picture (its VSD,
// `ext_video`), the MCD212's own pixel everywhere else.
//
// The window's rules (the board model's; every one a CHOICE, as the
// board's documents are not to hand; the registers from fmvll's display
// test and the drivers):
//   - the plane's origin is the MCD212's first shown pixel: x counts the
//     shown double-resolution pixels of a line, the line the shown lines of
//     the field (h6C-h72, "FMV plane up/down/left/right", are taken to be
//     the calibration that makes it so, and are storage only);
//   - h74 the window's first line (field lines), h76 its first pixel in
//     pairs of double-resolution pixels, h78 its height in field lines,
//     h7A its width in pairs, h7C the picture's first line in it, h7E the
//     picture's first pixel; each the register's whole storage word;
//   - one picture pixel is two double-resolution pixels, the second the
//     mean of it and the next picture pixel (the last pixel of the picture
//     with itself); one picture line a field line; chrominance from the
//     4:2:0 sample over the pixel;
//   - colour by ITU-R 601 with the studio range kept (luminance 16 is the
//     MCD212's black 16), in integers: for the two pixels' sums Ys, Cbs,
//     Crs (a pixel taken twice for the first of a pair) less 256 for each
//     chrominance, R = (65536 Ys + 91881 Crs + 65536) >> 17, G = (65536 Ys
//     - 22553 Cbs - 46802 Crs + 65536) >> 17, B = (65536 Ys + 116130 Cbs +
//     65536) >> 17, each limited to 0..255 (the shift rounding down);
//   - outside the window, outside the picture, or with no picture: the
//     border, the low bytes of h66, h68, h6A as red, green, blue;
//   - the picture and the registers are taken at a field's start (the
//     clock after `field_start`, when the decoder has given its plane), for
//     the whole field, so a register written during a field takes effect at
//     the next (the drivers write them in bursts, at any point of a field);
//   - the picture's size is its own (`plane_width`/`plane_height`, its
//     stores' layout `plane_mbw`/`plane_mbh`, as it was decoded), so a
//     size change does not move a picture still shown.
//
// How: each line's pixels are read from the picture store a line ahead,
// into one of two line buffers: the luminance words of the picture's row
// the window covers, then the chrominance rows', in bursts of up to 15
// words on its own read port (each held until rd_ack, the words on rd_valid
// in the order asked, with any latency). The next burst is asked as soon as
// one is acknowledged, before its words are in, so a line does not wait for
// the memory's latency once a burst: The 7th Guest's film, 368 pixels wide
// over a busy base picture, took longer than a line's time when each burst
// waited for the last one's words. While a line is shown, its pixels
// are made one a clock into a short queue ahead of the MCD212, so the
// switch adds no delay: a shown pixel takes the queue's head in its own
// clock. Line k is fetched once line k - 2 has been shown (the first two
// at the field's start), and made once line k - 1 has been shown and it
// is fetched. A shown pixel that finds the queue empty (the memory too
// slow) sets `late`, and that line shows the border from there on.
module cdi_fmv_window (
    input  logic        clk,
    input  logic        reset,
    // The MCD212's picture, as it leaves the part (all in one clock).
    input  logic        pixel_ce,
    input  logic        hblank,
    input  logic        vblank,
    input  logic        vsync,
    input  logic        ext_video,
    input  logic [7:0]  in_red,
    input  logic [7:0]  in_green,
    input  logic [7:0]  in_blue,
    // The switch's output, in the same clock.
    output logic [7:0]  red,
    output logic [7:0]  green,
    output logic [7:0]  blue,
    output logic        field_start,         // a clock after vsync rises: the decoder's field
    output logic        late,                // (sticky) a line's pixels not made in time
    // The registers' storage words.
    /* verilator lint_off UNUSEDSIGNAL */
    input  logic [15:0] border_r,
    input  logic [15:0] border_g,
    input  logic [15:0] border_b,
    /* verilator lint_on UNUSEDSIGNAL */
    input  logic [15:0] win_y,
    input  logic [15:0] win_x,
    input  logic [15:0] win_h,
    input  logic [15:0] win_w,
    input  logic [15:0] src_y,
    input  logic [15:0] src_x,
    // The picture the plane shows this field.
    input  logic        plane_valid,
    input  logic [2:0]  plane_store,
    input  logic [5:0]  plane_mbw,
    input  logic [5:0]  plane_mbh,
    input  logic [11:0] plane_width,
    input  logic [11:0] plane_height,
    input  logic [6:0][23:0] store_base,
    // The picture stores.
    output logic        rd_req,
    output logic [23:0] rd_addr,
    output logic [3:0]  rd_len,
    input  logic        rd_ack,
    input  logic        rd_valid,
    input  logic [15:0] rd_data
);
    // ---- The field.
    logic vsync_was, take;
    always_ff @(posedge clk) begin
        vsync_was <= vsync;
        field_start <= vsync && !vsync_was;
        take <= field_start;
        if (reset) begin vsync_was <= 1'b1; field_start <= 1'b0; take <= 1'b0; end
    end
    // What the field shows, taken at its start.
    logic        f_valid;
    logic [23:0] f_base, f_border;
    logic [5:0]  f_mbw, f_mbh;
    logic [11:0] f_w, f_h;                   // the picture's size, within its stores
    logic [15:0] f_y, f_x, f_wh, f_ww, f_sy, f_sx;
    always_ff @(posedge clk) begin
        if (take) begin
            f_valid <= plane_valid; f_base <= store_base[plane_store]; f_mbw <= plane_mbw; f_mbh <= plane_mbh;
            f_w <= plane_width < {2'b00, plane_mbw, 4'h0} ? plane_width : {2'b00, plane_mbw, 4'h0};
            f_h <= plane_height < {2'b00, plane_mbh, 4'h0} ? plane_height : {2'b00, plane_mbh, 4'h0};
            f_border <= {border_r[7:0], border_g[7:0], border_b[7:0]};
            f_y <= win_y; f_x <= win_x; f_wh <= win_h; f_ww <= win_w; f_sy <= src_y; f_sx <= src_x;
        end
        if (reset) begin
            f_valid <= 1'b0; f_base <= '0; f_border <= '0; f_mbw <= '0; f_mbh <= '0; f_w <= '0; f_h <= '0;
            f_y <= '0; f_x <= '0; f_wh <= '0; f_ww <= '0; f_sy <= '0; f_sx <= '0;
        end
    end

    // A line's place in the picture: whether the window and the picture cover it, and the picture's row.
    function automatic logic [17:0] row_of(input logic [9:0] k);
        return 18'(f_sy) + 18'(k) - 18'(f_y);
    endfunction
    function automatic logic covers(input logic [9:0] k);
        return f_valid && {8'd0, k} >= {2'd0, f_y} && {8'd0, k} - {2'd0, f_y} < {2'd0, f_wh} && row_of(k) < 18'(f_h);
    endfunction

    // ---- The line buffers: by line (its number's low bit), the luminance and each chrominance in an even and an
    // odd bank by pixel, so a pixel and the next are read in one clock.
    logic [7:0] y_even [512], y_odd [512];
    logic [7:0] cb_even [256], cb_odd [256], cr_even [256], cr_odd [256];

    // ---- Shown pixels and lines.
    wire shown = pixel_ce && !hblank && !vblank;
    logic       line_open;                   // a pixel of this line has been shown
    wire        line_end = line_open && hblank;
    logic [9:0] lines_shown;                 // lines shown this field

    // ---- The fetch.
    typedef enum logic [1:0] {F_IDLE, F_PLACE, F_PLAN, F_FETCH} fstate_t;
    fstate_t     fs;
    logic [9:0]  f_line;                     // the line being fetched (or next); the lines before it are fetched
    logic        f_again;                    // a field started: fetch from its first line once what is asked is in
    logic [8:0]  f_row;                      // the line's picture row
    logic [8:1]  f_last;                     // the last picture pixel the window needs (its pair)
    // Of the asking and of the words coming in: the segment (0 luminance, 1 Cb, 2 Cr), its next word and its
    // last (in its row).
    logic        a_on;                       // more of the line to ask for
    logic [1:0]  a_seg, seg;
    logic [7:0]  a_at, a_end, w_at, w_end;
    logic [23:0] row_y, row_cb, row_cr;      // each row's first word
    logic [8:0]  owed;                       // words acknowledged and still to come (a line's at most: 496)
    logic        f_sel;
    wire  [16:0] want_last = 17'(f_sx) + 17'(f_ww);
    wire  [3:0]  a_n = a_end - a_at >= 8'd14 ? 4'd15 : 4'(a_end - a_at + 8'd1);
    wire         a_seg_end = a_end - a_at < 8'd15;
    always_ff @(posedge clk) begin
        rd_req <= rd_req && !rd_ack;
        if (rd_valid) begin
            if (seg == 2'd0) begin y_even[{f_sel, w_at}] <= rd_data[7:0]; y_odd[{f_sel, w_at}] <= rd_data[15:8]; end
            else if (seg == 2'd1) begin cb_even[{f_sel, w_at[6:0]}] <= rd_data[7:0]; cb_odd[{f_sel, w_at[6:0]}] <= rd_data[15:8]; end
            else begin cr_even[{f_sel, w_at[6:0]}] <= rd_data[7:0]; cr_odd[{f_sel, w_at[6:0]}] <= rd_data[15:8]; end
            if (w_at != w_end) w_at <= w_at + 8'd1;
            else begin seg <= seg + 2'd1; w_at <= {1'b0, f_sx[8:2]}; w_end <= {1'b0, f_last[8:2]}; end
        end
        owed <= owed + (rd_req && rd_ack ? 9'(rd_len) : 9'd0) - (rd_valid && owed != 9'd0 ? 9'd1 : 9'd0);
        unique case (fs)
            F_IDLE: if (f_again) begin f_again <= 1'b0; f_line <= '0; end
                    else if (f_line <= lines_shown + 10'd1 && f_line != 10'h3FF) fs <= F_PLACE;
            F_PLACE: begin
                // (the window covers a pixel of the picture: one at h7E or after, before the picture's width)
                f_row <= 9'(row_of(f_line));
                f_sel <= f_line[0];
                f_last <= want_last < 17'(f_w) - 17'd1 ? want_last[8:1] : 8'((17'(f_w) - 17'd1) >> 1);
                if (covers(f_line) && f_ww != 16'd0 && {1'b0, f_sx} < 17'(f_w)) fs <= F_PLAN;
                else begin f_line <= f_line + 10'd1; fs <= F_IDLE; end
            end
            F_PLAN: begin
                row_y <= f_base + 24'(f_row) * 24'({f_mbw, 3'd0});
                row_cb <= f_base + 24'(f_mbw) * 24'(f_mbh) * 24'd128 + 24'(f_row[8:1]) * 24'({f_mbw, 2'd0});
                row_cr <= f_base + 24'(f_mbw) * 24'(f_mbh) * 24'd160 + 24'(f_row[8:1]) * 24'({f_mbw, 2'd0});
                seg <= 2'd0; w_at <= f_sx[8:1]; w_end <= f_last;
                a_on <= 1'b1; a_seg <= 2'd0; a_at <= f_sx[8:1]; a_end <= f_last;
                fs <= F_FETCH;
            end
            F_FETCH: if (a_on && !f_again) begin
                if (!rd_req || rd_ack) begin
                    rd_req <= 1'b1;
                    rd_addr <= (a_seg == 2'd0 ? row_y : a_seg == 2'd1 ? row_cb : row_cr) + 24'(a_at);
                    rd_len <= a_n;
                    if (!a_seg_end) a_at <= a_at + 8'd15;
                    else begin a_seg <= a_seg + 2'd1; a_at <= {1'b0, f_sx[8:2]}; a_end <= {1'b0, f_last[8:2]}; a_on <= a_seg != 2'd2; end
                end
            end else if (!rd_req && owed == 9'd0) begin
                // (a field started under way: the rest is not asked, and the line does not count)
                if (!f_again) f_line <= f_line + 10'd1;
                fs <= F_IDLE;
            end
        endcase
        if (take) f_again <= 1'b1;
        if (reset) begin fs <= F_IDLE; rd_req <= 1'b0; f_again <= 1'b0; f_line <= '0; owed <= '0; seg <= '0; a_on <= 1'b0; end
    end
    // The lines fetched this field (none until the fetch has started again on its first).
    wire [9:0] fetched = f_again ? 10'd0 : f_line;

    // ---- Making a line's pixels: x into the queue, one a clock, through the line buffers and the colour sums.
    localparam int QUEUE = 8;
    logic [23:0] queue [QUEUE];
    logic [2:0]  q_head, q_tail;
    logic [3:0]  q_count;
    logic [9:0]  p_line;                     // the line being made (or next)
    logic        p_wait, p_run, p_covers;
    logic [9:0]  p_x;
    logic        s1_valid, s1_in, s1_pxodd, s1_same, s1_caodd, s1_csame;
    logic        s2_valid, s2_in;
    logic [8:0]  s2_ys;
    logic signed [9:0] s2_bs, s2_rs;
    logic        s3_valid, s3_in;
    logic signed [27:0] s3_r, s3_g, s3_b;
    logic [7:0]  ye, yo, cbe, cbo, cre, cro;
    wire  [2:0]  in_flight = 3'(s1_valid) + 3'(s2_valid) + 3'(s3_valid);
    wire         issue = p_run && p_x != 10'h3FF && 5'(q_count) + 5'(in_flight) < 5'(QUEUE);
    // The issued pixel's place.
    wire  [18:0] dx = 19'(p_x) - {1'b0, f_x, 1'b0};
    wire         in_x = !dx[18] && dx[17:0] < {1'b0, f_ww, 1'b0};
    wire  [17:0] px = 18'(f_sx) + 18'(dx[17:1]);
    wire         in_px = p_covers && in_x && px < 18'(f_w);
    wire  [8:0]  pxa = px[8:0];
    wire  [8:0]  qa = dx[0] && px + 18'd1 < 18'(f_w) ? pxa + 9'd1 : pxa;
    wire  [7:0]  ca = pxa[8:1], cq = qa[8:1];
    always_ff @(posedge clk) begin
        ye <= y_even[{p_line[0], pxa[0] ? qa[8:1] : pxa[8:1]}];
        yo <= y_odd[{p_line[0], pxa[8:1]}];
        cbe <= cb_even[{p_line[0], ca[0] ? cq[7:1] : ca[7:1]}];
        cbo <= cb_odd[{p_line[0], ca[7:1]}];
        cre <= cr_even[{p_line[0], ca[0] ? cq[7:1] : ca[7:1]}];
        cro <= cr_odd[{p_line[0], ca[7:1]}];
    end
    // The two pixels from the banks.
    wire [7:0] y_a = s1_pxodd ? yo : ye;
    wire [7:0] y_b = s1_same ? y_a : s1_pxodd ? ye : yo;
    wire [7:0] cb_a = s1_caodd ? cbo : cbe;
    wire [7:0] cb_b = s1_csame ? cb_a : s1_caodd ? cbe : cbo;
    wire [7:0] cr_a = s1_caodd ? cro : cre;
    wire [7:0] cr_b = s1_csame ? cr_a : s1_caodd ? cre : cro;
    function automatic logic [7:0] limit(input logic signed [27:0] v);
        logic signed [27:0] r;
        r = (v + 28'sd65536) >>> 17;
        return r < 0 ? 8'd0 : r > 28'sd255 ? 8'd255 : r[7:0];
    endfunction
    wire [23:0] made = s3_in ? {limit(s3_r), limit(s3_g), limit(s3_b)} : f_border;

    logic        broken;                     // this line found the queue empty: the border from there on
    logic        started;                    // a field has started (before it, the border)
    wire         take_pixel = shown && !broken && q_count != 4'd0;
    wire  [23:0] plane = broken || q_count == 4'd0 ? f_border : queue[q_head];
    assign {red, green, blue} = shown && ext_video ? plane : {in_red, in_green, in_blue};

    always_ff @(posedge clk) begin
        // The pipeline.
        s1_valid <= issue; s1_in <= in_px; s1_pxodd <= pxa[0]; s1_same <= qa == pxa; s1_caodd <= ca[0]; s1_csame <= cq == ca;
        s2_valid <= s1_valid; s2_in <= s1_in;
        s2_ys <= 9'(y_a) + 9'(y_b);
        s2_bs <= $signed(10'(cb_a) + 10'(cb_b)) - 10'sd256;
        s2_rs <= $signed(10'(cr_a) + 10'(cr_b)) - 10'sd256;
        s3_valid <= s2_valid; s3_in <= s2_in;
        s3_r <= $signed({3'b000, s2_ys, 16'h0000}) + 28'sd91881 * 28'(s2_rs);
        s3_g <= $signed({3'b000, s2_ys, 16'h0000}) - 28'sd22553 * 28'(s2_bs) - 28'sd46802 * 28'(s2_rs);
        s3_b <= $signed({3'b000, s2_ys, 16'h0000}) + 28'sd116130 * 28'(s2_bs);
        if (issue) p_x <= p_x + 10'd1;
        // The queue.
        if (s3_valid) begin queue[q_tail] <= made; q_tail <= q_tail + 3'd1; end
        if (take_pixel) q_head <= q_head + 3'd1;
        q_count <= q_count + (s3_valid ? 4'd1 : 4'd0) - (take_pixel ? 4'd1 : 4'd0);
        if (shown) begin
            line_open <= 1'b1;
            if (q_count == 4'd0 && !broken && started) begin broken <= 1'b1; late <= 1'b1; end
        end
        if (take) started <= 1'b1;
        // A line starts being made once the one before has been shown and it is fetched.
        if (p_wait && fetched > p_line) begin
            p_wait <= 1'b0; p_run <= 1'b1; p_x <= '0; p_covers <= covers(p_line);
        end
        if (line_end || take) begin
            // (what is in flight is the ended line's)
            line_open <= 1'b0; broken <= 1'b0;
            p_run <= 1'b0; p_wait <= 1'b1;
            s1_valid <= 1'b0; s2_valid <= 1'b0; s3_valid <= 1'b0;
            q_head <= '0; q_tail <= '0; q_count <= '0;
            lines_shown <= take ? 10'd0 : lines_shown + 10'd1;
            p_line <= take ? 10'd0 : p_line + 10'd1;
        end
        if (reset) begin
            line_open <= 1'b0; broken <= 1'b0; late <= 1'b0; p_run <= 1'b0; p_wait <= 1'b0; p_line <= '0; p_x <= '0;
            s1_valid <= 1'b0; s2_valid <= 1'b0; s3_valid <= 1'b0; q_head <= '0; q_tail <= '0; q_count <= '0;
            lines_shown <= '0; p_covers <= 1'b0; started <= 1'b0;
        end
    end
endmodule
