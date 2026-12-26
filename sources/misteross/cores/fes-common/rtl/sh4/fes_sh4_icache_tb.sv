// Exercise cache lookup and cancellation independently of the CPU pipeline.
module fes_sh4_icache_tb(input logic clk, output logic done);
    logic reset = 1, flush = 0, lookup = 0, consume = 0;
    logic invalidate = 0, branch_lookup = 0, sequential_pc = 0;
    logic [12:1] branch_target = 0;
    logic read_ready = 0, response_valid = 0;
    logic instruction_valid, read_valid, read_line, response_last = 1;
    logic cacheable = 1;
    logic [31:0] lookup_pc, read_addr, response_data;
    logic [15:0] instruction;
    logic [3:0] a_register;
    logic a_from_gbr;

    logic unused_array_ready, unused_array_complete;
    logic [31:0] unused_array_rdata;
    fes_sh4_icache #(.STREAM_WRAM_REFILL(1)) dut (
        .lookup_index(lookup_pc[12:5]), .array_request(1'b0), .array_data(1'b0), .array_assoc(1'b0),
        .array_write(1'b0), .array_address(11'b0), .array_wdata(32'b0),
        .array_ready(unused_array_ready), .array_complete(unused_array_complete), .array_rdata(unused_array_rdata),
        .invalidate_all(1'b0),
        .clk, .reset, .flush, .refill_flush(flush), .invalidate, .invalidate_index(8'hf0),
        .lookup, .lookup_pc, .cacheable, .instruction_valid, .instruction, .a_register, .a_from_gbr, .consume, .sequential_pc,
        .branch_lookup, .branch_redirect(!sequential_pc && consume && cacheable), .branch_target,
        .read_valid, .read_line, .read_addr, .read_ready, .response_valid, .response_last, .response_data
    );

    task automatic accept_beat(input logic [31:0] address, input logic line = 0);
        wait (read_valid);
        @(negedge clk);
        assert (read_addr == address) else $fatal(1, "Refill address %h, expected %h", read_addr, address);
        assert (read_line == line) else $fatal(1, "Wrong refill type at %h", address);
        read_ready = 1;
        @(negedge clk);
        read_ready = 0;
    endtask

    task automatic return_beat(input logic [31:0] data, input logic last = 1);
        response_data = data;
        response_last = last;
        response_valid = 1;
        @(negedge clk);
        response_valid = 0;
    endtask

    task automatic fill_line(input logic [31:0] address, first_word);
        for (int beat = 0; beat < 8; beat++) begin
            accept_beat(address + 32'(beat * 4));
            return_beat(first_word + 32'(beat));
            if (beat < 7)
                assert (!instruction_valid) else $fatal(1, "Incomplete line was issued");
        end
    endtask

    task automatic next_lookup(input logic [31:0] pc);
        lookup_pc = pc;
        consume = 1;
        @(negedge clk);
        consume = 0;
    endtask

    task automatic check_hit(input logic [15:0] expected);
        repeat (2) begin
            @(negedge clk);
            assert (!read_valid) else $fatal(1, "Cache hit triggered a refill");
        end
        assert (instruction_valid && instruction == expected)
            else $fatal(1, "Cache hit did not return %h on time", expected);
    endtask

    initial begin
        done = 0;
        @(negedge clk);
        reset = 0;
        lookup_pc = 0;
        lookup = 1;
        fill_line(0, 32'h1234_0100);
        assert (instruction_valid && instruction == 16'h0100)
            else $fatal(1, "Initial fill returned the wrong opcode");
        assert (!a_from_gbr && a_register == 4'd1)
            else $fatal(1, "Refill did not capture the default Rn operand");

        // Overwrite word zero at a conflicting index, then redirect while
        // the second read is outstanding. Its response must be drained.
        next_lookup(32'h2004);
        accept_beat(32'h2000);
        return_beat(32'h4321_0200);
        accept_beat(32'h2004);
        lookup_pc = 0;
        flush = 1;
        @(negedge clk);
        flush = 0;
        repeat (3) begin
            @(negedge clk);
            assert (!instruction_valid && !read_valid) else $fatal(1, "Abandoned read was not drained");
        end
        return_beat(32'hdead_beef);
        assert (!instruction_valid) else $fatal(1, "Wrong-path response was issued");

        // The old line is no longer a hit after being partly overwritten.
        fill_line(0, 32'hcafe_0300);
        assert (instruction_valid && instruction == 16'h0300)
            else $fatal(1, "Partially overwritten line returned stale bytes");
        next_lookup(2);
        check_hit(16'hcafe);

        // Indices 00 and f0 share the same position within different banks.
        // Clearing f0 must force its refill even while index 00 remains valid.
        next_lookup(32'h1e00);
        fill_line(32'h1e00, 32'hf00d_0400);
        next_lookup(32'h1e02);
        check_hit(16'hf00d);
        invalidate = 1;
        next_lookup(32'h1e00);
        invalidate = 0;
        fill_line(32'h1e00, 32'hface_0500);
        assert (instruction_valid && instruction == 16'h0500)
            else $fatal(1, "Invalidated bank returned stale bytes");
        // A store arriving after the final beat wins over its pending
        // validity write. The next lookup must miss, with no extra hit stage.
        invalidate = 1;
        next_lookup(32'h1e00);
        invalidate = 0;
        fill_line(32'h1e00, 32'hface_0600);
        assert (instruction_valid && instruction == 16'h0600)
            else $fatal(1, "Newer invalidation lost to pending refill validity");
        next_lookup(2);
        check_hit(16'hcafe);

        // A tag probe for a not-taken branch must leave both the
        // old successor and the next sequential word available.
        sequential_pc = 1;
        branch_lookup = 1;
        branch_target = 12'hf02;
        @(negedge clk);
        assert (instruction_valid && instruction == 16'hcafe && !read_valid);
        next_lookup(4);
        assert (instruction_valid && instruction == 16'h0301 && !read_valid);
        branch_lookup = 0;
        next_lookup(6);
        assert (instruction_valid && instruction == 16'hcafe && !read_valid);
        next_lookup(8);
        assert (instruction_valid && instruction == 16'h0302 && !read_valid);
        sequential_pc = 0;
        next_lookup(2);
        check_hit(16'hcafe);

        // A held branch target may read both arrays without advancing
        // the presented instruction, requesting memory or taking a tag.
        branch_lookup = 1;
        branch_target = 12'h603;
        repeat (3) begin
            @(negedge clk);
            assert (instruction_valid && instruction == 16'hcafe && !read_valid)
                else $fatal(1, "Unaccepted branch changed the current opcode");
        end
        // Use the accepted target, independent of the speculative one.
        branch_target = 12'hf02;
        consume = 1;
        @(negedge clk);
        assert (!instruction_valid && !read_valid);
        lookup_pc = 32'h1e04;
        consume = 0;
        branch_lookup = 0;
        @(negedge clk);
        assert (instruction_valid && instruction == 16'h0601 && !read_valid)
            else $fatal(1, "Target lookup missed the second word");

        // A late cancellation of an early lookup cannot publish its hit.
        branch_lookup = 1;
        branch_target = 12'hf01;
        consume = 1;
        @(negedge clk);
        consume = 0;
        lookup_pc = 32'h1e02;
        branch_lookup = 0;
        flush = 1;
        invalidate = 1;
        @(negedge clk);
        assert (!instruction_valid && !read_valid);
        invalidate = 0;
        flush = 0;
        fill_line(32'h1e00, 32'hc001_0700);
        assert (instruction_valid && instruction == 16'hc001)
            else $fatal(1, "Canceled branch survived invalidation");

        // The last refill beat still owns the tag write. Retry normally.
        branch_target = 12'h001;
        branch_lookup = 1;
        consume = 1;
        @(negedge clk);
        consume = 0;
        lookup_pc = 2;
        branch_lookup = 0;
        @(negedge clk);
        assert (!instruction_valid && !read_valid);
        @(negedge clk);
        assert (instruction_valid && instruction == 16'hcafe && !read_valid)
            else $fatal(1, "Branch after pending tag update lost its target");

        // A flush wins over the hit even though CHECK samples its candidate.
        next_lookup(0);
        @(negedge clk);
        lookup_pc = 2;
        flush = 1;
        @(negedge clk);
        flush = 0;
        assert (!instruction_valid) else $fatal(1, "Flushed hit was issued");
        check_hit(16'hcafe);

        // A flush coincident with the requested final beat must neither
        // issue that candidate nor make the abandoned refill valid.
        next_lookup(32'h3c);
        for (int beat = 0; beat < 7; beat++) begin
            accept_beat(32'h20 + 32'(beat * 4));
            return_beat(32'h9999_dead);
        end
        accept_beat(32'h3c);
        flush = 1;
        return_beat(32'hdead_beef);
        flush = 0;
        assert (!instruction_valid) else $fatal(1, "Flushed last refill word was issued");
        fill_line(32'h20, 32'h1234_1100);
        assert (instruction_valid && instruction == 16'h1107)
            else $fatal(1, "Abandoned final beat survived the replacement refill");

        // The upper lane of an early refill beat must be held through the
        // rest of the line. Later beats deliberately have a different lane.
        next_lookup(32'h82);
        fill_line(32'h80, 32'h5678_c49a);
        assert (instruction_valid && instruction == 16'h5678 && !a_from_gbr && a_register == 4'd7)
            else $fatal(1, "Upper opcode lane or its Rm operand was overwritten during refill");
        next_lookup(32'h80);
        check_hit(16'hc49a);
        assert (a_from_gbr && a_register == 4'd4)
            else $fatal(1, "Lower cache-hit lane did not select GBR");
        next_lookup(32'h82);
        check_hit(16'h5678);
        assert (!a_from_gbr && a_register == 4'd7)
            else $fatal(1, "Upper cache-hit lane did not select Rm");

        // Redirect on every possible beat, including the requested word
        // and the line's final beat. No replacement can use the old reply.
        for (int cancel = 0; cancel < 8; cancel++) begin
            next_lookup(32'h8c00_0016);
            accept_beat(32'h8c00_0000, 1);
            for (int beat = 0; beat < 8; beat++) begin
                flush = beat == cancel;
                return_beat(32'hdead_beef, beat == 7);
                flush = 0;
                assert (!instruction_valid && !read_valid) else $fatal(1, "Abandoned fetch escaped");
                if (beat != 7) repeat (3) begin
                    @(negedge clk);
                    assert (!instruction_valid && !read_valid) else $fatal(1, "Lost line ownership");
                end
            end
        end
        accept_beat(32'h8c00_0000, 1);
        for (int beat = 0; beat < 8; beat++) begin
            return_beat(32'h6000_0100 + (beat << 16), beat == 7);
            if (beat != 7) assert (!instruction_valid && !read_valid) else $fatal(1, "Short refill");
        end
        assert (instruction_valid && instruction == 16'h6005) else $fatal(1, "Wrong streamed opcode");
        next_lookup(32'h8c00_001c);
        check_hit(16'h0100);

        // A terminal first reply requests scalar words 1 through 7.
        next_lookup(32'h8c00_003c);
        accept_beat(32'h8c00_0020, 1);
        return_beat(32'hffff_ffff);
        for (int beat = 1; beat < 8; beat++) begin
            accept_beat(32'h8c00_0020 + 4*beat);
            return_beat(32'h1100_3000 + beat);
        end
        assert (instruction_valid && instruction == 16'h3007) else $fatal(1, "Missing scalar tail");
        cacheable = 0;
        next_lookup(32'hac00_0002);
        accept_beat(32'hac00_0000);
        return_beat(32'h3456_1234);
        assert (instruction_valid && instruction == 16'h3456) else $fatal(1, "Uncached WRAM fetch");
        next_lookup(32'ha2);
        accept_beat(32'ha0);
        return_beat(32'hcafe_0123);
        assert (instruction_valid && instruction == 16'hcafe && !a_from_gbr && a_register == 4'd0)
            else $fatal(1, "Uncached upper opcode lane did not select R0");
        done = 1;
    end
endmodule
