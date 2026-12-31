/* SPDX-License-Identifier: BSD-3-Clause */
/* Persistent HDMI+PR shell SMMU grant/revoke and scanout identity checks. */
#include "generated/fes_de25_pr_control.h"
#define PR_CONTROL_BASE ((uint32_t)(UINT32_C(0x20000000)+FES_DE25_PR_CONTROL_PERIPHERAL_OFFSET))
#define PR_SCANOUT_BASE ((uint32_t)(FES_NANO_SPECTRUM48_SCANOUT_BASE))
#define PR_TABLES_BASE UINT64_C(0x9401a000)
#define PR_TABLES_BYTES 0x6000U
#define PR_TABLES_TOTAL_BYTES 0xb000U
#define PR_SCANOUT_L1_BASE (PR_TABLES_BASE+0x6000U)
#define PR_SCANOUT_L2_BASE (PR_TABLES_BASE+0x7000U)
#define PR_SCANOUT_TABLES_BYTES 0x2000U
#define PR_SCANOUT_VMID 0xfffeU
#define PR_COH_L1_BASE (PR_TABLES_BASE+0x8000U)
#define PR_COH_L2_BASE (PR_TABLES_BASE+0x9000U)
#define PR_COH_L3_BASE (PR_TABLES_BASE+0xa000U)
#define PR_COH_TABLES_BYTES 0x3000U
#define PR_COH_VMID 0xfffdU
#define PR_COH_RAM_BASE UINT64_C(0x84000000)
#define PR_COH_RAM_END UINT64_C(0x94000000)
#define PR_CFGI_STE14 (UINT64_C(14)<<32 | 0x03U)
#define PR_TLBI_COH_VMID (((uint64_t)PR_COH_VMID<<32) | 0x28U)
#define PR_SCANOUT_BASE_DDR UINT64_C(0x95000000)
#define PR_WINDOW_BASE_DDR UINT64_C(0xa0000000)
#define PR_L1_OFFSET 0x0000U
#define PR_L2_OFFSET 0x1000U
#define PR_L3_OFFSET 0x2000U
#define PR_VMID 0xffffU
#define PR_CFGI_STE10 (UINT64_C(10)<<32 | 0x03U)
#define PR_TLBI_VMID (((uint64_t)PR_VMID<<32) | 0x28U)

extern unsigned char __FES_PR_TABLES_START__[],__FES_PR_TABLES_END__[];

static struct {
    uint32_t bytes;
    uint8_t prepared,active,ste_live,ste_withdrawn,domain_opened,scanout_ste_live,coherent_ste_live;
} pr_state __attribute__((section(".data.fes_nano_pr_state"))) = {0};

int fes_nano_pr_active(void)
{
    return pr_state.prepared || pr_state.active;
}

static inline uint64_t pr_stage2_block_2m(uint64_t address,unsigned access)
{
    if((address & 0x1fffffU) || address > UINT32_MAX || access < 1U || access > 3U)
        return 0;
    return address | (UINT64_C(3)<<53) | (1U<<10) | (2U<<8) | ((uint64_t)access<<6) | (5U<<2) | 1U;
}

static int fes_nano_pr_scanout_ste_word_lookup(unsigned offset,uint64_t *value)
{
    if(!pr_state.scanout_ste_live)return 0;
    *value=nano_stage2_ste_word(offset/8U,PR_SCANOUT_VMID,PR_SCANOUT_L1_BASE);
    return 1;
}

static int fes_nano_pr_scanout_tables_install(void)
{
    if(FES_PROBE_SYMBOL(__FES_PR_TABLES_START__)!=PR_TABLES_BASE ||
       FES_PROBE_SYMBOL(__FES_PR_TABLES_END__)!=PR_TABLES_BASE+PR_TABLES_TOTAL_BYTES)
        return 0;
    for(uint32_t off=0;off<PR_SCANOUT_TABLES_BYTES;off+=8U)
        FES_PROBE_STORE64(PR_SCANOUT_L1_BASE+off,0);
    FES_PROBE_BARRIER();
    FES_PROBE_STORE64(PR_SCANOUT_L1_BASE+8U*((PR_SCANOUT_BASE_DDR>>30)&511U),PR_SCANOUT_L2_BASE|3U);
    unsigned scan_idx=(unsigned)((PR_SCANOUT_BASE_DDR>>21)&511U);
    for(unsigned k=0;k<4U;k++)
        FES_PROBE_STORE64(PR_SCANOUT_L2_BASE+8U*(scan_idx+k),
                          pr_stage2_block_2m(PR_SCANOUT_BASE_DDR+(uint64_t)k*UINT64_C(0x200000),1U));
    unsigned win_idx=(unsigned)((PR_WINDOW_BASE_DDR>>21)&511U);
    for(unsigned k=0;k<128U;k++)
        FES_PROBE_STORE64(PR_SCANOUT_L2_BASE+8U*(win_idx+k),
                          pr_stage2_block_2m(PR_WINDOW_BASE_DDR+(uint64_t)k*UINT64_C(0x200000),3U));
    FES_PROBE_BARRIER();
    pr_state.scanout_ste_live=1;
    for(unsigned i=0;i<8U;i++)
        FES_PROBE_STORE64(NANO_MAC_TABLE_BASE+832U+8U*i,
                          nano_stage2_ste_word(i,PR_SCANOUT_VMID,PR_SCANOUT_L1_BASE));
    FES_PROBE_BARRIER();
    return 1;
}

static void fes_nano_pr_coherent_clear(void)
{
    for(unsigned i=0;i<8U;i++)
        FES_PROBE_STORE64(NANO_MAC_TABLE_BASE+896U+8U*i,mac_table_word(896U+8U*i));
    FES_PROBE_BARRIER();
    pr_state.coherent_ste_live=0;
    for(uint32_t off=0;off<PR_COH_TABLES_BYTES;off+=8U)
        FES_PROBE_STORE64(PR_COH_L1_BASE+off,0);
    FES_PROBE_BARRIER();
}

static int fes_nano_pr_coherent_ste_word_lookup(unsigned offset,uint64_t *value)
{
    if(!pr_state.coherent_ste_live)return 0;
    *value=nano_stage2_ste_word(offset/8U,PR_COH_VMID,PR_COH_L1_BASE);
    return 1;
}

static inline uint64_t pr_stage2_coh_page(uint64_t address)
{
    if((address & 4095U) || address < PR_COH_RAM_BASE || address >= PR_COH_RAM_END)
        return 0;
    /* Normal Outer-WB Inner-WB (MemAttr=0b1111), SHCFG=0b01 (preserve incoming ISH),
     * S2AP=RW (0b11), AF=1, XN=0b11 (no execute). */
    return address | (UINT64_C(3)<<53) | (1U<<10) | (3U<<8) | (3U<<6) | (15U<<2) | 3U;
}

int fes_nano_pr_coherent_grant(uint64_t base,uint64_t span)
{
    if(FES_PROBE_SYMBOL(__FES_PR_TABLES_START__)!=PR_TABLES_BASE ||
       FES_PROBE_SYMBOL(__FES_PR_TABLES_END__)!=PR_TABLES_BASE+PR_TABLES_TOTAL_BYTES)
        return -1;
    if(span==0) {
        if(pr_state.coherent_ste_live) {
            if(mac_window.active) {
                struct mac_transaction t={.table=NANO_MAC_TABLE_BASE,.cmd=MAC_CMD,.evt=MAC_EVT,.control=13,
                    .cursor=(mac_handoff.cursor+6U)&15U,.commands=6,.phase=WINDOW_RUNNING};
                t.start=t.last=FES_PROBE_COUNTER()/400U;
                if(!mac_window_owner(WINDOW_RUNNING) || mac_window.completed!=6 ||
                   mac_window.generation!=mac_handoff.generation || !mac_window_tables(&t))
                    return -1;
                fes_nano_pr_coherent_clear();
                /* 8 command+sync pairs = 16 queue slots = full wrap preserving cursor. */
                for(unsigned k=0;k<4U;k++) {
                    if(!mac_window_pair(&t,PR_CFGI_STE14,1U) || !mac_window_pair(&t,PR_TLBI_COH_VMID,0U))
                        return -1;
                }
                if(t.cursor!=((mac_handoff.cursor+6U)&15U) || !mac_window_tables(&t))
                    return -1;
            } else {
                fes_nano_pr_coherent_clear();
            }
        }
        return 0;
    }
    if(span<(256U<<10) || span>(2U<<20) || (span&(span-1U))!=0 ||
       (base&(span-1U))!=0 || base<PR_COH_RAM_BASE || base>PR_COH_RAM_END-span)
        return -1;
    if(mac_window.active) {
        if(!mac_window_owner(WINDOW_RUNNING) || mac_window.completed!=6 ||
           mac_window.generation!=mac_handoff.generation)
            return -1;
    }
    for(uint32_t off=0;off<PR_COH_TABLES_BYTES;off+=8U)
        FES_PROBE_STORE64(PR_COH_L1_BASE+off,0);
    FES_PROBE_BARRIER();
    FES_PROBE_STORE64(PR_COH_L1_BASE+8U*((base>>30)&511U),PR_COH_L2_BASE|3U);
    FES_PROBE_STORE64(PR_COH_L2_BASE+8U*((base>>21)&511U),PR_COH_L3_BASE|3U);
    unsigned start_p=(unsigned)((base>>12)&511U);
    unsigned npages=(unsigned)(span>>12);
    for(unsigned p=0;p<npages;p++)
        FES_PROBE_STORE64(PR_COH_L3_BASE+8U*(start_p+p),pr_stage2_coh_page(base+(uint64_t)p*4096U));
    FES_PROBE_BARRIER();
    pr_state.coherent_ste_live=1;
    for(unsigned i=0;i<8U;i++)
        FES_PROBE_STORE64(NANO_MAC_TABLE_BASE+896U+8U*i,
                          nano_stage2_ste_word(i,PR_COH_VMID,PR_COH_L1_BASE));
    FES_PROBE_BARRIER();
    if(mac_window.active) {
        struct mac_transaction t={.table=NANO_MAC_TABLE_BASE,.cmd=MAC_CMD,.evt=MAC_EVT,.control=13,
            .cursor=(mac_handoff.cursor+6U)&15U,.commands=6,.phase=WINDOW_RUNNING};
        t.start=t.last=FES_PROBE_COUNTER()/400U;
        if(!mac_window_tables(&t)) {
            fes_nano_pr_coherent_clear();
            return -1;
        }
        /* 8 command+sync pairs = 16 queue slots = full wrap preserving cursor. */
        for(unsigned k=0;k<4U;k++) {
            if(!mac_window_pair(&t,PR_CFGI_STE14,1U) || !mac_window_pair(&t,PR_TLBI_COH_VMID,0U)) {
                fes_nano_pr_coherent_clear();
                return -1;
            }
        }
        if(t.cursor!=((mac_handoff.cursor+6U)&15U) || !mac_window_tables(&t)) {
            fes_nano_pr_coherent_clear();
            return -1;
        }
    }
    return 0;
}

static void fes_nano_pr_scanout_tables_clear(void)
{
    fes_nano_pr_coherent_clear();
    for(unsigned i=0;i<8U;i++)
        FES_PROBE_STORE64(NANO_MAC_TABLE_BASE+832U+8U*i,mac_table_word(832U+8U*i));
    FES_PROBE_BARRIER();
    pr_state.scanout_ste_live=0;
    for(uint32_t off=0;off<PR_SCANOUT_TABLES_BYTES;off+=8U)
        FES_PROBE_STORE64(PR_SCANOUT_L1_BASE+off,0);
    FES_PROBE_BARRIER();
}

static int fes_nano_pr_ste_word_lookup(unsigned offset,uint64_t *value)
{
    if(!pr_state.ste_live)return 0;
    if(offset==0 && pr_state.ste_withdrawn) { *value=0;return 1; }
    *value=nano_stage2_ste_word(offset/8U,PR_VMID,PR_TABLES_BASE+PR_L1_OFFSET);
    return 1;
}

static int pr_hw_identity(unsigned require_frozen)
{
    uint32_t ctrl_id=FES_PROBE_READ32(PR_CONTROL_BASE+FES_DE25_PR_CONTROL_ID_OFFSET);
    uint32_t ctrl_ver=FES_PROBE_READ32(PR_CONTROL_BASE+FES_DE25_PR_CONTROL_VERSION_OFFSET);
    uint32_t ctrl_status=FES_PROBE_READ32(PR_CONTROL_BASE+FES_DE25_PR_CONTROL_STATUS_OFFSET);
    uint32_t ctrl_fault=FES_PROBE_READ32(PR_CONTROL_BASE+FES_DE25_PR_CONTROL_FAULT_OFFSET);
    if(ctrl_id!=FES_DE25_PR_CONTROL_IDENTITY || ctrl_ver!=FES_DE25_PR_CONTROL_VERSION || ctrl_fault)
        return 0;
    if((ctrl_status&(FES_DE25_PR_CONTROL_STATUS_READY|FES_DE25_PR_CONTROL_STATUS_FAULT))!=FES_DE25_PR_CONTROL_STATUS_READY)
        return 0;
    if(require_frozen &&
       (ctrl_status&(FES_DE25_PR_CONTROL_STATUS_BUSY|FES_DE25_PR_CONTROL_STATUS_FROZEN|FES_DE25_PR_CONTROL_STATUS_RUNNING))!=
       FES_DE25_PR_CONTROL_STATUS_FROZEN)
        return 0;
    if(FES_PROBE_READ32(PR_SCANOUT_BASE)!=FES_NANO_SCANOUT_ID ||
       FES_PROBE_READ32(PR_SCANOUT_BASE+4U)!=FES_NANO_SCANOUT_VERSION)
        return 0;
    for(unsigned i=0;i<4U;i++)
        if(FES_PROBE_READ32(PR_SCANOUT_BASE+FES_NANO_SCANOUT_BUILD0+4U*i)!=identity_probe.build[i])
            return 0;
    return 1;
}

static int fes_nano_pr_mac_window_frame(struct mac_transaction *t,uint32_t *sequence)
{
    if(!mac_window_stable(t) || !pr_hw_identity(0))return 0;
    if(t->phase==WINDOW_OPEN) {
        uint32_t status=FES_PROBE_READ32(PR_SCANOUT_BASE+0x08U);
        if((status&~0x40U)!=0x08U)return 0;
        *sequence=0;
        return mac_window_stable(t);
    }
    if(t->phase==WINDOW_CLOSE) {
        uint32_t status=FES_PROBE_READ32(PR_SCANOUT_BASE+0x08U);
        if((status&~(0x40U|0x01U))!=0x08U || FES_PROBE_READ32(PR_SCANOUT_BASE+0x4cU) ||
           FES_PROBE_READ32(PR_SCANOUT_BASE+0x50U))return 0;
        *sequence=mac_window.displayed;
        return mac_window_stable(t);
    }
    FES_PROBE_WRITE32(PR_SCANOUT_BASE+0x0cU,8U);
    FES_PROBE_BARRIER();
    uint32_t snap_status=FES_PROBE_READ32(PR_SCANOUT_BASE+0x30U);
    uint32_t seen=FES_PROBE_READ32(PR_SCANOUT_BASE+0x40U);
    if((snap_status&0x30U) || FES_PROBE_READ32(PR_SCANOUT_BASE+0x4cU) ||
       FES_PROBE_READ32(PR_SCANOUT_BASE+0x50U) || !mac_window_stable(t))
        return 0;
    *sequence=seen;
    return 1;
}

static int fes_nano_pr_mac_window_progress(void)
{
    struct mac_transaction t={.table=NANO_MAC_TABLE_BASE,.cmd=MAC_CMD,.evt=MAC_EVT,.control=13,
        .cursor=(mac_handoff.cursor+6U)&15U,.commands=6,.phase=WINDOW_RUNNING};
    t.start=t.last=FES_PROBE_COUNTER()/400U;
    if(mac_window.completed!=6 || mac_window.generation!=mac_handoff.generation ||
       !mac_window_stable(&t) || !pr_hw_identity(0))
        return mac_window_failed(5);
    FES_PROBE_WRITE32(PR_SCANOUT_BASE+0x0cU,8U);
    FES_PROBE_BARRIER();
    uint32_t status=FES_PROBE_READ32(PR_SCANOUT_BASE+0x30U);
    uint32_t accepted=FES_PROBE_READ32(PR_SCANOUT_BASE+0x3cU);
    uint32_t seen=FES_PROBE_READ32(PR_SCANOUT_BASE+0x40U);
    uint32_t errors=FES_PROBE_READ32(PR_SCANOUT_BASE+0x4cU);
    uint32_t underflows=FES_PROBE_READ32(PR_SCANOUT_BASE+0x50U);
    if(!mac_window_stable(&t) || (status&0x30U) || errors || underflows)
        return mac_window_failed(5);
    if((status&0x41U)!=0x41U || !seen || seen>accepted || seen<mac_window.displayed)
        return 0;
    if(!mac_window_tables(&t))return mac_window_failed(5);
    if(!mac_window.displayed)
        NOTICE("FES_NANO_PR_SHELL_FRAME generation=%llu frame=%u cursor=%u cr0=13\n",
            (unsigned long long)mac_window.generation,seen,t.cursor);
    mac_window.displayed=seen;
    return 1;
}

static int pr_write_tables(uint32_t bytes)
{
    if(FES_PROBE_SYMBOL(__FES_PR_TABLES_START__)!=PR_TABLES_BASE ||
       FES_PROBE_SYMBOL(__FES_PR_TABLES_END__)!=PR_TABLES_BASE+PR_TABLES_TOTAL_BYTES)
        return 0;
    for(uint32_t off=0;off<PR_TABLES_BYTES;off+=8U)
        FES_PROBE_STORE64(PR_TABLES_BASE+off,0);
    FES_PROBE_BARRIER();
    uint32_t pages=(bytes+4095U)/4096U;
    uint32_t l2_start=(uint32_t)((NANO_SDM_INPUT_BASE>>21)&511U);
    uint32_t l3_tables=(pages+511U)/512U;
    if(!pages || l3_tables>4U)return 0;
    FES_PROBE_STORE64(PR_TABLES_BASE+PR_L1_OFFSET+8U*((NANO_SDM_INPUT_BASE>>30)&511U),
                      (PR_TABLES_BASE+PR_L2_OFFSET)|3U);
    for(uint32_t k=0;k<l3_tables;k++)
        FES_PROBE_STORE64(PR_TABLES_BASE+PR_L2_OFFSET+8U*(l2_start+k),
                          (PR_TABLES_BASE+PR_L3_OFFSET+(uint64_t)k*4096U)|3U);
    for(uint32_t p=0;p<pages;p++) {
        uint64_t entry=nano_stage2_page(NANO_SDM_INPUT_BASE+(uint64_t)p*4096U,1U);
        if(!entry)return 0;
        FES_PROBE_STORE64(PR_TABLES_BASE+PR_L3_OFFSET+8U*p,entry);
    }
    FES_PROBE_BARRIER();
    return 1;
}

static void pr_zero_tables(void)
{
    for(uint32_t off=0;off<PR_TABLES_BYTES;off+=8U)
        FES_PROBE_STORE64(PR_TABLES_BASE+off,0);
    FES_PROBE_BARRIER();
}

int fes_nano_pr_prepare(uint64_t size,uint64_t owner,uint64_t generation,uint64_t r[4])
{
    r[0]=2;r[1]=(uint64_t)FES_EMBEDDED_BRIDGE_PR_TAG<<32;r[2]=r[3]=0;
    NOTICE("FES_NANO_PR_PREPARE step=enter bytes=%llu active=%u mac_win=%u\n",
           (unsigned long long)size,pr_state.prepared||pr_state.active||pr_state.ste_live,mac_window.active);
    if(pr_state.prepared || pr_state.active || pr_state.ste_live ||
       size<64U || size>NANO_SDM_INPUT_MAX || (size&3U) ||
       configuration_program.role!=FES_NANO_PROGRAM_ROLE_PR_SHELL ||
       !mac_window_owner(WINDOW_RUNNING) || !pr_hw_identity(1) ||
       owner!=fes_nano_owned_bridges.state.owner || generation!=fes_nano_owned_bridges.state.generation) {
        NOTICE("FES_NANO_PR_PREPARE step=reject reason=gate role=%u mac_win=%u\n",
               configuration_program.role,mac_window.active);
        return -1;
    }
#if defined(FES_NANO_MAC_MENU_SUPPLIER) && FES_NANO_MAC_MENU_SUPPLIER
    if((menu_mac.phase!=MENU_NO_MAC && menu_mac.phase!=MENU_CONFIRMED) ||
       menu_mac.withdrawn || menu_mac.vmid==PR_VMID || menu_mac.vmid==PR_SCANOUT_VMID) {
        NOTICE("FES_NANO_PR_PREPARE step=reject reason=menu_mac phase=%u withdrawn=%u\n",
               menu_mac.phase,menu_mac.withdrawn);
        r[0]=1;return -1;
    }
#endif
    if(!pr_write_tables((uint32_t)size)) {
        NOTICE("FES_NANO_PR_PREPARE step=reject reason=tables\n");
        pr_zero_tables();r[0]=4;return -1;
    }
    if(mac_window.active) {
        struct mac_transaction t={.table=NANO_MAC_TABLE_BASE,.cmd=MAC_CMD,.evt=MAC_EVT,.control=13,
            .cursor=(mac_handoff.cursor+6U)&15U,.commands=6,.phase=WINDOW_RUNNING};
        t.start=t.last=FES_PROBE_COUNTER()/400U;
        if(mac_window.completed!=6 || mac_window.generation!=mac_handoff.generation || !mac_window_tables(&t)) {
            NOTICE("FES_NANO_PR_PREPARE step=reject reason=win_active_tables completed=%u\n",mac_window.completed);
            pr_zero_tables();r[0]=4;return -1;
        }
        pr_state.ste_live=1;pr_state.ste_withdrawn=0;pr_state.domain_opened=0;
        for(unsigned i=0;i<8U;i++)
            FES_PROBE_STORE64(NANO_MAC_TABLE_BASE+640U+8U*i,
                              nano_stage2_ste_word(i,PR_VMID,PR_TABLES_BASE+PR_L1_OFFSET));
        FES_PROBE_BARRIER();
        /* 8 command+sync pairs = 16 queue slots = full wrap preserving cursor. */
        for(unsigned k=0;k<4U;k++) {
            if(!mac_window_pair(&t,PR_CFGI_STE10,1U) || !mac_window_pair(&t,PR_TLBI_VMID,0U)) {
                NOTICE("FES_NANO_PR_PREPARE step=reject reason=win_active_inv k=%u\n",k);
                pr_state.ste_live=0;pr_zero_tables();r[0]=4;return -1;
            }
        }
        if(t.cursor!=((mac_handoff.cursor+6U)&15U) || !mac_window_tables(&t)) {
            NOTICE("FES_NANO_PR_PREPARE step=reject reason=win_active_cursor cursor=%u\n",t.cursor);
            pr_state.ste_live=0;pr_zero_tables();r[0]=4;return -1;
        }
    } else {
        struct mac_transaction t={.table=NANO_SDM_INPUT_ARENA,.cmd=0x94008000U,.evt=0x94009000U,
            .cursor=mac_handoff.cursor,.phase=WINDOW_RUNNING};
        t.start=t.last=FES_PROBE_COUNTER()/400U;
        if(mac_window.completed!=16 || !mac_handoff_view(&source_retirement) || !mac_window_tables(&t)) {
            NOTICE("FES_NANO_PR_PREPARE step=reject reason=domain_precheck completed=%u\n",mac_window.completed);
            pr_zero_tables();r[0]=4;return -1;
        }
        pr_state.ste_live=1;pr_state.ste_withdrawn=0;pr_state.domain_opened=1;
        for(unsigned i=0;i<8U;i++)
            FES_PROBE_STORE64(NANO_MAC_TABLE_BASE+640U+8U*i,
                              nano_stage2_ste_word(i,PR_VMID,PR_TABLES_BASE+PR_L1_OFFSET));
        FES_PROBE_BARRIER();
        if(!mac_window_tables(&t) || !mac_window_base(&t,0x80,&t.table,NANO_MAC_TABLE_BASE) ||
           !mac_window_base(&t,0x90,&t.cmd,MAC_CMD) || !mac_window_base(&t,0xa0,&t.evt,MAC_EVT) ||
           !mac_window_enable(&t,8) || !mac_window_invalidate(&t) ||
           !mac_window_enable(&t,12) || !mac_window_enable(&t,13) || !mac_window_tables(&t)) {
            NOTICE("FES_NANO_PR_PREPARE step=reject reason=domain_open\n");
            pr_state.ste_live=0;pr_state.domain_opened=0;pr_zero_tables();r[0]=4;return -1;
        }
    }
    pr_state.prepared=1;pr_state.active=0;pr_state.bytes=(uint32_t)size;
    r[0]=0;r[1]=((uint64_t)FES_EMBEDDED_BRIDGE_PR_TAG<<32);
    r[2]=NANO_SDM_INPUT_BASE;r[3]=size;
    NOTICE("FES_NANO_PR_PREPARE step=ok bytes=%u domain_opened=%u mac_win=%u\n",
           pr_state.bytes,pr_state.domain_opened,mac_window.active);
    return 0;
}

int fes_nano_pr_start_begin(void)
{
    if(!pr_state.prepared || pr_state.active || !pr_state.ste_live ||
       !pr_hw_identity(1) || !mac_window_owner(WINDOW_RUNNING))
        return -1;
    pr_state.prepared=0;pr_state.active=1;
    return 0;
}

int fes_nano_pr_accept_write(uint64_t mem,uint64_t size)
{
    if(!pr_state.active || !size || size>pr_state.bytes ||
       mem<NANO_SDM_INPUT_BASE || mem-NANO_SDM_INPUT_BASE>pr_state.bytes-size)
        return -1;
    return 0;
}

void fes_nano_pr_finish(uint32_t status)
{
    (void)status;
    if(!pr_state.prepared && !pr_state.active && !pr_state.ste_live)return;
    NOTICE("FES_NANO_PR_FINISH status=%u domain_opened=%u\n",status,pr_state.domain_opened);
    struct mac_transaction t={.table=NANO_MAC_TABLE_BASE,.cmd=MAC_CMD,.evt=MAC_EVT,.control=13,
        .cursor=(mac_handoff.cursor+6U)&15U,.commands=6,.phase=WINDOW_RUNNING};
    t.start=t.last=FES_PROBE_COUNTER()/400U;
    if(pr_state.ste_live && mac_window_owner(WINDOW_RUNNING)) {
        if(pr_state.domain_opened) {
            FES_PROBE_STORE64(NANO_MAC_TABLE_BASE+640U,0);FES_PROBE_BARRIER();pr_state.ste_withdrawn=1;
            if(mac_window_tables(&t) &&
               mac_window_pair(&t,PR_CFGI_STE10,1U) && mac_window_pair(&t,PR_TLBI_VMID,0U) &&
               mac_window_enable(&t,12) && mac_window_enable(&t,8) && mac_window_enable(&t,0) &&
               mac_window_base(&t,0x80,&t.table,NANO_SDM_INPUT_ARENA) && mac_window_enable(&t,8) &&
               mac_window_invalidate(&t) && mac_window_enable(&t,0) && t.commands==16 &&
               t.cursor==mac_handoff.cursor &&
               mac_window_base(&t,0x90,&t.cmd,0x94008000U) &&
               mac_window_base(&t,0xa0,&t.evt,0x94009000U)) {
                pr_state.ste_withdrawn=0;pr_state.ste_live=0;
                for(unsigned i=0;i<8U;i++)
                    FES_PROBE_STORE64(NANO_MAC_TABLE_BASE+640U+8U*i,mac_table_word(640U+8U*i));
                FES_PROBE_BARRIER();
            }
        } else {
            for(unsigned i=0;i<8U;i++)
                FES_PROBE_STORE64(NANO_MAC_TABLE_BASE+640U+8U*i,mac_table_word(640U+8U*i));
            FES_PROBE_BARRIER();pr_state.ste_live=0;pr_state.ste_withdrawn=0;
            for(unsigned k=0;k<4U;k++)
                if(!mac_window_pair(&t,PR_CFGI_STE10,1U) || !mac_window_pair(&t,PR_TLBI_VMID,0U))break;
        }
    }
    pr_zero_tables();
    pr_state.prepared=0;pr_state.active=0;pr_state.bytes=0;
    pr_state.ste_live=0;pr_state.ste_withdrawn=0;pr_state.domain_opened=0;
}
