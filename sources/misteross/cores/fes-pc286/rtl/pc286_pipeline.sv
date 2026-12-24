// SPDX-License-Identifier: MIT

// One 12 MHz guest edge in the 100 MHz system domain. The transition
// network has up to six register boundaries. Hold both the old state and
// the sampled inputs steady until the seventh edge writes the new state.
module pc286_pipeline (
    input  wire clk, reset, cpu_tick, intr, hold, ready,
    input  wire [15:0] rdata,
    output logic hlda,
    output wire cycle_complete, halted, unsupported,
    output logic transfer,
    output wire [1:0] phase, lanes,
    output wire [3:0] status,
    output wire [23:0] address,
    output wire [15:0] wdata, cs, ip, flags
);
    localparam logic [1:0] TS = 1, TC = 2;
    localparam logic [3:0] INTA = 0, HALT = 4;
    logic [6:0] pending;
    logic initialized, sampled_reset, sampled_ready, sampled_intr, sampled_hold, vector_first;
    logic [15:0] sampled_data;
    wire commit = pending[6];
    wire grantable, stopped, failed;

    // The next HLDA depends only on committed state. Expose the change
    // on the guest edge, before the next scheduled state commits.
    assign halted = !reset && initialized && stopped;
    assign unsupported = !reset && initialized && failed;
    assign cycle_complete = cpu_tick && transfer && ready && !vector_first;
    always_ff @(posedge clk) begin
        if (reset) begin
            // The reset transition must itself traverse the full pipeline,
            // even if reset only lasts one fabric edge.
            pending <= 7'd1;
            initialized <= 0;
            sampled_reset <= 1;
            sampled_ready <= 0;
            sampled_intr <= 0;
            sampled_hold <= 0;
            sampled_data <= 0;
            transfer <= 0;
            hlda <= 0;
            vector_first <= 0;
        end else begin
            pending <= {pending[5:0], cpu_tick};
            if (commit) initialized <= 1;
            if (cpu_tick) begin
                hlda <= grantable;
                // Ts status 4 with A1 clear is shutdown, not HLT. Sample
                // CPU reset in place of that guest edge, preserving AT state.
                sampled_reset <= phase == TS && status == HALT && !address[1];
                sampled_ready <= ready;
                sampled_intr <= intr;
                sampled_hold <= hold;
                sampled_data <= rdata;
                // The descriptor is already stable in Ts. Open Tc on the
                // original edge so the target gets its full READY window.
                transfer <= (phase == TS && status != HALT) || (phase == TC && !cycle_complete);
                // The second interrupt acknowledge has a mandatory extra Tc.
                vector_first <= phase == TS && status == INTA && lanes[0];
            end
        end
    end

    pc286_step step (
        .clk(clk), .commit(commit), .reset(sampled_reset), .intr(sampled_intr),
        .hold(sampled_hold), .ready(sampled_ready), .rdata(sampled_data),
        .grantable(grantable), .halted(stopped), .unsupported(failed),
        .phase(phase), .status(status), .address(address), .lanes(lanes),
        .wdata(wdata), .cs(cs), .ip(ip), .flags(flags)
    );
endmodule
