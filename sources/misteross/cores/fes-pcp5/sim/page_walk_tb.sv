// SPDX-License-Identifier: MIT
module page_walk_tb;
    logic clk = 0;
    always #1 clk = ~clk;
    logic reset = 1, request = 0, request_ready, busy;
    logic [31:0] linear = 32'h1003_8234;
    logic [19:0] directory = 20'h0007d;
    logic user_access, write_access, write_protect, page_size_extensions;
    logic response, page_fault, allow_user, allow_write, dirty;
    logic [3:0] fault_code;
    logic [31:0] resolved_linear, physical, mem_addr, mem_wdata, mem_rdata;
    logic [31:0] accepted_linear;
    logic mem_valid, mem_write, mem_ready = 0;

    pcp5_page_walk walk(.*);
    localparam logic [31:0] PDE = 32'h0007d100;
    localparam logic [31:0] PTE = 32'h001080e0;
    localparam logic [31:0] TABLE = 32'h00108000;
    localparam logic [31:0] FRAME = 32'h00751000;

    task automatic access(input bit usr, wr, wp, pse);
        assert (request_ready) else $fatal(1, "request not accepted after previous response");
        user_access = usr;
        write_access = wr;
        write_protect = wp;
        page_size_extensions = pse;
        accepted_linear = linear;
        request = 1;
        @(negedge clk);
        request = 0;
    endtask

    task automatic transfer(input bit write, input logic [31:0] addr, data);
        for (int wait_cycles = 0; wait_cycles < 3; wait_cycles++) begin
            assert (mem_valid && mem_write == write && mem_addr == addr && (!write || mem_wdata == data))
                else $fatal(1, "unheld/mismatched bus request %h at %h", mem_addr, addr);
            assert (!response && !request_ready) else $fatal(1, "early walk response");
            @(negedge clk);
        end
        mem_rdata = data;
        mem_ready = 1;
        @(negedge clk);
        mem_ready = 0;
    endtask

    task automatic fault(input logic [3:0] code);
        assert (response && page_fault && fault_code == code && !mem_valid && resolved_linear == accepted_linear)
            else $fatal(1, "page fault %h expected %h", fault_code, code);
        @(negedge clk);
    endtask

    task automatic complete(input logic [31:0] addr, input bit usr, wr, d);
        assert (response && !page_fault && physical == addr && allow_user == usr &&
                allow_write == wr && dirty == d && !mem_valid && resolved_linear == accepted_linear)
            else $fatal(1, "translation %h expected %h", physical, addr);
        @(negedge clk);
    endtask

    initial begin
        repeat (2) @(negedge clk);
        reset = 0;
        #0.1;
        access(1, 0, 0, 0);
        // The live directory and linear address may already name another
        // walk. The active walker still owes the original PDE A-bit write.
        directory = 20'h01002;
        linear = 32'h4000_4000;
        transfer(0, PDE, TABLE | 7);
        transfer(0, PTE, FRAME | 7);
        transfer(1, PDE, TABLE | 'h27);
        transfer(1, PTE, FRAME | 'h27);
        complete(FRAME | 'h234, 1, 1, 0);
        directory = 20'h0007d;
        linear = 32'h1003_8234;
        access(1, 1, 1, 0);
        transfer(0, PDE, TABLE | 'h27);
        transfer(0, PTE, FRAME | 'h27);
        transfer(1, PTE, FRAME | 'h67);
        complete(FRAME | 'h234, 1, 1, 1);
        access(0, 1, 0, 0);
        transfer(0, PDE, TABLE | 'h23);
        transfer(0, PTE, FRAME | 'h21);
        transfer(1, PTE, FRAME | 'h61);
        complete(FRAME | 'h234, 0, 0, 1);
        access(0, 1, 1, 0);
        transfer(0, PDE, TABLE | 7);
        transfer(0, PTE, FRAME | 5);
        fault(3);
        access(1, 0, 0, 0);
        transfer(0, PDE, TABLE | 3);
        transfer(0, PTE, FRAME | 7);
        fault(5);
        access(1, 1, 0, 0);
        transfer(0, PDE, TABLE | 5);
        transfer(0, PTE, FRAME | 7);
        fault(7);
        access(1, 1, 0, 0);
        transfer(0, PDE, TABLE | 6);
        fault(6);
        access(1, 1, 0, 0);
        transfer(0, PDE, TABLE | 7);
        transfer(0, PTE, FRAME | 6);
        fault(6);
        access(1, 1, 0, 1);
        transfer(0, PDE, 32'h00c0_0087);
        transfer(1, PDE, 32'h00c0_00e7);
        complete(32'h00c3_8234, 1, 1, 1);
        access(1, 0, 0, 1);
        transfer(0, PDE, 32'h00c0_2087);
        fault(13);
        access(1, 1, 0, 0);
        transfer(0, PDE, TABLE | 'ha7);
        transfer(0, PTE, FRAME | 'h67);
        complete(FRAME | 'h234, 1, 1, 1);

        access(1, 1, 1, 0);
        reset = 1; // Cancel before any PDE data is returned.
        @(negedge clk);
        assert (!mem_valid && !response) else $fatal(1, "cancel exposed a stale request");
        reset = 0;
        repeat (2) @(negedge clk); // Allow old idle samples before arming.
        directory = 20'h00099;
        linear = 32'h4000_1234;
        access(0, 0, 0, 1);
        transfer(0, 32'h0009_9400, 32'h00c0_00a1);
        complete(32'h00c0_1234, 0, 0, 0);
        $display("PASS Pentium legacy page walks, permission faults, A/D updates, held memory and restart");
        $finish;
    end
endmodule
