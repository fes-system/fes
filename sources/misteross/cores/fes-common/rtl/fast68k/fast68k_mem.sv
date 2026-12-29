// SPDX-License-Identifier: GPL-3.0-or-later
// The data side: 16 KiB four-way copyback cache, the MMU for both sides, and accesses past the cache.
//
// The cache is looked up by logical address, so a hit needs no translation. Each line has two tags:
//   logical    valid, any (both spaces see it), space, writable, page
//   physical   valid, page
// A way is as large as the smallest page, so all logical names of a line fall into the same set. If the logical tags
// miss, the MMU translates and the physical tags are searched; a line that is there gets the new name. A line is
// "writable" once a write has been allowed and the page's M bit is set. Changing the MMU's registers or PFLUSH
// forgets the names, not the lines. The two banks of tags hold even and odd lines, so an access may straddle two.
//
// A page that is not copyback is written through: its lines never count as writable, so every store there comes to be
// translated, and then goes into the line and to memory. With no translation at all the address is known without that.
//
// Everything that misses waits until all older instructions have retired, so accesses past the cache and table
// searches are never made for an instruction that is thrown away.
module fast68k_mem import fast68k_pkg::*; (
    input  logic         clk, rst,
    // AG: the address of the next access; M1: the one whose tags are out; M2: the one that waits
    input  logic [31:0]  ag_at, ag_at4,
    input  logic         hold_a, hold_m, m_st, input loc_t ml,
    input  logic         n_v, n_ld, n_st, n_probe, input loc_t nl,
    input  logic         quiet,                                      // no older instruction is left
    input  logic         flush, xhold,
    output logic         busy,                                       // M2 and before stand still
    output logic [63:0]  n_line, output logic n_direct, output logic [31:0] n_data,    // n_direct: the operand came past the cache
    output logic [3:0]   n_hit_e, n_hit_o,
    output logic         n_nc, n_wt, output logic [31:12] n_page, n_page4, output logic n_split,    // n_wt: also to memory
    output logic         n_fault, n_late, output logic [31:0] fault_at, output logic [15:0] fault_ssw,
    // W: a store
    input  logic         w_st, w_nc, w_wt, w_split, input loc_t wl, input logic [31:12] w_page, w_page4, input logic [3:0] w_hit_e, w_hit_o, input logic [31:0] w_data,
    output logic         w_wait,
    // Translations for fetch
    input  mmu_t         mmu, input logic sup,
    input  logic         treq, input logic [31:5] taddr, output logic tack, tfault, tany, output logic [31:12] tpage,
    // Commands
    input  logic         cmd, input cmd_t cmd_op, input logic [1:0] cmd_scope, input logic [31:0] cmd_at, input logic cmd_s, output logic cmd_done, output logic [31:0] mmusr,
    // Which physical addresses must not be cached
    output logic [31:12] look, input logic look_nc,
    // Lines, and single accesses past the cache. The operand is at the right end of the data.
    output logic         d_req, d_we, output logic [31:3] d_addr, output logic [255:0] d_wdata, input logic d_ack, d_valid, input logic [63:0] d_data,
    output logic         u_req, u_we, output logic [31:0] u_addr, output logic [1:0] u_size, output logic [31:0] u_wdata, input logic u_ack, u_err, input logic [31:0] u_rdata
);
    typedef enum logic [4:0] {S_BOOT, S_IDLE, S_TR, S_TR1, S_WALK, S_PRD, S_PRD1, S_PRD2, S_DESC, S_DESC1, S_GOT, S_FIND, S_FIND1, S_EVICT, S_FILL, S_END, S_SINGLE, S_SINGLE1, S_FIN0, S_FIN1,
        S_CL, S_CL1, S_CL2, S_CL3, S_CL4, S_FLUSH, S_REFUSED, S_PAGE1, S_PAGE2} state_t;
    state_t s;
    // RAMs --------------------------------------------------------------------------------
    logic [63:0] dq [4]; logic [23:0] vq [4][2]; logic [20:0] pq [4][2]; logic dirty [4][2];
    logic fsm_rd; logic [8:0] fsm_e, fsm_o, re, ro, we_e, we_o; logic [3:0] cwe_e, cwe_o; logic [7:0] cbe; logic [63:0] cwd;
    assign re = fsm_rd ? fsm_e : hold_a ? ml.ei : ag_at4[11:3];
    assign ro = fsm_rd ? fsm_o : hold_a ? ml.oi : ag_at[11:3];
    logic [3:0] vwe; logic [1:0] vbank, pbank, dbank; logic [5:0] vwa [2], dwa [2], pra_set; logic [23:0] vwd; logic [3:0] pwe, dwe [2]; logic [20:0] pwd; logic dwd;
    logic [5:0] pwa;
    for (genvar i = 0; i < 4; i++) begin : g
        for (genvar k = 0; k < 4; k++) begin : lane
            fast68k_ram #(9, 8) even (.clk, .we(cwe_e[i] && cbe[7 - k]), .wa(we_e), .wd(cwd[63 - 8 * k -: 8]), .ra(re), .q(dq[i][63 - 8 * k -: 8]));
            fast68k_ram #(9, 8) odd  (.clk, .we(cwe_o[i] && cbe[3 - k]), .wa(we_o), .wd(cwd[31 - 8 * k -: 8]), .ra(ro), .q(dq[i][31 - 8 * k -: 8]));
        end
        for (genvar b = 0; b < 2; b++) begin : bank
            wire [5:0] at = hold_a ? (ml.addr[5] == 1'(b) ? ml.oi[11:6] : ml.ei[11:6]) : ag_at[5] == 1'(b) ? ag_at[11:6] : ag_at4[11:6];
            fast68k_ram  #(6, 24) vt (.clk, .we(vwe[i] && vbank[b]), .wa(vwa[b]), .wd(vwd), .ra(at), .q(vq[i][b]));
            fast68k_lram #(6, 21) pt (.clk, .we(pwe[i] && pbank[b]), .wa(pwa), .wd(pwd), .ra(pra_set), .q(pq[i][b]));
            fast68k_lram #(6, 1)  dt (.clk, .we(dwe[b][i]), .wa(dwa[b]), .wd(dwd), .ra(pra_set), .q(dirty[i][b]));
        end
    end
    // M1: which way has it -------------------------------------------------------------------
    logic [3:0] match [2];
    always_comb for (int b = 0; b < 2; b++) for (int i = 0; i < 4; i++)
        match[b][i] = vq[i][b][23] && (vq[i][b][22] || vq[i][b][21] == ml.s) && vq[i][b][19:0] == (ml.addr[5] == 1'(b) ? ml.addr[31:12] : ml.page4) &&
            (!m_st || vq[i][b][20]) && mmu.dc;
    // M2 -------------------------------------------------------------------------------------
    logic [63:0] n_q [4]; logic ok;                                   // ok: allowed, and nothing more to do
    wire need_e = nl.be[7:4] != 0, need_o = nl.be[3:0] != 0;
    wire miss_o = need_o && n_hit_o == 0, miss_e = need_e && n_hit_e == 0;
    wire need = n_v && (n_ld || n_st || n_probe) && !ok;
    wire n_miss = need && (miss_o || miss_e);
    always_comb begin
        n_line = '0;
        for (int i = 0; i < 4; i++) begin
            if (n_hit_e[i]) n_line[63:32] |= n_q[i][63:32];
            if (n_hit_o[i]) n_line[31:0] |= n_q[i][31:0];
        end
    end
    // A refill lets M2 go on as soon as its own bytes are there; the next miss waits until the line is complete.
    logic resumed, ready, n_wt_q; assign busy = n_miss || (s != S_IDLE && !(s == S_FILL && resumed) && s != S_END);
    // Translation ----------------------------------------------------------------------------
    typedef enum logic [1:0] {W_DATA, W_CODE, W_TEST} who_t;
    who_t who; logic [31:12] va; logic vs, vw; logic second;
    logic [31:12] pa; logic [1:0] cm; logic pw, pany, pm;             // the answer: physical page, cache mode, protected, M
    typedef struct packed {logic v, s; logic [31:18] tag; logic [31:12] pa; logic sp; logic [1:0] cm; logic w, m;} tlb_t;
    tlb_t tq [2], twd; logic [1:0] twe; logic [5:0] twa; logic lru;
    logic [5:0] sweep;
    for (genvar i = 0; i < 2; i++) begin : tlb
        fast68k_lram #(6, $bits(tlb_t)) ram (.clk, .we(twe[i]), .wa(twa), .wd(twd), .ra(va[17:12]), .q(tq[i]));
    end
    function automatic logic tt(input logic [31:0] t, input logic [31:12] a, input logic s_mode);
        tt = t[15] && (t[14] || t[13] == s_mode) && ((a[31:24] ^ t[31:24]) & ~t[23:16]) == 0;
    endfunction
    logic [1:0] scope;                                                // of a command
    logic tt0, tt1, plain_i, plain_d, alike; logic [31:0] ttr;        // alike: both spaces have the same tables, and no register for one of them
    wire code = who == W_CODE || (who == W_TEST && scope[0]);           // PTEST with the function code of a program
    wire [31:0] ta = code ? mmu.itt0 : mmu.dtt0, tb = code ? mmu.itt1 : mmu.dtt1;
    always_ff @(posedge clk) begin
        tt0 <= tt(ta, va, vs); tt1 <= tt(tb, va, vs); alike <= mmu.urp == mmu.srp && (!ta[15] || ta[14]) && (!tb[15] || tb[14]);
        plain_i <= !mmu.e && !mmu.itt0[15] && !mmu.itt1[15]; plain_d <= !mmu.e && !mmu.dtt0[15] && !mmu.dtt1[15];
    end
    assign ttr = tt0 ? ta : tb;
    // Without translation fetch gets its answer at once.
    logic tack_q, sv; assign n_wt = n_wt_q || plain_d;
    assign tack = treq && plain_i && !sv || tack_q; assign tpage = plain_i ? taddr[31:12] : pa; assign tany = plain_i || pany;
    // Table search
    logic [1:0] level; logic wp; logic [31:0] desc, want; logic [31:2] pra; logic [3:0] prd_hit; logic indirect, werr; logic is_test;
    wire [3:0] same;
    for (genvar i = 0; i < 4; i++) begin : table_hit
        assign same[i] = pq[i][pra[5]] == {1'b1, pra[31:12]};
    end
    // Lines -----------------------------------------------------------------------------------
    logic [31:12] lva; logic [31:5] line; logic [1:0] way, victim; logic [3:0] fsel; logic [2:0] n4, wn, got; logic asked, wb_req, evict; logic [63:0] fbuf [4]; logic [255:0] vbuf; logic [31:5] wb_line;
    logic [1:0] first; logic reread, wok;
    wire in_o = nl.oi[11:5] == line[11:5], in_e = nl.ei[11:5] == line[11:5];
    wire [1:0] back_o = nl.oi[4:3] - first, back_e = nl.ei[4:3] - first;
    assign ready = (!need_o || (in_o ? {1'b0, back_o} < wn : n_hit_o != 0)) && (!need_e || (in_e ? {1'b0, back_e} < wn : n_hit_e != 0));
    logic [3:0] hits, dirt, valid; logic push_it;
    always_comb for (int i = 0; i < 4; i++) begin valid[i] = pq[i][line[5]][20]; hits[i] = valid[i] && pq[i][line[5]][19:0] == line[31:12]; dirt[i] = dirty[i][line[5]] && valid[i]; end
    // Single accesses past the cache: one engine for stores from W and for reads and descriptors.
    logic swe, ssplit, sdone, serr, sst; logic [31:0] sat, sdata; logic [31:12] spage4; logic [1:0] ssz, sn; logic [31:0] sgot;
    assign w_wait = w_st && (w_nc || w_wt) && sv;
    wire [1:0] slast = ssz == 2'd2 ? 2'd3 : ssz;
    wire [12:0] sbyte = {1'b0, sat[11:0]} + 13'(sn);
    assign u_req = sv; assign u_we = swe; assign u_size = ssplit ? 2'd0 : ssz;
    assign u_addr = !ssplit ? sat : {sbyte[12] ? spage4 : sat[31:12], sbyte[11:0]};
    assign u_wdata = ssplit ? sdata >> {slast - sn, 3'd0} : sdata;
    logic sgo; logic sgo_we; logic [31:0] sgo_at, sgo_data; logic [1:0] sgo_sz; logic sgo_split;
    always_ff @(posedge clk) begin
        sdone <= 1'b0;
        if (sv && u_ack) begin
            sgot <= ssplit ? {sgot[23:0], u_rdata[7:0]} : u_rdata; serr <= u_err || (serr && sn != 0); sn <= sn + 2'd1;
            if (!ssplit || sn == slast) begin sv <= 1'b0; sdone <= !sst; end
        end
        if (w_st && (w_nc || w_wt) && !sv && !xhold) begin
            sv <= 1'b1; sst <= 1'b1; swe <= 1'b1; sat <= {plain_d ? wl.addr[31:12] : w_page, wl.addr[11:0]}; spage4 <= plain_d ? wl.page4 : w_page4; ssz <= wl.sz;
            ssplit <= plain_d ? wl.page4 != wl.addr[31:12] : w_split; sdata <= w_data; sn <= '0;
        end else if (sgo && !sv) begin
            sv <= 1'b1; sst <= 1'b0; swe <= sgo_we; sat <= sgo_at; spage4 <= pa; ssz <= sgo_sz; ssplit <= sgo_split; sdata <= sgo_data; sn <= '0;
        end
        if (rst) begin sv <= 1'b0; sdone <= 1'b0; end
    end
    wire single_free = !sv && !sdone;
    // Write ports ------------------------------------------------------------------------------
    logic [63:0] st_data; logic desc_we;
    always_comb begin
        st_data = '0;
        for (int i = 0; i < 4; i++) begin
            logic [2:0] b; b = wl.addr[2:0] + 3'(i);
            st_data[63 - 8 * b -: 8] = wl.sz == 2'd2 ? w_data[31 - 8 * i -: 8] : wl.sz == 2'd1 ? (i == 0 ? w_data[15:8] : w_data[7:0]) : w_data[7:0];
        end
    end
    wire st_now = w_st && !w_nc && !xhold;
    wire thru = cm == 2'd0 && !plain_d;
    wire fill_we = s == S_FILL && got > wn && !st_now;
    wire kill = s == S_EVICT && n4 == 3'd0;                          // the old line is no longer to be found
    wire sweeping = s == S_BOOT || s == S_FLUSH;
    logic rename, forget;                                             // give `way` its new name; drop ways of a set
    logic [3:0] drop;
    always_comb begin
        cwe_e = fill_we ? 4'b0001 << way : desc_we ? prd_hit : st_now ? w_hit_e : 4'd0;
        cwe_o = fill_we ? 4'b0001 << way : desc_we ? prd_hit : st_now ? w_hit_o : 4'd0;
        we_e = fill_we ? {line[11:5], first + wn[1:0]} : desc_we ? pra[11:3] : wl.ei;
        we_o = fill_we ? {line[11:5], first + wn[1:0]} : desc_we ? pra[11:3] : wl.oi;
        cbe = fill_we ? 8'hFF : desc_we ? (pra[2] ? 8'h0F : 8'hF0) : wl.be;
        cwd = fill_we ? fbuf[wn[1:0]] : desc_we ? {want, want} : st_data;
        // logical tags
        vwe = sweeping ? 4'hF : kill ? 4'b0001 << way : rename ? (fill_we ? 4'b0001 << way : hits) : forget ? drop : 4'd0;
        vbank = sweeping ? 2'b11 : 2'b01 << line[5];
        for (int b = 0; b < 2; b++) vwa[b] = sweeping ? sweep : line[11:6];
        vwd = {!sweeping && !forget && !kill, pany, vs, (vw || pm && !pw) && !thru, lva};
        // physical tags
        pwe = s == S_BOOT ? 4'hF : fill_we && wn == 3'd3 ? 4'b0001 << way : forget ? drop : kill ? 4'b0001 << way : 4'd0;
        pbank = s == S_BOOT ? 2'b11 : 2'b01 << line[5]; pwa = s == S_BOOT ? sweep : line[11:6];
        pwd = {fill_we, line[31:12]};
        // changed lines
        dwd = !(kill || s == S_BOOT || forget);
        for (int b = 0; b < 2; b++) begin
            dwa[b] = s == S_BOOT ? sweep : kill || forget ? line[11:6] : desc_we ? pra[11:6] : wl.addr[5] == 1'(b) ? wl.oi[11:6] : wl.ei[11:6];
            dwe[b] = s == S_BOOT ? 4'hF : kill || forget ? (line[5] == 1'(b) ? (forget ? drop : 4'b0001 << way) : 4'd0) : desc_we ? (pra[5] == 1'(b) ? prd_hit : 4'd0) :
                st_now && !w_wt ? (wl.oi[5] == 1'(b) && wl.be[3:0] != 0 ? w_hit_o : 4'd0) | (wl.ei[5] == 1'(b) && wl.be[7:4] != 0 ? w_hit_e : 4'd0) : 4'd0;
        end
        // translations
        twe = sweeping ? 2'b11 : s == S_GOT && who != W_TEST ? 2'b01 << lru : 2'b00; twa = sweeping ? sweep : va[17:12];
        twd = '{v: !sweeping, s: vs, tag: va[31:18], pa: mmu.p ? {desc[31:13], va[12]} : desc[31:12], sp: desc[7], cm: desc[6:5], w: wp, m: want[4]};
    end
    // Read rows for the state machine
    always_comb begin
        fsm_rd = 1'b0; fsm_e = {line[11:5], n4[1:0]}; fsm_o = {line[11:5], n4[1:0]};
        pra_set = s inside {S_PRD, S_PRD1, S_PRD2} ? pra[11:6] : line[11:6];
        case (s)
            S_PRD: begin fsm_rd = 1'b1; fsm_e = pra[11:3]; fsm_o = pra[11:3]; end
            S_FIN0: begin fsm_rd = 1'b1; fsm_e = nl.ei; fsm_o = nl.oi; end
            S_EVICT, S_CL2, S_CL3: fsm_rd = 1'b1;
            S_FILL: if (ready && !resumed && !reread) begin fsm_rd = 1'b1; fsm_e = nl.ei; fsm_o = nl.oi; end
            default: ;
        endcase
    end
    assign desc_we = s == S_DESC1 && prd_hit != 0 && want != desc;
    assign rename = (s == S_FIND1 && hits != 0) || (fill_we && wn == 3'd3);
    assign forget = s == S_CL4;
    assign d_req = wb_req || (s inside {S_EVICT, S_FILL} && !asked); assign d_we = wb_req; assign d_addr = wb_req ? {wb_line, 2'd0} : {line, first}; assign d_wdata = vbuf;
    assign look = pa;
    always_comb begin
        sgo = 1'b0; sgo_we = 1'b0; sgo_at = {pra, 2'b00}; sgo_sz = 2'd2; sgo_data = want; sgo_split = 1'b0;
        if (s == S_PRD2 && prd_hit == 0 && !asked) sgo = 1'b1;
        if (s == S_DESC1 && prd_hit == 0 && !asked) begin sgo = 1'b1; sgo_we = 1'b1; end
        if (s == S_SINGLE && !asked && !wb_req && n_ld) begin sgo = 1'b1; sgo_at = {n_page, nl.addr[11:0]}; sgo_sz = nl.sz; sgo_split = n_split; end
    end
    task automatic refuse(input logic atc);                            // the last refusal counts
        fault_at <= nl.addr; fault_ssw <= {4'd0, second, atc, 1'b0, !(n_st && vw), 1'b0, nl.sz == 2'd2 ? 2'd0 : nl.sz == 2'd1 ? 2'd2 : 2'd1, 2'd0, nl.s, 2'd1};
    endtask
    wire split = need_e && need_o && nl.page4 != nl.addr[31:12] && nl.ei[11:5] == 0 && nl.oi[11:5] == '1;
    logic [1:0] pick;
    always_comb begin pick = victim; for (int i = 3; i >= 0; i--) if (!valid[i]) pick = 2'(i); end
    always_ff @(posedge clk) begin
        tack_q <= 1'b0; tfault <= 1'b0; cmd_done <= 1'b0;
        if (d_valid) begin fbuf[got[1:0]] <= d_data; got <= got + 3'd1; end
        if (d_req && d_ack) begin if (wb_req) wb_req <= 1'b0; else asked <= 1'b1; end
        if (!hold_m) begin
            for (int i = 0; i < 4; i++) n_q[i] <= dq[i];
            n_hit_o <= match[ml.oi[5]]; n_hit_e <= match[ml.ei[5]];
            ok <= 1'b0; n_direct <= 1'b0; n_nc <= 1'b0; n_wt_q <= 1'b0; n_fault <= 1'b0; n_late <= 1'b0; n_split <= 1'b0;
        end
        case (s)
            S_BOOT, S_FLUSH: begin
                sweep <= sweep + 6'd1;
                if (sweep == '1) begin s <= S_IDLE; cmd_done <= s == S_FLUSH; end
            end
            S_IDLE: begin
                second <= 1'b0; is_test <= 1'b0; asked <= 1'b0; n4 <= '0; wn <= '0; got <= '0; sweep <= '0;
                if (n_miss && !flush) begin
                    if (quiet && !xhold && !wb_req && !sv) begin             // after the last write past the cache, too
                        s <= S_TR; who <= W_DATA; va <= miss_o ? nl.addr[31:12] : nl.page4; second <= !miss_o && split;
                        vs <= nl.s; vw <= n_st && !n_late; lva <= miss_o ? nl.addr[31:12] : nl.page4;
                        line[11:5] <= miss_o ? nl.oi[11:5] : nl.ei[11:5];
                        if (plain_d) begin                            // no translation
                            s <= S_FIND; pa <= miss_o ? nl.addr[31:12] : nl.page4; cm <= 2'd0; pw <= 1'b0; pm <= 1'b1; pany <= 1'b1;
                        end
                    end
                end else if (cmd && !cmd_done && !wb_req && !sv) begin           // nothing else is in the pipeline
                    scope <= cmd_scope; push_it <= cmd_op == C_PUSH || cmd_scope == 2'd1;
                    line <= {cmd_at[31:12], cmd_scope == 2'd1 ? cmd_at[11:5] : 7'd0};
                    va <= cmd_at[31:12]; vs <= cmd_s; vw <= cmd_op == C_PTESTW; who <= W_TEST;
                    s <= cmd_op == C_FLUSHV ? S_FLUSH : cmd_op == C_PUSH || cmd_op == C_INV ? S_CL : S_TR;
                end else if (treq && !plain_i && !tack_q && quiet && !xhold && !n_v) begin
                    s <= S_TR; who <= W_CODE; va <= taddr[31:12]; vs <= sup; vw <= 1'b0;
                end
            end
            // Translate va for who.
            S_TR: s <= S_TR1;
            S_TR1: begin
                level <= '0; wp <= 1'b0; indirect <= 1'b0;
                pm <= 1'b1; pany <= 1'b1;
                if (tt0 || tt1) begin
                    pa <= va; cm <= ttr[6:5]; pw <= ttr[2]; pany <= ttr[14] && (tt0 || !ta[15]); s <= ttr[2] && vw && who == W_DATA ? S_REFUSED : who == W_TEST ? S_IDLE : S_FIND;
                    if (who == W_TEST) begin mmusr <= 32'h3; cmd_done <= 1'b1; end
                end else if (!mmu.e) begin
                    pa <= va; cm <= 2'd0; pw <= 1'b0; s <= who == W_TEST ? S_IDLE : S_FIND; pany <= plain_d && !code;
                    if (who == W_TEST) begin mmusr <= {va, 12'h001}; cmd_done <= 1'b1; end
                end else begin
                    s <= S_WALK;
                    for (int i = 0; i < 2; i++) if (tq[i].v && tq[i].s == vs && tq[i].tag == va[31:18] && who != W_TEST && (!vw || tq[i].m || tq[i].w || (tq[i].sp && !vs))) begin
                        pa <= tq[i].pa; cm <= tq[i].cm; pw <= tq[i].w; pm <= tq[i].m; pany <= !tq[i].sp && alike;
                        s <= (tq[i].sp && !vs) || (tq[i].w && vw) ? S_REFUSED : S_FIND;
                    end
                end
            end
            // Table search: read a descriptor, follow it, mark it used.
            S_WALK: begin pra <= {vs ? mmu.srp : mmu.urp, va[31:25]}; s <= S_PRD; end
            S_PRD: begin s <= S_PRD1; werr <= 1'b0; end
            S_PRD1: begin prd_hit <= same; asked <= 1'b0; s <= S_PRD2;
                desc <= '0; for (int i = 0; i < 4; i++) if (same[i]) desc <= pra[2] ? dq[i][31:0] : dq[i][63:32];
            end
            S_PRD2:
                if (prd_hit != 0) s <= S_DESC;
                else begin
                    if (!sv) asked <= 1'b1;
                    if (asked && sdone) begin desc <= serr ? '0 : sgot; s <= S_DESC; werr <= serr; end
                end
            S_DESC: begin
                asked <= 1'b0; want <= desc | 32'h8;
                if (level < 2'd2 ? !desc[1] : desc[1:0] == 2'd0 || (desc[1:0] == 2'd2 && indirect)) begin
                    s <= who == W_TEST ? S_IDLE : S_REFUSED; mmusr <= {20'd0, werr, 11'd0}; cmd_done <= who == W_TEST;
                end else if (level == 2'd2 && desc[1:0] == 2'd2) begin pra <= desc[31:2]; indirect <= 1'b1; s <= S_PRD; end
                else begin
                    wp <= wp || desc[2];
                    if (level == 2'd2 && vw && !(wp || desc[2]) && (vs || !desc[7])) want[4] <= 1'b1;
                    s <= S_DESC1;
                end
            end
            S_DESC1: begin                                            // write it back if that changes it
                if (want == desc || prd_hit != 0 || (asked && sdone)) begin
                    level <= level + 2'd1; asked <= 1'b0;
                    case (level)
                        2'd0: begin pra <= {desc[31:9], va[24:18]}; s <= S_PRD; end
                        2'd1: begin pra <= mmu.p ? {desc[31:7], va[17:13]} : {desc[31:8], va[17:12]}; s <= S_PRD; end
                        default: s <= S_GOT;
                    endcase
                end else if (!sv) asked <= 1'b1;
            end
            S_GOT: begin
                lru <= !lru; pa <= twd.pa; cm <= desc[6:5]; pw <= wp; pm <= want[4]; pany <= !desc[7] && alike;
                s <= (desc[7] && !vs) || (wp && vw) ? S_REFUSED : S_FIND;
                if (who == W_TEST) begin s <= S_IDLE; cmd_done <= 1'b1; mmusr <= {twd.pa, 1'b0, desc[10:5], want[4], 1'b0, wp, 2'b01}; end
            end
            S_REFUSED: begin
                s <= S_IDLE;
                if (who == W_CODE) begin tack_q <= 1'b1; tfault <= 1'b1; end
                else begin
                    n_fault <= 1'b1; refuse(1'b1);
                    // Read and written: the read may be allowed. Then the instruction does all but the write.
                    if (n_ld && n_st && vw) begin n_late <= 1'b1; vw <= 1'b0; s <= S_TR; end
                    else begin n_late <= 1'b0; ok <= 1'b1; end
                end
            end
            // The address is known. Are the physical tags, too?
            S_FIND: begin
                line[31:12] <= pa; s <= S_FIND1;
                if (who == W_CODE) begin tack_q <= 1'b1; s <= S_IDLE; end
                else if (n_probe) begin
                    s <= S_IDLE; ok <= 1'b1;
                    if (split && !second) begin ok <= 1'b0; s <= S_PAGE2; end
                end else if (n_nc) begin                              // an operand on two pages, of which one is not cached
                    if (second) n_page4 <= pa; else n_page <= pa;
                    scope <= 2'd1; push_it <= 1'b1; s <= S_CL;
                end else if (cm[1] || look_nc || !mmu.dc || (thru && n_st && split)) begin
                    n_nc <= 1'b1; n_page <= pa; n_split <= split; s <= split ? S_PAGE1 : S_SINGLE;
                end else if (thru && n_st) begin n_wt_q <= 1'b1; n_page <= pa; end
            end
            S_PAGE1: begin va <= nl.addr[31:12]; line[11:5] <= nl.oi[11:5]; second <= 1'b0; s <= S_TR; end
            S_PAGE2: begin va <= nl.page4; line[11:5] <= nl.ei[11:5]; second <= 1'b1; s <= S_TR; end
            S_FIND1: begin
                way <= pick; victim <= victim + 2'd1;
                asked <= 1'b0; got <= '0; n4 <= '0; wn <= '0; evict <= dirt[pick]; first <= need_o && in_o ? nl.oi[4:3] : nl.ei[4:3]; resumed <= 1'b0; reread <= 1'b0; wok <= (vw || (pm && !pw)) && !thru; wb_line <= {pq[pick][line[5]][19:0], line[11:5]};
                s <= S_EVICT;
                if (hits != 0) begin
                    s <= S_FIN0;
                    if (nl.oi[11:5] == line[11:5]) n_hit_o <= hits;
                    if (nl.ei[11:5] == line[11:5]) n_hit_e <= hits;
                end
            end
            S_EVICT: begin                                            // the old line goes out while the new one is on its way
                n4 <= n4 + 3'd1;
                if (n4 != 0) vbuf <= {vbuf[191:0], dq[way]};
                if (!evict || n4 == 3'd4) begin s <= S_FILL; wb_req <= 1'b0; end
            end
            S_FILL: begin
                reread <= ready && !resumed && !reread;
                if (reread) begin
                    for (int i = 0; i < 4; i++) n_q[i] <= dq[i];
                    if (in_o) n_hit_o <= 4'b0001 << way;
                    if (in_e) n_hit_e <= 4'b0001 << way;
                    resumed <= 1'b1;
                end
                if (fill_we) wn <= wn + 3'd1;
                if (wn == 3'd4 && (resumed || reread)) begin s <= S_END; wb_req <= evict; end
                else if (wn == 3'd4 && !ready) begin                  // the operand goes on in another line, which is missing, too
                    if (in_o) n_hit_o <= 4'b0001 << way; else n_hit_e <= 4'b0001 << way;
                    s <= S_IDLE; wb_req <= evict;
                end
            end
            // The next access may have waited for the same line.
            S_END: begin
                s <= S_IDLE;
                if (n_miss && (wok || !n_st) && (pany || vs == nl.s) && ((miss_o && in_o && nl.addr[31:12] == lva) || (!miss_o && in_e && nl.page4 == lva))) begin
                    if (miss_o || nl.addr[31:12] == nl.page4) n_hit_o <= in_o ? 4'b0001 << way : n_hit_o;
                    if (in_e && nl.page4 == lva) n_hit_e <= 4'b0001 << way;
                    s <= S_FIN0;
                end
            end
            // Once more from the RAMs, first for M2, then for M1.
            S_FIN0: s <= S_FIN1;
            S_FIN1: begin s <= S_IDLE; for (int i = 0; i < 4; i++) n_q[i] <= dq[i]; end
            // Past the cache: a read now, a write from W.
            S_SINGLE:
                if (!n_ld) begin if (!wb_req) begin ok <= 1'b1; s <= S_FIN1; end end
                else begin
                    if (!sv && !wb_req) asked <= 1'b1;
                    if (asked && sdone) begin
                        ok <= 1'b1; n_direct <= 1'b1; n_data <= sgot; s <= S_FIN1;
                        if (serr) begin n_fault <= 1'b1; second <= 1'b0; n_late <= 1'b0; refuse(1'b0); fault_ssw[8] <= 1'b1; end
                    end
                end
            // CPUSH, CINV: go through the sets.
            S_CL: s <= S_CL1;
            S_CL1: begin
                for (int i = 0; i < 4; i++) begin
                    drop[i] <= valid[i] && (scope == 2'd3 || (pq[i][line[5]][19:1] == line[31:13] && (pq[i][line[5]][0] == line[12] || (scope == 2'd2 && mmu.p))));
                    fsel[i] <= push_it && dirt[i] && (scope == 2'd3 || (pq[i][line[5]][19:1] == line[31:13] && (pq[i][line[5]][0] == line[12] || (scope == 2'd2 && mmu.p))));
                end
                s <= S_CL2;
            end
            S_CL2: begin
                n4 <= '0; way <= fsel[0] ? 2'd0 : fsel[1] ? 2'd1 : fsel[2] ? 2'd2 : 2'd3;
                if (fsel == 0) s <= S_CL4; else if (!wb_req) begin n4 <= 3'd1; s <= S_CL3; end
            end
            S_CL3: begin
                n4 <= n4 + 3'd1; vbuf <= {vbuf[191:0], dq[way]};
                if (n4 == 3'd4) begin fsel[way] <= 1'b0; wb_req <= 1'b1; wb_line <= {pq[way][line[5]][19:0], line[11:5]}; s <= S_CL2; n4 <= '0; end
            end
            S_CL4: begin
                line[11:5] <= line[11:5] + 7'd1; s <= S_CL;
                if (who == W_DATA) s <= second ? S_SINGLE : S_PAGE2;
                else if (scope == 2'd1 || line[11:5] == '1) begin s <= S_IDLE; cmd_done <= 1'b1; end
            end
            default: s <= S_IDLE;
        endcase
        if (rst) begin s <= S_BOOT; sweep <= '0; wb_req <= 1'b0; got <= '0; victim <= '0; lru <= 1'b0; ok <= 1'b0; n_fault <= 1'b0; asked <= 1'b0; end
    end
`ifdef DBG
    always_ff @(posedge clk) begin
        if (s == S_DESC) $display("walk who%0d %h s%0d w%0d level %0d at %h: %h hit %b", who, {va, 12'd0}, vs, vw, level, {pra, 2'b00}, desc, prd_hit);
        if (s == S_REFUSED) $display("refused who%0d %h s%0d w%0d", who, {va, 12'd0}, vs, vw);
        if (sv && u_ack && swe) $display("u write %h size %0d %h", u_addr, u_size, u_wdata);
    end
`endif
endmodule
