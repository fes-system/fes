// Line-buffered RGB565, RGB888 and XRGB8888 scanout inside the board's 720p HDMI raster.
// The command and acknowledgement tokens own each line across the clocks.
module fes_dreamcast_scanout (
    input  logic memory_clk, memory_reset,
    input  logic scanout_239_enable,
    input  logic fb_enable,
    input  logic [1:0] fb_depth,
    input  logic [29:0] fb_size,
    input  logic [23:0] fb_address,
    output logic memory_read,
    output logic [22:4] memory_address,
    output logic [7:0] memory_beats_after_first,
    input  logic memory_ready, memory_fault,
    input  logic [127:0] memory_pixels,
    input  logic pixel_clk, hdmi_vs, pixel_stream_ready,
    output logic scanout_latch,
    output logic video_select, video_de,
    output logic [23:0] video_rgb
);
    localparam logic [10:0] LEFT = 11'd320, RIGHT = 11'd960;
    localparam logic [9:0] TOP = 10'd120, BOTTOM = 10'd600;

    logic frame_request = 0, frame_ack = 0, frame_available = 0;
    logic [1:0] line_request = 0, line_ack = 0;
    (* preserve, dont_merge, async_reg = "true" *) logic [1:0] memory_frame_sync = 0;
    (* preserve, dont_merge, async_reg = "true" *) logic [1:0] memory_line_sync0 = 0;
    (* preserve, dont_merge, async_reg = "true" *) logic [1:0] memory_line_sync1 = 0;
    (* preserve, dont_merge, async_reg = "true" *) logic [1:0] pixel_frame_sync = 0;
    (* preserve, dont_merge, async_reg = "true" *) logic [1:0] pixel_available_sync = 0;
    (* preserve, dont_merge, async_reg = "true" *) logic [1:0] pixel_repeat_sync = 0;
    (* preserve, dont_merge, async_reg = "true" *) logic [1:0] pixel_rgb24_sync = 0;
    (* preserve, dont_merge, async_reg = "true" *) logic [1:0] pixel_rgb32_sync = 0;
    (* preserve, dont_merge, async_reg = "true" *) logic [1:0] pixel_line_sync0 = 0;
    (* preserve, dont_merge, async_reg = "true" *) logic [1:0] pixel_line_sync1 = 0;

    always_ff @(posedge memory_clk) begin
        memory_frame_sync <= {memory_frame_sync[0], frame_request};
        memory_line_sync0 <= {memory_line_sync0[0], line_request[0]};
        memory_line_sync1 <= {memory_line_sync1[0], line_request[1]};
    end

    wire [1:0] requested_lines = {memory_line_sync1[1], memory_line_sync0[1]};
    wire [9:0] source_last_row = fb_size[19:10];
    wire repeat_field = source_last_row == 10'd237 || source_last_row == 10'd239 ||
                        (scanout_239_enable && source_last_row == 10'd238);
    wire rgb565_mode = fb_depth == 2'b01 && fb_size[9:0] == 10'd319 &&
        (repeat_field || source_last_row == 10'd479) &&
        (fb_size[29:20] == 10'd1 || (repeat_field && fb_size[29:20] == 10'd321)) &&
        fb_address <= 24'h76a000;
    // Packed 640-pixel rows use 480 words, or 120 memory beats. Bound
    // the last byte for a full frame, a contiguous field or a woven pair.
    wire rgb24_mode = fb_depth == 2'b10 && fb_size[9:0] == 10'd479 &&
        ((fb_size[29:20] == 10'd1 && ((repeat_field && fb_address <= 24'h78f800) ||
          (source_last_row == 10'd479 && fb_address <= 24'h71f000))) ||
         (repeat_field && fb_size[29:20] == 10'd481 && fb_address <= 24'h71f780));
    // The PVR counts 32-bit words. 640 XRGB8888 pixels occupy 2560 bytes,
    // with an interlaced stride of 5120 bytes between source rows.
    wire rgb32_mode = fb_depth == 2'b11 && fb_size[9:0] == 10'd639 &&
        repeat_field && fb_size[29:20] == 10'd641 && fb_address <= 24'h6d4a00;
    wire supported = fb_enable && fb_address[3:0] == 0 && (rgb565_mode || rgb24_mode || rgb32_mode);

    logic loading = 0, frame_repeat = 0, frame_rgb24 = 0, frame_rgb32 = 0, line_has_source = 0;
    assign scanout_latch = !memory_reset && !loading && frame_ack != memory_frame_sync[1] && supported;
    logic [8:0] next_row = 0, last_row = 0;
    logic [8:0] stride_beats = 0;
    logic [7:0] write_beat = 0;
    logic [22:4] row_address = 0, beat_address = 0;
    wire [7:0] last_beat = frame_rgb32 ? 8'd159 : frame_rgb24 ? 8'd119 : 8'd79;
    wire write_bank = next_row[0];
    wire write_data = loading && (!line_has_source || memory_ready) && !memory_reset;
    (* ramstyle = "M20K, no_rw_check" *) logic [127:0] line_buffer [0:511];

    assign memory_read = loading && line_has_source && !memory_reset;
    assign memory_address = beat_address;
    assign memory_beats_after_first = last_beat - write_beat;

    // Banks are written only after the pixel side requests a replacement,
    // and acknowledged only after the last write crosses the RAM port.
    always_ff @(posedge memory_clk)
        if (write_data)
            line_buffer[{write_bank, write_beat}] <= line_has_source && !memory_fault ? memory_pixels : 128'b0;

    always_ff @(posedge memory_clk) begin
        if (memory_reset) begin
            loading <= 0;
            frame_available <= 0;
            frame_ack <= memory_frame_sync[1];
            line_ack <= requested_lines;
        end else if (loading) begin
            if (write_data) begin
                beat_address <= beat_address + 1'b1;
                write_beat <= write_beat + 1'b1;
                if (line_has_source && memory_fault) frame_available <= 0;
                if (write_beat == last_beat) begin
                    loading <= 0;
                    line_ack[write_bank] <= requested_lines[write_bank];
                    next_row <= next_row + 1'b1;
                    row_address <= row_address + {10'b0, stride_beats};
                end
            end
        end else if (frame_ack != memory_frame_sync[1]) begin
            frame_ack <= memory_frame_sync[1];
            frame_available <= supported;
            frame_repeat <= repeat_field;
            frame_rgb32 <= rgb32_mode;
            frame_rgb24 <= rgb24_mode;
            stride_beats <= rgb32_mode ? 9'd320 :
                            rgb24_mode ? (fb_size[29:20] == 10'd481 ? 9'd240 : 9'd120) :
                            fb_size[29:20] == 10'd321 ? 9'd160 : 9'd80;
            last_row <= source_last_row[8:0];
            row_address <= fb_address[22:4];
            next_row <= 0;
        end else if (next_row < (frame_repeat ? 9'd240 : 9'd480) && line_ack[write_bank] != requested_lines[write_bank]) begin
            loading <= 1;
            line_has_source <= frame_available && next_row <= last_row;
            beat_address <= row_address;
            write_beat <= 0;
        end
    end

    logic [10:0] h = 0;
    logic [9:0] v = 0;
    logic previous_vs = 0, raster_locked = 0, frame_requested = 0, prefetch_sent = 0;
    logic enabled = 0, underrun = 0, line_good = 0;
    logic pixel_repeat = 0, pixel_rgb24 = 0, pixel_rgb32 = 0;
    logic [15:0] previous_tail;
    logic [3:0] byte_lane;
    logic [127:0] pixel_beat;
    logic [2:0] pixel_lane;
    wire [1:0] completed_lines = {pixel_line_sync1[1], pixel_line_sync0[1]};
    wire [9:0] read_x = 10'(h - LEFT + 11'd1);
    wire [15:0] rgb565 = pixel_beat[{pixel_lane, 4'b0}+:16];
    wire [23:0] rgb888 = pixel_beat[{pixel_lane[1:0], 5'b0}+:24];
    // Fetch the beat containing the last byte of the BGR triple. The
    // preceding pixel fetched any bytes that straddle the beat boundary.
    wire [11:0] last_byte = 12'(read_x) * 3 + 12'd2;
    wire [143:0] joined = {pixel_beat,previous_tail};
    wire [23:0] packed_rgb = joined[{1'b0,byte_lane,3'b0}+:24];
    wire [23:0] expanded565 = {rgb565[15:11], rgb565[15:13], rgb565[10:5],
                               rgb565[10:9], rgb565[4:0], rgb565[4:2]};
    wire picture_row = v >= TOP && v < BOTTOM;
    wire picture_pixel = picture_row && h >= LEFT && h < RIGHT;
    // TOP is a multiple of four. Keep ownership through both HDMI rows
    // of a bobbed field line so the memory port fetches that line once.
    wire read_bank = pixel_repeat ? v[1] : v[0];
    wire [7:0] read_beat = pixel_rgb32 ? read_x[9:2] : pixel_rgb24 ? last_byte[11:4] : {1'b0, read_x[9:3]};
    wire line_finished = pixel_repeat ? v[0] && v < BOTTOM - 4 : v < BOTTOM - 2;

    assign video_select = enabled && pixel_stream_ready;
    assign video_de = h < 11'd1280 && v < 10'd720;
    assign video_rgb = picture_pixel && line_good && pixel_available_sync[1] ?
        (pixel_rgb32 ? rgb888 : pixel_rgb24 ? packed_rgb : expanded565) : 24'b0;

    always_ff @(posedge pixel_clk) begin
        previous_vs <= hdmi_vs;
        // The parent generates 1650x750 with VS rising on line 725.
        // Lock to that edge without changing the configured HDMI timing.
        if (hdmi_vs && !previous_vs) begin
            raster_locked <= 1;
            h <= 11'd1;
            v <= 10'd725;
        end else if (h == 11'd1649) begin
            h <= 0;
            v <= v == 10'd749 ? 10'd0 : v + 1'b1;
        end else h <= h + 1'b1;

        pixel_frame_sync <= {pixel_frame_sync[0], frame_ack};
        pixel_available_sync <= {pixel_available_sync[0], frame_available};
        pixel_repeat_sync <= {pixel_repeat_sync[0], frame_repeat};
        pixel_rgb24_sync <= {pixel_rgb24_sync[0], frame_rgb24};
        pixel_rgb32_sync <= {pixel_rgb32_sync[0], frame_rgb32};
        pixel_line_sync0 <= {pixel_line_sync0[0], line_ack[0]};
        pixel_line_sync1 <= {pixel_line_sync1[0], line_ack[1]};
        byte_lane <= last_byte[3:0];
        previous_tail <= pixel_beat[127:112];
        pixel_beat <= line_buffer[{read_bank, read_beat}];
        pixel_lane <= read_x[2:0];

        if (h == 0 && v == 10'd720) begin
            frame_requested <= pixel_stream_ready && raster_locked &&
                frame_request == pixel_frame_sync[1] && line_request == completed_lines;
            if (pixel_stream_ready && raster_locked &&
                frame_request == pixel_frame_sync[1] && line_request == completed_lines)
                frame_request <= !frame_request;
            prefetch_sent <= 0;
        end
        if (v >= 10'd720 && !(v == 10'd720 && h == 0) && frame_requested &&
            frame_request == pixel_frame_sync[1] && !prefetch_sent) begin
            prefetch_sent <= 1;
            line_request <= ~line_request;
        end
        if (h == 11'd1649 && v == 10'd749) begin
            // The memory side holds the mode from frame acknowledgment
            // through the last requested line. The blanking interval lets
            // the synchronized mode bits settle before they are sampled.
            enabled <= raster_locked && prefetch_sent && pixel_available_sync[1];
            pixel_repeat <= pixel_repeat_sync[1];
            pixel_rgb24 <= pixel_rgb24_sync[1];
            pixel_rgb32 <= pixel_rgb32_sync[1];
            underrun <= 0;
            line_good <= 0;
        end
        if (picture_row && h == LEFT - 1'b1) begin
            line_good <= enabled && !underrun && line_request[read_bank] == completed_lines[read_bank];
            if (enabled && line_request[read_bank] != completed_lines[read_bank])
                underrun <= 1;
        end
        if (h == RIGHT - 1'b1 && line_good && picture_row && line_finished)
            line_request[read_bank] <= !line_request[read_bank];
    end
endmodule
