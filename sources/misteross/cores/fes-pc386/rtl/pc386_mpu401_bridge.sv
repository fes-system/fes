// SPDX-License-Identifier: MIT
`include "fes_application.vh"
`include "fes_pc386_mpu401.vh"

// HPS DDR bridge for pc386 MPU-401 MIDI (TX/RX rings) and 48 kHz stereo PCM
// audio return (docs/design/fes_fabric_pc386_mpu401.yaml).
//
// Uses one 256 x 64-bit M10K ring buffer (2 M10K blocks on Cyclone V =
// 512 stereo 48 kHz frames = 10.67 ms).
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
    output reg  [28:0]        mem_address,
    output reg  [7:0]         mem_burstcount,
    output reg                mem_read,
    output reg                mem_write,
    output reg  [63:0]        mem_writedata,
    output wire [7:0]         mem_byteenable,
    input  wire               mem_waitrequest,
    input  wire               mem_readdatavalid,
    input  wire [63:0]        mem_readdata,
    // 48 kHz stereo PCM output to pc386_audio / pc386_mixer
    output reg  signed [15:0] midi_left,
    output reg  signed [15:0] midi_right
);
    localparam [31:0] WIN_BASE = `FES_APPLICATION_HPS_DDR_WINDOW_BASE + `FES_PC386_MPU401_WINDOW_OFFSET;
    localparam [31:0] CTL_BASE = WIN_BASE + `FES_PC386_MPU401_CONTROL_OFFSET;

    localparam [28:0] HOST_CTL_WORD  = CTL_BASE[31:3] + 29'(`FES_PC386_MPU401_HOST_CTL_OFFSET >> 3);
    localparam [28:0] HOST_TXC_WORD  = CTL_BASE[31:3] + 29'(`FES_PC386_MPU401_HOST_TX_CONSUMED_OFFSET >> 3);
    localparam [28:0] HOST_RXP_WORD  = CTL_BASE[31:3] + 29'(`FES_PC386_MPU401_HOST_RX_PRODUCED_OFFSET >> 3);
    localparam [28:0] HOST_PCMP_WORD = CTL_BASE[31:3] + 29'(`FES_PC386_MPU401_HOST_PCM_PRODUCED_OFFSET >> 3);

    localparam [28:0] CORE_TXP_WORD  = CTL_BASE[31:3] + 29'(`FES_PC386_MPU401_CORE_TX_PRODUCED_OFFSET >> 3);
    localparam [28:0] CORE_RXC_WORD  = CTL_BASE[31:3] + 29'(`FES_PC386_MPU401_CORE_RX_CONSUMED_OFFSET >> 3);
    localparam [28:0] CORE_PCMC_WORD = CTL_BASE[31:3] + 29'(`FES_PC386_MPU401_CORE_PCM_CONSUMED_OFFSET >> 3);
    localparam [28:0] CORE_STAT_WORD = CTL_BASE[31:3] + 29'(`FES_PC386_MPU401_CORE_STATUS_OFFSET >> 3);

    localparam [28:0] TX_RING_BASE  = WIN_BASE[31:3] + 29'(`FES_PC386_MPU401_TX_RING_OFFSET >> 3);
    localparam [28:0] RX_RING_BASE  = WIN_BASE[31:3] + 29'(`FES_PC386_MPU401_RX_RING_OFFSET >> 3);
    localparam [28:0] PCM_RING_BASE = WIN_BASE[31:3] + 29'(`FES_PC386_MPU401_PCM_RING_OFFSET >> 3);

    localparam [31:0] TX_SLOTS       = `FES_PC386_MPU401_TX_RING_SLOTS;
    localparam [31:0] PCM_RING_WORDS = `FES_PC386_MPU401_PCM_RING_WORDS;
    localparam [8:0]  PCM_WATERMARK  = 9'(`FES_PC386_MPU401_PCM_START_WATERMARK_WORDS);

    assign mem_byteenable = 8'hff;

    // 256 x 64-bit M10K PCM buffer (exactly 2 M10K blocks on Cyclone V)
    reg  [7:0]  buf_wptr, buf_rptr;
    reg  [8:0]  buf_words;
    reg         cur_word_valid;
    reg         prefetch_d1;
    reg  [63:0] cur_word;
    reg         frame_half;
    wire [63:0] pcm_rdata;

    wire in_pcm_rx;
    wire do_buf_write = in_pcm_rx && mem_readdatavalid;
    wire do_prefetch  = !cur_word_valid && !prefetch_d1 && (buf_words != 9'd0) && !reset;

    pc386_ram #(.WIDTH(64), .DEPTH(256)) pcm_buf (
        .clk(clk),
        .write(do_buf_write),
        .waddress(buf_wptr),
        .wdata(mem_readdata),
        .wbyteenable(1'b1),
        .read(do_prefetch),
        .raddress(buf_rptr),
        .rdata(pcm_rdata)
    );

    // Host state
    reg        host_active;
    reg        pcm_enable;
    reg [15:0] active_gen;
    reg [31:0] host_tx_consumed;
    reg [31:0] host_rx_produced;
    reg [31:0] host_pcm_produced;

    // Core state
    reg [31:0] tx_produced;
    reg [31:0] rx_consumed;
    reg [31:0] pcm_fetched;
    reg [31:0] pcm_consumed;
    reg [31:0] pcm_underruns;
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

    reg [15:0] poll_timer;

    // FSM states
    localparam [2:0]
        S_IDLE       = 3'd0,
        S_READ_REQ   = 3'd1,
        S_READ_WAIT  = 3'd2,
        S_WRITE_REQ  = 3'd3,
        S_PCM_REQ    = 3'd4,
        S_PCM_WAIT   = 3'd5;

    // Sub-opcodes for single-beat reads/writes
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
    reg [2:0] read_op;
    reg [2:0] write_op;
    reg [4:0] burst_rem;
    reg [7:0] tx_byte_latch;
    reg [55:0] tx_ts_latch;
    reg [1:0] poll_step;

    assign in_pcm_rx = (state == S_PCM_WAIT);
    assign busy_out  = (state != S_IDLE) || mem_read || mem_write;

    // Inactive host drains guest TX immediately so the guest never stalls.
    assign tx_pop = (!host_active && tx_valid) || tx_pop_bridge;

    // Available space / ring wrap computation for PCM bursts (max 16 beats)
    wire [31:0] pcm_avail_32 = host_pcm_produced - pcm_fetched;
    wire [15:0] pcm_to_end   = PCM_RING_WORDS[15:0] - {1'b0, pcm_fetched[14:0]};
    wire [8:0]  buf_free     = 9'd256 - buf_words;
    wire [31:0] pcm_lim_a    = (pcm_avail_32 < {16'd0, pcm_to_end}) ? pcm_avail_32 : {16'd0, pcm_to_end};
    wire [31:0] pcm_lim_b    = (pcm_lim_a < {23'd0, buf_free}) ? pcm_lim_a : {23'd0, buf_free};
    wire [7:0]  next_burst   = (pcm_lim_b >= 32'd16) ? 8'd16 : pcm_lim_b[7:0];

    wire tx_ring_full = (tx_produced - host_tx_consumed) >= TX_SLOTS;
    wire pcm_can_fetch = host_active && pcm_enable && (buf_words <= 9'd192) &&
                         (host_pcm_produced != pcm_fetched) && (next_burst != 8'd0);
    wire rx_can_fetch  = host_active && (rx_consumed != host_rx_produced) && !rx_full;

    always @(posedge clk) begin
        rx_push       <= 1'b0;
        tx_pop_bridge <= 1'b0;

        if (reset) begin
            state            <= S_IDLE;
            read_op          <= ROP_CTL;
            write_op         <= WOP_TXP;
            mem_address      <= 29'd0;
            mem_burstcount   <= 8'd1;
            mem_read         <= 1'b0;
            mem_write        <= 1'b0;
            mem_writedata    <= 64'd0;
            burst_rem        <= 5'd0;
            tx_byte_latch    <= 8'd0;
            tx_ts_latch      <= 56'd0;
            poll_timer       <= 16'd0;
            poll_due         <= 1'b0;
            poll_step        <= 2'd0;

            host_active      <= 1'b0;
            pcm_enable       <= 1'b0;
            active_gen       <= 16'd0;
            host_tx_consumed <= 32'd0;
            host_rx_produced <= 32'd0;
            host_pcm_produced<= 32'd0;

            tx_produced      <= 32'd0;
            rx_consumed      <= 32'd0;
            pcm_fetched      <= 32'd0;
            pcm_consumed     <= 32'd0;
            pcm_underruns    <= 32'd0;
            pcm_pub_accum    <= 4'd0;
            tx_overflow      <= 1'b0;
            primed           <= 1'b0;
            last_uart_mode   <= 1'b0;

            txp_dirty        <= 1'b0;
            rxc_dirty        <= 1'b0;
            pcmc_dirty       <= 1'b0;
            stat_dirty       <= 1'b0;

            buf_wptr         <= 8'd0;
            buf_rptr         <= 8'd0;
            buf_words        <= 9'd0;
            cur_word_valid   <= 1'b0;
            prefetch_d1      <= 1'b0;
            cur_word         <= 64'd0;
            frame_half       <= 1'b0;
            rx_data          <= 8'd0;
            midi_left        <= 16'sd0;
            midi_right       <= 16'sd0;
        end else begin
            // Track uart_mode transitions for CoreTxProduced publication
            if (host_active && (uart_mode != last_uart_mode)) begin
                last_uart_mode <= uart_mode;
                txp_dirty      <= 1'b1;
            end

            // Periodic poll timer
            if (!hold) begin
                if (poll_timer + 16'd1 >= POLL_DIV[15:0]) begin
                    poll_timer <= 16'd0;
                    poll_due   <= 1'b1;
                end else begin
                    poll_timer <= poll_timer + 16'd1;
                end
            end

            // PCM buffer prefetch pipeline
            prefetch_d1 <= do_prefetch;
            if (prefetch_d1) begin
                cur_word       <= pcm_rdata;
                cur_word_valid <= 1'b1;
            end

            // Update buf_words on simultaneous write/prefetch (unless flushed below)
            if (do_buf_write && !do_prefetch) buf_words <= buf_words + 9'd1;
            else if (!do_buf_write && do_prefetch) buf_words <= buf_words - 9'd1;
            if (do_buf_write) buf_wptr <= buf_wptr + 8'd1;
            if (do_prefetch)  buf_rptr <= buf_rptr + 8'd1;

            // Unmute once watermark reached
            if (host_active && pcm_enable && !primed && buf_words >= PCM_WATERMARK) begin
                primed     <= 1'b1;
                stat_dirty <= 1'b1;
            end

            // 48 kHz audio frame consumption
            if (!host_active || !pcm_enable) begin
                midi_left      <= 16'sd0;
                midi_right     <= 16'sd0;
                if (primed || buf_words != 9'd0 || cur_word_valid) begin
                    primed         <= 1'b0;
                    buf_wptr       <= 8'd0;
                    buf_rptr       <= 8'd0;
                    buf_words      <= 9'd0;
                    cur_word_valid <= 1'b0;
                    prefetch_d1    <= 1'b0;
                    frame_half     <= 1'b0;
                    pcm_fetched    <= pcm_consumed;
                    if (host_active) stat_dirty <= 1'b1;
                end
            end else if (audio_request) begin
                if (!primed) begin
                    midi_left  <= 16'sd0;
                    midi_right <= 16'sd0;
                end else if (!cur_word_valid) begin
                    midi_left     <= 16'sd0;
                    midi_right    <= 16'sd0;
                    pcm_underruns <= pcm_underruns + 32'd1;
                    primed        <= 1'b0;
                    stat_dirty    <= 1'b1;
                end else begin
                    if (!frame_half) begin
                        midi_left  <= $signed(cur_word[15:0]);
                        midi_right <= $signed(cur_word[31:16]);
                        frame_half <= 1'b1;
                    end else begin
                        midi_left      <= $signed(cur_word[47:32]);
                        midi_right     <= $signed(cur_word[63:48]);
                        frame_half     <= 1'b0;
                        cur_word_valid <= 1'b0;
                        pcm_consumed   <= pcm_consumed + 32'd1;
                        if (pcm_pub_accum == 4'd15) begin
                            pcm_pub_accum <= 4'd0;
                            pcmc_dirty    <= 1'b1;
                        end else begin
                            pcm_pub_accum <= pcm_pub_accum + 4'd1;
                        end
                    end
                end
            end

            // DDR port 2 FSM
            case (state)
                S_IDLE: begin
                    mem_read  <= 1'b0;
                    mem_write <= 1'b0;
                    if (!hold) begin
                        if (txp_dirty && host_active) begin
                            txp_dirty      <= 1'b0;
                            mem_address    <= CORE_TXP_WORD;
                            mem_burstcount <= 8'd1;
                            mem_writedata  <= {15'd0, uart_mode, active_gen, tx_produced};
                            mem_write      <= 1'b1;
                            write_op       <= WOP_TXP;
                            state          <= S_WRITE_REQ;
                        end else if (rxc_dirty && host_active) begin
                            rxc_dirty      <= 1'b0;
                            mem_address    <= CORE_RXC_WORD;
                            mem_burstcount <= 8'd1;
                            mem_writedata  <= {16'd0, active_gen, rx_consumed};
                            mem_write      <= 1'b1;
                            write_op       <= WOP_RXC;
                            state          <= S_WRITE_REQ;
                        end else if (pcmc_dirty && host_active) begin
                            pcmc_dirty     <= 1'b0;
                            mem_address    <= CORE_PCMC_WORD;
                            mem_burstcount <= 8'd1;
                            mem_writedata  <= {16'd0, active_gen, pcm_consumed};
                            mem_write      <= 1'b1;
                            write_op       <= WOP_PCMC;
                            state          <= S_WRITE_REQ;
                        end else if (stat_dirty && host_active) begin
                            stat_dirty     <= 1'b0;
                            mem_address    <= CORE_STAT_WORD;
                            mem_burstcount <= 8'd1;
                            mem_writedata  <= {14'd0, primed, tx_overflow, active_gen, pcm_underruns};
                            mem_write      <= 1'b1;
                            write_op       <= WOP_STAT;
                            state          <= S_WRITE_REQ;
                        end else if (host_active && tx_valid && !tx_pop_bridge) begin
                            if (tx_ring_full) begin
                                // Drop byte so guest never wedges on a full ring.
                                tx_pop_bridge <= 1'b1;
                                if (!tx_overflow) begin
                                    tx_overflow <= 1'b1;
                                    stat_dirty  <= 1'b1;
                                end
                            end else begin
                                tx_byte_latch  <= tx_data;
                                tx_ts_latch    <= system_clocks;
                                mem_address    <= TX_RING_BASE + {18'd0, tx_produced[10:0]};
                                mem_burstcount <= 8'd1;
                                mem_writedata  <= {system_clocks, tx_data};
                                mem_write      <= 1'b1;
                                write_op       <= WOP_TXD;
                                state          <= S_WRITE_REQ;
                            end
                        end else if (pcm_can_fetch) begin
                            mem_address    <= PCM_RING_BASE + {14'd0, pcm_fetched[14:0]};
                            mem_burstcount <= next_burst;
                            mem_read       <= 1'b1;
                            burst_rem      <= next_burst[4:0];
                            state          <= S_PCM_REQ;
                        end else if (rx_can_fetch) begin
                            mem_address    <= RX_RING_BASE + {19'd0, rx_consumed[9:0]};
                            mem_burstcount <= 8'd1;
                            mem_read       <= 1'b1;
                            read_op        <= ROP_RXD;
                            state          <= S_READ_REQ;
                        end else if (poll_due) begin
                            poll_due       <= 1'b0;
                            mem_burstcount <= 8'd1;
                            mem_read       <= 1'b1;
                            state          <= S_READ_REQ;
                            if (!host_active) begin
                                mem_address <= HOST_CTL_WORD;
                                read_op     <= ROP_CTL;
                                poll_step   <= 2'd0;
                            end else begin
                                case (poll_step)
                                    2'd0: begin mem_address <= HOST_CTL_WORD;  read_op <= ROP_CTL;  poll_step <= 2'd1; end
                                    2'd1: begin mem_address <= HOST_TXC_WORD;  read_op <= ROP_TXC;  poll_step <= 2'd2; end
                                    2'd2: begin mem_address <= HOST_RXP_WORD;  read_op <= ROP_RXP;  poll_step <= 2'd3; end
                                    default: begin mem_address <= HOST_PCMP_WORD; read_op <= ROP_PCMP; poll_step <= 2'd0; end
                                endcase
                            end
                        end
                    end
                end

                S_WRITE_REQ: begin
                    if (!mem_waitrequest) begin
                        mem_write <= 1'b0;
                        if (write_op == WOP_TXD) begin
                            tx_pop_bridge <= 1'b1;
                            tx_produced   <= tx_produced + 32'd1;
                            txp_dirty     <= 1'b1;
                        end
                        state <= S_IDLE;
                    end
                end

                S_READ_REQ: begin
                    if (!mem_waitrequest) begin
                        mem_read <= 1'b0;
                        state    <= S_READ_WAIT;
                    end
                end

                S_READ_WAIT: begin
                    if (mem_readdatavalid) begin
                        case (read_op)
                            ROP_CTL: begin
                                if (mem_readdata[31:0] == `FES_PC386_MPU401_MAGIC &&
                                    mem_readdata[47:32] != 16'd0 &&
                                    mem_readdata[49]) begin
                                    if (!host_active || mem_readdata[47:32] != active_gen) begin
                                        // New host generation: reset all ring cursors & buffer.
                                        host_active       <= 1'b1;
                                        active_gen        <= mem_readdata[47:32];
                                        pcm_enable        <= mem_readdata[48];
                                        host_tx_consumed  <= 32'd0;
                                        host_rx_produced  <= 32'd0;
                                        host_pcm_produced <= 32'd0;
                                        tx_produced       <= 32'd0;
                                        rx_consumed       <= 32'd0;
                                        pcm_fetched       <= 32'd0;
                                        pcm_consumed      <= 32'd0;
                                        pcm_underruns     <= 32'd0;
                                        pcm_pub_accum     <= 4'd0;
                                        tx_overflow       <= 1'b0;
                                        primed            <= 1'b0;
                                        last_uart_mode    <= uart_mode;
                                        buf_wptr          <= 8'd0;
                                        buf_rptr          <= 8'd0;
                                        buf_words         <= 9'd0;
                                        cur_word_valid    <= 1'b0;
                                        prefetch_d1       <= 1'b0;
                                        frame_half        <= 1'b0;
                                        txp_dirty         <= 1'b1;
                                        rxc_dirty         <= 1'b1;
                                        pcmc_dirty        <= 1'b1;
                                        stat_dirty        <= 1'b1;
                                    end else begin
                                        pcm_enable <= mem_readdata[48];
                                    end
                                end else begin
                                    host_active <= 1'b0;
                                    pcm_enable  <= 1'b0;
                                end
                            end
                            ROP_TXC: begin
                                if (mem_readdata[47:32] == active_gen)
                                    host_tx_consumed <= mem_readdata[31:0];
                            end
                            ROP_RXP: begin
                                if (mem_readdata[47:32] == active_gen)
                                    host_rx_produced <= mem_readdata[31:0];
                            end
                            ROP_PCMP: begin
                                if (mem_readdata[47:32] == active_gen)
                                    host_pcm_produced <= mem_readdata[31:0];
                            end
                            ROP_RXD: begin
                                rx_data     <= mem_readdata[7:0];
                                rx_push     <= 1'b1;
                                rx_consumed <= rx_consumed + 32'd1;
                                rxc_dirty   <= 1'b1;
                            end
                            default: ;
                        endcase
                        state <= S_IDLE;
                    end
                end

                S_PCM_REQ: begin
                    if (!mem_waitrequest) begin
                        mem_read <= 1'b0;
                        state    <= S_PCM_WAIT;
                    end
                end

                S_PCM_WAIT: begin
                    if (mem_readdatavalid) begin
                        pcm_fetched <= pcm_fetched + 32'd1;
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

    wire unused = ^{tx_byte_latch, tx_ts_latch, pcm_lim_b[31:8]};
endmodule
