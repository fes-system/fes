#include "native/dreamcast/bios_gdrom.h"

#include <cassert>
#include <filesystem>
#include <fstream>
#include <string>
#include <vector>

int main(int argc, char** argv) {
    assert(argc == 2);
    constexpr uint32_t base = 0x005f7000;
    BiosGdrom drive;
    uint64_t cycle = 0;
    const auto access = [&](unsigned offset, uint8_t mask, bool write, unsigned value = 0) {
        uint32_t result = 0;
        const bool accepted = drive.access(base + offset, cycle, mask, write, value, result);
        assert(accepted);
        return result;
    };
    const auto send_packet = [&](unsigned features, std::array<uint8_t, 12> bytes) {
        access(0x84, 1, true, features);
        assert(access(0x9c, 1, true, 0xa0) == 0x80);
        drive.tick(++cycle);
        assert(access(0x18, 1, false) == 0x80);
        cycle += 127;
        drive.tick(cycle);
        assert(access(0x18, 1, false) == 0x48);
        assert(access(0x88, 1, false) == 1);
        assert(!drive.interrupt());
        for (unsigned i = 0; i < bytes.size(); i += 2)
            access(0x80, 3, true, bytes[i] | (bytes[i+1] << 8));
    };
    const auto set_features = [&](unsigned feature, unsigned mode, bool supported) {
        access(0x84, 1, true, feature);
        access(0x88, 1, true, mode);
        assert(access(0x9c, 1, true, 0xef) == 0x80);
        drive.tick(cycle += 128);
        assert(drive.interrupt() && !drive.dma_valid() && !drive.unsupported());
        assert(access(0x88, 1, false) == 3);
        assert(access(0x84, 1, false) == (supported ? 0 : 4));
        assert(access(0x9c, 1, false) == (supported ? 0x40 : 0x41));
        assert(!drive.interrupt());
    };
    set_features(3, 0, true);
    set_features(3, 0x0b, true);
    set_features(3, 0x0c, true);
    set_features(3, 0x22, true);
    set_features(3, 0x7f, false);
    set_features(0xff, 0, false);

    // ATA NOP is a command-register write. SPI TEST UNIT READY also uses
    // opcode zero, but is carried in the packet after ATA PACKET.
    assert(access(0x9c, 1, true, 0) == 0x80);
    drive.tick(cycle += 127);
    assert(!drive.interrupt() && access(0x18, 1, false) == 0x80);
    drive.tick(++cycle);
    assert(!drive.unsupported() && drive.interrupt());
    assert(access(0x84, 1, false) == 4 && access(0x9c, 1, false) == 0x41);
    assert(!drive.interrupt());
    access(0x9c, 1, true, 0x08);
    drive.tick(cycle += 64);
    access(0x9c, 1, true, 0);
    drive.tick(cycle += 64);
    assert(access(0x18, 1, false) == 0 && !drive.interrupt());

    for (unsigned opcode : {0x20u, 0x21u, 0x30u, 0x31u, 0x40u}) {
        send_packet(1, {uint8_t(opcode)});
        assert(!drive.dma_valid());
        assert(!drive.unsupported());
        assert(drive.interrupt());
        assert(access(0x18, 1, false) == 0x41);
        assert(access(0x88, 1, false) == 3);
        assert(access(0x84, 1, false) == 0x20);
        assert(access(0x9c, 1, false) == 0x41);
        assert(!drive.interrupt());
    }

    send_packet(0, {0x13, 0, 0, 0, 10});
    assert(access(0x9c, 1, false) == 0x48);
    assert(access(0x90, 1, false) == 10);
    for (unsigned word : {0xf0u, 2u, 0u, 0u, 0x3au})
        assert(access(0x80, 3, false) == word);
    assert(drive.interrupt());

    const auto pio = [&](std::array<uint8_t, 12> packet, unsigned size) {
        send_packet(0, packet);
        assert(access(0x9c, 1, false) == 0x48);
        assert((access(0x94, 1, false) << 8 | access(0x90, 1, false)) == size);
        std::vector<uint8_t> bytes;
        while (bytes.size() < size) {
            auto word = access(0x80, 3, false);
            bytes.push_back(word);
            if (bytes.size() < size)
                bytes.push_back(word >> 8);
        }
        assert(access(0x9c, 1, false) == 0x40);
        return bytes;
    };

    {
        std::ofstream file(argv[1], std::ios::binary);
        file.put('x');
    }
    BiosGdrom malformed;
    assert(!malformed.mount(argv[1]));
    {
        std::ofstream file(argv[1], std::ios::binary);
        for (unsigned sector = 0; sector < 3; ++sector)
            for (unsigned i = 0; i < 2048; ++i)
                file.put(static_cast<char>(i + sector));
    }
    assert(drive.mount(argv[1]));
    assert(access(0x8c, 1, false) == 0x11);
    send_packet(0, {0});
    assert(access(0x9c, 1, false) == 0x40);
    assert(pio({0x10, 0, 1, 0, 4}, 4) == std::vector<uint8_t>({0x10, 0x41, 1, 1}));
    assert(pio({0x15, 0, 0, 0, 6}, 6) == std::vector<uint8_t>({1, 0, 1, 0, 0, 153}));
    assert(pio({0x15, 0, 1, 0, 6}, 6) == std::vector<uint8_t>({1, 0, 1, 0, 0, 150}));
    auto toc = pio({0x14, 0, 0, 1, 152}, 408);
    std::vector<uint8_t> expected_toc(408, 0xff);
    const std::array<uint8_t, 12> summary{0x41,1,0,0, 0x41,1,0,0, 0x41,0,0,153};
    std::copy(summary.begin(), summary.end(), expected_toc.begin() + 396);
    expected_toc[0] = 0x41;
    expected_toc[1] = expected_toc[2] = 0;
    expected_toc[3] = 150;
    assert(toc == expected_toc);

    const auto reject = [&](std::array<uint8_t, 12> packet, unsigned asc) {
        send_packet(1, packet);
        assert(!drive.dma_valid() && drive.interrupt());
        assert(access(0x9c, 1, false) == 0x41 && access(0x84, 1, false) == 0x50);
        auto sense = pio({0x13, 0, 0, 0, 10}, 10);
        assert(sense[2] == 5 && sense[8] == asc);
    };
    reject({0x30,0x24,0,0,152,0,0,0,0,0,2}, 0x21); // Range crosses lead-out.
    reject({0x30,0x21,0,0,150,0,0,0,0,0,1}, 0x24); // Unsupported MSF addressing.
    send_packet(1, {0x30,0x20,0,0,151,0,0,0,0,0,2});
    for (unsigned sector = 1; sector <= 2; ++sector) {
        for (unsigned i = 0; i < 2048; i += 4) {
            uint32_t expected = 0;
            for (unsigned lane = 0; lane < 4; ++lane)
                expected |= uint32_t(uint8_t(i + sector + lane)) << (8 * lane);
            assert(drive.dma_valid() && !drive.interrupt() && drive.dma_word() == expected);
            drive.tick(cycle += 7); // No ready handshake during this interval.
            assert(drive.dma_valid() && drive.dma_word() == expected);
            drive.accept_word();
        }
    }
    assert(!drive.dma_valid() && drive.interrupt() && access(0x9c, 1, false) == 0x40);

    drive = BiosGdrom{};
    {
        std::ofstream file(argv[1], std::ios::binary);
        file.seekp(45000 * 2048);
        for (unsigned i = 0; i < 2048; ++i)
            file.put(static_cast<char>(i ^ 0x65));
    }
    assert(drive.mount(argv[1], true));
    assert(access(0x8c, 1, false) == 0x81);
    assert(pio({0x15, 0, 2, 0, 6}, 6) == std::vector<uint8_t>({1, 0, 3, 0, 0xb0, 0x5e}));
    toc = pio({0x14, 1, 0, 1, 152}, 408);
    assert(toc[0] == 0xff && toc[8] == 0x41 && toc[9] == 0 && toc[10] == 0xb0 && toc[11] == 0x5e);
    assert(toc[397] == 3 && toc[401] == 3);
    reject({0x30, 0x24, 0, 2, 88, 0, 0, 0, 0, 0, 1}, 0x21); // Audio track.
    auto data = pio({0x30, 0x24, 0, 0xb0, 0x5e, 0, 0, 0, 0, 0, 1}, 2048);
    for (unsigned i = 0; i < data.size(); ++i)
        assert(data[i] == uint8_t(i ^ 0x65));
    assert(!drive.dma_valid());

    // Q subcode reports the sector just transferred, even at a track boundary.
    constexpr std::array<uint8_t, 12> subcode{0x40, 1, 0, 0, 14};
    assert(pio(subcode, 14) == std::vector<uint8_t>(
        {0, 0x15, 0, 14, 0x41, 3, 1, 0, 0, 0, 0, 0, 0xb0, 0x5e}));
    assert(pio({0x40, 1, 0, 0, 5}, 5) == std::vector<uint8_t>({0, 0x15, 0, 14, 0x41}));
    // Raw P-W symbols carry the position in the Q bit, MSB first. Expected
    // CRCs are complemented CRC-16/XMODEM over the first ten bytes.
    auto raw_position = [&](uint8_t status, std::array<uint8_t, 12> q) {
        const auto raw = pio({0x40, 0, 0, 0, 100}, 100);
        assert(raw[0] == 0 && raw[1] == status && raw[2] == 0 && raw[3] == 100);
        for (unsigned i = 0; i < 96; ++i)
            assert(raw[4 + i] == ((q[i / 8] & (0x80 >> (i % 8))) ? 0x40 : 0));
    };
    raw_position(0x15, {0x41, 3, 1, 0, 0, 0, 0, 0x10, 2, 0, 0xad, 0x36});
    assert(pio({0x40, 0, 0, 0, 5}, 5) == std::vector<uint8_t>({0, 0x15, 0, 100, 0}));
    reject({0x40, 2, 0, 0, 14}, 0x24);
    const auto command = [&](std::array<uint8_t, 12> packet) {
        send_packet(1, packet);
        assert(!drive.unsupported() && drive.interrupt() && !drive.dma_valid());
        assert(access(0x9c, 1, false) == 0x40);
    };
    command({0x40, 0});
    command({0x40, 1}); // No data requested.
    command({0x21, 4}); // A pause before the first play is legal.
    assert(pio(subcode, 14)[1] == 0x12);
    reject({0x20, 1, 0, 0, 150, 0, 0, 0, 0, 0, 151}, 0x21); // Data track.
    reject({0x20, 1, 0, 2, 88, 0, 0, 0, 0, 5, 71}, 0x21); // Gap.
    reject({0x20, 1, 0, 2, 88, 0, 0, 0, 0, 2, 88}, 0x24);
    reject({0x21, 0}, 0x24);
    // Flat GD fixture has CD audio from FAD 600 to 1350.
    command({0x20, 1, 0, 2, 88, 0, 1, 0, 0, 2, 94});
    assert(access(0x8c, 1, false) == 0x83);
    drive.tick(cycle += 8000000); // Three frames at 75 Hz on a 200 MHz clock.
    assert(pio({0x10, 0, 0, 0, 10}, 10) ==
           std::vector<uint8_t>({3, 0x81, 1, 2, 1, 0, 2, 91, 0, 0}));
    command({0x21, 4});
    drive.tick(cycle += 200000000);
    assert(pio(subcode, 14) == std::vector<uint8_t>(
        {0, 0x12, 0, 14, 1, 2, 1, 0, 0, 3, 0, 0, 2, 91}));
    raw_position(0x12, {1, 2, 1, 0, 0, 3, 0, 0, 8, 3, 0x46, 0x16});
    command({0x20, 7});
    drive.tick(cycle += 8000000);
    assert(pio(subcode, 14) == std::vector<uint8_t>(
        {0, 0x11, 0, 14, 1, 2, 1, 0, 0, 0, 0, 0, 2, 88}));
    drive.tick(cycle += 16000000);
    assert(access(0x8c, 1, false) == 0x81);
    assert(pio(subcode, 14)[1] == 0x13);
    command({0x20, 1, 0, 2, 88, 0, 15, 0, 0, 2, 94});
    drive.tick(cycle += 200000000);
    assert(pio(subcode, 14)[1] == 0x11);
    drive.reset();
    assert(pio(subcode, 14)[1] == 0x15);

    const auto version = pio({0x11, 0, 18, 0, 8}, 8);
    assert(std::string(version.begin(), version.end()) == "Rev 6.43");
    send_packet(0, {0x70, 0x1f});
    assert(access(0x9c, 1, false) == 0x40);
    const auto security = pio({0x71, 0x1f}, 130);
    assert(security[1] == 3 && security[2] == 0x1f);

    send_packet(0, {0x12, 0, 6, 0, 1});
    assert(access(0x9c, 1, false) == 0x48 && access(0x88, 1, false) == 0);
    access(0x80, 3, true, 0x21);
    assert(pio({0x11, 0, 6, 0, 1}, 1) == std::vector<uint8_t>({0x21}));

    const auto fixture = std::filesystem::path(argv[1]).parent_path() / "gdrom-gdi";
    std::filesystem::create_directories(fixture);
    const auto gdi = fixture / "disc.GDI";
    const auto describe = [&](std::string fourth_track) {
        std::ofstream file(gdi);
        file << "4\n1 0 4 2048 low.bin 0\n2 5 0 2352 audio.raw 0\n"
                "3 45000 4 2352 \"high tracks.bin\" 32\n" << fourth_track << '\n';
    };
    {
        std::ofstream(fixture / "low.bin", std::ios::binary).write(std::string(2048, 'L').data(), 2048);
        std::ofstream(fixture / "audio.raw", std::ios::binary).write(std::string(2352, 0).data(), 2352);
        std::ofstream high(fixture / "high tracks.bin", std::ios::binary);
        const std::array<uint8_t, 16> header{0, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 0, 0, 0, 0, 1};
        high.write(std::string(32, 'P').data(), 32);
        high.write(reinterpret_cast<const char*>(header.data()), header.size());
        for (unsigned i = 0; i < 2048; ++i)
            high.put(uint8_t(i ^ 0xa7));
        high.write(std::string(288, 'E').data(), 288);
        for (unsigned i = 0; i < 2048; ++i)
            high.put(uint8_t(i ^ 0x3c));
    }
    describe("4 45001 4 2048 missing.bin 0");
    assert(!drive.mount(gdi.c_str()));
    assert(pio({0x15, 0, 2, 0, 6}, 6) == std::vector<uint8_t>({1, 0, 3, 0, 0xb0, 0x5e}));
    describe("4 45001 4 2048 \"high tracks.bin\" 33");
    assert(!drive.mount(gdi.c_str())); // Misaligned boundaries in a shared track file.
    describe("4 45001 4 2048 \"high tracks.bin\" 2384");
    assert(drive.mount(gdi.c_str(), false, true));
    BiosGdromMedia retained;
    assert(retained.mount(gdi.string(), false, true));
    const auto high_path = fixture / "high tracks.bin";
    const auto renamed = fixture / "retained.bin";
    std::filesystem::rename(high_path, renamed);
    std::filesystem::create_symlink("retained.bin", high_path);
    BiosGdromMedia other;
    assert(!other.mount(gdi.string(), false, true)); // Reject symlinked tracks.
    assert(other.mount(gdi.string(), false)); // The diagnostic can use a symlink.
    BiosGdromMedia::Sector retained_sector;
    assert(retained.read_sector(45150, retained_sector) && retained_sector[0] == 0xa7);
    std::filesystem::remove(high_path);
    std::filesystem::rename(renamed, high_path);
    describe("4 45001 4 2048 \"../gdrom-gdi/high tracks.bin\" 2384");
    assert(!other.mount(gdi.string(), false, true)); // No parent traversal.
    describe("4 45001 4 2048 \"high tracks.bin\" 2384");

    toc = pio({0x14, 0, 0, 1, 152}, 408);
    assert(toc[0] == 0x41 && toc[3] == 150 && toc[4] == 0x01 && toc[7] == 155);
    assert(toc[397] == 1 && toc[401] == 2 && toc[407] == 156);
    toc = pio({0x14, 1, 0, 1, 152}, 408);
    assert(toc[0] == 0xff && toc[8] == 0x41 && toc[10] == 0xb0 && toc[11] == 0x5e);
    assert(toc[12] == 0x41 && toc[14] == 0xb0 && toc[15] == 0x5f);
    assert(toc[397] == 3 && toc[401] == 4 && toc[406] == 0xb0 && toc[407] == 0x60);
    assert(pio({0x15, 0, 0, 0, 6}, 6) == std::vector<uint8_t>({1, 0, 2, 0, 0xb0, 0x60}));
    assert(pio({0x15, 0, 1, 0, 6}, 6) == std::vector<uint8_t>({1, 0, 1, 0, 0, 150}));
    assert(pio({0x15, 0, 2, 0, 6}, 6) == std::vector<uint8_t>({1, 0, 3, 0, 0xb0, 0x5e}));

    reject({0x30, 0x24, 0, 0, 150, 0, 0, 0, 0, 0, 2}, 0x21); // Gap after track 1.
    reject({0x30, 0x24, 0, 0, 155, 0, 0, 0, 0, 0, 1}, 0x21); // Audio does not supply Mode 1 data.
    reject({0x30, 0x24, 0, 0xb0, 0x5f, 0, 0, 0, 0, 0, 2}, 0x21); // Beyond lead-out.
    const auto gdi_pio = pio({0x30, 0x24, 0, 0xb0, 0x5e, 0, 0, 0, 0, 0, 1}, 2048);
    for (unsigned i = 0; i < gdi_pio.size(); ++i)
        assert(gdi_pio[i] == uint8_t(i ^ 0xa7));

    constexpr std::array<uint8_t, 12> read_two_tracks{0x30, 0x24, 0, 0xb0, 0x5e, 0, 0, 0, 0, 0, 2};
    constexpr unsigned sector_size = 2048;
    const auto check_gdi_word = [&](bool dma, unsigned offset) {
        const unsigned width = dma ? 4 : 2;
        const unsigned pattern = offset < sector_size ? 0xa7 : 0x3c;
        uint32_t expected = 0;
        for (unsigned lane = 0; lane < width; ++lane)
            expected |= uint32_t(uint8_t((offset + lane) ^ pattern)) << (8 * lane);
        assert(drive.dma_valid() == dma);
        if (dma) {
            assert(!drive.interrupt() && drive.dma_word() == expected);
            drive.accept_word();
        } else {
            assert(access(0x80, 3, false) == expected);
        }
    };

    const auto assert_reset = [&] {
        assert(access(0x18, 1, false) == 0x80);
        assert(!drive.dma_valid() && !drive.interrupt());
        assert(access(0x80, 3, false) == 0);
    };
    for (bool dma : {false, true}) {
        const unsigned width = dma ? 4 : 2;
        send_packet(dma, read_two_tracks);
        // Cross the track boundary before aborting so the retry must restart at the first FAD.
        for (unsigned offset = 0; offset < sector_size + 12; offset += width)
            check_gdi_word(dma, offset);
        assert(access(0x18, 1, false) == (dma ? 0x80u : 0x48u));
        assert(drive.interrupt() == !dma);

        // Assert SRST without masking interrupts so a stale IRQ would be visible.
        access(0x18, 1, true, 4);
        assert_reset();
        access(0x9c, 1, true, 0); // NOP cannot override an asserted SRST.
        drive.tick(cycle += 128);
        assert_reset();
        access(0x18, 1, true, 0);
        drive.tick(cycle += 127);
        assert_reset();
        drive.tick(++cycle);
        assert(access(0x18, 1, false) == 0);
        assert(!drive.dma_valid() && !drive.interrupt());
        assert(access(0x80, 3, false) == 0);
        assert(access(0x8c, 1, false) == 0x81); // The GDI is still mounted.

        send_packet(dma, read_two_tracks);
        for (unsigned offset = 0; offset < 2 * sector_size; offset += width) {
            if (!dma && offset % sector_size == 0) {
                assert(drive.interrupt());
                assert(access(0x9c, 1, false) == 0x48);
                assert(!drive.interrupt());
                assert((access(0x94, 1, false) << 8 | access(0x90, 1, false)) == sector_size);
            }
            check_gdi_word(dma, offset);
        }
        assert(!drive.dma_valid() && drive.interrupt() && access(0x9c, 1, false) == 0x40);
        assert(access(0x88, 1, false) == 3 && !drive.interrupt());
    }
    puts("GD-ROM GDI TOC, sessions, PIO and DMA reset-and-retry PASS");
}
