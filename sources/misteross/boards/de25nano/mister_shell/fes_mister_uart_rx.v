// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.2: the core's UART_TXD, received 8N1 at upstream's
// default 115200 baud on the board's peripheral clock (clk_sys, 100 MHz),
// into a 256-byte FIFO that the host drains through the UART register.
//
// UART_TXD comes from the core in whatever clock the core drives it from, so
// it enters through a two-register synchroniser (the only crossing here; the
// shell's SDC cuts its first register). A byte whose stop bit is low is
// dropped. A byte that arrives while the FIFO is full is dropped and sets
// overflow, which the next pop reports and clears.
module fes_mister_uart_rx #(
    parameter integer CLOCK_HZ = 100_000_000,
    parameter integer BAUD = 115_200
) (
    input  wire       clk,
    input  wire       reset_n,
    input  wire       txd,
    input  wire       pop,
    output wire       valid,
    output wire [7:0] data,
    output reg        overflow = 1'b0,
    output wire       diag_valid,               // SCRATCH: each byte as it comes
    output wire [7:0] diag_data
);
    localparam integer DIVISOR = (CLOCK_HZ + BAUD / 2) / BAUD;
    localparam integer HALF = DIVISOR / 2;

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] txd_sync = 2'b11;
    always @(posedge clk) txd_sync <= {txd_sync[0], txd};
    wire line = txd_sync[1];

    reg [15:0] count = 16'd0;
    reg [3:0] bit_index = 4'd0;  // 0 idle, 1 start, 2..9 data, 10 stop
    reg [7:0] shift = 8'd0;
    reg got = 1'b0;

    reg [7:0] fifo [0:255];
    reg [8:0] wr = 9'd0, rd = 9'd0;
    wire empty = wr == rd;
    wire full = wr[7:0] == rd[7:0] && wr[8] != rd[8];
    assign valid = !empty;
    assign data = fifo[rd[7:0]];
    assign diag_valid = got;
    assign diag_data = shift;

    always @(posedge clk or negedge reset_n) begin
        if (!reset_n) begin
            count <= 16'd0;
            bit_index <= 4'd0;
            got <= 1'b0;
            wr <= 9'd0;
            rd <= 9'd0;
            overflow <= 1'b0;
        end else begin
            got <= 1'b0;
            if (bit_index == 4'd0) begin
                if (!line) begin bit_index <= 4'd1; count <= HALF[15:0]; end
            end else if (count != 16'd0) begin
                count <= count - 16'd1;
            end else begin
                count <= DIVISOR[15:0] - 16'd1;
                if (bit_index == 4'd1) begin
                    // Mid start bit: a glitch shorter than half a bit is not a byte.
                    bit_index <= line ? 4'd0 : 4'd2;
                end else if (bit_index != 4'd10) begin
                    shift <= {line, shift[7:1]};
                    bit_index <= bit_index + 4'd1;
                end else begin
                    got <= line;
                    bit_index <= 4'd0;
                end
            end
            if (pop && !empty) begin
                rd <= rd + 9'd1;
                overflow <= 1'b0;
            end
            if (got) begin
                if (full) overflow <= 1'b1;
                else wr <= wr + 9'd1;
            end
        end
    end
    always @(posedge clk) if (got && !full) fifo[wr[7:0]] <= shift;
endmodule
