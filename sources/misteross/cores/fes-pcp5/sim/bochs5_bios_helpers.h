// Test programs for ordinary real-mode firmware helpers. This file is included
// beside the AT machine/Bochs harness to share its architectural comparisons.
struct HelperCase {
    Bytes code;
    unsigned transfer_at=0;
    Bytes transfer;
    unsigned fault=0;
    unsigned undelivered_write_bytes=UINT32_MAX;
    bool unsupported=false;
    unsigned delivered_vector=0;
    unsigned cpuid_features_ip=UINT32_MAX;
    unsigned stop=0;
    std::vector<std::pair<unsigned,Bytes>> initial_memory;
    uint32_t flags_mask=UINT32_MAX;
    unsigned software_int_ip=UINT32_MAX, software_vector=0;
    unsigned page_fault_ip=UINT32_MAX, handler_linear=0x800, fault_address=0, page_error=0;
    unsigned fault_physical=UINT32_MAX;
    bool forbid_stack_reads=true;
    unsigned bit_test_pc=UINT32_MAX, bit_dma_address=0;
    bool bit_locked=false;
    std::vector<unsigned> no_data_lines;
    unsigned read_intent_ip=UINT32_MAX, read_intent_addr=0, read_intent_size=0;
};

void run_helper(Oracle &ref,Memory &bus,const HelperCase &h) {
    Example setup;
    install(bus,setup);
    std::fill_n(bus.ram.data()+bios,65536,0xf4);
    const Bytes reset={0xea,0,0,0,0xf0};
    std::copy(reset.begin(),reset.end(),bus.ram.data()+0xffff0);
    std::copy(h.code.begin(),h.code.end(),bus.ram.data()+bios);
    std::copy(h.transfer.begin(),h.transfer.end(),bus.ram.data()+bios+h.transfer_at);
    for (const auto &[address, data]:h.initial_memory)
        std::copy(data.begin(),data.end(),bus.ram.data()+address);
    ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
    auto initial=ref.get_state(); initial.gpr[REG_EDX]=0x543; ref.set_state(initial);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(bus);
    bool delivered=false, bit_read=false, bit_write=false, dma_read=false;
    uint8_t dma_result=0;
    while (!m.cpu.stopped) {
        if (m.cpu.pc==h.bit_test_pc && m.cpu.operand_rmw_read) {
            bit_read=true;
            check(bool(m.cpu.operand_lock)==h.bit_locked,"BTS acquired the wrong data-bus lock");
            if (h.bit_locked) {
                m.cpu.dma_valid=1; m.cpu.dma_write=0; m.cpu.dma_addr=h.bit_dma_address;
            }
        }
        if (bit_read && !bit_write && m.cpu.pc==h.bit_test_pc)
            check(bool(m.cpu.operand_lock)==h.bit_locked,"BTS released its data-bus lock before writing");
        if (h.bit_locked && m.cpu.dma_done) {
            check(bit_write,"DMA observed the incomplete BTS operand");
            dma_read=true; dma_result=m.cpu.dma_rdata; m.cpu.dma_valid=0;
        }
        m.tick(setup);
        // The store's acknowledge follows the bus wait of its own clock, so
        // it is taken from that clock and not from the settled state before it.
        if (bit_read && m.operand_stored && m.operand_store_pc==h.bit_test_pc) bit_write=true;
        if (h.delivered_vector && !delivered && m.cpu.pc==h.handler_linear) {
            const auto before=ref.get_state(); const auto step=ref.step();
            check(!step.retired && step.events.size()==1 && step.events[0].kind==EventKind::Exception &&
                  step.events[0].vector==h.delivered_vector && !m.cpu.retire_count && !m.acked && !bus.acks,
                  "synchronous fault did not enter the expected exception handler");
            if (h.page_fault_ip!=UINT32_MAX) {
                check(before.eip==h.page_fault_ip && step.events[0].error_code==h.page_error && !step.events[0].writes_before &&
                      ref.get_state().cr2==h.fault_address,"page fault preceded the wrong operand or instruction writeback");
                const unsigned physical=h.fault_physical==UINT32_MAX ? h.fault_address : h.fault_physical;
                check(std::find(m.reads.begin(),m.reads.end(),physical&~15u)==m.reads.end(),
                      "faulting operand read data before checking its page permissions");
            }
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state(),h.flags_mask); delivered=true;
        }
        if (m.cpu.retire_count) {
            check(m.cpu.retire_count==1,"unexpected paired BIOS helper retirement");
            const auto before=ref.get_state();
            auto step=ref.step();
            bool expected_event=before.eip==h.software_int_ip ?
                step.events.size()==1 && step.events[0].kind==EventKind::SoftwareInterrupt &&
                step.events[0].vector==h.software_vector : step.events.empty();
            if (!step.retired || !expected_event)
                std::fprintf(stderr,"unexpected reference event at %08x\n",before.seg[SEG_CS].base+before.eip);
            check(step.retired && expected_event,"BIOS helper retired a fault");
            if (before.eip==h.read_intent_ip) {
                // Bochs reports the BX_RW permission check as a write intent.
                // A masked-zero shift reads the operand and issues no data write.
                unsigned seen=0;
                for (const auto &w:step.writes) for (unsigned j=0;j<w.length;++j,++seen)
                    check(w.physical+j==h.read_intent_addr+seen,"unexpected shift write-intent address");
                check(seen==h.read_intent_size && m.written.empty(),"masked-zero shift issued a store");
                for (unsigned n=0;n<seen;++n)
                    check(m.mem.ram[h.read_intent_addr+n]==bus.ram[h.read_intent_addr+n],"masked-zero shift changed data");
            } else m.writes(step,step.writes.size(),bus);
            if (before.eip==h.cpuid_features_ip) {
                // The physical Pentium model also advertises unimplemented extensions.
                auto model=ref.get_state();
                check((model.gpr[REG_EDX]&9)==9,"reference lacks FPU or PSE");
                model.gpr[REG_EDX]=9;
                ref.set_state(model);
            }
            m.state(ref.get_state(),h.flags_mask);
        }
    }
    if (h.bit_test_pc!=UINT32_MAX) {
        check(bit_read && bit_write,"BTS did not read and write the tested element");
        if (h.bit_locked) check(dma_read && dma_result==bus.ram[h.bit_dma_address],
                                "waiting DMA did not see the completed locked BTS");
    }
    check(delivered==bool(h.delivered_vector),"missing synchronous exception delivery");
    const auto before=ref.get_state();
    m.state(before,h.flags_mask);
    // What the program left in memory, then DDR after a flush, before Bochs
    // runs past the point the RTL stopped at (but for an undeliverable fault,
    // after Bochs has made the writes that precede it, as the RTL has).
    if (h.undelivered_write_bytes==UINT32_MAX) m.memory_matches(__func__,bus.ram.data(),Example{});
    for (auto a:h.no_data_lines)
        check(std::find(m.reads.begin(),m.reads.end(),a)==m.reads.end(),"effective-address-only operation read memory");
    if (m.cpu.pc!=bios+h.stop)
        std::fprintf(stderr,"expected helper stop %05x, got %08x (reason %u)\n",bios+h.stop,m.cpu.pc,m.cpu.stop_reason);
    if (h.undelivered_write_bytes!=UINT32_MAX) {
        // With no loaded IDT the RTL stops at the original fault. Compare all
        // writes preceding the oracle's first exception, before gate delivery.
        const auto step=ref.step();
        check(m.cpu.pc==bios+h.stop && m.cpu.stop_reason==(h.fault==14 ? 2 : 3) && !step.retired &&
              !step.events.empty() && step.events.front().kind==EventKind::Exception &&
              step.events.front().vector==h.fault && step.events.front().error_code==h.page_error &&
              m.written.size()==h.undelivered_write_bytes,"wrong pre-delivery stack fault or partial frame");
        m.writes(step,step.events.front().writes_before,bus);
        m.memory_matches(__func__,bus.ram.data(),Example{});
        return;
    }
    check(m.cpu.pc==bios+h.stop && m.written.empty(),"BIOS helper terminal or memory footprint differs");
    if (h.fault) {
        auto event=ref.step();
        check(m.cpu.stop_reason==(h.fault==6 ? 1 : 3) && !event.retired && !event.events.empty() &&
              event.events[0].kind==EventKind::Exception && event.events[0].vector==h.fault &&
              !event.events[0].writes_before,"fault class or pre-exception writes differ");
        if (h.fault==12 && h.forbid_stack_reads)
            check(std::none_of(m.reads.begin(),m.reads.end(),[](uint32_t a) {
                    return a>=0x20000 && a<=0x30000;
                  }),"invalid register stack operand reached DDR");
    } else {
        check(m.cpu.stop_reason==1 && (h.unsupported || bus.ram[bios+h.stop]==0xf4),"BIOS helper stopped early");
        if (h.unsupported) {
            auto step=ref.step();
            check(step.retired && step.events.empty(),"address-size control was not a legal Pentium instruction");
        }
    }
}

unsigned stack_registers(Oracle &ref,Memory &mem,unsigned &faults) {
    unsigned pairs=0;
    const Bytes segment={0xb8,0,0x20,0x8e,0xd0,0xb0,0,0x3c,1}; // SS=2000, defined flags
    for (unsigned width : {2u,4u}) for (unsigned reg=0;reg<8;++reg) {
        auto op=[&](Bytes &code,bool pop) {
            if (width==4) code.push_back(0x66);
            code.push_back((pop ? 0x58 : 0x50)+reg);
        };
        HelperCase h; h.code=segment;
        // Include the SP=0 wrap, DDR-line splits and distinct ESP upper words.
        for (unsigned sp : {0u,0x8001u,0x8002u,0xfffcu}) {
            mov32(h.code,REG_ESP,0xabcd0000|sp);
            if (reg!=REG_ESP) mov32(h.code,reg,0x12d1c793^sp);
            op(h.code,false);
            if (reg!=REG_ESP) mov32(h.code,reg,0x698b54a3);
            op(h.code,true); ++pairs;
        }
        // POP ESP/SP wins over the normal stack increment even if the
        // value it reads points to a completely different stack location.
        if (reg==REG_ESP) {
            mov32(h.code,REG_ESP,0x43214002); mov32(h.code,REG_EDX,0x2134baff);
            if (width==4) h.code.push_back(0x66);
            h.code.push_back(0x52);
            op(h.code,true); ++pairs;
        }
        h.stop=h.code.size(); run_helper(ref,mem,h);
        for (bool pop : {false,true}) for (unsigned bad=1;bad<width;++bad) {
            HelperCase f; f.code=segment;
            unsigned sp=pop ? 65536-bad : bad;
            mov32(f.code,REG_ESP,0x45ef0000|sp);
            f.stop=f.code.size(); f.fault=12; op(f.code,pop);
            run_helper(ref,mem,f); ++faults;
        }
    }
    return pairs;
}

void loops(Oracle &ref,Memory &mem,unsigned &cases,unsigned &faults,unsigned &addr32_cases) {
    // A 67h prefix counts in ECX; without it CX counts and ECX's upper word
    // (nonzero here) must survive the decrement.
    const std::vector<uint32_t> counts16={0x34910000u,0x34910001u,0x34910002u,0x3491ffffu};
    const std::vector<uint32_t> counts32={0u,1u,2u,0x10000u,0x10001u,0xffffffffu};
    for (unsigned op=0xe0;op<=0xe3;++op) for (bool wide : {false,true}) for (bool addr32 : {false,true}) {
        for (bool zf : {false,true}) for (uint32_t count : addr32 ? counts32 : counts16) {
            for (auto [site,rel] : {std::pair<unsigned,int>{0x190,21},{0x190,-19},{0x40,-128},{0xfff6,127}}) {
                HelperCase h;
                mov32(h.code,REG_ECX,count); mov32(h.code,REG_ESP,0x9000);
                h.code.insert(h.code.end(),{0xb0,0,0x3c,uint8_t(zf ? 0 : 1),0xe9});
                int disp=int(site)-int(h.code.size()+2);
                h.code.push_back(disp&255); h.code.push_back((disp>>8)&255);
                h.transfer_at=site;
                if (addr32) h.transfer.push_back(0x67);
                if (wide) h.transfer.push_back(0x66);
                h.transfer.insert(h.transfer.end(),{uint8_t(op),uint8_t(rel)});
                unsigned next=site+h.transfer.size();
                const uint32_t cx=addr32 ? count : count&0xffff;
                const bool taken=op==0xe3 ? cx==0 : cx!=1 && (op==0xe2 || (op==0xe1)==zf);
                const int target=int(next)+rel;
                if (wide && taken && (target<0 || target>0xffff)) { h.stop=site; h.fault=13; ++faults; }
                else { h.stop=taken ? unsigned(target)&0xffff : next; ++(addr32 ? addr32_cases : cases); }
                run_helper(ref,mem,h);
            }
        }
    }
}

unsigned rotate_registers(Oracle &ref,Memory &mem) {
    unsigned cases=0;
    for (unsigned w : {1u,2u,4u}) for (unsigned fn=0;fn<4;++fn) {
        for (unsigned r=0;r<8;++r) {
            HelperCase h;
            uint32_t sign=1u<<(w*8-1),mask=sign+(sign-1);
            for (uint32_t val : {0u,1u,2u,sign>>1,sign-1,sign,sign+1,mask}) {
                for (auto [a,b] : {std::pair<unsigned,unsigned>{0,0},{0,1},{0x80,1},{0x7f,0xff}}) {
                    h.code.insert(h.code.end(),{0xb0,uint8_t(a),0x3c,uint8_t(b)});
                    uint32_t word=w==1 && r>=4 ? (0x6ab39e87&~0xff00u)|(val<<8) : (0x6ab39e87&~mask)|val;
                    mov32(h.code,w==1 ? r%4 : r,word);
                    if (w==4) h.code.push_back(0x66);
                    h.code.insert(h.code.end(),{uint8_t(w==1 ? 0xd0 : 0xd1),uint8_t(0xc0|(fn<<3)|r)});
                    ++cases;
                }
            }
            h.stop=h.code.size(); run_helper(ref,mem,h);
        }
    }
    return cases;
}

unsigned sign_extension(Oracle &ref,Memory &mem) {
    HelperCase h; unsigned cases=0;
    for (unsigned op : {0x98u,0x99u}) for (bool wide : {false,true})
        for (uint32_t a : {0u,0x7fu,0x80u,0xffu,0x7fffu,0x8000u,0x7fffffffu,0x80000000u,0xffffffffu})
            for (bool cf : {false,true}) {
                h.code.insert(h.code.end(),{0xb0,0,0x3c,uint8_t(cf)});
                mov32(h.code,REG_EAX,a); mov32(h.code,REG_EDX,0x391cacc5);
                if (wide) h.code.push_back(0x66);
                h.code.push_back(op); ++cases;
            }
    h.stop=h.code.size(); run_helper(ref,mem,h);
    return cases;
}

void bios_helpers(Oracle &ref,Memory &mem) {
    unsigned stack_faults=0,branches=0,branch_faults=0,addr32_branches=0;
    auto stack=stack_registers(ref,mem,stack_faults);
    loops(ref,mem,branches,branch_faults,addr32_branches);
    auto rotates=rotate_registers(ref,mem); auto signs=sign_extension(ref,mem);
    std::printf("{\"status\":\"pass\",\"stack_pairs\":%u,\"stack_faults\":%u,\"loop_cases\":%u,"
                "\"loop_faults\":%u,\"address32_loop_cases\":%u,\"register_rotates\":%u,\"sign_extend\":%u}\n",
                stack,stack_faults,branches,branch_faults,addr32_branches,rotates,signs);
}
