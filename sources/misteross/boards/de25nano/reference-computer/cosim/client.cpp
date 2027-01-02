// SPDX-License-Identifier: GPL-3.0-or-later
// The runtime's own DE25 computer and PR control clients against the reference
// computer RTL. Every command reaches the design through those two classes.
#include "wire.hpp"
#include "native/de25_computer.hpp"
#include "native/de25_pr_control.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_de25_computer.hpp"
#include "native/generated/fes_de25_pr_control.hpp"
#include "native/hardware.hpp"
#include "native/linux/mmio.hpp"
#include <cstring>
#include <iostream>
#include <sys/socket.h>
#include <sys/un.h>
#include <utility>
#include <vector>
using namespace mister;
using namespace mister::native;
using namespace mister::native::generated;
using Bytes = std::vector<std::uint8_t>;

static void okay(const Error& error, const char* operation) {
    if (!error.ok()) throw std::runtime_error(std::string(operation) + ": " + error.message);
}

class Link final : public Clock {
public:
    explicit Link(const char* path) {
        sockaddr_un address{}; address.sun_family = AF_UNIX;
        wire::need(std::strlen(path) < sizeof(address.sun_path), "socket path too long");
        std::strcpy(address.sun_path, path);
        fd_ = ::socket(AF_UNIX, SOCK_STREAM, 0);
        wire::need(fd_ >= 0 && ::connect(fd_, reinterpret_cast<sockaddr*>(&address), sizeof(address)) == 0, "connect failed");
        timeval timeout{}; timeout.tv_sec = 600;
        wire::need(::setsockopt(fd_, SOL_SOCKET, SO_RCVTIMEO, &timeout, sizeof(timeout)) == 0, "socket timeout failed");
    }
    ~Link() override { ::close(fd_); }
    const wire::Reply& call(std::uint32_t op, std::uint32_t arg = 0, std::uint32_t value = 0) {
        std::array<unsigned char, 16> request{};
        wire::encode(request.data(), op); wire::encode(request.data() + 4, arg); wire::encode(request.data() + 8, value);
        wire::need(wire::transfer(fd_, request.data(), request.size(), true), "send failed");
        std::array<unsigned char, 32> reply{};
        wire::need(wire::transfer(fd_, reply.data(), reply.size(), false), "the simulator stopped; see its log");
        const auto word = [&](unsigned at) { return wire::decode(reply.data() + at * 4); };
        last_.status = word(0); last_.value = word(1);
        last_.cycles = word(2) | (std::uint64_t(word(3)) << 32);
        last_.retired = word(4) | (std::uint64_t(word(5)) << 32);
        last_.writes = word(6); last_.pr_writes = word(7);
        return last_;
    }
    std::uint32_t state(std::uint32_t field) { return call(wire::State, field).value; }
    std::uint64_t retired() { return call(wire::Advance).retired; }
    std::uint64_t NowMs() const override { return last_.cycles / 100000; }
    std::uint64_t deadline() const { return NowMs() + 60000; }
private:
    int fd_ = -1;
    wire::Reply last_;
};

class Registers final : public Mmio {
public:
    Registers(Link& link, std::uint32_t read, std::uint32_t write) : link_(link), read_(read), write_(write) {}
    bool lose_write_result = false;
    Error Read32(std::uint32_t offset, std::uint32_t* out) override {
        const auto& reply = link_.call(read_, offset); *out = reply.value;
        return reply.status ? Error{ErrorCode::io_failed, "register read", "reference"} : Error{};
    }
    Error Write32(std::uint32_t offset, std::uint32_t value) override {
        ++writes;
        const bool failed = link_.call(write_, offset, value).status || lose_write_result;
        return failed ? Error{ErrorCode::io_failed, "register write", "reference"} : Error{};
    }
    std::uint32_t writes = 0;
private:
    Link& link_;
    std::uint32_t read_, write_;
};

// A program that adds up its own image, leaves the sum at RESULT, shows one
// letter and returns. The rest of the image is a pattern without short repeats.
static Bytes program(unsigned size, char letter) {
    Bytes image = {0x21, 0x00, 0x40, 0x01, std::uint8_t(size), std::uint8_t(size >> 8), 0x11, 0x00, 0x00, // ld hl,ram / bc,size / de,0
        0x7e, 0x83, 0x5f, 0x30, 0x01, 0x14, 0x23, 0x0b, 0x78, 0xb1, 0x20, 0xf4,                       // add each byte to de
        0xed, 0x53, std::uint8_t(wire::Result), std::uint8_t(wire::Result >> 8),                       // ld (result),de
        0x3e, std::uint8_t(letter), 0x32, std::uint8_t(wire::Letter), std::uint8_t(wire::Letter >> 8), 0xc9};
    for (unsigned i = image.size(); i < size; ++i) image.push_back(i * 29 + (i >> 8));
    return image;
}

class Computer {
public:
    Computer(Link& link, De25Computer& client) : io(link), client_(client) {}
    void hold() { okay(client_.Hold(io.deadline()), "HOLD"); }
    void run() { okay(client_.Run(io.deadline()), "RUN"); }
    void insert(const Bytes& image, unsigned chunk) {
        okay(client_.LoadTape(image, io.deadline(), chunk), "upload");
        wire::need(io.state(wire::MediumReady), "the medium is not ready after its upload");
    }
    void eject() {
        okay(client_.EjectTape(io.deadline()), "eject");
        wire::need(!io.state(wire::MediumReady), "the medium is still there after its eject");
    }
    void boot(unsigned ram_top, const char* text) {
        wait(wire::RamTop, ram_top & 255); wait(wire::RamTop + 1, ram_top >> 8);
        shows(wire::Screen, "FES REFERENCE"); shows(wire::Screen + 20, text);
    }
    void press(unsigned usage) {
        KeyboardHidRows rows{}; rows[usage / 16] = 1u << (usage % 16);
        okay(client_.SetKeyboardHid(rows, io.deadline()), "key down"); io.call(wire::Advance, 200000);
        okay(client_.SetKeyboardHid({}, io.deadline()), "key up"); io.call(wire::Advance, 200000);
    }
    void type(const char* text) {
        for (const char* c = text; *c; ++c) press(*c >= 'A' ? *c - 'A' + 4 : *c == '0' ? 0x27 : *c - '1' + 0x1e);
        shows(wire::Line, text);
    }
    void command(const char* text, const char* status) { type(text); press(0x28); shows(wire::Status, status); }
    // Copies the medium and reads every byte back out of the machine's RAM.
    void load(const Bytes& image, unsigned loads) {
        type("L"); press(0x28); wait(wire::Loads, loads); shows(wire::Status, "LOADED");
        for (unsigned i = 0; i < image.size(); ++i)
            wire::need(io.call(wire::Peek, wire::Ram + i).value == image[i], "the machine loaded a wrong byte");
    }
    void execute(const Bytes& image, char letter, unsigned runs) {
        unsigned sum = 0; for (const auto byte : image) sum += byte;
        type("R"); press(0x28); wait(wire::Runs, runs); shows(wire::Status, "DONE");
        wire::need(peek(wire::Result) == (sum & 255) && peek(wire::Result + 1) == (sum >> 8 & 255),
                   "the loaded program computed a wrong sum");
        wire::need(peek(wire::Letter) == unsigned(letter), "the loaded program did not show its letter");
    }
    unsigned peek(unsigned address) { return io.call(wire::Peek, address).value; }
    void wait(unsigned address, unsigned value) { io.call(wire::WaitByte, address, value); }
    // The text appears, and nothing follows it but blanks.
    void shows(unsigned address, const std::string& text) {
        for (unsigned i = 0; i < text.size(); ++i) wait(address + i, static_cast<unsigned char>(text[i]));
        io.call(wire::Advance, 20000);  // the monitor prints the padding after the text
        const unsigned after = peek(address + text.size());
        wire::need(after == 0 || after == ' ', "unexpected text on the screen");
    }
    Link& io;
private:
    De25Computer& client_;
};

struct Evidence { unsigned selections = 0, loaded = 0, interrupted = 0, frames = 0; };

static void session(Link& io, De25Computer& client, De25PrControl& pr, Evidence& seen) {
    Computer computer(io, client);
    const auto choose = [&](unsigned persona) {
        okay(pr.Reconfigure(persona, [&] { ++seen.selections; io.call(wire::Select, persona); return Error{}; }, io.deadline()),
             "choose a persona");
    };
    const auto held = [&](const char* message) {
        const auto retired = io.retired(); const auto writes = io.state(wire::RamWrites);
        io.call(wire::Advance, 4096);
        wire::need(io.state(wire::MachineReset) && io.retired() == retired && io.state(wire::RamWrites) == writes, message);
    };
    std::uint16_t response = 0, rejection = 0;
    okay(client.Exchange(FesComputerOpcodeMenuInfo, 0, 0, io.deadline(), &response, &rejection), "unsupported command");
    wire::need(rejection == FesComputerErrorInvalidOpcode && !client.Poisoned(), "a known rejection broke the link");

    computer.run(); held("RUN started the CPU while the slot was frozen");
    computer.hold(); choose(FesDe25PrControlPersonaA); held("a running slot started the CPU during HOLD");

    // 1 KiB, with an empty slot. The CPU itself reports what it found.
    computer.run(); computer.boot(0x4400, "RAM 1K");
    computer.type("FES25"); computer.press(0x28);
    computer.command("R", "NO DATA"); computer.command("L", "NO DATA");
    const auto small = program(517, 'S');
    computer.insert(program(2000, 'X'), 512); computer.command("L", "NO ROOM");
    computer.insert(small, 127); computer.load(small, 1); computer.execute(small, 'S', 1);

    // 16 KiB in the slot. A stopped pixel clock must hold up nothing.
    const auto large = program(FesDe25ComputerZx81TapeMaxBytes, 'B');
    computer.hold(); io.call(wire::PixelClock, 0); choose(FesDe25PrControlPersonaB);
    computer.run(); computer.boot(0x8000, "RAM 16K");
    const auto before = io.retired(); computer.insert(large, 127);
    wire::need(io.retired() > before, "the CPU stopped during an upload");
    io.call(wire::PixelClock, 1);
    computer.load(large, 1); computer.execute(large, 'B', 1); seen.loaded = large.size();
    seen.frames = io.call(wire::WaitPicture).value;
    computer.eject(); computer.command("L", "NO DATA");
    computer.insert(small, 512); computer.load(small, 2); computer.execute(small, 'S', 2);

    // Freeze the slot in the middle of a copy.
    computer.insert(large, 512); computer.type("L");
    KeyboardHidRows enter{}; enter[2] = 1u << 8;
    const auto start = io.state(wire::RamWrites);
    okay(client.SetKeyboardHid(enter, io.deadline()), "ENTER"); io.call(wire::WaitRamWrites, 100);
    wire::need(io.state(wire::MediumBusy), "the copy did not claim the medium");
    okay(pr.Freeze(io.deadline()), "freeze during a copy");
    seen.interrupted = io.state(wire::RamWrites) - start;
    wire::need(seen.interrupted >= 100 && seen.interrupted < large.size(), "the freeze did not interrupt the copy");
    held("the frozen slot was still written"); wire::need(!io.state(wire::MediumBusy), "the frozen machine kept the medium");
    wire::need(io.state(wire::KeysDown), "the test lost its key"); computer.hold();
    wire::need(!io.state(wire::KeysDown), "HOLD left a key down");
    computer.eject(); choose(FesDe25PrControlPersonaA);
    computer.run(); computer.boot(0x4400, "RAM 1K"); wire::need(computer.peek(wire::Loads) == 0, "the machine did not restart");
    computer.hold(); okay(pr.Freeze(io.deadline()), "final freeze");
    wire::need(!io.state(wire::BridgeFault), "the session left a transport fault");
}

static void media_bounds(Link& io, De25Computer& client) {
    Computer computer(io, client);
    for (const unsigned size : {1u, 517u, unsigned(FesDe25ComputerZx81TapeMaxBytes)}) {
        Bytes image(size); for (unsigned i = 0; i < size; ++i) image[i] = i * 29 + (i >> 8) + 1;
        computer.insert(image, 127);
        for (unsigned i = 0; i < size; ++i)
            wire::need(io.call(wire::PeekMedium, i).value == image[i], "the medium holds a wrong byte");
        computer.eject();
    }
    wire::need(!client.LoadTape(Bytes(FesDe25ComputerZx81TapeMaxBytes + 1), io.deadline()).ok() && !client.Poisoned(),
               "an oversize medium was accepted");
    // One byte with a wrong checksum, through the public exchange call.
    const std::pair<unsigned, std::uint16_t> steps[] = {
        {FesComputerOpcodeMediaBegin, 1}, {FesComputerOpcodeMediaBegin, 0}, {FesComputerOpcodeMediaBegin, 0},
        {FesComputerOpcodeMediaBegin, 0}, {FesComputerOpcodeMediaChunk, 0}, {FesComputerOpcodeMediaChunk, 0},
        {FesComputerOpcodeMediaChunk, 1}, {FesComputerOpcodeMediaData, 42}, {FesComputerOpcodeMediaCommit, 0}};
    const unsigned index[] = {0, 1, 2, 3, 0, 1, 2, 0, 0};
    for (unsigned i = 0; i < 9; ++i) {
        std::uint16_t response = 0, rejection = 0;
        okay(client.Exchange(steps[i].first, index[i], steps[i].second, io.deadline(), &response, &rejection), "checksum test");
        wire::need(rejection == (i == 8 ? FesComputerErrorInvalidArgument : 0), "a wrong checksum was not refused at commit");
    }
    wire::need(!client.Poisoned() && !io.state(wire::MediumReady), "a refused medium was exposed or broke the link");
    computer.eject();
}

// A link fault with a healthy slot must stop the CPU and blank the picture.
static void stray_write(Link& io, De25PrControl& pr, Evidence& seen, De25Computer& client) {
    Computer computer(io, client);
    okay(pr.Reconfigure(FesDe25PrControlPersonaB, [&] {
        ++seen.selections; io.call(wire::Select, FesDe25PrControlPersonaB); return Error{}; }, io.deadline()), "choose a persona");
    computer.run(); computer.boot(0x8000, "RAM 16K"); io.call(wire::WaitPicture);
    io.call(wire::StrayWrite);
    const auto retired = io.retired(); io.call(wire::Advance, 3400000);  // two frames
    wire::need(io.state(wire::Running) && io.state(wire::MachineReset) && io.retired() == retired, "a link fault let the CPU run");
    wire::need(io.state(wire::BlankPixels) >= 1650 * 750, "a link fault left the picture on");
    wire::need(io.state(wire::BridgeFault) == FesDe25ComputerFaultAddress, "the stray write was not recorded");
}

// After an uncertain result the client must refuse everything, silently.
static void computer_poisoned(Link& io, De25Computer& client, Registers& registers) {
    wire::need(client.Poisoned(), "an uncertain result did not stop the computer client");
    const auto writes = registers.writes;
    wire::need(!client.Run(io.deadline()).ok() && !client.Hold(io.deadline()).ok() &&
               !client.LoadTape({1, 2, 3}, io.deadline()).ok() && registers.writes == writes,
               "a stopped computer client sent another command");
}

int main(int argc, char** argv) {
    try {
        wire::need(argc == 4, "expected a socket, a scenario and a build ID");
        Link io(argv[1]);
        Registers computer_registers(io, wire::Read, wire::Write), pr_registers(io, wire::PrRead, wire::PrWrite);
        De25Computer client(computer_registers, io); De25PrControl pr(pr_registers, io);
        const std::string scenario = argv[2]; std::string build = argv[3];
        if (scenario == "wrong-build") build[0] = build[0] == '0' ? '1' : '0';
        De25ComputerIdentity identity; De25PrIdentity pr_identity; Evidence seen;
        const auto identified = client.Identify(build, io.deadline(), &identity);
        const auto pr_identified = pr.Identify(build, io.deadline(), &pr_identity);
        if (scenario == "wrong-build") {
            wire::need(!identified.ok() && !pr_identified.ok() && pr.Poisoned() && pr_registers.writes == 0, "a wrong build was accepted");
            computer_poisoned(io, client, computer_registers);
        } else {
            okay(identified, "identify the computer"); okay(pr_identified, "identify the slot");
            okay(client.WaitVideoReady(io.deadline()), "video ready");
            wire::need(identity.build_id == build && io.state(wire::MachineReset), "the machine was not held at the start");
        }
        const std::pair<const char*, wire::Injection> computer_faults[] = {
            {"bad-signature", wire::BadSignature}, {"missing-ack", wire::MissingAck}, {"late-ack", wire::LateAck},
            {"post-write-reset", wire::ResetAfterWrite}, {"ambiguous-write", wire::AmbiguousWrite},
            {"held-word-change", wire::BadHeldWord}};
        bool computer_fault = false;
        for (const auto& fault : computer_faults) if (scenario == fault.first) {
            computer_fault = true; io.call(wire::Fault, fault.second);
            const auto writes = computer_registers.writes;
            wire::need(!client.Run(io.deadline()).ok(), "an uncertain result was accepted");
            wire::need(computer_registers.writes == writes + 1, "an uncertain command was repeated");
            computer_poisoned(io, client, computer_registers);
            wire::need(scenario != "post-write-reset" || (io.state(wire::BridgeFault) & FesDe25ComputerFaultReset),
                       "the reset was not recorded");
        }
        if (scenario == "session") session(io, client, pr, seen);
        else if (scenario == "media-bounds") media_bounds(io, client);
        else if (scenario == "stray-write") {
            stray_write(io, pr, seen, client);
            const auto writes = computer_registers.writes;
            wire::need(!client.Run(io.deadline()).ok() && computer_registers.writes == writes, "a command was sent on a faulted link");
            computer_poisoned(io, client, computer_registers);
        }
        else if (scenario != "wrong-build" && !computer_fault) {
            // Slot faults, with RUN already asked for: the CPU must stay held.
            okay(client.Run(io.deadline()), "RUN before the slot fault");
            const auto choose = [&](unsigned wanted, unsigned loaded, bool fail = false) {
                return pr.Reconfigure(wanted, [&, loaded, fail] {
                    ++seen.selections; io.call(wire::Select, loaded);
                    if (scenario == "slot-missing-response") io.call(wire::DropResponse, 1);
                    return fail ? Error{ErrorCode::program_failed, "injected configuration failure", "reference"} : Error{};
                }, io.deadline());
            };
            const auto a = FesDe25PrControlPersonaA, b = FesDe25PrControlPersonaB;
            Error result;
            if (scenario == "late-reset") {
                io.call(wire::Reset);
                const auto writes = computer_registers.writes;
                wire::need(!client.Run(io.deadline()).ok() && computer_registers.writes == writes, "a command was sent after a reset");
                computer_poisoned(io, client, computer_registers);
                wire::need(io.state(wire::BridgeFault) & FesDe25ComputerFaultReset, "the reset was not recorded");
                result = choose(a, a);
            } else if (scenario == "slot-ambiguous-write") {
                pr_registers.lose_write_result = true; result = choose(a, a);
                wire::need(seen.selections == 0, "an uncertain freeze went on to configure the slot");
            } else if (scenario == "slot-program-failure") result = choose(b, b, true);
            else if (scenario == "slot-wrong-persona") result = choose(a, b);
            else if (scenario == "slot-missing-response") result = choose(a, a);
            else throw std::runtime_error("unknown scenario");
            wire::need(!result.ok() && pr.Poisoned(), "an uncertain slot was accepted");
            const auto writes = pr_registers.writes, selections = seen.selections;
            wire::need(!choose(a, a).ok() && pr_registers.writes == writes && seen.selections == selections, "a stopped slot client tried again");
            wire::need(!io.state(wire::Running) && io.state(wire::MachineReset), "a failed slot let the CPU run");
        }
        const auto end = io.call(wire::Done);
        wire::need(end.writes == computer_registers.writes && end.pr_writes == pr_registers.writes, "the RTL saw a different number of writes");
        std::cout << "{\"scenario\":\"" << scenario << "\",\"result\":\"passed\",\"writes\":" << end.writes
                  << ",\"pr_writes\":" << end.pr_writes << ",\"selections\":" << seen.selections << ",\"loaded_bytes\":" << seen.loaded
                  << ",\"interrupted_bytes\":" << seen.interrupted << ",\"frames\":" << seen.frames << "}\n";
        return 0;
    } catch (const std::exception& error) { std::cerr << "FAIL reference computer client: " << error.what() << "\n"; return 1; }
}
