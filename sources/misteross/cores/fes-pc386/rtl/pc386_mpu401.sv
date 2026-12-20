// SPDX-License-Identifier: MIT
// pc386 MPU-401 MIDI controller (UART mode, 330h-331h, IRQ 2/9).
//
// Logic-only 16-byte TX and RX FIFOs (zero M10K blocks; omit ramstyle so
// Yosys memory_map flattens them to flip-flops, matching pc386_uart.sv).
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
    // 16-entry logic-only FIFOs (flip-flops, 0 M10K blocks).
    reg [7:0] tx_fifo [0:15];
    reg [3:0] tx_wptr, tx_rptr;
    reg [4:0] tx_count;

    reg [7:0] rx_fifo [0:15];
    reg [3:0] rx_wptr, rx_rptr;
    reg [4:0] rx_count;

    reg       uart_mode;
    reg [7:0] last_rx;
    reg       pend_valid;
    reg [7:0] pend_byte;

    wire tx_empty = (tx_count == 5'd0);
    wire tx_full  = (tx_count == 5'd16);
    wire rx_empty = (rx_count == 5'd0);

    assign tx_valid      = !tx_empty;
    assign tx_data       = tx_fifo[tx_rptr];
    assign rx_full       = (rx_count >= 5'd15); // leave 1 slot headroom for command ACK
    assign uart_mode_out = uart_mode;
    assign irq           = !rx_empty;

    // Guest read mux (combinational for io cycle timing)
    always @* begin
        if (address) rdata = {rx_empty, tx_full, 6'b111111};
        else if (!rx_empty) rdata = rx_fifo[rx_rptr];
        else rdata = last_rx;
    end

    wire guest_data_rd = access && !write && !address;
    wire guest_data_wr = access && write && !address;
    wire guest_cmd_wr  = access && write && address;

    integer i;
    always @(posedge clk) begin
        if (reset) begin
            tx_wptr    <= 4'd0;
            tx_rptr    <= 4'd0;
            tx_count   <= 5'd0;
            rx_wptr    <= 4'd0;
            rx_rptr    <= 4'd0;
            rx_count   <= 5'd0;
            uart_mode  <= 1'b0;
            last_rx    <= 8'hfe;
            pend_valid <= 1'b0;
            pend_byte  <= 8'h00;
            for (i = 0; i < 16; i = i + 1) begin
                tx_fifo[i] <= 8'd0;
                rx_fifo[i] <= 8'd0;
            end
        end else begin
            if (guest_cmd_wr && wdata == 8'hff) begin
                // Reset: leave UART mode, clear both FIFOs; ACK only if already in cmd mode.
                tx_wptr    <= 4'd0;
                tx_rptr    <= 4'd0;
                tx_count   <= 5'd0;
                uart_mode  <= 1'b0;
                pend_valid <= 1'b0;
                pend_byte  <= 8'h00;
                if (!uart_mode) begin
                    rx_fifo[0] <= 8'hfe;
                    rx_wptr    <= 4'd1;
                    rx_rptr    <= 4'd0;
                    rx_count   <= 5'd1;
                end else begin
                    rx_wptr  <= 4'd0;
                    rx_rptr  <= 4'd0;
                    rx_count <= 5'd0;
                end
            end else begin
                // ---- TX FIFO ------------------------------------------------
                begin : tx_update
                    reg do_tx_push;
                    reg do_tx_pop;
                    do_tx_push = guest_data_wr && uart_mode && (!tx_full || (tx_pop && !tx_empty));
                    do_tx_pop  = tx_pop && !tx_empty;
                    if (do_tx_push) begin
                        tx_fifo[tx_wptr] <= wdata;
                        tx_wptr          <= tx_wptr + 4'd1;
                    end
                    if (do_tx_pop) begin
                        tx_rptr <= tx_rptr + 4'd1;
                    end
                    case ({do_tx_push, do_tx_pop})
                        2'b10: tx_count <= tx_count + 5'd1;
                        2'b01: tx_count <= tx_count - 5'd1;
                        default: ;
                    endcase
                end

                // ---- RX FIFO ------------------------------------------------
                begin : rx_update
                    reg       do_rx_pop;
                    reg       cmd_ack_push;
                    reg       pend_push;
                    reg       ext_push;
                    reg [3:0] wptr_n;
                    reg [4:0] cnt_n;

                    do_rx_pop = guest_data_rd && !rx_empty;
                    if (do_rx_pop) last_rx <= rx_fifo[rx_rptr];

                    cmd_ack_push = 1'b0;
                    pend_push    = 1'b0;
                    ext_push     = 1'b0;

                    if (guest_cmd_wr && !uart_mode) begin
                        cmd_ack_push = 1'b1;
                        if (wdata == 8'h3f) begin
                            uart_mode <= 1'b1;
                        end else if (wdata == 8'hac) begin
                            pend_valid <= 1'b1;
                            pend_byte  <= 8'h15;
                        end else if (wdata == 8'had) begin
                            pend_valid <= 1'b1;
                            pend_byte  <= 8'h01;
                        end
                    end else if (pend_valid) begin
                        pend_push = 1'b1;
                    end

                    wptr_n = rx_wptr;
                    cnt_n  = do_rx_pop ? (rx_count - 5'd1) : rx_count;

                    if (cmd_ack_push && cnt_n < 5'd16) begin
                        rx_fifo[wptr_n] <= 8'hfe;
                        wptr_n          = wptr_n + 4'd1;
                        cnt_n           = cnt_n + 5'd1;
                    end else if (pend_push && cnt_n < 5'd16) begin
                        rx_fifo[wptr_n] <= pend_byte;
                        wptr_n          = wptr_n + 4'd1;
                        cnt_n           = cnt_n + 5'd1;
                        pend_valid      <= 1'b0;
                    end

                    // Accept bridge RX byte if space remains (rx_full leaves 1 slot headroom).
                    if (rx_push && cnt_n < 5'd16) begin
                        ext_push        = 1'b1;
                        rx_fifo[wptr_n] <= rx_data;
                        wptr_n          = wptr_n + 4'd1;
                        cnt_n           = cnt_n + 5'd1;
                    end

                    rx_wptr  <= wptr_n;
                    rx_count <= cnt_n;
                    if (do_rx_pop) rx_rptr <= rx_rptr + 4'd1;
                    // Suppress unused hint for ext_push used as readability flag.
                    if (ext_push) ;
                end
            end
        end
    end
endmodule
