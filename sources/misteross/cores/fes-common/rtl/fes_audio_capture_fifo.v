// SPDX-License-Identifier: GPL-2.0-or-later
// Single-clock synchronous 48 kHz stereo signed-16 PCM capture FIFO (FPGA -> CPU).
// Infers one M20K/M10K RAM block with zero read-during-write address collisions.
// Captures one {left_sample, right_sample} word on each push_tick (e.g. synchronized
// I2S LRCLK rising edge). On full, drops the incoming sample and latches overflow
// until rst or clear. Reading while empty returns 32'd0 without underflowing.
module fes_audio_capture_fifo #(
    parameter integer DEPTH = 2048
) (
    input  wire        clk,
    input  wire        rst,
    input  wire        clear,
    input  wire        push_tick,
    input  wire [15:0] left_sample,
    input  wire [15:0] right_sample,
    input  wire        pop_valid,
    output reg  [31:0] pop_data = 32'd0,
    output wire [11:0] level,
    output wire        full,
    output wire        empty,
    output reg         overflow = 1'b0
);
    localparam integer ADDR_BITS = $clog2(DEPTH);

    (* ramstyle = "M20K" *) reg [31:0] mem [0:DEPTH-1];
    reg [ADDR_BITS-1:0] wr_ptr = {ADDR_BITS{1'b0}};
    reg [ADDR_BITS-1:0] rd_ptr = {ADDR_BITS{1'b0}};
    reg [11:0] count = 12'd0;

    assign full  = (count == DEPTH[11:0]);
    assign empty = (count == 12'd0);
    assign level = count;

    wire push_accept = push_tick && !full && !clear && !rst;
    wire pop_accept  = pop_valid && !empty && !clear && !rst;

    always @(posedge clk) begin
        if (rst || clear) begin
            wr_ptr   <= {ADDR_BITS{1'b0}};
            rd_ptr   <= {ADDR_BITS{1'b0}};
            count    <= 12'd0;
            pop_data <= 32'd0;
            overflow <= 1'b0;
        end else begin
            if (push_accept) begin
                mem[wr_ptr] <= {left_sample, right_sample};
                wr_ptr      <= wr_ptr + {{(ADDR_BITS-1){1'b0}}, 1'b1};
            end else if (push_tick && full) begin
                overflow <= 1'b1;
            end

            if (pop_accept) begin
                pop_data <= mem[rd_ptr];
                rd_ptr   <= rd_ptr + {{(ADDR_BITS-1){1'b0}}, 1'b1};
            end else if (pop_valid) begin
                pop_data <= 32'd0;
            end

            case ({push_accept, pop_accept})
                2'b10:   count <= count + 12'd1;
                2'b01:   count <= count - 12'd1;
                default: count <= count;
            endcase
        end
    end
endmodule
