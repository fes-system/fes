// Real-mode memory destinations. Keep the program in writable RAM so an
// actual CS override is checked under the same memory controller as DS/SS.
struct AluOperation { unsigned ip,size,fn; };
struct AluCounts { unsigned stores=0,compares=0,faults=0,held=0,absorbed=0; };

void memory_alu(Oracle &ref,Memory &bus,unsigned width,unsigned fn,uint8_t segment,unsigned fault_case,AluCounts &c) {
    const bool fault=fault_case!=0;
    Example setup; install(bus,setup); bus.acks=0; bus.ports.clear();
    Bytes code;
    for (auto [r,sel] : {std::pair<unsigned,unsigned>{3,0x1000},{2,0x2000},{0,0x3000},{4,0x4000},{5,0x6000}})
        code.insert(code.end(),{0xb8,uint8_t(sel),uint8_t(sel>>8),0x8e,uint8_t(0xc0+8*r)});
    mov32(code,REG_EBX,0xb3a4fc20); mov32(code,REG_EBP,fault ? 0xa753ffff : 0xa7536110);
    mov32(code,REG_ESI,fault ? 0xc2de0000 : 0xc2de623f); mov32(code,REG_EDI,0xd1116370);
    mov32(code,REG_ECX,0x009722e1); mov32(code,REG_EDX,0xcd817f63); mov32(code,REG_ESP,0xbeef7400);
    std::vector<AluOperation> operations;
    const uint32_t sign=1u<<(width*8-1), mask=sign+(sign-1);
    std::array<uint32_t,8> edge={0,1,15,16,sign-1,sign,mask-1,mask};
    auto emit=[&](unsigned v,unsigned n) { for (unsigned i=0;i<n;++i) code.push_back(v>>(8*i)); };
    auto operand=[&](unsigned opcode,unsigned mod,unsigned reg,unsigned rm) {
        if (width==4 && mod==1) code.push_back(0x66);
        if (segment) code.push_back(segment);
        if (width==4 && mod!=1) code.push_back(0x66);
        code.insert(code.end(),{uint8_t(opcode),uint8_t((mod<<6)|(reg<<3)|rm)});
        if (mod==0 && rm==6) emit(0x71ff,2);
        if (mod==1) code.push_back(0xe7);
        if (mod==2) emit(0xf123,2);
    };
    for (unsigned mod=0;mod<3;++mod) for (unsigned rm=0;rm<8;++rm) {
        for (unsigned cf=0;cf<2;++cf) for (unsigned form=0;form<(width==1 ? 2u : 3u);++form) {
            if (fault && (!operations.empty() || form!=(fault_case-1)/2 || cf!=(fault_case-1)%2)) continue;
            const unsigned n=(fn+mod+rm+cf+form)%8;
            if (!fault) {
                operand(width==1 ? 0xc6 : 0xc7,mod,0,rm);
                emit(edge[n],width);
            }
            code.insert(code.end(),{0xb0,0,0x3c,uint8_t(cf)});
            mov32(code,REG_EAX,0xb65c0000|(edge[7-n]&0xffff));
            operations.push_back({unsigned(code.size()),width,fn});
            const unsigned group=width==1 ? 0x80 : form==2 ? 0x83 : 0x81;
            const unsigned opcode=form ? group : (fn<<3)+(width!=1);
            operand(opcode,fault ? 0 : mod,form ? fn : (n+rm)%8,fault ? 2 : rm);
            if (form) emit(form==2 ? (n&1 ? 0x80 : 0xff) : edge[7-n],form==2 ? 1 : width);
        }
    }
    unsigned end=code.size(); code.push_back(0xf4);
    check(end<0x3000,"memory ALU test program overlaps its operands");
    std::copy(code.begin(),code.end(),bus.ram.data()+0x50000);
    bus.ram[0xffff4]=0x50;
    ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
    auto reset=ref.get_state(); reset.gpr[REG_EDX]=0x543; ref.set_state(reset);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(bus); uint32_t flags=UINT32_MAX;
    size_t index=0;
    while (!m.cpu.stopped) {
        bool marked=index<operations.size() && m.cpu.pc==0x50000+operations[index].ip;
        // A store (not a write-back data cache's victim) held on the bus.
        if (marked && m.cpu.store_on_bus && m.cpu.av_wait) {
            m.state(ref.get_state(),flags); ++c.held;
        }
        // A write-back data cache completes the operation's store in the line
        // its read just brought in, so that store never waits on the bus.
        if (marked && m.cpu.store_event && !m.cpu.store_on_bus) {
            check(m.cpu.write_back,"a store completed off the bus in a write-through cache");
            ++c.absorbed;
        }
        m.tick(setup);
        if (!m.cpu.retire_count) continue;
        auto before=ref.get_state(); auto step=ref.step();
        check(step.retired && step.events.empty(),"memory arithmetic retired a fault");
        if (index<operations.size() && before.seg[SEG_CS].selector==0x5000 && before.eip==operations[index].ip) {
            check(!fault && m.written.size()==(fn==7 ? 0 : width),"memory ALU width or write qualification");
            if (fn==7) ++c.compares; else ++c.stores;
            flags=(fn==1 || fn==4 || fn==6) ? UINT32_MAX^16u : UINT32_MAX; // AF is undefined on logic operations
            ++index;
        } else if (bus.ram[Memory::physical(before.seg[SEG_CS].base+before.eip)]==0x3c) flags=UINT32_MAX;
        m.writes(step,step.writes.size(),bus); m.state(ref.get_state(),flags); m.reads.clear();
        m.memory_holds_stores("a reported memory ALU store is missing from memory");
    }
    const auto before=ref.get_state(); m.state(before,flags);
    if (fault) {
        auto step=ref.step();
        check(m.cpu.stop_reason==3 && index==0 && m.cpu.pc==0x50000+operations.front().ip &&
              m.written.empty() && !step.retired && !step.events.empty() && step.events[0].kind==EventKind::Exception &&
              step.events[0].vector==(!segment || segment==0x36 ? 12 : 13) && !step.events[0].writes_before,
              "memory ALU source limit, flags or frame delivery differ");
        unsigned base=0x20000;
        if (segment==0x26) base=0x30000;
        if (segment==0x2e) base=0x50000;
        if (segment==0x3e) base=0x10000;
        if (segment==0x64) base=0x40000;
        if (segment==0x65) base=0x60000;
        check(std::none_of(m.reads.begin(),m.reads.end(),[&](uint32_t a) {
            return a==base+0xfff0 || a==base+0x10000;
        }),"cross-limit memory destination generated a data read");
        ++c.faults;
    } else check(m.cpu.stop_reason==1 && before.eip==end && operations.size()==index,"memory ALU missed terminal");
    m.memory_matches(__func__,bus.ram.data(),setup,!fault);
}

// Stores to lines of one data-cache set (128 KiB apart), each loaded first
// so a write-back cache holds it modified, then loads of two more lines of
// that set, which replace them: their victims must reach DDR intact, and a
// reload of the first sees its store.
void writeback_eviction(Oracle &ref,Memory &bus,unsigned offset) {
    Example setup; install(bus,setup); bus.acks=0; bus.ports.clear();
    Bytes code;
    auto segment=[&](unsigned sel) { code.insert(code.end(),{0xb8,uint8_t(sel),uint8_t(sel>>8),0x8e,0xd8}); }; // MOV AX; MOV DS,AX
    auto load=[&]() { code.insert(code.end(),{0x8a,0x1e,uint8_t(offset),uint8_t(offset>>8)}); };             // MOV BL,[offset]
    auto store=[&](uint8_t v) { code.insert(code.end(),{0xc6,0x06,uint8_t(offset),uint8_t(offset>>8),v}); };  // MOV byte [offset],v
    unsigned value=0x31;
    for (unsigned sel : {0x1000u,0x3000u}) { segment(sel); load(); store(uint8_t(value++)); }
    for (unsigned sel : {0x7000u,0x9000u}) { segment(sel); load(); }
    for (unsigned sel : {0x1000u,0x3000u}) { segment(sel); load(); store(uint8_t(value++)); }
    for (unsigned sel : {0x7000u,0x9000u}) { segment(sel); load(); store(uint8_t(value++)); }
    segment(0x1000); load();
    code.push_back(0xf4);
    std::copy(code.begin(),code.end(),bus.ram.data()+0x50000);
    bus.ram[0xffff4]=0x50;
    for (unsigned base : {0x10000u,0x30000u,0x70000u,0x90000u})
        for (unsigned b=0;b<16;++b) bus.ram[base+(offset&~15u)+b]=uint8_t(base>>12)+b;
    ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
    auto reset=ref.get_state(); reset.gpr[REG_EDX]=0x543; ref.set_state(reset);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(bus);
    while (!m.cpu.stopped) {
        m.tick(setup);
        if (!m.cpu.retire_count) continue;
        auto step=ref.step();
        check(step.retired && step.events.empty(),"write-back eviction program faulted");
        m.writes(step,step.writes.size(),bus); m.state(ref.get_state());
        m.memory_holds_stores("a store to an evicted line is missing from memory");
    }
    m.state(ref.get_state());
    check(m.cpu.stop_reason==1,"write-back eviction program missed its HLT");
    m.memory_matches(__func__,bus.ram.data(),setup);
}

// The flat Quake client copies/can fill buffers above 64 KiB. Keep CS
// based at the BIOS while the data segments span 4 GiB to exercise scalar.
void protected_string(Oracle &ref,Memory &bus,bool store,unsigned width,bool df,
                      bool repeated,bool overlap,bool zero,bool page_fault,bool limit_fault=false,bool flat_wrap=false,bool monitor=false,bool source_ss=false,bool interrupt=false) {
    Example setup; install(bus,setup); bus.acks=0; bus.ports.clear();
    auto put=[&](unsigned a,Bytes b) { std::copy(b.begin(),b.end(),bus.ram.data()+a); };
    auto dword=[&](unsigned a,uint32_t n) { put(a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)}); };
    put(bios,{0x0f,0x01,0x16,0,3,0x0f,0x01,0x1e,8,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
              0x66,0xea,0,2,0,0,8,0});
    put(0x300,{39,0,0,0x40,0,0,0,0,0xff,7,0,0x60,0,0});
    put(0x4008,{0xff,0xff,0,0,0xf,0x9a,0x40,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    put(0x4018,{0xff,0xff,0,0,1,0x92,0xcf,0}); // full-size relocated data segment
    if (monitor) put(0x400e,{0});
    // Keep the handler 32-bit even when it returns to the 16-bit monitor.
    put(0x4020,{0xff,0xff,0,0,0xf,0x9b,0x40,0});
    if (interrupt) {
        put(0x6040,{0,5,32,0,0,0x8e,0,0}); put(bios+0x500,{0xcf});
        setup.width=width; setup.irq_after=2;
    }
    if (monitor && limit_fault) put(0x4018,{0xfe,0xff,0,0,0,0x92,3,0});
    put(0x6070,{0,4,32,0,0,0x8e,0,0});
    put(0x6068,{0,4,32,0,0,0x8e,0,0});
    if (source_ss) {
        put(0x4018,{0xff,0xff,0,0,0,0x92,0x43,0});
        put(0x6060,{0x80,4,32,0,0,0x8e,0,0});
        put(bios+0x480,{0xbe,0,0,2,0,0xb9,2,0,0,0,0x83,0xc4,4,0xcf});
    }
    // The handler records CR2, installs a present destination PTE, limits
    // the remaining work to two elements, discards the error and restarts.
    put(bios+0x400,{0x0f,0x20,0xd3,0xc7,5,0xc4,0xa0,0,0,0x67,0x10,3,0,
                    0xb9,2,0,0,0,0x83,0xc4,4,0xcf});
    if (limit_fault) put(bios+0x400,{0xbf,0,0,3,0,0xb9,2,0,0,0,0x83,0xc4,4,0xcf});
    dword(0x9000,0xa067);
    for (unsigned page:{0u,4u,6u,7u,0xau,0x20u,0x21u,0x30u,0xf0u}) dword(0xa000+4*page,page*4096+0x67);
    dword(0xa000+4*0x31,0);
    if (flat_wrap) {
        dword(0x9ffc,0xb067); dword(0xbffc,0x38067);
        dword(0xa000+4*0x2f,0x2f067); dword(0xa000+4*0x30,0x30067);
    }
    const uint32_t src=source_ss ? 0x3fffcu : page_fault ? 0x20ffcu : zero ? 0xffffffffu : 0x2fffd;
    const uint32_t dst=source_ss || interrupt ? 0x31000u : monitor && limit_fault ? 0x3fffeu : (limit_fault || flat_wrap) ? 0xffffffffu : page_fault ? 0x30ffcu : zero ? 0xffffffffu : overlap ? (df ? src-width : src+width) : 0x3fffd;
    const unsigned count=flat_wrap ? 2 : source_ss ? 0x10001 : limit_fault ? 0x10000 : page_fault ? 0x10001 : zero ? 0 : monitor ? 21 : 5;
    Bytes code;
    auto imm=[&](unsigned reg,uint32_t n) { if (monitor) code.push_back(0x66); code.insert(code.end(),{uint8_t(0xb8+reg),uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)}); };
    imm(REG_EAX,16); code.insert(code.end(),{0x8e,0xd8,0x8e,0xc0,0x8e,0xd0});
    imm(REG_ESP,0x7800);
    if (limit_fault) { imm(REG_EAX,24); code.insert(code.end(),{0x8e,uint8_t(source_ss ? 0xd0 : 0xc0)}); }
    if (page_fault || flat_wrap) {
        imm(REG_EAX,0x9000); code.insert(code.end(),{0x0f,0x22,0xd8});
        imm(REG_EAX,0xe0010011); code.insert(code.end(),{0x0f,0x22,0xc0});
    }
    imm(REG_ESI,src); imm(REG_EDI,dst); imm(REG_ECX,count); imm(REG_EAX,0x75e941b3);
    code.push_back(df ? 0xfd : 0xfc);
    if (interrupt) code.insert(code.end(),{0xfb,0x90});
    const unsigned ip=0x200+code.size();
    if (width==(monitor ? 4u : 2u) && !df) code.push_back(0x66);
    if (source_ss) code.push_back(0x36);
    if (repeated) code.push_back(0xf3);
    if (monitor) code.push_back(0x67);
    if (width==(monitor ? 4u : 2u) && df) code.push_back(0x66);
    code.push_back(uint8_t((store ? 0xaa : 0xa4)+(width!=1)));
    const unsigned next=0x200+code.size(); code.push_back(0xf4); put(bios+0x200,code);
    ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
    auto initial=ref.get_state(); initial.gpr[REG_EDX]=0x543; ref.set_state(initial);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(bus); bool entered=false,done=false,irq_seen=false;
    while (!m.cpu.stopped) {
        m.tick(setup,ip);
        if (interrupt && m.cpu.pc==bios+0x500 && !irq_seen) {
            ref.set_iteration_hook([&](unsigned n){ if (n==setup.irq_after) ref.set_intr(true); });
            const auto step=ref.step(); ref.set_iteration_hook({}); ref.set_intr(false);
            check(m.acked && !m.cpu.retire_count && !step.retired && step.events.size()==1 &&
                  step.events[0].kind==EventKind::ExternalInterrupt && step.events[0].vector==vector &&
                  bus.acks==1 && m.reg(REG_ECX)==count-setup.irq_after && m.reg(REG_ESP)==0x77f4 &&
                  m.mem.ram[0x77f4]==(ip&255) && m.mem.ram[0x77f5]==ip>>8,
                  "protected monitor lost the first REP prefix or an element at INTA");
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state()); irq_seen=true;
        }
        if (m.cpu.pc==bios+(source_ss ? 0x480u : 0x400u) && !entered) {
            const auto before=ref.get_state(); const auto step=ref.step();
            unsigned completed=page_fault || source_ss ? 4u : 0u;
            check((page_fault || limit_fault) && !m.cpu.retire_count && before.eip==ip && !step.retired &&
                  step.events.size()==1 && step.events[0].kind==EventKind::Exception &&
                  step.events[0].vector==(page_fault ? 14u : source_ss ? 12u : 13u) && m.reg(REG_ESI)==(store ? src : src+completed) &&
                  m.reg(REG_EDI)==dst+completed && m.reg(REG_ECX)==0x10000 && m.reg(REG_ESP)==0x77f0 &&
                  m.mem.ram[0x77f0]==(page_fault ? 2 : 0),"REP fault lost a completed element, full ECX or error frame");
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state()); entered=true;
        }
        if (m.cpu.retire_count) {
            const auto before=ref.get_state(); const auto step=ref.step();
            check(step.retired && step.events.empty(),"protected string unexpectedly retired an exception");
            if (before.eip==ip && before.seg[SEG_CS].selector==8) {
                check(!done && (!(page_fault || limit_fault) || entered),"protected string retired before its fault retry"); done=true;
            }
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state());
        }
    }
    check(done && entered==(page_fault || limit_fault) && m.cpu.pc==bios+next && m.cpu.stop_reason==1 && m.acked==interrupt && irq_seen==interrupt &&
          (!page_fault || m.reg(REG_EBX)==0x31000),"protected string missed its page-fault retry or final sentinel");
    m.memory_matches(__func__,bus.ram.data(),Example{});   // what the program left in memory, before and after a flush
}

enum class CopySegment { ReadOnly, Null, Short, Down, Stack, Other };

void monitor_operand(Oracle &ref,Memory &bus,CopySegment kind,bool zero) {
    HelperCase h;
    h.code={0x0f,0x01,0x16,0,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0xea,0,2,8,0};
    h.transfer_at=0x200;
    // CS is 16 bit. The source and destination normally have distinct
    // nonzero segment bases and offsets above 64 KiB.
    h.initial_memory={{0x300,{31,0,0,0x40,0,0}},
        {0x4008,{0xff,0xff,0,0,0xf,0x9a,0,0}},
        {0x4010,{0xff,0xff,0,0,1,0x92,3,0}},
        {0x4018,{0xff,0xff,0,0,2,0x92,3,0}}};
    auto &es=h.initial_memory[3].second;
    if (kind==CopySegment::ReadOnly) es[5]=0x90;
    if (kind==CopySegment::Short) { es[4]=0; es[6]=0; }
    if (kind==CopySegment::Down) { es[5]=0x96; es[6]=0x40; } // > FFFFh
    auto &code=h.transfer;
    code={0xb8,16,0,0x8e,0xd8,0x8e,0xd0,0x8e,0xe0,0xb0,24,0x8e,0xc0};
    if (kind==CopySegment::Null) code.insert(code.end(),{0x31,0xc0,0x8e,0xd8});
    mov32(code,REG_ESI,kind==CopySegment::Stack ? 0x40001 : 0x10004);
    mov32(code,REG_EDI,kind==CopySegment::Down ? 0xffff : 0x10008);
    mov32(code,REG_ECX,zero ? 0 : 2); mov32(code,REG_ESP,0x7000);
    h.stop=h.transfer_at+code.size();
    if (kind==CopySegment::Stack) code.push_back(0x36);
    if (kind==CopySegment::Other) code.push_back(0x64);
    code.insert(code.end(),{0xf3,0x67,0xa5});
    if (!zero && kind!=CopySegment::Other) {
        h.fault=kind==CopySegment::Stack ? 12 : 13; h.forbid_stack_reads=false;
    } else {
        h.stop=h.transfer_at+code.size();
        if (zero) h.no_data_lines={0x20000,0x30000,0x50000};
    }
    h.initial_memory.push_back({0x20004,{0x19,0x25,0xfa,0xbb}});
    run_helper(ref,bus,h);
}

void protected_bounded_string(Oracle &ref, Memory &bus, bool copy, bool limit_fault) {
    HelperCase h;
    h.code={0x0f,0x01,0x16,0,0x20,0x0f,0x01,0x1e,6,0x20,
            0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,2,0,0,8,0};
    h.initial_memory.push_back({0x2000,{39,0,0,0x40,0,0,0xff,7,0,0x60,0,0}});
    h.initial_memory.push_back({0x4008,{0xff,0xff,0,0,0x0f,0x9a,0x40,0,
                                      0xff,0xff,0,0,1,0x92,0x4d,0,
                                      0xff,0xff,0,0,2,0x92,0x43,0,
                                      0xff,0xff,0,0,0,0x92,0x40,0}});
    h.transfer_at=0x200;
    auto imm=[&](unsigned reg, uint32_t v) {
        h.transfer.insert(h.transfer.end(),{uint8_t(0xb8+reg),uint8_t(v),uint8_t(v>>8),uint8_t(v>>16),uint8_t(v>>24)});
    };
    imm(REG_EAX,16); h.transfer.insert(h.transfer.end(),{0x8e,0xd8});
    imm(REG_EAX,24); h.transfer.insert(h.transfer.end(),{0x8e,0xc0});
    imm(REG_EAX,32); h.transfer.insert(h.transfer.end(),{0x8e,0xd0});
    imm(REG_ESP,0x7800); imm(REG_EAX,0x98765432); imm(REG_ESI,0x28000);
    imm(REG_EDI,limit_fault ? 0x3fffc : 0x3ffec); imm(REG_ECX,4);
    h.transfer.insert(h.transfer.end(),{0xfc,0xf3,uint8_t(copy ? 0xa5 : 0xab)});
    h.stop=h.transfer_at+h.transfer.size();
    if (limit_fault) {
        h.initial_memory.push_back({0x6068,{0,4,8,0,0,0x8e,0,0}});
        h.delivered_vector=13;
        h.handler_linear=bios+0x400;
        h.stop=0x400;
        h.no_data_lines={0x60000};
    }
    run_helper(ref,bus,h);
}

void stores_suite(Oracle &ref,Memory &bus) {
    unsigned pm_cases=0;
    for (unsigned offset : {0x800u,0x80du,0xff0u}) writeback_eviction(ref,bus,offset);
    for (bool copy : {false,true})
        for (bool limit_fault : {false,true}) {
            protected_bounded_string(ref,bus,copy,limit_fault);
            ++pm_cases;
        }
    for (bool store:{false,true}) {
        for (unsigned width:{1u,2u,4u}) for (bool df:{false,true})
            for (bool rep:{false,true}) {
                protected_string(ref,bus,store,width,df,rep,!store && rep,false,false); ++pm_cases;
            }
        protected_string(ref,bus,store,4,false,true,false,true,false);
        protected_string(ref,bus,store,4,false,true,false,false,true);
        protected_string(ref,bus,store,4,false,true,false,false,false,true);
        protected_string(ref,bus,store,4,false,true,false,false,false,false,true);
        pm_cases+=4;
    }

    for (unsigned width:{1u,2u,4u}) for (bool df:{false,true}) {
        protected_string(ref,bus,false,width,df,true,false,false,false,false,false,true); ++pm_cases;
    }
    // R0 guest F3 67 A5 uses full ECX, including after a #PF or zero-base
    // segment-limit #GP. The handler repairs and IRETs to that first prefix.
    protected_string(ref,bus,false,4,false,true,false,false,true,false,false,true);
    protected_string(ref,bus,false,4,false,true,false,false,false,true,false,true);
    protected_string(ref,bus,false,4,false,true,false,false,false,true,false,true,true);
    protected_string(ref,bus,false,2,false,true,false,false,false,false,false,true,false,true);
    pm_cases+=4;
    for (auto kind:{CopySegment::ReadOnly,CopySegment::Null,CopySegment::Short,CopySegment::Down,CopySegment::Stack,CopySegment::Other})
        for (bool zero:{false,true}) { monitor_operand(ref,bus,kind,zero); ++pm_cases; }

    AluCounts alu;
    unsigned stores=0,zero=0,wrap=0,faults=0,irq=0,protected_forms=0;
    for (unsigned w : {1u,2u,4u}) {
        for (unsigned fn=0;fn<8;++fn) for (uint8_t seg : {0,0x26,0x2e,0x36,0x3e,0x64,0x65}) {
            memory_alu(ref,bus,w,fn,seg,0,alu);
            if (w>1) for (unsigned f=1;f<=6;++f) memory_alu(ref,bus,w,fn,seg,f,alu);
        }
        for (bool df : {false,true}) {
            Example x; x.store=true; x.width=w; x.backwards=df;
            for (uint8_t rep : {0,0xf2,0xf3}) for (uint8_t seg : {0,0x26,0x2e,0x36,0x3e,0x64,0x65}) {
                x.prefixes.clear();
                if (rep) x.prefixes.push_back(rep);
                if (seg) x.prefixes.push_back(seg);
                if (w==4) x.prefixes.push_back(0x66);
                std::sort(x.prefixes.begin(),x.prefixes.end());
                do { run(ref,bus,x); ++stores; } while (std::next_permutation(x.prefixes.begin(),x.prefixes.end()));
            }
            for (uint8_t rep : {0xf2,0xf3}) {
                x.prefixes={rep,0x36}; if (w==4) x.prefixes.push_back(0x66);
                x.fault=0; x.irq_after=0; x.count=0; x.di=0xffff; run(ref,bus,x); ++zero;
                x.count=3; x.di=df ? 0 : 65536-w; run(ref,bus,x); ++wrap;
                x.count=5; x.di=0x712f;
                for (unsigned n : {1u,4u}) { x.irq_after=n; run(ref,bus,x); ++irq; }
                if (w>1) for (unsigned prior : {0u,1u,3u}) {
                    x.fault=13; x.irq_after=0; x.prior_elements=prior;
                    x.di=(0xffff+(df ? int(prior*w) : -int(prior*w)))&65535;
                    run(ref,bus,x); ++faults;
                    if (prior==3) { x.irq_after=1; run(ref,bus,x); ++faults; }
                }
            }
            if (w>1) {
                x.protected_store=true; x.irq_after=0; x.fault=0; x.count=3; x.di=0x812f;
                x.prefixes={0xf3}; if (w==4) x.prefixes.push_back(0x66);
                run(ref,bus,x); ++protected_forms;
                if (w==4) { std::reverse(x.prefixes.begin(),x.prefixes.end()); run(ref,bus,x); ++protected_forms; }
            }
        }
    }
    // Write-through: an operation's store held on the bus. Write-back: its
    // read allocates the line, so every operation's store completes in it and
    // none can be held; the held-store cases run in the at-irq bench instead.
    Vat_irq_probe probe; probe.eval();
    if (probe.write_back) check(alu.held==0 && alu.absorbed>=alu.stores,"memory ALU store left the cache in write-back");
    else check(alu.held>0,"memory ALU never encountered a stalled write");
    std::printf("{\"status\":\"pass\",\"protected_copy_fill_programs\":%u,\"partial_rep_page_faults\":3,\"cross_segment_faults\":4,\"monitor_first_operand_faults\":5,\"monitor_zero_counts\":6,\"monitor_irq_restarts\":1,\"flat_address_wraps\":2,"
                "\"alu_memory_writes\":%u,\"read_only_compares\":%u,\"held_write_clocks\":%u,"
                "\"alu_limit_faults\":%u,\"stos_forms\":%u,\"zero_count\":%u,\"index_wrap\":%u,\"segment_faults\":%u,"
                "\"interrupt_restarts\":%u,\"protected_stos_regressions\":%u}\n",
                pm_cases,alu.stores,alu.compares,alu.held,alu.faults,stores,zero,wrap,faults,irq,protected_forms);
}
