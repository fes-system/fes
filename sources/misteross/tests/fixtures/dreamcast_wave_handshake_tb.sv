// SPDX-License-Identifier: GPL-3.0-or-later
module wave_handshake_tb;
    timeunit 1ns; timeprecision 1ps;
    bit clk, sdram_clk, hard = 1;
    int phase;
    always #5 clk = !clk;
    initial begin
        void'($value$plusargs("phase=%d", phase));
        #(5 + phase*10) sdram_clk = 1;
        forever #10 sdram_clk = !sdram_clk;
    end
    // Same asynchronous assertion and two-edge release as the wave-service parent.
    logic [1:0] fab_rst = '1, sd_rst = '1;
    always_ff @(posedge clk or posedge hard)
        if (hard) fab_rst <= '1; else fab_rst <= {fab_rst[0],1'b0};
    always_ff @(posedge sdram_clk or posedge hard)
        if (hard) sd_rst <= '1; else sd_rst <= {sd_rst[0],1'b0};
    wire reset = hard || fab_rst[1];
    wire sdram_reset = hard || sd_rst[1];
    wire phy_initialized = !sdram_reset;
    bit group_accept, group_retire, valid, write, no_fill, demand_fill;
    bit [16:0] group_accept_line, group_retire_line;
    bit [20:2] demand_fill_word, word_address;
    bit [127:0] demand_fill_data, rd_data;
    bit [3:0] mask;
    bit [31:0] wdata;
    bit req_ready, rd_valid, wr_ack, phy_busy;
    wire started, done, idle, initialized, req_valid, req_write;
    wire [31:0] rdata;
    wire [22:0] req_addr;
    wire [127:0] req_wdata;
    wire [15:0] req_be;
    fes_dreamcast_wave_service_bridge dut(.*);

    int starts, beats, replies, finished, sequence_id, normal, aborted;
    logic prior_reply;
    logic accepted_write;
    logic [20:2] accepted_word;
    logic [3:0] accepted_mask;
    logic [31:0] accepted_data;
    always @(posedge clk) begin
        if (started) begin
            starts++;
            {accepted_write, accepted_word, accepted_mask, accepted_data} <=
                {write, word_address, mask, wdata};
        end
        if (done) finished++;
    end
    always @(posedge sdram_clk) begin
        if (!sdram_reset && req_valid) begin
            assert (req_write == accepted_write && req_addr == {6'd0,accepted_word[20:4]} &&
                    req_be == (16'(accepted_mask) << {accepted_word[3:2],2'd0}) &&
                    req_wdata == {4{accepted_data}})
                 else $fatal(1,"changed offered packet, sequence %0d",sequence_id);
            if (req_ready) beats++;
        end
        if (dut.reply_level && !prior_reply && !sdram_reset) replies++;
        prior_reply = dut.reply_level;
    end
    task automatic host_edge; @(posedge clk); #1; endtask
    task automatic sd_edge; @(posedge sdram_clk); #1; endtask
    task automatic quiet_reset(input int duration);
        int before_beats, before_done, before_starts, before_replies;
        hard = 1; valid = 0; req_ready = 0; rd_valid = 0; wr_ack = 0; phy_busy = 0;
        #(duration); hard = 0;
        before_beats = beats; before_done = finished; before_starts = starts; before_replies = replies;
        req_ready = 1;
        repeat (12) begin
            sd_edge();
            assert (!req_valid && !dut.reply_level && !done) else $fatal(1,"activity after reset, sequence %0d",sequence_id);
        end
        assert (beats == before_beats && starts == before_starts && finished == before_done &&
                replies == before_replies && initialized && idle) else $fatal(1,"phantom transaction after reset");
        req_ready = 0;
    endtask
    task automatic run_one(input bit wr, input int abort_at, input int stall, input bit cache_hit);
        int h0, p0, r0, f0;
        logic [31:0] expected_data;
        sequence_id++; h0=starts; p0=beats; r0=replies; f0=finished;
        write = wr; word_address = 19'((sequence_id*1597) & 'h7ffff);
        mask = 4'(1+(sequence_id%15)); wdata = 32'h517a91e3 ^ sequence_id;
        no_fill = 1;
        rd_data = {wdata-3,wdata-2,wdata-1,wdata};
        expected_data = rd_data[32*int'(word_address[3:2])+:32];
        if (cache_hit) begin
            demand_fill_word = word_address; demand_fill_data = rd_data; demand_fill = 1;
            host_edge(); demand_fill = 0;
        end
        valid = 1; host_edge(); valid = 0;
        // The host can replace every input before the SDRAM offer.
        {write, word_address, mask, wdata} = ~{write, word_address, mask, wdata};
        assert (starts==h0+1) else $fatal(1,"did not accept host request");
        if (abort_at==1) begin quiet_reset(13); aborted++; return; end
        host_edge();
        if (cache_hit) begin
            assert (done && rdata == expected_data);
        end else begin
            if (abort_at==2) begin quiet_reset(7); aborted++; return; end
            for (int i=0; i<10 && !dut.request_sync[0]; i++) sd_edge();
            assert (dut.request_sync[0]);
            if (abort_at==3) begin quiet_reset(3); aborted++; return; end
            for (int i=0; i<10 && !req_valid; i++) sd_edge();
            assert (req_valid);
            repeat (stall) begin sd_edge(); assert (req_valid && finished==f0 && beats==p0); end
            if (abort_at==4) begin quiet_reset(29); aborted++; return; end
            req_ready = 1; sd_edge();
            assert (beats==p0+1 && !req_valid);
            if (abort_at==5) begin quiet_reset(11); aborted++; return; end
            repeat (stall+1) begin sd_edge(); assert (!dut.reply_level && beats==p0+1 && finished==f0); end
            if (wr) begin
                phy_busy=1; wr_ack=1; sd_edge(); wr_ack=0;
                if (abort_at==6) begin quiet_reset(3); aborted++; return; end
                repeat (stall+1) begin sd_edge(); assert (!dut.reply_level && finished==f0); end
                phy_busy=0; sd_edge();
            end else begin rd_valid=1; sd_edge(); rd_valid=0; end
            assert (dut.reply_level);
            if (abort_at==7) begin quiet_reset(9); aborted++; return; end
            for (int i=0; i<16 && !done; i++) host_edge();
            assert (done && (wr || rdata==expected_data));
            if (abort_at==8) begin quiet_reset(21); aborted++; return; end
        end
        host_edge();
        if (abort_at==9) begin quiet_reset(7); aborted++; return; end
        for (int i=0; i<32 && !idle; i++) host_edge();
        repeat (4) sd_edge();
        assert (idle && !dut.reply_level && !req_valid && starts==h0+1 && finished==f0+1 &&
                beats==p0+int'(!cache_hit) && replies==r0+int'(!cache_hit)) else $fatal(1,"counts mismatch sequence %0d",sequence_id);
        req_ready=0; normal++;
    endtask
    initial begin
        #32; quiet_reset(39);
        for (int stall=0; stall<9; stall+=2) begin
            for (int wr=0; wr<2; wr++) begin
                for (int cut=0; cut<=9; cut++) begin
                    if (cut==6 && wr==0) continue;
                    run_one(bit'(wr),cut,stall,0);
                    // An independent transaction must complete after each cancellation.
                    run_one(bit'(!wr),0,stall,0);
                end
            end
            run_one(0,0,stall,1);
        end
        $display("PASS phase=%0d completed=%0d reset_cases=%0d host_starts=%0d physical_beats=%0d host_completions=%0d",phase,normal,aborted,starts,beats,finished);
        $finish;
    end
endmodule
