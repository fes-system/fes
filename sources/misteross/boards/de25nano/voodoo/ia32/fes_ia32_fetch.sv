// SPDX-License-Identifier: GPL-3.0-or-later
// Two independent decode-cache probes. Decode on the first fetch only.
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
    output logic miss,
    input logic fill,
    input fes_ia32_pkg::decoded_t decoded
);
    import fes_ia32_pkg::*;
    function automatic logic [12:0] index(input logic [19:0] addr);
        return addr[12:0] ^ addr[19:7];
    endfunction
    logic [31:0] probing;
    logic active, victim, replace_way, reload;
    // Each way holds 8,192 independently tagged 80-bit instructions.
    // A wide instruction takes both slots at its two hashed indices.
    // An eviction of either half forces a fresh decode of both.
    typedef struct packed {
        logic valid;
        logic [11:0] tag;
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
    compact_t primary, secondary;
    wire signed_short = decoded.disp == sign_word(decoded.disp[15:0]);
    wire pair = signed_short && !(|decoded.literal[31:16]);
    wire wide = |decoded.disp && |decoded.literal && !pair;
    function automatic compact_t pack_op(input decoded_t x, input logic other);
        logic conditional;
        compact_t c;
        conditional = x.op == JCC || x.op == SETCC;
        // Jcc and SETcc have neither a source register nor a word
        // destination. Store the four condition bits in those fields.
        c = {!sweep,pc[24:13],x.op,x.width,x.len,x.rd,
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
    wire first_hit = primary.valid && primary.tag == probing[24:13];
    wire second_hit = secondary.valid && secondary.tag == probing[24:13];
    wire select1 = second_hit && secondary.format != 3;
    wire paired = first_hit && primary.format == 3 && second_hit && secondary.format == 3;
    wire hit = ~|probing[31:25] && (paired || (first_hit && primary.format != 3) || select1);
    wire available = !valid || accept;
    logic predicted, taken;
    wire redirect = jump ^ (accept && predicted);
    wire pop = available && active && !redirect;
    assign preview_valid = pop && hit;
    assign preview = select1 ? expand_op(secondary,32'b0) : expand_op(primary,secondary.data);
    wire lookup = redirect || reload || (pop && hit);
    wire [3:0] length = select1 ? secondary.len : primary.len;
    wire [31:0] sequential = probing + {28'd0,length};
    wire operation_t branch_op = select1 ? secondary.op : primary.op;
    wire direct = select1 ? secondary.immediate : primary.immediate;
    wire predict = direct && ((branch_op == JCC && taken) || branch_op == JMP || branch_op == CALL);
    wire [31:0] destination = select1 ? secondary.data : primary.data;
    wire [31:0] address = redirect ? (jump ? target : successor) :
                           reload ? pc : predict ? destination : sequential;
    wire [12:0] probe_index = index(address[19:0]);
    wire [12:0] write_index = sweep ? sweep_index : index(pc[19:0]);
    wire [12:0] probe_other = address[12:0] ^ {1'b0,address[24:13]};
    wire [12:0] write_other = sweep ? sweep_index : pc[12:0] ^ {1'b0,pc[24:13]};
    (* ramstyle = "M20K, no_rw_check" *) compact_t first_way [8192];
    (* ramstyle = "M20K, no_rw_check" *) compact_t second_way [8192];
    // Alternate the victim on allocation when both probes are occupied.
    // A hit never writes RAM. A fill precedes the reload by one clock.
    (* ramstyle = "M20K, no_rw_check" *) logic replace_next [8192];
    always_ff @(posedge clk) begin
        if (sweep || (fill && (!victim || wide)))
            first_way[write_index] <= pack_op(decoded,1'b0);
        if (sweep || (fill && (victim || wide)))
            second_way[write_other] <= pack_op(decoded,1'b1);
        if (sweep || fill) replace_next[write_index] <= !sweep && !victim;
        if (lookup) begin
            primary <= first_way[probe_index];
            secondary <= second_way[probe_other];
            replace_way <= replace_next[probe_index];
        end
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
            victim <= !primary.valid ? 1'b0 : !secondary.valid ? 1'b1 : replace_way;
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
        assert (!lookup && (wide == (other.format == 3)));
        assert ($bits(compact_t) == 80);
        if (decoded.op == JCC || decoded.op == SETCC) begin
            x.rs = decoded.rs;
            x.word_dest = decoded.word_dest;
        end else x.cc = decoded.cc;
        assert (x == decoded);
    end
    always_ff @(posedge clk) if (!reset && pop) begin
        if (first_hit && second_hit) assert (paired);
        if (hit && !select1 && primary.format == 3) assert (paired);
    end
    always_ff @(posedge clk) if (!reset && accept) begin
        if (predicted) assert (active && insn.immediate &&
            (insn.op == JCC || insn.op == JMP || insn.op == CALL));
        if (predicted && jump) assert (target == probing);
        if (!predicted) assert (successor == probing);
    end
    // synthesis translate_on
endmodule
