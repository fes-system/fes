// SPDX-License-Identifier: GPL-2.0-or-later
// Portable native Dynamic Phase Shift (DPS) PHY adapter for Altera IOPLLs / PLLs
// exposing dps_phase_en / dps_up_dn / dps_cnt_sel / dps_num_phase_shifts /
// dps_phase_done (Cyclone V, Arria 10, Stratix 10, Agilex 7).
//
// Translates single-step handshake (step_req/step_updn -> step_ack) from
// fes_dps_frac_stepper into the standard Altera DPS pulse protocol.
module fes_dps_native_phy #(
    parameter integer CNT_SEL_WIDTH              = 5,
    parameter [CNT_SEL_WIDTH-1:0] CNT_SEL        = {CNT_SEL_WIDTH{1'b0}},
    parameter         POSITIVE_SHIFT_LOWERS_FREQ = 1'b1
) (
    input  wire                     clk,
    input  wire                     rst_n,
    input  wire                     pll_locked,
    input  wire                     step_req,
    input  wire                     step_updn,
    output reg                      step_ack,
    output wire                     busy,
    output reg                      dps_phase_en,
    output reg                      dps_up_dn,
    output wire [CNT_SEL_WIDTH-1:0] dps_cnt_sel,
    output wire [2:0]               dps_num_phase_shifts,
    input  wire                     dps_phase_done
);
    localparam [1:0] ST_IDLE      = 2'd0,
                     ST_PULSE     = 2'd1,
                     ST_WAIT_LOW  = 2'd2,
                     ST_WAIT_HIGH = 2'd3;

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] lock_sync = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] done_sync = 2'b00;

    always @(posedge clk or negedge rst_n) begin
        if (!rst_n) begin
            lock_sync <= 2'b00;
            done_sync <= 2'b00;
        end else begin
            lock_sync <= {lock_sync[0], pll_locked};
            done_sync <= {done_sync[0], dps_phase_done};
        end
    end

    assign dps_cnt_sel          = CNT_SEL;
    assign dps_num_phase_shifts = 3'd1;

    reg [1:0] state = ST_IDLE;
    assign busy = (state != ST_IDLE) || !lock_sync[1];

    always @(posedge clk or negedge rst_n) begin
        if (!rst_n) begin
            state        <= ST_IDLE;
            step_ack     <= 1'b0;
            dps_phase_en <= 1'b0;
            dps_up_dn    <= 1'b0;
        end else begin
            step_ack     <= 1'b0;
            dps_phase_en <= 1'b0;

            if (!lock_sync[1]) begin
                state <= ST_IDLE;
            end else begin
                case (state)
                    ST_IDLE: begin
                        if (step_req && !step_ack) begin
                            dps_up_dn    <= POSITIVE_SHIFT_LOWERS_FREQ ? ~step_updn : step_updn;
                            dps_phase_en <= 1'b1;
                            state        <= ST_PULSE;
                        end
                    end

                    ST_PULSE: begin
                        // Hold phase_en=1 for 1 full cycle cleanly before observing phase_done.
                        state <= ST_WAIT_LOW;
                    end

                    ST_WAIT_LOW: begin
                        if (!done_sync[1])
                            state <= ST_WAIT_HIGH;
                    end

                    ST_WAIT_HIGH: begin
                        if (done_sync[1]) begin
                            step_ack <= 1'b1;
                            state    <= ST_IDLE;
                        end
                    end
                endcase
            end
        end
    end
endmodule
