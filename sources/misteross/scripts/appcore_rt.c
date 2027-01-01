/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Minimal freestanding memory primitives for fes.appcore.v1 binaries.
 * Hidden visibility prevents GCC -O2 libcall lowering from emitting SHN_UNDEF.
 */
#include <stddef.h>
#include <stdint.h>

#define FES_RT_HIDDEN __attribute__((visibility("hidden")))

FES_RT_HIDDEN void *memcpy(void *dst, const void *src, size_t n) {
    unsigned char *d = (unsigned char *)dst;
    const unsigned char *s = (const unsigned char *)src;
    while (n >= 8u && (((uintptr_t)d | (uintptr_t)s) & 7u) == 0u) {
        *(uint64_t *)d = *(const uint64_t *)s;
        d += 8u;
        s += 8u;
        n -= 8u;
    }
    while (n--) {
        *d++ = *s++;
    }
    return dst;
}

FES_RT_HIDDEN void *memmove(void *dst, const void *src, size_t n) {
    unsigned char *d = (unsigned char *)dst;
    const unsigned char *s = (const unsigned char *)src;
    if (d == s || n == 0u) {
        return dst;
    }
    if (d < s) {
        return memcpy(dst, src, n);
    }
    d += n;
    s += n;
    while (n--) {
        *--d = *--s;
    }
    return dst;
}

FES_RT_HIDDEN void *memset(void *dst, int c, size_t n) {
    unsigned char *d = (unsigned char *)dst;
    unsigned char b = (unsigned char)c;
    if (n >= 8u && ((uintptr_t)d & 7u) == 0u) {
        uint64_t w = (uint64_t)b * 0x0101010101010101ULL;
        while (n >= 8u) {
            *(uint64_t *)d = w;
            d += 8u;
            n -= 8u;
        }
    }
    while (n--) {
        *d++ = b;
    }
    return dst;
}

FES_RT_HIDDEN int memcmp(const void *a, const void *b, size_t n) {
    const unsigned char *pa = (const unsigned char *)a;
    const unsigned char *pb = (const unsigned char *)b;
    while (n--) {
        if (*pa != *pb) {
            return (int)*pa - (int)*pb;
        }
        pa++;
        pb++;
    }
    return 0;
}
