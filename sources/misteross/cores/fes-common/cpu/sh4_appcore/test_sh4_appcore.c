/* SPDX-License-Identifier: GPL-3.0-or-later */
#include "dc_bios_periph.h"
#include "fes_appcore_cosim.h"
#include "fes_sh4_bridge.h"
#include "sh4_jit_arm64.h"
#include "sh4_state.h"

#include <math.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

/* Export symbol defined by sh4_appcore.c. */
extern const fes_appcore_export_t _fes_appcore_exp_g_sh4_vt;

static void die(const char *msg, int line) {
    fprintf(stderr, "FAIL line %d: %s\n", line, msg);
    exit(1);
}

#define CHECK(cond) do { if (!(cond)) die(#cond, __LINE__); } while (0)
#define CHECK_NEAR(a, b, eps) CHECK(fabsf((a) - (b)) <= (eps))

static void put_op(uint8_t *ram, uint32_t addr, uint16_t op) {
    uint32_t off = sh4_virt_to_phys(addr) - SH4_RAM_BASE;
    ram[off]     = (uint8_t)(op & 0xFFu);
    ram[off + 1] = (uint8_t)((op >> 8) & 0xFFu);
}

typedef struct mock_bus {
    uint32_t last_read_addr;
    uint32_t last_write_addr;
    uint32_t last_write_val;
    uint32_t last_sq_dst;
    uint32_t sq_flush_calls;
    uint32_t sleep_calls;
    uint32_t mmio_regs[16];
} mock_bus_t;

static uint32_t mock_read(void *user, uint32_t phys_addr, uint32_t size) {
    mock_bus_t *mb = (mock_bus_t *)user;
    (void)size;
    mb->last_read_addr = phys_addr;
    if (phys_addr == 0x005F8000u) {
        return 0x17FD11DBu; /* Holly SB_ID */
    }
    return 0xDEADBEEFu;
}

static void mock_write(void *user, uint32_t phys_addr, uint32_t val, uint32_t size) {
    mock_bus_t *mb = (mock_bus_t *)user;
    (void)size;
    mb->last_write_addr = phys_addr;
    mb->last_write_val = val;
}

static void mock_sq_flush(void *user, uint32_t dst_addr, const uint32_t words[8]) {
    mock_bus_t *mb = (mock_bus_t *)user;
    (void)words;
    mb->last_sq_dst = dst_addr;
    mb->sq_flush_calls += 1u;
}

static void mock_sleep(void *user) {
    mock_bus_t *mb = (mock_bus_t *)user;
    mb->sleep_calls += 1u;
}

static void test_integer_and_delay_slots(uint8_t *ram) {
    sh4_state_t st;
    mock_bus_t mb;
    memset(&mb, 0, sizeof(mb));
    st.ram = ram;
    st.ram_size = SH4_RAM_SIZE;
    st.bios = NULL;
    st.bios_size = 0u;
    st.coherent = NULL;
    st.code_dirty_pages = NULL;
    st.code_dirty_count = 0u;
    st.read_cb = mock_read;
    st.write_cb = mock_write;
    st.sq_flush_cb = mock_sq_flush;
    st.sleep_cb = mock_sleep;
    st.bus_user = &mb;
    sh4_reset(&st);

    st.pc = 0x8C010000u;
    uint32_t pc = st.pc;
    put_op(ram, pc, 0xE10A); pc += 2; /* MOV #10, R1 */
    put_op(ram, pc, 0xE205); pc += 2; /* MOV #5, R2 */
    put_op(ram, pc, 0x312C); pc += 2; /* ADD R2, R1 -> 15 */
    put_op(ram, pc, 0x7103); pc += 2; /* ADD #3, R1 -> 18 */
    put_op(ram, pc, 0x3128); pc += 2; /* SUB R2, R1 -> 13 */
    put_op(ram, pc, 0x0317); pc += 2; /* MUL.L R1, R3 (set R3=4 first via MOV) */
    put_op(ram, pc, 0xB002); pc += 2; /* BSR +4 (target = pc+4+4) */
    put_op(ram, pc, 0xE407); pc += 2; /* delay slot: MOV #7, R4 */
    put_op(ram, pc, 0xE501); pc += 2; /* skipped on call, executed after RTS: MOV #1, R5 */
    put_op(ram, pc, 0x0009); pc += 2; /* NOP (stop point) */
    /* BSR target at 0x8C010014: */
    put_op(ram, 0x8C010014u, 0xE62A); /* MOV #42, R6 */
    put_op(ram, 0x8C010016u, 0x000B); /* RTS */
    put_op(ram, 0x8C010018u, 0x7601); /* delay slot: ADD #1, R6 -> 43 */

    st.r[3] = 4u;
    sh4_run_cycles(&st, 12u);
    CHECK(st.r[1] == 13u);
    CHECK(st.macl == 13u * 4u);
    CHECK(st.r[4] == 7u);
    CHECK(st.r[5] == 1u);
    CHECK(st.r[6] == 43u);

    /* Verify DIV0S sets Q/M/T cleanly. */
    st.r[0] = 0x80000000u;
    st.r[1] = 1u;
    st.pc = 0x8C010100u;
    put_op(ram, st.pc, 0x2017); /* DIV0S R1, R0 */
    sh4_step_one(&st);
    CHECK((st.sr & SH4_SR_Q) != 0u);
    CHECK((st.sr & SH4_SR_M) == 0u);
    CHECK((st.sr & SH4_SR_T) != 0u);

    /* Holly MMIO read callback check. */
    CHECK(sh4_read32(&st, 0xA05F8000u) == 0x17FD11DBu);
    CHECK(mb.last_read_addr == 0x005F8000u);
    sh4_write32(&st, 0xA05F8040u, 0x12345678u);
    CHECK(mb.last_write_addr == 0x005F8040u);
    CHECK(mb.last_write_val == 0x12345678u);

    /* BSRF (0x0n03) saves PR; BRAF (0x0n23) preserves PR. */
    st.pr = 0xCAFEBABEu;
    st.r[3] = 0x10u;
    st.pc = 0x8C010200u;
    put_op(ram, st.pc, 0x0323u); /* BRAF R3 */
    put_op(ram, st.pc + 2u, 0x0009u); /* delay slot NOP */
    sh4_step_one(&st);
    sh4_step_one(&st);
    CHECK(st.pc == 0x8C010214u);
    CHECK(st.pr == 0xCAFEBABEu);

    st.pc = 0x8C010220u;
    put_op(ram, st.pc, 0x0303u); /* BSRF R3 */
    put_op(ram, st.pc + 2u, 0x0009u); /* delay slot NOP */
    sh4_step_one(&st);
    sh4_step_one(&st);
    CHECK(st.pc == 0x8C010234u);
    CHECK(st.pr == 0x8C010224u);

    /* MOV.B/W/L @Rm+, Rn suppresses postincrement when m == n. */
    sh4_write32(&st, 0x8C010300u, 0x00001234u);
    st.r[6] = 0x8C010300u;
    st.pc = 0x8C010320u;
    put_op(ram, st.pc, 0x6666u); /* MOV.L @R6+, R6 */
    sh4_step_one(&st);
    CHECK(st.r[6] == 0x00001234u);

    st.r[6] = 0x8C010300u;
    put_op(ram, st.pc, 0x6665u); /* MOV.W @R6+, R6 */
    sh4_step_one(&st);
    CHECK(st.r[6] == 0x00001234u);

    st.r[6] = 0x8C010300u;
    put_op(ram, st.pc, 0x6664u); /* MOV.B @R6+, R6 */
    sh4_step_one(&st);
    CHECK(st.r[6] == 0x00000034u);
}

static void test_irq_bank_and_rte(uint8_t *ram) {
    sh4_state_t st;
    memset(&st, 0, sizeof(st));
    st.ram = ram;
    st.ram_size = SH4_RAM_SIZE;
    sh4_reset(&st);

    st.vbr = 0x8C000000u;
    st.pc = 0x8C020000u;
    /* Clear BL, RB, IMASK=0, keep MD=1. */
    sh4_set_sr(&st, SH4_SR_MD);
    st.r[0] = 0x11111111u;
    st.r_bank[0] = 0x22222222u;

    /* Interrupt level 6 arrives -> taken on next step. */
    st.pending_irq_level = 6u;
    st.pending_irq_event = 0x320u;
    put_op(ram, 0x8C000600u, 0x0009u); /* NOP at IRQ vector */
    put_op(ram, 0x8C000602u, 0x002Bu); /* RTE */
    put_op(ram, 0x8C000604u, 0xE755u); /* delay slot: MOV #0x55, R7 (banked!) */
    put_op(ram, 0x8C020000u, 0x0009u); /* NOP at interrupted PC */

    sh4_step_one(&st);
    CHECK(st.pc == 0x8C000602u);
    CHECK(st.spc == 0x8C020000u);
    CHECK(st.last_expevt == 0x320u);
    CHECK(st.r[0] == 0x22222222u); /* RB swapped! */
    CHECK(st.r_bank[0] == 0x11111111u);

    /* Execute RTE + delay slot; verify bank and PC restored. */
    sh4_step_one(&st);
    sh4_step_one(&st);
    CHECK(st.pc == 0x8C020000u);
    CHECK(st.r[0] == 0x11111111u);
    CHECK(st.r[7] == 0x55u); /* Delay slot runs with restored SR.RB=0 */
    CHECK((st.sr & SH4_SR_BL) == 0u);
}

static void test_fpu_and_vector_ops(uint8_t *ram) {
    sh4_state_t st;
    memset(&st, 0, sizeof(st));
    st.ram = ram;
    st.ram_size = SH4_RAM_SIZE;
    sh4_reset(&st);
    sh4_set_sr(&st, SH4_SR_MD); /* Enable FPU (FD=0) */

    /* FMAC FR0, FR1, FR2 -> 2.0 * 3.0 + 4.0 = 10.0 */
    st.fr[0] = sh4_f32_to_u32(2.0f);
    st.fr[1] = sh4_f32_to_u32(3.0f);
    st.fr[2] = sh4_f32_to_u32(4.0f);
    st.pc = 0x8C030000u;
    put_op(ram, st.pc, 0xF21Eu); /* FMAC FR0, FR1, FR2 */
    sh4_step_one(&st);
    CHECK_NEAR(sh4_u32_to_f32(st.fr[2]), 10.0f, 1e-5f);

    /* FSQRT & FSRRA */
    st.fr[4] = sh4_f32_to_u32(16.0f);
    put_op(ram, st.pc, 0xF46Du); /* FSQRT FR4 */
    sh4_step_one(&st);
    CHECK_NEAR(sh4_u32_to_f32(st.fr[4]), 4.0f, 1e-5f);

    st.fr[5] = sh4_f32_to_u32(4.0f);
    put_op(ram, st.pc, 0xF57Du); /* FSRRA FR5 */
    sh4_step_one(&st);
    CHECK_NEAR(sh4_u32_to_f32(st.fr[5]), 0.5f, 1e-5f);

    /* FSCA across 0, 90, 180, 270 degrees (0, 16384, 32768, 49152). */
    const uint32_t angles[4] = { 0u, 16384u, 32768u, 49152u };
    const float exp_s[4]     = { 0.0f, 1.0f, 0.0f, -1.0f };
    const float exp_c[4]     = { 1.0f, 0.0f, -1.0f, 0.0f };
    for (int i = 0; i < 4; ++i) {
        st.fpul = angles[i];
        put_op(ram, st.pc, 0xF0FDu); /* FSCA FPUL, DR0 */
        sh4_step_one(&st);
        CHECK_NEAR(sh4_u32_to_f32(st.fr[0]), exp_s[i], 1e-5f);
        CHECK_NEAR(sh4_u32_to_f32(st.fr[1]), exp_c[i], 1e-5f);
    }

    /* FIPR FV0, FV4 -> (1,2,3,4) . (5,6,7,8) = 70 */
    st.fr[0] = sh4_f32_to_u32(1.0f); st.fr[1] = sh4_f32_to_u32(2.0f);
    st.fr[2] = sh4_f32_to_u32(3.0f); st.fr[3] = sh4_f32_to_u32(4.0f);
    st.fr[4] = sh4_f32_to_u32(5.0f); st.fr[5] = sh4_f32_to_u32(6.0f);
    st.fr[6] = sh4_f32_to_u32(7.0f); st.fr[7] = sh4_f32_to_u32(8.0f);
    put_op(ram, st.pc, 0xF4EDu); /* FIPR FV0, FV4 -> FR7 */
    sh4_step_one(&st);
    CHECK_NEAR(sh4_u32_to_f32(st.fr[7]), 70.0f, 1e-4f);

    /* FTRV XMTRX, FV0: translation matrix + (1, 2, 3, 1) -> (11, 22, 33, 1). */
    for (int i = 0; i < 16; ++i) st.xf[i] = sh4_f32_to_u32(0.0f);
    st.xf[0]  = sh4_f32_to_u32(1.0f);
    st.xf[5]  = sh4_f32_to_u32(1.0f);
    st.xf[10] = sh4_f32_to_u32(1.0f);
    st.xf[15] = sh4_f32_to_u32(1.0f);
    st.xf[12] = sh4_f32_to_u32(10.0f);
    st.xf[13] = sh4_f32_to_u32(20.0f);
    st.xf[14] = sh4_f32_to_u32(30.0f);
    st.fr[0] = sh4_f32_to_u32(1.0f); st.fr[1] = sh4_f32_to_u32(2.0f);
    st.fr[2] = sh4_f32_to_u32(3.0f); st.fr[3] = sh4_f32_to_u32(1.0f);
    put_op(ram, st.pc, 0xF1FDu); /* FTRV XMTRX, FV0 */
    sh4_step_one(&st);
    CHECK_NEAR(sh4_u32_to_f32(st.fr[0]), 11.0f, 1e-5f);
    CHECK_NEAR(sh4_u32_to_f32(st.fr[1]), 22.0f, 1e-5f);
    CHECK_NEAR(sh4_u32_to_f32(st.fr[2]), 33.0f, 1e-5f);
    CHECK_NEAR(sh4_u32_to_f32(st.fr[3]),  1.0f, 1e-5f);

    /* FRCHG swaps FR and XF banks. */
    put_op(ram, st.pc, 0xFBFDu); /* FRCHG */
    sh4_step_one(&st);
    CHECK_NEAR(sh4_u32_to_f32(st.fr[12]), 10.0f, 1e-5f);

    /* FSTS (0xFn0D: FPUL -> FRn) and FLDS (0xFn1D: FRn -> FPUL). */
    st.fpul = 0x3F800000u;
    st.fr[2] = 0x40000000u;
    put_op(ram, st.pc, 0xF20Du); /* FSTS FPUL, FR2 */
    sh4_step_one(&st);
    CHECK(st.fr[2] == 0x3F800000u);
    CHECK(st.fpul == 0x3F800000u);
    st.fr[3] = 0x40400000u;
    put_op(ram, st.pc, 0xF31Du); /* FLDS FR3, FPUL */
    sh4_step_one(&st);
    CHECK(st.fpul == 0x40400000u);

    /* SR.FD triggers restartable FPU_DIS exception saving faulting instruction PC in SPC. */
    sh4_set_sr(&st, SH4_SR_MD | SH4_SR_FD);
    st.vbr = 0x8C000000u;
    uint32_t fault_pc = st.pc;
    put_op(ram, st.pc, 0xF000u);
    sh4_step_one(&st);
    CHECK(st.pc == 0x8C000100u);
    CHECK(st.spc == fault_pc);
    CHECK(st.last_expevt == SH4_EXPEVT_FPU_DIS);
}

static void test_sq_coherent_ring(uint8_t *ram) {
    fes_sh4_coherent_t *coh = (fes_sh4_coherent_t *)calloc(1u, sizeof(*coh));
    CHECK(coh != NULL);
    coh->magic = FES_SH4_COHERENT_MAGIC;
    coh->version = FES_SH4_COHERENT_VERSION;

    sh4_state_t st;
    mock_bus_t mb;
    memset(&mb, 0, sizeof(mb));
    memset(&st, 0, sizeof(st));
    st.ram = ram;
    st.ram_size = SH4_RAM_SIZE;
    st.coherent = coh;
    st.write_cb = mock_write;
    st.sq_flush_cb = mock_sq_flush;
    st.bus_user = &mb;
    sh4_reset(&st);

    /* Configure QACR0 for Holly TA polygon FIFO (0x1000_0000). */
    sh4_write32(&st, SH4_MMIO_QACR0, 0x10u);
    for (uint32_t i = 0u; i < 8u; ++i) {
        sh4_write32(&st, 0xE0000000u + i * 4u, 0xA0000000u + i);
    }
    st.r[4] = 0xE0000000u;
    st.pc = 0x8C040000u;
    put_op(ram, st.pc, 0x0483u); /* PREF @R4 */
    sh4_step_one(&st);

    CHECK(coh->sq_head == 1u);
    CHECK(coh->sq_drops == 0u);
    CHECK(mb.sq_flush_calls == 1u);
    CHECK(mb.last_sq_dst == 0x10000000u);
    CHECK(coh->sq_ring[0].dst_addr == 0x10000000u);
    for (uint32_t i = 0u; i < 8u; ++i) {
        CHECK(coh->sq_ring[0].words[i] == (0xA0000000u + i));
    }

    /* Fill ring completely and verify drop counter increments cleanly. */
    for (uint32_t i = 1u; i < FES_SH4_SQ_RING_CAPACITY; ++i) {
        sh4_pref(&st, 0xE0000000u);
    }
    CHECK(coh->sq_head == FES_SH4_SQ_RING_CAPACITY);
    CHECK(coh->sq_drops == 0u);
    sh4_pref(&st, 0xE0000000u);
    CHECK(coh->sq_drops == 1u);

    /* Main RAM Store Queue burst (QACR0 = 0x0C) writes 32 B into st->ram without hitting TA ring. */
    uint32_t prev_flushes = mb.sq_flush_calls;
    sh4_write32(&st, SH4_MMIO_QACR0, 0x0Cu);
    for (uint32_t i = 0u; i < 8u; ++i) {
        sh4_write32(&st, 0xE0000000u + i * 4u, 0xCAFE0000u + i);
    }
    sh4_pref(&st, 0xE0050000u);
    CHECK(mb.sq_flush_calls == prev_flushes);
    for (uint32_t i = 0u; i < 8u; ++i) {
        uint32_t got = 0u;
        memcpy(&got, ram + 0x050000u + i * 4u, 4u);
        CHECK(got == (0xCAFE0000u + i));
    }

    free(coh);
}

static void test_a64_jit_encoder_and_cache(uint8_t *ram) {
    CHECK(sh4_a64_nop() == 0xD503201Fu);
    CHECK(sh4_a64_ret(30u) == 0xD65F03C0u);
    CHECK(sh4_a64_movz(0u, 9u, 0x000Au, 0u) == 0x52800149u);
    CHECK(sh4_a64_add_imm(0u, 9u, 9u, 3u) == 0x11000D29u);
    CHECK(sh4_a64_neon_fmul_4s(5u, 0u, 4u) == 0x6E24DC05u);

    sh4_state_t st;
    memset(&st, 0, sizeof(st));
    st.ram = ram;
    st.ram_size = SH4_RAM_SIZE;
    sh4_reset(&st);
    sh4_set_sr(&st, SH4_SR_MD);

    /* Emit a hot integer + FTRV block and confirm compiled word count & SMC invalidation. */
    uint32_t start_pc = 0x8C050000u;
    uint32_t pc = start_pc;
    put_op(ram, pc, 0xE105u); pc += 2; /* MOV #5, R1 */
    put_op(ram, pc, 0x7107u); pc += 2; /* ADD #7, R1 */
    put_op(ram, pc, 0xF1FDu); pc += 2; /* FTRV XMTRX, FV0 (NEON) */
    put_op(ram, pc, 0x4108u); pc += 2; /* SHLL2 R1 */
    put_op(ram, pc, 0x000Bu); pc += 2; /* RTS (ends block) */
    put_op(ram, pc, 0x0000u);          /* Sentinel keeps block at 4 insns */

    uint32_t out_words[SH4_JIT_MAX_EMIT_WORDS];
    uint32_t insns = 0u;
    uint32_t nwords = sh4_jit_compile_words(&st, start_pc, out_words, SH4_JIT_MAX_EMIT_WORDS, &insns);
    CHECK(insns == 4u);
    CHECK(nwords > 16u);
    CHECK(out_words[nwords - 1u] == sh4_a64_ret(30u));

    /* Verify JIT cache init, lookup, and SMC dirty-page invalidation. */
    uint64_t sbytes = sh4_jit_scratch_bytes(SH4_RAM_SIZE);
    uint8_t *scratch = (uint8_t *)calloc(1u, (size_t)sbytes);
    uint8_t *jit_buf = (uint8_t *)calloc(1u, 65536u);
    CHECK(scratch != NULL && jit_buf != NULL);

    fes_routine_ctx_t actx;
    memset(&actx, 0, sizeof(actx));
    actx.abi_version = FES_APPCORE_ABI_VERSION;
    actx.jit_rw = jit_buf;
    actx.jit_rx = jit_buf;
    actx.jit_bytes = 65536u;

    sh4_jit_ctx_t jctx;
    CHECK(sh4_jit_init(&jctx, &actx, &st, scratch, sbytes) == 0);
    st.pc = start_pc;
    sh4_jit_entry_t *ent = sh4_jit_lookup_or_compile(&jctx, &st);
    CHECK(ent != NULL);
    CHECK(ent->sh4_pc == start_pc);
    CHECK(ent->insn_count == 4u);
    CHECK(jctx.blocks_compiled == 1u);

    /* Writing to a non-code 64-byte line on the same 4 KiB page must NOT trigger SMC invalidation. */
    sh4_write32(&st, start_pc + 0x200u, 0x12345678u);
    sh4_jit_invalidate_dirty(&jctx);
    CHECK(jctx.smc_invalidations == 0u);
    CHECK(ent->jit_bytes > 0u);

    /* Writing to data in the SAME 64-byte line outside the compiled 8-byte block must NOT invalidate. */
    sh4_write32(&st, start_pc + 16u, 0xCAFEBABEu);
    sh4_jit_invalidate_dirty(&jctx);
    CHECK(jctx.smc_invalidations == 0u);
    CHECK(ent->jit_bytes > 0u);

    /* Main RAM Store Queue burst (QACR0 = 0x0C) on the compiled 64-byte line MUST invalidate it. */
    sh4_write32(&st, SH4_MMIO_QACR0, 0x0Cu);
    for (uint32_t i = 0u; i < 8u; ++i) {
        sh4_write32(&st, 0xE0000000u + i * 4u, 0xE109E109u);
    }
    sh4_pref(&st, 0xE0000000u | (start_pc & 0x00FFFFE0u));
    sh4_jit_invalidate_dirty(&jctx);
    CHECK(jctx.smc_invalidations == 1u);
    CHECK(ent->jit_bytes == 0u);

    /* Recompile and confirm direct 16-bit write onto the compiled line also invalidates. */
    ent = sh4_jit_lookup_or_compile(&jctx, &st);
    CHECK(ent != NULL);
    sh4_write16(&st, start_pc, 0xE109u);
    sh4_jit_invalidate_dirty(&jctx);
    CHECK(jctx.smc_invalidations == 2u);
    CHECK(ent->jit_bytes == 0u);

    /* Native branch and delay-slot pair compilation (BT, BF, BRA, BSR, JSR, BF/S, RTS). */
    CHECK(sh4_a64_csel(20u, 10u, 11u, 0u) == 0x1A8B0154u);
    uint32_t br_words[SH4_JIT_MAX_EMIT_WORDS];
    uint32_t br_insns = 0u;
    uint32_t br_pc = 0x8C050100u;
    put_op(ram, br_pc, 0x8904u); /* BT +8 */
    CHECK(sh4_jit_compile_words(&st, br_pc, br_words, SH4_JIT_MAX_EMIT_WORDS, &br_insns) > 0u);
    CHECK(br_insns == 1u);
    put_op(ram, br_pc, 0x8B04u); /* BF +8 */
    CHECK(sh4_jit_compile_words(&st, br_pc, br_words, SH4_JIT_MAX_EMIT_WORDS, &br_insns) > 0u);
    CHECK(br_insns == 1u);
    put_op(ram, br_pc, 0xA005u); put_op(ram, br_pc + 2u, 0x0009u); /* BRA; NOP */
    CHECK(sh4_jit_compile_words(&st, br_pc, br_words, SH4_JIT_MAX_EMIT_WORDS, &br_insns) > 0u);
    CHECK(br_insns == 2u);
    put_op(ram, br_pc, 0xB005u); put_op(ram, br_pc + 2u, 0x0009u); /* BSR; NOP */
    CHECK(sh4_jit_compile_words(&st, br_pc, br_words, SH4_JIT_MAX_EMIT_WORDS, &br_insns) > 0u);
    CHECK(br_insns == 2u);
    put_op(ram, br_pc, 0x410Bu); put_op(ram, br_pc + 2u, 0xE100u); /* JSR @R1; MOV #0, R1 */
    CHECK(sh4_jit_compile_words(&st, br_pc, br_words, SH4_JIT_MAX_EMIT_WORDS, &br_insns) > 0u);
    CHECK(br_insns == 2u);
    put_op(ram, br_pc, 0x8FFCu); put_op(ram, br_pc + 2u, 0x3220u); /* BF/S; CMP/EQ R2, R2 */
    CHECK(sh4_jit_compile_words(&st, br_pc, br_words, SH4_JIT_MAX_EMIT_WORDS, &br_insns) > 0u);
    CHECK(br_insns == 2u);
    put_op(ram, br_pc, 0x000Bu); put_op(ram, br_pc + 2u, 0x4F26u); /* RTS; LDS.L @R15+, PR */
    CHECK(sh4_jit_compile_words(&st, br_pc, br_words, SH4_JIT_MAX_EMIT_WORDS, &br_insns) > 0u);
    CHECK(br_insns == 2u);

    /* Verify sh4_state_t.fr and xf are 16-byte aligned and LDR Q0/Q4 encode exact offsets. */
    CHECK((offsetof(sh4_state_t, fr) & 15u) == 0u);
    CHECK((offsetof(sh4_state_t, xf) & 15u) == 0u);
    uint32_t want_ldr_xf0 = 0x3DC00000u | ((((uint32_t)offsetof(sh4_state_t, xf)) >> 4) << 10) | (19u << 5) | 0u;
    uint32_t want_ldr_fr0 = 0x3DC00000u | ((((uint32_t)offsetof(sh4_state_t, fr)) >> 4) << 10) | (19u << 5) | 4u;
    int saw_xf0 = 0, saw_fr0 = 0;
    for (uint32_t i = 0u; i < nwords; ++i) {
        if (out_words[i] == want_ldr_xf0) saw_xf0 = 1;
        if (out_words[i] == want_ldr_fr0) saw_fr0 = 1;
    }
    CHECK(saw_xf0 && saw_fr0);

    /* Block compilation must stop at 4 KiB page boundaries so one page tracks it exactly. */
    uint32_t edge_pc = 0x8C050FFEu;
    put_op(ram, edge_pc, 0xE101u);      /* MOV #1, R1 (last 2 bytes of page 0x50) */
    put_op(ram, edge_pc + 2u, 0xE202u); /* MOV #2, R2 (first 2 bytes of page 0x51) */
    uint32_t edge_insns = 0u;
    uint32_t edge_words = sh4_jit_compile_words(&st, edge_pc, out_words, SH4_JIT_MAX_EMIT_WORDS, &edge_insns);
    CHECK(edge_words > 0u);
    CHECK(edge_insns == 1u);

    free(jit_buf);
    free(scratch);
}

static void test_appcore_cosim_lifecycle(uint8_t *ram) {
    fes_sh4_coherent_t *coh = (fes_sh4_coherent_t *)calloc(1u, sizeof(*coh));
    uint64_t sbytes = sh4_jit_scratch_bytes(SH4_RAM_SIZE);
    uint8_t *scratch = (uint8_t *)calloc(1u, (size_t)sbytes);
    uint8_t *jit_buf = (uint8_t *)calloc(1u, 65536u);
    uint32_t mmio[16];
    memset(mmio, 0, sizeof(mmio));
    CHECK(coh != NULL && scratch != NULL && jit_buf != NULL);
    coh->magic = FES_SH4_COHERENT_MAGIC;
    coh->version = FES_SH4_COHERENT_VERSION;

    fes_cosim_session_t sess;
    CHECK(strcmp(_fes_appcore_exp_g_sh4_vt.name, "sh4_hybrid") == 0);
    fes_cosim_init_session(
        &sess, _fes_appcore_exp_g_sh4_vt.vtable, FES_SLOT_PERF0, 200000000u,
        scratch, sbytes, NULL, 0u, ram, SH4_RAM_SIZE, mmio, sizeof(mmio));
    fes_cosim_configure_coherent(&sess, coh, sizeof(*coh));
    fes_cosim_configure_jit(&sess, jit_buf, jit_buf, 65536u);

    CHECK(fes_cosim_start(&sess) == 0);
    /* Verify stop_req exits run() cleanly, IRQ delivery works, and stop quiesces. */
    sess.stop_flag = 1u;
    sess.vtable->run(&sess.ctx);
    fes_cosim_deliver_irq(&sess, 6u);
    CHECK(sess.irq_count == 1u);
    fes_cosim_stop(&sess);

    free(jit_buf);
    free(scratch);
    free(coh);
}

static void test_kos_isa_ocram_p4_and_double_fpu(uint8_t *ram) {
    sh4_state_t st;
    mock_bus_t mb;
    fes_sh4_coherent_t *coh = (fes_sh4_coherent_t *)calloc(1u, sizeof(*coh));
    CHECK(coh != NULL);
    coh->magic = FES_SH4_COHERENT_MAGIC;
    coh->version = FES_SH4_COHERENT_VERSION;
    memset(&mb, 0, sizeof(mb));
    memset(&st, 0, sizeof(st));
    st.ram = ram;
    st.ram_size = SH4_RAM_SIZE;
    st.coherent = coh;
    st.write_cb = mock_write;
    st.sq_flush_cb = mock_sq_flush;
    st.bus_user = &mb;
    sh4_reset(&st);
    sh4_set_sr(&st, SH4_SR_MD);

    /* P4 registers: PVR, PRR, CCR.ICI self-clearing + cache_flush_seq bump. */
    CHECK(sh4_read32(&st, 0xFF000030u) == 0x040205C1u);
    CHECK(sh4_read32(&st, 0xFF000044u) == 0x00000100u);
    uint32_t seq0 = st.cache_flush_seq;
    sh4_write32(&st, 0xFF00001Cu, 0x0821u); /* CCR.ICI | CCR.ORA | CCR.ICE */
    CHECK(st.cache_flush_seq == seq0 + 1u);
    CHECK((sh4_read32(&st, 0xFF00001Cu) & 0x0800u) == 0u);
    CHECK((sh4_read32(&st, 0xFF00001Cu) & 0x0020u) != 0u);

    /* OCRAM: both contiguous 0x7C001000 and split-bank 0x7C002000 when CCR.ORA=1. */
    sh4_write32(&st, 0x7C000100u, 0xCAFEBABEu);
    CHECK(sh4_read32(&st, 0x7C000100u) == 0xCAFEBABEu);
    sh4_write16(&st, 0x7C001004u, 0x1234u);
    CHECK(sh4_read16(&st, 0x7C001004u) == 0x1234u);
    sh4_write8(&st, 0x7C002008u, 0x5Au);
    CHECK(sh4_read8(&st, 0x7C002008u) == 0x5Au);
    CHECK(sh4_read8(&st, 0x7C001008u) == 0x5Au);
    /* P4 on-chip peripherals (e.g. SCIF 0xFFE8000C) must NOT be shadowed by OCRAM when CCR.ORA=1. */
    sh4_write8(&st, 0xFFE8000Cu, 'K');
    CHECK(mb.last_write_addr == 0xFFE8000Cu && mb.last_write_val == 'K');

    /* TRAPA sets TRA = imm << 2; IRQ sets last_intevt. */
    st.vbr = 0x8C000000u;
    st.pc = 0x8C050000u;
    put_op(ram, st.pc, 0xC325u); /* TRAPA #0x25 */
    sh4_step_one(&st);
    CHECK(st.tra == (0x25u << 2));
    CHECK(st.last_expevt == SH4_EXPEVT_TRAPA);
    sh4_set_sr(&st, SH4_SR_MD);
    st.pending_irq_level = 6u;
    st.pending_irq_event = 0x320u;
    CHECK(sh4_try_take_irq(&st) == 1);
    CHECK(st.last_intevt == 0x320u);

    /* MAC.L, MAC.W, ADDV, SUBV. */
    sh4_set_sr(&st, SH4_SR_MD);
    st.mach = 0u; st.macl = 0u;
    sh4_write32(&st, 0x8C051000u, 3u);
    sh4_write32(&st, 0x8C051010u, 7u);
    st.r[1] = 0x8C051000u; st.r[2] = 0x8C051010u;
    st.pc = 0x8C050100u;
    put_op(ram, st.pc, 0x021Fu); /* MAC.L @R1+, @R2+ */
    sh4_step_one(&st);
    CHECK(st.macl == 21u && st.mach == 0u && st.r[1] == 0x8C051004u && st.r[2] == 0x8C051014u);
    sh4_write16(&st, 0x8C051004u, (uint16_t)-4);
    sh4_write16(&st, 0x8C051014u, 5u);
    put_op(ram, st.pc, 0x421Fu); /* MAC.W @R1+, @R2+ */
    sh4_step_one(&st);
    CHECK(st.macl == 1u && st.mach == 0u);
    st.r[3] = 0x7FFFFFFFu; st.r[4] = 1u;
    put_op(ram, st.pc, 0x334Fu); /* ADDV R4, R3 -> overflow */
    sh4_step_one(&st);
    CHECK((st.sr & SH4_SR_T) != 0u);
    st.r[3] = 0x80000000u; st.r[4] = 1u;
    put_op(ram, st.pc, 0x334Bu); /* SUBV R4, R3 -> overflow */
    sh4_step_one(&st);
    CHECK((st.sr & SH4_SR_T) != 0u);

    /* STC.L/LDC.L (SR, GBR, DBR, SGR), LDTLB, GBR byte RMW ops. */
    st.r[15] = 0x8C052000u;
    st.dbr = 0xDEADBEEFu;
    st.sgr = 0x12345678u;
    st.gbr = 0x8C052100u;
    put_op(ram, st.pc, 0x4FF2u); /* STC.L DBR, @-R15 */
    sh4_step_one(&st);
    st.dbr = 0u;
    put_op(ram, st.pc, 0x4FF6u); /* LDC.L @R15+, DBR */
    sh4_step_one(&st);
    CHECK(st.dbr == 0xDEADBEEFu);
    put_op(ram, st.pc, 0x4F32u); /* STC.L SGR, @-R15 */
    sh4_step_one(&st);
    CHECK(sh4_read32(&st, st.r[15]) == 0x12345678u);
    put_op(ram, st.pc, 0x0038u); /* LDTLB */
    CHECK(sh4_step_one(&st) == SH4_STEP_OK);
    sh4_write8(&st, 0x8C052104u, 0x0Fu);
    st.r[0] = 4u;
    put_op(ram, st.pc, 0xCF30u); /* OR.B #0x30, @(R0, GBR) */
    sh4_step_one(&st);
    CHECK(sh4_read8(&st, 0x8C052104u) == 0x3Fu);
    put_op(ram, st.pc, 0xCD0Fu); /* AND.B #0x0F, @(R0, GBR) */
    sh4_step_one(&st);
    CHECK(sh4_read8(&st, 0x8C052104u) == 0x0Fu);
    put_op(ram, st.pc, 0xCE05u); /* XOR.B #0x05, @(R0, GBR) */
    sh4_step_one(&st);
    CHECK(sh4_read8(&st, 0x8C052104u) == 0x0Au);
    put_op(ram, st.pc, 0xCC01u); /* TST.B #0x01, @(R0, GBR) -> T=1 */
    sh4_step_one(&st);
    CHECK((st.sr & SH4_SR_T) != 0u);

    /* FPRCHG + double-precision FADD/FMUL/FCNVSD/FCNVDS/FSQRT. */
    put_op(ram, st.pc, 0xF7FDu); /* FPRCHG */
    sh4_step_one(&st);
    CHECK((st.fpscr & SH4_FPSCR_PR) != 0u);
    st.fpul = sh4_f32_to_u32(9.0f);
    put_op(ram, st.pc, 0xF0ADu); /* FCNVSD FPUL, DR0 */
    sh4_step_one(&st);
    put_op(ram, st.pc, 0xF06Du); /* FSQRT DR0 -> 3.0 */
    sh4_step_one(&st);
    st.fpul = sh4_f32_to_u32(4.0f);
    put_op(ram, st.pc, 0xF2ADu); /* FCNVSD FPUL, DR2 -> 4.0 */
    sh4_step_one(&st);
    put_op(ram, st.pc, 0xF020u); /* FADD DR2, DR0 -> 7.0 */
    sh4_step_one(&st);
    put_op(ram, st.pc, 0xF022u); /* FMUL DR2, DR0 -> 28.0 */
    sh4_step_one(&st);
    put_op(ram, st.pc, 0xF0BDu); /* FCNVDS DR0, FPUL -> 28.0f */
    sh4_step_one(&st);
    CHECK_NEAR(sh4_u32_to_f32(st.fpul), 28.0f, 1e-5f);

    /* SZ=1 FMOV pair order matches SH-4 hardware (fes_sh4.sv:1635):
     * lower address holds even register (FR[idx], MSW), addr+4 holds odd (FR[idx+1], LSW). */
    union { double d; uint64_t u; } d9;
    d9.d = 9.0;
    sh4_write32(&st, 0x8C052200u, (uint32_t)(d9.u >> 32));
    sh4_write32(&st, 0x8C052204u, (uint32_t)d9.u);
    st.r[1] = 0x8C052200u;
    st.r[2] = 0x8C052210u;
    put_op(ram, st.pc, 0xF3FDu); /* FSCHG -> SZ=1 (PR already 1) */
    sh4_step_one(&st);
    put_op(ram, st.pc, 0xF018u); /* FMOV @R1, DR0 */
    sh4_step_one(&st);
    put_op(ram, st.pc, 0xF0BDu); /* FCNVDS DR0, FPUL -> 9.0f */
    sh4_step_one(&st);
    CHECK_NEAR(sh4_u32_to_f32(st.fpul), 9.0f, 1e-5f);
    put_op(ram, st.pc, 0xF04Du); /* FNEG DR0 -> -9.0 */
    sh4_step_one(&st);
    put_op(ram, st.pc, 0xF20Au); /* FMOV DR0, @R2 */
    sh4_step_one(&st);
    uint64_t got_neg9 = ((uint64_t)sh4_read32(&st, 0x8C052210u) << 32) |
                        (uint64_t)sh4_read32(&st, 0x8C052214u);
    CHECK(got_neg9 == (d9.u ^ 0x8000000000000000ULL));

    /* SZ=1 FMOV @R1+, XD0 must load [addr+0] -> XF0 (X scale) and [addr+4] -> XF1 (Y shear=0). */
    sh4_write32(&st, 0x8C052220u, sh4_f32_to_u32(2.0f)); /* XF0 */
    sh4_write32(&st, 0x8C052224u, sh4_f32_to_u32(0.0f)); /* XF1 */
    st.r[1] = 0x8C052220u;
    put_op(ram, st.pc, 0xF119u); /* FMOV @R1+, XD0 */
    sh4_step_one(&st);
    CHECK_NEAR(sh4_u32_to_f32(st.xf[0]), 2.0f, 1e-5f);
    CHECK_NEAR(sh4_u32_to_f32(st.xf[1]), 0.0f, 1e-5f);
    put_op(ram, st.pc, 0xF7FDu); /* FPRCHG -> PR=0 so FTRV is valid */
    sh4_step_one(&st);
    for (int i = 2; i < 16; ++i) st.xf[i] = 0u;
    st.xf[5] = sh4_f32_to_u32(3.0f);
    st.xf[10] = sh4_f32_to_u32(1.0f);
    st.xf[15] = sh4_f32_to_u32(1.0f);
    st.fr[0] = sh4_f32_to_u32(5.0f);
    st.fr[1] = sh4_f32_to_u32(7.0f);
    st.fr[2] = sh4_f32_to_u32(1.0f);
    st.fr[3] = sh4_f32_to_u32(1.0f);
    put_op(ram, st.pc, 0xF1FDu); /* FTRV XMTRX, FV0 */
    sh4_step_one(&st);
    CHECK_NEAR(sh4_u32_to_f32(st.fr[0]), 10.0f, 1e-5f);
    CHECK_NEAR(sh4_u32_to_f32(st.fr[1]), 21.0f, 1e-5f);

    /* sh4_pref to non-TA destination (QACR0=0x10, addr=0xE1000000 -> 0x11000000) calls sq_flush_cb without pushing to coh->sq_ring. */
    sh4_write32(&st, SH4_MMIO_QACR0, 0x10u);
    sh4_write32(&st, 0xE1000000u, 0x11223344u);
    sh4_pref(&st, 0xE1000000u);
    CHECK(coh->sq_head == 0u);
    CHECK(mb.sq_flush_calls == 1u);
    CHECK(mb.last_sq_dst == 0x11000000u);

    /* sh4_pref to 0x12 TA aperture (QACR0=0x10, addr=0xE2000000 -> 0x12000000) DOES push to coh->sq_ring. */
    sh4_write32(&st, 0xE2000000u, 0x55667788u);
    sh4_pref(&st, 0xE2000000u);
    CHECK(coh->sq_head == 1u);
    CHECK(coh->sq_ring[0].dst_addr == 0x12000000u);
    CHECK(coh->sq_ring[0].words[0] == 0x55667788u);

    /* JIT flushes on CCR.ICI cache_flush_seq bump and compiles single-precision FMOV FRm, FRn. */
    uint64_t sbytes = sh4_jit_scratch_bytes(SH4_RAM_SIZE);
    uint8_t *scratch = (uint8_t *)calloc(1u, (size_t)sbytes);
    uint8_t *jit_buf = (uint8_t *)calloc(1u, 65536u);
    CHECK(scratch != NULL && jit_buf != NULL);
    fes_cosim_session_t sess;
    fes_cosim_init_session(&sess, _fes_appcore_exp_g_sh4_vt.vtable, FES_SLOT_PERF0, 200000000u,
                           scratch, sbytes, NULL, 0u, ram, SH4_RAM_SIZE, NULL, 0u);
    fes_cosim_configure_jit(&sess, jit_buf, jit_buf, 65536u);
    sh4_jit_ctx_t jctx;
    CHECK(sh4_jit_init(&jctx, &sess.ctx, &st, scratch, sbytes) == 0);
    sh4_set_fpscr(&st, SH4_FPSCR_RESET);
    uint32_t out_words[SH4_JIT_MAX_EMIT_WORDS];
    uint32_t fmov_insns = 0u;
    put_op(ram, 0x8C053000u, 0xF21Cu); /* FMOV FR1, FR2 */
    CHECK(sh4_jit_compile_words(&st, 0x8C053000u, out_words, SH4_JIT_MAX_EMIT_WORDS, &fmov_insns) > 0u);
    CHECK(fmov_insns == 1u);
    st.pc = 0x8C053000u;
    CHECK(sh4_jit_lookup_or_compile(&jctx, &st) != NULL);
    uint32_t flushes0 = jctx.cache_flushes;
    sh4_write32(&st, 0xFF00001Cu, 0x0800u); /* CCR.ICI */
    CHECK(sh4_jit_lookup_or_compile(&jctx, &st) != NULL);
    CHECK(jctx.cache_flushes == flushes0 + 1u);
    free(jit_buf);
    free(scratch);
    free(coh);
}

static void test_dc_bios_periph_units(uint8_t *ram) {
    uint8_t *aica_ram = (uint8_t *)calloc(1u, DC_AICA_RAM_SIZE);
    uint8_t *flash = (uint8_t *)calloc(1u, DC_FLASH_SIZE);
    CHECK(aica_ram != NULL && flash != NULL);

    dc_flash_seed_default(flash);
    CHECK(memcmp(flash + 0x1A000u, "00110Dreamcast  ", 16u) == 0);
    CHECK(memcmp(flash + 0x1A0A0u, "00110Dreamcast  ", 16u) == 0);
    CHECK(memcmp(flash + 0x1C000u, "KATANA_FLASH____", 16u) == 0);

    dc_bios_periph_t p;
    dc_periph_init(&p, aica_ram, flash);

    /* AMD/Fujitsu NOR byte program allowed at 0x1C100, blocked in protected 0x1A000..0x1BFFF. */
    CHECK(dc_periph_write(&p, 0u, DC_FLASH_BASE + 0x555u, 0xAAu, 1u) == 1);
    CHECK(dc_periph_write(&p, 0u, DC_FLASH_BASE + 0x2AAu, 0x55u, 1u) == 1);
    CHECK(dc_periph_write(&p, 0u, DC_FLASH_BASE + 0x555u, 0xA0u, 1u) == 1);
    CHECK(dc_periph_write(&p, 0u, DC_FLASH_BASE + 0x1C100u, 0x5Au, 1u) == 1);
    uint32_t fv = 0u;
    CHECK(dc_periph_read(&p, 0u, DC_FLASH_BASE + 0x1C100u, 1u, &fv) == 1 && fv == 0x5Au);

    CHECK(dc_periph_write(&p, 0u, DC_FLASH_BASE + 0x555u, 0xAAu, 1u) == 1);
    CHECK(dc_periph_write(&p, 0u, DC_FLASH_BASE + 0x2AAu, 0x55u, 1u) == 1);
    CHECK(dc_periph_write(&p, 0u, DC_FLASH_BASE + 0x555u, 0xA0u, 1u) == 1);
    CHECK(dc_periph_write(&p, 0u, DC_FLASH_BASE + 0x1A000u, 0x00u, 1u) == 1);
    CHECK(dc_periph_read(&p, 0u, DC_FLASH_BASE + 0x1A000u, 1u, &fv) == 1 && fv == '0');

    /* G1RESET -> G1ROMSTATUS == 3. */
    CHECK(dc_periph_write(&p, 0u, 0x005F74E4u, 0x001FFFFFu, 4u) == 1);
    CHECK(dc_periph_read(&p, 0u, 0x005F74ECu, 4u, &fv) == 1 && fv == 3u);

    /* GD-ROM PACKET TEST UNIT READY returns no_disc / not_ready (sense=2, asc=0x3A) + IRQ. */
    CHECK(dc_periph_write(&p, 10u, 0x005F709Cu, 0xA0u, 1u) == 1);
    dc_periph_tick(&p, 100u, 0u);
    for (int i = 0; i < 6; ++i) {
        CHECK(dc_periph_write(&p, 100u, 0x005F7080u, 0u, 2u) == 1);
    }
    CHECK((dc_periph_ext_irq_level(&p) & 1u) != 0u);
    CHECK(p.gdrom.sense == 2u && p.gdrom.asc == 0x3Au);

    /* Acknowledge IRQ via primary status read. */
    CHECK(dc_periph_read(&p, 100u, 0x005F709Cu, 1u, &fv) == 1);
    CHECK((dc_periph_ext_irq_level(&p) & 1u) == 0u);

    /* OfflineModem self-test transitions to idle with TX empty (0x08). */
    CHECK(dc_periph_write(&p, 10u, 0x00600480u, 0u, 1u) == 1);
    CHECK(dc_periph_write(&p, 20u, 0x00600480u, 0x80u, 1u) == 1);
    dc_periph_tick(&p, 100000u, 0u);
    CHECK(dc_periph_read(&p, 100000u, 0x00600478u, 1u, &fv) == 1 && fv == 0x08u);

    /* AICA ARM7 executes NOP/write loop from Wave RAM when reset pin cleared. */
    uint32_t arm_prog[2] = { 0xE5801000u, 0xEAFFFFFEu }; /* STR R1, [R0]; B . */
    memcpy(aica_ram, arm_prog, sizeof(arm_prog));
    CHECK(dc_periph_write(&p, 0u, 0x00702C00u, 0u, 4u) == 1);
    dc_periph_tick(&p, 100000u, 1u);
    CHECK(p.aica.arm.enabled == 1u && p.aica.arm.fault == 0u);

    /* Full 29-word SEGA-licensed Maple DEVINFO response. */
    uint32_t desc[3] = { 0x80000000u, 0x00020100u, 0x00002001u };
    memcpy(ram + 0x20000u, desc, sizeof(desc));
    dc_maple_handle_dma(&p, ram, SH4_RAM_SIZE, 0x00020000u, 1u, 0u, 128u, 128u, 0u, 0u);
    CHECK(p.maple_devinfo_count == 1u);
    CHECK(memcmp(ram + 0x20100u + 20u + 32u, "Produced By or Under License From SEGA ENTERPRISES,LTD.", 55u) == 0);

    free(flash);
    free(aica_ram);
}

/* Lightweight host mock of SH7091 + Holly root/display/PVR for real dc_boot.bin trace. */
typedef struct bios_host {
    dc_bios_periph_t periph;
    sh4_state_t *st;
    uint8_t *ram;
    uint32_t gpio_pctra, gpio_pdtra, bsc_rfcr, bsc_rtcnt;
    uint32_t tmu_tstr, tmu_tcor[3], tmu_tcnt[3], tmu_tcr[3];
    uint32_t intc_ipra, intc_iprb, intc_iprc;
    uint32_t istnrm, isterr;
    uint32_t iml2nrm, iml2ext, iml2err;
    uint32_t iml4nrm, iml4ext, iml4err;
    uint32_t iml6nrm, iml6ext, iml6err;
    uint32_t mdstar, mden, mdst;
    uint32_t c2dstat, c2dlen, c2dst;
    uint32_t sar2, dmatcr2, chcr2, dmaor;
    int ta_active_list;
    int ta_rem_64b;
    uint32_t fb_r_ctrl, fb_r_size, fb_r_sof1, fb_r_sof2, spg_ctl, spg_load;
    uint32_t startrender_count;
    uint32_t ta_list_init_count;
    uint32_t ta_sq_bursts;
    uint32_t render_countdown;
    uint32_t vblank_line;
    uint32_t vblank_field;
    uint32_t vblank_count;
    uint32_t scif_log_count;
    uint32_t last_pc;
    uint64_t cur_cycles;
} bios_host_t;

static void bios_host_sq_flush(void *user, uint32_t dst_addr, const uint32_t words[8]);
static uint32_t rd32_le(const uint8_t *p) {
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) | ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}

static void bios_host_update_irq(bios_host_t *h, sh4_state_t *st) {
    uint32_t ext = dc_periph_ext_irq_level(&h->periph);
    int p6 = ((h->istnrm & h->iml6nrm) || (ext & h->iml6ext) || (h->isterr & h->iml6err));
    int p4 = ((h->istnrm & h->iml4nrm) || (ext & h->iml4ext) || (h->isterr & h->iml4err));
    int p2 = ((h->istnrm & h->iml2nrm) || (ext & h->iml2ext) || (h->isterr & h->iml2err));
    uint32_t tmu_irq_lvl = 0u, tmu_irq_evt = 0u;
    if ((h->tmu_tcr[0] & 0x120u) == 0x120u) {
        uint32_t l = (h->intc_ipra >> 12) & 0xFu;
        if (l > tmu_irq_lvl) { tmu_irq_lvl = l; tmu_irq_evt = 0x400u; }
    }
    if ((h->tmu_tcr[1] & 0x120u) == 0x120u) {
        uint32_t l = (h->intc_ipra >> 8) & 0xFu;
        if (l > tmu_irq_lvl) { tmu_irq_lvl = l; tmu_irq_evt = 0x420u; }
    }
    if ((h->tmu_tcr[2] & 0x120u) == 0x120u) {
        uint32_t l = (h->intc_ipra >> 4) & 0xFu;
        if (l > tmu_irq_lvl) { tmu_irq_lvl = l; tmu_irq_evt = 0x440u; }
    }
    uint32_t hlvl = 0u, hevt = 0u;
    if (p6)      { hlvl = 6u; hevt = 0x320u; }
    else if (p4) { hlvl = 4u; hevt = 0x360u; }
    else if (p2) { hlvl = 2u; hevt = 0x3A0u; }
    if (tmu_irq_lvl > hlvl) { st->pending_irq_level = tmu_irq_lvl; st->pending_irq_event = tmu_irq_evt; }
    else                    { st->pending_irq_level = hlvl;        st->pending_irq_event = hevt; }
}

static uint32_t bios_host_read(void *user, uint32_t phys, uint32_t size) {
    bios_host_t *h = (bios_host_t *)user;
    uint32_t p29 = phys & 0x1FFFFFFFu;
    uint32_t val = 0u;
    int hit = dc_periph_read(&h->periph, h->cur_cycles, p29, size, &val);
    if (!hit) {
    switch (p29) {
    case 0x005F689Cu: val = 0x0000000Bu; break; /* SBREV */
    case 0x005F6900u: {
        uint32_t ext = dc_periph_ext_irq_level(&h->periph);
        val = (h->isterr ? (1u << 31) : 0u) | (ext ? (1u << 30) : 0u) | (h->istnrm & 0x3FFFFFu);
        break;
    }
    case 0x005F6904u: val = dc_periph_ext_irq_level(&h->periph); break;
    case 0x005F6908u: val = h->isterr; break;
    case 0x005F6910u: val = h->iml2nrm; break;
    case 0x005F6914u: val = h->iml2ext; break;
    case 0x005F6918u: val = h->iml2err; break;
    case 0x005F6920u: val = h->iml4nrm; break;
    case 0x005F6924u: val = h->iml4ext; break;
    case 0x005F6928u: val = h->iml4err; break;
    case 0x005F6930u: val = h->iml6nrm; break;
    case 0x005F6934u: val = h->iml6ext; break;
    case 0x005F6938u: val = h->iml6err; break;
    case 0x005F6C04u: val = h->mdstar; break;
    case 0x005F6C14u: val = h->mden; break;
    case 0x005F6C18u: val = h->mdst; break;
    case 0x005F6800u: val = h->c2dstat; break;
    case 0x005F6804u: val = h->c2dlen; break;
    case 0x005F6808u: val = h->c2dst; break;
    case 0x1FA00020u: val = h->sar2; break;
    case 0x1FA00028u: val = h->dmatcr2; break;
    case 0x1FA0002Cu: val = h->chcr2; break;
    case 0x1FA00040u: val = h->dmaor; break;
    case 0x005F8000u: val = 0x17FD11DBu; break; /* PVR_ID */
    case 0x005F8004u: val = 0x00000011u; break; /* PVR_REV */
    case 0x005F8044u: val = h->fb_r_ctrl; break;
    case 0x005F8050u: val = h->fb_r_sof1; break;
    case 0x005F8054u: val = h->fb_r_sof2; break;
    case 0x005F805Cu: val = h->fb_r_size; break;
    case 0x005F80D0u: val = h->spg_ctl; break;
    case 0x005F80D8u: val = h->spg_load; break;
    case 0x005F810Cu: { /* SPG_STATUS */
        uint32_t vb = (h->vblank_line >= 240u) ? (1u << 13) : 0u;
        val = vb | ((h->vblank_field & 1u) << 10) | (h->vblank_line & 0x3FFu);
        break;
    }
    case 0x1F800020u: val = (h->bsc_rtcnt++ & 0xFFu); break; /* BSC RTCNT */
    case 0x1F800028u: val = (h->bsc_rfcr++ & 0x3FFu); break; /* BSC RFCR */
    case 0x1F80002Cu: val = h->gpio_pctra; break;
    case 0x1F800030u: {
        uint32_t oe = (h->gpio_pctra & 1u) | ((h->gpio_pctra >> 1) & 2u);
        uint32_t low = (oe & ~h->gpio_pdtra & 3u) != 0u;
        val = low ? 0xFFFCu : 0xFFFFu; /* VA0 A0/A1 tie + composite cable strap */
        break;
    }
    case 0x1FD00004u: val = h->intc_ipra; break;
    case 0x1FD00008u: val = h->intc_iprb; break;
    case 0x1FD0000Cu: val = h->intc_iprc; break;
    case 0x1FD80004u: val = h->tmu_tstr; break;
    case 0x1FD8000Cu: val = h->tmu_tcnt[0]; break;
    case 0x1FD80018u: val = h->tmu_tcnt[1]; break;
    case 0x1FD80024u: val = h->tmu_tcnt[2]; break;
    case 0x1FD80010u: val = h->tmu_tcr[0]; break;
    case 0x1FD8001Cu: val = h->tmu_tcr[1]; break;
    case 0x1FD80028u: val = h->tmu_tcr[2]; break;
    case 0x1FE80010u: val = 0x0060u; break;
    default:
        val = 0u;
        break;
    }
    }
    return val;
}

static void bios_host_write(void *user, uint32_t phys, uint32_t val, uint32_t size) {
    bios_host_t *h = (bios_host_t *)user;
    uint32_t p29 = phys & 0x1FFFFFFFu;
    if (dc_periph_write(&h->periph, h->cur_cycles, p29, val, size)) {
        if (h->st) bios_host_update_irq(h, h->st);
        return;
    }
    switch (p29) {
    case 0x005F6900u: h->istnrm &= ~val; if (h->st) bios_host_update_irq(h, h->st); break;
    case 0x005F6908u: h->isterr &= ~val; if (h->st) bios_host_update_irq(h, h->st); break;
    case 0x005F6910u: h->iml2nrm = val; if (h->st) bios_host_update_irq(h, h->st); break;
    case 0x005F6914u: h->iml2ext = val; if (h->st) bios_host_update_irq(h, h->st); break;
    case 0x005F6918u: h->iml2err = val; if (h->st) bios_host_update_irq(h, h->st); break;
    case 0x005F6920u: h->iml4nrm = val; if (h->st) bios_host_update_irq(h, h->st); break;
    case 0x005F6924u: h->iml4ext = val; if (h->st) bios_host_update_irq(h, h->st); break;
    case 0x005F6928u: h->iml4err = val; if (h->st) bios_host_update_irq(h, h->st); break;
    case 0x005F6930u: h->iml6nrm = val; if (h->st) bios_host_update_irq(h, h->st); break;
    case 0x005F6934u: h->iml6ext = val; if (h->st) bios_host_update_irq(h, h->st); break;
    case 0x005F6938u: h->iml6err = val; if (h->st) bios_host_update_irq(h, h->st); break;
    case 0x005F6C04u: h->mdstar = val; break;
    case 0x005F6C14u: h->mden = val; break;
    case 0x005F6C18u:
        if (val & 1u) {
            dc_maple_handle_dma(&h->periph, h->ram, SH4_RAM_SIZE, h->mdstar, h->mden, 0u, 128u, 128u, 0u, 0u);
            h->istnrm |= (1u << 12); /* MAPLE_DMA */
            if (h->st) bios_host_update_irq(h, h->st);
        }
        h->mdst = 0u;
        break;
    case 0x005F6800u: h->c2dstat = val; break;
    case 0x005F6804u: h->c2dlen = val; break;
    case 0x005F6808u:
        if (val & 1u) {
            uint32_t src = h->sar2 & 0x00FFFFE0u;
            uint32_t len = h->c2dlen & 0x00FFFFE0u;
            for (uint32_t pos = 0u; pos < len && (src + pos + 32u) <= SH4_RAM_SIZE; pos += 32u) {
                uint32_t pkt[8];
                for (int w = 0; w < 8; ++w) {
                    pkt[w] = rd32_le(h->ram + src + pos + (uint32_t)w * 4u);
                }
                bios_host_sq_flush(h, h->c2dstat + pos, pkt);
            }
            h->sar2 += len;
            h->dmatcr2 = 0u;
            h->chcr2 |= 2u;
            h->c2dlen = 0u;
            h->istnrm |= (1u << 19); /* PVR_DMA */
            if (h->st) bios_host_update_irq(h, h->st);
        }
        h->c2dst = 0u;
        break;
    case 0x1FA00020u: h->sar2 = val; break;
    case 0x1FA00028u: h->dmatcr2 = val; break;
    case 0x1FA0002Cu: h->chcr2 = val; break;
    case 0x1FA00040u: h->dmaor = val; break;
    case 0x005F8014u:
        h->startrender_count += 1u;
        h->render_countdown = 200u;
        break;
    case 0x005F8044u: h->fb_r_ctrl = val; break;
    case 0x005F8050u: h->fb_r_sof1 = val; break;
    case 0x005F8054u: h->fb_r_sof2 = val; break;
    case 0x005F805Cu: h->fb_r_size = val; break;
    case 0x005F80D0u: h->spg_ctl = val; break;
    case 0x005F80D8u: h->spg_load = val; break;
    case 0x005F8144u:
        h->ta_list_init_count += 1u;
        h->ta_active_list = -1;
        h->ta_rem_64b = 0;
        break;
    case 0x1F800020u: h->bsc_rtcnt = val & 0xFFu; break;
    case 0x1F800028u: h->bsc_rfcr = val & 0x3FFu; break;
    case 0x1F80002Cu: h->gpio_pctra = val; break;
    case 0x1F800030u: h->gpio_pdtra = val; break;
    case 0x1FD00004u: h->intc_ipra = val; break;
    case 0x1FD00008u: h->intc_iprb = val; break;
    case 0x1FD0000Cu: h->intc_iprc = val; break;
    case 0x1FD80004u: h->tmu_tstr = val; break;
    case 0x1FD80008u: h->tmu_tcor[0] = val; break;
    case 0x1FD8000Cu: h->tmu_tcnt[0] = val; break;
    case 0x1FD80010u: h->tmu_tcr[0] = val; break;
    case 0x1FD80014u: h->tmu_tcor[1] = val; break;
    case 0x1FD80018u: h->tmu_tcnt[1] = val; break;
    case 0x1FD8001Cu: h->tmu_tcr[1] = val; break;
    case 0x1FD80020u: h->tmu_tcor[2] = val; break;
    case 0x1FD80024u: h->tmu_tcnt[2] = val; break;
    case 0x1FD80028u: h->tmu_tcr[2] = val; break;
    case 0x1FE8000Cu: h->scif_log_count += 1u; break;
    default: break;
    }
}

static void bios_host_sq_flush(void *user, uint32_t dst_addr, const uint32_t words[8]) {
    bios_host_t *h = (bios_host_t *)user;
    uint32_t area = (dst_addr >> 24) & 0x1Fu;
    if (area != 0x10u && area != 0x12u) {
        return;
    }
    h->ta_sq_bursts += 1u;
    if (h->ta_rem_64b > 0) {
        h->ta_rem_64b = 0;
        return;
    }
    uint32_t pcw = words[0];
    uint32_t ptype = (pcw >> 29) & 7u;
    if (ptype == 4u || ptype == 5u) {
        h->ta_active_list = (int)((pcw >> 24) & 7u);
        int is_mod = (h->ta_active_list == 1 || h->ta_active_list == 3);
        int col_type = (int)((pcw >> 4) & 3u);
        int two_vol = (pcw & (1u << 6)) != 0u;
        int offset = (pcw & (1u << 2)) != 0u;
        if (!is_mod && ptype == 4u && two_vol && (col_type == 2 || (col_type == 3 && offset))) {
            h->ta_rem_64b = 1;
        }
        return;
    }
    if (ptype == 7u && h->ta_active_list >= 0) {
        return;
    }
    if (ptype == 0u) {
        int lst = h->ta_active_list;
        uint32_t bit = 0u;
        if (lst == 0)      bit = (1u << 7);  /* OPAQUEDONE */
        else if (lst == 1) bit = (1u << 8);  /* OPAQUEMODDONE */
        else if (lst == 2) bit = (1u << 9);  /* TRANSDONE */
        else if (lst == 3) bit = (1u << 10); /* TRANSMODDONE */
        else if (lst == 4) bit = (1u << 21); /* PUNCHTHROUGHDONE */
        if (bit != 0u) {
            h->istnrm |= bit;
            if (h->st) bios_host_update_irq(h, h->st);
        }
        h->ta_active_list = -1;
    }
}

static void test_real_dc_bios_boot(uint8_t *ram) {
    const char *bios_path = getenv("DC_BIOS_PATH");
    if (!bios_path || bios_path[0] == '\0') {
        printf("test_real_dc_bios_boot: skipped (DC_BIOS_PATH unset)\n");
        return;
    }
    FILE *f = fopen(bios_path, "rb");
    CHECK(f != NULL);
    uint8_t *bios = (uint8_t *)calloc(1u, SH4_BIOS_SIZE);
    uint8_t *aica_ram = (uint8_t *)calloc(1u, DC_AICA_RAM_SIZE);
    uint8_t *flash = (uint8_t *)calloc(1u, DC_FLASH_SIZE);
    CHECK(bios != NULL && aica_ram != NULL && flash != NULL);
    size_t nread = fread(bios, 1u, SH4_BIOS_SIZE, f);
    fclose(f);
    CHECK(nread == SH4_BIOS_SIZE);
    CHECK(dc_is_bios_header(bios, 4096u, SH4_BIOS_SIZE) == 1);
    CHECK(dc_is_bios_header(bios, 0x7B0u, SH4_BIOS_SIZE) == 0);
    CHECK(dc_is_bios_header(bios, 4096u, SH4_BIOS_SIZE - 1u) == 0);
    CHECK(dc_is_bios_header((const uint8_t *)"\x7f" "ELF", 4u, SH4_BIOS_SIZE) == 0);
    {
        uint8_t fake_hdr[4096];
        memset(fake_hdr, 0, sizeof(fake_hdr));
        memcpy(fake_hdr, "\x7f" "ELF", 4u);
        CHECK(dc_is_bios_header(fake_hdr, sizeof(fake_hdr), SH4_BIOS_SIZE) == 0);
    }
    CHECK(dc_is_bios_image(bios, SH4_BIOS_SIZE) == 1);
    dc_flash_seed_default(flash);

    bios_host_t *h = (bios_host_t *)calloc(1u, sizeof(*h));
    CHECK(h != NULL);
    h->ram = ram;
    h->ta_active_list = -1;
    dc_periph_init(&h->periph, aica_ram, flash);

    sh4_state_t st;
    memset(&st, 0, sizeof(st));
    h->st = &st;
    st.ram = ram;
    st.ram_size = SH4_RAM_SIZE;
    st.bios = bios;
    st.bios_size = SH4_BIOS_SIZE;
    st.read_cb = bios_host_read;
    st.write_cb = bios_host_write;
    st.sq_flush_cb = bios_host_sq_flush;
    st.bus_user = h;
    sh4_reset(&st);

    uint64_t sbytes = sh4_jit_scratch_bytes(SH4_RAM_SIZE);
    uint8_t *jit_scratch = (uint8_t *)calloc(1u, (size_t)sbytes);
    uint8_t *jit_buf = (uint8_t *)calloc(1u, 4u * 1024u * 1024u);
    CHECK(jit_scratch != NULL && jit_buf != NULL);
    fes_host_api_v1_t host_api;
    memset(&host_api, 0, sizeof(host_api));
    fes_routine_ctx_t actx;
    memset(&actx, 0, sizeof(actx));
    actx.host = &host_api;
    actx.jit_rw = jit_buf;
    actx.jit_rx = jit_buf;
    actx.jit_bytes = 4u * 1024u * 1024u;
    sh4_jit_ctx_t bjctx;
    CHECK(sh4_jit_init(&bjctx, &actx, &st, jit_scratch, sbytes) == 0);

    const uint64_t max_steps = 120000000ULL;
    uint64_t step = 0u;
    uint64_t next_jit_check = 0u;
    int rc = SH4_STEP_OK;
    for (; step < max_steps; ++step) {
        h->last_pc = st.pc;
        h->cur_cycles = st.cycles;
        if ((step & 0xFFFu) == 0u) {
            dc_periph_tick(&h->periph, st.cycles, 4u);
            for (int ti = 0; ti < 3; ++ti) {
                if (h->tmu_tstr & (1u << ti)) {
                    uint32_t dec = 256u;
                    if (h->tmu_tcnt[ti] < dec) {
                        h->tmu_tcnt[ti] = h->tmu_tcor[ti];
                        h->tmu_tcr[ti] |= 0x100u; /* UNF */
                    } else {
                        h->tmu_tcnt[ti] -= dec;
                    }
                }
            }
            h->vblank_line += 1u;
            if (h->vblank_line == 240u) {
                h->istnrm |= (1u << 3); /* VBLANK_IN */
            }
            if (h->vblank_line >= 263u) {
                h->vblank_line = 0u;
                h->vblank_field ^= 1u;
                h->vblank_count += 1u;
                h->istnrm |= (1u << 4); /* VBLANK_OUT */
            }
            if (h->render_countdown > 0u) {
                if (h->render_countdown <= 4096u) {
                    h->render_countdown = 0u;
                    h->istnrm |= 0x7u; /* RENDERDONE_TSP | ISP | VIDEO */
                } else {
                    h->render_countdown -= 4096u;
                }
            }
            bios_host_update_irq(h, &st);
        }
        if (step >= next_jit_check && !st.in_delay_slot && !st.sleeping) {
            sh4_jit_entry_t *ent = sh4_jit_lookup_or_compile(&bjctx, &st);
            if (ent) {
                next_jit_check = step + ent->insn_count;
            }
        }
        rc = sh4_step_one(&st);
        if (rc == SH4_STEP_SLEEP) {
            st.cycles += 64u;
            continue;
        }
        if (rc == SH4_STEP_UNHANDLED) {
            fprintf(stderr, "REAL BIOS UNHANDLED OPCODE: pc=0x%08x op=0x%04x step=%llu\n",
                    st.unhandled_pc, st.unhandled_opcode, (unsigned long long)step);
            break;
        }
        if (rc != SH4_STEP_OK) {
            break;
        }
        if (h->startrender_count >= 5u) {
            break;
        }
    }
    printf("real dc_boot.bin trace: steps=%llu pc=0x%08x rc=%d g1_reset=%u gd_pkts=%u "
           "modem=%u modem_stage=%u aica_en=%u aica_fault=%u maple_info=%u ta_init=%u ta_sq=%u "
           "startrender=%u fb_r_ctrl=0x%08x fb_r_size=0x%08x sof1=0x%08x sof2=0x%08x vbl=%u "
           "jit_compiled=%u jit_smc=%u\n",
           (unsigned long long)step, st.pc, rc,
           h->periph.gdrom.g1_reset_seen, h->periph.gdrom.pkt_cmds,
           h->periph.modem.accessed, h->periph.modem.stage,
           h->periph.aica.arm.enabled, h->periph.aica.arm.fault,
           h->periph.maple_devinfo_count, h->ta_list_init_count, h->ta_sq_bursts,
           h->startrender_count, h->fb_r_ctrl, h->fb_r_size, h->fb_r_sof1, h->fb_r_sof2, h->vblank_count,
           bjctx.blocks_compiled, bjctx.smc_invalidations);
    CHECK(rc != SH4_STEP_UNHANDLED);
    CHECK(h->periph.aica.arm.fault == 0u);
    CHECK(h->periph.gdrom.g1_reset_seen >= 1u);
    CHECK(h->periph.gdrom.pkt_cmds >= 1u);
    CHECK(h->periph.maple_devinfo_count >= 1u);
    CHECK(h->ta_sq_bursts >= 2000u);
    CHECK(h->startrender_count >= 5u);
    CHECK((h->fb_r_ctrl & 1u) != 0u);
    CHECK(bjctx.smc_invalidations < 2000u);

    free(jit_buf);
    free(jit_scratch);
    free(h);
    free(flash);
    free(aica_ram);
    free(bios);
}

int main(void) {
    uint8_t *ram = (uint8_t *)calloc(1u, SH4_RAM_SIZE);
    CHECK(ram != NULL);

    test_integer_and_delay_slots(ram);
    test_irq_bank_and_rte(ram);
    test_fpu_and_vector_ops(ram);
    test_sq_coherent_ring(ram);
    test_a64_jit_encoder_and_cache(ram);
    test_appcore_cosim_lifecycle(ram);
    test_kos_isa_ocram_p4_and_double_fpu(ram);
    test_dc_bios_periph_units(ram);
    test_real_dc_bios_boot(ram);

    free(ram);
    printf("sh4_appcore: PASS\n");
    return 0;
}
