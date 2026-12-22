/* SPDX-License-Identifier: BSD-3-Clause */
#ifndef FES_NANO_PROGRAM_H
#define FES_NANO_PROGRAM_H
#include <stdint.h>

/* Private cold-platform descriptor. Its location and DMA envelope belong to
 * the platform, never to this non-secure request. All fields are little-endian
 * except the identity/digest byte strings. Unused digest slots and padding are
 * zero. The descriptor supplies integrity, not package/producer authentication.
 */
#define FES_NANO_PROGRAM_MAGIC 0x46505231U
#define FES_NANO_PROGRAM_VERSION 1U
#define FES_NANO_PROGRAM_HEADER_BYTES 640U
#define FES_NANO_PROGRAM_METADATA_BYTES 4096U
#define FES_NANO_PROGRAM_MAX_BYTES ((8U<<20)-FES_NANO_PROGRAM_METADATA_BYTES)
#define FES_NANO_PROGRAM_MAX_CHUNKS 9U
/* The bounded byte count uses less than 24 bits. This acknowledgement bit
 * distinguishes captured per-load bindings from the former fixed-source wire
 * response; mismatched native/firmware versions reject before START. */
#define FES_NANO_PROGRAM_BOUND_REPLY 0x80000000U
#define FES_NANO_PROGRAM_CONTEXT 40U
#define FES_NANO_PROGRAM_PACKAGE 72U
#define FES_NANO_PROGRAM_BUILD 104U
#define FES_NANO_PROGRAM_SHA256 120U
#define FES_NANO_PROGRAM_SHA384 152U
#define FES_NANO_PROGRAM_CHUNKS 200U
#define FES_NANO_PROGRAM_ROM_VERSION 2U
#define FES_NANO_PROGRAM_ROM_HEADER_BYTES 128U
#define FES_NANO_PROGRAM_ROM_MAGIC 0x31425246U /* FRB1 */
#define FES_NANO_PROGRAM_ROM_SHA256 24U
#define FES_NANO_PROGRAM_ROM_SHA384 56U
/* The final eight bytes follow all nine digest slots. Version 3 selects one
 * of the platform's compiled personalities; it supplies no address, mask
 * or master inventory. The fixed ROM-extension slot is zero for the menu
 * and mailbox firmware role, and mandatory for the held-ROM computer. */
#define FES_NANO_PROGRAM_ROLE_VERSION 3U
#define FES_NANO_PROGRAM_ROLE_OFFSET 632U
#define FES_NANO_PROGRAM_ROLE_MENU 1U
#define FES_NANO_PROGRAM_ROLE_COMPUTER 2U
#define FES_NANO_PROGRAM_ROLE_SPECTRUM48 3U
#define FES_NANO_PROGRAM_ROLE_STANDARD 4U
#define FES_NANO_PROGRAM_ROLE_PR_SHELL 5U
#define FES_NANO_PROGRAM_ROLE_DREAMCAST 6U
#define FES_NANO_PROGRAM_MENU_ABI 0x10203043U
#define FES_NANO_PROGRAM_COMPUTER_ABI 0x10203041U
#define FES_NANO_PROGRAM_SPECTRUM48_ABI 0x10203044U
#define FES_NANO_PROGRAM_STANDARD_ABI 0x10203045U
#define FES_NANO_PROGRAM_PR_SHELL_ABI 0x10203046U

static inline int fes_nano_program_is_upload_shell_role(uint32_t role)
{
    return role==FES_NANO_PROGRAM_ROLE_SPECTRUM48 || role==FES_NANO_PROGRAM_ROLE_STANDARD;
}

static inline int fes_nano_program_is_upload_shell_abi(uint32_t abi)
{
    return abi==FES_NANO_PROGRAM_SPECTRUM48_ABI || abi==FES_NANO_PROGRAM_STANDARD_ABI;
}

/* Exact identity of the companion selected by the trusted boot builder. */
struct fes_nano_spectrum48_program {
    uint32_t bytes;
    uint8_t package[32], build[16], sha256[32], sha384[48];
    uint8_t chunks[FES_NANO_PROGRAM_MAX_CHUNKS][48];
};

struct fes_nano_program_ops {
    void *context;
    /* Zero means the exact owner/generation, closed bridges, stopped devices
     * and qualified CPU mapping remain valid. Calls must have bounded return. */
    int (*guard)(void *, uint64_t owner, uint64_t generation);
    /* Read only the platform's fixed descriptor, never a supplied address. */
    int (*read)(void *, uint8_t result[FES_NANO_PROGRAM_HEADER_BYTES]);
};
struct fes_nano_program {
    struct fes_nano_program_ops io;
    uint8_t context[32], header[FES_NANO_PROGRAM_HEADER_BYTES];
    uint64_t owner, generation;
    uint32_t maximum, chunk, bytes, chunks;
    unsigned initialized, bound, failed;
    /* Trusted opt-in before capture. Version 2 binds a ROM extension at the
     * fixed metadata offset HEADER_BYTES, not a non-secure supplied address. */
    int (*read_rom)(void *, uint8_t result[FES_NANO_PROGRAM_ROM_HEADER_BYTES]);
    uint8_t rom_header[FES_NANO_PROGRAM_ROM_HEADER_BYTES];
    uint32_t rom_offset, rom_bytes, rom_crc;
    unsigned mixed_roles, shared_core_shell, dreamcast;
    const struct fes_nano_spectrum48_program *spectrum48;
    uint32_t role, control_abi;
};
/* The shared shell uses the same fixed resources as the sealed companion.
 * Capture has already checked the selected descriptor and its zero extension.
 * Subsequent callers must still prove their own owner and generation. */
static inline int fes_nano_program_has_spectrum48_resources(const struct fes_nano_program *p)
{
    return p->initialized && p->mixed_roles && p->bound && !p->failed &&
        fes_nano_program_is_upload_shell_role(p->role) &&
        p->control_abi==(p->role==FES_NANO_PROGRAM_ROLE_STANDARD ? FES_NANO_PROGRAM_STANDARD_ABI : FES_NANO_PROGRAM_SPECTRUM48_ABI) &&
        p->bytes && !p->rom_bytes && !p->rom_offset && !p->rom_crc &&
        (p->shared_core_shell ? !p->spectrum48 : p->role==FES_NANO_PROGRAM_ROLE_SPECTRUM48 && p->spectrum48 && p->spectrum48->bytes==p->bytes);
}
#ifdef __cplusplus
extern "C" {
#endif
int fes_nano_program_init(struct fes_nano_program *, struct fes_nano_program_ops,
                         const uint8_t context[32], uint32_t maximum, uint32_t chunk,
                         unsigned qualified);
/* The configuration engine must authorize a fresh cold attempt or a successful
 * prior transfer/return before capture. Failure is terminal, including a lost
 * read; changing the request cannot repair or replay that attempt. */
int fes_nano_program_capture(struct fes_nano_program *, uint64_t owner, uint64_t generation);
const uint8_t *fes_nano_program_expected(const struct fes_nano_program *,
                                       uint32_t offset, uint32_t bytes, unsigned whole);
int fes_nano_program_build(const struct fes_nano_program *, uint32_t words[4]);
int fes_nano_program_enable_rom(struct fes_nano_program *,
    int (*read_rom)(void *, uint8_t result[FES_NANO_PROGRAM_ROM_HEADER_BYTES]));
/* Trusted platform opt-in, before any capture and after installing read_rom.
 * It replaces fixed v1/v2 capture with v3; requests cannot enable or downgrade
 * it. Captured role is available only after successful capture; it is not a
 * configuration-completion or live activation proof. */
int fes_nano_program_enable_roles(struct fes_nano_program *);
/* A matched cold platform can enable one exact sealed Spectrum companion
 * before capture. The policy must be immutable and remain valid for the
 * lifetime of this program instance. The platform stores it in read-only
 * memory. Its ROM is uploaded through the mailbox after activation. */
int fes_nano_program_enable_shared_core_shell(struct fes_nano_program *);
int fes_nano_program_enable_spectrum48(struct fes_nano_program *,
    const struct fes_nano_spectrum48_program *);
int fes_nano_program_matches_upload(const struct fes_nano_program *, uint32_t bytes,
                                    const struct fes_nano_spectrum48_program *);
int fes_nano_program_role(const struct fes_nano_program *, uint32_t *role, uint32_t *control_abi);
#ifdef __cplusplus
}
#endif
#endif
