// SPDX-License-Identifier: GPL-3.0-or-later
// The SCC68070 UART. SCC68070 data sheet section 11.
//
// `tick` is one clk-wide pulse for each period of the UART's clock: a quarter
// of the crystal frequency on the part, or the XCKI pin. A bit lasts the
// divisor of data sheet table 59 in ticks, so 4096 ticks at 1200 baud.
//
// Registers, one byte each, by offset from $80002011 in steps of two:
//   0 UMR mode   1 USR status   2 UCSR clock select   3 UCR command
//   4 UTHR transmit holding     5 URHR receive holding
//
// The data sheet leaves these open; the choices are marked CHOICE below.
//   - Table 62 prints 00 as "enable" and 01 as "disable". That is not
//     followed: 01 enables, 10 disables and 00 changes nothing, as on the
//     SCN2681. CD-i system ROMs write $05 to UCR and then wait for TXRDY,
//     and write $2A, $3A and $4A to stop both sides; and the text says
//     reset clears USR, which a transmitter enabled by reset would not.
//     11 changes nothing. The two reset commands also disable their side.
//   - What raises the interrupt requests: the receiver's when RXRDY sets,
//     the transmitter's when TXRDY sets.
//   - CS (external clock) is stored; the machine chooses what `tick` is.
//   - Auto echo and remote loopback both send RXD straight to TXD.
module fes_68070_uart (
    input  logic        clk,
    input  logic        reset,
    input  logic        tick,

    input  logic [2:0]  addr,
    input  logic        wr,
    input  logic        rd,                // a read this clock: URHR has side effects
    input  logic [7:0]  wdata,
    output logic [7:0]  rdata,

    input  logic        rxd,
    output logic        txd,
    input  logic        cts_n,
    output logic        rx_irq, tx_irq     // one clk each
);
    logic [7:0] mode, clock_select, command;
    logic       brk, fe, pe, oe, rx_ready;
    logic       sending_break;

    logic tx_enabled, rx_enabled;
    wire eight = mode[0];
    wire parity_on = mode[3];
    wire local_loop = mode[7:6] == 2'b10;
    wire echo = mode[6];                              // auto echo, remote loopback

    function automatic logic [16:0] divisor(input logic [2:0] select);
        case (select)
            3'd0: return 17'd65536;
            3'd1: return 17'd32768;
            3'd2: return 17'd16384;
            3'd3: return 17'd4096;
            3'd4: return 17'd2048;
            3'd5: return 17'd1024;
            3'd6: return 17'd512;
            default: return 17'd256;
        endcase
    endfunction

    // ---- Transmitter.
    logic [7:0]  tx_hold;
    logic        tx_full;                  // the holding register has a character
    logic [10:0] tx_shift;                 // sent low bit first; ones behind it
    logic [3:0]  tx_bits;                  // bits still to send, the current one included
    logic [16:0] tx_count;
    logic        tx_line;
    wire tx_ready = tx_enabled && !tx_full;
    wire tx_empty = tx_enabled && !tx_full && tx_bits == 4'd0;
    logic tx_ready_q;

    wire tx_parity = ^(eight ? tx_hold : {1'b0, tx_hold[6:0]}) ^ !mode[2];
    wire serial_out = sending_break ? 1'b0 : tx_line;
    assign txd = echo ? rxd : local_loop ? 1'b1 : serial_out;

    // ---- Receiver.
    wire         rx_line = local_loop ? serial_out : rxd;
    logic [7:0]  rx_hold;
    logic [8:0]  rx_shift;
    logic [3:0]  rx_bits;                  // bits still to sample after the start bit
    logic        rx_busy, rx_wait_mark;
    logic [16:0] rx_count;
    wire [3:0]   frame_bits = 4'd7 + {3'd0, eight} + {3'd0, parity_on} + 4'd1;   // data, parity, one stop

    always_comb begin
        case (addr)
            3'd0: rdata = mode | 8'h20;
            3'd1: rdata = {brk, fe, pe, oe, tx_empty, tx_ready, 1'b1, rx_ready};
            3'd2: rdata = clock_select | 8'h08;
            3'd3: rdata = command | 8'h80;
            3'd5: rdata = rx_hold;
            default: rdata = 8'd0;
        endcase
    end

    always_ff @(posedge clk) begin
        rx_irq <= 1'b0;
        tx_ready_q <= tx_ready;
        tx_irq <= tx_ready && !tx_ready_q;            // CHOICE: interrupt cause

        // Transmit: start, data, parity, stop bits, each a divisor of ticks.
        if (tick && tx_bits != 4'd0) begin
            if (tx_count != 17'd1) tx_count <= tx_count - 17'd1;
            else begin
                tx_count <= divisor(clock_select[2:0]);
                tx_bits <= tx_bits - 4'd1;
                tx_line <= tx_bits == 4'd1 ? 1'b1 : tx_shift[0];
                tx_shift <= {1'b1, tx_shift[10:1]};
            end
        end
        if (tx_bits == 4'd0 && tx_full && tx_enabled && !sending_break && (!mode[4] || !cts_n)) begin
            tx_full <= 1'b0;
            tx_line <= 1'b0;
            tx_count <= divisor(clock_select[2:0]);
            // After the start bit: data, parity if any, then ones for the stop bits.
            tx_shift <= eight ? {2'b11, parity_on ? tx_parity : 1'b1, tx_hold}
                              : {3'b111, parity_on ? tx_parity : 1'b1, tx_hold[6:0]};
            tx_bits <= 4'd1 + 4'd7 + {3'd0, eight} + {3'd0, parity_on} + 4'd1 + {3'd0, mode[1]};
        end

        // Receive: find the start bit's edge, sample each bit at its middle.
        if (!rx_enabled) rx_busy <= 1'b0;
        else if (rx_wait_mark) begin
            if (rx_line) rx_wait_mark <= 1'b0;
        end else if (!rx_busy) begin
            if (!rx_line) begin
                rx_busy <= 1'b1;
                rx_count <= divisor(clock_select[6:4]) + (divisor(clock_select[6:4]) >> 1);
                rx_bits <= frame_bits;
            end
        end else if (tick) begin
            if (rx_count != 17'd1) rx_count <= rx_count - 17'd1;
            else begin
                rx_count <= divisor(clock_select[6:4]);
                rx_shift <= {rx_line, rx_shift[8:1]};
                rx_bits <= rx_bits - 4'd1;
                if (rx_bits == 4'd1) begin
                    // rx_line is the stop bit; rx_shift holds the rest, last bit at the top.
                    logic [8:0] body;      // data in the low bits, parity above it
                    logic [7:0] data;
                    logic       parity_bit;
                    body = eight ? (parity_on ? rx_shift : {1'b0, rx_shift[8:1]})
                                 : (parity_on ? {1'b0, rx_shift[8:1]} : {2'b00, rx_shift[8:2]});
                    data = eight ? body[7:0] : {1'b0, body[6:0]};
                    parity_bit = eight ? body[8] : body[7];
                    rx_busy <= 1'b0;
                    if (rx_ready) oe <= 1'b1;
                    else begin
                        rx_hold <= data;
                        rx_ready <= 1'b1;
                        rx_irq <= 1'b1;
                        if (!rx_line) fe <= 1'b1;
                        if (!rx_line && body == 9'd0) brk <= 1'b1;
                        if (parity_on && (^data ^ parity_bit) != !mode[2]) pe <= 1'b1;
                    end
                    if (!rx_line) rx_wait_mark <= 1'b1;
                end
            end
        end

        if (rd && addr == 3'd5) rx_ready <= 1'b0;
        if (wr) case (addr)
            3'd0: mode <= wdata & 8'hdf;
            3'd2: clock_select <= wdata & 8'hf7;
            3'd3: begin
                command <= wdata & 8'h7f;
                case (wdata[6:4])
                    3'd2: begin
                        rx_busy <= 1'b0;
                        rx_ready <= 1'b0;
                        rx_wait_mark <= 1'b0;
                        {brk, fe, pe, oe} <= 4'd0;
                        rx_enabled <= 1'b0;
                    end
                    3'd3: begin
                        tx_enabled <= 1'b0;
                        tx_full <= 1'b0;
                        tx_bits <= 4'd0;
                        tx_line <= 1'b1;
                        sending_break <= 1'b0;
                    end
                    3'd4: {brk, fe, pe, oe} <= 4'd0;
                    3'd6: sending_break <= 1'b1;
                    3'd7: sending_break <= 1'b0;
                    default: ;
                endcase
                if (wdata[3:2] == 2'b01) tx_enabled <= 1'b1;
                if (wdata[3:2] == 2'b10) tx_enabled <= 1'b0;
                if (wdata[1:0] == 2'b01) rx_enabled <= 1'b1;
                if (wdata[1:0] == 2'b10) rx_enabled <= 1'b0;
            end
            3'd4: begin
                tx_hold <= wdata;
                tx_full <= 1'b1;
            end
            default: ;
        endcase

        if (reset) begin
            mode <= 8'd0;
            clock_select <= 8'd0;
            command <= 8'd0;
            tx_enabled <= 1'b0;
            rx_enabled <= 1'b0;
            {brk, fe, pe, oe, rx_ready} <= 5'd0;
            sending_break <= 1'b0;
            tx_hold <= 8'd0;
            tx_full <= 1'b0;
            tx_bits <= 4'd0;
            tx_count <= 17'd0;
            tx_shift <= 11'h7ff;
            tx_line <= 1'b1;
            tx_ready_q <= 1'b1;
            rx_hold <= 8'd0;
            rx_shift <= 9'd0;
            rx_bits <= 4'd0;
            rx_busy <= 1'b0;
            rx_wait_mark <= 1'b0;
            rx_count <= 17'd0;
            rx_irq <= 1'b0;
            tx_irq <= 1'b0;
        end
    end
endmodule
