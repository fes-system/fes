module fes_holly_sort_tb;
    logic clk;
    logic reset = 1, start = 0, six_words, feed_presort;
    initial begin
        clk = 0;
        forever #5 clk = !clk;
    end
    logic valid, ready, clear_tile, draw, write_tile, done, fault;
    logic [22:0] address;
    logic [31:0] rdata;
    logic [5:0] tile_x, tile_y;
    logic [268:0] triangle;
    logic [2:0][23:0] texture_depth;
    logic [89:0] material;
    logic [2:1][31:0] argb;
    logic [2:0][31:0] offset_argb;
    logic [2:0][17:0] u,v;
    logic [31:0] ram[1024];
    int cycle;
    localparam int COUNT = 20;
    assign ready = cycle % 4 != 0;
    wire accepted = ready && (clear_tile || draw || write_tile);
    assign rdata = ram[address[11:2]];
    wire unused = &{1'b0,valid,address[22:12],address[1:0],tile_x,tile_y,triangle,texture_depth,
                    material[89:52],material[19:0],argb,offset_argb,u,v};
    logic [31:0] unused_clear_argb, unused_clear_depth;
    logic unused_visibility, resolve, sorted_translucent, punch_through;
    logic [26:0] primitive_tag;
    logic tag_read, unused_wide;
    logic [9:0] tag_address, span_first;
    logic [4:0] span_last_x;
    logic [1:0] unused_fog_mode;
    logic [3:0] unused_mip_d;
    logic unused_repeat_decoded;
    logic [3:0][27:0] tag_data;
    localparam logic [26:0] TAG_A = (128 << 6) | 8;
    localparam logic [26:0] TAG_B = (144 << 6) | 8;
    localparam logic [26:0] TAG_COLLISION = (656 << 6) | 8;
    int owner_pattern;

    function automatic logic [27:0] owner(input int pixel);
        case (owner_pattern)
            0: return 0;
            1: return {1'b1, TAG_A};
            2: return {1'b1, pixel[0] ? TAG_A : TAG_B};
            3: return pixel % 13 == 0 || pixel >= 1021 ? 28'd0 :
                      {1'b1, pixel % 5 < 3 ? TAG_A : TAG_B};
            default: return {1'b1, pixel[0] ? TAG_A : TAG_COLLISION};
        endcase
    endfunction
    always_ff @(posedge clk) if (tag_read)
        for (int lane = 0; lane < 4; lane++) tag_data[lane] <= owner(int'(tag_address)+lane);
    logic [1:0] unused_uv_half;
    wire unused_regular_bilinear;
    wire unused_shadow_lookup_en, unused_modifier_draw, unused_modifier_or, unused_shadow_receiver;
    wire [4:0] unused_shadow_lookup_index;
    wire unused_shadow_command_valid;
    wire [1:0] unused_shadow_command;
    wire unused_depth_narrow, unused_depth_nonzero;
    wire unused_caption_begin_valid, unused_caption_anchor_second, unused_caption_point_vq;
    wire unused_caption_vq_clamp_u, unused_caption_word_valid, unused_caption_constant, unused_caption_hazard;
    wire [31:0] unused_caption_word_data;
    wire [2:0] unused_caption_size_u, unused_caption_size_v;
    wire unused_color_clamp;
    wire [1:0] unused_omitted_rows;
    wire unused_p_prime;
    wire unused_p_window;
    wire unused_p_six;
    wire unused_p_held;
    wire [5:0] unused_p_x;
    wire [5:0] unused_p_y;
    wire unused_line_step;
    wire [22:4] demand_line;
    always @(posedge clk) if (!reset && valid) assert (demand_line == address[22:4]);
    wire unused_lead;
    wire signed [33:0] unused_p_screen;
    wire [2:0][25:0] tile_adjusted_x, tile_adjusted_y;
    wire tile_adjusted_bad;
    // Compare the registered local vertices to a full-width translation.
    logic [2:0] clamped;
    for (genvar n=0;n<3;n++) begin : translated
        wire signed [27:0] lx=28'($signed(triangle[26*n+:26])) -
            (unused_wide ? $signed({11'b0,tile_x,11'b0}) : $signed({3'b0,tile_x,19'b0}));
        wire signed [27:0] ly=28'($signed(triangle[78+26*n+:26])) -
            (unused_wide ? $signed({11'b0,tile_y,11'b0}) : $signed({3'b0,tile_y,19'b0}));
        assign clamped[n]=(lx < -28'sd33554432) || (ly < -28'sd33554432);
        always_ff @(posedge clk) if (!reset && draw) begin
            assert(tile_adjusted_x[n]==(lx < -28'sd33554432 ? 26'h2000000 : lx[25:0]));
            assert(tile_adjusted_y[n]==(ly < -28'sd33554432 ? 26'h2000000 : ly[25:0]));
        end
    end
    always_ff @(posedge clk) if (!reset && draw) assert(tile_adjusted_bad==(|clamped));
    fes_holly_region #(.TAG_LANES(4)) dut(
        .demand_line, .lead_index('0), .p_commit('0), .p_coord('0), .p_resume('0),
        .p_block_live('0), .p_shadow('0), .p_object('0), .p_block('0),
        .p_idx('0), .p_skip('0), .p_mask('0), .p_rdata('0),
        .p_record('0), .p_slot('0), .p_prime(unused_p_prime), .p_window(unused_p_window),
        .p_six(unused_p_six), .p_held(unused_p_held), .p_x(unused_p_x), .p_y(unused_p_y),
        .tile_adjusted_x, .tile_adjusted_y, .tile_adjusted_bad,
        .line_step(unused_line_step), .lead(unused_lead), .p_screen(unused_p_screen),
        .discard_parity(2'b00), .omitted_rows(unused_omitted_rows),
        .shadow_roster_valid(1'b1), .shadow_scope_count('0), .shadow_lookup_valid(1'b0),
        .shadow_lookup_start('0), .shadow_lookup_end('0), .shadow_lookup_exclude(1'b0),
        .shadow_command_ready(1'b1), .shadow_lookup_en(unused_shadow_lookup_en), .shadow_lookup_index(unused_shadow_lookup_index),
        .modifier_draw(unused_modifier_draw), .modifier_or(unused_modifier_or), .shadow_receiver(unused_shadow_receiver), .shadow_command_valid(unused_shadow_command_valid), .shadow_command(unused_shadow_command),
        .depth_narrow(unused_depth_narrow), .depth_nonzero(unused_depth_nonzero),
        .caption_enable(1'b0), .caption_allow_vq(1'b0), .caption_begin_ready(1'b1),
        .caption_begin_valid(unused_caption_begin_valid), .caption_anchor_second(unused_caption_anchor_second), .caption_point_vq(unused_caption_point_vq), .caption_vq_clamp_u(unused_caption_vq_clamp_u),
        .caption_word_valid(unused_caption_word_valid), .caption_constant(unused_caption_constant), .caption_hazard(unused_caption_hazard), .caption_word_data(unused_caption_word_data),
        .caption_size_u(unused_caption_size_u), .caption_size_v(unused_caption_size_v),
        .stride_32(5'd0),
        .full_color_range(1'b1), .clamp_supported(1'b1), .color_clamp(unused_color_clamp), .regular_bilinear(unused_regular_bilinear),
        .uv_half(unused_uv_half),
        .batch_line_available(1'b0), .batch_snoop(1'b0), .batch_snoop_line(18'd0),
        .repeat_decoded(unused_repeat_decoded), .mip_d_adjust(unused_mip_d), .fog_mode(unused_fog_mode), .region_base(23'd0), .render_context(4'd0),
                         .wide_coordinates(unused_wide),
                         .clear_argb(unused_clear_argb), .clear_depth(unused_clear_depth), .visibility(unused_visibility), .resolve, .primitive_tag, .raster_idle(1'b1), .tag_read, .tag_address, .tag_data, .span_first, .span_last_x, .background_tag(27'd0), .background_depth(32'd0), .*);
    always @(posedge clk) begin
        if (reset) cycle <= 0;
        else begin
            cycle <= cycle + 1;
            assert (cycle < 100000 && !fault && !punch_through);
        end
    end
    task automatic run(input bit type_two, tile_presort, global_presort, sorted);
        int emitted, expected, first;
        first = !sorted && ram[128][31:29] == 0 ? 1 : 0;
        six_words = type_two;
        feed_presort = global_presort;
        ram[0] = {1'b1,1'b0,tile_presort,29'd0};
        start = 1;
        @(negedge clk);
        start = 0;
        emitted = 0;
        while (!done) begin
            if (draw && accepted) begin
                // Triangle pairs have equal depth and retain submission order.
                expected = sorted ? COUNT-2-(emitted & ~1)+(emitted & 1) : emitted + first;
                assert (material[51:20] == 32'(expected))
                    else $fatal(1,"triangle %0d got %0d expected %0d",emitted,material[51:20],expected);
                assert (sorted_translucent == sorted);
                emitted++;
            end
            @(negedge clk);
        end
        assert (emitted == COUNT-first);
        @(negedge clk);
    endtask
    task automatic check_opaque_spans(input int pattern);
        bit [1023:0] seen;
        int span_count, tag_changes;
        logic [26:0] previous_tag;
        seen = '0;
        span_count = 0;
        tag_changes = 0;
        previous_tag = '0;
        owner_pattern = pattern;
        start = 1;
        @(negedge clk);
        start = 0;
        while (!done) begin
            if (resolve && accepted) begin
                assert (span_last_x >= span_first[4:0]);
                for (int x = int'(span_first[4:0]); x <= int'(span_last_x); ++x) begin
                    int pixel;
                    pixel = (int'(span_first) & ~31) | x;
                    assert (!seen[pixel] && owner(pixel) == {1'b1, primitive_tag})
                        else $fatal(1, "Wrong or repeated opaque winner at pixel %0d, pattern %0d", pixel, pattern);
                    seen[pixel] = 1;
                end
                if (span_count > 0 && primitive_tag != previous_tag) tag_changes++;
                previous_tag = primitive_tag;
                span_count++;
            end
            @(negedge clk);
        end
        for (int p = 0; p < 1024; ++p) assert (seen[p] == (owner(p) != 0));
        if (pattern == 2) assert (span_count == 1024 && tag_changes == 1);
        @(negedge clk);
    endtask

    initial begin
        for (int i=1;i<=5;i++) ram[i] = 32'h80000000;
        ram[3] = 32'h100;
        for (int i=0;i<COUNT;i++) begin
            int base;
            base = 128 + i*16;
            ram[64+i] = 32'h40200000 | base;
            ram[base] = 32'hc8800000;
            for (int vtx=0;vtx<3;vtx++) begin
                // Use a different minimum-Z vertex in each triangle.
                ram[base+5+4*vtx] = 32'h3f800000 + (vtx == i%3 ? COUNT-i/2 : COUNT+1);
                ram[base+6+4*vtx] = 32'(i);
            end
        end
        ram[64+COUNT] = 32'hf0000000;
        @(negedge clk); reset = 0;
        // The same NEVER strip is sorted in one tile and skipped in another.
        ram[128] = 32'h08800000;
        run(1,0,1,1);
        run(1,1,0,0);
        // A regular type-one header must never read the following word
        // as a punch-through pointer, even with its PreSort bit set.
        ram[5] = 32'h100;
        run(0,1,0,1);
        run(0,0,1,0);
        ram[128] = 32'hc8800000;
        ram[5] = 32'h80000000;
        $display("Translucent tile sort, equal-depth order, batch continuation and presort PASS");
        // Exercise empty tiles, row boundaries, 1,024 one-pixel runs, holes,
        // and two different owners that hash to the same bucket.
        six_words = 1;
        feed_presort = 1;
        ram[0] = 32'h80000000;
        ram[1] = 32'h100;
        ram[3] = 32'h80000000;
        ram[64] = 32'h40200000 | 128;
        ram[65] = 32'h40200000 | 144;
        ram[66] = 32'hf0000000;
        ram[656] = 32'hc8800000;
        for (int pattern = 0; pattern < 5; ++pattern) check_opaque_spans(pattern);
        owner_pattern = 2;
        start = 1;
        @(negedge clk); start = 0;
        wait (tag_read && tag_address == 10'd456);
        @(negedge clk); reset = 1;
        @(negedge clk); reset = 0;
        check_opaque_spans(3);
        $display("Grouped opaque tile spans PASS");
        $finish;
    end
endmodule
