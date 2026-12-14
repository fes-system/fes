// A census of the code a mode can hold: every instruction form runs once on
// the oracle and once on the RTL, in flat ring-0 32-bit code, in ring-0
// 16-bit protected code, or in real mode, whose forms a virtual 8086 task
// shares. The RTL may not stop the
// CPU on a form a Pentium runs or faults on, and has to end where the Pentium
// ends, with its general registers, its defined flags and its memory.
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

enum class CensusMode { Flat32, Protected16, Real };

void instruction_census(Oracle &ref,Memory &bus,CensusMode mode) {
    const uint32_t start=0x200, handlers=0x7000;
    const bool code16=mode!=CensusMode::Flat32, real=mode==CensusMode::Real;
    // The selectors of the code under test and of the fault handlers.
    const unsigned code_cs=real ? 0 : code16 ? 0x20 : 8, handler_cs=real ? 0 : 8;
    // setup runs before the form: the frame a return pops. relative counts
    // the displacement bytes that end a branch, and pointers marks a form
    // that takes its target from a register or from memory.
    struct Form {
        Bytes bytes, setup; std::string name; unsigned escape=0, op=0x90; int field=-1; unsigned variant=0, relative=0;
        bool pointers=false, wide=false;
    };
    // Where every transfer goes: below the program, within a short branch of it.
    const uint32_t target=0x1f0;
    // The arithmetic that depends on a count or on the carry runs with four
    // sets of operands: EAX, ECX, EDX, the 8-bit immediate and CF.
    struct Operands { uint32_t eax, ecx, edx; uint8_t imm8; bool carry; };
    // The fifth set is for the instructions that take a selector: ECX names
    // the code segment and EAX the flat data segment.
    const std::array<Operands,5> variants={{{7,0x302,0,3,false},{0x80000081,0x1f09,0,0x11,true},
                                           {0xffffff80,0x100,0xffffffff,0,true},{0x12345678,0x11f,0,1,false},
                                           {0x10,8,0x13,7,false}}};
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
        if (escape) return op<4 || op==0x20 || op==0x21 || between(op,0x90,0x9f) ||
                           (between(op,0xa3,0xbf) && op!=0xa6 && op!=0xa7 && op!=0xa8 && op!=0xa9 && op!=0xaa &&
                            op!=0xae && op!=0xb2 && op!=0xb8 && op!=0xb9) || op==0xc0 || op==0xc1 || op==0xc7;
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
    // HLT, ports, and the table and control register loads: other groups own them.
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
        bool word=code16, address16=code16;
        for (uint8_t p:prefixes) { f.bytes.push_back(p); f.name+=hex(p)+" "; word^=p==0x66; address16^=p==0x67; }
        if (escape) { f.bytes.push_back(0x0f); f.name+="0f "; }
        f.bytes.push_back(op); f.name+=hex(op);
        if (operand) {
            f.bytes.push_back(uint8_t(operand->mod<<6 | unsigned(field)<<3 | operand->rm));
            f.bytes.insert(f.bytes.end(),operand->tail.begin(),operand->tail.end());
            f.name+=(group(escape,op) ? " /"+std::to_string(field) : std::string(" /r"))+" "+operand->name;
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
                           between(op,0xba,0xbd);
        return op==0xc0 || op==0xc1 || between(op,0xd0,0xd5) || op==0xf6 || op==0xf7 || op==0x69 || op==0x6b ||
               op==0x27 || op==0x2f || op==0x37 || op==0x3f || (op<0x20 && (op&7)<6 && op>=0x10);
    };
    auto selects=[&](unsigned escape,unsigned op) { return escape ? op==0 || op==2 || op==3 : op==0x63 || op==0x8e; };
    for (variant=0;variant<variants.size();++variant) for (unsigned escape=0;escape<2;++escape) for (unsigned op=0;op<256;++op) {
        if (skipped(escape,op) || (variant && (variant==4 ? !selects(escape,op) : !counted(escape,op)))) continue;
        const bool x87=!escape && between(op,0xd8,0xdf), control=escape && (op==0x20 || op==0x21);
        if (modrm(escape,op)) {
            const std::vector<unsigned> fields=group(escape,op) ? std::vector<unsigned>{0,1,2,3,4,5,6,7} : std::vector<unsigned>{1,6};
            for (unsigned field:fields) {
                // A transfer goes through ECX, or through a pointer on an eight-byte boundary.
                const bool transfer=!escape && op==0xff && between(field,2,5);
                auto usable=[&](const Operand &operand) {
                    return !transfer || (operand.memory ? !(operand.mod==1 && operand.rm==4) : operand.rm==1);
                };
                if (x87) for (unsigned rm=0;rm<8;++rm) { const Operand st={"reg",3,rm,{},false}; add({},0,op,int(field),&st); }
                for (const auto &operand:natural) {
                    if ((control && operand.rm!=1) || !usable(operand)) continue;
                    if (x87 && !operand.memory) continue;
                    add({},escape,op,int(field),&operand);
                    if (!x87) add({0x66},escape,op,int(field),&operand);
                    if (operand.memory) add({0x64},escape,op,int(field),&operand);
                }
                if (!control) for (const auto &operand:other) if (usable(operand)) add({0x67},escape,op,int(field),&operand);
            }
        } else {
            const bool known=!escape || op==6 || op==8 || op==9 || between(op,0x80,0x8f) || op==0xa0 || op==0xa1 || op==0xa2 ||
                             op==0xa8 || op==0xa9 || between(op,0xc8,0xcf);
            if (!known) { const Operand reg={"reg",3,1,{},false}; add({},escape,op,0,&reg); continue; }
            add({},escape,op,-1,nullptr);
            add({0x66},escape,op,-1,nullptr);
            const bool string=!escape && (between(op,0xa4,0xa7) || between(op,0xaa,0xaf));
            if (string) for (const Bytes &p:{Bytes{0xf3},Bytes{0xf3,0x66},Bytes{0xf2},Bytes{0xf2,0x66},Bytes{0x64},Bytes{0x67},Bytes{0xf3,0x64}})
                add(p,0,op,-1,nullptr);
            if (!escape && between(op,0xa0,0xa3)) { add({0x64},0,op,-1,nullptr); add({0x67},0,op,-1,nullptr); }
            if (!escape && op==0xd7) add({0x64},0,op,-1,nullptr);
            if (!escape && between(op,0xe0,0xe3)) add({0x67},0,op,-1,nullptr);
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
        // FS is the segment an override names. Its base is 1000h, so an
        // access through the wrong segment reads or writes the wrong place.
        // Data segments, then FS: selectors in protected mode, paragraphs in real mode.
        Bytes code=real ? Bytes{0xb8,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0x8e,0xe8,0xb8,0,1,0x8e,0xe0} :
                   code16 ? Bytes{0xb8,0x28,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0x8e,0xe8,0xb0,0x30,0x8e,0xe0} :
                            Bytes{0xb8,0x10,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0x8e,0xe8,0xb0,0x18,0x8e,0xe0};
        // Every register is loaded whole, whatever the code's operand size.
        auto load=[&](unsigned reg,uint32_t value) {
            if (code16) code.push_back(0x66);
            code.push_back(uint8_t(0xb8+reg));
            for (unsigned byte=0;byte<4;++byte) code.push_back(uint8_t(value>>(8*byte)));
        };
        load(4,0x7f00);
        code.insert(code.end(),{0xdb,0xe3,0xd9,0xe8,0xd9,0xe8});                            // FNINIT; FLD1; FLD1
        load(3,0x3000); load(5,0x3100); load(6,0x3200); load(7,0x3300);
        load(0,v.eax); load(1,f.pointers ? target : v.ecx); load(2,v.edx);
        code.push_back(v.carry ? 0xf9 : 0xf8);                                              // STC or CLC
        return code;
    };
    uint32_t end=0;
    auto install=[&](const Form &f) {
        std::fill_n(bus.ram.data(),bus.ram.size(),0);
        auto put=[&](unsigned address,const Bytes &bytes) { std::copy(bytes.begin(),bytes.end(),bus.ram.data()+address); };
        if (real) put(0xffff0,{0xea,0,2,0,0});
        else {
            put(0xffff0,{0xea,0,0,0,0xf0});
            put(bios,{0x0f,0x01,0x16,0,3,0x0f,0x01,0x1e,8,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0});
            put(bios+18,code16 ? Bytes{0xea,0,2,0x20,0} : Bytes{0x66,0xea,0,2,0,0,8,0});
        }
        put(0x300,{0x37,0,0,5,0,0,0,0,0xff,0,0,0x10,0,0});
        // 08 and 10 are flat 32-bit code and data, and 18 data at 1000h. 20,
        // 28 and 30 are their 16-bit, 64 KiB counterparts.
        put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0, 0xff,0xff,0,0,0,0x92,0xcf,0, 0xff,0xff,0,0x10,0,0x92,0xcf,0,
                   0xff,0xff,0,0,0,0x9a,0,0,    0xff,0xff,0,0,0,0x92,0,0,    0xff,0xff,0,0x10,0,0x92,0,0});
        // Every operand, far pointer and stack word reads 00100010h: a valid
        // data selector wherever an instruction takes one from memory. An
        // x87 instruction reads 1.5 instead, and an indirect transfer a
        // pointer to the target, near or far, of its operand size.
        const bool x87=!f.escape && f.op>=0xd8 && f.op<=0xdf;
        const uint8_t low=uint8_t(target), high=uint8_t(target>>8), cs=uint8_t(code_cs);
        const Bytes fill=x87 ? Bytes{0,0,0xc0,0x3f,0,0,0xc0,0x3f} : !f.pointers ? Bytes{0x10,0,0x10,0,0x10,0,0x10,0} :
                         f.wide ? Bytes{low,high,0,0,cs,0,0,0} : Bytes{low,high,cs,0,low,high,cs,0};
        for (unsigned a=0x3000;a<0x8000;a+=8) put(a,fill);
        for (unsigned vector=0;vector<32;++vector) {
            const uint32_t target=handlers+4*vector;
            if (real) put(4*vector,{uint8_t(target),uint8_t(target>>8),0,0});
            else put(0x1000+8*vector,{uint8_t(target),uint8_t(target>>8),8,0,0,0x8e,0,0});
            put(target,{0xeb,0xfe});
        }
        Bytes program=prologue(f);
        program.insert(program.end(),f.setup.begin(),f.setup.end());
        program.insert(program.end(),f.bytes.begin(),f.bytes.end());
        const uint32_t displacement=target-(start+uint32_t(program.size()));
        for (unsigned byte=0;byte<f.relative;++byte) program[program.size()-f.relative+byte]=uint8_t(displacement>>(8*byte));
        put(target,{0xeb,0xfe});
        program.insert(program.end(),8,0x90);
        end=start+program.size();
        program.push_back(0xeb); program.push_back(0xfe);
        put(start,program);
    };
    auto landed=[&](unsigned selector,uint32_t pc,CensusOutcome &out) {
        if (selector==code_cs && pc==end) { out.kind=CensusOutcome::End; return true; }
        if (selector==code_cs && pc==target) { out.kind=CensusOutcome::Target; return true; }
        if (selector==handler_cs && pc>=handlers && pc<handlers+4*32 && !(pc&3)) {
            out.kind=CensusOutcome::Fault; out.detail=(pc-handlers)/4; return true;
        }
        return false;
    };
    std::vector<uint8_t> pentium_ram;
    auto on_oracle=[&](const Form &f) {
        CensusOutcome out;
        install(f);
        ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
        ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
        for (unsigned steps=0;steps<6000;++steps) {
            const auto s=ref.get_state();
            if (bool(s.cr0&1)!=real && landed(s.seg[SEG_CS].selector,s.eip,out)) {
                for (unsigned r=0;r<8;++r) out.gpr[r]=s.gpr[r];
                out.eflags=s.eflags;
                pentium_ram.assign(bus.ram.data(),bus.ram.data()+bus.ram.size());
                return out;
            }
            const auto step=ref.step();
            if (step.shutdown || step.halted) break;
        }
        return out;
    };
    long memory_differs=-1;
    auto on_rtl=[&](const Form &f) {
        CensusOutcome out;
        memory_differs=-1;
        install(f);
        Machine m(bus);
        m.limit=60000;
        Example inputs;
        try {
            for (unsigned settled=0;;) {
                m.tick(inputs);
                if (m.cpu.stopped) {
                    out.kind=CensusOutcome::Stop; out.detail=unsigned(m.cpu.stop_reason); out.where=m.cpu.pc;
                    return out;
                }
                CensusOutcome here;
                if (landed(m.cpu.cs,m.cpu.pc,here)) {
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
                        const auto at=std::mismatch(seen.begin(),seen.end(),pentium_ram.begin()).first-seen.begin();
                        if (size_t(at)<seen.size()) memory_differs=at;
                        return out;
                    }
                } else settled=0;
            }
        } catch (const std::exception &) {}
        return out;
    };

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
    std::map<std::string,unsigned> stops, differs, registers, flags, memory;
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
        // The RTL's CPUID names the features it has: the FPU and PSE.
        if (f.escape && f.op==0xa2 && b.kind==CensusOutcome::End && b.gpr[REG_EDX]==9) b.gpr[REG_EDX]=a.gpr[REG_EDX];
        // CENSUS_BYTES lists each form by its bytes instead of by its kind.
        std::string label=f.name;
        if (std::getenv("CENSUS_BYTES")) { label+=" ["; for (uint8_t byte:f.bytes) label+=hex(byte); label+="]"; }
        const std::string line=label+": Pentium "+a.text()+", RTL "+b.text();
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
            char text[32]; std::snprintf(text,sizeof text," at %05lx",memory_differs);
            ++memory[line+text];
        } else ++agreed;
    }
    unsigned stopped=0, different=0, wrong=0, flagged=0, stored=0;
    for (const auto &x:stops) { std::fprintf(stderr,"STOP %3u  %s\n",x.second,x.first.c_str()); stopped+=x.second; }
    for (const auto &x:differs) { std::fprintf(stderr,"DIFF %3u  %s\n",x.second,x.first.c_str()); different+=x.second; }
    for (const auto &x:registers) { std::fprintf(stderr,"GPR  %3u  %s\n",x.second,x.first.c_str()); wrong+=x.second; }
    for (const auto &x:flags) { std::fprintf(stderr,"FLAG %3u  %s\n",x.second,x.first.c_str()); flagged+=x.second; }
    for (const auto &x:memory) { std::fprintf(stderr,"MEM  %3u  %s\n",x.second,x.first.c_str()); stored+=x.second; }
    std::printf("{\"%s_census\":{\"forms\":%zu,\"agreed\":%u,\"stopped\":%u,\"differed\":%u,\"registers\":%u,\"flags\":%u,\"memory\":%u,\"uncovered\":%u}}\n",
                real ? "real" : code16 ? "pm16" : "flat32",forms.size(),agreed,stopped,different,wrong,flagged,stored,uncovered);
}
