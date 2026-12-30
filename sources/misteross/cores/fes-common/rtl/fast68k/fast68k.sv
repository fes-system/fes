// SPDX-License-Identifier: GPL-3.0-or-later
// The fast 680x0: runs what a 68040 runs, on a pipeline made for the DE25's FPGA.
//
//   A B C   fetch (fast68k_front)        ID  one instruction or step to a micro-operation (fast68k_decode, fast68k_seq)
//   RR      registers for the address    AG  address adder; An changes here
//   M1      data cache and tags          M2  way, alignment, operands (fast68k_mem)
//   EX      ALU, branches                W   registers, stores; a wrong branch or an exception restarts fetch
module fast68k import fast68k_pkg::*; #(parameter bit PREDICT = 1'b1, parameter bit BYPASS = 1'b1) (      // BYPASS: the ALU's result to addresses
    input  logic         clk, rst,
    // Lines of 32 bytes, in four beats. Physical addresses. i_nc comes with i_ack and keeps an
    // instruction line out of the cache. A data line begins with the beat at d_addr and wraps around.
    output logic         i_req, output logic [31:5] i_addr, input logic i_ack, i_nc, i_valid, input logic [63:0] i_data,
    output logic         d_req, d_we, output logic [31:3] d_addr, output logic [255:0] d_wdata, input logic d_ack, d_valid, input logic [63:0] d_data,
    // One operand past the caches: 0 byte, 1 word, 2 long, at any address; data at the right end. u_req stays until u_ack.
    output logic         u_req, u_we, output logic [31:0] u_addr, output logic [1:0] u_size, output logic [31:0] u_wdata, input logic u_ack, u_err, input logic [31:0] u_rdata,
    output logic [31:12] look, input logic look_nc,                  // is this page to be kept out of the data cache?
    input  logic [2:0]   ipl,                                        // interrupt level, autovectored
    output logic         reset_out, halted, retired, output logic [7:0] events
);
    typedef struct packed {logic v; uop_t u; logic last; logic [31:1] fall, tgt; logic ptaken, pmark, tbad, odd; logic [1:0] pctr;} pipe_t;
    pipe_t d, a, m, n, x, w;
    logic xhold, mhold, mconf, rrstall, flush;
    wire hold_m = xhold || mhold;            // M2 and before stand still
    wire hold_a = hold_m || mconf;           // M1 and before
    wire hold_d = hold_a || rrstall;
    logic [31:0] gr [24]; logic [31:1] rpc;  // registers as retired; the oldest instruction not retired
    logic cN, cV, cC, cZo, cZu, cX; logic [31:0] cR;
    wire z = cZu ? cZo : cR == 32'd0;

    logic [31:1] w_pc, w_npc; logic w_exc; logic [31:0] w_res;

    // ID ------------------------------------------------------------------------------------
    logic win_v; logic [15:0] head, win_x [5], ext [4]; logic [3:0] pre; logic [5:0] win_mark; logic [2:0] mark_at, len; logic [31:1] mark_target;
    logic [1:0] mark_ctr; logic mark_taken, take, take_mark, skip, redo; logic [3:0] win_len; logic [1:0] skip_n;
    logic redirect, restore, ras_push; logic [31:1] redirect_pc, ras_ret; logic [2:0] rp_c, rp_next;
    logic learn; logic [31:1] learn_pc, learn_target; logic [1:0] learn_kind, learn_ctr;
    logic sup, tsup, ic_on, ic_clear, ic_clearing, treq, tack, tfault, tany; logic [31:5] taddr; logic [31:12] tpage;
    logic sq_busy, sq_block, sq_uv, sq_last, sq_put, sq_step, sq_eat, sq_pop, slow_go, word_v, word_mark, starved, cut; logic [2:0] cut_at; uop_t sq_u; logic [31:1] sq_npc, starved_at; logic [15:0] word, put_op, put_x [3]; logic [3:0] put_len;
    fast68k_front #(.PREDICT(PREDICT)) front (.clk, .rst, .redirect, .redirect_pc, .restore, .ras_restore(rp_next), .ras_push, .ras_ret, .sup, .tsup, .cache_on(ic_on), .clear(ic_clear), .clearing(ic_clearing),
        .win_v, .win_op(head), .win_x, .win_pre(pre), .win_len, .win_mark, .mark_target, .mark_ctr, .mark_taken, .drop(take), .skip, .skip_n, .redo, .redo_len(len), .take_mark,
        .hold(slow_go || sq_busy), .pop(sq_pop), .word_v, .word_mark, .word, .put(sq_put), .put_op, .put_x, .put_len, .starved, .starved_at, .cut, .cut_at,
        .learn, .learn_pc, .learn_target, .learn_kind, .learn_ctr, .treq, .taddr, .tack, .tfault, .tany, .tpage, .mreq(i_req), .maddr(i_addr), .mack(i_ack), .mnc(i_nc), .mvalid(i_valid), .mdata(i_data));
    logic [31:1] pc; logic [1:0] step; logic early, kill, eat, given;     // given: the sequencer put it into the window
    logic more, direct; logic [31:0] target; uop_t du;
    // An index word of the long kind adds the base displacement's words.
    logic [15:0] ixw; logic [1:0] ixp, adj, adj_q;
    wire src_ix = head[5:3] == 3'd6 || head[5:0] == 6'o73;
    wire dst_ix = head[15:14] == 2'd0 && head[13:12] != 0 && head[8:6] == 3'd6;
    always_comb begin
        ixp = 2'd0;
        if (head[15:12] == 4'h0) ixp = head[8] ? 2'd0 : head[11:8] == 4'h8 || head[7:6] != 2'd2 ? 2'd1 : 2'd2;
        else if (head[15:14] == 2'd0 && !src_ix) ixp = ea_words(head[5:0], head[13:12] == 2'd2);
        else if (head[15:8] == 8'h4C || head[15:12] == 4'hF) ixp = 2'd1;
        ixw = ext[ixp];
        adj = step != 0 ? adj_q : pre[3] && ixw[8] ? (ixw[5:4] == 2'd3 ? 2'd2 : 2'(ixw[5:4] == 2'd2)) : 2'd0;
        len = pre[2:0] + 3'(adj);
    end
    always_ff @(posedge clk) if (step == 0) adj_q <= adj;
    for (genvar k = 0; k < 4; k++) begin : words
        assign ext[k] = win_x[k];
    end
    wire too_long = pre[3] && ixw[8] && (ixw[2:0] != 0 || (ixw[5:4] == 2'd3 && ixp != 0) || ixp == 2'd2);
    // Not the decoder's: the sequencer's opcodes, memory indirect addresses, MOVE to an address with a long index word.
    wire [1:0] dst_at = ea_words(head[5:0], head[13:12] == 2'd2);
    wire fp_hard = head[15:12] == 4'hF && !head[7] && !fp_easy(ext[0], head[5:0]);
    wire slow = win_v && !given && step == 0 && (fp_hard || pre[2:0] == 0 || too_long || (dst_ix && (ext[dst_at][8] || (src_ix && ext[0][8]))));
    // The window was read for a short index word: read it again.
    wire wrong_len = win_v && !given && !slow && step == 0 && 4'(len) != win_len;
    logic [31:0] fall; assign fall = {pc + 31'(win_len), 1'b0};
    logic [31:0] du_next, du_disp;
    assign du_next = du_disp + 32'd4;
    fast68k_decode dec (.w(head), .x('{ext[0], ext[1], ext[2]}), .pc({pc, 1'b0}), .fall, .step, .eat, .next(du_next), .u(du), .more, .target, .direct);
    logic mark_in;
    always_comb begin
        mark_in = 1'b0; mark_at = 3'd0;
        for (int k = 5; k >= 0; k--) if (win_mark[k] && 4'(k) < win_len) begin mark_in = 1'b1; mark_at = 3'(k); end
    end
    wire is_br = head[15:12] == 4'h6 || head[15:7] == 9'b1111_0010_1 || head[15:1] == 15'h273A || head[15:7] == 9'b0100_1110_1 || (head[15:12] == 4'h5 && head[7:3] == 5'b11001);
    wire mark_ok = mark_in && 4'(mark_at) == win_len - 4'd1 && is_br && !slow;
    wire can = !hold_d && !flush && !early && !kill;
    wire begins = step == 0 && !given;
    logic idle, drained;
    wire have = win_v && !sq_busy && !(begins && sq_block);
    wire bogus = have && mark_in && !mark_ok && step == 0;            // also one that is not taken: there may be a second behind it
    wire issue_f = can && have && !wrong_len && !slow && !bogus;
    always_ff @(posedge clk) if (issue_f) du_disp <= du.disp;
    assign slow_go = can && have && slow && !bogus;
    assign redo = slow_go || (can && have && wrong_len && !bogus);
    wire issue_s = can && sq_uv;
    wire issue = issue_f || issue_s;
    wire final_step = sq_uv ? sq_last : !more;
    uop_t iu; assign iu = sq_uv ? sq_u : du;
    assign take = issue_f && !more; assign take_mark = (take && mark_in) || (slow_go && win_mark[0]) || (sq_pop && word_mark);
    assign skip = issue_f && more && step == 0;
    assign skip_n = given ? 2'd0 : head[15:12] == 4'h0 ? 2'd2 : head[15:14] == 2'd0 ? ea_words(head[5:0], head[13:12] == 2'd2) + (src_ix ? adj : 2'd0) : 2'd0;
    logic [31:1] kill_pc, words_at; logic word_kill;
    assign word_kill = sq_busy && word_v && word_mark && mark_taken && !kill && !flush;
    logic [3:0] words_n; always_ff @(posedge clk) words_n <= slow_go ? 4'd1 : words_n + 4'(sq_pop);
    assign words_at = pc + 31'(words_n);
    logic learn_busy, kill_quiet, d_call_q; logic [31:1] d_tgt_q, d_fall_q;
    always_ff @(posedge clk) begin
        if (!hold_d) begin
            d.v <= issue; d.u <= iu; d.last <= final_step;
            d.fall <= sq_uv ? sq_npc : fall[31:1]; d.tgt <= iu.br == B_IND ? mark_target : target[31:1]; d.odd <= !sq_uv && target[0];
            d.ptaken <= !sq_uv && mark_ok && mark_taken; d.pmark <= !sq_uv && mark_ok; d.pctr <= mark_ctr; d.tbad <= mark_target != target[31:1];
        end
        early <= 1'b0; kill <= kill && !flush && learn_busy;
        if (issue_f) begin
            step <= more ? step + 2'd1 : 2'd0;
            if (!more) begin
                pc <= mark_ok && mark_taken ? mark_target : fall[31:1]; eat <= 1'b0; given <= 1'b0;
                if (direct && !(mark_ok && mark_taken)) early <= 1'b1;             // fetch goes on at the target
            end
        end
        if (issue_s && sq_last) pc <= sq_npc;
        if (sq_put) begin step <= {1'b0, sq_step}; eat <= sq_eat; given <= 1'b1; end
        if (early && !flush) pc <= d_tgt_q;
        if ((bogus && can) || word_kill || (cut && can && !sq_busy)) begin
            kill <= 1'b1; kill_pc <= word_kill ? words_at : pc + 31'(cut ? cut_at : mark_at); kill_quiet <= word_kill;
        end
        if (slow_go) begin step <= 2'd0; end
        if (flush) begin pc <= w_pc; step <= '0; eat <= 1'b0; given <= 1'b0; d.v <= 1'b0; early <= 1'b0; end
        if (rst) begin pc <= '0; step <= '0; eat <= 1'b0; given <= 1'b0; d.v <= 1'b0; early <= 1'b0; kill <= 1'b0; end
    end
    // A direct branch that nobody predicted: the target is known one clock after ID, whatever RR does.
    always_ff @(posedge clk) if (issue_f) begin d_tgt_q <= target[31:1]; d_fall_q <= fall[31:1]; d_call_q <= du.call; end
    wire killing = kill && !learn_busy && !flush;
    assign redirect = flush || early || (killing && !kill_quiet);     // the sequencer's instruction starts again through W
    assign redirect_pc = flush ? w_pc : early ? d_tgt_q : pc;
    assign restore = flush; assign ras_push = flush ? w.u.call && !w_exc : early && d_call_q; assign ras_ret = flush ? w.fall : d_fall_q;
    // The sequencer
    logic a7_we, ccr_we; logic [31:0] a7_d; logic [4:0] ccr_d; mmu_t mmu; logic cmd, cmd_s, cmd_done; cmd_t cmd_op; logic [1:0] cmd_scope; logic [31:0] cmd_at, cmd_sr;
    exc_t wx; logic [31:0] wx_at; logic [15:0] wx_ssw; logic wx_done;
    logic y_st, w_taken;
    logic flush_q; assign drained = !(d.v || a.v || m.v || n.v || x.v || w.v || flush || flush_q); always_ff @(posedge clk) flush_q <= flush;
    assign idle = drained && begins && !early && !kill && !cut;
    fast68k_seq seq (.clk, .rst, .start(slow_go), .start_op(head), .pc, .flush, .idle, .issued((issue_f || slow_go) && begins), .retired(retired && !w_exc), .retired_jump(w.u.br != B_NONE && w_taken), .rpc,
        .busy(sq_busy), .block(sq_block), .word_v, .word_bad(word_mark && mark_taken), .word, .starved, .starved_at, .pop(sq_pop),
        .uv(sq_uv), .ulast(sq_last), .u(sq_u), .uack(issue_s), .npc(sq_npc), .put(sq_put), .put_op, .put_x, .put_len, .put_step(sq_step), .put_eat(sq_eat),
        .drained, .t0(gr[16]), .t1(gr[17]), .t2(gr[18]), .a7(gr[15]), .ccr({cX, cN, z, cV, cC}), .a7_we, .a7_d, .ccr_we, .ccr_d,
        .wx, .wx_at, .wx_ssw, .wx_done, .wx_data(w_res), .wx_npc(w_npc), .ipl, .sup, .halted, .reset_out,
        .mmu, .ic_on, .cmd, .cmd_op, .cmd_scope, .cmd_at, .cmd_s, .cmd_done, .cmd_sr, .ic_clear, .ic_clearing,
        .fp_idle, .fp_serial, .fp_pend, .fp_vec, .fp_frame, .fp_taken);

    // RR ------------------------------------------------------------------------------------
    logic [31:0] fa [8];                     // An as AG sees it
    logic [31:0] ag_upd, x_res, w_upd, x_a, x_b; logic x_plain, x_slow; logic [1:0] x_sz;
    logic [31:0] base_v, idx_v; logic base_s, idx_s, ua_s;
    function automatic logic late(input pipe_t p, input logic [4:0] r); late = p.v && p.u.wr && p.u.rd == r; endfunction
    function automatic logic [31:0] pick(input logic [4:0] r);
        if (a.v && a.u.upd && r[4:3] == 2'b01 && a.u.ua == r[2:0]) pick = ag_upd;
        else if (late(x, r)) pick = BYPASS && !x_plain ? x_res : x_a;
        else if (late(w, r)) pick = w_res;
        else pick = r[3] ? fa[r[2:0]] : gr[r];
    endfunction
    function automatic logic wait_for(input logic [4:0] r);
        wait_for = late(a, r) || late(m, r) || late(n, r) || (late(x, r) && !x_plain && (!BYPASS || x_slow));
    endfunction
    wire [4:0] d_base = d.u.bt ? EAT : {2'b01, d.u.base};
    assign base_v = d.u.pcrel || !d.u.bv ? 32'd0 : pick(d_base);
    assign idx_v = pick({1'b0, d.u.idx});
    assign base_s = d.u.bv && wait_for(d_base); assign idx_s = d.u.xv && wait_for({1'b0, d.u.idx}); assign ua_s = d.u.upd && wait_for({2'b01, d.u.ua});
    // The FPU's queue is full; or it does one instruction at a time, because exceptions are enabled.
    logic fp_full, fp_idle, fp_serial, fp_pend, fp_taken, fp_done; logic [7:0] fp_vec; logic [1:0] fp_frame; logic [31:0] fp_r; logic fp_t;
    function automatic logic floats(input pipe_t p); floats = p.v && (p.u.fk != FK_NONE || p.u.op == A_FPU); endfunction
    wire fp_stall = floats(d) && (fp_full || (fp_serial && (!fp_idle || floats(a) || floats(m) || floats(n) || floats(x) || floats(w))));
    assign rrstall = d.v && (base_s || idx_s || ua_s || fp_stall);
    logic [31:0] a_base, a_idx;
    always_ff @(posedge clk) begin
        if (!hold_a) begin
            a <= d; a.v <= d.v && !rrstall;
            if (d.u.fx && fp_pend) begin                              // an earlier FPU instruction's exception: this one only brings it
                a.u.tr <= T_FP; a.u.op <= A_MOVE; a.u.ld <= 1'b0; a.u.st <= 1'b0; a.u.upd <= 1'b0; a.u.wr <= 1'b0; a.u.fk <= FK_NONE; a.u.br <= B_NONE;
            end
            a_base <= base_v; a_idx <= !d.u.xv ? 32'd0 : (d.u.xw ? 32'(signed'(idx_v[15:0])) : idx_v) << d.u.scale;
        end
        if (flush || rst) a.v <= 1'b0;
    end

    // AG ------------------------------------------------------------------------------------
    logic [31:0] sum, sum4, inc4;
    assign sum = a_base + a_idx + a.u.disp;
    assign sum4 = a_base + a_idx + a.u.disp + 32'd4;
    assign inc4 = a_base + 32'd4;
    assign ag_upd = a.u.post ? a_base + 32'(a.u.inc) : sum;
    logic reload_fa;
    always_ff @(posedge clk) begin
        if (w.v && w.u.wr && w.u.rd[4:3] == 2'b01 && !xhold) fa[w.u.rd[2:0]] <= w_res;
        if (a.v && a.u.upd && !hold_a) fa[a.u.ua] <= ag_upd;
        reload_fa <= flush;
        if (reload_fa) for (int i = 0; i < 8; i++) fa[i] <= gr[8 + i];
        if (a7_we) fa[7] <= a7_d;
    end

    // M1 ------------------------------------------------------------------------------------
    loc_t ml, nl, xl, wl, yl; logic [31:0] m_upd, n_upd, x_upd; logic [31:0] y_res, z_res;
    function automatic logic [7:0] lanes(input logic [2:0] at, input logic [1:0] sz);
        logic [15:0] t; t = {sz == 2'd0 ? 8'h80 : sz == 2'd1 ? 8'hC0 : 8'hF0, 8'd0} >> at; lanes = t[15:8] | t[7:0];
    endfunction
    wire [31:0] ag_at = a.u.post ? a_base : sum, ag_at4 = a.u.post ? inc4 : sum4;
    always_ff @(posedge clk) begin
        if (!hold_a) begin
            m <= a; if (a.u.a == S_AG) m.u.imm <= sum;
            ml <= '{addr: ag_at, page4: ag_at4[31:12], ei: ag_at4[11:3], oi: ag_at[11:3], be: lanes(ag_at[2:0], a.u.sz), s: a.u.ovr ? a.u.ovs : sup, sz: a.u.sz};
            m_upd <= ag_upd;
        end else if (!hold_m) m.v <= m.v && mconf;
        if (flush || rst) m.v <= 1'b0;
    end
    // Older stores that touch the same bytes: the youngest gives its data if it is the same operand; else wait.
    typedef enum logic [2:0] {F_FILE, F_XRES, F_WRES, F_YRES, F_ZRES, F_XUPD, F_WUPD, F_NUPD} fwd_t;
    function automatic logic meets(input loc_t p, q); meets = (p.ei == q.ei && (p.be[7:4] & q.be[7:4]) != 0) || (p.oi == q.oi && (p.be[3:0] & q.be[3:0]) != 0); endfunction
    function automatic logic same(input loc_t p, q); same = p.addr == q.addr && p.sz == q.sz; endfunction
    logic [3:0] mt, me; fwd_t msf, mfa, mfb; logic msfwd;
    always_comb begin
        mt = {n.v && n.u.st && !n.u.probe && meets(ml, nl), x.v && x.u.st && !x.u.probe && meets(ml, xl), w.v && w.u.st && !w.u.probe && meets(ml, wl), y_st && meets(ml, yl)};
        me = {same(ml, nl), same(ml, xl), same(ml, wl), same(ml, yl)};
        msf = mt[3] ? F_XRES : mt[2] ? F_WRES : mt[1] ? F_YRES : F_ZRES;
        msfwd = mt != 0;
        mconf = m.v && m.u.ld && (mt[3] ? !me[3] : mt[2] ? !me[2] : mt[1] ? !me[1] : mt[0] && !me[0]) && !hold_m;
    end
    function automatic fwd_t from(input logic [4:0] r);
        if (n.v && n.u.wr && n.u.rd == r) from = F_XRES;
        else if (n.v && n.u.upd && r[4:3] == 2'b01 && n.u.ua == r[2:0]) from = F_XUPD;
        else if (x.v && x.u.wr && x.u.rd == r) from = F_WRES;
        else if (x.v && x.u.upd && r[4:3] == 2'b01 && x.u.ua == r[2:0]) from = F_WUPD;
        else from = F_FILE;
    endfunction
    assign mfa = from(m.u.ra);
    assign mfb = m.u.upd && m.u.rb == {2'b01, m.u.ua} ? F_NUPD : from(m.u.rb);          // ADDA (An)+,An adds to the new An

    // M2 ------------------------------------------------------------------------------------
    fwd_t nfa, nfb, nsf; logic n_sf, n_latched; logic [31:0] n_la, n_lb, n_ls; logic [31:0] sfx, opa_r, opb_r, sfv; logic [2:0] n_lane [4]; logic [3:0] n_keep; logic n_sx;
    always_ff @(posedge clk) begin
        if (!hold_m) begin
            n <= m; n.v <= m.v && !mconf; nl <= ml; n_upd <= m_upd;
            for (int j = 0; j < 4; j++) n_lane[j] <= ml.addr[2:0] + 3'(m.u.sz == 2'd2 ? 3 - j : m.u.sz == 2'd1 ? 1 - j : 0);
            n_keep <= m.u.sz == 2'd2 ? 4'hF : m.u.sz == 2'd1 ? 4'h3 : 4'h1; n_sx <= m.u.asx && m.u.sz == 2'd1;
            nfa <= mfa; nfb <= mfb; nsf <= msf; n_sf <= msfwd; n_latched <= 1'b0;
        end else if (!xhold && !n_latched) begin n_latched <= 1'b1; n_la <= opa_r; n_lb <= opb_r; n_ls <= sfv; end
        if (flush || rst) n.v <= 1'b0;
    end
    logic [63:0] n_line; logic n_direct, n_nc, n_wt, n_split, n_fault, n_late; logic [31:0] n_data, fault_at; logic [31:12] n_page, n_page4; logic [15:0] fault_ssw; logic [3:0] n_hit_e, n_hit_o;
    logic [31:0] n_raw, n_load;
    function automatic logic [31:0] fv(input fwd_t f, input logic [4:0] r);
        case (f)
            F_XRES: fv = x_res; F_WRES: fv = w_res; F_YRES: fv = y_res; F_ZRES: fv = z_res; F_XUPD: fv = x_upd; F_WUPD: fv = w_upd; F_NUPD: fv = n_upd;
            default: fv = gr[r];
        endcase
    endfunction
    always_comb begin
        for (int j = 0; j < 4; j++) n_raw[8 * j +: 8] = n_line[63 - 8 * n_lane[j] -: 8] & {8{n_keep[j]}};
        n_raw[31:16] = n_raw[31:16] | {16{n_sx && n_raw[15]}};
        opa_r = fv(nfa, n.u.ra); opb_r = fv(nfb, n.u.rb); sfv = fv(nsf, 5'd0);
        sfx = n_direct ? n_data : n_latched ? n_ls : sfv; if (n_sx) sfx[31:16] = {16{sfx[15]}};
        n_load = n_sf || n_direct ? sfx : n_raw;
    end

    // EX ------------------------------------------------------------------------------------
    typedef struct packed {logic nc, wt, split; logic [31:12] page, page4; logic [3:0] he, ho; logic fault, late; logic [31:0] at; logic [15:0] ssw;} way_t;
    way_t xi, wi;
    logic [31:0] alu_r, alu_y, md_r; logic fn, fv_, fc, fzo, fzu, fxw, md_n, md_z, md_v, md_c, md_x, md_t; logic cond, md_done, md_kept, md_go, md_busy, w_wait;
    always_ff @(posedge clk) begin
      if (!xhold) begin
        x <= n; x.v <= n.v && !mhold && !flush; xl <= nl; x_upd <= n_upd;
        xi <= '{nc: n_nc, wt: n_wt, split: n_split, page: n_page, page4: n_page4, he: n_hit_e, ho: n_hit_o, fault: n_fault, late: n_late, at: fault_at, ssw: fault_ssw};
        x_a <= n.u.a == S_MEM ? n_load : n.u.a == S_REG ? (n_latched ? n_la : opa_r) : n.u.imm;
        x_b <= n.u.b == S_MEM ? n_load : n.u.b == S_IMM ? n.u.imm : n_latched ? n_lb : opb_r;
        x_sz <= n.u.wl ? 2'd2 : n.u.sz;
        x_plain <= n.u.a == S_MEM && n.u.op == A_MOVE && n.u.wl; x_slow <= n.u.op[5];
        md_go <= n.u.op[5] && (!n_fault || n_late || (n.u.st && n.last && !n.u.ld)); md_busy <= 1'b0; md_kept <= 1'b0;
      end else begin md_busy <= 1'b1; md_kept <= md_kept || (md_done && md_busy); end
      if (rst) x.v <= 1'b0;                                          // even if it waits: a unit that was reset is never done
    end
    always_comb begin
        case (x.u.cc[3:1])
            3'd0: cond = 1'b1; 3'd1: cond = !cC && !z; 3'd2: cond = !cC; 3'd3: cond = !z; 3'd4: cond = !cV; 3'd5: cond = !cN; 3'd6: cond = cN == cV; default: cond = cN == cV && !z;
        endcase
        cond = x.u.fc ? md_r[0] : cond ^ x.u.cc[0];
    end
    fast68k_alu alu (.op(x.u.op), .sz(x_sz), .a(x_a), .b(x_b), .cond, .r(alu_r), .y(alu_y), .n(fn), .v(fv_), .c(fc), .z_other(fzo), .z_only(fzu), .x_we(fxw));
    logic sl_done, sl_t; logic [31:0] sl_r; wire x_fp = x.u.op == A_FPU;
    assign md_done = x_fp ? fp_done : sl_done; assign md_r = x_fp ? fp_r : sl_r; assign md_t = x_fp ? fp_t : sl_t;
    fast68k_slow md (.clk, .rst, .start(x.v && md_go && !md_busy && !x_fp), .op(x.u.op), .sz(x.u.sz), .a(x_a), .b(x_b), .imm(x.u.imm), .xi(cX), .zi(z),
        .done(sl_done), .res(sl_r), .n(md_n), .z(md_z), .v(md_v), .c(md_c), .xo(md_x), .trap(sl_t));
    logic w_new; always_ff @(posedge clk) w_new <= !xhold;            // W's first clock: EX may be waiting for just this instruction
    fast68k_fpu fpu (.clk, .rst, .p_v(w.v && w_new && (!w_exc || wx_done) && w.u.fk != FK_NONE), .p_k(w.u.fk), .p_i(w.u.imm[19:0]), .p_d(w_res), .p_pc(rpc),
        .start(x.v && md_go && !md_busy && x_fp), .g_i(x.u.imm[19:0]), .done(fp_done), .res(fp_r), .trap(fp_t),
        .full(fp_full), .idle(fp_idle), .serial(fp_serial), .pend(fp_pend), .vec(fp_vec), .taken(fp_taken), .frame(fp_frame));
    assign xhold = (x.v && md_go && !((md_done && md_busy) || md_kept)) || w_wait;
    wire [31:0] raw = alu_y | (md_go ? md_r : alu_r);               // md_go: alu_y is 0
    assign x_res = x.u.call && x.u.br == B_IND ? x.u.imm : x_sz == 2'd2 || x.u.st ? raw : x_sz == 2'd1 ? {x_b[31:16], raw[15:0]} : {x_b[31:8], raw[7:0]};
    logic x_taken, x_mis; logic w_mis; exc_t x_exc;
    always_comb begin
        x_taken = x.u.br == B_COND ? cond : x.u.br == B_DBCC ? !cond && x_b[15:0] != 0 : x.u.br != B_NONE;
        case (x.u.br)
            B_NONE:   x_mis = 1'b0;
            B_ALWAYS: x_mis = x.ptaken && x.tbad;
            B_IND:    x_mis = !x.ptaken || x.tgt != x_a[31:1];
            default:  x_mis = x_taken != x.ptaken || (x_taken && x.tbad);
        endcase
        x_exc = xi.fault ? X_DATA : x.u.tr == T_FETCH ? X_FETCH : x.u.tr == T_AGAIN ? X_AGAIN : x.u.tr == T_FP ? X_FP : x.u.tr == T_UNIT && md_t ? (x_fp ? X_FP : x.u.op == A_CHK || x.u.op == A_CMP2 ? X_CHK : X_DIV0) :
            x.u.tr == T_COND && cond ? X_TRAPV : x_taken && (x.u.br == B_IND ? x_a[0] : x.odd) ? X_ODD : X_NONE;
    end

    // A refused write that is an instruction's last step: the frame has the write, and the instruction is over.
    wire x_done = x.u.st && x.last && !x.u.probe && (!x.u.ld || xi.late);
    logic w_done; always_ff @(posedge clk) if (!xhold) w_done <= x_done;
    // W -------------------------------------------------------------------------------------
    exc_t w_x;
    assign wx = w.v ? w_x : X_NONE; assign w_exc = wx != X_NONE; assign wx_at = wi.at; assign wx_ssw = wi.ssw;
    assign wx_done = w_x == X_DATA && w_done;
    assign flush = w.v && w_mis && !xhold;
    assign w_pc = w_exc ? rpc : w_npc;
    assign rp_next = rp_c - 3'(w.v && w.u.call && !w_exc) + 3'(w.v && w.u.ret && !w_exc);
    // Traps come after the instruction, so An has moved; other exceptions undo what its earlier micro-operations did to An.
    wire w_keep = !w_exc || w_x inside {X_DIV0, X_CHK, X_TRAPV} || wx_done;
    logic undo; logic [2:0] undo_r; logic [31:0] undo_d;
    always_ff @(posedge clk) begin
        if (!xhold) begin
            w <= x; w.v <= x.v && !flush && !halted; w_res <= x_res; w_upd <= x_upd; wl <= xl; wi <= xi; w_x <= x_exc; w_mis <= x_mis || x_exc != X_NONE; w_taken <= x_taken;
            w_npc <= x.u.br == B_IND ? x_a[31:1] : x_taken ? x.tgt : x.fall;
            if (x.v && !flush && (!xi.fault || x_done) && x.u.tr != T_AGAIN && x.u.tr != T_FETCH) begin
                if (x.u.fl) begin
                    if (md_go) begin cN <= md_n; cV <= md_v; cC <= md_c; cZu <= 1'b1; cZo <= md_z; end
                    else begin
                        if (!fzu) begin cN <= fn; cV <= fv_; cC <= fc; end
                        cZo <= fzo; cZu <= fzu; if (!fzu) cR <= x_sz == 2'd2 ? raw : x_sz == 2'd1 ? {16'd0, raw[15:0]} : {24'd0, raw[7:0]};
                    end
                end
                if (x.u.flx) if (md_go) cX <= md_x; else if (fxw) cX <= fc;
            end
            if (w.v) begin
                if (w.u.upd && w_keep) gr[{2'b01, w.u.ua}] <= w_upd;
                if (w.u.wr && !w_exc) gr[w.u.rd] <= w_res;
                rp_c <= rp_next;
                // The first change counts: later steps move An on by another long word.
                if (w.last) undo <= 1'b0; else if (w.u.upd && !undo) begin undo <= 1'b1; undo_r <= w.u.ua; undo_d <= gr[{2'b01, w.u.ua}]; end
                if (w_exc) begin undo <= 1'b0; if (!w_keep && undo) gr[{2'b01, undo_r}] <= undo_d; end
                if (!w_exc && w.last || w_keep && w_exc) rpc <= w_npc;
            end
            y_res <= w_res; yl <= wl; y_st <= w.v && w.u.st && !w.u.probe && !w_exc; z_res <= y_res;
        end
        if (a7_we) gr[15] <= a7_d;
        if (ccr_we) begin cX <= ccr_d[4]; cN <= ccr_d[3]; cZu <= 1'b1; cZo <= ccr_d[2]; cV <= ccr_d[1]; cC <= ccr_d[0]; end
        if (rst) begin w.v <= 1'b0; rp_c <= '0; y_st <= 1'b0; undo <= 1'b0; rpc <= '0; end
    end
    // Branches teach the branch cache; a stale entry in the middle of an instruction is removed from ID.
    logic [31:1] w_last;
    always_ff @(posedge clk) if (!xhold) w_last <= x.fall - 31'd1;
    assign learn_busy = w.v && w.u.br != B_NONE && (w_taken || w.pmark) && !w.u.dumb && !w_exc;
    assign learn = (learn_busy && !xhold) || killing;
    assign learn_pc = learn_busy ? w_last : kill_pc;
    assign learn_target = w_taken ? w_npc : w.tgt;
    assign learn_kind = !learn_busy ? 2'd0 : w.u.ret ? 2'd3 : w.u.call ? 2'd2 : 2'd1;
    assign learn_ctr = !w.pmark || w.u.br == B_ALWAYS || w.u.br == B_IND ? 2'd2 + 2'(w.u.br != B_COND) : w_taken ? w.pctr + 2'(w.pctr != 2'd3) : w.pctr - 2'(w.pctr != 2'd0);

    fast68k_mem mem (.clk, .rst, .ag_at, .ag_at4, .hold_a, .hold_m, .m_st(m.u.st), .ml, .n_v(n.v), .n_ld(n.u.ld), .n_st(n.u.st), .n_probe(n.u.probe), .nl, .quiet(!x.v && !w.v && !y_st), .flush, .xhold, .busy(mhold),
        .n_line, .n_direct, .n_data, .n_hit_e, .n_hit_o, .n_nc, .n_wt, .n_page, .n_page4, .n_split, .n_fault, .n_late, .fault_at, .fault_ssw,
        .w_st(w.v && w.u.st && !w.u.probe && !w_exc), .w_nc(wi.nc), .w_wt(wi.wt), .w_split(wi.split), .wl, .w_page(wi.page), .w_page4(wi.page4), .w_hit_e(wi.he), .w_hit_o(wi.ho), .w_data(w_res), .w_wait,
        .mmu, .sup(tsup), .treq, .taddr, .tack, .tfault, .tany, .tpage, .cmd, .cmd_op, .cmd_scope, .cmd_at, .cmd_s, .cmd_done, .mmusr(cmd_sr), .look, .look_nc,
        .d_req, .d_we, .d_addr, .d_wdata, .d_ack, .d_valid, .d_data, .u_req, .u_we, .u_addr, .u_size, .u_wdata, .u_ack, .u_err, .u_rdata);
    assign retired = w.v && w.last && !xhold;
`ifdef VERILATOR
    logic [31:0] sim_npc; assign sim_npc = {w_npc, 1'b0};
`ifdef DBG
    always_ff @(posedge clk) begin
        if (issue || slow_go || sq_put || flush || redirect) $display("%t pc %h head %h x %h %h %h len %0d/%0d step %0d f%0d s%0d slow %0d put %0d(%h %h) sq s%0d k%0d ph%0d | flush %0d(%0d) redir %0d %h", $time, {pc, 1'b0}, head, ext[0], ext[1], ext[2], win_len, len, step, issue_f, issue_s, slow_go, sq_put, put_op, put_x[0], seq.s, seq.k, seq.ph, flush, wx, redirect, {redirect_pc, 1'b0});
        if (sq_pop) $display("%t   pop %h s%0d nw %0d d2 %h", $time, word, seq.s, seq.nw, gr[2]);
        if (w.v && !xhold) $display("%t      W wr %0d r%0d %h upd %0d a%0d %h st %0d @%h last %0d x%0d", $time, w.u.wr, w.u.rd, w_res, w.u.upd, w.u.ua, w_upd, w.u.st, wl.addr, w.last, wx);
    end
`endif
`endif
    always_ff @(posedge clk) events <= {1'b0, xhold, sq_busy && !hold_d && !flush, can && !win_v && !sq_busy, mhold, rrstall && !hold_a, flush, mconf};
endmodule
