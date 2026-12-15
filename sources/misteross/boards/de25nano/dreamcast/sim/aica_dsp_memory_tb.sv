// SPDX-License-Identifier: GPL-3.0-or-later
// Tests the software and DSP ports without wave RAM or vendor fixtures.
module aica_dsp_memory_tb;
    logic clk=0, reset=1;
    always #1 clk<=~clk;
    logic cfg_we=0, sample_valid=0, wave_ready=0;
    logic [2:0] cfg_bank;
    logic [8:0] cfg_addr;
    logic [31:0] cfg_data, cfg_rdata;
    logic sample_ready, sample_done, unsupported;
    logic signed [31:0] mix_value=0;
    logic [1:0][15:0] exts='0;
    logic [15:0] wave_rdata=0;
    logic wave_valid, wave_write;
    logic [20:1] wave_addr;
    logic [15:0] wave_wdata;
    logic [6:0] observe_pc;
    banked_dsp dut(
            .dsp_idle_hint(), .dsp_cfg_hint(), .dsp_bank_hint(), .dsp_addr_hint(), .dsp_data_hint(), .dsp_base_hint(), .dsp_length_hint(), .dsp_dec_hint(),.efreg(),.mdec(),
                   .mix_read(),.mix_lane(),.*);
    task automatic cfg(input int bank,addr,input logic [31:0] data);
        assert(bank >= 0 && bank < 8 && addr >= 0 && addr < 512);
        cfg_bank=3'(bank);cfg_addr=9'(addr); cfg_data=data;cfg_we=1;
        @(negedge clk);cfg_we=0;
    endtask
    task automatic start_ring_sample;
        @(negedge clk); // Allow CFG write deassertion to settle before the offer.
        assert(sample_ready && !unsupported && !wave_valid);
        sample_valid=1;
        @(negedge clk);sample_valid=0;
    endtask
    task automatic expect_wave(input int pc, input bit write_op, input logic [19:0] address);
        assert(wave_valid && wave_write==write_op && observe_pc==7'(pc) &&
               wave_addr==address && !sample_ready && !sample_done && !unsupported)
            else $fatal(1,"wrong ring transfer PC=%d write=%b addr=%h, expected %d/%b/%h",
                        observe_pc,wave_write,wave_addr,pc,write_op,address);
    endtask
    task automatic ring_read(input int pc, input logic [19:0] address, input logic [15:0] answer);
        wait(wave_valid);
        @(negedge clk);
        for(int stall=0;stall<3;stall++) begin
            expect_wave(pc,0,address);
            wave_rdata=16'h7bad ^ 16'(stall);
            @(negedge clk);
        end
        expect_wave(pc,0,address);
        wave_rdata=answer;wave_ready=1;
        @(negedge clk);
        // The bus releases the data immediately after acceptance. A delayed
        // MEMVAL write must use the accepted data, not this new bus value.
        wave_ready=0;wave_rdata=16'h936b;
    endtask
    task automatic ring_frame(input logic [19:0] first_addr, second_addr, final_addr,
                              input logic [15:0] final_rdata, input logic [31:0] expected_final);
        start_ring_sample();
        ring_read(1,first_addr,16'h0001);
        assert(!wave_valid && !sample_done);
        ring_read(3,second_addr,16'h8002);
        // MRD+MWT retains the same address and presents the write on the
        // very next cycle, independently of MEMVAL unpack/commit.
        for(int stall=0;stall<2;stall++) begin
            expect_wave(3,1,second_addr);
            assert(wave_wdata==16'h6000) else $fatal(1,"wrong paired DSP write payload");
            @(negedge clk);
        end
        wave_ready=1;
        @(negedge clk);wave_ready=0;
        assert(!wave_valid && !sample_done);
        cfg_bank=5;cfg_addr=1;
        ring_read(127,final_addr,final_rdata);
        assert(!wave_valid && !unsupported);
        // The last read may drain for one edge, but cannot publish done or
        // ready until the new MEMVAL is available to CFG.
        if(!sample_done) begin
            assert(!sample_ready);
            @(negedge clk);
        end
        assert(sample_done && sample_ready && !wave_valid && !unsupported)
            else $fatal(1,"final MRD did not publish within one drain edge");
        @(negedge clk);same(expected_final);
        assert(!sample_done && sample_ready);
        inspect(5,3,32'h00400800);
        inspect(4,2,32'h00400800);
        inspect(4,3,32'hff801000);
    endtask
    task automatic same(input logic [31:0] expected);
        assert(cfg_rdata === expected)
            else $fatal(1,"wrong cfg %h expected %h",cfg_rdata,expected);
    endtask
    task automatic inspect(input logic [2:0] bank,input logic [8:0] addr,input logic [31:0] expected);
        cfg_bank=bank;cfg_addr=addr;
        @(negedge clk);same(expected);
    endtask
    task automatic run_sample(input logic [2:0] bank,input logic [8:0] addr,input logic [31:0] expected);
        int clocks=0;
        cfg(7,2,1); // reset MDEC for the TEMP[1] witness
        cfg_bank=bank;cfg_addr=addr;sample_valid=1;
        @(negedge clk);sample_valid=0;
        cfg_bank=7;cfg_addr=2;
        while(!sample_done) begin
            assert(!sample_ready && !sample_done && !unsupported);
            same(expected);
            clocks++;
            @(negedge clk);
        end
        assert(sample_done && clocks==512);
        same(expected);
    endtask
    initial begin
        @(negedge clk);reset=0;
        // TWT performs a write to TEMP[1], IWT moves MEMVAL[0] to MEMS[1].
        for(int i=0;i<512;i++) cfg(0,i,i==0 ? 32'h100 : i==1 ? 32'h42 : 0);
        for(int i=0;i<128;i++) begin cfg(1,i,0);cfg(3,i,0);end
        for(int i=0;i<32;i++) cfg(4,i,0);
        for(int i=0;i<4;i++) cfg(5,i,0);
        for(int b=3;b<=5;b++) begin
            cfg(b,1,32'ha1c05e17);
            @(negedge clk);same(32'ha1c05e17);
            cfg(b,1,32'h37d09268); same(32'ha1c05e17);
            @(negedge clk);same(32'h37d09268);
        end
        // A software RMW reads old data on the write edge, for each
        // fetched MPRO word and both additional execution-read memories.
        for (int port_id=0; port_id<6; port_id++) begin
            int bank, addr;
            bank = port_id < 4 ? 0 : port_id - 3;
            addr = port_id < 4 ? 504 + port_id : port_id == 4 ? 127 : 63;
            cfg(bank,addr,32'h00005e17);
            @(negedge clk);same(32'h00005e17);
            cfg(bank,addr,32'h00009268); same(32'h00005e17);
            @(negedge clk);same(32'h00009268);
            cfg(bank,addr,0);
            @(negedge clk);same(0);
        end
        cfg(5,0,32'h8317a2bb);
        run_sample(3,1,32'h37d09268);
        cfg(0,510,32'h0004);
        cfg(1,127,32'h8267);
        cfg(2,63,32'h1cab);
        run_sample(0,510,32'h0004);
        run_sample(1,127,32'h8267);
        run_sample(2,63,32'h1cab);
        inspect(3,1,0);
        inspect(4,1,32'h8317a2bb);
        cfg(4,1,32'hffffabcd);
        run_sample(4,1,32'hffffabcd);
        inspect(4,1,32'h8317a2bb);
        run_sample(5,1,32'h37d09268);
        inspect(5,1,32'h37d09268);
        // A DSP-only warm reset aborts execution and resets the CFG
        // output, but does not touch payload RAM. Use cells not written by
        // the program so their different sentinels must survive.
        cfg(3,7,32'h94da675c);
        cfg(4,7,32'h210f38a9);
        cfg(5,3,32'hff20a471);
        sample_valid=1;
        @(negedge clk);sample_valid=0;
        repeat(13) @(negedge clk);
        reset=1;
        @(negedge clk);same(0);assert(!sample_done);
        reset=0;
        assert(!cfg_we);
        inspect(3,7,32'h94da675c);
        inspect(4,7,32'h210f38a9);
        inspect(5,3,32'hff20a471);

        // The integration wrapper separately clears payload through CFG
        // writes. Model those writes only after the warm-reset witness.
        cfg(3,7,0); inspect(3,7,0);
        cfg(4,7,0); inspect(4,7,0);
        cfg(5,3,0); inspect(5,3,0);
        $display("PASS shared RAM old-data, held CFG, 512 clocks, warm payload retention and explicit scrub");

        cfg(7,0,32'h001ffff0); // 20-bit halfword base 0xffff8
        cfg(7,1,15);
        cfg(7,2,1); // Underflow to 16 on sample completion.
        cfg(2,0,14);
        cfg(2,1,19);
        cfg(2,2,8);
        cfg(5,1,32'ha192a111);
        cfg(5,3,32'hbe87f333);
        cfg(0,0,0); cfg(0,1,0); // Remove the earlier PC0 TEMP/IWT program.
        cfg(0,6,32'h2002); cfg(0,7,32'h0080); // PC1 MRD, MASA0 + ADREB.
        cfg(0,13,32'h0044);                      // PC3 IWT MEMVAL3 to MEMS2.
        cfg(0,14,32'h6002); cfg(0,15,32'h0200); // PC3 MRD+MWT, MASA1.
        cfg(0,21,32'h0046);                      // PC5 IWT MEMVAL1 to MEMS3.
        cfg(0,510,32'h2002); cfg(0,511,32'h0400); // PC127 MRD, MASA2.
        ring_frame(20'hffff8,20'hffffc,20'h00001,16'h6005,5);
        inspect(7,2,16);
        ring_frame(20'h00007,20'hffffb,20'h00000,16'h6001,1);
        inspect(7,2,15);

        // Abort MRD with ready at the reset edge. No transfer or delayed
        // MEMVAL write may occur, and old payload remains observable.
        start_ring_sample();
        wait(wave_valid);
        @(negedge clk);
        expect_wave(1,0,20'h00006);
        reset=1;wave_ready=1;wave_rdata=16'h601d;
        @(negedge clk);
        assert(!wave_valid && !sample_done);
        wave_ready=0;reset=0;
        inspect(5,3,32'h00400800);
        inspect(5,1,1);

        // A reset on the edge after acceptance is different: that response
        // has already completed and must survive the DSP-only warm reset.
        cfg(7,1,15); // Reset cleared the ring configuration and set MDEC to 1.
        start_ring_sample();
        ring_read(1,20'h00000,16'h601d);
        assert(!wave_valid && !sample_done);
        reset=1;
        @(negedge clk);
        assert(!wave_valid && !sample_done);
        reset=0;
        inspect(5,3,29);
        inspect(5,1,1);
        $display("PASS stalled ring MRD/IWT and MRD+MWT, address wrap, final read drain/CFG, and reset ordering");
        $finish;
    end
    initial begin #16000;$fatal(1,"timeout"); end
endmodule
