// SPDX-License-Identifier: MIT

// Guest-clock local bus. Address and lane outputs are the latched Ts values
// for the board adapter, not the physical address pins during Tc or Ti.
module fes_286_bus (
    input  wire        clk, reset, enable,
    input  wire        request,
    output wire        accept,
    input  wire [3:0]  req_status,
    input  wire [23:0] req_address,
    input  wire [1:0]  req_lanes,
    input  wire [15:0] req_wdata,
    input  wire        ready,
    output wire        complete,
    output logic [1:0] phase,       // 0 Ti, 1 Ts, 2 Tc
    output logic [3:0] status,      // owner of the latched address, not S0/S1 pins
    output logic [23:0] address,
    output logic [1:0] lanes,
    output logic [15:0] wdata
);
    localparam logic [1:0] TI = 0, TS = 1, TC = 2;

    assign complete = !reset && enable && phase == TC && ready;
    assign accept = !reset && enable && request && (phase == TI || complete);

    always_ff @(posedge clk) begin
        if (reset) begin
            phase <= TI;
            status <= 4'hf;
            address <= 0;
            lanes <= 0;
            wdata <= 0;
        end else if (accept) begin
            // The new address can reach Ts on the same boundary that
            // completes the last transfer. There is no intervening Ti.
            phase <= TS;
            status <= req_status;
            address <= req_address;
            lanes <= req_lanes;
            wdata <= req_wdata;
        end else if (enable && phase == TS) begin
            // HALT is a status notification, not a READY-qualified data cycle.
            phase <= status == 4'h4 ? TI : TC;
        end else if (complete) begin
            phase <= TI;
        end
    end
endmodule
