module fes_holly_guard_band_tb;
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
    wire unused = &{1'b0, frame_begin, texture_address, perspective_dividing, itp, list_done, parameter_progress};
    logic [4:0] unused_trace_bin;
    fes_holly_frame #(.TILES_X(2), .TILES_Y(1)) dut (
        .ta_may_stage(1'b0),
        .discard_parity(2'b00), .single_word_grant(texture_write),
        .region_offer(1'b0), .texture_offer(1'b0), .region_line_tag('0),
        .bin_unretired(1'b0),
        .dual_enable(1'b0), .second_ready(1'b0), .second_valid(), .second_address(),
        .opb_external_write_pages(8'd0), .trace_bin(unused_trace_bin), .scene_read_hit(1'b0), .scene_pack_next(2'd0), .scene_pack_prefetch(2'd0), .scene_pack_data(), .scene_pack_mask(), .*);

    int cycle, pixels;
    bit seen[32][64];
    assign frame_ready = cycle % 7 != 0;
    always_ff @(posedge clk) begin
        cycle <= cycle + 1;
        assert (cycle < 25000 && !fault && !texture_valid);
        if (frame_valid && frame_ready) begin
            int x, y;
            logic [15:0] expected;
            x = int'(frame_x);
            y = int'(frame_y);
            // The projected red triangle starts at y=x+16.25. Its depth
            // falls below the flat blue quad at x-y+16.25=48.5.
            expected = y > x+24 ? 16'h07e0 :
                       y <= x+16 && x-y <= 32 ? 16'hf800 : 16'h001f;
            assert (x < 64 && y < 32 && !seen[y][x]);
            assert (frame_color == expected)
                else $fatal(1, "Guard-band pixel (%0d,%0d) got %h expected %h", x, y, frame_color, expected);
            seen[y][x] <= 1;
            pixels <= pixels + 1;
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
        configure_scene(2);
        packet('{32'h808c0000,32'hc8800000,32'h20800000,0,0,0,0,0});
        // A=(-60000,-59983.75,0.5), B=(60000,60016.25,0.5),
        // C=(60000,-60000,0.25). Clamping X/Y to the normal guard band
        // moves the A-B edge onto y=x and gives the wrong depth slope.
        packet('{32'he0000000,32'hc76a6000,32'hc76a4fc0,32'h3f000000,0,0,32'hffff0000,0});
        packet('{32'he0000000,32'h476a6000,32'h476a7040,32'h3f000000,0,0,32'hffff0000,0});
        packet('{32'hf0000000,32'h476a6000,32'hc76a6000,32'h3e800000,0,0,32'hffff0000,0});
        packet('{32'he0000000,0,0,32'h3efff2c2,0,0,32'hff0000ff,0});
        packet('{32'he0000000,32'h42800000,0,32'h3efff2c2,0,0,32'hff0000ff,0});
        packet('{32'he0000000,0,32'h42000000,32'h3efff2c2,0,0,32'hff0000ff,0});
        packet('{32'hf0000000,32'h42800000,32'h42000000,32'h3efff2c2,0,0,32'hff0000ff,0});
        // The Power Stone floor has vertices beyond 131072. The green
        // triangle covers y > x+24.25. Independent saturation loses the
        // offset even though the edge crosses the visible tile.
        packet('{32'he0000000,32'hc8927c00,32'hc89278f8,32'h3f400000,0,0,32'hff00ff00,0});
        packet('{32'he0000000,32'h48927c00,32'h48927f08,32'h3f400000,0,0,32'hff00ff00,0});
        packet('{32'hf0000000,32'hc8927c00,32'h48927c00,32'h3f400000,0,0,32'hff00ff00,0});
        packet('{default:0});
        start = 1;
        @(negedge clk);
        start = 0;
        wait (frame_done);
        @(negedge clk);
        assert (pixels == 2048 && primitive_count == 4);
        $display("Wide projected triangle coverage and depth across two tiles PASS");
        $finish;
    end
endmodule
