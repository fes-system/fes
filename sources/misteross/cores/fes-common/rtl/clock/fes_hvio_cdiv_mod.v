// SPDX-License-Identifier: GPL-2.0-or-later
// Bresenham integer C-counter divider modulator for glitch-free fractional
// clock synthesis on Agilex 5 HVIO I/O PLLs.
//
// Alternates an HVIO I/O PLL C counter between C and C+1 across fixed-length
// slots of SLOT_CYCLES `clk` cycles (where SLOT_CYCLES * clk_ratio * T_VCO is an
// exact integer multiple of (C+1) * T_VCO) using delta = 0 or 1 on low_count.
module fes_hvio_cdiv_mod #(
    parameter integer SLOT_CYCLES = 21,
    parameter integer ACC_WIDTH   = 32
) (
    input  wire                  clk,
    input  wire                  rst_n,
    input  wire                  enable,
    input  wire [ACC_WIDTH-1:0]  mod_num,
    input  wire [ACC_WIDTH-1:0]  mod_den,
    output reg                   step_req,
    output reg  [7:0]            c_delta,
    input  wire                  step_ack,
    output reg  [31:0]           step_count,
    output reg                   overrun
);
    localparam [15:0] SLOT_LAST = SLOT_CYCLES[15:0] - 16'd1;

    reg [15:0]        slot_cnt = 16'd0;
    reg [ACC_WIDTH:0] acc      = {(ACC_WIDTH+1){1'b0}};
    reg               cur_hi   = 1'b0;

    wire valid_ratio = (mod_den != {ACC_WIDTH{1'b0}}) &&
                       (mod_num != {ACC_WIDTH{1'b0}}) &&
                       (mod_num < mod_den);
    wire [ACC_WIDTH:0] sum = acc + {1'b0, mod_num};
    wire               hit = enable && valid_ratio && (sum >= {1'b0, mod_den});

    always @(posedge clk or negedge rst_n) begin
        if (!rst_n) begin
            slot_cnt   <= 16'd0;
            acc        <= {(ACC_WIDTH+1){1'b0}};
            cur_hi     <= 1'b0;
            step_req   <= 1'b0;
            c_delta    <= 8'd0;
            step_count <= 32'd0;
            overrun    <= 1'b0;
        end else begin
            if (step_ack && step_req)
                step_req <= 1'b0;

            if (slot_cnt == SLOT_LAST) begin
                slot_cnt <= 16'd0;
                if (!enable || !valid_ratio) begin
                    acc <= {(ACC_WIDTH+1){1'b0}};
                end else if (hit) begin
                    acc <= sum - {1'b0, mod_den};
                end else begin
                    acc <= sum;
                end

                if (hit != cur_hi) begin
                    if (step_req && !step_ack) begin
                        overrun <= 1'b1;
                    end else begin
                        cur_hi     <= hit;
                        c_delta    <= hit ? 8'd1 : 8'd0;
                        step_req   <= 1'b1;
                        step_count <= step_count + 32'd1;
                    end
                end
            end else begin
                slot_cnt <= slot_cnt + 16'd1;
            end
        end
    end
endmodule
