/* SPDX-License-Identifier: BSD-3-Clause */
#include "nano_program.h"
#include "nano_configuration.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>
#include <stdlib.h>
#include <errno.h>

struct fixture {
    struct fes_nano_program program;
    struct fes_nano_configuration configuration;
    struct fes_nano_bridges bridges;
    uint8_t wire[FES_NANO_PROGRAM_HEADER_BYTES],context[32];
    unsigned valid,reset,reads,guards,read_failure,guard_failure,changing;
    unsigned checks,completions,expected_role;
    uint8_t rom_wire[FES_NANO_PROGRAM_ROM_HEADER_BYTES];
    unsigned rom_reads,rom_fault;
};
static void put32(uint8_t *p,uint32_t v)
{ for(unsigned i=0;i<4;i++)p[i]=(uint8_t)(v>>(8*i)); }
static void put64(uint8_t *p,uint64_t v)
{ for(unsigned i=0;i<8;i++)p[i]=(uint8_t)(v>>(8*i)); }
static int owns(void *p,uint64_t owner,uint64_t epoch)
{ return ((struct fixture *)p)->valid && owner==17 && epoch==9; }
static int reset(void *p,uint32_t *v) { *v=((struct fixture *)p)->reset;return 0; }
static int masters(void *p) { return ((struct fixture *)p)->valid; }
static int stop(void *p) { (void)p;return 0; }
static int disable(void *p,uint32_t mask,unsigned fabric)
{ assert(mask==2 && fabric==FES_NANO_FABRIC_ABSENT);((struct fixture *)p)->reset|=mask;return 0; }
static int enable(void *p,uint32_t mask,unsigned fabric)
{ assert(mask==2 && fabric==FES_NANO_FABRIC_ABSENT);((struct fixture *)p)->reset&=~mask;return 0; }
static int guard(void *p,uint64_t owner,uint64_t generation)
{
    struct fixture *f=p;f->guards++;
    return !f->valid || f->reset!=15 || owner!=17 || generation!=f->bridges.state.generation ||
           f->guards==f->guard_failure ? -1 : 0;
}
static int read_header(void *p,uint8_t result[FES_NANO_PROGRAM_HEADER_BYTES])
{
    struct fixture *f=p;f->reads++;
    if(f->reads==f->read_failure)return -1;
    memcpy(result,f->wire,sizeof(f->wire));
    if(f->changing && f->reads==2)result[f->changing==2 ? FES_NANO_PROGRAM_ROLE_OFFSET : 120]^=1;
    return 0;
}
static int read_rom_header(void *p,uint8_t result[FES_NANO_PROGRAM_ROM_HEADER_BYTES])
{
    struct fixture *f=p;f->rom_reads++;
    if(f->rom_fault==f->rom_reads)return -1;
    memcpy(result,f->rom_wire,sizeof(f->rom_wire));
    if(f->rom_fault==3 && f->rom_reads==2)result[56]^=1;
    if(f->rom_fault==4)f->valid=0;
    return 0;
}
static void header(struct fixture *f,uint32_t bytes,unsigned seed)
{
    uint8_t *h=f->wire;memset(h,0,sizeof(f->wire));
    put32(h,FES_NANO_PROGRAM_MAGIC);put32(h+4,1);put32(h+8,sizeof(f->wire));
    put32(h+12,bytes);put32(h+16,64);put32(h+20,(bytes-1)/64+1);
    put64(h+24,17);put64(h+32,f->bridges.state.generation);
    memcpy(h+40,f->context,32);memset(h+72,seed,32);
    for(unsigned i=0;i<16;i++)h[104+i]=(uint8_t)(seed+i);
    memset(h+120,seed+1,32);memset(h+152,seed+2,48);
    for(unsigned i=0;i<(bytes-1)/64+1;i++)memset(h+200+48*i,seed+3+i,48);
}
static int bind(void *p,uint64_t owner,uint64_t generation,uint32_t *bytes)
{
    struct fixture *f=p;
    if(fes_nano_program_capture(&f->program,owner,generation))return -1;
    *bytes=f->program.bytes;return 0;
}
static int check(void *p,uint64_t address,uint32_t bytes,unsigned whole)
{
    struct fixture *f=p;f->checks++;
    assert(address>=0x94800000 && address-0x94800000<512);
    return fes_nano_program_expected(&f->program,(uint32_t)(address-0x94800000),bytes,whole) ? 0 : -1;
}
static int complete(void *p,uint64_t owner,uint64_t generation,unsigned rearmed)
{
    struct fixture *f=p;
    assert(owner==17 && generation==f->program.generation && rearmed==!!f->completions);
    if(f->expected_role) {
        uint32_t role=0,abi=0;
        assert(!fes_nano_program_role(&f->program,&role,&abi) && role==f->expected_role);
        if(role==FES_NANO_PROGRAM_ROLE_COMPUTER)
            assert(abi==FES_NANO_PROGRAM_COMPUTER_ABI && f->program.rom_bytes);
        else {
            assert(abi==(role==FES_NANO_PROGRAM_ROLE_MENU ? FES_NANO_PROGRAM_MENU_ABI :
                         role==FES_NANO_PROGRAM_ROLE_STANDARD ? FES_NANO_PROGRAM_STANDARD_ABI :
                         FES_NANO_PROGRAM_SPECTRUM48_ABI));
            assert(!f->program.rom_bytes && !f->program.rom_offset && !f->program.rom_crc);
        }
    }
    f->completions++;return 0;
}
static void init(struct fixture *f)
{
    memset(f,0,sizeof(*f));f->valid=1;f->reset=15;f->context[0]=0x42;
    struct fes_nano_bridge_ops bridge={f,owns,reset,masters,stop,disable,enable};
    assert(!fes_nano_bridges_init(&f->bridges,bridge,17,9,FES_NANO_FABRIC_ABSENT,1));
    struct fes_nano_program_ops program={f,guard,read_header};
    assert(!fes_nano_program_init(&f->program,program,f->context,512,64,1));
    struct fes_nano_configuration_ops configuration={.context=f,.check=check,.complete=complete,.bind=bind};
    assert(!fes_nano_configuration_init(&f->configuration,&f->bridges,configuration,0x94800000,512,64,1));
    header(f,128,1);
}
static void transfer(struct fixture *f,unsigned rearm)
{
    struct fes_nano_configuration *c=&f->configuration;uint64_t r[4];
    if(rearm)fes_nano_configuration_rearm(c,17,f->bridges.state.generation,0,r);
    else fes_nano_configuration_prepare(c,17,f->bridges.state.generation,0,r);
    assert(!r[0] && (uint32_t)r[1]==(FES_NANO_PROGRAM_BOUND_REPLY|f->program.bytes) && c->bytes==f->program.bytes);
    unsigned reads=f->reads;
    memset(f->wire,0xff,sizeof(f->wire)); /* The secure copy is the authority. */
    assert(!fes_nano_configuration_before(c,FES_NANO_CONFIG_START,0,0,0));
    memset(r,0,sizeof(r));fes_nano_configuration_after(c,FES_NANO_CONFIG_START,r);assert(!r[0]);
    for(uint32_t offset=0;offset<c->bytes;) {
        uint32_t bytes=c->bytes-offset;if(bytes>64)bytes=64;
        assert(!fes_nano_configuration_before(c,FES_NANO_CONFIG_WRITE,0x94800000+offset,bytes,1));
        memset(r,0,sizeof(r));fes_nano_configuration_after(c,FES_NANO_CONFIG_WRITE,r);assert(!r[0]);
        assert(!fes_nano_configuration_before(c,FES_NANO_CONFIG_COMPLETED,0,0,1));
        r[0]=0;r[1]=0x14800000+offset;r[2]=r[3]=0;
        fes_nano_configuration_after(c,FES_NANO_CONFIG_COMPLETED,r);assert(!r[0]);offset+=bytes;
    }
    assert(!fes_nano_configuration_before(c,FES_NANO_CONFIG_ISDONE,0,0,1));
    memset(r,0,sizeof(r));fes_nano_configuration_after(c,FES_NANO_CONFIG_ISDONE,r);
    assert(!r[0] && c->finished && !c->failed && !c->pending && c->completed==c->bytes && f->reads==reads);
    struct fes_nano_bridge_snapshot open;struct fes_nano_bridge_closure closed;
    assert(!fes_nano_bridges_open(&f->bridges,17,f->bridges.state.generation,2,&open));
    assert(!fes_nano_bridges_close(&f->bridges,17,open.generation,0,1,&closed));
}
static void rom_request(struct fixture *f,unsigned bytes)
{
    init(f);header(f,132,1);put32(f->wire+4,2);
    f->program.maximum=FES_NANO_PROGRAM_MAX_BYTES;
    put32(f->rom_wire,FES_NANO_PROGRAM_ROM_MAGIC);put32(f->rom_wire+4,1);
    put32(f->rom_wire+8,sizeof(f->rom_wire));put32(f->rom_wire+12,192);
    put32(f->rom_wire+16,bytes);put32(f->rom_wire+20,0x12345678);
    memset(f->rom_wire+24,7,32);memset(f->rom_wire+56,8,48);
    assert(!fes_nano_program_enable_rom(&f->program,read_rom_header));
    assert(fes_nano_program_enable_rom(&f->program,read_rom_header));
}
static void rom_cases(void)
{
    for(unsigned size=4096;size<=8192;size+=4096) {
        struct fixture f;rom_request(&f,size);
        assert(!fes_nano_program_capture(&f.program,17,1));
        assert(f.program.bound && f.program.rom_offset==192 && f.program.rom_bytes==size &&
               f.program.rom_crc==0x12345678 && f.rom_reads==2);
        memset(f.rom_wire,0xff,sizeof(f.rom_wire));
        assert(f.program.rom_header[24]==7 && f.program.rom_header[56]==8);
        assert(fes_nano_program_enable_rom(&f.program,read_rom_header));
        /* A newer closed scope captures its own ROM; replay cannot. */
        unsigned reads=f.reads;assert(fes_nano_program_capture(&f.program,17,1));assert(f.reads==reads);
    }
    for(unsigned mode=0;mode<16;mode++) {
        struct fixture f;rom_request(&f,4096);
        if(mode<3)f.rom_wire[mode*4]^=1;
        if(mode==3)put32(f.rom_wire+12,128);
        if(mode==4)put32(f.rom_wire+16,4095);
        if(mode==5)memset(f.rom_wire+24,0,32);
        if(mode==6)memset(f.rom_wire+56,0,48);
        if(mode==7)f.rom_wire[104]=1;
        if(mode>=8 && mode<=11)f.rom_fault=mode-7;
        if(mode==12)f.program.maximum=4096;
        if(mode==13)put32(f.wire+4,1); /* No downgrade in a ROM profile. */
        if(mode==14)f.program.read_rom=0; /* No upgrade in a legacy profile. */
        if(mode==15)f.guard_failure=7;
        assert(fes_nano_program_capture(&f.program,17,1) && f.program.failed && !f.program.bound);
        unsigned reads=f.reads,rom_reads=f.rom_reads;
        assert(fes_nano_program_capture(&f.program,17,2) && f.reads==reads && f.rom_reads==rom_reads);
    }
    puts("PASS 18 ROM descriptor capture, profile, span, ownership and retirement cases");
}

static void role_request(struct fixture *f,unsigned role,unsigned bytes,unsigned rom_bytes,unsigned seed)
{
    header(f,bytes,seed);put32(f->wire+4,FES_NANO_PROGRAM_ROLE_VERSION);
    put32(f->wire+FES_NANO_PROGRAM_ROLE_OFFSET,role);
    put32(f->wire+FES_NANO_PROGRAM_ROLE_OFFSET+4,
          role==FES_NANO_PROGRAM_ROLE_MENU ? FES_NANO_PROGRAM_MENU_ABI :
          role==FES_NANO_PROGRAM_ROLE_COMPUTER ? FES_NANO_PROGRAM_COMPUTER_ABI :
          role==FES_NANO_PROGRAM_ROLE_STANDARD ? FES_NANO_PROGRAM_STANDARD_ABI : FES_NANO_PROGRAM_SPECTRUM48_ABI);
    memset(f->rom_wire,0,sizeof(f->rom_wire));f->expected_role=role;
    if(role==FES_NANO_PROGRAM_ROLE_COMPUTER) {
        put32(f->rom_wire,FES_NANO_PROGRAM_ROM_MAGIC);put32(f->rom_wire+4,1);
        put32(f->rom_wire+8,sizeof(f->rom_wire));put32(f->rom_wire+12,(bytes+63U)&~63U);
        put32(f->rom_wire+16,rom_bytes);put32(f->rom_wire+20,0x12345678);
        memset(f->rom_wire+24,7,32);memset(f->rom_wire+56,8,48);
    }
}

static void role_init(struct fixture *f)
{
    init(f);f->program.maximum=FES_NANO_PROGRAM_MAX_BYTES;
    assert(fes_nano_program_enable_roles(&f->program)); /* No implicit ROM callback. */
    assert(!fes_nano_program_enable_rom(&f->program,read_rom_header));
    assert(!fes_nano_program_enable_roles(&f->program));
    assert(fes_nano_program_enable_roles(&f->program));
}

static void role_cases(void)
{
    /* Actual descriptor/configuration/held-bridge engines, injected I/O and
     * digest checks. This does not execute a menu reader or computer ROM FIFO. */
    struct fixture f;role_init(&f);
    for(unsigned cycle=0;cycle<5;cycle++) {
        unsigned role=cycle&1U ? FES_NANO_PROGRAM_ROLE_COMPUTER : FES_NANO_PROGRAM_ROLE_MENU;
        role_request(&f,role,cycle==1?132:128,cycle==1?8192:4096,cycle+1);
        unsigned reads=f.rom_reads;
        transfer(&f,cycle!=0);
        uint32_t observed=0,abi=0;
        assert(!fes_nano_program_role(&f.program,&observed,&abi) && observed==role && f.rom_reads==reads+2);
        assert(fes_nano_program_enable_roles(&f.program));
    }
    for(unsigned mode=0;mode<20;mode++) {
        role_init(&f);role_request(&f,mode==7?FES_NANO_PROGRAM_ROLE_COMPUTER:FES_NANO_PROGRAM_ROLE_MENU,128,4096,1);
        if(mode==0)put32(f.wire+FES_NANO_PROGRAM_ROLE_OFFSET,0);
        if(mode==1)put32(f.wire+FES_NANO_PROGRAM_ROLE_OFFSET,3);
        if(mode==2)put32(f.wire+FES_NANO_PROGRAM_ROLE_OFFSET+4,FES_NANO_PROGRAM_COMPUTER_ABI);
        if(mode==3)put32(f.wire+4,1);
        if(mode==4)put32(f.wire+4,2);
        if(mode==5)f.rom_wire[0]=1;
        if(mode==6)f.rom_wire[127]=1;
        if(mode==7)memset(f.rom_wire,0,sizeof(f.rom_wire));
        if(mode==8)f.wire[296]=1;
        if(mode==9)put64(f.wire+24,18);
        if(mode==10)put64(f.wire+32,2);
        if(mode==11)f.changing=1;
        if(mode>=12 && mode<=15)f.rom_fault=mode-11;
        if(mode==16)f.guard_failure=7;
        if(mode==17)f.program.mixed_roles=0; /* A request cannot opt in. */
        if(mode==18)f.changing=2;
        if(mode==19)put32(f.wire+FES_NANO_PROGRAM_ROLE_OFFSET,FES_NANO_PROGRAM_ROLE_COMPUTER);
        uint64_t reply[4];fes_nano_configuration_prepare(&f.configuration,17,1,0,reply);
        assert(reply[0] && f.configuration.failed && f.bridges.failed && !f.program.bound);
        uint32_t role=99,abi=99;assert(fes_nano_program_role(&f.program,&role,&abi) && role==99 && abi==99);
        unsigned reads=f.reads,rom_reads=f.rom_reads;
        role_request(&f,FES_NANO_PROGRAM_ROLE_MENU,128,0,1);
        fes_nano_configuration_prepare(&f.configuration,17,1,0,reply);
        assert(reply[0] && f.reads==reads && f.rom_reads==rom_reads);
    }
    puts("PASS 5 mixed menu/computer configuration cycles and 20 role capture/retirement failures; no hardware");
}

static struct fes_nano_spectrum48_program trusted_spectrum(const struct fixture *f)
{
    struct fes_nano_spectrum48_program selected={.bytes=128};
    memcpy(selected.package,f->wire+FES_NANO_PROGRAM_PACKAGE,sizeof(selected.package));
    memcpy(selected.build,f->wire+FES_NANO_PROGRAM_BUILD,sizeof(selected.build));
    memcpy(selected.sha256,f->wire+FES_NANO_PROGRAM_SHA256,sizeof(selected.sha256));
    memcpy(selected.sha384,f->wire+FES_NANO_PROGRAM_SHA384,sizeof(selected.sha384));
    memcpy(selected.chunks,f->wire+FES_NANO_PROGRAM_CHUNKS,sizeof(selected.chunks));
    return selected;
}

static void spectrum_cases(void)
{
    struct fixture f;
    role_init(&f);
    role_request(&f,FES_NANO_PROGRAM_ROLE_SPECTRUM48,128,0,9);
    struct fes_nano_spectrum48_program selected=trusted_spectrum(&f);
    assert(!fes_nano_program_enable_spectrum48(&f.program,&selected));
    assert(fes_nano_program_enable_spectrum48(&f.program,&selected));
    assert(f.program.spectrum48==&selected); /* The compiled policy is retained read-only. */
    for(unsigned cycle=0;cycle<4;cycle++) {
        role_request(&f,cycle&1U ? FES_NANO_PROGRAM_ROLE_SPECTRUM48 : FES_NANO_PROGRAM_ROLE_MENU,
                     128,0,cycle&1U ? 9 : 1);
        transfer(&f,cycle!=0);
    }
    assert(f.completions==4);

    for(unsigned fault=0;fault<11;fault++) {
        role_init(&f);
        role_request(&f,FES_NANO_PROGRAM_ROLE_SPECTRUM48,128,0,9);
        selected=trusted_spectrum(&f);
        if(fault==1)selected.bytes=124;
        if(fault!=0)assert(!fes_nano_program_enable_spectrum48(&f.program,&selected));
        if(fault==2)f.wire[FES_NANO_PROGRAM_PACKAGE]^=1;
        if(fault==3)f.wire[FES_NANO_PROGRAM_BUILD]^=1;
        if(fault==4)f.wire[FES_NANO_PROGRAM_SHA256]^=1;
        if(fault==5)f.wire[FES_NANO_PROGRAM_SHA384]^=1;
        if(fault==6)f.rom_wire[127]=1;
        if(fault==7)put32(f.wire+FES_NANO_PROGRAM_ROLE_OFFSET+4,FES_NANO_PROGRAM_MENU_ABI);
        if(fault==8)f.rom_fault=3;
        if(fault==9)f.rom_fault=4;
        if(fault==10)f.wire[FES_NANO_PROGRAM_CHUNKS+48]^=1;
        uint64_t reply[4];
        fes_nano_configuration_prepare(&f.configuration,17,1,0,reply);
        assert(reply[0] && f.configuration.failed && f.bridges.failed && !f.program.bound && !f.completions);
        assert(fes_nano_configuration_before(&f.configuration,FES_NANO_CONFIG_START,0,0,0));
    }
    /* Shared-shell mode admits ROLE_STANDARD; non-shared mode rejects it. */
    role_init(&f);
    assert(!fes_nano_program_enable_shared_core_shell(&f.program));
    role_request(&f,FES_NANO_PROGRAM_ROLE_STANDARD,128,0,9);
    transfer(&f,0);
    assert(fes_nano_program_has_spectrum48_resources(&f.program) &&
           f.program.role==FES_NANO_PROGRAM_ROLE_STANDARD &&
           f.program.control_abi==FES_NANO_PROGRAM_STANDARD_ABI);

    role_init(&f);
    role_request(&f,FES_NANO_PROGRAM_ROLE_STANDARD,128,0,9);
    selected=trusted_spectrum(&f);
    assert(!fes_nano_program_enable_spectrum48(&f.program,&selected));
    uint64_t std_reply[4];
    fes_nano_configuration_prepare(&f.configuration,17,1,0,std_reply);
    assert(std_reply[0] && f.configuration.failed && !f.program.bound && !f.completions);
    for(unsigned mode=0;mode<5;mode++) {
        role_init(&f);
        if(mode!=1)assert(!fes_nano_program_enable_shared_core_shell(&f.program));
        role_request(&f,FES_NANO_PROGRAM_ROLE_STANDARD,128,0,9);
        put32(f.wire+FES_NANO_PROGRAM_ROLE_OFFSET,mode==4 ? 7U : 6U);
        if(mode==2)put32(f.wire+FES_NANO_PROGRAM_ROLE_OFFSET+4,FES_NANO_PROGRAM_PR_SHELL_ABI);
        if(mode==3)f.rom_wire[0]=1;
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
        if(!mode) {
            transfer(&f,0);
            assert(f.program.dreamcast && f.program.role==FES_NANO_PROGRAM_ROLE_STANDARD &&
                   fes_nano_program_has_spectrum48_resources(&f.program));
            role_request(&f,FES_NANO_PROGRAM_ROLE_STANDARD,128,0,11);
            transfer(&f,1);
            assert(!f.program.dreamcast);
            continue;
        }
#endif
        fes_nano_configuration_prepare(&f.configuration,17,1,0,std_reply);
        assert(std_reply[0] && f.configuration.failed && !f.program.bound && !f.completions);
    }
    puts("PASS 4 menu/Spectrum configuration cycles and 11 fail-closed Spectrum role cases");
}

int main(int argc,char **argv)
{
    if(argc==2 || argc==3 || argc==6 || argc==7) {
        struct fixture f;init(&f);FILE *in=fopen(argv[1],"rb");assert(in);
        f.program.chunk=0xfffc0; /* The paired native fixture's qualified block size. */
        f.configuration.chunk=0xfffc0;
        uint64_t generation=1;
        int spectrum=argc==7;
        int shared=argc==6 && !strcmp(argv[2],"owned-shared-shell");
        int roles=spectrum || shared || (argc==6 && !strcmp(argv[2],"owned-role"));
        if(argc>=6) {
            /* Trusted modeled boot state arrives separately from the request.
             * Never adopt ownership, context or chunk geometry from f.wire. */
            assert((spectrum ? !strcmp(argv[2],"owned-spectrum") :
                    (roles || !strcmp(argv[2],"owned-rom"))) && strlen(argv[4])==64);
            char *end;errno=0;generation=strtoull(argv[3],&end,10);
            assert(!errno && end!=argv[3] && !*end && generation && generation<UINT64_MAX);
            errno=0;unsigned long chunk=strtoul(argv[5],&end,10);
            assert(!errno && end!=argv[5] && !*end && chunk && chunk<=0xffff0 && !(chunk&63));
            for(unsigned i=0;i<32;i++) {
                unsigned value=0;
                for(unsigned j=0;j<2;j++) {
                    unsigned char c=(unsigned char)argv[4][2*i+j];
                    assert((c>='0'&&c<='9') || (c>='a'&&c<='f'));
                    value=(value<<4)|(c<='9' ? c-'0' : c-'a'+10);
                }
                f.context[i]=(uint8_t)value;
            }
            memcpy(f.program.context,f.context,32);
            f.bridges.state.generation=generation;
            f.program.chunk=(uint32_t)chunk;f.configuration.chunk=(uint32_t)chunk;
            /* Match nano_cold_platform.c's independently fixed staging limit.
             * The small no-argument unit fixture still has its 512-byte cap. */
            f.configuration.maximum=FES_NANO_PROGRAM_MAX_BYTES;
        }
        struct fes_nano_spectrum48_program matched;
        assert(fread(f.wire,1,sizeof(f.wire),in)==sizeof(f.wire));
        if(argc==3 || argc>=6) {
            f.program.maximum=FES_NANO_PROGRAM_MAX_BYTES;
            assert(!fes_nano_program_enable_rom(&f.program,read_rom_header));
            if(roles)assert(!fes_nano_program_enable_roles(&f.program));
            if(shared)assert(!fes_nano_program_enable_shared_core_shell(&f.program));
            if(spectrum) {
                FILE *policy=fopen(argv[6],"rb");assert(policy);
                assert(fread(&matched,1,sizeof(matched),policy)==sizeof(matched));
                assert(fgetc(policy)==EOF);fclose(policy);
                assert(!fes_nano_program_enable_spectrum48(&f.program,&matched));
            }
            assert(fread(f.rom_wire,1,sizeof(f.rom_wire),in)==sizeof(f.rom_wire));
        }
        assert(fgetc(in)==EOF);fclose(in);
        /* The paired Go fixture uses this independent context and ownership. */
        uint64_t reply[4];fes_nano_configuration_prepare(&f.configuration,17,generation,0,reply);
        if(argc>=6 && (reply[0] || (uint32_t)reply[1]!=(FES_NANO_PROGRAM_BOUND_REPLY|f.program.bytes))) {
            fputs("owned ROM descriptor rejected\n",stderr);return 2;
        }
        assert(!reply[0] && (uint32_t)reply[1]==(FES_NANO_PROGRAM_BOUND_REPLY|f.program.bytes));
        printf("%u %u %u ",f.program.bytes,f.program.chunks,(unsigned)(reply[1]>>31)&1U);
        uint32_t words[4];assert(!fes_nano_program_build(&f.program,words));
        for(unsigned i=0;i<4;i++)printf("%08x ",words[i]);
        for(unsigned i=0;i<32;i++)printf("%02x",f.program.header[72+i]);
        if(argc==3 || argc>=6)printf(" %u %u %08x",f.program.rom_offset,f.program.rom_bytes,f.program.rom_crc);
        if(roles) {
            uint32_t role=0,abi=0;assert(!fes_nano_program_role(&f.program,&role,&abi));
            printf(" role=%u abi=%08x",role,abi);
        }
        putchar('\n');return 0;
    }
    unsigned cases=0;
    for(unsigned mode=0;mode<32;mode++) {
        struct fixture f;init(&f);
        uint32_t offset=mode<7 ? mode*4 : 0;
        if(mode<7)f.wire[offset]^=1;
        if(mode==7)put64(f.wire+24,18);
        if(mode==8)put64(f.wire+32,2);
        if(mode==9)f.wire[40]^=1;
        if(mode==10)memset(f.wire+72,0,32);
        if(mode==11)memset(f.wire+104,0,16);
        if(mode==12)memset(f.wire+120,0,32);
        if(mode==13)memset(f.wire+152,0,48);
        if(mode==14)memset(f.wire+200,0,48);
        if(mode==15)f.wire[632]=1;
        if(mode==16)f.wire[296]=1; /* Unused third digest. */
        if(mode==17)put32(f.wire+12,516);
        if(mode==18)put32(f.wire+12,0);
        if(mode==19)put32(f.wire+16,0);
        if(mode==20)put32(f.wire+20,10);
        if(mode==21)f.changing=1;
        if(mode==22)f.read_failure=1;
        if(mode==23)f.read_failure=2;
        if(mode>=24 && mode<28)f.guard_failure=mode-23;
        if(mode==28)f.valid=0;
        if(mode==29)f.reset=13;
        if(mode==30)put32(f.wire+12,127);
        if(mode==31)put32(f.wire+20,0);
        uint64_t r[4];fes_nano_configuration_prepare(&f.configuration,17,1,0,r);
        assert(r[0] && f.configuration.failed && f.bridges.failed && !f.program.bound);
        unsigned reads=f.reads;header(&f,128,1);
        fes_nano_configuration_prepare(&f.configuration,17,1,0,r);
        assert(r[0] && f.reads==reads && fes_nano_configuration_before(&f.configuration,FES_NANO_CONFIG_START,0,0,0));
        cases++;
    }
    struct fixture f;init(&f);transfer(&f,0);cases++;
    const unsigned sizes[]={192,64,160};
    for(unsigned i=0;i<3;i++) {
        header(&f,sizes[i],i+7);transfer(&f,1);
        assert(f.configuration.bytes==sizes[i] && f.completions==i+2);
        assert(!fes_nano_program_expected(&f.program,1,64,0));
        assert(!fes_nano_program_expected(&f.program,0,sizes[i]-4,1));
        unsigned reads=f.reads;uint64_t r[4];
        fes_nano_configuration_rearm(&f.configuration,17,f.configuration.generation,0,r);
        assert(r[0] && f.reads==reads);cases++;
    }
    printf("PASS %u per-load descriptor and actual configuration/bridge engine cases; injected digest checks, no hardware\n",cases);
    rom_cases();
    role_cases();
    spectrum_cases();
    return 0;
}
