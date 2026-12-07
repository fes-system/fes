/* SPDX-License-Identifier: GPL-2.0-or-later */
#include <command.h>
#include <console.h>
#include <cpu_func.h>
#include <fs.h>
#include <linux/arm-smccc.h>
#include <linux/delay.h>
#include <linux/kernel.h>
#include <linux/string.h>
#include <linux/types.h>
#include "dualboot_abi.h"
#include "selector.h"

#define FES_DUALBOOT_STAGE_FIT_ADDR 0x88000000UL
#define FES_DUALBOOT_STAGE_REQ_ADDR 0x88FFF000UL
#define FES_DUALBOOT_FIT_MAX_BYTES  (16UL << 20)
#define FES_DUALBOOT_MMC_PART       "0:1"
#define FES_DUALBOOT_CFG_PATH       "FES/BOOT.CFG"
#define FES_DUALBOOT_LINUX_PATH     "FES/LINUX.ITB"
#define FES_DUALBOOT_TAMAGO_PATH    "FES/UPLOAD.BIN"

static int read_fat_file(const char *path, void *dst, loff_t max_len,
			 loff_t *out_len)
{
	loff_t file_size = 0, act = 0;
	if (fs_set_blk_dev("mmc", FES_DUALBOOT_MMC_PART, FS_TYPE_FAT) != 0) {
		return -1;
	}
	if (fs_size(path, &file_size) != 0 || file_size <= 0 ||
	    file_size > max_len) {
		return -1;
	}
	if (fs_set_blk_dev("mmc", FES_DUALBOOT_MMC_PART, FS_TYPE_FAT) != 0) {
		return -1;
	}
	if (fs_read(path, (ulong)dst, 0, file_size, &act) != 0 ||
	    act != file_size) {
		return -1;
	}
	*out_len = act;
	return 0;
}

static char poll_uart_override(unsigned default_target, unsigned cold_ready)
{
	const char *def_name =
		(default_target == FES_TARGET_TAMAGO && cold_ready == 1U) ?
			"tamago" :
			"linux";
	printf("FES dual-boot: cold=%u default=%s — hit 'l' Linux / 't' TamaGo: ",
	       cold_ready, def_name);
	for (unsigned i = 0; i < 200U; i++) {
		if (tstc()) {
			int ch = getchar();
			if (ch == 'l' || ch == 'L' || ch == 't' || ch == 'T') {
				printf("%c\n", ch);
				return (char)ch;
			}
		}
		mdelay(10);
	}
	printf("timeout\n");
	return '\0';
}

static int try_exec_fit(const char *path, unsigned mode)
{
	loff_t fit_len = 0;
	uint8_t *fit_buf = (uint8_t *)(uintptr_t)FES_DUALBOOT_STAGE_FIT_ADDR;
	if (read_fat_file(path, fit_buf, FES_DUALBOOT_FIT_MAX_BYTES,
			  &fit_len) != 0) {
		printf("FES dual-boot: failed to read %s from FAT mmc %s\n",
		       path, FES_DUALBOOT_MMC_PART);
		return -1;
	}

	struct fes_dualboot_exec_req *req =
		(struct fes_dualboot_exec_req *)(uintptr_t)
			FES_DUALBOOT_STAGE_REQ_ADDR;
	if (fes_dualboot_parse_fit(fit_buf, (size_t)fit_len,
				   FES_DUALBOOT_STAGE_FIT_ADDR, mode,
				   req) != 0) {
		printf("FES dual-boot: invalid FIT %s for mode=%u\n", path, mode);
		return -1;
	}

	flush_dcache_all();
	dcache_disable();
	icache_disable();

	struct arm_smccc_res res;
	arm_smccc_smc(FES_DUALBOOT_SMC_EXEC,
		      (unsigned long)FES_DUALBOOT_STAGE_REQ_ADDR,
		      0, 0, 0, 0, 0, 0, &res);
	printf("FES dual-boot: EL3 exec returned err=%lu for %s\n", res.a0, path);
	return -1;
}

static int do_fesdualboot(struct cmd_tbl *cmdtp, int flag, int argc,
			  char *const argv[])
{
	(void)cmdtp;
	(void)flag;
	(void)argc;
	(void)argv;

	struct arm_smccc_res res;
	arm_smccc_smc(FES_DUALBOOT_SMC_QUERY, 0, 0, 0, 0, 0, 0, 0, &res);
	if (res.a0 != 0 || (uint32_t)(res.a1 & 0xffffffffUL) != FES_DUALBOOT_MAGIC) {
		printf("FES dual-boot: EL3 trampoline query failed\n");
		return CMD_RET_FAILURE;
	}
	unsigned cold_ready = (unsigned)res.a2;
	unsigned boot_kind = (unsigned)res.a3;
	printf("FES dual-boot: query ok abi=%lu cold_ready=%u boot_kind=%u\n",
	       (res.a1 >> 32) & 0xffffffffUL, cold_ready, boot_kind);

	struct fes_dualboot_cfg cfg;
	char cfg_buf[FES_DUALBOOT_CFG_MAX_BYTES + 1U];
	loff_t cfg_len = 0;
	if (read_fat_file(FES_DUALBOOT_CFG_PATH, cfg_buf,
			  FES_DUALBOOT_CFG_MAX_BYTES, &cfg_len) == 0) {
		cfg_buf[cfg_len] = '\0';
		if (fes_dualboot_parse_cfg(cfg_buf, (size_t)cfg_len, &cfg) != 0) {
			printf("FES dual-boot: invalid %s, defaulting to linux\n",
			       FES_DUALBOOT_CFG_PATH);
		}
	} else {
		fes_dualboot_parse_cfg(NULL, 0, &cfg);
	}

	unsigned initial_choice = fes_dualboot_choose_target(&cfg, cold_ready, '\0');
	char key = poll_uart_override(initial_choice, cold_ready);
	unsigned target = fes_dualboot_choose_target(&cfg, cold_ready, key);

	if (target == FES_TARGET_TAMAGO) {
		printf("FES dual-boot: attempting tamago (%s)\n",
		       FES_DUALBOOT_TAMAGO_PATH);
		try_exec_fit(FES_DUALBOOT_TAMAGO_PATH, FES_DUALBOOT_MODE_TAMAGO);
		printf("FES dual-boot: falling back to linux\n");
	} else if (cold_ready == 0 &&
		   ((cfg.valid && (cfg.next_target == FES_TARGET_TAMAGO ||
				   cfg.default_target == FES_TARGET_TAMAGO)) ||
		    key == 't' || key == 'T')) {
		printf("FES dual-boot: non-cold reset, forcing linux fallback\n");
	}

	printf("FES dual-boot: launching linux (%s)\n", FES_DUALBOOT_LINUX_PATH);
	try_exec_fit(FES_DUALBOOT_LINUX_PATH, FES_DUALBOOT_MODE_LINUX);
	printf("FES dual-boot: fatal error — unable to launch either OS\n");
	return CMD_RET_FAILURE;
}

U_BOOT_CMD(fesdualboot, 1, 0, do_fesdualboot,
	   "Select and launch FES Linux or TamaGo via EL3 dual-boot trampoline",
	   "");
