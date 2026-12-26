// SPDX-License-Identifier: GPL-3.0-or-later
// The CD-i machine's memories in one SDRAM, through the shared fes_sdram
// controller's request port: the two DRAM banks the MCD212 shares in its
// slots, and the system ROM, which is loaded through this module before the
// machine runs. Board-neutral: the board's PHY wrapper (fes_sdram_de25, say)
// owns the controller and the pins.
//
// Clocks. `clk` is the machine's; `mem_clk` the controller's, an integer
// multiple of it (3 for 90 MHz against 30 MHz), from the same PLL with their
// rising edges together, so every path between them is timed as a
// synchronous one and no synchronizer is needed. The memory side takes the
// machine's outputs on its first edge after each of the machine's, so a
// request is with the controller a memory clock after the MCD212 makes it,
// and changes what it gives the machine at most once a machine clock.
//
// The port to the controller: BURST 1, a halfword a request, in the
// controller's address order {chip, row, bank, column}, with the controller
// keeping a row open in each bank. Here, as halfwords:
//   bank 1 (MCD212 bank 0)   h000000-h0FFFFF (2 MB, a bank's address space)
//   bank 2                   h100000-h1FFFFF
//   ROM                      h200000-h27FFFF (1 MB, the MCD212's ROM space)
//   the FMV board's          h400000-h7FFFFF (its region, cdi_fmv_memory's)
// and in the SDRAM: the DRAM in chip 0 in that order (1024 halfwords to a
// row, next rows in the next bank), and the ROM and the board's region in
// chip 1, so neither closes a row the channels are reading: the ROM in its
// banks 0 and 1, the board's in 2 and 3 (rows alternating between the two),
// so the board's never closes the ROM's. A DRAM row of the
// MCD212 (512 or 1024 words, table 4-2) is always within one SDRAM row, so
// a channel's burst is a run of column commands.
//
// The DRAM side. A request the MCD212 makes is taken at once (`ram_ack` is
// `ram_req`) into a queue, and becomes `ram_count` requests to the
// controller; the words read come back in order on `ram_rvalid`, one a
// machine clock. Byte reads give the byte in bits 7-0, as the MCD212 wants;
// byte writes take it from bits 7-0 of `wdata`. `ram_refresh` from the
// MCD212 becomes the controller's `refresh_allow` while nothing here waits.
//
// The ROM side. A ROM read goes to the controller as soon as it is seen,
// after any DRAM request already queued, unless `ram_soon` says a channel
// slot may be about to start, and the word is kept with its address.
// `rom_ready` is up while the word kept is the one the processor reads; the
// MCD212 holds its acknowledge for it past its count of clocks (12 on the
// CDI 490), and the processor waits.
//
// The FMV board's port: halfword requests in its region, each taken on a
// machine clock with `brd_ready`, its reads' words back in order on
// `brd_rvalid`, one a machine clock at most. They go to the controller
// last: after the MCD212's queue and the ROM's read, never while `ram_soon`
// says a channel slot may be about to start (as the ROM's read) nor while
// one is asking (once its request is in the queue here it goes to the
// controller first, and the controller keeps the order, so the board's
// requests after it cannot make its words late; a few of them before it,
// changing rows, take more than the slot has to spare); while `ram_near`
// says one may start within eight
// clocks, only those in a row the board has open (its banks are its own, so
// what it opened stays open but for a refresh); and now and then not at all,
// for a few clocks while the MCD212 allows a refresh, and while the
// controller owes five, so the controller finds no request waiting and
// refreshes there rather than being made to later, perhaps inside a channel
// slot. Once a channel slot is near, a refresh is allowed only with the board
// quiet a while; in the display the window is otherwise too short to refresh
// in, and a line is more than the eight refreshes the controller may put off.
//
// The load port, used while the machine is held: `load_valid` with a
// halfword of the system ROM (h00000-h3FFFF) or, from h40000, of the FMV
// board's ROM (its region's h0C0000 up), taken on a machine clock with
// `load_ready`. `queue_full` is
// set if the MCD212 ever asked when the queue had no room, which its slots
// do not allow.
module cdi_memory (
    input  logic        clk,
    input  logic        mem_clk,
    input  logic        reset,             // the machine's; clears the flags and the ROM word kept

    // The MCD212's DRAM port.
    input  logic        ram_req,
    input  logic        ram_bank,
    input  logic [20:0] ram_addr,
    input  logic [2:0]  ram_count,
    input  logic        ram_we, ram_word,
    input  logic [15:0] ram_wdata,
    output logic        ram_ack,
    output logic        ram_rvalid,
    output logic [15:0] ram_rdata,
    input  logic        ram_refresh,
    input  logic        ram_soon,
    input  logic        ram_near,          // a channel slot may start within eight clocks
    input  logic        ram_channel,       // a channel slot asking for its words

    // The ROM: the MCD212's select and the processor's cycle.
    input  logic        rom_cs,
    input  logic [19:0] rom_addr,
    input  logic        bus_req, bus_we, bus_word,
    output logic [15:0] rom_rdata,
    output logic        rom_ready,

    // Loading the ROM.
    input  logic        load_valid,
    input  logic [19:0] load_addr,         // halfwords
    input  logic [15:0] load_data,
    output logic        load_ready,

    output logic        queue_full,

    // The FMV board's memories.
    input  logic        brd_valid,
    output logic        brd_ready,
    input  logic        brd_we,
    input  logic [21:0] brd_addr,          // halfwords in its region
    input  logic [1:0]  brd_be,
    input  logic [15:0] brd_wdata,
    output logic        brd_rvalid,
    output logic [15:0] brd_rdata,

    // fes_sdram, on mem_clk.
    input  logic        mem_ready,
    output logic        req_valid,
    input  logic        req_ready,
    output logic        req_write,
    output logic [25:0] req_addr,
    output logic [15:0] req_wdata,
    output logic [1:0]  req_be,
    input  logic        rd_valid,
    input  logic [15:0] rd_data,
    output logic        refresh_allow,
    input  logic [3:0]  refresh_owed       // the controller's refreshes owed
);
    localparam logic [25:0] BANK2 = 26'h100000, ROM = 26'h200000, BOARD = 26'h400000;
    localparam logic [21:0] BOARD_ROM = 22'h0C0000;

    // ---- The memory side's view of the machine's clock: `fresh` on its
    // first edge after each of the machine's.
    logic tick = 1'b0, tick_seen = 1'b0;
    always_ff @(posedge clk) tick <= !tick;
    always_ff @(posedge mem_clk) tick_seen <= tick;
    wire fresh = tick != tick_seen;

    // ---- The queue: the MCD212's requests and the loads, taken on fresh
    // edges.
    typedef struct packed {
        logic        we, word;
        logic [25:0] hw;                   // the first halfword
        logic        odd;                  // a byte's address bit 0
        logic [2:0]  count;
        logic [15:0] wdata;
    } entry_t;
    localparam int QD = 8;
    entry_t queue [QD];
    logic [3:0] q_in = 4'd0, q_out = 4'd0;
    wire [3:0] q_used = q_in - q_out;
    wire       q_room = q_used < 4'(QD);
    // A ready the machine takes at its next edge is decided on the fresh edge before it, and
    // what is taken on that fresh edge is decided with the same value: so the two sides agree
    // on what was taken. (Room kept for the MCD212's requests, which are never held.)
    wire       load_room_now = q_used < 4'(QD - 2);
    logic      load_room = 1'b0;

    assign ram_ack = ram_req;
    assign load_ready = load_room && !ram_req;
    always_ff @(posedge mem_clk) if (fresh) begin
        if (ram_req || (load_valid && load_room_now)) begin
            entry_t e;
            if (ram_req) begin
                e.we = ram_we;
                e.word = ram_word;
                e.hw = (ram_bank ? BANK2 : 26'd0) + 26'(ram_addr[20:1]);
                e.odd = ram_addr[0];
                e.count = ram_count;
                e.wdata = ram_wdata;
            end else begin
                e.we = 1'b1;
                e.word = 1'b1;
                e.hw = load_addr[19:18] == 2'b00 ? ROM + 26'(load_addr) : BOARD + 26'(BOARD_ROM) + 26'(load_addr[15:0]);
                e.odd = 1'b0;
                e.count = 3'd1;
                e.wdata = load_data;
            end
            queue[q_in[2:0]] <= e;
            q_in <= q_in + 4'd1;
        end
        load_room <= load_room_now;
        if (reset) queue_full <= 1'b0;
        else if (ram_req && !q_room) queue_full <= 1'b1;
    end

    // A halfword's place in the SDRAM.
    function automatic logic [25:0] place(input logic [25:0] hw);
        if (hw >= BOARD) place = {1'b1, 2'd0, hw[21:11], 1'b1, hw[10:0]};              // {row, bank, column}
        else if (hw >= ROM) place = {1'b1, 5'd0, hw[18:11], 1'b0, hw[10:0]};
        else place = hw;
    endfunction

    // ---- The board's requests: a short queue, taken on fresh edges.
    typedef struct packed {
        logic        we;
        logic [21:0] addr;
        logic [1:0]  be;
        logic [15:0] wdata;
    } bentry_t;
    localparam int BQD = 4;
    bentry_t bqueue [BQD];
    logic [2:0] bq_in = 3'd0, bq_out = 3'd0;
    wire  [2:0] bq_used = bq_in - bq_out;
    // (`brd_ready` as the load port's: decided on a fresh edge, taken with on that edge, and
    // the machine's at its next edge; what leaves the queue only adds room.)
    wire brd_room = !reset && bq_used < 3'(BQD);
    always_ff @(posedge mem_clk) if (fresh) begin
        if (brd_valid && brd_room) begin
            bqueue[bq_in[1:0]] <= '{we: brd_we, addr: brd_addr, be: brd_be, wdata: brd_wdata};
            bq_in <= bq_in + 3'd1;
        end
        brd_ready <= brd_room;
    end

    // ---- Requests to the controller: the queue's first, a word at a time,
    // then the ROM's read.
    logic [2:0]  q_k = 3'd0;               // words of the queue's first already asked for
    entry_t      head;
    assign head = queue[q_out[2:0]];
    wire         q_any = q_in != q_out;

    logic        rom_want = 1'b0, rom_have = 1'b0, rom_coming = 1'b0;   // one ROM read at a time
    logic [18:0] rom_at, rom_kept_at;
    logic [15:0] rom_word;

    // What a read asked for is, in order: whose, and how to give it.
    typedef struct packed { logic board, rom, word, odd; } tag_t;
    localparam int TD = 16;
    tag_t tags [TD];
    logic [4:0] t_in = 5'd0, t_out = 5'd0;

    // The board's reads in flight or waiting to be given back, at most its return queue's depth.
    localparam int BBD = 16;
    logic [4:0] b_held = 5'd0;
    bentry_t    bhead;
    assign bhead = bqueue[bq_out[1:0]];
    // A hole for a refresh: once HOLE_EVERY clocks have passed (a third of tREFI at 90 MHz), the
    // board held for HOLE clocks, from when the MCD212 next allows a refresh: long enough for the
    // controller to finish the board's requests it has and decide on a refresh with none waiting.
    // And while the controller owes OWED_HOLD refreshes, the board held until it owes fewer: in
    // display time the window is a few clocks of a cycle, often none while the processor reads,
    // a board's request in hand when it opens uses it up, and a line of the display is more than
    // seven of tREFI (the controller refreshes regardless at eight, perhaps inside a slot).
    localparam int HOLE_EVERY = 240, HOLE = 24, OWED_HOLD = 5;
    wire        owed_hold = refresh_owed >= 4'(OWED_HOLD);
    logic [7:0] hole_count = 8'd0;
    logic [4:0] hole_left = 5'd0;
    wire        hole_due = hole_count >= 8'(HOLE_EVERY);
    always_ff @(posedge mem_clk) begin
        if (hole_left != 5'd0) hole_left <= hole_left - 5'd1;
        else if (hole_due && refresh_allow) begin hole_left <= 5'(HOLE); hole_count <= 8'd0; end
        else if (!hole_due) hole_count <= hole_count + 8'd1;
    end
    // The board quiet: QUIET clocks since its last request went to the controller, long enough
    // for the controller to have finished it (a row change and the write or read).
    localparam int QUIET = 12;
    logic [3:0] quiet = 4'd0;

    wire ask_queue = q_any && mem_ready;
    wire ask_rom = !ask_queue && rom_want && mem_ready;
    // The rows open in the board's two banks, as its requests left them (none once a refresh
    // may have closed them), and a row change only MISS_GAP clocks after the last: so the
    // controller has at most one of the board's in hand, whatever the board asks.
    localparam int MISS_GAP = 9;
    logic [1:0]  open_v = 2'b00;
    logic [10:0] open_row [2];
    logic [3:0]  miss_wait = 4'd0;
    wire         b_bank = bhead.addr[10];
    wire         b_hit = open_v[b_bank] && open_row[b_bank] == bhead.addr[21:11];
    always_ff @(posedge mem_clk) begin
        if (taken && ask_board) quiet <= 4'd0;
        else if (quiet != 4'(QUIET)) quiet <= quiet + 4'd1;
        if (miss_wait != 4'd0) miss_wait <= miss_wait - 4'd1;
        if (taken && ask_board) begin
            open_v[b_bank] <= 1'b1;
            open_row[b_bank] <= bhead.addr[21:11];
            if (!b_hit) miss_wait <= 4'(MISS_GAP);
        end
        if (refresh_allow) open_v <= 2'b00;
    end
    wire ask_board = !ask_queue && !rom_want && mem_ready && bq_used != 3'd0 && !ram_soon && !ram_channel &&
                     (b_hit || (!ram_near && miss_wait == 4'd0)) && hole_left == 5'd0 && !owed_hold &&
                     !(ram_near && refresh_allow) &&
                     (bhead.we || b_held < 5'(BBD));
    assign req_valid = ask_queue || ask_rom || ask_board;
    assign req_write = ask_queue ? head.we : ask_board && bhead.we;
    assign req_addr = place(ask_queue ? head.hw + 26'(q_k) : ask_rom ? ROM + 26'(rom_at) : BOARD + 26'(bhead.addr));
    assign req_wdata = !ask_queue ? bhead.wdata : head.word ? head.wdata : {2{head.wdata[7:0]}};
    assign req_be = ask_queue ? (head.word ? 2'b11 : head.odd ? 2'b01 : 2'b10) : ask_rom ? 2'b11 : bhead.be;
    wire taken = req_valid && req_ready;

    // ---- Words back: the MCD212's go through a queue to the machine, one a
    // machine clock; the ROM's is kept.
    localparam int BD = 16;
    logic [15:0] back [BD];
    logic [4:0]  b_in = 5'd0, b_out = 5'd0;
    logic        give = 1'b0;
    logic [15:0] bback [BBD];
    logic [4:0]  bb_in = 5'd0, bb_out = 5'd0;
    initial begin brd_rvalid = 1'b0; brd_ready = 1'b0; end
    logic [15:0] given;
    assign ram_rvalid = give;
    assign ram_rdata = given;

    // The machine's ROM cycle as the memory side saw it on its fresh edge.
    wire rom_read = rom_cs && bus_req && !bus_we;
    wire rom_kept = rom_have && rom_kept_at == rom_addr[19:1];

    always_ff @(posedge mem_clk) begin
        if (taken) begin
            if (ask_queue) begin
                if (!head.we) begin
                    tags[t_in[3:0]] <= '{board: 1'b0, rom: 1'b0, word: head.word, odd: head.odd};
                    t_in <= t_in + 5'd1;
                end
                if (q_k + 3'd1 >= head.count) begin
                    q_k <= 3'd0;
                    q_out <= q_out + 4'd1;
                end else q_k <= q_k + 3'd1;
            end else if (ask_rom) begin
                tags[t_in[3:0]] <= '{board: 1'b0, rom: 1'b1, word: 1'b1, odd: 1'b0};
                t_in <= t_in + 5'd1;
                rom_want <= 1'b0;
                rom_coming <= 1'b1;
            end else begin
                if (!bhead.we) begin
                    tags[t_in[3:0]] <= '{board: 1'b1, rom: 1'b0, word: 1'b1, odd: 1'b0};
                    t_in <= t_in + 5'd1;
                end
                bq_out <= bq_out + 3'd1;
            end
        end
        if (rd_valid) begin
            tag_t t;
            t = tags[t_out[3:0]];
            t_out <= t_out + 5'd1;
            if (t.board) begin
                bback[bb_in[3:0]] <= rd_data;
                bb_in <= bb_in + 5'd1;
            end else if (t.rom) begin
                rom_coming <= 1'b0;
                rom_word <= rd_data;
                rom_kept_at <= rom_at;
                rom_have <= 1'b1;
            end else begin
                back[b_in[3:0]] <= t.word ? rd_data : {8'h00, t.odd ? rd_data[7:0] : rd_data[15:8]};
                b_in <= b_in + 5'd1;
            end
        end
        // The board's reads held: one more for each asked, one less for each given back.
        b_held <= b_held + 5'(taken && ask_board && !bhead.we) - 5'(fresh && bb_in != bb_out);
        if (fresh) begin
            // The board's word for the machine's next edge.
            brd_rvalid <= bb_in != bb_out;
            if (bb_in != bb_out) begin
                brd_rdata <= bback[bb_out[3:0]];
                bb_out <= bb_out + 5'd1;
            end
            // One word to the machine for its next edge.
            give <= b_in != b_out;
            if (b_in != b_out) begin
                given <= back[b_out[3:0]];
                b_out <= b_out + 5'd1;
            end
            // A ROM read not kept and not already coming, held while a
            // channel slot may be about to start: the controller takes
            // requests in order, and a ROM read changing row then would hold
            // the channel's words up.
            if (rom_read && !rom_kept && !rom_want && !rom_coming && !ram_soon) begin
                rom_want <= 1'b1;
                rom_at <= rom_addr[19:1];
            end
            // (once a channel slot is near, only with the board quiet: its requests could hold a
            // refresh back to the window's end, and one that late, with a row to change after it,
            // makes the slot late. With the controller idle, a refresh decided by the window's end
            // is done before the slot asks, as `ram_refresh` promises; no request of the board's
            // goes to the controller while a refresh is allowed there.)
            refresh_allow <= ram_refresh && (!ram_near || quiet == 4'(QUIET)) && !q_any && !rom_want && !rom_coming;
        end
        if (reset) rom_have <= 1'b0;       // loads come only in reset, so nothing kept outlives one
    end

    // What the machine is given changes only on fresh edges, so each path
    // to it has all but one memory clock of the machine's.
    always_ff @(posedge mem_clk) if (fresh) begin
        rom_ready <= rom_kept;
        rom_rdata <= bus_word ? rom_word : {8'h00, rom_addr[0] ? rom_word[7:0] : rom_word[15:8]};
    end
endmodule
