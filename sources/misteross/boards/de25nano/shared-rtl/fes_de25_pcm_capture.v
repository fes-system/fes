// SPDX-License-Identifier: GPL-2.0-or-later
// Passive 128-bit HPS DDR PCM2 stereo audio capture writer for DE25 standalone
// cores. Samples never wait for DDR: two 128-frame stereo ping-pong banks
// buffer 48 kHz {L, R} pairs, and if both banks are occupied when a block
// starts, the entire block is discarded while its sequence advances so the host
// can distinguish gaps from silence.
//
// Inline Avalon-MM arbitration never interrupts an active slave write burst
// (including mid-burst bubbles on s_write) and releases ownership after every
// single 128-bit PCM write beat.
//
// Per-slot layout in bytes, little-endian (stride 1024, 64 slots at BASE_WORD):
//   0   u32 sequence (0 while writing)
//   4   u32 magic 0x324d4350 ("PCM2")
//   8   u64 first-sample clock tick
//   16  u32 cumulative dropped source blocks
//   20  u32 sample rate (48000)
//   24  u32 IEEE CRC-32 of bytes 64..575
//   28  u32 channel count (2)
//   64..575  128 interleaved signed-16 LE stereo pairs {L[15:0], R[15:0]}
// Head word at BASE_WORD + 4096 (+0x10000): {64'd0, magic, newest_sequence}.
/* verilator lint_off DECLFILENAME */
module fes_de25_pcm_capture #(
    parameter [27:0] BASE_WORD = 28'h00100500,
    parameter [15:0] SAMPLE_ACC_INC = 16'd3,
    parameter [15:0] SAMPLE_ACC_MOD = 16'd6250
) (
    input  wire               clk,
    input  wire               reset,
    input  wire [63:0]        clocks,
    input  wire signed [15:0] left_sample,
    input  wire signed [15:0] right_sample,
    // Write-only 128-bit Avalon-MM pass-through from raw frame capture.
    input  wire [27:0]        s_address,
    input  wire [7:0]         s_burstcount,
    input  wire               s_write,
    input  wire [127:0]       s_writedata,
    input  wire [15:0]        s_byteenable,
    output wire               s_waitrequest,
    // Write-only 128-bit Avalon-MM master to fes_de25_hps_window_capture.
    output wire [27:0]        m_address,
    output wire [7:0]         m_burstcount,
    output wire               m_write,
    output wire [127:0]       m_writedata,
    output wire [15:0]        m_byteenable,
    input  wire               m_waitrequest
);
    fes_de25_pcm_capture_rates #(
        .BASE_WORD(BASE_WORD), .SAMPLE_ACC_INC(SAMPLE_ACC_INC), .SAMPLE_ACC_MOD(SAMPLE_ACC_MOD),
        .ALT_ACC_INC(SAMPLE_ACC_INC), .ALT_ACC_MOD(SAMPLE_ACC_MOD)
    ) capture (
        .alt_rate(1'b0),
        .clk(clk),
        .reset(reset),
        .clocks(clocks),
        .left_sample(left_sample),
        .right_sample(right_sample),
        .s_address(s_address),
        .s_burstcount(s_burstcount),
        .s_write(s_write),
        .s_writedata(s_writedata),
        .s_byteenable(s_byteenable),
        .s_waitrequest(s_waitrequest),
        .m_address(m_address),
        .m_burstcount(m_burstcount),
        .m_write(m_write),
        .m_writedata(m_writedata),
        .m_byteenable(m_byteenable),
        .m_waitrequest(m_waitrequest)
    );
endmodule

// The same for a machine whose clock has two rates: alt_rate, which may change
// only while reset is high, selects the second pair.
module fes_de25_pcm_capture_rates #(
    parameter [27:0] BASE_WORD = 28'h00100500,
    parameter [15:0] SAMPLE_ACC_INC = 16'd3,
    parameter [15:0] SAMPLE_ACC_MOD = 16'd6250,
    parameter [15:0] ALT_ACC_INC = SAMPLE_ACC_INC,
    parameter [15:0] ALT_ACC_MOD = SAMPLE_ACC_MOD
) (
    input  wire               alt_rate,
    input  wire               clk,
    input  wire               reset,
    input  wire [63:0]        clocks,
    input  wire signed [15:0] left_sample,
    input  wire signed [15:0] right_sample,
    // Write-only 128-bit Avalon-MM pass-through from raw frame capture.
    input  wire [27:0]        s_address,
    input  wire [7:0]         s_burstcount,
    input  wire               s_write,
    input  wire [127:0]       s_writedata,
    input  wire [15:0]        s_byteenable,
    output wire               s_waitrequest,
    // Write-only 128-bit Avalon-MM master to fes_de25_hps_window_capture.
    output wire [27:0]        m_address,
    output wire [7:0]         m_burstcount,
    output wire               m_write,
    output wire [127:0]       m_writedata,
    output wire [15:0]        m_byteenable,
    input  wire               m_waitrequest
);
    localparam [31:0] MAGIC = 32'h324d4350; // "PCM2" in memory
    localparam [27:0] HEAD_WORD = BASE_WORD + 28'd4096;
    localparam [15:0] SAMPLE_ACC_LIMIT = SAMPLE_ACC_MOD - SAMPLE_ACC_INC;
    localparam [15:0] ALT_ACC_LIMIT = ALT_ACC_MOD - ALT_ACC_INC;

    // Exact fractional 48 kHz sample tick generator.
    wire [15:0] acc_limit = alt_rate ? ALT_ACC_LIMIT : SAMPLE_ACC_LIMIT;
    reg  [15:0] sample_acc = 16'd0;
    wire        sample_tick = (sample_acc >= acc_limit);
    always @(posedge clk) begin
        if (reset) sample_acc <= 16'd0;
        else if (sample_tick) sample_acc <= sample_acc - acc_limit;
        else sample_acc <= sample_acc + (alt_rate ? ALT_ACC_INC : SAMPLE_ACC_INC);
    end

    // Two ping-pong banks of 32 x 128-bit words = 128 stereo frames each.
    reg  [1:0]  published = 2'b00;
    reg  [1:0]  released = 2'b00;
    reg         fill_bank = 1'b0;
    reg         drain_bank = 1'b0;
    reg         discard = 1'b0;
    reg  [6:0]  position = 7'd0;
    reg  [31:0] source_seq = 32'd1;
    reg  [31:0] source_drops = 32'd0;
    wire        bank_free = (published[fill_bank] == released[fill_bank]);

    // Reset-free datapath registers (avoids clock-enable/sclr conflicts).
    reg  [31:0] bank_seq0, bank_seq1;
    reg  [31:0] bank_drops0, bank_drops1;
    reg  [63:0] first_tick0, first_tick1;
    reg  [95:0] pack;
    (* ramstyle = "M20K, no_rw_check" *) reg [127:0] data [0:63];

    wire [31:0] frame_word = {right_sample, left_sample};

    always @(posedge clk) begin
        if (sample_tick) begin
            pack <= {frame_word, pack[95:32]};
            if (!reset && !discard && position[1:0] == 2'd3)
                data[{fill_bank, position[6:2]}] <= {frame_word, pack};
            if (!reset && position == 7'd0 && bank_free) begin
                if (fill_bank) begin
                    bank_seq1 <= source_seq;
                    bank_drops1 <= source_drops;
                    first_tick1 <= clocks;
                end else begin
                    bank_seq0 <= source_seq;
                    bank_drops0 <= source_drops;
                    first_tick0 <= clocks;
                end
            end
        end
    end

    always @(posedge clk) begin
        if (reset) begin
            fill_bank <= 1'b0;
            published <= 2'b00;
            discard <= 1'b0;
            position <= 7'd0;
            source_seq <= 32'd1;
            source_drops <= 32'd0;
        end else if (sample_tick) begin
            position <= position + 7'd1;
            if (position == 7'd0) begin
                discard <= !bank_free;
                if (!bank_free) source_drops <= source_drops + 32'd1;
            end
            if (position == 7'h7f) begin
                source_seq <= (source_seq == 32'hffffffff) ? 32'd1 : (source_seq + 32'd1);
                if (!discard) begin
                    published[fill_bank] <= !published[fill_bank];
                    fill_bank <= !fill_bank;
                end
            end
        end
    end

    // Drain FSM.
    localparam [2:0] IDLE = 3'd0, INVALIDATE = 3'd1, FETCH = 3'd2, PCM = 3'd3,
                     CRC_BITS = 3'd4, CHECKSUM = 3'd5, COMMIT = 3'd6, HEAD = 3'd7;
    reg  [2:0]   state = IDLE;
    reg          own = 1'b0;
    reg  [4:0]   word_index = 5'd0;
    reg  [6:0]   bit_index;
    reg  [127:0] pcm_word, crc_shift;
    reg  [31:0]  crc;

    wire [31:0]  sequence_number = drain_bank ? bank_seq1 : bank_seq0;
    wire [63:0]  drain_first_tick = drain_bank ? first_tick1 : first_tick0;
    wire [31:0]  drain_drops = drain_bank ? bank_drops1 : bank_drops0;
    wire [5:0]   slot = sequence_number[5:0] - 6'd1;
    wire [27:0]  slot_word = BASE_WORD + {16'd0, slot, 6'd0};

    reg  [27:0]  address;
    reg  [127:0] word;
    always @* begin
        address = slot_word;
        word = {drain_first_tick, MAGIC, 32'd0};
        case (state)
            PCM: begin
                address = slot_word + 28'd4 + {23'd0, word_index};
                word = pcm_word;
            end
            CHECKSUM: begin
                address = slot_word + 28'd1;
                word = {32'd2, ~crc, 32'd48000, drain_drops};
            end
            COMMIT: begin
                word = {drain_first_tick, MAGIC, sequence_number};
            end
            HEAD: begin
                address = HEAD_WORD;
                word = {64'd0, MAGIC, sequence_number};
            end
            default: ;
        endcase
    end

    // Burst-safe inline arbitration: never interrupt an active slave burst
    // (even across mid-burst bubbles), and release after each single PCM beat.
    reg  [7:0] s_burst_rem = 8'd0;
    wire       s_in_burst = (s_burst_rem != 8'd0);
    wire [7:0] s_eff_burst = (s_burstcount == 8'd0) ? 8'd1 : s_burstcount;
    wire       s_accepted = !own && s_write && !m_waitrequest;
    wire       s_burst_done_now = s_accepted && (s_in_burst ? (s_burst_rem == 8'd1) : (s_eff_burst == 8'd1));
    wire       needs_beat = (state == INVALIDATE) || (state == PCM) ||
                            (state == CHECKSUM) || (state == COMMIT) || (state == HEAD);

    always @(posedge clk) begin
        if (reset) begin
            s_burst_rem <= 8'd0;
            own <= 1'b0;
        end else begin
            if (s_accepted)
                s_burst_rem <= s_in_burst ? (s_burst_rem - 8'd1) : (s_eff_burst - 8'd1);
            if (own) begin
                if (!m_waitrequest) own <= 1'b0;
            end else if (needs_beat && ((!s_in_burst && !s_write) || s_burst_done_now)) begin
                own <= 1'b1;
            end
        end
    end

    // Reset-free CRC / fetch datapath.
    always @(posedge clk) begin
        if (state == IDLE && published[drain_bank] != released[drain_bank]) begin
            crc <= 32'hffffffff;
        end else if (state == FETCH) begin
            pcm_word <= data[{drain_bank, word_index}];
        end else if (state == PCM && own && !m_waitrequest) begin
            crc_shift <= pcm_word;
            bit_index <= 7'd0;
        end else if (state == CRC_BITS) begin
            crc <= (crc >> 1) ^ ((crc[0] ^ crc_shift[0]) ? 32'hedb88320 : 32'd0);
            crc_shift <= crc_shift >> 1;
            bit_index <= bit_index + 7'd1;
        end
    end

    always @(posedge clk) begin
        if (reset) begin
            released <= 2'b00;
            drain_bank <= 1'b0;
            state <= IDLE;
            word_index <= 5'd0;
        end else if (state == IDLE && published[drain_bank] != released[drain_bank]) begin
            state <= INVALIDATE;
            word_index <= 5'd0;
        end else if (state == FETCH) begin
            state <= PCM;
        end else if (state == CRC_BITS) begin
            if (bit_index == 7'd127) begin
                state <= (word_index == 5'd31) ? CHECKSUM : FETCH;
                word_index <= word_index + 5'd1;
            end
        end else if (own && !m_waitrequest) begin
            case (state)
                INVALIDATE: state <= FETCH;
                PCM:        state <= CRC_BITS;
                CHECKSUM:   state <= COMMIT;
                COMMIT:     state <= HEAD;
                HEAD: begin
                    released[drain_bank] <= published[drain_bank];
                    drain_bank <= !drain_bank;
                    state <= IDLE;
                end
                default: ;
            endcase
        end
    end

    assign m_address = own ? address : s_address;
    assign m_burstcount = own ? 8'd1 : s_burstcount;
    assign m_write = own || s_write;
    assign m_writedata = own ? word : s_writedata;
    assign m_byteenable = own ? 16'hffff : s_byteenable;
    assign s_waitrequest = own || m_waitrequest;
endmodule
/* verilator lint_on DECLFILENAME */
