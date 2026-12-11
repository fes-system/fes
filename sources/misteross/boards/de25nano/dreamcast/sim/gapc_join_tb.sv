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
    logic [7:0] selected_index,trace_index;
    logic [31:0] trace_value;
    logic [6:0] cpu_roles;
    logic [5:0] cpu_wram;
    logic [2:0] wram_phase;
    logic [3:0] wram_tag;
    bit cpu_abort;
    bit [2:0] pvr_soft_reset;
    logic abort;
    gapc_abort_role reset_role(.*);
    localparam int BAND=6;
    fes_dreamcast_gap_related #(.JOIN_BAND_CYCLES(BAND)) dut(
        .wram_bad(1'b0),.sq_offer(1'b0),.sq_push(1'b0),.sq_bridge_ack(1'b0),
        .holly_events(4'b0),.irq_take(1'b0),.vblank(1'b0),.other(1'b0),.sleep_exit(1'b0),.*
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

    int expected[96], slots;
    task automatic expect_slot(input int bucket);
        expected[32*(slots>=2*BAND ? 2 : slots>=BAND ? 1 : 0)+bucket]++;
        slots++;
    endtask
    task automatic sample_pair(
        input logic [2:0] phy,
        input logic [3:0] tag,
        input logic [5:0] cpu,
        input logic [6:0] first_role, second_role,
        input int first_bin,second_bin
    );
        wram_phase=phy; wram_tag=tag; cpu_wram=cpu; cpu_roles=first_role;
        expect_slot(first_bin);
        @(posedge holly_clk);
        @(negedge cpu_clk);
        #1ps;
        // The second CPU edge must use the previous physical sample, not
        // today's 100 MHz combinational wires. Its CPU role remains live.
        wram_phase=5; wram_tag=0; cpu_roles=second_role;
        expect_slot(second_bin);
        pause_bus();
        writer_done=0;
    endtask

    initial begin
        repeat(6) pause_bus();
        reset=0;
        preceding_raster(1,0);
        writer_done=1;
        sample_pair(4,4'ha,6'h0a,7'h04,7'h04,16,16); // owned AR/R even while CPU SEND
        // The stock game asserts TA-only SOFTRESET to build the next list.
        pvr_soft_reset=3'b001;
        sample_pair(6,4'ha,6'h0a,7'h04,7'h40,17,0); // post-R, then concurrent retirement
        pvr_soft_reset=0;
        sample_pair(7,4'ha,6'h1a,7'h04,7'h04,18,18); // final pair of first band
        sample_pair(0,4'h0,6'h1a,7'h04,7'h04,19,19); // CPU tail without active adapter
        sample_pair(3,4'hb,6'h0b,7'h04,7'h04,23,23); // victim AW/W service
        sample_pair(4,4'hb,6'h0b,7'h04,7'h04,24,24); // victim B
        sample_pair(4,4'h9,6'h29,7'h01,7'h00,10,31); // I-cache or decode on different CPU slots
        sample_pair(0,4'h0,6'h0a,7'h04,7'h04,13,13); // no qualified AXI owner
        sample_pair(4,4'hc,6'h0c,7'h04,7'h04,29,29); // ordinary store, not a victim

        // The START edge is excluded, even when its sampled token is bad.
        accepted_start=1; wram_phase=4; wram_tag=4'h2; cpu_wram=6'h0a; cpu_roles=7'h04;
        pause_bus();
        accepted_start=0; wram_phase=0; wram_tag=0; cpu_wram=0; cpu_roles=0;
        repeat(350) pause_bus();
        read_slot(8'hb0); assert(trace_value==32'h47504a31);
        read_slot(8'hb1); assert(trace_value==1) else $fatal(1,"TA reset canceled the gap");
        read_slot(8'hb5); assert(trace_value==1); // writer request
        read_slot(8'hb6); assert(trace_value*2==32'(slots));
        read_slot(8'h8c); assert(trace_value==0);
        repeat(2) begin read_slot(8'h8d); assert(trace_value==0); end
        for (int i=0;i<96;i++) begin
            read_slot(8'h8d);
            assert(trace_value==32'(expected[i])) else $fatal(1,"joined slot %0d got %0d expected %0d",
                                                           i,trace_value,expected[i]);
        end
        read_slot(8'h8d); assert(trace_value==0); // overread cannot alias a legacy word
        read_slot(8'h8c); assert(trace_value==99);
        read_slot(8'hb2);

        preceding_raster(0,0);
        writer_done=1;
        cpu_roles=7'h04; cpu_wram=6'h0a; wram_phase=4; wram_tag=4'ha;
        pause_bus();
        writer_done=0;
        wram_tag=4'h2; // same type and phase, stale token in the actual gap
        pause_bus();
        wram_phase=0; cpu_roles=0; cpu_wram=0;
        pause_bus();
        accepted_start=1; pause_bus(); accepted_start=0;
        repeat(350) pause_bus();
        read_slot(8'hb1); assert(trace_value==0) else $fatal(1,"stale token was published");

        // A TA-only reset during the preceding raster must not orphan its
        // later writer DONE either. Expect exactly six Holly clocks.
        preceding_raster(0,1);
        writer_done=1; pause_bus(); writer_done=0;
        repeat(5) pause_bus();
        accepted_start=1; pause_bus(); accepted_start=0;
        repeat(350) pause_bus();
        read_slot(8'hb1); assert(trace_value==2) else $fatal(1,"TA reset orphaned the writer");
        read_slot(8'hb5); assert(trace_value==3);
        read_slot(8'hb6); assert(trace_value==6);
        read_slot(8'hb2);

        for (int reset_kind=0; reset_kind<3; reset_kind++) begin
            preceding_raster(0,0);
            writer_done=1; pause_bus(); writer_done=0;
            cpu_abort=reset_kind==0;
            pvr_soft_reset=reset_kind==1 ? 3'b010 : reset_kind==2 ? 3'b100 : 3'b000;
            pause_bus();
            cpu_abort=0;
            pvr_soft_reset=0;
            pause_bus();
            accepted_start=1; pause_bus(); accepted_start=0;
            repeat(350) pause_bus();
            read_slot(8'hb1); assert(trace_value==0) else $fatal(1,"true abort %0d was published",reset_kind);
        end
        $display("PASS joined core/AXI phases, both CPU edges, three bands, stale-owner rejection and TA reset qualification");
        $finish;
    end
    initial begin
        #32000ns;
        $fatal(1,"timeout");
    end
endmodule
