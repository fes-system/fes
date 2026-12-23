/* SPDX-License-Identifier: GPL-2.0 */
#ifndef FES_DE25_DMA_INTERNAL_H
#define FES_DE25_DMA_INTERNAL_H

#include <linux/device.h>
#include <linux/fs.h>
#include <linux/types.h>

#include "de25_dma.h"
#include "generated/fes_de25_scanout.h"

#define FES_DE25_DMA_ALLOCATION_BYTES FES_DE25_SCANOUT_ALLOCATION_BYTES
#define FES_DE25_DMA_SLOT_BYTES FES_DE25_SCANOUT_SLOT_BYTES
#define FES_DE25_DMA_FRAME_BYTES FES_DE25_SCANOUT_FRAME_BYTES
#define FES_DE25_DMA_WIDTH FES_DE25_SCANOUT_FRAME_WIDTH
#define FES_DE25_DMA_HEIGHT FES_DE25_SCANOUT_FRAME_HEIGHT
#define FES_DE25_DMA_STRIDE FES_DE25_SCANOUT_FRAME_STRIDE
#define FES_DE25_DMA_SLOTS FES_DE25_SCANOUT_SLOT_COUNT

/* Private, exclusive driver-controlled register transport. Accessors must be
 * ordered and bounded even when the external clock is absent. io_fence orders
 * completed writes before later accesses. No physical MMIO backend is admitted.
 * epoch is a nonzero external reset identity; register generation alone cannot
 * establish drain after reset. No userspace operation supplies either proof.
 * acquire must exclusively lease the engine and pin context/MMIO/device-domain
 * resources before any access. release runs once, after storage destruction,
 * including when creation fails after acquire. An uncertain exposure retains
 * this lease. Callbacks are internal to this module. get_device alone does not
 * retain devm resources or a detached domain; a physical provider must actually
 * prevent detach/reconfiguration while its lease is held.
 */
struct fes_de25_dma_backend {
	int (*acquire)(void *context);
	void (*release)(void *context);
	u64 (*epoch)(void *context);
	int (*read32)(void *context, u32 offset, u32 *value);
	int (*write32)(void *context, u32 offset, u32 value);
	int (*io_fence)(void *context);
	/* Optional: called only on a scanout that reports the EDID registers. */
	int (*edid)(void *context, u32 *result, u8 data[FES_DE25_SCANOUT_EDID_BYTES]);
	void *context;
};

struct file *fes_de25_dma_create(struct device *dev,
		const struct fes_de25_dma_backend *backend);
int fes_de25_dma_publish(struct file *file,
		const struct fes_de25_dma_publish *publish);
int fes_de25_dma_revoke(struct file *file);

/* Private owner handle. Obtain only while holding a live file reference, before
 * exposing that file to a client. The independent reference lets the device
 * owner retry revocation after the last client file has gone. It confers no
 * drain/reset authority: the same epoch and hardware proof are still required.
 * Every get needs a put. put does not revoke or discard the exposure pin.
 */
struct fes_de25_dma;
struct fes_de25_dma *fes_de25_dma_get(struct file *file);
void fes_de25_dma_put(struct fes_de25_dma *grant);
int fes_de25_dma_revoke_owned(struct fes_de25_dma *grant);
int fes_de25_dma_poll(struct file *file, struct fes_de25_dma_info *info);
void fes_de25_dma_info(struct file *file, struct fes_de25_dma_info *info);
void fes_de25_dma_info_owned(struct fes_de25_dma *grant, struct fes_de25_dma_info *info);
int fes_de25_dma_diagnostics(struct file *file, struct fes_de25_dma_diagnostics *diagnostics);
int fes_de25_dma_mode(struct file *file, struct fes_de25_dma_mode *mode);
int fes_de25_dma_edid(struct file *file, struct fes_de25_dma_edid *edid);
int fes_de25_dma_retirement(struct file *file, struct fes_de25_dma_retirement *retirement);
int fes_de25_dma_binding(struct device *dev);

/* The window's private transport. The owner leases it, proves the FPGA
 * configuration by epoch, and reads the bitstream's build identity; the
 * accessors reach the window control block. Same rules as above.
 */
struct fes_de25_window_backend {
	int (*acquire)(void *context);
	void (*release)(void *context);
	u64 (*epoch)(void *context);
	int (*read32)(void *context, u32 offset, u32 *value);
	int (*write32)(void *context, u32 offset, u32 value);
	int (*io_fence)(void *context);
	int (*build_id)(void *context, u32 build_id[4]);
	void *context;
};

struct fes_de25_window;
/* On a failure that leaves a grant the block may still hold, *pinned gets a
 * reference (as fes_de25_window_get) so the owner can retry its revoke.
 */
/* storage is the base of the owner's 256 MiB reserved pool. */
struct file *fes_de25_window_create(struct device *dev,
		const struct fes_de25_window_backend *backend, phys_addr_t storage,
		struct fes_de25_window **pinned);
/* The owner's pool node (its compatible is fes,de25-window-pool) and its
 * reservation, as the tree must give them.
 */
int fes_de25_window_pool_check(bool compatible, bool reusable, bool no_map, phys_addr_t base,
		phys_addr_t size);
struct fes_de25_window *fes_de25_window_get(struct file *file);
void fes_de25_window_put(struct fes_de25_window *window);
int fes_de25_window_revoke_owned(struct fes_de25_window *window);
int fes_de25_window_info(struct file *file, struct fes_de25_dma_window_info *info);

#if IS_ENABLED(CONFIG_FES_DE25_DMA_KUNIT_TEST)
struct fes_de25_window_test_observer {
	unsigned int freed;
};
void fes_de25_window_test_observe(struct file *file, struct fes_de25_window_test_observer *observer);
/* Fail the window's file creation after its grant is published. */
extern bool fes_de25_window_test_fail_file;
#include <linux/atomic.h>
u64 fes_de25_dma_test_next_generation(atomic64_t *counter);
struct completion;
struct fes_de25_dma_test_observer {
	unsigned int freed;
	bool mmap_refuse;
	struct completion *mmap_entered;
	struct completion *mmap_release;
	struct completion *revoked;
};
void fes_de25_dma_test_observe(struct file *file,
		struct fes_de25_dma_test_observer *observer);
unsigned int fes_de25_dma_test_mmap_count(struct file *file);
#endif
#endif
