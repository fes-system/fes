module fes_holly_sprite_tb;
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
    logic [255:0] texture_data = {16{16'h07e0}};
    logic [28:0] texture_address;
    logic [9:0] frame_x;
    logic [8:0] frame_y;
    logic [15:0] frame_color;
    logic perspective_dividing;
    wire unused = &{1'b0,frame_begin,texture_address,perspective_dividing};
    logic [4:0] unused_trace_bin;
    fes_holly_frame #(.TILES_X(2), .TILES_Y(1)) dut (
        .ta_may_stage(1'b0),
        .discard_parity(2'b00), .single_word_grant(texture_write),
        .region_offer(1'b0), .texture_offer(1'b0), .region_line_tag('0),
        .bin_unretired(1'b0),
        .dual_enable(1'b0), .second_ready(1'b0), .second_valid(), .second_address(),
        .opb_external_write_pages(8'd0), .trace_bin(unused_trace_bin), .scene_read_hit(1'b0), .scene_pack_next(2'd0), .scene_pack_prefetch(2'd0), .scene_pack_data(), .scene_pack_mask(), .*);

    int cycle = 0, pixels = 0, strips = 0, lists = 0, texture_reads = 0;
    bit textured_phase = 0;
    bit seen[32][64];
    assign frame_ready = cycle % 7 != 0;
    always_ff @(posedge clk) begin
        cycle <= cycle + 1;
        assert (cycle < 50000);
        if (!reset) begin
            assert (!fault && (textured_phase || !texture_valid));
            if (texture_valid && texture_ready) texture_reads <= texture_reads + 1;
            if (parameter_progress) strips <= strips + 1;
            if (|list_done) begin
                assert (list_done == (textured_phase ? 5'b00100 : 5'b00001));
                lists <= lists + 1;
            end
            if (frame_valid && frame_ready) begin
                int x, y;
                logic [15:0] expected;
                x = int'(frame_x);
                y = int'(frame_y);
                expected = y >= 4 && y < 20 &&
                    ((x < 28 && 8*(2*x+1-8) >= 3*(2*y+1-8)) || (x >= 36 && x < 60))
                    ? (textured_phase ? 16'h07e0 : 16'hf800) : 16'h0000;
                assert (x < 64 && y < 32 && seen[y][x] == textured_phase);
                assert (frame_color == expected)
                    else $fatal(1, "Sprite pixel (%0d,%0d) got %h expected %h",x,y,frame_color,expected);
                seen[y][x] <= !textured_phase;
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

    task automatic quad();
        packet('{32'hf0000000,32'h40800000,32'h40800000,32'h3f800000,
                 32'h41e00000,32'h40800000,32'h3f800000,32'h41e00000});
        packet('{32'h41a00000,32'h3f800000,32'h40800000,32'h41a00000,0,
                 0,32'h3f800000,32'h3f803f80});
    endtask

    task automatic packed_sprite(input logic [31:0] pcw, input logic [31:0] offset_color);
        packet('{pcw,32'h8b400000,32'h2091a0ed,32'h000cc200,32'hffffffff,offset_color,0,0});
        quad();
    endtask

    task automatic triangle();
        packet('{32'he0000000,0,0,32'h3f800000,0,0,32'hff123456,32'hdeadbeef});
        packet('{32'he0000000,32'h41000000,0,32'h3f800000,0,0,32'hff123456,32'hdeadbeef});
        packet('{32'hf0000000,0,32'h41000000,32'h3f800000,0,0,32'hff123456,32'hdeadbeef});
    endtask

    initial begin
        repeat (3) @(negedge clk);
        reset = 0;
        configure_scene(2);
        // The City Escape mode must consume the whole sprite even when it
        // does not draw. Set green and make the test geometry visible.
        packet('{32'ha0800000,32'h01000000,32'h00800440,0,32'hff00ff00,0,0,0});
        packet('{32'hf0000000,0,0,32'h3f800000,32'h42800000,0,32'h3f800000,32'h42800000});
        repeat (2) @(negedge clk);
        assert (!dut.ta_idle && itp == 0);
        packet('{32'h42000000,32'h3f800000,0,32'h42000000,0,0,0,0});
        // Arbitrary fourth corner. A=(4,4,1), B=(28,4,2), C=(28,20,3),
        // D=(10,20) implies ZD=2.25, not ZA+ZC-ZB.
        packet('{32'ha0800000,32'hc0000000,32'h20800000,0,32'hffff0000,0,0,0});
        packet('{32'hf0000000,32'h40800000,32'h40800000,32'h3f800000,
                 32'h41e00000,32'h40800000,32'h40000000,32'h41e00000});
        packet('{32'h41a00000,32'h40400000,32'h41200000,32'h41a00000,0,0,0,0});
        // A second sprite under the same header takes the constant-Z path.
        packet('{32'hf0000000,32'h42100000,32'h40800000,32'h3f800000,
                 32'h42700000,32'h40800000,32'h3f800000,32'h42700000});
        packet('{32'h41a00000,32'h3f800000,32'h42100000,32'h41a00000,0,0,0,0});
        packet('{default:0});
        start = 1;
        @(negedge clk);
        start = 0;
        wait (frame_done);
        @(negedge clk);
        assert (pixels == 2048 && strips == 2 && lists == 1 && primitive_count == 4);
        assert (itp == 152 && scene_ram[5] == 32'h40100000 && scene_ram[24] == 32'h3f800000);
        $display("TA sprite pair consumption, varying and constant depth, and both quad halves PASS");

        textured_phase = 1;
        configure_scene(2);
        packet('{32'ha2800009,32'hc8800000,32'h849000c0,32'h08000020,32'hffffffff,0,0,0});
        // Same trapezoid as above. The fourth UV is (-0.5, 0.625), not
        // the (-0.75, 0.625) obtained by treating D as a parallelogram corner.
        packet('{32'hf0000000,32'h40800000,32'h40800000,32'h3f800000,
                 32'h41e00000,32'h40800000,32'h40000000,32'h41e00000});
        packet('{32'h41a00000,32'h40400000,32'h41200000,32'h41a00000,0,
                 32'hbf403e00,32'h3e803e00,32'h3e803f20});
        // Reversed winding and constant Z. Both UV planes still run.
        packet('{32'hf0000000,32'h42100000,32'h40800000,32'h3f800000,
                 32'h42100000,32'h41a00000,32'h3f800000,32'h42700000});
        packet('{32'h41a00000,32'h3f800000,32'h42700000,32'h40800000,0,
                 0,32'h00003f80,32'h3f803f80});
        packet('{default:0});
        start = 1;
        @(negedge clk);
        start = 0;
        wait (frame_done);
        @(negedge clk);
        assert (pixels == 4096 && strips == 4 && lists == 2 && primitive_count == 4 && texture_reads > 0);
        assert (itp == 216 && scene_ram[5] == 32'h40100000 && scene_ram[6] == 32'hbf000000 &&
                scene_ram[7] == 32'h3f200000 && scene_ram[8] == 32'hffffffff);
        assert (scene_ram[32] == 32'h3f800000 && scene_ram[33] == 32'h3f800000 && scene_ram[34] == 0);
        $display("TA textured sprites reconstructed signed UV and depth on both windings PASS");

        // Inspect the binned ISP parameters before rasterization. Switch
        // the PCW offset bit without changing the incoming ISP word.
        textured_phase = 0;
        configure_scene(2);
        packed_sprite(32'ha082000d,32'h7f123456);
        packed_sprite(32'ha0820009,32'hdeadbeef); // No offset slot, ignore word 5.
        packed_sprite(32'ha082000d,32'h00000000); // Mr. Driller demo header.
        packet('{default:0});
        wait (lists == 3);
        @(negedge clk);
        // Three header words followed by four vertices of 7, 6 and 7 words.
        assert (strips == 7 && itp == 356);
        assert (scene_ram[0] == 32'h8b400000 && scene_ram[31] == 32'h8a400000 &&
                scene_ram[58] == 32'h8b400000);
        for (int v = 0; v < 4; v++) begin
            assert (scene_ram[8+7*v] == 32'hffffffff && scene_ram[9+7*v] == 32'h7f123456);
            assert (scene_ram[31+8+6*v] == 32'hffffffff);
            assert (scene_ram[58+8+7*v] == 32'hffffffff && scene_ram[58+9+7*v] == 0);
        end
        $display("TA packed sprite offset color, disabled stride and zero offset PASS");
        // Interleave Mr. Driller's untextured offset flag with a
        // textured ALWAYS strip. Only textured data carries UV/offset.
        configure_scene(2);
        packet('{32'ha0820005,32'h89400000,32'h2091a0c0,0,32'h00123456,'1,0,0});
        quad();
        packet('{32'h80820006,32'h89800000,32'h2091a0c0,0,0,0,0,0});
        triangle();
        packet('{32'h8088000a,32'he8000000,32'h2091a0ed,32'h0004d400,0,0,0,0});
        triangle();
        packet('{default:0});
        wait (lists == 4);
        @(negedge clk);
        assert (strips == 10 && itp == 220);
        assert (scene_ram[6] == 32'h00123456 && scene_ram[19+6] == 32'hff123456);
        assert (scene_ram[34] == 32'hea800000 && scene_ram[34+8] == 32'hff123456);

        // ONE/ZERO now preserves the supplied alpha for destination reads.
        // The following translucent sprite must retain its own alpha.
        textured_phase = 1;
        configure_scene(2);
        packet('{32'ha2820005,32'h89400000,32'h2091a0c0,0,32'h00123456,'1,0,0});
        quad();
        packet('{32'ha082000d,32'h8b400000,32'h9491b0ed,32'h00055400,32'h80442211,0,0,0});
        quad();
        // Outtrigger's Settings sprites request SupSample on a single
        // point-filtered VQ level. Keep their sampling and offset words.
        packet('{32'ha200000d,32'h80000000,32'h949014e4,32'h500a8600,32'hff808080,32'hff000000,0,0});
        quad();
        // Spawn uses ONE/ONE with MODULATE_ALPHA and UseAlpha set.
        packet('{32'ha2000009,32'h80000000,32'h249024db,32'h500af450,32'hffffffff,32'hff000000,0,0});
        quad();
        packet('{default:0});
        wait (lists == 5);
        @(negedge clk);
        assert (strips == 14 && itp == 432);
        assert (scene_ram[51] == 32'h949014e4 && scene_ram[52] == 32'h500a8600);
        assert (scene_ram[82] == 32'h249024db && scene_ram[83] == 32'h500af450);
        for (int v = 0; v < 4; v++) begin
            assert (scene_ram[6+4*v] == 32'h00123456);
            assert (scene_ram[19+8+7*v] == 32'h80442211);
            assert (scene_ram[50+9+7*v] == 32'hff000000);
        end
        $display("TA flat replacement, packed strip depth and translucent sprite alpha PASS");
        $finish;
    end
endmodule
