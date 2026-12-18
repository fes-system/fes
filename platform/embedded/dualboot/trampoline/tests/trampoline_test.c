/* SPDX-License-Identifier: BSD-3-Clause */
#include "trampoline_core.h"
#include "trampoline_splash.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>

static uint8_t mock_atf[256];
static uint8_t mock_uboot[512];
static uint8_t mock_fdt[128];
static uint8_t mock_entry[384];

static const uint8_t sample_chain[32] = {
	0x10, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88,
	0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x01,
	0x12, 0x23, 0x34, 0x45, 0x56, 0x67, 0x78, 0x89,
	0x9a, 0xab, 0xbc, 0xcd, 0xde, 0xef, 0xf0, 0x02
};

struct mock_hw {
	uint32_t per0;
	uint32_t bridge;
	uint32_t cpus;
	uint32_t release;
	uint32_t cause;
	uint32_t boot_kind;
	uint32_t boot_config;
	uint32_t pch_req;
	uint32_t pch_status;
	uint32_t power[4];
	uint32_t sd_state;
	uint16_t sd_mode;
	uint16_t sd_clock;
	uint32_t sd_int;
	uint32_t sd_signal;
	unsigned writes;
};

static int mock_read(void *ctx, unsigned reg, uint32_t *val)
{
	struct mock_hw *hw = (struct mock_hw *)ctx;
	switch (reg) {
	case FES_COLD_CAUSE: *val = hw->cause; break;
	case FES_COLD_PER0: *val = hw->per0; break;
	case FES_COLD_BRG: *val = hw->bridge; break;
	case FES_COLD_CPUS: *val = hw->cpus; break;
	case FES_COLD_RELEASE: *val = hw->release; break;
	case FES_COLD_BOOT_KIND: *val = hw->boot_kind; break;
	case FES_COLD_CPU0_POWER: *val = hw->power[0]; break;
	case FES_COLD_CPU1_POWER: *val = hw->power[1]; break;
	case FES_COLD_CPU2_POWER: *val = hw->power[2]; break;
	case FES_COLD_CPU3_POWER: *val = hw->power[3]; break;
	case FES_COLD_PCH_REQUEST: *val = hw->pch_req; break;
	case FES_COLD_PCH_STATUS: *val = hw->pch_status; break;
	case FES_COLD_BOOT_CONFIG: *val = hw->boot_config; break;
	case FES_COLD_SD_STATE: *val = hw->sd_state; break;
	case FES_COLD_SD_MODE: *val = hw->sd_mode; break;
	case FES_COLD_SD_CLOCK: *val = hw->sd_clock; break;
	default: return -1;
	}
	return 0;
}

static int mock_write(void *ctx, unsigned reg, uint32_t val)
{
	struct mock_hw *hw = (struct mock_hw *)ctx;
	hw->writes++;
	switch (reg) {
	case FES_COLD_PER0: hw->per0 |= val; break;
	case FES_COLD_SD_CLOCK: hw->sd_clock = (uint16_t)val; break;
	case FES_COLD_SD_INT: hw->sd_int = val; break;
	case FES_COLD_SD_SIGNAL: hw->sd_signal = val; break;
	default: return -1;
	}
	return 0;
}

static void mock_noop(void *ctx) { (void)ctx; }

static struct mock_hw make_cold_hw(void)
{
	struct mock_hw hw;
	memset(&hw, 0, sizeof(hw));
	hw.cause = 0x1U;
	hw.per0 = FES_NANO_COLD_UNUSED; /* SD bit7 released by PIO SPL */
	hw.bridge = 0xfU;
	hw.cpus = 0xeU;
	hw.release = 0x0U;
	hw.boot_kind = 2U; /* cold reset */
	hw.power[0] = 1U;
	hw.pch_req = 0x2U;
	hw.pch_status = 0x2U;
	hw.boot_config = 0U;
	hw.sd_state = 0U;
	hw.sd_mode = 0U; /* PIO, DMA bit0 clear */
	hw.sd_clock = 0x7U;
	return hw;
}

static struct fes_dualboot_exec_req valid_tamago_req(void)
{
	struct fes_dualboot_exec_req req;
	memset(&req, 0, sizeof(req));
	req.magic = FES_DUALBOOT_MAGIC;
	req.version = FES_DUALBOOT_ABI_VERSION;
	req.mode = FES_DUALBOOT_MODE_TAMAGO;
	req.firmware_ocram = 1U;
	req.atf_src = 0x88000000ULL;
	req.atf_size = sizeof(mock_atf);
	req.uboot_src = 0x88010000ULL;
	req.uboot_size = sizeof(mock_uboot);
	req.fdt_src = 0x88020000ULL;
	req.fdt_size = sizeof(mock_fdt);
	req.entry_src = 0x88030000ULL;
	req.entry_size = sizeof(mock_entry);
	memcpy(req.cold_chain, sample_chain, 32U);
	fes_dualboot_sha256(mock_atf, sizeof(mock_atf), req.atf_sha256);
	fes_dualboot_sha256(mock_entry, sizeof(mock_entry), req.entry_sha256);
	return req;
}

static void test_sha256_abc(void)
{
	static const uint8_t want[32] = {
		0xba, 0x78, 0x16, 0xbf, 0x8f, 0x01, 0xcf, 0xea,
		0x41, 0x41, 0x40, 0xde, 0x5d, 0xae, 0x22, 0x23,
		0xb0, 0x03, 0x61, 0xa3, 0x96, 0x17, 0x7a, 0x9c,
		0xb4, 0x10, 0xff, 0x61, 0xf2, 0x00, 0x15, 0xad
	};
	uint8_t got[32];
	fes_dualboot_sha256((const uint8_t *)"abc", 3U, got);
	assert(memcmp(got, want, 32U) == 0);
}

static void test_owner_seed(void)
{
	uint64_t seed = fes_dualboot_owner_seed_from_chain(sample_chain);
	assert(seed == 0x1022334455667789ULL);
}

static void test_validate_exec_req_cases(void)
{
	struct fes_dualboot_exec_req req = valid_tamago_req();
	assert(fes_dualboot_validate_exec_req(&req, 1U, 0xd00dfeedU) == 0);

	/* Warm reset rejects TamaGo cleanly, permits Linux. */
	assert(fes_dualboot_validate_exec_req(&req, 0U, 0xd00dfeedU) ==
	       FES_DUALBOOT_ERR_NOT_COLD);
	struct fes_dualboot_exec_req linux_req = req;
	linux_req.mode = FES_DUALBOOT_MODE_LINUX;
	linux_req.entry_src = 0;
	linux_req.entry_size = 0;
	memset(linux_req.cold_chain, 0, 32U);
	assert(fes_dualboot_validate_exec_req(&linux_req, 0U, 0xd00dfeedU) == 0);

	/* Bad FDT magic */
	assert(fes_dualboot_validate_exec_req(&req, 1U, 0x12345678U) ==
	       FES_DUALBOOT_ERR_INVALID);

	/* Staging overlapping entry destination 0x96080000 */
	struct fes_dualboot_exec_req bad = req;
	bad.uboot_src = 0x96090000ULL;
	assert(fes_dualboot_validate_exec_req(&bad, 1U, 0xd00dfeedU) ==
	       FES_DUALBOOT_ERR_RANGE);

	/* Staging outside stage window */
	bad = req;
	bad.atf_src = 0x80000000ULL;
	assert(fes_dualboot_validate_exec_req(&bad, 1U, 0xd00dfeedU) ==
	       FES_DUALBOOT_ERR_RANGE);

	/* All-zero chain rejected */
	bad = req;
	memset(bad.cold_chain, 0, 32U);
	assert(fes_dualboot_validate_exec_req(&bad, 1U, 0xd00dfeedU) ==
	       FES_DUALBOOT_ERR_INVALID);
}

static void test_prepare_tamago_and_corrupt_hash_preserves_hw(void)
{
	for (size_t i = 0; i < sizeof(mock_atf); i++) mock_atf[i] = (uint8_t)(i * 3U + 1U);
	for (size_t i = 0; i < sizeof(mock_uboot); i++) mock_uboot[i] = (uint8_t)(i ^ 0x5aU);
	for (size_t i = 0; i < sizeof(mock_fdt); i++) mock_fdt[i] = (uint8_t)(i + 7U);
	for (size_t i = 0; i < sizeof(mock_entry); i++) mock_entry[i] = (uint8_t)(i * 5U + 2U);

	struct mock_hw hw = make_cold_hw();
	struct fes_nano_cold cold;
	memset(&cold, 0, sizeof(cold));
	static const uint8_t placeholder[32] = {1};
	struct fes_nano_cold_io io = {&hw, mock_read, mock_write, mock_noop, mock_noop};
	assert(fes_nano_cold_begin(&cold, io, placeholder, 1ULL, 1ULL, 0U) == 0);

	/* Corrupt entry SHA-256: must fail BEFORE any MMIO write occurs! */
	struct fes_dualboot_exec_req bad = valid_tamago_req();
	bad.entry_sha256[0] ^= 0xffU;
	struct fes_nano_cold_record out;
	memset(&out, 0, sizeof(out));
	assert(fes_dualboot_prepare_tamago(&bad, 1U, 0xd00dfeedU,
					   mock_atf, mock_entry, 0x123456ULL,
					   &cold, &out) == FES_DUALBOOT_ERR_HASH);
	assert(hw.writes == 0U);
	assert(hw.per0 == FES_NANO_COLD_UNUSED);

	/* Valid preparation finishes cold handshake & updates chain + owner/epoch. */
	struct fes_dualboot_exec_req good = valid_tamago_req();
	assert(fes_dualboot_prepare_tamago(&good, 1U, 0xd00dfeedU,
					   mock_atf, mock_entry, 0x123456ULL,
					   &cold, &out) == 0);
	assert(hw.writes > 0U);
	assert((out.last.per0 & FES_NANO_MASTER_RESET) == FES_NANO_MASTER_RESET);
	assert(memcmp(out.boot.chain, sample_chain, 32U) == 0);
	assert(out.boot.epoch == 0x123457ULL);
	assert(out.boot.owner == ((0x1022334455667789ULL ^ 0x123457ULL) | 1ULL));
	assert(out.checksum == fes_nano_cold_checksum(&out));
	assert(out.flags == FES_NANO_COLD_FLAGS);
}

static void test_live_sdm_cold_reboot_snapshot(void)
{
	/* Exact register snapshot observed on J8G under stock QSPI SPL after PSCI cold reboot:
	 * STAT[25:24]=csdaprst|debugrst + STAT[2]=sdmlastporrst + STAT[0]=sdmcoldrst (0x03000005),
	 * with Selector U-Boot's PIO SDHCI read clearing SD_MODE DMA bit 0 before EXEC. */
	struct mock_hw hw;
	memset(&hw, 0, sizeof(hw));
	hw.cause = 0x03000005U;
	hw.per0 = 0xff7fbf3fU;
	hw.bridge = 0x0000000fU;
	hw.cpus = 0x0000000fU;
	hw.release = 0x00000000U;
	hw.boot_kind = 2U;
	hw.boot_config = 0x0070021eU;
	hw.pch_req = 0x00000023U;
	hw.pch_status = 0x00000023U;
	hw.power[0] = 0x90000021U;
	hw.sd_state = 0x01f700f0U;
	hw.sd_mode = 0x0012U;
	hw.sd_clock = 0x0207U;

	static const uint8_t placeholder[32] = {1};
	struct fes_nano_cold cold;
	memset(&cold, 0, sizeof(cold));
	struct fes_nano_cold_io io = {&hw, mock_read, mock_write, mock_noop, mock_noop};
	assert(fes_nano_cold_begin(&cold, io, placeholder, 1ULL, 1ULL, 0U) == 0);

	struct fes_dualboot_exec_req req = valid_tamago_req();
	struct fes_nano_cold_record out;
	memset(&out, 0, sizeof(out));
	assert(fes_dualboot_prepare_tamago(&req, 1U, 0xd00dfeedU,
					   mock_atf, mock_entry, 0x223456ULL,
					   &cold, &out) == 0);

	struct fes_nano_cold bl31;
	memset(&bl31, 0, sizeof(bl31));
	assert(fes_nano_cold_consume(&bl31, &out, io, sample_chain,
				     out.boot.owner) == 0);

	/* Warm reset (STAT[1]=sdmwarmrst) and L4WD reset (STAT[16]=l4wd0rst) stay rejected. */
	struct mock_hw warm_hw = hw;
	warm_hw.cause = 0x03000007U;
	memset(&cold, 0, sizeof(cold));
	io.context = &warm_hw;
	assert(fes_nano_cold_begin(&cold, io, placeholder, 1ULL, 1ULL, 0U) < 0);

	struct mock_hw wdt_hw = hw;
	wdt_hw.cause = 0x03010005U;
	memset(&cold, 0, sizeof(cold));
	io.context = &wdt_hw;
	assert(fes_nano_cold_begin(&cold, io, placeholder, 1ULL, 1ULL, 0U) < 0);
}

struct mock_sdm {
	uint32_t brgmodrst;
	uint32_t por1;
	uint32_t ar_remap;
	uint32_t aw_remap;
	uint32_t cin;
	uint32_t cout;
	uint32_t rin;
	uint32_t rout;
	uint32_t urg;
	uint32_t irq_en;
	uint32_t status;
	uint32_t db_to_sdm;
	uint32_t db_from_sdm;
	uint32_t cmd_buf[FES_SPLASH_MBOX_CMD_SIZE];
	uint32_t resp_buf[FES_SPLASH_MBOX_RESP_SIZE];
	uint32_t max_blocks;
	uint32_t bytes_per_block;
	int fail_data_at;
	int fail_status_seu;
	int busy_status_polls;
	uint32_t data_cmds;
	uint32_t data_addrs[16];
	uint32_t data_sizes[16];
	uint32_t cancels;
};

static void sdm_push_resp(struct mock_sdm *m, uint32_t cid, uint32_t jid,
			  uint32_t err, uint32_t len, const uint32_t *words)
{
	uint32_t hdr = ((cid & 0xFU) << 28) | ((jid & 0xFU) << 24) |
		       ((len & 0x7FFU) << 12) | (err & 0x7FFU);
	m->resp_buf[m->rin] = hdr;
	m->rin = (m->rin + 1U) % FES_SPLASH_MBOX_RESP_SIZE;
	for (uint32_t i = 0; i < len; i++) {
		m->resp_buf[m->rin] = words[i];
		m->rin = (m->rin + 1U) % FES_SPLASH_MBOX_RESP_SIZE;
	}
	m->db_from_sdm = 1U;
}

static uint32_t sdm_pop_cmd(struct mock_sdm *m)
{
	uint32_t v = m->cmd_buf[m->cout];
	m->cout = (m->cout + 1U) % FES_SPLASH_MBOX_CMD_SIZE;
	return v;
}

static void sdm_process_doorbell(struct mock_sdm *m)
{
	if (m->urg == FES_SPLASH_MBOX_CMD_RESTART) {
		m->status ^= FES_SPLASH_MBOX_STATUS_UA;
		m->db_from_sdm = 1U;
		return;
	}
	while (m->cout != m->cin) {
		uint32_t hdr = sdm_pop_cmd(m);
		uint32_t cid = (hdr >> 28) & 0xFU;
		uint32_t jid = (hdr >> 24) & 0xFU;
		uint32_t len = (hdr >> 12) & 0x3FFU;
		uint32_t ind = (hdr >> 11) & 1U;
		uint32_t cmd = hdr & 0x7FFU;
		uint32_t args[8] = {0};
		for (uint32_t i = 0; i < len && i < 8U; i++) {
			args[i] = sdm_pop_cmd(m);
		}
		if (cmd == FES_SPLASH_MBOX_CMD_FPGA_CONFIG_COMP) {
			sdm_push_resp(m, cid, jid, 0U, 0U, NULL);
		} else if (cmd == FES_SPLASH_MBOX_CMD_CANCEL) {
			m->cancels++;
			sdm_push_resp(m, cid, jid, 0U, 0U, NULL);
		} else if (cmd == FES_SPLASH_MBOX_CMD_RECONFIG) {
			uint32_t w[2] = {m->max_blocks, m->bytes_per_block};
			sdm_push_resp(m, cid, jid, 0U, 2U, w);
		} else if (cmd == FES_SPLASH_MBOX_CMD_RECONFIG_DATA) {
			assert(ind == 1U && len == 3U && args[0] == (1U << 8));
			if (m->data_cmds < 16U) {
				m->data_addrs[m->data_cmds] = args[1];
				m->data_sizes[m->data_cmds] = args[2];
			}
			m->data_cmds++;
			if (m->fail_data_at >= 0 &&
			    (int)m->data_cmds - 1 == m->fail_data_at) {
				sdm_push_resp(m, cid, jid, 0x10U, 0U, NULL);
			} else {
				sdm_push_resp(m, cid, jid, 0U, 0U, NULL);
			}
		} else if (cmd == FES_SPLASH_MBOX_CMD_RECONFIG_STATUS) {
			uint32_t st[6] = {
				FES_SPLASH_CFGSTAT_IDLE, 0U,
				FES_SPLASH_PIN_NSTATUS,
				FES_SPLASH_SOFT_CONF_DONE | FES_SPLASH_SOFT_INIT_DONE,
				0U, 0U
			};
			if (m->busy_status_polls > 0) {
				m->busy_status_polls--;
				st[0] = FES_SPLASH_CFGSTAT_CONFIG;
				st[3] = 0U;
			} else if (m->fail_status_seu) {
				st[3] |= FES_SPLASH_SOFT_SEU_ERR;
			}
			sdm_push_resp(m, cid, jid, 0U, 6U, st);
		} else {
			assert(0 && "unexpected SDM cmd");
		}
	}
}

static uint32_t sdm_read32(void *ctx, uintptr_t addr)
{
	struct mock_sdm *m = (struct mock_sdm *)ctx;
	if (addr == FES_SPLASH_RSTMGR_BRGMODRST) return m->brgmodrst;
	if (addr == FES_SPLASH_SYSMGR_POR1) return m->por1;
	if (addr == FES_SPLASH_SYSMGR_AR_REMAP) return m->ar_remap;
	if (addr == FES_SPLASH_SYSMGR_AW_REMAP) return m->aw_remap;
	uintptr_t off = addr - FES_SPLASH_MBOX_BASE;
	if (off == FES_SPLASH_MBOX_CIN) return m->cin;
	if (off == FES_SPLASH_MBOX_ROUT) return m->rout;
	if (off == FES_SPLASH_MBOX_COUT) return m->cout;
	if (off == FES_SPLASH_MBOX_RIN) return m->rin;
	if (off == FES_SPLASH_MBOX_STATUS) return m->status;
	if (off == FES_SPLASH_MBOX_DB_FROM_SDM) return m->db_from_sdm;
	if (off >= FES_SPLASH_MBOX_RESP_BUFFER &&
	    off < FES_SPLASH_MBOX_RESP_BUFFER + FES_SPLASH_MBOX_RESP_SIZE * 4U) {
		return m->resp_buf[(off - FES_SPLASH_MBOX_RESP_BUFFER) / 4U];
	}
	assert(0 && "unexpected sdm read32");
	return 0U;
}

static void sdm_write32(void *ctx, uintptr_t addr, uint32_t val)
{
	struct mock_sdm *m = (struct mock_sdm *)ctx;
	if (addr == FES_SPLASH_SYSMGR_AR_REMAP) { m->ar_remap = val; return; }
	if (addr == FES_SPLASH_SYSMGR_AW_REMAP) { m->aw_remap = val; return; }
	uintptr_t off = addr - FES_SPLASH_MBOX_BASE;
	if (off == FES_SPLASH_MBOX_CIN) { m->cin = val; return; }
	if (off == FES_SPLASH_MBOX_ROUT) { m->rout = val; return; }
	if (off == FES_SPLASH_MBOX_URG) { m->urg = val; return; }
	if (off == FES_SPLASH_MBOX_INT) { m->irq_en = val; return; }
	if (off == FES_SPLASH_MBOX_DB_FROM_SDM) { m->db_from_sdm = val; return; }
	if (off == FES_SPLASH_MBOX_DB_TO_SDM) {
		m->db_to_sdm = val;
		sdm_process_doorbell(m);
		return;
	}
	if (off >= FES_SPLASH_MBOX_CMD_BUFFER &&
	    off < FES_SPLASH_MBOX_CMD_BUFFER + FES_SPLASH_MBOX_CMD_SIZE * 4U) {
		m->cmd_buf[(off - FES_SPLASH_MBOX_CMD_BUFFER) / 4U] = val;
		return;
	}
	assert(0 && "unexpected sdm write32");
}

static struct mock_sdm make_mock_sdm(void)
{
	struct mock_sdm m;
	memset(&m, 0, sizeof(m));
	m.brgmodrst = 0xFU;
	m.ar_remap = 0x11110000U;
	m.aw_remap = 0x22220000U;
	m.max_blocks = 4U;
	m.bytes_per_block = 512U;
	m.fail_data_at = -1;
	return m;
}

static void test_trampoline_splash_loader(void)
{
	struct mock_sdm m = make_mock_sdm();
	struct fes_dualboot_sdm_io io = {&m, sdm_read32, sdm_write32, mock_noop, mock_noop};

	/* Invalid inputs fail before touching MMIO */
	assert(fes_dualboot_load_splash(0x88000000ULL, 1024U, NULL) == FES_DUALBOOT_ERR_INVALID);
	assert(fes_dualboot_load_splash(0x88000000ULL, 0U, &io) == FES_DUALBOOT_ERR_INVALID);
	assert(fes_dualboot_load_splash(0x88000000ULL, 1022U, &io) == FES_DUALBOOT_ERR_INVALID);
	assert(fes_dualboot_load_splash(0x88000000ULL, FES_DUALBOOT_SPLASH_MAX_BYTES + 4U, &io) == FES_DUALBOOT_ERR_INVALID);
	assert(fes_dualboot_load_splash(0x88000020ULL, 1024U, &io) == FES_DUALBOOT_ERR_RANGE);
	assert(fes_dualboot_load_splash(0x80000000ULL, 1024U, &io) == FES_DUALBOOT_ERR_RANGE);
	assert(m.ar_remap == 0x11110000U && m.db_to_sdm == 0U);

	/* Non-closed bridges reject cleanly before touching SDM */
	m.brgmodrst = 0xDU;
	assert(fes_dualboot_load_splash(0x88000000ULL, 1024U, &io) == FES_DUALBOOT_ERR_BRIDGES);
	assert(m.db_to_sdm == 0U);
	m.brgmodrst = 0xFU;

	/* Multi-chunk load with busy -> done status poll; remapper restored cleanly */
	m.busy_status_polls = 2;
	assert(fes_dualboot_load_splash(0x88000000ULL, 1280U, &io) == 0U);
	assert(m.data_cmds == 3U);
	assert(m.data_addrs[0] == 0x08000000U && m.data_sizes[0] == 512U);
	assert(m.data_addrs[1] == 0x08000200U && m.data_sizes[1] == 512U);
	assert(m.data_addrs[2] == 0x08000400U && m.data_sizes[2] == 256U);
	assert(m.busy_status_polls == 0);
	assert(m.ar_remap == 0x11110000U && m.aw_remap == 0x22220000U);
	assert(m.cancels == 1U);

	/* POR1 bit 1 set preserves original remappers throughout */
	m = make_mock_sdm();
	m.por1 = 0x2U;
	assert(fes_dualboot_load_splash(0x88000000ULL, 512U, &io) == 0U);
	assert(m.ar_remap == 0x11110000U && m.aw_remap == 0x22220000U);

	/* Chunk failure sends best-effort cancel AND restores remapper registers */
	m = make_mock_sdm();
	m.fail_data_at = 1;
	assert(fes_dualboot_load_splash(0x88000000ULL, 1280U, &io) == FES_DUALBOOT_ERR_SDM);
	assert(m.cancels == 2U);
	assert(m.ar_remap == 0x11110000U && m.aw_remap == 0x22220000U);

	/* SEU error during status poll fails cleanly */
	m = make_mock_sdm();
	m.fail_status_seu = 1;
	assert(fes_dualboot_load_splash(0x88000000ULL, 512U, &io) == FES_DUALBOOT_ERR_SDM);
	assert(m.ar_remap == 0x11110000U && m.aw_remap == 0x22220000U);
}

int main(void)
{
	test_sha256_abc();
	test_owner_seed();
	test_validate_exec_req_cases();
	test_prepare_tamago_and_corrupt_hash_preserves_hw();
	test_live_sdm_cold_reboot_snapshot();
	test_trampoline_splash_loader();
	printf("trampoline_test: PASS\n");
	return 0;
}
