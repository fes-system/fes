// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68030: address translation cache and table search.
//
// The bus controller shows the address of every cycle here, in the clock before AS falls.
// The cache answers at once: a physical address, a fault, or a miss. After a miss the
// bus controller starts a table search, waits until it is done, and shows the address
// again. A search that failed leaves an entry that faults, as the real part does.
//
// PTEST, PLOAD and PFLUSH come the same way, as a cycle with probe set. So they never
// meet a search or a write that is still on its way.
//
// The search has the pins to itself. It reads descriptors a long word at a time from a
// port of any width. To set U and M it writes one byte, the one that holds both.
module m68030_mmu
    import m68020_pkg::*;
(
    input  logic        clk, rst, ce, clk_en_n,
    // Registers of the execution unit; they do not change during a search, except in its first clock.
    input  logic [31:0] tc,
    input  logic [63:0] crp, srp,
    input  logic        flush,          // all entries
    // Lookup, without a clock.
    input  logic [31:0] la,
    input  logic [2:0]  fc,
    input  logic        wr,             // a write, or part of a locked pair
    input  logic        tt,             // a transparent translation register has the address
    input  logic        use_it,         // the cycle takes the answer
    output logic [31:0] pa,
    output logic        ci, miss, fault,
    // Search, or the work of an instruction. la, fc and wr stay until done.
    input  logic        start,
    input  logic        probe,
    input  mmuop_t      op,
    input  logic [2:0]  level, fcmask,
    output logic        busy, done,
    output logic [15:0] status,         // of PTEST
    output logic [31:0] last,           // address of the last descriptor
    // Pins, during a search.
    output logic [31:0] w_a,
    output logic        w_as_n, w_ds_n, w_rw,
    output logic [1:0]  w_siz,
    output logic [7:0]  w_d,            // for every lane
    input  logic [31:0] d_in,
    input  logic [1:0]  dsack_n,
    input  logic        sterm_n, berr_n, halt_n
);
    localparam int N = 22;
    typedef struct packed {
        logic [2:0]  fc;
        logic [23:0] la, pa;
        logic        b, ci, wp, m;
    } entry_t;
    entry_t        e [N];
    logic [N-1:0]  valid, old;          // old: used since the others were cleared

    wire [3:0] ps = tc[23:20];
    logic [23:0] pmask;                 // address bits above the page
    always_comb for (int i = 0; i < 24; i++) pmask[i] = i >= 7 || 4'(i + 8) >= ps;

    // Lookup. ---------------------------------------------------------------------------
    logic [N-1:0] same, here;
    logic [23:0]  frame;
    logic         e_b, e_ci, e_wp, e_m;
    always_comb begin
        frame = '0; {e_b, e_ci, e_wp, e_m} = '0;
        for (int i = 0; i < N; i++) begin
            same[i] = ((e[i].la ^ la[31:8]) & pmask) == 0;
            here[i] = valid[i] && same[i] && e[i].fc == fc;
            frame |= e[i].pa & {24{here[i]}};
            {e_b, e_ci, e_wp, e_m} |= {e[i].b, e[i].ci, e[i].wp, e[i].m} & {4{here[i]}};
        end
    end
    wire hit   = here != 0;
    wire on    = tc[31] && !tt && fc != 3'd7;
    assign pa    = on ? {(frame & pmask) | (la[31:8] & ~pmask), la[7:0]} : la;
    assign ci    = on && e_ci;
    assign fault = on && hit && (e_b || (wr && e_wp));
    assign miss  = on && (!hit || (wr && !e_m && !e_wp && !e_b));

    logic [N-1:0] used;
    always_ff @(posedge clk) if (clk_en_n) used <= use_it && on ? here : '0;

    // The entry that makes room: the one with this address, or a free one, or one that was not used lately.
    logic [N-1:0] room, victim;
    always_comb begin
        room = here != 0 ? here : &valid ? ~old : ~valid;
        room = room & (~room + 1'b1);
    end

    // Search. ------------------------------------------------------------------------------
    typedef enum logic [2:0] {T_IDLE, T_ROOT, T_SHIFT, T_ADDR, T_READ, T_EVAL, T_MARK, T_LOAD} state_t;
    state_t      state;
    logic [31:0] sh;                    // the rest of the address, at the top
    logic [14:0] ix;
    logic [5:0]  gone;                  // address bits that tables have used
    logic [2:0]  lv;                    // the next table: 0 function code, 1 to 4 TIA to TID
    logic [31:0] base;                  // the next table, or the page
    logic [1:0]  dt;                    // its kind
    logic [15:0] lim;
    logic        limited, page, indirect, second;
    logic [31:0] hi, acc;
    logic [31:2] da;
    logic        s_b, s_l, s_s, s_w, s_i, s_m, s_ci;
    logic [2:0]  n;
    logic [7:0]  mark;

    wire  [63:0] root = tc[25] && fc[2] ? srp : crp;
    logic [3:0]  ti;
    always_comb
        case (lv)
            3'd1:    ti = tc[15:12];
            3'd2:    ti = tc[11:8];
            3'd3:    ti = tc[7:4];
            3'd4:    ti = tc[3:0];
            default: ti = 4'd0;
        endcase
    wire more = lv == 3'd0 || ti != 0;
    // One shifter for the initial shift and for every index.
    wire [46:0] shifted = {15'd0, state == T_ROOT ? la : sh} << (state == T_ROOT ? tc[19:16] : ti);
    wire outside = limited && ti != 0 && (lim[15] ? ix < lim[14:0] : ix > lim[14:0]);

    wire         long  = dt == 2'd3;
    wire [31:0]  desc  = long ? hi : acc;                           // the word with the flags
    wire         plain = !(desc[1] && !more && !indirect);          // not an indirect descriptor
    wire         bad   = desc[1:0] == 0 || (indirect && desc[1:0] != 2'd1);
    wire         w_n   = s_w || desc[2];
    wire         s_n   = s_s || (long && desc[8] && !fc[2]);
    wire         test  = probe && op == MMU_TEST;
    wire         set_u = !test && !s_n && !desc[3];
    wire         set_m = !test && !s_n && !w_n && desc[1:0] == 2'd1 && wr && !desc[4];

    logic [23:0] left;                  // address bits that no table has used
    always_comb for (int i = 0; i < 24; i++) left[i] = la[i + 8] && 6'(24 - i) > gone;
    wire [23:0]  target = (base[31:8] & pmask) + (left & pmask);

    // Its bus cycles. AS falls half a clock after the address, and rises half a clock before the next.
    typedef enum logic [2:0] {C_IDLE, C_ADDR, C_WAIT, C_DATA, C_SYNC} cycle_t;
    cycle_t      cyc;
    logic        c_fault, c_retry;
    logic [1:0]  ack, at;               // the byte of the long word that is next
    logic [31:0] din;
    wire  [1:0]  port = cyc == C_SYNC ? 2'b00 : ack;
    wire         c_end = cyc inside {C_DATA, C_SYNC} && !c_retry;
    wire  [2:0]  sum   = port == 2'b01 ? {1'b0, at[1], 1'b0} + 3'd2 : {1'b0, at} + 3'd1;
    wire         c_all = c_fault || state == T_MARK || port == 2'b00 || sum[2];
    logic [31:0] got;                   // what comes too early here is written again by a later cycle
    always_comb
        for (int i = 0; i < 4; i++)
            got[24 - 8 * i +: 8] = i < int'(at) ? acc[24 - 8 * i +: 8] : port == 2'b00 ? din[24 - 8 * i +: 8] :
                                   port == 2'b01 ? din[24 - 8 * (i % 2) +: 8] : din[31:24];
    assign w_a   = state == T_MARK ? {da, 2'b11} : {da, at};
    assign w_siz = state == T_MARK ? 2'd1 : 2'd0 - at;
    assign w_rw  = state != T_MARK;
    assign w_d   = mark;

    assign busy = state != T_IDLE;
    assign done = state == T_LOAD || (start_q && quick);
    logic  start_q;                     // the first clock of an instruction that needs no search
    wire   quick = probe && (op == MMU_FLUSH || (test && level == 0));
    assign last = {da, 2'b00};

    always_ff @(posedge clk)
        if (rst) begin
            state <= T_IDLE; valid <= '0; old <= '0; start_q <= 1'b0; status <= '0;
            cyc <= C_IDLE; {w_as_n, w_ds_n} <= '1; {c_fault, c_retry} <= '0; ack <= '1; at <= '0; din <= '0;
            {sh, ix, gone, lv, base, dt, lim, limited, page, indirect, second, hi, acc, da} <= '0;
            {s_b, s_l, s_s, s_w, s_i, s_m, s_ci, n, mark, victim} <= '0;
        end else begin
            if (clk_en_n)
                case (cyc)
                    C_ADDR: begin w_as_n <= 1'b0; w_ds_n <= state == T_MARK; end
                    C_WAIT: begin w_ds_n <= 1'b0; ack <= dsack_n; c_fault <= !berr_n && halt_n; c_retry <= !berr_n && !halt_n; end
                    C_DATA, C_SYNC: begin
                        {w_as_n, w_ds_n} <= '1; din <= d_in;
                        if (!berr_n) begin c_fault <= halt_n; c_retry <= !halt_n; end
                    end
                    default: ;
                endcase
            if (ce) begin
                if (used != 0) old <= &(old | used) ? used : old | used;
                start_q <= start;
                case (cyc)
                    C_ADDR: cyc <= sterm_n ? C_WAIT : C_SYNC;
                    C_WAIT: if (ack != 2'b11 || c_fault || c_retry) cyc <= C_DATA; else if (!sterm_n) cyc <= C_SYNC;
                    C_DATA, C_SYNC:
                        if (!c_retry) begin
                            ack <= '1; c_fault <= 1'b0; at <= sum[1:0];
                            cyc <= c_all ? C_IDLE : C_ADDR;
                            if (c_all) at <= '0;
                            if (state == T_READ) acc <= got;
                        end else if (berr_n && halt_n) begin cyc <= C_ADDR; c_retry <= 1'b0; ack <= '1; end
                    default: ;
                endcase
                case (state)
                    T_IDLE: if (start) begin
                        victim <= room;
                        if (!quick) state <= T_ROOT;
                    end
                    T_ROOT: begin
                        {ix, sh} <= shifted; gone <= {2'd0, tc[19:16]};
                        lv <= tc[24] ? 3'd0 : 3'd1; limited <= !tc[24]; lim <= root[63:48];
                        base <= root[31:0]; dt <= root[33:32]; page <= root[33:32] == 2'd1;
                        {s_b, s_l, s_s, s_w, s_i, s_m, s_ci, n, indirect, second} <= '0;
                        // A root that is a page has no entry for a write to mark.
                        s_m <= 1'b1;
                        state <= T_SHIFT;
                        if (root[33:32] == 2'd0) begin s_i <= 1'b1; state <= T_LOAD; end
                    end
                    T_SHIFT: begin
                        if (lv == 3'd0) ix <= {12'd0, fc}; else {ix, sh} <= {shifted[46:32], shifted[31:0]};
                        state <= T_ADDR;
                    end
                    T_ADDR:
                        if (lv != 3'd0 && !indirect && outside) begin {s_l, s_i} <= '1; state <= T_LOAD; end
                        else if (page) state <= T_LOAD;
                        else begin
                            da <= indirect ? base[31:2] : {base[31:4], 2'b00} + (long ? {14'd0, ix, 1'b0} : {15'd0, ix});
                            if (!indirect) begin gone <= gone + {2'd0, ti}; lv <= lv + 3'd1; end
                            second <= 1'b0; cyc <= C_ADDR; state <= T_READ;
                        end
                    T_READ: if (c_end && c_all) begin
                        // The second long word is at the next address. Then back to the first, with the flags.
                        if (second || (long && !c_fault)) da <= da + (second ? '1 : 30'd1);
                        if (c_fault) begin {s_b, s_i} <= '1; state <= T_LOAD; end
                        else if (long && !second) begin hi <= got; second <= 1'b1; cyc <= C_ADDR; end
                        else state <= T_EVAL;
                    end
                    T_EVAL: begin
                        n <= n + 3'd1; base <= acc; dt <= desc[1:0];
                        if (bad) begin s_i <= 1'b1; state <= T_LOAD; end
                        else if (!plain) begin indirect <= 1'b1; state <= T_ADDR; end
                        else begin
                            s_w <= w_n; s_s <= s_n; page <= desc[1:0] == 2'd1;
                            if (desc[1:0] == 2'd1) begin s_m <= desc[4] || set_m; s_ci <= desc[6]; end
                            limited <= long; lim <= hi[31:16];
                            mark <= {desc[7:5], desc[4] || set_m, desc[3] || set_u, desc[2:0]};
                            if (set_u || set_m) begin cyc <= C_ADDR; state <= T_MARK; end
                            else state <= desc[1:0] == 2'd1 && (!more || indirect) ? T_LOAD : T_SHIFT;
                        end
                        if (test && n + 3'd1 == level) state <= T_LOAD;
                    end
                    T_MARK: if (c_end) begin
                        if (c_fault) begin {s_b, s_i} <= '1; state <= T_LOAD; end
                        else state <= page && (!more || indirect) ? T_LOAD : T_SHIFT;
                    end
                    T_LOAD: begin
                        state <= T_IDLE;
                        if (test) status <= {s_b, s_l, s_s, 1'b0, s_w, s_i, s_m && page, 6'd0, n};
                        else begin
                            for (int i = 0; i < N; i++)
                                if (victim[i]) e[i] <= '{fc: fc, la: la[31:8], pa: target, b: s_i || s_s, ci: s_ci, wp: s_w, m: s_m};
                            valid <= valid | victim; old <= old & ~victim;
                        end
                    end
                    default: state <= T_IDLE;
                endcase
                if (start_q && quick) begin
                    if (op == MMU_FLUSH) begin
                        for (int i = 0; i < N; i++)
                            if (level[2:1] == 2'b00 || (((e[i].fc ^ fc) & fcmask) == 0 && (!level[1] || same[i]))) valid[i] <= 1'b0;
                    end else status <= {hit && e_b, 2'b00, 1'b0, hit && e_wp, !hit || e_b, hit && e_m, 2'b00, tt, 6'd0};
                end
                if (flush) valid <= '0;
            end
        end
endmodule
