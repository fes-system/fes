/* SPDX-License-Identifier: GPL-3.0-or-later */
/* A volatile GBA diagnostic for the MiSTer core's built-in homebrew BIOS. */
.syntax unified
.arm
.section .text
    b start
    .org 0xa0
    .ascii "FES GBA TEST"
    .ascii "FESG00"
    .byte 0x96
    .org 0xbd
    .byte 0xa4                  /* header checksum */
    .org 0xc0
start:
    mov r0, #0x04000000
    ldr r1, =0x0403             /* mode 3, BG2 */
    strh r1, [r0]
    mov r1, #0x80               /* sound master enable */
    strh r1, [r0, #0x84]
    mov r1, #0x200
    strh r1, [r0, #0x88]        /* sound output bias */
    ldr r1, =0x2277             /* PSG channel 2, both speakers */
    strh r1, [r0, #0x80]
    mov r1, #2                  /* PSG at full ratio */
    strh r1, [r0, #0x82]
    ldr r1, =0xf080
    strh r1, [r0, #0x68]        /* 50% square wave, constant level */
    ldr r1, =0x86d6
    strh r1, [r0, #0x6c]        /* restart A4 square wave */

    mov r2, #0x06000000
    adr r3, colors
    mov r4, #3
bars:
    ldrh r1, [r3], #2
    ldr r5, =9600               /* 240 pixels × 40 lines */
bar:
    strh r1, [r2], #2
    subs r5, r5, #1
    bne bar
    subs r4, r4, #1
    bne bars
    ldr r8, =0x0600f000          /* key legend starts at line 128 */
frame:
    ldrh r1, [r0, #6]
    cmp r1, #160
    bne frame
    add r3, r0, #0x100
    ldrh r3, [r3, #0x30]       /* KEYINPUT, ten active-low buttons */
    mov r5, #16
    mov r2, r8
row:
    mov r4, #1
keys:
    tst r3, r4
    ldreq r1, =0x7fff           /* white button indicator */
    movne r1, #0
    mov r6, #18
key_pixels:
    strh r1, [r2], #2
    subs r6, r6, #1
    bne key_pixels
    mov r6, #6
    mov r1, #0
gap_pixels:
    strh r1, [r2], #2
    subs r6, r6, #1
    bne gap_pixels
    lsl r4, r4, #1
    cmp r4, #1024
    bne keys
    subs r5, r5, #1
    bne row
wait_scan:
    ldrh r1, [r0, #6]
    cmp r1, #160
    beq wait_scan
    b frame
.align 2
colors:
    .hword 0x001f, 0x03e0, 0x7c00
.ltorg
