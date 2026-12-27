// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC020: shared types.
package m68020_pkg;
    typedef enum logic [1:0] {SZ_B, SZ_W, SZ_L} size_t;

    // What an instruction does once its operand is there. m68020.sv runs them.
    typedef enum logic [5:0] {
        C_ALU, C_MOVE, C_TWOMEM, C_MUL, C_DIV, C_MOVEM, C_MOVEP, C_LEA, C_PEA, C_JMP, C_JSR, C_BCC, C_BSR,
        C_DBCC, C_RTS, C_RTD, C_RTR, C_RTE, C_LINK, C_UNLK, C_EXG, C_TRAP, C_TRAPCC, C_CHK, C_CHK2, C_CAS,
        C_CAS2, C_TAS, C_BF, C_MOVEC, C_MOVES, C_TOSR, C_FROMSR, C_USP, C_STOP, C_RESET, C_NOP, C_BKPT, C_EXC, C_MMU, C_CP
    } class_t;

    typedef enum logic [5:0] {
        A_MOVE, A_ADD, A_SUB, A_CMP, A_ADDX, A_SUBX, A_NEG, A_NEGX, A_AND, A_OR, A_EOR, A_NOT, A_CLR,
        A_ABCD, A_SBCD, A_NBCD, A_EXTW, A_EXTL, A_EXTB, A_SWAP, A_BTST, A_BCHG, A_BCLR, A_BSET, A_SCC, A_TAS,
        A_ADDNF, A_SUBNF, A_PACK, A_UNPK,
        A_ASL, A_LSL, A_ROXL, A_ROL, A_ASR, A_LSR, A_ROXR, A_ROR
    } aluop_t;

    typedef enum logic [1:0] {
        E_NONE,         // no effective address
        E_READ,         // operand is read
        E_ADDR,         // address only
        E_RMW           // operand is read, and written back by the instruction
    } eause_t;
    typedef enum logic [1:0] {P_NONE, P_WORD, P_LONG} pre_t;     // words between opcode and address
    typedef enum logic [2:0] {O_E, O_X, O_EXT, O_Q, O_ONE, O_COUNT} asel_t;
    typedef enum logic [1:0] {D_NONE, D_X, D_XA, D_E} dsel_t;

    typedef struct packed {
        class_t     cls;
        aluop_t     op;
        size_t      size;
        eause_t     eam;
        pre_t       pre;
        asel_t      asel;           // operand A: address operand, Dx, extension, quick, one, shift count
        logic       bx;             // operand B is Dx or Ax, otherwise the address operand
        logic       bxa;            // and it is Ax
        dsel_t      dst;
        logic       asext;          // operand A is a word, sign extended
        logic       priv;
        logic [7:0] vec;            // C_EXC, C_TRAP
        logic [6:0] t;              // clocks in the cache case, without the address
        logic [1:0] early;          // a write at the end starts this many clocks before the end of t
        logic       cea;            // the address costs "calculate", not "fetch"
        logic       head;           // 68030: can start in the last clock of a write before it
    } dec_t;

    typedef enum logic [1:0] {FC_DATA, FC_PROG, FC_CPU, FC_ALT} space_t;

    typedef enum logic [1:0] {MMU_TEST, MMU_LOAD, MMU_FLUSH} mmuop_t;

    // An access control register of the 68030. Bits that are set in the masks are not compared.
    typedef struct packed {
        logic [7:0] base, mask;     // A31 to A24
        logic       on;
        logic [3:0] unused_a;
        logic       ci;             // the block is not for the caches
        logic       rd, rdm;        // reads or writes; both
        logic       unused_b;
        logic [2:0] fc;
        logic       unused_c;
        logic [2:0] fcm;
    } ac_t;
    // A locked cycle only belongs to a block for reads and writes.
    function automatic logic ac_match(input ac_t ac, input logic [7:0] top, input logic [2:0] fc, input logic rd, input logic lock);
        return ac.on && ((top ^ ac.base) & ~ac.mask) == 0 && ((fc ^ ac.fc) & ~ac.fcm) == 0 && (ac.rdm || (ac.rd == rd && !lock));
    endfunction
endpackage
