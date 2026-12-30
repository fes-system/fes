# SPDX-License-Identifier: GPL-3.0-or-later
# DOSBox-X diagnostic only. Assemble a small .sst payload into a DOS .COM.
# Run on a clean emulator with EMS and XMS off, in real mode.
.code16
.intel_syntax noprefix
.global _start
_start:
    mov dx, 0xcf8
    mov ebx, 0x80000000
scan:
    mov eax, ebx
    out dx, eax
    add dx, 4
    in eax, dx
    sub dx, 4
    cmp eax, 0x0001121a
    je found
    add ebx, 0x800
    cmp ebx, 0x80010000
    jb scan
    mov ax, 0x4c01
    int 0x21
found:
    lea eax, [ebx+0x10]
    out dx, eax
    add dx, 4
    in eax, dx
    and eax, 0xffffff00
    mov ebp, eax
    sub dx, 4
    xor eax, eax
    out dx, eax
    cmp ebp, 0xd0000000
    jne fail

    # Load a flat ES descriptor, restoring real mode before issuing writes.
    cli
    push es
    xor eax, eax
    mov ax, ds
    shl eax, 4
    add eax, offset gdt
    mov dword ptr [gdtr+2], eax
    sgdt [saved]
    lgdt [gdtr]
    mov eax, cr0
    or al, 1
    mov cr0, eax
    mov bx, 8
    mov es, bx
    and al, 0xfe
    mov cr0, eax
    lgdt [saved]
    mov si, offset commands
    mov cx, (end_commands-commands)/8
submit:
    lodsd
    mov edi, eax
    lodsd
    mov es:[ebp+edi], eax
    loop submit
    pop es
    sti
    mov ax, 0x4c00
    int 0x21
fail:
    mov ax, 0x4c02
    int 0x21
gdt:
    .quad 0
    .quad 0x00cf92000000ffff
gdtr:
    .word 15
    .long 0
saved:
    .space 6
commands:
    .incbin "scene.sst"
end_commands:
.if ((end_commands-commands)%8) || (end_commands-commands<8) || (end_commands-commands>60000)
    .error "expected 1..7500 complete SST-1 records"
.endif
