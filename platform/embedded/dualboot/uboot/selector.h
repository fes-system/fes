/* SPDX-License-Identifier: BSD-3-Clause */
#ifndef FES_DUALBOOT_SELECTOR_H
#define FES_DUALBOOT_SELECTOR_H

#include "dualboot_abi.h"
#ifdef __UBOOT__
#include <linux/types.h>
#else
#include <stddef.h>
#include <stdint.h>
#endif

enum fes_dualboot_target {
	FES_TARGET_NONE = 0,
	FES_TARGET_LINUX = 1,
	FES_TARGET_TAMAGO = 2
};

struct fes_dualboot_cfg {
	unsigned valid;
	unsigned default_target;
	unsigned next_target;
};

int fes_dualboot_parse_cfg(const char *buf, size_t len,
			   struct fes_dualboot_cfg *out);

unsigned fes_dualboot_choose_target(const struct fes_dualboot_cfg *cfg,
				    unsigned cold_ready, char uart_key);

int fes_dualboot_parse_fit(const uint8_t *fit, size_t fit_len,
			   uint64_t fit_phys, unsigned mode,
			   struct fes_dualboot_exec_req *out);

#endif /* FES_DUALBOOT_SELECTOR_H */
