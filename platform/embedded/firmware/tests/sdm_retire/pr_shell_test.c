/* SPDX-License-Identifier: BSD-3-Clause */
#define _POSIX_C_SOURCE 200809L
#include <assert.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>

#define FES_NANO_PR_SHELL 1
#define FES_NANO_PROGRAM_ROLES 1
#define FES_NANO_SPECTRUM48 1
#define FES_NANO_SHARED_CORE_SHELL 1
#define FES_NANO_SPECTRUM48_SCANOUT_BASE 0x20010200U
#define FES_NANO_SDM_INPUT_TRANSFER 1
#define FES_NANO_SDM_SOURCE_RELEASE 1
#define FES_NANO_SDM_SOURCE_LEASE 1
#define FES_NANO_SDM_RETIRE_SOURCE 1
#define FES_NANO_RETIRE_TIMING 1
#define FES_NANO_RETIRE_QUEUE_OBSERVE 1
#define FES_NANO_RETIRE_BATCHED_OBSERVE 1
#define FES_NANO_MAC_HANDOFF 1
#define FES_NANO_MAC_TABLE_TRIAL 1
#define FES_NANO_MAC_COEXISTENCE_TRIAL 1
#define FES_NANO_MAC_MENU_SUPPLIER 1
#define FES_NANO_INPUT_BUILD "prshelltest00000"
#define FES_NANO_READER_CPU_BASE UINT64_C(0x95000000)
#define FES_NANO_CONFIG_BASE UINT64_C(0x94800000)
#define FES_NANO_CONFIG_ARENA_SIZE (8U<<20)
#define FES_NANO_RETAINED_READER_ROUTE 1

#include "nano_program.h"
#include "nano_fabric_stop.h"
#include "input_tables.h"
#include "generated/fes_embedded_bridges.h"
#include "generated/fes_de25_pr_control.h"
#include "generated/fes_embedded_control.h"

#include "../../input_tables.c"
#include "nano_probe_stop.h"

/* --- Mock MMIO/RAM backing for nano_pr_shell.inc --- */
static uint64_t mock_sdm_arena[0x10000 / 8];
static uint64_t mock_mac_table[0x7000 / 8];
static uint64_t mock_mac_cmd[0x1000 / 8];
static uint64_t mock_mac_evt[0x1000 / 8];
static uint64_t mock_pr_tables[0xb000 / 8];
static uint64_t mock_counter = 400000;

unsigned char __FES_SMMU_PROBE_START__[1];
unsigned char __FES_SMMU_PROBE_END__[1];
unsigned char __FES_SMMU_STREAMS__[1];
unsigned char __FES_SMMU_SDM_ROOT__[1];
unsigned char __FES_SMMU_CMDQ__[1];
unsigned char __FES_SMMU_EVTQ__[1];
unsigned char __FES_MAC_TABLE_START__[1];
unsigned char __FES_MAC_TABLE_END__[1];
unsigned char __FES_MAC_QUEUES_START__[1];
unsigned char __FES_MAC_QUEUES_END__[1];
unsigned char __FES_PR_TABLES_START__[1];
unsigned char __FES_PR_TABLES_END__[1];
const uint64_t fes_nano_mmu_root[1] = {0};
const uint64_t fes_nano_mmu_ddr[512] = {0};

static uint32_t mock_smmu_cr0 = 13, mock_smmu_table = 0x94010000U;
static uint32_t mock_smmu_cmdq = 0x94018003U, mock_smmu_evtq = 0x94019003U;
static uint32_t mock_smmu_prod = 6, mock_smmu_cons = 6;
static uint32_t mock_pr_ctrl_status = FES_DE25_PR_CONTROL_STATUS_READY | FES_DE25_PR_CONTROL_STATUS_FROZEN;
static uint32_t mock_pr_ctrl_fault = 0;
static uint32_t mock_scanout_status = 0x49U; /* CONFIGURED | DRAINED | DISPLAY_READY */
static uint32_t mock_scanout_accepted = 5, mock_scanout_displayed = 5, mock_scanout_errors = 0, mock_scanout_underflows = 0;
static uint32_t mock_scanout_build[4] = {0x11111111U, 0x22222222U, 0x33333333U, 0x44444444U};
static unsigned mock_snapshots = 0;

static uint64_t *phys_ptr(uint64_t addr)
{
    if (addr >= 0x94000000ULL && addr < 0x94010000ULL) return &mock_sdm_arena[(addr - 0x94000000ULL) / 8U];
    if (addr >= 0x94010000ULL && addr < 0x94017000ULL) return &mock_mac_table[(addr - 0x94010000ULL) / 8U];
    if (addr >= 0x94018000ULL && addr < 0x94019000ULL) return &mock_mac_cmd[(addr - 0x94018000ULL) / 8U];
    if (addr >= 0x94019000ULL && addr < 0x9401a000ULL) return &mock_mac_evt[(addr - 0x94019000ULL) / 8U];
    if (addr >= 0x9401a000ULL && addr < 0x94025000ULL) return &mock_pr_tables[(addr - 0x9401a000ULL) / 8U];
    assert(0);
    return NULL;
}

static uintptr_t test_symbol(const void *p)
{
    if (p == __FES_PR_TABLES_START__) return 0x9401a000ULL;
    if (p == __FES_PR_TABLES_END__) return 0x94025000ULL;
    if (p == __FES_MAC_TABLE_START__) return 0x94010000ULL;
    if (p == __FES_MAC_TABLE_END__) return 0x94017000ULL;
    if (p == __FES_MAC_QUEUES_START__) return 0x94018000ULL;
    if (p == __FES_MAC_QUEUES_END__) return 0x9401a000ULL;
    return (uintptr_t)p;
}

static uint32_t test_read32(uint64_t addr)
{
    if (addr >= 0x16000000ULL && addr < 0x16020000ULL) {
        switch (addr - 0x16000000ULL) {
        case 0x00: return 0x080f7e3fU;
        case 0x04: return 0x0e739d18U;
        case 0x14: return 0x00400075U;
        case 0x20: case 0x24: return mock_smmu_cr0;
        case 0x28: return 0x820U;
        case 0x2c: return 4U;
        case 0x44: return 0x100000U;
        case 0x80: return mock_smmu_table;
        case 0x88: return 8U;
        case 0x90: return mock_smmu_cmdq;
        case 0x98: return mock_smmu_prod;
        case 0x9c: return mock_smmu_cons;
        case 0xa0: return mock_smmu_evtq;
        default: return 0U;
        }
    }
    if (addr == 0x10d11024ULL) return 0x101U;
    if (addr == 0x10d12184ULL || addr == 0x10d1219cULL) return 3U;
    if (addr == 0x10d121b0ULL) return 0xa000aU;
    if (addr == 0x10d121c8ULL) return 0x10001U;
    if (addr >= 0x20010700ULL && addr < 0x20010780ULL) {
        switch (addr - 0x20010700ULL) {
        case FES_DE25_PR_CONTROL_ID_OFFSET: return FES_DE25_PR_CONTROL_IDENTITY;
        case FES_DE25_PR_CONTROL_VERSION_OFFSET: return FES_DE25_PR_CONTROL_VERSION;
        case FES_DE25_PR_CONTROL_STATUS_OFFSET: return mock_pr_ctrl_status;
        case FES_DE25_PR_CONTROL_FAULT_OFFSET: return mock_pr_ctrl_fault;
        default: return 0U;
        }
    }
    if (addr >= 0x20010200ULL && addr < 0x20010280ULL) {
        uint32_t off = (uint32_t)(addr - 0x20010200ULL);
        switch (off) {
        case 0x00: return FES_NANO_SCANOUT_ID;
        case 0x04: return FES_NANO_SCANOUT_VERSION;
        case 0x08: case 0x30: return mock_scanout_status;
        case 0x3c: return mock_scanout_accepted;
        case 0x40: return mock_scanout_displayed;
        case 0x4c: return mock_scanout_errors;
        case 0x50: return mock_scanout_underflows;
        case 0x64: case 0x68: case 0x6c: case 0x70: return mock_scanout_build[(off - 0x64U) / 4U];
        default: return 0U;
        }
    }
    return 0U;
}

static void test_write32(uint64_t addr, uint32_t val)
{
    if (addr == 0x16000020ULL) { mock_smmu_cr0 = val; return; }
    if (addr == 0x16000080ULL) { mock_smmu_table = val; return; }
    if (addr == 0x16000090ULL) { mock_smmu_cmdq = val; return; }
    if (addr == 0x160000a0ULL) { mock_smmu_evtq = val; return; }
    if (addr == 0x16000098ULL) { mock_smmu_prod = val; mock_smmu_cons = val; return; }
    if (addr == 0x2001020cULL && val == 8U) { mock_snapshots++; return; }
    assert(0);
}

#define FES_PROBE_SYMBOL(name) test_symbol(name)
#define FES_PROBE_READ32(address) test_read32(address)
#define FES_PROBE_WRITE32(address,value) test_write32(address,value)
#define FES_PROBE_LOAD64(address) (*phys_ptr(address))
#define FES_PROBE_STORE64(address,value) (*phys_ptr(address) = (value))
#define FES_PROBE_COUNTER() (mock_counter += 400U)
#define FES_PROBE_FREQUENCY() 400000000ULL
#define FES_PROBE_BARRIER() do {} while (0)
#define FES_PROBE_CPU() 1
#define FES_PROBE_WAIT() do {} while (0)
#define NOTICE(...) do {} while (0)

#define FES_NANO_PR_TEST_HARNESS 1
#define NANO_RETIRE_US 4000000U
#define MAC_CMD UINT32_C(0x94018000)
#define MAC_EVT UINT32_C(0x94019000)
#define MAC_SMMU UINT32_C(0x16000000)
#define NANO_MAC_TABLE_BASE UINT64_C(0x94010000)
#define NANO_MAC_TABLE_BYTES 0x7000U
#define NANO_MAC_TABLE_BATCH 256U

enum { FES_WINDOW_FRESH, FES_WINDOW_CONTROL, FES_WINDOW_DATA, FES_WINDOW_RETIRED, FES_WINDOW_RECONFIGURING };
enum { WINDOW_OPEN, WINDOW_CLOSE, WINDOW_RUNNING };
enum menu_grant_phase { MENU_NO_MAC, MENU_MAPPING, MENU_PHY, MENU_READY, MENU_CONFIRMED, MENU_STOPPING, MENU_REVOKED };
enum { FES_ID_INIT, FES_ID_CONFIG, FES_ID_OPEN, FES_ID_READ, FES_ID_MATCH, FES_ID_CLOSE, FES_ID_COMPLETE, FES_ID_DDR_PREPARE, FES_ID_DDR_RELEASE, FES_ID_DDR_READ };

static struct fes_nano_program configuration_program;
static struct {
    struct fes_nano_bridge_snapshot { uint64_t owner, generation; uint32_t reset; } state;
} fes_nano_owned_bridges;
static struct { struct nano_sdm_input_binding binding; } source_retirement;
static struct { uint64_t generation, owner; uint32_t cursor; } mac_handoff;
static struct { uint64_t generation; uint32_t displayed; uint8_t active, completed; } mac_window;
static struct { uint8_t phase, withdrawn; uint16_t vmid; } menu_mac;
static struct { uint32_t build[4]; } identity_probe;

struct mac_transaction {
    uint64_t start, last;
    uint32_t table, cmd, evt, control, cursor, commands;
    unsigned phase;
};

static uint64_t mac_table_word(uint32_t offset)
{
    if (offset < 0x4000U) {
        if (offset / 64U != 1U) return (offset % 64U == 0U) ? 1ULL : 0ULL;
        return nano_stage2_ste_word((offset % 64U) / 8U, 2U, NANO_MAC_TABLE_BASE + 0x4000U);
    }
    if (offset == 0x4000U + ((NANO_MAC_POOL_BASE >> 30) & 511U) * 8U) return (NANO_MAC_TABLE_BASE + 0x5000U) | 3U;
    if (offset == 0x5000U + ((NANO_MAC_POOL_BASE >> 21) & 511U) * 8U) return (NANO_MAC_TABLE_BASE + 0x6000U) | 3U;
    if (offset >= 0x6000U && offset < NANO_MAC_TABLE_BYTES) return nano_mac_stage2_leaf(NANO_MAC_POOL_BASE + ((offset - 0x6000U) / 8U) * 4096U);
    return 0ULL;
}

static int fes_nano_pr_ste_word_lookup(unsigned offset, uint64_t *value);
static int fes_nano_pr_scanout_ste_word_lookup(unsigned offset, uint64_t *value);
static int fes_nano_pr_coherent_ste_word_lookup(unsigned offset, uint64_t *value);
static uint64_t mac_window_word(unsigned offset)
{
    if (offset >= 64U && offset < 128U && menu_mac.vmid) {
        if (offset == 64U && menu_mac.withdrawn) return 0ULL;
        return nano_stage2_ste_word((offset - 64U) / 8U, menu_mac.vmid, NANO_MAC_TABLE_BASE + 0x4000U);
    }
    if (offset >= 640U && offset < 704U) {
        uint64_t pr_word = 0;
        if (fes_nano_pr_ste_word_lookup(offset - 640U, &pr_word)) return pr_word;
    }
    if (offset >= 832U && offset < 896U) {
        uint64_t pr_word = 0;
        if (fes_nano_pr_scanout_ste_word_lookup(offset - 832U, &pr_word)) return pr_word;
    }
    if (offset >= 896U && offset < 960U) {
        uint64_t pr_word = 0;
        if (fes_nano_pr_coherent_ste_word_lookup(offset - 896U, &pr_word)) return pr_word;
    }
    return mac_table_word(offset);
}

static int mac_window_owner(unsigned phase) { (void)phase; return 1; }
static int mac_handoff_view(const void *r) { (void)r; return 1; }
static int mac_window_failed(unsigned step) { (void)step; return -1; }
static uint32_t mac_reg(uint32_t off) { return test_read32(MAC_SMMU + off); }
static int mac_window_stable(struct mac_transaction *t)
{
    return mac_reg(0x80) == t->table && mac_reg(0x90) == (t->cmd | 3U) && mac_reg(0xa0) == (t->evt | 3U) &&
           mac_reg(0x20) == t->control && mac_reg(0x24) == t->control &&
           mac_reg(0x98) == t->cursor && mac_reg(0x9c) == t->cursor;
}
static int mac_window_base(struct mac_transaction *t, uint32_t reg, uint32_t *base, uint32_t val)
{
    test_write32(MAC_SMMU + reg, val | (reg == 0x80 ? 0U : 3U));
    *base = val;
    return mac_window_stable(t);
}
static int mac_window_enable(struct mac_transaction *t, uint32_t next)
{
    test_write32(MAC_SMMU + 0x20, next);
    t->control = next;
    return mac_window_stable(t);
}
static int mac_window_pair(struct mac_transaction *t, uint64_t op, uint64_t arg)
{
    (void)op; (void)arg;
    uint32_t next = (t->cursor + 2U) & 15U;
    test_write32(MAC_SMMU + 0x98, next);
    t->cursor = next;
    t->commands += 2U;
    return mac_window_stable(t);
}
static int mac_window_invalidate(struct mac_transaction *t)
{
    return mac_window_pair(t, 4, 31) && mac_window_pair(t, 0x20, 0) && mac_window_pair(t, 0x30, 0);
}
static int mac_window_tables(struct mac_transaction *t)
{
    uint64_t words[NANO_MAC_TABLE_BATCH / 8];
    for (unsigned n = 0; n < NANO_SDM_INPUT_ARENA_BYTES; n += NANO_MAC_TABLE_BATCH) {
        if (!mac_window_stable(t)) return 0;
        if (n < NANO_MAC_TABLE_BYTES)
            for (unsigned i = 0; i < NANO_MAC_TABLE_BATCH; i += 8U)
                if (*phys_ptr(NANO_MAC_TABLE_BASE + n + i) != mac_window_word(n + i)) return 0;
        if (!nano_sdm_input_table_range(n, NANO_MAC_TABLE_BATCH)) continue;
        if (nano_sdm_input_words(&source_retirement.binding, n, words, NANO_MAC_TABLE_BATCH / 8)) return 0;
        for (unsigned i = 0; i < NANO_MAC_TABLE_BATCH / 8; i++)
            if (*phys_ptr(NANO_SDM_INPUT_ARENA + n + 8U * i) != words[i]) return 0;
    }
    return 1;
}

#include "../../nano_pr_shell.inc"

/* --- Mock scanout stop hardware --- */
#define TEST_SC_CONFIGURED UINT32_C(0x01)
#define TEST_SC_BUSY UINT32_C(0x06)
#define TEST_SC_DRAINED UINT32_C(0x08)
#define TEST_SC_DISPLAY_READY UINT32_C(0x40)
static uint32_t sim_sc_status, sim_sc_serial = 1;
static unsigned sim_clear_count = 0, sim_stop_count = 0, sim_snapshot_count = 0;
static int sim_sc_owns(void *ctx) { (void)ctx; return 1; }
static void sim_sc_wait(void *ctx) { (void)ctx; }
static int sim_sc_read(void *ctx, uint32_t off, uint32_t *v)
{
    (void)ctx;
    switch (off) {
    case 0x00: *v = FES_NANO_SCANOUT_ID; break;
    case 0x04: *v = FES_NANO_SCANOUT_VERSION; break;
    case 0x08: case 0x30: *v = sim_sc_status; break;
    case 0x2c: *v = sim_sc_serial; break;
    case 0x64: case 0x68: case 0x6c: case 0x70: *v = mock_scanout_build[(off - 0x64U) / 4U]; break;
    default: *v = 0U; break;
    }
    return 0;
}
static int sim_sc_write(void *ctx, uint32_t off, uint32_t v)
{
    (void)ctx;
    assert(off == 0x0cU);
    if (v == 2U) {
        sim_stop_count++;
        sim_sc_status = (sim_sc_status & ~TEST_SC_BUSY) | TEST_SC_DRAINED;
    } else if (v == 4U) {
        sim_clear_count++;
        assert((sim_sc_status & TEST_SC_DRAINED) && (sim_sc_status & TEST_SC_CONFIGURED));
        sim_sc_status &= ~TEST_SC_CONFIGURED;
    } else if (v == 8U) {
        sim_snapshot_count++;
        sim_sc_serial++;
    } else {
        assert(0);
    }
    return 0;
}

/* --- Mock nano_program read/guard --- */
static uint8_t prog_hdr[FES_NANO_PROGRAM_HEADER_BYTES];
static int prog_guard(void *ctx, uint64_t owner, uint64_t gen) { (void)ctx; (void)owner; (void)gen; return 0; }
static int prog_read(void *ctx, uint8_t out[FES_NANO_PROGRAM_HEADER_BYTES])
{
    (void)ctx; memcpy(out, prog_hdr, sizeof(prog_hdr)); return 0;
}
static int rom_read_zero(void *ctx, uint8_t out[FES_NANO_PROGRAM_ROM_HEADER_BYTES])
{
    (void)ctx; memset(out, 0, FES_NANO_PROGRAM_ROM_HEADER_BYTES); return 0;
}
static void put_le32(uint8_t *p, uint32_t v)
{
    p[0] = (uint8_t)v; p[1] = (uint8_t)(v >> 8); p[2] = (uint8_t)(v >> 16); p[3] = (uint8_t)(v >> 24);
}
static void put_le64(uint8_t *p, uint64_t v) { put_le32(p, (uint32_t)v); put_le32(p + 4, (uint32_t)(v >> 32)); }

static void init_tables_fixture(void)
{
    for (uint32_t off = 0; off < NANO_MAC_TABLE_BYTES; off += 8U)
        *phys_ptr(NANO_MAC_TABLE_BASE + off) = mac_table_word(off);
    source_retirement.binding.owner = 17U;
    source_retirement.binding.epoch = 99U;
    source_retirement.binding.generation = 4U;
    source_retirement.binding.bytes = 688128U;
    source_retirement.binding.chunk = 65536U;
    source_retirement.binding.idr0 = 0x080f7e3fU;
    source_retirement.binding.idr1 = 0x0e739d18U;
    source_retirement.binding.idr5 = 0x00400075U;
    memset(source_retirement.binding.digest384, 0x5a, 48);
    for (uint32_t off = 0; off < NANO_SDM_INPUT_ARENA_BYTES; off += 256U) {
        uint64_t w[32] = {0};
        if (nano_sdm_input_table_range(off, 256U))
            assert(nano_sdm_input_words(&source_retirement.binding, off, w, 32U) == 0);
        for (unsigned i = 0; i < 32U; i++) *phys_ptr(NANO_SDM_INPUT_ARENA + off + 8U * i) = w[i];
    }
    memcpy(identity_probe.build, mock_scanout_build, sizeof(mock_scanout_build));
    fes_nano_owned_bridges.state.owner = 17U;
    fes_nano_owned_bridges.state.generation = 6U;
    fes_nano_owned_bridges.state.reset = 5U;
    configuration_program.role = FES_NANO_PROGRAM_ROLE_PR_SHELL;
    mac_handoff.generation = 4U;
    mac_handoff.owner = 17U;
    mac_handoff.cursor = 0U;
}

static void test_program_role_admission(void)
{
    uint8_t ctx[32];
    memset(ctx, 0x11, sizeof(ctx));
    struct fes_nano_program p = {0};
    const uint32_t chunk = 0xf0000U;
    assert(fes_nano_program_init(&p, (struct fes_nano_program_ops){&p, prog_guard, prog_read},
                                 ctx, FES_NANO_PROGRAM_MAX_BYTES, chunk, 1U) == 0);
    assert(fes_nano_program_enable_rom(&p, rom_read_zero) == 0);
    assert(fes_nano_program_enable_roles(&p) == 0);

    memset(prog_hdr, 0, sizeof(prog_hdr));
    put_le32(prog_hdr, FES_NANO_PROGRAM_MAGIC);
    put_le32(prog_hdr + 4, FES_NANO_PROGRAM_ROLE_VERSION);
    put_le32(prog_hdr + 8, FES_NANO_PROGRAM_HEADER_BYTES);
    put_le32(prog_hdr + 12, 688128U);
    put_le32(prog_hdr + 16, chunk);
    put_le32(prog_hdr + 20, 1U);
    put_le64(prog_hdr + 24, 17U);
    put_le64(prog_hdr + 32, 4U);
    memcpy(prog_hdr + FES_NANO_PROGRAM_CONTEXT, ctx, 32U);
    memset(prog_hdr + FES_NANO_PROGRAM_PACKAGE, 0x22, 32U);
    memset(prog_hdr + FES_NANO_PROGRAM_BUILD, 0x33, 16U);
    memset(prog_hdr + FES_NANO_PROGRAM_SHA256, 0x44, 32U);
    memset(prog_hdr + FES_NANO_PROGRAM_SHA384, 0x55, 48U);
    memset(prog_hdr + FES_NANO_PROGRAM_CHUNKS, 0x66, 48U);
    put_le32(prog_hdr + FES_NANO_PROGRAM_ROLE_OFFSET, FES_NANO_PROGRAM_ROLE_PR_SHELL);
    put_le32(prog_hdr + FES_NANO_PROGRAM_ROLE_OFFSET + 4U, FES_NANO_PROGRAM_PR_SHELL_ABI);

    /* Without shared_core_shell enabled, capture must reject ROLE_PR_SHELL. */
    assert(fes_nano_program_capture(&p, 17U, 4U) != 0);

    /* With shared_core_shell enabled, capture admits ROLE_PR_SHELL and ROLE_STANDARD. */
    memset(&p, 0, sizeof(p));
    assert(fes_nano_program_init(&p, (struct fes_nano_program_ops){&p, prog_guard, prog_read},
                                 ctx, FES_NANO_PROGRAM_MAX_BYTES, chunk, 1U) == 0);
    assert(fes_nano_program_enable_rom(&p, rom_read_zero) == 0);
    assert(fes_nano_program_enable_roles(&p) == 0);
    assert(fes_nano_program_enable_shared_core_shell(&p) == 0);
    assert(fes_nano_program_capture(&p, 17U, 4U) == 0);
    uint32_t role = 0, abi = 0;
    assert(fes_nano_program_role(&p, &role, &abi) == 0);
    assert(role == FES_NANO_PROGRAM_ROLE_PR_SHELL && abi == FES_NANO_PROGRAM_PR_SHELL_ABI);

    put_le32(prog_hdr + FES_NANO_PROGRAM_ROLE_OFFSET, FES_NANO_PROGRAM_ROLE_STANDARD);
    put_le32(prog_hdr + FES_NANO_PROGRAM_ROLE_OFFSET + 4U, FES_NANO_PROGRAM_STANDARD_ABI);
    memset(&p, 0, sizeof(p));
    assert(fes_nano_program_init(&p, (struct fes_nano_program_ops){&p, prog_guard, prog_read},
                                 ctx, FES_NANO_PROGRAM_MAX_BYTES, chunk, 1U) == 0);
    assert(fes_nano_program_enable_rom(&p, rom_read_zero) == 0);
    assert(fes_nano_program_enable_roles(&p) == 0);
    assert(fes_nano_program_enable_shared_core_shell(&p) == 0);
    assert(fes_nano_program_capture(&p, 17U, 4U) == 0);
    assert(fes_nano_program_role(&p, &role, &abi) == 0);
    assert(role == FES_NANO_PROGRAM_ROLE_STANDARD && abi == FES_NANO_PROGRAM_STANDARD_ABI);
}

static void test_scanout_stop_and_clear(void)
{
    struct fes_nano_fabric_stop stop = {0};
    stop.io = (struct fes_nano_fabric_stop_io){NULL, sim_sc_owns, sim_sc_read, sim_sc_write, sim_sc_wait};
    stop.abi = FES_NANO_PROGRAM_PR_SHELL_ABI;
    memcpy(stop.build, mock_scanout_build, sizeof(mock_scanout_build));
    stop.bus_base = 0x95000000U;
    stop.bytes = 8U << 20;
    stop.cookie = 7U;
    stop.qualified = 1U;

    struct fes_nano_fabric_stop stop2 = stop;
    sim_sc_status = TEST_SC_DRAINED;
    assert(fes_nano_fabric_scanout_ready(&stop2) == 0);

    sim_sc_status = TEST_SC_CONFIGURED | TEST_SC_DISPLAY_READY | TEST_SC_BUSY;
    sim_clear_count = sim_stop_count = sim_snapshot_count = 0;
    assert(fes_nano_fabric_stop(&stop) == 0);
    assert(sim_stop_count == 1U && sim_clear_count == 1U && sim_snapshot_count == 1U);
    assert((sim_sc_status & (TEST_SC_CONFIGURED | TEST_SC_DRAINED | TEST_SC_BUSY)) == TEST_SC_DRAINED);
    assert(fes_nano_fabric_stopped(&stop) == 0);

    /* Standard cores with FES_NANO_PR_SHELL=1 must also stop and CLEAR SC_CONFIGURED. */
    struct fes_nano_fabric_stop std_stop = stop;
    std_stop.abi = FES_NANO_PROGRAM_STANDARD_ABI;
    std_stop.io = (struct fes_nano_fabric_stop_io){NULL, sim_sc_owns, sim_sc_read, sim_sc_write, sim_sc_wait};
    std_stop.done = std_stop.attempted = std_stop.disable_issued = std_stop.failed = 0;
    std_stop.probe.done = std_stop.probe.attempted = std_stop.probe.failed = 0;
    struct fes_nano_fabric_stop std_stop2 = std_stop;
    sim_sc_status = TEST_SC_DRAINED;
    assert(fes_nano_fabric_scanout_ready(&std_stop2) == 0);
    sim_sc_status = TEST_SC_CONFIGURED | TEST_SC_DISPLAY_READY | TEST_SC_BUSY;
    sim_clear_count = sim_stop_count = sim_snapshot_count = 0;
    assert(fes_nano_fabric_stop(&std_stop) == 0);
    assert(sim_stop_count == 1U && sim_clear_count == 1U && sim_snapshot_count == 1U);
    assert((sim_sc_status & (TEST_SC_CONFIGURED | TEST_SC_DRAINED | TEST_SC_BUSY)) == TEST_SC_DRAINED);
    assert(fes_nano_fabric_stopped(&std_stop) == 0);
}

static void test_pr_prepare_and_finish(void)
{
    init_tables_fixture();
    uint64_t r[4] = {0};

    /* Mode 1: active mac_window (CR0 = 13, cursor = 6). */
    mac_window.active = 1U;
    mac_window.completed = 6U;
    mac_window.generation = 4U;
    mock_smmu_cr0 = 13U;
    mock_smmu_table = 0x94010000U;
    mock_smmu_cmdq = 0x94018003U;
    mock_smmu_evtq = 0x94019003U;
    mock_smmu_prod = mock_smmu_cons = 6U;

    /* Unfrozen PR control must reject before touching PR tables or STE[10]. */
    mock_pr_ctrl_status = FES_DE25_PR_CONTROL_STATUS_READY | FES_DE25_PR_CONTROL_STATUS_RUNNING;
    assert(fes_nano_pr_prepare(688128U, 17U, 6U, r) != 0);
    assert(!fes_nano_pr_active());
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 640U) == 1ULL);

    /* Frozen PR control prepares STE[10] + RO PR tables with exact cursor wrap. */
    mock_pr_ctrl_status = FES_DE25_PR_CONTROL_STATUS_READY | FES_DE25_PR_CONTROL_STATUS_FROZEN;
    assert(fes_nano_pr_prepare(688128U, 17U, 6U, r) == 0);
    assert(r[0] == 0U && r[2] == NANO_SDM_INPUT_BASE && r[3] == 688128U);
    assert(fes_nano_pr_active());
    assert(mock_smmu_prod == 6U && mock_smmu_cons == 6U);
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 640U) == 13ULL);
    assert(*phys_ptr(PR_TABLES_BASE + 8U * ((NANO_SDM_INPUT_BASE >> 30) & 511U)) == ((PR_TABLES_BASE + PR_L2_OFFSET) | 3ULL));
    assert(*phys_ptr(PR_TABLES_BASE + PR_L3_OFFSET) == nano_stage2_page(NANO_SDM_INPUT_BASE, 1U));

    assert(fes_nano_pr_start_begin() == 0);
    assert(fes_nano_pr_accept_write(NANO_SDM_INPUT_BASE, 65536U) == 0);
    assert(fes_nano_pr_accept_write(NANO_SDM_INPUT_BASE + 688128U, 4U) != 0);

    fes_nano_pr_finish(0U);
    assert(!fes_nano_pr_active());
    assert(mock_smmu_prod == 6U && mock_smmu_cons == 6U);
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 640U) == 1ULL);
    for (uint32_t off = 0; off < PR_TABLES_BYTES; off += 8U)
        assert(*phys_ptr(PR_TABLES_BASE + off) == 0ULL);

    /* Mode 2: resting SMMU (mac_window.active = 0, completed = 16, CR0 = 0). */
    mac_window.active = 0U;
    mac_window.completed = 16U;
    mock_smmu_cr0 = 0U;
    mock_smmu_table = 0x94000000U;
    mock_smmu_cmdq = 0x94008003U;
    mock_smmu_evtq = 0x94009003U;
    mock_smmu_prod = mock_smmu_cons = 0U;
    assert(fes_nano_pr_prepare(1036288U, 17U, 6U, r) == 0);
    assert(mock_smmu_cr0 == 13U && mock_smmu_table == 0x94010000U && mock_smmu_prod == 6U);
    assert(fes_nano_pr_start_begin() == 0);
    fes_nano_pr_finish(0U);
    assert(!fes_nano_pr_active());
    assert(mock_smmu_cr0 == 0U && mock_smmu_table == 0x94000000U && mock_smmu_prod == 0U);
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 640U) == 1ULL);

    /* Mode 3: live EMAC0 (MENU_CONFIRMED, VMID 3) keeps STE[1] untouched while PR_VMID=0xffffU grants/revokes STE[10]. */
    mac_window.active = 1U;
    mac_window.completed = 6U;
    mac_window.generation = 4U;
    mock_smmu_cr0 = 13U;
    mock_smmu_table = 0x94010000U;
    mock_smmu_cmdq = 0x94018003U;
    mock_smmu_evtq = 0x94019003U;
    mock_smmu_prod = mock_smmu_cons = 6U;
    menu_mac.phase = MENU_CONFIRMED;
    menu_mac.vmid = 3U;
    menu_mac.withdrawn = 0U;
    for (unsigned i = 0; i < 8U; i++) {
        *phys_ptr(NANO_MAC_TABLE_BASE + 64U + 8U * i) =
            nano_stage2_ste_word(i, 3U, NANO_MAC_TABLE_BASE + 0x4000U);
    }
    assert(fes_nano_pr_prepare(688128U, 17U, 6U, r) == 0);
    assert(menu_mac.vmid == 3U && *phys_ptr(NANO_MAC_TABLE_BASE + 64U + 16U) ==
        nano_stage2_ste_word(2U, 3U, NANO_MAC_TABLE_BASE + 0x4000U));
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 640U + 16U) ==
        nano_stage2_ste_word(2U, PR_VMID, PR_TABLES_BASE + PR_L1_OFFSET));
    assert(PR_VMID != menu_mac.vmid && PR_VMID == 0xffffU);
    assert(fes_nano_pr_start_begin() == 0);
    assert(fes_nano_pr_accept_write(NANO_SDM_INPUT_BASE, 688128U) == 0);
    fes_nano_pr_finish(0U);
    assert(menu_mac.phase == MENU_CONFIRMED && menu_mac.vmid == 3U);
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 64U + 16U) ==
        nano_stage2_ste_word(2U, 3U, NANO_MAC_TABLE_BASE + 0x4000U));
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 640U) == 1ULL);
    menu_mac.phase = MENU_NO_MAC;
    menu_mac.vmid = 0U;
}

static void test_pr_mac_window(void)
{
    init_tables_fixture();
    mac_window.active = 1U;
    mac_window.completed = 6U;
    mac_window.generation = 4U;
    mac_window.displayed = 0U;
    mock_smmu_cr0 = 13U;
    mock_smmu_table = 0x94010000U;
    mock_smmu_cmdq = 0x94018003U;
    mock_smmu_evtq = 0x94019003U;
    mock_smmu_prod = mock_smmu_cons = 6U;

    struct mac_transaction t = {.table = NANO_MAC_TABLE_BASE, .cmd = MAC_CMD, .evt = MAC_EVT,
        .control = 13, .cursor = 6, .commands = 6, .phase = WINDOW_OPEN};
    t.start = t.last = 1000U;
    uint32_t seq = 99U;
    mock_scanout_status = 0x08U;
    assert(fes_nano_pr_mac_window_frame(&t, &seq) == 1 && seq == 0U);

    mock_scanout_status = 0x49U;
    mock_scanout_accepted = 5U;
    mock_scanout_displayed = 5U;
    assert(fes_nano_pr_mac_window_progress() == 1 && mac_window.displayed == 5U);
    t.phase = WINDOW_RUNNING;
    assert(fes_nano_pr_mac_window_frame(&t, &seq) == 1 && seq == 5U);
    mock_scanout_status = 0x09U;
    t.phase = WINDOW_CLOSE;
    assert(fes_nano_pr_mac_window_frame(&t, &seq) == 1 && seq == 5U);
    mock_scanout_status = 0x08U;
    assert(fes_nano_pr_mac_window_frame(&t, &seq) == 1 && seq == 5U);
}

static void test_pr_scanout_tables(void)
{
    init_tables_fixture();
    memset(mock_pr_tables, 0, sizeof(mock_pr_tables));
    assert(fes_nano_pr_scanout_tables_install() == 1);
    assert(pr_state.scanout_ste_live == 1U);
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 832U) == 13ULL);
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 832U + 16U) ==
        nano_stage2_ste_word(2U, PR_SCANOUT_VMID, PR_SCANOUT_L1_BASE));
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 832U + 24U) == PR_SCANOUT_L1_BASE);
    assert(*phys_ptr(PR_SCANOUT_L1_BASE + 16U) == (PR_SCANOUT_L2_BASE | 3U));
    assert(*phys_ptr(PR_SCANOUT_L1_BASE + 0U) == 0ULL);
    for (unsigned k = 0; k < 4U; k++)
        assert(*phys_ptr(PR_SCANOUT_L2_BASE + 8U * (168U + k)) ==
            pr_stage2_block_2m(PR_SCANOUT_BASE_DDR + (uint64_t)k * UINT64_C(0x200000), 1U));
    assert(*phys_ptr(PR_SCANOUT_L2_BASE + 8U * 167U) == 0ULL);
    assert(*phys_ptr(PR_SCANOUT_L2_BASE + 8U * 172U) == 0ULL);
    for (unsigned k = 0; k < 128U; k++)
        assert(*phys_ptr(PR_SCANOUT_L2_BASE + 8U * (256U + k)) ==
            pr_stage2_block_2m(PR_WINDOW_BASE_DDR + (uint64_t)k * UINT64_C(0x200000), 3U));
    assert(*phys_ptr(PR_SCANOUT_L2_BASE + 8U * 384U) == 0ULL);

    /* PR prepare + finish must leave scanout STE[13] and its L1/L2 intact. */
    uint64_t r[4] = {0};
    assert(fes_nano_pr_prepare(688128U, 17U, 6U, r) == 0 && r[0] == 0);
    assert(fes_nano_pr_start_begin() == 0);
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 832U + 24U) == PR_SCANOUT_L1_BASE);
    fes_nano_pr_finish(0U);
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 832U + 24U) == PR_SCANOUT_L1_BASE);
    assert(*phys_ptr(PR_SCANOUT_L1_BASE + 16U) == (PR_SCANOUT_L2_BASE | 3U));

    fes_nano_pr_scanout_tables_clear();
    assert(pr_state.scanout_ste_live == 0U);
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 832U) == 1ULL);
    for (uint32_t off = 0; off < PR_SCANOUT_TABLES_BYTES; off += 8U)
        assert(*phys_ptr(PR_SCANOUT_L1_BASE + off) == 0ULL);
}

static void test_pr_coherent_arena_ste14(void)
{
    init_tables_fixture();
    memset(mock_pr_tables, 0, sizeof(mock_pr_tables));
    mac_window.active = 0U;
    /* Out-of-range, misaligned, and bad-span grants must be rejected. */
    assert(fes_nano_pr_coherent_grant(0x80000000ULL, 256U << 10) != 0);
    assert(fes_nano_pr_coherent_grant(0x85001000ULL, 256U << 10) != 0);
    assert(fes_nano_pr_coherent_grant(0x85000000ULL, 128U << 10) != 0);
    assert(fes_nano_pr_coherent_grant(0x85000000ULL, 3U << 20) != 0);
    /* Valid 256 KiB naturally aligned grant inside [0x84000000, 0x94000000). */
    const uint64_t base = 0x85040000ULL;
    const uint64_t span = 256U << 10;
    assert(fes_nano_pr_coherent_grant(base, span) == 0);
    assert(pr_state.coherent_ste_live == 1U);
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 896U) == 13ULL);
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 896U + 16U) ==
        nano_stage2_ste_word(2U, PR_COH_VMID, PR_COH_L1_BASE));
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 896U + 24U) == PR_COH_L1_BASE);
    /* Leaf descriptors must be Normal-WB (15<<2), SHCFG=ISH/preserve (3<<8), RW (3<<6), XN (3<<53). */
    unsigned start_p = (unsigned)((base >> 12) & 511U);
    assert(*phys_ptr(PR_COH_L3_BASE + 8U * start_p) == pr_stage2_coh_page(base));
    assert((*phys_ptr(PR_COH_L3_BASE + 8U * start_p) & (15U << 2)) == (15U << 2));
    assert(*phys_ptr(PR_COH_L3_BASE + 8U * (start_p + 63U)) == pr_stage2_coh_page(base + span - 4096U));
    assert(*phys_ptr(PR_COH_L3_BASE + 8U * (start_p + 64U)) == 0ULL);
    assert(*phys_ptr(PR_COH_L3_BASE + 8U * (start_p - 1U)) == 0ULL);
    /* mac_window_word(896..959) exposes live STE[14]. */
    assert(mac_window_word(896U) == 13ULL);
    /* Scanout clear must auto-revoke STE[14] and zero PR_COH pages. */
    fes_nano_pr_scanout_tables_clear();
    assert(pr_state.coherent_ste_live == 0U);
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 896U) == 1ULL);
    for (uint32_t off = 0; off < PR_COH_TABLES_BYTES; off += 8U)
        assert(*phys_ptr(PR_COH_L1_BASE + off) == 0ULL);

    /* Active MAC window: grant/revoke/re-grant must preserve shared SMMU cursor. */
    init_tables_fixture();
    memset(mock_pr_tables, 0, sizeof(mock_pr_tables));
    mac_window.active = 1U;
    mac_window.completed = 6U;
    mac_window.generation = mac_handoff.generation;
    mac_window.displayed = 0U;
    const uint32_t expected_cursor = (mac_handoff.cursor + 6U) & 15U;
    test_write32(MAC_SMMU + 0x80U, NANO_MAC_TABLE_BASE);
    test_write32(MAC_SMMU + 0x90U, MAC_CMD | 3U);
    test_write32(MAC_SMMU + 0xa0U, MAC_EVT | 3U);
    test_write32(MAC_SMMU + 0x20U, 13U);
    test_write32(MAC_SMMU + 0x24U, 13U);
    test_write32(MAC_SMMU + 0x98U, expected_cursor);
    test_write32(MAC_SMMU + 0x9cU, expected_cursor);
    mock_scanout_status = 0x49U;
    mock_scanout_accepted = 3U;
    mock_scanout_displayed = 3U;
    assert(fes_nano_pr_coherent_grant(base, span) == 0);
    assert(pr_state.coherent_ste_live == 1U);
    assert(test_read32(MAC_SMMU + 0x98U) == expected_cursor);
    assert(test_read32(MAC_SMMU + 0x9cU) == expected_cursor);
    assert(fes_nano_pr_mac_window_progress() == 1);
    assert(fes_nano_pr_coherent_grant(0ULL, 0ULL) == 0);
    assert(pr_state.coherent_ste_live == 0U);
    assert(*phys_ptr(NANO_MAC_TABLE_BASE + 896U) == 1ULL);
    assert(test_read32(MAC_SMMU + 0x98U) == expected_cursor);
    assert(test_read32(MAC_SMMU + 0x9cU) == expected_cursor);
    assert(fes_nano_pr_coherent_grant(base, span) == 0);
    assert(pr_state.coherent_ste_live == 1U);
    assert(test_read32(MAC_SMMU + 0x98U) == expected_cursor);
    assert(fes_nano_pr_coherent_grant(0ULL, 0ULL) == 0);
    mac_window.active = 0U;
}

int main(void)
{
    test_program_role_admission();
    test_scanout_stop_and_clear();
    test_pr_prepare_and_finish();
    test_pr_mac_window();
    test_pr_scanout_tables();
    test_pr_coherent_arena_ste14();
    printf("PASS pr_shell_test\n");
    return 0;
}
