/* SPDX-License-Identifier: GPL-3.0-or-later */
/*
 * fes.appcore-bench: DE25 hybrid reference & Tier B latency benchmark core.
 *
 * Exercises all three DE25 App Core slots simultaneously:
 *   - perf1 (exclusive, scanout_role="presenter"): custom 1280x720 BGRX8888 dashboard
 *   - perf0 (exclusive, jit_exec_slots=["perf0"]): opt-in W^X JIT check +
 *     1024-round Tier B coherent arena XOR & doorbell LDAXR+WFE latency benchmark
 *   - eff0  (pipeline: usb_input, audio_fifo, custom:bench_io_step): cooperative heartbeat
 */
#include "fes_appcore.h"

#include <stdint.h>

#define BENCH_ROUNDS 1024u

#define MMIO_MAGIC      0
#define MMIO_VERSION    1
#define MMIO_CYC_LO     2
#define MMIO_CYC_HI     3

#define MMIO_COH_CMD          16
#define MMIO_COH_STATUS       17
#define MMIO_COH_OFFSET       18
#define MMIO_COH_DELAY_CYCLES 19
#define MMIO_COH_ARG          20

#define BENCH_STATE_OFFSET 0x500u
#define BENCH_STATE_MAGIC  0x41424348u /* "ABCH" */

#define BENCH_STATUS_IDLE 0u
#define BENCH_STATUS_RUN  1u
#define BENCH_STATUS_PASS 2u
#define BENCH_STATUS_FAIL 3u

typedef struct bench_state {
    uint32_t magic;
    uint32_t seq;
    uint32_t status;
    uint32_t rounds_done;
    uint32_t coh_xor_ok;
    uint32_t jit_ok;
    uint32_t eff0_steps;
    uint32_t err_code;
    uint64_t min_ns;
    uint64_t p50_ns;
    uint64_t p99_ns;
    uint64_t max_ns;
    uint64_t total_rounds;
    uint32_t pres_frames;
    uint32_t _pad;
} bench_state_t;

static inline uint64_t bench_now_ticks(const fes_routine_ctx_t *ctx) {
#if defined(__aarch64__)
    uint64_t v;
    __asm__ volatile("isb; mrs %0, cntvct_el0" : "=r"(v) :: "memory");
    (void)ctx;
    return v;
#else
    if (ctx && ctx->mmio_core) {
        uint64_t lo = (uint64_t)ctx->mmio_core[MMIO_CYC_LO];
        uint64_t hi = (uint64_t)ctx->mmio_core[MMIO_CYC_HI];
        return (hi << 32) | lo;
    }
    return 0u;
#endif
}

static inline uint64_t bench_ticks_to_ns(uint64_t ticks, uint64_t freq_hz) {
    if (freq_hz == 0u) {
        return ticks;
    }
    return (ticks / freq_hz) * 1000000000ULL +
           ((ticks % freq_hz) * 1000000000ULL) / freq_hz;
}

static bench_state_t *bench_shared_state(fes_routine_ctx_t *ctx) {
    if (!ctx || !ctx->shared_mem ||
        ctx->shared_bytes < (uint64_t)BENCH_STATE_OFFSET + sizeof(bench_state_t)) {
        return 0;
    }
    return (bench_state_t *)((uint8_t *)ctx->shared_mem + BENCH_STATE_OFFSET);
}

static char *append_str(char *p, const char *s) {
    while (*s) {
        *p++ = *s++;
    }
    return p;
}

static char *append_u64(char *p, uint64_t v) {
    char tmp[24];
    int n = 0;
    if (v == 0u) {
        *p++ = '0';
        return p;
    }
    while (v > 0u) {
        tmp[n++] = (char)('0' + (v % 10u));
        v /= 10u;
    }
    while (n > 0) {
        *p++ = tmp[--n];
    }
    return p;
}

static void bench_log(const fes_routine_ctx_t *ctx, const char *msg, uint32_t len) {
    if (ctx && ctx->host && ctx->host->log_utf8) {
        ctx->host->log_utf8(msg, len);
    }
}

static void sort_u64(uint64_t *arr, uint32_t n) {
    uint32_t gap = n / 2u;
    while (gap > 0u) {
        for (uint32_t i = gap; i < n; ++i) {
            uint64_t temp = arr[i];
            uint32_t j = i;
            while (j >= gap && arr[j - gap] > temp) {
                arr[j] = arr[j - gap];
                j -= gap;
            }
            arr[j] = temp;
        }
        gap /= 2u;
    }
}

static uint32_t bench_check_jit(fes_routine_ctx_t *ctx) {
#if defined(__aarch64__)
    if (!ctx || !ctx->jit_rw || !ctx->jit_rx || ctx->jit_bytes < 16u) {
        return 0u;
    }
    /* mov w0, #0x42; ret */
    volatile uint32_t *rw = (volatile uint32_t *)ctx->jit_rw;
    rw[0] = 0x52800840u;
    rw[1] = 0xd65f03c0u;
    fes_jit_publish_range(ctx, 0u, 16u);
    typedef uint32_t (*jit_fn_t)(void);
    jit_fn_t fn = (jit_fn_t)(uintptr_t)ctx->jit_rx;
    return (fn() == 0x42u) ? 1u : 0u;
#else
    (void)ctx;
    return 1u;
#endif
}

static int bench_coherent_init(fes_routine_ctx_t *ctx) {
    bench_state_t *st = bench_shared_state(ctx);
    if (!st) {
        return -1;
    }
    if (st->magic != BENCH_STATE_MAGIC) {
        st->magic = BENCH_STATE_MAGIC;
        st->seq = 0u;
        st->status = BENCH_STATUS_IDLE;
        st->rounds_done = 0u;
        st->coh_xor_ok = 0u;
        st->jit_ok = 0u;
        st->eff0_steps = 0u;
        st->err_code = 0u;
        st->min_ns = 0u;
        st->p50_ns = 0u;
        st->p99_ns = 0u;
        st->max_ns = 0u;
        st->total_rounds = BENCH_ROUNDS;
        st->pres_frames = 0u;
    }
    return 0;
}

static uint32_t bench_wait_change32_bounded(fes_routine_ctx_t *ctx,
                                            const volatile uint32_t *word,
                                            uint32_t expected_old,
                                            uint64_t t0,
                                            uint64_t timeout_ticks,
                                            int *timed_out,
                                            uint32_t *coh_status_out) {
#if defined(__aarch64__)
    uint32_t cur;
    __asm__ volatile("sevl" ::: "memory");
    for (;;) {
        __asm__ volatile("wfe" ::: "memory");
        if (ctx->stop_req && __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) != 0u) {
            __asm__ volatile("clrex" ::: "memory");
            return expected_old;
        }
        __asm__ volatile("ldaxr %w0, [%1]" : "=&r"(cur) : "r"(word) : "memory");
        if (cur != expected_old) {
            __asm__ volatile("clrex" ::: "memory");
            return cur;
        }
        uint32_t status = ctx->mmio_core[MMIO_COH_STATUS];
        if ((status & 4u) != 0u || (bench_now_ticks(ctx) - t0) > timeout_ticks) {
            __asm__ volatile("clrex" ::: "memory");
            if (coh_status_out) *coh_status_out = status;
            if (timed_out) *timed_out = 1;
            return expected_old;
        }
    }
#else
    (void)t0;
    (void)timeout_ticks;
    (void)timed_out;
    (void)coh_status_out;
    return fes_coherent_wait_change32(word, expected_old, ctx->stop_req);
#endif
}

static void bench_coherent_run(fes_routine_ctx_t *ctx) {
    bench_state_t *st = bench_shared_state(ctx);
    if (!st) {
        return;
    }
    if (!ctx->mmio_core || !ctx->coherent_mem || ctx->coherent_bytes < 256u) {
        st->err_code = 1u;
        __atomic_store_n(&st->status, BENCH_STATUS_FAIL, __ATOMIC_RELEASE);
        bench_log(ctx, "APPCORE_BENCH FAIL err=missing_mmio_or_coherent", 47u);
        return;
    }
    if (ctx->mmio_core[MMIO_MAGIC] != 0x46415031u || ctx->mmio_core[MMIO_VERSION] != 1u) {
        st->err_code = 2u;
        __atomic_store_n(&st->status, BENCH_STATUS_FAIL, __ATOMIC_RELEASE);
        bench_log(ctx, "APPCORE_BENCH FAIL err=bad_mmio_magic", 37u);
        return;
    }

    uint32_t jit_ok = bench_check_jit(ctx);
    st->jit_ok = jit_ok;
    __atomic_store_n(&st->status, BENCH_STATUS_RUN, __ATOMIC_RELEASE);

    /* Use scratch_mem for latency sample array when large enough; otherwise stack/static. */
    static uint64_t s_samples[BENCH_ROUNDS];
    uint64_t *samples = s_samples;
    if (ctx->scratch_mem && ctx->scratch_bytes >= (uint64_t)BENCH_ROUNDS * sizeof(uint64_t)) {
        samples = (uint64_t *)ctx->scratch_mem;
    }

    volatile uint32_t *coh = (volatile uint32_t *)ctx->coherent_mem;
    uint32_t xor_ok = 0u;
    uint64_t freq = ctx->cntfrq_hz ? ctx->cntfrq_hz : 100000000ULL;
    uint64_t timeout_ticks = freq / 20u; /* 50 ms bounded per-round wait */
    if (timeout_ticks == 0u) {
        timeout_ticks = 5000000ULL;
    }
    uint32_t completed = 0u;
    int wait_failed = 0;

    for (uint32_t r = 0u; r < BENCH_ROUNDS; ++r) {
        if (ctx->stop_req && __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) != 0u) {
            break;
        }
        uint32_t seed = 0x10203000u ^ (r * 0x01010101u);
        uint32_t mask = 0x5a5a5a5au ^ r;
        for (uint32_t i = 0u; i < 16u; ++i) {
            coh[i] = seed + i;
        }
        __atomic_thread_fence(__ATOMIC_RELEASE);
#if defined(__aarch64__)
        __asm__ volatile("dsb sy" ::: "memory");
#endif
        uint64_t t0 = bench_now_ticks(ctx);
        (void)fes_coherent_arm_monitor32(&coh[0]);
        ctx->mmio_core[MMIO_COH_OFFSET] = 0u;
        ctx->mmio_core[MMIO_COH_ARG] = mask;
        ctx->mmio_core[MMIO_COH_CMD] = 4u; /* XOR line at offset 0 */
        int timed_out = 0;
        uint32_t coh_status = 0u;
        uint32_t got = bench_wait_change32_bounded(
            ctx, &coh[0], seed, t0, timeout_ticks, &timed_out, &coh_status);
        uint64_t t1 = bench_now_ticks(ctx);
        if (timed_out) {
            wait_failed = 1;
            st->err_code = 0x100u | (coh_status & 0xffu);
            __atomic_store_n(&st->status, BENCH_STATUS_FAIL, __ATOMIC_RELEASE);
            __atomic_fetch_add(&st->seq, 1u, __ATOMIC_RELEASE);
            char msg[160];
            char *p = msg;
            p = append_str(p, "APPCORE_BENCH FAIL err=coh_wait_timeout_or_fault round=");
            p = append_u64(p, r);
            p = append_str(p, " status=");
            p = append_u64(p, coh_status);
            bench_log(ctx, msg, (uint32_t)(p - msg));
            break;
        }
        if (got == (seed ^ mask)) {
            xor_ok++;
        }
        /* Ensure beat 1 / write response retires before next round overwrites coh[0..15]. */
        while ((ctx->mmio_core[MMIO_COH_STATUS] & 1u) != 0u) {
            if (ctx->stop_req && __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) != 0u) {
                break;
            }
#if defined(FES_APPCORE_COSIM_WAIT_HOOK)
            extern void FES_APPCORE_COSIM_WAIT_HOOK(void);
            FES_APPCORE_COSIM_WAIT_HOOK();
#endif
        }
        uint64_t dt = (t1 >= t0) ? (t1 - t0) : 0u;
        samples[r] = bench_ticks_to_ns(dt, freq);
        completed++;
        if ((completed & 31u) == 0u || completed == BENCH_ROUNDS) {
            st->rounds_done = completed;
            st->coh_xor_ok = xor_ok;
            __atomic_fetch_add(&st->seq, 1u, __ATOMIC_RELEASE);
        }
    }

    if (!wait_failed && completed == 0u) {
        st->err_code = 3u;
        __atomic_store_n(&st->status, BENCH_STATUS_FAIL, __ATOMIC_RELEASE);
        return;
    }

    if (!wait_failed) {
        sort_u64(samples, completed);
        st->min_ns = samples[0];
        st->p50_ns = samples[completed / 2u];
        st->p99_ns = samples[(completed * 99u) / 100u];
        st->max_ns = samples[completed - 1u];
        st->rounds_done = completed;
        st->coh_xor_ok = xor_ok;

        int pass = (completed == BENCH_ROUNDS && xor_ok == BENCH_ROUNDS && jit_ok == 1u);
        __atomic_store_n(&st->status, pass ? BENCH_STATUS_PASS : BENCH_STATUS_FAIL, __ATOMIC_RELEASE);
        __atomic_fetch_add(&st->seq, 1u, __ATOMIC_RELEASE);

        char msg[192];
        char *p = msg;
        p = append_str(p, pass ? "APPCORE_BENCH PASS rounds=" : "APPCORE_BENCH FAIL rounds=");
        p = append_u64(p, completed);
        p = append_str(p, " coh_xor_ok=");
        p = append_u64(p, xor_ok);
        p = append_str(p, " jit_ok=");
        p = append_u64(p, jit_ok);
        p = append_str(p, " min_ns=");
        p = append_u64(p, st->min_ns);
        p = append_str(p, " p50_ns=");
        p = append_u64(p, st->p50_ns);
        p = append_str(p, " p99_ns=");
        p = append_u64(p, st->p99_ns);
        p = append_str(p, " max_ns=");
        p = append_u64(p, st->max_ns);
        bench_log(ctx, msg, (uint32_t)(p - msg));
    }

    /* Park politely until stop_req so presenter continues displaying results. */
    while (!ctx->stop_req || __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) == 0u) {
#if defined(__aarch64__)
        __asm__ volatile("yield" ::: "memory");
#else
        break;
#endif
    }
}

/* Minimal 5x7 uppercase/digit font for the 1280x720 presenter dashboard. */
static const uint8_t *glyph5x7(char c) {
    static const uint8_t G_SPACE[7] = {0,0,0,0,0,0,0};
    static const uint8_t G_DIG[10][7] = {
        {0x0e,0x11,0x13,0x15,0x19,0x11,0x0e}, /* 0 */
        {0x04,0x0c,0x04,0x04,0x04,0x04,0x0e}, /* 1 */
        {0x0e,0x11,0x01,0x02,0x04,0x08,0x1f}, /* 2 */
        {0x1f,0x02,0x04,0x02,0x01,0x11,0x0e}, /* 3 */
        {0x02,0x06,0x0a,0x12,0x1f,0x02,0x02}, /* 4 */
        {0x1f,0x10,0x1e,0x01,0x01,0x11,0x0e}, /* 5 */
        {0x06,0x08,0x10,0x1e,0x11,0x11,0x0e}, /* 6 */
        {0x1f,0x01,0x02,0x04,0x08,0x08,0x08}, /* 7 */
        {0x0e,0x11,0x11,0x0e,0x11,0x11,0x0e}, /* 8 */
        {0x0e,0x11,0x11,0x0f,0x01,0x02,0x0c}, /* 9 */
    };
    static const uint8_t G_A[7] = {0x0e,0x11,0x11,0x1f,0x11,0x11,0x11};
    static const uint8_t G_B[7] = {0x1e,0x11,0x11,0x1e,0x11,0x11,0x1e};
    static const uint8_t G_C[7] = {0x0e,0x11,0x10,0x10,0x10,0x11,0x0e};
    static const uint8_t G_D[7] = {0x1c,0x12,0x11,0x11,0x11,0x12,0x1c};
    static const uint8_t G_E[7] = {0x1f,0x10,0x10,0x1e,0x10,0x10,0x1f};
    static const uint8_t G_F[7] = {0x1f,0x10,0x10,0x1e,0x10,0x10,0x10};
    static const uint8_t G_H[7] = {0x11,0x11,0x11,0x1f,0x11,0x11,0x11};
    static const uint8_t G_I[7] = {0x0e,0x04,0x04,0x04,0x04,0x04,0x0e};
    static const uint8_t G_J[7] = {0x07,0x02,0x02,0x02,0x02,0x12,0x0c};
    static const uint8_t G_L[7] = {0x10,0x10,0x10,0x10,0x10,0x10,0x1f};
    static const uint8_t G_M[7] = {0x11,0x1b,0x15,0x15,0x11,0x11,0x11};
    static const uint8_t G_N[7] = {0x11,0x19,0x15,0x13,0x11,0x11,0x11};
    static const uint8_t G_O[7] = {0x0e,0x11,0x11,0x11,0x11,0x11,0x0e};
    static const uint8_t G_P[7] = {0x1e,0x11,0x11,0x1e,0x10,0x10,0x10};
    static const uint8_t G_R[7] = {0x1e,0x11,0x11,0x1e,0x14,0x12,0x11};
    static const uint8_t G_S[7] = {0x0f,0x10,0x10,0x0e,0x01,0x01,0x1e};
    static const uint8_t G_T[7] = {0x1f,0x04,0x04,0x04,0x04,0x04,0x04};
    static const uint8_t G_U[7] = {0x11,0x11,0x11,0x11,0x11,0x11,0x0e};
    static const uint8_t G_X[7] = {0x11,0x11,0x0a,0x04,0x0a,0x11,0x11};
    static const uint8_t G_COL[7] = {0x00,0x04,0x04,0x00,0x04,0x04,0x00};
    static const uint8_t G_EQ[7] = {0x00,0x00,0x1f,0x00,0x1f,0x00,0x00};
    if (c >= '0' && c <= '9') return G_DIG[c - '0'];
    switch (c) {
    case 'A': return G_A; case 'B': return G_B; case 'C': return G_C; case 'D': return G_D;
    case 'E': return G_E; case 'F': return G_F; case 'H': return G_H; case 'I': return G_I;
    case 'J': return G_J; case 'L': return G_L; case 'M': return G_M; case 'N': return G_N;
    case 'O': return G_O; case 'P': return G_P; case 'R': return G_R; case 'S': return G_S;
    case 'T': return G_T; case 'U': return G_U; case 'X': return G_X;
    case ':': return G_COL; case '=': return G_EQ;
    default: return G_SPACE;
    }
}

static void fill_rect(uint32_t *fb, uint32_t x0, uint32_t y0, uint32_t w, uint32_t h, uint32_t col) {
    for (uint32_t y = y0; y < y0 + h && y < 720u; ++y) {
        uint32_t *row = fb + y * 1280u;
        for (uint32_t x = x0; x < x0 + w && x < 1280u; ++x) {
            row[x] = col;
        }
    }
}

static void draw_text(uint32_t *fb, uint32_t x, uint32_t y, uint32_t scale, uint32_t col, const char *s) {
    while (*s) {
        const uint8_t *g = glyph5x7(*s++);
        for (uint32_t gy = 0u; gy < 7u; ++gy) {
            uint8_t bits = g[gy];
            for (uint32_t gx = 0u; gx < 5u; ++gx) {
                if (bits & (1u << (4u - gx))) {
                    fill_rect(fb, x + gx * scale, y + gy * scale, scale, scale, col);
                }
            }
        }
        x += 6u * scale;
    }
}

static void bench_presenter_run(fes_routine_ctx_t *ctx) {
    bench_state_t *st = bench_shared_state(ctx);
    uint32_t slot = fes_presenter_back_slot(ctx, 0u);
    while (!ctx->stop_req || __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) == 0u) {
        slot = fes_presenter_back_slot(ctx, slot);
        uint32_t *fb = (uint32_t *)ctx->scanout_slots[slot & 1u];
        if (fb && ctx->host && ctx->host->scanout_present) {
            uint32_t status = st ? __atomic_load_n(&st->status, __ATOMIC_ACQUIRE) : BENCH_STATUS_IDLE;
            uint32_t banner = (status == BENCH_STATUS_PASS) ? 0xFF1F9D55u :
                              (status == BENCH_STATUS_FAIL) ? 0xFFDC2626u :
                              (status == BENCH_STATUS_RUN)  ? 0xFFD97706u : 0xFF334155u;
            fill_rect(fb, 0u, 0u, 1280u, 720u, 0xFF0E1726u);
            fill_rect(fb, 0u, 0u, 1280u, 108u, banner);
            draw_text(fb, 48u, 32u, 6u, 0xFFFFFFFFu,
                      (status == BENCH_STATUS_PASS) ? "APPCORE BENCH PASS" :
                      (status == BENCH_STATUS_FAIL) ? "APPCORE BENCH FAIL" : "APPCORE BENCH RUN");

            uint32_t done = st ? st->rounds_done : 0u;
            uint32_t bar_w = (done >= BENCH_ROUNDS) ? 1184u : (done * 1184u) / BENCH_ROUNDS;
            fill_rect(fb, 48u, 148u, 1184u, 36u, 0xFF1E293Bu);
            fill_rect(fb, 48u, 148u, bar_w, 36u, banner);

            char line[64];
            char *p;
            p = append_str(line, "ROUNDS="); p = append_u64(p, done);
            p = append_str(p, " XOR="); p = append_u64(p, st ? st->coh_xor_ok : 0u);
            p = append_str(p, " JIT="); p = append_u64(p, st ? st->jit_ok : 0u);
            *p = 0;
            draw_text(fb, 48u, 232u, 4u, 0xFFE2E8F0u, line);

            p = append_str(line, "MIN NS="); p = append_u64(p, st ? st->min_ns : 0u);
            p = append_str(p, " P50 NS="); p = append_u64(p, st ? st->p50_ns : 0u);
            *p = 0;
            draw_text(fb, 48u, 312u, 4u, 0xFF93C5FDu, line);

            p = append_str(line, "P99 NS="); p = append_u64(p, st ? st->p99_ns : 0u);
            p = append_str(p, " MAX NS="); p = append_u64(p, st ? st->max_ns : 0u);
            *p = 0;
            draw_text(fb, 48u, 392u, 4u, 0xFF93C5FDu, line);

            p = append_str(line, "EFF0 STEPS="); p = append_u64(p, st ? st->eff0_steps : 0u);
            *p = 0;
            draw_text(fb, 48u, 472u, 4u, 0xFFCBD5E1u, line);

            if (st) {
                st->pres_frames += 1u;
            }
            /* Lossless 12-word (24-pixel) machine-readable telemetry footer at row 719, pixels 0..23.
             * Words 0..10 keep exact layout for verify_fesos_2b.py; word 11 carries err_code.
             * Two RGB pixels encode each uint32_t: px[2k] = (b3, b2, 0), px[2k+1] = (b1, b0, 0). */
            {
                const uint32_t words[12] = {
                    BENCH_STATE_MAGIC,
                    status,
                    done,
                    st ? st->coh_xor_ok : 0u,
                    st ? st->jit_ok : 0u,
                    st ? st->eff0_steps : 0u,
                    st ? (uint32_t)st->min_ns : 0u,
                    st ? (uint32_t)st->p50_ns : 0u,
                    st ? (uint32_t)st->p99_ns : 0u,
                    st ? (uint32_t)st->max_ns : 0u,
                    st ? st->pres_frames : 0u,
                    st ? st->err_code : 0u,
                };
                uint32_t *footer = fb + 719u * 1280u;
                for (uint32_t k = 0u; k < 12u; ++k) {
                    const uint32_t w = words[k];
                    footer[k * 2u]      = 0xFF000000u | (((w >> 24) & 0xFFu) << 16) | (((w >> 16) & 0xFFu) << 8);
                    footer[k * 2u + 1u] = 0xFF000000u | (((w >> 8)  & 0xFFu) << 16) |  (w & 0xFFu);
                }
            }
            if (ctx->host->scanout_present(slot & 1u, 0u) == 0) {
                slot = fes_presenter_back_slot(ctx, slot ^ 1u);
            }
        }
#if defined(__aarch64__)
        for (volatile uint32_t d = 0u; d < 200000u; ++d) { }
#else
        break;
#endif
    }
}

static uint32_t bench_io_step(fes_routine_ctx_t *ctx, uint64_t now_cntpct) {
    (void)now_cntpct;
    bench_state_t *st = bench_shared_state(ctx);
    if (st) {
        __atomic_fetch_add(&st->eff0_steps, 1u, __ATOMIC_RELAXED);
    }
    return 1000u;
}

static void bench_quiesce(fes_routine_ctx_t *ctx) {
    (void)ctx;
}

static const fes_routine_vtable_t g_presenter_vt = {
    FES_APPCORE_ABI_VERSION, 0u, bench_coherent_init, bench_presenter_run, 0, bench_quiesce, 0,
};
static const fes_routine_vtable_t g_coherent_vt = {
    FES_APPCORE_ABI_VERSION, 0u, bench_coherent_init, bench_coherent_run, 0, bench_quiesce, 0,
};
static const fes_routine_vtable_t g_io_step_vt = {
    FES_APPCORE_ABI_VERSION, 0u, bench_coherent_init, 0, bench_io_step, bench_quiesce, 0,
};

FES_APPCORE_EXPORT("bench_presenter", g_presenter_vt);
FES_APPCORE_EXPORT("bench_coherent", g_coherent_vt);
FES_APPCORE_EXPORT("bench_io_step", g_io_step_vt);
