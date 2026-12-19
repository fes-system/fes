// SPDX-License-Identifier: GPL-3.0-or-later
// Macroblock reconstruction for the MPEG-1 video decoder (ISO 11172-2,
// 2.4.4): the coefficients dequantised, through the inverse DCT
// (cdi_fmv_idct), added to the prediction from the picture stores, limited
// to 0..255 and written back.
//
// The parser (not written yet) gives one record a macroblock, after its own
// work on the stream: the DC and motion vector predictions done, skipped
// macroblocks given records of their own, a full-pel vector already doubled.
// A record names the macroblock, whether it is intra, which predictions it
// uses (forward, backward, both or none), the two vectors in half pels of
// luminance, the quantiser scale and the coded block pattern. The coded
// blocks' coefficients follow on their own handshake, in block order: for
// each, (place in the zigzag scan, level) pairs, an intra block's DC first
// as its coefficient itself, the last pair marked.
//
// The standard's arithmetic (2.4.4.1-2.4.4.3), each rounding as it gives it:
//   - intra: (2 level qscale W) / 16; otherwise (2 level + sign) qscale W
//     / 16; "/" cuts toward zero; an even result moves one toward zero;
//     then limited to -2048..2047;
//   - chrominance vectors are the luminance ones / 2, toward zero; a vector
//     v moves v >> 1 whole pels (rounding down) and a half pel if v is odd;
//   - a half pel: (a + b + 1) >> 1 along one axis, (a + b + c + d + 2) >> 2
//     along both; forward and backward together: (f + b + 1) >> 1 of the
//     two predictions.
// CHOICE, where the standard leaves a stream's mistakes or the memory open:
//   - a pel outside the store (a vector past the picture's edge) is the
//     nearest one on the store's edge, the store being whole macroblocks;
//   - a non-intra macroblock with neither prediction is grey, 128;
//   - a "blank" record writes black (16 luminance, 128 chrominance): the
//     parser sends one for each macroblock of a picture it never decoded,
//     so a lost slice shows black rather than an older picture;
//   - a block's last pair may be marked "abandoned" (the stream went wrong
//     inside it): that block and the macroblock's later ones are taken as
//     not coded, so the earlier blocks stand, on the prediction, or on black
//     in an intra macroblock;
//   - the DC is taken as it comes, in 12 bits.
//
// The stores: seven, each a whole picture of luminance rows, then the Cb
// rows, then the Cr rows, one byte a pel, two pels a 16-bit word with the
// left one in the low byte (CHOICE). A store starts at store_base (in
// words). Reads are bursts along a row, one at a time: rd_addr and rd_len
// held with rd_req until rd_ack, then rd_len words on rd_valid, whatever the
// latency, the first in the clock after rd_ack at the earliest. Writes are
// single words, held until wr_ack. A picture is at most 31 macroblocks each
// way and 1023 in all (the widths of pw, ph and a store's size).
// A record whose prediction names a store with no picture in it is the
// parser's to settle: this unit reads whatever the store holds.
//
// Speed: the residual of each coded block (intake, 64 into the inverse DCT,
// about 130 there, 64 out) and the prediction's reads run at the same time,
// then 32 rows are added and 192 words written. Room to overlap more if the
// memory is slow: blocks one after another through the inverse DCT, and
// one read burst at a time.
module cdi_fmv_recon (
    input  logic        clk,
    input  logic        reset,
    input  logic        drop,               // drop the macroblock (a read burst under way is still taken in)
    // The picture.
    input  logic [5:0]  mbw,                 // width in macroblocks
    input  logic [5:0]  mbh,                 // height in macroblocks
    input  logic [6:0][23:0] store_base,     // each store's first word
    input  logic [2:0]  cur_store,           // the one being decoded (0-6)
    input  logic [2:0]  fwd_store,
    input  logic [2:0]  bwd_store,
    // The quantiser matrices, in natural order (not zigzag).
    input  logic        q_we,
    input  logic        q_intra,
    input  logic [5:0]  q_index,
    input  logic [7:0]  q_value,
    // A macroblock.
    input  logic        mb_valid,
    output logic        mb_ready,
    input  logic [5:0]  mb_x,
    input  logic [5:0]  mb_y,
    input  logic        mb_blank,
    input  logic        mb_intra,
    input  logic        mb_fwd,
    input  logic        mb_bwd,
    input  logic signed [12:0] mb_fx, mb_fy, mb_bx, mb_by,
    input  logic [4:0]  mb_qscale,
    input  logic [5:0]  mb_pattern,          // bit 5 is block 0
    // Its coefficients.
    input  logic        coef_valid,
    output logic        coef_ready,
    input  logic [5:0]  coef_index,          // place in the zigzag scan
    input  logic signed [11:0] coef_level,
    input  logic        coef_dc,             // an intra DC: the coefficient itself
    input  logic        coef_last,
    input  logic        coef_abandon,        // with coef_last
    // The stores.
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
    output logic        busy
);
    // ------------------------------------------------------------------
    // The zigzag scan (2.4.4.1, figure 2-D.8 order): place -> natural index.
    function automatic logic [5:0] zigzag(input logic [5:0] i);
        logic [383:0] t;
        t = {6'd63, 6'd62, 6'd55, 6'd47, 6'd54, 6'd61, 6'd60, 6'd53, 6'd46, 6'd39, 6'd31, 6'd38, 6'd45, 6'd52, 6'd59, 6'd58,
             6'd51, 6'd44, 6'd37, 6'd30, 6'd23, 6'd15, 6'd22, 6'd29, 6'd36, 6'd43, 6'd50, 6'd57, 6'd56, 6'd49, 6'd42, 6'd35,
             6'd28, 6'd21, 6'd14, 6'd7, 6'd6, 6'd13, 6'd20, 6'd27, 6'd34, 6'd41, 6'd48, 6'd40, 6'd33, 6'd26, 6'd19, 6'd12,
             6'd5, 6'd4, 6'd11, 6'd18, 6'd25, 6'd32, 6'd24, 6'd17, 6'd10, 6'd3, 6'd2, 6'd9, 6'd16, 6'd8, 6'd1, 6'd0};
        return t[i * 6 +: 6];
    endfunction

    logic [7:0] w_intra [64], w_non [64];
    always_ff @(posedge clk) if (q_we) begin
        if (q_intra) w_intra[q_index] <= q_value;
        else w_non[q_index] <= q_value;
    end

    // ------------------------------------------------------------------
    // The macroblock held.
    logic [5:0]  x_mb, y_mb;
    logic        intra, use_f, use_b;
    logic signed [12:0] fx, fy, bx, by;
    logic [4:0]  qscale;
    logic [5:0]  pattern;
    logic [5:0]  decoded;                    // blocks whose residual is added
    logic [7:0]  pel [32][16];               // rows 0-15 Y, 16-23 Cb, 24-31 Cr
    logic signed [8:0] res [6][64];

    typedef enum logic [2:0] {IDLE, WORK, ADD, WRITE} top_t;
    top_t top;
    logic pred_go, pred_done, res_go, res_done;
    logic [4:0] row;                         // ADD and WRITE
    logic [2:0] word;

    logic aborting;                          // a read burst to finish after a drop
    assign mb_ready = top == IDLE && ps == P_IDLE;
    assign busy = top != IDLE || ps != P_IDLE;

    // ------------------------------------------------------------------
    // The residual: coefficients in, dequantised, through the inverse DCT.
    typedef enum logic [2:0] {R_IDLE, R_NEXT, R_TAKE, R_FEED, R_DRAIN} res_t;
    res_t rs;
    logic [2:0] blk;                         // the block being taken
    logic [5:0] left;                        // coded blocks still to come, bit 5 block 0
    logic signed [11:0] coef [64];
    logic [63:0] have;
    logic [5:0] n;
    logic idct_in_valid, idct_in_ready, idct_out_valid, idct_out_ready;
    logic signed [11:0] idct_in;
    logic signed [8:0] idct_out;

    cdi_fmv_idct idct (
        .clk, .reset(reset || drop),
        .in_valid(idct_in_valid), .in_ready(idct_in_ready), .in_coef(idct_in),
        .out_valid(idct_out_valid), .out_ready(idct_out_ready), .out_pel(idct_out)
    );
    assign idct_in_valid = rs == R_FEED;
    assign idct_in = have[n] ? coef[n] : 12'sd0;
    assign idct_out_ready = rs == R_DRAIN;
    assign coef_ready = rs == R_TAKE;

    // Dequantising one pair.
    logic [5:0] nat;
    logic [7:0] weight;
    logic signed [27:0] num, quot, odd;
    logic signed [11:0] recon;
    always_comb begin
        nat = zigzag(coef_index);
        weight = intra ? w_intra[nat] : w_non[nat];
        num = intra ? 28'(coef_level) * 28'sd2
                    : 28'(coef_level) * 28'sd2 + (coef_level > 12'sd0 ? 28'sd1 : -28'sd1);
        num = num * 28'($signed({1'b0, qscale})) * 28'($signed({1'b0, weight}));
        quot = num < 0 ? -((-num) >>> 4) : num >>> 4;          // toward zero
        odd = quot != 0 && !quot[0] ? quot - (quot > 0 ? 28'sd1 : -28'sd1) : quot;
        recon = coef_dc ? coef_level : odd > 28'sd2047 ? 12'sd2047 : odd < -28'sd2048 ? -12'sd2048 : 12'(odd);
    end

    // The first coded block at or after b in left.
    function automatic logic [2:0] first_left(input logic [5:0] l);
        for (int b = 0; b < 6; ++b) if (l[5 - b]) return 3'(b);
        return 3'd6;
    endfunction

    always_ff @(posedge clk) begin
        res_done <= 1'b0;
        unique case (rs)
            R_IDLE: if (res_go) begin left <= pattern; rs <= R_NEXT; end
            R_NEXT: begin
                if (left == 6'd0) begin res_done <= 1'b1; rs <= R_IDLE; end
                else begin
                    blk <= first_left(left);
                    left <= left & ~(6'd32 >> first_left(left));
                    have <= '0;
                    rs <= R_TAKE;
                end
            end
            R_TAKE: if (coef_valid) begin
                coef[nat] <= recon;
                have[nat] <= 1'b1;
                if (coef_last) begin
                    if (coef_abandon) begin left <= '0; rs <= R_NEXT; end
                    else begin n <= '0; rs <= R_FEED; end
                end
            end
            R_FEED: if (idct_in_ready) begin
                n <= n + 6'd1;
                if (n == 6'd63) begin n <= '0; rs <= R_DRAIN; end
            end
            R_DRAIN: if (idct_out_valid) begin
                res[blk][n] <= idct_out;
                n <= n + 6'd1;
                if (n == 6'd63) begin decoded[3'd5 - blk] <= 1'b1; rs <= R_NEXT; end
            end
            default: rs <= R_IDLE;
        endcase
        if (top == IDLE) decoded <= '0;
        if (reset || drop) rs <= R_IDLE;
    end

    // ------------------------------------------------------------------
    // The prediction: for each plane, the forward then the backward store.
    typedef enum logic [2:0] {P_IDLE, P_SETUP, P_ASK, P_ROW, P_NEXT} pred_t;
    pred_t ps;
    logic [1:0] plane;                       // 0 Y, 1 Cb, 2 Cr
    logic       back;                        // the backward pass
    logic       second;                      // a pass after a forward one: average
    logic [4:0] size;                        // 16 or 8
    logic [8:0] pw, ph;                      // the plane in pels
    logic signed [13:0] ix, iy;
    logic       hx, hy;
    logic [7:0] lo, hi;                      // the words of the row's first and last pels, on the store
    logic [4:0] r;                           // the row being read (0 .. size - 1 + hy)
    logic [3:0] got;                         // words of it received
    logic [7:0] cur_row [18], prev_row [18];
    logic [23:0] plane_base;

    // The vector for this pass and plane: chrominance / 2 toward zero.
    logic signed [12:0] vx, vy, cvx, cvy;
    always_comb begin
        vx = back ? bx : fx;
        vy = back ? by : fy;
        cvx = plane == 2'd0 ? vx : vx < 0 ? -((-vx) >>> 1) : vx >>> 1;
        cvy = plane == 2'd0 ? vy : vy < 0 ? -((-vy) >>> 1) : vy >>> 1;
    end

    function automatic logic [8:0] clampx(input logic signed [13:0] v, input logic [8:0] lim);
        return v < 14'sd0 ? 9'd0 : v >= 14'($signed({1'b0, lim})) ? lim - 9'd1 : 9'(v);
    endfunction

    // The words of a row: from lo's to hi's.
    assign lo = 8'(clampx(ix, pw) >> 1);
    assign hi = 8'(clampx(ix + 14'(size) - 14'sd1 + 14'(hx), pw) >> 1);
    logic [8:0] wlo;
    logic [3:0] nwords;
    assign wlo = {lo, 1'b0};
    assign nwords = 4'(hi - lo + 8'd1);

    // A row of the prediction, from prev_row (top) and cur_row (bottom; the
    // only one without a vertical half pel).
    logic [7:0] out_row [16];
    always_comb begin
        for (int i = 0; i < 16; ++i) begin
            logic [4:0] a, b;
            a = 5'(clampx(ix + 14'(i), pw) - wlo);
            b = 5'(clampx(ix + 14'(i) + 14'sd1, pw) - wlo);
            unique case ({hx, hy})
                2'b00: out_row[i] = cur_row[a];
                2'b10: out_row[i] = 8'((10'(cur_row[a]) + 10'(cur_row[b]) + 10'd1) >> 1);
                2'b01: out_row[i] = 8'((10'(prev_row[a]) + 10'(cur_row[a]) + 10'd1) >> 1);
                default: out_row[i] = 8'((10'(prev_row[a]) + 10'(prev_row[b]) + 10'(cur_row[a]) + 10'(cur_row[b]) + 10'd2) >> 2);
            endcase
        end
    end

    logic [16:0] ysize;                      // a store's luminance, in words
    assign ysize = 17'(mbw) * 17'(mbh) * 17'd128;
    logic [4:0] base_row;                    // the first buffer row of the plane
    assign base_row = plane == 2'd0 ? 5'd0 : plane == 2'd1 ? 5'd16 : 5'd24;
    logic [8:0] yy;
    assign yy = clampx(iy + 14'(r), ph);
    logic       pred_write;
    logic [4:0] pred_row;
    logic [7:0] pred_val [16];
    always_comb begin
        pred_write = ps == P_NEXT && r >= 5'(hy);
        pred_row = base_row + r - 5'(hy);
        for (int i = 0; i < 16; ++i)
            pred_val[i] = second ? 8'((9'(pel[pred_row][i]) + 9'(out_row[i]) + 9'd1) >> 1) : out_row[i];
    end

    always_ff @(posedge clk) begin
        pred_done <= 1'b0;
        unique case (ps)
            P_IDLE: if (pred_go) begin
                plane <= 2'd0; back <= !use_f; second <= 1'b0;
                ps <= P_SETUP;
            end
            P_SETUP: begin
                // ix, iy: the pel the block's top left comes from.
                size <= plane == 2'd0 ? 5'd16 : 5'd8;
                pw <= plane == 2'd0 ? 9'({mbw, 4'd0}) : 9'({mbw, 3'd0});
                ph <= plane == 2'd0 ? 9'({mbh, 4'd0}) : 9'({mbh, 3'd0});
                ix <= 14'(plane == 2'd0 ? {x_mb, 4'd0} : {x_mb, 3'd0}) + 14'(cvx >>> 1);
                iy <= 14'(plane == 2'd0 ? {y_mb, 4'd0} : {y_mb, 3'd0}) + 14'(cvy >>> 1);
                hx <= cvx[0]; hy <= cvy[0];
                plane_base <= store_base[back ? bwd_store : fwd_store]
                              + (plane == 2'd0 ? 24'd0 : plane == 2'd1 ? 24'(ysize) : 24'(ysize) + 24'(ysize >> 2));
                r <= '0;
                ps <= P_ASK;
            end
            P_ASK: begin
                got <= '0;
                if (rd_ack) ps <= P_ROW;
            end
            P_ROW: if (rd_valid) begin
                cur_row[{got, 1'b0}] <= rd_data[7:0];
                cur_row[{got, 1'b1}] <= rd_data[15:8];
                got <= got + 4'd1;
                if (got + 4'd1 == nwords) begin ps <= aborting ? P_IDLE : P_NEXT; aborting <= 1'b0; end
            end
            P_NEXT: begin
                // The row just read finishes output row r - hy (written
                // into the buffer by the macroblock's own process).
                prev_row <= cur_row;
                if (r != size - 5'd1 + 5'(hy)) begin r <= r + 5'd1; ps <= P_ASK; end
                else if (!back && use_b) begin back <= 1'b1; second <= 1'b1; ps <= P_SETUP; end
                else if (plane != 2'd2) begin plane <= plane + 2'd1; back <= !use_f; second <= 1'b0; ps <= P_SETUP; end
                else begin pred_done <= 1'b1; ps <= P_IDLE; end
            end
            default: ps <= P_IDLE;
        endcase
        if (drop) begin
            if (ps == P_ROW) aborting <= 1'b1;
            else ps <= P_IDLE;
        end
        if (reset) begin ps <= P_IDLE; aborting <= 1'b0; end
    end

    assign rd_req = ps == P_ASK;
    assign rd_addr = plane_base + 24'(yy) * 24'(pw >> 1) + 24'(lo);
    assign rd_len = nwords;

    // ------------------------------------------------------------------
    // The macroblock: take a record, wait for both halves, add, write.
    logic waiting_pred, waiting_res;
    logic [7:0] sum [16];
    always_comb begin
        // Row `row` of the buffer with its block's residual.
        for (int i = 0; i < 16; ++i) begin
            logic [2:0] b;
            logic [5:0] k;
            logic signed [10:0] v;
            if (row < 5'd16) begin b = {1'b0, row[3], 1'b0} + 3'(i >> 3); k = {row[2:0], 3'(i & 7)}; end
            else begin b = row < 5'd24 ? 3'd4 : 3'd5; k = {row[2:0], 3'(i & 7)}; end
            v = (intra ? 11'sd0 : 11'($signed({1'b0, pel[row][i]}))) + 11'(res[b][k]);
            sum[i] = !decoded[3'd5 - b] ? pel[row][i] : v < 11'sd0 ? 8'd0 : v > 11'sd255 ? 8'd255 : 8'(v);
        end
    end

    logic [3:0] row_words;
    assign row_words = row < 5'd16 ? 4'd8 : 4'd4;
    logic [16:0] row_off;                    // words into the plane
    always_comb begin
        if (row < 5'd16) row_off = (17'({y_mb, 4'd0}) + 17'(row)) * 17'({mbw, 3'd0}) + 17'({x_mb, 3'd0});
        else row_off = (17'({y_mb, 3'd0}) + 17'(row[2:0])) * 17'({mbw, 2'd0}) + 17'({x_mb, 2'd0});
    end
    assign wr_req = top == WRITE;
    assign wr_addr = store_base[cur_store] + (row < 5'd16 ? 24'd0 : row < 5'd24 ? 24'(ysize) : 24'(ysize) + 24'(ysize >> 2))
                     + 24'(row_off) + 24'(word);
    assign wr_data = {pel[row][{word, 1'b1}], pel[row][{word, 1'b0}]};

    always_ff @(posedge clk) begin
        pred_go <= 1'b0;
        res_go <= 1'b0;
        unique case (top)
            IDLE: if (mb_valid && ps == P_IDLE) begin
                x_mb <= mb_x; y_mb <= mb_y;
                intra <= mb_intra; use_f <= mb_fwd; use_b <= mb_bwd;
                fx <= mb_fx; fy <= mb_fy; bx <= mb_bx; by <= mb_by;
                qscale <= mb_qscale;
                pattern <= mb_blank ? 6'd0 : mb_pattern;
                // The base the residuals go on: black for a blank or intra
                // macroblock, grey for one with no prediction.
                for (int rr = 0; rr < 32; ++rr) for (int i = 0; i < 16; ++i)
                    pel[rr][i] <= mb_blank || mb_intra ? (rr < 16 ? 8'd16 : 8'd128) : 8'd128;
                pred_go <= !mb_blank && !mb_intra && (mb_fwd || mb_bwd);
                res_go <= 1'b1;
                waiting_pred <= !mb_blank && !mb_intra && (mb_fwd || mb_bwd);
                waiting_res <= 1'b1;
                top <= WORK;
            end
            WORK: begin
                if (pred_write) for (int i = 0; i < 16; ++i) if (5'(i) < size) pel[pred_row][i] <= pred_val[i];
                if (pred_done) waiting_pred <= 1'b0;
                if (res_done) waiting_res <= 1'b0;
                if (!waiting_pred && !waiting_res && !pred_go && !res_go) begin row <= '0; top <= ADD; end
            end
            ADD: begin
                for (int i = 0; i < 16; ++i) pel[row][i] <= sum[i];
                row <= row + 5'd1;
                if (row == 5'd31) begin row <= '0; word <= '0; top <= WRITE; end
            end
            WRITE: if (wr_ack) begin
                word <= word + 3'd1;
                if (4'(word) + 4'd1 == row_words) begin
                    word <= '0;
                    row <= row + 5'd1;
                    if (row == 5'd31) top <= IDLE;
                end
            end
            default: top <= IDLE;
        endcase
        if (reset || drop) top <= IDLE;
    end
endmodule
