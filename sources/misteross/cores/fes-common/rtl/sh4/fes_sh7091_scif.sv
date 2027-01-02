`ifdef FES_DC_STUB_SERIAL
// SH7091 SCIF register stub for a board whose serial pins are not connected.
// The configuration registers keep their reset values, widths and write masks.
// The transmit FIFO is always empty and idle, the receive FIFO never fills.
//
//   SCSMR2  +00 word  R/W  reset 0000, bits 6:3 and 1:0
//   SCBRR2  +04 byte  R/W  reset ff
//   SCSCR2  +08 word  R/W  reset 0000, bits 7:3 and 1
//   SCFTDR2 +0c byte  W    the byte is discarded; reads zero
//   SCFSR2  +10 word  R    always 0060 (TEND and TDFE); writes change nothing
//   SCFRDR2 +14 byte  R    always 00
//   SCFCR2  +18 word  R/W  reset 0000, bits 7:0; LOOP, TFRST, RFRST and MCE
//                          only read back
//   SCFDR2  +1c word  R    always 0000
//   SCSPTR2 +20 word  R/W  RTSIO, RTSDT, CTSIO, CTSDT and SPB2IO read back as
//                          the full controller does with RxD and CTS high and
//                          an empty receive FIFO; SPB2DT reads the RxD level, 1
//   SCLSR2  +24 word  R    always 0000; writes change nothing
//
// An access of the wrong width reads zero or is ignored, and a stopped module
// reads zero and ignores writes while keeping its registers. TXI follows
// SCSCR2.TIE because TDFE is always set, as it is today whenever the transmit
// FIFO is at or below its trigger. No other interrupt and no DMA request exists.
module fes_sh7091_scif (
    input  logic        clk, reset, stopped,
    input  logic        request,
    input  logic [3:0]  index,
    input  logic [3:0]  rmask, wstrb,
    input  logic [7:0]  wdata,
    output logic        rvalid,
    output logic [31:0] rdata,
    output logic [3:0]  irq
);
    logic [6:0] mode;
    logic [7:0] control, baud, fifo_control;
    logic [4:0] port_control;
    logic read_byte, read_word, write_byte, write_word;

    assign read_byte = request && !stopped && wstrb == 0 && rmask == 4'h1;
    assign read_word = request && !stopped && wstrb == 0 && rmask == 4'h3;
    assign write_byte = request && !stopped && wstrb == 4'h1;
    assign write_word = request && !stopped && wstrb == 4'h3;
    assign irq = {control[7], 3'b000};

    always_ff @(posedge clk) begin
        if (reset) begin
            rvalid <= 0;
            mode <= 0;
            baud <= '1;
            control <= 0;
            port_control <= 0;
            fifo_control <= 0;
        end else begin
            rvalid <= request && wstrb == 0;
            if (request && wstrb == 0) begin
                rdata <= 0;
                case (index)
                    0: if (read_word) rdata[6:0] <= mode;
                    1: if (read_byte) rdata[7:0] <= baud;
                    2: if (read_word) rdata[7:0] <= control;
                    4: if (read_word) rdata[6:5] <= 2'b11;
                    6: if (read_word) rdata[7:0] <= fifo_control;
                    8: if (read_word)
                        rdata[7:0] <= {port_control[4], !fifo_control[3] && port_control[4] && port_control[3],
                                       port_control[2], !port_control[2] || port_control[1],
                                       2'b0, port_control[0], 1'b1};
                    default: ;
                endcase
            end

            if (write_word) case (index)
                0: mode <= wdata[6:0] & 7'h7b;
                2: control <= wdata[7:0] & 8'hfa;
                6: fifo_control <= wdata[7:0];
                8: port_control <= {wdata[7:4], wdata[1]};
                default: ;
            endcase
            if (write_byte && index == 1)
                baud <= wdata[7:0];
        end
    end
endmodule
`else
// SH7091 asynchronous serial controller with 16-byte FIFOs.
module fes_sh7091_scif (
    input  logic        clk, reset, peripheral_tick, stopped, external_tick,
    input  logic        request, dma_access,
    input  logic [3:0]  index,
    input  logic [3:0]  rmask, wstrb,
    input  logic [7:0]  wdata,
    output logic        rvalid,
    output logic [31:0] rdata,
    input  logic        rxd, cts_n,
    output logic        txd, txd_enable, rts_n,
    output logic [3:0]  irq,
    output logic [1:0]  dma_request, dma_ready
);
    logic [6:0] mode;
    logic [7:0] control, baud, fifo_control;
    logic [5:0] port_control;
    logic [7:0] status, status_seen;
    logic overrun, overrun_seen;
    (* ramstyle = "M20K" *) logic [7:0] tx_fifo [0:15];
    logic [9:0] rx_fifo [0:15];
    logic [3:0] tx_head, tx_tail, rx_head, rx_tail;
    logic [4:0] tx_count, rx_count, next_tx_count, next_rx_count;
    logic [3:0] parity_count, framing_count;
    logic [4:0] rx_trigger, tx_trigger;
    logic tx_valid, tx_ready, tx_busy, rx_valid, rx_frame, rx_parity, serial_pin, rx_pin;
    logic [7:0] rx_byte;
    logic unused_tx_clock, unused_rx_mark;
    logic tx_put, tx_get, rx_put, rx_get, rx_attempt;
    logic read_byte, read_word, write_byte, write_word;
    logic status_read, status_write, reset_tx_fifo, reset_rx_fifo;
    logic [7:0] inactivity;
    logic [8:0] low_samples;
    logic rx_meta, rx_sync, cts_meta, cts_sync;
    logic [7:0] frame_samples;
    logic time_out, break_received, sample_tick;
    logic [14:0] baud_counter, baud_limit;

    assign read_byte = request && !stopped && wstrb == 0 && rmask == 4'h1;
    assign read_word = request && !stopped && wstrb == 0 && rmask == 4'h3;
    assign write_byte = request && !stopped && wstrb == 4'h1;
    assign write_word = request && !stopped && wstrb == 4'h3;
    assign status_read = read_word && index == 4;
    assign status_write = write_word && index == 4;
    assign reset_tx_fifo = fifo_control[2] || (write_word && index == 6 && wdata[2]);
    assign reset_rx_fifo = fifo_control[1] || (write_word && index == 6 && wdata[1]);

    assign tx_valid = tx_count != 0 && !reset_tx_fifo;
    assign tx_get = tx_valid && tx_ready;
    assign tx_put = write_byte && index == 3 && !reset_tx_fifo && (tx_count < 16 || tx_get);
    assign rx_get = read_byte && index == 5 && !reset_rx_fifo && rx_count != 0;
    assign rx_attempt = rx_valid && !reset_rx_fifo && !break_received;
    assign rx_put = rx_attempt && (rx_count < 16 || rx_get);
    // Compute both candidate counts before the bus selects a FIFO operation.
    // A simultaneous push and pop (including a full FIFO) keeps the count.
    wire tx_inc = tx_put && !tx_get;
    wire tx_dec = tx_get && !tx_put;
    wire [4:0] tx_plus = tx_count + 5'd1;
    wire [4:0] tx_minus = tx_count - 5'd1;
    assign next_tx_count = tx_inc ? tx_plus : tx_dec ? tx_minus : tx_count;
    wire tx_empty_next = !tx_put && (tx_count == 0 || (tx_get && tx_count == 1));
    wire tx_low_next = tx_inc ? tx_plus <= tx_trigger :
                       tx_dec ? tx_minus <= tx_trigger : tx_count <= tx_trigger;
    assign next_rx_count = rx_count + {4'b0, rx_put} - {4'b0, rx_get};
    // Compare the registered count before the bus read strobe arrives.
    // A get always makes room for a simultaneous receive, even when full.
    // Without a get, a receive can cross the trigger only from one below.
    wire rx_at_trigger = rx_count == rx_trigger;
    wire rx_high_next = rx_count > rx_trigger ||
                        (rx_at_trigger && (!rx_get || rx_attempt)) ||
                        (rx_count == rx_trigger - 5'd1 && !rx_get && rx_attempt);
    wire rx_last_get = rx_get && rx_count == 1 && !rx_attempt;
    assign rx_pin = fifo_control[0] ? txd : rx_sync;
    assign txd_enable = control[5] || port_control[1];
    assign txd = control[5] ? serial_pin : port_control[0];
    assign rts_n = fifo_control[3] ? rx_count >= 15 : port_control[5] && port_control[4];

    // 2^(1+2*CKS) times (baud+1), less one. Fill the low bits
    // directly, including the maximum divider at baud 255.
    always_comb begin
        case (mode[1:0])
            2'd0: baud_limit = {6'b0, baud, 1'b1};
            2'd1: baud_limit = {4'b0, baud, 3'b111};
            2'd2: baud_limit = {2'b0, baud, 5'b11111};
            default: baud_limit = {baud, 7'b1111111};
        endcase
    end
    assign sample_tick = !stopped && (control[1] ? external_tick : peripheral_tick && baud_counter == baud_limit);
    assign frame_samples = (mode[6] ? 8'd144 : 8'd160) + (mode[5] ? 8'd16 : 8'd0);
    assign break_received = low_samples >= {frame_samples, 1'b0} - 9'd8 && !rx_pin;
    assign time_out = inactivity == 8'd248 && !rx_valid; // Stop-bit midpoint plus 15 bits.

    always_comb begin
        case (fifo_control[7:6])
            0: rx_trigger = 1;
            1: rx_trigger = 4;
            2: rx_trigger = 8;
            default: rx_trigger = 14;
        endcase
        case (fifo_control[5:4])
            0: tx_trigger = 8;
            1: tx_trigger = 4;
            2: tx_trigger = 2;
            default: tx_trigger = 1;
        endcase
    end
    assign irq = {control[7] && status[5], (control[6] || control[3]) && (status[4] || overrun),
                  control[6] && (status[1] || status[0]), (control[6] || control[3]) && status[7]};
    // Publish DMA eligibility on the FIFO count edge. The CPU port and
    // instruction fetch then see a single registered bit per direction.
    // On release of a FIFO reset its count is still cleared on this edge.
    wire tx_reset_next = (write_word && index == 6) ? wdata[2] : fifo_control[2];
    always_ff @(posedge clk) begin
        if (reset) begin
            dma_ready <= 2'b01;
        end else begin
            dma_ready[1] <= !reset_rx_fifo && next_rx_count != 0;
            dma_ready[0] <= !tx_reset_next && (reset_tx_fifo || next_tx_count < 16);
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        dma_ready == {rx_count != 0 && !fifo_control[1], tx_count < 16 && !fifo_control[2]});
`endif
    assign dma_request = {control[4] && (status[1] || status[0]), control[5] && status[5]};

    fes_sh7091_serial_async shift (
        .clk, .reset, .sample_tick, .tx_enable(control[5]), .rx_enable(control[4]),
        .tx_pause(fifo_control[3] && (fifo_control[0] ? rts_n : cts_sync)),
        .seven_bits(mode[6]), .parity_enable(mode[5]), .odd_parity(mode[4]), .two_stops(mode[3]),
        .multiprocessor(1'b0), .tx_mark(1'b0), .tx_valid, .tx_data(tx_fifo[tx_head]), .tx_ready, .tx_busy, .tx_pin(serial_pin), .tx_clock(unused_tx_clock),
        .rx_pin, .rx_valid, .rx_framing_error(rx_frame), .rx_parity_error(rx_parity), .rx_data(rx_byte), .rx_mark(unused_rx_mark)
    );

    always_ff @(posedge clk) begin
        rx_meta <= rxd;
        rx_sync <= rx_meta;
        cts_meta <= cts_n;
        cts_sync <= cts_meta;
        if (reset) begin
            rvalid <= 0;
            mode <= 0;
            baud <= '1;
            control <= 0;
            port_control <= 0;
            fifo_control <= 0;
            status <= 8'h60;
            status_seen <= 0;
            overrun <= 0;
            overrun_seen <= 0;
            tx_head <= 0;
            tx_tail <= 0;
            tx_count <= 0;
            rx_head <= 0;
            rx_tail <= 0;
            rx_count <= 0;
            parity_count <= 0;
            framing_count <= 0;
            baud_counter <= 0;
            inactivity <= 0;
            low_samples <= 0;
        end else begin
            rvalid <= request && wstrb == 0;
            if (request && wstrb == 0) begin
                rdata <= 0;
                case (index)
                    0: if (read_word) rdata[6:0] <= mode;
                    1: if (read_byte) rdata[7:0] <= baud;
                    2: if (read_word) rdata[7:0] <= control;
                    4: if (status_read) rdata[15:0] <= {parity_count, framing_count, status};
                    5: if (rx_get) rdata[7:0] <= rx_fifo[rx_head][7:0];
                    6: if (read_word) rdata[7:0] <= fifo_control;
                    7: if (read_word) rdata[15:0] <= {3'b0, tx_count, 3'b0, rx_count};
                    8: if (read_word)
                        rdata[7:0] <= {port_control[5], rts_n, port_control[3],
                                       port_control[3] ? port_control[2] : cts_sync, 2'b0, port_control[1], rx_pin};
                    9: if (read_word) rdata[0] <= overrun;
                    default: ;
                endcase
            end

            if (write_word) case (index)
                0: mode <= wdata[6:0] & 7'h7b;
                2: control <= wdata[7:0] & 8'hfa;
                6: fifo_control <= wdata[7:0];
                8: port_control <= {wdata[7:4], wdata[1:0]};
                default: ;
            endcase
            if (write_byte && index == 1) begin
                baud_counter <= 0;
                baud <= wdata[7:0];
            end else if (peripheral_tick && !stopped)
                baud_counter <= baud_counter == baud_limit ? 15'b0 : baud_counter + 15'd1;

            if (reset_tx_fifo) begin
                tx_count <= 0;
                tx_head <= 0;
                tx_tail <= 0;
            end else begin
                tx_count <= next_tx_count;
                if (tx_put) begin
                    tx_fifo[tx_tail] <= wdata[7:0];
                    tx_tail <= tx_tail + 4'd1;
                end
                if (tx_get)
                    tx_head <= tx_head + 4'd1;
            end
            if (reset_rx_fifo) begin
                rx_count <= 0;
                rx_head <= 0;
                rx_tail <= 0;
                parity_count <= 0;
                framing_count <= 0;
            end else begin
                rx_count <= next_rx_count;
                if (rx_put) begin
                    rx_fifo[rx_tail] <= {rx_frame, rx_parity, rx_byte};
                    rx_tail <= rx_tail + 4'd1;
                end
                if (rx_get)
                    rx_head <= rx_head + 4'd1;
                parity_count <= parity_count + {3'b0, rx_put && rx_parity} -
                                {3'b0, rx_get && rx_fifo[rx_head][8]};
                framing_count <= framing_count + {3'b0, rx_put && rx_frame} -
                                 {3'b0, rx_get && rx_fifo[rx_head][9]};
            end

            if (status_read)
                status_seen <= status;
            if (status_write) begin
                status <= status & (wdata[7:0] | ~status_seen | 8'h0c);
                status_seen <= 0;
            end
            if (rx_get)
                status[3:2] <= rx_fifo[rx_head][9:8];
            if (rx_attempt && (rx_frame || rx_parity))
                status[7] <= 1;
            if (tx_put && dma_access) begin
                status[6] <= 0;
                if (!tx_low_next)
                    status[5] <= 0;
            end else if (!control[5] || (!tx_busy && tx_empty_next))
                status[6] <= 1;
            if (tx_low_next || reset_tx_fifo)
                status[5] <= 1;
            if (break_received)
                status[4] <= 1;
            if (rx_last_get && dma_access)
                status[0] <= 0;
            else if (time_out && rx_count != 0 && rx_count < rx_trigger)
                status[0] <= 1;
            if (rx_high_next)
                status[1] <= 1;
            else if (rx_get && dma_access)
                status[1] <= 0;

            if (read_word && index == 9)
                overrun_seen <= overrun;
            if (write_word && index == 9 && !wdata[0] && overrun_seen) begin
                overrun <= 0;
                overrun_seen <= 0;
            end
            if (rx_attempt && !rx_put) begin
                overrun <= 1;
                overrun_seen <= 0;
            end

            if (rx_valid)
                inactivity <= 0;
            else if (sample_tick && !time_out)
                inactivity <= inactivity + 8'd1;
            if (rx_pin || !control[4])
                low_samples <= 0;
            else if (sample_tick && !(&low_samples))
                low_samples <= low_samples + 9'd1;
        end
    end
endmodule
`endif
