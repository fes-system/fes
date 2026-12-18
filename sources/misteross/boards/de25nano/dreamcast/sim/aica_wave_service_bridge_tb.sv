// SPDX-License-Identifier: GPL-3.0-or-later
module aica_wave_service_bridge_tb;
    timeunit 1ns; timeprecision 1ps;
    bit clk, sdram_clk, reset=1, sdram_reset=1;
    always #5 clk=~clk;
    always #10 sdram_clk=~sdram_clk;
    bit group_accept,group_retire,valid,write,no_fill=0,demand_fill;
    bit [16:0] group_accept_line,group_retire_line;
    bit [20:2] demand_fill_word,word_address;
    bit [127:0] demand_fill_data,rd_data;
    bit [3:0] mask;
    bit [31:0] wdata;
    bit phy_initialized,req_ready,rd_valid,wr_ack,phy_busy;
    wire started,done,idle,initialized,req_valid,req_write;
    wire [31:0] rdata;
    wire [22:0] req_addr;
    wire [127:0] req_wdata;
    wire [15:0] req_be;
    fes_dreamcast_wave_service_bridge dut(.*);
    localparam int A=17, B=62, C=103;
    localparam logic [127:0] DATA={32'hd4,32'hc3,32'hb2,32'ha1};
    function automatic logic [18:0] address(input int line, input int lane);
        return 19'(line * 4 + lane);
    endfunction
    task automatic ht;
        @(posedge clk); #1;
    endtask
    task automatic st;
        @(posedge sdram_clk); #1;
    endtask
    task automatic fill(input int line);
        assert(idle && !valid);
        demand_fill=1; demand_fill_word=address(line,0); demand_fill_data=DATA;
        ht(); demand_fill=0;
    endtask
    task automatic wait_offer;
        for(int i=0;i<16 && !req_valid;i++) st();
        assert(req_valid);
    endtask
    task automatic wait_idle;
        for(int i=0;i<24 && !idle;i++) ht();
        assert(idle);
    endtask
    task automatic snoops(input int accept, input int retire);
        group_accept=1;group_accept_line=17'(accept);
        group_retire=1;group_retire_line=17'(retire);
    endtask
    task automatic clear_snoops;
        group_accept=0;group_retire=0;
    endtask
    initial begin
        repeat(3) st();
        reset=0;sdram_reset=0;phy_initialized=1;
        repeat(4) ht();

        // A lookahead-forwarded demand fill meets both group snoops, with
        // unrelated indices. A conflicting fill cannot resurrect the line.
        fill(B); fill(C);
        snoops(A,C);
        fill(A);
        clear_snoops();
        assert(!dut.valid_lines[A] && dut.valid_lines[B] && !dut.valid_lines[C])
            else $fatal(1, "same-edge group snoops must invalidate both lines and override a fill");
        fill(A);fill(C);
        snoops(B,C);
        fill(A);
        clear_snoops();
        assert(dut.valid_lines[A] && !dut.valid_lines[B] && !dut.valid_lines[C]);

        // Accepted cache hit samples old validity even when a group writes
        // its line on the same edge. An independent retirement also clears.
        fill(B);
        snoops(A,B);word_address=address(A,1);valid=1;write=0;
        #1;assert(started);ht();clear_snoops();valid=0;
        assert(!dut.valid_lines[A] && !dut.valid_lines[B]);
        ht();assert(done && rdata==32'hb2 && !req_valid);
        wait_idle();

        // Re-read is a real miss. A refill at the same clock as both
        // independent group snoops returns its own response but stays invalid.
        fill(C);
        word_address=address(A,2);valid=1;ht();valid=0;
        wait_offer();
        repeat(3)begin st(); assert(req_valid && !req_write && req_addr==A); end
        req_ready=1;st();req_ready=0;
        rd_data=DATA;rd_valid=1;st();rd_valid=0;
        for(int i=0;i<12 && !dut.refill;i++) ht();
        assert(dut.refill);
        snoops(C,A);
        ht();clear_snoops();
        assert(!done && !dut.valid_lines[A] && !dut.valid_lines[C]);
        ht();assert(done && rdata==32'hc3 && !dut.valid_lines[A] && !dut.valid_lines[C]);
        wait_idle();

        // A snoop on the following cycle (when the RAM line is copied
        // into the cache) must also win. Use a different reply slot and data.
        word_address=address(B,3);valid=1;ht();valid=0;
        wait_offer();
        assert(req_addr==B);
        req_ready=1;st();req_ready=0;
        rd_data=128'hfedcba9876543210_deadbeef_a0a1a2a3;rd_valid=1;st();rd_valid=0;
        for(int i=0;i<12 && !dut.refill;i++) ht();
        assert(dut.refill);
        ht();
        assert(!done && dut.valid_lines[B]);
        group_accept=1;group_accept_line=17'(B);
        ht();clear_snoops();
        assert(done && rdata==32'hfedcba98 && !dut.valid_lines[B]);
        wait_idle();

        // A no-fill read still selects the correct lane and never sets
        // cache validity. Reset between read and return discards the reply.
        word_address=address(B,1);valid=1;no_fill=1;ht();valid=0;
        wait_offer();req_ready=1;st();req_ready=0;
        rd_data=DATA;rd_valid=1;st();rd_valid=0;
        for(int i=0;i<12 && !dut.read_reply;i++) ht();
        assert(dut.read_reply && !dut.refill);
        ht();
        assert(!done && !dut.valid_lines[B]);
        reset=1;sdram_reset=1;ht();st();st();
        assert(!done && !req_valid && dut.valid_lines==0);
        reset=0;sdram_reset=0;no_fill=0;repeat(4) ht();
        assert(idle);

        // A cache-resident store and both group snoops invalidate their
        // three distinct lines on one edge without changing the offered beat.
        fill(A);fill(B);fill(C);
        word_address=address(A,3);valid=1;write=1;wdata=32'h789abcde;mask=5;
        ht();valid=0;snoops(B,C);
        ht();clear_snoops();
        assert(!dut.valid_lines[A] && !dut.valid_lines[B] && !dut.valid_lines[C]);
        wait_offer();
        repeat(3)begin st();assert(req_valid && req_write && req_addr==A &&
                                 req_be==16'h5000 && req_wdata=={4{32'h789abcde}});end
        req_ready=1;st();req_ready=0;
        phy_busy=1;wr_ack=1;st();wr_ack=0;
        repeat(3)begin st();assert(!done);end
        phy_busy=0;st();
        for(int i=0;i<12 && !done;i++) ht();
        assert(done);wait_idle();

        // Reset wins even against a promotion and independent invalidations.
        fill(A);fill(B);fill(C);
        snoops(B,C);demand_fill=1;demand_fill_word=address(A,0);
        reset=1;sdram_reset=1;ht();st();st();
        assert(dut.valid_lines==0 && !done && !req_valid);
        clear_snoops();demand_fill=0;valid=0;
        reset=0;sdram_reset=0;repeat(4) ht();
        assert(dut.valid_lines==0);
        $display("PASS bridge independent group invalidations, fill priority, accepted read, held PHY and reset");
        $finish;
    end
endmodule
