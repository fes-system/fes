// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/de25_nds_stream.hpp"
#include "de25_nds_endpoint.hpp"

namespace {
using namespace mister_test::nds;
struct Card {
    Bytes bytes = Guest(1);
    bool fail = false;
    size_t file_size() const { return bytes.size(); }
    mister::Error ReadExact(size_t offset, std::uint8_t* out, size_t count) {
        assert(count <= 16384 && offset <= bytes.size() && count <= bytes.size() - offset);
        if (fail) return {mister::ErrorCode::io_failed, "test short read", "media"};
        std::copy_n(bytes.data() + offset, count, out);
        return {};
    }
};

template<class F> void Reject(F f) {
    try {
        f();
    } catch (const std::runtime_error&) {
        return;
    }
    assert(false);
}

// NIST SP 800-38A, F.5.1. The second block exercises counter carry.
void TestAesCtr() {
    const uint8_t key[] = {
        0x2b, 0x7e, 0x15, 0x16, 0x28, 0xae, 0xd2, 0xa6,
        0xab, 0xf7, 0x15, 0x88, 0x09, 0xcf, 0x4f, 0x3c};
    const uint8_t iv[] = {
        0xf0, 0xf1, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7,
        0xf8, 0xf9, 0xfa, 0xfb, 0xfc, 0xfd, 0xfe, 0xff};
    const uint8_t plaintext[] = {
        0x6b, 0xc1, 0xbe, 0xe2, 0x2e, 0x40, 0x9f, 0x96,
        0xe9, 0x3d, 0x7e, 0x11, 0x73, 0x93, 0x17, 0x2a,
        0xae, 0x2d, 0x8a, 0x57, 0x1e, 0x03, 0xac, 0x9c,
        0x9e, 0xb7, 0x6f, 0xac, 0x45, 0xaf, 0x8e, 0x51};
    const uint8_t ciphertext[] = {
        0x87, 0x4d, 0x61, 0x91, 0xb6, 0x20, 0xe3, 0x26,
        0x1b, 0xef, 0x68, 0x64, 0x99, 0x0d, 0xb6, 0xce,
        0x98, 0x06, 0xf6, 0x6b, 0x79, 0x70, 0xfd, 0xff,
        0x86, 0x17, 0x18, 0x7b, 0xb9, 0xff, 0xfd, 0xff};
    for (size_t size : {1, 16, 23, 32}) {
        Bytes data(ciphertext, ciphertext + size);
        nds::tiny_aes::AES_ctx ctx;
        nds::tiny_aes::AES_init_ctx_iv(&ctx, key, iv);
        nds::tiny_aes::AES_CTR_xcrypt_buffer(&ctx, data.data(), data.size());
        assert(std::equal(data.begin(), data.end(), plaintext));
    }
}

void TestAdmission() {
    Card card;
    using Image = nds::LaunchImage<Card>;
    Reject([&] { Image bad(card, 4096); });
    Reject([&] { Image bad(card, 512, {}, Bytes(16384)); });
    Reject([&] { Image bad(card, 512, Bytes(262143)); });
    for (auto field : {0x20, 0x30}) {
        auto wrong = card;
        Put(wrong.bytes, field, 0xfffffffcu);
        Reject([&] { Image bad(wrong, 512); });
        wrong = card;
        Put(wrong.bytes, field+4, 0);
        Reject([&] { Image bad(wrong, 512); });
    }
    Put(card.bytes, 0x34, 0x02400000);
    Put(card.bytes, 0x38, 0x02400000);
    Reject([&] { Image alias(card, 512); });
}

void TestDsiPrograms() {
    Card card;
    card.bytes.resize(0x2200);
    card.bytes[0x12] = 2;
    card.bytes[0x1c] = 1;
    auto image = [&] {
        return nds::BootImage(card.file_size(), [&](size_t at, uint8_t* out, size_t count) {
            assert(card.ReadExact(at, out, count).ok());
        });
    };
    Put(card.bytes,0x1c0,0x1800);
    Put(card.bytes,0x1c8,0x02c00000);
    Put(card.bytes,0x1cc,4);
    Put(card.bytes,0x1800,0xa9a9);
    Put(card.bytes,0x1d0,0x1900);
    Put(card.bytes,0x1d8,0x03080000);
    Put(card.bytes,0x1dc,4);
    Put(card.bytes,0x1900,0xa7a7);
    Put(card.bytes,0x180,0x81);
    Put(card.bytes,0x1a0,0x00900080);
    auto boot = image();
    assert(boot.extended.size() == 3);
    assert(boot.extended[0].offset == 0x1c00000 && Get(boot.extended[0].bytes,0) == 0xa9a9);
    assert(boot.extended[1].offset == 0x440000 && Get(boot.extended[1].bytes,0) == 0xa7a7);
    assert(boot.extended[2].offset == 0x1ffc000 && Get(boot.extended[2].bytes,0x3c40) == 1);
    Put(card.bytes,0x180,0x80);
    Reject(image);
    Put(card.bytes,0x1d8,0x02c00000);
    Reject(image);
    Put(card.bytes,0x1d8,0x02c00004);
    Put(card.bytes,0x1dc,0xfffffffcu);
    Reject(image);
    Put(card.bytes,0x1dc,4);
    card.bytes[0x1c] |= 2;
    Reject(image);
}

void TestCardCapacity() {
    // The guest occupies just the header and two words. Exercise large
    // file extents without allocating or reading unused ROM padding.
    auto check = [](uint8_t exponent, size_t size, uint32_t expected) {
        Card card;
        card.bytes[0x14] = exponent;
        nds::BootImage image(size, [&](size_t at, uint8_t* out, size_t n) {
            assert(card.ReadExact(at, out, n).ok());
        });
        for (auto at : {0x3ff800, 0x3ff804, 0x3ffc00, 0x3ffc04})
            assert(Get(image.ram, at) == expected);
        assert(image.ram[0x3ffe14] == exponent);
    };
    constexpr uint32_t ids[] = {0x07c2, 0x0fc2, 0x1fc2, 0x3fc2, 0x7fc2, 0xffc2, 0xfec2};
    for (unsigned i = 0; i < 7; ++i) {
        const size_t size = (8u << 20) << i;
        check(6+i, 1025, ids[i]); // trimmed card
        check(0, size, ids[i]);  // capacity omitted
        if (i) check(6, (size >> 1)+1, ids[i]); // file outgrew its header
    }
    check(0, 1025, ids[0]);
    check(255, 0x800001, ids[1]);
}

void TestTouchCalibration() {
    Card card;
    nds::BootImage image(card.file_size(), [&](size_t offset, uint8_t* out, size_t count) {
        assert(card.ReadExact(offset, out, count).ok());
    });
    for (int x = 0; x < 256; ++x) assert(image.adc(0, x) == 256u + 14*x);
    for (int y = 0; y < 192; ++y) assert(image.adc(1, y) == 256u + 18*y);

    // Invert the ADC table using only the guest's one-based settings.
    auto round_trip = [&] {
        for (int axis : {0, 1}) {
            const size_t base = 0x3ffcd8;
            const int a1 = nds::word(image.ram, base+2*axis) & 4095;
            const int a2 = nds::word(image.ram, base+6+2*axis) & 4095;
            const int p1 = image.ram[base+4+axis], p2 = image.ram[base+10+axis];
            assert(a2 != a1);
            for (int p = 0; p < (axis ? 192 : 256); ++p) {
                const int raw = image.adc(axis, p);
                assert((raw-a1)*(p2-p1)/(a2-a1) + p1-1 == p);
            }
        }
    };
    round_trip();
    Put(image.ram, 0x3ffcd8, 0);
    assert(image.adc(0, 0) == 256 && image.adc(1, 0) == 256);

    // Counter wrap selects the second slot. Its one-based screen points
    // (33,25) and (225,169) correspond to LCD pixels (32,24) and (224,168).
    Bytes firmware(0x40000);
    Put(firmware, 0x20, 0x7fc0);
    // Two full records. CRCs here are fixed test vectors.
    Put(firmware, 0x3fe70, 0xf0eb007f);
    Put(firmware, 0x3ff58, 736 | (824 << 16));
    Put(firmware, 0x3ff5c, 33 | (25 << 8) | (3232 << 16));
    Put(firmware, 0x3ff60, 3272 | (225 << 16) | (169u << 24));
    Put(firmware, 0x3ff70, 0x8a560000);
    image.profile(firmware);
    assert(nds::word(image.ram, 0x3ff864) == 0);
    assert(std::equal(firmware.begin()+0x3ff00, firmware.begin()+0x3ff70, image.ram.begin()+0x3ffc80));
    round_trip();
    auto verify = [&] {
        for (int x = 0; x < 256; ++x) assert(image.adc(0, x) == 320u + 13*x);
        for (int y = 0; y < 192; ++y) assert(image.adc(1, y) == 416u + 17*y);
    };
    verify();
    std::fill_n(image.ram.begin()+0x3ffcd8, 12, 0);
    verify();

    // An interrupted write can leave a newer counter next to a
    // corrupted record. Neither the name nor the ADC table may leak.
    firmware[0x3ff06] ^= 1;
    image.profile(firmware);
    assert(std::equal(firmware.begin()+0x3fe00, firmware.begin()+0x3fe70, image.ram.begin()+0x3ffc80));
    assert(nds::word(image.ram, 0x3ff864) == 0 && image.adc(0, 0) == 256);
    firmware[0x3ff06] ^= 1;
    firmware[0x3fe70] = 1;
    firmware[0x3fe72] ^= 1;
    image.profile(firmware);
    verify();

    // A high counter byte is invalid, even if the data CRC matches.
    firmware[0x3ff71] = 1;
    image.profile(firmware);
    assert(nds::word(image.ram, 0x3ff864) == 1);
    assert(nds::word(image.ram, 0x3ffc80) == 0x01000005);
    assert(image.adc(0, 255) == 3826 && image.adc(1, 191) == 3694);
    firmware[0x3ff71] = 0;
    firmware[0x3fe72] ^= 1;
    image.profile(firmware);
    assert(nds::word(image.ram, 0x3ff864) == 0 && image.adc(0, 0) == 256);

    // Only the next generation wins, including 127 -> 0.
    for (unsigned first = 0; first < 128; ++first) {
        firmware[0x3fe70] = first;
        for (unsigned second = 0; second < 128; ++second) {
            firmware[0x3ff70] = second;
            image.profile(firmware);
            const bool newer = (second+128-first) % 128 == 1;
            assert(image.adc(0, 0) == (newer ? 320u : 256u));
        }
    }
    firmware[0x3fe72] ^= 1;
    firmware[0x3ff70] = 128;
    image.profile(firmware);
    assert(nds::word(image.ram, 0x3ff864) == 1);
    firmware[0x3fe72] ^= 1;

    // A missing span keeps the synthetic fallback on that axis only.
    firmware[0x3ff62] = firmware[0x3ff5c];
    Put(firmware, 0x3ff70, 0x4a960000);
    image.profile(firmware);
    assert(image.adc(0, 32) == 704 && image.adc(1, 24) == 824);
}

void TestStream(unsigned tail) {
    Card card;
    card.bytes.resize(16384 + tail, 0xa5);
    card.bytes[0x14] = 12; // trimmed 512 MiB image
    TestClock clock;
    LoaderPort io(clock);
    io.card.resize(16388, 0x71);
    nds::LaunchImage<Card> image(card, 512, {}, Bytes(16384, 0x17), Bytes(4096, 0x19));
    const auto stage = [&] { image.stage(io, clock, 200, nullptr); };
    io.bad_version = true;
    Reject(stage);
    io.bad_version = false;
    io.running = true;
    Reject(stage);
    io.running = false;
    io.fault = true;
    Reject(stage);
    io.fault = false;
    clock.now = 200;
    Reject(stage);
    clock.now = 100;
    Reject([&] { image.stage(io, clock, 200, nullptr, 0xffffffc4); });
    assert(!io.writes);
    const Bytes save(512, 0x5a);
    image.stage(io, clock, 200, &save);
    assert(io.loaded() && !io.running && !io.starts && !io.stops);
    assert(io.reg[4] == 1 && io.progress() == card.bytes.size());
    assert(std::equal(card.bytes.begin(), card.bytes.end(), io.card.begin()));
    assert(io.card.at(card.bytes.size()) == 0x71);
    for (auto at : {0x3ff800, 0x3ff804, 0x3ffc00, 0x3ffc04})
        assert(Get(io.ram, at) == 0xfec2);
    assert(std::equal(save.begin(), save.end(), io.ram.begin()+0x800000));
    assert(Get(io.ram, 0) == 0xeafffffe && Get(io.ram, 0x400000) == 0xeafffffe);
    assert(io.ram.at(0x430000) == 0x17 && io.ram.at(0x434fff) == 0x19);
    assert(io.ram.at(0x900000) == 0xff && io.ram.at(0x93ffff) == 0xff);
    assert(std::equal(std::begin(nds::boot9), std::end(nds::boot9), io.ram.begin()+0x3ff900));
    assert(std::equal(std::begin(nds::boot7), std::end(nds::boot7), io.ram.begin()+0x3ffa00));
    io.corrupt = true;
    Reject(stage);
    io.corrupt = false;
    card.fail = true;
    Reject(stage);
    assert(!io.starts);
}
}

int main() {
    TestAesCtr();
    TestAdmission();
    TestDsiPrograms();
    TestCardCapacity();
    TestTouchCalibration();
    for (unsigned tail = 0; tail < 4; ++tail) TestStream(tail);
    std::puts("PASS DS direct entry, version check, staged transfer, readback and card tails");
}
