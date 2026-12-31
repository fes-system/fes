// Exercise the single RAM port collisions that the serialized AXI fixture
// cannot generate, including a fill on the same clock as a physical snoop.
module fes_holly_region_line_tb;
    bit clk, reset = 1, fill, snoop, advance;
    logic [17:0] snoop_line;
    logic [22:4] fill_line;
    logic [22:2] read_address;
    logic [255:0] fill_data;
    logic hit, known;
    logic [31:0] data;
    initial forever #5 clk = !clk;
    wire walk_hit, walk_known;
    fes_holly_region_line dut(.walk_line(read_address[22:4]), .*);
    always @(posedge clk)
        assert ({walk_hit, walk_known} == {hit, known});

    task automatic step;
        @(negedge clk);
    endtask
    task automatic refill(input logic [17:0] line, input int value);
        fill_line = {1'b1, line};
        for (int i=0; i<8; i++) fill_data[i*32+:32] = value + i;
        fill = 1;
        step();
        fill = 0;
    endtask
    task automatic probe(input logic [17:0] line, input bit expect_hit, input int value);
        read_address = {1'b1, line, 2'b11};
        step();
        assert (known && hit == expect_hit && (!hit || data == value));
    endtask
    initial begin
        step();
        reset = 0;
        read_address = {1'b1, 18'd23, 2'b11};
        #1;
        assert (known && !hit);
        refill(23, 99); // Refills during reset recovery are ignored.
        repeat ((1<<(dut.LIVE_BITS-1))-1) step();
        probe(23, 0, 0);
        refill(23, 100);
        probe(23, 1, 107);
        snoop = 1;
        snoop_line = 23;
        #1;
        assert (!hit);
        refill(56, 200); // Concurrent invalidation of a different validity bank.
        snoop = 0;
        probe(23, 0, 0);
        probe(56, 1, 207);

        refill(4152, 300); // Same index, different physical tag.
        assert (!known && !hit); // Undefined same-index RAM read-during-write.
        probe(56, 0, 0);
        probe(4152, 1, 307);

        snoop = 1;
        snoop_line = 56;
        refill(4152, 400); // Alias index, but the new fill survives.
        snoop = 0;
        probe(4152, 1, 407);
        snoop = 1;
        snoop_line = 4152;
        refill(4152, 500); // Matching invalidation wins over this fill.
        snoop = 0;
        probe(4152, 0, 0);

        refill(4152, 600);
        snoop = 1;
        snoop_line = 4152;
        refill(58, 700); // Same bank, distinct slots. Drop the opportunistic fill.
        snoop = 0;
        probe(4152, 0, 0);
        probe(58, 0, 0);


        // A hit on the last word can issue its successor on the same edge.
        refill(22, 400);
        refill(23, 500);
        probe(22, 1, 407);
        advance = 1;
        step();
        advance = 0;
        read_address = {1'b1,18'd23,2'b00};
        #1;
        assert(known && hit && data == 501);
        // Same physical line and opposite half must miss, even after a hit.
        read_address[22] = 0;
        #1;
        assert(known && !hit);
        fill_line = {1'b0,18'd23};
        fill = 1;
        step();
        fill = 0;
        step();
        assert(known && hit && data == 500);
        probe(23, 0, 0);
        // Writes to a different validity slot preserve this resident
        // line even though both addresses share a payload slot.
        refill(18'd56, 700);
        snoop = 1;
        snoop_line = 18'd16440;
        step();
        snoop = 0;
        probe(56, 1, 707);
        // Replacing a payload leaves an unrelated validity bit behind.
        // It must never permit a hit on the displaced tag.
        refill(18'd16440, 800);
        probe(56, 0, 0);
        probe(16440, 1, 807);
        snoop_line = 18'd49208;
        snoop = 1;
        step();
        snoop = 0;
        probe(16440, 0, 0);
        probe(56, 0, 0);
        // Advance crosses a page boundary. Neither the old page
        // nor the low slot alone may qualify the new tag.
        refill(18'd16383, 600);
        refill(18'd16384, 700);
        probe(16383, 1, 607);
        advance = 1;
        step();
        advance = 0;
        read_address = {1'b1,18'd16384,2'b00};
        #1;
        assert(known && hit && data == 701);
        probe(0, 0, 0);
        refill(18'd32767, 800);
        probe(32767, 1, 807);


        refill(4152, 800);
        reset = 1;
        step();
        reset = 0;
        probe(4152, 0, 0);
        repeat ((1<<(dut.LIVE_BITS-1))-1) step();
        probe(4152, 0, 0); // A line populated before reset stays invalid.
        probe(32767, 0, 0);
        $display("Region line tags, write snoops and read-during-write collisions passed");
        $finish;
    end
endmodule
