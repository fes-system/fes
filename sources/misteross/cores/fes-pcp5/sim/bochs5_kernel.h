// Cross-check FreeDOS far jumps and segment loads as 16-bit real-mode guests.
struct KernelCase {
    bool far=true, wide=false, addr32=false;
    unsigned mod=0, rm=6, seg=0, dest=3, direct=0x711e;
    uint32_t target=0x1831;
    unsigned fault=0;
};

void kernel_case(Oracle &ref,Memory &bus,const KernelCase &k) {
    constexpr unsigned start=0x400, next_cs=0x6200;
    const std::array<unsigned,8> regs={0x1122,0x2286,0x3315,0x2345,0x4820,0x3103,0x114f,0x120e};
    // ES, CS, SS, DS, FS, GS. A different paragraph for each segment exposes
    // incorrect defaults and overrides even when the effective offset is correct.
    const std::array<unsigned,6> bases={0x30000,bios,0x20000,0x10000,0x40000,0x50000};
    const std::array<unsigned,6> prefixes={0x26,0x2e,0x36,0x3e,0x64,0x65};
    Bytes code;
    for (unsigned i:{0u,2u,3u,4u,5u}) {
        unsigned s=bases[i]>>4;
        code.insert(code.end(),{0xb8,uint8_t(s),uint8_t(s>>8),0x8e,uint8_t(0xc0+i*8)});
    }
    code.insert(code.end(),{0xb0,0,0x3c,1});
    for (unsigned r=0;r<8;++r) mov32(code,r,0x71000000+r*0x10000+regs[r]);
    unsigned operator_ip=start+code.size();
    if (k.addr32) code.push_back(0x67);
    if (k.seg) code.push_back(k.seg);
    if (k.wide) code.push_back(0x66);
    code.push_back(k.far ? 0xff : 0x8e);
    code.push_back((k.mod<<6)|((k.far ? 5 : k.dest)<<3)|k.rm);
    unsigned displacement=0;
    if (k.addr32 || (k.mod==0 && k.rm==6)) {
        displacement=k.direct;
        for (unsigned i=0;i<(k.addr32 ? 4u : 2u);++i) code.push_back(displacement>>(8*i));
    } else if (k.mod==1) { code.push_back(0xe4); displacement=0xffe4; }
    else if (k.mod==2) { code.insert(code.end(),{0x8f,0xee}); displacement=0xee8f; }
    const std::array<unsigned,8> base_offsets={regs[3]+regs[6],regs[3]+regs[7],regs[5]+regs[6],
        regs[5]+regs[7],regs[6],regs[7],regs[5],regs[3]};
    bool direct=k.addr32 || (k.mod==0 && k.rm==6);
    const unsigned offset=(displacement+(direct ? 0 : base_offsets[k.rm]))&65535;
    unsigned base=bases[!direct && (k.rm==2 || k.rm==3 || k.rm==6) ? SEG_SS : SEG_DS];
    for (unsigned i=0;i<6;++i) if (k.seg==prefixes[i]) base=bases[i];
    std::fill_n(bus.ram.data(),bus.ram.size(),0xf4);
    Bytes reset={0xea,0,4,0,0xf0};
    std::copy(reset.begin(),reset.end(),bus.ram.data()+0xffff0);
    auto put=[&](unsigned off,uint32_t data,unsigned n) {
        for (unsigned i=0;i<n;++i) bus.ram[base+((off+i)&65535)]=data>>(8*i);
    };
    const unsigned width=k.far && k.wide ? 4 : 2;
    if (k.mod!=3) {
        put(offset,k.far ? k.target : next_cs,width);
        if (k.far) put((offset+width)&65535,next_cs,2);
    }
    // Read back both the visible selector and its hidden real-mode base.
    if (!k.far && k.dest!=SEG_CS && k.dest<6) {
        code.insert(code.end(),{0x8c,uint8_t(0xc0+k.dest*8+REG_ECX),uint8_t(prefixes[k.dest]),0xa0,0x70,0x11});
        const unsigned loaded=k.mod==3 ? regs[k.rm] : next_cs;
        bus.ram[loaded*16+0x1170]=0x73;
    }
    std::copy(code.begin(),code.end(),bus.ram.data()+bios+start);
    // An undefined opcode is delivered through the real-mode vector table to
    // a HLT. A real-mode limit fault still stops the CPU at the instruction.
    constexpr unsigned handler=0x800;
    const bool deliver=k.fault==6;
    if (deliver) {
        const Bytes vector={uint8_t(handler),uint8_t(handler>>8),0x00,0xf0};
        std::copy(vector.begin(),vector.end(),bus.ram.data()+4*k.fault);
    }
    if (k.far && k.target<=65535 && k.mod!=3) {
        bus.ram[next_cs*16+k.target]=0x46; // INC SI proves execution at the transferred CS:IP.
        bus.ram[next_cs*16+k.target+1]=0xf4;
    }
    bus.acks=0; bus.ports.clear();
    ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
    auto ini=ref.get_state(); ini.gpr[REG_EDX]=0x543; ref.set_state(ini);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(bus); Example setup;
    bool delivered=false;
    while (!m.cpu.stopped) {
        m.tick(setup);
        if (deliver && !delivered && m.cpu.pc==bios+handler) {
            const auto before=ref.get_state(); const auto step=ref.step();
            check(before.eip==operator_ip && !step.retired && step.events.size()==1 &&
                  step.events[0].kind==EventKind::Exception && step.events[0].vector==k.fault &&
                  !step.events[0].writes_before && !m.cpu.retire_count,"kernel exception or precision differs");
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state()); delivered=true;
        }
        if (m.cpu.retire_count) {
            auto step=ref.step();
            check(m.cpu.retire_count==1 && step.retired && step.events.empty(),"kernel instruction retired despite a Pentium fault");
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state());
        }
    }
    m.state(ref.get_state());
    check(m.written.empty() && m.mem.ports.empty(),"far jump/segment load wrote memory or used I/O");
    // What the program left in memory, then DDR after a flush, before Bochs
    // runs the instruction the RTL stopped at.
    m.memory_matches(__func__,bus.ram.data(),setup);
    if (deliver) {
        check(delivered && m.cpu.stop_reason==1 && m.cpu.pc==bios+handler,"kernel fault did not reach its handler");
    } else if (k.fault || (k.far && k.addr32)) {
        check(m.cpu.pc==bios+operator_ip,"kernel side exit changed IP");
        auto step=ref.step();
        if (k.fault) {
            check(m.cpu.stop_reason==3 && !step.retired && !step.events.empty() &&
                  step.events[0].kind==EventKind::Exception && step.events[0].vector==k.fault &&
                  !step.events[0].writes_before,"kernel exception or precision differs");
        // The far jump through a 32-bit address is legal and not yet built.
        } else check(m.cpu.stop_reason==1 && step.retired && step.events.empty(),"address-size control is not legal on the Pentium");
    } else {
        unsigned expected=k.far ? next_cs*16+k.target+1 : bios+start+code.size();
        check(m.cpu.stop_reason==1 && m.cpu.pc==expected,"kernel fixture stopped at the wrong HLT");
    }
    // At the segment boundary the two fields occupy different cold cache lines.
    // A fault on the first field prevents the selector read; a bad target can
    // only be recognized after the valid selector has been read.
    if (k.mod==0 && k.rm==6 && !k.addr32 && k.direct>=0xfffa && base!=bios) {
        auto seen=[&](unsigned off) {
            return std::find(m.reads.begin(),m.reads.end(),(base+off)&~15u)!=m.reads.end();
        };
        check(seen(offset)==(offset+width<=65536),"invalid source field reached DDR or valid field not fetched");
        if (k.far && offset+width==65536) check(seen(0),"wrapped selector not fetched before target check");
    }
}

struct KernelDataCounts { unsigned movx=0, limits=0, stack=0, stack_limits=0; };

KernelDataCounts kernel_data_helpers(Oracle &ref,Memory &bus) {
    KernelDataCounts c;
    Bytes start;
    for (unsigned i:{0u,2u,3u,4u,5u}) {
        const std::array<unsigned,6> seg={0x3100,0xf000,0x2000,0x1800,0x4000,0x5100};
        start.insert(start.end(),{0xb8,uint8_t(seg[i]),uint8_t(seg[i]>>8),0x8e,uint8_t(0xc0+i*8)});
    }
    start.insert(start.end(),{0xb0,0,0x3c,1});
    for (unsigned opcode:{0xb6u,0xb7u,0xbeu,0xbfu}) for (bool wide:{false,true}) {
        const bool word=opcode&1;
        auto emit=[&](Bytes &code,unsigned mod,unsigned dst,unsigned rm,unsigned seg=0,unsigned disp=0x780e) {
            if (seg) code.push_back(seg);
            if (wide) code.push_back(0x66);
            code.insert(code.end(),{0x0f,uint8_t(opcode),uint8_t((mod<<6)|(dst<<3)|rm)});
            if ((mod==0 && rm==6) || mod==2) code.insert(code.end(),{uint8_t(disp),uint8_t(disp>>8)});
            if (mod==1) code.push_back(0xdc);
        };
        for (unsigned dst=0;dst<8;++dst) {
            HelperCase h; h.code=start;
            for (unsigned rm=0;rm<8;++rm) for (unsigned bits:{0x0u,0x7fu,0x80u,0xffu,0x7fffu,0x8000u,0xffffu}) {
                unsigned src=word ? rm : rm%4;
                mov32(h.code,dst,0x79ecbe8d);
                uint32_t old=0x9d410000 | (word ? bits : rm<4 ? 0x5500|(bits&255) : 0x55|((bits&255)<<8));
                mov32(h.code,src,old);
                emit(h.code,3,dst,rm); ++c.movx;
            }
            h.stop=h.code.size(); run_helper(ref,bus,h);
        }
        for (unsigned seg:{0u,0x26u,0x2eu,0x36u,0x3eu,0x64u,0x65u}) {
            HelperCase h; h.code=start;
            mov32(h.code,REG_EBX,0x21f97039); mov32(h.code,REG_EBP,0x17775c02);
            mov32(h.code,REG_ESI,0x850c1a1f); mov32(h.code,REG_EDI,0x44b303ca);
            for (unsigned mod=0;mod<3;++mod) for (unsigned rm=0;rm<8;++rm) {
                emit(h.code,mod,REG_ECX,rm,seg); ++c.movx;
            }
            h.stop=h.code.size(); run_helper(ref,bus,h);
            HelperCase f; f.code=start;
            if (word) { f.stop=f.code.size(); f.fault=seg==0x36 ? 12 : 13; ++c.limits; }
            emit(f.code,0,REG_ECX,6,seg,65535);
            if (!word) { f.stop=f.code.size(); ++c.movx; }
            run_helper(ref,bus,f);
        }
    }
    auto segment_stack=[](Bytes &code,unsigned seg,bool pop,bool wide) {
        if (wide) code.push_back(0x66);
        if (seg<4) code.push_back(6+seg*8+pop);
        else code.insert(code.end(),{0x0f,uint8_t(0xa0+(seg-4)*8+pop)});
    };
    for (bool wide:{false,true}) for (unsigned src=0;src<6;++src) {
        for (unsigned dst:{0u,2u,3u,4u,5u}) {
            for (unsigned sp:{0u,4u,0x7311u,0xfffeu}) {
                HelperCase h; h.code=start; mov32(h.code,REG_ESP,0xab7c0000|sp);
                segment_stack(h.code,src,false,wide); segment_stack(h.code,dst,true,wide);
                h.code.insert(h.code.end(),{0x8c,uint8_t(0xc0+8*dst+REG_EDX)});
                h.stop=h.code.size(); run_helper(ref,bus,h); ++c.stack;
            }
        }
        for (bool pop:{false,true}) {
            if (pop && src==1) continue;
            HelperCase f; f.code=start; mov32(f.code,REG_ESP,0x4aa00000|(pop ? 65535 : wide ? 3 : 1));
            f.stop=f.code.size(); f.fault=12; segment_stack(f.code,src,pop,wide);
            run_helper(ref,bus,f); ++c.stack_limits;
        }
    }
    return c;
}

void kernel_helpers(Oracle &ref,Memory &bus) {
    unsigned far=0,load=0,faults=0,overrides=0;
    auto test=[&](const KernelCase &k) {
        try { kernel_case(ref,bus,k); }
        catch (...) {
            std::fprintf(stderr,"kernel far=%u wide=%u addr32=%u mod=%u rm=%u override=%02x dest=%u off=%04x target=%08x fault=%u\n",
                         k.far,k.wide,k.addr32,k.mod,k.rm,k.seg,k.dest,k.direct,k.target,k.fault); throw;
        }
        if (k.fault) ++faults; else if (k.addr32) ++overrides; else if (k.far) ++far; else ++load;
    };
    for (bool wide:{false,true}) for (unsigned seg:{0u,0x26u,0x2eu,0x36u,0x3eu,0x64u,0x65u}) {
        KernelCase k; k.wide=wide; k.seg=seg;
        for (unsigned mod=0;mod<3;++mod) for (unsigned rm=0;rm<8;++rm) {
            k.mod=mod; k.rm=rm; test(k);
        }
        k.mod=0; k.rm=6;
        for (unsigned off=0xfffa;off<=0xffff;++off) {
            k.direct=off; const unsigned width=wide ? 4 : 2;
            bool bad=off+width>65536 || ((off+width)&65535)==65535;
            k.fault=bad ? (seg==0x36 ? 12 : 13) : 0; test(k);
        }
        if (wide) { k.direct=0xfffc; k.target=0x10000; k.fault=13; test(k); }
    }
    for (unsigned r=0;r<8;++r) { KernelCase k; k.mod=3; k.rm=r; k.fault=6; test(k); }
    for (bool wide:{false,true}) { KernelCase k; k.wide=wide; k.addr32=true; k.rm=5; test(k); }
    for (bool wide:{false,true}) for (unsigned dest:{0u,2u,3u,4u,5u}) {
        KernelCase k; k.far=false; k.wide=wide; k.dest=dest;
        for (unsigned seg:{0u,0x26u,0x2eu,0x36u,0x3eu,0x64u,0x65u}) {
            k.seg=seg;
            for (unsigned mod=0;mod<3;++mod) for (unsigned rm=0;rm<8;++rm) {
                k.mod=mod; k.rm=rm; test(k);
            }
            k.mod=0; k.rm=6; k.direct=0xfffe; test(k);
            k.direct=0xffff; k.fault=seg==0x36 ? 12 : 13; test(k);
            k.direct=0x711e; k.fault=0;
        }
        k.mod=3; k.seg=0;
        for (unsigned rm=0;rm<8;++rm) { k.rm=rm; test(k); }
        k.mod=0; k.rm=5; k.addr32=true; test(k);
    }
    for (unsigned dest:{1u,6u,7u}) for (unsigned mod:{0u,3u}) {
        KernelCase k; k.far=false; k.dest=dest; k.mod=mod; k.fault=6; test(k);
    }
    auto data=kernel_data_helpers(ref,bus);
    auto frame=kernel_frames(ref,bus);
    std::printf("{\"status\":\"pass\",\"far_jumps\":%u,\"selector_loads\":%u,\"faults\":%u,\"address_size_stops\":%u,"
                "\"movx\":%u,\"movx_faults\":%u,\"selector_stack_pairs\":%u,\"selector_stack_faults\":%u,"
                "\"enter_leave\":%u,\"standalone_leave\":%u,\"frame_faults\":%u,\"nested_stops\":%u,\"ah_flag_transfers\":%u}\n",
                far,load,faults,overrides,data.movx,data.limits,data.stack,data.stack_limits,
                frame.pairs,frame.leaves,frame.faults,frame.nested,frame.flags);
}
