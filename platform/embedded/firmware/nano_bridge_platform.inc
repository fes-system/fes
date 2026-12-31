/* SPDX-License-Identifier: BSD-3-Clause */
/* Included after the pinned raw driver in the reset-manager translation unit. */
#include <lib/spinlock.h>
#include <arch_helpers.h>
#include "nano_bridge_platform.h"
#include "nano_program.h"

struct fes_nano_bridges fes_nano_owned_bridges;
/* No default SD authority. A reviewed secure platform must install its ops
 * under this same lock after accepting the matched boot record. */
struct fes_nano_sd fes_nano_owned_sd;
struct fes_nano_usb_service fes_nano_owned_usb;
struct fes_nano_mac fes_nano_owned_mac;
static struct fes_nano_boot fes_nano_owned_boot;
static spinlock_t fes_nano_owned_lock;
void fes_nano_bridge_platform_lock(void) { spin_lock(&fes_nano_owned_lock); }
void fes_nano_bridge_platform_unlock(void) { spin_unlock(&fes_nano_owned_lock); }
void fes_nano_bridge_platform_invalidate_held(void)
{
    fes_nano_owned_bridges.failed = 1;
    fes_nano_boot_invalidate(&fes_nano_owned_boot);
}
void fes_nano_bridge_platform_invalidate(void)
{
    fes_nano_bridge_platform_lock();
    fes_nano_bridge_platform_invalidate_held();
    fes_nano_bridge_platform_unlock();
}
#ifdef FES_NANO_COLD_SERIAL
static unsigned char fes_nano_reset_attempted;
static int fes_nano_reset_binding(uint64_t owner,uint64_t epoch,uint64_t generation)
{
    return owner && epoch && fes_nano_owned_boot.attempted &&
        fes_nano_owned_bridges.initialized &&
        fes_nano_owned_boot.owner==owner && fes_nano_owned_boot.epoch==epoch &&
        fes_nano_owned_bridges.state.owner==owner && fes_nano_owned_bridges.epoch==epoch &&
        fes_nano_owned_bridges.state.generation==generation;
}
int fes_nano_bridge_platform_cold_reset_held(uint64_t owner,uint64_t epoch,
    uint64_t generation,struct fes_nano_reset_ops ops)
{
    if (fes_nano_reset_attempted) {
        fes_nano_reset_attempted=2;
        fes_nano_bridge_platform_invalidate_held();
        return -1;
    }
    fes_nano_reset_attempted=1;
    /* Revocation is unconditional and preserves any earlier boot error.
     * No callback can observe a still-authorized ordinary dispatcher. */
    fes_nano_bridge_platform_invalidate_held();
    if (!fes_nano_reset_binding(owner,epoch,generation) || !ops.scope) return -1;
    int scoped=ops.scope(ops.context,owner,epoch,generation);
    unsigned valid=fes_nano_reset_binding(owner,epoch,generation) &&
        fes_nano_owned_boot.failed && fes_nano_owned_bridges.failed;
    fes_nano_bridge_platform_invalidate_held();
    if (scoped!=1 || !valid || fes_nano_reset_attempted!=1) return -1;
    fes_nano_reset_attempted=2;
    fes_nano_platform_cold_reset_request();
    /* Posting a request, or returning from the mailbox driver, proves no
     * reset. Keep the lock, source reservation and consumed attempt. */
    return -5;
}
#endif

int fes_nano_bridge_fabric_handshake(void)
{
    return fes_nano_owned_bridges.state.fabric == FES_NANO_FABRIC_PRESENT;
}
static int fes_nano_owned_reset(void *context, uint32_t *reset)
{
    (void)context;
    *reset = mmio_read_32(SOCFPGA_RSTMGR(BRGMODRST));
    return 0;
}
static int fes_nano_owned_enable(void *context, uint32_t mask, unsigned fabric)
{
    (void)context;
#ifdef FES_NANO_COLD_SERIAL
    /* Only the serialized, secure read-only probe can reach this path. All
     * non-control bridges and masters retain their cold containment. */
    struct fes_nano_identity_probe *probe=fes_nano_platform_identity_probe();
    if (!probe || !probe->active || fabric!=FES_NANO_FABRIC_ABSENT) return -1;
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL && defined(SOCFPGA_SYSMGR_MPFE_CONFIG)
    uint32_t mpfe_pre = 0;
    unsigned coh_log = 0;
#endif
    if (mask==FES_NANO_BRIDGES_CONTROL) {
        if (fes_nano_platform_control_target(1)) return -1;
    } else if (mask==8 && (probe->reader==2 || probe->reader==FES_NANO_READER_WINDOW) &&
               probe->stage==FES_ID_DDR_RELEASE) {
        if (fes_nano_platform_ddr_target(1)) return -1;
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
    } else if (mask==12 &&
               (probe->abi==FES_NANO_PROGRAM_PR_SHELL_ABI || probe->abi==FES_NANO_PROGRAM_STANDARD_ABI) &&
               (probe->reader==2 || probe->reader==FES_NANO_READER_WINDOW) &&
               probe->stage==FES_ID_DDR_RELEASE) {
        if (fes_nano_platform_coherent_target(1)) return -1;
#if defined(SOCFPGA_SYSMGR_MPFE_CONFIG)
        /* Altera Advisory 353497: set mpfe_config[f2soc_intfcsel]=1 while
         * FPGA2SOC is held in reset before releasing bridge reset. */
        mpfe_pre = mmio_read_32(SOCFPGA_SYSMGR(MPFE_CONFIG));
        mmio_setbits_32(SOCFPGA_SYSMGR(MPFE_CONFIG), BIT(0));
        dsbsy();
        coh_log = 1;
#endif
#endif
    } else return -1;
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL && defined(SOCFPGA_SYSMGR_MPFE_CONFIG)
    int rc = fes_nano_raw_enable(mask);
    if (coh_log) {
        NOTICE("FES_NANO_COH_BRIDGE mpfe_pre=%x mpfe_post=%x mpfe_st=%x f2s=%x fpga2soc=%x brg=%x rc=%d\n",
               mpfe_pre,
               mmio_read_32(SOCFPGA_SYSMGR(MPFE_CONFIG)),
               mmio_read_32(SOCFPGA_SYSMGR(MPFE_STATUS)),
               mmio_read_32(SOCFPGA_SYSMGR(F2S_BRIDGE_CTRL)),
               mmio_read_32(SOCFPGA_SYSMGR(FPGA2SOC_CTRL)),
               mmio_read_32(SOCFPGA_RSTMGR(BRGMODRST)),
               rc);
    }
    return rc;
#else
    return fes_nano_raw_enable(mask);
#endif
#else
    if (fabric != fes_nano_owned_bridges.state.fabric) return -1;
    return fes_nano_raw_enable(mask);
#endif
}
static int fes_nano_owned_disable(void *context, uint32_t mask, unsigned fabric)
{
    (void)context;
    if (fabric != fes_nano_owned_bridges.state.fabric) return -1;
#ifdef FES_NANO_COLD_SERIAL
    struct fes_nano_identity_probe *probe=fes_nano_platform_identity_probe();
    if (!probe || !probe->active) return -1;
    if (mask==FES_NANO_BRIDGES_CONTROL) {
        if (fes_nano_platform_control_target(0)) return -1;
    } else if (mask==10 && (probe->reader==2 || probe->reader==FES_NANO_READER_WINDOW) &&
               probe->stage==FES_ID_CLOSE) {
        if (fes_nano_platform_ddr_target(0)) return -1;
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
    } else if (mask==14 &&
               (probe->abi==FES_NANO_PROGRAM_PR_SHELL_ABI || probe->abi==FES_NANO_PROGRAM_STANDARD_ABI) &&
               (probe->reader==2 || probe->reader==FES_NANO_READER_WINDOW) &&
               probe->stage==FES_ID_CLOSE) {
        if (fes_nano_platform_coherent_target(0)) return -1;
#endif
    } else return -1;
#endif
    fes_nano_bridge_diag_reset();
    return fes_nano_raw_disable(mask);
}
static int fes_nano_owned_per0(void *context, uint32_t *value)
{ (void)context; *value = mmio_read_32(SOCFPGA_RSTMGR(PER0MODRST)); return 0; }
static int fes_nano_owned_assert(void *context, uint32_t mask)
{ (void)context; mmio_setbits_32(SOCFPGA_RSTMGR(PER0MODRST), mask); return 0; }
static void fes_nano_owned_barrier(void *context) { (void)context; dsbsy(); }
static void fes_nano_owned_wait(void *context) { (void)context; udelay(10); }

int fes_nano_bridge_platform_handoff(const struct fes_nano_boot_record *record,
                                     const struct fes_nano_boot_policy *policy, struct fes_nano_master_ops masters)
{
    int result;
    struct fes_nano_bridge_ops raw = {0};
    raw.read_reset = fes_nano_owned_reset;
    raw.enable = fes_nano_owned_enable;
    raw.disable = fes_nano_owned_disable;
    masters.read_per0 = fes_nano_owned_per0;
    masters.assert_per0 = fes_nano_owned_assert;
    masters.barrier = fes_nano_owned_barrier;
    masters.wait = fes_nano_owned_wait;
    fes_nano_bridge_platform_lock();
    result = fes_nano_boot_accept(&fes_nano_owned_boot, &fes_nano_owned_bridges, record, policy, masters, raw);
    fes_nano_bridge_platform_unlock();
    return result;
}
__attribute__((weak)) int fes_nano_platform_boot_record(struct fes_nano_boot_record *record,
                    struct fes_nano_boot_policy *policy, struct fes_nano_master_ops *masters)
{
    /* Replaced only by reviewed secure board code. Reset bits and an NS
     * descriptor cannot fill the SPL/Boot ROM history and master-drain gaps. */
    (void)record; (void)policy; (void)masters;
    return 0;
}
int fes_nano_bridge_platform_bind_usb_pio(uint64_t owner,uint64_t epoch,
    struct fes_nano_retained_master_ops ops)
{
    /* Secure startup shares the same lock with the future SiP dispatcher.
     * Keep the private boot authority inaccessible to NS callers. */
    return fes_nano_boot_bind_usb_pio(&fes_nano_owned_boot,&fes_nano_owned_bridges,owner,epoch,ops);
}
__attribute__((weak)) int fes_nano_platform_sd_setup(void) { return 0; }
__attribute__((weak)) int fes_nano_platform_usb_setup(void) { return 0; }
__attribute__((weak)) int fes_nano_platform_mac_setup(void) { return 0; }
__attribute__((weak)) void fes_nano_platform_sd_report(void) {}
__attribute__((weak)) void fes_nano_platform_hps_io_sip(uint64_t operation,uint64_t owner,
                                      uint64_t generation,unsigned busy,uint64_t result[4])
{
    (void)owner;(void)generation;(void)busy;
    result[0]=FES_EMBEDDED_BRIDGE_NOT_READY;
    result[1]=((uint64_t)FES_EMBEDDED_BRIDGE_HPS_IO_TAG<<32) |
        (operation==FES_EMBEDDED_BRIDGE_HPS_IO_PART1 ? 1U : 0U);
    result[2]=result[3]=0;
}
void fes_nano_bridge_platform_setup(void)
{
    struct fes_nano_boot_record record = {0};
    struct fes_nano_boot_policy policy = {0};
    struct fes_nano_master_ops masters = {0};
    int available = fes_nano_platform_boot_record(&record, &policy, &masters);
    int result = -1;
    int sd = 0;
    if (available == 1) result = fes_nano_bridge_platform_handoff(&record, &policy, masters);
    else if (available != 0) fes_nano_bridge_platform_invalidate();
    if (available == 1 && result == 0) {
        fes_nano_bridge_platform_lock();
        int identity=fes_nano_platform_identity_setup();
        int configuration=fes_nano_platform_configuration_setup();
        sd = fes_nano_platform_sd_setup();
        int usb = fes_nano_platform_usb_setup();
        int mac = fes_nano_platform_mac_setup();
        unsigned mac_valid=mac==0 ? !fes_nano_owned_mac.attempted &&
            !fes_nano_owned_mac.initialized && !fes_nano_owned_mac.failed &&
            !fes_nano_owned_mac.generation && !fes_nano_owned_mac.active &&
            !fes_nano_owned_mac.confirmed && !fes_nano_owned_mac.reservation :
            mac==1 && fes_nano_owned_mac.attempted && fes_nano_owned_mac.initialized && !fes_nano_owned_mac.failed &&
            fes_nano_owned_mac.binding.owner==fes_nano_owned_boot.owner &&
            fes_nano_owned_mac.binding.epoch==fes_nano_owned_boot.epoch &&
            fes_nano_owned_mac.binding.owner==fes_nano_owned_bridges.state.owner &&
            fes_nano_owned_mac.binding.epoch==fes_nano_owned_bridges.epoch &&
            !fes_nano_owned_mac.generation && !fes_nano_owned_mac.active &&
            !fes_nano_owned_mac.confirmed && !fes_nano_owned_mac.reservation &&
            !fes_nano_mac_gate(&fes_nano_owned_mac);
        if (sd < 0 || usb < 0 || identity < 0 || configuration < 0 || !mac_valid) {
            fes_nano_owned_mac.failed=1;
            fes_nano_owned_sd.attempted = fes_nano_owned_sd.failed = 1;
            fes_nano_owned_bridges.failed = 1;
            fes_nano_boot_invalidate(&fes_nano_owned_boot);
        }
        fes_nano_bridge_platform_unlock();
    }
    NOTICE("FES_NANO_OWNED_BOOT provider=%d result=%d reset=%08x\n",
           available, result, fes_nano_owned_bridges.state.reset);
    NOTICE("FES_NANO_SD_PLATFORM setup=%d ready=%u\n", sd, fes_nano_owned_sd.initialized);
}

/* Legacy and alternate SiP callers cannot bypass the owned channel. The
 * contained configuration engine uses disable only as a closed-state guard. */
int socfpga_bridges_enable(uint32_t mask) { (void)mask; return -1; }
int socfpga_bridge_nongraceful_disable(uint32_t mask) { (void)mask; return -1; }
int socfpga_bridges_disable(uint32_t mask)
{
    /* Called under the SiP channel lock by the configuration engine. */
    return mask == ~0U || mask == FES_NANO_BRIDGES_ALL ?
        fes_nano_bridges_configuration_guard(&fes_nano_owned_bridges) : -1;
}
