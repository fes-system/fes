// SPDX-License-Identifier: GPL-2.0-or-later
// Single-clock synchronous 48 kHz stereo signed-16 PCM FIFO for MENU UI sounds.
// Infers one M20K/M10K RAM block with zero read-during-write address collisions.
// Default pacing: 3 / 6250 * 100 MHz = 48,000.000 Hz exact.
// (For 74.25 MHz DE10/pixel_clk: SAMPLE_INC=8, SAMPLE_MOD=12375.)
module fes_menu_audio_fifo #(
    parameter integer DEPTH = 2048,
    parameter integer SAMPLE_INC = 3,
    parameter integer SAMPLE_MOD = 6250,
    parameter [0:0]   USE_EXT_POP = 1'b0
) (
    input  wire        clk,
    input  wire        rst,
    input  wire        clear,
    input  wire        ext_pop,
    input  wire        push_valid,
    input  wire [31:0] push_data,
    output reg  [15:0] left_sample = 16'd0,
    output reg  [15:0] right_sample = 16'd0,
    output wire [11:0] level,
    output wire        full,
    output wire        empty,
    output wire        active
);
    localparam integer ADDR_BITS = $clog2(DEPTH);
    localparam [15:0] INC_W = SAMPLE_INC[15:0];
    localparam [15:0] MOD_W = SAMPLE_MOD[15:0];
    localparam [15:0] THRESH_W = MOD_W - INC_W;

    (* ramstyle = "M20K" *) reg [31:0] mem [0:DEPTH-1];
    reg [ADDR_BITS-1:0] wr_ptr = {ADDR_BITS{1'b0}};
    reg [ADDR_BITS-1:0] rd_ptr = {ADDR_BITS{1'b0}};
    reg [11:0] count = 12'd0;
    reg [15:0] phase_acc = 16'd0;
    reg [31:0] mem_q = 32'd0;
    reg pop_valid = 1'b0;
    // Keep active high for 3 output sample frames after the last pop so the
    // downstream fes_audio_output CDC handshake and fes_audio_i2s serializer
    // finish emitting the final sample and a trailing zero frame before hold.
    reg [1:0] drain_cnt = 2'd0;

    assign full   = (count == DEPTH[11:0]);
    assign empty  = (count == 12'd0);
    assign level  = count;
    assign active = !empty || pop_valid || (drain_cnt != 2'd0);

    wire sample_tick = USE_EXT_POP ? ext_pop : (phase_acc >= THRESH_W);
    wire push_accept = push_valid && !full && !clear && !rst;
    wire pop_accept  = sample_tick && !empty && !clear && !rst;

    always @(posedge clk) begin
        if (rst || clear) begin
            wr_ptr       <= {ADDR_BITS{1'b0}};
            rd_ptr       <= {ADDR_BITS{1'b0}};
            count        <= 12'd0;
            phase_acc    <= 16'd0;
            pop_valid    <= 1'b0;
            drain_cnt    <= 2'd0;
            left_sample  <= 16'd0;
            right_sample <= 16'd0;
        end else begin
            if (!USE_EXT_POP) begin
                if (sample_tick) begin
                    phase_acc <= phase_acc + INC_W - MOD_W;
                end else begin
                    phase_acc <= phase_acc + INC_W;
                end
            end

            if (push_accept) begin
                mem[wr_ptr] <= push_data;
                wr_ptr      <= wr_ptr + {{(ADDR_BITS-1){1'b0}}, 1'b1};
            end

            if (pop_accept) begin
                mem_q     <= mem[rd_ptr];
                rd_ptr    <= rd_ptr + {{(ADDR_BITS-1){1'b0}}, 1'b1};
                pop_valid <= 1'b1;
            end else begin
                pop_valid <= 1'b0;
            end

            case ({push_accept, pop_accept})
                2'b10:   count <= count + 12'd1;
                2'b01:   count <= count - 12'd1;
                default: count <= count;
            endcase

            if (pop_valid) begin
                left_sample  <= mem_q[31:16];
                right_sample <= mem_q[15:0];
                drain_cnt    <= 2'd3;
            end else if (sample_tick && empty) begin
                left_sample  <= 16'd0;
                right_sample <= 16'd0;
                if (drain_cnt != 2'd0) begin
                    drain_cnt <= drain_cnt - 2'd1;
                end
            end
        end
    end
endmodule
