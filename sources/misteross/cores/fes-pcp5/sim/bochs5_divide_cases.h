// Observe real #DE at entry to its IVT handler before it modifies any GPR.
// A handler either skips the DIV using its saved original IP, or repairs the
// divisor and IRETs to retry the same instruction.
struct DivideCase {
    unsigned width=2, mod=3, rm=3;
    uint8_t segment=0;
    uint32_t lo=79,hi=0,divisor=7;
    bool sign=false,repair=false,bad_source=false;
};
struct DivCounts { unsigned normal=0,errors=0,retries=0,limit=0; };
constexpr unsigned divide_handler=0x900;

void div_case(Oracle &ref,Memory &bus,const DivideCase &x,DivCounts &c) {
    Example setup; install(bus,setup); bus.acks=0; bus.ports.clear();
    Bytes code;
    for (auto [r,sel] : {std::pair<unsigned,unsigned>{3,0x1000},{2,0x2000},{0,0x3000},{4,0x4000},{5,0x5000}})
        code.insert(code.end(),{0xb8,uint8_t(sel),uint8_t(sel>>8),0x8e,uint8_t(0xc0+8*r)});
    mov32(code,REG_ESP,0x7a6d7000);
    const unsigned bx=0xf130,bp=0x9557,si=0x612f,di=0x7d0a;
    mov32(code,REG_EBX,0xc4910000|bx); mov32(code,REG_EBP,0xc4290000|bp);
    mov32(code,REG_ESI,0x817a0000|si); mov32(code,REG_EDI,0x91e60000|di);
    code.insert(code.end(),{0xb0,0,0x3c,1,0xfd,0xfb,0x90}); // CF, IF and DF set at entry
    const unsigned bits=x.width*8; uint32_t mask=UINT32_MAX>>(32-bits);
    if (x.width==1) mov32(code,REG_EAX,0x17ca0000|((x.hi&255)<<8)|(x.lo&255));
    else mov32(code,REG_EAX,(0x13790000&~mask)|(x.lo&mask));
    mov32(code,REG_EDX,x.width==1 ? 0xa39fcd17 : (0xadef0000&~mask)|(x.hi&mask));
    uint32_t operand=0;
    if (x.mod==3) {
        // For AL/AH/AX/DX/EAX/EDX the dividend itself supplies the divisor.
        // Leave that alias intact so its value is checked before either result writes.
        unsigned reg=x.width==1 ? x.rm%4 : x.rm;
        if (reg!=REG_EAX && (reg!=REG_EDX || x.width==1)) {
            if (x.width==1) code.insert(code.end(),{uint8_t(0xb0+x.rm),uint8_t(x.divisor)});
            else mov32(code,reg,(0x184b0000&~mask)|(x.divisor&mask));
        }
    } else {
        bool direct=x.mod==0 && x.rm==6;
        const unsigned base[]={bx+si,bx+di,bp+si,bp+di,si,di,bp,bx};
        unsigned off=direct ? (x.bad_source ? 0xffff : 0x712f) :
                              (base[x.rm]+(x.mod==2 ? 0x8f63 : x.mod==1 ? -11u : 0))&65535;
        unsigned seg=direct ? 0x10000 : x.rm==2 || x.rm==3 || x.rm==6 ? 0x20000 : 0x10000;
        if (x.segment) {
            const unsigned selectors[]={0x30000,0xf0000,0x20000,0x10000,0x40000,0x50000};
            seg=selectors[x.segment>=0x64 ? 4+(x.segment&1) : (x.segment-0x26)/8];
        }
        operand=seg+off;
        if (!x.bad_source)
            for (unsigned i=0;i<x.width;++i) bus.ram[operand+i]=uint8_t(x.divisor>>(8*i));
    }
    const unsigned ip=code.size();
    if (x.width==4 && x.mod%2) code.push_back(0x66);
    if (x.segment) code.push_back(x.segment);
    if (x.width==4 && !(x.mod%2)) code.push_back(0x66);
    code.push_back(x.width==1 ? 0xf6 : 0xf7); code.push_back(uint8_t(x.mod*64+(6+x.sign)*8+x.rm));
    if (x.mod==0 && x.rm==6) {
        code.push_back(x.bad_source ? 0xff : 0x2f); code.push_back(x.bad_source ? 0xff : 0x71);
    }
    if (x.mod==1) code.push_back(0xf5);
    if (x.mod==2) code.insert(code.end(),{0x63,0x8f});
    const unsigned next=code.size(); code.push_back(0xf4);
    std::copy(code.begin(),code.end(),bus.ram.data()+bios);
    Bytes ivt={0,9,0,0}, service;
    std::copy(ivt.begin(),ivt.end(),bus.ram.data());
    if (x.repair) mov32(service,REG_EBX,3);
    else {
        service.push_back(0x5b); // POP BX; adjust saved IP; PUSH BX
        for (unsigned i=ip;i<next;++i) service.push_back(0x43);
        service.push_back(0x53);
    }
    service.push_back(0xcf);
    std::copy(service.begin(),service.end(),bus.ram.data()+divide_handler);
    ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
    auto reset=ref.get_state(); reset.gpr[REG_EDX]=0x543; ref.set_state(reset);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(bus);
    uint32_t flags=UINT32_MAX;
    bool entered=false,returned=false,divided=false;
    while (!m.cpu.stopped) {
        m.tick(setup);
        check(!m.cpu.inta_req && !m.acked,"DIV exception requested external interrupt acknowledgement");
        if (m.cpu.pc==divide_handler && !entered) {
            auto before=ref.get_state(); const auto step=ref.step();
            check(!m.cpu.retire_count && before.eip==ip && !step.retired && step.events.size()==1 &&
                  step.events[0].kind==EventKind::Exception && step.events[0].vector==0 &&
                  step.events[0].writes_before==0 && step.writes.size()==3 && !bus.acks,
                  "DIV error did not enter the real #DE handler");
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state());
            unsigned sp=(before.gpr[REG_ESP]-6)&65535;
            auto word=[&](unsigned ofs) {
                unsigned a=0x20000+((sp+ofs)&65535);
                return m.mem.ram[a]+256u*m.mem.ram[a+1];
            };
            check(word(0)==ip && word(2)==0xf000 && word(4)==(before.eflags&65535) &&
                  !(m.cpu.eflags&0x300) && m.reg(REG_EAX)==before.gpr[REG_EAX] && m.reg(REG_EDX)==before.gpr[REG_EDX],
                  "#DE frame, IF/TF or original dividend differs");
            ++c.errors; entered=true;
        }
        if (m.cpu.retire_count) {
            auto before=ref.get_state(); auto step=ref.step();
            check(step.retired && step.events.empty(),"reference faulted on a reported RTL retirement");
            if (before.seg[SEG_CS].selector==0xf000 && before.eip==ip) {
                check(!divided && (!entered || (x.repair && returned)) && step.writes.empty(),"spurious DIV retirement");
                divided=true; ++c.normal;
                flags&=~0x8d5u; // OF/SF/ZF/AF/PF/CF are undefined on DIV/IDIV success.
            }
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state(),flags);
            if (before.seg[SEG_CS].selector==0 && before.eip==divide_handler+service.size()-1) {
                returned=true;
                check(ref.get_state().eip==(x.repair ? ip : next),"#DE IRET target differs");
            }
        }
    }
    // What the program left in memory, then DDR after a flush, before Bochs
    // runs past the point the RTL stopped at.
    m.memory_matches(__func__,bus.ram.data(),Example{});
    auto before=ref.get_state(); m.state(before,flags);
    if (x.bad_source) {
        check(m.cpu.stop_reason==3 && !entered && !divided && before.eip==ip && m.written.empty(),
              "invalid DIV operand entered #DE, changed state or pushed a frame");
        const auto fault=ref.step();
        check(!fault.retired && !fault.events.empty() && fault.events[0].kind==EventKind::Exception &&
              fault.events[0].vector==(x.segment==0x36 ? 12 : 13) && !fault.events[0].writes_before,
              "Bochs DIV source fault differs");
        check(std::find(m.reads.begin(),m.reads.end(),operand&~15u)==m.reads.end(),
              "out-of-limit DIV operand reached DDR");
        ++c.limit;
    } else {
        check(m.cpu.stop_reason==1 && before.eip==next && !bus.acks && (entered ? returned : divided),
              "DIV fixture missed its expected terminal");
        if (x.repair) { check(entered && returned && divided,"zero-divisor repair was not retried"); ++c.retries; }
    }
}

// CWSDPR0's Ring 0 application uses F7 FE and F7 F3. Keep the protected
// data segments bounded to select the scalar engine in this oracle.
enum class Divisor { Register, Global, Stack };
void protected_divide(Oracle &ref,Memory &bus,bool sign,uint32_t low,uint32_t high,uint32_t divisor,bool fault,
                      Divisor form=Divisor::Register,bool page_fault=false,bool short_segment=false) {
    Example setup; install(bus,setup); bus.acks=0; bus.ports.clear();
    auto put=[&](unsigned address,Bytes bytes) { std::copy(bytes.begin(),bytes.end(),bus.ram.data()+address); };
    put(bios,{0x0f,0x01,0x16,0,3,0x0f,0x01,0x1e,8,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
              0x66,0xea,0,1,0,0,8,0}); // LGDT, LIDT, PE=1, JMP 0008:0100
    put(0x300,{23,0,0,0x40,0,0,0,0,0xff,7,0,0x60,0,0});
    put(0x4008,{0xff,0xff,0,0,0,0x9a,0x40,0,0xff,0xff,0,0,0,0x92,0x4f,0});
    constexpr unsigned service=0x1200;
    constexpr unsigned segment_handler=service+0xc0;
    const unsigned segment_vector=form==Divisor::Stack ? 12 : 13;
    if (short_segment) {
        // SS:7000 can push the exception frame, but SS:7038 is out of bounds.
        // Both original Quake globals also exceed this descriptor's limit.
        put(0x4010,{0x12,0x70,0,0,0,0x92,0x40,0});
        put(0x6000+8*segment_vector,{0xc0,0x12,8,0,0,0x8e,0,0});
        put(segment_handler,{0xf4});
    }
    put(0x6000,{0,0x12,8,0,0,0x8e,0,0});
    Bytes program={0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0xbc,0,0x70,0,0,0xfb};
    auto immediate=[&](unsigned reg,uint32_t n) {
        program.insert(program.end(),{uint8_t(0xb8+reg),uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});
    };
    const unsigned operand=form==Divisor::Stack ? 0x7038 : sign ? 0x90b30 : 0xc9c44;
    auto little=[](unsigned n){return Bytes{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)};};
    auto append=[](Bytes &out,Bytes bytes){out.insert(out.end(),bytes.begin(),bytes.end());};
    if (page_fault) {
        immediate(REG_EAX,0x9000); append(program,{0x0f,0x22,0xd8});
        immediate(REG_EAX,0xe0010011); append(program,{0x0f,0x22,0xc0});
        put(0x9000,little(0xa067));
        for (unsigned page:{0u,1u,4u,6u,0xau}) put(0xa000+page*4,little(page*4096+0x67));
        unsigned pte=0xa000+(operand>>12)*4;
        put(pte,little(0)); put(0x6070,{0x80,0x12,8,0,0,0x8e,0,0});
        Bytes pager={0x0f,0x20,0xd1,0xc7,5}; // save CR2 in ECX and map the operand
        append(pager,little(pte)); append(pager,little((operand&~0xfffu)+0x67)); append(pager,{0x83,0xc4,4,0xcf});
        put(service+0x80,pager);
    }
    immediate(REG_EAX,low); immediate(REG_EDX,high); immediate(sign ? REG_ESI : REG_EBX,divisor);
    const unsigned ip=0x100+program.size();
    if (form==Divisor::Register) append(program,{0xf7,uint8_t(sign ? 0xfe : 0xf3)});
    else if (form==Divisor::Global) { append(program,{0xf7,uint8_t(sign ? 0x3d : 0x35)}); append(program,little(operand)); }
    else append(program,{0xf7,uint8_t(sign ? 0x7c : 0x74),0x24,0x38});
    const unsigned next=0x100+program.size(); program.push_back(0xf4); put(0x100,program);
    put(operand,little(divisor));
    Bytes repair={0xba,0,0,0,0}; // repair EDX and the divisor before returning to the exact same instruction
    if (form==Divisor::Register) append(repair,{uint8_t(sign ? 0xbe : 0xbb),7,0,0,0});
    else { append(repair,{0xc7,5}); append(repair,little(operand)); append(repair,little(7)); }
    unsigned iret_ip=service+repair.size(); repair.push_back(0xcf); put(service,repair);
    ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
    auto reset=ref.get_state(); reset.gpr[REG_EDX]=0x543; ref.set_state(reset);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(bus);
    bool entered=false,returned=false,retired=false,paged=false;
    uint32_t flag_mask=UINT32_MAX;
    while (!m.cpu.stopped) {
        m.tick(setup);
        if (short_segment && m.cpu.pc==segment_handler) {
            const auto before=ref.get_state(); const auto step=ref.step();
            check(!m.cpu.retire_count && !step.retired && before.eip==ip && step.events.size()==1 &&
                  step.events[0].kind==EventKind::Exception && step.events[0].vector==segment_vector &&
                  !step.events[0].error_code && !step.events[0].writes_before && step.writes.size()==4 &&
                  !paged && !entered && !retired && m.reg(REG_EAX)==low && m.reg(REG_EDX)==high,
                  "protected DIV lost its source segment fault before #PF/#DE");
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state());
            return;
        }
        if (m.cpu.pc==service+0x80 && !paged) {
            auto before=ref.get_state(); auto step=ref.step();
            check(page_fault && !entered && !retired && !m.cpu.retire_count && !step.retired && before.eip==ip &&
                  step.events.size()==1 && step.events[0].vector==14 && !step.events[0].error_code &&
                  !step.events[0].writes_before && ref.get_state().cr2==operand &&
                  m.reg(REG_EAX)==low && m.reg(REG_EDX)==high,"memory divisor lost source #PF priority over #DE");
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state()); paged=true;
        }
        if (m.cpu.pc==service && !entered) {
            auto before=ref.get_state(); auto step=ref.step();
            check(fault && (!page_fault || paged) && !m.cpu.retire_count && before.eip==ip && !step.retired && step.events.size()==1 &&
                  step.events[0].kind==EventKind::Exception && step.events[0].vector==0 && !step.events[0].writes_before &&
                  step.writes.size()==3 && m.reg(REG_ESP)==0x6ff4 && m.reg(REG_EAX)==low && m.reg(REG_EDX)==high,
                  "protected #DE lost DIV state, produced an error code, or retired");
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state());
            check((m.mem.ram[0x6ffe]&1) && !(m.cpu.eflags&0x10300) && !bus.acks,
                  "#DE did not stack RF and clear live RF/TF/IF");
            entered=true;
        }
        if (m.cpu.retire_count) {
            auto before=ref.get_state(); auto step=ref.step();
            check(step.retired && step.events.empty(),"protected division retired a different architectural event");
            if (before.eip==iret_ip) { check(entered && m.cpu.pc==ip,"IRETD did not retry DIV"); returned=true; }
            if (before.eip==ip && before.seg[SEG_CS].selector==8) {
                check(!retired && (!fault || returned),"protected DIV retired twice or before repair");
                flag_mask &= ~0x8d5u; // arithmetic condition flags are undefined
                retired=true;
            }
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state(),flag_mask);
        }
    }
    check(!short_segment && m.cpu.stop_reason==1 && m.cpu.pc==next && fault==entered && page_fault==paged && (!paged || m.reg(REG_ECX)==operand) && retired && !m.acked && !bus.acks,
          "protected DIV did not reach its HLT sentinel");
    m.memory_matches(__func__,bus.ram.data(),Example{});   // what the program left in memory, before and after a flush
}

void divide_suite(Oracle &ref,Memory &mem) {
    DivCounts counts;
    auto test=[&](const DivideCase &x) {
        try { div_case(ref,mem,x,counts); } catch (...) {
            std::fprintf(stderr,"DIV%s width=%u mod=%u rm=%u seg=%02x hi=%08x lo=%08x divisor=%08x repair=%u limit=%u\n",
                         x.sign ? " signed" : "",x.width,x.mod,x.rm,x.segment,x.hi,x.lo,x.divisor,x.repair,x.bad_source);
            throw;
        }
    };
    for (unsigned w : {1u,2u,4u}) for (bool sign : {false,true}) {
        DivideCase x; x.width=w; x.sign=sign;
        const uint32_t mask=UINT32_MAX>>(32-w*8),msb=1u<<(w*8-1);
        // Successes straddling the quotient limits, #DE from zero and from
        // either signed limit, nonzero remainders and implicit register aliases.
        for (auto [hi,lo,divisor] : {std::array<uint32_t,3>{0,0,1},{0,17,3},{0,mask,1},
                                     {0,msb,1},{0,msb-1,1},{1,0,1},{0,1,0},{msb,0,mask},
                                     {mask,msb,mask},{mask,msb,1},{mask,mask-9,3},{0,17,mask-2}}) {
            x.hi=hi; x.lo=lo; x.divisor=divisor; x.mod=3;
            // An invalid stack need not mask a divide error. Use ESP itself
            // only when its low word is a usable #DE stack or division succeeds.
            for (x.rm=0;x.rm<8;++x.rm)
                if (w==1 || x.rm!=REG_ESP || (x.divisor>8 && (x.divisor&65535)<0xfff0)) test(x);
        }
        x.hi=0; x.lo=53; x.divisor=sign ? mask-6 : 7;
        for (x.mod=0;x.mod<3;++x.mod) for (x.rm=0;x.rm<8;++x.rm)
            for (uint8_t seg : {0,0x26,0x2e,0x36,0x3e,0x64,0x65}) { x.segment=seg; test(x); }
        x.mod=0; x.rm=6; x.segment=0x3e; x.divisor=0; test(x);
        if (w>1) for (uint8_t seg : {0x3e,0x36}) {
            x.segment=seg; x.bad_source=true; x.hi=mask; x.lo=mask; test(x); x.bad_source=false;
        }
        x.mod=3; x.rm=REG_EBX; x.segment=0; x.hi=0; x.lo=51; x.divisor=0; x.repair=true; test(x);
    }
    protected_divide(ref,mem,false,0x80000000,1,3,false);
    protected_divide(ref,mem,true,0xfffffff6,0xffffffff,3,false);
    protected_divide(ref,mem,false,79,0,0,true);
    protected_divide(ref,mem,true,79,0,0,true);
    protected_divide(ref,mem,false,1,7,7,true);
    protected_divide(ref,mem,true,0x80000000,0xffffffff,0xffffffff,true);
    for (auto form:{Divisor::Global,Divisor::Stack}) for (bool sign:{false,true}) {
        protected_divide(ref,mem,sign,123,0,0,false,form,true,true);
        protected_divide(ref,mem,sign,123,0,7,false,form);
        protected_divide(ref,mem,sign,123,0,7,false,form,true);
        protected_divide(ref,mem,sign,123,0,0,true,form,true);
        protected_divide(ref,mem,sign,0x80000000,sign ? 0xffffffffu : 7,sign ? 0xffffffffu : 7,true,form);
    }
    std::printf("{\"status\":\"pass\",\"protected_memory_divides\":20,\"protected_source_segment_faults\":4,\"divide_retirements\":%u,\"real_de_frames\":%u,\"protected_register_divides\":6,\"protected_de_retries\":4,"
                "\"iret_retries\":%u,\"source_limit_faults\":%u}\n",counts.normal,counts.errors,counts.retries,counts.limit);
}
