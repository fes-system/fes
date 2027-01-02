// SPDX-License-Identifier: GPL-3.0-or-later
// Native IA-32 application processor for a flat DPMI address space.
// Start loads an architectural checkpoint with an empty x87 stack.
// The only device cycles are SST-1 BAR0, the supplied timer word and
// the limited INT 31h service. All other accesses stay inside guest RAM.
module fes_ia32 (
    input logic clk, reset, start,
    input logic [31:0] entry, initial_flags,
    input logic [255:0] initial_regs,
    input logic [15:0] initial_control, initial_status, data_selector,
    input logic [24:0] text_lo, text_hi, clock_addr,
    input logic [31:0] clock_value,
    input logic stop_after_post,
    output logic request, store,
    output logic [19:0] block,
    output logic [255:0] payload,
    input logic ack,
    input logic [255:0] reply,
    output logic posted,
    output logic [23:0] bar_addr,
    output logic [31:0] bar_data,
    input logic bar_ready,
    output logic bar_read,
    input logic bar_done,
    input logic [31:0] bar_status,
    output logic [31:0] pc,
    output logic [7:0] fault,
    output logic running, retire, retire_pair, fetched, memory_miss, waiting_fp, waiting_bus,
    output logic [255:0] debug_regs,
    output logic [31:0] debug_flags
);
    import fes_ia32_pkg::*;
    typedef enum logic [4:0] {
        OFF, SWEEP, LAUNCH, ISSUE, FIRST, MORE, DECODE, INSTALL,
        LOAD, EXECUTE, WRITE, POST, SAVE_FP, PRODUCT,
        DIVIDE, SERVICE, FAIL
    } state_t;
    state_t state, next;
    logic [12:0] sweep_index;
    logic [31:0] gpr [8];
    wire [31:0] eax = gpr[0], ecx = gpr[1], edx = gpr[2];
    wire [31:0] esp = gpr[4], ebp = gpr[5], esi = gpr[6], edi = gpr[7];
    logic [15:0] es, ds;
    logic [5:0] flags;
    logic interrupts;
    wire condition;
    logic [31:0] target, successor, branch_addr;
    logic valid, jump, fetch_miss, decoded;
    decoded_t u, entry_op, preview;
    wire preview_valid, preview_hit, real_word;
    wire [31:0] preview_address;
    wire [31:0] guess;
    wire [7:0] predict_mask;
    logic consume, quick_write;
    // Read the architectural store value on issue, after any preceding
    // register update. The earlier probe selects only the destination.
    logic [63:0] fp_store;
    logic [31:0] post_data;
    logic fp_word;
    // Replicate a narrow operand to avoid another barrel shifter on a
    // preview hit. The write mask selects only the addressed bytes.
    wire [31:0] store_value = u.immediate ? u.literal : gpr[u.rs];
    wire [7:0] store_byte = u.immediate ? u.literal[7:0] :
        u.rs[2] ? gpr[{1'b0,u.rs[1:0]}][15:8] : store_value[7:0];
    wire [31:0] issue_word = fp_word ? fp_store[31:0] : u.op == CALL ? successor :
        u.width == BYTE ? {4{store_byte}} : u.width == WORD ? {2{store_value[15:0]}} : store_value;
    assign bar_data = fp_word ? fp_store[31:0] : post_data;
    logic [31:0] proposed;
    assign condition = branch(u.cc,flags[5],flags[4],flags[3],flags[1],flags[0]);
    assign running = state != OFF && state != SWEEP && state != LAUNCH && state != FAIL;
    assign fetched = state == DECODE;
    logic draining, read_status;
    assign bar_read = read_status && !store;
    for (genvar n=0; n<8; n++) begin : g_debug
        assign debug_regs[32*n +: 32] = gpr[n];
    end
    assign debug_flags = {20'd0,flags[5],1'b0,interrupts,1'b0,flags[4:3],1'b0,
                          flags[2],1'b0,flags[1],1'b1,flags[0]};

    // Only install entries whose entire instruction lies in the
    // immutable text range. The tag and set bits reconstruct every
    // guest PC bit and high aliases always miss. Check once per fill.
    wire [25:0] end_pc = {1'b0,pc[24:0]} + {22'b0,entry_op.len};
    wire complete = |entry_op.len && end_pc <= {1'b0,text_hi};
    // Resolve direct branches once. The cache keeps the absolute
    // target so speculative fetch needs no extra address adder.
    decoded_t cache_op;
    always_comb begin
        cache_op = entry_op;
        if (entry_op.immediate && (entry_op.op == JCC || entry_op.op == JMP || entry_op.op == CALL))
            cache_op.literal = pc + {28'd0,entry_op.len} + entry_op.literal;
    end
    logic [63:0] loaded;
    logic [31:0] following;
    logic [2:0] move_src, move_dst;
    logic second_load, second_use, second_add, second_move, second_branch;
    // The primary ALU and the independent update both read old
    // registers. INC and DEC preserve the carry produced by slot one.
    logic [11:0] side;
    wire [2:0] counter = side[11:9];
    wire reg_math = &side[8:7];
    wire byte_dec = side[8:7] == 2'b10 && side[1];
    wire [31:0] augend = gpr[counter];
    wire [31:0] delta = reg_math ? gpr[side[6:4]] : {{24{side[7]}},side[7:0]};
    wire operation_t update_op = !side[8] ? ADD :
                                 !reg_math ? (|side[1:0] ? DEC : INC) :
                                 side[3:1] == 5 ? SUB : side[3:1] == 6 ? XORR : ADD;
    wire [31:0] sum;
    wire [5:0] sum_flags;
    wire [31:0] updated_reg = byte_dec ? {augend[31:8],sum[7:0]} : sum;
    // A final swap ends execution exactly at the posted store.
    wire commit_add = second_add && !(posted && stop_after_post);
    wire load_pair = second_load && state == ISSUE;
    wire [31:0] next_load_pc = successor - {29'b0,side[5:3]};
    assign retire_pair = retire && (load_pair || second_move || second_branch || second_use || commit_add);
    fes_ia32_fetch fetch (
        .following,.code_limit(text_hi),.flags,.second_load,.second_use,.second_add,.side,.second_move,.second_branch,.move_src,.move_dst,
        .clk,.reset,.sweep(state == SWEEP),.sweep_index,
        .jump,.accept(retire),.issuing(state == ISSUE),.target,.return_pc(loaded[31:0]),
        .valid,.pc,.successor,.insn(u),.preview,.preview_valid,.gpr,.predict_mask,.guess,.preview_address,
        .miss(fetch_miss),.fill(decoded && state == INSTALL && complete),.decoded(cache_op)
    );
    logic [255:0] line, code_line;
    wire [351:0] window = {line[95:0],code_line};
    logic [95:0] bytes;
    fes_ia32_decode decoder (
        .clk,.reset,.start(state == DECODE),.bytes,.following,.done(decoded),.result(entry_op)
    );
    wire [4:0] lane_offset;
    wire [31:0] hit_value;
    logic cache_start, cache_write, cache_done, cancel;
    logic [31:0] address;
    logic [63:0] wdata, rdata;
    width_t size;
    logic [7:0] error;
    fes_ia32_cache cache (
        .clk,.reset,.sweep(state == SWEEP),.sweep_index(sweep_index[11:0]),
        .start(cache_start),.write(cache_write),.width(size),.cancel,
        .preview(proposed[24:0]),.preview_width(preview.width),.consume,.preview_hit,.quick_write,.issue_word,.fp_word,.real_word,
        .address(address[24:0]),.wdata,.offset(lane_offset),.lane_data(hit_value),.done(cache_done),.missed(memory_miss),.draining,
        .rdata,.line,.request,.store,.block,.payload,.ack,.reply
    );

    wire [31:0] base = u.use_base ? gpr[u.base] : 0;
    wire [31:0] index = u.use_index ? gpr[u.index] << u.scale : 0;
    wire [31:0] ea = base + index + u.disp;
    function automatic logic [31:0] value(input logic [2:0] id, input width_t size_code);
        logic [31:0] v;
        v = gpr[size_code == BYTE ? {1'b0,id[1:0]} : id];
        if (size_code == BYTE && id[2]) return {24'd0,v[15:8]};
        return narrow(v,size_code);
    endfunction
    wire [31:0] left = u.dst_mem ? loaded[31:0] : value(u.rd,u.width);
    wire [31:0] right = u.immediate ? u.literal :
                        u.src_mem ? narrow(loaded[31:0],u.width) : value(u.rs,u.width);
    // Indirect near branches use full dword operands only. Keep the
    // high-byte register and narrowing muxes off the fetch address.
    wire [31:0] dest = u.immediate ? u.literal : u.src_mem ? loaded[31:0] : gpr[u.rs];
    logic [31:0] alu_out;
    logic [5:0] alu_flags;
    // D3 can only select CL. Avoid routing a variable GPR read
    // through the shifter for a count that never uses it.
    wire [4:0] shift_count = u.immediate || u.op == SHRD ? u.literal[4:0] : ecx[4:0];
    fes_ia32_alu alu (
        .op(u.op),.width(u.width),.lhs(left),.rhs(right),.count(shift_count),
        .flags,.result(alu_out),.next_flags(alu_flags)
    );

    fes_ia32_alu update_alu (
        .op(update_op),.width(byte_dec ? BYTE : DWORD),.lhs(augend),.rhs(delta),
        .count(5'd0),.flags({5'd0,u.op == MOV ? flags[0] : alu_flags[0]}),
        .result(sum),.next_flags(sum_flags)
    );

    logic signed [31:0] mul_a, mul_b;
    wire signed [63:0] product = mul_a * mul_b;
    logic div_start, div_done, div_bad, div_busy;
    logic [31:0] quotient, remainder;
    fes_ia32_divide divide (
        .clk,.reset,.start(div_start),.signed_op(u.op == IDIV),
        .dividend({edx,eax}),.divisor(right),.busy(div_busy),.done(div_done),
        .fault(div_bad),.quotient,.remainder
    );

    wire float_t fp = float_t'(u.literal[$bits(float_t)-1:0]);
    logic fp_valid, fp_ready, fp_invalid;

    logic [15:0] fp_status;
    assign waiting_fp = fp_valid && !fp_ready;
    fes_ia32_float fpu (
        .clk,.reset,.init(start),.initial_status,.initial_control,
        .valid(fp_valid),.from_mem(u.src_mem),.to_mem(u.dst_mem),.op(fp),
        .width(u.width),.operand(loaded),.incoming(rdata[31:0]),.direct(state != EXECUTE),
        .ready(fp_ready),.invalid(fp_invalid),
        .stored(fp_store),.status(fp_status)
    );
    logic svc_start, svc_req, svc_write, svc_done, svc_fault;
    logic [31:0] svc_addr, svc_data;
    width_t svc_width;
    fes_ia32_cd cd (
        .clk,.reset,.start(svc_start),.edi,.request(svc_req),.write(svc_write),
        .address(svc_addr),.data(svc_data),.width(svc_width),
        .ack(cache_done),.value(rdata[31:0]),.done(svc_done),.fault(svc_fault)
    );

    wire stack_read = u.op == RET || u.op == POP || u.op == LEAVE || u.op == POP_SEG;
    wire explicit_read = u.src_mem || (u.dst_mem && u.op != MOV && u.op != SREG &&
                         u.op != FLOAT && u.op != POP && u.op != SETCC);
    wire read_operand = explicit_read || stack_read || u.op == MOVS;
    wire string_op = u.op == MOVS || u.op == STOS;
    wire [31:0] segment = {16'd0,u.rs == 0 ? es : u.rs == 2 ? data_selector : ds};
    function automatic logic [31:0] move_value(input operation_t op, input width_t sz,
                                                input logic [31:0] x);
        if (op == MOVSX) return sz == BYTE ? sign_byte(x[7:0]) : sign_word(x[15:0]);
        return narrow(x,sz);
    endfunction
    logic write_reg, set_flags, load_seg;
    logic [2:0] dst;
    width_t out_width;
    logic [31:0] result;
    logic [5:0] new_flags;
    logic [15:0] segment_value;
    wire [31:0] reg_mask = out_width == BYTE ? (dst[2] ? 32'hff00 : 32'hff) :
                           out_width == WORD ? 32'hffff : 32'hffffffff;
    wire [2:0] reg_number = out_width == BYTE ? {1'b0,dst[1:0]} : dst;
    wire [31:0] shifted_result = out_width == BYTE && dst[2] ? result << 8 : result;
    wire [31:0] string_step = 32'd1 << u.width;
    wire execute = (state == ISSUE && valid) || state == EXECUTE;

    // Speculatively read the tag and data RAMs. Check the registered
    // effective address in parallel with that read. A cancelled lookup
    // cannot modify data, mark a line dirty or issue a miss transaction.
    logic checking, checked_write;
    logic [31:0] checked;
    width_t checked_size;
    // Compare each protected boundary with the start of the access.
    // The width can affect only its final eight bytes. Checking the
    // short distance avoids a full-width add followed by a compare.
    wire [3:0] byte_count = 4'd1 << checked_size;
    function automatic logic inside_access(input logic [25:0] distance_to_start);
        return distance_to_start[25:3] == 0 &&
               {1'b0,distance_to_start[2:0]} < byte_count;
    endfunction
    wire [25:0] to_code = {1'b0,text_lo} - {1'b0,checked[24:0]};
    wire [25:0] to_tick = {1'b0,clock_addr} - {1'b0,checked[24:0]};
    wire hits_code = checked[24:0] < text_hi && (to_code[25] || inside_access(to_code));
    // Distances -1 through -3 start inside the four-byte timer.
    wire hits_clock = (&to_tick[25:2] && |to_tick[1:0]) || inside_access(to_tick);
    wire over_end = &checked[24:3] && {1'b0,checked[2:0]} + byte_count > 4'd8;
    wire device = checking && checked[31:24] == 8'hd0 && (state == LOAD || state == WRITE);
    wire timer = checking && checked == {7'd0,clock_addr} && state == LOAD;
    wire bad_device = device && (checked[1:0] != 0 || (!checked_write && checked[23:0] != 0));
    // Both the address and data are already registered in WRITE.
    // Only a blocked post needs to keep the transaction for another cycle.
    wire post_now = state == WRITE && device && !bad_device && checked_size == DWORD;
    // A buffered eviction may overlap L1 hits, but cannot be
    // overtaken by a status read or a posted write. Count only
    // the time a pending write-back blocks the CPU.
    wire posting = post_now || state == POST;
    assign posted = posting && !store;
    assign waiting_bus = request && (!store || draining || read_status || posting);
    wire bad_memory = checked[31:25] != 0 || over_end ||
                      (checked_write && (hits_code || hits_clock));
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset && checking) begin
        logic [32:0] past;
        past = {1'b0,checked} + (33'd1 << checked_size);
        assert (bad_memory == (past > 33'h02000000 || (checked_write &&
                ((checked < {7'd0,text_hi} && past > {8'd0,text_lo}) ||
                 (checked < {7'd0,clock_addr}+4 && past > {8'd0,clock_addr})))));
    end
    // synthesis translate_on
    assign cancel = checking && (device || timer || bad_memory);
    wire [63:0] fetched_word = bar_read ? {32'd0,bar_status} : timer ? {32'd0,clock_value} : rdata;
    wire load_ready = cache_done || (timer && checking) || (bar_read && bar_done);
    wire moving = u.op == MOV || u.op == MOVSX || u.op == MOVZX;
    logic do_store, read_data, advance_string;
    // Look up a memory operand while the preceding instruction
    // executes. Only use the result on issue, with a matching tag,
    // stable source registers and an in-range, single-line RAM address.
    // Complex operands, I/O, misses and conflicts use the regular port.
    wire preview_stack = preview.op == RET || preview.op == POP ||
                         preview.op == LEAVE || preview.op == POP_SEG;
    // Predict the implicit stack adjustment in a train of pushes and
    // pops. Check it against the actual ESP before consuming the probe.
    // In particular a POP ESP can install an arbitrary stack address.
    wire pushing = (preview.op == PUSH || preview.op == CALL) && !preview.src_mem;
    wire decrement = valid && (u.op == PUSH || u.op == PUSH_SEG || u.op == CALL);
    wire increment = valid && (u.op == POP || u.op == POP_SEG || u.op == RET);
    // RET n discards its arguments. A caller can instead clean up
    // with ADD ESP,imm, including an independent second instruction.
    wire add_sp = u.op == ADD && u.immediate && !u.dst_mem &&
                  u.width == DWORD && u.rd == 4;
    wire pair_sp = second_add && !side[8] && counter == 4;
    wire [31:0] stack_delta = decrement ? -32'd4 :
                              increment ? (u.op == RET ? u.literal + 4 : 32'd4) :
                              pair_sp ? delta : add_sp ? u.literal : 0;
    wire [31:0] predicted_sp = esp + stack_delta;
    logic [31:0] expected_sp;
    // Pick one speculative register before the fetch tags resolve.
    // All four banks can use it in either operand of their existing
    // adder. Even a partial, misaligned or superseded result must
    // match the complete committed register before a probe can hit.
    wire stack_update = decrement || increment || add_sp;
    wire [7:0] hit_byte = hit_value[8*lane_offset[1:0] +: 8];
    wire byte_load = moving && u.src_mem && u.width == BYTE && (u.op != MOV || !u.rd[2]);
    wire [31:0] extended_byte = {{24{u.op == MOVSX && hit_byte[7]}},hit_byte};
    wire move = u.op == MOV && !u.dst_mem && u.width == DWORD;
    wire adjust = (u.op == ADD || u.op == SUB) && !u.dst_mem &&
                  !u.src_mem && u.width == DWORD;
    wire [31:0] rhs = u.immediate ? u.literal : gpr[u.rs];
    wire [31:0] adjusted = u.op == SUB ? gpr[u.rd] - rhs : gpr[u.rd] + rhs;
    assign guess = stack_update ? predicted_sp : adjust ? adjusted :
                        byte_load ? extended_byte : u.src_mem ? hit_value : rhs;
    wire [2:0] guess_id = stack_update ? 3'd4 : u.rd;
    assign predict_mask = stack_update || byte_load || move || adjust ?
                          8'b1 << guess_id : 0;

    logic [7:0] changed, predicted_regs;
    logic [2:0] expected_id;
    logic [31:0] expected_value;
    wire confirmed = gpr[expected_id] == expected_value;
    wire [7:0] stable_regs = (predicted_regs & {8{confirmed}}) |
                             (~predicted_regs & ~changed);
    // The string source advances by the preceding transfer width.
    // The preview never authorizes a transfer by itself, including
    // after a zero-count REP or a stack return with extra cleanup.
    wire [31:0] next_source = esi + string_step;
    // REP holds the decode slot while the current write completes.
    // Preview the next source even though fetch has no new slot.
    wire repeat_source = (state == WRITE || state == POST) && u.op == MOVS &&
                         u.repeat_string && ecx != 1;
    assign proposed = repeat_source ? next_source :
                      preview.op == MOVS ? (u.op == MOVS ? next_source : esi) :
                      pushing ? predicted_sp - 4 :
                      preview_stack ? (preview.op == LEAVE ? ebp : predicted_sp) :
                      preview_address;
    logic previewed;
    logic [31:0] probed;
    wire push_reg = (u.op == PUSH || u.op == CALL) && !u.src_mem;
    wire stable_base = u.op == MOVS ? probed == esi :
                       u.op == LEAVE ? !changed[5] :
                       stack_read || push_reg ? expected_sp == esp :
                       !u.use_base || stable_regs[u.base];
    wire [5:0] end_offset = {1'b0,probed[4:0]} + (6'd1 << u.width);
    wire stable_index = !u.use_index || ((!u.use_base || u.disp == 0) && stable_regs[u.index]);
    wire operand_hit = previewed && preview_hit && stable_index &&
                          stable_base && ~|probed[31:25] && probed[24:0] != clock_addr && end_offset <= 32;
    // Bypass the byte rotator for a naturally aligned dword. The
    // cache line includes the preceding store's merged data. Compute
    // in parallel with tag and scoreboard checks, qualify with consume.
    // A checked RAM read retains its original byte offset through a
    // refill. Share the issue bypass on completion too. An aligned
    // dword or a single byte cannot span two lines.
    wire ram_operand = consume || (state == LOAD && cache_done);
    wire direct = u.width == DWORD && lane_offset[1:0] == 0;
    // An aligned adjacent lane never crosses a page or a protection
    // boundary within RAM. Skip the entire timer line conservatively.
    wire [2:0] neighbor = probed[4:2] + (side[6] ? 3'd7 : 3'd1);
    wire [31:0] neighbor_value = line[32*neighbor +: 32];
    wire same_line = direct && probed[4:2] != (side[6] ? 0 : 7) &&
                     probed[24:5] != clock_addr[24:5];
    wire memory_math = u.src_mem && (u.op == ADD || u.op == SUB);
    wire memory_compare = u.op == CMP || u.op == TEST;
    wire [31:0] forwarded = state == EXECUTE ? loaded[31:0] : hit_value;
    wire [31:0] other_value = second_use ? gpr[u.literal[11:9]] :
                              u.src_mem ? gpr[u.rd] : u.immediate ? u.literal : gpr[u.rs];
    wire memory_first = second_use ? u.literal[6] : u.dst_mem;
    wire keep_load = second_use && (u.literal[5] || u.literal[4]);
    wire test_zero = second_use && u.literal[4];
    wire subtract_hit = second_use ? u.literal[3] : u.op == SUB || u.op == CMP;
    wire logical_hit = test_zero || u.op == TEST;
    wire [31:0] fast_result;
    wire [5:0] fast_flags;
    // Fixed width and three opcodes allow synthesis to drop all
    // shifters, partial-register and carry-input selection here.
    fes_ia32_alu hit_alu (
        .op(logical_hit ? TEST : subtract_hit ? SUB : ADD),.width(DWORD),
        .lhs(memory_first ? forwarded : other_value),
        .rhs(test_zero ? forwarded : memory_first ? other_value : forwarded),
        .count(5'd0),.flags(6'd0),.result(fast_result),.next_flags(fast_flags)
    );
    // A byte comparison needs only the selected byte and the flags.
    // Keep the dword carry chain independent of byte and high-register selection.
    wire [7:0] other_byte = u.src_mem ? left[7:0] : right[7:0];
    wire [5:0] byte_flags;
    /* verilator lint_off PINCONNECTEMPTY */
    fes_ia32_alu byte_compare (
        .op(u.op == TEST ? TEST : CMP), .width(BYTE),
        .lhs({24'd0,u.dst_mem ? hit_byte : other_byte}),
        .rhs({24'd0,u.dst_mem ? other_byte : hit_byte}),
        .count(5'd0), .flags(6'd0), .result(), .next_flags(byte_flags)
    );
    /* verilator lint_on PINCONNECTEMPTY */
    // Check the containing dword conservatively for narrow writes.
    // The timer is aligned, but a text boundary need not be.
    // Code, the timer and the BAR still use the checked slow path.
    wire aligned_store = u.width == BYTE || (u.width == WORD && !probed[0]) ||
                         (u.width == DWORD && probed[1:0] == 0);
    wire immediate_write = operand_hit && (u.op == MOV || push_reg) && aligned_store &&
                           probed[24:2] != clock_addr[24:2] &&
                           (probed[24:0] >= text_hi || probed + 4 <= {7'd0,text_lo});
    always_ff @(posedge clk) begin
        probed <= proposed;
        expected_sp <= predicted_sp;
        predicted_regs <= predict_mask;
        expected_id <= guess_id;
        expected_value <= guess;
        previewed <= !reset && (preview_valid || repeat_source);
    end
    // Scoreboard every write, including implicit stack, string and
    // partial-register updates. A later write to the same GPR wins.
    task automatic put_reg(input logic [2:0] id, input logic [31:0] bits);
        gpr[id] <= bits;
        changed[id] <= 1;
    endtask
    wire executable = pc[31:25] == 0 && pc[24:0] >= text_lo && pc[24:0] < text_hi;

    always_comb begin
        next = state;
        read_data = 0;
        consume = 0;
        quick_write = 0;
        cache_start = 0;
        cache_write = 0;
        do_store = 0;
        size = u.width;
        address = ea;
        wdata = {32'd0,right};
        retire = 0;
        jump = 0;
        target = dest;
        error = 0;
        fp_valid = 0;
        div_start = 0;
        svc_start = 0;
        write_reg = 0;
        dst = u.rd;
        result = right;
        out_width = u.op == MOVSX || u.op == MOVZX ? (u.word_dest ? WORD : DWORD) : u.width;
        set_flags = 0;
        new_flags = alu_flags;
        advance_string = 0;
        load_seg = 0;
        segment_value = right[15:0];

        case (state)
            OFF: if (start) begin
                next = SWEEP;
                if ((initial_flags & 32'hfffff528) != 0 || !initial_flags[1] ||
                    initial_control[5:0] != 63 || initial_control[9:8] == 1) error = 9;
            end
            SWEEP: if (&sweep_index) next = LAUNCH;
            LAUNCH: begin jump = 1; target = entry; next = ISSUE; end
            ISSUE: if (fetch_miss) begin
                if (!executable) error = 1;
                address = {pc[31:5],5'd0};
                size = DWORD;
                cache_start = executable;
                next = FIRST;
            end
            FIRST: if (cache_done) next = pc[4:0] > 20 ? MORE : DECODE;
            MORE: begin
                address = {pc[31:5],5'd0} + 32;
                size = DWORD;
                cache_start = 1;
                next = INSTALL;
            end
            DECODE: next = INSTALL;
            INSTALL: if (cache_done) next = DECODE;
                else if (decoded) begin
                    if (!complete) error = 2;
                    else next = ISSUE;
                end
            SAVE_FP: begin wdata = fp_store; do_store = 1; end
            WRITE,POST: if (posting && (store || !bar_ready)) next = POST;
            else if (posted || cache_done) begin
                retire = 1;
                if (u.op == CALL) begin jump = 1; target = branch_addr; end
                if (string_op) begin
                    advance_string = 1;
                    if (u.repeat_string && ecx != 1) begin retire = 0; next = ISSUE; end
                end
                if (u.op == ADD || u.op == ORR || u.op == ADC || u.op == SBB ||
                    u.op == ANDD || u.op == SUB || u.op == XORR || u.op == NEG ||
                    u.op == INC || u.op == DEC) set_flags = 1;
            end
            PRODUCT: begin
                result = product[31:0]; write_reg = 1; retire = 1;
                set_flags = 1; new_flags = flags;
                new_flags[5] = product[63:32] != {32{product[31]}};
                new_flags[0] = new_flags[5];
            end
            DIVIDE: if (div_done) begin
                if (div_bad) error = 5;
                else retire = 1;
            end
            SERVICE: begin
                cache_start = svc_req;
                address = svc_addr; wdata = {32'b0,svc_data};
                size = svc_width; cache_write = svc_write;
                if (svc_fault) error = 6;
                if (svc_done) begin
                    new_flags = flags; new_flags[0] = 0; set_flags = 1;
                    retire = 1;
                end
            end
            default: ;
        endcase

        if (execute) begin
            if (u.op == ILLEGAL) error = 2;
            else if (string_op && u.repeat_string && ecx == 0) retire = 1;
            else if (state == ISSUE && read_operand) begin
                if (stack_read) address = u.op == LEAVE ? ebp : esp;
                if (u.op == MOVS) address = esi;
                if (operand_hit) consume = 1;
                else begin read_data = 1; next = LOAD; end
            end else case (u.op)
                NOP, CLI, STI, CLD: retire = 1;
                MOV, MOVZX, MOVSX, LEA, SETCC, SREG, CWDE, CDQ: begin
                    case (u.op)
                        LEA: result = ea;
                        SETCC: result = {31'd0,condition};
                        SREG: result = segment;
                        CWDE: begin
                            dst = 0;
                            result = u.width == WORD ? sign_byte(eax[7:0]) : sign_word(eax[15:0]);
                        end
                        CDQ: begin
                            dst = 2;
                            result = {32{u.width == WORD ? eax[15] : eax[31]}};
                        end
                        default: result = move_value(u.op,u.width,right);
                    endcase
                    if (u.dst_mem) begin
                        if (immediate_write) begin quick_write = 1; retire = 1; end
                        else begin do_store = 1; wdata = {32'd0,result}; end
                    end
                    else begin write_reg = 1; retire = 1; end
                end
                XCHG: begin write_reg = 1; retire = 1; end
                ADD, ORR, ADC, SBB, ANDD, SUB, XORR, CMP, TEST, INC, DEC, NEG, INV,
                SHL, SHR, SAR, SHRD: begin
                    result = alu_out;
                    if (u.dst_mem && u.op != CMP && u.op != TEST) begin
                        wdata = {32'd0,alu_out};
                        do_store = 1;
                    end else begin
                        set_flags = 1;
                        write_reg = u.op != CMP && u.op != TEST;
                        retire = 1;
                    end
                end
                IMUL, IMUL3, IMUL_WIDE: next = PRODUCT;
                DIV, IDIV: begin div_start = 1; next = DIVIDE; end
                JCC, JMP: begin jump = u.op == JMP || condition; retire = 1; end
                CALL, PUSH, PUSH_SEG: begin
                    if (immediate_write) begin
                        quick_write = 1;
                        retire = 1;
                        jump = u.op == CALL;
                    end else do_store = 1;
                    address = esp - 4;
                    if (u.op == CALL) wdata = {32'd0,successor};
                    if (u.op == PUSH_SEG) wdata = {32'd0,segment};
                end
                POP: begin
                    do_store = 1; wdata = loaded;
                end
                // Check the selector after registering the aligned load.
                // A trap cancels retirement before ESP or ES/DS changes.
                POP_SEG: begin load_seg = 1; segment_value = loaded[15:0]; retire = 1; end
                LSEG: begin load_seg = 1; retire = 1; end
                SAHF: begin
                    new_flags = {flags[5],eax[15:14],eax[12],eax[10],eax[8]};
                    set_flags = 1; retire = 1;
                end
                MOVS, STOS: begin
                    do_store = 1;
                    address = edi;
                    wdata = u.op == STOS ? {32'd0,eax} : loaded;
                end
                FLOAT: begin
                    fp_valid = 1;
                    if (fp_invalid) error = 7;
                    else if (fp_ready) begin
                        if (fp.op == F_SSW) begin
                            dst = 0; result = {16'd0,fp_status}; out_width = WORD; write_reg = 1;
                        end
                        // An aligned single can round while its tag is
                        // read. All other widths and alignments still
                        // use the ordinary rotation and split path.
                        if (!u.dst_mem) retire = 1;
                        else if (u.width == DWORD && ea[1:0] == 0) do_store = 1;
                        else next = SAVE_FP;
                    end
                end
                INT31: if (eax[15:0] == 16'h0300 && gpr[3][7:0] == 8'h2f && ecx[15:0] == 0) begin
                    svc_start = 1;
                    next = SERVICE;
                end else error = 6;
                default: error = 2;
            endcase
        end
        if (consume || (state == LOAD && load_ready)) begin
            next = EXECUTE;
            // A normal single needs only a change of exponent bias
            // and zero padding. Offer the word on the cache return.
            // A busy lane retries with the registered operand.
            if (u.op == FLOAT && u.src_mem && u.width == DWORD && fp.op != F_ILD &&
                real_word && !bar_read && !timer) begin
                fp_valid = 1;
                if (fp_invalid) error = 7;
                else if (fp_ready) retire = 1;
            end else if (u.op == IMUL || u.op == IMUL3 || u.op == IMUL_WIDE) begin
                next = PRODUCT;
            end else if (moving && !second_use && (!second_load || (consume && same_line))) begin
                // A paired miss or misaligned load retries with the
                // registered checked word. Never issue the MOV alone.
                result = move_value(u.op,u.width,fetched_word[31:0]);
                write_reg = 1;
                retire = 1;
            end else if (u.op == RET) begin
                // RET always has a prediction. Only a mismatch on
                // the next clock redirects fetch, never this read.
                retire = 1;
            end else if (u.op == POP && !u.dst_mem || u.op == LEAVE) begin
                result = fetched_word[31:0];
                dst = u.op == LEAVE ? 3'd5 : u.rd;
                write_reg = 1;
                retire = 1;
            end
        end
        if (ram_operand && u.width == BYTE && memory_compare) begin
            set_flags = 1;
            new_flags = byte_flags;
            retire = 1;
        end
        if ((ram_operand && direct && (memory_math || memory_compare || second_use)) ||
            (state == EXECUTE && second_use)) begin
            result = keep_load ? forwarded : fast_result;
            write_reg = memory_math || second_use;
            set_flags = 1;
            new_flags = fast_flags;
            retire = 1;
        end
        // Miss, stale probe, unaligned data or a line boundary. Retire
        // only the first checked load and fetch the second at its own
        // PC, so it can miss, read a device or fault independently.
        if (state == EXECUTE && second_load) begin
            jump = 1;
            target = next_load_pc;
        end
        if (do_store) begin
            cache_start = 1;
            cache_write = 1;
            next = WRITE;
        end
        if (read_data) cache_start = 1;
        if (checking) begin
            if (device || timer) begin
                if (bad_device || checked_size != DWORD) error = 4;
            end else if (bad_memory) error = 3;
        end
        if (retire) next = ISSUE;
        if (error != 0) begin
            retire = 0;
            jump = 0;
            next = FAIL;
        end
        // Selector checks belong only to LSEG and POP_SEG. Neither
        // can redirect fetch, so keep this check off the jump mux.
        if (load_seg && segment_value != 0 && segment_value != data_selector) begin
            error = 8;
            retire = 0;
            next = FAIL;
        end
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= OFF;
            fault <= 0;
            sweep_index <= 0;
            checking <= 0;
            read_status <= 0;
        end else begin
            // End execution on acceptance of the final BAR write. This
            // keeps the host state out of every instruction's issue path.
            state <= posted && bar_ready && stop_after_post ? OFF : next;
            if (state == SWEEP) sweep_index <= sweep_index + 1'b1;
            if (error != 0) fault <= error;
            checking <= cache_start;
            if (checking && device && !checked_write && !bad_device && checked_size == DWORD) read_status <= 1;
            else if (bar_read && bar_done) read_status <= 0;
        end
        checked <= address;
        checked_write <= cache_write;
        checked_size <= size;
        if (cache_done && state == FIRST) begin
            code_line <= line;
            bytes <= 96'(line >> {pc[4:0],3'b0});
        end
        if (cache_done && state == INSTALL) bytes <= 96'(window >> {pc[4:0],3'b0});
        // Only a checked preview hit or completed LOAD reaches a consumer.
        if (state == LOAD || consume) loaded <= fetched_word;
        // The FPU holds the stored value until the next real store.
        // No other instruction can issue on a cache miss or a full BAR.
        if (reset || retire) fp_word <= 0;
        else if (do_store) fp_word <= u.op == FLOAT && state != SAVE_FP;
        if (do_store) begin
            post_data <= wdata[31:0]; bar_addr <= address[23:0];
            branch_addr <= dest;
        end
        // The r/m32 operand always feeds the same multiplier input.
        // On a miss, wait for the checked return including both halves
        // of a split read. Only PRODUCT can commit the captured inputs.
        mul_a <= $signed(u.op == IMUL3 ? u.literal : gpr[u.rd]);
        mul_b <= $signed(u.src_mem ? fetched_word[31:0] : gpr[u.rs]);

        changed <= 0;
        if (start) begin
            for (int i=0; i<8; i++) gpr[i] <= initial_regs[32*i +: 32];
            flags <= {initial_flags[11],initial_flags[7:6],initial_flags[4],initial_flags[2],initial_flags[0]};
            interrupts <= initial_flags[9];
            es <= data_selector;
            ds <= data_selector;
        end else if (!reset && error == 0) begin
            if (retire) begin
                // The second destination uses the same scoreboard as
                // the first. Neither updates on a load fault or stall.
                if (load_pair || second_move || commit_add)
                    put_reg(second_move ? move_dst : counter,
                            load_pair ? neighbor_value : second_add ? updated_reg : gpr[move_src]);
                if (set_flags) flags <= new_flags;
                if (commit_add) flags <= sum_flags;
                if (u.op == CLI || u.op == STI) interrupts <= u.op == STI;
                if (load_seg) begin
                    if ((u.op == LSEG ? u.rd : u.rs) == 0) es <= segment_value;
                    else ds <= segment_value;
                end
                case (u.op)
                    CALL,PUSH,PUSH_SEG: put_reg(4, esp - 4);
                    POP,POP_SEG: put_reg(4, esp + 4);
                    LEAVE: put_reg(4, ebp + 4);
                    RET: put_reg(4, esp + 4 + u.literal);
                    IMUL_WIDE: put_reg(2,product[63:32]);
                    DIV, IDIV: begin put_reg(0, quotient); put_reg(2, remainder); end
                    XCHG: put_reg(u.rs, left);
                    default: ;
                endcase
                if (write_reg)
                    put_reg(reg_number, (gpr[reg_number] & ~reg_mask) | (shifted_result & reg_mask));
            end
            if (advance_string) begin
                if (u.repeat_string) put_reg(1, ecx - 1);
                if (u.op == MOVS) put_reg(6, next_source);
                put_reg(7, edi + string_step);
            end
        end
    end
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset) begin
        if (execute && (u.op == JMP || u.op == CALL || u.op == JCC))
            assert (dest == right);
        if (load_seg) assert (!jump);
        if (valid && (u.op == SHL || u.op == SHR || u.op == SAR))
            assert (shift_count == right[4:0]);
        if (quick_write) begin
            assert (state == ISSUE && valid && address == probed && !read_operand &&
                    !posted && ~|address[31:25] && address[24:0] != clock_addr &&
                    !(address[24:0] < text_hi && address + 4 > {7'b0,text_lo}) &&
                    aligned_store && !cache_start && narrow(wdata[31:0],size) == narrow(issue_word,size));
        end
        if (ram_operand) assert (!timer && !bar_read && (consume || state == LOAD));
        if (consume) assert (state == ISSUE && valid && address == probed &&
                            probed[31:25] == 0 && probed[24:0] != clock_addr &&
                            ({27'd0,probed[4:0]} + (32'd1 << size)) <= 32 && !bar_read);
        if (ram_operand && u.width == BYTE) assert (hit_byte == rdata[7:0]);
        if (ram_operand && direct) assert (hit_value == rdata[31:0]);
        if (retire && u.op == RET)
            assert (consume || (state == LOAD && load_ready));
        if (retire && load_pair)
            assert (consume && same_line && u.op == MOV && u.src_mem && write_reg &&
                    u.rd != counter && u.rd != u.base && !second_add && !second_use);
        if (retire && second_use)
            assert (u.op == MOV && u.src_mem && !u.dst_mem && !u.immediate &&
                    u.width == DWORD && write_reg && set_flags && !second_add && !second_move);
        if (start) assert (state == OFF);
        if (div_start) assert (!div_busy);
        if (retire) assert (valid && executable && |u.len && successor <= {7'd0,text_hi});
        if (posted) assert (bar_addr[1:0] == 0);
        if (bar_read || posted) assert (!request);
        if (draining) assert (store && request);
        if (fp_word && state != FAIL)
            assert ((state == WRITE || state == POST) && valid && u.dst_mem &&
                    u.op == FLOAT && u.width == DWORD && bar_addr[1:0] == 0);
    end
    // synthesis translate_on
endmodule
