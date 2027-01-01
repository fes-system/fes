/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Linker script for freestanding fes.appcore.v1 PIE ELF64 AArch64 binaries.
 *
 * Layout satisfies all 7 ADR 0020 §6 admission rules across Python, Go, and C++
 * validators:
 *   - Non-zero page-aligned base (0x1000) so no function pointer equals 0.
 *   - Strict W^X PT_LOAD separation: :rx (5), :ro (4), :rw (6).
 *   - All relocated sections (.dynamic, .data.rel.ro, .got, .fes_appcore_exports,
 *     .data) live in the writable non-exec :rw segment so every R_AARCH64_RELATIVE
 *     r_offset targets PF_W && !PF_X.
 *   - No PT_INTERP, no .note*, no .comment, no .eh_frame*.
 */

OUTPUT_FORMAT("elf64-littleaarch64")
OUTPUT_ARCH(aarch64)

PHDRS
{
    rx      PT_LOAD    FLAGS(5); /* PF_R | PF_X */
    ro      PT_LOAD    FLAGS(4); /* PF_R */
    rw      PT_LOAD    FLAGS(6); /* PF_R | PF_W */
    dynamic PT_DYNAMIC FLAGS(6); /* PF_R | PF_W */
}

SECTIONS
{
    . = 0x1000;

    .text : ALIGN(4096) {
        *(.text .text.*)
    } :rx

    . = ALIGN(4096);

    .rodata : ALIGN(4096) {
        *(.rodata .rodata.*)
    } :ro

    .hash     : { *(.hash) }     :ro
    .gnu.hash : { *(.gnu.hash) } :ro
    .dynsym   : { *(.dynsym) }   :ro
    .dynstr   : { *(.dynstr) }   :ro
    .rela.dyn : { *(.rela.dyn) } :ro

    . = ALIGN(4096);

    .dynamic : ALIGN(4096) {
        *(.dynamic)
    } :rw :dynamic

    .data.rel.ro : ALIGN(8) {
        *(.data.rel.ro .data.rel.ro.*)
    } :rw

    .got : ALIGN(8) {
        *(.got .got.*)
    } :rw

    .got.plt : ALIGN(8) {
        *(.got.plt .igot.plt)
    } :rw

    .fes_appcore_exports : ALIGN(8) {
        KEEP(*(.fes_appcore_exports))
    } :rw

    .data : ALIGN(8) {
        *(.data .data.*)
    } :rw

    .bss (NOLOAD) : ALIGN(8) {
        *(.bss .bss.*)
        *(COMMON)
    } :rw

    /DISCARD/ : {
        *(.interp)
        *(.note .note.*)
        *(.comment)
        *(.eh_frame .eh_frame.*)
        *(.gcc_except_table .gcc_except_table.*)
        *(.gnu.version*)
    }
}
