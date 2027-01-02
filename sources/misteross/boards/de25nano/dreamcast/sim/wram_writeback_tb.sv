`timescale 1ns/1ps
// Two real request owners share the SH7091 bus. The same cases also run
// against the scalar adapter; the lane-fault case records the AXI boundary.
module wram_writeback_tb;
    bit clk;
    always #5 clk = !clk;
    logic reset, cpu_valid, cpu_line, cpu_ready, cpu_rvalid, dma_valid, dma_ready, dma_rvalid;
    logic [31:0] cpu_addr, cpu_data, dma_addr, dma_data, sys_addr, sys_data;
    logic [3:0] cpu_mask, dma_mask, sys_mask;
    logic sys_valid, sys_line, sys_ready, sys_rvalid, sys_last;
    logic [31:0] sys_rdata;
    logic running, memory_reset, cpu_owner, cpu_bundle;
    logic [223:0] cpu_victim;
    logic [6:0] wram_events;
    logic cpu_store_ready, cpu_dcache_ready;
    always @(posedge clk)
        assert (cpu_ready == cpu_dcache_ready);
    always @(posedge clk) if (!reset && cpu_valid && |cpu_mask)
        assert (cpu_ready == cpu_store_ready);

    fes_sh7091_bus #(.POST_TA_SQ(1'b1)) arbiter (
        .mem_allow_read(1'b0), .cpu_line_intent(cpu_valid && cpu_line), .mem_held_line(), .mem_early(), .abort(1'b0), .sq_posted(), .sq_tap_index(), .sq_tap_data('0),
        .dma_line(1'b0), .mem_dma_line(),
        .clk, .reset(reset || memory_reset || !running), .cpu_valid, .cpu_nonlocal_valid(cpu_valid), .cpu_lock(1'b0), .cpu_sq(1'b0), .cpu_read_line(cpu_line), .cpu_line_store(&cpu_mask),
        .cpu_addr, .cpu_wdata(cpu_data), .cpu_rmask(4'hf), .cpu_wstrb(cpu_mask), .cpu_ready, .cpu_dcache_ready, .cpu_store_ready, .cpu_rvalid,
        .dma_valid, .dma_burst(1'b0), .dma_addr, .dma_wdata(dma_data), .dma_rmask(4'hf),
        .dma_wstrb(dma_mask), .dma_ready, .dma_rvalid, .mem_valid(sys_valid), .mem_lock(), .mem_sq(),
        .mem_read_line(sys_line), .mem_addr(sys_addr), .mem_rmask(), .mem_wstrb(sys_mask),
        .mem_wdata(sys_data), .mem_ready(sys_ready), .mem_post_ready(sys_ready), .mem_send_ready(sys_ready), .mem_rvalid(sys_rvalid), .mem_r_last(sys_last),
        .trace_cpu_owner(cpu_owner)
    );
    logic loader_valid, loader_write, loader_started, loader_ready, idle, fault;
    logic [24:2] loader_word;
    logic [31:0] loader_data, shared_rdata, host_address, host_writedata, host_readdata;
    logic [3:0] loader_mask;
    logic host_read, host_write, host_waitrequest, host_readdatavalid;
    logic probe_write;
    fes_dreamcast_loader boot_loader (
        .clk, .reset, .memory_reset, .memory_ready(1'b1), .memory_fault(fault), .memory_idle(idle),
        .host_address, .host_writedata, .host_byteenable(4'hf), .host_read, .host_write,
        .fb_control('0), .fb_size('0), .fb_address('0), .fb_field(1'b0),
        .host_waitrequest, .host_readdatavalid, .host_readdata, .running,
        .memory_valid(loader_valid), .memory_write(loader_write), .memory_word(loader_word),
        .memory_mask(loader_mask), .memory_wdata(loader_data), .memory_started(loader_started && !probe_write),
        .memory_done(loader_ready), .memory_rdata(shared_rdata)
    );
    // The real loader permits only reads here during play. Also exercise
    // arbitrary writes at its adapter port to check the ordering boundary.
    logic [24:2] probe_word;
    logic [31:0] probe_data;
    logic [24:0] awaddr, araddr;
    logic awvalid, awready, wvalid, wready, wlast, bvalid, bready, arvalid, rvalid, rready;
    logic [7:0] awlen;
    logic [31:0] wstrb;
    logic [255:0] wdata, rdata;
    logic [1:0] bresp, commits;
`ifndef FES_DC_WRAM_WRITE_GATHER
    assign commits = 0;
`endif
    bit row_request;
    logic row_read;
    wire unused_pending, unused_done, unused_unretired, unused_hint_taken, unused_hint_ar;
    wire [7:0] unused_arlen;
    wire [3:0] unused_mvc_bus;
    wire [255:0] unused_wram_prefix;
    wire [127:0] unused_wram_pixels;
    wire [1:0] unused_wram_source;
    wire [1:0] unused_pack_next, unused_pack_prefetch;
    fes_dreamcast_vram_axi adapter (
        .wram_prefix(unused_wram_prefix), .wram_pixels(unused_wram_pixels),
        .wram_source(unused_wram_source),
        .wram_line(unused_wram_prefix), .wram_overlay(9'd0), .wram_row_ready(wready),
        .mvc_bus(unused_mvc_bus), .row_inflight(), .row_retire(),
        .texture_offer(), .region_offer(), .region_line_tag(),
        .texture_select(1'b0), .hint_valid(1'b0), .hint_address('0), .bin_select(1'b0),
        .bin_pending(unused_pending), .bin_done(unused_done), .bin_unretired(unused_unretired),
        .hint_taken(unused_hint_taken), .hint_ar(unused_hint_ar), .axi_arlen(unused_arlen),
        .clk, .reset(reset || memory_reset), .memory_ready(1'b1), .valid(row_request), .write(row_request), .pvr_mem_pack_next(unused_pack_next), .pvr_mem_pack_prefetch(unused_pack_prefetch), .pvr_mem_pack_data('0), .pvr_mem_pack_mask('0), .framebuffer_write(row_request),
        .framebuffer_read(row_read), .framebuffer_read_beat(), .framebuffer_row_beat('0),
        .framebuffer_last_lane('0), .address('0), .mask('0), .wdata('0),
        .ready(), .fault, .rdata(shared_rdata), .read_line(), .region_snoop(), .region_snoop_line(),
`ifdef FES_DC_WRAM_WRITE_GATHER
        .trace_gather_b(commits),
`endif
        .sys_valid, .sys_ram(sys_addr[28:26]==3'b011), .sys_flash(1'b0), .sys_read_line(sys_line),
        .sys_held(1'b1), .sys_held_addr(sys_addr[23:0]),
        .sys_read_aligned(sys_mask == 0 && sys_addr[1:0] == 0 && (!sys_line || sys_addr[4:2] == 0)),
        .sys_narrow(1'b0), .sys_full(), .sys_payload(), .sys_pair(), .sys_first(), .sys_partner(), .sys_preview('0),
        .sys_bundle(cpu_owner && cpu_bundle), .sys_victim(cpu_victim),
        .sys_cpu_owner(cpu_owner), .trace_vram_read(), .trace_wram_events(wram_events), .trace_wram_phase(), .trace_wram_write(),
        .sys_address(sys_addr[23:0]), .sys_mask, .sys_wdata(sys_data), .sys_ready, .sys_line_done(), .sys_rvalid,
        .sys_r_last(sys_last), .sys_rdata, .wave_valid(1'b0), .wave_write(1'b0),
        .wave_word('0), .wave_mask('0), .wave_wdata('0), .wave_ready(), .wave_rdata(),
        .loader_valid(loader_valid || probe_write), .loader_write(loader_write || probe_write),
        .loader_word(probe_write ? probe_word : loader_word), .loader_mask,
        .loader_wdata(probe_write ? probe_data : loader_data),
        .loader_started, .loader_ready, .idle, .axi_awaddr(awaddr), .axi_araddr(araddr),
        .axi_awvalid(awvalid), .axi_arvalid(arvalid), .axi_wvalid(wvalid), .axi_awready(awready),
        .axi_arready(1'b1), .axi_wready(wready), .axi_awlen(awlen), .axi_wlast(wlast),
        .axi_wdata(wdata), .axi_wstrb(wstrb), .axi_bvalid(bvalid), .axi_rvalid(rvalid),
        .axi_rlast(1'b1), .axi_bresp(bresp), .axi_rresp(2'b00), .axi_rdata(rdata),
        .axi_bready(bready), .axi_rready(rready)
    );
`ifdef FES_DC_WRAM_WRITE_GATHER
    localparam bit GATHER = 1;
`else
    localparam bit GATHER = 0;
`endif
    localparam logic [31:0] CPU_LINE = 32'h8c12_3420, DMA_ALIAS = 32'haf12_3420;
    localparam logic [24:0] PHYS = {1'b1,CPU_LINE[23:0]};
    function automatic logic [31:0] original(int i); return 32'h1122_3300 + i; endfunction
    function automatic logic [31:0] victim(int i); return 32'hf0a0_c080 + 32'h0102_0304 * i; endfunction

    logic [7:0][31:0] backing;
    int tick, handshakes, write_replies, full_writes, bad_lane, reject_mode, b_delay, loader_grants;
    logic [1:0] injected_response;
    int observed_full, observed_prefix;
    logic recorded_error;
    always @(posedge clk) begin
        if (reset) begin observed_full <= 0; observed_prefix <= 0; recorded_error <= 0; end
        else begin
            if (wram_events[6] && bvalid && bready && bresp!=0) recorded_error <= 1;
            if (commits[1]) observed_full <= observed_full+1;
            if (commits[0]) observed_prefix <= observed_prefix+1;
            if (|commits) assert(bready && bvalid && bresp == 0);
        end
    end
    logic aw_seen, w_seen;
    logic [31:0] held_mask;
    logic [255:0] held_data;
    assign awready = !aw_seen && !bvalid && b_delay==0 && tick%5==1;
    assign wready = !w_seen && !bvalid && b_delay==0 && tick%7==3;
    property hold_aw; @(posedge clk) disable iff (reset)
        awvalid && !awready |=> awvalid && $stable({awaddr,awlen}); endproperty
    property hold_w; @(posedge clk) disable iff (reset)
        wvalid && !wready |=> wvalid && $stable({wdata,wstrb,wlast}); endproperty
    assert property (hold_aw);
    assert property (hold_w);
    always @(posedge clk) begin
        if (reset) begin
            tick <= 0; aw_seen <= 0; w_seen <= 0; b_delay <= 0; bvalid <= 0;
            rvalid <= 0; handshakes <= 0; write_replies <= 0; full_writes <= 0; loader_grants <= 0;
            for (int i=0;i<8;i++) backing[i] <= original(i);
        end else begin
            tick <= tick+1;
            if (loader_started) loader_grants <= loader_grants+1;
            if (arvalid) begin
                assert (araddr == PHYS && !rvalid);
                rdata <= backing;
                rvalid <= 1;
            end else if (rready && rvalid) rvalid <= 0;
            if (awvalid && awready) begin
                assert(awaddr == PHYS && awlen == 0);
                aw_seen <= 1;
            end
            if (wvalid && wready) begin
                assert(wlast && wstrb != 0);
                held_mask <= wstrb;
                held_data <= wdata;
                w_seen <= 1;
            end
            if (aw_seen && w_seen) begin
                logic bad;
                bad = bad_lane>=0 && |(held_mask & (32'hf << (4*bad_lane)));
                bresp <= bad ? injected_response : 0;
                for (int byte_index=0;byte_index<32;byte_index++)
                    if (held_mask[byte_index] && !(bad && (reject_mode==1 ||
                            (reject_mode==2 && byte_index/4==bad_lane))))
                        backing[byte_index/4][(byte_index%4)*8+:8] <= held_data[byte_index*8+:8];
                aw_seen <= 0; w_seen <= 0; b_delay <= 4;
                handshakes <= handshakes+1;
                if (&held_mask) full_writes <= full_writes+1;
            end
            if (b_delay>0) begin
                b_delay <= b_delay-1;
                if (b_delay==1) bvalid <= 1;
            end
            if (bready && bvalid) begin
                bvalid <= 0;
                write_replies <= write_replies+1;
            end
        end
    end
    localparam logic [31:0] START = 32'h52554e21, STOP = 32'h53544f50;
    task automatic command(logic [31:0] value);
        @(negedge clk); host_address=8; host_writedata=value; host_write=1;
        do @(posedge clk); while (host_waitrequest);
        @(negedge clk); host_write=0;
    endtask
    task automatic read_host(logic [31:0] address, logic [31:0] expected);
        @(negedge clk); host_address=address; host_read=1;
        do @(posedge clk); while (host_waitrequest);
        @(negedge clk); host_read=0;
        assert(host_readdatavalid && host_readdata==expected)
            else $fatal(1,"loader address %x saw %x expected %x",address,host_readdata,expected);
    endtask
    task automatic fresh;
        @(negedge clk); reset=1; bad_lane=-1; reject_mode=0; injected_response=0;
        cpu_valid=0; dma_valid=0; probe_write=0; cpu_line=0; cpu_bundle=0;
        for (int n=0;n<7;n++) cpu_victim[32*n+:32]=victim(n);
        memory_reset=0; host_read=0; host_write=0;
        repeat(3) @(negedge clk);
        reset=0;
        command(START);
        assert(running);
    endtask
    task automatic put_cpu(int lane, bit eligible=1);
        @(negedge clk);
        cpu_addr=CPU_LINE+4*lane; cpu_data=victim(lane); cpu_mask=4'hf;
        cpu_line=eligible; cpu_valid=1;
        do @(posedge clk); while (!cpu_ready);
        @(negedge clk); cpu_valid=0; cpu_line=0;
    endtask
    task automatic observe(bit loader, bit write_word, int lane, logic [31:0] value);
        @(negedge clk);
        if (loader && !write_word) read_host(32'(PHYS)+4*lane,value);
        else if (loader) begin
            probe_write=1; probe_data=value; probe_word=PHYS[24:2]+23'(lane);
            do @(posedge clk); while (!loader_ready);
            @(negedge clk); probe_write=0;
        end else begin
            dma_valid=1; dma_addr=DMA_ALIAS+4*lane; dma_data=value; dma_mask=write_word ? 4'hf : 0;
            do @(posedge clk); while (!dma_ready);
            @(negedge clk); dma_valid=0;
            if (!write_word) begin
                do @(posedge clk); while (!dma_rvalid);
                assert(sys_rdata==value) else $fatal(1,"DMA lane %0d saw %x expected %x",lane,sys_rdata,value);
            end
        end
    endtask
    // Keep the failed word offered and DMA waiting. A fault must neither
    // complete the eviction nor grant another request to the SH7091.
    task automatic fail_word(int lane, bit bundle=0);
        @(negedge clk);
        cpu_addr=CPU_LINE+4*lane; cpu_data=victim(lane); cpu_mask=4'hf;
        cpu_line=1; cpu_valid=1; cpu_bundle=bundle;
        wait (bready);
        @(negedge clk); dma_valid=1; dma_addr=DMA_ALIAS; dma_mask=0;
        do begin
            @(posedge clk);
            assert(!cpu_ready && !dma_ready && !dma_rvalid)
                else $fatal(1,"failed writeback acknowledged at lane %0d",lane);
        end while (!fault);
        repeat(45) begin
            @(posedge clk);
            assert(!cpu_ready && !dma_ready && !dma_rvalid && !awvalid && !wvalid && !arvalid);
        end
        assert(recorded_error && idle);
    endtask
    task automatic check_stop;
        read_host(4,7);
        read_host(32'(PHYS),'1);
        command(STOP);
        read_host(4,5);
        command(START);
        read_host(4,5);
        assert(!running && fault && idle);
        cpu_valid=0; dma_valid=0; bad_lane=-1; cpu_bundle=0; cpu_line=0;
        memory_reset=1;
        repeat(3) @(negedge clk);
        memory_reset=0;
        read_host(4,1);
        read_host(32'(PHYS),backing[0]);
        command(START);
        read_host(4,3);
        observe(0,0,0,backing[0]);
    endtask
    initial begin
        fresh();
        for (int i=0;i<8;i++) put_cpu(i);
        assert(!fault && handshakes==(GATHER?1:8) && write_replies==handshakes && full_writes==int'(GATHER));
        for (int i=0;i<8;i++) assert(backing[i]==victim(i));
        assert(observed_full==int'(GATHER) && observed_prefix==0);
        $display("isolated transactions=%0d full-beats=%0d", handshakes, full_writes);
        // A capacity victim arrives with all seven preceding lanes.
        // Hold both owners against a delayed B. Only the successful
        // response releases the CPU and the alias observer behind it.
        if (GATHER) begin
            fresh();
            @(negedge clk);
            cpu_addr=CPU_LINE+28; cpu_data=victim(7); cpu_mask=15;
            cpu_valid=1; cpu_line=1; cpu_bundle=1;
            wait (bready);
            @(negedge clk); dma_valid=1; dma_addr=DMA_ALIAS; dma_mask=0;
            do begin
                @(posedge clk);
                assert(!cpu_ready && !dma_ready && !arvalid && !dma_rvalid);
            end while (!(bready && bvalid));
            @(posedge clk);
            assert(cpu_ready && !dma_ready && write_replies==1 && full_writes==1 && observed_full==1);
            @(negedge clk); cpu_valid=0; cpu_line=0; cpu_bundle=0;
            do @(posedge clk); while (!dma_ready);
            @(negedge clk); dma_valid=0;
            do @(posedge clk); while (!dma_rvalid);
            assert(sys_rdata==victim(0) && !fault);
            for (int n=0;n<8;n++) assert(backing[n]==victim(n));
            for(int mode=0;mode<3;mode++) begin
                for(int response=1;response<=3;response++) begin
                    for(int lane=0;lane<8;lane++) begin
                        fresh(); bad_lane=lane; reject_mode=mode; injected_response=2'(response);
                        fail_word(7,1);
                        assert(fault && handshakes==1 && full_writes==1 && write_replies==1 && observed_full==0);
                        for (int n=0;n<8;n++)
                            assert(backing[n]==((mode==1 || (mode==2 && n==lane)) ? original(n) : victim(n)));
                    end
                end
            end
            check_stop();
            $display("PASS bundled victim, ordered alias read and 72 full-line B errors");
        end
        // The row port is synchronous. Do not fetch a beat while the AXI
        // port still belongs to the interrupted victim, even for one cycle.
        if (GATHER) begin
            for (int cut=1;cut<8;cut++) begin
                fresh();
                for (int n=0;n<cut;n++) put_cpu(n);
                // PVR and WRAM can overlap while a victim is still gathering.
                // Present the row on the exact edge the adapter takes the
                // timed-out prefix, then require exclusive access through B.
                wait (adapter.drain_prefix);
                @(negedge clk);
                row_request=1;
                do begin
                    @(posedge clk);
                    assert(!row_read) else $fatal(1,"early row read at prefix %0d",cut);
                end while (!(bready && bvalid));
                do @(posedge clk); while (!row_read);
                assert(write_replies==1 && observed_prefix==1);
                for (int n=0;n<8;n++) assert(backing[n]==(n<cut?victim(n):original(n)));
                @(negedge clk); row_request=0;
            end
        end
        for (int reader=0;reader<2;reader++) begin
            for (int cut=1;cut<8;cut++) begin
                fresh();
                for (int n=0;n<cut;n++) put_cpu(n);
                for (int n=0;n<8;n++) observe(reader!=0,0,n,n<cut?victim(n):original(n));
                observe(reader!=0,1,0,32'hd00d_dead);
                observe(reader!=0,1,cut,32'hcafebabe);
                for (int n=cut;n<8;n++) put_cpu(n);
                for (int n=0;n<8;n++) assert(backing[n]==(n==0?32'hd00d_dead:victim(n)));
                assert(observed_full==0 && observed_prefix==int'(GATHER));
                assert(!fault && loader_grants==(reader!=0?10:0));
            end
        end
        $display("DMA and loader mixed-line reads and ordered writes passed all 14 interleavings");
        fresh();
        for (int i=0;i<3;i++) put_cpu(i);
        repeat(65) @(negedge clk);
        assert(idle && !fault && write_replies>0);
        for(int i=0;i<8;i++) assert(backing[i]==(i<3?victim(i):original(i)));
        fresh();
        for(int i=0;i<8;i++) put_cpu(i,0);
        assert(handshakes==8 && full_writes==0);
        for(int mode=0;mode<3;mode++) begin
            for(int response=1;response<4;response++) begin
                for(int lane=0;lane<8;lane++) begin
                    logic [7:0] changed;
                    fresh(); bad_lane=lane; reject_mode=mode; injected_response=2'(response);
                    if (GATHER) begin
                        for(int i=0;i<7;i++) put_cpu(i);
                        fail_word(7);
                    end else begin
                        for(int i=0;i<8;i++) put_cpu(i);
                    end
                    assert(fault && handshakes==(GATHER?1:8) && write_replies==handshakes);
                    for(int i=0;i<8;i++) changed[i]=backing[i]==victim(i);
                    assert(changed==(mode==0?8'hff:(GATHER && mode==1)?8'h00:~(8'b1<<lane)));
                    $display("error mode=%0d resp=%0d lane=%0d changed=%02x fault=%b",mode,response,lane,changed,fault);
                end
            end
        end
        if (GATHER) begin
            check_stop();
            for(int response=1;response<=3;response++) begin
                for(int cut=1;cut<8;cut++) begin
                    for(int lane=cut;lane<8;lane++) begin
                        fresh();
                        for(int i=0;i<cut;i++) put_cpu(i);
                        observe(0,0,cut-1,victim(cut-1));
                        for(int i=cut;i<lane;i++) put_cpu(i);
                        bad_lane=lane; reject_mode=1; injected_response=2'(response);
                        fail_word(lane);
                        assert(observed_prefix==1 && observed_full==0);
                        assert(handshakes==2+lane-cut && write_replies==handshakes);
                        for(int i=0;i<8;i++) assert(backing[i]==(i<lane?victim(i):original(i)));
                    end
                end
            end
            check_stop();
            for(int response=1;response<=3;response++) begin
                for(int cut=1;cut<8;cut++) begin
                    fresh();
                    for(int i=0;i<cut;i++) put_cpu(i);
                    bad_lane=cut-1; reject_mode=1; injected_response=2'(response);
                    @(negedge clk);
                    dma_valid=1; dma_addr=DMA_ALIAS; dma_mask=0;
                    do begin @(posedge clk); assert(!dma_ready && !dma_rvalid); end while (!fault);
                    repeat(45) begin @(posedge clk); assert(!dma_ready && !dma_rvalid && !awvalid && !wvalid && !arvalid); end
                    assert(handshakes==1 && write_replies==1 && recorded_error && idle);
                    assert(observed_prefix==0 && observed_full==0);
                end
            end
            check_stop();
            // A live loader read forces a drain. Even an ambiguous response
            // that changed RAM must not return any bytes to this reader.
            fresh();
            for(int i=0;i<3;i++) put_cpu(i);
            bad_lane=1; reject_mode=0; injected_response=2;
            read_host(32'(PHYS),'1);
            assert(fault && recorded_error && backing[0]==victim(0) && loader_grants==1);
            check_stop();
            fresh();
            bad_lane=3; reject_mode=1; injected_response=2;
            for(int i=0;i<8;i++) put_cpu(i,0);
            assert(fault && handshakes==8 && write_replies==8 && !adapter.gather_failed);
            $display("Passed 72 full, 84 split-tail and 21 prefix faults, pending loader read, Stop/reset and scalar control");
        end
        $display("PASS writeback adapter gather=%d",GATHER);
        $finish;
    end
    initial begin #2000000; $fatal(1,"writeback adapter timeout"); end
endmodule
