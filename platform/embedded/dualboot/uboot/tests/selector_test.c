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
	const char *good = "# dualboot cfg\r\nformat=1\r\ndefault = tamago \r\nnext=linux\r\n";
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
	assert(fes_dualboot_choose_target(&cfg, 1U, 't') == FES_TARGET_TAMAGO);
	assert(fes_dualboot_choose_target(&cfg, 0U, 't') == FES_TARGET_LINUX);

	/* Invalid configs fail safe to linux default */
	const char *bad_cases[] = {
		"",
		"default=linux\n",
		"format=2\ndefault=linux\n",
		"format=1\ndefault=linux\ndefault=tamago\n",
		"format=1\ndefault=unknown\n",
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
