// SPDX-License-Identifier: MIT
`include "fes_application.vh"
`include "fes_pc386_mpu401.vh"

// HPS DDR bridge for pc386 MPU-401 MIDI (TX/RX rings) and 48 kHz stereo PCM
// audio return (docs/design/fes_fabric_pc386_mpu401.yaml).
//
// Uses one 32 x 64-bit MLAB ring buffer (0 M10K blocks on Cyclone V =
// 64 stereo 48 kHz frames = 1.33 ms on-chip smoothing buffer; DDR ring stays
// 32,768 words = 1.36 s).
//
// When the host is inactive (magic != "MPU1", gen == 0, or !midi_enable):
//   - drains tx_pop = tx_valid immediately so the guest never stalls
//   - outputs midi_left = 0, midi_right = 0
//   - issues zero DDR writes and zero PCM reads
module pc386_mpu401_bridge #(
    parameter integer POLL_DIV = 4096
) (
    input  wire               clk,
    input  wire               reset,
    input  wire               hold,
    input  wire [55:0]        system_clocks,
    input  wire               audio_request, // 48 kHz frame strobe
    output wire               busy_out,
    // MPU-401 register block side
    input  wire               tx_valid,
    input  wire [7:0]         tx_data,
    output wire               tx_pop,
    output reg                rx_push,
    output reg  [7:0]         rx_data,
    input  wire               rx_full,
    input  wire               uart_mode,
    // DDR port 2 master (bursts <= 16 beats for PCM, single beats for control/MIDI)
    output wire [28:0]        mem_address,
    output wire [7:0]         mem_burstcount,
    output wire               mem_read,
    output wire               mem_write,
    output wire [63:0]        mem_writedata,
    output wire [7:0]         mem_byteenable,
    input  wire               mem_waitrequest,
    input  wire               mem_readdatavalid,
    input  wire [63:0]        mem_readdata,
    // 48 kHz stereo PCM output to pc386_audio / pc386_mixer
    output reg  signed [15:0] midi_left,
    output reg  signed [15:0] midi_right
);
    localparam [31:0] WIN_BASE = `FES_APPLICATION_HPS_DDR_WINDOW_BASE + `FES_PC386_MPU401_WINDOW_OFFSET;
    localparam [15:0] CTL_OFF  = 16'(`FES_PC386_MPU401_CONTROL_OFFSET >> 3);

    // 16-bit 64-bit-word offsets inside the 512 KiB MPU-401 window.
    localparam [15:0] HOST_CTL_OFF  = CTL_OFF + 16'(`FES_PC386_MPU401_HOST_CTL_OFFSET >> 3);
    localparam [15:0] HOST_TXC_OFF  = CTL_OFF + 16'(`FES_PC386_MPU401_HOST_TX_CONSUMED_OFFSET >> 3);
    localparam [15:0] HOST_RXP_OFF  = CTL_OFF + 16'(`FES_PC386_MPU401_HOST_RX_PRODUCED_OFFSET >> 3);
    localparam [15:0] HOST_PCMP_OFF = CTL_OFF + 16'(`FES_PC386_MPU401_HOST_PCM_PRODUCED_OFFSET >> 3);

    localparam [15:0] CORE_TXP_OFF  = CTL_OFF + 16'(`FES_PC386_MPU401_CORE_TX_PRODUCED_OFFSET >> 3);
    localparam [15:0] CORE_RXC_OFF  = CTL_OFF + 16'(`FES_PC386_MPU401_CORE_RX_CONSUMED_OFFSET >> 3);
    localparam [15:0] CORE_PCMC_OFF = CTL_OFF + 16'(`FES_PC386_MPU401_CORE_PCM_CONSUMED_OFFSET >> 3);
    localparam [15:0] CORE_STAT_OFF = CTL_OFF + 16'(`FES_PC386_MPU401_CORE_STATUS_OFFSET >> 3);

    localparam [15:0] TX_RING_OFF  = 16'(`FES_PC386_MPU401_TX_RING_OFFSET >> 3);
    localparam [15:0] RX_RING_OFF  = 16'(`FES_PC386_MPU401_RX_RING_OFFSET >> 3);
    localparam [15:0] PCM_RING_OFF = 16'(`FES_PC386_MPU401_PCM_RING_OFFSET >> 3);

    localparam [31:0] PCM_RING_WORDS = `FES_PC386_MPU401_PCM_RING_WORDS;
    localparam [8:0]  PCM_WATERMARK  = 9'(`FES_PC386_MPU401_PCM_START_WATERMARK_WORDS);

    localparam integer POLL_W = (POLL_DIV <= 2) ? 1 : $clog2(POLL_DIV);
    localparam [POLL_W-1:0] POLL_LAST = POLL_W'(POLL_DIV - 1);

    assign mem_byteenable = 8'hff;

    // 32 x 64-bit MLAB PCM buffer (0 M10K blocks on Cyclone V)
    reg  [4:0]  buf_wptr, buf_rptr;
    reg  [5:0]  buf_words;
    reg         cur_word_valid;
    reg         frame_half;
    wire [63:0] pcm_rdata;

    reg         host_active;
    reg         pcm_enable;

    wire in_pcm_rx;
    wire do_buf_write = in_pcm_rx && mem_readdatavalid;
    wire do_prefetch  = !cur_word_valid && (buf_words != 6'd0) && !reset && host_active && pcm_enable;

    pc386_ram #(.WIDTH(64), .DEPTH(32), .MLAB(1)) pcm_buf (
        .clk(clk),
        .write(do_buf_write),
        .waddress(buf_wptr),
        .wdata(mem_readdata),
        .wbyteenable(1'b1),
        .read(do_prefetch),
        .raddress(buf_rptr),
        .rdata(pcm_rdata)
    );

    // Host state (truncated to exact ring modulo+1 widths)
    reg [15:0] active_gen;
    reg [11:0] host_tx_consumed;
    reg [10:0] host_rx_produced;
    reg [15:0] host_pcm_produced;

    // Core state (32-bit published cursors match host ABI; internal cursors minimal)
    reg [31:0] tx_produced;
    reg [31:0] rx_consumed;
    reg [15:0] pcm_fetched;
    reg [31:0] pcm_consumed;
    reg [15:0] pcm_underruns;
    reg [3:0]  pcm_pub_accum;
    reg        tx_overflow;
    reg        primed;
    reg        last_uart_mode;

    // Dirty flags for Core status word updates
    reg        txp_dirty;
    reg        rxc_dirty;
    reg        pcmc_dirty;
    reg        stat_dirty;
    reg        poll_due;
    reg        tx_pop_bridge;

    reg [POLL_W-1:0] poll_timer;

    // FSM states
    localparam [2:0]
        S_IDLE       = 3'd0,
        S_READ_REQ   = 3'd1,
        S_READ_WAIT  = 3'd2,
        S_WRITE_REQ  = 3'd3,
        S_PCM_REQ    = 3'd4,
        S_PCM_WAIT   = 3'd5;

    // Sub-opcodes (mutually exclusive by FSM state)
    localparam [2:0]
        ROP_CTL  = 3'd0,
        ROP_TXC  = 3'd1,
        ROP_RXP  = 3'd2,
        ROP_PCMP = 3'd3,
        ROP_RXD  = 3'd4;

    localparam [2:0]
        WOP_TXD  = 3'd0,
        WOP_TXP  = 3'd1,
        WOP_RXC  = 3'd2,
        WOP_PCMC = 3'd3,
        WOP_STAT = 3'd4;

    reg [2:0] state;
    reg [2:0] op;
    reg [4:0] burst_rem;
    reg [1:0] poll_step;

    assign in_pcm_rx = (state == S_PCM_WAIT);
    assign busy_out  = (state != S_IDLE);

    // Combinational Avalon-MM master outputs driven from stable registered state.
    assign mem_read       = (state == S_READ_REQ) || (state == S_PCM_REQ);
    assign mem_write      = (state == S_WRITE_REQ);
    assign mem_burstcount = (state == S_PCM_REQ) ? {3'd0, burst_rem} : 8'd1;

    reg [15:0] addr_off;
    always @* begin
        if (state == S_PCM_REQ) begin
            addr_off = PCM_RING_OFF + {1'b0, pcm_fetched[14:0]};
        end else if (state == S_WRITE_REQ) begin
            case (op)
                WOP_TXD:  addr_off = TX_RING_OFF + {5'd0, tx_produced[10:0]};
                WOP_TXP:  addr_off = CORE_TXP_OFF;
                WOP_RXC:  addr_off = CORE_RXC_OFF;
                WOP_PCMC: addr_off = CORE_PCMC_OFF;
                default:  addr_off = CORE_STAT_OFF;
            endcase
        end else begin
            case (op)
                ROP_CTL:  addr_off = HOST_CTL_OFF;
                ROP_TXC:  addr_off = HOST_TXC_OFF;
                ROP_RXP:  addr_off = HOST_RXP_OFF;
                ROP_PCMP: addr_off = HOST_PCMP_OFF;
                default:  addr_off = RX_RING_OFF + {6'd0, rx_consumed[9:0]};
            endcase
        end
    end
    assign mem_address = {WIN_BASE[31:19], addr_off + WIN_BASE[18:3]};

    reg [31:0] stat_lo;
    reg [15:0] stat_hi;
    always @* begin
        case (op)
            WOP_TXP: begin
                stat_lo = tx_produced;
                stat_hi = {15'd0, uart_mode};
            end
            WOP_RXC: begin
                stat_lo = rx_consumed;
                stat_hi = 16'd0;
            end
            WOP_PCMC: begin
                stat_lo = pcm_consumed;
                stat_hi = 16'd0;
            end
            default: begin
                stat_lo = {16'd0, pcm_underruns};
                stat_hi = {14'd0, primed, tx_overflow};
            end
        endcase
    end
    assign mem_writedata = (op == WOP_TXD) ? {system_clocks, tx_data} : {stat_hi, active_gen, stat_lo};

    // Inactive host drains guest TX immediately so the guest never stalls.
    assign tx_pop = (!host_active && tx_valid) || tx_pop_bridge;

    // Available space / ring wrap computation for PCM bursts (max 16 beats)
    wire [15:0] pcm_avail_16    = host_pcm_produced - pcm_fetched;
    wire [15:0] pcm_ring_queued = host_pcm_produced - pcm_consumed[15:0];
    wire [15:0] pcm_to_end      = PCM_RING_WORDS[15:0] - {1'b0, pcm_fetched[14:0]};
    wire [5:0]  buf_free        = 6'd32 - buf_words;
    wire [4:0]  pcm_avail_cap   = (|pcm_avail_16[15:4]) ? 5'd16 : {1'b0, pcm_avail_16[3:0]};
    wire [4:0]  pcm_end_cap     = (|pcm_to_end[15:4])   ? 5'd16 : {1'b0, pcm_to_end[3:0]};
    wire [4:0]  buf_free_cap    = (|buf_free[5:4])      ? 5'd16 : {1'b0, buf_free[3:0]};
    wire [4:0]  burst_ab        = (pcm_avail_cap < pcm_end_cap) ? pcm_avail_cap : pcm_end_cap;
    wire [4:0]  next_burst_5    = (burst_ab < buf_free_cap)     ? burst_ab      : buf_free_cap;

    wire [11:0] tx_used      = tx_produced[11:0] - host_tx_consumed;
    wire        tx_ring_full = tx_used[11];
    wire        pcm_can_fetch = host_active && pcm_enable && (buf_words <= 6'd16) &&
                                (host_pcm_produced != pcm_fetched) && (next_burst_5 != 5'd0);
    wire        rx_can_fetch  = host_active && (rx_consumed[10:0] != host_rx_produced) && !rx_full;

    // Shared synchronous clear strobes so Quartus maps resets to LAB SCLR.
    wire ctl_valid = (mem_readdata[31:0] == `FES_PC386_MPU401_MAGIC) &&
                     (mem_readdata[47:32] != 16'd0) &&
                     mem_readdata[49];
    wire gen_reset = (state == S_READ_WAIT) && mem_readdatavalid && (op == ROP_CTL) &&
                     ctl_valid && (!host_active || mem_readdata[47:32] != active_gen);
    wire buf_flush = reset || gen_reset || !host_active || !pcm_enable;
    wire buf_nonempty = primed || (buf_words != 6'd0) || cur_word_valid;

    // Generation-reset cursors and status counters
    always @(posedge clk) begin
        if (reset || gen_reset) begin
            host_tx_consumed  <= 12'd0;
            host_rx_produced  <= 11'd0;
            host_pcm_produced <= 16'd0;
            tx_produced       <= 32'd0;
            rx_consumed       <= 32'd0;
            pcm_fetched       <= 16'd0;
            pcm_consumed      <= 32'd0;
            pcm_underruns     <= 16'd0;
            pcm_pub_accum     <= 4'd0;
            tx_overflow       <= 1'b0;
        end else begin
            if (!host_active || !pcm_enable) begin
                if (buf_nonempty)
                    pcm_fetched <= pcm_consumed[15:0];
            end else begin
                if (state == S_PCM_WAIT && mem_readdatavalid)
                    pcm_fetched <= pcm_fetched + 16'd1;
                if (audio_request && primed) begin
                    if (!cur_word_valid) begin
                        if (pcm_underruns != 16'hffff)
                            pcm_underruns <= pcm_underruns + 16'd1;
                    end else if (frame_half) begin
                        pcm_consumed  <= pcm_consumed + 32'd1;
                        pcm_pub_accum <= pcm_pub_accum + 4'd1;
                    end
                end
            end

            if (state == S_IDLE && !hold && !txp_dirty && !rxc_dirty && !pcmc_dirty &&
                !stat_dirty && host_active && tx_valid && !tx_pop_bridge && tx_ring_full) begin
                tx_overflow <= 1'b1;
            end
            if (state == S_WRITE_REQ && !mem_waitrequest && op == WOP_TXD) begin
                tx_produced <= tx_produced + 32'd1;
            end
            if (state == S_READ_WAIT && mem_readdatavalid) begin
                case (op)
                    ROP_TXC:  if (mem_readdata[47:32] == active_gen) host_tx_consumed  <= mem_readdata[11:0];
                    ROP_RXP:  if (mem_readdata[47:32] == active_gen) host_rx_produced  <= mem_readdata[10:0];
                    ROP_PCMP: if (mem_readdata[47:32] == active_gen) host_pcm_produced <= mem_readdata[15:0];
                    ROP_RXD:  rx_consumed <= rx_consumed + 32'd1;
                    default: ;
                endcase
            end
        end
    end

    // PCM smoothing buffer pointers and playback output
    always @(posedge clk) begin
        if (buf_flush) begin
            buf_wptr       <= 5'd0;
            buf_rptr       <= 5'd0;
            buf_words      <= 6'd0;
            cur_word_valid <= 1'b0;
            frame_half     <= 1'b0;
            primed         <= 1'b0;
            midi_left      <= 16'sd0;
            midi_right     <= 16'sd0;
        end else begin
            if (do_prefetch)
                cur_word_valid <= 1'b1;

            if (do_buf_write && !do_prefetch)      buf_words <= buf_words + 6'd1;
            else if (!do_buf_write && do_prefetch) buf_words <= buf_words - 6'd1;
            if (do_buf_write) buf_wptr <= buf_wptr + 5'd1;
            if (do_prefetch)  buf_rptr <= buf_rptr + 5'd1;

            // Unmute once host DDR watermark (64 words) and local prefetch (16 words) are ready
            if (!primed && (pcm_ring_queued >= {7'd0, PCM_WATERMARK}) && (buf_words >= 6'd16))
                primed <= 1'b1;

            if (audio_request) begin
                if (!primed) begin
                    midi_left  <= 16'sd0;
                    midi_right <= 16'sd0;
                end else if (!cur_word_valid) begin
                    midi_left  <= 16'sd0;
                    midi_right <= 16'sd0;
                    primed     <= 1'b0;
                end else if (!frame_half) begin
                    midi_left  <= $signed(pcm_rdata[15:0]);
                    midi_right <= $signed(pcm_rdata[31:16]);
                    frame_half <= 1'b1;
                end else begin
                    midi_left      <= $signed(pcm_rdata[47:32]);
                    midi_right     <= $signed(pcm_rdata[63:48]);
                    frame_half     <= 1'b0;
                    cur_word_valid <= 1'b0;
                end
            end
        end
    end

    // Host control, dirty flags, poll timer, and DDR port 2 FSM
    always @(posedge clk) begin
        rx_push       <= 1'b0;
        tx_pop_bridge <= 1'b0;

        if (reset) begin
            state          <= S_IDLE;
            op             <= ROP_CTL;
            burst_rem      <= 5'd0;
            poll_timer     <= '0;
            poll_due       <= 1'b0;
            poll_step      <= 2'd0;
            host_active    <= 1'b0;
            pcm_enable     <= 1'b0;
            active_gen     <= 16'd0;
            last_uart_mode <= 1'b0;
            txp_dirty      <= 1'b0;
            rxc_dirty      <= 1'b0;
            pcmc_dirty     <= 1'b0;
            stat_dirty     <= 1'b0;
            rx_data        <= 8'd0;
        end else begin
            // Track uart_mode transitions for CoreTxProduced publication
            if (host_active && (uart_mode != last_uart_mode)) begin
                last_uart_mode <= uart_mode;
                txp_dirty      <= 1'b1;
            end

            // Periodic poll timer
            if (!hold) begin
                if (poll_timer == POLL_LAST) begin
                    poll_timer <= '0;
                    poll_due   <= 1'b1;
                end else begin
                    poll_timer <= poll_timer + 1'b1;
                end
            end

            // Status dirty triggers matching PCM/buffer state transitions
            if (!host_active || !pcm_enable) begin
                if (host_active && buf_nonempty)
                    stat_dirty <= 1'b1;
            end else begin
                if (!primed && (pcm_ring_queued >= {7'd0, PCM_WATERMARK}) && (buf_words >= 6'd16))
                    stat_dirty <= 1'b1;
                if (audio_request && primed) begin
                    if (!cur_word_valid)
                        stat_dirty <= 1'b1;
                    else if (frame_half && pcm_pub_accum == 4'd15)
                        pcmc_dirty <= 1'b1;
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
                        end else if (pcmc_dirty && host_active) begin
                            pcmc_dirty <= 1'b0;
                            op         <= WOP_PCMC;
                            state      <= S_WRITE_REQ;
                        end else if (stat_dirty && host_active) begin
                            stat_dirty <= 1'b0;
                            op         <= WOP_STAT;
                            state      <= S_WRITE_REQ;
                        end else if (host_active && tx_valid && !tx_pop_bridge) begin
                            if (tx_ring_full) begin
                                // Drop byte so guest never wedges on a full ring.
                                tx_pop_bridge <= 1'b1;
                                if (!tx_overflow)
                                    stat_dirty <= 1'b1;
                            end else begin
                                op    <= WOP_TXD;
                                state <= S_WRITE_REQ;
                            end
                        end else if (pcm_can_fetch) begin
                            burst_rem <= next_burst_5;
                            state     <= S_PCM_REQ;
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
                                    2'd0: begin op <= ROP_CTL;  poll_step <= 2'd1; end
                                    2'd1: begin op <= ROP_TXC;  poll_step <= 2'd2; end
                                    2'd2: begin op <= ROP_RXP;  poll_step <= 2'd3; end
                                    default: begin op <= ROP_PCMP; poll_step <= 2'd0; end
                                endcase
                            end
                        end
                    end
                end

                S_WRITE_REQ: begin
                    if (!mem_waitrequest) begin
                        if (op == WOP_TXD) begin
                            tx_pop_bridge <= 1'b1;
                            txp_dirty     <= 1'b1;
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
                                if (!host_active || mem_readdata[47:32] != active_gen) begin
                                    host_active    <= 1'b1;
                                    active_gen     <= mem_readdata[47:32];
                                    pcm_enable     <= mem_readdata[48];
                                    last_uart_mode <= uart_mode;
                                    txp_dirty      <= 1'b1;
                                    rxc_dirty      <= 1'b1;
                                    pcmc_dirty     <= 1'b1;
                                    stat_dirty     <= 1'b1;
                                end else begin
                                    pcm_enable <= mem_readdata[48];
                                end
                            end else begin
                                host_active <= 1'b0;
                                pcm_enable  <= 1'b0;
                            end
                        end else if (op == ROP_RXD) begin
                            rx_data   <= mem_readdata[7:0];
                            rx_push   <= 1'b1;
                            rxc_dirty <= 1'b1;
                        end
                        state <= S_IDLE;
                    end
                end

                S_PCM_REQ: begin
                    if (!mem_waitrequest)
                        state <= S_PCM_WAIT;
                end

                S_PCM_WAIT: begin
                    if (mem_readdatavalid) begin
                        if (burst_rem == 5'd1) begin
                            burst_rem <= 5'd0;
                            state     <= S_IDLE;
                        end else begin
                            burst_rem <= burst_rem - 5'd1;
                        end
                    end
                end

                default: state <= S_IDLE;
            endcase
        end
    end
endmodule
