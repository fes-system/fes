module fes_holly_intensity_tb;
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
    logic frame_ready, texture_half_offset = 1, texture_valid, texture_ready = 1;
    logic texture_invalidate = 0, texture_write = 0;
    logic [24:2] texture_write_word = 0;
    logic [2:0] texture_write_span = 0;
    logic [255:0] texture_data = 0;
    logic [28:0] texture_address;
    logic [9:0] frame_x;
    logic [8:0] frame_y;
    logic [15:0] frame_color;
    logic perspective_dividing;
    wire unused = &{1'b0,frame_begin,texture_address,perspective_dividing};
    logic [4:0] unused_trace_bin;
    fes_holly_frame #(.TILES_X(1), .TILES_Y(1)) dut (
        .ta_may_stage(1'b0),
        .discard_parity(2'b00), .single_word_grant(texture_write),
        .region_offer(1'b0), .texture_offer(1'b0), .region_line_tag('0),
        .bin_unretired(1'b0),
        .dual_enable(1'b0), .second_ready(1'b0), .second_valid(), .second_address(),
        .opb_external_write_pages(8'd0), .trace_bin(unused_trace_bin), .scene_read_hit(1'b0), .scene_pack_next(2'd0), .scene_pack_prefetch(2'd0), .scene_pack_data(), .scene_pack_mask(), .*);

    int cycle = 0, pixels = 0, strips = 0, lists = 0;
    bit seen[32][32];
    assign frame_ready = cycle % 7 != 0;

    // Sample the two triangles at pixel centers. Each color channel is
    // piecewise linear because half intensity truncates to an 8-bit color.
    function automatic int sample_channel(input int weight, half_color, full_color);
        if (weight <= 64) return half_color * weight / 64;
        return (half_color * (128-weight) + full_color * (weight-64)) / 64;
    endfunction

    always_ff @(posedge clk) begin
        cycle <= cycle + 1;
        assert (cycle < 50000);
        if (!reset) begin
            assert (!fault && !texture_valid);
            if (parameter_progress) strips <= strips + 1;
            if (|list_done) begin
                assert (list_done == 1);
                lists <= lists + 1;
            end
            if (frame_valid && frame_ready) begin
                int x, y, weight;
                logic [15:0] expected;
                x = int'(frame_x);
                y = int'(frame_y);
                weight = 2*x + 4*y + 3;
                expected = y < 16 ? {5'(sample_channel(weight,127,255) >> 3),
                                      6'(sample_channel(weight,63,127) >> 2),
                                      5'(sample_channel(weight,31,63) >> 3)} : 16'd0;
                assert (x < 32 && y < 32 && !seen[y][x]);
                assert (frame_color == expected)
                    else $fatal(1, "Intensity pixel (%0d,%0d) got %h expected %h",x,y,frame_color,expected);
                seen[y][x] <= 1;
                pixels <= pixels + 1;
            end
        end
    end

    task automatic packet(input logic [31:0] words[8]);
        for (int i=0; i<8; i++) begin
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
        configure_scene(1);
        // City Escape PCW and TSP. Face ARGB = (0.875, 1.5, 0.5, 0.25).
        packet('{32'h808c00a2,32'hc8800000,32'h2009a4f2,0,
                 32'h3f600000,32'h3fc00000,32'h3f000000,32'h3e800000});
        // Base intensity is word 6. The unused fields are intentionally not
        // valid colors. Exercise negative, fractional and saturated inputs.
        packet('{32'he0000000,0,0,32'h3f800000,1,2,32'hbf000000,3});
        packet('{32'he0000000,32'h42000000,0,32'h3f800000,1,2,32'h3f000000,3});
        packet('{32'he0000000,0,32'h41800000,32'h3f800000,1,2,32'h3f000000,3});
        packet('{32'hf0000000,32'h42000000,32'h41800000,32'h3f800000,1,2,32'h3fc00000,3});
        packet('{default:0});
        start = 1;
        @(negedge clk);
        start = 0;
        wait (frame_done);
        @(negedge clk);
        assert (pixels == 1024 && strips == 1 && lists == 1 && primitive_count == 2);
        assert (itp == 76 && scene_ram['h400] == 32'h61200000 && scene_ram[1] == 32'h2009a4f2);
        assert (scene_ram[6] == 32'hdf000000 && scene_ram[10] == 32'hdf7f3f1f &&
                scene_ram[14] == 32'hdf7f3f1f && scene_ram[18] == 32'hdfff7f3f);
        $display("Opaque untextured intensity, Gouraud pixels and preserved PVR state PASS");
        $finish;
    end
endmodule
