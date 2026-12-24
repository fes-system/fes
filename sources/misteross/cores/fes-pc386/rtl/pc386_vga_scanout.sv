// SPDX-License-Identifier: MIT
// pc386 VGA scanout (docs/pc386-machine-design.md, "Scanout and retrace" and
// "Capture and presentation at 720p"): the CRTC raster at the guest's own dot
// clock, line prefetch from VRAM, the pixel path through the attribute
// controller and the DAC, and the capture writer.
//
// Raster. A rational enable of the system clock gives the 25.175 MHz or
// 28.322 MHz dot clock (misc output bits 3:2), halved by the sequencer's
// dot clock /2; characters are 8 or 9 dots. Totals, display ends, retrace and
// line compare come from the CRTC registers, so input status 1 shows the
// retrace the programmed mode produces. The start address, preset row scan and
// byte panning latch at the start of vertical retrace; pixel panning is
// sampled at the start of each line. The system clock must be at least twice
// the dot clock: the pixel pipeline advances one stage per dot.
//
// Addressing. The character counter C starts each line at the line's base and
// counts character clocks (by 2 or 4 when CRTC 17h bit 3 or 14h bit 5 asks);
// a row of MSL+1 scan lines (each doubled when CRTC 9 bit 7 is set) shares a
// base, and the next row adds twice the offset register. Line compare restarts
// the next line at base 0, row scan 0. The planar address is C in byte and
// doubleword mode (chain-4 stores pixel A at offset A >> 2, so mode 13h reads
// consecutive offsets) and C << 1 with bit 0 from C[13] or C[15] in word mode;
// CRTC 17h bits 0 and 1 substitute row scan bits 0 and 1 for bits 13 and 14.
//
// Prefetch. During each line the next display line's words are read from
// port 1 into one half of a two-line buffer, one single-beat read per
// character column, at most 12 outstanding. Text mode reads, for each column
// as its character arrives, the font byte from plane 2 at the character map
// base + character * 32 + row scan. A line whose fetch has not finished when
// it starts shows black. It counts as an underflow once software has written
// the CRTC (crtc_written): the reset raster, five characters by two lines,
// has lines shorter than two dependent DDR reads can always meet, and no
// software asked for it.
//
// Pixels. Text: the glyph bit, the 9th dot repeating dot 8 for C0h-DFh with
// line graphics, attribute blink (frame counter bit 4), the cursor (bit 3)
// as foreground rows, underline. Planar 16-colour, CGA interleaved and
// 256-colour shift modes. Then colour plane enable, the palette, P54S and
// colour select, the PEL mask and the DAC; 256-colour pixels skip the palette
// and pair two dots. DAC writes affect the next pixel read.
//
// Capture. Each display line's pixels, up to 800 by 600, go to one of three
// buffers at CAPTURE_BASE, 2 MiB apart, 3200 bytes per line, one word per
// pixel (B, G, R, 0 in byte order; 6-bit DAC values widened by replication).
// A frame starts in a buffer that is neither the newest complete one nor the
// one the presenter shows, and is published once its last line is written.
//
// VBE (docs/pc386-machine-design.md, "VBE"). With DISPI enabled (vbe_enabled)
// the raster ignores the CRTC: 25.175 MHz with 100-character lines up to 640
// dots wide (449 lines up to 400 high, else height + 45) or 40 MHz with
// 132-character lines and height + 28 lines above that, where a mode up to
// 400 pixels wide doubles each pixel and one up to 300 high each line. A
// second fetcher reads each line's bytes from vbe_start + row x
// vbe_line_offset, beats in order, into its own two-line buffer, and each
// pixel is that byte through the PEL mask and the DAC (8 bpp), or a
// little-endian 5:5:5 / 5:6:5 direct-color word (15 / 16 bpp); other depths
// show black. The mode (and with it the raster) changes only as line
// 0's fetch is triggered with both fetchers idle, and vbe_start latches at
// vertical retrace, as the CRTC start address does.
//
// The DAC keeps 8 bits a component (dac_8bit: VBE's 8-bit DAC width); in
// 6-bit mode the VGA stores components shifted left by 2, and capture widens
// the top 6 bits as before.
module pc386_vga_scanout #(
    parameter bit NATIVE_CAPTURE = 0,
    parameter bit VBE = 0,
    parameter [28:0] CAPTURE_BASE = 29'h06140000,
    parameter integer DOT0_N = 1007, DOT0_D = 4000,
    parameter integer DOT1_N = 14161, DOT1_D = 50000,
    parameter integer DOT2_N = 2, DOT2_D = 5
) (
    input wire clk, reset,
    input wire [63:0] system_clocks,
    input wire [7:0] misc,
    input wire video_enable,
    input wire crtc_written,
    input wire [1:0] seq_reset,
    input wire [7:0] seq_clocking,
    input wire [5:0] char_map,
    input wire [1:0] shift_mode,
    input wire graphics,
    // CRTC registers by index (decimal)
    input wire [7:0] crtc0, crtc1, crtc6, crtc7, crtc8, crtc9, crtc10, crtc11, crtc12, crtc13,
    input wire [7:0] crtc14, crtc15, crtc16, crtc17, crtc18, crtc19, crtc20, crtc23, crtc24,
    input wire attr_pas,
    input wire [7:0] attr_mode,
    input wire [5:0] overscan,
    input wire [3:0] plane_enable, pel_pan, color_select,
    input wire [7:0] pel_mask,
    // The palette, read asynchronously by the pixel path
    output wire [3:0] palette_index,
    input wire [7:0] palette_value,
    // DAC, written and read back by the register side
    input wire dac_write,
    input wire [7:0] dac_write_index,
    input wire [23:0] dac_write_data,
    input wire dac_8bit,
    input wire [7:0] dac_read_index,
    input wire [1:0] dac_read_cycle,
    output wire [7:0] dac_read_data,
    output wire [7:0] status,
    // VBE: DISPI's mode
    input wire vbe_enabled,
    input wire [5:0] vbe_bpp,
    input wire [11:0] vbe_xres, vbe_yres,
    input wire [20:0] vbe_line_offset, vbe_start,
    // Port 1 line fetch: single beats, granted one at a time, answered in order
    output wire fetch_request,
    output wire [17:0] fetch_beat,
    input wire fetch_grant,
    input wire fetch_valid,
    input wire [63:0] fetch_data,
    // Port 2 capture writes
    output wire [28:0] cap_address,
    output wire [7:0] cap_burstcount,
    output wire cap_write,
    output wire [63:0] cap_writedata,
    input wire cap_waitrequest,
    output reg [1:0] frame_buffer,
    output reg [9:0] frame_width, frame_height,
    output reg [15:0] frame_sequence,
    input wire [1:0] present_buffer,
    output reg frame_start, frame_done, start_latched,
    output reg [15:0] frame_count,
    output reg [31:0] underflows, capture_drops
);
    // ---- Timing from the CRTC, or VBE's -------------------------------------------
    reg vbe;                     // this frame is VBE's
    reg vbe_double_x, vbe_double_y, vbe_fast, vbe_bpp8, vbe_bpp15, vbe_bpp16;
    wire vbe_direct = vbe_bpp15 || vbe_bpp16;
    wire vbe_bpp_ok = vbe_bpp8 || vbe_bpp15 || vbe_bpp16;
    reg [11:0] vbe_width;        // pixels a line
    reg [11:0] vbe_lines;        // display lines, doubled ones counted
    reg [10:0] vbe_vtotal;       // registered vtotal for VBE frames
    wire [8:0] crtc_htotal = {1'b0, crtc0} + 9'd5;
    wire [8:0] crtc_hde = {1'b0, crtc1} + 9'd1;
    wire [10:0] crtc_vtotal = {1'b0, crtc7[5], crtc7[0], crtc6} + 11'd2;
    wire [10:0] crtc_vde = {1'b0, crtc7[6], crtc7[1], crtc18} + 11'd1;
    wire [9:0] crtc_vrs = {crtc7[7], crtc7[2], crtc16};
    wire [11:0] vbe_dots = vbe_double_x ? {vbe_width[10:0], 1'b0} : vbe_width;
    wire [8:0] htotal = vbe ? (vbe_fast ? 9'd132 : 9'd100) : crtc_htotal;
    wire [8:0] hde = vbe ? 9'((vbe_dots + 12'd7) >> 3) : crtc_hde;
    wire [10:0] vtotal = vbe ? vbe_vtotal : crtc_vtotal;
    wire [10:0] vde = vbe ? vbe_lines[10:0] : crtc_vde;
    wire [9:0] vrs = vbe ? 10'(vbe_lines + (vbe_fast ? 12'd1 : vbe_lines <= 12'd400 ? 12'd12 : 12'd10)) : crtc_vrs;
    wire [9:0] vre = vrs + (vbe_fast ? 10'd4 : 10'd2);
    wire [9:0] line_compare = {crtc9[6], crtc7[4], crtc24};
    wire [4:0] msl = crtc9[4:0];
    wire double_scan = crtc9[7];
    wire nine_dot = !vbe && !seq_clocking[0];
    wire [3:0] dots = nine_dot ? 4'd9 : 4'd8;
    wire mode256 = !vbe && shift_mode[1];
    wire text = !vbe && !graphics;

    // ---- Dot clock --------------------------------------------------------------
    wire tick0, tick1, tick2;
    pc386_rate #(.N(DOT0_N), .D(DOT0_D)) rate0 (.clk(clk), .reset(reset), .tick(tick0));
    pc386_rate #(.N(DOT1_N), .D(DOT1_D)) rate1 (.clk(clk), .reset(reset), .tick(tick1));
    generate if (VBE) begin: rate_vbe
        pc386_rate #(.N(DOT2_N), .D(DOT2_D)) rate2 (.clk(clk), .reset(reset), .tick(tick2));
    end else begin: no_rate_vbe
        assign tick2 = 1'b0;
    end endgenerate
    wire dot_tick = vbe ? (vbe_fast ? tick2 : tick0) : misc[3:2] == 2'd1 ? tick1 : tick0;
    reg half;
    always @(posedge clk) if (reset) half <= 0; else if (dot_tick) half <= !half;
    wire dot = dot_tick && (vbe || !seq_clocking[3] || half);

    // ---- Raster -----------------------------------------------------------------------
    reg [3:0] dot_count;
    reg [8:0] hcount;
    reg [10:0] vcount;
    reg retrace;
    reg [15:0] start_address;
    reg [4:0] preset_row;
    reg [1:0] byte_pan;
    wire char_end = dot && dot_count >= dots - 4'd1;
    wire line_end = char_end && hcount >= htotal - 9'd1;
    wire [10:0] vc1 = vcount + 11'd1;
    wire [10:0] vc2 = vcount + 11'd2;
    wire        vwrap1 = vc1 >= vtotal;
    wire [10:0] vnext = vwrap1 ? 11'd0 : vc1;
    wire display_area = hcount < hde && vcount < vde;
    assign status = {4'b0, retrace, 2'b0, !display_area};

    // ---- Fetch line state --------------------------------------------------------
    reg [15:0] line_base;
    reg [4:0] line_row;
    reg line_double, line_split;
    reg [10:0] fetched_line;
    reg fetch_slot;          // slot of the latest fetch
    reg slot_done [0:1];
    // A fetch waits here until the fetcher is free.
    reg pending_valid, pending_slot, pending_split;
    reg [15:0] pending_base;
    reg [4:0] pending_row;
    wire [10:0] fetch_target = vwrap1 ? 11'd1 : (vc2 >= vtotal ? 11'd0 : vc2);
    wire fetch_trigger = line_end && fetch_target < vde;
    wire [15:0] next_base = fetch_target == 0 ? start_address + {14'b0, byte_pan} :
                            fetched_line[9:0] == line_compare ? 16'd0 :
                            (double_scan && !line_double) || line_row != msl ? line_base :
                            line_base + {7'b0, crtc19, 1'b0};
    wire [4:0] next_row = fetch_target == 0 ? preset_row :
                          fetched_line[9:0] == line_compare ? 5'd0 :
                          double_scan && !line_double ? line_row :
                          line_row == msl ? 5'd0 : line_row + 5'd1;
    wire next_double = fetch_target != 0 && fetched_line[9:0] != line_compare && double_scan && !line_double;
    wire next_split = fetch_target != 0 && (line_split || fetched_line[9:0] == line_compare);

    // Per-slot line facts for the display.
    reg [4:0] slot_row [0:1];
    reg slot_split [0:1];
    reg [7:0] slot_cursor [0:1];   // bit 7: no cursor on this line

    // ---- Fetcher -------------------------------------------------------------------
    reg busy, f_slot, f_text;
    reg [15:0] f_base;
    reg [4:0] f_row;
    reg [7:0] f_column, f_columns;
    reg [8:0] f_received, f_expected;
    reg [7:0] f_cursor;
    wire [8:0] columns_wanted = hde + 9'd2;
    wire [7:0] columns = columns_wanted > 9'd128 ? 8'd128 : columns_wanted[7:0];
    wire [15:0] cursor_location = {crtc14, crtc15};
    wire [1:0] count_shift = crtc20[5] ? 2'd2 : crtc23[3] ? 2'd1 : 2'd0;
    wire [15:0] c_value = f_base + ({8'b0, f_column} >> count_shift);
    function automatic [15:0] planar(input [15:0] c, input [4:0] row, input [7:0] mode, input dword);
        reg [15:0] address;
        begin
            address = dword || mode[6] ? c : {c[14:0], mode[5] ? c[15] : c[13]};
            if (!mode[0]) address[13] = row[0];
            if (!mode[1]) address[14] = row[1];
            planar = address;
        end
    endfunction
    wire [15:0] column_address = planar(c_value, f_row, crtc23, crtc20[6]);
    // Font reads queue as characters arrive.
    wire font_queue_full, font_queue_empty;
    wire [4:0] font_queue_count;
    wire [7:0] font_column;
    wire [15:0] font_address;
    reg font_push;
    reg [7:0] font_push_column;
    reg [15:0] font_push_address;
    wire font_issue, column_issue;
    pc386_fifo #(.WIDTH(24), .DEPTH(16)) font_queue (
        .clk(clk), .reset(reset), .push(font_push), .din({font_push_column, font_push_address}),
        .full(font_queue_full), .pop(font_issue), .dout({font_column, font_address}),
        .empty(font_queue_empty), .count(font_queue_count)
    );
    // Outstanding reads: {font, half, column}
    wire [4:0] outstanding;
    wire tags_full, tags_empty;
    wire tag_font, tag_half;
    wire [7:0] tag_column;
    wire [4:0] chars_in_flight_bound = outstanding + font_queue_count;
    // The VGA fetcher's grant and response; VBE's fetcher has them in VBE frames.
    wire old_grant = fetch_grant && !vbe;
    wire old_valid = fetch_valid && !vbe;
    assign font_issue = old_grant && !font_queue_empty;
    assign column_issue = old_grant && font_queue_empty;
    pc386_fifo #(.WIDTH(10), .DEPTH(16)) tags (
        .clk(clk), .reset(reset), .push(old_grant),
        .din(font_issue ? {1'b1, font_address[0], font_column} : {1'b0, column_address[0], f_column}),
        .full(tags_full), .pop(old_valid), .dout({tag_font, tag_half, tag_column}), .empty(tags_empty),
        .count(outstanding)
    );
    wire columns_left = busy && f_column < f_columns;
    wire old_request = (!font_queue_empty || (columns_left && (!f_text || chars_in_flight_bound < 5'd15)))
                       && outstanding < 5'd12;
    wire [14:0] old_beat = !font_queue_empty ? font_address[15:1] : column_address[15:1];
    // VBE's fetcher: beats in order into its own buffer (up to 201 beats/line at 800 x 16 bpp).
    reg v_busy, v_slot;
    reg [17:0] v_first;                 // the line's first beat
    reg [7:0] v_count, v_issued, v_received;
    reg [2:0] slot_low [0:1];           // the line's first byte within its first beat
    wire [7:0] v_outstanding = v_issued - v_received;
    wire v_request = v_busy && v_issued != v_count && v_outstanding < 8'd12;
    assign fetch_request = vbe ? v_request : old_request;
    assign fetch_beat = vbe ? v_first + {10'b0, v_issued} : {3'b0, old_beat};

    wire [31:0] response_word = tag_half ? fetch_data[63:32] : fetch_data[31:0];
    wire map_a = response_word[11];   // attribute bit 3 selects character map A
    wire [2:0] map_index = map_a ? {char_map[5], char_map[3:2]} : {char_map[4], char_map[1:0]};
    wire [15:0] map_base = {map_index[1:0], map_index[2], 13'b0};

    // ---- Line buffer ----------------------------------------------------------------
    reg [7:0] display_column;
    reg display_slot;
    wire [31:0] buffer_word;
    wire [7:0] buffer_font;
    pc386_ram #(.WIDTH(32), .DEPTH(256)) words (
        .clk(clk), .write(old_valid && !tag_font), .waddress({f_slot, tag_column[6:0]}), .wdata(response_word),
        .wbyteenable(1'b1), .read(1'b1), .raddress({display_slot, display_column[6:0]}), .rdata(buffer_word)
    );
    pc386_ram #(.WIDTH(8), .DEPTH(256)) fonts (
        .clk(clk), .write(old_valid && tag_font), .waddress({f_slot, tag_column[6:0]}), .wdata(response_word[23:16]),
        .wbyteenable(1'b1), .read(1'b1), .raddress({display_slot, display_column[6:0]}), .rdata(buffer_font)
    );

    // VBE line addresses: line 0 starts at the latched start; a new source
    // row (every line, or every other one doubled) adds the line offset.
    reg [20:0] v_line_address, pending_vaddress;
    reg v_second;                        // the doubled line of a row
    reg [20:0] v_start;                  // vbe_start as latched
    wire vbe_switch = line_end && fetch_target == 0 && !busy && !v_busy && !pending_valid && outstanding == 0 &&
                      v_outstanding == 0;
    wire vbe_next = vbe_switch ? VBE && vbe_enabled : vbe;
    wire [20:0] v_next_address = fetch_target == 0 ? (vbe_switch && !vbe ? vbe_start : v_start) :
                                 vbe_double_y && !v_second ? v_line_address : v_line_address + vbe_line_offset;
    wire [12:0] v_line_bytes = vbe_direct ? {vbe_width, 1'b0} : {1'b0, vbe_width};
    wire [12:0] v_span = {10'b0, pending_vaddress[2:0]} + v_line_bytes + 13'd7;
    wire vbe_next_fast = (vbe_xres <= 12'd400 ? {vbe_xres[10:0], 1'b0} : vbe_xres) > 12'd640;
    wire [11:0] vbe_next_lines = vbe_yres <= 12'd300 ? {vbe_yres[10:0], 1'b0} : vbe_yres;
    always @(posedge clk) begin
        if (reset) begin
            vbe <= 0; vbe_double_x <= 0; vbe_double_y <= 0; vbe_fast <= 0;
            vbe_bpp8 <= 0; vbe_bpp15 <= 0; vbe_bpp16 <= 0;
            vbe_width <= 0; vbe_lines <= 0; vbe_vtotal <= 11'd45;
        end else if (vbe_switch) begin
            vbe <= VBE && vbe_enabled;
            vbe_double_x <= vbe_xres <= 12'd400;
            vbe_double_y <= vbe_yres <= 12'd300;
            vbe_fast <= vbe_next_fast;
            vbe_bpp8 <= vbe_bpp == 6'd8;
            vbe_bpp15 <= vbe_bpp == 6'd15;
            vbe_bpp16 <= vbe_bpp == 6'd16;
            vbe_width <= vbe_xres;
            vbe_lines <= vbe_next_lines;
            vbe_vtotal <= 11'(vbe_next_lines + (vbe_next_fast ? 12'd28 : vbe_next_lines <= 12'd400 ? 12'd49 : 12'd45));
        end
    end

    always @(posedge clk) begin
        font_push <= 0;
        if (reset) begin
            v_busy <= 0; v_slot <= 0; v_first <= 0; v_count <= 0; v_issued <= 0; v_received <= 0;
            slot_low[0] <= 0; slot_low[1] <= 0; v_line_address <= 0; pending_vaddress <= 0; v_second <= 0;
            busy <= 0; f_slot <= 0; f_text <= 0; f_base <= 0; f_row <= 0; f_column <= 0; f_columns <= 0;
            f_received <= 0; f_expected <= 0; f_cursor <= 8'h80;
            pending_valid <= 0; pending_slot <= 0; pending_split <= 0; pending_base <= 0; pending_row <= 0;
            line_base <= 0; line_row <= 0; line_double <= 0; line_split <= 0; fetched_line <= 0;
            fetch_slot <= 0; slot_done[0] <= 0; slot_done[1] <= 0;
            slot_row[0] <= 0; slot_row[1] <= 0; slot_split[0] <= 0; slot_split[1] <= 0;
            slot_cursor[0] <= 8'h80; slot_cursor[1] <= 8'h80;
            font_push_column <= 0; font_push_address <= 0;
        end else begin
            if (fetch_trigger) begin
                pending_vaddress <= v_next_address;
                v_line_address <= v_next_address;
                v_second <= fetch_target != 0 && vbe_double_y && !v_second;
                line_base <= next_base; line_row <= next_row; line_double <= next_double;
                line_split <= next_split; fetched_line <= fetch_target;
                pending_valid <= 1; pending_slot <= !fetch_slot; pending_base <= next_base;
                pending_row <= next_row; pending_split <= next_split;
                fetch_slot <= !fetch_slot;
                slot_done[!fetch_slot] <= 0;
            end
            if (vbe && !v_busy && pending_valid && !fetch_trigger) begin
                v_busy <= 1; pending_valid <= 0;
                v_slot <= pending_slot;
                v_first <= pending_vaddress[20:3];
                v_count <= v_span[10:3];
                v_issued <= 0; v_received <= 0;
                slot_low[pending_slot] <= pending_vaddress[2:0];
            end
            if (vbe && fetch_grant) v_issued <= v_issued + 8'd1;
            if (vbe && fetch_valid) v_received <= v_received + 8'd1;
            if (v_busy && v_issued == v_count && v_received == v_count) begin
                v_busy <= 0;
                slot_done[v_slot] <= 1;
            end
            if (!vbe && !busy && pending_valid && !fetch_trigger) begin
                busy <= 1; pending_valid <= 0;
                f_slot <= pending_slot; f_base <= pending_base; f_row <= pending_row;
                f_column <= 0; f_columns <= columns; f_received <= 0; f_text <= text;
                f_expected <= text ? {columns, 1'b0} : {1'b0, columns};
                f_cursor <= 8'h80;
                slot_row[pending_slot] <= pending_row;
                slot_split[pending_slot] <= pending_split;
            end
            if (column_issue) begin
                f_column <= f_column + 8'd1;
                if (c_value == cursor_location && f_cursor[7]) f_cursor <= f_column;
            end
            if (old_valid) begin
                f_received <= f_received + 9'd1;
                if (!tag_font && f_text) begin
                    font_push <= 1;
                    font_push_column <= tag_column;
                    font_push_address <= map_base + {3'b0, response_word[7:0], f_row};
                end
            end
            if (busy && f_column == f_columns && f_received == f_expected && !font_push) begin
                busy <= 0;
                slot_done[f_slot] <= 1;
                slot_cursor[f_slot] <= f_cursor;
            end
        end
    end

    // ---- Raster and display line ------------------------------------------------
    reg line_shown, line_blank;
    reg [4:0] display_row;
    reg [7:0] display_cursor;
    reg [3:0] sub;               // dot within the character, or pixel within the word in 256-colour
    reg pixel_phase;             // 256-colour: second dot of a pixel
    reg [9:0] pixel_x;
    wire [3:0] text_pan = nine_dot ? (pel_pan >= 4'd8 ? 4'd0 : pel_pan + 4'd1) : {1'b0, pel_pan[2:0]};
    always @(posedge clk) begin
        frame_start <= 0;
        start_latched <= 0;
        if (reset) begin
            dot_count <= 0; hcount <= 0; vcount <= 0; retrace <= 0;
            start_address <= 0; preset_row <= 0; byte_pan <= 0; frame_count <= 0; v_start <= 0;
            line_shown <= 0; line_blank <= 0; display_row <= 0; display_cursor <= 8'h80;
            display_slot <= 0; underflows <= 0;
        end else if (dot) begin
            dot_count <= char_end ? 4'd0 : dot_count + 4'd1;
            if (char_end) hcount <= line_end ? 9'd0 : hcount + 9'd1;
            if (line_end) begin
                vcount <= vnext;
                if (vnext[9:0] == vrs) begin
                    retrace <= 1;
                    start_address <= {crtc12, crtc13};
                    v_start <= vbe_start;
                    preset_row <= crtc8[4:0];
                    byte_pan <= crtc8[6:5];
                    start_latched <= 1;
                end else if (retrace && (vbe ? vnext[9:0] == vre : vnext[3:0] == crtc17[3:0])) retrace <= 0;
                if (vnext == 0) begin
                    frame_count <= frame_count + 16'd1;
                    frame_start <= 1;
                end
                // The next line shows the slot fetched for it.
                line_shown <= vnext < vde;
                if (vnext < vde) begin
                    display_slot <= fetch_slot;
                    line_blank <= !slot_done[fetch_slot];
                    if (!slot_done[fetch_slot] && crtc_written) underflows <= underflows + 32'd1;
                    display_row <= slot_row[fetch_slot];
                    display_cursor <= slot_cursor[fetch_slot];
                end
            end
        end
    end

    // ---- Pixel pipeline ---------------------------------------------------------
    // The generator holds the column and dot of the next display dot, so the
    // line buffer has read that column by the time the dot comes. Stage A
    // takes the word; stage B forms the attribute and DAC index; at the next
    // dot the DAC has read that index and capture takes the colour with
    // stage B's valid and blank flags. Each stage moves on a dot.
    // Sampled as the next line starts, from that line's own facts.
    wire panning_off = slot_split[fetch_slot] && attr_mode[5];
    wire [3:0] start_dots = panning_off ? 4'd0 : mode256 ? {1'b0, pel_pan[3:1]} : text ? text_pan : pel_pan;
    // VBE's pixel: v_x is the next dot's source pixel, v_phase its doubled dot.
    reg [9:0] v_x;
    reg v_phase;
    wire [10:0] v_byte_offset = vbe_direct ? {v_x, 1'b0} : {1'b0, v_x};
    wire [10:0] v_position = {8'b0, slot_low[display_slot]} + v_byte_offset;
    wire [63:0] v_beat_data;
    pc386_ram #(.WIDTH(64), .DEPTH(512)) vbe_line (
        .clk(clk), .write(vbe && fetch_valid), .waddress({v_slot, v_received}), .wdata(fetch_data),
        .wbyteenable(1'b1), .read(1'b1), .raddress({display_slot, v_position[10:3]}), .rdata(v_beat_data)
    );
    reg [63:0] a_vbe_beat;
    reg [2:0] a_vbe_byte;
    wire v_pixel_dot = !vbe_double_x || !v_phase;
    always @(posedge clk) begin
        if (reset) begin
            v_x <= 0; v_phase <= 0; a_vbe_beat <= 0; a_vbe_byte <= 0;
        end else if (dot) begin
            a_vbe_beat <= v_beat_data;
            a_vbe_byte <= v_position[2:0];
            if (line_end) begin v_x <= 0; v_phase <= 0; end
            else if (shown_dot) begin
                // A doubled pixel moves on after its second dot.
                v_phase <= vbe_double_x && !v_phase;
                if (!vbe_double_x || v_phase) v_x <= v_x + 10'd1;
            end
        end
    end
    reg a_valid, b_valid;
    reg [3:0] a_sub;
    reg [1:0] a_plane;
    reg [7:0] a_column;
    reg [31:0] a_word;
    reg [7:0] a_font;
    reg b_black;
    reg b_direct;
    reg [23:0] b_rgb;
    reg [7:0] dac_index;
    wire [23:0] dac_rgb;
    reg [9:0] source;   // 256-colour: the source pixel; its plane is source mod 4
    wire [9:0] source_next = source + 10'd1;
    wire pixel_dot = !mode256 || !pixel_phase;
    wire shown_dot = display_area && line_shown;
    always @(posedge clk) begin
        if (reset) begin
            sub <= 0; pixel_phase <= 0; source <= 0; display_column <= 0;
            a_valid <= 0; a_sub <= 0; a_plane <= 0; a_column <= 0; a_word <= 0; a_font <= 0;
        end else if (dot) begin
            a_valid <= vbe ? shown_dot && v_pixel_dot && {2'b0, v_x} < vbe_width && !line_end :
                             shown_dot && pixel_dot && !line_end;
            a_sub <= sub;
            a_plane <= source[1:0];
            a_column <= display_column;
            a_word <= buffer_word;
            a_font <= buffer_font;
            if (line_end) begin
                // The first column and dot of the next line, after panning.
                pixel_phase <= 0;
                source <= {6'b0, start_dots};
                if (mode256) begin display_column <= {6'b0, start_dots[3:2]}; sub <= 0; end
                else if (start_dots >= dots) begin display_column <= 8'd1; sub <= start_dots - dots; end
                else begin display_column <= 8'd0; sub <= start_dots; end
            end else if (shown_dot) begin
                if (mode256) begin
                    pixel_phase <= !pixel_phase;
                    if (pixel_phase) begin
                        source <= source_next;
                        display_column <= source_next[9:2];
                    end
                end else if (sub == dots - 4'd1) begin
                    sub <= 0;
                    display_column <= display_column + 8'd1;
                end else sub <= sub + 4'd1;
            end
        end
    end

    wire char_blink = !frame_count[4];
    wire cursor_blink = !frame_count[3];
    wire [7:0] character = a_word[7:0];
    wire [7:0] attribute = a_word[15:8];
    wire glyph_bit = a_sub < 4'd8 ? a_font[3'd7 - a_sub[2:0]] :
                     attr_mode[2] && character[7:5] == 3'b110 && a_font[0];
    wire blink_mode = attr_mode[3];
    wire [3:0] text_background = blink_mode ? {1'b0, attribute[6:4]} : attribute[7:4];
    wire cursor_here = !display_cursor[7] && a_column == display_cursor && !crtc10[5] &&
                       display_row >= crtc10[4:0] && display_row <= crtc11[4:0] && cursor_blink;
    wire underline = display_row == crtc20[4:0] && attribute[2:0] == 3'b001 && attribute[6:4] == 3'b000;
    wire text_on = cursor_here || underline || (glyph_bit && !(blink_mode && attribute[7] && !char_blink));
    wire [2:0] bit_index = 3'd7 - a_sub[2:0];
    wire [3:0] planar_attribute = {a_word[{2'd3, bit_index}], a_word[{2'd2, bit_index}], a_word[{2'd1, bit_index}], a_word[{2'd0, bit_index}]};
    wire [1:0] cga_shift = 2'd3 - a_sub[1:0];
    wire [7:0] cga_low = a_sub[2] ? a_word[15:8] : a_word[7:0];
    wire [7:0] cga_high = a_sub[2] ? a_word[31:24] : a_word[23:16];
    wire [3:0] cga_attribute = {cga_high[2 * cga_shift +: 2], cga_low[2 * cga_shift +: 2]};
    wire [3:0] graphic_attribute = (shift_mode[0] ? cga_attribute : a_sub >= 4'd8 ? 4'd0 : planar_attribute);
    wire [3:0] attribute4 = (text ? (text_on ? attribute[3:0] : text_background) : graphic_attribute) & plane_enable;
    assign palette_index = attribute4;
    wire [7:0] attribute_index = attr_mode[7] ? {color_select, palette_value[3:0]} :
                                 {color_select[3:2], palette_value[5:0]};
    wire [7:0] pixel_byte = a_word[8 * a_plane +: 8];
    function automatic [7:0] widen(input [5:0] value);
        widen = {value, value[5:4]};
    endfunction
    function automatic [7:0] widen5(input [4:0] value);
        widen5 = {value, value[4:2]};
    endfunction
    // 15/16 bpp direct-color pixel (even-aligned within the 64-bit beat).
    wire [15:0] vbe_word16 = a_vbe_beat[16 * a_vbe_byte[2:1] +: 16];
    wire [23:0] vbe_rgb15 = {widen5(vbe_word16[14:10]), widen5(vbe_word16[9:5]), widen5(vbe_word16[4:0])};
    wire [23:0] vbe_rgb16 = {widen5(vbe_word16[15:11]), widen(vbe_word16[10:5]), widen5(vbe_word16[4:0])};
    wire screen_off = !video_enable || seq_reset != 2'b11 || seq_clocking[5];
    always @(posedge clk) begin
        if (reset) begin
            b_valid <= 0; b_black <= 0; b_direct <= 0; b_rgb <= 0; dac_index <= 0;
        end else if (dot) begin
            b_valid <= a_valid;
            b_black <= vbe ? line_blank || !vbe_bpp_ok : screen_off || line_blank;
            b_direct <= vbe && vbe_direct;
            b_rgb <= vbe_bpp16 ? vbe_rgb16 : vbe_rgb15;
            dac_index <= (vbe ? a_vbe_beat[8 * a_vbe_byte +: 8] :
                          !attr_pas ? {2'b0, overscan} : mode256 ? pixel_byte : attribute_index) & pel_mask;
        end
    end
    wire unused_tags = ^{tags_full, tags_empty};

    // ---- DAC ----------------------------------------------------------------------
    pc386_ram #(.WIDTH(24), .DEPTH(256)) dac_scan (
        .clk(clk), .write(dac_write), .waddress(dac_write_index), .wdata(dac_write_data), .wbyteenable(1'b1),
        .read(1'b1), .raddress(dac_index), .rdata(dac_rgb)
    );
    wire [23:0] dac_cpu;
    pc386_ram #(.WIDTH(24), .DEPTH(256)) dac_copy (
        .clk(clk), .write(dac_write), .waddress(dac_write_index), .wdata(dac_write_data), .wbyteenable(1'b1),
        .read(1'b1), .raddress(dac_read_index), .rdata(dac_cpu)
    );
    assign dac_read_data = dac_read_cycle == 2'd0 ? dac_cpu[23:16] : dac_read_cycle == 2'd1 ? dac_cpu[15:8] : dac_cpu[7:0];
    wire [31:0] pixel_word = b_black ? 32'd0 :
                             b_direct ? {8'd0, b_rgb} :
                             dac_8bit ? {8'd0, dac_rgb} :
                             {8'd0, widen(dac_rgb[23:18]), widen(dac_rgb[15:10]), widen(dac_rgb[7:2])};

    // ---- Capture ---------------------------------------------------------------------
    // Pixels pair into beats; each completed line leaves its beat count in a
    // descriptor queue, so the writer never bursts across a line.
    reg [31:0] low_pixel;
    reg pair;
    reg [8:0] line_beats;
    reg beat_push;
    reg [63:0] beat_data;
    wire beat_full, beat_empty;
    wire [63:0] beat_head;
    wire [7:0] beat_count;
    reg beat_pop;
    wire beat_accepted = beat_push && !beat_full;
    wire beat_dropped = beat_push && beat_full;
    pc386_fifo #(.WIDTH(64), .DEPTH(128)) beats (
        .clk(clk), .reset(reset), .push(beat_push && !beat_full), .din(beat_data), .full(beat_full),
        .pop(beat_pop), .dout(beat_head), .empty(beat_empty), .count(beat_count)
    );
    reg [28:0] pixel_address;
    reg [7:0] pixel_burstcount;
    reg pixel_write;
    wire pixel_waitrequest;
    wire [8:0] descriptor_head;
    wire descriptor_empty, descriptor_full;
    wire [3:0] descriptor_count;
    reg descriptor_pop;
    reg [8:0] descriptor_data;
    reg descriptor_pending, line_close_wait, line_abort_pending;
    wire descriptor_push = descriptor_pending && !descriptor_full;
    pc386_fifo #(.WIDTH(9), .DEPTH(8)) descriptors (
        .clk(clk), .reset(reset), .push(descriptor_push), .din(descriptor_data), .full(descriptor_full),
        .pop(descriptor_pop), .dout(descriptor_head), .empty(descriptor_empty), .count(descriptor_count)
    );
    reg [1:0] capture_buffer;
    reg [9:0] capture_line, width_seen;
    reg frame_end_pending, frame_open, frame_valid, capture_active;
    wire line_capturing = capture_line < 10'd600;
    // Push side: on each pixel; at each display line's end, pad and describe.
    wire line_closing = dot && line_end && line_shown;
    wire writer_idle = descriptor_empty && beat_empty && !pixel_write && !descriptor_push && !beat_push &&
                       !descriptor_pending && !line_close_wait;
    wire trailer_ready;
    wire source_sof = dot && line_end && vnext == 0;
    wire begin_capture = source_sof && writer_idle && !frame_open && !frame_end_pending && trailer_ready;
    wire [1:0] next_capture_buffer = (frame_buffer != 0 && present_buffer != 0) ? 2'd0 :
                                     (frame_buffer != 1 && present_buffer != 1) ? 2'd1 : 2'd2;
    wire capture_pixel = frame_open && !frame_end_pending && capture_active && !line_close_wait && !beat_dropped &&
                         dot && b_valid && line_capturing && pixel_x < 10'd800;
    always @(posedge clk) begin
        beat_push <= 0;
        frame_done <= 0;
        if (reset) begin
            low_pixel <= 0; pair <= 0; line_beats <= 0; beat_data <= 0; descriptor_data <= 0;
            capture_buffer <= 0; capture_line <= 0; width_seen <= 0; pixel_x <= 0;
            frame_end_pending <= 0; frame_open <= 0; frame_valid <= 0; capture_active <= 0;
            descriptor_pending <= 0; line_close_wait <= 0; line_abort_pending <= 0; capture_drops <= 0;
            frame_buffer <= 0; frame_width <= 0; frame_height <= 0; frame_sequence <= 0;
        end else begin
            if (descriptor_push) descriptor_pending <= 0;
            if (beat_accepted) line_beats <= line_beats + 9'd1;
            if (beat_dropped) begin
                capture_drops <= capture_drops + 32'd1;
                frame_valid <= 0;
                capture_active <= 0;
                if (!line_closing && !line_close_wait) line_abort_pending <= 1;
            end
            if (capture_pixel) begin
                pixel_x <= pixel_x + 10'd1;
                if (pair) begin
                    beat_push <= 1; beat_data <= {pixel_word, low_pixel};
                end else low_pixel <= pixel_word;
                pair <= !pair;
            end
            // Pipeline latency: a line's last pixel leaves stage C two dots
            // after its last display dot, well before the line ends.
            if (line_closing && frame_open) begin
                if (line_capturing && (capture_active || line_abort_pending || beat_dropped)) begin
                    if (capture_active && pair && !beat_dropped) begin
                        beat_push <= 1;
                        beat_data <= {32'd0, low_pixel};
                    end
                    // Resolve a final padded beat's accept/drop result on the
                    // following clock before recording the accepted beat count.
                    line_close_wait <= 1;
                    if (line_abort_pending || beat_dropped) line_abort_pending <= 0;
                    if (capture_line == 0) width_seen <= pixel_x;
                    capture_line <= capture_line + 10'd1;
                end
                pair <= 0; pixel_x <= 0;
                if (vnext >= vde) frame_end_pending <= 1;
            end
            if (line_close_wait) begin
                descriptor_data <= line_beats + {8'd0, beat_accepted};
                descriptor_pending <= 1;
                line_beats <= 0;
                line_close_wait <= 0;
                if (descriptor_full) begin
                    capture_drops <= capture_drops + 32'd1;
                    frame_valid <= 0;
                    capture_active <= 0;
                end
            end
            // Publish once every line of the frame is written.
            if (frame_end_pending && writer_idle) begin
                frame_end_pending <= 0;
                frame_open <= 0;
                capture_active <= 0;
                if (frame_valid) begin
                    frame_done <= 1;
                    frame_buffer <= capture_buffer;
                    frame_width <= width_seen;
                    frame_height <= capture_line > 10'd600 ? 10'd600 : capture_line;
                    frame_sequence <= frame_sequence + 16'd1;
                end
            end
            // The BIOS can shorten vertical total before updating display
            // end. Drain the closing row but never publish a truncated frame.
            if (source_sof && frame_open && !frame_end_pending) begin
                frame_valid <= 0;
                frame_end_pending <= 1;
            end
            if (source_sof) begin
                if (begin_capture) begin
                    capture_line <= 0;
                    width_seen <= 0;
                    line_beats <= 0;
                    pair <= 0;
                    pixel_x <= 0;
                    // A buffer that is neither the newest complete one nor
                    // the presenter's; the old writer has fully drained.
                    capture_buffer <= next_capture_buffer;
                    frame_open <= 1;
                    frame_valid <= 1;
                    capture_active <= 1;
                end else capture_active <= 0;
            end
        end
    end
    // Writer: bursts of up to 16 beats within a line.
    reg [9:0] write_line;
    reg [8:0] write_beat, burst_left;
    wire [8:0] line_left = descriptor_head - write_beat;
    wire line_known = !descriptor_empty;
    wire [8:0] ready_beats = {1'b0, beat_count};
    wire [8:0] burst = line_known ? (line_left > 9'd16 ? 9'd16 : line_left) : 9'd16;
    wire can_burst = !pixel_write && (line_known ? (line_left != 0 && ready_beats >= burst) : ready_beats >= 9'd16);
    wire beat_taken = pixel_write && !pixel_waitrequest;
    always @* begin
        beat_pop = beat_taken;
        descriptor_pop = !pixel_write && line_known && line_left == 0;
    end
    always @(posedge clk) begin
        if (reset) begin
            pixel_write <= 0; pixel_address <= 0; pixel_burstcount <= 0; write_line <= 0; write_beat <= 0; burst_left <= 0;
        end else begin
            // On early wrap the FIFO can be empty even though a full row
            // of bursts has been written and its descriptor is still due.
            if (begin_capture) begin
                write_line <= 0;
                write_beat <= 0;
            end
            if (descriptor_pop) begin write_line <= write_line + 10'd1; write_beat <= 0; end
            else if (can_burst) begin
                pixel_write <= 1;
                pixel_burstcount <= burst[7:0];
                burst_left <= burst;
                // Line l starts at beat 400 l: 512 l - 128 l + 16 l.
                pixel_address <= CAPTURE_BASE + {9'b0, capture_buffer, 18'b0} +
                               {10'b0, write_line, 9'b0} - {12'b0, write_line, 7'b0} + {15'b0, write_line, 4'b0} +
                               {20'b0, write_beat};
            end
            if (beat_taken) begin
                write_beat <= write_beat + 9'd1;
                burst_left <= burst_left - 9'd1;
                if (burst_left == 9'd1) pixel_write <= 0;
            end
        end
    end
    // Parallel IEEE CRC32. Build the linear transform at elaboration so
    // each output is a parity tree, rather than 32 serial polynomial steps.
    function automatic [31:0] crc_basis(input integer index);
        reg [31:0] value;
        integer i;
        begin
            value = 32'b1 << index;
            for (i = 0; i < 32; i = i + 1)
                value = (value >> 1) ^ (value[0] ? 32'hedb88320 : 32'b0);
            crc_basis = value;
        end
    endfunction

    // A trailer occupies the last cache line of each 2 MiB slot, beyond the
    // 800 x 600 surface. Its token is cleared before reusing the slot, and
    // written with the geometry only after all payload commands were accepted.
    // The HPS checks the token across its copy and CRCs the active pixel bytes:
    // the SDRAM controller can reorder physical writes across different pages.
    generate if (NATIVE_CAPTURE) begin: native_capture
        localparam [28:0] TRAILER = CAPTURE_BASE + 29'h3fff8;
        localparam [2:0] CLEAR_SLOTS = 0, IDLE = 1, INVALIDATE = 2, STAMP = 3, SIGNATURE = 4, COMMIT = 5;
        reg [2:0] state;
        reg [1:0] slot;
        reg [31:0] token;
        reg [63:0] stamp;
        reg rectangular;
        reg [31:0] crc;

        // Initialize at configuration. A machine hold must not reuse a generation.
        initial token = 32'd0;

        wire [31:0] crc_input = crc ^ pixel_word;
        wire [31:0] next_crc;
        for (genvar bit_out = 0; bit_out < 32; bit_out = bit_out + 1) begin: crc_bit
            wire [31:0] terms;
            for (genvar bit_in = 0; bit_in < 32; bit_in = bit_in + 1) begin: crc_term
                localparam [31:0] COLUMN = crc_basis(bit_in);
                assign terms[bit_in] = COLUMN[bit_out] && crc_input[bit_in];
            end
            assign next_crc[bit_out] = ^terms;
        end
        assign trailer_ready = state == IDLE;
        assign pixel_waitrequest = !trailer_ready || cap_waitrequest;
        assign cap_write = trailer_ready ? pixel_write : !reset;
        assign cap_burstcount = trailer_ready ? pixel_burstcount : 8'd1;
        wire [28:0] address = TRAILER + {9'b0, slot, 18'b0};
        assign cap_address = trailer_ready ? pixel_address :
                             state == STAMP ? address + 29'd1 :
                             state == SIGNATURE ? address + 29'd2 : address;
        assign cap_writedata = trailer_ready ? beat_head :
                               state == STAMP ? stamp :
                               state == SIGNATURE ? {~crc, 32'h31435646} :
                               state == COMMIT ? {6'b0, frame_height, 6'b0, frame_width, token} : 64'b0;

        always @(posedge clk) begin
            if (reset) begin
                state <= CLEAR_SLOTS;
                slot <= 0;
                stamp <= 0;
                rectangular <= 0;
                crc <= 32'hffffffff;
            end else begin
                if (begin_capture) begin
                    slot <= next_capture_buffer;
                    token <= token == 32'hffffffff ? 32'd1 : token + 32'd1;
                    stamp <= system_clocks;
                    crc <= 32'hffffffff;
                    rectangular <= 1;
                end else if (capture_pixel) crc <= next_crc;
                if (line_closing && frame_open && capture_line != 0 && line_capturing && pixel_x != width_seen)
                    rectangular <= 0;
                case (state)
                    CLEAR_SLOTS: if (!cap_waitrequest) begin
                        if (slot == 2) state <= IDLE;
                        else slot <= slot + 2'd1;
                    end
                    IDLE: if (begin_capture) state <= INVALIDATE;
                          else if (frame_end_pending && writer_idle && frame_valid && rectangular &&
                                   width_seen != 0 && capture_line != 0) state <= STAMP;
                    INVALIDATE: if (!cap_waitrequest) state <= IDLE;
                    STAMP: if (!cap_waitrequest) state <= SIGNATURE;
                    SIGNATURE: if (!cap_waitrequest) state <= COMMIT;
                    COMMIT: if (!cap_waitrequest) state <= IDLE;
                    default: state <= CLEAR_SLOTS;
                endcase
            end
        end
    end else begin: hdmi_capture_only
        assign trailer_ready = 1'b1;
        assign pixel_waitrequest = cap_waitrequest;
        assign cap_write = pixel_write;
        assign cap_burstcount = pixel_burstcount;
        assign cap_address = pixel_address;
        assign cap_writedata = beat_head;
    end endgenerate
endmodule
