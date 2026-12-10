/* SPDX-License-Identifier: BSD-3-Clause */
/* Host verification of nano_cold_platform.c worker-CPU admission and self-auth checks. */
#define _GNU_SOURCE
#include "nano_cold.h"
#include "nano_boot.h"
#include "nano_bridge_platform.h"
#include "fes_nano_cold_profile.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>
#include <sys/mman.h>

void fes_nano_cold_capture(uintptr_t, uint64_t);
int fes_nano_platform_boot_record(struct fes_nano_boot_record *,
                                  struct fes_nano_boot_policy *,
                                  struct fes_nano_master_ops *);

static uint32_t per0 = FES_NANO_MASTER_RESET;
static uint32_t bridge = 15U;
static uint32_t cpus = 0xeU;
static uint32_t cpu_release;
static uint32_t power[4] = {0x90000021U, 0U, 0U, 0U};
static uint32_t pch_request = 0x22U;
static uint32_t pch_status = 0x22U;
static uint32_t boot_config = 0x0070021eU;
static uint64_t current_el = 12U;
static uint64_t mpidr = 0x81000000ULL;
static uint64_t sctlr;
static unsigned release_locked = 1U;
static unsigned lock_held;
#if defined(FES_TEST_WORKER_MMU_SCOPE) && FES_TEST_WORKER_MMU_SCOPE
static unsigned mmu_failed, mmu_scope_calls;
int fes_nano_mmu_platform_scope(void)
{
    mmu_scope_calls++;
    if (current_el != 12U || mpidr != 0x81000000ULL || mmu_failed) {
        mmu_failed = 1U;
        return 0;
    }
    return 1;
}
#endif

uint64_t read_current_el(void) { return current_el; }
uint64_t read_mpidr(void) { return mpidr; }
uint64_t read_sctlr_el3(void) { return sctlr; }
void dsbsy(void) {}
void udelay(unsigned us) { (void)us; }

int fes_nano_cold_cpu_release_locked(void) { return (int)release_locked; }

struct fes_nano_bridges fes_nano_owned_bridges;
struct fes_nano_sd fes_nano_owned_sd;
struct fes_nano_usb_service fes_nano_owned_usb;
struct fes_nano_mac fes_nano_owned_mac;
void fes_nano_bridge_platform_lock(void) { assert(!lock_held); lock_held = 1U; }
void fes_nano_bridge_platform_unlock(void) { assert(lock_held); lock_held = 0U; }
void fes_nano_bridge_platform_invalidate_held(void) {}
void fes_nano_bridge_platform_invalidate(void) {}
int fes_nano_bridge_fabric_handshake(void) { return 0; }
void fes_nano_platform_cold_reset_request(void) {}
void fes_nano_platform_sd_report(void) {}
void fes_nano_platform_hps_io_sip(uint64_t op, uint64_t owner, uint64_t generation,
                                  unsigned busy, uint64_t r[4])
{
    (void)op; (void)owner; (void)generation; (void)busy;
    r[0] = r[1] = r[2] = r[3] = 0;
}

uint32_t mmio_read_32(uintptr_t addr)
{
    if (addr == FES_NANO_COLD_RSTMGR) return 1U;
    if (addr == FES_NANO_COLD_RSTMGR + 0x24U) return per0;
    if (addr == FES_NANO_COLD_RSTMGR + 0x2cU) return bridge;
    if (addr == FES_NANO_COLD_RSTMGR + 0x90U) return cpus;
    if (addr == FES_NANO_COLD_RSTMGR + 0x94U) return cpu_release;
    if (addr == 0x10d1220cUL) return 4U << 29;
    if (addr == FES_NANO_COLD_PWRMGR + 0x1cU) return power[0];
    if (addr == FES_NANO_COLD_PWRMGR + 0x24U) return power[1];
    if (addr == FES_NANO_COLD_PWRMGR + 0x2cU) return power[2];
    if (addr == FES_NANO_COLD_PWRMGR + 0x34U) return power[3];
    if (addr == FES_NANO_COLD_PWRMGR + 0x50U) return pch_request;
    if (addr == FES_NANO_COLD_PWRMGR + 0x54U) return pch_status;
    if (addr == FES_NANO_COLD_PWRMGR + 0x58U) return boot_config;
    if (addr == FES_NANO_COLD_SDHCI + 0x24U) return 0U;
    return 0U;
}

uint16_t mmio_read_16(uintptr_t addr)
{
    if (addr == FES_NANO_COLD_SDHCI + 0xcU) return 0U;
    if (addr == FES_NANO_COLD_SDHCI + 0x2cU) return 7U;
    return 0U;
}

void mmio_write_32(uintptr_t addr, uint32_t v)
{
    if (addr == FES_NANO_COLD_RSTMGR + 0x24U) per0 |= v;
}

void mmio_write_16(uintptr_t addr, uint16_t v)
{
    (void)addr;
    (void)v;
}

int main(void)
{
    static const uint8_t chain[32] = FES_NANO_COLD_CHAIN;
    unsigned cases = 0;

    /* Before capture / boot record activation, admission & self-auth fail. */
    assert(fes_nano_platform_worker_cpu_on_admit(0x200ULL) < 0);
    assert(!fes_nano_platform_worker_cpu_authorized(0x200ULL));
    assert(!fes_nano_platform_worker_cpu_self_authorized());
    assert(!lock_held);
    cases++;

    struct fes_nano_cold_record *r = mmap((void *)0x10000, 4096, PROT_READ | PROT_WRITE,
                                          MAP_ANONYMOUS | MAP_PRIVATE | MAP_FIXED_NOREPLACE, -1, 0);
    assert(r == (void *)0x10000);
    *r = (struct fes_nano_cold_record){
        .magic = FES_NANO_COLD_MAGIC,
        .version = FES_NANO_COLD_VERSION,
        .size = sizeof(*r),
        .flags = FES_NANO_COLD_FLAGS,
        .core = 0U,
        .sd_mode = 0U,
        .sd_clock = 3U,
        .boot = {
            .magic = FES_NANO_BOOT_MAGIC,
            .version = 1U,
            .size = sizeof(r->boot),
            .owner = (FES_NANO_COLD_OWNER_SEED ^ 7ULL) | 1U,
            .epoch = 7ULL,
            .history = FES_NANO_BOOT_NEVER_ENABLED,
            .fabric = FES_NANO_FABRIC_ABSENT,
            .producers = FES_NANO_PRODUCERS_ALL,
        },
        .first = {
            .cause = 1U,
            .per0 = FES_NANO_COLD_UNUSED,
            .bridge = 15U,
            .cpus = 0xeU,
            .release = 0U,
            .boot_kind = 4U,
            .power = {0x90000021U, 0U, 0U, 0U},
            .pch_request = 0x22U,
            .pch_status = 0x22U,
            .boot_config = 0x0070021eU,
        },
        .last = {
            .cause = 1U,
            .per0 = FES_NANO_MASTER_RESET,
            .bridge = 15U,
            .cpus = 0xeU,
            .release = 0U,
            .boot_kind = 4U,
            .power = {0x90000021U, 0U, 0U, 0U},
            .pch_request = 0x22U,
            .pch_status = 0x22U,
            .boot_config = 0x0070021eU,
        },
    };
    memcpy(r->boot.chain, chain, 32);
    r->checksum = fes_nano_cold_checksum(r);

    fes_nano_cold_capture((uintptr_t)r, FES_NANO_COLD_COOKIE);
    struct fes_nano_boot_record record;
    struct fes_nano_boot_policy policy;
    struct fes_nano_master_ops masters;
    assert(fes_nano_platform_boot_record(&record, &policy, &masters) == 1);
    assert(masters.owns(masters.context, record.owner, record.epoch) == 1);
    cases++;

    /* Reject invalid targets, primary core, non-EL3, and secondary-core callers. */
    assert(fes_nano_platform_worker_cpu_on_admit(0x000ULL) < 0);
    assert(fes_nano_platform_worker_cpu_on_admit(0x400ULL) < 0);
    assert(fes_nano_platform_worker_cpu_on_admit(0x101ULL) < 0);
    assert(fes_nano_platform_worker_cpu_on_admit(0x10000ULL) < 0);
    assert(fes_nano_platform_worker_cpu_on_admit(0x81000200ULL) < 0);
    assert(masters.owns(masters.context,record.owner,record.epoch)==1);
    mpidr = 0x81000200ULL;
    assert(fes_nano_platform_worker_cpu_on_admit(0x300ULL) < 0);
#if defined(FES_TEST_WORKER_MMU_SCOPE) && FES_TEST_WORKER_MMU_SCOPE
    assert(!mmu_failed && !mmu_scope_calls);
#endif
    mpidr = 0x81000000ULL;
    current_el = 8U;
    assert(fes_nano_platform_worker_cpu_on_admit(0x200ULL) < 0);
#if defined(FES_TEST_WORKER_MMU_SCOPE) && FES_TEST_WORKER_MMU_SCOPE
    assert(!mmu_failed && !mmu_scope_calls);
#endif
    current_el = 12U;
    assert(!lock_held);
    cases++;

    /* Admit worker CPU 2 (0x200) and CPU 3 (0x300) from primary core 0. */
    assert(fes_nano_platform_worker_cpu_on_admit(0x200ULL) == 0);
#if defined(FES_TEST_WORKER_MMU_SCOPE) && FES_TEST_WORKER_MMU_SCOPE
    assert(!mmu_failed && mmu_scope_calls == 1U);
#endif
    assert(fes_nano_platform_worker_cpu_authorized(0x200ULL) == 1);
    assert(fes_nano_platform_worker_cpu_authorized(0x300ULL) == 0);
    assert(fes_nano_platform_worker_cpu_authorized(0x100ULL) == 0);
    assert(fes_nano_platform_worker_cpu_authorized(0x000ULL) == 0);
    assert(fes_nano_platform_worker_cpu_authorized(0x400ULL) == 0);

    /* Secondary caller on already-authorized worker CPU 2 still cannot call CPU_ON,
     * and does NOT trigger or poison CPU 0's MMU scope. */
    mpidr = 0x81000200ULL;
    assert(fes_nano_platform_worker_cpu_on_admit(0x300ULL) < 0);
#if defined(FES_TEST_WORKER_MMU_SCOPE) && FES_TEST_WORKER_MMU_SCOPE
    assert(!mmu_failed && mmu_scope_calls == 1U);
#endif
    mpidr = 0x81000000ULL;

    /* Self-authorization only succeeds on authorized secondary CPUs at EL3. */
    mpidr = 0x81000000ULL;
    assert(fes_nano_platform_worker_cpu_self_authorized() == 0);
    mpidr = 0x81000100ULL;
    assert(fes_nano_platform_worker_cpu_self_authorized() == 0);
    mpidr = 0x81000200ULL;
    assert(fes_nano_platform_worker_cpu_self_authorized() == 1);
    current_el = 8U;
    assert(fes_nano_platform_worker_cpu_self_authorized() == 0);
    current_el = 12U;
    mpidr = 0x81000000ULL;
    cases++;

    /* Hardware transitions for authorized cpu2 preserve master ownership, then cpu3 joins. */
    cpus &= ~4U;
    cpu_release |= 4U;
    pch_request |= 8U;
    pch_status |= 8U;
    power[2] = 0x90000021U;
    assert(masters.owns(masters.context, record.owner, record.epoch) == 1);
    /* CPU reset and power observations use dedicated registers; PER0 remains
     * the peripheral reset mask while authorized CPU2 is released. */
    assert(!(cpus&4U) && (cpu_release&4U) && (pch_request&8U) &&
           (pch_status&8U) && power[2]==0x90000021U);
    assert(per0==FES_NANO_MASTER_RESET);
    assert(fes_nano_platform_worker_cpu_on_admit(0x300ULL) == 0);
    mpidr = 0x81000300ULL;
    assert(fes_nano_platform_worker_cpu_self_authorized() == 1);
    mpidr = 0x81000000ULL;
    assert(!lock_held);
    cases++;

    /* Unauthorized cpu1 release fails ownership and blocks further worker admission. */
    cpu_release |= 2U;
    assert(masters.owns(masters.context, record.owner, record.epoch) != 1);
    assert(fes_nano_platform_worker_cpu_on_admit(0x100ULL) < 0);
    assert(!fes_nano_platform_worker_cpu_authorized(0x200ULL));
    assert(!lock_held);
    cases++;

    munmap(r, 4096);
    printf("PASS %u host worker platform cases\n", cases);
    return 0;
}
