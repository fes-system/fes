module gapc_packet_tb;
    bit cpu_clk,holly_clk;
    initial forever begin
        #2.5ns;
        cpu_clk=1;
        holly_clk=!holly_clk;
        #2.5ns;
        cpu_clk=0;
    end
    bit cpu_reset=1,holly_reset=1,phase, sampled;
    wire cpu_bus_edge=sampled==phase;
    bit accepted_start,raster_begin,raster_end,writer_done,holly_abort=0;
    logic [31:0] holly_tick;
    always @(posedge holly_clk) begin
        phase<=!phase;
        holly_tick<=holly_reset ? 0 : holly_tick+1;
    end
    always @(posedge cpu_clk) sampled<=phase;
    logic [2:0] raw_bucket;
    wire gap_begin,gap_end,gap_cancel,gap_writer_rejected,pair_valid;
    wire [2:0] bucket;
    wire [31:0] pair_done_request,pair_next_request,pair_ticks;
    wire [3:0] reject_status;
    fes_dreamcast_gap_bridge bridge(.clear_status(1'b0),.*);
    assert property (@(posedge cpu_clk) disable iff(cpu_reset) gap_writer_rejected |-> gap_cancel);

    wire hist_counting,hist_published,hist_valid,hist_saturated,hist_read,hist_release,hist_timeout;
    wire [2:0] hist_index;
    wire [31:0] hist_sequence;
    wire [26:0] hist_cycles,hist_word;
    wire [5:0] status;
    fes_dreamcast_gap_histogram hist(.clk(cpu_clk),.reset(cpu_reset),.cancel(gap_cancel),
        .begin_gap(gap_begin),.end_gap(gap_end),.bucket,
        .release_record(hist_release),.clear_status(1'b0),.read_word(hist_read),.read_index(hist_index),
        .counting(hist_counting),.published(hist_published),.record_cycles(hist_cycles),
        .record_saturated(hist_saturated),.record_sequence(hist_sequence),.word_valid(hist_valid),
        .word_count(hist_word),.timed_out(hist_timeout),.status);

    bit retire_pattern,asleep,fp_wait,sq_wait,owned_wram,owned_peripheral,fetch_wait;
    // Single physical shared-edge impulses on both boundaries. Only DONE
    // enters the bucket proof, even if real role flags are contradictory.
    wire retire = writer_done ? cpu_bus_edge : !accepted_start && retire_pattern;
    bit [3:0] holly_events;
    bit irq_pattern,eligible_vblank,eligible_other,sleep_pattern;
    wire sleep_exit = accepted_start ? cpu_bus_edge : sleep_pattern;
    wire cpu_irq_take = writer_done ? cpu_bus_edge : !accepted_start && irq_pattern;
    wire [15:0][31:0] cpu_profile;
    wire cpu_profile_bad;
    fes_dreamcast_gap_cpu_profile profile(.begin_gap(gap_begin),.end_gap(gap_end),
        .cancel(gap_cancel),.counting(hist_counting),.published(hist_published),
        .words(cpu_profile),.bad(cpu_profile_bad),.*);

    localparam int BAND=16;
    localparam int PACKET_READY=640, PIN_EDGES=2400;
    logic [5:0] raw_join, prior_join, aligned_join;
    always_ff @(posedge cpu_clk) begin
        prior_join<=cpu_reset ? 0 : raw_join;
        aligned_join<=cpu_reset ? 0 : prior_join;
    end
    wire join_published,base_valid,wait_valid,join_saturated,join_read;
    logic fill_valid;
    logic [26:0] fill_word;
    wire join_valid=base_valid || wait_valid || fill_valid;
    wire join_counting,join_timeout;
    wire [5:0] join_status;
    wire [26:0] join_cycles,join_raw_word,wait_word;
    wire wait_counting,wait_published,wait_saturated,wait_timeout;
    wire [26:0] wait_cycles;
    wire [31:0] wait_sequence;
    wire [5:0] wait_status;
    wire [31:0] join_sequence;
    wire [7:0] join_index;
    fes_dreamcast_gap_histogram #(.BUCKET_BITS(6),.BAND_CYCLES(BAND)) joined(
        .clk(cpu_clk),.reset(cpu_reset),.cancel(gap_cancel),
        .begin_gap(gap_begin),.end_gap(gap_end),.bucket(aligned_join),
        .release_record(hist_release),.clear_status(1'b0),.read_word(join_read && join_index<192),.read_index(join_index),
        .counting(join_counting),.published(join_published),.record_cycles(join_cycles),
        .record_saturated(join_saturated),.record_sequence(join_sequence),
        .word_valid(base_valid),.word_count(join_raw_word),.timed_out(join_timeout),.status(join_status));
    fes_dreamcast_gap_histogram #(.BUCKET_BITS(2),.BAND_CYCLES(BAND)) wait_bins(
        .clk(cpu_clk),.reset(cpu_reset),.cancel(gap_cancel),
        .begin_gap(gap_begin),.end_gap(gap_end),.bucket(aligned_join==54 ? 2'd1 : 2'd3),
        .release_record(hist_release),.clear_status(1'b0),.read_word(join_read && join_index>=192 && join_index<204),
        .read_index(join_index[3:0]),.counting(wait_counting),.published(wait_published),
        .record_cycles(wait_cycles),.record_saturated(wait_saturated),.record_sequence(wait_sequence),
        .word_valid(wait_valid),.word_count(wait_word),.timed_out(wait_timeout),.status(wait_status));
    assert property (@(posedge cpu_clk) disable iff(cpu_reset)
        {wait_counting,wait_published,wait_saturated,wait_timeout,wait_cycles,wait_sequence,wait_status}==
        {join_counting,join_published,join_saturated,join_timeout,join_cycles,join_sequence,join_status});
    assert property (@(posedge cpu_clk) disable iff(cpu_reset)
        join_counting==hist_counting && join_timeout==hist_timeout);
    bit select_trace;
    int bad_fixture;
    // Independent one-cycle response for the last twelve words. The real
    // simultaneous event histogram is exercised by gapc_join_tb.
    always_ff @(posedge cpu_clk) begin
        fill_valid<=!cpu_reset && join_read && join_index>=204;
        if (join_read) begin
            case (join_index)
                204: fill_word<=join_cycles<27'(BAND) ? join_cycles : 27'(BAND);
                208: fill_word<=join_cycles<=27'(BAND) ? 0 :
                    join_cycles<27'(2*BAND) ? join_cycles-27'(BAND) : 27'(BAND);
                212: fill_word<=join_cycles<=27'(2*BAND) ? 0 : join_cycles-27'(2*BAND);
                default: fill_word<=0;
            endcase
        end
    end
    wire [26:0] join_word=fill_valid ? fill_word+27'(bad_fixture==5 && fill_word!=0) :
                           wait_valid ? wait_word+27'(bad_fixture==6 && wait_word!=0) :
                                      join_raw_word+27'(bad_fixture==4 && join_raw_word!=0);
    bit [7:0] selected_index,trace_index;
    wire [31:0] trace_value;
    logic [15:0][31:0] transported;
    always_comb begin
        transported=cpu_profile;
        case (bad_fixture)
            1: transported[0]=cpu_profile[0]^1;
            2: transported[8]=(32'(hist_cycles)>>1)+1;
            3: transported[13]=cpu_profile[12]+1;
            default: ;
        endcase
    end
    wire unused_arm_axi;
    fes_dreamcast_gap_cpu_transport #(.PIN_EDGES(PIN_EDGES)) dut(.cpu_profile(transported),
        .hist_overlap_admit(27'b0),.hist_overlap_ack(27'b0),.discard_counts('0),
        .axi_failure('0),.arm_axi(unused_arm_axi),.*);
    int simultaneous;
    always @(posedge holly_clk) if (dut.read_host_word && dut.write_host_word) begin
        /* verilator lint_off BLKSEQ */
        simultaneous++;
        /* verilator lint_on BLKSEQ */
    end
    // This is the exact selector register behavior in the GD-ROM mailbox.
    always_ff @(posedge holly_clk) begin
        if (holly_reset) trace_index <= 0;
        else if (select_trace) trace_index <= selected_index;
    end

    bit measuring;
    int samples, owners[8], profile_words[16];
    int joined_words[216];
    int total_slots,physical_edges;
    logic [31:0] old_first;
    function automatic int priority_class;
        casez ({retire,asleep,fp_wait,sq_wait,owned_wram,owned_peripheral,fetch_wait})
            7'b1??????:return 0;
            7'b01?????:return 1;
            7'b001????:return 2;
            7'b0001???:return 3;
            7'b00001??:return 4;
            7'b000001?:return 5;
            7'b0000001:return 6;
            default:return 7;
        endcase
    endfunction
    always @(posedge cpu_clk) begin
        /* verilator lint_off BLKSEQ */
        assert(cpu_bus_edge==!physical_edges[0]) else $fatal(1,"wrong physical bus-edge phase");
        if(cpu_reset || (!physical_edges[0] && holly_abort)) measuring=0;
        else if(!physical_edges[0] && writer_done) begin
            measuring=1;
            samples=0;
            foreach(owners[i]) owners[i]=0;
            foreach(profile_words[i]) profile_words[i]=0;
            foreach(joined_words[i]) joined_words[i]=0;
        end else if(!physical_edges[0] && accepted_start) measuring=0;
        if(measuring) begin
            int band;
            band=samples>=2*BAND ? 2 : samples>=BAND ? 1 : 0;
            joined_words[64*band+int'(raw_join)]++;
            joined_words[192+4*band+(raw_join==54 ? 1 : 3)]++;
            joined_words[204+4*band]++;
            samples++;
            owners[raw_bucket]++;
            begin logic [2:0] slot; slot=3'(priority_class()); profile_words[{1'b0,slot}]++; end
            for(int i=0;i<4;i++) if(!physical_edges[0] && holly_events[i]) profile_words[8+i]++;
            if(cpu_irq_take) begin
                profile_words[12]++;
                if(eligible_vblank) profile_words[eligible_other?14:13]++;
            end
            if(sleep_exit) profile_words[15]++;
        end
        physical_edges++;
        /* verilator lint_on BLKSEQ */
    end

    int stim;
    always @(negedge cpu_clk) begin
        stim<=stim+1;
        {retire_pattern,asleep,fp_wait,sq_wait,owned_wram,owned_peripheral,fetch_wait} <=
            7'(64>>(stim%9)) | ((stim%5)==0 ? 7'd7 : 7'd0);
        raw_bucket<=3'(stim/2); // held per Holly pair
        // Case 5 has a correct total, but an unsplit parent on the wire.
        raw_join<=6'(stim);
        holly_events <= writer_done ? 4'b1111 : accepted_start ? 4'b0000 : 4'(stim*3);
        irq_pattern <= (stim%5)==1;
        eligible_vblank <= (stim%3)!=0;
        eligible_other <= (stim%2)!=0;
        sleep_pattern <= (stim%11)==2;
    end
    task automatic frame(input bit first);
        if(first) begin
            accepted_start=1;
            @(negedge holly_clk); accepted_start=0;
        end
        raster_begin=1;
        @(negedge holly_clk); raster_begin=0; raster_end=1;
        @(negedge holly_clk); raster_end=0; writer_done=1;
        @(negedge holly_clk); writer_done=0;
        repeat(40) @(negedge holly_clk);
        accepted_start=1;
        @(negedge holly_clk); accepted_start=0;
    endtask
    task automatic select_slot(input logic [7:0] p);
        selected_index=p;
        select_trace=1;
        @(negedge holly_clk);
        select_trace=0;
    endtask
    task automatic check_packet(input logic [31:0] expect_lease, input bit keep_pin=0);
        logic [31:0] lease;
        select_slot(8'hb1);
        select_slot(8'hb3);
        #1ps;
        lease=trace_value;
        assert(lease==expect_lease) else $fatal(1,"wrong pin: got %0d, expected %0d",lease,expect_lease);
        select_slot(8'hb6);
        #1ps;
        assert(trace_value*2==32'(samples));
        for(int i=0;i<8;i++) begin
            select_slot(8'hb8+8'(i));
            #1ps;
            assert(trace_value==32'(owners[i])) else $fatal(1,"owner word %0d",i);
        end
        for(int i=0;i<16;i++) begin
            select_slot(8'hc0+8'(i));
            #1ps;
            assert(trace_value==32'(profile_words[i])) else $fatal(1,"CPU word %0d",i);
        end
        select_slot(8'h8c); #1ps; assert(trace_value==0);
        repeat(2) begin select_slot(8'h8d); #1ps; assert(trace_value==0); end
        foreach(joined_words[i]) begin
            select_slot(8'h8d);
            #1ps;
            assert(trace_value==32'(joined_words[i])) else $fatal(1,"joined band/bucket %0d",i);
        end
        select_slot(8'h8c); #1ps; assert(trace_value==218);
        select_slot(8'hb3);
        #1ps;
        assert(trace_value==lease);
        if(!keep_pin) select_slot(8'hb2);
        total_slots+=samples;
    endtask

    bit bridge_send, cpu_owner, bridge_sq, g2_selected, g2_ready, pvr_selected, pvr_ready;
    wire send_wait;
    gapc_pio_roles pio_role(.*);
    initial begin
        // Previous PIO latched decode is still present while the next CPU
        // fetch is in CAPTURE, before its own decode replaces that address.
        cpu_owner=1; g2_selected=1;
        #1ns; assert(!send_wait) else $fatal(1,"CAPTURE with stale PIO decode counted as SEND");
        bridge_send=1; g2_selected=0;
        #1ns; assert(!send_wait) else $fatal(1,"non-PIO fetch counted as SEND");
        g2_selected=1;
        #1ns; assert(send_wait) else $fatal(1,"G2 SEND backpressure not counted");
        g2_ready=1;
        #1ns; assert(!send_wait) else $fatal(1,"accepted G2 SEND counted as backpressure");
        g2_selected=0; pvr_selected=1;
        #1ns; assert(send_wait) else $fatal(1,"PVR SEND backpressure not counted");
        pvr_ready=1;
        #1ns; assert(!send_wait) else $fatal(1,"accepted PVR SEND counted as backpressure");
        pvr_ready=0; bridge_sq=1;
        #1ns; assert(!send_wait) else $fatal(1,"SQ counted as CPU PIO");
        bridge_sq=0; cpu_owner=0;
        #1ns; assert(!send_wait) else $fatal(1,"DMA counted as CPU PIO");
        $display("PASS CPU PIO SEND scope, stale CAPTURE decode, endpoint acceptance, SQ and DMA exclusion");
    end

    initial begin
        repeat(6) @(negedge holly_clk);
        cpu_reset=0; holly_reset=0;
        frame(1);
        repeat(PACKET_READY) @(negedge holly_clk);
        assert(!cpu_profile_bad && status==0 && join_status==0 && reject_status==0);
        foreach (owners[i]) assert(owners[i]>0);
        foreach (profile_words[i]) assert(profile_words[i]>0);
        check_packet(1,1);
        select_slot(8'hc0); #1ps; old_first=trace_value;
        frame(0);
        // Cycle through every snapshot address while the receiver writes
        // the next record into the opposite side of the same RAM.
        for (int i=0;i<PACKET_READY;i++) begin
            select_slot(i%3==0 ? 8'h8c + 8'(i%2) : 8'hb4 + 8'(i%28));
        end
        assert(simultaneous>=16) else $fatal(1,"opposite-bank overlap not covered");
        select_slot(8'hb3); #1ps; assert(trace_value==1);
        select_slot(8'hc0); #1ps; assert(trace_value==old_first);
        // Keep the new record staged behind the first pin, then deliver
        // another interval. Transport drops that collision, never the pin.
        frame(0);
        repeat(PACKET_READY) @(negedge holly_clk);
        select_slot(8'hc0); #1ps; assert(trace_value==old_first);
        // B2 both releases the lease and selects the drop count.
        select_slot(8'hb2); #1ps; assert(trace_value==1);
        repeat(3) @(negedge holly_clk);
        select_slot(8'hb1);
        select_slot(8'hb4); #1ps; assert(trace_value==2); // staged ordinal, not dropped 3
        select_slot(8'hb2);
        select_slot(8'hb1);
        select_slot(8'hb3); #1ps;
        assert(trace_value==0) else $fatal(1,"released publication offered again");
        for(int i=1;i<=6;i++) begin
            bad_fixture=i;
            frame(0);
            repeat(PACKET_READY) @(negedge holly_clk);
            select_slot(8'hb2); #1ps;
            assert(trace_value==32'(1+i)) else $fatal(1,"bad fixture %0d did not drop",i);
        end
        bad_fixture=0;
        frame(0);
        repeat(PACKET_READY) @(negedge holly_clk);
        check_packet(3,1);
        // Revoke held front and cancel an active raw interval in same reset.
        raster_begin=1; @(negedge holly_clk); raster_begin=0; raster_end=1;
        @(negedge holly_clk); raster_end=0; writer_done=1;
        @(negedge holly_clk); writer_done=0;
        repeat(4) @(negedge holly_clk);
        #100ps; cpu_reset=1; holly_reset=1;
        repeat(6) @(negedge holly_clk);
        cpu_reset=0; holly_reset=0;
        select_slot(8'hb3); #1ps; assert(trace_value==0);
        @(negedge holly_clk);
        frame(1);
        repeat(PACKET_READY) @(negedge holly_clk);
        check_packet(4,1); // Must not reuse tokens 1..3 after the logical reset.
        repeat(PIN_EDGES+1) @(negedge holly_clk);
        select_slot(8'hb3); #1ps; assert(trace_value==0);
        select_slot(8'hb1);
        select_slot(8'hb3); #1ps;
        assert(trace_value==0) else $fatal(1,"expired publication offered again");
        @(negedge holly_clk);
        frame(0);
        repeat(PACKET_READY) @(negedge holly_clk);
        check_packet(5);
        $display("PASS host snapshot bank overlap, %0d concurrent reads/writes",simultaneous);
        $display("PASS true 200/100 windows, %0d exact CPU slots, three bands, pin expiry/reset and six rejected corrupt packets",total_slots);
        $finish;
    end
    initial begin
        #160000ns;
        $fatal(1,"timeout");
    end
endmodule
