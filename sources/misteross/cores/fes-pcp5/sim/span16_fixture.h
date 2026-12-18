// SPDX-License-Identifier: MIT
#pragma once
#include "span_fixture.h"
#include <algorithm>
#include <array>
#include <cstdint>
#include <initializer_list>
#include <vector>

// First 16-pixel iteration on the locked DOS demo1 reference, 00A4:110FB.
// DS and CS share base 10000000h. Both AT controls keep the original EIP and
// effective offsets; the paged arm also uses the original linear base.
namespace span16 {
constexpr uint32_t begin = 0x110fb, end = 0x113c5;
constexpr uint32_t pixels = 0xed87fc, environment = 0x1100, fp_image = 0x1140;
constexpr uint32_t result_environment = 0x1180, result_fp = 0x11c0;
using Gprs = std::array<uint32_t,8>;
constexpr Gprs entry_gpr{0x540,0x13,0x40,0xe3a4ec,0xe0800,0x6fffff,0xe3aa63,pixels};
constexpr Gprs final_gpr{0xbf,2,0x2a5cd7,0x190dd3,0xe0800,0x2f2c9000,0xe3ab56,pixels+16};
struct Extended { uint32_t low, high; uint16_t exponent; };
constexpr std::array<Extended,4> entry_fp{{{0,0x87bc0700,0x4016},{0,0xf1699800,0x3ff7},
                                            {0,0xb71b4f00,0x3ffe},{0,0x91897900,0x3fff}}};
constexpr std::array<Extended,4> final_fp{{entry_fp[0],entry_fp[1],
                                            {0,0xb7fc4500,0x3ffe},{0,0x8fff9e00,0x3fff}}};

inline void put(std::vector<uint8_t>& ram, uint32_t address, std::initializer_list<uint8_t> bytes) {
    std::copy(bytes.begin(),bytes.end(),ram.begin()+address);
}

inline void put_words(std::vector<uint8_t>& ram, uint32_t address,
                      std::initializer_list<uint32_t> words) {
    for (auto word : words) for (unsigned i=0; i<4; ++i) ram.at(address++) = word >> (8*i);
}

// warm: the stub runs the iteration once, restores the inputs it changed
// and enters it again, so the timed pass finds its code, data and
// translations cached.
inline void set_up(GuestMemory& m, const std::vector<uint8_t>& exe, bool warm=false) {
    constexpr uint32_t exe_bias=0x800;
    check(exe.size()>=end-exe_bias,"truncated Quake 16-pixel renderer");
    std::copy(exe.begin()+begin-exe_bias,exe.begin()+end-exe_bias,m.mem.begin()+begin);
    // Actual input bytes read before any guest write, including the texels.
    put_words(m.mem,0x60508,{0xbbc4ed28,0x3ae0f6ab,0});
    put_words(m.mem,0x6052c,{0xff900810,0xffb7f7f0,0x003fffff,0x006fffff});
    put_words(m.mem,0x60540,{0x40});
    put_words(m.mem,0x60558,{0x00376a0e,0x00155399});
    put_words(m.mem,0x60568,{0x6a0e0000,0x53990000});
    put_words(m.mem,0x606c8,{0x47800000});
    put(m.mem,0xe3aa61,{0xbf,0x31,0x31}); put(m.mem,0xe3aa9d,{0xbf,0x10,0x33,0x33});
    put(m.mem,0xe3aada,{0x31,0x31,0xbf}); put(m.mem,0xe3ab17,{0xbf,0xbf,0x20});
    put(m.mem,pixels-1,{0xae,0xae,0xae,0xae,0x11,0xae,0xae,0xae,0xae,
                        0x11,0x11,0xae,0x12,0x11,0xae,0x11,0xae,0xae});

    m.cursor=0;
    for (int i=3; i>=0; --i) {
        const auto v=entry_fp[i]; uint32_t address=fp_image+16*i;
        put_words(m.mem,address,{v.low,v.high,v.exponent});
        m.bytes({0xdb,0x2d}); m.imm(address); // FLD m80, in reverse stack order
    }
    put_words(m.mem,environment,{0x0c7f,0x6020,0x00ff}); // FCW, FSW, tag word
    m.bytes({0xd9,0x25}); m.imm(environment);            // FLDENV
    m.mov(4,0x9000); m.bytes({0x68}); m.imm(0x3206); m.bytes({0x9d}); // PUSH/POPFD
    for (unsigned i=0;i<8;++i) m.mov(i,entry_gpr[i]);
    m.bytes({0xe9}); m.imm(begin-(m.cursor+4));
    // Observe architectural ST(0..3) only after measuring the original block.
    m.cursor=end;
    m.bytes({0xd9,0x35}); m.imm(result_environment); // FNSTENV before popping any values
    for (unsigned i=0;i<4;++i) { m.bytes({0xdb,0x3d}); m.imm(result_fp+16*i); }
    if (warm) {
        constexpr uint32_t passes=0x1300;
        m.bytes({0xff,0x05}); m.imm(passes);               // INC dword [passes]
        m.bytes({0x83,0x3d}); m.imm(passes); m.bytes({2}); // CMP dword [passes],2
        m.bytes({0x74,0}); const uint32_t done=m.cursor;   // JE to the end
        auto store=[&](uint32_t address,uint32_t value){ m.bytes({0xc7,0x05}); m.imm(address); m.imm(value); };
        for (uint32_t address : {0x60558u,0x6055cu,0x60568u,0x6056cu}) store(address,m.word(address));
        for (uint32_t i=0;i<16;i+=4) store(pixels+i,m.word(pixels+i));
        m.bytes({0xe9}); m.imm(0u-(m.cursor+4));          // back to the setup stub
        m.mem.at(done-1)=uint8_t(m.cursor-done);
    }
    m.bytes({0x0f,0x0b});
}

inline void apply_native_writes(std::vector<uint8_t>& expected) {
    put_words(expected,0x60558,{0x002a5cd7,0x00190dd3,0x002a5cd7,0x00190dd3,
                               0x5cd70000,0x0dd30000});
    put_words(expected,0x6058c,{2}); put_words(expected,0x60638,{0x3f,0xffffffff});
    put_words(expected,0x60644,{0x3ba3a000}); put_words(expected,0x6064c,{2});
    put(expected,pixels,{0x31,0x31,0xbf,0x33,0x33,0x33,0x10,0xbf,
                         0xbf,0xbf,0x31,0x31,0x20,0xbf,0xbf,0xbf});
}

template<class M>
void check_state(M& m, const Gprs& expected, uint32_t flags) {
    for (unsigned i=0;i<8;++i) {
        m.rtl.debug_reg=i; m.rtl.eval();
        check(m.rtl.debug_data==expected[i],"16-pixel general register differs from Pentium");
    }
    check(m.rtl.eflags==flags,"16-pixel flags differ from Pentium");
    check(m.rtl.fp_control==0x0c7f && m.rtl.fp_status==0x6020,"16-pixel x87 environment differs from Pentium");
}

template<class M>
SpanResult run(const std::vector<uint8_t>& exe, bool paired, bool warm=false) {
    M m(paired,begin,16u<<20);
    set_up(m,exe,warm);
    if (warm) {
        // The first pass runs untimed, in U-only issue.
        m.armed=false;
        for (unsigned i=0;i<10000 && m.rtl.guest_eip!=begin && !m.rtl.stopped;++i) m.step();
        for (unsigned i=0;i<10000 && m.rtl.guest_eip!=end && !m.rtl.stopped;++i) m.step();
        for (unsigned i=0;i<10000 && m.rtl.guest_eip==end && !m.rtl.stopped;++i) m.step();
        m.armed=true;
    }
    for (unsigned i=0;i<10000 && (m.rtl.guest_eip!=begin || !m.rtl.flat_active) && !m.rtl.stopped;++i) m.step();
    if (m.rtl.guest_eip!=begin || !m.rtl.flat_active) {
        std::cerr<<std::hex<<"entry: linear=0x"<<m.rtl.pc<<" EIP=0x"<<m.rtl.guest_eip
                 <<" CR0=0x"<<m.rtl.cr0<<" CR3=0x"<<m.rtl.cr3
                 <<" stop="<<unsigned(m.rtl.stop_reason)<<std::dec<<'\n';
        throw std::runtime_error("could not enter the original 16-pixel loop");
    }
    check_state(m,entry_gpr,0x3206);
    auto expected=m.mem; apply_native_writes(expected);
    const unsigned start=m.tick, previous_pairs=m.pairs;
    for (unsigned i=0;i<10000 && m.rtl.guest_eip!=end && !m.rtl.stopped;++i) m.step();
    check(m.rtl.guest_eip==end && m.rtl.flat_active && !m.rtl.fp_busy,"incorrect 16-pixel branch or pending arithmetic");
    check_state(m,final_gpr,0x3283);
    uint64_t stream=0xcbf29ce484222325ULL;
    for (auto pc:m.record.retired) for (int i=0;i<4;++i)
        stream=(stream ^ uint8_t(pc>>(8*i))) * 0x100000001b3ULL;
    check(m.record.retired.size()==173 && stream==0xe3485aabfc0cce6aULL,
          "16-pixel retirement sequence differs from Pentium");
    SpanResult result{m.tick-start,unsigned(m.record.retired.size()),m.pairs-previous_pairs,m.integer_during_fp};
    m.measuring=false;
    m.settle_store();
    check(m.mem==expected,"16-pixel writes, pixels or guards differ from Pentium");
    m.run();
    check((m.word(result_environment+8)&0xffff)==0x00ff,"16-pixel x87 tags differ from Pentium");
    for (unsigned i=0;i<4;++i) {
        const auto v=final_fp[i]; const uint32_t address=result_fp+16*i;
        check(m.word(address)==v.low && m.word(address+4)==v.high && (m.word(address+8)&0xffff)==v.exponent,
              "16-pixel 80-bit stack value differs from Pentium");
    }
    return result;
}
}
