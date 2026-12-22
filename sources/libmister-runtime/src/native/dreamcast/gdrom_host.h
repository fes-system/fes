#pragma once

#include "bios_gdrom.h"
#include "bios_g2_devices.h"

#include <cstdint>
#include <cstdio>

// DE25 Dreamcast read-only drive and G2 service. The Linux runtime, private
// HPS diagnostic and Verilator board test all use the same MMIO protocol.
class DreamcastGdromHost {
public:
    static constexpr uint32_t id = 0x44434731;
    static constexpr uint32_t cpu_base = 0x20010400;
    enum Register : unsigned {
        Id = 0x00, Status = 0x04, Request = 0x08, WriteData = 0x0c,
        Reply = 0x10, Complete = 0x14, DmaData = 0x18, Consumed = 0x1c,
        DmaPush = 0x20, Interrupt = 0x24, Address = 0x28,
        TraceIndex = 0x2c, TraceData = 0x30,
        // Write-only. Reads at these offsets still return trace metadata.
        AudioData = 0x34, AudioControl = 0x38,
    };

    struct Transaction {
        uint32_t request, address, data, reply;
        bool valid;
    };

    struct BootStatus {
        uint64_t sample_debt;
        uint32_t arm_pc, arm_mailbox, dma_words, irq;
        bool arm_running, arm_fault, gd_dma;
    };

    // Sample after poll at the same cycle so the debt matches the sampled state.
    BootStatus boot_status(uint64_t cycle) {
        if (native_aica_)
            return {0, 0, 0, consumed_, irq_, false, false, drive_.dma_valid()};
        const auto& arm = aica_.arm();
        return {sample_at(cycle) - sample_, arm.fault() ? arm.fault_pc() : arm.pc(),
                aica_.arm_read(0xf8, 4), consumed_, irq_,
                arm.enabled(), arm.fault(), drive_.dma_valid()};
    }
    bool native_aica() const { return native_aica_; }
    const char* failure() const { return failure_; }

    bool mount(const char* path, bool trace = false, bool strict = false) {
        drive_.trace(trace);
        return drive_.mount(path, false, strict);
    }

    bool mount_image(const std::string& path, std::vector<uint8_t>& firmware) {
        return drive_.mount_image(path, firmware);
    }

    template<class Hash> uint64_t media_identity(Hash hash) const {
        return drive_.media_identity(hash);
    }

    // Called between complete host polls. Pending hardware DMA words have
    // a corresponding issued/consumed position in the host drive state.
    template<class Archive> void checkpoint(Archive& archive) {
        archive(sample_, arm_release_sample_, epoch_, consumed_, irq_, issued_, native_aica_, queued_);
        drive_.checkpoint(archive);
        aica_.checkpoint(archive);
        modem_.checkpoint(archive);
    }

    template<class Io> bool poll(Io& io, uint64_t cycle, Transaction* observation = nullptr, bool audio_fifo = true) {
        if (observation)
            observation->valid = false;
        const uint32_t status = io.read(Status);
        const uint32_t epoch = status & 0xffff0000;
        const uint64_t sample = sample_at(cycle);
        if (epoch != epoch_) {
            epoch_ = epoch;
            failure_[0] = 0;
            native_aica_ = (status & 8) != 0;
            queued_ = 0;
            issued_ = false;
            irq_ = 0;
            consumed_ = io.read(Consumed);
            drive_.reset();
            aica_ = AicaStartup{};
            modem_ = OfflineModem{};
            sample_ = arm_release_sample_ = sample;
        }
        if (!(status & 1))
            return true;

        const bool pcm = audio_fifo && (status & 0x10) != 0;
        const bool playing = drive_.playing();
        const bool paused = drive_.paused();
        const auto serial = drive_.play_serial();
        if (pcm) {
            const unsigned fill = (status >> 6) & 1023;
            if (fill > queued_) {
                std::snprintf(failure_, sizeof failure_, "CD-DA FIFO holds %u after issuing %u", fill, queued_);
                return false;
            }
            drive_.consume_audio(queued_ - fill);
            queued_ = fill;
        }
        drive_.tick(cycle, pcm);
        // A poll can submit only one GD-ROM DMA word. Service the mailbox
        // between individual AICA ticks during a read; retain the larger
        // catch-up slice otherwise. Timer ticks still cover all elapsed time,
        // but time accrued before reset release cannot run the new ARM program.
        const unsigned samples_per_poll = drive_.dma_valid() ? 1 : 8;
        for (unsigned budget = samples_per_poll; !native_aica_ && budget && sample_ < sample; --budget) {
            aica_.tick(sample_ >= arm_release_sample_);
            ++sample_;
        }
        const uint32_t consumed = io.read(Consumed);
        if (consumed != consumed_) {
            if (!issued_ || consumed != consumed_ + 1 || !drive_.dma_valid()) {
                std::snprintf(failure_, sizeof failure_, "GD-ROM DMA completion %u after %u (issued %d, valid %d)",
                              consumed, consumed_, issued_, drive_.dma_valid());
                return false;
            }
            drive_.accept_word();
            issued_ = false;
            consumed_ = consumed;
        }

        uint32_t completion = 0;
        if (status & 2) {
            const uint32_t request = io.read(Request);
            const uint32_t address = io.read(Address);
            const bool had_dma = drive_.dma_valid();
            uint32_t reply = 0;
            const bool write = (request & 0x10) != 0;
            const bool pio = (request & 0x20) != 0;
            const bool g2 = (request & 0x40) != 0;
            const uint8_t mask = request & 0xf;
            const uint32_t data = write ? io.read(WriteData) : 0;
            const bool arm_was_running = aica_.arm().enabled();
            const bool accepted = g2 ? ((!native_aica_ && aica_.access(address, pio, write, mask, data, reply)) ||
                                        (pio && modem_.access(cycle, address, write, mask, data, reply)) ||
                                        empty_g2_expansion_access(address, pio, reply)) :
                                       drive_.access(address, cycle, mask, write, data, reply);
            if (!accepted) {
                std::snprintf(failure_, sizeof failure_, "Unsupported %s %s at %08x (mask %x)",
                              g2 ? "G2" : "GD-ROM", write ? "write" : "read", unsigned(address), unsigned(mask));
                std::fprintf(stderr, "%s\n", failure_);
                return false;
            }
            if (!arm_was_running && aica_.arm().enabled())
                arm_release_sample_ = sample;
            if (observation)
                *observation = {request, address, data, reply, true};
            const bool discard = had_dma && !drive_.dma_valid();
            if (discard)
                issued_ = false;
            irq_ = interrupts();
            io.write(Reply, reply);
            completion = (request & 0xffff0000) | (discard ? 4 : 0) | irq_;
        } else {
            if (irq_ != interrupts()) {
                irq_ = interrupts();
                io.write(Interrupt, epoch | irq_);
            }
            if (!(status & 4) && drive_.dma_valid() && !issued_) {
                io.write(DmaData, drive_.dma_word());
                io.write(DmaPush, epoch);
                // A PIO request can arrive while the MMIO writes cross clocks.
                // Read back the enqueue result and handle a very quick consumer.
                issued_ = (io.read(Status) & 4) || io.read(Consumed) != consumed_;
            }
        }
        if (pcm) {
            // A new play replaces the entire range, including a replay of
            // the same track. Pause retains prefetched words for resume.
            if (serial != drive_.play_serial()) {
                io.write(AudioControl, epoch | 3);
                queued_ = 0;
            } else if (playing != drive_.playing() || paused != drive_.paused()) {
                io.write(AudioControl, epoch | (drive_.playing() ? 1 : drive_.paused() ? 2 : 0));
                if (!drive_.paused() && !drive_.playing()) queued_ = 0;
            }
            // Bound the burst so a guest task-file or G2 request can
            // progress during a refill. Only the mixer removes words.
            for (unsigned i = 0; i < 8 && queued_ < 512 && drive_.playing(); ++i) {
                uint32_t word;
                bool available;
                if (!drive_.audio_word(queued_, word, available)) {
                    std::snprintf(failure_, sizeof failure_, "GD-ROM audio sector read failed");
                    return false;
                }
                if (!available) break;
                io.write(AudioData, word);
                ++queued_;
            }
        }
        // Publish the response only once its playback controls are visible.
        if (status & 2) io.write(Complete, completion);
        if (drive_.unsupported()) {
            if (drive_.command() == 0xa0)
                std::snprintf(failure_, sizeof failure_, "Unsupported GD-ROM packet %02x",
                              unsigned(drive_.packet_opcode()));
            else
                std::snprintf(failure_, sizeof failure_, "Unsupported GD-ROM ATA %02x", unsigned(drive_.command()));
            return false;
        }
        return true;
    }

private:
    static uint64_t sample_at(uint64_t cycle) { return cycle * 44100 / 200000000; }
    uint32_t interrupts() const { return (!native_aica_ && aica_.interrupt() ? 2u : 0u) | drive_.interrupt(); }

    BiosGdrom drive_;
    char failure_[96]{};
    AicaStartup aica_;
    OfflineModem modem_;
    uint64_t sample_ = 0, arm_release_sample_ = 0;
    uint32_t epoch_ = ~0u, consumed_ = 0, irq_ = 0;
    unsigned queued_ = 0;
    bool issued_ = false, native_aica_ = false;
};
