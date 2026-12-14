// Verify the FreeDOS kernel's level-zero ENTER/LEAVE and AH flag transfers.
static void frame_fault(Oracle &ref,Memory &bus,unsigned width,bool leave,bool final_slot) {
    Example config;
    install(bus,config);
    const unsigned sp=final_slot ? 0x8005 : leave ? 0x8000 : width-1;
    const unsigned bp=leave ? 0xffff : 0x4a39;
    Bytes code={0xb8,0,0x20,0x8e,0xd0};
    mov32(code,REG_ESP,0xbeef0000|sp); mov32(code,REG_EBP,0xdec00000|bp);
    const unsigned ip=code.size(), allocated=(sp-width+1)&0xffff;
    if (width==4) code.push_back(0x66);
    code.push_back(leave ? 0xc9 : 0xc8);
    if (!leave) code.insert(code.end(),{uint8_t(allocated),uint8_t(allocated>>8),0});
    std::copy(code.begin(),code.end(),bus.ram.data()+bios);
    ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
    auto regs=ref.get_state(); regs.gpr[REG_EDX]=0x543; ref.set_state(regs);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(bus);
    while (!m.cpu.stopped) {
        m.tick(config);
        if (!m.cpu.retire_count) continue;
        const auto step=ref.step();
        check(step.retired && step.events.empty(),"frame helper unexpectedly retired a fault");
        m.writes(step,step.writes.size(),bus); m.state(ref.get_state());
    }
    auto initial=ref.get_state(); m.state(initial);
    check(m.cpu.pc==bios+ip && m.cpu.stop_reason==3,"frame fault reported an incorrect PC or reason");
    // What the program left in memory, then DDR after a flush, before Bochs
    // delivers the fault; the partial frame the RTL wrote ahead of it is
    // checked against Bochs's pre-fault writes below instead.
    m.memory_matches(__func__,bus.ram.data(),Example{},m.written.empty());
    const auto step=ref.step();
    check(!step.retired && !step.events.empty() && step.events[0].vector==12,"incorrect frame exception");
    std::vector<uint32_t> addresses;
    for (unsigned i=0;i<step.events[0].writes_before;++i) {
        const auto &write=step.writes.at(i);
        for (unsigned b=0;b<write.length;++b) addresses.push_back(write.physical+b);
    }
    check(addresses==m.written && addresses.size()==(final_slot ? width : 0),"incorrect pre-fault frame writes");
    for (unsigned b=0;b<addresses.size();++b) {
        const uint32_t a=0x20000+((sp-width)&65535)+b;
        check(addresses[b]==a && m.mem.ram[a]==uint8_t(initial.gpr[REG_EBP]>>(b*8)),
              "faulting ENTER changed the wrong saved frame bytes");
    }
}

struct FrameCounts { unsigned pairs, leaves, faults, nested, flags; };

static FrameCounts kernel_frames(Oracle &ref,Memory &bus) {
    unsigned frames=0,leaves=0,faults=0,nested=0,flags=0;
    const Bytes start={0xb8,0,0x20,0x8e,0xd0,0xb0,0,0x3c,1,0xfd};
    for (unsigned width : {2u,4u}) {
        for (unsigned sp : {0u,4u,0x40u,0x8001u,0xfffcu})
            for (unsigned allocation : {0u,0x1cu,0x1feu,0x7001u})
                for (unsigned level : {0u,0x20u,0xe0u}) {
                    unsigned slot=(sp-width-allocation)&65535;
                    if (slot+width>65536) continue;
                    HelperCase h; h.code=start;
                    mov32(h.code,REG_EBP,0xc16364f3); mov32(h.code,REG_ESP,0x73290000|sp);
                    if (width==4) h.code.push_back(0x66);
                    h.code.insert(h.code.end(),{0xc8,uint8_t(allocation),uint8_t(allocation>>8),uint8_t(level)});
                    if (width==4) h.code.push_back(0x66);
                    h.code.push_back(0xc9); h.stop=h.code.size();
                    run_helper(ref,bus,h); ++frames;
                }
        for (unsigned bp : {0u,1u,0x2e6cu,0xfffcu}) {
            HelperCase h; h.code=start; mov32(h.code,REG_ESP,0xabcd93f0); mov32(h.code,REG_EBP,0x72820000|bp);
            if (width==4) h.code.push_back(0x66);
            h.code.push_back(0xc9); h.stop=h.code.size(); run_helper(ref,bus,h); ++leaves;
        }
        frame_fault(ref,bus,width,false,false); frame_fault(ref,bus,width,false,true);
        frame_fault(ref,bus,width,true,false); faults+=3;
        for (unsigned level : {1u,3u,31u}) {
            HelperCase h; h.code=start; mov32(h.code,REG_ESP,0x8000); mov32(h.code,REG_EBP,0x7400);
            h.stop=h.code.size(); h.unsupported=true;
            if (width==4) h.code.push_back(0x66);
            h.code.insert(h.code.end(),{0xc8,0x10,0,uint8_t(level)});
            run_helper(ref,bus,h); ++nested;
        }
    }
    for (unsigned group=0;group<16;++group) {
        HelperCase h;
        for (unsigned i=0;i<16;++i) for (unsigned high : {0x80u,0x7fu}) {
            h.code.insert(h.code.end(),{0xb0,uint8_t(high),0x3c,1,0xfd});
            mov32(h.code,REG_EAX,0x8af7005bu|((group*16+i)<<8));
            h.code.insert(h.code.end(),{0x9e,0x9f});
            flags+=2;
        }
        h.stop=h.code.size(); run_helper(ref,bus,h);
    }
    return {frames, leaves, faults, nested, flags};
}
