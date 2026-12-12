module gapc_aperture_tb;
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
    wire gap_begin,gap_end,gap_cancel,pair_valid;
    wire [2:0] bucket;
    wire [31:0] pair_done_request,pair_next_request,pair_ticks;
    wire [3:0] reject_status;
    fes_dreamcast_gap_bridge bridge(.clear_status(1'b0),.gap_writer_rejected(),.*);

    wire hist_counting,hist_published,hist_valid,hist_read,hist_release;
    wire [3:0] hist_index;
    wire [31:0] hist_sequence;
    wire [26:0] hist_cycles,hist_word;
    wire [5:0] status;
    wire [26:0] slot_number;
    wire [5:0][26:0] vblank_timing;
    wire kick,tick_count,write_count,read_ready;
    wire [1:0] band;
    wire [2:0] cpu_bucket;
    localparam int BAND=16;
    fes_dreamcast_gap_histogram #(.BAND_CYCLES(BAND)) hist(.clk(cpu_clk),.reset(cpu_reset),.cancel(gap_cancel),
        .begin_gap(gap_begin),.end_gap(gap_end),.bucket,
        .release_record(hist_release),.clear_status(1'b0),.read_word(hist_read),.read_index(hist_index),
        .counting(hist_counting),.published(hist_published),.record_cycles(hist_cycles),
        .kick,.tick_count,.write_count,.read_ready,.band,.cpu_bucket,.slot_number,
        .record_sequence(hist_sequence),.word_valid(hist_valid),
        .word_count(hist_word),.timed_out(),.status);

    bit retire_pattern,asleep,fp_wait,sq_wait,owned_wram,owned_peripheral,fetch_wait;
    // Single physical shared-edge impulses on both boundaries. Only DONE
    // enters the bucket proof, even if real role flags are contradictory.
    wire retire = writer_done ? cpu_bus_edge : !accepted_start && retire_pattern;
    bit [3:0] holly_events;
    bit irq_pattern,eligible_vblank,eligible_other,sleep_pattern;
    wire sleep_exit = accepted_start ? cpu_bus_edge : sleep_pattern;
    wire cpu_irq_take = writer_done ? cpu_bus_edge : !accepted_start && irq_pattern;
    wire [7:0][26:0] cpu_profile;
    fes_dreamcast_gap_cpu_profile profile(.published(hist_published),
        .aligned_join(cpu_bucket==0 ? 6'd0 : 6'd1),
        .aligned_slot(cpu_bucket),.counts(cpu_profile),.*);

    bit select_trace;
    wire [7:0] selected_index,trace_index;
    wire [31:0] trace_value;
    bit host_read,host_write;
    logic [5:0] host_address;
    logic [3:0] host_byteenable;
    logic [31:0] host_writedata;
    logic [31:0] fb_control,fb_size;
    logic [3:0] video_events;
    wire [1:0][31:0] rd;
    wire [1:0] rv,wv;
    // This test checks the real GD-ROM selector, not histogram generation.
    // Return the window sum in one known joined slot and zero elsewhere.
    wire join_read;
    wire [8:0] join_index;
    logic join_valid;
    logic [31:0] join_word;
    always_ff @(posedge cpu_clk) begin
        join_valid<=join_read && !cpu_reset;
        if (join_read) join_word<=join_index inside {9'd0,9'd204,9'd240} ? 32'(hist_cycles) : 32'b0;
    end
    fes_dreamcast_gap_cpu_transport dut(
        .hist_overlap_admit(27'b0),.hist_overlap_ack(27'b0),
        .discard_counts(96'h00000005_00040003_00020001),.axi_failure('0),.arm_axi(),.*);

    fes_dreamcast_gdrom_stock g0(
        .clk(holly_clk),
        .reset(holly_reset),
        .running(1'b1),
        .cpu_clk(cpu_clk),
        .trace_retired_pc(32'h9137aabb),
        .trace_fault_pc('0),
        .trace_fault('0),
        .trace_bus_flags('0),
        .trace_bus_address('0),
        .trace_bus_rdata('0),
        .trace_c2dma(96'h112233445566778899aabbcc),
        .trace_render('0),
        .trace_fb_register('0),
        .trace_ta('0),
        .trace_video_events(video_events),
        .trace_fb_control(fb_control),
        .trace_fb_size(fb_size),
        .scanout_latch('0),
        .scanout_field('0),
        .scanout_address('0),
        .host_address(host_address),
        .host_read(host_read),
        .host_write(host_write),
        .host_byteenable(host_byteenable),
        .host_writedata(host_writedata),
        .pio_valid('0),
        .pio_address('0),
        .pio_mask('0),
        .pio_write('0),
        .pio_wdata('0),
        .g2_valid('0),
        .g2_pio('0),
        .g2_write('0),
        .g2_address('0),
        .g2_mask('0),
        .g2_wdata('0),
        .aica_native('0),
        .aica_running('0),
        .aica_fault('0),
        .aica_release('0),
        .aica_pc('0),
        .aica_mailbox('0),
        .aica_fault_op('0),
        .dma_ready('0),
        .maple_tx_valid('0),
        .maple_tx_last('0),
        .maple_cancel('0),
        .maple_rx_ready('0),
        .maple_port('0),
        .maple_tx_operation('0),
        .maple_tx_data('0),
        .host_readdata(rd[0]),
        .host_readdatavalid(rv[0]),
        .host_writeresponsevalid(wv[0])
    );
    fes_dreamcast_gdrom g2(
        .clk(holly_clk),
        .reset(holly_reset),
        .running(1'b1),
        .cpu_clk(cpu_clk),
        .trace_retired_pc(32'h9137aabb),
        .trace_fault_pc('0),
        .trace_fault('0),
        .trace_bus_flags('0),
        .trace_bus_address('0),
        .trace_bus_rdata('0),
        .trace_c2dma(96'h112233445566778899aabbcc),
        .trace_render('0),
        .trace_fb_register('0),
        .trace_ta('0),
        .trace_video_events(video_events),
        .trace_fb_control(fb_control),
        .trace_fb_size(fb_size),
        .scanout_latch('0),
        .scanout_field('0),
        .scanout_address('0),
        .host_address(host_address),
        .host_read(host_read),
        .host_write(host_write),
        .host_byteenable(host_byteenable),
        .host_writedata(host_writedata),
        .pio_valid('0),
        .pio_address('0),
        .pio_mask('0),
        .pio_write('0),
        .pio_wdata('0),
        .g2_valid('0),
        .g2_pio('0),
        .g2_write('0),
        .g2_address('0),
        .g2_mask('0),
        .g2_wdata('0),
        .aica_native('0),
        .aica_running('0),
        .aica_fault('0),
        .aica_release('0),
        .aica_pc('0),
        .aica_mailbox('0),
        .aica_fault_op('0),
        .dma_ready('0),
        .maple_tx_valid('0),
        .maple_tx_last('0),
        .maple_cancel('0),
        .maple_rx_ready('0),
        .maple_port('0),
        .maple_tx_operation('0),
        .maple_tx_data('0),
        .host_readdata(rd[1]),
        .host_readdatavalid(rv[1]),
        .host_writeresponsevalid(wv[1]),
        .diag_trace_value(trace_value),
        .diag_selected_index(selected_index),
        .diag_trace_index(trace_index),
        .diag_select_trace(select_trace)
    );
    bit measuring;
    int samples, owners[8], profile_words[16], timing[6];
    int physical_edges;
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
            foreach(timing[i]) timing[i]=0;
        end else if(!physical_edges[0] && accepted_start) measuring=0;
        if(measuring) begin
            samples++;
            if (!physical_edges[0] && holly_events[0]) begin
                timing[0]=samples;
                timing[5]=0;
            end
            if (cpu_irq_take && eligible_vblank) timing[eligible_other ? 2 : 1]=samples;
            if (!physical_edges[0] && holly_events[2]) timing[3]=samples;
            if (timing[0]!=0 && retire) timing[5]++;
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
    task automatic put(input logic [31:0] wanted,
                       input logic [3:0] mask=4'hf);
        host_address=6'h2c;host_byteenable=mask;host_writedata=wanted;
        host_write=1;
        @(negedge holly_clk);
        assert(wv==2'b11);
        host_write=0;
    endtask
    task automatic fetch(output logic [31:0] result,input bit compare);
        host_address=6'h30;host_read=1;
        @(negedge holly_clk);
        host_read=0;
        assert(rv==2'b11);
        if(compare) assert(rd[0]===rd[1]) else $fatal(1,"legacy alias or disabled page changed");
        result=rd[1];
    endtask
    task automatic slot(input logic [7:0] p, output logic [31:0] data);
        put({24'h474350,p});
        fetch(data,0);
    endtask
    task automatic legacy(input logic [31:0] p,output logic [31:0] value);
        put(p);
        fetch(value,1);
    endtask
    logic [31:0] value;
    initial begin
        repeat(6) @(negedge holly_clk);
        cpu_reset=0;holly_reset=0;
        repeat(2) @(negedge holly_clk);
        // Produce and commit all 16 real 128-bit history entries without
        // forcing internal state or RAM. Bank 3 stores the programmed FB size.
        for(int i=0;i<16;i++) begin
            fb_size=32'hab010000+32'(i);
            fb_control=32'h78900000+32'(i);
            video_events=4'b0001;
            @(negedge holly_clk);
            video_events=0;
            @(negedge holly_clk);
        end
        for(int i=0;i<16;i++) begin
            legacy(32'h000000c3+32'(i*4),value);
            assert(value==32'hab010000+32'(i));
        end
        // Exercise every possible low byte with zero, exact diagnostic
        // magic except reserved diagnostic selectors, and arbitrary
        // nonmagic upper aliases on the opt-in board.
        for(int i=0;i<256;i++) begin
            legacy(32'(i),value);
            if(!(i inside {[32'hb0:32'hcf],32'h8c,32'h8d}))
                legacy(32'h47435000+32'(i),value);
            legacy(32'hffffffff^32'(255-i),value);
        end
        frame(1);
        repeat(1300) @(negedge holly_clk);
        assert(status==0 && reject_status==0);
        legacy(32'h90,value); // Populate and leave the underlying legacy profile selected.
        slot(8'hb0,value); assert(value==32'h47504a32) else $fatal(1,"diagnostic read was shadowed by the selected legacy profile");
        legacy(32'hc3,value); assert(value==32'hab010000);
        slot(8'hb0,value); assert(value==32'h47504a32) else $fatal(1,"diagnostic read was shadowed by live boot history");
        slot(8'hb7,value); assert(value==32'h56425431);
        slot(8'h8c,value); assert(value==32'h47440001);
        slot(8'h8d,value); assert(value==32'h00020001);
        slot(8'h8d,value); assert(value==32'h00040003);
        slot(8'h8d,value); assert(value==32'h00000005);
        repeat(2) begin slot(8'h8d,value); assert(value==1); end
        slot(8'h8d,value); assert(value==32'h47415831);
        repeat(2) begin slot(8'h8d,value); assert(value==0); end
        slot(8'h8d,value); assert(value==0);
        slot(8'hb1,value); assert(value==1);
        slot(8'hb3,value); assert(value==1);
        slot(8'hb6,value); assert(value*2==32'(samples));
        slot(8'h8c,value); assert(value==0);
        repeat(2) begin slot(8'h8d,value); assert(value==0); end
        for(int i=0;i<192;i++) begin
            slot(8'h8d,value);
            assert(value==(i==0 ? 32'(samples) : 32'd0)) else $fatal(1,"joined aperture %0d",i);
        end
        slot(8'h8c,value); assert(value==194);
        // DATA_WAIT, PC and I-cache histograms share one pin and sequence.
        for(int i=0;i<254;i++) begin
            slot(8'h8d,value);
            if (i>=194) assert(value==(i inside {206,242} ? 32'(samples) : 32'd0));
        end
        foreach(timing[i]) begin
            slot(8'h8d,value);
            assert(value==32'(timing[i])) else $fatal(1,"timing aperture %0d",i);
        end
        slot(8'h8c,value); assert(value==260);
        slot(8'hb7,value); assert(value==1);
        // Select c3 as native boot history and leave the underlying legacy
        // index there with populated nonzero data. Then read every virtual
        // c0..cf through the real host aperture. A missing boot priority
        // veto would return the history data instead of a profile count.
        legacy(32'hc3,value);assert(value==32'hab010000);
        for(int i=0;i<16;i++) begin
            slot(8'hc0+8'(i),value);
            assert(value==32'(profile_words[i])) else $fatal(1,"wrong GAPC payload word %0d",i);
        end
        // Partial writes have no selector semantics, including with magic.
        put(32'h474350c3,4'b0011);
        fetch(value,0); assert(value==32'(profile_words[15]));
        // An ordinary select clears diagnostic read mode.
        legacy(32'hc3,value); assert(value==32'hab010000);
        // Wrong magic or disallowed low byte stays on the legacy page.
        put(32'h474351c3); fetch(value,1); assert(value==32'hab010000);
        put(32'h47435088); fetch(value,1); assert(value==32'h99aabbcc);
        slot(8'hb3,value); assert(value==1);
        slot(8'hb2,value); assert(value==0);
        slot(8'hb1,value); assert(value==0) else $fatal(1,"released publication offered again");
        slot(8'hc3,value); assert(value==0);
        for(int i=0;i<16;i++) begin
            legacy((32'hc3)+32'(i*4),value);
            assert(value==32'hab010000+32'(i));
        end
        // Shared reset revokes the diagnostic view and stale history until
        // new real entries are committed.
        slot(8'hc3,value);
        cpu_reset=1;holly_reset=1;
        repeat(6) @(negedge holly_clk);
        cpu_reset=0;holly_reset=0;
        legacy(32'hc3,value); assert(value==0);
        slot(8'hb3,value); assert(value==0);
        slot(8'h8d,value); assert(value==0); // reset disarms an old health sweep
        slot(8'h8c,value); assert(value==32'h47440002);
        $display("PASS real aperture, legacy alias crosscheck and 16 full boot-history slots, exact GAPC pin/read/release");
        $finish;
    end
    initial begin
        #200000ns;
        $fatal(1,"timeout");
    end
endmodule
