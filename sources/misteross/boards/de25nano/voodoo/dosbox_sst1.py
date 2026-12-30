#!/usr/bin/env python3
"""Instrument an isolated DOSBox-X checkout for private SST-1 write capture or live status feedback."""
from hashlib import sha256
from pathlib import Path
import argparse

REVISION = "468fb44ad41c7a7a93b1ecac0ca826d992a20eef"
SOURCE_SHA = "dc9516a72fae98d6b55ac00ea967c65a5a04c92cb866d3cb59f27b7cf84f4dd1"
ENTRY = "void voodoo_w(UINT32 offset, UINT32 data, UINT32 mask) {"
READ = "UINT32 voodoo_r(UINT32 offset) {"
# Live sessions use a private socket. Raw FD3 captures retain the old format.
TAP = r"""
#include <cstdio>
#include <cstdlib>
#include <unistd.h>
#include <cerrno>
#include <chrono>
static std::chrono::steady_clock::time_point fes_expiry;
static const char *fes_live = std::getenv("FES_SST1_LIVE_FD");
static void fes_record(unsigned address, unsigned value, unsigned mask, bool flush) {
    static FILE *sink = []() -> FILE * {
        FILE *out = fdopen(fes_live ? std::atoi(fes_live) : 3, "wb");
        if (!out) { std::perror("SST-1 stream"); std::exit(1); }
        return out;
    }();
    unsigned char record[12];
    for (unsigned i = 0; i != 4; ++i) {
        record[i] = address >> (i * 8);
        record[i+4] = value >> (i * 8);
        record[i+8] = mask >> (i * 8);
    }

    if (std::fwrite(record, sizeof record, 1, sink) != 1 ||
        (flush && std::fflush(sink))) {
        std::perror("SST-1 stream");
        std::exit(1);
    }
}
static void fes_sst1_write(unsigned address, unsigned value, unsigned mask) {
    static const bool enabled = fes_live || std::getenv("FES_SST1_FD3");
    if (!enabled) return;
    const bool swap = address < 0x400000 && (address & 1023) == 0x128 &&
                      (!(address & 0x3c00) || (address & 0x400));
    fes_expiry = {};
    fes_record(address, value, mask, swap);
    if (fes_live && swap) {
        static const char *limit = std::getenv("FES_SST1_SWAP_LIMIT");
        static unsigned swaps = 0;
        if (limit && ++swaps == std::strtoul(limit, nullptr, 10)) std::exit(0);
    }
}
static unsigned fes_status() {
    // Bound repeated polling of the same snapshot. Any write expires it.
    using clock = std::chrono::steady_clock;
    static const char *poll = std::getenv("FES_SST1_POLL_US");
    static unsigned cached;
    if (poll && clock::now() < fes_expiry) return cached;
    // Impossible BAR address, reserved only on the private tap socket.
    fes_record(0xffffffffu, 0, 0, true);
    unsigned char reply[4];
    for (unsigned i = 0; i < 4;) {
        const auto n = ::read(std::atoi(fes_live), reply+i, 4-i);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) { std::fprintf(stderr, "SST-1 status lost\n"); std::exit(1); }
        i += unsigned(n);
    }
    cached = reply[0] | (reply[1]<<8) | (reply[2]<<16) | (unsigned(reply[3])<<24);
    if (poll) fes_expiry = clock::now() + std::chrono::microseconds(std::strtoul(poll, nullptr, 10));
    return cached;
}
"""
READ_TAP = """
    if (fes_live) {
        if (offset < 0x100000 && !(offset & 255)) return fes_status();
        // Keep software-only reads visible in the session summary.
        fes_record(0xffffffffu, offset << 2, 1, false);
    }
"""


def instrument(root):
    path = root / "src/hardware/voodoo_emu.cpp"
    raw = path.read_bytes()
    if sha256(raw).hexdigest() != SOURCE_SHA:
        raise ValueError(f"expected unmodified DOSBox-X {REVISION}")
    source = raw.decode()
    if source.count(ENTRY) != 1 or source.count(READ) != 1:
        raise ValueError("unexpected write handler")
    source = source.replace(READ, READ + READ_TAP)
    path.write_text(source.replace(ENTRY, TAP + ENTRY + "\n    fes_sst1_write(offset << 2, data, mask);"))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("checkout", type=Path)
    instrument(parser.parse_args().checkout)
