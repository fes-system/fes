// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.4: the core's DDRAM_* in its own DDRAM_CLK, carried by
// dual-clock FIFOs to the shell's HPS window engine in machine_clk
// (fes_mister_window).
//
// Upstream's DDRAM port is an Avalon-MM burst master in 64-bit words:
// DDRAM_BUSY is waitrequest, a burst's first beat carries ADDR and BURSTCNT,
// a write burst sends BURSTCNT beats with WE, and read data returns in order
// on DOUT_READY with no backpressure. Here the core side:
//
// - queues each command (write flag, word address, burst length) in cmd;
// - packs write beats into 128-bit window beats, low word at the even word
//   address, the missing half of a first or last beat with its byte enables
//   cleared, and queues them in wdata;
// - unpacks returned 128-bit beats, each with the mask of the halves the core
//   asked for, onto DOUT and DOUT_READY.
//
// Read-ahead. The window answers a read in several hundred nanoseconds, about
// the same for one word as for four, and a read waits for the writes before
// it. A core that reads DDR3 a word at a time, as the PSX's texture cache
// does, would spend its frame waiting. So a one-word read, with no other read
// owed, fetches the 32-byte line its word is in, and the line's other words
// are kept for the reads that follow. A kept word is given once, is dropped by
// a write to its line and by any write burst, and lasts READ_AHEAD_CLOCKS at
// most: what a core reads again, or what the HPS writes, comes from the window.
//
// DOUT has no backpressure, so a read is accepted only when the return FIFO
// is sure to hold every beat of it: credit counts the return entries owed
// to accepted reads until the core side takes them.
//
// BUSY is low in every clock that gives a word to a core that does one thing
// at a time. MiSTer's usual ddram.sv is one: it looks at DOUT_READY only while
// BUSY is low, so a word that came with BUSY high would be lost, and it would
// wait for it for ever.
//
// flush (machine_clk, level) resets both sides. The machine side raises it
// on every hold and keeps it until the core side has acknowledged; the core
// side keeps BUSY high from the moment it sees it until it sees it fall, so
// no command crosses while either side's pointers are reset. flushing is
// high in machine_clk until that handshake has finished.
module fes_mister_ddram #(
    parameter integer CMD_AW = 4,     // 16 commands
    parameter integer WDATA_AW = 6,   // 64 packed write beats
    parameter integer RDATA_AW = 9,   // 512 return entries
    parameter integer READ_AHEAD_CLOCKS = 511
) (
    // The core's DDRAM port, in DDRAM_CLK.
    input  wire         ddram_clk,
    output reg          ddram_busy = 1'b1,
    input  wire [7:0]   ddram_burstcnt,
    input  wire [28:0]  ddram_addr,
    output reg  [63:0]  ddram_dout = 64'd0,
    output reg          ddram_dout_ready = 1'b0,
    input  wire         ddram_rd,
    input  wire [63:0]  ddram_din,
    input  wire [7:0]   ddram_be,
    input  wire         ddram_we,

    // The window engine's side, in machine_clk.
    input  wire         machine_clk,
    input  wire         flush,
    output wire         flushing,
    output wire         cmd_valid,
    output wire         cmd_write,
    output wire [28:0]  cmd_addr,
    output wire [7:0]   cmd_burst,
    input  wire         cmd_pop,
    output wire         wdata_valid,
    output wire [127:0] wdata,
    output wire [15:0]  wdata_be,
    input  wire         wdata_pop,
    input  wire         rdata_push,
    input  wire [1:0]   rdata_mask,
    input  wire [127:0] rdata
);
    localparam integer RDATA_DEPTH = 1 << RDATA_AW;
    // A read of 255 words starting on an odd word takes 128 return entries.
    localparam integer MAX_READ_ENTRIES = 128;

    // ------------------------------------------------------------ flush
    // machine_clk: flush_req rises with flush and falls only once flush has
    // fallen and the core side has acknowledged it; flushing lasts until the
    // acknowledgement has fallen too.
    (* preserve, dont_merge *) reg flush_req = 1'b1;
    (* preserve, dont_merge *) reg flush_ack = 1'b0;   // DDRAM_CLK, below
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] flush_ack_sync = 2'b00;
    always @(posedge machine_clk) begin
        flush_ack_sync <= {flush_ack_sync[0], flush_ack};
        if (flush) flush_req <= 1'b1;
        else if (flush_ack_sync[1]) flush_req <= 1'b0;
    end
    assign flushing = flush_req || flush_ack_sync[1];

    // DDRAM_CLK: the core side is reset while it sees the request.
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] flush_req_sync = 2'b11;
    always @(posedge ddram_clk) begin
        flush_req_sync <= {flush_req_sync[0], flush_req};
        flush_ack <= flush_req_sync[1];
    end
    wire core_reset = flush_req_sync[1] || flush_ack;

    // ------------------------------------------------------------ FIFOs
    wire cmd_full, wdata_full;
    wire [CMD_AW:0] cmd_level;
    wire [WDATA_AW:0] wdata_level;
    reg cmd_push = 1'b0, wdata_push = 1'b0;
    reg [37:0] cmd_in = 38'd0;
    reg [143:0] wdata_in = 144'd0;
    wire [37:0] cmd_out;
    wire [143:0] wdata_out;
    fes_mister_afifo #(.W(38), .AW(CMD_AW)) cmd_fifo (
        .wclk(ddram_clk), .wrst(core_reset), .we(cmd_push), .wdata(cmd_in), .wfull(cmd_full), .wlevel(cmd_level),
        .rclk(machine_clk), .rrst(flushing), .re(cmd_pop), .rdata(cmd_out), .rvalid(cmd_valid)
    );
    assign {cmd_write, cmd_addr, cmd_burst} = cmd_out;

    fes_mister_afifo #(.W(144), .AW(WDATA_AW)) wdata_fifo (
        .wclk(ddram_clk), .wrst(core_reset), .we(wdata_push), .wdata(wdata_in), .wfull(wdata_full), .wlevel(wdata_level),
        .rclk(machine_clk), .rrst(flushing), .re(wdata_pop), .rdata(wdata_out), .rvalid(wdata_valid)
    );
    assign wdata = {wdata_out[143:80], wdata_out[71:8]};
    assign wdata_be = {wdata_out[79:72], wdata_out[7:0]};

    wire rdata_unused_full;
    wire [RDATA_AW:0] rdata_unused_level;
    wire rdata_valid;
    wire [129:0] rdata_out;
    wire rdata_pop;
    fes_mister_afifo #(.W(130), .AW(RDATA_AW)) rdata_fifo (
        .wclk(machine_clk), .wrst(flushing), .we(rdata_push), .wdata({rdata_mask, rdata}),
        .wfull(rdata_unused_full), .wlevel(rdata_unused_level),
        .rclk(ddram_clk), .rrst(core_reset), .re(rdata_pop), .rdata(rdata_out), .rvalid(rdata_valid)
    );

    // ------------------------------------------------------------ core side
    // Commands and write beats enter on registered pushes, so BUSY is
    // computed from the levels after this cycle's push: one more beat or
    // command than the level shows may still be in the push register.
    reg [7:0] write_left = 8'd0;      // beats still owed to the write burst
    reg write_high = 1'b0;            // the next write beat is a high word
    reg [63:0] held_data = 64'd0;     // a low word waiting for its high word
    reg [7:0] held_be = 8'd0;
    reg held_valid = 1'b0;
    reg [RDATA_AW:0] credit = {(RDATA_AW + 1){1'b0}};
    reg out_high = 1'b0;              // the next returned half is the high word

    wire accept = !ddram_busy && !core_reset;
    wire take_write = accept && ddram_we;
    wire take_read = accept && ddram_rd && !ddram_we && write_left == 8'd0;
    wire first_beat = write_left == 8'd0;
    wire beat_high = first_beat ? ddram_addr[0] : write_high;
    wire last_beat = first_beat ? ddram_burstcnt == 8'd1 : write_left == 8'd1;
    wire [8:0] read_pairs = ({8'd0, ddram_addr[0]} + {1'b0, ddram_burstcnt} + 9'd1) >> 1;

    // The line read ahead: its words not yet given, and the fetch that fills it.
    reg [26:0] line_addr = 27'd0;
    reg [63:0] line_data [0:3];
    reg [3:0] line_valid = 4'd0;
    reg line_filling = 1'b0;          // the next words returned are the line's
    reg line_drop = 1'b0;             // ... and only the one asked for is wanted
    reg [1:0] line_word = 2'd0;       // the next word of the fetch
    reg [1:0] line_asked = 2'd0;
    reg [9:0] line_age = 10'd0;
    wire same_line = ddram_addr[28:2] == line_addr;
    wire one_word = ddram_burstcnt == 8'd1;
    // With no read owed, a kept word cannot overtake one.
    wire quiet = credit == {(RDATA_AW + 1){1'b0}};
    wire take_kept = take_read && one_word && quiet && same_line && line_valid[ddram_addr[1:0]];
    wire take_line = take_read && one_word && quiet && !take_kept;
    wire line_written = take_write && (write_left != 8'd0 || !one_word || same_line);
    // After the clock that gives the word asked for, the core waits the few
    // clocks until the rest of its line is in, so its next read finds it.
    wire line_ending = line_filling && !(rdata_valid && line_word == 2'd3) && line_word > line_asked;
    wire line_old = line_age >= READ_AHEAD_CLOCKS[9:0];

    wire [RDATA_AW:0] read_entries = take_kept ? {(RDATA_AW + 1){1'b0}} :
        take_line ? {{(RDATA_AW - 1){1'b0}}, 2'd2} : {{(RDATA_AW - 8){1'b0}}, read_pairs};

    // The return side: each entry gives the core one or two words.
    wire take_low = rdata_out[128] && !out_high;
    wire entry_done = rdata_valid && !core_reset &&
                      (out_high || !rdata_out[129] || !rdata_out[128]);
    assign rdata_pop = entry_done;
    wire [63:0] returned = take_low ? rdata_out[63:0] : rdata_out[127:64];
    wire [RDATA_AW:0] credit_next = credit
        + (take_read ? read_entries[RDATA_AW:0] : {(RDATA_AW + 1){1'b0}})
        - (entry_done ? {{RDATA_AW{1'b0}}, 1'b1} : {(RDATA_AW + 1){1'b0}});

    always @(posedge ddram_clk) begin
        cmd_push <= 1'b0;
        wdata_push <= 1'b0;
        ddram_dout_ready <= 1'b0;
        if (core_reset) begin
            write_left <= 8'd0;
            write_high <= 1'b0;
            held_valid <= 1'b0;
            credit <= {(RDATA_AW + 1){1'b0}};
            out_high <= 1'b0;
            line_valid <= 4'd0;
            line_filling <= 1'b0;
            ddram_busy <= 1'b1;
        end else begin
            if (take_write) begin
                if (first_beat) begin
                    cmd_push <= 1'b1;
                    cmd_in <= {1'b1, ddram_addr, ddram_burstcnt};
                end
                if (beat_high) begin
                    wdata_push <= 1'b1;
                    wdata_in <= {ddram_din, ddram_be, held_data, held_valid ? held_be : 8'd0};
                    held_valid <= 1'b0;
                end else if (last_beat) begin
                    wdata_push <= 1'b1;
                    wdata_in <= {64'd0, 8'd0, ddram_din, ddram_be};
                    held_valid <= 1'b0;
                end else begin
                    held_data <= ddram_din;
                    held_be <= ddram_be;
                    held_valid <= 1'b1;
                end
                write_high <= !beat_high;
                write_left <= first_beat ? ddram_burstcnt - 8'd1 : write_left - 8'd1;
            end else if (take_read && !take_kept) begin
                cmd_push <= 1'b1;
                cmd_in <= take_line ? {1'b0, ddram_addr[28:2], 2'b00, 8'd4} : {1'b0, ddram_addr, ddram_burstcnt};
            end

            if (rdata_valid) begin
                ddram_dout_ready <= !line_filling || line_word == line_asked;
                ddram_dout <= returned;
                out_high <= !entry_done;
            end else if (take_kept) begin
                ddram_dout_ready <= 1'b1;
                ddram_dout <= line_data[ddram_addr[1:0]];
            end

            if (line_age != 10'h3ff) line_age <= line_age + 10'd1;
            if (rdata_valid && line_filling) begin
                line_data[line_word] <= returned;
                line_valid[line_word] <= line_word != line_asked && !line_drop;
                line_word <= line_word + 2'd1;
                if (line_word == 2'd3) line_filling <= 1'b0;
            end
            if (take_kept) line_valid[ddram_addr[1:0]] <= 1'b0;
            if (line_written || line_old) begin
                line_valid <= 4'd0;
                line_drop <= 1'b1;
            end
            if (take_line) begin
                line_addr <= ddram_addr[28:2];
                line_valid <= 4'd0;
                line_filling <= 1'b1;
                line_drop <= 1'b0;
                line_word <= 2'd0;
                line_asked <= ddram_addr[1:0];
                line_age <= 10'd0;
            end
            credit <= credit_next;
            // One command or beat may still be in the push register.
            ddram_busy <= cmd_level >= (1 << CMD_AW) - 2 ||
                          wdata_level >= (1 << WDATA_AW) - 2 ||
                          line_ending ||
                          credit_next > RDATA_DEPTH - MAX_READ_ENTRIES;
        end
    end
    wire unused_ddram = ^{cmd_full, wdata_full, rdata_unused_full, rdata_unused_level};
endmodule

// A dual-clock FIFO with first-word-fall-through output. Pointers cross in
// Gray code through two-register synchronisers (fes_mister_ddram's SDC names
// them). The read side takes each entry from the memory on its own clock edge
// into rdata, so the memory has a registered read port. wlevel is the write
// side's view of the entries in use, never less than the truth.
module fes_mister_afifo #(
    parameter integer W = 32,
    parameter integer AW = 4
) (
    input  wire          wclk,
    input  wire          wrst,
    input  wire          we,
    input  wire [W-1:0]  wdata,
    output wire          wfull,
    output wire [AW:0]   wlevel,
    input  wire          rclk,
    input  wire          rrst,
    input  wire          re,
    output reg  [W-1:0]  rdata,
    output reg           rvalid = 1'b0
);
    // In M20K, whose read port is registered in rclk: the write-to-read path
    // through the array is the memory's own, and the Gray pointers keep an
    // entry steady from its write until after its read.
    (* ramstyle = "M20K, no_rw_check" *) reg [W-1:0] memory [0:(1 << AW) - 1];

    function automatic [AW:0] to_gray(input [AW:0] value);
        to_gray = value ^ (value >> 1);
    endfunction
    function automatic [AW:0] from_gray(input [AW:0] value);
        integer i;
        begin
            from_gray[AW] = value[AW];
            for (i = AW - 1; i >= 0; i = i - 1) from_gray[i] = from_gray[i + 1] ^ value[i];
        end
    endfunction

    // The Gray pointers each side passes to the other.
    (* preserve, dont_merge *) reg [AW:0] wgray = {(AW + 1){1'b0}};
    (* preserve, dont_merge *) reg [AW:0] rgray = {(AW + 1){1'b0}};

    // Write side.
    reg [AW:0] wbin = {(AW + 1){1'b0}};
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [AW:0] rgray_sync0 = {(AW + 1){1'b0}};
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [AW:0] rgray_sync1 = {(AW + 1){1'b0}};
    wire [AW:0] rbin_w = from_gray(rgray_sync1);
    assign wlevel = wbin - rbin_w;
    assign wfull = wlevel[AW];
    always @(posedge wclk) begin
        rgray_sync0 <= rgray;
        rgray_sync1 <= rgray_sync0;
        if (wrst) begin
            wbin <= {(AW + 1){1'b0}};
            wgray <= {(AW + 1){1'b0}};
        end else if (we && !wfull) begin
            memory[wbin[AW-1:0]] <= wdata;
            wbin <= wbin + 1'b1;
            wgray <= to_gray(wbin + 1'b1);
        end
    end

    // Read side.
    reg [AW:0] rbin = {(AW + 1){1'b0}};
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [AW:0] wgray_sync0 = {(AW + 1){1'b0}};
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [AW:0] wgray_sync1 = {(AW + 1){1'b0}};
    wire empty = rgray == wgray_sync1;
    wire fetch = !empty && (!rvalid || re);
    always @(posedge rclk) begin
        wgray_sync0 <= wgray;
        wgray_sync1 <= wgray_sync0;
        if (rrst) begin
            rbin <= {(AW + 1){1'b0}};
            rgray <= {(AW + 1){1'b0}};
            rvalid <= 1'b0;
        end else begin
            if (fetch) begin
                rbin <= rbin + 1'b1;
                rgray <= to_gray(rbin + 1'b1);
            end
            if (fetch) rvalid <= 1'b1;
            else if (re) rvalid <= 1'b0;
        end
        if (fetch) rdata <= memory[rbin[AW-1:0]];
    end
endmodule
