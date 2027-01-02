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
    // 70-bit slot. A wide instruction takes both banks zero and one.
    // Evicting either half forces a fresh decode of both.
    typedef struct packed {
        logic [12:0] tag;
        operation_t op;
        width_t width;
        logic [3:0] len;
        logic [2:0] rd, rs;
        logic src_mem, dst_mem, immediate, word_dest;
        logic use_base;
        logic [2:0] base, index;
        logic [1:0] scale;
        logic [1:0] format;
        logic [23:0] data;
    } compact_t;
    compact_t bank [4], selected;
    // A 24-bit operand holds a sign-extended value or a signed
    // 12-bit displacement alongside a 12-bit literal. The latter
    // includes the x87 control bits for short memory operands.
    wire [31:0] single_data = decoded.disp | decoded.literal;
    wire pair = |decoded.disp && |decoded.literal;
    wire wide = pair ? (decoded.disp[31:12] != {20{decoded.disp[11]}} || |decoded.literal[31:12]) :
                       (single_data[31:24] != {8{single_data[23]}});
    typedef struct packed {logic [7:0] upper; logic [31:0] disp;} extension_t;
    function automatic compact_t pack_op(input decoded_t x, input logic other);
        logic conditional;
        compact_t c;
        conditional = x.op == JCC || x.op == SETCC;
        // Jcc and SETcc have neither a source register nor a word
        // destination. String ops have no displacement or literal.
        c = {pc[24:12],x.op,x.width,sweep ? 4'd0 : x.len,x.rd,
             conditional ? x.cc[2:0] : x.rs,x.src_mem,x.dst_mem,x.immediate,
             conditional ? x.cc[3] : x.word_dest,x.use_base,x.base,x.index,x.scale,
             2'd0,x.literal[23:0]};
        if (wide) begin
            c.format = 3;
            // Keep the tag, valid length and format on both halves.
            // Bank one does not need its own register fields.
            if (other)
                {c.rd,c.rs,c.base,c.index,c.scale,c.src_mem,c.dst_mem,c.data} =
                    {x.literal[31:24],x.disp};
        end else if (pair) begin
            c.format = 2;
            c.data = {x.disp[11:0],x.literal[11:0]};
        end else if (|x.disp || x.repeat_string) begin
            c.format = 1;
            c.data = x.disp[23:0];
        end
        return c;
    endfunction
    function automatic extension_t extension(input compact_t c);
        return {c.rd,c.rs,c.base,c.index,c.scale,c.src_mem,c.dst_mem,c.data};
    endfunction
    function automatic decoded_t expand_op(input compact_t c, input extension_t extra);
        decoded_t x;
        logic repeated;
        repeated = (c.op == MOVS || c.op == STOS) && c.format == 1;
        x = {c.op,c.width,c.len,c.word_dest,c.rs,c.rd,c.rs,
             c.src_mem,c.dst_mem,c.immediate,c.word_dest,repeated,
             c.use_base,c.index != 4,c.base,c.index,c.scale,64'b0};
        case (c.format)
            0: x.literal = {{8{c.data[23]}},c.data};
            1: x.disp = {{8{c.data[23]}},c.data};
            2: begin x.disp = {{20{c.data[23]}},c.data[23:12]}; x.literal = {20'd0,c.data[11:0]}; end
            3: begin x.disp = extra.disp; x.literal = {extra.upper,c.data}; end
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
    assign selected = (bank[0] & {70{select[0]}}) | (bank[1] & {70{select[1]}}) |
                      (bank[2] & {70{select[2]}}) | (bank[3] & {70{select[3]}});
    wire hit = ~|probing[31:25] &&
               (|select[3:1] || (same[0] && bank[0].format != 3) || paired);
    wire available = !valid || accept;
    logic predicted, taken;
    // Predict nested returns using committed calls. A stack overwrite,
    // a non-local jump or circular wrap can only cause a redirect. RET
    // still reads architectural memory and checks the full loaded PC.
    logic [3:0] top;
    (* ramstyle = "MLAB" *) logic [24:0] returns [16];
    always_ff @(posedge clk) begin
        if (reset) top <= 0;
        else if (sweep) returns[sweep_index[3:0]] <= 0;
        else if (accept && insn.op == CALL) begin
            returns[top] <= successor[24:0];
            top <= top + 1'b1;
        end else if (accept && insn.op == RET) top <= top - 1'b1;
    end
    wire return_miss = insn.op == RET && target != probing;
    wire redirect = (jump ^ (accept && predicted)) || (jump && return_miss);
    wire pop = available && active && !redirect;
    assign preview_valid = pop && hit;
    assign preview = expand_op(selected,extension(bank[1]));
    // Run each speculative base read and displacement add in parallel
    // with its tag compare. Select the sum only after tag comparison.
    // The CPU checks both source registers again on issue.
    wire [31:0] proposed [4];
    for (genvar n=0; n<4; n++) begin : g_address
        decoded_t candidate;
        assign candidate = expand_op(bank[n],extension(bank[1]));
        wire [31:0] base = candidate.use_base ? gpr[candidate.base] : 0;
        wire [31:0] scaled_offset = gpr[candidate.index] << candidate.scale;
        wire [31:0] a = candidate.use_index ? scaled_offset : base;
        wire [31:0] b = candidate.use_index && candidate.use_base ? base : candidate.disp;
        assign proposed[n] = a + b;
    end
    assign preview_address = (proposed[0] & {32{select[0]}}) | (proposed[1] & {32{select[1]}}) |
                             (proposed[2] & {32{select[2]}}) | (proposed[3] & {32{select[3]}});
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset && preview_valid && (!preview.use_index || !preview.use_base || preview.disp == 0))
        assert (preview_address == (preview.use_base ? gpr[preview.base] : 0) +
                (preview.use_index ? gpr[preview.index] << preview.scale : 0) + preview.disp);
    // synthesis translate_on
    wire lookup = redirect || reload || (pop && hit);
    wire [31:0] sequential = probing + {28'd0,selected.len};
    // A wide branch uses the full registered target at execution.
    wire predict = selected.op == RET || (selected.format == 0 && selected.immediate && ((selected.op == JCC && taken) ||
                                          selected.op == JMP || selected.op == CALL));
    wire [31:0] address = redirect ? (jump ? target : successor) :
                           reload ? pc : selected.op == RET ? {7'd0,returns[top - 1'b1]} :
                           predict ? {{8{selected.data[23]}},selected.data} : sequential;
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
    // Two-bit saturating counters fit the same M20K. Train only on
    // retirement. Forward a same-index write instead of relying on the
    // read-during-write behaviour of the memory.
    (* ramstyle = "M20K, no_rw_check" *) logic [1:0] directions [4096];
    wire train = accept && insn.op == JCC;
    logic bypass;
    logic [1:0] last_direction, direction, current;
    wire [1:0] history = bypass ? last_direction : direction;
    wire [1:0] updated = jump ? (&current ? current : current + 1'b1) :
                                (|current ? current - 1'b1 : current);
    always_ff @(posedge clk) begin
        if (sweep || train) directions[write_index] <= sweep ? 2'b01 : updated;
        if (lookup) begin
            direction <= directions[probe_index];
            bypass <= train && write_index == probe_index;
            last_direction <= updated;
        end
        if (pop) current <= history;
        if (reset) predicted <= 0;
        else if (pop) predicted <= predict && hit;
    end
    assign taken = history[1];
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
        x = expand_op(pack_op(decoded,1'b0),extension(other));
        assert (!lookup && |decoded.len && (wide == (other.format == 3)));
        assert ($bits(compact_t) == 70);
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
        if (predicted) assert (active && (insn.op == RET || (insn.immediate &&
            (insn.op == JCC || insn.op == JMP || insn.op == CALL))));
        if (predicted && jump && !return_miss) assert (target == probing);
        if (!predicted) assert (successor == probing);
    end
    // synthesis translate_on
endmodule
