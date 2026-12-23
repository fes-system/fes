// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.6 file data burst: the words of a file transfer
// (FIO_FILE_TX_DAT, 0x54) cross from the board transport clock to the
// core's I/O clock in banks, and the core side strobes each one into hps_io
// exactly as the host's GP handshake would: io_din, io_clk high until io_ack
// rises, io_clk low until io_ack falls. hps_io's io_wait (the core's
// ioctl_wait) holds the strobe as it holds the host's, so a core sees the
// same bus either way; only the side that drives the handshake moves.
//
// Two banks of BANK_WORDS words take turns. The host writes word pairs into
// the bank it fills (FILE_DATA) while the other drains, then commits the bank
// with its word count (FILE_COMMIT). A commit flips that bank's toggle, which
// alone crosses a two-stage synchronizer; the count is held until the core
// side flips the bank's done toggle back. The bank's words sit in a
// dual-clock RAM written well before the commit crosses. The core side
// drains banks in commit order, and only while the host has the file target,
// or from 1.11 the user target, selected with its own strobe low. Sector data
// (UIO_SECTOR_RD, 0x17) has no wait of its own: the host bursts it only to a core
// that stores a word on every strobe.
module fes_mister_file_burst #(
    parameter BANK_BITS = 10                // 1024 words a bank
) (
    // Transport side.
    input  wire                 transport_clk,
    input  wire                 data_write,     // FILE_DATA: [15:0] then [31:16]
    input  wire                 commit_write,   // FILE_COMMIT: the bank's word count
    input  wire [31:0]          writedata,
    output wire                 ready,          // the bank being filled is free
    output wire                 busy,           // a committed bank has not drained
    output reg                  fault = 1'b0,   // a write this clock was refused
    // Core side.
    input  wire                 core_clk,
    input  wire                 data_selected,  // the host's file or user select, its strobe low
    input  wire                 io_ack,
    output wire                 active,         // drives io_din and io_clk
    output reg                  file_clk = 1'b0,
    output reg  [15:0]          file_din = 16'd0
);
    localparam integer BANK_WORDS = 1 << BANK_BITS;
    localparam integer PAIR_BITS = BANK_BITS - 1;

    // Word pairs, both banks: {bank, pair}.
    (* ramstyle = "M20K, no_rw_check" *) reg [31:0] pairs [0:BANK_WORDS - 1];

    // ------------------------------------------------------ transport side
    reg fill = 1'b0;
    reg [PAIR_BITS:0] fill_pairs = {(PAIR_BITS + 1){1'b0}};
    (* preserve, dont_merge *) reg [BANK_BITS:0] count_a = {(BANK_BITS + 1){1'b0}};
    (* preserve, dont_merge *) reg [BANK_BITS:0] count_b = {(BANK_BITS + 1){1'b0}};
    (* preserve, dont_merge *) reg commit_a = 1'b0;
    (* preserve, dont_merge *) reg commit_b = 1'b0;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] done_a_sync = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] done_b_sync = 2'b00;
    wire pending_a = commit_a != done_a_sync[1];
    wire pending_b = commit_b != done_b_sync[1];
    assign ready = fill ? !pending_b : !pending_a;
    assign busy = pending_a || pending_b;

    wire [BANK_BITS:0] count = writedata[BANK_BITS:0];
    wire data_ok = ready && fill_pairs != BANK_WORDS / 2;
    wire commit_ok = ready && count != 0 && count <= {fill_pairs, 1'b0} && writedata[31:BANK_BITS + 1] == 0;
    always @(posedge transport_clk) begin
        done_a_sync <= {done_a_sync[0], done_a};
        done_b_sync <= {done_b_sync[0], done_b};
        fault <= (data_write && !data_ok) || (commit_write && !commit_ok);
        if (data_write && data_ok) begin
            pairs[{fill, fill_pairs[PAIR_BITS - 1:0]}] <= writedata;
            fill_pairs <= fill_pairs + 1'b1;
        end
        if (commit_write && commit_ok) begin
            if (fill) begin count_b <= count; commit_b <= ~commit_b; end
            else begin count_a <= count; commit_a <= ~commit_a; end
            fill <= ~fill;
            fill_pairs <= {(PAIR_BITS + 1){1'b0}};
        end
    end

    // ---------------------------------------------------------- core side
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] commit_a_sync = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] commit_b_sync = 2'b00;
    (* preserve, dont_merge *) reg done_a = 1'b0;
    (* preserve, dont_merge *) reg done_b = 1'b0;
    reg drain = 1'b0;
    // Each bank's count, copied every clock straight from its held source so
    // the crossing is a plain register-to-register net. The copy is used only
    // after the bank's commit toggle has passed its synchronizer, and the
    // count stays put until the bank drains.
    (* preserve, dont_merge *) reg [BANK_BITS:0] held_a = {(BANK_BITS + 1){1'b0}};
    (* preserve, dont_merge *) reg [BANK_BITS:0] held_b = {(BANK_BITS + 1){1'b0}};
    reg [BANK_BITS:0] drain_count = {(BANK_BITS + 1){1'b0}};
    // Cleared in logic, not by a synchronous clear: state.LOAD would
    // otherwise drive this clear and file_din's enable (LNT-30010).
    (* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *)
    reg [BANK_BITS:0] next_word = {(BANK_BITS + 1){1'b0}};
    reg [31:0] pair = 32'd0;

    localparam [2:0] IDLE = 3'd0, FETCH = 3'd1, LOAD = 3'd2, ACK_HIGH = 3'd3, ACK_LOW = 3'd4;
    reg [2:0] state = IDLE;
    assign active = state != IDLE;

    wire committed = drain ? commit_b_sync[1] != done_b : commit_a_sync[1] != done_a;
    wire [PAIR_BITS - 1:0] pair_index = next_word[BANK_BITS - 1:1];
    always @(posedge core_clk) begin
        commit_a_sync <= {commit_a_sync[0], commit_a};
        commit_b_sync <= {commit_b_sync[0], commit_b};
        held_a <= count_a;
        held_b <= count_b;
        // One registered read a clock, addressed by the next word.
        pair <= pairs[{drain, pair_index}];
        case (state)
            IDLE:
                if (committed && data_selected && !io_ack) begin
                    // The count was held from before the commit toggle flipped.
                    drain_count <= drain ? held_b : held_a;
                    next_word <= {(BANK_BITS + 1){1'b0}};
                    state <= FETCH;
                end
            FETCH: state <= LOAD;          // the pair's read lands at the end of this clock
            LOAD: begin
                file_din <= next_word[0] ? pair[31:16] : pair[15:0];
                file_clk <= 1'b1;
                next_word <= next_word + 1'b1;
                state <= ACK_HIGH;
            end
            ACK_HIGH:
                if (io_ack) begin
                    file_clk <= 1'b0;
                    state <= ACK_LOW;
                end
            ACK_LOW:
                if (!io_ack) begin
                    if (next_word == drain_count) begin
                        if (drain) done_b <= ~done_b; else done_a <= ~done_a;
                        drain <= ~drain;
                        state <= IDLE;
                    end else begin
                        // The next word's pair was read while this one was
                        // acknowledged: its address moved at LOAD.
                        state <= LOAD;
                    end
                end
            default: state <= IDLE;
        endcase
    end
endmodule
