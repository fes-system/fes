/* SPDX-License-Identifier: GPL-3.0-or-later */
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

    /* Writing into the same 4 KiB RAM page marks it dirty and invalidates the block. */
    sh4_write16(&st, start_pc, 0xE109u);
    sh4_jit_invalidate_dirty(&jctx);
    CHECK(jctx.smc_invalidations == 1u);
    CHECK(ent->jit_bytes == 0u);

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

    /* SZ=1 FMOV little-endian double load/store must agree with PR=1 DR arithmetic & FNEG. */
    union { double d; uint64_t u; } d9;
    d9.d = 9.0;
    sh4_write32(&st, 0x8C052200u, (uint32_t)d9.u);
    sh4_write32(&st, 0x8C052204u, (uint32_t)(d9.u >> 32));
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
    uint64_t got_neg9 = (uint64_t)sh4_read32(&st, 0x8C052210u) |
                        ((uint64_t)sh4_read32(&st, 0x8C052214u) << 32);
    CHECK(got_neg9 == (d9.u ^ 0x8000000000000000ULL));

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

    free(ram);
    printf("sh4_appcore: PASS\n");
    return 0;
}
