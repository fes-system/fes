// SPDX-License-Identifier: MIT
`include "fes_application.vh"

// Passive DE10 capture of the pc386 mixer. Samples never wait for DDR.
// Each of two local banks can hold a full 256-sample block. If both are
// occupied when a block starts, discard that whole block and advance its
// sequence. The FPGA and host can therefore distinguish gaps from silence.
module pc386_native_pcm (
    input wire clk, reset,
    input wire [63:0] system_clocks,
    input wire sample_valid,
    input wire signed [15:0] sample,
    // Disk requests. Single-beat writes and arbitrary read bursts pass
    // through. Read responses always belong to the disk.
    input wire [28:0] s_address,
    input wire [7:0] s_burstcount, s_byteenable,
    input wire s_read, s_write,
    input wire [63:0] s_writedata,
    output wire s_waitrequest, s_readdatavalid,
    // Through the status writer to the machine's lowest-priority port.
    output wire [28:0] m_address,
    output wire [7:0] m_burstcount, m_byteenable,
    output wire m_read, m_write,
    output wire [63:0] m_writedata,
    input wire m_waitrequest, m_readdatavalid
);
    localparam [31:0] MAGIC = 32'h314d4350; // "PCM1" in memory
    localparam [31:0] BASE = `FES_APPLICATION_HPS_DDR_WINDOW_BASE + 32'h01005000;
    localparam [28:0] BASE_WORD = BASE[31:3];
    localparam [28:0] HEAD_WORD = BASE_WORD + 29'd8192;

    reg [1:0] published, released;
    reg fill_bank, drain_bank, discard;
    reg [7:0] position;
    reg [31:0] source_seq, source_drops;
    reg [63:0] first_tick0, first_tick1;
    reg [31:0] bank_seq0, bank_seq1, bank_drops0, bank_drops1;
    wire bank_free = published[fill_bank] == released[fill_bank];

    reg [47:0] pack;
    reg [63:0] data [0:127];
    // The memory is never reset. A publish follows all 64 writes to a bank.
    always @(posedge clk)
        if (!reset && sample_valid && !discard && position[1:0] == 2'd3)
            data[{fill_bank, position[7:2]}] <= {sample, pack};

    always @(posedge clk) begin
        if (reset) begin
            fill_bank <= 0;
            published <= 0;
            discard <= 0;
            position <= 0;
            source_seq <= 1;
            source_drops <= 0;
        end else if (sample_valid) begin
            pack <= {sample, pack[47:16]};
            position <= position + 8'd1;
            if (position == 0) begin
                discard <= !bank_free;
                if (bank_free) begin
                    if (fill_bank) begin
                        bank_seq1 <= source_seq;
                        bank_drops1 <= source_drops;
                        first_tick1 <= system_clocks;
                    end else begin
                        bank_seq0 <= source_seq;
                        bank_drops0 <= source_drops;
                        first_tick0 <= system_clocks;
                    end
                end else source_drops <= source_drops + 32'd1;
            end
            if (position == 8'hff) begin
                source_seq <= source_seq == 32'hffffffff ? 32'd1 : source_seq + 32'd1;
                if (!discard) begin
                    published[fill_bank] <= !published[fill_bank];
                    fill_bank <= !fill_bank;
                end
            end
        end
    end

    // Per-slot layout in bytes, little endian:
    //   0 u32 sequence (0 while writing), 4 "PCM1", 8 u64 first-sample tick,
    //   16 u32 dropped source blocks, 20 u32 Hz, 24 u32 IEEE PCM CRC-32,
    //   64..575 256 signed little-endian 16-bit samples, stride 1024.
    // The head after all 64 slots contains {MAGIC, newest committed sequence}.
    // The CRC lets the host reject incomplete visibility of different DDR
    // words as well as a slot that wrapped during its copy.
    localparam [3:0] IDLE = 0, INVALIDATE = 1, STAMP = 2, INFO = 3,
                     FETCH = 4, PCM = 5, CRC_BITS = 6, CHECKSUM = 7,
                     COMMIT = 8, HEAD = 9;
    reg [3:0] state;
    reg own;
    reg [5:0] word_index, bit_index;
    reg [63:0] pcm_word, crc_shift;
    reg [31:0] crc;
    wire [31:0] sequence_number = drain_bank ? bank_seq1 : bank_seq0;
    wire [63:0] drain_first_tick = drain_bank ? first_tick1 : first_tick0;
    wire [31:0] drain_drops = drain_bank ? bank_drops1 : bank_drops0;
    wire [5:0] slot = sequence_number[5:0] - 6'd1;
    wire [28:0] slot_word = BASE_WORD + {16'd0, slot, 7'd0};
    reg [28:0] address;
    reg [63:0] word;
    always @* begin
        address = slot_word;
        word = {MAGIC, 32'd0};
        case (state)
            STAMP: begin address = slot_word + 29'd1; word = drain_first_tick; end
            INFO: begin address = slot_word + 29'd2; word = {32'd48000, drain_drops}; end
            CHECKSUM: begin address = slot_word + 29'd3; word = {32'd0, ~crc}; end
            PCM: begin address = slot_word + 29'd8 + {23'd0, word_index}; word = pcm_word; end
            COMMIT: word = {MAGIC, sequence_number};
            HEAD: begin address = HEAD_WORD; word = {MAGIC, sequence_number}; end
            default: ;
        endcase
    end

    // Take only an idle clock or the clock after a disk command was accepted.
    // Release the bus after each accepted beat even if a block is pending.
    wire needs_beat = state == INVALIDATE || state == STAMP || state == INFO ||
                      state == PCM || state == CHECKSUM || state == COMMIT || state == HEAD;
    always @(posedge clk)
        if (reset) own <= 0;
        else if (own) begin
            if (!m_waitrequest) own <= 0;
        end else if (needs_beat && ((!s_read && !s_write) || !m_waitrequest)) own <= 1;

    always @(posedge clk)
        if (state == FETCH) pcm_word <= data[{drain_bank, word_index}];

    always @(posedge clk) begin
        if (reset) begin
            released <= 0;
            drain_bank <= 0;
            state <= IDLE;
        end else if (state == IDLE && published[drain_bank] != released[drain_bank]) begin
            state <= INVALIDATE;
            crc <= 32'hffffffff;
            word_index <= 0;
        end else if (state == FETCH) state <= PCM;
        else if (state == CRC_BITS) begin
            // Serial CRC fits easily between blocks (4096 clocks per block,
            // versus 327680 source clocks) and avoids a wide combinational CRC.
            crc <= (crc >> 1) ^ ((crc[0] ^ crc_shift[0]) ? 32'hedb88320 : 32'd0);
            crc_shift <= crc_shift >> 1;
            bit_index <= bit_index + 6'd1;
            if (bit_index == 6'd63) begin
                state <= word_index == 6'd63 ? CHECKSUM : FETCH;
                word_index <= word_index + 6'd1;
            end
        end else if (own && !m_waitrequest) begin
            case (state)
                INVALIDATE: state <= STAMP;
                STAMP: state <= INFO;
                INFO: state <= FETCH;
                PCM: begin
                    crc_shift <= pcm_word;
                    bit_index <= 0;
                    state <= CRC_BITS;
                end
                CHECKSUM: state <= COMMIT;
                COMMIT: state <= HEAD;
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
    assign m_byteenable = own ? 8'hff : s_byteenable;
    assign m_read = !own && s_read;
    assign m_write = own || s_write;
    assign m_writedata = own ? word : s_writedata;
    assign s_waitrequest = own || m_waitrequest;
    assign s_readdatavalid = m_readdatavalid;
endmodule
