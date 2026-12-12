#pragma once

#include "bios_gdrom_media.h"

#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdio>
#include <limits>

// BIOS probe task file and read-only data-sector endpoint.
class BiosGdrom {
    enum class Phase { idle, resetting, command_busy, receive_packet, send_reply, dma_read, pio_read, set_mode };
    static constexpr uint32_t base = 0x005f7000;
    static constexpr uint8_t ready = 0x40, busy = 0x80, request = 8, check = 1;
    static constexpr uint8_t no_disc = 7, not_ready = 2;
    static constexpr uint8_t ata_nop = 0x00, ata_device_reset = 0x08;
    static constexpr uint64_t command_delay = 128;

    Phase phase_ = Phase::idle;
    uint64_t deadline_ = 0;
    uint8_t status_ = ready, error_ = 1, reason_ = 1, device_ = 0xa0;
    uint8_t command_ = 0, control_ = 0, sense_ = 0;
    uint16_t count_ = 0xeb14;
    bool irq_ = false, unsupported_ = false;
    std::array<uint8_t, 12> packet_{};
    std::array<uint8_t, 408> reply_{};
    unsigned position_ = 0, reply_size_ = 0;

    static constexpr auto sector_size = BiosGdromMedia::sector_size;
    BiosGdromMedia media_;
    bool trace_ = false;
    uint32_t fad_ = BiosGdromMedia::first_fad, remaining_ = 0;
    BiosGdromMedia::Sector sector_{};
    unsigned offset_ = 0;
    std::array<uint8_t, 32> mode_{
        0, 0, 0, 0, 0, 0xb4, 0x19, 0, 0, 8,
        'S', 'E', ' ', ' ', ' ', ' ', ' ', ' ',
        'R', 'e', 'v', ' ', '6', '.', '4', '3',
        '9', '9', '0', '4', '0', '8',
    };
    unsigned mode_end_ = 0;
    uint8_t features_ = 0, sector_count_ = 0, asc_ = 0;

    uint8_t drive_status() const { return media_.leadout() ? 1 : no_disc; } // Paused or empty.

    uint8_t disc_type() const { return media_.gd() ? 0x80 : media_.leadout() ? 0x10 : 0; }

    void complete(uint8_t sense = 0, uint8_t error = 0, uint8_t asc = 0) {
        sense_ = sense;
        asc_ = asc;
        error_ = (sense << 4) | error;
        status_ = ready | ((sense || error) ? check : 0);
        reason_ = 3; // I/O and command completion.
        irq_ = true;
        phase_ = Phase::idle;
    }

    void reset_task_file() {
        status_ = 0;
        error_ = 1;
        reason_ = 1;
        device_ = 0xa0;
        count_ = 0xeb14;
        sense_ = features_ = sector_count_ = asc_ = 0;
        irq_ = false;
        phase_ = Phase::idle;
    }

    void reply(unsigned size) {
        if (size == 0) {
            complete();
            return;
        }
        count_ = reply_size_ = size;
        position_ = 0;
        status_ = ready | request;
        reason_ = 2; // Data to the host.
        irq_ = true;
        phase_ = Phase::send_reply;
    }

    void put_fad(unsigned offset, uint32_t fad) {
        reply_[offset] = fad >> 16;
        reply_[offset + 1] = fad >> 8;
        reply_[offset + 2] = fad;
    }

    void load_sector() {
        offset_ = 0;
        if (!media_.read_sector(fad_, sector_))
            complete(3, 0, 0x11); // Unrecovered read error.
        else if (phase_ == Phase::pio_read) {
            count_ = sector_size;
            status_ = ready | request;
            irq_ = true;
        }
    }

    void start_read() {
        // FAD addressing, user data only, any sector type or Mode 1.
        if (packet_[1] != 0x20 && packet_[1] != 0x24) {
            complete(5, 0, 0x24);
            return;
        }
        const uint32_t start = (packet_[2] << 16) | (packet_[3] << 8) | packet_[4];
        remaining_ = (packet_[8] << 16) | (packet_[9] << 8) | packet_[10];
        if (trace_)
            std::printf("GD-ROM %s read FAD %u, sectors %u\n", features_ & 1 ? "DMA" : "PIO", start, remaining_);
        if (!media_.readable(start, remaining_)) {
            complete(5, 0, 0x21);
            return;
        }
        if (!remaining_) {
            complete();
            return;
        }
        fad_ = start;
        phase_ = features_ & 1 ? Phase::dma_read : Phase::pio_read;
        reason_ = 2;
        status_ = busy;
        load_sector();
    }

    void packet_command() {
        const auto opcode = packet_[0];
        if (trace_) {
            std::printf("GD-ROM packet");
            for (const auto byte : packet_)
                std::printf(" %02x", unsigned(byte));
            std::printf(", features %02x\n", unsigned(features_));
        }
        if (!media_.leadout() && (opcode == 0x00 || opcode == 0x14 || opcode == 0x15 ||
                          opcode == 0x30 || opcode == 0x31)) {
            complete(not_ready, 0, 0x3a); // Medium not present.
            return;
        }
        reply_.fill(0);
        switch (packet_[0]) {
        case 0x00: // TEST UNIT READY
            complete();
            break;
        case 0x14: { // GET TOC.
            const bool high = packet_[1] == 1;
            if (packet_[1] > 1 || (high && !media_.gd())) { complete(5, 0, 0x24); break; }
            const unsigned first = high ? 3 : 1;
            const unsigned last = media_.gd() && !high ? 2 : media_.track_count();
            reply_.fill(0xff);
            for (auto number = first; number <= last; ++number) {
                const auto& track = media_.track(number);
                const auto offset = 4 * (number - 1);
                reply_[offset] = track.control_adr();
                put_fad(offset + 1, track.start);
            }
            reply_[396] = media_.track(first).control_adr();
            reply_[400] = media_.track(last).control_adr();
            reply_[404] = 0x41;
            put_fad(397, first << 16);
            put_fad(401, last << 16);
            put_fad(405, media_.track(last).end);
            reply(std::min<unsigned>((packet_[3] << 8) | packet_[4], reply_.size()));
            break;
        }
        case 0x15: { // REQUEST SESSION
            const uint8_t sessions = media_.gd() ? 2 : 1;
            const uint8_t session = packet_[2];
            if (session > sessions) { complete(5, 0, 0x24); break; }
            const uint8_t first = session == 2 ? 3 : 1;
            reply_[0] = drive_status();
            reply_[2] = session ? first : sessions;
            put_fad(3, session ? media_.track(first).start : media_.leadout());
            reply(std::min<unsigned>(packet_[4], 6));
            break;
        }
        case 0x30: // CD READ
            start_read();
            break;
        case 0x31: // CD READ2
            complete(5, 0, 0x24);
            break;
        case 0x10: { // REQUEST STATUS
            std::array<uint8_t, 10> status{drive_status()};
            if (media_.leadout()) {
                // At a track end, report the track just read until the next request.
                const auto number = media_.track_at(fad_);
                const auto track = number ? number : media_.track_at(fad_ - 1);
                status = {drive_status(), disc_type(), media_.track(track).control_adr(), uint8_t(track), 1, uint8_t(fad_ >> 16),
                          uint8_t(fad_ >> 8), uint8_t(fad_), 0, 0};
            }
            const unsigned offset = std::min<unsigned>(packet_[2], status.size());
            const unsigned size = std::min<unsigned>(packet_[4], status.size() - offset);
            std::copy_n(status.begin() + offset, size, reply_.begin());
            reply(size);
            break;
        }
        case 0x11: { // REQUEST MODE
            const auto start = std::min<unsigned>(packet_[2], mode_.size());
            const auto size = std::min<unsigned>(packet_[4], mode_.size() - start);
            std::copy_n(mode_.begin() + start, size, reply_.begin());
            reply(size);
            break;
        }
        case 0x12: { // SET MODE
            position_ = std::min<unsigned>(packet_[2], 10);
            count_ = std::min<unsigned>(packet_[4], 10 - position_);
            if (!count_) {
                complete();
                break;
            }
            mode_end_ = position_ + count_;
            status_ = ready | request;
            reason_ = 0;
            irq_ = true;
            phase_ = Phase::set_mode;
            break;
        }
        case 0x70: // Check the virtual medium.
            if (media_.gd()) complete();
            else complete(5, 0, 0x24);
            break;
        case 0x71: // Report the result for the mounted virtual GD-ROM.
            if (!media_.gd()) {
                complete(5, 0, 0x24);
                break;
            }
            // The response interleaves each result byte with a variable skip.
            // Encode the 43-byte response using one skip value throughout.
            for (unsigned i = 0; i < 43; ++i)
                reply_[3 * i + 1] = 3;
            reply_[2] = 0x1f;
            reply(130);
            break;
        case 0x13: // REQUEST ERROR
            reply_[0] = 0xf0;
            reply_[2] = sense_;
            reply_[8] = asc_;
            reply(std::min<unsigned>(packet_[4], 10));
            break;
        default:
            std::printf("Unmodeled GD-ROM packet %02x\n", unsigned(packet_[0]));
            unsupported_ = true;
            break;
        }
    }

public:
    template<class Hash> uint64_t media_identity(Hash hash) const { return media_.identity(hash); }
    template<class Archive> void checkpoint(Archive& a) {
        a(phase_, deadline_, status_, error_, reason_, device_, command_, control_, sense_, count_, irq_,
          unsupported_, packet_, reply_, position_, reply_size_, fad_, remaining_, sector_, offset_,
          mode_, mode_end_, features_, sector_count_, asc_);
    }
    bool mount(const char* path, bool gd = false, bool strict = false) {
        if (phase_ != Phase::idle || !media_.mount(path, gd, strict))
            return false;
        fad_ = media_.track(1).start;
        return true;
    }

    void reset() {
        reset_task_file();
        control_ = 0;
        unsupported_ = false;
    }

    void trace(bool enabled) { trace_ = enabled; }

    bool dma_valid() const { return phase_ == Phase::dma_read; }
    uint32_t dma_word() const {
        const auto* p = sector_.data() + offset_;
        return uint32_t(p[0]) | (uint32_t(p[1]) << 8) | (uint32_t(p[2]) << 16) | (uint32_t(p[3]) << 24);
    }
    void advance(unsigned size) {
        offset_ += size;
        if (offset_ == sector_size) {
            ++fad_;
            if (--remaining_)
                load_sector();
            else
                complete();
        }
    }

    void accept_word() { advance(4); }

    void tick(uint64_t cycle) {
        if ((phase_ != Phase::resetting && phase_ != Phase::command_busy) || cycle < deadline_)
            return;
        if (phase_ == Phase::resetting) {
            reset_task_file();
            return;
        }
        switch (command_) {
        case ata_nop:
            complete(sense_, 4, asc_); // ABRT, with the current sense key.
            break;
        case ata_device_reset:
            reset_task_file();
            break;
        case 0xef: { // SET FEATURES, transfer mode in the sector-count latch.
            const bool pio = sector_count_ <= 1 || (sector_count_ >= 8 && sector_count_ <= 12);
            const bool multiword_dma = sector_count_ >= 0x20 && sector_count_ <= 0x22;
            if (trace_)
                std::printf("GD-ROM SET FEATURES %02x, mode %02x\n", unsigned(features_), unsigned(sector_count_));
            // Functional transfers are paced by G1 handshakes in every mode.
            complete(0, features_ == 3 && (pio || multiword_dma) ? 0 : 4);
            break;
        }
        case 0x90: // Execute diagnostics.
            complete(0, 1);
            break;
        case 0xa0: // Receive a 12-byte SPI packet in six words.
            phase_ = Phase::receive_packet;
            status_ = ready | request;
            reason_ = 1;
            position_ = 0;
            break;
        default:
            std::printf("Unmodeled GD-ROM ATA command %02x\n", unsigned(command_));
            unsupported_ = true;
            break;
        }
    }

    bool interrupt() const { return irq_ && (control_ & 2) == 0; }
    bool unsupported() const { return unsupported_; }

    bool access(uint32_t address, uint64_t cycle, uint8_t mask, bool write, uint32_t value, uint32_t& read) {
        if (address == base + 0x80) {
            if (mask != 3)
                return false;
            read = 0;
            if (write && phase_ == Phase::receive_packet) {
                packet_[position_++] = value;
                packet_[position_++] = value >> 8;
                if (position_ == packet_.size())
                    packet_command();
            } else if (write && phase_ == Phase::set_mode) {
                mode_[position_++] = value;
                if (position_ < mode_end_)
                    mode_[position_++] = value >> 8;
                if (position_ == mode_end_)
                    complete();
            } else if (!write && phase_ == Phase::pio_read) {
                read = sector_[offset_] | (uint32_t(sector_[offset_ + 1]) << 8);
                advance(2);
            } else if (!write && phase_ == Phase::send_reply) {
                read = reply_[position_++];
                if (position_ < reply_size_)
                    read |= uint32_t(reply_[position_++]) << 8;
                if (position_ >= reply_size_)
                    complete();
            }
            return true;
        }

        if (mask != 1)
            return false;
        switch (address) {
        case base + 0x18: // Alternate status and device control.
            if (write) {
                const bool resetting = (control_ & 4) != 0;
                control_ = value & 6;
                if (control_ & 4) {
                    phase_ = Phase::resetting;
                    status_ = busy;
                    irq_ = false;
                    deadline_ = std::numeric_limits<uint64_t>::max();
                } else if (resetting) {
                    deadline_ = cycle + command_delay;
                }
            }
            read = status_;
            return true;
        case base + 0x84: // Features writes select how a read payload is transferred.
            if (write) features_ = value;
            read = error_;
            return true;
        case base + 0x88:
            if (write) sector_count_ = value;
            read = reason_;
            return true;
        case base + 0x8c:
            read = disc_type() | drive_status();
            return true;
        case base + 0x90:
            if (write)
                count_ = (count_ & 0xff00) | (value & 0xff);
            read = count_ & 0xff;
            return true;
        case base + 0x94:
            if (write)
                count_ = (count_ & 0xff) | ((value & 0xff) << 8);
            read = count_ >> 8;
            return true;
        case base + 0x98:
            if (write)
                device_ = value;
            read = device_;
            return true;
        case base + 0x9c: { // Primary status acknowledges the IRQ.
            const auto opcode = uint8_t(value);
            const bool resetting = phase_ == Phase::resetting ||
                                   (phase_ == Phase::command_busy && command_ == ata_device_reset);
            if (!write)
                irq_ = false;
            else if (phase_ == Phase::idle || (opcode == ata_device_reset && phase_ != Phase::resetting) ||
                     (opcode == ata_nop && !resetting)) {
                // NOP and DEVICE RESET can interrupt a data phase. Leave
                // dma_read now so the host discards any unaccepted word.
                irq_ = false;
                command_ = opcode;
                deadline_ = cycle + command_delay;
                phase_ = Phase::command_busy;
                status_ = busy;
            }
            read = status_;
            return true;
        }
        default:
            return false;
        }
    }
};
