// SPDX-License-Identifier: GPL-3.0-or-later
// The picture of the MCD212: the decoder's registers and CLUT as the ICA and
// DCA load them, both planes' pixels read from the DRAM, the colour key,
// overlay and mixing, the backdrop, the cursor, and the sync and blanking
// outputs. MCD212 data sheet sections 5.3, 5.4 (tables 5-13 to 5-37), 7 and
// 8. cdi_mcd212 holds the raster and shares the DRAM with it.
//
// Written: bitmap files in CLUT7 and DYUV on either plane and CLUT8 on plane
// A, at normal resolution. Not written, and shown as a transparent plane:
// CLUT4 and double resolution, CLUT7+7, RGB555, run-length and mosaic files.
// Not written at all: region control, so a region flag is always false; the
// transparency bit of RGB555; external video; the slave sync modes.
//
// A line's pixels are read and decoded in that line's own time, after the
// DCA before it, into a line buffer, and shown one line later: every output
// here is the part's a line late. The line takes its coding methods, its
// width and its DYUV start values as that DCA leaves them; a pixel takes the
// other registers as they are when it is decoded, and the cursor takes them
// as they are when it is shown.
//
// DYUV, section 7.1: a word is a pair of pixels, the differences dU, dY, dV,
// dY in its four nibbles through table 7-1, each added to the value before
// it in eight bits, from the start value at each line's first pixel. The
// pair's first pixel has the U and V; the second has the mean of those and
// the next pair's, so a pair is decoded when the word after it has been
// read, and the line's last pair repeats its own.
//
// The DRAM: each plane needs half a line's width in word reads, 192 for each
// of 384 pixels, between the end of the line's DCA and the next line. Pixels
// not read by then show the backdrop. cdi_mcd212 gives these reads the port
// ahead of the controllers and the processor, one word at a time.
//
// The data sheet leaves these open; the choices are marked CHOICE below.
//   - Every register here is zero after reset: planes off, cursor off.
//   - Bits of the coding method and the weight registers that the tables do
//     not name, the weight's EN among them, are not looked at.
//   - The mix is the sum of both weighted planes, divided by 64 once and
//     rounded down, then limited. Figure 8-6 has the weights in the path
//     with mixing off too, so they apply then as well.
//   - The mean of two U or two V values is rounded down.
//   - A DYUV pixel's red, green and blue lose their lowest bit: "only the
//     most significant 7 bits ... are given as output". A CLUT's six bits
//     are the top six of the eight here.
//   - The colour key is false for a DYUV pixel: section 8.1 has it for CLUT
//     pixels.
//   - Black is 16 on each component, a full-brightness one 255 and a
//     half-brightness one 135, for the backdrop and the cursor alike.
//   - A bitmap wider than the display line shows its first pixels.
//   - The video address counter is loaded from the VSR register as an odd
//     or a non-interlaced field starts, and by each reload instruction as it is carried out. Its
//     lowest bit is not used: a line starts on a word.
//   - The counter stands still on a line whose plane is off or is in a
//     mode not written here: the plane's first line with a coding method
//     starts where the reload left it.
//   - Cursor Y counts the active lines and X the double-resolution pixels,
//     from the first of each. With COF zero the cursor is steady.
module cdi_mcd212_picture (
    input  logic        clk,
    input  logic        reset,

    // The part's raster.
    input  logic        line_start,
    input  logic [9:0]  line,
    input  logic [6:0]  cycle,
    input  logic [3:0]  sixteenth,
    input  logic [9:0]  first_active, active_lines,
    input  logic        cf, st, fd, de,
    input  logic        even,              // the even field of an interlaced frame

    // By channel: the VSR register, CM and FT1, and what the controller carried out.
    input  logic [21:1] vsr1, vsr2,
    input  logic        cm1, cm2, ft1, ft2,
    input  logic        instr1_valid, instr2_valid,
    input  logic [31:0] instr1, instr2,
    input  logic        instr1_dca, instr2_dca,
    input  logic        busy,              // a controller is fetching

    output logic        fetch_req,
    output logic [21:1] fetch_addr,
    input  logic        fetch_ack,
    input  logic [15:0] fetch_data,

    output logic [7:0]  red, green, blue,
    output logic        hsync, vsync, hblank, vblank,   // active high
    output logic        pixel_ce           // one for each double-resolution pixel
);
    // CHOICE: the levels of the sixteen backdrop and cursor colours.
    function automatic logic [23:0] yrgb(input logic [3:0] c);
        logic [7:0] on;
        on = c[3] ? 8'd255 : 8'd135;
        return {c[2] ? on : 8'd16, c[1] ? on : 8'd16, c[0] ? on : 8'd16};
    endfunction
    // Table 5-19, with no region flags and no transparency bit.
    function automatic logic transparent(input logic [3:0] code, input logic key);
        logic t;
        case (code[2:0])
            3'd0: t = 1'b1;
            3'd1, 3'd5, 3'd6: t = key;
            default: t = 1'b0;
        endcase
        return code[3] ? !t : t;
    endfunction

    // ---- Registers, table 5-13, each from the channel it names.
    logic [3:0]  method_a, method_b, ta, tb, backdrop, cursor_colour;
    logic        mx, b_front, bank2, cursor_en, blkc, cuw;
    logic [1:0]  bank1;
    logic [17:0] key_a, key_b, mask_a, mask_b;
    logic [9:0]  cursor_x, cursor_y;
    logic [2:0]  con, cof;
    logic [15:0] pattern [16];
    logic [5:0]  weight_a, weight_b;

    logic [17:0] clut_a [256], clut_b [256];   // one CLUT, a copy for each plane's lookup
    logic [7:0]  index_a, index_b;
    logic [17:0] colour_a, colour_b;
    wire clut1 = instr1_valid && instr1[31:30] == 2'b10;
    wire clut2 = instr2_valid && instr2[31:30] == 2'b10;
    wire [7:0]  clut_at = clut1 ? {bank1, instr1[29:24]} : {1'b1, bank2, instr2[29:24]};
    wire [17:0] clut_in = clut1 ? {instr1[23:18], instr1[15:10], instr1[7:2]} : {instr2[23:18], instr2[15:10], instr2[7:2]};
    always_ff @(posedge clk) begin
        if (clut1 || clut2) begin
            clut_a[clut_at] <= clut_in;
            clut_b[clut_at] <= clut_in;
        end
        colour_a <= clut_a[index_a];
        colour_b <= clut_b[index_b];
    end

    // ---- The two planes' pixels into the line buffer.
    typedef enum logic [2:0] {IDLE, WAIT, SETTLE, WORD_A, WORD_B, PUSH, FLUSH} state_t;
    state_t      state;
    logic        restart, on_a, on_b, clut8, dyuv_a, dyuv_b;
    logic [23:0] start_a, start_b;         // the DYUV start values: Y, U, V
    logic [21:1] va1, va2, at1, at2;       // the video address counters, and this line's reads
    logic [8:0]  width, x;
    logic [15:0] word_a, word_b;
    logic        held_valid;               // a pair waiting for the word after it
    logic [15:0] held_a, held_b;
    logic [8:0]  held_x;
    logic        pair_valid, second, pair_last;
    logic [15:0] pair_a, pair_b;
    logic [7:0]  next_a, next_b;           // the next pair's dU and dV
    logic [8:0]  pair_x;
    logic [23:0] at_a, at_b;               // DYUV: the Y, U and V so far on this line
    logic [23:0] yuv_a, yuv_b, rgb_a, rgb_b;
    logic        key_a_true, key_b_true;
    logic        s1_valid, s2_valid, s3_valid;
    logic [8:0]  s1_x, s2_x, s3_x;
    logic [23:0] s3_rgb;
    logic [23:0] buffer0 [384], buffer1 [384];
    logic        writing;                  // the buffer this line is decoded into
    logic [8:0]  count [2];                // pixels in each

    wire active = line >= first_active && line < first_active + active_lines;
    wire field = line_start && line == 10'd0;
    // Table 5-37: 360 bytes at 28 MHz with ST clear, 384 otherwise.
    wire [8:0] bitmap_width = cf || st ? 9'd384 : 9'd360;
    // Tables 7-2 and 7-3, the modes written here.
    wire plane_a = (method_a == 4'b0001 || method_a == 4'b0011 || method_a == 4'b0101) && !cm1 && !ft1;
    wire plane_b = (method_b == 4'b0011 || method_b == 4'b0101) && !cm2 && !ft2;

    assign fetch_req = state == WORD_A || state == WORD_B;
    assign fetch_addr = state == WORD_A ? at1 : at2;

    wire [7:0] byte_a = second ? pair_a[7:0] : pair_a[15:8];
    assign index_a = clut8 ? byte_a : {1'b0, byte_a[6:0]};
    assign index_b = {1'b1, second ? pair_b[6:0] : pair_b[14:8]};

    // Table 7-1.
    function automatic logic [7:0] dequantize(input logic [3:0] code);
        case (code)
            4'd0: return 8'd0;
            4'd1: return 8'd1;
            4'd2: return 8'd4;
            4'd3: return 8'd9;
            4'd4: return 8'd16;
            4'd5: return 8'd27;
            4'd6: return 8'd44;
            4'd7: return 8'd79;
            4'd8: return 8'd128;
            4'd9: return 8'd177;
            4'd10: return 8'd212;
            4'd11: return 8'd229;
            4'd12: return 8'd240;
            4'd13: return 8'd247;
            4'd14: return 8'd252;
            default: return 8'd255;
        endcase
    endfunction
    function automatic logic [7:0] mean(input logic [7:0] a, input logic [7:0] b);
        return {1'b0, a[7:1]} + {1'b0, b[7:1]} + 8'(a[0] & b[0]);   // CHOICE: rounded down
    endfunction
    // One pixel of a pair: the Y, U and V it shows.
    function automatic logic [23:0] delta(input logic [23:0] at, input logic [15:0] pair, input logic [7:0] next,
                                          input logic is_second, input logic last);
        logic [7:0] u, v, u_next, v_next;
        u = at[15:8] + dequantize(pair[15:12]);
        v = at[7:0] + dequantize(pair[7:4]);
        if (!is_second) return {at[23:16] + dequantize(pair[11:8]), u, v};
        u_next = last ? at[15:8] : at[15:8] + dequantize(next[7:4]);
        v_next = last ? at[7:0] : at[7:0] + dequantize(next[3:0]);
        return {at[23:16] + dequantize(pair[3:0]), mean(at[15:8], u_next), mean(at[7:0], v_next)};
    endfunction
    // Section 7.1's equations.
    function automatic logic [7:0] limit(input logic signed [9:0] whole);
        return whole < 10'sd0 ? 8'd0 : whole > 10'sd255 ? 8'd254 : {whole[7:1], 1'b0};   // CHOICE: seven bits
    endfunction
    function automatic logic [23:0] matrix(input logic [23:0] yuv);
        logic signed [17:0] y, u, v, r, g, b;
        y = $signed({2'b00, yuv[23:16], 8'd0});
        u = $signed({10'd0, yuv[15:8]}) - 18'sd128;
        v = $signed({10'd0, yuv[7:0]}) - 18'sd128;
        r = y + 18'sd351 * v;
        g = y - 18'sd86 * u - 18'sd179 * v;
        b = y + 18'sd444 * u;
        // trunc: the greatest integer not above, so the low eight bits go.
        return {limit(10'(r >>> 8)), limit(10'(g >>> 8)), limit(10'(b >>> 8))};
    endfunction

    // Overlay and mixing, figure 8-6, on the colours the CLUT gave.
    wire key_is_a = ((colour_a ^ key_a) & ~mask_a) == 18'd0;
    wire key_is_b = ((colour_b ^ key_b) & ~mask_b) == 18'd0;
    wire there_a = on_a && !transparent(ta, key_a_true);
    wire there_b = on_b && !transparent(tb, key_b_true);
    wire show_a = there_a && !(mx && b_front && there_b);
    wire show_b = there_b && !(mx && !b_front && there_a);
    function automatic logic [7:0] mix(input logic [7:0] ca, input logic sa, input logic [7:0] cb, input logic sb);
        logic signed [9:0]  ea, eb;
        logic signed [17:0] sum;
        logic signed [11:0] level;
        ea = sa ? $signed({2'b00, ca}) - 10'sd16 : 10'sd0;
        eb = sb ? $signed({2'b00, cb}) - 10'sd16 : 10'sd0;
        // CHOICE: one sum, divided once.
        sum = ea * $signed({1'b0, weight_a}) + eb * $signed({1'b0, weight_b});
        level = 12'(sum >>> 6) + 12'sd16;
        return level < 12'sd0 ? 8'd0 : level > 12'sd255 ? 8'd255 : level[7:0];
    endfunction
    wire [23:0] mixed = !show_a && !show_b ? yrgb(backdrop) :
                        {mix(rgb_a[23:16], show_a, rgb_b[23:16], show_b),
                         mix(rgb_a[15:8], show_a, rgb_b[15:8], show_b),
                         mix(rgb_a[7:0], show_a, rgb_b[7:0], show_b)};

    // ---- The line before, on its way out. Table 5-5 in 16-clock cycles.
    wire [6:0] sync_width = cf ? 7'd9 : 7'd8;
    wire [6:0] left = !cf ? 7'd19 : st ? 7'd23 : 7'd20;
    wire [6:0] shown = cf && !st ? 7'd96 : 7'd90;
    wire [6:0] half_line = cf ? 7'd60 : 7'd56;
    wire [6:0] across = cycle - left;
    wire [9:0] half_x = {across, sixteenth[3:1]};
    logic        p_in, p_under, p_hsync, p_vsync, p_hblank, p_vblank;
    logic [9:0]  p_x, p_y;
    logic [23:0] p_rgb;
    logic        blink_on;
    logic [6:0]  blink_count;

    wire [9:0] down = p_y - cursor_y;
    wire [9:0] along = p_x - cursor_x;
    wire [9:0] dot = cuw ? along : {1'b0, along[9:1]};
    wire       on_cursor = cursor_en && p_y >= cursor_y && down < 10'd16 && p_x >= cursor_x && dot < 10'd16 &&
                           pattern[down[3:0]][4'd15 - dot[3:0]] && (blink_on || blkc);
    wire [23:0] cursor_rgb = yrgb(blink_on ? cursor_colour : {cursor_colour[3], ~cursor_colour[2:0]});
    wire [7:0]  blank_level = fd ? 8'd0 : 8'd16;

    assign pixel_ce = sixteenth[0];

    always_ff @(posedge clk) begin
        // Registers.
        if (instr1_valid) case (instr1[31:24])
            8'hc0: {method_b, method_a} <= {instr1[11:8], instr1[3:0]};
            8'hc1: {mx, tb, ta} <= {instr1[23], instr1[11:8], instr1[3:0]};
            8'hc2: b_front <= instr1[0];
            8'hc3: bank1 <= instr1[1:0];
            8'hc4: key_a <= {instr1[23:18], instr1[15:10], instr1[7:2]};
            8'hc7: mask_a <= {instr1[23:18], instr1[15:10], instr1[7:2]};
            8'hcd: {cursor_y, cursor_x} <= {instr1[21:12], instr1[9:0]};
            8'hce: {cursor_en, blkc, con, cof, cuw, cursor_colour} <= {instr1[23:15], instr1[3:0]};
            8'hcf: pattern[instr1[19:16]] <= instr1[15:0];
            8'hd8: backdrop <= instr1[3:0];
            8'hca: start_a <= instr1[23:0];
            8'hdb: weight_a <= instr1[5:0];
            default: ;
        endcase
        if (instr2_valid) case (instr2[31:24])
            8'hc3: bank2 <= instr2[0];
            8'hc6: key_b <= {instr2[23:18], instr2[15:10], instr2[7:2]};
            8'hc9: mask_b <= {instr2[23:18], instr2[15:10], instr2[7:2]};
            8'hcb: start_b <= instr2[23:0];
            8'hdc: weight_b <= instr2[5:0];
            default: ;
        endcase

        // The video address counters.
        // The even field's bitmap follows the odd field's.
        if (field && !even) begin
            va1 <= vsr1;
            va2 <= vsr2;
        end
        if (instr1_valid && (instr1[31:28] == 4'd5 || (instr1[31:28] == 4'd4 && instr1_dca))) va1 <= instr1[21:1];
        if (instr2_valid && (instr2[31:28] == 4'd5 || (instr2[31:28] == 4'd4 && instr2_dca))) va2 <= instr2[21:1];

        // Reading a line: after the DCA before it, a word of each plane in turn.
        case (state)
            IDLE: if (restart) state <= WAIT;
            WAIT: begin
                restart <= 1'b0;
                x <= 9'd0;
                held_valid <= 1'b0;
                state <= SETTLE;
            end
            SETTLE: if (!busy && !instr1_valid && !instr2_valid) begin
                on_a <= plane_a;
                on_b <= plane_b;
                clut8 <= method_a == 4'b0001;
                dyuv_a <= method_a == 4'b0101;
                dyuv_b <= method_b == 4'b0101;
                at_a <= start_a;
                at_b <= start_b;
                width <= bitmap_width;
                at1 <= va1;
                at2 <= va2;
                if (plane_a) va1 <= va1 + 21'(bitmap_width[8:1]);
                if (plane_b) va2 <= va2 + 21'(bitmap_width[8:1]);
                state <= plane_a ? WORD_A : plane_b ? WORD_B : IDLE;
            end
            WORD_A: if (fetch_ack) begin
                word_a <= fetch_data;
                at1 <= at1 + 21'd1;
                state <= restart ? WAIT : on_b ? WORD_B : PUSH;
            end
            WORD_B: if (fetch_ack) begin
                word_b <= fetch_data;
                at2 <= at2 + 21'd1;
                state <= restart ? WAIT : PUSH;
            end
            PUSH: if (restart) state <= WAIT;
            else if (!pair_valid) begin
                // The pair read before goes on, now that its successor is known.
                pair_valid <= held_valid;
                second <= 1'b0;
                pair_last <= 1'b0;
                pair_a <= held_a;
                pair_b <= held_b;
                pair_x <= held_x;
                next_a <= {word_a[15:12], word_a[7:4]};
                next_b <= {word_b[15:12], word_b[7:4]};
                held_valid <= 1'b1;
                held_a <= word_a;
                held_b <= word_b;
                held_x <= x;
                x <= x + 9'd2;
                state <= x + 9'd2 >= width ? FLUSH : on_a ? WORD_A : WORD_B;
            end
            FLUSH: if (restart) state <= WAIT;
            else if (!pair_valid) begin
                pair_valid <= 1'b1;
                second <= 1'b0;
                pair_last <= 1'b1;
                pair_a <= held_a;
                pair_b <= held_b;
                pair_x <= held_x;
                held_valid <= 1'b0;
                state <= IDLE;
            end
            default: state <= IDLE;
        endcase

        // Decoding: a pixel a clock, through the CLUT or the delta decoder,
        // the matrix, the mix and the buffer.
        s1_valid <= pair_valid;
        s1_x <= pair_x + 9'(second);
        if (pair_valid) begin
            second <= 1'b1;
            if (second) pair_valid <= 1'b0;
            yuv_a <= delta(at_a, pair_a, next_a, second, pair_last);
            yuv_b <= delta(at_b, pair_b, next_b, second, pair_last);
            // The Y goes on from each pixel, the U and V from each pair's first.
            at_a <= second ? {delta(at_a, pair_a, next_a, 1'b1, pair_last)[23:16], at_a[15:0]} : delta(at_a, pair_a, next_a, 1'b0, 1'b0);
            at_b <= second ? {delta(at_b, pair_b, next_b, 1'b1, pair_last)[23:16], at_b[15:0]} : delta(at_b, pair_b, next_b, 1'b0, 1'b0);
        end
        s2_valid <= s1_valid;
        s2_x <= s1_x;
        rgb_a <= dyuv_a ? matrix(yuv_a) : {colour_a[17:12], 2'b00, colour_a[11:6], 2'b00, colour_a[5:0], 2'b00};
        rgb_b <= dyuv_b ? matrix(yuv_b) : {colour_b[17:12], 2'b00, colour_b[11:6], 2'b00, colour_b[5:0], 2'b00};
        key_a_true <= !dyuv_a && key_is_a;
        key_b_true <= !dyuv_b && key_is_b;
        s3_valid <= s2_valid;
        s3_x <= s2_x;
        s3_rgb <= mixed;
        if (s3_valid && s3_x < 9'd384) begin
            if (writing) buffer1[s3_x] <= s3_rgb;
            else buffer0[s3_x] <= s3_rgb;
            count[writing] <= s3_x + 9'd1;
        end

        if (line_start) begin
            // What is in flight belongs to the line that has ended.
            writing <= !writing;
            count[!writing] <= 9'd0;
            pair_valid <= 1'b0;
            s1_valid <= 1'b0;
            s2_valid <= 1'b0;
            s3_valid <= 1'b0;
            restart <= active && de;
            if (!(active && de) && !fetch_req) state <= IDLE;
        end

        // Showing the other buffer: the line read a line ago.
        p_rgb <= writing ? buffer0[across[6:0] < 7'd96 ? {across, sixteenth[3:2]} : 9'd0] :
                           buffer1[across[6:0] < 7'd96 ? {across, sixteenth[3:2]} : 9'd0];
        p_under <= {across, sixteenth[3:2]} >= count[!writing];
        p_in <= cycle >= left && across < shown && line > first_active && line <= first_active + active_lines;
        p_x <= half_x;
        p_y <= line - first_active - 10'd1;
        p_hsync <= cycle < sync_width;
        // Table 5-6's P: two and a half lines at 50 Hz, three at 60.
        p_vsync <= line == 10'd1 || line == 10'd2 || (line == 10'd3 && (fd || cycle < half_line));
        p_hblank <= !(cycle >= left && across < shown);
        p_vblank <= !(line > first_active && line <= first_active + active_lines);

        {red, green, blue} <= !p_in ? {3{blank_level}} : on_cursor ? cursor_rgb : p_under ? yrgb(backdrop) : p_rgb;
        hsync <= p_hsync;
        vsync <= p_vsync;
        hblank <= p_hblank;
        vblank <= p_vblank;

        // The cursor's blink, in fields.
        if (field) begin
            if (cof == 3'd0) begin
                blink_on <= 1'b1;
                blink_count <= 7'd0;
            end else if (blink_count + 7'd1 >= 7'd12 * (blink_on ? {4'd0, con} : {4'd0, cof})) begin
                blink_on <= !blink_on;
                blink_count <= 7'd0;
            end else blink_count <= blink_count + 7'd1;
        end

        if (reset) begin
            // CHOICE: everything off.
            {method_a, method_b, ta, tb, backdrop, cursor_colour} <= '0;
            {mx, b_front, bank2, cursor_en, blkc, cuw} <= '0;
            bank1 <= 2'd0;
            {key_a, key_b, mask_a, mask_b} <= '0;
            {cursor_x, cursor_y, con, cof, weight_a, weight_b} <= '0;
            state <= IDLE;
            restart <= 1'b0;
            {pair_valid, s1_valid, s2_valid, s3_valid, held_valid} <= '0;
            {start_a, start_b} <= '0;
            writing <= 1'b0;
            count[0] <= 9'd0;
            count[1] <= 9'd0;
            blink_on <= 1'b1;
            blink_count <= 7'd0;
        end
    end
endmodule
