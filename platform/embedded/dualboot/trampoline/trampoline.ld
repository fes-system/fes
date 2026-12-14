/* SPDX-License-Identifier: BSD-3-Clause */
ENTRY(_start)

MEMORY
{
	OCRAM (rwx) : ORIGIN = 0x00040000, LENGTH = 0x0000C000
}

SECTIONS
{
	. = ORIGIN(OCRAM);
	__image_start = .;

	.text : ALIGN(16) {
		KEEP(*(.text.entry))
		*(.text*)
	} > OCRAM

	.rodata : ALIGN(16) {
		*(.rodata*)
	} > OCRAM

	.data : ALIGN(16) {
		*(.data*)
		. = ALIGN(16);
	} > OCRAM

	__image_end = .;
	__image_copy_size = __image_end - __image_start;

	.bss (NOLOAD) : ALIGN(16) {
		__bss_start = .;
		*(.bss*)
		*(COMMON)
		. = ALIGN(16);
		__bss_end = .;
	} > OCRAM

	ASSERT(__bss_end <= ORIGIN(OCRAM) + 0x0000A000,
	       "Dual-boot trampoline exceeds 40 KiB OCRAM budget (stack at 0x4C000)")
	ASSERT((__image_copy_size & 15) == 0,
	       "Image copy size must be 16-byte aligned")
	ASSERT(((__bss_end - __bss_start) & 15) == 0,
	       "BSS size must be 16-byte aligned")

	/DISCARD/ : {
		*(.comment*)
		*(.note*)
		*(.eh_frame*)
	}
}
