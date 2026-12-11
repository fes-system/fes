// SPDX-License-Identifier: MIT
#include "Vfes_286.h"
#include <array>
#include <cstdint>
#include <fstream>
#include <iostream>
#include <sstream>
#include <stdexcept>
#include <string>

namespace {
constexpr unsigned Ti = 0, Ts = 1, Tc = 2;
constexpr unsigned Code = 0xd, Read = 9, Write = 0xa, Halt = 4;
constexpr unsigned LaneMask(unsigned lanes) {
    return (lanes & 1 ? 0x00ff : 0) | (lanes & 2 ? 0xff00 : 0);
}

void Require(bool ok, const std::string &message) {
    if (!ok) throw std::runtime_error(message);
}

void Clock(Vfes_286 &dut) {
    dut.clk = 0;
    dut.eval();
    dut.clk = 1;
    dut.eval();
    dut.clk = 0;
    dut.eval();
}

void Begin(Vfes_286 &dut, bool replay, unsigned cs, unsigned ip, unsigned al, unsigned cx = 0) {
    dut.ready = 0;
    dut.rdata = 0;
    dut.replay = replay;
    dut.replay_cs = cs;
    dut.replay_ip = ip;
    dut.replay_al = al;
    dut.replay_cx = cx;
    dut.reset = 1;
    Clock(dut);
    Require(dut.phase == Ti && !dut.halted && !dut.unsupported, "non-idle reset");
    dut.reset = 0;
    Clock(dut);
}

void Replay(Vfes_286 &dut, const std::string &path) {
    std::ifstream input(path);
    Require(input.good(), "cannot open capture table: " + path);
    unsigned nops = 0, loops = 0, reads = 0, writes = 0;
    unsigned opcode, index, cs, ip, al, cx, final_ip, final_al, final_cx;
    std::string line, hash, word;
    while (std::getline(input, line)) {
        if (line.empty() || line[0] == '#') continue;
        std::istringstream row(line);
        Require(bool(row >> std::hex >> opcode >> std::dec >> index >> hash >>
                     std::hex >> cs >> ip >> al >> cx >> final_ip >> final_al >> final_cx), "bad capture row");
        const auto label = hash + " (case " + std::to_string(index) + ")";
        Begin(dut, true, cs, ip, al, cx);
        unsigned previous_status = 0, previous_address = 0, previous_lanes = 0;
        unsigned t = 0;
        bool saw_halt = false;
        while (row >> word) {
            Require(word.size() == 13 && !saw_halt, "bad cycle in " + label);
            const auto context = label + " T=" + std::to_string(t++);
            const auto raw = std::stoull(word, nullptr, 16);
            const unsigned phase = (raw >> 48) & 15, stat = (raw >> 44) & 15;
            const unsigned addr = (raw >> 20) & 0xffffff, lanes = (raw >> 16) & 15;
            const unsigned data = raw & 0xffff;
            Require(dut.phase == phase, context + ": expected phase " + std::to_string(phase) +
                                        ", got " + std::to_string(dut.phase));
            Require(!dut.unsupported, context + ": unsupported instruction");
            if (phase == Ts) {
                Require(dut.status == stat && dut.address == addr &&
                        (stat == Halt || dut.lanes == lanes), context + ": status/address/lanes");
                previous_status = stat;
                previous_address = addr;
                previous_lanes = lanes;
                saw_halt = stat == Halt;
            }
            if (phase == Tc) {
                Require(dut.status == previous_status && dut.address == previous_address &&
                        dut.lanes == previous_lanes, context + ": changed latched bus descriptor");
                if (previous_status == Write)
                    Require(((dut.wdata ^ data) & LaneMask(previous_lanes)) == 0,
                            context + ": active write-data lane");
                dut.rdata = data;     // drive the actual recorded read response
            }
            dut.ready = phase == Tc; // recovered corpus has no wait states
            Clock(dut);
        }
        Require(saw_halt && dut.halted && dut.ip == final_ip && dut.al == final_al &&
                dut.cx == final_cx && dut.phase == Ti, label + ": final architectural state");
        if (opcode == 0x90) ++nops;
        else if (opcode == 0xe2) ++loops;
        else if (opcode == 0xe4) ++reads;
        else if (opcode == 0xe6) ++writes;
        else throw std::runtime_error("unknown capture opcode");
    }
    Require(nops == 16 && loops == 18 && reads == 21 && writes == 24, "missing or extra capture rows");
    std::cout << "PC286 native: 16 NOP, 18 LOOP, 21 IN 61h, 24 OUT 61h silicon captures match\n";
}

void WaitStates(Vfes_286 &dut) {
    // At FFFFF0: MOV AL,03 / OUT 61h,AL / IN AL,61h / NOP / HLT.
    const std::array<unsigned,4> rom {0x03b0, 0x61e6, 0x61e4, 0xf490};
    Begin(dut, false, 0, 0, 0);
    Require(dut.phase == Ts && dut.status == Code && dut.address == 0xfffff0 &&
            dut.lanes == 3, "high reset alias");
    unsigned waits = 0, wait_checks = 0, reads = 0, writes = 0;
    for (unsigned t = 0; t < 128; ++t) {
        const unsigned stat = dut.status, addr = dut.address, lanes = dut.lanes, data = dut.wdata;
        if (dut.phase == Ts) {
            waits = (stat == Read || stat == Write || addr == 0xfffff0) ? 2 : 0;
        }
        if (dut.phase != Tc) {
            // READY outside Tc cannot complete a transfer.
            dut.ready = 1;
            Clock(dut);
            if (stat == Halt && dut.halted) break;
            continue;
        }
        dut.ready = waits == 0;
        dut.rdata = 0xdead;
        if (waits != 0) {
            Clock(dut);
            Require(dut.phase == Tc && dut.status == stat && dut.address == addr &&
                    dut.lanes == lanes && dut.wdata == data, "READY wait lost descriptor");
            --waits;
            ++wait_checks;
            continue;
        }
        if (stat == Code)
            dut.rdata = addr >= 0xfffff0 && addr <= 0xfffff6 ? rom[(addr - 0xfffff0) / 2] : 0x9090;
        else {
            Require(addr == 0x61 && lanes == 2, "port B must use the upper lane");
            if (stat == Write) {
                Require(data == 0x0300, "MOV/OUT data or port write lane");
                ++writes;
            } else {
                Require(stat == Read, "unexpected data cycle");
                dut.rdata = 0xa5bc;
                ++reads;
            }
        }
        Clock(dut);
        Require(!dut.unsupported, "unexpected opcode in wait probe");
    }
    Require(dut.halted && dut.al == 0xa5 && dut.ip == 0xfff8 && reads == 1 && writes == 1 &&
            wait_checks == 6, "wait probe did not complete exactly once");
}

void WarmLoop(Vfes_286 &dut) {
    // MOV AL,03 / again: OUT 61h,AL / LOOP again / HLT. The target is
    // running code, not the sentinel HLT used by SingleStepTests.
    const std::array<unsigned,4> rom {0x03b0, 0x61e6, 0xfce2, 0x90f4};
    Begin(dut, true, 0, 0, 0, 4);
    unsigned writes = 0, revisits = 0;
    for (unsigned t = 0; t < 160 && !dut.halted; ++t) {
        dut.ready = 1;
        if (dut.phase == Ts && dut.status == Code && dut.address == 2) ++revisits;
        if (dut.phase == Tc) {
            if (dut.status == Code)
                dut.rdata = dut.address < 8 ? rom[dut.address / 2] : 0x9090;
            else {
                Require(dut.status == Write && dut.address == 0x61 && dut.lanes == 2 &&
                        dut.wdata == 0x0300, "warm loop issued unexpected I/O");
                ++writes;
            }
        }
        Clock(dut);
        Require(!dut.unsupported, "warm loop dispatched wrong-path bytes");
    }
    Require(dut.halted && dut.ip == 7 && dut.cx == 0 && writes == 4 && revisits == 4,
            "warm loop did not execute its exact iteration count");
}

void SegmentEndAndUnsupported(Vfes_286 &dut) {
    Begin(dut, true, 0x1000, 0xffff, 0);
    Require(dut.phase == Ts && dut.status == Code && dut.address == 0x1ffff &&
            dut.lanes == 2, "odd segment-end fetch should use only D15:D8");
    Clock(dut);
    dut.rdata = 0xf490; // HLT in the high byte, decoy NOP in the low byte.
    dut.ready = 1;
    Clock(dut);
    for (unsigned i = 0; i < 10 && !dut.halted; ++i) {
        Require(dut.phase == Ti, "prefetch crossed the CS limit");
        Clock(dut);
    }
    Require(dut.halted && dut.ip == 0, "odd-page HLT did not retire");

    Begin(dut, true, 0, 0, 0);
    dut.rdata = 0x900f;
    dut.ready = 1;
    for (unsigned i = 0; i < 20 && !dut.unsupported; ++i) Clock(dut);
    Require(dut.unsupported && !dut.halted && dut.ip == 0,
            "unsupported opcode must stop without committing");
}
} // namespace

int main(int argc, char **argv) {
    if (argc != 2) {
        std::cerr << "usage: Vfes_286 capture-table\n";
        return 2;
    }
    try {
        Vfes_286 dut;
        Replay(dut, argv[1]);
        WaitStates(dut);
        WarmLoop(dut);
        SegmentEndAndUnsupported(dut);
        dut.final();
        std::cout << "PC286 native: reset alias, READY waits, working loop, odd CS limit and unsupported-op stop PASS\n";
    } catch (const std::exception &error) {
        std::cerr << "PC286 native FAIL: " << error.what() << '\n';
        return 1;
    }
}
