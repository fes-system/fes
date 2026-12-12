module gapc_join_tb;
    bit cpu_clk,holly_clk;
    initial forever begin
        #2.5ns;
        cpu_clk=1;
        holly_clk=!holly_clk;
        #2.5ns;
        cpu_clk=0;
    end
    bit reset=1,phase,sampled;
    wire cpu_bus_edge=sampled==phase;
    logic [31:0] holly_tick;
    always @(posedge holly_clk) begin
        phase<=!phase;
        holly_tick<=reset ? 0 : holly_tick+1;
    end
    always @(posedge cpu_clk) sampled<=phase;

    bit accepted_start,raster_begin,raster_end,writer_done,select_trace;
    bit wram_bad,wram_write,sq_offer,sq_push,sq_bridge_ack;
    logic [7:0] selected_index,trace_index;
    logic [31:0] trace_value;
    logic [6:0] cpu_roles;
    logic [6:0] cpu_wram;
    logic [3:0] cpu_detail;
    logic [1:0] cpu_data_wait,cpu_ifill;
    logic [9:0] wram_context;
    logic [2:0] wram_phase;
    logic [3:0] wram_tag;
    bit cpu_abort;
    bit [2:0] pvr_soft_reset;
    logic abort;
    gapc_abort_role reset_role(.*);
    bit sq_probe_active,sq_probe_ta;
    logic [2:0] sq_probe_region;
    logic [6:0] sq_probe_roles;
    gapc_cpu_roles sq_cpu_role(.core_reset(reset),.commit(1'b0),.asleep(1'b0),
        .fp_pending(1'b0),.sq_pending(sq_probe_ta),.fetch_wait(1'b0),
        .cpu_bus_active(sq_probe_active),.bus_fetch(1'b0),.bus_sq(1'b1),
        .mem_region(sq_probe_region),.take_interrupt(1'b0),.nmi_ready(1'b0),
        .raw_roles(sq_probe_roles),.irq_take(),.sleep_exit());
    logic [31:0] retired_pc,commit_pc;
    // Match the SH-4, including stale PC on non-COMMIT edges.
    always_ff @(posedge cpu_clk)
        if (cpu_roles[6]) retired_pc<=commit_pc;
    // Exercise the real enabled-source selector separately from the
    // injected post-INTC pulses that drive the joined packet below.
    bit [21:0] pending_normal;
    bit [2:0] pending_levels;
    wire root_in, root_other;
    gapc_root_roles root_sources(
        .clk(holly_clk),.reset(1'b0),
        .normal_status(pending_normal),.normal_mask('{22'h18,22'h08,22'h10}),
        .external_level('0),.external_mask('{default:'0}),
        .error_status('0),.error_mask('{default:'0}),.irq_pending(pending_levels),
        .clear_normal(1'b0),.vblank_wdata('0),
        .source_vblank(root_in),.source_other(root_other),.w1c());
    initial begin
        pending_normal='h10; pending_levels=1;
        pause_bus(); assert(!root_in && root_other); // OUT alone
        pending_normal='h18;
        pause_bus(); assert(root_in && root_other); // both at the same level
        pending_levels=3;
        pause_bus(); assert(root_in && !root_other); // OUT masked at selected level
        pending_levels=7;
        pause_bus(); assert(!root_in && root_other); // higher priority OUT
    end

    bit [3:0] holly_events;
    bit irq_take, vblank, other;
    localparam int BAND=6;
    localparam int PACKET_READY=1300;
    fes_dreamcast_gap_related #(.JOIN_BAND_CYCLES(BAND),.MAX_CYCLES(64)) dut(
        .sleep_exit(1'b0),.*
    );
    always_ff @(posedge holly_clk) begin
        if (reset) trace_index<=0;
        else if (select_trace) trace_index<=selected_index;
    end

    task automatic pause_bus;
        @(negedge holly_clk);
        #1ps;
    endtask
    task automatic read_slot(input logic [7:0] n);
        selected_index=n;
        select_trace=1;
        pause_bus();
        select_trace=0;
    endtask
    task automatic health_word(input logic [31:0] expected_word);
        read_slot(8'h8d);
        assert(trace_value==expected_word) else $fatal(1,"health word %h expected %h",trace_value,expected_word);
    endtask
    task automatic check_health(
        input logic [15:0] writers, marker, axi, sq, histogram,
        input logic [31:0] pairs, completed,
        input logic [15:0] epoch=1
    );
        read_slot(8'h8c);
        assert(trace_value=={16'h4744,epoch});
        health_word({marker,writers});
        health_word({sq,axi});
        health_word({16'b0,histogram});
        health_word(pairs);
        health_word(completed);
    endtask
    task automatic read_axi(input logic [15:0] arm,ordinal, input logic [31:0] failure);
        read_slot(8'h8c);
        repeat(5) read_slot(8'h8d);
        health_word(32'h47415831);
        health_word({arm,ordinal});
        health_word(failure);
        health_word(0); // bounded even if a caller reads past the extended stream
    endtask
    task automatic rearm_axi(input logic [15:0] new_arm);
        read_slot(8'h8c);
        repeat(8) read_slot(8'h8d);
        read_slot(8'hb3); assert(trace_value==0);
        repeat(2) pause_bus();
        read_axi(new_arm,0,0);
    endtask
    task automatic next_start;
        accepted_start=1; pause_bus(); accepted_start=0;
        repeat(4) pause_bus();
    endtask
    task automatic preceding_raster(input bit first, input bit reset_ta);
        if (first) begin
            accepted_start=1;
            pause_bus();
            accepted_start=0;
        end
        raster_begin=1; pause_bus(); raster_begin=0;
        if (reset_ta) begin
            pvr_soft_reset=3'b001; pause_bus(); pvr_soft_reset=0;
        end
        raster_end=1; pause_bus(); raster_end=0;
    endtask

    int expected[252], slots;
    task automatic expect_slot(input int bucket, input logic [1:0] wait_phase, input int pc_bin);
        int band;
        band=slots>=2*BAND ? 2 : slots>=BAND ? 1 : 0;
        expected[64*band+bucket]++;
        expected[192+16*band+(bucket==54 ? int'(wait_phase) : bucket==0 ? pc_bin : 3)]++;
        expected[240+4*band+int'(cpu_ifill)]++;
        slots++;
    endtask
    task automatic sample_pair(
        input logic [2:0] phy,
        input logic [3:0] tag,
        input logic [6:0] cpu,
        input logic [6:0] first_role, second_role,
        input int first_bin,second_bin,
        input logic [3:0] first_detail=0,second_detail=0,
        input bit drop_sq_offer_inside_pair=0,
        input logic [1:0] first_wait=0,second_wait=0,
        input logic [1:0] first_fill=0,second_fill=0,
        input logic [31:0] first_pc=0,second_pc=0,
        input int first_pc_bin=12,second_pc_bin=12
    );
        wram_phase=phy; wram_tag=tag; cpu_wram=cpu; cpu_roles=first_role;
        cpu_detail=first_detail;
        cpu_data_wait=first_wait;
        cpu_ifill=first_fill;
        commit_pc=first_pc;
        expect_slot(first_bin,first_wait,first_pc_bin);
        @(posedge holly_clk);
        @(negedge cpu_clk);
        #1ps;
        // The second CPU edge must use the previous physical sample, not
        // today's 100 MHz combinational wires. Its CPU role remains live.
        wram_phase=5; wram_tag=0; cpu_roles=second_role;
        cpu_detail=second_detail;
        if (drop_sq_offer_inside_pair) sq_offer=0;
        cpu_data_wait=second_wait;
        cpu_ifill=second_fill;
        commit_pc=second_pc;
        expect_slot(second_bin,second_wait,second_pc_bin);
        pause_bus();
        writer_done=0;
    endtask

    task automatic pc_pair(input logic [31:0] a,b, input int x,y);
        sample_pair(0,0,0,7'h40,7'h40,0,0,0,0,0,0,0,0,0,a,b,x,y);
    endtask

    initial begin
        repeat(6) pause_bus();
        reset=0;
        preceding_raster(1,0);
        writer_done=1; sq_offer=1;
        // DONE shared edge is FSRRA even with an overlapping owned AR/R.
        // The intervening edge still counts AR/R on the same adapter token.
        // The SQ offer falls between CPU edges, after the shared sample.
        sample_pair(4,4'ha,7'h0a,7'h14,7'h04,32,16,0,9,1,0,0,1,0);
        sample_pair(0,0,0,0,0,54,54,6,6,0,1,2); // refill handoff then setup in band 0
        // The stock game asserts TA-only SOFTRESET to build the next list.
        pvr_soft_reset=3'b001;
        sample_pair(6,4'ha,7'h0a,7'h04,7'h40,17,6,0,2,0,0,0,0,2); // entry and completion at end of band
        pvr_soft_reset=0;
        sample_pair(7,4'ha,7'h1a,7'h04,7'h04,18,18,0,0,0,0,0,1,0); // start on band boundary
        sample_pair(0,0,0,0,0,54,54,6,6,0,0,1,0,3); // data handoff and cancelled I-fill
        sample_pair(0,4'h0,7'h1a,7'h04,7'h04,19,19); // CPU tail without active adapter
        sample_pair(3,4'hb,7'h0b,7'h04,7'h04,23,23); // victim AW/W service
        sample_pair(4,4'hb,7'h0b,7'h04,7'h04,24,24); // victim B
        sample_pair(4,4'h9,7'h29,7'h01,7'h00,10,31); // I-cache or decode on different CPU slots
        sample_pair(0,4'h0,7'h0a,7'h04,7'h04,13,13); // no qualified AXI owner
        sample_pair(4,4'hc,7'h0c,7'h04,7'h04,29,29); // ordinary store, not a victim
        sample_pair(0,0,0,7'h10,7'h00,33,54,1,6,0,1,2); // FTRV wins, then setup in band 2
        sample_pair(0,0,0,7'h02,0,4,54,6,6,0,1,0); // PIO wins over a local wait, then cache return
        sample_pair(0,0,0,7'h50,7'h40,2,0,1,0,0,0,0,1,0); // body then outside, fill spans START

        // The START edge is excluded, even when its sampled token is bad.
        accepted_start=1; wram_phase=4; wram_tag=4'h2; cpu_wram=7'h0a; cpu_roles=7'h14; cpu_detail=0; cpu_ifill=2;
        pause_bus();
        accepted_start=0; wram_phase=0; wram_tag=0; cpu_wram=0; cpu_roles=0; cpu_ifill=0;
        repeat(PACKET_READY) pause_bus();
        read_slot(8'hb0); assert(trace_value==32'h47504a32);
        read_slot(8'hb7); assert(trace_value==32'h56425431);
        check_health(1,0,0,0,0,1,1); // health does not consume this publication
        read_slot(8'hb1); assert(trace_value==1) else $fatal(1,"TA reset canceled the gap");
        read_slot(8'hb5); assert(trace_value==1); // writer request
        read_slot(8'hb6); assert(trace_value*2==32'(slots));
        read_slot(8'h8c); assert(trace_value==0);
        read_slot(8'h8d); assert(trace_value==2); // both slots use the DONE overlap sample
        read_slot(8'h8d); assert(trace_value==0);
        foreach (expected[i]) begin
            read_slot(8'h8d);
            assert(trace_value==32'(expected[i])) else $fatal(1,"joined slot %0d got %0d expected %0d",
                                                           i,trace_value,expected[i]);
        end
        repeat(6) begin read_slot(8'h8d); assert(trace_value==0); end
        read_slot(8'h8d); assert(trace_value==0); // overread cannot alias a legacy word
        read_slot(8'h8c); assert(trace_value==261);
        read_slot(8'hb2);

        // The original health reader stops after five words and cannot arm.
        check_health(1,0,0,0,0,1,1);
        read_slot(8'hb3); assert(trace_value==0);
        read_axi(0,0,0);
        rearm_axi(1);
        preceding_raster(0,0);
        writer_done=1;
        cpu_roles=7'h04; cpu_wram=7'h0a; wram_phase=4; wram_tag=4'ha;
        wram_context={3'd4,1'b1,6'b0}; // adapter is in READ_REPLY, owns a read
        pause_bus();
        writer_done=0;
        wram_tag=4'h2; // same type and phase, stale token in the actual gap
        pause_bus();
        wram_phase=0; cpu_roles=0; cpu_wram=0;
        pause_bus();
        accepted_start=1; pause_bus(); accepted_start=0;
        repeat(PACKET_READY) pause_bus();
        read_slot(8'hb1); assert(trace_value==0) else $fatal(1,"stale token was published");
        check_health(2,0,1,0,0,2,1);
        read_axi(1,1,32'ha002342a); // stale tag 2 vs a on a shared edge
        wram_context=0;

        // A TA-only reset during the preceding raster must not orphan its
        // later writer DONE either. Expect exactly six Holly clocks.
        preceding_raster(0,1);
        writer_done=1; pause_bus(); writer_done=0;
        repeat(5) pause_bus();
        accepted_start=1; pause_bus(); accepted_start=0;
        repeat(PACKET_READY) pause_bus();
        read_slot(8'hb1); assert(trace_value==2) else $fatal(1,"TA reset orphaned the writer");
        read_slot(8'hb5); assert(trace_value==3);
        read_slot(8'hb6); assert(trace_value==6);
        read_slot(8'hb2);
        check_health(3,0,1,0,0,3,2);

        for (int reset_kind=0; reset_kind<3; reset_kind++) begin
            preceding_raster(0,0);
            writer_done=1; pause_bus(); writer_done=0;
            cpu_abort=reset_kind==0;
            pvr_soft_reset=reset_kind==1 ? 3'b010 : reset_kind==2 ? 3'b100 : 3'b000;
            repeat(4) pause_bus(); // only the first cancellation counts
            cpu_abort=0;
            pvr_soft_reset=0;
            pause_bus();
            accepted_start=1; pause_bus(); accepted_start=0;
            repeat(PACKET_READY) pause_bus();
            read_slot(8'hb1); assert(trace_value==0) else $fatal(1,"true abort %0d was published",reset_kind);
        end
        check_health(6,3,1,0,0,3,2);

        writer_done=1; pause_bus(); writer_done=0; // no retired raster
        repeat(3) pause_bus();
        check_health(7,4,1,0,0,3,2);

        preceding_raster(1,0);
        writer_done=1; pause_bus(); writer_done=0;
        pause_bus();
        writer_done=1; pause_bus(); writer_done=0; // a rejected DONE also cancels the previous gap
        repeat(3) pause_bus();
        check_health(9,6,1,0,0,3,2);

        preceding_raster(1,0);
        // Simultaneous AXI and SQ failures on DONE count only the AXI cause.
        writer_done=1; wram_bad=1; sq_bridge_ack=1; pause_bus();
        writer_done=0; sq_bridge_ack=0;
        repeat(4) pause_bus();
        wram_bad=0;
        next_start();
        check_health(10,6,2,0,0,4,2);
        read_axi(1,1,32'ha002342a); // even another discarded gap cannot overwrite it

        preceding_raster(0,0);
        writer_done=1; pause_bus(); writer_done=0;
        sq_bridge_ack=1; pause_bus(); sq_bridge_ack=0; // owner ACK with no committed SQ
        pause_bus();
        next_start();
        check_health(11,6,2,1,0,5,2);

        rearm_axi(2);
        preceding_raster(0,0);
        writer_done=1; wram_phase=4; wram_tag=4'ha; cpu_wram=7'h0a; cpu_roles=7'h04;
        wram_context={3'd4,1'b1,6'b0};
        @(posedge holly_clk);
        @(negedge cpu_clk); #1ps;
        cpu_wram=7'h02; // only the second CPU slot carries the wrong token
        // Live adapter wires have moved on. None belongs to this CPU slot.
        wram_write=1; wram_phase=3; wram_tag=4'hb; wram_context={3'd1,1'b0,6'h20};
        pause_bus();
        writer_done=0; wram_phase=0; cpu_wram=0; cpu_roles=0; wram_write=0; wram_context=0;
        next_start();
        check_health(12,6,3,1,0,6,2);
        read_axi(2,3,32'ha00224a2);

        preceding_raster(0,0);
        writer_done=1; pause_bus(); writer_done=0;
        sq_offer=1; sq_push=1; pause_bus(); sq_offer=0; sq_push=0;
        sq_bridge_ack=1; pause_bus(); sq_bridge_ack=0; // legal SQ handoff
        repeat(42) pause_bus(); // histogram times out without a START
        next_start();
        check_health(13,6,3,1,1,7,2);

        // A new marker while a completed histogram is still being copied
        // is a recorder loss, not an ownership or marker failure.
        preceding_raster(0,0);
        writer_done=1; pause_bus(); writer_done=0;
        next_start();
        preceding_raster(0,0);
        writer_done=1; pause_bus(); writer_done=0;
        repeat(PACKET_READY) pause_bus();
        check_health(15,6,3,1,2,8,3);
        reset=1;
        repeat(6) pause_bus();
        reset=0;
        check_health(0,0,0,0,0,0,0,2);
        read_axi(0,0,0);
        rearm_axi(1);
        preceding_raster(1,0);
        writer_done=1; wram_bad=1; wram_context={3'd2,1'b1,6'h20}; wram_write=1;
        wram_tag=4'hc; // observer phase is zero, but B error/owner remains in the context
        pause_bus(); writer_done=0; wram_bad=0; wram_context=0; wram_write=0; wram_tag=0;
        repeat(3) pause_bus();
        cpu_abort=1; pause_bus(); cpu_abort=0; // the bridge still has an open tag
        repeat(3) pause_bus();
        check_health(1,0,1,0,0,0,0,2); // the discarded histogram isn't charged twice
        read_axi(1,1,32'hd400b8c0);

        // The same CPU SQ bus winner can target WRAM or the TA aperture.
        // Show that store phases close in the WRAM bins and don't absorb TA.
        reset=1; repeat(6) pause_bus(); reset=0;
        slots=0; foreach (expected[i]) expected[i]=0;
        sq_probe_region=3'b011; #1ps;
        assert(sq_probe_roles==0); // a deselected SQ does not own WRAM
        sq_probe_active=1; #1ps;
        assert(sq_probe_roles==7'h04);
        preceding_raster(1,0);
        writer_done=1;
        sample_pair(2,4'hc,7'h4c,sq_probe_roles,sq_probe_roles,27,27);
        sample_pair(3,4'hc,7'h4c,sq_probe_roles,sq_probe_roles,28,28);
        sample_pair(4,4'hc,7'h4c,sq_probe_roles,sq_probe_roles,29,29);
        sample_pair(6,4'hc,7'h4c,sq_probe_roles,sq_probe_roles,30,30);
        sample_pair(0,4'h0,7'h4c,sq_probe_roles,sq_probe_roles,26,26);
        sq_probe_region=3'b100; sq_probe_ta=1; #1ps;
        assert(sq_probe_roles==7'h08);
        sq_offer=1; sq_push=1;
        sample_pair(0,4'h0,7'h40,sq_probe_roles,sq_probe_roles,3,3);
        sq_offer=0; sq_push=0; sq_bridge_ack=1;
        sample_pair(0,4'h0,7'h40,sq_probe_roles,sq_probe_roles,3,3);
        sq_bridge_ack=0;
        wram_phase=0; cpu_roles=0; cpu_wram=0;
        next_start(); repeat(PACKET_READY) pause_bus();
        check_health(1,0,0,0,0,1,1,3);
        read_slot(8'hb1); assert(trace_value==3); // the lease does not restart on reset
        read_slot(8'hb6); assert(trace_value*2==32'(slots));
        read_slot(8'h8c); assert(trace_value==0);
        repeat(2) begin read_slot(8'h8d); assert(trace_value==0); end
        foreach (expected[i]) begin
            read_slot(8'h8d);
            assert(trace_value==32'(expected[i])) else
                $fatal(1,"WRAM SQ versus TA: bucket %0d got %0d expected %0d",i,trace_value,expected[i]);
        end
        read_slot(8'hb2);
        reset=1; repeat(6) pause_bus(); reset=0;
        slots=0; foreach (expected[i]) expected[i]=0;
        preceding_raster(1,0);
        writer_done=1;
        holly_events=1;
        pc_pair('h8c141b96,'h8c141c00,5,4); // DONE, inclusive delay slot
        holly_events=0;
        pc_pair('h8c141b94,'h8c141c02,12,12);
        pc_pair('h8c155ab0,'h8c155c9e,7,6);
        pc_pair('h8c155c9e,'h8c155aae,6,12); // same PC across the cut
        pc_pair('h8c155ca0,'h8c126df4,12,9);
        pc_pair('h8c1270ce,'h8c1418ae,8,11);
        pc_pair('h8c1419a4,'h8c1418ac,10,12);
        pc_pair('h8c1419a6,'h8c126df2,12,12);
        pc_pair('h8c1270d0,'hac141b96,12,12); // virtual alias stays outside the range
        // A second assertion replaces the first. Both CPU slots take an
        // ambiguous IRQ here, then an unambiguous one on the next pair.
        holly_events=1; irq_take=1; vblank=1; other=1;
        pc_pair('h8c141b98,'h8c141b98,4,4);
        holly_events=0; other=0;
        // Held PC while stalled, callback override, coincident fill and
        // COMMIT immediately before the excluded START.
        sample_pair(0,0,0,7'h10,7'h40,32,2,0,1,0,0,0,0,0,0,'h8c141b96);
        holly_events=4; irq_take=0;
        sample_pair(0,0,0,7'h40,7'h40,0,0,0,0,0,0,0,1,2,'h8c155ab0,'h8c126df4,7,9);
        commit_pc='h8c141b96;
        holly_events=5; irq_take=1; // assertion, ack and take on excluded START
        next_start(); repeat(PACKET_READY) pause_bus();
        read_slot(8'hb1); assert(trace_value==4);
        read_slot(8'h8c); assert(trace_value==0);
        repeat(2) begin read_slot(8'h8d); assert(trace_value==0); end
        foreach (expected[i]) begin
            read_slot(8'h8d);
            assert(trace_value==32'(expected[i])) else
                $fatal(1,"PCR1 bucket %0d got %0d expected %0d",i,trace_value,expected[i]);
        end
        read_slot(8'h8d); assert(trace_value==19);
        read_slot(8'h8d); assert(trace_value==22);
        read_slot(8'h8d); assert(trace_value==20);
        read_slot(8'h8d); assert(trace_value==23);
        read_slot(8'h8d); assert(trace_value==1);
        read_slot(8'h8d); assert(trace_value==4);
        read_slot(8'h8c); assert(trace_value==260);
        read_slot(8'hc8); assert(trace_value==2);
        read_slot(8'hb2);
        $display("PASS joined slots, PCR1 ranges on both edges, WRAM-store and TA-SQ roles, exact discards and health reset");
        $finish;
    end
    initial begin
        #150000ns;
        $fatal(1,"timeout");
    end
endmodule
