// SPDX-License-Identifier: MIT
`include "fes_application.vh"
`include "fes_pc386_serial.vh"

// Zero-M20K single-beat HPS DDR bridge for the DE25 pc386 COM1 NS16550A UART
// (fes.fabric.pc386-serial, window offset 0x02580000, 64 KiB).
//
// Synchronous in `clk` (zero new CDC crossings). Uses a 4-byte register skid
// FIFO on TX so bytes emitted while port 2 is busy are never lost.
//
// When the host is inactive (magic != "SER1", gen == 0, or !enable):
//   - drains tx_skid immediately
//   - drives CTS/DSR/RI/DCD and turbo_baud low
//   - issues zero DDR writes
module pc386_uart_bridge #(
    parameter integer POLL_DIV = 4096
) (
    input  wire        clk,
    input  wire        reset,
    input  wire        hold,
    output wire        busy_out,
    // pc386_uart external side
    input  wire        tx_valid,
    input  wire [7:0]  tx_byte,
    input  wire        dtr_in,
    input  wire        rts_in,
    output reg         rx_valid,
    output reg  [7:0]  rx_byte,
    input  wire        rx_ready,
    output reg         cts_out,
    output reg         dsr_out,
    output reg         ri_out,
    output reg         dcd_out,
    output reg         turbo_baud_out,
    // DDR port 2 single-beat master
    output wire [28:0] mem_address,
    output wire        mem_read,
    output wire        mem_write,
    output reg  [63:0] mem_writedata,
    output wire [7:0]  mem_byteenable,
    input  wire        mem_waitrequest,
    input  wire        mem_readdatavalid,
    input  wire [63:0] mem_readdata
);
    localparam [31:0] WIN_BASE = `FES_APPLICATION_HPS_DDR_WINDOW_BASE + `FES_PC386_SERIAL_WINDOW_OFFSET;
    localparam [15:0] CTL_OFF  = 16'(`FES_PC386_SERIAL_CONTROL_OFFSET >> 3);

    localparam [15:0] HOST_CTL_OFF = CTL_OFF + 16'(`FES_PC386_SERIAL_HOST_CTL_OFFSET >> 3);
    localparam [15:0] HOST_TXC_OFF = CTL_OFF + 16'(`FES_PC386_SERIAL_HOST_TX_CONSUMED_OFFSET >> 3);
    localparam [15:0] HOST_RXP_OFF = CTL_OFF + 16'(`FES_PC386_SERIAL_HOST_RX_PRODUCED_OFFSET >> 3);

    localparam [15:0] CORE_TXP_OFF = CTL_OFF + 16'(`FES_PC386_SERIAL_CORE_TX_PRODUCED_OFFSET >> 3);
    localparam [15:0] CORE_RXC_OFF = CTL_OFF + 16'(`FES_PC386_SERIAL_CORE_RX_CONSUMED_OFFSET >> 3);

    localparam [15:0] TX_RING_OFF  = 16'(`FES_PC386_SERIAL_TX_RING_OFFSET >> 3);
    localparam [15:0] RX_RING_OFF  = 16'(`FES_PC386_SERIAL_RX_RING_OFFSET >> 3);

    localparam integer POLL_W = (POLL_DIV <= 2) ? 1 : $clog2(POLL_DIV);
    localparam [POLL_W-1:0] POLL_LAST = POLL_W'(POLL_DIV - 1);

    assign mem_byteenable = 8'hff;

    // 4-entry register skid FIFO for TX bytes from pc386_uart.
    reg [7:0] tx_skid [0:3];
    reg [1:0] tx_skid_rptr, tx_skid_wptr;
    reg [2:0] tx_skid_cnt;
    reg       tx_skid_pop;

    wire tx_skid_empty = (tx_skid_cnt == 3'd0);
    wire tx_skid_full  = (tx_skid_cnt == 3'd4);
    wire tx_do_push    = tx_valid && (!tx_skid_full || tx_skid_pop);

    // Host and core protocol state.
    reg        host_active;
    reg [15:0] active_gen;
    reg [11:0] host_tx_consumed;
    reg [11:0] host_rx_produced;
    reg [31:0] tx_produced;
    reg [31:0] rx_consumed;
    reg        tx_overflow;
    reg        last_dtr;
    reg        last_rts;
    reg        txp_dirty;
    reg        rxc_dirty;
    reg        poll_due;
    reg [POLL_W-1:0] poll_timer;
    reg [1:0]  poll_step;

    localparam [1:0]
        S_IDLE      = 2'd0,
        S_READ_REQ  = 2'd1,
        S_READ_WAIT = 2'd2,
        S_WRITE_REQ = 2'd3;

    localparam [1:0]
        ROP_CTL = 2'd0,
        ROP_TXC = 2'd1,
        ROP_RXP = 2'd2,
        ROP_RXD = 2'd3;

    localparam [1:0]
        WOP_TXD = 2'd0,
        WOP_TXP = 2'd1,
        WOP_RXC = 2'd2;

    reg [1:0] state;
    reg [1:0] op;

    assign busy_out  = (state != S_IDLE);
    assign mem_read  = (state == S_READ_REQ);
    assign mem_write = (state == S_WRITE_REQ);

    reg [15:0] addr_off;
    always @* begin
        if (state == S_WRITE_REQ) begin
            case (op)
                WOP_TXD: addr_off = TX_RING_OFF + {5'd0, tx_produced[10:0]};
                WOP_TXP: addr_off = CORE_TXP_OFF;
                default: addr_off = CORE_RXC_OFF;
            endcase
        end else begin
            case (op)
                ROP_CTL: addr_off = HOST_CTL_OFF;
                ROP_TXC: addr_off = HOST_TXC_OFF;
                ROP_RXP: addr_off = HOST_RXP_OFF;
                default: addr_off = RX_RING_OFF + {5'd0, rx_consumed[10:0]};
            endcase
        end
    end
    assign mem_address = {WIN_BASE[31:19], addr_off + WIN_BASE[18:3]};

    wire [11:0] tx_used      = tx_produced[11:0] - host_tx_consumed;
    wire        tx_ring_full = tx_used[11];
    /* verilator lint_off UNUSEDSIGNAL */
    wire        unused_bridge = ^{mem_readdata[63:54], tx_used[10:0]};
    /* verilator lint_on UNUSEDSIGNAL */
    // Gate RX fetch on !rx_valid so a single-slot 16450 buffer never sees back-to-back pushes.
    wire        rx_can_fetch = host_active && (rx_consumed[11:0] != host_rx_produced) &&
                               rx_ready && !rx_valid;

    wire ctl_valid = (mem_readdata[31:0] == `FES_PC386_SERIAL_MAGIC) &&
                     (mem_readdata[47:32] != 16'd0) &&
                     mem_readdata[48];
    wire gen_reset = (state == S_READ_WAIT) && mem_readdatavalid && (op == ROP_CTL) &&
                     ctl_valid && (!host_active || mem_readdata[47:32] != active_gen);

    // TX skid FIFO (4 x 8-bit flip-flops).
    integer i;
    always @(posedge clk) begin
        if (reset || gen_reset) begin
            tx_skid_rptr <= 2'd0;
            tx_skid_wptr <= 2'd0;
            tx_skid_cnt  <= 3'd0;
            for (i = 0; i < 4; i = i + 1)
                tx_skid[i] <= 8'd0;
        end else begin
            if (tx_do_push) begin
                tx_skid[tx_skid_wptr] <= tx_byte;
                tx_skid_wptr <= tx_skid_wptr + 2'd1;
            end
            if (tx_skid_pop)
                tx_skid_rptr <= tx_skid_rptr + 2'd1;
            if (tx_do_push && !tx_skid_pop)
                tx_skid_cnt <= tx_skid_cnt + 3'd1;
            else if (!tx_do_push && tx_skid_pop)
                tx_skid_cnt <= tx_skid_cnt - 3'd1;
        end
    end

    // Main control and single-beat DDR port-2 FSM.
    always @(posedge clk) begin
        rx_valid    <= 1'b0;
        tx_skid_pop <= 1'b0;

        if (reset) begin
            state            <= S_IDLE;
            op               <= ROP_CTL;
            poll_timer       <= '0;
            poll_due         <= 1'b0;
            poll_step        <= 2'd0;
            host_active      <= 1'b0;
            active_gen       <= 16'd0;
            host_tx_consumed <= 12'd0;
            host_rx_produced <= 12'd0;
            tx_produced      <= 32'd0;
            rx_consumed      <= 32'd0;
            tx_overflow      <= 1'b0;
            last_dtr         <= 1'b0;
            last_rts         <= 1'b0;
            txp_dirty        <= 1'b0;
            rxc_dirty        <= 1'b0;
            cts_out          <= 1'b0;
            dsr_out          <= 1'b0;
            ri_out           <= 1'b0;
            dcd_out          <= 1'b0;
            turbo_baud_out   <= 1'b0;
            rx_byte          <= 8'd0;
            mem_writedata    <= 64'd0;
        end else begin
            // Record overflow if a TX byte arrives while the 4-entry skid FIFO is full.
            if (host_active && tx_valid && tx_skid_full && !tx_skid_pop) begin
                tx_overflow <= 1'b1;
                txp_dirty   <= 1'b1;
            end

            // Track DTR/RTS edges while host is active.
            if (host_active && (dtr_in != last_dtr || rts_in != last_rts)) begin
                last_dtr  <= dtr_in;
                last_rts  <= rts_in;
                txp_dirty <= 1'b1;
            end

            // Periodic poll timer.
            if (!hold) begin
                if (poll_timer == POLL_LAST) begin
                    poll_timer <= '0;
                    poll_due   <= 1'b1;
                end else begin
                    poll_timer <= poll_timer + 1'b1;
                end
            end

            case (state)
                S_IDLE: begin
                    // Drain TX skid immediately while host is inactive.
                    if (!host_active && !tx_skid_empty) begin
                        tx_skid_pop <= 1'b1;
                    end else if (!hold) begin
                        if (txp_dirty && host_active) begin
                            txp_dirty     <= 1'b0;
                            op            <= WOP_TXP;
                            mem_writedata <= {13'd0, tx_overflow, rts_in, dtr_in, active_gen, tx_produced};
                            state         <= S_WRITE_REQ;
                        end else if (rxc_dirty && host_active) begin
                            rxc_dirty     <= 1'b0;
                            op            <= WOP_RXC;
                            mem_writedata <= {16'd0, active_gen, rx_consumed};
                            state         <= S_WRITE_REQ;
                        end else if (host_active && !tx_skid_empty && !tx_skid_pop) begin
                            if (tx_ring_full) begin
                                tx_skid_pop <= 1'b1;
                                tx_overflow <= 1'b1;
                                txp_dirty   <= 1'b1;
                            end else begin
                                op            <= WOP_TXD;
                                mem_writedata <= {56'd0, tx_skid[tx_skid_rptr]};
                                tx_skid_pop   <= 1'b1;
                                state         <= S_WRITE_REQ;
                            end
                        end else if (rx_can_fetch) begin
                            op    <= ROP_RXD;
                            state <= S_READ_REQ;
                        end else if (poll_due) begin
                            poll_due <= 1'b0;
                            state    <= S_READ_REQ;
                            if (!host_active) begin
                                op        <= ROP_CTL;
                                poll_step <= 2'd0;
                            end else begin
                                case (poll_step)
                                    2'd0: begin op <= ROP_CTL; poll_step <= 2'd1; end
                                    2'd1: begin op <= ROP_TXC; poll_step <= 2'd2; end
                                    default: begin op <= ROP_RXP; poll_step <= 2'd0; end
                                endcase
                            end
                        end
                    end
                end

                S_WRITE_REQ: begin
                    if (!mem_waitrequest) begin
                        if (op == WOP_TXD) begin
                            tx_produced <= tx_produced + 32'd1;
                            txp_dirty   <= 1'b1;
                        end
                        state <= S_IDLE;
                    end
                end

                S_READ_REQ: begin
                    if (!mem_waitrequest)
                        state <= S_READ_WAIT;
                end

                S_READ_WAIT: begin
                    if (mem_readdatavalid) begin
                        if (op == ROP_CTL) begin
                            if (ctl_valid) begin
                                cts_out        <= mem_readdata[49];
                                dsr_out        <= mem_readdata[50];
                                ri_out         <= mem_readdata[51];
                                dcd_out        <= mem_readdata[52];
                                turbo_baud_out <= mem_readdata[53];
                                if (!host_active || mem_readdata[47:32] != active_gen) begin
                                    host_active      <= 1'b1;
                                    active_gen       <= mem_readdata[47:32];
                                    host_tx_consumed <= 12'd0;
                                    host_rx_produced <= 12'd0;
                                    tx_produced      <= 32'd0;
                                    rx_consumed      <= 32'd0;
                                    tx_overflow      <= 1'b0;
                                    last_dtr         <= dtr_in;
                                    last_rts         <= rts_in;
                                    txp_dirty        <= 1'b1;
                                    rxc_dirty        <= 1'b1;
                                end
                            end else begin
                                host_active    <= 1'b0;
                                cts_out        <= 1'b0;
                                dsr_out        <= 1'b0;
                                ri_out         <= 1'b0;
                                dcd_out        <= 1'b0;
                                turbo_baud_out <= 1'b0;
                            end
                        end else if (op == ROP_TXC) begin
                            if (mem_readdata[47:32] == active_gen)
                                host_tx_consumed <= mem_readdata[11:0];
                        end else if (op == ROP_RXP) begin
                            if (mem_readdata[47:32] == active_gen)
                                host_rx_produced <= mem_readdata[11:0];
                        end else if (op == ROP_RXD) begin
                            rx_byte     <= mem_readdata[7:0];
                            rx_valid    <= 1'b1;
                            rx_consumed <= rx_consumed + 32'd1;
                            rxc_dirty   <= 1'b1;
                        end
                        state <= S_IDLE;
                    end
                end

                default: state <= S_IDLE;
            endcase
        end
    end
endmodule
