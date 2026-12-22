module fes_dreamcast_live_video_tb;
    logic memory_clk = 0, pixel_clk = 0;
    initial forever #5 memory_clk = !memory_clk;
    initial forever #7 pixel_clk = !pixel_clk;

    logic memory_reset = 1, fb_enable = 1, scanout_239_enable = 0;
    logic [1:0] fb_depth = 2'b01;
    logic [29:0] fb_size = 30'h00177d3f;
    logic [23:0] fb_address = 24'h10;
    logic [10:0] h;
    logic [9:0] v;
    wire hdmi_vs = v >= 10'd725 && v < 10'd730;
    always @(posedge pixel_clk) begin
        if (h == 11'd1649) begin
            h <= 0;
            v <= v == 10'd749 ? 10'd0 : v + 1'b1;
        end else h <= h + 1'b1;
    end

    wire video_read, video_ready, video_fault, video_select, video_de;
    wire [22:4] video_address;
    wire [7:0] video_beats_after_first;
    wire [127:0] video_pixels;
    wire [23:0] video_rgb;
    wire [24:0] memory_address;
    wire [7:0] memory_length;
    wire memory_valid, memory_response_ready;
    reg memory_response_valid;
    reg [255:0] memory_data;
    logic [5:0] memory_delay, cycle;
    logic [24:0] response_address;
    logic [7:0] beats_left;
    wire memory_ready = memory_delay == 0 && !memory_response_valid && cycle[2:0] != 3'b000;
    wire last_response = beats_left == 0;
    int video_bursts, partial_bursts, xrgb_beats, rgb24_beats;
    wire guest_ready, guest_response_valid;
    reg guest_outstanding;
    int guest_returns;
    initial begin
        h = 0;
        v = 10'd724;
        memory_response_valid = 0;
        memory_delay = 0;
        cycle = 0;
        response_address = 0;
        beats_left = 0;
        video_bursts = 0;
        partial_bursts = 0;
        xrgb_beats = 0;
        rgb24_beats = 0;
        guest_outstanding = 0;
        guest_returns = 0;
    end
    always @(posedge memory_clk) begin
        assert (!video_fault) else $fatal(1, "unexpected Bank B read fault");
        if (guest_ready) begin
            assert (!guest_outstanding) else $fatal(1, "duplicate guest address acceptance");
            guest_outstanding <= 1;
        end
        if (guest_response_valid) begin
            assert (guest_outstanding && memory_data == {16{16'hdeaf}})
                else $fatal(1, "guest did not receive its own read response");
            guest_outstanding <= 0;
            guest_returns <= guest_returns + 1;
        end
    end

    logic unused_scanout_latch;
    fes_dreamcast_scanout scanout (
        .scanout_latch(unused_scanout_latch), .scanout_239_enable,
        .memory_clk, .memory_reset, .fb_enable, .fb_depth, .fb_size, .fb_address,
        .memory_read(video_read), .memory_address(video_address),
        .memory_beats_after_first(video_beats_after_first), .memory_ready(video_ready),
        .memory_fault(video_fault), .memory_pixels(video_pixels), .pixel_clk, .hdmi_vs,
        .pixel_stream_ready(1'b1), .video_select, .video_de, .video_rgb
    );
    fes_dreamcast_video_read reader (
        .clk(memory_clk), .reset(memory_reset), .guest_address(25'h1000020), .guest_length(8'd0),
        .guest_valid(!memory_reset && !guest_outstanding), .guest_response_ready(1'b1),
        .guest_ready, .guest_response_valid, .video_read, .video_address, .video_beats_after_first, .video_ready,
        .video_fault, .video_pixels, .memory_address, .memory_length, .memory_valid, .memory_response_ready,
        .memory_ready, .memory_response_valid, .memory_last(last_response), .memory_response(2'b00), .memory_data
    );

    function automatic logic [15:0] pattern(input int picture, x, y);
        return {5'(x ^ (picture * 7)), 6'(y + (picture * 9)), 5'((x + y) ^ (picture * 11))};
    endfunction

    function automatic logic [23:0] pattern32(input int x, y);
        return {8'(x ^ y), 8'(y * 13 + 19), 8'(x + 3 * y + 23)};
    endfunction

    function automatic logic [255:0] physical_beat(input logic [24:0] address);
        logic [255:0] beat;
        int linear, picture, offset, pitch;
        logic [31:0] raw_pixel;
        if (address == 25'h1000020) return {16{16'hdeaf}};
        for (int p = 0; p < 16; p++) begin
            // Alternate 32-bit words. Bits 1:0 within each word stay in order.
            linear = (int'(address) >> 1) + ((p / 2) % 2) * 'h400000 + (p / 4) * 4 + (p % 2) * 2;
            if ((linear & 'h300000) == 'h100000) begin
                // Disjoint, equal-offset buffers in the two linear banks.
                for (int i=0; i<2; ++i) begin
                    offset = (linear & 'hfffff) + i;
                    raw_pixel = {8'd0,pattern32((offset % 1920) / 3, offset / 1920 + (linear >> 22))};
                    beat[p*16+i*8+:8] = raw_pixel[(offset%3)*8+:8];
                end
            end else if (linear >= 'h200000 && linear < 'h400000) begin
                offset = linear - 'h200000;
                raw_pixel = {8'ha5, pattern32((offset % 2560) / 4, offset / 2560)};
                beat[p * 16+:16] = p % 2 == 0 ? raw_pixel[15:0] : raw_pixel[31:16];
            end else begin
                if (linear >= 'h600000) begin
                    picture = 1;
                    offset = linear - 'h600030;
                    pitch = 2560;
                end else begin
                    picture = 0;
                    offset = linear - 'h10;
                    pitch = 1280;
                end
                beat[p * 16+:16] = pattern(picture, (offset % pitch) / 2, offset / pitch);
            end
        end
        return beat;
    endfunction

    always @(posedge memory_clk) begin
        cycle <= cycle + 1'b1;
        if (memory_valid && memory_ready) begin
            assert (memory_length <= 7 && (int'(memory_address[7:5]) + int'(memory_length)) <= 7)
                else $fatal(1, "invalid AXI burst at %h length %0d", memory_address, memory_length);
            if (memory_address == 25'h1000020) begin
                assert (memory_length == 0) else $fatal(1, "guest read became a burst");
            end else if (memory_length == 7) video_bursts <= video_bursts + 1;
            else partial_bursts <= partial_bursts + 1;
            response_address <= memory_address;
            beats_left <= memory_length;
            // Delays exceed the previous single-beat test by enough to miss a line.
            memory_delay <= 6'd30 + {3'b0, cycle[2:0]};
        end else if (memory_delay != 0) begin
            memory_delay <= memory_delay - 1'b1;
            if (memory_delay == 1) begin
                memory_data <= physical_beat(response_address);
                memory_response_valid <= 1;
            end
        end else if (memory_response_valid && memory_response_ready) begin
            if (video_ready && !video_address[22] && response_address >= 25'h400000 && response_address < 25'h800000)
                xrgb_beats <= xrgb_beats + 1;
            if (video_ready && response_address >= 25'h200000 && response_address < 25'h400000)
                rgb24_beats <= rgb24_beats + 1;
            memory_response_valid <= 0;
            if (!last_response) begin
                response_address <= response_address + 25'd32;
                beats_left <= beats_left - 1'b1;
                memory_delay <= 6'd1;
            end
        end
    end

    function automatic logic [23:0] expand(input logic [15:0] color);
        return {color[15:11], color[15:13], color[10:5], color[10:9], color[4:0], color[4:2]};
    endfunction

    task automatic check_frame(input int picture);
        logic [23:0] expected;
        bit xrgb, repeat_565;
        int pixels, picture_bottom;
        pixels = 0;
        xrgb = picture == 2 || picture == 3;
        repeat_565 = picture == 1 || picture == 4;
        picture_bottom = (picture == 1 || picture == 6) ? 596 :
                         (picture == 4 || picture == 5) ? 598 : 600;
        do @(negedge pixel_clk); while (h != 0 || v != 0 || !video_select);
        do begin
            assert (video_select && video_de == (h < 1280 && v < 720))
                else $fatal(1, "HDMI raster disagrees at %0d,%0d", h, v);
            if (h >= 320 && h < 960 && v >= 120 && int'(v) < picture_bottom) begin
                if (picture >= 5)
                    expected = pattern32(int'(h) - 320, picture == 7 ? int'(v) - 120 :
                                         ((int'(v) - 120) / 2) + picture - 5);
                else if (xrgb)
                    expected = pattern32(int'(h) - 320, ((int'(v) - 120) / 2) * 2 + picture - 2);
                else
                    expected = expand(pattern(int'(repeat_565), int'(h) - 320,
                        repeat_565 ? (int'(v) - 120) / 2 : int'(v) - 120));
                pixels++;
            end else expected = 0;
            assert (video_rgb == expected)
                else $fatal(1, "frame %0d pixel %0d,%0d got %h expected %h", picture, h, v, video_rgb, expected);
            if (h == 40 && v == 230) begin
                // Each new descriptor must wait for the next HDMI frame.
                case (picture)
                    0: begin
                        fb_address = 24'h600030;
                        fb_size = 30'h1413b53f;
                    end
                    1: begin
                        fb_depth = 2'b11;
                        fb_address = 24'h200000;
                        fb_size = 30'h2813be7f;
                    end
                    2: fb_address = 24'h200a00;
                    3: begin
                        // The stock game requests a 239-row RGB565 field.
                        fb_depth = 2'b01;
                        fb_address = 24'h600030;
                        fb_size = 30'h1413b93f;
                    end
                    4: begin
                        fb_depth = 2'b10;
                        fb_address = 24'h100000;
                        fb_size = {10'd1,10'd238,10'd479};
                    end
                    5: begin
                        fb_address = 24'h500000;
                        fb_size = {10'd1,10'd237,10'd479};
                    end
                    6: begin
                        fb_address = 24'h100000;
                        fb_size = {10'd1,10'd479,10'd479};
                    end
                    default: ;
                endcase
            end
            @(negedge pixel_clk);
        end while (h != 0 || v != 720);
        assert (pixels == (picture_bottom - 120) * 640)
            else $fatal(1, "frame completed with %0d pixels", pixels);
    endtask

    initial begin
        repeat (8) @(negedge memory_clk);
        memory_reset = 0;
        check_frame(0);
        check_frame(1);
        check_frame(2);
        check_frame(3);
        do @(negedge pixel_clk); while (h != 0 || v != 0);
        assert (!video_select) else $fatal(1, "239-row mode ignored the disabled gate");
        scanout_239_enable = 1;
        check_frame(4);
        check_frame(5);
        check_frame(6);
        check_frame(7);
        assert (rgb24_beats == (239 + 238 + 480) * 120)
            else $fatal(1, "Packed pixel beats duplicated or skipped: %0d", rgb24_beats);
        fb_enable = 0;
        do @(negedge pixel_clk); while (h != 0 || v != 0);
        assert (!video_select && video_rgb == 0) else $fatal(1, "disabled framebuffer still owned HDMI");
        assert (guest_returns > 10000) else $fatal(1, "no contention on the memory port");
        assert (video_bursts > 8000 && partial_bursts > 1000)
            else $fatal(1, "missing aligned or partial scanout reads");
        assert (xrgb_beats == 2 * 240 * 160)
            else $fatal(1, "XRGB field line was reread or skipped: %0d memory beats", xrgb_beats);
        $display("Dreamcast RGB565, RGB888 and both XRGB8888 fields, full HDMI raster under guest contention PASS");
        $finish;
    end
    initial begin
        #190000000;
        $fatal(1, "live scanout test timed out");
    end
endmodule
