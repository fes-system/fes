/* SPDX-License-Identifier: MIT */
/* A repeatable 640x480 TA workload, with one feature change per phase. */
#include <kos.h>
#include <dc/pvr.h>
#include <stdint.h>

/* No Maple, CD-ROM, or debug-console setup is needed after disc boot. */
KOS_INIT_FLAGS(INIT_IRQ | INIT_QUIET | INIT_NO_DCLOAD);

#ifndef HOLLY_FOLIAGE
#define HOLLY_FOLIAGE 0
#endif
#ifndef HOLLY_PHASE_FRAMES
#define HOLLY_PHASE_FRAMES 120
#endif

enum { SIZE = 64 };
static uint16_t pixels[SIZE * SIZE] __attribute__((aligned(32)));
static pvr_poly_hdr_t marker, floor_header, glass_header;
/* A boot probe can distinguish a guest startup stall from a render stall. */
volatile uint32_t holly_mixed_progress[4] = {0x484d4958, 0, 0, 0};
#if HOLLY_FOLIAGE
static pvr_poly_hdr_t foliage_header;
#endif

static unsigned morton(unsigned x, unsigned y) {
    unsigned p = 0;
    for (unsigned i = 0; i < 6; ++i)
        p |= (((y >> i) & 1u) | (((x >> i) & 1u) << 1)) << (2 * i);
    return p;
}

enum surface { FLOOR, GLASS, FOLIAGE };

static pvr_ptr_t texture(enum surface surface) {
    pvr_ptr_t storage = pvr_mem_malloc(sizeof(pixels));
    for (unsigned y = 0; y < SIZE; ++y) {
        for (unsigned x = 0; x < SIZE; ++x) {
            unsigned grid = ((x >> 3) ^ (y >> 3)) & 1;
            uint16_t color;
            if (surface == FLOOR)
                color = grid ? 0xb5ab : 0x5309;
            else if (surface == GLASS)
                color = grid ? 0x8cdf : 0x5afa;
            else {
                unsigned dx = x > 31 ? x - 31 : 31 - x;
                unsigned dy = y > 29 ? y - 29 : 29 - y;
                unsigned leaf = dx * 2 + dy < 35 && ((x + 2 * y) & 15) > 3;
                unsigned stem = dx <= 2 && y > 22 && y < 62;
                color = leaf || stem ? (grid ? 0xf6a3 : 0xf393) : 0x06a3;
            }
            pixels[morton(x, y)] = color;
        }
    }
    pvr_txr_load(pixels, storage, sizeof(pixels));
    return storage;
}

static void material(pvr_poly_hdr_t *header, int list, enum surface surface,
                     int format, int filter) {
    pvr_poly_cxt_t context;
    pvr_poly_cxt_txr(&context, list, format, SIZE, SIZE, texture(surface), filter);
    context.gen.culling = PVR_CULLING_NONE;
    context.gen.fog_type = PVR_FOG_DISABLE;
    if (surface == FLOOR) {
        context.txr.alpha = PVR_TXRALPHA_DISABLE;
        context.txr.env = PVR_TXRENV_MODULATEALPHA;
    }
    pvr_poly_compile(header, &context);
}

static void strip(float x0, float x1, float x2, float x3, float y0, float y1,
                  float z0, float z1, float u, float v, uint32_t color) {
    pvr_vertex_t vertices[4] __attribute__((aligned(32))) = {
        {PVR_CMD_VERTEX, x0, y0, z0, 0, 0, color, 0},
        {PVR_CMD_VERTEX, x1, y0, z0, u, 0, color, 0},
        {PVR_CMD_VERTEX, x2, y1, z1, 0, v, color, 0},
        {PVR_CMD_VERTEX_EOL, x3, y1, z1, u, v, color, 0},
    };
    pvr_prim(vertices, sizeof(vertices));
}

static void rectangle(float x, float y, float w, float h, float z, uint32_t color) {
    strip(x, x + w, x, x + w, y, y + h, z, z, 1, 1, color);
}

int main(void) {
    volatile uint32_t *const progress = (volatile uint32_t *)((uintptr_t)holly_mixed_progress | 0x20000000u);
    const pvr_init_params_t params = {
        .opb_sizes = {PVR_BINSIZE_16, PVR_BINSIZE_0, PVR_BINSIZE_32,
                      PVR_BINSIZE_0, HOLLY_FOLIAGE ? PVR_BINSIZE_16 : PVR_BINSIZE_0},
        .vertex_buf_size = 512 * 1024,
        .autosort_disabled = 0,
        .opb_overflow_count = 2,
    };
    progress[1] = 1;
    if (pvr_init(&params) < 0)
        return 1;
    progress[1] = 2;
    pvr_set_bg_color(0, 0, 0);

    pvr_poly_cxt_t context;
    pvr_poly_cxt_col(&context, PVR_LIST_OP_POLY);
    context.gen.culling = PVR_CULLING_NONE;
    context.gen.fog_type = PVR_FOG_DISABLE;
    pvr_poly_compile(&marker, &context);
    material(&floor_header, PVR_LIST_OP_POLY, FLOOR, PVR_TXRFMT_RGB565, PVR_FILTER_BILINEAR);
    progress[1] = 3;
    material(&glass_header, PVR_LIST_TR_POLY, GLASS, PVR_TXRFMT_ARGB4444, PVR_FILTER_NEAREST);
#if HOLLY_FOLIAGE
    material(&foliage_header, PVR_LIST_PT_POLY, FOLIAGE, PVR_TXRFMT_ARGB4444, PVR_FILTER_NEAREST);
    /* PVR PT_ALPHA_REF, scoped to this diagnostic. */
    *(volatile uint32_t *)0xa05f811c = 128;
#endif

    static const uint32_t markers[] = {0xffff2040, 0xff20ffff, 0xffffe020, 0xff20ff20};
    for (unsigned frame = 0; ; ++frame) {
        unsigned phase = (frame / HOLLY_PHASE_FRAMES) % (3 + HOLLY_FOLIAGE);
        unsigned motion = frame & 31;
        /* Keep startup observability out of the steady-state timing. */
        if (frame < 2) {
            progress[2] = frame;
            progress[3] = phase;
            progress[1] = 4;
        }
        pvr_wait_ready();
        if (frame < 2) progress[1] = 5;
        pvr_scene_begin();
        pvr_list_begin(PVR_LIST_OP_POLY);
        pvr_prim(&marker, sizeof(marker));
        rectangle(32, 32, 128, 40, 0.5f, markers[phase]);
        /* A narrow changing marker gives a motion check even with just the floor. */
        rectangle(174 + 2 * motion, 32, 12, 40, 0.5f, 0xffffffff);
        if (phase != 1) {
            pvr_prim(&floor_header, sizeof(floor_header));
            strip(224, 416, 128, 512, 208, 368, 0.125f, 0.3125f, 4, 4, 0xffffffff);
        }
        pvr_list_finish();
        if (frame < 2) progress[1] = 6;

        pvr_list_begin(PVR_LIST_TR_POLY);
        if (phase != 0) {
            pvr_prim(&glass_header, sizeof(glass_header));
            rectangle(264 + (int)motion - 16, 164, 112, 112, 0.625f, 0xffffffff);
            rectangle(204, 182, 136, 108, 0.375f, 0xffe0b0ff);
            /* Over 16 overlapping triangles in one tile, in scrambled Z order. */
            for (unsigned i = 0; i < 10; ++i)
                rectangle(286 + (i & 3), 202 + (i >> 2), 36, 36,
                          0.4375f + ((i * 3) % 10) * 0.015625f, 0xe0ffd0e0);
        }
        pvr_list_finish();
        if (frame < 2) progress[1] = 7;

#if HOLLY_FOLIAGE
        pvr_list_begin(PVR_LIST_PT_POLY);
        if (phase == 3) {
            pvr_prim(&foliage_header, sizeof(foliage_header));
            rectangle(276, 188, 88, 112, 0.6875f, 0xffffffff);
        }
        pvr_list_finish();
#endif
        pvr_scene_finish();
        if (frame < 2) progress[1] = 8;
    }
}
