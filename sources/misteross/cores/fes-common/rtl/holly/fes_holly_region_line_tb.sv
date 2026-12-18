// Exercise the single RAM port collisions that the serialized AXI fixture
// cannot generate, including a fill on the same clock as a physical snoop.
module fes_holly_region_line_tb;
    bit clk, reset = 1, fill, snoop;
    logic [17:0] snoop_line;
    logic [21:4] fill_line;
    logic [22:2] read_address;
    logic [255:0] fill_data;
    logic hit, known;
    logic [31:0] data;
    initial forever #5 clk = !clk;
    fes_holly_region_line dut(.*);

    task automatic step;
        @(negedge clk);
    endtask
    task automatic refill(input logic [17:0] line, input int value);
        fill_line = line;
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
        repeat (1023) step();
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

        refill(2104, 300); // Same index, different physical tag.
        assert (!known && !hit); // Undefined same-index RAM read-during-write.
        probe(56, 0, 0);
        probe(2104, 1, 307);

        snoop = 1;
        snoop_line = 56;
        refill(2104, 400); // Alias index, but the new fill survives.
        snoop = 0;
        probe(2104, 1, 407);
        snoop = 1;
        snoop_line = 2104;
        refill(2104, 500); // Matching invalidation wins over this fill.
        snoop = 0;
        probe(2104, 0, 0);

        refill(2104, 600);
        snoop = 1;
        snoop_line = 2104;
        refill(58, 700); // Same bank, distinct slots. Drop the opportunistic fill.
        snoop = 0;
        probe(2104, 0, 0);
        probe(58, 0, 0);

        refill(2104, 800);
        reset = 1;
        step();
        reset = 0;
        probe(2104, 0, 0);
        repeat (1023) step();
        probe(2104, 0, 0); // A line populated before reset stays invalid.
        $display("Region line tags, write snoops and read-during-write collisions passed");
        $finish;
    end
endmodule
