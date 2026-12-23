#include "uv_sim.h"

static void issue_and_flags() {
    // mov eax,1 / mov ebx,2; add eax,ebx / inc edx; cmp eax,3 / jne bad
    Machine m({0xb8,1,0,0,0, 0xbb,2,0,0,0, 0x01,0xd8, 0x42,
               0x83,0xf8,3, 0x75,2, 0x90,0xf4,0xf4});
    m.step(4);
    check(m.cpu.pc == 0 && m.cpu.retire_count == 0, "truncated immediate");
    m.step();
    check(m.cpu.retire_count == 2 && m.reg(0)==1 && m.reg(3)==2, "independent integer writes");
    m.step();
    check(m.cpu.retire_count == 2 && m.reg(0)==3 && m.reg(2)==1, "ALU pair");
    m.step();
    check(m.cpu.retire_count==2 && m.cpu.pc==18 && (m.cpu.eflags & 0x40), "forward compare to branch");
    m.run();
    check(m.cpu.pc==19 && m.retired==std::vector<unsigned>({0,5,10,12,13,16,18}), "retirement order");

    Machine taken({0x31,0xc0, 0x0f,0x84,3,0,0,0, 0xb0,1,0xf4, 0xb0,2,0xf4});
    taken.run();
    check(taken.reg(0)==2 && taken.retired==std::vector<unsigned>({0,2,11}), "near taken Jcc");
    Machine prefix({0x0f,0x85,0,0,0,0,0x66,0xe5,0x80}); // Word IN uses the system sequencer.
    prefix.step(1);
    check(!prefix.cpu.stopped && prefix.cpu.pc==0, "incomplete extended opcode");
    prefix.run();
    check(prefix.cpu.pc==6, "prefix side exit");
    Machine divide({0xf7,0xf3,0xf4});
    divide.step(1);
    check(!divide.cpu.stopped && !divide.cpu.retire_count, "scalar divide needs the second opcode byte");
    divide.step(2);
    check(divide.cpu.stopped && divide.cpu.pc==0 && !divide.cpu.retire_count, "scalar divide lost its restart address");
    // 16-bit LEA must preserve the destination register's upper half, not its base's.
    Machine lea16({0xb8,0x00,0x00,0x34,0x12, 0xbb,0x10,0x00,0x78,0x56, 0x66,0x8d,0x03, 0xf4});
    lea16.run();
    check(lea16.reg(0)==0x12340010 && lea16.reg(3)==0x56780010, "word-sized LEA preserves destination upper half");
}

static void addressing_and_faults() {
    // EAX=0x12345678, EBX=100, ESI=2; [ebx+esi*4-1] is byte address 107.
    Bytes code{0xb8,0x78,0x56,0x34,0x12, 0xbb,100,0,0,0, 0xbe,2,0,0,0,
               0x89,0x44,0xb3,0xff, 0x41, 0x8b,0x54,0xb3,0xff,
               0x8d,0x7c,0xb3,0xff, 0x88,0x64,0xb3,0xff, 0x8a,0x2d,107,0,0,0,
               0xb0,0xaa,0x89,0xc2, 0xf4};
    Machine m(code);
    m.run();
    check(m.writes==2 && m.mem[107]==0x56 && m.mem[110]==0x12, "unaligned SIB and AH store");
    check(m.reg(0)==0x123456aa && m.reg(2)==0x123456aa, "byte write merge and alias interlock");
    check(m.reg(1)==0x5601 && m.reg(7)==107, "AH/CH aliases and LEA");
    m.cpu.ea_base_reg=3; m.cpu.ea_index_reg=6;
    m.cpu.scalar_read_a=0; m.cpu.scalar_read_b=7; m.cpu.eval();
    check(m.cpu.ea_base_data==100 && m.cpu.ea_index_data==2 &&
          m.cpu.scalar_a==0x123456aa && m.cpu.scalar_b==107, "independent scalar and EA reads from shared GPRs");

    Machine both({0x89,0x03,0x89,0x0b,0xf4});
    both.step();
    check(both.cpu.retire_count==1 && both.writes==1, "single memory operation per pair");
    both.step();
    check(both.cpu.retire_count==1 && both.writes==2, "second ordered memory op");
    Machine ustore({0x89,0x05,200,0,0,0, 0x41, 0xf4});
    ustore.step();
    check(ustore.mem_u==1 && ustore.writes==1, "U memory paired with V integer");
    Machine vstore({0x41,0x89,0x03,0xf4});
    vstore.step();
    check(vstore.mem_v==1 && vstore.writes==1, "V memory paired with U integer");

    Machine vf({0x40,0x89,0x0b,0xf4});
    vf.step(16,false);
    check(vf.cpu.mem_valid && vf.cpu.mem_write && vf.reg(0)==0 && !vf.cpu.retire_count, "pair held during wait");
    vf.step(16,true,true);
    check(vf.cpu.stop_reason==2 && vf.cpu.pc==1 && vf.reg(0)==1 && vf.writes==0 &&
          vf.cpu.retire_count==1 && vf.cpu.retire_pc0==0, "precise second-slot fault");
    vf.resume(1); vf.step();
    check(vf.writes==1 && vf.reg(0)==1, "retry V without replaying U");
    Machine uf({0x8b,0x03,0x41,0xf4});
    uf.step(16,true,true);
    check(uf.cpu.stop_reason==2 && uf.cpu.pc==0 && uf.cpu.retire_count==0 && uf.reg(1)==0,
          "U fault squashes pair");
    uf.resume(0); uf.mem[0]=42; uf.step();
    check(uf.reg(0)==42 && uf.reg(1)==1, "retry both on U fault");
    Machine canceled({0x89,0x03,0xf4});
    canceled.step(16,false);
    canceled.resume(2);
    check(canceled.writes==0, "redirect cancels pending store");
}

static void writable_instruction_bytes() {
    // Region 0..6 stores over V's opcode (7) or immediate (8).
    for (unsigned target : {7u, 8u}) {
        Machine m({0xc6,0x05,uint8_t(target),0,0,0,0x40, 0xb0,0xaa,0xf4});
        m.step();
        check(m.cpu.retire_count==1 && m.cpu.pc==7 && m.writes==1, "U store must suppress stale V");
        m.code[target]=m.mem[target]; // model refetched bytes after the physical write
        m.step();
        check(m.reg(0)==(target==7?1:0x40), "refetched replacement opcode/immediate");
    }
    Machine before({0xc7,0x05,7,0,0,0,0,0,0,0, 0x40,0xf4});
    before.step(); // address 7 starts in U and spans into V at address 10
    check(before.cpu.retire_count==1 && before.reg(0)==0, "wide write crosses into V");
    Machine after({0xc6,0x05,8,0,0,0,0xff, 0x40,0xf4});
    after.step();
    check(after.cpu.retire_count==2 && after.reg(0)==1, "nonoverlapping byte store allows V");
}

// A store reaches an instruction that has already left decode behind it.
// Every packet behind the store is dropped as it commits and decoded again
// from the bytes it wrote: also when the store is the first of a pair
// answered singly, which leaves execute before its packet does.
static void patched_packets_in_flight() {
    auto run=[](Machine& m) {
        m.overlap=true;
        unsigned seen=0;
        for (unsigned clock=0; clock<200 && !m.cpu.stopped; ++clock) {
            m.tick(16,true,false);
            // The bytes fetched after a store are those it wrote.
            if (m.writes!=seen) { seen=m.writes; std::copy(m.mem.begin(),m.mem.begin()+m.code.size(),m.code.begin()); }
        }
        check(m.cpu.stopped && m.cpu.stop_reason==1, "patched program did not reach its sentinel");
    };
    Machine one({0xc6,0x05,9,0,0,0,0x43,        // MOV byte [9],43h
                 0x90,0x90,0x41,0x40,0xf4});    // NOP; NOP; INC ECX, patched to INC EBX; INC EAX
    std::copy(one.code.begin(),one.code.end(),one.mem.begin());
    run(one);
    check(one.reg(3)==1 && one.reg(1)==0 && one.reg(0)==1 && one.cpu.pc==11, "a packet in flight ran the bytes a store replaced");
    for (auto answers : {Machine::PairAlways, Machine::PairNever}) {
        Machine two({0xc7,0x43,16,0x43,0x43,0x43,0x43,         // MOV dword [EBX+16],43434343h
                     0xc7,0x43,20,0x90,0x90,0x90,0x90,         // MOV dword [EBX+20],90909090h: what is there
                     0x90,0x90,0x41,0x41,0x41,0x41,            // NOP; NOP; INC ECX four times, patched to INC EBX
                     0x90,0x90,0x90,0x90,0xf4});
        std::copy(two.code.begin(),two.code.end(),two.mem.begin());
        two.pair_answers=answers;
        run(two);
        check(two.writes==2 && (answers==Machine::PairAlways ? two.both==1 : two.halves==1),
              "the patching stores did not pair as the case requires");
        check(two.reg(3)==4 && two.reg(1)==0 && two.cpu.pc==24, "packets in flight ran the bytes a paired store replaced");
    }
}

static void external_architecture() {
    Machine m({0x40,0xf4});
    m.cpu.scalar_gpr_we=1; m.cpu.scalar_gpr_addr=0; m.cpu.scalar_gpr_data=0x12345678;
    m.cpu.scalar_flags_we=1; m.cpu.scalar_flags_data=0x10203;
    m.step();
    check(m.cpu.pc==0 && m.cpu.retire_count==0 && m.reg(0)==0x12345678 && m.cpu.eflags==0x10203,
          "scalar write/flag port must hold the issue window");
    m.cpu.scalar_gpr_we=0; m.cpu.scalar_flags_we=0;
    m.step();
    check(m.cpu.retire_count==1 && m.reg(0)==0x12345679 && (m.cpu.eflags&0x201)==0x201,
          "integer execution must see external state, INC must preserve carry and IF");
    check(!(m.cpu.eflags&0x10000), "successful integer retirement did not clear the resume flag");
}

static void shifts_and_memory_alu() {
    Machine m({0xc7,0x05,17,0,0,0, 0xff,0xff,0xff,0xff, // MOV [17],-1
               0xb8,1,0,0,0, 0x03,0x05,17,0,0,0, // ADD EAX,[17], CF=1
               0x19,0xc9, // SBB ECX,ECX => -1
               0x13,0x05,17,0,0,0, // ADC EAX,[17] => 0, CF=1
               0x1b,0x15,17,0,0,0, // SBB EDX,[17] => 0, CF=1
               0xbb,0,0,0,0x80, 0xd1,0xeb, // SHR EBX,1
               0xc1,0xe3,1, 0xc1,0xfb,31, // SHL then SAR
               0x83,0x3d,17,0,0,0,0xff, // CMP [17],-1
               0x75,1, 0xf4,0x40});
    m.run();
    check(m.reg(0)==0 && m.reg(1)==0xffffffff && m.reg(2)==0, "memory ADC/SBB with carry");
    check(m.reg(3)==0xffffffff && (m.cpu.eflags & 0x40), "SHR/SHL/SAR, memory CMP");
    Machine zero({0x31,0xc0,0xc1,0xe0,32,0xf4});
    zero.run();
    check(zero.cpu.eflags==0x46,"zero shift count preserves flags");

    Machine immediate({0xb8,2,0,0,0, 0xc1,0xe8,0xa2, 0x74,1, 0xf4,0xf4}); // SHR EAX,0xa2 (masked to 2); JZ
    immediate.step(5);
    immediate.step(2);
    check(!immediate.cpu.retire_count && immediate.cpu.pc==5 && immediate.reg(0)==2,
          "C1 consumed a missing count byte");
    immediate.step();
    check(immediate.cpu.retire_count==2 && immediate.cpu.pc==11 && immediate.reg(0)==0,
          "C1 masked count, or the paired JZ lost the shift result");

    Machine implicit({0xb8,1,0,0,0, 0xd1,0xc8, 0x72,1, 0xf4,0xf4}); // ROR EAX,1; JC
    implicit.step(5);
    implicit.step();
    check(implicit.cpu.retire_count==2 && implicit.cpu.pc==10 && implicit.reg(0)==0x80000000,
          "D1 count depended on the following opcode, or the paired JC lost the rotate carry");

    for (const Bytes& code : {Bytes{0x66,0xc1,0xe0,3}, Bytes{0xc1,0x20,3}, Bytes{0xd3,0xe0}}) {
        Machine unsupported(code);
        unsupported.step();
        check(unsupported.cpu.stopped && unsupported.cpu.pc==0 && !unsupported.cpu.retire_count &&
              !unsupported.cpu.mem_valid && unsupported.cpu.eflags==2,
              "unsupported shift issued on the fast path");
    }
}

static void conditional_branch_pairs() {
    for (uint8_t branch : {0x7f,0x77,0x72,0x7c}) { // JG, JA, JB, JL
        Machine compare({0xb8,0,0,0,0x80, 0x83,0xf8,1, branch,1, 0xf4,0xf4});
        compare.step(5);
        compare.step();
        const bool taken = branch==0x77 || branch==0x7c; // 80000000h vs 1
        check(compare.cpu.retire_count==2 && compare.cpu.pc==10+unsigned(taken),
              "signed or unsigned compare branch lost the result or pair");
    }

    Machine parity({0x31,0xc0, 0x7a,1, 0xf4,0xf4}); // XOR EAX,EAX; JP
    parity.step();
    check(parity.cpu.retire_count==2 && parity.cpu.retire_pc1==2 && parity.cpu.pc==5 && (parity.cpu.eflags & 4),
          "paired JP did not branch on U's parity");

    Machine independent({0x40, 0x73,1, 0xf4,0xf4}); // INC EAX preserves CF; JNC
    independent.step();
    check(independent.cpu.retire_count==2 && independent.cpu.pc==4 && independent.reg(0)==1,
          "independent carry branch lost its pair");

    Machine load({0x83,0x38,0, 0x74,1, 0xf4,0xf4}); // CMP dword [EAX],0; JZ
    load.step(16,true,true);
    check(load.cpu.pc==0 && !load.cpu.retire_count && load.cpu.eflags==2 && load.cpu.stop_reason==2,
          "faulting memory compare committed its flags or branch");
    load.resume(0); load.step();
    check(load.cpu.retire_count==2 && load.cpu.pc==6 && (load.cpu.eflags & 0x40),
          "paired JZ did not use the successfully retried compare");
}

struct State {
    std::array<uint32_t,8> g{};
    uint32_t flags=2;
    uint32_t next=0;
};

static uint32_t alu(State& s, unsigned op, uint32_t a, uint32_t b) {
    const uint64_t c=(op==2 || op==3) ? (s.flags & 1) : 0;
    const bool subtract=op==3 || op==5 || op==7;
    bool carry=false, overflow=false, adjust=false;
    uint32_t value;
    if (op==1 || op==4 || op==6) {
        value=op==1 ? a|b : (op==4 ? a&b : a^b);
    } else {
        const uint64_t rhs=uint64_t(b)+c;
        const int64_t sa=int32_t(a), sb=int32_t(b);
        const int64_t exact=subtract ? sa-sb-int64_t(c) : sa+sb+int64_t(c);
        value=subtract ? uint32_t(a-rhs) : uint32_t(a+rhs);
        carry=subtract ? a<rhs : uint64_t(a)+rhs>0xffffffff;
        overflow=exact>INT32_MAX || exact<INT32_MIN;
        adjust=(a^b^value)&0x10;
    }
    bool even=true;
    for (unsigned i=0;i<8;++i) if (value & (1u<<i)) even=!even;
    s.flags=2 | carry | (even<<2) | (adjust<<4) | ((value==0)<<6) |
            ((value>>31)<<7) | (overflow<<11);
    return value;
}

// With stack set, only PUSH, POP, LEAVE and ADD or SUB of an immediate write ESP.
// They mix with moves and arithmetic that may read it, with loads from a few
// lines of data that the memory answers singly or in pairs at random, with
// loads through ESP, with loads through a pointer just loaded or computed, alone
// or behind another load, and with LEAVE.
static uint8_t data_byte(uint32_t at) { return uint8_t(at*37+11); }
static void randomized_oracle(bool pairing, bool overlap, bool stack=false) {
    std::mt19937 rng(0x50435035);
    State s;
    Bytes stream;
    std::vector<State> accepted;
    std::vector<uint32_t> pushed;
    std::map<uint32_t,uint32_t> below; // the last value stored in each stack slot
    unsigned steps=0, chases=0;
    if (stack) {
        stream.push_back(0xbc); append32(stream,0x20000);
        s.g[4]=0x20000; s.next=stream.size(); accepted.push_back(s);
    }
    for (int i=0;i<6000;++i) {
        unsigned dst=rng()%8, src=rng()%8, op=rng()%8;
        uint32_t immediate=rng();
        if (stack && dst==4) dst=5;
        unsigned kind=rng()%(stack ? 17 : 5);
        if ((kind==7 || kind==13 || kind==16) && pushed.empty()) kind=6;
        switch (kind) {
        case 8: case 9: case 10: {
            uint32_t at=0x30000+rng()%29, value=0;
            for (unsigned n=0;n<4;++n) value|=uint32_t(data_byte(at+n))<<(8*n);
            stream.push_back(kind==8 ? 0x8b : (op<<3)|3); stream.push_back(0x05|(dst<<3)); append32(stream,at);
            if (kind==8) s.g[dst]=value;
            else {
                uint32_t result=alu(s,op,s.g[dst],value);
                if (op!=7) s.g[dst]=result;
            }
            break;
        }
        case 11: case 12: { // ADD or SUB ESP, byte or dword immediate
            const unsigned room=std::min<unsigned>(4,pushed.size());
            const bool down=room==0 || (immediate&1);
            const unsigned words=down ? 1+op%4 : 1+op%room;
            const bool negative=immediate&2, word=kind==12;
            const uint32_t step=negative ? -4*words : 4*words;
            // SUB of a positive or ADD of a negative step moves down.
            stream.push_back(word ? 0x81 : 0x83); stream.push_back(down!=negative ? 0xec : 0xc4);
            if (word) append32(stream,step); else stream.push_back(uint8_t(step));
            const uint32_t moved=alu(s,down!=negative ? 5 : 0,s.g[4],step);
            check(moved==s.g[4]+(down ? -4*words : 4*words),"random ESP step");
            s.g[4]=moved;
            // What a step down uncovers is whatever was last stored there.
            for (unsigned n=0;n<words;++n)
                if (down) { const auto at=0x20000-4*(pushed.size()+1); pushed.push_back(below.count(at) ? below[at] : 0); }
                else pushed.pop_back();
            ++steps;
            break;
        }
        case 15: { // MOV ECX,data; fillers; MOV ECX,[table]; fillers; MOV EAX,[data] and MOV EDX,[ECX], either first
            const auto done=[&]{ s.next=stream.size(); accepted.push_back(s); };
            const auto load=[&](uint32_t at) {
                uint32_t value=0;
                for (unsigned b=0;b<4;++b) value|=uint32_t(data_byte(at+b))<<(8*b);
                return value;
            };
            const auto fill=[&](unsigned count) {
                for (unsigned i=0;i<count;++i) { // MOV DI, which issues alone
                    stream.insert(stream.end(),{0x66,0xbf,uint8_t(i),0});
                    s.g[7]=(s.g[7]&0xffff0000u)|i; done();
                }
            };
            // The old pointer would pair with the other load, in its line.
            const unsigned n=op, near=immediate%4, old=(near+1+(immediate>>2)%3)%4;
            stream.push_back(0xb9); s.g[1]=0x30000+4*old; append32(stream,s.g[1]); done();
            fill(5);
            stream.push_back(0x8b); stream.push_back(0x0d); append32(stream,0x30100+4*n); s.g[1]=0x30000+3*n; done();
            fill(src);
            for (unsigned i=0;i<2;++i) {
                if (i==((immediate>>4)&1)) {
                    stream.push_back(0x8b); stream.push_back(0x05); append32(stream,0x30000+4*near); s.g[0]=load(0x30000+4*near);
                } else {
                    stream.push_back(0x8b); stream.push_back(0x11); s.g[2]=load(s.g[1]);
                }
                if (i==0) done();
            }
            break;
        }
        case 16: { // LEA EBP,[ESP+n]; fillers; LEAVE
            const unsigned n=op%std::min<size_t>(8,pushed.size());
            stream.push_back(0x8d); stream.push_back(0x6c); stream.push_back(0x24); stream.push_back(4*n);
            s.g[5]=s.g[4]+4*n; s.next=stream.size(); accepted.push_back(s);
            for (unsigned i=0;i<src%4;++i) {
                stream.push_back(0xbf); append32(stream,i); s.g[7]=i; s.next=stream.size(); accepted.push_back(s);
            }
            stream.push_back(0xc9);
            s.g[5]=pushed[pushed.size()-1-n]; s.g[4]+=4*(n+1);
            pushed.resize(pushed.size()-1-n);
            break;
        }
        case 13: { // MOV r,[ESP+n]
            const unsigned n=op%std::min<size_t>(8,pushed.size());
            stream.push_back(0x8b); stream.push_back(0x44|(dst<<3)); stream.push_back(0x24); stream.push_back(4*n);
            s.g[dst]=pushed[pushed.size()-1-n];
            break;
        }
        case 14: { // MOV r,[table]; MOV r2,[r], perhaps behind a load that pairs with the first
            const unsigned n=op, other=dst==3 ? 5 : 3;
            if (immediate&1) {
                stream.push_back(0x8b); stream.push_back(0x05|(other<<3)); append32(stream,0x30100+4*(n^1));
                s.g[other]=0x30000+3*(n^1); s.next=stream.size(); accepted.push_back(s);
            }
            stream.push_back(0x8b); stream.push_back(0x05|(dst<<3)); append32(stream,0x30100+4*n);
            s.g[dst]=0x30000+3*n; s.next=stream.size(); accepted.push_back(s);
            // The pointer may be finished by another instruction first: arithmetic,
            // arithmetic with a load, a move, a byte write or a pop.
            uint32_t at=0x30000+3*n;
            unsigned finish=(immediate>>1)%6;
            if (finish==4 && dst>=4) finish=0;
            if (finish==1) { stream.push_back(0x83); stream.push_back(0xc0|dst); stream.push_back(5); alu(s,0,at,5); at+=5; }
            if (finish==2) {
                stream.push_back(0x03); stream.push_back(0x05|(dst<<3)); append32(stream,0x30120);
                alu(s,0,at,7); at+=7;
            }
            if (finish==3) {
                const unsigned from=dst; dst=dst==6 ? 7 : 6;
                stream.push_back(0x89); stream.push_back(0xc0|(from<<3)|dst);
            }
            if (finish==4) { stream.push_back(0xb0|dst); stream.push_back(9); at=0x30009; }
            if (finish==5) {
                stream.push_back(0x50+dst); s.g[4]-=4; below[s.g[4]]=at; s.next=stream.size(); accepted.push_back(s);
                stream.push_back(0x58+dst); s.g[4]+=4;
            }
            if (finish) { s.g[dst]=at; s.next=stream.size(); accepted.push_back(s); }
            if (src==4) src=3;
            stream.push_back(0x8b); stream.push_back(dst==5 ? 0x45|(src<<3) : (src<<3)|dst);
            if (dst==5) stream.push_back(0);
            uint32_t value=0;
            for (unsigned b=0;b<4;++b) value|=uint32_t(data_byte(at+b))<<(8*b);
            s.g[src]=value;
            ++chases;
            break;
        }
        case 5: case 6:
            if (kind==5) {
                stream.push_back(0x68); append32(stream,immediate);
                pushed.push_back(immediate);
            } else {
                stream.push_back(0x50+src);
                pushed.push_back(s.g[src]);
            }
            s.g[4]-=4;
            below[s.g[4]]=pushed.back();
            break;
        case 7:
            stream.push_back(0x58+dst);
            s.g[dst]=pushed.back(); pushed.pop_back();
            s.g[4]+=4;
            break;
        case 0:
            stream.push_back(0xb8+dst); append32(stream, immediate);
            s.g[dst]=immediate;
            break;
        case 1: {
            stream.push_back(0xb0+dst); stream.push_back(uint8_t(immediate));
            unsigned off=dst>=4 ? 8 : 0;
            dst&=3;
            s.g[dst]=(s.g[dst]&~(255u<<off)) | ((immediate&255)<<off);
            break;
        }
        case 2:
            stream.push_back(0x89); stream.push_back(0xc0|(src<<3)|dst);
            s.g[dst]=s.g[src];
            break;
        default: {
            stream.push_back((op<<3)|1); stream.push_back(0xc0|(src<<3)|dst);
            uint32_t value=alu(s,op,s.g[dst],s.g[src]);
            if (op!=7) s.g[dst]=value;
            break;
        }}
        s.next=stream.size();
        accepted.push_back(s);
    }
    stream.push_back(0xf4);
    Machine m(stream,pairing);
    m.pair_answers=Machine::PairRandom;
    m.early_answers=Machine::EarlyRandom;
    m.store_refusals=true;
    for (uint32_t at=0x30000; at<0x30040; ++at) m.mem[at]=data_byte(at);
    for (unsigned b=0; b<4; ++b) m.mem[0x30120+b]=b ? 0 : 7;
    for (unsigned n=0; n<8; ++n)
        for (unsigned b=0; b<4; ++b) m.mem[0x30100+4*n+b]=uint8_t((0x30000+3*n)>>(8*b));
    // With overlap the next packet decodes while this one executes, so pc
    // runs ahead of the committed state checked here.
    m.overlap=overlap;
    unsigned count=0;
    while (count < accepted.size()) {
        m.step();
        check(m.cpu.retire_count && m.cpu.retire_count <= (pairing?2:1), "random retirement count");
        count+=m.cpu.retire_count;
        const State& expected=accepted.at(count-1);
        check(m.cpu.commit_pc==expected.next && m.cpu.eflags==expected.flags,"random PC and flags");
        for (unsigned reg=0;reg<8;++reg)
            check(m.reg(reg)==expected.g[reg],"random register state");
    }
    check(!stack || (steps>200 && chases>100), "random ESP steps and pointer loads");
    check(!pairing || m.pairs>100, "random double issues");
    check(!pairing || !stack || (m.both>10 && m.halves>10), "random pairs of loads");
    check(pairing || (!m.both && !m.halves), "pair of loads announced with pairing off");
    // Stores are committed on a promise, and refused ones wait for a reply.
    check(!stack || (m.commits>10 && m.promises>m.commits+10 && m.writes>m.commits+10), "random committed stores");
    for (size_t n=0; n<pushed.size(); ++n) {
        uint32_t value=0;
        for (unsigned i=0;i<4;++i) value|=uint32_t(m.mem[0x20000-4*(n+1)+i])<<(8*i);
        check(value==pushed[n],"random stack contents");
    }
}

// Two loads from different dwords of one line pair. A reply that answers
// only the first retires U and leaves V to ask for its own.
static void load_pairs() {
    auto fill=[](Machine& m) { for (unsigned i=0;i<64;++i) m.mem[0x100+i]=i+1; };
    const Bytes body{0xbb,0,1,0,0, 0xb8,5,0,0,0,     // mov ebx,100h / mov eax,5
                     0x03,0x03, 0x8b,0x4b,0x04,      // add eax,[ebx] / mov ecx,[ebx+4]
                     0x8a,0x13,                      // mov dl,[ebx] alone: the same dword
                     0x8a,0x4b,0x01,                 // mov cl,[ebx+1] alone: the next line
                     0x8b,0x73,0x10,                 // mov esi,[ebx+16] alone: V crosses the line
                     0x8b,0x7b,0x1d,                 // mov edi,[ebx+29]
                     0xf4};
    for (auto answers : {Machine::PairAlways, Machine::PairNever}) {
        Machine m(body); fill(m); m.pair_answers=answers;
        m.step(); m.step();
        if (answers==Machine::PairAlways) check(m.cpu.retire_count==2 && m.both==1, "loads in one line did not pair");
        else {
            check(m.cpu.retire_count==1 && m.cpu.retire_pc0==10 && m.reg(0)==0x04030206 && m.reg(1)==0 && m.cpu.pc==15,
                  "a reply to the first load alone did not retire U alone");
            m.step();
            check(m.cpu.retire_count==1 && m.cpu.retire_pc0==12 && m.halves==1, "V did not follow as its own packet");
        }
        check(m.reg(0)==0x04030206 && m.reg(1)==0x08070605, "paired loads");
        m.step(); check(m.cpu.retire_count==1 && m.reg(2)==1, "loads of one dword paired");
        m.step(); check(m.cpu.retire_count==1 && m.reg(1)==0x08070602, "loads of two lines paired");
        m.step(); check(m.cpu.retire_count==1 && m.reg(6)==0x14131211, "a load crossing the line paired");
        m.run();
        check(m.reg(7)==0x21201f1e && m.both==(answers==Machine::PairAlways) && m.halves==(answers==Machine::PairNever),
              "unpaired loads were announced as a pair");
    }
    // Two POPs are a pair of loads. A half answer moves ESP once.
    for (auto answers : {Machine::PairAlways, Machine::PairNever}) {
        Machine m({0xbc,0x20,1,0,0, 0x90, 0x58, 0x5a, 0x5b, 0x5e, 0x5f, 0x5d, 0xf4}); // esp=120h; pop eax,edx,ebx,esi,edi,ebp
        fill(m); m.pair_answers=answers;
        m.step(); m.step();
        if (answers==Machine::PairAlways) check(m.cpu.retire_count==2 && m.both==1, "POPs in one line did not pair");
        else {
            check(m.cpu.retire_count==1 && m.reg(0)==0x24232221 && m.reg(4)==0x124 && m.reg(2)==0,
                  "the first POP of a half-answered pair");
            m.step(16,true,true);
            check(m.cpu.stop_reason==2 && m.cpu.pc==7 && m.reg(4)==0x124 && m.reg(2)==0, "fault of the second POP");
            m.resume(7); m.step();
        }
        check(m.reg(0)==0x24232221 && m.reg(2)==0x28272625 && m.reg(4)==0x128, "paired POPs");
        m.step();
        if (answers==Machine::PairNever) m.step();
        // 128h and 12Ch share a line; 130h starts the next, so EDI's POP pairs with EBP's.
        check(m.reg(3)==0x2c2b2a29 && m.reg(6)==0x302f2e2d && m.reg(4)==0x130, "second pair of POPs");
        m.run();
        check(m.reg(7)==0x34333231 && m.reg(5)==0x38373635 && m.reg(4)==0x138, "POPs across lines");
    }
    // POPs that would straddle a line issue singly.
    Machine straddle({0xbc,0x2c,1,0,0, 0x90, 0x58, 0x5a, 0xf4}); fill(straddle);
    straddle.step(); straddle.step();
    check(straddle.cpu.retire_count==1 && straddle.reg(0)==0x302f2e2d && straddle.reg(4)==0x130 && !straddle.both,
          "POPs in two lines paired");
    // A fault on the pair's reply stops at U with nothing retired.
    Machine uf({0xbb,0,1,0,0, 0x90, 0x03,0x03, 0x8b,0x4b,0x04, 0xf4}); fill(uf);
    uf.step(); uf.step(16,true,true);
    check(uf.cpu.stop_reason==2 && uf.cpu.pc==6 && !uf.cpu.retire_count && uf.reg(0)==0 && uf.reg(1)==0,
          "fault of the first load of a pair");
    uf.resume(6); uf.step();
    check(uf.cpu.retire_count==2 && uf.reg(0)==0x04030201 && uf.reg(1)==0x08070605, "retry of a pair of loads");
    // V's own request can fault, or be abandoned, after U has retired once.
    for (bool fault : {true,false}) {
        Machine vf({0xbb,0,1,0,0, 0xb8,5,0,0,0, 0x03,0x03, 0x8b,0x4b,0x04, 0xf4}); fill(vf);
        vf.pair_answers=Machine::PairNever;
        vf.step(); vf.step();
        check(vf.cpu.retire_count==1 && vf.reg(0)==0x04030206, "U of a half-answered pair");
        if (fault) {
            vf.step(16,true,true);
            check(vf.cpu.stop_reason==2 && vf.cpu.pc==12 && !vf.cpu.retire_count && vf.reg(1)==0,
                  "fault of V after U retired");
        }
        vf.resume(12); vf.step();
        check(vf.cpu.retire_count==1 && vf.cpu.retire_pc0==12 && vf.reg(0)==0x04030206 && vf.reg(1)==0x08070605,
              "V after U retired replayed U or lost its load");
    }
    // The second address is not final while execute has yet to write its base.
    Machine late({0xbb,0,1,0,0, 0xbe,0,1,0,0,        // mov ebx,100h / mov esi,100h
                  0xbe,0x20,1,0,0, 0x90,             // mov esi,120h / nop
                  0x8b,0x03, 0x8b,0x4e,0x04, 0xf4}); // mov eax,[ebx] / mov ecx,[esi+4]
    fill(late); late.overlap=true;
    late.run();
    check(late.reg(0)==0x04030201 && late.reg(1)==0x28272625, "second load used a stale base");
}

// PUSH and POP pair with an instruction that has no memory operand and
// leaves ESP alone, and a near CALL pairs in V.
static void stack_pairs() {
    auto word=[](Machine& m,unsigned at) { return m.mem[at]|m.mem[at+1]<<8|m.mem[at+2]<<16|m.mem[at+3]<<24; };
    Machine m({0xbc,0,3,0,0, 0xb8,0x11,0,0,0,   // mov esp,300h / mov eax,11h
               0x50, 0xbb,0x22,0,0,0,            // push eax / mov ebx,22h
               0x41, 0x53,                       // inc ecx / push ebx
               0x5a, 0xbe,5,0,0,0,               // pop edx / mov esi,5
               0x49, 0x5f,                       // dec ecx / pop edi
               0x50,                             // push eax alone: V reads ESP
               0x89,0xe3, 0x90,                  // mov ebx,esp / nop
               0x58,                             // pop eax alone: V reads EAX
               0x89,0xc5, 0x41,                  // mov ebp,eax / inc ecx
               0x90, 0xe8,1,0,0,0, 0xf4, 0xf4}); // nop / call
    m.step(); m.step();
    check(m.cpu.retire_count==2 && m.reg(4)==0x2fc && word(m,0x2fc)==0x11 && m.reg(3)==0x22, "PUSH paired in U");
    m.step();
    check(m.cpu.retire_count==2 && m.reg(4)==0x2f8 && word(m,0x2f8)==0x22 && m.reg(1)==1, "PUSH paired in V");
    m.step();
    check(m.cpu.retire_count==2 && m.reg(4)==0x2fc && m.reg(2)==0x22 && m.reg(6)==5, "POP paired in U");
    m.step();
    check(m.cpu.retire_count==2 && m.reg(4)==0x300 && m.reg(7)==0x11 && m.reg(1)==0, "POP paired in V");
    m.step();
    check(m.cpu.retire_count==1 && m.reg(4)==0x2fc, "PUSH paired with a read of ESP");
    m.step();
    check(m.cpu.retire_count==2 && m.reg(3)==0x2fc, "MOV read a stale ESP");
    m.step();
    check(m.cpu.retire_count==1 && m.reg(4)==0x300, "POP paired with a read of its register");
    m.step();
    check(m.cpu.retire_count==2 && m.reg(5)==0x11 && m.reg(1)==1, "MOV read a stale popped register");
    m.step();
    check(m.cpu.retire_count==2 && m.cpu.pc==41 && m.reg(4)==0x2fc && word(m,0x2fc)==40, "CALL paired in V");

    // A PUSH followed by a PUSH or a near CALL stores two dwords of one line.
    for (auto answers : {Machine::PairAlways, Machine::PairNever}) {
        Machine p({0xbc,0x30,1,0,0, 0xb8,0x44,0x33,0x22,0x11,   // mov esp,130h / mov eax,11223344h
                   0x50, 0x68,0x78,0x56,0x34,0x12,              // push eax / push 12345678h
                   0x50, 0xe8,1,0,0,0, 0xf4,                    // push eax / call
                   0x50,0x90, 0x50,0x90, 0x50,0x90,             // push eax / nop, three times
                   0x50, 0x50, 0xf4});                          // push eax, push eax: two lines
        p.pair_answers=answers;
        p.step(); p.step();
        if (answers==Machine::PairAlways) check(p.cpu.retire_count==2 && p.both==1, "PUSHes in one line did not pair");
        else {
            check(p.cpu.retire_count==1 && p.reg(4)==0x12c && p.writes==1, "the first PUSH of a half-answered pair");
            p.step(16,true,true);
            check(p.cpu.stop_reason==2 && p.cpu.pc==11 && p.reg(4)==0x12c && p.writes==1, "fault of the second PUSH");
            p.resume(11); p.step();
        }
        check(p.reg(4)==0x128 && word(p,0x12c)==0x11223344 && word(p,0x128)==0x12345678 && p.writes==2, "paired PUSHes");
        p.step();
        if (answers==Machine::PairNever) p.step();
        check(p.reg(4)==0x120 && word(p,0x124)==0x11223344 && word(p,0x120)==22 && p.cpu.pc==23 && p.writes==4,
              "PUSH paired with CALL");
        p.step(); p.step(); p.step(); p.step();
        check(p.cpu.retire_count==1 && p.reg(4)==0x110 && p.writes==8, "PUSHes in two lines paired");
        p.run();
        check(p.reg(4)==0x10c && word(p,0x110)==0x11223344 && word(p,0x10c)==0x11223344 &&
              p.both==(answers==Machine::PairAlways ? 2u : 0u), "PUSHes across lines");
    }
    // A fault on the reply to two PUSHes stores neither.
    Machine pf({0xbc,0x30,1,0,0, 0x90, 0x50, 0x53, 0xf4});
    pf.step(); pf.step(16,true,true);
    check(pf.cpu.stop_reason==2 && pf.cpu.pc==6 && pf.reg(4)==0x130 && !pf.writes && !pf.cpu.retire_count,
          "fault of the first PUSH of a pair");
    // A fault in V's stack transfer commits U alone and leaves ESP.
    Machine vf({0xbc,0,3,0,0, 0x90, 0x41, 0x53, 0xf4});
    vf.step(); vf.step(16,true,true);
    check(vf.cpu.stop_reason==2 && vf.cpu.pc==7 && vf.reg(1)==1 && vf.reg(4)==0x300 && !vf.writes &&
          vf.cpu.retire_count==1 && vf.cpu.retire_pc0==6, "precise fault of a PUSH in V");
    vf.resume(7); vf.step();
    check(vf.reg(4)==0x2fc && vf.reg(1)==1 && vf.writes==1, "retry of a PUSH in V");
    // A fault in U's stack transfer commits neither.
    Machine uf({0xbc,0,3,0,0, 0x90, 0x5a, 0x41, 0xf4});
    uf.step(); uf.step(16,true,true);
    check(uf.cpu.stop_reason==2 && uf.cpu.pc==6 && uf.reg(1)==0 && uf.reg(4)==0x300 && !uf.cpu.retire_count,
          "fault of a POP in U committed its pair");
    uf.resume(6); uf.mem[0x300]=7; uf.step();
    check(uf.cpu.retire_count==2 && uf.reg(2)==7 && uf.reg(1)==1 && uf.reg(4)==0x304, "retry of a POP in U");
    // The segment limit stops a PUSH in V after U.
    Machine wrap({0xbc,1,0,0,0, 0x90, 0x41, 0x53, 0xf4});
    wrap.step(); wrap.step();
    check(wrap.cpu.stop_reason==2 && wrap.cpu.pc==7 && wrap.reg(1)==1 && wrap.reg(4)==1 && !wrap.writes,
          "stack limit of a PUSH in V");
    // A POP whose dword crosses the end of the segment stops the same way.
    Machine top({0xbc,0xfe,0xff,0xff,0xff, 0x90, 0x41, 0x5b, 0xf4});
    top.step(); top.step();
    check(top.cpu.stop_reason==2 && top.cpu.pc==7 && top.reg(1)==1 && top.reg(4)==0xfffffffe && !top.cpu.mem_valid,
          "stack limit of a POP in V");
}

static void stack_restart() {
    Machine m({0xbc,0x00,0x02,0,0, 0xe8,1,0,0,0, 0xf4, 0xc3});
    m.step();
    check(m.cpu.pc==5 && m.reg(4)==0x200, "CALL paired before stack initialization");
    m.step(4);
    check(!m.cpu.retire_count && !m.writes, "truncated CALL touched the stack");
    for (unsigned i=0; i<3; ++i) {
        m.step(16,false);
        check(m.cpu.mem_valid && m.cpu.mem_addr==0x1fc && m.cpu.mem_wdata==10 &&
              !m.cpu.retire_count && m.reg(4)==0x200, "CALL changed during wait");
    }
    m.step(16,true,true);
    check(m.cpu.stop_reason==2 && m.cpu.pc==5 && !m.writes && m.reg(4)==0x200, "faulted CALL committed");
    m.resume(5); m.step();
    check(m.cpu.pc==11 && m.reg(4)==0x1fc && m.writes==1, "CALL retry");
    m.step(16,true,true);
    check(m.cpu.stop_reason==2 && m.cpu.pc==11 && m.reg(4)==0x1fc, "faulted RET committed");
    m.resume(11); m.step();
    check(m.cpu.pc==10 && m.reg(4)==0x200 && m.writes==1, "RET retry");

    Machine wrap({0xbc,1,0,0,0,0x54});
    wrap.step(); wrap.step();
    check(wrap.cpu.stop_reason==2 && !wrap.cpu.mem_valid && wrap.cpu.pc==5 &&
          !wrap.writes && wrap.reg(4)==1, "stack store crossed the segment limit");
}

static void stack_frame_and_indirect_control() {
    Machine frame({0xbd,0x04,0x02,0,0,    // mov ebp,204h
                   0xbc,0xfe,0x01,0,0,    // mov esp,1FEh
                   0xfd,0xc9,0xfc,0xf4}); // std; leave; cld
    frame.mem[0x204]=0x57;
    frame.mem[0x206]=0x30;
    frame.step();
    frame.step();
    check(frame.cpu.pc==11 && (frame.cpu.eflags&0x400), "STD preserves flags except DF");
    frame.step(16,true,true);
    check(frame.cpu.stop_reason==2 && frame.reg(5)==0x204 && frame.reg(4)==0x1fe &&
          frame.cpu.pc==11 && (frame.cpu.eflags&0x400), "LEAVE fault leaves frame intact");
    frame.resume(11);
    frame.run();
    check(frame.reg(4)==0x208 && frame.reg(5)==0x300057 && !(frame.cpu.eflags&0x400),
          "LEAVE restores EBP and updates ESP, CLD clears DF");

    // CALL EBX pushes the correct continuation. RET transfers to an indirect
    // jump through a memory pointer, without pairing the fall-through.
    Machine branch({0xbc,0x00,0x03,0,0,0xbb,0x0e,0,0,0,0xff,0xd3,
                    0xeb,0x03,0x41,0xc3,0xf4,0xff,0x25,0x20,0x03,0,0,0x42,0xf4});
    branch.mem[0x320]=0x18;
    branch.run();
    check(branch.cpu.pc==24 && branch.reg(1)==1 && branch.reg(2)==0 &&
          branch.reg(4)==0x300 && branch.mem[0x2fc]==12 && branch.writes==1,
          "indirect control transfer or call frame");
}

// Bytes stay offered while a packet executes, so a head the pipes refuse is
// in view as a faulting packet completes. The pipes report the fault at the
// faulting instruction, not a refused head behind it.
static void fault_ahead_of_refused_head() {
    auto run = [](Machine& m, bool fault) {
        m.overlap = true;
        for (unsigned n=0; n<40 && !m.cpu.stopped; ++n) m.step(16,true,fault);
    };
    Machine u({0x8b,0x03,0x41,0xf4});                          // MOV EAX,[EBX]; INC ECX; HLT
    run(u,true);
    check(u.cpu.stopped && u.cpu.stop_reason==2 && u.cpu.pc==0 && u.reg(1)==0,
          "a U fault was reported as the refused head behind it");
    Machine v({0x40,0x89,0x0b,0xf4});                          // INC EAX; MOV [EBX],ECX; HLT
    run(v,true);
    check(v.cpu.stopped && v.cpu.stop_reason==2 && v.cpu.pc==1 && v.reg(0)==1 && v.writes==0,
          "a V fault was reported as the refused head behind it");
    Machine s({0xbc,2,0,0,0,0x50,0xf4});                       // MOV ESP,2; PUSH EAX; HLT
    run(s,false);
    check(s.cpu.stopped && s.cpu.stop_reason==2 && s.cpu.pc==5 && s.reg(4)==2 && s.writes==0,
          "a stack limit fault was reported as the refused head behind it");
}

// PUSH m reads its operand, then stores it four bytes below ESP: alone in U,
// a read and then a store, the store announced as the read completes. A
// fault on either transfer leaves ESP and memory as they were, and a PUSH m
// past the stack limit stops without a transfer.
static void push_memory() {
    const Bytes code{0xbc,0,2,0,0, 0xbb,0,1,0,0,           // mov esp,200h / mov ebx,100h
                     0xff,0x33,                            // push dword [ebx]
                     0xff,0x74,0x24,0x04,                  // push dword [esp+4]
                     0xff,0x35,4,1,0,0,                    // push dword [104h]
                     0x41, 0xff,0x73,0x08, 0x90, 0xf4};    // inc ecx / push dword [ebx+8] / nop
    Machine m(code);
    auto put = [&](uint32_t address, uint32_t value) { for (int i=0;i<4;++i) m.mem[address+i]=uint8_t(value>>(8*i)); };
    auto word = [](Machine& at, unsigned address) { return uint32_t(at.mem[address]|at.mem[address+1]<<8|at.mem[address+2]<<16|at.mem[address+3]<<24); };
    put(0x100,0x11223344); put(0x104,0x55667788); put(0x108,0x99aabbcc); put(0x200,0xa1b2c3d4);
    m.step();
    check(m.cpu.retire_count==2 && m.reg(4)==0x200 && m.reg(3)==0x100, "PUSH m fixture");
    // Entry, the transit stages, the read, then the store, announced on the
    // clock the read completes.
    bool store_announced=false;
    unsigned clocks=0;
    for (; clocks<8; ++clocks) {
        m.pair_write=false;
        m.tick(16,true,false);
        if (m.pair_write) {
            check(m.pair_addr==0x1fc && !m.writes, "PUSH m announced its store");
            store_announced=true;
        }
        if (m.cpu.retire_count) break;
    }
    check(m.cpu.retire_count==1 && m.cpu.retire_pc0==10 && store_announced && clocks==2+Machine::TRANSIT && m.reg(4)==0x1fc &&
          word(m,0x1fc)==0x11223344 && m.writes==1, "PUSH m alone in U");
    m.step();
    check(m.cpu.retire_count==1 && m.cpu.retire_pc0==12 && m.reg(4)==0x1f8 && word(m,0x1f8)==0xa1b2c3d4,
          "PUSH m addressed by ESP before its own decrement");
    // A fault on the read leaves everything; so does one on the store.
    m.step(16,true,true);
    check(m.cpu.stop_reason==2 && m.cpu.pc==16 && m.reg(4)==0x1f8 && m.writes==2 && !m.cpu.retire_count,
          "fault of the read of PUSH m");
    m.resume(16);
    bool read_done=false;
    for (unsigned n=0; n<8 && !m.cpu.stopped; ++n) {
        m.pair_write=false;
        m.tick(16,true,read_done);
        if (m.pair_write) read_done=true;
    }
    check(m.cpu.stopped && m.cpu.stop_reason==2 && m.cpu.pc==16 && m.reg(4)==0x1f8 && m.writes==2 &&
          read_done && !m.cpu.retire_count, "fault of the store of PUSH m");
    m.resume(16); m.step();
    check(m.cpu.retire_count==1 && m.reg(4)==0x1f4 && word(m,0x1f4)==0x55667788 && m.writes==3, "retry of PUSH m");
    // Neither an instruction before nor one after pairs with it.
    m.step();
    check(m.cpu.retire_count==1 && m.cpu.retire_pc0==22 && m.reg(1)==1, "INC paired with a PUSH m in V");
    m.step();
    check(m.cpu.retire_count==1 && m.cpu.retire_pc0==23 && word(m,0x1f0)==0x99aabbcc, "PUSH m paired in U");
    m.run();
    check(m.reg(4)==0x1f0 && m.writes==4, "PUSH m sequence");
    // The stack limit stops a PUSH m before either transfer.
    Machine wrap({0xbc,2,0,0,0, 0xbb,0,1,0,0, 0xff,0x33, 0xf4});
    wrap.step();
    unsigned accesses=0;
    for (unsigned n=0; n<12 && !wrap.cpu.stopped; ++n) { wrap.tick(16,true,false); if (wrap.cpu.mem_valid) ++accesses; }
    check(wrap.cpu.stopped && wrap.cpu.stop_reason==2 && wrap.cpu.pc==10 && wrap.reg(4)==2 && !wrap.writes && !accesses && !wrap.cpu.busy,
          "stack limit of a PUSH m");
}

int main() {
    try {
        issue_and_flags();
        addressing_and_faults();
        writable_instruction_bytes();
        patched_packets_in_flight();
        external_architecture();
        shifts_and_memory_alu();
        conditional_branch_pairs();
        stack_restart();
        stack_pairs();
        load_pairs();
        stack_frame_and_indirect_control();
        fault_ahead_of_refused_head();
        push_memory();
        for (bool overlap : {false,true}) {
            randomized_oracle(false,overlap);
            randomized_oracle(true,overlap);
            randomized_oracle(false,overlap,true);
            randomized_oracle(true,overlap,true);
        }
        std::puts("PASS PCP5 U/V integer issue: precise faults, original x86, 48000 differential instructions");
    } catch (const std::exception& error) {
        std::fprintf(stderr,"FAIL: %s\n",error.what());
        return 1;
    }
}
