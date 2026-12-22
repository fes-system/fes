// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_disc_ring against the runtime's own CD service (libmister-runtime's
// AtapiCdWindowService and AtapiCdDevice, linked in) over a window held in
// memory, with made-up Mode 2 discs. A drive like cdi_drive asks for a frame
// each frame time and takes its bytes as they come.
//
// Checked, with the memory at once, far, and far with jitter and the
// service's polls late:
//   - each disc's length and lead-out time, with the insert's refused first
//     command asked again;
//   - every byte of every frame asked for, in runs and after seeks, and of a
//     second disc after a change; an eject takes the disc away;
//   - with the service stalling for 2.5 frame times now and then, every
//     byte still exact (frames late, as a real drive's would be);
//   - with every command answered up to eight frame times late, as a kit
//     reading from storage may, no frame within a run is late, runs and
//     short seeks back and forward alike;
//   - a frame within a run is never late for the next frame time, and starts
//     within a few memory reads of its ask (the next run is asked for
//     ahead); a frame after a seek is in within two;
//   - a command the service loses (it starts again) is asked again and the
//     run goes on;
//   - held (no grant) from reset or part-way through a frame, nothing is
//     asked of memory and the drive still gets every frame it asks for, the
//     one part-way through exact;
//   - with no service, or no disc, nothing is asked; an eject or a change
//     to a shorter disc with frames wanted leaves the drive waiting for none;
//   - a frame the service refuses is given as zeros, and only that frame:
//     a run it refuses is asked for again a frame at a time.
#include "Vcdi_disc_ring.h"
#include "native/atapi_cd.hpp"
#include "native/generated/fes_pc386_atapi_cd.hpp"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <memory>
#include <random>
#include <string>
#include <vector>

double sc_time_stamp() { return 0; }

namespace {
using namespace mister::native;
using namespace mister::native::generated;

constexpr uint32_t BASE = 0x30000000u;      // the control page, as the bench's -GBASE
constexpr size_t REGION = 0x00500000u;
constexpr int FRAME = 100000;                 // a frame time, in clocks
constexpr int SECTOR = 2352;

int failures = 0;
void check(bool ok, const std::string &what) {
    std::printf("%s %s\n", ok ? "PASS" : "FAIL", what.c_str());
    if (!ok) ++failures;
}

uint8_t byte_of(uint32_t disc, uint32_t lba, uint32_t i) {
    if (i < 12) return (i == 0 || i == 11) ? 0x00 : 0xff;
    uint32_t h = disc * 0x9e3779b9u ^ lba * 0x85ebca6bu ^ i * 0xc2b2ae35u;
    h ^= h >> 15;
    h *= 0x2c1b3c6du;
    h ^= h >> 12;
    return uint8_t(h);
}

// A disc whose image holds only its first `readable` frames: the service
// refuses a read of any after.
std::unique_ptr<AtapiCdDisc> make_disc(uint32_t disc, uint32_t frames, uint32_t readable) {
    std::vector<uint8_t> data(size_t(readable) * SECTOR);
    for (uint32_t lba = 0; lba < readable; ++lba)
        for (uint32_t i = 0; i < SECTOR; ++i) data[size_t(lba) * SECTOR + i] = byte_of(disc, lba, i);
    AtapiCdTrack t;
    t.number = 1;
    t.control = 0x14;
    t.sector_size = SECTOR;
    t.user_offset = 24;
    t.start_lba = 0;
    t.end_lba = frames;
    std::vector<std::vector<uint8_t>> files;
    files.push_back(std::move(data));
    return AtapiCdDisc::FromMemoryFiles(std::move(files), {t}, frames);
}

uint32_t bcd(uint32_t v) { return (v / 10) << 4 | (v % 10); }
uint32_t leadout(uint32_t frames) {
    uint32_t t = frames + 150;
    return bcd(t / 4500) << 16 | bcd(t / 75 % 60) << 8 | bcd(t % 75);
}

struct Mode {
    const char *name;
    int latency_min, latency_max;  // memory, clocks
    int refuse;                    // waitrequest, percent of clocks
    int poll_min, poll_max;        // the service's polls, clocks apart
    int hiccup;                    // one poll in 50 this late
    bool stalls;                   // the hiccups are longer than a frame time: frames may be late
};

struct Bench {
    Mode m;
    std::mt19937 rng{7};
    Vcdi_disc_ring top;
    std::vector<uint8_t> region = std::vector<uint8_t>(REGION, 0);
    AtapiCdWindowService svc;
    uint64_t clock = 0, next_poll = 0;
    bool reading = false;
    uint64_t due = 0;
    uint32_t read_word = 0;
    // the drive
    bool busy = false;
    uint32_t frame = 0, got = 0, want_disc = 1, zero_from = ~0u;
    bool serving = false;                // the service has started (its page is set up)
    bool restart_armed = false;          // the service starts again (its control page cleared) on the next request
    uint64_t asked_at = 0;
    bool bad = false;
    std::vector<uint64_t> took;          // clocks from ask to the last byte
    uint64_t first_byte = 0;             // clocks from ask to the first
    int zeros_seen = 0;

    uint64_t command_late = 0;           // clocks before the service sees a command
    uint64_t asks = 0;                   // commands written (the request word)
    uint64_t held_accesses = 0;          // accesses presented while hold is high
    bool was_held = false;
    bool any_bytes = false;              // a frame's bytes are not checked
    explicit Bench(const Mode &mode) : m(mode) {}
    int pick(int lo, int hi) { return lo + int(rng() % uint32_t(hi - lo + 1)); }
    uint64_t load(uint32_t word) {
        uint64_t v = 0;
        uint32_t off = word * 8 - BASE;
        if (off + 8 <= REGION) std::memcpy(&v, &region[off], 8);
        return v;
    }
    void store(uint32_t word, uint64_t v) {
        uint32_t off = word * 8 - BASE;
        if (off + 8 <= REGION) std::memcpy(&region[off], &v, 8);
    }
    void tick(bool ask = false, uint32_t ask_frame = 0) {
        top.media_req = ask;
        top.media_frame = ask_frame;
        top.mem_waitrequest = m.refuse && pick(0, 99) < m.refuse;
        if (top.hold) reading = false;   // the port, in reset, drains and never answers
        top.mem_readdatavalid = reading && clock == due;
        top.mem_readdata = top.mem_readdatavalid ? load(read_word) : 0;
        if (top.mem_readdatavalid) reading = false;
        top.clk = 0;
        top.eval();
        // An access on the bus as hold rises is the port's to drop; any
        // presented after a whole clock of hold is the client's fault.
        if (top.hold && was_held && (top.mem_read || top.mem_write)) ++held_accesses;
        was_held = top.hold;
        if (!top.mem_waitrequest && top.mem_read) {
            reading = true;
            read_word = top.mem_address;
            due = clock + uint64_t(pick(m.latency_min, m.latency_max));
        }
        if (!top.mem_waitrequest && top.mem_write) {
            store(top.mem_address, top.mem_writedata);
            if (top.mem_address == (BASE + FesPc386AtapiCdRequestOffset) / 8) {
                ++asks;
                if (command_late) next_poll = clock + command_late;
            }
            if (restart_armed && top.mem_address == (BASE + FesPc386AtapiCdRequestOffset) / 8) {
                svc.Init(region.data(), REGION);
                restart_armed = false;
            }
        }
        if (top.media_valid && busy) {
            if (got == 0) first_byte = clock - asked_at;
            if (!any_bytes && top.media_data != (frame >= zero_from ? 0 : byte_of(want_disc, frame, got))) bad = true;
            if (++got == SECTOR) {
                busy = false;
                took.push_back(clock - asked_at);
            }
        }
        top.clk = 1;
        top.eval();
        ++clock;
        if (clock >= next_poll && serving) {
            svc.Poll(region.data(), REGION);
            int gap = pick(m.poll_min, m.poll_max);
            if (m.hiccup && pick(0, 49) == 0) gap = m.hiccup;
            next_poll = clock + uint64_t(gap);
        }
    }
    bool wait_present(bool present, uint64_t limit) {
        for (uint64_t i = 0; i < limit; ++i) {
            if (bool(top.disc_present) == present) return true;
            tick();
        }
        return false;
    }
    // Plays n frames from `from`, one each frame time as cdi_drive does: a
    // frame still coming at a frame time holds the next one back.
    // Returns the frames late (in later than the next frame time).
    uint64_t slowest_start = 0;          // the latest first byte of a frame within a run
    int play(uint32_t from, uint32_t n, int &first_late) {
        int late = 0;
        first_late = 0;
        for (uint32_t i = 0; i < n; ++i) {
            busy = true;
            got = 0;
            frame = from + i;
            asked_at = clock;
            tick(true, frame);
            int frames = 1;
            for (int t = 1; busy; ++t) {
                tick();
                if (t == FRAME * frames) ++frames;
                if (frames > 50) return -1;
            }
            if (i != 0 && first_byte > slowest_start) slowest_start = first_byte;
            while (clock - asked_at < uint64_t(FRAME) * uint64_t(frames)) tick();
            if (frames > 1) {
                if (i == 0) first_late = frames - 1;
                else late += frames - 1;
            }
        }
        return late;
    }
};

void run(const Mode &m) {
    std::string at = std::string(" (") + m.name + ")";
    Bench b(m);
    b.top.reset = 1;
    b.top.hold = 1;
    for (int i = 0; i < 20; ++i) b.tick();
    b.top.reset = 0;
    // Held from reset, as before the window is granted: nothing asked.
    for (int i = 0; i < 200000; ++i) b.tick();
    check(b.held_accesses == 0 && !b.top.disc_present, "held from reset: no access" + at);
    b.top.hold = 0;
    // No service yet (the window holding stale data: a present bit, no
    // magic), then one with an empty drive: no disc, and nothing asked of it.
    {
        uint64_t stale = uint64_t(0x0003) << 32 | 0x12345678u;
        std::memcpy(&b.region[FesPc386AtapiCdHostStatusOffset], &stale, 8);
    }
    for (int i = 0; i < 300000; ++i) b.tick();
    check(!b.top.disc_present && b.asks == 0, "with no service, no disc and nothing asked" + at);
    b.svc.Init(b.region.data(), REGION);
    b.serving = true;
    for (int i = 0; i < 300000; ++i) b.tick();
    check(!b.top.disc_present && b.asks == 0, "with the drive empty, no disc and nothing asked" + at);
    b.svc.device().InsertDisc(make_disc(1, 3000, 3000));
    check(b.wait_present(true, 2000000), "a disc put in is found" + at);
    check(b.top.disc_frames == 3000 && b.top.disc_leadout == leadout(3000),
          "its length (3000 frames) and lead-out time (00:42:00)" + at);

    // Runs and seeks: a run across chunk boundaries, then seeks.
    struct Run { uint32_t from, n; } runs[] = {
        {100, 400}, {2900, 100}, {0, 3}, {1500, 160}, {1499, 2}, {77, 1}, {2950, 50}, {600, 230}};
    int late = 0, worst_first = 0;
    bool gave_up = false;
    for (const Run &r : runs) {
        int first = 0;
        int l = b.play(r.from, r.n, first);
        if (l < 0) gave_up = true;
        else late += l;
        if (first > worst_first) worst_first = first;
        for (int i = 0; i < 3 * FRAME; ++i) b.tick();
    }
    check(!gave_up && !b.bad, "every byte of 946 frames in runs and after seeks" + at);
    if (m.stalls) std::printf("     frames within runs late for the next frame time: %d%s\n", late, at.c_str());
    else check(late == 0, "no frame within a run late for the next frame time (" + std::to_string(late) + ")" + at);
    // Asked ahead, a run's frames are in the ring before the drive wants them:
    // the first byte is a few memory reads away (status, produced, a word).
    int start_bound = 8 * (m.latency_max + 4) * (m.refuse ? 2 : 1);
    if (!m.stalls) check(b.slowest_start <= uint64_t(start_bound), "a frame within a run starts within " + std::to_string(start_bound) +
          " clocks of its ask (" + std::to_string(b.slowest_start) + ")" + at);
    if (!m.stalls) check(worst_first <= 2, "the first after a seek within two frame times (" + std::to_string(worst_first) + ")" + at);

    // The service starts again just as a seek's command is asked, losing it:
    // it is asked again after RETRY_CLOCKS (ten frame times here).
    // With the service stalling, frames of the run may be late (as above).
    b.restart_armed = true;
    int first_restart = 0;
    int l_restart = b.play(1000, 150, first_restart);
    check(!b.restart_armed && (m.stalls ? l_restart >= 0 : l_restart == 0) && first_restart >= 9 && first_restart <= 12 && !b.bad,
          "the service starting again as a seek is asked: every byte, the frame in after about ten frame times (" +
          std::to_string(first_restart) + ", late " + std::to_string(l_restart) + ")" + at);

    // A disc change: the new disc's length, then its bytes.
    b.svc.device().InsertDisc(make_disc(2, 1234, 1200));
    check(b.wait_present(false, 2000000), "a change takes the disc away while it is looked at" + at);
    check(b.wait_present(true, 2000000) && b.top.disc_frames == 1234 && b.top.disc_leadout == leadout(1234),
          "then gives the new disc's length and lead-out" + at);
    b.want_disc = 2;
    int first = 0;
    int l = b.play(1100, 100, first);
    check((l == 0 || (m.stalls && l > 0)) && !b.bad, "every byte of the new disc's frames 1100-1199" +
          std::string(m.stalls ? "" : ", none late") + at);
    // Its image ends at 1200: the run from 1175 is refused, so it is asked a
    // frame at a time; 1175-1199 still come, 1200-1233 come as zeros.
    b.zero_from = 1200;
    l = b.play(1175, 59, first);
    check(l >= 0 && !b.bad && b.top.errors == 34,
          "an image short of its disc: frames before the end exact, the 34 after it zeros (" +
          std::to_string(b.top.errors) + ")" + at);

    b.svc.device().EjectDisc();
    check(b.wait_present(false, 2000000), "an eject takes the disc away" + at);
    uint64_t asked = b.asks;
    for (int i = 0; i < 300000; ++i) b.tick();
    check(b.asks == asked, "and nothing is asked of the empty drive" + at);

    // The disc taken away or changed with a frame wanted: the drive is not
    // left waiting (the frame comes, as zeros if it must).
    b.svc.device().InsertDisc(make_disc(3, 2000, 2000));
    b.want_disc = 3;
    b.zero_from = ~0u;
    check(b.wait_present(true, 2000000), "a third disc is found" + at);
    b.any_bytes = true;
    b.busy = true; b.got = 0; b.frame = 1500; b.asked_at = b.clock;
    b.tick(true, 1500);
    b.svc.device().EjectDisc();
    for (int i = 0; i < 20 * FRAME && b.busy; ++i) b.tick();
    check(!b.busy, "an eject just as a frame is asked: the frame still comes" + at);
    b.svc.device().InsertDisc(make_disc(4, 2000, 2000));
    check(b.wait_present(true, 2000000), "a fourth disc is found" + at);
    int f4 = 0;
    b.play(1900, 10, f4);
    b.svc.device().InsertDisc(make_disc(5, 500, 500));
    l = b.play(1910, 30, f4);
    check(l >= 0, "a change to a shorter disc mid-run: the drive is given every frame it asks for" + at);
    b.any_bytes = false;

    // Hold (no grant) part-way through a frame, and a frame wanted under it:
    // both come (the rest as zeros), nothing is asked of memory, the disc is
    // gone; when hold falls the disc is back and its bytes exact.
    b.want_disc = 5;
    b.zero_from = ~0u;
    b.wait_present(true, 2000000);
    int f5 = 0;
    check(b.play(100, 5, f5) >= 0 && !b.bad, "disc five plays" + at);
    uint16_t before = b.top.errors;
    b.busy = true; b.got = 0; b.frame = 105; b.asked_at = b.clock;
    b.tick(true, 105);
    for (int i = 0; i < 20 * FRAME && b.got < 1000; ++i) b.tick();
    b.top.hold = 1;
    for (int i = 0; i < 20000 && b.busy; ++i) b.tick();
    check(!b.busy && !b.bad && !b.top.disc_present, "hold part-way through a frame: the frame still comes, exact, and the disc goes" + at);
    b.zero_from = 0;
    b.busy = true; b.got = 0; b.frame = 106; b.asked_at = b.clock;
    b.tick(true, 106);
    for (int i = 0; i < 20000 && b.busy; ++i) b.tick();
    check(!b.busy, "a frame wanted under hold still comes" + at);
    for (int i = 0; i < 300000; ++i) b.tick();
    check(b.held_accesses == 0 && !b.top.active && !b.top.disc_present,
          "under hold nothing is asked of memory (" + std::to_string(b.held_accesses) + ")" + at);
    check(uint16_t(b.top.errors - before) == 1 && !b.bad, "the frame wanted under hold given as zeros and counted" + at);
    b.zero_from = ~0u;
    b.top.hold = 0;
    uint64_t released = b.clock;
    bool back = b.wait_present(true, 2000000);
    uint64_t took_back = b.clock - released;
    check(back && took_back < 40000 && b.top.disc_frames == 500,
          "when hold falls the disc is back at once (" + std::to_string(took_back) + " clocks)" + at);
    check(b.play(200, 20, f5) >= 0 && !b.bad, "and its bytes exact" + at);
}

// Every command answered late: storage on a kit is not read in a frame time.
void slow_service(int frames_late) {
    const std::string at = " (commands answered " + std::to_string(frames_late) + " frame times late)";
    Bench b({"slow", 25, 25, 0, 3750, 3750, 0, false});
    b.top.reset = 1;
    b.top.hold = 0;
    for (int i = 0; i < 20; ++i) b.tick();
    b.top.reset = 0;
    b.svc.Init(b.region.data(), REGION);
    b.serving = true;
    b.svc.device().InsertDisc(make_disc(1, 3000, 3000));
    b.command_late = uint64_t(frames_late) * FRAME;
    check(b.wait_present(true, 4000000), "a disc put in is found" + at);
    struct Run { uint32_t from, n; } runs[] = {{100, 400}, {490, 100}, {600, 80}, {2900, 100}, {0, 160}};
    int late = 0;
    bool gave_up = false;
    for (const Run &r : runs) {
        int first = 0;
        const int l = b.play(r.from, r.n, first);
        if (l < 0) gave_up = true;
        else late += l;
    }
    check(!gave_up && !b.bad, "every byte of 840 frames" + at);
    check(late == 0, "no frame within a run late (" + std::to_string(late) + ")" + at);
}
}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    const Mode modes[] = {
        {"at once", 1, 1, 0, 1, 1, 0, false},
        {"far", 25, 25, 0, 3750, 3750, 0, false},
        {"far, jittery, polls late", 5, 60, 30, 1, 3750, 37500, false},
        {"the service stalling for frame times", 5, 60, 30, 1, 3750, 250000, true},
    };
    for (const Mode &m : modes) run(m);
    slow_service(1);
    slow_service(3);
    slow_service(8);
    std::printf("%s\n", failures ? "disc ring: FAIL" : "disc ring: PASS");
    return failures ? 1 : 0;
}
