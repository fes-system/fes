module fes_dreamcast_gap_cpu_profile (
    input logic cpu_clk, cpu_reset, cpu_bus_edge,
    input logic kick, tick_count, published,
    // These are pre-edge roles, not counters reconstructed from PC tags.
    input logic retire, asleep, fp_wait, sq_wait, owned_wram,
    input logic owned_peripheral, fetch_wait,
    input logic [3:0] holly_events, // W1C out,in; raw VBlank out,in
    input logic cpu_irq_take, eligible_vblank, eligible_other, sleep_exit,
    output logic [2:0] aligned_slot,
    output logic [7:0][26:0] counts
);
    logic [7:0] events, prior_events, aligned_events;
    logic [2:0] CPU_slot, prior_slot;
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
    end
    always_ff @(posedge cpu_clk) begin
        prior_slot<=CPU_slot;
        aligned_slot<=prior_slot;
        prior_events<=cpu_reset ? '0 : events;
        aligned_events<=cpu_reset ? '0 : prior_events;
        // IRQ and video events may coincide, so keep parallel counters.
        // Every increment shares the bounded 27-bit histogram window.
        if (cpu_reset) counts<='0;
        else if (kick) begin
            for(int i=0;i<8;i++) counts[i]<=27'(aligned_events[i]);
        end else if (tick_count) begin
            for(int i=0;i<8;i++) if (aligned_events[i]) counts[i]<=counts[i]+1'b1;
        end
    end
    assert property (@(posedge cpu_clk) disable iff(cpu_reset)
        published |=> $stable(counts));
endmodule
