/* SPDX-License-Identifier: BSD-3-Clause */
#ifndef FES_DUALBOOT_TRAMPOLINE_CORE_H
#define FES_DUALBOOT_TRAMPOLINE_CORE_H

#include "dualboot_abi.h"
#include "nano_cold.h"
#include <stddef.h>
#include <stdint.h>

void fes_dualboot_sha256(const uint8_t *data, size_t len, uint8_t out[32]);

uint64_t fes_dualboot_owner_seed_from_chain(const uint8_t chain[32]);

unsigned fes_dualboot_validate_exec_req(const struct fes_dualboot_exec_req *req,
					unsigned cold_ready,
					uint32_t fdt_magic_be);

unsigned fes_dualboot_prepare_tamago(
	const struct fes_dualboot_exec_req *req,
	unsigned cold_ready,
	uint32_t fdt_magic_be,
	const uint8_t *atf_stage,
	const uint8_t *entry_stage,
	uint64_t epoch_sample,
	struct fes_nano_cold *cold,
	struct fes_nano_cold_record *out_record);

#endif /* FES_DUALBOOT_TRAMPOLINE_CORE_H */
