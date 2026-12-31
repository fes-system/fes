// SPDX-License-Identifier: GPL-3.0-or-later
// Four independently indexed banks. Decode only on misses.
// A misprediction discards the speculative lookup, including
// a late miss at the edge of the executable range.
module fes_ia32_fetch (
    input logic clk, reset, sweep,
    input logic [12:0] sweep_index,
    input logic jump, accept,
    input logic [31:0] target,
    output logic valid,
    output logic [31:0] pc, successor,
    output fes_ia32_pkg::decoded_t insn, preview,
    output logic preview_valid,
    input logic [31:0] gpr [8],
    output logic [31:0] preview_address,
    output logic miss,
    input logic fill,
    input fes_ia32_pkg::decoded_t decoded
);
    import fes_ia32_pkg::*;
    // Within a tag each function is a permutation of the 4,096 byte
    // positions. Knowing the high bits determines the folded low bits
    // from MSB to LSB, including for the overlapping XORs.
    function automatic logic [11:0] index(input int way, input logic [24:0] addr);
        case (way)
            0: return addr[11:0] ^ addr[18:7];
            1: return addr[11:0] ^ addr[24:13];
            2: return addr[11:0] ^ addr[17:6];
            default: return addr[11:0] ^ addr[21:10];
        endcase
    endfunction
    logic [31:0] probing;
    logic active, reload;
    logic [1:0] victim, replace_way;
    // A length of zero means invalid. This leaves 13 tag bits in an
    // 80-bit slot. A wide instruction takes both banks zero and one.
    // Evicting either half forces a fresh decode of both.
    typedef struct packed {
        logic [12:0] tag;
        operation_t op;
        width_t width;
        logic [3:0] len;
        logic [2:0] rd, rs;
        logic src_mem, dst_mem, immediate, word_dest, repeat_string;
        logic use_base, use_index;
        logic [2:0] base, index;
        logic [1:0] scale;
        logic [1:0] format;
        logic [31:0] data;
    } compact_t;
    compact_t bank [4], selected;
    wire signed_short = decoded.disp == sign_word(decoded.disp[15:0]);
    wire pair = signed_short && !(|decoded.literal[31:16]);
    wire wide = |decoded.disp && |decoded.literal && !pair;
    function automatic compact_t pack_op(input decoded_t x, input logic other);
        logic conditional;
        compact_t c;
        conditional = x.op == JCC || x.op == SETCC;
        // Jcc and SETcc have neither a source register nor a word
        // destination. Store the four condition bits in those fields.
        c = {pc[24:12],x.op,x.width,sweep ? 4'd0 : x.len,x.rd,
             conditional ? x.cc[2:0] : x.rs,x.src_mem,x.dst_mem,x.immediate,
             conditional ? x.cc[3] : x.word_dest,x.repeat_string,
             x.use_base,x.use_index,x.base,x.index,x.scale,2'd0,x.literal};
        if (!(|x.literal)) begin
            c.format = 1;
            c.data = x.disp;
        end else if (|x.disp) begin
            c.format = pair ? 2 : 3;
            c.data = pair ? {x.disp[15:0],x.literal[15:0]} : other ? x.disp : x.literal;
        end
        return c;
    endfunction
    function automatic decoded_t expand_op(input compact_t c, input logic [31:0] displacement);
        decoded_t x;
        x = {c.op,c.width,c.len,c.word_dest,c.rs,c.rd,c.rs,
             c.src_mem,c.dst_mem,c.immediate,c.word_dest,c.repeat_string,
             c.use_base,c.use_index,c.base,c.index,c.scale,64'b0};
        case (c.format)
            0: x.literal = c.data;
            1: x.disp = c.data;
            2: begin x.disp = sign_word(c.data[31:16]); x.literal = {16'd0,c.data[15:0]}; end
            3: begin x.disp = displacement; x.literal = c.data; end
        endcase
        return x;
    endfunction
    wire [3:0] same, vacant;
    wire paired = same[0] && same[1] && bank[0].format == 3 && bank[1].format == 3;
    wire [3:0] select;
    // Route the low half as soon as its own tag matches. Only the
    // validity check needs bank one's tag. An orphan cannot issue,
    // predict the next lookup or validate a speculative data access.
    assign select[0] = same[0];
    assign select[1] = same[1] && bank[1].format != 3;
    assign select[3:2] = same[3:2];
    assign selected = (bank[0] & {80{select[0]}}) | (bank[1] & {80{select[1]}}) |
                      (bank[2] & {80{select[2]}}) | (bank[3] & {80{select[3]}});
    wire hit = ~|probing[31:25] &&
               (|select[3:1] || (same[0] && bank[0].format != 3) || paired);
    wire available = !valid || accept;
    logic predicted, taken;
    wire redirect = jump ^ (accept && predicted);
    wire pop = available && active && !redirect;
    assign preview_valid = pop && hit;
    assign preview = expand_op(selected,bank[1].data);
    // Run each speculative base read and displacement add in parallel
    // with its tag compare. The tag winner selects the sum. Indexed
    // operands do not consume the speculative probe.
    wire [31:0] proposed [4];
    for (genvar n=0; n<4; n++) begin : g_address
        decoded_t candidate;
        assign candidate = expand_op(bank[n],bank[1].data);
        wire [31:0] base = candidate.use_base ? gpr[candidate.base] : 0;
        assign proposed[n] = base + candidate.disp;
    end
    assign preview_address = (proposed[0] & {32{select[0]}}) | (proposed[1] & {32{select[1]}}) |
                             (proposed[2] & {32{select[2]}}) | (proposed[3] & {32{select[3]}});
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset && preview_valid)
        assert (preview_address == (preview.use_base ? gpr[preview.base] : 0) + preview.disp);
    // synthesis translate_on
    wire lookup = redirect || reload || (pop && hit);
    wire [31:0] sequential = probing + {28'd0,selected.len};
    wire predict = selected.immediate && ((selected.op == JCC && taken) ||
                                          selected.op == JMP || selected.op == CALL);
    wire [31:0] address = redirect ? (jump ? target : successor) :
                           reload ? pc : predict ? selected.data : sequential;
    wire [11:0] probe_index = index(0,address[24:0]);
    wire [11:0] write_index = sweep ? sweep_index[11:0] : index(0,pc[24:0]);
    // Prefer an empty slot. Advance the round-robin victim on a fill,
    // never on a speculative probe. All banks read in parallel.
    for (genvar n=0; n<4; n++) begin : g_way
        (* ramstyle = "M20K, no_rw_check" *) compact_t slots [4096];
        wire [11:0] line = sweep ? sweep_index[11:0] : index(n,pc[24:0]);
        assign vacant[n] = bank[n].len == 0;
        assign same[n] = !vacant[n] && bank[n].tag == probing[24:12];
        always_ff @(posedge clk) begin
            if (sweep || (fill && (wide ? n < 2 : victim == n[1:0])))
                slots[line] <= pack_op(decoded,n == 1);
            if (lookup) bank[n] <= slots[index(n,address[24:0])];
        end
    end
    (* ramstyle = "M20K, no_rw_check" *) logic [1:0] replace_next [4096];
    always_ff @(posedge clk) begin
        if (sweep || fill) replace_next[write_index] <= sweep ? 2'b0 : victim + 1'b1;
        if (lookup) replace_way <= replace_next[probe_index];
    end
    // A one-bit last-direction table. A collision or stale entry can
    // only cost a cycle. Train on retirement, never on a speculative hit.
    (* ramstyle = "M20K, no_rw_check" *) logic directions [4096];
    wire train = accept && insn.op == JCC;
    logic last_direction, bypass, direction;
    always_ff @(posedge clk) begin
        if (sweep || train) directions[write_index[11:0]] <= !sweep && jump;
        if (lookup) begin
            direction <= directions[probe_index[11:0]];
            bypass <= train && write_index[11:0] == probe_index[11:0];
            last_direction <= jump;
        end
        if (reset) predicted <= 0;
        else if (pop) predicted <= predict && hit;
    end
    assign taken = bypass ? last_direction : direction;
    always_ff @(posedge clk) begin
        if (lookup) probing <= address;
        reload <= !reset && fill;
        if (reset) begin
            active <= 0;
            valid <= 0;
            miss <= 0;
        end else if (redirect) begin
            active <= 1;
            valid <= 0;
            miss <= 0;
        end else if (fill) begin
            miss <= 0;
        end else if (reload) begin
            active <= 1;
        end else if (pop) begin
            pc <= probing;
            successor <= sequential;
            insn <= preview;
            victim <= vacant[0] ? 0 : vacant[1] ? 1 : vacant[2] ? 2 :
                      vacant[3] ? 3 : replace_way;
            valid <= hit;
            active <= hit;
            miss <= !hit;
        end else if (accept) valid <= 0;
    end
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset && fill) begin
        decoded_t x;
        compact_t other;
        other = pack_op(decoded,1'b1);
        x = expand_op(pack_op(decoded,1'b0),other.data);
        assert (!lookup && |decoded.len && (wide == (other.format == 3)));
        assert ($bits(compact_t) == 80);
        if (decoded.op == JCC || decoded.op == SETCC) begin
            x.rs = decoded.rs;
            x.word_dest = decoded.word_dest;
        end else x.cc = decoded.cc;
        assert (x == decoded);
    end
    always_ff @(posedge clk) if (!reset && pop) begin
        assert ($onehot0(select));
        if (!$onehot0(same)) assert (paired && same == 4'b0011);
        if (hit && selected.format == 3) assert (paired);
        if (!paired && ((same[0] && bank[0].format == 3) ||
                        (same[1] && bank[1].format == 3)))
            assert (!hit && !preview_valid && !lookup);
        if (same[2]) assert (bank[2].format != 3);
        if (same[3]) assert (bank[3].format != 3);
    end
    always_ff @(posedge clk) if (!reset && accept) begin
        if (predicted) assert (active && insn.immediate &&
            (insn.op == JCC || insn.op == JMP || insn.op == CALL));
        if (predicted && jump) assert (target == probing);
        if (!predicted) assert (successor == probing);
    end
    // synthesis translate_on
endmodule
