/* SPDX-License-Identifier: GPL-3.0-or-later
 * Private-RAM and BAR smoke test.  Flat CS, DS, ES and SS, no BIOS.
 * Deliberately start the first immediate (and several operands) across
 * cache lines.  No program output is supplied as input to the processor.
 */
.code32
.intel_syntax noprefix
.global _start
.equ bar, 0xd0000000
.equ ticks, 0x30004
_start:
    mov eax, 0xbadc0ffe
    mov ah, 0x81
    movsx edx, ah
    mov [bar+4], edx
    mov [0x8001e], eax
    /* Force writeback, on both sides of that split operand. */
    mov ebx, [0xa1020]
    mov ebx, [0xa1000]
    mov ebx, [0xc2020]
    mov ebx, [0xc2000]
    mov edx, [0x8001e]
    mov [bar+8], edx
    xor eax, eax
    mov ecx, 15
1:  add eax, ecx
    dec ecx
    jne 1b
    push eax
    call divide
    mov [bar+12], eax
    mov [bar+16], edx
    mov esi, 0x8001e
    mov edi, 0x4001f
    mov ecx, 4
    rep movsb
    rep movsd
    mov eax, [edi-4]
    mov [bar+20], eax
    mov [bar+24], edi
    mov eax, [bar]
    mov [bar+28], eax
    mov eax, [ticks]
    mov [bar+32], eax

    mov dword ptr [esi+3], 5
    fild dword ptr [esi+3]
    fld1
    fadd st, st(1)
    fxch st(1)
    fmulp
    fld1
    fdivrp
    fst qword ptr [edi-6]
    fstp dword ptr [esi]
    mov eax, [edi-2]
    mov [bar+36], eax
    mov eax, [esi]
    mov [bar+40], eax
    fld1
    fldz
    fcompp
    fnstsw ax
    sahf
    setb al
    movzx eax, al
    mov [bar+44], eax

    mov edi, 0x50000
    mov word ptr [edi+28], 0x1510
    mov word ptr [edi+34], 0x1000
    mov word ptr [edi+16], 0x1010
    mov dword ptr [0x11010], 0x0003001a
    mov dword ptr [0x1101e], 0x20000020
    mov eax, 0x0300
    mov ebx, 0x2f
    mov byte ptr [0x20020], 6
    int 0x31
    mov edx, [0x20021]
    mov [bar+48], edx
    mov byte ptr [0x20020], 12
    int 0x31
    mov edx, [0x20021]
    mov [bar+52], edx
    push 0x13572468
    pop dword ptr [esp-20]
    mov edx, [esp-20]
    mov [bar+56], edx
    mov ecx, 4
    push 0x22113742
    pop dword ptr [esp+ecx*4]
    mov edx, [esp+16]
    mov [bar+60], edx
    /* A high tag folds onto sets 927 and 926. Displace both lines
       with a zero tag and read the split dword back from guest RAM. */
    mov dword ptr [0x1fe001e], 0x5ab3dc71
    mov eax, [0x1fc1000]
    mov eax, [0x1fc1020]
    mov eax, [0x73e0]
    mov eax, [0x73c0]
    mov eax, [0x1fe001e]
    mov [bar+64], eax
    /* Consume pending arithmetic through both physical slots, including
       a renamed product stored directly to the posted-write port. */
    fld1
    fadd st, st(0)
    fld1
    fadd st, st(1)
    fxch st(1)
    fmul st, st(1)
    fstp dword ptr [bar+68]
    fstp dword ptr [bar+72]
    /* All three lines map to set 341. Reuse the first line before
       allocating the third, then read all three back after eviction. */
    mov dword ptr [0x2aa0], 0x12345678
    mov word ptr [0x2aa1], 0xcdef
    mov byte ptr [0x2aa3], 0xab
    mov dword ptr [0xaea0], 2
    mov eax, [0x2aa0]
    mov dword ptr [0x122a0], 3
    mov eax, [0xaea0]
    mov [bar+76], eax
    mov eax, [0x2aa0]
    mov [bar+80], eax
    mov eax, [0x122a0]
    mov [bar+84], eax
    push es
    push 0
    pop es
    mov eax, es
    mov [bar+88], eax
    pop es
    mov eax, es
    mov [bar+92], eax
    push ds
    pop ds
    mov [bar+96], esp
    mov dword ptr [bar+0x128], 1
    ud2
divide:
    mov eax, [esp+4]
    imul eax, eax, -3
    mov edx, -1
    mov ecx, 7
    idiv ecx
    ret 4
