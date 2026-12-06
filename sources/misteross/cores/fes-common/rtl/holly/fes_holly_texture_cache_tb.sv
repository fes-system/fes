// Exercise entries which share a RAM-resident validity mask.
module fes_holly_texture_cache_tb;
    logic clk;
    logic reset = 1, invalidate_all = 0, write_valid = 0;
    logic [24:2] write_word = 0;
    logic [2:0] write_span = 0;
    logic request_valid = 0, request_ready, response_valid, read_valid, read_ready = 0;
    logic [22:1] request_address = 0;
    logic [15:0] response_data;
    logic request_quad = 0;
    logic [3:1][3:0] request_adjacent = '0;
    logic [3:1][15:0] response_adjacent;
    logic [28:0] read_address;
    logic [255:0] read_data = 0;
    initial begin
        clk = 0;
        forever #5ns clk = !clk;
    end
    fes_holly_texture_cache dut (.*);

    task automatic fetch(input logic [22:2] word_addr, input logic [15:0] color,
                         input bit expect_miss, input bit snoop_on_fill = 0);
        while (!request_ready) @(negedge clk);
        request_valid = 1;
        request_address = {word_addr, 1'b0};
        @(negedge clk);
        request_valid = 0;
        while (!response_valid && !read_valid) @(negedge clk);
        assert (read_valid == expect_miss);
        if (read_valid) begin
            assert (read_address == {6'h08, word_addr[22:5], 5'b0});
            for (int i=0; i<16; ++i) read_data[16*i+:16] = color + 16'(i);
            read_ready = 1;
            write_valid = snoop_on_fill;
            write_word = 0;
            @(negedge clk);
            read_ready = 0;
            write_valid = 0;
            while (!response_valid) @(negedge clk);
        end
        assert (response_data == color + {12'b0, word_addr[4:2], 1'b0});
        @(negedge clk);
    endtask

    task automatic gather(input bit expect_miss);
        while (!request_ready) @(negedge clk);
        request_valid = 1;
        request_quad = 1;
        request_address = 22'd5;
        request_adjacent = {4'd15, 4'd7, 4'd2};
        @(negedge clk);
        request_valid = 0;
        request_quad = 0;
        request_adjacent = '0;
        while (!response_valid && !read_valid) @(negedge clk);
        assert (read_valid == expect_miss);
        if (read_valid) begin
            assert (read_address == 29'h04000000);
            for (int i=0; i<16; ++i) read_data[16*i+:16] = 16'h1234 + 16'(i);
            read_ready = 1;
            @(negedge clk);
            read_ready = 0;
            while (!response_valid) @(negedge clk);
        end
        assert (response_data == 16'h1239);
        assert (response_adjacent == {16'h1243, 16'h123b, 16'h1236});
        @(negedge clk);
    endtask

    initial begin
        #10000ns;
        $fatal(1, "Cache response timeout");
    end
    initial begin
        repeat (2) @(negedge clk);
        reset = 0;
        // Line addresses 0, 0x108 and 0x210 fold to indices 0, 0x100 and 0x200.
        gather(1);
        gather(0);
        fetch('h840, 'h5678, 1);
        fetch(8, 'h1111, 1);
        fetch(7, 'h1234, 0);
        fetch('h840, 'h5678, 0);
        // A concurrent write to word zero discards the old mask as 0x210 fills.
        fetch('h1080, 'h3333, 1, 1);
        fetch('h1080, 'h3333, 0);
        fetch(8, 'h1111, 0);
        fetch('h840, 'haaaa, 1);
        fetch(0, 'hbbbb, 1);
        // Write a sibling in line 0x108 through the interleaved aperture,
        // then through each bank of the linear aperture. All must evict it.
        for (int aperture=0; aperture<3; ++aperture) begin
            case (aperture)
                0: write_word = 'h847;
                1: write_word = 23'(25'h100108c >> 2);
                2: write_word = 23'(25'h140108c >> 2);
            endcase
            write_valid = 1;
            @(negedge clk);
            write_valid = 0;
            fetch('h840, 'haaaa, 1);
            fetch('h847, 'haaaa, 0);
            fetch(8, 'h1111, 0);
        end
        invalidate_all = 1;
        @(negedge clk);
        invalidate_all = 0;
        fetch('h840, 'hcccc, 1);
        fetch(0, 'hdddd, 1);
        fetch('h1080, 'heeee, 1);
        fetch(8, 'hffff, 1);
        // A row starting at halfword 15 and ending at halfword 46
        // crosses five lines in the 32-bit aperture. Keep both neighbors.
        fetch(8, 'hffff, 0);
        for (int line = 2; line < 7; ++line)
            fetch(21'(8*line), 16'hb000 + 16'(line), 1);
        write_word = 23'(25'h100001e >> 2);
        write_span = 4;
        write_valid = 1;
        @(negedge clk);
        write_valid = 0;
        write_span = 0;
        fetch(0, 'hdddd, 0);
        fetch('h30, 'hb006, 0);
        for (int line = 1; line < 6; ++line)
            fetch(21'(8*line), 16'hc000 + 16'(line), 1);

        // A row completion in CHECK_HIT must not return the old texel.
        request_address = 22'd80;
        request_valid = 1;
        @(negedge clk);
        request_valid = 0;
        @(negedge clk);
        write_word = 23'(25'h100001e >> 2);
        write_span = 4;
        write_valid = 1;
        @(negedge clk);
        write_valid = 0;
        write_span = 0;
        assert (read_valid && !response_valid && read_address == 29'h040000a0);
        read_data[15:0] = 16'h1fa1;
        read_ready = 1;
        @(negedge clk);
        read_ready = 0;
        wait (response_valid);
        assert (response_data == 16'h1fa1);
        @(negedge clk);

        // A request issued with a committed write reads the old mask, but
        // the next lookup must see the pending clear. Post another write
        // in that cycle to make sure neither snoop loses its group.
        request_address = 22'd80;
        request_valid = 1;
        write_word = 40;
        write_valid = 1;
        @(negedge clk);
        request_valid = 0;
        write_word = 48;
        @(negedge clk);
        write_valid = 0;
        wait (read_valid);
        @(negedge clk);
        assert (!response_valid && read_address == 29'h040000a0);
        read_data[15:0] = 16'h2fa2;
        read_ready = 1;
        @(negedge clk);
        read_ready = 0;
        wait (response_valid);
        assert (response_data == 16'h2fa2);
        @(negedge clk);
        fetch('h30, 'hbeef, 1);

        // A sibling write after issue but before the returning beat forces
        // a retry. Check the high halfword in the final VRAM line as well.
        request_address = '1;
        request_valid = 1;
        @(negedge clk);
        request_valid = 0;
        wait (read_valid);
        @(negedge clk);
        assert (read_address == 29'h047fffe0);
        write_word = 23'(25'h17ffff0 >> 2);
        write_valid = 1;
        @(negedge clk);
        write_valid = 0;
        read_ready = 1;
        read_data = '0;
        @(negedge clk);
        assert (read_valid && !response_valid);
        read_data[255:240] = 16'hf00d;
        @(negedge clk);
        read_ready = 0;
        wait (response_valid);
        assert (response_data == 16'hf00d);
        $display("Texture cache group refill, concurrent snoop and global flush PASS");
        $finish;
    end
endmodule
