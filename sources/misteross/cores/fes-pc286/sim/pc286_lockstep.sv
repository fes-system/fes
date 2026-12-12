// SPDX-License-Identifier: MIT

// Bind to the ordinary RTL bench. Drive the generated netlist from the
// very same interrupt, HOLD and buffered READY inputs on every edge.
module pc286_lockstep (
    input wire clk, reset, cpu_tick, intr, hold, ready,
    input wire [15:0] rdata,
    input wire transfer, cycle_complete, hlda, halted, unsupported,
    input wire [1:0] phase, lanes,
    input wire [3:0] status,
    input wire [23:0] address,
    input wire [15:0] wdata, cs, ip, flags
);
    wire p_active, p_done, p_grant, p_halted, p_failed;
    wire [1:0] p_phase, p_lanes;
    wire [3:0] p_status;
    wire [23:0] p_address;
    wire [15:0] p_wdata, p_cs, p_ip, p_flags;
    pc286_pipeline staged (
        .clk(clk), .reset(reset), .cpu_tick(cpu_tick), .intr(intr), .hold(hold),
        .ready(ready), .rdata(rdata), .transfer(p_active), .cycle_complete(p_done),
        .hlda(p_grant), .halted(p_halted), .unsupported(p_failed),
        .phase(p_phase), .lanes(p_lanes), .status(p_status), .address(p_address),
        .wdata(p_wdata), .cs(p_cs), .ip(p_ip), .flags(p_flags)
    );

    always @(posedge clk) if (!reset) begin
        assert ({transfer, cycle_complete} == {p_active, p_done})
            else $fatal(1, "scheduled CPU changed the READY window");
        if (transfer || cpu_tick)
            assert ({status, address, lanes, wdata} == {p_status, p_address, p_lanes, p_wdata})
                else $fatal(1, "scheduled CPU changed the transfer descriptor");
        assert (hlda == p_grant && !(p_grant && transfer)) else $fatal(1, "incorrect bus grant");
        if (cpu_tick) begin
            assert (staged.initialized && staged.pending == 0) else $fatal(1, "overlapping guest ticks");
            assert ({phase, hlda, halted, unsupported} == {p_phase, p_grant, p_halted, p_failed})
                else $fatal(1, "scheduled CPU changed guest bus state");
            assert ({cs, ip, flags} == {p_cs, p_ip, p_flags})
                else $fatal(1, "scheduled CPU at %04h:%04h, expected %04h:%04h", p_cs, p_ip, cs, ip);
        end
    end
endmodule

bind pc286_native_cpu pc286_lockstep lockstep (
    .clk(clk), .reset(reset), .cpu_tick(cpu_tick), .intr(intr), .hold(hold), .ready(ready),
    .rdata(response_valid ? response_data : target_rdata), .transfer(transfer),
    .cycle_complete(cycle_complete), .hlda(hlda), .halted(halted), .unsupported(unsupported),
    .phase(phase), .lanes(lanes), .status(status), .address(address), .wdata(wdata),
    .cs(cpu.cs), .ip(cpu.ip), .flags(cpu.flags)
);
