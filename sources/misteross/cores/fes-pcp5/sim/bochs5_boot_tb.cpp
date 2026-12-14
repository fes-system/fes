// The managed BIOS and a separate protected-mode fixture execute in both the
// real scalar/U-V system top and the CPU-level-5 Pentium reference.
#include "Vpcp5_boot_probe.h"
#include "i386_oracle.h"
#include "bochs5_boot_video.h"
#include "bochs5_boot_disk.h"
#include <deque>
#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <fstream>
#include <iterator>
#include <stdexcept>
#include <vector>

namespace {
using namespace fes_i386;
using Bytes = std::vector<uint8_t>;
// One refill burst: the aligned group of cache lines the RAM unit reads.
constexpr unsigned group_lines=8, group_bytes=16*group_lines;
bool device_port(unsigned port) {
    return port==0x60 || port==0x64 || port==0x92 || port==0x80 || (port>=0x3b0 && port<=0x3df) ||
           (port>=0x1f0 && port<=0x1f7) || port==0x3f6;
}

struct Io {
    unsigned port;
    bool write;
    uint32_t value;
    unsigned length;
    bool operator==(const Io &b) const { return port==b.port && write==b.write && value==b.value && length==b.length; }
};
void require(bool v,const char* reason) { if (!v) throw std::runtime_error(reason); }

class BusModel final : public Bus {
public:
    // 1 MiB and, with A20 enabled, the high memory area above it, which
    // prefetch past the end of an F000 code segment reads.
    static constexpr unsigned ram_bytes=1024*1024+65536;
    PageMemory ram{ram_bytes};
    std::vector<Io> io;
    const std::vector<Io>* observed=nullptr;
    bool disk_attached=false;
    bool controller(unsigned port) const { return device_port(port) || (disk_attached && (port==0x70 || port==0x71)); }
    std::unique_ptr<pc386::VgaReference> video;
    std::vector<VideoByte> video_bytes;
    bool video_address(uint32_t addr) const { return video && addr>=0xa0000 && addr<0xc0000; }
    static unsigned offset(uint32_t addr) {
        if (addr>=0xffff0000) addr=0xf0000+(addr&65535);
        if (addr>=ram_bytes) throw std::runtime_error("unmapped BIOS fixture address");
        return addr;
    }
    bool video_rom(uint32_t addr) const { return video && addr>=0xc0000 && addr<0xc8000; }
    uint8_t *page(uint32_t addr, bool write) override {
        if (video_address(addr) || (write && video_rom(addr))) return nullptr;
        return ram.data()+(offset(addr)&~4095u);
    }
    void read(uint32_t addr,unsigned n,uint8_t* data) override {
        for (unsigned i=0;i<n;++i) {
            require(video_address(addr+i),"unexpected unmapped physical read");
            data[i]=video->mem_read(addr+i);
            video_bytes.push_back({addr+i,data[i],false});
        }
    }
    void write(uint32_t addr,unsigned n,const uint8_t* data) override {
        for (unsigned i=0;i<n;++i) {
            // The AT decoder accepts and discards ROM writes.
            if (video_rom(addr+i)) continue;
            require(video_address(addr+i),"unexpected unmapped physical write");
            video->mem_write(addr+i,data[i]);
            video_bytes.push_back({addr+i,data[i],true});
        }
    }
    uint8_t read_port(unsigned port) const {
        if ((port>=0xe8 && port<=0xeb) || (port>=0x5550 && port<=0x5553)) return uint8_t(port*53+7);
        // pc386_at_core decodes only the primary ATA task file. The locked
        // BIOS probes three other ISA ATA channels during drive detection.
        if ((port>=0x170 && port<=0x177) || (port>=0x1e8 && port<=0x1ef) ||
            (port>=0x168 && port<=0x16f) || port==0x376 || port==0x3e6 || port==0x366) return 0xff;
        if (port==0x71) return 0; // cold CMOS fixture
        // The fixture has no LPT or COM device. Their probe ports read open bus.
        if ((port>=0x278 && port<=0x27a) || (port>=0x378 && port<=0x37a) ||
            (port>=0x3bc && port<=0x3be) || (port>=0x2e8 && port<=0x2ef) ||
            (port>=0x2f8 && port<=0x2ff) || (port>=0x3e8 && port<=0x3ef) ||
            (port>=0x3f8 && port<=0x3ff)) return 0xff;
        std::fprintf(stderr,"unexpected BIOS port %04x\n",port);
        throw std::runtime_error("unmodeled BIOS input device");
    }
    uint32_t in(uint16_t port,unsigned length) override {
        uint32_t v=0;
        if (controller(port)) {
            // Replay the physical controller reply to Bochs at this instruction.
            // An incorrect I/O request disqualifies that reply.
            require(observed && observed->size()>io.size(),"reference device input without RTL request");
            const Io& next=observed->at(io.size());
            require(!next.write && next.port==port && next.length==length, "oracle controller port or width differs");
            v=next.value;
        } else {
            for (unsigned i=0;i<length;i++) v |= uint32_t(read_port(uint16_t(port+i)))<<(i*8);
        }
        // Port data comes from the real RTL controller. Advance the independent
        // VGA's indexed/DAC/attribute state for each physical ISA byte cycle.
        if (video) for (unsigned i=0;i<length;++i)
            if (video->claims(uint16_t(port+i))) (void)video->in(uint16_t(port+i));
        io.push_back({port,false,v,length}); return v;
    }
    void out(uint16_t port,unsigned length,uint32_t val) override {
        if (video) for (unsigned i=0;i<length;++i)
            if (video->claims(uint16_t(port+i))) video->out(uint16_t(port+i),uint8_t(val>>(8*i)));
        io.push_back({port,true,val,length});
    }
    uint8_t interrupt_acknowledge() override { throw std::runtime_error("unexpected external interrupt"); }
};

void append32(Bytes &code,uint32_t value,unsigned width=4) {
    for (unsigned i=0;i<width;++i) code.push_back(uint8_t(value>>(8*i)));
}

void mov32(Bytes &code,uint8_t reg,uint32_t value) {
    code.insert(code.end(),{0x66,uint8_t(0xb8+reg)});
    append32(code,value);
}

void multiplication_fixture(Bytes &code) {
    // Fresh upper words on every implicit test expose accidental writes to
    // either half, including EDX as a simultaneous source and destination.
    uint32_t seed=0xf3b65a21;
    auto random=[&]() { seed^=seed<<13; seed^=seed>>17; seed^=seed<<5; return seed; };
    for (unsigned width:{8u,16u,32u}) {
        const uint32_t mask=UINT32_MAX>>(32-width), sign=uint32_t(1)<<(width-1);
        const std::array<uint32_t,8> edges={0,1,2,3,sign-1,sign,sign+1,mask};
        for (unsigned n=0;n<96;++n) {
            const uint32_t a=n<64 ? edges[n/8] : random();
            const uint32_t b=n<64 ? edges[n%8] : random();
            const unsigned rm=width==8 ? n%8 : (n%2 ? 2 : 3);
            unsigned base=width==8 ? rm%4 : rm;
            for (unsigned sign_mode=0;sign_mode<2;++sign_mode) {
                mov32(code,0,((0x5abcfe00u & ~mask) | (a & mask)));
                mov32(code,2,0xcdeffdff);
                if (width==8 && rm>=4) {
                    code.insert(code.end(),{uint8_t(0xb0+rm),uint8_t(b)});
                } else if (base!=0) {
                    mov32(code,base,(0xcdeffd00u & ~mask) | (b & mask));
                }
                if (width==32) code.push_back(0x66);
                code.insert(code.end(),{uint8_t(width==8 ? 0xf6 : 0xf7),
                                         uint8_t(0xe0+(sign_mode<<3)+rm)});
            }
        }
    }
    // Memory MUL/IMUL and all immediate sizes, with an unaligned source.
    // Each IMUL destination differs from its memory source.
    mov32(code,6,0x400);
    code.insert(code.end(),{0x66,0xc7,0x44,1,0x81,0xff,0xff,0xff}); // [SI+1] = -127
    for (uint8_t group:{uint8_t(0x20),uint8_t(0x28)}) {
        mov32(code,0,0xa5b6fe81);
        code.insert(code.end(),{0xf6,uint8_t(0x06|group),0x01,0x04}); // absolute byte
        code.insert(code.end(),{0xf7,uint8_t(0x44|group),1}); // word [SI+1]
        code.insert(code.end(),{0x66,0xf7,uint8_t(0x84|group),1,0}); // dword [SI+1]
    }
    for (bool wide:{false,true}) {
        mov32(code,1,0x74137fff);
        if (wide) code.push_back(0x66);
        code.insert(code.end(),{0x0f,0xaf,0x4c,1}); // IMUL (E)CX,[SI+1]
        if (wide) code.push_back(0x66);
        code.insert(code.end(),{0x0f,0xaf,0xc9}); // IMUL (E)CX,(E)CX
        if (wide) code.push_back(0x66);
        code.insert(code.end(),{0x6b,0x0e,0x01,0x04,0x80}); // (E)CX,[401h],-128
        if (wide) code.push_back(0x66);
        code.insert(code.end(),{0x69,0x94,1,0}); // (E)DX,[SI+1],signed immediate
        append32(code,0x8000f123,wide ? 4 : 2);
        if (wide) code.push_back(0x66);
        code.insert(code.end(),{0x6b,0xd1,0xff}); // (E)DX,(E)CX,-1
    }
}

void scalar_alu_fixture(Bytes &code) {
    // Mix alias positions and direction encodings, including same-GPR high
    // and low byte operations. The CMP preset gives ADC/SBB both carry inputs.
    for (unsigned width:{8u,16u,32u}) {
        const uint32_t sign=uint32_t(1)<<(width-1);
        for (unsigned fn=0;fn<8;++fn) {
            for (unsigned form=0;form<4;++form) {
                for (uint32_t carry:{0u,1u}) {
                    mov32(code,1,1-carry);
                    code.insert(code.end(),{0x66,0x83,0xf9,1});
                    mov32(code,0,width==8 ? 0x4758807f : 0x80008000 | (sign-1));
                    mov32(code,3,width==8 ? 0x276cfe81 : sign|1);
                    if (width==32) code.push_back(0x66);
                    const uint8_t op=uint8_t((fn<<3)+(width==8 ? 0 : 1));
                    if (form<=1) {
                        code.push_back(op+form*2);
                        // r/m = AH, reg = AL for one form; r/m = BL, reg = AH for the other.
                        code.push_back(width==8 ? (form ? 0xe3 : 0xc4) : 0xd8);
                    } else if (form==2) {
                        code.push_back(op+4);
                        append32(code,carry ? 0xffffffff : 1,width/8);
                    } else {
                        code.push_back(width==8 ? 0x80 : 0x83);
                        code.push_back(uint8_t(0xc0+(fn<<3)+(width==8 ? 7 : 3)));
                        code.push_back(carry ? 0x80 : 1);
                    }
                }
            }
        }
    }
}

void memory_comparison_fixture(Bytes &code) {
    // Distinct segment bases and a patterned RAM image distinguish SS/BP
    // defaults from DS and make a wrong ModR/M address affect the flags.
    code.insert(code.end(),{0xb8,0,1,0x8e,0xd8,0xb8,0,2,0x8e,0xc0,0xb8,0,3,0x8e,0xd0});
    mov32(code,0,0x83574221); mov32(code,1,0xfc0180aa);
    mov32(code,3,0x150); mov32(code,5,0x180); mov32(code,6,0x10); mov32(code,7,0x24);
    unsigned n=0;
    for (unsigned mod:{0u,1u,2u}) {
        for (unsigned rm=0;rm<8;++rm) {
            for (unsigned width:{8u,16u,32u}) {
                for (unsigned form=0;form<6;++form,++n) {
                    const unsigned seg=n%5;
                    if (width==32 && n%2) code.push_back(0x66);
                    if (seg) code.push_back(uint8_t(0x26+(seg-1)*8));
                    if (width==32 && n%2==0) code.push_back(0x66);
                    const uint8_t op=uint8_t(form==0 ? 0x38 : form==1 ? 0x3a : form==2 ? 0x84 :
                                             form==3 ? 0xf6 : form==4 || width==8 ? 0x80 : 0x82);
                    code.push_back(op+(width!=8));
                    const unsigned field=form==3 ? 0 : form>=4 ? 7 : width==8 ? 5 : 1;
                    code.push_back(uint8_t((mod<<6)|(field<<3)|rm));
                    if (mod==0 && rm==6) append32(code,0x126,2);
                    if (mod==1) code.push_back(0xf3);
                    if (mod==2) append32(code,0x10f,2);
                    if (form>=3) append32(code,0xb7318f81,form==5 ? 1 : width/8);
                }
            }
        }
    }
    // Opposite edges of offset wrap: a byte at FFFF is legal and a word at
    // offset (1 + FFFF) is legal. A separate fixture faults a crossing word.
    code.insert(code.end(),{0x80,0x3e,0xff,0xff,0xa5,0xbe,1,0,0x81,0x7c,0xff,0xa5,0xa5});
    code.insert(code.end(),{0x66,0xa9,0x00,0x01,0x80,0xff,0xf6,0xc4,0x80,0xf7,0xc1,0,0x80});
    code.insert(code.end(),{0xb8,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0});
}

void register_memory_fixture(Bytes &code) {
    code.insert(code.end(),{0xb8,0,1,0x8e,0xd8,0xb8,0,2,0x8e,0xc0,0xb8,0,3,0x8e,0xd0});
    unsigned count=0;
    for (unsigned fn=0;fn<7;++fn) {
        for (unsigned width:{8u,16u,32u}) {
            for (unsigned rm=0;rm<8;++rm) {
                for (unsigned carry:{0u,1u}) {
                    ++count;
                    mov32(code,0,1-carry); code.insert(code.end(),{0x3c,1});
                    mov32(code,0,0x91eff17f); mov32(code,1,0x47fe117f);
                    mov32(code,3,0x150); mov32(code,5,0x180); mov32(code,6,0x10); mov32(code,7,0x24);
                    // The destination sometimes supplies an address register.
                    if (width==32 && !carry) code.push_back(0x66);
                    if (count%5) code.push_back(uint8_t(0x26+((count%5)-1)*8));
                    if (width==32 && carry) code.push_back(0x66);
                    const unsigned mod=(rm+carry+fn)%3;
                    code.push_back(uint8_t((fn<<3)+2+(width!=8)));
                    code.push_back(uint8_t((mod<<6)|(rm<<3)|rm));
                    if (mod==0 && rm==6) append32(code,0x126,2);
                    if (mod==1) code.push_back(0xf5);
                    if (mod==2) append32(code,0x123,2);
                }
            }
        }
    }
    code.insert(code.end(),{0xb8,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0});
}

Bytes protected_fixture() {
    Bytes rom(65536,0xf4);
    const Bytes reset={0xea,0x00,0x00,0x00,0xf0};
    std::copy(reset.begin(),reset.end(),rom.begin()+0xfff0);
    // Real-mode GDT pointer is in RAM at 0:200. The far jump loads descriptor 8.
    const Bytes prologue={
        0xfa,0xb0,2,0xe6,0x92,
        // Mixed byte, high-byte, word and dword accumulator rules, including
        // ADC with carry-in, SBB borrowing across FFh, and sign-extended 83h.
        0xbb,0xff,0x7f,0x80,0xc3,1,0x80,0xd7,0x7f,0x80,0xfb,1,0x80,0xdb,0xff,
        0x80,0xcb,0x80,0x80,0xe7,0x0f,0x80,0xfb,0xff,0x80,0xeb,2,0x80,0xf7,0x55,
        0x81,0xcb,0x00,0xf0,0x83,0xe3,0x80,0x66,0x83,0xf3,0xff,
        0x0f,0x01,0x16,0,2, 0x0f,0x20,0xc0, 0x0c,1, 0x0f,0x22,0xc0,
                          0x66,0xea,0,1,0,0,8,0};
    Bytes program;
    multiplication_fixture(program);
    scalar_alu_fixture(program);
    memory_comparison_fixture(program);
    register_memory_fixture(program);
    program.insert(program.end(),prologue.begin(),prologue.end());
    require(program.size()<0xfff0,"reset fixture overflowed its ROM");
    std::copy(program.begin(),program.end(),rom.begin());
    return rom;
}

enum class Fixture { Post, VgaPost, VgaMemory, Protected, LimitFault, NestedInterrupts, IretFault, IntFault, VectorOverlap, AllRegisters, PushAllFault, PopAllFault, MaskedA20, FarTransfers, FarFault, StackFlags, MemoryMov, IncDecReg, IncDecMem, ShiftCl, PortIo, UnsupportedIo, Lods, UnsupportedLods, NearTransfers, SelectorStore, SelectorInvalid };
Bytes reset_fixture(const Bytes &program) {
    Bytes rom(65536,0xf4);
    const Bytes reset={0xea,0,0,0,0xf0};
    std::copy(reset.begin(),reset.end(),rom.begin()+0xfff0);
    std::copy(program.begin(),program.end(),rom.begin());
    return rom;
}

Bytes register_stack_fixture() {
    Bytes program={0xb8,0,0x20,0x8e,0xd0,0x8e,0xd8}; // SS=DS=2000
    for (unsigned size:{2u,4u}) {
        const unsigned sp=size*2;
        for (unsigned reg=0;reg<8;++reg)
            mov32(program,reg,reg==4 ? 0xabc00000+sp : 0x18ad1369+reg*0x1010101);
        if (size==4) program.push_back(0x66);
        program.push_back(0x60);
        // POPA discards the stack value in the SP/ESP slot even if changed.
        if (size==4) program.push_back(0x66);
        program.insert(program.end(),{0xc7,0x06});
        append32(program,(sp-5*size)&0xffff,2); append32(program,0x55aa77cc,size);
        for (unsigned reg=0;reg<8;++reg)
            if (reg!=4) mov32(program,reg,0xfe318644-reg*0x01010101);
        if (size==4) program.push_back(0x66);
        program.push_back(0x61);
    }
    return reset_fixture(program);
}

Bytes far_transfer_fixture() {
    Bytes code={0xb8,0,0x20,0x8e,0xd0,0xb8,0,0x30,0x8e,0xd8};
    mov32(code,4,0xabcd0004);
    code.insert(code.end(),{0x68,0x76,0x98,0x6a,0x80,0x66,0x68,0x11,0x33,0x44,0x88,0x66,0x6a,0xfe});
    // The segment override chooses DS over BP's SS default. With a 16-bit
    // address size a pointer at FFFE has its selector at DS:0000.
    code.insert(code.end(),{0xc7,0x06,0xfe,0xff,0x10,0x01,0xc7,0x06,0,0,0xff,0xef,
                            0xbd,0xfe,0xff,0xb8,0x34,0x12,0x3e,0xff,0x5e,0});
    Bytes rom=reset_fixture(code);
    const Bytes outer={0x9a,0,0,0,0xf1,0x83,0xc0,3,0xca,4,0};
    const Bytes inner={0x40,0xcb};
    std::copy(outer.begin(),outer.end(),rom.begin()+0x100);
    std::copy(inner.begin(),inner.end(),rom.begin()+0x1000);
    return rom;
}

Bytes interrupt_fixture() {
    Bytes rom=reset_fixture({});
    auto emit=[&](unsigned at,Bytes code) { std::copy(code.begin(),code.end(),rom.begin()+at); };
    // IRET with SP=FFFC pops through offset zero. The INT at the restored
    // address pushes back through zero. ESP's high half must survive both.
    emit(0,{0xb8,0,0x20,0x8e,0xd0,0x66,0xbc,0xfc,0xff,0xcd,0xab,0xcf});
    emit(0x0020,{0xcd,0x10,0xf4});
    emit(0x0110,{0xb8,0x57,0x13,0xcd,0x61,0x83,0xc0,3,0xcf});
    emit(0x1000,{0x83,0xc0,1,0xcf});
    return rom;
}

void mov_test_segments(Bytes &code) {
    // Execute the fixture in writable RAM so CS overrides can store as well as load.
    for (auto pair : {std::pair<unsigned,unsigned>{3,0x1000},{2,0x2000},{0,0x3000},{4,0x4000},{5,0x6000}}) {
        code.push_back(0xb8); append32(code,pair.second,2);
        code.insert(code.end(),{0x8e,uint8_t(0xc0+(pair.first<<3))});
    }
}

// One independent real-mode transfer per reset keeps a wrong selector or
// mistaken near/far decode from landing at another valid test destination.
enum class NearOutcome { Taken, SourceLimit, StackLimit, TargetLimit, AddressOverride };
struct NearCase {
    unsigned width=2, mod=3, rm=0;
    uint8_t segment=0;
    bool call=false, end_of_cs=false, alias_stack=false;
    NearOutcome outcome=NearOutcome::Taken;
    uint32_t target=0x680, source=0, source_offset=0, stack=0xbadc0000;
    unsigned ip=0, length=0;
};

Bytes near_fixture(NearCase &t) {
    Bytes code;
    mov_test_segments(code);
    code.insert(code.end(),{0xb0,0,0x3c,1}); // preserve known status flags across the transfer
    if (t.outcome==NearOutcome::TargetLimit) t.target=0x10001;
    if (t.outcome==NearOutcome::StackLimit) t.stack|=1;
    mov32(code,REG_ESP,t.stack);
    if (t.mod==3) {
        mov32(code,t.rm,t.width==2 ? 0x7bad0000|t.target : t.target);
    } else {
        // Every base/index has different high and low words. BP defaults to
        // SS, all other bases to DS, and displacement arithmetic wraps at 16 bits.
        const unsigned bx=0xc137,bp=0x95f3,si=0x6126,di=0x821a;
        mov32(code,REG_EBX,0x119a0000|bx); mov32(code,REG_EBP,0x37a50000|bp);
        mov32(code,REG_ESI,0xaeca0000|si); mov32(code,REG_EDI,0x19fb0000|di);
        const bool direct=t.mod==0 && t.rm==6;
        const unsigned bases[]={bx+si,bx+di,bp+si,bp+di,si,di,bp,bx};
        const unsigned displacement=t.mod==1 ? -19u : t.mod==2 ? 0x9b0f : 0;
        t.source_offset=direct ? 0x872f : (bases[t.rm]+displacement)&0xffff;
        if (direct && t.outcome==NearOutcome::SourceLimit) t.source_offset=0xffff;
        if (t.alias_stack) t.source_offset=(t.stack-t.width)&0xffff;
        unsigned base=t.rm==2 || t.rm==3 || (t.rm==6 && !direct) ? 0x20000 : 0x10000;
        if (t.segment==0x26) base=0x30000;
        if (t.segment==0x2e) base=0xf0000;
        if (t.segment==0x36) base=0x20000;
        if (t.segment==0x3e) base=0x10000;
        if (t.segment==0x64) base=0x40000;
        if (t.segment==0x65) base=0x60000;
        t.source=base+t.source_offset;
        if (t.outcome==NearOutcome::AddressOverride)
            mov32(code,REG_ESI,t.source_offset); // 67 FF mod=00,r/m=6 reads [(E)SI] at a legal offset
    }

    Bytes instruction;
    if (t.outcome==NearOutcome::AddressOverride) instruction.push_back(0x67);
    if (t.width==4 && t.mod%2) instruction.push_back(0x66);
    if (t.segment) instruction.push_back(t.segment);
    if (t.width==4 && t.mod%2==0) instruction.push_back(0x66);
    instruction.insert(instruction.end(),{0xff,uint8_t((t.mod<<6)|((t.call ? 2 : 4)<<3)|t.rm)});
    if (t.mod==0 && t.rm==6 && t.outcome!=NearOutcome::AddressOverride) append32(instruction,t.source_offset,2);
    if (t.mod==1) instruction.push_back(0xed);
    if (t.mod==2) append32(instruction,0x9b0f,2);
    t.length=instruction.size();
    t.ip=t.end_of_cs ? 0x10000-t.length : code.size();
    if (t.end_of_cs) {
        code.push_back(0xe9);
        append32(code,t.ip-(code.size()+2),2);
    }
    Bytes rom=reset_fixture(code);
    std::copy(instruction.begin(),instruction.end(),rom.begin()+t.ip);
    rom[0x680]=0xb1; rom[0x681]=0xb7; // MOV CL,B7 before the target's HLT
    return rom;
}

void seed_near_memory(BusModel &bus,const NearCase &t) {
    // A failed or missing return push cannot be hidden by zero-filled RAM.
    const unsigned sp=(t.mod==3 && t.rm==REG_ESP) ? t.target : t.stack;
    for (unsigned i=0;i<t.width;++i)
        bus.ram[0x20000+((sp-t.width+i)&0xffff)]=0xa5;
    if (t.mod!=3 && t.source_offset+t.width<=0x10000)
        for (unsigned i=0;i<t.width;++i) bus.ram[t.source+i]=uint8_t(t.target>>(8*i));
}

void check_near_frame(const NearCase &t,const State &before,const StepResult &step,
                      size_t writes_before_exception,const std::vector<unsigned> &written,BusModel &bus) {
    std::vector<unsigned> oracle_bytes;
    for (size_t i=0;i<writes_before_exception;++i) {
        const auto &access=step.writes.at(i);
        for (unsigned b=0;b<access.length;++b) oracle_bytes.push_back(access.physical+b);
    }
    require(written==oracle_bytes,"indirect CALL/JMP physical writes differ from Bochs");
    if (written.empty()) return;
    const unsigned sp=(before.gpr[REG_ESP]-t.width)&0xffff;
    const unsigned fallthrough=t.ip+t.length;
    require(t.call && written.size()==t.width,"indirect CALL return width differs");
    for (unsigned i=0;i<t.width;++i)
        require(written[i]==0x20000+sp+i && bus.ram[written[i]]==uint8_t(fallthrough>>(8*i)),
                "indirect CALL return bytes or stack address differ");
}

Bytes selector_store_fixture(uint8_t override_segment) {
    Bytes code;
    mov_test_segments(code);
    mov32(code,REG_EBX,0x7354ff10); mov32(code,REG_EBP,0x85ac6110);
    mov32(code,REG_ESI,0x73df623f); mov32(code,REG_EDI,0x8a7f6340);
    code.insert(code.end(),{0xb0,0,0x3c,1});
    for (unsigned seg=0;seg<6;++seg) for (bool wide : {false,true}) {
        for (unsigned mod=0;mod<3;++mod) for (unsigned rm=0;rm<8;++rm) {
            if (wide && mod==1) code.push_back(0x66);
            if (override_segment) code.push_back(override_segment);
            if (wide && mod!=1) code.push_back(0x66);
            code.insert(code.end(),{0x8c,uint8_t((mod<<6)|(seg<<3)|rm)});
            if (mod==0 && rm==6) append32(code,0x71ff,2); // split bus write
            if (mod==1) code.push_back(0xed);
            if (mod==2) append32(code,0xf123,2);
        }
        // Even with 66h the selector is exactly one word and fits at FFFE.
        if (wide) code.push_back(0x66);
        if (override_segment) code.push_back(override_segment);
        code.insert(code.end(),{0x8c,uint8_t(6|(seg<<3)),0xfe,0xff});
    }
    code.push_back(0xf4);
    return reset_fixture(code);
}

Bytes memory_mov_fixture(uint8_t segment) {
    Bytes code;
    mov_test_segments(code);
    auto prefixes=[&](unsigned size,bool reverse) {
        if (size==4 && reverse) code.push_back(0x66);
        if (segment) code.push_back(segment);
        if (size==4 && !reverse) code.push_back(0x66);
    };
    for (unsigned size : {1u,2u,4u}) {
        for (unsigned mod=0;mod<3;++mod) for (unsigned rm=0;rm<8;++rm) {
            // The disp16 cases wrap and the disp8 cases sign-extend. BP defaults to SS.
            mov32(code,3,0x24686020); mov32(code,5,0xace06110);
            mov32(code,6,0x6f516230); mov32(code,7,0xf22a6340);
            mov32(code,0,0x90c2a40f); mov32(code,1,0x17560e81);
            mov32(code,2,0x5837b24c);
            auto operand=[&](unsigned field) {
                code.push_back(uint8_t((mod<<6)|(field<<3)|rm));
                if (mod==0 && rm==6) append32(code,0x6789,2);
                if (mod==1) code.push_back(0xf3);
                if (mod==2) append32(code,0xe000,2);
            };
            unsigned field=(rm+mod+size)%8;
            prefixes(size,mod&1); code.push_back(size==1 ? 0xc6 : 0xc7); operand(0);
            append32(code,0xdec93b78+rm+mod,size);
            prefixes(size,!(mod&1)); code.push_back(size==1 ? 0x88 : 0x89); operand(field);
            // A different address on the load distinguishes a coincident wrong
            // read/write path. Several destinations supply the base or the index.
            mov32(code,3,0x87316410); mov32(code,5,0x941065f0);
            mov32(code,6,0x126a6680); mov32(code,7,0xbc796720);
            prefixes(size,mod&1); code.push_back(size==1 ? 0x8a : 0x8b); operand(field);
        }
        prefixes(size,true); code.push_back(size==1 ? 0xa2 : 0xa3); append32(code,0x7020,2);
        prefixes(size,false); code.push_back(size==1 ? 0xa0 : 0xa1); append32(code,0x7230,2);
    }
    // A legal final byte, word, and dword ending at FFFF.
    for (unsigned size : {1u,2u,4u}) {
        prefixes(size,false); code.push_back(size==1 ? 0xa0 : 0xa1); append32(code,65536-size,2);
    }
    code.push_back(0xf4);
    return reset_fixture(code);
}

Bytes incdec_fixture(uint8_t segment,bool registers) {
    Bytes code;
    mov_test_segments(code);
    for (unsigned size : {1u,2u,4u}) {
        const uint32_t sign=1u<<(size*8-1), mask=sign+(sign-1);
        const uint32_t values[]={0,1,0x0f,0x10,sign-1,sign,mask-1,mask};
        for (unsigned dec=0;dec<2;dec++) for (unsigned cf=0;cf<2;cf++) {
            for (unsigned rm=0;rm<8;rm++) {
                unsigned forms=registers ? 8 : 3;
                for (unsigned i=0;i<forms;i++) {
                    uint32_t val=values[registers ? i : (rm+i+dec+cf)%8];
                    // Seed all flags using CMP before the operation. MOV preserves them.
                    code.insert(code.end(),{0xb0,uint8_t(1-cf),0x3c,1});
                    if (registers) {
                        unsigned r=size==1 ? rm%4 : rm;
                        uint32_t bits=val;
                        if (size==1) bits=rm<4 ? 0x51a7bc00|val : 0x51a700de|(val<<8);
                        if (size==2) bits=0x83a70000|val;
                        mov32(code,r,bits);
                        if (size==4) code.push_back(0x66);
                        code.insert(code.end(),{uint8_t(size==1 ? 0xfe : 0xff),uint8_t(0xc0|(dec<<3)|rm)});
                    } else {
                        mov32(code,3,0x6020); mov32(code,5,0x6110);
                        mov32(code,6,0x6230); mov32(code,7,0x6340);
                        auto op=[&](unsigned opcode,unsigned field) {
                            if (size==4 && i!=1) code.push_back(0x66);
                            if (segment) code.push_back(segment);
                            if (size==4 && i==1) code.push_back(0x66);
                            code.push_back(opcode); code.push_back(uint8_t((i<<6)|(field<<3)|rm));
                            if (i==0 && rm==6) append32(code,0x6820,2);
                            if (i==1) code.push_back(0xe5);
                            if (i==2) append32(code,0xe000,2);
                        };
                        op(size==1 ? 0xc6 : 0xc7,0); append32(code,val,size);
                        op(size==1 ? 0xfe : 0xff,dec);
                    }
                }
            }
        }
    }
    code.push_back(0xf4);
    return reset_fixture(code);
}

Bytes shift_cl_fixture() {
    Bytes code;
    for (unsigned size : {1u,2u,4u}) for (unsigned field : {4u,5u,7u}) {
        for (unsigned rm=0; rm<8; ++rm) for (unsigned count : {0u,1u,2u,7u,8u,9u,15u,16u,17u,31u,32u,33u,63u,255u}) {
            for (uint32_t value : {0x91e3c7a5u,0x6b37593cu}) {
                // CMP seeds defined flags. MOV CL is last so a CL/CH/CX/ECX
                // destination starts with the same physical ECX as the count.
                const uint8_t flag_values[]={0,0x80,1};
                code.insert(code.end(),{0xb0,flag_values[(rm+count+(value&1))%3],0x3c,1});
                mov32(code,size==1 ? rm%4 : rm,value);
                code.insert(code.end(),{0xb1,uint8_t(count)});
                if (size==4) code.push_back(0x66);
                code.insert(code.end(),{uint8_t(size==1 ? 0xd2 : 0xd3),uint8_t(0xc0|(field<<3)|rm)});
            }
        }
    }
    code.push_back(0xf4);
    return reset_fixture(code);
}

Bytes lods_fixture() {
    Bytes code;
    mov_test_segments(code);
    for (uint8_t seg : {0,0x26,0x2e,0x36,0x3e,0x64,0x65}) {
        for (unsigned size : {1u,2u,4u}) for (bool reverse : {false,true}) {
            for (unsigned offset : {0u,0x650fu,0x10000u-size}) {
                // Use separate segment images, an unaligned cache-line split,
                // both SI wrap directions and distinctive upper halves.
                mov32(code,REG_ESI,0xbcde0000|offset);
                mov32(code,REG_EAX,0x9a76fc3d);
                code.insert(code.end(),{0x3c,0x80,uint8_t(reverse ? 0xfd : 0xfc)});
                if (size==4 && reverse) code.push_back(0x66);
                if (seg) code.push_back(seg);
                if (size==4 && !reverse) code.push_back(0x66);
                code.push_back(size==1 ? 0xac : 0xad);
            }
        }
    }
    code.push_back(0xf4);
    return reset_fixture(code);
}

Bytes port_io_fixture() {
    Bytes code={0x3c,0x80}; // known flags must survive every IN and OUT
    for (unsigned dx : {0u,1u}) for (unsigned size : {1u,2u,4u}) {
        mov32(code,REG_EDX,0x89ab5550);
        for (unsigned write : {1u,0u}) {
            mov32(code,REG_EAX,0xabcd1234);
            if (size==4) code.push_back(0x66);
            code.push_back(0xe4|(dx<<3)|(write<<1)|(size!=1));
            if (!dx) code.push_back(0xe8);
        }
    }
    // VGA sequencer index 2 selects its four-bit plane write mask.
    mov32(code,REG_EDX,0x03c4); mov32(code,REG_EAX,0xface0a02);
    code.insert(code.end(),{0xef,0xb8,0,0,0xed,0x66,0x89,0xc3}); // AX out/in; save EBX
    // A dword at 1F0h reaches the ATA data register as a word, then
    // sector count and sector number as bytes at successive ports.
    mov32(code,REG_EDX,0x01f0); mov32(code,REG_EAX,0x5634abcd);
    code.insert(code.end(),{0x66,0xef});
    mov32(code,REG_EDX,0x01f7); code.insert(code.end(),{0xb0,0xec,0xee}); // IDENTIFY DEVICE
    mov32(code,REG_EDX,0x01f0); mov32(code,REG_EAX,0x1357ffff);
    code.insert(code.end(),{0xed,0x66,0x89,0xc6,0x66,0xed,0xf4}); // read ID words 0 and 1
    return reset_fixture(code);
}

Bytes video_memory_fixture() {
    Bytes code;
    auto indexed=[&](unsigned port,unsigned index,unsigned value) {
        code.insert(code.end(),{0xba,uint8_t(port),uint8_t(port>>8),0xb8,uint8_t(index),uint8_t(value),0xef});
    };
    indexed(0x3c4,2,3); indexed(0x3c4,4,2); // character and attribute planes, odd/even
    indexed(0x3ce,4,0); indexed(0x3ce,5,0x10); indexed(0x3ce,6,0x0e); indexed(0x3ce,8,0xff);
    code.insert(code.end(),{
        0xb8,0,0xb8,0x8e,0xd8,                       // DS=B800h
        0xc7,0x06,0,0,0x41,0x1f,                     // text cell 0
        0xc7,0x06,2,0,0x42,0x2e,                     // text cell 1
        0x66,0xa1,0,0,                               // EAX reads both cells
        0xb9,0,0xc0,0x8e,0xc1,                       // ES=C000h
        0x26,0xc7,0x06,0,0,0x12,0x34,                // CPU write to option ROM
        0x26,0x8b,0x1e,0,0,                          // BX reads the real 55 AA signature
        0xf4});
    return reset_fixture(code);
}

void boot_image(BusModel &bus,const Bytes &rom,Fixture fixture,const Bytes &vga) {
    std::memset(bus.ram.data(),0,bus.ram.size());
    bus.io.clear();
    std::copy(rom.begin(),rom.end(),bus.ram.data()+0xf0000);
    if (!bus.disk_attached) std::fill_n(bus.ram.data()+0x400,256,0xa5);
    if (fixture==Fixture::SelectorStore || fixture==Fixture::Lods || fixture==Fixture::MemoryMov || fixture==Fixture::IncDecMem || fixture==Fixture::IncDecReg) {
        uint32_t seed=0xc42bc135;
        for (unsigned i=0x10000;i<0xa0000;i++) {
            seed^=seed<<13; seed^=seed>>17; seed^=seed<<5; bus.ram[i]=uint8_t(seed);
        }
        std::copy(rom.begin(),rom.end(),bus.ram.data()+0x50000);
        // Fill CS scratch with distinct bytes without disturbing the program.
        for (unsigned i=0x53000;i<0x60000;i++) bus.ram[i]=uint8_t((i>>7)^i);
        bus.ram[0xffff4]=0x50; // reset JMP 5000:0000
    }
    if (fixture==Fixture::VgaPost || fixture==Fixture::VgaMemory) std::copy(vga.begin(),vga.end(),bus.ram.data()+0xc0000);
    if (fixture==Fixture::NestedInterrupts) {
        const Bytes outer={0x20,0x01,0xff,0xef}; // EFFF:0120 aliases F000:0110
        const Bytes inner={0x00,0,0x00,0xf1};
        std::copy(outer.begin(),outer.end(),bus.ram.data()+0x10*4);
        std::copy(inner.begin(),inner.end(),bus.ram.data()+0x61*4);
        bus.ram[0x2fffc]=0x20; bus.ram[0x2ffff]=0xf0; // bootstrap IP=0020, CS=F000
        bus.ram[0x20000]=3; bus.ram[0x20001]=0x0f; // CF, TF, IF, DF and OF
    }
    if (fixture==Fixture::Protected) {
        uint32_t pattern=0x54f35bc1;
        for (unsigned a=0x1000;a<0x4000;++a) {
            pattern^=pattern<<13; pattern^=pattern>>17; pattern^=pattern<<5;
            bus.ram[a]=uint8_t(pattern);
        }
        const uint8_t pointer[]={23,0,0,3,0,0};
        const uint8_t desc[]={0xff,0xff,0,0,0,0x9a,0xcf,0, 0xff,0xff,0,0,0,0x92,0xcf,0};
        std::copy_n(pointer,6,bus.ram.data()+0x200);
        std::copy_n(desc,16,bus.ram.data()+0x308);
        const Bytes entry={0xb8,16,0,0,0, 0x8e,0xd8, 0x8e,0xc0, 0x8e,0xd0,
                           0xbb,0x78,0x56,0x34,0x12, 0xb9,2,0,0,0, 0x01,0xd9,
                           // The final MOV SS shadows the first flat instruction.
                           // Independent MOVs after it exercise ordinary paired issue.
                           0xba,3,0,0,0, 0xbe,4,0,0,0, 0xbf,5,0,0,0, 0xf4};
        std::copy(entry.begin(),entry.end(),bus.ram.data()+0x100);
    }
}

struct Counts {
    unsigned cl_shifts=0, port_ops=0, device_cycles=0, lods=0;
    unsigned vga_write_bytes=0, vga_read_bytes=0;
    unsigned mbr_entry=0,pbr_entry=0,kernel_entry=0,relocated_entry=0;
    unsigned instructions=0, selector_stores=0, memory_moves=0, incdec=0, stores=0, pairs=0, multiplies=0, memory_compares=0, interrupts=0, irets=0, push_all=0, pop_all=0, memory_alu=0, checksum_bytes=0, far_calls=0, far_returns=0, vga_ops=0, immediate_pushes=0;
    unsigned implicit[3][2][2]{}; // width, signedness, CF
    uint32_t stop=0;
};

Counts run(Oracle &ref,BusModel &refbus,const Bytes &rom,Fixture fixture,unsigned fault_vector=0,const Bytes &vga={},const NearCase *near=nullptr,BootDisk *disk=nullptr) {
    const bool pm=fixture==Fixture::Protected;
    BusModel dutbus;
    refbus.observed=&dutbus.io;
    refbus.disk_attached=dutbus.disk_attached=disk!=nullptr;
    refbus.video.reset();
    if (fixture==Fixture::VgaPost || fixture==Fixture::VgaMemory) refbus.video=pc386::make_vga_reference(false);
    refbus.video_bytes.clear();
    BootVideo video;
    boot_image(refbus,rom,fixture,vga);
    boot_image(dutbus,rom,fixture,vga);
    if (near) { seed_near_memory(refbus,*near); seed_near_memory(dutbus,*near); }
    ref.reset(); ref.set_a20(true);
    auto initial=ref.get_state();
    // Stock Bochs clears EDX on reset. P5's reset EDX carries the processor
    // signature; this is the independently probed model's CPUID.1:EAX.
    initial.gpr[REG_EDX]=0x543;
    ref.set_state(initial);
    ref.invalidate(0,1024*1024);
    ref.invalidate(0xffff0000,65536);
    Vpcp5_boot_probe dut;
    dut.reset=1; dut.clk=0; dut.pair_enable=1;
    dut.disk_sectors=disk ? disk->sectors : 11520;
    dut.disk_cylinders=disk ? disk->cylinders : 40;
    dut.disk_heads=disk ? disk->heads : 16;
    dut.disk_spt=disk ? disk->spt : 18;
    dut.disk_ready=0; dut.disk_rvalid=0; dut.disk_rdata=0;
    dut.p1_waitrequest=1; dut.p1_readdatavalid=0; dut.p1_readdata=0;
    dut.av_wait=0; dut.av_rvalid=0; dut.io_ready=0; dut.eval();
    dut.clk=1; dut.eval(); dut.clk=0; dut.reset=0; dut.eval();
    Counts c;
    bool entered_flat=false, cleared_bda=false, first_clear=false, font_copy=false, bios_stack32=false;
    uint32_t flags_mask=fixture==Fixture::StackFlags ? 0x247fd7 : 0x7fd7;
    std::vector<unsigned> written;
    // DDR as the bus leaves it: refills read it and every accepted bus write,
    // a store's or a write-back data cache's victim, lands in it. dutbus.ram
    // holds memory as the program sees it, from the stores the CPU completes.
    std::vector<uint8_t> ddr(dutbus.ram.data(),dutbus.ram.data()+dutbus.ram.size());
    size_t verified_io=0;
    std::deque<std::array<uint32_t,4>> beats;   // owed by the accepted burst, one a clock
    unsigned return_tick=0, near_reads=0, near_transfers=0, near_held=0;
    bool near_wait=false,held_read=false;
    unsigned held_address=0,held_be=0;
    std::array<uint32_t,4> held_data{};
    std::vector<Io> device_cycles;
    bool waiting_io=false;
    Io held_io{};
    // Firmware includes long timeout loops while scanning absent ATA channels.
    const unsigned clock_limit=(fixture==Fixture::Post || fixture==Fixture::VgaPost) ? 60000000 : 5000000;
    for (unsigned tick=0; tick<clock_limit; ++tick) {
        const uint32_t address=dut.fetch_addr;
        dut.av_wait=near ? tick%8!=7 : tick%5==1; dut.av_rvalid=!beats.empty() && return_tick<=tick;
        if (dut.av_rvalid) {
            for (unsigned i=0;i<4;++i) dut.av_rdata[i]=beats.front()[i];
            beats.pop_front();
        }
        dut.io_ready=tick%7!=3;
        if (refbus.video) video.drive(dut,tick);
        if (disk) disk->drive(dut,tick);
        dut.eval();
        if (dut.mmio_valid) require(bool(refbus.video),"unexpected video memory request");
        if (fixture==Fixture::Post && address==0xf0112 && !bios_stack32) {
            const bool ata_read=std::any_of(dutbus.io.begin(),dutbus.io.end(),[](const Io &io) {
                return !io.write && io.port==0x1f2 && io.length==1;
            });
            require(ata_read && cleared_bda && !entered_flat && c.interrupts==57 && c.irets==57 &&
                    c.cl_shifts==20 && dutbus.ram[address]==0x66 && dutbus.ram[address+1]==0x51,
                    "headless POST missed PUSH ECX after its ATA task-file probe");
            bios_stack32=true;
        }
        if (fixture==Fixture::VgaPost && address==0xc68e0 && !font_copy) {
            const auto state=ref.get_state();
            require(first_clear && video.writes==32768 && state.seg[SEG_CS].base+state.eip==address &&
                    dutbus.ram[address]==0xf3 && dutbus.ram[address+1]==0xa4,
                    "firmware did not reach its font copy after clearing the text aperture");
            font_copy=true;
        }
        if (fixture==Fixture::VgaPost && dut.mmio_valid && !first_clear) {
            // Verify the architectural state at the first real text write.
            const State s=ref.get_state();
            c.stop=dut.fetch_addr;
            const bool vga_write=std::any_of(dutbus.io.begin(),dutbus.io.end(),[](const Io &io) {
                return io.write && io.port>=0x3b0 && io.port<=0x3df && io.length==2;
            });
            require(fixture==Fixture::VgaPost && vga_write && !entered_flat && cleared_bda &&
                    c.stop==s.seg[SEG_CS].base+s.eip && c.stop==0xc68b3 &&
                    dutbus.ram[c.stop]==0xf3 && dutbus.ram[c.stop+1]==0xab &&
                    s.seg[SEG_ES].selector==0xb800 && (s.gpr[REG_EDI]&0xffff)==0 &&
                    (s.gpr[REG_EAX]&0xffff)==0x0720 && (s.gpr[REG_ECX]&0xffff)!=0 &&
                    c.interrupts==1 && !c.irets && c.far_calls==1 && c.push_all>=1 && c.pop_all>=1 &&
                    (disk || (c.vga_ops==4274 && c.lods==192 && c.cl_shifts==8)) && c.checksum_bytes==vga.size() &&
                    dutbus.ram[0x40]==0x22 && dutbus.ram[0x41]==1 && dutbus.ram[0x42]==0 && dutbus.ram[0x43]==0xc0,
                    "VGA option ROM did not reach its first B800:0000 REP STOSW text clear");
            first_clear=true;
        }
        video.observe(dut);
        if (disk) disk->accept(dut,tick);
        else require(!dut.disk_valid,"disk image request beyond differential probe");
        const unsigned io_bytes=1u<<dut.io_size;
        const Io request={dut.io_port,bool(dut.io_write),dut.io_wdata,io_bytes};
        if (waiting_io) require(dut.io_valid && request==held_io,"held CPU I/O request changed");
        waiting_io=dut.io_valid && !dut.io_accepted;
        if (waiting_io) held_io=request;
        if (dut.device_access) {
            if (!dut.device_write && !dutbus.controller(dut.device_port))
                dut.io_rdata=dutbus.read_port(dut.device_port);
            if (fixture==Fixture::PortIo)
                device_cycles.push_back({dut.device_port,bool(dut.device_write),dut.device_wdata,dut.device_word ? 2u : 1u});
        }
        if (dut.io_accepted) {
            const uint32_t mask=UINT32_MAX>>(32-8*io_bytes);
            const uint32_t val=(dut.io_write ? dut.io_wdata : dut.device_data)&mask;
            dutbus.io.push_back({dut.io_port,bool(dut.io_write),val,io_bytes});
            ++c.port_ops;
            if (fixture==Fixture::PortIo) {
                unsigned byte=0;
                for (const auto &cycle:device_cycles) {
                    const unsigned port=uint16_t(dut.io_port+byte);
                    const unsigned width=port==0x1f0 && io_bytes-byte>=2 ? 2 : 1;
                    const uint32_t part=width==2 ? 0xffff : 0xff;
                    require(byte<io_bytes && cycle.port==port && cycle.length==width && cycle.write==bool(dut.io_write) &&
                            (!cycle.write || (cycle.value&part)==((val>>(8*byte))&part)), "ISA subcycle differs");
                    byte+=width;
                }
                require(byte==io_bytes,"ISA sequencer omitted a subcycle");
                c.device_cycles+=device_cycles.size(); device_cycles.clear();
            }
        }
        if (near && near_wait)
            require((dut.av_read || dut.av_write) && held_read==bool(dut.av_read) && held_address==dut.av_address &&
                    held_be==dut.av_be && (!dut.av_write || std::equal(held_data.begin(),held_data.end(),&dut.av_wdata[0])),
                    "held indirect transfer Avalon request changed");
        near_wait=near && (dut.av_read || dut.av_write) && dut.av_wait;
        if (near_wait) {
            ++near_held; held_read=dut.av_read; held_address=dut.av_address; held_be=dut.av_be;
            std::copy_n(&dut.av_wdata[0],4,held_data.begin());
        }
        if (!dut.av_wait && (dut.av_read || dut.av_write)) {
            require(dut.av_address>=0x3400000 && dut.av_address<0x3400000+BusModel::ram_bytes/16,"DDR escaped fixture window");
            const unsigned base=(dut.av_address-0x3400000)<<4;
            // A refill reads its whole group. Only the line the CPU asked
            // for counts as a read of operand memory; a store names its own.
            const unsigned demanded=dut.av_read ? base+16*dut.av_demand : base;
            if (near && near->mod!=3 && dut.fetch_addr==0xf0000+near->ip && dut.av_read &&
                demanded==(near->source&~15u)) ++near_reads;
            if (fixture==Fixture::SelectorInvalid)
                require(demanded!=0xfff0 && demanded!=0x10000,"invalid selector reached the addressed operand");
            if (fixture==Fixture::UnsupportedLods) require(demanded!=0x8000,"unsupported LODS form read data");
            if (fixture==Fixture::LimitFault) require(demanded!=0xfff0 && demanded!=0x10000,"faulting memory compare reached DDR");
            if (dut.av_read) {
                require(beats.empty(),"multiple outstanding Avalon reads");
                require(dut.av_burst==group_lines && base%group_bytes==0 && base+group_bytes<=dutbus.ram.size(),"refill is not one aligned group");
                return_tick=tick+3;
                for (unsigned n=0;n<dut.av_burst;++n) {
                    beats.emplace_back();
                    for (unsigned i=0;i<16;++i)
                        beats.back()[i/4]|=uint32_t(ddr[base+16*n+i])<<(8*(i%4));
                }
            } else for (unsigned i=0;i<16;++i) if (dut.av_be & (1u<<i)) ddr[base+i]=dut.av_wdata[i/4]>>(8*(i%4));
        }
        if (dut.store_event) {
            const unsigned base=dut.store_line<<4;
            require(base+16<=dutbus.ram.size(),"store escaped the fixture's memory");
            for (unsigned i=0;i<16;++i) if (dut.store_be & (1u<<i)) {
                dutbus.ram[base+i]=dut.store_wdata[i/4]>>(8*(i%4));
                written.push_back(base+i);
            }
            ++c.stores;
        }
        dut.eval(); dut.clk=1; dut.eval(); dut.clk=0; dut.eval();
        if (dut.flat_active) entered_flat=true;
        if (dut.retire_count) {
            for (unsigned i=0;i<dut.retire_count;++i) {
                const State before=ref.get_state();
                unsigned at=BusModel::offset(before.seg[SEG_CS].base+before.eip);
                bool prefix=false;
                while (refbus.ram[at]==0x66 || refbus.ram[at]==0x26 || refbus.ram[at]==0x2e ||
                       refbus.ram[at]==0x36 || refbus.ram[at]==0x3e || refbus.ram[at]==0x64 || refbus.ram[at]==0x65) {
                    if (refbus.ram[at++]==0x66) prefix=true;
                }
                const unsigned opcode=refbus.ram[at];
                const unsigned field=(refbus.ram[at+1]>>3)&7;
                const bool implicit=(opcode==0xf6 || opcode==0xf7) && (field==4 || field==5);
                const bool multiply=implicit || opcode==0x69 || opcode==0x6b ||
                                    (opcode==0x0f && refbus.ram[at+1]==0xaf);
                const bool register_mem=opcode<0x38 && ((opcode&7)==2 || (opcode&7)==3) &&
                                        (refbus.ram[at+1]>>6)!=3;
                if (opcode==0xac || opcode==0xad) ++c.lods;
                if (opcode==0x68 || opcode==0x6a) ++c.immediate_pushes;
                if (opcode==0x9a || (opcode==0xff && field==3)) ++c.far_calls;
                if (opcode==0xca || opcode==0xcb) ++c.far_returns;
                if (fixture==Fixture::VgaPost && at>=0xc0000 && at<0xc8000) ++c.vga_ops;
                if (register_mem) {
                    ++c.memory_alu;
                    if (at==0xf9b90) ++c.checksum_bytes;
                }
                constexpr unsigned szp=0xc4, af=0x10, of=0x800;
                const bool group=opcode==0x80 || opcode==0x81 || opcode==0x83;
                const bool test=opcode==0x84 || opcode==0x85 ||
                                ((opcode==0xf6 || opcode==0xf7) && field==0);
                if ((refbus.ram[at+1]>>6)!=3 && (test || (opcode>=0x38 && opcode<=0x3b) || (group && field==7)))
                    ++c.memory_compares;
                const bool group_incdec=(opcode==0xfe || opcode==0xff) && field<=1;
                if (multiply) {
                    flags_mask=(flags_mask & ~(szp|af)) | of | 1; // MUL defines CF and OF
                } else if ((opcode==0xf6 || opcode==0xf7) && field>=6) {
                    flags_mask&=~(szp|af|of|1); // DIV/IDIV leave all six arithmetic flags undefined.
                } else if (opcode==0xc0 || opcode==0xc1 || (opcode>=0xd0 && opcode<=0xd3)) {
                    const bool cl=opcode==0xd2 || opcode==0xd3;
                    if (cl) ++c.cl_shifts;
                    const unsigned count=cl ? before.gpr[REG_ECX]&31 : (opcode&0x10) ? 1 : refbus.ram[at+2]&31;
                    const bool wide=bool(before.seg[SEG_CS].ar & 0x4000) != prefix;
                    const unsigned bits=!(opcode&1) ? 8 : wide ? 32 : 16;
                    if (count) {
                        flags_mask=(flags_mask | szp) & ~af;
                        if (count<bits || field==7) flags_mask |= 1;
                        else flags_mask &= ~1u; // SHL/SHR leave CF undefined at or beyond the width.
                    }
                    if (count>1) flags_mask &= ~of;
                    else if (count==1) flags_mask |= of;
                } else if ((opcode<0x40 && (opcode&7)<6) || group) {
                    const unsigned fn=group ? field : opcode>>3;
                    flags_mask |= of|szp|1;
                    if (fn==1 || fn==4 || fn==6) flags_mask &= ~af;
                    else flags_mask |= af;
                } else if ((opcode>=0x40 && opcode<0x50) || group_incdec) {
                    flags_mask |= of|szp|af;
                } else if (test || opcode==0xa8 || opcode==0xa9) {
                    flags_mask=(flags_mask | of | szp | 1) & ~af;
                } else if (opcode==0xf8 || opcode==0xf9 || opcode==0x9d || opcode==0xcf) {
                    flags_mask |= 1;
                }
                auto step=ref.step();
                if (near && before.eip==near->ip) {
                    require(step.retired && near->outcome==NearOutcome::Taken && step.events.empty() &&
                            opcode==0xff && field==(near->call ? 2u : 4u) && ref.get_state().eip==near->target,
                            "indirect transfer missed its target");
                    check_near_frame(*near,before,step,step.writes.size(),written,dutbus);
                    ++near_transfers;
                }
                if (group_incdec) ++c.incdec;
                bool selector_store=fixture==Fixture::SelectorStore && opcode==0x8c;
                if (selector_store || (fixture==Fixture::IncDecMem && group_incdec) || (fixture==Fixture::MemoryMov &&
                    ((opcode>=0x88 && opcode<=0x8b) || opcode==0xc6 || opcode==0xc7 || (opcode>=0xa0 && opcode<=0xa3)))) {
                    if (selector_store) {
                        ++c.selector_stores;
                        require(written.size()==2 && written[1]==written[0]+1 &&
                                dutbus.ram[written[0]]==uint8_t(before.seg[field].selector) &&
                                dutbus.ram[written[1]]==uint8_t(before.seg[field].selector>>8),
                                "selector memory width or value differs");
                    }
                    if (fixture==Fixture::MemoryMov) ++c.memory_moves;
                    std::vector<unsigned> addresses;
                    for (const auto &w:step.writes)
                        for (unsigned byte=0;byte<w.length;++byte) addresses.push_back(w.physical+byte);
                    require(written==addresses,"operand physical write addresses differ");
                }
                if (opcode==0xcd) {
                    require(step.retired && step.events.size()==1 &&
                            step.events[0].kind==EventKind::SoftwareInterrupt &&
                            step.events[0].vector==refbus.ram[at+1], "software interrupt vector differs");
                    require(step.writes.size()==3,"software interrupt frame write count");
                    std::vector<unsigned> frame_bytes;
                    for (const auto &w:step.writes) {
                        require(w.length==2,"software interrupt frame write width");
                        frame_bytes.push_back(w.physical); frame_bytes.push_back(w.physical+1);
                    }
                    require(frame_bytes==written,"software interrupt frame address order differs");
                    ++c.interrupts;
                } else {
                    require(step.retired && step.events.empty(),"exception in reference before reported RTL retirement");
                    if (fixture==Fixture::VgaPost && at==0xf9c97) {
                        const State entry=ref.get_state();
                        require(opcode==0xff && field==3 && entry.seg[SEG_CS].selector==0xc000 &&
                                entry.eip==3 && dut.fetch_addr==0xc0003,
                                "POST did not call the VGA option-ROM entry at C000:0003");
                    }
                    if (opcode==0xcf) ++c.irets;
                    if (opcode==0x60) ++c.push_all;
                    if (opcode==0x60 || opcode==0x68 || opcode==0x6a || opcode==0x9a ||
                        (opcode==0xff && field==3)) {
                        std::vector<unsigned> frame;
                        for (const auto &w:step.writes)
                            for (unsigned byte=0;byte<w.length;++byte) frame.push_back(w.physical+byte);
                        require(frame==written,"stack writes differ from reference order");
                    }
                    if (opcode==0x61) ++c.pop_all;
                }
                if (multiply) {
                    ++c.multiplies;
                    if (implicit) {
                        const unsigned size=opcode==0xf6 ? 0 : prefix ? 2 : 1; // all in reset fixture CS16
                        ++c.implicit[size][field==5][ref.get_state().eflags&1];
                    }
                }
                if (fixture==Fixture::MaskedA20 && opcode==0xe6 && refbus.ram[at+1]==0x64)
                    ref.set_a20(false); // the real KBC received command DDh
                ++c.instructions;
            }
            if (dut.retire_count==2) ++c.pairs;
            const State s=ref.get_state();
            const uint32_t refaddr=s.seg[SEG_CS].base+s.eip;
            if (refaddr!=dut.fetch_addr || s.seg[SEG_CS].selector!=dut.cs || s.cr0!=dut.cr0 ||
                ((s.eflags^dut.eflags)&flags_mask)) {
                std::fprintf(stderr,"after %u at %08x: RTL %08x flags %08x, Bochs %08x flags %08x\n",
                             c.instructions,address,dut.fetch_addr,dut.eflags,refaddr,s.eflags);
                throw std::runtime_error("next PC or defined flags differ");
            }
            for (unsigned r=0;r<8;++r) {
                dut.debug_reg=r; dut.eval();
                if (s.gpr[r]!=dut.debug_data) {
                    std::fprintf(stderr,"at %08x: reg %u RTL %08x Bochs %08x\n",address,r,dut.debug_data,s.gpr[r]);
                    throw std::runtime_error("boot register mismatch");
                }
            }
            require(dutbus.io.size()==refbus.io.size(),"boot I/O count differs");
            while (verified_io<dutbus.io.size()) {
                require(dutbus.io[verified_io]==refbus.io[verified_io],"boot I/O differs");
                ++verified_io;
            }
            require(video.cpu_bytes==refbus.video_bytes,"RTL and Bochs VGA CPU accesses differ");
            video.cpu_bytes.clear(); refbus.video_bytes.clear();
            for (unsigned a:written) require(dutbus.ram[a]==refbus.ram[a],"boot memory write differs");
            if (!pm && !cleared_bda && address==0xfe0cc)
                cleared_bda=std::all_of(dutbus.ram.data()+0x400,dutbus.ram.data()+0x500,
                                        [](uint8_t b){return b==0;});
            written.clear();
            if (disk && !c.pbr_entry && refaddr==0x7c00 && address!=refaddr) {
                const unsigned sector=c.mbr_entry ? disk->partition : 0;
                require(disk->check_sector(refbus.ram.data()+refaddr,sector) &&
                        disk->check_sector(dutbus.ram.data()+refaddr,sector),
                        "boot transfer target differs from the full sector read by ATA");
                if (!c.mbr_entry) c.mbr_entry=c.instructions;
                else c.pbr_entry=c.instructions;
            }
            if (disk && c.pbr_entry && !c.kernel_entry && refaddr==0x600 && s.seg[SEG_CS].selector==0x60) {
                require(!disk->kernel.empty() && refaddr+disk->kernel.size()<=refbus.ram.size() &&
                        std::equal(disk->kernel.begin(),disk->kernel.end(),refbus.ram.data()+refaddr) &&
                        std::equal(disk->kernel.begin(),disk->kernel.end(),dutbus.ram.data()+refaddr),
                        "bootloader transferred control before the original KERNEL.SYS was in memory");
                c.kernel_entry=c.instructions;
            }
            if (disk && c.kernel_entry && s.seg[SEG_CS].selector==0x8fd3 && s.eip==0x997d) {
                c.relocated_entry=c.instructions;
                c.stop=refaddr;
                return c;
            }
        }
        if (dut.stopped) {
            c.stop=dut.fetch_addr;
            if (near) {
                const State before=ref.get_state();
                require(near_held && c.stop==before.seg[SEG_CS].base+before.eip && dut.cs==before.seg[SEG_CS].selector &&
                        dut.eflags==before.eflags,"indirect transfer flags, CS or IP changed");
                if (near->outcome==NearOutcome::Taken) {
                    require(dut.stop_reason==1 && near_transfers==1 && (near->mod==3 || near_reads) && before.eip==0x682 &&
                            (before.gpr[REG_ECX]&255)==0xb7,"target instruction did not execute");
                    return c;
                }
                require(!near_transfers && before.eip==near->ip,"faulting or unsupported transfer retired");
                for (unsigned r=0;r<8;++r) {
                    dut.debug_reg=r; dut.eval();
                    require(dut.debug_data==before.gpr[r],"faulting indirect transfer changed a register");
                }
                if (near->outcome==NearOutcome::AddressOverride) {
                    require(dut.stop_reason==1 && written.empty() && !near_reads,"67h indirect form caused side effects");
                    const auto step=ref.step();
                    require(step.retired && step.events.empty() && ref.get_state().eip==near->target,
                            "67h fixture failed to exercise a legal address-size override on the Pentium");
                } else {
                    const auto step=ref.step();
                    require(dut.stop_reason==3 && !step.retired && !step.events.empty() &&
                            step.events[0].kind==EventKind::Exception && step.events[0].vector==fault_vector,
                            "indirect transfer reported a different fault from Bochs");
                    check_near_frame(*near,before,step,step.events[0].writes_before,written,dutbus);
                    if (near->outcome==NearOutcome::SourceLimit)
                        require(!near_reads,"cross-limit indirect operand reached memory");
                }
                return c;
            }
            if (fixture==Fixture::PushAllFault) {
                const State before=ref.get_state();
                const unsigned size=dutbus.ram[c.stop]==0x66 ? 4 : 2;
                unsigned offset=before.gpr[4]&0xffff;
                std::vector<unsigned> expected;
                for (unsigned reg=0;reg<8;++reg) {
                    offset=(offset-size)&0xffff;
                    if (offset+size>0x10000) break;
                    for (unsigned b=0;b<size;++b) {
                        expected.push_back(offset+b);
                        require(dutbus.ram[offset+b]==uint8_t(before.gpr[reg]>>(8*b)),
                                "late PUSHA fault lost a preceding frame write");
                    }
                }
                dut.debug_reg=4; dut.eval();
                require(dut.stop_reason==3 && written==expected && dut.debug_data==before.gpr[4] &&
                        dut.eflags==before.eflags && c.stop==before.seg[SEG_CS].base+before.eip,
                        "late PUSHA fault committed SP or crossed SS limit");
                return c;
            }
            if (fixture==Fixture::IntFault) {
                // A real CPU cannot deliver #SS on this same unusable stack.
                // The engine exits at the failing word with the earlier frame
                // writes visible, before committing SP or clearing the flags.
                const State before=ref.get_state();
                const unsigned sp=before.gpr[4]&0xffff;
                std::vector<unsigned> expected;
                for (unsigned offset=sp;offset>1;offset-=2) {
                    expected.push_back(offset-2); expected.push_back(offset-1);
                }
                dut.debug_reg=4; dut.eval();
                require(dut.stop_reason==3 && written==expected && dut.debug_data==before.gpr[4] &&
                        dut.eflags==before.eflags && c.stop==before.seg[SEG_CS].base+before.eip,
                        "control transfer stack crossed its segment limit");
                if (dutbus.ram[c.stop]==0x9a)
                    require(dutbus.ram[1]==uint8_t(before.seg[SEG_CS].selector) &&
                            dutbus.ram[2]==before.seg[SEG_CS].selector>>8,"missing old CS after late CALL fault");
                return c;
            }
            if (fault_vector) {
                const auto before=ref.get_state();
                dut.debug_reg=4; dut.eval();
                require(dut.stop_reason==3 && c.stores==0 && c.memory_compares==0 &&
                        dut.debug_data==before.gpr[4] && dut.eflags==before.eflags &&
                        c.stop==before.seg[SEG_CS].base+before.eip,
                        "cross-limit instruction changed state");
                for (unsigned r=0;r<8;++r) {
                    dut.debug_reg=r; dut.eval();
                    require(dut.debug_data==before.gpr[r],"fault partially committed a register");
                }
                const auto fault=ref.step();
                require(!fault.retired && !fault.events.empty() && fault.events[0].vector==fault_vector,
                        "Bochs segment exception differs");
                return c;
            }
            require(dut.stop_reason==1,"unexpected fault before capability stop");
            if (refbus.video) {
                const auto state=ref.get_state();
                require(c.stop==state.seg[SEG_CS].base+state.eip && refbus.video_bytes.empty() && video.cpu_bytes.empty(),
                        "VGA fixture stopped with a partial transaction");
                if (fixture==Fixture::VgaPost) {
                    require(font_copy,"VGA POST stopped before the font copy checkpoint");
                } else {
                    require(dutbus.ram[c.stop]==0xf4 && state.gpr[REG_EAX]==0x2e421f41 &&
                            uint16_t(state.gpr[REG_EBX])==0xaa55 && video.writes==4 && video.reads==4,
                            "VGA text readback, plane enables, or ROM write protection differs");
                }
                // Let buffered writes drain after the CPU stopped, then compare every plane.
                for (unsigned n=1;n<=4096;++n) {
                    video.drive(dut,tick+n); dut.clk=1; dut.eval(); dut.clk=0; dut.eval();
                }
                video.check_planes(*refbus.video);
                c.vga_write_bytes=video.writes; c.vga_read_bytes=video.reads;
                if (fixture==Fixture::VgaPost) std::fprintf(stderr,"VGA POST stop %08x bytes %02x %02x %02x after %u retired, %u video writes, %u reads\n",
                             c.stop,dutbus.ram[c.stop],dutbus.ram[c.stop+1],dutbus.ram[c.stop+2],c.instructions,video.writes,video.reads);
            } else if (fixture==Fixture::NestedInterrupts) {
                const State end=ref.get_state();
                require(c.interrupts==2 && c.irets==3 && c.stop==0xf0022 && end.gpr[0]==0x135b &&
                        end.gpr[4]==0xabcd0002 && (end.eflags&0xf03)==0xf03,
                        "nested interrupt handlers or final IRET incomplete");
            } else if (fixture==Fixture::FarTransfers) {
                const State end=ref.get_state();
                require(c.far_calls==2 && c.far_returns==2 && c.immediate_pushes==4 &&
                        end.gpr[0]==0x1238 && end.gpr[4]==0xabcdfffc && end.seg[SEG_CS].selector==0xf000 &&
                        dutbus.ram[c.stop]==0xf4,"far returns did not restore the caller and clean the stack");
            } else if (fixture==Fixture::StackFlags) {
                const State end=ref.get_state();
                require(dutbus.ram[c.stop]==0xf4 && end.eflags==0x247ed7 && end.gpr[4]==0x7000,
                        "word/dword stack flags did not complete");
            } else if (fixture==Fixture::Lods) {
                require(c.lods==126 && !c.stores && dutbus.ram[c.stop]==0xf4,"LODS matrix incomplete");
            } else if (fixture==Fixture::UnsupportedLods) {
                const auto s=ref.get_state();
                const auto first=dutbus.ram[c.stop];
                require(!c.lods && !c.stores && c.stop==s.seg[SEG_CS].base+s.eip &&
                        (first==0xf2 || first==0xf3 || first==0x67),
                        "unsupported LODS form changed state");
            } else if (fixture==Fixture::PortIo) {
                const auto s=ref.get_state();
                require(dutbus.ram[c.stop]==0xf4 && c.port_ops==18 && c.device_cycles==40 &&
                        s.gpr[REG_EBX]==0xface0a02 && s.gpr[REG_ESI]==0x13570040 && s.gpr[REG_EAX]==0x56340028,
                        "I/O matrix, VGA indexed readback or ATA IDENTIFY words differ");
            } else if (fixture==Fixture::UnsupportedIo) {
                require(!c.port_ops && dutbus.io.empty() && refbus.io.empty() && !dut.io_valid &&
                        ((dut.cr0&1) ? (dutbus.ram[c.stop]==0xef || (dutbus.ram[c.stop]&0xfc)==0x6c) :
                         dutbus.ram[c.stop]==0x67),
                        "protected I/O or string I/O produced a device transaction");
            } else if (fixture==Fixture::ShiftCl) {
                require(c.cl_shifts==2016 && dutbus.ram[c.stop]==0xf4,"CL-count register shift coverage incomplete");
            } else if (fixture==Fixture::IncDecReg || fixture==Fixture::IncDecMem) {
                require(c.incdec==(fixture==Fixture::IncDecReg ? 768u : 288u) && dutbus.ram[c.stop]==0xf4,
                        "INC/DEC fixture missed instructions");
            } else if (fixture==Fixture::SelectorInvalid) {
                const auto before=ref.get_state();
                require(c.stop==before.seg[SEG_CS].base+before.eip && !c.stores &&
                        dut.eflags==before.eflags,"invalid selector committed");
                const auto step=ref.step();
                require(!step.retired && !step.events.empty() && step.events.front().vector==6 &&
                        !step.events.front().writes_before,"invalid selector should raise #UD before accessing memory");
            } else if (fixture==Fixture::SelectorStore) {
                require(c.selector_stores==300 && dutbus.ram[c.stop]==0xf4,"selector stores incomplete");
            } else if (fixture==Fixture::MemoryMov) {
                require(c.memory_moves==225 && dutbus.ram[c.stop]==0xf4,"address-mode MOV coverage incomplete");
            } else if (fixture==Fixture::MaskedA20) {
                require(c.memory_alu==1 && ref.get_state().gpr[0]==0x12345686 && dutbus.ram[c.stop]==0xf4,
                        "operand from FFFF:0510 did not use the A20-masked address");
            } else if (fixture==Fixture::AllRegisters) {
                require(c.push_all==2 && c.pop_all==2 && dutbus.ram[c.stop]==0xf4,
                        "word/dword register stacks did not run to completion");
            } else if (fixture==Fixture::VectorOverlap) {
                require(c.interrupts==1 && c.stop==0xf0005 && ref.get_state().gpr[4]==0x98,
                        "INT fetched an overlapping IVT entry before writing its frame");
            } else if (pm) {
                if (!entered_flat)
                    std::fprintf(stderr,"protected fixture stopped at %08x (%02x %02x %02x), %u multiplies\n",
                                 c.stop,dutbus.ram[c.stop],dutbus.ram[c.stop+1],dutbus.ram[c.stop+2],c.multiplies);
                require(entered_flat && c.pairs>0 && dutbus.ram[0x30d]==0x9b &&
                        dutbus.ram[0x315]==0x93, "flat U/V execution or descriptor accessed-bit write missing");
                require(dutbus.ram[c.stop]==0xf4,"protected-mode fixture failed before sentinel");
                require(c.memory_alu==336,"protected fixture omitted register-destination memory ALU");
                require(c.memory_compares==434,"protected fixture omitted a memory CMP/TEST");
                require(c.multiplies==592,"protected fixture omitted a multiplication");
                for (const auto &width:c.implicit)
                    for (const auto &sign:width)
                        require(sign[0] && sign[1],"implicit multiply missed a CF/OF outcome");
            } else {
                require(fixture==Fixture::Post && bios_stack32,"headless POST stopped before the ATA probe");
                require(c.stores>=128 && refbus.io.size()>=8,"POST omitted memory or I/O initialization");
                require(cleared_bda,"BIOS data area did not clear");
            }
            return c;
        }
    }
    std::fprintf(stderr,"cycle limit at %08x after %u retirements, %zu I/O events, last port %04x\n",dut.fetch_addr,c.instructions,dutbus.io.size(),dutbus.io.empty()?0:dutbus.io.back().port);
    throw std::runtime_error("boot trace exceeded cycle limit");
}
} // namespace

int main(int argc,char **argv) {
    try {
        require(argc==3 || argc==5,"supply locked system/VGA ROMs, optionally disk and KERNEL.SYS verification paths");
        std::ifstream stream(argv[1],std::ios::binary);
        Bytes rom{std::istreambuf_iterator<char>(stream),{}};
        require(rom.size()==65536,"invalid BIOS length");
        std::ifstream vga_stream(argv[2],std::ios::binary);
        Bytes vga{std::istreambuf_iterator<char>(vga_stream),{}};
        require(vga.size()==32768,"invalid VGA BIOS length");
        BusModel refbus;
        auto ref=make_oracle(refbus);
        if (argc==5) {
            std::ifstream disk_stream(argv[3],std::ios::binary);
            Bytes disk_image{std::istreambuf_iterator<char>(disk_stream),{}};
            std::ifstream kernel_stream(argv[4],std::ios::binary);
            Bytes kernel{std::istreambuf_iterator<char>(kernel_stream),{}};
            BootDisk disk(disk_image,kernel);
            Counts c=run(*ref,refbus,rom,Fixture::VgaPost,0,vga,nullptr,&disk);
            std::fprintf(stderr,"Disk boot after %u retirements at %08x, %u words, MBR %u PBR %u kernel %u relocated %u\n",
                         c.instructions,c.stop,disk.words,c.mbr_entry,c.pbr_entry,c.kernel_entry,c.relocated_entry);
            require(c.relocated_entry>c.kernel_entry && c.kernel_entry,
                    "CPU stopped before the FreeDOS kernel transferred control to its relocated copy");
            std::printf("{\"status\":\"pass\",\"retirements\":%u,\"next_physical\":\"%08x\","
                        "\"mbr_entry_retirement\":%u,\"pbr_entry_retirement\":%u,\"kernel_entry_retirement\":%u,\"relocated_kernel_retirement\":%u,\"disk_read_words\":%u,\"lbas\":[",
                        c.instructions,c.stop,c.mbr_entry,c.pbr_entry,c.kernel_entry,c.relocated_entry,disk.words);
            for (size_t i=0;i<disk.lbas.size();++i) std::printf("%s%u",i ? "," : "",disk.lbas[i]);
            std::puts("]}");
            return 0;
        }
        for (unsigned vector:{13u,12u}) {
            Bytes fault_rom(65536,0xf4);
            const Bytes jump={0xea,0,0,0,0xf0};
            std::copy(jump.begin(),jump.end(),fault_rom.begin()+0xfff0);
            Bytes fault_code={0xbc,0x00,0x09,0x3c,1}; // stack and known flags
            if (vector==12) fault_code.push_back(0x36); // SS instead of DS
            fault_code.insert(fault_code.end(),{0x81,0x3e,0xff,0xff,0x55,0xaa});
            std::copy(fault_code.begin(),fault_code.end(),fault_rom.begin());
            run(*ref,refbus,fault_rom,Fixture::LimitFault,vector);
        }
        run(*ref,refbus,reset_fixture({0xbc,0,0x70,0x66,0x68,0xff,0xfe,0xff,0xff,0x66,0x9d,
                0x66,0x9c,0xfa,0x66,0x9d,0x9c,0xfa,0x9d,0xf4}),Fixture::StackFlags);
        for (unsigned op : {0x9cu,0x9du}) for (bool wide : {false,true}) {
            Bytes code={0xbc,uint8_t(op==0x9c ? 1 : 0xff),uint8_t(op==0x9c ? 0 : 0xff)};
            if (wide) code.push_back(0x66);
            code.push_back(op);
            run(*ref,refbus,reset_fixture(code),Fixture::LimitFault,12);
        }
        unsigned near_taken=0, near_faults=0, near_unsupported=0;
        auto check_near=[&](NearCase test,unsigned vector=0) {
            const auto image=near_fixture(test);
            try {
                run(*ref,refbus,image,Fixture::NearTransfers,vector,{},&test);
            } catch (...) {
                std::fprintf(stderr,"FF /%u width=%u mod=%u rm=%u segment=%02x at %04x target %08x outcome %u\n",
                             test.call ? 2 : 4,test.width,test.mod,test.rm,test.segment,test.ip,test.target,unsigned(test.outcome));
                throw;
            }
            if (test.outcome==NearOutcome::Taken) ++near_taken;
            else if (test.outcome==NearOutcome::AddressOverride) ++near_unsupported;
            else ++near_faults;
        };
        for (unsigned width : {2u,4u}) for (bool call : {false,true}) {
            NearCase t;
            t.width=width; t.call=call;
            for (t.rm=0;t.rm<8;++t.rm) check_near(t);
            for (t.mod=0;t.mod<3;++t.mod) for (t.rm=0;t.rm<8;++t.rm)
                for (uint8_t seg : {0,0x26,0x2e,0x36,0x3e,0x64,0x65}) {
                    t.segment=seg; check_near(t);
                }
            // 67h is an address-size override even with a 16-bit operand.
            // Its mod=00,r/m=6 addresses [ESI] and consumes no disp16.
            t.segment=0x2e; t.rm=6; t.outcome=NearOutcome::AddressOverride;
            for (unsigned mod : {0u,3u}) { t.mod=mod; check_near(t); }
            t.mod=0; t.outcome=NearOutcome::SourceLimit;
            for (uint8_t seg : {0x3e,0x36}) {
                t.segment=seg; check_near(t,seg==0x36 ? 12 : 13);
                if (call) { t.stack|=1; check_near(t,seg==0x36 ? 12 : 13); t.stack&=~1u; }
            }
            t.segment=0x36;
            if (call) {
                // Resolve the target before the push overwrites that same word.
                t.outcome=NearOutcome::Taken; t.alias_stack=true; check_near(t); t.alias_stack=false;
            }
            for (unsigned mod : {0u,3u}) {
                t.mod=mod; t.rm=mod==3 ? 0 : 6;
                if (call) {
                    t.outcome=NearOutcome::StackLimit; check_near(t,12);
                    if (width==4) { t.target=0x10001; check_near(t,12); t.target=0x680; }
                }
                if (width==4) {
                    t.outcome=NearOutcome::TargetLimit; check_near(t,13);
                }
            }
            t.mod=3; t.rm=0; t.segment=0; t.end_of_cs=true; t.outcome=NearOutcome::Taken;
            check_near(t);
        }
        Counts loads=run(*ref,refbus,lods_fixture(),Fixture::Lods);
        unsigned lods_faults=0;
        for (uint8_t seg : {0,0x26,0x2e,0x36,0x3e,0x64,0x65}) for (bool wide : {false,true}) {
            for (unsigned offset=wide ? 0xfffd : 0xffff; offset<=0xffff; ++offset) {
                Bytes code={0xbc,0,0x70,0x3c,1,0xfd};
                mov32(code,REG_ESI,0xabcd0000|offset); mov32(code,REG_EAX,0x9a76fc3d);
                if (seg) code.push_back(seg);
                if (wide) code.push_back(0x66);
                code.push_back(0xad);
                run(*ref,refbus,reset_fixture(code),Fixture::LimitFault,seg==0x36 ? 12 : 13);
                ++lods_faults;
            }
        }
        for (uint8_t pref : {0xf2,0xf3,0x67}) for (uint8_t count : {0,3}) {
            Bytes code={0xbe,0,0x80,0xb9,count,0,pref,0xad};
            run(*ref,refbus,reset_fixture(code),Fixture::UnsupportedLods);
        }
        // 16-bit protected-mode LODS is a supported form, so it is not among
        // these cases. No lockstep group yet checks it against Bochs.
        Counts port_io=run(*ref,refbus,port_io_fixture(),Fixture::PortIo);
        run(*ref,refbus,reset_fixture({0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0xef}),Fixture::UnsupportedIo);
        for (uint8_t string_op : {0x6c,0x6d,0x6e,0x6f}) {
            run(*ref,refbus,reset_fixture({0x67,0xf3,string_op}),Fixture::UnsupportedIo);
            run(*ref,refbus,reset_fixture({0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,string_op}),Fixture::UnsupportedIo);
        }
        unsigned cl_shifts=run(*ref,refbus,shift_cl_fixture(),Fixture::ShiftCl).cl_shifts;
        unsigned incdec_regs=run(*ref,refbus,incdec_fixture(0,true),Fixture::IncDecReg).incdec;
        unsigned incdec_memory=0, incdec_faults=0;
        for (uint8_t seg : {0,0x26,0x2e,0x36,0x3e,0x64,0x65}) {
            incdec_memory+=run(*ref,refbus,incdec_fixture(seg,false),Fixture::IncDecMem).incdec;
            for (bool wide : {false,true}) for (unsigned fn : {0,1}) {
                Bytes code={0xbc,0,0x70,0xbd,0xff,0xff,0xbe,0,0,0x3c,1}; // BP+SI=FFFF, CF=1
                if (seg) code.push_back(seg);
                if (wide) code.push_back(0x66);
                code.insert(code.end(),{0xff,uint8_t((fn<<3)|2)});
                run(*ref,refbus,reset_fixture(code),Fixture::LimitFault,(!seg || seg==0x36) ? 12 : 13);
                ++incdec_faults;
            }
        }
        unsigned selector_stores=0, selector_faults=0, selector_invalid=0;
        for (uint8_t prefix : {0,0x26,0x2e,0x36,0x3e,0x64,0x65}) {
            selector_stores+=run(*ref,refbus,selector_store_fixture(prefix),Fixture::SelectorStore).selector_stores;
            for (uint8_t field=0;field<6;++field) for (bool wide : {false,true}) {
                Bytes code={0xbc,0,0x70,0xbd,0xff,0xff,0xbe,0,0};
                if (prefix) code.push_back(prefix);
                if (wide) code.push_back(0x66);
                code.insert(code.end(),{0x8c,uint8_t(2|(field<<3))}); // [BP+SI] = FFFF
                run(*ref,refbus,reset_fixture(code),Fixture::LimitFault,!prefix || prefix==0x36 ? 12 : 13);
                ++selector_faults;
            }
        }
        for (uint8_t field : {6,7}) for (bool wide : {false,true}) for (uint8_t rm : {0xc0,6}) {
            Bytes code={0xbc,0,0x70,0xb0,0,0x3c,1};
            if (wide) code.push_back(0x66);
            code.insert(code.end(),{0x8c,uint8_t(rm|(field<<3)),0xff,0xff});
            run(*ref,refbus,reset_fixture(code),Fixture::SelectorInvalid);
            ++selector_invalid;
        }
        unsigned memory_moves=0;
        for (uint8_t segment : {0,0x26,0x2e,0x36,0x3e,0x64,0x65})
            memory_moves+=run(*ref,refbus,memory_mov_fixture(segment),Fixture::MemoryMov).memory_moves;
        unsigned mov_faults=0;
        for (unsigned size : {2u,4u}) for (unsigned op : {0x89,0x8b,0xc7,0xa1,0xa3}) {
            for (unsigned segment : {0,0x26,0x2e,0x36,0x3e,0x64,0x65}) {
                Bytes code={0xbc,0,0x70,0xbd,0xff,0xff,0xbe,0,0}; // BP+SI = FFFF
                if (segment) code.push_back(segment);
                if (size==4) code.push_back(0x66);
                code.push_back(op);
                if (op==0xa1 || op==0xa3) append32(code,0xffff,2);
                else code.push_back(0x02);
                if (op==0xc7) append32(code,0x12345678,size);
                // BP defaults to SS. Accumulator moffs defaults to DS.
                const bool ss=segment==0x36 || (!segment && op!=0xa1 && op!=0xa3);
                run(*ref,refbus,reset_fixture(code),Fixture::LimitFault,ss ? 12 : 13);
                ++mov_faults;
            }
        }
        for (uint8_t sp:{1,3,5}) {
            run(*ref,refbus,reset_fixture({0xbc,sp,0,0xcd,0x10}),Fixture::IntFault);
            run(*ref,refbus,reset_fixture({0xbc,uint8_t(0x100-sp),0xff,0xcf}),Fixture::IretFault,12);
        }
        run(*ref,refbus,reset_fixture({0xbc,0x9e,0,0xcd,0x26}),Fixture::VectorOverlap);
        for (unsigned size:{2u,4u}) {
            // Force late #SS in the reserved SP slot. No earlier POPA result
            // can be visible after DI, SI and BP have successfully read.
            Bytes code;
            for (unsigned reg:{5u,6u,7u}) mov32(code,reg,0x84a55a00+reg);
            code.insert(code.end(),{0xbc,uint8_t(size==2 ? 0xf9 : 0xf3),0xff});
            if (size==4) code.push_back(0x66);
            code.push_back(0x61);
            run(*ref,refbus,reset_fixture(code),Fixture::PopAllFault,12);
            code.clear();
            for (unsigned reg=0;reg<3;++reg) mov32(code,reg,0x9218abc0+reg);
            mov32(code,4,size==2 ? 0x87540007 : 0x8754000e);
            if (size==4) code.push_back(0x66);
            code.push_back(0x60);
            run(*ref,refbus,reset_fixture(code),Fixture::PushAllFault);
        }
        // A data access crosses 1 MiB in the address adder with A20 masked.
        // The fixture first writes the low physical byte while DS is zero.
        run(*ref,refbus,reset_fixture({0xc6,0x06,0x00,0x05,0x7f,0xb0,0xdd,0xe6,0x64,
            0xb8,0xff,0xff,0x8e,0xd8,0x66,0xb8,0x07,0x56,0x34,0x12,0x02,0x06,0x10,0x05}),Fixture::MaskedA20);
        // The final word/dword crosses the segment limit. Neither the register
        // destination nor flags can commit, including a BP-derived SS address.
        for (unsigned vector:{12u,13u}) {
            Bytes code={0xbd,0xff,0xff,0x66,0xb8,0x71,0x86,0xa2,0xf9,0x3c,1};
            if (vector==12) code.insert(code.end(),{0x66,0x1b,0x46,0}); // SBB EAX,[BP]
            else code.insert(code.end(),{0x03,0x06,0xff,0xff}); // ADD AX,[FFFF]
            run(*ref,refbus,reset_fixture(code),Fixture::LimitFault,vector);
        }
        for (unsigned vector:{12u,13u}) {
            // The pointer offset is readable at FFFD. Its separate selector
            // read at FFFF raises #SS for BP or #GP for the DS absolute form.
            Bytes code={0xbc,0,0x09,0xbd,0xfd,0xff};
            if (vector==12) code.insert(code.end(),{0xff,0x5e,0});
            else code.insert(code.end(),{0xff,0x1e,0xfd,0xff});
            run(*ref,refbus,reset_fixture(code),Fixture::FarFault,vector);
        }
        run(*ref,refbus,reset_fixture({0xbc,0xfd,0xff,0xcb}),Fixture::FarFault,12);
        run(*ref,refbus,reset_fixture({0xbc,2,0,0x66,0x6a,0x80}),Fixture::FarFault,12);
        // A far call with SP=3 writes its old CS at offset 1, then its
        // return-IP push would straddle offset FFFF. It cannot deliver #SS.
        run(*ref,refbus,reset_fixture({0xbc,3,0,0x9a,0x10,0,0,0xf1}),Fixture::IntFault);
        Counts far=run(*ref,refbus,far_transfer_fixture(),Fixture::FarTransfers);
        Counts stack=run(*ref,refbus,register_stack_fixture(),Fixture::AllRegisters);
        Counts nested=run(*ref,refbus,interrupt_fixture(),Fixture::NestedInterrupts);
        Counts firmware=run(*ref,refbus,rom,Fixture::Post);
        Counts video_memory=run(*ref,refbus,video_memory_fixture(),Fixture::VgaMemory,0,vga);
        Counts optionrom=run(*ref,refbus,rom,Fixture::VgaPost,0,vga);
        Counts pm=run(*ref,refbus,protected_fixture(),Fixture::Protected);
        std::printf("{\"status\":\"pass\",\"selector_stores\":%u,\"selector_limit_faults\":%u,\"invalid_selectors\":%u,\"near_indirect_taken\":%u,\"near_indirect_faults\":%u,\"near_address_override_stops\":%u,\"firmware_retirements\":%u,\"firmware_ddr_write_beats\":%u,"
                    "\"firmware_next_physical\":\"%08x\",\"firmware_software_interrupts\":%u,\"firmware_irets\":%u,"
                    "\"vga_post_retirements\":%u,\"vga_post_next_physical\":\"%08x\","
                    "\"vga_text_readback_bytes\":%u,\"vga_write_bytes\":%u,\"vga_read_bytes\":%u,\"vga_instructions\":%u,\"far_calls\":%u,\"far_returns\":%u,\"immediate_push_forms\":%u,\"far_stack_limit_cases\":5,\"stack_flag_forms\":4,\"stack_flag_limit_cases\":4,"
                    "\"nested_interrupts\":%u,\"nested_irets\":%u,\"stack_limit_cases\":6,\"ivt_overlap_cases\":1,"
                    "\"incdec_register_cases\":%u,\"incdec_memory_cases\":%u,\"incdec_limit_cases\":%u,\"memory_mov_forms\":%u,\"memory_mov_limit_cases\":%u,\"mode_entry_retirements\":%u,\"fixture_multiplies\":%u,\"memory_comparisons\":%u,\"register_memory_alu\":%u,"
                    "\"vga_post_lods\":%u,\"lods_forms\":%u,\"lods_limit_faults\":%u,\"port_io_instructions\":%u,\"port_io_device_cycles\":%u,\"cl_register_shifts\":%u,\"pusha_forms\":%u,\"popa_forms\":%u,\"all_register_stack_faults\":4,\"segment_faults\":4,\"masked_alu_cases\":1,\"vga_checksum_bytes\":%u,\"flat_pairs\":%u}\n",
                    selector_stores,selector_faults,selector_invalid,near_taken,near_faults,near_unsupported,firmware.instructions,firmware.stores,firmware.stop,firmware.interrupts,firmware.irets,
                    optionrom.instructions,optionrom.stop,video_memory.vga_read_bytes,optionrom.vga_write_bytes,optionrom.vga_read_bytes,optionrom.vga_ops,far.far_calls,far.far_returns,far.immediate_pushes,
                    nested.interrupts,nested.irets,
                    incdec_regs,incdec_memory,incdec_faults,memory_moves,mov_faults,pm.instructions,pm.multiplies,pm.memory_compares,pm.memory_alu,optionrom.lods,loads.lods,lods_faults,port_io.port_ops,port_io.device_cycles,cl_shifts,stack.push_all,stack.pop_all,optionrom.checksum_bytes,pm.pairs);
    } catch (const std::exception &error) {
        std::fprintf(stderr,"FAIL: %s\n",error.what()); return 1;
    }
}
