module fes_holly_texture_tb;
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
    logic frame_ready = 1, texture_half_offset = 1, texture_valid, texture_ready;
    logic texture_invalidate = 0, texture_write = 0;
    logic [24:2] texture_write_word = '0;
    logic [2:0] texture_write_span = 0;
    logic [28:0] texture_address;
    logic [255:0] texture_data;
    logic [9:0] frame_x;
    logic [8:0] frame_y;
    logic [15:0] frame_color;
    logic [15:0] pixels[32][32];
    int cycles = 0, reads = 0, written = 0;
    int cold_reads;
    logic overwrite_word = 0, white_texture = 0;
    localparam logic [28:0] CHANGED_WORD = 29'h0400_0110;
    logic format_test = 0, linear_layout = 0, uniform_texel = 0;
    logic verify_batched_taps = 0;
    int tap_requests = 0, batch_cycles = 0;
    logic expect_clamp_fault = 0;
    bit checking_layers;
    int layer_cycles = 0;
    logic [15:0] format_texel;
    logic check_texture_row = 0;
    logic [28:0] expected_row;
    logic overlap_test = 0;
    logic [15:0] first_order[32][32];
    int shaded_winners = 0, tag_reads = 0;
    logic stalled = 0;
    logic [28:0] stalled_address;
    logic unused;
    assign unused = &{1'b0, list_done, parameter_progress, 32'(itp), frame_begin};

    logic unused_dividing;
    logic [4:0] unused_trace_bin;
    fes_holly_frame #(.TILES_X(1), .TILES_Y(1)) dut (
        .ta_may_stage(1'b0),
        .discard_parity(2'b00), .single_word_grant(texture_write),
        .region_offer(1'b0), .texture_offer(1'b0), .region_line_tag('0),
        .bin_unretired(1'b0),
        .dual_enable(1'b0), .second_ready(1'b0), .second_valid(), .second_address(),
        .opb_external_write_pages(8'd0), .perspective_dividing(unused_dividing), .trace_bin(unused_trace_bin), .scene_read_hit(1'b0), .scene_pack_next(2'd0), .scene_pack_prefetch(2'd0), .scene_pack_data(), .scene_pack_mask(), .*);

    // Twiddled 8x8 texture: alpha 8, red follows X, green follows Y.
    // Adjacent halfwords are adjacent in Y in each Morton pair.
    for (genvar lane=0; lane<8; lane++) begin : memory_lane
        wire [28:0] word_address = {texture_address[28:5], 3'(lane), 2'b0};
        always_comb begin
            logic [5:0] index;
            logic [2:0] x, y;
            index = {word_address[6:2], 1'b0};
            x = {index[5], index[3], index[1]};
            y = {index[4], index[2], index[0]};
            texture_data[lane*32+:32] = {4'h8, 1'b0, x, 1'b0, (y + 3'd1), 4'h0,
                            4'h8, 1'b0, x, 1'b0, y, 4'h0};
            if (verify_batched_taps && linear_layout) begin
                x = index[2:0];
                y = index[5:3];
                texture_data[lane*32+:32] = {4'h8, 1'b0, (x + 3'd1), 1'b0, y, 4'h0,
                               4'h8, 1'b0, x, 1'b0, y, 4'h0};
            end
            if (format_test) begin
                // In a 16x8 texture, (9,2) is halfword 41 in row order
                // and halfword 70 in the second 8x8 Morton block.
                texture_data[lane*32+:32] = linear_layout ? {format_texel, 16'b0} : {16'b0, format_texel};
            end else if (white_texture && !verify_batched_taps)
                texture_data[lane*32+:32] = 32'hffff_ffff;
            if (uniform_texel)
                texture_data[lane*32+:32] = {2{format_texel}};
            if (overlap_test)
                texture_data[lane*32+:32] = word_address == 29'h0400_0100 ? 32'h07e007e0 : 32'hf800f800;
            if (overwrite_word && word_address == CHANGED_WORD)
                texture_data[lane*32+:32] = 0;
        end
    end
    assign texture_ready = cycles % 4 == 0;

    bit check_prefix;
    logic [1:0] expected_prefix;
    int observed_prefix;
    always_ff @(posedge clk) begin
        cycles <= cycles + 1;
        if (!reset) begin
            assert (!fault || (expect_clamp_fault && dut.region_fault));
            if (check_prefix && dut.raster.texture_raster.sampler.full_load) begin
                assert (dut.raster.texture_raster.sampler.load_prefix == expected_prefix)
                    else $fatal(1, "Gouraud division selected the wrong starting digit");
                observed_prefix <= observed_prefix + 1;
            end
            if (stalled)
                assert (texture_valid && texture_address == stalled_address);
            stalled <= texture_valid && !texture_ready;
            stalled_address <= texture_address;
            if (verify_batched_taps && dut.raster.texture_raster.sampler.cache_request &&
                dut.raster.texture_raster.sampler.cache_ready)
                tap_requests <= tap_requests + 1;
            if (overlap_test && dut.tag_read) begin
                // One frame-resolve read covers four adjacent owner tags.
                assert (dut.tag_address == 10'(4*tag_reads));
                tag_reads <= tag_reads + 1;
            end
            if (overlap_test && dut.raster.texture_raster.enqueue) begin
                assert (dut.raster.resolve_pass && dut.raster.texture_raster.active_material[19:0] == 20'h20)
                    else $fatal(1, "hidden opaque fragment reached the texture sampler");
                shaded_winners <= shaded_winners + 1;
            end
            if (texture_valid && texture_ready) begin
                if (check_texture_row) begin
                    assert (texture_address == expected_row)
                        else $fatal(1, "Texture line %h expected %h", texture_address, expected_row);
                end else if (overlap_test) begin
                    assert (texture_address == 29'h0400_0100);
                end else if (format_test) begin
                    assert (texture_address == (linear_layout ? 29'h0400_0140 : 29'h0400_0180));
                end else begin
                    assert (texture_address >= 29'h0400_0100 && texture_address < 29'h0400_0180);
                end
                assert (texture_address[4:0] == 0);
                reads <= reads + 1;
            end
            if (frame_valid && frame_ready) begin
                assert (frame_x < 32 && frame_y < 32);
                pixels[frame_y[4:0]][frame_x[4:0]] <= frame_color;
                written <= written + 1;
            end
        end
    end

    task automatic packet(input logic [31:0] words[8], input int first_word = 0,
                          input logic [7:0] stall_beats = '0);
        for (int i = first_word; i < 8; ++i) begin
            @(negedge clk);
            if (stall_beats[i]) begin
                ta_valid = 0;
                ta_data = 0;
                repeat (2) @(negedge clk);
            end
            ta_valid = 1;
            ta_last = i == 7;
            ta_data = words[i];
            do @(posedge clk); while (!ta_ready);
        end
        @(negedge clk);
        ta_valid = 0;
        ta_last = 0;
    endtask

    task automatic render_frame();
        @(negedge clk);
        start = 1;
        @(negedge clk);
        start = 0;
        wait (frame_done);
        @(negedge clk);
    endtask

    function automatic logic [15:0] expected(input int x, y);
        real w, u, v;
        int tx, ty, fu, fv, red, green;
        // Vertices (0,0), (8,0), (0,8) have reciprocal depths 1, 2, 1.
        w = 1.0 + (real'(x) + 0.5) / 8.0;
        u = ((real'(x) + 0.5) * 2.0 / w) - 0.5;
        v = ((real'(y) + 0.5) / w) - 0.5;
        tx = int'($floor(u));
        ty = int'($floor(v));
        fu = int'($floor((u - real'(tx)) * 32.0));
        fv = int'($floor((v - real'(ty)) * 32.0));
        red = (17 * (tx * (32-fu) + (tx+1) * fu)) / 32;
        green = (17 * ((ty & 7) * (32-fv) + ((ty+1) & 7) * fv)) / 32;
        // Half intensity scales face RGB to 127 and keeps alpha.
        // ARGB4444 alpha expands to 136. Each blend term truncates separately.
        red = ((red * 127 / 256) * 136) / 256;
        green = ((green * 127 / 256) * 136) / 256;
        return {5'(red >> 3), 6'(green >> 2), 5'(255 * 120 / 256 >> 3)};
    endfunction

    task automatic check_direct_format(input logic linear, input logic [2:0] fmt,
                                       input logic [15:0] texel, expected_pixel,
                                       input bit opaque = 0, packed_uv = 0);
        int previous_reads;
        logic [31:0] u_word;
        previous_reads = reads;
        format_test = 1;
        linear_layout = linear;
        format_texel = texel;
        list_init = 1;
        texture_invalidate = 1;
        @(negedge clk);
        list_init = 0;
        texture_invalidate = 0;
        packet('{(opaque ? 32'h808c000a : 32'h828c000a) | 32'(packed_uv), 32'hc8800000,
                 opaque ? 32'h208800c8 : 32'h949000c8,
                 {2'b0, fmt, linear, 26'h20}, 0, 0, 0, 0});
        // All three vertices sample (9/16, 2/8) with white modulation.
        u_word = packed_uv ? 32'h3f103e80 : 32'h3f100000;
        packet('{32'he0000000, 0, 0, 32'h3f800000, u_word, 32'h3e800000, '1, 0});
        packet('{32'he0000000, 32'h41000000, 0, 32'h3f800000, u_word, 32'h3e800000, '1, 0});
        packet('{32'hf0000000, 0, 32'h41000000, 32'h3f800000, u_word, 32'h3e800000, '1, 0});
        packet('{default:0});
        render_frame();
        assert (reads == previous_reads + 1 && primitive_count == 1 && pixels[1][1] == expected_pixel)
            else $fatal(1, "layout %d format %d texel %h got %h expected %h",
                        linear, fmt, texel, pixels[1][1], expected_pixel);
    endtask

    task automatic check_batched_taps(input bit linear, input logic [31:0] u, v,
                                      input int expected_requests, input logic [15:0] expected_pixel);
        int start_requests;
        start_requests = tap_requests;
        verify_batched_taps = 1;
        linear_layout = linear;
        format_test = 0;
        list_init = 1;
        texture_invalidate = 1;
        @(negedge clk);
        list_init = 0;
        texture_invalidate = 0;
        packet('{32'h808c000a, 32'hc8800000, 32'h208820c0,
                 32'h10000020 | (32'(linear) << 26), 0, 0, 0, 0});
        packet('{32'he0000000, 0, 0, 32'h3f800000, u, v, '1, 0});
        packet('{32'he0000000, 32'h41000000, 0, 32'h3f800000, u, v, '1, 0});
        packet('{32'hf0000000, 0, 32'h41000000, 32'h3f800000, u, v, '1, 0});
        packet('{default:0});
        render_frame();
        assert (tap_requests == start_requests + expected_requests && pixels[1][1] == expected_pixel)
            else $fatal(1, "linear=%b u=%h v=%h got %d requests, pixel %h, expected %d and %h",
                        linear, u, v, tap_requests-start_requests, pixels[1][1],
                        expected_requests, expected_pixel);
        verify_batched_taps = 0;
    endtask

    task automatic check_linear_pitch(input bit selected, input bit rgb565);
        // Sample row four. Virtua Tennis uses 640-pixel RGB565 rows
        // inside a nominal 1024-wide texture. Video uses 320 in 512.
        logic [28:0] natural_pitch, pitch;
        logic [15:0] expected_pixel;
        natural_pitch = rgb565 ? 1024 : 512;
        pitch = rgb565 ? 640 : 320;
        expected_pixel = rgb565 ? 16'hf800 : 16'h8410;
        list_init = 1;
        texture_invalidate = 1;
        check_texture_row = 1;
        uniform_texel = 1;
        format_texel = rgb565 ? 16'hf800 : 16'h8080;
        @(negedge clk);
        list_init = 0;
        texture_invalidate = 0;
        packet('{32'h808c000a, 32'hc8800000, rgb565 ? 32'h208000f8 : 32'h208000f0,
                 (rgb565 ? 32'h0c000020 : 32'h1c000020) | (selected ? 32'h02000000 : 0), 0, 0, 0, 0});
        packet('{32'he0000000, 0, 0, 32'h3f800000, 0, 32'h3f000000, '1, 0});
        packet('{32'he0000000, 32'h41000000, 0, 32'h3f800000, 0, 32'h3f000000, '1, 0});
        packet('{32'hf0000000, 0, 32'h41000000, 32'h3f800000, 0, 32'h3f000000, '1, 0});
        packet('{default:0});
        reg_write('h39, rgb565 ? 20 : 10);
        expected_row = 29'h04000100 + (selected ? pitch : natural_pitch) * 8;
        start = 1;
        @(negedge clk);
        start = 0;
        reg_write('h39, 0);
        wait (frame_done);
        @(negedge clk);
        assert (pixels[1][1] == expected_pixel)
            else $fatal(1, "Linear pitch selection %b produced %h", selected, pixels[1][1]);
        expected_row = 29'h04000100 + natural_pitch * 8;
        texture_invalidate = 1;
        @(negedge clk);
        texture_invalidate = 0;
        render_frame();
        assert (pixels[1][1] == expected_pixel)
            else $fatal(1, "Zero pitch did not restore natural width");
        check_texture_row = 0;
        uniform_texel = 0;
    endtask

    task automatic check_split_intensity_and_additive();
        format_test = 0;
        white_texture = 1;
        list_init = 1;
        texture_invalidate = 1;
        @(negedge clk);
        list_init = 0;
        texture_invalidate = 0;
        // Type 2 supplies both face colors in the second header transfer.
        // Gap each beat, including the final blue component consumed by INTERPRET.
        packet('{32'h808c00ae,32'hc8800000,32'h208800c0,32'h10000020,0,0,0,0});
        packet('{32'h3f800000,32'h3f800000,0,0,32'h3f800000,0,32'h3f800000,32'h3f800000},0,8'hff);
        packet('{32'he0000000,0,0,32'h3f800000,0,0,32'h3f000000,32'h3f000000});
        packet('{32'he0000000,32'h41000000,0,32'h3f800000,0,0,32'h3f000000,32'h3f000000});
        packet('{32'hf0000000,0,32'h41000000,32'h3f800000,0,0,32'h3f000000,32'h3f000000});
        packet('{default:0});
        render_frame();
        assert (primitive_count == 1 && pixels[1][1] == 16'h7bef)
            else $fatal(1, "split intensity produced %h", pixels[1][1]);
        list_init = 1;
        @(negedge clk);
        list_init = 0;
        // UV16 + intensity without offset uses an inline face color. Word 5
        // is padding, word 6 remains base intensity, and word 7 is ignored.
        packet('{32'h808c002b,32'hc8800000,32'h208800c0,32'h10000020,
                 32'h3f800000,32'h3f800000,0,0});
        packet('{32'he0000000,0,0,32'h3f800000,32'h3f003e80,32'h7fc00000,32'h3f000000,32'h3f800000});
        packet('{32'he0000000,32'h41000000,0,32'h3f800000,32'h3f003e80,32'h7fc00000,32'h3f000000,32'h3f800000});
        packet('{32'hf0000000,0,32'h41000000,32'h3f800000,32'h3f003e80,32'h7fc00000,32'h3f000000,32'h3f800000});
        packet('{default:0});
        render_frame();
        assert (primitive_count == 1 && pixels[1][1] == 16'h7800 && pixels[31][31] == 0)
            else $fatal(1, "UV16 base intensity produced %h", pixels[1][1]);
        list_init = 1;
        @(negedge clk);
        list_init = 0;
        // Three source-alpha/one layers should saturate red and not green.
        packet('{32'h828c000a,32'hc8800000,32'h849000c0,32'h10000020,0,0,0,0});
        for (int i=0; i<3; ++i) begin
            packet('{32'he0000000,0,0,32'h3f800000,0,0,32'h80ff4000,0});
            packet('{32'he0000000,32'h41000000,0,32'h3f800000,0,0,32'h80ff4000,0});
            packet('{32'hf0000000,0,32'h41000000,32'h3f800000,0,0,32'h80ff4000,0});
        end
        packet('{default:0});
        render_frame();
        assert (primitive_count == 3 && pixels[1][1] == 16'hfae0)
            else $fatal(1, "source-alpha/one blending produced %h", pixels[1][1]);
    endtask

    task automatic check_mirrored_uv_range();
        logic [15:0] baseline_pixels[32][32];
        logic [31:0] u0, u1, v0, v1;
        format_test = 0;
        white_texture = 0;
        // Single-level trilinear passes A and B must match the bilinear frame.
        for (int mode=1; mode<=3; mode++) for (int shifted=0; shifted<2; shifted++) begin
            list_init = 1;
            texture_invalidate = 1;
            @(negedge clk);
            list_init = 0;
            texture_invalidate = 0;
            // Same perspective triangle, mirrored on both axes. The second
            // render adds +10 U and -12 V to all three unwrapped vertices.
            packet('{32'h828c000a,32'hc8800000,32'h949600c0 | (mode << 13),32'h10000020,0,0,0,0});
            u0 = shifted != 0 ? 32'h41200000 : 0;
            u1 = shifted != 0 ? 32'h41300000 : 32'h3f800000;
            v0 = shifted != 0 ? 32'hc1400000 : 0;
            v1 = shifted != 0 ? 32'hc1300000 : 32'h3f800000;
            packet('{32'he0000000,0,0,32'h3f800000,u0,v0,32'hffffffff,0});
            packet('{32'he0000000,32'h41800000,0,32'h40000000,u1,v0,32'hffffffff,0});
            packet('{32'hf0000000,0,32'h41800000,32'h3f800000,u0,v1,32'hffffffff,0});
            packet('{default:0});
            render_frame();
            assert (primitive_count == 1 && pixels[1][1] != pixels[6][6]);
            for (int y=0; y<32; y++) for (int x=0; x<32; x++) begin
                if (mode == 1 && shifted == 0) baseline_pixels[y][x] = pixels[y][x];
                else assert (pixels[y][x] == baseline_pixels[y][x])
                    else $fatal(1, "Filter %0d, shifted=%0d changed pixel (%0d,%0d): %h != %h", mode, shifted,
                                x, y, pixels[y][x], baseline_pixels[y][x]);
            end
        end
        $display("Perspective texture repeat survives UV outside the interpolator range PASS");
    endtask

    task automatic overlap_triangle(input bit near_face);
        logic [31:0] z;
        z = near_face ? 32'h40000000 : 32'h3f800000;
        packet('{32'h808c000a, 32'hc8800000, 32'h208800c8,
                 near_face ? 32'h08000020 : 32'h08000040, 0, 0, 0, 0});
        packet('{32'he0000000, 0, 0, z, 0, 0, '1, 0});
        packet('{32'he0000000, 32'h41000000, 0, z, 0, 0, '1, 0});
        packet('{32'hf0000000, 0, 32'h41000000, z, 0, 0, '1, 0});
    endtask

    task automatic check_visibility(input bit near_first);
        int visible_pixels, samples_before, reads_before, tags_before;
        tags_before = tag_reads;
        visible_pixels = 0;
        samples_before = shaded_winners;
        reads_before = reads;
        overlap_test = 1;
        list_init = 1;
        texture_invalidate = 1;
        @(negedge clk);
        list_init = 0;
        texture_invalidate = 0;
        overlap_triangle(near_first);
        overlap_triangle(!near_first);
        packet('{default:0});
        render_frame();
        for (int y=0; y<32; y++) for (int x=0; x<32; x++) begin
            if (pixels[y][x] == 16'h07e0) visible_pixels++;
            else assert (pixels[y][x] == 0);
            if (near_first) assert (pixels[y][x] == first_order[y][x]);
            else first_order[y][x] = pixels[y][x];
        end
        assert (tag_reads - tags_before == 256 && visible_pixels > 0 && shaded_winners-samples_before == visible_pixels &&
                reads-reads_before == 1 && pixels[1][1] == 16'h07e0);
        overlap_test = 0;
    endtask

    task automatic check_overlay_sprite(input bit redraw);
        // Full red rows establish a depth floor at 0.5. The green ALWAYS
        // sprite writes 0.25, so a later blue face at 0.375 wins only
        // inside the sprite. Check both even and odd visibility lanes.
        list_init = 1;
        texture_invalidate = 1;
        format_test = 0;
        white_texture = 1;
        @(negedge clk);
        list_init = 0;
        texture_invalidate = 0;
        packet('{32'h80800000, 32'hc8800000, 32'h20800000, 0, 0, 0, 0, 0});
        packet('{32'he0000000, 0, 0, 32'h3f000000, 0, 0, 32'hffff0000, 0});
        packet('{32'he0000000, 32'h42800000, 0, 32'h3f000000, 0, 0, 32'hffff0000, 0});
        packet('{32'hf0000000, 0, 32'h42800000, 32'h3f000000, 0, 0, 32'hffff0000, 0});
        packet('{32'ha0000009, 32'he0000000, 32'h208804c0, 32'h08000020, 32'hff00ff00, 0, 0, 0});
        packet('{32'hffffffff, 0, 0, 32'h3e800000, 32'h41000000, 0, 32'h3e800000, 32'h41000000});
        packet('{32'h41000000, 32'h3e800000, 0, 32'h41000000, 0, 0, 32'h3e800000, 32'h3f803f80});
        if (redraw) begin
            packet('{32'h80800000, 32'hc8800000, 32'h20800000, 0, 0, 0, 0, 0});
            packet('{32'he0000000, 0, 0, 32'h3ec00000, 0, 0, 32'hff0000ff, 0});
            packet('{32'he0000000, 32'h42800000, 0, 32'h3ec00000, 0, 0, 32'hff0000ff, 0});
            packet('{32'hf0000000, 0, 32'h42800000, 32'h3ec00000, 0, 0, 32'hff0000ff, 0});
        end
        packet('{default:0});
        render_frame();
        for (int y = 0; y < 32; ++y)
            for (int x = 0; x < 32; ++x)
                assert (pixels[y][x] == (x < 8 && y < 8 ? (redraw ? 16'h001f : 16'h07e0) : 16'hf800))
                    else $fatal(1,"ALWAYS sprite redraw=%b at %0d,%0d got %h",redraw,x,y,pixels[y][x]);
        white_texture = 0;
    endtask

    task automatic check_shading(input bit split, negative_face, input logic [31:0] tsp,
                                 input logic [15:0] expected_pixel, input bit reverse_xy = 0,
                                 input logic [31:0] argb = 32'h00ffffff);
        // A quad with either initial determinant. Its second triangle
        // reverses winding, sometimes in the next ISP parameter block.
        // A uniform half-transparent red ARGB4444 texture exercises
        // both point sampling and the pipelined bilinear path.
        uniform_texel = 1;
        format_test = 1;
        linear_layout = 0;
        format_texel = 16'h8f00;
        list_init = 1;
        texture_invalidate = 1;
        @(negedge clk);
        list_init = 0;
        texture_invalidate = 0;
        packet('{split ? 32'h8280000a : 32'h828c000a,
                 negative_face ? 32'h98000000 : 32'h90000000, tsp, 32'h10000020, 0, 0, 0, 0});
        for (int j = 0; j < 4; j++)
            packet('{j == 3 ? 32'hf0000000 : 32'he0000000,
                     (reverse_xy ? j[1] : j[0]) ? 32'h41000000 : 0,
                     (reverse_xy ? j[0] : j[1]) ? 32'h41000000 : 0,
                     32'h3f800000, 32'h3f100000, 32'h3e800000, argb, 0});
        packet('{default:0});
        render_frame();
        uniform_texel = 0;
        for (int y = 0; y < 8; ++y)
            for (int x = 0; x < 8; ++x)
                assert (pixels[y][x] == expected_pixel)
                    else $fatal(1,"cull=%b split=%b TSP=%h (%0d,%0d) got %h expected %h",
                                negative_face, split, tsp, x, y, pixels[y][x], expected_pixel);
    endtask

    task automatic check_untextured_cull(input bit translucent, reverse_xy, negative_face);
        // A three-vertex limit splits this quad after the first triangle.
        // Both halves must keep the original facing, including when the
        // header requests a shadow (PCW bit 7) as in MDK2's save dialog.
        logic [15:0] expected_pixel;
        expected_pixel = reverse_xy != negative_face ? 0 : (translucent ? 16'h7800 : 16'hf800);
        list_init = 1;
        @(negedge clk);
        list_init = 0;
        packet('{translucent ? 32'h82800082 : 32'h80800082,
                 negative_face ? 32'hd8800000 : 32'hd0800000,
                 translucent ? 32'h94b004c0 : 32'h20a00440, 0, 0, 0, 0, 0});
        for (int j = 0; j < 4; j++)
            packet('{j == 3 ? 32'hf0000000 : 32'he0000000,
                     (reverse_xy ? j[1] : j[0]) ? 32'h41000000 : 0,
                     (reverse_xy ? j[0] : j[1]) ? 32'h41000000 : 0,
                     32'h3f800000, 0, 0, 32'h80ff0000, 0});
        packet('{default:0});
        render_frame();
        for (int y = 0; y < 8; ++y)
            for (int x = 0; x < 8; ++x)
                assert (pixels[y][x] == expected_pixel)
                    else $fatal(1,"Untextured strip blend=%b reverse=%b facing=%b at %0d,%0d got %h",
                                translucent, reverse_xy, negative_face, x, y, pixels[y][x]);
    endtask

    task automatic check_translucent_fog();
        // The zeroed fog table leaves half-alpha green for the blend.
        list_init = 1;
        @(negedge clk);
        list_init = 0;
        packet('{32'h828c0102, 32'h80000000, 32'h941000c0, 0, 0, 0, 0, 0});
        packet('{32'he0000000, 0, 0, 32'h3f800000, 0, 0, 32'h8000ff00, 0});
        packet('{32'he0000000, 32'h41000000, 0, 32'h3f800000, 0, 0, 32'h8000ff00, 0});
        packet('{32'hf0000000, 0, 32'h41000000, 32'h3f800000, 0, 0, 32'h8000ff00, 0});
        packet('{default:0});
        render_frame();
        assert (pixels[1][1] == 16'h03e0 && pixels[31][31] == 0)
            else $fatal(1,"untextured table fog blend produced %h",pixels[1][1]);
    endtask

    task automatic check_zero_one(input bit presorted, disable_write);
        // Green at 0.25, a smaller ZERO/ONE triangle at 1, blue at 0.5.
        // Presorted lists must keep green under the depth-only triangle.
        // Autosort draws blue first and the final blend must preserve it.
        scene_ram['hc00][29] = presorted;
        list_init = 1;
        @(negedge clk);
        list_init = 0;
        for (int layer = 0; layer < 3; layer++) begin
            logic [31:0] z, size, color;
            z = layer == 0 ? 32'h3e800000 : layer == 1 ? 32'h3f800000 : 32'h3f000000;
            size = layer == 1 ? 32'h40800000 : 32'h41000000;
            color = layer == 0 ? 32'hff00ff00 : 32'hff0000ff;
            if (layer == 1)
                packet('{32'h828c0012, disable_write ? 32'hcc800000 : 32'hc8800000, 32'h0411a4d2, 0, 0, 0, 0, 0});
            else
                packet('{32'h828c0002, 32'hc8000000, 32'h94900000, 0, 0, 0, 0, 0});
            for (int j = 0; j < 3; j++) begin
                logic [31:0] pcw, x, y;
                pcw = j == 2 ? 32'hf0000000 : 32'he0000000;
                x = j == 1 ? size : 0;
                y = j == 2 ? size : 0;
                if (layer == 1)
                    packet('{pcw, x, y, z, j == 0 ? 32'h3f000000 : 32'h3f800000, 32'h3f800000, 0, 0});
                else
                    packet('{pcw, x, y, z, 0, 0, color, 0});
            end
        end
        packet('{default:0});
        render_frame();
        assert (pixels[1][1] == (presorted && !disable_write ? 16'h07e0 : 16'h001f) && pixels[1][4] == 16'h001f)
            else $fatal(1,"ZERO/ONE presort=%b inside=%h outside=%h", presorted, pixels[1][1], pixels[1][4]);
        scene_ram['hc00][29] = 0;
    endtask

    task automatic check_untextured_blend(input logic [31:0] tsp, input logic [15:0] expected_pixel);
        // ONE/SRCALPHA uses half alpha. The other modes must ignore
        // varying Gouraud alpha, even on a vertex with zero alpha.
        list_init = 1;
        @(negedge clk);
        list_init = 0;
        for (int layer = 0; layer < 2; layer++) begin
            logic [31:0] color;
            color = layer == 0 ? 32'hff20ff80 : 32'h804080ff;
            packet('{32'h828c0002, 32'hc0800000, layer == 0 ? 32'h94900000 : tsp, 0, 0, 0, 0, 0});
            if (layer == 1 && tsp[31:24] != 8'h30) color[31:24] = 0;
            packet('{32'he0000000, 0, 0, 32'h3f800000, 0, 0, color, 0});
            if (layer == 1 && tsp[31:24] != 8'h30) color[31:24] = 8'hff;
            packet('{32'he0000000, 32'h41000000, 0, 32'h3f800000, 0, 0, color, 0});
            packet('{32'hf0000000, 0, 32'h41000000, 32'h3f800000, 0, 0, color, 0});
        end
        packet('{default:0});
        render_frame();
        assert (pixels[1][1] == expected_pixel && pixels[31][31] == 0)
            else $fatal(1,"TSP %h produced %h expected %h",tsp,pixels[1][1],expected_pixel);
    endtask

    task automatic check_accumulators(input logic [31:0] tsp, input logic [15:0] expected_pixel,
                                     input bit populate_secondary = 1);
        int passes;
        passes = tsp[31:24] == 8'h96 ? 3 : tsp[31:24] == 8'h24 ? 2 : 1;
        // Seed the primary accumulator with alpha 128. Equal depth lets
        // every following pass operate on the same pixels, in list order.
        uniform_texel = 1;
        format_test = 0;
        linear_layout = 0;
        format_texel = 16'h8f00;
        list_init = 1;
        texture_invalidate = 1;
        @(negedge clk);
        list_init = 0;
        texture_invalidate = 0;
        packet('{32'h828c0002,32'hc0800000,32'h20900000,0,0,0,0,0});
        packet('{32'he0000000,0,0,32'h3f800000,0,0,32'h8040ff00,0});
        packet('{32'he0000000,32'h41000000,0,32'h3f800000,0,0,32'h8040ff00,0});
        packet('{32'hf0000000,0,32'h41000000,32'h3f800000,0,0,32'h8040ff00,0});
        for (int i = populate_secondary ? 0 : 2; i < passes; ++i) begin
            logic [31:0] control, tint;
            control = tsp;
            tint = 32'hff470000;
            if (tsp[31:24] == 8'h96) begin
                // The two alpha-136 contributions saturate. The final
                // black texture must not replace the accumulated red.
                if (i == 0) control = 32'h2180c440;
                if (i == 1) control = 32'h2580e440;
                if (i == 1) tint = 32'hff640000;
                if (i == 2) tint = 32'hff000000;
            end else if (tsp[31:24] == 8'h24) begin
                // Add red with zero alpha, then read the surviving alpha
                // with ONE/DSTALPHA. The black pass halves the sum.
                tint = i == 0 ? 32'h00470000 : 32'hff000000;
                if (i == 1) control = 32'h38880040;
            end
            packet('{32'h828c000a,32'hc8800000,control,32'h10000020,0,0,0,0});
            packet('{32'he0000000,0,0,32'h3f800000,0,0,tint,0});
            packet('{32'he0000000,32'h41000000,0,32'h3f800000,0,0,tint,0});
            packet('{32'hf0000000,0,32'h41000000,32'h3f800000,0,0,tint,0});
        end
        packet('{default:0});
        render_frame();
        uniform_texel = 0;
        for (int x = 0; x < 4; ++x)
            assert (pixels[1][x] == expected_pixel && pixels[31][31] == 0)
                else $fatal(1,"accumulator TSP %h x=%0d got %h expected %h",tsp,x,pixels[1][x],expected_pixel);
    endtask

    task automatic check_sprite_layers();
        // UV_16 is ignored on untextured quads. An opaque blue sprite,
        // a half-alpha red overlay, then a red texture multiplied by
        // the destination on the left. The right edge keeps the blend.
        list_init = 1;
        texture_invalidate = 1;
        format_test = 0;
        uniform_texel = 1;
        format_texel = 16'hff00;
        @(negedge clk);
        list_init = 0;
        texture_invalidate = 0;
        for (int layer=0; layer<3; layer++) begin
            logic [31:0] width, z;
            width = layer == 2 ? 32'h40800000 : 32'h41000000;
            z = layer == 0 ? 32'h3e800000 : layer == 1 ? 32'h3f000000 : 32'h3f800000;
            if (layer==2)
                packet('{32'ha28c0009,32'h86400000,32'h089180f6,32'h10000020,32'hffffffff,0,0,0});
            else
                packet('{layer==0 ? 32'ha08c0001 : 32'ha28c0001,32'h80400000,32'h9491a4c0,0,
                         layer==0 ? 32'hff0000ff : 32'h80ff0000,0,0,0});
            packet('{32'hf0000000,0,0,z,width,0,z,width});
            packet('{32'h41000000,z,0,32'h41000000,0,0,0,0});
            if (layer==0) packet('{default:0});
        end
        packet('{default:0});
        render_frame();
        uniform_texel = 0;
        assert (pixels[1][1] == 16'h7800 && pixels[1][6] == 16'h780f)
            else $fatal(1,"sprite layers %h %h", pixels[1][1],pixels[1][6]);
    endtask

    task automatic check_vertex_fog();
        // Use the vertex fog register, not table fog. The saturated red
        // texture becomes green, then blends with its original alpha.
        reg_write('h2f, '1);
        reg_write('h30, 0);
        reg_write('h2d, 32'h0000ff00);
        list_init = 1;
        texture_invalidate = 1;
        format_test = 0;
        uniform_texel = 1;
        format_texel = 16'h8f00;
        @(negedge clk);
        list_init = 0;
        texture_invalidate = 0;
        packet('{32'h828c000e,32'h83800000,32'h947024c0,32'h10000020,0,0,0,0});
        for (int i=0; i<3; i++)
            packet('{i == 2 ? 32'hf0000000 : 32'he0000000,
                     i == 1 ? 32'h41000000 : 0, i == 2 ? 32'h41000000 : 0,
                     32'h3f800000,0,0,32'hffffffff,32'hff000000});
        packet('{default:0});
        render_frame();
        uniform_texel = 0;
        assert (pixels[1][1] == 16'h0420) else $fatal(1,"vertex fog %h",pixels[1][1]);
    endtask

    task automatic check_punch_through(input logic [31:0] tsp, input bit indexed = 0);
        // OP at slot 0, TR at slot 2, PT at slot 4. Set the PT pointer
        // after configuration, then initialize the three bins together.
        configure_scene(1);
        scene_ram['hc05] = 'h1040;
        if (indexed) begin
            // A type-one register setting with paired six-word regions.
            // Retain opaque depth in the first pass, punch and blend in the second.
            reg_write('h1f, 0);
            scene_ram['hc00] = 32'h30000000;
            scene_ram['hc06] = 32'hc0000000;
            for (int i = 1; i <= 5; i++)
                scene_ram['hc06+i] = i == 1 ? 32'h80000000 : scene_ram['hc00+i];
            scene_ram['hc03] = 32'h80000000;
            scene_ram['hc05] = 32'h80000000;
            reg_write('h42, 3);
            palette_word = 5;
            palette_data = 32'h8800ff00;
            palette_wstrb = '1;
            @(negedge clk);
            palette_wstrb = 0;
        end
        reg_write('h50, 'h10101);
        list_init = 1;
        texture_invalidate = 1;
        format_test = 1;
        linear_layout = 0;
        uniform_texel = indexed;
        check_texture_row = indexed;
        expected_row = 29'h0400_0120;
        format_texel = indexed ? 16'h5555 : 16'h80f0;
        @(negedge clk);
        list_init = 0;
        texture_invalidate = 0;
        packet('{32'h80800000, 32'hc8800000, 32'h20800000, 0, 0, 0, 0, 0});
        packet('{32'he0000000, 0, 0, 32'h3f000000, 0, 0, 32'hff0000ff, 0});
        packet('{32'he0000000, 32'h41000000, 0, 32'h3f000000, 0, 0, 32'hff0000ff, 0});
        packet('{32'hf0000000, 0, 32'h41000000, 32'h3f000000, 0, 0, 32'hff0000ff, 0});
        packet('{default:0});
        packet('{32'h82800000, 32'hc8800000, 32'h94900000, 0, 0, 0, 0, 0});
        packet('{32'he0000000, 0, 0, 32'h3f800000, 0, 0, 32'hffff0000, 0});
        packet('{32'he0000000, 32'h41000000, 0, 32'h3f800000, 0, 0, 32'hffff0000, 0});
        packet('{32'hf0000000, 0, 32'h41000000, 32'h3f800000, 0, 0, 32'hffff0000, 0});
        packet('{default:0});
        if (indexed)
            packet('{32'h848c000e, 32'hec000000, tsp, 32'h28000020, 0, 0, 0, 0});
        else
            packet('{32'h848c000a, 32'h88800000, tsp, 32'h10000020, 0, 0, 0, 0});
        packet('{32'he0000000, 0, 0, 32'h40000000, 32'h3f100000, 32'h3e800000, '1, 0});
        packet('{32'he0000000, 32'h41000000, 0, 32'h40000000, 32'h3f100000, 32'h3e800000, '1, 0});
        packet('{32'hf0000000, 0, 32'h41000000, 32'h40000000, 32'h3f100000, 32'h3e800000, '1, 0});
        packet('{default:0});
        // The ARGB4444 alpha nibble 8 expands to 136. Assert both sides
        // of the comparison and prove that only an accepted texel sets Z.
        reg_write('h47, 137);
        render_frame();
        assert (primitive_count == 3 && pixels[1][1] == 16'hf800 && pixels[31][31] == 0)
            else $fatal(1, "Punch-through reject writes color or depth: %h", pixels[1][1]);
        reg_write('h47, 136);
        render_frame();
        assert (pixels[1][1] == 16'h07e0 && pixels[31][31] == 0)
            else $fatal(1, "Equal-alpha punch-through fails to occlude later transparency: %h", pixels[1][1]);
        uniform_texel = 0;
        check_texture_row = 0;
        $display("Punch-through alpha equality, rejected depth, and three-pass ordering PASS");
    endtask

    initial begin
        repeat (3) @(negedge clk);
        reset = 0;
        // Abort a partial packet and hold the first word of the next packet
        // across reset. Only the eight beats after release may reach decode.
        @(negedge clk);
        ta_valid = 1;
        ta_data = 32'he0000000;
        repeat (3) begin
            @(posedge clk);
            assert (ta_ready && list_done == 0) else $fatal(1, "TA rejected the partial packet");
            @(negedge clk);
        end
        ta_reset = 1;
        ta_data = 0;
        repeat (2) begin
            @(posedge clk);
            assert (!ta_ready && list_done == 0) else $fatal(1, "TA accepted a beat during reset");
            @(negedge clk);
        end
        ta_reset = 0;
        @(posedge clk);
        assert (ta_ready && list_done == 0) else $fatal(1, "TA did not accept the first beat after reset");
        packet('{default:0}, 1);
        @(negedge clk);
        assert (list_done == 5'b00001) else $fatal(1, "TA decoded stale packet words after reset");
        configure_scene(1);
        packet('{32'h80800000, 32'hc8800000, 32'h20800000, 0, 0, 0, 0, 0});
        packet('{32'he0000000, 0, 0, 32'h3f000000, 0, 0, 32'hff0000ff, 0});
        packet('{32'he0000000, 32'h41000000, 0, 32'h3f000000, 0, 0, 32'hff0000ff, 0});
        packet('{32'hf0000000, 0, 32'h41000000, 32'h3f000000, 0, 0, 32'hff0000ff, 0});
        packet('{default:0});
        packet('{32'h82800028, 32'hc8800000, 32'h949120c0, 32'h10000020,
                 32'h3f800000, 32'h3f800000, 32'h3f800000, 32'h3f800000});
        packet('{32'he0000000, 0, 0, 32'h3f800000, 0, 0, 32'h3f000000, 0});
        packet('{32'he0000000, 32'h41000000, 0, 32'h40000000, 32'h3f800000, 0, 32'h3f000000, 0});
        packet('{32'hf0000000, 0, 32'h41000000, 32'h3f800000, 0, 32'h3f800000, 32'h3f000000, 0});
        packet('{default:0});

        // TA reset and initialization of the next ISP region must preserve
        // the first region until it is rendered.
        @(negedge clk);
        ta_reset = 1;
        @(negedge clk);
        ta_reset = 0;
        list_context = 4'd3;
        configure_context();
        list_init = 1;
        @(negedge clk);
        list_init = 0;
        packet('{32'h80000000, 0, 0, 0, 0, 0, 0, 0});
        packet('{default:0});
        render_frame();
        assert (primitive_count == 2 && written == 1024 && reads > 0 && reads < 32);
        assert (pixels[1][1] == expected(1, 1))
            else $fatal(1, "perspective/filter/blend mismatch: %h expected %h", pixels[1][1], expected(1, 1));
        assert (pixels[0][0] == expected(0, 0))
            else $fatal(1, "wrap/filter/blend mismatch: %h expected %h", pixels[0][0], expected(0, 0));
        assert (pixels[31][31] == 0);
        cold_reads = reads;

        // Collide a write with the first hot lookup for this word. Only
        // that word should miss, and its two now-transparent taps expose blue.
        fork
            begin
                render_frame();
            end
            begin
                do @(negedge clk); while (!(dut.raster.texture_raster.sampler.cache.state == dut.raster.texture_raster.sampler.cache.LOOKUP &&
                    dut.raster.texture_raster.sampler.cache.active_address[22:2] == CHANGED_WORD[22:2]));
                overwrite_word = 1;
                texture_write_word = CHANGED_WORD[24:2];
                texture_write = 1;
                @(negedge clk);
                texture_write = 0;
                @(negedge clk);
                assert (!dut.raster.texture_raster.sampler.cache.response_valid)
                    else $fatal(1, "Cache returned a stale texel on a concurrent write");
            end
        join
        assert (reads == cold_reads + 1 && written == 2048 && pixels[1][1] == 16'h001f);

        // Raw uploads use a whole-cache invalidation.
        texture_invalidate = 1;
        overwrite_word = 0;
        @(negedge clk);
        texture_invalidate = 0;
        render_frame();
        assert (reads == 2*cold_reads + 1 && written == 3072 && pixels[1][1] == expected(1, 1));
        // Packed ARGB triangle: depth at the green vertex is twice that
        // of the red and blue vertices. Sample white to isolate modulation.
        list_context = 0;
        configure_context();
        // The offset mode adds interpolated RGB after modulation and saturates
        // before alpha blending. Non-offset packets ignore their final word.
        for (int shade_case = 0; shade_case < 3; ++shade_case) begin
            bit offset_enabled, common_prefix;
            int prior_prefix;
            offset_enabled = shade_case == 1;
            common_prefix = shade_case == 2;
            list_init = 1;
            texture_invalidate = 1;
            white_texture = 1;
            @(negedge clk);
            list_init = 0;
            texture_invalidate = 0;
            packet('{offset_enabled ? 32'h828c000e : 32'h828c000a, 32'hc8800000, 32'h949000c0, 32'h10000020, 0, 0, 0, 0});
            packet('{32'he0000000, 0, 0, 32'h3f800000, 0, 0, common_prefix ? 32'hff400000 : 32'h00ff0000, 32'hff804000});
            packet('{32'he0000000, 32'h41000000, 0, 32'h40000000, 0, 0, common_prefix ? 32'hff004000 : 32'hff00ff00, 32'hffff00a0});
            packet('{32'hf0000000, 0, 32'h41000000, 32'h3f800000, 0, 0, common_prefix ? 32'hff000040 : 32'h800000ff, 32'hff4000ff});
            packet('{default:0});
            prior_prefix = observed_prefix;
            expected_prefix = common_prefix ? 2'd2 : 2'd1;
            check_prefix = 1;
            render_frame();
            check_prefix = 0;
            assert (primitive_count == 1 && written == 4096 + shade_case*1024);
            assert (observed_prefix > prior_prefix);
            for (int y = 0; y < 7; y++) begin
                for (int x = 0; x < 7-y; x++) begin
                    int w0, w1, w2, total, a, r, g, b, intensity;
                    w0 = 14 - 2*x - 2*y;
                    w1 = (2*x + 1) * 2;
                    w2 = 2*y + 1;
                    total = w0 + w1 + w2;
                    intensity = common_prefix ? 64 : 255;
                    a = common_prefix ? 255 : (255*w1 + 128*w2) / total;
                    r = (intensity*w0/total)*255/256;
                    g = (intensity*w1/total)*255/256;
                    b = (intensity*w2/total)*255/256;
                    if (offset_enabled) begin
                        r += (128*w0 + 255*w1 + 64*w2)/total;
                        g += 64*w0/total;
                        b += (160*w1 + 255*w2)/total;
                    end
                    if (a == 255) a = 256;
                    r = (r > 255 ? 255 : r)*a/256;
                    g = (g > 255 ? 255 : g)*a/256;
                    b = (b > 255 ? 255 : b)*a/256;
                    assert (pixels[y][x] == {5'(r>>3), 6'(g>>2), 5'(b>>3)})
                        else $fatal(1, "packed Gouraud pixel (%d,%d) got %h", x, y, pixels[y][x]);
                end
            end
        end
        // Packed flat UV32/UV16. Only the last vertex supplies base and offset.
        for (int uv16 = 0; uv16 < 2; ++uv16) begin
            list_init = 1;
            texture_invalidate = 1;
            @(negedge clk);
            list_init = 0;
            texture_invalidate = 0;
            packet('{32'h828c000c | uv16, 32'hc8800000, 32'h949000c0, 32'h10000020, 0, 0, 0, 0});
            packet('{32'he0000000, 0, 0, 32'h3f800000, 0, 0, 32'hffff0000, 32'hff00ff00});
            packet('{32'he0000000, 32'h41000000, 0, 32'h40000000, 0, 0, 32'hff00ff00, 32'hff0000ff});
            packet('{32'hf0000000, 0, 32'h41000000, 32'h3f800000, 0, 0, 32'hff0000ff, 32'hff400000});
            packet('{default:0});
            render_frame();
            assert (primitive_count == 1 && written == 7168 + uv16*1024);
            for (int y = 0; y < 7; ++y)
                for (int x = 0; x < 7-y; ++x)
                    assert (pixels[y][x] == 16'h401f)
                        else $fatal(1, "flat UV16=%d pixel (%d,%d) got %h", uv16, x, y, pixels[y][x]);
        end
        for (int layout_index = 0; layout_index < 2; ++layout_index) begin
            check_direct_format(layout_index[0], 0, 16'hacf3, 16'h59d3);
            check_direct_format(layout_index[0], 0, 16'h2cf3, 16'h0000);
            check_direct_format(layout_index[0], 1, 16'h2cf3, 16'h2cf3);
            check_direct_format(layout_index[0], 1, 16'h2cf3, 16'h2cf3, 1, 1);
            check_direct_format(layout_index[0], 0, 16'h7fff, 16'hffff, 1);
            check_direct_format(layout_index[0], 2, 16'hacf3, 16'h8544);
        end
        // FB_W_CTRL mode 3 stores five bits per channel and one alpha bit.
        reg_write('h12, 32'h00ff0003);
        check_direct_format(0, 2, 16'hacf3, 16'h42a4); // Blended alpha below 255.
        check_direct_format(0, 0, 16'hacf3, 16'hacf3); // Equal to the threshold.
        // Snapshot the zero threshold and dither setting before reprogramming.
        reg_write('h12, 11);
        start = 1;
        @(negedge clk);
        start = 0;
        reg_write('h12, 1);
        wait (frame_done);
        @(negedge clk);
        assert (pixels[1][1] == 16'hacf3);
        // Dither adds 7 to (90,57,156) at (3,0), carrying all three channels.
        assert (pixels[0][3] == 16'hb114);
        render_frame();
        assert (pixels[1][1] == 16'h59d3);
        // Unequal U/V fractions expose a swapped lane in either pair.
        // Cover a Morton block edge in each direction and then both at once.
        check_batched_taps(0, 32'h3ef00000, 32'h3e900000, 2, 16'h30e0);
        check_batched_taps(0, 32'h3e600000, 32'h3f080000, 2, 16'h11e0);
        check_batched_taps(0, 32'h3ef00000, 32'h3f080000, 4, 16'h31e0);
        // Natural 8-texel linear pitch places odd and even rows in
        // different halves of the line. Rows 1 and 2 cross a line boundary.
        check_batched_taps(1, 32'h3ef00000, 32'h3e900000, 2, 16'h30e0);
        check_linear_pitch(1, 0);
        check_linear_pitch(0, 0);
        check_linear_pitch(1, 1);
        check_linear_pitch(0, 1);
        check_split_intensity_and_additive();
        check_mirrored_uv_range();
        check_visibility(0);
        check_visibility(1);
        check_overlay_sprite(0);
        check_overlay_sprite(1);
        $display("Opaque resolve shaded only visible pixels in both draw orders");
        check_shading(0, 0, 32'h94800048, 16'h8000);
        check_shading(1, 0, 32'h94900048, 16'h8000);
        check_shading(0, 1, 32'h94800048, 16'h0000);
        check_shading(1, 1, 32'h94800048, 16'h0000);
        check_shading(0, 1, 32'h84000048, 16'h8000, 1);
        check_shading(1, 0, 32'h94800048, 16'h0000, 1);
        check_shading(0, 0, 32'h94880048, 16'hf800);
        check_shading(0, 0, 32'h24080048, 16'hf800);
        check_shading(0, 0, 32'h949000c8, 16'h0000);
        // MODULATE_ALPHA with UseAlpha clear ignores zero vertex alpha.
        // SRCALPHA still uses half texture alpha, while ONE/ONE does not.
        check_shading(0, 0, 32'h948020c8, 16'h8000);
        check_shading(0, 0, 32'h248020c8, 16'h7800, 0, 32'h0080ffff);
        // DECAL ignores vertex RGB. DECAL_ALPHA mixes red and blue
        // with texture alpha 136, producing red 135 and blue 119. With
        // UseAlpha enabled, vertex alpha then scales the whole result.
        check_shading(0, 0, 32'h94800008, 16'h8000, 0, 32'h000000ff);
        check_shading(0, 0, 32'h94880008, 16'hf800, 0, 32'h000000ff);
        check_shading(0, 0, 32'h94800088, 16'h800e, 0, 32'h000000ff);
        check_shading(0, 0, 32'h94802088, 16'h800e, 0, 32'h000000ff);
        // (255*136 + 2*120) >> 8 is 136. Truncating the terms
        // separately would give 135 and drop a bit of RGB565 red.
        check_shading(0, 0, 32'h94800088, 16'h8800, 0, 32'h00020000);
        check_shading(0, 0, 32'h94802088, 16'h8800, 0, 32'h00020000);
        check_shading(0, 0, 32'h94902088, 16'h4007, 0, 32'h800000ff);
        check_shading(0, 0, 32'h94882088, 16'hf800, 0, 32'h000000ff);
        check_translucent_fog();
        check_zero_one(0, 0);
        check_zero_one(1, 0);
        checking_layers = 1;
        check_zero_one(1, 1);
        check_untextured_blend(32'h009020c1, 16'h0000); // ZERO/ZERO
        check_sprite_layers();
        check_vertex_fog();
        checking_layers = 0;
        check_accumulators(32'h249020c0, 16'h43e0);
        check_accumulators(32'h38880040, 16'h63e0);
        check_accumulators(32'h98880040, 16'h63e0);
        check_accumulators(32'h6c9800c0, 16'h67e0);
        check_accumulators(32'h9680e440, 16'ha800);
        // Read the same quad after a tile clear, before any secondary
        // writes. Only the green primary contribution should remain.
        check_accumulators(32'h9680e440, 16'h47e0, 0);
        check_untextured_blend(32'h30580440, 16'h57ff); // ONE/SRCALPHA
        check_untextured_blend(32'h24918440, 16'h67ff); // ONE/ONE
        check_untextured_blend(32'h0c918440, 16'h1be0); // ZERO/INVSRCCOLOR
        check_punch_through(32'h949000c8);
        check_punch_through(32'h94000048);
        check_punch_through(32'h94800008, 1);
        check_punch_through(32'h94800048); // MODULATE with fog disabled (Namco Museum).

        configure_scene(1);
        reg_write('h2f, '1);
        reg_write('h30, 0);
        for (int mode = 0; mode < 8; mode++)
            check_untextured_cull(mode[2], mode[1], mode[0]);

        // DECAL_ALPHA mixes red and cyan to (135,119,119). With TSP bit 21
        // set, clamp to (96,64,32) before the half-alpha blend over black.
        reg_write('h2f, 32'hff604020);
        check_shading(0, 0, 32'h94902088, 16'h41c7, 0, 32'h8000ffff);
        check_shading(0, 0, 32'h94b02088, 16'h3102, 0, 32'h8000ffff);
        // Restoring the full range after STARTRENDER cannot change this frame.
        start = 1;
        @(negedge clk);
        start = 0;
        reg_write('h2f, '1);
        wait (frame_done);
        @(negedge clk);
        assert (!fault && pixels[1][1] == 16'h3102);

        // Limit red from above and green/blue from below before blending.
        reg_write('h2f, 32'hff60ffff);
        reg_write('h30, 32'h0020a0c0);
        check_shading(0, 0, 32'h94902088, 16'h41c7, 0, 32'h8000ffff);
        check_shading(0, 0, 32'h94b02088, 16'h328c, 0, 32'h8000ffff);
        start = 1;
        @(negedge clk);
        start = 0;
        reg_write('h30, 0);
        wait (frame_done);
        @(negedge clk);
        assert (!fault && pixels[1][1] == 16'h328c);

        // Unsupported alpha bounds must leave unclamped polygons alone.
        reg_write('h2f, '1);
        reg_write('h30, 32'h01000000);
        check_shading(0, 0, 32'h94902088, 16'h41c7, 0, 32'h8000ffff);
        assert (!dut.active_clamp_supported);
        reg_write('h30, 0);
        reg_write('h2f, 32'hfeffffff);
        render_frame();
        assert (!dut.active_clamp_supported && pixels[1][1] == 16'h41c7);

        // A single inverted channel faults only on the next clamped render.
        reg_write('h2f, 32'hfffffeff);
        check_shading(0, 0, 32'h94a00048, 16'h8000);
        start = 1;
        @(negedge clk);
        start = 0;
        reg_write('h30, 32'h0000ff00);
        wait (frame_done);
        @(negedge clk);
        assert (!fault && pixels[1][1] == 16'h8000);
        expect_clamp_fault = 1;
        start = 1;
        @(negedge clk);
        start = 0;
        wait (fault || frame_done);
        assert (dut.region_fault) else $fatal(1,"restricted clamp range accepted");
        $display("Holly textured translucent frame and cache invalidation PASS");
        $finish;
    end

    // Keep separate bounds for the layer and fog cases and for tap batching.
    always @(posedge clk) begin
        if (checking_layers) layer_cycles <= layer_cycles + 1;
        if (layer_cycles >= 20000) $fatal(1, "layer checks timed out");
        if (verify_batched_taps) batch_cycles <= batch_cycles + 1;
        if (batch_cycles >= 24000) $fatal(1, "tap batch checks timed out");
        if (cycles - layer_cycles - batch_cycles >= 200000) $fatal(1, "textured frame timed out");
    end
endmodule
