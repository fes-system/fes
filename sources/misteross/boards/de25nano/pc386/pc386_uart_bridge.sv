// SPDX-License-Identifier: MIT
`include "fes_application.vh"
`include "fes_pc386_serial.vh"

// Zero-M20K single-beat HPS DDR bridge for the DE25 pc386 COM1 NS16550A UART
// (fes.fabric.pc386-serial, window offset 0x02580000, 64 KiB).
//
// Synchronous in `clk` (zero new CDC crossings). Uses a 1-entry TX holding
// register and combinational mem_writedata to minimize ALM usage on the
// 99%-full DE25 486DX fit.
//
// When the host is inactive (magic != "SER1", gen == 0, or !enable):
//   - clears tx_pend immediately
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
    output wire [63:0] mem_writedata,
    output wire [7:0]  mem_byteenable,
    input  wire        mem_waitrequest,
    input  wire        mem_readdatavalid,
    input  wire [63:0] mem_readdata
);
    localparam [31:0] WIN_BASE = `FES_APPLICATION_HPS_DDR_WINDOW_BASE + `FES_PC386_SERIAL_WINDOW_OFFSET;
    localparam [12:0] CTL_OFF  = 13'(`FES_PC386_SERIAL_CONTROL_OFFSET >> 3);

    localparam [12:0] HOST_CTL_OFF = CTL_OFF + 13'(`FES_PC386_SERIAL_HOST_CTL_OFFSET >> 3);
    localparam [12:0] HOST_TXC_OFF = CTL_OFF + 13'(`FES_PC386_SERIAL_HOST_TX_CONSUMED_OFFSET >> 3);
    localparam [12:0] HOST_RXP_OFF = CTL_OFF + 13'(`FES_PC386_SERIAL_HOST_RX_PRODUCED_OFFSET >> 3);

    localparam [12:0] CORE_TXP_OFF = CTL_OFF + 13'(`FES_PC386_SERIAL_CORE_TX_PRODUCED_OFFSET >> 3);
    localparam [12:0] CORE_RXC_OFF = CTL_OFF + 13'(`FES_PC386_SERIAL_CORE_RX_CONSUMED_OFFSET >> 3);

    localparam [12:0] TX_RING_OFF  = 13'(`FES_PC386_SERIAL_TX_RING_OFFSET >> 3);
    localparam [12:0] RX_RING_OFF  = 13'(`FES_PC386_SERIAL_RX_RING_OFFSET >> 3);

    localparam integer POLL_W = (POLL_DIV <= 2) ? 1 : $clog2(POLL_DIV);
    localparam [POLL_W-1:0] POLL_LAST = POLL_W'(POLL_DIV - 1);

    assign mem_byteenable = 8'hff;

    // 1-entry TX holding register.
    reg        tx_pend;
    reg [7:0]  tx_pend_byte;

    // Host and core protocol state.
    reg        host_active;
    reg [15:0] active_gen;
    reg [11:0] host_tx_consumed;
    reg [11:0] host_rx_produced;
    reg [31:0] tx_produced;
    reg [31:0] rx_consumed;
    reg        tx_overflow;
    reg        tx_ovf_pend;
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

    // Combinational writedata; active inputs stay frozen while state == S_WRITE_REQ.
    assign mem_writedata = (op == WOP_TXD) ? {56'd0, tx_pend_byte} :
                           (op == WOP_TXP) ? {13'd0, tx_overflow, last_rts, last_dtr, active_gen, tx_produced} :
                                             {16'd0, active_gen, rx_consumed};

    reg [12:0] addr_off;
    always @* begin
        if (state == S_WRITE_REQ) begin
            case (op)
                WOP_TXD: addr_off = TX_RING_OFF + {2'd0, tx_produced[10:0]};
                WOP_TXP: addr_off = CORE_TXP_OFF;
                default: addr_off = CORE_RXC_OFF;
            endcase
        end else begin
            case (op)
                ROP_CTL: addr_off = HOST_CTL_OFF;
                ROP_TXC: addr_off = HOST_TXC_OFF;
                ROP_RXP: addr_off = HOST_RXP_OFF;
                default: addr_off = RX_RING_OFF + {2'd0, rx_consumed[10:0]};
            endcase
        end
    end
    // WIN_BASE is 64 KiB aligned (WIN_BASE[15:0] == 0), so addr_off needs no adder.
    assign mem_address = {WIN_BASE[31:16], addr_off};

    wire [11:0] tx_used      = tx_produced[11:0] - host_tx_consumed;
    wire        tx_ring_full = tx_used[11];
    /* verilator lint_off UNUSEDSIGNAL */
    wire        unused_bridge = ^{mem_readdata[63:54], tx_used[10:0], WIN_BASE[15:0]};
    /* verilator lint_on UNUSEDSIGNAL */
    // Gate RX fetch on !rx_valid so a single-slot 16450 buffer never sees back-to-back pushes.
    wire        rx_can_fetch = host_active && (rx_consumed[11:0] != host_rx_produced) &&
                               rx_ready && !rx_valid;

    wire ctl_valid = (mem_readdata[31:0] == `FES_PC386_SERIAL_MAGIC) &&
                     (mem_readdata[47:32] != 16'd0) &&
                     mem_readdata[48];
    wire gen_reset = (state == S_READ_WAIT) && mem_readdatavalid && (op == ROP_CTL) &&
                     ctl_valid && (!host_active || mem_readdata[47:32] != active_gen);

    // Cycle on which tx_pend is vacated (TX write accepted or discarded on full ring).
    wire tx_discard = (state == S_IDLE) && !hold && !txp_dirty && !rxc_dirty &&
                      host_active && tx_pend && tx_ring_full;
    wire tx_sent    = (state == S_WRITE_REQ) && !mem_waitrequest && (op == WOP_TXD);
    wire tx_pop     = tx_discard || tx_sent;

    // Main control and single-beat DDR port-2 FSM.
    always @(posedge clk) begin
        rx_valid <= 1'b0;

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
            tx_pend          <= 1'b0;
            tx_pend_byte     <= 8'd0;
            tx_overflow      <= 1'b0;
            tx_ovf_pend      <= 1'b0;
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
        end else begin
            // 1-entry TX holding register update.
            if (gen_reset || !host_active) begin
                tx_pend <= 1'b0;
            end else if (tx_valid) begin
                if (!tx_pend || tx_pop) begin
                    tx_pend      <= 1'b1;
                    tx_pend_byte <= tx_byte;
                end else begin
                    tx_ovf_pend  <= 1'b1;
                end
            end else if (tx_pop) begin
                tx_pend <= 1'b0;
            end

            if (tx_discard) begin
                tx_ovf_pend <= 1'b1;
            end

            // Fold pending overflow and DTR/RTS edges only outside S_WRITE_REQ so
            // combinational mem_writedata stays stable while mem_write is asserted.
            if (host_active && state != S_WRITE_REQ) begin
                if (tx_ovf_pend) begin
                    tx_overflow <= 1'b1;
                    tx_ovf_pend <= 1'b0;
                    txp_dirty   <= 1'b1;
                end
                if (dtr_in != last_dtr || rts_in != last_rts) begin
                    last_dtr  <= dtr_in;
                    last_rts  <= rts_in;
                    txp_dirty <= 1'b1;
                end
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
                    if (!hold) begin
                        if (txp_dirty && host_active) begin
                            txp_dirty <= 1'b0;
                            op        <= WOP_TXP;
                            state     <= S_WRITE_REQ;
                        end else if (rxc_dirty && host_active) begin
                            rxc_dirty <= 1'b0;
                            op        <= WOP_RXC;
                            state     <= S_WRITE_REQ;
                        end else if (host_active && tx_pend && !tx_ring_full) begin
                            op    <= WOP_TXD;
                            state <= S_WRITE_REQ;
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
                                    tx_ovf_pend      <= 1'b0;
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
