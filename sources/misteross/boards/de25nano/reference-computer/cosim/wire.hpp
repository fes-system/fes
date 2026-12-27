// SPDX-License-Identifier: GPL-3.0-or-later
// The private socket between a runtime client and the simulated reference
// computer. Only register accesses act on the design; the other requests turn
// clocks, make faults or look at state.
#pragma once
#include <array>
#include <cerrno>
#include <cstdint>
#include <stdexcept>
#include <unistd.h>

namespace wire {
enum Op : std::uint32_t {
    Read = 1, Write, PrRead, PrWrite, Select, DropResponse, Advance, PixelClock, Reset, State,
    Peek, PeekMedium, WaitByte, WaitRamWrites, WaitPicture, StrayWrite, Fault, Done
};
enum Field : std::uint32_t {
    MachineReset = 1, Frozen, Running, RamWrites, KeysDown, MediumReady, MediumBusy, BridgeFault, BlankPixels
};
enum Injection : std::uint32_t {
    None, BadSignature, MissingAck, ResetAfterWrite, LateAck, AmbiguousWrite, BadHeldWord
};
// The addresses in monitor.asm.
constexpr std::uint32_t Ram = 0x4000, Screen = 0x8000, Line = Screen + 60, Status = Screen + 100,
    Letter = Screen + 160, RamTop = 0x83f0, Loads = RamTop + 2, Runs = RamTop + 3, Result = RamTop + 4;

struct Reply {
    std::uint32_t status = 0, value = 0, writes = 0, pr_writes = 0;
    std::uint64_t cycles = 0, retired = 0;
};
inline void need(bool value, const char* message) {
    if (!value) throw std::runtime_error(message);
}
inline std::uint32_t decode(const unsigned char* p) {
    return std::uint32_t(p[0]) | (std::uint32_t(p[1]) << 8) |
        (std::uint32_t(p[2]) << 16) | (std::uint32_t(p[3]) << 24);
}
inline void encode(unsigned char* p, std::uint32_t value) {
    for (unsigned i = 0; i < 4; ++i) p[i] = static_cast<unsigned char>(value >> (8 * i));
}
inline bool transfer(int fd, void* memory, std::size_t size, bool writing) {
    auto* p = static_cast<unsigned char*>(memory);
    while (size) {
        const auto count = writing ? ::write(fd, p, size) : ::read(fd, p, size);
        if (count < 0 && errno == EINTR) continue;
        if (count <= 0) return false;
        p += count; size -= static_cast<std::size_t>(count);
    }
    return true;
}
} // namespace wire
