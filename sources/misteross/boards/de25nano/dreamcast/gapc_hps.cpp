// Standalone reader for the private GAPC diagnostic. No production service
// starts this executable. One process must own the mailbox trace selector.
#include "gapc_read.hpp"
#include "native/dreamcast/gdrom_host.h"
#include "native/linux/mmio.hpp"

#include <cerrno>
#include <chrono>
#include <csignal>
#include <cstdio>
#include <exception>
#include <fcntl.h>
#include <stdexcept>
#include <string_view>
#include <sys/file.h>
#include <system_error>
#include <unistd.h>
#include <thread>

namespace {
volatile std::sig_atomic_t stop = 0;
void request_stop(int) { stop = 1; }

class SelectorLease {
public:
    SelectorLease() {
        // The appliance guarantees writable /run, but not /run/lock.
        fd_ = ::open("/run/fes-dreamcast-trace.lock",
                     O_CREAT | O_RDWR | O_CLOEXEC | O_NOFOLLOW, 0600);
        if (fd_ < 0)
            throw std::system_error(errno, std::generic_category(), "open Dreamcast trace selector lock");
        if (::flock(fd_, LOCK_EX | LOCK_NB) < 0) {
            const int error = errno;
            ::close(fd_);
            throw std::system_error(error, std::generic_category(), "claim Dreamcast trace selector lock");
        }
    }
    ~SelectorLease() { ::close(fd_); }
    SelectorLease(const SelectorLease&) = delete;
    SelectorLease& operator=(const SelectorLease&) = delete;
private:
    int fd_ = -1;
};

class Registers {
public:
    std::uint32_t read(std::uint32_t reg) {
        std::uint32_t result = 0;
        __sync_synchronize();
        const auto error = mmio_.Read32(DreamcastGdromHost::cpu_base + reg, &result);
        __sync_synchronize();
        if (!error.ok())
            throw std::runtime_error("GD-ROM register read failed");
        return result;
    }

    void write(std::uint32_t reg, std::uint32_t data) {
        __sync_synchronize();
        const auto error = mmio_.Write32(DreamcastGdromHost::cpu_base + reg, data);
        __sync_synchronize();
        if (!error.ok())
            throw std::runtime_error("GD-ROM register write failed");
    }

private:
    mister::native::LinuxMmio mmio_;
};
}

int main(int argc, char** argv) {
    const std::string_view option = argc == 2 ? argv[1] : "";
    const bool check_lock = option == "--check-lock";
    const bool check_aperture = option == "--check-aperture";
    const bool health = option == "--health";
    const bool first_failure = option == "--axi-first-failure";
    if (argc != 1 && !check_lock && !check_aperture && !health && !first_failure) {
        std::fputs("usage: gapc-hps [--check-lock | --check-aperture | --health | --axi-first-failure] "
                   "(default: 60 s capture)\n", stderr);
        return 2;
    }
    try {
        using Clock = std::chrono::steady_clock;
        using namespace std::chrono_literals;
        std::setvbuf(stdout, nullptr, _IOLBF, 0);
        std::signal(SIGINT, request_stop);
        std::signal(SIGTERM, request_stop);
        SelectorLease exclusive;
        if (check_lock) {
            std::puts("GPJ1 trace selector lock OK");
            return 0;
        }
        Registers io;
        if (io.read(DreamcastGdromHost::Id) != DreamcastGdromHost::id)
            throw std::runtime_error("the active FPGA does not expose the Dreamcast GD-ROM endpoint");
        gapc::verify_aperture(io);
        if (check_aperture) {
            std::puts("GPJ1 aperture OK");
            return 0;
        }
        if (first_failure) {
            auto failure=gapc::arm_axi_failure(io);
            const auto armed=failure;
            const auto deadline=Clock::now()+5s;
            while (!failure.valid() && !stop && Clock::now()<deadline) {
                std::this_thread::sleep_for(5ms);
                failure=gapc::read_axi_failure(io);
                if (failure.epoch!=armed.epoch || failure.arm!=armed.arm)
                    throw std::runtime_error("GPJ1 first AXI failure epoch or arm changed");
            }
            std::printf("axi_failure_valid=%u epoch=%u arm=%u", unsigned(failure.valid()),
                        unsigned(failure.epoch), unsigned(failure.arm));
            if (failure.valid()) {
                std::printf(" discard_ordinal=%u expected_tag=0x%x observed_tag=0x%x "
                            "expected_direction=%s observed_direction=%s adapter_phase=%u adapter_state=%u "
                            "cpu_edge=%s on_done=%u cpu_sq=%u reasons=0x%02x adapter_faults=0x%02x",
                            unsigned(failure.ordinal), failure.expected_tag(), failure.observed_tag(),
                            failure.expected_direction(), failure.observed_direction(), failure.adapter_phase(),
                            failure.adapter_state(), failure.shared_edge() ? "shared" : "intervening",
                            unsigned(failure.at_done()), unsigned(failure.cpu_sq()), failure.reasons(),
                            failure.adapter_faults());
            }
            std::putchar('\n');
            return failure.valid() ? 0 : 1;
        }
        if (!health) {
            std::printf("unix_ns,mailbox_epoch,ordinal,done_request,next_request,holly_ticks,sequence,lease,dropped");
            for (const char* group : {"owner_cpu_slots", "exclusive_cpu", "events"})
                for (unsigned i = 0; i < 8; ++i)
                    std::printf(",%s_%u", group, i);
            std::printf(",wram_sq_admit_cpu_slots,wram_sq_ack_cpu_slots");
            for (unsigned band : gapc::band_starts)
                for (const char* name : gapc::joined_names)
                    std::printf(",b%u_%s", band, name);
            for (unsigned band : gapc::band_starts)
                for (const char* name : gapc::sh4_detail_names)
                    std::printf(",sh4_b%u_%s", band, name);
            for (unsigned band : gapc::band_starts)
                for (const char* name : gapc::data_wait_names)
                    std::printf(",sh4_b%u_%s", band, name);
            for (unsigned band : gapc::band_starts)
                for (const char* name : gapc::activity_names)
                    std::printf(",sh4_b%u_%s", band, name);
            for (unsigned band : gapc::band_starts)
                for (const char* name : gapc::routine_names)
                    std::printf(",sh4_b%u_%s", band, name);
            for (const char* name : gapc::timing_names)
                std::printf(",%s", name);
            std::putchar('\n');
        }
        auto drops = [&] {
            // No outstanding pin here. b2 releases a pin only if one is held.
            io.write(0x2c, 0x474350b2);
            return io.read(0x30);
        };
        const auto initial_drops = health ? drops() : 0u;
        const auto initial_discards = health ? gapc::read_discard_counters(io) : gapc::DiscardCounters{};
        std::uint32_t running=0, cursor_reject=0, accepted=0;
        gapc::ReadMisses misses;
        gapc::LeaseCursor cursor;
        const auto end = Clock::now() + (health ? 5s : 60s);
        while (!stop && Clock::now() < end) {
            const auto before = io.read(DreamcastGdromHost::Status);
            if (before & 1) {
                ++running;
                if (auto result = gapc::poll_once(io, misses)) {
                    const auto after = io.read(DreamcastGdromHost::Status);
                    const auto& r = *result;
                    if (!cursor.accept(before, after, r)) {
                        ++cursor_reject;
                    } else {
                        ++accepted;
                        if (!health) {
                            const auto now = std::chrono::system_clock::now().time_since_epoch();
                            std::printf("%lld,%u,%u,%u,%u,%u,%u,%u,%u",
                                        static_cast<long long>(std::chrono::duration_cast<std::chrono::nanoseconds>(now).count()),
                                        before >> 16, r.ordinal, r.done_request, r.done_request+1u,
                                        r.holly_ticks, r.sequence, r.lease, r.dropped);
                            for (const auto& words : {r.owner_cpu_slots, r.exclusive_cpu, r.events})
                                for (auto n : words) std::printf(",%u", n);
                            for (auto n : r.overlaps_cpu_slots) std::printf(",%u", n);
                            for (const auto& band : r.joined_cpu)
                                for (auto n : band) std::printf(",%u", n);
                            for (const auto& band : r.sh4_detail_cpu)
                                for (auto n : band) std::printf(",%u", n);
                            for (const auto& band : r.data_wait_cpu)
                                for (auto n : band) std::printf(",%u", n);
                            for (const auto& band : r.activity)
                                for (auto n : band) std::printf(",%u", n);
                            for (const auto& band : r.routines)
                                for (auto n : band) std::printf(",%u", n);
                            for (auto n : r.timing) std::printf(",%u", n);
                            std::putchar('\n');
                        }
                    }
                }
            }
            // No retry loop while pinned and no catch-up polling bursts.
            std::this_thread::sleep_for(5ms);
        }
        if (health) {
            const auto final_drops = drops();
            const auto final_discards = gapc::read_discard_counters(io);
            const auto delta = gapc::discard_delta(initial_discards, final_discards);
            std::printf("running_polls=%u no_publication=%u lost_pin=%u cursor_reject=%u "
                        "accepted=%u transport_drops_before=%u transport_drops_after=%u\n",
                        running, misses.no_publication, misses.lost_pin, cursor_reject, accepted, initial_drops, final_drops);
            std::printf("discard_epoch_before=%u discard_epoch_after=%u discard_delta_valid=%u",
                        unsigned(initial_discards.epoch), unsigned(final_discards.epoch), unsigned(bool(delta)));
            for (unsigned i = 0; i < gapc::discard_names.size(); ++i) {
                const char* name = gapc::discard_names[i];
                std::printf(" %s_before=%u %s_after=%u", name, initial_discards.totals[i], name, final_discards.totals[i]);
                if (delta) std::printf(" %s_delta=%u", name, (*delta)[i]);
            }
            std::putchar('\n');
            return accepted == 0 || !delta ? 1 : 0;
        }
    } catch (const std::exception& e) {
        std::fprintf(stderr, "gapc-hps: %s\n", e.what());
        return 1;
    }
}
