// Step the stock pre-MMX Pentium reference once for EACH reported retire PC,
// including U inside a pair. Check all architectural registers at each group
// boundary, the defined EFLAGS and the bytes written through the memory port.
#include "uv_sim.h"
#include "i386_oracle.h"

namespace {
using namespace fes_i386;
constexpr uint32_t data_start = 0x30000;

class BusModel final : public Bus {
public:
    PageMemory ram{256 * 1024};
    uint8_t *page(uint32_t address, bool) override {
        return address < ram.size() ? ram.data() + (address & ~4095u) : nullptr;
    }
    void read(uint32_t address, unsigned n, uint8_t *data) override {
        check(uint64_t(address)+n<=ram.size(), "unmapped oracle read");
        std::copy_n(ram.data()+address,n,data);
    }
    void write(uint32_t address, unsigned n, const uint8_t *data) override {
        check(uint64_t(address)+n<=ram.size(), "unmapped oracle write");
        std::copy_n(data,n,ram.data()+address);
    }
    uint32_t in(uint16_t, unsigned) override { throw std::runtime_error("unexpected I/O"); }
    void out(uint16_t, unsigned, uint32_t) override { throw std::runtime_error("unexpected I/O"); }
    uint8_t interrupt_acknowledge() override { throw std::runtime_error("unexpected interrupt"); }
};

State flat() {
    State state;
    state.cr0 = 0x11;
    for (auto &segment : state.seg)
        segment = {16, 0, 0xffffffff, 0xc093, true};
    state.seg[SEG_CS] = {8,0,0xffffffff,0xc09b,true};
    return state;
}

void prepare(Oracle &ref, BusModel &bus, const Bytes &code) {
    std::memset(bus.ram.data(), 0, bus.ram.size());
    std::copy(code.begin(),code.end(),bus.ram.data());
    ref.reset();
    ref.set_a20(true);
    ref.set_state(flat());
    ref.invalidate(0,bus.ram.size());
}

// CPUID calibration is executed by the independent oracle before it is used.
void calibrate(Oracle &ref, BusModel &bus) {
    prepare(ref,bus,{0xb8,1,0,0,0,0x0f,0xa2});
    check(ref.step().retired && ref.step().retired, "reference CPUID");
    const State s=ref.get_state();
    check(ref.name()=="bochs-level5-pentium" && ((s.gpr[REG_EAX]>>8)&15)==5 &&
          !(s.gpr[REG_EDX] & (1u<<23)), "reference CPUID family/MMX identity");
}

Bytes program() {
    Bytes code;
    std::mt19937 engine(0x50353130);
    auto rng = [&]() { return uint32_t(engine()); };
    for (unsigned i=0;i<4000;++i) {
        const unsigned src=rng()%8, dst=rng()%8, group=rng()%8;
        const uint32_t address=data_start + rng()%120;
        auto emit=[&](std::initializer_list<unsigned> bytes) {
            for (unsigned b : bytes) code.push_back(uint8_t(b));
        };
        switch (rng()%13) {
        case 0: emit({0xb8+dst}); append32(code,rng()); break;
        case 1: emit({0xb0+dst,rng()%256}); break;
        case 2: emit({1+(group<<3),0xc0|(src<<3)|dst}); break;
        case 3: emit({0x83,0xc0|(group<<3)|dst,rng()%256}); break;
        case 4: emit({0x89,0xc0|(src<<3)|dst}); break;
        case 5: emit({0x88,0xc0|(src<<3)|dst}); break;
        case 6: emit({0x40+(rng()%16)}); break;
        case 7: emit({0x8a,0x05|(dst<<3)}); append32(code,address); break;
        case 8: emit({0x89,0x05|(src<<3)}); append32(code,address); break;
        case 9: emit({3+(group<<3),0x05|(dst<<3)}); append32(code,address); break;
        case 10: emit({0xc1,0xc0|(std::array<unsigned,4>{1,4,5,7}[group%4]<<3)|dst,rng()%39}); break;
        case 11:
            // Branch skips a one-byte INC. Future instruction bytes remain valid
            // in both directions and the flagged dependency can issue as U/V.
            emit({0x39,0xc0|(src<<3)|dst,0x70+(rng()%16),1,0x40+src});
            break;
        default: emit({0x85,0xc0|(src<<3)|dst}); break;
        }
    }
    for (uint8_t count : {0,1,16,31,32,33,255}) {
        code.push_back(0xb8);
        append32(code,0x810017f3);
        // Quake's C1 C8 10 and adjacent carry consumption in V.
        code.insert(code.end(),{0xc1,0xc8,count,0x0f,0x92,0xc3});
    }
    code.insert(code.end(),{0xd1,0xc8,0x0f,0x90,0xc7}); // Single-bit ROR, then SETO BH.
    code.push_back(0xf4);
    return code;
}

struct Counts { unsigned steps=0, pairs=0; };

Bytes nested_calls() {
    Bytes code{0xeb,0}; // Jump over the two callees at startup.
    auto call = [&](unsigned target) {
        code.push_back(0xe8);
        append32(code,target - uint32_t(code.size()+4));
    };
    const unsigned inner=code.size();
    code.insert(code.end(),{0x50,0x59,0x6a,0x80,0x5b,0xc3}); // EAX -> ECX, -128 -> EBX, RET
    const unsigned outer=code.size();
    code.insert(code.end(),{0x55,0x89,0xe5}); // PUSH EBP; MOV EBP,ESP
    call(inner);
    code.insert(code.end(),{0x5d,0xc2,8,0}); // restore EBP, RET 8
    code[1]=uint8_t(code.size()-2);
    code.push_back(0xbc); append32(code,data_start+113); // exercise unaligned stack words
    code.push_back(0xb8); append32(code,0xf0a539c2);
    code.insert(code.end(),{0x54,0x5a,0x52,0x5c}); // PUSH ESP, POP EDX, PUSH EDX, POP ESP
    code.insert(code.end(),{0x6a,0xff,0x68}); append32(code,0x89abcdef);
    call(outer);
    code.push_back(0xf4);
    return code;
}

Bytes byte_flags() {
    Bytes code;
    for (unsigned rm=0; rm<8; ++rm) { // AL .. BH
        for (unsigned group=0; group<8; ++group) {
            for (unsigned byte : {0u,0x7fu,0x80u,0xffu}) {
                code.insert(code.end(),{0xb4,0xd5,0x9e}); // SAHF also sets carry-in for ADC/SBB
                code.push_back(0xb0+rm); code.push_back(byte);
                code.push_back(0x80); code.push_back(0xc0|(group<<3)|rm); code.push_back(1);
            }
        }
    }
    for (unsigned group=0; group<8; ++group) {
        for (unsigned reg=0; reg<8; ++reg) {
            for (unsigned form : {0u,2u,4u}) {
                code.insert(code.end(),{0xb4,0xd5,0x9e}); // known carry and condition flags
                code.insert(code.end(),{uint8_t(0xb0+reg),0x80});
                code.push_back(uint8_t((group<<3)|form));
                code.push_back(form==4 ? 0x7f : uint8_t(0xe8|reg)); // AH/CH aliases included
            }
        }
    }
    for (unsigned reg=0; reg<8; ++reg) {
        code.insert(code.end(),{uint8_t(0xb0+reg),0x81});
        for (uint8_t op : {0xb6,0xb7,0xbe,0xbf}) {
            code.insert(code.end(),{0x0f,op,uint8_t(0xc0|(reg<<3)|((reg+4)&7))});
            code.insert(code.end(),{0x0f,op,uint8_t((reg<<3)|5)});
            append32(code,data_start+3);
        }
    }
    // A word extension via [EBX+EDI*2+disp8] and a byte TEST.
    code.push_back(0xbb); append32(code,data_start);
    code.push_back(0xbf); append32(code,2);
    code.insert(code.end(),{0x0f,0xbf,0x54,0x7b,0xff,0x84,0xe4,0xa8,0x80});
    // An unaligned byte is surrounded by nonzero bytes in both fixtures.
    code.insert(code.end(),{0xf6,0x05}); append32(code,data_start+5); code.push_back(0x80);
    code.insert(code.end(),{0x80,0x3d}); append32(code,data_start+5); code.push_back(0xb8);
    code.insert(code.end(),{0x9f,0x9e,0xf4}); // LAHF, SAHF
    return code;
}

Bytes word_flags() {
    Bytes code;
    for (unsigned reg=0; reg<8; ++reg) {
        code.push_back(uint8_t(0xb8+reg)); append32(code,0xbeef1234u+reg);
        for (unsigned group=0; group<8; ++group) {
            for (unsigned word : {0u,0x7fffu,0x8000u,0xffffu}) {
                code.insert(code.end(),{0xb4,0xd5,0x9e}); // known carry-in
                code.insert(code.end(),{0x66,uint8_t(0xb8+reg),uint8_t(word),uint8_t(word>>8)});
                code.insert(code.end(),{0x66,0x81,uint8_t(0xc0|(group<<3)|reg),1,0});
                code.insert(code.end(),{0x66,0x83,uint8_t(0xc0|(group<<3)|reg),0xff});
            }
        }
        code.insert(code.end(),{0x66,uint8_t(0x40+reg),0x66,uint8_t(0x48+reg)});
    }
    // Unaligned word stores preserve the neighboring bytes, and source
    // extension obeys the narrower destination without losing its upper half.
    code.insert(code.end(),{0x66,0xc7,0x05}); append32(code,data_start+3);
    code.insert(code.end(),{0x5a,0x80,0x66,0x8b,0x15}); append32(code,data_start+3);
    code.insert(code.end(),{0x66,0x89,0x15}); append32(code,data_start+7);
    code.insert(code.end(),{0x66,0x83,0x3d}); append32(code,data_start+7);
    code.insert(code.end(),{0xff,0x66,0x0f,0xbe,0x15}); append32(code,data_start+4);
    code.insert(code.end(),{0x66,0x0f,0xb6,0xc4,0x66,0xa9,0x80,0xff,0xf4});
    return code;
}

Bytes condition_bytes() {
    Bytes code;
    for (unsigned initial : {0u,0x7fffffffu,0x80000000u,0xfffffffeu,0xffffffffu}) {
        code.push_back(0xb8);
        append32(code,initial);
        code.insert(code.end(),{0x83,0xc0,1});
        for (unsigned condition=0; condition<16; ++condition)
            for (unsigned slot=0; slot<8; ++slot) {
                if (slot&1) code.push_back(0x66);
                code.insert(code.end(),{0x0f,uint8_t(0x90|condition),uint8_t(0xc0|slot)});
            }
    }
    code.push_back(0xf4);
    return code;
}

// Byte and dword read-modify-write forms in every address shape, between loads,
// stores and register work that may pair behind them. Some addresses repeat
// so that a read follows the store before it.
Bytes memory_alu() {
    Bytes code;
    std::mt19937 engine(0x524d5735);
    auto rng = [&]() { return uint32_t(engine()); };
    code.push_back(0xbb); append32(code,data_start);                  // EBX=data
    code.push_back(0xbe); append32(code,4);                           // ESI=4
    uint32_t last=data_start;
    for (unsigned i=0;i<3000;++i) {
        const unsigned src=rng()%8, group=rng()%8, form=rng()%3;
        const uint32_t address=rng()%4==0 ? last : data_start + rng()%120;
        last=address;
        // r/m: disp32, [EBX+disp8], or [EBX+ESI*2+disp8] by SIB; EBX, ESP and ESI stay fixed.
        const unsigned reg=src==3 || src==4 || src==6 ? 0 : src;
        auto modrm=[&](unsigned field) {
            const unsigned offset=address-data_start;
            if (form==0) { code.push_back(uint8_t(0x05|(field<<3))); append32(code,address); }
            else if (form==1) code.insert(code.end(),{uint8_t(0x43|(field<<3)),uint8_t(offset)});
            else code.insert(code.end(),{uint8_t(0x44|(field<<3)),0x73,uint8_t(offset-8)});
        };
        const bool word=rng()%4==0;
        switch (rng()%9) {
        case 0: code.push_back(uint8_t((group<<3)|1)); modrm(reg); break;
        case 1: code.push_back(uint8_t(group<<3)); modrm(reg); break;
        case 2: code.push_back(0x83); modrm(group); code.push_back(uint8_t(rng())); break;
        case 3: code.push_back(0x80); modrm(group); code.push_back(uint8_t(rng())); break;
        case 4: code.push_back(0x81); modrm(group); append32(code,rng()); break;
        case 5: code.push_back(rng()%2 ? 0xff : 0xfe); modrm(rng()%2); break;
        case 6: if (word) code.push_back(0x66); code.push_back(0x8b); modrm(reg); break; // load
        case 7: if (word) code.push_back(0x66); code.push_back(0x89); modrm(reg); break; // store
        default: code.push_back(uint8_t(0x40+(rng()%2 ? 0 : 8)+(reg==0 ? 1 : reg))); break; // INC/DEC r
        }
    }
    code.push_back(0xf4);
    return code;
}

// PUSH m in every address shape, ESP-relative ones included, balanced by
// POPs and mixed with loads, stores, read-modify-writes and register work.
Bytes push_memory() {
    Bytes code;
    std::mt19937 engine(0x50534d31);
    auto rng = [&]() { return uint32_t(engine()); };
    code.push_back(0xbb); append32(code,data_start);                  // EBX=data
    code.push_back(0xbe); append32(code,4);                           // ESI=4
    code.push_back(0xbc); append32(code,data_start+0x400);            // ESP above the data
    unsigned depth=0;
    for (unsigned i=0;i<2000;++i) {
        const unsigned offset=rng()%120, kind=rng()%8, reg=std::array<unsigned,5>{0,1,2,5,7}[rng()%5];
        if ((kind<3 || depth==0) && depth<48) {
            code.push_back(0xff);
            switch (rng()%4) {
            case 0: code.push_back(0x35); append32(code,data_start+offset); break;          // disp32
            case 1: code.insert(code.end(),{0x73,uint8_t(offset)}); break;                   // [EBX+disp8]
            case 2: code.insert(code.end(),{0x74,0x73,uint8_t(offset-8)}); break;            // [EBX+ESI*2+disp8]
            default: code.insert(code.end(),{0x74,0x24,uint8_t(4*(rng()%std::min(depth+1,31u)))}); break; // [ESP+disp8]
            }
            ++depth;
        } else if (kind<5) {
            code.push_back(uint8_t(0x58+reg));                        // POP
            --depth;
        } else if (kind==5) code.insert(code.end(),{0x8b,uint8_t(0x43|(reg<<3)),uint8_t(offset)});   // MOV r,[EBX+d8]
        else if (kind==6) code.insert(code.end(),{0x89,uint8_t(0x43|(reg<<3)),uint8_t(offset)});     // MOV [EBX+d8],r
        else code.insert(code.end(),{0x83,0x43,uint8_t(offset),uint8_t(rng())});                     // ADD [EBX+d8],imm8
    }
    while (depth--) code.push_back(0x58);
    code.push_back(0xf4);
    return code;
}

Bytes unary_registers() {
    Bytes code;
    for (unsigned width : {8u,16u,32u}) {
        for (unsigned reg=0; reg<8; ++reg) {
            for (unsigned operation : {0u,1u,2u,3u}) {
                for (uint32_t operand : {0u,1u,0x80000000u,0x00008000u,0x00008080u,0xffffffffu}) {
                    code.insert(code.end(),{0xb4,0xd5,0x9e});
                    code.push_back(uint8_t(0xb8+(width==8 ? reg&3 : reg)));
                    append32(code,operand);
                    if (width==16) code.push_back(0x66);
                    code.push_back((operation<2 ? 0xfe : 0xf6)+(width!=8));
                    code.push_back(uint8_t(0xc0|(operation<<3)|reg));
                }
            }
        }
    }
    code.insert(code.end(),{0xf7,0x05}); append32(code,data_start+3);
    append32(code,0x80000001);
    for (uint32_t operand : {0u,0x00000080u,0x00008000u,0x80007f7fu,0xffffffffu}) {
        for (uint8_t opcode : {0x98,0x99}) {
            for (bool word : {false,true}) {
                code.insert(code.end(),{0xb4,0xd5,0x9e,0xb8});
                append32(code,operand);
                code.push_back(0xba);
                append32(code,0x12345678);
                if (word) code.push_back(0x66);
                code.insert(code.end(),{opcode,0x89,0xc3,0x89,0xd1});
            }
        }
    }
    code.push_back(0xf4);
    return code;
}

// Logical x86 instructions leave AF undefined. Shift OF is undefined for
// nonunit counts. A zero shift retains the prior mask, as do MOV and branches.
uint32_t next_flags_mask(const Bytes &code, uint32_t ip, uint32_t mask) {
    if (code.at(ip)==0x66) ++ip;
    const unsigned op=code.at(ip);
    if (op==0xc1 || op==0xd1) {
        const unsigned count=op==0xc1 ? code.at(ip+2)&31 : 1;
        if (count==0) return mask;
        if (((code.at(ip+1)>>3)&7)==1)
            return count==1 ? mask|0x801 : (mask&~0x800u)|1;
        return count==1 ? 0x8c7 : 0xc7;
    }
    if (op==0x9e) return (mask & 0x800) | 0xd7;
    if (op==0xfc || op==0xfd) return mask | 0x400;
    if (op==0xfe || op==0xff) {
        const auto group=(code.at(ip+1)>>3)&7;
        if (group<2) return (mask&1) | 0x8d6;
        return mask;
    }
    if (op==0xf6 || op==0xf7) {
        const auto group=(code.at(ip+1)>>3)&7;
        if (group==0) return 0x8c7;
        if (group==3) return 0x8d7;
        return mask;
    }
    if (op==0x80 || op==0x81 || op==0x83 || op==0x84 || op==0x85 || op==0xa8 || op==0xa9 ||
        (op<0x40 && (op&7)<6)) {
        unsigned group=op==0x80 || op==0x81 || op==0x83 ? ((code.at(ip+1)>>3)&7) : ((op>>3)&7);
        return op==0x84 || op==0x85 || op==0xa8 || op==0xa9 || group==1 || group==4 || group==6 ? 0x8c7 : 0x8d7;
    }
    if (op>=0x40 && op<=0x4f) return (mask & 1) | 0x8d6;
    return mask;
}

Counts with_model(Oracle &ref, BusModel &bus, const Bytes &code, bool pair) {
    prepare(ref,bus,code);
    Machine m(code,pair);
    m.early_answers=Machine::EarlyRandom;
    for (unsigned i=0;i<128;++i)
        bus.ram[data_start+i]=m.mem[data_start+i]=uint8_t(i*37);
    uint32_t mask=0x8d7;
    Counts counts;
    while (m.cpu.pc!=code.size()-1) {
        check(counts.steps<20000, "execution failed to reach sentinel");
        m.step();
        check(m.cpu.retire_count>0 && m.cpu.retire_count<=(pair?2:1), "unexpected retirement count");
        for (unsigned idx=0;idx<m.cpu.retire_count;++idx) {
            const uint32_t ip=idx?m.cpu.retire_pc1:m.cpu.retire_pc0;
            const StepResult step=ref.step();
            if (!step.retired || step.eip_before!=ip || !step.events.empty()) {
                std::fprintf(stderr,"reference at %x vs rtl %x opcode %02x events %zu\n",
                             step.eip_before,ip,code.at(ip),step.events.size());
                throw std::runtime_error("retirement diverged");
            }
            mask=next_flags_mask(code,ip,mask);
            ++counts.steps;
        }
        if (m.cpu.retire_count==2) ++counts.pairs;
        const State expected=ref.get_state();
        if (expected.eip!=m.cpu.pc || ((expected.eflags^m.cpu.eflags)&mask)) {
            std::fprintf(stderr,"group %u: PC %x/%x flags %x/%x mask %x\n",
                         counts.steps,expected.eip,m.cpu.pc,expected.eflags,m.cpu.eflags,mask);
            throw std::runtime_error("defined EFLAGS or EIP diverged");
        }
        for (unsigned reg=0;reg<8;++reg)
            check(m.reg(reg)==expected.gpr[reg],"GPR differs from level-5 Bochs");
        check(std::memcmp(bus.ram.data()+data_start,m.mem.data()+data_start,128)==0,
              "written bytes differ from level-5 Bochs");
    }
    return counts;
}
void paired_fault(Oracle &ref, BusModel &bus, bool second) {
    Bytes code{0xbc,0x00,0x00,0x02,0x00};  // MOV ESP,20000h
    if (second) code.push_back(0x41);      // INC ECX in U
    code.insert(code.end(), {0xa3,0x00,0x10,0,0}); // MOV [1000h],EAX
    if (!second) code.push_back(0x41);     // INC ECX in V
    code.push_back(0xf4);
    prepare(ref,bus,code);
    State state=flat();
    state.seg[SEG_DS] = {16,0,0x400,0x4093,true};
    state.gdtr = {0x5000,23};
    state.idtr = {0x6000,0x7ff};
    const uint8_t descriptors[] = {0xff,0xff,0,0,0,0x9b,0xcf,0,
                                   0xff,0xff,0,0,0,0x93,0xcf,0};
    std::copy_n(descriptors,16,bus.ram.data()+0x5008);
    const uint8_t handler[] = {0x00,0x80,8,0,0,0x8e,0x02,0}; // selector 8, offset 28000h
    std::copy_n(handler,8,bus.ram.data()+0x6000+13*8);
    ref.set_state(state);
    Machine m(code);
    m.step(5);
    check(ref.step().retired && m.cpu.pc==5,"stack initialized before protected-mode fault");
    m.step(16,true,true);
    if (second) {
        const auto first=ref.step();
        check(first.retired && first.eip_before==5 && m.cpu.retire_pc0==5, "precise older U retirement");
    }
    const auto fault=ref.step();
    check(!fault.retired && fault.events.size()==1 && fault.events[0].vector==13 &&
          fault.events[0].error_code==0 && m.cpu.stopped && m.cpu.stop_reason==2 &&
          fault.eip_before==m.cpu.pc && m.cpu.retire_count==unsigned(second), "fault at precise retirement boundary");
    const auto after=ref.get_state();
    uint32_t restart=0;
    std::memcpy(&restart,bus.ram.data()+after.gpr[REG_ESP]+4,4);
    check(after.eip==0x28000 && restart==m.cpu.pc && after.gpr[REG_ECX]==m.reg(1) &&
          m.writes==0 && fault.writes.size()==4, "protected-mode exception frame and skipped younger effects");
}
} // namespace

int main() {
    try {
        BusModel bus;
        std::unique_ptr<Oracle> oracle=make_oracle(bus);
        calibrate(*oracle,bus);
        paired_fault(*oracle,bus,false);
        paired_fault(*oracle,bus,true);
        const Bytes code=program();
        const Counts single=with_model(*oracle,bus,code,false);
        const Counts dual=with_model(*oracle,bus,code,true);
        check(!single.pairs && dual.pairs>500 && single.steps==dual.steps,"unexpected issue or retirement count");
        const auto calls=nested_calls();
        const auto stack_single=with_model(*oracle,bus,calls,false);
        const auto stack_dual=with_model(*oracle,bus,calls,true);
        check(stack_single.steps==stack_dual.steps,"stack control retirement count");
        const auto bytes=byte_flags();
        const auto byte_single=with_model(*oracle,bus,bytes,false);
        const auto byte_dual=with_model(*oracle,bus,bytes,true);
        check(byte_single.steps==byte_dual.steps,"byte operation retirement count");
        const auto words=word_flags();
        const auto word_single=with_model(*oracle,bus,words,false);
        const auto word_dual=with_model(*oracle,bus,words,true);
        check(word_single.steps==word_dual.steps,"word operation retirement count");
        const auto conditions=condition_bytes();
        const auto cc_single=with_model(*oracle,bus,conditions,false);
        const auto cc_dual=with_model(*oracle,bus,conditions,true);
        check(cc_single.steps==cc_dual.steps,"SETcc retirement count");
        const auto unary=unary_registers();
        const auto unary_single=with_model(*oracle,bus,unary,false);
        const auto unary_dual=with_model(*oracle,bus,unary,true);
        check(unary_single.steps==unary_dual.steps,"unary group retirement count");
        const auto rmw=memory_alu();
        const auto rmw_single=with_model(*oracle,bus,rmw,false);
        const auto rmw_dual=with_model(*oracle,bus,rmw,true);
        check(rmw_single.steps==rmw_dual.steps,"memory ALU retirement count");
        const auto pushes=push_memory();
        const auto push_single=with_model(*oracle,bus,pushes,false);
        const auto push_dual=with_model(*oracle,bus,pushes,true);
        check(push_single.steps==push_dual.steps,"PUSH m retirement count");
        std::printf("{\"status\":\"pass\",\"scalar_retirements\":%u,\"paired_retirements\":%u,"
                    "\"double_issue_groups\":%u,\"precise_fault_positions\":2,\"stack_path_retirements\":%u,"
                    "\"byte_flags_retirements\":%u,\"word_flags_retirements\":%u,\"condition_retirements\":%u,"
                    "\"unary_retirements\":%u,\"memory_alu_retirements\":%u,\"push_memory_retirements\":%u}\n",
                    single.steps,dual.steps,dual.pairs,stack_dual.steps,byte_dual.steps,word_dual.steps,cc_dual.steps,unary_dual.steps,rmw_dual.steps,push_dual.steps);
    } catch(const std::exception &error) {
        std::fprintf(stderr,"FAIL: %s\n",error.what());
        return 1;
    }
}
