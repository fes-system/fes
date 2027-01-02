/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef FES_APPCORE_COSIM_H
#define FES_APPCORE_COSIM_H

/*
 * Header-only C/C++14 co-simulation harness for fes.appcore.v1 routines.
 * Allows Verilator testbenches to compile and run core-family hybrid C code
 * directly against Verilated RTL using the exact fes_routine_vtable_t ABI.
 */

#include "fes_appcore.h"

#include <stdint.h>
#include <string.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef int  (*fes_cosim_media_cb_t)(void *user, const fes_media_req_t *req, uint8_t *shared_mem, fes_media_resp_t *resp);
typedef void (*fes_cosim_log_cb_t)(void *user, const char *ptr, uint32_t len);
typedef int  (*fes_cosim_present_cb_t)(void *user, uint32_t slot_index, uint32_t crop_960);
typedef void (*fes_cosim_coherent_wait_cb_t)(void *user);

typedef struct fes_cosim_session {
    fes_routine_ctx_t     ctx;
    fes_host_api_v1_t     host;
    fes_input_snapshot_t  input;
    fes_viewport_hint_t   viewport;
    fes_media_ring_t      media_ring;
    volatile uint32_t     stop_flag;
    const fes_routine_vtable_t *vtable;
    fes_cosim_media_cb_t         media_cb;
    fes_cosim_log_cb_t           log_cb;
    fes_cosim_present_cb_t       present_cb;
    fes_cosim_coherent_wait_cb_t coherent_wait_cb;
    void                  *user;
    uint64_t               irq_count;
    uint64_t               log_count;
    uint64_t               present_count;
    uint64_t               coherent_wait_count;
} fes_cosim_session_t;

static fes_cosim_session_t *g_fes_cosim_active = NULL;

static inline int _fes_cosim_media_submit(const fes_media_req_t *req) {
    fes_cosim_session_t *s = g_fes_cosim_active;
    if (!s || !req) return -1;
    uint64_t head = s->media_ring.req_head;
    uint64_t tail = s->media_ring.req_tail;
    if (head - tail >= FES_MEDIA_RING_CAPACITY) return -1;
    if (req->shared_buf_offset > s->ctx.shared_bytes ||
        req->len > s->ctx.shared_bytes - req->shared_buf_offset) {
        return -2;
    }
    s->media_ring.reqs[head % FES_MEDIA_RING_CAPACITY] = *req;
    s->media_ring.req_head = head + 1u;
    return 0;
}

static inline int _fes_cosim_media_poll(fes_media_resp_t *out) {
    fes_cosim_session_t *s = g_fes_cosim_active;
    if (!s || !out) return 0;
    uint64_t tail = s->media_ring.resp_tail;
    uint64_t head = s->media_ring.resp_head;
    if (tail == head) return 0;
    *out = s->media_ring.resps[tail % FES_MEDIA_RING_CAPACITY];
    s->media_ring.resp_tail = tail + 1u;
    return 1;
}

static inline void _fes_cosim_log(const char *ptr, uint32_t len) {
    fes_cosim_session_t *s = g_fes_cosim_active;
    if (!s) return;
    s->log_count++;
    if (s->log_cb) s->log_cb(s->user, ptr, len);
}

static inline int _fes_cosim_present(uint32_t slot_index, uint32_t crop_960) {
    fes_cosim_session_t *s = g_fes_cosim_active;
    if (!s) return -1;
    s->present_count++;
    int rc = s->present_cb ? s->present_cb(s->user, slot_index, crop_960) : 0;
    if (rc == 0 && slot_index < 2u) {
        s->viewport.back_slot = slot_index ^ 1u;
    }
    return rc;
}

static inline void _fes_cosim_jit_flush_all(void) {}

static inline void fes_cosim_init_session(
    fes_cosim_session_t *s,
    const fes_routine_vtable_t *vtable,
    uint32_t slot_id,
    uint64_t cntfrq_hz,
    void *scratch_mem, uint64_t scratch_bytes,
    void *shared_mem, uint64_t shared_bytes,
    void *hps_window_mem, uint64_t hps_window_bytes,
    volatile uint32_t *mmio_core, uint64_t mmio_core_bytes)
{
    memset(s, 0, sizeof(*s));
    s->vtable = vtable;
    s->input.armed = 1u;
    s->viewport.width = 1280u;
    s->viewport.height = 720u;
    s->viewport.crop_960_allowed = 1u;

    s->host.struct_size = (uint32_t)sizeof(fes_host_api_v1_t);
    s->host.version = FES_APPCORE_ABI_VERSION;
    s->host.input = &s->input;
    s->host.viewport = &s->viewport;
    s->host.media_try_submit = _fes_cosim_media_submit;
    s->host.media_try_poll = _fes_cosim_media_poll;
    s->host.log_utf8 = _fes_cosim_log;
    s->host.scanout_present = _fes_cosim_present;
    s->host.jit_flush_all = _fes_cosim_jit_flush_all;

    s->ctx.abi_version = FES_APPCORE_ABI_VERSION;
    s->ctx.slot_id = slot_id;
    s->ctx.stop_req = &s->stop_flag;
    s->ctx.cntfrq_hz = cntfrq_hz;
    s->ctx.scratch_mem = scratch_mem;
    s->ctx.scratch_bytes = scratch_bytes;
    s->ctx.shared_mem = shared_mem;
    s->ctx.shared_bytes = shared_bytes;
    s->ctx.hps_window_mem = hps_window_mem;
    s->ctx.hps_window_bytes = hps_window_bytes;
    s->ctx.mmio_core = mmio_core;
    s->ctx.mmio_core_bytes = mmio_core_bytes;
    s->ctx.host = &s->host;
    g_fes_cosim_active = s;
}

static inline void fes_cosim_configure_jit(
    fes_cosim_session_t *s,
    uint8_t *jit_rw,
    const void *jit_rx,
    uint64_t jit_bytes)
{
    if (!s) return;
    s->ctx.jit_rw = jit_rw;
    s->ctx.jit_rx = jit_rx;
    s->ctx.jit_bytes = jit_bytes;
}

static inline void fes_cosim_configure_presenter(
    fes_cosim_session_t *s,
    void *scanout0,
    void *scanout1,
    const void *cap0,
    const void *cap1,
    const void *cap2,
    const uint32_t *raster_beacon)
{
    if (!s) return;
    s->ctx.scanout_slots[0] = scanout0;
    s->ctx.scanout_slots[1] = scanout1;
    s->ctx.capture_slots[0] = cap0;
    s->ctx.capture_slots[1] = cap1;
    s->ctx.capture_slots[2] = cap2;
    s->ctx.raster_beacon = raster_beacon;
}

static inline void fes_cosim_configure_coherent(
    fes_cosim_session_t *s,
    void *coherent_mem,
    uint64_t coherent_bytes)
{
    if (!s) return;
    s->ctx.coherent_mem = coherent_mem;
    s->ctx.coherent_bytes = coherent_bytes;
}

static inline void fes_cosim_dispatch_coherent_wait(void) {
    fes_cosim_session_t *s = g_fes_cosim_active;
    if (!s) return;
    s->coherent_wait_count++;
    if (s->coherent_wait_cb) s->coherent_wait_cb(s->user);
}

static inline int fes_cosim_start(fes_cosim_session_t *s) {
    if (!s || !s->vtable || s->vtable->abi_version != FES_APPCORE_ABI_VERSION) return -1;
    g_fes_cosim_active = s;
    if (s->vtable->init) return s->vtable->init(&s->ctx);
    return 0;
}

static inline uint32_t fes_cosim_step(fes_cosim_session_t *s, uint64_t now_cntpct) {
    if (!s || !s->vtable || !s->vtable->step) return FES_STEP_IDLE_MAX;
    g_fes_cosim_active = s;
    return s->vtable->step(&s->ctx, now_cntpct);
}

static inline void fes_cosim_deliver_irq(fes_cosim_session_t *s, uint32_t line) {
    if (!s || !s->vtable || !s->vtable->on_irq) return;
    g_fes_cosim_active = s;
    s->irq_count++;
    s->vtable->on_irq(&s->ctx, line);
}

static inline uint32_t fes_cosim_service_media(fes_cosim_session_t *s) {
    if (!s) return 0;
    uint32_t handled = 0;
    while (s->media_ring.req_tail != s->media_ring.req_head) {
        fes_media_req_t req = s->media_ring.reqs[s->media_ring.req_tail % FES_MEDIA_RING_CAPACITY];
        s->media_ring.req_tail++;
        fes_media_resp_t resp;
        memset(&resp, 0, sizeof(resp));
        resp.tag = req.tag;
        if (s->media_cb) {
            resp.status = s->media_cb(s->user, &req, (uint8_t *)s->ctx.shared_mem, &resp);
        } else {
            resp.status = -1;
        }
        uint64_t rhead = s->media_ring.resp_head;
        if (rhead - s->media_ring.resp_tail < FES_MEDIA_RING_CAPACITY) {
            s->media_ring.resps[rhead % FES_MEDIA_RING_CAPACITY] = resp;
            s->media_ring.resp_head = rhead + 1u;
        }
        handled++;
    }
    return handled;
}

static inline void fes_cosim_stop(fes_cosim_session_t *s) {
    if (!s) return;
    s->stop_flag = 1u;
    g_fes_cosim_active = s;
    if (s->vtable && s->vtable->quiesce) s->vtable->quiesce(&s->ctx);
}

#ifdef __cplusplus
}
#endif

#endif /* FES_APPCORE_COSIM_H */
