// SPDX-License-Identifier: GPL-2.0-or-later
// Bresenham fractional phase-stepping accumulator for Dynamic Phase Shift (DPS)
// fractional frequency synthesis.
//
// Each tick where (acc + step_num >= step_den) emits a single 1/8-VCO-period
// phase shift request and updates absolute wrapped (counter_preset, phase_mux)
// state modulo (8 * C_DIV) for Agilex 5 HVIO C-counter phase registers as well
// as step_updn for native DPS ports.
//
// Polarity:
//   updn == 1: advance clock edge earlier (shorten average period, raise freq).
//   updn == 0: delay clock edge later   (lengthen average period, lower freq).
module fes_dps_frac_stepper #(
    parameter integer C_DIV               = 83,
    parameter integer ACC_WIDTH           = 32,
    parameter [2:0]   INIT_PHASE_MUX      = 3'd0,
    parameter [7:0]   INIT_COUNTER_PRESET = 8'd1,
    parameter         ADVANCE_IS_UPDN     = 1'b1
) (
    input  wire                  clk,
    input  wire                  rst_n,
    input  wire                  enable,
    input  wire                  updn,
    input  wire [ACC_WIDTH-1:0]  step_num,
    input  wire [ACC_WIDTH-1:0]  step_den,
    output reg                   step_req,
    output reg                   step_updn,
    output reg  [2:0]            phase_mux,
    output reg  [7:0]            counter_preset,
    input  wire                  step_ack,
    output reg  [31:0]           step_count,
    output reg                   overrun
);
    localparam [7:0] C_DIV_U8 = C_DIV[7:0];

    reg [ACC_WIDTH:0] acc = {(ACC_WIDTH+1){1'b0}};

    wire valid_ratio = (step_den != {ACC_WIDTH{1'b0}}) &&
                       (step_num != {ACC_WIDTH{1'b0}}) &&
                       (step_num < step_den);

    wire [ACC_WIDTH:0] sum = acc + {1'b0, step_num};
    wire               hit = enable && valid_ratio && (sum >= {1'b0, step_den});

    always @(posedge clk or negedge rst_n) begin
        if (!rst_n) begin
            acc            <= {(ACC_WIDTH+1){1'b0}};
            step_req       <= 1'b0;
            step_updn      <= ADVANCE_IS_UPDN ? updn : ~updn;
            phase_mux      <= INIT_PHASE_MUX;
            counter_preset <= INIT_COUNTER_PRESET;
            step_count     <= 32'd0;
            overrun        <= 1'b0;
        end else begin
            if (step_ack && step_req)
                step_req <= 1'b0;

            if (!enable || !valid_ratio) begin
                acc <= {(ACC_WIDTH+1){1'b0}};
            end else begin
                if (hit)
                    acc <= sum - {1'b0, step_den};
                else
                    acc <= sum;
            end

            if (hit) begin
                if (step_req && !step_ack) begin
                    overrun <= 1'b1;
                end else begin
                    step_req   <= 1'b1;
                    step_updn  <= ADVANCE_IS_UPDN ? updn : ~updn;
                    step_count <= step_count + 32'd1;
                    if (!updn) begin
                        // Delay edge (+T_VCO/8): lengthens period, lowers frequency.
                        if (phase_mux == 3'd7) begin
                            phase_mux <= 3'd0;
                            counter_preset <= (counter_preset >= C_DIV_U8) ? 8'd1
                                                                           : (counter_preset + 8'd1);
                        end else begin
                            phase_mux <= phase_mux + 3'd1;
                        end
                    end else begin
                        // Advance edge (-T_VCO/8): shortens period, raises frequency.
                        if (phase_mux == 3'd0) begin
                            phase_mux <= 3'd7;
                            counter_preset <= (counter_preset <= 8'd1) ? C_DIV_U8
                                                                       : (counter_preset - 8'd1);
                        end else begin
                            phase_mux <= phase_mux - 3'd1;
                        end
                    end
                end
            end
        end
    end
endmodule
