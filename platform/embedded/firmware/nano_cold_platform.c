/* SPDX-License-Identifier: BSD-3-Clause */
#include <arch_helpers.h>
#include <drivers/delay_timer.h>
#include <lib/mmio.h>
#include <string.h>
#include "nano_bridge_platform.h"
#include "nano_cold.h"
#include "nano_smmu.h"
#include "nano_fabric_stop.h"
#include "nano_ddr_firewall.h"
#include "nano_ddr_read.h"
#include "nano_hps_io.h"
#include "nano_program.h"
#include "generated/fes_de25_ddr_probe.h"
#include "fes_nano_cold_profile.h"
#if defined(FES_NANO_SPECTRUM48) && FES_NANO_SPECTRUM48
#if !defined(FES_NANO_PROGRAM_ROLES) || !FES_NANO_PROGRAM_ROLES || \
    !defined(FES_NANO_COLD_ROM) || !FES_NANO_COLD_ROM || \
    !defined(FES_NANO_COLD_CONFIG) || !FES_NANO_COLD_CONFIG || \
    !defined(FES_NANO_CONTROL_PROBE) || !FES_NANO_CONTROL_PROBE || \
    !defined(FES_NANO_READER_CPU_BASE) || !defined(FES_NANO_SPECTRUM48_SCANOUT_BASE) || \
    !defined(FES_NANO_WINDOW_STORAGE_RETURN) || !FES_NANO_WINDOW_STORAGE_RETURN || \
    !defined(FES_NANO_COMPUTER_STORAGE_RETURN) || !FES_NANO_COMPUTER_STORAGE_RETURN
#error "Spectrum 48K requires the complete mixed-role native handoff"
#endif
_Static_assert(FES_NANO_SPECTRUM48_SCANOUT_BASE==0x20010200UL,
               "source-bound native Spectrum scanout guard");
#endif
#if defined(FES_NANO_SDM_INPUT_TRANSFER) && FES_NANO_SDM_INPUT_TRANSFER
#include "input_transfer_service.h"
#endif
#if defined(FES_NANO_CAPABILITY_DIAGNOSTIC) && FES_NANO_CAPABILITY_DIAGNOSTIC
#include "nano_capability.h"
#endif
#include "nano_cpu_mode.h"
#define FES_COLD_READ32(a) mmio_read_32(a)
#define FES_COLD_READ16(a) mmio_read_16(a)
#define FES_COLD_WRITE32(a,v) mmio_write_32(a,v)
#define FES_COLD_WRITE16(a,v) mmio_write_16(a,v)
#define FES_COLD_BARRIER() dsbsy()
#define FES_COLD_WAIT() udelay(10)
#include "nano_cold_mmio.inc"
#if (defined(FES_NANO_CONTROL_PROBE) && FES_NANO_CONTROL_PROBE) || (defined(FES_NANO_SMMU_BOOT_OBSERVE) && FES_NANO_SMMU_BOOT_OBSERVE) || (defined(FES_NANO_HPS_IO_OBSERVE) && FES_NANO_HPS_IO_OBSERVE)
#include <common/debug.h>
#endif
#if defined(FES_NANO_CONTROL_PROBE) && FES_NANO_CONTROL_PROBE
#include <socfpga_mailbox.h>
#endif
#if defined(FES_NANO_CONTROLLED_SD) && FES_NANO_CONTROLLED_SD
#include <common/debug.h>
#include "nano_sd_platform.h"
#endif

static struct fes_nano_cold_record captured;
static struct fes_nano_cold provider;
#if defined(FES_NANO_COLD_CONFIG) && FES_NANO_COLD_CONFIG
static struct fes_nano_program configuration_program;
#endif
static unsigned capture_attempted, capture_valid;
#if defined(FES_NANO_HPS_IO_OBSERVE) && FES_NANO_HPS_IO_OBSERVE
static struct fes_nano_hps_io hps_io;
static const struct fes_nano_hps_io_register hps_io_registers[FES_NANO_HPS_IO_COUNT]=FES_NANO_HPS_IO_REGISTERS;
static const uint8_t hps_io_digest[32]=FES_NANO_HPS_IO_SHA;
static int hps_io_owns(void *context,uint64_t owner,uint64_t generation)
{
    struct fes_nano_cold *s=context;
    struct fes_nano_bridge_snapshot observed={0};
    return GET_EL(read_current_el())==MODE_EL3 && FES_COLD_CPU_MODE() &&
        fes_nano_cold_cpu_release_locked()==1 && captured.core==MPIDR_AFFLVL1_VAL(read_mpidr()) &&
        !s->control_expected && !s->ddr_expected && !fes_nano_owned_bridges.device_lease &&
        fes_nano_cold_owns(s,s->record.boot.owner,s->record.boot.epoch)==1 &&
        fes_nano_bridges_observe(&fes_nano_owned_bridges,&observed)==0 &&
        observed.owner==owner && observed.generation==generation && observed.never_enabled &&
        observed.reset==FES_NANO_BRIDGES_ALL && observed.masters_contained;
}
static int hps_io_read(void *context,uint32_t offset,uint32_t *value)
{
    (void)context;
    if (!fes_nano_hps_io_offset(offset)) return -1;
    *value=mmio_read_32(FES_NANO_HPS_IO_BASE+offset);
    return 0;
}
static void hps_io_barrier(void *context) { (void)context;dsbsy(); }
static void hps_io_trace(void *context,unsigned pass,unsigned index,uint32_t offset,uint32_t expected,uint32_t observed)
{
    (void)context;
    NOTICE("FES_NANO_HPS_IO_ROW pass=%u index=%u offset=%x expected=%x observed=%x\n",pass,index,offset,expected,observed);
}
void fes_nano_platform_hps_io_sip(uint64_t operation,uint64_t owner,uint64_t generation,
                                unsigned busy,uint64_t result[4])
{
    if (!hps_io.initialized && !hps_io.failed) {
        struct fes_nano_hps_io_ops io={&provider,hps_io_owns,hps_io_read,hps_io_barrier,hps_io_trace};
        (void)fes_nano_hps_io_init(&hps_io,io,hps_io_registers,FES_NANO_HPS_IO_COUNT,hps_io_digest);
    }
    NOTICE("FES_NANO_HPS_IO_BEGIN part=%u owner=%llx generation=%llu count=%u busy=%u\n",
        operation==FES_EMBEDDED_BRIDGE_HPS_IO_PART1 ? 1U : 0U,(unsigned long long)owner,
        (unsigned long long)generation,FES_NANO_HPS_IO_COUNT,busy);
    fes_nano_hps_io_sip(&hps_io,operation,owner,generation,busy,result);
    NOTICE("FES_NANO_HPS_IO_END part=%u status=%llu reads=%u error=%d owner=%llx generation=%llu data=held\n",
        operation==FES_EMBEDDED_BRIDGE_HPS_IO_PART1 ? 1U : 0U,(unsigned long long)result[0],
        hps_io.reads,hps_io.first_error,(unsigned long long)owner,(unsigned long long)generation);
}
#endif
#if defined(FES_NANO_CONTROLLED_USB) && FES_NANO_CONTROLLED_USB
#if !defined(FES_NANO_HPS_IO_OBSERVE) || !FES_NANO_HPS_IO_OBSERVE
#error Controlled_USB_requires_complete_sealed_HPS_pins
#endif
#endif
#ifdef FES_NANO_READER_CPU_BASE
static int cold_master_owns(void *,uint64_t,uint64_t);
static int cold_master_quiesce(void *,uint32_t);
static int cold_master_quiescent(void *,uint32_t *);
#if defined(FES_NANO_SHARED_USB) && FES_NANO_SHARED_USB
static int cold_master_snapshot(void *,uint64_t,uint64_t,struct fes_nano_cold_observation *);
#endif
#endif
#if defined(FES_NANO_CONTROLLED_SD) && FES_NANO_CONTROLLED_SD
static struct fes_nano_sd_platform sd_platform;
#endif
#if defined(FES_NANO_CONTROLLED_USB) && FES_NANO_CONTROLLED_USB
#include "nano_usb_boot.inc"
#endif

#if defined(FES_NANO_READER_CPU_BASE) || (defined(FES_NANO_SMMU_BOOT_OBSERVE) && FES_NANO_SMMU_BOOT_OBSERVE)
static int smmu_owns(void *context)
{
    struct fes_nano_cold *s=context;
    unsigned control_scope=!s->control_expected;
#if (defined(FES_NANO_DDR_READ_DIAGNOSTIC) && FES_NANO_DDR_READ_DIAGNOSTIC) || \
    (defined(FES_NANO_WINDOW_READ_DIAGNOSTIC) && FES_NANO_WINDOW_READ_DIAGNOSTIC)
    struct fes_nano_identity_probe *p=fes_nano_platform_identity_probe();
    control_scope |= p && p->active && (p->reader==2 || p->reader==FES_NANO_READER_WINDOW) && p->bridges==&fes_nano_owned_bridges &&
        (p->stage==FES_ID_DDR_PREPARE || p->stage==FES_ID_DDR_RELEASE) &&
        s->control_expected==1 && !s->ddr_expected && fes_nano_owned_bridges.state.reset==13;
#endif
    return GET_EL(read_current_el())==MODE_EL3 && FES_COLD_CPU_MODE() &&
        fes_nano_cold_cpu_release_locked()==1 && control_scope &&
        fes_nano_cold_owns(s,s->record.boot.owner,s->record.boot.epoch)==1;
}
static int smmu_read(void *context,uint32_t offset,uint32_t *value)
{
    if (!fes_nano_smmu_offset(offset) || smmu_owns(context)!=1) return -1;
    dsbsy();*value=mmio_read_32(FES_NANO_SMMU_BASE+offset);dsbsy();
    return smmu_owns(context)==1 ? 0 : -1;
}
#if defined(FES_NANO_CAPABILITY_DIAGNOSTIC) && FES_NANO_CAPABILITY_DIAGNOSTIC
#include "nano_capability_platform.inc"
#endif
static int smmu_report(struct fes_nano_cold *s,struct fes_nano_smmu_observation *out)
{
    struct fes_nano_smmu_probe probe={.io={s,smmu_owns,smmu_read}};
    struct fes_nano_smmu_observation observation={0};
    int status=fes_nano_smmu_observe(&probe,&observation);
    const struct fes_nano_smmu_snapshot *v=&observation.registers;
    NOTICE("FES_NANO_SMMU status=%d reads=%u idr0=%x idr1=%x aidr=%x s_idr1=%x cr0=%x ack=%x gbpa=%x agbpa=%x s_cr0=%x s_ack=%x s_init=%x s_gbpa=%x s_agbpa=%x identified=%u settled=%u bypass_controls_clear=%u access=unqualified\n",
        status,probe.reads,v->idr0,v->idr1,v->aidr,v->s_idr1,v->cr0,v->cr0ack,v->gbpa,v->agbpa,
        v->s_cr0,v->s_cr0ack,v->s_init,v->s_gbpa,v->s_agbpa,observation.identified,
        observation.controls_settled,observation.bypass_controls_clear);
#if defined(FES_NANO_CAPABILITY_DIAGNOSTIC) && FES_NANO_CAPABILITY_DIAGNOSTIC
    if (!status) status=capability_report(s);
#endif
    if (!status && out) *out=observation;
    return status;
}
#endif

/* Runs in early EL3 setup, before BL33. No pointer from a later SMC is used. */
void fes_nano_cold_capture(uintptr_t pointer, uint64_t cookie)
{
    if (capture_attempted++) return;
    if (cookie!=FES_NANO_COLD_COOKIE || pointer&7U || pointer<0x1000 ||
        pointer>0x40000-sizeof(captured) || GET_EL(read_current_el())!=MODE_EL3) return;
    memcpy(&captured,(const void *)pointer,sizeof(captured));
    capture_valid=captured.checksum==fes_nano_cold_checksum(&captured);
}
int fes_nano_platform_boot_record(struct fes_nano_boot_record *record,
                    struct fes_nano_boot_policy *policy, struct fes_nano_master_ops *masters)
{
    static const uint8_t chain[32]=FES_NANO_COLD_CHAIN;
    uint64_t owner=(FES_NANO_COLD_OWNER_SEED ^ captured.boot.epoch)|1U;
    if (!capture_valid || fes_nano_cold_cpu_release_locked()!=1 ||
        captured.core!=MPIDR_AFFLVL1_VAL(read_mpidr()) ||
        fes_nano_cold_consume(&provider,&captured,fes_cold_hw_ops(),chain,owner)) return -1;
#if (defined(FES_NANO_SMMU_BOOT_OBSERVE) && FES_NANO_SMMU_BOOT_OBSERVE) || (defined(FES_NANO_CAPABILITY_DIAGNOSTIC) && FES_NANO_CAPABILITY_DIAGNOSTIC)
    if (smmu_report(&provider,0)) return -1;
#endif
    *record=provider.record.boot;
    *policy=(struct fes_nano_boot_policy){.qualifications=FES_NANO_BOOT_QUALIFIED,
        .history=FES_NANO_BOOT_NEVER_ENABLED,.fabric=FES_NANO_FABRIC_ABSENT,.producers=FES_NANO_PRODUCERS_ALL};
    memcpy(policy->chain,chain,32);
    *masters=(struct fes_nano_master_ops){.context=&provider,.owns=fes_nano_cold_owns,
        .quiesce=fes_nano_cold_quiesce,.quiescent=fes_nano_cold_quiescent};
#ifdef FES_NANO_READER_CPU_BASE
    masters->owns=cold_master_owns;
    masters->quiesce=cold_master_quiesce;
    masters->quiescent=cold_master_quiescent;
#endif
    return 1;
}

#if defined(FES_NANO_CONTROL_PROBE) && FES_NANO_CONTROL_PROBE
static struct fes_nano_identity_probe identity_probe;
static unsigned identity_reported;
struct fes_nano_identity_probe *fes_nano_platform_identity_probe(void) { return &identity_probe; }
#ifdef FES_NANO_READER_CPU_BASE
#if defined(FES_NANO_PROGRAM_ROLES) && FES_NANO_PROGRAM_ROLES
#if !defined(FES_NANO_MENU_MEMORY) || !FES_NANO_MENU_MEMORY || !defined(FES_NANO_COLD_ROM) || !FES_NANO_COLD_ROM || !defined(FES_NANO_WINDOW_MEMORY) || !FES_NANO_WINDOW_MEMORY
#error "mixed roles require both compiled resource inventories and the union arena"
#endif
_Static_assert(FES_NANO_CONTROL_ABI==FES_NANO_PROGRAM_COMPUTER_ABI &&
    FES_NANO_READER_CPU_BASE==0x95000000ULL && FES_NANO_READER_BUS_BASE==0x95000000ULL &&
    FES_NANO_READER_BYTES==8192U && FES_NANO_READER_ARENA_BYTES==(8U<<20) &&
    FES_NANO_MENU_SLOTS==2U && FES_NANO_MENU_SLOT_BYTES==(4U<<20) &&
    FES_NANO_WINDOW_FRAME_BYTES==3686400U && FES_NANO_WINDOW_ROW_BYTES==5120U &&
    FES_NANO_WINDOW_STRIDE==5120U && FES_NANO_WINDOW_ROWS==720U &&
    FES_NANO_PROBE_CPU_BASE==0x20010100UL && FES_NANO_PROBE_SPAN==FES_DE25_DDR_PROBE_SPAN,
    "source-bound mixed role resources and union memory");
static uint32_t active_program_role;
#elif defined(FES_NANO_MENU_MEMORY) && FES_NANO_MENU_MEMORY
#if !defined(FES_NANO_WINDOW_MEMORY) || !FES_NANO_WINDOW_MEMORY || !defined(FES_NANO_WINDOW_READ_DIAGNOSTIC) || !FES_NANO_WINDOW_READ_DIAGNOSTIC
#error "menu memory requires its owned read-only window lifecycle"
#endif
_Static_assert(FES_NANO_CONTROL_ABI==0x10203043U && FES_NANO_READER_CPU_BASE==0x95000000ULL &&
    FES_NANO_READER_BUS_BASE==0x95000000ULL && FES_NANO_READER_BYTES==(8U<<20) &&
    FES_NANO_READER_ARENA_BYTES==(8U<<20) && FES_NANO_MENU_SLOTS==2U && FES_NANO_MENU_SLOT_BYTES==(4U<<20) &&
    FES_NANO_WINDOW_FRAME_BYTES==3686400U && FES_NANO_WINDOW_ROW_BYTES==5120U &&
    FES_NANO_WINDOW_STRIDE==5120U && FES_NANO_WINDOW_ROWS==720U &&
    FES_NANO_PROBE_CPU_BASE==0x20010100UL && FES_NANO_PROBE_SPAN==FES_DE25_DDR_PROBE_SPAN,
    "source-bound cold menu memory profile");
#elif defined(FES_NANO_WINDOW_MEMORY) && FES_NANO_WINDOW_MEMORY
_Static_assert(FES_NANO_CONTROL_ABI==0x10203042U && FES_NANO_READER_CPU_BASE==0x95000000ULL &&
    FES_NANO_READER_BUS_BASE==0x95000000ULL && FES_NANO_READER_BYTES==(4U<<20) &&
    FES_NANO_READER_ARENA_BYTES==(4U<<20) && FES_NANO_WINDOW_FRAME_BYTES==3686400U &&
    FES_NANO_WINDOW_ROW_BYTES==5120U && FES_NANO_WINDOW_STRIDE==5120U && FES_NANO_WINDOW_ROWS==720U &&
    FES_NANO_PROBE_CPU_BASE==0x20010100UL && FES_NANO_PROBE_SPAN==FES_DE25_DDR_PROBE_SPAN,
    "source-bound cold window memory profile");
#if defined(FES_NANO_DDR_READ_DIAGNOSTIC) && FES_NANO_DDR_READ_DIAGNOSTIC
#error "The window profile cannot use the fixed-burst DDR recipe"
#endif
#else
_Static_assert(FES_NANO_CONTROL_ABI==0x10203041U && FES_NANO_READER_CPU_BASE==0x95000000ULL &&
    FES_NANO_READER_BUS_BASE==0x95000000ULL && FES_NANO_READER_BYTES==8192U &&
    FES_NANO_READER_ARENA_BYTES==(2U<<20) && FES_NANO_PROBE_CPU_BASE==0x20010100UL &&
    FES_NANO_PROBE_SPAN==FES_DE25_DDR_PROBE_SPAN,"source-bound cold DDR reader profile");
#endif
_Static_assert(FES_NANO_READER_BUS_BASE==FES_NANO_DDR_FIREWALL_WINDOW &&
    ((FES_NANO_CONTROL_ABI==0x10203041U && FES_NANO_READER_BYTES==8192U) ||
     (FES_NANO_CONTROL_ABI==0x10203042U && FES_NANO_READER_BYTES==(4U<<20)) ||
     (FES_NANO_CONTROL_ABI==0x10203043U && FES_NANO_READER_BYTES==(8U<<20))),"sealed observed DDR firewall window");
static uint32_t firewall_bridge;
static uint32_t active_reader_bytes(void)
{
#if defined(FES_NANO_PROGRAM_ROLES) && FES_NANO_PROGRAM_ROLES
#if defined(FES_NANO_SPECTRUM48) && FES_NANO_SPECTRUM48
    if(fes_nano_program_is_upload_shell_role(active_program_role))return 8U<<20;
#endif
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
    if(active_program_role==FES_NANO_PROGRAM_ROLE_PR_SHELL)return 8U<<20;
#endif
    return active_program_role==FES_NANO_PROGRAM_ROLE_MENU ? (8U<<20) : FES_NANO_READER_BYTES;
#else
    return FES_NANO_READER_BYTES;
#endif
}
static int firewall_owns(void *context)
{
    if (smmu_owns(context)!=1) return 0;
    /* RC28 BRGMODRST.MPFE: never sample its CSR while MPFE is reset. */
    dsbsy();firewall_bridge=mmio_read_32(FES_NANO_COLD_RSTMGR+0x2c);dsbsy();
    return !(firewall_bridge&0x40U) && smmu_owns(context)==1;
}
static int firewall_read(void *context,uint32_t offset,uint32_t *value)
{
    if (!fes_nano_ddr_firewall_offset(offset) || firewall_owns(context)!=1) return -1;
    dsbsy();*value=mmio_read_32(FES_NANO_DDR_FIREWALL_BASE+offset);dsbsy();
    return firewall_owns(context)==1 ? 0 : -1;
}
static int firewall_report(struct fes_nano_cold *s,struct fes_nano_ddr_firewall_observation *out)
{
    uint32_t bytes=active_reader_bytes();
    struct fes_nano_ddr_firewall_probe probe={.io={s,firewall_owns,firewall_read},.window_bytes=bytes};
    struct fes_nano_ddr_firewall_observation observation={0};
    firewall_bridge=0;
    int status=fes_nano_ddr_firewall_observe(&probe,&observation);
    NOTICE("FES_NANO_DDR_FIREWALL status=%d owner=%llx generation=%llu reset=%x mpfe_reset=%u reads=%u enable=%x base=%llx bytes=%u access=unqualified\n",
        status,(unsigned long long)fes_nano_owned_bridges.state.owner,
        (unsigned long long)fes_nano_owned_bridges.state.generation,fes_nano_owned_bridges.state.reset,
        !!(firewall_bridge&0x40U),probe.reads,observation.registers.enable,(unsigned long long)FES_NANO_DDR_FIREWALL_WINDOW,bytes);
    for (unsigned i=0;i<8;i++) {
        const struct fes_nano_ddr_region *r=&observation.registers.region[i];
        NOTICE("FES_NANO_DDR_REGION index=%u base=%x baseext=%x limit=%x limitext=%x\n",i,r->base,r->baseext,r->limit,r->limitext);
    }
    NOTICE("FES_NANO_DDR_FIREWALL_END layout_known=%u window_covered=%u access=unqualified\n",observation.layout_known,observation.window_covered);
    if (!status && out) *out=observation;
    return status;
}
static struct fes_nano_fabric_stop fabric_stop;
static uint64_t fabric_generation, fabric_reported_generation;
#if defined(FES_NANO_COLD_CONFIG) && FES_NANO_COLD_CONFIG
static uint64_t fabric_configuration_generation;
#endif
static int cold_master_cpu_scope(void)
{
    return GET_EL(read_current_el())==MODE_EL3 && FES_COLD_CPU_MODE() &&
        fes_nano_cold_cpu_release_locked()==1 && captured.core==MPIDR_AFFLVL1_VAL(read_mpidr());
}
static int cold_master_owns(void *context,uint64_t owner,uint64_t epoch)
{return cold_master_cpu_scope() && fes_nano_cold_owns(context,owner,epoch)==1;}
static int fabric_reset_ok(const struct fes_nano_cold *s)
{
    uint32_t reset=fes_nano_owned_bridges.state.reset;
    if (!s->ddr_expected) return !s->coherent_expected && reset==FES_NANO_BRIDGES_DATA;
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
    if (s->coherent_expected &&
        (active_program_role==FES_NANO_PROGRAM_ROLE_PR_SHELL ||
         active_program_role==FES_NANO_PROGRAM_ROLE_STANDARD))
        return reset==1U;
#endif
    return !s->coherent_expected && reset==5U;
}
static int fabric_owns(void *context)
{
    struct fes_nano_cold *s=context;
    return s->control_expected && identity_probe.active && !identity_probe.first_error &&
        identity_probe.bridges==&fes_nano_owned_bridges &&
        (identity_probe.stage==FES_ID_CLOSE ||
#if defined(FES_NANO_SPECTRUM48) && FES_NANO_SPECTRUM48
         (fes_nano_program_is_upload_shell_role(active_program_role) &&
          fabric_stop.abi==(active_program_role==FES_NANO_PROGRAM_ROLE_STANDARD ?
                            FES_NANO_PROGRAM_STANDARD_ABI : FES_NANO_PROGRAM_SPECTRUM48_ABI) &&
          identity_probe.stage==FES_ID_OPEN && !s->ddr_expected) ||
#endif
         ((identity_probe.reader==2 || identity_probe.reader==FES_NANO_READER_WINDOW) &&
          (identity_probe.stage==FES_ID_DDR_PREPARE || identity_probe.stage==FES_ID_DDR_RELEASE))) &&
        fes_nano_owned_bridges.state.generation==fabric_generation &&
        fabric_reset_ok(s) &&
        cold_master_owns(s,s->record.boot.owner,s->record.boot.epoch)==1;
}
static int fabric_read(void *context,uint32_t offset,uint32_t *value)
{
    const uint32_t held=fabric_stop.abi==0x10203043U ? 0xccU : fabric_stop.abi==0x10203042U ? 0xc8U : 0xb8U;
    if ((offset>0x4c && offset!=0xb0 && offset!=0xb4 && offset!=held) ||
        offset==FES_EMBEDDED_REG_COMMAND || offset&3U || fabric_owns(context)!=1) return -1;
    dsbsy();*value=mmio_read_32(FES_NANO_CONTROL_BASE+offset);dsbsy();
    return fabric_owns(context)==1 ? 0 : -1;
}
static int fabric_write(void *context,uint32_t offset,uint32_t value)
{
    if ((offset!=FES_EMBEDDED_REG_REQUEST_COOKIE_LO && offset!=FES_EMBEDDED_REG_REQUEST_COOKIE_HI &&
         !(offset==FES_EMBEDDED_REG_COMMAND && value==FES_EMBEDDED_COMMAND_DISABLE)) ||
        identity_probe.stage!=FES_ID_CLOSE || fabric_owns(context)!=1) return -1;
    dsbsy();mmio_write_32(FES_NANO_CONTROL_BASE+offset,value);dsbsy();
    return fabric_owns(context)==1 ? 0 : -1;
}
#if defined(FES_NANO_SPECTRUM48) && FES_NANO_SPECTRUM48
static int spectrum_scanout_owns(void *context)
{
    return context==&provider && !provider.ddr_expected &&
        fes_nano_program_is_upload_shell_role(active_program_role) &&
        fabric_stop.abi==(active_program_role==FES_NANO_PROGRAM_ROLE_STANDARD ?
                          FES_NANO_PROGRAM_STANDARD_ABI : FES_NANO_PROGRAM_SPECTRUM48_ABI) &&
        (identity_probe.stage==FES_ID_OPEN || identity_probe.stage==FES_ID_CLOSE) &&
        fabric_owns(context)==1;
}
static int spectrum_scanout_read(void *context,uint32_t offset,uint32_t *value)
{
    switch(offset) {
    case 0x00:case 0x04:case 0x08:case 0x2c:case 0x30:case 0x34:case 0x38:
    case 0x54:case 0x58:case 0x5c:case 0x60:case 0x64:case 0x68:case 0x6c:case 0x70:
        break;
    default:return -1;
    }
    if(spectrum_scanout_owns(context)!=1)return -1;
    dsbsy();*value=mmio_read_32(FES_NANO_SPECTRUM48_SCANOUT_BASE+offset);dsbsy();
    return spectrum_scanout_owns(context)==1 ? 0 : -1;
}
static int spectrum_scanout_write(void *context,uint32_t offset,uint32_t value)
{
    if(offset!=0x0c || (value!=2 && value!=8) || identity_probe.stage!=FES_ID_CLOSE ||
       spectrum_scanout_owns(context)!=1)return -1;
    dsbsy();mmio_write_32(FES_NANO_SPECTRUM48_SCANOUT_BASE+offset,value);dsbsy();
    return spectrum_scanout_owns(context)==1 ? 0 : -1;
}

#endif

#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
static int pr_scanout_owns(void *context)
{
    return context==&provider &&
        ((active_program_role==FES_NANO_PROGRAM_ROLE_PR_SHELL &&
          fabric_stop.abi==FES_NANO_PROGRAM_PR_SHELL_ABI) ||
         (active_program_role==FES_NANO_PROGRAM_ROLE_STANDARD &&
          fabric_stop.abi==FES_NANO_PROGRAM_STANDARD_ABI)) &&
        identity_probe.reader==FES_NANO_READER_WINDOW &&
        ((identity_probe.stage==FES_ID_DDR_PREPARE && !provider.ddr_expected) ||
         (identity_probe.stage==FES_ID_CLOSE &&
          (provider.ddr_expected || active_program_role==FES_NANO_PROGRAM_ROLE_STANDARD))) &&
        fabric_owns(context)==1;
}
static int pr_scanout_read(void *context,uint32_t offset,uint32_t *value)
{
    switch(offset) {
    case 0x00:case 0x04:case 0x08:case 0x2c:case 0x30:case 0x34:case 0x38:
    case 0x48:case 0x54:case 0x58:case 0x5c:case 0x60:case 0x64:case 0x68:case 0x6c:case 0x70:
        break;
    default:return -1;
    }
    if(pr_scanout_owns(context)!=1)return -1;
    dsbsy();*value=mmio_read_32(FES_NANO_SPECTRUM48_SCANOUT_BASE+offset);dsbsy();
    return pr_scanout_owns(context)==1 ? 0 : -1;
}
static int pr_scanout_write(void *context,uint32_t offset,uint32_t value)
{
    if(offset!=0x0c || (value!=2U && value!=4U && value!=8U) ||
       identity_probe.stage!=FES_ID_CLOSE || pr_scanout_owns(context)!=1)return -1;
    dsbsy();mmio_write_32(FES_NANO_SPECTRUM48_SCANOUT_BASE+offset,value);dsbsy();
    return pr_scanout_owns(context)==1 ? 0 : -1;
}
#endif

static int probe_read(void *context,uint32_t offset,uint32_t *value)
{
    switch(offset) {
    case FES_DE25_DDR_PROBE_ID_OFFSET:case FES_DE25_DDR_PROBE_VERSION_OFFSET:
    case FES_DE25_DDR_PROBE_STATUS_OFFSET:case FES_DE25_DDR_PROBE_ACCEPTED_BYTES_OFFSET:
    case FES_DE25_DDR_PROBE_COMPLETED_BYTES_OFFSET:case FES_DE25_DDR_PROBE_ERROR_OFFSET:
    case FES_DE25_DDR_PROBE_ACTIVE_SEQUENCE_OFFSET:case FES_DE25_DDR_PROBE_ACTIVE_GENERATION_LO_OFFSET:
    case FES_DE25_DDR_PROBE_ACTIVE_GENERATION_HI_OFFSET:break;
    default:return -1;
    }
    if (fabric_owns(context)!=1) return -1;
    dsbsy();*value=mmio_read_32(FES_NANO_PROBE_CPU_BASE+offset);dsbsy();
    return fabric_owns(context)==1 ? 0 : -1;
}
static int probe_write(void *context,uint32_t offset,uint32_t value)
{
    if (offset!=FES_DE25_DDR_PROBE_COMMAND_OFFSET || value!=FES_DE25_DDR_PROBE_COMMAND_CANCEL ||
        identity_probe.stage!=FES_ID_CLOSE || fabric_owns(context)!=1) return -1;
    dsbsy();mmio_write_32(FES_NANO_PROBE_CPU_BASE+offset,value);dsbsy();
    return fabric_owns(context)==1 ? 0 : -1;
}
static void fabric_wait(void *context) { (void)context;udelay(10); }
static int master_failure(struct fes_nano_cold *s,int error)
{
    s->failed=1;s->valid=0;
    return error<0 ? error : -1;
}
#if defined(FES_NANO_MAC_COEXISTENCE_TRIAL) && FES_NANO_MAC_COEXISTENCE_TRIAL
static int mac_window_open(void);
static int mac_window_close(void);
#endif
static int cold_master_quiesce(void *context,uint32_t producers)
{
    struct fes_nano_cold *s=context;
    if (producers!=FES_NANO_PRODUCERS_ALL || identity_probe.first_error ||
        cold_master_owns(s,s->record.boot.owner,s->record.boot.epoch)!=1 || !s->control_expected)
        return master_failure(s,-1);
    if (!fabric_stop.attempted) fabric_generation=fes_nano_owned_bridges.state.generation;
#if defined(FES_NANO_MAC_COEXISTENCE_TRIAL) && FES_NANO_MAC_COEXISTENCE_TRIAL
    if(!fabric_stop.attempted && s->ddr_expected && identity_probe.reader==FES_NANO_READER_WINDOW &&
       mac_window_close())return master_failure(s,-1);
#endif
    int error=fes_nano_fabric_stop(&fabric_stop);
    if (fabric_reported_generation!=fabric_generation) {
        fabric_reported_generation=fabric_generation;
        if (error) {
            const struct fes_nano_fabric_progress *first=&fabric_stop.first_observed,*last=&fabric_stop.last_observed;
            NOTICE("FES_NANO_READER_STOP samples=%u last_poll=%u first_status=%x first_pending=%x last_status=%x last_pending=%x generation=%llu request_generation=%llu cookie=%llu ack_generation=%llu ack_cookie=%llu receipt=absent\n",
                fabric_stop.observations,fabric_stop.observed_poll,first->status,first->pending,last->status,last->pending,
                (unsigned long long)last->generation,(unsigned long long)last->request_generation,
                (unsigned long long)last->cookie,(unsigned long long)last->ack_generation,(unsigned long long)last->ack_cookie);
        }
        NOTICE("FES_NANO_MASTER_STOP status=%d owner=%llx generation=%llu reset=%x reader_reads=%u reader_polls=%u disable=%u probe_polls=%u cancel=%u complete=%u data=%s\n",
        error,(unsigned long long)fes_nano_owned_bridges.state.owner,
        (unsigned long long)fes_nano_owned_bridges.state.generation,fes_nano_owned_bridges.state.reset,
        fabric_stop.reads,fabric_stop.polls,fabric_stop.disable_issued,fabric_stop.probe.polls,
        fabric_stop.probe.cancel_issued,fabric_stop.done,s->ddr_expected ? "active" : "held");
#if defined(FES_NANO_WINDOW_PRESENT_DIAGNOSTIC) && FES_NANO_WINDOW_PRESENT_DIAGNOSTIC
        if(!error && s->ddr_expected) {
            const struct fes_nano_fabric_progress *last=&fabric_stop.last_observed;
            NOTICE("FES_NANO_WINDOW_READER_DRAIN owner=%llx generation=%llu reset=%x reader_generation=%llu request_generation=%llu cookie=%llu ack_generation=%llu ack_cookie=%llu status=%x pending=%x\n",
                (unsigned long long)fes_nano_owned_bridges.state.owner,
                (unsigned long long)fes_nano_owned_bridges.state.generation,fes_nano_owned_bridges.state.reset,
                (unsigned long long)last->generation,(unsigned long long)last->request_generation,
                (unsigned long long)last->cookie,(unsigned long long)last->ack_generation,
                (unsigned long long)last->ack_cookie,last->status,last->pending);
        }
#endif
    }
    return error ? master_failure(s,error) : 0;
}
static int cold_producer_sample(void *context,uint32_t *producers)
{
    struct fes_nano_cold *s=context;
    if (!producers || fabric_stop.failed)
        return master_failure(s,-1);
    /* Before the live identity match, only independent cold HPS containment is
     * known. boot.contained permits that bitmap while every data path is held.
     * After control closes, retain the receipt without reading a reset aperture. */
    if (fabric_stop.done && s->control_expected && fes_nano_fabric_stopped(&fabric_stop))
        return master_failure(s,fabric_stop.first_error);
    *producers=FES_NANO_PRODUCERS_HPS | (fabric_stop.done ? FES_NANO_PRODUCERS_FPGA : 0U);
#if defined(FES_NANO_MAC_MENU_SUPPLIER) && FES_NANO_MAC_MENU_SUPPLIER
    uint32_t released=0;
    if(fes_nano_menu_mac_reset_mask(s,&released)!=1)return master_failure(s,-1);
    if(released)*producers &= ~1U; /* EMAC0 is an active HPS producer. */
#endif
    return 0;
}
static int cold_master_quiescent(void *context,uint32_t *producers)
{
    struct fes_nano_cold *s=context;
    if (cold_master_owns(s,s->record.boot.owner,s->record.boot.epoch)!=1) return master_failure(s,-1);
    return cold_producer_sample(context,producers);
}
#if defined(FES_NANO_SHARED_USB) && FES_NANO_SHARED_USB
static int cold_master_snapshot(void *context,uint64_t owner,uint64_t epoch,struct fes_nano_cold_observation *out)
{
    struct fes_nano_cold *s=context;
    struct fes_nano_cold_observation observation;
    if (!out || !cold_master_cpu_scope()) return master_failure(s,-1);
    int error=fes_nano_cold_snapshot(s,owner,epoch,cold_producer_sample,s,&observation);
    if (error || !cold_master_cpu_scope()) return master_failure(s,error ? error : -1);
    *out=observation;return 0;
}
#endif

static struct fes_nano_fabric_stop new_fabric_stop(unsigned qualified)
{
    struct fes_nano_fabric_stop out={
        .io={&provider,fabric_owns,fabric_read,fabric_write,fabric_wait},
        .probe={.io={&provider,fabric_owns,probe_read,probe_write,fabric_wait}},
        .abi=FES_NANO_CONTROL_ABI,.build=FES_NANO_CONTROL_BUILD,
        .bus_base=FES_NANO_READER_BUS_BASE,.bytes=FES_NANO_READER_BYTES,.cookie=7,.qualified=qualified};
#if defined(FES_NANO_COLD_CONFIG) && FES_NANO_COLD_CONFIG
    if(configuration_program.initialized && fes_nano_program_build(&configuration_program,out.build))out.qualified=0;
#if defined(FES_NANO_PROGRAM_ROLES) && FES_NANO_PROGRAM_ROLES
    /* Only completion constructs this object after capture. The initial cold
     * identity setup precedes configuration_program initialization. */
    if(configuration_program.initialized) {
        uint32_t role=0,abi=0;
        if(fes_nano_program_role(&configuration_program,&role,&abi))out.qualified=0;
        else {
            out.abi=abi;
            out.bytes=role==FES_NANO_PROGRAM_ROLE_MENU ? (8U<<20) : FES_NANO_READER_BYTES;
#if defined(FES_NANO_SPECTRUM48) && FES_NANO_SPECTRUM48
            if(fes_nano_program_is_upload_shell_role(role)) {
                out.bytes=8U<<20;
                out.io=(struct fes_nano_fabric_stop_io){
                    &provider,spectrum_scanout_owns,spectrum_scanout_read,spectrum_scanout_write,fabric_wait};
            }
#endif
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
            if(role==FES_NANO_PROGRAM_ROLE_PR_SHELL || role==FES_NANO_PROGRAM_ROLE_STANDARD) {
                out.bytes=8U<<20;
                out.io=(struct fes_nano_fabric_stop_io){
                    &provider,pr_scanout_owns,pr_scanout_read,pr_scanout_write,fabric_wait};
            }
#endif
        }
    }
#endif
#endif
    return out;
}

#if defined(FES_NANO_WINDOW_READ_DIAGNOSTIC) && FES_NANO_WINDOW_READ_DIAGNOSTIC
#if !defined(FES_NANO_WINDOW_MEMORY) || !FES_NANO_WINDOW_MEMORY
#error "window reads require their complete boot-pinned arena"
#endif
#if defined(FES_NANO_DDR_READ_DIAGNOSTIC) && FES_NANO_DDR_READ_DIAGNOSTIC
#error "window reads cannot inherit the fixed-burst DDR recipe"
#endif
_Static_assert(FES_NANO_WINDOW_READ_ATTRS_VERIFIED==1,"sealed window adapter attributes required");
static unsigned window_prepared,window_issued;
void fes_nano_platform_window_report(unsigned phase)
{
    const struct fes_nano_bridge_snapshot *state=&fes_nano_owned_bridges.state;
    if(phase>=1 && phase<=3) {
        const char *scope=phase==1?"control":phase==2?"data":"close";
        NOTICE("FES_NANO_WINDOW_SCOPE phase=%s owner=%llx generation=%llu reset=%x\n",scope,
               (unsigned long long)state->owner,(unsigned long long)state->generation,state->reset);
    } else if(phase==4) {
        const struct fes_nano_bridge_closure *c=&fes_nano_owned_bridges.closure;
        state=&c->after;
        NOTICE("FES_NANO_WINDOW_CLOSURE owner=%llx generation=%llu reset=%x hardware_drained=%x data_remained_contained=%u producers_quiescent=%u fabric_acknowledged=%u\n",
               (unsigned long long)state->owner,(unsigned long long)state->generation,state->reset,
               c->hardware_drained,c->data_remained_contained,c->producers_quiescent,c->fabric_acknowledged);
    }
}
#if defined(FES_NANO_WINDOW_STORAGE_RETURN) && FES_NANO_WINDOW_STORAGE_RETURN
#if !defined(FES_NANO_WINDOW_PRESENT_DIAGNOSTIC) || !FES_NANO_WINDOW_PRESENT_DIAGNOSTIC || !defined(FES_NANO_CONTROLLED_SD) || !FES_NANO_CONTROLLED_SD
#error "window storage return requires matched presentation and controlled SD"
#endif
static uint64_t window_rearm_owner,window_rearm_generation,window_rearm_return;
int fes_nano_platform_window_return(uint64_t *generation)
{
    struct fes_nano_bridges *b=&fes_nano_owned_bridges;
    struct fes_nano_identity_probe *p=&identity_probe;
    const struct fes_nano_fabric_progress *last=&fabric_stop.last_observed;
    struct fes_nano_configuration *c=fes_nano_platform_configuration();
    uint64_t returned=0;
    if(!generation || !c || !c->initialized || !c->attempted || !c->prepared || !c->started || !c->finished ||
       c->failed || c->issued || c->pending ||
       c->completed!=c->bytes || !c->bytes || c->bridges!=b || c->owner!=b->state.owner ||
       !fabric_configuration_generation || c->generation!=fabric_configuration_generation ||
       !window_issued || window_prepared || !p->initialized || !p->attempted || p->active ||
       p->failed || p->first_error || p->cleanup_error || p->stage!=FES_ID_COMPLETE ||
       p->reader!=FES_NANO_READER_WINDOW || p->bridges!=b || provider.failed || !provider.valid ||
       provider.control_expected || provider.ddr_expected || provider.coherent_expected ||
       !fabric_stop.qualified || !fabric_stop.attempted || !fabric_stop.done || fabric_stop.failed ||
       fabric_stop.first_error || !fabric_stop.probe.done || fabric_stop.probe.failed ||
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
       ((active_program_role==FES_NANO_PROGRAM_ROLE_PR_SHELL ||
         active_program_role==FES_NANO_PROGRAM_ROLE_STANDARD) ?
           fabric_stop.abi!=(active_program_role==FES_NANO_PROGRAM_ROLE_STANDARD ?
                             FES_NANO_PROGRAM_STANDARD_ABI : FES_NANO_PROGRAM_PR_SHELL_ABI) :
           (!last->generation || last->generation!=last->request_generation || last->generation!=last->ack_generation ||
            !last->cookie || last->cookie!=last->ack_cookie || last->status!=FES_EMBEDDED_STATUS_DRAINED || last->pending)) ||
#else
       !last->generation || last->generation!=last->request_generation || last->generation!=last->ack_generation ||
       !last->cookie || last->cookie!=last->ack_cookie || last->status!=FES_EMBEDDED_STATUS_DRAINED || last->pending ||
#endif
       fabric_generation==UINT64_MAX || c->generation>UINT64_MAX-3 ||
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
       !((active_program_role==FES_NANO_PROGRAM_ROLE_PR_SHELL ||
          active_program_role==FES_NANO_PROGRAM_ROLE_STANDARD) ?
           ((fes_nano_bridges_window_return(b,&returned) && p->closure.hardware_drained==8U) ||
            (fes_nano_bridges_coherent_window_return(b,&returned) && p->closure.hardware_drained==12U)) :
           (fes_nano_bridges_window_return(b,&returned) && p->closure.hardware_drained==8U)) ||
#else
       !fes_nano_bridges_window_return(b,&returned) || p->closure.hardware_drained!=8U ||
#endif
       returned!=fabric_generation+1 || returned!=c->generation+3 ||
       p->closure.after.owner!=b->state.owner || p->closure.after.generation!=returned ||
       p->closure.after.reset!=FES_NANO_BRIDGES_ALL || p->closure.after.never_enabled ||
       !p->closure.after.masters_contained || p->closure.after.fabric!=FES_NANO_FABRIC_ABSENT ||
       p->closure.producers_quiescent!=1 || p->closure.fabric_acknowledged ||
       p->closure.data_remained_contained)
        return 0;
    *generation=returned;
    return 1;
}
int fes_nano_platform_window_rearm(uint64_t owner,uint64_t generation)
{
    struct fes_nano_configuration *c=fes_nano_platform_configuration();
    struct fes_nano_sd *s=&fes_nano_owned_sd;
    uint64_t returned=0;
    if(!owner || !generation || generation>UINT64_MAX-3 || window_rearm_generation ||
       !c || c->owner!=owner || generation<=c->generation ||
       !s->initialized || s->failed || s->active || s->prepared ||
       s->owner!=owner || !fes_nano_platform_window_return(&returned) || returned>UINT64_MAX-6)return 0;
    if(s->shared.valid) {
        if(generation!=returned || s->bridges!=&fes_nano_owned_bridges ||
           s->epoch!=fes_nano_owned_bridges.epoch)return 0;
    } else if(s->stopped_generation!=generation || generation!=returned+3 ||
              fes_nano_sd_returned(s,owner,returned,generation)) {
        return 0;
    }
    /* The dispatcher retires SD immediately after this consumed proof. New
     * configuration may then change c, but cannot replace this owned receipt. */
    window_rearm_owner=owner;window_rearm_generation=generation;window_rearm_return=returned;
    return 1;
}
#endif
static int window_gate(void)
{
    struct fes_nano_smmu_observation translation={0};
    struct fes_nano_ddr_firewall_observation firewall={0};
    int status=-1;
    if(provider.control_expected!=1 || provider.ddr_expected || provider.coherent_expected || smmu_owns(&provider)!=1)goto out;
    if(smmu_report(&provider,&translation) || firewall_report(&provider,&firewall)) { status=-5;goto out; }
#if defined(FES_NANO_SDM_INPUT_TRANSFER) && FES_NANO_SDM_INPUT_TRANSFER
    if(!nano_sdm_reader_observed(&translation) || fes_nano_sdm_source_reader_ready()!=1)goto out;
#else
    if(!translation.bypass_controls_clear)goto out;
#endif
    if(!translation.secure_implemented ||
       translation.registers.idr0!=0x080f7e3f || translation.registers.idr1!=0x0e739d18 ||
       translation.registers.aidr!=1 || translation.registers.s_idr1!=0x80000018 ||
       !firewall.layout_known || !firewall.window_covered)goto out;
    status=0;
out:
    NOTICE("FES_NANO_WINDOW_GATE status=%d owner=%llx generation=%llu reset=%x bytes=%u permit=%s\n",
        status,(unsigned long long)fes_nano_owned_bridges.state.owner,
        (unsigned long long)fes_nano_owned_bridges.state.generation,fes_nano_owned_bridges.state.reset,active_reader_bytes(),
        status?"denied":"owned-read");
    return status;
}
int fes_nano_platform_window_prepare(void)
{
    if(window_prepared || window_issued || fabric_stop.attempted ||
       !identity_probe.active || identity_probe.reader!=FES_NANO_READER_WINDOW ||
       identity_probe.stage!=FES_ID_DDR_PREPARE || smmu_owns(&provider)!=1)return -1;
    fabric_generation=fes_nano_owned_bridges.state.generation;
    struct fes_nano_fabric_stop idle=fabric_stop;
    /* No preparation callback may stop a busy producer to manufacture IDLE. */
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
    if(((active_program_role==FES_NANO_PROGRAM_ROLE_PR_SHELL ||
         active_program_role==FES_NANO_PROGRAM_ROLE_STANDARD) ?
        fes_nano_fabric_scanout_ready(&idle) :
        (fes_nano_fabric_stop(&idle) || idle.disable_issued || idle.probe.cancel_issued)) || window_gate())return -1;
#else
    if(fes_nano_fabric_stop(&idle) || idle.disable_issued || idle.probe.cancel_issued || window_gate())return -1;
#endif
    window_prepared=1;
    return 0;
}
int fes_nano_platform_ddr_target(unsigned open)
{
    if(!identity_probe.active || identity_probe.reader!=FES_NANO_READER_WINDOW ||
       identity_probe.bridges!=&fes_nano_owned_bridges || open>1)return -1;
    if(open) {
        if(!window_prepared || window_issued || identity_probe.stage!=FES_ID_DDR_RELEASE)return -1;
        window_prepared=0;window_issued=1;
        if(window_gate())return -1;
#if defined(FES_NANO_MAC_COEXISTENCE_TRIAL) && FES_NANO_MAC_COEXISTENCE_TRIAL
        if(mac_window_open())return -1;
#endif
        return fes_nano_cold_ddr_target(&provider,provider.record.boot.owner,provider.record.boot.epoch);
    }
    if(!window_issued || identity_probe.stage!=FES_ID_CLOSE || !fabric_stop.done || fabric_stop.failed)return -1;
    return fes_nano_cold_ddr_close_target(&provider,provider.record.boot.owner,provider.record.boot.epoch);
}
int fes_nano_platform_coherent_target(unsigned open)
{
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
    if(!identity_probe.active || identity_probe.reader!=FES_NANO_READER_WINDOW ||
       identity_probe.bridges!=&fes_nano_owned_bridges || open>1 ||
       (active_program_role!=FES_NANO_PROGRAM_ROLE_PR_SHELL &&
        active_program_role!=FES_NANO_PROGRAM_ROLE_STANDARD))return -1;
    if(open) {
        if(!window_prepared || window_issued || identity_probe.stage!=FES_ID_DDR_RELEASE)return -1;
        window_prepared=0;window_issued=1;
        if(window_gate())return -1;
#if defined(FES_NANO_MAC_COEXISTENCE_TRIAL) && FES_NANO_MAC_COEXISTENCE_TRIAL
        if(mac_window_open())return -1;
#endif
        return fes_nano_cold_coherent_target(&provider,provider.record.boot.owner,provider.record.boot.epoch);
    }
    if(!window_issued || identity_probe.stage!=FES_ID_CLOSE || !fabric_stop.done || fabric_stop.failed)return -1;
    return fes_nano_cold_coherent_close_target(&provider,provider.record.boot.owner,provider.record.boot.epoch);
#else
    (void)open;
    return -1;
#endif
}
#endif

#if defined(FES_NANO_DDR_READ_DIAGNOSTIC) && FES_NANO_DDR_READ_DIAGNOSTIC
_Static_assert(FES_NANO_DDR_READ_ATTRS_VERIFIED==1,"sealed DDR adapter attributes required");
static struct fes_nano_ddr_read ddr_reader;
static unsigned ddr_prepared,ddr_issued;
static uint64_t ddr_generation;
static int ddr_gate(struct fes_nano_cold *s)
{
    struct fes_nano_smmu_observation translation={0};
    struct fes_nano_ddr_firewall_observation firewall={0};
    unsigned words=0;int status=-1;
    if (smmu_owns(s)!=1) goto out;
    if (smmu_report(s,&translation) || firewall_report(s,&firewall)) { status=-5;goto out; }
    if (!translation.bypass_controls_clear || !translation.secure_implemented ||
        translation.registers.idr0!=0x080f7e3f || translation.registers.idr1!=0x0e739d18 ||
        translation.registers.aidr!=1 || translation.registers.s_idr1!=0x80000018 ||
        !firewall.layout_known || !firewall.window_covered) goto out;
    /* The pinned arena belongs to this single CPU until reboot. Check its
     * complete fixed pattern in place; no pointer/digest comes from NS and
     * neither caches nor translation controls are changed to obtain access. */
    for (unsigned i=0;i<FES_NANO_READER_BYTES/4;i++) {
        if (firewall_owns(s)!=1) goto out;
        dsbsy();uint32_t value=mmio_read_32(FES_NANO_READER_CPU_BASE+4*i);dsbsy();words++;
        if (value!=fes_nano_ddr_read_pattern(i) || firewall_owns(s)!=1) goto out;
    }
    status=0;
out:
    NOTICE("FES_NANO_DDR_GATE status=%d owner=%llx generation=%llu reset=%x pattern_words=%u permit=bounded-read\n",
        status,(unsigned long long)fes_nano_owned_bridges.state.owner,
        (unsigned long long)fes_nano_owned_bridges.state.generation,fes_nano_owned_bridges.state.reset,words);
    return status;
}
static int ddr_prepare(void *context)
{
    struct fes_nano_cold *s=context;
    if (ddr_prepared || ddr_issued || fabric_stop.attempted || identity_probe.reader!=2 ||
        identity_probe.stage!=FES_ID_DDR_PREPARE || smmu_owns(s)!=1) return -1;
    fabric_generation=fes_nano_owned_bridges.state.generation;
    struct fes_nano_fabric_stop idle=fabric_stop;
    /* Preparation's MMIO callbacks reject all writes. An unexpectedly active
     * master cannot be stopped and silently turned into a fresh start. */
    if (fes_nano_fabric_stop(&idle) || idle.disable_issued || idle.probe.cancel_issued || ddr_gate(s)) return -1;
    ddr_prepared=1;
    return 0;
}
int fes_nano_platform_ddr_target(unsigned open)
{
    if (!identity_probe.active || identity_probe.reader!=2 ||
        identity_probe.bridges!=&fes_nano_owned_bridges || open>1) return -1;
    if (open) {
        if (!ddr_prepared || ddr_issued || identity_probe.stage!=FES_ID_DDR_RELEASE) return -1;
        ddr_prepared=0;ddr_issued=1;
        /* Fresh use-point check immediately precedes the exact DDR-only raw
         * enable. An earlier observation or preparation receipt cannot grant it. */
        if (ddr_gate(&provider)) return -1;
        ddr_generation=fes_nano_owned_bridges.state.generation+1;
        return fes_nano_cold_ddr_target(&provider,provider.record.boot.owner,provider.record.boot.epoch);
    }
    if (!ddr_issued || !ddr_reader.done || ddr_reader.failed || identity_probe.stage!=FES_ID_CLOSE ||
        !fabric_stop.done || fabric_stop.failed) return -1;
    return fes_nano_cold_ddr_close_target(&provider,provider.record.boot.owner,provider.record.boot.epoch);
}
static int ddr_owns(void *context)
{
    struct fes_nano_cold *s=context;
    return ddr_issued && identity_probe.active && identity_probe.reader==2 && !identity_probe.first_error &&
        identity_probe.stage==FES_ID_DDR_READ && s->control_expected==1 && s->ddr_expected==1 &&
        fes_nano_owned_bridges.state.generation==ddr_generation && fes_nano_owned_bridges.state.reset==5 &&
        cold_master_owns(s,s->record.boot.owner,s->record.boot.epoch)==1;
}
static int ddr_read_word(void *context,uint32_t offset,uint32_t *value)
{
    if (ddr_owns(context)!=1 || offset&3U ||
        (offset>0x4c && offset!=0x94 && offset!=0x98 && offset!=0xa0 && offset!=0xa4 &&
         offset!=0xa8 && offset!=0xac && offset!=0xb0 && offset!=0xb4 && offset!=0xb8) ||
        offset==FES_EMBEDDED_REG_COMMAND) return -1;
    NOTICE("FES_NANO_DDR_ACCESS phase=before ordinal=%u offset=%x value=0\n",ddr_reader.reads,offset);
    dsbsy();*value=mmio_read_32(FES_NANO_CONTROL_BASE+offset);dsbsy();
    NOTICE("FES_NANO_DDR_ACCESS phase=after ordinal=%u offset=%x value=%x\n",ddr_reader.reads,offset,*value);
    return ddr_owns(context)==1 ? 0 : -1;
}
static int ddr_write_word(void *context,uint32_t offset,uint32_t value)
{
    unsigned phase=ddr_reader.phase;
    unsigned valid=(phase==FES_DDR_READ_ENABLE &&
        ((offset==FES_EMBEDDED_REG_REQUEST_GENERATION_LO && value==1) ||
         (offset==FES_EMBEDDED_REG_REQUEST_GENERATION_HI && !value) ||
         (offset==FES_EMBEDDED_REG_COMMAND && value==FES_EMBEDDED_COMMAND_ENABLE))) ||
        (phase==FES_DDR_READ_OFFER && ((offset==0x84 && value==FES_NANO_READER_BUS_BASE) ||
         (offset==0x88 && value==1) || (offset==0x80 && value==8))) ||
        (phase==FES_DDR_READ_DISABLE &&
         ((offset==FES_EMBEDDED_REG_REQUEST_COOKIE_LO && value==7) ||
          (offset==FES_EMBEDDED_REG_REQUEST_COOKIE_HI && !value) ||
          (offset==FES_EMBEDDED_REG_COMMAND && value==FES_EMBEDDED_COMMAND_DISABLE)));
    if (!valid || ddr_owns(context)!=1) return -1;
    NOTICE("FES_NANO_DDR_WRITE phase=before offset=%x value=%x\n",offset,value);
    dsbsy();mmio_write_32(FES_NANO_CONTROL_BASE+offset,value);dsbsy();
    NOTICE("FES_NANO_DDR_WRITE phase=after offset=%x value=%x\n",offset,value);
    return ddr_owns(context)==1 ? 0 : -1;
}
static void ddr_trace(void *context,unsigned phase)
{
    (void)context;
    NOTICE("FES_NANO_DDR_READ phase=%u owner=%llx generation=%llu reset=%x reads=%u writes=%u polls=%u\n",
        phase,(unsigned long long)fes_nano_owned_bridges.state.owner,
        (unsigned long long)fes_nano_owned_bridges.state.generation,fes_nano_owned_bridges.state.reset,
        ddr_reader.reads,ddr_reader.writes,ddr_reader.polls);
}
static int ddr_cycle(void *context)
{
    if (ddr_owns(context)!=1 || ddr_reader.attempted) return -1;
    ddr_reader=(struct fes_nano_ddr_read){.io={context,ddr_owns,ddr_read_word,ddr_write_word,fabric_wait,ddr_trace},
        .abi=FES_NANO_CONTROL_ABI,.build=FES_NANO_CONTROL_BUILD,.bus_base=FES_NANO_READER_BUS_BASE,
        .window_bytes=FES_NANO_READER_BYTES,.qualified=1};
    struct fes_nano_ddr_read_observation observed={0};
    int status=fes_nano_ddr_read(&ddr_reader,&observed);
    NOTICE("FES_NANO_DDR_RESULT status=%d bytes=%u checksum=%x data0=%x data1=%x data2=%x data3=%x generation=%llu cookie=%llu\n",
        status,observed.returned_bytes,observed.checksum,observed.last_data[0],observed.last_data[1],observed.last_data[2],observed.last_data[3],
        (unsigned long long)observed.generation,(unsigned long long)observed.cookie);
    return status;
}
#endif
#endif
static int identity_configured(void *context)
{
    struct fes_nano_cold *s=context;
    uint32_t response[6]={0};unsigned words=6;
    if (s->control_expected || fes_nano_cold_owns(s,s->record.boot.owner,s->record.boot.epoch)!=1) return -1;
    /* CONFIG_STATUS only. The legacy ISDONE frontend can mutate bridge state.
     * Keep the response on the secure stack and require its complete shape. */
    NOTICE("FES_NANO_CONFIG_QUERY command=4 words=6\n");
#if defined(FES_NANO_SDM_INPUT_TRANSFER) && FES_NANO_SDM_INPUT_TRANSFER
    if(fes_nano_sdm_transfer_control_begin())return -5;
#endif
    int status=mailbox_send_cmd(MBOX_JOB_ID,MBOX_CONFIG_STATUS,0,0,CMD_CASUAL,response,&words);
#if defined(FES_NANO_SDM_INPUT_TRANSFER) && FES_NANO_SDM_INPUT_TRANSFER
    if(fes_nano_sdm_transfer_control_finish(status,words)){
        status=-1;words=0;memset(response,0,sizeof(response));
    }
#endif
    unsigned valid=status==0 && words==6;
    unsigned ready=valid && response[0]==0 && (response[2]&PIN_STATUS_NSTATUS) &&
        (response[3]&(SOFTFUNC_STATUS_CONF_DONE|SOFTFUNC_STATUS_INIT_DONE))==
            (SOFTFUNC_STATUS_CONF_DONE|SOFTFUNC_STATUS_INIT_DONE) &&
        !(response[3]&SOFTFUNC_STATUS_SEU_ERROR);
    NOTICE("FES_NANO_CONFIG_STATUS status=%d words=%u state=%x version=%x pins=%x soft=%x error_location=%x error_details=%x ready=%u\n",
           status,words,response[0],response[1],response[2],response[3],response[4],response[5],ready);
#ifdef FES_NANO_READER_CPU_BASE
    if (valid && (smmu_report(s,0) || firewall_report(s,0))) return -5;
#endif
    return valid ? (int)ready : -5;
}
void fes_nano_platform_identity_report(void)
{
    if (!identity_probe.failed || identity_reported++) return;
    NOTICE("FES_NANO_IDENTITY_FAILURE stage=%u error=%d cleanup=%d reads=%u base=%lx\n",
           identity_probe.stage,identity_probe.first_error,identity_probe.cleanup_error,
           identity_probe.reads,(unsigned long)FES_NANO_CONTROL_BASE);
}
static void identity_trace(void *context, unsigned stage)
{
    (void)context;
    if (stage==FES_ID_COMPLETE && identity_probe.reader==2) {
        const struct fes_nano_bridge_closure *c=&identity_probe.closure;
        NOTICE("FES_NANO_DDR_CLOSURE owner=%llx generation=%llu reset=%x hardware_drained=%x data_remained_contained=%u producers_quiescent=%u fabric_acknowledged=%u\n",
            (unsigned long long)c->after.owner,(unsigned long long)c->after.generation,c->after.reset,
            c->hardware_drained,c->data_remained_contained,c->producers_quiescent,c->fabric_acknowledged);
    }
    if (stage>=FES_ID_DDR_PREPARE && stage<=FES_ID_DDR_VERIFY) {
        NOTICE("FES_NANO_DDR_CONTROL phase=%u owner=%llx generation=%llu reset=%x\n",stage,
               (unsigned long long)fes_nano_owned_bridges.state.owner,
               (unsigned long long)fes_nano_owned_bridges.state.generation,fes_nano_owned_bridges.state.reset);
        return;
    }
    if (stage>=FES_ID_READER_ENABLED && stage<=FES_ID_READER_DRAINED) {
        NOTICE("FES_NANO_READER_CYCLE phase=%u reader_generation=1 cookie=7 owner=%llx generation=%llu reset=%x\n",stage,
               (unsigned long long)fes_nano_owned_bridges.state.owner,
               (unsigned long long)fes_nano_owned_bridges.state.generation,
               fes_nano_owned_bridges.state.reset);
        return;
    }
    const char *name=stage==FES_ID_OPEN?"open":stage==FES_ID_READ?"read":
                     stage==FES_ID_CLOSE?"close":stage==FES_ID_COMPLETE?"closed":"contain";
    NOTICE("FES_NANO_IDENTITY phase=%s owner=%llx generation=%llu reset=%x base=%lx\n",name,
           (unsigned long long)fes_nano_owned_bridges.state.owner,
           (unsigned long long)fes_nano_owned_bridges.state.generation,
           fes_nano_owned_bridges.state.reset,(unsigned long)FES_NANO_CONTROL_BASE);
}
int fes_nano_platform_control_target(unsigned open)
{
    if (!identity_probe.active || identity_probe.bridges!=&fes_nano_owned_bridges) return -1;
#ifdef FES_NANO_READER_CPU_BASE
    if (!open && (!fabric_stop.done || fabric_stop.failed)) return -1;
#endif
    return fes_nano_cold_control_target(&provider,fes_nano_owned_bridges.state.owner,
                                          fes_nano_owned_bridges.epoch,open);
}
static int identity_read(void *context, uint32_t offset, uint32_t *value)
{
    struct fes_nano_cold *s=context;
    /* Each CSR uses the explicitly selected live CPU contract. Never change
     * translation or cache state as a fallback after a failed observation. */
    if (!identity_probe.active || !s->control_expected || !FES_COLD_CPU_MODE() ||
        (offset>FES_EMBEDDED_REG_ACK_COOKIE_HI &&
         (!identity_probe.reader || (offset!=0x8c && offset!=0x90))) || offset&3U ||
        fes_nano_cold_owns(s,s->record.boot.owner,s->record.boot.epoch)!=1) return -1;
    dsbsy();
    NOTICE("FES_NANO_IDENTITY_ACCESS phase=before ordinal=%u offset=%x value=0\n",identity_probe.reads,offset);
    *value=mmio_read_32(FES_NANO_CONTROL_BASE+offset);
    NOTICE("FES_NANO_IDENTITY_ACCESS phase=after ordinal=%u offset=%x value=%x\n",identity_probe.reads,offset,*value);
    dsbsy();
    return !FES_COLD_CPU_MODE() || fes_nano_cold_owns(s,s->record.boot.owner,s->record.boot.epoch)!=1 ? -1 : 0;
}
static int identity_write(void *context, uint32_t offset, uint32_t value)
{
    struct fes_nano_cold *s=context;
    if (!identity_probe.reader || !identity_probe.active || !s->control_expected ||
        !FES_COLD_CPU_MODE() ||
        fes_nano_cold_owns(s,s->record.boot.owner,s->record.boot.epoch)!=1) return -1;
    switch(offset) {
    case FES_EMBEDDED_REG_REQUEST_GENERATION_LO:case FES_EMBEDDED_REG_REQUEST_GENERATION_HI:
    case FES_EMBEDDED_REG_REQUEST_COOKIE_LO:case FES_EMBEDDED_REG_REQUEST_COOKIE_HI:
    case FES_EMBEDDED_REG_COMMAND:case 0x80:case 0x84:case 0x88:break;
    default:return -1;
    }
    dsbsy();
    NOTICE("FES_NANO_READER_WRITE phase=before offset=%x value=%x\n",offset,value);
    mmio_write_32(FES_NANO_CONTROL_BASE+offset,value);dsbsy();
    NOTICE("FES_NANO_READER_WRITE phase=after offset=%x value=%x\n",offset,value);
    return !FES_COLD_CPU_MODE() || fes_nano_cold_owns(s,s->record.boot.owner,s->record.boot.epoch)!=1 ? -1 : 0;
}
static int identity_contain(void *context)
{
    struct fes_nano_cold *s=context;
    uintptr_t address=FES_NANO_COLD_RSTMGR+0x2c;
    uint32_t before=mmio_read_32(address);
    /* Failure recovery asserts only control reset. An unexpected data path
     * opening remains a failure; this callback supplies no active data drain. */
    mmio_write_32(address,before|FES_NANO_BRIDGES_CONTROL);dsbsy();
    uint32_t after=mmio_read_32(address);dsbsy();
    s->failed=1;s->valid=0;
    return (before&FES_NANO_BRIDGES_DATA)==FES_NANO_BRIDGES_DATA &&
           (after&FES_NANO_BRIDGES_ALL)==FES_NANO_BRIDGES_ALL ? 0 : -1;
}
int fes_nano_platform_identity_setup(void)
{
    static const uint8_t context[32]=FES_NANO_HPS_CONTEXT_SHA;
    static const uint8_t map[32]=FES_NANO_CONTROL_MAP_SHA;
    static const uint32_t build[4]=FES_NANO_CONTROL_BUILD;
    unsigned context_nonzero=0,map_nonzero=0;
    for(unsigned i=0;i<32;i++) { context_nonzero|=context[i];map_nonzero|=map[i]; }
    uint64_t sctlr=read_sctlr_el3();
    unsigned qualified=context_nonzero && map_nonzero && FES_COLD_CPU_MODE_FROM(sctlr) &&
        FES_NANO_CONTROL_BASE>=0x20000000UL && FES_NANO_CONTROL_BASE<=0x3fffff00UL &&
        !(FES_NANO_CONTROL_BASE&3U);
    struct fes_nano_identity_ops io={.context=&provider,.configured=identity_configured,.read32=identity_read,.contain=identity_contain,.trace=identity_trace,.write32=identity_write};
#if defined(FES_NANO_DDR_READ_DIAGNOSTIC) && FES_NANO_DDR_READ_DIAGNOSTIC
    io.ddr_prepare=ddr_prepare;io.ddr_cycle=ddr_cycle;
#endif
    int result=fes_nano_identity_init(&identity_probe,&fes_nano_owned_bridges,io,
                                      FES_NANO_CONTROL_ABI,build,qualified);
#ifdef FES_NANO_READER_CPU_BASE
    if (!result) fabric_stop=new_fabric_stop(qualified);
#endif
    if (result) NOTICE("FES_NANO_IDENTITY_FAILURE stage=%u error=%d sctlr=%llx base=%lx\n",
                      identity_probe.stage,identity_probe.first_error,(unsigned long long)sctlr,
                      (unsigned long)FES_NANO_CONTROL_BASE);
    return result ? -1 : 1;
}
#endif

#if defined(FES_NANO_COLD_CONFIG) && FES_NANO_COLD_CONFIG
#if !defined(FES_NANO_CONTROL_PROBE) || !FES_NANO_CONTROL_PROBE
#error "Cold configuration requires the source-bound control profile"
#endif
#include "sha.h"
static struct fes_nano_configuration configuration;
#if defined(FES_NANO_SPECTRUM48) && FES_NANO_SPECTRUM48
int fes_nano_platform_spectrum48_ready(struct fes_nano_configuration *c,uint64_t owner,uint64_t generation)
{
    struct fes_nano_bridge_snapshot current;
    if(c!=&configuration || !owner || c->owner!=owner || c->generation==UINT64_MAX ||
       generation!=c->generation+1 || generation!=fabric_configuration_generation+1 ||
       fabric_generation || fabric_stop.attempted || identity_probe.stage!=FES_ID_OPEN ||
       fes_nano_bridges_observe(&fes_nano_owned_bridges,&current) ||
       current.owner!=owner || current.generation!=generation || current.reset!=FES_NANO_BRIDGES_DATA ||
       !current.masters_contained)return -1;
    fabric_generation=generation;
    fabric_stop.cookie=generation;
    return fes_nano_fabric_scanout_ready(&fabric_stop);
}
#endif
/* Diagnostic time only; these counters never grant configuration authority. */
static uint64_t configuration_hash_ticks;
struct fes_nano_configuration *fes_nano_platform_configuration(void) { return &configuration; }
int fes_nano_platform_configuration_diagnostic_ready(void)
{
    return FES_COLD_CPU_MODE() && !provider.control_expected &&
           fes_nano_cold_owns(&provider,provider.record.boot.owner,provider.record.boot.epoch)==1;
}
static int configuration_guard(void *context,uint64_t owner,uint64_t generation)
{
    struct fes_nano_bridge_snapshot current;
    return context!=&provider || !fes_nano_platform_configuration_diagnostic_ready() ||
        GET_EL(read_current_el())!=MODE_EL3 || fes_nano_cold_cpu_release_locked()!=1 ||
        captured.core!=MPIDR_AFFLVL1_VAL(read_mpidr()) || fes_nano_owned_bridges.device_lease ||
        fes_nano_bridges_observe(&fes_nano_owned_bridges,&current) ||
        current.owner!=owner || current.generation!=generation ||
        current.reset!=FES_NANO_BRIDGES_ALL || !current.masters_contained ? -1 : 0;
}
static int configuration_descriptor(void *context,uint8_t result[FES_NANO_PROGRAM_HEADER_BYTES])
{
    if(context!=&provider || !fes_nano_platform_configuration_diagnostic_ready())return -1;
    dsbsy();
    memcpy(result,(const void *)(uintptr_t)(FES_NANO_CONFIG_BASE+FES_NANO_CONFIG_ARENA_SIZE-
                                          FES_NANO_PROGRAM_METADATA_BYTES),FES_NANO_PROGRAM_HEADER_BYTES);
    dsbsy();
    return fes_nano_platform_configuration_diagnostic_ready() ? 0 : -1;
}
static int configuration_bind(void *context,uint64_t owner,uint64_t generation,uint32_t *bytes)
{
    if(context!=&provider || !bytes || fes_nano_program_capture(&configuration_program,owner,generation))return -1;
    *bytes=configuration_program.bytes;
    return 0;
}
/* Verify ownership, bridge containment, arena bounds, and captured chunk
 * metadata on each transfer step. Upfront EL1 preflight validates payload
 * bytes; per-chunk EL3 SHA-384 re-hashing is intentionally omitted on this
 * single-owner games-machine target for core-load speed. */
static int configuration_check(void *context, uint64_t address, uint32_t bytes, unsigned whole)
{
    struct fes_nano_cold *s=context;
    const uint8_t *expected;
    if(whole>1 || s->control_expected || !FES_COLD_CPU_MODE() ||
       fes_nano_cold_owns(s,s->record.boot.owner,s->record.boot.epoch)!=1 ||
       configuration_guard(context,configuration.owner,configuration.generation) ||
       address<FES_NANO_CONFIG_BASE || address-FES_NANO_CONFIG_BASE>UINT32_MAX)return -1;
    expected=fes_nano_program_expected(&configuration_program,(uint32_t)(address-FES_NANO_CONFIG_BASE),bytes,whole);
    return expected ? 0 : -1;
}
#ifdef FES_NANO_READER_CPU_BASE
#if defined(FES_NANO_SPECTRUM48) && FES_NANO_SPECTRUM48
static int spectrum48_held_return(const struct fes_nano_bridges *,uint64_t *);
#endif
static int configuration_return_generation(uint64_t owner,uint64_t generation)
{
    uint64_t returned;
#if defined(FES_NANO_WINDOW_STORAGE_RETURN) && FES_NANO_WINDOW_STORAGE_RETURN
#if defined(FES_NANO_PROGRAM_ROLES) && FES_NANO_PROGRAM_ROLES
    if(active_program_role==FES_NANO_PROGRAM_ROLE_MENU
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
       || active_program_role==FES_NANO_PROGRAM_ROLE_PR_SHELL
       || active_program_role==FES_NANO_PROGRAM_ROLE_STANDARD
#endif
       ) {
#endif
    struct fes_nano_sd *s=&fes_nano_owned_sd;
    if(s->shared.valid) {
        return window_rearm_owner==owner && window_rearm_generation==generation &&
            window_rearm_return && generation==window_rearm_return &&
            s->initialized && !s->failed && !s->active && !s->prepared &&
            s->bridges==&fes_nano_owned_bridges && s->owner==owner &&
            s->epoch==fes_nano_owned_bridges.epoch &&
            fabric_generation!=UINT64_MAX && window_rearm_return==fabric_generation+1 &&
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
            ((active_program_role==FES_NANO_PROGRAM_ROLE_PR_SHELL ||
              active_program_role==FES_NANO_PROGRAM_ROLE_STANDARD) ?
                (fes_nano_bridges_window_return(&fes_nano_owned_bridges,&returned) ||
                 fes_nano_bridges_coherent_window_return(&fes_nano_owned_bridges,&returned)) :
                fes_nano_bridges_window_return(&fes_nano_owned_bridges,&returned)) &&
#else
            fes_nano_bridges_window_return(&fes_nano_owned_bridges,&returned) &&
#endif
            returned==window_rearm_return;
    }
    return window_rearm_owner==owner && window_rearm_generation==generation &&
        window_rearm_return && window_rearm_return<=UINT64_MAX-3 && generation==window_rearm_return+3 &&
        s->initialized && !s->failed && !s->active && !s->prepared && s->bridges==&fes_nano_owned_bridges &&
        s->owner==owner && s->epoch==fes_nano_owned_bridges.epoch &&
        s->return_generation==window_rearm_return && s->grant_generation==window_rearm_return &&
        s->stopped_generation==generation &&
        fabric_generation!=UINT64_MAX && window_rearm_return==fabric_generation+1 &&
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
        ((active_program_role==FES_NANO_PROGRAM_ROLE_PR_SHELL ||
          active_program_role==FES_NANO_PROGRAM_ROLE_STANDARD) ?
            (fes_nano_bridges_window_return(&fes_nano_owned_bridges,&returned) ||
             fes_nano_bridges_coherent_window_return(&fes_nano_owned_bridges,&returned)) :
            fes_nano_bridges_window_return(&fes_nano_owned_bridges,&returned)) &&
#else
        fes_nano_bridges_window_return(&fes_nano_owned_bridges,&returned) &&
#endif
        returned==window_rearm_return;
#if defined(FES_NANO_PROGRAM_ROLES) && FES_NANO_PROGRAM_ROLES
    }
#endif
#endif
#if !defined(FES_NANO_WINDOW_STORAGE_RETURN) || !FES_NANO_WINDOW_STORAGE_RETURN || (defined(FES_NANO_PROGRAM_ROLES) && FES_NANO_PROGRAM_ROLES)
    if(fabric_generation==UINT64_MAX ||
       !fes_nano_bridges_held_return(&fes_nano_owned_bridges,&returned) ||
       returned!=fabric_generation+1)return 0;
#if defined(FES_NANO_SPECTRUM48) && FES_NANO_SPECTRUM48
    if(fes_nano_program_is_upload_shell_role(active_program_role) &&
       spectrum48_held_return(&fes_nano_owned_bridges,&returned)!=1)return 0;
#endif
    if(generation==returned)return 1;
#if defined(FES_NANO_CONTROLLED_SD) && FES_NANO_CONTROLLED_SD
    return fes_nano_sd_returned(&fes_nano_owned_sd,owner,returned,generation)==0;
#else
    (void)owner;return 0;
#endif
#endif
}
#endif
#if defined(FES_NANO_COLD_ROM) && FES_NANO_COLD_ROM
#include "nano_rom_platform.inc"
#endif
#if defined(FES_NANO_INITIAL_TAPE) && FES_NANO_INITIAL_TAPE
#include "nano_tape_platform.inc"
#endif
static int configuration_complete(void *context, uint64_t owner, uint64_t generation, unsigned rearmed)
{
    struct fes_nano_bridge_snapshot current;
    if(context!=&provider || configuration.bridges!=&fes_nano_owned_bridges ||
       !configuration.initialized || !configuration.prepared || !configuration.started ||
       configuration.finished || configuration.failed || configuration.issued || configuration.pending ||
       configuration.completed!=configuration.bytes || !configuration.bytes ||
       configuration.owner!=owner || configuration.generation!=generation || configuration.rearmed!=rearmed ||
       !fes_nano_platform_configuration_diagnostic_ready() ||
       fes_nano_bridges_observe(&fes_nano_owned_bridges,&current) || current.owner!=owner ||
       current.generation!=generation || current.reset!=FES_NANO_BRIDGES_ALL || !current.masters_contained ||
       current.never_enabled!=(rearmed ? 0U : 1U))return -1;
#ifdef FES_NANO_READER_CPU_BASE
    if(!identity_probe.initialized || identity_probe.active || identity_probe.failed ||
       identity_probe.first_error || identity_probe.cleanup_error || fabric_stop.qualified!=1 ||
       fabric_stop.failed || fabric_stop.first_error || fabric_stop.probe.failed)return -1;
#if defined(FES_NANO_DDR_READ_DIAGNOSTIC) && FES_NANO_DDR_READ_DIAGNOSTIC
    if(rearmed)return -1; /* Active-DDR runtime state has no repeated-load contract. */
#endif
    if(rearmed ? (!fabric_configuration_generation || generation<=fabric_configuration_generation ||
                  !fabric_stop.attempted || !fabric_stop.done || !fabric_stop.probe.done ||
                  !configuration_return_generation(owner,generation) ||
                  identity_probe.stage!=FES_ID_COMPLETE) :
                 (fabric_configuration_generation || fabric_stop.attempted || fabric_stop.done))return -1;
    uint64_t previous=fabric_configuration_generation;
    /* A successful new configuration ends the preceding owned activation.
     * Construct a fresh stop from the compiled inventory; never reset a failed
     * activation or accept its cached reader/probe receipts for the new image. */
    fabric_stop=new_fabric_stop(1);
    if(fabric_stop.qualified!=1)return -1;
    fabric_configuration_generation=generation;fabric_generation=0;
    NOTICE("FES_NANO_FABRIC_ACTIVATION owner=%llx generation=%llu previous=%llu rearm=%u complete=1 data_held=1\n",
           (unsigned long long)owner,(unsigned long long)generation,(unsigned long long)previous,rearmed);
#endif
    if(fes_nano_program_build(&configuration_program,identity_probe.build))return -1;
#if defined(FES_NANO_COLD_ROM) && FES_NANO_COLD_ROM
#if defined(FES_NANO_PROGRAM_ROLES) && FES_NANO_PROGRAM_ROLES
    uint32_t role=0,abi=0;
    if(fes_nano_program_role(&configuration_program,&role,&abi))return -1;
    if(role==FES_NANO_PROGRAM_ROLE_COMPUTER ? computer_rom_prepare(owner,generation) :
                                             computer_rom_retire(owner,generation))return -1;
    if(fes_nano_program_control_activate(&configuration,&configuration_program))return -1;
    active_program_role=role;
#if defined(FES_NANO_INITIAL_TAPE) && FES_NANO_INITIAL_TAPE
    if(computer_tape_prepare(owner,generation,role==FES_NANO_PROGRAM_ROLE_COMPUTER))return -1;
#endif
#else
    if(computer_rom_prepare(owner,generation))return -1;
#if defined(FES_NANO_INITIAL_TAPE) && FES_NANO_INITIAL_TAPE
    if(computer_tape_prepare(owner,generation,1))return -1;
#endif
#endif
#endif
#if defined(FES_NANO_WINDOW_STORAGE_RETURN) && FES_NANO_WINDOW_STORAGE_RETURN
    if(rearmed) {
        window_prepared=window_issued=0;
        window_rearm_owner=window_rearm_generation=window_rearm_return=0;
    }
#endif
    return 0;
}
static void configuration_trace(void *context, unsigned stage, uint32_t completed, uint32_t pending)
{
    (void)context;
    static const char *names[]={"init","arm","start","write","poll","status","complete","FAIL"};
    const char *name=stage<sizeof(names)/sizeof(names[0]) ? names[stage] : "FAIL";
    NOTICE("FES_NANO_CORE_TRANSFER phase=%s owner=%llx generation=%llu completed=%u pending=%u total=%u base=%llx counter=%llx hash_ticks=%llx\n",
           name,(unsigned long long)fes_nano_owned_bridges.state.owner,
           (unsigned long long)fes_nano_owned_bridges.state.generation,
           completed,pending,configuration.bytes,(unsigned long long)FES_NANO_CONFIG_BASE,
           (unsigned long long)read_cntpct_el0(),(unsigned long long)configuration_hash_ticks);
}
int fes_nano_platform_configuration_setup(void)
{
    static const uint8_t context[32]=FES_NANO_HPS_CONTEXT_SHA;
    unsigned qualified=FES_COLD_CPU_MODE() &&
        FES_NANO_CONFIG_BASE==0x94800000ULL && FES_NANO_CONFIG_ARENA_SIZE==(8U<<20) &&
        FES_NANO_CONFIG_CHUNK>0 && FES_NANO_CONFIG_CHUNK<=0xffff0U && !(FES_NANO_CONFIG_CHUNK&63U);
    struct fes_nano_program_ops program={&provider,configuration_guard,configuration_descriptor};
    if(fes_nano_program_init(&configuration_program,program,context,FES_NANO_PROGRAM_MAX_BYTES,
                             FES_NANO_CONFIG_CHUNK,qualified))return -1;
#if defined(FES_NANO_COLD_ROM) && FES_NANO_COLD_ROM
    if(fes_nano_program_enable_rom(&configuration_program,configuration_rom_descriptor))return -1;
#if defined(FES_NANO_PROGRAM_ROLES) && FES_NANO_PROGRAM_ROLES
    if(fes_nano_program_enable_roles(&configuration_program))return -1;
#if defined(FES_NANO_SPECTRUM48) && FES_NANO_SPECTRUM48
#if defined(FES_NANO_SHARED_CORE_SHELL) && FES_NANO_SHARED_CORE_SHELL
    if(fes_nano_program_enable_shared_core_shell(&configuration_program))return -1;
#else
    static const struct fes_nano_spectrum48_program spectrum48=FES_NANO_SPECTRUM48_PROGRAM;
    if(fes_nano_program_enable_spectrum48(&configuration_program,&spectrum48))return -1;
#endif
#endif
#endif
#endif
    struct fes_nano_configuration_ops io={.context=&provider,.check=configuration_check,.trace=configuration_trace,.complete=configuration_complete,.bind=configuration_bind};
    return fes_nano_configuration_init(&configuration,&fes_nano_owned_bridges,io,FES_NANO_CONFIG_BASE,
                                       FES_NANO_PROGRAM_MAX_BYTES,FES_NANO_CONFIG_CHUNK,qualified) ? -1 : 1;
}
#endif

#if defined(FES_NANO_CONTROLLED_SD) && FES_NANO_CONTROLLED_SD
static unsigned sd_reported;
static int sd_read(void *context, uintptr_t address, uint32_t *value)
{ (void)context; dsbsy(); *value=mmio_read_32(address); dsbsy(); return 0; }
static int sd_write(void *context, uintptr_t address, uint32_t value)
{ (void)context; dsbsy(); mmio_write_32(address,value); dsbsy(); return 0; }
static void sd_barrier(void *context) { (void)context; dsbsy(); }
static void sd_wait(void *context) { (void)context; udelay(10); }
void fes_nano_platform_sd_report(void)
{
    if (sd_reported++ || (!sd_platform.failed && !fes_nano_owned_sd.failed)) return;
    NOTICE("FES_NANO_SD_FAILURE stage=%u error=%d address=%lx value=%08x mask=%08x expected=%08x\n",
           sd_platform.stage, sd_platform.first_error, (unsigned long)sd_platform.last_address,
           sd_platform.last_value, sd_platform.last_mask, sd_platform.last_expected);
    for (unsigned i=0; i<FES_NANO_SD_CLOCK_REGS; i++)
        NOTICE("FES_NANO_SD_CLOCK index=%u captured=%08x observed=%08x\n",
               i,sd_platform.clocks[i],sd_platform.observed[i]);
}
#if defined(FES_NANO_SPECTRUM48) && FES_NANO_SPECTRUM48
static int spectrum48_held_return(const struct fes_nano_bridges *b,uint64_t *generation)
{
    uint64_t returned=0;
    uint32_t expected_abi=active_program_role==FES_NANO_PROGRAM_ROLE_STANDARD ?
        FES_NANO_PROGRAM_STANDARD_ABI : FES_NANO_PROGRAM_SPECTRUM48_ABI;
    if(b!=&fes_nano_owned_bridges || !generation ||
       !fes_nano_program_is_upload_shell_role(active_program_role) ||
       fabric_stop.abi!=expected_abi || fabric_stop.qualified!=1 ||
       !fabric_stop.attempted || !fabric_stop.done || fabric_stop.failed || fabric_stop.first_error ||
       !fabric_stop.probe.done || fabric_stop.probe.failed || fabric_stop.cookie!=fabric_generation ||
       !identity_probe.initialized || !identity_probe.attempted || identity_probe.active || identity_probe.failed ||
       identity_probe.first_error || identity_probe.cleanup_error || identity_probe.reader ||
       identity_probe.abi!=expected_abi || identity_probe.bridges!=b ||
       identity_probe.io.context!=&provider || identity_probe.stage!=FES_ID_COMPLETE ||
       !fabric_configuration_generation || fabric_generation==UINT64_MAX ||
       fabric_generation!=fabric_configuration_generation+1 ||
       fes_nano_bridges_held_return(b,&returned)!=1 || returned!=fabric_generation+1)return 0;
    *generation=returned;
    return 1;
}
#endif
#if defined(FES_NANO_WINDOW_STORAGE_RETURN) && FES_NANO_WINDOW_STORAGE_RETURN && (!defined(FES_NANO_SD_SHARED) || !FES_NANO_SD_SHARED)
static int window_sd_return(void *context,const struct fes_nano_bridges *b,uint64_t *generation)
{
#if defined(FES_NANO_PROGRAM_ROLES) && FES_NANO_PROGRAM_ROLES
#if defined(FES_NANO_SPECTRUM48) && FES_NANO_SPECTRUM48
    if(fes_nano_program_is_upload_shell_role(active_program_role)
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
       && active_program_role!=FES_NANO_PROGRAM_ROLE_STANDARD
#endif
       )
        return context==&sd_platform ? spectrum48_held_return(b,generation) : 0;
#endif
    if(active_program_role==FES_NANO_PROGRAM_ROLE_COMPUTER)
        return context==&sd_platform && b==&fes_nano_owned_bridges ? fes_nano_bridges_held_return(b,generation) : 0;
#endif
    return context==&sd_platform && b==&fes_nano_owned_bridges ?
           fes_nano_platform_window_return(generation) : 0;
}
#endif
#if defined(FES_NANO_SD_SHARED) && FES_NANO_SD_SHARED
#if defined(FES_NANO_SD_DMA) && FES_NANO_SD_DMA
#error "FES_NANO_SD_SHARED requires PIO SD without SD DMA"
#endif
static int sd_shared_valid(void *context,const struct fes_nano_bridges *b,const struct fes_nano_sd *s)
{
    return context==&sd_platform && b==&fes_nano_owned_bridges && s==&fes_nano_owned_sd &&
        sd_platform.initialized && !sd_platform.failed && !sd_platform.allow_dma &&
        !b->failed && !b->device_lease;
}
static int sd_shared_contained(void *context,uint64_t owner,uint64_t epoch,unsigned active,unsigned prepared)
{
    if (context!=&sd_platform || !sd_platform.initialized || sd_platform.failed ||
        sd_platform.allow_dma || sd_platform.active!=active || sd_platform.prepared!=prepared)
        return -1;
#if defined(FES_NANO_CONTROLLED_USB) && FES_NANO_CONTROLLED_USB && \
    defined(FES_NANO_SHARED_USB) && FES_NANO_SHARED_USB
    if (usb_platform.active && !usb_platform.confirmed)
        return fes_nano_cold_sd_gate_scope(&provider,owner,epoch,active)==0 ? 0 : -1;
#endif
    return fes_nano_cold_sd_scope(&provider,owner,epoch,active)==0 ? 0 : -1;
}
#endif
int fes_nano_platform_sd_setup(void)
{
    struct fes_nano_sd_io io={0,sd_read,sd_write,sd_barrier,sd_wait};
    int result=fes_nano_sd_platform_init(&sd_platform,&provider,io,FES_NANO_SD_QUALIFIED);
#if defined(FES_NANO_SD_DMA) && FES_NANO_SD_DMA
    if (!result) result=fes_nano_sd_platform_enable_dma(&sd_platform);
#endif
    struct fes_nano_sd_ops ops=fes_nano_sd_platform_ops(&sd_platform);
#if defined(FES_NANO_SD_SHARED) && FES_NANO_SD_SHARED
    struct fes_nano_sd_shared_ops shared={&sd_platform,sd_shared_valid,sd_shared_contained,0};
    if (!result) result=fes_nano_sd_init_shared(&fes_nano_owned_sd,&fes_nano_owned_bridges,
                                               ops,FES_NANO_SD_QUALIFIED,shared);
#else
#if defined(FES_NANO_WINDOW_STORAGE_RETURN) && FES_NANO_WINDOW_STORAGE_RETURN
    ops.returned=window_sd_return;
#endif
    if (!result) result=fes_nano_sd_init(&fes_nano_owned_sd,&fes_nano_owned_bridges,
                                       ops,FES_NANO_SD_QUALIFIED);
#endif
    if (result) { fes_nano_platform_sd_report(); return -1; }
    return 1;
}
#endif

#if defined(FES_NANO_FIRMWARE_MMU) && FES_NANO_FIRMWARE_MMU
int fes_nano_cold_mmu_admit(void)
{
    /* Do not recurse through the bridge CPU callback while ARMING. The cold
     * engine independently reads the complete live reset/CPU/master scope. */
    struct fes_nano_bridges *b=&fes_nano_owned_bridges;
    return capture_valid && captured.core==0 && provider.valid && !provider.failed &&
        !provider.control_expected && !provider.ddr_expected && !provider.coherent_expected && !provider.worker_cpu_mask &&
        provider.devices_attempted && provider.devices_bound &&
        sd_platform.initialized && !sd_platform.failed && !sd_platform.active && !sd_platform.prepared &&
        usb_platform.initialized && !usb_platform.failed && !usb_platform.active && !usb_platform.confirmed &&
        usb_composition.initialized && !usb_composition.failed &&
        b->initialized && !b->failed && !b->device_lease &&
        b->state.reset==FES_NANO_BRIDGES_ALL && b->state.masters_contained &&
        b->state.never_enabled && b->state.owner==provider.record.boot.owner &&
        b->epoch==provider.record.boot.epoch &&
        fes_nano_cold_owns(&provider,provider.record.boot.owner,provider.record.boot.epoch)==1;
}
#endif
#if defined(FES_NANO_WORKER_CPUS) && FES_NANO_WORKER_CPUS
static int worker_core_from_mpidr(uint64_t mpidr, unsigned *core)
{
    if ((mpidr & ~0x300ULL)!=0ULL || !core) return -1;
    unsigned value=(unsigned)((mpidr >> 8) & 3U);
    if (value > 3U) return -1;
    *core=value;
    return 0;
}
int fes_nano_platform_worker_cpu_on_admit(uint64_t target_mpidr)
{
    unsigned target_core=0;
    int result=-1;
    fes_nano_bridge_platform_lock();
    /* Verify primary EL3 caller identity and target before FES_COLD_CPU_MODE(),
     * which checks the primary-only MMU scope and latches FES_MMU_FAILED on
     * any non-primary MPIDR observation. */
    if (GET_EL(read_current_el())==MODE_EL3 &&
        fes_nano_cold_cpu_release_locked()==1 && capture_valid &&
        captured.core==MPIDR_AFFLVL1_VAL(read_mpidr()) &&
        worker_core_from_mpidr(target_mpidr,&target_core)==0 &&
        target_core!=captured.core && FES_COLD_CPU_MODE() &&
        fes_nano_cold_allow_worker_cpu(&provider,captured.boot.owner,captured.boot.epoch,target_core)==0) {
        result=0;
    }
    fes_nano_bridge_platform_unlock();
    return result;
}
int fes_nano_platform_worker_cpu_authorized(uint64_t target_mpidr)
{
    unsigned target_core=0;
    dsbsy();
    if (GET_EL(read_current_el())!=MODE_EL3 || !capture_valid ||
        worker_core_from_mpidr(target_mpidr,&target_core)!=0) return 0;
    return fes_nano_cold_worker_cpu_authorized(&provider,target_core)==1;
}
int fes_nano_platform_worker_cpu_self_authorized(void)
{
    dsbsy();
    if (GET_EL(read_current_el())!=MODE_EL3 || !capture_valid) return 0;
    unsigned self_core=(unsigned)MPIDR_AFFLVL1_VAL(read_mpidr());
    return fes_nano_cold_worker_cpu_authorized(&provider,self_core)==1;
}
#endif
