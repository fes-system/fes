// SPDX-License-Identifier: GPL-3.0-or-later
// Fetch: 16 KiB four-way cache with the instruction lengths beside the words, 512-entry branch cache, return stack,
// and a queue of 16 words.
//   A  the fetch address is at the RAMs   B  tags and branch cache compare; a predicted branch redirects A
//   C  way select, and into the queue
// The cache holds logical addresses. A line's translation is asked for when it is filled.
module fast68k_front import fast68k_pkg::*; #(parameter bit PREDICT = 1'b1) (
    input  logic        clk, rst,
    input  logic        redirect, input logic [31:1] redirect_pc,
    input  logic        restore,                                    // the return stack's pointer, too
    input  logic [2:0]  ras_restore, input logic ras_push, input logic [31:1] ras_ret,
    input  logic        sup, cache_on,                             // both change only while nothing is fetched
    input  logic        clear, output logic clearing,                // forget every line
    // The window: a whole instruction in registers, the lengths assuming short index words. ID drops it, shifts its
    // extension words or, for a long index word, has it read again with the right length.
    output logic        win_v, output logic [15:0] win_op, output logic [15:0] win_x [5], output logic [3:0] win_pre, output logic [3:0] win_len,
    output logic [5:0]  win_mark,                                    // a predicted branch ends at this word
    output logic [31:1] mark_target, output logic [1:0] mark_ctr, output logic mark_taken,
    input  logic        drop, skip, input logic [1:0] skip_n, input logic redo, input logic [2:0] redo_len, input logic take_mark,
    // The sequencer gives back all but the first word (redo with length 1), holds the window and takes word by word.
    // It may put an instruction into the window.
    input  logic        hold, pop, output logic word_v, word_mark, output logic [15:0] word,
    input  logic        put, input logic [15:0] put_op, input logic [15:0] put_x [3], input logic [3:0] put_len,
    output logic        starved, output logic [31:1] starved_at,     // no more words: the access was refused
    output logic        cut, output logic [2:0] cut_at,              // but a stale branch inside the instruction, at this word, led there
    // Learning, from retired branches.
    input  logic        learn, input logic [31:1] learn_pc, learn_target, input logic [1:0] learn_kind, learn_ctr,
    // Translations and line reads.
    output logic        treq, tsup, output logic [31:5] taddr, input logic tack, tfault, tany, input logic [31:12] tpage,
    output logic        mreq, output logic [31:5] maddr, input logic mack, mnc, input logic mvalid, input logic [63:0] mdata     // mnc: do not keep this line
);
    typedef struct packed {logic v; logic [31:3] pc; logic [1:0] first;} fetch_t;
    logic [31:1] fpc; logic va;
    fetch_t b, c;
    logic go, miss, refilling, left;
    // RAMs --------------------------------------------------------------------------------
    logic [79:0] way [4]; logic [22:0] tag [4]; logic [3:0] hit;
    logic fill_we; logic [1:0] fill_beat, victim; logic [31:5] fill_line; logic [79:0] fill_data; logic tag_we; logic tag_v;
    logic [6:0] sweep, last_set; logic fill_any, last_v; logic [1:0] last_way;
    logic drop_last;
    wire [6:0] tag_wa = clearing ? sweep : drop_last ? last_set : fill_line[11:5];
    for (genvar i = 0; i < 4; i++) begin : g
        fast68k_ram #(9, 40) even (.clk, .we(fill_we && victim == 2'(i)), .wa({fill_line[11:5], fill_beat}), .wd(fill_data[79:40]), .ra(fpc[11:3]), .q(way[i][79:40]));
        fast68k_ram #(9, 40) odd  (.clk, .we(fill_we && victim == 2'(i)), .wa({fill_line[11:5], fill_beat}), .wd(fill_data[39:0]), .ra(fpc[11:3]), .q(way[i][39:0]));
        fast68k_ram #(7, 23) tags (.clk, .we(clearing || (drop_last ? last_way == 2'(i) : tag_we && victim == 2'(i))), .wa(tag_wa),
            .wd({tag_v && !clearing && !drop_last, fill_any, tsup, fill_line[31:12]}), .ra(fpc[11:5]), .q(tag[i]));
        assign hit[i] = tag[i][22] && (tag[i][21] || tag[i][20] == sup) && tag[i][19:0] == b.pc[31:12];
    end
    // Branch cache: one entry for eight bytes of code. Kind 0 nothing, 1 branch, 2 call, 3 return.
    typedef struct packed {logic [7:0] tag; logic [31:1] target; logic [1:0] at, kind, ctr;} btb_t;
    btb_t be; logic bhit, btaken; logic [31:1] ras [8]; logic [2:0] rp; logic [31:1] btarget;
    fast68k_ram #(9, $bits(btb_t)) btb (.clk, .we(learn), .wa(learn_pc[11:3]), .wd({learn_pc[19:12], learn_target, learn_pc[2:1], learn_kind, learn_ctr}),
        .ra(fpc[11:3]), .q(be));
    logic predict; always_ff @(posedge clk) predict <= PREDICT && cache_on;
    assign bhit = predict && b.v && be.kind != 0 && be.tag == b.pc[19:12] && be.at >= b.first;
    assign btaken = bhit && be.ctr[1];
    assign btarget = be.kind == 2'd3 ? ras[rp] : be.target;
    // A to C ------------------------------------------------------------------------------
    logic c_mark, c_taken; logic [1:0] c_at, c_ctr; logic [31:1] c_target; logic [3:0] c_hit; logic [79:0] c_way [4];
    logic [4:0] cnt, occ; logic refused;                              // words in the queue; and with the window's, which may come back
    assign go = occ + 5'({b.v, 2'b00}) + 5'({c.v, 2'b00}) <= 5'd12;
    wire c_miss = c.v && c_hit == 0;
    assign va = go && !miss && !c_miss && !clearing && !drop_last;
    always_ff @(posedge clk) begin
        if (va) fpc <= {fpc[31:3] + 29'd1, 2'b00};
        b <= '{v: va, pc: fpc[31:3], first: fpc[2:1]};
        if (btaken) begin fpc <= btarget; b.v <= 1'b0; end
        c <= b; c_hit <= hit; for (int i = 0; i < 4; i++) c_way[i] <= way[i];
        c_mark <= bhit; c_taken <= btaken; c_at <= be.at; c_ctr <= be.ctr; c_target <= btarget;
        if (btaken && be.kind == 2'd2) begin ras[rp - 3'd1] <= {b.pc, be.at} + 31'd1; rp <= rp - 3'd1; end
        if (btaken && be.kind == 2'd3) rp <= rp + 3'd1;
        if (c_miss || miss) begin b.v <= 1'b0; c.v <= 1'b0; end
        if (c_miss) begin fpc <= {c.pc, c.first}; miss <= 1'b1; end
        if (tag_we && tag_v || treq && tack && tfault && left) miss <= 1'b0;     // left: the program has jumped away since
        if (redirect) begin
            fpc <= redirect_pc; b.v <= 1'b0; c.v <= 1'b0;
            if (restore) rp <= ras_restore; else if (ras_push) rp <= rp - 3'd1;
            if (ras_push) ras[restore ? ras_restore : rp - 3'd1] <= ras_ret;
            if (!refilling || (treq && tack && tfault)) miss <= 1'b0;
        end
        if (rst) begin fpc <= '0; b.v <= 1'b0; c.v <= 1'b0; miss <= 1'b1; rp <= '0; end      // the reset sequence ends with a redirect
    end
    // Refill: the translation, then four beats of eight bytes, each a clock in the length decoder first.
    // With the cache off, or if the machine says so, a line serves until the next one is needed or the program jumps.
    logic asked, known, lone; logic [1:0] beat; logic [63:0] beat_q; logic beat_v, last_q; logic [31:12] page; logic stale;
    always_comb for (int k = 0; k < 4; k++) fill_data[79 - 20 * k -: 20] = {predecode(beat_q[63 - 16 * k -: 16]), beat_q[63 - 16 * k -: 16]};
    assign treq = refilling && !known; assign taddr = fill_line;
    assign mreq = refilling && known && !asked; assign maddr = {page, fill_line[11:5]};
    assign fill_we = beat_v;
    assign tag_we = (beat_v && last_q) || (refilling && !asked); assign tag_v = beat_v;
    assign drop_last = last_v && !tag_we && (redirect || stale || c_miss);
    always_ff @(posedge clk) begin
        beat_q <= mdata; beat_v <= mvalid; fill_beat <= beat; last_q <= beat == 2'd3;
        if (c_miss && !refilling && !redirect && !refused) begin
            refilling <= 1'b1; asked <= 1'b0; known <= 1'b0; beat <= '0; fill_line <= c.pc[31:5]; victim <= victim + 2'd1; tsup <= sup; starved_at <= {c.pc, c.first};
        end
        if (treq && tack) begin
            known <= !tfault; page <= tpage; fill_any <= tany;
            if (tfault) begin refilling <= 1'b0; refused <= !left; end
        end
        if (mreq && mack) begin asked <= 1'b1; lone <= mnc || !cache_on; end
        if (mvalid) beat <= beat + 2'd1;
        if (drop_last) begin last_v <= 1'b0; stale <= 1'b0; end
        if (beat_v && last_q) begin refilling <= 1'b0; last_v <= lone; last_way <= victim; last_set <= fill_line[11:5]; stale <= redirect || left; left <= 1'b0; end
        else if (redirect && refilling) left <= 1'b1;
        if (!refilling) left <= 1'b0;
        if (redirect) refused <= 1'b0;
        if (clear) begin clearing <= 1'b1; sweep <= '0; end
        else if (clearing && !refilling) begin sweep <= sweep + 7'd1; if (sweep == '1) clearing <= 1'b0; end
        if (rst) begin refilling <= 1'b0; asked <= 1'b0; known <= 1'b0; beat_v <= 1'b0; victim <= '0; refused <= 1'b0; clearing <= 1'b1; sweep <= '0; last_v <= 1'b0; stale <= 1'b0; left <= 1'b0; end
    end
    // The queue ---------------------------------------------------------------------------
    logic [20:0] q [16]; logic [3:0] hp, tp, win_hp;
    logic [79:0] sel; logic [2:0] nw;
    always_comb begin
        sel = '0; for (int i = 0; i < 4; i++) if (c_hit[i]) sel |= c_way[i];
        nw = c_taken ? 3'(c_at) - 3'(c.first) + 3'd1 : 3'd4 - 3'(c.first);
    end
    wire push = c.v && c_hit != 0;
    // Marks: the branches that the branch cache knows, in order. The queue has a bit where each ends.
    typedef struct packed {logic taken; logic [1:0] ctr; logic [31:1] target;} mark_t;
    mark_t mq [8]; logic [2:0] mh, mt;
    logic forced; logic [2:0] flen, len;
    assign len = forced ? flen : {q[hp][18:17], q[hp][16] || q[hp][18:16] == 0};
    wire take = cnt != 0 && cnt >= 5'(len) && (!win_v || drop) && !redo && !hold;
    assign word_v = cnt != 0 && hold && !win_v; assign word = q[hp][15:0]; assign word_mark = q[hp][20];
    logic dry, dry_q;
    assign dry = refused && !win_v && !c.v && !b.v && (cnt == 0 || (!hold && cnt < 5'(len)));
    assign starved = dry && dry_q;
    always_ff @(posedge clk) begin                                   // cut comes with starved, from a register
        dry_q <= dry; cut <= 1'b0;
        for (int k = 5; k >= 0; k--) if (q[hp + 4'(k)][20] && 5'(k) < cnt) begin cut <= dry && !redirect && !rst; cut_at <= 3'(k); end
    end
    always_ff @(posedge clk) begin
        for (int i = 0; i < 16; i++) begin
            logic [1:0] s; logic [3:0] d; s = 2'(i) - tp[1:0] + c.first; d = 4'(i) - tp;
            if (push && d < 4'(nw)) q[i] <= {c_mark && s == c_at, sel[79 - 20 * s -: 20]};
        end
        if (push) tp <= tp + 4'(nw);
        if (take) begin
            hp <= hp + 4'(len); win_hp <= hp; win_op <= q[hp][15:0]; win_pre <= q[hp][19:16]; win_len <= 4'(len); forced <= 1'b0;
            for (int k = 0; k < 5; k++) win_x[k] <= q[hp + 4'(k) + 4'd1][15:0];
            for (int k = 0; k < 6; k++) win_mark[k] <= q[hp + 4'(k)][20];
        end else if (put) begin
            win_op <= put_op; for (int k = 0; k < 3; k++) win_x[k] <= put_x[k];
            win_len <= put_len; win_mark <= '0; win_pre <= 4'd1;
        end else if (skip) for (int k = 0; k < 5; k++) win_x[k] <= 3'(k) + 3'(skip_n) < 3'd5 ? win_x[3'(k) + 3'(skip_n)] : win_x[k];
        win_v <= take || put || (win_v && !drop && !redo);
        if (redo) begin hp <= win_hp + (hold ? 4'd1 : 4'd0); forced <= !hold; flen <= redo_len; end
        if (pop) hp <= hp + 4'd1;
        cnt <= cnt + (push ? 5'(nw) : 5'd0) - (take ? 5'(len) : 5'd0) + (redo ? 5'(win_len) - 5'(hold) : 5'd0) - 5'(pop);
        occ <= occ + (push ? 5'(nw) : 5'd0) - (drop && win_v ? 5'(win_len) : 5'd0) - (redo && hold ? 5'd1 : 5'd0) - 5'(pop) + (put ? 5'(put_len) : 5'd0);
        if (push && c_mark) begin mq[mt] <= '{taken: c_taken, ctr: c_ctr, target: c_target}; mt <= mt + 3'd1; end
        if (take_mark) mh <= mh + 3'd1;
        if (rst || redirect) begin hp <= '0; tp <= '0; cnt <= '0; occ <= '0; mh <= '0; mt <= '0; win_v <= 1'b0; forced <= 1'b0; end
    end
    assign mark_target = mq[mh].target; assign mark_ctr = mq[mh].ctr; assign mark_taken = mq[mh].taken;
endmodule
