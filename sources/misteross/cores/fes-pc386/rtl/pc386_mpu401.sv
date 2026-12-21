// SPDX-License-Identifier: MIT
// pc386 MPU-401 MIDI controller (UART mode, 330h-331h, IRQ 2/9).
//
// Two 16-byte MLAB-backed show-ahead FIFOs (0 M10K blocks; 1-entry head
// register + 16x8 MLAB storage, 1-cycle push-to-dout and pop-to-next-dout
// latency).
//
// Ports:
//   address = 0 (330h): Data read (pops RX FIFO) / write (pushes TX FIFO in UART mode)
//   address = 1 (331h): Status read ({rx_empty, tx_full, 6'b111111}) / Command write:
//     FFh  reset (exits UART mode, clears FIFOs; queues FEh ACK when not in UART mode)
//     3Fh  enter UART mode (queues FEh ACK when not already in UART mode)
//     ACh  request firmware version (queues FEh, then 15h when not in UART mode)
//     ADh  request firmware revision (queues FEh, then 01h when not in UART mode)
//     other commands: queue FEh ACK when not in UART mode; ignored in UART mode
//
// The HPS DDR bridge reads tx_valid/tx_data and pulses tx_pop, and pushes
// incoming MIDI bytes via rx_push/rx_data when !rx_full.
module pc386_mpu401_fifo (
    input  wire       clk,
    input  wire       reset,
    input  wire       clear,
    input  wire       clear_with_fe,
    input  wire       push,
    input  wire [7:0] din,
    input  wire       pop,
    output wire       empty,
    output wire       full,
    output wire [4:0] count,
    output wire [7:0] dout
);
    reg [3:0] wptr, rptr;
    reg [3:0] ram_cnt;
    reg       head_valid;
    reg       head_from_ram;
    reg [7:0] head_reg;
    wire [7:0] ram_rdata;

    wire do_pop    = pop && head_valid;
    wire do_push   = push && (!full || do_pop);
    wire take_head = !head_valid || do_pop;
    wire ram_rd    = !reset && !clear && !clear_with_fe && take_head && (ram_cnt != 4'd0);
    wire ram_wr    = !reset && !clear && !clear_with_fe && do_push && (!take_head || (ram_cnt != 4'd0));

    // When ram_wr && ram_rd are both asserted, 1 <= ram_cnt <= 15 so wptr != rptr.
    pc386_ram #(.WIDTH(8), .DEPTH(16), .MLAB(1)) storage (
        .clk(clk),
        .write(ram_wr),
        .waddress(wptr),
        .wdata(din),
        .wbyteenable(1'b1),
        .read(ram_rd),
        .raddress(rptr),
        .rdata(ram_rdata)
    );

    assign empty = !head_valid;
    assign count = {1'b0, ram_cnt} + {4'd0, head_valid};
    assign full  = (count == 5'd16);
    assign dout  = head_from_ram ? ram_rdata : head_reg;

    always @(posedge clk) begin
        if (reset || clear) begin
            wptr          <= 4'd0;
            rptr          <= 4'd0;
            ram_cnt       <= 4'd0;
            head_valid    <= 1'b0;
            head_from_ram <= 1'b0;
            head_reg      <= 8'd0;
        end else if (clear_with_fe) begin
            wptr          <= 4'd0;
            rptr          <= 4'd0;
            ram_cnt       <= 4'd0;
            head_valid    <= 1'b1;
            head_from_ram <= 1'b0;
            head_reg      <= 8'hfe;
        end else begin
            if (ram_wr) wptr <= wptr + 4'd1;
            if (ram_rd) rptr <= rptr + 4'd1;
            case ({ram_wr, ram_rd})
                2'b10: ram_cnt <= ram_cnt + 4'd1;
                2'b01: ram_cnt <= ram_cnt - 4'd1;
                default: ;
            endcase

            if (take_head) begin
                if (ram_cnt != 4'd0) begin
                    head_valid    <= 1'b1;
                    head_from_ram <= 1'b1;
                end else if (do_push) begin
                    head_valid    <= 1'b1;
                    head_from_ram <= 1'b0;
                    head_reg      <= din;
                end else begin
                    head_valid    <= 1'b0;
                    head_from_ram <= 1'b0;
                end
            end
        end
    end
endmodule

module pc386_mpu401 (
    input  wire       clk,
    input  wire       reset,
    input  wire       access,
    input  wire       write,
    input  wire       address,
    input  wire [7:0] wdata,
    output reg  [7:0] rdata,
    output wire       irq,
    // Bridge side
    output wire       tx_valid,
    output wire [7:0] tx_data,
    input  wire       tx_pop,
    input  wire       rx_push,
    input  wire [7:0] rx_data,
    output wire       rx_full,
    output wire       uart_mode_out
);
    reg       uart_mode;
    reg [7:0] last_rx;
    reg       pend_valid;
    reg [7:0] pend_byte;
    reg       ext_rx_pend;
    reg [7:0] ext_rx_byte;

    wire guest_data_rd = access && !write && !address;
    wire guest_data_wr = access && write && !address;
    wire guest_cmd_wr  = access && write && address;
    wire guest_reset   = guest_cmd_wr && (wdata == 8'hff);

    wire       tx_empty, tx_full;
    wire [4:0] tx_count;
    wire       rx_empty, rx_fifo_full;
    wire [4:0] rx_count;
    wire [7:0] rx_dout;

    wire do_tx_push = !guest_reset && guest_data_wr && uart_mode;
    wire do_tx_pop  = !guest_reset && tx_pop;

    pc386_mpu401_fifo tx_fifo (
        .clk(clk),
        .reset(reset),
        .clear(guest_reset),
        .clear_with_fe(1'b0),
        .push(do_tx_push),
        .din(wdata),
        .pop(do_tx_pop),
        .empty(tx_empty),
        .full(tx_full),
        .count(tx_count),
        .dout(tx_data)
    );

    // Serialize RX FIFO writes into a single push port:
    //   cmd_ack_push (FEh) > pend_push (version/rev) > ext_rx_pend > rx_push.
    wire cmd_ack_push = !guest_reset && guest_cmd_wr && !uart_mode;
    wire pend_push    = !guest_reset && !cmd_ack_push && pend_valid;
    wire ext_drain    = !guest_reset && !cmd_ack_push && !pend_push && ext_rx_pend;
    wire rx_direct    = !guest_reset && !cmd_ack_push && !pend_push && !ext_rx_pend && rx_push;
    wire rx_fifo_push = cmd_ack_push || pend_push || ext_drain || rx_direct;
    wire [7:0] rx_fifo_din = cmd_ack_push ? 8'hfe :
                             pend_push    ? pend_byte :
                             ext_drain    ? ext_rx_byte :
                                            rx_data;
    wire do_rx_pop = !guest_reset && guest_data_rd && !rx_empty;

    pc386_mpu401_fifo rx_fifo (
        .clk(clk),
        .reset(reset),
        .clear(guest_reset && uart_mode),
        .clear_with_fe(guest_reset && !uart_mode),
        .push(rx_fifo_push),
        .din(rx_fifo_din),
        .pop(do_rx_pop),
        .empty(rx_empty),
        .full(rx_fifo_full),
        .count(rx_count),
        .dout(rx_dout)
    );

    assign tx_valid      = !tx_empty;
    assign rx_full       = (rx_count >= 5'd15) || ext_rx_pend; // leave 1 slot headroom for command ACK
    assign uart_mode_out = uart_mode;
    assign irq           = !rx_empty;

    // Guest read mux (combinational for io cycle timing)
    always @* begin
        if (address) rdata = {rx_empty, tx_full, 6'b111111};
        else if (!rx_empty) rdata = rx_dout;
        else rdata = last_rx;
    end

    always @(posedge clk) begin
        if (reset) begin
            uart_mode   <= 1'b0;
            last_rx     <= 8'hfe;
            pend_valid  <= 1'b0;
            pend_byte   <= 8'h00;
            ext_rx_pend <= 1'b0;
            ext_rx_byte <= 8'h00;
        end else if (guest_reset) begin
            uart_mode   <= 1'b0;
            pend_valid  <= 1'b0;
            pend_byte   <= 8'h00;
            ext_rx_pend <= 1'b0;
            ext_rx_byte <= 8'h00;
        end else begin
            if (do_rx_pop) last_rx <= rx_dout;

            if (guest_cmd_wr && !uart_mode) begin
                if (wdata == 8'h3f) begin
                    uart_mode <= 1'b1;
                end else if (wdata == 8'hac) begin
                    pend_valid <= 1'b1;
                    pend_byte  <= 8'h15;
                end else if (wdata == 8'had) begin
                    pend_valid <= 1'b1;
                    pend_byte  <= 8'h01;
                end
            end else if (pend_valid && (!rx_fifo_full || do_rx_pop)) begin
                pend_valid <= 1'b0;
            end

            // Retain bridge RX byte when a command ACK or pending response wins the port.
            if (ext_drain && (!rx_fifo_full || do_rx_pop)) begin
                ext_rx_pend <= 1'b0;
            end else if (rx_push && (cmd_ack_push || pend_push) && !ext_rx_pend) begin
                ext_rx_pend <= 1'b1;
                ext_rx_byte <= rx_data;
            end
        end
    end

    wire unused = ^{tx_count};
endmodule
