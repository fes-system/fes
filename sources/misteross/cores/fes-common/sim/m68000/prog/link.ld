/* SPDX-License-Identifier: GPL-3.0-or-later */
OUTPUT_ARCH(m68k)
ENTRY(start)
SECTIONS
{
    . = 0;
    .text : { *start.o(.text) *(.text*) *(.rodata*) *(.data*) }
    . = ALIGN(4);
    .bss : { __bss_start = .; *(.bss*) *(COMMON) . = ALIGN(4); __bss_end = .; }
    /DISCARD/ : { *(.note*) *(.comment*) *(.eh_frame*) }
}
