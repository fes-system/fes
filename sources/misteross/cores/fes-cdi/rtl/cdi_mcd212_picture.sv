// SPDX-License-Identifier: GPL-3.0-or-later
// The picture of the MCD212: the decoder's registers and CLUT as the ICA and
// DCA load them, both planes' pixels read from the DRAM, the colour key,
// overlay and mixing, the backdrop, the cursor, and the sync and blanking
// outputs. MCD212 data sheet sections 5.3, 5.4 (tables 5-13 to 5-37), 7 and
// 8. cdi_mcd212 holds the raster and shares the DRAM with it.
//
// Written: bitmap files in CLUT7 and DYUV on either plane and CLUT8 on plane
// A, and run-length files in CLUT7 on either plane, at normal resolution;
// bitmap files in CLUT4 and run-length files of pixel pairs on either plane
// at double resolution; RGB555 bitmaps on plane B.
// Not written, and shown as a transparent plane: CLUT7+7; mosaic files.
// Not written at all: the slave sync modes.
//
// External video, section 8.2 and table 5-17: with the coding method
// register's EV set, `ext_video` (the part's VSD) is high for every shown
// pixel where the backdrop is shown, so an outside switch can put another
// picture there in its place. It is low under the cursor and outside the
// active area. The pixel here still carries the backdrop's colour.
//
// Region control, section 8.1 and tables 5-31 and 5-32: eight registers,
// each an operation, a region flag, a weight and a position in double
// resolution. Along each line they are examined in order, from register 0
// with NR clear, or from 0 and from 4 at once with NR set, register 4's run
// then setting region flag 1 and register 0's flag 0; a register is examined
// once the one before it has been carried out at its position, and an
// operation of 0000 ends its run. An operation sets or resets a region flag,
// gives a plane's mix a new weight, or both. Both flags are reset as each
// line is decoded, and transparency (table 5-19) can test either.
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
// Run-length files, section 6.2.1: a line is a list of bytes, a colour with
// its top bit clear for one pixel, or a colour with its top bit set and a
// count for a run; a count of zero runs to the line's end. The line ends at
// its width whatever the list says, and a run past that is cut. The next
// line's list starts at the byte after the last one this line took, on
// either byte of a word, unless a reload moves it.
//
// Double resolution, sections 5.2 and 7.2: with a channel's CM bit set
// (DCR1 or DCR2 bit 11, four bits a pixel) and the coding method CLUT4,
// each byte is two pixels, the first in its high nibble (figure 6-4 has the
// first pixel in bits 6-4), so a plane's 384 bytes are 768 pixels. Plane A's
// sixteen colours are CLUT entries 0-15 and plane B's 128-143 (figure 7-2).
// Section 6.2.2's run-length file of pixel pairs is the 7-bit list with each
// byte's colour a pair of 3-bit colours, bits 6-4 and 2-0, each with a zero
// above it, and its count a count of pairs. A plane at normal resolution
// shows each of its pixels twice. Everything after the CLUT, the key, region
// control, overlay and mixing, works on the 768 pixels.
//
// RGB555, section 7.3: plane B's coding method 0001, whatever plane A's,
// takes a byte from each channel for each pixel and shows them on plane B
// as T, R, G and B (figure 7-4), five bits each with three zeros below; no
// CLUT. The Green Book (V.4.4.4) splits the pixel "into two halves, upper
// and lower, the first in image store 0 and the second in image store 1":
// T, R and green's top two bits from channel 1, the rest from channel 2.
// Plane A shows nothing (table 7-4). Transparency code 2 is T set; a CLUT
// or DYUV pixel has no T and an RGB555 pixel no colour key (Green Book
// V.5.7.2.1 and V.5.7.2.2).
//
// The DRAM: each plane needs half a line's width in words, 192 for 384
// bytes, between the end of the line's DCA and the next line. cdi_mcd212
// reads them in the plane's channel slots, up to four words in each, into
// a queue of eight words for each plane, from where the line's reading takes
// them; the decoder takes four clocks a word, one for each of the 768
// pixels. Pixels not read by the next line show the backdrop.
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
//   - The CM bit and the coding method have to agree: CM set with any
//     method but CLUT4, or CLUT4 with CM clear, is a transparent plane, and
//     so is either for a run-length file. Table 7-2 pairs CLUT4 with CM set
//     and the others with it clear.
//   - Image store 0, the RGB555 pixel's upper half, is channel 1's: the
//     Green Book numbers its stores as it numbers its paths, path 0 being
//     plane A. RGB555 needs both CM bits clear and a bitmap file on both
//     channels, or plane B is transparent.
//   - A run-length file is one of pixel pairs when its channel is in CLUT4.
//     Bit 3 of its byte is not looked at: each 3-bit colour has a 0 above
//     it, as the text says and the Green Book (V.4.4.8: "the most
//     significant bit set to 0 by the decoder"), though figure 6-4 draws
//     bit 3 as 1 for a single pair and 0 for a run.
//   - A weight a region register gives is the plane's weight register from
//     then on, until it is changed again: section 8.1 resets only the flags
//     at each line.
//   - An operation the table marks N.U. does nothing, and the next register
//     is examined. With NR set and both runs giving a plane's weight at one
//     position, register 4's run has the last word. A register whose
//     position the line has passed is never carried out, and neither is
//     anything after it in its run.
//   - With both channels loading region registers at once, channel 2's load
//     is not carried out, whichever registers they are: "CH#2 will be
//     ignored".
//   - Black is 16 on each component, a full-brightness one 255 and a
//     half-brightness one 135, for the backdrop and the cursor alike.
//   - A bitmap wider than the display line shows its first pixels.
//   - The video address counter is loaded from the VSR register as an odd
//     or a non-interlaced field starts, and by each reload instruction as it
//     is carried out. A bitmap line starts on a word: the lowest bit is not
//     used.
//   - A run-length line takes a byte only when it needs a pixel: a line
//     that fills its width without a count of zero leaves the bytes after
//     for the next line, and a run's pixels left over at the width are
//     dropped.
//   - A count of one, which the data sheet forbids, is one pixel.
//   - A run-length line the next line overtakes leaves the counter after
//     the last byte it took.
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

    // By channel: the VSR register, CM, the file type {FT1, FT2}, and what
    // the controller carried out.
    input  logic [21:0] vsr1, vsr2,
    input  logic        cm1, cm2,
    input  logic [1:0]  file1, file2,
    input  logic        instr1_valid, instr2_valid,
    input  logic [31:0] instr1, instr2,
    input  logic        instr1_dca, instr2_dca,
    input  logic        busy,              // a controller is fetching
    // Each plane's queue: whether its channel's next slot is wanted, from
    // where and for how many words, and the words that slot read.
    output logic [1:0]  fill_want,
    output logic [21:1] fill_addr [2],
    output logic [2:0]  fill_room [2],     // 1 to 4
    input  logic [1:0]  fill_grant,        // one clk: the slot was given for these
    input  logic        fill_push,         // one word for `fill_plane`
    input  logic        fill_plane,
    input  logic [15:0] fill_data,
    output logic        reading,           // a line's words are being read

    output logic [7:0]  red, green, blue,
    output logic        hsync, vsync, hblank, vblank,   // active high
    output logic        ext_video,         // VSD: show the outside picture here
    output logic        pixel_ce           // one for each double-resolution pixel
);
    // CHOICE: the levels of the sixteen backdrop and cursor colours.
    function automatic logic [23:0] yrgb(input logic [3:0] c);
        logic [7:0] on;
        on = c[3] ? 8'd255 : 8'd135;
        return {c[2] ? on : 8'd16, c[1] ? on : 8'd16, c[0] ? on : 8'd16};
    endfunction
    // Table 5-19, with no transparency bit.
    function automatic logic transparent(input logic [3:0] code, input logic key, input logic tbit, input logic rf0, input logic rf1);
        logic t;
        case (code[2:0])
            3'd0: t = 1'b1;
            3'd1: t = key;
            3'd2: t = tbit;
            3'd3: t = rf0;
            3'd4: t = rf1;
            3'd5: t = rf0 || key;
            3'd6: t = rf1 || key;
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
    logic        nr;
    logic        ev;                     // external video enable, table 5-17
    typedef struct packed {
        logic [3:0] op;
        logic       rf;
        logic [5:0] wf;
        logic [9:0] x;
    } region_t;
    region_t     regions [8];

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
    typedef enum logic [2:0] {IDLE, WAIT, SETTLE, FILL, WORD, PUSH, FLUSH} state_t;
    state_t      state;
    logic        restart, on_a, on_b, clut8, dyuv_a, dyuv_b, clut4_a, clut4_b;
    logic        rgb555, hide_a;           // RGB555 on plane B; channel 1 read for it, plane A not shown
    logic [23:0] start_a, start_b;         // the DYUV start values: Y, U, V
    logic [21:0] va1, va2;                 // the video address counters
    logic [8:0]  width, x;
    // By plane, A first: this line's next byte, the pair of pixels being
    // put together, and a run-length line's list.
    logic        plane;                    // the plane being read
    logic        open;                     // a line's reads have started and not finished
    typedef struct packed {
        logic [21:0] at;                   // the next byte
        logic [15:0] word;                 // the pair of pixels, the first in the high byte
        logic [1:0]  made;                 // pixels of the pair so far
        logic        raw_valid;            // the word the next byte is in has been read
        logic        head, rest;           // a run's colour is in and its count is next; a run to the line's end
        logic [6:0]  colour;
        logic [7:0]  left;                 // pixels of a counted run still to come
    } list_t;
    list_t       list [2];
    logic        runs [2];                 // the line is a run-length one
    logic [15:0] raw [2];                  // the word the next byte is in
    logic        held_valid;               // a pair waiting for the word after it
    logic [15:0] held_a, held_b;
    logic [8:0]  held_x;
    logic        pair_valid, pair_last;
    logic [1:0]  sub;                      // the pixel of the pair's four being decoded
    logic [15:0] pair_a, pair_b;
    logic [7:0]  next_a, next_b;           // the next pair's dU and dV
    logic [8:0]  pair_x;
    logic [23:0] at_a, at_b;               // DYUV: the Y, U and V so far on this line
    logic [23:0] yuv_a, yuv_b, rgb_a, rgb_b;
    logic        key_a_true, key_b_true, t_b;
    logic [15:0] direct_in;              // an RGB555 pixel
    logic        s1_valid, s2_valid, s3_valid;
    logic [9:0]  s1_x, s2_x, s3_x;         // in double resolution
    logic [24:0] s3_rgb;
    // Bit 24: the backdrop is shown at this pixel.
    logic [24:0] buffer0 [768], buffer1 [768];
    logic        writing;                  // the buffer this line is decoded into
    logic [9:0]  count [2];                // pixels in each

    wire active = line >= first_active && line < first_active + active_lines;
    wire field = line_start && line == 10'd0;
    // Table 5-37: ST gives a bitmap the other frequency's width, 360 bytes
    // at 28 MHz and 384 at 30 MHz.
    wire [8:0] bitmap_width = cf != st ? 9'd384 : 9'd360;
    // Tables 7-2 and 7-3, the modes written here.
    // Tables 6-1 and 6-2: FT1 clear is a bitmap, 10 a run-length file.
    wire runs_a = file1 == 2'b10;
    wire runs_b = file2 == 2'b10;
    wire plane_a = cm1 ? method_a == 4'b1011 && (runs_a || !file1[1]) :
                   runs_a ? method_a == 4'b0011 :
                   !file1[1] && (method_a == 4'b0001 || method_a == 4'b0011 || method_a == 4'b0101);
    wire plane_b = cm2 ? method_b == 4'b1011 && (runs_b || !file2[1]) :
                   runs_b ? method_b == 4'b0011 : !file2[1] && (method_b == 4'b0011 || method_b == 4'b0101);
    wire direct = method_b == 4'b0001 && !cm1 && !cm2 && !file1[1] && !file2[1];
    wire read_a = plane_a || direct;
    wire read_b = plane_b || direct;

    // The queues.
    logic [15:0] queue [2][8];
    logic [2:0]  queue_in [2], queue_out [2];
    logic [3:0]  queued [2];
    logic [21:1] next_fill [2];            // the word the next slot reads first
    logic [1:0]  taking;                   // the plane's slot was given in this line
    wire         have = queued[plane] != 4'd0;
    wire [15:0]  fetch_data = queue[plane][queue_out[plane]];
    wire         fetch_ack = state == WORD && have;
    assign reading = open;
    always_comb for (int n = 0; n < 2; n++) begin
        fill_want[n] = open && (n == 0 ? on_a : on_b) && queued[n] <= 4'd7;
        fill_addr[n] = next_fill[n];
        fill_room[n] = queued[n] <= 4'd4 ? 3'd4 : 3'(4'd8 - queued[n]);
    end
    // One step of a run-length list: a pixel of a run into the pair, or
    // the next byte taken.
    function automatic list_t step(input list_t now, input logic [15:0] in);
        list_t      next;
        logic [7:0] b;
        logic       pixel;
        next = now;
        b = now.at[0] ? in[7:0] : in[15:8];
        pixel = 1'b0;
        if (now.made == 2'd2) ;
        else if (now.rest || now.left != 8'd0) begin
            pixel = 1'b1;
            if (!now.rest) next.left = now.left - 8'd1;
        end else if (now.raw_valid) begin
            next.at = now.at + 22'd1;
            next.raw_valid = !now.at[0];
            if (now.head) begin
                next.head = 1'b0;
                next.rest = b == 8'd0;
                next.left = b;
            end else if (b[7]) begin
                next.head = 1'b1;
                next.colour = b[6:0];
            end else begin
                next.colour = b[6:0];
                pixel = 1'b1;
            end
        end
        if (pixel) begin
            if (now.made == 2'd0) next.word[15:8] = {1'b0, next.colour};
            else next.word[7:0] = {1'b0, next.colour};
            next.made = now.made + 2'd1;
        end
        return next;
    endfunction
    // Two steps a clock, the first of them as the word arrives: a word's
    // two single pixels are in the pair on the clock after its read.
    list_t list_in;
    always_comb begin
        list_in = list[plane];
        if (state == WORD) list_in.raw_valid = 1'b1;
    end
    wire [15:0] raw_in = state == WORD ? fetch_data : raw[plane];
    wire list_t stepped = step(step(list_in, raw_in), raw_in);
    wire list_starved = !stepped.raw_valid && !stepped.rest && stepped.left == 8'd0;
    list_t list_next;
    always_comb begin
        list_next = list[plane];
        if (state == FILL || runs[plane]) begin
            list_next = stepped;
            if (stepped.made == 2'd2) list_next.made = 2'd0;
        end else begin
            list_next.word = fetch_data;
            list_next.at = list[plane].at + 22'd2;
        end
    end
    wire [15:0] word_a = list[0].word;
    wire [15:0] word_b = list[1].word;

    // A byte is a pixel shown twice, or two pixels.
    wire [7:0] byte_a = sub[1] ? pair_a[7:0] : pair_a[15:8];
    wire [7:0] byte_b = sub[1] ? pair_b[7:0] : pair_b[15:8];
    // A run-length byte's top bit is clear here, and bit 3 is cleared for a pair's second.
    wire [3:0] nibble_a = sub[0] ? {byte_a[3] && !runs[0], byte_a[2:0]} : byte_a[7:4];
    wire [3:0] nibble_b = sub[0] ? {byte_b[3] && !runs[1], byte_b[2:0]} : byte_b[7:4];
    assign index_a = clut4_a ? {4'd0, nibble_a} : clut8 ? byte_a : {1'b0, byte_a[6:0]};
    assign index_b = clut4_b ? {4'b1000, nibble_b} : {1'b1, byte_b[6:0]};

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
        return whole < 10'sd0 ? 8'd0 : whole > 10'sd255 ? 8'd254 : {whole[7:1], 1'b0};   // the most significant seven bits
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
    // Region control for the pixel being mixed: the registers whose
    // positions fall on it.
    logic [3:0] rnext [2];                 // each run's next register; 8 when it has ended
    logic       flag [2];
    logic [3:0] rn [2];
    logic       fn [2];
    logic [5:0] wan, wbn;
    logic       wgave_a, wgave_b;          // a register gave a plane a weight here
    region_t    g;
    always_comb begin
        g = '0;
        rn = rnext;
        fn = flag;
        wan = weight_a;
        wbn = weight_b;
        wgave_a = 1'b0;
        wgave_b = 1'b0;
        for (int r = 0; r < 2; ++r) begin
            g = regions[rn[r][2:0]];
            if (rn[r] != 4'd8 && (r == 0 || nr) && g.x == s2_x) begin
                if (g.op == 4'd0) rn[r] = 4'd8;
                else begin
                    // Table 5-32: 1000, 1001 and 1100-1111 a flag; 0100, 1100 and 1101 plane A's weight; 0110, 1110 and 1111 plane B's.
                    if (g.op[3] && (g.op[2] || !g.op[1])) fn[nr ? r : int'(g.rf)] = g.op[0];
                    if (g.op == 4'b0100 || g.op[3:1] == 3'b110) begin
                        wan = g.wf;
                        wgave_a = 1'b1;
                    end
                    if (g.op == 4'b0110 || g.op[3:1] == 3'b111) begin
                        wbn = g.wf;
                        wgave_b = 1'b1;
                    end
                    rn[r] = rn[r] + 4'd1;
                    if (rn[r] == (nr && r == 0 ? 4'd4 : 4'd8)) rn[r] = 4'd8;
                end
            end
        end
    end
    wire there_a = on_a && !hide_a && !transparent(ta, key_a_true, 1'b0, fn[0], fn[1]);
    wire there_b = on_b && !transparent(tb, key_b_true, t_b, fn[0], fn[1]);
    wire show_a = there_a && !(mx && b_front && there_b);
    wire show_b = there_b && !(mx && !b_front && there_a);
    function automatic logic [7:0] mix(input logic [7:0] ca, input logic sa, input logic [7:0] cb, input logic sb);
        logic signed [9:0]  ea, eb;
        logic signed [17:0] sum;
        logic signed [11:0] level;
        ea = sa ? $signed({2'b00, ca}) - 10'sd16 : 10'sd0;
        eb = sb ? $signed({2'b00, cb}) - 10'sd16 : 10'sd0;
        // CHOICE: one sum, divided once.
        sum = ea * $signed({1'b0, wan}) + eb * $signed({1'b0, wbn});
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
    // Each line buffer read into its own register, so both are block RAM;
    // the one shown is chosen after.
    logic [24:0] shown0, shown1;
    logic        shown_sel;
    wire  [24:0] p_pixel = shown_sel ? shown0 : shown1;
    wire  [23:0] p_rgb = p_pixel[23:0];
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
            8'hc0: {nr, ev, method_b, method_a} <= {instr1[19], instr1[18], instr1[11:8], instr1[3:0]};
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
        if (instr1_valid && instr1[31:27] == 5'b11010) regions[instr1[26:24]] <= region_t'({instr1[23:20], instr1[16:0]});
        else if (instr2_valid && instr2[31:27] == 5'b11010) regions[instr2[26:24]] <= region_t'({instr2[23:20], instr2[16:0]});

        // The queues: a word in from a slot, a word out to the reading.
        for (int n = 0; n < 2; n++) begin
            logic in_n, out_n;
            in_n = fill_push && fill_plane == 1'(n) && taking[n];
            out_n = fetch_ack && plane == 1'(n);
            if (fill_grant[n]) taking[n] <= 1'b1;
            if (in_n) begin
                queue[n][queue_in[n]] <= fill_data;
                queue_in[n] <= queue_in[n] + 3'd1;
                next_fill[n] <= next_fill[n] + 21'd1;
            end
            if (out_n) queue_out[n] <= queue_out[n] + 3'd1;
            queued[n] <= queued[n] + 4'(in_n) - 4'(out_n);
        end

        // Reading a line: after the DCA before it, a pair of pixels of each
        // plane in turn.
        case (state)
            IDLE: if (restart) state <= WAIT;
            WAIT: begin
                restart <= 1'b0;
                // Each line's region control starts again, its flags reset.
                rnext[0] <= 4'd0;
                rnext[1] <= 4'd4;
                flag[0] <= 1'b0;
                flag[1] <= 1'b0;
                x <= 9'd0;
                held_valid <= 1'b0;
                state <= SETTLE;
            end
            SETTLE: if (!busy && !instr1_valid && !instr2_valid) begin
                on_a <= read_a;
                hide_a <= direct;
                rgb555 <= direct;
                on_b <= read_b;
                clut8 <= method_a == 4'b0001 && !runs_a;
                dyuv_a <= method_a == 4'b0101;
                dyuv_b <= method_b == 4'b0101;
                clut4_a <= cm1;
                clut4_b <= cm2;
                at_a <= start_a;
                at_b <= start_b;
                width <= bitmap_width;
                runs[0] <= runs_a;
                runs[1] <= runs_b;
                list[0] <= list_t'({runs_a ? va1 : {va1[21:1], 1'b0}, 36'd0});
                list[1] <= list_t'({runs_b ? va2 : {va2[21:1], 1'b0}, 36'd0});
                // The queues start again at the line's first words; words
                // from a slot given before are dropped.
                for (int n = 0; n < 2; n++) begin
                    queue_in[n] <= 3'd0;
                    queue_out[n] <= 3'd0;
                    queued[n] <= 4'd0;
                    taking[n] <= 1'b0;
                end
                next_fill[0] <= va1[21:1];
                next_fill[1] <= va2[21:1];
                if (read_a && !runs_a) va1 <= va1 + 22'(bitmap_width);
                if (read_b && !runs_b) va2 <= va2 + 22'(bitmap_width);
                plane <= !read_a;
                open <= read_a || read_b;
                state <= !read_a && !read_b ? IDLE : (read_a ? runs_a : runs_b) ? FILL : WORD;
            end
            // A plane's pair: a word of a bitmap, or as much of a list as
            // gives two pixels.
            FILL, WORD: if (state == FILL || fetch_ack) begin
                list[plane] <= list_next;
                if (state == WORD) raw[plane] <= fetch_data;
                if (restart) state <= WAIT;
                else if (!runs[plane] || stepped.made == 2'd2) begin
                    if (!plane && on_b) begin
                        plane <= 1'b1;
                        state <= runs[1] ? FILL : WORD;
                    end else state <= PUSH;
                end else state <= list_starved ? WORD : FILL;
            end
            PUSH: if (restart) state <= WAIT;
            else if (!pair_valid) begin
                // The pair read before goes on, now that its successor is known.
                pair_valid <= held_valid;
                sub <= 2'd0;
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
                plane <= !on_a;
                state <= x + 9'd2 >= width ? FLUSH : (on_a ? runs[0] : runs[1]) ? FILL : WORD;
            end
            FLUSH: if (restart) state <= WAIT;
            else if (!pair_valid) begin
                pair_valid <= 1'b1;
                sub <= 2'd0;
                pair_last <= 1'b1;
                pair_a <= held_a;
                pair_b <= held_b;
                pair_x <= held_x;
                held_valid <= 1'b0;
                state <= IDLE;
            end
            default: state <= IDLE;
        endcase
        // A run-length line leaves its counter after the last byte it took.
        if (open && (line_start || (state == PUSH && !restart && !pair_valid && x + 9'd2 >= width))) begin
            open <= 1'b0;
            if (on_a && runs[0]) va1 <= list[0].at;
            if (on_b && runs[1]) va2 <= list[1].at;
        end

        // The video address counters. A reload comes after the line it follows.
        // The even field's bitmap follows the odd field's.
        if (field && !even) begin
            va1 <= vsr1;
            va2 <= vsr2;
        end
        if (instr1_valid && (instr1[31:28] == 4'd5 || (instr1[31:28] == 4'd4 && instr1_dca))) va1 <= instr1[21:0];
        if (instr2_valid && (instr2[31:28] == 4'd5 || (instr2[31:28] == 4'd4 && instr2_dca))) va2 <= instr2[21:0];

        // Decoding: a double-resolution pixel a clock, through the CLUT or
        // the delta decoder, the matrix, the mix and the buffer.
        s1_valid <= pair_valid;
        s1_x <= {pair_x, 1'b0} + 10'(sub);
        if (pair_valid) begin
            sub <= sub + 2'd1;
            if (sub == 2'd3) pair_valid <= 1'b0;
            yuv_a <= delta(at_a, pair_a, next_a, sub[1], pair_last);
            yuv_b <= delta(at_b, pair_b, next_b, sub[1], pair_last);
            direct_in <= {byte_a, byte_b};   // CHOICE: channel 1's byte the upper half
            // The Y goes on from each pixel, the U and V from each pair's
            // first, once each pixel has been shown twice.
            if (sub[0]) begin
                at_a <= sub[1] ? {delta(at_a, pair_a, next_a, 1'b1, pair_last)[23:16], at_a[15:0]} : delta(at_a, pair_a, next_a, 1'b0, 1'b0);
                at_b <= sub[1] ? {delta(at_b, pair_b, next_b, 1'b1, pair_last)[23:16], at_b[15:0]} : delta(at_b, pair_b, next_b, 1'b0, 1'b0);
            end
        end
        s2_valid <= s1_valid;
        s2_x <= s1_x;
        rgb_a <= dyuv_a ? matrix(yuv_a) : {colour_a[17:12], 2'b00, colour_a[11:6], 2'b00, colour_a[5:0], 2'b00};
        rgb_b <= rgb555 ? {direct_in[14:10], 3'b000, direct_in[9:5], 3'b000, direct_in[4:0], 3'b000} :
                 dyuv_b ? matrix(yuv_b) : {colour_b[17:12], 2'b00, colour_b[11:6], 2'b00, colour_b[5:0], 2'b00};
        t_b <= rgb555 && direct_in[15];
        key_a_true <= !dyuv_a && key_is_a;
        key_b_true <= !dyuv_b && !rgb555 && key_is_b;
        s3_valid <= s2_valid;
        s3_x <= s2_x;
        s3_rgb <= {!show_a && !show_b, mixed};
        if (s2_valid) begin
            rnext <= rn;
            flag <= fn;
            // A weight register loaded in the same clock has the last word.
            if (wgave_a && !(instr1_valid && instr1[31:24] == 8'hdb)) weight_a <= wan;
            if (wgave_b && !(instr2_valid && instr2[31:24] == 8'hdc)) weight_b <= wbn;
        end
        if (s3_valid && s3_x < 10'd768) begin
            if (writing) buffer1[s3_x] <= s3_rgb;
            else buffer0[s3_x] <= s3_rgb;
            count[writing] <= s3_x + 10'd1;
        end

        if (line_start) begin
            // What is in flight belongs to the line that has ended.
            writing <= !writing;
            count[!writing] <= 10'd0;
            pair_valid <= 1'b0;
            s1_valid <= 1'b0;
            s2_valid <= 1'b0;
            s3_valid <= 1'b0;
            restart <= active && de;
            if (!(active && de)) state <= IDLE;
        end

        // Showing the other buffer: the line read a line ago.
        shown0 <= buffer0[across < 7'd96 ? half_x : 10'd0];
        shown1 <= buffer1[across < 7'd96 ? half_x : 10'd0];
        shown_sel <= writing;
        p_under <= half_x >= count[!writing];
        p_in <= cycle >= left && across < shown && line > first_active && line <= first_active + active_lines;
        p_x <= half_x;
        p_y <= line - first_active - 10'd1;
        p_hsync <= cycle < sync_width;
        // Table 5-6's P: two and a half lines at 50 Hz, three at 60.
        p_vsync <= line == 10'd1 || line == 10'd2 || (line == 10'd3 && (fd || cycle < half_line));
        p_hblank <= !(cycle >= left && across < shown);
        p_vblank <= !(line > first_active && line <= first_active + active_lines);

        {red, green, blue} <= !p_in ? {3{blank_level}} : on_cursor ? cursor_rgb : p_under ? yrgb(backdrop) : p_rgb;
        // CHOICE: EV as it is when the pixel is shown, as for the cursor.
        ext_video <= ev && p_in && !on_cursor && (p_under || p_pixel[24]);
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
            nr <= 1'b0;
            ev <= 1'b0;
            for (int r = 0; r < 8; ++r) regions[r] <= '0;
            rnext[0] <= 4'd8;
            rnext[1] <= 4'd8;
            flag[0] <= 1'b0;
            flag[1] <= 1'b0;
            state <= IDLE;
            restart <= 1'b0;
            open <= 1'b0;
            for (int n = 0; n < 2; n++) begin
                queued[n] <= 4'd0;
                taking[n] <= 1'b0;
            end
            {pair_valid, s1_valid, s2_valid, s3_valid, held_valid} <= '0;
            {start_a, start_b} <= '0;
            writing <= 1'b0;
            count[0] <= 10'd0;
            count[1] <= 10'd0;
            blink_on <= 1'b1;
            blink_count <= 7'd0;
        end
    end
endmodule
