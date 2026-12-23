// SPDX-License-Identifier: MIT

// Put the native CPU and its local bus on the same fabric clock as the board.
// The target returns one response per descriptor while target_valid is high.
module pc286_native_cpu #(
    parameter integer FABRIC_HZ = 100_000_000,
    parameter bit PROTECTED_ENTRY = 0
) (
    input  wire        clk, reset, intr, hold,
    output wire        hlda,
    output wire        cpu_tick,
    output wire [1:0]  phase,
    output wire [3:0]  status,
    output wire [23:0] address, // Raw physical address before the board's A20 gate.
    output wire [1:0]  lanes,
    output wire [15:0] wdata,
    output wire        target_valid,
    input  wire        target_done,
    input  wire [15:0] target_rdata,
    output wire        cycle_complete,
    output wire        halted, unsupported
);
    wire transfer;
    wire enable;
    logic response_valid;
    logic [15:0] response_data;
    wire response_arriving = target_valid && target_done;
    wire ready = response_valid || response_arriving;

    pc386_rate #(.N(12_000_000), .D(FABRIC_HZ)) cpu_rate (
        .clk(clk), .reset(reset), .tick(enable)
    );
    assign cpu_tick = enable && !reset;
    assign target_valid = !reset && transfer && !response_valid;
    always_ff @(posedge clk) begin
        if (reset) begin
            response_valid <= 0;
            response_data <= 0;
        end else begin
            if (response_arriving) response_data <= target_rdata;
            // Wait for the core to consume READY. It holds the vector
            // acknowledge for a second Tc even if the device replies early.
            if (cycle_complete) response_valid <= 0;
            else if (response_arriving) response_valid <= 1;
        end
    end

    /* verilator lint_off PINCONNECTEMPTY */
`ifdef PC286_PIPELINE
    initial if (FABRIC_HZ != 100_000_000) $error("scheduled 286 requires a 100 MHz fabric");
    pc286_pipeline cpu (
        .clk(clk), .reset(reset), .cpu_tick(cpu_tick), .intr(intr), .hold(hold), .hlda(hlda),
        .ready(ready), .rdata(response_valid ? response_data : target_rdata),
        .phase(phase), .status(status), .address(address), .lanes(lanes), .transfer(transfer),
        .wdata(wdata), .cycle_complete(cycle_complete), .halted(halted), .unsupported(unsupported),
        .cs(), .ip(), .flags()
    );
`else
    assign transfer = phase == 2'd2;
    // AT shutdown resets only the processor. Let the status cycle
    // finish on a guest clock and leave RAM, CMOS and devices running.
    wire shutdown = PROTECTED_ENTRY && phase == 1 && status == 4 && !address[1];
    fes_286 #(.PROTECTED_ENTRY(PROTECTED_ENTRY)) cpu (
        .clk(clk), .reset(reset || (cpu_tick && shutdown)), .enable(cpu_tick), .intr(intr), .hold(hold), .hlda(hlda), .grantable(),
        .replay(1'b0), .replay_cs(16'd0), .replay_ip(16'd0),
        .replay_ds(16'd0), .replay_ss(16'd0), .replay_es(16'd0), .replay_flags(16'd0),
        .replay_gpr(128'd0), .register_image(),
        .ready(ready), .rdata(response_valid ? response_data : target_rdata),
        .phase(phase), .status(status), .address(address), .lanes(lanes),
        .wdata(wdata), .cycle_complete(cycle_complete),
        .halted(halted), .unsupported(unsupported),
        .al(), .cx(), .cs(), .ip(), .flags()
    );
`endif
    /* verilator lint_on PINCONNECTEMPTY */
endmodule
