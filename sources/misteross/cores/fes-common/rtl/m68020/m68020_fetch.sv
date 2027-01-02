// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC020 and 68EC030: instruction cache and prefetch queue.
//
// The cache holds 64 long words, direct mapped, each with its own tag and valid
// bit. The tag has the address and FC2, so user and supervisor code are apart.
// The prefetch reads aligned long words ahead of the program into a queue of
// four words. A hit gives a long word every two clocks; a miss goes to the bus
// in the clock in which it is found.
//
// The queue is the pipe of the real part: a store to one of the words that are
// already in it, or in the cache, does not change what is executed.
//
// LINES = 1 is the cache of the 68030: 16 tags for four long words each, and burst
// fills. The rest of a line comes in on fill while filling is high.
module m68020_fetch #(parameter bit LINES = 1'b0) (
    input  logic        clk, rst, ce,
    input  logic        flush,
    input  logic [31:0] flush_pc,
    input  logic        flush_super,    // for the fetches after this clock
    input  logic [1:0]  take,           // words used in this clock, 0 to 2
    output logic [15:0] q0, q1,
    output logic [1:0]  qe,             // the word came with a bus error
    output logic [2:0]  qn,             // words in the queue
    output logic [31:0] pc,             // address of q0
    output logic [31:0] pc_next,        // and after the words that are taken now
    output logic        busy,           // on the bus
    // Cache control: enable and freeze stay, the clears last one clock.
    input  logic        enable, freeze, clear, clear_entry,
    input  logic [5:0]  entry,
    // Bus.
    output logic        req,
    output logic [31:0] addr,
    output logic [2:0]  fc,
    input  logic        avail, done, err,
    input  logic [31:0] data,
    // Bursts.
    input  logic        burst,          // allowed
    output logic        want_line,      // with req
    input  logic        inhibit,        // with done: not for the cache
    input  logic        filling, fill,
    input  logic [1:0]  fill_index
);
    logic [31:0] line [64];
    localparam int TAGS = LINES ? 16 : 64;
    logic [24:0] tag [TAGS];
    logic [63:0] valid;

    typedef enum logic [1:0] {F_IDLE, F_LOOK, F_BUS} state_t;
    state_t      state;
    logic        drop;                  // the queue was flushed since the bus cycle began
    logic        dropped;               // the cache was cleared since the bus cycle began
    logic        half;                  // the program enters at the second word
    logic        sup, bus_sup;
    logic [31:2] fa, bus_a;
    logic [15:0] q [4];
    logic [3:0]  e;

    wire [5:0]  ix  = fa[7:2];
    function automatic logic [$clog2(TAGS)-1:0] tx(input logic [5:0] i);
        return ($clog2(TAGS))'(LINES ? i >> 2 : i);
    endfunction
    wire        match = tag[tx(ix)] == {sup, fa[31:8]};
    wire        hit = enable && valid[ix] && match && !(LINES && filling);
    assign want_line = LINES && enable && !freeze && burst && (!match || valid[{ix[5:2], 2'b00} +: 4] == 0);
    wire [2:0]  after = qn - {1'b0, take};
    assign pc_next = pc + {29'd0, take, 1'b0};
    wire        room = after <= 3'd2;
    assign {q0, q1} = {q[0], q[1]};
    assign qe = e[1:0];
    assign busy = state == F_BUS || (state == F_LOOK && !hit);
    assign req  = state == F_LOOK && !hit && !flush && !(LINES && filling);
    assign addr = {fa, 2'b00};
    assign fc   = {sup, 2'b10};

    // Everything goes into the cache through one port, or it would not fit a memory block.
    wire        first  = state == F_BUS && done && !err && !(LINES && inhibit);
    wire        put    = (first || (LINES && fill)) && enable && !freeze && !(LINES && dropped);
    wire [5:0]  put_ix = {bus_a[7:4], first ? bus_a[3:2] : fill_index};
    always_ff @(posedge clk)
        if (ce && !rst && put) begin
            line[put_ix] <= data;
            if (first) tag[tx(put_ix)] <= {bus_sup, bus_a[31:8]};
        end

    logic        push, push_err;
    logic [31:0] word;
    always_comb begin
        push = 1'b0; push_err = 1'b0; word = line[ix];
        if (state == F_LOOK && hit) push = 1'b1;
        else if (state == F_BUS && done && !drop) begin push = 1'b1; word = data; push_err = err; end
    end

    always_ff @(posedge clk)
        if (rst) begin
            state <= F_IDLE; {drop, dropped, half, sup, bus_sup} <= '0; {fa, bus_a} <= '0; valid <= '0;
            qn <= '0; e <= '0; pc <= '0;
            for (int i = 0; i < 4; i++) q[i] <= '0;
        end else if (ce) begin
            pc <= pc_next;
            for (int i = 0; i < 4; i++)
                if (i + int'(take) < 4) begin q[i] <= q[i + int'(take)]; e[i] <= e[i + int'(take)]; end
            qn <= after;
            if (push) begin
                if (half) begin q[after[1:0]] <= word[15:0]; e[after[1:0]] <= push_err; end
                else begin
                    q[after[1:0]] <= word[31:16]; e[after[1:0]] <= push_err;
                    q[after[1:0] + 2'd1] <= word[15:0]; e[after[1:0] + 2'd1] <= push_err;
                end
                qn <= after + (half ? 3'd1 : 3'd2);
                half <= 1'b0; fa <= fa + 30'd1;
            end
            case (state)
                F_IDLE: if (room) state <= F_LOOK;
                F_LOOK:
                    if (hit) state <= F_IDLE;
                    else if (avail && !(LINES && filling)) begin state <= F_BUS; bus_a <= fa; bus_sup <= sup; {drop, dropped} <= '0; end
                default: if (done) begin
                    state <= drop || after == 3'd0 ? F_LOOK : F_IDLE;
                end
            endcase
            if (LINES && state == F_BUS && done && (err || (enable && !freeze && !inhibit && tag[tx(bus_a[7:2])] != {bus_sup, bus_a[31:8]})))
                valid[{bus_a[7:4], 2'b00} +: 4] <= '0;
            if (put) valid[put_ix] <= 1'b1;
            if (LINES && (clear || clear_entry)) dropped <= 1'b1;
            if (clear) valid <= '0;
            else if (clear_entry) valid[entry] <= 1'b0;
            if (flush) begin
                qn <= '0; pc <= flush_pc; fa <= flush_pc[31:2]; half <= flush_pc[1]; sup <= flush_super;
                // A bus cycle that has begun runs to its end and still fills the cache.
                if (state == F_BUS && !done) drop <= 1'b1; else state <= F_LOOK;
            end
        end
endmodule
