// SPDX-License-Identifier: MIT
// Directed checks of the host's keys (docs/pc386-machine-design.md, "Keyboard
// model") in the 8042, pc386_kbc: the bench is the host of fes.keyboard.events
// (key_events_host.h) on one side and the guest at ports 60h and 64h on the
// other, with XLAT off so the guest reads set 2. The microsecond enable is
// every 10 clocks, and the host takes a step every 50.
//
// Every usage's make and break is compared with hid_set2_reference.h, which
// hid_set2_reference.py derives from Linux's HID and AT keyboard tables, not
// from the RTL's.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vpc386_kbc.h"
#include "hid_set2_reference.h"
#include "key_events_host.h"
#include "verilated.h"

#include <cmath>
#include <cstdint>
#include <cstdio>
#include <initializer_list>
#include <string>
#include <vector>

namespace {

constexpr unsigned US = 10;         // clocks per microsecond enable
constexpr unsigned HOST_STEP = 50;  // clocks between the host's steps
constexpr uint8_t LSHIFT = 0xe1, RSHIFT = 0xe5;
constexpr uint8_t A = 0x04, B = 0x05, C = 0x06, UP = 0x52, PRINT_SCREEN = 0x46, PAUSE = 0x48;
constexpr uint8_t ACK = 0xfa;

int failures = 0;

void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str());
        ++failures;
    }
}

using Bytes = std::vector<uint8_t>;

std::string hex(const Bytes &bytes) {
    std::string text;
    char byte[4];
    for (uint8_t value : bytes) {
        std::snprintf(byte, sizeof byte, "%02x", value);
        text += (text.empty() ? "" : " ") + std::string(byte);
    }
    return text.empty() ? "-" : text;
}

struct Byte {
    uint64_t cycle;
    uint8_t value;
};

struct Bench {
    Vpc386_kbc top;
    KeyEventsHost host;
    uint64_t cycles = 0;
    bool host_on = true;  // the host takes its steps
    bool reading = true;  // the guest reads port 60h as soon as a byte is there
    std::vector<Byte> bytes;

    Bench() {
        top.reset = 1;
        for (int n = 0; n < 4; ++n) tick();
        top.reset = 0;
        out(true, 0x60);
        out(false, 0x23);  // both interrupts, aux disabled, no XLAT
    }
    void tick() {
        top.clk = 1; top.eval();
        top.clk = 0; top.eval();
        ++cycles;
    }
    uint16_t status() {
        return uint16_t((top.key_event_status & 0x3f) | ((top.key_event_status >> 6) & 0x3f) << 8);
    }
    // KeyboardEvent: taken in one clock, answered from the next.
    uint16_t send(uint8_t code, bool press) {
        top.key_event_valid = 1;
        top.key_event_code = code;
        top.key_event_press = press;
        top.eval();
        const bool accepted = top.key_event_accept;
        tick();
        top.key_event_valid = 0;
        top.eval();
        return uint16_t((accepted ? KeyEventsHost::ACCEPTED : 0) |
                        (top.key_event_queued ? KeyEventsHost::QUEUED : 0) | status());
    }
    void clock() {
        if (host_on && cycles % HOST_STEP == 0)
            host.step([&](uint8_t code, bool press) { return send(code, press); }, [&] { return status(); });
        top.a2 = 1;
        top.eval();
        if (reading && (top.rdata & 1)) {
            top.a2 = 0; top.access = 1; top.write = 0;
            top.eval();
            bytes.push_back({cycles, top.rdata});
        }
        tick();
        top.access = 0;
    }
    void out(bool command, uint8_t value) {
        top.a2 = command; top.access = 1; top.write = 1; top.wdata = value;
        tick();
        top.access = 0; top.write = 0;
        tick();
    }
    void run_us(uint64_t us) { for (uint64_t n = 0; n < us * US; ++n) clock(); }
    void key(uint8_t usage, bool down) { host.desired[usage] = down; }
    void keys(std::initializer_list<uint8_t> usages, bool down) { for (uint8_t usage : usages) key(usage, down); }
    Bytes since(size_t from) const {
        Bytes result;
        for (size_t n = from; n < bytes.size(); ++n) result.push_back(bytes[n].value);
        return result;
    }
    // The bytes read from now until `us` later.
    Bytes collect(uint64_t us) {
        size_t from = bytes.size();
        run_us(us);
        return since(from);
    }
    // The bytes read from now until the host has settled and none has come
    // for 1.5 ms.
    Bytes drain() {
        size_t from = bytes.size();
        uint64_t last = cycles;
        while (cycles - last < 1500 * US || !host.settled()) {
            size_t count = bytes.size();
            clock();
            if (bytes.size() != count) last = cycles;
            if (cycles - last > 2000000) break;  // a host that never settles
        }
        return since(from);
    }
    // A byte to the keyboard, and what the guest reads in the next 3 ms.
    Bytes command(uint8_t value) {
        size_t from = bytes.size();
        out(false, value);
        run_us(3000);
        return since(from);
    }
    // A byte to the keyboard, and what the guest reads until all is quiet.
    Bytes command_drain(uint8_t value) {
        size_t from = bytes.size();
        out(false, value);
        drain();
        return since(from);
    }
    void release_all() {
        for (bool &down : host.desired) down = false;
        drain();
    }
};

Bytes make_bytes(const Set2Reference &key) { return {key.make, key.make + key.make_length}; }
Bytes break_bytes(const Set2Reference &key) { return {key.release, key.release + key.break_length}; }
const Set2Reference *reference(uint8_t usage) {
    for (const Set2Reference &key : SET2_REFERENCE)
        if (key.usage == usage) return &key;
    return nullptr;
}
Bytes repeated(const Bytes &unit, unsigned count) {
    Bytes result;
    for (unsigned n = 0; n < count; ++n) result.insert(result.end(), unit.begin(), unit.end());
    return result;
}

void table(Bench &b) {
    unsigned mapped = 0, unmapped = 0, wrong = 0;
    std::string detail;
    std::vector<uint8_t> usages;
    for (unsigned usage = 4; usage < 0x80; ++usage) usages.push_back(uint8_t(usage));
    for (unsigned usage = 0xe0; usage < 0xe8; ++usage) usages.push_back(uint8_t(usage));
    for (uint8_t usage : usages) {
        b.key(usage, true);
        Bytes made = b.drain();
        b.key(usage, false);
        Bytes broke = b.drain();
        const Set2Reference *expected = reference(usage);
        Bytes want_make = expected ? make_bytes(*expected) : Bytes{};
        Bytes want_break = expected ? break_bytes(*expected) : Bytes{};
        (expected ? mapped : unmapped) += 1;
        if (made != want_make || broke != want_break) {
            if (++wrong <= 4) {
                char head[8];
                std::snprintf(head, sizeof head, "%02x:", usage);
                detail += std::string(head) + " " + hex(made) + " / " + hex(broke) + "; ";
            }
        }
    }
    check("every usage's make and break matches the Linux-derived reference (" + std::to_string(mapped) +
              " mapped, " + std::to_string(unmapped) + " ignored)",
          wrong == 0 && mapped == sizeof SET2_REFERENCE / sizeof SET2_REFERENCE[0], detail);

    b.key(UP, true);
    Bytes up_make = b.drain();
    b.key(UP, false);
    Bytes up_break = b.drain();
    check("an E0 key: Up is E0 75, its break E0 F0 75",
          up_make == Bytes{0xe0, 0x75} && up_break == Bytes{0xe0, 0xf0, 0x75}, hex(up_make) + " / " + hex(up_break));
    b.key(PRINT_SCREEN, true);
    Bytes print_make = b.drain();
    b.key(PRINT_SCREEN, false);
    Bytes print_break = b.drain();
    check("Print Screen is E0 12 E0 7C, its break E0 F0 7C E0 F0 12",
          print_make == Bytes{0xe0, 0x12, 0xe0, 0x7c} && print_break == Bytes{0xe0, 0xf0, 0x7c, 0xe0, 0xf0, 0x12},
          hex(print_make) + " / " + hex(print_break));
    b.key(PAUSE, true);
    Bytes pause_make = b.drain();
    b.key(PAUSE, false);
    Bytes pause_break = b.drain();
    check("Pause is E1 14 77 E1 F0 14 F0 77 and sends nothing at its release",
          pause_make == Bytes{0xe1, 0x14, 0x77, 0xe1, 0xf0, 0x14, 0xf0, 0x77} && pause_break.empty(),
          hex(pause_make) + " / " + hex(pause_break));
}

// The status word of each kind of event, with the host model off.
void status_word(Bench &b) {
    b.host_on = false;
    const uint16_t before = b.status();
    const uint16_t press = b.send(A, true);
    b.run_us(1500);
    const uint16_t pressed = b.status();
    const uint16_t release = b.send(A, false);
    b.run_us(2500);
    const uint16_t released = b.status();
    check("a key with a code is accepted and queued, and counted delivered once the guest has its last byte",
          (press & 0xc000) == 0xc000 && (press & 0x3f3f) == before && pressed == ((before + 1) & 0x3f) &&
              (release & 0xc000) == 0xc000 && released == ((before + 2) & 0x3f),
          hex({uint8_t(press >> 8), uint8_t(press), uint8_t(pressed), uint8_t(release >> 8), uint8_t(released)}));
    const uint16_t unmapped = b.send(0x74, true);
    b.run_us(10);
    const uint16_t unmapped_up = b.send(0x74, false);
    b.run_us(10);
    const uint16_t pause = b.send(PAUSE, true);
    b.run_us(12000);
    const uint16_t pause_up = b.send(PAUSE, false);
    b.run_us(100);
    check("a key with no code, and Pause's release, are accepted but not queued or counted",
          (unmapped & 0xc000) == 0x8000 && (unmapped_up & 0xc000) == 0x8000 && (pause & 0xc000) == 0xc000 &&
              (pause_up & 0xc000) == 0x8000 && b.status() == ((before + 3) & 0x3f),
          hex({uint8_t(unmapped >> 8), uint8_t(pause >> 8), uint8_t(pause_up >> 8), uint8_t(b.status())}));
    // Two events in consecutive clocks: the second meets the first's lookup.
    const uint16_t first = b.send(B, true), second = b.send(C, true);
    b.run_us(3000);
    const uint16_t third = b.send(C, true);
    b.run_us(3000);
    check("an event is refused while the one before it is still being looked up", (first & 0x8000) && !(second & 0x8000) &&
              (third & 0x8000), hex({uint8_t(first >> 8), uint8_t(second >> 8), uint8_t(third >> 8)}));
    b.send(B, false);
    b.run_us(100);
    b.send(C, false);
    b.run_us(6000);
    b.host.counts(b.status());
    b.host_on = true;
    b.bytes.clear();
}

void ordering(Bench &b) {
    size_t from = b.bytes.size();
    b.key(A, true);
    b.run_us(20);
    b.key(A, false);
    b.drain();
    Bytes tap = b.since(from);
    check("a press and its release 20 us later are both sent", tap == Bytes{0x1c, 0xf0, 0x1c}, hex(tap));
    from = b.bytes.size();
    b.key(B, true);
    b.run_us(100);
    b.key(A, true);
    b.drain();
    Bytes order = b.since(from);
    check("keys pressed one after the other arrive in that order, whatever their codes",
          order == Bytes{0x32, 0x1c}, hex(order));
    b.release_all();

    // A difference of several keys, built up while the keyboard accepts none.
    b.command(0xf5);
    b.keys({A, LSHIFT}, true);
    b.run_us(2000);
    const uint64_t refused = b.host.refused;
    Bytes both = b.command_drain(0xf4);
    check("events are refused while scanning is disabled, and sent when it is enabled, modifiers pressed first",
          refused > 0 && both == Bytes{ACK, 0x12, 0x1c}, std::to_string(refused) + " refused, " + hex(both));
    b.command(0xf5);
    b.keys({A, LSHIFT}, false);
    b.keys({B, RSHIFT}, true);
    b.run_us(2000);
    Bytes swap = b.command_drain(0xf4);
    check("a difference is sent releases first, other keys' before modifiers': Shift+A to right Shift+B",
          swap == Bytes{ACK, 0xf0, 0x1c, 0xf0, 0x12, 0x59, 0x32}, hex(swap));
    b.release_all();
}

// The time from the make to the first repeat and between repeats.
void typematic_timing(Bench &b, uint8_t byte, double delay_us, double period_us, const std::string &name) {
    b.command(0xf3);
    b.command(byte);
    size_t from = b.bytes.size();
    b.key(A, true);
    b.run_us(uint64_t(delay_us + 6.5 * period_us));  // the make and seven repeats
    b.key(A, false);
    b.drain();
    std::vector<Byte> makes;
    for (size_t n = from; n < b.bytes.size() && b.bytes[n].value == 0x1c; ++n) makes.push_back(b.bytes[n]);
    bool ok = makes.size() == 8;
    std::string detail = std::to_string(makes.size()) + " makes;";
    for (size_t n = 1; n < makes.size(); ++n) {
        const double gap = double(makes[n].cycle - makes[n - 1].cycle) / US, want = n == 1 ? delay_us : period_us;
        if (std::fabs(gap - want) > 20) ok = false;
        detail += " " + std::to_string(long(gap));
    }
    check(name, ok, detail);
}

void typematic(Bench &b) {
    typematic_timing(b, 0x2b, 500000, 11.0 * 100000 / 12, "the default 2Bh repeats after 500 ms every 91.67 ms");
    typematic_timing(b, 0x00, 250000, 100000.0 / 3, "F3 00h repeats after 250 ms every 33.33 ms");
    typematic_timing(b, 0x7f, 1000000, 500000, "F3 7Fh repeats after 1 s every 500 ms");
    typematic_timing(b, 0x34, 500000, 12.0 * 4 * 100000 / 24, "F3 34h repeats after 500 ms every 200 ms");
    b.command(0xf3);
    b.command(0x00);
    const uint64_t first = 250000 + 2 * 33334 + 10000;  // the make and three repeats

    b.key(UP, true);
    Bytes up = b.collect(first);
    check("an E0 key repeats its whole make", up == repeated({0xe0, 0x75}, 4), hex(up));
    b.release_all();
    b.key(PRINT_SCREEN, true);
    Bytes print = b.collect(first);
    check("Print Screen repeats its whole make", print == repeated({0xe0, 0x12, 0xe0, 0x7c}, 4), hex(print));
    b.release_all();
    b.key(PAUSE, true);
    Bytes pause = b.collect(first);
    check("Pause never repeats", pause.size() == 8, hex(pause));
    b.release_all();
    b.key(LSHIFT, true);
    Bytes shift = b.collect(first);
    check("a modifier never repeats", shift == Bytes{0x12}, hex(shift));
    b.release_all();

    b.key(A, true);
    b.collect(first);
    b.key(LSHIFT, true);
    Bytes with_shift = b.collect(100000);
    check("a modifier's press does not stop the repeat", with_shift == Bytes{0x12, 0x1c, 0x1c, 0x1c}, hex(with_shift));
    b.key(PAUSE, true);
    Bytes with_pause = b.collect(100000);
    b.key(PAUSE, false);
    check("Pause does not stop another key's repeat",
          with_pause.size() == 11 && Bytes(with_pause.begin() + 8, with_pause.end()) == Bytes{0x1c, 0x1c, 0x1c},
          hex(with_pause));
    b.key(B, true);
    Bytes replaced = b.collect(first);
    check("a new press stops the old key's repeat and repeats after its own delay",
          replaced == Bytes{0x32, 0x32, 0x32, 0x32}, hex(replaced));
    b.key(A, false);
    Bytes other = b.collect(100000);
    check("another key's release does not stop the repeat", other == Bytes{0xf0, 0x1c, 0x32, 0x32, 0x32}, hex(other));
    b.key(B, false);
    Bytes stopped = b.collect(400000);
    check("the repeating key's release stops it", stopped == Bytes{0xf0, 0x32}, hex(stopped));
    b.release_all();

    // A tap of another key takes the repeat with it, as a keyboard's does.
    b.key(A, true);
    b.collect(first);
    size_t from = b.bytes.size();
    b.key(B, true);
    b.run_us(20);
    b.key(B, false);
    b.run_us(400000);
    Bytes tapped = b.since(from);
    check("a tap of another key ends the repeat", tapped == Bytes{0x32, 0xf0, 0x32}, hex(tapped));
    b.release_all();

    for (uint8_t clear : {uint8_t(0xf6), uint8_t(0xff)}) {
        b.command(0xf3);
        b.command(0x00);
        b.key(A, true);
        b.collect(first);
        Bytes reply = b.command(clear);
        Bytes after = b.collect(700000);
        char name[80];
        std::snprintf(name, sizeof name, "the keyboard's %02X stops the repeat of a key still down", clear);
        check(name, !reply.empty() && reply[0] == ACK && (after.empty() || after == Bytes{0xaa}),
              hex(reply) + " / " + hex(after));
        b.release_all();
    }

    // The guest stops reading for 2.5 s of a held key: 27 repeats fall due,
    // and the keyboard takes what its FIFO holds and one more.
    b.command(0xf3);
    b.command(0x2b);
    b.key(A, true);
    b.collect(10000);
    b.reading = false;
    b.run_us(3000000);
    b.reading = true;
    Bytes backlog = b.collect(25000);
    Bytes cadence = b.collect(200000);
    check("repeats that fall due while the keyboard is full are sent once",
          backlog.size() >= 12 && backlog.size() <= 16 && backlog == repeated({0x1c}, unsigned(backlog.size())) &&
              cadence.size() >= 2 && cadence.size() <= 3,
          std::to_string(backlog.size()) + " then " + std::to_string(cadence.size()));
    b.release_all();
}

void scanning(Bench &b) {
    b.key(A, true);
    b.drain();
    b.command(0xf5);
    b.key(A, false);
    Bytes disabled = b.collect(20000);
    Bytes resumed = b.command_drain(0xf4);
    check("a break during disabled scanning is sent when scanning resumes",
          disabled.empty() && resumed == Bytes{ACK, 0xf0, 0x1c}, hex(disabled) + " / " + hex(resumed));

    b.command(0xf5);
    b.key(B, true);
    b.run_us(20000);
    b.key(B, false);
    b.run_us(20000);
    Bytes invisible = b.command_drain(0xf4);
    check("a press and release wholly inside disabled scanning stay invisible", invisible == Bytes{ACK}, hex(invisible));

    b.command(0xf5);
    b.key(A, true);
    b.run_us(20000);
    size_t from = b.bytes.size();
    b.out(false, 0xf4);
    b.run_us(700000);
    Bytes held = b.since(from);
    const double delay = held.size() > 2 ? double(b.bytes[from + 2].cycle - b.bytes[from + 1].cycle) / US : 0;
    check("a key held through re-enable is pressed then, and repeats after its delay",
          held == Bytes{ACK, 0x1c, 0x1c, 0x1c, 0x1c} && std::fabs(delay - 500000) < 20,
          hex(held) + " " + std::to_string(long(delay)));
    b.release_all();
}

// Events queued in the keyboard's FIFO when the guest clears it.
void cleared(Bench &b) {
    // A's make waits unread in the 8042, so B's and C's stay in the FIFO.
    b.reading = false;
    b.key(A, true);
    b.run_us(500);
    b.key(B, true);
    b.run_us(500);
    b.key(C, true);
    b.run_us(500);
    const size_t waiting = b.host.unsettled.size();
    const uint64_t undone = b.host.undone;
    b.out(false, 0xf6);
    b.run_us(2000);
    const uint64_t dropped = b.host.undone - undone;
    b.reading = true;
    Bytes again = b.drain();
    check("a clear drops only the events still queued, and the host sends them again",
          waiting == 2 && dropped == 2 && again == Bytes{0x1c, ACK, 0x32, 0x21},
          std::to_string(waiting) + " waiting, " + std::to_string(dropped) + " dropped, " + hex(again));
    b.release_all();

    b.reading = false;
    b.key(A, true);
    b.run_us(500);
    b.key(B, true);
    b.run_us(500);
    b.key(B, false);
    b.run_us(500);
    b.out(false, 0xf6);
    b.run_us(2000);
    b.reading = true;
    Bytes tap = b.drain();
    check("a tap wholly dropped by a clear is not sent again", tap == Bytes{0x1c, ACK}, hex(tap));
    b.release_all();

    b.reading = false;
    b.key(A, true);
    b.run_us(500);
    b.key(PAUSE, true);
    b.run_us(500);
    b.out(false, 0xf6);
    b.run_us(2000);
    b.reading = true;
    Bytes pause = b.drain();
    check("a Pause dropped by a clear is sent again while it is down",
          pause == Bytes{0x1c, ACK, 0xe1, 0x14, 0x77, 0xe1, 0xf0, 0x14, 0xf0, 0x77}, hex(pause));
    b.key(PAUSE, false);
    b.key(A, false);
    Bytes released = b.drain();
    check("the held letter still releases after Pause", released == Bytes{0xf0, 0x1c}, hex(released));

    // A break dropped half sent: E0 is in the 8042, F0 75 behind it.
    b.key(UP, true);
    b.drain();
    b.reading = false;
    b.key(UP, false);
    b.run_us(500);
    b.out(false, 0xf6);
    b.run_us(2000);
    b.reading = true;
    Bytes half = b.drain();
    check("a break cleared after its first byte is sent again whole",
          half == Bytes{0xe0, ACK, 0xe0, 0xf0, 0x75}, hex(half));

    // FF: the keys' bytes wait for the self-test's AA.
    b.key(A, true);
    b.drain();
    b.out(false, 0xff);
    b.key(B, true);
    Bytes reset = b.drain();
    check("a key pressed during the keyboard's self-test follows its AA", reset == Bytes{ACK, 0xaa, 0x32}, hex(reset));
    b.release_all();
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Bench b;
    table(b);
    status_word(b);
    ordering(b);
    typematic(b);
    scanning(b);
    cleared(b);
    return failures ? 1 : 0;
}
