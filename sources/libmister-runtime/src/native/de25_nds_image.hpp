// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "de25_nds_bootstrap.hpp"
#include "de25_nds_aes_ctr.hpp"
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

    struct Region { uint32_t offset; Bytes bytes; };
    std::vector<Region> extended;
    Bytes initial_public_save;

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
        default_profile();
        if (rom[0x12] == 2 || (rom[0x12] == 3 && (rom[0x1c] & 1))) {
            check(size >= 4096, "short DSi cartridge header");
            rom.resize(4096);
            read(0, rom.data(), rom.size());
            prepare_twl(rom, size, read, chip_id);
        }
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
        // A torn write can leave a new generation beside damaged data.
        const int first = generation(firmware, base);
        const int second = generation(firmware, base+256);
        const bool bad = first < 0 && second < 0;
        store(ram, 0x3ff864, bad);
        if (bad) {
            default_profile();
            return;
        }
        if (first < 0 || second == ((first+1) & 127)) base += 256;
        std::copy_n(firmware.begin()+base, 0x70, ram.begin()+0x3ffc80);
        capture_calibration();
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
    // Extended main RAM and new WRAM are exposed as separate stopped-loader
    // windows. Resolve every span before writing, including physical aliases.
    static uint32_t twl_offset(const Bytes& h, uint32_t addr, bool arm7) {
        if ((addr >> 24) == 2) {
            uint32_t off = addr & 0xffffff;
            return off < 0x400000 ? off : (0x1000000 | off);
        }
        check((addr >> 24) == 3, "unsupported DSi program destination");
        for (unsigned bank = 0; bank < 3; ++bank) {
            const unsigned shift = bank ? 15 : 16;
            const unsigned regshift = bank ? 3 : 4;
            const uint32_t window = word(h, (arm7 ? 0x1a0 : 0x194) + 4*bank);
            unsigned page = (addr & 0xffffff) >> shift;
            if (page < ((window & 0xfff) >> regshift) ||
                page >= ((window >> (16+regshift)) & (bank ? 0x3ff : 0x1ff))) continue;
            unsigned mode = (window >> 12) & 3;
            unsigned mask = bank ? ((1u << mode)-1) : (mode < 2 ? 0 : (1u << (mode-1))-1);
            unsigned first = bank == 0 ? 0 : (bank == 1 ? 4 : 12);
            for (unsigned slot = 0; slot < (bank ? 8u : 4u); ++slot) {
                unsigned v = h[0x180 + first + slot];
                if ((v & 0x80) && (v & (bank ? 3 : 1)) == unsigned(arm7) &&
                    ((v >> 2) & (bank ? 7 : 3)) == (page & mask))
                    return 0x440000 + (bank << 18) + (slot << shift) + (addr & ((1u << shift)-1));
            }
            throw std::runtime_error("DSi program in unmapped WRAM slot");
        }
        throw std::runtime_error("DSi program outside mapped new WRAM");
    }

    template<class Read>
    void prepare_twl(const Bytes& h, uint64_t size, Read& read, uint32_t chip_id) {
        // The FES development title explicitly identifies its public test key
        // and supplies independent initial counters. Retail images do not use
        // this format. Each keyed section is decrypted once before bank mapping.
        constexpr char magic[] = "FES-CTR-TITLE-01";
        const bool test_title = h[0x12] == 3 && word(h,0x234) == 0x30004 &&
            word(h,0x230) == 0x4b465345 && !std::memcmp(h.data()+0x380, magic, 16);
        check(!(h[0x1c] & 2) || test_title, "DSi cartridge requires protected program sections");
        if (test_title) {
            check(h[0x1c] == 3 && word(h,0x238) == 65536 && !word(h,0x23c),
                  "invalid test title save or section flags");
            uint32_t at = word(h,0x3b0);
            check(at >= 4096 && uint64_t(at)+65536 == size, "invalid initial public save extent");
            initial_public_save.resize(65536);
            read(at, initial_public_save.data(), initial_public_save.size());
        }
        std::vector<std::pair<uint32_t,uint32_t>> occupied = {{0x3ff800,0x400000}, {0x1ffc000,0x2000000}};
        for (unsigned field : {0x20,0x30}) {
            auto range = program_range(h,size,field,field == 0x30);
            occupied.emplace_back(range.first,range.second);
            uint32_t dest = word(h,field+8);
            check((dest >> 24) != 2 || dest < 0x02400000, "DSi base program outside low main RAM");
        }
        for (unsigned field : {0x1c0,0x1d0}) {
            uint32_t at = word(h,field), dest = word(h,field+8), n = word(h,field+12);
            if (test_title) check(n != 0, "missing encrypted title section");
            if (!(h[0x1c] & 1) || !n) continue;
            check(at >= 4096 && at <= size && n <= size-at && !(dest & 3) &&
                  !(n & 3) && uint64_t(dest)+n <= 0x04000000, "bad DSi program extent");
            Bytes plaintext;
            const uint32_t section_start = at;
            if (test_title) {
                check(n <= (16u << 20) && uint64_t(at)+n <= word(h,0x3b0),
                      "invalid encrypted section extent");
                plaintext.resize(n);
                read(at,plaintext.data(),n);
                constexpr uint8_t test_key[] = "FES-CTR-TEST-001";
                tiny_aes::AES_ctx cipher;
                tiny_aes::AES_init_ctx_iv(&cipher, test_key, h.data()+(field == 0x1c0 ? 0x390 : 0x3a0));
                tiny_aes::AES_CTR_xcrypt_buffer(&cipher,plaintext.data(),n);
            }
            while (n) {
                uint32_t off = twl_offset(h,dest,field == 0x1d0);
                uint32_t count = std::min(n, 0x8000u-(dest & 0x7fffu));
                for (auto range : occupied)
                    check(off+count <= range.first || range.second <= off, "overlapping DSi program");
                occupied.emplace_back(off,off+count);
                uint8_t* output;
                if (off < 0x400000) output = ram.data()+off;
                else {
                    extended.push_back({off, Bytes(count)});
                    output = extended.back().bytes.data();
                }
                if (test_title) std::copy_n(plaintext.data()+(at-section_start),count,output);
                else read(at,output,count);
                n -= count;
                dest += count;
                at += count;
            }
        }
        std::copy_n(twl9,sizeof(twl9),ram.begin()+0x3ff900);
        std::copy_n(twl7,sizeof(twl7),ram.begin()+0x3ffa00);
        std::copy_n(h.begin()+0x180,48,ram.begin()+0x3ffb00);
        Bytes records(0x4000);
        std::copy(h.begin(),h.end(),records.begin());
        std::copy(h.begin(),h.end(),records.begin()+0x2000);
        for (unsigned at : {0x3a80,0x3e00}) std::copy_n(h.begin(),0x160,records.begin()+at);
        store(records,0x3c00,chip_id);
        store(records,0x3c40,1,3);
        extended.push_back({0x1ffc000,std::move(records)});
    }

    // The guest can reuse the settings copy in RAM. Keep the same launch
    // calibration for later simulator input as the native loader's ADC tables.
    struct Axis { int adc1, adc2, pixel1, pixel2; };
    std::array<Axis, 2> touch;

    // GBATEK, DS Firmware User Settings. CRC covers bytes 00h..6Fh.
    static int generation(const Bytes& data, size_t base) {
        const uint32_t record = word(data, base+0x70);
        const int counter = record & 0xffff;
        if (counter > 127) return -1;
        uint16_t crc = 0xffff;
        for (size_t i = 0; i < 0x70; ++i) {
            crc ^= data[base+i];
            for (int bit = 0; bit < 8; ++bit)
                crc = (crc >> 1) ^ ((crc & 1) ? 0xa001 : 0);
        }
        return crc == (record >> 16) ? counter : -1;
    }

    void default_profile() {
        std::fill_n(ram.begin()+0x3ffc80, 0x70, 0);
        // Same user settings as the built-in system SPI profile.
        store(ram, 0x3ffc80, 0x01000005);
        store(ram, 0x3ffc84, 0x00460001);
        store(ram, 0x3ffc88, 0x00530045);
        ram[0x3ffc9a] = 3;
        store(ram, 0x3ffcd8, 0x01000100);
        store(ram, 0x3ffcdc, 0x0ee40101);
        store(ram, 0x3ffce0, 0xbfff0e5c);
        ram[0x3ffce4] = 1;
        capture_calibration();
    }

    // GBATEK, Touchscreen Position: both profiles use one-based screen points.
    void capture_calibration() {
        constexpr size_t base = 0x3ffcd8;
        for (size_t i = 0; i < 2; ++i) {
            touch[i] = {int(word(ram, base+2*i) & 4095), int(word(ram, base+6+2*i) & 4095),
                        ram[base+4+i]-1, ram[base+10+i]-1};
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
