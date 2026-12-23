// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell: the core's DDRAM_* on the board's FPGA-only LPDDR4 (bank
// B), for a port that opts in with fes/ddram.toml. It takes the place of
// fes_mister_ddram and of fes_mister_window's DDRAM port, and runs whole in
// the core's DDRAM_CLK, which also clocks the memory controller's AXI4 port:
// nothing on the way to the memory crosses a clock.
//
// The core side is upstream's DDRAM port, as fes_mister_ddram describes it.
// The core's byte address, less everything above 1 GiB, is the bank's byte
// address, so upstream's 0x30000000 window is the bank's last 256 MiB. A burst does
// not run past the bank's end.
//
// The memory side is one AXI4 manager, 256-bit beats, INCR, one ID:
//
// - A write burst is packed into beats and queued. Its command is issued once
//   the whole burst is in the queue, so a core that stops in the middle of
//   one leaves nothing half done on the bus.
// - A burst that crosses a 4 KiB boundary becomes two AXI bursts.
// - AXI orders neither reads after writes nor writes after reads. A read waits
//   for the answer of every earlier write whose beats it overlaps, and a write
//   for the data of every earlier read whose beats it overlaps. Others pass.
// - Read data is taken from the AXI beat straight to DOUT, one word a clock,
//   and RREADY holds the next beat back.
//
// flush is the shell's hold, in machine_clk. While it is seen here the port
// stays BUSY, a write burst the core has not finished is dropped, everything
// already queued or issued is completed, and read data still owed is
// discarded. drained rises when nothing is left, and falls after flush has.
// Without a calibrated memory the port stays BUSY, and there is nothing to
// finish.
module fes_mister_lpddr #(
    parameter integer WRITE_AW = 4,   // 16 write bursts queued or unanswered
    parameter integer WDATA_AW = 7,   // 128 packed write beats
    parameter integer READ_AW = 2     // 4 read bursts unanswered
) (
    input  wire         ddram_clk,
    output wire         ddram_busy,
    input  wire [7:0]   ddram_burstcnt,
    input  wire [28:0]  ddram_addr,
    output reg  [63:0]  ddram_dout = 64'd0,
    output reg          ddram_dout_ready = 1'b0,
    input  wire         ddram_rd,
    input  wire [63:0]  ddram_din,
    input  wire [7:0]   ddram_be,
    input  wire         ddram_we,

    // The memory, from the board: calibrated, and its AXI4 port out of reset.
    input  wire         calibrated,        // asynchronous
    input  wire         controller_ready,  // ddram_clk's own

    // The shell's hold, in machine_clk.
    input  wire         machine_clk,
    input  wire         flush,
    output wire         drained,

    // The memory controller's AXI4 port, in ddram_clk.
    output reg          axi_awvalid = 1'b0,
    input  wire         axi_awready,
    output reg  [29:0]  axi_awaddr = 30'd0,
    output reg  [7:0]   axi_awlen = 8'd0,
    output wire         axi_wvalid,
    input  wire         axi_wready,
    output wire [255:0] axi_wdata,
    output wire [31:0]  axi_wstrb,
    output wire         axi_wlast,
    input  wire         axi_bvalid,
    output wire         axi_bready,
    output wire         axi_arvalid,
    input  wire         axi_arready,
    output wire [29:0]  axi_araddr,
    output wire [7:0]   axi_arlen,
    input  wire         axi_rvalid,
    output wire         axi_rready,
    input  wire [255:0] axi_rdata
);
    localparam integer WRITES = 1 << WRITE_AW;
    localparam integer READS = 1 << READ_AW;
    localparam integer WDATA_DEPTH = 1 << WDATA_AW;
    localparam [WDATA_AW:0] BEATS_FULL = {1'b0, {(WDATA_AW - 1){1'b1}}, 1'b0};
    localparam [WRITE_AW:0] WRITES_FULL = {1'b0, {(WRITE_AW - 1){1'b1}}, 1'b0};
    localparam [WRITE_AW:0] W_ONE = 1;
    localparam [READ_AW:0] R_ONE = 1;
    localparam [WDATA_AW:0] D_ONE = 1;
    integer i;

    // ------------------------------------------------------------ crossings
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] calibrated_sync = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] flush_sync = 2'b11;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] drained_sync = 2'b00;
    (* preserve, dont_merge *) reg flush_source = 1'b1;    // machine_clk
    (* preserve, dont_merge *) reg drained_source = 1'b0;  // ddram_clk
    reg memory_ready = 1'b0;
    always @(posedge ddram_clk) begin
        calibrated_sync <= {calibrated_sync[0], calibrated};
        memory_ready <= calibrated_sync[1] && controller_ready;
        flush_sync <= {flush_sync[0], flush_source};
    end
    always @(posedge machine_clk) begin
        flush_source <= flush;
        drained_sync <= {drained_sync[0], drained_source};
    end
    assign drained = drained_sync[1];
    wire flushing = flush_sync[1];

    // ------------------------------------------------------------ core side
    // A beat is 32 bytes: ddram_addr[26:2], and [1:0] is the word in it.
    reg         busy = 1'b1;
    assign ddram_busy = busy;
    reg  [7:0]  write_left = 8'd0;     // words still owed to the write burst
    reg  [26:0] write_word = 27'd0;    // the next one's address
    wire        first = write_left == 8'd0;
    wire        take_write = !busy && ddram_we;
    wire        take_read = !busy && ddram_rd && !ddram_we && first;
    wire [26:0] word = first ? ddram_addr[26:0] : write_word;
    wire        burst_last = first ? ddram_burstcnt <= 8'd1 : write_left == 8'd1;
    // The AXI burst ends with the core's, or at a 4 KiB boundary.
    wire        part_last = burst_last || &word[8:0];
    wire        beat_last = part_last || word[1:0] == 2'd3;

    // The beat being packed.
    reg  [191:0] held = 192'd0;
    reg  [23:0]  held_be = 24'd0;
    reg  [255:0] beat_data;
    reg  [31:0]  beat_be;
    always @* begin
        beat_data = {64'd0, held};
        beat_be = {8'd0, held_be};
        beat_data[word[1:0] * 64 +: 64] = ddram_din;
        beat_be[word[1:0] * 8 +: 8] = ddram_be;
    end
    always @(posedge ddram_clk) begin
        if (take_write) begin
            held <= beat_data[191:0];
            held_be <= beat_last ? 24'd0 : beat_be[23:0];
            write_word <= word + 27'd1;
            write_left <= (first ? (ddram_burstcnt == 8'd0 ? 8'd1 : ddram_burstcnt) : write_left) - 8'd1;
        end
        if (flushing) begin
            write_left <= 8'd0;
            held_be <= 24'd0;
        end
    end

    // ------------------------------------------------------------ write queue
    // Beats enter at wbin; those of a burst not yet whole, from wmark on, are
    // not offered to the memory and are taken back by a flush.
    reg  [WDATA_AW:0] wbin = 0, wmark = 0, rbin = 0;
    wire              beat_push = take_write && beat_last;
    wire              part_push = take_write && part_last;
    (* ramstyle = "M20K, no_rw_check" *) reg [288:0] beats [0:WDATA_DEPTH - 1];

    // One entry for each AXI write burst, from its last beat to its answer.
    reg  [24:0] w_first [0:WRITES - 1];
    reg  [24:0] w_last [0:WRITES - 1];
    reg  [WRITES - 1:0] w_live = 0;           // unanswered
    reg  [READS - 1:0]  w_wait [0:WRITES - 1]; // earlier reads it overlaps
    reg  [WRITE_AW:0] w_tail = 0, w_issue = 0, w_head = 0;
    reg  [24:0] part_first = 25'd0;           // the burst being packed
    reg         part_open = 1'b0;
    wire [24:0] push_first = part_open ? part_first : word[26:2];
    wire        answer = axi_bvalid;
    assign axi_bready = 1'b1;

    // One entry for each core read, from its last command to its last word.
    reg  [24:0] r_first [0:READS - 1];
    reg  [24:0] r_last [0:READS - 1];
    reg  [READS - 1:0] r_live = 0;
    reg  [READ_AW:0]   r_tail = 0, r_head = 0;
    wire        r_push, r_done;
    wire [READS - 1:0] r_retire = r_done ? {{(READS - 1){1'b0}}, 1'b1} << r_head[READ_AW-1:0] : {READS{1'b0}};
    wire [WRITES - 1:0] w_retire = answer ? {{(WRITES - 1){1'b0}}, 1'b1} << w_head[WRITE_AW-1:0] : {WRITES{1'b0}};

    // The reads a write that ends now overlaps. Later reads never need it:
    // they are the ones that wait.
    reg [READS - 1:0] write_overlaps;
    always @*
        for (i = 0; i < READS; i = i + 1)
            write_overlaps[i] = r_live[i] && !r_retire[i] && push_first <= r_last[i] && word[26:2] >= r_first[i];

    wire [24:0] issue_first = w_first[w_issue[WRITE_AW-1:0]];
    wire [24:0] issue_last = w_last[w_issue[WRITE_AW-1:0]];
    wire       issue_valid = w_issue != w_tail && w_wait[w_issue[WRITE_AW-1:0]] == {READS{1'b0}};
    wire       issue = issue_valid && (!axi_awvalid || axi_awready);
    always @(posedge ddram_clk) begin
        if (beat_push) begin
            beats[wbin[WDATA_AW-1:0]] <= {part_last, beat_be, beat_data};
            wbin <= wbin + D_ONE;
        end
        if (take_write) begin
            part_open <= !part_last;
            if (!part_open) part_first <= word[26:2];
        end
        for (i = 0; i < WRITES; i = i + 1) w_wait[i] <= w_wait[i] & ~r_retire;
        w_live <= w_live & ~w_retire;
        if (part_push) begin
            w_first[w_tail[WRITE_AW-1:0]] <= push_first;
            w_last[w_tail[WRITE_AW-1:0]] <= word[26:2];
            w_wait[w_tail[WRITE_AW-1:0]] <= write_overlaps;
            w_live[w_tail[WRITE_AW-1:0]] <= 1'b1;
            w_tail <= w_tail + W_ONE;
            wmark <= wbin + D_ONE;
        end
        if (answer) w_head <= w_head + W_ONE;
        if (flushing && !take_write) begin
            wbin <= wmark;
            part_open <= 1'b0;
        end

        if (issue) begin
            axi_awvalid <= 1'b1;
            axi_awaddr <= {issue_first, 5'd0};
            axi_awlen <= {1'b0, issue_last[6:0] - issue_first[6:0]};   // inside one 4 KiB page
            w_issue <= w_issue + W_ONE;
        end else if (axi_awready) begin
            axi_awvalid <= 1'b0;
        end
    end

    // The queue's head, read ahead into two registers so that a beat can
    // leave every clock. A burst's data is offered once its command is taken.
    reg  [288:0] memory_out = 289'd0, head = 289'd0;
    reg          memory_valid = 1'b0, head_valid = 1'b0;
    reg  [WRITE_AW:0] w_sent = 0;             // bursts whose command is taken
    reg  [WRITE_AW:0] w_data = 0;             // bursts whose data has left
    assign axi_wvalid = head_valid && w_data != w_sent;
    assign {axi_wlast, axi_wstrb, axi_wdata} = head;
    wire pop = axi_wvalid && axi_wready;
    wire head_take = !head_valid || pop;
    wire memory_take = !memory_valid || head_take;
    wire fetch = rbin != wmark && memory_take;
    always @(posedge ddram_clk) begin
        if (memory_take) begin
            memory_out <= beats[rbin[WDATA_AW-1:0]];
            memory_valid <= rbin != wmark;
        end
        if (fetch) rbin <= rbin + D_ONE;
        if (head_take) begin
            head <= memory_out;
            head_valid <= memory_valid;
        end
        if (axi_awvalid && axi_awready) w_sent <= w_sent + W_ONE;
        if (pop && axi_wlast) w_data <= w_data + W_ONE;
    end

    // ------------------------------------------------------------ reads
    // The read waiting to be issued; BUSY keeps the core out until it has been.
    reg         rd_valid = 1'b0;
    reg  [24:0] rd_first = 25'd0;             // the command's first beat
    reg  [24:0] rd_next = 25'd0;              // the AXI burst's
    reg  [24:0] rd_last = 25'd0;
    reg  [1:0]  rd_word = 2'd0;
    reg  [7:0]  rd_words = 8'd0;
    reg  [WRITES - 1:0] rd_wait = 0;          // earlier writes it overlaps
    wire [7:0]  read_words = ddram_burstcnt == 8'd0 ? 8'd1 : ddram_burstcnt;
    wire [26:0] read_last = ddram_addr[26:0] + {19'd0, read_words} - 27'd1;
    reg  [WRITES - 1:0] read_overlaps;
    always @*
        for (i = 0; i < WRITES; i = i + 1)
            read_overlaps[i] = w_live[i] && !w_retire[i] && ddram_addr[26:2] <= w_last[i] && read_last[26:2] >= w_first[i];

    wire r_room = r_tail - r_head != READS[READ_AW:0];
    assign axi_arvalid = rd_valid && rd_wait == {WRITES{1'b0}} && r_room;
    assign axi_araddr = {rd_next, 5'd0};
    wire crosses = rd_next[24:7] != rd_last[24:7];
    assign axi_arlen = {1'b0, (crosses ? 7'd127 : rd_last[6:0]) - rd_next[6:0]};
    assign r_push = axi_arvalid && axi_arready && !crosses;
    always @(posedge ddram_clk) begin
        rd_wait <= rd_wait & ~w_retire;
        if (take_read) begin
            rd_valid <= 1'b1;
            rd_first <= ddram_addr[26:2];
            rd_next <= ddram_addr[26:2];
            rd_last <= read_last[26:2];
            rd_word <= ddram_addr[1:0];
            rd_words <= read_words;
            rd_wait <= read_overlaps;
        end else if (axi_arvalid && axi_arready) begin
            rd_next <= {rd_next[24:7] + 18'd1, 7'd0};
            if (!crosses) rd_valid <= 1'b0;
        end
    end

    // What is owed for each read: its first word and its count. The entry is
    // made with the first command, since data may follow before the second.
    reg  [9:0]  r_owed [0:READS - 1];
    reg  [READ_AW:0] r_open = 0;              // entries made
    wire        r_make = axi_arvalid && axi_arready && rd_next == rd_first;
    reg  [1:0]  out_word = 2'd0;
    reg  [7:0]  out_left = 8'd0;
    wire        out_active = out_left != 8'd0;
    // The entry the next word belongs to is loaded as the last one ends.
    wire        out_take = axi_rvalid && out_active;
    wire        out_end = out_left == 8'd1;
    assign axi_rready = out_active && (out_end || out_word == 2'd3);
    assign r_done = out_take && out_end;
    reg  [READ_AW:0] r_load = 0;              // entries loaded
    wire        load = r_load != r_open && (!out_active || r_done);
    always @(posedge ddram_clk) begin
        r_live <= r_live & ~r_retire;
        if (r_make) begin
            r_first[r_tail[READ_AW-1:0]] <= rd_first;
            r_last[r_tail[READ_AW-1:0]] <= rd_last;
            r_owed[r_tail[READ_AW-1:0]] <= {rd_word, rd_words};
            r_live[r_tail[READ_AW-1:0]] <= 1'b1;
            r_open <= r_open + R_ONE;
        end
        if (r_push) r_tail <= r_tail + R_ONE;
        if (r_done) r_head <= r_head + R_ONE;

        ddram_dout_ready <= out_take && !flushing;
        ddram_dout <= axi_rdata[out_word * 64 +: 64];
        if (out_take) begin
            out_word <= out_word + 2'd1;
            out_left <= out_left - 8'd1;
        end
        if (load) begin
            {out_word, out_left} <= r_owed[r_load[READ_AW-1:0]];
            r_load <= r_load + R_ONE;
        end
    end

    // ------------------------------------------------------------ flow
    // BUSY is a register, so each limit leaves room for what is accepted in
    // the clock it takes to rise: one beat and one burst.
    wire [WDATA_AW:0] beats_used = wbin - rbin;
    wire [WRITE_AW:0] writes_used = w_tail - w_head;
    always @(posedge ddram_clk)
        busy <= flushing || !memory_ready || take_read ||
                (rd_valid && !(axi_arvalid && axi_arready && !crosses)) ||
                beats_used >= BEATS_FULL || writes_used >= WRITES_FULL;

    reg [1:0] quiet = 2'b00;
    wire empty = !rd_valid && r_live == {READS{1'b0}} && w_live == {WRITES{1'b0}} && w_tail == w_head &&
                 !axi_awvalid && !ddram_dout_ready;
    always @(posedge ddram_clk) quiet <= flushing && busy && empty ? {quiet[0], 1'b1} : 2'b00;
    always @(posedge ddram_clk) drained_source <= quiet[1];
    wire unused_lpddr = ^{ddram_addr[28:27], read_last[1:0], issue_last[24:7]};
endmodule
