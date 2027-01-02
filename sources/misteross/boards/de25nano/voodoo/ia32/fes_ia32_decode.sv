// SPDX-License-Identifier: GPL-3.0-or-later
// Cold decoder. The cache holds the result, including both immediates
// (for example C7 with a SIB and a displacement). Default to #UD.
module fes_ia32_decode (
    input logic clk, reset, start,
    input logic [95:0] bytes,
    output logic done,
    output logic [31:0] following,
    output fes_ia32_pkg::decoded_t result
);
    import fes_ia32_pkg::*;
    logic [2:0] pipe;
    logic [7:0] op, mr, sib;
    logic two, word_op, rep, has_modrm;
    logic [3:0] first;
    logic [79:0] tail;
    wire prefix = bytes[7:0] == 8'h66 || bytes[7:0] == 8'h2e ||
                  bytes[7:0] == 8'hf2 || bytes[7:0] == 8'hf3;
    wire [87:0] body = prefix ? bytes[95:8] : bytes[87:0];
    wire escape = body[7:0] == 8'h0f;
    wire [7:0] opcode = escape ? body[15:8] : body[7:0];
    function automatic logic modrm(input logic ext, input logic [7:0] o);
        if (ext) return o[7:4] != 8;
        return (o < 64 && !o[2]) || o == 8'h69 || o == 8'h6b ||
               o[7:4] == 8 || o[7:1] == 7'h60 || o[7:1] == 7'h63 ||
               o[7:2] == 6'h34 || &o[7:6] && o[5:3] == 3 ||
               o[7:1] == 7'h7b || o[7:1] == 7'h7f;
    endfunction
    always_ff @(posedge clk) begin
        pipe <= reset ? 0 : {pipe[1:0],start};
        done <= pipe[2];
        if (start) begin
            op <= opcode;
            two <= escape;
            has_modrm <= modrm(escape,opcode);
            word_op <= bytes[7:0] == 8'h66;
            rep <= bytes[7:1] == 7'h79;
            first <= 4'd1 + {3'b0,prefix} + {3'b0,escape};
            tail <= escape ? {8'b0,body[87:16]} : body[87:8];
            mr <= escape ? body[23:16] : body[15:8];
            sib <= escape ? body[31:24] : body[23:16];
        end
    end

    wire [2:0] group = mr[5:3], rm = mr[2:0];
    wire m = has_modrm && mr[7:6] != 3;
    wire indexed = m && rm == 4;
    wire [2:0] base = indexed ? sib[2:0] : rm;
    wire absolute = mr[7:6] == 0 && base == 5;
    wire short_disp = m && mr[7:6] == 1;
    wire long_disp = m && (mr[7:6] == 2 || absolute);
    wire [3:0] skip = {3'b0,has_modrm} + {3'b0,indexed} +
                      (long_disp ? 4'd4 : {3'b0,short_disp});
    wire [31:0] off = indexed ? tail[47:16] : tail[39:8];
    wire [31:0] disp = long_disp ? off : short_disp ? sign_byte(off[7:0]) : 32'd0;
    wire [31:0] immediate = 32'(tail >> {skip,3'd0});

    function automatic operation_t alu(input logic [2:0] k);
        case (k)
            0: return ADD; 1: return ORR; 2: return ADC; 3: return SBB;
            4: return ANDD; 5: return SUB; 6: return XORR; 7: return CMP;
        endcase
    endfunction
    decoded_t d, decoded, packed_op;
    width_t normal;
    logic [2:0] count, operand_bytes, nbytes, literal_bytes;
    logic signed_byte, sx;
    logic [31:0] value;
    float_t f;
    always_comb begin
        normal = word_op ? WORD : DWORD;
        operand_bytes = word_op ? 3'd2 : 3'd4;
        count = op[0] ? operand_bytes : 3'd1;
        d = '0;
        d.len = first + skip;
        d.width = normal;
        d.word_dest = word_op;
        d.cc = op[3:0];
        d.base = base;
        d.use_base = m && !absolute;
        // Preserve the SIB no-index code even without an SIB byte.
        d.index = indexed ? sib[5:3] : 3'd4;
        d.use_index = indexed && sib[5:3] != 4;
        d.scale = sib[7:6];
        d.disp = disp;
        d.rd = rm;
        d.rs = group;
        nbytes = 0;
        signed_byte = 0;
        f = fp_decode(op[2:0],mr);
        if (two) begin
            d.rd = group;
            d.rs = rm;
            d.src_mem = m;
            if (op[7:4] == 8 && !word_op) begin
                d.op = JCC; d.immediate = 1; nbytes = 4;
            end else if (op[7:4] == 9) begin
                d.op = SETCC; d.width = BYTE; d.rd = rm;
                d.src_mem = 0; d.dst_mem = m;
            end else case (op)
                8'haf: if (!word_op) d.op = IMUL;
                8'hac: if (!m && !word_op) begin
                    d.op = SHRD; d.rd = rm; d.rs = group; nbytes = 1;
                end
                8'hb6,8'hb7,8'hbe,8'hbf: begin
                    d.op = op[3] ? MOVSX : MOVZX;
                    d.width = op[0] ? WORD : BYTE;
                end
                default: ;
            endcase
        end else if (op < 64 && op[2:0] <= 5) begin
            d.op = alu(op[5:3]);
            d.width = op[0] ? normal : BYTE;
            if (op[2]) begin
                d.rd = 0; d.immediate = 1; nbytes = count;
            end else if (op[1]) begin
                d.rd = group; d.rs = rm; d.src_mem = m;
            end else d.dst_mem = m;
        end else if (op[7:4] == 4) begin
            d.op = op[3] ? DEC : INC; d.rd = op[2:0];
        end else if (op[7:4] == 5 && !word_op) begin
            d.op = op[3] ? POP : PUSH; d.rd = op[2:0]; d.rs = op[2:0];
        end else if (op[7:4] == 7) begin
            d.op = JCC; d.immediate = 1; nbytes = 1; signed_byte = 1;
        end else if (op[7:4] == 11) begin
            d.op = MOV; d.rd = op[2:0]; d.immediate = 1;
            d.width = op[3] ? normal : BYTE;
            nbytes = op[3] ? operand_bytes : 3'd1;
        end else if (op[7:3] == 5'h1b) begin
            if (f.op != F_BAD) d.op = FLOAT;
            d.literal[$bits(float_t)-1:0] = f;
            d.dst_mem = m && (f.op == F_ST || f.op == F_SCW);
            d.src_mem = m && !d.dst_mem;
            if (f.op == F_CW || f.op == F_SCW || op == 8'hdf) d.width = WORD;
            else d.width = op[2] ? QWORD : DWORD;
        end else case (op)
            8'h06,8'h07,8'h1e,8'h1f: if (!word_op) begin
                d.op = op[0] ? POP_SEG : PUSH_SEG; d.rs = op[5:3];
            end
            8'h68,8'h6a: if (!word_op) begin
                d.op = PUSH; d.immediate = 1; signed_byte = op[1];
                nbytes = op[1] ? 1 : 4;
            end
            8'h69,8'h6b: if (!word_op) begin
                d.op = IMUL3; d.rd = group; d.rs = rm; d.src_mem = m;
                signed_byte = op[1]; nbytes = op[1] ? 1 : 4;
            end
            8'h80,8'h81,8'h83: begin
                d.op = alu(group); d.dst_mem = m; d.immediate = 1;
                d.width = op[0] ? normal : BYTE;
                nbytes = op[1] ? 3'd1 : count; signed_byte = op[1];
            end
            8'h84,8'h85: begin
                d.op = TEST; d.width = op[0] ? normal : BYTE; d.dst_mem = m;
            end
            8'h87: if (!m && !word_op) d.op = XCHG;
            8'h88,8'h89,8'h8a,8'h8b: begin
                d.op = MOV; d.width = op[0] ? normal : BYTE;
                if (op[1]) begin d.rd = group; d.rs = rm; d.src_mem = m; end
                else d.dst_mem = m;
            end
            8'h8c: if (group < 4 && group != 1) begin
                d.op = SREG; d.dst_mem = m; if (m) d.width = WORD;
            end
            8'h8d: if (m) begin d.op = LEA; d.rd = group; end
            8'h8e: if (group == 0 || group == 3) begin
                d.op = LSEG; d.rd = group; d.rs = rm; d.width = WORD; d.src_mem = m;
            end
            8'h8f: if (group == 0 && !word_op) begin d.op = POP; d.dst_mem = m; end
            8'h90: d.op = NOP;
            8'h98: d.op = CWDE;
            8'h99: d.op = CDQ;
            8'h9b: begin
                d.op = FLOAT; d.literal[$bits(float_t)-1:0] = {F_WAIT,7'b0};
            end
            8'h9e: d.op = SAHF;
            8'ha0,8'ha1,8'ha2,8'ha3: begin
                d.op = MOV; d.width = op[0] ? normal : BYTE;
                d.disp = tail[31:0]; d.src_mem = !op[1]; d.dst_mem = op[1];
                d.rd = 0; d.rs = 0; d.len = first + 4'd4;
            end
            8'ha4,8'ha5,8'haa,8'hab: begin
                d.op = op[3] ? STOS : MOVS;
                d.width = op[0] ? normal : BYTE; d.repeat_string = rep;
            end
            8'ha8,8'ha9: begin
                d.op = TEST; d.width = op[0] ? normal : BYTE;
                d.rd = 0; d.immediate = 1; nbytes = count;
            end
            8'hc1,8'hd1,8'hd3: if (!m) begin
                case (group)
                    4: d.op = SHL; 5: d.op = SHR; 7: d.op = SAR; default: ;
                endcase
                d.immediate = !op[1];
                d.rs = 1;
                if (op[4]) d.literal = 1;
                else nbytes = 1;
            end
            8'hc2,8'hc3: if (!word_op) begin d.op = RET; nbytes = op[0] ? 0 : 2; end
            8'hc6,8'hc7: if (group == 0) begin
                d.op = MOV; d.width = op[0] ? normal : BYTE;
                d.dst_mem = m; d.immediate = 1; nbytes = count;
            end
            8'hc9: if (!word_op) d.op = LEAVE;
            8'hcd: if (tail[7:0] == 8'h31) begin d.op = INT31; nbytes = 1; end
            8'he8,8'he9,8'heb: if (!word_op) begin
                d.op = op == 8'he8 ? CALL : JMP;
                d.immediate = 1; signed_byte = op[1]; nbytes = op[1] ? 1 : 4;
            end
            8'hf6,8'hf7: begin
                d.width = op[0] ? normal : BYTE; d.dst_mem = m;
                case (group)
                    0: begin d.op = TEST; d.immediate = 1; nbytes = count; end
                    2: d.op = INV;
                    3: d.op = NEG;
                    5: if (op[0] && !word_op) begin
                        d.op = IMUL_WIDE; d.rd = 0; d.rs = rm; d.src_mem = m; d.dst_mem = 0;
                    end
                    6,7: if (op[0] && !word_op) begin
                        d.op = group[0] ? IDIV : DIV; d.rs = rm; d.src_mem = m; d.dst_mem = 0;
                    end
                    default: ;
                endcase
            end
            8'hfa: d.op = CLI;
            8'hfb: d.op = STI;
            8'hfc: d.op = CLD;
            8'hfe: if (group < 2) begin
                d.op = group[0] ? DEC : INC; d.width = BYTE; d.dst_mem = m;
            end
            8'hff: case (group)
                0,1: begin d.op = group[0] ? DEC : INC; d.dst_mem = m; end
                2,4,6: if (!word_op) begin
                    d.op = group == 2 ? CALL : group == 4 ? JMP : PUSH;
                    d.rs = rm; d.src_mem = m;
                end
                default: ;
            endcase
            default: ;
        endcase
        if (rep && d.op != MOVS && d.op != STOS) d.op = ILLEGAL;
    end
    always_ff @(posedge clk) begin
        if (pipe[0]) begin
            decoded <= d;
            value <= immediate;
            literal_bytes <= nbytes;
            sx <= signed_byte;
        end
        if (pipe[1]) begin
            packed_op <= decoded;
            packed_op.len <= decoded.len + {1'b0,literal_bytes};
            // POP [esp+...] evaluates the address after incrementing ESP.
            // Fold that increment once, off the single-cycle address path.
            if (decoded.op == POP && decoded.dst_mem && decoded.use_base && decoded.base == 4)
                packed_op.disp <= decoded.disp + 32'd4;
            case (literal_bytes)
                1: packed_op.literal <= sx ? sign_byte(value[7:0]) : {24'd0,value[7:0]};
                2: packed_op.literal <= {16'd0,value[15:0]};
                4: packed_op.literal <= value;
                default: ;
            endcase
        end
        // Inspect up to four bytes immediately after this instruction.
        // Fill checks both the window length and the executable boundary.
        if (pipe[2]) begin
            result <= packed_op;
            following <= 32'(bytes >> {packed_op.len,3'b0});
        end
    end
endmodule
