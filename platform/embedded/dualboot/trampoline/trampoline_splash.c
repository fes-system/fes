/* SPDX-License-Identifier: BSD-3-Clause */
#include "trampoline_splash.h"
#include <stddef.h>

#define SPLASH_CMD_WAIT_10US   500000U /* ~5s bounded wait per synchronous mailbox cmd */
#define SPLASH_STATUS_POLLS    5000U   /* ~5s bounded wait for CONF_DONE + INIT_DONE */

static inline uint32_t mbox_read(const struct fes_dualboot_sdm_io *io,
				 uintptr_t off)
{
	return io->read32(io->ctx, (uintptr_t)FES_SPLASH_MBOX_BASE + off);
}

static inline void mbox_write(const struct fes_dualboot_sdm_io *io,
			      uintptr_t off,
			      uint32_t val)
{
	io->write32(io->ctx, (uintptr_t)FES_SPLASH_MBOX_BASE + off, val);
}

static void delay_1ms(const struct fes_dualboot_sdm_io *io)
{
	for (unsigned i = 0; i < 100U; i++) {
		io->wait_10us(io->ctx);
	}
}

static int mbox_push_word(const struct fes_dualboot_sdm_io *io,
			  uint32_t *cin,
			  uint32_t data,
			  int *db_sent)
{
	for (unsigned tries = 0; tries < SPLASH_CMD_WAIT_10US; tries++) {
		uint32_t cout = mbox_read(io, FES_SPLASH_MBOX_COUT);
		uint32_t next = (*cin + 1U) % FES_SPLASH_MBOX_CMD_SIZE;
		if (next != cout) {
			mbox_write(io,
				   FES_SPLASH_MBOX_CMD_BUFFER +
					   (uintptr_t)(*cin) * 4U,
				   data);
			*cin = next;
			io->barrier(io->ctx);
			mbox_write(io, FES_SPLASH_MBOX_CIN, *cin);
			return 0;
		}
		if (!*db_sent) {
			mbox_write(io, FES_SPLASH_MBOX_DB_TO_SDM, 1U);
			*db_sent = 1;
		}
		io->wait_10us(io->ctx);
	}
	return -1;
}

static int mbox_send_sync(const struct fes_dualboot_sdm_io *io,
			  uint32_t job_id,
			  uint32_t cmd,
			  const uint32_t *args,
			  uint32_t len,
			  uint32_t indirect,
			  uint32_t *resp_buf,
			  uint32_t *resp_len)
{
	uint32_t cap = (resp_len != NULL) ? *resp_len : 0U;
	if (resp_len != NULL) {
		*resp_len = 0U;
	}
	uint32_t cin = mbox_read(io, FES_SPLASH_MBOX_CIN) % FES_SPLASH_MBOX_CMD_SIZE;
	uint32_t header = (FES_SPLASH_MBOX_CLIENT_ATF << 28) |
			  ((job_id & 0xFU) << 24) |
			  ((len & 0x3FFU) << 12) |
			  ((indirect & 1U) << 11) |
			  (cmd & 0x7FFU);
	int db_sent = 0;
	if (mbox_push_word(io, &cin, header, &db_sent) != 0) {
		return -1;
	}
	for (uint32_t i = 0; i < len; i++) {
		db_sent = 0;
		if (mbox_push_word(io, &cin, args[i], &db_sent) != 0) {
			return -1;
		}
	}
	io->barrier(io->ctx);
	mbox_write(io, FES_SPLASH_MBOX_DB_TO_SDM, 1U);

	for (unsigned tries = 0; tries < SPLASH_CMD_WAIT_10US; tries++) {
		if (mbox_read(io, FES_SPLASH_MBOX_DB_FROM_SDM) == 1U) {
			mbox_write(io, FES_SPLASH_MBOX_DB_FROM_SDM, 0U);
		}
		uint32_t rin = mbox_read(io, FES_SPLASH_MBOX_RIN) %
			       FES_SPLASH_MBOX_RESP_SIZE;
		uint32_t rout = mbox_read(io, FES_SPLASH_MBOX_ROUT) %
				FES_SPLASH_MBOX_RESP_SIZE;
		while (rout != rin) {
			uint32_t hdr = mbox_read(
				io, FES_SPLASH_MBOX_RESP_BUFFER +
					    (uintptr_t)rout * 4U);
			rout = (rout + 1U) % FES_SPLASH_MBOX_RESP_SIZE;
			mbox_write(io, FES_SPLASH_MBOX_ROUT, rout);

			uint32_t cid = (hdr >> 28) & 0xFU;
			uint32_t jid = (hdr >> 24) & 0xFU;
			uint32_t rlen = (hdr >> 12) & 0x7FFU;
			uint32_t rerr = hdr & 0x7FFU;
			int match = (cid == FES_SPLASH_MBOX_CLIENT_ATF) &&
				    (jid == (job_id & 0xFU));
			uint32_t copied = 0U;

			for (uint32_t w = 0; w < rlen; w++) {
				unsigned w_tries = 0;
				while (rout == mbox_read(io, FES_SPLASH_MBOX_RIN) %
						       FES_SPLASH_MBOX_RESP_SIZE) {
					if (++w_tries >= SPLASH_CMD_WAIT_10US) {
						return -1;
					}
					io->wait_10us(io->ctx);
				}
				uint32_t word = mbox_read(
					io, FES_SPLASH_MBOX_RESP_BUFFER +
						    (uintptr_t)rout * 4U);
				rout = (rout + 1U) % FES_SPLASH_MBOX_RESP_SIZE;
				mbox_write(io, FES_SPLASH_MBOX_ROUT, rout);
				if (match && resp_buf != NULL && copied < cap) {
					resp_buf[copied++] = word;
				}
			}
			if (match) {
				if (resp_len != NULL) {
					*resp_len = copied;
				}
				return rerr == 0U ? 0 : -1;
			}
			rin = mbox_read(io, FES_SPLASH_MBOX_RIN) %
			      FES_SPLASH_MBOX_RESP_SIZE;
		}
		io->wait_10us(io->ctx);
	}
	return -1;
}

static int mbox_restart(const struct fes_dualboot_sdm_io *io)
{
	/* COE | RIE | UAE matching vendor ATF mailbox_init */
	mbox_write(io, FES_SPLASH_MBOX_INT, 0x103U);
	mbox_write(io, FES_SPLASH_MBOX_URG, 0U);
	mbox_write(io, FES_SPLASH_MBOX_DB_FROM_SDM, 0U);
	uint32_t prev_ua = mbox_read(io, FES_SPLASH_MBOX_STATUS) &
			   FES_SPLASH_MBOX_STATUS_UA;
	io->barrier(io->ctx);
	mbox_write(io, FES_SPLASH_MBOX_URG, FES_SPLASH_MBOX_CMD_RESTART);
	io->barrier(io->ctx);
	mbox_write(io, FES_SPLASH_MBOX_DB_TO_SDM, 1U);

	for (unsigned tries = 0; tries < SPLASH_CMD_WAIT_10US; tries++) {
		if (mbox_read(io, FES_SPLASH_MBOX_DB_FROM_SDM) == 1U) {
			mbox_write(io, FES_SPLASH_MBOX_DB_FROM_SDM, 0U);
			for (unsigned ms = 0; ms < 5U; ms++) {
				delay_1ms(io);
			}
			uint32_t cur_ua = mbox_read(io, FES_SPLASH_MBOX_STATUS) &
					  FES_SPLASH_MBOX_STATUS_UA;
			mbox_write(io, FES_SPLASH_MBOX_URG, 0U);
			if (cur_ua != prev_ua) {
				return 0;
			}
			return -1;
		}
		io->wait_10us(io->ctx);
	}
	mbox_write(io, FES_SPLASH_MBOX_URG, 0U);
	return -1;
}

unsigned fes_dualboot_load_splash(uint64_t addr,
				    uint64_t size,
				    const struct fes_dualboot_sdm_io *io)
{
	if (!io || !io->read32 || !io->write32 || !io->barrier || !io->wait_10us) {
		return FES_DUALBOOT_ERR_INVALID;
	}
	if (size < 4ULL || (size & 3ULL) != 0ULL ||
	    size > (uint64_t)FES_DUALBOOT_SPLASH_MAX_BYTES) {
		return FES_DUALBOOT_ERR_INVALID;
	}
	if ((addr & 63ULL) != 0ULL || addr < FES_DUALBOOT_STAGE_MIN ||
	    addr >= FES_DUALBOOT_STAGE_MAX ||
	    size > (FES_DUALBOOT_STAGE_MAX - addr)) {
		return FES_DUALBOOT_ERR_RANGE;
	}

	uint32_t brg = io->read32(io->ctx, FES_SPLASH_RSTMGR_BRGMODRST);
	if ((brg & 0xFU) != 0xFU) {
		return FES_DUALBOOT_ERR_BRIDGES;
	}

	if (mbox_restart(io) != 0) {
		return FES_DUALBOOT_ERR_SDM;
	}

	if (mbox_send_sync(io, FES_SPLASH_MBOX_JOB_SYNC,
			   FES_SPLASH_MBOX_CMD_FPGA_CONFIG_COMP,
			   NULL, 0U, 0U, NULL, NULL) != 0) {
		return FES_DUALBOOT_ERR_SDM;
	}

	uint32_t saved_ar = io->read32(io->ctx, FES_SPLASH_SYSMGR_AR_REMAP);
	uint32_t saved_aw = io->read32(io->ctx, FES_SPLASH_SYSMGR_AW_REMAP);
	int remapped = 0;
	unsigned result = FES_DUALBOOT_ERR_SDM;
	int need_cancel = 0;

	if ((io->read32(io->ctx, FES_SPLASH_SYSMGR_POR1) & 0x02U) == 0U) {
		io->write32(io->ctx, FES_SPLASH_SYSMGR_AR_REMAP,
			    (uint32_t)FES_SPLASH_DRAM_BASE);
		io->write32(io->ctx, FES_SPLASH_SYSMGR_AW_REMAP,
			    (uint32_t)FES_SPLASH_DRAM_BASE);
		io->barrier(io->ctx);
		remapped = 1;
	}

	mbox_write(io, FES_SPLASH_MBOX_ROUT,
		   mbox_read(io, FES_SPLASH_MBOX_RIN));

	if (mbox_send_sync(io, FES_SPLASH_MBOX_JOB_SYNC,
			   FES_SPLASH_MBOX_CMD_CANCEL,
			   NULL, 0U, 0U, NULL, NULL) != 0) {
		goto cleanup;
	}

	uint32_t reconfig_resp[3] = {0};
	uint32_t reconfig_len = 3U;
	if (mbox_send_sync(io, FES_SPLASH_MBOX_JOB_SYNC,
			   FES_SPLASH_MBOX_CMD_RECONFIG,
			   NULL, 0U, 0U, reconfig_resp, &reconfig_len) != 0 ||
	    reconfig_len < 2U || reconfig_resp[0] == 0U ||
	    (reconfig_resp[1] & ~3U) < 4U) {
		goto cleanup;
	}

	need_cancel = 1;
	uint64_t bytes_per_block = (uint64_t)(reconfig_resp[1] & ~3U);
	uint32_t chunk_idx = 0U;
	for (uint64_t offset = 0U; offset < size;) {
		uint64_t rem = size - offset;
		uint64_t chunk = rem < bytes_per_block ? rem : bytes_per_block;
		uint32_t args[3] = {
			(1U << 8),
			(uint32_t)((addr + offset) - FES_SPLASH_DRAM_BASE),
			(uint32_t)chunk,
		};
		uint32_t job = chunk_idx % 14U;
		if (mbox_send_sync(io, job, FES_SPLASH_MBOX_CMD_RECONFIG_DATA,
				   args, 3U, 1U, NULL, NULL) != 0) {
			goto cleanup;
		}
		offset += chunk;
		chunk_idx++;
	}

	need_cancel = 0;
	for (unsigned poll = 0; poll < SPLASH_STATUS_POLLS; poll++) {
		uint32_t st[6] = {0};
		uint32_t st_len = 6U;
		if (mbox_send_sync(io, FES_SPLASH_MBOX_JOB_SYNC,
				   FES_SPLASH_MBOX_CMD_RECONFIG_STATUS,
				   NULL, 0U, 0U, st, &st_len) != 0 ||
		    st_len < 4U) {
			goto cleanup;
		}
		uint32_t cfg_state = st[0];
		uint32_t pins = st[2];
		uint32_t soft = st[3];
		if (cfg_state == FES_SPLASH_CFGSTAT_CONFIG ||
		    cfg_state == FES_SPLASH_CFGSTAT_VAB_PREAUTH) {
			delay_1ms(io);
			continue;
		}
		if (cfg_state != FES_SPLASH_CFGSTAT_IDLE) {
			goto cleanup;
		}
		if ((pins & FES_SPLASH_PIN_NSTATUS) == 0U ||
		    (soft & FES_SPLASH_SOFT_SEU_ERR) != 0U) {
			goto cleanup;
		}
		uint32_t ready_mask = FES_SPLASH_SOFT_CONF_DONE |
				      FES_SPLASH_SOFT_INIT_DONE;
		if ((soft & ready_mask) == ready_mask) {
			result = 0U;
			break;
		}
		delay_1ms(io);
	}

cleanup:
	if (need_cancel) {
		(void)mbox_send_sync(io, FES_SPLASH_MBOX_JOB_SYNC,
				     FES_SPLASH_MBOX_CMD_CANCEL,
				     NULL, 0U, 0U, NULL, NULL);
	}
	if (remapped) {
		io->write32(io->ctx, FES_SPLASH_SYSMGR_AR_REMAP, saved_ar);
		io->write32(io->ctx, FES_SPLASH_SYSMGR_AW_REMAP, saved_aw);
		io->barrier(io->ctx);
	}
	if ((io->read32(io->ctx, FES_SPLASH_RSTMGR_BRGMODRST) & 0xFU) != 0xFU) {
		return FES_DUALBOOT_ERR_BRIDGES;
	}
	return result;
}
