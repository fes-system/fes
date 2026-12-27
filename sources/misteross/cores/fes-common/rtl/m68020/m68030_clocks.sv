// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC030: the clocks of each instruction, in place of those in m68020_decode.sv.
//
// From the timing tables in section 11.6 of the MC68030 User's Manual, "instruction-cache case":
// the words come from the cache, and a read or a write takes two clocks.
//
// The manual gives each instruction a tail, the clocks in which the next one can already run. Only
// a write has one. So t is the manual's number less the tail, and early says that the write starts
// two clocks before the instruction ends, or one if it has a tail. The manual lets two
// instructions have a tail of two clocks (PEA, and MOVE of a register to -(An)); here it is one.
// The next one can only use it if it has a head. All have, but for the few that need the bus or
// the registers at once.
//
// The address and the operation of one instruction overlap too, if the operation has a head. Only
// MOVE to memory and multiplications do. "Fetch" less its tail is the same as "calculate" for every
// address, so these two simply use that table.
module m68030_clocks
    import m68020_pkg::*;
(
    input  logic [15:0] ir,
    input  dec_t        d,
    output logic [6:0]  t,
    output logic [1:0]  early,
    output logic        cea,
    output logic        head        // the instruction can start in the tail of the one before
);
    wire       rn = ir[5:4] == 2'b00;               // the operand is Dn or An
    wire [2:0] to = ir[8:6];                        // MOVE's destination
    wire       to_mem = to > 3'd1;
    wire       to_absl = to == 3'd7 && ir[9];

    function automatic void clocks(input logic [6:0] cc, input logic tail);
        t = cc - {6'd0, tail}; early = tail ? 2'd1 : 2'd2;
    endfunction

    always_comb begin
        clocks(d.t, 1'b0);
        cea = d.cea;
        head = d.pre != P_NONE || !(d.eam != E_NONE && d.asel != O_COUNT && ir[5:3] == 3'd3);    // (An)+
        case (d.cls)
            C_ALU:
                if (d.asel == O_COUNT)                                  // shifts of Dn; m680x0.sv adds to some
                    case (ir[4:3])
                        2'd0:    clocks((ir[8] ? 7'd6 : 7'd4) + (ir[5] ? 7'd2 : 7'd0), 1'b0);
                        2'd1:    clocks(ir[5] ? 7'd6 : 7'd4, 1'b0);
                        2'd2:    clocks(7'd12, 1'b0);
                        default: clocks(ir[5] ? 7'd8 : 7'd6, 1'b0);
                    endcase
                else if (d.dst == D_E && !rn)                           // to memory
                    case (d.op)
                        A_BCHG, A_BCLR, A_BSET, A_ASL, A_ROL, A_ROR, A_NBCD: clocks(7'd6, 1'b0);
                        A_ASR, A_LSL, A_LSR, A_ROXL, A_ROXR:                 clocks(7'd4, 1'b0);
                        A_SCC:                                               clocks(7'd5, 1'b1);
                        default:                                             clocks(7'd3, 1'b1);
                    endcase
                else
                begin
                    if (d.op inside {A_ABCD, A_SBCD, A_NBCD} && rn || d.op == A_MOVE && d.dst == D_NONE && rn) head = 1'b0;     // TST
                    case (d.op)
                        A_BCHG, A_BCLR, A_BSET, A_NBCD, A_PACK:                                     clocks(7'd6, 1'b0);
                        A_BTST, A_ABCD, A_SBCD, A_EXTW, A_EXTL, A_EXTB, A_SWAP, A_SCC, A_TAS:       clocks(7'd4, 1'b0);
                        A_UNPK:                                                                     clocks(7'd8, 1'b0);
                        default: clocks(d.bxa && (d.asext || d.op == A_CMP) ? 7'd4 : 7'd2, 1'b0);   // ADDA.W, SUBA.W, CMPA
                    endcase
                end
            C_MOVE: begin
                cea = to_mem && !to_absl;
                if (rn && to inside {3'd2, 3'd3, 3'd4}) head = 1'b0;
                if (!to_mem)                  clocks(7'd2, 1'b0);
                else if (rn && to <= 3'd3)    clocks(7'd3, 1'b1);
                else if (rn && to == 3'd4)    clocks(7'd4, 1'b1);
                else                          clocks(to == 3'd6 || to_absl ? 7'd6 : 7'd4, 1'b0);
            end
            C_TWOMEM:
                case (d.op)
                    A_CMP:          begin clocks(7'd8, 1'b0); head = 1'b0; end
                    A_ADDX, A_SUBX: clocks(7'd9, 1'b1);
                    A_PACK, A_UNPK: clocks(7'd11, 1'b1);
                    default:        clocks(7'd13, 1'b1);
                endcase
            C_MUL:    begin cea = 1'b1; clocks(d.size == SZ_L ? 7'd44 : 7'd28, 1'b0); end
            C_MOVEM:  clocks(ir[10] ? 7'd8 : 7'd4, 1'b0);               // and more for each register
            C_MOVEP:  clocks(ir[6] ? 7'd14 : 7'd10, 1'b0);
            C_PEA:    clocks(7'd4, 1'b1);
            C_JSR:    clocks(7'd4, 1'b0);
            C_BSR:    clocks(7'd6, 1'b0);
            C_RTS:    clocks(7'd9, 1'b0);
            C_RTR:    clocks(7'd12, 1'b0);
            C_RTE:    clocks(7'd18, 1'b0);
            C_LINK:   begin clocks(d.pre == P_LONG ? 7'd6 : 7'd4, 1'b0); head = d.pre == P_LONG; end
            C_UNLK:   begin clocks(7'd5, 1'b0); head = 1'b0; end
            C_NOP:    head = 1'b0;
            C_EXG:    clocks(7'd4, 1'b0);
            C_USP:    clocks(7'd4, 1'b0);
            C_CHK2:   begin cea = 1'b0; clocks(7'd20, 1'b0); end        // CHK2 has two less
            C_CAS:    clocks(7'd13, 1'b0);                              // two less if it does not write
            C_CAS2:   clocks(7'd24, 1'b0);
            C_TAS:    clocks(7'd12, 1'b0);
            C_BF:
                case (ir[10:8])
                    3'd0:       clocks(rn ? 7'd8 : 7'd10, 1'b0);
                    3'd1, 3'd3: clocks(rn ? 7'd10 : 7'd12, 1'b0);
                    3'd5:       clocks(rn ? 7'd20 : 7'd22, 1'b0);
                    3'd7:       clocks(7'd12, 1'b0);
                    default:    clocks(7'd14, 1'b0);
                endcase
            C_MOVEC:  clocks(7'd6, 1'b0);                               // SFC, DFC and CACR take six more
            C_MOVES:  clocks(7'd7, 1'b0);                               // less for a write
            C_FROMSR: clocks(7'd4, 1'b0);
            C_BKPT:   clocks(7'd9, 1'b0);
            C_TRAP, C_EXC: begin clocks(7'd18, 1'b0); head = 1'b0; end
            default: ;                                                  // as the 68020
        endcase
    end
endmodule
