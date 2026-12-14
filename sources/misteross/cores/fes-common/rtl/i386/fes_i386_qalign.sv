// SPDX-License-Identifier: MIT
// Q: length select, prefix accumulator and aligner (docs/i386-cpu-design.md,
// "Length decode and alignment").
//
// start is the buffer position of the next byte to consume. Each cycle Q
// selects the per-byte decode at start (from L) and either
//   - consumes one prefix into the accumulator, when the byte at start is a
//     prefix followed by another prefix; or
//   - issues the instruction at start (its last prefix, if any, is part of
//     the per-byte decode) and clears the accumulator.
// So the last prefix before an opcode is free and each earlier one costs a
// cycle. L has already added each length to its byte's position for every
// accumulator variant, so the loop picks a next start by the accumulator's
// 66h/67h flags and then by start: a select, with no add. L counts ends from
// the half before the block it decodes; position j's byte came through L with
// its own half (bytes 0-11) or with the next one (bytes 12-15), which fixes
// how an end maps back to a buffer position.
//
// Whether the instruction at a byte is in the buffer (fes_i386_fetchbuf's
// avail) is a register per byte and variant, so the loop's check is part of
// the same select. An instruction may use bytes of the next half in the cycle
// L2 writes them; the aligner takes those bytes from L2's register.
//
// A predicted taken branch (fes_i386_fetchbuf's jt, jx, half_info): the
// instruction Q issues ends where the BTB entry of half x says the branch
// ends, so its next start is the target's offset in the other half, where
// F2 put the target's block. One more select bit and a 2:1 in the loop. Q
// releases the half it leaves, and the branch's half when the branch
// started in the half before it; then Q stays in the half it released, for
// the target, and clears avail (jump_clear), which ignores that release.
// The record carries the match for WB's BTB update, the target's linear
// address (ptgt, for D's EIP after a RET), and xbad when the
// instruction runs into a half whose block is not the sequential
// continuation, or a prefix of it consumed at a half's last byte took Q
// into one (acc_xbad), so the instruction's linear address stays the first
// prefix's (fes_i386_cpu replays it).
module fes_i386_qalign import fes_i386_pkg::*; (
    input  logic                   clk,
    input  logic                   reset,
    input  logic                   redirect,
    input  logic [31:0]            redirect_linear,
    input  logic [1:0]             half_valid,
    input  logic [1:0][27:0]       half_block,
    input  logic [31:0][7:0]       bytes,
    input  lbyte_t [31:0]          dec,
    input  logic [31:0][3:0]       avail,
    input  logic [15:0][7:0]       fill_data,
    output logic [1:0]             release_half,
    output logic                   start_half,
    output logic                   q_valid,
    output fetched_t               q,
    input  logic                   d_ready,
    input  logic [31:0][3:0]       jm,
    input  logic [31:0][3:0]       jt,
    input  logic [31:0][3:0]       jx,
    input  btb_info_t [1:0]        half_info,
    input  logic [1:0]             half_seq,
    input  logic                   l2_seq,
    output logic                   jump_clear,
    // Each half's paging tag and L2's (fes_i386_fetchbuf).
    input  ftag_t [1:0]            half_tag,
    input  ftag_t                  l2_tag
);
    logic [4:0]  start;
    prefixes_t   acc;
    logic [3:0]  acc_count;    // prefixes consumed; at most 13
    logic [5:0]  acc_prefix286; // diagnostic reference prefix clocks
    logic        acc_bad_zero_prefix, bad_zero_prefix;
    logic [31:0] acc_linear;   // linear address of the first consumed prefix
    logic        acc_xbad;     // a consumed prefix took Q into a half that does not follow
    ftag_t       acc_tag;      // the first consumed prefix's half's paging tag
    logic        acc_h;        // ... and that half

    // ---- Per-position view of the buffer ----------------------------------
    logic [1:0]       variant;  // {66h seen, 67h seen} among consumed prefixes
    logic [31:0]      ok, pos_run, pos_prefix, pos_past_half;
    logic [4:0][31:0] next_t;
    logic [31:0][3:0] len;

    assign variant = {acc.opsize, acc.adsize};
    for (genvar j = 0; j < 32; j++) begin : g_pos
        localparam int H = j / 16;
        localparam int K = j % 16;
        lbyte_t     d;
        logic [3:0] usable;
        logic [4:0] fin;  // where the instruction ends, counted as L counts
        logic [4:0] next_j;

        assign d = dec[j];
        assign usable = avail[j];
        assign len[j] = d.len[variant];
        assign fin = variant[1] ? (variant[0] ? d.fin[3] : d.fin[2])
                                : (variant[0] ? d.fin[1] : d.fin[0]);
        // L2 wrote this byte while filling half (K < 12 ? H : 1 - H); its count
        // starts at the other half's byte 0.
        assign next_j = {!(fin[4] ^ ((K < 12) == (H != 0))), fin[3:0]};
        for (genvar b = 0; b < 5; b++) begin : g_next_t
            assign next_t[b][j] = next_j[b];
        end
        assign ok[j] = usable[variant];
        assign pos_run[j] = d.run;
        assign pos_prefix[j] = d.prefix;
        assign pos_past_half[j] = d.past_half[variant];
    end

    // ---- The loop -----------------------------------------------------------
    logic       run_here, prefix_here, past_half_here;
    logic       out_free, too_long_run, issue, consume, advance;
    logic [4:0] next_at_start, start_next;

    assign run_here = pos_run[start];
    assign prefix_here = pos_prefix[start];
    assign past_half_here = pos_past_half[start];
    for (genvar b = 0; b < 5; b++) begin : g_next_sel
        assign next_at_start[b] = next_t[b][start];
    end
    assign out_free = !q_valid || d_ready;
    // A prefix run that reaches a 16th byte before its opcode cannot fit in
    // 15 bytes; issue it so D raises #GP(0) instead of consuming forever.
    assign too_long_run = run_here && acc_count >= 4'd13;
    assign issue = !redirect && ok[start] && (!run_here || too_long_run) && out_free;
    assign consume = !redirect && ok[start] && run_here && !too_long_run;
    assign advance = issue || consume;
    // A taken jump: jt at the start, which a prefix being consumed never takes.
    logic jt_here, jx_here, jm_here, taken, back;
    btb_info_t jx_info;
    assign jt_here = jt[start][variant];
    assign jx_here = jx[start][variant];
    assign jm_here = jm[start][variant];
    assign jx_info = jx_here ? half_info[1] : half_info[0];
    assign taken = jt_here && !run_here;
    assign start_next = taken ? {!jx_here, jx_info.toff} : next_at_start;
    // back: the branch started in the half before its last byte's.
    assign back = taken && start[4] != jx_here;
    assign release_half[0] = advance && (!start[4] && start_next[4] || back);
    assign release_half[1] = advance && (start[4] && !start_next[4] || back);
    assign jump_clear = advance && back;
    assign start_half = start[4];
    // For machine_tb --cpu-profile only (cpu_profile.vlt reads it; nothing
    // in the CPU does, so synthesis drops it): a taken jump's target block is
    // the block that holds the branch's last byte, a loop within one block.
    logic prof_tself;
    assign prof_tself = jx_info.tblk == (jx_here ? half_block[1] : half_block[0]);

    // The instruction runs into the other half, which does not hold its
    // sequential continuation (the other half's block, or L2's while it is
    // being written there).
    logic other_seq;
    assign other_seq = half_valid[!start[4]] ? half_seq[!start[4]] : l2_seq;

    // The paging tags of the instruction's first byte's half and of the half
    // it runs into (fetched_t pp0 to ts1): a consumed prefix's half and Q's,
    // or Q's and the other half, when the instruction ends past its own.
    ftag_t cur_tag, other_tag, first_tag, second_tag, start_htag, other_htag;
    logic  two_halves;
    assign start_htag = start[4] ? half_tag[1] : half_tag[0];
    assign other_htag = start[4] ? half_tag[0] : half_tag[1];
    assign cur_tag = (start[4] ? half_valid[1] : half_valid[0]) ? start_htag : l2_tag;
    assign other_tag = (start[4] ? half_valid[0] : half_valid[1]) ? other_htag : l2_tag;
    assign first_tag = acc_count == 4'd0 ? cur_tag : acc_tag;
    assign two_halves = acc_count != 4'd0 && acc_h != start[4] || past_half_here;
    assign second_tag = acc_count != 4'd0 && acc_h != start[4] ? cur_tag : other_tag;

    // ---- Aligner ------------------------------------------------------------
    logic [31:0][7:0] source;
    logic [12:0][7:0] rotated;
    logic [31:0]      linear_here;
    logic [4:0]       total;     // at most 13 + 12, so bit 4 means over 15 bytes
    logic [4:0]       prefix_count, acc_count_next;
    prefixes_t        prefixes;
    logic [5:0]       prefix286_increment;

    for (genvar j = 0; j < 32; j++) begin : g_source
        assign source[j] = half_valid[j / 16] ? bytes[j] : fill_data[j % 16];
    end
    assign rotated = 104'({source, source} >> {start, 3'b000});
    assign linear_here = {start[4] ? half_block[1] : half_block[0], start[3:0]};
    // Counts of a few bits: LUTs, not a carry chain.
    assign total = 5'(acc_count) + (* no_carry *) 5'(len[start]);
    assign prefix_count = 5'(acc_count) + (* no_carry *) 5'(prefix_here);
    assign acc_count_next = 5'(acc_count) + (* no_carry *) 5'd1;
    assign prefixes = prefix_here ? add_prefix(acc, rotated[0]) : acc;
    assign bad_zero_prefix = rotated[0] != 8'h26 && rotated[0] != 8'h2e &&
                             rotated[0] != 8'h36 && rotated[0] != 8'h3e;
    // The diagnostic 286 reference adds four clocks per segment or LOCK
    // prefix and two per size or REP prefix. This metadata does not affect Q.
    always_comb begin
        case (rotated[0])
            8'h26, 8'h2e, 8'h36, 8'h3e, 8'h64, 8'h65, 8'hf0: prefix286_increment = 6'd4;
            8'h66, 8'h67, 8'hf2, 8'hf3: prefix286_increment = 6'd2;
            default: prefix286_increment = 6'd0;
        endcase
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            start <= 5'd0;
        end else if (redirect) begin
            start <= redirect_linear[4:0];
        end else if (advance) begin
            start <= start_next;
        end

        if (reset || redirect || issue) begin
            acc <= '0;
            acc_count <= 4'd0;
            acc_prefix286 <= 6'd0;
            acc_bad_zero_prefix <= 1'b0;
            acc_xbad <= 1'b0;
        end else if (consume) begin
            acc <= add_prefix(acc, rotated[0]);
            acc_count <= acc_count_next[3:0];
            acc_prefix286 <= acc_prefix286 + (* no_carry *) prefix286_increment;
            acc_bad_zero_prefix <= acc_bad_zero_prefix || bad_zero_prefix;
            if (acc_count == 4'd0) begin
                acc_linear <= linear_here;
                acc_tag <= cur_tag;
                acc_h <= start[4];
            end
            if (start[4] != start_next[4] && !other_seq) acc_xbad <= 1'b1;
        end

        if (reset || redirect) begin
            q_valid <= 1'b0;
        end else if (out_free) begin
            q_valid <= issue;
        end

        // The record loads whenever D can take one, so the loop's issue
        // decision drives only q_valid; q is meaningful when q_valid is set.
        if (out_free) begin
            q.linear <= acc_count == 4'd0 ? linear_here : acc_linear;
            q.length <= total[3:0];
            q.prefix_count <= prefix_count[3:0];
            q.ref_bad_zero_prefix <= acc_bad_zero_prefix || (prefix_here && bad_zero_prefix);
            q.prefix286 <= acc_prefix286 + (* no_carry *) (prefix_here ? prefix286_increment : 6'd0);
            q.prefixes <= prefixes;
            q.too_long <= too_long_run || total[4];
            q.bytes <= prefix_here ? rotated[11:1] : rotated[10:0];
            q.bm <= jm_here && !run_here;
            q.bway <= jx_info.way;
            q.bctr <= jx_info.ctr;
            q.tk <= taken;
            q.ptgt <= {jx_info.tblk, jx_info.toff};
            q.xbad <= past_half_here && !other_seq || acc_xbad;
            q.pp0 <= first_tag.pp;
            q.pp1 <= two_halves ? second_tag.pp : first_tag.pp;
            q.tm0 <= first_tag.tm;
            q.ts0 <= first_tag.ts;
            q.tm1 <= two_halves && second_tag.tm;
            q.ts1 <= two_halves && second_tag.ts;
        end
    end
endmodule
