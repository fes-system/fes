/* SPDX-License-Identifier: BSD-3-Clause */
#include "selector.h"
#include <assert.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static void test_boot_cfg_parser_and_chooser(void)
{
	struct fes_dualboot_cfg cfg;

	/* Valid canonical config with comments and CRLF */
	const char *good = "# dualboot cfg\r\nformat=1\r\ndefault = fesos \r\nnext=linux\r\n";
	assert(fes_dualboot_parse_cfg(good, strlen(good), &cfg) == 0);
	assert(cfg.valid == 1U);
	assert(cfg.default_target == FES_TARGET_TAMAGO);
	assert(cfg.next_target == FES_TARGET_LINUX);

	/* Next overrides default when cold_ready=1, coerced to linux on warm reset */
	assert(fes_dualboot_choose_target(&cfg, 1U, '\0') == FES_TARGET_LINUX);
	cfg.next_target = FES_TARGET_NONE;
	assert(fes_dualboot_choose_target(&cfg, 1U, '\0') == FES_TARGET_TAMAGO);
	assert(fes_dualboot_choose_target(&cfg, 0U, '\0') == FES_TARGET_LINUX);

	/* UART override */
	assert(fes_dualboot_choose_target(&cfg, 1U, 'l') == FES_TARGET_LINUX);
	assert(fes_dualboot_choose_target(&cfg, 1U, 'L') == FES_TARGET_LINUX);
	cfg.default_target = FES_TARGET_LINUX;
	assert(fes_dualboot_choose_target(&cfg, 1U, 'f') == FES_TARGET_TAMAGO);
	assert(fes_dualboot_choose_target(&cfg, 0U, 'f') == FES_TARGET_LINUX);

	/* Invalid configs fail safe to linux default */
	const char *bad_cases[] = {
		"",
		"default=linux\n",
		"format=2\ndefault=linux\n",
		"format=1\ndefault=linux\ndefault=fesos\n",
		"format=1\ndefault=unknown\n",
		"format=1\ndefault=tamago\n",
		"format=1\ndefault=linux\nextra=1\n",
		"format=1\ndefault=linux\nnext=bad\n",
	};
	for (size_t i = 0; i < sizeof(bad_cases) / sizeof(bad_cases[0]); i++) {
		assert(fes_dualboot_parse_cfg(bad_cases[i], strlen(bad_cases[i]), &cfg) != 0);
		assert(cfg.valid == 0U);
		assert(cfg.default_target == FES_TARGET_LINUX);
		assert(fes_dualboot_choose_target(&cfg, 1U, '\0') == FES_TARGET_LINUX);
	}

	/* Oversized config rejected */
	char big[300];
	memset(big, ' ', sizeof(big));
	assert(fes_dualboot_parse_cfg(big, 257U, &cfg) != 0);

	/* Canonical config encoder round-trip and validation */
	char enc[FES_DUALBOOT_CFG_MAX_BYTES + 1U];
	size_t enc_len = 0U;
	cfg.valid = 1U;
	cfg.default_target = FES_TARGET_TAMAGO;
	cfg.next_target = FES_TARGET_NONE;
	assert(fes_dualboot_encode_cfg(&cfg, enc, sizeof(enc), &enc_len) == 0);
	assert(strcmp(enc, "format=1\ndefault=fesos\nnext=\n") == 0);
	assert(enc_len == strlen(enc));
	struct fes_dualboot_cfg rt;
	assert(fes_dualboot_parse_cfg(enc, enc_len, &rt) == 0);
	assert(rt.default_target == FES_TARGET_TAMAGO);
	assert(rt.next_target == FES_TARGET_NONE);

	cfg.next_target = FES_TARGET_TAMAGO;
	assert(fes_dualboot_encode_cfg(&cfg, enc, sizeof(enc), &enc_len) == 0);
	assert(strcmp(enc, "format=1\ndefault=fesos\nnext=fesos\n") == 0);

	/* Small output buffer and invalid targets rejected */
	assert(fes_dualboot_encode_cfg(&cfg, enc, 10U, &enc_len) != 0);
	cfg.default_target = FES_TARGET_NONE;
	assert(fes_dualboot_encode_cfg(&cfg, enc, sizeof(enc), &enc_len) != 0);
	cfg.default_target = FES_TARGET_LINUX;
	cfg.next_target = 99U;
	assert(fes_dualboot_encode_cfg(&cfg, enc, sizeof(enc), &enc_len) != 0);
}

static void test_trial_parser_encoder_and_planner(void)
{
	const char *sha =
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef";
	char valid_buf[FES_DUALBOOT_TRIAL_MAX_BYTES + 1U];
	struct fes_dualboot_trial trial, rt;
	char enc[FES_DUALBOOT_TRIAL_MAX_BYTES + 1U];
	size_t enc_len = 0U;

	/* Valid pending trial with comments and CRLF */
	snprintf(valid_buf, sizeof(valid_buf),
		 "# trial\r\nformat=1\r\nstate=pending\r\nattempts=1\r\nsha256=%s\r\n",
		 sha);
	assert(fes_dualboot_parse_trial(valid_buf, strlen(valid_buf), &trial) == 0);
	assert(trial.valid == 1U);
	assert(trial.state == FES_TRIAL_PENDING);
	assert(trial.attempts == 1U);
	assert(strcmp(trial.sha256, sha) == 0);

	assert(fes_dualboot_encode_trial(&trial, enc, sizeof(enc), &enc_len) == 0);
	assert(fes_dualboot_parse_trial(enc, enc_len, &rt) == 0);
	assert(rt.state == FES_TRIAL_PENDING && rt.attempts == 1U);
	assert(strcmp(rt.sha256, sha) == 0);

	/* Planner: absent trial -> normal boot */
	struct fes_dualboot_trial_plan plan;
	fes_dualboot_plan_tamago_boot(0U, NULL, &plan);
	assert(plan.action == FES_TRIAL_ACT_NORMAL);
	assert(plan.write_trial == 0U);

	/* Planner: corrupt/unreadable present trial -> rollback without overwrite */
	struct fes_dualboot_trial invalid_t;
	memset(&invalid_t, 0, sizeof(invalid_t));
	fes_dualboot_plan_tamago_boot(1U, &invalid_t, &plan);
	assert(plan.action == FES_TRIAL_ACT_ROLLBACK);
	assert(plan.write_trial == 0U);

	/* Planner: pending(attempts=1) -> arm_and_boot(armed, attempts=0) */
	fes_dualboot_plan_tamago_boot(1U, &trial, &plan);
	assert(plan.action == FES_TRIAL_ACT_ARM_AND_BOOT);
	assert(plan.write_trial == 1U);
	assert(plan.next_trial.state == FES_TRIAL_ARMED);
	assert(plan.next_trial.attempts == 0U);
	assert(strcmp(plan.next_trial.sha256, sha) == 0);

	/* Next boot with armed(attempts=0) -> rollback(rolled_back, attempts=0) */
	struct fes_dualboot_trial armed0 = plan.next_trial;
	fes_dualboot_plan_tamago_boot(1U, &armed0, &plan);
	assert(plan.action == FES_TRIAL_ACT_ROLLBACK);
	assert(plan.write_trial == 1U);
	assert(plan.next_trial.state == FES_TRIAL_ROLLED_BACK);
	assert(plan.next_trial.attempts == 0U);

	/* Next boot with rolled_back -> boot_backup without rewrite */
	struct fes_dualboot_trial rb = plan.next_trial;
	fes_dualboot_plan_tamago_boot(1U, &rb, &plan);
	assert(plan.action == FES_TRIAL_ACT_BOOT_BACKUP);
	assert(plan.write_trial == 0U);

	/* Multi-attempt: pending(2) -> armed(1) -> armed(0) -> rolled_back */
	trial.attempts = 2U;
	fes_dualboot_plan_tamago_boot(1U, &trial, &plan);
	assert(plan.action == FES_TRIAL_ACT_ARM_AND_BOOT);
	assert(plan.next_trial.state == FES_TRIAL_ARMED && plan.next_trial.attempts == 1U);
	fes_dualboot_plan_tamago_boot(1U, &plan.next_trial, &plan);
	assert(plan.action == FES_TRIAL_ACT_ARM_AND_BOOT);
	assert(plan.next_trial.state == FES_TRIAL_ARMED && plan.next_trial.attempts == 0U);
	fes_dualboot_plan_tamago_boot(1U, &plan.next_trial, &plan);
	assert(plan.action == FES_TRIAL_ACT_ROLLBACK);
	assert(plan.next_trial.state == FES_TRIAL_ROLLED_BACK);

	/* Invalid trial payloads rejected */
	char bad1[256], bad2[256], bad3[256], bad4[256], bad5[256], bad6[256];
	snprintf(bad1, sizeof(bad1), "format=2\nstate=pending\nattempts=1\nsha256=%s\n", sha);
	snprintf(bad2, sizeof(bad2), "format=1\nstate=pending\nattempts=0\nsha256=%s\n", sha);
	snprintf(bad3, sizeof(bad3), "format=1\nstate=rolled_back\nattempts=1\nsha256=%s\n", sha);
	snprintf(bad4, sizeof(bad4), "format=1\nstate=armed\nattempts=4\nsha256=%s\n", sha);
	snprintf(bad5, sizeof(bad5), "format=1\nstate=armed\nattempts=1\nsha256=ABCD%s\n", sha + 4);
	snprintf(bad6, sizeof(bad6), "format=1\nstate=armed\nattempts=1\nextra=1\nsha256=%s\n", sha);
	const char *bad_trials[] = { "", bad1, bad2, bad3, bad4, bad5, bad6 };
	for (size_t i = 0U; i < sizeof(bad_trials) / sizeof(bad_trials[0]); i++) {
		assert(fes_dualboot_parse_trial(bad_trials[i], strlen(bad_trials[i]), &trial) != 0);
		assert(trial.valid == 0U);
	}
}

static size_t read_file(const char *path, uint8_t *buf, size_t max_len)
{
	FILE *f = fopen(path, "rb");
	assert(f != NULL);
	size_t n = fread(buf, 1U, max_len, f);
	assert(ferror(f) == 0);
	assert(feof(f) != 0);
	fclose(f);
	return n;
}

static void find_and_corrupt_crc(uint8_t *buf, size_t len)
{
	/* Look for known ATF byte payload pattern 0xAA repeated >= 16 times */
	for (size_t i = 0; i + 16U <= len; i++) {
		size_t j = 0;
		while (j < 16U && buf[i + j] == 0xAAU) {
			j++;
		}
		if (j == 16U) {
			buf[i] ^= 0x01U;
			return;
		}
	}
	assert(0 && "fixture payload marker not found");
}

int main(int argc, char **argv)
{
	test_boot_cfg_parser_and_chooser();
	test_trial_parser_encoder_and_planner();

	if (argc == 4) {
		/* Args: <linux.itb> <tamago.itb> <bad_tamago_no_chain.itb> */
		static uint8_t buf[1024U * 1024U];
		struct fes_dualboot_exec_req req;
		size_t n;

		n = read_file(argv[1], buf, sizeof(buf));
		assert(fes_dualboot_parse_fit(buf, n, 0x88000000ULL,
					      FES_DUALBOOT_MODE_LINUX, &req) == 0);
		assert(req.mode == FES_DUALBOOT_MODE_LINUX);
		assert(req.atf_src > 0x88000000ULL && req.atf_size >= 16U);
		assert(req.uboot_src > 0x88000000ULL && req.uboot_size >= 16U);
		assert(req.fdt_src > 0x88000000ULL && req.fdt_size >= 40U);

		/* Linux FIT must fail when parsed as TamaGo FIT */
		assert(fes_dualboot_parse_fit(buf, n, 0x88000000ULL,
					      FES_DUALBOOT_MODE_TAMAGO, &req) != 0);

		n = read_file(argv[2], buf, sizeof(buf));
		assert(fes_dualboot_parse_fit(buf, n, 0x88000000ULL,
					      FES_DUALBOOT_MODE_TAMAGO, &req) == 0);
		assert(req.mode == FES_DUALBOOT_MODE_TAMAGO);
		assert(req.firmware_ocram == 1U);
		assert(req.entry_src > 0x88000000ULL && req.entry_size >= 16U);
		assert(req.cold_chain[0] == 0x42U);
		assert(req.atf_sha256[0] == 0x55U);
		assert(req.entry_sha256[0] == 0x66U);

		/* Truncated FIT rejected */
		assert(fes_dualboot_parse_fit(buf, n - 4U, 0x88000000ULL,
					      FES_DUALBOOT_MODE_TAMAGO, &req) != 0);

		/* Corrupt payload CRC32 rejected */
		find_and_corrupt_crc(buf, n);
		assert(fes_dualboot_parse_fit(buf, n, 0x88000000ULL,
					      FES_DUALBOOT_MODE_TAMAGO, &req) != 0);

		/* TamaGo FIT without fes,cold-chain rejected */
		n = read_file(argv[3], buf, sizeof(buf));
		assert(fes_dualboot_parse_fit(buf, n, 0x88000000ULL,
					      FES_DUALBOOT_MODE_TAMAGO, &req) != 0);
	}

	printf("selector_test: PASS\n");
	return 0;
}
