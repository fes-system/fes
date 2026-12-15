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

enum fes_dualboot_trial_state {
	FES_TRIAL_NONE = 0,
	FES_TRIAL_PENDING = 1,
	FES_TRIAL_ARMED = 2,
	FES_TRIAL_ROLLED_BACK = 3
};

struct fes_dualboot_trial {
	unsigned valid;
	unsigned state;
	unsigned attempts;
	char sha256[65];
};

enum fes_dualboot_trial_action {
	FES_TRIAL_ACT_NORMAL = 0,
	FES_TRIAL_ACT_ARM_AND_BOOT = 1,
	FES_TRIAL_ACT_ROLLBACK = 2,
	FES_TRIAL_ACT_BOOT_BACKUP = 3
};

struct fes_dualboot_trial_plan {
	unsigned action;
	unsigned write_trial;
	struct fes_dualboot_trial next_trial;
};

int fes_dualboot_parse_cfg(const char *buf, size_t len,
			   struct fes_dualboot_cfg *out);

int fes_dualboot_encode_cfg(const struct fes_dualboot_cfg *cfg,
			    char *out, size_t cap, size_t *out_len);

int fes_dualboot_parse_trial(const char *buf, size_t len,
			     struct fes_dualboot_trial *out);

int fes_dualboot_encode_trial(const struct fes_dualboot_trial *trial,
			      char *out, size_t cap, size_t *out_len);

void fes_dualboot_plan_tamago_boot(unsigned trial_present,
				   const struct fes_dualboot_trial *trial,
				   struct fes_dualboot_trial_plan *plan);

unsigned fes_dualboot_choose_target(const struct fes_dualboot_cfg *cfg,
				    unsigned cold_ready, char uart_key);

int fes_dualboot_parse_fit(const uint8_t *fit, size_t fit_len,
			   uint64_t fit_phys, unsigned mode,
			   struct fes_dualboot_exec_req *out);

#endif /* FES_DUALBOOT_SELECTOR_H */
