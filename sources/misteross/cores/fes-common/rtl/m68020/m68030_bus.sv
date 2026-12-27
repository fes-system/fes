// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC030: bus controller and data cache.
//
// It takes the place of m68020_bus and looks the same to the processor. It adds:
//  - synchronous cycles: STERM ends a cycle after two clocks, S0 to S3;
//  - burst cycles: up to three more long words, one a clock, for either cache;
//  - the data cache: 16 lines of four long words, direct mapped, written through.
//
// The cache is looked up in the first clock of a read, while the address is
// already on the pins. A hit keeps AS high, and the cycle ends there. So a hit
// takes one clock and a miss loses none. A read that has to wait for the bus is
// looked up too, and does not need the bus if it hits.
//
// A read is worked off one cache entry (long word) at a time. A miss fetches the
// whole entry: from a narrow port the bytes that nobody asked for come last.
//
// With MMU = 1 the address is logical, up to the pins, and so are the addresses in both
// caches. m68030_mmu translates it in the clock before AS falls. A hit in the data cache
// needs no translation. After a miss the cycle waits in B_WALK for the table search.
module m68030_bus
    import m68020_pkg::*;
#(
    parameter bit MMU = 1'b0
) (
    input  logic        clk, rst, clk_en_p, clk_en_n,
    // Execution unit. Taken at a clk_en_p with avail high.
    input  logic        req, we, lock,
    input  logic        iack,           // AVEC counts as an answer
    input  logic [31:0] addr,
    input  logic [2:0]  nbytes,         // 1 to 4
    input  logic [31:0] wdata,          // right aligned
    input  logic [31:0] part,           // bytes that a read has already, right aligned
    input  logic [2:0]  fc,
    output logic        avail,
    input  logic        keep_going,     // also after a write that failed; otherwise nothing follows it
    output logic        done, err,      // a read ends at this clk_en_p
    output logic        extra,          // the read runs longer than two clocks
    output logic [31:0] rdata,          // right aligned
    output logic        autovec,        // AVEC ended the last cycle
    output logic        writing,        // a write is still on its way
    output logic [31:0] now_addr,       // the cycle that ends with done: its address and the bytes that were left
    output logic [2:0]  now_left,
    output logic [31:0] now_part,       // and those that it had read
    output logic        wr_fault,
    input  logic        wr_fault_clear,
    output logic [31:0] f_addr, f_data,
    output logic [2:0]  f_fc, f_left,
    // A read that waits for the bus. With look_hit it ends at this clk_en_p, with its data in rdata.
    input  logic        look,
    input  logic [31:0] look_addr,
    input  logic [2:0]  look_left, look_fc,
    output logic        look_hit,
    // Data cache control. The clears last one clock.
    input  logic        d_enable, d_freeze, d_burst, d_allocate, d_clear, d_clear_entry,
    input  logic [5:0]  d_entry,
    // Access control registers, and whether they keep the cycle on the pins out of the caches.
    input  ac_t         ac0, ac1,
    output logic        ciout_n,
    // MMU. With probe the request is PTEST, PLOAD or PFLUSH, not a bus cycle.
    input  logic [31:0] tc,
    input  logic [63:0] crp, srp,
    input  logic        flush,
    input  logic        probe, probe_wr,
    input  mmuop_t      probe_op,
    input  logic [2:0]  probe_level, probe_mask,
    output logic        mmu_busy,       // its registers must not change
    output logic [15:0] mmu_status,
    output logic [31:0] mmu_last,
    // Prefetch: always one aligned long word, and the rest of its line if if_burst is set.
    input  logic        if_req, if_burst,
    input  logic [31:0] if_addr,
    input  logic [2:0]  if_fc,
    output logic        if_avail, if_done, if_err,
    output logic        if_inhibit,     // not for the cache
    output logic        if_filling,     // the rest of the line is on its way
    output logic        if_fill,        // one more long word of it, in if_data
    output logic [1:0]  if_index,
    output logic [31:0] if_data,
    // Pins.
    output logic [31:0] pin_a,
    output logic [2:0]  pin_fc,
    output logic [1:0]  pin_siz,
    output logic        pin_as_n, pin_ds_n, pin_rw, pin_rmc_n, cbreq_n,
    output logic [31:0] pin_d,
    output logic        pin_oe, bus_oe,
    input  logic [31:0] d_in,
    input  logic [1:0]  dsack_n,
    input  logic        sterm_n, cback_n, ciin_n,
    input  logic        berr_n, halt_n, br_n, avec_n,
    output logic        bg_n
);
    // B_SYNC: STERM was there, its data comes. B_NEXT: a burst waits for the next STERM.
    typedef enum logic [2:0] {B_IDLE, B_ADDR, B_WAIT, B_DATA, B_SYNC, B_NEXT, B_WALK} state_t;
    state_t      state;
    logic [31:0] a;
    logic [2:0]  afc;
    logic [1:0]  siz;
    logic        as_n, ds_n, rw, rmc_n, d_oe;
    logic [31:0] d_out;
    logic        is_if, is_we, is_iack, is_lock, fault, retry, hold_lock, granted;
    logic [2:0]  left;                  // bytes to go
    logic [31:0] w, acc, din_q;
    logic [1:0]  ack_q;
    logic [2:0]  clocks;
    logic        hit_q;                 // the cache had it, and AS stayed high
    logic        ciin_q, cback_q;
    // The cache entry that is being fetched.
    logic        filler;                // the operand has its bytes; these are for the cache only
    logic        no_fill;               // CIIN came with one of its cycles
    logic [31:0] fbuf;
    logic [3:0]  fmask;
    // The rest of a burst, after the first long word.
    logic        asked, tail, tail_fill;
    logic [1:0]  beat;
    logic [2:0]  rest;                  // bytes of the operand that the next entry has
    logic        dropped;               // the cache was cleared since the cycle began
    // Translation of a, while the state is B_ADDR.
    logic        fresh;                 // this is the request's first cycle
    logic        is_probe, tt, inhibit, x_ci, x_miss, x_fault, x_done;
    logic        miss_q, stop_q;        // what became of it: a table search, or a fault
    logic        ci_q;
    logic [31:0] pa, pa_q;

    // The data cache. -----------------------------------------------------------------
    logic [63:0] valid;
    logic        cw_2;
    wire  [1:0]  cw = {cw_2, state == B_ADDR && fresh && is_we && d_enable && afc != 3'd7};
                                        // a write that has just begun: its first and its second entry
    logic        cw_page;               // the second one is in another page, which may not be for writing

    logic [29:0] after;                 // the long word after this one; follows a by one clk
    always_ff @(posedge clk) after <= a[31:2] + 30'd1;
    logic [29:0] ix;                    // the long word that is looked up
    logic [2:0]  ix_fc;
    logic [31:0] line;
    always_comb begin
        ix = cw[1] ? after : a[31:2]; ix_fc = afc;
        if (cw == 0 && look) begin ix = look_addr[31:2]; ix_fc = look_fc; end
    end
    logic [26:0] tag;
    wire match   = tag == {ix_fc, ix[29:6]};
    wire present = match && valid[ix[5:0]];
    wire empty   = valid[{ix[5:2], 2'b00} +: 4] == 0;
    assign look_hit = look && cw == 0 && !tail && d_enable && look_fc != 3'd7 && present &&
                      {1'b0, look_addr[1:0]} + look_left <= 3'd4;

    // A PMOVE can change the registers while a prefetch is on the bus. Its cycle keeps what it began with.
    logic inhibit_q;
    wire is_wr = is_probe ? probe_wr : is_we;
    wire in0   = ac_match(ac0, a[31:24], afc, !is_wr, is_lock), in1 = ac_match(ac1, a[31:24], afc, !is_wr, is_lock);
    assign tt      = in0 || in1;
    assign inhibit = state != B_ADDR ? inhibit_q : (ac0.ci && in0) || (ac1.ci && in1) || x_ci;
    always_ff @(posedge clk) if (clk_en_n) inhibit_q <= inhibit;
    assign ciout_n = !(inhibit && state != B_IDLE && state != B_WALK);

    generate if (MMU) begin : g_mmu
        logic [31:0] w_a;
        logic [1:0]  w_siz;
        logic [7:0]  w_d;
        logic        w_as_n, w_ds_n, w_rw;
        m68030_mmu mmu (.clk, .rst, .ce(clk_en_p), .clk_en_n, .tc, .crp, .srp, .flush,
            .la(a), .fc(afc), .wr(is_wr || is_lock), .tt, .use_it(state == B_ADDR && !is_probe), .pa, .ci(x_ci), .miss(x_miss), .fault(x_fault),
            .start(state == B_ADDR && miss_q), .probe(is_probe), .op(probe_op), .level(probe_level), .fcmask(probe_mask),
            .busy(mmu_busy), .done(x_done), .status(mmu_status), .last(mmu_last),
            .w_a, .w_as_n, .w_ds_n, .w_rw, .w_siz, .w_d, .d_in, .dsack_n, .sterm_n, .berr_n, .halt_n);
        always_ff @(posedge clk) if (clk_en_n && state == B_ADDR) pa_q <= pa;
        wire walk = state == B_WALK;
        assign pin_a     = walk ? w_a : state == B_ADDR ? pa : pa_q;
        assign pin_fc    = walk ? 3'd5 : afc;
        assign pin_siz   = walk ? w_siz : siz;
        assign pin_as_n  = as_n && w_as_n;
        assign pin_ds_n  = ds_n && w_ds_n;
        assign pin_rw    = walk ? w_rw : rw;
        assign pin_rmc_n = rmc_n && !walk;
        assign pin_d     = walk ? {4{w_d}} : d_out;
        assign pin_oe    = d_oe || !w_rw;
    end else begin : g_no_mmu
        assign {x_ci, x_miss, x_fault, x_done, mmu_busy, mmu_status, mmu_last, pa, pa_q} = '0;
        assign {pin_a, pin_fc, pin_siz, pin_as_n, pin_ds_n, pin_rw, pin_rmc_n, pin_d, pin_oe} = {a, afc, siz, as_n, ds_n, rw, rmc_n, d_out, d_oe};
    end endgenerate

    wire cached  = d_enable && !is_if && !is_we && !is_probe && afc != 3'd7;       // a read that the cache takes part in
    wire hit     = cached && !is_lock && !filler && fmask == 0 && present;
    wire want    = !inhibit && (is_if ? asked : cached && !d_freeze && d_burst && !is_lock && !filler && fmask == 0 &&
                   (!match || empty) && {1'b0, a[3:0]} + {2'd0, left} <= 5'd16);

    // Bytes that this cycle moved, from the port's width and the address. -------------
    wire from_cache = state == B_ADDR;
    wire [1:0] port = state == B_DATA ? ack_q : 2'b00;
    logic [2:0]  room, moved;
    logic [31:0] src, aligned, merged, fbuf_n;
    logic [3:0]  lanes;
    always_comb begin
        case (port)
            2'b00:   begin room = 3'd4 - {1'b0, a[1:0]}; lanes = 4'b1111; end
            2'b01:   begin room = 3'd2 - {2'b00, a[0]}; lanes = a[1] ? 4'b0011 : 4'b1100; end     // 16 bits: DSACK1 only
            default: begin room = 3'd1; lanes = 4'b1000 >> a[1:0]; end
        endcase
        if (is_if && !tail) lanes &= 4'b1111 >> a[1:0];           // a port need not repeat what it gave before
        moved = filler ? 3'd0 : left < room ? left : room;
        src = look || from_cache ? line : din_q;
        // The bytes of an entry come in at the top of a narrow port.
        for (int i = 0; i < 4; i++)
            fbuf_n[8 * i +: 8] = !lanes[i] ? fbuf[8 * i +: 8] : port == 2'b00 ? din_q[8 * i +: 8] :
                                 port == 2'b01 ? din_q[16 + 8 * (i % 2) +: 8] : din_q[31:24];
    end
    // A read's bytes come in from the lanes of the port.
    wire [1:0] shift = look ? look_addr[1:0] : port == 2'b00 ? a[1:0] : port == 2'b01 ? {1'b0, a[0]} : 2'd0;
    wire [2:0] count = look ? look_left : moved;
    wire [31:0] have = look ? part : acc;
    always_comb begin
        aligned = src << {shift, 3'b000};
        case (count)
            3'd0:    merged = have;
            3'd1:    merged = {have[23:0], aligned[31:24]};
            3'd2:    merged = {have[15:0], aligned[31:16]};
            3'd3:    merged = {have[7:0], aligned[31:8]};
            default: merged = aligned;
        endcase
    end

    // The end of a cycle, and what follows. -------------------------------------------
    wire ends = clk_en_p && !tail && ((state == B_ADDR && (hit_q || stop_q)) || state == B_DATA || state == B_SYNC || (is_probe && x_done));
    wire [2:0] left_n   = left - moved;
    wire       entry    = filler || left_n == 0 || {1'b0, a[1:0]} + moved == 3'd4;     // the operand is through with this entry
    wire [3:0] fmask_n  = fmask | lanes;
    wire       filling  = cached && !inhibit && !from_cache && (!d_freeze || present) && !no_fill && !ciin_q && !fault;
    wire       more     = filling && fmask_n != '1 && entry;
    wire       fill     = ends && !retry && filling && fmask_n == '1;
    wire       bad      = fault && !filler;               // nobody asked for the others
    wire       last     = bad || (left_n == 0 && entry && !more);
    wire       finish   = ends && last && !retry;
    wire       to_burst = state == B_SYNC && !tail && asked && cback_q && !ciin_q && !fault && !retry;
    wire       tail_beat = tail && state == B_SYNC && clk_en_p;
    wire       tail_last = (tail_beat && (beat == 2'd3 || !cback_q || ciin_q || fault)) || (tail && state == B_NEXT && fault && clk_en_p);
    wire [1:0] beat_ix  = a[3:2] + beat;

    // The next cycle may follow at once, unless HALT or another master is in the way.
    wire over = (finish && !to_burst) || (tail_last && rest == 0);
    wire open = (state == B_IDLE || over) && halt_n && !granted && (br_n || hold_lock);
    assign avail    = open && (keep_going || !(wr_fault || (over && !tail && fault && is_we)));
    assign if_avail = open && !req && !hold_lock;
    assign done     = finish && !is_if && !is_we;
    assign err      = bad;
    assign now_addr = a;
    assign now_left = left;
    assign now_part = acc;
    assign if_done  = finish && is_if;
    assign if_err   = fault;
    assign if_inhibit = ciin_q || inhibit;
    assign if_filling = tail && is_if;
    assign if_fill  = tail_beat && is_if && !fault && !ciin_q;
    assign if_index = beat_ix;
    assign if_data  = fbuf_n;
    assign rdata    = merged;
    assign extra    = clocks > 3'd2;
    assign writing  = state != B_IDLE && is_we && !(finish && !fault);    // then wr_fault takes over
    assign bg_n     = !granted;
    assign bus_oe   = !granted;
    wire [2:0] missing = 3'd4 - {2'd0, fmask[0]} - {2'd0, fmask[1]} - {2'd0, fmask[2]} - {2'd0, fmask[3]};
    assign siz      = filler ? missing[1:0] : left[1:0];                  // 4 bytes: 00

    // Write data on the lanes: every port width finds its bytes.
    logic [31:0] lj;                                    // left aligned
    always_comb begin
        case (left)
            3'd1:    lj = {4{w[7:0]}};
            3'd2:    lj = {2{w[15:0]}};
            3'd3:    lj = {w[23:0], w[7:0]};
            default: lj = w;
        endcase
        case (a[1:0])
            2'd0:    d_out = lj;
            2'd1:    d_out = {lj[31:24], lj[31:8]};
            2'd2:    d_out = {2{lj[31:16]}};
            default: d_out = {4{lj[31:24]}};
        endcase
    end

    // Writes to the cache. A write's first two clocks have its whole operand in a, w and left. ---------
    wire [2:0]   second = {1'b0, a[1:0]} + left - 3'd4;  // bytes in the second entry, if positive
    wire         crosses = {1'b0, a[1:0]} + {1'b0, left[1:0]} > 3'd4 || (left[2] && a[1:0] != 0);
    wire         whole = left[2] && a[1:0] == 0;
    logic [3:0]  put;                                   // lanes, 3 is the first byte
    logic [31:0] put_data;
    logic        put_new;                               // the entry becomes valid
    logic [5:0]  put_ix;
    always_comb begin
        put = '0; put_new = 1'b0; put_ix = ix[5:0]; put_data = d_out;
        if (cw != 0) begin
            if (cw[0]) put = (4'b1111 >> a[1:0]) & ~(crosses || left[2] ? 4'b0000 : 4'b1111 >> ({1'b0, a[1:0]} + left));
            else begin
                put = ~(4'b1111 >> second[1:0]);
                put_data = second[1:0] == 2'd1 ? {w[7:0], 24'd0} : second[1:0] == 2'd2 ? {w[15:0], 16'd0} : {w[23:0], 8'd0};
            end
            if (miss_q || stop_q || (cw[1] && cw_page)) put = '0;
            else if (!present) begin
                put_new = whole && d_allocate && !d_freeze && !inhibit_q;
                if (!put_new) put = '0;
            end
        end else if (fill && !dropped) begin put = '1; put_new = 1'b1; put_data = fbuf_n; end
        else if (tail_beat && tail_fill && !dropped && !fault && !ciin_q) begin
            put = '1; put_new = 1'b1; put_data = din_q; put_ix = {a[7:4], beat_ix};
        end
    end
    m68030_ram #(.WORDS(64), .WIDTH(8)) cells [3:0]
        (.clk, .we({4{clk_en_p}} & put), .wa(put_ix), .ra(ix[5:0]), .d(put_data), .q(line));
    m68030_ram #(.WORDS(16), .WIDTH(27)) tags
        (.clk, .we(clk_en_p && put_new && !tail), .wa(ix[5:2]), .ra(ix[5:2]), .d({ix_fc, ix[29:6]}), .q(tag));
    always_ff @(posedge clk)
        if (rst) valid <= '0;
        else if (clk_en_p) begin
            if (put_new && !tail && !match) valid[{ix[5:2], 2'b00} +: 4] <= '0;
            if (put_new) valid[put_ix] <= 1'b1;
            if (cw != 0 && !miss_q && !present && !put_new && d_allocate && !d_freeze) valid[ix[5:0]] <= 1'b0;
            if (cw[1] && cw_page && present) valid[ix[5:0]] <= 1'b0;
            if (finish && bad && cached) valid[{ix[5:2], 2'b00} +: 4] <= '0;
            if (d_clear) valid <= '0;
            else if (d_clear_entry) valid[d_entry] <= 1'b0;
        end

    always_ff @(posedge clk)
        if (rst) begin
            state <= B_IDLE; {is_if, is_we, is_iack, is_lock, fault, retry, hold_lock, granted, wr_fault, autovec} <= '0;
            left <= '0; w <= '0; acc <= '0; din_q <= '0; ack_q <= '1; clocks <= '0;
            a <= '0; afc <= '0; f_addr <= '0; f_data <= '0; f_fc <= '0; f_left <= '0;
            {as_n, ds_n, rw, rmc_n, cbreq_n} <= '1; d_oe <= 1'b0;
            {hit_q, ciin_q, cback_q, filler, no_fill, asked, tail, tail_fill, dropped} <= '0;
            fbuf <= '0; fmask <= '0; beat <= '0; rest <= '0; {cw_2, cw_page, fresh, is_probe, miss_q, stop_q} <= '0;
        end else begin
            if (wr_fault_clear && clk_en_p) wr_fault <= 1'b0;
            if (clk_en_n) begin
                case (state)
                    B_ADDR: begin                                                          // S1
                        hit_q <= hit;
                        miss_q <= is_probe || (x_miss && !hit); stop_q <= x_fault && !hit && !is_probe;
                        if (x_fault && !hit && !is_probe) fault <= 1'b1;
                        else if (!hit && !x_miss && !is_probe) begin
                            as_n <= 1'b0; ds_n <= is_we; d_oe <= is_we; asked <= want; cbreq_n <= !want;
                        end
                    end
                    B_WAIT: begin                                                          // S2, no STERM
                        ds_n <= 1'b0;
                        ack_q <= is_iack && !avec_n ? 2'b10 : dsack_n;
                        autovec <= is_iack && !avec_n;
                        fault <= !berr_n && halt_n; retry <= !berr_n && !halt_n;
                    end
                    B_DATA: begin                                                          // S4
                        {as_n, ds_n, cbreq_n} <= '1; din_q <= d_in;
                        if (!berr_n) begin fault <= halt_n; retry <= !halt_n; end
                    end
                    B_SYNC: begin                                                          // S2, with STERM
                        din_q <= d_in;
                        if (!berr_n) begin fault <= halt_n || tail; retry <= !halt_n && !tail; end
                        if (!asked || !cback_q || ciin_q || beat == 2'd3 || !berr_n) {as_n, ds_n, cbreq_n} <= '1;
                        if (beat == 2'd2) cbreq_n <= 1'b1;                                 // the fourth is the last
                    end
                    B_NEXT: if (!berr_n) begin fault <= 1'b1; {as_n, ds_n, cbreq_n} <= '1; end
                    default: ;
                endcase
            end
            if (clk_en_p) begin
                if (clocks != '1) clocks <= clocks + 3'd1;
                granted <= !br_n && (granted || state == B_IDLE) && !hold_lock;
                cw_2 <= cw[0] && crosses && !miss_q && !stop_q;
                cw_page <= MMU && tc[31] && a[7:2] == '1;
                if (state == B_ADDR && !miss_q) fresh <= 1'b0;
                if (d_clear || d_clear_entry) dropped <= 1'b1;
                case (state)
                    B_ADDR: if (miss_q) begin state <= B_WALK; miss_q <= 1'b0; end else if (!hit_q && !stop_q) state <= sterm_n ? B_WAIT : B_SYNC;
                    B_WALK: if (x_done && !is_probe) state <= B_ADDR;
                    B_WAIT: if (ack_q != 2'b11 || fault || retry) state <= B_DATA; else if (!sterm_n) state <= B_SYNC;
                    B_NEXT: if (!sterm_n) state <= B_SYNC;
                    default: ;
                endcase
                if (state inside {B_ADDR, B_WAIT, B_SYNC, B_NEXT}) begin cback_q <= !cback_n; ciin_q <= !ciin_n; end
                if (ends) begin
                    state <= B_IDLE; d_oe <= 1'b0; ack_q <= 2'b11; {hit_q, stop_q} <= '0;
                    if (retry) begin                          // the same cycle again
                        if (berr_n && halt_n) begin state <= B_ADDR; retry <= 1'b0; end
                        else state <= B_DATA;
                    end else if (to_burst) begin
                        state <= sterm_n ? B_NEXT : B_SYNC;
                        tail <= 1'b1; tail_fill <= fill; beat <= 2'd1; rest <= left_n; acc <= merged;
                    end else if (!last) begin
                        state <= B_ADDR; fault <= 1'b0; left <= left_n; acc <= merged;
                        no_fill <= !filling; fbuf <= fbuf_n; fmask <= fmask_n;
                        if (!entry) a <= a + {29'd0, moved};
                        else if (more) begin                  // the bytes before the operand, or after it
                            filler <= 1'b1; a[1:0] <= port == 2'b01 ? {!a[1], 1'b0} : a[1:0] + 2'd1;
                        end else begin
                            a <= {after, 2'b00}; filler <= 1'b0; no_fill <= 1'b0; fmask <= '0;
                        end
                    end else if (fault && is_we) begin
                        wr_fault <= 1'b1; f_addr <= a; f_data <= w; f_fc <= afc; f_left <= left;
                    end
                end
                if (tail_beat) begin beat <= beat + 2'd1; state <= sterm_n ? B_NEXT : B_SYNC; end
                if (tail_last) begin
                    tail <= 1'b0; state <= B_IDLE; beat <= '0; fault <= 1'b0;
                    if (rest != 0) begin state <= B_ADDR; a <= {after, 2'b00}; left <= rest; end
                end
                if (open && (req ? avail : if_req && !hold_lock)) begin
                    state <= B_ADDR; fresh <= 1'b1; is_probe <= MMU && req && probe; is_if <= !req; is_we <= req && we; is_iack <= req && iack; is_lock <= req && lock;
                    fault <= 1'b0; clocks <= 3'd1;
                    {filler, no_fill, dropped} <= '0; fmask <= '0; asked <= !req && if_burst;
                    a <= req ? addr : if_addr; left <= req ? nbytes : 3'd4; w <= wdata; acc <= part;
                    afc <= req ? fc : if_fc; rw <= !(req && we);
                    rmc_n <= !(req && lock);
                end else if (open && !hold_lock) begin rmc_n <= 1'b1; rw <= 1'b1; end
                // Between the read and the write of a locked pair nobody else gets in.
                hold_lock <= lock && (hold_lock || (avail && req));
            end
        end
endmodule
