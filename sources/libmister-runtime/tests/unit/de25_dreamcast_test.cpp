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

namespace {
using namespace mister;
using namespace mister::native;
using namespace mister::native::generated;
using namespace mister_test::de25_menu;

// Model the boot mailbox independently of GD-ROM status. No input, disc
// request or explicit Stop should be needed to discover a memory fault.
struct Mailbox final : Mmio {
    std::atomic<unsigned> status{1}, polls{0}, health_reads{0};
    unsigned cursor = 0, clears = 0, starts = 0, verified = 0;
    bool claimed = false, fail_clear = false, stuck = false;

    Error Read32(std::uint32_t offset, std::uint32_t* value) override
    {
        switch (offset - DreamcastGdromHost::cpu_base) {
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
            } else if (cursor == 0x02000000) *value = 7; // pixels, not status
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
        if (offset == DreamcastGdromHost::cpu_base + 0x34) {
            if (value == 0x434c414d) claimed = true;
            else cursor = value;
        } else {
            assert(offset == DreamcastGdromHost::cpu_base + 0x38 && claimed);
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

int main()
{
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
