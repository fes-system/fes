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
    logic second_valid, probe_enable = 0, probe_grant, probe_hit;
    logic [28:0] second_address;
    logic [3:0][3:0] stream_offsets = 16'h7654;
    logic [3:0][7:0] stream_chroma;
    logic texture_offer = 0;
    logic [17:0] offer_tag = 0;
    fes_holly_texture_cache dut (
        .dual_enable(1'b1), .second_ready(1'b1), .*);

    task automatic fetch(input logic [22:2] word_addr, input logic [15:0] color,
                         input bit expect_miss, input bit snoop_on_fill = 0);
        while (!request_ready) @(negedge clk);
        request_valid = 1;
        request_address = {word_addr, 1'b0};
        @(negedge clk);
        request_valid = 0;
        while (!response_valid && !read_valid) @(negedge clk);
        $display("FETCH t=%t word=%h color=%h miss=%b expected=%b", $time,word_addr,color,read_valid,expect_miss);
        assert (read_valid == expect_miss) else $fatal(1, "Expected miss %b at word %h", expect_miss, word_addr);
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
            // REFILL must use the taps captured with the accepted beat.
            read_data = '1;
            while (!response_valid) @(negedge clk);
        end
        assert (response_data == 16'h1239);
        assert (response_adjacent == {16'h1243, 16'h123b, 16'h1236});
        @(negedge clk);
    endtask

    // Change all four offsets on the edge that accepts a second hit.
    // The first response still belongs to the previous request.
    task automatic consecutive_gathers();
        while (!request_ready) @(negedge clk);
        request_valid = 1;
        request_quad = 1;
        request_address = 22'd15;
        request_adjacent = {4'd0, 4'd4, 4'd6};
        @(negedge clk);
        assert (request_ready && response_valid && !read_valid && response_data == 16'h1243);
        assert (response_adjacent == {16'h1234, 16'h1238, 16'h123a});
        request_address = 22'd3;
        request_adjacent = {4'd8, 4'd12, 4'd11};
        @(negedge clk);
        request_valid = 0;
        request_quad = 0;
        request_adjacent = '0;
        assert (request_ready && response_valid && !read_valid && response_data == 16'h1237);
        assert (response_adjacent == {16'h123c, 16'h1240, 16'h123f});
        @(negedge clk);
    endtask

    task automatic hit_then_miss();
        request_valid = 1;
        request_address = 22'd5;
        @(negedge clk);
        assert (request_ready && response_valid && response_data == 16'h1239);
        request_address = 22'h1201;
        @(negedge clk);
        assert (!response_valid && !request_ready);
        request_valid = 0;
        @(negedge clk);
        assert (read_valid && !response_valid && read_address == 29'h04002400);
        read_ready = 1;
        read_data[31:16] = 16'h89ab;
        @(negedge clk);
        read_ready = 0;
        read_data = '0;
        @(negedge clk);
        assert (response_valid && response_data == 16'h89ab);
        @(negedge clk);
    endtask

    task automatic retry_zero(input logic [15:0] replacement);
        assert (read_valid && !response_valid && read_address == 29'h04000000);
        read_ready = 1;
        read_data[15:0] = replacement;
        @(negedge clk);
        read_ready = 0;
        read_data = '0;
        @(negedge clk);
        assert (response_valid && response_data == replacement);
        @(negedge clk);
    endtask

    initial begin
        #10000ns;
        $fatal(1, "Cache response timeout");
    end
    initial begin
        repeat (2) @(negedge clk);
        reset = 0;
        // Reads remain available during the validity sweep. A refill that
        // completes during that sweep cannot make a later lookup hit.
        gather(1);
        assert(dut.clearing);
        repeat (64) @(negedge clk);
        assert(!dut.clearing);
        gather(1);
        gather(0);
        consecutive_gathers();
        hit_then_miss();
        fetch(8, 'h5678, 1);
        fetch('h100, 'h1111, 1);
        fetch(7, 'h1234, 0);
        fetch(8, 'h5678, 0);
        // The invalidate on lane zero preserves lines one and two.
        fetch(16, 'h3333, 1, 1);
        fetch(16, 'h3333, 0);
        fetch('h100, 'h1111, 0);
        fetch(8, 'h5678, 0);
        fetch(0, 'hbbbb, 1);
        // Write a sibling in line one through the interleaved aperture,
        // then through each bank of the linear aperture. All must evict it.
        for (int aperture=0; aperture<3; ++aperture) begin
            case (aperture)
                0: write_word = 15;
                1: write_word = 23'(25'h100001c >> 2);
                2: write_word = 23'(25'h140001c >> 2);
            endcase
            write_valid = 1;
            @(negedge clk);
            write_valid = 0;
            fetch(8, 'haaaa, 1);
            fetch(15, 'haaaa, 0);
            fetch('h100, 'h1111, 0);
        end
        invalidate_all = 1;
        @(negedge clk);
        invalidate_all = 0;
        repeat (64) @(negedge clk);
        fetch(8, 'hcccc, 1);
        fetch(0, 'hdddd, 1);
        fetch('h100, 'heeee, 1);
        fetch(8, 'hcccc, 0);
        // A row starting at halfword 15 and ending at halfword 46
        // crosses five lines in the 32-bit aperture. Keep the other group.
        for (int line = 2; line < 7; ++line)
            fetch(21'(8*line), 16'hb000 + 16'(line), 1);
        write_word = 23'(25'h100001e >> 2);
        write_span = 4;
        write_valid = 1;
        @(negedge clk);
        write_valid = 0;
        write_span = 0;
        fetch('h100, 'heeee, 0);
        fetch(0, 'hdddd, 0);
        fetch('h30, 'hb006, 0);
        for (int line = 1; line < 6; ++line)
            fetch(21'(8*line), 16'hc000 + 16'(line), 1);

        // A row completion during hit evaluation must not return the old texel.
        request_address = 22'd80;
        request_valid = 1;
        @(negedge clk);
        request_valid = 0;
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
        write_word = 'h100;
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
        fetch('h100, 'hbeef, 1);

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
        @(negedge clk);

        // The hash changes at the 32-line boundary. A five-line write
        // must clear all touched groups and neither outside group.
        invalidate_all = 1;
        @(negedge clk);
        invalidate_all = 0;
        repeat (64) @(negedge clk);
        fetch(21'(8*15), 16'hd00f, 1);
        fetch(21'(8*48), 16'hd030, 1);
        for (int line = 29; line <= 35; ++line)
            fetch(21'(8*line), 16'hd000 + 16'(line), 1);
        write_word = 23'(8*30);
        write_span = 4;
        write_valid = 1;
        @(negedge clk);
        write_valid = 0;
        write_span = 0;
        fetch(21'(8*15), 16'hd00f, 0);
        fetch(21'(8*48), 16'hd030, 0);
        fetch(21'(8*29), 16'hd01d, 0);
        fetch(21'(8*35), 16'hd023, 0);
        for (int line = 30; line <= 34; ++line)
            fetch(21'(8*line), 16'he000 + 16'(line), 1);

        // A word write during LOOKUP forces the active line to retry.
        // The refill replaces that line without losing the other hits.
        fetch('h840, 'h8888, 1);
        fetch('h10c0, 'h9999, 1);
        fetch(8, 'h7777, 1);
        fetch(0, 'h4444, 1);
        request_address = 0;
        request_valid = 1;
        @(negedge clk);
        request_valid = 0;
        write_word = 0;
        write_valid = 1;
        @(negedge clk);
        write_valid = 0;
        @(negedge clk);
        retry_zero(16'h5555);
        fetch(8, 'h7777, 0);
        fetch(0, 'h5555, 0);

        // Clear both lines. A new invalidation during refill of lane
        // zero must leave the neighboring lane invalid.
        write_span = 1;
        write_word = 0;
        write_valid = 1;
        @(negedge clk);
        write_valid = 0;
        write_span = 0;
        request_address = 0;
        request_valid = 1;
        @(negedge clk);
        request_valid = 0;
        while (!read_valid && !response_valid) @(negedge clk);
        assert (read_valid && !response_valid);
        read_ready = 1;
        read_data[15:0] = 16'h6666;
        @(negedge clk);
        read_ready = 0;
        write_word = 0;
        write_valid = 1;
        @(negedge clk);
        write_valid = 0;
        retry_zero(16'h6789);
        fetch(8, 'hbbbb, 1);
        fetch(0, 'h6789, 0);

        // A span from the last physical line wraps into the first.
        // Reject the in-flight hit even though its taps have been read.
        request_address = 0;
        request_valid = 1;
        @(negedge clk);
        request_valid = 0;
        write_valid = 1;
        write_word = 'h1ffff8;
        write_span = 1;
        @(negedge clk);
        write_valid = 0;
        write_span = 0;
        retry_zero(16'hefed);
        // Only the wrapped lines were invalidated. Their neighbors and
        // the higher indices of 0x108 and 0x218 must remain hits.
        fetch(8, 'hbbbb, 0);
        fetch('h840, 'h8888, 0);
        fetch('h10c0, 'h9999, 0);
        // In the 512-entry cache line 0x210 folds onto line zero. While
        // the conflicting fill waits, probe a hit, then a different miss.
        request_address = 22'('h1080 << 1);
        request_valid = 1;
        @(negedge clk);
        request_valid = 0;
        @(negedge clk);
        assert (read_valid && read_address == 29'h04004200 && !response_valid);
        probe_enable = 1;
        request_valid = 1;
        request_address = 22'('h840 << 1);
        #1;
        assert (probe_grant && !request_ready);
        @(negedge clk);
        assert (probe_hit && !second_valid && !response_valid);
        assert (response_data == 16'h888c && stream_chroma == 32'h8d8c8f8e);
        request_address = 22'('h2000 << 1);
        @(negedge clk);
        assert (!probe_hit && second_valid && second_address == 29'h04008000);
        assert (read_valid && read_address == 29'h04004200 && !response_valid);
        request_valid = 0;
        probe_enable = 0;
        read_data[15:0] = 16'hbaba;
        read_ready = 1;
        @(negedge clk);
        read_ready = 0;
        @(negedge clk);
        assert (response_valid && response_data == 16'hbaba);
        @(negedge clk);
        fetch('h1080, 'hbaba, 0);
        fetch(0, 'hefed, 1);
        // A returned sibling is only an offer. Check accepted siblings,
        // lookup priority, snoop priority and a subsequent true miss.
        texture_offer = 1;
        offer_tag = 18'd6;
        for (int j=0; j<16; j++) read_data[16*j+:16] = 16'he000 + 16'(j);
        @(negedge clk);
        texture_offer = 0;
        fetch(48, 'he000, 0);
        fetch(55, 'he000, 0);
        request_address = 22'd96;
        request_valid = 1;
        texture_offer = 1;
        read_data = '0;
        @(negedge clk);
        texture_offer = 0;
        request_valid = 0;
        assert (response_valid && response_data == 16'he000);
        @(negedge clk);
        texture_offer = 1;
        write_valid = 1;
        write_word = 48;
        @(negedge clk);
        texture_offer = 0;
        write_valid = 0;
        fetch(48, 'h1234, 1);
        $display("Texture cache lane refill, probes, snoops, sibling offers and global flush PASS");
        $finish;
    end
endmodule
