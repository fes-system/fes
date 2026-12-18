/* SPDX-License-Identifier: BSD-3-Clause */
#ifndef FES_DUALBOOT_TRAMPOLINE_SPLASH_H
#define FES_DUALBOOT_TRAMPOLINE_SPLASH_H

#include "dualboot_abi.h"
#include <stdint.h>

#define FES_SPLASH_MBOX_BASE         0x10A30000UL
#define FES_SPLASH_RSTMGR_BRGMODRST  0x10D1102CUL
#define FES_SPLASH_SYSMGR_POR1       0x10D1225CUL
#define FES_SPLASH_SYSMGR_AR_REMAP   0x10D12280UL
#define FES_SPLASH_SYSMGR_AW_REMAP   0x10D12284UL
#define FES_SPLASH_DRAM_BASE         0x80000000ULL

#define FES_SPLASH_MBOX_CIN          0x00UL
#define FES_SPLASH_MBOX_ROUT         0x04UL
#define FES_SPLASH_MBOX_URG          0x08UL
#define FES_SPLASH_MBOX_INT          0x0CUL
#define FES_SPLASH_MBOX_COUT         0x20UL
#define FES_SPLASH_MBOX_RIN          0x24UL
#define FES_SPLASH_MBOX_STATUS       0x2CUL
#define FES_SPLASH_MBOX_CMD_BUFFER   0x40UL
#define FES_SPLASH_MBOX_RESP_BUFFER  0xC0UL
#define FES_SPLASH_MBOX_DB_TO_SDM    0x400UL
#define FES_SPLASH_MBOX_DB_FROM_SDM  0x480UL

#define FES_SPLASH_MBOX_CMD_SIZE     32U
#define FES_SPLASH_MBOX_RESP_SIZE    16U

#define FES_SPLASH_MBOX_CMD_RESTART          0x02U
#define FES_SPLASH_MBOX_CMD_CANCEL           0x03U
#define FES_SPLASH_MBOX_CMD_RECONFIG         0x06U
#define FES_SPLASH_MBOX_CMD_RECONFIG_DATA    0x08U
#define FES_SPLASH_MBOX_CMD_RECONFIG_STATUS  0x09U
#define FES_SPLASH_MBOX_CMD_FPGA_CONFIG_COMP 0x45U

#define FES_SPLASH_MBOX_CLIENT_ATF   0x1U
#define FES_SPLASH_MBOX_JOB_SYNC     0xFU
#define FES_SPLASH_MBOX_STATUS_UA    (1U << 8)

#define FES_SPLASH_CFGSTAT_IDLE        0x00000000U
#define FES_SPLASH_CFGSTAT_CONFIG      0x10000000U
#define FES_SPLASH_CFGSTAT_VAB_PREAUTH 0x20000000U
#define FES_SPLASH_PIN_NSTATUS         (1U << 31)
#define FES_SPLASH_SOFT_CONF_DONE      (1U << 0)
#define FES_SPLASH_SOFT_INIT_DONE      (1U << 1)
#define FES_SPLASH_SOFT_SEU_ERR        (1U << 3)

struct fes_dualboot_sdm_io {
	void *ctx;
	uint32_t (*read32)(void *ctx, uintptr_t addr);
	void (*write32)(void *ctx, uintptr_t addr, uint32_t val);
	void (*barrier)(void *ctx);
	void (*wait_10us)(void *ctx);
};

/* Load an HPS-first pure-FPGA splash .core.rbf from staged DDR via Agilex 5 SDM. */
unsigned fes_dualboot_load_splash(uint64_t addr,
				    uint64_t size,
				    const struct fes_dualboot_sdm_io *io);

#endif /* FES_DUALBOOT_TRAMPOLINE_SPLASH_H */
