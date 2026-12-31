`ifdef FES_DC_STUB_SERIAL
// SH7091 SCI register stub for a board whose serial pins are not connected.
// Every register is one byte; another access width reads zero or is ignored.
// The transmitter is always empty and idle, the receiver never has data.
//
//   SCSMR1  +00  R/W  reset 00
//   SCBRR1  +04  R/W  reset ff
//   SCSCR1  +08  R/W  reset 00
//   SCTDR1  +0c  R/W  reset ff; the byte reads back and is never sent
//   SCSSR1  +10  R    84 (TDRE and TEND) with MPBT, the only writable bit
//   SCRDR1  +14  R    always 00
//   SCSPTR1 +1c  R/W  EIO, SPB1IO and SPB0IO read back; SPB1DT reads its
//                     latch while the port drives SCK, 1 where the full
//                     controller drives a serial clock and 0 otherwise;
//                     SPB0DT reads the RxD level, 1
//
// Standby or module stop resets the registers, as in the full controller.
// TXI follows SCSCR1.TIE and TEI follows SCSCR1.TEIE because TDRE and TEND
// are always set, as they are today while the transmitter is idle. No receive
// interrupt and no DMA request exists.
module fes_sh7091_sci (
    input  logic        clk, reset, stopped,
    input  logic        request,
    input  logic [3:0]  index,
    input  logic [3:0]  rmask, wstrb,
    input  logic [7:0]  wdata,
    output logic        rvalid,
    output logic [31:0] rdata,
    output logic [3:0]  irq
);
    logic [7:0] mode, control, baud, transmit_data;
    logic [3:0] port_control;
    logic multiprocessor_bit, read_byte, write_byte;

    assign read_byte = request && !stopped && wstrb == 0 && rmask == 4'h1;
    assign write_byte = request && !stopped && wstrb == 4'h1;
    assign irq = {control[2], control[7], 2'b00};

    always_ff @(posedge clk) begin
        rvalid <= !reset && request && wstrb == 0;
        if (reset || stopped) begin
            if (request && wstrb == 0)
                rdata <= 0;
            mode <= 0;
            control <= 0;
            baud <= '1;
            multiprocessor_bit <= 0;
            port_control <= 0;
            transmit_data <= '1;
        end else begin
            if (request && wstrb == 0) begin
                rdata <= 0;
                if (read_byte) case (index)
                    0: rdata[7:0] <= mode;
                    1: rdata[7:0] <= baud;
                    2: rdata[7:0] <= control;
                    3: rdata[7:0] <= transmit_data;
                    4: rdata[7:0] <= {7'b1000010, multiprocessor_bit};
                    7: rdata[7:0] <= {port_control[3], 3'b0, port_control[2],
                                      !control[1] && (mode[7] || control[0] || (port_control[2] && port_control[1])),
                                      port_control[0], 1'b1};
                    default: ;
                endcase
            end
            if (write_byte) case (index)
                0: mode <= wdata;
                1: baud <= wdata;
                2: control <= wdata;
                3: transmit_data <= wdata;
                4: multiprocessor_bit <= wdata[0];
                7: port_control <= {wdata[7], wdata[3:1]};
                default: ;
            endcase
        end
    end
endmodule
`else
// SH7091 SCI register file and double-buffered serial paths.
module fes_sh7091_sci (
    input  logic        clk, reset, peripheral_tick, stopped,
    input  logic        request, dma_access,
    input  logic [3:0]  index,
    input  logic [3:0]  rmask, wstrb,
    input  logic [7:0]  wdata,
    output logic        rvalid,
    output logic [31:0] rdata,
    input  logic        rxd, sck_in,
    output logic        txd, txd_enable, sck_out, sck_enable,
    output logic [3:0]  irq,
    output logic [1:0]  dma_request, dma_ready
);
    logic [7:0] mode, control, baud, status, transmit_data, receive_data;
    logic [4:0] port_control;
    logic [7:3] status_seen;
    logic read_byte, write_byte, dma_tx_write, dma_rx_read, receive_error;
    logic tx_valid, tx_ready, tx_busy, rx_enabled, rx_valid, rx_frame, rx_parity, rx_mark;
    logic [7:0] rx_byte;
    logic [3:0] serial_pins, held_pins;

    logic async_tick, async_ready, async_busy, async_txd, async_sck;
    logic async_valid, async_frame, async_parity, async_mark;
    logic [7:0] async_byte;
    logic [14:0] baud_count, baud_limit;
    logic baud_tick, rx_meta, rx_sync, sck_meta, sck_sync, sck_previous;

    logic sync_clock, sync_run, sync_rise, sync_fall, sync_busy, sync_ready, sync_valid;
    logic [2:0] sync_tx_bit, sync_rx_bit;
    logic [1:0] sync_sample;
    logic [7:0] sync_tx_shift, sync_rx_shift;

    assign read_byte = request && !stopped && wstrb == 0 && rmask == 4'h1;
    assign write_byte = request && !stopped && wstrb == 4'h1;
    assign dma_tx_write = write_byte && dma_access && index == 3;
    assign dma_rx_read = read_byte && dma_access && index == 5;
    assign receive_error = |status[5:3];
    assign rx_enabled = control[4] && !receive_error;
    assign tx_valid = control[5] && !status[7] && (!mode[7] || !receive_error);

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
    assign baud_tick = peripheral_tick && baud_count == baud_limit;
    assign async_tick = !stopped && (control[1] ? sck_sync && !sck_previous : baud_tick);
    assign sync_run = mode[7] && (sync_busy || tx_valid || rx_enabled);
    assign sync_rise = !stopped && (control[1] ? sck_sync && !sck_previous : baud_tick && sync_run && !sync_clock);
    assign sync_fall = !stopped && (control[1] ? !sck_sync && sck_previous : baud_tick && sync_run && sync_clock);
    assign sync_ready = !sync_busy && sync_fall;

    assign tx_ready = mode[7] ? sync_ready : async_ready;
    assign tx_busy = mode[7] ? sync_busy : async_busy;
    assign serial_pins[3] = control[5] || port_control[1];
    assign serial_pins[2] = control[5] ? (mode[7] ? sync_tx_shift[0] : async_txd) : port_control[0];
    assign serial_pins[1] = !control[1] && (mode[7] || control[0] || port_control[3]);
    assign serial_pins[0] = mode[7] ? sync_clock : control[0] ? async_sck : port_control[2];
    assign {txd_enable, txd, sck_enable, sck_out} = stopped ? held_pins : serial_pins;
    always_ff @(posedge clk) begin
        if (reset)
            held_pins <= 4'b0001;
        else if (!stopped)
            held_pins <= serial_pins;
    end

    assign rx_valid = mode[7] ? sync_valid : async_valid;
    assign rx_byte = mode[7] ? sync_rx_shift : async_byte;
    assign rx_frame = !mode[7] && async_frame;
    assign rx_parity = !mode[7] && async_parity;
    assign rx_mark = !mode[7] && mode[2] && async_mark;

    assign irq = {control[2] && status[2], control[7] && status[7],
                  control[6] && status[6] && !port_control[4], control[6] && receive_error};
    assign dma_ready = {status[6], status[7]};
    assign dma_request = {control[4] && status[6], control[5] && status[7]};

    fes_sh7091_serial_async asynchronous (
        .clk, .reset(reset || stopped), .sample_tick(async_tick), .tx_enable(!mode[7] && control[5]),
        .rx_enable(!mode[7] && rx_enabled), .tx_pause(1'b0),
        .seven_bits(mode[6]), .parity_enable(mode[5]), .odd_parity(mode[4]), .two_stops(mode[3]),
        .multiprocessor(mode[2]), .tx_mark(status[0]), .tx_valid, .tx_data(transmit_data),
        .tx_ready(async_ready), .tx_busy(async_busy), .tx_pin(async_txd), .tx_clock(async_sck),
        .rx_pin(rxd), .rx_valid(async_valid), .rx_framing_error(async_frame), .rx_parity_error(async_parity),
        .rx_data(async_byte), .rx_mark(async_mark)
    );

    always_ff @(posedge clk) begin
        rx_meta <= rxd;
        rx_sync <= rx_meta;
        sck_meta <= sck_in;
        sck_sync <= sck_meta;
        sck_previous <= sck_sync;
        sync_valid <= 0;
        if (reset || stopped || !mode[7]) begin
            sync_busy <= 0;
            sync_clock <= 1;
            sync_tx_shift <= '1;
            sync_rx_bit <= 0;
            sync_sample <= 0;
        end else begin
            sync_sample <= {sync_sample[0], sync_rise};
            if (!sync_run || control[1])
                sync_clock <= 1;
            else if (baud_tick && !stopped)
                sync_clock <= !sync_clock;

            if (!control[5] || receive_error)
                sync_busy <= 0;
            else if (sync_ready && tx_valid) begin
                sync_busy <= 1;
                sync_tx_shift <= transmit_data;
                sync_tx_bit <= 0;
            end else if (sync_busy) begin
                if (sync_fall)
                    sync_tx_shift <= {sync_tx_shift[7], sync_tx_shift[7:1]};
                if (sync_rise) begin
                    sync_tx_bit <= sync_tx_bit + 3'd1;
                    if (&sync_tx_bit)
                        sync_busy <= 0;
                end
            end

            if (!rx_enabled)
                sync_rx_bit <= 0;
            else if (control[1] ? sync_rise : sync_sample[1]) begin
                sync_rx_shift <= {rx_sync, sync_rx_shift[7:1]};
                sync_rx_bit <= sync_rx_bit + 3'd1;
                sync_valid <= &sync_rx_bit;
            end
        end
    end

    always_ff @(posedge clk) begin
        rvalid <= !reset && request && wstrb == 0;
        if (reset || stopped) begin
            if (request && wstrb == 0)
                rdata <= 0;
            mode <= 0;
            control <= 0;
            baud <= '1;
            status <= 8'h84;
            status_seen <= 0;
            port_control <= 0;
            transmit_data <= '1;
            receive_data <= 0;
            baud_count <= 0;
        end else begin
            if (request && wstrb == 0) begin
                rdata <= 0;
                if (read_byte) case (index)
                    0: rdata[7:0] <= mode;
                    1: rdata[7:0] <= baud;
                    2: rdata[7:0] <= control;
                    3: rdata[7:0] <= transmit_data;
                    4: rdata[7:0] <= status;
                    5: rdata[7:0] <= receive_data;
                    7: rdata[7:0] <= {port_control[4], 3'b0, port_control[3],
                                      sck_enable ? sck_out : sck_sync, port_control[1], rx_sync};
                    default: ;
                endcase
            end
            if (write_byte) case (index)
                0: mode <= wdata;
                1: baud <= wdata;
                2: control <= wdata;
                3: transmit_data <= wdata;
                7: port_control <= {wdata[7], wdata[3:0]};
                default: ;
            endcase

            if (write_byte && (index == 0 || index == 1))
                baud_count <= 0;
            else if (peripheral_tick && !stopped)
                baud_count <= baud_tick ? 15'b0 : baud_count + 15'd1;

            if (read_byte && index == 4)
                status_seen <= status[7:3];
            if (write_byte && index == 4) begin
                status[7:3] <= status[7:3] & (wdata[7:3] | ~status_seen);
                status[0] <= wdata[0];
                status_seen <= 0;
            end

            if (dma_tx_write || (write_byte && index == 4 && status_seen[7] && !wdata[7]))
                {status[7], status[2]} <= 2'b00;
            if (!control[5] || (tx_ready && tx_valid))
                status[7] <= 1;
            if (!control[5] || (!tx_busy && status[7] && !dma_tx_write &&
                               !(write_byte && index == 4 && status_seen[7] && !wdata[7])))
                status[2] <= 1;

            if (dma_rx_read)
                status[6] <= 0;
            if (rx_valid && (mode[7] || !mode[2] || !control[3] || rx_mark)) begin
                if (rx_mark)
                    control[3] <= 0;
                status[1] <= rx_mark;
                if (status[6] && !dma_rx_read)
                    status[5] <= 1;
                else begin
                    receive_data <= rx_byte;
                    status[4:3] <= {rx_frame, rx_parity};
                    status[6] <= !rx_frame && !rx_parity;
                end
            end
        end
    end
endmodule
`endif
