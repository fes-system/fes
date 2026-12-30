// SPDX-License-Identifier: GPL-3.0-or-later
// The fast 680x0's floating-point unit: what a 68040 has in hardware. It runs beside the integer pipeline.
//
// W hands over an instruction once it is certain (p_*): its operand in long words, then the command. Conversion to the
// internal form takes three clocks; then the instruction waits in a queue until its registers are there. Results may come out of
// order, but registers and condition codes end up as if they had not. EX asks for what the integer side needs (start, g_*): numbers
// for memory, control registers, conditions, state frames. The answer waits for whatever it depends on.
//
// With an exception enabled in FPCR one instruction runs at a time (serial), and the next one takes the exception (pend). An
// instruction left to software is only captured, for the state frame that the 68040's support library reads.
module fast68k_fpu import fast68k_pkg::*; (
    input  logic        clk, rst,
    input  logic        p_v, input fk_t p_k, input logic [19:0] p_i, input logic [31:0] p_d, input logic [31:1] p_pc,
    input  logic        start, input logic [19:0] g_i, output logic done, output logic [31:0] res, output logic trap,
    output logic        full, idle, serial, pend, output logic [7:0] vec, input logic taken,   // taken: the exception has been
    output logic [1:0]  frame                                                                  // state: 0 idle, 1 unimplemented, 2 busy
);
    localparam logic signed [17:0] BIAS = 18'sd16383;
    // Control registers. exc: BSUN SNAN OPERR OVFL UNFL DZ INEX2 INEX1.
    logic [15:4] fpcr; logic [3:0] cc; logic [7:0] quot, exc; logic [4:0] acc; logic [31:0] fpiar; logic used;
    wire [7:0] en = fpcr[15:8];
    assign serial = en != 0;
    function automatic logic [4:0] accrue(input logic [7:0] x); accrue = {x[7] || x[6] || x[5], x[4], x[3] && x[1], x[2], x[1] || x[0] || x[4]}; endfunction
    function automatic logic [7:0] vector(input logic [7:0] x);
        vector = x[7] ? 8'd48 : x[6] ? 8'd54 : x[5] ? 8'd52 : x[4] ? 8'd53 : x[3] ? 8'd51 : x[2] ? 8'd50 : 8'd49;
    endfunction

    // An instruction on its way ---------------------------------------------------------------------
    typedef struct packed {logic v; fop_t op; logic [1:0] prec; logic mem; logic [2:0] src, dst; logic dy, wr, neg, abs, test, sgl, raw, cap;} ins_t;
    function automatic ins_t instruction(input logic [15:0] c, input fk_t k);
        logic [6:0] o; instruction = '0; instruction.v = 1'b1;
        o = c[6] ? {1'b0, c[5:3], 1'b0, c[1:0]} : c[6:0]; if (c[6] && c[5:0] inside {6'h01, 6'h05}) o = 7'h04;
        instruction.prec = c[6] ? (c[2] ? 2'd2 : 2'd1) : fpcr[7:6] == 2'd3 ? 2'd2 : fpcr[7:6];
        instruction.mem = c[14] || k == FK_RAW; instruction.src = c[12:10]; instruction.dst = c[9:7]; instruction.wr = 1'b1;
        case (o)
            7'h04: instruction.op = P_SQRT;
            7'h20: begin instruction.op = P_DIV; instruction.dy = 1'b1; end
            7'h22: begin instruction.op = P_ADD; instruction.dy = 1'b1; end
            7'h23: begin instruction.op = P_MUL; instruction.dy = 1'b1; end
            7'h24: begin instruction.op = P_DIV; instruction.dy = 1'b1; instruction.sgl = 1'b1; end
            7'h27: begin instruction.op = P_MUL; instruction.dy = 1'b1; instruction.sgl = 1'b1; end
            7'h28: begin instruction.op = P_ADD; instruction.dy = 1'b1; instruction.neg = 1'b1; end
            7'h38: begin instruction.op = P_CMP; instruction.dy = 1'b1; instruction.neg = 1'b1; instruction.wr = 1'b0; end
            7'h3A: begin instruction.op = P_PASS; instruction.test = 1'b1; instruction.wr = 1'b0; end
            7'h18: begin instruction.op = P_PASS; instruction.abs = 1'b1; end
            7'h1A: begin instruction.op = P_PASS; instruction.neg = 1'b1; end
            default: instruction.op = P_PASS;
        endcase
        if (k == FK_RAW) begin instruction.op = P_PASS; instruction.raw = 1'b1; instruction.neg = 1'b0; instruction.abs = 1'b0; instruction.wr = 1'b1; instruction.dy = 1'b0; end
        if (k == FK_CAP) begin                                       // both operands, and nothing happens; FMOVE to packed decimal: only what dst names
            instruction.cap = 1'b1; instruction.wr = 1'b0; instruction.dy = 1'b1;
            if (c[15:13] == 3'd3) begin instruction.mem = 1'b0; instruction.src = c[9:7]; end
        end
    endfunction
    logic [95:0] lat; ins_t i1, i2, i3, h, x; logic [2:0] f1; logic [15:0] cmdreg;
    logic again; logic [79:0] et;                                    // FRESTORE: the captured instruction is to run after all, with the operand of the frame
                                                                     // and its destination as it is in the registers: a frame for packed decimal has no destination
    always_ff @(posedge clk) begin
        i1 <= '0;
        if (p_v && p_k inside {FK_DATA, FK_GO, FK_RAW, FK_CAP}) lat <= {lat[63:0], p_d};
        if (p_v && p_k inside {FK_GO, FK_RAW, FK_CAP}) begin i1 <= instruction(p_i[15:0], p_k); f1 <= p_k == FK_RAW ? 3'd2 : p_i[12:10]; end
        if (again) begin i1 <= instruction({3'b010, 3'd2, cmdreg[9:0]}, FK_GO); f1 <= 3'd2; lat <= {et[79:64], 16'd0, et[63:0]}; end
        if (rst) i1.v <= 1'b0;
    end
    // Conversion: fields, then leading zeros, then the shift.
    fnum_t u1, n2, n3, qh; logic [5:0] lz2; logic none2; logic [31:0] int1;
    assign int1 = f1 == 3'd4 ? 32'(signed'(lat[15:0])) : f1 == 3'd6 ? 32'(signed'(lat[7:0])) : lat[31:0];
    always_comb begin
        u1 = '0;
        case (f1)
            3'd1: begin
                u1.s = lat[31]; u1.e = 18'(lat[30:23]) + 18'h3F80 + 18'(lat[30:23] == 0); u1.m = {lat[30:23] != 0, lat[22:0], 40'd0};
                u1.i = &lat[30:23] && lat[22:0] == 0; u1.n = &lat[30:23] && lat[22:0] != 0;
            end
            3'd5: begin
                u1.s = lat[63]; u1.e = 18'(lat[62:52]) + 18'h3C00 + 18'(lat[62:52] == 0); u1.m = {lat[62:52] != 0, lat[51:0], 11'd0};
                u1.i = &lat[62:52] && lat[51:0] == 0; u1.n = &lat[62:52] && lat[51:0] != 0;
            end
            3'd2, 3'd3, 3'd7: begin
                u1.s = lat[95]; u1.e = 18'(lat[94:80]); u1.m = lat[63:0];
                u1.i = &lat[94:80] && lat[62:0] == 0; u1.n = &lat[94:80] && lat[62:0] != 0;
            end
            default: begin u1.s = int1[31]; u1.e = BIAS + 18'sd31; u1.m = {int1[31] ? -int1 : int1, 32'd0}; end
        endcase
    end
    logic [5:0] lz; logic none;
    always_comb begin lz = '0; none = 1'b1; for (int k = 0; k < 64; k++) if (u1.m[k]) begin lz = 6'(63 - k); none = 1'b0; end end
    always_ff @(posedge clk) begin
        i2 <= i1; n2 <= u1; lz2 <= u1.i || u1.n ? 6'd0 : lz; none2 <= none && !u1.n && !u1.i;
        i3 <= i2; n3 <= n2; n3.m <= n2.i ? '0 : n2.m << lz2; n3.e <= n2.i || n2.n ? 18'sh7FFF : n2.e - 18'(lz2); n3.z <= none2;
        if (rst) begin i2.v <= 1'b0; i3.v <= 1'b0; end
    end

    // Queue and registers ---------------------------------------------------------------------------
    localparam int W = $bits(ins_t) + $bits(fnum_t);
    // The chip still writes a word of its small memories in the clock after the edge, so such a read may give anything: the queue
    // leaves that clock out (written), and the registers, which can't wait, are flip-flops.
    (* ramstyle = "MLAB, no_rw_check" *) logic [W-1:0] queue [16];
    (* ramstyle = "logic" *) fnum_t regs [8];
    logic [3:0] wp, rp, written; logic [4:0] waiting; logic [3:0] flying; logic [7:0] busy;       // waiting: from W to the registers
    wire empty = wp == rp;
    logic leave, clearing; logic [2:0] clr;
    wire go = h.v && (h.mem || !busy[h.src]) && !((h.dy || h.wr) && busy[h.dst]) && (!x.v || leave);
    wire bypass = i3.v && empty && (!h.v || go);
    always_ff @(posedge clk) if (i3.v && !bypass) queue[wp] <= {i3, n3};
    always_ff @(posedge clk) begin
        if (i3.v && !bypass) wp <= wp + 4'd1;
        if (!h.v || go) begin
            if (empty) begin h <= i3; qh <= n3; end else begin
                {h, qh} <= queue[rp];
                if (written == rp) h.v <= 1'b0; else rp <= rp + 4'd1;
            end
        end
        written <= wp;
        waiting <= waiting + 5'(p_v && p_k inside {FK_GO, FK_RAW, FK_CAP}) + 5'(again) - 5'(go);
        full <= waiting >= 5'd6;                                     // six more may be between RR and here
        if (rst) begin wp <= '0; rp <= '0; written <= '0; h.v <= 1'b0; waiting <= '0; full <= 1'b0; end
    end
    // What EX wants is read when nothing else wants the registers.
    logic g_read; logic [19:0] gi; wire [2:0] raddr = g_read ? gi[9:7] : h.src;
    fnum_t xa, xb; logic we; logic [2:0] wa; fnum_t wd;
    always_ff @(posedge clk) begin
        if (we) regs[wa] <= wd;
    end
    wire fnum_t src_q = regs[raddr]; wire fnum_t dst_q = regs[h.dst];

    // Into the arithmetic, or straight to the register if a move has nothing to round.
    typedef struct packed {logic out, wr, cmp; logic [2:0] dst; logic [6:0] id;} tag_t;
    function automatic logic plain(input fnum_t v, input logic [1:0] p);
        plain = v.z || v.i || (v.n ? v.m[62] : p == 2'd0 ? !v.e[17] :
            p == 2'd1 ? v.m[39:0] == 0 && v.e >= 18'sh3F81 && v.e <= 18'sh407E : v.m[10:0] == 0 && v.e >= 18'sh3C01 && v.e <= 18'sh43FE);
    endfunction
    fnum_t xs; logic ready, ready_div, r_done; fnum_t r; tag_t r_tag, x_tag; logic snan, operr, ovfl, unfl, dz, inex; logic [6:0] id, last_id; logic last_ok;
    always_comb begin
        xs = xb;
        if (!xb.n) xs.s = !x.abs && (xb.s ^ x.neg);
    end
    wire quick = x.v && x.op == P_PASS && !x.cap && (x.raw || (x.test ? !(xb.n && !xb.m[62]) : plain(xb, x.prec)));
    wire slow = x.v && !quick && !x.cap;
    logic g_wants;
    wire x_start = slow && ready && !g_wants && (ready_div || !(x.op inside {P_DIV, P_SQRT}));
    logic cap_done;
    assign leave = quick ? !r_done && !clearing : x.cap ? cap_done : x_start;
    // EX's side of it
    typedef enum logic [2:0] {G_IDLE, G_WAIT, G_LOOK, G_RUN, G_PACK} gst_t;
    gst_t g; fnum_t o; logic g_start; logic [7:0] ox; logic bs;
    wire [2:0] fmt = gi[12:10]; wire g_int = fmt inside {3'd0, 3'd4, 3'd6};
    assign g_start = g == G_RUN && g_wants && ready;
    tag_t g_tag; assign g_tag = '{out: 1'b1, wr: 1'b0, cmp: 1'b0, dst: 3'd0, id: 7'd0};
    assign x_tag = '{out: 1'b0, wr: x.wr, cmp: x.op == P_CMP, dst: x.dst, id: id};
    fast68k_fpa #(.TAG($bits(tag_t))) fpa (.clk, .rst, .start(x_start || g_start), .op(!g_wants ? x.op : g_int ? P_INT : P_PASS),
        .prec(!g_wants ? (x.test ? 2'd0 : x.sgl ? 2'd1 : x.prec) : fmt == 3'd1 ? 2'd1 : fmt == 3'd5 ? 2'd2 : 2'd0), .mode(fpcr[5:4]), .wide(!g_wants && (x.test || x.sgl)), .isz(fmt == 3'd6 ? 2'd0 : fmt == 3'd4 ? 2'd1 : 2'd2),
        .a(xa), .b(g_wants ? o : xs), .keep(g_wants), .tag(g_wants ? g_tag : x_tag), .ready, .ready_div, .done(r_done), .r, .r_tag, .snan, .operr, .ovfl, .unfl, .dz, .inex);
    wire [7:0] rx = {1'b0, snan, operr, ovfl, unfl, dz, inex, 1'b0};
    wire r_reg = r_done && !r_tag.out;                               // an instruction's result
    wire hold_back = (rx & en & 8'b01100100) != 0;                   // an enabled SNAN, OPERR or DZ leaves the register alone
    assign we = clearing || (r_reg ? r_tag.wr && !hold_back : quick && x.wr);
    assign wa = clearing ? clr : r_reg ? r_tag.dst : x.dst;
    always_comb begin
        wd = r_reg ? r : xs;
        if (clearing) wd = '{s: 1'b0, z: 1'b0, i: 1'b0, n: 1'b1, e: 18'sh7FFF, m: '1};
    end
    wire q_go = quick && leave;
    always_ff @(posedge clk) begin
        if (!x.v || leave) begin x <= h; x.v <= go; xa <= dst_q; xb <= h.mem ? qh : src_q; end
        else if (x.cap) begin                                        // the frame wants what is denormal the way memory has it
            if (xa.e[17] && !xa.z) begin xa.m <= xa.m >> 1; xa.e <= xa.e + 18'd1; end
            if (xb.e[17] && !xb.z) begin xb.m <= xb.m >> 1; xb.e <= xb.e + 18'd1; end
        end
        if (r_reg && r_tag.wr) busy[r_tag.dst] <= 1'b0;
        if (q_go && x.wr) busy[x.dst] <= 1'b0;
        if (go && h.wr) busy[h.dst] <= 1'b1;
        flying <= flying + 4'(x_start) - 4'(r_reg);
        if (rst) begin x.v <= 1'b0; busy <= '0; flying <= '0; end
    end
    wire cap_ready = x.v && x.cap && !(xa.e[17] && !xa.z) && !(xb.e[17] && !xb.z);
    assign cap_done = cap_ready;

    // Results: condition codes and exceptions belong to the youngest instruction. ---------------------
    logic clear_req;
    wire quiet = waiting == 0 && !x.v && flying == 0 && !clearing;
    wire out_commit = p_v && p_k == FK_COMMIT && !p_i[19];
    logic [79:0] ft; logic [7:0] stag, dtag; logic e1, resume; logic [7:0] shadow;
    function automatic logic [79:0] image(input fnum_t v); image = {v.s, v.z ? 15'd0 : v.i || v.n ? 15'h7FFF : v.e[14:0], v.m}; endfunction
    function automatic logic [7:0] kindof(input fnum_t v);
        kindof = v.z ? 8'h30 : v.i ? 8'h40 : v.n ? 8'h60 : {!v.m[63], 2'b00, v.e <= BIAS, 4'd0};
    endfunction
    logic [7:0] fx; logic fnew; fnum_t fv;                            // what just finished
    assign fnew = r_reg || (q_go && !x.raw); assign fx = r_reg ? rx : 8'd0; assign fv = r_reg ? r : xs;
    logic x_old;                                                      // x waited longer than a younger FMOVE to memory took
    wire mine = r_reg ? last_ok && r_tag.id == last_id : !x_old;
    always_ff @(posedge clk) if (rst || !x.v || leave) x_old <= 1'b0; else if (out_commit) x_old <= 1'b1;
    logic mine_cc; logic [6:0] cc_id; assign mine_cc = !r_reg || r_tag.id == cc_id;
    always_ff @(posedge clk) begin
        again <= 1'b0;
        if ((x_start || (q_go && !x.raw))) begin id <= id + 7'd1; last_id <= id; cc_id <= id; last_ok <= !x_old; end
        if (fnew) begin
            if (mine) exc <= fx;
            if (mine_cc) cc <= {fv.s, fv.z, fv.i && !(r_reg && r_tag.cmp), fv.n};
            acc <= acc | accrue(fx);
            if ((fx & en) != 0) begin pend <= 1'b1; vec <= vector(fx & en); frame <= 2'd1; e1 <= 1'b1; et <= image(fv); ft <= image(fv); stag <= kindof(fv); dtag <= kindof(fv); end
        end
        if (p_v && p_k inside {FK_GO, FK_CAP}) begin fpiar <= {p_pc, 1'b0}; cmdreg <= p_i[15:0]; end
        if (out_commit) begin                                        // FMOVE to memory
            fpiar <= {p_pc, 1'b0}; cmdreg <= p_i[15:0]; exc <= ox; acc <= acc | accrue(ox) | (fnew ? accrue(fx) : 5'd0); last_ok <= 1'b0;
            if ((ox & en) != 0) begin pend <= 1'b1; vec <= vector(ox & en); frame <= 2'd1; e1 <= 1'b1; et <= image(o); ft <= image(o); stag <= kindof(o); dtag <= kindof(o); end
        end
        if ((p_v && p_k == FK_COMMIT && p_i[19] && bs) || (taken && !pend)) begin exc[7] <= 1'b1; acc[4] <= 1'b1; end      // a condition met a NaN
        if (taken) begin pend <= 1'b0; if (!pend) begin frame <= 2'd1; e1 <= 1'b1; end end
        if (p_v && p_k != FK_FRAME) used <= 1'b1;
        // Left to software
        if (x.v && x.cap && cap_done) begin
            exc <= {1'b0, cmdreg[15:13] == 3'd3 && xb.n && !xb.m[62], 6'd0}; last_ok <= 1'b0;
            frame <= cmdreg[15:13] != 3'd3 && !(x.mem && cmdreg[12:10] == 3'd3 && hw(cmdreg[6:0])) ? 2'd1 : 2'd2; e1 <= x.mem && cmdreg[12:10] == 3'd3;
            et <= image(xb); ft <= image(xa); stag <= kindof(xb); dtag <= kindof(xa);
            if (x.mem && cmdreg[12:10] == 3'd3) begin et <= {lat[79:64], lat[63:0]}; ft[31:0] <= lat[95:64]; end       // packed decimal, as it came
        end
        // State frames
        if (p_v && p_k == FK_CTL) case (p_i[1:0])
            2'd0: fpcr <= p_d[15:4];
            2'd1: begin cc <= p_d[27:24]; quot <= p_d[23:16]; exc <= p_d[15:8]; acc <= p_d[7:3]; end
            default: fpiar <= p_d;
        endcase
        clear_req <= 1'b0;
        if (p_v && p_k == FK_FRAME) case (p_i[4:0])
            5'd2: resume <= p_d[31:24] == 8'hFE;
            5'd9: shadow <= p_d[15:8];
            5'd16: cmdreg <= p_d[31:16];
            5'd18: e1 <= p_d[26] || p_d[25];
            5'd22: et[79:64] <= p_d[31:16]; 5'd23: et[63:32] <= p_d; 5'd24: et[31:0] <= p_d;
            5'd28: begin resume <= 1'b0; shadow <= exc; e1 <= 1'b0; frame <= 2'd0; pend <= 1'b0; used <= 1'b1; end      // FRESTORE begins; an idle frame
            5'd29: begin frame <= 2'd0; e1 <= 1'b0; pend <= 1'b0; end                                          // FSAVE is over
            5'd30: begin fpcr <= '0; cc <= '0; quot <= '0; exc <= '0; acc <= '0; fpiar <= '0; used <= 1'b0; clear_req <= 1'b1; frame <= 2'd0; e1 <= 1'b0; pend <= 1'b0; end     // a null frame
            5'd31: if (resume) again <= 1'b1;
                   else if (e1 && (shadow & en) != 0) begin pend <= 1'b1; vec <= vector(shadow & en); frame <= 2'd1; end
            default: ;
        endcase
        if (clear_req) begin clearing <= 1'b1; clr <= '0; end else if (clearing) begin clr <= clr + 3'd1; if (clr == '1) clearing <= 1'b0; end
        if (rst) begin
            fpcr <= '0; cc <= '0; quot <= '0; exc <= '0; acc <= '0; fpiar <= '0; used <= 1'b0; clear_req <= 1'b1; clearing <= 1'b0; pend <= 1'b0; frame <= 2'd0; e1 <= 1'b0; id <= '0; last_ok <= 1'b0;
            again <= 1'b0; resume <= 1'b0;
        end
    end

    // Answers for EX. g_i: [19:16] what, below it the command. -----------------------------------------
    logic truth; logic [95:0] word; logic [31:0] saved;
    always_comb begin
        case (gi[3:0])
            4'h0: truth = 1'b0; 4'h1: truth = cc[2]; 4'h2: truth = !(cc[0] || cc[2] || cc[3]); 4'h3: truth = cc[2] || !(cc[0] || cc[3]);
            4'h4: truth = cc[3] && !(cc[0] || cc[2]); 4'h5: truth = cc[2] || (cc[3] && !cc[0]); 4'h6: truth = !(cc[0] || cc[2]); 4'h7: truth = !cc[0];
            4'h8: truth = cc[0]; 4'h9: truth = cc[0] || cc[2]; 4'hA: truth = cc[0] || !(cc[3] || cc[2]); 4'hB: truth = cc[0] || cc[2] || !cc[3];
            4'hC: truth = cc[0] || (cc[3] && !cc[2]); 4'hD: truth = cc[0] || cc[2] || cc[3]; 4'hE: truth = !cc[2]; default: truth = 1'b1;
        endcase
        case (gi[4:0])                                               // as in a busy frame; the unimplemented one is its end
            5'd0:  saved = frame == 2'd0 ? {used ? 8'h41 : 8'h00, 24'd0} : 32'h41600000;
            5'd12: saved = frame == 2'd1 ? 32'h41300000 : 32'd0;
            5'd15: saved = {stag, 24'd0}; 5'd16: saved = {cmdreg, 16'd0}; 5'd17: saved = {dtag, 24'd0};
            5'd18: saved = {5'd0, e1, 26'd0};
            5'd19: saved = {ft[79:64], 16'd0}; 5'd20: saved = ft[63:32]; 5'd21: saved = ft[31:0];
            5'd22: saved = {et[79:64], 16'd0}; 5'd23: saved = et[63:32]; 5'd24: saved = et[31:0];
            default: saved = 32'd0;
        endcase
    end
    assign g_read = g == G_WAIT && waiting == 0;
    wire g_x = fmt == 3'd2 || gi[18];                                 // the extended format; FMOVEM always
    wire g_den = o.e[17] && !o.z && !o.i && !o.n;
    logic [14:0] oe_s, oe_d; assign oe_s = 15'(o.e - 18'h3F80); assign oe_d = 15'(o.e - 18'h3C00);
    always_ff @(posedge clk) begin
        done <= 1'b0;
        if (start) begin
            g <= G_WAIT; gi <= g_i; trap <= 1'b0; g_wants <= 1'b0; bs <= 1'b0;
        end else case (g)
            G_WAIT: case (gi[19:16])
                4'd0, 4'd4: if (waiting == 0 && !busy[gi[9:7]] && !clearing) begin o <= src_q; ox <= '0; g <= G_LOOK; end
                4'd1, 4'd5: begin res <= word[63:32]; done <= 1'b1; g <= G_IDLE; end
                4'd2, 4'd6: begin res <= word[31:0]; done <= 1'b1; g <= G_IDLE; end
                default: if (quiet) begin
                    done <= 1'b1; g <= G_IDLE;
                    case (gi[19:16])
                        4'd8: case (gi[1:0]) 2'd0: res <= {16'd0, fpcr, 4'd0}; 2'd1: res <= {4'd0, cc, quot, exc, acc, 3'd0}; default: res <= fpiar; endcase
                        4'd9: res <= saved;
                        default: begin res <= gi[16] ? {32{truth}} : {31'd0, truth}; bs <= gi[4] && cc[0]; trap <= gi[4] && cc[0] && en[7]; end
                    endcase
                end
            endcase
            G_LOOK:
                if (gi[18] || (g_x && !(o.n && !o.m[62]))) begin
                    if (g_den) begin o.m <= o.m >> 1; o.e <= o.e + 18'd1; end else g <= G_PACK;
                end else if (!g_int && !g_x && plain(o, fmt == 3'd1 ? 2'd1 : 2'd2)) g <= G_PACK;
                else begin g_wants <= 1'b1; g <= G_RUN; end
            G_RUN: begin
                if (g_start) g_wants <= 1'b0;
                if (r_done && r_tag.out) begin o <= r; ox <= rx; g <= G_PACK; end
            end
            G_PACK: begin
                g <= G_IDLE; done <= 1'b1;
                if (gi[18] || g_x) begin word <= {o.s, o.z ? 15'd0 : o.i || o.n ? 15'h7FFF : o.e[14:0], 16'd0, o.m}; res <= {o.s, o.z ? 15'd0 : o.i || o.n ? 15'h7FFF : o.e[14:0], 16'd0}; end
                else if (g_int) res <= o.m[31:0];
                else if (fmt == 3'd1) res <= {o.s, o.i || o.n ? 8'hFF : o.z || !o.m[63] ? 8'd0 : oe_s[7:0], o.m[62:40]};
                else begin res <= {o.s, o.i || o.n ? 11'h7FF : o.z || !o.m[63] ? 11'd0 : oe_d[10:0], o.m[62:43]}; word[63:32] <= o.m[42:11]; end
            end
            default: ;
        endcase
        if (rst) begin g <= G_IDLE; g_wants <= 1'b0; end
    end
    assign idle = quiet && g == G_IDLE;
endmodule
