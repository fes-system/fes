// SPDX-License-Identifier: MIT

// Exactly one active guest edge, including reset, without the replay ports.
// pc286_pipeline.py adds the commit input when it schedules the state update.
module pc286_step #(parameter bit PROTECTED_ENTRY = 0) (
    input  wire clk, reset, intr, hold, ready,
    input  wire [15:0] rdata,
    output wire grantable, halted, unsupported,
    output wire [1:0] phase, lanes,
    output wire [3:0] status,
    output wire [23:0] address,
    output wire [15:0] wdata, cs, ip, flags
);
    /* verilator lint_off PINCONNECTEMPTY */
    fes_286 #(.PROTECTED_ENTRY(PROTECTED_ENTRY)) cpu (
        .clk(clk), .reset(reset), .enable(1'b1), .intr(intr), .hold(hold),
        .hlda(), .grantable(grantable), .ready(ready), .rdata(rdata),
        .replay(1'b0), .replay_cs('0), .replay_ip('0), .replay_ss('0),
        .replay_ds('0), .replay_es('0), .replay_flags('0), .replay_gpr('0),
        .phase(phase), .status(status), .address(address), .lanes(lanes),
        .wdata(wdata), .cycle_complete(), .halted(halted), .unsupported(unsupported),
        .cs(cs), .ip(ip), .flags(flags), .al(), .cx(), .register_image()
    );
    /* verilator lint_on PINCONNECTEMPTY */
endmodule
