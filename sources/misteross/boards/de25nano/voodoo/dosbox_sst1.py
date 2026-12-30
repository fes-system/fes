#!/usr/bin/env python3
"""Instrument an isolated DOSBox-X checkout for a private SST-1 write mirror."""
from hashlib import sha256
from pathlib import Path
import argparse

REVISION = "468fb44ad41c7a7a93b1ecac0ca826d992a20eef"
SOURCE_SHA = "dc9516a72fae98d6b55ac00ea967c65a5a04c92cb866d3cb59f27b7cf84f4dd1"
ENTRY = "void voodoo_w(UINT32 offset, UINT32 data, UINT32 mask) {"
# The caller supplies a dedicated pipe. Neither stdout nor the emulator log
# is a binary stream. Leave reads and the original software card untouched.
TAP = r"""
#include <cstdio>
#include <cstdlib>
static void fes_sst1_write(unsigned address, unsigned value, unsigned mask) {
    static FILE *sink = []() -> FILE * {
        if (!std::getenv("FES_SST1_FD3")) return nullptr;
        FILE *out = fdopen(3, "wb");
        if (!out) { std::perror("SST-1 fd 3"); std::exit(1); }
        return out;
    }();
    if (!sink) return;
    unsigned char record[12];
    for (unsigned i = 0; i != 4; ++i) {
        record[i] = address >> (i * 8);
        record[i+4] = value >> (i * 8);
        record[i+8] = mask >> (i * 8);
    }
    const bool swap = address < 0x400000 && (address & 1023) == 0x128;
    if (std::fwrite(record, sizeof record, 1, sink) != 1 ||
        (swap && std::fflush(sink))) {
        std::perror("SST-1 stream");
        std::exit(1);
    }
}
"""


def instrument(root):
    path = root / "src/hardware/voodoo_emu.cpp"
    raw = path.read_bytes()
    if sha256(raw).hexdigest() != SOURCE_SHA:
        raise ValueError(f"expected unmodified DOSBox-X {REVISION}")
    source = raw.decode()
    if source.count(ENTRY) != 1:
        raise ValueError("unexpected write handler")
    path.write_text(source.replace(ENTRY, TAP + ENTRY + "\n    fes_sst1_write(offset << 2, data, mask);"))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("checkout", type=Path)
    instrument(parser.parse_args().checkout)
