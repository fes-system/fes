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
// and in the SDRAM: the ROM alone in chip 1, so a ROM read never closes a
// row the channels are reading; the DRAM in chip 0, 1024 halfwords to a
// row, the MCD212 bank in the SDRAM bank's high bit, and in its low bit row
// bit 0 crossed with row bit 7. Next rows are then in different banks, as
// are two places 256K bytes apart (two planes, or two channels' control
// programs, in one MCD212 bank). A DRAM row of the MCD212 (512 or 1024
// words, table 4-2) is always within one SDRAM row, so a channel's burst is
// a run of column commands.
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
// The load port, used while the machine is held: `load_valid` with a
// halfword of the ROM, taken on a machine clock with `load_ready`. `queue_full` is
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

    // The ROM: the MCD212's select and the processor's cycle.
    input  logic        rom_cs,
    input  logic [19:0] rom_addr,
    input  logic        bus_req, bus_we, bus_word,
    output logic [15:0] rom_rdata,
    output logic        rom_ready,

    // Loading the ROM.
    input  logic        load_valid,
    input  logic [18:0] load_addr,         // halfwords
    input  logic [15:0] load_data,
    output logic        load_ready,

    output logic        queue_full,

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
    output logic        refresh_allow
);
    localparam logic [25:0] BANK2 = 26'h100000, ROM = 26'h200000;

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
    logic      load_room = 1'b0;           // held from one fresh edge to the next, so room for this and the next

    assign ram_ack = ram_req;
    assign load_ready = load_room && !ram_req;
    always_ff @(posedge mem_clk) if (fresh) begin
        if (ram_req || (load_valid && load_ready)) begin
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
                e.hw = ROM + 26'(load_addr);
                e.odd = 1'b0;
                e.count = 3'd1;
                e.wdata = load_data;
            end
            queue[q_in[2:0]] <= e;
            q_in <= q_in + 4'd1;
        end
        load_room <= q_used < 4'(QD - 2);
        if (reset) queue_full <= 1'b0;
        else if (ram_req && !q_room) queue_full <= 1'b1;
    end

    // A halfword's place in the SDRAM.
    function automatic logic [25:0] place(input logic [25:0] hw);
        if (hw >= ROM) place = {1'b1, 6'd0, hw[18:0]};
        else place = {1'b0, 3'd0, hw[19:10], hw[20], hw[10] ^ hw[17], hw[9:0]};
    endfunction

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
    typedef struct packed { logic rom, word, odd; } tag_t;
    localparam int TD = 16;
    tag_t tags [TD];
    logic [4:0] t_in = 5'd0, t_out = 5'd0;

    wire ask_queue = q_any && mem_ready;
    wire ask_rom = !ask_queue && rom_want && mem_ready;
    assign req_valid = ask_queue || ask_rom;
    assign req_write = ask_queue && head.we;
    assign req_addr = place(ask_queue ? head.hw + 26'(q_k) : ROM + 26'(rom_at));
    assign req_wdata = head.word ? head.wdata : {2{head.wdata[7:0]}};
    assign req_be = !ask_queue || head.word ? 2'b11 : head.odd ? 2'b01 : 2'b10;
    wire taken = req_valid && req_ready;

    // ---- Words back: the MCD212's go through a queue to the machine, one a
    // machine clock; the ROM's is kept.
    localparam int BD = 16;
    logic [15:0] back [BD];
    logic [4:0]  b_in = 5'd0, b_out = 5'd0;
    logic        give = 1'b0;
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
                    tags[t_in[3:0]] <= '{rom: 1'b0, word: head.word, odd: head.odd};
                    t_in <= t_in + 5'd1;
                end
                if (q_k + 3'd1 >= head.count) begin
                    q_k <= 3'd0;
                    q_out <= q_out + 4'd1;
                end else q_k <= q_k + 3'd1;
            end else begin
                tags[t_in[3:0]] <= '{rom: 1'b1, word: 1'b1, odd: 1'b0};
                t_in <= t_in + 5'd1;
                rom_want <= 1'b0;
                rom_coming <= 1'b1;
            end
        end
        if (rd_valid) begin
            tag_t t;
            t = tags[t_out[3:0]];
            t_out <= t_out + 5'd1;
            if (t.rom) begin
                rom_coming <= 1'b0;
                rom_word <= rd_data;
                rom_kept_at <= rom_at;
                rom_have <= 1'b1;
            end else begin
                back[b_in[3:0]] <= t.word ? rd_data : {8'h00, t.odd ? rd_data[7:0] : rd_data[15:8]};
                b_in <= b_in + 5'd1;
            end
        end
        if (fresh) begin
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
            refresh_allow <= ram_refresh && !q_any && !rom_want && !rom_coming;
        end
        if (reset) rom_have <= 1'b0;       // loads come only in reset, so nothing kept outlives one
    end

    assign rom_rdata = bus_word ? rom_word : {8'h00, rom_addr[0] ? rom_word[7:0] : rom_word[15:8]};
    assign rom_ready = rom_kept;
endmodule
