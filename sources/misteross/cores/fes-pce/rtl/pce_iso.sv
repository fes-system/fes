// SPDX-License-Identifier: GPL-2.0-or-later
// Bridge a single Mode 1 data track to four 512-byte SD slot requests per LBA.
// The host sends 256 little-endian halfwords per block under sd_ack.
module pce_iso (
    input  logic clk, hard_reset, reset,
    input  logic [20:0] sectors,
    output logic toc_we,
    output logic [6:0] toc_track,
    output logic [20:0] toc_lba,
    input  logic request, audio_sector,
    input  logic [20:0] lba,
    output logic [7:0] sector_data,
    output logic sector_valid,
    input  logic sector_ready,
    output logic [31:0] sd_lba,
    output logic sd_rd,
    input  logic sd_ack, sd_wr,
    input  logic [7:0] sd_addr,
    input  logic [15:0] sd_data
);
    typedef enum logic [2:0] {LEADOUT, TRACK, IDLE, ISSUE, RECEIVE, STREAM} state_t;
    state_t state;
    logic [15:0] buffer [0:255];
    logic [15:0] word_q;
    logic [8:0] byte_no, words;
    logic [1:0] block_no;
    logic [20:0] current;
    wire take = sector_ready && sector_valid;
    wire [8:0] next_byte = take ? byte_no + 1'd1 : byte_no;
    wire cancel = !request || lba != current || audio_sector;

    assign toc_we = !reset && sectors != 0 && (state == LEADOUT || state == TRACK);
    assign toc_track = state == TRACK ? 7'd1 : 7'd0;
    assign toc_lba = state == TRACK ? 21'd0 : sectors;
    assign sd_lba = {9'd0,current,block_no};
    assign sector_valid = state == STREAM && !cancel;
    assign sector_data = byte_no[0] ? word_q[15:8] : word_q[7:0];

    // The host may have sampled sd_rd long before asserting sd_ack. Keep
    // this transaction live across soft reset and cancellation. The next
    // command waits for the old ACK to rise and fall before changing LBA.
    always_ff @(posedge clk) begin
        if (sd_ack && sd_wr) buffer[sd_addr] <= sd_data;
        word_q <= buffer[next_byte[8:1]];
        if (sd_ack) sd_rd <= 0;
        if (hard_reset) begin
            sd_rd <= 0;
            state <= LEADOUT;
            block_no <= 0;
            current <= 0;
        end else if (reset) state <= LEADOUT;
        else case (state)
            LEADOUT: state <= TRACK;
            TRACK: state <= IDLE;
            IDLE: if (request && !sd_rd && !sd_ack && !audio_sector && lba < sectors) begin
                current <= lba;
                block_no <= 0;
                byte_no <= 0;
                state <= ISSUE;
            end
            ISSUE: if (cancel) state <= IDLE;
                   else if (!sd_ack) begin
                       sd_rd <= 1;
                       words <= 0;
                       state <= RECEIVE;
                   end
            RECEIVE: if (cancel) state <= IDLE;
                     else if (sd_ack) begin
                         // Ignore a short, duplicated or out-of-order block.
                         // Reissue it after ACK falls, without exposing old RAM.
                         if (sd_wr)
                             words <= !words[8] && sd_addr == words[7:0] ?
                                      words + 1'd1 : 9'h1ff;
                     end else if (!sd_rd)
                         state <= words == 256 ? STREAM : ISSUE;
            STREAM: if (cancel) state <= IDLE;
                    else if (take) begin
                        byte_no <= next_byte;
                        if (&byte_no) begin
                            block_no <= block_no + 1'b1;
                            state <= &block_no ? IDLE : ISSUE;
                        end
                    end
            default: state <= LEADOUT;
        endcase
    end
endmodule
