module fes_holly_fog_tb;
    logic clk = 0, reset = 1;
    always #5 clk <= !clk;
    logic [23:0] fog_rgb = 24'hf0_40_10;
    logic [23:0] vertex_fog_rgb = 24'h16_9f_34;
    logic [7:0] vertex_alpha;
    logic [15:0] fog_density = 16'h8000;
    logic [6:0] table_word;
    logic [1:0] table_wstrb = 0;
    logic [15:0] table_data;
    logic valid = 0, busy, out_valid;
    logic [31:0] depth, argb, out_argb;
    logic [1:0] mode;
    logic [3:0] metadata, out_metadata;
    logic [31:0] expected [16];
    int sent = 0, received = 0;
    fes_holly_fog #(.META_WIDTH(4)) dut (.*);

    task automatic table_write(input logic [6:0] index, input logic [15:0] data,
                               input logic [1:0] lanes);
        table_word = index;
        table_data = data;
        table_wstrb = lanes;
        @(negedge clk);
        table_wstrb = 0;
    endtask

    task automatic fragment(input logic [31:0] z, input logic [1:0] selection,
                            input logic [31:0] color, input int coefficient);
        logic [23:0] target;
        target = selection == 1 ? vertex_fog_rgb : fog_rgb;
        vertex_alpha = selection == 1 ? 8'(coefficient) : 8'h9b;
        depth = z;
        mode = selection;
        argb = color;
        metadata = 4'(sent);
        expected[sent] = color;
        if (selection == 0 || selection == 1) begin
            for (int i=0;i<3;i++)
                expected[sent][i*8+:8] = 8'((int'(color[i*8+:8]) * (255-coefficient) +
                                           int'(target[i*8+:8]) * coefficient + 127) / 255);
        end else if (selection == 3)
            expected[sent] = {8'(coefficient),fog_rgb};
        sent++;
        valid = 1;
        @(negedge clk);
        valid = 0;
    endtask

    always @(negedge clk) if (!reset && out_valid) begin
        assert (received < sent && out_metadata == 4'(received) && out_argb == expected[received])
            else $fatal(1, "Fog token %0d tag=%0d got %08x expected %08x", received,
                        out_metadata, out_argb, expected[received]);
        received <= received + 1;
    end

    localparam logic [31:0] COLOR = 32'h60_20_92_e2;
    initial begin
        repeat (2) @(negedge clk);
        reset = 0;
        table_write(0,16'h40_c0,3);
        table_write(0,16'hff_a0,1); // Preserve the first endpoint.
        table_write(16,16'hc0_40,3);
        table_write(127,16'hf0_00,3);
        fragment(32'h0000_0000,0,COLOR,64);  // Clamp to Z=1.
        fragment(32'h0100_0000,0,COLOR,64);
        fragment(32'h0108_0000,0,COLOR,112); // Midpoint on an increasing interval.
        fragment(32'h0200_0000,3,COLOR,192);
        fragment(32'h0210_0000,3,COLOR,128); // Midpoint on a decreasing interval.
        fragment(32'hffff_ffff,0,COLOR,0);   // Largest table index and fraction.
        fragment(32'h0100_0000,1,COLOR,0);
        fragment(32'h0100_0000,1,COLOR,115);
        fragment(32'h0200_0000,1,COLOR,255);
        fragment(32'h0100_0000,2,COLOR,0);
        fragment(32'h0100_0000,0,32'h12_34_56_78,64);
        @(negedge clk); // Bubble after the color RAM pointer wraps.
        fragment(32'h0100_0000,2,32'h80_dc_ba_98,0);
        fragment(32'h0108_0000,0,32'h42_19_e6_20,112);
        wait (!busy);
        @(negedge clk);
        fog_density = 16'hc0_ff; // 1.5 * 2^-1; scale four to three, address 24.
        table_write(24,16'h4e_77,3);
        fragment(32'h0400_0000,0,COLOR,78);
        wait (!busy);
        @(negedge clk);
        fog_density = 16'h80_01; // Scale 128 to the upper clamp.
        fragment(32'h8000_0000,3,COLOR,0);
        wait (!busy);
        @(negedge clk);
        assert (received == sent) else $fatal(1, "Fog pipeline dropped a token");
        $display("PASS Holly fog table, density, blend, and metadata");
        $finish;
    end
    initial begin
        #5000;
        $fatal(1, "Fog pipeline did not drain");
    end
endmodule
