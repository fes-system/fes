// SPDX-License-Identifier: GPL-2.0-or-later
// Behavioral model for legacy Altera native parallel DPS IOPLL port timing.
module fes_sim_native_dps_iopll #(
    parameter integer DONE_LATENCY_CYCLES = 4
) (
    input  wire       scanclk,
    input  wire       rst_n,
    input  wire       locked,
    input  wire       dps_phase_en,
    input  wire       dps_up_dn,
    input  wire [4:0] dps_cnt_sel,
    input  wire [2:0] dps_num_phase_shifts,
    output reg        dps_phase_done,
    output reg signed [31:0] net_phase_steps,
    output reg [31:0] shift_events
);
    reg [3:0] busy_cnt = 4'd0;
    reg       shifting = 1'b0;

    always @(posedge scanclk or negedge rst_n) begin
        if (!rst_n) begin
            dps_phase_done  <= 1'b1;
            net_phase_steps <= 32'sd0;
            shift_events    <= 32'd0;
            busy_cnt        <= 4'd0;
            shifting        <= 1'b0;
        end else if (!locked) begin
            dps_phase_done <= 1'b0;
            shifting       <= 1'b0;
            busy_cnt       <= 4'd0;
        end else if (!shifting) begin
            dps_phase_done <= 1'b1;
            if (dps_phase_en) begin
                dps_phase_done <= 1'b0;
                shifting       <= 1'b1;
                busy_cnt       <= DONE_LATENCY_CYCLES[3:0] - 4'd1;
                shift_events   <= shift_events + 32'd1;
                if (dps_up_dn)
                    net_phase_steps <= net_phase_steps + $signed({29'd0, dps_num_phase_shifts});
                else
                    net_phase_steps <= net_phase_steps - $signed({29'd0, dps_num_phase_shifts});
            end
        end else begin
            if (busy_cnt == 4'd0) begin
                shifting       <= 1'b0;
                dps_phase_done <= 1'b1;
            end else begin
                busy_cnt <= busy_cnt - 4'd1;
            end
        end
    end
endmodule
