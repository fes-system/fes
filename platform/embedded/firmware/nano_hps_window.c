/* SPDX-License-Identifier: BSD-3-Clause */
#include "nano_hps_window.h"

static void window_barrier(const struct fes_nano_hps_window_io *io)
{
	if (io && io->barrier) {
		io->barrier(io->context);
	}
}

uint32_t fes_nano_hps_window_fault_detail(const struct fes_nano_hps_window_io *io)
{
	if (!io || !io->read32) {
		return 0U;
	}
	return io->read32(io->context, FES_DE25_HPS_WINDOW_FAULT_OFFSET);
}

int fes_nano_hps_window_status(const struct fes_nano_hps_window_io *io,
                               uint32_t *status_out,
                               uint32_t *fault_out)
{
	uint32_t id;
	uint32_t version;
	uint32_t status;

	if (fault_out) {
		*fault_out = 0U;
	}
	if (status_out) {
		*status_out = 0U;
	}
	if (!io || !io->read32) {
		return FES_HPS_WINDOW_ERR_ARG;
	}
	id = io->read32(io->context, FES_DE25_HPS_WINDOW_ID_OFFSET);
	version = io->read32(io->context, FES_DE25_HPS_WINDOW_VERSION_OFFSET);
	if (id != FES_DE25_HPS_WINDOW_IDENTITY || version != FES_DE25_HPS_WINDOW_VERSION) {
		return FES_HPS_WINDOW_ERR_IDENTITY;
	}
	status = io->read32(io->context, FES_DE25_HPS_WINDOW_STATUS_OFFSET);
	if (status_out) {
		*status_out = status;
	}
	if ((status & FES_DE25_HPS_WINDOW_STATUS_FAULT) != 0U) {
		if (fault_out) {
			*fault_out = fes_nano_hps_window_fault_detail(io);
		}
		return FES_HPS_WINDOW_ERR_FAULT;
	}
	return FES_HPS_WINDOW_OK;
}

int fes_nano_hps_window_grant(const struct fes_nano_hps_window_io *io,
                              uint64_t base,
                              uint32_t span,
                              uint64_t generation,
                              uint32_t *fault_out)
{
	uint32_t status = 0U;
	uint32_t idle_ready = FES_DE25_HPS_WINDOW_STATUS_HELD | FES_DE25_HPS_WINDOW_STATUS_DRAINED;
	uint32_t grant_lo;
	uint32_t grant_hi;
	uint32_t gen_lo;
	uint32_t gen_hi;
	int rc;

	if (fault_out) {
		*fault_out = 0U;
	}
	if (!io || !io->read32 || !io->write32) {
		return FES_HPS_WINDOW_ERR_ARG;
	}
	if (span == 0U || span > FES_DE25_HPS_WINDOW_SPAN ||
	    (base % (uint64_t)FES_DE25_HPS_WINDOW_GRANT_ALIGNMENT) != 0ULL ||
	    (span % FES_DE25_HPS_WINDOW_GRANT_ALIGNMENT) != 0U ||
	    base > UINT64_MAX - (uint64_t)span) {
		return FES_HPS_WINDOW_ERR_ARG;
	}

	rc = fes_nano_hps_window_status(io, &status, fault_out);
	if (rc != FES_HPS_WINDOW_OK) {
		return rc;
	}
	if ((status & FES_DE25_HPS_WINDOW_STATUS_GRANTED) != 0U ||
	    (status & idle_ready) != idle_ready) {
		return FES_HPS_WINDOW_ERR_STATE;
	}

	grant_lo = (uint32_t)(base & 0xffffffffULL);
	grant_hi = (uint32_t)(base >> 32);
	gen_lo = (uint32_t)(generation & 0xffffffffULL);
	gen_hi = (uint32_t)(generation >> 32);

	io->write32(io->context, FES_DE25_HPS_WINDOW_GRANT_LO_OFFSET, grant_lo);
	io->write32(io->context, FES_DE25_HPS_WINDOW_GRANT_HI_OFFSET, grant_hi);
	io->write32(io->context, FES_DE25_HPS_WINDOW_GRANT_SPAN_OFFSET, span);
	io->write32(io->context, FES_DE25_HPS_WINDOW_GENERATION_LO_OFFSET, gen_lo);
	io->write32(io->context, FES_DE25_HPS_WINDOW_GENERATION_HI_OFFSET, gen_hi);
	window_barrier(io);

	if (io->read32(io->context, FES_DE25_HPS_WINDOW_GRANT_LO_OFFSET) != grant_lo ||
	    io->read32(io->context, FES_DE25_HPS_WINDOW_GRANT_HI_OFFSET) != grant_hi ||
	    io->read32(io->context, FES_DE25_HPS_WINDOW_GRANT_SPAN_OFFSET) != span ||
	    io->read32(io->context, FES_DE25_HPS_WINDOW_GENERATION_LO_OFFSET) != gen_lo ||
	    io->read32(io->context, FES_DE25_HPS_WINDOW_GENERATION_HI_OFFSET) != gen_hi) {
		return FES_HPS_WINDOW_ERR_READBACK;
	}

	status = io->read32(io->context, FES_DE25_HPS_WINDOW_STATUS_OFFSET);
	if ((status & FES_DE25_HPS_WINDOW_STATUS_FAULT) != 0U) {
		if (fault_out) {
			*fault_out = fes_nano_hps_window_fault_detail(io);
		}
		return FES_HPS_WINDOW_ERR_FAULT;
	}

	io->write32(io->context, FES_DE25_HPS_WINDOW_COMMAND_OFFSET, FES_DE25_HPS_WINDOW_COMMAND_GRANT);
	window_barrier(io);

	status = io->read32(io->context, FES_DE25_HPS_WINDOW_STATUS_OFFSET);
	if ((status & FES_DE25_HPS_WINDOW_STATUS_FAULT) != 0U) {
		if (fault_out) {
			*fault_out = fes_nano_hps_window_fault_detail(io);
		}
		return FES_HPS_WINDOW_ERR_FAULT;
	}
	if ((status & FES_DE25_HPS_WINDOW_STATUS_GRANTED) == 0U) {
		return FES_HPS_WINDOW_ERR_COMMAND;
	}
	return FES_HPS_WINDOW_OK;
}

int fes_nano_hps_window_clear(const struct fes_nano_hps_window_io *io,
                              uint32_t *fault_out)
{
	uint32_t status = 0U;
	uint32_t idle_ready = FES_DE25_HPS_WINDOW_STATUS_HELD | FES_DE25_HPS_WINDOW_STATUS_DRAINED;
	int rc;

	if (fault_out) {
		*fault_out = 0U;
	}
	if (!io || !io->read32 || !io->write32) {
		return FES_HPS_WINDOW_ERR_ARG;
	}

	rc = fes_nano_hps_window_status(io, &status, fault_out);
	if (rc != FES_HPS_WINDOW_OK) {
		return rc;
	}
	if ((status & FES_DE25_HPS_WINDOW_STATUS_GRANTED) == 0U) {
		return FES_HPS_WINDOW_OK;
	}
	if ((status & idle_ready) != idle_ready) {
		return FES_HPS_WINDOW_ERR_STATE;
	}

	io->write32(io->context, FES_DE25_HPS_WINDOW_COMMAND_OFFSET, FES_DE25_HPS_WINDOW_COMMAND_CLEAR);
	window_barrier(io);

	status = io->read32(io->context, FES_DE25_HPS_WINDOW_STATUS_OFFSET);
	if ((status & FES_DE25_HPS_WINDOW_STATUS_FAULT) != 0U) {
		if (fault_out) {
			*fault_out = fes_nano_hps_window_fault_detail(io);
		}
		return FES_HPS_WINDOW_ERR_FAULT;
	}
	if ((status & FES_DE25_HPS_WINDOW_STATUS_GRANTED) != 0U ||
	    (status & FES_DE25_HPS_WINDOW_STATUS_DRAINED) == 0U) {
		return FES_HPS_WINDOW_ERR_COMMAND;
	}
	return FES_HPS_WINDOW_OK;
}
