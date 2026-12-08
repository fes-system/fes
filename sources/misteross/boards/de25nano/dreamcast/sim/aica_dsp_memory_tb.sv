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
    banked_dsp dut(
            .dsp_idle_hint(), .dsp_cfg_hint(), .dsp_bank_hint(), .dsp_addr_hint(), .dsp_data_hint(), .dsp_base_hint(), .dsp_length_hint(), .dsp_dec_hint(),.efreg(),.mdec(),.observe_pc(),.wave_valid(),.wave_write(),
                   .wave_addr(),.wave_wdata(),.mix_read(),.mix_lane(),.*);
    task automatic cfg(input int bank,addr,input logic [31:0] data);
        assert(bank >= 0 && bank < 8 && addr >= 0 && addr < 512);
        cfg_bank=3'(bank);cfg_addr=9'(addr); cfg_data=data;cfg_we=1;
        @(negedge clk);cfg_we=0;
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
        $finish;
    end
    initial begin #16000;$fatal(1,"timeout"); end
endmodule
