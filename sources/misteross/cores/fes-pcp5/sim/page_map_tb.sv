// SPDX-License-Identifier: MIT
module page_map_tb;
    logic clk = 0;
    always #1 clk = ~clk;
    logic reset = 1, flush = 0, enabled = 0, write_protect = 0, page_size_extensions = 0;
    logic [19:0] directory = 20'h0007d;
    logic [1:0][31:0] fetch_linear = {32'h1003_9000,32'h1003_8010}, data_linear = fetch_linear;
    logic fetch_user = 1, data_user = 1, data_write = 0;
    logic [1:0] fetch_hit, data_hit, fetch_denied, data_denied;
    logic [1:0][31:0] fetch_physical, data_physical;
    logic walk_request = 0, walk_fetch, walk_ready, walk_pending, walk_response, walk_fault;
    logic [31:0] walk_linear, fault_linear;
    logic [3:0] fault_code;
    logic mem_valid, mem_write, mem_ready = 0;
    logic [31:0] mem_addr, mem_wdata, mem_rdata;

    pcp5_page_map mmu (.*);
    localparam logic [31:0] PDE = 32'h0007d100;
    localparam logic [31:0] PTE = 32'h001080e0;

    task automatic start(input bit is_fetch, input int slot);
        assert (walk_ready) else $fatal(1, "walk admission");
        walk_fetch = is_fetch;
        walk_linear = is_fetch ? fetch_linear[slot] : data_linear[slot];
        walk_request = 1;
        @(negedge clk);
        walk_request = 0;
    endtask
    task automatic port(input bit wr, input logic [31:0] addr, data);
        assert (mem_valid && mem_write == wr && mem_addr == addr && (!wr || mem_wdata == data))
            else $fatal(1, "bad walk request");
        mem_rdata = data;
        mem_ready = 1;
        @(negedge clk);
        mem_ready = 0;
    endtask
    task automatic fill(input bit is_fetch, input int slot, input logic [31:0] pte_value);
        start(is_fetch,slot);
        port(0,PDE,32'h00108027);
        port(0,PTE+4*slot,pte_value);
        assert (walk_response && !walk_fault) else $fatal(1, "walk response");
        // The filled set reads a clock after the fill.
        repeat (2) @(negedge clk);
    endtask
    initial begin
        repeat (2) @(negedge clk);
        reset = 0;
        @(negedge clk);
        assert (fetch_hit == 3 && data_hit == 3 && data_physical == data_linear) else $fatal(1, "PG=0 bypass");
        enabled = 1;
        @(negedge clk);
        assert (fetch_hit == 0 && data_hit == 0) else $fatal(1, "initial paging misses");
        fill(1,0,32'h00049027);
        fill(1,1,32'h00060027);
        assert (fetch_hit == 3 && data_hit == 0 && fetch_physical == {32'h60000,32'h49010})
            else $fatal(1, "split fetch ITLB or erroneous DTLB fill");
        fill(0,0,32'h00049027);
        data_user = 0;
        fill(0,1,32'hffff0021);
        data_user = 1;
        @(negedge clk);
        assert (data_hit == 3 && data_denied == 2 && data_physical == {32'hf0000,32'h49010})
            else $fatal(1, "combined rights or ROM alias");
        data_write = 1;
        @(negedge clk);
        assert (data_hit == 2 && data_denied == 2) else $fatal(1, "a clean writable page requires a dirty walk");
        start(0,0);
        port(0,PDE,32'h00108027);
        port(0,PTE,32'h00049027);
        port(1,PTE,32'h00049067);
        assert (walk_response && !walk_fault);
        repeat (2) @(negedge clk);
        assert (data_hit == 3 && data_denied == 2) else $fatal(1, "write refilled DTLB");
        data_user = 0;
        write_protect = 1;
        @(negedge clk);
        assert (data_denied == 2) else $fatal(1, "supervisor write protection on a hit");
        data_write = 0;
        @(negedge clk);
        assert (data_denied == 0);
        start(0,0);
        port(0,PDE,32'h00108027);
        flush = 1;
        @(negedge clk);
        flush = 0;
        port(0,PTE,32'h00049027);
        assert (!walk_response && data_hit == 0 && fetch_hit == 0)
            else $fatal(1, "an old context refilled new TLB contents");
        @(negedge clk);
        fill(0,0,32'h3fb43027);
        assert (data_hit == 1 && data_physical[0] == 32'h01000010)
            else $fatal(1, "physical hole aliased low DDR");
        $display("PASS P5 paged address lookups, rights, dirty refills and context flush");
        $finish;
    end
endmodule
