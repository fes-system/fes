#pragma once

#include "bios_gdrom_media.h"

#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdio>
#include <limits>

// Read-only GD-ROM task file, data sectors and CD-DA transport.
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

    // The reported head stays on the last sector delivered. fad_ is the
    // data transfer cursor and can already point at the following track.
    uint32_t head_fad_ = BiosGdromMedia::first_fad;
    enum class Audio : uint8_t { playing = 0x11, paused = 0x12, ended = 0x13, none = 0x15 };
    struct Playback {
        Audio state = Audio::none;
        uint32_t start = 0, end = 0, fraction = 0;
        uint64_t cycle = 0;
        uint8_t repeats = 0;
    } audio_;
    // Both clocks use the same sub-sector cursor. At 75 sectors/s one
    // stereo frame advances 2,000,000 units and one SH-4 cycle advances 441.
    static constexpr uint32_t sample_units = 2000000;
    static constexpr uint32_t sector_units = BiosGdromMedia::stereo_frames * sample_units;
    BiosGdromMedia::AudioSector audio_sector_{};
    uint32_t cached_audio_fad_ = 0;
    uint32_t play_serial_ = 0;

    uint8_t drive_status() const {
        if (!media_.leadout()) return no_disc;
        return audio_.state == Audio::playing ? 3 : 1;
    }

    void advance_audio(uint64_t frames, uint64_t units) {
        units += audio_.fraction;
        audio_.fraction = uint32_t(units % sector_units);
        frames += units / sector_units;
        if (!frames) return;
        const uint32_t length = audio_.end - audio_.start;
        const uint64_t offset = head_fad_ - audio_.start + frames;
        const uint64_t loops = offset / length;
        if (audio_.repeats != 15) {
            if (loops > audio_.repeats) {
                audio_.repeats = 0;
                audio_.state = Audio::ended;
                head_fad_ = audio_.end - 1;
                return;
            }
            audio_.repeats -= uint8_t(loops);
        }
        head_fad_ = audio_.start + uint32_t(offset % length);
    }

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
        audio_ = {};
        head_fad_ = media_.track_count() ? media_.track(1).start : BiosGdromMedia::first_fad;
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

    uint32_t packet_fad(unsigned offset) const {
        return (packet_[offset] << 16) | (packet_[offset + 1] << 8) | packet_[offset + 2];
    }

    void play(uint64_t cycle) {
        if (packet_[1] == 7) { // Resume only a previously paused range.
            if (audio_.state != Audio::paused || !audio_.end) {
                complete(5, 0, 0x24);
                return;
            }
            audio_.cycle = cycle;
            audio_.state = Audio::playing;
            complete();
            return;
        }
        const uint32_t start = packet_fad(2);
        const uint32_t end = packet_fad(8) ? packet_fad(8) : media_.leadout();
        if (packet_[1] != 1 || start >= end) {
            complete(5, 0, 0x24);
            return;
        }
        for (auto pos = start; pos < end;) {
            const auto track = media_.track_at(pos);
            if (!track || media_.track(track).data()) {
                complete(5, 0, 0x21);
                return;
            }
            pos = media_.track(track).end;
        }
        head_fad_ = start;
        audio_ = {Audio::playing, start, end, 0, cycle, uint8_t(packet_[6] & 15)};
        ++play_serial_;
        complete();
    }

    // GDI supplies track positions, not recorded subchannels. Synthesize
    // the INDEX 01 position Q frame and leave P and R-W clear.
    void raw_position(unsigned track, uint8_t control_adr, uint32_t relative) {
        auto bcd = [](unsigned n) { return uint8_t((n / 10) * 16 + n % 10); };
        std::array<uint8_t, 12> q{control_adr, bcd(track), 1};
        auto msf = [&](unsigned at, uint32_t frames) {
            q[at] = bcd(frames / 4500);
            q[at + 1] = bcd(frames / 75 % 60);
            q[at + 2] = bcd(frames % 75);
        };
        msf(3, relative);
        msf(7, head_fad_);
        uint16_t crc = 0;
        for (unsigned i = 0; i < 10; ++i) {
            crc ^= uint16_t(q[i]) << 8;
            for (unsigned bit = 0; bit < 8; ++bit)
                crc = uint16_t((crc << 1) ^ ((crc & 0x8000) ? 0x1021 : 0));
        }
        q[10] = uint8_t(~(crc >> 8));
        q[11] = uint8_t(~crc);
        for (unsigned i = 0; i < 96; ++i)
            reply_[4 + i] = (q[i / 8] & (0x80 >> (i % 8))) ? 0x40 : 0;
    }

    void subcode() {
        const unsigned track = media_.track_at(head_fad_);
        if (packet_[1] > 1 || !track) {
            complete(5, 0, 0x24);
            return;
        }
        const auto& t = media_.track(track);
        reply_[1] = uint8_t(audio_.state);
        const unsigned requested = (packet_[3] << 8) | packet_[4];
        if (packet_[1] == 0) {
            reply_[3] = 100;
            raw_position(track, t.control_adr(), head_fad_ - t.start);
            reply(std::min(100u, requested));
            return;
        }
        reply_[3] = 14;
        reply_[4] = t.control_adr();
        reply_[5] = uint8_t(track);
        reply_[6] = 1; // GDI describes INDEX 01.
        put_fad(7, head_fad_ - t.start);
        put_fad(11, head_fad_);
        reply(std::min(14u, requested));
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
        const uint32_t start = packet_fad(2);
        remaining_ = packet_fad(8);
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
        audio_ = {};
        fad_ = start;
        phase_ = features_ & 1 ? Phase::dma_read : Phase::pio_read;
        reason_ = 2;
        status_ = busy;
        load_sector();
    }

    void packet_command(uint64_t cycle) {
        const auto opcode = packet_[0];
        if (trace_) {
            std::printf("GD-ROM packet");
            for (const auto byte : packet_)
                std::printf(" %02x", unsigned(byte));
            std::printf(", features %02x\n", unsigned(features_));
        }
        if (!media_.leadout() && (opcode == 0x00 || opcode == 0x14 || opcode == 0x15 ||
                          opcode == 0x20 || opcode == 0x21 || opcode == 0x40 ||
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
        case 0x20: // CD PLAY
            play(cycle);
            break;
        case 0x21: // CD SEEK, pause
            if (packet_[1] != 4) { complete(5, 0, 0x24); break; }
            if (audio_.state == Audio::ended) audio_ = {};
            audio_.state = Audio::paused;
            complete();
            break;
        case 0x40: // GET SCD, raw or Q data
            subcode();
            break;
        case 0x30: // CD READ
            start_read();
            break;
        case 0x31: // CD READ2
            complete(5, 0, 0x24);
            break;
        case 0x10: { // REQUEST STATUS
            std::array<uint8_t, 10> status{drive_status()};
            if (media_.leadout()) {
                const auto track = media_.track_at(head_fad_);
                if (!track) { complete(5, 0, 0x21); break; }
                status = {drive_status(), uint8_t(disc_type() | audio_.repeats),
                          media_.track(track).control_adr(), uint8_t(track), 1,
                          uint8_t(head_fad_ >> 16), uint8_t(head_fad_ >> 8), uint8_t(head_fad_), 0, 0};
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
          mode_, mode_end_, features_, sector_count_, asc_, head_fad_,
          audio_.state, audio_.start, audio_.end, audio_.fraction, audio_.cycle, audio_.repeats);
        cached_audio_fad_ = 0;
    }
    bool mount_image(const std::string& path, std::vector<uint8_t>& firmware) {
        if (phase_ != Phase::idle || !media_.mount_image(path, firmware))
            return false;
        reset_task_file();
        return true;
    }
    bool mount(const char* path, bool gd = false, bool strict = false) {
        if (phase_ != Phase::idle || !media_.mount(path, gd, strict))
            return false;
        audio_ = {};
        cached_audio_fad_ = 0;
        head_fad_ = fad_ = media_.track(1).start;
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
            head_fad_ = fad_;
            ++fad_;
            if (--remaining_)
                load_sector();
            else
                complete();
        }
    }

    void accept_word() { advance(4); }

    bool playing() const { return audio_.state == Audio::playing; }
    bool paused() const { return audio_.state == Audio::paused && audio_.end; }
    uint32_t play_serial() const { return play_serial_; }

    // AICA may have consumed the last few words between a status read
    // and the pause reaching hardware. Account for those even when paused.
    void consume_audio(unsigned samples) {
        if (samples && (playing() || paused()))
            advance_audio(0, uint64_t(samples) * sample_units);
    }

    // Peek beyond the queued stereo pairs without moving the reported head.
    // At a finite end, leave the tail of the FIFO to drain without padding.
    bool audio_word(unsigned queued, uint32_t& word, bool& available) {
        available = false;
        if (!playing()) return true;
        const uint32_t sample = audio_.fraction / sample_units + queued;
        const uint32_t length = audio_.end - audio_.start;
        const uint32_t offset = head_fad_ - audio_.start + sample / BiosGdromMedia::stereo_frames;
        if (audio_.repeats != 15 && offset / length > audio_.repeats)
            return true;
        const auto fad = audio_.start + offset % length;
        if (cached_audio_fad_ != fad) {
            cached_audio_fad_ = 0;
            if (!media_.read_audio(fad, audio_sector_)) return false;
            cached_audio_fad_ = fad;
        }
        const auto* p = audio_sector_.data() + 4 * (sample % BiosGdromMedia::stereo_frames);
        word = p[0] | (uint32_t(p[1]) << 8) | (uint32_t(p[2]) << 16) | (uint32_t(p[3]) << 24);
        available = true;
        return true;
    }

    void tick(uint64_t cycle, bool sample_clock = false) {
        // Headless replay advances at 75 Hz. Split the quotient first so
        // even a long gap cannot overflow the fractional accumulator.
        if (!sample_clock && playing() && cycle > audio_.cycle) {
            const uint64_t elapsed = cycle - audio_.cycle;
            audio_.cycle = cycle;
            advance_audio(elapsed / 8000000 * 3, (elapsed % 8000000) * 441);
        }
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
    uint8_t command() const { return command_; }
    uint8_t packet_opcode() const { return packet_[0]; }

    bool access(uint32_t address, uint64_t cycle, uint8_t mask, bool write, uint32_t value, uint32_t& read) {
        if (address == base + 0x80) {
            if (mask != 3)
                return false;
            read = 0;
            if (write && phase_ == Phase::receive_packet) {
                packet_[position_++] = value;
                packet_[position_++] = value >> 8;
                if (position_ == packet_.size())
                    packet_command(cycle);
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
                    audio_ = {};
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
                if (command_ == ata_device_reset) audio_ = {};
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
