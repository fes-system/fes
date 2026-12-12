module fes_dreamcast_gap_related #(
    parameter int JOIN_BAND_CYCLES=15_000_000,
    parameter int MAX_CYCLES=100_000_000
) (
    input logic holly_clk, cpu_clk, reset, abort, cpu_bus_edge,
    input logic [31:0] holly_tick,
    input logic accepted_start,raster_begin,raster_end,writer_done,
    input logic [2:0] wram_phase,
    input logic [3:0] wram_tag,
    input logic [6:0] cpu_wram,
    input logic [9:0] wram_context,
    input logic wram_write,
    input logic wram_bad,sq_offer,sq_push,sq_bridge_ack,
    input logic [6:0] cpu_roles,
    input logic [3:0] cpu_detail,
    input logic [31:0] retired_pc,
    input logic [1:0] cpu_data_wait,cpu_ifill,
    input logic [3:0] holly_events,
    input logic irq_take,vblank,other,sleep_exit,
    input logic select_trace,
    input logic [7:0] selected_index,trace_index,
    output logic [31:0] trace_value
);
    logic sq_committed;
    wire admission=sq_offer && !sq_push;
    wire ack=(sq_committed || sq_push) && !sq_bridge_ack;
    wire axi_bad=wram_bad || wram_phase==5;
    wire sq_bad=(sq_push && (!sq_offer || sq_committed)) ||
        (sq_bridge_ack && !sq_committed) || (sq_offer && sq_committed);
    logic [2:0] phase;
    always_comb case(wram_phase)
        0: phase=admission ? 3'd6 : ack ? 3'd7 : 3'd0;
        1: phase=3'd1;
        2,3: phase=3'd2;
        4: phase=3'd3;
        6: phase=3'd4;
        7: phase=3'd5;
        default: phase=3'd0;
    endcase
    wire [3:0] now_extra={axi_bad,sq_bad,wram_phase!=0 && admission,wram_phase!=0 && ack};
    logic [2:0] held_phase, held_wram_phase;
    logic [3:0] held_wram_tag;
    logic [9:0] held_wram_context;
    logic held_wram_bad,held_wram_write;
    logic [3:0] prior_extra, aligned_extra;
    always_ff @(posedge holly_clk) begin
        if(reset || abort || sq_bridge_ack) sq_committed<=0;
        else if(sq_push) sq_committed<=1;
    end
    // Duplicate the exact *same sampled Holly edge* into both CPU slots.
    // The CPU profile below independently samples both actual CPU edges.
    wire [2:0] raw_bucket=cpu_bus_edge ? phase : held_phase;
    wire [2:0] raw_wram_phase=cpu_bus_edge ? wram_phase : held_wram_phase;
    wire [3:0] raw_wram_tag=cpu_bus_edge ? wram_tag : held_wram_tag;
    wire [9:0] raw_wram_context=cpu_bus_edge ? wram_context : held_wram_context;
    logic [4:0] raw_join,prior_join;
    logic [3:0] prior_detail;
    logic [1:0] prior_data_wait,aligned_data_wait;
    logic [1:0] prior_ifill,aligned_ifill;
    logic [5:0] aligned_join;
    logic [31:0] aligned_pc;
    logic [4:0] mismatch;
    logic raw_join_bad,prior_join_bad,aligned_join_bad;
    gapc_wram_class join_class(.cpu_roles,.cpu_wram(cpu_wram[5:0]),.bucket(raw_join),.bad(raw_join_bad),
        .wram_phase(raw_wram_phase),.wram_tag(raw_wram_tag),.mismatch);
    // Sample both sides of the comparison that actually failed. Keep the
    // context alongside the two classifier stages, not the later cancel edge.
    logic [29:0] prior_axi_context,aligned_axi_context;
    always_ff @(posedge cpu_clk) begin
        // Hold the shared-edge sample in the CPU domain rather than
        // recapture Holly-clock registers on the intervening edge.
        if (cpu_bus_edge) begin
            held_phase<=phase;
            held_wram_phase<=wram_phase;
            held_wram_tag<=wram_tag;
            held_wram_context<=wram_context;
            held_wram_bad<=wram_bad;
            held_wram_write<=wram_write;
        end
        if (reset) prior_extra<='0;
        else if (cpu_bus_edge) prior_extra<=now_extra;
        aligned_extra<=reset ? '0 : prior_extra;
        prior_join<=reset ? '0 : raw_join;
        prior_detail<=cpu_detail;
        // The CPU registers retired_pc on COMMIT, one edge after the
        // raw role. Delay it once to meet the second classifier stage.
        aligned_pc<=retired_pc;
        prior_data_wait<=cpu_data_wait;
        prior_ifill<=cpu_ifill;
        aligned_ifill<=prior_ifill;
        // Use the original priority gate and the same edge as its winner.
        // The two parent codes freed by the FP and core leaves now count
        // callback retirements (2) and the entry PC (6). Zero is outside.
        aligned_join<=reset ? '0 : prior_join==5'd2 ? {2'b10,prior_detail} :
                                   prior_join==5'd6 ? {2'b11,prior_detail} :
                                   prior_join==0 && prior_detail==1 ? 6'd2 :
                                   prior_join==0 && prior_detail==2 ? 6'd6 : {1'b0,prior_join};
        // Only a slot that won the original core_data_wait_internal bin can
        // contribute a child. The fourth bin accounts for the rest of the band.
        aligned_data_wait<=!reset && prior_join==5'd6 && prior_detail==4'd6 ? prior_data_wait : 2'd3;
        prior_join_bad<=!reset && raw_join_bad;
        aligned_join_bad<=!reset && prior_join_bad;
        prior_axi_context<={raw_wram_context[9:7],raw_wram_context[5:0],
            mismatch,cpu_bus_edge ? wram_bad : held_wram_bad,
            cpu_wram[6],raw_wram_context[6],cpu_bus_edge,cpu_bus_edge ? wram_write : held_wram_write,
            raw_wram_phase,raw_wram_tag,cpu_wram[3:0]};
        aligned_axi_context<=prior_axi_context;
    end
    logic gap_begin,gap_end,gap_cancel,gap_writer_rejected,pair_valid;
    logic [2:0] bucket;
    logic [31:0] pair_done_request,pair_next_request,pair_ticks;
    fes_dreamcast_gap_bridge bridge(.holly_reset(reset),.cpu_reset(reset),
        .holly_abort(abort),.clear_status(1'b0),.reject_status(),.*);
    wire invalid_axi=aligned_extra[3] || aligned_join_bad;
    wire invalid_sq=aligned_extra[2];
    wire cancel=gap_cancel || ((invalid_axi || invalid_sq) && !gap_end);
    wire counting,published,valid,read_word,release_record;
    wire timed_out;
    wire [26:0] cycles,word_count;
    wire [31:0] seq;
    wire [3:0] index;
    logic [26:0] admit_overlap,ack_overlap;
    wire kick,tick_count,write_count,read_ready;
    wire [1:0] band;
    wire [2:0] cpu_bucket;
    always_ff @(posedge cpu_clk) begin
        if(reset) {admit_overlap,ack_overlap}<='0;
        else if(kick) begin
            admit_overlap<=27'(aligned_extra[1]);
            ack_overlap<=27'(aligned_extra[0]);
        end else if(tick_count) begin
            if (aligned_extra[1]) admit_overlap<=admit_overlap+1'b1;
            if (aligned_extra[0]) ack_overlap<=ack_overlap+1'b1;
        end
    end
    fes_dreamcast_gap_histogram #(.MAX_CYCLES(MAX_CYCLES),.BAND_CYCLES(JOIN_BAND_CYCLES)) hist(.clk(cpu_clk),.reset,.cancel,.begin_gap(gap_begin),
        .end_gap(gap_end),.bucket,.release_record,.clear_status(1'b0),
        .read_word,.read_index(index),.counting,.published,.record_cycles(cycles),
        .kick,.tick_count,.write_count,.read_ready,.band,.cpu_bucket,
        .record_sequence(seq),.word_valid(valid),.word_count,.timed_out,.status());
    logic join_valid,join_read,wait_valid,fill_valid;
    logic [26:0] join_word,wait_word,fill_word;
    logic [8:0] join_index;
    wire read_wait=join_index>=192 && join_index<204;
    wire read_fill=join_index>=204 && join_index<216;
    fes_dreamcast_gap_bins #(.BUCKET_BITS(6),.BANDED(1)) joined(
        .clk(cpu_clk),.reset,.kick,.tick_count,.write_count,.read_ready,.band,.bucket(aligned_join),
        .read_word(join_read && join_index<192),.read_index(join_index[7:0]),
        .word_valid(join_valid),.word_count(join_word));
    fes_dreamcast_gap_bins #(.BUCKET_BITS(2),.BANDED(1)) data_wait(
        .clk(cpu_clk),.reset,.kick,.tick_count,.write_count,.read_ready,.band,.bucket(aligned_data_wait),
        .read_word(join_read && read_wait),.read_index(join_index[3:0]),
        .word_valid(wait_valid),.word_count(wait_word));
    // A speculative fill can finish or be flushed on any CPU edge, including
    // a retirement or a data wait. Do not steal its original slot.
    fes_dreamcast_gap_bins #(.BUCKET_BITS(2),.BANDED(1)) fills(
        .clk(cpu_clk),.reset,.kick,.tick_count,.write_count,.read_ready,.band,.bucket(aligned_ifill),
        .read_word(join_read && read_fill),.read_index(4'(join_index-9'd204)),
        .word_valid(fill_valid),.word_count(fill_word));
    logic pc_valid;
    logic [31:0] pc_word;
    fes_dreamcast_late_pc late_pc(
        .clk(cpu_clk),.reset,.kick,.previous_sequence(seq[30:0]),
        .eligible(tick_count && band==2 && aligned_join==0),.pc(aligned_pc),
        .read_word(read_ready && join_read && join_index>=216),
        .read_index(join_index-9'd216),.word_valid(pc_valid),.word_data(pc_word));
    logic [7:0][26:0] cpu_profile;
    fes_dreamcast_gap_cpu_profile profile(.cpu_clk,.cpu_reset(reset),.cpu_bus_edge,
        .kick,.tick_count,.published,
        .retire(cpu_roles[6]),.asleep(cpu_roles[5]),.fp_wait(cpu_roles[4]),
        .sq_wait(cpu_roles[3]),.owned_wram(cpu_roles[2]),.owned_peripheral(cpu_roles[1]),
        .fetch_wait(cpu_roles[0]),.holly_events,.cpu_irq_take(irq_take),
        .eligible_vblank(vblank),.eligible_other(other),.sleep_exit,
        .aligned_slot(cpu_bucket),.counts(cpu_profile));

    // Attribute each lost candidate once, before packet transport. An
    // invalidated histogram is no longer counting, even if its marker
    // window later closes. DONE and both CPU slots are eligible, START
    // and samples outside the counted interval are not.
    logic [15:0] writers, marker_discards, axi_discards, sq_discards, hist_discards;
    wire canceled_open=gap_cancel && counting;
    wire checked_slot=!gap_cancel && !gap_end && !published && (gap_begin || counting);
    wire axi_discard=checked_slot && invalid_axi;
    wire [16:0] next_marker={1'b0,marker_discards}+17'({gap_writer_rejected && canceled_open,
                                                        gap_writer_rejected ^ canceled_open});
    always_ff @(posedge cpu_clk) begin
        if (reset) begin
            {writers,marker_discards,axi_discards,sq_discards,hist_discards}<='0;
        end else begin
            if ((gap_begin || gap_writer_rejected) && !(&writers)) writers<=writers+1'b1;
            if (gap_writer_rejected || canceled_open)
                marker_discards<=next_marker[16] ? '1 : next_marker[15:0];
            if (axi_discard && !(&axi_discards)) axi_discards<=axi_discards+1'b1;
            if (checked_slot && !invalid_axi && invalid_sq && !(&sq_discards)) sq_discards<=sq_discards+1'b1;
            if ((timed_out || (gap_begin && published)) && !(&hist_discards)) hist_discards<=hist_discards+1'b1;
        end
    end

    // One first failure per explicit host arm, even if the record never
    // publishes. Arm and capture are passive and use the exact discard gate.
    logic arm_axi;
    logic [15:0] axi_arm,first_axi_ordinal;
    logic [31:0] first_axi;
    wire rearm=cpu_bus_edge && arm_axi && !(&axi_arm);
    always_ff @(posedge cpu_clk) begin
        if (reset) begin
            {axi_arm,first_axi_ordinal,first_axi}<='0;
        end else begin
            if (rearm) begin
                axi_arm<=axi_arm+1'b1;
                {first_axi_ordinal,first_axi}<='0;
            end
            if (axi_discard && (rearm || (axi_arm!=0 && !first_axi[31]))) begin
                first_axi_ordinal<=(&axi_discards) ? axi_discards : axi_discards+1'b1;
                first_axi<={1'b1,gap_begin,aligned_axi_context};
            end
        end
    end
    fes_dreamcast_gap_cpu_transport transport(.cpu_clk,.cpu_reset(reset),.gap_end,.gap_begin,
        .gap_cancel(cancel),.hist_counting(counting),.hist_published(published),
        .hist_cycles(cycles),.hist_word(word_count),.hist_valid(valid),
        .hist_overlap_admit(admit_overlap),.hist_overlap_ack(ack_overlap),
        .hist_sequence(seq),.hist_read(read_word),.hist_release(release_record),.hist_index(index),
        .join_word(pc_valid ? pc_word : {5'b0,fill_valid ? fill_word : wait_valid ? wait_word : join_word}),
        .join_valid(join_valid || wait_valid || fill_valid || pc_valid),
        .join_read,.join_index,
        .cpu_profile,.holly_clk,.holly_reset(reset),.pair_valid,
        .pair_done_request,.pair_next_request,.pair_ticks,.select_trace,
        .discard_counts({16'b0,hist_discards,sq_discards,axi_discards,marker_discards,writers}),
        .axi_failure({axi_arm,first_axi_ordinal,first_axi}),.arm_axi,
        .selected_index,.trace_index,.trace_value);
endmodule

// One pseudo-random position per 8192 consecutive outside retirements.
// The selector advances per block, independent of instruction latency.
// Send the exact population first, even if it exceeds the sample RAM.
module fes_dreamcast_late_pc (
    input logic clk,reset,kick,eligible,read_word,
    input logic [30:0] previous_sequence,
    input logic [31:0] pc,
    input logic [8:0] read_index,
    output logic word_valid,
    output logic [31:0] word_data
);
    function automatic logic [31:0] advance(input logic [31:0] x);
        x=x^(x<<13);
        x=x^(x>>17);
        return x^(x<<5);
    endfunction
    (* ramstyle="M20K, no_rw_check" *) logic [31:0] samples [0:255];
    logic [26:0] population;
    logic [31:0] random_state;
    logic [8:0] used;
    logic [31:0] sample_q;
    logic header,present;
    wire capture=eligible && !reset && !kick && !used[8] &&
                 population[12:0]==random_state[12:0];
    wire [7:0] address=read_index[7:0]-1'b1;
    always_ff @(posedge clk) begin
        if (capture) samples[used[7:0]]<=pc^32'd1;
        if (read_word) sample_q<=samples[address];
    end
    always_ff @(posedge clk) begin
        if (reset || kick) begin
            population<=0;
            used<=0;
            random_state<=advance({1'b1,previous_sequence});
        end else if (eligible) begin
            population<=population+1'b1;
            if (&population[12:0]) random_state<=advance(random_state);
            if (capture) used<=used+1'b1;
        end
        word_valid<=!reset && read_word;
        header<=read_index==0;
        present<=read_index<=used;
    end
    // The low valid bit distinguishes PC zero from unused RAM. Never
    // expose stale data from a cancelled, reset or longer predecessor.
    assign word_data=header ? 32'(population) : present ? sample_q : 0;
endmodule
