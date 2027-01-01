module fes_holly_tile_tb;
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
    logic [31:0] cmd_depth, pixel_depth;
    logic cmd_depth_equal = 0;
    logic signed [31:0] cmd_dx, cmd_dy;
    logic [47:0] expected [0:1023];

    logic cmd_blend = 0;
    logic [3:0] cmd_blend_mode = 0;
    logic cmd_depth_always = 0;
    logic [31:0] cmd_argb = '0;
    logic [27:0] unused_tag_data;
    wire unused_prefetch_grant, unused_prefetch_return;
    wire unused_shadow_ready, unused_draw_ready;
    wire context_ready;
    always @(posedge clk) if (!reset && cmd_op == 1 && !cmd_blend)
        assert (context_ready == cmd_ready);
    wire unused_p_cleared;
    wire unused_z_ready;
    wire [10:0] unused_z_floor;
    fes_holly_tile dut (
        .argb1555(1'b0), .fb_alpha_threshold('0),
        .tag_rows(2'd0), .z_floor(unused_z_floor),
        .p_prime('0), .p_commit('0), .p_fragment('0), .p_clear_depth('0),
        .early_test('0), .p_cleared(unused_p_cleared), .z_ready(unused_z_ready),
        .context_fast(1'b0), .context_address({cmd_y,cmd_x}), .context_ready,
        .draw_fast(1'b0), .draw_blend(1'b0), .draw_address('0), .draw_ready(unused_draw_ready),
        .modifier_fragment(1'b0), .modifier_or(1'b0), .shadow_seed(1'b0), .shadow_receiver(1'b0),
        .shadow_command_valid(1'b0), .shadow_command('0), .shadow_scale('0),
        .shadow_command_ready(unused_shadow_ready),
        .prefetch_depth(1'b0), .carried_depth(1'b0), .prefetch_address(10'd0),
        .prefetch_grant(unused_prefetch_grant), .prefetch_return(unused_prefetch_return),
        .cmd_visibility_pair(1'b0), .cmd_depth_pair(32'd0), .cmd_fog_mode(2'd2), .fog_rgb(24'd0), .vertex_fog_rgb('0), .cmd_fog_alpha('0), .fog_density(16'd0), .fog_table_wstrb(2'd0), .fog_table_word(7'd0), .fog_table_data(16'd0), .draw_bank(1'b0), .drain_bank(1'b0), .drain_read(1'b0), .drain_address(10'd0), .visibility(1'b0), .cmd_keep_depth(1'b0), .primitive_tag(27'd0), .tag_read(1'b0), .tag_address(10'd0), .tag_data(unused_tag_data), .*);

    task automatic command(
        input logic [1:0] op,
        input logic [4:0] x, y,
        input logic [15:0] color,
        input logic [31:0] depth,
        input logic signed [31:0] dx, dy
    );
        do @(negedge clk); while (!cmd_ready);
        cmd_valid = 1;
        cmd_op = op;
        cmd_x = x;
        cmd_y = y;
        cmd_color = color;
        cmd_depth = depth;
        cmd_dx = dx;
        cmd_dy = dy;
        @(negedge clk);
        cmd_valid = 0;
        {cmd_op, cmd_x, cmd_y, cmd_color, cmd_depth, cmd_dx, cmd_dy} = '1;
    endtask

    task automatic clear_tile(input logic [15:0] color, input logic [31:0] depth);
        command(0, 31, 31, color, depth, 0, 0);
        foreach (expected[i])
            expected[i] = {depth, color};
        repeat (1024) begin
            assert (!cmd_ready && !pixel_valid) else $fatal(1, "premature clear completion");
            @(negedge clk);
        end
        assert (cmd_ready) else $fatal(1, "clear did not retire");
    endtask

    task automatic fragment(
        input logic [4:0] x, y,
        input logic [15:0] color,
        input logic [31:0] base_depth,
        input logic signed [31:0] dx, dy
    );
        longint signed depth;
        depth = longint'({1'b0, base_depth}) + longint'(x) * longint'(dx) + longint'(y) * longint'(dy);
        if (depth < 0)
            depth = 0;
        else if (depth > 64'hffff_ffff)
            depth = 64'hffff_ffff;
        if (32'(depth) > expected[{y, x}][47:16])
            expected[{y, x}] = {32'(depth), color};
        command(1, x, y, color, base_depth, dx, dy);
    endtask

    task automatic read_pixel(input logic [4:0] x, y, input int stalls);
        command(2, x, y, 0, 0, 0, 0);
        for (int elapsed = 0; elapsed <= stalls; ++elapsed) begin
            assert (pixel_valid && !cmd_ready && {pixel_depth, pixel_color} == expected[{y, x}])
                else $fatal(1, "pixel (%0d,%0d): expected %h, saw %h%h",
                            x, y, expected[{y, x}], pixel_depth, pixel_color);
            if (elapsed < stalls)
                @(negedge clk);
        end
        pixel_ready = 1;
        @(negedge clk);
        pixel_ready = 0;
        assert (!pixel_valid && cmd_ready) else $fatal(1, "read did not retire");
    endtask

    initial begin
        #100us;
        $fatal(1, "tile test timed out");
    end

    initial begin
        logic [4:0] x, y;
        repeat (2) @(negedge clk);
        reset = 0;
        clear_tile(16'h001f, 16);
        read_pixel(0, 0, 3);
        read_pixel(31, 31, 0);
        fragment(2, 3, 16'hf800, 100, 7, -2);
        fragment(2, 3, 16'h07e0, 108, 0, 0); // Equal depth keeps the first fragment.
        fragment(2, 3, 16'h001f, 107, 0, 0);
        read_pixel(2, 3, 2);
        fragment(31, 31, 16'hffff, 32'hffff_fffe, 32'sh7fff_ffff, 32'sh7fff_ffff);
        fragment(30, 31, 16'hffff, 8, -32'sd2147483647, -32'sd2147483647);
        read_pixel(31, 31, 0);
        read_pixel(30, 31, 0);
        repeat (400) begin
            x = 5'($urandom_range(5, 0));
            y = 5'($urandom_range(5, 0));
            fragment(x, y, 16'($urandom), 32'($urandom_range(4095, 0)),
                     32'($urandom_range(1023, 0)) - 32'd512,
                     32'($urandom_range(1023, 0)) - 32'd512);
            read_pixel(x, y, int'($urandom_range(3, 0)));
        end
        clear_tile(16'h1234, 32);
        read_pixel(2, 3, 1);
        read_pixel(31, 31, 0);
        $display("Holly tile clear, depth and color readback passed");
        $finish;
    end
endmodule
