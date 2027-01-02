// SPDX-License-Identifier: GPL-2.0-or-later
// Verilator testbench for fes_de25_pcm_capture (128-bit PCM2 stereo ring and
// burst-safe inline Avalon-MM arbitration).
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <random>
#include <vector>

#include "Vfes_de25_pcm_capture.h"
#include "verilated.h"

namespace {

constexpr uint32_t kPcmBaseWord = 0x00100500u; // byte 0x01005000
constexpr uint32_t kPcmHeadWord = kPcmBaseWord + 4096u; // byte 0x01015000
constexpr uint32_t kPcmMagic = 0x324d4350u; // "PCM2"
constexpr uint32_t kSlots = 64u;
constexpr uint32_t kSlotWords16 = 64u; // 1024 bytes / 16
constexpr uint32_t kFramesPerBlock = 128u;
constexpr uint32_t kVideoBaseWord = 0x000A0000u;
constexpr uint32_t kVideoSpanWords = 0x00001000u;

void require(bool ok, const char* msg) {
    if (!ok) {
        std::fprintf(stderr, "pcm_capture_tb: FAIL: %s\n", msg);
        std::exit(1);
    }
}

uint32_t crc32_ieee(const uint32_t* words, size_t count) {
    uint32_t crc = 0xffffffffu;
    for (size_t i = 0; i < count; ++i) {
        uint32_t w = words[i];
        for (int b = 0; b < 4; ++b) {
            crc ^= w & 0xffu;
            for (int k = 0; k < 8; ++k)
                crc = (crc >> 1) ^ ((crc & 1u) ? 0xedb88320u : 0u);
            w >>= 8;
        }
    }
    return ~crc;
}

struct Memory {
    std::vector<uint32_t> pcm_words; // covers [0x01005000, 0x01015010)
    std::vector<std::array<uint32_t, 4>> video_words;
    uint32_t active_addr = 0;
    uint8_t active_rem = 0;
    uint32_t active_burst = 0;
    bool prev_owner_video = false;
    uint32_t video_bursts_completed = 0;
    uint32_t pcm_beats = 0;

    Memory() : pcm_words((4097u) * 4u, 0u), video_words(kVideoSpanWords, {0u, 0u, 0u, 0u}) {}

    void on_accept(const Vfes_de25_pcm_capture& dut) {
        const bool is_new = (active_rem == 0);
        if (is_new) {
            active_addr = dut.m_address;
            active_rem = dut.m_burstcount == 0 ? 1 : dut.m_burstcount;
            active_burst = active_rem;
        } else {
            // Burst continuation must stay inside the same client region.
            if (prev_owner_video) {
                require(active_addr >= kVideoBaseWord && active_addr < kVideoBaseWord + kVideoSpanWords,
                        "video burst interrupted by PCM write");
            }
        }
        const bool is_video = active_addr >= kVideoBaseWord && active_addr < kVideoBaseWord + kVideoSpanWords;
        const bool is_pcm = active_addr >= kPcmBaseWord && active_addr <= kPcmHeadWord;
        require(is_video || is_pcm, "write outside expected video/PCM regions");
        if (is_new) prev_owner_video = is_video;

        if (is_video) {
            require(dut.m_byteenable == 0xffffu, "video byte enable changed");
            auto& dst = video_words[active_addr - kVideoBaseWord];
            for (int lane = 0; lane < 4; ++lane) dst[lane] = dut.m_writedata[lane];
        } else {
            require(active_burst == 1u, "PCM write must be single-beat");
            require(dut.m_byteenable == 0xffffu, "PCM byte enable must be 0xffff");
            const uint32_t idx = (active_addr - kPcmBaseWord) * 4u;
            for (int lane = 0; lane < 4; ++lane) pcm_words[idx + lane] = dut.m_writedata[lane];
            ++pcm_beats;
        }

        active_addr += 1u;
        --active_rem;
        if (active_rem == 0 && is_video) ++video_bursts_completed;
    }

    uint32_t pcm_word(uint32_t slot, uint32_t u32_off) const {
        return pcm_words[slot * kSlotWords16 * 4u + u32_off];
    }

    uint32_t head_word(uint32_t u32_off) const {
        return pcm_words[4096u * 4u + u32_off];
    }
};

void set_s_data(Vfes_de25_pcm_capture& dut, uint32_t tag) {
    dut.s_writedata[0] = tag;
    dut.s_writedata[1] = tag ^ 0x11111111u;
    dut.s_writedata[2] = tag ^ 0x22222222u;
    dut.s_writedata[3] = tag ^ 0x33333333u;
}

void test_normal_and_bursts() {
    Vfes_de25_pcm_capture dut;
    Memory mem;
    std::mt19937 rng(0x50434d32u);

#ifdef ALT_RATE
    dut.alt_rate = 1;
#endif
    dut.clk = 0;
    dut.reset = 1;
    dut.clocks = 0;
    dut.left_sample = 0;
    dut.right_sample = 0;
    dut.s_address = 0;
    dut.s_burstcount = 0;
    dut.s_write = 0;
    dut.s_byteenable = 0xffffu;
    set_s_data(dut, 0);
    dut.m_waitrequest = 0;

    auto tick = [&](bool drive_wait = false, int wait_val = 0) {
        dut.m_waitrequest = drive_wait ? wait_val : 0;
        dut.clk = 0;
        dut.eval();
        const bool accepted = dut.m_write && !dut.m_waitrequest;
        if (accepted) mem.on_accept(dut);
        dut.clk = 1;
        dut.eval();
        dut.clocks += 1;
    };

    for (int i = 0; i < 8; ++i) tick();
    dut.reset = 0;

    // Sample generator: with default 3/6250 on 100 MHz, 48 kHz ticks happen every ~2083 clocks.
    // Run 6 blocks worth (~1.6M clocks would be slow? Wait: test uses -GSAMPLE_ACC_INC=1 -GSAMPLE_ACC_MOD=4 or fast tick).
    // Here we compile with SAMPLE_ACC_INC=1, SAMPLE_ACC_MOD=20 for rapid stress testing of full packing + CRC + bursts!
    int16_t cur_l = 100;
    int16_t cur_r = -100;
    uint32_t s_rem = 0;
    uint32_t s_addr = 0;
    uint32_t s_burst = 0;
    uint32_t s_tag = 1;
    std::vector<std::array<uint32_t, 4>> expected_video(kVideoSpanWords, {0u, 0u, 0u, 0u});
    std::vector<bool> written_video(kVideoSpanWords, false);
    std::vector<std::pair<int16_t, int16_t>> sample_history;
    sample_history.reserve(4096);

    uint32_t prev_sample_acc = 0;
    uint32_t next_sample_id = 0;
    bool sample_changed_wait = false;
    (void)prev_sample_acc;
    (void)sample_changed_wait;

    // Drive distinct stereo samples using a monotonic counter indexed at the exact tick.
    uint32_t last_head_seq = 0;
    uint32_t verified_blocks = 0;
    uint32_t prev_drops = 0;
    for (int cyc = 0; cyc < 120000 && verified_blocks < 8; ++cyc) {
        // Update sample slightly ahead of the tick (SAMPLE_ACC_MOD=20, INC=1 -> ticks when acc == 19).
        cur_l = static_cast<int16_t>(1000 + (next_sample_id & 0x1fff));
        cur_r = static_cast<int16_t>(-2000 - static_cast<int32_t>(next_sample_id & 0x1fff));
        dut.left_sample = cur_l;
        dut.right_sample = cur_r;

        // Drive random multi-beat slave bursts with occasional mid-burst bubbles.
        if (s_rem == 0) {
            if ((rng() % 5u) == 0u) {
                s_burst = 1u + (rng() % 16u);
                s_rem = s_burst;
                s_addr = kVideoBaseWord + (rng() % (kVideoSpanWords - 32u));
                dut.s_address = s_addr;
                dut.s_burstcount = static_cast<uint8_t>(s_burst);
                dut.s_write = 1;
                set_s_data(dut, s_tag++);
            } else {
                dut.s_write = 0;
            }
        } else {
            // 20% chance of mid-burst bubble on s_write.
            const bool bubble = (rng() % 5u) == 0u;
            dut.s_write = bubble ? 0 : 1;
            dut.s_address = s_addr;
            dut.s_burstcount = static_cast<uint8_t>(s_burst);
        }

        const int stall = ((rng() % 4u) == 0u) ? 1 : 0;
        const bool s_acc_now = dut.s_write && !dut.s_waitrequest && !stall;
        dut.m_waitrequest = stall;
        dut.clk = 0;
        dut.eval();
        const bool s_will_accept = dut.s_write && !dut.s_waitrequest;
        const bool m_will_accept = dut.m_write && !dut.m_waitrequest;
        const uint32_t cur_s_tag = dut.s_writedata[0];
        if (m_will_accept) mem.on_accept(dut);
        if (s_will_accept) {
            const uint32_t off = s_addr - kVideoBaseWord;
            expected_video[off] = {cur_s_tag, cur_s_tag ^ 0x11111111u,
                                   cur_s_tag ^ 0x22222222u, cur_s_tag ^ 0x33333333u};
            written_video[off] = true;
            ++s_addr;
            --s_rem;
            if (s_rem > 0) set_s_data(dut, s_tag++);
        }
        (void)s_acc_now;

        dut.clk = 1;
        dut.eval();
        dut.clocks += 1;
        if ((cyc % 64) == 63) ++next_sample_id;

        const uint32_t hseq = mem.head_word(0);
        if (hseq != last_head_seq && hseq != 0) {
            require(mem.head_word(1) == kPcmMagic, "head magic mismatch");
            const uint32_t slot = (hseq - 1u) % kSlots;
            require(mem.pcm_word(slot, 0) == hseq, "slot sequence mismatch");
            require(mem.pcm_word(slot, 1) == kPcmMagic, "slot magic mismatch");
            require(mem.pcm_word(slot, 5) == 48000u, "sample rate must be 48000");
            require(mem.pcm_word(slot, 7) == 2u, "channels must be 2");
            const uint32_t drops = mem.pcm_word(slot, 4);
            require(drops == prev_drops, "unexpected block drop under normal pressure");
            prev_drops = drops;
            std::vector<uint32_t> payload(kFramesPerBlock);
            for (uint32_t i = 0; i < kFramesPerBlock; ++i) {
                payload[i] = mem.pcm_word(slot, 16u + i);
                const int16_t l = static_cast<int16_t>(payload[i] & 0xffffu);
                const int16_t r = static_cast<int16_t>(payload[i] >> 16);
                require(l != r, "stereo L and R unexpectedly identical");
                require(static_cast<int32_t>(l) + static_cast<int32_t>(r) == -1000,
                        "stereo L/R pair corrupted");
            }
            const uint32_t got_crc = mem.pcm_word(slot, 6);
            const uint32_t want_crc = crc32_ieee(payload.data(), payload.size());
            require(got_crc == want_crc, "PCM2 IEEE CRC-32 mismatch");
            last_head_seq = hseq;
            ++verified_blocks;
        }
    }

    require(verified_blocks >= 8, "too few verified PCM2 blocks");
    require(mem.video_bursts_completed >= 50, "too few completed video bursts");
    for (uint32_t i = 0; i < kVideoSpanWords; ++i) {
        if (written_video[i]) {
            require(mem.video_words[i] == expected_video[i], "video burst word corrupted");
        }
    }

    // Extended stall: force both banks to fill and drop at least one block, then recover.
    dut.s_write = 0;
    const uint32_t seq_before_stall = mem.head_word(0);
    for (int i = 0; i < 36000; ++i) {
        cur_l = static_cast<int16_t>(1000 + (next_sample_id & 0x1fff));
        cur_r = static_cast<int16_t>(-2000 - static_cast<int32_t>(next_sample_id & 0x1fff));
        dut.left_sample = cur_l;
        dut.right_sample = cur_r;
        tick(true, 1);
        if ((i % 64) == 63) ++next_sample_id;
    }
    bool saw_drop = false;
    for (int i = 0; i < 60000 && !saw_drop; ++i) {
        cur_l = static_cast<int16_t>(1000 + (next_sample_id & 0x1fff));
        cur_r = static_cast<int16_t>(-2000 - static_cast<int32_t>(next_sample_id & 0x1fff));
        dut.left_sample = cur_l;
        dut.right_sample = cur_r;
        tick(true, 0);
        if ((i % 64) == 63) ++next_sample_id;
        const uint32_t hseq = mem.head_word(0);
        if (hseq > seq_before_stall) {
            const uint32_t slot = (hseq - 1u) % kSlots;
            if (mem.pcm_word(slot, 4) > 0) {
                std::vector<uint32_t> payload(kFramesPerBlock);
                for (uint32_t k = 0; k < kFramesPerBlock; ++k)
                    payload[k] = mem.pcm_word(slot, 16u + k);
                require(mem.pcm_word(slot, 6) == crc32_ieee(payload.data(), payload.size()),
                        "recovered PCM2 CRC mismatch");
                saw_drop = true;
            }
        }
    }
    require(saw_drop, "extended stall did not report dropped blocks and recover");

    std::printf("pcm_capture_tb: PASS (blocks=%u, video_bursts=%u, pcm_beats=%u, drops_verified=1)\n",
                verified_blocks, mem.video_bursts_completed, mem.pcm_beats);
}

} // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    test_normal_and_bursts();
    return 0;
}
