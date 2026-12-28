module aica_wave_lookahead_tb;
    bit clk, sdram_clk, reset=1, audio_reset, sample_begin;
    bit dsp_program, hold_replies, manual_reply;
    always #5 clk=~clk;
    always #10 sdram_clk=~sdram_clk;
    logic [63:0] wanted=0;
    bit cfg_write,cfg_sa_low,dsp_cfg_we;
    logic [5:0] cfg_slot;
    logic [15:0] cfg_value;
    logic [2:0] dsp_cfg_bank;
    logic [8:0] dsp_cfg_addr;
    logic [31:0] dsp_cfg_data;
    bit demand, snoop;
    logic [20:2] demand_word;
    wire hit, waiting;
    wire [31:0] data;
    wire phy_valid;
    logic read_pending,read_valid;
    wire [31:0] issue_count;
    always @(posedge sdram_clk) begin
        if(reset)begin read_pending<=0;read_valid<=0;end
        else if (!hold_replies) begin read_pending<=phy_valid;read_valid<=read_pending;end
    end
    fes_aica_wave_lookahead dut(.clk,.sdram_clk,.audio_reset,.transport_reset(reset),.transport_reset_sd(reset),.sample_begin,
      .wanted,.playing('0),.cfg_write,.cfg_slot,.cfg_sa_low,.cfg_mask(2'b11),.cfg_value,
      .save(1'b0),.save_slot('0),.save_position('0),.save_held_key(1'b0),
      .local_want(1'b0),.local_hit(),.want(demand),.dsp_want(1'b0),.dsp_idle(1'b1),.dsp_program,.dsp_cfg_we,.dsp_cfg_bank,.dsp_cfg_addr,.dsp_cfg_data,
      .dsp_pc('0),.rbase(20'h00800),.rlength(16'hffff),.rdec(16'd0),.demand_slot('0),
      .cached_write(1'b0),.cached_invalidate(1'b0),.cached_word('0),.demand_word,
      .group_accept(1'b0),.group_retire(1'b0),.group_accept_line('0),.group_retire_line('0),
      .committed_write(snoop),.committed_word(19'h400),.hit(hit),.waiting(waiting),.data(data),.demand_fill_data(),
      .legacy_valid(1'b0),.legacy_write(1'b0),.legacy_addr('0),.legacy_wdata('0),.legacy_be('0),
      .legacy_ready(),.legacy_rd_valid(),.legacy_rd_data(),
      .phy_valid(phy_valid),.phy_write(),.phy_addr(),.phy_wdata(),.phy_be(),
      .phy_ready(1'b1),.phy_rd_valid(hold_replies ? manual_reply : read_valid),.phy_rd_data(128'h1),.phy_wr_ack(1'b0),.phy_busy(1'b0),
      .quiescent(),.issue_count(issue_count),.hit_count(),.snoop_count());
    task automatic dsp(input [2:0] b,input [8:0] a,input [31:0] value);
        @(negedge clk);dsp_cfg_we=1;dsp_cfg_bank=b;dsp_cfg_addr=a;dsp_cfg_data=value;
        @(negedge clk);dsp_cfg_we=0;
    endtask
    task automatic voice(input [5:0] slot,input bit low,input [15:0] value);
        @(negedge clk);cfg_write=1;cfg_slot=slot;cfg_sa_low=low;cfg_value=value;
        @(negedge clk);cfg_write=0;
    endtask
    task automatic begin_sample(input [63:0] keys);
        @(negedge clk);wanted=keys;sample_begin=1;
        @(negedge clk);sample_begin=0;
    endtask

    task automatic check_scanner_resets;
        // Hold one real PHY response until after audio reset.
        hold_replies=1;
        voice(0,0,0); voice(0,1,16'h2000);
        voice(1,0,0); voice(1,1,16'h2040);
        begin_sample(1);
        wait(issue_count==1);
        @(negedge clk);
        assert(dut.scanning && dut.busy!=0 && dut.outstanding==1)
            else $fatal(1,"expected an active scan with one pending read");
        audio_reset=1; sample_begin=1; wanted=2;
        @(negedge clk);
        assert(!dut.scanning && !dut.present && !dut.submit && dut.outstanding==1 &&
               dut.busy!=0 && dut.poison==dut.busy && dut.frame_live==1)
            else $fatal(1,"audio reset must stop scanning, preserve the snapshot and poison the pending read");
        sample_begin=0; audio_reset=0;
        repeat (5) @(negedge clk);
        assert(!dut.scanning && !dut.present && dut.outstanding==1);
        @(negedge sdram_clk); manual_reply=1;
        @(negedge sdram_clk); manual_reply=0;
        wait(dut.outstanding==0);
        @(negedge clk);
        assert(!dut.scanning && dut.busy==0 && dut.valid==0 && dut.frame_live==1)
            else $fatal(1,"audio-reset response must drain without becoming valid");

        // A transport reset instead flushes both FIFO domains.
        begin_sample(2);
        wait(issue_count==2);
        @(negedge clk);
        assert(dut.scanning && dut.busy!=0 && dut.outstanding==1 && dut.frame_live==2);
        reset=1; sample_begin=1; wanted=1;
        repeat (3) @(negedge sdram_clk);
        assert(!dut.scanning && !dut.present && !dut.submit && dut.busy==0 &&
               dut.outstanding==0 && dut.credits==0 && dut.frame_live==2)
            else $fatal(1,"transport reset must stop scanning and flush pending work");
        @(negedge clk);
        reset=0; sample_begin=0; hold_replies=0;
        repeat (8) @(negedge clk);
        assert(!dut.scanning && !dut.present && issue_count==0 && dut.frame_live==2);
        begin_sample(0);
        assert(dut.scanning && dut.frame_live==0 && issue_count==0)
            else $fatal(1,"fresh sample did not restart scanning after reset");
        wait(!dut.scanning && !dut.present);
        $display("PASS active scan audio reset poison/drain, transport flush and fresh capture");
    endtask

    initial begin
        repeat (5) @(negedge sdram_clk);
        reset=0;
        check_scanner_resets();
        dsp_program=1;
        dsp(0,9'd6,32'h2000); // descriptor 1 reads ring line 0x100
        dsp(0,9'd7,32'h0000);
        dsp(2,9'd0,32'd0);
        for (int i=0;i<8;i++) begin
            voice(6'(i),0,16'd0);
            voice(6'(i),1,16'h2000+16'(32*i));
        end
        begin_sample(0);
        wait (issue_count==1 && dut.valid[0] && !dut.ring_prefetch.ring_scan);
        @(negedge clk);
        demand_word=19'h400;
        demand=1;
        #1;
        assert(waiting && !hit) else $fatal(1,"cached demand skipped its data-read cycle");
        @(posedge clk); #1;
        assert(hit && data==32'h1) else $fatal(1,"cached demand hit/data timing");

        // Arm an independent second ring descriptor, then require a fresh
        // voice submission and cached ring skip on the same scan cycle.
        dsp(0,9'd14,32'h2000);
        dsp(0,9'd15,32'h0200);
        dsp(2,9'd1,32'd32);
        begin_sample(64'hff);
        while (!(dut.ring_present && dut.ring_skip && dut.present &&
                 dut.scanning && !dut.voice_found && dut.submit)) @(negedge clk);
        assert(dut.ring_prefetch.ring_pc==2 && dut.ring_line==17'h100 && waiting)
            else $fatal(1,"unexpected concurrent ring descriptor");
        snoop=1;
        #1;
        assert(dut.submit && dut.ring_skip && !hit && !waiting)
            else $fatal(1,"snoop did not mask demand independently of both scanners");
        @(posedge clk); #1;
        assert(dut.ring_prefetch.ring_pc==3 && !dut.ring_present && !dut.valid[0])
            else $fatal(1,"snoop/scan edge did not advance ring and invalidate cached data");
        $display("PASS concurrent voice submit, ring skip and demand snoop");
        @(negedge clk);
        snoop=0;
        demand=0;
        wait(dut.ring_submit && dut.ring_line==17'h104);

        // Duplicate tags are normally rejected by the allocator. Deposit
        // artificial state between edges to exercise the exact read-index
        // guard without claiming duplicates are reachable through the PHY.
        @(negedge clk);
        dut.line_tag[0]=17'h100;
        dut.line_tag[1]=17'h100;
        dut.valid=16'h0002;
        dut.read_index=0;
        dut.read_tag=17'h100;
        dut.read_valid=1;
        demand=1;
        #1;
        assert(waiting && dut.lookup_index==1 && !hit)
            else $fatal(1,"duplicate tag in another slot supplied stale selected read data");
        dut.read_index=1;
        #1;
        assert(hit) else $fatal(1,"valid selected duplicate tag did not supply the read");
        dut.valid=16'h0003;
        dut.read_index=0;
        #1;
        assert(hit && dut.lookup_index==1)
            else $fatal(1,"read index was confused with highest-priority duplicate");
        $display("PASS lookahead selected-slot guard and concurrent voice/ring/snoop");
        $finish;
    end
    initial begin #20000; $fatal(1,"lookahead regression watchdog"); end
endmodule
