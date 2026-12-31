/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef FES_APPCORE_H
#define FES_APPCORE_H

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#define FES_APPCORE_ABI_VERSION 1u
#define FES_STEP_DID_WORK       0u
#define FES_STEP_IDLE_MAX       0xffffffffu

/* Cold-path SVC numbers exposed to EL0t app-core routines on FesOS. */
#define FES_SVC_EXIT            0u
#define FES_SVC_STEP_DONE       1u
#define FES_SVC_SCANOUT_PRESENT 2u
#define FES_SVC_JIT_FLUSH_ALL   3u
#define FES_SVC_LOG             4u

/* Reserved chord flags published into fes_input_snapshot_t.chord_flags. */
#define FES_INPUT_CHORD_RETURN  (1u << 0)
#define FES_INPUT_CHORD_OVERLAY (1u << 1)

/* Async SPSC media ring opcodes serviced by Core 0. */
#define FES_MEDIA_OP_READ  1u
#define FES_MEDIA_OP_WRITE 2u
#define FES_MEDIA_OP_FLUSH 3u

#define FES_MEDIA_RING_CAPACITY 16u

/* Logical App Core slot identifiers (ADR 0020). */
#define FES_SLOT_EFF0  0u
#define FES_SLOT_PERF0 1u
#define FES_SLOT_PERF1 2u

/* Seqlocked input snapshot produced by fes.routine.usb_input (matches smp.InputSnapshot). */
typedef struct fes_input_snapshot {
    uint64_t seq;            /* 0x00: odd while updating; even when stable */
    uint32_t armed;          /* 0x08: 1 = guest input live, 0 = Tenfoot/overlay focused */
    uint32_t chord_flags;    /* 0x0c: FES_INPUT_CHORD_* bits */
    uint32_t pad_count;      /* 0x10 */
    uint32_t _pad0;          /* 0x14 */
    uint32_t pad_buttons[4]; /* 0x18 */
    int16_t  pad_axes[4][6]; /* 0x28 */
    uint8_t  kbd_hid[8];     /* 0x58: boot-protocol merged keyboard report */
    int16_t  mouse_dx;       /* 0x60 */
    int16_t  mouse_dy;       /* 0x62 */
    uint16_t mouse_buttons;  /* 0x64 */
    uint16_t _pad1;          /* 0x66 */
    uint16_t gun_x;          /* 0x68 */
    uint16_t gun_y;          /* 0x6a */
    uint32_t gun_flags;      /* 0x6c */
    uint64_t _pad2[2];       /* 0x70: pad to 0x80 */
} fes_input_snapshot_t;

/* Read-only viewport/overlay hint from Core 0. */
typedef struct fes_viewport_hint {
    uint16_t x;
    uint16_t y;
    uint16_t width;
    uint16_t height;
    uint32_t overlay_focused;  /* 1 = Tenfoot owns input and overlays the picture */
    uint32_t crop_960_allowed; /* 1 = no overlay active; packed 960x720 scanout permitted */
    uint32_t back_slot;        /* Current writable scanout_slots[] index (0 or 1) */
    uint32_t _pad0;            /* Pad to 24 bytes */
} fes_viewport_hint_t;

/* Seqlocked bottom-LCD touch hitbox published by a custom perf1 presenter
 * at shared_mem + FES_SHARED_TOUCH_RECT_OFFSET (immediately after fes_media_ring_t). */
#define FES_PRESENTER_TOUCH_MAGIC    0x46544348u /* "FTCH" */
#define FES_SHARED_TOUCH_RECT_OFFSET 0x400u

typedef struct fes_presenter_touch_rect {
    uint32_t magic;  /* 0x00: FES_PRESENTER_TOUCH_MAGIC */
    uint32_t seq;    /* 0x04: odd while updating, even when stable */
    uint16_t x;      /* 0x08: bottom LCD left in 1280x720 output */
    uint16_t y;      /* 0x0a: bottom LCD top in 1280x720 output */
    uint16_t width;  /* 0x0c: bottom LCD width (>0) */
    uint16_t height; /* 0x0e: bottom LCD height (>0) */
} fes_presenter_touch_rect_t;

typedef struct fes_media_req {
    uint32_t unit;
    uint32_t op;                /* FES_MEDIA_OP_* */
    uint64_t lba_or_offset;
    uint32_t len;
    uint32_t shared_buf_offset; /* Offset inside ctx->shared_mem */
    uint64_t tag;
} fes_media_req_t;

typedef struct fes_media_resp {
    uint64_t tag;
    int32_t  status; /* 0 = OK, <0 = error */
    uint32_t bytes_transferred;
} fes_media_resp_t;

/* Pointer-free SPSC media ring mapped inside shared_mem (head/tail cache-line aligned). */
typedef struct fes_media_ring {
    uint64_t req_head;   /* 0x00: producer (App Core) */
    uint64_t _pad0[7];
    uint64_t req_tail;   /* 0x40: consumer (Core 0) */
    uint64_t _pad1[7];
    uint64_t resp_head;  /* 0x80: producer (Core 0) */
    uint64_t _pad2[7];
    uint64_t resp_tail;  /* 0xc0: consumer (App Core) */
    uint64_t _pad3[7];
    fes_media_req_t  reqs[FES_MEDIA_RING_CAPACITY];  /* 0x100: 512 bytes */
    fes_media_resp_t resps[FES_MEDIA_RING_CAPACITY]; /* 0x300: 256 bytes */
} fes_media_ring_t;                                  /* 0x400 total */

typedef struct fes_host_api_v1 {
    uint32_t struct_size;
    uint32_t version;
    const fes_input_snapshot_t *input;
    const fes_viewport_hint_t  *viewport;
    int  (*media_try_submit)(const fes_media_req_t *req);
    int  (*media_try_poll)(fes_media_resp_t *out);
    void (*log_utf8)(const char *ptr, uint32_t len);
    int  (*scanout_present)(uint32_t slot_index, uint32_t crop_960);
    void (*jit_flush_all)(void);
} fes_host_api_v1_t;

typedef struct fes_routine_ctx {
    uint32_t           abi_version;
    uint32_t           slot_id;
    volatile uint32_t *stop_req;
    uint64_t           cntfrq_hz;

    void    *scratch_mem;    uint64_t scratch_bytes;
    void    *shared_mem;     uint64_t shared_bytes;
    void    *hps_window_mem; uint64_t hps_window_bytes;
    void    *coherent_mem;   uint64_t coherent_bytes;

    uint8_t    *jit_rw;
    const void *jit_rx;
    uint64_t    jit_bytes;

    volatile uint32_t *mmio_core;    uint64_t mmio_core_bytes;
    volatile void     *burst_window; uint64_t burst_bytes;
    void              *scanout_slots[2];
    const void        *capture_slots[3];
    const uint32_t    *raster_beacon;

    const fes_host_api_v1_t *host;
} fes_routine_ctx_t;

typedef struct fes_routine_vtable {
    uint32_t abi_version;
    uint32_t flags;
    int      (*init)(fes_routine_ctx_t *ctx);
    void     (*run)(fes_routine_ctx_t *ctx);
    uint32_t (*step)(fes_routine_ctx_t *ctx, uint64_t now_cntpct);
    void     (*quiesce)(fes_routine_ctx_t *ctx);
    void     (*on_irq)(fes_routine_ctx_t *ctx, uint32_t fpga_irq_line);
} fes_routine_vtable_t;

typedef struct fes_appcore_export {
    const char                 *name;
    const fes_routine_vtable_t *vtable;
} fes_appcore_export_t;

/* Export a routine table entry in .fes_appcore_exports (name omits "custom:"). */
#define FES_APPCORE_EXPORT(name_str, vtable_sym)                                    \
    static const char _fes_appcore_name_##vtable_sym[] = name_str;                  \
    __attribute__((section(".fes_appcore_exports"), used, aligned(8)))              \
    const fes_appcore_export_t _fes_appcore_exp_##vtable_sym = {                    \
        _fes_appcore_name_##vtable_sym, &(vtable_sym)                               \
    }

static inline void fes_jit_publish_range(const fes_routine_ctx_t *ctx,
                                         uint64_t offset, uint64_t len) {
#if defined(__aarch64__)
    uintptr_t rw = (uintptr_t)ctx->jit_rw + (uintptr_t)offset;
    uintptr_t rx = (uintptr_t)ctx->jit_rx + (uintptr_t)offset;
    uintptr_t end_rw = rw + (uintptr_t)len;
    uintptr_t end_rx = rx + (uintptr_t)len;
    uintptr_t p;
    for (p = rw & ~(uintptr_t)63u; p < end_rw; p += 64u) {
        __asm__ volatile("dc cvau, %0" :: "r"(p) : "memory");
    }
    __asm__ volatile("dsb ish" ::: "memory");
    for (p = rx & ~(uintptr_t)63u; p < end_rx; p += 64u) {
        __asm__ volatile("ic ivau, %0" :: "r"(p) : "memory");
    }
    __asm__ volatile("dsb ish; isb" ::: "memory");
#else
    (void)ctx;
    (void)offset;
    (void)len;
#endif
}

/*
 * Tier B coherent doorbell helpers (ADR 0020 Phase 4).
 *
 * On AArch64, LDAXR arms the global exclusive monitor on the 64-byte cache
 * line inside ctx->coherent_mem. A coherent ACE5-Lite WriteUnique /
 * WriteLineUnique snoop from the FPGA clears that monitor and generates an
 * event that wakes WFE (~35 ns typical) without polling MMIO or flushing cache.
 */
static inline uint32_t fes_coherent_arm_monitor32(const volatile uint32_t *word) {
#if defined(__aarch64__)
    uint32_t cur;
    __asm__ volatile("ldaxr %w0, [%1]" : "=&r"(cur) : "r"(word) : "memory");
    return cur;
#else
    return __atomic_load_n(word, __ATOMIC_ACQUIRE);
#endif
}

static inline uint32_t fes_coherent_wait_change32(const volatile uint32_t *word,
                                                  uint32_t expected_old,
                                                  const volatile uint32_t *stop_req) {
#if defined(__aarch64__)
    uint32_t cur;
    __asm__ volatile("sevl" ::: "memory");
    for (;;) {
        __asm__ volatile("wfe" ::: "memory");
        if (stop_req && __atomic_load_n(stop_req, __ATOMIC_ACQUIRE) != 0u) {
            __asm__ volatile("clrex" ::: "memory");
            return expected_old;
        }
        __asm__ volatile("ldaxr %w0, [%1]" : "=&r"(cur) : "r"(word) : "memory");
        if (cur != expected_old) {
            __asm__ volatile("clrex" ::: "memory");
            return cur;
        }
    }
#else
    for (;;) {
        if (stop_req && __atomic_load_n(stop_req, __ATOMIC_ACQUIRE) != 0u) {
            return expected_old;
        }
        uint32_t cur = __atomic_load_n(word, __ATOMIC_ACQUIRE);
        if (cur != expected_old) {
            return cur;
        }
#if defined(FES_APPCORE_COSIM_WAIT_HOOK)
        extern void FES_APPCORE_COSIM_WAIT_HOOK(void);
        FES_APPCORE_COSIM_WAIT_HOOK();
#endif
    }
#endif
}

static inline uint32_t fes_presenter_back_slot(const fes_routine_ctx_t *ctx,
                                               uint32_t fallback_slot) {
    if (ctx && ctx->host && ctx->host->viewport) {
        uint32_t s = __atomic_load_n(&ctx->host->viewport->back_slot, __ATOMIC_ACQUIRE);
        if (s <= 1u) {
            return s;
        }
    }
    return fallback_slot & 1u;
}

static inline void fes_presenter_publish_touch_rect(const fes_routine_ctx_t *ctx,
                                                    uint16_t x, uint16_t y,
                                                    uint16_t width, uint16_t height) {
    if (!ctx || !ctx->shared_mem ||
        ctx->shared_bytes < (uint64_t)FES_SHARED_TOUCH_RECT_OFFSET + sizeof(fes_presenter_touch_rect_t)) {
        return;
    }
    fes_presenter_touch_rect_t *r = (fes_presenter_touch_rect_t *)(
        (uint8_t *)ctx->shared_mem + FES_SHARED_TOUCH_RECT_OFFSET);
    uint32_t s = __atomic_load_n(&r->seq, __ATOMIC_RELAXED);
    if (s & 1u) {
        s += 1u;
    }
    __atomic_store_n(&r->seq, s + 1u, __ATOMIC_RELEASE);
    __atomic_store_n(&r->magic, FES_PRESENTER_TOUCH_MAGIC, __ATOMIC_RELAXED);
    __atomic_store_n(&r->x, x, __ATOMIC_RELAXED);
    __atomic_store_n(&r->y, y, __ATOMIC_RELAXED);
    __atomic_store_n(&r->width, width, __ATOMIC_RELAXED);
    __atomic_store_n(&r->height, height, __ATOMIC_RELAXED);
    __atomic_store_n(&r->seq, s + 2u, __ATOMIC_RELEASE);
}

#if defined(__cplusplus)
#define FES_STATIC_ASSERT(cond, msg) static_assert(cond, msg)
#elif defined(__STDC_VERSION__) && __STDC_VERSION__ >= 201112L
#define FES_STATIC_ASSERT(cond, msg) _Static_assert(cond, msg)
#else
#define FES_STATIC_ASSERT(cond, msg)
#endif

FES_STATIC_ASSERT(sizeof(fes_input_snapshot_t) == 0x80u, "fes_input_snapshot_t size");
FES_STATIC_ASSERT(offsetof(fes_input_snapshot_t, chord_flags) == 0x0cu, "chord_flags offset");
FES_STATIC_ASSERT(offsetof(fes_input_snapshot_t, pad_buttons) == 0x18u, "pad_buttons offset");
FES_STATIC_ASSERT(offsetof(fes_input_snapshot_t, kbd_hid) == 0x58u, "kbd_hid offset");
FES_STATIC_ASSERT(sizeof(fes_media_req_t) == 32u, "fes_media_req_t size");
FES_STATIC_ASSERT(sizeof(fes_media_resp_t) == 16u, "fes_media_resp_t size");
FES_STATIC_ASSERT(sizeof(fes_media_ring_t) == 0x400u, "fes_media_ring_t size");
FES_STATIC_ASSERT(sizeof(fes_presenter_touch_rect_t) == 16u, "fes_presenter_touch_rect_t size");
FES_STATIC_ASSERT(sizeof(fes_viewport_hint_t) == 24u, "fes_viewport_hint_t size");
#if defined(__aarch64__) || defined(__LP64__) || defined(_LP64)
FES_STATIC_ASSERT(sizeof(fes_routine_vtable_t) == 48u, "fes_routine_vtable_t size");
FES_STATIC_ASSERT(sizeof(fes_appcore_export_t) == 16u, "fes_appcore_export_t size");
FES_STATIC_ASSERT(sizeof(fes_host_api_v1_t) == 64u, "fes_host_api_v1_t size");
FES_STATIC_ASSERT(sizeof(fes_routine_ctx_t) == 200u, "fes_routine_ctx_t size");
FES_STATIC_ASSERT(offsetof(fes_routine_ctx_t, coherent_mem) == 0x48u, "coherent_mem offset");
FES_STATIC_ASSERT(offsetof(fes_routine_ctx_t, coherent_bytes) == 0x50u, "coherent_bytes offset");
FES_STATIC_ASSERT(offsetof(fes_routine_ctx_t, jit_rw) == 0x58u, "jit_rw offset");
FES_STATIC_ASSERT(offsetof(fes_routine_ctx_t, jit_rx) == 0x60u, "jit_rx offset");
FES_STATIC_ASSERT(offsetof(fes_routine_ctx_t, jit_bytes) == 0x68u, "jit_bytes offset");
FES_STATIC_ASSERT(offsetof(fes_routine_ctx_t, mmio_core) == 0x70u, "mmio_core offset");
FES_STATIC_ASSERT(offsetof(fes_routine_ctx_t, scanout_slots) == 0x90u, "scanout_slots offset");
FES_STATIC_ASSERT(offsetof(fes_routine_ctx_t, capture_slots) == 0xa0u, "capture_slots offset");
FES_STATIC_ASSERT(offsetof(fes_routine_ctx_t, raster_beacon) == 0xb8u, "raster_beacon offset");
FES_STATIC_ASSERT(offsetof(fes_routine_ctx_t, host) == 0xc0u, "host offset");
#endif

#ifdef __cplusplus
}
#endif

#endif /* FES_APPCORE_H */
