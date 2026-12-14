/* SPDX-License-Identifier: BSD-3-Clause */
#ifndef FES_NANO_HPS_WINDOW_H
#define FES_NANO_HPS_WINDOW_H

#include <stdint.h>

#include "generated/fes_de25_hps_window.h"

#ifdef __cplusplus
extern "C" {
#endif

enum {
	FES_HPS_WINDOW_OK = 0,
	FES_HPS_WINDOW_ERR_ARG = -1,
	FES_HPS_WINDOW_ERR_IDENTITY = -2,
	FES_HPS_WINDOW_ERR_STATE = -3,
	FES_HPS_WINDOW_ERR_READBACK = -4,
	FES_HPS_WINDOW_ERR_FAULT = -5,
	FES_HPS_WINDOW_ERR_COMMAND = -6
};

struct fes_nano_hps_window_io {
	void *context;
	uint32_t (*read32)(void *context, uint32_t offset);
	void (*write32)(void *context, uint32_t offset, uint32_t value);
	void (*barrier)(void *context);
};

int fes_nano_hps_window_grant(const struct fes_nano_hps_window_io *io,
                              uint64_t base,
                              uint32_t span,
                              uint64_t generation,
                              uint32_t *fault_out);

int fes_nano_hps_window_clear(const struct fes_nano_hps_window_io *io,
                              uint32_t *fault_out);

int fes_nano_hps_window_status(const struct fes_nano_hps_window_io *io,
                               uint32_t *status_out,
                               uint32_t *fault_out);

uint32_t fes_nano_hps_window_fault_detail(const struct fes_nano_hps_window_io *io);

#ifdef __cplusplus
}
#endif

#endif /* FES_NANO_HPS_WINDOW_H */
