// SPDX-License-Identifier: MIT
// C&T CS8221 data book, 82C211 sections 1.2.3 and 1.9 (pp. 22, 37).
// PIT1 runs independently of the processor. A request survives a busy
// bus. Once granted, REF occupies four SYSCLKs in the timing diagram.
module pc286_neat_refresh (
    input wire clk, reset, cpu_tick, pit_out1, hlda,
    output logic sysclk, hold, active
);
    logic previous, pending;
    logic [1:0] remaining;
    always_ff @(posedge clk) begin
        if (reset) begin
            previous <= 0;
            pending <= 0;
            hold <= 0;
            active <= 0;
            remaining <= 0;
            sysclk <= 0;
        end else begin
            previous <= pit_out1;
            if (cpu_tick) sysclk <= !sysclk;
            if (cpu_tick && !sysclk) begin
                if (active) begin
                    if (remaining == 0) begin
                        hold <= 0;
                        active <= 0;
                    end else remaining <= remaining - 1'd1;
                end else if (hold && hlda) begin
                    active <= 1;
                    remaining <= 3;
                end else if (!hold && pending) begin
                    hold <= 1;
                    pending <= 0;
                end
            end
            if (pit_out1 && !previous) pending <= 1;
        end
    end
endmodule
