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
    /* Check carry out of AL, AH and AX, borrow into ADC and signed
       overflow without carry on a 16-bit memory destination. */
    mov eax, 0x7654ffff
    xor ebx, ebx
    add al, 1
    setb bl
    adc ah, 0
    setb bh
    mov [bar+100], ebx
    sbb ax, 1
    adc ax, 1
    mov [bar+104], eax
    setb bl
    seto bh
    mov [bar+108], ebx
    mov word ptr [0x2aa2], 0x7fff
    adc word ptr [0x2aa2], 0
    setb bl
    seto bh
    mov [bar+112], ebx
    mov eax, [0x2aa0]
    mov [bar+116], eax
    /* Sign operations consume the returning result without disturbing
       its fraction, exponent or stack position. */
    fld1
    fadd st, st(0)
    fchs
    fst dword ptr [bar+120]
    fabs
    fstp dword ptr [bar+124]
    fldz
    fchs
    fstp dword ptr [bar+128]
    mov eax, 0x12340082
    mov edx, 0xdeadbeef
    cbw
    mov [bar+132], eax
    cwd
    mov [bar+136], edx
    cdq
    mov [bar+140], edx
    cwde
    cdq
    mov [bar+144], edx
    mov eax, 0xabcd8001
    xor ebx, ebx
    sar ax, 1
    setb bl
    mov [bar+148], eax
    shr ax, 15
    setb bh
    mov [bar+152], eax
    mov [bar+156], ebx
    mov ecx, 15
    shl ax, cl
    shl ax, 1
    setb bl
    seto bh
    mov [bar+160], ebx
    mov [bar+164], eax
    /* Equal signed zeroes, negative order, greater and unordered. */
    fldz
    fldz
    fchs
    fcompp
    fnstsw ax
    and eax, 0x4500
    mov [bar+168], eax
    fld1
    fchs
    fld1
    fadd st, st(0)
    fchs
    fcompp
    fnstsw ax
    and eax, 0x4500
    mov [bar+172], eax
    fldz
    fld1
    fcompp
    fnstsw ax
    and eax, 0x4500
    mov [bar+176], eax
    mov dword ptr [0x2aa0], 0x7fc00000
    fld1
    fcomp dword ptr [0x2aa0]
    fnstsw ax
    and eax, 0x4501
    mov [bar+180], eax
    /* Rename a pending 1/3, a shared-lane sum with zero and
       a short-lane sum. Check the exact quotient and precision flag. */
    mov dword ptr [0x2aa4], 0x127f
    fldcw word ptr [0x2aa4]
    mov dword ptr [0x2aa8], 0x40400000
    fld1
    fdiv dword ptr [0x2aa8]
    fldz
    fld1
    faddp
    fld1
    fadd st, st(0)
    fxch st(2)
    fstp qword ptr [0x2ab0]
    fmulp
    fstp dword ptr [bar+184]
    mov eax, [0x2ab0]
    mov [bar+188], eax
    mov eax, [0x2ab4]
    mov [bar+192], eax
    fnstsw ax
    and eax, 0x3820
    mov [bar+196], eax
    mov dword ptr [bar+0x128], 1
    ud2
divide:
    mov eax, [esp+4]
    imul eax, eax, -3
    mov edx, -1
    mov ecx, 7
    idiv ecx
    ret 4
