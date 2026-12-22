// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "de25_menu_operations.hpp"
#include "native/de25_core_driver.hpp"
#include "native/de25_core_contract.hpp"
#include "native/dreamcast/gdrom_host.h"
#include "native/linux/mmio.hpp"
#include <atomic>
#include <cassert>
#include <chrono>
#include <future>
#include <unistd.h>

namespace {
using namespace mister;
using namespace mister::native;
using namespace mister::native::generated;
using namespace mister_test::de25_menu;

// Model the boot mailbox independently of GD-ROM status. No input, disc
// request or explicit Stop should be needed to discover a memory fault.
struct Mailbox final : Mmio {
    std::atomic<unsigned> status{1}, polls{0}, health_reads{0};
    std::atomic<unsigned> pixel_reads{0};
    std::uint32_t mailbox_base = DreamcastGdromHost::cpu_base;
    unsigned id = 0x46425231, control = 13, size = 1u << 20, base = 0;
    unsigned fault_after = 0, slow_us = 0;
    std::vector<unsigned> seeks;
    unsigned cursor = 0, clears = 0, starts = 0, verified = 0;
    bool claimed = false, fail_clear = false, stuck = false;

    Error Read32(std::uint32_t offset, std::uint32_t* value) override
    {
        switch (offset - mailbox_base) {
        case DreamcastGdromHost::Id: *value = DreamcastGdromHost::id; break;
        case DreamcastGdromHost::Consumed: *value = 0; break;
        case DreamcastGdromHost::Status: *value = 4; ++polls; break; // DMA, not a fault
        case 0x10: *value = claimed ? 0xc4434231 : 0x44434231; break;
        case 0x18:
            if (cursor == 4) {
                *value = status;
                // A completed framebuffer probe may have left the shared
                // cursor in VRAM between two samples during play.
                if (*value == 3) {
                    ++health_reads;
                    cursor = 0x02000000;
                }
            } else if (cursor == 28) *value = id;
            else if (cursor == 12) *value = control;
            else if (cursor == 16) *value = size;
            else if (cursor == 20) *value = base;
            else if (cursor >= 0x02000000 && cursor < 0x02800000) {
                if (slow_us) std::this_thread::sleep_for(std::chrono::microseconds(slow_us));
                if (++pixel_reads == fault_after) status = 7;
                static constexpr std::uint32_t pattern[] = {0x04030201, 0x08070605, 0x0c0b0a09};
                *value = control == 5 ? 0x07e0f800 : pattern[((cursor-0x02000000)/4)%3];
                cursor += 4;
            }
            else if (cursor == 24) *value = fail_clear ? 0x57524103 : 0x57524102;
            else {
                assert(cursor >= 0x800000 && cursor < 0xa20000);
                *value = 0;
                cursor += 4;
                ++verified;
            }
            break;
        default: assert(false);
        }
        return {};
    }
    Error Write32(std::uint32_t offset, std::uint32_t value) override
    {
        if (offset == mailbox_base + 0x34) {
            if (value == 0x434c414d) claimed = true;
            else {
                if (value >= 0x02000000) seeks.push_back(value);
                cursor = value;
            }
        } else {
            assert(offset == mailbox_base + 0x38 && claimed);
            if (cursor >= 0x800000) cursor += 4;
            else {
                assert(cursor == 8);
                if (value == 0x434c5221) ++clears;
                else if (value == 0x52554e21) { ++starts; status = 3; }
                else {
                    assert(value == 0x53544f50);
                    if (!stuck) status &= ~2u;
                }
            }
        }
        return {};
    }
};

struct Session {
    Operations ops;
    LinuxDe25Menu menu{ops.clock, ops};
    Mailbox box;
    CoreDescriptor descriptor;
    CoreDriverContext context;
    std::promise<Error> fault;
    std::atomic<unsigned> reports{0};
    De25DreamcastCoreDriver driver{menu, box, ops.clock};

    Session()
    {
        descriptor.format = 2;
        descriptor.core.id = context.expected_core = "fes.dreamcast";
        descriptor.core.system = "dc";
        descriptor.target.platform = kDe25NanoProgrammingPlatform;
        descriptor.target.device = kDe25NanoProgrammingDevice;
        descriptor.target.programming_profile = "de25-linux-dreamcast-v1";
        descriptor.abi = {FesApplicationABIID, 1, 0};
        descriptor.build.id = "0123456789abcdeffedcba9876543210";
        descriptor.interfaces = {{FesApplicationInterfaceVideoFixed720p60ID, 1, 0, true},
            {FesApplicationInterfaceGamepadPortsID, 1, 0, true}, {"fes.fabric.de25-scanout", 1, 3, true}};
        context.descriptor = &descriptor;
        context.generation = 17;
        context.report_fault = [this](std::uint64_t generation, Error error) {
            assert(generation == 17);
            assert(++reports == 1);
            fault.set_value(error);
        };
    }

    Error Install()
    {
        driver.BeginSession();
        assert(driver.Identify(context, 1000).error.ok());
        std::unique_ptr<De25DreamcastMedia> media(new De25DreamcastMedia);
        media->firmware.resize(0x220000);
        return driver.Install(std::move(media), 1000);
    }

    void Start()
    {
        assert(Install().ok());
        assert(driver.WaitVideoReady(1000).ok());
        assert(driver.Start(context, 1000).error.ok());
        const unsigned reads = box.health_reads;
        for (int i = 0; i < 500 && (box.polls < 10 || box.health_reads < reads + 2); ++i)
            std::this_thread::sleep_for(std::chrono::milliseconds(1));
        assert(box.polls >= 10 && box.health_reads >= reads + 2 && reports == 0);
    }

    Error Inject(unsigned value)
    {
        auto observed = fault.get_future();
        box.status = value;
        assert(observed.wait_for(std::chrono::seconds(1)) == std::future_status::ready);
        return observed.get();
    }
};

DreamcastFrame Snapshot(Session& s)
{
    std::future<DreamcastFrame> reply;
    assert(s.driver.QueueFrame(&reply).ok());
    assert(reply.wait_for(std::chrono::seconds(2)) == std::future_status::ready);
    return reply.get();
}

void WindowCapture()
{
    Session s;
    s.box.mailbox_base = DreamcastGdromHost::cpu_base + 0x40;
    s.descriptor.interfaces.push_back({FesApplicationInterfaceMemoryHpsDdrID, 1, 0, true});
    s.descriptor.interfaces.push_back({"fes.fabric.de25-hps-window", 1, 0, true});
    s.descriptor.interfaces.push_back({"fes.capture.de25-native", 1, 0, false});
    s.descriptor.interfaces.push_back({FesApplicationInterfaceVideoSessionDisplayID, 1, 0, true});
    assert(CheckDe25DreamcastContract(s.descriptor).ok());
    s.descriptor.interfaces[5].required = true;
    assert(!CheckDe25DreamcastContract(s.descriptor).ok());
    s.descriptor.interfaces[5].required = false;
    s.Start();
    std::future<DreamcastFrame> reply;
    assert(s.driver.QueueFrame(&reply).code == ErrorCode::unsupported_interface);
    assert(s.driver.Quiesce(s.context, 1000).error.ok());
    assert(s.box.status == 1 && s.ops.reaps == 0 && !s.box.pixel_reads);
}

void CaptureFields()
{
    for (unsigned control : {5u, 9u, 13u}) {
        Session s;
        s.box.control = control;
        s.box.size = 98 | (1 << 10) | (4 << 20); // 99 words, two rows, three words of padding
        s.box.base = 0x01000000; // odd field
        s.box.slow_us = 60;
        s.Start();
        const unsigned reads = s.box.health_reads;
        const auto frame = Snapshot(s);
        assert(frame.error.ok() && s.box.health_reads >= reads + 3 && !s.reports);
        std::string expected = "P6\n" + std::to_string(396 / (1 + (control >> 2))) + " 2\n255\n";
        for (unsigned i = 0; i < 66; ++i) {
            if (control == 5) for (unsigned k = 0; k < 3; ++k)
                expected += std::string("\xff\0\0\0\xff\0", 6);
            if (control == 9) expected += "\3\2\1\6\5\4\11\10\7\14\13\12";
            if (control == 13) expected += "\3\2\1\7\6\5\13\12\11";
        }
        assert(frame.ppm == expected);
        assert((s.box.seeks == std::vector<unsigned>{0x2000000,0x2000180,0x2000198,0x2000318}));
        assert(s.driver.Quiesce(s.context, 1000).error.ok());
    }
    for (int bad = 0; bad < 6; ++bad) {
        Session s;
        if (bad == 0) s.box.id = 0xffffffff;
        if (bad == 1) s.box.control = 0;
        if (bad == 2) s.box.control = 9; // incomplete BGR triple
        if (bad == 3) s.box.base = 2;
        if (bad == 4) s.box.base = 0x800000;
        if (bad == 5) s.box.size = 0;
        s.Start();
        const auto frame = Snapshot(s);
        assert(!frame.error.ok() && frame.ppm.empty() && !s.box.pixel_reads && !s.reports);
        assert(s.driver.Quiesce(s.context, 1000).error.ok());
    }
}

void CaptureInterrupted()
{
    for (bool fault : {false,true}) {
        Session s;
        s.box.size = (1 << 20) | (1023 << 10) | 1023;
        s.box.slow_us = 10;
        if (fault) s.box.fault_after = 3;
        std::future<DreamcastFrame> reply, second;
        assert(!s.driver.QueueFrame(&reply).ok());
        s.Start();
        auto report = s.fault.get_future();
        assert(s.driver.QueueFrame(&reply).ok());
        assert(s.driver.QueueFrame(&second).code == ErrorCode::busy);
        if (fault) {
            assert(report.wait_for(std::chrono::seconds(1)) == std::future_status::ready);
            assert(report.get().observed == "dreamcast_memory_fault");
            assert(!s.driver.QueueFrame(&second).ok());
        }
        assert(s.driver.Quiesce(s.context, 1000).error.ok());
        auto frame = reply.get();
        assert(!frame.error.ok() && frame.ppm.empty() && s.reports == unsigned(fault));
        assert(!s.driver.QueueFrame(&second).ok());
    }
}

void FaultAndColdRestart()
{
    Session s;
    s.Start();
    const auto error = s.Inject(7);
    assert(error.code == ErrorCode::io_failed && error.phase == "transport");
    assert(error.observed == "dreamcast_memory_fault");
    assert(!s.driver.Start(s.context, 1000).error.ok());
    assert(s.driver.Quiesce(s.context, 1000).error.ok());
    assert(s.box.status == 5 && s.reports == 1);
    assert(!s.driver.Start(s.context, 1000).error.ok());
    assert(s.menu.Revoke().ok());

    // A freshly programmed image resets the loader and must repeat the
    // entire clear, firmware readback and video activation.
    s.box.claimed = false;
    s.box.status = 1;
    s.box.polls = 0;
    s.reports = 0;
    ++s.context.generation;
    s.Start();
    assert(s.box.clears == 2 && s.box.verified == 2 * 0x220000 / 4 && s.box.starts == 2);
    assert(s.driver.Quiesce(s.context, 1000).error.ok());
    assert(s.box.status == 1 && s.reports == 0);
}
}

void TestNoDiscPreparedMedia()
{
    Session session;
    char path[] = "/tmp/fes-dreamcast-bios-media-XXXXXX";
    const int fd = mkstemp(path);
    assert(fd >= 0);
    assert(ftruncate(fd, 0x200000) == 0);
    const unsigned char marker = 0x71;
    assert(pwrite(fd, &marker, sizeof(marker), 0) == 1);
    assert(close(fd) == 0);

    De25DreamcastMedia media;
    assert(media.Prepare({path, "--no-disc", ""}, session.ops.clock, 1000).ok());
    assert(media.firmware.size() == 0x220000);
    assert(media.firmware[0] == marker && media.firmware[0x200000] == 0xff);

    De25DreamcastMedia missing_disc;
    assert(!missing_disc.Prepare({path, std::string(path) + ".gdi", ""},
                                 session.ops.clock, 1000).ok());
    assert(unlink(path) == 0);
}

void TestLibraryImage()
{
    char path[] = "/tmp/fes-dreamcast-image-XXXXXX";
    const int fd = mkstemp(path);
    assert(fd >= 0);
    const unsigned start = 4096 + 0x220000;
    const unsigned size = (start + 2048 + 2352 + 2048 + 511) & ~511u;
    assert(ftruncate(fd, size) == 0);
    unsigned char bytes[4096] = {'F','E','S','G','D','I','1',0,3};
    auto put = [&](unsigned pos, unsigned n) {
        for (int i = 0; i < 4; ++i) bytes[pos+i] = n >> (i*8);
        assert(pwrite(fd, bytes, sizeof(bytes), 0) == sizeof(bytes));
    };
    put(16, 150); put(20, 151); put(24, 4); put(28, 2048);
    put(32, 600); put(36, 601); put(44, 2352);
    put(48, 45150); put(52, 45151); put(56, 4); put(60, 2048);
    assert(pwrite(fd, "B", 1, 4096) == 1 && pwrite(fd, "F", 1, 4096 + 0x200000) == 1);
    assert(pwrite(fd, "A", 1, start + 2048) == 1);
    assert(pwrite(fd, "D", 1, start + 2048 + 2352) == 1);

    Session session;
    De25DreamcastMedia prepared;
    assert(prepared.Prepare({"", "", "", path}, session.ops.clock, 1000).ok());
    assert(prepared.firmware[0] == 'B' && prepared.firmware[0x200000] == 'F');
    BiosGdromMedia media;
    assert(media.mount_image(path, prepared.firmware));
    assert(media.track_count() == 3 && media.gd() && !media.readable(151, 1));
    BiosGdromMedia::Sector data;
    BiosGdromMedia::AudioSector audio;
    assert(media.read_sector(45150, data) && data[0] == 'D');
    assert(media.read_audio(600, audio) && audio[0] == 'A');
    put(48, 45149);
    assert(!media.mount_image(path, prepared.firmware));
    put(48, 45150); put(44, 2048);
    assert(!media.mount_image(path, prepared.firmware));
    put(44, 2352); put(8, 100);
    assert(!media.mount_image(path, prepared.firmware));
    put(8, 3);
    assert(ftruncate(fd, size-512) == 0 && !media.mount_image(path, prepared.firmware));
    std::fill(bytes + 8, bytes + 4096, 0);
    put(8, 0);
    assert(!media.mount_image(path, prepared.firmware));
    assert(ftruncate(fd, start) == 0 && media.mount_image(path, prepared.firmware));
    assert(!media.gd() && !media.track_count());
    assert(close(fd) == 0 && unlink(path) == 0);
}

int main()
{
    TestLibraryImage();
    TestNoDiscPreparedMedia();
    WindowCapture();
    CaptureFields();
    CaptureInterrupted();
    FaultAndColdRestart();
    Session invalid;
    invalid.Start();
    const auto error = invalid.Inject(0xffffffff);
    assert(error.code == ErrorCode::io_failed && error.observed == "dreamcast_status_lost");
    assert(!invalid.driver.Quiesce(invalid.context, 1000).error.ok());
    Session stuck;
    stuck.Start();
    assert(stuck.Inject(7).observed == "dreamcast_memory_fault");
    stuck.box.stuck = true;
    assert(!stuck.driver.Quiesce(stuck.context, stuck.ops.clock.now).error.ok());
    assert(!stuck.driver.Start(stuck.context, 1000).error.ok());
    Session unready;
    unready.Start();
    assert(unready.Inject(4).observed == "dreamcast_memory_fault");
    assert(!unready.driver.Quiesce(unready.context, 1000).error.ok());
    Session dirty;
    dirty.box.status = 5;
    assert(!dirty.Install().ok() && dirty.box.clears == 0);
    Session failed;
    failed.box.fail_clear = true;
    assert(!failed.Install().ok() && failed.box.clears == 1);
    assert(!failed.driver.Start(failed.context, 1000).error.ok() && failed.box.starts == 0);
}
