// Exercise the guest's SOFTRESET = 6, 0 recovery while VRAM clients are stalled.
module fes_holly_isp_reset_tb;
    bit clk, reset, soft_write, reg_valid, ta_valid, ta_last;
    initial forever #5 clk = !clk;
    logic [2:0] soft_data, soft_reset;
    logic [6:0] reg_word;
    logic [31:0] reg_data, scene_data;
    logic scene_valid, scene_ready, scene_write, ta_ready;
    logic [22:0] scene_address;
    logic [4:0] trace_bin, list_done;
    logic [23:0] itp;
    logic tex_valid, tex_ready, invalidate, pixel_valid, pixel_ready;
    bit half_sampling = 1, reentered_under_stall;
    logic [28:0] tex_address, row_address;
    logic row_valid, row_ready, frame_begin, frame_end, frame_done, fault;
    logic [9:0] x;
    logic [8:0] y;
    logic [15:0] color;
    logic [4:0] last_lane;
    logic [2:0] beat_count;
    logic [127:0] row_beat;
    logic [511:0] pixels;
    wire accept_row = row_ready && beat_count == 5;
    always_ff @(posedge clk) begin
        if (reset || !row_valid || accept_row) beat_count <= 0;
        else if (beat_count < 5) begin
            beat_count <= beat_count + 1'b1;
            if (beat_count != 0)
                pixels[128*(int'(beat_count)-1)+:128] <= row_beat;
        end
    end
    logic [31:0] mem[4096];
    bit wide_scene;
    logic [255:0] scene_line;
    for (genvar w=0; w<4; w++) begin : scene_words
        assign scene_line[64*w+:64] = {2{mem[{scene_address[13:4], 2'(w)}]}};
    end

    // Only these interfaces take part in the fixture.
    /* verilator lint_off PINCONNECTEMPTY */
    fes_dreamcast_pvr_display display (
        .clk, .reset, .reference_tick(1'b1), .reg_valid(soft_write), .reg_address(27'(32'h005f8008 >> 2)),
        .reg_wstrb(4'hf), .reg_wdata({29'b0, soft_data}), .soft_reset,
        .reg_selected(), .reg_rvalid(), .reg_rdata(), .pixel_tick(), .hblank(), .vblank(), .hsync(), .vsync(),
        .field_number(), .raster_x(), .raster_y(), .irq_vblank_in(), .irq_vblank_out(), .irq_hblank(),
        .fb_read_write(), .fb_read_control(), .fb_read_size(), .video_control(), .scaler_control(),
        .fb_read_address(), .border_color(), .video_start_x(), .video_start_y()
    );
    logic [23:0] rgb;
    wire [1:0] discard_parity;
    fes_holly_frame frame (
        .ta_may_stage(1'b0),
        .discard_parity,
        .region_offer(1'b0), .texture_offer(1'b0), .region_line_tag('0),
        .bin_unretired(1'b0),
        .dual_enable(1'b0), .second_ready(1'b0), .second_valid(), .second_address(),
        .clk, .reset, .ta_reset(soft_reset[0]), .isp_reset(soft_reset[1]), .row_pending(row_valid), .single_word_grant(1'b0),
        .reg_valid, .reg_word, .reg_data, .list_init(reg_valid && reg_word == 'h51),
        .start(reg_valid && reg_word == 'h05), .render_context(4'd0),
        .ta_valid, .ta_last, .ta_data(32'd0), .ta_ready, .list_done, .itp, .trace_bin,
        .palette_wstrb('0), .palette_word('0), .palette_data('0),
        .fog_table_wstrb('0), .fog_table_data('0), .fog_table_word('0), .opb_external_write_pages('0),
        .scene_valid, .scene_ready, .scene_read_hit(1'b0), .scene_pack_next(2'd0), .scene_pack_prefetch(2'd0), .scene_pack_data(), .scene_pack_mask(), .scene_address, .scene_write, .scene_wdata(scene_data),
        .region_line_available(wide_scene), .region_snoop(1'b0), .region_snoop_line('0),
        .scene_rdata(mem[scene_address[13:2]]), .fault, .frame_begin, .frame_done(frame_end),
        .frame_valid(pixel_valid), .frame_ready(pixel_ready), .frame_x(x), .frame_y(y), .frame_color(color), .frame_rgb(rgb),
        .texture_half_offset(half_sampling), .texture_invalidate(invalidate), .texture_write(1'b0),
        .texture_write_span('0), .texture_write_word('0), .texture_valid(tex_valid), .texture_address(tex_address),
        .texture_ready(tex_ready), .texture_data(wide_scene ? scene_line : tex_address[10] ? {16{16'hf800}} : {16{16'h001f}}),
        .next_opb(), .primitive_count(), .perspective_dividing(), .parameter_progress()
    );
    fes_holly_framebuffer fb (
        .discard_parity,
        .scaler_control(19'h400),
        .clk, .reset, .isp_reset(soft_reset[1]), .reg_valid, .reg_word, .reg_data(reg_data[25:0]),
        .frame_begin, .frame_end, .frame_done, .pixel_valid, .pixel_ready,
        .pixel_x(x), .pixel_y(y), .pixel_color(color), .pixel_rgb(rgb), .write_trim(), .write_valid(row_valid), .write_ready(accept_row),
        .write_address(row_address), .write_last_lane(last_lane),
        .write_read(row_valid && beat_count < 4), .write_read_beat(beat_count[1:0]), .write_beat(row_beat)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    always @(posedge clk) begin
        if (reset) reentered_under_stall <= 0;
        else if (!tex_ready && frame.raster.submit_triangle && frame.raster.resident_repeat)
            reentered_under_stall <= 1;
        if (frame.raster.resident_repeat)
            assert (frame.tile_cmd_valid && frame.tile_cmd == 1 && frame.resolve && !frame.seal_tile);
    end

    int cycles, begins, ends, completions, rows, bin_inits, bin_writes, list_ends, old_reads;
    int image_rows, old_tex_reads, new_tex_reads;
    bit save_image, compare_image;
    logic [511:0] image[32];

    always @(posedge clk) begin
        cycles <= cycles + 1;
        if (cycles > 65000) $fatal(1, "ISP reset test timed out");
        if (reset) begin
            begins <= 0;
            ends <= 0;
            completions <= 0;
            rows <= 0;
            bin_inits <= 0;
            bin_writes <= 0;
            list_ends <= 0;
            old_reads <= 0;
            image_rows <= 0;
            old_tex_reads <= 0;
            new_tex_reads <= 0;
        end else begin
            if (frame_begin) begins <= begins + 1;
            if (frame_end) ends <= ends + 1;
            if (frame_done) completions <= completions + 1;
            if (trace_bin[3]) bin_inits <= bin_inits + 1;
            if (list_done[0]) list_ends <= list_ends + 1;
            if (scene_valid && scene_ready) begin
                if (scene_write) begin
                    mem[scene_address[13:2]] <= scene_data;
                    bin_writes <= bin_writes + 1;
                end else if (scene_address == 'h400) old_reads <= old_reads + 1;
            end
            if (compare_image && tex_valid && tex_ready) begin
                if (tex_address == 'h04000200) old_tex_reads <= old_tex_reads + 1;
                if (tex_address == 'h04000400) new_tex_reads <= new_tex_reads + 1;
            end
            if (row_valid && accept_row) begin
                rows <= rows + 1;
                if (save_image) image[rows[4:0]] <= pixels;
                if (compare_image) begin
                    assert (pixels == image[image_rows[4:0]] && last_lane == 31);
                    image_rows <= image_rows + 1;
                end
            end
        end
    end
    wire unused = &{1'b0,trace_bin[4],trace_bin[2:0],list_done[4:1]};

    task automatic step; @(negedge clk); endtask

    task automatic write_reset(input logic [2:0] value);
        soft_data = value;
        soft_write = 1;
        step();
        soft_write = 0;
        step();
        assert (soft_reset == value) else $fatal(1, "SOFTRESET read %h expected %h", soft_reset, value);
    endtask

    task automatic reg_write(input logic [6:0] address, input logic [31:0] value);
        reg_word = address;
        reg_data = value;
        reg_valid = 1;
        step();
        reg_valid = 0;
    endtask

    task automatic kick(input logic [22:0] region);
        reg_write('h0b, 32'(region));
        reg_write('h05, 1);
    endtask

    task automatic init_fixture;
        reset = 1;
        wide_scene = 0;
        scene_ready = 1;
        tex_ready = 1;
        row_ready = 1;
        save_image = 0;
        compare_image = 0;
        invalidate = 0;
        repeat (2) step();
        reset = 0;
        write_reset(0);
        reg_write('h1f, 32'h00200000); // six-word region
        reg_write('h13, 8);            // one 32-pixel row
        reg_write('h18, 'h12000);
        mem[0] = 32'hc0000000;
        mem[1] = 'h400;
        mem[256] = 32'he0000400;      // an opaque list linking to itself
        mem[512] = 32'h80000000;
        for (int i=1; i<=5; i++) mem[512+i] = 32'h80000000;
    endtask

    task automatic check_scene_abort;
        kick(0);
        wait (old_reads == 4);
        step();
        kick(0); // stale START queued before the reset
        wait (scene_valid && scene_address == 'h400);
        scene_ready = 0;
        step();
        write_reset(6);
        write_reset(0);
        kick('h800);
        repeat (5) step();
        assert (begins == 1 && scene_valid && scene_address == 'h400);
        scene_ready = 1;
        wait (completions == 1);
        assert (begins == 2 && ends == 1 && rows == 32 && !fault);
        step();
    endtask

    task automatic check_cached_scene_abort;
        // Cache the self-link, then abort while it is being consumed locally.
        // Reuse its physical line in the next scene with a different end marker.
        wide_scene = 1;
        // Exercise the warm hit, then restart immediately during the scrub.
        wait (!frame.region_line.clearing);
        step();
        for (int i=2; i<=5; i++) mem[i] = 32'h80000000;
        kick(0);
        wait (frame.local_region && frame.region_address == 'h400);
        step();
        write_reset(6);
        mem[256] = 32'hf0000000;
        write_reset(0);
        kick(0);
        wait (completions == 1);
        step();
        assert (begins == 2 && old_reads == 2 && rows == 32 && !fault);

        // Stall a fresh external read at the same address across the abort.
        // The reply must drain once. The restarted scene must fetch it again.
        init_fixture();
        wide_scene = 1;
        for (int i=2; i<=5; i++) mem[i] = 32'h80000000;
        kick(0);
        wait (scene_valid && scene_address == 'h400);
        scene_ready = 0;
        step();
        write_reset(6);
        write_reset(0);
        kick(0);
        repeat (5) step();
        assert (begins == 1 && scene_valid && scene_address == 'h400);
        scene_ready = 1;
        step();
        mem[256] = 32'hf0000000;
        wait (completions == 1);
        step();
        assert (begins == 2 && old_reads == 2 && rows == 32 && !fault);
    endtask

    task automatic configure_texture;
        // One presorted translucent textured triangle. Its red reference and
        // the interrupted blue render read distinct physical cache lines.
        mem[576] = 32'ha0000000;
        for (int i=1; i<=5; i++) mem[576+i] = 32'h80000000;
        mem[579] = 'hb00;
        mem[704] = 32'h40600300;
        mem[705] = 32'hf0000000;
        mem[768] = 32'hc2000000;
        // SRCALPHA/INVSRCALPHA keeps the opaque texel visible in the
        // translucent pass. ZERO/ZERO would clear the reference to black.
        mem[769] = 32'h94800000;
        mem[770] = 32'h08000080;
        for (int i=0; i<3; i++) begin
            mem[771+i*6] = i==1 ? 32'h42000000 : 0;
            mem[772+i*6] = i==2 ? 32'h42000000 : 0;
            mem[773+i*6] = 32'h3f800000;
            mem[774+i*6] = 0;
            mem[775+i*6] = 0;
            mem[776+i*6] = 32'hffffffff;
        end
    endtask

    task automatic check_texture_abort(input bit repeated_opaque);
        configure_texture();
        if (repeated_opaque) begin
            // Leave several short spans in the FIFO with the first texture fetch held.
            mem[577] = 'hb00;
            mem[579] = 32'h80000000;
            mem[777] = 32'h41000000;
        end
        save_image = 1;
        kick('h900);
        wait (completions == 1);
        step();
        assert (rows == 32 && image[0] != 0);
        save_image = 0;
        mem[770] = 32'h08000040;
        tex_ready = 0;
        kick('h900);
        wait (tex_valid);
        if (repeated_opaque) begin
            wait (reentered_under_stall);
            // A new sampling offset cannot affect the previous in-flight texels.
            half_sampling = 0;
            repeat (48) begin
                step();
                assert (tex_valid && !frame.raster.resident_repeat && !frame_end);
            end
        end
        step();
        write_reset(6);
        write_reset(0);
        half_sampling = 1;
        mem[770] = 32'h08000080;
        kick('h900);
        repeat (5) step();
        assert (tex_valid && tex_address == 'h04000200 && begins == 2);
        // Invalidating an ordinary fill on its acknowledgement would demand
        // another miss. The aborted sampler must consume just this one reply.
        compare_image = 1;
        invalidate = 1;
        tex_ready = 1;
        step();
        invalidate = 0;
        wait (completions == 2);
        assert (begins == 3 && ends == 2 && rows == 64 && old_tex_reads == 1 &&
                new_tex_reads == 1 && image_rows == 32 && !fault);
        step();
    endtask

    task automatic finish_aborted_miss;
        write_reset(0);
        kick('h800);
        repeat (5) step();
        tex_ready = 1;
        wait (completions == 1);
        assert (begins == 2 && ends == 1 && rows == 32 && !fault);
        step();
    endtask

    task automatic check_miss_edges;
        int kicked, latency;
        // Measure the first externally visible miss from a cold cache. Every
        // phase uses the same native scene, port latency and reset state.
        init_fixture();
        configure_texture();
        tex_ready = 0;
        kick('h900);
        kicked = cycles;
        while (!tex_valid) step();
        latency = cycles - kicked;
        assert (latency > 3);

        for (int phase=-1; phase<=1; phase++) begin
            init_fixture();
            configure_texture();
            tex_ready = 0;
            kick('h900);
            repeat (latency + phase - 2) step(); // MMIO write commits two edges later
            write_reset(6);
            assert (tex_valid == (phase > 0)) else
                $fatal(1, "reset at miss publication %0d, external VALID=%b", phase, tex_valid);
            // If the miss was ever published it must remain stable across
            // both reset edges while the external port withholds READY.
            repeat (4) begin
                step();
                assert (tex_valid == (phase > 0));
                if (tex_valid) assert (tex_address == 'h04000400);
            end
            finish_aborted_miss();
        end

        for (int phase=-1; phase<=1; phase++) begin
            init_fixture();
            configure_texture();
            tex_ready = 0;
            kick('h900);
            while (!tex_valid) step();
            // Edge 2 commits SOFTRESET. Move an invalidated acknowledgement
            // across it at edges 1, 2 and 3. A normal invalidated fill retries.
            for (int edge_num=1; edge_num<=3; edge_num++) begin
                soft_write = edge_num == 1;
                soft_data = 6;
                tex_ready = edge_num == 2-phase;
                invalidate = tex_ready;
                if (tex_ready) assert (tex_valid && tex_address == 'h04000400);
                step();
            end
            tex_ready = 0;
            invalidate = 0;
            // If the invalidated read was acknowledged one clock before
            // the reset, its retry was already visible and stalled at the
            // reset edge. Hold that second transaction until its own ACK.
            repeat (4) begin
                step();
                assert (tex_valid == (phase > 0)) else $fatal(1, "pending retry after ack phase %0d", phase);
                if (tex_valid) assert (tex_address == 'h04000400);
            end
            finish_aborted_miss();
        end
    endtask

    // Charge 'N Blast alternates these two pages. A second STARTRENDER
    // queues work. Only an ISP reset may discard the rest of the first tile.
    task automatic check_page_change(input logic [2:0] reset_value);
        int first_rows, expected_completions;
        first_rows = reset_value == 0 ? 32 : 1;
        expected_completions = reset_value == 0 ? 2 : 1;
        reg_write('h18, 'h200000);
        row_ready = 0;
        kick('h800);
        wait (row_valid && pixel_valid && pixel_ready && y == 1 && x == 5);
        step();
        if (reset_value != 0) begin
            write_reset(reset_value);
            write_reset(0);
        end
        reg_write('h18, 'h600000);
        kick('h800);
        reg_write('h18, 'h700000); // Neither submitted target may change.
        repeat (5) step();
        assert (row_valid && row_address == 'h05200000 && begins == 1 && completions == 0);
        row_ready = 1;
        while (completions < expected_completions) begin
            if (row_valid) begin
                if (rows < first_rows) begin
                    assert (row_address == 29'h05200000 + 29'(64 * rows));
                end else begin
                    assert (row_address == 29'h05600000 + 29'(64 * (rows - first_rows)));
                end
            end
            // Count the drained row even when its aborted frame has no IRQ.
            if (frame_done) begin
                if (reset_value == 0 && completions == 0) begin
                    assert (rows == first_rows);
                end else begin
                    assert (rows == first_rows + 32);
                end
            end
            step();
        end
        repeat (8) step();
        assert (begins == 2 && ends == expected_completions && completions == ends);
        assert (rows == first_rows + 32 && !fault);
    endtask

    task automatic packet_word(input bit last);
        ta_valid = 1;
        ta_last = last;
        while (!ta_ready) step();
        step();
        ta_valid = 0;
    endtask

    task automatic check_ta_continues;
        kick(0);
        wait (old_reads == 2);
        step();
        reg_write('h49, 'h101800);
        reg_write('h4a, 'h400000);
        reg_write('h4b, 'h1ffffc);
        reg_write('h4c, 'h7ffffc);
        reg_write('h4f, 0);
        reg_write('h50, 1);
        reg_write('h59, 'h102000);
        reg_write('h51, 'h80000000);
        wait (scene_valid && scene_write);
        scene_ready = 0;
        step();
        write_reset(6);
        assert (scene_valid && scene_write && scene_address == 'h101800);
        scene_ready = 1;
        // Accept part of the TA's EOL packet while only the ISP is held reset.
        packet_word(0);
        write_reset(0);
        for (int i=1; i<8; i++) packet_word(i==7);
        wait (list_ends == 1);
        assert (bin_inits == 1 && bin_writes == 1 && itp == 'h400000);
        step();
        kick('h800);
        wait (completions == 1);
        assert (begins == 2 && ends == 1 && rows == 32 && !fault);
        step();
    endtask

    task automatic check_failed_render;
        mem[256] = 32'h80003e8c; // modifier entry reached through an opaque list
        kick(0);
        wait (fault);
        step();
        kick(0);
        write_reset(6);
        step();
        assert (!fault && begins == 1);
        write_reset(0);
        kick('h800);
        wait (completions == 1);
        assert (begins == 2 && ends == 1 && rows == 32 && !fault);
        step();
    endtask

    task automatic check_completion_edge;
        kick('h800);
        wait (rows == 31);
        step();
        row_ready = 0;
        wait (row_valid && ends == 1);
        step();
        // The final write is acknowledged on the MMIO decode edge. Completion
        // would be published on the next edge, when SOFTRESET takes effect.
        row_ready = 1;
        write_reset(6);
        assert (!frame_done && completions == 0);
        step();
        write_reset(0);
        kick('h800);
        wait (completions == 1);
        assert (begins == 2 && ends == 2 && rows == 64 && !fault);
        step();
    endtask

    initial begin
        init_fixture(); check_scene_abort();
        init_fixture(); check_cached_scene_abort();
        init_fixture(); check_texture_abort(0);
        init_fixture(); check_texture_abort(1);
        init_fixture(); check_page_change(0);
        init_fixture(); check_page_change(2);
        init_fixture(); check_page_change(6);
        init_fixture(); check_ta_continues();
        init_fixture(); check_failed_render();
        init_fixture(); check_completion_edge();
        check_miss_edges();
        $display("ISP abort drains scene, texture and framebuffer requests, preserves TA and restarts rendering");
        $finish;
    end
endmodule
