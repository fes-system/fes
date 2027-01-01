// Reader for the little-endian v1 write capture format linked in README.md.
// Keep source record numbers so a device fault can be traced through RLE.
#pragma once
#include <array>
#include <cstdint>
#include <istream>
#include <stdexcept>
#include <string>
#include <vector>

struct Write {
    uint32_t addr, data;
    uint32_t record = 0;
    uint32_t halves = 3;
};
using Stream = std::vector<Write>;

inline void check(bool condition, const std::string& reason) {
    if (!condition) throw std::runtime_error(reason);
}

inline uint32_t le32(const unsigned char* p) {
    return p[0] | (uint32_t(p[1]) << 8) | (uint32_t(p[2]) << 16) | (uint32_t(p[3]) << 24);
}

struct Capture {
    Stream writes;
    uint32_t records = 0;
    uint32_t total = 0;
};

// The DOSBox-X tap has no header, RLE or length. Bound the requested
// prefix independently of the size of the private file that follows it.
inline Capture read_bar(std::istream& input, uint32_t limit) {
    check(limit && limit <= 16*1024*1024, "BAR replay needs 1..16777216 records");
    Capture trace;
    std::array<unsigned char,12> buf{};
    while (trace.records < limit) {
        const auto i = trace.records;
        auto invalid = [i](const char* reason) {
            throw std::runtime_error(std::string(reason) + " at record " + std::to_string(i));
        };
        if (!input.read(reinterpret_cast<char*>(buf.data()),buf.size())) invalid("short BAR capture");
        auto addr = le32(buf.data());
        if (addr & 0xff000003) invalid("invalid BAR offset");
        auto mask = le32(buf.data()+8);
        if (mask!=0xffffffff && (addr>>22!=1 || (mask!=0xffff && mask!=0xffff0000)))
            invalid("unsupported BAR mask");
        trace.writes.push_back({addr,le32(buf.data()+4),i,mask==0xffff ? 1u : mask==0xffff0000 ? 2u : 3u});
        ++trace.records;
    }
    trace.total = trace.records;
    return trace;
}

inline Capture read_capture(std::istream& input, uint32_t limit, bool fifo_only = false) {
    std::array<unsigned char, 64> buf;
    auto read = [&](size_t n) {
        input.read(reinterpret_cast<char*>(buf.data()), n);
        return size_t(input.gcount());
    };
    auto word = [&](unsigned i) { return le32(buf.data() + 4*i); };
    check(read(64) == 64, "truncated capture header");
    check(word(0) == 0x564f4f44 && word(1) == 1 && word(2) == 1, "expected v1 SST-1 capture");
    // The TMU address wraps at the physical memory size. Never report a
    // successful rendering using a different size from the captured card.
    check(fifo_only || (word(3) == 4 && word(4) == 4),
          "drawing needs a 4 MiB FBI and 4 MiB TMU capture (use --fifo-only for transport)");
    check(word(5) == 1 && word(7) == 0, "expected one TMU and no capture extensions");
    for (unsigned i = 12; i < 16; ++i) check(!word(i), "reserved header bits set");
    const uint32_t expected = word(11);
    constexpr uint32_t max_writes = 4 * 1024 * 1024;
    Capture trace;
    // Validate the entire file even when rendering just the first N records.
    while (auto bytes = read(24)) {
        const std::string where = " at record " + std::to_string(trace.records);
        check(bytes == 24, "truncated entry" + where);
        uint32_t type = word(2), addr = word(3), data = word(4), count = word(5);
        check(type == 0 || type == 2 || type == 4, "expected a dword write with zero padding" + where);
        check(!(addr & 3) && addr < 0x1000000, "unaligned or out-of-BAR address" + where);
        check(type == (addr < 0x400000 ? 0u : addr < 0x800000 ? 2u : 4u),
              "write type disagrees with BAR offset" + where);
        check(count && count <= max_writes - trace.total, "invalid repeat or oversized trace" + where);
        if (!limit || trace.records < limit)
            trace.writes.insert(trace.writes.end(), count, Write{addr, data, trace.records});
        trace.total += count;
        ++trace.records;
    }
    check(input.eof() && !input.bad(), "capture read failure");
    check(trace.records && (!expected || expected == trace.records), "invalid capture entry count");
    check(limit <= trace.records, "prefix exceeds capture length");
    return trace;
}
