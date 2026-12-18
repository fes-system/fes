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
#define FES_DUALBOOT_STAGE_REQ_ADDR 0x89000000UL
#define FES_DUALBOOT_FIT_MAX_BYTES  (16UL << 20)
#define FES_DUALBOOT_MMC_PART       "0:1"
#define FES_DUALBOOT_CFG_PATH       "FES/BOOT.CFG"
#define FES_DUALBOOT_TRIAL_PATH     "FES/TRIAL.CFG"
#define FES_DUALBOOT_LINUX_PATH     "FES/LINUX.ITB"
#define FES_DUALBOOT_TAMAGO_PATH    "FES/UPLOAD.BIN"
#define FES_DUALBOOT_BACKUP_PATH    "FES/UPLOAD.BAK"
#define FES_DUALBOOT_SPLASH_PATH    "splash.rbf"

static int fat_file_exists(const char *path)
{
	if (fs_set_blk_dev("mmc", FES_DUALBOOT_MMC_PART, FS_TYPE_FAT) != 0) {
		return 0;
	}
	return fs_exists(path) == 1 ? 1 : 0;
}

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

static int write_fat_file(const char *path, const void *src, loff_t len)
{
	loff_t act = 0;
	if (fs_set_blk_dev("mmc", FES_DUALBOOT_MMC_PART, FS_TYPE_FAT) != 0) {
		return -1;
	}
	if (fs_write(path, (ulong)src, 0, len, &act) != 0 || act != len) {
		return -1;
	}
	return 0;
}

static int write_trial_file(const struct fes_dualboot_trial *trial)
{
	char trial_buf[FES_DUALBOOT_TRIAL_MAX_BYTES + 1U];
	size_t trial_len = 0U;
	if (fes_dualboot_encode_trial(trial, trial_buf, sizeof(trial_buf),
				      &trial_len) != 0) {
		return -1;
	}
	return write_fat_file(FES_DUALBOOT_TRIAL_PATH, trial_buf,
			      (loff_t)trial_len);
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

static void launch_tamago_with_trial(void)
{
	struct fes_dualboot_trial trial;
	memset(&trial, 0, sizeof(trial));
	unsigned trial_present = fat_file_exists(FES_DUALBOOT_TRIAL_PATH) ? 1U : 0U;
	if (trial_present) {
		char trial_buf[FES_DUALBOOT_TRIAL_MAX_BYTES + 1U];
		loff_t trial_len = 0;
		if (read_fat_file(FES_DUALBOOT_TRIAL_PATH, trial_buf,
				  FES_DUALBOOT_TRIAL_MAX_BYTES,
				  &trial_len) == 0) {
			trial_buf[trial_len] = '\0';
			if (fes_dualboot_parse_trial(trial_buf, (size_t)trial_len,
						     &trial) != 0) {
				printf("FES dual-boot: invalid %s\n",
				       FES_DUALBOOT_TRIAL_PATH);
			}
		} else {
			printf("FES dual-boot: unreadable %s\n",
			       FES_DUALBOOT_TRIAL_PATH);
		}
	}

	struct fes_dualboot_trial_plan plan;
	fes_dualboot_plan_tamago_boot(trial_present, &trial, &plan);

	if (plan.action == FES_TRIAL_ACT_NORMAL) {
		printf("FES dual-boot: attempting tamago (%s)\n",
		       FES_DUALBOOT_TAMAGO_PATH);
		try_exec_fit(FES_DUALBOOT_TAMAGO_PATH, FES_DUALBOOT_MODE_TAMAGO);
		return;
	}

	if (plan.action == FES_TRIAL_ACT_ARM_AND_BOOT) {
		if (write_trial_file(&plan.next_trial) != 0) {
			printf("FES dual-boot: failed to persist armed trial %s — rolling back to %s\n",
			       FES_DUALBOOT_TRIAL_PATH,
			       FES_DUALBOOT_BACKUP_PATH);
			try_exec_fit(FES_DUALBOOT_BACKUP_PATH,
				     FES_DUALBOOT_MODE_TAMAGO);
			return;
		}
		printf("FES dual-boot: arming tamago trial (attempts_left=%u)\n",
		       plan.next_trial.attempts);
		printf("FES dual-boot: attempting tamago (%s)\n",
		       FES_DUALBOOT_TAMAGO_PATH);
		try_exec_fit(FES_DUALBOOT_TAMAGO_PATH, FES_DUALBOOT_MODE_TAMAGO);
		if (!fat_file_exists(FES_DUALBOOT_BACKUP_PATH)) {
			printf("FES dual-boot: trial payload rejected and rollback backup %s missing — falling back to linux\n",
			       FES_DUALBOOT_BACKUP_PATH);
			return;
		}
		plan.next_trial.state = FES_TRIAL_ROLLED_BACK;
		plan.next_trial.attempts = 0U;
		if (write_trial_file(&plan.next_trial) != 0) {
			printf("FES dual-boot: warning: failed to write rollback state to %s\n",
			       FES_DUALBOOT_TRIAL_PATH);
		}
		printf("FES dual-boot: trial payload rejected — rolling back to %s\n",
		       FES_DUALBOOT_BACKUP_PATH);
		try_exec_fit(FES_DUALBOOT_BACKUP_PATH, FES_DUALBOOT_MODE_TAMAGO);
		return;
	}

	if (plan.action == FES_TRIAL_ACT_ROLLBACK) {
		if (!fat_file_exists(FES_DUALBOOT_BACKUP_PATH)) {
			printf("FES dual-boot: unconfirmed/invalid tamago trial and rollback backup %s missing — falling back to linux\n",
			       FES_DUALBOOT_BACKUP_PATH);
			return;
		}
		if (plan.write_trial && write_trial_file(&plan.next_trial) != 0) {
			printf("FES dual-boot: warning: failed to write rollback state to %s\n",
			       FES_DUALBOOT_TRIAL_PATH);
		}
		printf("FES dual-boot: unconfirmed/invalid tamago trial — rolling back to %s\n",
		       FES_DUALBOOT_BACKUP_PATH);
		try_exec_fit(FES_DUALBOOT_BACKUP_PATH, FES_DUALBOOT_MODE_TAMAGO);
		return;
	}

	if (fat_file_exists(FES_DUALBOOT_BACKUP_PATH)) {
		printf("FES dual-boot: trial already rolled back — booting %s\n",
		       FES_DUALBOOT_BACKUP_PATH);
		try_exec_fit(FES_DUALBOOT_BACKUP_PATH, FES_DUALBOOT_MODE_TAMAGO);
		return;
	}
	printf("FES dual-boot: rollback backup already promoted — booting %s\n",
	       FES_DUALBOOT_TAMAGO_PATH);
	try_exec_fit(FES_DUALBOOT_TAMAGO_PATH, FES_DUALBOOT_MODE_TAMAGO);
}

static void try_load_splash(void)
{
	if (!fat_file_exists(FES_DUALBOOT_SPLASH_PATH)) {
		return;
	}
	loff_t splash_len = 0;
	if (read_fat_file(FES_DUALBOOT_SPLASH_PATH,
			  (void *)(uintptr_t)FES_DUALBOOT_STAGE_FIT_ADDR,
			  FES_DUALBOOT_SPLASH_MAX_BYTES, &splash_len) != 0) {
		printf("FES dual-boot: warning: failed to read %s from FAT mmc %s\n",
		       FES_DUALBOOT_SPLASH_PATH, FES_DUALBOOT_MMC_PART);
		return;
	}
	if (splash_len < 4 || (splash_len & 3) != 0) {
		printf("FES dual-boot: warning: invalid %s size (%llu bytes)\n",
		       FES_DUALBOOT_SPLASH_PATH,
		       (unsigned long long)splash_len);
		return;
	}
	flush_dcache_all();

	struct arm_smccc_res res;
	arm_smccc_smc(FES_DUALBOOT_SMC_SPLASH,
		      (unsigned long)FES_DUALBOOT_STAGE_FIT_ADDR,
		      (unsigned long)splash_len, 0, 0, 0, 0, 0, &res);
	if (res.a0 == 0) {
		printf("FES dual-boot: loaded %s (%llu bytes)\n",
		       FES_DUALBOOT_SPLASH_PATH,
		       (unsigned long long)splash_len);
	} else {
		printf("FES dual-boot: warning: %s load failed (err=%lu)\n",
		       FES_DUALBOOT_SPLASH_PATH, res.a0);
	}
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

	try_load_splash();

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
	int warm_tamago_requested =
		cold_ready == 0 &&
		((cfg.valid && (cfg.next_target == FES_TARGET_TAMAGO ||
				cfg.default_target == FES_TARGET_TAMAGO)) ||
		 key == 't' || key == 'T');

	if (cfg.valid && cfg.next_target != FES_TARGET_NONE) {
		struct fes_dualboot_cfg cleared = cfg;
		cleared.next_target = FES_TARGET_NONE;
		char enc_buf[FES_DUALBOOT_CFG_MAX_BYTES + 1U];
		size_t enc_len = 0U;
		if (fes_dualboot_encode_cfg(&cleared, enc_buf, sizeof(enc_buf),
					    &enc_len) == 0 &&
		    write_fat_file(FES_DUALBOOT_CFG_PATH, enc_buf,
				   (loff_t)enc_len) == 0) {
			printf("FES dual-boot: cleared one-shot next in %s\n",
			       FES_DUALBOOT_CFG_PATH);
		} else {
			printf("FES dual-boot: warning: failed to clear next in %s\n",
			       FES_DUALBOOT_CFG_PATH);
		}
	}

	if (target == FES_TARGET_TAMAGO) {
		launch_tamago_with_trial();
		printf("FES dual-boot: falling back to linux\n");
	} else if (warm_tamago_requested) {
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
