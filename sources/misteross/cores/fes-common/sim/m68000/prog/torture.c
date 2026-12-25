// SPDX-License-Identifier: GPL-3.0-or-later
// A program for the FES 68000. It reports a stream of numbers through emit().
// The bench compiles this file for the host as well and compares the streams,
// so nothing in here may depend on byte order or pointer size.
#include <stdint.h>

void emit(uint32_t v);

typedef uint8_t u8;
typedef uint16_t u16;
typedef uint32_t u32;
typedef uint64_t u64;
typedef int16_t s16;
typedef int32_t s32;

static u32 seed;
static u32 rnd(void) { seed ^= seed << 13; seed ^= seed >> 17; seed ^= seed << 5; return seed; }

static u32 sum;
static void add(u32 v) { sum = ((sum << 5) | (sum >> 27)) + (v ^ 0x9E3779B9u); }

#ifdef __m68k__
// The 68000 has 16 bit multiply and divide only, and the compiler's own
// library is built for the 68020.
static inline u32 mulu(u16 a, u16 b) {       // in C gcc would make this a call to __mulsi3
    u32 r = a;
    __asm__("mulu.w %1,%0" : "+d"(r) : "dm"(b) : "cc");
    return r;
}
u32 __mulsi3(u32 a, u32 b) {
    return mulu((u16)a, (u16)b) + ((mulu((u16)(a >> 16), (u16)b) + mulu((u16)a, (u16)(b >> 16))) << 16);
}
static u32 divmod(u32 a, u32 b, u32 *rem) {
    u32 q = 0, r = 0;
    for (int i = 32; i; i--) {
        r = r << 1 | a >> 31; a <<= 1; q <<= 1;
        if (r >= b) { r -= b; q |= 1; }
    }
    *rem = r;
    return q;
}
u32 __udivsi3(u32 a, u32 b) { u32 r; return divmod(a, b, &r); }
u32 __umodsi3(u32 a, u32 b) { u32 r; divmod(a, b, &r); return r; }
s32 __divsi3(s32 a, s32 b) {
    u32 r, q = divmod(a < 0 ? -(u32)a : (u32)a, b < 0 ? -(u32)b : (u32)b, &r);
    return (a < 0) != (b < 0) ? -(s32)q : (s32)q;
}
s32 __modsi3(s32 a, s32 b) {
    u32 r; divmod(a < 0 ? -(u32)a : (u32)a, b < 0 ? -(u32)b : (u32)b, &r);
    return a < 0 ? -(s32)r : (s32)r;
}
#endif

static void arithmetic(void) {
    for (int i = 0; i < 6; i++) {
        u32 a = rnd(), b = rnd();
        add(a + b); add(a - b); add(a * b); add(a & b); add(a | ~b); add(a ^ b); add(-a);
        add((u32)(u16)a * (u16)b); add((u32)((s32)(s16)a * (s16)b));
        add(a / ((u16)b | 1u)); add(a % ((u16)b | 1u));
        add((u32)((s32)a / ((s32)(s16)b | 1) ));
        add((u32)((s32)(s16)a / ((s16)b | 1))); add((u32)((s32)(s16)a % ((s16)b | 1)));
        add((u8)a + (u32)(u8)b); add((u32)(s32)(int8_t)a);
        add((s32)a < (s32)b); add(a < b); add((s16)a >= (s16)b); add((u8)a > (u8)b);
        for (int n = 0; n < 32; n += 9) {
            add(a << n); add(a >> n); add((u32)((s32)a >> n)); add((u16)((u16)b >> (n & 15)));
            add(a << n | a >> ((32 - n) & 31));
        }
    }
    emit(sum);
}

static void wide(void) {
    u64 x = 1, y = 0xFFFFFFFF00000001ull;
    for (int i = 0; i < 40; i++) {
        u64 z = x + y; y = x ^ (y << 1); x = z - (y >> 1);
        add((u32)x); add((u32)(x >> 32)); add(x > y);
    }
    emit(sum);
}

static u16 table[120];
static void quick(u16 *a, int lo, int hi) {
    if (lo >= hi) return;
    u16 p = a[(lo + hi) >> 1]; int i = lo, j = hi;
    while (i <= j) {
        while (a[i] < p) i++;
        while (a[j] > p) j--;
        if (i <= j) { u16 t = a[i]; a[i++] = a[j]; a[j--] = t; }
    }
    quick(a, lo, j); quick(a, i, hi);
}
static void sorting(void) {
    for (int i = 0; i < 120; i++) table[i] = (u16)rnd();
    quick(table, 0, 119);
    for (int i = 0; i < 120; i++) { add(table[i]); if (i && table[i] < table[i - 1]) emit(0xBAD); }
    emit(sum);
}

static u8 text[200], copy[220];
static void bytes(void) {
    for (int i = 0; i < 200; i++) text[i] = (u8)(rnd() >> 11);
    u32 crc = ~0u;
    for (int i = 0; i < 200; i++) {
        crc ^= text[i];
        for (int k = 0; k < 8; k++) crc = crc & 1 ? crc >> 1 ^ 0xEDB88320u : crc >> 1;
    }
    emit(~crc);
    for (int off = 0; off < 2; off++) {
        for (int i = 0; i < 220; i++) copy[i] = 0xA5;
        for (int i = 0; i < 200; i++) copy[i + off] = text[i];
        for (int i = 199; i > 0; i--) copy[i] = copy[i - 1];        // overlapping
        for (int i = 0; i < 220; i += 7) add(copy[i]);
    }
    emit(sum);
}

static int queens(int n, u32 cols, u32 left, u32 right) {
    u32 all = (1u << n) - 1; int found = 0;
    if (cols == all) return 1;
    for (u32 free = all & ~(cols | left | right); free; ) {
        u32 bit = free & -free; free ^= bit;
        found += queens(n, cols | bit, (left | bit) << 1, (right | bit) >> 1);
    }
    return found;
}

static void mandelbrot(void) {
    for (int y = -4; y < 4; y++) for (int x = -6; x < 3; x++) {
        s32 cr = x * 1024, ci = y * 1024, r = 0, i = 0; int n = 0;            // 4.12 fixed point
        while (n < 20) {
            s32 rr = (s32)(s16)r * (s16)r >> 12, ii = (s32)(s16)i * (s16)i >> 12;
            if (rr + ii > 16384) break;
            i = ((s32)(s16)r * (s16)i >> 11) + ci; r = rr - ii + cr; n++;
        }
        add((u32)n);
    }
    emit(sum);
}

// 16 BCD digits: the 68000 does it with ABCD and SBCD -(An),-(An)
static void bcd(u8 *d, const u8 *s, int subtract) {
#ifdef __m68k__
    u8 *de = d + 8; const u8 *se = s + 8; int n = 7;
    if (subtract)
        __asm__ volatile("move.w #4,%%ccr\n1: sbcd -(%1),-(%0)\n dbra %2,1b" : "+a"(de), "+a"(se), "+d"(n) : : "cc", "memory");
    else
        __asm__ volatile("move.w #4,%%ccr\n1: abcd -(%1),-(%0)\n dbra %2,1b" : "+a"(de), "+a"(se), "+d"(n) : : "cc", "memory");
#else
    int c = 0;
    for (int i = 7; i >= 0; i--) {
        int a = (d[i] >> 4) * 10 + (d[i] & 15), b = (s[i] >> 4) * 10 + (s[i] & 15);
        int r = subtract ? a - b - c : a + b + c;
        c = subtract ? r < 0 : r > 99;
        r = (r + 100) % 100;
        d[i] = (u8)(r / 10 << 4 | r % 10);
    }
#endif
}
static void decimal(void) {
    static u8 a[8], b[8];
    for (int i = 0; i < 8; i++) { a[i] = 0; b[i] = (u8)((rnd() % 10) << 4 | rnd() % 10); }
    for (int n = 0; n < 24; n++) { bcd(a, b, n % 3 == 2); for (int i = 0; i < 8; i++) add(a[i]); }
    emit(sum);
}

// block copy with MOVEM, the usual fast copy loop
static u32 block[2][32];
static void blocks(void) {
    for (int i = 0; i < 32; i++) block[0][i] = rnd();
#ifdef __m68k__
    u32 *s = block[0], *d = block[1] + 32; int n = 3;
    __asm__ volatile("1: movem.l (%0)+,%%d1-%%d5/%%a2-%%a4\n movem.l %%d1-%%d5/%%a2-%%a4,-(%1)\n dbra %2,1b"
                     : "+a"(s), "+a"(d), "+d"(n) : : "d1", "d2", "d3", "d4", "d5", "a2", "a3", "a4", "cc", "memory");
#else
    for (int n = 0; n < 4; n++) for (int i = 0; i < 8; i++) block[1][24 - 8 * n + i] = block[0][8 * n + i];
#endif
    for (int i = 0; i < 32; i++) add(block[1][i]);
    emit(sum);
}

struct node { struct node *next; u16 key; u8 tag[3]; };
static struct node pool[24];
static void lists(void) {
    struct node *head = 0;
    for (int i = 0; i < 24; i++) {
        struct node *n = &pool[i], **at = &head;
        n->key = (u16)(rnd() & 0x3FF); n->tag[0] = (u8)i; n->tag[2] = (u8)(i * 7);
        while (*at && (*at)->key < n->key) at = &(*at)->next;
        n->next = *at; *at = n;
    }
    for (struct node *n = head; n; n = n->next) { add(n->key); add(n->tag[0] + 256u * n->tag[2]); }
    emit(sum);
}

void torture(void) {
    seed = 2463534242u; sum = 0;
    arithmetic(); wide(); sorting(); bytes();
    emit((u32)queens(5, 0, 0, 0));
    mandelbrot(); decimal(); blocks(); lists();
}
