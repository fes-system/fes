// SPDX-License-Identifier: GPL-3.0-or-later
// Four independently indexed banks. Decode only on misses.
// A misprediction discards the speculative lookup, including
// a late miss at the edge of the executable range.
module fes_ia32_fetch (
    input logic clk, reset, sweep,
    input logic [12:0] sweep_index,
    input logic jump, accept, issuing,
    input logic [31:0] following,
    input logic [24:0] code_limit,
    input logic [5:0] flags,
    output logic second_load, second_use, second_add, second_move, second_branch,
    output logic [2:0] move_src, move_dst,
    output logic [11:0] side,
    input logic [31:0] target, return_pc,
    output logic valid,
    output logic [31:0] pc, successor,
    output fes_ia32_pkg::decoded_t insn, preview,
    output logic preview_valid,
    input logic [31:0] gpr [8],
    input logic [7:0] predict_mask,
    input logic [31:0] guess,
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
    // MOV, comparisons and dword ALU operations can use word_dest to
    // distinguish pairs. Keep the four 70-bit banks unchanged.
    function automatic logic comparison(input operation_t op);
        return op == CMP || op == TEST;
    endfunction
    wire [31:0] after_pair = pc + {28'd0,decoded.len} + 32'd2;
    wire [31:0] relative_target = after_pair + {{24{following[15]}},following[15:8]};
    wire room = decoded.len <= 10 && after_pair <= {7'd0,code_limit} && !pair && !wide;
    wire fuse_branch = room && comparison(decoded.op) && following[7:4] == 4'h7 &&
                       relative_target[31:12] == pc[31:12] &&
                       single_data[31:8] == {24{single_data[7]}};
    // A second MOV is always a plain 32-bit register copy. Reject
    // RAW, WAW and WAR, including address-generation dependencies.
    wire [2:0] src = following[1] ? following[10:8] : following[13:11];
    wire [2:0] dst = following[1] ? following[13:11] : following[10:8];
    wire independent = decoded.rd != src && decoded.rd != dst &&
        (decoded.src_mem ? ((!decoded.use_base || decoded.base != dst) &&
                            (!decoded.use_index || decoded.index != dst)) :
                           (decoded.immediate || decoded.rs != dst));
    wire fuse_move = room && decoded.op == MOV && decoded.width == DWORD && !decoded.dst_mem &&
                     (following[7:0] == 8'h89 || following[7:0] == 8'h8b) &&
                     &following[15:14] && independent && single_data[31:18] == {14{single_data[17]}};
    // Slot two shares one adder with immediate updates. A MOV may
    // use either operand before the update (including post-increment).
    // Only the first destination can create RAW or WAW hazards.
    function automatic logic arithmetic(input operation_t op);
        return op == ADD || op == SUB || op == INC || op == DEC ||
               op == ANDD || op == ORR || op == XORR;
    endfunction
    wire inc_dec = following[7:4] == 4'h4;
    wire dec_low = following[7:0] == 8'hfe && following[15:10] == 6'b110010;
    wire add_byte = following[7:0] == 8'h83 && following[15:11] == 5'b11000;
    wire reg_math = &following[15:14] &&
                    (following[7:0] == 8'h01 || following[7:0] == 8'h03 ||
                     following[7:0] == 8'h29 || following[7:0] == 8'h2b ||
                     following[7:0] == 8'h31 || following[7:0] == 8'h33);
    wire [2:0] counter = inc_dec ? following[2:0] : reg_math ? dst : following[10:8];
    wire [2:0] load_reg = decoded.width == BYTE ? {1'b0,decoded.rd[1:0]} : decoded.rd;
    wire [3:0] step = inc_dec ? 4'd1 : add_byte ? 4'd3 : 4'd2;
    wire reg_first = arithmetic(decoded.op) && decoded.width == DWORD &&
                     !decoded.src_mem && !decoded.dst_mem &&
                     decoded.literal[31:12] == {20{decoded.literal[11]}};
    wire mov_first = decoded.op == MOV && !decoded.immediate &&
                     decoded.disp[31:12] == {20{decoded.disp[11]}};
    wire fuse_add = (reg_first || mov_first) &&
                    (decoded.dst_mem || (counter != load_reg && (!reg_math || src != load_reg))) &&
                    (inc_dec || dec_low || add_byte || reg_math) && decoded.len <= 4'd12 - step &&
                    pc + {28'd0,decoded.len} + {28'd0,step} <= {7'd0,code_limit};
    // 0xxxxxxxx is ADD imm8. 10xxxxxx selects INC, DEC or DEC low
    // byte. The low bit distinguishes register math from forwarding.
    wire [8:0] update_code = add_byte ? {1'b0,following[23:16]} :
                             reg_math ? {2'b11,src,following[5:3],1'b1} :
                             {7'b1000000,dec_low,inc_dec && following[3]};
    // Forward a MOV load to a two-byte register instruction.
    // ADD/SUB must replace that load's destination. CMP preserves
    // the load and may read it on either side. TEST checks it for zero.
    wire next_math = following[7:0] == 8'h01 || following[7:0] == 8'h03 ||
                     following[7:0] == 8'h29 || following[7:0] == 8'h2b;
    wire next_cmp = following[7:0] == 8'h39 || following[7:0] == 8'h3b;
    wire next_test = following[7:0] == 8'h85;
    wire first = dst == decoded.rd;
    wire last = src == decoded.rd;
    wire fuse_use = room && decoded.op == MOV && decoded.src_mem && decoded.width == DWORD &&
                    decoded.disp[31:12] == {20{decoded.disp[11]}} && &following[15:14] &&
                    ((next_math && first && !last) || (next_cmp && (first ^ last)) ||
                     (next_test && first && last));
    // Two dword reads can share one line. The second instruction
    // must use exactly the same base with no index. Recognize [base],
    // [base+disp8] and the corresponding no-index ESP encodings.
    wire stack_sib = following[10:8] == 4;
    wire disp8 = following[15:14] == 1;
    wire [3:0] load_len = 4'd2 + {3'd0,stack_sib} + {3'd0,disp8};
    wire [31:0] load_disp = disp8 ? sign_byte(stack_sib ? following[31:24] : following[23:16]) : 0;
    wire backwards = decoded.disp == load_disp + 4;
    wire fuse_load = decoded.op == MOV && decoded.src_mem && decoded.width == DWORD &&
                     decoded.use_base && !decoded.use_index && decoded.base != decoded.rd &&
                     following[7:0] == 8'h8b && !following[15] && decoded.rd != following[13:11] &&
                     decoded.base == following[10:8] && (disp8 || decoded.base != 5) &&
                     (!stack_sib || following[23:16] == 8'h24) &&
                     (backwards || decoded.disp == load_disp - 4) &&
                     decoded.len <= 4'd12 - load_len &&
                     pc + {28'd0,decoded.len} + {28'd0,load_len} <= {7'd0,code_limit};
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
        if (comparison(x.op) || x.op == MOV) c.word_dest = fuse_branch || fuse_move;
        if (fuse_branch) c.data[23:8] = {relative_target[11:0],following[3:0]};
        if (fuse_move) c.data[23:18] = {dst,src};
        if (!sweep && (fuse_branch || fuse_move)) c.len = x.len + 4'd2;
        // Format 2 already carries a signed displacement and a
        // literal. A non-immediate MOV leaves that literal free.
        if (fuse_add) begin
            c.word_dest = 1;
            if (reg_first) begin
                c.format = 0;
                c.data = {counter,update_code,x.literal[11:0]};
            end else begin
                c.format = 2;
                c.data = {x.disp[11:0],counter,update_code};
            end
            if (!sweep) c.len = x.len + step;
        end
        // Code 11 with three low zero bits marks
        // a dependent register operation in the same 12-bit field.
        if (fuse_use) begin
            c.format = 2;
            c.word_dest = 1;
            c.data = {x.disp[11:0],first ? src : dst,2'b11,first,next_cmp,
                      next_test,following[5],3'b0};
            if (!sweep) c.len = x.len + 4'd2;
        end
        if (fuse_load) begin
            c.format = 2;
            c.word_dest = 1;
            c.data = {x.disp[11:0],following[13:11],2'b11,backwards,load_len[2:0],3'b010};
            if (!sweep) c.len = x.len + load_len;
        end
        return c;
    endfunction
    function automatic extension_t extension(input compact_t c);
        return {c.rd,c.rs,c.base,c.index,c.scale,c.src_mem,c.dst_mem,c.data};
    endfunction
    function automatic decoded_t expand_op(input compact_t c, input extension_t extra);
        decoded_t x;
        logic repeated;
        logic [31:0] operand;
        if (c.word_dest && comparison(c.op)) operand = {{24{c.data[7]}},c.data[7:0]};
        else if (c.word_dest && c.op == MOV) operand = {{14{c.data[17]}},c.data[17:0]};
        else operand = {{8{c.data[23]}},c.data};
        repeated = (c.op == MOVS || c.op == STOS) && c.format == 1;
        x = {c.op,c.width,c.len,c.word_dest,c.rs,c.rd,c.rs,
             c.src_mem,c.dst_mem,c.immediate,c.word_dest,repeated,
             c.use_base,c.index != 4,c.base,c.index,c.scale,64'b0};
        case (c.format)
            // Register arithmetic pairs use format zero exclusively.
            // Keep the opcode test off the speculative displacement path.
            0: x.literal = c.word_dest && c.width == DWORD && arithmetic(c.op) ?
                           {{20{c.data[11]}},c.data[11:0]} : operand;
            1: x.disp = operand;
            2: begin
                // Paired comparisons and register copies never use
                // this format. Both halves are already independent.
                x.disp = {{20{c.data[23]}},c.data[23:12]};
                x.literal = {20'd0,c.data[11:0]};
            end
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
    // Check the predicted arm against the comparison's committed
    // flags. Suppress both hits and misses on the wrong path before
    // they can issue, fault, or start a code fill.
    logic slot_valid, slot_miss, verifying, expected;
    logic [3:0] check_cc, pair_cc;
    logic [31:0] alternate, recovery;
    logic [11:0] check_index;
    logic [1:0] check_history;
    wire actual = branch(check_cc,flags[5],flags[4],flags[3],flags[1],flags[0]);
    // RET retires as the stack word arrives. Compare it one cycle
    // later, before the predicted instruction can execute or fill.
    logic verify_return;
    wire return_miss = verify_return && return_pc != pc;
    wire recover = return_miss || (verifying && expected != actual);
    assign valid = slot_valid && !recover;
    assign miss = slot_miss && !recover;
    wire available = !valid || accept;
    logic predicted, taken;
    // Predict nested returns using committed calls. A stack overwrite,
    // a non-local jump or circular wrap can only cause a redirect. RET
    // still reads architectural memory and checks the full loaded PC.
    logic [3:0] top;
    (* ramstyle = "MLAB, no_rw_check" *) logic [24:0] returns [16];
    always_ff @(posedge clk) begin
        if (reset) top <= 0;
        else if (sweep) returns[sweep_index[3:0]] <= 0;
        else if (accept && insn.op == CALL) begin
            returns[top] <= successor[24:0];
            top <= top + 1'b1;
        end else if (accept && insn.op == RET) top <= top - 1'b1;
    end
    // Only a conditional branch can retire without taking its
    // predicted jump. Jcc has no memory or multi-cycle form. Avoid
    // gating the fetch address with every instruction's retire logic.
    wire condition = branch(insn.cc,flags[5],flags[4],flags[3],flags[1],flags[0]);
    wire fallthrough = issuing && valid && predicted && insn.op == JCC && !condition;
    wire redirect = recover || fallthrough || (jump && !predicted);
    wire pop = available && active && !redirect;
    assign preview_valid = pop && hit;
    assign preview = expand_op(selected,extension(bank[1]));
    // Run each speculative base read and displacement add in parallel
    // with its tag compare. Select the sum only after tag comparison.
    // The CPU checks both source registers again on issue.
    wire [31:0] proposed [4];
    for (genvar n=0; n<4; n++) begin : g_address
        decoded_t candidate;
        // Only bank zero can start a two-bank instruction.
        assign candidate = expand_op(bank[n],n == 0 ? extension(bank[1]) : '0);
        // Select the register and test for a bypass in parallel.
        // The returning cache lane skips the register file read mux.
        wire [31:0] raw_base = predict_mask[candidate.base] ? guess : gpr[candidate.base];
        wire [31:0] base = candidate.use_base ? raw_base : 0;
        wire [31:0] offset = predict_mask[candidate.index] ? guess : gpr[candidate.index];
        wire [31:0] scaled_offset = offset << candidate.scale;
        wire [31:0] a = candidate.use_index ? scaled_offset : base;
        wire [31:0] b = candidate.use_index && candidate.use_base ? base : candidate.disp;
        assign proposed[n] = a + b;
    end
    assign preview_address = (proposed[0] & {32{select[0]}}) | (proposed[1] & {32{select[1]}}) |
                             (proposed[2] & {32{select[2]}}) | (proposed[3] & {32{select[3]}});
    // synthesis translate_off
    wire [31:0] predicted_gpr [8];
    for (genvar n=0; n<8; n++) begin : g_check_prediction
        assign predicted_gpr[n] = predict_mask[n] ? guess : gpr[n];
    end
    always_ff @(posedge clk) if (!reset && preview_valid && (!preview.use_index || !preview.use_base || preview.disp == 0))
        assert (preview_address == (preview.use_base ? predicted_gpr[preview.base] : 0) +
                (preview.use_index ? predicted_gpr[preview.index] << preview.scale : 0) + preview.disp);
    // synthesis translate_on
    wire lookup = redirect || reload || (pop && hit);
    // The decode window is at most 12 bytes. Compute the low
    // nibble and carry for every way while comparing tags. The
    // high part can only stay put or advance by one block.
    wire [4:0] step_pc [4];
    for (genvar n=0; n<4; n++) begin : g_step
        assign step_pc[n] = {1'b0,probing[3:0]} + {1'b0,bank[n].len};
    end
    wire [4:0] step_selected = (step_pc[0] & {5{select[0]}}) | (step_pc[1] & {5{select[1]}}) |
                               (step_pc[2] & {5{select[2]}}) | (step_pc[3] & {5{select[3]}});
    wire [27:0] next_block = probing[31:4] + 1'b1;
    wire [31:0] sequential = {step_selected[4] ? next_block : probing[31:4],step_selected[3:0]};
    // Decode control flow in parallel with the four tag checks.
    // Wide targets wait for execution. Keep the final way select
    // off the opcode comparison and the direction prediction.
    wire [3:0] is_return, is_direct, is_folded;
    for (genvar n=0; n<4; n++) begin : g_predict
        assign is_return[n] = bank[n].op == RET;
        assign is_direct[n] = bank[n].format == 0 && bank[n].immediate &&
            (bank[n].op == JMP || bank[n].op == CALL || (bank[n].op == JCC && taken));
        assign is_folded[n] = bank[n].word_dest && comparison(bank[n].op);
    end
    wire returning = |(select & is_return);
    wire predict = returning || |(select & is_direct);
    wire folded = |(select & is_folded);
    wire [31:0] folded_target = {probing[31:12],selected.data[23:12]};
    // A predicted branch can only redirect to its fallthrough.
    // Select the correction with the registered prediction while
    // execution decides whether to redirect. Recovery takes priority.
    wire [31:0] correction = predicted ? successor : target;
    wire [31:0] address = return_miss ? return_pc : recover ? recovery :
                           redirect ? correction :
                           reload ? pc : returning ? {7'd0,returns[top - 1'b1]} :
                           folded && taken ? folded_target : predict ? {{8{selected.data[23]}},selected.data} : sequential;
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
    // One training port. Prefer the older comparison on a collision
    // with an immediately following standalone conditional branch.
    wire train = verifying || (accept && insn.op == JCC);
    wire [11:0] train_index = verifying && !sweep ? check_index : write_index;
    logic bypass;
    logic [1:0] last_direction, direction, current;
    wire [1:0] history = bypass ? last_direction : direction;
    wire [1:0] prior = verifying ? check_history : current;
    wire [1:0] updated = (verifying ? actual : jump) ? (&prior ? prior : prior + 1'b1) :
                                                       (|prior ? prior - 1'b1 : prior);
    logic pair_taken;
    always_ff @(posedge clk) begin
        verify_return <= !reset && accept && insn.op == RET;
        verifying <= !reset && accept && second_branch;
        if (accept && second_branch) begin
            check_cc <= pair_cc;
            expected <= pair_taken;
            recovery <= alternate;
            check_index <= write_index;
            check_history <= current;
        end
        if (pop) begin
            second_branch <= folded;
            second_move <= selected.word_dest && selected.op == MOV && selected.format != 2;
            side <= selected.op == MOV ? selected.data[11:0] : selected.data[23:12];
            second_add <= selected.word_dest &&
                          ((selected.width == DWORD && arithmetic(selected.op)) ||
                           (selected.op == MOV && selected.format == 2 &&
                            (!(&selected.data[8:7]) || selected.data[0])));
            second_use <= selected.word_dest && selected.op == MOV &&
                          selected.format == 2 && &selected.data[8:7] && selected.data[2:0] == 0;
            second_load <= selected.word_dest && selected.op == MOV &&
                           selected.format == 2 && &selected.data[8:7] && selected.data[2:0] == 2;
            {move_dst,move_src} <= selected.data[23:18];
            pair_taken <= taken;
            pair_cc <= selected.data[11:8];
            alternate <= taken ? sequential : folded_target;
        end
    end
    always_ff @(posedge clk) begin
        if (sweep || train) directions[train_index] <= sweep ? 2'b01 : updated;
        if (lookup) begin
            direction <= directions[probe_index];
            bypass <= train && train_index == probe_index;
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
            slot_valid <= 0;
            slot_miss <= 0;
        end else if (redirect) begin
            active <= 1;
            slot_valid <= 0;
            slot_miss <= 0;
        end else if (fill) begin
            slot_miss <= 0;
        end else if (reload) begin
            active <= 1;
        end else if (pop) begin
            pc <= probing;
            successor <= sequential;
            insn <= preview;
            victim <= vacant[0] ? 0 : vacant[1] ? 1 : vacant[2] ? 2 :
                      vacant[3] ? 3 : replace_way;
            slot_valid <= hit;
            active <= hit;
            slot_miss <= !hit;
        end else if (accept) slot_valid <= 0;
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
        if (comparison(decoded.op) || decoded.op == MOV) x.word_dest = decoded.word_dest;
        if (fuse_branch || fuse_move) begin
            assert (x.len == decoded.len + 4'd2 && !wide);
            x.len = decoded.len;
        end
        if (fuse_add) begin
            assert (!fuse_move && !wide && !pair && x.len == decoded.len + step);
            assert ((reg_first ? other.data[23:12] : other.data[11:0]) == {counter,update_code});
            x.len = decoded.len;
            if (reg_first) x.word_dest = decoded.word_dest;
            else x.literal = 0;
        end
        if (fuse_use) begin
            assert (!fuse_move && !fuse_add && !wide && !pair && x.len == decoded.len + 2);
            assert (!x.immediate && &x.literal[8:7]);
            x.len = decoded.len;
            x.literal = 0;
        end
        if (fuse_load) begin
            assert (!fuse_move && !fuse_add && !fuse_use && !wide && !pair && x.len == decoded.len + load_len);
            x.len = decoded.len;
            x.literal = 0;
        end
        assert (x == decoded);
    end
    always_ff @(posedge clk) if (!reset && pop) begin
        assert ($onehot0(select));
        if (!$onehot0(same)) assert (paired && same == 4'b0011);
        if (hit) begin
            assert (sequential == probing + {28'd0,selected.len});
            assert (returning == (selected.op == RET));
            assert (predict == (returning || (selected.format == 0 && selected.immediate &&
                (selected.op == JMP || selected.op == CALL || (selected.op == JCC && taken)))));
            assert (folded == (selected.word_dest && comparison(selected.op)));
        end
        if (hit && selected.format == 3) assert (paired);
        if (!paired && ((same[0] && bank[0].format == 3) ||
                        (same[1] && bank[1].format == 3)))
            assert (!hit && !preview_valid && !lookup);
        if (same[2]) assert (bank[2].format != 3);
        if (same[3]) assert (bank[3].format != 3);
    end
    always_ff @(posedge clk) if (!reset) begin
        if (verify_return) assert (!verifying && (slot_valid || slot_miss));
        if (return_miss) assert (!valid && !miss && !accept && !pop && address == return_pc);
        assert (fallthrough == (accept && predicted && !jump && insn.op != RET));
        if (redirect && !recover) assert (address == (jump ? target : successor));
    end
    always_ff @(posedge clk) if (!reset && accept) begin
        if (predicted) assert (active && (insn.op == RET || (insn.immediate &&
            (insn.op == JCC || insn.op == JMP || insn.op == CALL))));
        if (insn.op == RET) assert (!jump && predicted && pop);
        if (predicted && jump) assert (target == probing);
        if (!predicted && !(second_branch && pair_taken)) assert (successor == probing);
        if (second_branch) assert (comparison(insn.op) && !jump);
        if (second_move) assert (insn.op == MOV && insn.rd != move_dst && insn.rd != move_src);
    end
    // synthesis translate_on
endmodule
