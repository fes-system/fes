// SPDX-License-Identifier: MIT
`include "fes_application.vh"
`include "fes_pc386_net.vh"

// Paravirtualized Ethernet frame ring bridge for DE25 pc386
// (fes.fabric.pc386-net, I/O 0x300-0x30F, IRQ 10, DDR window 0x025A0000..0x025BFFFF).
//
// Synchronous in `clk` (zero CDC). Uses two M20K bounce buffers (TX and RX,
// 1024 x 16-bit each), a single shared 64-bit beat_buf register, single-beat
// 64-bit DDR port 2 transfers, and zero adders in mem_address (128 KiB aligned).
//
// When the host is inactive (magic != "NET1", gen == 0, or !enable):
//   - returns 0xFF on ID_CMD (0x300), drives irq_out low
//   - clears tx_busy, tx_pend, rx_ready, link_up
//   - issues zero DDR writes
module pc386_net_bridge #(
    parameter integer POLL_DIV = 4096
) (
    input  wire        clk,
    input  wire        reset,
    input  wire        hold,
    output wire        busy_out,
    // ISA I/O side (0x300-0x30F, 0x304 is isa16 word port)
    input  wire        io_access,
    input  wire        io_write,
    input  wire        io_word,
    input  wire [3:0]  io_addr,
    input  wire [15:0] io_wdata,
    output wire [15:0] io_rdata,
    output wire        irq_out,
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
    localparam [31:0] WIN_BASE = `FES_APPLICATION_HPS_DDR_WINDOW_BASE + `FES_PC386_NET_WINDOW_OFFSET;

    // 64-bit beat offsets inside the 128 KiB aligned window (zero adders).
    localparam [13:0] HOST_CTL_OFF = 14'(`FES_PC386_NET_HOST_CTL_OFFSET >> 3);
    localparam [13:0] HOST_MAC_OFF = 14'(`FES_PC386_NET_HOST_MAC_OFFSET >> 3);
    localparam [13:0] HOST_TXC_OFF = 14'(`FES_PC386_NET_HOST_TX_CONSUMED_OFFSET >> 3);
    localparam [13:0] HOST_RXP_OFF = 14'(`FES_PC386_NET_HOST_RX_PRODUCED_OFFSET >> 3);
    localparam [13:0] CORE_TXP_OFF = 14'(`FES_PC386_NET_CORE_TX_PRODUCED_OFFSET >> 3);
    localparam [13:0] CORE_RXC_OFF = 14'(`FES_PC386_NET_CORE_RX_CONSUMED_OFFSET >> 3);

    localparam [7:0] CMD_RESET     = 8'h01;
    localparam [7:0] CMD_TX_SUBMIT = 8'h02;
    localparam [7:0] CMD_RX_ACK    = 8'h03;
    localparam [7:0] CMD_RX_REWIND = 8'h04;
    localparam [7:0] NIC_ID        = 8'hF5;

    localparam integer POLL_W = (POLL_DIV <= 2) ? 1 : $clog2(POLL_DIV);
    localparam [POLL_W-1:0] POLL_LAST = POLL_W'(POLL_DIV - 1);

    assign mem_byteenable = 8'hff;

    // Host and core protocol state.
    reg        host_active;
    reg        link_up;
    reg [15:0] active_gen;
    reg [47:0] mac_addr;
    reg [4:0]  host_tx_consumed;
    reg [4:0]  host_rx_produced;
    reg [31:0] tx_produced;
    reg [31:0] rx_consumed;
    reg        tx_overflow;
    reg        rx_overflow;
    reg        tx_ovf_pend;
    reg        rx_ovf_pend;
    reg        txp_dirty;
    reg        rxc_dirty;
    reg        reset_pend;
    reg        await_mac_activate;

    // Guest-facing register state.
    reg [2:0]  isr;          // [0] RX_READY, [1] TX_DONE, [2] LINK_CHG
    reg [2:0]  imr;
    reg        tx_busy;
    reg        tx_pend;
    reg        rx_ready;
    reg [10:0] tx_len;
    reg [10:0] rx_len;
    reg [9:0]  tx_wptr;
    reg [9:0]  rx_rptr;

    // DMA state.
    reg [63:0] beat_buf;
    reg [7:0]  beat_idx;
    reg [1:0]  sub_word;
    reg [9:0]  tx_widx;
    reg [9:0]  tx_total_words;
    reg [9:0]  rx_widx;
    reg [9:0]  rx_total_words;

    reg [POLL_W-1:0] poll_timer;
    reg        poll_due;
    reg [1:0]  poll_step;

    localparam [3:0]
        S_IDLE        = 4'd0,
        S_READ_REQ    = 4'd1,
        S_READ_WAIT   = 4'd2,
        S_WRITE_REQ   = 4'd3,
        S_TX_HDR      = 4'd4,
        S_TX_RD       = 4'd5,
        S_TX_CAP      = 4'd6,
        S_TX_WR       = 4'd7,
        S_RX_HDR_REQ  = 4'd8,
        S_RX_HDR_WAIT = 4'd9,
        S_RX_RD_REQ   = 4'd10,
        S_RX_RD_WAIT  = 4'd11,
        S_RX_WR_BUF   = 4'd12,
        S_RX_PRIME    = 4'd13,
        S_RX_DONE     = 4'd14;

    localparam [1:0]
        ROP_CTL = 2'd0,
        ROP_MAC = 2'd1,
        ROP_TXC = 2'd2,
        ROP_RXP = 2'd3;

    localparam [0:0]
        WOP_TXP = 1'b0,
        WOP_RXC = 1'b1;

    reg [3:0] state;
    reg [1:0] rop;
    reg [0:0] wop;

    wire [4:0] tx_used      = tx_produced[4:0] - host_tx_consumed;
    wire       tx_ring_full = tx_used[4];
    wire       tx_ready     = host_active && !tx_busy && !tx_ring_full;
    assign irq_out          = host_active && (|(isr & imr));
    assign busy_out         = (state != S_IDLE) || tx_busy;

    // Two M20K bounce buffers: 1024 x 16-bit (holds max 1518-byte frame cleanly).
    wire       tx_buf_we    = io_access && io_write && (io_addr == 4'h4) && !tx_busy && (tx_wptr < 10'd760);
    wire       tx_buf_re    = (state == S_TX_RD);
    wire [15:0] tx_buf_rdata;
    pc386_ram #(.WIDTH(16), .DEPTH(1024), .BYTES(1)) tx_buf (
        .clk(clk),
        .write(tx_buf_we),
        .waddress(tx_wptr),
        .wdata(io_wdata),
        .wbyteenable(1'b1),
        .read(tx_buf_re),
        .raddress(tx_widx),
        .rdata(tx_buf_rdata)
    );

    wire       guest_rx_rd   = io_access && !io_write && (io_addr == 4'h4) && rx_ready;
    wire       guest_rx_rwnd = io_access && io_write && (io_addr == 4'h0) && (io_wdata[7:0] == CMD_RX_REWIND);
    wire       rx_buf_we     = (state == S_RX_WR_BUF);
    wire [15:0] rx_buf_wdata = beat_buf[16 * sub_word +: 16];
    wire       rx_buf_re     = (state == S_RX_PRIME) || guest_rx_rwnd || guest_rx_rd;
    wire [9:0] rx_buf_raddr  = (state == S_RX_PRIME || guest_rx_rwnd) ? 10'd0 : (rx_rptr + 10'd1);
    wire [15:0] rx_buf_rdata;
    pc386_ram #(.WIDTH(16), .DEPTH(1024), .BYTES(1)) rx_buf (
        .clk(clk),
        .write(rx_buf_we),
        .waddress(rx_widx),
        .wdata(rx_buf_wdata),
        .wbyteenable(1'b1),
        .read(rx_buf_re),
        .raddress(rx_buf_raddr),
        .rdata(rx_buf_rdata)
    );

    // Register read mux.
    reg [7:0] reg_byte;
    always @* begin
        case (io_addr)
            4'h0: reg_byte = host_active ? NIC_ID : 8'hff;
            4'h1: reg_byte = {1'b0, irq_out, rx_overflow, tx_overflow, rx_ready, tx_ready, link_up, host_active};
            4'h2: reg_byte = {5'd0, isr};
            4'h3: reg_byte = {5'd0, imr};
            4'h6: reg_byte = tx_len[7:0];
            4'h7: reg_byte = {5'd0, tx_len[10:8]};
            4'h8: reg_byte = rx_len[7:0];
            4'h9: reg_byte = {5'd0, rx_len[10:8]};
            4'ha: reg_byte = mac_addr[7:0];
            4'hb: reg_byte = mac_addr[15:8];
            4'hc: reg_byte = mac_addr[23:16];
            4'hd: reg_byte = mac_addr[31:24];
            4'he: reg_byte = mac_addr[39:32];
            4'hf: reg_byte = mac_addr[47:40];
            default: reg_byte = 8'hff;
        endcase
    end
    assign io_rdata = (io_addr == 4'h4) ? rx_buf_rdata : {8'hff, reg_byte};

    // DDR port 2 single-beat signals.
    assign mem_read  = (state == S_READ_REQ) || (state == S_RX_HDR_REQ) || (state == S_RX_RD_REQ);
    assign mem_write = (state == S_WRITE_REQ) || (state == S_TX_HDR) || (state == S_TX_WR);

    assign mem_writedata =
        (state == S_TX_HDR)    ? {tx_produced, 16'd0, 5'd0, tx_len} :
        (state == S_TX_WR)     ? beat_buf :
        (wop == WOP_TXP)       ? {14'd0, rx_overflow, tx_overflow, active_gen, tx_produced} :
                                 {16'd0, active_gen, rx_consumed};

    reg [13:0] addr_off;
    always @* begin
        case (state)
            S_TX_HDR:      addr_off = {2'b01, tx_produced[3:0], 8'd0};
            S_TX_WR:       addr_off = {2'b01, tx_produced[3:0], beat_idx};
            S_RX_HDR_REQ:  addr_off = {2'b10, rx_consumed[3:0], 8'd0};
            S_RX_RD_REQ:   addr_off = {2'b10, rx_consumed[3:0], beat_idx};
            S_WRITE_REQ:   addr_off = (wop == WOP_TXP) ? CORE_TXP_OFF : CORE_RXC_OFF;
            default: begin
                case (rop)
                    ROP_CTL: addr_off = HOST_CTL_OFF;
                    ROP_MAC: addr_off = HOST_MAC_OFF;
                    ROP_TXC: addr_off = HOST_TXC_OFF;
                    default: addr_off = HOST_RXP_OFF;
                endcase
            end
        endcase
    end
    // WIN_BASE is 128 KiB aligned (WIN_BASE[16:0] == 0), so addr_off needs no adder.
    assign mem_address = {WIN_BASE[31:17], addr_off};

    wire ctl_valid = (mem_readdata[31:0] == `FES_PC386_NET_MAGIC) &&
                     (mem_readdata[47:32] != 16'd0) &&
                     mem_readdata[48];
    wire ctl_link  = mem_readdata[49];
    wire [10:0] rx_hdr_len = mem_readdata[10:0];
    wire rx_hdr_ok = (mem_readdata[15:0] >= 16'd14) && (mem_readdata[15:0] <= 16'd1518);
    wire rx_can_fetch = host_active && !rx_ready && (rx_consumed[4:0] != host_rx_produced);
    wire [10:0] tx_len_padded = tx_len + 11'd1;
    wire [10:0] rx_len_padded = rx_hdr_len + 11'd1;

    /* verilator lint_off UNUSEDSIGNAL */
    wire unused_net = ^{io_word, tx_used[3:0], WIN_BASE[16:0], tx_len_padded[0], rx_len_padded[0]};
    /* verilator lint_on UNUSEDSIGNAL */

    always @(posedge clk) begin
        if (reset) begin
            state              <= S_IDLE;
            rop                <= ROP_CTL;
            wop                <= WOP_TXP;
            host_active        <= 1'b0;
            link_up            <= 1'b0;
            active_gen         <= 16'd0;
            mac_addr           <= 48'd0;
            host_tx_consumed   <= 5'd0;
            host_rx_produced   <= 5'd0;
            tx_produced        <= 32'd0;
            rx_consumed        <= 32'd0;
            tx_overflow        <= 1'b0;
            rx_overflow        <= 1'b0;
            tx_ovf_pend        <= 1'b0;
            rx_ovf_pend        <= 1'b0;
            txp_dirty          <= 1'b0;
            rxc_dirty          <= 1'b0;
            reset_pend         <= 1'b0;
            await_mac_activate <= 1'b0;
            isr                <= 3'd0;
            imr                <= 3'd0;
            tx_busy            <= 1'b0;
            tx_pend            <= 1'b0;
            rx_ready           <= 1'b0;
            tx_len             <= 11'd0;
            rx_len             <= 11'd0;
            tx_wptr            <= 10'd0;
            rx_rptr            <= 10'd0;
            beat_buf           <= 64'd0;
            beat_idx           <= 8'd0;
            sub_word           <= 2'd0;
            tx_widx            <= 10'd0;
            tx_total_words     <= 10'd0;
            rx_widx            <= 10'd0;
            rx_total_words     <= 10'd0;
            poll_timer         <= '0;
            poll_due           <= 1'b0;
            poll_step          <= 2'd0;
        end else begin
            // Guest I/O writes & reads.
            if (io_access) begin
                if (io_write) begin
                    case (io_addr)
                        4'h0: begin
                            case (io_wdata[7:0])
                                CMD_RESET: begin
                                    if (state == S_IDLE) begin
                                        isr         <= 3'd0;
                                        imr         <= 3'd0;
                                        tx_busy     <= 1'b0;
                                        tx_pend     <= 1'b0;
                                        rx_ready    <= 1'b0;
                                        tx_len      <= 11'd0;
                                        rx_len      <= 11'd0;
                                        tx_wptr     <= 10'd0;
                                        rx_rptr     <= 10'd0;
                                        tx_overflow <= 1'b0;
                                        rx_overflow <= 1'b0;
                                        tx_ovf_pend <= 1'b0;
                                        rx_ovf_pend <= 1'b0;
                                    end else begin
                                        reset_pend  <= 1'b1;
                                    end
                                end
                                CMD_TX_SUBMIT: begin
                                    if (host_active && !tx_busy && (tx_len >= 11'd14) && (tx_len <= 11'd1518)) begin
                                        if (tx_ring_full) begin
                                            tx_ovf_pend <= 1'b1;
                                        end else begin
                                            tx_busy        <= 1'b1;
                                            tx_pend        <= 1'b1;
                                            tx_total_words <= tx_len_padded[10:1];
                                        end
                                    end
                                end
                                CMD_RX_ACK: begin
                                    if (rx_ready) begin
                                        rx_ready    <= 1'b0;
                                        rx_rptr     <= 10'd0;
                                        rx_consumed <= rx_consumed + 32'd1;
                                        rxc_dirty   <= 1'b1;
                                    end
                                end
                                CMD_RX_REWIND: begin
                                    rx_rptr <= 10'd0;
                                end
                                default: ;
                            endcase
                        end
                        4'h2: isr <= isr & ~io_wdata[2:0];
                        4'h3: imr <= io_wdata[2:0];
                        4'h4: if (!tx_busy && tx_wptr < 10'd760) tx_wptr <= tx_wptr + 10'd1;
                        4'h6: tx_len[7:0]  <= io_wdata[7:0];
                        4'h7: begin
                            tx_len[10:8] <= io_wdata[2:0];
                            if (!tx_busy) tx_wptr <= 10'd0;
                        end
                        default: ;
                    endcase
                end else if (io_addr == 4'h4 && rx_ready) begin
                    if (rx_rptr < 10'd760) rx_rptr <= rx_rptr + 10'd1;
                end
            end

            // Fold pending overflow flags outside S_WRITE_REQ so mem_writedata stays stable.
            if (host_active && state != S_WRITE_REQ) begin
                if (tx_ovf_pend) begin
                    tx_overflow <= 1'b1;
                    tx_ovf_pend <= 1'b0;
                    txp_dirty   <= 1'b1;
                end
                if (rx_ovf_pend) begin
                    rx_overflow <= 1'b1;
                    rx_ovf_pend <= 1'b0;
                    txp_dirty   <= 1'b1;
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

            // Main single-beat DDR port 2 & frame DMA FSM.
            case (state)
                S_IDLE: begin
                    if (reset_pend) begin
                        reset_pend  <= 1'b0;
                        isr         <= 3'd0;
                        imr         <= 3'd0;
                        tx_busy     <= 1'b0;
                        tx_pend     <= 1'b0;
                        rx_ready    <= 1'b0;
                        tx_len      <= 11'd0;
                        rx_len      <= 11'd0;
                        tx_wptr     <= 10'd0;
                        rx_rptr     <= 10'd0;
                        tx_overflow <= 1'b0;
                        rx_overflow <= 1'b0;
                        tx_ovf_pend <= 1'b0;
                        rx_ovf_pend <= 1'b0;
                    end else if (!hold) begin
                        if (await_mac_activate) begin
                            rop   <= ROP_MAC;
                            state <= S_READ_REQ;
                        end else if (txp_dirty && host_active) begin
                            txp_dirty <= 1'b0;
                            wop       <= WOP_TXP;
                            state     <= S_WRITE_REQ;
                        end else if (rxc_dirty && host_active) begin
                            rxc_dirty <= 1'b0;
                            wop       <= WOP_RXC;
                            state     <= S_WRITE_REQ;
                        end else if (host_active && tx_pend) begin
                            tx_pend  <= 1'b0;
                            tx_widx  <= 10'd0;
                            beat_idx <= 8'd1;
                            sub_word <= 2'd0;
                            beat_buf <= 64'd0;
                            state    <= S_TX_HDR;
                        end else if (rx_can_fetch) begin
                            state <= S_RX_HDR_REQ;
                        end else if (poll_due) begin
                            poll_due <= 1'b0;
                            state    <= S_READ_REQ;
                            if (!host_active) begin
                                rop       <= ROP_CTL;
                                poll_step <= 2'd0;
                            end else begin
                                case (poll_step)
                                    2'd0: begin rop <= ROP_CTL; poll_step <= 2'd1; end
                                    2'd1: begin rop <= ROP_TXC; poll_step <= 2'd2; end
                                    default: begin rop <= ROP_RXP; poll_step <= 2'd0; end
                                endcase
                            end
                        end
                    end
                end

                S_READ_REQ: begin
                    if (!mem_waitrequest) state <= S_READ_WAIT;
                end

                S_READ_WAIT: begin
                    if (mem_readdatavalid) begin
                        state <= S_IDLE;
                        case (rop)
                            ROP_CTL: begin
                                if (!ctl_valid) begin
                                    host_active        <= 1'b0;
                                    link_up            <= 1'b0;
                                    await_mac_activate <= 1'b0;
                                    tx_busy            <= 1'b0;
                                    tx_pend            <= 1'b0;
                                    rx_ready           <= 1'b0;
                                    txp_dirty          <= 1'b0;
                                    rxc_dirty          <= 1'b0;
                                end else if (!host_active || mem_readdata[47:32] != active_gen) begin
                                    // Activate new generation after reading MAC so MAC0..5 are ready when ID=0xF5.
                                    host_active        <= 1'b0;
                                    await_mac_activate <= 1'b1;
                                    active_gen         <= mem_readdata[47:32];
                                    link_up            <= ctl_link;
                                    host_tx_consumed   <= 5'd0;
                                    host_rx_produced   <= 5'd0;
                                    tx_produced        <= 32'd0;
                                    rx_consumed        <= 32'd0;
                                    tx_overflow        <= 1'b0;
                                    rx_overflow        <= 1'b0;
                                    tx_ovf_pend        <= 1'b0;
                                    rx_ovf_pend        <= 1'b0;
                                    txp_dirty          <= 1'b1;
                                    rxc_dirty          <= 1'b1;
                                    tx_busy            <= 1'b0;
                                    tx_pend            <= 1'b0;
                                    rx_ready           <= 1'b0;
                                    tx_wptr            <= 10'd0;
                                    rx_rptr            <= 10'd0;
                                    isr                <= 3'd0;
                                    poll_step          <= 2'd1;
                                end else begin
                                    if (ctl_link != link_up) begin
                                        link_up <= ctl_link;
                                        isr[2]  <= 1'b1;
                                    end
                                end
                            end
                            ROP_MAC: begin
                                await_mac_activate <= 1'b0;
                                if (mem_readdata[63:48] == active_gen) begin
                                    mac_addr    <= mem_readdata[47:0];
                                    host_active <= 1'b1;
                                    if (link_up) isr[2] <= 1'b1;
                                end else begin
                                    // Host raced to a new gen; retry control poll.
                                    host_active <= 1'b0;
                                    poll_due    <= 1'b1;
                                end
                            end
                            ROP_TXC: begin
                                if (mem_readdata[47:32] == active_gen)
                                    host_tx_consumed <= mem_readdata[4:0];
                            end
                            ROP_RXP: begin
                                if (mem_readdata[47:32] == active_gen)
                                    host_rx_produced <= mem_readdata[4:0];
                            end
                        endcase
                    end
                end

                S_WRITE_REQ: begin
                    if (!mem_waitrequest) state <= S_IDLE;
                end

                S_TX_HDR: begin
                    if (!mem_waitrequest) state <= S_TX_RD;
                end

                S_TX_RD: begin
                    state <= S_TX_CAP;
                end

                S_TX_CAP: begin
                    beat_buf[16 * sub_word +: 16] <= tx_buf_rdata;
                    tx_widx <= tx_widx + 10'd1;
                    if (sub_word == 2'd3 || (tx_widx + 10'd1) == tx_total_words) begin
                        state <= S_TX_WR;
                    end else begin
                        sub_word <= sub_word + 2'd1;
                        state    <= S_TX_RD;
                    end
                end

                S_TX_WR: begin
                    if (!mem_waitrequest) begin
                        if (tx_widx >= tx_total_words) begin
                            tx_produced <= tx_produced + 32'd1;
                            txp_dirty   <= 1'b1;
                            tx_busy     <= 1'b0;
                            tx_wptr     <= 10'd0;
                            isr[1]      <= 1'b1;
                            state       <= S_IDLE;
                        end else begin
                            beat_idx <= beat_idx + 8'd1;
                            sub_word <= 2'd0;
                            beat_buf <= 64'd0;
                            state    <= S_TX_RD;
                        end
                    end
                end

                S_RX_HDR_REQ: begin
                    if (!mem_waitrequest) state <= S_RX_HDR_WAIT;
                end

                S_RX_HDR_WAIT: begin
                    if (mem_readdatavalid) begin
                        if (!rx_hdr_ok) begin
                            rx_consumed <= rx_consumed + 32'd1;
                            rxc_dirty   <= 1'b1;
                            rx_ovf_pend <= 1'b1;
                            state       <= S_IDLE;
                        end else begin
                            rx_len         <= rx_hdr_len;
                            rx_total_words <= rx_len_padded[10:1];
                            rx_widx        <= 10'd0;
                            beat_idx       <= 8'd1;
                            state          <= S_RX_RD_REQ;
                        end
                    end
                end

                S_RX_RD_REQ: begin
                    if (!mem_waitrequest) state <= S_RX_RD_WAIT;
                end

                S_RX_RD_WAIT: begin
                    if (mem_readdatavalid) begin
                        beat_buf <= mem_readdata;
                        sub_word <= 2'd0;
                        state    <= S_RX_WR_BUF;
                    end
                end

                S_RX_WR_BUF: begin
                    rx_widx <= rx_widx + 10'd1;
                    if ((rx_widx + 10'd1) == rx_total_words) begin
                        state <= S_RX_PRIME;
                    end else if (sub_word == 2'd3) begin
                        beat_idx <= beat_idx + 8'd1;
                        state    <= S_RX_RD_REQ;
                    end else begin
                        sub_word <= sub_word + 2'd1;
                    end
                end

                S_RX_PRIME: begin
                    rx_rptr <= 10'd0;
                    state   <= S_RX_DONE;
                end

                S_RX_DONE: begin
                    if (!reset_pend) begin
                        rx_ready <= 1'b1;
                        isr[0]   <= 1'b1;
                    end
                    state <= S_IDLE;
                end

                default: state <= S_IDLE;
            endcase
        end
    end
endmodule
