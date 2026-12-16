// Virtual 8086 mode under the Pentium oracle: a ring-0 monitor enters a V86
// task with IRETD, and the task returns to it through INT n, faults, a
// trapped port and a hardware interrupt.
struct V86Event {
    EventKind kind;
    unsigned vector, error, eip;
    bool operator==(const V86Event &b) const {
        return kind==b.kind && vector==b.vector && error==b.error && eip==b.eip;
    }
};

// Scenario 0 runs the task at IOPL 3, as Windows' VMM does: CLI, STI, PUSHF,
// POPF, INT n and IRET execute in the task. Scenario 1 runs it at IOPL 0,
// where each of them raises #GP(0) to the monitor. Ports follow the TSS I/O
// permission bitmap in both, whatever IOPL is. Scenario 2 is what a monitor
// leans on: INT n refused by a ring-0 gate, the task's data segments gone in
// the handler, #NM for a task that uses the x87 with TS set, and page faults
// in the middle of instructions that touch memory more than once. Scenario 3
// is scenario 0 entered through a frame whose EIP image is 10000h: the
// Pentium oracle keeps the low word and raises no fault.
void v86_monitor(Oracle &ref,Memory &bus,unsigned scenario) {
    const bool trapping=scenario==1, paged=scenario==2, plain=scenario==0 || scenario==3;
    const uint32_t vm=0x20000, entry_flags=vm|(trapping ? 0x202u : 0x3202u);
    const uint32_t code=0x40000, int21=0x7000, gp=0x7100, ud=0x7200, pf=0x7300, irq=0x7500, nm=0x7600, int22=0x7700, top=0x8000;
    Bytes task=trapping ? Bytes{
        0xfa,0x90,0x90,             // 0000 CLI
        0xfb,0x90,0x90,             // 0003 STI
        0x9c,0x90,0x90,             // 0006 PUSHF
        0x9d,0x90,0x90,             // 0009 POPF
        0xcd,0x21,0x90,             // 000c INT 21h
        0xcf,0x90,0x90,             // 000f IRET
        0xe6,0x70,0x90,             // 0012 OUT 70h,AL: the bitmap traps it
        0xe6,0x80,                  // 0015 OUT 80h,AL: the bitmap allows it below IOPL
        0xeb,0xfe                   // 0017
    } : Bytes{
        0xb8,0x34,0x12,             // 0000 MOV AX,1234h
        0x50,0x5b,                  // 0003 PUSH AX; POP BX
        0xa3,0x10,0x00,             // 0005 MOV [0010h],AX
        0x26,0xa3,0x20,0x00,        // 0008 MOV ES:[0020h],AX
        0x64,0xa3,0x30,0x00,        // 000c MOV FS:[0030h],AX
        0x65,0xa3,0x40,0x00,        // 0010 MOV GS:[0040h],AX
        0x9c,0x58,                  // 0014 PUSHF; POP AX
        0xfa,0xfb,                  // 0016 CLI; STI
        0xcd,0x21,                  // 0018 INT 21h through the IDT
        0xb8,0x00,0x43,0x8e,0xd8,   // 001a MOV AX,4300h; MOV DS,AX
        0xa3,0x50,0x00,             // 001f MOV [0050h],AX
        0x9a,0x00,0x00,0x00,0x44,   // 0022 CALL 4400:0000
        0x9c,0x0e,0x68,0x2d,0x00,   // 0027 PUSHF; PUSH CS; PUSH 002dh
        0xcf,                       // 002c IRET
        0xf4,0x90,0x90,             // 002d HLT: privileged
        0x63,0xc0,0x90,             // 0030 ARPL AX,AX: not recognized in V86
        0xe6,0x70,0x90,             // 0033 OUT 70h,AL: the bitmap traps it
        0xe6,0x80,                  // 0036 OUT 80h,AL
        0xb8,0x00,0x30,0x8e,0xd8,   // 0038 MOV AX,3000h; MOV DS,AX
        0xa3,0x04,0x00,             // 003d MOV [0004h],AX: the page is not present yet
        0xa1,0x04,0x00,             // 0040 MOV AX,[0004h]
        0x68,0xd5,0x0c,0x9d,        // 0043 PUSH 0cd5h; POPF
        0xfc,                       // 0047 CLD
        0xeb,0xfe                   // 0048
    };
    std::vector<V86Event> expected=trapping ? std::vector<V86Event>{
        {EventKind::Exception,13,0,0x00},{EventKind::Exception,13,0,0x03},{EventKind::Exception,13,0,0x06},
        {EventKind::Exception,13,0,0x09},
        {EventKind::SoftwareInterrupt,0x21,0,0x0c},{EventKind::Exception,13,0,0x0c}, // the refused INT, then its #GP
        {EventKind::Exception,13,0,0x0f},
        {EventKind::Exception,13,0,0x12}
    } : std::vector<V86Event>{
        {EventKind::SoftwareInterrupt,0x21,0,0x18},{EventKind::Exception,13,0,0x2d},
        {EventKind::Exception,6,0,0x30},{EventKind::Exception,13,0,0x33},{EventKind::Exception,14,6,0x3d}
    };
    std::vector<unsigned> absent{0x30};                  // pages that arrive on demand
    std::vector<std::pair<uint32_t,Bytes>> images;       // what the task finds in memory
    if (paged) {
        task.clear(); expected.clear(); absent.clear();
        auto add=[&](const Bytes &bytes) { task.insert(task.end(),bytes.begin(),bytes.end()); };
        auto software=[&](unsigned vector) { expected.push_back({EventKind::SoftwareInterrupt,vector,0,unsigned(task.size())}); };
        auto fault=[&](unsigned vector,unsigned error) { expected.push_back({EventKind::Exception,vector,error,unsigned(task.size())}); };
        auto word=[&](uint32_t linear,unsigned value) { images.push_back({linear,{uint8_t(value),uint8_t(value>>8)}}); };
        // Stack k has SS:1000h on a page boundary, with one side absent.
        auto stack=[&](unsigned k,unsigned sp,bool upper_absent) {
            const unsigned ss=0x3000+0x200*k;
            add({0xb8,uint8_t(ss),uint8_t(ss>>8),0x8e,0xd0,0xbc,uint8_t(sp),uint8_t(sp>>8)}); // MOV AX,ss; MOV SS,AX; MOV SP,sp
            absent.push_back(0x30+2*k+upper_absent);
            return uint32_t(ss)<<4;
        };
        software(8); fault(13,0x42); add({0xcd,0x08,0x90});             // INT 8: its gate is ring 0's
        software(0x22); add({0xcd,0x22});                                 // the handler reads DS, ES, FS and GS
        // BP addresses the stack segment, as DOS's dispatcher uses it to rewrite a far return.
        add({0x8b,0xec,0x8b,0x46,0x08,0x89,0x46,0x04,0xa1,0x10,0x00,0x89,0x46,0x06});
        // Each 16-bit addressing form, through DS and through SS.
        add({0xbb,0x00,0x01,0xbe,0x20,0x00,0xbf,0x30,0x00});              // BX=0100h, SI=0020h, DI=0030h
        add({0x89,0x00,0x8b,0x09,0x89,0x4a,0x10,0x8b,0x53,0xfe});         // [BX+SI], [BX+DI], [BP+SI+10h], [BP+DI-2]
        add({0x88,0x44,0x05,0x8a,0x65,0x07});                             // [SI+5], [DI+7]
        add({0xc7,0x47,0x40,0x34,0x12,0xc6,0x86,0x00,0x01,0x5a});         // MOV [BX+40h],1234h; MOV byte [BP+0100h],5Ah
        add({0x01,0x07,0x03,0x42,0x10,0xff,0x37,0x8f,0x46,0xf0});         // ADD [BX],AX; ADD AX,[BP+SI+10h]; PUSH [BX]; POP [BP-10h]
        add({0x8d,0x5a,0x08,0x87,0x0f,0xf7,0x27,0xfe,0x04,0xd1,0x24});    // LEA BX,[BP+SI+8]; XCHG [BX],CX; MUL [BX]; INC [SI]; SHL [SI],1
        // String port instructions ask the bitmap once, before the first element.
        add({0xba,0x70,0,0xbe,0,0,0xbf,0,1}); fault(13,0); add({0x6e,0x90,0x90});   // OUTSB to the trapped port
        fault(13,0); add({0x6c,0x90,0x90});                                // INSB from it
        add({0xba,0x80,0,0x6e,0x6c});                                      // OUTSB and INSB on an admitted port
        add({0xb9,2,0,0xf3,0x6e});                                         // REP OUTSB of two bytes
        add({0xba,0x70,0,0xb9,0,0}); fault(13,0); add({0xf3,0x6e,0x90});   // REP OUTSB of none to the trapped port
        fault(7,0); add({0xdb,0xe3});                                     // FNINIT with TS set
        add({0xd9,0xe8});                                                 // FLD1
        add({0xd9,0x1e,0x60,0x00});                                       // FSTP dword [0060h]
        add({0xb8,0x11,0x11,0xbb,0x22,0x22,0xb9,0x33,0x33,0xba,0x44,0x44,0xbd,0x55,0x55,0xbe,0x66,0x66,0xbf,0x77,0x77});
        stack(0,0x1008,false); fault(14,6); add({0x60});                  // PUSHA: the fifth word faults
        uint32_t base=stack(1,0x0ff8,true); fault(14,4); add({0x61});     // POPA: the fifth word faults
        images.push_back({base+0xff8,{0xd1,0x0d,0x51,0x05,0xb9,0x0b,0xad,0xde,0xb8,0x0b,0xd8,0x0d,0xc8,0x0c,0xa8,0x0a}});
        stack(2,0x1002,false); fault(14,6); add({0x9a,0,0,0,0x44});       // far CALL: CS is pushed, IP faults
        base=stack(3,0x0ffe,true); fault(14,4); add({0xcb});              // RETF: IP is read, CS faults
        word(base+0xffe,task.size()); word(base+0x1000,code>>4);
        base=stack(4,0x0ffc,true); fault(14,4); add({0xcf});              // IRET: IP and CS are read, FLAGS faults
        word(base+0xffc,task.size()); word(base+0xffe,code>>4); word(base+0x1000,0x0a03);
        stack(5,0x1002,false); fault(14,6); add({0xc8,8,0,0});            // ENTER 8,0: BP is pushed, the new SP faults
        absent.push_back(0x3c);
        add({0xb8,0,0x3c,0x8e,0xc0,0xbf,0x10,0,0xbe,0,0}); fault(14,6); add({0xa5});              // MOVSW to an absent page
        absent.push_back(0x3e);
        add({0xb8,0,0x3d,0x8e,0xc0,0xbf,0xfc,0x0f,0xbe,0,0,0xb9,4,0}); fault(14,6); add({0xf3,0xa5}); // REP MOVSW into one
        absent.push_back(0x3f);
        add({0xb8,0,0x3f,0x8e,0xd8}); fault(14,6); add({0x01,0x06,0x10,0x00});                    // ADD [0010h],AX
        // A string element that reaches past the end of its segment is a
        // #GP(0) for the monitor, before any byte moves.
        add({0xb9,2,0,0xbe,0xff,0xff,0xbf,0,2}); fault(13,0); add({0xf3,0xa5,0x90});              // REP MOVSW from SI=ffffh
        add({0xbe,0,0,0xbf,0xff,0xff}); fault(13,0); add({0xa5,0x90,0x90});                       // MOVSW to DI=ffffh
        fault(13,0); add({0xab,0x90,0x90});                                                        // STOSW
        fault(13,0); add({0xaf,0x90,0x90});                                                        // SCASW
        fault(13,0); add({0xa7,0x90,0x90});                                                        // CMPSW
        add({0xbe,0xff,0xff,0xbf,0,2}); fault(13,0); add({0xad,0x90,0x90});                        // LODSW from SI=ffffh
        fault(13,0); add({0xa7,0x90,0x90});                                                        // CMPSW
        fault(13,0); add({0xf3,0x66,0xa5});                                                        // REP MOVSD of two
        add({0xbe,0xfd,0xff}); fault(13,0); add({0x66,0xad,0x90});                                 // LODSD from SI=fffdh
        add({0xac,0xac,0xac});                                                                     // three LODSB end at SI=0000h
        add({0xeb,0xfe});
        images.push_back({0x41000,{0x11,0x22,0x33,0x44,0x55,0x66,0x77,0x88}});
    }
    const unsigned end_ip=task.size()-2;

    auto install=[&] {
        std::fill_n(bus.ram.data(),bus.ram.size(),0);
        auto put=[&](unsigned address,const Bytes &bytes) {
            std::copy(bytes.begin(),bytes.end(),bus.ram.data()+address);
        };
        auto dword=[&](unsigned address,uint32_t value) {
            for (unsigned byte=0;byte<4;++byte) bus.ram[address+byte]=value>>(8*byte);
        };
        auto gate=[&](unsigned number,uint32_t target,uint8_t type) {
            put(0x1000+8*number,{uint8_t(target),uint8_t(target>>8),8,0,0,type,0,0});
        };
        put(0xffff0,{0xea,0,0,0,0xf0});
        put(bios,{0x0f,0x01,0x16,0,3,0x0f,0x01,0x1e,8,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
                  0x66,0xea,0,2,0,0,8,0});
        put(0x300,{47,0,0,5,0,0,0,0,0xff,7,0,0x10,0,0});
        put(0x310,{0x78,0x56,0x34,0x12,0x10,0, 0,0, 0xef,0xcd,0xab,0x89,0x10,0});
        // Flat ring-0 code and data, and a 32-bit TSS whose limit covers a
        // bitmap for ports 0 to 7ffh and its closing byte.
        put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0, 0xff,0xff,0,0,0,0x92,0xcf,0, 0x68,0x01,0,0x20,0,0x89,0,0});
        // A call gate and an interrupt gate, for LAR and LSL to look at.
        put(0x520,{0,0,8,0,0,0x8c,0,0, 0,0,8,0,0,0x8e,0,0});
        dword(0x2004,top); dword(0x2008,0x10);
        bus.ram[0x2066]=0x68;
        bus.ram[0x2068+0x70/8]=1;
        bus.ram[0x2168]=0xff;
        gate(6,ud,0x8e); gate(7,nm,0x8e); gate(8,irq,0x8e); gate(13,gp,0x8e); gate(14,pf,0x8e);
        gate(0x21,int21,0xee); gate(0x22,int22,0xee);
        // The first megabyte maps to itself. The monitor's pages are
        // supervisor pages, and the absent pages arrive on demand.
        dword(0x9000,0xa007);
        for (unsigned page=0;page<256;++page)
            dword(0xa000+4*page,std::find(absent.begin(),absent.end(),page)!=absent.end() ? 0 : (page<<12)|(page<16 ? 3u : 7u));
        for (const auto &image:images) put(image.first,image.second);
        // The oracle reads POPF's stack word before it refuses the instruction;
        // Intel documents the IOPL check first, which is the RTL's order. The
        // stack page starts accessed so the two orders leave the same tables.
        if (trapping) dword(0xa000+4*0x51,(0x51u<<12)|0x27u);
        Bytes monitor={0xb8,0x10,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,    // data segments
                       0xbc,0,0x80,0,0,                                   // MOV ESP,8000h
                       0xb8,0x18,0,0,0,0x0f,0x00,0xd8,                    // LTR
                       0xc4,0x3d,0x10,3,0,0,0xc5,0x35,0x18,3,0,0,         // LES EDI,[310h]; LDS ESI,[318h], as a flat monitor loads far pointers
                       // LAR EBX,EAX and LSL ECX,EAX over code, the busy TSS, a call gate, an
                       // interrupt gate, a selector above its descriptor's DPL, the null
                       // selector and one past the table; then the 16-bit and memory forms.
                       0xb8,0x08,0,0,0,0x0f,0x02,0xd8,0x0f,0x03,0xc8,
                       0xb8,0x18,0,0,0,0x0f,0x02,0xd8,0x0f,0x03,0xc8,
                       0xb8,0x20,0,0,0,0x0f,0x02,0xd8,0x0f,0x03,0xc8,
                       0xb8,0x28,0,0,0,0x0f,0x02,0xd8,0x0f,0x03,0xc8,
                       0xb8,0x13,0,0,0,0x0f,0x02,0xd8,0x0f,0x03,0xc8,
                       0xb8,0x00,0,0,0,0x0f,0x02,0xd8,0x0f,0x03,0xc8,
                       0xb8,0x40,0,0,0,0x0f,0x02,0xd8,0x0f,0x03,0xc8,
                       0xb8,0x10,0,0,0,0x66,0x0f,0x02,0xd8,0x66,0x0f,0x03,0xc8,
                       0x0f,0x02,0x1d,0x14,3,0,0,0x0f,0x03,0x0d,0x1c,3,0,0,
                       // Port strings in flat ring-0 code, as a 32-bit disk driver reads sectors.
                       0xba,0x80,0,0,0,0xbf,0,0x30,0,0,0xb9,2,0,0,0,0xf3,0x66,0x6d,  // REP INSW to 3000h
                       0xbe,0x10,3,0,0,0xb9,2,0,0,0,0xf3,0x66,0x6f,                  // REP OUTSW from 310h
                       0x6c,0x6e,0xb9,1,0,0,0,0xf3,0x6d,                             // INSB; OUTSB; REP INSD
                       0xb8,0,0x90,0,0,0x0f,0x22,0xd8,                    // CR3
                       0xb8,uint8_t(paged ? 0x19 : 0x11),0,1,0xe0,0x0f,0x22,0xc0}; // paging and WP; TS for the x87 case
        // The V86 frame, from GS down to EIP.
        for (uint32_t value:{0x6100u,0x6000u,0x4100u,0x4200u,0x5000u,0x1000u,entry_flags,code>>4,
                             scenario==3 ? 0x10000u : 0u}) {
            monitor.push_back(0x68);
            for (unsigned byte=0;byte<4;++byte) monitor.push_back(uint8_t(value>>(8*byte)));
        }
        monitor.push_back(0xcf);
        put(0x200,monitor);
        put(int21,{0x43,0xcf});                                      // INC EBX; IRETD
        put(gp,{0x83,0x44,0x24,4,3,0x83,0xc4,4,0xcf});               // step the saved EIP over the instruction
        put(ud,{0x83,0x04,0x24,3,0xcf});
        // #PF maps the page CR2 names and retries: its PTE is at a000h+4*(CR2>>12).
        put(pf,{0x50,0x53,0x0f,0x20,0xd0,0x89,0xc3,0x81,0xe3,0,0xf0,0xff,0xff,0x83,0xcb,7,   // EBX=frame|7
                0xc1,0xe8,12,0xc1,0xe0,2,0x36,0x89,0x98,0,0xa0,0,0,                            // MOV SS:[EAX+a000h],EBX
                0x5b,0x58,0x83,0xc4,4,0xcf});
        put(nm,{0x0f,0x06,0xcf});                                    // CLTS; IRETD
        put(int22,{0x8c,0xd8,0x8c,0xc3,0x8c,0xe1,0x8c,0xea,0xcf});   // MOV EAX,DS; EBX,ES; ECX,FS; EDX,GS; IRETD
        put(irq,{0x47,0xcf});                                        // INC EDI; IRETD
        put(code,task);
        bus.ram[0x44000]=0xcb;                                       // RETF
    };
    auto restart=[&] {
        install(); bus.acks=0; bus.ports.clear();
        ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
        auto start=ref.get_state(); start.gpr[REG_EDX]=0x543; ref.set_state(start);
        ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    };
    auto finished=[&](const State &s) { return (s.eflags&vm) && s.eip==end_ip; };

    // The program against the oracle alone: it must take exactly the events
    // this case is written for before the RTL is compared with it.
    restart();
    std::vector<V86Event> taken;
    for (unsigned steps=0;!finished(ref.get_state());++steps) {
        check(steps<400,"the V86 program did not finish on the oracle");
        const auto before=ref.get_state();
        const auto step=ref.step();
        check(!step.shutdown && !step.halted,"the V86 program shut the oracle down");
        for (const auto &event:step.events) taken.push_back({event.kind,event.vector,event.error_code,before.eip});
    }
    if (taken!=expected) {
        for (const auto &e:taken) std::fprintf(stderr,"oracle event kind=%u vector=%u error=%x eip=%x\n",
                                               unsigned(e.kind),e.vector,e.error,e.eip);
        throw std::runtime_error("the oracle's V86 events are not the ones this case expects");
    }

    restart();
    Machine m(bus);
    m.limit=400000;
    Example inputs;
    inputs.io=Example::Output;   // record the ISA cycles of the ports the bitmap admits
    std::vector<V86Event> seen;
    bool interrupted=false, raised=false;
    for (;;) {
        m.tick(inputs);
        if (m.cpu.stopped) {
            std::fprintf(stderr,"V86 scenario %u stopped CS=%04x PC=%08x reason=%u after %zu events\n",
                         scenario,m.cpu.cs,m.cpu.pc,unsigned(m.cpu.stop_reason),seen.size());
            throw std::runtime_error("the V86 fixture stopped the CPU");
        }
        const auto before=ref.get_state();
        const bool from_task=before.eflags&vm;
        // The RTL takes a fault or an interrupt without retiring; it shows
        // as the handler's first instruction while the oracle is in the task.
        const bool fault=from_task && m.cpu.cs==8 && (m.cpu.pc==gp || m.cpu.pc==ud || m.cpu.pc==pf || m.cpu.pc==nm);
        const bool external=from_task && m.cpu.cs==8 && m.cpu.pc==irq;
        if (plain && !raised && from_task && before.eip==5) { m.cpu.manual_intr=1; raised=true; }
        if (!m.cpu.retire_count && !fault && !external) continue;
        // The fast engine retires the monitor's flat 32-bit code two at a time.
        const unsigned retiring=fault || external ? 1 : unsigned(m.cpu.retire_count);
        if (external) ref.set_intr(true);
        StepResult step;
        for (unsigned n=0;n<retiring;++n) {
            const auto origin=ref.get_state();
            step=ref.step();
            if (fault || external) break;
            if (!step.retired)
                std::fprintf(stderr,"V86 scenario %u at %04x:%08x: RTL retired %u at CS=%04x PC=%08x, Pentium took %zu events without retiring\n",
                             scenario,origin.seg[SEG_CS].selector,origin.eip,retiring,m.cpu.cs,m.cpu.pc,step.events.size());
            check(step.retired,"V86 retirement differs from Pentium");
            for (const auto &event:step.events) seen.push_back({event.kind,event.vector,event.error_code,origin.eip});
        }
        if (external) ref.set_intr(false);
        const auto after=ref.get_state();
        if (fault || external) {
            check(!step.retired && !m.cpu.retire_count && !step.events.empty(),"a V86 event retired an instruction");
            if (external) {
                check(step.events.size()==1 && step.events[0].kind==EventKind::ExternalInterrupt && !interrupted,
                      "V86 hardware interrupt differs from Pentium");
                interrupted=true;
            } else {
                // The oracle reports a refused INT n ahead of its #GP.
                check(step.events.back().kind==EventKind::Exception,"V86 fault differs from Pentium");
                for (const auto &event:step.events) seen.push_back({event.kind,event.vector,event.error_code,before.eip});
            }
        }
        try { m.state(after); }
        catch (...) {
            std::fprintf(stderr,"V86 scenario %u after %04x:%08x: RTL CS=%04x PC=%08x EFLAGS=%08x, Pentium CS=%04x EIP=%08x EFLAGS=%08x\n",
                         scenario,before.seg[SEG_CS].selector,before.eip,m.cpu.cs,m.cpu.pc,m.cpu.eflags,
                         after.seg[SEG_CS].selector,after.eip,after.eflags);
            throw;
        }
        if (from_task && !(after.eflags&vm)) {
            // Entry to the monitor: the ring-0 stack from the TSS, holding the
            // task's four data segments above its SS:ESP, EFLAGS, CS and EIP.
            const uint32_t sp=after.gpr[REG_ESP];
            check(after.seg[SEG_SS].selector==0x10 && sp>=top-40 && sp<top,"V86 exit did not take the TSS stack");
            for (uint32_t a=sp;a<top;++a) if (bus.ram[a]!=m.mem.ram[a]) {
                std::fprintf(stderr,"V86 frame[%05x] %02x (RTL) != %02x (Pentium), vector at %08x\n",
                             a,m.mem.ram[a],bus.ram[a],after.eip);
                throw std::runtime_error("the V86 frame on the ring-0 stack differs from Pentium");
            }
        }
        if (finished(after)) break;
    }
    check(seen==expected && interrupted==plain,"the RTL's V86 events differ from the oracle's");
    // The monitor's seven port transfers, then the task's.
    if (!(m.mem.ports==bus.ports && bus.ports.size()==7+(paged ? 4 : 1))) {
        for (const auto &x:m.mem.ports) std::fprintf(stderr,"RTL port %04x size %u data %x write %d\n",x.address,x.size,x.data,x.write);
        for (const auto &x:bus.ports) std::fprintf(stderr,"Pentium port %04x size %u data %x write %d\n",x.address,x.size,x.data,x.write);
        throw std::runtime_error("the ports a V86 task reached differ from Pentium");
    }
    m.memory_matches(__func__,bus.ram.data(),Example{});   // what the program left in memory, before and after a flush
}

void v86_suite(Oracle &ref,Memory &bus) {
    unsigned cases=0;
    for (unsigned scenario:{0u,1u,2u,3u}) {
        try { v86_monitor(ref,bus,scenario); }
        catch (...) { std::fprintf(stderr,"V86 monitor scenario %u\n",scenario); throw; }
        ++cases;
    }
    std::printf("{\"v86_monitor\":%u}\n",cases);
}
