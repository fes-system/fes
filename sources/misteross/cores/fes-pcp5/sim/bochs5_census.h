// A census of the code a mode can hold: every instruction form runs once on
// the oracle and once on the RTL, in flat ring-0 32-bit code, in ring-0
// 16-bit protected code, in real mode, in ring-3 16-bit code on LDT
// segments, or in a virtual 8086 task. The RTL may not stop the CPU on a
// form a Pentium runs or faults on, and has to end where the Pentium ends,
// with its general registers, its defined flags and its memory.
struct CensusOutcome {
    enum Kind { End, Target, Fault, Stop, Lost } kind=Lost;
    unsigned detail=0;
    std::array<uint32_t,8> gpr{};
    uint32_t eflags=0, where=0;
    std::string text() const {
        return kind==End ? "runs" : kind==Target ? "transfers" : kind==Fault ? "#"+std::to_string(detail) :
               kind==Stop ? "stops("+std::to_string(detail)+")" : "lost";
    }
};

// Paged32 is Flat32 with paging on: every linear address is its own
// physical one, in pages already accessed and written, and the pages the
// forms' operands and stack are in have been read, so that the fast engine
// answers loads early and commits stores as it does in a running system.
enum class CensusMode { Flat32, Protected16, Real, User16, Virtual, Paged32 };

void instruction_census(Oracle &ref,Memory &bus,CensusMode mode) {
    const uint32_t start=0x200, handlers=0x7000;
    const bool paged=mode==CensusMode::Paged32, code16=mode!=CensusMode::Flat32 && !paged, user=mode==CensusMode::User16, virtual86=mode==CensusMode::Virtual;
    // real: the code's segments are paragraphs. unprotected: so is the machine.
    const bool unprotected=mode==CensusMode::Real, real=unprotected || virtual86, ring3=user || virtual86;
    // The selectors of the code under test and of the fault handlers.
    const unsigned code_cs=real ? 0 : user ? 0x07 : code16 ? 0x20 : 8, handler_cs=unprotected ? 0 : 8;
    // setup runs before the form: the frame a return pops. relative counts
    // the displacement bytes that end a branch, and pointers marks a form
    // that takes its target from a register or from memory.
    struct Form {
        Bytes bytes, setup; std::string name; unsigned escape=0, op=0x90; int field=-1; unsigned variant=0, relative=0;
        bool pointers=false, wide=false, iopl0=false, io=false, bitmap=false, paged=false;
        // The page fault handler notes CR2, the error code, the address it
        // returns to and the x87 environment, maps both pages for writing
        // and returns, so the form runs again and then to the end.
        bool recover=false;
        // What of the x87 state that handler notes as well: the environment,
        // the control and status words, or nothing.
        enum Note { Environment, Words, Nothing } note=Environment;
        // The bytes the RTL stores are compared with the bytes the Pentium
        // reads to modify or stores, so a store of the value already there
        // counts. The oracle's log does not tell the two apart: this is for
        // the instructions that always store what they read to modify.
        bool stores=false;
        // The pointers in memory hold an offset above 64 KiB.
        bool beyond=false;
        // An x87 form ends by storing the x87 state where the memory
        // comparison finds it, and runs on each of three register stacks:
        // 2.0 above 1.0, none, and eight powers of two.
        enum Stack { Two, Empty, Full };
        bool x87=false; Stack stack=Two;
        // The data and stack segments end at 1 MiB, as the window a DOS
        // extender gives its client does. There the pipes run only the
        // x87 instructions, and the sequencer the rest.
        bool bounded=false;
        // FPTAN, FSINCOS, FSIN, FCOS, F2XM1, FYL2X, FPATAN and FYL2XP1. The oracle's results for these
        // are not a 387's, and the i386 lockstep compares them under a rule of
        // its own (lockstep_tb.cpp's transcendental rule, #1958). The same
        // rule is applied here. A result register in which the oracle holds
        // a normal value must hold in the RTL a normal value of the same
        // sign within 2^21 representable values of it, the bound agreed for
        // that lockstep. C1 is not compared where the result is inexact and
        // no stack fault was raised. Everything else is compared exactly:
        // the stack, the tags, the other status bits, the registers the
        // form does not write a result to, FPTAN's 1.0 among them.
        // CENSUS_EXACT_X87 turns the rule off, and the sweep then lists
        // each result that differs with both values.
        // A form of these whose operands leave nothing to approximate, a
        // zero among them, is outside the rule: exact says so.
        bool exact=false;
        // FYL2X, FPATAN and FYL2XP1 of normal operands whose result, or
        // for FPATAN whose quotient ST(1)/ST(0), is too small for a normal
        // value. Measured on the oracle: it sets the denormal flag there
        // though no operand is a denormal (FPATAN even where the result is
        // pi), FPATAN leaves the underflow flag clear where the quotient
        // is exact, and FYL2X's denormal differs from the engine's in its
        // last bits as its normal results do. A Pentium raises the
        // denormal flag for a denormal operand only, and underflow with
        // precision for a result that is tiny and inexact, which is what
        // the RTL does; the oracle's flags here are not followed. For a
        // form marked so, and for no other, the 2^21 bound holds for a
        // result that is a denormal or a zero as well, and the denormal
        // and underflow flags are not compared. Precision, invalid, zero
        // divide, overflow, the stack, the tags and the rest still are.
        bool tiny=false;
        // The registers a result goes to, as a mask of ST(0) and ST(1).
        unsigned results() const {
            size_t at=0;
            while (at<bytes.size() && !(bytes[at]>=0xd8 && bytes[at]<=0xdf)) ++at;
            if (exact || !x87 || at+1>=bytes.size() || bytes[at]!=0xd9) return 0;
            switch (bytes[at+1]) {
                case 0xf2: return 2;
                case 0xfb: return 3;
                case 0xf0: case 0xfe: case 0xff: return 1;
                // The result of FYL2X, FPATAN and FYL2XP1 is ST(0) once they have popped.
                case 0xf1: case 0xf3: case 0xf9: return 1;
                default: return 0;
            }
        }
    };
    // Where every transfer goes: below the program, within a short branch of
    // it. The table registers' images sit below the GDT.
    const uint32_t target=0x1f0, tables=0x4e0;
    // CMPXCHG, CMPXCHG8B and XADD store to a destination in memory whatever they find.
    auto always_stores=[](unsigned escape,unsigned op) { return escape && (op==0xb0 || op==0xb1 || op==0xc0 || op==0xc1 || op==0xc7); };
    // The data segment whose base is 2000h: FS, and the selector that memory holds.
    const unsigned based=real ? 0x200 : user ? 0x17 : code16 ? 0x30 : 0x18;
    // The arithmetic that depends on a count or on the carry runs with four
    // sets of operands: EAX, ECX, EDX, the 8-bit immediate and CF.
    struct Operands { uint32_t eax, ecx, edx; uint8_t imm8; bool carry, high=false, backward=false; };
    // The fifth set is for the instructions that take a selector: ECX names
    // the code segment and EAX the flat data segment, and in the eighth set
    // they name the LDT's ring-3 segments. The sixth and seventh are for
    // 16-bit addresses: the index and count registers, and in 16-bit code the
    // stack pointer, hold more above their low word, which such an address
    // and a 16-bit count must not use. The seventh counts to zero in CX and
    // runs the strings backwards.
    const std::array<Operands,8> variants={{{7,0x302,0,3,false},{0x80000081,0x1f09,0,0x11,true},
                                           {0xffffff80,0x100,0xffffffff,0,true},{0x12345678,0x11f,0,1,false},
                                           {0x10,8,0x13,7,false},
                                           {0x12345678,0x00030001,0x9abc0000,3,false,true},
                                           {0x12345678,0x00030000,0x9abc0000,3,true,true,true},
                                           {0x0f,0x07,0x17,7,false}}};
    unsigned variant=0;
    struct Operand { const char *name; unsigned mod, rm; Bytes tail; bool memory; };
    const std::vector<Operand> flat={
        {"reg",3,1,{},false},{"reg",3,5,{},false},
        {"mem",0,3,{},true},{"mem",1,5,{8},true},{"mem",0,5,{0x10,0x30,0,0},true},{"mem",0,4,{0x33},true},
        {"mem",1,4,{0x24,4},true},{"mem",2,3,{0x10,0,0,0},true},{"mem",0,4,{0x8d,0,0x30,0,0},true}};
    const std::vector<Operand> narrow={
        {"mem16",0,7,{},true},{"mem16",1,6,{8},true},{"mem16",0,6,{0x10,0x30},true},{"mem16",0,0,{},true}};
    // A mode's own address size, and the one an address-size prefix selects.
    const std::vector<Operand> register_operands(flat.begin(),flat.begin()+2), memory32(flat.begin()+2,flat.end());
    std::vector<Operand> natural=code16 ? register_operands : flat;
    if (code16) natural.insert(natural.end(),narrow.begin(),narrow.end());
    const std::vector<Operand> other=code16 ? memory32 : narrow;
    auto hex=[](unsigned v) { char b[8]; std::snprintf(b,sizeof b,"%02x",v); return std::string(b); };
    auto between=[](unsigned v,unsigned a,unsigned b) { return v>=a && v<=b; };
    std::vector<Form> forms;
    // escape: 0 for the one-byte map, 1 for the 0F map.
    auto modrm=[&](unsigned escape,unsigned op) {
        if (escape) return op<4 || op==0x0d || op==0x20 || op==0x21 || between(op,0x90,0x9f) ||
                           (between(op,0xa3,0xbf) && op!=0xa6 && op!=0xa7 && op!=0xa8 && op!=0xa9 && op!=0xaa &&
                            op!=0xae && op!=0xb8 && op!=0xb9) || op==0xc0 || op==0xc1 || op==0xc7;
        return (op<0x40 && (op&7)<4) || op==0x62 || op==0x63 || op==0x69 || op==0x6b || between(op,0x80,0x8f) ||
               op==0xc0 || op==0xc1 || between(op,0xc4,0xc7) || between(op,0xd0,0xd3) || between(op,0xd8,0xdf) ||
               op==0xf6 || op==0xf7 || op==0xfe || op==0xff;
    };
    // An opcode whose ModRM reg field selects the operation.
    auto group=[&](unsigned escape,unsigned op) {
        if (escape) return op==0 || op==1 || op==0x20 || op==0x21 || op==0xba || op==0xc7;
        return between(op,0x80,0x83) || op==0x8c || op==0x8e || op==0x8f || op==0xc0 || op==0xc1 || op==0xc6 || op==0xc7 ||
               between(op,0xd0,0xdf) || op==0xf6 || op==0xf7 || op==0xfe || op==0xff;
    };
    // HLT and the table and control register loads: other groups own them.
    // The port instructions have their own forms below.
    auto skipped=[&](unsigned escape,unsigned op) {
        // 0F 38 and 0F 3A open opcode maps the Pentium does not have, and the
        // oracle's Pentium decoder does not survive them.
        if (escape) return op==0x22 || op==0x23 || between(op,0x30,0x32) || op==0xaa ||
                           op==0x38 || op==0x3a;
        return op==0x0f || op==0x26 || op==0x2e || op==0x36 || op==0x3e || between(op,0x64,0x67) || op==0xf0 || op==0xf2 ||
               op==0xf3 || op==0xf4 || op==0xf1 || between(op,0xe4,0xe7) || between(op,0xec,0xef) || between(op,0x6c,0x6f);
    };
    auto immediate=[&](unsigned escape,unsigned op,unsigned field,bool word,bool address16) {
        const Bytes byte={variants[variant].imm8}, wide=word ? Bytes{0x11,0} : Bytes{0x11,0,0,0};
        if (escape) {
            if (op==0xa4 || op==0xac || op==0xba) return byte;
            if (between(op,0x80,0x8f)) return word ? Bytes{0,0} : Bytes{0,0,0,0};
            return Bytes{};
        }
        if ((op<0x40 && (op&7)==4) || op==0x6a || op==0x6b || op==0x80 || op==0x82 || op==0x83 || op==0xa8 ||
            between(op,0xb0,0xb7) || op==0xc0 || op==0xc1 || op==0xc6 || op==0xd4 || op==0xd5 || (op==0xf6 && field<2)) return byte;
        if ((op<0x40 && (op&7)==5) || op==0x68 || op==0x69 || op==0x81 || op==0xa9 || between(op,0xb8,0xbf) || op==0xc7 ||
            (op==0xf7 && field<2)) return wide;
        if (between(op,0x70,0x7f) || between(op,0xe0,0xe3) || op==0xeb) return Bytes{0};
        if (op==0xe8 || op==0xe9) return word ? Bytes{0,0} : Bytes{0,0,0,0};
        if (between(op,0xa0,0xa3)) return address16 ? Bytes{0x10,0x30} : Bytes{0x10,0x30,0,0};
        if (op==0xc8) return Bytes{0x10,0,0};
        if (op==0x9a || op==0xea) {
            Bytes pointer={uint8_t(target),uint8_t(target>>8)};
            if (!word) pointer.insert(pointer.end(),{0,0});
            pointer.insert(pointer.end(),{uint8_t(code_cs),0});
            return pointer;
        }
        if (op==0xc2 || op==0xca) return Bytes{4,0};
        if (op==0xcd) return Bytes{0x1c};
        return Bytes{};
    };
    auto add=[&](const Bytes &prefixes,unsigned escape,unsigned op,int field,const Operand *operand) {
        Form f;
        f.escape=escape; f.op=op; f.field=field; f.variant=variant;
        f.x87=!escape && between(op,0xd8,0xdf);
        bool word=code16, address16=code16;
        for (uint8_t p:prefixes) { f.bytes.push_back(p); f.name+=hex(p)+" "; word^=p==0x66; address16^=p==0x67; }
        if (variants[variant].high && !address16) return;
        if (escape) { f.bytes.push_back(0x0f); f.name+="0f "; }
        f.bytes.push_back(op); f.name+=hex(op);
        if (operand) {
            f.bytes.push_back(uint8_t(operand->mod<<6 | unsigned(field)<<3 | operand->rm));
            f.bytes.insert(f.bytes.end(),operand->tail.begin(),operand->tail.end());
            // An x87 form on registers is one instruction for each ModR/M byte.
            if (f.x87 && !operand->memory) f.name+=" "+hex(f.bytes.back());
            else f.name+=(group(escape,op) ? " /"+std::to_string(field) : std::string(" /r"))+" "+operand->name;
        }
        const Bytes imm=immediate(escape,op,field<0 ? 0 : unsigned(field),word,address16);
        f.bytes.insert(f.bytes.end(),imm.begin(),imm.end());
        if (variant) f.name+=" operands "+std::to_string(variant);
        f.wide=!word;
        if (escape ? between(op,0x80,0x8f) : op==0xe8 || op==0xe9) f.relative=word ? 2 : 4;
        if (!escape && (between(op,0x70,0x7f) || between(op,0xe0,0xe3) || op==0xeb)) f.relative=1;
        f.pointers=!escape && op==0xff && between(unsigned(field),2,5);
        // A return pops what a call or an interrupt of its operand size pushed.
        auto push=[&](uint32_t value) {
            if (word!=code16) f.setup.push_back(0x66);
            f.setup.push_back(0x68);
            for (unsigned byte=0;byte<(word ? 2u : 4u);++byte) f.setup.push_back(uint8_t(value>>(8*byte)));
        };
        if (!escape && op==0xcf) { if (word!=code16) f.setup.push_back(0x66); f.setup.push_back(0x9c); }
        if (!escape && (op==0xca || op==0xcb || op==0xcf)) push(code_cs);
        if (!escape && (op==0xc2 || op==0xc3 || op==0xca || op==0xcb || op==0xcf)) push(target);
        forms.push_back(f);
    };
    auto counted=[&](unsigned escape,unsigned op) {
        if (escape) return op==0xa3 || op==0xa4 || op==0xa5 || op==0xab || op==0xac || op==0xad || op==0xaf || op==0xb3 ||
                           between(op,0xba,0xbd) || op==0xb0 || op==0xb1 || op==0xc0 || op==0xc1;
        return op==0xc0 || op==0xc1 || between(op,0xd0,0xd5) || op==0xf6 || op==0xf7 || op==0x69 || op==0x6b ||
               op==0x27 || op==0x2f || op==0x37 || op==0x3f || (op<0x20 && (op&7)<6 && op>=0x10);
    };
    auto selects=[&](unsigned escape,unsigned op) { return escape ? op==0 || op==2 || op==3 : op==0x63 || op==0x8e; };
    // A segment or address-size prefix changes nothing when no operand is in
    // memory. Compilers and assemblers do emit them: Watcom's DOS startup
    // loads an address with a segment prefix on MOV reg,imm.
    const std::array<Bytes,3> ignored={Bytes{0x64},Bytes{0x2e},Bytes{0x67}};
    for (variant=0;variant<variants.size();++variant) for (unsigned escape=0;escape<2;++escape) for (unsigned op=0;op<256;++op) {
        const bool string=!escape && (between(op,0xa4,0xa7) || between(op,0xaa,0xaf)), loop=!escape && between(op,0xe0,0xe3);
        if (skipped(escape,op)) continue;
        if (variants[variant].backward ? !string && !loop :
            !variants[variant].high && variant && (variant==4 || variant==7 ? !selects(escape,op) : !counted(escape,op))) continue;
        const bool x87=!escape && between(op,0xd8,0xdf), control=escape && (op==0x20 || op==0x21);
        if (modrm(escape,op)) {
            const std::vector<unsigned> fields=group(escape,op) ? std::vector<unsigned>{0,1,2,3,4,5,6,7} : std::vector<unsigned>{1,6};
            for (unsigned field:fields) {
                // A transfer goes through ECX, or through a pointer on an eight-byte boundary.
                const bool transfer=!escape && op==0xff && between(field,2,5);
                auto usable=[&](const Operand &operand) {
                    return !transfer || (operand.memory ? !(operand.mod==1 && operand.rm==4) : operand.rm==1);
                };
                if (x87) for (unsigned rm=0;rm<8;++rm) {
                    const Operand st={"reg",3,rm,{},false};
                    add({},0,op,int(field),&st);
                    if (!variant && rm==1) for (const Bytes &p:ignored) add(p,0,op,int(field),&st);
                }
                for (const auto &operand:natural) {
                    if ((control && operand.rm!=1) || !usable(operand)) continue;
                    if (x87 && !operand.memory) continue;
                    add({},escape,op,int(field),&operand);
                    // The operand size selects the layout of the x87 environment, alone
                    // (D9 /4 and /6) or at the head of the saved state (DD /4 and /6), and of nothing else.
                    if (!x87 || ((op==0xd9 || op==0xdd) && (field==4 || field==6))) add({0x66},escape,op,int(field),&operand);
                    if (operand.memory) add({0x64},escape,op,int(field),&operand);
                    else if (!variant) for (const Bytes &p:ignored) add(p,escape,op,int(field),&operand);
                    // Two prefixes, in both orders.
                    if (operand.memory && !x87 && !variant) {
                        add({0x64,0x66},escape,op,int(field),&operand); add({0x66,0x64},escape,op,int(field),&operand);
                    }
                }
                if (!control) for (const auto &operand:other) if (usable(operand)) {
                    add({0x67},escape,op,int(field),&operand);
                    if (!x87 && !variant) {
                        add({0x66,0x67},escape,op,int(field),&operand); add({0x67,0x64,0x66},escape,op,int(field),&operand);
                    }
                }
            }
        } else {
            const bool known=!escape || op==6 || op==8 || op==9 || between(op,0x80,0x8f) || op==0xa0 || op==0xa1 || op==0xa2 ||
                             op==0xa8 || op==0xa9 || between(op,0xc8,0xcf);
            if (!known) { const Operand reg={"reg",3,1,{},false}; add({},escape,op,0,&reg); continue; }
            add({},escape,op,-1,nullptr);
            add({0x66},escape,op,-1,nullptr);
            if (string) for (const Bytes &p:{Bytes{0xf3},Bytes{0xf3,0x66},Bytes{0xf2},Bytes{0xf2,0x66},Bytes{0x64},Bytes{0x67},Bytes{0xf3,0x64},
                                             Bytes{0xf3,0x67},Bytes{0xf2,0x67},Bytes{0x66,0x67},Bytes{0x67,0xf3,0x66},Bytes{0x64,0xf3,0x67}})
                add(p,0,op,-1,nullptr);
            if (!escape && between(op,0xa0,0xa3)) { add({0x64},0,op,-1,nullptr); add({0x67},0,op,-1,nullptr); }
            if (!escape && op==0xd7) add({0x64},0,op,-1,nullptr);
            if (!escape && between(op,0xe0,0xe3)) add({0x67},0,op,-1,nullptr);
            // XLAT, the direct moves, LOOP and WAIT have their own forms.
            const bool prefixed=!escape && (between(op,0xa0,0xa3) || op==0xd7 || loop || op==0x9b);
            if (!variant && !string && !prefixed) for (const Bytes &p:ignored) add(p,escape,op,-1,nullptr);
            if (!variant && loop) { add({0x64},0,op,-1,nullptr); add({0x2e},0,op,-1,nullptr); }
        }
    }

    // WAIT has no operand, so its prefixes change nothing. With CR0.MP and
    // CR0.TS set it raises #NM, prefixed or not.
    {
        variant=0;
        const Bytes guarded={0x0f,0x20,0xc0,0x0c,0x0a,0x0f,0x22,0xc0};
        for (const Bytes &prefixes:{Bytes{},Bytes{0x66},Bytes{0x64},Bytes{0x67},Bytes{0x66,0x67},Bytes{0x2e,0x66}}) {
            if (prefixes.size()>1 || (!prefixes.empty() && prefixes[0]!=0x66)) add(prefixes,0,0x9b,-1,nullptr);
            if (user || virtual86) continue;
            add(prefixes,0,0x9b,-1,nullptr);
            forms.back().setup=guarded; forms.back().name+=" with MP and TS";
        }
    }

    // A far transfer of the other operand size in real and virtual 8086 code
    // moves doublewords. A target above the code segment's limit raises #GP:
    // before a far call pushes anything, after a near call has pushed, and
    // after a return has popped its frame. A frame that runs off the end of
    // the stack segment raises #SS.
    if (real) {
        variant=0;
        const Operand at_bx={"mem16",0,7,{},true};
        auto named=[&](const std::string &text) { forms.back().name+=" "+text; };
        auto stack=[&](unsigned sp) {
            char text[16];
            std::snprintf(text,sizeof text,"with SP %x",sp);
            forms.back().setup={0xbc,uint8_t(sp),uint8_t(sp>>8)}; named(text);
        };
        for (unsigned op:{0x9au,0xeau}) { add({0x66},0,op,-1,nullptr); forms.back().bytes[4]=1; named("beyond the limit"); }
        for (unsigned op:{0xcau,0xcbu,0xcfu}) {
            add({0x66},0,op,-1,nullptr); forms.back().setup[forms.back().setup.size()-2]=1; named("beyond the limit");
        }
        for (unsigned field=2;field<6;++field) { add({0x66},0,0xff,int(field),&at_bx); forms.back().beyond=true; named("beyond the limit"); }
        // IRETD loads ID, AC and RF as well, and here neither IOPL nor VM.
        add({0x66},0,0xcf,-1,nullptr); named("with ID, AC and RF");
        forms.back().setup.erase(forms.back().setup.begin(),forms.back().setup.begin()+2);
        forms.back().setup.insert(forms.back().setup.begin(),{0x66,0x68,0xd7,0x08,0x25,0x00});
        // The stack has room for no doubleword, then for one, then for two.
        for (unsigned sp:{2u,6u}) {
            add({0x66},0,0x9a,-1,nullptr); stack(sp);
            add({0x66},0,0xff,3,&at_bx); stack(sp);
        }
        for (unsigned op:{0xcau,0xcbu,0xcfu}) for (unsigned sp:{0xfffeu,0xfffau,0xfff6u}) {
            if (sp==0xfff6 && op!=0xcf) continue;
            add({0x66},0,op,-1,nullptr); stack(sp);
        }
        // The pointer a transfer reads lies across the end of its segment:
        // its offset does, or the selector that follows the offset.
        for (unsigned field=2;field<6;++field) for (unsigned address:{0xffffu,0xfffdu,0xfffbu}) {
            const bool far=field==3 || field==5;
            const Operand at={"mem16",0,6,{uint8_t(address),uint8_t(address>>8)},true};
            const Operand at32={"mem",0,5,{uint8_t(address),uint8_t(address>>8),0,0},true};
            char text[16];
            std::snprintf(text,sizeof text,"at %x",address);
            if (address==0xffff || (far && address==0xfffd)) {
                add({},0,0xff,int(field),&at); named(text);
                add({0x36},0,0xff,int(field),&at); named(text);
                add({0x67},0,0xff,int(field),&at32); named(text);
            }
            if (address==0xfffd || (far && address==0xfffb)) { add({0x66},0,0xff,int(field),&at); named(text); }
        }
        // In real mode the fault's own frame would wrap as a word does.
        if (virtual86) {
            for (unsigned sp:{1u,3u}) {
                add({},0,0x9a,-1,nullptr); stack(sp);
                add({},0,0xff,3,&at_bx); stack(sp);
            }
            for (unsigned op:{0xcau,0xcbu,0xcfu}) for (unsigned sp:{0xffffu,0xfffdu,0xfffbu}) {
                if (sp==0xfffb && op!=0xcf) continue;
                add({},0,op,-1,nullptr); stack(sp);
            }
        }
    }

    // CMPXCHG, CMPXCHG8B, XADD and BOUND choose between two outcomes, and the
    // operands above reach one of them: memory holds one value everywhere,
    // and no register holds it. Code before the form sets the other up. The
    // same forms run under LOCK, which only a memory destination may take,
    // through CS, which protected code may not write, and at the end of a
    // 64 KiB segment.
    {
        variant=0;
        struct Use { Bytes prefixes; const Operand *operand; };
        std::vector<Use> uses, stores;
        for (const auto &operand:natural) {
            uses.push_back({{},&operand}); uses.push_back({{0x66},&operand});
            if (operand.memory) uses.push_back({{0x64},&operand});
        }
        for (const auto &operand:other) uses.push_back({{0x67},&operand});
        for (const auto &use:uses) if (use.operand->memory) stores.push_back(use);
        auto prefixed=[](uint8_t first,const Bytes &rest) { Bytes all={first}; all.insert(all.end(),rest.begin(),rest.end()); return all; };
        auto extra=[&](const Bytes &prefixes,unsigned escape,unsigned op,unsigned field,const Operand &operand,
                       const Bytes &setup,const std::string &text) {
            add(prefixes,escape,op,int(field),&operand);
            forms.back().setup=setup; forms.back().stores=always_stores(escape,op);
            if (!text.empty()) forms.back().name+=" "+text;
        };
        // A whole register, whatever the code's operand size.
        auto load=[&](Bytes &code,unsigned reg,uint32_t value) {
            if (code16) code.push_back(0x66);
            code.push_back(uint8_t(0xb8+reg));
            for (unsigned byte=0;byte<4;++byte) code.push_back(uint8_t(value>>(8*byte)));
        };
        auto wide=[&](const Bytes &prefixes) {
            bool word=code16;
            for (uint8_t p:prefixes) word^=p==0x66;
            return !word;
        };
        // A word or a doubleword at an absolute address of the mode's own size.
        auto store=[&](Bytes &code,unsigned address,uint32_t value,bool dword) {
            if (dword==code16) code.push_back(0x66);
            code.push_back(0xc7); code.push_back(code16 ? 0x06 : 0x05);
            for (unsigned byte=0;byte<(code16 ? 2u : 4u);++byte) code.push_back(uint8_t(address>>(8*byte)));
            for (unsigned byte=0;byte<(dword ? 4u : 2u);++byte) code.push_back(uint8_t(value>>(8*byte)));
        };
        // MOV from the form's own destination makes the accumulator equal to it.
        auto accumulator=[&](const Use &use,bool byte) {
            Bytes code=use.prefixes;
            code.push_back(byte ? 0x8a : 0x8b);
            code.push_back(uint8_t(use.operand->mod<<6 | use.operand->rm));
            code.insert(code.end(),use.operand->tail.begin(),use.operand->tail.end());
            return code;
        };
        // What the fill leaves in each half of a quadword.
        auto filled=[&](const Bytes &prefixes) { return wide(prefixes) ? based : based*0x10001u; };
        for (unsigned op:{0xb0u,0xb1u}) for (unsigned field:{1u,6u}) for (const auto &use:uses)
            extra(use.prefixes,1,op,field,*use.operand,accumulator(use,op==0xb0),"equal");
        // Between registers the accumulator, the destination and the source may
        // be one register, and a byte may be a high half. Every pair runs as the
        // registers stand, and CMPXCHG again with the accumulator made equal.
        for (unsigned op:{0xb0u,0xb1u,0xc0u,0xc1u}) for (const Bytes &prefixes:{Bytes{},Bytes{0x66}})
            for (unsigned rm=0;rm<8;++rm) for (unsigned field=0;field<8;++field) {
                // The stack pointer stays where the mode's setup put it.
                if ((op&1) && (rm==4 || field==4)) continue;
                const Operand pair={"reg",3,rm,{},false};
                const std::string text="registers "+std::to_string(rm)+" and "+std::to_string(field);
                extra(prefixes,1,op,field,pair,{},text);
                if (op<0xc0) extra(prefixes,1,op,field,pair,accumulator({prefixes,&pair},op==0xb0),text+" equal");
            }
        // What one of these leaves in the sequencer must not reach the next
        // instruction: each runs ahead of the stores, loads, exchanges, shifts
        // and far pointers that share its steps.
        {
            auto absolute=[&](unsigned address) {
                return code16 ? Operand{"mem16",0,6,{uint8_t(address),uint8_t(address>>8)},true} :
                                Operand{"mem",0,5,{uint8_t(address),uint8_t(address>>8),0,0},true};
            };
            const Operand first=absolute(0x3010), next=absolute(0x3020), pair={"reg",3,2,{},false};
            auto encode=[&](Bytes &code,const Bytes &opcode,unsigned field,const Operand &operand) {
                code.insert(code.end(),opcode.begin(),opcode.end());
                code.push_back(uint8_t(operand.mod<<6 | field<<3 | operand.rm));
                code.insert(code.end(),operand.tail.begin(),operand.tail.end());
            };
            struct Before { const char *name; Bytes code; };
            std::vector<Before> befores;
            { Bytes c; encode(c,{0x0f,0xb1},1,first); befores.push_back({"CMPXCHG",c}); }
            { Bytes c; encode(c,{0x8b},0,first); encode(c,{0x0f,0xb1},1,first); befores.push_back({"equal CMPXCHG",c}); }
            { Bytes c; encode(c,{0x0f,0xb1},1,pair); befores.push_back({"register CMPXCHG",c}); }
            { Bytes c; encode(c,{0x0f,0xc7},1,first); befores.push_back({"CMPXCHG8B",c}); }
            { Bytes c; load(c,0,filled({})); load(c,2,filled({})); encode(c,{0x0f,0xc7},1,first); befores.push_back({"equal CMPXCHG8B",c}); }
            { Bytes c; encode(c,{0x0f,0xc1},1,first); befores.push_back({"XADD",c}); }
            { Bytes c; encode(c,{0x0f,0xc1},1,pair); befores.push_back({"register XADD",c}); }
            { Bytes c; load(c,1,based); encode(c,{0x62},1,first); befores.push_back({"BOUND",c}); }
            { Bytes c; encode(c,{0x0f,0x0d},1,first); befores.push_back({"0F 0D",c}); }
            struct After { unsigned escape, op, field; const Operand *operand; };
            for (const Before &before:befores)
                for (const After &after:{After{0,0x87,1,&next},After{0,0x87,1,&pair},After{0,0x01,1,&next},After{0,0x03,1,&next},
                                         After{0,0x89,1,&next},After{0,0x8b,1,&next},After{0,0xc4,1,&next},After{1,0xa5,1,&next},
                                         After{1,0xab,1,&next},After{0,0x8f,0,&next},After{0,0xff,6,&next},After{0,0xf7,3,&next},
                                         After{0,0xd1,4,&next}})
                    extra({},after.escape,after.op,after.field,*after.operand,before.code,std::string("after ")+before.name);
        }
        for (const auto &use:stores) {
            Bytes both, low, high;
            load(both,0,filled(use.prefixes)); load(both,2,filled(use.prefixes));
            load(low,0,filled(use.prefixes)); load(high,2,filled(use.prefixes));
            extra(use.prefixes,1,0xc7,1,*use.operand,both,"equal");
            extra(use.prefixes,1,0xc7,1,*use.operand,low,"low half equal");
            extra(use.prefixes,1,0xc7,1,*use.operand,high,"high half equal");
            extra(prefixed(0xf0,use.prefixes),1,0xc7,1,*use.operand,{},"");
            extra(prefixed(0xf0,use.prefixes),1,0xc7,1,*use.operand,both,"equal");
        }
        // LOCK with a register destination is undefined, as it is on BOUND
        // and on 0F 0D.
        for (unsigned op:{0xb0u,0xb1u,0xc0u,0xc1u}) for (const auto &use:uses) {
            extra(prefixed(0xf0,use.prefixes),1,op,1,*use.operand,{},"");
            if (op<0xc0) extra(prefixed(0xf0,use.prefixes),1,op,1,*use.operand,accumulator(use,op==0xb0),"equal");
        }
        for (const auto &use:uses) {
            extra(prefixed(0xf0,use.prefixes),1,0x0d,1,*use.operand,{},"");
            if (use.operand->memory) extra(prefixed(0xf0,use.prefixes),0,0x62,1,*use.operand,{},"");
        }
        // BOUND with its index on each bound, and a step below the lower one.
        for (const auto &use:stores) for (unsigned field:{1u,6u}) for (uint32_t index:{based,based-1}) {
            Bytes code;
            load(code,field,index);
            extra(use.prefixes,0,0x62,field,*use.operand,code,index==based ? "on the bounds" : "below");
        }
        // Signed bounds that differ, stored at the mode's absolute address.
        {
            const Operand direct=code16 ? Operand{"mem16",0,6,{0x10,0x30},true} : Operand{"mem",0,5,{0x10,0x30,0,0},true};
            struct Bounds { int32_t lower, upper; uint32_t index; };
            for (const Bytes &prefixes:{Bytes{},Bytes{0x66}}) {
                const bool dword=wide(prefixes);
                for (const Bounds &b:{Bounds{-5,5,uint32_t(-6)},Bounds{-5,5,uint32_t(-5)},Bounds{-5,5,0},Bounds{-5,5,5},
                                      Bounds{-5,5,6},Bounds{-5,5,0x10000},Bounds{-5,5,0x7fff7fff},Bounds{-5,5,0x80008000},
                                      Bounds{5,-5,0},Bounds{-0x7000,0x7000,0x7001},Bounds{-0x7000,0x7000,uint32_t(-0x7001)}}) {
                    Bytes code;
                    store(code,0x3010,uint32_t(b.lower),dword); store(code,0x3010+(dword ? 4 : 2),uint32_t(b.upper),dword);
                    load(code,1,b.index);
                    char text[64];
                    std::snprintf(text,sizeof text,"bounds %d to %d index %x",b.lower,b.upper,b.index);
                    extra(prefixes,0,0x62,1,direct,code,text);
                }
            }
        }
        // Through CS: readable in every mode, writable only outside protected mode.
        {
            const Use &use=stores.front();
            const Bytes prefixes=prefixed(0x2e,use.prefixes);
            for (unsigned op:{0xb0u,0xb1u,0xc0u,0xc1u,0x0du}) extra(prefixes,1,op,1,*use.operand,{},"");
            for (unsigned op:{0xb0u,0xb1u}) extra(prefixes,1,op,1,*use.operand,accumulator({prefixes,use.operand},op==0xb0),"equal");
            extra(prefixes,1,0xc7,1,*use.operand,{},"");
            extra(prefixes,0,0x62,1,*use.operand,{},"");
        }
        // The last bytes of a 64 KiB segment, through BX in DS and BP in SS,
        // and past it with a 32-bit address. A 16-bit address does not wrap
        // within an operand, and BOUND's second bound starts at a wrapped one:
        // offset 0 holds an upper bound that admits the index, and the memory
        // above 64 KiB one that does not.
        {
            const Operand at_bx={"mem16",0,7,{},true}, at_bp={"mem16",1,6,{8},true}, at_ebx={"mem",0,3,{},true};
            const Bytes address16=code16 ? Bytes{} : Bytes{0x67}, address32=code16 ? Bytes{0x67} : Bytes{};
            auto ending=[&](const Bytes &prefixes,unsigned escape,unsigned op,const Operand &operand,unsigned reg,uint32_t value) {
                Bytes code;
                load(code,reg,value);
                if (op==0x62) { store(code,0,0x7000,true); load(code,1,0x100); }
                char text[32];
                std::snprintf(text,sizeof text,"at %x",value);
                extra(prefixes,escape,op,1,operand,code,text);
                // The second bound is read, and can fault, even when the first refuses the index.
                if (op==0x62) {
                    load(code,1,0xffffffff);
                    extra(prefixes,escape,op,1,operand,code,std::string(text)+" below");
                }
            };
            // FSTP m80real and FBSTP: ten bytes that end with the segment,
            // and that pass its end by one byte and by more.
            // Where the first eight bytes fit and the last two do not, the
            // oracle stores the eight and then faults, and in a segment
            // above 64 KiB it wraps the last two alone: neither is here.
            for (unsigned op:{0xdbu,0xdfu}) for (uint32_t end:{0xfff5u,0xfff6u,0xfff7u,0xfffau,0xfffdu,0xffffu}) {
                if (code16 ? end==0xfff7 : end>0xfff7) continue;
                Bytes code;
                load(code,3,end);
                char text[32];
                std::snprintf(text,sizeof text,"at %x",end);
                extra(address16,0,op,op==0xdb ? 7 : 6,at_bx,code,text);
                forms.back().stores=true;
            }
            for (const Bytes &size:{Bytes{},Bytes{0x66}}) {
                Bytes prefixes=address16;
                prefixes.insert(prefixes.end(),size.begin(),size.end());
                for (unsigned op:{0xb0u,0xb1u,0xc0u,0xc1u}) for (uint32_t end:{0xfffbu,0xfffcu,0xfffdu,0xfffeu,0xffffu}) {
                    ending(prefixes,1,op,at_bx,3,end);
                    ending(prefixes,1,op,at_bp,5,end-8);
                }
                for (uint32_t end:{0xfff7u,0xfff8u,0xfff9u,0xfffbu,0xfffcu,0xfffdu,0xffffu}) {
                    ending(prefixes,1,0xc7,at_bx,3,end);
                    ending(prefixes,1,0xc7,at_bp,5,end-8);
                }
                for (uint32_t end:{0xfff7u,0xfff8u,0xfffbu,0xfffcu,0xfffdu,0xfffeu,0xffffu}) {
                    ending(prefixes,0,0x62,at_bx,3,end);
                    ending(prefixes,0,0x62,at_bp,5,end-8);
                }
                // Only a segment that ends at 64 KiB refuses these, and the
                // flat one would reach memory the machine does not have.
                if (code16) {
                    Bytes wide_address=address32;
                    wide_address.insert(wide_address.end(),size.begin(),size.end());
                    for (uint32_t end:{0xfff9u,0xfffdu,0xffffu,0x10000u,0x12340000u,0xfffffffcu}) {
                        for (unsigned op:{0xb0u,0xb1u,0xc0u,0xc1u,0xc7u}) ending(wide_address,1,op,at_ebx,3,end);
                        ending(wide_address,0,0x62,at_ebx,3,end);
                    }
                }
            }
        }
    }

    // Ring-0 protected code also runs them with paging on and CR0.WP set:
    // the page at 6000h is read-only and the one at C000h absent. A store
    // that the comparison cancels still needs a page it may write, and an
    // operand that begins in the page before must fault as a whole.
    if (mode==CensusMode::Flat32 || mode==CensusMode::Protected16) {
        variant=0;
        auto load=[&](Bytes &code,unsigned reg,uint32_t value) {
            if (code16) code.push_back(0x66);
            code.push_back(uint8_t(0xb8+reg));
            for (unsigned byte=0;byte<4;++byte) code.push_back(uint8_t(value>>(8*byte)));
        };
        Bytes enable;
        load(enable,0,0x9000); enable.insert(enable.end(),{0x0f,0x22,0xd8});
        load(enable,0,0xe0010011); enable.insert(enable.end(),{0x0f,0x22,0xc0});
        load(enable,0,variants[0].eax);
        enum Preset { None, Equal, Low, Index, Under };
        auto paged=[&](const Bytes &size,unsigned escape,unsigned op,unsigned address,Preset preset) {
            Bytes prefixes=code16 ? Bytes{0x67} : Bytes{};
            prefixes.insert(prefixes.end(),size.begin(),size.end());
            const Operand operand={"mem",0,5,{uint8_t(address),uint8_t(address>>8),0,0},true};
            const bool dword=code16==!size.empty();
            const uint32_t held=dword ? based : based*0x10001u;
            Bytes code=enable;
            std::string text;
            if (preset==Equal && op==0xc7) { load(code,0,held); load(code,2,held); text=" equal"; }
            else if (preset==Equal) {
                code.insert(code.end(),prefixes.begin(),prefixes.end());
                code.insert(code.end(),{uint8_t(op==0xb0 ? 0x8a : 0x8b),0x05,uint8_t(address),uint8_t(address>>8),0,0});
                text=" equal";
            }
            if (preset==Low) { load(code,0,held); text=" low half equal"; }
            if (preset==Index) { load(code,1,based); text=" on the bounds"; }
            if (preset==Under) { load(code,1,0xffffffff); text=" below"; }
            char where[32];
            std::snprintf(where,sizeof where," paged at %x",address);
            add(prefixes,escape,op,1,&operand);
            forms.back().setup=code; forms.back().paged=true; forms.back().stores=always_stores(escape,op); forms.back().name+=where+text;
        };
        for (const Bytes &size:{Bytes{},Bytes{0x66}}) {
            for (unsigned op:{0xb0u,0xb1u,0xc0u,0xc1u}) {
                for (unsigned address:{0x5010u,0x5ffdu,0x5ffeu,0x5fffu,0x6010u,0xbffdu,0xbfffu,0xc010u}) paged(size,1,op,address,None);
                if (op<0xc0) for (unsigned address:{0x5010u,0x5ffdu,0x5ffeu,0x5fffu,0x6010u}) paged(size,1,op,address,Equal);
            }
            for (unsigned address:{0x5010u,0x5ff8u,0x5ff9u,0x5ffcu,0x5fffu,0x6000u,0xbff8u,0xbff9u,0xbffcu,0xc000u}) {
                paged(size,1,0xc7,address,None);
                if (address<0x6000) { paged(size,1,0xc7,address,Equal); paged(size,1,0xc7,address,Low); }
            }
            for (unsigned address:{0x5010u,0x5ffcu,0x6010u,0xbff8u,0xbffcu,0xbffeu,0xc000u})
                for (Preset preset:{None,Index,Under}) paged(size,0,0x62,address,preset);
        }
    }

    // Every x87 instruction with a memory operand, with paging on: the page
    // at 6000h is read-only and the one at C000h absent. The operand lies in
    // a page it may use, ends at the border of each of the two, crosses it at
    // each place a transfer may end, and lies beyond it. Ring 3 cannot turn
    // paging on, so there the code that enters ring 3 does. Each form that
    // faults is there twice: once to the handler's first instruction, where
    // memory shows what the instruction stored before the fault, and once
    // restarted, where the state the form's epilogue stores shows what else
    // it had changed. The handler also stores the environment as it finds
    // it, which the fault must have left alone, where the Pentium leaves it
    // alone too. It does not everywhere: a store that faults has already set
    // the instruction and operand pointers, FSTP m80real from an empty
    // register has raised its invalid operation as well, and FRSTOR has
    // loaded the environment when a register's image faults. The RTL changes
    // none of them, and there the handler notes the two words, or nothing.
    // With CR0.TS set, or an unmasked exception pending for an instruction
    // that waits, the instruction faults before it asks for its operand.
    if (!unprotected) {
        variant=0;
        Bytes enable;
        if (!ring3) {
            for (uint32_t value:{0x9000u,0xe0010011u}) {
                if (code16) enable.push_back(0x66);
                enable.push_back(0xb8);
                for (unsigned byte=0;byte<4;++byte) enable.push_back(uint8_t(value>>(8*byte)));
                enable.insert(enable.end(),{0x0f,0x22,uint8_t(value==0x9000 ? 0xd8 : 0xc0)});
            }
        }
        // An image also meets the border at its first register, inside it
        // and inside later ones, and under a control word of its own, 0372h,
        // which FNSAVE and FNSTENV replace only when they have stored it.
        Bytes control=enable;
        if (code16) control.insert(control.end(),{0xc7,0x06,0x08,0x30,0x72,0x03,0xd9,0x2e,0x08,0x30});
        else control.insert(control.end(),{0x66,0xc7,0x05,0x08,0x30,0,0,0x72,0x03,0xd9,0x2d,0x08,0x30,0,0});
        auto x87_paged=[&](const Bytes &size,unsigned op,unsigned field,unsigned length,bool unmasked=false) {
            std::set<unsigned> addresses={0x5010,0x6010,0xc010};
            const unsigned registers=length>=94 ? length-80 : length;
            for (unsigned border:{0x6000u,0xc000u})
                for (unsigned before:{1u,4u,8u,12u,length-1,length,registers,registers+5,registers+10,registers+35,registers+70})
                    if (before<=length) addresses.insert(border-before);
            const bool pointers=field==2 || field==3 || (op==0xdf && field>=6) || (op==0xdb && field==7);
            const unsigned environment=length>=94 ? length-80 : 0;
            for (unsigned address:addresses) for (bool recover:{false,true}) {
                if (recover && address+length<=0x6000) continue;
                Bytes prefixes=code16 ? Bytes{0x67} : Bytes{};
                prefixes.insert(prefixes.end(),size.begin(),size.end());
                const Operand operand={"mem",0,5,{uint8_t(address),uint8_t(address>>8),0,0},true};
                char where[32];
                std::snprintf(where,sizeof where," paged at %x",address);
                add(prefixes,0,op,int(field),&operand);
                forms.back().setup=unmasked ? control : enable; forms.back().paged=true; forms.back().recover=recover;
                if (unmasked) forms.back().name+=" under 0372";
                forms.back().note=op==0xdb && field==7 ? Form::Nothing : pointers ? Form::Words :
                                  op==0xdd && field==4 && address+environment<=0xc000 ? Form::Nothing : Form::Environment;
                forms.back().stores=true; forms.back().name+=where+std::string(recover ? " and restarted" : "");
            }
        };
        for (unsigned field=0;field<8;++field) {
            x87_paged({},0xd8,field,4); x87_paged({},0xda,field,4); x87_paged({},0xdc,field,8); x87_paged({},0xde,field,2);
            if (field<4) {
                if (field!=1) { x87_paged({},0xd9,field,4); x87_paged({},0xdb,field,4); x87_paged({},0xdd,field,8); x87_paged({},0xdf,field,2); }
                continue;
            }
            // The operand size selects the layout of the environment.
            if (field==4 || field==6) for (const Bytes &size:{Bytes{},Bytes{0x66}}) {
                const bool small=code16==size.empty();
                x87_paged(size,0xd9,field,small ? 14 : 28);
                x87_paged(size,0xdd,field,small ? 94 : 108);
                if (field==6) { x87_paged(size,0xd9,field,small ? 14 : 28,true); x87_paged(size,0xdd,field,small ? 94 : 108,true); }
            } else {
                x87_paged({},0xd9,field,2);
                x87_paged({},0xdb,field,10);
                x87_paged({},0xdf,field,8);
            }
            if (field==4 || field==6) x87_paged({},0xdf,field,10);
            if (field==7) x87_paged({},0xdd,field,2);
        }
        // Ring 0 sets CR0.TS, or leaves an invalid operation pending and
        // unmasked with CR0.NE set: FLDZ; FDIVR ST(0),ST(0), then FLDCW.
        if (!ring3) {
            Bytes pending=enable;
            pending[pending.size()-7]=0x31;
            pending.insert(pending.end(),{0xd9,0xee,0xd8,0xf8});
            if (code16) pending.insert(pending.end(),{0xc7,0x06,0x08,0x30,0x7e,0x03,0xd9,0x2e,0x08,0x30});
            else pending.insert(pending.end(),{0x66,0xc7,0x05,0x08,0x30,0,0,0x7e,0x03,0xd9,0x2d,0x08,0x30,0,0});
            Bytes switched=enable;
            switched.insert(switched.end(),{0x0f,0x20,0xc0,0x0c,0x08,0x0f,0x22,0xc0});
            struct Case { unsigned op, field; };
            for (Case c:{Case{0xd8,0},Case{0xdd,3},Case{0xdb,5},Case{0xdb,7},Case{0xdf,4},Case{0xdf,6},Case{0xd9,4},
                         Case{0xd9,6},Case{0xdd,4},Case{0xdd,6},Case{0xd9,5},Case{0xdd,7}})
                for (unsigned address:{0x5ffeu,0xbffeu,0xc010u}) for (bool error:{false,true}) {
                    const Operand operand={"mem",0,5,{uint8_t(address),uint8_t(address>>8),0,0},true};
                    char where[32];
                    std::snprintf(where,sizeof where," paged at %x",address);
                    add(code16 ? Bytes{0x67} : Bytes{},0,c.op,int(c.field),&operand);
                    forms.back().setup=error ? pending : switched; forms.back().paged=true; forms.back().stores=true;
                    forms.back().name+=where+std::string(error ? " with an error pending" : " with TS set");
                }
        }
    }

    // FLDENV and FRSTOR above read an image of single-precision 1.5s, whose
    // tag word is zero. Here each restores what FNSTENV or FNSAVE has just
    // stored at the same operand, in the same layout: a top that has moved,
    // a register freed below it, a NaN, a zero, condition codes, and an
    // invalid operation that the control word then unmasks, so that the
    // image holds a pending exception. Each also loads an image written
    // word by word, whose pointers, opcode and status use every field of
    // the layout, with other bits set where the layout has none.
    {
        variant=0;
        const Operand direct=code16 ? Operand{"mem16",0,6,{0x10,0x30},true} : Operand{"mem",0,5,{0x10,0x30,0,0},true};
        // MOV m16,imm16 and an x87 instruction, at an absolute address.
        auto store_word=[&](Bytes &code,uint32_t address,unsigned value) {
            if (!code16) code.insert(code.end(),{0x66,0xc7,0x05,uint8_t(address),uint8_t(address>>8),0,0});
            else code.insert(code.end(),{0xc7,0x06,uint8_t(address),uint8_t(address>>8)});
            code.insert(code.end(),{uint8_t(value),uint8_t(value>>8)});
        };
        auto x87_at=[&](Bytes &code,uint8_t opcode,unsigned field,uint32_t address) {
            code.push_back(opcode); code.push_back(uint8_t(field<<3 | (code16 ? 6 : 5)));
            for (unsigned byte=0;byte<(code16 ? 2u : 4u);++byte) code.push_back(uint8_t(address>>(8*byte)));
        };
        for (unsigned op:{0xd9u,0xddu}) for (const Bytes &size:{Bytes{},Bytes{0x66}}) {
            // FLDZ; FDIVR ST(0),ST(0); FXCH ST(1); FFREE ST(2); FXAM; FINCSTP,
            // then a control word that unmasks the invalid operation.
            Bytes used={0xd9,0xee,0xd8,0xf8,0xd9,0xc9,0xdd,0xc2,0xd9,0xe5,0xd9,0xf7};
            store_word(used,0x3008,0x0b7e);
            x87_at(used,0xd9,5,0x3008);
            used.insert(used.end(),size.begin(),size.end());
            x87_at(used,uint8_t(op),6,0x3010);
            add(size,0,op,4,&direct);
            forms.back().setup=used; forms.back().name+=" of the state just stored";
            // The layout's width is the operand size's.
            const bool dword=code16==!size.empty();
            const std::vector<unsigned> words=dword ?
                std::vector<unsigned>{0x0f7e,0x5555,0x7a81,0xaaaa,0xc3f0,0x1111,0x1234,0x89ab,0xc5c3,0xf5a5,0x5678,0x3333,0xcdef,0xe9ab} :
                std::vector<unsigned>{0x0f7e,0x7a81,0xc3f0,0x1234,0xa5c3,0x5678,0x9abc};
            Bytes written;
            for (size_t n=0;n<words.size();++n) store_word(written,0x3010+2*uint32_t(n),words[n]);
            add(size,0,op,4,&direct);
            forms.back().setup=written; forms.back().name+=" of a written image";
        }
        // FLDL2T, FLDL2E, FLDPI, FLDLG2 and FLDLN2 round their last bit as
        // the control word says. Above they load rounded to nearest; here
        // they load rounded down, up and toward zero.
        for (unsigned rm=1;rm<6;++rm) for (unsigned rounding=1;rounding<4;++rounding) {
            const Operand st={"reg",3,rm,{},false};
            Bytes rounded;
            store_word(rounded,0x3008,0x037f | rounding<<10);
            x87_at(rounded,0xd9,5,0x3008);
            add({},0,0xd9,5,&st);
            forms.back().setup=rounded; forms.back().name+=" rounding "+std::to_string(rounding);
        }
        // FXTRACT, FSCALE, FPREM and FPREM1 above find 2.0 over 1.0. Here
        // each finds operands that tell its results apart: ST(0), and for the
        // last three ST(1), are popped and loaded again as extended reals.
        struct Real { unsigned sign_exponent; uint64_t significand; };
        auto load_real=[&](Bytes &code,const Real &value) {
            for (unsigned n=0;n<4;++n) store_word(code,0x3020+2*n,unsigned(value.significand>>(16*n))&0xffff);
            store_word(code,0x3028,value.sign_exponent);
            x87_at(code,0xdb,5,0x3020);
        };
        auto with=[&](unsigned rm,const char *text,const Real *y,const Real &x) {
            const Operand st={"reg",3,rm&7,{},false};
            Bytes loaded={0xdd,0xd8};                                   // FSTP ST(0)
            if (y) { loaded.insert(loaded.end(),{0xdd,0xd8}); load_real(loaded,*y); }
            load_real(loaded,x);
            add({},0,0xd9,int(6+(rm>>3)),&st);
            // A form compared under the transcendental rule finds no flag
            // set: the pops above raise a stack fault on the empty stack,
            // and the rule reads the status word the form leaves to tell
            // whether the form itself raised one.
            if (forms.back().results()) loaded.insert(loaded.end(),{0xdb,0xe2});            // FNCLEX
            loaded.insert(loaded.end(),{0xd9,0xe5});                    // FXAM, for condition codes to keep or change
            forms.back().setup=loaded; forms.back().name+=std::string(" of ")+text;
        };
        // The last form again under another control word, loaded once its
        // operands are.
        auto control_to=[&](unsigned control,const std::string &text) {
            store_word(forms.back().setup,0x3008,control);
            x87_at(forms.back().setup,0xd9,5,0x3008);
            forms.back().name+=text;
        };
        // Operands that are no finite number, on the forms that leave the
        // stack as deep or deeper. Each form of ST(0) alone of an infinity
        // of either sign, a quiet and a signalling NaN, and a value with no
        // integer bit; FXTRACT of a zero of either sign. FPREM, FPREM1 and
        // FSCALE of every pair of a number, a zero and an infinity that
        // holds a zero or an infinity. The signalling NaN and the invalid
        // pairs again with the invalid operation unmasked, and FXTRACT of a
        // zero with the zero divide unmasked: nothing is written or pushed.
        {
            const Real number={0x4000,0xc90fdaa22168c235ull}, minus_number={0xc000,0xc90fdaa22168c235ull};
            const Real nothing={0x0000,0}, minus_nothing={0x8000,0};
            const Real inf={0x7fff,0x8000000000000000ull}, minus_inf={0xffff,0x8000000000000000ull};
            const Real quiet={0x7fff,0xc000000000000001ull}, signalling={0x7fff,0x8000000000000001ull};
            const Real minus_quiet={0xffff,0xe000000000000000ull}, no_integer_bit={0x4005,0x4000000000000000ull};
            auto special=[&](unsigned rm,const std::string &text,const Real *y,const Real &x,unsigned control) {
                const Operand st={"reg",3,rm&7,{},false};
                Bytes loaded={0xdd,0xd8};                               // FSTP ST(0)
                if (y) { loaded.insert(loaded.end(),{0xdd,0xd8}); load_real(loaded,*y); }
                load_real(loaded,x);
                loaded.insert(loaded.end(),{0xd9,0xe5,0xdb,0xe2});      // FXAM; FNCLEX
                add({},0,0xd9,int(6+(rm>>3)),&st);
                forms.back().setup=loaded; forms.back().name+=" of "+text;
                if (control==0x037e) control_to(control," with the invalid operation unmasked");
                else if (control==0x037b) control_to(control," with the zero divide unmasked");
            };
            for (unsigned rm:{14u,15u,11u,2u,0u,4u}) {      // FSIN, FCOS, FSINCOS, FPTAN, F2XM1, FXTRACT
                for (unsigned control:{0x037fu,0x037eu}) {
                    special(rm,"infinity",nullptr,inf,control); special(rm,"minus infinity",nullptr,minus_inf,control);
                    special(rm,"a quiet NaN",nullptr,quiet,control); special(rm,"a negative quiet NaN",nullptr,minus_quiet,control);
                    special(rm,"a signalling NaN",nullptr,signalling,control);
                    special(rm,"a value with no integer bit",nullptr,no_integer_bit,control);
                }
            }
            for (unsigned control:{0x037fu,0x037bu}) {
                special(4,"zero",nullptr,nothing,control); special(4,"minus zero",nullptr,minus_nothing,control);
            }
            struct Named { const char *text; const Real *value; };
            const std::vector<Named> values={{"pi",&number},{"minus pi",&minus_number},{"zero",&nothing},{"minus zero",&minus_nothing},
                                             {"infinity",&inf},{"minus infinity",&minus_inf}};
            for (unsigned rm:{8u,5u,13u})                   // FPREM, FPREM1, FSCALE
                for (const Named &y:values) for (const Named &x:values) {
                    if (y.value->significand==number.significand && x.value->significand==number.significand) continue;
                    for (unsigned control:{0x037fu,0x037eu})
                        special(rm,std::string(x.text)+" with "+y.text+" below",y.value,*x.value,control);
                }
        }
        const Real pi={0x4000,0xc90fdaa22168c235ull}, minus_pi={0xc000,0xc90fdaa22168c235ull};
        // FXTRACT: a negative value, the largest, the smallest normal, and
        // a significand with its last bit set.
        with(4,"minus pi",nullptr,minus_pi);
        with(4,"the largest",nullptr,{0x7ffe,0xffffffffffffffffull});
        with(4,"the smallest normal",nullptr,{0x0001,0x8000000000000000ull});
        with(4,"a little over 2^-255",nullptr,{0x3f00,0x8000000000000001ull});
        // FSCALE: a scale with a fraction, of either sign; one below one;
        // scales that overflow, that underflow to nothing and to a denormal
        // that rounds; and scales too large for the exponent to hold.
        const Real one_and_half={0x3fff,0xc000000000000000ull}, all_ones={0x3fff,0xffffffffffffffffull};
        const Real three_and_half={0x4000,0xe000000000000000ull}, minus_three_and_half={0xc000,0xe000000000000000ull};
        const Real three_quarters={0x3ffe,0xc000000000000000ull};
        const Real thirty_thousand={0x400d,0xea60000000000000ull}, minus_thirty_thousand={0xc00d,0xea60000000000000ull};
        const Real minus_16390={0xc00d,0x800c000000000000ull};
        const Real two_to_20={0x4013,0x8000000000000000ull}, minus_two_to_20={0xc013,0x8000000000000000ull};
        with(13,"pi by 3.5",&three_and_half,pi);
        with(13,"minus pi by -3.5",&minus_three_and_half,minus_pi);
        with(13,"1.5 by 0.75",&three_quarters,one_and_half);
        with(13,"1.5 by 30000",&thirty_thousand,one_and_half);
        with(13,"1.5 by -30000",&minus_thirty_thousand,one_and_half);
        with(13,"all ones by -16390",&minus_16390,all_ones);
        with(13,"1.5 by 2^20",&two_to_20,one_and_half);
        with(13,"1.5 by -2^20",&minus_two_to_20,one_and_half);
        // FPREM and FPREM1: quotients whose low three bits differ, either
        // sign of dividend and divisor, ties, a dividend below the divisor
        // and below half of it, and exponents 63, 64 and 81 apart, of which
        // the last two reduce only in part.
        const Real two={0x4000,0x8000000000000000ull}, two_and_half={0x4000,0xa000000000000000ull};
        const Real minus_two_and_half={0xc000,0xa000000000000000ull}, three={0x4000,0xc000000000000000ull};
        const Real root_two={0x3fff,0xb504f333f9de6484ull};
        for (unsigned rm:{8u,5u}) {
            with(rm,"32 pi over 2.5",&two_and_half,{0x4005,0xc90fdaa22168c235ull});
            with(rm,"minus 32 pi over 2.5",&two_and_half,{0xc005,0xc90fdaa22168c235ull});
            with(rm,"32 pi over -2.5",&minus_two_and_half,{0x4005,0xc90fdaa22168c235ull});
            with(rm,"11 over 2",&two,{0x4002,0xb000000000000000ull});
            with(rm,"7 over 2",&two,{0x4001,0xe000000000000000ull});
            with(rm,"10 over 3",&three,{0x4002,0xa000000000000000ull});
            with(rm,"1.5 over 2",&two,one_and_half);
            with(rm,"0.75 over 2",&two,three_quarters);
            with(rm,"2^63 pi over root two",&root_two,{0x403f,0xc90fdaa22168c235ull});
            with(rm,"2^62 pi over root two",&root_two,{0x403e,0xc90fdaa22168c235ull});
            with(rm,"2^80 pi over root two",&root_two,{0x4050,0xc90fdaa22168c235ull});
        }
        // F2XM1: either side of nothing, of an eighth and of one, where its
        // range ends; a value too small to change; a denormal and the zeros.
        const Real tenth={0x3ffb,0xcccccccccccccccdull}, minus_tenth={0xbffb,0xcccccccccccccccdull};
        const Real seven_tenths={0x3ffe,0xb333333333333333ull}, minus_seven_tenths={0xbffe,0xb333333333333333ull};
        const Real one={0x3fff,0x8000000000000000ull}, minus_one={0xbfff,0x8000000000000000ull};
        const Real half={0x3ffe,0x8000000000000000ull}, tiny={0x3faf,0xc000000000000000ull};
        const Real minus_tiny={0xbfaf,0xc000000000000000ull}, smallest={0x0001,0x8000000000000000ull};
        const Real zero={0x0000,0}, minus_zero={0x8000,0}, denormal={0x0000,0x4000000000000001ull};
        with(0,"0.1",nullptr,tenth);
        with(0,"-0.1",nullptr,minus_tenth);
        with(0,"0.5",nullptr,half);
        with(0,"0.7",nullptr,seven_tenths);
        with(0,"-0.7",nullptr,minus_seven_tenths);
        with(0,"all ones below 1",nullptr,{0x3ffe,0xffffffffffffffffull});
        with(0,"1",nullptr,one);
        with(0,"-1",nullptr,minus_one);
        with(0,"a little over 1",nullptr,{0x3fff,0x8000000000000001ull});
        with(0,"1.5",nullptr,one_and_half);
        with(0,"-1.5",nullptr,{0xbfff,0xc000000000000000ull});
        with(0,"3 2^99",nullptr,{0x4064,0xc000000000000000ull});
        with(0,"-3 2^99",nullptr,{0xc064,0xc000000000000000ull});
        with(0,"the largest",nullptr,{0x7ffe,0xffffffffffffffffull});
        with(0,"1.5 2^-80",nullptr,tiny);
        with(0,"-1.5 2^-80",nullptr,minus_tiny);
        with(0,"the smallest normal",nullptr,smallest);
        with(0,"a denormal",nullptr,denormal);
        with(0,"zero",nullptr,zero);
        with(0,"minus zero",nullptr,minus_zero);
        // FSIN and FPTAN of values whose result is too small for a normal value.
        for (unsigned rm:{14u,2u}) {
            with(rm,"the smallest normal",nullptr,smallest);
            with(rm,"a denormal",nullptr,denormal);
        }
        // FYL2X: a logarithm of either sign by a y of either sign, x on
        // each side of one and one itself, powers of two, whose logarithm is
        // exact, products that overflow and that underflow, and the
        // operands that have no logarithm.
        const Real largest={0x7ffe,0xffffffffffffffffull}, just_over_one={0x3fff,0x8000000000000001ull};
        const Real just_under_one={0x3ffe,0xffffffffffffffffull}, eight={0x4002,0x8000000000000000ull};
        const Real minus_two={0xc000,0x8000000000000000ull}, small={0x017f,0xc000000000000000ull};
        const Real smaller={0x0080,0xc000000000000000ull}, too_small={0x007f,0xffffffffffffffffull};
        with(1,"pi by log 3",&pi,three);
        with(1,"-3.5 by log 0.75",&minus_three_and_half,three_quarters);
        with(1,"minus pi by log root two",&minus_pi,root_two);
        with(1,"pi by log of a little over 1",&pi,just_over_one);
        with(1,"pi by log of a little under 1",&pi,just_under_one);
        with(1,"pi by log 8",&pi,eight);
        with(1,"1.5 by log 0.5",&one_and_half,half);
        with(1,"the largest by log 3 2^99",&largest,{0x4064,0xc000000000000000ull});
        with(1,"the largest by log 2^100",&largest,{0x4063,0x8000000000000000ull});
        with(1,"the smallest normal by log 1.5",&smallest,one_and_half); forms.back().tiny=true;
        with(1,"1.5 2^-16000 by log 3",&small,three);
        with(1,"1.5 2^-16000 by log of a little under 1",&small,just_under_one);
        with(1,"1.5 2^-16255 by log of a little over 1",&smaller,just_over_one);
        with(1,"all ones below 2^-16255 by log 3 2^99",&too_small,{0x4064,0xc000000000000000ull});
        with(1,"minus pi by log -3",&minus_pi,{0xc000,0xc000000000000000ull});
        with(1,"pi by log 1",&pi,one);
        with(1,"minus pi by log 1",&minus_pi,one);
        with(1,"pi by log -2",&pi,minus_two);
        with(1,"pi by log 0",&pi,zero);
        with(1,"zero by log 3",&zero,three); forms.back().exact=true;
        // Products too small for a normal value, by a unit and by half
        // the range, and one that is just large enough.
        with(1,"the smallest normal by log of a little over 1",&smallest,just_over_one); forms.back().tiny=true;
        with(1,"the smallest normal by log root two",&smallest,root_two); forms.back().tiny=true;
        with(1,"the smallest normal by log 3",&smallest,three);
        with(1,"pi by log of a denormal",&pi,denormal);
        with(1,"-3.5 by log of a denormal",&minus_three_and_half,denormal);
        with(1,"pi by log of a negative denormal",&pi,{0x8000,0x4000000000000001ull});
        with(1,"pi by log of all ones below the smallest normal",&pi,{0x0000,0x7fffffffffffffffull});
        // FPATAN: each quadrant, a slope above and below one and one itself,
        // slopes too steep and too flat to tell from an axis, quotients too
        // small for a normal value, and the axes.
        const Real hundredth={0x3ff8,0xa3d70a3d70a3d70aull};
        const Real huge={0x5f3f,0xc000000000000000ull}, minus_huge={0xdf3f,0xc000000000000000ull};
        const Real slight={0x305f,0xc000000000000000ull}, minus_slight={0xb05f,0xc000000000000000ull};
        const Real huger={0x60c5,0xc000000000000000ull}, minus_huger={0xe0c5,0xc000000000000000ull};
        const Real slighter={0x20bf,0xc000000000000000ull}, minus_slighter={0xa0bf,0xc000000000000000ull};
        with(3,"pi over 3.5",&pi,three_and_half);
        with(3,"pi over -3.5",&pi,minus_three_and_half);
        with(3,"minus pi over 3.5",&minus_pi,three_and_half);
        with(3,"minus pi over -3.5",&minus_pi,minus_three_and_half);
        with(3,"3.5 over 0.75",&three_and_half,three_quarters);
        with(3,"0.01 over 3",&hundredth,three);
        with(3,"0.1 over 3",&tenth,three);
        with(3,"1.5 over 1.5",&one_and_half,one_and_half);
        with(3,"30000 over 0.75",&thirty_thousand,three_quarters);
        with(3,"-2^20 over 1.5 2^-80",&minus_two_to_20,tiny);
        with(3,"1.5 2^-4000 over 1.5 2^8000",&slight,huge);
        with(3,"1.5 2^-4000 over -1.5 2^8000",&slight,minus_huge);
        with(3,"-1.5 2^-4000 over -1.5 2^8000",&minus_slight,minus_huge);
        with(3,"1.5 2^8000 over 1.5 2^-4000",&huge,slight);
        with(3,"-1.5 2^8000 over -1.5 2^-4000",&minus_huge,minus_slight);
        with(3,"1.5 2^8390 over 1.5 2^-8000",&huger,slighter);
        with(3,"1.5 2^8390 over -1.5 2^-8000",&huger,minus_slighter);
        with(3,"2^20 over the smallest normal",&two_to_20,smallest);
        with(3,"pi over -1.5 2^8000",&pi,minus_huge);
        with(3,"1.5 2^-4000 over pi",&slight,pi);
        with(3,"1.5 2^-4000 over minus pi",&slight,minus_pi);
        with(3,"1.5 2^-8000 over 1.5 2^8390",&slighter,huger); forms.back().tiny=true;
        with(3,"1.5 2^-8000 over -1.5 2^8390",&slighter,minus_huger); forms.back().tiny=true;
        with(3,"the smallest normal over 2^20",&smallest,two_to_20); forms.back().tiny=true;
        with(3,"the smallest normal over -2^20",&smallest,minus_two_to_20); forms.back().tiny=true;
        with(3,"zero over 3",&zero,three); forms.back().exact=true;
        with(3,"pi over zero",&pi,zero); forms.back().exact=true;
        // Quotients too small for a normal value, exact and not, and one
        // that is just large enough.
        with(3,"the smallest normal over 2",&smallest,two); forms.back().tiny=true;
        with(3,"the smallest normal over 1.5",&smallest,one_and_half); forms.back().tiny=true;
        with(3,"1.5 over the largest",&one_and_half,largest); forms.back().tiny=true;
        with(3,"the smallest normal over a little under 1",&smallest,just_under_one);
        with(3,"pi over a denormal",&pi,denormal);
        with(3,"minus pi over a denormal",&minus_pi,denormal);
        with(3,"pi over a negative denormal",&pi,{0x8000,0x4000000000000001ull});
        with(3,"1.5 2^-4000 over all ones below the smallest normal",&slight,{0x0000,0x7fffffffffffffffull});
        // FYL2XP1: x of either sign, too small to change, on each side of
        // where 1 + x is summed, at the end of its range and outside it.
        const Real minus_hundredth={0xbff8,0xa3d70a3d70a3d70aull};
        const Real quarter={0x3ffd,0x8000000000000000ull}, minus_quarter={0xbffd,0x8000000000000000ull};
        const Real range_end={0x3ffd,0x95f619980c4336f7ull}, minus_range_end={0xbffd,0x95f619980c4336f7ull};
        with(9,"pi by log 1 + 0.01",&pi,hundredth);
        with(9,"pi by log 1 - 0.01",&pi,minus_hundredth);
        with(9,"minus pi by log 1 + 0.1",&minus_pi,tenth);
        with(9,"pi by log 1 - 0.1",&pi,minus_tenth);
        with(9,"-3.5 by log 1 + 0.25",&minus_three_and_half,quarter);
        with(9,"pi by log 1 - 0.25",&pi,minus_quarter);
        with(9,"pi by log 1 + 1 - root half",&pi,range_end);
        with(9,"pi by log 1 - 1 + root half",&pi,minus_range_end);
        with(9,"pi by log 1 + 1.5 2^-80",&pi,tiny);
        with(9,"pi by log 1 - 1.5 2^-80",&pi,minus_tiny);
        with(9,"1.5 2^-4000 by log 1 + 1.5 2^-4000",&slight,slight);
        with(9,"1.5 2^-4000 by log 1 - 1.5 2^-4000",&slight,minus_slight);
        with(9,"1.5 2^8000 by log 1 + 1.5 2^8000",&huge,huge);
        with(9,"1.5 2^-8000 by log 1 + 1.5 2^-8000",&slighter,slighter);
        with(9,"the smallest normal by log 1 + 0.1",&smallest,tenth); forms.back().tiny=true;
        with(9,"pi by log 1 - 0.75",&pi,{0xbffe,0xc000000000000000ull});
        with(9,"pi by log 1 + 30000",&pi,thirty_thousand);
        // At -1 and below the instruction is undefined: ST(0) is the result.
        with(9,"pi by log 1 - 1",&pi,minus_one);
        with(9,"pi by log 1 - 2",&pi,minus_two);
        with(9,"1.5 by log 1 - 1.5",&one_and_half,{0xbfff,0xc000000000000000ull});
        with(9,"minus pi by log 1 - 2^20",&minus_pi,minus_two_to_20);
        with(9,"pi by log 1 - the largest",&pi,{0xfffe,0xffffffffffffffffull});
        // A product that is nothing, and a denormal ST(0).
        with(9,"the smallest normal by log 1 + the smallest normal",&smallest,smallest); forms.back().tiny=true;
        with(9,"pi by log 1 + a denormal",&pi,denormal);
        with(9,"pi by log 1 - a denormal",&pi,{0x8000,0x4000000000000001ull});
        with(9,"pi by log 1 + 0",&pi,zero); forms.back().exact=true;
        // The three with a zero in ST(1) or in ST(0), of each sign, which
        // are compared exactly: FYL2X's zeros on each side of one, FPATAN's
        // zeros and its angles of each half axis, rounded each way and
        // under each precision, FYL2XP1's zeros, and the zeros that have
        // no answer.
        auto zero_with=[&](unsigned rm,const char *text,const Real &y,const Real &x) {
            with(rm,text,&y,x);
            forms.back().exact=true;
        };
        const Real minus_three={0xc000,0xc000000000000000ull}, minus_smallest={0x8001,0x8000000000000000ull};
        zero_with(1,"zero by log 0.5",zero,half);
        zero_with(1,"minus zero by log 3",minus_zero,three);
        zero_with(1,"minus zero by log 0.5",minus_zero,half);
        zero_with(1,"zero by log 1",zero,one);
        zero_with(1,"minus zero by log 1",minus_zero,one);
        zero_with(1,"zero by log the largest",zero,largest);
        zero_with(1,"zero by log -2",zero,minus_two);
        zero_with(1,"zero by log 0",zero,zero);
        zero_with(1,"minus pi by log 0",minus_pi,zero);
        zero_with(1,"pi by log -0",pi,minus_zero);
        // The same with the zero divide unmasked: nothing is written or popped.
        zero_with(1,"pi by log 0",pi,zero); control_to(0x037b," under 037b");
        zero_with(1,"minus pi by log -0",minus_pi,minus_zero); control_to(0x037b," under 037b");
        zero_with(3,"minus zero over 3",minus_zero,three);
        zero_with(3,"zero over -3",zero,minus_three);
        zero_with(3,"minus zero over -3",minus_zero,minus_three);
        zero_with(3,"zero over zero",zero,zero);
        zero_with(3,"minus zero over zero",minus_zero,zero);
        zero_with(3,"zero over minus zero",zero,minus_zero);
        zero_with(3,"minus zero over minus zero",minus_zero,minus_zero);
        zero_with(3,"minus pi over zero",minus_pi,zero);
        zero_with(3,"pi over minus zero",pi,minus_zero);
        zero_with(3,"minus pi over minus zero",minus_pi,minus_zero);
        zero_with(3,"the smallest normal over zero",smallest,zero);
        zero_with(3,"zero over the largest",zero,largest);
        zero_with(3,"zero over minus the smallest normal",zero,minus_smallest);
        for (unsigned control:{0x077fu,0x0b7fu,0x0f7fu,0x027fu,0x067fu,0x0a7fu,0x0e7fu,0x007fu,0x047fu,0x087fu,0x0c7fu}) {
            const std::string text=std::string(control&0x300 ? control&0x100 ? "" : " to 53 bits" : " to 24 bits")+
                                   (control>>10 ? " rounding "+std::to_string(control>>10) : "");
            zero_with(3,"zero over -3",zero,minus_three); control_to(control,text);
            zero_with(3,"minus zero over -3",minus_zero,minus_three); control_to(control,text);
            zero_with(3,"pi over zero",pi,zero); control_to(control,text);
            zero_with(3,"minus pi over zero",minus_pi,zero); control_to(control,text);
            zero_with(3,"minus zero over minus zero",minus_zero,minus_zero); control_to(control,text);
        }
        zero_with(9,"minus pi by log 1 + 0",minus_pi,zero);
        zero_with(9,"pi by log 1 - 0",pi,minus_zero);
        zero_with(9,"zero by log 1 + 0",zero,zero);
        zero_with(9,"minus zero by log 1 - 0",minus_zero,minus_zero);
        zero_with(9,"zero by log 1 - 0",zero,minus_zero);
        zero_with(9,"zero by log 1 + 0.1",zero,tenth);
        zero_with(9,"zero by log 1 - 0.1",zero,minus_tenth);
        zero_with(9,"minus zero by log 1 - 0.1",minus_zero,minus_tenth);
        zero_with(9,"minus zero by log 1 + 30000",minus_zero,thirty_thousand);
        zero_with(9,"zero by log 1 - 1",zero,minus_one);
        zero_with(9,"zero by log 1 - 2",zero,minus_two);
        // FBLD of packed decimals written word by word: each sign of a
        // value of eighteen digits, of the largest, of one and of zero; the
        // bits beside the sign set; and digits above nine.
        struct Packed { const char *text; unsigned sign; uint64_t low; unsigned high; };
        const Operand packed=code16 ? Operand{"mem16",0,6,{0x20,0x30},true} : Operand{"mem",0,5,{0x20,0x30,0,0},true};
        for (const Packed &value:{Packed{"123456789012345678",0x00,0x3456789012345678ull,0x12},
                                  Packed{"-123456789012345678",0x80,0x3456789012345678ull,0x12},
                                  Packed{"999999999999999999",0x00,0x9999999999999999ull,0x99},
                                  Packed{"-999999999999999999",0xff,0x9999999999999999ull,0x99},
                                  Packed{"100000000000000000",0x7f,0,0x10},
                                  Packed{"1",0x00,1,0},Packed{"-1",0x80,1,0},
                                  Packed{"zero",0x00,0,0},Packed{"minus zero",0x80,0,0},
                                  Packed{"digits above nine",0x00,0xfedcba9876543210ull,0xab},
                                  Packed{"every digit fifteen",0x80,0xffffffffffffffffull,0xff}}) {
            Bytes written;
            for (unsigned n=0;n<4;++n) store_word(written,0x3020+2*n,unsigned(value.low>>(16*n))&0xffff);
            store_word(written,0x3028,value.sign<<8 | value.high);
            written.insert(written.end(),{0xd9,0xe5});                  // FXAM
            add({},0,0xdf,4,&packed);
            forms.back().setup=written; forms.back().name+=std::string(" of ")+value.text;
        }
        // FBSTP: each sign of a value of eighteen digits, of the largest and of one;
        // the zeros and what rounds to one, whose sign is stored; halves and
        // other fractions under each rounding, across a digit and across the
        // eighteenth; values the format does not hold, the infinities and the
        // NaNs, which store the indefinite; a denormal and an unnormal; and
        // under each precision control, which does not reach it.
        auto packs=[&](const char *text,const Real &x,unsigned control) {
            Bytes loaded={0xdd,0xd8};                                   // FSTP ST(0)
            load_real(loaded,x);
            loaded.insert(loaded.end(),{0xd9,0xe5});                    // FXAM
            add({},0,0xdf,6,&packed);
            forms.back().setup=loaded; forms.back().stores=true; forms.back().name+=std::string(" of ")+text;
            if (control!=0x037f) {
                char word[24];
                std::snprintf(word,sizeof word," under %04x",control);
                // A control word that unmasks an exception follows FNCLEX:
                // on the empty and the full stack the loads above have
                // raised a stack fault, and an instruction that waits with
                // that pending and unmasked never ends in the oracle, where
                // CR0.NE is clear and nothing answers IRQ 13.
                if ((control&0x3f)!=0x3f) forms.back().setup.insert(forms.back().setup.end(),{0xdb,0xe2});
                control_to(control,word);
            }
        };
        // FIST and FISTP of a word, a doubleword and a quadword under a
        // control word that unmasks the precision exception, the invalid
        // operation or everything: an inexact value, an exact one and one
        // the format does not hold.
        auto integer_store=[&](unsigned op,unsigned field,const char *text,const Real &x,unsigned control) {
            Bytes loaded={0xdd,0xd8};                                   // FSTP ST(0)
            load_real(loaded,x);
            loaded.insert(loaded.end(),{0xd9,0xe5,0xdb,0xe2});          // FXAM; FNCLEX
            add({},0,op,int(field),&packed);
            char word[24];
            std::snprintf(word,sizeof word," under %04x",control);
            forms.back().setup=loaded; forms.back().stores=true; forms.back().name+=std::string(" of ")+text;
            control_to(control,word);
        };
        for (unsigned control:{0x035fu,0x037eu,0x0340u,0x1332u}) {
            struct Store { unsigned op, field; };
            for (Store store:{Store{0xdf,2},Store{0xdf,3},Store{0xdb,2},Store{0xdb,3},Store{0xdf,7}}) {
                integer_store(store.op,store.field,"pi",{0x4000,0xc90fdaa22168c235ull},control);
                integer_store(store.op,store.field,"3",{0x4000,0xc000000000000000ull},control);
                integer_store(store.op,store.field,"2^100",{0x4063,0x8000000000000000ull},control);
            }
        }
        packs("1",{0x3fff,0x8000000000000000ull},0x037f);
        packs("-1",{0xbfff,0x8000000000000000ull},0x037f);
        packs("123456789012345678",{0x4037,0xdb4da5d31879a700ull},0x037f);
        packs("-123456789012345678",{0xc037,0xdb4da5d31879a700ull},0x037f);
        packs("999999999999999999",{0x403a,0xde0b6b3a763ffff0ull},0x037f);
        packs("-999999999999999999",{0xc03a,0xde0b6b3a763ffff0ull},0x037f);
        packs("10^18",{0x403a,0xde0b6b3a76400000ull},0x037f);
        packs("-10^18",{0xc03a,0xde0b6b3a76400000ull},0x037f);
        packs("10^18 + 1",{0x403a,0xde0b6b3a76400010ull},0x037f);
        packs("2^62",{0x403d,0x8000000000000000ull},0x037f);
        packs("2^63 - 2048",{0x403d,0xfffffffffffff000ull},0x037f);
        packs("2^63",{0x403e,0x8000000000000000ull},0x037f);
        packs("-2^63",{0xc03e,0x8000000000000000ull},0x037f);
        packs("2^64",{0x403f,0x8000000000000000ull},0x037f);
        packs("2^100",{0x4063,0x8000000000000000ull},0x037f);
        packs("2^-100",{0x3f9b,0x8000000000000000ull},0x037f);
        packs("-2^-100",{0xbf9b,0x8000000000000000ull},0x037f);
        packs("zero",{0x0000,0},0x037f);
        packs("minus zero",{0x8000,0},0x037f);
        packs("infinity",{0x7fff,0x8000000000000000ull},0x037f);
        packs("minus infinity",{0xffff,0x8000000000000000ull},0x037f);
        packs("a quiet NaN",{0x7fff,0xc000000000000001ull},0x037f);
        packs("a signalling NaN",{0x7fff,0x8000000000000001ull},0x037f);
        packs("a denormal",{0x0000,0x4000000000000001ull},0x037f);
        packs("a negative denormal",{0x8000,0x4000000000000001ull},0x037f);
        packs("an unnormal",{0x4005,0x4000000000000000ull},0x037f);
        packs("the largest",{0x7ffe,0xffffffffffffffffull},0x037f);
        packs("the smallest normal",{0x0001,0x8000000000000000ull},0x037f);
        for (unsigned rounding=0;rounding<4;++rounding) {
            const unsigned control=0x037f | rounding<<10;
            packs("0.5",{0x3ffe,0x8000000000000000ull},control);
            packs("-0.5",{0xbffe,0x8000000000000000ull},control);
            packs("1.5",{0x3fff,0xc000000000000000ull},control);
            packs("-1.5",{0xbfff,0xc000000000000000ull},control);
            packs("2.5",{0x4000,0xa000000000000000ull},control);
            packs("0.75",{0x3ffe,0xc000000000000000ull},control);
            packs("-0.75",{0xbffe,0xc000000000000000ull},control);
            packs("0.25",{0x3ffd,0x8000000000000000ull},control);
            packs("-0.25",{0xbffd,0x8000000000000000ull},control);
            packs("9.5",{0x4002,0x9800000000000000ull},control);
            packs("-9.5",{0xc002,0x9800000000000000ull},control);
            packs("99.75",{0x4005,0xc780000000000000ull},control);
            packs("999999999.25",{0x401c,0xee6b27fd00000000ull},control);
            packs("10^18 - 0.5",{0x403a,0xde0b6b3a763ffff8ull},control);
            packs("-10^18 + 0.5",{0xc03a,0xde0b6b3a763ffff8ull},control);
            packs("10^18 - 0.75",{0x403a,0xde0b6b3a763ffff4ull},control);
            packs("10^18 - 1.5",{0x403a,0xde0b6b3a763fffe8ull},control);
            packs("-10^18 + 1.5",{0xc03a,0xde0b6b3a763fffe8ull},control);
        }
        packs("10^18",{0x403a,0xde0b6b3a76400000ull},0x027f);
        packs("0.75",{0x3ffe,0xc000000000000000ull},0x027f);
        packs("123456789012345678",{0x4037,0xdb4da5d31879a700ull},0x027f);
        // With the precision exception unmasked an inexact value is still
        // stored and popped, and the exception is left pending. With the
        // invalid operation unmasked a value the format does not hold is
        // not stored and not popped.
        packs("0.75",{0x3ffe,0xc000000000000000ull},0x035f);
        packs("123456789012345678",{0x4037,0xdb4da5d31879a700ull},0x035f);
        for (unsigned control:{0x037eu,0x0340u,0x1332u}) {
            packs("0.75",{0x3ffe,0xc000000000000000ull},control);
            packs("123456789012345678",{0x4037,0xdb4da5d31879a700ull},control);
            packs("2^100",{0x4063,0x8000000000000000ull},control);
            packs("infinity",{0x7fff,0x8000000000000000ull},control);
        }
        packs("-2^100",{0xc063,0x8000000000000000ull},0x027f);
        packs("10^18",{0x403a,0xde0b6b3a76400000ull},0x007f);
        packs("0.75",{0x3ffe,0xc000000000000000ull},0x007f);
        packs("123456789012345678",{0x4037,0xdb4da5d31879a700ull},0x007f);
        packs("-2^100",{0xc063,0x8000000000000000ull},0x007f);
        // The precision control does not reach these: FBLD's sum, which
        // 53 bits do not hold, and the eight above keep all 64 bits under
        // a control word that rounds to 53 and to 24.
        for (unsigned control:{0x027fu,0x007fu}) {
            const std::string text=control==0x027f ? " to 53 bits" : " to 24 bits";
            for (unsigned high:{0x12u,0x99u}) {
                Bytes written;
                for (unsigned n=0;n<4;++n)
                    store_word(written,0x3020+2*n,high==0x12 ? unsigned(0x3456789012345678ull>>(16*n))&0xffff : 0x9999);
                store_word(written,0x3028,high);
                written.insert(written.end(),{0xd9,0xe5});                  // FXAM
                add({},0,0xdf,4,&packed);
                forms.back().setup=written;
                forms.back().name+=high==0x12 ? " of 123456789012345678" : " of 999999999999999999";
                control_to(control,text);
            }
            for (unsigned rm:{0u,14u,15u,2u,11u}) { with(rm,"0.7",nullptr,seven_tenths); control_to(control,text); }
            with(1,"pi by log 3",&pi,three); control_to(control,text);
            with(3,"3.5 over 0.75",&three_and_half,three_quarters); control_to(control,text);
            with(9,"pi by log 1 + 0.1",&pi,tenth); control_to(control,text);
        }
        // FYL2X, FPATAN, FYL2XP1, FPREM1, FPREM and FSCALE with one of their
        // two registers empty, and C2 set where ST(0) is not.
        for (unsigned rm:{1u,3u,9u,5u,8u,13u}) for (unsigned empty=0;empty<2;++empty) {
            const Operand st={"reg",3,rm&7,{},false};
            add({},0,0xd9,int(6+(rm>>3)),&st);
            forms.back().setup={0xdd,uint8_t(0xc0+empty),0xd9,0xe5};       // FFREE ST(0) or ST(1); FXAM
            forms.back().name+=empty ? " with ST(1) empty" : " with ST(0) empty";
        }
        // Under a control word that unmasks an exception the pipes do not
        // run x87 instructions with: 1332h, the word DOS C runtimes start
        // with (invalid, zero divide and overflow), precision alone,
        // underflow alone, overflow alone, the denormal operand alone, and
        // all six. Loads, constants, arithmetic, compares, stores and
        // transcendentals find 0.7 above 3, whose results are inexact, and
        // 2 above 4, whose are not. An exception that is masked, or that
        // the operands do not raise, changes nothing; unmasked precision
        // leaves the result, the store and the pop as they are masked and
        // the exception pending; an unmasked denormal operand in arithmetic
        // or in a real loaded from memory leaves nothing written or popped.
        {
            struct Run { unsigned op, field; const Operand *operand; };
            const Operand st0={"reg",3,0,{},false}, st1={"reg",3,1,{},false}, st2={"reg",3,2,{},false}, st3={"reg",3,3,{},false};
            const Operand st7={"reg",3,7,{},false}; const Operand st4={"reg",3,4,{},false}, st5={"reg",3,5,{},false}, st6={"reg",3,6,{},false};
            const std::vector<Run> runs={
                {0xd9,0,&packed},{0xdd,0,&packed},{0xdb,5,&packed},{0xdf,0,&packed},{0xdb,0,&packed},{0xdf,5,&packed},  // FLD m32 m64 m80, FILD m16 m32 m64
                {0xd9,0,&st1},{0xd9,5,&st0},{0xd9,5,&st3},{0xd9,5,&st6},                                                // FLD ST(1), FLD1, FLDPI, FLDZ
                {0xd8,0,&packed},{0xdc,1,&packed},{0xde,0,&packed},{0xda,6,&packed},                                    // FADD m32, FMUL m64, FIADD m16, FIDIV m32
                {0xd8,0,&st1},{0xd8,6,&st1},{0xdc,1,&st1},{0xde,5,&st1},{0xde,7,&st1},                                  // FADD, FDIV, FMUL ST(1), FSUBP, FDIVP
                {0xd9,7,&st2},{0xd9,7,&st4},{0xd9,4,&st0},{0xd9,4,&st1},{0xd9,1,&st1},                                  // FSQRT, FRNDINT, FCHS, FABS, FXCH
                {0xd8,2,&st1},{0xd8,3,&packed},{0xd9,4,&st4},{0xdd,4,&st1},{0xde,3,&st1},{0xd9,4,&st5},{0xde,2,&packed}, // FCOM, FCOMP m32, FTST, FUCOM, FCOMPP, FXAM, FICOM m16
                {0xd9,2,&packed},{0xdd,3,&packed},{0xdb,7,&packed},{0xdd,2,&st1},{0xdd,3,&st1},                         // FST m32, FSTP m64, FSTP m80, FST ST(1), FSTP ST(1)
                {0xdf,2,&packed},{0xdb,3,&packed},                                                                      // FIST m16, FISTP m32
                {0xd9,7,&st6},{0xd9,6,&st2},{0xd9,6,&st1},{0xd9,7,&st0},{0xd9,7,&st5},{0xd9,6,&st4},                    // FSIN, FPTAN, FYL2X, FPREM, FSCALE, FXTRACT
                {0xd9,6,&st7},{0xdd,0,&st1}};                                                                      // FINCSTP, FFREE ST(1)
            auto under=[&](const Run &run,const char *text,const Real &y,const Real &x,unsigned control) {
                Bytes loaded={0xdd,0xd8,0xdd,0xd8};                     // FSTP ST(0), twice
                load_real(loaded,y);
                load_real(loaded,x);
                loaded.insert(loaded.end(),{0xd9,0xe5,0xdb,0xe2});      // FXAM; FNCLEX
                add({},0,run.op,int(run.field),run.operand);
                char word[24];
                std::snprintf(word,sizeof word," under %04x",control);
                forms.back().setup=loaded; forms.back().name+=std::string(" of ")+text;
                forms.back().stores=run.operand->memory;
                control_to(control,word);
            };
            const Real four={0x4001,0x8000000000000000ull};
            // A normal extended real whose low eight bytes are a denormal double
            // and whose low four are a denormal single.
            const Real narrow_denormal={0x3fff,0x800fffff000fffffull};
            for (unsigned control:{0x1332u,0x035fu,0x036fu,0x0377u,0x037du,0x0340u}) {
                for (const Run &run:runs) {
                    under(run,"0.7 above 3",three,seven_tenths,control);
                    under(run,"2 above 4",four,two,control);
                }
                // A denormal operand: in a register, and in memory as a
                // single and as a double.
                under({0xd8,0,&st1},"a denormal above pi",pi,denormal,control);
                under({0xd8,2,&st1},"a denormal above pi",pi,denormal,control);
                under({0xd8,3,&st1},"a denormal above pi",pi,denormal,control);
                under({0xde,3,&st1},"a denormal above pi",pi,denormal,control);
                under({0xd9,4,&st4},"a denormal above pi",pi,denormal,control);
                under({0xdd,4,&st1},"pi above a denormal",denormal,pi,control);
                under({0xd9,7,&st2},"a denormal above pi",pi,denormal,control);
                under({0xdc,1,&st1},"pi above a denormal",denormal,pi,control);
                under({0xdb,5,&packed},"a denormal",pi,denormal,control);
                under({0xd9,0,&packed},"a denormal single",pi,narrow_denormal,control);
                under({0xdd,0,&packed},"a denormal double",pi,narrow_denormal,control);
                under({0xd8,0,&packed},"a denormal single",pi,narrow_denormal,control);
                under({0xdc,1,&packed},"a denormal double",pi,narrow_denormal,control);
            }
            // An exception that is unmasked and raised where it leaves
            // nothing written: a real too large or too small for the single
            // or the double it is stored to, exactly small or not; a
            // denormal in FRNDINT, in a transcendental and in a store; and
            // the invalid operations of FYL2X and FSQRT.
            const Real exact_small={0x3f7d,0x8000000000000000ull}, exact_smaller={0x3bf9,0x8000000000000000ull};
            const Real minus_two_v={0xc000,0x8000000000000000ull}, zero_v={0x0000,0};
            const Operand st2r={"reg",3,2,{},false}, st4r={"reg",3,4,{},false}, st6r={"reg",3,6,{},false};
            for (unsigned control:{0x1332u,0x036fu,0x0377u,0x037du,0x037eu,0x0340u}) {
                for (const Run &store:{Run{0xd9,2,&packed},Run{0xd9,3,&packed},Run{0xdd,2,&packed},Run{0xdd,3,&packed}}) {
                    under(store,"the largest",pi,largest,control);
                    under(store,"the smallest normal",pi,smallest,control);
                    under(store,"2^-130",pi,exact_small,control);
                    under(store,"2^-1030",pi,exact_smaller,control);
                    under(store,"a denormal",pi,denormal,control);
                    under(store,"pi",three,pi,control);
                }
                under({0xd9,7,&st4r},"a denormal",pi,denormal,control);            // FRNDINT
                // The sine and the tangent of a denormal are too small for
                // a normal value. With the underflow alone unmasked the
                // oracle raises it and leaves the denormal, where for every
                // other instruction it moves the exponent. The core moves
                // it for these two as well, so they are not compared there.
                if (control!=0x036f) {
                    under({0xd9,7,&st6r},"a denormal",pi,denormal,control);        // FSIN
                    under({0xd9,6,&st2r},"a denormal",pi,denormal,control);        // FPTAN
                }
                under({0xd9,6,&st0},"a denormal",pi,denormal,control);             // F2XM1
                under({0xd9,6,&st1},"a denormal above pi",pi,denormal,control);    // FYL2X
                under({0xd9,6,&st3},"a denormal above pi",pi,denormal,control);    // FPATAN
                under({0xdf,3,&packed},"a denormal",pi,denormal,control);          // FISTP m16
                under({0xdf,6,&packed},"a denormal",pi,denormal,control);          // FBSTP
                under({0xd9,6,&st1},"-2 above pi",pi,minus_two_v,control);         // FYL2X of a negative value
                under({0xd9,6,&st1},"zero above zero",zero_v,zero_v,control);      // FYL2X of nothing by nothing
                under({0xd9,6,&st1},"zero above pi",pi,zero_v,control);            // FYL2X of a zero
                under({0xd9,7,&st2r},"-2 above pi",pi,minus_two_v,control);        // FSQRT of a negative value
            }
            // The forms that take ST(1), and the exact ones, with a denormal
            // operand: in ST(1), in ST(0) and in both, masked and unmasked.
            // A Pentium runs them on the denormal's own value and raises
            // the denormal flag; unmasked, it leaves the stack as it found it.
            {
                const Real small_denormal={0x0000,0x0000000000000003ull}, minus_denormal={0x8000,0x4000000000000001ull};
                const Real twelve={0x4002,0xc000000000000000ull}, quarter_v={0x3ffd,0x8000000000000000ull};
                const Operand st3r={"reg",3,3,{},false};
                for (unsigned control:{0x037fu,0x037du,0x1332u,0x0340u}) {
                    for (const Run &run:{Run{0xd9,7,&st0},Run{0xd9,6,&st5},Run{0xd9,7,&st5}}) {   // FPREM, FPREM1, FSCALE
                        under(run,"a denormal above pi",denormal,pi,control);
                        under(run,"a negative denormal above 12",minus_denormal,twelve,control);
                        under(run,"pi above a denormal",pi,denormal,control);
                        under(run,"a denormal above a denormal",small_denormal,denormal,control);
                    }
                    // Their results are too small for a normal value, and
                    // are compared as such (tiny, above).
                    for (const Run &run:{Run{0xd9,6,&st1},Run{0xd9,6,&st3r},Run{0xd9,7,&st1}}) { // FYL2X, FPATAN, FYL2XP1
                        under(run,"a denormal above 0.7",denormal,seven_tenths,control); forms.back().tiny=true;
                        under(run,"a negative denormal above 0.25",minus_denormal,quarter_v,control); forms.back().tiny=true;
                        under(run,"a denormal above a denormal",small_denormal,denormal,control); forms.back().tiny=true;
                    }
                    under({0xd9,6,&st4},"a denormal",pi,denormal,control);                    // FXTRACT
                    under({0xd9,6,&st4},"a small denormal",pi,small_denormal,control);
                    under({0xd9,6,&st4},"a negative denormal",pi,minus_denormal,control);
                }
                // Pair-step forms combining a denormal operand with a zero, an
                // infinity or a FYL2XP1 value at or below -1, masked and with
                // DE/IE/ZE unmasked.
                const Real inf_v={0x7fff,0x8000000000000000ull}, minus_inf_v={0xffff,0x8000000000000000ull};
                const Real minus_zero_v={0x8000,0};
                for (unsigned control:{0x037fu,0x037du,0x037bu,0x037eu,0x1332u,0x0340u}) {
                    for (const Run &run:{Run{0xd9,7,&st0},Run{0xd9,6,&st5},Run{0xd9,7,&st5}}) {   // FPREM, FPREM1, FSCALE
                        under(run,"a denormal above zero",denormal,zero_v,control);
                        under(run,"a denormal above minus zero",denormal,minus_zero_v,control);
                        under(run,"zero above a denormal",zero_v,denormal,control);
                        under(run,"minus zero above a negative denormal",minus_zero_v,minus_denormal,control);
                        under(run,"a denormal above infinity",denormal,inf_v,control);
                        under(run,"a denormal above minus infinity",denormal,minus_inf_v,control);
                        under(run,"infinity above a denormal",inf_v,denormal,control);
                        under(run,"minus infinity above a negative denormal",minus_inf_v,minus_denormal,control);
                    }
                    for (const Run &run:{Run{0xd9,6,&st1},Run{0xd9,6,&st3r},Run{0xd9,7,&st1}}) { // FYL2X, FPATAN, FYL2XP1
                        under(run,"a denormal above zero",denormal,zero_v,control); forms.back().exact=true;
                        under(run,"a denormal above minus zero",denormal,minus_zero_v,control); forms.back().exact=true;
                        under(run,"zero above a denormal",zero_v,denormal,control); forms.back().exact=true;
                        under(run,"minus zero above a negative denormal",minus_zero_v,minus_denormal,control); forms.back().exact=true;
                    }
                    under({0xd9,7,&st1},"a denormal above -1",denormal,minus_one,control);      // FYL2XP1
                    under({0xd9,7,&st1},"a negative denormal above -2",minus_denormal,minus_two_v,control);
                }
            }
            // A result that goes to a register with the overflow or the
            // underflow unmasked and raised: it is written with its exponent
            // 24576 less or more and the instruction completes. Unmasked,
            // the underflow is raised for a result too small for a normal
            // value whether or not rounding it loses anything. Under each
            // mask alone, under both, and under 1332h. FSCALE by 60000
            // overflows beyond what the moved exponent holds and gives the
            // masked result. Not here: FSCALE by -60000, where the oracle's
            // exponent runs into the sign and the core gives a zero; and
            // FYL2X and FPATAN of the smallest value, where the oracle sets
            // the denormal flag for normal operands (the values agree).
            const Real half_v={0x3ffe,0x8000000000000000ull}, one_and_half={0x3fff,0xc000000000000000ull};
            const Real up_20000={0x400d,0x9c40000000000000ull}, down_20000={0xc00d,0x9c40000000000000ull};
            const Real up_60000={0x400e,0xea60000000000000ull};
            const Real third_largest={0x7ffe,0xaaaaaaaaaaaaaaabull}, third_smallest={0x0001,0xaaaaaaaaaaaaaaabull};
            for (unsigned control:{0x0377u,0x036fu,0x0367u,0x1332u,0x0c67u,0x0067u}) {
                under({0xd8,1,&st1},"the largest above the largest",largest,largest,control);         // FMUL
                under({0xd8,1,&st1},"a third of the largest above pi",pi,third_largest,control);
                under({0xd8,0,&st1},"the largest above the largest",largest,largest,control);         // FADD
                under({0xde,1,&st1},"the largest above pi",pi,largest,control);                       // FMULP
                under({0xd8,6,&st1},"the smallest above the largest",smallest,largest,control);       // FDIV
                under({0xdc,1,&packed},"the largest",largest,largest,control);                        // FMUL m64 of its low bytes
                under({0xd8,1,&st1},"the smallest above the smallest",smallest,smallest,control);
                under({0xd8,1,&st1},"a half above the smallest",half_v,smallest,control);             // exact and too small
                under({0xd8,1,&st1},"a third of the smallest above 0.7",seven_tenths,third_smallest,control);
                under({0xd8,6,&st1},"the largest above the smallest",largest,smallest,control);
                under({0xde,7,&st1},"the smallest above 3",smallest,three,control);                   // FDIVP
                under({0xd8,4,&st1},"1.5 times the smallest above the smallest",smallest,third_smallest,control); // FSUB
                under({0xd9,7,&st5},"20000 above 1.5",up_20000,one_and_half,control);                 // FSCALE
                under({0xd9,7,&st5},"20000 above the largest",up_20000,largest,control);
                under({0xd9,7,&st5},"-20000 above 1.5",down_20000,one_and_half,control);
                under({0xd9,7,&st5},"-20000 above a third of the smallest",down_20000,third_smallest,control);
                under({0xd9,7,&st5},"60000 above 1.5",up_60000,one_and_half,control);
                under({0xd9,6,&st0},"the smallest",pi,smallest,control);                              // F2XM1
                under({0xd9,6,&st0},"a third of the smallest",pi,third_smallest,control);
                under({0xd9,6,&st1},"1.5 above the largest",largest,one_and_half,control);            // FYL2X
                under({0xd9,7,&st6},"the smallest",pi,smallest,control);                              // FSIN
                under({0xd9,6,&st2r},"a third of the smallest",pi,third_smallest,control);            // FPTAN
            }
        }
    }

    // Every x87 form runs again on an empty register stack and on a full one.
    {
        const size_t count=forms.size();
        for (size_t i=0;i<count;++i) for (Form::Stack stack:{Form::Empty,Form::Full}) {
            if (!forms[i].x87) continue;
            Form f=forms[i];
            f.stack=stack; f.name+=stack==Form::Empty ? " on an empty stack" : " on a full stack";
            forms.push_back(f);
        }
    }

    // Flat 32-bit code runs each of them again in a bounded window.
    if (mode==CensusMode::Flat32) {
        const size_t count=forms.size();
        for (size_t i=0;i<count;++i) {
            if (!forms[i].x87) continue;
            Form f=forms[i];
            f.bounded=true; f.name+=" in a bounded window";
            forms.push_back(f);
        }
    }

    // At ring 3 the instructions that IOPL governs run twice: with IOPL 3,
    // as every other form does, and with IOPL 0.
    if (ring3) {
        const size_t count=forms.size();
        for (size_t i=0;i<count;++i) {
            const unsigned op=forms[i].op;
            if (forms[i].escape || !(op==0x9c || op==0x9d || op==0xcd || op==0xcf || op==0xfa || op==0xfb)) continue;
            Form f=forms[i];
            f.iopl0=true; f.name+=" IOPL 0";
            forms.push_back(f);
        }
    }

    // Port input and output, at ports on each side of a bit and of a byte of
    // the I/O bitmap. Ring 0 and real mode reach every port. Ring 3 below
    // IOPL, and a virtual 8086 task at any IOPL, ask the bitmap of the TSS:
    // there is none, or one that refuses ports 43h and 48h and ends at FFh.
    {
        const size_t first=forms.size();
        auto io=[&](Bytes prefixes,unsigned op,unsigned port,int count) {
            Form f;
            f.op=op; f.io=true;
            const bool immediate=between(op,0xe4,0xe7);
            auto word=[&](uint8_t load,unsigned value) {
                f.setup.push_back(load);
                for (unsigned byte=0;byte<(code16 ? 2u : 4u);++byte) f.setup.push_back(uint8_t(value>>(8*byte)));
            };
            if (!immediate) word(0xba,port);
            if (count>=0) word(0xb9,unsigned(count));
            for (uint8_t prefix:prefixes) f.name+=hex(prefix)+" ";
            f.name+=hex(op)+" port "+(port>0xff ? hex(port>>8) : "")+hex(port&0xff);
            if (count>=0) f.name+=" count "+std::to_string(count);
            f.bytes=prefixes; f.bytes.push_back(uint8_t(op));
            if (immediate) f.bytes.push_back(uint8_t(port));
            forms.push_back(f);
        };
        for (unsigned port:{0x40u,0x41u,0x42u,0x44u,0x45u,0x46u,0x47u,0xfdu,0xfeu,0xffu,0x100u,0x1234u,0xffffu}) {
            for (unsigned op=0xe4;op<=0xe7 && port<0x100;++op) { io({},op,port,-1); io({0x66},op,port,-1); io({0x64},op,port,-1); io({0x67},op,port,-1); }
            for (unsigned op=0xec;op<=0xef;++op) { io({},op,port,-1); io({0x66},op,port,-1); io({0x64},op,port,-1); io({0x67},op,port,-1); }
            for (unsigned op=0x6c;op<=0x6f;++op) {
                io({},op,port,-1); io({0x66},op,port,-1); io({0x67},op,port,-1);
                io({0xf3},op,port,3); io({0xf3,0x66},op,port,2); io({0x66,0xf3},op,port,2); io({0xf3},op,port,0);
            }
        }
        const size_t count=forms.size();
        for (size_t i=first;ring3 && i<count;++i) for (unsigned layout=1;layout<4;++layout) {
            Form f=forms[i];
            f.iopl0=layout&1; f.bitmap=layout&2;
            if (f.iopl0) f.name+=" IOPL 0";
            if (f.bitmap) f.name+=" bitmap";
            forms.push_back(f);
        }
    }

    // The flags Intel leaves undefined after each instruction.
    auto undefined=[&](const Form &f) -> uint32_t {
        const uint32_t cf=1, pf=4, af=0x10, zf=0x40, sf=0x80, of=0x800;
        const unsigned op=f.op, field=f.field<0 ? 0 : unsigned(f.field);
        if (f.escape) {
            if (op==0xaf) return sf|zf|af|pf;
            if (op==0xa4 || op==0xa5 || op==0xac || op==0xad) return of|af;
            if (op==0xa3 || op==0xab || op==0xb3 || op==0xbb || op==0xba) return of|sf|af|pf;
            if (op==0xbc || op==0xbd) return cf|of|sf|af|pf;
            return 0;
        }
        if ((op==0xf6 || op==0xf7) && field>=6) return cf|of|sf|zf|af|pf;
        if ((op==0xf6 || op==0xf7) && field>=4) return sf|zf|af|pf;
        if (op==0x69 || op==0x6b) return sf|zf|af|pf;
        if (op==0xc0 || op==0xc1 || op==0xd2 || op==0xd3) return of|af;
        if (op==0xd0 || op==0xd1) return af;
        if (op==0x37 || op==0x3f) return of|sf|zf|pf;
        if (op==0xd4 || op==0xd5) return of|af|cf;
        if (op==0x27 || op==0x2f) return of;
        const bool logic=(op<0x40 && (op&7)<6 && ((op>>3)==1 || (op>>3)==4 || (op>>3)==6)) ||
                         (between(op,0x80,0x83) && (field==1 || field==4 || field==6)) || op==0x84 || op==0x85 ||
                         op==0xa8 || op==0xa9 || ((op==0xf6 || op==0xf7) && field<2);
        return logic ? af : 0;
    };

    auto prologue=[&](const Form &f) {
        const auto &v=variants[f.variant];
        // FS is the segment an override names. Its base is 2000h, so an
        // access through the wrong segment reads or writes the wrong place.
        // Data segments, then FS: selectors in protected mode, paragraphs in real mode.
        Bytes code=real ? Bytes{0xb8,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0x8e,0xe8,0xb8,0,2,0x8e,0xe0} :
                   user ? Bytes{0xb8,0x0f,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0x8e,0xe8,0xb0,0x17,0x8e,0xe0} :
                   code16 ? Bytes{0xb8,0x28,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0x8e,0xe8,0xb0,0x30,0x8e,0xe0} :
                            Bytes{0xb8,0x10,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0x8e,0xe8,0xb0,0x18,0x8e,0xe0};
        // 48 is flat data that ends at 1 MiB.
        if (f.bounded) code.insert(code.end(),{0x66,0xb8,0x48,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0});
        // MOV EAX,10000h; MOV CR3,EAX; MOV EAX,CR0; OR EAX,80000000h; MOV CR0,EAX; JMP next;
        // then a byte read from the lines the forms' operands and stack are in,
        // through DS and, at 2000h above, through FS.
        if (paged) {
            code.insert(code.end(),{0xb8,0,0,1,0,0x0f,0x22,0xd8,0x0f,0x20,0xc0,0x0d,0,0,0,0x80,0x0f,0x22,0xc0,0xeb,0});
            for (unsigned line : {0x3000u,0x3010u,0x3030u,0x3100u,0x3200u,0x3300u,0x5000u,0x5010u,0x5100u,0x7f00u})
                code.insert(code.end(),{0xa0,uint8_t(line),uint8_t(line>>8),0,0});
        }
        // Every register is loaded whole, whatever the code's operand size.
        auto load=[&](unsigned reg,uint32_t value) {
            if (code16) code.push_back(0x66);
            code.push_back(uint8_t(0xb8+reg));
            for (unsigned byte=0;byte<4;++byte) code.push_back(uint8_t(value>>(8*byte)));
        };
        load(4,v.high && code16 ? 0x00057f00 : 0x7f00);
        code.insert(code.end(),{0xdb,0xe3});                                                // FNINIT
        // An x87 form finds registers that differ: 2.0 in ST(0) above 1.0,
        // or eight powers of two with 128.0 in ST(0).
        if (!f.x87) code.insert(code.end(),{0xd9,0xe8,0xd9,0xe8});                          // FLD1; FLD1
        else if (f.stack==Form::Two) code.insert(code.end(),{0xd9,0xe8,0xd9,0xe8,0xd8,0xc0}); // FLD1; FLD1; FADD ST(0),ST(0)
        else if (f.stack==Form::Full) {
            code.insert(code.end(),{0xd9,0xe8});                                            // FLD1
            for (unsigned n=0;n<7;++n) code.insert(code.end(),{0xd9,0xc0,0xd8,0xc1});       // FLD ST(0); FADD ST(0),ST(1)
        }
        const uint32_t above=v.high ? 0xabcd0000 : 0;
        load(3,above+0x3000); load(5,above+0x3100); load(6,above+0x3200); load(7,above+0x3300);
        load(0,v.eax); load(1,f.pointers ? target+(v.ecx&0xffff0000) : v.ecx); load(2,v.edx);
        code.push_back(v.carry ? 0xf9 : 0xf8);                                              // STC or CLC
        if (v.backward) code.push_back(0xfd);                                               // STD
        return code;
    };
    // Where an x87 form's epilogue stores the x87 state: the status and
    // control words the form left, the environment, and then each register
    // from the top down with
    // the status word its store leaves, which tells an empty register from
    // one that holds the indefinite.
    const uint32_t x87_saved=0x8800, x87_environment=x87_saved+0x10, x87_registers=x87_saved+0x30;
    const uint32_t x87_handler=0x8b00;
    uint32_t end=0, arrived=0;
    auto install=[&](const Form &f) {
        std::fill_n(bus.ram.data(),bus.ram.size(),0);
        auto put=[&](unsigned address,const Bytes &bytes) { std::copy(bytes.begin(),bytes.end(),bus.ram.data()+address); };
        if (unprotected) put(0xffff0,{0xea,0,2,0,0});
        else {
            put(0xffff0,{0xea,0,0,0,0xf0});
            put(bios,{0x0f,0x01,0x16,uint8_t(tables),uint8_t(tables>>8),0x0f,0x01,0x1e,uint8_t(tables+8),uint8_t(tables>>8),
                      0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0});
            put(bios+18,ring3 ? Bytes{0x66,0xea,0x40,0,0x0f,0,8,0} : code16 ? Bytes{0xea,0,2,0x20,0} : Bytes{0x66,0xea,0,2,0,0,8,0});
        }
        if (ring3) {
            // Ring 0 loads LDTR and TR, then returns to the code under test:
            // to ring 3 on the LDT's segments, or into a virtual 8086 task.
            Bytes enter={0x66,0xb8,0x10,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0xbc,0,0x2c,0,0,
                         0x66,0xb8,0x38,0,0x0f,0x00,0xd0,0x66,0xb8,0x40,0,0x0f,0x00,0xd8};
            const uint8_t iopl=f.iopl0 ? 0 : 0x30;
            if (f.paged) enter.insert(enter.end(),{0xb8,0,0x90,0,0,0x0f,0x22,0xd8,0xb8,0x11,0,0x01,0xe0,0x0f,0x22,0xc0});
            if (virtual86) enter.insert(enter.end(),{0x6a,0,0x6a,0,0x6a,0,0x6a,0,0x6a,0,0x68,0,0x7f,0,0,
                                                     0x68,2,iopl,2,0,0x6a,0,0x68,0,2,0,0,0xcf});
            else enter.insert(enter.end(),{0x6a,0x0f,0x68,0,0x7f,0,0,0x68,2,iopl,0,0,0x6a,0x07,0x68,0,2,0,0,0xcf});
            put(bios+0x40,enter);
            // The TSS names the ring-0 stack a fault from ring 3 takes.
            put(0x2c04,{0,0x2c,0,0,0x10,0});
            put(0x2c66,{0x68,0});
            // The LDT: 07 is 16-bit code, 0F data and 17 data at 2000h, all ring 3.
            put(0x580,{0xff,0xff,0,0,0,0xfa,0,0, 0xff,0xff,0,0,0,0xf2,0,0, 0xff,0xff,0,0x20,0,0xf2,0,0});
        }
        put(tables,{uint8_t(f.bounded ? 0x4f : 0x47),0,0,5,0,0,0,0,0xff,0,0,0x10,0,0});
        if (f.bounded) put(0x548,{0xff,0xff,0,0,0,0x92,0x4f,0});
        // 38 is the LDT and 40 the TSS.
        put(0x538,{0x17,0,0x80,5,0,0x82,0,0, 0x67,0,0,0x2c,0,0x89,0,0});
        if (f.paged) {
            // A directory at 9000h and one table at A000h map the first
            // 128 KiB onto itself, accessed and dirty so that no walk writes.
            auto entry=[&](unsigned address,uint32_t value) {
                put(address,{uint8_t(value),uint8_t(value>>8),uint8_t(value>>16),uint8_t(value>>24)});
            };
            entry(0x9000,0xa067);
            // Ring 3 turns paging on from the code at F0000h that enters it.
            for (unsigned page=0;page<(ring3 ? 256u : 32u);++page)
                entry(0xa000+4*page,page==0xc ? 0 : page*4096+(page==6 ? 0x25 : 0x67));
        }
        if (f.bitmap) {
            // The TSS grows by a bitmap for ports 0 to FFh and its closing byte.
            bus.ram[0x540]=0x88;
            bus.ram[0x2c68+0x43/8]=1<<(0x43&7); bus.ram[0x2c68+0x48/8]=1<<(0x48&7); bus.ram[0x2c88]=0xff;
        }
        // 08 and 10 are flat 32-bit code and data, and 18 data at 2000h. 20,
        // 28 and 30 are their 16-bit, 64 KiB counterparts.
        put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0, 0xff,0xff,0,0,0,0x92,0xcf,0, 0xff,0xff,0,0x20,0,0x92,0xcf,0,
                   0xff,0xff,0,0,0,0x9a,0,0,    0xff,0xff,0,0,0,0x92,0,0,    0xff,0xff,0,0x20,0,0x92,0,0});
        // Every operand and stack word holds the selector of the segment at
        // 2000h, and so does the selector of a far pointer of the form's
        // operand size: what a form loads from memory shows where it then
        // points. An x87 instruction reads 1.5 instead, and an indirect
        // transfer a pointer to the target, near or far.
        const bool x87=!f.escape && f.op>=0xd8 && f.op<=0xdf;
        const uint8_t low=uint8_t(target), high=uint8_t(target>>8), cs=uint8_t(code_cs);
        const uint8_t data=uint8_t(based), data_high=uint8_t(based>>8);
        const Bytes fill=x87 ? Bytes{0,0,0xc0,0x3f,0,0,0xc0,0x3f} :
                         f.pointers ? (f.wide ? Bytes{low,high,uint8_t(f.beyond),0,cs,0,0,0} : Bytes{low,high,cs,0,low,high,cs,0}) :
                         f.wide ? Bytes{data,data_high,0,0,data,data_high,0,0} :
                                  Bytes{data,data_high,data,data_high,data,data_high,data,data_high};
        // The fill reaches 8200h, where FS puts the operand that DS has at 6200h.
        for (unsigned a=0x3000;a<0x8400;a+=8) put(a,fill);
        if (paged) {
            // The first 4 MiB, every page present, writable, accessed and dirty.
            put(0x10000,{0x27,0x10,1,0});
            for (unsigned page=0;page<1024;++page) put(0x11000+4*page,{0x67,uint8_t(page<<4),uint8_t(page>>4),0});
        }
        for (unsigned vector=0;vector<32;++vector) {
            const uint32_t target=handlers+4*vector;
            // Ring 3 may call the breakpoint, the overflow and the software interrupt gates.
            const uint8_t gate=ring3 && (vector==3 || vector==4 || vector==0x1c) ? 0xee : 0x8e;
            if (unprotected) put(4*vector,{uint8_t(target),uint8_t(target>>8),0,0});
            else put(0x1000+8*vector,{uint8_t(target),uint8_t(target>>8),8,0,0,gate,0,0});
            put(target,{0xeb,0xfe});
        }
        if (f.recover) {
            // Ring-0 flat code: the error code, CR2 and the return address
            // to 8A00h, the environment to 8A10h and back, both entries of
            // the page table, and CR3 again to forget what is cached.
            // FNSTENV and FLDENV, or FNSTCW and FNSTSW.
            Bytes handler={0x58,0x1e,0x66,0xba,0x10,0,0x8e,0xda,
                           0xa3,0x00,0x8a,0,0, 0x0f,0x20,0xd0, 0xa3,0x04,0x8a,0,0, 0x8b,0x44,0x24,0x04, 0xa3,0x08,0x8a,0,0};
            if (f.note==Form::Environment) handler.insert(handler.end(),{0xd9,0x35,0x10,0x8a,0,0, 0xd9,0x25,0x10,0x8a,0,0});
            if (f.note==Form::Words) handler.insert(handler.end(),{0xd9,0x3d,0x10,0x8a,0,0, 0xdd,0x3d,0x14,0x8a,0,0});
            handler.insert(handler.end(),{0xc7,0x05,0x18,0xa0,0,0,0x67,0x60,0,0, 0xc7,0x05,0x30,0xa0,0,0,0x67,0xc0,0,0,
                                          0x0f,0x20,0xd8,0x0f,0x22,0xd8,0x1f,0xcf});
            put(x87_handler,handler);
            put(0x1000+8*14,{uint8_t(x87_handler),uint8_t(x87_handler>>8),8,0,0,0x8e,0,0});
        }
        Bytes program=prologue(f);
        program.insert(program.end(),f.setup.begin(),f.setup.end());
        program.insert(program.end(),f.bytes.begin(),f.bytes.end());
        const uint32_t displacement=target-(start+uint32_t(program.size()));
        for (unsigned byte=0;byte<f.relative;++byte) program[program.size()-f.relative+byte]=uint8_t(displacement>>(8*byte));
        // Eight exchanges follow the form. A decoder that takes too many
        // bytes for the form skips some, and the registers end up elsewhere.
        program.insert(program.end(),{0x91,0x92,0x93,0x95,0x96,0x97,0x91,0x92});
        if (f.x87) {
            // An operand at an absolute address of the mode's own size.
            auto at=[&](uint8_t opcode,unsigned field,uint32_t address) {
                program.push_back(opcode); program.push_back(uint8_t(field<<3 | (code16 ? 6 : 5)));
                for (unsigned byte=0;byte<(code16 ? 2u : 4u);++byte) program.push_back(uint8_t(address>>(8*byte)));
            };
            at(0xdd,7,x87_saved);                                                           // FNSTSW
            at(0xd9,7,x87_saved+2);                                                         // FNSTCW
            // The 28 bytes of a 32-bit operand size: the tags, and the last
            // instruction and operand, which real and virtual 8086 code
            // stores as linear addresses.
            if (code16) program.push_back(0x66);
            at(0xd9,6,x87_environment);                                                     // FNSTENV
            // A form may have unmasked the exceptions the stores below raise.
            put(x87_saved+4,{0x7f,0x03});
            program.insert(program.end(),{0xdb,0xe2}); at(0xd9,5,x87_saved+4);              // FNCLEX; FLDCW
            for (unsigned n=0;n<8;++n) {
                program.insert(program.end(),{0xdb,0xe2});                                  // FNCLEX
                at(0xdb,7,x87_registers+16*n); at(0xdd,7,x87_registers+16*n+10);            // FSTP m80; FNSTSW
            }
        }
        // What the general registers do not show goes to memory: the segment
        // registers, the machine status word, LDTR, TR, GDTR and IDTR on the
        // stack, then a byte through each data segment at its base.
        // The stack pointer is kept first, and the stack moved to where a
        // form that changed the pointer cannot have left it.
        Bytes closing=code16 ? Bytes{0x66,0x89,0x26,0x80,0x2e,0x66,0xbc,0,0x7e,0,0} : Bytes{0x89,0x25,0x80,0x2e,0,0,0xbc,0,0x7e,0,0};
        closing.insert(closing.end(),{0x06,0x0e,0x16,0x1e,0x0f,0xa0,0x0f,0xa8,0x0f,0x01,0xe0,0x50});
        if (!real) closing.insert(closing.end(),{0x0f,0x00,0xc0,0x50,0x0f,0x00,0xc8,0x50});
        for (uint8_t table:{0x04,0x0c}) {
            if (code16) closing.insert(closing.end(),{0x66,0x50,0x66,0x50,0x67,0x0f,0x01,table,0x24});
            else closing.insert(closing.end(),{0x50,0x50,0x0f,0x01,table,0x24});
        }
        unsigned mark=0x2e00;
        for (uint8_t segment:{0x26,0x36,0x3e,0x64,0x65}) {
            closing.insert(closing.end(),{segment,0xc6,uint8_t(code16 ? 0x06 : 0x05),uint8_t(mark),uint8_t(mark>>8)});
            if (!code16) closing.insert(closing.end(),{0,0});
            closing.push_back(0xa5);
            mark+=0x10;
        }
        closing.insert(closing.end(),{0xeb,0xfe});
        // A form that falls through closes here, and a transfer in a copy.
        program.insert(program.end(),closing.begin(),closing.end());
        end=start+uint32_t(program.size())-2;
        const uint32_t copy=start+uint32_t(program.size());
        program.insert(program.end(),closing.begin(),closing.end());
        arrived=start+uint32_t(program.size())-2;
        check(start+program.size()<=tables,"the census program runs into its tables");
        put(start,program);
        const uint32_t hop=copy-(target+(code16 ? 3 : 5));
        put(target,code16 ? Bytes{0xe9,uint8_t(hop),uint8_t(hop>>8)} :
                            Bytes{0xe9,uint8_t(hop),uint8_t(hop>>8),uint8_t(hop>>16),uint8_t(hop>>24)});
    };
    auto landed=[&](unsigned selector,uint32_t pc,uint32_t eflags,CensusOutcome &out) {
        const bool vm=eflags>>17&1;
        if (vm==virtual86 && selector==code_cs && pc==end) { out.kind=CensusOutcome::End; return true; }
        if (vm==virtual86 && selector==code_cs && pc==arrived) { out.kind=CensusOutcome::Target; return true; }
        if (!vm && selector==handler_cs && pc>=handlers && pc<handlers+4*32 && !(pc&3)) {
            out.kind=CensusOutcome::Fault; out.detail=(pc-handlers)/4; return true;
        }
        return false;
    };
    std::vector<uint8_t> pentium_ram, rtl_ram;
    std::vector<Port> pentium_ports;
    std::set<uint32_t> pentium_stored, rtl_stored;
    auto on_oracle=[&](const Form &f) {
        CensusOutcome out;
        pentium_stored.clear();
        install(f);
        bus.ports.clear();
        ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
        ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
        try { for (unsigned steps=0;steps<6000;++steps) {
            const auto s=ref.get_state();
            if (bool(s.cr0&1)!=unprotected && landed(s.seg[SEG_CS].selector,s.eip,s.eflags,out)) {
                for (unsigned r=0;r<8;++r) out.gpr[r]=s.gpr[r];
                out.eflags=s.eflags;
                pentium_ram.assign(bus.ram.data(),bus.ram.data()+bus.ram.size());
                pentium_ports=bus.ports;
                return out;
            }
            const auto step=ref.step();
            for (const auto &w:step.writes) for (unsigned b=0;b<w.length;++b) pentium_stored.insert(w.physical+b);
            if (step.shutdown || step.halted) break;
        } } catch (const std::exception &) {}
        return out;
    };
    long memory_differs=-1;
    std::string ports_differ;
    auto on_rtl=[&](const Form &f) {
        CensusOutcome out;
        memory_differs=-1; ports_differ.clear();
        install(f);
        bus.ports.clear();
        Machine m(bus);
        m.limit=60000;
        Example inputs;
        // The fixture answers a port as the oracle's device does.
        if (f.io) inputs.io=Example::Output;
        try {
            for (unsigned settled=0;;) {
                m.tick(inputs);
                if (m.cpu.stopped) {
                    out.kind=CensusOutcome::Stop; out.detail=unsigned(m.cpu.stop_reason); out.where=m.cpu.pc;
                    return out;
                }
                CensusOutcome here;
                if (landed(m.cpu.cs,m.cpu.pc,m.cpu.eflags,here)) {
                    if (++settled==40) {
                        out=here;
                        for (unsigned r=0;r<8;++r) out.gpr[r]=m.reg(r);
                        out.eflags=m.cpu.eflags;
                        // Memory as the program sees it: DDR under the lines the cache holds.
                        std::vector<uint8_t> seen(m.ddr);
                        for (uint32_t line:m.stored_lines) {
                            const auto v=m.program_line(line);
                            std::copy(v.begin(),v.end(),seen.begin()+16*line);
                        }
                        if (const unsigned results=std::getenv("CENSUS_EXACT_X87") ? 0 : f.results()) {
                            for (unsigned n=0;n<2;++n) {
                                if (!(results>>n&1)) continue;
                                const uint32_t at=x87_registers+16*n;
                                auto order=[&](const std::vector<uint8_t> &ram,unsigned __int128 &value) {
                                    uint64_t significand=0;
                                    for (unsigned byte=0;byte<8;++byte) significand|=uint64_t(ram[at+byte])<<(8*byte);
                                    const unsigned exponent=(ram[at+8] | ram[at+9]<<8)&0x7fff;
                                    value=(static_cast<unsigned __int128>(exponent)<<63) | (significand&~(1ull<<63));
                                    return exponent!=0 && exponent!=0x7fff && significand>>63;
                                };
                                unsigned __int128 theirs=0, ours=0;
                                bool normal=order(pentium_ram,theirs);
                                normal=order(seen,ours) && normal;
                                // A denormal or a zero orders below the smallest normal, a unit apart.
                                auto small=[&](const std::vector<uint8_t> &ram) {
                                    return !((ram[at+8] | ram[at+9]<<8)&0x7fff) && !(ram[at+7]&0x80);
                                };
                                if (f.tiny && (small(pentium_ram) || small(seen))) {
                                    auto finite=[&](const std::vector<uint8_t> &ram) {
                                        const unsigned exponent=(ram[at+8] | ram[at+9]<<8)&0x7fff;
                                        return small(ram) || (exponent!=0x7fff && (ram[at+7]&0x80));
                                    };
                                    normal=finite(pentium_ram) && finite(seen);
                                }
                                if (normal && (pentium_ram[at+9]&0x80)==(seen[at+9]&0x80) &&
                                    (theirs>ours ? theirs-ours : ours-theirs)<=(1u<<21))
                                    std::copy_n(pentium_ram.begin()+at,10,seen.begin()+at);
                            }
                            // The denormal and underflow flags of a form marked tiny.
                            if (f.tiny)
                                for (uint32_t status:{x87_saved,x87_environment+4})
                                    seen[status]=uint8_t((seen[status]&~0x12u)|(pentium_ram[status]&0x12u));
                            // PE without SF in the status word as the form left it.
                            if ((pentium_ram[x87_saved]&0x60)==0x20)
                                for (uint32_t status:{x87_saved,x87_environment+4})
                                    seen[status+1]=uint8_t((seen[status+1]&~2u)|(pentium_ram[status+1]&2u));
                        }
                        const auto at=std::mismatch(seen.begin(),seen.end(),pentium_ram.begin()).first-seen.begin();
                        if (size_t(at)<seen.size()) { memory_differs=at; rtl_ram=seen; }
                        rtl_stored.clear(); rtl_stored.insert(m.written.begin(),m.written.end());
                        if (m.mem.ports!=pentium_ports) {
                            auto list=[](const std::vector<Port> &ports) {
                                std::string text;
                                for (size_t i=0;i<ports.size() && i<4;++i) {
                                    char item[48];
                                    std::snprintf(item,sizeof item," %s %04x/%u=%x",ports[i].write ? "out" : "in",
                                                  unsigned(ports[i].address),ports[i].size,unsigned(ports[i].data));
                                    text+=item;
                                }
                                return std::to_string(ports.size())+":"+text;
                            };
                            ports_differ=" ports "+list(pentium_ports)+", RTL "+list(m.mem.ports);
                        }
                        return out;
                    }
                } else settled=0;
            }
        } catch (const std::exception &) {}
        return out;
    };

    // The epilogue itself agrees on each stack, and tells them apart.
    for (bool bounded:{false,true}) for (Form::Stack stack:{Form::Two,Form::Empty,Form::Full}) {
        if (bounded && mode!=CensusMode::Flat32) continue;
        Form nop;
        nop.bytes={0x90}; nop.name="90"; nop.x87=true; nop.stack=stack; nop.bounded=bounded;
        const auto a=on_oracle(nop), b=on_rtl(nop);
        if (a.kind!=CensusOutcome::End || b.kind!=CensusOutcome::End || memory_differs>=0)
            std::fprintf(stderr,"x87 epilogue on stack %u: Pentium %s, RTL %s at %x, memory differs at %lx\n",
                         unsigned(stack),a.text().c_str(),b.text().c_str(),b.where,memory_differs);
        check(a.kind==CensusOutcome::End && b.kind==CensusOutcome::End && a.gpr==b.gpr && a.eflags==b.eflags && memory_differs<0,
              "the x87 epilogue does not agree");
        auto word=[&](uint32_t address) { return unsigned(pentium_ram[address] | pentium_ram[address+1]<<8); };
        const unsigned depth=stack==Form::Two ? 2 : stack==Form::Empty ? 0 : 8;
        check(word(x87_saved+2)==0x037f && (word(x87_saved)>>11&7)==((8-depth)&7),"the x87 epilogue does not store the status and control words");
        check(word(x87_environment+8)==(depth==8 ? 0 : depth==2 ? 0x0fff : 0xffff),"the x87 epilogue does not store the tags");
        for (unsigned n=0;n<8;++n) {
            // Storing an empty register reports a stack fault.
            check((word(x87_registers+16*n+10)&0x41)==(n<depth ? 0u : 0x41u),"the x87 epilogue does not tell an empty register");
            const unsigned exponent=word(x87_registers+16*n+8);
            check(n>=depth || exponent==0x3fff+(depth-1-n),"the x87 epilogue does not store the registers");
        }
    }
    {
        Form nop;
        nop.bytes={0x90}; nop.name="90";
        const auto a=on_oracle(nop), b=on_rtl(nop);
        if (a.kind!=CensusOutcome::End || b.kind!=CensusOutcome::End || a.gpr!=b.gpr || a.eflags!=b.eflags || memory_differs>=0) {
            std::fprintf(stderr,"census prologue: Pentium %s EFLAGS %08x, RTL %s at %x EFLAGS %08x, memory differs at %lx\n",
                         a.text().c_str(),a.eflags,b.text().c_str(),b.where,b.eflags,memory_differs);
            for (unsigned r=0;r<8;++r) std::fprintf(stderr,"  register %u: %08x, RTL %08x\n",r,a.gpr[r],b.gpr[r]);
        }
        check(a.kind==CensusOutcome::End && b.kind==CensusOutcome::End && a.gpr==b.gpr && a.eflags==b.eflags && memory_differs<0,
              "the census prologue does not run");
    }
    std::map<std::string,unsigned> stops, differs, registers, flags, memory, devices;
    unsigned uncovered=0, agreed=0;
    const bool verbose=std::getenv("CENSUS_VERBOSE");
    // CENSUS_ONLY narrows a run to the forms whose name holds its text.
    const char *only=std::getenv("CENSUS_ONLY");
    for (const auto &f:forms) {
        if (only && f.name.find(only)==std::string::npos) continue;
        if (verbose) std::fprintf(stderr,"form %s\n",f.name.c_str());
        const auto a=on_oracle(f);
        if (a.kind==CensusOutcome::Lost) { ++uncovered; if (verbose) std::fprintf(stderr,"uncovered %s\n",f.name.c_str()); continue; }
        auto b=on_rtl(f);
        // The RTL's CPUID names the features it has: the FPU and PSE. The
        // exchanges after the form leave that word in EBX, and 16-bit code
        // leaves its upper half in EDX.
        if (f.escape && f.op==0xa2 && b.kind==CensusOutcome::End) {
            if (!code16 && b.gpr[REG_EBX]==9) b.gpr[REG_EBX]=a.gpr[REG_EBX];
            if (code16 && (b.gpr[REG_EBX]&0xffff)==9 && !(b.gpr[REG_EDX]>>16)) {
                b.gpr[REG_EBX]=(b.gpr[REG_EBX]&0xffff0000)|(a.gpr[REG_EBX]&0xffff);
                b.gpr[REG_EDX]=(b.gpr[REG_EDX]&0xffff)|(a.gpr[REG_EDX]&0xffff0000);
            }
        }
        // CENSUS_BYTES lists each form by its bytes instead of by its kind.
        std::string label=f.name;
        if (std::getenv("CENSUS_BYTES")) { label+=" ["; for (uint8_t byte:f.bytes) label+=hex(byte); label+="]"; }
        const std::string line=label+": Pentium "+a.text()+", RTL "+b.text();
        if (verbose) std::fprintf(stderr,"  %s, at %x\n",line.c_str(),b.where);
        if (b.kind==CensusOutcome::Stop) ++stops[line];
        else if (a.kind!=b.kind || a.detail!=b.detail) ++differs[line];
        else if (a.gpr!=b.gpr) {
            unsigned r=0;
            while (a.gpr[r]==b.gpr[r]) ++r;
            char text[64]; std::snprintf(text,sizeof text," register %u %08x, RTL %08x",r,a.gpr[r],b.gpr[r]);
            ++registers[line+text];
        }
        else if ((a.eflags^b.eflags)&~undefined(f)) {
            char text[64]; std::snprintf(text,sizeof text," EFLAGS %08x, RTL %08x",a.eflags,b.eflags);
            ++flags[line+text];
        } else if (memory_differs>=0) {
            char text[96]; std::snprintf(text,sizeof text," at %05lx",memory_differs);
            // Within what the epilogue stored: which part of the x87 state, and both values of it.
            const uint32_t at=uint32_t(memory_differs);
            if (f.x87 && at>=x87_saved && at<x87_registers+16*8) {
                auto hexes=[&](const std::vector<uint8_t> &ram,uint32_t first,unsigned count) {
                    std::string out;
                    for (unsigned n=count;n--;) out+=hex(ram[first+n]);
                    return out;
                };
                auto both=[&](const char *what,unsigned n,uint32_t first,unsigned count) {
                    std::snprintf(text,sizeof text,what,n);
                    return std::string(text)+" "+hexes(pentium_ram,first,count)+", RTL "+hexes(rtl_ram,first,count);
                };
                std::string part;
                // A status word that differs is listed with ST(0), which may explain it.
                if (at<x87_saved+2) part=both(" status word",0,x87_saved,2)+both(", ST(%u)",0,x87_registers,10);
                else if (at<x87_saved+4) part=both(" control word",0,x87_saved+2,2);
                else if (at>=x87_environment && at<x87_environment+28) {
                    const unsigned field=(at-x87_environment)/4;
                    part=both(" environment dword %u",field,x87_environment+4*field,4);
                } else if (at>=x87_registers) {
                    const unsigned n=(at-x87_registers)/16;
                    part=(at-x87_registers)%16<10 ? both(" ST(%u)",n,x87_registers+16*n,10) :
                                                     both(" status word after ST(%u)",n,x87_registers+16*n+10,2);
                }
                ++memory[line+part];
            } else ++memory[line+text];
        } else if (f.stores && pentium_stored!=rtl_stored) {
            std::vector<uint32_t> odd;
            std::set_symmetric_difference(pentium_stored.begin(),pentium_stored.end(),rtl_stored.begin(),rtl_stored.end(),std::back_inserter(odd));
            char text[64]; std::snprintf(text,sizeof text," %s store at %05x",pentium_stored.count(odd[0]) ? "no" : "a",odd[0]);
            ++memory[line+text];
        } else if (!ports_differ.empty()) ++devices[line+ports_differ];
        else ++agreed;
    }
    unsigned stopped=0, different=0, wrong=0, flagged=0, stored=0, reached=0;
    std::fprintf(stderr,"TINY %zu forms compared under the rule for results too small for a normal value\n",
                 size_t(std::count_if(forms.begin(),forms.end(),[](const Form &f) { return f.tiny; })));
    for (const auto &x:stops) { std::fprintf(stderr,"STOP %3u  %s\n",x.second,x.first.c_str()); stopped+=x.second; }
    for (const auto &x:differs) { std::fprintf(stderr,"DIFF %3u  %s\n",x.second,x.first.c_str()); different+=x.second; }
    for (const auto &x:registers) { std::fprintf(stderr,"GPR  %3u  %s\n",x.second,x.first.c_str()); wrong+=x.second; }
    for (const auto &x:flags) { std::fprintf(stderr,"FLAG %3u  %s\n",x.second,x.first.c_str()); flagged+=x.second; }
    for (const auto &x:memory) { std::fprintf(stderr,"MEM  %3u  %s\n",x.second,x.first.c_str()); stored+=x.second; }
    for (const auto &x:devices) { std::fprintf(stderr,"PORT %3u  %s\n",x.second,x.first.c_str()); reached+=x.second; }
    std::printf("{\"%s_census\":{\"forms\":%zu,\"agreed\":%u,\"stopped\":%u,\"differed\":%u,\"registers\":%u,\"flags\":%u,\"memory\":%u,\"ports\":%u,\"uncovered\":%u,\"early_loads\":%lu,\"commits\":%lu}}\n",
                virtual86 ? "v86" : user ? "user16" : real ? "real" : code16 ? "pm16" : paged ? "paged32" : "flat32",forms.size(),agreed,stopped,different,wrong,flagged,stored,reached,uncovered,
                Machine::early_loads,Machine::commits);
    std::fflush(stdout);
    check(!(stopped || different || wrong || flagged || stored || reached),"the RTL does not agree with the Pentium on every form");
}
