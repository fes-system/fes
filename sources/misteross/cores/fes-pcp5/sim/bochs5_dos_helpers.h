// Small original-instruction programs around the FreeDOS build-2046 paths.
void dos_helpers(Oracle &ref,Memory &bus) {
    const Bytes segments={0xb8,0,0x20,0x8e,0xd0,0xb8,0,0x10,0x8e,0xd8,0xb0,0,0x3c,1};
    unsigned runs=0,faults=0;
    auto run=[&](HelperCase &h) {
        if (!h.fault && !h.stop) h.stop=h.code.size();
        try { run_helper(ref,bus,h); }
        catch (...) {
            std::fprintf(stderr,"FreeDOS helper case %u stopped at expected IP %04x vector %u; final bytes",runs,h.stop,h.fault);
            for (size_t i=h.code.size()>12 ? h.code.size()-12 : 0;i<h.code.size();++i) std::fprintf(stderr," %02x",h.code[i]);
            std::fputc('\n',stderr); throw;
        }
        ++runs; faults+=bool(h.fault);
    };
    auto little=[](uint32_t v,unsigned n) { Bytes b; while (n--) { b.push_back(v); v>>=8; } return b; };
    // The Windows loader probes the shared x87 in real mode through both
    // memory and AX. Check control changes and implicit SS as well.
    {
        HelperCase h; h.code=segments;
        mov32(h.code,REG_ESI,0x720);
        mov32(h.code,REG_EBP,0x100);
        h.code.insert(h.code.end(),{0xdb,0xe3,0x9b,              // FNINIT; FWAIT
                                  0xdd,0x3c,0xd9,0x7c,0x02,  // FNSTSW [SI]; FNSTCW [SI+2]
                                  0xd9,0x6c,0x04,0xd9,0xe8,  // FLDCW [SI+4]; FLD1
                                  0xdf,0xe0,0xd9,0x5a,0x08,  // FNSTSW AX; FSTP [BP+SI+8]
                                  0x3e,0x67,0x66,0xd9,0x7e,0x06}); // FNSTCW DS:[ESI+6]
        h.initial_memory={{0x10724,{0x7f,0x0b}}};
        run(h);
    }
    {
        HelperCase h; h.code=segments;
        h.code.insert(h.code.end(),{0x0f,0x20,0xc0,0x0c,0x04,0x0f,0x22,0xc0}); // CR0.EM = 1
        h.code.insert(h.code.end(),{0xdb,0xe3});
        h.delivered_vector=7; h.handler_linear=bios+0x800; h.stop=0x800;
        h.initial_memory={{7*4,{0,8,0,0xf0}}};
        run(h);
    }
    for (bool stack:{false,true}) {
        HelperCase h; h.code=segments;
        if (stack) h.code.push_back(0x36);
        h.code.insert(h.code.end(),{0xd9,0x3e,0xff,0xff}); // FNSTCW [FFFFh]
        h.delivered_vector=stack ? 12 : 13; h.handler_linear=bios+0x800; h.stop=0x800;
        h.initial_memory={{4*h.delivered_vector,{0,8,0,0xf0}}};
        run(h);
    }
    {
        HelperCase h; h.code=segments;
        h.code.insert(h.code.end(),{0x0f,0x01,0x16,0,0x10, // LGDT [1000h]
                                  0x0f,0x01,0x1e,6,0x10, // LIDT [1006h]
                                  0x0f,0x01,0x06,0,0x13, // SGDT [1300h]
                                  0x67,0x0f,0x01,0x0d,8,0x13,0,0}); // SIDT [00001308h]
        h.initial_memory={{0x11000,{0x34,0x12,0x21,0x43,0x65,0,0x78,0x56,0xef,0xcd,0xab,0}}};
        run(h);
    }
    // WIN sets a bit in a real-mode word. Large immediates must stay within
    // that word, and a second BTS must return the old set bit in CF.
    for (uint8_t index:{1,0x31}) {
        HelperCase h; h.code=segments;
        h.code.insert(h.code.end(),{0x0f,0xba,0x2e,0x2a,0x07,index,0x9c,0x5a,
                                  0xf0,0x0f,0xba,0x2e,0x2a,0x07,index});
        h.initial_memory={{0x1072a,{0x04,0x91,0x40,0x80}}};
        run(h);
    }
    {
        HelperCase h; h.code=segments;
        mov32(h.code,REG_EBX,0x700);
        mov32(h.code,REG_ECX,0x10);
        // BTS dword [EBX+ECX*2+10h], 3Fh.
        h.code.insert(h.code.end(),{0x67,0x66,0x0f,0xba,0x6c,0x4b,0x10,0x3f});
        h.initial_memory={{0x10730,{0x04,0x91,0x40,0x00,0x01,0x02,0x03,0x04}}};
        run(h);
    }
    // MS-DOS IO.SYS executes AAD 10 during startup. Check other radices,
    // modulo-256 wrap, flags and preservation of the upper half of EAX.
    for (auto [ax,base]:std::array<std::pair<uint16_t,uint8_t>,5>{{
            {0x0909,10},{0x1906,10},{0x01fa,10},{0x0201,0},{0x02ff,0xd1}}}) {
        HelperCase h; h.code=segments;
        mov32(h.code,REG_EAX,0x89ab0000|ax);
        h.code.insert(h.code.end(),{0xd5,base});
        run(h);
    }
    // The startup character table uses CS:XLAT. Check the segment override,
    // unsigned AL, 16-bit address wrap, and an address-size override.
    for (bool code_table:{false,true}) {
        HelperCase h; h.code=segments;
        mov32(h.code,REG_EAX,0xabcd4080);
        mov32(h.code,REG_EBX,code_table ? 0x220 : 0xcafefff0);
        if (code_table) h.code.insert(h.code.end(),{0x2e,0x67});
        h.code.push_back(0xd7);
        h.initial_memory={{code_table ? bios+0x2a0 : 0x10070,{0x5e}}};
        run(h);
    }
    // HIMEM uses ROL AX,CL. Also exercise ROR, the zero-count no-op, full
    // rotations, and register aliasing at all three operand sizes.
    for (unsigned width:{1u,2u,4u}) for (bool right:{false,true}) {
        for (unsigned count:{0u,1u,3u,16u,31u,32u}) {
            HelperCase h; h.code=segments;
            mov32(h.code,REG_EAX,0x89ab93e1); mov32(h.code,REG_ECX,count);
            h.code.push_back(0xf9);
            if (width==4) h.code.push_back(0x66);
            h.code.insert(h.code.end(),{uint8_t(width==1 ? 0xd2 : 0xd3),
                                       uint8_t(0xc0|(unsigned(right)<<3)|(width==1 ? 4 : 0))});
            if ((count&31)>1) h.flags_mask&=~(1u<<11); // OF is undefined.
            run(h);
        }
    }
    // DOS launches WIN through an ES override and a 32-bit direct address.
    {
        HelperCase h; h.code=segments;
        h.code.insert(h.code.end(),{0xb8,0,0x30,0x8e,0xc0}); // ES = 3000h
        mov32(h.code,REG_EAX,0x4a19205b);
        h.code.insert(h.code.end(),{0x26,0x67,0x66,0x87,0x05,0x34,0,0,0});
        h.code.insert(h.code.end(),{0x26,0x67,0x66,0xa3,0x34,0,0,0});
        mov32(h.code,REG_EAX,0);
        h.code.insert(h.code.end(),{0x26,0x67,0x66,0xa1,0x34,0,0,0});
        mov32(h.code,REG_EBX,0x220);
        h.code.insert(h.code.end(),{0x26,0x67,0x66,0x89,0x5b,0x06});
        h.code.insert(h.code.end(),{0x26,0x67,0x66,0x8b,0x43,0x06});
        h.initial_memory={{0x30034,little(0x9fe5b653,4)}};
        run(h);
    }
    {
        HelperCase h; h.code=segments;
        mov32(h.code,REG_EAX,0x90000007);
        mov32(h.code,REG_EDI,0x720);
        mov32(h.code,REG_EBX,0x100);
        h.code.insert(h.code.end(),{0x67,0x66,0x03,0x07, // ADD EAX, [EDI]
                                  0x67,0x66,0x83,0x44,0x5f,0x10,0xfe}); // ADD dword [EDI+EBX*2+10h], -2
        h.initial_memory={{0x10720,little(0x7ffffff9,4)},{0x10930,little(0x80000001,4)}};
        run(h);
    }
    // The address override selects ECX in JECXZ and LOOP, including a
    // decrement across a 16-bit boundary. The branch records its path in BX.
    for (uint8_t op:{0xe0,0xe1,0xe2,0xe3}) for (unsigned count:{0u,1u,0x10000u,0x10001u}) {
        HelperCase h; h.code=segments;
        mov32(h.code,REG_ECX,count);
        h.code.insert(h.code.end(),{0xbb,0x00,0x00,0x67,op,0x01,0x43});
        run(h);
    }
    for (bool wide:{false,true}) {
        unsigned size=wide ? 4 : 2;
        auto prefix=[&](Bytes &b) { if (wide) b.push_back(0x66); };
        for (bool immediate:{false,true}) for (unsigned sp:{0x700fu,65536-size,0xffffu}) {
            HelperCase h; h.code=segments; mov32(h.code,REG_ESP,0xad2e0000|sp);
            h.initial_memory.push_back({0x20000+sp,little(0x390,size)});
            h.stop=h.code.size(); prefix(h.code); h.code.push_back(immediate ? 0xc2 : 0xc3);
            if (immediate) h.code.insert(h.code.end(),{2,0}); // actual RET 2 at 8FD3:C717
            if (sp==0xffff) h.fault=12;
            else { h.stop=0x391; h.transfer_at=0x390; h.transfer={0x43,0xf4}; }
            run(h);
        }
        if (wide) {
            HelperCase h; h.code=segments; mov32(h.code,REG_ESP,0x7100);
            h.initial_memory.push_back({0x27100,little(0x10007,4)});
            h.stop=h.code.size(); h.fault=13; h.code.insert(h.code.end(),{0x66,0xc2,0xfa,0xff}); run(h);
        }
        for (unsigned seg:{0u,2u,3u,4u,5u}) {
            for (unsigned offset:{0x730fu,65536-size,65535u,65535-size}) {
                HelperCase h; h.code=segments; mov32(h.code,REG_EBX,0xa1230000|offset);
                mov32(h.code,REG_EDX,0x503a92bc); h.stop=h.code.size();
                h.initial_memory={{0x10000+offset,little(0xb5167342,size)},{0x10000+((offset+size)&65535),little(0x3000,2)}};
                unsigned opcode=seg==0 ? 0xc4 : seg==3 ? 0xc5 : seg==2 ? 0xb2 : seg==4 ? 0xb4 : 0xb5;
                prefix(h.code); if (seg!=0 && seg!=3) h.code.push_back(0x0f);
                h.code.insert(h.code.end(),{uint8_t(opcode),0x17});
                if (offset==65535 || offset==65535-size) h.fault=13;
                else {
                    h.code.insert(h.code.end(),{0x8c,uint8_t(0xc0+(seg<<3)+REG_ECX)});
                    const unsigned pre[]={0x26,0x2e,0x36,0x3e,0x64,0x65};
                    h.code.insert(h.code.end(),{uint8_t(pre[seg]),0xa0,0x01,0x02});
                    h.initial_memory.push_back({0x30201,{0x5e}}); h.stop=h.code.size();
                }
                run(h);
            }
        }
        {
            HelperCase h; h.code=segments;
            for (unsigned r=0;r<8;++r) mov32(h.code,r,0xa143def2u^(0x19070d25u*r));
            for (unsigned r:{0u,1u,4u,7u}) {
                prefix(h.code); h.code.push_back(0x90+r);
                prefix(h.code); h.code.insert(h.code.end(),{0x87,uint8_t(0xc0+(r<<3)+REG_EAX)});
            }
            h.code.insert(h.code.end(),{0x86,0xe0,0x86,0xec,0x86,0xc0}); // AL/AH, AH/CH, identical
            run(h);
        }
        for (unsigned sp:{0x740fu,4u,65536-size}) {
            HelperCase h; h.code=segments; mov32(h.code,REG_ESP,0xaaa10000|sp);
            mov32(h.code,REG_EBP,0xeeee4000); mov32(h.code,REG_EDI,0xbadf0300);
            prefix(h.code); h.code.insert(h.code.end(),{0xff,0x73,0xf8}); // PUSH [SS:BP+DI-8]
            prefix(h.code); h.code.insert(h.code.end(),{0x8f,0x06,0x11,0x76}); // POP [DS:7611]
            mov32(h.code,REG_EAX,0x21abc771);
            prefix(h.code); h.code.insert(h.code.end(),{0xff,0xf0}); // PUSH AX or EAX
            prefix(h.code); h.code.insert(h.code.end(),{0x8f,0xc4}); // POP SP/ESP wins over increment
            run(h);
        }
        for (bool pop:{false,true}) for (bool stack_fault:{false,true}) {
            HelperCase h; h.code=segments;
            unsigned sp=stack_fault ? (pop ? 65535 : size-1) : 0x7110;
            mov32(h.code,REG_ESP,0xa9bd0000|sp);
            h.stop=h.code.size(); h.fault=stack_fault ? 12 : 13;
            prefix(h.code); h.code.insert(h.code.end(),{uint8_t(pop ? 0x8f : 0xff),uint8_t(pop ? 0x06 : 0x36),
                                                       uint8_t(stack_fault ? 0x2f : 0xff),uint8_t(stack_fault ? 0x74 : 0xff)});
            run(h);
        }
    }
    for (unsigned cc=0;cc<16;++cc) {
        HelperCase h; h.code=segments;
        mov32(h.code,REG_EBX,0x971a776f);
        for (auto [a,b] : {std::pair<unsigned,unsigned>{0,0},{0,1},{0x80,1},{0x7f,0xff}}) {
            h.code.insert(h.code.end(),{0xb0,uint8_t(a),0x3c,uint8_t(b),
                0x0f,uint8_t(0x90+cc),0xc4,0x0f,uint8_t(0x90+cc),0x07,0xf8,0xf5,0xf9,0xf5});
        }
        run(h);
    }
    for (unsigned width:{1u,2u,4u}) {
        HelperCase h; h.code=segments;
        mov32(h.code,REG_EBX,0x2194733f); h.initial_memory={{0x1733f,{0xe2,0x8f,0x61,0x90}}};
        for (uint8_t fn:{uint8_t(2),uint8_t(4),uint8_t(5)}) {
            mov32(h.code,REG_EAX,0x30009283); mov32(h.code,REG_EDX,0xb9184321);
            if (width==4) h.code.push_back(0x66);
            h.code.insert(h.code.end(),{uint8_t(width==1 ? 0xf6 : 0xf7),uint8_t((fn<<3)|7)});
        }
        h.flags_mask=~uint32_t(0x4|0x10|0x40|0x80); // PF AF ZF SF undefined by MUL/IMUL
        run(h);
    }
    for (bool wide:{false,true}) for (unsigned seg:{0u,0x26u,0x2eu,0x36u,0x3eu,0x64u,0x65u}) {
        HelperCase h; h.code=segments;
        mov32(h.code,REG_EBX,0x7895602f); mov32(h.code,REG_EBP,0x30d16040);
        mov32(h.code,REG_ESI,0x242c0003); mov32(h.code,REG_EDI,0x41581040);
        for (unsigned mod=0;mod<3;++mod) for (unsigned rm=0;rm<8;++rm) {
            if (seg) h.code.push_back(seg);
            if (wide) h.code.push_back(0x66);
            h.code.insert(h.code.end(),{0x8d,uint8_t((mod<<6)|(REG_EAX<<3)|rm)});
            if (mod==1) h.code.push_back(0xfc);
            if (mod==2 || (mod==0 && rm==6)) h.code.insert(h.code.end(),{0x0f,0x60});
        }
        h.code.insert(h.code.end(),{0x8d,0x7b,0xfc}); // 8FD3:9C6A LEA DI,[BP+DI-4]
        if (wide) h.code.push_back(0x66);
        h.code.insert(h.code.end(),{0x8d,0x06,0xff,0xff});
        // Actual effective 0xffff can be computed at either width, without a data load.
        h.no_data_lines={0x1fff0u,0x2fff0u};
        for (unsigned rm:{0xc0u,0xe0u,0xe7u}) {
            if (seg) h.code.push_back(seg);
            h.code.insert(h.code.end(),{0x84,uint8_t(rm)});
            if (seg) h.code.push_back(seg);
            if (wide) h.code.push_back(0x66);
            h.code.insert(h.code.end(),{0x85,uint8_t(rm)});
        }
        run(h);
    }
    for (bool wide:{false,true}) {
        // LEA with a register operand is undefined: #UD through the vector table.
        HelperCase f; f.code=segments;
        f.delivered_vector=6; f.handler_linear=bios+0x800; f.stop=0x800;
        f.initial_memory={{4*f.delivered_vector,{0,8,0,0xf0}}};
        if (wide) f.code.push_back(0x66);
        f.code.insert(f.code.end(),{0x8d,0xc3}); run(f);
        HelperCase u; u.code=segments;
        u.code.push_back(0x67); if (wide) u.code.push_back(0x66);
        u.code.insert(u.code.end(),{0x8d,0x4c,0x98,0xf8}); run(u);
    }

    // CS points into ordinary RAM in the FreeDOS keyboard routine.
    for (unsigned width:{1u,2u,4u}) for (bool high:{false,true}) {
        if (width!=1 && high) continue;
        for (unsigned seg:{0u,0x26u,0x2eu,0x36u,0x3eu,0x64u,0x65u}) {
            HelperCase h; h.code=segments; mov32(h.code,REG_EBX,0xb431612f); mov32(h.code,REG_ESI,0x65330100);
            mov32(h.code,REG_EAX,0xacd7e259); unsigned site=h.code.size();
            h.code.insert(h.code.end(),{0xea,0,0,0,0x30}); h.stop=site+5;
            Bytes body; if (seg) body.push_back(seg); if (width==4) body.push_back(0x66);
            // Also use BX as the exchanged register and EA base at word/dword widths.
            unsigned field=width!=1 ? REG_EBX : high ? 4 : 0;
            body.insert(body.end(),{uint8_t(width==1 ? 0x86 : 0x87),uint8_t(0x40|(field<<3)),0xe0,0xea,uint8_t(h.stop),0,0,0xf0});
            h.initial_memory.push_back({0x30000,body});
            for (unsigned base:{0u,0x10000u,0x20000u,0x30000u}) h.initial_memory.push_back({base+0x620f,little(0x5fe4ad37u^(base>>8),4)});
            run(h);
        }
        if (width>1) for (unsigned seg:{0x36u,0x3eu}) {
            HelperCase h; h.code=segments; mov32(h.code,REG_EAX,0x12345678);
            h.stop=h.code.size();h.fault=seg==0x36 ? 12 : 13;
            h.code.push_back(seg); if (width==4) h.code.push_back(0x66);
            h.code.insert(h.code.end(),{0x87,0x06,0xff,0xff});run(h);
        }
    }
    for (unsigned width:{1u,2u,4u}) for (unsigned kind:{0u,1u,2u,3u,4u,5u,7u}) {
        for (unsigned mode:{0u,1u,2u}) for (unsigned count:{0u,1u,3u,31u,32u,33u}) {
            if ((mode==0 && count!=1) || (kind<4 && mode!=0)) continue;
            HelperCase h; h.code=segments;
            mov32(h.code,REG_EBP,0x73264113); mov32(h.code,REG_ECX,0xe17500|count);
            h.code.push_back(0xf9);
            if (mode!=0 && (count&31)==0) {
                h.read_intent_ip=h.code.size(); h.read_intent_addr=0x2410f; h.read_intent_size=width;
            }
            if (width==4) h.code.push_back(0x66);
            unsigned op=mode==0 ? 0xd0 : mode==1 ? 0xd2 : 0xc0;
            h.code.insert(h.code.end(),{uint8_t(op+(width!=1)),uint8_t(0x46|(kind<<3)),0xfc});
            if (mode==2) h.code.push_back(count);
            h.initial_memory={{0x2410f,little(0x926baced,4)}};
            if (kind>=4 && (count&31)) {
                h.flags_mask&=~0x10u; // AF is undefined after a nonzero shift
                if ((count&31)!=1) h.flags_mask&=~0x800u;
                if (kind!=7 && (count&31)>=width*8) h.flags_mask&=~1u;
            }
            run(h);
        }
        if (width>1) for (unsigned seg:{0x36u,0x3eu}) {
            HelperCase f; f.code=segments; f.stop=f.code.size();f.fault=seg==0x36 ? 12 : 13;
            f.code.push_back(seg);if (width==4) f.code.push_back(0x66);
            f.code.insert(f.code.end(),{0xd1,uint8_t(0x06 | (kind<<3)),0xff,0xff});run(f);
        }
    }
    for (unsigned op:{0x27u,0x2fu}) for (unsigned af:{0u,16u}) for (unsigned cf:{0u,1u}) {
        HelperCase h; h.code=segments; mov32(h.code,REG_EAX,0x7f563412); h.flags_mask=~0x800u;
        for (unsigned al=0;al<256;++al) {
            // SAHF supplies both input BCD flags independently of AL.
            h.code.insert(h.code.end(),{0xb4,uint8_t(af|cf|0xc4),0x9e,0xb0,uint8_t(al)});
            if (al&1) h.code.push_back(0x66);
            h.code.push_back(op);
        }
        run(h);
    }
    for (bool memory:{false,true}) for (bool wide:{false,true}) {
        for (unsigned bits:{0u,2u,4u,8u,14u}) {
            HelperCase h; h.code=segments; mov32(h.code,REG_EAX,0x89ab0000|bits);
            mov32(h.code,REG_EDX,0xae7b0934); mov32(h.code,REG_EBX,0xcf13401f);
            h.initial_memory={{0x1401f,little(0x76540000|bits,4)}};
            if (wide) h.code.push_back(0x66);
            h.code.insert(h.code.end(),{0x0f,0x01,uint8_t(memory ? 0x37 : 0xf0)});
            if (wide) h.code.push_back(0x66);
            h.code.insert(h.code.end(),{0x0f,0x01,uint8_t(memory ? 0x27 : 0xe2)});
            if (memory) h.code.insert(h.code.end(),{0x66,0x8b,0x17}); // following two bytes must survive SMSW
            run(h);
        }
    }
    for (unsigned field:{4u,6u}) for (unsigned seg:{0x36u,0x3eu}) {
        HelperCase f; f.code=segments; f.stop=f.code.size();f.fault=seg==0x36 ? 12 : 13;
        f.code.insert(f.code.end(),{uint8_t(seg),0x66,0x0f,0x01,uint8_t((field<<3)|6),0xff,0xff});run(f);
    }
    for (bool wide:{false,true}) for (unsigned mod:{0u,1u,2u}) {
        HelperCase h; h.code=segments;
        for (unsigned i=0;i<8;++i) mov32(h.code,i,0x98654321u+0x10a7d531u*i);
        for (unsigned rm=0;rm<8;++rm) for (unsigned sib=0;sib<(rm==4 ? 256u : 1u);++sib) {
            // Use different prefix orders, including the real HIMEMX LEA.
            if (sib&1) h.code.push_back(0x64);
            if (wide && !(sib&2)) h.code.push_back(0x66);
            h.code.push_back(0x67);
            if (wide && (sib&2)) h.code.push_back(0x66);
            unsigned dest=(sib+rm)&7;
            h.code.insert(h.code.end(),{0x8d,uint8_t((mod<<6)|(dest<<3)|rm)});
            if (rm==4) h.code.push_back(sib);
            if (mod==1) h.code.push_back(0xf9);
            if (mod==2 || (mod==0 && ((rm==4 ? sib&7 : rm)==5)))
                 h.code.insert(h.code.end(),{0x8f,0x53,0xee,0xa1});
        }
        h.code.insert(h.code.end(),{0x67,0x66,0x8d,0x04,0x11,0x67,0x90}); run(h);
    }
    for (unsigned width:{1u,2u,4u}) for (bool down:{false,true}) {
        for (unsigned repeat:{0u,0xf2u,0xf3u}) for (unsigned count:{0u,1u,3u}) {
            HelperCase h; h.code=segments; mov32(h.code,REG_ECX,count);
            mov32(h.code,REG_ESI,count ? 0x5010 : 0x110000); mov32(h.code,REG_EDI,count ? 0x7050 : 0x220000);
            if (!repeat && !count) continue;
            h.initial_memory={{0x15008,little(0xe24b5ac4,4)},{0x1500c,little(0x1143ea73,4)},
                              {0x15010,little(0xb5e1690a,4)},{0x15014,little(0x7f9bd2ae,4)}};
            h.code.push_back(down ? 0xfd : 0xfc);
            if (repeat) h.code.push_back(repeat);
            h.code.push_back(0x67); if (width==4) h.code.push_back(0x66);
            h.code.push_back(width==1 ? 0xa4 : 0xa5);run(h);
        }
        for (unsigned source_seg:{0u,0x36u}) for (bool source:{false,true}) for (bool partial:{false,true}) {
            HelperCase h;h.code=segments;mov32(h.code,REG_ESP,0x7000);mov32(h.code,REG_ECX,partial ? 2 : 1);
            unsigned bad=partial ? (down ? 0 : 0x10000-width) : 0x10000;
            mov32(h.code,REG_ESI,source ? bad : 0x6110);
            mov32(h.code,REG_EDI,source ? 0x7210 : bad);
            h.delivered_vector=source && source_seg ? 12 : 13;
            h.initial_memory={{4*h.delivered_vector,{0x00,0x08,0,0}},
                              {0x800,{0x66,uint8_t(source ? 0xbe : 0xbf),0x40,0x51,0,0,0xcf}}};
            h.code.push_back(down ? 0xfd : 0xfc);
            if (source_seg) h.code.push_back(source_seg);
            h.code.push_back(0xf3); h.code.push_back(0x67); if (width==4) h.code.push_back(0x66);
            h.code.push_back(width==1 ? 0xa4 : 0xa5);run(h);
        }
    }
    // HIMEMX uses #GP to briefly enter protected mode, cache a 4 GiB DS/ES
    // limit, restore real mode/segment selectors and restart the same REP MOVS.
    {
        HelperCase h;
        mov32(h.code,REG_ESP,0x7000); mov32(h.code,REG_ESI,0x2fffe);
        mov32(h.code,REG_EDI,0x4a00f); mov32(h.code,REG_ECX,3);
        h.delivered_vector=13;
        h.initial_memory={{0x34,{0,8,0,0}},{0x910,{15,0,0,9,0,0}},
                          {0x908,{0xff,0xff,0,0,0,0x93,0xcf,0}},
                          {0x2fffe,{0x23,0xf4,0xd9,0x57,0x8a,0xae,0x32,0xb4,0x64,0x85,0x75,0xe9}},
                          {0x800,{0x1e,0x06,0x66,0x50,0x2e,0x0f,0x01,0x16,0x10,0x09,
                                  0x0f,0x20,0xc0,0x40,0x0f,0x22,0xc0,0xeb,0x00,0xba,8,0,0x48,
                                  0x8e,0xda,0x8e,0xc2,0x0f,0x22,0xc0,0x66,0x58,0x07,0x1f,0xcf}}};
        h.code.insert(h.code.end(),{0xf3,0x67,0x66,0xa5,0x67,0x90});run(h);
    }
    // Includes FreeCOM's ES:MOV DX,AX at upper-memory C993:0930.
    for (unsigned seg:{0x26u,0x2eu,0x36u,0x3eu,0x64u,0x65u}) for (bool wide:{false,true}) {
        HelperCase h;h.code=segments;
        for (unsigned r=0;r<8;++r) mov32(h.code,r,0xe7124bc9u*r+0x851239efu);
        for (unsigned op:{0x88u,0x89u,0x8au,0x8bu,0x01u,0x13u,0x2au,0x31u,0x39u,0x84u,0x85u,
                          0xfeu,0xffu,0xf6u,0xf7u,0x80u,0x81u,0x83u}) {
            unsigned field=(op==0xfe || op==0xff) ? 1 : (op==0xf6 || op==0xf7) ? 2 : op&7;
            if (wide && (op&1)) h.code.push_back(0x66);
            h.code.insert(h.code.end(),{uint8_t(seg),uint8_t(op),uint8_t(0xc0|(field<<3)|((op>>1)&7))});
            if (op==0x80 || op==0x83) h.code.push_back(0xff);
            if (op==0x81) {
                h.code.insert(h.code.end(),{0x0a,0xc1}); if (wide) h.code.insert(h.code.end(),{0xe1,0x13});
            }
        }
        h.code.insert(h.code.end(),{0x26,0x89,0xc2});run(h);
    }
    // CWSDPMI probes ID and AC by complementing a stack EFLAGS image.
    for (bool wide:{false,true}) for (unsigned action=0;action<4;++action) {
        for (bool immediate:{false,true}) for (bool alias:{false,true}) {
            HelperCase h; h.code=segments;
            // Only CF is specified by the bit-string instructions.
            h.flags_mask&=~0x8d4u;
            for (unsigned index:{0u,15u,16u,21u,31u,32u,63u,0xffffffe1u}) {
                mov32(h.code,REG_EAX,alias ? index : 0xafe04282u);
                const unsigned src=alias ? REG_EAX : REG_ESI;
                if (!alias) mov32(h.code,src,index);
                // 67 and a segment override have no effect on a ModR/M register.
                h.code.insert(h.code.end(),{0x67,0x2e});
                if (wide) h.code.push_back(0x66);
                h.code.insert(h.code.end(),{0x0f,uint8_t(immediate ? 0xba : 0xa3+(action<<3)),
                    uint8_t(0xc0+8*(immediate ? action+4 : src)+REG_EAX)});
                if (immediate) h.code.push_back(index);
            }
            run(h);
        }
    }
    for (unsigned bit:{18u,21u}) {
        HelperCase h; h.code=segments; mov32(h.code,REG_ESI,bit); mov32(h.code,REG_ESP,0x12347000);
        // Original CWSDPMI image 2D92-2DAD toggles, observes and restores EFLAGS.
        h.code.insert(h.code.end(),{0x66,0x9c,0x66,0x58,0x66,0x8b,0xd8,0x66,0x0f,0xbb,0xf0,
                                    0x66,0x50,0x66,0x9d,0x66,0x9c,0x66,0x58,0x66,0x33,0xc3,
                                    0x66,0x53,0x66,0x9d,0x66,0x0f,0xa3,0xf0});
        run(h);
    }
    for (uint32_t leaf:{0u,1u,2u,0x80000000u,0xffffffffu}) for (bool prefixes:{false,true}) {
        HelperCase h; h.code=segments;
        mov32(h.code,REG_EBX,0x85e71079); mov32(h.code,REG_ECX,0x3a90c154);
        mov32(h.code,REG_EDX,0x932ffb01); mov32(h.code,REG_EAX,leaf);
        if (leaf) h.cpuid_features_ip=h.code.size();
        if (prefixes) h.code.insert(h.code.end(),{0x26,0x67,0x66});
        h.code.insert(h.code.end(),{0x0f,0xa2});
        run(h);
    }
    std::printf("{\"status\":\"pass\",\"post_banner_programs\":%u,\"precise_faults\":%u}\n",runs,faults);
}
