/* SPDX-License-Identifier: BSD-3-Clause */
#include "trampoline_core.h"
#include <string.h>

_Static_assert(sizeof(struct fes_dualboot_exec_req) == 176U,
	       "fes_dualboot_exec_req ABI size mismatch");

static inline uint32_t rotr32(uint32_t x, unsigned n)
{
	return (x >> n) | (x << (32U - n));
}

static inline uint32_t load_be32(const uint8_t *p)
{
	return ((uint32_t)p[0] << 24) | ((uint32_t)p[1] << 16) |
	       ((uint32_t)p[2] << 8) | (uint32_t)p[3];
}

static void sha256_compress(uint32_t state[8], const uint8_t block[64])
{
	static const uint32_t k[64] = {
		0x428a2f98U, 0x71374491U, 0xb5c0fbcfU, 0xe9b5dba5U,
		0x3956c25bU, 0x59f111f1U, 0x923f82a4U, 0xab1c5ed5U,
		0xd807aa98U, 0x12835b01U, 0x243185beU, 0x550c7dc3U,
		0x72be5d74U, 0x80deb1feU, 0x9bdc06a7U, 0xc19bf174U,
		0xe49b69c1U, 0xefbe4786U, 0x0fc19dc6U, 0x240ca1ccU,
		0x2de92c6fU, 0x4a7484aaU, 0x5cb0a9dcU, 0x76f988daU,
		0x983e5152U, 0xa831c66dU, 0xb00327c8U, 0xbf597fc7U,
		0xc6e00bf3U, 0xd5a79147U, 0x06ca6351U, 0x14292967U,
		0x27b70a85U, 0x2e1b2138U, 0x4d2c6dfcU, 0x53380d13U,
		0x650a7354U, 0x766a0abbU, 0x81c2c92eU, 0x92722c85U,
		0xa2bfe8a1U, 0xa81a664bU, 0xc24b8b70U, 0xc76c51a3U,
		0xd192e819U, 0xd6990624U, 0xf40e3585U, 0x106aa070U,
		0x19a4c116U, 0x1e376c08U, 0x2748774cU, 0x34b0bcb5U,
		0x391c0cb3U, 0x4ed8aa4aU, 0x5b9cca4fU, 0x682e6ff3U,
		0x748f82eeU, 0x78a5636fU, 0x84c87814U, 0x8cc70208U,
		0x90befffaU, 0xa4506cebU, 0xbef9a3f7U, 0xc67178f2U
	};
	uint32_t w[64];
	for (unsigned i = 0; i < 16U; i++) {
		w[i] = load_be32(block + i * 4U);
	}
	for (unsigned i = 16U; i < 64U; i++) {
		uint32_t s0 = rotr32(w[i - 15U], 7U) ^ rotr32(w[i - 15U], 18U) ^
			      (w[i - 15U] >> 3U);
		uint32_t s1 = rotr32(w[i - 2U], 17U) ^ rotr32(w[i - 2U], 19U) ^
			      (w[i - 2U] >> 10U);
		w[i] = w[i - 16U] + s0 + w[i - 7U] + s1;
	}
	uint32_t a = state[0], b = state[1], c = state[2], d = state[3];
	uint32_t e = state[4], f = state[5], g = state[6], h = state[7];
	for (unsigned i = 0; i < 64U; i++) {
		uint32_t S1 = rotr32(e, 6U) ^ rotr32(e, 11U) ^ rotr32(e, 25U);
		uint32_t ch = (e & f) ^ ((~e) & g);
		uint32_t temp1 = h + S1 + ch + k[i] + w[i];
		uint32_t S0 = rotr32(a, 2U) ^ rotr32(a, 13U) ^ rotr32(a, 22U);
		uint32_t maj = (a & b) ^ (a & c) ^ (b & c);
		uint32_t temp2 = S0 + maj;
		h = g;
		g = f;
		f = e;
		e = d + temp1;
		d = c;
		c = b;
		b = a;
		a = temp1 + temp2;
	}
	state[0] += a;
	state[1] += b;
	state[2] += c;
	state[3] += d;
	state[4] += e;
	state[5] += f;
	state[6] += g;
	state[7] += h;
}

void fes_dualboot_sha256(const uint8_t *data, size_t len, uint8_t out[32])
{
	uint32_t state[8] = {
		0x6a09e667U, 0xbb67ae85U, 0x3c6ef372U, 0xa54ff53aU,
		0x510e527fU, 0x9b05688cU, 0x1f83d9abU, 0x5be0cd19U
	};
	size_t off = 0;
	while (len - off >= 64U) {
		sha256_compress(state, data + off);
		off += 64U;
	}
	uint8_t tail[128];
	memset(tail, 0, sizeof(tail));
	size_t rem = len - off;
	if (rem > 0) {
		memcpy(tail, data + off, rem);
	}
	tail[rem] = 0x80U;
	size_t total_blocks = (rem + 9U <= 64U) ? 64U : 128U;
	uint64_t bitlen = (uint64_t)len * 8ULL;
	for (unsigned i = 0; i < 8U; i++) {
		tail[total_blocks - 1U - i] = (uint8_t)((bitlen >> (i * 8U)) & 0xffU);
	}
	sha256_compress(state, tail);
	if (total_blocks == 128U) {
		sha256_compress(state, tail + 64U);
	}
	for (unsigned i = 0; i < 8U; i++) {
		out[i * 4U + 0U] = (uint8_t)(state[i] >> 24);
		out[i * 4U + 1U] = (uint8_t)(state[i] >> 16);
		out[i * 4U + 2U] = (uint8_t)(state[i] >> 8);
		out[i * 4U + 3U] = (uint8_t)state[i];
	}
}

uint64_t fes_dualboot_owner_seed_from_chain(const uint8_t chain[32])
{
	uint64_t v = 0;
	for (unsigned i = 0; i < 8U; i++) {
		v = (v << 8) | (uint64_t)chain[i];
	}
	return v | 1ULL;
}

static int range_within(uint64_t base, uint64_t size, uint64_t lo, uint64_t hi)
{
	return size != 0 && base >= lo && base < hi && size <= (hi - base);
}

static int ranges_overlap(uint64_t a, uint64_t alen, uint64_t b, uint64_t blen)
{
	if (alen == 0 || blen == 0) {
		return 0;
	}
	uint64_t a_end = (alen > UINT64_MAX - a) ? UINT64_MAX : a + alen;
	uint64_t b_end = (blen > UINT64_MAX - b) ? UINT64_MAX : b + blen;
	return a < b_end && b < a_end;
}

static int is_all_zero32(const uint8_t b[32])
{
	uint8_t acc = 0;
	for (unsigned i = 0; i < 32U; i++) {
		acc |= b[i];
	}
	return acc == 0;
}

static int ct_equal32(const uint8_t a[32], const uint8_t b[32])
{
	uint8_t diff = 0;
	for (unsigned i = 0; i < 32U; i++) {
		diff |= (uint8_t)(a[i] ^ b[i]);
	}
	return diff == 0;
}

unsigned fes_dualboot_validate_exec_req(const struct fes_dualboot_exec_req *req,
					unsigned cold_ready,
					uint32_t fdt_magic_be)
{
	if (!req || req->magic != FES_DUALBOOT_MAGIC ||
	    req->version != FES_DUALBOOT_ABI_VERSION) {
		return FES_DUALBOOT_ERR_INVALID;
	}
	if (req->mode != FES_DUALBOOT_MODE_LINUX &&
	    req->mode != FES_DUALBOOT_MODE_TAMAGO) {
		return FES_DUALBOOT_ERR_INVALID;
	}
	if (req->firmware_ocram > 1U) {
		return FES_DUALBOOT_ERR_INVALID;
	}
	if (req->mode == FES_DUALBOOT_MODE_TAMAGO && cold_ready != 1U) {
		return FES_DUALBOOT_ERR_NOT_COLD;
	}
	if (req->atf_size < 16U || req->atf_size > FES_DUALBOOT_ATF_MAX ||
	    !range_within(req->atf_src, req->atf_size,
			  FES_DUALBOOT_STAGE_MIN, FES_DUALBOOT_STAGE_MAX)) {
		return FES_DUALBOOT_ERR_RANGE;
	}
	if (req->uboot_size == 0 || req->fdt_size < 40U) {
		return FES_DUALBOOT_ERR_RANGE;
	}
	uint64_t uboot_aligned = (req->uboot_size + 7ULL) & ~7ULL;
	if (uboot_aligned < req->uboot_size ||
	    uboot_aligned > FES_DUALBOOT_UBOOT_MAX ||
	    req->fdt_size > FES_DUALBOOT_UBOOT_MAX - uboot_aligned) {
		return FES_DUALBOOT_ERR_RANGE;
	}
	if (!range_within(req->uboot_src, req->uboot_size,
			  FES_DUALBOOT_STAGE_MIN, FES_DUALBOOT_STAGE_MAX) ||
	    !range_within(req->fdt_src, req->fdt_size,
			  FES_DUALBOOT_STAGE_MIN, FES_DUALBOOT_STAGE_MAX)) {
		return FES_DUALBOOT_ERR_RANGE;
	}
	if (fdt_magic_be != 0xd00dfeedU) {
		return FES_DUALBOOT_ERR_INVALID;
	}
	const uint64_t srcs[3][2] = {
		{req->atf_src, req->atf_size},
		{req->uboot_src, req->uboot_size},
		{req->fdt_src, req->fdt_size},
	};
	for (unsigned i = 0; i < 3U; i++) {
		if (ranges_overlap(srcs[i][0], srcs[i][1],
				   FES_DUALBOOT_ATF_ADDR, FES_DUALBOOT_ATF_MAX) ||
		    ranges_overlap(srcs[i][0], srcs[i][1],
				   FES_DUALBOOT_UBOOT_ADDR, FES_DUALBOOT_UBOOT_MAX) ||
		    ranges_overlap(srcs[i][0], srcs[i][1],
				   FES_DUALBOOT_PARAMS_MIN,
				   0xC0000000ULL - FES_DUALBOOT_PARAMS_MIN)) {
			return FES_DUALBOOT_ERR_RANGE;
		}
	}
	if (req->mode == FES_DUALBOOT_MODE_TAMAGO) {
		if (req->entry_size < 16U ||
		    req->entry_size > FES_DUALBOOT_ENTRY_MAX ||
		    !range_within(req->entry_src, req->entry_size,
				  FES_DUALBOOT_STAGE_MIN,
				  FES_DUALBOOT_STAGE_MAX)) {
			return FES_DUALBOOT_ERR_RANGE;
		}
		if (ranges_overlap(req->entry_src, req->entry_size,
				   FES_DUALBOOT_ATF_ADDR, FES_DUALBOOT_ATF_MAX) ||
		    ranges_overlap(req->entry_src, req->entry_size,
				   FES_DUALBOOT_UBOOT_ADDR, FES_DUALBOOT_UBOOT_MAX) ||
		    ranges_overlap(req->entry_src, req->entry_size,
				   FES_DUALBOOT_ENTRY_ADDR, FES_DUALBOOT_ENTRY_MAX) ||
		    ranges_overlap(req->entry_src, req->entry_size,
				   FES_DUALBOOT_PARAMS_MIN,
				   0xC0000000ULL - FES_DUALBOOT_PARAMS_MIN)) {
			return FES_DUALBOOT_ERR_RANGE;
		}
		for (unsigned i = 0; i < 3U; i++) {
			if (ranges_overlap(srcs[i][0], srcs[i][1],
					   FES_DUALBOOT_ENTRY_ADDR,
					   FES_DUALBOOT_ENTRY_MAX)) {
				return FES_DUALBOOT_ERR_RANGE;
			}
		}
		if (is_all_zero32(req->cold_chain) ||
		    is_all_zero32(req->atf_sha256) ||
		    is_all_zero32(req->entry_sha256)) {
			return FES_DUALBOOT_ERR_INVALID;
		}
	}
	return 0;
}

unsigned fes_dualboot_prepare_tamago(
	const struct fes_dualboot_exec_req *req,
	unsigned cold_ready,
	uint32_t fdt_magic_be,
	const uint8_t *atf_stage,
	const uint8_t *entry_stage,
	uint64_t epoch_sample,
	struct fes_nano_cold *cold,
	struct fes_nano_cold_record *out_record)
{
	unsigned err = fes_dualboot_validate_exec_req(req, cold_ready, fdt_magic_be);
	if (err != 0) {
		return err;
	}
	if (req->mode != FES_DUALBOOT_MODE_TAMAGO || !atf_stage || !entry_stage ||
	    !cold || !out_record) {
		return FES_DUALBOOT_ERR_INVALID;
	}
	/* Verify both payloads BEFORE draining/resetting SDHCI so corrupt media
	 * fails safely back to Selector U-Boot for automatic Linux fallback. */
	uint8_t hash[32];
	fes_dualboot_sha256(atf_stage, (size_t)req->atf_size, hash);
	if (!ct_equal32(hash, req->atf_sha256)) {
		return FES_DUALBOOT_ERR_HASH;
	}
	fes_dualboot_sha256(entry_stage, (size_t)req->entry_size, hash);
	if (!ct_equal32(hash, req->entry_sha256)) {
		return FES_DUALBOOT_ERR_HASH;
	}
	uint64_t seed = fes_dualboot_owner_seed_from_chain(req->cold_chain);
	uint64_t epoch = epoch_sample | 1ULL;
	cold->record.boot.epoch = epoch;
	cold->record.boot.owner = (seed ^ epoch) | 1ULL;
	memcpy(cold->record.boot.chain, req->cold_chain, 32U);
	if (fes_nano_cold_finish(cold, 1U, out_record) != 0) {
		return FES_DUALBOOT_ERR_FINISH;
	}
	return 0;
}
