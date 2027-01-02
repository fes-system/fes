// SPDX-License-Identifier: GPL-3.0-or-later
// Stack adapter for the shared x87 arithmetic lanes. FXCH exchanges names,
// so the pipeline can still return a product to its original physical slot.
module fes_ia32_float (
    input logic clk, reset, init,
    input logic [15:0] initial_control, initial_status,
    input logic valid, from_mem, to_mem,
    input fes_ia32_pkg::float_t op,
    input fes_ia32_pkg::width_t width,
    input logic [63:0] operand,
    input logic [31:0] incoming,
    input logic direct,
    output logic ready, invalid,
    output logic [15:0] status,
    output logic [63:0] stored
);
    import fes_ia32_pkg::*;
    import fes_x87_pkg::*;
    logic [15:0] control;
    logic [5:0] exceptions;
    logic [2:0] flags, top;
    logic [2:0] names [8];
    logic [79:0] registers [8];
    logic [7:0] used, pending;
    logic comparing;
    wire [2:0] head = names[top];
    wire [2:0] other = names[top + op.st];
    wire [2:0] next_slot = names[top - 3'd1];
    logic returned;
    result_t response;
    // A dependent operation can consume a rounded result on its write
    // edge. Compare physical slots because FXCH may have renamed ST(i).
    wire short_return, short_pe, use_short;
    wire [2:0] short_slot;
    wire [79:0] short_value;
    wire short_head = short_return && short_slot == head;
    wire short_other = short_return && short_slot == other;
    wire forward_head = (returned && response.slot[2:0] == head) || short_head;
    wire forward_other = (returned && response.slot[2:0] == other) || short_other;
    wire [79:0] first = short_head ? short_value : forward_head ? response.value : registers[head];
    wire [79:0] indexed = short_other ? short_value : forward_other ? response.value : registers[other];
    assign status = {1'b0,flags[2],top,flags[1],1'b0,flags[0],2'b0,exceptions};

    // Select the leading byte and count leading zeros inside the bytes
    // in parallel. This keeps the integer sign conversion and size mux
    // out of a serial 64-bit search followed by a variable shift.
    function automatic logic [5:0] leading(input logic [63:0] bits);
        logic [7:0] present, first_byte;
        logic [2:0] within_byte, byte_index;
        logic [7:0] part, first_bit;
        for (int i=0; i<8; i++) present[i] = |bits[63-8*i -: 8];
        first_byte = present & -present;
        byte_index = 0;
        within_byte = 0;
        for (int i=0; i<8; i++) begin
            for (int j=0; j<8; j++) part[j] = bits[63-8*i-j];
            first_bit = part & -part;
            if (first_byte[i]) begin
                byte_index |= i[2:0];
                within_byte |= {|(first_bit & 8'hf0), |(first_bit & 8'hcc), |(first_bit & 8'haa)};
            end
        end
        return {byte_index,within_byte};
    endfunction

    function automatic logic [79:0] extend(input logic [63:0] x,
                                          input width_t size, input logic integral);
        logic sign;
        logic [14:0] exponent;
        logic [63:0] fraction;
        logic [5:0] shift;
        logic [31:0] n;
        n = size == WORD ? sign_word(x[15:0]) : x[31:0];
        if (integral) begin
            sign = n[31];
            fraction = {sign ? -n : n,32'd0};
            exponent = 15'd16414;
        end else if (size == QWORD) begin
            sign = x[63];
            fraction = {|x[62:52],x[51:0],11'd0};
            exponent = &x[62:52] ? 15'h7fff :
                       15'd15360 + (|x[62:52] ? {4'd0,x[62:52]} : 15'd1);
        end else begin
            sign = x[31];
            fraction = {|x[30:23],x[22:0],40'd0};
            exponent = &x[30:23] ? 15'h7fff :
                       15'd16256 + (|x[30:23] ? {7'd0,x[30:23]} : 15'd1);
        end
        shift = leading(fraction);
        return {sign,|fraction ? exponent - {9'd0,shift} : 15'd0,fraction << shift};
    endfunction

    // Real stores narrow at the destination precision, independent of PC.
    logic [79:0] store_value;
    logic store_double, store_word;
    logic [15:0] store_control;
    logic [63:0] fraction;
    logic [10:0] exponent;
    logic [52:0] rounded;
    logic guard_bit, tail_bit, retained, increment, single_carry;
    logic signed [16:0] biased_exp;
    logic [66:0] denormal;
    // A single can carry into its exponent only with all 23 retained
    // fraction bits set. At a tie this odd mantissa rounds up. Below
    // the normal range only a one-place shift can leave all ones.
    wire round_away = store_control[11:10] == (store_value[79] ? 2'd1 : 2'd2);
    wire nearest = store_control[11:10] == 0;
    wire normal_carry = &store_value[62:40] &&
        ((nearest && store_value[39]) || (round_away && |store_value[39:0]));
    wire subnormal_carry = &store_value[63:41] &&
        ((nearest && store_value[40]) || (round_away && |store_value[40:0]));
    always_comb begin
        biased_exp = $signed({2'd0,store_value[78:64]}) - (store_double ? 17'sd15360 : 17'sd16256);
        denormal = shr_sticky({store_value[63:0],3'b0},18'd1-{biased_exp[16],biased_exp});
        exponent = biased_exp <= 0 ? 11'd0 : biased_exp[10:0];
        fraction = biased_exp <= 0 ? {denormal[66:4],|denormal[3:0]} : store_value[63:0];
        guard_bit = store_double ? fraction[10] : fraction[39];
        tail_bit = store_double ? |fraction[9:0] : |fraction[38:0];
        retained = store_double ? fraction[11] : fraction[40];
        case (store_control[11:10])
            0: increment = guard_bit && (tail_bit || retained);
            1: increment = store_value[79] && (guard_bit || tail_bit);
            2: increment = !store_value[79] && (guard_bit || tail_bit);
            3: increment = 0;
        endcase
        rounded = {1'b0,store_double ? fraction[62:11] : {29'b0,fraction[62:40]}} + {52'b0,increment};
        single_carry = biased_exp == 0 ? subnormal_carry : biased_exp > 0 && normal_carry;
        if (store_word) stored = {48'b0,store_control};
        else if (biased_exp >= (store_double ? 17'sd2047 : 17'sd255)) begin
            if (store_double) stored = {store_value[79],11'h7ff,is_nan(store_value),51'd0};
            else stored = {32'd0,store_value[79],8'hff,is_nan(store_value),22'd0};
        end else if (store_double)
            stored = {store_value[79],exponent + {10'd0,rounded[52]},rounded[51:0]};
        else stored = {32'd0,store_value[79],single_carry ? exponent[7:0] + 8'd1 : exponent[7:0],rounded[22:0]};
    end

    // FRNDINT in the truncating control-word mode.
    function automatic logic [79:0] trunc_int(input logic [79:0] x);
        if (x[78:64] < 15'd16383) return {x[79],79'd0};
        if (x[78:64] >= 15'd16446) return x;
        return {x[79:64],x[63:0] & (64'hffffffffffffffff << (6'd62-x[69:64]))};
    endfunction

    logic req_valid, req_ready, raw_valid;
    logic [2:0] tag;
    logic [2:0] operation;
    logic [79:0] left, right;
    logic [1:0] precision_mode, round_mode;
    raw_t raw;
    wire short_ready, common_ready;
    assign req_ready = use_short ? short_ready : common_ready;
    fes_ia32_real53 normal (
        .clk,.reset,.valid(req_valid && req_ready),.a(left),.b(right),
        .op(operation),.precision_mode,.round_mode,.tag,.eligible(use_short),.ready(short_ready),
        .returned(short_return),.slot(short_slot),.value(short_value),.inexact(short_pe)
    );
    fes_x87_core #(.SHORT_NORMALIZE(1),.NORMAL_BYPASS(1)) arithmetic (
        .clk,.reset,.flush(1'b0),.req_valid(req_valid && !use_short),.ext_ready(1'b1),.req_ready(common_ready),
        .req_op(operation),.req_a(left),.req_b(right),.req_pc(precision_mode),
        .req_rc(round_mode),.req_slot({1'b0,tag}),.raw_valid,.raw
    );
    fes_x87_round rounding (
        .clk,.reset,.flush(1'b0),.in_valid(raw_valid),.raw,.out_valid(returned),.res(response)
    );

    // FCOM(P) only produces condition bits. Use the same registered
    // operands as the arithmetic port, including its forwarding and
    // scoreboard, but do not wait for a rounded arithmetic result.
    wire unordered = is_nan(left) || is_nan(right) ||
                     is_unsupported(left) || is_unsupported(right);
    wire equal = left == right || (is_zero(left) && is_zero(right));
    wire less = left[79] != right[79] ? left[79] : (left[78:0] < right[78:0]) ^ left[79];
    wire [5:0] compare_flags = {4'd0,!unordered && (is_denormal(left) || is_denormal(right)),
                                unordered};

    wire arithmetic_op = op.op == F_ADD || op.op == F_SUB || op.op == F_MUL ||
                         op.op == F_DIV || op.op == F_CMP;
    wire compare = op.op == F_CMP;
    wire push = op.op == F_LD || op.op == F_ILD || op.op == F_ONE || op.op == F_ZERO;
    wire exchange = op.op == F_EX;
    wire sign_op = op.op == F_CHS || op.op == F_ABS;
    wire need_first = arithmetic_op || exchange || op.op == F_ST || op.op == F_ROUND || sign_op;
    wire need_other = !from_mem && (arithmetic_op || exchange || op.op == F_LD);
    wire [2:0] dest = op.dest_i ? other : head;
    // Normal single: bias 127 -> 16383. The leading exponent bit
    // selects 0x7f or 0x80 above the seven unchanged low bits.
    wire [79:0] widened = {incoming[31:30],{7{!incoming[30]}},incoming[29:23],
                           1'b1,incoming[22:0],40'd0};
    wire [79:0] memory_value = direct ? widened : extend(operand,width,op.op == F_ILD);
    wire [79:0] source = from_mem ? memory_value : indexed;
    logic [79:0] load_data;
    always_comb begin
        case (op.op)
            F_ZERO: load_data = 0;
            F_ONE: load_data = {16'h3fff,64'h8000000000000000};
            default: load_data = source;
        endcase
        invalid = op.op == F_BAD || (need_first && !used[head]) ||
                  (need_other && !used[other]) || (push && used[next_slot]) ||
                  (op.op == F_CW && (operand[5:0] != 63 || operand[9:8] == 1)) ||
                  (op.op == F_ROUND && control[11:10] != 3);
        ready = 1;
        if (need_first && !exchange && pending[head] && !forward_head) ready = 0;
        if (need_other && !exchange && pending[other] && !forward_other) ready = 0;
        if (push && pending[next_slot]) ready = 0;
        if (op.op == F_ST && !to_mem && pending[other]) ready = 0;
        if (arithmetic_op && req_valid && !req_ready) ready = 0;
        if ((compare || op.op == F_SSW || op.op == F_WAIT) && comparing) ready = 0;
        if (op.op == F_WAIT && |pending) ready = 0;
    end
    wire execute = valid && ready && !invalid;
    wire issue = execute && arithmetic_op;
    always_ff @(posedge clk) begin
        if (reset || init) begin
            used <= 0;
            pending <= 0;
            comparing <= 0;
            req_valid <= 0;
            top <= initial_status[13:11];
            flags <= {initial_status[14],initial_status[10],initial_status[8]};
            exceptions <= initial_status[5:0];
            control <= initial_control;
            for (int i=0; i<8; i++) names[i] <= i[2:0];
        end else begin
            if (returned || comparing || short_return)
                exceptions <= exceptions | (returned ? response.flags : 6'd0) |
                              (comparing ? compare_flags : 6'd0) | {short_return && short_pe,5'd0};
            comparing <= issue && compare;
            if (comparing) flags <= unordered ? 3'b111 : equal ? 3'b100 : {2'b0,less};
            if (returned) begin
                registers[response.slot[2:0]] <= response.value;
                pending[response.slot[2:0]] <= 0;
            end
            if (short_return) begin
                registers[short_slot] <= short_value;
                pending[short_slot] <= 0;
            end
            if (req_ready) req_valid <= 0;
            if (issue) begin
                req_valid <= !compare;
                case (op.op)
                    F_ADD: operation <= OP_ADD;
                    F_SUB: operation <= OP_SUB;
                    F_MUL: operation <= OP_MUL;
                    default: operation <= OP_DIV;
                endcase
                tag <= dest;
                if (!compare) pending[dest] <= 1;
                left <= op.reverse && !compare ? source : first;
                right <= op.reverse && !compare ? first : source;
                precision_mode <= control[9:8];
                round_mode <= control[11:10];
            end
            if (execute) begin
                if (push) begin
                    registers[next_slot] <= load_data;
                    used[next_slot] <= 1;
                    top <= top - 1'b1;
                end
                if (exchange) begin
                    names[top] <= other;
                    names[top+op.st] <= head;
                end
                if (op.op == F_CW) control <= operand[15:0];
                if (op.op == F_ROUND) registers[head] <= trunc_int(first);
                // The returning product may be writing this slot now.
                // Override just its sign, preserving even signed zero.
                if (sign_op) registers[head][79] <= op.op == F_CHS && !first[79];
                if (to_mem) begin
                    store_word <= op.op == F_SCW;
                    store_double <= width == QWORD;
                    store_control <= control;
                    store_value <= first;
                end else if (op.op == F_ST) begin
                    registers[other] <= first;
                    used[other] <= 1;
                end
                if (op.pop != 0) begin
                    used[head] <= 0;
                    if (op.pop[1]) used[names[top+3'd1]] <= 0;
                    top <= top + {1'b0,op.pop};
                end
            end
        end
    end
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset && !init && valid && from_mem && direct) begin
        assert (width == DWORD && op.op != F_ILD && |incoming[30:23] && !(&incoming[30:23]));
        assert (widened == extend({32'd0,incoming},DWORD,1'b0));
    end
    always_ff @(posedge clk) if (!reset && !init && returned) begin
        assert (!response.slot[3] && pending[response.slot[2:0]]);
    end
    always_ff @(posedge clk) if (!reset && !init && short_return) begin
        assert (pending[short_slot]);
        assert (!returned || short_slot != response.slot[2:0]);
    end
    // synthesis translate_on
endmodule
