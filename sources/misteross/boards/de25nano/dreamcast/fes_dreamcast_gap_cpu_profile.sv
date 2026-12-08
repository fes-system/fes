module fes_dreamcast_gap_cpu_profile #(
    parameter int W=27
) (
    input logic cpu_clk, cpu_reset, cpu_bus_edge,
    input logic begin_gap, end_gap, cancel, counting, published,
    // These are pre-edge roles, not counters reconstructed from PC tags.
    input logic retire, asleep, fp_wait, sq_wait, owned_wram,
    input logic owned_peripheral, fetch_wait,
    input logic [3:0] holly_events, // W1C out,in; raw VBlank out,in
    input logic cpu_irq_take, eligible_vblank, eligible_other, sleep_exit,
    output logic [15:0][31:0] words,
    output logic bad
);
    logic [15:0][W-1:0] counts;
    logic [7:0] events, prior_events, aligned_events;
    logic [2:0] CPU_slot, prior_slot, aligned_slot;
    logic [15:0] add_mask;
    wire start_record=begin_gap && !end_gap && !cancel && !counting && !published;
    wire count_record=counting && !begin_gap && !end_gap && !cancel;
    always_comb begin
        if      (retire) CPU_slot=0;
        else if (asleep) CPU_slot=1;
        else if (fp_wait) CPU_slot=2;
        else if (sq_wait) CPU_slot=3;
        else if (owned_wram) CPU_slot=4;
        else if (owned_peripheral) CPU_slot=5;
        else if (fetch_wait) CPU_slot=6;
        else CPU_slot=7;
        // Ambiguity is explicit. Eligibility excludes masked priority levels
        // and must use the level actually selected for the accepted IRQ.
        events={sleep_exit, cpu_irq_take && eligible_vblank && eligible_other,
                cpu_irq_take && eligible_vblank && !eligible_other,
                cpu_irq_take, holly_events & {4{cpu_bus_edge}}};
        add_mask={aligned_events,8'b1 << aligned_slot};
        for(int i=0;i<16;i++) words[i]=32'(counts[i]);
    end
    always_ff @(posedge cpu_clk) begin
        prior_slot<=CPU_slot;
        aligned_slot<=prior_slot;
        prior_events<=cpu_reset ? '0 : events;
        aligned_events<=cpu_reset ? '0 : prior_events;
        if(cpu_reset) begin
            bad<=0;
            counts<='0;
        end else if(start_record) begin
            bad<=0;
            for(int i=0;i<16;i++) counts[i]<=W'(add_mask[i]);
        end else if(count_record) begin
            for(int i=0;i<16;i++) if(add_mask[i]) begin
                if(&counts[i]) bad<=1;
                else counts[i]<=counts[i]+1'b1;
            end
        end
    end
    assert property (@(posedge cpu_clk) disable iff(cpu_reset)
        published |=> $stable({words,bad}));
endmodule
