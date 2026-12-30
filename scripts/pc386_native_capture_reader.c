// SPDX-License-Identifier: MIT
// Read completed native VGA and PCM from a running pc386.
#define _GNU_SOURCE
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <inttypes.h>
#include <limits.h>
#include <linux/tcp.h>
#include <poll.h>
#include <pthread.h>
#include <sched.h>
#include <signal.h>
#include <stdatomic.h>
#include <stddef.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/uio.h>
#include <time.h>
#include <unistd.h>

#include "../image/kernel/fes-window/fes_window.h"

#if __BYTE_ORDER__ != __ORDER_LITTLE_ENDIAN__
#error The pc386 capture window and native stream are little-endian.
#endif

enum {
    SLOT_COUNT = 3,
    SLOT_BYTES = 2 * 1024 * 1024,
    TRAILER = SLOT_BYTES - 64,
    STRIDE = 3200,
    INDEX8_STRIDE = 800,
    PALETTE_OFFSET = 0x1ff800,
    PALETTE_TRAILER_DELTA_WORDS = (TRAILER - PALETTE_OFFSET) / 4,
    MAX_WIDTH = 800,
    MAX_HEIGHT = 600,
    VIEW_BYTES = SLOT_COUNT * SLOT_BYTES,
    WINDOW_OFFSET = 0x00a00000,
    AUDIO_SLOTS = 64,
    AUDIO_SLOT_BYTES = 1024,
    AUDIO_SAMPLES = 256,
    AUDIO_HEAD = AUDIO_SLOTS * AUDIO_SLOT_BYTES,
    AUDIO_VIEW_BYTES = AUDIO_HEAD + 4096,
    AUDIO_FIXTURE_OFFSET = 0x605000,
    DE25_AUDIO_OFFSET = 0x01005000,
    MAX_CAPTURE_SECONDS = 1800,
};

static const off_t window_base = 0x30a00000;
static const off_t audio_base = 0x31005000;
static const uint32_t magic = 0x31435646;  // FVC1
static const uint32_t magic_index8 = 0x31495646;  // FVI1
static const uint32_t audio_magic = 0x314d4350;  // PCM1
// Nanoseconds per tick as an exact rational. DE10 runs at 61.44 MHz.
static uint32_t ns_numerator = 3125, ns_denominator = 192;
static const uint64_t second = 1000000000;
_Static_assert(ATOMIC_BOOL_LOCK_FREE == 2, "managed stop requires a lock-free signal flag");
static atomic_bool stop_requested;

// Managed workers expose the cause through waitpid even when their output
// transport is unavailable. The diagnostic CLI keeps its historical 0/1 exit.
enum reader_result {
    READER_OK = 0, READER_ERROR = 1,
    VIDEO_NO_PUBLICATION = 10, VIDEO_SEQUENCE_GAP = 11, VIDEO_TOKEN_CHANGED = 12,
    VIDEO_CRC_MISMATCH = 13, VIDEO_GEOMETRY = 14, VIDEO_CLOCK = 15, AUDIO_RING = 16,
    CAPTURE_WINDOW = 17,
    VIDEO_QUEUE_OVERFLOW = 20, AUDIO_QUEUE_OVERFLOW = 21,
    TRANSPORT_SEND = 30, TRANSPORT_TIMEOUT = 31, TRANSPORT_CONNECT = 32,
};

static const char *const failure_reason[] = {
    [READER_OK] = "none", [READER_ERROR] = "reader_error",
    [VIDEO_NO_PUBLICATION] = "video_no_publication", [VIDEO_SEQUENCE_GAP] = "video_sequence_gap",
    [VIDEO_TOKEN_CHANGED] = "video_token_changed", [VIDEO_CRC_MISMATCH] = "video_crc_mismatch",
    [VIDEO_GEOMETRY] = "video_geometry", [VIDEO_CLOCK] = "video_clock", [AUDIO_RING] = "audio_ring",
    [CAPTURE_WINDOW] = "capture_window",
    [VIDEO_QUEUE_OVERFLOW] = "video_queue_overflow", [AUDIO_QUEUE_OVERFLOW] = "audio_queue_overflow",
    [TRANSPORT_SEND] = "transport_send", [TRANSPORT_TIMEOUT] = "transport_timeout",
    [TRANSPORT_CONNECT] = "transport_connect",
};

static enum reader_result transport_result(int error)
{
    return error == ETIMEDOUT ? TRANSPORT_TIMEOUT : TRANSPORT_SEND;
}

static void request_stop(int signo)
{
    (void)signo;
    atomic_store_explicit(&stop_requested, true, memory_order_relaxed);
}

struct frame {
    volatile const uint32_t *slot;
    volatile const uint32_t *trailer;
    unsigned index;
    uint32_t sequence;
    unsigned width, height;
    uint64_t ticks;
    uint32_t crc;
    uint32_t magic;
};

struct stage {
    uint64_t calls, total_ns, max_ns;
};

struct profile {
    struct stage select, cache_map, cache_invalidate, copy, cache_revoke, crc, video_send, audio, audio_send;
    struct stage idle_wait, socket_write, socket_writable;
    uint64_t start, first_valid, last_valid, first_pts, last_pts;
    uint64_t copied_bytes, sent_bytes, sequence_gaps;
    unsigned valid, sent, token_failures, crc_failures;
    unsigned queue_video_drops, queue_audio_overflows, video_queue_peak, audio_queue_peak;
    int sender_errno;
    uint64_t producer_ns, flush_ns;
    uint64_t max_poll_interval_ns, max_valid_interval_ns;
    uint64_t audio_blocks, sent_audio_blocks, audio_pending_polls;
    uint32_t observed_sequence, last_valid_sequence, gap_expected, gap_observed;
    uint32_t tcp_samples, tcp_retrans, tcp_max_rtt_us, tcp_max_unsent_bytes, tcp_min_window_bytes;
    uint64_t tcp_busy_us, tcp_rwnd_limited_us, tcp_sndbuf_limited_us, tcp_sender_cpu_ns;
    socklen_t tcp_info_bytes;
    bool video_crc_on_receiver;
};

enum video_mode { VIDEO_UNCACHED, VIDEO_CACHED_FRAME, VIDEO_PERSISTENT_NC, VIDEO_PERSISTENT_CACHED };

struct video_view {
    void *uncached;
    void *trailer_maps[SLOT_COUNT];
    void *persistent[SLOT_COUNT];
    volatile const uint32_t *slots[SLOT_COUNT], *trailers[SLOT_COUNT];
    size_t page, pixel_span;
    int grant_fds[SLOT_COUNT];
    unsigned grant_count;
    int cache_device;
    enum video_mode mode;
    bool de25;
};

static uint32_t crc_table[8][256];

static void init_crc(void)
{
    for (unsigned i = 0; i < 256; ++i) {
        uint32_t crc = i;
        for (unsigned bit = 0; bit < 8; ++bit)
            crc = (crc >> 1) ^ ((crc & 1) ? 0xedb88320u : 0);
        crc_table[0][i] = crc;
    }
    for (unsigned table = 1; table < 8; ++table) {
        for (unsigned i = 0; i < 256; ++i) {
            uint32_t previous = crc_table[table - 1][i];
            crc_table[table][i] = (previous >> 8) ^ crc_table[0][previous & 255];
        }
    }
}

static uint32_t crc32(const uint32_t *words, size_t count)
{
    uint32_t crc = UINT32_MAX;
    for (; count >= 2; words += 2, count -= 2) {
        uint32_t first = crc ^ words[0];
        uint32_t second_word = words[1];
        crc = crc_table[7][first & 255] ^ crc_table[6][(first >> 8) & 255] ^
              crc_table[5][(first >> 16) & 255] ^ crc_table[4][first >> 24] ^
              crc_table[3][second_word & 255] ^ crc_table[2][(second_word >> 8) & 255] ^
              crc_table[1][(second_word >> 16) & 255] ^ crc_table[0][second_word >> 24];
    }
    if (count) {
        crc ^= *words;
        crc = crc_table[3][crc & 255] ^ crc_table[2][(crc >> 8) & 255] ^
              crc_table[1][(crc >> 16) & 255] ^ crc_table[0][crc >> 24];
    }
    return ~crc;
}

struct source_clock_spec {
    const char *name;
    uint32_t ns_numerator;
    uint32_t ns_denominator;
};

static const struct source_clock_spec *find_source_clock(const char *name)
{
    static const struct source_clock_spec clocks[] = {
        {"de10", 3125, 192},
        {"de25-486sx", 390, 47},
        {"de25-486dx", 375, 47},
        // fes.pcp5 package profile C0=43: 1e9 / (50 MHz * 188 / (3 * 43)) = 645/47 ns.
        {"de25-pcp5", 645, 47},
    };
    for (size_t i = 0; i < sizeof(clocks) / sizeof(clocks[0]); ++i) {
        if (!strcmp(clocks[i].name, name))
            return &clocks[i];
    }
    return NULL;
}

static uint64_t now_ns(void)
{
    struct timespec value;
    if (clock_gettime(CLOCK_MONOTONIC, &value) != 0) {
        perror("clock_gettime");
        exit(1);
    }
    return (uint64_t)value.tv_sec * second + (uint64_t)value.tv_nsec;
}

static uint64_t ticks_to_ns(uint64_t ticks)
{
    return ticks / ns_denominator * ns_numerator +
        ticks % ns_denominator * ns_numerator / ns_denominator;
}

static void record_stage(struct stage *stage, uint64_t elapsed)
{
    ++stage->calls;
    stage->total_ns += elapsed;
    if (elapsed > stage->max_ns)
        stage->max_ns = elapsed;
}

static void print_stage(const char *name, const struct stage *stage)
{
    fprintf(stderr, ",\"%s\":{\"calls\":%" PRIu64 ",\"total_ns\":%" PRIu64
            ",\"max_ns\":%" PRIu64 "}", name, stage->calls, stage->total_ns, stage->max_ns);
}

static void sample_tcp(int fd, struct profile *p)
{
    struct tcp_info info = {0};
    socklen_t bytes = sizeof(info);
    if (getsockopt(fd, IPPROTO_TCP, TCP_INFO, &info, &bytes) < 0)
        return;
    ++p->tcp_samples;
    p->tcp_info_bytes = bytes;
    p->tcp_retrans = info.tcpi_total_retrans;
    if (info.tcpi_rtt > p->tcp_max_rtt_us)
        p->tcp_max_rtt_us = info.tcpi_rtt;
    if (info.tcpi_notsent_bytes > p->tcp_max_unsent_bytes)
        p->tcp_max_unsent_bytes = info.tcpi_notsent_bytes;
    p->tcp_busy_us = info.tcpi_busy_time;
    p->tcp_rwnd_limited_us = info.tcpi_rwnd_limited;
    p->tcp_sndbuf_limited_us = info.tcpi_sndbuf_limited;
    if (bytes >= offsetof(struct tcp_info, tcpi_snd_wnd) + sizeof(info.tcpi_snd_wnd) &&
        info.tcpi_snd_wnd < p->tcp_min_window_bytes)
        p->tcp_min_window_bytes = info.tcpi_snd_wnd;
}

static void report_profile(const struct profile *p, bool discard_video, enum reader_result reason,
                           int status, const char *capture_id)
{
    uint64_t end = now_ns();
    uint64_t wall = end - p->start;
    uint64_t tail = end - (p->valid ? p->last_valid : p->start);
    fprintf(stderr, "{\"profile\":\"pc386-capture-v1\",\"status\":%d,\"discard_video\":%s,"
            "\"wall_ns\":%" PRIu64 ",\"valid_fps\":%.3f,\"tail_since_last_valid_ns\":%" PRIu64
            ",\"valid_frames\":%u,\"sent_frames\":%u,\"sequence_gaps\":%" PRIu64
            ",\"copy_bytes\":%" PRIu64 ",\"video_payload_bytes_sent\":%" PRIu64
            ",\"token_failures\":%u,\"crc_failures\":%u,\"first_pts_ns\":%" PRIu64
            ",\"last_pts_ns\":%" PRIu64 ",\"validated_interval_ns\":%" PRIu64,
            status, discard_video ? "true" : "false", wall, wall ? (double)p->valid * second / wall : 0.0,
            tail, p->valid, p->sent, p->sequence_gaps, p->copied_bytes, p->sent_bytes,
            p->token_failures, p->crc_failures, p->first_pts, p->last_pts, p->last_valid - p->first_valid);
    print_stage("select", &p->select);
    print_stage("cache_map", &p->cache_map);
    print_stage("cache_invalidate", &p->cache_invalidate);
    print_stage("copy_and_token", &p->copy);
    print_stage("cache_revoke", &p->cache_revoke);
    print_stage("video_crc", &p->crc);
    print_stage("video_send", &p->video_send);
    print_stage("audio_service", &p->audio);
    print_stage("audio_send", &p->audio_send);
    print_stage("idle_wait", &p->idle_wait);
    if (p->tcp_samples) {
        print_stage("socket_write", &p->socket_write);
        print_stage("socket_writable", &p->socket_writable);
        fprintf(stderr, ",\"tcp\":{\"samples\":%" PRIu32 ",\"info_bytes\":%u,"
                "\"retransmissions\":%" PRIu32 ",\"max_rtt_us\":%" PRIu32
                ",\"max_unsent_bytes\":%" PRIu32 ",\"busy_us\":%" PRIu64
                ",\"receive_window_limited_us\":%" PRIu64 ",\"send_buffer_limited_us\":%" PRIu64
                ",\"sender_cpu_ns\":%" PRIu64,
                p->tcp_samples, (unsigned)p->tcp_info_bytes, p->tcp_retrans, p->tcp_max_rtt_us,
                p->tcp_max_unsent_bytes, p->tcp_busy_us, p->tcp_rwnd_limited_us, p->tcp_sndbuf_limited_us,
                p->tcp_sender_cpu_ns);
        if (p->tcp_min_window_bytes != UINT32_MAX)
            fprintf(stderr, ",\"min_advertised_window_bytes\":%" PRIu32, p->tcp_min_window_bytes);
        fputc('}', stderr);
    }
    fprintf(stderr, ",\"video_crc_on_receiver\":%s,\"queue_video_drops\":%u,\"queue_audio_overflows\":%u,"
            "\"video_queue_peak\":%u,\"audio_queue_peak\":%u,\"sender_errno\":%d,"
            "\"producer_ns\":%" PRIu64 ",\"flush_ns\":%" PRIu64,
            p->video_crc_on_receiver ? "true" : "false", p->queue_video_drops, p->queue_audio_overflows, p->video_queue_peak,
            p->audio_queue_peak, p->sender_errno, p->producer_ns, p->flush_ns);
    fprintf(stderr, ",\"failure_reason\":\"%s\",\"max_poll_interval_ns\":%" PRIu64
            ",\"max_valid_interval_ns\":%" PRIu64 ",\"observed_sequence\":%" PRIu32
            ",\"last_valid_sequence\":%" PRIu32 ",\"gap_expected\":%" PRIu32 ",\"gap_observed\":%" PRIu32
            ",\"audio_blocks\":%" PRIu64 ",\"sent_audio_blocks\":%" PRIu64 ",\"audio_pending_polls\":%" PRIu64,
            failure_reason[reason], p->max_poll_interval_ns, p->max_valid_interval_ns,
            p->observed_sequence, p->last_valid_sequence, p->gap_expected, p->gap_observed,
            p->audio_blocks, p->sent_audio_blocks, p->audio_pending_polls);
    if (capture_id)
        fprintf(stderr, ",\"capture_id\":\"%s\"", capture_id);
    fputs("}\n", stderr);
}

static void window_fence(void)
{
#if defined(__arm__) || defined(__aarch64__)
    // Order reads against the FPGA through the SoC interconnect as well as
    // other CPU cores in the HPS.
    __asm__ volatile("dmb sy" ::: "memory");
#else
    atomic_thread_fence(memory_order_seq_cst);
#endif
}

static uint32_t sequence_distance(uint32_t from, uint32_t to)
{
    // The FPGA increments a 32-bit token and skips zero on wrap.
    return to >= from ? to - from : UINT32_MAX - from + to;
}

static bool newer(uint32_t sequence, uint32_t previous)
{
    return sequence != 0 && (previous == 0 ||
           (sequence != previous && sequence_distance(previous, sequence) <= UINT32_MAX / 2));
}

static struct frame choose_frame(const struct video_view *view,
                                 const uint32_t initial[SLOT_COUNT], uint32_t last,
                                 bool source_rate, uint32_t *invalid_geometry)
{
    struct frame newest = {0};
    for (unsigned i = 0; i < SLOT_COUNT; ++i) {
        volatile const uint32_t *trailer = view->trailers[i];
        const uint32_t sequence = trailer[0];
        bool next = source_rate && last != 0 && sequence_distance(last, sequence) == 1;
        if (sequence == initial[i] || !newer(sequence, last) ||
            (!next && !newer(sequence, newest.sequence)))
            continue;
        window_fence();
        const uint32_t dimensions = trailer[1];
        const uint32_t low_ticks = trailer[2];
        const uint32_t high_ticks = trailer[3];
        const uint32_t fmt_magic = trailer[4];
        if (fmt_magic != magic && fmt_magic != magic_index8)
            continue;
        unsigned width = dimensions & 0x3ffu;
        unsigned height = (dimensions >> 16) & 0x3ffu;
        if (width && width <= MAX_WIDTH && height && height <= MAX_HEIGHT) {
            newest = (struct frame){view->slots[i], trailer, i, sequence, width, height,
                                    (uint64_t)high_ticks << 32 | low_ticks, trailer[5], fmt_magic};
            if (next)
                break;
        } else if (newer(sequence, *invalid_geometry))
            *invalid_geometry = sequence;
    }
    return newest;
}

static void load_index8_palette(struct frame frame, uint32_t palette[256])
{
    volatile const uint32_t *pal = frame.trailer - PALETTE_TRAILER_DELTA_WORDS;
    for (unsigned i = 0; i < 256; ++i)
        palette[i] = pal[i];
}

static void expand_index8_row(const unsigned char *idx_row, unsigned width,
                              const uint32_t palette[256], uint32_t *out)
{
    for (unsigned x = 0; x < width; ++x)
        out[x] = palette[idx_row[x]];
}

static void copy_uncached(const struct video_view *view, struct frame frame, uint32_t *pixels)
{
    // Keep the loads aligned and ordered on the noncached ARM mapping. The
    // FPGA invalidates the slot before reusing it and commits its new token
    // only after the final pixel. A slow read can lose a frame without tying
    // up the FPGA or exposing a partial copy to the encoder.
    (void)view;
    uint32_t *out = pixels;
    if (frame.magic == magic_index8) {
        uint32_t palette[256];
        uint32_t packed_row[INDEX8_STRIDE / 4];
        load_index8_palette(frame, palette);
        for (unsigned y = 0; y < frame.height; ++y) {
            volatile const uint32_t *row = frame.slot + y * (INDEX8_STRIDE / 4);
            unsigned words = (frame.width + 3u) >> 2;
            uint32_t *tmp = packed_row;
#if defined(__arm__)
            while (words >= 8) {
                __asm__ volatile("ldmia %0!, {r2-r9}\n\tstmia %1!, {r2-r9}"
                                 : "+&r"(row), "+&r"(tmp) :
                                 : "r2", "r3", "r4", "r5", "r6", "r7", "r8", "r9", "memory");
                words -= 8;
            }
#elif defined(__aarch64__)
            if (view->de25) {
                while (words >= 8) {
                    __asm__ volatile("ldp q0, q1, [%0], #32\n\tstp q0, q1, [%1], #32"
                                     : "+&r"(row), "+&r"(tmp) : : "v0", "v1", "memory");
                    words -= 8;
                }
            }
#endif
            while (words--)
                *tmp++ = *row++;
            expand_index8_row((const unsigned char *)packed_row, frame.width, palette, out);
            out += frame.width;
        }
        return;
    }
    for (unsigned y = 0; y < frame.height; ++y) {
        volatile const uint32_t *row = frame.slot + y * (STRIDE / 4);
        unsigned words = frame.width;
#if defined(__arm__)
        // The DDR slots and stride are 32-byte aligned, so an eight-word
        // load cannot cross a page. The packed destination stays word-aligned
        // even in odd-width VGA modes.
        while (words >= 8) {
            __asm__ volatile("ldmia %0!, {r2-r9}\n\tstmia %1!, {r2-r9}"
                             : "+&r"(row), "+&r"(out) :
                             : "r2", "r3", "r4", "r5", "r6", "r7", "r8", "r9", "memory");
            words -= 8;
        }
#elif defined(__aarch64__)
        if (view->de25) {
            // The DE25 owner's DDR VMA is Normal non-cacheable, not MMIO.
            // VGA rows and slot bases are 32-byte aligned. Pull two 16-byte
            // vectors per load to avoid issuing one uncached load per pixel.
            while (words >= 8) {
                __asm__ volatile("ldp q0, q1, [%0], #32\n\tstp q0, q1, [%1], #32"
                                 : "+&r"(row), "+&r"(out) : : "v0", "v1", "memory");
                words -= 8;
            }
        }
#endif
        while (words--)
            *out++ = *row++;
    }
}

static enum reader_result copy_frame(const struct video_view *view, struct frame frame,
                                     uint32_t *pixels, bool video_crc_on_receiver, struct profile *profile)
{
    uint64_t started = profile ? now_ns() : 0;
    const bool is_index8 = frame.magic == magic_index8;
    const size_t src_stride = is_index8 ? INDEX8_STRIDE : STRIDE;
    const size_t row_bytes = is_index8 ? frame.width : frame.width * sizeof(*pixels);
    struct fes_window_grant grant = {.fd = -1};
    const unsigned char *cached = NULL;
    if (view->mode == VIDEO_PERSISTENT_CACHED) {
        struct fes_window_clean rows = {.width = row_bytes, .height = frame.height, .stride = src_stride};
        if (ioctl(view->grant_fds[frame.index], FES_WINDOW_INVALIDATE, &rows) < 0) {
            perror("pc386 capture: invalidate persistent cached pixels");
            return READER_ERROR;
        }
        if (profile) {
            uint64_t end = now_ns();
            record_stage(&profile->cache_invalidate, end - started);
            started = end;
        }
    }
    if (view->mode == VIDEO_CACHED_FRAME) {
        size_t span = (frame.height - 1) * src_stride + row_bytes;
        grant.offset = WINDOW_OFFSET + frame.index * SLOT_BYTES;
        grant.length = (span + view->page - 1) & ~(view->page - 1);
        if (ioctl(view->cache_device, FES_WINDOW_GRANT, &grant) < 0) {
            perror("pc386 capture: allocate cached pixel grant");
            return READER_ERROR;
        }
        cached = mmap(NULL, grant.length, PROT_READ, MAP_SHARED, grant.fd, 0);
        if (cached == MAP_FAILED) {
            perror("pc386 capture: mmap cached pixel grant");
            close(grant.fd);
            return READER_ERROR;
        }
        if (profile) {
            uint64_t end = now_ns();
            record_stage(&profile->cache_map, end - started);
            started = end;
        }
    }
    const unsigned char *source = cached ? cached : view->persistent[frame.index];
    if (source) {
        if (is_index8) {
            uint32_t palette[256];
            load_index8_palette(frame, palette);
            uint32_t *out = pixels;
            for (unsigned y = 0; y < frame.height; ++y) {
                expand_index8_row(source + y * src_stride, frame.width, palette, out);
                out += frame.width;
            }
        } else {
            unsigned char *out = (unsigned char *)pixels;
            for (unsigned y = 0; y < frame.height; ++y) {
                memcpy(out, source + y * src_stride, row_bytes);
                out += row_bytes;
            }
        }
    } else copy_uncached(view, frame, pixels);
    window_fence();
    bool token_matches = frame.trailer[0] == frame.sequence;
    if (profile) {
        uint64_t end = now_ns();
        record_stage(&profile->copy, end - started);
        profile->copied_bytes += row_bytes * frame.height;
        profile->token_failures += !token_matches;
        started = end;
    }
    if (cached) {
        // Remove the CPU mapping and synchronously flush its clean lines before
        // acquiring another version of this pixel range. The metadata pages
        // are separate and only mapped as noncached.
        int revoked = ioctl(grant.fd, FES_WINDOW_REVOKE);
        if (revoked < 0)
            perror("pc386 capture: revoke cached pixel grant");
        munmap((void *)cached, grant.length);
        close(grant.fd);
        if (revoked < 0)
            return READER_ERROR;
        if (profile) {
            uint64_t end = now_ns();
            record_stage(&profile->cache_revoke, end - started);
            started = end;
        }
    }
    if (!token_matches)
        return VIDEO_TOKEN_CHANGED;
    if (video_crc_on_receiver)
        return READER_OK;
    bool matches = crc32(pixels, frame.width * frame.height) == frame.crc;
    if (profile) {
        record_stage(&profile->crc, now_ns() - started);
        profile->crc_failures += !matches;
    }
    return matches ? READER_OK : VIDEO_CRC_MISMATCH;
}

static int send_bytes(int output, struct iovec *vector, int count, uint64_t deadline,
                      struct profile *tcp_profile)
{
    while (count != 0) {
        const uint64_t now = now_ns();
        if (now >= deadline) {
            errno = ETIMEDOUT;
            return -1;
        }
        ssize_t written = writev(output, vector, count);
        int error = errno;
        if (tcp_profile)
            record_stage(&tcp_profile->socket_write, now_ns() - now);
        if (written > 0) {
            while (count && (size_t)written >= vector->iov_len) {
                written -= vector->iov_len;
                ++vector;
                --count;
            }
            if (count) {
                vector->iov_base = (unsigned char *)vector->iov_base + written;
                vector->iov_len -= written;
            }
        } else if (written < 0 && error == EAGAIN) {
            struct pollfd ready = {.fd = output, .events = POLLOUT};
            int milliseconds = (int)((deadline - now + 999999) / 1000000);
            uint64_t wait = tcp_profile ? now_ns() : 0;
            int result = poll(&ready, 1, milliseconds);
            error = errno;
            if (tcp_profile)
                record_stage(&tcp_profile->socket_writable, now_ns() - wait);
            if (result < 0 && error != EINTR) {
                errno = error;
                return -1;
            }
        } else if (written >= 0 || error != EINTR) {
            errno = written == 0 ? EIO : error;
            return -1;
        }
    }
    return 0;
}

static int send_record(int output, const char *kind, const uint32_t *crc, unsigned width, unsigned height,
                       uint64_t sequence, uint64_t ticks, const void *payload, size_t bytes,
                       uint64_t limit, struct profile *tcp_profile)
{
    uint64_t pts = ticks_to_ns(ticks);
    unsigned char header[28] = {0, 0, 0, 0, width & 255, width >> 8, height & 255, height >> 8};
    memcpy(header, kind, 4);
    memcpy(header + 8, &sequence, sizeof(sequence));
    memcpy(header + 16, &pts, sizeof(pts));
    if (crc)
        memcpy(header + 24, crc, sizeof(*crc));
    uint64_t deadline = now_ns() + 2 * second;
    if (deadline > limit)
        deadline = limit;
    struct iovec vector[] = {{header, crc ? sizeof(header) : 24}, {(void *)payload, bytes}};
    return send_bytes(output, vector, 2, deadline, tcp_profile);
}

static int send_completion(int output, uint64_t video_count, uint64_t audio_count)
{
    // Managed streams end on a complete boundary with independently checked
    // counts. A bare EOF might be a lost tail, even after a whole frame.
    unsigned char header[24] = {'F', 'V', 'E', '1'};
    memcpy(header + 8, &video_count, sizeof(video_count));
    memcpy(header + 16, &audio_count, sizeof(audio_count));
    struct iovec vec = {header, sizeof(header)};
    return send_bytes(output, &vec, 1, now_ns() + 2 * second, NULL);
}

// One producer and one sender. An in-flight write retains its buffer until the
// entire header and payload reach stdout. Video copies straight into a free
// buffer; audio has its own small buffers and keeps packet order with video.
enum {
    VIDEO_QUEUE = 16, MAX_VIDEO_QUEUE = 128,
    AUDIO_QUEUE = 256, MANAGED_AUDIO_QUEUE = 384,
    RECORD_QUEUE = MAX_VIDEO_QUEUE + MANAGED_AUDIO_QUEUE,
};
struct video_layout {
    unsigned width, height, queue_frames;
    bool fixed;
};
struct packet {
    unsigned width, height;   // height == 0 for mono audio
    uint64_t sequence, ticks;
    const void *payload;
    size_t bytes;
    uint32_t crc;
};

// Record one-second bins while holding the existing queue lock. Serialize them
// only after the sender joins, so log I/O cannot backpressure live capture.
enum { TIMELINE_SECONDS = MAX_CAPTURE_SECONDS + 8, TIMELINE_CHUNK = 24 };
struct queue_sample {
    uint32_t video_bytes, audio_blocks, sent_frames;
    unsigned video_peak, audio_peak;
};
struct queue_timeline {
    uint64_t start_ns;
    unsigned count;
    struct queue_sample bins[TIMELINE_SECONDS];
};

struct sender {
    pthread_mutex_t lock;
    pthread_cond_t wake;
    pthread_t thread;
    struct profile *profile;
    struct queue_timeline *timeline;
    struct packet records[RECORD_QUEUE];
    uint32_t audio[MANAGED_AUDIO_QUEUE][AUDIO_SAMPLES / 2];
    uint32_t *pixels;
    size_t pixels_per_frame;
    unsigned video_capacity, audio_capacity;
    unsigned video_next, audio_next, head, tail, count, videos, audios, drops, audio_overflows;
    unsigned video_peak, audio_peak;
    int output;
    uint64_t sent_video, sent_audio;
    bool closing, abort, video_crc_on_receiver;
    atomic_int failure;
    uint64_t deadline;
};

static struct queue_sample *sample_queue(struct sender *s, uint64_t tick)
{
    struct queue_timeline *t = s->timeline;
    uint64_t i = (tick - t->start_ns) / second;
    if (i >= TIMELINE_SECONDS)
        i = TIMELINE_SECONDS - 1;
    if (i >= t->count)
        t->count = (unsigned)i + 1;
    struct queue_sample *sample = &t->bins[i];
    if (s->videos > sample->video_peak)
        sample->video_peak = s->videos;
    if (s->audios > sample->audio_peak)
        sample->audio_peak = s->audios;
    return sample;
}

static void report_timeline(const struct queue_timeline *t, const char *id)
{
    for (unsigned i = 0; i < t->count; i += TIMELINE_CHUNK) {
        char line[2048];
        size_t used = (size_t)snprintf(line, sizeof(line),
                "{\"profile\":\"pc386-queue-v1\",\"capture_id\":\"%s\","
                "\"start_ns\":%" PRIu64 ",\"offset_s\":%u,\"bins\":[", id, t->start_ns, i);
        for (unsigned j = i; j < t->count && j - i < TIMELINE_CHUNK; ++j) {
            const struct queue_sample *b = &t->bins[j];
            // [video queue peak, audio queue peak, completed video records,
            //  completed video payload bytes, completed audio records].
            used += (size_t)snprintf(line + used, sizeof(line) - used,
                    "%s[%u,%u,%" PRIu32 ",%" PRIu32 ",%" PRIu32 "]", j == i ? "" : ",",
                    b->video_peak, b->audio_peak, b->sent_frames, b->video_bytes, b->audio_blocks);
        }
        memcpy(line + used, "]}\n", 4);
        fputs(line, stderr);
    }
}

static void *send_loop(void *context)
{
    struct sender *s = context;
    sigset_t signals;
    sigemptyset(&signals);
    sigaddset(&signals, SIGPIPE);
    pthread_sigmask(SIG_BLOCK, &signals, NULL);
    struct profile *tcp_profile = s->video_crc_on_receiver ? s->profile : NULL;
    uint64_t next_tcp_sample = 0;
    pthread_mutex_lock(&s->lock);
    for (;;) {
        while (!s->count && !s->closing)
            pthread_cond_wait(&s->wake, &s->lock);
        if (s->abort || (!s->count && s->closing))
            break;
        struct packet p = s->records[s->head];
        uint64_t limit = s->deadline;
        pthread_mutex_unlock(&s->lock);
        uint64_t start = s->profile ? now_ns() : 0;
        const uint32_t *crc = p.height && s->video_crc_on_receiver ? &p.crc : NULL;
        int result = send_record(s->output, p.height ? (crc ? "FVC2" : "FVC1") : "FAC1", crc, p.width, p.height,
                                 p.sequence, p.ticks, p.payload, p.bytes, limit, tcp_profile);
        int failure = result ? errno : 0;
        uint64_t end = s->profile ? now_ns() : 0;
        if (s->profile) {
            record_stage(p.height ? &s->profile->video_send : &s->profile->audio_send, end - start);
            if (tcp_profile && end >= next_tcp_sample) {
                sample_tcp(s->output, tcp_profile);
                next_tcp_sample = end + second;
            }
            if (p.height && !result) {
                ++s->profile->sent;
                s->profile->sent_bytes += p.bytes;
            }
        }
        pthread_mutex_lock(&s->lock);
        if (s->timeline) {
            struct queue_sample *sample = sample_queue(s, end);
            if (!result && p.height) {
                ++sample->sent_frames;
                sample->video_bytes += (uint32_t)p.bytes;
            } else if (!result) {
                ++sample->audio_blocks;
            }
        }
        if (result) {
            atomic_store(&s->failure, failure ? failure : EIO);
            break;
        }
        if (p.height) {
            --s->videos;
            ++s->sent_video;
        } else {
            --s->audios;
            ++s->sent_audio;
        }
        --s->count;
        s->head = (s->head + 1) % RECORD_QUEUE;
    }
    pthread_mutex_unlock(&s->lock);
    if (tcp_profile) {
        struct timespec cpu;
        if (clock_gettime(CLOCK_THREAD_CPUTIME_ID, &cpu) == 0)
            tcp_profile->tcp_sender_cpu_ns = (uint64_t)cpu.tv_sec * second + (uint64_t)cpu.tv_nsec;
    }
    return NULL;
}

static uint32_t *next_video(struct sender *s)
{
    pthread_mutex_lock(&s->lock);
    uint32_t *pixels = s->videos < s->video_capacity ? s->pixels + s->video_next * s->pixels_per_frame : NULL;
    if (!pixels) {
        ++s->drops;
        if (s->timeline)
            sample_queue(s, now_ns());
    }
    pthread_mutex_unlock(&s->lock);
    return pixels;
}

static bool enqueue(struct sender *s, struct packet p)
{
    pthread_mutex_lock(&s->lock);
    if (p.height) {
        // Only this producer calls next_video/enqueue, so its claim stays free.
        s->video_next = (s->video_next + 1) % s->video_capacity;
        if (++s->videos > s->video_peak)
            s->video_peak = s->videos;
    } else {
        if (s->audios == s->audio_capacity) {
            ++s->audio_overflows;
            if (s->timeline)
                sample_queue(s, now_ns());
            pthread_mutex_unlock(&s->lock);
            return false;
        }
        memcpy(s->audio[s->audio_next], p.payload, p.bytes);
        p.payload = s->audio[s->audio_next];
        s->audio_next = (s->audio_next + 1) % s->audio_capacity;
        if (++s->audios > s->audio_peak)
            s->audio_peak = s->audios;
    }
    s->records[s->tail] = p;
    s->tail = (s->tail + 1) % RECORD_QUEUE;
    ++s->count;
    if (s->timeline)
        sample_queue(s, now_ns());
    pthread_cond_signal(&s->wake);
    pthread_mutex_unlock(&s->lock);
    return true;
}

static enum reader_result finish_sender(struct sender *s, enum reader_result status)
{
    uint64_t start = now_ns();
    pthread_mutex_lock(&s->lock);
    s->abort = status != 0;
    s->closing = true;
    s->deadline = start + 2 * second;
    pthread_cond_signal(&s->wake);
    pthread_mutex_unlock(&s->lock);
    pthread_join(s->thread, NULL);
    int failure = atomic_load(&s->failure);
    if (s->profile) {
        s->profile->queue_video_drops = s->drops;
        s->profile->queue_audio_overflows = s->audio_overflows;
        s->profile->video_queue_peak = s->video_peak;
        s->profile->audio_queue_peak = s->audio_peak;
        s->profile->sender_errno = failure;
        s->profile->sent_audio_blocks = s->sent_audio;
        s->profile->flush_ns = now_ns() - start;
    }
    if (s->drops || s->audio_overflows)
        fprintf(stderr, "pc386 capture: output queue dropped %u video frames, %u audio blocks\n",
                s->drops, s->audio_overflows);
    if (failure) {
        fprintf(stderr, "pc386 capture: sender failed: %s\n", strerror(failure));
        if (status == READER_OK)
            return transport_result(failure);
    }
    return status;
}

// A newly advertised block may be retried until its payload is readable.
enum { AUDIO_PENDING = -1 };

static int send_audio(volatile const uint32_t *audio, uint32_t initial, uint32_t *last,
                      uint64_t *reported, struct sender *sender, struct profile *profile)
{
    volatile const uint32_t *head = audio + AUDIO_HEAD / 4;
    uint32_t newest = head[0];
    if (newest == 0 || (*last == 0 && newest == initial) || newest == *last || head[1] != audio_magic)
        return 0;
    if (*last && sequence_distance(*last, newest) > AUDIO_SLOTS) {
        fputs("pc386 capture: audio ring reset or overran\n", stderr);
        return AUDIO_RING;
    }
    uint32_t sequence = *last == 0 ? newest : *last == UINT32_MAX ? 1 : *last + 1;
    while (true) {
        volatile const uint32_t *slot = audio + ((sequence - 1) % AUDIO_SLOTS) * (AUDIO_SLOT_BYTES / 4);
        if (slot[0] != sequence)
            return AUDIO_PENDING;
        window_fence();
        if (slot[1] != audio_magic || slot[5] != 48000)
            return AUDIO_PENDING;
        uint32_t low_ticks = slot[2];
        uint64_t ticks = (uint64_t)slot[3] << 32 | low_ticks;
        uint32_t crc = slot[6];
        uint32_t pcm[AUDIO_SAMPLES / 2];
        for (unsigned i = 0; i < AUDIO_SAMPLES / 2; ++i)
            pcm[i] = slot[16 + i];
        window_fence();
        if (slot[0] != sequence || crc32(pcm, AUDIO_SAMPLES / 2) != crc)
            return AUDIO_PENDING;
        uint64_t next_reported = *reported + sequence_distance(*last, sequence);
        if (!enqueue(sender, (struct packet){AUDIO_SAMPLES, 0, next_reported, ticks, pcm, sizeof(pcm), 0})) {
            fputs("pc386 capture: audio output queue overran\n", stderr);
            return AUDIO_QUEUE_OVERFLOW;
        }
        *last = sequence;
        *reported = next_reported;
        if (profile)
            ++profile->audio_blocks;
        if (sequence == newest)
            return 0;
        sequence = sequence == UINT32_MAX ? 1 : sequence + 1;
    }
}

static int service_audio(volatile const uint32_t *audio, uint32_t initial, uint32_t *last,
                         uint64_t *reported, struct sender *sender, struct profile *profile)
{
    uint64_t started = profile ? now_ns() : 0;
    int result = send_audio(audio, initial, last, reported, sender, profile);
    if (profile) {
        record_stage(&profile->audio, now_ns() - started);
        profile->audio_pending_polls += result == AUDIO_PENDING;
    }
    return result;
}

static enum reader_result run(const struct video_view *view, volatile const uint32_t *audio,
               uint32_t *scratch, struct sender *sender, const struct video_layout *layout, bool single,
               unsigned seconds, unsigned fps, bool source_rate,
               bool strict, bool capture_rt, struct profile *profile)
{
    uint32_t initial[SLOT_COUNT];
    for (unsigned i = 0; i < SLOT_COUNT; ++i)
        initial[i] = view->trailers[i][0];
    uint32_t initial_audio = audio ? audio[AUDIO_HEAD / 4] : 0;
    uint32_t last_audio = 0;
    uint64_t audio_sequence = 0, video_sequence = 0;

    uint64_t deadline = UINT64_MAX;
    uint64_t last_progress = now_ns();
    uint64_t previous_poll = last_progress;
    uint64_t next_sample = last_progress;
    uint64_t last_tick = 0;
    uint32_t last = 0, last_seen = 0;
    unsigned frames = 0, discarded = 0;
    enum reader_result last_rejection = VIDEO_NO_PUBLICATION;
    const struct timespec pause = {.tv_nsec = 500000};
    for (;;) {
        const uint64_t now = now_ns();
        if (profile && now - previous_poll > profile->max_poll_interval_ns)
            profile->max_poll_interval_ns = now - previous_poll;
        previous_poll = now;
        int output_error = sender ? atomic_load(&sender->failure) : 0;
        if (output_error)
            return transport_result(output_error);
        if (atomic_load_explicit(&stop_requested, memory_order_relaxed)) {
            if (!frames) {
                fputs("pc386 capture: stopped before any complete video frame\n", stderr);
                return last_rejection;
            }
            break;
        }
        if (now - last_progress >= 2 * second) {
            fputs("pc386 capture: no fresh complete frame for two seconds\n", stderr);
            return last_rejection;
        }
        if (now >= deadline)
            break;
        if (audio) {
            int result = service_audio(audio, initial_audio, &last_audio, &audio_sequence, sender, profile);
            if (result > 0)
                return result;
        }
        if (now >= next_sample) {
            uint64_t started = profile ? now_ns() : 0;
            uint32_t invalid_geometry = 0;
            struct frame frame = choose_frame(view, initial, last_seen, source_rate, &invalid_geometry);
            if (profile)
                record_stage(&profile->select, now_ns() - started);
            if (!frame.sequence && invalid_geometry) {
                last_rejection = VIDEO_GEOMETRY;
                if (profile)
                    profile->observed_sequence = invalid_geometry;
            }
            if (frame.sequence != 0) {
                if (profile)
                    profile->observed_sequence = frame.sequence;
                if (layout->fixed && (frame.width != layout->width || frame.height != layout->height)) {
                    fputs("pc386 capture: VGA geometry differs from --video-size\n", stderr);
                    return VIDEO_GEOMETRY;
                }
                uint32_t *pixels = sender ? next_video(sender) : scratch;
                if (!pixels) {
                    last_seen = frame.sequence;
                    if (strict) {
                        fputs("pc386 capture: strict video output queue overran\n", stderr);
                        return VIDEO_QUEUE_OVERFLOW;
                    }
                    continue;
                }
                enum reader_result copied = copy_frame(view, frame, pixels, sender && sender->video_crc_on_receiver, profile);
                if (copied == READER_ERROR)
                    return copied;
                if (copied != READER_OK) {
                    last_rejection = copied;
                    ++discarded;
                } else {
                    if (last != 0 && frame.ticks <= last_tick) {
                        fputs("pc386 capture: frame clock moved backwards\n", stderr);
                        return VIDEO_CLOCK;
                    }
                    uint32_t advance = sequence_distance(last, frame.sequence);
                    video_sequence += advance;
                    bool gap = last && advance != 1;
                    last_rejection = VIDEO_NO_PUBLICATION;
                    last_tick = frame.ticks;
                    last_progress = now_ns();
                    if (profile) {
                        profile->last_pts = ticks_to_ns(frame.ticks);
                        if (gap) {
                            profile->gap_expected = last == UINT32_MAX ? 1 : last + 1;
                            profile->gap_observed = frame.sequence;
                        }
                        if (profile->valid && last_progress - profile->last_valid > profile->max_valid_interval_ns)
                            profile->max_valid_interval_ns = last_progress - profile->last_valid;
                        profile->last_valid = last_progress;
                        profile->last_valid_sequence = frame.sequence;
                        if (profile->valid == 0) {
                            profile->first_valid = last_progress;
                            profile->first_pts = profile->last_pts;
                        } else profile->sequence_gaps += advance - 1;
                        ++profile->valid;
                    }
                    if (strict && gap) {
                        fprintf(stderr, "pc386 capture: strict video sequence gap of %" PRIu32 "\n", advance - 1);
                        return VIDEO_SEQUENCE_GAP;
                    }
                    last = frame.sequence;
                    last_seen = last;
                    // Set the sampling deadline from the source rather than
                    // the copying time, which varies with DDR contention.
                    if (!source_rate)
                        next_sample = now + second / fps;
                    if (frames++ == 0)
                        deadline = last_progress + seconds * second;
                    if (sender) {
                        size_t bytes = frame.width * frame.height * sizeof(*pixels);
                        enqueue(sender, (struct packet){frame.width, frame.height, video_sequence,
                                                        frame.ticks, pixels, bytes, frame.crc});
                    }
                    if (single)
                        break;
                    continue;
                }
            }
        }
        // The VGA/HDMI triple buffer can recycle a publication in little
        // more than one 70 Hz interval. Sleep early, then poll around the
        // next publication instead of arming a timer across it. The window
        // is bounded even when the guest pauses or changes mode.
        uint64_t elapsed = now - last_progress;
        if (capture_rt && last && elapsed >= 6000000 && elapsed < 19000000)
            continue;
        uint64_t idle_started = profile ? now_ns() : 0;
        nanosleep(&pause, NULL);
        if (profile)
            record_stage(&profile->idle_wait, now_ns() - idle_started);
    }
    if (audio) {
        uint64_t audio_deadline = now_ns() + second / 10;
        int pending;
        while ((pending = service_audio(audio, initial_audio, &last_audio, &audio_sequence, sender, profile)) == AUDIO_PENDING &&
               now_ns() < audio_deadline)
            nanosleep(&pause, NULL);
        if (pending != 0 || last_audio == 0) {
            fputs("pc386 capture: incomplete audio ring\n", stderr);
            return pending > 0 ? pending : AUDIO_RING;
        }
    }
    fprintf(stderr, "pc386 capture: %u frames %s, %u copies discarded\n", frames,
            sender && sender->video_crc_on_receiver ? "token-checked" : "validated", discarded);
    return 0;
}

static int start_sender(struct sender *s, int cpu)
{
    if (cpu < 0)
        return pthread_create(&s->thread, NULL, send_loop, s);
    pthread_attr_t attributes;
    int error = pthread_attr_init(&attributes);
    if (error)
        return error;
    cpu_set_t mask;
    CPU_ZERO(&mask);
    CPU_SET(cpu, &mask);
    error = pthread_attr_setaffinity_np(&attributes, sizeof(mask), &mask);
    if (!error)
        error = pthread_create(&s->thread, &attributes, send_loop, s);
    pthread_attr_destroy(&attributes);
    return error;
}

static enum reader_result capture(const struct video_view *view, volatile const uint32_t *audio, uint32_t *pixels,
                   const struct video_layout *layout, bool single, unsigned seconds, unsigned fps, bool source_rate, bool discard_video,
                   bool strict, int output, int sender_cpu, bool video_crc_on_receiver, bool capture_rt, bool managed,
                   struct profile *profile, const char *capture_id)
{
    // Fault the destination pages before sampling the first publication.
    // A newly used queue slot must not stall acquisition on hundreds of
    // anonymous write faults during the short lifetime of a VGA buffer.
    size_t pixels_per_frame = (size_t)layout->width * layout->height;
    size_t bytes = pixels_per_frame * sizeof(*pixels) * layout->queue_frames;
    long page = sysconf(_SC_PAGESIZE);
    if (page > 0) {
        volatile unsigned char *storage = (volatile unsigned char *)pixels;
        for (size_t i = 0; i < bytes; i += (size_t)page)
            storage[i] = 0;
        storage[bytes - 1] = 0;
    }
    struct queue_timeline timeline = {.start_ns = now_ns()};
    struct sender s = {.lock = PTHREAD_MUTEX_INITIALIZER, .wake = PTHREAD_COND_INITIALIZER,
                       .profile = profile, .pixels = pixels, .output = output,
                       .timeline = profile && capture_id && managed ? &timeline : NULL,
                       .pixels_per_frame = pixels_per_frame, .video_capacity = layout->queue_frames,
                       .audio_capacity = managed ? MANAGED_AUDIO_QUEUE : AUDIO_QUEUE,
                       .video_crc_on_receiver = video_crc_on_receiver,
                       .deadline = now_ns() + (seconds + 4) * second};
    enum reader_result result;
    if (!discard_video) {
        int error = start_sender(&s, sender_cpu);
        if (error != 0) {
            fprintf(stderr, "pc386 capture: create sender: %s\n", strerror(error));
            return 1;
        }
    }
    uint64_t start = profile ? now_ns() : 0;
    // Only the pinned acquisition thread is elevated. The sender has
    // already started under its ordinary policy on the other CPU.
    struct sched_param realtime = {.sched_priority = 1};
    if (capture_rt && sched_setscheduler(0, SCHED_RR | SCHED_RESET_ON_FORK, &realtime) < 0) {
        perror("pc386 capture: set capture thread scheduling policy");
        result = 1;
    } else {
        result = run(view, audio, pixels, discard_video ? NULL : &s, layout, single, seconds, fps,
                     source_rate, strict, capture_rt, profile);
    }
    if (capture_rt) {
        struct sched_param normal = {0};
        if (sched_setscheduler(0, SCHED_OTHER, &normal) < 0 && result == 0) {
            perror("pc386 capture: restore capture thread scheduling policy");
            result = 1;
        }
    }
    if (profile)
        profile->producer_ns = now_ns() - start;
    if (!discard_video)
        result = finish_sender(&s, result);
    if (managed && result == 0 && send_completion(output, s.sent_video, s.sent_audio) < 0) {
        int failure = errno;
        if (profile)
            profile->sender_errno = failure;
        perror("pc386 capture: send session completion");
        result = transport_result(failure);
    }
    if (s.timeline)
        report_timeline(s.timeline, capture_id);
    pthread_cond_destroy(&s.wake);
    pthread_mutex_destroy(&s.lock);
    return result;
}

static unsigned number(const char *text, unsigned maximum)
{
    char *end;
    unsigned long value = strtoul(text, &end, 10);
    return end != text && *end == '\0' && value > 0 && value <= maximum ? (unsigned)value : 0;
}

static int manage_signals(void)
{
    struct sigaction action = {.sa_handler = request_stop};
    sigemptyset(&action.sa_mask);
    if (sigaction(SIGUSR1, &action, NULL) < 0)
        return -1;
    action.sa_handler = SIG_IGN;
    if (sigaction(SIGPIPE, &action, NULL) < 0)
        return -1;
    // The supervisor can block SIGUSR1 across exec, so even a stop arriving
    // before main runs is delivered to the installed handler.
    sigset_t stop;
    sigemptyset(&stop);
    sigaddset(&stop, SIGUSR1);
    return sigprocmask(SIG_UNBLOCK, &stop, NULL);
}

static int send_ticket(int output, const char *ticket)
{
    char header[65];
    memcpy(header, ticket, 64);
    header[64] = '\n';
    struct iovec vec = {header, sizeof(header)};
    return send_bytes(output, &vec, 1, now_ns() + 2 * second, NULL);
}

static int cpu_number(const char *text)
{
    char *end;
    unsigned long cpu = strtoul(text, &end, 10);
    return end != text && *end == '\0' && cpu < CPU_SETSIZE ? (int)cpu : -1;
}

static int pin_capture(int capture_cpu, int sender_cpu)
{
    cpu_set_t mask;
    if (sched_getaffinity(0, sizeof(mask), &mask) < 0)
        return -1;
    if (!CPU_ISSET(capture_cpu, &mask) || !CPU_ISSET(sender_cpu, &mask)) {
        errno = EINVAL;
        return -1;
    }
    CPU_ZERO(&mask);
    CPU_SET(capture_cpu, &mask);
    return sched_setaffinity(0, sizeof(mask), &mask);
}

static int connect_output(const struct sockaddr_in *address)
{
    int fd = socket(AF_INET, SOCK_STREAM | SOCK_NONBLOCK | SOCK_CLOEXEC, 0);
    if (fd < 0)
        return -1;
    int enabled = 1;
    int failure;
    if (setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, &enabled, sizeof(enabled)) < 0)
        goto failed;
    if (!connect(fd, (const struct sockaddr *)address, sizeof(*address)))
        return fd;
    if (errno == EINPROGRESS) {
        struct pollfd ready = {.fd = fd, .events = POLLOUT};
        int result = poll(&ready, 1, 5000);
        if (result > 0) {
            socklen_t size = sizeof(failure);
            if (!getsockopt(fd, SOL_SOCKET, SO_ERROR, &failure, &size)) {
                if (!failure)
                    return fd;
                errno = failure;
            }
        } else if (result == 0) {
            errno = ETIMEDOUT;
        }
    }
failed:
    failure = errno;
    close(fd);
    errno = failure;
    return -1;
}

static void close_video(struct video_view *view)
{
    for (unsigned i = 0; i < view->grant_count; ++i) {
        if (view->persistent[i])
            munmap(view->persistent[i], view->pixel_span);
        close(view->grant_fds[i]);
    }
    if (view->uncached)
        munmap(view->uncached, VIEW_BYTES);
    for (unsigned i = 0; i < SLOT_COUNT; ++i)
        if (view->trailer_maps[i])
            munmap(view->trailer_maps[i], view->page);
    if (view->cache_device >= 0)
        close(view->cache_device);
}

static int map_video(struct video_view *view, int fd, off_t offset, enum video_mode mode)
{
    view->mode = mode;
    if (mode == VIDEO_UNCACHED) {
        void *mapping = mmap(NULL, VIEW_BYTES, PROT_READ, MAP_SHARED, fd, offset);
        if (mapping == MAP_FAILED)
            return -1;
        view->uncached = mapping;
        for (unsigned i = 0; i < SLOT_COUNT; ++i) {
            view->slots[i] = (const uint32_t *)mapping + i * (SLOT_BYTES / 4);
            view->trailers[i] = view->slots[i] + TRAILER / 4;
        }
        return 0;
    }

    long page = sysconf(_SC_PAGESIZE);
    if (page < 64 || SLOT_BYTES % page || (page & (page - 1)) ||
        STRIDE * MAX_HEIGHT > SLOT_BYTES - page) {
        errno = EINVAL;
        return -1;
    }
    view->page = (size_t)page;
    view->cache_device = open("/dev/fes-window", O_RDONLY | O_CLOEXEC);
    if (view->cache_device < 0)
        return -1;
    for (unsigned i = 0; i < SLOT_COUNT; ++i) {
        off_t trailer_page = offset + (i + 1) * SLOT_BYTES - page;
        void *mapping = mmap(NULL, page, PROT_READ, MAP_SHARED, fd, trailer_page);
        if (mapping == MAP_FAILED)
            return -1;
        view->trailer_maps[i] = mapping;
        view->trailers[i] = (const uint32_t *)mapping + (page - 64) / 4;
    }
    if (mode == VIDEO_CACHED_FRAME)
        return 0;

    // Payload and the commit token are disjoint pages. Prefault the payload
    // once to keep mappings/faults out of acquisition. Cached rows are
    // invalidated against FPGA DDR before every subsequent copy.
    view->pixel_span = (STRIDE * MAX_HEIGHT + page - 1) & ~((size_t)page - 1);
    for (unsigned i = 0; i < SLOT_COUNT; ++i) {
        struct fes_window_read_grant grant = {
            .offset = WINDOW_OFFSET + i * SLOT_BYTES,
            .length = view->pixel_span,
            .fd = -1,
            .mode = mode == VIDEO_PERSISTENT_NC ? FES_WINDOW_READ_NC : FES_WINDOW_READ_CACHED,
        };
        if (ioctl(view->cache_device, FES_WINDOW_GRANT_READ, &grant) < 0)
            return -1;
        view->grant_fds[view->grant_count++] = grant.fd;
        void *mapping = mmap(NULL, view->pixel_span, PROT_READ, MAP_SHARED, grant.fd, 0);
        if (mapping == MAP_FAILED)
            return -1;
        view->persistent[i] = mapping;
        volatile const unsigned char *payload = mapping;
        for (size_t j = 0; j < view->pixel_span; j += view->page)
            (void)payload[j];
    }
    return 0;
}

static int seal_read_only(void *mapping, size_t length)
{
    // Linux 6.12's DE25 kernel exports the syscall. Older SDK headers may
    // not yet name it. The seal blocks mprotect, but not WINDOW_REVOKE's
    // kernel-side invalidation or releasing the VMA when the reader exits.
#if defined(SYS_mseal)
    return (int)syscall(SYS_mseal, mapping, length, 0UL);
#elif defined(__aarch64__) || defined(__x86_64__)
    return (int)syscall(462, mapping, length, 0UL);
#else
    (void)mapping;
    (void)length;
    errno = ENOSYS;
    return -1;
#endif
}

int main(int argc, char **argv)
{
    bool single = false, with_audio = false;
    bool profiling = false, discard_video = false, source_rate = false, strict = false;
    enum video_mode mode = VIDEO_UNCACHED;
    struct sockaddr_in destination = {.sin_family = AF_INET};
    int capture_cpu = -1, sender_cpu = -1, de25_fd = -1;
    struct video_layout layout = {.width = MAX_WIDTH, .height = MAX_HEIGHT, .queue_frames = VIDEO_QUEUE};
    bool capture_rt = false;
    unsigned seconds = 10, fps = 75;
    const char *ticket = NULL, *capture_id = NULL, *clock_name = NULL;
    const struct source_clock_spec *clock_spec = NULL;
    const char *path = "/dev/mem";
    off_t offset = window_base;
    for (int i = 1; i < argc; ++i) {
        if (!strcmp(argv[i], "--single")) {
            single = true;
        } else if (!strcmp(argv[i], "--audio")) {
            with_audio = true;
        } else if (!strcmp(argv[i], "--profile")) {
            profiling = true;
        } else if (!strcmp(argv[i], "--discard-video")) {
            discard_video = true;
            profiling = true;
        } else if (!strcmp(argv[i], "--cached-video") && mode == VIDEO_UNCACHED) {
            mode = VIDEO_CACHED_FRAME;
        } else if (!strcmp(argv[i], "--persistent-video") && mode == VIDEO_UNCACHED && i + 1 < argc) {
            if (!strcmp(argv[++i], "nc"))
                mode = VIDEO_PERSISTENT_NC;
            else if (!strcmp(argv[i], "cached"))
                mode = VIDEO_PERSISTENT_CACHED;
            else {
                seconds = 0;
                break;
            }
        } else if (!strcmp(argv[i], "--source-rate")) {
            source_rate = true;
        } else if (!strcmp(argv[i], "--strict")) {
            strict = true;
            source_rate = true;
        } else if (!strcmp(argv[i], "--split-cpus") && capture_cpu < 0 && i + 2 < argc) {
            capture_cpu = cpu_number(argv[++i]);
            sender_cpu = cpu_number(argv[++i]);
            if (capture_cpu < 0 || sender_cpu < 0 || capture_cpu == sender_cpu) {
                seconds = 0;
                break;
            }
        } else if (!strcmp(argv[i], "--video-size") && !layout.fixed && i + 2 < argc) {
            layout.width = number(argv[++i], MAX_WIDTH);
            layout.height = number(argv[++i], MAX_HEIGHT);
            layout.fixed = true;
        } else if (!strcmp(argv[i], "--queue-frames") && i + 1 < argc) {
            layout.queue_frames = number(argv[++i], MAX_VIDEO_QUEUE);
        } else if (!strcmp(argv[i], "--capture-rt")) {
            capture_rt = true;
        } else if (!strcmp(argv[i], "--tcp-output") && !destination.sin_port && i + 2 < argc) {
            const char *address = argv[++i];
            unsigned port = number(argv[++i], 65535);
            if (!port || inet_pton(AF_INET, address, &destination.sin_addr) != 1) {
                seconds = 0;
                break;
            }
            destination.sin_port = htons(port);
        } else if (!strcmp(argv[i], "--tcp-ticket") && !ticket && i + 1 < argc) {
            ticket = argv[++i];
        } else if (!strcmp(argv[i], "--capture-id") && !capture_id && i + 1 < argc) {
            capture_id = argv[++i];
        } else if (!strcmp(argv[i], "--seconds") && i + 1 < argc) {
            seconds = number(argv[++i], MAX_CAPTURE_SECONDS);
        } else if (!strcmp(argv[i], "--fps") && i + 1 < argc) {
            fps = number(argv[++i], 75);
        } else if (!strcmp(argv[i], "--de25-window-fd") && de25_fd < 0 && i + 1 < argc) {
            de25_fd = (int)number(argv[++i], INT_MAX);
            if (de25_fd < 3) {
                seconds = 0;
                break;
            }
        } else if (!strcmp(argv[i], "--source-clock") && !clock_name && i + 1 < argc) {
            clock_name = argv[++i];
            clock_spec = find_source_clock(clock_name);
            if (!clock_spec) {
                seconds = 0;
                break;
            }
        } else if (!strcmp(argv[i], "--memory-file") && i + 1 < argc) {
            path = argv[++i];
            offset = 0;
        } else {
            seconds = 0;
            break;
        }
    }
    const bool de25 = de25_fd >= 0;
    if (!seconds || !fps || !layout.width || !layout.height || !layout.queue_frames || (capture_rt && capture_cpu < 0) ||
        (de25 && (!offset || mode != VIDEO_UNCACHED || !with_audio || !strict ||
                  !layout.fixed || layout.width != 320 || layout.height != 400 ||
                  (clock_name && !strcmp(clock_name, "de10")))) ||
        (capture_id && (strlen(capture_id) != 64 || strspn(capture_id, "0123456789abcdef") != 64)) ||
        (ticket && (!destination.sin_port || !strict || !with_audio ||
                    strlen(ticket) != 64 || strspn(ticket, "0123456789abcdef") != 64)) ||
        (with_audio && (single || discard_video)) ||
        (mode != VIDEO_UNCACHED && offset == 0) || (discard_video && (destination.sin_port || sender_cpu >= 0))) {
        fputs("Usage: pc386_native_capture_reader [--single | --seconds 1..1800] [--fps 1..75 | --source-rate]\n"
              "       [--audio | --discard-video] [--strict] [--profile] [--tcp-output IPV4 PORT]\n"
              "       [--tcp-ticket HEX] (managed strict A/V connection)\n"
              "       [--capture-id HEX] (64 lowercase hex digits; enables typed failure exits)\n"
              "       [--split-cpus CAPTURE_CPU SENDER_CPU [--capture-rt]]\n"
              "       [--video-size WIDTH HEIGHT] [--queue-frames 1..128]\n"
              "       [--persistent-video nc|cached | --cached-video | --memory-file HOST_FIXTURE]\n"
              "       [--source-clock de10|de25-486sx|de25-486dx|de25-pcp5]\n"
              "       [--de25-window-fd FD] (managed 320x400 strict A/V only)\n", stderr);
        return 2;
    }
    struct profile stats = {.video_crc_on_receiver = destination.sin_port != 0, .tcp_min_window_bytes = UINT32_MAX};
    if (profiling)
        stats.start = now_ns();
    enum reader_result result = READER_ERROR;
    int exit_status;
    if (ticket && manage_signals() < 0) {
        perror("pc386 capture: install managed signal handlers");
        goto report;
    }
    if (capture_cpu >= 0 && pin_capture(capture_cpu, sender_cpu) < 0) {
        perror("pc386 capture: pin acquisition CPU");
        goto report;
    }

    int fd;
    off_t audio_offset = offset ? audio_base : AUDIO_FIXTURE_OFFSET;
    if (de25) {
        fd = de25_fd;
        offset = WINDOW_OFFSET;
        audio_offset = DE25_AUDIO_OFFSET;
        // DE25 models use exact VCO/C0 PLL clocks rather than rounded MHz.
        const struct source_clock_spec *de25_clock = clock_spec ? clock_spec : find_source_clock("de25-486sx");
        ns_numerator = de25_clock->ns_numerator;
        ns_denominator = de25_clock->ns_denominator;
    } else {
        if (clock_spec) {
            ns_numerator = clock_spec->ns_numerator;
            ns_denominator = clock_spec->ns_denominator;
        }
        fd = open(path, O_RDONLY | O_SYNC | O_CLOEXEC);
        if (fd < 0) {
            perror(path);
            goto report;
        }
    }
    struct stat status;
    off_t fixture_size = with_audio ? audio_offset + AUDIO_VIEW_BYTES : VIEW_BYTES;
    if (offset == 0 && (fstat(fd, &status) != 0 || !S_ISREG(status.st_mode) ||
                        status.st_size != fixture_size)) {
        fputs("pc386 capture: capture-window fixture has the wrong size or type\n", stderr);
        close(fd);
        goto report;
    }
    struct video_view view = {.cache_device = -1, .de25 = de25};
    if (map_video(&view, fd, offset, mode) < 0) {
        perror("pc386 capture: map video");
        if (de25) result = CAPTURE_WINDOW;
        close(fd);
        close_video(&view);
        goto report;
    }
    void *audio = NULL;
    if (with_audio)
        audio = mmap(NULL, AUDIO_VIEW_BYTES, PROT_READ, MAP_SHARED, fd, audio_offset);
    close(fd);
    if (audio == MAP_FAILED) {
        perror("pc386 capture: mmap audio");
        if (de25) result = CAPTURE_WINDOW;
        close_video(&view);
        goto report;
    }
    if (de25 && (seal_read_only((void *)view.uncached, VIEW_BYTES) < 0 ||
                 seal_read_only(audio, AUDIO_VIEW_BYTES) < 0)) {
        perror("pc386 capture: seal DE25 read-only mappings");
        if (de25) result = CAPTURE_WINDOW;
        // Even a partially sealed view is released by process exit.
        goto report;
    }
    if (discard_video || single)
        layout.queue_frames = 1;
    uint32_t *pixels = malloc((size_t)layout.width * layout.height * sizeof(*pixels) * layout.queue_frames);
    int output = destination.sin_port ? -1 : STDOUT_FILENO;
    int flags = 0;
    bool use_stdout = !discard_video && !destination.sin_port;
    if (!pixels) {
        perror("pc386 capture: allocate frame");
    } else if (destination.sin_port && (output = connect_output(&destination)) < 0) {
        stats.sender_errno = errno;
        result = errno == ETIMEDOUT ? TRANSPORT_TIMEOUT : TRANSPORT_CONNECT;
        perror("pc386 capture: connect TCP output");
    } else if (ticket && send_ticket(output, ticket) < 0) {
        stats.sender_errno = errno;
        result = transport_result(errno);
        perror("pc386 capture: send session ticket");
    } else if (use_stdout && ((flags = fcntl(output, F_GETFL)) < 0 || fcntl(output, F_SETFL, flags | O_NONBLOCK) < 0)) {
        perror("pc386 capture: make output nonblocking");
    } else {
        init_crc();
        if (profiling)
            stats.start = now_ns();
        result = capture(&view, audio, pixels, &layout, single, seconds, fps, source_rate,
                         discard_video, strict, output, sender_cpu, destination.sin_port != 0,
                         capture_rt, ticket != NULL, profiling ? &stats : NULL, capture_id);
        if (use_stdout && fcntl(output, F_SETFL, flags) < 0 && result == 0) {
            perror("pc386 capture: restore output flags");
            result = 1;
        }
    }
    if (destination.sin_port && output >= 0) {
        if (profiling && stats.tcp_samples)
            sample_tcp(output, &stats);
        close(output);
    }
    free(pixels);
    // Sealed DE25 mappings cannot be unmapped individually. Exiting this
    // one-capture process drops both (including on SIGKILL or SIGBUS).
    if (!de25) {
        if (audio)
            munmap(audio, AUDIO_VIEW_BYTES);
        close_video(&view);
    }
report:
    exit_status = capture_id ? (int)result : result != READER_OK;
    if (profiling)
        report_profile(&stats, discard_video, result, exit_status, capture_id);
    return exit_status;
}
