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
    logic [71:0] material;
    logic [2:1][31:0] argb;
    logic [2:0][23:0] offset_rgb;
    logic [2:0][17:0] u,v;
    logic [31:0] ram[1024];
    int cycle;
    localparam int COUNT = 20;
    assign ready = cycle % 4 != 0;
    wire accepted = ready && (clear_tile || draw || write_tile);
    assign rdata = ram[address[11:2]];
    wire unused = &{1'b0,valid,address[22:12],address[1:0],tile_x,tile_y,triangle,texture_depth,
                    material[71:52],material[19:0],argb,offset_rgb,u,v};
    logic [31:0] unused_clear_argb, unused_clear_depth;
    logic unused_visibility, unused_resolve, sorted_translucent, punch_through;
    logic [26:0] unused_tag;
    logic unused_read, unused_wide;
    logic [9:0] unused_address, unused_first;
    logic [4:0] unused_last;
    logic [1:0] unused_fog_mode;
    logic [3:0] unused_mip_d;
    fes_holly_region dut(.mip_d_adjust(unused_mip_d), .fog_mode(unused_fog_mode), .region_base(23'd0), .render_context(4'd0),
                         .wide_coordinates(unused_wide),
                         .clear_argb(unused_clear_argb), .clear_depth(unused_clear_depth), .visibility(unused_visibility), .resolve(unused_resolve), .primitive_tag(unused_tag), .raster_idle(1'b1), .tag_read(unused_read), .tag_address(unused_address), .tag_data(28'd0), .span_first(unused_first), .span_last_x(unused_last), .background_tag(27'd0), .background_depth(32'd0), .*);
    always @(posedge clk) begin
        if (reset) cycle <= 0;
        else begin
            cycle <= cycle + 1;
            assert (cycle < 100000 && !fault && !punch_through);
        end
    end
    task automatic run(input bit type_two, tile_presort, global_presort, sorted);
        int emitted, expected;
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
                expected = sorted ? COUNT-2-(emitted & ~1)+(emitted & 1) : emitted;
                assert (material[51:20] == 32'(expected))
                    else $fatal(1,"triangle %0d got %0d expected %0d",emitted,material[51:20],expected);
                assert (sorted_translucent == sorted);
                emitted++;
            end
            @(negedge clk);
        end
        assert (emitted == COUNT);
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
        run(1,0,1,1);
        run(1,1,0,0);
        run(0,1,0,1);
        run(0,0,1,0);
        $display("Translucent tile sort, equal-depth order, batch continuation and presort PASS");
        $finish;
    end
endmodule
