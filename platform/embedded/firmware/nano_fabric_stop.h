/* SPDX-License-Identifier: BSD-3-Clause */
#ifndef FES_NANO_FABRIC_STOP_H
#define FES_NANO_FABRIC_STOP_H
#include "nano_probe_stop.h"

/* The fixed-burst and fixed-window DDR diagnostics have two live readers and two maintenance masters
 * held in reset from configuration. A qualified adapter binds their complete
 * sealed inventory and apertures; this helper accepts no address, reset,
 * bridge, memory release or configuration callback. */
/* Fixed read-only identity of the shared computer shell scanout endpoint. */
#define FES_NANO_SCANOUT_ID 0x44325343U
#define FES_NANO_SCANOUT_VERSION 0x00010003U
#define FES_NANO_SCANOUT_BUILD0 0x64U
#define FES_NANO_FABRIC_STOP_POLLS 128U
struct fes_nano_fabric_stop_io {
    void *context;
    int (*owns)(void *); /* exact activation/CPU/bridge scope, exactly one */
    int (*read32)(void *, uint32_t offset, uint32_t *);
    int (*write32)(void *, uint32_t offset, uint32_t value);
    void (*wait)(void *);
};
struct fes_nano_fabric_snapshot { uint32_t words[22]; };
/* Cached stable reader samples for failure diagnostics only. These do not
 * authorize closure or substitute for the successful complete-master receipt. */
struct fes_nano_fabric_progress {
    uint64_t generation, request_generation, cookie, ack_generation, ack_cookie;
    uint32_t status, pending;
};
struct fes_nano_fabric_stop {
    struct fes_nano_fabric_stop_io io;
    struct fes_nano_probe_stop probe;
    uint32_t abi, build[4], bus_base, bytes;
    /* The native48 adapter supplies the owned display grant generation.
     * Existing DDR roles advance this token beyond the observed reader
     * request cookie before the single DISABLE. It never wraps. */
    uint64_t cookie;
    unsigned qualified, attempted, failed, done, disable_issued, polls, reads;
    int first_error;
    struct fes_nano_fabric_snapshot last;
    struct fes_nano_fabric_progress first_observed, last_observed;
    unsigned observations, observed_poll;
};
#ifdef __cplusplus
extern "C" {
#endif
/* Zero-initialize once per owned activation. Stop uses only DISABLE and the
 * inherited probe's CANCEL; it never starts/restarts either reader. Failed or
 * uncertain work is retired without replay. All accesses require open control.
 * Successful repeats re-observe both receipts, without issuing commands. */
int fes_nano_fabric_stop(struct fes_nano_fabric_stop *);
/* Validate identity and a fresh, unconfigured native reader while its data
 * bridge is still held. Successful observation never authorizes data release. */
int fes_nano_fabric_scanout_ready(struct fes_nano_fabric_stop *);
/* Independent readback after stop. Returns 0 only for the same complete
 * receipts. The caller retains them after control closes, without more MMIO. */
int fes_nano_fabric_stopped(struct fes_nano_fabric_stop *);
#ifdef __cplusplus
}
#endif
#endif
