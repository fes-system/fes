module fes_holly_opaque_tb;
    logic dither = 0;
    logic clk = 0;
    always #2.5ns clk <= !clk;
    logic reset = 1, cmd_valid = 0, pixel_ready = 0;
    logic cmd_ready, pixel_valid;
    logic [1:0] cmd_op;
    logic [4:0] cmd_x, cmd_y;
    logic [23:0] pixel_rgb;
    wire unused_rgb = &{1'b0,pixel_rgb};
    logic [15:0] cmd_color, pixel_color;
    wire [31:0] clear_argb = 0;
    logic [31:0] clear_depth, pixel_depth;
    logic cmd_depth_equal = 0;
    logic signed [2:0][25:0] tri_x, tri_y;
    logic [2:0][31:0] tri_depth;
    logic [47:0] reference_tile [32][32];
    int cycles = 0;

    always @(posedge clk) cycles <= cycles + 1;

    logic [2:1][31:0] tri_argb = '0;
    logic [2:0][31:0] tri_offset = '0;
    logic signed [2:0][17:0] tri_u = '0, tri_v = '0;
    logic [89:0] material = '0;
    logic texture_half_offset = 0, texture_ready = 0;
    logic [255:0] texture_data = '0;
    logic texture_invalidate = 0, texture_write = 0;
    logic [24:2] texture_write_word = '0;
    logic [2:0] texture_write_span = 0;
    logic texture_valid;
    logic [28:0] texture_address;
    logic unused_texture;
    assign unused_texture = &{1'b0, texture_valid, texture_address};
    wire [2:0][23:0] texture_depth = 0;
    logic unused_dividing;
    logic [27:0] unused_tag_data;
    wire unused_shadow_ready, unused_caption_fire, unused_caption_ready, unused_caption_busy;
    wire [4:0] unused_caption_x, unused_caption_y;
    wire unused_p_fire;
    fes_holly_opaque dut (
        .p_prime('0), .p_commit('0), .p_offer('0), .p_cancel('0),
        .p_feed('0), .p_posted('0), .p_cull('0), .p_omit('0),
        .p_equal('0), .p_always('0), .p_tag('0), .p_x('0),
        .p_y('0), .p_local_x('0), .p_local_y('0), .p_fire(unused_p_fire),
        .argb1555(1'b0), .fb_alpha_threshold('0),
        .omitted_rows(2'b00),
        .depth_narrow(!(|{tri_depth[0][31:18],tri_depth[1][31:18],tri_depth[2][31:18]})),
        .depth_nonzero(tri_depth[0]!=0 && tri_depth[1]!=0 && tri_depth[2]!=0),
        .texture_offer(1'b0), .offer_tag('0),
        .dual_enable(1'b0), .second_ready(1'b0), .second_valid(), .second_address(),
        .road_geometry_ok(1'b0), .shadow_enable(1'b0), .modifier_draw(1'b0), .modifier_or(1'b0),
        .shadow_receiver(1'b0), .shadow_command_valid(1'b0), .shadow_command('0), .shadow_scale('0),
        .shadow_command_ready(unused_shadow_ready), .caption_commit(1'b0), .caption_req_ready(1'b0),
        .caption_result_valid(1'b0), .caption_result_u('0), .caption_result_v('0),
        .caption_req_fire(unused_caption_fire), .caption_req_x(unused_caption_x), .caption_req_y(unused_caption_y),
        .caption_draw_busy(unused_caption_busy), .caption_result_ready(unused_caption_ready),
        .tri_uv_half(2'b0), .repeat_decoded(1'b0), .mip_d_adjust(4'd0), .color_clamp(1'b0), .clamp_min_rgb('0), .clamp_max_rgb('1), .fog_mode(2'd2), .fog_rgb(24'd0), .vertex_fog_rgb('0), .fog_density(16'd0), .palette_wstrb('0), .palette_word('0), .palette_data('0), .palette_format('0),
        .fog_table_wstrb(2'd0), .fog_table_word(7'd0), .fog_table_data(16'd0), .draw_bank(1'b0), .drain_bank(1'b0), .drain_read(1'b0), .drain_address(10'd0), .visibility(1'b0), .resolve(1'b0), .regular_bilinear(1'b0), .sorted_translucent(1'b0), .punch_through(1'b0), .wide_coordinates(1'b0), .alpha_ref(8'hff), .primitive_tag(27'd0), .tag_read(1'b0), .tag_address(10'd0), .tag_data(unused_tag_data), .span_first(10'd0), .span_last_x(5'd31), .perspective_dividing(unused_dividing), .*);
    int short_divides, full_divides;
    always_ff @(posedge clk) if (!reset && dut.triangle.state.name() == "DIVIDE_PREFIX") begin
        if (dut.triangle.prefix_fits) short_divides <= short_divides + 1;
        else full_divides <= full_divides + 1;
    end

    typedef struct packed {
        logic signed [15:0] x, y;
        logic [31:0] z;
    } vertex_t;
    typedef logic signed [95:0] wide_t;

    function automatic longint signed edge_at(
        logic signed [15:0] ax, ay, bx, by, longint signed px, py
    );
        return (longint'(bx) - longint'(ax)) * (py - longint'(ay))
             - (longint'(by) - longint'(ay)) * (px - longint'(ax));
    endfunction

    function automatic bit inside_edge(
        logic signed [15:0] ax, ay, bx, by, longint signed px, py
    );
        longint signed value;
        value = edge_at(ax, ay, bx, by, px, py);
        return value > 0 || (value == 0 && (by < ay || (by == ay && bx > ax)));
    endfunction

    function automatic wide_t numerator(vertex_t a, b, c, longint signed x, y);
        return wide_t'(edge_at(b.x, b.y, c.x, c.y, x, y)) * wide_t'({1'b0,a.z}) +
               wide_t'(edge_at(c.x, c.y, a.x, a.y, x, y)) * wide_t'({1'b0,b.z}) +
               wide_t'(edge_at(a.x, a.y, b.x, b.y, x, y)) * wide_t'({1'b0,c.z});
    endfunction

    task automatic command(input logic [1:0] op);
        while (!cmd_ready) @(negedge clk);
        cmd_valid = 1;
        cmd_op = op;
        @(negedge clk);
        cmd_valid = 0;
    endtask

    task automatic submit(vertex_t a, b, c, logic [15:0] color);
        longint signed area;
        vertex_t swap;
        wide_t origin, dx, dy, base_weight, depth;
        logic [31:0] z;
        int accepted_cycle;

        tri_x = {c.x, 10'b0, b.x, 10'b0, a.x, 10'b0};
        tri_y = {c.y, 10'b0, b.y, 10'b0, a.y, 10'b0};
        tri_depth = {c.z, b.z, a.z};
        cmd_color = color;
        command(1);
        accepted_cycle = cycles;
        // Verify setup holds the accepted vertices even when input pins change.
        {tri_x, tri_y, tri_depth, cmd_color} = '1;

        area = edge_at(a.x, a.y, b.x, b.y, longint'(c.x), longint'(c.y));
        if (area < 0) begin
            swap = b;
            b = c;
            c = swap;
            area = -area;
        end
        if (area != 0) begin
            base_weight = numerator(a, b, c, 8, 8);
            origin = (base_weight <<< 12) / wide_t'(area);
            dx = ((numerator(a, b, c, 24, 8) - base_weight) <<< 12) / wide_t'(area);
            dy = ((numerator(a, b, c, 8, 24) - base_weight) <<< 12) / wide_t'(area);
            for (int y = 0; y < 32; ++y)
                for (int x = 0; x < 32; ++x) begin
                    if (inside_edge(a.x, a.y, b.x, b.y, 16*x + 64'd8, 16*y + 64'd8) &&
                        inside_edge(b.x, b.y, c.x, c.y, 16*x + 64'd8, 16*y + 64'd8) &&
                        inside_edge(c.x, c.y, a.x, a.y, 16*x + 64'd8, 16*y + 64'd8)) begin
                        depth = (origin + x * dx + y * dy) >>> 12;
                        z = depth < 0 ? 0 : depth > 96'hffffffff ? 32'hffffffff : 32'(depth);
                        if (z > reference_tile[y][x][47:16] ||
                            (cmd_depth_equal && z == reference_tile[y][x][47:16]))
                            reference_tile[y][x] = {z, color};
                    end
                end
        end

        while (!cmd_ready) @(negedge clk);
        $display("Triangle %h accepted-to-ready cycles %0d", color, cycles - accepted_cycle + 1);
    endtask

    task automatic verify_tile;
        for (int y = 0; y < 32; ++y)
            for (int x = 0; x < 32; ++x) begin
                cmd_x = 5'(x);
                cmd_y = 5'(y);
                command(2);
                assert (pixel_valid && {pixel_depth, pixel_color} == reference_tile[y][x])
                    else $fatal(1, "Pixel (%0d,%0d): expected %h, got %h%h",
                                x, y, reference_tile[y][x], pixel_depth, pixel_color);
                if (x == 0) begin
                    repeat (3) @(negedge clk);
                    assert (pixel_valid && !cmd_ready &&
                            {pixel_depth, pixel_color} == reference_tile[y][x])
                        else $fatal(1, "Readback changed while stalled");
                end
                pixel_ready = 1;
                @(negedge clk);
                pixel_ready = 0;
            end
    endtask

    initial begin
        #1ms;
        $fatal(1, "Opaque test timed out");
    end

    initial begin
        repeat (2) @(negedge clk);
        reset = 0;
        cmd_color = 16'h1234;
        clear_depth = 0;
        command(0);
        foreach (reference_tile[y, x])
            reference_tile[y][x] = {32'b0, 16'h1234};

        // Two adjacent flat-depth triangles share an edge through pixel centers.
        submit('{0, 0, 500}, '{512, 0, 500}, '{0, 512, 500}, 16'hf800);
        submit('{512, 0, 500}, '{512, 512, 500}, '{0, 512, 500}, 16'h07e0);
        verify_tile();
        cmd_depth_equal = 1;
        submit('{0, 0, 500}, '{512, 0, 500}, '{0, 512, 500}, 16'h07ff);
        cmd_depth_equal = 0;
        verify_tile();

        // Reverse winding, varying reciprocal depth, and clipping at tile edges.
        submit('{-144, 67, 701}, '{203, 664, 1400}, '{621, -39, 84}, 16'h001f);
        submit('{77, 68, 15}, '{113, 622, 2300}, '{378, 256, 3333}, 16'h7bef);
        submit('{0, 0, 32'hffffffff}, '{14, 14, 32'hffffffff}, '{28, 28, 32'hffffffff}, 16'hffff);
        submit('{-32768, -32768, 1}, '{-32768, 32767, 32'hfffffffe},
               '{32767, -32768, 32'hffffffff}, 16'h0fff);
        submit('{-32768, -16000, 1134}, '{32767, 79, 400},
               '{-32768, 32767, 23}, 16'habcd);
        verify_tile();
        assert (short_divides > 0 && full_divides > 0);
        $display("Opaque triangle raster and tile readback passed");
        $finish;
    end
endmodule
