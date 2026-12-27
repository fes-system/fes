// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "de25_nds_bootstrap.hpp"
#include "generated/fes_de25_nds_loader.hpp"
#include <algorithm>
#include <array>
#include <cstdint>
#include <cstddef>
#include <utility>
#include <stdexcept>
#include <string>
#include <vector>

namespace nds {
using Bytes = std::vector<uint8_t>;

inline void check(bool ok, const std::string& reason) {
    if (!ok) throw std::runtime_error(reason);
}

inline uint32_t word(const Bytes& data, size_t at) {
    return data.at(at) | data.at(at+1) << 8 | data.at(at+2) << 16 | uint32_t(data.at(at+3)) << 24;
}

inline void store(Bytes& data, size_t at, uint32_t value, unsigned lanes = 15) {
    for (unsigned i = 0; i < 4; ++i)
        if ((lanes >> i) & 1) data.at(at+i) = uint8_t(value >> (8*i));
}

inline unsigned save_kind(size_t capacity) {
    using namespace mister::native::generated;
    switch (capacity) {
    case 512: return FesDe25NdsLoaderSaveKind512;
    case 8192: return FesDe25NdsLoaderSaveKind8192;
    case 65536: return FesDe25NdsLoaderSaveKind65536;
    case 262144: return FesDe25NdsLoaderSaveKind262144;
    case 524288: return FesDe25NdsLoaderSaveKind524288;
    case 1048576: return FesDe25NdsLoaderSaveKind1048576;
    default: throw std::runtime_error("unsupported backup size");
    }
}

// The simulator and stopped host loader use the same direct-entry image.
// The reader must either fill the requested range or throw.
struct BootImage {
    static constexpr size_t bios7 = mister::native::generated::FesDe25NdsLoaderBios7Base -
                                    mister::native::generated::FesDe25NdsLoaderRamBase;
    static constexpr size_t bios9 = mister::native::generated::FesDe25NdsLoaderBios9Base -
                                    mister::native::generated::FesDe25NdsLoaderRamBase;
    Bytes ram = Bytes(bios9 + mister::native::generated::FesDe25NdsLoaderBios9Bytes);
    static constexpr uint64_t start = (uint64_t(0x027ffa00) << 32) | 0x027ff900;

    template<class Read>
    BootImage(uint64_t size, Read read) {
        check(size >= mister::native::generated::FesDe25NdsLoaderCardMinBytes, "short NTR header");
        check(size <= max_size, "image larger than 512 MiB");
        Bytes rom(512);
        read(0, rom.data(), rom.size());
        validate_header(rom, size);
        for (auto field : {0x20, 0x30}) {
            uint32_t at = word(rom, field), dest = word(rom, field+8), n = word(rom, field+12);
            if ((dest >> 24) == 2) {
                read(at, &ram[dest & 0x3fffff], n);
            } else {
                if (dest < 0x03800000) {
                    const uint32_t shared = std::min(n, 0x03800000u - dest);
                    read(at, &ram[0x410000+(dest&0x7fff)], shared);
                    at += shared;
                    dest += shared;
                    n -= shared;
                }
                if (n) read(at, &ram[0x400000+(dest&65535)], n);
            }
        }
        std::copy_n(rom.begin(), 0x170, ram.begin()+0x3ffe00);
        static_assert(sizeof(boot9) <= 256 && sizeof(boot7) <= 256, "bootstrap exceeds reserved slot");
        std::copy_n(boot9, sizeof(boot9), ram.begin()+0x3ff900);
        std::copy_n(boot7, sizeof(boot7), ram.begin()+0x3ffa00);
        store(ram, 0x3ffc40, 1, 3);
        // GBATEK, DS Cartridge Header and Get ROM Chip ID. Preserve a
        // trimmed card's declared capacity. For a missing or undersized
        // declaration choose the smallest ordinary 8..512 MiB card that fits.
        const unsigned exponent = rom[0x14];
        unsigned mib = exponent >= 6 && exponent <= 12 ? 1u << (exponent-3) : 8;
        while ((mib << 20) < size) mib *= 2;
        const unsigned code = mib <= 128 ? mib-1 : 0x100-mib/256;
        const uint32_t chip_id = (code << 8) | 0xc2;
        for (size_t base : {0x3ff800, 0x3ffc00}) {
            store(ram, base, chip_id);
            store(ram, base+4, chip_id);
            store(ram, base+8, (word(rom, 0x6c) << 16) | (word(rom, 0x15c) >> 16));
        }
        store(ram, 0x3ff860, word(rom, 0x38));
        store(ram, 0x3ff868, 0x3fe00);
        store(ram, 0x3ff880, 7);
        store(ram, 0x3ff884, 6);
        // Same user settings as the built-in system SPI profile.
        store(ram, 0x3ffc80, 0x01000005);
        store(ram, 0x3ffc84, 0x00460001);
        store(ram, 0x3ffc88, 0x00530045);
        ram[0x3ffc9a] = 3;
        store(ram, 0x3ffcd8, 0x01000100);
        store(ram, 0x3ffcdc, 0x0ef20000);
        store(ram, 0x3ffce0, 0xbfff0e6e);
        ram[0x3ffce4] = 1;
        capture_calibration(0); // FES synthetic profile uses zero-based pixels.
    }

    void bios(bool arm7, const Bytes& data) {
        using namespace mister::native::generated;
        check(data.size() == (arm7 ? FesDe25NdsLoaderBios7Bytes : FesDe25NdsLoaderBios9Bytes),
              "wrong BIOS size");
        std::copy(data.begin(), data.end(), ram.begin() + (arm7 ? bios7 : bios9));
    }

    void profile(const Bytes& firmware) {
        check(firmware.size() == mister::native::generated::FesDe25NdsLoaderFirmwareBytes, "expected 256 KiB DS firmware");
        size_t base = (word(firmware, 0x20) & 65535) * 8;
        check(base+0x174 <= firmware.size(), "invalid user profile location");
        store(ram, 0x3ff868, base);
        store(ram, 0x3ff874, word(firmware, 0x26), 3);
        if (((firmware[base+0x70]+1) & 127) == firmware[base+0x170]) base += 256;
        std::copy_n(firmware.begin()+base, 0x70, ram.begin()+0x3ffc80);
        capture_calibration(1); // GBATEK, Touchscreen Position: firmware points start at (1,1).
    }

    unsigned adc(unsigned axis, int pixel) const {
        const auto& c = touch.at(axis);
        if (c.pixel1 == c.pixel2) return 256 + pixel*(axis ? 18 : 14);
        int raw = c.adc1 + (pixel-c.pixel1)*(c.adc2-c.adc1)/(c.pixel2-c.pixel1);
        return std::max(0, std::min(4095, raw));
    }

    static constexpr size_t max_size = mister::native::generated::FesDe25NdsLoaderCardMaxBytes;
    // The local library check and full loader apply identical bounds.
    static void validate_header(const Bytes& header, size_t size) {
        check(header.size() >= 512 && size >= 512, "short NTR header");
        check(size <= max_size, "image larger than 512 MiB");
        const auto arm9 = program_range(header, size, 0x20, false);
        const auto arm7 = program_range(header, size, 0x30, true);
        check(arm9.second <= arm7.first || arm7.second <= arm9.first, "overlapping programs");
    }

private:
    // The guest can reuse the settings copy in RAM. Keep the same launch
    // calibration for later simulator input as the native loader's ADC tables.
    struct Axis { int adc1, adc2, pixel1, pixel2; };
    std::array<Axis, 2> touch;

    void capture_calibration(int origin) {
        constexpr size_t base = 0x3ffcd8;
        for (size_t i = 0; i < 2; ++i) {
            touch[i] = {int(word(ram, base+2*i) & 4095), int(word(ram, base+6+2*i) & 4095),
                        ram[base+4+i]-origin, ram[base+10+i]-origin};
        }
    }

    // The upper 2 KiB of the main RAM mirror carry the bootstrap and header.
    // ARM7 images may span the shared/private WRAM boundary at 0x03800000.
    static std::pair<size_t,size_t> program_range(const Bytes& rom, size_t size,
                                                   unsigned field, bool sub) {
        uint32_t at = word(rom, field), pc = word(rom, field+4);
        uint32_t dest = word(rom, field+8), n = word(rom, field+12);
        check(at >= 512 && at <= size && n && n <= size-at, "bad program extent");
        unsigned width = (pc & 1) ? 2 : 4;
        check(!(dest & 3) && ((pc & 2) == 0 || width == 2) && (pc & ~1u) >= dest &&
              uint64_t(pc & ~1u)+width <= uint64_t(dest)+n, "invalid executable entry");
        if ((dest >> 24) == 2) {
            unsigned off = dest & 0x3fffff;
            check(off < 0x3ff800 && n <= 0x3ff800-off, "main RAM segment exceeds usable RAM");
            return {off, off+n};
        }
        check(sub && dest >= 0x037f8000 && dest < 0x03810000 && n <= 0x03810000-dest,
              "unsupported load address");
        return {0x400000, 0x418000};
    }
};
} // namespace nds
