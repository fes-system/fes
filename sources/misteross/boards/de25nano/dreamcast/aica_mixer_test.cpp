#include "Vfes_aica_boot.h"
#include <algorithm>
#include <array>
#include <cassert>
#include <cstdint>
#include <cstdlib>
#include <deque>
#include <fstream>
#include <iostream>
#include <iterator>
#include <utility>
#include <vector>

using Stereo = std::pair<int16_t, int16_t>;

class AicaMixerTest {
public:
    Vfes_aica_boot dut;
    std::vector<uint8_t> wave = std::vector<uint8_t>(2 << 20);
    uint64_t ticks = 0;
    unsigned max_wait = 5;
    unsigned read_count = 0;
    unsigned wait = 0;
    unsigned request_address = 0;
    bool in_flight = false;
    std::deque<Stereo> samples;

    AicaMixerTest() {
        dut.clk = 0;
        dut.reset = 1;
        dut.cdda_sample = 0;
        dut.g2_valid = 0;
        dut.g2_pio = 1;
        dut.g2_write = 0;
        dut.g2_address = dut.g2_mask = dut.g2_wdata = 0;
        dut.wave_ready = 0;
        tick();
        tick();
        dut.reset = 0;
        for (unsigned n = 0; n < 8200; ++n) tick();
    }

    uint32_t wave_read(unsigned x) const {
        return uint32_t(wave[x]) | (uint32_t(wave[x+1]) << 8) |
               (uint32_t(wave[x+2]) << 16) | (uint32_t(wave[x+3]) << 24);
    }

    void tick() {
        dut.clk = 0;
        dut.wave_ready = 0;
        dut.eval();
        if (dut.wave_valid) {
            if (!in_flight) {
                in_flight = true;
                request_address = dut.wave_word;
                wait = 1 + (read_count % max_wait);
            }
            assert(dut.wave_word == request_address);
            if (--wait == 0) {
                unsigned x = request_address * 4;
                dut.wave_ready = 1;
                ++read_count;
                if (dut.wave_write) {
                    for (unsigned lane = 0; lane < 4; ++lane)
                        if (dut.wave_mask & (1u << lane)) wave[x+lane] = dut.wave_wdata >> (8*lane);
                }
                dut.wave_rdata = wave_read(x);
                in_flight = false;
            }
        } else {
            assert(!in_flight);
        }
        dut.clk = 1;
        dut.eval();
        ++ticks;
        if (dut.pcm_valid) samples.emplace_back(int16_t(dut.pcm_left), int16_t(dut.pcm_right));
    }

    void g2_write(unsigned address, uint32_t datum, unsigned mask = 15) {
        dut.g2_address = address;
        dut.g2_wdata = datum;
        dut.g2_mask = mask;
        dut.g2_write = 1;
        dut.g2_valid = 1;
        unsigned n = 0;
        while (!dut.g2_ready && n++ < 500) tick();
        assert(dut.g2_ready);
        tick();
        dut.g2_valid = 0;
        dut.g2_write = 0;
        tick();
    }

    unsigned g2_read(unsigned address, unsigned mask = 3) {
        dut.g2_address = address;
        dut.g2_mask = mask;
        dut.g2_write = 0;
        dut.g2_valid = 1;
        unsigned n = 0;
        while (!dut.g2_ready && n++ < 500) tick();
        assert(dut.g2_ready);
        const unsigned value = dut.g2_rdata;
        tick();
        dut.g2_valid = 0;
        tick();
        return value;
    }

    void reg(unsigned n, unsigned offset, unsigned value, unsigned mask = 3) {
        g2_write(0x700000 + n*128 + offset, value, mask);
    }

    void voice(unsigned slot, unsigned byte_address, unsigned loop_first,
               unsigned loop_end, unsigned pitch, unsigned pan, unsigned format,
               bool loop = true, unsigned level = 0) {
        reg(slot, 0x00, (byte_address >> 16) | (format << 7) | (loop ? 0x200 : 0));
        reg(slot, 0x04, byte_address & 0xffff);
        reg(slot, 0x08, loop_first);
        reg(slot, 0x0c, loop_end);
        reg(slot, 0x18, pitch);
        reg(slot, 0x24, 0xf00 | pan);
        reg(slot, 0x28, level << 8);
    }

    void key(unsigned slot, unsigned format, bool loop, bool enable, bool commit,
             unsigned byte_address = 0) {
        reg(slot, 0, (byte_address >> 16) | (format << 7) | (loop ? 0x200 : 0) |
                     (enable ? 0x4000 : 0) | (commit ? 0x8000 : 0));
    }

    void start() {
        g2_write(0x702800, 0xf, 3);
        (void)next();
        assert(samples.empty());
    }

    Stereo next() {
        unsigned n = 0;
        while (samples.empty() && n++ < 5000) tick();
        assert(!samples.empty());
        const Stereo result = samples.front();
        samples.pop_front();
        assert(!dut.pcm_overrun);
        return result;
    }
};

static void expect(Stereo actual, Stereo expected, unsigned sample) {
    if (actual != expected) {
        std::cerr << "sample " << sample << " actual " << actual.first << ", " << actual.second
                  << " expected " << expected.first << ", " << expected.second << '\n';
        std::abort();
    }
}

static int16_t interpolate(int a, int b, unsigned frac) {
    return ((a * int(1024-frac)) >> 10) + ((b * int(frac)) >> 10);
}

static void cd_audio() {
    AicaMixerTest t;
    t.start();
    t.dut.cdda_sample = 0x7fff8000;
    expect(t.next(), {0, 0}, 0); // Routes reset muted, EXTS stays live.
    t.g2_write(0x7045c0, 0, 3);
    assert(t.g2_read(0x7045c0) == 0x8000 && t.g2_read(0x7045c4) == 0x7fff);
    t.g2_write(0x702040, 0x1f, 1);
    t.g2_write(0x702040, 0x0f00, 2);
    t.g2_write(0x702044, 0x0f0f, 3);
    expect(t.next(), {-32768, 32767}, 1);

    // Check both Q15 truncations independently at every gain and pan.
    constexpr int gain[] = {0,256,362,512,724,1024,1448,2048,2896,4096,5792,8192,
                            11585,16384,23170,32768};
    t.dut.cdda_sample = uint16_t(-21843);
    for (unsigned level = 0; level < 16; ++level) {
        const int16_t near = (-21843 * gain[level]) >> 15;
        for (unsigned pan = 0; pan < 32; ++pan) {
            const int16_t far = (near * gain[15 - (pan & 15)]) >> 15;
            t.g2_write(0x702040, level * 256 + pan, 3);
            expect(t.next(), pan & 16 ? Stereo{near, far} : Stereo{far, near}, level * 32 + pan);
        }
    }

    t.g2_write(0x702040, 0x0f00, 3);
    t.g2_write(0x702044, 0x0f00, 3);
    t.dut.cdda_sample = 0x7fff7fff;
    expect(t.next(), {32767, 32767}, 2);
    t.dut.cdda_sample = 0x80008000;
    expect(t.next(), {-32768, -32768}, 3);
    t.g2_write(0x702800, 0x010d, 3); // Half MVOL then DAC18, before clipping.
    expect(t.next(), {-8192, -8192}, 4);
    t.g2_write(0x702800, 0x800f, 3);
    t.g2_write(0x702040, 0x0f1f, 3);
    t.g2_write(0x702044, 0x0f0f, 3);
    t.dut.cdda_sample = 0x7fff8000;
    expect(t.next(), {-1, -1}, 5);
    t.dut.cdda_sample = 0;
    expect(t.next(), {0, 0}, 6);
}

static void synthetic_pcm() {
    AicaMixerTest t;
    t.start();
    constexpr std::array<int16_t, 4> left{-28000, 16499, 30211, -620};
    constexpr std::array<int16_t, 4> right{1024, -1024, 32512, -32768};
    // The sample RAM is written through the same guest G2 DMA aperture.
    t.g2_write(0x800000, uint16_t(left[0]) | (uint32_t(uint16_t(left[1])) << 16));
    t.g2_write(0x800004, uint16_t(left[2]) | (uint32_t(uint16_t(left[3])) << 16));
    t.g2_write(0x800220, 0x807ffc04);
    t.voice(0, 0, 1, 4, 0x7a00, 31, 0); // 0.75 source samples per output
    t.voice(63, 0x220, 0, 4, 0, 15, 1); // PCM8, one source sample per output
    t.key(0, 0, true, true, false);
    expect(t.next(), {0, 0}, 0); // KYONB alone does not start either voice.
    t.key(63, 1, true, true, true);

    unsigned ca = 0, phase = 0;
    uint64_t after = 0;
    for (unsigned n = 0; n < 128; ++n) {
        const auto actual = t.next();
        expect(actual, {interpolate(left[ca], left[ca == 3 ? 1 : ca+1], phase), right[n % 4]}, n);
        if (n != 0) assert(t.ticks - after >= 2230 && t.ticks - after <= 2305);
        after = t.ticks;
        phase += 768;
        if (phase >= 1024) {
            phase -= 1024;
            ca = ca == 3 ? 1 : ca+1;
        }
    }
    // Both clients use the common sample monitor. Reading the low byte
    // must not clear LP. The full read consumes it exactly once.
    t.g2_write(0x70280c, 63u << 8, 2);
    assert(t.g2_read(0x70280c) == 63u << 8);
    assert(t.g2_read(0x702814) == 0);
    assert(t.g2_read(0x702810, 1) == 0xc000);
    assert(t.g2_read(0x702810) == 0xc000);
    assert(t.g2_read(0x702810) == 0x4000);
    // Second global commit sees both updated KYONB flags.
    t.key(0, 0, true, false, false);
    t.key(63, 1, true, false, true);
    expect(t.next(), {0, 0}, 128);
}

static void one_shot() {
    AicaMixerTest t;
    t.start();
    t.g2_write(0x800000, 0x08000400);
    t.voice(4, 0, 0, 2, 0, 0, 0, false);
    t.key(4, 0, false, true, true);
    assert((t.g2_read(0x700200) & 0x4000) != 0);
    expect(t.next(), {1024, 1024}, 0);
    expect(t.next(), {2048, 2048}, 1);
    expect(t.next(), {0, 0}, 2);
    assert((t.g2_read(0x700200) & 0x4000) == 0);
    t.g2_write(0x70280c, 4u << 8, 2);
    assert(t.g2_read(0x702814) == 0);
    assert(t.g2_read(0x702810) == 0xffff);
}

static void live_wave_write() {
    AicaMixerTest t;
    t.start();
    t.g2_write(0x800000, 0x04000400);
    t.voice(4, 0, 0, 2, 0, 0, 0);
    t.key(4, 0, true, true, true);
    for (unsigned n = 0; n < 4; ++n) expect(t.next(), {1024, 1024}, n);
    const unsigned reads = t.read_count;
    t.g2_write(0x800000, 0x08000800);
    for (unsigned n = 4; n < 8; ++n) expect(t.next(), {2048, 2048}, n);
    assert(t.read_count == reads + 2); // one write and one audio refill
}

struct Decoder {
    int previous = 0;
    int width = 127;
    int16_t sample(unsigned code) {
        constexpr unsigned factor[]{230, 230, 230, 230, 307, 409, 512, 614};
        auto abs = std::min(32767, (width * (2*int(code%8)+1))/8);
        previous = std::clamp(previous + ((code & 8) ? -abs : abs), -32768, 32767);
        width = std::clamp(int(width*factor[code%8]/256), 127, 24576);
        return previous;
    }
};

static void synthetic_adpcm(unsigned pitch, unsigned units) {
    AicaMixerTest t;
    t.start();
    t.max_wait = 19;
    constexpr unsigned loop_first = 2, loop_end = 12;
    constexpr std::array<uint8_t, 6> codes{0x76, 0xdf, 0x63, 0x7e, 0xaa, 0x71};
    std::array<int16_t, loop_end> decoded{};
    Decoder ref;
    for (unsigned n = 0; n < codes.size(); ++n) t.wave[0x208+n] = codes[n];
    for (unsigned n = 0; n < decoded.size(); ++n)
        decoded[n] = ref.sample((codes[n/2] >> ((n & 1)*4)) & 15);
    t.voice(20, 0x208, loop_first, loop_end, pitch, 0, 2);
    t.key(20, 2, true, true, true);
    unsigned ca = 0, phase = 0;
    for (unsigned n = 0; n < 128; ++n) {
        const unsigned following = ca+1 == loop_end ? loop_first : ca+1;
        const int16_t value = interpolate(decoded[ca], decoded[following], phase);
        expect(t.next(), {value, value}, n);
        phase += units;
        while (phase >= 1024) {
            phase -= 1024;
            ca = ca+1 == loop_end ? loop_first : ca+1;
        }
    }
}

static std::vector<uint8_t> load(const char* path) {
    std::ifstream bytes(path, std::ios::binary);
    assert(bytes.good());
    return {std::istreambuf_iterator<char>(bytes), {}};
}

static unsigned little(const std::vector<uint8_t>& b, size_t at, unsigned n) {
    unsigned r = 0;
    for (unsigned k = 0; k < n; ++k) r |= unsigned(b.at(at+k)) << (8*k);
    return r;
}

static void sonic_pcm16(const char* state, const char* audio) {
    const auto frozen = load(state);
    const auto expected = load(audio);
    // Flycast x86-64 V59 serializes 2 MiB of AICA RAM here. The next
    // block is common and slot registers, then voice cursors. No game
    // data lives in the test or is needed to run the synthetic vectors.
    constexpr unsigned start = 969, regs = start + (2 << 20) + 16;
    constexpr unsigned cursor = regs + 0x8000;
    assert(little(frozen, 0, 4) == 854 && little(frozen, 4, 4) == 0x1000000);
    assert(little(frozen, start+0xf8, 4) == 0x43455845);
    assert(expected.size() >= 4*4096);
    AicaMixerTest t;
    t.start();
    std::copy_n(frozen.data()+start, (2 << 20), t.wave.data());
    std::array<unsigned, 2> addresses{};
    for (unsigned slot : {60, 61}) {
        const unsigned r = regs + slot*128, c = cursor + slot*72;
        const unsigned address = little(frozen, c, 4);
        addresses[slot-60] = address;
        assert(little(frozen, c+4, 4) == 73 && little(frozen, c+8, 4) == 336);
        assert(little(frozen, r+0x18, 2) == 0x79cd && little(frozen, r+0x24, 2) == (slot == 60 ? 0xf1f : 0xf0f));
        assert(little(frozen, r+0x28, 2) == 0x20 && little(frozen, c+38, 4) == 0);
        t.voice(slot, address, little(frozen, r+8, 2), little(frozen, r+12, 2),
                0x79cd, slot == 60 ? 31 : 15, 0);
    }
    t.key(60, 0, true, true, false, addresses[0]);
    t.key(61, 0, true, true, true, addresses[1]);
    for (unsigned n = 0; n < 100; ++n) (void)t.next();
    // Seek to the checkpoint's fractional cursor using one ordinary pitch
    // write for each voice. 100*742 + 888 = 73*1024 + 336.
    for (unsigned slot : {60, 61}) t.reg(slot, 0x18, 0x7af0);
    (void)t.next();
    for (unsigned slot : {60, 61}) t.reg(slot, 0x18, 0x79cd);
    for (unsigned n = 0; n < 4096; ++n)
        expect(t.next(), {int16_t(little(expected,4*n,2)), int16_t(little(expected,4*n+2,2))}, n);
    std::cout << "4096 consecutive Sonic PCM16 stereo frames match Flycast, no AICA overrun\n";
}

int main(int argc, char** argv) {
    assert(argc == 1 || argc == 3);
    cd_audio();
    synthetic_pcm();
    one_shot();
    live_wave_write();
    synthetic_adpcm(0x7a00, 768);
    synthetic_adpcm(0x0bc0, 3968);
    std::cout << "AICA key latching, wave arbitration, CD-DA routes, PCM16/8 and ADPCM looping passed\n";
    if (argc == 3) sonic_pcm16(argv[1], argv[2]);
}
