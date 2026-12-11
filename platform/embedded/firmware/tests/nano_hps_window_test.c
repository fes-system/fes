/* SPDX-License-Identifier: BSD-3-Clause */
#include <assert.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>

#include "nano_hps_window.h"

struct fake_window_regs {
	uint32_t id;
	uint32_t version;
	uint32_t status;
	uint32_t command;
	uint32_t grant_lo;
	uint32_t grant_hi;
	uint32_t grant_span;
	uint32_t gen_lo;
	uint32_t gen_hi;
	uint32_t fault;
	int drop_span;
	int barriers;
};

static void fake_init(struct fake_window_regs *r)
{
	memset(r, 0, sizeof(*r));
	r->id = FES_DE25_HPS_WINDOW_IDENTITY;
	r->version = FES_DE25_HPS_WINDOW_VERSION;
	r->status = FES_DE25_HPS_WINDOW_STATUS_HELD | FES_DE25_HPS_WINDOW_STATUS_DRAINED;
}

static uint32_t fake_read32(void *ctx, uint32_t offset)
{
	const struct fake_window_regs *r = (const struct fake_window_regs *)ctx;
	switch (offset) {
	case FES_DE25_HPS_WINDOW_ID_OFFSET:
		return r->id;
	case FES_DE25_HPS_WINDOW_VERSION_OFFSET:
		return r->version;
	case FES_DE25_HPS_WINDOW_STATUS_OFFSET:
		return r->status;
	case FES_DE25_HPS_WINDOW_COMMAND_OFFSET:
		return r->command;
	case FES_DE25_HPS_WINDOW_GRANT_LO_OFFSET:
		return r->grant_lo;
	case FES_DE25_HPS_WINDOW_GRANT_HI_OFFSET:
		return r->grant_hi;
	case FES_DE25_HPS_WINDOW_GRANT_SPAN_OFFSET:
		return r->grant_span;
	case FES_DE25_HPS_WINDOW_GENERATION_LO_OFFSET:
		return r->gen_lo;
	case FES_DE25_HPS_WINDOW_GENERATION_HI_OFFSET:
		return r->gen_hi;
	case FES_DE25_HPS_WINDOW_FAULT_OFFSET:
		return r->fault;
	default:
		return 0U;
	}
}

static void fake_write32(void *ctx, uint32_t offset, uint32_t value)
{
	struct fake_window_regs *r = (struct fake_window_regs *)ctx;
	switch (offset) {
	case FES_DE25_HPS_WINDOW_GRANT_LO_OFFSET:
		r->grant_lo = value;
		break;
	case FES_DE25_HPS_WINDOW_GRANT_HI_OFFSET:
		r->grant_hi = value;
		break;
	case FES_DE25_HPS_WINDOW_GRANT_SPAN_OFFSET:
		if (!r->drop_span) {
			r->grant_span = value;
		}
		break;
	case FES_DE25_HPS_WINDOW_GENERATION_LO_OFFSET:
		r->gen_lo = value;
		break;
	case FES_DE25_HPS_WINDOW_GENERATION_HI_OFFSET:
		r->gen_hi = value;
		break;
	case FES_DE25_HPS_WINDOW_COMMAND_OFFSET:
		r->command = value;
		if (value == FES_DE25_HPS_WINDOW_COMMAND_GRANT) {
			r->status |= FES_DE25_HPS_WINDOW_STATUS_GRANTED;
		} else if (value == FES_DE25_HPS_WINDOW_COMMAND_CLEAR) {
			r->status &= ~FES_DE25_HPS_WINDOW_STATUS_GRANTED;
			r->status |= FES_DE25_HPS_WINDOW_STATUS_DRAINED | FES_DE25_HPS_WINDOW_STATUS_HELD;
		}
		break;
	default:
		break;
	}
}

static void fake_barrier(void *ctx)
{
	struct fake_window_regs *r = (struct fake_window_regs *)ctx;
	r->barriers++;
}

int main(void)
{
	struct fake_window_regs regs;
	struct fes_nano_hps_window_io io = {
		.context = &regs,
		.read32 = fake_read32,
		.write32 = fake_write32,
		.barrier = fake_barrier,
	};
	uint32_t fault = 0U;
	uint32_t status = 0U;

	/* 1. Happy path grant and clear. */
	fake_init(&regs);
	assert(fes_nano_hps_window_grant(&io, 0x20000000ULL, 0x1000000U, 0x100000042ULL, &fault) == FES_HPS_WINDOW_OK);
	assert(fault == 0U);
	assert((regs.status & FES_DE25_HPS_WINDOW_STATUS_GRANTED) != 0U);
	assert(regs.barriers >= 2);
	assert(fes_nano_hps_window_clear(&io, &fault) == FES_HPS_WINDOW_OK);
	assert((regs.status & FES_DE25_HPS_WINDOW_STATUS_GRANTED) == 0U);

	/* 2. Bad arguments: unaligned, zero span, oversized span. */
	fake_init(&regs);
	assert(fes_nano_hps_window_grant(&io, 0x1001ULL, 0x1000U, 1ULL, &fault) == FES_HPS_WINDOW_ERR_ARG);
	assert(fes_nano_hps_window_grant(&io, 0x1000ULL, 0U, 1ULL, &fault) == FES_HPS_WINDOW_ERR_ARG);
	assert(fes_nano_hps_window_grant(&io, 0x1000ULL, FES_DE25_HPS_WINDOW_SPAN + 0x1000U, 1ULL, &fault) == FES_HPS_WINDOW_ERR_ARG);

	/* 3. Identity/version mismatch. */
	fake_init(&regs);
	regs.id = 0xdeadbeefU;
	assert(fes_nano_hps_window_grant(&io, 0x1000ULL, 0x10000U, 1ULL, &fault) == FES_HPS_WINDOW_ERR_IDENTITY);

	fake_init(&regs);
	regs.version = 0x20000U;
	assert(fes_nano_hps_window_grant(&io, 0x1000ULL, 0x10000U, 1ULL, &fault) == FES_HPS_WINDOW_ERR_IDENTITY);

	/* 4. Not drained / held before grant or clear. */
	fake_init(&regs);
	regs.status = FES_DE25_HPS_WINDOW_STATUS_HELD;
	assert(fes_nano_hps_window_grant(&io, 0x1000ULL, 0x10000U, 1ULL, &fault) == FES_HPS_WINDOW_ERR_STATE);

	fake_init(&regs);
	assert(fes_nano_hps_window_grant(&io, 0x1000ULL, 0x10000U, 1ULL, &fault) == FES_HPS_WINDOW_OK);
	regs.status = FES_DE25_HPS_WINDOW_STATUS_GRANTED; /* not drained */
	assert(fes_nano_hps_window_clear(&io, &fault) == FES_HPS_WINDOW_ERR_STATE);

	/* 5. Readback mismatch. */
	fake_init(&regs);
	regs.drop_span = 1;
	assert(fes_nano_hps_window_grant(&io, 0x1000ULL, 0x10000U, 1ULL, &fault) == FES_HPS_WINDOW_ERR_READBACK);

	/* 6. Latched fault reported faithfully. */
	fake_init(&regs);
	regs.status |= FES_DE25_HPS_WINDOW_STATUS_FAULT;
	regs.fault = FES_DE25_HPS_WINDOW_FAULT_OUTSIDE | 2U;
	assert(fes_nano_hps_window_status(&io, &status, &fault) == FES_HPS_WINDOW_ERR_FAULT);
	assert(fault == (FES_DE25_HPS_WINDOW_FAULT_OUTSIDE | 2U));

	printf("nano_hps_window_test: PASS\n");
	return 0;
}
