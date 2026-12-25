// SPDX-License-Identifier: GPL-3.0-or-later
// The 68000 instruction set as the tests see it, written from the instruction
// formats in the M68000 Family Programmer's Reference Manual (MC68000 only).
// Deliberately independent of the decoder it checks.
#pragma once
#include <cstdint>
#include <cstring>

struct Form {
    const char* name;
    const char* bits;   // 0 1 fixed, . any, ss size (00 01 10), eeeeee effective address
    const char* ea;     // allowed modes, see ea_mode()
    char imm;           // immediate words before the address: 0, 1, or s: 1 or 2 by size
    bool priv;
};

// D Dn  A An  I (An)  + (An)+  - -(An)  d d16(An)  x d8(An,Xn)
// W abs.W  L abs.L  P d16(PC)  X d8(PC,Xn)  # immediate
#define EA_ALL     "DAI+-dxWLPX#"
#define EA_DATA    "DI+-dxWLPX#"
#define EA_DATALT  "DI+-dxWL"
#define EA_MEMALT  "I+-dxWL"
#define EA_CONTROL "IdxWLPX"

static const Form forms[] = {
    {"ORI to CCR",   "0000000000111100", "", '1', false},
    {"ORI to SR",    "0000000001111100", "", '1', true},
    {"ANDI to CCR",  "0000001000111100", "", '1', false},
    {"ANDI to SR",   "0000001001111100", "", '1', true},
    {"EORI to CCR",  "0000101000111100", "", '1', false},
    {"EORI to SR",   "0000101001111100", "", '1', true},
    {"ORI",          "00000000sseeeeee", EA_DATALT, 's', false},
    {"ANDI",         "00000010sseeeeee", EA_DATALT, 's', false},
    {"SUBI",         "00000100sseeeeee", EA_DATALT, 's', false},
    {"ADDI",         "00000110sseeeeee", EA_DATALT, 's', false},
    {"EORI",         "00001010sseeeeee", EA_DATALT, 's', false},
    {"CMPI",         "00001100sseeeeee", EA_DATALT, 's', false},
    {"BTST #",       "0000100000eeeeee", "DI+-dxWLPX", '1', false},
    {"BCHG #",       "0000100001eeeeee", EA_DATALT, '1', false},
    {"BCLR #",       "0000100010eeeeee", EA_DATALT, '1', false},
    {"BSET #",       "0000100011eeeeee", EA_DATALT, '1', false},
    {"BTST Dn",      "0000...100eeeeee", EA_DATA, '0', false},
    {"BCHG Dn",      "0000...101eeeeee", EA_DATALT, '0', false},
    {"BCLR Dn",      "0000...110eeeeee", EA_DATALT, '0', false},
    {"BSET Dn",      "0000...111eeeeee", EA_DATALT, '0', false},
    {"MOVEP",        "0000...1..001...", "", '1', false},
    {"MOVE.B",       "0001......eeeeee", EA_DATA, 'm', false},
    {"MOVE.L",       "0010......eeeeee", EA_ALL, 'm', false},
    {"MOVE.W",       "0011......eeeeee", EA_ALL, 'm', false},
    {"NEGX",         "01000000sseeeeee", EA_DATALT, '0', false},
    {"MOVE from SR", "0100000011eeeeee", EA_DATALT, '0', false},
    {"CLR",          "01000010sseeeeee", EA_DATALT, '0', false},
    {"NEG",          "01000100sseeeeee", EA_DATALT, '0', false},
    {"MOVE to CCR",  "0100010011eeeeee", EA_DATA, '0', false},
    {"NOT",          "01000110sseeeeee", EA_DATALT, '0', false},
    {"MOVE to SR",   "0100011011eeeeee", EA_DATA, '0', true},
    {"NBCD",         "0100100000eeeeee", EA_DATALT, '0', false},
    {"SWAP",         "0100100001000...", "", '0', false},
    {"PEA",          "0100100001eeeeee", EA_CONTROL, '0', false},
    {"EXT",          "010010001.000...", "", '0', false},
    {"MOVEM store",  "010010001.eeeeee", "I-dxWL", '1', false},
    {"TST",          "01001010sseeeeee", EA_DATALT, '0', false},
    {"TAS",          "0100101011eeeeee", EA_DATALT, '0', false},
    {"MOVEM load",   "010011001.eeeeee", "I+dxWLPX", '1', false},
    {"TRAP",         "010011100100....", "", '0', false},
    {"LINK",         "0100111001010...", "", '1', false},
    {"UNLK",         "0100111001011...", "", '0', false},
    {"MOVE USP",     "010011100110....", "", '0', true},
    {"RESET",        "0100111001110000", "", '0', true},
    {"NOP",          "0100111001110001", "", '0', false},
    {"STOP",         "0100111001110010", "", '1', true},
    {"RTE",          "0100111001110011", "", '0', true},
    {"RTS",          "0100111001110101", "", '0', false},
    {"TRAPV",        "0100111001110110", "", '0', false},
    {"RTR",          "0100111001110111", "", '0', false},
    {"JSR",          "0100111010eeeeee", EA_CONTROL, '0', false},
    {"JMP",          "0100111011eeeeee", EA_CONTROL, '0', false},
    {"CHK",          "0100...110eeeeee", EA_DATA, '0', false},
    {"LEA",          "0100...111eeeeee", EA_CONTROL, '0', false},
    {"ADDQ/SUBQ",    "0101....sseeeeee", "DAI+-dxWL", '0', false},
    {"Scc",          "0101....11eeeeee", EA_DATALT, '0', false},
    {"DBcc",         "0101....11001...", "", '1', false},
    {"Bcc/BRA/BSR",  "0110............", "", 'b', false},
    {"MOVEQ",        "0111...0........", "", '0', false},
    {"OR to Dn",     "1000...0sseeeeee", EA_DATA, '0', false},
    {"OR to memory", "1000...1sseeeeee", EA_MEMALT, '0', false},
    {"DIVU",         "1000...011eeeeee", EA_DATA, '0', false},
    {"DIVS",         "1000...111eeeeee", EA_DATA, '0', false},
    {"SBCD",         "1000...10000....", "", '0', false},
    {"SUB to Dn",    "1001...0sseeeeee", EA_ALL, '0', false},
    {"SUB to memory","1001...1sseeeeee", EA_MEMALT, '0', false},
    {"SUBA",         "1001....11eeeeee", EA_ALL, '0', false},
    {"SUBX",         "1001...1ss00....", "", '0', false},
    {"CMP",          "1011...0sseeeeee", EA_ALL, '0', false},
    {"CMPA",         "1011....11eeeeee", EA_ALL, '0', false},
    {"EOR",          "1011...1sseeeeee", EA_DATALT, '0', false},
    {"CMPM",         "1011...1ss001...", "", '0', false},
    {"AND to Dn",    "1100...0sseeeeee", EA_DATA, '0', false},
    {"AND to memory","1100...1sseeeeee", EA_MEMALT, '0', false},
    {"MULU",         "1100...011eeeeee", EA_DATA, '0', false},
    {"MULS",         "1100...111eeeeee", EA_DATA, '0', false},
    {"ABCD",         "1100...10000....", "", '0', false},
    {"EXG Dx,Dy",    "1100...101000...", "", '0', false},
    {"EXG Ax,Ay",    "1100...101001...", "", '0', false},
    {"EXG Dx,Ay",    "1100...110001...", "", '0', false},
    {"ADD to Dn",    "1101...0sseeeeee", EA_ALL, '0', false},
    {"ADD to memory","1101...1sseeeeee", EA_MEMALT, '0', false},
    {"ADDA",         "1101....11eeeeee", EA_ALL, '0', false},
    {"ADDX",         "1101...1ss00....", "", '0', false},
    {"shift memory", "11100...11eeeeee", EA_MEMALT, '0', false},
    {"shift reg",    "1110....ss......", "", '0', false},
};

static char ea_mode(int mode, int reg) {
    return mode < 7 ? "DAI+-dx"[mode] : reg < 5 ? "WLPX#"[reg] : '?';
}

// operand size: 0 byte, 1 word, 2 long
static int op_size(const Form& f, uint16_t op) {
    if (const char* s = std::strstr(f.bits, "ss")) return op >> (14 - (s - f.bits)) & 3;
    if (!std::strncmp(f.name, "MOVE.", 5)) return f.name[5] == 'B' ? 0 : f.name[5] == 'W' ? 1 : 2;
    if (!std::strcmp(f.name, "SUBA") || !std::strcmp(f.name, "ADDA") || !std::strcmp(f.name, "CMPA")) return op & 0x100 ? 2 : 1;
    if (!std::strncmp(f.name, "MOVEM", 5)) return op & 0x40 ? 2 : 1;
    if (!std::strncmp(f.name, "MOVEP", 5)) return op & 0x40 ? 2 : 1;
    if (!std::strncmp(f.name, "BTST", 4)) return 0;
    return 1;
}

static bool matches(const Form& f, uint16_t op) {
    for (int i = 0; i < 16; i++) {
        char c = f.bits[i]; int b = op >> (15 - i) & 1;
        if ((c == '0' && b) || (c == '1' && !b)) return false;
    }
    int size = op_size(f, op);
    if (size == 3) return false;
    if (*f.ea) {
        char m = ea_mode(op >> 3 & 7, op & 7);
        if (!std::strchr(f.ea, m)) return false;
        if (m == 'A' && size == 0) return false;            // no byte access to An
    }
    if (f.imm == 'm') {                                     // MOVE and its destination
        char m = ea_mode(op >> 6 & 7, op >> 9 & 7);
        if (m == 'A' ? size == 0 : !std::strchr(EA_DATALT, m)) return false;
    }
    return true;
}

// The form of an opcode, or nullptr if the 68000 has no such instruction.
static const Form* find_form(uint16_t op) {
    for (auto& f : forms) if (matches(f, op)) return &f;
    return nullptr;
}

static int ea_words(char m, int size) {
    switch (m) {
    case 'd': case 'x': case 'W': case 'P': case 'X': return 1;
    case 'L': return 2;
    case '#': return size == 2 ? 2 : 1;
    default: return 0;
    }
}

// length in words
static int op_words(const Form& f, uint16_t op) {
    int n = 1, size = op_size(f, op);
    if (f.imm == '1') n += 1;
    if (f.imm == 's') n += size == 2 ? 2 : 1;
    if (f.imm == 'm') n += ea_words(ea_mode(op >> 6 & 7, op >> 9 & 7), size);
    if (f.imm == 'b') n += (op & 0xFF) == 0;
    if (*f.ea) n += ea_words(ea_mode(op >> 3 & 7, op & 7), size);
    return n;
}
