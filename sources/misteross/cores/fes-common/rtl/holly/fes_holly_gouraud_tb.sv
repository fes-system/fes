module fes_holly_gouraud_tb;
    logic clk = 0, reset = 1;
    always #5 clk <= !clk;

    logic ta_reset = 0, list_init = 0, start = 0, ta_valid = 0, ta_last = 0;
    logic [3:0] list_context = 0, render_context = 0;
    logic ta_ready;
    logic [31:0] ta_data = 0;
    logic [4:0] list_done;
    logic parameter_progress;
`include "fes_holly_scene_tb.svh"
    logic [19:0] primitive_count;
    logic frame_begin, frame_valid, frame_done, fault;
    logic frame_ready, texture_half_offset = 1, texture_valid, texture_ready;
    logic texture_invalidate = 0, texture_write = 0;
    logic [24:2] texture_write_word = '0;
    logic [2:0] texture_write_span = 0;
    logic [28:0] texture_address;
    logic [255:0] texture_data;
    logic [9:0] frame_x;
    logic [8:0] frame_y;
    logic [15:0] frame_color;
    bit began, finished, overlapped;
    always_ff @(posedge clk) begin
        if (frame_begin) began <= 1;
        if (frame_done) finished <= 1;
    end
    int cycle = 0, written = 0, progress = 0, lists = 0;
    logic seen[3][32][32];
    logic unused;
    assign unused = &{1'b0, texture_address, frame_begin};
    assign texture_ready = 0;
    assign texture_data = 0;
    // Stop the first tile at the drain port until the raster writes a
    // fragment in the other bank. Then vary downstream backpressure.
    assign frame_ready = overlapped && cycle % 5 != 0;
    always_ff @(posedge clk)
        if (!reset && frame_valid && frame_x < 32 && dut.draw_bank != dut.drain_bank &&
            dut.raster.draw && dut.raster.tile_buffer.write_enable)
            overlapped <= 1;
    logic unused_dividing;
    logic [4:0] unused_trace_bin;
    fes_holly_frame #(.TILES_X(3), .TILES_Y(1)) dut (
        .ta_may_stage(1'b0),
        .discard_parity(2'b00), .single_word_grant(texture_write),
        .region_offer(1'b0), .texture_offer(1'b0), .region_line_tag('0),
        .bin_unretired(1'b0),
        .dual_enable(1'b0), .second_ready(1'b0), .second_valid(), .second_address(),
        .opb_external_write_pages(8'd0), .perspective_dividing(unused_dividing), .trace_bin(unused_trace_bin), .scene_read_hit(1'b0), .scene_pack_next(2'd0), .scene_pack_prefetch(2'd0), .scene_pack_data(), .scene_pack_mask(), .*);

    // One continuous RGB888 plane over the two triangles of a strip.
    function automatic logic [23:0] rgb(input int x, y);
        return {8'(17+6*x), 8'(13+12*y), 8'(235-3*x-6*y)};
    endfunction

    localparam logic [31:0] COLOR_0 = {8'hff, rgb(0,0)};
    localparam logic [31:0] COLOR_1 = {8'hff, rgb(32,0)};
    localparam logic [31:0] COLOR_2 = {8'hff, rgb(0,16)};
    localparam logic [31:0] COLOR_3 = {8'hff, rgb(32,16)};
    always_ff @(posedge clk) begin
        cycle <= cycle + 1;
        assert (cycle < 100000);
        if (!reset) begin
            assert (!fault && !texture_valid);
            if (parameter_progress) begin
                progress <= progress + 1;
                if (progress >= 4) begin
                    assert (32'(itp) == 'h100000 + (progress-3)*60);
                end else begin
                    assert (32'(itp) == (progress < 2 ? (progress+1)*60 : 196 + (progress-2)*76));
                end
            end
            if (|list_done) begin
                assert (list_done == (lists == 1 ? 5'b00100 : 5'b00001));
                lists <= lists + 1;
            end
            if (frame_valid && frame_ready) begin
                int x, y, red, green, blue;
                logic [15:0] expected;
                x = int'(frame_x) - (frame_x < 64 ? 16 : 48);
                y = int'(frame_y);
                // The background spans 480 lines, sampled at pixel centers.
                red = 239 - y/2;
                blue = y/2;
                green = 0;
                if (x >= 0 && x < 32 && y < 16) begin
                    red = 17 + 6*x + 3;
                    green = 13 + 12*y + 6;
                    blue = 235 - 3*x - 6*y - 5;
                    begin
                        int alpha;
                        if (x < 16) begin
                            alpha = 16 + 8*x + 4*y + 6;
                            red = ((220-8*x)*alpha)/256 + (red*(256-alpha))/256;
                            green = ((20+8*y)*alpha)/256 + (green*(256-alpha))/256;
                            blue = ((36+4*x+4*y)*alpha)/256 + (blue*(256-alpha))/256;
                        end else begin
                            // The top-left coverage rule assigns the diagonal to the second triangle.
                            logic [31:0] flat_argb;
                            flat_argb = x-16+y < 15 ? 32'h4080e020 : 32'hc0105090;
                            alpha = int'(flat_argb[31:24]);
                            red = (int'(flat_argb[23:16])*alpha)/256 + (red*(256-alpha))/256;
                            green = (int'(flat_argb[15:8])*alpha)/256 + (green*(256-alpha))/256;
                            blue = (int'(flat_argb[7:0])*alpha)/256 + (blue*(256-alpha))/256;
                        end
                    end
                end
                begin
                    int threshold;
                    // Independent MSB-first Bayer construction for top-down rows.
                    threshold = 8 * int'(frame_x[0] != frame_y[0]) +
                                4 * int'(!frame_y[0]) + 2 * int'(frame_x[1] != frame_y[1]) +
                                int'(!frame_y[1]);
                    red += threshold / 2;
                    green += threshold / 4;
                    blue += threshold / 2;
                    expected = {red > 255 ? 5'h1f : 5'(red >> 3),
                                green > 255 ? 6'h3f : 6'(green >> 2),
                                blue > 255 ? 5'h1f : 5'(blue >> 3)};
                end
                assert (frame_color == expected)
                    else $fatal(1, "(%d,%d) got %h expected %h", frame_x, frame_y, frame_color, expected);
                assert (frame_x < 96 && frame_y < 32 && !seen[frame_x[6:5]][frame_y[4:0]][frame_x[4:0]]);
                seen[frame_x[6:5]][frame_y[4:0]][frame_x[4:0]] <= 1;
                written <= written + 1;
            end
        end
    end

    task automatic packet(input logic [31:0] words[8]);
        for (int i = 0; i < 8; ++i) begin
            @(negedge clk);
            ta_valid = 1;
            ta_last = i == 7;
            ta_data = words[i];
            do @(posedge clk); while (!ta_ready);
        end
        @(negedge clk);
        ta_valid = 0;
        ta_last = 0;
    endtask

    initial begin
        repeat (3) @(negedge clk);
        reset = 0;
        configure_scene(3);
        // A no-clear, empty region must keep the preceding tile's colors.
        // Its output is queued behind the drain of the same physical bank.
        scene_ram['hc0c] = 32'hc0000008;
        for (int i = 1; i < 6; ++i) scene_ram['hc0c+i] = 32'h80000000;
        // Skip the first vertex of an XYZ+ARGB strip at byte address 0x800.
        scene_ram['h200] = 32'hc8800000;
        scene_ram['h20a] = 32'hfff00000;
        scene_ram['h20e] = 32'hfff00000;
        scene_ram['h212] = 32'hff0000f0;
        // The foreground is two float ULPs in front of Z=1. The strict
        // greater-than test must keep these surfaces distinct through writeback.
        reg_write('h22,32'h3f800000);
        reg_write('h23,32'h01001001);
        // Three-vertex group limit forces the TA to retain the last two vertices.
        // The pad word is ignored. The first header keeps tiles 0 and 1 even
        // after the rectangle is changed for subsequent polygons.
        packet('{32'h20000000, 0, 0, 32'hffffffff, 0, 0, 1, 0});
        packet('{32'h80820002, 32'h88800000, 32'h20800000, 0, 0, 0, 0, 0});
        packet('{32'h20000000, 0, 0, 0, 1, 0, 1, 0});
        packet('{32'he0000000, 32'h41800000, 0, 32'h3f800002, 0, 0, COLOR_0, 0});
        packet('{32'he0000000, 32'h42400000, 0, 32'h3f800002, 0, 0, COLOR_1, 0});
        packet('{32'he0000000, 32'h41800000, 32'h41800000, 32'h3f800002, 0, 0, COLOR_2, 0});
        packet('{32'hf0000000, 32'h42400000, 32'h41800000, 32'h3f800002, 0, 0, COLOR_3, 0});
        packet('{default:0});
        // Live BIOS translucent header. Colors vary across a 16x16
        // rectangle covering the left half of the opaque Gouraud strip.
        packet('{32'h828f0002, 32'hc8800000, 32'h949024db, 0, 0, 0, 0, 0});
        packet('{32'he0000000, 32'h41800000, 0, 32'h3f800002, 0, 0, 32'h10e01020, 0});
        packet('{32'he0000000, 32'h42000000, 0, 32'h3f800002, 0, 0, 32'h90601060, 0});
        packet('{32'he0000000, 32'h41800000, 32'h41800000, 32'h3f800002, 0, 0, 32'h50e09060, 0});
        packet('{32'hf0000000, 32'h42000000, 32'h41800000, 32'h3f800002, 0, 0, 32'hd06090a0, 0});
        // Frame 95 header. Each triangle takes its newest vertex's ARGB.
        packet('{32'h828e0000, 32'hc8800000, 32'h949024db, 32'hbf4b96e5, 0, 0, 0, 0});
        packet('{32'he0000000, 32'h42000000, 0, 32'h3f800002, 0, 0, 32'hffff0000, 0});
        packet('{32'he0000000, 32'h42400000, 0, 32'h3f800002, 0, 0, 32'hff0000ff, 0});
        packet('{32'he0000000, 32'h42000000, 32'h41800000, 32'h3f800002, 0, 0, 32'h4080e020, 0});
        packet('{32'hf0000000, 32'h42400000, 32'h41800000, 32'h3f800002, 0, 0, 32'hc0105090, 0});
        packet('{default:0});
        // A timeout can reinitialize the submitted list without replacing
        // it. Check the same image, including the translucent lists.
        list_init = 1;
        @(negedge clk);
        list_init = 0;
        reg_write('h12,9);
        start = 1;
        @(negedge clk);
        start = 0;
        reg_write('h12,1); // Current frame keeps its latched dither setting.
        wait (began);
        @(negedge clk);
        list_context = 1;
        configure_context();
        list_init = 1;
        @(negedge clk);
        list_init = 0;
        // LIST_INIT does not replace the user rectangle. Tile 0 is still
        // outside the rectangle set in the previous context.
        packet('{32'h80830002, 32'h88800000, 32'h20800000, 0, 0, 0, 0, 0});
        // Ten vertices at a three-vertex group limit wrap the TA's strip
        // slots. Let only the first three groups touch the tile so its
        // object pointer block does not have to grow during this fixture.
        for (int i=0; i<10; i++) begin
            packet('{i == 9 ? 32'hf0000000 : 32'he0000000,
                i == 1 ? 32'h41800000 : i >= 3 ? 32'hc1800000 : 32'd0,
                i == 2 ? 32'h41800000 : 32'd0, 32'h3f800000, 0, 0, 32'hff000000 | 32'(i), 0});
        end
        packet('{default:0});
        assert (!finished && !frame_done);
        wait (frame_done);
        @(negedge clk);
        assert (progress == 12 && lists == 3 && primitive_count == 6 && written == 3072);
        assert (scene_ram['h1400] == 32'h40200000);
        for (int strip=0; strip<8; strip++)
            for (int vertex=0; vertex<3; vertex++)
                assert (scene_ram['h1006+strip*15+vertex*4] == (32'hff000000 | 32'(strip+vertex)))
                    else $fatal(1, "Retained vertex mismatch in strip %0d slot %0d", strip, vertex);
        assert (overlapped);
        // The other context is populated but not rendered. A repeat init
        // must leave its head alone, then the first real packet replaces it.
        list_init = 1;
        @(negedge clk);
        list_init = 0;
        repeat (128) @(negedge clk);
        assert (scene_ram['h1400] == 32'h40200000);
        packet('{32'h80830002, 32'h88800000, 32'h20800000, 0, 0, 0, 0, 0});
        assert (scene_ram['h1400] == 32'hf0000000);
        $display("Gouraud, dither, stalled tile drain and TA reinitialization PASS");
        $finish;
    end
endmodule
