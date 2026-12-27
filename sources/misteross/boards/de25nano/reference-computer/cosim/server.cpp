// SPDX-License-Identifier: GPL-3.0-or-later
// Runs the reference computer RTL for one client. It drives only top-level
// pins, reads internal state, and checks the picture and the slot on every clock.
#include "Vreference_sim.h"
#include "Vreference_sim___024root.h"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_de25_computer.hpp"
#include "native/generated/fes_de25_pr_control.hpp"
#include "wire.hpp"
#include <chrono>
#include <cstdio>
#include <cstring>
#include <sys/socket.h>
#include <sys/un.h>
#include <thread>
#include <vector>
namespace regs = mister::native::generated;
#define COMPUTER(name) t.rootp->reference_sim__DOT__computer__DOT__##name
#define RAM_SLOT(name) t.rootp->reference_sim__DOT__ram_slot__DOT__##name

struct DigitalClock {
    std::uint64_t frequency, next = 0, remainder = 0;
    bool level = false, running = true;
    void advance() {
        constexpr std::uint64_t half = 500000000000000ull;
        next += half / frequency; remainder += half % frequency;
        if (remainder >= frequency) { ++next; remainder -= frequency; }
    }
};

struct Bench {
    Vreference_sim t;
    DigitalClock system{100000000}, pixel{74250000};
    std::uint64_t edges = 0, retired = 0, stop_edge = 0;
    std::uint32_t ram_writes = 0, writes = 0, pr_writes = 0, frames = 0;
    std::uint64_t frame_pixels = 0, blank_pixels = 0;
    unsigned active = 0, hs = 0, vs = 0;
    bool frame_started = false, previous_vs = true, configuring = false;
    std::vector<bool> dots = std::vector<bool>(160 * 90);

    Bench() {
        t.clk = 0; t.pixel_clk = 0; t.reset_n = 0; t.persona_b = 0; t.drop_response = 0;
        t.address = 0; t.read = 0; t.write = 0; t.writedata = 0;
        t.pr_address = 0; t.pr_read = 0; t.pr_write = 0; t.pr_writedata = 0;
        t.eval(); cycles(8); t.reset_n = 1; t.eval(); cycles(16);
        wire::need(t.frozen && t.slot_reset && !t.running, "the slot was not frozen at power-up");
    }
    void sample_pixel() {
        if (COMPUTER(transport__DOT__faults) || !t.reset_n) {
            blank_pixels = t.video_de || t.video_hs || t.video_vs || t.video_rgb ? 0 : blank_pixels + 1;
            frame_started = false; previous_vs = true; return;
        }
        if (t.video_vs && !previous_vs) {
            if (frame_started) {
                wire::need(frame_pixels == 1650u * 750u && active == 1280u * 720u && hs == 40u * 750u &&
                           vs == 5u * 1650u, "a frame is not 1280x720 at 1650x750");
                ++frames;
            }
            frame_started = true; frame_pixels = 0; active = hs = vs = 0;
        }
        previous_vs = t.video_vs;
        if (!frame_started) return;
        const unsigned h = frame_pixels % 1650, v = (725 + frame_pixels / 1650) % 750;
        wire::need(bool(t.video_de) == (h < 1280 && v < 720) && bool(t.video_hs) == (h >= 1390 && h < 1430) &&
                   bool(t.video_vs) == (v >= 725 && v < 730), "sync or data enable is on the wrong pixel");
        wire::need(t.video_rgb == 0 || (t.video_de && t.video_rgb == 0xffffff), "a colour other than black or white");
        active += t.video_de; hs += t.video_hs; vs += t.video_vs;
        if (t.video_de) {
            const unsigned dot = v / 8 * 160 + h / 8;
            if (h % 8 == 0 && v % 8 == 0) dots[dot] = t.video_rgb != 0;
        }
        ++frame_pixels;
    }
    void step() {
        const auto next = std::min(system.next, pixel.next);
        bool clocked = false, pixel_clocked = false;
        if (system.next == next) { system.level = clocked = !system.level; t.clk = system.level; system.advance(); }
        if (pixel.next == next) {
            if (pixel.running) pixel.level = pixel_clocked = !pixel.level;
            t.pixel_clk = pixel.level; pixel.advance();
        }
        const bool frozen = t.frozen, running = t.running;
        const auto response = COMPUTER(machine__DOT__response_q);
        const auto pr_retired = t.pr_retired;
        const bool ram_write = clocked && t.persona_b && RAM_SLOT(write_enable);
        t.eval();
        if (clocked) {
            ++edges; retired += COMPUTER(machine__DOT__retired) != 0; ram_writes += ram_write;
            if (running && !t.running) stop_edge = edges;
            wire::need(!ram_write || !frozen, "the slot's RAM was written while frozen");
            wire::need(!ram_write || t.running || !stop_edge || edges <= stop_edge + 3,
                       "a RAM write arrived too long after the slot stopped");
            if (t.running) configuring = false;
            wire::need(!frozen || !t.frozen || configuring ||
                       (response == COMPUTER(machine__DOT__response_q) && pr_retired == t.pr_retired),
                       "the frozen slot changed its answer");
        }
        if (pixel_clocked) sample_pixel();
    }
    void cycles(std::uint64_t count) { for (const auto end = edges + count; edges < end;) step(); }
    template <class Done> void wait(Done done, std::uint64_t budget, const char* message) {
        for (const auto end = edges + budget; !done();) { wire::need(edges < end, message); cycles(64); }
    }
    std::uint32_t read(unsigned address, bool pr) {
        if (pr) { t.pr_address = address; t.pr_read = 1; } else { t.address = address; t.read = 1; }
        t.eval(); wire::need(!(pr ? t.pr_waitrequest : t.waitrequest), "a register read stalled"); cycles(1);
        wire::need(pr ? t.pr_readdatavalid : t.readdatavalid, "a register read got no answer");
        const auto value = pr ? t.pr_readdata : t.readdata;
        t.pr_read = 0; t.read = 0; t.eval(); cycles(1); return value;
    }
    unsigned write(unsigned address, std::uint32_t value, bool pr) {
        if (pr) { t.pr_address = address; t.pr_write = 1; t.pr_writedata = value; }
        else { t.address = address; t.write = 1; t.writedata = value; }
        t.eval(); wire::need(!(pr ? t.pr_waitrequest : t.waitrequest), "a register write stalled"); cycles(1);
        wire::need(pr ? t.pr_writeresponsevalid : t.writeresponsevalid, "a register write got no answer");
        const unsigned response = pr ? t.pr_response : t.response;
        t.pr_write = 0; t.write = 0; t.eval(); cycles(1); ++(pr ? pr_writes : writes); return response;
    }
    void reset() { t.reset_n = 0; cycles(4); t.reset_n = 1; cycles(4); }
    std::uint32_t peek(unsigned address) {
        if (address >= 0x8000 && address < 0x8400) return COMPUTER(machine__DOT__text_ram)[address & 1023];
        wire::need(address >= 0x4000 && address < 0x8000, "not a RAM address");
        return t.persona_b ? RAM_SLOT(expansion__DOT__memory)[address & 16383]
                           : COMPUTER(machine__DOT__base_ram)[address & 1023];
    }
    // The title starts "FES ": compare its dots with the letters' shapes.
    void check_title() {
        const std::uint64_t letters[] = {0x7E60607C60606000, 0x7E60607C60607E00, 0x7E66607E06667E00, 0};
        for (unsigned letter = 0; letter < 4; ++letter)
            for (unsigned dot = 0; dot < 64; ++dot)
                wire::need(dots[dot / 8 * 160 + letter * 8 + dot % 8] == bool(letters[letter] >> (63 - dot) & 1),
                           "the title on the picture is wrong");
    }
    std::uint32_t state(unsigned field) {
        switch (field) {
        case wire::MachineReset: return COMPUTER(machine_reset);
        case wire::Frozen: return t.frozen;
        case wire::Running: return t.running;
        case wire::RamWrites: return ram_writes;
        case wire::KeysDown: for (unsigned word = 0; word < 5; ++word) if (COMPUTER(keyboard_rows)[word]) return 1; return 0;
        case wire::MediumReady: return COMPUTER(medium_ready);
        case wire::MediumBusy: return COMPUTER(medium_busy);
        case wire::BlankPixels: return blank_pixels;
        case wire::BridgeFault: return COMPUTER(transport__DOT__faults);
        default: throw std::runtime_error("unknown state field");
        }
    }
};

int main(int argc, char** argv) {
    try {
        wire::need(argc >= 2, "expected a socket path");
        Verilated::commandArgs(argc, argv);
        Verilated::threadContextp()->threads(1);
        sockaddr_un address{}; address.sun_family = AF_UNIX;
        wire::need(std::strlen(argv[1]) < sizeof(address.sun_path), "socket path too long");
        std::strcpy(address.sun_path, argv[1]);
        Bench b;
        const int listener = ::socket(AF_UNIX, SOCK_STREAM, 0);
        wire::need(listener >= 0 && ::bind(listener, reinterpret_cast<sockaddr*>(&address), sizeof(address)) == 0 &&
                   ::listen(listener, 1) == 0, "cannot listen on the socket");
        const int client = ::accept(listener, nullptr, nullptr);
        wire::need(client >= 0, "accept failed");
        std::uint32_t injection = wire::None, previous_ack = 0;
        bool submitted = false, delayed = false;
        std::array<unsigned char, 16> request{};
        while (wire::transfer(client, request.data(), request.size(), false)) {
            const auto op = wire::decode(request.data()), arg = wire::decode(request.data() + 4),
                value = wire::decode(request.data() + 8);
            std::uint32_t status = 0, result = 0;
            switch (op) {
            case wire::Read:
                wire::need(arg <= regs::FesDe25ComputerVideoStatusOffset && arg % 4 == 0, "invalid register offset");
                result = b.read(arg, false);
                if (submitted && arg == regs::FesDe25ComputerGpiOffset) {
                    if (injection == wire::BadSignature) result ^= 0x01000000;
                    if (injection == wire::MissingAck) result = (result & ~regs::FesComputerAckMask) | previous_ack;
                    if (injection == wire::LateAck && !delayed && (result & regs::FesComputerAckMask) != previous_ack) {
                        delayed = true;
                        std::this_thread::sleep_for(std::chrono::milliseconds(130));
                    }
                }
                if (submitted && injection == wire::BadHeldWord && arg == regs::FesDe25ComputerGpoOffset) result ^= 1;
                break;
            case wire::Write:
                wire::need(arg == regs::FesDe25ComputerGpoOffset, "the client wrote a register it must not");
                status = b.write(arg, value, false); submitted = true;
                if (injection == wire::AmbiguousWrite) status = 1;
                if (injection == wire::ResetAfterWrite) b.reset();
                break;
            case wire::PrRead: case wire::PrWrite:
                wire::need(arg < 64 && arg % 4 == 0, "invalid PR register offset");
                if (op == wire::PrRead) result = b.read(arg, true); else status = b.write(arg, value, true);
                if (b.t.drop_response) b.cycles(1024);
                break;
            case wire::Select:
                wire::need(b.t.frozen && b.t.slot_reset && !b.t.running, "a persona was chosen before the slot froze");
                wire::need(arg == regs::FesDe25PrControlPersonaA || arg == regs::FesDe25PrControlPersonaB, "unknown persona");
                b.configuring = true; b.t.persona_b = arg == regs::FesDe25PrControlPersonaB; b.cycles(8);
                break;
            case wire::DropResponse: b.t.drop_response = arg != 0; b.cycles(1); break;
            case wire::Advance: b.cycles(arg); break;
            case wire::PixelClock: b.pixel.running = arg != 0; break;
            case wire::Reset: b.reset(); break;
            case wire::State: result = b.state(arg); break;
            case wire::Peek: result = b.peek(arg); break;
            case wire::PeekMedium:
                wire::need(arg < 16384, "medium address out of range");
                result = arg & 1 ? b.COMPUTER(medium_odd)[arg >> 1] : b.COMPUTER(medium_even)[arg >> 1];
                break;
            case wire::WaitByte:
                b.wait([&] { return b.peek(arg) == value; }, 40000000, "the monitor did not reach the expected state");
                break;
            case wire::WaitRamWrites:
                b.wait([&, target = b.ram_writes + arg] { return b.ram_writes >= target; }, 40000000, "the slot's RAM was not written");
                break;
            case wire::WaitPicture:
                b.wait([&, target = b.frames + 2] { return b.frames >= target; }, 10000000, "no complete frames");
                b.check_title(); result = b.frames;
                break;
            case wire::StrayWrite:  // something other than the client writes a register that is not there
                wire::need(b.write(regs::FesDe25ComputerVideoStatusOffset, 1, false) == 2, "a stray write was accepted");
                --b.writes;
                break;
            case wire::Fault:
                injection = arg; submitted = false; delayed = false;
                previous_ack = b.COMPUTER(gpi) & regs::FesComputerAckMask;
                break;
            case wire::Done: break;
            default: throw std::runtime_error("unknown request");
            }
            const std::uint32_t words[] = {status, result, std::uint32_t(b.edges), std::uint32_t(b.edges >> 32),
                std::uint32_t(b.retired), std::uint32_t(b.retired >> 32), b.writes, b.pr_writes};
            std::array<unsigned char, 32> reply{};
            for (unsigned i = 0; i < 8; ++i) wire::encode(reply.data() + i * 4, words[i]);
            wire::need(wire::transfer(client, reply.data(), reply.size(), true), "reply failed");
            if (op == wire::Done) break;
        }
        ::close(client); ::close(listener); ::unlink(argv[1]);
        std::printf("PASS reference computer RTL: %llu clocks, %u frames\n", static_cast<unsigned long long>(b.edges), b.frames);
        return 0;
    } catch (const std::exception& error) {
        std::fprintf(stderr, "FAIL reference computer RTL: %s\n", error.what()); return 1;
    }
}
