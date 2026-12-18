/* SPDX-License-Identifier: BSD-3-Clause */
#ifndef FES_DUALBOOT_ABI_H
#define FES_DUALBOOT_ABI_H

#ifdef __ASSEMBLER__
#define FES_U32(x) x
#define FES_UL(x)  x
#else
#ifdef __UBOOT__
#include <linux/types.h>
#else
#include <stdint.h>
#endif
#define FES_U32(x) x##U
#define FES_UL(x)  x##UL
#endif

#define FES_DUALBOOT_ABI_VERSION FES_U32(1)
#define FES_DUALBOOT_MAGIC       FES_U32(0x46444231) /* "FDB1" */

/* Custom SiP Service Calls handled by the EL3 dual-boot trampoline. */
#define FES_DUALBOOT_SMC_QUERY  FES_UL(0xC200FF10)
#define FES_DUALBOOT_SMC_EXEC   FES_UL(0xC200FF11)
#define FES_DUALBOOT_SMC_SPLASH FES_UL(0xC200FF12)

#define FES_DUALBOOT_MODE_LINUX  FES_U32(1)
#define FES_DUALBOOT_MODE_TAMAGO FES_U32(2)

#define FES_DUALBOOT_ERR_INVALID  FES_U32(1)
#define FES_DUALBOOT_ERR_NOT_COLD FES_U32(2)
#define FES_DUALBOOT_ERR_RANGE    FES_U32(3)
#define FES_DUALBOOT_ERR_HASH     FES_U32(4)
#define FES_DUALBOOT_ERR_FINISH   FES_U32(5)
#define FES_DUALBOOT_ERR_BRIDGES  FES_U32(6)
#define FES_DUALBOOT_ERR_SDM      FES_U32(7)

#define FES_DUALBOOT_SPLASH_MAX_BYTES (FES_UL(8) << 20)

/* OCRAM [0x40000, 0x4C000) is clear of dead SPL [0, 0x40000),
 * cold record (0x3E000), TamaGo BL31 NOBITS [0x50000, 0x60000),
 * and SPL handoff stack [0x61000, 0x71000). */
#define FES_DUALBOOT_OCRAM_BASE       FES_UL(0x00040000)
#define FES_DUALBOOT_OCRAM_END        FES_UL(0x0004C000)
#define FES_DUALBOOT_OCRAM_IMAGE_MAX  FES_UL(0x0000A000)
#define FES_DUALBOOT_STACK_TOP        FES_UL(0x0004C000)
#define FES_DUALBOOT_COLD_RECORD_ADDR FES_UL(0x0003E000)
#define FES_DUALBOOT_HANDOFF_SP       FES_UL(0x00070000)

#define FES_DUALBOOT_ATF_ADDR   FES_UL(0x80000000)
#define FES_DUALBOOT_ATF_MAX    FES_UL(0x00200000)
#define FES_DUALBOOT_UBOOT_ADDR FES_UL(0x80200000)
#define FES_DUALBOOT_UBOOT_MAX  FES_UL(0x00400000)
#define FES_DUALBOOT_ENTRY_ADDR FES_UL(0x96080000)
#define FES_DUALBOOT_ENTRY_MAX  FES_UL(0x01000000)

#define FES_DUALBOOT_STAGE_MIN  FES_UL(0x84000000)
#define FES_DUALBOOT_STAGE_MAX  FES_UL(0xBF000000)

#define FES_DUALBOOT_PARAMS_MIN      FES_UL(0xBFF00000)
#define FES_DUALBOOT_PARAMS_MAX      FES_UL(0xBFFFFFC0)
#define FES_DUALBOOT_PARAMS_SAVE_MAX FES_U32(2048)

#define FES_DUALBOOT_CFG_MAX_BYTES      FES_U32(256)
#define FES_DUALBOOT_TRIAL_MAX_BYTES    FES_U32(256)
#define FES_DUALBOOT_TRIAL_MAX_ATTEMPTS FES_U32(3)

#ifndef __ASSEMBLER__
struct fes_dualboot_exec_req {
	uint32_t magic;
	uint32_t version;
	uint32_t mode;
	uint32_t firmware_ocram;
	uint64_t atf_src;
	uint64_t atf_size;
	uint64_t uboot_src;
	uint64_t uboot_size;
	uint64_t fdt_src;
	uint64_t fdt_size;
	uint64_t entry_src;
	uint64_t entry_size;
	uint8_t cold_chain[32];
	uint8_t atf_sha256[32];
	uint8_t entry_sha256[32];
};
#endif /* __ASSEMBLER__ */

#endif /* FES_DUALBOOT_ABI_H */
