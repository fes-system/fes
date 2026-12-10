module fes_dreamcast_gap_related #(
    parameter int JOIN_BAND_CYCLES=15_000_000
) (
    input logic holly_clk, cpu_clk, reset, abort, cpu_bus_edge,
    input logic [31:0] holly_tick,
    input logic accepted_start,raster_begin,raster_end,writer_done,
    input logic [2:0] wram_phase,
    input logic [3:0] wram_tag,
    input logic [5:0] cpu_wram,
    input logic wram_bad,sq_offer,sq_push,sq_bridge_ack,
    input logic [6:0] cpu_roles,
    input logic [3:0] holly_events,
    input logic irq_take,vblank,other,sleep_exit,
    input logic select_trace,
    input logic [7:0] selected_index,trace_index,
    output logic [31:0] trace_value
);
    logic sq_committed;
    wire admission=sq_offer && !sq_push;
    wire ack=(sq_committed || sq_push) && !sq_bridge_ack;
    wire bad=wram_bad || wram_phase==5 ||
        (sq_push && (!sq_offer || sq_committed)) ||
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
    wire [2:0] now_extra={bad,wram_phase!=0 && admission,wram_phase!=0 && ack};
    logic [2:0] h_phase,h_extra, prior_extra, aligned_extra;
    logic [2:0] h_wram_phase;
    logic [3:0] h_wram_tag;
    always_ff @(posedge holly_clk) begin
        if(reset || abort || sq_bridge_ack) sq_committed<=0;
        else if(sq_push) sq_committed<=1;
        h_phase<=phase;
        h_extra<=now_extra;
        h_wram_phase<=wram_phase;
        h_wram_tag<=wram_tag;
    end
    // Duplicate the exact *same sampled Holly edge* into both CPU slots.
    // The CPU profile below independently samples both actual CPU edges.
    wire [2:0] raw_bucket=cpu_bus_edge ? phase : h_phase;
    logic [4:0] raw_join,prior_join,aligned_join;
    logic raw_join_bad,prior_join_bad,aligned_join_bad;
    gapc_wram_class join_class(.cpu_roles,.cpu_wram,.bucket(raw_join),.bad(raw_join_bad),
        .wram_phase(cpu_bus_edge ? wram_phase : h_wram_phase),
        .wram_tag(cpu_bus_edge ? wram_tag : h_wram_tag));
    always_ff @(posedge cpu_clk) begin
        prior_extra<=reset ? '0 : cpu_bus_edge ? now_extra : h_extra;
        aligned_extra<=reset ? '0 : prior_extra;
        prior_join<=reset ? '0 : raw_join;
        aligned_join<=reset ? '0 : prior_join;
        prior_join_bad<=!reset && raw_join_bad;
        aligned_join_bad<=!reset && prior_join_bad;
    end
    logic gap_begin,gap_end,gap_cancel,pair_valid;
    logic [2:0] bucket;
    logic [31:0] pair_done_request,pair_next_request,pair_ticks;
    fes_dreamcast_gap_bridge bridge(.holly_reset(reset),.cpu_reset(reset),
        .holly_abort(abort),.clear_status(1'b0),.reject_status(),.*);
    wire cancel=gap_cancel || ((aligned_extra[2] || aligned_join_bad) && !gap_end);
    wire counting,published,valid,saturated,read_word,release_record;
    wire [26:0] cycles,word_count;
    wire [31:0] seq;
    wire [2:0] index;
    logic [26:0] admit_overlap,ack_overlap;
    wire entry=gap_begin && !gap_end && !cancel && !counting && !published;
    wire active=counting && !gap_begin && !gap_end && !cancel;
    always_ff @(posedge cpu_clk) begin
        if(reset) {admit_overlap,ack_overlap}<='0;
        else if(entry) begin
            admit_overlap<=27'(aligned_extra[1]);
            ack_overlap<=27'(aligned_extra[0]);
        end else if(active) begin
            if (aligned_extra[1]) admit_overlap<=admit_overlap+1'b1;
            if (aligned_extra[0]) ack_overlap<=ack_overlap+1'b1;
        end
    end
    fes_dreamcast_gap_histogram hist(.clk(cpu_clk),.reset,.cancel,.begin_gap(gap_begin),
        .end_gap(gap_end),.bucket,.release_record,.clear_status(1'b0),
        .read_word,.read_index(index),.counting,.published,.record_cycles(cycles),
        .record_saturated(saturated),.record_sequence(seq),.word_valid(valid),.word_count,.status());
    logic join_published,join_saturated,join_valid,join_read;
    logic [26:0] join_cycles,join_word;
    logic [31:0] join_sequence;
    logic [6:0] join_index;
    fes_dreamcast_gap_histogram #(.BUCKET_BITS(5),.BAND_CYCLES(JOIN_BAND_CYCLES)) joined(
        .clk(cpu_clk),.reset,.cancel,.begin_gap(gap_begin),.end_gap(gap_end),.bucket(aligned_join),
        .release_record,.clear_status(1'b0),.read_word(join_read),.read_index(join_index),
        .counting(),.published(join_published),.record_cycles(join_cycles),
        .record_saturated(join_saturated),.record_sequence(join_sequence),
        .word_valid(join_valid),.word_count(join_word),.status());
    logic [15:0][31:0] cpu_profile;
    logic cpu_profile_bad;
    fes_dreamcast_gap_cpu_profile profile(.cpu_clk,.cpu_reset(reset),.cpu_bus_edge,
        .begin_gap(gap_begin),.end_gap(gap_end),.cancel,.counting,.published,
        .retire(cpu_roles[6]),.asleep(cpu_roles[5]),.fp_wait(cpu_roles[4]),
        .sq_wait(cpu_roles[3]),.owned_wram(cpu_roles[2]),.owned_peripheral(cpu_roles[1]),
        .fetch_wait(cpu_roles[0]),.holly_events,.cpu_irq_take(irq_take),
        .eligible_vblank(vblank),.eligible_other(other),.sleep_exit,
        .words(cpu_profile),.bad(cpu_profile_bad));
    fes_dreamcast_gap_cpu_transport transport(.cpu_clk,.cpu_reset(reset),.gap_end,.gap_begin,
        .gap_cancel(cancel),.hist_counting(counting),.hist_published(published),
        .hist_cycles(cycles),.hist_word(word_count),.hist_valid(valid),.hist_saturated(saturated),
        .hist_overlap_admit(admit_overlap),.hist_overlap_ack(ack_overlap),
        .hist_sequence(seq),.hist_read(read_word),.hist_release(release_record),.hist_index(index),
        .join_published,.join_cycles,.join_word,.join_valid,.join_saturated,.join_sequence,
        .join_read,.join_index,
        .cpu_profile,.cpu_profile_bad,.holly_clk,.holly_reset(reset),.pair_valid,
        .pair_done_request,.pair_next_request,.pair_ticks,.select_trace,
        .selected_index,.trace_index,.trace_value);
endmodule
