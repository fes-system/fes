// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "de25_nds_image.hpp"

namespace nds {

// The admitted, read-only card must stay open and immutable through readback.
// File supplies file_size() and ReadExact(offset, buffer, length) as in FES.
// Keep only the CPU bootstrap and local system data in memory.
template<class File>
class LaunchImage {
    enum : unsigned { block_size = 16384 };
    File& card;
    const uint64_t size;
    const size_t capacity;
    const uint32_t media;
    BootImage boot;
    Bytes flash;

    static void fetch(File& file, size_t offset, uint8_t* out, size_t bytes) {
        while (bytes) {
            const size_t n = std::min<size_t>(bytes, block_size);
            if (!file.ReadExact(offset, out, n).ok()) throw std::runtime_error("short card read");
            offset += n;
            out += n;
            bytes -= n;
        }
    }

public:
    LaunchImage(File& file, size_t save_bytes, Bytes firmware = {},
                const Bytes& bios7 = {}, const Bytes& bios9 = {})
        : card(file), size(file.file_size()), capacity(save_bytes),
          media(save_kind(capacity) | (firmware.empty() ? 0u :
                mister::native::generated::FesDe25NdsLoaderFirmwarePresent)),
          boot(size, [&file](size_t offset, uint8_t* out, size_t n) {
              fetch(file, offset, out, n);
          }), flash(std::move(firmware)) {
        check(boot.initial_public_save.empty() || boot.initial_public_save.size() == capacity,
              "title public save capacity mismatch");
        if (!bios7.empty() || !bios9.empty()) {
            boot.bios(true, bios7);
            boot.bios(false, bios9);
        }
        if (flash.empty()) flash.resize(mister::native::generated::FesDe25NdsLoaderFirmwareBytes, 0xff);
        else boot.profile(flash);
    }

    const BootImage& image() const { return boot; }

    // Use resource-relative Mmio, or pass the slave offset within the
    // peripheral bridge. Stage only while held. The runtime owns the HPS
    // window, local clock, controls, RUN, STOP, and save file replacement.
    template<class Mmio, class Clock>
    void stage(Mmio& io, const Clock& clock, uint64_t deadline_ms,
               const Bytes* saved, uint32_t base = 0) const {
        using namespace mister::native::generated;
        check((base & 3) == 0 && base <= UINT32_MAX - (FesDe25NdsLoaderSpan-1),
              "invalid DS loader base");
        check(card.file_size() == size, "card length changed");
        check(!saved || saved->size() == capacity, "backup size mismatch");
        Bytes erased, block(block_size);
        if (!saved && !boot.initial_public_save.empty()) saved = &boot.initial_public_save;
        if (!saved) erased.assign(capacity, 0xff);
        const Bytes& save = saved ? *saved : erased;
        auto budget = [&] {
            if (clock.NowMs() >= deadline_ms) throw std::runtime_error("DS staging timeout");
        };
        auto read = [&](uint32_t reg) {
            uint32_t value = 0;
            if (!io.Read32(base + reg, &value).ok()) throw std::runtime_error("DS loader read failed");
            return value;
        };
        auto write = [&](uint32_t reg, uint32_t value) {
            if (!io.Write32(base + reg, value).ok()) throw std::runtime_error("DS loader write failed");
        };
        budget();
        check(read(FesDe25NdsLoaderIdOffset) == FesDe25NdsLoaderId, "wrong DS loader");
        check(read(FesDe25NdsLoaderVersionOffset) == FesDe25NdsLoaderVersion,
              "unsupported DS loader version");
        constexpr auto held = FesDe25NdsLoaderStatusMemoryReady | FesDe25NdsLoaderStatusDrained;
        constexpr auto idle = FesDe25NdsLoaderSessionDrained | FesDe25NdsLoaderSessionWindowIdle;
        constexpr auto staging = held | FesDe25NdsLoaderStatusStaging;
        check((read(FesDe25NdsLoaderStatusOffset) &
               (held | FesDe25NdsLoaderStatusRunning | FesDe25NdsLoaderStatusMemoryFault)) == held &&
              (read(FesDe25NdsLoaderSessionStatusOffset) &
               (idle | FesDe25NdsLoaderSessionRunning | FesDe25NdsLoaderSessionMemoryFault)) == idle,
              "DS is not held and drained");
        budget();
        write(FesDe25NdsLoaderCardBytesOffset, uint32_t(size));
        write(FesDe25NdsLoaderMediaOffset, media);
        write(FesDe25NdsLoaderCmdOffset, FesDe25NdsLoaderCmdLoad);
        check(read(FesDe25NdsLoaderStatusOffset) == staging &&
              read(FesDe25NdsLoaderCardBytesOffset) == size &&
              read(FesDe25NdsLoaderMediaOffset) == media &&
              read(FesDe25NdsLoaderProgressOffset) == 0, "DS staging rejected");

        for (bool verify : {false,true}) {
            auto transfer = [&](uint32_t start, const Bytes& data, size_t offset, size_t n) {
                budget();
                write(FesDe25NdsLoaderCursorOffset, start);
                for (size_t i = 0; i < n; i += 4) {
                    if ((i & 4095) == 0) budget();
                    const auto value = word(data, offset+i);
                    if (!verify) write(FesDe25NdsLoaderDataOffset, value);
                    else if (read(FesDe25NdsLoaderDataOffset) != value)
                        throw std::runtime_error("DS readback mismatch");
                }
                check(read(FesDe25NdsLoaderCursorOffset) == start+n, "DS loader cursor mismatch");
            };
            transfer(FesDe25NdsLoaderRamBase, boot.ram, 0, FesDe25NdsLoaderRamBytes);
            transfer(FesDe25NdsLoaderBios7Base, boot.ram,
                     FesDe25NdsLoaderBios7Base - FesDe25NdsLoaderRamBase, FesDe25NdsLoaderBios7Bytes);
            transfer(FesDe25NdsLoaderBios9Base, boot.ram,
                     FesDe25NdsLoaderBios9Base - FesDe25NdsLoaderRamBase, FesDe25NdsLoaderBios9Bytes);
            transfer(FesDe25NdsLoaderSaveBase, save, 0, capacity);
            transfer(FesDe25NdsLoaderFirmwareBase, flash, 0, flash.size());
            for (size_t offset = 0; offset < size; offset += block_size) {
                const auto n = std::min<size_t>(size-offset, block_size);
                fetch(card, offset, block.data(), n);
                // The full-word host needs the loader's FF tail support.
                const size_t aligned = (n+3) & ~size_t(3);
                std::fill(block.begin()+n, block.begin()+aligned, 0xff);
                transfer(FesDe25NdsLoaderCardBase+offset, block, 0, aligned);
            }
            // Loading the cartridge header clears DSi memory. Stage the
            // extended programs and handoff records after that clear drains.
            for (const auto& region : boot.extended)
                transfer(FesDe25NdsLoaderRamBase+region.offset, region.bytes, 0, region.bytes.size());
            budget();
            check(read(FesDe25NdsLoaderProgressOffset) == size &&
                  read(FesDe25NdsLoaderStatusOffset) == (staging | FesDe25NdsLoaderStatusLoaded),
                  "incomplete DS load");
            budget();
        }
    }
};
} // namespace nds
