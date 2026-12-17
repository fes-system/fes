// SPDX-License-Identifier: MIT
#pragma once
#include <algorithm>
#include <cstdint>
#include <fstream>
#include <iostream>
#include <iterator>
#include <stdexcept>
#include <vector>

static void check(bool ok, const char* message) {
    if (!ok) throw std::runtime_error(message);
}

struct GuestMemory {
    std::vector<uint8_t> mem = std::vector<uint8_t>(1 << 20);
    uint32_t cursor = 0;
    void bytes(std::initializer_list<uint8_t> code) {
        for (auto byte : code) mem.at(cursor++) = byte;
    }
    void word(uint32_t addr, uint32_t value) {
        for (int i = 0; i < 4; i++) mem.at(addr+i) = value >> (8*i);
    }
    uint32_t word(uint32_t addr) const {
        uint32_t v = 0;
        for (unsigned i = 0; i < 4; i++) v |= uint32_t(mem.at(addr+i)) << (8*i);
        return v;
    }
    void imm(uint32_t value) { word(cursor,value); cursor += 4; }
    void mov(unsigned reg, uint32_t value) { bytes({uint8_t(0xb8+reg)}); imm(value); }
    void fld(uint32_t address) { bytes({0xd9,0x05}); imm(address); }
    void fistp(uint32_t address) { bytes({0xdb,0x1d}); imm(address); }
};

struct SpanResult {
    unsigned clocks, issued, pairs, overlap;
};

// Original, unmodified instructions from the pinned DOS executable. Enter
// D_DrawSpans8 with 17 pixels left and validate its two eight-pixel segments.
template<class Machine>
static SpanResult quake_span(const std::vector<uint8_t>& exe, bool paired) {
    Machine m(paired);
    constexpr uint32_t begin=0xfffb, end=0x10215, texture=0x40000, pixels=0x50000;
    check(exe.size()>end,"truncated executable");
    std::copy(exe.begin()+begin,exe.begin()+end,m.mem.begin()+begin);
    m.mem[end]=0x0f; m.mem[end+1]=0x0b;
    for (unsigned i=0;i<32;i++) m.mem[texture+i]=i+1;
    m.word(0x700,0x41000000);    // s/z = 8 at the end of first segment
    m.word(0x704,0x3f800000);    // t/z = 1, 1/z = 1
    m.word(0x606c8,0x47800000);  // 65536
    m.word(0x60578,0x41000000);  // d_sdivzstepu * 8
    m.word(0x60534,0x7fffff); m.word(0x60538,0x1ffff);
    m.word(0x60540,128); m.word(0x6055c,65536);
    m.fld(0x700); m.fld(0x704); m.fld(0x704); m.fld(0x606c8);
    m.mov(1,17); m.mov(6,texture); m.mov(7,pixels);
    m.bytes({0xe9}); m.imm(begin-(m.cursor+4));
    for (unsigned i=0; i<500 && m.rtl.pc!=begin; i++) m.step();
    check(m.rtl.pc==begin,"failed to enter DOS kernel");
    m.cycles=m.issued=m.pairs=m.integer_during_fp=0;
    // Fetch reaches the span before the setup code has all retired, and how
    // much of it is still in flight depends on pairing. Its retirements are
    // not the span's.
    for (unsigned i=0; i<100; i++) {
        m.step();
        if (!m.rtl.retire_count) continue;
        if (m.rtl.retire_pc0>=begin && m.rtl.retire_pc0<end) break;
        m.issued-=m.rtl.retire_count;
        m.pairs-=m.rtl.retire_count==2;
    }
    m.run();
    check(m.rtl.pc==end,"unexpected side exit in DOS span");
    for (unsigned i=0; i<16; i++) check(m.mem[pixels+i]==i+1,"incorrect DOS span pixel");
    check(m.mem[pixels-1]==0 && m.mem[pixels+16]==0,"span overwrote guard");
    check(m.integer_during_fp!=0,"DOS span failed to overlap FDIV and pixel work");
    return {m.cycles,m.issued,m.pairs,m.integer_during_fp};
}

template<class Machine>
static void quake_float_branch(const std::vector<uint8_t>& exe, bool paired) {
    // Original TEST/JNE, FLD/FLDZ, FUCOMPP/FNSTSW AX, AH mask, CMP/JE,
    // CALL and RET. Each exit saves EAX in the fixture for inspection.
    constexpr uint32_t entry=0xd4b, after_ret=0xd6e, callee=0x48bfc, caller=0x80000;
    constexpr uint32_t stack=0x81000, saved_eax=0x82000, initial_eax=0xacdf8765;
    struct Case { uint32_t number, status_bits; bool skip, takes_call; };
    for (auto c : {Case{0u,0x40,false,false}, Case{0x80000000,0x40,false,false},
                   Case{0x3f800000,1,false,true}, Case{0xbf800000,0,false,true},
                   Case{0x7fc12345,0x45,false,true}, Case{0x3f800000,0,true,false}}) {
        Machine m(paired);
        check(exe.size()>=after_ret,"DOS executable missing float branch");
        std::copy(exe.begin()+entry,exe.begin()+after_ret,m.mem.begin()+entry);
        m.mov(0,initial_eax); m.mov(4,stack);
        m.bytes({0xe9}); m.imm(entry-(m.cursor+4));
        m.word(stack,caller); m.word(0x5c1bc,c.number); m.word(0x6c068,c.skip);
        for (auto exit : {caller,callee}) {
            m.cursor=exit; m.bytes({0xa3}); m.imm(saved_eax); m.bytes({0x0f,0x0b});
        }
        m.run();
        check(m.rtl.pc==(c.takes_call ? callee : caller)+5,"wrong DOS floating branch");
        check(m.word(stack-4)==(c.takes_call ? after_ret-1 : 0), "wrong saved return address");
        uint32_t expected=c.skip ? initial_eax : (initial_eax & 0xffff0000u) | (c.status_bits<<8);
        check(m.word(saved_eax)==expected,"DOS FNSTSW AX or high-byte comparison result");
    }
}

template<class Machine>
static void benchmark(const char* path) {
    std::ifstream f(path,std::ios::binary);
    check(f.is_open(),"cannot open verified DOS executable");
    const std::vector<uint8_t> exe{std::istreambuf_iterator<char>(f),{}};
    quake_float_branch<Machine>(exe,false);
    quake_float_branch<Machine>(exe,true);
    std::cout << "PASS original DOS Quake floating branch, 6 inputs in scalar and paired modes\n";
    auto u=quake_span<Machine>(exe,false), uv=quake_span<Machine>(exe,true);
    check(u.issued==uv.issued && uv.pairs>0 && uv.clocks<u.clocks,"DOS kernel pairing regression");
    for (auto a : {u,uv}) std::cout << "Quake DOS span, 16 pixels: " << a.clocks
        << " clocks, " << a.issued << " instructions, " << a.pairs << " pairs, "
        << a.overlap << " integer instructions during pending x87 work\n";
}
