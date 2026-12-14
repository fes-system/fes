enum class FarOperand { Direct, Sib, Wrap, OffsetPage, SelectorPage, OffsetLimit, SelectorLimit, StackLimit,
                        TargetLimit, NotPresent, BadSelector };

void protected_far_pointer(Oracle &ref,Memory &bus,bool wide,FarOperand kind) {
    HelperCase h;
    const bool wrapped=kind==FarOperand::Wrap, sib=kind==FarOperand::Sib;
    const bool page_fault=kind==FarOperand::OffsetPage || kind==FarOperand::SelectorPage;
    const bool segment_fault=kind==FarOperand::OffsetLimit || kind==FarOperand::SelectorLimit || kind==FarOperand::StackLimit;
    const bool ss=kind==FarOperand::StackLimit;
    const unsigned size=wide ? 4 : 2;
    const unsigned offset=wrapped ? 0x10000-size : (segment_fault || page_fault) ? 0x1000-size : 0x620;
    const unsigned selector_offset=(offset+size)&0xffff;
    const unsigned base=ss ? 0 : 0x21000;
    const unsigned limit=kind==FarOperand::OffsetLimit ? offset+size-2 : segment_fault ? 0x1000 : 0xffff;
    auto put=[&](unsigned address,Bytes bytes){h.initial_memory.push_back({address,bytes});};
    auto dword=[&](unsigned address,unsigned data){put(address,{uint8_t(data),uint8_t(data>>8),uint8_t(data>>16),uint8_t(data>>24)});};
    auto descriptor=[&](unsigned address,unsigned b,unsigned l,unsigned access,unsigned flags) {
        put(address,{uint8_t(l),uint8_t(l>>8),uint8_t(b),uint8_t(b>>8),uint8_t(b>>16),uint8_t(access),
                     uint8_t(flags | ((l>>16)&15)),uint8_t(b>>24)});
    };
    put(0x300,{39,0,0,0x40,0,0,0,0,0xff,7,0,0x60,0,0});
    descriptor(0x4008,bios,0xffff,0x9b,0); // 16-bit monitor CS
    descriptor(0x4010,0,ss ? limit : 0xffff,0x93,0x40);
    descriptor(0x4018,base,limit,0x93,0x40);
    descriptor(0x4020,0x5000,0xff,0x82,0);
    const unsigned target=wide ? 0x11080 : 0x1080;
    descriptor(0x50a0,wide ? bios-0x10000 : bios,kind==FarOperand::TargetLimit ? target-1 : target,
               kind==FarOperand::NotPresent ? 0x1a : 0x9a,0x40);
    dword(base+offset,target);
    put(base+selector_offset,{uint8_t(kind==FarOperand::BadSelector ? 0xf8 : 0xa4),0});
    for (unsigned vector:{11u,12u,13u,14u})
        put(0x6000+8*vector,{0,8,8,0,0,0x8e,0,0});
    dword(0x9000,0xa067);
    for (unsigned page:{0u,1u,4u,5u,6u,7u,0xau,0x21u,0x22u,0x30u,0xf0u,0xf1u})
        dword(0xa000+4*page,page*4096+0x67);
    if (page_fault || segment_fault) dword(0xa000+4*((base+offset+(kind==FarOperand::OffsetPage ? 0 : size))>>12),0);
    h.code={0x0f,0x01,0x16,0,3,0x0f,0x01,0x1e,8,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
            0xea,0,2,8,0};
    h.transfer_at=0x200;
    auto &c=h.transfer;
    c={0xb8,0x20,0,0x0f,0x00,0xd0,0xb8,0x10,0,0x8e,0xd0,0xbc,0xf0,0x0f,0xb8,0x18,0,0x8e,0xe0};
    if (sib) {mov32(c,REG_EBX,0x600); mov32(c,REG_ESI,0x10);}
    mov32(c,REG_EAX,0x9000); c.insert(c.end(),{0x0f,0x22,0xd8});
    mov32(c,REG_EAX,0xe0010011); c.insert(c.end(),{0x0f,0x22,0xc0});
    const unsigned fault_ip=h.transfer_at+c.size();
    if (wide) c.push_back(0x66);
    if (sib) c.push_back(0x67);
    c.push_back(ss ? 0x36 : 0x64);
    if (sib) c.insert(c.end(),{0xff,0x2c,0x73}); // FS:[EBX+ESI*2]
    else c.insert(c.end(),{0xff,0x2e,uint8_t(offset),uint8_t(offset>>8)});
    h.stop=0x1080;
    if (page_fault || segment_fault || kind==FarOperand::NotPresent || kind==FarOperand::TargetLimit || kind==FarOperand::BadSelector) {
        h.delivered_vector=page_fault ? 14 : ss ? 12 : kind==FarOperand::NotPresent ? 11 : 13;
        h.stop=0x800; h.handler_linear=bios+h.stop;
        if (page_fault) {
            h.page_fault_ip=fault_ip; h.fault_address=base+offset+(kind==FarOperand::SelectorPage ? size : 0);
        }
        if (page_fault || segment_fault) h.no_data_lines.push_back(0x50a0);
    }
    run_helper(ref,bus,h);
}

enum class FarReturn { Loader, HighStack, DropArguments, WrapSp, MissingStackPage, SplitSelector,
                       SelectorLimit, TargetLimit, NotPresent, NullSelector };

void protected_far_return(Oracle &ref,Memory &bus,bool wide,FarReturn kind) {
    const bool stack32=kind!=FarReturn::WrapSp;
    const bool page_fault=kind==FarReturn::MissingStackPage || kind==FarReturn::SplitSelector;
    const bool clean=kind==FarReturn::DropArguments || kind==FarReturn::WrapSp;
    const unsigned size=wide ? 4 : 2, base=kind==FarReturn::Loader ? 0x2baf0 : 0x20000;
    const unsigned stack=kind==FarReturn::HighStack ? 0x1074c : kind==FarReturn::WrapSp ? 0xfff0 :
        kind==FarReturn::MissingStackPage ? 0x1000 : kind==FarReturn::SplitSelector ? 0x1000-size-1 : 0x74c;
    const unsigned limit=kind==FarReturn::SelectorLimit ? stack+2*size-2 : 0x1ffff;
    // Live CWSDPR0 stack 008C:074C contains the dwords 1358,A4.
    const unsigned target=wide && kind!=FarReturn::Loader ? 0x11358 : 0x1358;
    HelperCase h;
    auto put=[&](unsigned address,Bytes bytes){h.initial_memory.push_back({address,bytes});};
    auto dword=[&](unsigned address,unsigned data){put(address,{uint8_t(data),uint8_t(data>>8),uint8_t(data>>16),uint8_t(data>>24)});};
    auto descriptor=[&](unsigned address,unsigned b,unsigned l,unsigned access,unsigned flags) {
        put(address,{uint8_t(l),uint8_t(l>>8),uint8_t(b),uint8_t(b>>8),uint8_t(b>>16),uint8_t(access),
                     uint8_t(flags | ((l>>16)&15)),uint8_t(b>>24)});
    };
    put(0x300,{39,0,0,0x40,0,0,0,0,0xff,7,0,0x60,0,0});
    descriptor(0x4008,bios,0xffff,0x9b,0);
    descriptor(0x4010,base,limit,0x93,stack32 ? 0x40 : 0);
    descriptor(0x4020,0x5000,0xff,0x82,0);
    descriptor(0x50a0,target>0xffff ? bios-0x10000 : bios,kind==FarReturn::TargetLimit ? target-1 : target,
               kind==FarReturn::NotPresent ? 0x1a : 0x9a,0x40);
    for (unsigned vector:{11u,12u,13u,14u}) put(0x6000+8*vector,{0,8,8,0,0,0x8e,0,0});
    dword(base+stack,target);
    dword(base+stack+size,kind==FarReturn::NullSelector ? 0xabcd0000 : kind==FarReturn::Loader ? 0xa4 : 0xabc000a4);
    dword(0x9000,0xa067);
    for (unsigned page:{0u,4u,5u,6u,0xau,0x20u,0x21u,0x2cu,0x2fu,0x30u,0xf0u,0xf1u})
        dword(0xa000+4*page,page*4096+0x67);
    if (page_fault) dword(0xa000+4*0x21,0);
    h.code={0x0f,0x01,0x16,0,3,0x0f,0x01,0x1e,8,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
            0xea,0,2,8,0};
    h.transfer_at=0x200;
    auto &c=h.transfer;
    c={0xb8,0x20,0,0x0f,0x00,0xd0,0xb8,0x10,0,0x8e,0xd0};
    mov32(c,REG_ESP,stack|(stack32 ? 0u : 0xaabb0000u));
    mov32(c,REG_EAX,0x9000);c.insert(c.end(),{0x0f,0x22,0xd8});
    mov32(c,REG_EAX,0xe0010011);c.insert(c.end(),{0x0f,0x22,0xc0});
    const unsigned fault_ip=h.transfer_at+c.size();
    if (wide) c.push_back(0x66);
    if (clean) c.insert(c.end(),{0xca,0x40,0}); else c.push_back(0xcb);
    h.stop=0x1358;
    if (page_fault || kind==FarReturn::SelectorLimit || kind==FarReturn::TargetLimit ||
            kind==FarReturn::NotPresent || kind==FarReturn::NullSelector) {
        h.delivered_vector=page_fault ? 14 : kind==FarReturn::SelectorLimit ? 12 : kind==FarReturn::NotPresent ? 11 : 13;
        h.stop=0x800; h.handler_linear=bios+h.stop;
        if (page_fault) {
            h.page_fault_ip=fault_ip;
            h.fault_address=kind==FarReturn::SplitSelector ? base+0x1000 : base+stack+size;
        }
        if (page_fault || kind==FarReturn::SelectorLimit) h.no_data_lines.push_back(0x50a0);
    }
    run_helper(ref,bus,h);
}

enum class SegmentStack { Client, All, WordAtPageEnd, PageFault, ShortStack, MissingES, MissingSS, NullSS,
                          BadSelector, DescriptorPage, NullES };

HelperCase client_stack_fixture(unsigned ss_base,unsigned ss_limit,bool big_stack,unsigned old_esp,unsigned cs_limit=0xdffff) {
    HelperCase h;
    auto put=[&](unsigned a,Bytes bytes){h.initial_memory.push_back({a,bytes});};
    auto dword=[&](unsigned a,unsigned n){put(a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});};
    auto descriptor=[&](unsigned address,unsigned b,unsigned l,unsigned access,unsigned flags) {
        put(address,{uint8_t(l),uint8_t(l>>8),uint8_t(b),uint8_t(b>>8),uint8_t(b>>16),uint8_t(access),
                     uint8_t(flags | ((l>>16)&15)),uint8_t(b>>24)});
    };
    put(0x300,{39,0,0,0x40,0,0,0,0,0xff,7,0,0x60,0,0});
    descriptor(0x4008,bios,0xffff,0x9b,0);
    // A second LDT page supplies the selector of the faulting POP, so the
    // current CS, data, stack and exception handler can still be accessed.
    descriptor(0x4020,0x5000,0x1fff,0x82,0);
    descriptor(0x5088,ss_base,ss_limit,0x93,big_stack ? 0x40 : 0);
    descriptor(0x50a0,0x10000000,cs_limit,0x9b,0x40);
    descriptor(0x50a8,0x10000000,0xdffff,0x93,0x40);
    descriptor(0x5150,0x10000000,0xdffff,0x13,0x40); // nonpresent segment
    for (unsigned vector:{11u,12u,13u,14u}) put(0x7000+8*vector,{0,8,8,0,0,0x8e,0,0});
    put(0x30a,{0,0x70,0,0}); // IDT is outside the second LDT page
    dword(0x9000,0xa067); dword(0x9000+0x100,0xb067);
    dword(0xb000+4,0x34067); // original client linear page 10001000
    for (unsigned page:{0u,4u,5u,6u,7u,0xau,0x20u,0x21u,0x2bu,0x2cu,0x2fu,0x30u,0x31u,0xf0u})
        dword(0xa000+4*page,page*4096+0x67);
    h.code={0x0f,0x01,0x16,0,3,0x0f,0x01,0x1e,8,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0xea,0,2,8,0};
    h.transfer_at=0x200;
    auto &c=h.transfer;
    c={0xb8,0x20,0,0x0f,0x00,0xd0,0xb8,0x8c,0,0x8e,0xd0,0x8e,0xc0,0x8e,0xe0,0xb8,0xac,0,0x8e,0xd8};
    mov32(c,REG_ESP,old_esp); mov32(c,REG_EAX,0x9000); c.insert(c.end(),{0x0f,0x22,0xd8});
    mov32(c,REG_EAX,0xe0010011); c.insert(c.end(),{0x0f,0x22,0xc0,0x66,0xea,0xa8,0x10,0,0,0xa4,0});
    return h;
}

enum class AllStack { RoundTrip, Wrap16, ExpandDown, Flat, PushPage, PushLimit, DiscardPage, DiscardLimit };

void real_all_stack(Oracle &ref,Memory &bus,bool wide,AllStack kind) {
    const unsigned size=wide ? 4 : 2;
    const bool push_fault=kind==AllStack::PushLimit, pop_fault=kind==AllStack::DiscardLimit;
    const unsigned sp=push_fault ? 4*size-1 : pop_fault ? 0x10000-4*size+1 : 0x1002;
    HelperCase h;
    if (push_fault || pop_fault) {
        // Make the exception undeliverable on the oracle as well. Otherwise
        // its IVT delivery overwrites the partial PUSH frame we are checking.
        h.code={0x0f,0x01,0x1e,0,3};
        h.initial_memory.push_back({0x300,Bytes(6,0)});
    }
    h.code.insert(h.code.end(),{0xb8,0,0x20,0x8e,0xd0});
    for (unsigned r=0;r<8;++r)
        mov32(h.code,r,r==REG_ESP ? 0x98760000|sp : 0x59126800+0x129*r);
    if (push_fault || pop_fault) {
        h.stop=h.code.size();
        h.fault=12;
        h.undelivered_write_bytes=push_fault ? 3*size : 0;
    }
    if (!pop_fault) {
        if (wide) h.code.push_back(0x66);
        h.code.push_back(0x60);
    }
    if (!push_fault) {
        if (wide) h.code.push_back(0x66);
        h.code.push_back(0x61);
    }
    if (!h.fault) h.stop=h.code.size();
    run_helper(ref,bus,h);
}

void protected_all_stack(Oracle &ref,Memory &bus,bool code32,bool wide,bool big_stack,AllStack kind) {
    constexpr unsigned ip=0x10a8;
    const unsigned size=wide ? 4 : 2;
    const bool flat=kind==AllStack::Flat, down=kind==AllStack::ExpandDown || kind==AllStack::PushLimit;
    const bool push_fault=kind==AllStack::PushPage || kind==AllStack::PushLimit;
    const bool pop_fault=kind==AllStack::DiscardPage || kind==AllStack::DiscardLimit;
    const unsigned base=flat ? 0x10000000 : 0x20000;
    const unsigned sp=flat ? 0x202c : kind==AllStack::Wrap16 ? 1 :
                      kind==AllStack::PushPage ? 0x1000+3*size : kind==AllStack::DiscardPage ? 0x1000-3*size :
                      big_stack ? 0x10776 : 0x776;
    const unsigned old_esp=sp | (big_stack ? 0 : 0x65430000);
    const unsigned limit=kind==AllStack::PushLimit ? sp-4*size :
                         kind==AllStack::DiscardLimit ? sp+4*size-2 : down ? 0x10000 : 0x1ffff;
    auto h=client_stack_fixture(base,limit,big_stack,old_esp);
    auto put=[&](unsigned a,Bytes bytes){h.initial_memory.push_back({a,bytes});};
    auto dword=[&](unsigned a,uint32_t n) {
        put(a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});
    };
    if (!code32) put(0x50a6,{0x0d});
    if (down) put(0x508d,{0x97});
    if (flat) {
        put(0x5088,{0xff,0xff,0,0,0,0x93,0xcf,0x10});
        put(0x50a8,{0xff,0xff,0,0,0,0x93,0xcf,0x10});
        dword(0xb008,0x38067);
    }
    if (kind==AllStack::PushPage) dword(0xa000+4*0x20,0);
    if (kind==AllStack::DiscardPage) dword(0xa000+4*0x21,0);
    Bytes setup;
    for (unsigned r=0;r<8;++r) if (r!=REG_ESP) mov32(setup,r,0x81237400+0x129*r);
    h.transfer.insert(h.transfer.end()-8,setup.begin(),setup.end());
    Bytes code;
    auto op=[&](bool pop) {
        if (kind==AllStack::RoundTrip) code.insert(code.end(),{0x64,0x67}); // ignored by implicit SS stack
        if (wide!=code32) code.push_back(0x66);
        code.push_back(pop ? 0x61 : 0x60);
    };
    if (!pop_fault) op(false);
    if (flat) {
        // Replace the saved stack pointer with poison. POPA must advance the
        // actual SP/ESP across that slot, not load the value it read.
        if (!wide) code.push_back(0x66);
        code.insert(code.end(),{0xc7,0x44,0x24,uint8_t(3*size),0x6a,0xd3});
        if (wide) code.insert(code.end(),{0xac,0x99});
    }
    if (!push_fault) op(true);
    if (!push_fault && !pop_fault) {
        code.insert(code.end(),{0xea,0,8});
        if (code32) code.insert(code.end(),{0,0});
        code.insert(code.end(),{8,0});
    }
    put(0x340a8,code); h.stop=0x800;
    if (pop_fault) {
        for (unsigned slot=0;slot<3;++slot)
            dword(base+sp+slot*size,0x5badbad0+slot);
        dword(base+sp+3*size,0xdeadbeef);
        h.delivered_vector=kind==AllStack::DiscardPage ? 14 : 12;
        h.handler_linear=bios+0x800;
        if (kind==AllStack::DiscardPage) {
            h.page_fault_ip=ip;
            h.fault_address=base+sp+3*size;
            // Read the DUT's own CR2. A skipped memory access would fault
            // on a later slot instead, changing this register comparison.
            put(h.handler_linear,{0x0f,0x20,0xd3,0xf4}); h.stop=0x803;
        }
    }
    if (push_fault) {
        // The same bad stack cannot deliver an exception here. Compare the
        // exact first fault, preceding stores and unchanged architectural state.
        h.code.erase(h.code.begin()+5,h.code.begin()+10);
        put(0x40,Bytes(8,0)); put(0x68,Bytes(16,0));
        h.fault=kind==AllStack::PushPage ? 14 : 12;
        h.page_error=kind==AllStack::PushPage ? 2 : 0;
        h.stop=0x10000000+ip-bios;
        h.undelivered_write_bytes=3*size;
    }
    run_helper(ref,bus,h);
    if (!push_fault && !pop_fault) {
        check(ref.get_state().gpr[REG_ESP]==old_esp,"all-register round trip changed ESP");
        const unsigned slot=(sp-5*size)&(big_stack ? UINT32_MAX : 0xffff);
        const unsigned saved_sp=(flat ? 0x36000 : base)+slot;
        const unsigned expected=flat ? 0x99acd36a : old_esp;
        for (unsigned b=0;b<size;++b)
            check(bus.ram[saved_sp+b]==uint8_t(expected>>(8*b)),"wrong PUSHA/POPA saved stack-pointer slot");
    }
}

void protected_segment_stack(Oracle &ref,Memory &bus,bool wide,bool big_stack,SegmentStack kind) {
    const unsigned size=wide ? 4 : 2;
    const bool capture=kind==SegmentStack::Client;
    const bool wraps=kind==SegmentStack::All && !big_stack;
    const unsigned ss_base=capture ? 0x2baf0 : 0x20000;
    const unsigned sp=capture ? 0x770 : wraps ? 1 : kind==SegmentStack::WordAtPageEnd ? 0xffe + size :
                      kind==SegmentStack::PageFault ? 0x1000 : big_stack ? 0x10770 : 0x770;
    const unsigned old_esp=sp | (big_stack ? 0 : 0xacdc0000);
    const bool pair=capture || kind==SegmentStack::All || kind==SegmentStack::WordAtPageEnd;
    const unsigned stack_slot=pair ? ((sp-size)&(big_stack ? UINT32_MAX : 0xffff)) : sp;
    const bool pop_ss=kind==SegmentStack::MissingSS || kind==SegmentStack::NullSS;
    auto h=client_stack_fixture(ss_base,kind==SegmentStack::ShortStack ? stack_slot : capture ? 0xffff : 0x1ffff,big_stack,old_esp);
    auto put=[&](unsigned a,Bytes bytes){h.initial_memory.push_back({a,bytes});};
    auto dword=[&](unsigned a,unsigned n){put(a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});};
    if (kind==SegmentStack::WordAtPageEnd || kind==SegmentStack::PageFault) dword(0xa000+4*0x21,0);
    if (kind==SegmentStack::DescriptorPage) dword(0xa000+4*6,0);
    const unsigned selector=kind==SegmentStack::NullSS || kind==SegmentStack::NullES ? 0 :
                            kind==SegmentStack::BadSelector ? 0xfff8 : kind==SegmentStack::DescriptorPage ? 0x1004 : 0x154;
    dword(ss_base+stack_slot,pair ? 0x008c3246 : 0x008c0000|selector);
    Bytes client;
    auto op=[&](unsigned seg,bool pop){
        if (!wide) client.push_back(0x66);
        if (seg<4) client.push_back(uint8_t(6+seg*8+pop));
        else client.insert(client.end(),{0x0f,uint8_t(0xa0+8*(seg-4)+pop)});
    };
    unsigned dst=pop_ss ? 2 : 0;
    if (pair) op(3,false);
    const unsigned pop_ip=0x10a8+client.size();
    op(dst,true);
    client.insert(client.end(),{0x8c,uint8_t(0xc2+8*dst)}); // selector -> EDX, compare with Bochs
    if (kind==SegmentStack::All) {
        for (unsigned seg:{0u,1u,2u,3u,4u,5u}) {
            unsigned dest=seg==1 ? 0 : seg;
            op(seg,false); op(dest,true);
            client.insert(client.end(),{0x8c,uint8_t(0xc2+8*dest)});
        }
    }
    client.insert(client.end(),{0xea,0,8,0,0,8,0});
    put(0x340a8,client); h.stop=0x800;
    if (!pair && kind!=SegmentStack::NullES) {
        bool paging=kind==SegmentStack::PageFault || kind==SegmentStack::DescriptorPage;
        h.delivered_vector=paging ? 14 : kind==SegmentStack::MissingES ? 11 :
                           kind==SegmentStack::ShortStack || kind==SegmentStack::MissingSS ? 12 : 13;
        h.handler_linear=bios+0x800;
        put(h.handler_linear,{0x8c,uint8_t(0xc2+8*dst),0xf4}); h.stop=0x802;
        if (paging) {
            h.page_fault_ip=pop_ip;
            h.fault_address=kind==SegmentStack::PageFault ? ss_base+sp : 0x6000;
        }
    }
    run_helper(ref,bus,h);
    if (capture) {
        check(bus.ram[ss_base+stack_slot]==0xac && !bus.ram[ss_base+stack_slot+1] &&
              bus.ram[ss_base+stack_slot+2]==0x8c && !bus.ram[ss_base+stack_slot+3],
              "32-bit PUSH DS must preserve the two bytes above the selector");
    }
}

enum class NearClient { Original, StackAliases, CallTarget, RetTarget, JmpTarget, ShortTarget,
                        RetPage, PopPage, RetLimit, PopLimit, ResumeFlag };

void client_lea(Oracle &ref, Memory &bus, bool resume) {
    auto h=client_stack_fixture(0x20000,0x1ffff,true,0x770);
    auto put=[&](unsigned address, Bytes bytes){h.initial_memory.push_back({address,bytes});};
    const Bytes code={
        0x8d,0x45,0xcc,                       // Original: LEA EAX,[EBP-34h]
        0xb9,0xfc,0xff,0xff,0xff,
        0xba,8,0,0,0,
        0x8d,0x04,0x11,                      // Original: wrap ECX+EDX to 4
        0xbe,3,0,0,0,
        0x8d,0x04,0xb5,4,0,0,0,             // Original: no base, ESI*4+4
        0x66,0x8d,0x4c,0x55,0xfc,           // LEA CX,[EBP+EDX*2-4]
        0x67,0x8d,0x54,0xfe,                // LEA EDX,[SI-2]
        0x64,0x66,0x67,0x8d,0x74,0xfc,      // LEA SI,[SI-4], ignore FS
        0xea,0,8,0,0,8,0
    };
    const Bytes setup={
        0xbd,0x4c,0xb3,0x11,0,              // EBP addresses an unmapped page above SS's limit.
        0xb0,0,0x3c,1                        // Set condition flags before LEA.
    };
    Bytes client=setup;
    if (resume) {
        client.push_back(0xcf);             // IRETD with RF set to the first LEA.
        put(0x20770,{uint8_t(0xa8+client.size()),0x10,0,0,0xa4,0,0,0,0x93,0,1,0});
    }
    client.insert(client.end(),code.begin(),code.end());
    put(0x340a8,client);
    h.stop=0x800;
    run_helper(ref,bus,h);
}

void client_register_conditions(Oracle &ref, Memory &bus, uint32_t flags, bool bits) {
    auto h=client_stack_fixture(0x20000,0x1ffff,true,0x770);
    auto put=[&](unsigned address, Bytes bytes){h.initial_memory.push_back({address,bytes});};
    Bytes code;
    if (bits) {
        code={0xbb,0x30,1,0,0,0xba,0x24,0,0,0,0xbe,0,0,0,0};
    }
    code.push_back(0xcf); // IRETD with RF set into a bounded client.
    const uint8_t return_ip=uint8_t(0xa8+code.size());
    if (bits) {
        code.insert(code.end(),{0x0f,0xab,0xde,0x0f,0xa3,0xd3, // Original BTS ESI,EBX and BT EBX,EDX
                                0x0f,0xb3,0xd3,0x0f,0xbb,0xde,
                                0x66,0x0f,0xba,0xee,0x30,     // BTS SI,30h
                                0x66,0x0f,0xba,0xf6,0x30,     // BTR SI,30h
                                0x66,0x0f,0xba,0xe6,0x30,     // BT SI,30h
                                0x66,0x0f,0xba,0xfe,0x30});   // BTC SI,30h
    } else {
        code.insert(code.end(),{0x0f,0x95,0xc0});          // Original SETNE AL
        for (unsigned condition=0;condition<16;++condition)
            code.insert(code.end(),{0x0f,uint8_t(0x90+condition),uint8_t(0xc0+(condition&7))});
        code.insert(code.end(),{0x64,0x67,0x66,0x0f,0x94,0xc4}); // SETE AH
    }
    code.insert(code.end(),{0xea,0,8,0,0,8,0});
    put(0x20770,{return_ip,0x10,0,0,0xa4,0,0,0,uint8_t(flags),uint8_t(flags>>8),1,0});
    put(0x340a8,code);
    h.stop=0x800;
    run_helper(ref,bus,h);
}

void client_near_control(Oracle &ref,Memory &bus,bool wide,bool big_stack,NearClient kind) {
    const bool page=kind==NearClient::PopPage || kind==NearClient::RetPage;
    const bool limit=kind==NearClient::PopLimit || kind==NearClient::RetLimit;
    const bool successful=kind==NearClient::Original || kind==NearClient::StackAliases || kind==NearClient::ResumeFlag;
    const unsigned size=wide ? 4 : 2, base=kind==NearClient::Original ? 0x2baf0 : 0x20000;
    const unsigned sp=page ? 0x1000 : kind==NearClient::Original ? 0x770 : big_stack ? 0x10770 : 0x770;
    const unsigned original_esp=big_stack ? sp : (0x3acb0000 | sp);
    auto h=client_stack_fixture(base,limit ? sp : kind==NearClient::Original ? 0xffff : 0x1ffff,big_stack,original_esp,successful ? 0xdffff : 0x10af);
    auto put=[&](unsigned a,Bytes bytes){h.initial_memory.push_back({a,bytes});};
    auto dword=[&](unsigned a,unsigned n){put(a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});};
    Bytes client;
    const Bytes exit={0xea,0,8,0,0,8,0};
    if (kind==NearClient::Original) {
        put(0x341ef,{0x50,0xe8,0xf1,0,0,0,0x58}); // original PUSH EAX; CALL 12e6
        put(0x341f6,exit);
        dword(0xb000+4*0x63,0x36067); dword(0x36408,0x13579bdf);
        put(0x342e6,{0xa1,8,0x34,6,0,0x03,0x44,0x24,4,0xeb,5});
        put(0x342f6,{0x56,0x57,0x53,0x5b,0x5f,0x5e,0xc3});
        client={0xe9,0x42,1,0,0}; // enter at original 100011EF
    } else if (kind==NearClient::ResumeFlag) {
        // A fault retry reaches a direct jump with RF set. It clears on retirement.
        dword(base+sp,0x10b0); dword(base+sp+4,0xa4); dword(base+sp+8,0x10002);
        client={0xcf}; // IRETD to the recovered CS32 frame
        Bytes branch;
        if (!wide) branch.push_back(0x66);
        branch.insert(branch.end(),{0xeb,1,0xf4});
        branch.insert(branch.end(),exit.begin(),exit.end()); put(0x340b0,branch);
    } else if (kind==NearClient::StackAliases) {
        auto op=[&](unsigned n){if (!wide) client.push_back(0x66); client.push_back(uint8_t(n));};
        for (unsigned r=0;r<8;++r) { op(0x50+r); op(0x58+r); }
        op(0x53); op(0xe8); client.push_back(uint8_t(exit.size()));
        for (unsigned n=1;n<size;++n) client.push_back(0);
        client.insert(client.end(),exit.begin(),exit.end());
        op(0xc2); client.insert(client.end(),{uint8_t(size),0}); // return and discard pushed argument
    } else {
        dword(base+sp,0x1234);
        if (page) dword(0xa000+4*0x21,0);
        if (!wide) client.push_back(0x66);
        if (kind==NearClient::CallTarget || kind==NearClient::JmpTarget) {
            client.push_back(kind==NearClient::CallTarget ? 0xe8 : 0xe9); client.push_back(0x40);
            for (unsigned n=1;n<size;++n) client.push_back(0);
        } else if (kind==NearClient::ShortTarget) client.insert(client.end(),{0xeb,0x40});
        else client.push_back(kind==NearClient::PopPage || kind==NearClient::PopLimit ? 0x58 : 0xc3);
        h.delivered_vector=page ? 14 : limit ? 12 : 13;
        h.handler_linear=bios+0x800;
        if (page) { h.page_fault_ip=0x10a8; h.fault_address=base+sp; }
    }
    put(0x340a8,client); h.stop=0x800;
    run_helper(ref,bus,h);
}

enum class ClientFrame { PushByte, PushImmediate, Leave, SplitPush, SplitLeave,
                         PushLimit, LeaveLimit, WordStackWrap, LeaveWrap };

// The original CRT uses a bounded SS with base 10000000 and limit 0011FFFF.
void client_frame(Oracle &ref,Memory &bus,bool wide,bool big,ClientFrame form,bool captured) {
    const bool leave=form==ClientFrame::Leave || form==ClientFrame::SplitLeave || form==ClientFrame::LeaveLimit || form==ClientFrame::LeaveWrap;
    const bool page=form==ClientFrame::SplitPush || form==ClientFrame::SplitLeave;
    const bool limit=form==ClientFrame::PushLimit || form==ClientFrame::LeaveLimit;
    const bool wrap=form==ClientFrame::WordStackWrap || form==ClientFrame::LeaveWrap;
    const unsigned width=wide ? 4 : 2;
    const unsigned offset=captured ? (leave ? 0x11b2dc : 0x11b308) :
                          page ? 0xfff : wrap ? 0xffff : big ? 0x10770 : 0x770;
    const unsigned base=captured ? 0x10000000 : 0x20000;
    const unsigned esp=captured ? (leave ? 0x11b2d4 : 0x11b30c) :
                       (big ? 0 : 0x3acb0000) | (leave ? 0x740 : (offset+width)&(big ? ~0u : 0xffffu));
    const unsigned ebp=(big ? 0 : 0x507d0000) | offset;
    const unsigned eip=captured ? (leave ? 0x5231a : form==ClientFrame::PushByte ? 0x4d41f : 0x4d440) : 0x10a8;
    const unsigned destination=captured ? 0x38000+(offset&0xfff) : base+offset;
    auto h=client_stack_fixture(base,limit ? offset+width-2 : captured ? 0x11ffff : 0x1ffff,big,esp);
    auto put=[&](unsigned a,Bytes bytes){h.initial_memory.push_back({a,bytes});};
    auto dword=[&](unsigned a,uint32_t n){put(a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});};
    if (captured) {
        // CS32 code and the relocated stack occupy different physical pages.
        dword(0xb000+4*(eip>>12),0x34067);
        dword(0xb000+4*(offset>>12),0x38067);
        put(0x50a0,{0x1f,1,0,0,0,0x9b,0xc0,0x10}); // CS=A4
        put(0x50a8,{0x1f,1,0,0,0,0x93,0xc0,0x10}); // SS=DS=AC, page-granular limit 11FFFF
    }
    Bytes setup;
    if (captured) setup={0xb8,0xac,0,0x8e,0xd0};
    mov32(setup,REG_EBP,ebp);
    h.transfer.insert(h.transfer.end()-8,setup.begin(),setup.end());
    for (unsigned i=0;i<4;++i) h.transfer[h.transfer.size()-6+i]=uint8_t(eip>>(8*i));
    dword(destination,leave ? (captured ? 0x0011b304 : 0x579bc0de) : 0xace04e3f);
    Bytes insn;
    if (!wide) insn.push_back(0x66);
    if (leave) insn.push_back(0xc9);
    else if (form==ClientFrame::PushByte) insn.insert(insn.end(),{0x6a,uint8_t(captured ? 1 : 0x80)});
    else {
        insn.push_back(0x68);
        const uint32_t imm=captured ? 0x00ffffff : 0x894eec10;
        for (unsigned i=0;i<width;++i) insn.push_back(uint8_t(imm>>(8*i)));
    }
    insn.insert(insn.end(),{0xea,0,8,0,0,8,0});
    put(0x34000+(eip&0xfff),insn); h.stop=0x800;
    if (page) dword(0xa000+4*0x21,0); // first byte can translate, second page is absent
    if (page || limit) {
        if (leave) {
            h.delivered_vector=page ? 14 : 12; h.handler_linear=bios+0x800;
            if (page) {h.page_fault_ip=eip; h.fault_address=base+0x1000;}
        } else {
            // This stack cannot accept an exception frame; compare the first fault.
            h.code.erase(h.code.begin()+5,h.code.begin()+10);
            put(0x40,Bytes(8,0)); put(0x68,Bytes(16,0));
            h.fault=page ? 14 : 12; h.page_error=page ? 2 : 0;
            h.stop=0x10000000+eip-bios; h.undelivered_write_bytes=0;
        }
    }
    run_helper(ref,bus,h);
    if (captured) {
        const auto state=ref.get_state();
        if (leave) check(state.gpr[REG_ESP]==0x11b2e0 && state.gpr[REG_EBP]==0x11b304,"original Quake LEAVE frame");
        else {
            uint32_t word=0;
            for (unsigned i=0;i<4;++i) word|=uint32_t(bus.ram[destination+i])<<(8*i);
            check(state.gpr[REG_ESP]==0x11b308 && word==(form==ClientFrame::PushByte ? 1u : 0xffffffu),
                  "original Quake immediate-push frame");
        }
    }
}

enum class FarCall { Thunk, SourcePage, SourceLimit, NotPresent, BadSelector, TargetLimit, StackLimit,
                     FirstSlotPage, SecondSlotPage, DescriptorWrite, TypePriority, CallGate, DescriptorAlias };

void protected_far_call(Oracle &ref,Memory &bus,bool wide,FarCall kind) {
    const bool first=kind==FarCall::FirstSlotPage, second=kind==FarCall::SecondSlotPage;
    const bool missing_stack=first || second || kind==FarCall::TypePriority;
    const bool aliased=kind==FarCall::DescriptorAlias;
    const bool stop_fault=missing_stack || kind==FarCall::StackLimit;
    const unsigned size=wide ? 4 : 2;
    const unsigned ss_base=aliased ? 0x5000 : stop_fault ? 0x20000 : 0x2baf0;
    const unsigned sp=aliased ? 0xc0+2*size : first ? 0x1000+size-1 : second || kind==FarCall::TypePriority ? 0x1000+size : 0x754;
    const unsigned stack_limit=kind==FarCall::StackLimit ? sp-2 : 0xffff;
    auto h=client_stack_fixture(ss_base,stack_limit,true,sp);
    auto put=[&](unsigned addr,Bytes bytes){h.initial_memory.push_back({addr,bytes});};
    auto dword=[&](unsigned addr,unsigned n){put(addr,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});};
    auto descriptor=[&](unsigned addr,unsigned b,unsigned l,unsigned access,unsigned flags){
        put(addr,{uint8_t(l),uint8_t(l>>8),uint8_t(b),uint8_t(b>>8),uint8_t(b>>16),uint8_t(access),
                  uint8_t(flags|((l>>16)&15)),uint8_t(b>>24)});
    };
    // CS=A4 base 10000000, SS=8C base 2BAF0, DS=AC. CALL 10001352
    // through DS:5C070 enters C4:0012 (CS16, base 37010) with ESP=074C.
    h.transfer[h.transfer.size()-6]=0x52; h.transfer[h.transfer.size()-5]=0x13;
    const unsigned pointer=kind==FarCall::SourcePage || kind==FarCall::SourceLimit ? 0x5d000-size : 0x5c070;
    const unsigned target=kind==FarCall::TargetLimit ? (wide ? 0x10012 : 0x370) : 0x12;
    descriptor(0x50c0,0x37010,0x26f,kind==FarCall::NotPresent || kind==FarCall::TypePriority ? 0x1a : aliased ? 0x9b : 0x9a,0);
    if (kind==FarCall::CallGate) put(0x50c0,{0,8,8,0,0,0x8c,0,0});
    if (kind==FarCall::SourceLimit) descriptor(0x50a8,0x10000000,pointer+size,0x93,0x40);
    dword(0xb000+4*0x5c,0x36067);
    dword(0xb000+4*0x5d,0);
    dword(0xa000+4*0x37,0x37067); // identity-map the captured thunk's page
    dword(0x36000+(pointer&0xfff),target);
    put(0x36000+((pointer&0xfff)+size),{uint8_t(kind==FarCall::BadSelector ? 0xf8 : 0xc4),0});
    if (kind==FarCall::DescriptorWrite) dword(0xa000+4*5,0x5065); // RO LDT, CR0.WP=1
    if (missing_stack) dword(0xa000+4*(first ? 0x21 : 0x20),0);
    if (stop_fault) {
        h.code.erase(h.code.begin()+5,h.code.begin()+10); // leave the RTL at the captured operand fault
        put(0x40,Bytes(8,0)); put(0x68,Bytes(16,0));
    }
    Bytes client; if (!wide) client.push_back(0x66);
    client.insert(client.end(),{0xff,0x1d,uint8_t(pointer),uint8_t(pointer>>8),uint8_t(pointer>>16),0});
    const unsigned resume=0x1352+client.size();
    client.insert(client.end(),{0xea,0,8,0,0,8,0});
    put(0x34352,client);
    put(0x37022,wide ? Bytes{0x66,0xcb} : Bytes{0xcb});
    if (!aliased) { dword(ss_base+sp,0x00110901); dword(ss_base+sp+4,0xc4); }
    // A 386 call gate with no parameters, at the caller's privilege, enters
    // 0008:0800 directly; the RTL takes it (#38) and Bochs checks the frame.
    h.stop=0x800;
    if (stop_fault) {
        h.fault=kind==FarCall::StackLimit ? 12 : kind==FarCall::TypePriority ? 11 : 14;
        h.page_error=kind==FarCall::TypePriority ? 0xc4 : h.fault==14 ? 2 : 0;
        h.stop=0x10001352-bios; h.undelivered_write_bytes=second ? size : 0;
    } else if (kind!=FarCall::Thunk && kind!=FarCall::CallGate && !aliased) {
        h.delivered_vector=kind==FarCall::SourcePage || kind==FarCall::DescriptorWrite ? 14 :
                           kind==FarCall::NotPresent ? 11 : 13;
        h.handler_linear=bios+0x800;
        if (kind==FarCall::SourcePage) {h.page_fault_ip=0x1352; h.fault_address=0x1005d000;}
        if (kind==FarCall::DescriptorWrite) {
            put(h.handler_linear,{0x0f,0x20,0xd0,0xf4}); h.stop+=3; // read CR2 after both stack writes
        }
    }
    run_helper(ref,bus,h);
    // The aliased frame overwrites the LDT entry after it was read. The
    // already-checked target must still enter its original code and return.
    if (kind==FarCall::Thunk || aliased) {
        auto read=[&](unsigned addr){unsigned val=0; for(unsigned i=0;i<size;++i) val|=unsigned(bus.ram[addr+i])<<(8*i); return val;};
        check(read(ss_base+sp-2*size)==resume && read(ss_base+sp-size)==0xa4 && (aliased || bus.ram[ss_base+sp]==1),
              "far CALL changed the captured CS/return EIP frame or caller stack");
    }
}

enum class MemTransferFault { None, Source, Stack, Both, Target };

void protected_stack_operand(Oracle &ref,Memory &bus,bool call,MemTransferFault fault) {
    const bool source_fault=fault==MemTransferFault::Source || fault==MemTransferFault::Both;
    const bool stack_fault=fault==MemTransferFault::Stack || fault==MemTransferFault::Both;
    const bool target_fault=fault==MemTransferFault::Target;
    Example setup; install(bus,setup); bus.acks=0; bus.ports.clear();
    auto put=[&](unsigned a,Bytes bytes){ std::copy(bytes.begin(),bytes.end(),bus.ram.data()+a); };
    auto dword=[&](unsigned a,uint32_t n){ put(a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)}); };
    put(bios,{0x0f,0x01,0x16,0,3,0x0f,0x01,0x1e,8,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
              0x66,0xea,0,2,0,0,8,0});
    put(0x300,{31,0,0,0x40,0,0,0,0,0xff,7,0,0x60,0,0});
    put(0x4008,{0xff,0xff,0,0,0,0x9a,0x41,0,0xff,0xff,0,0,0,0x92,0xcf,0,
                0xff,0xff,0,0,0,0x92,0x43,0}); // CS 1FFFFh and 32-bit SS 3FFFFh
    put(0x6070,{0,8,8,0,0,0x8e,0,0}); put(0x6068,{0x80,8,8,0,0,0x8e,0,0});
    dword(0x9000,0xa067);
    for (unsigned page:{0u,4u,6u,0xau,0x22u,0x23u,0x34u,0x35u,0x15u}) dword(0xa000+4*page,page*4096+0x67);
    if (source_fault) dword(0xa000+4*0x23,0);
    if (stack_fault) dword(0xa000+4*0x35,0);
    constexpr unsigned source=0x22ffe,sp=0x35002,call_target=0x15000;
    const unsigned value=call ? (target_fault ? 0x20000 : call_target) : 0x9152aa57;
    dword(source,value); put(call_target,{0xf4});
    put(0x800,{0x0f,0x20,0xd3,0xc7,5,0x8c,0xa0,0,0,0x67,0x30,2,0,0x83,0xc4,4,0xcf});
    put(0x880,{0xc7,5,0xfe,0x2f,2,0,0,0x50,1,0,0x83,0xc4,4,0xcf});
    Bytes code={0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0xb8,24,0,0,0,0x8e,0xd0};
    auto imm=[&](unsigned reg,uint32_t n){code.insert(code.end(),{uint8_t(0xb8+reg),uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});};
    imm(REG_ESP,sp); imm(REG_EBP,source+0x98);
    imm(REG_EAX,0x9000); code.insert(code.end(),{0x0f,0x22,0xd8});
    imm(REG_EAX,0xe0010011); code.insert(code.end(),{0x0f,0x22,0xc0});
    const unsigned ip=0x200+code.size(),next=ip+6;
    code.insert(code.end(),{0xff,uint8_t(call ? 0x95 : 0xb5),0x68,0xff,0xff,0xff,0xf4});
    put(0x200,code);
    ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
    auto initial=ref.get_state(); initial.gpr[REG_EDX]=0x543; ref.set_state(initial);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(bus); bool handler=false,retired=false;
    while (!m.cpu.stopped) {
        m.tick(setup);
        if ((m.cpu.pc==0x800 || m.cpu.pc==0x880) && !handler) {
            const auto before=ref.get_state(); const auto step=ref.step();
            check(!step.retired && !m.cpu.retire_count && before.eip==ip && !step.events.empty() &&
                  step.events[0].kind==EventKind::Exception && step.events[0].vector==(target_fault ? 13 : 14) &&
                  step.events[0].error_code==0 && step.events[0].writes_before==(target_fault ? 2 : 0) &&
                  m.reg(REG_ESP)==sp-16,"source or target fault lost its original EIP, stack, or write ordering");
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state()); handler=true;
        }
        if (m.cpu.retire_count) {
            const auto before=ref.get_state(); const auto step=ref.step();
            check(step.retired && step.events.empty(),"memory stack operand retired before a Pentium fault");
            if (m.cpu.pc!=ref.get_state().eip+ref.get_state().seg[SEG_CS].base || m.cpu.eflags!=ref.get_state().eflags)
                std::fprintf(stderr,"memory stack op call %d fault %u before %x actual pc %x flags %x reference pc %x flags %x\n",call,unsigned(fault),before.eip,m.cpu.pc,m.cpu.eflags,ref.get_state().eip,ref.get_state().eflags);
            if (before.eip==ip && before.seg[SEG_CS].selector==8) {
                check(!retired && (handler==(source_fault || target_fault)),"spurious memory stack retirement"); retired=true;
            }
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state());
        }
    }
    // What the program left in memory, then DDR after a flush, before Bochs
    // runs past the point the RTL stopped at.
    m.memory_matches(__func__,bus.ram.data(),Example{});
    if (stack_fault) {
        // The faulting stack cannot accept its own same-ring #PF frame. The
        // oracle reports the original fault before its nested delivery faults.
        const auto before=ref.get_state(); auto step=ref.step();
        check(m.cpu.stop_reason==3 && m.cpu.pc==ip && !retired && !handler && before.eip==ip &&
              !step.retired && !step.events.empty() && step.events[0].vector==14 &&
              step.events[0].error_code==(source_fault ? 0u : 2u) && !step.events[0].writes_before &&
              m.reg(REG_ESP)==sp && m.written.empty(),"source vs stack page-fault priority or speculative ESP differs");
        const bool fetched=std::find(m.reads.begin(),m.reads.end(),source&~15u)!=m.reads.end();
        check(fetched!=source_fault,"failed source page preflight exposed data or skipped the valid source read");
    } else {
        auto saved=uint32_t(m.mem.ram[sp-4])|(uint32_t(m.mem.ram[sp-3])<<8)|
                   (uint32_t(m.mem.ram[sp-2])<<16)|(uint32_t(m.mem.ram[sp-1])<<24);
        check(retired && m.cpu.stop_reason==1 && m.cpu.pc==(call ? call_target : next) && m.reg(REG_ESP)==sp-4 &&
              saved==(call ? next : value) && (!source_fault || m.reg(REG_EBX)==0x23000),
              "32-bit memory PUSH/CALL lost its operand or return address");
    }
}

void protected_multiplication(Oracle &ref,Memory &bus,unsigned kind,bool source_fault) {
    HelperCase h;
    h.code={0x0f,0x01,0x16,0,3,0x0f,0x01,0x1e,8,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
            0x66,0xea,0,2,0,0,8,0};
    auto word=[&](unsigned a,uint32_t n){ h.initial_memory.push_back({a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)}}); };
    h.initial_memory.push_back({0x300,{23,0,0,0x40,0,0,0,0,0xff,7,0,0x60,0,0}});
    h.initial_memory.push_back({0x4008,{0xff,0xff,0,0,0xf,0x9a,0x40,0,0xff,0xff,0,0,0,0x92,0xcf,0}});
    h.initial_memory.push_back({0x6070,{0,4,8,0,0,0x8e,0,0}});
    h.initial_memory.push_back({bios+0x400,{0x0f,0x20,0xdb,0xc7,5,0x88,0xa1,0,0,0x67,0x20,6,0,0x83,0xc4,4,0xcf}});
    word(0x9000,0xa067);
    for (unsigned page:{0u,4u,6u,7u,0xau,0x62u,0xf0u}) word(0xa000+4*page,page*4096+0x67);
    if (source_fault) word(0xa000+4*0x62,0);
    constexpr unsigned operand=0x62524;
    word(operand,kind%2 ? 0x80000007 : 0xfffffff9);
    auto &c=h.transfer; h.transfer_at=0x200;
    c={0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0};
    auto imm=[&](unsigned reg,uint32_t n){c.insert(c.end(),{uint8_t(0xb8+reg),uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});};
    imm(REG_ESP,0x7800); imm(REG_EAX,0x9000); c.insert(c.end(),{0x0f,0x22,0xd8});
    imm(REG_EAX,0xe0010011); c.insert(c.end(),{0x0f,0x22,0xc0});
    imm(REG_ESI,3); imm(REG_EBP,operand-12); imm(REG_EDI,operand-16); imm(REG_ECX,4); imm(REG_EAX,0x41c64e6d);
    if (source_fault) { h.page_fault_ip=h.transfer_at+c.size(); h.handler_linear=bios+0x400; h.delivered_vector=14; h.fault_address=operand; }
    switch (kind) {
        case 0: c.insert(c.end(),{0x0f,0xaf,0x75,0x0c}); break; // Quake IMUL ESI,[EBP+0C]
        case 1: c.insert(c.end(),{0x69,0x15,0x24,0x25,6,0,0x6d,0x4e,0xc6,0x41}); break; // Quake RNG
        case 2: c.insert(c.end(),{0x6b,0x14,0x8f,0xf8}); break; // IMUL EDX,[EDI+ECX*4],-8
        case 3: c.insert(c.end(),{0xf7,0x65,0x0c}); break; // MUL dword [EBP+0C]
        case 4: c.insert(c.end(),{0xf7,0x2c,0x8f}); break; // IMUL dword [EDI+ECX*4]
        case 5: c.insert(c.end(),{0x0f,0xaf,0x7c,0x8f,0}); break; // EDI aliases the SIB source
        case 6: c.insert(c.end(),{0xf7,0xe1}); break; // Quake MUL ECX
        default: c.insert(c.end(),{0x0f,0xaf,0xf5}); break;
    }
    h.flags_mask &= ~0xd4u; // PF, AF, ZF and SF are undefined. Compare carry and overflow.
    h.stop=h.transfer_at+c.size(); run_helper(ref,bus,h);
}

void protected_rmw(Oracle &ref,Memory &bus,unsigned kind,unsigned error) {
    HelperCase h;
    h.code={0x0f,0x01,0x16,0,3,0x0f,0x01,0x1e,8,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
            0x66,0xea,0,2,0,0,8,0};
    auto dword=[&](unsigned a,uint32_t n) { h.initial_memory.push_back({a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)}}); };
    h.initial_memory.push_back({0x300,{23,0,0,0x40,0,0,0,0,0xff,7,0,0x60,0,0}});
    h.initial_memory.push_back({0x4008,{0xff,0xff,0,0,0xf,0x9a,0x40,0,0xff,0xff,0,0,0,0x92,0xcf,0}});
    h.initial_memory.push_back({0x6070,{0,4,8,0,0,0x8e,0,0}});
    h.initial_memory.push_back({bios+0x400,{0x0f,0x20,0xdb,0xc7,5,0x88,0xa1,0,0,0x67,0x20,6,0,0x83,0xc4,4,0xcf}});
    dword(0x9000,0xa067);
    for (unsigned page:{0u,4u,6u,7u,0xau,0x62u,0xf0u}) dword(0xa000+4*page,page*4096+0x67);
    if (error) dword(0xa188,error==3 ? 0x62065 : 0);
    constexpr unsigned operand=0x62524;
    dword(operand,kind==0 ? 0x7fffffff : kind==1 ? 0x80000000 : 0x12ffff7f);
    auto &c=h.transfer; h.transfer_at=0x200;
    c={0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0};
    auto imm=[&](unsigned reg,uint32_t n){c.insert(c.end(),{uint8_t(0xb8+reg),uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});};
    imm(REG_ESP,0x7800); imm(REG_EAX,0x9000); c.insert(c.end(),{0x0f,0x22,0xd8});
    imm(REG_EAX,0xe0010011); c.insert(c.end(),{0x0f,0x22,0xc0});
    imm(REG_EBP,operand+8); imm(REG_ESI,operand); imm(REG_EAX,0x1234567f);
    c.push_back(kind==1 ? 0xf8 : 0xf9); // INC preserves set CF, DEC preserves clear CF.
    if (error) {
        h.page_fault_ip=h.transfer_at+c.size(); h.handler_linear=bios+0x400;
        h.delivered_vector=14; h.fault_address=operand; h.page_error=error;
    }
    switch (kind) {
        case 0: c.insert(c.end(),{0xff,0x45,0xf8}); break; // Quake INC dword [EBP-8]
        case 1: c.insert(c.end(),{0xff,0x4d,0xf8}); break;
        case 2: c.insert(c.end(),{0xfe,0x06}); break;
        case 3: c.insert(c.end(),{0x66,0xff,0x0e}); break;
        case 4: c.insert(c.end(),{0x11,0x06}); break; // ADC [ESI],EAX
        default: c.insert(c.end(),{0x80,0x16,0x80}); break; // ADC byte [ESI],80
    }
    h.stop=h.transfer_at+c.size(); run_helper(ref,bus,h);
}

enum class ShiftOperand { StackSib, ScaledIndex, Addr16, Missing, ReadOnly, Split, StackLimit, DataLimit, ReadOnlySegment };

void protected_memory_shift(Oracle &ref,Memory &bus,unsigned kind,unsigned width,unsigned op,
                            unsigned count,ShiftOperand form) {
    const bool missing=form==ShiftOperand::Missing, readonly=form==ShiftOperand::ReadOnly;
    const bool split=form==ShiftOperand::Split, stack_limit=form==ShiftOperand::StackLimit;
    const bool data_limit=form==ShiftOperand::DataLimit, invalid_write=form==ShiftOperand::ReadOnlySegment;
    const bool indexed=form==ShiftOperand::ScaledIndex, addr16=form==ShiftOperand::Addr16;
    const unsigned offset=split ? 0xfff : 0x770;
    const bool use_ss=!(indexed || data_limit || addr16 || invalid_write);
    const unsigned linear=(use_ss ? 0x20000 : 0x2f000)+offset;
    // Leave the currently active stack page mapped so the exception itself can enter.
    const unsigned sp=missing || readonly ? 0xf40 : offset-0x1c;
    const unsigned operand=(missing || readonly) ? 0x2101c : linear;
    const unsigned ea=operand-0x20000;
    auto h=client_stack_fixture(0x20000,stack_limit ? offset+width-2 : 0x1ffff,true,sp);
    auto put=[&](unsigned a,Bytes bytes){h.initial_memory.push_back({a,bytes});};
    auto dword=[&](unsigned a,uint32_t n){put(a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});};
    const unsigned ds_limit=data_limit ? offset+width-2 : 0xffff;
    put(0x50a8,{uint8_t(ds_limit),uint8_t(ds_limit>>8),0,0xf0,2,uint8_t(invalid_write ? 0x91 : 0x93),0x40,0});
    if (missing || readonly || split) dword(0xa000+4*0x21,readonly ? 0x21065 : 0);
    dword(operand,0xf1849781);
    Bytes setup; mov32(setup,REG_ECX,count); mov32(setup,REG_EBX,4);
    mov32(setup,REG_ESI,indexed ? offset-16-0x30 : addr16 ? offset-4-0x30 : offset);
    h.transfer.insert(h.transfer.end()-8,setup.begin(),setup.end());
    constexpr unsigned ip=0x39b81; // Quake SAR dword [ESP+1C],8
    dword(0xb000+4*(ip>>12),0x34067);
    for (unsigned i=0;i<4;++i) h.transfer[h.transfer.size()-6+i]=uint8_t(ip>>(8*i));
    const unsigned modrm=kind<<3;
    Bytes c;
    if (addr16) c.push_back(0x67);
    if (width==2) c.push_back(0x66);
    c.push_back(uint8_t(op+(width!=1)));
    if (indexed) c.insert(c.end(),{uint8_t(0x84|modrm),0x9e,0x30,0,0,0}); // [ESI+EBX*4+disp32],DS
    else if (addr16) c.insert(c.end(),{uint8_t(0x40|modrm),0x30}); // [BX+SI+disp8],DS
    else if (!use_ss) c.push_back(uint8_t(0x06|modrm)); // [ESI],DS
    else if (missing || readonly) {
        unsigned disp=ea-sp;
        c.insert(c.end(),{uint8_t(0x84|modrm),0x24,uint8_t(disp),uint8_t(disp>>8),0,0});
    } else c.insert(c.end(),{uint8_t(0x44|modrm),0x24,0x1c});
    if (op==0xc0) c.push_back(uint8_t(count));
    c.insert(c.end(),{0xea,0,8,0,0,8,0}); put(0x34b81,c); h.stop=0x800;
    if (missing || readonly || split || stack_limit || data_limit || invalid_write) {
        h.delivered_vector=stack_limit ? 12 : data_limit || invalid_write ? 13 : 14;
        h.handler_linear=bios+0x800;
        if (h.delivered_vector==14) {
            h.page_fault_ip=ip; h.page_error=readonly ? 3 : 2;
            h.fault_address=split ? 0x21000 : operand;
        }
    } else if ((count&31)==0) {
        h.read_intent_ip=ip; h.read_intent_addr=operand; h.read_intent_size=width;
    } else {
        h.flags_mask&=~0x10u; // AF is undefined for a nonzero shift
        if ((count&31)>1) h.flags_mask&=~0x800u;
        if (kind!=7 && (count&31)>=width*8) h.flags_mask&=~1u;
    }
    run_helper(ref,bus,h);
}

void quake_stack_sar(Oracle &ref,Memory &bus) {
    constexpr unsigned ip=0x39b81, esp=0x11b26c, physical=0x38288;
    auto h=client_stack_fixture(0x20000,0xffff,true,esp);
    auto put=[&](unsigned address,Bytes bytes){h.initial_memory.push_back({address,bytes});};
    auto dword=[&](unsigned a,uint32_t n){put(a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});};
    put(0x50a0,{0xff,0x0e,0,0,0,0x9b,0xc0,0x10}); // CS A4, base 10000000, limit 00EFFFFF
    put(0x50a8,{0xff,0xff,0,0,0,0x93,0xcf,0x10}); // ES, SS and DS AC, full writable
    put(0x50c8,{0xff,0x0f,0,0,0,0x93,0xc0,0});    // FS and GS CC, base 0, limit 00FFFFFF
    dword(0xb000+4*(ip>>12),0x34067);
    dword(0xb000+4*(esp>>12),0x38067);
    dword(physical,0x0fff);
    Bytes setup={0xb8,0xac,0,0x8e,0xc0,0x8e,0xd0,0xb8,0xcc,0,0x8e,0xe0,0x8e,0xe8};
    mov32(setup,REG_EAX,0x1000); mov32(setup,REG_EBX,0x5ab3); mov32(setup,REG_ECX,0x1000);
    mov32(setup,REG_EDX,0x22c); mov32(setup,REG_ESI,0x1000); mov32(setup,REG_EDI,0xca130);
    mov32(setup,REG_EBP,0x11b34c);
    setup.insert(setup.end(),{0x66,0x68,0x16,0x32,0,0,0x66,0x9d});
    h.transfer.insert(h.transfer.end()-8,setup.begin(),setup.end());
    for (unsigned i=0;i<4;++i) h.transfer[h.transfer.size()-6+i]=uint8_t(ip>>(8*i));
    put(0x34b81,{0xc1,0x7c,0x24,0x1c,8,0xea,0,8,0,0,8,0});
    h.flags_mask&=~0x810u; // AF and OF are undefined for SAR by eight.
    h.stop=0x800; run_helper(ref,bus,h);
    const auto state=ref.get_state();
    check(state.gpr[REG_ESP]==esp && (state.eflags&h.flags_mask)==(0x3207&h.flags_mask) &&
          bus.ram[physical]==15 && bus.ram[physical+1]==0 && bus.ram[physical+2]==0 && bus.ram[physical+3]==0,
          "original Quake SAR [ESP+1C],8 changed stack, flags, or dword");
}

void protected_register_shifts(Oracle &ref,Memory &bus) {
    auto h=client_stack_fixture(0x20000,0xffff,true,0x770);
    Bytes setup;
    mov32(setup,REG_EAX,0xad9185b0); mov32(setup,REG_ECX,0x12341703); mov32(setup,REG_EDI,0xd1234567);
    h.transfer.insert(h.transfer.end()-8,setup.begin(),setup.end());
    h.initial_memory.push_back({0x340a8,{0x66,0xc1,0xe0,0x08, // SHL AX,8
        0x66,0xc1,0xe9,0x08,0xd3,0xe7,0xd3,0xf8,           // SHR CX,8; SHL EDI,CL; SAR EAX,CL
        0xd2,0xfc,0xd3,0xe1,0xea,0,8,0,0,8,0}});         // SAR AH,CL; SHL ECX,CL
    h.flags_mask&=~0x810u; h.stop=0x800;
    run_helper(ref,bus,h);
}

void double_shift_program(Oracle &ref,Memory &bus,bool right,unsigned count,unsigned alias,bool real,bool wide,bool cl) {
    HelperCase h;
    if (!real) {
        h.code={0x0f,0x01,0x16,0,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,2,0,0,8,0};
        h.initial_memory.push_back({0x300,{15,0,0,0x40,0,0}});
        h.initial_memory.push_back({0x4008,{0xff,0xff,0,0,0xf,0x9a,0x40,0}});
        h.transfer_at=0x200;
    }
    auto &c=real ? h.code : h.transfer;
    auto imm=[&](unsigned reg,uint32_t n){
        if (real) c.push_back(0x66);
        c.insert(c.end(),{uint8_t(0xb8+reg),uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});
    };
    const unsigned dst=alias==2 ? REG_ECX : right ? REG_EBX : REG_EDX;
    const unsigned src=alias==1 ? dst : alias==2 ? REG_EDX : alias==3 ? REG_ECX : right ? REG_ESI : REG_EAX;
    for (uint32_t val:{0u,0xffffffffu,0x80004213u,0x7b1a0000u}) {
        imm(REG_EAX,0x7fffffff); if (real) c.push_back(0x66);
        c.insert(c.end(),{0x83,0xc0,1,0xf9}); // seed OF/AF/CF
        if (src!=dst) imm(src,0x42c35800u ^ (val>>1));
        imm(dst,val);
        if (cl) c.insert(c.end(),{0xb1,uint8_t(count)});
        if (real==wide) c.push_back(0x66);
        c.insert(c.end(),{0x0f,uint8_t((right ? 0xac : 0xa4)+cl),uint8_t(0xc0+8*src+dst)});
        if (!cl) c.push_back(uint8_t(count));
    }
    if (count&31) h.flags_mask &= ~0x10u;
    if ((count&31)>1) h.flags_mask &= ~0x800u;
    // The hardware specification leaves the word result undefined above 16,
    // so those counts in this comparison track the selected Bochs model.
    h.stop=h.transfer_at+c.size(); run_helper(ref,bus,h);
}

// Run through a 16-bit protected code segment like the CWSDPMI mode stub,
// using actual system instructions and architectural readback.
void mixed_monitor_stack(Oracle &ref,Memory &bus) {
    HelperCase setup;
    setup.code={0x0f,0x01,0x16,0,0x20,0x0f,0x01,0x1e,6,0x20,
                0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0xea,0,2,8,0};
    setup.initial_memory.push_back({0x2000,{31,0,0,0x40,0,0,0xff,7,0,0x60,0,0}});
    setup.initial_memory.push_back({0x4008,{0xff,0xff,0,0,0x0f,0x9a,0x00,0,
                                          0xff,0xff,0,0,0,0x92,0x00,0,
                                          0xff,0xff,0,0,1,0x92,0x42,0}});
    setup.transfer_at=0x200;
    setup.transfer={0xb8,0x10,0,0x8e,0xd8,0xb8,0x18,0,0x8e,0xd0};

    auto interrupt=setup;
    mov32(interrupt.transfer,REG_ESP,0x17000);
    interrupt.software_int_ip=interrupt.transfer_at+interrupt.transfer.size();
    interrupt.software_vector=0x31;
    interrupt.transfer.insert(interrupt.transfer.end(),{0xcd,0x31,0x43});
    interrupt.stop=interrupt.transfer_at+interrupt.transfer.size();
    interrupt.initial_memory.push_back({0x6188,{0,4,8,0,0,0xee,0,0}});
    interrupt.initial_memory.push_back({bios+0x400,{
        0x9c,0x9d,0x66,0x9c,0x66,0x9d, // DPMI PUSHFW/POPFW and dword equivalents
        0x1e,0xe8,2,0,0xf4,0xf4, // PUSH DS; CALL code16
        0x6a,0x10,0x1f,0x8f,0x06,0x42,0x3c,0x1f, // PUSH imm; POP DS; POP [3C42h]; POP DS
        0xe8,2,0,0x66,0xcf, // CALL another code16 helper; IRETD
        0x41,0xc3}}); // INC CX; RET
    run_helper(ref,bus,interrupt);

    auto crossed=setup;
    mov32(crossed.transfer,REG_EAX,0x89abcdef);
    mov32(crossed.transfer,REG_ESP,0x10002);
    crossed.transfer.insert(crossed.transfer.end(),{0x66,0x50,0x66,0x5a,0x50,0x5b});
    crossed.transfer.insert(crossed.transfer.end(),{0x68,0xd7,0x0e,0x9d,0x9c,0x59}); // POPF; PUSHF
    mov32(crossed.transfer,REG_EAX,0x002438d7);
    crossed.transfer.insert(crossed.transfer.end(),{0x66,0x50,0x66,0x9d,0x66,0x9c,0x66,0x5a});
    crossed.stop=crossed.transfer_at+crossed.transfer.size();
    run_helper(ref,bus,crossed);

    auto fault=setup;
    mov32(fault.transfer,REG_ESP,0x2ffff);
    fault.transfer.push_back(0x58); // POP AX crosses the SS expand-up limit.
    fault.initial_memory.push_back({0x6060,{0x50,4,8,0,0,0x8e,0,0}});
    fault.delivered_vector=12;
    fault.handler_linear=bios+0x450;
    fault.stop=0x450;
    fault.no_data_lines={0x40000};
    run_helper(ref,bus,fault);
    fault.transfer.back()=0x9d; // POPF must fault before changing any flags.
    run_helper(ref,bus,fault);
}

// CWSDPMI enters a user task via a hardware TSS, then calls a 32-bit
// interrupt gate from its 16-bit client stub with an SS.B=1 stack.
// The original Quake loader copies from its DOS transfer buffer to a
// demand-paged client window. The first user write faults before an index
// advances. The supervisor installs a PTE and retries the same REP prefix.
void run_user_rep_fault(Oracle &ref,Memory &bus) {
    ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
    auto start=ref.get_state(); start.gpr[REG_EDX]=0x543; ref.set_state(start);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(bus); Example inputs;
    unsigned faults=0,returns=0,copies=0;
    while (!copies) {
        m.tick(inputs);
        check(!m.cpu.stopped,"user REP MOVSD or supervisor repair stopped");
        auto before=ref.get_state();
        bool fault=!faults && m.cpu.cs==0x38 && m.cpu.pc==0x1800;
        if (!fault && !m.cpu.retire_count) continue;
        auto step=ref.step(); auto after=ref.get_state();
        if (fault) {
            check(!step.retired && !m.cpu.retire_count && step.events.size()==1 &&
                  step.events[0].kind==EventKind::Exception && step.events[0].vector==14 &&
                  step.events[0].error_code==6 && after.cr2==0x10001000 && before.eip==0x5000 &&
                  after.gpr[REG_ESI]==0x5fef && after.gpr[REG_EDI]==0x1000 && after.gpr[REG_ECX]==3 &&
                  after.gpr[REG_ESP]==0x4de8 && after.seg[SEG_SS].selector==16 &&
                  std::equal(bus.ram.data()+0x4de8,bus.ram.data()+0x4e00,m.mem.ram.data()+0x4de8),
                  "user REP demand fault, first element or six-dword supervisor frame differs");
            ++faults;
        } else {
            check(m.cpu.retire_count==1 && step.retired && step.events.empty(),"unexpected user copy event");
            if (after.eip==0x5000 && after.seg[SEG_CS].selector==15 && before.seg[SEG_CS].selector==0x38) {
                check(after.gpr[REG_ESP]==0x6800 && after.seg[SEG_SS].selector==0x33 && (after.eflags&0x10000),
                      "demand-paged REP lost the first prefix, user stack or RF");
                ++returns;
            }
            if (before.eip==0x5000 && before.seg[SEG_CS].selector==15) {
                check(after.eip==0x5004 && after.gpr[REG_ECX]==0 && after.gpr[REG_ESI]==0x5ffb &&
                      after.gpr[REG_EDI]==0x100c && !(after.eflags&0x10000) &&
                      std::equal(m.mem.ram.data()+0x5fef,m.mem.ram.data()+0x5ffb,m.mem.ram.data()+0x8000) &&
                      std::equal(bus.ram.data()+0x8000,bus.ram.data()+0x8010,m.mem.ram.data()+0x8000) &&
                      std::equal(bus.ram.data()+0x4040,bus.ram.data()+0x4044,m.mem.ram.data()+0x4040),
                      "retired REP or supervisor CR2 readback differs");
                ++copies;
            }
        }
        m.state(after);
    }
    check(faults==1 && returns==1,"user REP missed architectural demand paging");
    m.memory_matches(__func__,bus.ram.data(),Example{});   // what the program left in memory, before and after a flush
}

void run_inner_nm(Oracle &ref,Memory &bus,bool bad_ss) {
    ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
    auto start=ref.get_state(); start.gpr[REG_EDX]=0x543; ref.set_state(start);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(bus);
    Example inputs;
    unsigned faults=0,return_faults=0,returns=0,fp_retired=0;
    while (fp_retired<2) {
        m.tick(inputs);
        if (m.cpu.stopped) {
            std::fprintf(stderr,"user #NM stopped CS=%04x PC=%08x reason=%u\n",m.cpu.cs,m.cpu.pc,unsigned(m.cpu.stop_reason));
            throw std::runtime_error("unexpected user #NM fixture stop");
        }
        const auto before=ref.get_state();
        const bool entry=!faults && m.cpu.cs==0x38 && m.cpu.pc==0x1800;
        const bool repair=bad_ss && !return_faults && m.cpu.cs==0x38 && m.cpu.pc==0x1a00;
        if (!entry && !repair && !m.cpu.retire_count) continue;
        const auto step=ref.step();
        const auto after=ref.get_state();
        if (entry) {
            check(!step.retired && !m.cpu.retire_count && step.events.size()==1 &&
                  step.events[0].kind==EventKind::Exception && step.events[0].vector==7,
                  "user first FNINIT did not deliver Pentium #NM");
            check(after.seg[SEG_SS].selector==0x10 && after.gpr[REG_ESP]==0x4dec &&
                  std::equal(bus.ram.data()+0x4dec,bus.ram.data()+0x4e00,m.mem.ram.data()+0x4dec),
                  "supervisor TSS stack or 20-byte user #NM frame differs from Pentium");
            ++faults;
        } else if (repair) {
            check(!step.retired && !m.cpu.retire_count && step.events.size()==1 &&
                  step.events[0].kind==EventKind::Exception && step.events[0].vector==13 && step.events[0].error_code==0 &&
                  before.eip==0x1813 && after.seg[SEG_SS].selector==0x10 && after.gpr[REG_ESP]==0x4ddc &&
                  std::equal(bus.ram.data()+0x4ddc,bus.ram.data()+0x4e00,m.mem.ram.data()+0x4ddc),
                  "faulting outer IRETD did not preserve the supervisor frame for a #GP repair");
            ++return_faults;
        } else {
            check(m.cpu.retire_count==1 && step.retired && step.events.empty(),"unexpected user #NM retirement");
            if (before.eip==(bad_ss ? 0x1813u : 0x180cu)) {
                check(after.seg[SEG_CS].selector==15 && after.seg[SEG_SS].selector==0x33 &&
                      after.gpr[REG_ESP]==0x6800 && (after.eflags&0x10000) && !(after.cr0&8),
                      "outer IRETD did not restore user SS:ESP, RF or the faulting FNINIT");
                ++returns;
            }
            if (before.seg[SEG_CS].selector==15 && (before.eip==0x5000 || before.eip==0x5002)) ++fp_retired;
        }
        m.state(after);
    }
    check(faults==1 && return_faults==unsigned(bad_ss) && returns==1 && (m.reg(REG_EAX)&65535)==0,"user FNINIT retry or FNSTSW result differs");
    m.memory_matches(__func__,bus.ram.data(),Example{});   // what the program left in memory, before and after a flush
}

void user_task_gate(Oracle &ref,Memory &bus,unsigned scenario) {
    const uint32_t entry_flags=scenario==1 ? 0x202 : 0x3202;
    std::fill_n(bus.ram.data(),bus.ram.size(),0);
    auto put=[&](unsigned address,std::initializer_list<uint8_t> bytes) {
        std::copy(bytes.begin(),bytes.end(),bus.ram.data()+address);
    };
    auto dword=[&](unsigned address,uint32_t value) {
        for (unsigned byte=0;byte<4;++byte) bus.ram[address+byte]=value>>(8*byte);
    };

    put(0xffff0,{0xea,0,0,0,0xf0});
    put(bios,{0x0f,0x01,0x16,0,3,0x0f,0x01,0x1e,8,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,2,0,0,8,0});
    put(0x300,{63,0,0,5,0,0,0,0,0xff,7,0,0x10,0,0});
    put(0x508,{0xff,0xff,0,0,0,0x9a,0x40,0,0xff,0xff,0,0,0,0x92,0x40,0,
                 0x67,0,0,0x20,0,0xe9,0,0,0x67,0,0,0x30,0,0x89,0,0,
                 15,0,0,0x40,0,0x82,0,0,0xff,0xff,0,0,0,0xf2,0x40,0,
                 0xff,0xff,0,0,0,0xfa,0,0});
    put(0x4008,{0xff,0xff,0,0,0,0xfa,0,0}); // code16 DPL3 in an incoming LDT
    put(0x200,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0xb8,0x18,0,0,0,0x0f,0x00,0xd8,
                 0xb8,0,0x90,0,0,0x0f,0x22,0xd8,0xb8,0x11,0,1,0xe0,0x0f,0x22,0xc0,
                 0xea,0,0,0,0,0x20,0,0xf4});
    dword(0x9000,0xa007);
    for (unsigned page=0;page<9;++page) {
        const bool user_page=page>=5 && page<=7;
        dword(0xa000+4*page,(page<<12)|(user_page ? 7u : 3u));
    }
    put(0x1188,{0,0x70,0x3b,0,0,0xee,0,0}); // DPL3 INT 31 gate in a supervisor page
    put(0x1068,{0,0x72,0x3b,0,0,0x8e,0,0});
    put(0x1070,{0,0x71,0x3b,0,0,0x8e,0,0}); // page fault on same user stack
    dword(0x201c,0x9000); dword(0x301c,0x9000);
    dword(0x3020,0x5000); dword(0x3024,entry_flags); dword(0x3038,0x6800);
    dword(0x3048,0x33); dword(0x304c,0x0f); dword(0x3050,0x33);
    dword(0x3054,0x33); dword(0x3060,0x28);
    if (scenario==7) {
        put(0x300,{71,0});
        put(0x538,{0xff,0xff,0,0,0,0x9a,0,0,0x0d,0,0,0,0,0xf2,0xc0,0x10});
        put(0x1070,{0,0x18,0x38,0,0,0xee,0,0});
        dword(0xa02c,0xb003); dword(0x9100,0xb007);
        dword(0x3004,0x4e00); dword(0x3008,0x10);
        dword(0x302c,3); dword(0x3040,0x5fef); dword(0x3044,0x1000); dword(0x3048,0x43);
        put(0x5fef,{1,5,7,8,2,4,8,1,3,1,9,7});
        put(0x5000,{0x67,0xf3,0x66,0xa5});
        put(0x1800,{0x66,0x50,0x0f,0x20,0xd0,0x66,0xa3,0x40,0x40, // record CR2
                    0x66,0xb8,7,0x80,0,0,0x66,0xa3,4,0xb0, // user RW mapping
                    0x66,0x58,0x66,0x83,0xc4,4,0x66,0xcf});
        run_user_rep_fault(ref,bus);
        return;
    }
    if (scenario>=4) {
        // The incoming user task first executes Quake's DB E3. The 32-bit TSS
        // selects a private supervisor stack; CR0.TS forces a real #NM restart.
        put(0x4008,{0xff,0xff,0,0,0,0xfa,0xcf,0}); // user CS32 LDT
        put(0x530,{0xff,0xff,0,0,0,0xf2,0xcf,0,0xff,0xff,0,0,0,0x9a,0,0});
        put(0x1038,{0,0x18,0x38,0,0,0xee,0,0}); // 32-bit gate to supervisor CS16
        dword(0x3004,0x4e00); dword(0x3008,0x10);
        put(0x5000,{0xdb,0xe3,0xdf,0xe0}); // FNINIT; FNSTSW AX
        put(0x1800,{0x66,0x50,0x0f,0x20,0xc0,0x24,0xf3,0x0f,0x22,0xc0,0x66,0x58,0x66,0xcf});
        if (scenario==6) {
            // Native Quake first touched the FPU before CWSDPMI expanded these
            // CS32 and SS32 descriptors. The client window maps onto the same
            // physical pages, and supervisor descriptor accesses remain low.
            put(0x4008,{0x1f,1,0,0,0,0xfa,0xc0,0x10});
            put(0x530,{0x1f,1,0,0,0,0xf2,0xc0,0x10});
            dword(0x9100,0xa007);
        }
        if (scenario==5) {
            // Damage the saved SS immediately before the outer IRETD. The
            // #GP handler repairs that same word and retries the original IRETD.
            put(0x180c,{0x67,0xc7,0x44,0x24,0x10,0,0,0x66,0xcf});
            put(0x1068,{0,0x1a,0x38,0,0,0x8e,0,0});
            put(0x1a00,{0x67,0xc7,0x44,0x24,0x20,0x33,0,0x66,0x83,0xc4,4,0x66,0xcf});
        }
        run_inner_nm(ref,bus,scenario==5);
        return;
    }
    put(0x5000,{0xcd,0x31,0xa1,0,0x80,0x0f,0x22,0xd8,0x0f,0x00,0xd0,0xea,0,0,0x18,0}); // INT31; MOV AX,[8000]; JMP TSS A
    // Each test fault is repaired by advancing the saved EIP three bytes.
    // Pad shorter privileged instructions so the same handler can resume.
    if (scenario==1) put(0x5005,{0xfa,0x90,0x90,0xfb,0x90,0x90}); // CLI/STI, CPL3 > IOPL
    if (scenario==2) put(0x5005,{0xf4,0x90,0x90,0x0f,0x06,0x90}); // HLT, CLTS
    if (scenario==3) put(0x5005,{0x0f,0x23,0xc0,0x0f,0x00,0xd8}); // MOV DR0,EAX; LTR AX
    put(0x7000,{0x43,0x66,0xcf}); // INC BX; IRETD
    // Add 3 to the saved EIP to skip the faulting test read and remove #PF error.
    put(0x7100,{0x67,0x83,0x44,0x24,4,3,0x66,0x83,0xc4,4,0x66,0xcf});
    put(0x7200,{0x47,0x67,0x83,0x44,0x24,4,3,0x66,0x83,0xc4,4,0x66,0xcf});

    ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
    auto start=ref.get_state(); start.gpr[REG_EDX]=0x543; ref.set_state(start);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(bus);
    Example bus_controls;
    unsigned entered=0, gates=0, returned=0, faults=0, back=0;
    while (!m.cpu.stopped && !back) {
        m.tick(bus_controls);
        auto before=ref.get_state();
        const bool at_fault=(m.cpu.pc==0x7100 && before.eip==0x5002) ||
                            (m.cpu.pc==0x7200 && (before.eip==0x5005 || before.eip==0x5008));
        if (!m.cpu.retire_count && !at_fault) continue;
        const auto step=ref.step();
        const bool software_int=before.eip==0x5000 && before.seg[SEG_CS].selector==0x0f;
        if (at_fault) {
            const unsigned expected=before.eip==0x5002 ? 14 : 13;
            check(!step.retired && step.events.size()==1 && step.events[0].kind==EventKind::Exception &&
                  step.events[0].vector==expected && step.events[0].error_code==(expected==14 ? 5u : 0u),
                  "user task #PF/#GP vector or error differs from Pentium");
            ++faults;
        } else {
            check(step.retired && m.cpu.retire_count==1 &&
                  (software_int ? step.events.size()==1 && step.events[0].kind==EventKind::SoftwareInterrupt &&
                                  step.events[0].vector==0x31 : step.events.empty()),
                  "user task retirement or INT 31h differs from Pentium");
        }
        const auto after=ref.get_state();
        m.state(after);
        auto memory_matches=[&](unsigned address,unsigned bytes) {
            for (unsigned a=address;a<address+bytes;++a) if (bus.ram[a]!=m.mem.ram[a]) {
                std::fprintf(stderr,"user task %04x:%08x memory[%08x] %02x (RTL) != %02x (Pentium)\n",
                             m.cpu.cs,m.cpu.pc,a,m.mem.ram[a],bus.ram[a]);
                throw std::runtime_error("user task memory differs from Pentium");
            }
        };
        if (after.eip==0x5000 && m.cpu.cs==15) {
            check(after.seg[SEG_SS].selector==0x33 && m.reg(REG_ESP)==0x6800 && m.cpu.eflags==entry_flags,
                  "user TSS did not select LDT code or incoming user stack");
            memory_matches(0x51d,1); memory_matches(0x525,1); memory_matches(0x400d,1);
            ++entered;
        }
        if (software_int || at_fault) {
            unsigned sp=software_int ? 0x67f4 : 0x67f0;
            check(m.cpu.cs==0x3b && m.reg(REG_ESP)==sp,"same-CPL gate changed user stack");
            memory_matches(sp,0x6800-sp);
            ++gates;
        }
        if (after.eip==0x5002 && m.cpu.cs==15 && before.eip==0x7001) {
            check(m.reg(REG_ESP)==0x6800 && m.reg(REG_EBX)==1 && m.cpu.eflags==(scenario==1 ? 2u : entry_flags),
                  "IRETD did not restore user task after software interrupt");
            ++returned;
        }
        if (before.eip==0x500b && before.seg[SEG_CS].selector==15) {
            check(m.cpu.cs==8 && m.cpu.pc==0x22a && (m.mem.ram[0xa018]&0x60)==0x60,
                  "outgoing user TSS did not return to its original supervisor task");
            memory_matches(0x51d,1); memory_matches(0x525,1);
            memory_matches(0x301c,0x48-0x1c); // CR3, EIP, EFLAGS and all eight GPRs
            for (unsigned i=0x48;i<=0x60;i+=4) memory_matches(0x3000+i,2);
            ++back;
        }
    }
    check(entered==1 && gates==4 && returned==1 && faults==3 && back==1,"user task missed a checkpoint");
    m.memory_matches(__func__,bus.ram.data(),Example{});   // what the program left in memory, before and after a flush
}

void protected_extension(Oracle &ref, Memory &bus, bool limit_fault) {
    HelperCase h;
    h.code={0x0f,0x01,0x16,0,0x20,0x0f,0x01,0x1e,6,0x20,
            0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,2,0,0,8,0};
    h.initial_memory.push_back({0x2000,{31,0,0,0x40,0,0,0xff,7,0,0x60,0,0}});
    h.initial_memory.push_back({0x4008,{0xff,0xff,0,0,0x0f,0x9a,0x40,0,
                                      0xff,0xff,0,0,1,0x92,0x4d,0,
                                      0xff,0xff,0,0,2,0x92,0x40,0}});
    h.transfer_at=0x200;
    h.transfer={0xb8,16,0,0,0,0x8e,0xd8,
                0xb8,24,0,0,0,0x8e,0xd0,0x8e,0xe0,0xbc,0,0x78,0,0};
    if (limit_fault) {
        h.transfer.insert(h.transfer.end(),{0x64,0x0f,0xb7,0x1d,0xff,0xff,0,0});
        h.initial_memory.push_back({0x6068,{0,4,8,0,0,0x8e,0,0}});
        h.delivered_vector=13;
        h.handler_linear=bios+0x400;
        h.stop=0x400;
        h.no_data_lines={0x2fff0,0x30000};
    } else {
        h.initial_memory.push_back({0x6c00c,{0x34,0xf2}});
        h.initial_memory.push_back({0x1011c,{0x89}});
        h.initial_memory.push_back({0x21508,{0x42,0x81}});
        h.transfer.insert(h.transfer.end(),{
            0x0f,0xb7,0x1d,0x0c,0xc0,5,0,       // original MOVZX EBX,[5C00Ch]
            0xbf,3,0,0,0,0x0f,0xbe,0x14,0xbd,0x10,1,0,0, // MOVSX EDX,[EDI*4+110h]
            0x64,0x0f,0xbf,0x35,8,0x15,0,0,    // MOVSX ESI,FS:[1508h]
            0xb8,0x27,0xd9,0,0,0x66,0x0f,0xbe,0xd4}); // MOVSX DX,AH
        h.stop=h.transfer_at+h.transfer.size();
    }
    run_helper(ref,bus,h);
}

enum class NearIndirect { Captured, Register, Memory, Address16, SourcePage, SourceLimit, TargetLimit,
                          StackPage, StackLimit, StackAlias, StackBase, OverrideFS, StackSourceLimit, StackWrap, ResumeFlag };

void client_indirect_branch(Oracle &ref,Memory &bus,bool call,bool wide,NearIndirect mode) {
    const bool captured=mode==NearIndirect::Captured;
    const bool memory=mode!=NearIndirect::Register && (!captured || !call);
    const bool addr16=mode==NearIndirect::Address16;
    const bool source_page=mode==NearIndirect::SourcePage,source_limit=mode==NearIndirect::SourceLimit,target_limit=mode==NearIndirect::TargetLimit;
    const bool stack_page=mode==NearIndirect::StackPage,stack_limit=mode==NearIndirect::StackLimit,alias_sp=mode==NearIndirect::StackAlias;
    const bool stack_source=mode==NearIndirect::StackBase || mode==NearIndirect::StackSourceLimit;
    const bool overridden=mode==NearIndirect::OverrideFS, wrap=mode==NearIndirect::StackWrap;
    const unsigned original_ip=call ? 0x515b4 : 0x53e6c;
    const unsigned start=captured ? original_ip-5 : 0x10a8;
    const unsigned target=captured ? (call ? 0x507e0 : 0x54146) : target_limit ? 0x2300 : alias_sp ? 0x11b0 : 0x11a0;
    const unsigned sp=captured ? (call ? 0x11b2f4 : 0x119ef8) : wrap ? 0xa5a50001 : mode==NearIndirect::StackSourceLimit ? 0xe70 : stack_page || stack_limit ? 0x1004 : alias_sp ? target : 0x1470;
    auto h=client_stack_fixture(captured ? 0x10000000 : 0x20000,stack_limit || mode==NearIndirect::StackSourceLimit ? 0xfff : 0x1ffff,!wrap,sp,
                                target_limit ? 0x1fff : 0xdffff);
    auto put=[&](unsigned a,Bytes bytes){h.initial_memory.push_back({a,bytes});};
    auto dword=[&](unsigned a,uint32_t value) {put(a,{uint8_t(value),uint8_t(value>>8),uint8_t(value>>16),uint8_t(value>>24)});};
    auto append=[&](Bytes &b,unsigned n){for(unsigned i=0;i<4;++i) b.push_back(uint8_t(n>>(8*i)));};
    const Bytes exit={0xea,0,8,0,0,8,0};
    const unsigned client_page=captured ? (call ? 0x51 : 0x53) : 1;
    if (captured) {
        h.transfer[7]=0xac; // The captured CS=00A4h and SS=DS=ES=00ACh.
        const unsigned lim=call ? 0x11f : 0x12f;
        for (const auto &[address,access]:{std::pair<unsigned,uint8_t>{0x50a0,0x9b},{0x50a8,0x93},{0x5088,0x93}})
            put(address,{uint8_t(lim),uint8_t(lim>>8),0,0,0,access,0xc0,0x10});
        dword(0xb000+client_page*4,0x34067); dword(0xb000+4*(target>>12),0x35067);
        dword(0xb000+4*(sp>>12),0x68067);
    } else {
        dword(0xb008,0x36067); dword(0xb00c,source_page ? 0 : 0x37067);
        if (source_limit) put(0x50a8,{0xff,0x2f,0,0,0,0x93,0x40,0x10});
        if (stack_page) dword(0xa084,0);
    }
    for(unsigned i=0;i<4;++i) h.transfer[h.transfer.size()-6+i]=uint8_t(start>>(8*i));
    Bytes code={0xb8}; append(code,captured && !call ? 0x34 : memory && !captured ? 0 : target);
    if (stack_source) {code.push_back(0xbd); append(code,0xfff);} // [EBP+0] defaults to SS.
    if (mode==NearIndirect::ResumeFlag) {
        code.push_back(0xcf);
        dword(0x20000+sp,start+code.size()); dword(0x20004+sp,0xa4); dword(0x20008+sp,0x10093);
    }
    const unsigned at=start+code.size();
    if (overridden) code.push_back(0x64);
    if (!wide) code.push_back(0x66);
    if (addr16) code.push_back(0x67);
    code.push_back(0xff);
    if (captured && !call) {
        code.insert(code.end(),{0x24,0x85,0x74,0x3e,5,0}); // JMP [EAX*4+53E74h]
        dword(0x34f44,target);
    } else if (alias_sp) code.push_back(uint8_t(call ? 0xd4 : 0xe4));
    else if (stack_source || overridden) {
        if (stack_source) code.insert(code.end(),{uint8_t(call ? 0x55 : 0x65),0});
        else {code.push_back(uint8_t(call ? 0x15 : 0x25)); append(code,0xfff);}
        dword(0x20fff,target); // FS and SS select this low memory alias, DS has a different base.
    } else if (memory) {
        code.push_back(uint8_t(addr16 ? (call ? 0x16 : 0x26) : (call ? 0x15 : 0x25)));
        if (addr16) code.insert(code.end(),{0xff,0x2f}); else append(code,0x2fff);
        Bytes bytes; append(bytes,target);
        put(0x36fff,{bytes[0]}); put(0x37000,{bytes[1],bytes[2],bytes[3]});
    } else code.push_back(uint8_t(call ? 0xd0 : 0xe0));
    const unsigned return_ip=start+code.size();
    code.insert(code.end(),exit.begin(),exit.end()); put(0x34000+(start&4095),code);
    const bool fault=mode==NearIndirect::StackSourceLimit || source_page || source_limit || target_limit || stack_page || stack_limit;
    if (!fault) {
        Bytes destination=call ? (wide ? Bytes{0xc3} : Bytes{0x66,0xc3}) : exit;
        put((captured ? 0x35000 : 0x34000)+(target&4095),destination);
    }
    h.stop=0x800;
    if (stack_page || stack_limit) {
        h.code.erase(h.code.begin()+5,h.code.begin()+10);
        put(0x40,Bytes(8,0)); put(0x68,Bytes(16,0));
        h.stop=0x10000000+at-bios; h.fault=stack_page ? 14 : 12; h.page_error=stack_page ? 2 : 0;
        h.undelivered_write_bytes=0;
    } else if (fault) {
        h.delivered_vector=source_page ? 14 : mode==NearIndirect::StackSourceLimit ? 12 : 13; h.handler_linear=bios+0x800;
        if (source_page) {h.page_fault_ip=at; h.fault_address=0x10003000; h.page_error=0;}
    }
    run_helper(ref,bus,h);
    if (captured && call) {
        const unsigned a=0x68000+((sp-4)&4095);
        const uint32_t value=uint32_t(bus.ram[a])|uint32_t(bus.ram[a+1])<<8|uint32_t(bus.ram[a+2])<<16|uint32_t(bus.ram[a+3])<<24;
        check(value==return_ip && value==0x515b6 && ref.get_state().gpr[REG_ESP]==sp,
              "original indirect Quake CALL did not return from its captured target");
    }
}

enum class MemBTS { Stack, Indexed, Addr16, Split, Missing, ReadOnlyPage, LimitSS, LimitDS,
                    ReadOnlyDS, OverrideFS, Wrap16, IllegalRegister };

void protected_memory_bit(Oracle &ref,Memory &bus,bool wide,bool locked,MemBTS form,int32_t index,
                          bool immediate=false,unsigned action=1) {
    const unsigned width=wide ? 4 : 2;
    const int64_t signed_index=wide ? int64_t(index) : int64_t(int16_t(index));
    const int64_t element=signed_index>=0 ? signed_index/(8*width) : -((-signed_index+8*width-1)/(8*width));
    const uint32_t delta=immediate ? 0 : uint32_t(element*width);
    const bool addr16=form==MemBTS::Addr16 || form==MemBTS::OverrideFS || form==MemBTS::Wrap16;
    const bool selected_ss=form==MemBTS::Stack || form==MemBTS::LimitSS;
    const bool under_ss=selected_ss || form==MemBTS::OverrideFS;
    const bool page=form==MemBTS::Missing || form==MemBTS::ReadOnlyPage || form==MemBTS::Split;
    const bool segment=form==MemBTS::LimitSS || form==MemBTS::LimitDS || (action && form==MemBTS::ReadOnlyDS);
    const bool register_form=form==MemBTS::IllegalRegister;
    constexpr unsigned ip=0x32f50;
    const unsigned offset=form==MemBTS::Wrap16 ? 2 : form==MemBTS::Split ? 0xfff : page ? 0x1200 : 0x750;
    const unsigned base=under_ss ? 0x20000 : 0x2f000,phys=base+offset;
    // Large signed indices are compensated by the base, so bounds checks
    // must use the final word address, even if the nominal EA is outside SS/DS.
    const unsigned ea=offset-delta;
    const unsigned sp=selected_ss ? ea-0x18 : 0x740;
    auto h=client_stack_fixture(0x20000,form==MemBTS::LimitSS ? offset+width-2 : 0x1ffff,true,sp);
    auto put=[&](unsigned a,Bytes bytes){h.initial_memory.push_back({a,bytes});};
    auto dword=[&](unsigned a,uint32_t n){put(a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});};
    const unsigned ds_limit=form==MemBTS::LimitDS ? offset+width-2 : 0x1ffff;
    put(0x50a8,{uint8_t(ds_limit),uint8_t(ds_limit>>8),0,0xf0,2,uint8_t(form==MemBTS::ReadOnlyDS ? 0x91 : 0x93),
                uint8_t(0x40|(ds_limit>>16)),0});
    put(0x7000+6*8,{0,8,8,0,0,0x8e,0,0});
    dword(0xb000+4*(ip>>12),0x34067);
    dword(phys,0xa0870801u);
    if (page) dword(0xa000+4*((phys+(form==MemBTS::Split ? 1 : 0))>>12),form==MemBTS::ReadOnlyPage ? (phys&~4095u)|0x65 : 0);
    Bytes setup;
    mov32(setup,REG_EDI,uint32_t(index)); mov32(setup,REG_EBX,4);
    mov32(setup,REG_ESI,addr16 ? ea-4-0x10 : ea-8-0x10);
    h.transfer.insert(h.transfer.end()-8,setup.begin(),setup.end());
    for (unsigned n=0;n<4;++n) h.transfer[h.transfer.size()-6+n]=uint8_t(ip>>(8*n));
    Bytes code;
    if (locked && form!=MemBTS::OverrideFS) code.push_back(0xf0);
    if (addr16) code.push_back(0x67);
    if (!wide) code.push_back(0x66);
    if (form==MemBTS::OverrideFS) {
        code.push_back(0x64);
        if (locked) code.push_back(0xf0);
    }
    code.insert(code.end(),{0x0f,uint8_t(immediate ? 0xba : 0xa3+(action<<3))});
    const uint8_t reg=immediate ? uint8_t(0x20|(action<<3)) : 0x38; // /4 through /7, or EDI
    if (register_form) code.push_back(0xf8); // BTS EAX,EDI; LOCK is illegal.
    else if (selected_ss) code.insert(code.end(),{uint8_t(0x44|reg),0x24,0x18});
    else if (addr16) code.insert(code.end(),{uint8_t(0x40|reg),0x10}); // [BX+SI+10h]
    else code.insert(code.end(),{uint8_t(0x44|reg),0x5e,0x10}); // [ESI+EBX*2+10h]
    if (immediate) code.push_back(uint8_t(index));
    code.insert(code.end(),{0xea,0,8,0,0,8,0}); put(0x34f50,code); h.stop=0x800;
    if (page || segment || (register_form && locked)) {
        h.delivered_vector=register_form ? 6 : page ? 14 : selected_ss ? 12 : 13;
        h.handler_linear=bios+0x800;
        if (page) {
            h.page_fault_ip=ip; h.page_error=form==MemBTS::ReadOnlyPage ? 3 : 2;
            h.fault_address=phys+(form==MemBTS::Split ? 1 : 0);
        }
    } else if (!register_form && action) {
        h.bit_test_pc=0x10000000+ip; h.bit_locked=locked;
        h.bit_dma_address=phys+((uint32_t(index)&(8*width-1))>>3);
    }
    run_helper(ref,bus,h);
}

void quake_memory_bts(Oracle &ref,Memory &bus) {
    constexpr unsigned ip=0x32f50, esp=0xec380, physical=0x38398;
    auto h=client_stack_fixture(0x20000,0xffff,true,esp);
    auto put=[&](unsigned a,Bytes bytes){h.initial_memory.push_back({a,bytes});};
    auto dword=[&](unsigned a,uint32_t n){put(a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});};
    put(0x50a0,{0x1f,0x0f,0,0,0,0x9b,0xc0,0x10}); // CS base 10000000, limit 00F1FFFF
    put(0x50a8,{0xff,0xff,0,0,0,0x93,0xcf,0x10}); // common full SS/DS/ES
    dword(0xb000+4*(ip>>12),0x34067); dword(0xb000+4*(esp>>12),0x38067); dword(physical,0);
    Bytes setup;
    mov32(setup,REG_ESP,0x700);
    setup.insert(setup.end(),{0x66,0x68,0x87,0x32,0,0,0x66,0x9d});
    setup.insert(setup.end(),{0xb8,0xac,0,0x8e,0xc0,0x8e,0xd0});
    mov32(setup,REG_EAX,0x20); mov32(setup,REG_EBX,0); mov32(setup,REG_ECX,0xb7f00);
    mov32(setup,REG_EDX,0xb48c0); mov32(setup,REG_ESI,0x42800000); mov32(setup,REG_EDI,0);
    mov32(setup,REG_EBP,0xb48c0);
    mov32(setup,REG_ESP,esp);
    h.transfer.insert(h.transfer.end()-8,setup.begin(),setup.end());
    for (unsigned n=0;n<4;++n) h.transfer[h.transfer.size()-6+n]=uint8_t(ip>>(8*n));
    put(0x34f50,{0x0f,0xab,0x7c,0x24,0x18,0xea,0,8,0,0,8,0});
    h.bit_test_pc=0x10000000+ip; h.stop=0x800; run_helper(ref,bus,h);
    const auto state=ref.get_state();
    check(state.eflags==0x3286 && state.gpr[REG_ESP]==esp && bus.ram[physical]==1 &&
          bus.ram[physical+1]==0 && bus.ram[physical+2]==0 && bus.ram[physical+3]==0,
          "original Quake BTS changed a different stack operand or flags");
}


void bit_last_linear_byte(Oracle &ref,Memory &bus,bool wide,bool flat,bool readonly) {
    constexpr unsigned ip=0x32f50;
    auto h=client_stack_fixture(0x20000,0x1ffff,true,0x740);
    auto put=[&](unsigned a,Bytes bytes){h.initial_memory.push_back({a,bytes});};
    auto dword=[&](unsigned a,uint32_t n){put(a,{uint8_t(n),uint8_t(n>>8),uint8_t(n>>16),uint8_t(n>>24)});};
    // A fully flat segment can span linear FFFFFFFFh to zero. A nonzero
    // base with the same limit must still raise #GP on this operand span.
    put(0x50a8,{0xff,0xff,0,uint8_t(flat ? 0 : 0xf0),uint8_t(flat ? 0 : 2),0x93,0xcf,0});
    dword(0x9ffc,0xc067); dword(0xcffc,0x36067);
    dword(0xb000+4*(ip>>12),0x34067);
    dword(0xa000,readonly ? 0x37065 : 0x37067);
    put(0x36fff,{0x84}); put(0x37000,{0xf4,0x30,0xc5});
    Bytes setup;
    mov32(setup,REG_ESI,wide ? 3 : 1); mov32(setup,REG_EDI,wide ? uint32_t(-32) : uint32_t(-16));
    h.transfer.insert(h.transfer.end()-8,setup.begin(),setup.end());
    for(unsigned n=0;n<4;++n) h.transfer[h.transfer.size()-6+n]=uint8_t(ip>>(8*n));
    Bytes code; if (!wide) code.push_back(0x66);
    code.insert(code.end(),{0x0f,0xab,0x3e,0xea,0,8,0,0,8,0}); put(0x34f50,code); h.stop=0x800;
    if (!flat || readonly) {
        h.delivered_vector=flat ? 14 : 13; h.handler_linear=bios+0x800;
        if (flat) {h.page_fault_ip=ip; h.page_error=3; h.fault_address=0; h.fault_physical=0x37000; h.no_data_lines.push_back(0x36ff0);}
    } else h.bit_test_pc=0x10000000+ip;
    run_helper(ref,bus,h);
}

void mode_controls(Oracle &ref,Memory &bus) {
    unsigned real_stacks=0;
    for (bool wide:{false,true}) for (auto kind:{AllStack::RoundTrip,AllStack::PushLimit,AllStack::DiscardLimit}) {
        try {real_all_stack(ref,bus,wide,kind);}
        catch (...) {std::fprintf(stderr,"real all-register stack wide=%u kind=%u\n",wide,unsigned(kind));throw;}
        ++real_stacks;
    }
    unsigned all_stacks=0;
    for (bool code32:{false,true}) for (bool wide:{false,true}) for (bool big_stack:{false,true}) {
        protected_all_stack(ref,bus,code32,wide,big_stack,AllStack::RoundTrip);
        ++all_stacks;
    }
    for (bool wide:{false,true}) for (auto kind:{AllStack::Wrap16,AllStack::ExpandDown,AllStack::Flat,
                                              AllStack::PushPage,AllStack::PushLimit,
                                              AllStack::DiscardPage,AllStack::DiscardLimit}) {
        try {protected_all_stack(ref,bus,true,wide,kind!=AllStack::Wrap16,kind);}
        catch (...) {std::fprintf(stderr,"all-register stack wide=%u kind=%u\n",wide,unsigned(kind));throw;}
        ++all_stacks;
    }
    unsigned bit_sets=0;
    for (bool wide:{false,true}) for (bool flat:{false,true}) for (bool readonly:{false,true}) {
        bit_last_linear_byte(ref,bus,wide,flat,readonly); ++bit_sets;
    }
    for (bool wide:{false,true}) for (bool locked:{false,true}) {
        protected_memory_bit(ref,bus,wide,locked,MemBTS::Indexed,0x3f,true);
        ++bit_sets;
        for (int index:{0,1,15,16,31,32,63,-1,-16,-32,-33,127,-256,32767,-32768,INT32_MAX,INT32_MIN})
            for (auto form:{MemBTS::Stack,MemBTS::Indexed,MemBTS::Addr16}) {
                try {protected_memory_bit(ref,bus,wide,locked,form,index);}
                catch (...) {std::fprintf(stderr,"BTS wide=%u lock=%u form=%u index=%d\n",wide,locked,unsigned(form),index);throw;}
                ++bit_sets;
            }
        for (auto form:{MemBTS::Split,MemBTS::Missing,MemBTS::ReadOnlyPage,MemBTS::LimitSS,MemBTS::LimitDS,
                        MemBTS::ReadOnlyDS,MemBTS::OverrideFS,MemBTS::Wrap16,MemBTS::IllegalRegister}) {
            try {protected_memory_bit(ref,bus,wide,locked,form,wide ? 32 : 16);}
            catch (...) {std::fprintf(stderr,"BTS fault wide=%u lock=%u form=%u\n",wide,locked,unsigned(form));throw;}
            ++bit_sets;
        }
    }
    // BT uses the same signed address adjustment and immediate masking as
    // BTS. A read-only segment exposes any accidental write intent.
    for (bool wide:{false,true}) for (bool immediate:{false,true})
        protected_memory_bit(ref,bus,wide,false,MemBTS::ReadOnlyDS,immediate ? 0x3f : -33,immediate,0);
    for (unsigned action:{2u,3u}) for (bool immediate:{false,true})
        protected_memory_bit(ref,bus,true,true,MemBTS::Indexed,immediate ? 0x3f : -1,immediate,action);
    quake_memory_bts(ref,bus); ++bit_sets;
    for (bool call:{false,true}) for (bool wide:{false,true}) for (auto mode:{
        NearIndirect::Captured,NearIndirect::Register,NearIndirect::Memory,NearIndirect::Address16,
        NearIndirect::SourcePage,NearIndirect::SourceLimit,NearIndirect::TargetLimit,NearIndirect::StackPage,
        NearIndirect::StackLimit,NearIndirect::StackAlias,NearIndirect::StackBase,NearIndirect::OverrideFS,
        NearIndirect::StackSourceLimit,NearIndirect::StackWrap,NearIndirect::ResumeFlag}) {
        if ((!wide && mode==NearIndirect::Captured) || (!call && (mode==NearIndirect::StackPage || mode==NearIndirect::StackLimit || mode==NearIndirect::StackWrap))) continue;
        try {client_indirect_branch(ref,bus,call,wide,mode);}
        catch (...) {std::fprintf(stderr,"bounded indirect call=%u wide=%u mode=%u\n",call,wide,unsigned(mode));throw;}
    }
    for (unsigned scenario:{4u,5u,6u,7u}) user_task_gate(ref,bus,scenario);
    protected_extension(ref,bus,false);
    protected_extension(ref,bus,true);
    for (unsigned scenario=0;scenario<4;++scenario) user_task_gate(ref,bus,scenario);
    mixed_monitor_stack(ref,bus);
    HelperCase h;
    const unsigned gdt=0x4000,ldt=0x5100;
    auto descriptor=[&](unsigned address,uint32_t base,unsigned limit,unsigned ar) {
        Bytes words={uint8_t(limit),uint8_t(limit>>8),uint8_t(base),uint8_t(base>>8),
                     uint8_t(base>>16),uint8_t(ar),uint8_t((limit>>16)&15),uint8_t(base>>24)};
        h.initial_memory.push_back({address,words});
    };
    h.initial_memory.push_back({0x2000,{0x4f,0,0,0x40,0,0,0xff,7,0,0x60,0,0}});
    descriptor(gdt+0x18,bios,0xffff,0x9a);
    descriptor(gdt+0x20,0,0xffff,0x92);
    descriptor(gdt+0x38,bios,0xffff,0x9a);
    h.initial_memory.back().second[6]|=0x40; // default 32-bit protected code
    descriptor(gdt+0x40,0x10000,0x2ffff,0x92);
    descriptor(gdt+0x48,0x10000,0x10000,0x96);
    h.initial_memory.back().second[6]|=0x40; // 32-bit expand-down data
    descriptor(gdt+0x28,ldt,0xff,0x82);
    descriptor(gdt+0x30,0x6800,0xff,0x89);
    descriptor(ldt+8,0x12340,0xffff,0x92);
    h.code={0xb8,0,0,0x8e,0xd8,0x8e,0xd0,0xbc,0,0x70,
            0x0f,0x01,0x16,0,0x20,0x0f,0x01,0x1e,6,0x20,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
            0xea,0x00,0x02,0x18,0};
    h.transfer_at=0x200;
    auto &p=h.transfer;
    p={0xb8,0x20,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xe0,0x8e,0xe8,0x8e,0xd0};
    for (unsigned reg:{2u,3u,4u}) {
        mov32(p,REG_EAX,reg==2 ? 0x1234beef : reg==3 ? 0x7d018 : 0x10);
        p.insert(p.end(),{0x0f,0x22,uint8_t(0xc0+reg*8),0x0f,0x20,uint8_t(0xc3+reg*8)});
    }
    p.insert(p.end(),{0xb8,0x28,0,0x0f,0x00,0xd0,0x0f,0x00,0xc1, // LLDT AX; SLDT CX
                      0xb8,0x30,0,0x0f,0x00,0xd8,0x0f,0x00,0xc9, // LTR AX; STR CX
                      0xb8,0x0c,0,0x8e,0xe0,0x8c,0xe2}); // MOV FS,AX through LDT; read selector

    // A real monitor program reads through three different segment bases, then
    // sets flags for near conditional jumps using both memory directions.
    h.initial_memory.push_back({bios+0x2740,{0xc4,0x7a,0x28,0x01}});
    h.initial_memory.push_back({0x12340+0x300,{0x37,0x59,0x45,0x23,0xf2,0x19,0x78,0xbb,0xfe,0xdc,0x12,0xe3}});
    h.initial_memory.push_back({0x300,{0x89,0xbc,0xe0,0xfa}});
    p.insert(p.end(),{0x2e,0x8b,0x26,0x40,0x27, // MOV SP, CS:[2740]
                      0x2e,0x3b,0x26,0x40,0x27,0x0f,0x85,2,0,0x43,0x43,
                      0x2e,0x84,0x26,0x40,0x27,0x0f,0x84,2,0,0x43,0x43});
    mov32(p,REG_ESI,0x300);
    p.insert(p.end(),{0x66,0x64,0x67,0x8b,0x06, // MOV EAX, FS:[ESI]
                      0x66,0x64,0x67,0x8b,0x46,8,
                      0x64,0x67,0x8b,0x46,4,
                      0x67,0x65,0x8a,0x36, // MOV DH, GS:[ESI]
                      0x64,0x67,0xf7,0x06,0x00,0x80,
                      0x67,0x66,0x64,0x81,0x7e,4,0xf2,0x19,0x78,0xbb});
    mov32(p,REG_EBX,0x100);
    mov32(p,REG_EDI,0x81);
    // 0x100 + 0x81*4 - 4 = 0x300. Exercise an ordinary SIB and
    // a base-less SIB with displacement, each on its own segment.
    p.insert(p.end(),{0x64,0x67,0x8b,0x44,0xbb,0xfc,
                      0x65,0x67,0x88,0x34,0xbd,0x10,0x01,0,0,
                      0x64,0x67,0x66,0xa1,0,3,0,0,
                      0x67,0x65,0x66,0xa3,0x14,3,0,0});
    // Check a 32-bit code descriptor using the Quake opcode forms with
    // independent FS and GS. The bounded data/stack descriptors keep the
    // scalar CPU selected through this round trip.
    unsigned code32_at=h.transfer_at+p.size()+5;
    p.insert(p.end(),{0xea,uint8_t(code32_at),uint8_t(code32_at>>8),0x38,0,
                      0x64,0x8b,0x35,0,3,0,0,0x64,0xa1,4,3,0,0,
                      0x65,0x66,0x8b,0x0d,0,3,0,0,0x64,0x8a,0x15,1,3,0,0,
                      0x64,0x67,0x8b,0x36,0,3});
    h.initial_memory.push_back({0x20004,{0x42,0x73,0x54,0x81}});
    p.insert(p.end(),{0xb8,0x40,0,0,0,0x8e,0xe8,0x65,0xa1,4,0,1,0,
                      0xb8,0x48,0,0,0,0x8e,0xe8,0x65,0xa1,4,0,1,0,
                      0xbe,0,3,0,0,0x66,0x81,0x26,0xfa,0xff}); // Quake CRT AND WORD [ESI],FFFA
    unsigned code16_at=h.transfer_at+p.size()+7;
    p.insert(p.end(),{0xea,uint8_t(code16_at),uint8_t(code16_at>>8),0,0,0x18,0});
    const auto fault_start=h;
    p.insert(p.end(),{0x0f,0x20,0xc0,0x24,0xfe,0x0f,0x22,0xc0}); // return to real addressing
    unsigned resume=h.transfer_at+p.size()+5;
    p.insert(p.end(),{0xea,uint8_t(resume),uint8_t(resume>>8),0,0xf0,0x43});
    h.stop=h.transfer_at+p.size(); run_helper(ref,bus,h);
    // The reference reports #GP or #SS before any effective data read/write.
    auto fault=[&](Bytes setup, Bytes instruction,unsigned vector) {
        auto bad=fault_start;
        bad.transfer.insert(bad.transfer.end(),setup.begin(),setup.end());
        bad.stop=bad.transfer_at+bad.transfer.size();
        bad.transfer.insert(bad.transfer.end(),instruction.begin(),instruction.end());
        bad.fault=vector; bad.forbid_stack_reads=false;
        run_helper(ref,bus,bad);
    };
    fault({}, {0x2e,0x89,0x26,0x40,0x27},13); // writing the CS cache
    fault({}, {0x64,0x66,0xa1,0xfd,0xff},13); // valid first byte, dword crosses limit
    fault({0xb8,0,0,0x8e,0xe8}, {0x65,0xa0,0,3},13); // null GS
    fault({0x66,0xbd,0xff,0xff,0,0}, {0x67,0x8b,0x45,0},12); // SS chosen by EBP
    fault({}, {0x65,0x67,0xa0,0,0,1,0},13); // expand-down lower bound is exclusive
    fault({}, {0x65,0x66,0x67,0xa1,0xff,0xff,0xff,0xff},13); // end would wrap a 32-bit segment
    fault({0x39,0xc0}, {0x66,0x0f,0x84,0,0,0x10,0},13); // ZF is set by the last CMP
    // Run a branch in a copy of the code segment, selector 0x50, whose limit
    // lies just past it. The branch's target is target_from_limit bytes from
    // that limit, so each prefix must move the next IP by exactly one byte.
    // A target at the limit lands on the fill's HLT; one past it is #GP.
    // below_zero aims one byte below offset zero instead.
    auto limited=[&](Bytes setup, Bytes head, unsigned disp_bytes, long target_from_limit,
                     unsigned vector, bool falls_through=false, bool below_zero=false) {
        auto c=fault_start;
        auto &t=c.transfer;
        t.insert(t.end(),setup.begin(),setup.end());
        const unsigned entry=c.transfer_at+t.size()+5;
        t.insert(t.end(),{0xea,uint8_t(entry),uint8_t(entry>>8),0x50,0});
        const unsigned next=entry+head.size()+disp_bytes, limit=(next+0x20)|15;
        const long target=below_zero ? -1 : long(limit)+target_from_limit;
        const uint32_t disp=uint32_t(target-long(next));
        if (disp_bytes==1) check(target-long(next)>=-128 && target-long(next)<=127,"short branch test out of range");
        t.insert(t.end(),head.begin(),head.end());
        for (unsigned n=0;n<disp_bytes;++n) t.push_back(uint8_t(disp>>(8*n)));
        c.initial_memory.push_back({0x2000,{0x57,0}}); // admit selector 0x50
        c.initial_memory.push_back({gdt+0x50,{uint8_t(limit),uint8_t(limit>>8),uint8_t(bios),uint8_t(bios>>8),
                                              uint8_t(bios>>16),0x9a,0,uint8_t(bios>>24)}});
        c.forbid_stack_reads=false;
        c.fault=vector;
        c.stop=vector ? entry : falls_through ? next : unsigned(target);
        run_helper(ref,bus,c);
    };
    const Bytes zero_flag={0x39,0xc0}, clear_zero={0x31,0xc0,0x40}; // CMP AX,AX; XOR AX,AX; INC AX
    for (const Bytes &prefixes:{Bytes{},Bytes{0x66},Bytes{0x66,0x66}}) {
        const bool wide=std::find(prefixes.begin(),prefixes.end(),0x66)!=prefixes.end();
        Bytes je=prefixes; je.insert(je.end(),{0x0f,0x84});
        const unsigned size=wide ? 4 : 2;
        limited(zero_flag,je,size,0,0);
        limited(zero_flag,je,size,1,13);
        limited(clear_zero,je,size,1,0,true); // a branch not taken checks no target
        limited(zero_flag,je,size,0,13,false,true); // below zero: 32 bits wrap high, 16 bits to FFFF
    }
    for (const Bytes &prefixes:{Bytes{},Bytes{0x66},Bytes{0x66,0x66}}) {
        auto with=[&](uint8_t op) {Bytes b=prefixes; b.push_back(op); return b;};
        const Bytes cx0={0xb9,0,0}, cx1={0xb9,1,0}, cx2={0xb9,2,0};
        Bytes cx2_zero=cx2, cx2_clear=cx2;
        cx2_zero.insert(cx2_zero.end(),zero_flag.begin(),zero_flag.end());
        cx2_clear.insert(cx2_clear.end(),clear_zero.begin(),clear_zero.end());
        // The count decides from CX before its decrement. Each taken case
        // lands on the limit: the sequencer does not yet raise #GP at a
        // LOOP whose target passes a protected code limit, as Bochs does.
        limited(cx2,with(0xe2),1,0,0);           // LOOP: CX 2 counts to 1 and is taken
        limited(cx0,with(0xe2),1,0,0);           // CX 0 counts to FFFF and is taken
        limited(cx1,with(0xe2),1,1,0,true);      // CX 1 counts to 0 and falls through
        limited(cx2_zero,with(0xe1),1,0,0);      // LOOPE taken with ZF set
        limited(cx2_clear,with(0xe1),1,1,0,true);
        limited(cx2_clear,with(0xe0),1,0,0);     // LOOPNE taken with ZF clear
        limited(cx2_zero,with(0xe0),1,1,0,true);
        limited(cx0,with(0xe3),1,0,0);           // JCXZ
        limited(cx1,with(0xe3),1,1,0,true);
    }
    auto monitor=fault_start;
    monitor.initial_memory.push_back({bios+0x2740,{0x86,0x6a,0x20,0}});
    monitor.initial_memory.push_back({0x3d50,{0x0c,0}});
    auto &m=monitor.transfer;
    m.insert(m.end(),{0x1e,0xe8,2,0,0xcc,0xcc, // PUSH DS; CALL handler
                      0x6a,0x20,0x1f, // PUSH immediate; POP DS
                      0x8f,0x06,0x42,0x3c, // POP return IP into memory
                      0x81,0x2e,0x42,0x3c,0xe4,0x34,
                      0xc1,0x2e,0x42,0x3c,2,0x1f,
                      0xbb,0,0x3d,0x8e,0x67,0x50,0x8c,0xe2, // MOV FS,[BX+50]; MOV DX,FS
                      0x2e,0x0f,0xb2,0x26,0x40,0x27, // LSS SP,CS:[2740]
                      0x64,0xa1,0,3});
    monitor.flags_mask &= ~(1u<<11|1u<<4); // SHR count 2 leaves OF and AF undefined
    monitor.stop=monitor.transfer_at+m.size(); run_helper(ref,bus,monitor);
    fault({0x6a,0x50}, {0x1f},13); // invalid POP selector preserves architectural SP
    fault({}, {0x8e,0x26,0,3},13); // descriptor rejected after reading selector from DS
    fault({}, {0x0f,0xb2,0x26,0,3},13); // LSS cannot change its GPR if the descriptor fails
    fault({0xbc,1,0}, {0x1e},12); // PUSH DS spans the end of SS
    fault({0xbc,1,0}, {0x6a,0x30},12);
    // CWSDPR0 restores its real IVT through a CS-relative pseudo-descriptor.
    // Prove the selected table by entering and returning from its own handler.
    for (unsigned seg=0;seg<6;++seg) {
        HelperCase ivt;
        const unsigned segno[]={0x1200,0xf000,0x1400,0x1600,0x1800,0x1a00};
        const uint8_t prefix[]={0x26,0x2e,0x36,0x3e,0x64,0x65};
        for (unsigned s=0;s<6;++s) if (s!=1) {
            ivt.code.insert(ivt.code.end(),{0xb8,uint8_t(segno[s]),uint8_t(segno[s]>>8),
                                              0x8e,uint8_t(0xc0+s*8)});
        }
        ivt.code.insert(ivt.code.end(),{0xbc,0,0x70,prefix[seg],0x0f,0x01,0x1e,0x44,0x27});
        ivt.software_int_ip=ivt.code.size(); ivt.software_vector=0x32;
        ivt.code.insert(ivt.code.end(),{0xcd,0x32,0x43});
        ivt.transfer_at=0x580; ivt.transfer={0x41,0xcf};
        ivt.initial_memory.push_back({(segno[seg]<<4)+0x2744,{0xff,3,0,0x50,0,0}});
        ivt.initial_memory.push_back({0x5000+0x32*4,{0x80,5,0,0xf0}});
        ivt.stop=ivt.code.size();
        run_helper(ref,bus,ivt);
    }
    for (bool call:{false,true})
        for (auto fault:{MemTransferFault::None,MemTransferFault::Source,MemTransferFault::Stack,MemTransferFault::Both})
            protected_stack_operand(ref,bus,call,fault);
    protected_stack_operand(ref,bus,true,MemTransferFault::Target);
    for (unsigned kind=0;kind<8;++kind) {
        protected_multiplication(ref,bus,kind,false);
        if (kind<6) protected_multiplication(ref,bus,kind,true);
    }
    for (unsigned op=0;op<6;++op) for (unsigned error:{0u,2u,3u}) protected_rmw(ref,bus,op,error);
    // The real-mode extender clears ESP's high half before it enables PE.
    // Its paragraph-to-linear helper then carries AX into DX via CL.
    HelperCase loader;
    mov32(loader.code,REG_ESP,0xaabb7012);
    mov32(loader.code,REG_EAX,0x110dabc1);
    mov32(loader.code,REG_EDX,0xabf00000);
    mov32(loader.code,REG_EBX,0x12ffabcd);
    loader.code.insert(loader.code.end(),{0x66,0x0f,0xb7,0xe4,0xb1,4,0xe8,0,0});
    loader.stop=loader.code.size();
    loader.transfer_at=0x100;
    unsigned displacement=loader.transfer_at-loader.stop;
    loader.code[loader.stop-2]=uint8_t(displacement);
    loader.code[loader.stop-1]=uint8_t(displacement>>8);
    loader.transfer={0x0f,0xa5,0xc2,0x33,0xdb,0x0f,0xa5,0xd8,0xc3};
    loader.flags_mask &= ~0x810u; // AF and OF are undefined for a four-bit SHLD
    run_helper(ref,bus,loader);

    for (bool wide:{false,true}) for (FarOperand form:{FarOperand::Direct,FarOperand::Sib,FarOperand::Wrap,
            FarOperand::OffsetPage,FarOperand::SelectorPage,FarOperand::OffsetLimit,FarOperand::SelectorLimit,
            FarOperand::StackLimit,FarOperand::TargetLimit,FarOperand::NotPresent,FarOperand::BadSelector}) {
        try { protected_far_pointer(ref,bus,wide,form); }
        catch (...) { std::fprintf(stderr,"far pointer wide=%d form=%d\n",int(wide),int(form)); throw; }
    }
    for (bool wide:{false,true}) for (FarReturn form:{FarReturn::Loader,FarReturn::HighStack,FarReturn::DropArguments,
            FarReturn::WrapSp,FarReturn::MissingStackPage,FarReturn::SplitSelector,FarReturn::SelectorLimit,
            FarReturn::TargetLimit,FarReturn::NotPresent,FarReturn::NullSelector}) {
        try { protected_far_return(ref,bus,wide,form); }
        catch (...) { std::fprintf(stderr,"far return wide=%d form=%d\n",int(wide),int(form)); throw; }
    }
    for (bool wide:{false,true}) for (bool stack32:{false,true})
        for (SegmentStack form:{SegmentStack::Client,SegmentStack::All,SegmentStack::WordAtPageEnd,SegmentStack::PageFault,
               SegmentStack::ShortStack,SegmentStack::MissingES,SegmentStack::MissingSS,SegmentStack::NullSS,
               SegmentStack::BadSelector,SegmentStack::DescriptorPage,SegmentStack::NullES}) {
            try { protected_segment_stack(ref,bus,wide,stack32,form); }
            catch (...) { std::fprintf(stderr,"segment stack wide=%d big=%d form=%d\n",int(wide),int(stack32),int(form)); throw; }
        }
    client_lea(ref,bus,false);
    client_lea(ref,bus,true);
    for (auto flags:{0x2u,0x3u,0x46u,0x892u})
        client_register_conditions(ref,bus,flags,false);
    client_register_conditions(ref,bus,0x8d7,true);
    for (bool wide:{false,true}) for (bool big:{false,true})
        for (NearClient form:{NearClient::Original,NearClient::StackAliases,NearClient::CallTarget,NearClient::RetTarget,
                NearClient::JmpTarget,NearClient::ShortTarget,NearClient::RetPage,NearClient::PopPage,NearClient::RetLimit,NearClient::PopLimit,NearClient::ResumeFlag}) {
            if ((form==NearClient::Original && (!wide || !big)) || (form==NearClient::ResumeFlag && !big)) continue;
            try { client_near_control(ref,bus,wide,big,form); }
            catch (...) { std::fprintf(stderr,"client near wide=%d big=%d form=%d\n",int(wide),int(big),int(form)); throw; }
        }
    unsigned frames=0;
    for (bool wide:{false,true}) for (bool big:{false,true})
        for (ClientFrame form:{ClientFrame::PushByte,ClientFrame::PushImmediate,ClientFrame::Leave,
                ClientFrame::SplitPush,ClientFrame::SplitLeave,ClientFrame::PushLimit,
                ClientFrame::LeaveLimit,ClientFrame::WordStackWrap,ClientFrame::LeaveWrap}) {
            if ((form==ClientFrame::WordStackWrap || form==ClientFrame::LeaveWrap) && big) continue;
            try { client_frame(ref,bus,wide,big,form,false); }
            catch (...) { std::fprintf(stderr,"client frame wide=%d big=%d form=%d\n",int(wide),int(big),int(form)); throw; }
            ++frames;
        }
    for (ClientFrame form:{ClientFrame::PushByte,ClientFrame::PushImmediate,ClientFrame::Leave}) {
        client_frame(ref,bus,true,true,form,true); ++frames;
    }
    for (bool wide:{false,true}) for (FarCall form:{FarCall::Thunk,FarCall::SourcePage,FarCall::SourceLimit,
            FarCall::NotPresent,FarCall::BadSelector,FarCall::TargetLimit,FarCall::StackLimit,FarCall::FirstSlotPage,
            FarCall::SecondSlotPage,FarCall::DescriptorWrite,FarCall::TypePriority,FarCall::CallGate,FarCall::DescriptorAlias}) {
        try { protected_far_call(ref,bus,wide,form); }
        catch (...) { std::fprintf(stderr,"protected far call wide=%d form=%d\n",int(wide),int(form)); throw; }
    }
    unsigned shifts=0;
    for (unsigned width:{1u,2u,4u}) for (unsigned kind:{4u,5u,7u}) {
        for (ShiftOperand form:{ShiftOperand::StackSib,ShiftOperand::ScaledIndex,ShiftOperand::Addr16}) {
            unsigned op=form==ShiftOperand::StackSib ? 0xc0 : form==ShiftOperand::ScaledIndex ? 0xd2 : 0xd0;
            unsigned count=op==0xd0 ? 1 : op==0xd2 ? 0x2b : 8;
            protected_memory_shift(ref,bus,kind,width,op,count,form); ++shifts;
        }
    }
    for (unsigned count:{0u,1u,32u}) for (ShiftOperand form:{ShiftOperand::StackSib,
            ShiftOperand::ReadOnly,ShiftOperand::Missing,ShiftOperand::Split,ShiftOperand::StackLimit,
            ShiftOperand::DataLimit,ShiftOperand::ReadOnlySegment}) {
        protected_memory_shift(ref,bus,7,4,0xd2,count,form); ++shifts;
    }
    protected_register_shifts(ref,bus);
    quake_stack_sar(ref,bus); ++shifts;
    unsigned double_shifts=2;
    for (bool real:{false,true}) for (bool wide:{false,true}) for (bool right:{false,true}) for (bool cl:{false,true})
        for (unsigned count:{0u,1u,8u,15u,16u,17u,27u,31u,32u,33u,255u}) {
            double_shift_program(ref,bus,right,count,0,real,wide,cl); double_shifts+=4;
        }
    for (unsigned alias:{1u,2u,3u}) for (bool right:{false,true}) for (bool wide:{false,true}) {
        double_shift_program(ref,bus,right,7,alias,true,wide,true); double_shifts+=4;
    }
    std::printf("{\"status\":\"pass\",\"protected_16bit_mode_roundtrip\":true,\"protected_32bit_operand_roundtrip\":true,\"segment_and_branch_faults\":7,\"inner_user_nm_retry\":true,\"bounded_user_nm_retry\":true,\"inner_rep_movsd_demand_page\":true,\"outer_iret_ss_fault_retry\":true,\"user_task_switches\":8,\"user_interrupt_gates\":4,\"user_page_faults\":4,\"user_privilege_faults\":8,\"protected_extension_programs\":2,\"mixed_stack_programs\":4,\"monitor_stack_sequence\":true,\"monitor_stack_faults\":5,\"real_idt_segment_transfers\":6,\"protected_stack_operands\":9,\"real_all_register_stack_programs\":%u,\"protected_all_register_stack_programs\":%u,\"protected_multiply_programs\":14,\"protected_memory_alu_programs\":18,\"protected_far_jumps\":22,\"protected_far_returns\":20,\"client_segment_stack_programs\":44,\"client_near_controls\":39,\"protected_indirect_near\":52,\"protected_memory_bts\":%u,\"protected_far_calls\":26,\"bounded_client_frames\":%u,\"protected_memory_shifts\":%u,\"protected_register_shifts\":6,\"double_shift_retirements\":%u}\n",real_stacks,all_stacks,bit_sets,frames,shifts,double_shifts);
}
