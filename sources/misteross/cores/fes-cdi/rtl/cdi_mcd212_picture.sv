// SPDX-License-Identifier: GPL-3.0-or-later
// The picture of the MCD212: the decoder's registers and CLUT as the ICA and
// DCA load them, both planes' pixels read from the DRAM, the colour key,
// overlay and mixing, the backdrop, the cursor, and the sync and blanking
// outputs. MCD212 data sheet sections 5.3, 5.4 (tables 5-13 to 5-37), 7 and
// 8. cdi_mcd212 holds the raster and shares the DRAM with it.
//
// Written: bitmap files in CLUT7 on either plane and CLUT8 on plane A, at
// normal resolution. Not written, and shown as a transparent plane: CLUT4
// and double resolution, CLUT7+7, DYUV, RGB555, run-length and mosaic files.
// Not written at all: region control, so a region flag is always false; the
// transparency bit of RGB555; external video; the slave sync modes.
//
// A line's pixels are read and decoded in that line's own time, after its
// DCA, into a line buffer, and shown one line later: every output here is
// the part's a line late. A pixel takes the registers as they are when it is
// decoded; the cursor takes them as they are when it is shown.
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
//   - Black is 16 on each component, a full-brightness one 255 and a
//     half-brightness one 135, for the backdrop and the cursor alike.
//   - A bitmap wider than the display line shows its first pixels.
//   - The video address counter is loaded from the VSR register as an odd
//     or a non-interlaced field starts, and by each reload instruction as it is carried out. Its
//     lowest bit is not used: a line starts on a word.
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
    typedef enum logic [2:0] {IDLE, WAIT, SETTLE, WORD_A, WORD_B, PUSH} state_t;
    state_t      state;
    logic        restart, on_a, on_b, clut8;
    logic [21:1] va1, va2, at1, at2;       // the video address counters, and this line's reads
    logic [8:0]  width, x;
    logic [15:0] word_a;
    logic [13:0] word_b;                   // plane B is CLUT7: seven bits of each byte
    logic        pair_valid, second;
    logic [15:0] pair_a;
    logic [13:0] pair_b;
    logic [8:0]  pair_x;
    logic        s1_valid, s2_valid;
    logic [8:0]  s1_x, s2_x;
    logic [23:0] s2_rgb;
    logic [23:0] buffer0 [384], buffer1 [384];
    logic        writing;                  // the buffer this line is decoded into
    logic [8:0]  count [2];                // pixels in each

    wire active = line >= first_active && line < first_active + active_lines;
    wire field = line_start && line == 10'd0;
    // Table 5-37: 360 bytes at 28 MHz with ST clear, 384 otherwise.
    wire [8:0] bitmap_width = cf || st ? 9'd384 : 9'd360;
    // Tables 7-2 and 7-3, the modes written here.
    wire plane_a = (method_a == 4'b0001 || method_a == 4'b0011) && !cm1 && !ft1;
    wire plane_b = method_b == 4'b0011 && !cm2 && !ft2;

    assign fetch_req = state == WORD_A || state == WORD_B;
    assign fetch_addr = state == WORD_A ? at1 : at2;

    wire [7:0] byte_a = second ? pair_a[7:0] : pair_a[15:8];
    assign index_a = clut8 ? byte_a : {1'b0, byte_a[6:0]};
    assign index_b = {1'b1, second ? pair_b[6:0] : pair_b[13:7]};

    // Overlay and mixing, figure 8-6, on the colours the CLUT gave.
    wire key_is_a = ((colour_a ^ key_a) & ~mask_a) == 18'd0;
    wire key_is_b = ((colour_b ^ key_b) & ~mask_b) == 18'd0;
    wire there_a = on_a && !transparent(ta, key_is_a);
    wire there_b = on_b && !transparent(tb, key_is_b);
    wire show_a = there_a && !(mx && b_front && there_b);
    wire show_b = there_b && !(mx && !b_front && there_a);
    function automatic logic [7:0] mix(input logic [5:0] ca, input logic sa, input logic [5:0] cb, input logic sb);
        logic signed [9:0]  ea, eb;
        logic signed [17:0] sum;
        logic signed [11:0] level;
        ea = sa ? $signed({2'b00, ca, 2'b00}) - 10'sd16 : 10'sd0;
        eb = sb ? $signed({2'b00, cb, 2'b00}) - 10'sd16 : 10'sd0;
        // CHOICE: one sum, divided once.
        sum = ea * $signed({1'b0, weight_a}) + eb * $signed({1'b0, weight_b});
        level = 12'(sum >>> 6) + 12'sd16;
        return level < 12'sd0 ? 8'd0 : level > 12'sd255 ? 8'd255 : level[7:0];
    endfunction
    wire [23:0] mixed = !show_a && !show_b ? yrgb(backdrop) :
                        {mix(colour_a[17:12], show_a, colour_b[17:12], show_b),
                         mix(colour_a[11:6], show_a, colour_b[11:6], show_b),
                         mix(colour_a[5:0], show_a, colour_b[5:0], show_b)};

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
            8'hdb: weight_a <= instr1[5:0];
            default: ;
        endcase
        if (instr2_valid) case (instr2[31:24])
            8'hc3: bank2 <= instr2[0];
            8'hc6: key_b <= {instr2[23:18], instr2[15:10], instr2[7:2]};
            8'hc9: mask_b <= {instr2[23:18], instr2[15:10], instr2[7:2]};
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

        // Reading a line: after its DCA, a word of each plane in turn.
        case (state)
            IDLE: if (restart) state <= WAIT;
            WAIT: begin
                restart <= 1'b0;
                x <= 9'd0;
                on_a <= plane_a;
                on_b <= plane_b;
                clut8 <= method_a == 4'b0001;
                width <= bitmap_width;
                state <= SETTLE;
            end
            SETTLE: if (!busy && !instr1_valid && !instr2_valid) begin
                at1 <= va1;
                at2 <= va2;
                if (on_a) va1 <= va1 + 21'(width[8:1]);
                if (on_b) va2 <= va2 + 21'(width[8:1]);
                state <= on_a ? WORD_A : on_b ? WORD_B : IDLE;
            end
            WORD_A: if (fetch_ack) begin
                word_a <= fetch_data;
                at1 <= at1 + 21'd1;
                state <= restart ? WAIT : on_b ? WORD_B : PUSH;
            end
            WORD_B: if (fetch_ack) begin
                word_b <= {fetch_data[14:8], fetch_data[6:0]};
                at2 <= at2 + 21'd1;
                state <= restart ? WAIT : PUSH;
            end
            PUSH: if (restart) state <= WAIT;
            else if (!pair_valid) begin
                pair_valid <= 1'b1;
                second <= 1'b0;
                pair_a <= word_a;
                pair_b <= word_b;
                pair_x <= x;
                x <= x + 9'd2;
                state <= x + 9'd2 >= width ? IDLE : on_a ? WORD_A : WORD_B;
            end
            default: state <= IDLE;
        endcase

        // Decoding: a pixel a clock, through the CLUT, the mix and the buffer.
        s1_valid <= pair_valid;
        s1_x <= pair_x + 9'(second);
        if (pair_valid) begin
            second <= 1'b1;
            if (second) pair_valid <= 1'b0;
        end
        s2_valid <= s1_valid;
        s2_x <= s1_x;
        s2_rgb <= mixed;
        if (s2_valid && s2_x < 9'd384) begin
            if (writing) buffer1[s2_x] <= s2_rgb;
            else buffer0[s2_x] <= s2_rgb;
            count[writing] <= s2_x + 9'd1;
        end

        if (line_start) begin
            // What is in flight belongs to the line that has ended.
            writing <= !writing;
            count[!writing] <= 9'd0;
            pair_valid <= 1'b0;
            s1_valid <= 1'b0;
            s2_valid <= 1'b0;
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
            {pair_valid, s1_valid, s2_valid} <= '0;
            writing <= 1'b0;
            count[0] <= 9'd0;
            count[1] <= 9'd0;
            blink_on <= 1'b1;
            blink_count <= 7'd0;
        end
    end
endmodule
