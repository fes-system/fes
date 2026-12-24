// SPDX-License-Identifier: MIT
#include "Vfes_286.h"
#include <algorithm>
#include <array>
#include <bitset>
#include <charconv>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include "private_run.h"
#include <fstream>
#include <iomanip>
#include <iostream>
#include <iterator>
#include <vector>
#include <sstream>
#include <stdexcept>
#include <string>
#include <utility>
#include <string_view>

#ifdef FES_PC286_VGA
#include "native_audio.h"
#include "native_vga.h"
#endif

namespace {
constexpr unsigned Ti = 0, Ts = 1, Tc = 2;
constexpr unsigned Code = 0xd, Read = 9, Write = 0xa, Halt = 4, MemRead = 5, MemWrite = 6, Inta = 0;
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

using Registers = std::array<unsigned, 8>;

void BeginRegisters(Vfes_286 &dut, bool replay, unsigned cs, unsigned ip, const Registers &gpr,
                    unsigned flags, unsigned ds, unsigned ss, unsigned es) {
    dut.enable = 1;
    dut.hold = 0;
    dut.ready = 0;
    dut.intr = 0;
    dut.rdata = 0;
    dut.replay = replay;
    dut.replay_cs = cs;
    dut.replay_ip = ip;
    dut.replay_ds = ds;
    dut.replay_ss = ss;
    dut.replay_es = es;
    for (unsigned i = 0; i < 4; ++i) dut.replay_gpr[i] = gpr[2*i] | (gpr[2*i+1] << 16);
    dut.replay_flags = flags;
    dut.reset = 1;
    Clock(dut);
    Require(dut.phase == Ti && !dut.halted && !dut.unsupported, "non-idle reset");
    dut.reset = 0;
    Clock(dut);
}

void Begin(Vfes_286 &dut, bool replay, unsigned cs, unsigned ip, unsigned al,
           unsigned cx = 0, unsigned flags = 0) {
    BeginRegisters(dut, replay, cs, ip, {al, cx}, flags, 0, 0, 0);
}

enum class Suite {
    Basic, MovSample, MovFull, MovImmediate, Ports, PortSample,
    Branches, BranchSample, DosOps, DosSample, DivideFaults
};

void Replay(Vfes_286 &dut, const std::string &path, Suite suite = Suite::Basic) {
    const bool full_registers = suite != Suite::Basic;
    const bool port_suite = suite == Suite::Ports || suite == Suite::PortSample;
    const bool branch_suite = suite == Suite::Branches || suite == Suite::BranchSample;
    const bool divide_faults = suite == Suite::DivideFaults;
    const bool dos_suite = suite == Suite::DosOps || suite == Suite::DosSample || divide_faults;
    std::array<unsigned, 256> dos{};
    std::ifstream input(path);
    Require(input.good(), "cannot open capture table: " + path);
    unsigned nops = 0, loops = 0, reads = 0, writes = 0, jnes = 0, jes = 0, unary_words = 0, compares = 0;
    unsigned short_jumps = 0, cases = 0, mismatches = 0, idle_only = 0;
    std::array<unsigned, 8> accumulator{};
    unsigned inc_cx = 0, dec_cx = 0, mov_al = 0, mov_cx = 0;
    unsigned opcode, index, cs, ip, flags, final_ip, final_al, final_cx, final_flags;
    std::array<unsigned, 4> moves{};
    std::array<unsigned, 8> immediate{};
    std::array<unsigned, 12> ports{};
    std::array<unsigned, 256> branches{};
    std::string line, hash, word;
    while (std::getline(input, line)) {
        if (line.empty() || line[0] == '#') continue;
        std::istringstream row(line);
        Registers initial{}, expected{};
        unsigned ds = 0, ss = 0, es = 0;
        Require(bool(row >> std::hex >> opcode >> std::dec >> index >> hash >> std::hex >> cs >> ip),
                "bad capture row");
        unsigned final_cs = cs;
        if (full_registers) {
            if (dos_suite)
                Require(opcode < dos.size(), "invalid DOS opcode");
            else if (branch_suite)
                Require((opcode >= 0x70 && opcode <= 0x7f && opcode != 0x74 && opcode != 0x75) ||
                        opcode == 0xe0 || opcode == 0xe1 || opcode == 0xe3, "expected held-out branch");
            else if (port_suite)
                Require(opcode == 0xe5 || opcode == 0xe7 || (opcode >= 0xec && opcode <= 0xef), "expected I/O");
            else if (suite == Suite::MovImmediate)
                Require(opcode >= 0xb8 && opcode <= 0xbf && opcode != 0xb9, "expected held-out MOV r16,imm16");
            else Require(opcode >= 0x88 && opcode <= 0x8b, "expected MOV r/m");
            row >> flags >> ds >> ss >> es;
            for (auto &reg : initial) row >> reg;
            row >> final_ip >> final_flags;
            for (auto &reg : expected) row >> reg;
            if (divide_faults) row >> final_cs;
            final_al = expected[0] & 255;
            final_cx = expected[1];
        } else row >> initial[0] >> initial[1] >> flags >> final_ip >> final_al >> final_cx >> final_flags;
        Require(bool(row), "bad register image");
        const auto label = hash + " (case " + std::to_string(index) + ")";
        std::string extra_idle;
        try {
            BeginRegisters(dut, true, cs, ip, initial, flags, ds, ss, es);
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
                // Once a mismatch is known, diagnose whether the rest of
                // the bus trace and all architectural checks agree after
                // one extra idle clock. This row still fails the replay.
                if (extra_idle.empty() && phase == Ts && dut.phase == Ti) {
                    extra_idle = context;
                    dut.ready = 0;
                    Clock(dut);
                }
                Require(dut.phase == phase, context + ": expected phase " + std::to_string(phase) +
                                            ", got " + std::to_string(dut.phase));
                Require(!dut.unsupported, context + ": unsupported instruction");
                if (phase == Ts) {
                    // The 80C286 uses A1 to distinguish HALT from shutdown.
                    const bool address_matches = stat == Halt ? (dut.address & 2) == (addr & 2) :
                                                                   dut.address == addr;
                    Require(dut.status == stat && address_matches &&
                            (stat == Halt || dut.lanes == lanes), context + ": status/address/lanes");
                    previous_status = stat;
                    previous_address = addr;
                    previous_lanes = lanes;
                    saw_halt = stat == Halt;
                }
                if (phase == Tc) {
                    Require(dut.status == previous_status && dut.address == previous_address &&
                            dut.lanes == previous_lanes, context + ": changed latched bus descriptor");
                    if (previous_status == Write || previous_status == MemWrite)
                        Require(((dut.wdata ^ data) & LaneMask(previous_lanes)) == 0,
                                context + ": active write-data lane");
                    dut.rdata = data;     // drive the actual recorded read response
                }
                dut.ready = phase == Tc; // recovered corpus has no wait states
                Clock(dut);
            }
            Require(saw_halt && dut.halted && dut.ip == final_ip && dut.al == final_al &&
                    dut.cx == final_cx && dut.phase == Ti, label + ": final architectural state");
            if (divide_faults)
                Require(dut.cs == final_cs, label + ": divide-error handler segment");
            if (full_registers)
                for (unsigned i = 0; i < 4; ++i)
                    Require(dut.register_image[i] == (expected[2*i] | (expected[2*i+1] << 16)),
                            label + ": final registers");
            constexpr unsigned status_flags = 0x08d5; // OF, SF, ZF, AF, PF, CF
            const unsigned mask = dos_suite ? 0xffff : status_flags;
            Require(((dut.flags ^ final_flags) & mask) == 0, label + ": final flags");
            if (!extra_idle.empty()) {
                ++idle_only;
                throw std::runtime_error(std::exchange(extra_idle, "") + ": one extra Ti before Ts, remainder matched");
            }
        } catch (const std::runtime_error &error) {
            // Begin resets the CPU independently for each hardware capture.
            ++mismatches;
            // Preserve the first difference even if a later check fails.
            if (!extra_idle.empty()) std::cerr << "also extra Ti before Ts " << extra_idle << '\n';
            std::cerr << "opcode " << std::hex << opcode << std::dec << " " << error.what() << '\n';
        }
        ++cases;
        if (dos_suite) ++dos[opcode];
        else if (branch_suite) ++branches[opcode];
        else if (port_suite) ++ports[opcode - 0xe4];
        else if (suite == Suite::MovImmediate) ++immediate[opcode - 0xb8];
        else if (full_registers) ++moves[opcode - 0x88];
        else if (opcode == 0x90) ++nops;
        else if (opcode == 0xe2) ++loops;
        else if (opcode == 0xe4) ++reads;
        else if (opcode == 0xe6) ++writes;
        else if (opcode == 0x74) ++jes;
        else if (opcode == 0x75) ++jnes;
        else if (opcode == 0xff) ++unary_words;
        else if (opcode == 0x83) ++compares;
        else if (opcode == 0xeb) ++short_jumps;
        else if (opcode == 0x41) ++inc_cx;
        else if (opcode == 0x49) ++dec_cx;
        else if (opcode == 0xb0) ++mov_al;
        else if (opcode == 0xb9) ++mov_cx;
        else if (opcode < 0x40 && (opcode & 7) == 4) ++accumulator[opcode >> 3];
        else throw std::runtime_error("unknown capture opcode");
    }
    if (divide_faults) {
        std::array<unsigned, 256> expected{};
        expected[0xd4] = 11;
        expected[0xf6] = 4939;
        expected[0xf7] = 5115;
        Require(dos == expected, "missing or extra divide-error captures");
    } else if (dos_suite) {
        std::array<unsigned, 256> expected{};
        const auto count = [suite](unsigned sample, unsigned full) { return suite == Suite::DosSample ? sample : full; };
        for (unsigned op : {0x27,0x2f,0x37,0x3f}) expected[op] = count(10, 5000);
        expected[0x60] = count(3, 4853);
        expected[0x61] = count(3, 4831);
        expected[0x69] = count(8, 3950);
        expected[0x6b] = count(8, 3946);
        expected[0x6c] = count(14, 1652);
        expected[0x6d] = count(14, 1559);
        expected[0x6e] = count(14, 1652);
        expected[0x6f] = count(14, 1563);
        expected[0x9b] = count(1, 5000);
        expected[0x9c] = count(2, 4847);
        expected[0x9d] = count(2, 4850);
        expected[0xc8] = count(16, 3959);
        expected[0xc9] = count(2, 3769);
        expected[0xd4] = count(5, 4834);
        expected[0xd5] = count(6, 4845);
        expected[0xd7] = count(10, 4379);
        expected[0xd8] = count(8, 3927);
        expected[0xf6] = count(32, 11391);
        expected[0xf7] = count(32, 11100);
        Require(dos == expected, "missing or extra DOS opcode captures");
    } else if (branch_suite) {
        const auto count = [suite](unsigned full) { return suite == Suite::BranchSample ? 2u : full; };
        for (unsigned i = 0x70; i <= 0x7f; ++i)
            Require(branches[i] == (i == 0x74 || i == 0x75 ? 0u : count(5000)), "missing or extra Jcc captures");
        Require(branches[0xe0] == count(4849) && branches[0xe1] == count(4846) && branches[0xe3] == count(4847),
                "missing or extra LOOPcc or JCXZ captures");
    } else if (port_suite) {
        const std::array<unsigned, 12> expected{0, 4853, 0, 4846, 0, 0, 0, 0, 4846, 4852, 4847, 4847};
        const std::array<unsigned, 12> sample{0, 2, 0, 2, 0, 0, 0, 0, 3, 3, 3, 3};
        Require(ports == (suite == Suite::Ports ? expected : sample), "missing or extra port captures");
    } else if (suite == Suite::MovImmediate) {
        for (unsigned i = 0; i < immediate.size(); ++i)
            Require(immediate[i] == (i == 1 ? 0u : 5000u), "missing or extra MOV immediate captures");
    } else if (full_registers) {
        const std::array<unsigned, 4> sample{30, 30, 30, 30}, full{4391, 4370, 4391, 4358};
        Require(moves == (suite == Suite::MovFull ? full : sample), "missing or extra MOV captures");
    } else {
        const bool sweep = nops == 1000;
        const bool full = sweep || accumulator[0] == 5000;
        Require(inc_cx == (sweep ? 1000u : 16u) && dec_cx == inc_cx &&
                mov_al == (sweep ? 5000u : 16u) && mov_cx == mov_al, "missing or extra register captures");
        const std::array<unsigned, 8> compact{16, 13, 16, 16, 13, 16, 16, 16};
        for (unsigned i = 0; i < accumulator.size(); ++i)
            Require(accumulator[i] == (full ? 5000 : compact[i]), "missing or extra AL captures");
        if (sweep)
            Require(short_jumps == 3964 && loops == 4848 && reads == 4847 && writes == 4847 &&
                    jnes == 5000 && jes == 5000 && unary_words == 448 && compares == 109,
                    "missing or extra sweep rows");
        else
            Require(short_jumps == 16 && nops == 16 && loops == 18 && reads == 44 && writes == 52 &&
                    jnes == 20 && jes == 28 && unary_words == 447 && compares == 109,
                    "missing or extra capture rows");
    }
    std::cout << "PC286 native: " << cases - mismatches << "/" << cases
              << " silicon captures match, " << mismatches << " differences\n";
    if (mismatches)
        std::cerr << "PC286 native: " << idle_only << " differ by exactly one extra Ti in RTL\n";
    Require(!mismatches, "hardware replay differences");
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

void PortWidths(Vfes_286 &dut) {
    const uint8_t program[] = {
        0xb8,0xb7,0xa6, // MOV AX,a6b7h
        0xe7,0x42,      // OUT 42h,AX, aligned immediate
        0xba,0xc4,0x03, // MOV DX,3c4h
        0xef,           // OUT DX,AX, aligned DX
        0xed,           // IN AX,DX
        0x42,           // INC DX -> 3c5h
        0xef,           // OUT DX,AX, split across the next port
        0xed,           // IN AX,DX, split
        0xee,           // OUT DX,AL
        0xec,           // IN AL,DX, AH unchanged
        0xe7,0x40,      // OUT 40h,AX
        0xe5,0x40,      // IN AX,40h
        0xf4,
    };
    struct Transfer { unsigned status, addr, lanes, value; };
    const Transfer expected[] = {
        {Write,0x42,3,0xa6b7},
        {Write,0x3c4,3,0xa6b7},{Read,0x3c4,3,0x55cc},
        {Write,0x3c5,2,0xcc00},{Write,0x3c6,1,0x0055},
        {Read,0x3c5,2,0xb400},{Read,0x3c6,1,0x0038},
        {Write,0x3c5,2,0xb400},{Read,0x3c5,2,0x9900},
        {Write,0x40,3,0x3899},{Read,0x40,3,0x2345},
    };
    Begin(dut, true, 0, 0, 0);
    const auto byte_at = [&](unsigned a) -> unsigned { return a < sizeof(program) ? program[a] : 0xcc; };
    unsigned transfer = 0, waits = 0, wait_checks = 0;
    for (unsigned i = 0; i < 256 && !dut.halted && !dut.unsupported; ++i) {
        const unsigned status = dut.status, addr = dut.address, lanes = dut.lanes, data = dut.wdata;
        const bool port = status == Read || status == Write;
        if (dut.phase == Ts && port) waits = 2;
        dut.ready = dut.phase == Tc && (!port || waits == 0);
        const unsigned even = addr & ~1u;
        dut.rdata = byte_at(even) | (byte_at(even + 1) << 8);
        if (dut.phase == Tc && port) {
            Require(transfer < std::size(expected), "extra I/O beat");
            const auto &e = expected[transfer];
            Require(status == e.status && addr == e.addr && lanes == e.lanes &&
                    (status != Write || (data & LaneMask(lanes)) == e.value),
                    "I/O operand address, byte lanes or write value");
            dut.rdata = e.value;
            if (waits) {
                --waits;
                ++wait_checks;
                Clock(dut);
                Require(dut.phase == Tc && dut.status == status && dut.address == addr &&
                        dut.lanes == lanes && dut.wdata == data, "READY wait lost the I/O descriptor");
                continue;
            }
            ++transfer;
        }
        Clock(dut);
    }
    Require(dut.halted && dut.ip == sizeof(program) && dut.al == 0x45 &&
            transfer == std::size(expected) && wait_checks == 2 * transfer,
            "I/O word/byte and register/immediate program did not retire correctly");
}

void WarmPortB(Vfes_286 &dut) {
    // IN/OR/OUT followed by IN/AND/OUT and the short jump over the
    // alternate six-byte path. Issue the actual instructions without
    // restarting the CPU between bus cycles.
    constexpr uint8_t program[] = {
        0xe4,0x61,0x0c,0x03,0xe6,0x61,
        0xe4,0x61,0x24,0xfc,0xe6,0x61,0xeb,0x06,
        0xe4,0x61,0x0c,0x03,0xe6,0x61,0xf4,
    };
    // Include both CPU alignments of a NEAT byte command. Keep
    // memory at zero waits and vary I/O response time independently.
    for (unsigned waits : {0, 1, 4, 8, 11, 12}) {
        for (unsigned ip : {0x100, 0x101}) {
            Begin(dut, true, 0, ip, 0);
            const auto byte_at = [&](unsigned a) -> unsigned {
                return a - ip < sizeof(program) ? program[a - ip] : 0x90;
            };
            unsigned read_at = 0, transfers = 0, port = 0xa0, pending = 0;
            for (unsigned t = 0; t < 128 && !dut.halted && !dut.unsupported; ++t) {
                if (dut.phase == Ts && (dut.status == Read || dut.status == Write))
                    pending = waits;
                dut.ready = dut.phase == Tc && !pending;
                if (dut.phase == Tc && pending) --pending;
                if (dut.ready) {
                    unsigned a = dut.address & ~1u;
                    if (dut.status == Code) {
                        dut.rdata = byte_at(a) | (byte_at(a + 1) << 8);
                    } else {
                        Require(dut.address == 0x61 && dut.lanes == 2 &&
                                dut.status == (transfers % 2 ? Write : Read), "warm port B transfer");
                        if (dut.status == Read) {
                            read_at = t;
                            dut.rdata = port << 8;
                        } else {
                            port = dut.wdata >> 8;
                            Require(port == (transfers == 1 ? 0xa3 : 0xa0), "warm port B mask");
                            // The first path collides with prefetch. Count from
                            // the completed IN, so only OUT waits add to this gap.
                            Require(t - read_at == (transfers == 1 ? 10 : 9) + waits,
                                    "warm port B interval");
                        }
                        ++transfers;
                    }
                }
                Clock(dut);
            }
            Require(dut.halted && dut.ip == ip + sizeof(program) && transfers == 4,
                    "warm port B sequence or short jump");
        }
    }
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

struct Beat {
    unsigned tick, status, addr, lanes;
};

struct DiagnosticDevices {
    static constexpr unsigned SectorSize = 512, SectorsPerTrack = 9, Heads = 2;
    std::vector<uint8_t> image, fixed_image;
    std::string console, vga_debug;
    std::array<unsigned,4> chs {};
    unsigned request_function = 0, request_count = 0, valid = 0;
    unsigned lba = 0, cursor = 0, transfer_size = 0, requests = 0;
    unsigned fixed_cylinders = 0, fixed_heads = 0, fixed_spt = 0, fixed_requests = 0;
    unsigned fixed_writes = 0;
    unsigned cmos_index = 0xff;
    std::array<std::pair<unsigned,uint8_t>,8> cmos {{
        {0x00,0x00},{0x02,0x00},{0x04,0x12},{0x07,0x26},
        {0x08,0x10},{0x09,0x26},{0x0b,0x02},{0x32,0x20},
    }};

    uint8_t &CmosByte() {
        for (auto &[index, value] : cmos)
            if (index == cmos_index) return value;
        throw std::runtime_error("unimplemented CMOS fixture register " + std::to_string(cmos_index));
    }

    void AttachFixedDisk(const std::string &path) {
        // Guest writes stay in this simulation's private copy.
        std::ifstream input(path, std::ios::binary);
        Require(input.good(), "cannot open private fixed disk image");
        fixed_image.assign(std::istreambuf_iterator<char>(input), {});
        Require(fixed_image.size() >= 512 && fixed_image.size() % 512 == 0 &&
                fixed_image[510] == 0x55 && fixed_image[511] == 0xaa, "fixed disk has no MBR");
        const auto get16 = [&](size_t offset) {
            return fixed_image[offset] | (unsigned(fixed_image[offset + 1]) << 8);
        };
        const unsigned partition = get16(454) | (get16(456) << 16);
        const auto sectors = fixed_image.size() / SectorSize;
        Require(partition && partition < sectors, "first fixed disk partition is outside the image");
        const size_t vbr = size_t(partition) * SectorSize;
        fixed_spt = get16(vbr + 24);
        fixed_heads = get16(vbr + 26);
        Require(fixed_spt && fixed_spt <= 63 && fixed_heads && fixed_heads <= 256,
                "fixed disk BPB does not specify CHS geometry");
        fixed_cylinders = unsigned(sectors / (fixed_heads * fixed_spt));
        Require(fixed_cylinders && fixed_cylinders <= 1024 &&
                fixed_cylinders * fixed_heads * fixed_spt == sectors,
                "fixed disk does not fit its BIOS CHS geometry");
    }

    void WritePort(unsigned port, unsigned value) {
        if (port == 0x70) {
            cmos_index = value & 0x7f;
        } else if (port == 0x71) {
            CmosByte() = uint8_t(value);
        } else if (port == 0xe9) {
            console += char(value);
        } else if (port == 0x500) {
            vga_debug += char(value);
        } else if (port == 0xe5) {
            request_count = value;
            valid |= 0x10;
        } else if (port == 0xe6) {
            request_function = value;
            valid |= 0x20;
        } else if (port == 0xe4) {
            Require(request_function == 3 && chs[3] == 0x80 && cursor < transfer_size,
                    "write without a pending fixed disk byte");
            fixed_image[lba * SectorSize + cursor++] = uint8_t(value);
        } else {
            if (port < 0xe0 || port > 0xe3) {
                std::ostringstream error;
                error << "unexpected diagnostic port write " << std::hex << port << "h, value " << value << 'h';
                throw std::runtime_error(error.str());
            }
            const auto part = port - 0xe0;
            chs[part] = value;
            valid |= 1u << part;
            if (part != 3) return;
            const bool fixed = chs[3] == 0x80 && !fixed_image.empty();
            const unsigned heads = fixed ? fixed_heads : Heads;
            const unsigned spt = fixed ? fixed_spt : SectorsPerTrack;
            const auto &media = fixed ? fixed_image : image;
            const bool reading = request_function == 2;
            Require(valid == 0x3f && (reading || (request_function == 3 && fixed)) &&
                    request_count > 0 && request_count <= 127 &&
                    chs[2] < heads && (chs[3] == 0 || fixed) && cursor == transfer_size,
                    "invalid or overlapping diagnostic disk request");
            const unsigned sector = chs[1] & 63;
            const unsigned track = chs[0] | ((chs[1] & 0xc0) << 2);
            Require(sector && sector <= spt, "invalid disk sector");
            lba = (track * heads + chs[2]) * spt + sector - 1;
            Require(lba + request_count <= media.size() / SectorSize, "disk transfer exceeded its image");
            cursor = 0;
            transfer_size = request_count * SectorSize;
            valid = 0;
            if (reading) {
                ++requests;
                if (fixed) ++fixed_requests;
            } else ++fixed_writes;
        }
    }

    uint8_t ReadPort(unsigned port) {
        if (port == 0x71) return CmosByte();
        if (fixed_cylinders) {
            if (port == 0xe7) return uint8_t(fixed_cylinders - 1);
            if (port == 0xe8) return uint8_t((((fixed_cylinders - 1) >> 2) & 0xc0) | fixed_spt);
            if (port == 0xea) return uint8_t(fixed_heads - 1);
            if (port >= 0xf8 && port <= 0xfb) {
                constexpr unsigned shifts[] = {16,24,0,8};
                return uint8_t((fixed_image.size() / SectorSize) >> shifts[port - 0xf8]);
            }
        }
        if (port != 0xe4) {
            std::ostringstream error;
            error << "unexpected diagnostic port read " << std::hex << port << 'h';
            throw std::runtime_error(error.str());
        }
        Require(request_function == 2 && cursor < transfer_size, "read without a pending disk byte");
        return (chs[3] == 0x80 ? fixed_image : image)[lba * SectorSize + cursor++];
    }
};

// Only an addressable ROM and RAM fixture. READY and byte enables pass
// through the real BIU; the fixture cannot perform a CPU instruction.
struct Memory {
    std::vector<uint8_t> bytes = std::vector<uint8_t>(1 << 24, 0xcc);
    std::vector<Beat> operands;
    unsigned tick = 0, waits = 0, writes = 0, last_port = 0, last_io = 0;
    unsigned last_low_read = 0;
    unsigned data_waits = 0, code_waits = 0;
    unsigned extended_write_end = 0;
    bool record_operands = true;
    DiagnosticDevices *devices = nullptr;
#ifdef FES_PC286_VGA
    NativeVga *vga = nullptr;
    NativeAudio *audio = nullptr;
    bool use_at_timer = false;
    static constexpr unsigned ExtendedEnd = 4 << 20;
    unsigned ram_waits = 0;
    uint64_t ram_wait_clocks = 0;
    uint16_t move_offset = 0, move_segment = 0;
    uint8_t move_status = 0;
    unsigned extended_moves = 0;

    uint8_t MoveExtended(unsigned words) {
        // INT 15h/AH=87h supplies 286 source and destination descriptors
        // at ES:SI + 10h and 18h. The diagnostic BIOS performs the copy
        // with A20 internally enabled, independently of the guest gate.
        const unsigned table = (unsigned(move_segment) << 4) + move_offset;
        const unsigned length = words * 2;
        const auto in_ram = [](unsigned base, unsigned size) {
            return (base < 0xa0000 && size <= 0xa0000 - base) ||
                   (base >= 0x100000 && base < ExtendedEnd && size <= ExtendedEnd - base);
        };
        if (!in_ram(table, 32) || length > 65536) return 2;
        unsigned linear[2];
        for (unsigned index = 0; index < 2; ++index) {
            const auto *descriptor = &bytes[table + 16 + 8 * index];
            const unsigned limit = descriptor[0] | (unsigned(descriptor[1]) << 8);
            linear[index] = descriptor[2] | (unsigned(descriptor[3]) << 8) | (unsigned(descriptor[4]) << 16);
            if (length > limit + 1 || !in_ram(linear[index], length)) return 2;
        }
        std::memmove(&bytes[linear[1]], &bytes[linear[0]], length);
        ++extended_moves;
        return 0;
    }
#endif
    uint64_t timer_phase = 0;
    bool timer_pending = false;

    bool TryQueueBiosKey(uint16_t key) {
        const unsigned tail = bytes[0x41c] | (unsigned(bytes[0x41d]) << 8);
        const unsigned next = tail == 0x3c ? 0x1e : tail + 2;
        const unsigned head = bytes[0x41a] | (unsigned(bytes[0x41b]) << 8);
        Require(tail >= 0x1e && tail <= 0x3c && !(tail & 1) &&
                head >= 0x1e && head <= 0x3c && !(head & 1), "invalid BIOS keyboard ring");
        if (next == head) return false;
        bytes[0x400 + tail] = uint8_t(key);
        bytes[0x401 + tail] = uint8_t(key >> 8);
        bytes[0x41c] = uint8_t(next);
        bytes[0x41d] = 0;
        return true;
    }

    void QueueBiosKey(uint16_t key) {
        Require(TryQueueBiosKey(key), "BIOS keyboard fixture ring is full");
    }

    void TickBiosTimer(bool interruptible) {
        // Model the effect of the BIOS IRQ0 handler during boot, not the
        // actual PIT/PIC or CPU interrupt-acknowledge time. Its accumulator
        // is on the nominal guest clock, independent of host runtime.
        constexpr uint64_t tick_period = 12'000'000ull * 12 * 65'536;
        timer_phase += 14'318'180;
        if (timer_phase >= tick_period) {
            timer_phase -= tick_period;
            timer_pending = true;
        }
        if (!timer_pending || !interruptible) return;
        timer_pending = false;
        uint32_t count = 0;
        for (unsigned i = 0; i < 4; ++i) count |= uint32_t(bytes[0x46c + i]) << (8 * i);
        if (++count == 0x1800b0) {
            count = 0;
            ++bytes[0x470];
        }
        for (unsigned i = 0; i < 4; ++i) bytes[0x46c + i] = uint8_t(count >> (8 * i));
    }

    void Step(Vfes_286 &dut) {
        if (devices
#ifdef FES_PC286_VGA
            && !use_at_timer
#endif
        ) TickBiosTimer(dut.flags & 0x200);
        const unsigned status = dut.status, bus_addr = dut.address, lanes = dut.lanes;
        const bool data = status == MemRead || status == MemWrite;
        const bool memory = data || status == Code;
        unsigned addr = bus_addr;
#ifdef FES_PC286_VGA
        // The high reset BIOS alias is decoded separately from RAM.
        if (memory && addr < 0xff0000 && audio && !audio->A20Enabled()) addr &= ~0x100000u;
        const bool ram = addr < 0xa0000 || (addr >= 0x100000 && addr < ExtendedEnd);
#endif
        const unsigned word = addr & ~1u;
#ifdef FES_PC286_VGA
        if (audio) {
            const bool audio_port = (status == Read || status == Write) && NativeAudio::IsPort(addr);
            if (dut.phase == Ts && audio_port)
                audio->Start(status == Write, addr, lanes, dut.wdata, tick);
            if (dut.phase == Ts && status == Inta) audio->StartAck();
            audio->AdvanceGuestClock(tick);
            if (use_at_timer) dut.intr = audio->Intr();
            if (dut.phase == Tc && status == Inta) {
                if (vga) vga->AdvanceGuestClock();
                dut.ready = 1;
                dut.rdata = lanes == 1 ? audio->Vector() : 0xffff;
                Clock(dut);
                if (dut.phase != Tc) audio->EndAck(lanes == 1);
                ++tick;
                return;
            }
            if (dut.phase == Tc && audio_port) {
                if (vga) vga->AdvanceGuestClock();
                dut.ready = audio->Ready();
                if (dut.ready) dut.rdata = audio->Take();
                Clock(dut);
                ++tick;
                return;
            }
        }
        if (vga) {
            const bool vga_memory = (data || status == Code) && NativeVga::IsMemory(addr);
            const bool vga_port = (status == Read || status == Write) && NativeVga::IsPort(addr);
            if (dut.phase == Ts && (vga_memory || vga_port))
                vga->Start(vga_memory, status == Write || status == MemWrite, addr, lanes, dut.wdata);
            vga->AdvanceGuestClock();
            if (dut.phase == Tc && (vga_memory || vga_port)) {
                dut.ready = vga->Ready();
                if (dut.ready) dut.rdata = vga->Take();
                Clock(dut);
                ++tick;
                return;
            }
        }
#endif
        if (dut.phase == Ts && memory) {
            if (data && record_operands) operands.push_back({tick, status, addr, lanes});
            waits = data ? data_waits : code_waits;
#ifdef FES_PC286_VGA
            // Select RAM after A20 translation. The VGA, ROM and I/O paths
            // have their own timing.
            if (ram) waits += ram_waits;
#endif
        }
        dut.ready = dut.phase == Tc && (!memory || waits == 0);
        dut.rdata = 0xdead;
        if (dut.phase == Tc && memory && waits != 0) {
#ifdef FES_PC286_VGA
            if (ram && ram_waits) ++ram_wait_clocks;
#endif
            --waits;
            const auto payload = dut.wdata;
            Clock(dut);
            Require(dut.phase == Tc && dut.status == status && dut.address == bus_addr &&
                    dut.lanes == lanes && dut.wdata == payload, "memory READY wait changed the transfer");
        } else {
            if (dut.ready) {
                if (status == MemWrite) {
                    Require(word < 0xf0000 || (word >= 0x100000 && word < extended_write_end)
#ifdef FES_PC286_VGA
                            || (use_at_timer && word >= 0x100000 && word < ExtendedEnd)
#endif
                            , "guest wrote outside fixture RAM");
                    if (lanes & 1) bytes[word] = uint8_t(dut.wdata);
                    if (lanes & 2) bytes[word + 1] = uint8_t(dut.wdata >> 8);
                } else if (status == Code || status == MemRead) {
                    dut.rdata = bytes[word] | (unsigned(bytes[word + 1]) << 8);
                    if (status == MemRead && addr < 0x400) last_low_read = addr;
                } else if (status == Write) {
#ifdef FES_PC286_VGA
                    if (use_at_timer && lanes == 3 && addr >= 0xd0 && addr <= 0xd4) {
                        if (addr == 0xd0) move_offset = dut.wdata;
                        if (addr == 0xd2) move_segment = dut.wdata;
                        if (addr == 0xd4) move_status = MoveExtended(dut.wdata);
                        Clock(dut);
                        ++tick;
                        return;
                    }
#endif
                    ++writes;
                    last_port = addr;
                    last_io = addr & 1 ? dut.wdata >> 8 : dut.wdata & 255;
                    if (devices) devices->WritePort(last_port, last_io);
                } else if (status == Read && devices) {
                    last_port = addr;
                    last_io = 0;
                    const unsigned value =
#ifdef FES_PC286_VGA
                        use_at_timer && addr == 0xd6 ? move_status :
#endif
                        devices->ReadPort(addr);
                    dut.rdata = lanes == 2 ? value << 8 : value;
                } else throw std::runtime_error("unexpected bus cycle in boot fixture");
            }
            Clock(dut);
        }
        ++tick;
    }
};

// Intel 210760-002 figs. 3-63..65 and Harris 80C286 fig. 29. Present
// HOLD before the last two Tc states. A trailing Ti separates Tc from
// the grant, and the first new Ts starts one clock after HLDA falls.
void HoldEdges(Vfes_286 &dut) {
    Begin(dut, true, 0, 0, 0);
    Require(dut.phase == Ts && dut.status == Code, "missing initial fetch");
    Clock(dut);
    dut.hold = 1;
    dut.eval();
    Require(dut.phase == Tc && !dut.hlda, "HOLD preempted Tc");
    Clock(dut);
    Require(dut.phase == Tc && !dut.hlda, "HOLD preempted READY wait");
    dut.rdata = 0x9090;
    dut.ready = 1;
    Clock(dut);
    Require(dut.phase == Ti && !dut.hlda, "missing Ti before Th");
    dut.ready = 0;
    Clock(dut);
    Require(dut.phase == Ti && dut.hlda, "grant not active after Ti");
    dut.hold = 0;
    Clock(dut);
    Require(dut.phase == Ti && dut.hlda, "early HLDA release");
    Clock(dut);
    Require(dut.phase == Ti && !dut.hlda, "expected quiet release clock");
    Clock(dut);
    Require(dut.phase == Ts && dut.status == Code && dut.address == 2, "lost fetch after Th");
}

// Hold for eight sampled grant clocks, then check both trailing clocks.
// The request may arrive during the last HALT notification.
struct BusHold {
    unsigned offset, clocks = 0;
    bool Pending() const { return offset && clocks < 10; }
    void Drive(Vfes_286 &dut, unsigned tick) {
        dut.hold = offset && tick >= offset && clocks < 8;
        dut.eval();
        if (dut.hlda) {
            Require(offset && tick >= offset + 3 && dut.phase == Ti && clocks < 10,
                    "invalid HOLD acknowledgement");
            ++clocks;
        } else Require(!clocks || clocks == 10, "interrupted HOLD grant");
    }
};

// A queued store can retire before its last READY. Exercise back-to-back
// stores, immediate readback, both default segments and an override.
// Vary HOLD across every cycle, including either half of the split word.
void QueuedMoves(Vfes_286 &dut) {
    constexpr uint8_t body[]{
        0x89,0x40,0x01,           // MOV [BX+SI+1],AX
        0x89,0x48,0x03,           // MOV [BX+SI+3],CX
        0x8b,0x90,0x01,0x00,      // MOV DX,[BX+SI+1] with disp16
        0x26,0x89,0x50,0x04,      // MOV ES:[BX+SI+4],DX
        0x8b,0x40,0x03,           // MOV AX,[BX+SI+3]
        0x88,0x6b,0x01,           // MOV [BP+DI+1],CH
        0x8a,0x7b,0x01,           // MOV BH,[BP+DI+1]
        0xf4
    };
    constexpr unsigned addresses[]{0x1151,0x1152,0x1153,0x1154,0x1151,0x1152,
                                   0x2154,0x1153,0x1154,0x3155,0x3155};
    Memory mem;
    unsigned runs = 0;
    for (unsigned parity : {0u, 1u}) for (unsigned waits : {0u, 1u, 3u}) {
        mem.code_waits = waits;
        mem.data_waits = waits;
        std::copy(std::begin(body), std::end(body), mem.bytes.begin() + parity);
        unsigned baseline = 0;
        for (unsigned offset = 0; offset <= baseline; ++offset) {
            BeginRegisters(dut, true, 0, parity, {0x5aa5,0x3241,0,0x120,0,0x140,0x30,0x14},
                           0, 0x100, 0x300, 0x200);
            for (unsigned addr : addresses) mem.bytes[addr] = 0;
            mem.bytes[0x2155] = 0;
            mem.tick = 0;
            mem.operands.clear();
            BusHold request{offset};
            while (mem.tick < 256 && (!dut.halted || request.Pending()) && !dut.unsupported) {
                request.Drive(dut, mem.tick);
                if (dut.hlda) {
                    const auto n = mem.operands.size();
                    Require(n != 1 && n != 3 && n != 5 && n != 8, "HOLD split a MOV word");
                }
                mem.Step(dut);
            }
            Require(dut.halted && !dut.unsupported && dut.ip == parity + sizeof(body) &&
                    dut.register_image[0] == 0x32413241 && dut.register_image[1] == 0x32205aa5 &&
                    mem.bytes[0x2154] == 0xa5 && mem.bytes[0x2155] == 0x5a &&
                    mem.bytes[0x3155] == 0x32, "queued MOV state");
            Require(mem.operands.size() == std::size(addresses), "queued MOV beat count");
            for (unsigned i = 0; i < mem.operands.size(); ++i) {
                const auto &beat = mem.operands[i];
                const bool write = i < 4 || i == 6 || i == 9;
                Require(beat.addr == addresses[i] && beat.status == (write ? MemWrite : MemRead) &&
                        beat.lanes == (i == 6 ? 3u : 1u << (addresses[i] & 1)), "queued MOV beat");
            }
            if (!offset) baseline = mem.tick - 1;
            else Require(!request.Pending(), "missing MOV bus grant");
            ++runs;
        }
    }
    std::cout << "PC286 native: " << runs << " queued MOV alignment, READY and HOLD cases PASS\n";
}

// A retiring MOV must release the operand latch before XLAT reads it.
// Check offset wrap, unsigned AL, a CS table and a return to DS:FFFF.
void QueuedXlat(Vfes_286 &dut) {
    constexpr uint8_t body[]{
        0x88,0x16,0x01,0x00,      // MOV [0001h],DL
        0xd7,                     // XLAT, FF80h + 81h
        0x2e,0xd7,                // CS:XLAT, FF80h + FEh
        0xd7,                     // XLAT, FF80h + 7Fh
        0xf4
    };
    constexpr unsigned addresses[]{0x2001,0x2001,0x7e,0x11fff};
    Memory mem;
    mem.bytes[0x7e] = 0x7f;
    mem.bytes[0x11fff] = 0x42;
    for (unsigned parity : {0u, 1u}) for (unsigned waits : {0u, 1u, 5u}) {
        std::copy(std::begin(body), std::end(body), mem.bytes.begin() + parity);
        mem.data_waits = waits;
        unsigned baseline = 0;
        for (unsigned offset = 0; offset <= baseline; ++offset) {
            BeginRegisters(dut, true, 0, parity, {0x5a81,0,0xfe,0xff80}, 0xcd7, 0x200, 0, 0);
            mem.bytes[0x2001] = 0;
            mem.tick = 0;
            mem.operands.clear();
            BusHold request{offset};
            while (mem.tick < 128 && (!dut.halted || request.Pending()) && !dut.unsupported) {
                request.Drive(dut, mem.tick);
                mem.Step(dut);
            }
            Require(dut.halted && !dut.unsupported && dut.ip == parity + sizeof(body) &&
                    dut.register_image[0] == 0x5a42 && dut.register_image[1] == 0xff8000fe &&
                    dut.flags == 0xcd7 && !request.Pending(), "queued XLAT state");
            Require(mem.operands.size() == std::size(addresses), "queued XLAT beat count");
            for (unsigned i = 0; i < mem.operands.size(); ++i) {
                const auto &beat = mem.operands[i];
                Require(beat.addr == addresses[i] && beat.status == (i ? MemRead : MemWrite) &&
                        beat.lanes == 1u << (addresses[i] & 1), "queued XLAT beat");
            }
            if (!offset) baseline = mem.tick - 1;
        }
    }
}

// A DOS program tests for a 287 by clearing a word, issuing FNINIT
// and trying to store the control word. An empty socket cannot request
// that store. The three ESC instructions must still reach the bus.
void EmptyCoprocessor(Vfes_286 &dut) {
    constexpr uint8_t probe[]{
        0xdb,0xe3,                   // FNINIT
        0xd9,0x3e,0x58,0x00,         // FNSTCW [0058h]
        0x9b,                        // WAIT
        0x26,0xdd,0x7e,0xfc,         // FNSTSW ES:[BP-4]
        0xf4
    };
    constexpr unsigned words[]{
        0xe3db,0x100,0x400, 0x3ed9,0x102,0x400,0x58,0x200,
        0x7edd,0x107,0x400,0x1230,0x300
    };
    Memory mem;
    std::copy(std::begin(probe), std::end(probe), mem.bytes.begin() + 0x4100);
    for (unsigned waits : {0u, 3u}) {
        unsigned baseline = 0;
        for (unsigned offset = 0; offset <= baseline; ++offset) {
            BeginRegisters(dut, true, 0x400, 0x100, {0xa55a,0,0,0,0,0x1234}, 0x46, 0x200, 0x100, 0x300);
            mem.tick = 0;
            BusHold request{offset};
            unsigned index = 0, pending = 0;
            while (mem.tick < 300 && (!dut.halted || request.Pending()) && !dut.unsupported) {
                request.Drive(dut, mem.tick);
                if (dut.phase == Ti || dut.status == Code || dut.status == Halt) {
                    mem.Step(dut);
                    continue;
                }
                const bool command = index == 0 || index == 3 || index == 8;
                Require(dut.status == Write && dut.address == (command ? 0xf8 : 0xfc) &&
                        dut.lanes == 3 && index < std::size(words) && dut.wdata == words[index],
                        "empty 287 socket: unexpected transfer or pointer");
                if (dut.phase == Ts) pending = waits;
                dut.ready = dut.phase == Tc && !pending;
                if (dut.ready) ++index;
                else if (dut.phase == Tc) --pending;
                Clock(dut);
                ++mem.tick;
            }
            Require(dut.halted && !request.Pending() && !dut.unsupported && index == std::size(words) &&
                    dut.ip == 0x100 + sizeof(probe) && dut.flags == 0x46 && dut.register_image[0] == 0xa55a,
                    "empty 287 socket: ESC or WAIT lost under HOLD");
            if (!offset) baseline = mem.tick - 1;
        }
    }
}

// Exercise HOLD across two split RAM operands, a split OUT and an
// implicitly locked XCHG. Both halves must survive backpressure once.
void HoldBus(Vfes_286 &dut) {
    constexpr uint8_t body[]{
        0xb8,0x5a,0xa5,    // MOV AX,A55A
        0xa3,0x01,0x02,    // MOV [0201],AX
        0xa1,0x01,0x02,    // MOV AX,[0201]
        0xe7,0x61,         // OUT 61h,AX
        0xb8,0x43,0xef,    // MOV AX,EF43
        0x87,0x06,0x01,0x02, // XCHG [0201],AX
        0xf4
    };
    Memory mem;
    std::copy(std::begin(body), std::end(body), mem.bytes.begin());
    mem.data_waits = 2;
    mem.code_waits = 1;
    unsigned baseline = 0, grants = 0;
    for (unsigned offset = 0; offset <= baseline; ++offset) {
        Begin(dut, true, 0, 0, 0);
        mem.bytes[0x201] = mem.bytes[0x202] = 0;
        mem.operands.clear();
        mem.writes = mem.tick = 0;
        BusHold request{offset};
        while (mem.tick < 256 && (!dut.halted || request.Pending()) && !dut.unsupported) {
            request.Drive(dut, mem.tick);
            if (dut.hlda) {
                Require(mem.operands.size() % 2 == 0, "HOLD split a memory word");
                Require(mem.writes != 1, "HOLD split an I/O word");
                Require(mem.operands.size() <= 4 || mem.operands.size() == 8,
                        "HOLD within a locked memory exchange");
            }
            if (dut.phase == Ts && dut.status == Write)
                Require(mem.writes ? dut.address == 0x62 && dut.lanes == 1 && dut.wdata == 0xa5 :
                                     dut.address == 0x61 && dut.lanes == 2 && dut.wdata == 0x5a00,
                        "split OUT lost data during HOLD");
            mem.Step(dut);
        }
        Require(dut.halted && !dut.unsupported && dut.ip == sizeof(body) && dut.al == 0x5a &&
                mem.writes == 2 && mem.operands.size() == 8 &&
                mem.bytes[0x201] == 0x43 && mem.bytes[0x202] == 0xef, "HOLD lost or repeated a beat");
        if (!offset) baseline = mem.tick - 1;
        else {
            Require(!request.Pending(), "incomplete HOLD acknowledgement");
            ++grants;
        }
    }
    std::cout << "PC286 native: " << grants << " HOLD offsets across RAM waits, split I/O and XCHG PASS\n";
}

// Time one reassembled TOPBENCH body. All segments start at zero.
// Subtract an empty run with the same initial fetch and trailing HLT.
void Topbench(Vfes_286 &dut, const char *path) {
    constexpr unsigned start = 0x1000;
    std::ifstream input(path, std::ios::binary);
    const std::vector<uint8_t> code(std::istreambuf_iterator<char>(input), {});
    Require(code.size() > 3 && code.size() < 0x1000 && code[code.size() - 3] == 0xf4,
            "missing or invalid TOPBENCH body");
    const auto run = [&](unsigned waits, bool empty) {
        Memory mem;
        std::fill_n(mem.bytes.begin(), 65536, 0);
        std::copy(code.begin(), code.end(), mem.bytes.begin() + start);
        if (empty) mem.bytes[start] = 0xf4;
        // Match at_bench.S. INT 1Ch and the local FAR call return with IRET.
        mem.bytes[0x71] = 3;
        mem.bytes[0x300] = 0xcf;
        // Two far pointers to word-aligned, nonoverlapping 257-byte buffers.
        mem.bytes[0x2201] = 0x30;
        mem.bytes[0x2204] = 0x02;
        mem.bytes[0x2205] = 0x31;
        mem.data_waits = mem.code_waits = waits;
        BeginRegisters(dut, true, 0, start, {0,0,0,0,0x9000}, 2, 0, 0, 0);
        while (mem.tick < 100'000 && !dut.halted && !dut.unsupported)
            mem.Step(dut);
        const unsigned end = start + (empty ? 1 : code.size() - 2);
        Require(dut.halted && !dut.unsupported && dut.ip == end && !mem.writes,
                "TOPBENCH did not reach its final HLT");
        return mem.tick;
    };
    for (unsigned waits : {0, 1, 2}) {
        const auto control = run(waits, true);
        const auto total = run(waits, false);
        Require(total > control, "invalid TOPBENCH time");
        std::cout << waits << ' ' << total - control << '\n';
    }
}


void DescriptorStores(Vfes_286 &dut, bool protected_entry) {
    // Include 0F 01 05 (SGDT [DI]) so a displaced ModR/M can never
    // alias 0F 05 (LOADALL). Exercise a split 6-byte operand and the
    // last legal offset with stalls at every word.
    constexpr uint8_t code[]{
        0x0f,0x01,0xe1,                     // SMSW CX
        0x2e,0x0f,0x01,0x26,0x01,0x03,      // SMSW CS:[0301]
        0x0f,0x01,0x05,                     // SGDT [DI]
        0x0f,0x01,0x4e,0xfa,                // SIDT [BP-6]
        0xf4
    };
    Memory mem;
    std::copy(std::begin(code), std::end(code), mem.bytes.begin());
    const auto word = [&](unsigned a) { return mem.bytes[a] | (unsigned(mem.bytes[a + 1]) << 8); };
    for (unsigned waits : {0u, 3u}) {
        mem.data_waits = waits;
        unsigned baseline = 0;
        for (unsigned offset = 0; offset <= baseline; ++offset) {
            BeginRegisters(dut, true, 0, 0, {0,0,0,0,0,0,0,0x41}, 0xcd7, 0x200, 0x400, 0);
            mem.tick = 0;
            mem.operands.clear();
            BusHold request{offset};
            while (mem.tick < 256 && (!dut.halted || request.Pending()) && !dut.unsupported) {
                request.Drive(dut, mem.tick);
                mem.Step(dut);
            }
            Require(dut.halted && !dut.unsupported && !request.Pending() && dut.ip == sizeof(code) &&
                    dut.flags == 0xcd7 && dut.cx == 0xfff0 && word(0x301) == 0xfff0 &&
                    word(0x2041) == 0 && word(0x2043) == 0 && word(0x2045) == 0xff00 &&
                    word(0x13ffa) == 0x03ff && word(0x13ffc) == 0 && word(0x13ffe) == 0xff00,
                    "SMSW, SGDT or SIDT state");
            Require(mem.operands.size() == 11, "repeated or missing table store");
            for (unsigned i = 0; i < mem.operands.size(); ++i) {
                const auto &beat = mem.operands[i];
                const auto addr = i < 2 ? 0x301 + i : i < 8 ? 0x2041 + i - 2 : 0x13ffa + 2 * (i - 8);
                Require(beat.status == MemWrite && beat.addr == addr &&
                        beat.lanes == (i < 8 ? 1u << (addr & 1) : 3u), "table store lane or address");
            }
            if (!offset) baseline = mem.tick - 1;
        }
    }
    for (unsigned modrm : {0x06, 0x0e, 0x16, 0x26, 0xc0, 0xc8, 0xf0}) {
        // A table extending beyond FFFFh, SMSW at FFFFh, register
        // table destinations and disabled system instructions stop before the first beat.
        mem.bytes[0] = 0x0f;
        mem.bytes[1] = 1;
        mem.bytes[2] = modrm;
        mem.bytes[3] = modrm == 0xf0 ? 0xf4 : modrm == 0x26 ? 0xff : modrm == 0x16 ? 0 : 0xfb;
        mem.bytes[4] = 0xff;
        mem.bytes[5] = 0xf4;
        mem.operands.clear();
        Begin(dut, true, 0, 0, 0);
        for (unsigned i = 0; i < 64 && !dut.unsupported && !dut.halted; ++i) mem.Step(dut);
        if (protected_entry && modrm == 0x16)
            Require(dut.halted && dut.ip == 6 && mem.operands.size() == 3, "LGDT [ff00] failed");
        else if (protected_entry && modrm == 0xf0)
            Require(dut.halted && dut.ip == 4 && mem.operands.empty(), "LMSW AX failed");
        else Require(dut.unsupported && dut.ip == 0 && mem.operands.empty(), "invalid system operand issued");
    }
}

bool Shutdown(const Vfes_286 &dut) {
    return dut.halted && !dut.unsupported && dut.phase == Ts &&
           dut.status == Halt && !(dut.address & 2) && !dut.lanes;
}

void ProtectedEntry(Vfes_286 &dut) {
    // All three bases are above 1 MiB. Odd addresses exercise split
    // pseudo-descriptor and descriptor reads, plus a split data word.
    constexpr unsigned gdt = 0x110001, code = 0x120001, data = 0x130001;
    constexpr uint8_t bootstrap[]{
        0xfa,                              // CLI
        0x0f,0x01,0x16,0x01,0x02,         // LGDT [0201]
        0x0f,0x01,0x06,0x10,0x02,         // SGDT [0210]
        0x0f,0x01,0xe0,0x0d,1,0,          // SMSW AX / OR AX,1
        0x0f,0x01,0xf0,                   // LMSW AX
        0xea,3,0,8,0,                     // JMP 0008:0003
        0xf4                              // stale prefetch
    };
    constexpr uint8_t body[]{
        0xb8,0x10,0,0x8e,0xd8,             // MOV AX,10h / MOV DS,AX
        0x8e,0xc0,0x8e,0xd0,              // MOV ES,AX / MOV SS,AX
        0xb8,0x31,0x28,0xa3,0x20,0,       // MOV [20h],AX
        0xb8,0,0,0x0f,0x01,0xf0,          // LMSW cannot return to real mode
        0x0f,0x01,0xe1,                   // SMSW CX
        0x26,0xa1,0x20,0,                 // MOV AX,ES:[20h]
        0xbc,0x20,0,0x50,0x5b,            // MOV SP,20h / PUSH AX / POP BX
        0xf4
    };
    const unsigned limit = 3 + sizeof(body) - 1;
    Memory mem;
    mem.extended_write_end = 0x140000;
    auto word = [&](unsigned a, unsigned v) {
        mem.bytes[a] = uint8_t(v);
        mem.bytes[a + 1] = uint8_t(v >> 8);
    };
    auto descriptor = [&](unsigned index, unsigned base, unsigned last, unsigned rights) {
        word(gdt + index, last);
        word(gdt + index + 2, base);
        word(gdt + index + 4, (rights << 8) | (base >> 16));
    };
    auto prepare = [&] {
        std::copy(std::begin(bootstrap), std::end(bootstrap), mem.bytes.begin());
        std::copy(std::begin(body), std::end(body), mem.bytes.begin() + code + 3);
        word(0x201, 23);
        word(0x203, gdt);
        word(0x205, 0xab00 | (gdt >> 16)); // reserved byte ignored
        descriptor(8, code, limit, 0x9a);
        descriptor(16, data, 0x21, 0x92);
        word(data + 0x20, 0);
        word(data + 0x1e, 0);
        mem.tick = 0;
        mem.operands.clear();
        Begin(dut, true, 0, 0, 0);
    };
    auto run = [&](unsigned offset) {
        const unsigned last = mem.bytes[gdt + 8] | (unsigned(mem.bytes[gdt + 9]) << 8);
        BusHold request{offset};
        while (mem.tick < 1024 && (!dut.halted || request.Pending()) && !dut.unsupported) {
            request.Drive(dut, mem.tick);
            if (dut.phase == Ts && dut.status == Code && dut.address >= code)
                Require(dut.address + (dut.lanes == 3) <= code + last, "fetch beyond CS limit");
            mem.Step(dut);
        }
        Require(mem.tick < 1024, "protected entry stalled");
    };
    for (unsigned waits : {0u, 2u}) {
        mem.data_waits = waits;
        mem.code_waits = waits;
        unsigned baseline = 0;
        for (unsigned offset = 0; offset <= baseline; ++offset) {
            prepare();
            run(offset);
            Require(dut.halted && !dut.unsupported && dut.cs == 8 && dut.ip == limit + 1 &&
                    dut.register_image[0] == 0xfff12831, "protected far jump or sticky PE");
            Require((dut.register_image[1] >> 16) == 0x2831 && (dut.register_image[2] & 0xffff) == 0x20,
                    "protected stack round trip");
            Require(std::equal(&mem.bytes[0x201], &mem.bytes[0x206], &mem.bytes[0x210]) &&
                    mem.bytes[0x215] == 0xff, "LGDT/SGDT round trip");
            Require(mem.bytes[gdt + 13] == 0x9b && mem.bytes[gdt + 21] == 0x93 &&
                    mem.bytes[data + 0x1e] == 0x31 && mem.bytes[data + 0x1f] == 0x28 &&
                    mem.bytes[data + 0x20] == 0x31 && mem.bytes[data + 0x21] == 0x28,
                    "descriptor access bits or segment bases");
            Require(std::count_if(mem.operands.begin(), mem.operands.end(),
                    [](const Beat &b) { return b.status == MemWrite; }) == 9,
                    "missing or repeated write across HOLD");
            if (!offset) baseline = mem.tick - 1;
        }
    }

    for (unsigned modrm : {0x16u, 0x36u, 0xd0u}) {
        prepare();
        mem.bytes[2] = modrm;
        word(3, modrm == 0x36 ? 0xffff : 0xfffb);
        // Skip CLI in this isolated operand test.
        mem.bytes[0] = 0x0f;
        mem.bytes[1] = 1;
        run(0);
        Require(dut.unsupported && dut.ip == 0 && mem.operands.empty(), "invalid system load");
    }
    for (unsigned selector : {0u, 4u, 24u, 0xfff8u}) {
        prepare();
        word(sizeof(bootstrap) - 3, selector);
        run(0);
        Require(Shutdown(dut) && dut.cs == 0 && dut.ip == sizeof(bootstrap) - 6 &&
                mem.operands.size() > 9 &&
                std::all_of(mem.operands.begin() + 9, mem.operands.end(), [](const Beat &b) {
                    // With SS still usable, #GP and then #DF read the empty IDT.
                    return b.status == MemRead && ((b.addr & ~7u) == 0x68 || (b.addr & ~7u) == 0x40);
                }), "bad selector issued a descriptor read");
    }
    prepare();
    word(sizeof(bootstrap) - 3, 9); // RPL requires knowing whether this is a gate
    run(0);
    Require(Shutdown(dut) && dut.cs == 0 && mem.bytes[gdt + 13] == 0x9a, "direct jump RPL");
    for (unsigned rights : {0x1au, 0x92u, 0xbau, 0x82u}) {
        prepare();
        descriptor(8, code, limit, rights);
        run(0);
        Require(Shutdown(dut) && dut.cs == 0 && mem.bytes[gdt + 13] == rights,
                "invalid code descriptor installed");
    }
    prepare();
    word(gdt + 8, 2);
    run(0);
    Require(Shutdown(dut) && dut.cs == 0 && mem.bytes[gdt + 13] == 0x9a, "far jump beyond limit");
    prepare();
    word(gdt + 16, 0x20);
    run(0);
    Require(Shutdown(dut) && dut.cs == 8 && dut.ip == 15 && mem.bytes[data + 0x20] == 0,
            "word straddling data limit");
    for (unsigned rights : {0x12u, 0x98u, 0x86u, 0x82u}) {
        prepare();
        descriptor(16, data, 0x21, rights);
        run(0);
        Require(Shutdown(dut) && dut.cs == 8 && dut.ip == 6 && mem.bytes[gdt + 21] == rights,
                "invalid or unsupported data descriptor installed");
    }
    prepare();
    word(gdt + 8, 3); // MOV AX,imm16 straddles the CS limit
    run(0);
    Require(Shutdown(dut) && dut.cs == 8 && dut.ip == 3, "partial instruction at CS limit");
    prepare();
    word(code + limit - 4, 0x23); // PUSH would span 21h..22h
    run(0);
    Require(Shutdown(dut) && dut.ip == limit - 2 && mem.bytes[data + 0x22] == 0xcc,
            "stack write beyond SS limit");
    prepare();
    BeginRegisters(dut, true, 0, 0, {0,0,0,0,1}, 0, 0, 0, 0);
    mem.bytes[code + 3] = 0x60; // PUSHA must not issue its fast stack write
    run(0);
    Require(Shutdown(dut) && dut.ip == 3 &&
            std::none_of(mem.operands.begin(), mem.operands.end(), [](const Beat &b) {
                return b.status == MemWrite && b.addr < 0x10000 && (b.addr < 0x210 || b.addr > 0x215);
            }),
            "unchecked protected stack operation");

    // OS/2 enters PE inside a procedure and executes LEAVE before
    // reloading SS. Keep distinct real-mode DS, ES and SS bases alive.
    constexpr uint8_t inherited[]{
        0xb8,1,0,0x0f,1,0xf0,         // LMSW AX
        0xa1,0x20,0,0x26,0xa3,0x30,0, // MOV AX,[20h] / MOV ES:[30h],AX
        0xc9,0xc3,0xf4                // LEAVE / RET / HLT
    };
    prepare();
    std::copy(std::begin(inherited), std::end(inherited), mem.bytes.begin());
    word(0x1020, 0x3128);
    word(0x2040, 0x1234);
    word(0x2042, sizeof(inherited) - 1);
    BeginRegisters(dut, true, 0, 0, {0,0,0,0,0x38,0x40}, 0, 0x100, 0x200, 0x300);
    run(0);
    Require(dut.halted && dut.ip == sizeof(inherited) && dut.register_image[2] == 0x12340044 &&
            mem.bytes[0x3030] == 0x28 && mem.bytes[0x3031] == 0x31, "LMSW lost real-mode caches");

    // Memory-form LMSW and reset after an unsupported protected opcode.
    constexpr uint8_t memory_form[]{0x0f,1,0x36,0x01,0x02, 0x0f,1,0xe1, 0xf4};
    prepare();
    std::copy(std::begin(memory_form), std::end(memory_form), mem.bytes.begin());
    word(0x201, 0x000b);
    run(0);
    Require(dut.halted && dut.cx == 0xfffb, "memory LMSW");
    prepare();
    mem.bytes[0] = 0x0f; mem.bytes[1] = 1; mem.bytes[2] = 0xe1; mem.bytes[3] = 0xf4;
    run(0);
    Require(dut.halted && dut.cx == 0xfff0, "reset did not clear PE");
    std::cout << "PASS PC286 protected entry, GDT, segment limits, READY and HOLD\n";
}

void ProtectedInterrupts(Vfes_286 &dut) {
    // All table bases, the stack and the handler use odd addresses above
    // 1 MiB. Real-mode vector lookup or a selector << 4 cannot reach them.
    constexpr unsigned gdt = 0x110001, idt = 0x120003, code = 0x130000;
    constexpr unsigned stack = 0x140001, handler = 0x150003;
    constexpr uint8_t boot[]{
        0xfa,                             // CLI
        0x0f,1,0x16,1,2,                 // LGDT [0201]
        0x0f,1,0x1e,7,2,                 // LIDT [0207]
        0x0f,1,0x0e,0x11,2,              // SIDT [0211]
        0xb8,1,0,0x0f,1,0xf0,            // LMSW AX
        0xea,0,0,8,0                     // JMP 0008:0000
    };
    constexpr uint8_t setup[]{
        0xb8,0x10,0,0x8e,0xd8,0x8e,0xd0, // load DS and SS
        0xbc,0,1,                        // MOV SP,0100h
        0xfb,0x90                        // STI / NOP
    };
    constexpr unsigned at = sizeof(setup);
    Memory mem;
    mem.extended_write_end = 0x160000;
    auto put = [&](unsigned a, unsigned v) {
        mem.bytes[a] = uint8_t(v);
        mem.bytes[a + 1] = uint8_t(v >> 8);
    };
    auto word = [&](unsigned a) { return mem.bytes[a] | (unsigned(mem.bytes[a + 1]) << 8); };
    auto descriptor = [&](unsigned a, unsigned base, unsigned limit, unsigned access) {
        put(a, limit);
        put(a + 2, base);
        put(a + 4, (access << 8) | (base >> 16));
    };
    auto gate = [&](unsigned vector, unsigned access = 0x86, unsigned selector = 24) {
        const unsigned a = idt + 8 * vector;
        put(a, 0x41);
        put(a + 2, selector);
        put(a + 4, access << 8);
    };
    auto prepare = [&](std::initializer_list<uint8_t> instruction, unsigned vector,
                       std::initializer_list<uint8_t> routine) {
        std::copy(std::begin(boot), std::end(boot), mem.bytes.begin());
        std::copy(std::begin(setup), std::end(setup), mem.bytes.begin() + code);
        std::copy(instruction.begin(), instruction.end(), mem.bytes.begin() + code + at);
        mem.bytes[code + at + instruction.size()] = 0xf4;
        std::fill_n(mem.bytes.begin() + idt, 2048, 0);
        std::fill_n(mem.bytes.begin() + stack, 0x110, 0xcc);
        descriptor(0x201, gdt, 31, 0x55);
        descriptor(0x207, idt, 0x107, 0xaa); // vector 20h is the last valid slot
        descriptor(gdt + 8, code, 0x3f, 0x9a);
        descriptor(gdt + 16, stack, 0xff, 0x92);
        descriptor(gdt + 24, handler, 0xff, 0x9a);
        gate(vector);
        std::copy(routine.begin(), routine.end(), mem.bytes.begin() + handler + 0x41);
        mem.tick = 0;
        mem.operands.clear();
        Begin(dut, true, 0, 0, 0);
    };
    struct PortCycle { unsigned status, addr, lanes, value; };
    std::vector<PortCycle> ports;
    auto run = [&](unsigned hold_at = 0, bool external = false, unsigned budget = 2000) {
        BusHold request{hold_at};
        ports.clear();
        unsigned port_waits = 0;
        unsigned acknowledgements = 0;
        while (mem.tick < budget && !dut.unsupported) {
            if (dut.halted && external && !acknowledgements) dut.intr = 1;
            else if (dut.halted && !request.Pending() && !dut.intr) break;
            request.Drive(dut, mem.tick);
            if (dut.phase == Ts && dut.status == Inta) {
                Require(external && dut.lanes == acknowledgements, "protected INTA order");
                ++acknowledgements;
                dut.intr = 0;
            }
            if (dut.phase == Tc && (dut.status == Read || dut.status == Write)) {
                dut.ready = port_waits++ == 2;
                dut.rdata = 0xa531;
                if (dut.ready) {
                    ports.push_back({dut.status, dut.address, dut.lanes, dut.wdata});
                    port_waits = 0;
                }
                Clock(dut);
                ++mem.tick;
            } else if (dut.phase == Tc && dut.status == Inta) {
                dut.ready = 1;
                dut.rdata = dut.lanes ? 0x9320 : 0xffff;
                Clock(dut);
                ++mem.tick;
            } else mem.Step(dut);
        }
        Require(mem.tick < budget && acknowledgements == (external ? 2 : 0), "event delivery stalled");
    };
    auto returned = [&](unsigned ip) {
        Require(dut.halted && !dut.unsupported && dut.cs == 8 && dut.ip == ip &&
                (dut.register_image[2] & 0xffff) == 0x100 && (dut.flags & 0x200),
                "protected IRET did not restore CS:IP, SP and IF");
    };
    for (unsigned waits : {0u, 2u}) {
        mem.code_waits = mem.data_waits = waits;
        unsigned baseline = 0;
        for (unsigned offset = 0; offset <= baseline; ++offset) {
            prepare({0xcd,0x20}, 0x20, {0xbb,0x31,0x28,0xcf}); // MOV BX,2831h / IRET
            run(offset);
            returned(at + 3);
            Require((dut.register_image[1] >> 16) == 0x2831 && word(stack + 0xfa) == at + 2 &&
                    word(stack + 0xfc) == 8 && word(stack + 0xfe) == 0x202 &&
                    word(0x211) == 0x107 && word(0x213) == 3 && word(0x215) == 0xff12 &&
                    mem.bytes[gdt + 29] == 0x9b, "LIDT/SIDT, interrupt frame or accessed bit");
            Require(std::count_if(mem.operands.begin(), mem.operands.end(), [](const Beat &b) {
                return b.status == MemWrite && b.addr >= stack && b.addr < stack + 0x100;
            }) == 6, "duplicate or missing split frame write");
            if (!offset) baseline = mem.tick - 1;
        }
    }

    for (unsigned type : {0x86u, 0xe7u}) {
        prepare({0xcc}, 3, {0xf4});
        gate(3, type);
        run();
        Require(dut.halted && dut.cs == 24 && dut.ip == 0x42 && word(stack + 0xfa) == at + 1 &&
                dut.flags == (type == 0x86 ? 2 : 0x202), "INT3 interrupt/trap gate flags");
    }
    prepare({0xf4,0xb0,0x77}, 0x20, {0xcf});
    run(0, true);
    returned(at + 4);
    Require(dut.al == 0x77 && word(stack + 0xfa) == at + 1, "INTR wake from protected HLT");

    // Before PE, LIDT moves the real-mode four-byte vector table too.
    constexpr uint8_t real[]{
        0xbc,0,4,0x0f,1,0x1e,7,2, // MOV SP,0400h / LIDT [0207]
        0xcc,0xf4
    };
    prepare({}, 3, {});
    std::copy(std::begin(real), std::end(real), mem.bytes.begin());
    put(0x207, 15);
    put(idt + 12, 0x80);
    put(idt + 14, 0);
    mem.bytes[0x80] = 0xb0;
    mem.bytes[0x81] = 0x75;
    mem.bytes[0x82] = 0xcf;
    run();
    Require(dut.halted && dut.cs == 0 && dut.ip == sizeof(real) && dut.al == 0x75 &&
            word(0x3fa) == 9, "relocated real-mode interrupt vector");
    constexpr uint8_t reset_idtr[]{0x0f,1,0x0e,0x11,2,0xf4};
    prepare({}, 3, {});
    std::copy(std::begin(reset_idtr), std::end(reset_idtr), mem.bytes.begin());
    run();
    Require(dut.halted && word(0x211) == 0x3ff && word(0x213) == 0 &&
            word(0x215) == 0xff00, "IDTR did not reset");

    // Reload IDTR through protected DS. Make the startup IDT unusable
    // so the handler can only be reached through the newly loaded table.
    prepare({0x0f,1,0x1e,0x21,0, 0x0f,1,0x0e,0x31,0, 0xcc}, 3, {0xcf});
    descriptor(0x207, 0, 0, 0);
    descriptor(stack + 0x21, idt, 31, 0);
    run();
    returned(at + 12);
    Require(word(stack + 0x31) == 31 && word(stack + 0x33) == 3 && word(stack + 0x35) == 0xff12,
            "protected IDTR readback");

    // Nest a software interrupt in a trap handler, then unwind both frames.
    prepare({0xcc}, 3, {0xcd,0x20,0xcf});
    gate(3, 0x87);
    gate(0x20);
    put(idt + 0x100, 0x60);
    mem.bytes[handler + 0x60] = 0xcf;
    run();
    returned(at + 2);
    Require(word(stack + 0xf4) == 0x43 && word(stack + 0xf6) == 24 &&
            word(stack + 0xf8) == 0x202 && word(stack + 0xfa) == at + 1,
            "nested gate frame or return IP");

    // IRET loads TF and IOPL, leaves IF clear and jumps to a single NOP.
    // The debug trap saves the next IP and clears TF in the handler.
    prepare({0xbc,0x80,0,0xcf,0x90}, 1, {0xf4});
    put(stack + 0x80, at + 4);
    put(stack + 0x82, 8);
    put(stack + 0x84, 0x3103);
    run();
    Require(dut.halted && dut.cs == 24 && dut.flags == 0x3003 &&
            word(stack + 0x80) == at + 5 && word(stack + 0x84) == 0x3103,
            "IRET flags or single-step boundary");

    prepare({0xb8,5,0,0x0f,1,0xf0,0xd9,0xe3}, 7, {0xf4});
    run();
    Require(dut.halted && dut.cs == 24 && word(stack + 0xfa) == at + 6, "#NM saved IP");

    // Divide by zero faults at DIV, not the following HLT. Repair CL and retry.
    prepare({0xb8,8,0,0xf6,0xf1}, 0, {0xb1,2,0xcf});
    run();
    returned(at + 6);
    Require(dut.al == 4 && word(stack + 0xfa) == at + 3, "#DE did not restart DIV");

    // Recover from a non-present gate. Pop the error and replace the saved
    // fault IP with the address after the INT before executing IRET.
    prepare({0xcd,0x20}, 11, {0x5a,0x5b,0xb8,at+2,0,0x50,0xcf});
    gate(0x20, 6);
    run();
    returned(at + 3);
    Require(dut.register_image[1] == (at << 16 | 0x102), "#NP error code or fault IP");

    auto fault_frame = [&](unsigned error, unsigned ip) {
        Require(dut.halted && dut.cs == 24 && (dut.register_image[2] & 0xffff) == 0xf8 &&
                word(stack + 0xf8) == error && word(stack + 0xfa) == ip &&
                word(stack + 0xfc) == 8 && word(stack + 0xfe) == 0x202, "fault frame");
    };
    prepare({0xf4}, 13, {0xf4});
    put(0x207, 0xff); // IRQ 20h is outside the IDT, so #GP has EXT set
    run(0, true);
    fault_frame(0x103, at + 1);
    prepare({0xcd,0x21}, 13, {0xf4});
    run();
    fault_frame(0x10a, at);
    prepare({0xcd,0x20}, 13, {0xf4});
    gate(0x20, 0x8e); // 386 gate is invalid on a 286
    run();
    fault_frame(0x102, at);
    prepare({0xcd,0x20}, 13, {0xf4});
    gate(0x20, 0x86, 16); // data segment as handler
    run();
    fault_frame(16, at);
    prepare({0x36,0xa3,0xff,0}, 12, {0xf4});
    run();
    fault_frame(0, at);
    Require(mem.bytes[stack + 0x100] == 0xcc, "faulting store reached memory");
    prepare({0xa3,0xff,0}, 8, {0xf4}); // #GP during #GP
    run();
    fault_frame(0, at);
    prepare({0x8e,0xc8}, 6, {0xf4}); // MOV CS,AX
    run();
    Require(dut.halted && dut.cs == 24 && word(stack + 0xfa) == at, "#UD saved IP");

    // IRET must leave its entire frame in place on an invalid return CS.
    prepare({0xbc,0x80,0,0xcf}, 13, {0xf4});
    put(stack + 0x80, 5);
    put(stack + 0x82, 16);
    put(stack + 0x84, 2);
    run();
    Require(dut.halted && dut.cs == 24 && (dut.register_image[2] & 0xffff) == 0x78 &&
            word(stack + 0x78) == 16 && word(stack + 0x7a) == at + 3 &&
            word(stack + 0x7e) == 0x202 && word(stack + 0x80) == 5, "IRET partially committed");

    // The top five bytes fit but the last flags byte is out of range.
    // Deliver #SS before consuming even the first word of the return frame.
    prepare({0xbc,0xfb,0,0xcf}, 12, {0xf4});
    run();
    Require(dut.halted && dut.cs == 24 && word(stack + 0xf3) == 0 &&
            word(stack + 0xf5) == at + 3 && word(stack + 0xfb) == 0xcccc &&
            std::none_of(mem.operands.begin(), mem.operands.end(), [](const Beat &b) {
                return b.status == MemRead && b.addr >= stack && b.addr < stack + 0x110;
            }), "IRET read beyond stack limit");

    prepare({0xbc,5,0,0xcc}, 3, {0xf4});
    gate(12);
    gate(8);
    run();
    Require(Shutdown(dut) && (dut.register_image[2] & 0xffff) == 5 &&
            mem.bytes[gdt + 29] == 0x9a && word(stack + 3) == 0xcccc,
            "unserviceable #DF changed the stack or target");
    // A shutdown notification takes no READY and cannot wake on INTR.
    dut.intr = 1;
    dut.ready = 0;
    for (unsigned n = 0; n < 32; ++n) {
        Clock(dut);
        Require(dut.phase == Ti && dut.halted && !dut.unsupported, "shutdown resumed without reset");
    }
    dut.intr = 0;
    std::cout << "PASS PC286 protected gates, faults, INTR, IRET, READY and HOLD\n";

    // IRET from ring 0 to a local code segment at LDT index zero. A
    // software gate switches to SS0:SP0, returns, then CLI faults back
    // through the same TSS. Use distinct stacks and odd physical bases.
    constexpr unsigned ldt = 0x151001, tss = 0x152003, user = 0x153001;
    constexpr unsigned outer = 0x154003, data = 0x155001;
    auto task = [&](unsigned ring) {
        prepare({0xb8,32,0, 0x0f,0,0xd0,        // LLDT AX
                 0x0f,0,0x1e,0x20,0,            // LTR [0020]
                 0x0f,0,0x06,0x22,0,            // SLDT [0022]
                 0x0f,0,0xc9,                   // STR CX
                 0xbc,0x80,0,0xcf}, 13, {0xf4});
        put(0x201, 47);
        descriptor(gdt + 32, ldt, 23, 0x82);
        descriptor(gdt + 40, tss, 43, 0x81);
        descriptor(ldt, user, 0xff, 0x9a | (ring << 5));
        descriptor(ldt + 8, outer, 0xff, 0x92 | (ring << 5));
        descriptor(ldt + 16, data, 0xff, 0x92 | (ring << 5));
        put(stack + 0x20, 40);
        put(stack + 0x80, 0);
        put(stack + 0x82, 4 + ring);
        put(stack + 0x84, 0x202);
        put(stack + 0x86, 0x70);
        put(stack + 0x88, 12 + ring);
        put(tss + 2, 0xe0);
        put(tss + 4, 16);
        gate(0x20, 0xe6);
        put(idt + 0x100, 0x60);
        mem.bytes[handler + 0x60] = 0xcf;
        const uint8_t guest[]{
            0x8c,0xdb,                          // MOV BX,DS (must have been cleared)
            0xb8,uint8_t(20 + ring),0,0x8e,0xd8,// load local DS
            0xb8,0x31,0x28,0x50,                // push a marker on the outer stack
            0xcd,0x20,0x58,0xa3,1,0,0xfa        // INT / POP AX / store / CLI
        };
        std::copy(std::begin(guest), std::end(guest), mem.bytes.begin() + user);
        put(outer + 0x6e, 0);
        put(data + 1, 0);
    };
    auto outer_fault = [&](unsigned ring, unsigned error, unsigned ip, unsigned saved_flags = 0x202) {
        Require(dut.halted && !dut.unsupported && dut.cs == 24 && dut.ip == 0x42 &&
                (dut.register_image[2] & 0xffff) == 0xd4 && word(stack + 0xd4) == error &&
                word(stack + 0xd6) == ip && word(stack + 0xd8) == 4 + ring &&
                word(stack + 0xda) == saved_flags && word(stack + 0xdc) == 0x70 &&
                word(stack + 0xde) == 12 + ring, "privilege fault frame");
    };
    for (unsigned ring : {1u, 2u, 3u}) {
        unsigned last = 0;
        for (unsigned hold = 0; hold <= last; ++hold) {
            task(ring);
            run(hold);
            if (!hold) last = mem.tick - 1;
            outer_fault(ring, 0, 17);
            Require(word(stack + 0x22) == 32 && (dut.register_image[0] >> 16) == 40 &&
                    mem.bytes[gdt + 45] == 0x83 && mem.bytes[gdt + 37] == 0x82 &&
                    (dut.register_image[1] >> 16) == 0 && word(outer + 0x6e) == 0x2831 &&
                    word(data + 1) == 0x2831 && word(tss + 2) == 0xe0 && word(tss + 4) == 16,
                    "system selector readback, busy bit, DS invalidation or outer IRET");
        }
    }
    // OS/2 calls shared conforming code through an LDT selector.
    // The target DPL is 2 but the caller must remain in ring 3.
    for (unsigned access : {0xdeu, 0x5eu, 0xdau}) {
        task(3);
        descriptor(ldt + 16, data, 0xff, access);
        const uint8_t call[]{0x9a,0x20,0,22,0,0xfa};
        const uint8_t body[]{0x8c,0xcb,0xcb}; // MOV BX,CS / RETF
        std::copy(std::begin(call), std::end(call), mem.bytes.begin() + user);
        std::copy(std::begin(body), std::end(body), mem.bytes.begin() + data + 0x20);
        if (access == 0x5e) gate(11, 0x86);
        run();
        if (access == 0xde) {
            outer_fault(3, 0, 5);
            Require((dut.register_image[1] >> 16) == 23 && mem.bytes[ldt + 21] == 0xdf,
                    "conforming CALL changed CPL or missed accessed bit");
        } else {
            outer_fault(3, 20, 0);
        }
    }
    task(3);
    mem.bytes[user] = 0xcd;
    mem.bytes[user + 1] = 0x20;
    gate(0x20, 0x86);
    run();
    outer_fault(3, 0x102, 0); // software gate DPL
    for (unsigned sel : {16u, 31u}) {
        task(3);
        mem.bytes[user + 3] = sel; // kernel DS or outside LDT
        run();
        outer_fault(3, sel & ~3u, 5);
    }
    task(3);
    put(stack + 0x88, 12); // wrong RPL in outer SS
    run();
    Require(dut.halted && dut.cs == 24 && word(stack + 0x78) == 12 &&
            word(stack + 0x80) == 0 && word(stack + 0x88) == 12, "invalid outer SS committed");
    task(3);
    mem.bytes[gdt + 45] = 0x83;
    run();
    fault_frame(40, at + 6); // LTR rejects a busy task
    task(3);
    put(stack + 0x20, 12);
    run();
    fault_frame(12, at + 6); // system selectors must use the GDT
    // Route INT 20h via an intermediate privilege level. Only its own
    // ring-specific TSS pair can reach this stack. A trap gate preserves IF
    // because this handler lacks the IOPL to restore it with IRET.
    constexpr unsigned middle = 0x156001;
    auto intermediate = [&](unsigned ring) {
        task(3);
        put(0x201, 63);
        descriptor(gdt + 48, handler, 0xff, 0x9a | (ring << 5));
        descriptor(gdt + 56, middle, 0xff, 0x92 | (ring << 5));
        put(tss + 2 + ring * 4, 0x90);
        put(tss + 4 + ring * 4, 56 + ring);
        gate(0x20, 0xe7, 48);
        put(idt + 0x100, 0x60);
        std::fill_n(mem.bytes.begin() + middle, 0x100, 0xcc);
    };
    for (unsigned ring : {1u, 2u}) {
        intermediate(ring);
        run();
        outer_fault(3, 0, 17);
        Require(word(middle + 0x86) == 13 && word(middle + 0x88) == 7 &&
                word(middle + 0x8a) == 0x202 && word(middle + 0x8c) == 0x6e &&
                word(middle + 0x8e) == 15 && mem.bytes[gdt + 61] == (0x93 | (ring << 5)),
                "wrong intermediate stack or frame");
    }
    for (unsigned failure : {0u, 1u, 2u, 3u}) {
        intermediate(2);
        gate(failure < 2 ? 10 : 12);
        if (failure == 0) put(gdt + 40, 12);       // truncated SS2
        if (failure == 1) put(tss + 12, 57);       // SS2 has RPL 1
        if (failure == 2) mem.bytes[gdt + 61] = 0x52; // not present
        if (failure == 3) put(tss + 10, 9);        // frame would wrap
        run();
        Require(dut.halted && dut.cs == 24 && word(stack + 0xd4) == (failure ? 56 : 40) &&
                word(stack + 0xd6) == 11 && word(stack + 0xd8) == 7 &&
                word(stack + 0xdc) == 0x6e && word(stack + 0xde) == 15 && mem.bytes[gdt + 53] == 0xda &&
                std::all_of(mem.bytes.begin() + middle, mem.bytes.begin() + middle + 0x100,
                            [](uint8_t v) { return v == 0xcc; }),
                "invalid TSS or stack committed a partial switch");
    }
    for (unsigned modrm : {0xd0u, 0xd8u}) {
        task(3);
        put(user, 0x000f);
        mem.bytes[user + 2] = modrm; // LLDT / LTR outside ring zero
        run();
        outer_fault(3, 0, 0);
    }
    task(3);
    put(code + at + 1, 0); // LLDT with a null selector disables local lookup
    run();
    Require(dut.halted && dut.cs == 24 && word(stack + 0x22) == 0 &&
            word(stack + 0x78) == 4 && mem.bytes[ldt + 5] == 0xfa, "null LDTR accepted local CS");
    std::cout << "PASS PC286 LDT, TSS, interrupt stack switches and outer IRET\n";

    auto emit = [&](unsigned a, std::initializer_list<uint8_t> bytes) {
        std::copy(bytes.begin(), bytes.end(), mem.bytes.begin() + a);
    };
    auto call_gate = [&](unsigned a, unsigned rights, unsigned count) {
        put(a, 0x60);
        put(a + 2, 27); // handler selector RPL is ignored
        put(a + 4, rights << 8 | count);
    };
    // Two words copied in order. The callee reads them through SS before
    // RETF 4 removes the copies and advances the caller's saved SP.
    for (bool indirect : {false, true}) {
        task(3);
        put(gdt + 32, 31);
        call_gate(ldt + 24, 0xe4, 2);
        emit(user, {0xb8,0x78,0x56,0x50,0xb8,0x34,0x12,0x50,0x9a,0xff,0xff,31,0,0xfa});
        if (indirect) {
            emit(user + 8, {0x36,0xff,0x1e,0x30,0});
            put(outer + 0x30, 0xffff);
            put(outer + 0x32, 31);
        }
        emit(handler + 0x60, {0x36,0xa1,0xd8,0,0x50,0x5b,0x36,0xa1,0xda,0,0xca,4,0});
        run();
        outer_fault(3, 0, 13);
        Require((dut.register_image[1] >> 16) == 0x1234 && (dut.register_image[0] & 0xffff) == 0x5678 &&
                mem.bytes[ldt + 29] == 0xe4, "call gate parameters or gate overwritten");
    }
    prepare({0x9a,0,0,35,0}, 13, {0xf4});
    put(0x201, 39);
    call_gate(gdt + 32, 0xe4, 31); // same ring ignores count
    emit(handler + 0x60, {0xcb});
    run();
    returned(at + 6);
    Require(word(stack + 0xfc) == at + 5 && word(stack + 0xfe) == 8, "same-ring gate frame");
    prepare({0x9a,0,0,35,0}, 13, {0xf4});
    put(0x201, 39);
    call_gate(gdt + 32, 0x84, 0);
    run();
    fault_frame(32, at);
    // Neither an overlong parameter list nor a truncated memory pointer
    // may start writing the privilege stack. Use a separate #SS handler.
    for (bool indirect : {false, true}) {
        task(3);
        gate(12);
        put(gdt + 32, 31);
        call_gate(ldt + 24, 0xe4, 2);
        // Keep the frame of the resulting #SS within SS0:SP0.
        put(ldt + 8, 0x72);
        if (indirect) emit(user, {0x36,0xff,0x1e,0x70,0});
        else emit(user, {0x9a,0,0,31,0});
        run();
        outer_fault(3, 0, 0);
        Require(std::none_of(mem.operands.begin(), mem.operands.end(), [](const Beat &b) {
            return b.status == MemRead && b.addr >= outer && b.addr < outer + 0x100;
        }), "faulting CALL read beyond outer SS");
    }
    prepare({0x9a,0x60,0,24,0}, 13, {0xf4});
    emit(handler + 0x60, {0xcb});
    run();
    returned(at + 6);
    std::cout << "PASS PC286 direct and indirect call gates, parameter copy and RETF\n";

    constexpr unsigned child = 0x157001, grandchild = 0x158003;
    auto image = [&](unsigned selector, unsigned address, unsigned entry) {
        descriptor(gdt + selector, address, 43, 0x81);
        std::fill_n(mem.bytes.begin() + address, 44, 0);
        put(address + 14, entry);
        put(address + 16, 3);
        for (unsigned i = 0; i < 8; i++) put(address + 18 + 2*i, 0x3100 + i);
        put(address + 26, 0x90);
        put(address + 36, 24);
        put(address + 38, 12);
        put(address + 40, 4);
        put(address + 42, 32);
    };
    constexpr unsigned transfer = at + 6;
    auto switch_setup = [&] {
        prepare({0xb8,40,0,0x0f,0,0xd8,       // LTR AX
                 0x9a,0xff,0xff,48,0,         // CALL child TSS
                 0x0f,1,0xe1,0x0f,6,          // SMSW CX / CLTS
                 0x0f,1,0xe2,0x0f,0,0xc8},    // SMSW DX / STR AX
                13, {0xf4});
        put(0x201, 71);
        descriptor(gdt + 32, ldt, 15, 0x82);
        descriptor(ldt, data, 0xff, 0x92);
        descriptor(ldt + 8, outer, 0xff, 0x92);
        descriptor(gdt + 40, tss, 43, 0x81);
        std::fill_n(mem.bytes.begin() + tss, 44, 0);
        image(48, child, 0x60);
        image(64, grandchild, 0x80);
        put(gdt + 58, 64);
        put(gdt + 60, 0x8500);
        emit(handler + 0x60, {0xa3,1,0,0x0f,0,0xc8,0xcf}); // save marker / STR AX / IRET
        emit(handler + 0x80, {0xb8,0xef,0xbe,0xcf});
        put(data + 1, 0);
    };
    auto resumed = [&] {
        returned(transfer + 17);
        Require(dut.register_image[0] == 0xfff90028 && dut.register_image[1] == 0xfff1 &&
                word(tss + 14) == transfer + 5 && word(tss + 16) == 0x202 &&
                word(tss + 18) == 40 && word(tss + 26) == 0x100 && word(tss + 36) == 8 &&
                word(tss + 38) == 16 && word(tss + 40) == 16 && word(tss + 42) == 0 &&
                word(child) == 40 && word(child + 16) == 3 && word(child + 42) == 32 &&
                mem.bytes[gdt + 45] == 0x83 && mem.bytes[gdt + 53] == 0x81,
                "task return registers, busy bits, NT, TS or saved context");
    };
    // Sweep HOLD through the TSS reads, context writes and both busy changes.
    for (unsigned waits : {0u, 2u}) {
        mem.code_waits = mem.data_waits = waits;
        unsigned last = 0;
        for (unsigned hold = 0; hold <= last; ++hold) {
            switch_setup();
            run(hold);
            if (!hold) last = mem.tick - 1;
            resumed();
            Require(word(data + 1) == 0x3100 && word(child + 14) == 0x67 && word(child + 18) == 48 &&
                    word(child + 32) == 0x3107 && word(child + 38) == 12 && word(child + 40) == 4,
                    "incoming LDT, TR or dynamic TSS words");
        }
    }
    // A second CALL through a GDT task gate must preserve the middle
    // task's NT while suspended, so both IRETs follow their own links.
    switch_setup();
    emit(handler + 0x60, {0x9a,0,0,56,0,0xcf});
    run(0, false, 5000);
    resumed();
    Require(word(grandchild) == 48 && word(grandchild + 18) == 0xbeef &&
            word(grandchild + 14) == 0x84 && word(child + 14) == 0x66 &&
            mem.bytes[gdt + 69] == 0x81, "nested task gate backlink chain");

    switch_setup();
    mem.bytes[code + transfer] = 0xea; // JMP releases the old TSS
    mem.bytes[handler + 0x60] = 0xf4;
    run();
    Require(dut.halted && dut.cs == 24 && dut.flags == 3 && word(child) == 0 &&
            mem.bytes[gdt + 45] == 0x81 && mem.bytes[gdt + 53] == 0x83, "task JMP nested");

    switch_setup();
    gate(0x20, 0x85, 48);
    emit(code + transfer, {0xcd,0x20,0xf4});
    run();
    returned(transfer + 3);
    Require(word(tss + 14) == transfer + 2 && word(child) == 40, "IDT task gate return");

    switch_setup();
    gate(13, 0x85, 48);
    emit(code + transfer, {0xcd,0x21});
    mem.bytes[handler + 0x60] = 0xf4;
    run();
    Require(dut.halted && dut.cs == 24 && dut.flags == 0x4003 && word(tss + 14) == transfer &&
            word(outer + 0x8e) == 0x10a && (dut.register_image[2] & 0xffff) == 0x8e,
            "task gate exception error or restart IP");

    switch_setup();
    mem.bytes[gdt + 53] = 0x83;
    run();
    fault_frame(48, transfer);
    switch_setup();
    gate(10);
    put(gdt + 48, 42);
    run();
    fault_frame(48, transfer);
    Require(word(tss + 14) == 0 && word(child) == 0 && mem.bytes[gdt + 53] == 0x81,
            "short task modified context");
    // Overwrite the backlink from inside the child. An available target
    // must fault on the current stack, leaving both running tasks busy.
    switch_setup();
    gate(10);
    descriptor(ldt, child, 43, 0x92);
    emit(handler + 0x60, {0xb8,64,0,0xa3,0,0,0xcf});
    run();
    Require(dut.halted && dut.cs == 24 && word(outer + 0x88) == 64 &&
            word(outer + 0x8a) == 0x66 && word(outer + 0x8e) == 0x4003 &&
            mem.bytes[gdt + 45] == 0x83 && mem.bytes[gdt + 53] == 0x83 &&
            mem.bytes[gdt + 69] == 0x81, "IRET accepted a non-busy backlink");

    // An invalid incoming data selector faults after the task switch.
    switch_setup();
    gate(10);
    put(child + 40, 20);
    run();
    Require(dut.halted && dut.cs == 24 && word(outer + 0x88) == 20 &&
            word(outer + 0x8a) == 0x60 && word(outer + 0x8e) == 0x4003 &&
            mem.bytes[gdt + 53] == 0x83, "incoming #TS used the outgoing context");

    // A task gate can recover even when the incoming SS is invalid.
    switch_setup();
    gate(10, 0x85, 64);
    put(child + 38, 20);
    mem.bytes[handler + 0x80] = 0xf4;
    put(outer + 0x8e, 0);
    run(0, false, 3500);
    Require(dut.halted && dut.ip == 0x81 && word(grandchild) == 48 &&
            word(outer + 0x8e) == 20 && word(child + 14) == 0x60,
            "task gate recovery without a valid SS");

    // Ring 3 may call a DPL-3 task gate targeting a DPL-0 TSS. The
    // outgoing task's static LDT field is supplied by the operating system.
    task(3);
    put(0x201, 63);
    put(tss + 42, 32);
    image(48, child, 0x60);
    put(child + 38, 16);
    put(child + 40, 16);
    put(child + 42, 0);
    put(gdt + 58, 48);
    put(gdt + 60, 0xe500);
    emit(user, {0x9a,0,0,59,0,0xfa});
    mem.bytes[handler + 0x60] = 0xcf;
    run(0, false, 3500);
    outer_fault(3, 0, 5);
    Require(word(tss + 36) == 7 && word(tss + 38) == 15 && word(child) == 40 &&
            word(child + 14) == 0x61, "task gate privilege or local segment restore");
    std::cout << "PASS PC286 hardware task CALL/JMP, task gates, nested IRET, TS, READY and HOLD\n";
    // Exercise all five count bits with independently aligned inner and
    // outer stacks. Save the copied words before #GP reuses the frame.
    for (unsigned parity = 0; parity < 4; ++parity) {
        for (unsigned n = 0; n < 32; ++n) {
            task(3);
            put(gdt + 32, 31);
            call_gate(ldt + 24, 0xe4, n);
            const unsigned inn = 0xe0 + (parity & 1), out = 0x70 + (parity >> 1);
            put(tss + 2, inn);
            put(stack + 0x86, out);
            emit(user, {0x9a,0,0,31,0,0xfa});
            unsigned cursor = handler + 0x60;
            put(gdt + 24, 0x200);
            for (unsigned j = 0; j < n; ++j) {
                put(outer + out + 2*j, 0x7900 + j);
                emit(cursor, {0x36,0xa1,uint8_t(inn - 4 - 2*n + 2*j),0,0x36,0xa3,uint8_t(0x30 + 2*j),0});
                cursor += 8;
            }
            emit(cursor, {0xca,uint8_t(2*n),0});
            run(0, false, 10000);
            Require(dut.halted && dut.ip == 0x42 && word(stack + inn - 10) == 5 &&
                    word(stack + inn - 4) == out + 2*n, "gate count sweep return");
            for (unsigned j = 0; j < n; ++j)
                Require(word(stack + 0x30 + 2*j) == 0x7900 + j, "gate count sweep order");
        }
    }
    std::cout << "PASS 128 call gate argument counts and stack alignments\n";

    // Ring 3 must fault at the opcode (or REP prefix), before a
    // device read, write or OUTS source read, even at IOPL 2.
    for (unsigned op : {0xe4,0xe5,0xe6,0xe7,0xec,0xed,0xee,0xef,0x6c,0x6d,0x6e,0x6f}) {
        task(3);
        put(stack + 0x84, 0x2202);
        emit(user, {0xb8,23,0,0x8e,0xd8,0x8e,0xc0,0xb9,2,0,0xba,0x70,0});
        if (op == 0x6d || op == 0x6f) emit(user + 13, {0xf3,uint8_t(op)});
        else emit(user + 13, {uint8_t(op),0x70});
        run();
        outer_fault(3, 0, 13, 0x2202);
        Require(ports.empty() && dut.cx == 2 && dut.register_image[3] == 0 &&
                std::none_of(mem.operands.begin(), mem.operands.end(), [](const Beat &b) {
                    return b.addr >= data - 1 && b.addr < data + 2;
                }), "denied I/O touched memory, a port or string registers");
    }
    // Equal privilege permits both immediate and DX forms. HLT still
    // faults at ring 3, providing a checked end to the sequence.
    task(3);
    put(stack + 0x84, 0x3202);
    emit(user, {0xb0,0x8f,0xe6,0x70,0xe4,0x71,0xba,0x72,0,0xed,0xef,0xf4});
    run();
    outer_fault(3, 0, 11, 0x3202);
    Require(ports.size() == 4 && ports[0].status == Write && ports[0].addr == 0x70 &&
            (ports[0].value & 255) == 0x8f && ports[1].status == Read && ports[1].addr == 0x71 &&
            ports[2].status == Read && ports[2].addr == 0x72 && ports[2].lanes == 3 &&
            ports[3].status == Write && ports[3].addr == 0x72 && ports[3].value == 0xa531,
            "permitted protected IN/OUT");
    // Only the first word fits. No second port access is allowed even
    // for INS, whose device read precedes the destination write.
    for (uint8_t op : {0x6d,0x6f}) {
        prepare({0xb8,32,0,0x8e,0xc0,0x8e,0xd8,0xba,0x70,0,0xb9,2,0,
                 0xbe,0x20,0,0xbf,0x20,0,0xf3,op}, 13, {0xf4});
        put(0x201, 39);
        descriptor(gdt + 32, data, 0x21, 0x92);
        put(data + 0x20, 0x286);
        run();
        fault_frame(0, at + 19);
        Require(ports.size() == 1 && ports[0].addr == 0x70 && ports[0].lanes == 3 && dut.cx == 1 &&
                (op == 0x6d ? ports[0].status == Read && word(data + 0x20) == 0xa531 &&
                              dut.register_image[3] == 0x00220020 :
                              ports[0].status == Write && ports[0].value == 0x286 &&
                              dut.register_image[3] == 0x00200022), "REP port fault boundary");
    }
    prepare({0xb8,32,0,0x8e,0xc0,0x6c}, 13, {0xf4});
    put(0x201, 39);
    descriptor(gdt + 32, data, 0xff, 0x90);
    run();
    fault_frame(0, at + 5);
    Require(ports.empty(), "INS consumed input before ES write check");
    std::cout << "PASS PC286 protected ports, IOPL and REP I/O fault boundaries\n";

    // A selector probe can see a non-present descriptor. It never sets
    // the accessed bit. Invalid probes preserve their destination.
    for (unsigned access : {0x92u, 0x10u, 0x9au, 0x98u, 0x9eu, 0x81u, 0x82u, 0x83u, 0x84u, 0x85u, 0x86u}) {
        for (unsigned query = 0; query < 4; ++query) {
            prepare({0xb8,32,0,0xbb,0x55,0xaa,0x0f,0,0,0xf4}, 13, {0xf4});
            put(0x201, 39);
            descriptor(gdt + 32, data, 0x2345, access);
            mem.bytes[code + at + 7] = query < 2 ? 0 : query;
            mem.bytes[code + at + 8] = query < 2 ? 0xe0 + 8*query : 0xd8;
            run();
            returned(at + 10);
            const bool valid = query == 0 ? (access & 0x10) && access != 0x98 :
                               query == 1 ? access == 0x92 :
                               (access & 0x10) || access <= (query == 2 ? 0x85u : 0x83u);
            const unsigned expected = !valid || query < 2 ? 0xaa55 : query == 2 ? access << 8 : 0x2345;
            Require(bool(dut.flags & 0x40) == valid && (dut.register_image[1] >> 16) == expected &&
                    mem.bytes[gdt + 37] == access, "VERR/VERW/LAR/LSL type or destination");
        }
    }
    prepare({0xb8,0,0,0x0f,2,0xc0,0x74,0x15,             // null LAR
             0x0f,3,0x16,0x21,0,0x75,0x0e,               // LSL DX,[21h]
             0xb9,3,0,0x63,0x0e,0x21,0,0x75,6,            // ARPL [21h],CX
             0x0f,0,0x26,0x21,0}, 13, {0xf4});           // VERR now fails RPL
    put(stack + 0x21, 16);
    run();
    returned(at + 30);
    Require((dut.register_image[1] & 0xffff) == 0xff && word(stack + 0x21) == 19 &&
            !(dut.flags & 0x40), "memory selector query or ARPL");
    prepare({0xb8,16,0,0xbb,3,0,0x63,0xd8,0x75,2,0x63,0xd8}, 13, {0xf4});
    run();
    returned(at + 13);
    Require(dut.al == 19 && !(dut.flags & 0x40), "ARPL must only raise RPL");
    task(3);
    emit(user, {0xb8,16,0,0x0f,2,0xd8,0x74,8,            // LAR BX,AX denied by CPL
                0xb8,7,0,0x0f,3,0xd0,0x75,1,0xfa});
    run();
    Require(dut.halted && word(stack + 0xd6) == 16 && dut.register_image[1] == 0xff,
            "ring 3 GDT denial or local LSL");
    std::cout << "PASS PC286 selector queries and ARPL\n";

    // Odd BP+SI accesses, RMW operations, a taken branch, a counted
    // loop and a near procedure using a memory-indirect CALL.
    prepare({0xbd,0x30,0,0xbe,3,0,0xc7,0x42,0xfe,5,0,   // [BP+SI-2] = 5
             0xb9,3,0,0x83,0x42,0xfe,2,0xe2,0xfa,       // add 2 three times
             0x8b,0x42,0xfe,0x3d,11,0,0x75,6,
             0xff,0x16,0x20,0,0xeb,1,0xcc}, 3, {0xf4});
    put(stack + 0x20, 0x32);
    emit(code + 0x32, {0xd1,0xe0,0x40,0x50,0x5b,0xc3}); // SHL / INC / PUSH / POP / RET
    run();
    returned(at + 36);
    Require(word(stack + 0x31) == 11 && dut.register_image[0] == 23 &&
            (dut.register_image[1] >> 16) == 23, "protected ALU, CALL or loop");
    prepare({0xe8,2,0,0xeb,6,0x6a,0xff,0x58,0xc2,0,0}, 13, {0xf4});
    run();
    returned(at + 12);
    Require((dut.register_image[0] & 0xffff) == 0xffff, "near relative CALL and RET imm");
    prepare({0xc5,0x1e,0x21,0,0x1e,0x07,0x26,0x89,0x1e,3,0,0x36,0x8e,0x1e,0x27,0}, 13, {0xf4});
    put(0x201, 39);
    descriptor(gdt + 32, data, 0xff, 0x92);
    put(stack + 0x21, 0x1234);
    put(stack + 0x23, 32);
    put(stack + 0x27, 16);
    run();
    returned(at + 17);
    Require(word(data + 3) == 0x1234 && mem.bytes[gdt + 37] == 0x93, "LDS, POP ES or segment override");

    prepare({0x83,0x06,0xff,0,1}, 13, {0xf4});
    run();
    fault_frame(0, at);
    Require(word(stack + 0x100) == 0xcccc, "out-of-limit RMW wrote memory");
    prepare({0x2e,0x89,0x06,0,0}, 13, {0xf4});
    run();
    fault_frame(0, at);
    prepare({0xe8,0x70,0}, 13, {0xf4});
    run();
    fault_frame(0, at);
    prepare({0xb9,2,0,0xe2,0x60}, 13, {0xf4});
    run();
    fault_frame(0, at + 3);
    Require(dut.cx == 2, "faulting LOOP decremented CX");
    prepare({0x68,0x80,0,0xc3}, 13, {0xf4});
    run();
    Require(dut.halted && word(stack + 0xf8) == at + 3 && word(stack + 0xfe) == 0x80,
            "RET popped invalid target");
    prepare({0xbb,0x34,0x12,0xc4,0x1e,0x20,0}, 13, {0xf4});
    put(stack + 0x20, 0xdead);
    put(stack + 0x22, 32);
    run();
    Require(dut.halted && word(stack + 0xf8) == 32 && (dut.register_image[1] >> 16) == 0x1234,
            "LES exposed the offset before validating ES");
    prepare({0x68,32,0,0x1f}, 13, {0xf4});
    run();
    Require(dut.halted && word(stack + 0xf6) == 32 && word(stack + 0xfe) == 32,
            "POP DS committed an invalid selector");
    prepare({0xb8,0x21,0,0xbb,0x10,0,0x60,0x31,0xc0,0x31,0xdb,0x61,
             0xc8,6,0,0,0x89,0x46,0xfe,0xc9,0xd7}, 13, {0xf4});
    mem.bytes[stack + 0x31] = 0x86;
    run();
    returned(at + 22);
    Require(dut.al == 0x86 && word(stack + 0xfc) == 0x21 && (dut.register_image[2] >> 16) == 0,
            "PUSHA, POPA, ENTER, LEAVE or XLAT");
    prepare({0xc8,0xff,0,0}, 12, {0xf4});
    run();
    fault_frame(0, at);
    prepare({0xbc,0xf2,0,0x61}, 12, {0xf4});
    run();
    Require(dut.halted && dut.cs == 24 && word(stack + 0xea) == 0 && word(stack + 0xec) == at + 3 &&
            (dut.register_image[0] & 0xffff) == 16, "POPA partially restored registers");
    std::cout << "PASS PC286 protected address, integer, stack and near control operations\n";

    // DOS extenders can probe invalid instructions with an installed
    // #UD handler. Save the original IP, skip the two bytes and resume.
    prepare({0x0f,0xff,0xb0,0x28}, 6, {0x5b,0x83,0xc3,2,0x53,0xcf});
    run();
    returned(at + 5);
    Require(dut.al == 0x28 && (dut.register_image[1] >> 16) == at + 2, "invalid opcode return");
    prepare({0xb0,0x99,0x04,1,0x27,0x73,0x02,0xb0,0x42,0xd4,10,0xd5,10}, 13, {0xf4});
    run();
    returned(at + 14);
    Require(dut.al == 0x42, "protected decimal adjust");

    mem.extended_write_end = data + 0x10000;
    // Expand-down limits exclude the limit byte itself. OS/2 accesses
    // the stack through ES before installing the same descriptor in SS.
    prepare({0xb8,32,0,0x8e,0xc0,0x26,0xa3,0xfe,0xff,
             0x26,0xa0,0xfd,0xff}, 13, {0xf4});
    put(0x201, 39);
    descriptor(gdt + 32, data, 0xfffd, 0x96);
    run();
    fault_frame(0, at + 9);
    Require(word(data + 0xfffe) == 32 && mem.bytes[gdt + 37] == 0x97, "expand-down upper word");
    prepare({0xb8,32,0,0x8e,0xd0,0xbc,0,0,0x60,0x61,0xf4}, 13, {0xf4});
    put(0x201, 39);
    descriptor(gdt + 32, data, 0xffef, 0x96);
    run();
    Require(dut.halted && dut.cs == 8 && dut.ip == at + 11 && (dut.register_image[2] & 0xffff) == 0 &&
            word(data + 0xfffe) == 32, "expand-down stack round trip");
    for (unsigned limit : {0xfffeu,0xffffu}) {
        prepare({0xb8,32,0,0x8e,0xd8,0xa1,0xff,0xff}, 13, {0xf4});
        put(0x201, 39);
        descriptor(gdt + 32, data, limit, 0x94);
        if (limit == 0xffff) mem.bytes[code + at + 5] = 0xa0;
        run();
        fault_frame(0, at + 5);
    }
    std::cout << "PASS PC286 protected decimal adjust, #UD and expand-down segments\n";

    // A readable code alias and read-only data are both legal sources.
    // The following ADD must fault before the read-modify-write.
    for (unsigned access : {0x90u, 0x9au}) {
        prepare({0xb8,32,0,0x8e,0xd8,0xa1,1,0,0x83,0x06,1,0,1}, 13, {0xf4});
        put(0x201, 39);
        descriptor(gdt + 32, data, 0xff, access);
        put(data + 1, 0x3128);
        run();
        fault_frame(0, at + 8);
        Require((dut.register_image[0] & 0xffff) == 0x3128 && word(data + 1) == 0x3128,
                "read-only alias load or write protection");
    }
    // ES is one word too short. Repair ES in #GP, discard the error
    // word, retry the REP prefix and verify that word one ran only once.
    prepare({0xb8,32,0,0x8e,0xc0,0xbe,0x20,0,0xbf,0x30,0,0xb9,2,0,0xf3,0xa5},
            13, {0x5b,0xb8,40,0,0x8e,0xc0,0xcf});
    put(0x201, 47);
    descriptor(gdt + 32, data, 0x31, 0x92);
    descriptor(gdt + 40, data, 0x33, 0x92);
    put(stack + 0x20, 0x1234);
    put(stack + 0x22, 0x5678);
    put(data + 0x30, 0);
    put(data + 0x32, 0);
    run();
    returned(at + 17);
    Require(dut.cx == 0 && dut.register_image[3] == 0x00340024 &&
            word(data + 0x30) == 0x1234 && word(data + 0x32) == 0x5678 &&
            word(stack + 0xfa) == at + 14 &&
            std::count_if(mem.operands.begin(), mem.operands.end(), [](const Beat &b) {
                return b.status == MemWrite && b.addr >= data + 0x2f && b.addr <= data + 0x33;
            }) == 4, "REP MOVSW did not restart at its first uncommitted word");
    prepare({0xb8,0,0,0x8e,0xc0,0xb9,0,0,0xf3,0xab,0xf3,0x6d}, 13, {0xf4});
    run();
    returned(at + 13);
    Require(ports.empty(), "zero-length REP touched a port with null ES");
    prepare({0x1e,0x07,0xbf,0x23,0,0xb9,2,0,0xb8,0x21,0x43,0xfd,0xf3,0xab,
             0xfc,0xbf,0x21,0,0xb9,2,0,0xf3,0xaf}, 13, {0xf4});
    run();
    returned(at + 24);
    Require(word(stack + 0x21) == 0x4321 && word(stack + 0x23) == 0x4321 &&
            dut.cx == 0 && (dut.flags & 0x40), "STD/STOSW or REPE SCASW");
    std::cout << "PASS PC286 read-only aliases and restartable protected strings\n";
}

void RealModeLoadall(Vfes_286 &dut) {
    constexpr unsigned ds = 0x226820, es = 0x3394e0, ss = 0x37a600;
    constexpr uint8_t caller[] {
        0xb8,0x66,0x55,0x8e,0xd8, // MOV AX,5566h / MOV DS,AX. Image reads are physical.
        0x0f,0x05,0xf4,           // LOADALL / stale HLT must never retire
    };
    constexpr uint8_t program[] {
        0x60,0x9c,                // PUSHA / PUSHF on the hidden stack
        0x1e,0x16,0x0e,0x06,     // PUSH DS / SS / CS / ES (visible selectors)
        0xeb,0x01,0xf4,           // near branch preserves the hidden CS base
        0xf3,0xa5,                // REP MOVSW, DF set, two words
        0x07,                     // POP ES reloads the same visible selector
        0x26,0xa3,0xa0,0x02,     // MOV ES:[02a0h],AX
        0xc5,0x1e,0x60,0x01,     // LDS BX,[0160h] via the old hidden DS
        0x89,0x17,                // MOV [BX],DX via reloaded DS
        0x56,0x57,                // PUSH SI / PUSH DI
        0x8c,0xd0,0x8e,0xd0,     // MOV AX,SS / MOV SS,AX
        0x53,                     // PUSH BX via reloaded SS
        0xea,0xa0,0,0,0x12,      // JMP FAR 1200h:00a0h reloads CS
    };
    // Both reset and a same-selector far jump must restore writable CS.
    constexpr uint8_t target[] {0xb8,0x5c,0x45,0x2e,0xa3,0,4,0xf4};
    constexpr unsigned registers[] {0xabcd,2,0xd37a,0xb456,0x400,0xb00b,0x122,0x242};
    enum class Image { Valid, OddCode, RamDrive, LastByte, Protected, NotPresent, ReadOnlyStack,
                       ShortData, RelocatedIdt, StoreCode, ModifyCode, StoreTable, WritableCode };
    constexpr Image cases[] {Image::Valid, Image::OddCode, Image::RamDrive, Image::LastByte,
                             Image::Protected, Image::NotPresent, Image::ReadOnlyStack, Image::ShortData,
                             Image::RelocatedIdt, Image::StoreCode, Image::ModifyCode, Image::StoreTable,
                             Image::WritableCode};
    for (unsigned waits : {0, 1, 7}) for (Image image : cases) {
        const bool blocked = image == Image::StoreCode || image == Image::ModifyCode || image == Image::StoreTable;
        const bool ramdrive = image == Image::RamDrive;
        const bool valid = blocked || image == Image::Valid || image == Image::OddCode || ramdrive ||
                           image == Image::LastByte || image == Image::WritableCode;
        const unsigned cs = image == Image::Valid ? 0x115240 : 0x115241;
        const unsigned entry = image == Image::LastByte ? 0xffff : 0x180;
        Memory mem;
        mem.extended_write_end = 4 << 20;
        mem.data_waits = mem.code_waits = waits;
        const auto put = [&](unsigned a, unsigned v) {
            mem.bytes[a] = uint8_t(v);
            mem.bytes[a + 1] = uint8_t(v >> 8);
        };
        const auto word = [&](unsigned a) { return mem.bytes[a] | (unsigned(mem.bytes[a + 1]) << 8); };
        const auto cache = [&](unsigned a, unsigned base, unsigned access) {
            put(a, base);
            put(a + 2, (access << 8) | (base >> 16));
            put(a + 4, 0xffff);
        };
        std::fill(mem.bytes.begin() + 0x800, mem.bytes.begin() + 0x866, 0);
        put(0x806, 0xfff0 | (image == Image::Protected));
        put(0x818, 0xfe7d); // IF, DF and status flags, plus reserved bits to normalize
        put(0x81a, entry);
        put(0x81e, 0x2300);
        put(0x820, 0x4500);
        put(0x822, 0x1200);
        put(0x824, 0x3400);
        for (unsigned i = 0; i < 8; ++i) put(0x834 - 2 * i, registers[i]);
        // RAMDrive 1.19 loads all four real-mode caches with access byte 82h.
        const unsigned data_access = ramdrive ? 0x82 : 0x93;
        cache(0x836, es, data_access);
        cache(0x83c, cs, ramdrive ? 0x82 : 0x9b);
        cache(0x842, ss, image == Image::ReadOnlyStack ? 0x91 : data_access);
        cache(0x848, ds, image == Image::NotPresent ? 0x02 : data_access);
        if (image == Image::ShortData) put(0x84c, 0x7fff);
        if (image == Image::RelocatedIdt) put(0x85a, 0x400);
        put(0x85e, 0x03ff); // IDTR limit
        put(ds + 0x120, 0x1133);
        put(ds + 0x122, 0x5577);
        put(ds + 0x160, 0x310);
        put(ds + 0x162, 0x2300);
        std::copy(std::begin(caller), std::end(caller), mem.bytes.begin() + 0x71100);
        std::copy(std::begin(program), std::end(program), mem.bytes.begin() + cs + 0x180);
        constexpr uint8_t save[]{
            0x2e,0x0f,0x01,0x06,0x01,0x04, // SGDT CS:[0401h]
            0x0f,0x01,0xe0,0xf4            // SMSW AX, HLT
        };
        if (blocked || image == Image::WritableCode) {
            // Write via the hidden CS base before the next far transfer.
            constexpr uint8_t store[] {0x2e,0xa3,0,4,0xf4};
            constexpr uint8_t modify[] {0x2e,0xff,0x06,0,4,0xf4};
            auto at = mem.bytes.begin() + cs + entry;
            if (image == Image::StoreCode) std::copy(std::begin(store), std::end(store), at);
            else if (image == Image::ModifyCode) std::copy(std::begin(modify), std::end(modify), at);
            else std::copy(std::begin(save), std::end(save), at);
            if (image == Image::WritableCode) {
                cache(0x83c, cs, 0x92);
                put(0x806, 0xfff2);
                put(0x84e, 0x3412);
                put(0x850, 0x0056);
                put(0x852, 0xa39e);
            }
        }
        mem.bytes[cs + 0xffff] = 0xf4;
        std::copy(std::begin(target), std::end(target), mem.bytes.begin() + 0x120a0);
        Begin(dut, true, 0x7100, 0x100, 0, 0x7777, 0x83);
        bool entered = false;
        for (unsigned i = 0; i < 2048 && !dut.halted && !dut.unsupported; ++i) {
            if (dut.phase == Ts && dut.status == Code && dut.address == cs + entry) {
                Require(valid && mem.operands.size() == 51,
                        "LOADALL redirected before image completion");
                // The first table Ts starts one clock after dispatch.
                Require(mem.tick - mem.operands[0].tick == 194 + 51 * waits,
                        "LOADALL changed its execution clocks or lost a READY wait");
                Require(dut.lanes == (entry == 0xffff ? 1 : (cs & 1) ? 2 : 3),
                        "LOADALL physical code lanes");
                entered = true;
            }
            mem.Step(dut);
        }
        unsigned beat = 0;
        const auto expect = [&](unsigned status, unsigned address) {
            Require(beat < mem.operands.size(), "LOADALL missing operand");
            const auto &b = mem.operands[beat++];
            Require(b.status == status && b.addr == address && b.lanes == 3,
                    "LOADALL operand order, address or width at beat " + std::to_string(beat));
        };
        if (!valid) {
            Require(dut.unsupported && !dut.halted && !entered && dut.cs == 0x7100 &&
                    dut.ip == 0x105 && dut.al == 0x66 && dut.cx == 0x7777 && dut.flags == 0x83 &&
                    mem.operands.size() == 51,
                    "LOADALL unsupported image must stop without publishing state");
            while (beat < mem.operands.size()) expect(MemRead, 0x800 + 2 * beat);
            continue;
        }
        for (unsigned a = 0x800; a <= 0x864; a += 2) expect(MemRead, a);
        if (blocked) {
            Require(entered && dut.unsupported && dut.ip == entry && mem.operands.size() == 51,
                    "LOADALL allowed a write through read-only CS");
            Begin(dut, true, 0x1200, 0xa0, 0);
            for (unsigned i = 0; i < 128 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
            expect(MemWrite, 0x12400);
            Require(dut.halted && !dut.unsupported && dut.ip == 0xa8 && word(0x12400) == 0x455c &&
                    beat == mem.operands.size(), "LOADALL code restriction survived reset");
            continue;
        }
        if (image == Image::WritableCode) {
            for (unsigned i = 0; i < 6; i += 2) expect(MemWrite, cs + 0x401 + i);
            Require(entered && dut.halted && !dut.unsupported && dut.ip == entry + sizeof(save) &&
                    (dut.register_image[0] & 0xffff) == 0xfff2 && word(cs + 0x401) == 0xa39e &&
                    word(cs + 0x403) == 0x3412 && word(cs + 0x405) == 0xff56 &&
                    beat == mem.operands.size(), "LOADALL writable CS, GDTR and MSW");
            continue;
        }
        if (image == Image::LastByte) {
            Require(entered && dut.halted && !dut.unsupported && dut.ip == 0 &&
                    mem.operands.size() == 51, "LOADALL low-byte segment limit");
            continue;
        }
        Require(entered && dut.halted && !dut.unsupported && dut.cs == 0x1200 && dut.ip == 0xa8 &&
                dut.al == 0x5c && dut.cx == 0 && dut.flags == 0x0e57, "LOADALL final state or CS reload");
        for (unsigned i = 0; i < 8; ++i) expect(MemWrite, ss + 0x3f0 + 2 * i); // PUSHA
        for (unsigned i = 0; i < 5; ++i) expect(MemWrite, ss + 0x3ee - 2 * i);
        for (unsigned i = 0; i < 8; ++i)
            Require(word(ss + 0x3fe - 2 * i) == registers[i], "LOADALL register image or hidden SS");
        Require(word(ss + 0x3ee) == 0x0e57 && word(ss + 0x3ec) == 0x2300 &&
                word(ss + 0x3ea) == 0x4500 && word(ss + 0x3e8) == 0x1200,
                "LOADALL flags or visible segment selectors");
        for (unsigned i = 0; i < 2; ++i) {
            expect(MemRead, ds + 0x122 - 2 * i);
            expect(MemWrite, es + 0x242 - 2 * i);
        }
        Require(word(es + 0x240) == 0x1133 && word(es + 0x242) == 0x5577, "LOADALL hidden DS/ES copy");
        expect(MemRead, ss + 0x3e6);
        expect(MemWrite, 0x342a0);
        expect(MemRead, ds + 0x160);
        expect(MemRead, ds + 0x162);
        expect(MemWrite, 0x23310);
        expect(MemWrite, ss + 0x3e6);
        expect(MemWrite, ss + 0x3e4);
        expect(MemWrite, 0x453e2);
        expect(MemWrite, 0x12400);
        Require(word(0x12400) == 0x455c, "LOADALL code restriction survived far jump");
        Require(word(ss + 0x3e6) == 0x11e && word(ss + 0x3e4) == 0x23e, "LOADALL MOVSW direction");
        Require(word(0x342a0) == 0xabcd && word(0x23310) == 0xd37a && word(0x453e2) == 0x310 &&
                beat == mem.operands.size() && !mem.writes, "LOADALL real-mode segment reloads");
    }
    std::cout << "PC286 native: LOADALL 51 words, READY waits, hidden bases and segment reloads PASS\n";
}

void WarmShortBranches(Vfes_286 &dut) {
    // At zero waits the 286 PRM gives 7 + target bytes for either
    // short branch. Time target fetches independently of HLT. Include
    // both INC CX encodings and both immediate MOV widths.
    struct Target {
        std::vector<uint8_t> bytes;
        unsigned clocks, final_al, final_cx;
    };
    const Target programs[] = {
        {{0x90},           3, 0,    0},      // NOP
        {{0x0c,3},         3, 3,    0},      // OR AL,03h
        {{0x41},           2, 0,    8},      // INC CX
        {{0xff,0xc1},      2, 0,    8},      // INC CX
        {{0xb0,0x33},      2, 0x33, 0},      // MOV AL,33h
        {{0xb9,0x34,0x12}, 2, 0,    0x1234}, // MOV CX,1234h
    };
    for (unsigned branch : {0x75, 0xeb}) {
        for (const auto &program : programs) {
            Memory mem;
            constexpr unsigned start = 0x100;
            const unsigned length = program.bytes.size();
            std::copy(program.bytes.begin(), program.bytes.end(), mem.bytes.begin() + start);
            mem.bytes[start + length] = branch;
            mem.bytes[start + length + 1] = uint8_t(0 - length - 2);
            mem.bytes[start + length + 2] = 0xf4;
            Begin(dut, true, 0, start, 0);
            unsigned last = 0, targets = 0;
            for (unsigned t = 0; t < 128 && !dut.halted && !dut.unsupported && targets < 9; ++t) {
                if (dut.phase == Ts && dut.status == Code && dut.address == start) {
                    if (targets)
                        Require(t - last == 7 + length + program.clocks, "warm short branch refill interval");
                    last = t;
                    ++targets;
                }
                mem.Step(dut);
            }
            // The ninth fetch begins after eight completed iterations.
            Require(targets == 9 && dut.al == program.final_al && dut.cx == program.final_cx,
                    "warm short branch target or register result");
        }
    }
}

void CountBranches(Vfes_286 &dut) {
    // Intel 210498-005, JCXZ and LOOP/LOOPcond. Run a NOP before
    // each branch to separate queued execution from cold dispatch.
    for (unsigned op : {0xe0, 0xe1, 0xe2, 0xe3}) {
        Memory mem;
        const uint8_t bytes[] = {0x90, uint8_t(op), 0xfd, 0x41, 0xf4};
        std::copy(std::begin(bytes), std::end(bytes), mem.bytes.begin());
        const unsigned flags = op == 0xe1 ? 0x40 : 0;
        Begin(dut, true, 0, 0, 0, op == 0xe3 ? 0 : 9, flags);
        unsigned targets = 0;
        for (unsigned tick = 0; tick < 128 && targets < 9; ++tick) {
            if (dut.phase == Ts && dut.status == Code && dut.address == 0) {
                Require(tick == targets * (8 + 1 + 3), "queued count branch target interval");
                ++targets;
            }
            mem.Step(dut);
        }
        Require(targets == 9 && dut.cx == (op == 0xe3 ? 0 : 1), "count branch target or CX");

        Begin(dut, true, 0, 0, 0, 1, flags);
        unsigned fall = 0;
        for (unsigned tick = 1; tick < 48 && !dut.halted; ++tick) {
            const auto ip = dut.ip;
            mem.Step(dut);
            if (ip == 1 && dut.ip == 3) fall = tick;
            if (ip == 3 && dut.ip == 4)
                Require(fall && tick - fall == 4, "queued count branch fall-through interval");
        }
        Require(fall && dut.halted && dut.cx == (op == 0xe3 ? 2 : 1), "missing count branch fall-through");
    }
}

void WarmMemoryLoopRates(Vfes_286 &dut) {
    // See the loop shapes in the 2026-11-15 PC386 lute timing study. These
    // are a CPU-clock diagnostic independent of the private game's media.
    constexpr unsigned counter = 0x200, flag = 0x202, iterations = 257;
    constexpr uint8_t calibration[] {
        0xff,0x06,0x00,0x02,       // INC word [counter]
        0x83,0x3e,0x02,0x02,0,    // CMP word [flag],0
        0x74,0xf5,0xf4,            // JE back / HLT
    };
    constexpr uint8_t delay[] {
        0xff,0x0e,0x00,0x02,       // DEC word [counter]
        0x75,0xfa,0xf4,            // JNE back / HLT
    };
    constexpr uint8_t delay_with_continuation[] {
        0xff,0x0e,0x00,0x02,       // DEC word [counter]
        0x75,0xfa,                 // JNE back
        0xff,0x06,0x04,0x02,       // INC word [blocks], as in the timed delay probe
        0x83,0x3e,0x02,0x02,8,    // CMP word [flag],8
        0x72,0x00,0xf4,            // JB to the test's HLT
    };
    constexpr uint8_t compare_first[] {
        0x83,0x3e,0x02,0x02,0,    // CMP word [flag],0
        0xff,0x0e,0x00,0x02,       // DEC word [counter]
        0x75,0xf5,0xf4,            // JNE back / HLT
    };
    const auto run = [&](const auto &program, bool calibrating, unsigned waits, unsigned ip) {
        Memory mem;
        mem.code_waits = mem.data_waits = waits;
        std::copy(std::begin(program), std::end(program), mem.bytes.begin() + ip);
        const auto word_at = [&](unsigned a) { return mem.bytes[a] | (unsigned(mem.bytes[a + 1]) << 8); };
        mem.bytes[counter] = calibrating ? 0 : uint8_t(iterations);
        mem.bytes[counter + 1] = calibrating ? 0 : uint8_t(iterations >> 8);
        mem.bytes[flag] = mem.bytes[flag + 1] = 0;
        Begin(dut, true, 0, ip, 0);
        unsigned starts = 0;
        const unsigned loop_bytes = program[0] == 0x83 || calibrating ? 11 : 6;
        for (unsigned i = 0; i < 32'000 && !dut.halted && !dut.unsupported; ++i) {
            if (dut.phase == Ts && dut.status == Code) {
                if (dut.address == ip) {
                    // With a stretched final write, the redirect can be
                    // ready before the bus. Never lose that operand.
                    Require(word_at(counter) == (calibrating ? starts : iterations - starts),
                            "short branch overtook the counter write");
                    ++starts;
                }
                // The last iteration falls through and may execute the suffix.
                const unsigned last = (dut.address & ~1u) + ((dut.lanes & 2) != 0);
                Require(starts == iterations || last < ip + loop_bytes + 6,
                        "prefetched more than six bytes past a taken branch");
            }
            if (calibrating && word_at(counter) == iterations) mem.bytes[flag] = 1;
            mem.Step(dut);
        }
        std::vector<unsigned> strobes;
        for (const auto &beat : mem.operands)
            if (beat.status == MemWrite && beat.addr == counter) strobes.push_back(beat.tick);
        Require(starts == iterations && dut.halted && dut.ip == ip + sizeof(program) && strobes.size() == iterations &&
                word_at(counter) == (calibrating ? iterations : 0), "warm memory loop executed the wrong number of iterations");
        constexpr unsigned skip = 8; // exclude pipeline startup
        return double(strobes.back() - strobes[skip]) / (iterations - 1 - skip);
    };
    for (unsigned waits : {0, 1, 4}) {
        const double cal = run(calibration, true, waits, 0x101), dec = run(delay, false, waits, 0x100);
        // Aligned DEC [disp16] plus taken JNE, with all bytes available.
        if (!waits) Require(dec == 7 + 7 + 4, "aligned DEC/JNE loop clocks");
        std::cout << std::fixed << std::setprecision(3) << "PC286 native: warm RAM wait clocks=" << waits
                  << ", calibration=" << cal << ", delay=" << dec << ", delay/calibration=" << dec / cal
                  << std::defaultfloat << '\n';
        const auto odd = run(delay, false, waits, 0x101);
        std::cout << "PC286 native: warm loop order and alignment, wait clocks=" << waits
                  << ", calibration even/odd=" << run(calibration, true, waits, 0x100) << '/' << cal
                  << ", delay even/odd=" << dec << '/' << odd
                  << ", compare-first even/odd=" << run(compare_first, false, waits, 0x100)
                  << '/' << run(compare_first, false, waits, 0x101) << '\n';
        const auto continued = run(delay_with_continuation, false, waits, 0x100);
        const auto continued_odd = run(delay_with_continuation, false, waits, 0x101);
        Require(continued == dec && continued_odd == odd, "wrong-path code changed taken loop timing");
        std::cout << "PC286 native: warm delay with following instructions, wait clocks=" << waits
                  << ", delay even/odd=" << continued
                  << '/' << continued_odd
                  << ", delay/calibration=" << continued / cal << '\n';
    }
}

void OddOperand(Vfes_286 &dut) {
    Memory mem;
    mem.data_waits = 2;
    const std::array<uint8_t,15> rom {
        0xb8, 0x23, 0x01,             // MOV AX,0123h
        0x89, 0x06, 0x01, 0x01,       // MOV [0101h],AX
        0x8b, 0x1e, 0x01, 0x01,       // MOV BX,[0101h]
        0x88, 0xf8,                   // MOV AL,BH
        0xe6, 0x61                    // OUT 61h,AL
    };
    std::copy(rom.begin(), rom.end(), mem.bytes.begin());
    mem.bytes[rom.size()] = 0xf4;
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 128 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && !dut.unsupported && dut.ip == 16 && mem.writes == 1 &&
            mem.last_port == 0x61 && mem.last_io == 1, "odd operand program did not finish");
    Require(mem.bytes[0x100] == 0xcc && mem.bytes[0x101] == 0x23 &&
            mem.bytes[0x102] == 1 && mem.bytes[0x103] == 0xcc, "odd word clobbered its neighbour");
    Require(mem.operands.size() == 4, "phantom or missing split transfers");
    for (unsigned i = 0; i < 4; ++i) {
        const auto beat = mem.operands[i];
        Require(beat.status == (i < 2 ? MemWrite : MemRead) && beat.addr == 0x101 + (i & 1) &&
                beat.lanes == (i & 1 ? 1 : 2), "odd word lane or order");
        if (i & 1) Require(beat.tick - mem.operands[i - 1].tick == 4,
                          "odd word second Ts must replace the completed, stretched Tc");
    }
}

void SoftwareInterrupt(Vfes_286 &dut) {
    Memory mem;
    const std::array<uint8_t,24> code {
        0xb8, 0x00, 0x30,             // MOV AX,3000h
        0x8e, 0xd0,                   // MOV SS,AX
        0xbc, 0x07, 0x01,             // MOV SP,0107h (odd stack)
        0xb8, 0x7b, 0x00,             // MOV AX,007bh
        0x54, 0x5b,                   // PUSH SP / POP BX
        0x89, 0x1e, 0x00, 0x02,       // MOV [0200h],BX
        0xfb,                         // STI
        0xe8, 0x1b, 0x00,             // CALL 0130h
        0xe6, 0x61, 0xf4              // OUT 61h,AL / HLT
    };
    const std::array<uint8_t,5> sub {0x50, 0xcd, 0x40, 0x5b, 0xc3};  // PUSH AX / INT 40h / POP BX / RET
    const std::array<uint8_t,3> isr {0xb0, 0x3b, 0xcf};              // MOV AL,3bh / IRET
    const std::array<uint8_t,4> vector {0x01, 0x00, 0x00, 0x40};
    std::copy(code.begin(), code.end(), mem.bytes.begin() + 0x20100);
    std::copy(sub.begin(), sub.end(), mem.bytes.begin() + 0x20130);
    std::copy(isr.begin(), isr.end(), mem.bytes.begin() + 0x40001);
    std::copy(vector.begin(), vector.end(), mem.bytes.begin() + 0x100);

    Begin(dut, true, 0x2000, 0x100, 0);
    bool saw_isr = false;
    for (unsigned i = 0; i < 512 && !dut.halted && !dut.unsupported; ++i) {
        if (dut.phase == Ts && dut.status == Code && dut.address == 0x40001) {
            Require(dut.lanes == 2 && !(dut.flags & 0x300), "interrupt entry did not clear IF/TF");
            saw_isr = true;
        }
        mem.Step(dut);
    }
    const auto word = [&](unsigned a) { return mem.bytes[a] | (unsigned(mem.bytes[a + 1]) << 8); };
    Require(saw_isr && dut.halted && !dut.unsupported && dut.ip == 0x118 && dut.flags == 0x202 &&
            mem.writes == 1 && mem.last_port == 0x61 && mem.last_io == 0x3b,
            "INT/IRET/CALL/RET did not resume the caller");
    Require(word(0x0200) == 0x0107, "PUSH SP stored the decremented rather than old SP");
    Require(word(0x30105) == 0x115 && word(0x30103) == 0x7b &&
            word(0x30101) == 0x0202 && word(0x300ff) == 0x2000 && word(0x300fd) == 0x133,
            "wrong real-mode frame on SS:SP");
    const auto count_vector = [&](unsigned addr) {
        return std::count_if(mem.operands.begin(), mem.operands.end(), [&](const Beat &beat) {
            return beat.status == MemRead && beat.addr == addr && beat.lanes == 3;
        });
    };
    Require(count_vector(0x100) == 1 && count_vector(0x102) == 1, "INT bypassed guest IVT reads");
    const uint8_t far_caller[] {
        0xbc, 0x00, 0x02, 0xb8, 0x00, 0x40, 0x50, 0xb8, 1, 0, 0x50, 0xca, 4, 0
    }; // MOV SP,0200h / PUSH 4000h / PUSH 1 / RETF 4
    const uint8_t far_target[] {0x89, 0xe3, 0x89, 0x1e, 0, 2, 0xf4};  // store SP at 0200h
    std::copy(std::begin(far_caller), std::end(far_caller), mem.bytes.begin());
    std::copy(std::begin(far_target), std::end(far_target), mem.bytes.begin() + 0x40001);
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 128 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == 8 && word(0x0200) == 0x204,
            "far return did not update CS:IP and adjust SP");
    std::cout << "PC286 native: real-mode CALL/RET, RETF and INT/IRET PASS\n";
}

void ExternalInterrupt(Vfes_286 &dut) {
    Memory mem;
    const uint8_t caller[] {
        0xfa,                         // CLI while a request is pending
        0xbc, 0x00, 0x02,             // MOV SP,0200h
        0xfb,                         // STI
        0xb0, 0x55,                   // MOV AL,55h must finish in the STI shadow
        0xf4,                         // HLT at IP=7, second IRQ wakes it
        0xb0, 0x77, 0xf4              // MOV AL,77h / HLT
    };
    const uint8_t handler[] {0xa2,0x01,0x03,0xcf}; // MOV [0301h],AL / IRET
    std::copy(std::begin(caller), std::end(caller), mem.bytes.begin() + 0x10000);
    std::copy(std::begin(handler), std::end(handler), mem.bytes.begin() + 0x20100);
    mem.bytes[0x168] = 0; mem.bytes[0x169] = 1;    // Vector 5ah = 2000:0100
    mem.bytes[0x16a] = 0; mem.bytes[0x16b] = 0x20;
    const auto word_at = [&](unsigned a) { return mem.bytes[a] | (unsigned(mem.bytes[a + 1]) << 8); };
    Begin(dut, true, 0x1000, 0, 0);
    dut.intr = 1;
    unsigned beats = 0, tc = 0, first_complete = 0, halt_count = 0;
    unsigned visited = 0;
    for (unsigned i = 0; i < 256 && !dut.unsupported; ++i) {
        if (dut.halted && halt_count == 0) {
            Require(beats == 2 && visited == 1 && dut.ip == 8 && dut.al == 0x55 &&
                    mem.bytes[0x301] == 0x55, "first INTR skipped the instruction after STI");
            halt_count = 1;
            dut.intr = 1;
        } else if (dut.halted && halt_count == 1 && beats == 4) break;
        if (dut.phase == Ts && dut.status == Inta) {
            tc = 0;
            const bool second = beats & 1;
            // Request the bus during the first acknowledge of the first
            // interrupt. The locked pair has no grant window, even in Ti.
            if (!beats) dut.hold = 1;
            Require(dut.lanes == (second ? 1 : 0) && !dut.address &&
                    (!second || i == first_complete + 4), "INTA vector lane or three-clock Ti gap");
            Require(dut.ip == (halt_count ? 8 : 7), "INTA was not at a reserved instruction boundary");
            ++beats;
        }
        if (dut.hold) Require(!dut.hlda, "HOLD split the INTA pair");
        if (dut.phase == Ts && dut.status == Code && dut.address == 0x20100) {
            Require(!(dut.flags & 0x300) && word_at(0x1fa) == (halt_count ? 8 : 7) &&
                    word_at(0x1fc) == 0x1000 && word_at(0x1fe) == 0x202,
                    "external interrupt return frame or IF/TF");
            ++visited;
        }
        if (dut.phase == Tc && dut.status == Inta) {
            dut.ready = 1;
            dut.rdata = dut.lanes == 1 ? 0x935a : 0x0044; // only the second low byte is the vector
            ++tc;
            const bool first = dut.lanes == 0;
            Clock(dut);
            if (first) {
                dut.intr = 0;
                first_complete = i;
            } else if (tc == 1) {
                Require(dut.phase == Tc && dut.status == Inta, "second INTA omitted the required extra Tc");
            } else {
                Require(tc == 2 && dut.phase != Tc, "vector INTA did not complete");
                if (dut.hold) {
                    Require(!dut.hlda && dut.phase == Ti, "missing Ti after vector");
                    Clock(dut);
                    Require(dut.hlda, "pending HOLD lost after vector");
                    Clock(dut);
                    dut.hold = 0;
                    dut.eval();
                }
            }
        } else mem.Step(dut);
    }
    Require(dut.halted && !dut.unsupported && dut.cs == 0x1000 && dut.ip == sizeof(caller) &&
            dut.al == 0x77 && beats == 4 && visited == 2, "INTR/IRET did not resume after HLT");
    std::cout << "PC286 native: maskable interrupt, split INTA and HLT wake PASS\n";
}

void InterruptibleRep(Vfes_286 &dut) {
    // INTR arrives during element two. The last CMPSB case ends on its
    // comparison despite nonzero CX. Only that case must skip the prefixes.
    enum { Movs, Stos, Cmps, CmpsEnd, Ins, Outs };
    for (auto test : {Movs, Stos, Cmps, CmpsEnd, Ins, Outs}) for (unsigned waits : {0, 2}) {
        Memory mem;
        mem.code_waits = mem.data_waits = waits;
        const bool backwards = test == Stos, compare = test == Cmps || test == CmpsEnd;
        const unsigned count = test == CmpsEnd ? 2 : compare ? 3 : 4;
        const unsigned size = compare ? 1 : 2;
        const unsigned flags = backwards ? 0x602 : 0x202;
        const bool dest_only = backwards || test == Ins;
        const auto si = [&](unsigned n) { return 0x301 + (dest_only ? 0 : n * size); };
        const auto di = [&](unsigned n) { return backwards ? 0x407 - 2 * n : 0x401 + (test == Outs ? 0 : n * size); };
        const uint8_t opcode = test == Ins ? 0x6d : test == Outs ? 0x6f : compare ? 0xa6 : backwards ? 0xab : 0xa5;
        const uint8_t caller[] {
            0xbc,0x00,0x02, 0xbe,0x01,0x03, 0xbf,uint8_t(di(0)),0x04, // SP, SI, DI
            0x2e,0xf3,opcode, // CS: REP
            0x89,0x36,0x20,0x05, 0x89,0x3e,0x22,0x05, 0xf4 // save SI, DI and halt
        };
        const uint8_t handler[] {
            0x89,0x0e,0x00,0x05, 0x89,0x36,0x02,0x05, 0x89,0x3e,0x04,0x05,
            0xfc,0xb0,0xa5,0xcf // save CX, SI, DI, then CLD / MOV AL,a5h / IRET
        };
        const uint8_t vector[] {0,1,0,0x20};
        std::copy(std::begin(caller), std::end(caller), mem.bytes.begin() + 0x10000);
        std::copy(std::begin(handler), std::end(handler), mem.bytes.begin() + 0x20100);
        std::copy(std::begin(vector), std::end(vector), mem.bytes.begin() + 0x168);
        for (unsigned n = 0; n < 8; ++n) {
            mem.bytes[0x10301 + n] = 0x10 + n;
            if (compare) mem.bytes[0x401 + n] = 0x10 + n + (n == count - 1);
        }
        const auto word = [&](unsigned a) { return mem.bytes[a] | (unsigned(mem.bytes[a + 1]) << 8); };
        Begin(dut, true, 0x1000, 0, 0x5a, 4, flags);
        unsigned acks = 0, ports = 0;
        for (unsigned t = 0; t < 1024 && !dut.halted && !dut.unsupported; ++t) {
            if (dut.phase == Ts && dut.status == (dest_only ? MemWrite : MemRead) &&
                dut.address == (dest_only ? di(1) : 0x10000 + si(1))) dut.intr = 1;
            if (dut.phase == Ts && dut.status == Inta) {
                Require(dut.cx == 2 && mem.operands.size() == (test == Movs ? 8 : 4) &&
                        ports == (test == Ins || test == Outs ? 2 : 0),
                        "REP must acknowledge only after two complete elements");
                ++acks;
            }
            if (dut.phase == Tc && dut.status == Inta) {
                dut.ready = 1;
                dut.rdata = 0x5a;
                if (!dut.lanes) dut.intr = 0;
                Clock(dut);
            } else if (dut.phase == Tc && (dut.status == Read || dut.status == Write)) {
                Require(dut.address == 0 && dut.lanes == 3 && ports < count &&
                        dut.status == (test == Ins ? Read : Write), "unexpected REP port transfer");
                dut.ready = 1;
                dut.rdata = word(0x10000 + si(0) + ports * size);
                if (test == Outs) Require(dut.wdata == dut.rdata, "REP OUTSW word across IRET");
                ++ports;
                Clock(dut);
            } else mem.Step(dut);
        }
        Require(dut.halted && !dut.unsupported && acks == 2 && dut.cs == 0x1000 &&
                dut.ip == sizeof(caller), "REP interrupt did not return");
        Require(word(0x1fa) == (test == CmpsEnd ? 12 : 9) && word(0x1fc) == 0x1000 &&
                word(0x1fe) == (compare ? (test == CmpsEnd ? 0x297 : 0x246) : flags),
                "REP stacked wrong prefix, next IP or flags");
        Require(word(0x500) == 2 && word(0x502) == si(2) && word(0x504) == di(2) &&
                dut.cx == 4 - count && word(0x520) == si(count) && word(0x522) == di(count) &&
                dut.flags == (compare ? 0x297 : flags), "REP index, count or flags across IRET");
        unsigned src = 0, dst = 0;
        for (const auto &beat : mem.operands) {
            if (beat.addr >= 0x10301 && beat.addr <= 0x10308) {
                Require(beat.status == MemRead && beat.addr == 0x10301 + src, "REP source order");
                ++src;
            }
            if (beat.addr >= 0x401 && beat.addr <= 0x408) {
                Require(beat.status == (compare ? MemRead : MemWrite) &&
                        beat.addr == di(dst / size) + dst % size, "REP destination order");
                ++dst;
            }
        }
        Require(src == (dest_only ? 0 : count * size) && dst == (test == Outs ? 0 : count * size) &&
                ports == (test == Ins || test == Outs ? count : 0),
                "REP transferred a byte twice or skipped one");
        for (unsigned n = 0; !compare && test != Outs && n < count; ++n)
            Require(word(di(n)) == (backwards ? (n < 2 ? 0x5a : 0xa5) : word(0x10301 + n * size)),
                    "REP word data before or after IRET");
    }
}

void StackSegmentInterruptShadow(Vfes_286 &dut) {
    for (bool pop : {false, true}) {
        Memory mem;
        std::vector<uint8_t> caller {0xbc,0x00,0x02,0xb8,0x00,0x30}; // SP=0200, AX=3000
        if (pop) caller.push_back(0x50); // PUSH AX
        caller.push_back(0xfb); // STI shadow must cover MOV/POP SS.
        if (pop) caller.push_back(0x17);
        else caller.insert(caller.end(), {0x8e,0xd0});
        caller.insert(caller.end(), {0xbc,0x00,0x03,0xf4}); // MOV SP,0300 / HLT
        std::copy(caller.begin(), caller.end(), mem.bytes.begin() + 0x10000);
        mem.bytes[0x168] = 0; mem.bytes[0x169] = 1;
        mem.bytes[0x16a] = 0; mem.bytes[0x16b] = 0x20;
        mem.bytes[0x20100] = 0xcf;
        Begin(dut, true, 0x1000, 0, 0);
        dut.intr = 1;
        unsigned beats = 0;
        for (unsigned i = 0; i < 128 && !dut.halted && !dut.unsupported; ++i) {
            if (dut.phase == Ts && dut.status == Inta) {
                ++beats;
                Require(dut.ip == caller.size() - 1, "MOV/POP SS failed to protect the next instruction");
            }
            if (dut.phase == Tc && dut.status == Inta) {
                dut.ready = 1;
                dut.rdata = 0x5a;
                if (!dut.lanes) dut.intr = 0;
                Clock(dut);
            } else mem.Step(dut);
        }
        Require(dut.halted && beats == 2 && mem.bytes[0x302fa] == caller.size() - 1 &&
                mem.bytes[0x302fb] == 0 && mem.bytes[0x302fc] == 0 &&
                mem.bytes[0x302fd] == 0x10, "interrupt frame did not use both the new SS and SP");
    }
}

void RealModeFlags(Vfes_286 &dut) {
    // Detect a 286 the way DOS does. Save the value seen by PUSHF
    // after each path, including an IRET with IOPL and NT set.
    constexpr uint8_t code[]{
        0x68,0xff,0xfe, 0x9d, 0x9c,0x58, // POPF (except TF), PUSHF / POP AX
        0x68,0x00,0x00, 0x9d, 0x9c,0x59, // clear writable flags, sample in CX
        0x68,0x41,0x70, 0x0e,            // push flags and CS
        0x68,0x14,0x00, 0xcf,            // push return IP / IRET
        0x9c,0x5a,0xf4
    };
    Memory mem;
    std::copy(std::begin(code), std::end(code), mem.bytes.begin());
    BeginRegisters(dut, true, 0, 0, {0,0,0,0,0x200}, 2, 0, 0, 0);
    for (unsigned i = 0; i < 256 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == sizeof(code) && dut.register_image[0] == 0x00020ed7 &&
            dut.register_image[1] == 0x43 && dut.flags == 0x43 &&
            dut.register_image[2] == 0x200, "real-mode POPF/IRET writable bits");
}

void IntegerFlags(Vfes_286 &dut) {
    Memory mem;
    const uint8_t code[] {
        0xbc, 0x00, 0x02,             // MOV SP,0200h
        0xb8, 0xff, 0x7f,             // MOV AX,7fffh
        0x05, 0x01, 0x00,             // ADD AX,1
        0x9c, 0x5b,                   // PUSHF / POP BX
        0x89, 0x1e, 0x00, 0x01,       // save signed-overflow flags to [0100h]
        0xb8, 0xff, 0xff,             // MOV AX,ffffh
        0x05, 0x01, 0x00,             // ADD AX,1 (carry set)
        0xc7, 0x06, 0x03, 0x01, 0x00, 0x10, // MOV word [0103h],1000h
        0x83, 0x16, 0x03, 0x01, 0xff, // ADC word [0103h],-1 (carry set again)
        0x1d, 0x00, 0x00,             // SBB AX,0 => ffffh
        0x81, 0x3e, 0x03, 0x01, 0x00, 0x10, // CMP word [0103h],1000h
        0xa8, 0x80,                   // TEST AL,80h (only SF set)
        0xf4
    };
    std::copy(std::begin(code), std::end(code), mem.bytes.begin());
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 256 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == sizeof(code) && dut.al == 0xff && dut.flags == 0x82,
            "arithmetic, borrow or CMP final state: IP=" + std::to_string(dut.ip) +
            " AL=" + std::to_string(dut.al) + " FLAGS=" + std::to_string(dut.flags) +
            " HLT=" + std::to_string(dut.halted) + " unsupported=" + std::to_string(dut.unsupported));
    Require(mem.bytes[0x100] == 0x96 && mem.bytes[0x101] == 0x08,
            "signed-ADD flags did not match 7fffh + 1");
    Require(mem.bytes[0x102] == 0xcc && mem.bytes[0x103] == 0 &&
            mem.bytes[0x104] == 0x10 && mem.bytes[0x105] == 0xcc,
            "sign-extended ADC or odd RMW lanes");
    Require(std::count_if(mem.operands.begin(), mem.operands.end(), [](const Beat &beat) {
                return beat.status == MemWrite && (beat.addr == 0x103 || beat.addr == 0x104);
            }) == 4, "CMP wrote its operand or ADC did not execute");
    std::cout << "PC286 native: legacy ALU signed overflow, carry, borrow and odd RMW PASS\n";
}

void AdjustDigits(Vfes_286 &dut) {
    // All AL, AF and CF inputs. Vary AH to check carry into and out
    // of the unpacked high digit. NOP alone reaches HALT at T10.
    Memory mem;
    mem.bytes[0] = 0x90;
    mem.bytes[2] = 0xf4;
    for (unsigned opcode : {0x27,0x2f,0x37,0x3f}) {
        mem.bytes[1] = opcode;
        const bool ascii = opcode == 0x37 || opcode == 0x3f;
        const bool sub = opcode == 0x2f || opcode == 0x3f;
        for (unsigned ah : {0,0x55,0xff}) for (unsigned al = 0; al < 256; ++al)
        for (unsigned flags : {0x602,0xec7,0xed6,0x613}) {
            const unsigned ax = (ah << 8) | al;
            BeginRegisters(dut, true, 0, 0, {ax,0xa55a}, flags, 0, 0, 0);
            for (unsigned t = 0; t <= 13; ++t) mem.Step(dut);
            Require(dut.phase == Ts && dut.status == Halt && dut.halted, "queued digit adjust timing");
            const bool low = al % 16 > 9 || (flags & 16);
            const bool high = !ascii && (al > 0x99 || (flags & 1));
            const int delta = sub ? -1 : 1;
            int value = int(al);
            if (low) value += 6 * delta;
            if (high) value += 96 * delta;
            const unsigned byte = unsigned(value) & 255;
            const unsigned expected = ascii ? ((ax + (low ? 0x106 * delta : 0)) & 0xff0f) :
                                              (ah << 8) | byte;
            const int signed_result = al >= 128 ? value - 256 : value;
            const bool overflow = signed_result < -128 || signed_result > 127;
            const bool carry = ascii ? low : high || value < 0;
            const unsigned status = 0x602 | (overflow ? 0x800 : 0) | (byte & 128) |
                (byte ? 0 : 64) | (low ? 16 : 0) | (std::bitset<8>(byte).count() % 2 ? 0 : 4) | carry;
            Require(dut.register_image[0] == (0xa55a0000u | expected) && dut.flags == status,
                    "digit adjust accumulator or flags");
        }
    }
    std::cout << "PC286 native: 12288 queued DAA/DAS/AAA/AAS cases PASS\n";
}

void DecimalAdjust(Vfes_286 &dut) {
    // Intel 210498-005 gives 16 and 14 clocks respectively. The NOP
    // queues both instructions and would reach HALT at T10 by itself.
    Memory mem;
    constexpr uint8_t bytes[]{0x90,0xd4,10,0xd5,10,0xf4};
    std::copy(std::begin(bytes), std::end(bytes), mem.bytes.begin());
    for (unsigned value = 0; value < 256; ++value) {
        BeginRegisters(dut, true, 0, 0, {0xff00u | value,0,0x7654}, 0, 0, 0, 0);
        bool split = false;
        for (unsigned t = 0; t <= 40; ++t) {
            if (dut.ip == 3) {
                Require(dut.register_image[0] == (value / 10) * 256 + value % 10, "AAM decimal digits");
                split = true;
            }
            mem.Step(dut);
        }
        Require(dut.phase == Ts && dut.status == Halt, "queued AAM/AAD timing");
        Require(dut.halted && split && dut.register_image[0] == value && dut.register_image[1] == 0x7654,
                "AAM/AAD round trip");
    }
}

void QueuedMultiplyDivide(Vfes_286 &dut) {
    Memory mem;
    // A NOP and MUL DI put the following instruction in the queue.
    // With just those two instructions the HALT status appears at T31.
    mem.bytes[0] = 0x90;
    mem.bytes[1] = 0xf7;
    mem.bytes[2] = 0xe7;
    mem.bytes[0x200] = 2;
    mem.bytes[0x201] = 0;
    for (unsigned op : {0xf6,0xf7,0x69,0x6b}) {
        const bool immediate = op == 0x69 || op == 0x6b;
        for (unsigned group = 4; group <= (immediate ? 4u : 7u); ++group) {
            // CX/CL, [BX], [BX+disp], [BX+DI+disp] and direct.
            for (unsigned rm : {0xc1,7,0x47,0x41,0x87,0x81,6}) {
                unsigned n = 3;
                mem.bytes[n++] = op;
                mem.bytes[n++] = rm | (immediate ? 0 : group << 3);
                if (rm == 6) { mem.bytes[n++] = 0; mem.bytes[n++] = 2; }
                if ((rm >> 6) == 1 || (rm >> 6) == 2) mem.bytes[n++] = 0;
                if ((rm >> 6) == 2) mem.bytes[n++] = 0;
                if (immediate) mem.bytes[n++] = 2;
                if (op == 0x69) mem.bytes[n++] = 0;
                mem.bytes[n] = 0xf4;
                const unsigned extra = group == 7 ? 4 : group == 6 ? 1 : 0;
                const unsigned address = rm == 0xc1 ? 0 : (rm == 0x41 || rm == 0x81 ? 4 : 3);
                const unsigned clocks = (op == 0xf6 ? 13 : 21) + extra + address;
                BeginRegisters(dut, true, 0, 0, {0,2,0,0x200}, 0, 0, 0, 0);
                for (unsigned t = 0; t <= 31 + clocks; ++t) mem.Step(dut);
                Require(dut.phase == Ts && dut.status == Halt && dut.halted && dut.ip == n + 1,
                        "queued multiply/divide timing");
            }
        }
    }

    for (unsigned op : {0xf6, 0xf7}) {
        for (unsigned group = 4; group <= 7; ++group) {
            mem.bytes[3] = 0x26; // ES override on CL or CX
            mem.bytes[4] = op;
            mem.bytes[5] = 0xc1 | (group << 3);
            mem.bytes[6] = 0xf4;
            const unsigned extra = group == 7 ? 4 : group == 6 ? 1 : 0;
            const unsigned clocks = (op == 0xf6 ? 13 : 21) + extra + 1;
            BeginRegisters(dut, true, 0, 0, {0,2,0,0x200}, 0, 0, 0, 0);
            for (unsigned t = 0; t <= 31 + clocks; ++t) mem.Step(dut);
            Require(dut.phase == Ts && dut.status == Halt && dut.halted && dut.ip == 7,
                    "queued multiply/divide timing with segment prefix");
        }
    }

    // Isolate the repeated word multiply from the loop and timer I/O
    // in the DOS speed test. A NOP alone reaches HALT at T10.
    for (unsigned i = 0; i < 1000; ++i) {
        mem.bytes[1 + 2*i] = 0xf7;
        mem.bytes[2 + 2*i] = 0xe7;
    }
    mem.bytes[2001] = 0xf4;
    BeginRegisters(dut, true, 0, 0, {17,0,0,0,0,0,0,0x8000}, 0, 0, 0, 0);
    for (unsigned t = 0; t <= 21010; ++t) mem.Step(dut);
    Require(dut.phase == Ts && dut.status == Halt && dut.halted && dut.ip == 2002,
            "1000 queued MUL DI instructions");
    std::cout << "PC286 native: 78 queued multiply/divide timings and 1000 MUL DI in 21000 clocks PASS\n";
}


void MultiplyDivide(Vfes_286 &dut) {
    Memory mem;
    const uint8_t code[] {
        0xb8, 0x23, 0x01,             // MOV AX,0123h
        0xbb, 0x10, 0x00,             // MOV BX,10h
        0xf7, 0xe3,                   // MUL BX => DX:AX = 0000:1230
        0xf7, 0xf3,                   // DIV BX => AX=0123, DX=0
        0x89, 0x06, 0x00, 0x02,       // save AX at 0200h
        0xb8, 0xf1, 0x00,             // MOV AX,00f1h
        0xb3, 0x11,                   // MOV BL,11h
        0xf6, 0xf3,                   // DIV BL => AX=030eh
        0x89, 0x06, 0x02, 0x02,
        0xb8, 0xff, 0xff,
        0xbb, 0x02, 0x00,
        0xf7, 0xe3,                   // MUL BX => DX:AX=0001:fffe, CF/OF set
        0x89, 0x06, 0x04, 0x02,
        0x89, 0x16, 0x06, 0x02,
        0xf4
    };
    std::copy(std::begin(code), std::end(code), mem.bytes.begin());
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 384 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    const auto word = [&](unsigned a) { return mem.bytes[a] | (unsigned(mem.bytes[a + 1]) << 8); };
    Require(dut.halted && dut.ip == sizeof(code) && (dut.flags & 0x801) == 0x801 &&
            word(0x200) == 0x123 && word(0x202) == 0x30e &&
            word(0x204) == 0xfffe && word(0x206) == 1, "MUL/DIV quotient, remainder or overflow flags");

    const uint8_t faulting[] {
        0xbc, 0x00, 0x03,             // MOV SP,0300h
        0xb8, 0x78, 0x56,             // MOV AX,5678h
        0xba, 0x01, 0x00,             // MOV DX,1
        0xbb, 0x01, 0x00,             // MOV BX,1
        0xf7, 0xf3,                   // DIV BX (#DE at 000c, not 000e)
        0x89, 0x06, 0x00, 0x02,
        0x89, 0x16, 0x02, 0x02,
        0xf4
    };
    const uint8_t isr[] {0x89, 0xe5, 0x83, 0x46, 0x00, 0x02, 0xcf}; // MOV BP,SP / ADD word [BP],2 / IRET
    const uint8_t vector[] {0, 1, 0, 0x40};
    std::copy(std::begin(faulting), std::end(faulting), mem.bytes.begin() + 0x20000);
    std::copy(std::begin(isr), std::end(isr), mem.bytes.begin() + 0x40100);
    std::copy(std::begin(vector), std::end(vector), mem.bytes.begin());
    for (unsigned opcode : {0xf3f7, 0x00d4}) { // DIV BX overflow, AAM with a zero radix
        mem.bytes[0x2000c] = uint8_t(opcode);
        mem.bytes[0x2000d] = uint8_t(opcode >> 8);
        mem.bytes[0x200] = mem.bytes[0x202] = 0;
        Begin(dut, true, 0x2000, 0, 0);
        bool fault_ip = false;
        for (unsigned i = 0; i < 256 && !dut.halted && !dut.unsupported; ++i) {
            if (dut.phase == Ts && dut.status == Code && dut.address == 0x40100)
                fault_ip = word(0x2fa) == 0x0c;
            mem.Step(dut);
        }
        Require(dut.halted && dut.ip == sizeof(faulting) && fault_ip &&
                word(0x200) == 0x5678 && word(0x202) == 1, "#DE did not preserve the faulting IP and operands");
    }
    std::cout << "PC286 native: unsigned byte/word MUL/DIV and real-mode divide error PASS\n";
}

void SignedMultiplyDivide(Vfes_286 &dut) {
    struct Case {
        bool divide, word, overflow, fault;
        uint16_t ax, dx, bx, out_ax, out_dx;
    };
    const Case cases[] = {
        {false,false,false,false,0x12f4,0x3333,7,0xffac,0x3333}, // -12 * 7 fits
        {false,false,true, false,0x7080,0x3333,0xff,128,0x3333}, // -128 * -1 overflows AL
        {false,true, false,false,0x8000,0,1,0x8000,0xffff},
        {false,true, true, false,0x8000,0,0xffff,0x8000,0},
        {true, false,false,false,0xfff9,0x3333,2,0xfffd,0x3333}, // -7 / 2 gives -3 and -1
        {true, false,false,false,0x0080,0x3333,0xff,0x0080,0x3333}, // +128 / -1 gives -128
        {true, false,false,false,0x81c1,0x3333,0x7c,0xc180,0x3333}, // Harris F6.7 case 952
        {true, false,false,false,0x8c60,0x3333,0x67,0xe080,0x3333}, // Harris F6.7 case 1085
        {true, false,false,false,0x63b9,0x3333,0xb9,0x3980,0x3333}, // Harris F6.7 case 4297
        {true, false,false,true, 0x81c1,0x3333,0x7b,0x81c1,0x3333}, // adjacent overflow still faults
        {true, false,false,true, 0x8001,0x3333,0x7f,0x8001,0x3333}, // remainder correction rejects 80h
        {true, false,false,true, 0xff80,0x3333,0xff,0xff80,0x3333}, // -128 / -1 faults
        {true, true, false,false,0xfff9,0xffff,0xfffe,3,0xffff}, // -7 / -2 gives +3 and -1
        {true, true, false,false,0x8000,0xffff,1,0x8000,0},
        {true, true, false,true, 0x8000,0xffff,0xffff,0x8000,0xffff},
        {true, true, false,true, 0,0x8000,1,0,0x8000}, // magnitude overflows the unsigned step too
        {true, true, false,true, 7,0,0,7,0},
    };
    Memory mem;
    const uint8_t isr[] {0x89,0xe5,0x83,0x46,0x00,0x02,0xcf}; // skip the faulting opcode
    const uint8_t vector[] {0,1,0,0x40};
    std::copy(std::begin(isr), std::end(isr), mem.bytes.begin() + 0x40100);
    std::copy(std::begin(vector), std::end(vector), mem.bytes.begin());
    const auto word_at = [&](unsigned a) { return mem.bytes[a] | (unsigned(mem.bytes[a + 1]) << 8); };
    for (const auto &t : cases) {
        const uint8_t program[] = {
            0xbc,0x00,0x03,
            0xb8,uint8_t(t.ax),uint8_t(t.ax >> 8),
            0xba,uint8_t(t.dx),uint8_t(t.dx >> 8),
            0xbb,uint8_t(t.bx),uint8_t(t.bx >> 8),
            uint8_t(t.word ? 0xf7 : 0xf6),uint8_t(t.divide ? 0xfb : 0xeb),
            0x89,0x06,0x00,0x02,
            0x89,0x16,0x02,0x02,
            0xf4
        };
        std::copy(std::begin(program), std::end(program), mem.bytes.begin() + 0x20000);
        Begin(dut, true, 0x2000, 0, 0);
        bool saw_fault = false;
        for (unsigned i = 0; i < 256 && !dut.halted && !dut.unsupported; ++i) {
            if (dut.cs == 0x4000 && dut.ip == 0x100) {
                Require(word_at(0x2fa) == 12, "IDIV did not push faulting IP");
                saw_fault = true;
            }
            mem.Step(dut);
        }
        Require(dut.halted && dut.ip == sizeof(program) && saw_fault == t.fault &&
                word_at(0x200) == t.out_ax && word_at(0x202) == t.out_dx &&
                (t.divide || (dut.flags & 0x801) == (t.overflow ? 0x801 : 0)),
                "signed IMUL/IDIV result, overflow, or fault");
    }
    std::cout << "PC286 native: signed IMUL/IDIV byte and word PASS\n";
}

void DivideErrorEntry(Vfes_286 &dut) {
    struct Case {
        uint8_t opcode, operand_byte;
        uint16_t ax, cx, dx, bx, flags, saved_flags;
        unsigned first_stack_clock;
        uint8_t prefix = 0;
    };
    // AAM uses D4 case 862. Register DIV and IDIV use F6.6 cases 5
    // and 84, F6.7 case 0, F7.6 case 1 and F7.7 case 8. Repeat the
    // latter with an ES prefix. The final case is F7.7 case 5 with an
    // odd memory operand and an aligned exception stack.
    const Case cases[] = {
        {0xd4, 0x00, 0xb09a, 0xf435, 0x987a, 0x31a5, 0x0c43, 0x0406, 25},
        {0xf6, 0xf7, 0xfff7, 0x42d3, 0xfefd, 0x857d, 0x0487, 0x0c83, 24},
        {0xf6, 0xf5, 0x4c3d, 0x00ea, 0xffff, 0x2ea5, 0x0016, 0x0006, 24},
        {0xf6, 0xf9, 0x950a, 0xffff, 0x1d81, 0x8d5c, 0x0c83, 0x0c17, 29},
        {0xf7, 0xf7, 0x4484, 0x0000, 0xd738, 0x852d, 0x0487, 0x0406, 32},
        {0xf7, 0xf9, 0x950a, 0xffff, 0x1d81, 0x8d5c, 0x0c83, 0x0c93, 37},
        {0xf7, 0xf9, 0x950a, 0xffff, 0x1d81, 0x8d5c, 0x0c83, 0x0c93, 38, 0x26},
        {0xf7, 0x7c, 0xed62, 0x910b, 0x0d18, 0xc895, 0x04d3, 0x0492, 44},
    };
    constexpr unsigned cs = 0x2000, ip = 0x100, ds = 0x1000, ss = 0x3000, sp = 0x8000;
    constexpr unsigned si = 0x5f8e, handler = 0x4000;
    constexpr unsigned code_address = cs * 16 + ip, stack_address = ss * 16 + sp;
    Memory mem;
    mem.bytes[0] = 0;
    mem.bytes[1] = 1;
    mem.bytes[2] = 0;
    mem.bytes[3] = 0x40;
    mem.bytes[handler * 16 + ip] = 0xf4;
    mem.bytes[ds * 16 + si - 0x5b] = 0;
    mem.bytes[ds * 16 + si - 0x5a] = 0;
    const auto word_at = [&](unsigned a) { return mem.bytes[a] | (unsigned(mem.bytes[a + 1]) << 8); };
    for (const auto &test : cases) {
        unsigned next_byte = code_address;
        if (test.prefix) mem.bytes[next_byte++] = test.prefix;
        mem.bytes[next_byte++] = test.opcode;
        mem.bytes[next_byte++] = test.operand_byte;
        if (test.opcode != 0xd4 && test.operand_byte < 0xc0) mem.bytes[next_byte++] = 0xa5;
        mem.bytes[next_byte++] = 0xf4;
        mem.bytes[next_byte] = 0xcc;
        BeginRegisters(dut, true, cs, ip, {test.ax,test.cx,test.dx,test.bx,sp,0,si,0x06c3},
                       test.flags, ds, ss, 0);
        std::vector<std::array<unsigned,3>> frame;
        for (unsigned clock = 0; clock < 128 && !dut.halted && !dut.unsupported; ++clock) {
            if (dut.phase == Ts && (dut.status == MemWrite || (dut.status == MemRead && dut.address < 4)))
                frame.push_back({clock, dut.status, dut.address});
            mem.Step(dut);
        }
        const unsigned t = test.first_stack_clock;
        Require(frame == std::vector<std::array<unsigned,3>>{
                    {t,MemWrite,stack_address-2}, {t+2,MemWrite,stack_address-4},
                    {t+4,MemWrite,stack_address-6}, {t+6,MemRead,0}, {t+8,MemRead,2}},
                "divide-error stack or vector timing");
        Require(dut.halted && !dut.unsupported && dut.cs == handler && dut.ip == ip + 1 &&
                word_at(stack_address-2) == test.saved_flags && word_at(stack_address-4) == cs &&
                word_at(stack_address-6) == ip && dut.register_image[0] == (test.ax | (unsigned(test.cx) << 16)) &&
                (dut.register_image[1] & 0xffff) == test.dx, "divide-error saved state or handler");
    }
    std::cout << "PC286 native: divide-error stack flags, entry timing and chained IVT reads PASS\n";
}

void ImmediateMultiply(Vfes_286 &dut) {
    Memory mem;
    const uint8_t program[] = {
        0xb8,0x23,0x01,                  // MOV AX,0123h
        0xba,0x67,0x45,                  // MOV DX,4567h
        0xbb,0xf9,0xff,                  // MOV BX,-7
        0x6b,0xcb,0xfc,                  // IMUL CX,BX,-4 = 28
        0x71,0x01,0xf4,                  // JNO over failure
        0x73,0x01,0xf4,                  // JNC over failure
        0x69,0x1e,0x01,0x02,0x00,0x80,   // IMUL BX,[0201h],-32768, overflow
        0x70,0x01,0xf4,
        0x72,0x01,0xf4,
        0xa3,0x10,0x02,                  // MOV [0210h],AX
        0x89,0x16,0x12,0x02,             // MOV [0212h],DX
        0x89,0x1e,0x14,0x02,             // MOV [0214h],BX
        0xf4,
    };
    std::copy(std::begin(program), std::end(program), mem.bytes.begin());
    mem.bytes[0x201] = 3;
    mem.bytes[0x202] = 0;
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 512 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    const auto word_at = [&](unsigned a) { return mem.bytes[a] | (unsigned(mem.bytes[a + 1]) << 8); };
    Require(dut.halted && dut.ip == sizeof(program) && dut.cx == 28 &&
            word_at(0x210) == 0x0123 && word_at(0x212) == 0x4567 && word_at(0x214) == 0x8000,
            "IMUL immediate width, overflow, or register destination");
    std::cout << "PC286 native: immediate IMUL with register and odd RAM source PASS\n";
}

void InterruptAfterUnaryWrite(Vfes_286 &dut) {
    Memory mem;
    mem.data_waits = 3;
    const uint8_t caller[] {
        0xbc,0x00,0x02,             // MOV SP,0200h
        0xfb,                       // STI
        0xff,0x06,0x01,0x03,        // INC word [0301h], split read and write
        0xb0,0x77,0xf4,             // MOV AL,77h / HLT
    };
    std::copy(std::begin(caller), std::end(caller), mem.bytes.begin() + 0x10000);
    const uint8_t vector[] {0,0x01,0,0x20}; // Vector 5ah = 2000:0100
    std::copy(std::begin(vector), std::end(vector), mem.bytes.begin() + 0x168);
    mem.bytes[0x20100] = 0xcf;              // IRET
    mem.bytes[0x301] = mem.bytes[0x302] = 0xff;

    Begin(dut, true, 0x1000, 0, 0);
    unsigned acknowledgements = 0;
    for (unsigned i = 0; i < 512 && !dut.halted && !dut.unsupported; ++i) {
        if (dut.phase == Ts && dut.status == MemRead && dut.address == 0x301)
            dut.intr = 1;
        if (dut.phase == Ts && dut.status == Inta) {
            Require(dut.ip == 8 && dut.al == 0 && mem.bytes[0x301] == 0 && mem.bytes[0x302] == 0,
                    "INTR entered before both unary write bytes or after the next instruction");
            ++acknowledgements;
        }
        if (dut.phase == Tc && dut.status == Inta) {
            dut.ready = 1;
            dut.rdata = 0x005a;
            Clock(dut);
            if (acknowledgements == 2 && dut.phase != Tc) dut.intr = 0;
        } else mem.Step(dut);
    }
    Require(dut.halted && dut.ip == sizeof(caller) && dut.al == 0x77 && acknowledgements == 2 &&
            mem.bytes[0x1fa] == 8 && mem.bytes[0x1fb] == 0,
            "posted unary write or interrupt return");
}

void ScanStrings(Vfes_286 &dut) {
    Memory mem;
    const uint8_t program[] = {
        0xb8,0x10,0x00,             // MOV AX,10h
        0x8e,0xc0,                  // MOV ES,AX
        0xbe,0xa5,0x00,             // MOV SI,a5h
        0xbf,0x00,0x00,             // MOV DI,0
        0xb9,0x03,0x00,             // MOV CX,3
        0xf2,0xae,                  // REPNE SCASB, stops on 2nd byte
        0x74,0x01,0xf4,             // JZ over failure
        0x89,0x3e,0x00,0x02,        // MOV [200h],DI
        0x89,0x0e,0x02,0x02,        // MOV [202h],CX
        0xfd,                       // STD
        0xbf,0x04,0x00,             // MOV DI,4
        0xb9,0x03,0x00,             // MOV CX,3
        0x3e,0xf3,0xaf,             // DS prefix ignored, REPE SCASW stops on mismatch
        0x72,0x01,0xf4,             // JB over failure (0010h < 3410h)
        0x89,0x3e,0x04,0x02,        // MOV [204h],DI
        0x89,0x34,                  // MOV [SI],SI (store SI, not previously updated by SCAS)
        0xb9,0x00,0x00,             // MOV CX,0
        0xf3,0xaf,                  // no access or flag change with CX=0
        0x72,0x01,0xf4,             // JB over failure
        0xf4,
    };
    std::copy(std::begin(program), std::end(program), mem.bytes.begin());
    const uint8_t scan[] = {0x09,0x10,0x10,0x34,0x10,0x00};
    std::copy(std::begin(scan), std::end(scan), mem.bytes.begin() + 0x100);
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 2048 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == sizeof(program) && dut.cx == 0 && dut.al == 0x10,
            "SCAS accumulator, zero count or scan flags");
    const uint8_t result[] = {2,0,1,0,0,0};
    Require(std::equal(std::begin(result), std::end(result), mem.bytes.begin() + 0x200) &&
            mem.bytes[0xa5] == 0xa5 && mem.bytes[0xa6] == 0, "SCAS index or count");
    const unsigned addrs[] = {0x100,0x101,0x104,0x102};
    const unsigned lanes[] = {1,2,3,3};
    unsigned reads = 0;
    for (const auto &beat : mem.operands) {
        if (beat.status != MemRead) continue;
        Require(reads < 4 && beat.addr == addrs[reads] && beat.lanes == lanes[reads], "SCAS bus order");
        ++reads;
    }
    Require(reads == 4, "SCAS memory read count");
}

void CountBranchesAndNot(Vfes_286 &dut) {
    Memory mem;
    const uint8_t program[] = {
        0xb9,0x00,0x00,             // MOV CX,0
        0x31,0xc0,                  // XOR AX,AX (ZF=1)
        0xe3,0x01,0xf4,             // JCXZ taken without changing CX
        0xe1,0x01,0xf4,             // LOOPE taken, CX wraps to ffffh
        0xe0,0x20,                  // LOOPNE not taken (ZF=1), CX=fffeh
        0xf6,0xd0,                  // NOT AL (AL=ffh, flags unchanged)
        0x74,0x01,0xf4,             // JZ over failure
        0xf7,0x16,0x01,0x01,        // NOT word [101h] (odd two-read, two-write RMW)
        0x74,0x01,0xf4,             // JZ over failure
        0xe3,0x12,                  // JCXZ not taken
        0xb9,0x02,0x00,             // MOV CX,2
        0x84,0xc0,                  // TEST AL,AL (ZF=0)
        0xe0,0x01,0xf4,             // LOOPNE taken
        0xe0,0x08,                  // not taken on exhaustion even though ZF=0
        0xe3,0x01,0xf4,             // JCXZ taken
        0xf4
    };
    std::copy(std::begin(program), std::end(program), mem.bytes.begin());
    // Poison the forward edge of each branch that must fall through.
    mem.bytes[45] = 0xf4;
    mem.bytes[0x101] = 0x12;
    mem.bytes[0x102] = 0x34;
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 512 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == sizeof(program) && dut.cx == 0 && dut.al == 0xff &&
            mem.bytes[0x100] == 0xcc && mem.bytes[0x101] == 0xed && mem.bytes[0x102] == 0xcb &&
            mem.bytes[0x103] == 0xcc, "JCXZ, LOOPcc or flag-preserving NOT");
    Require(mem.operands.size() == 4, "NOT odd word operand transfer count");
    for (unsigned i = 0; i < 4; ++i)
        Require(mem.operands[i].status == (i < 2 ? MemRead : MemWrite) &&
                mem.operands[i].addr == 0x101 + (i & 1), "NOT odd word bus order");
}

void AbsoluteMovesAndIncDec(Vfes_286 &dut) {
    Memory mem;
    const uint8_t program[] = {
        0xb8,0x10,0x00,             // MOV AX,10h
        0x8e,0xc0,                  // MOV ES,AX
        0xa0,0x81,0x00,             // MOV AL,[81h]
        0x26,0xa2,0x85,0x00,        // MOV ES:[85h],AL
        0x2e,0xa1,0x81,0x00,        // MOV AX,CS:[81h] (odd word)
        0xa3,0x83,0x00,             // MOV [83h],AX (odd word)
        0x3c,0x80,                  // CMP AL,80h (CF=1)
        0xfe,0xc4,                  // INC AH (7fh -> 80h, OF=1)
        0x70,0x01,0xf4,             // JO over failure
        0x72,0x01,0xf4,             // JC over failure
        0x26,0xfe,0x0e,0x85,0x00,   // DEC byte ES:[85h] (1 -> 0)
        0x74,0x01,0xf4,             // JZ over failure
        0xff,0x06,0x83,0x00,        // INC word [83h] (7f01h -> 7f02h)
        0x72,0x01,0xf4,             // JC over failure (all three ops preserved CF)
        0xa3,0x89,0x00,             // MOV [89h],AX (AH was changed independently)
        0xf4
    };
    std::copy(std::begin(program), std::end(program), mem.bytes.begin());
    mem.bytes[0x81] = 1;
    mem.bytes[0x82] = 0x7f;
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 512 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == sizeof(program) && mem.bytes[0x185] == 0 &&
            mem.bytes[0x83] == 2 && mem.bytes[0x84] == 0x7f &&
            mem.bytes[0x89] == 1 && mem.bytes[0x8a] == 0x80,
            "accumulator absolute MOV or grouped INC/DEC");
}

void StackOperands(Vfes_286 &dut) {
    Memory mem;
    mem.data_waits = 2;
    const uint8_t program[] = {
        0xb8,0x20,0x00,             // MOV AX,20h
        0x8e,0xd0,                  // MOV SS,AX
        0xbc,0x51,0x00,             // MOV SP,51h
        0xb8,0x40,0x00,             // MOV AX,40h
        0x8e,0xc0,                  // MOV ES,AX
        0xff,0x36,0x01,0x01,        // PUSH word [101h]
        0x26,0x8f,0x06,0x03,0x01,   // POP word ES:[103h]
        0xff,0xf4,                  // PUSH SP (ModR/M register form)
        0x8f,0xc3,                  // POP BX (ModR/M register form)
        0x89,0x1e,0x07,0x01,        // MOV [107h],BX
        0xf4,
    };
    std::copy(std::begin(program), std::end(program), mem.bytes.begin());
    mem.bytes[0x101] = 0x23;
    mem.bytes[0x102] = 0x45;
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 1024 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == sizeof(program) &&
            mem.bytes[0x503] == 0x23 && mem.bytes[0x504] == 0x45 &&
            mem.bytes[0x107] == 0x51 && mem.bytes[0x108] == 0,
            "stack memory operand or 286 pre-decrement PUSH SP value");
    const std::array<std::pair<unsigned,unsigned>,7> transfers {{
        {MemRead,0x101},{MemWrite,0x24f},{MemRead,0x24f},{MemWrite,0x503},
        {MemWrite,0x24f},{MemRead,0x24f},{MemWrite,0x107},
    }};
    Require(mem.operands.size() == 2 * transfers.size(), "stack operand transfer count");
    for (unsigned i = 0; i < mem.operands.size(); ++i)
        Require(mem.operands[i].status == transfers[i / 2].first &&
                mem.operands[i].addr == transfers[i / 2].second + (i & 1) &&
                mem.operands[i].lanes == (i & 1 ? 1 : 2),
                "stack operand bus direction, address or lanes");
}

void ControlOperands(Vfes_286 &dut) {
    Memory mem;
    mem.data_waits = 2;
    const uint8_t caller[] = {
        0xbc,0x01,0x05,             // MOV SP,0501h
        0xff,0x1e,0x01,0x02,        // CALL FAR [201h], odd pointer
        0x9a,0x01,0x01,0x00,0x30,   // CALL 3000h:0101h
        0xff,0x16,0x07,0x02,        // CALL NEAR [207h]
        0xbb,0x41,0x01,             // MOV BX,0141h
        0xff,0xd3,                  // CALL BX
        0xff,0x26,0x09,0x02,        // JMP NEAR [209h]
        0xf4,
    };
    const uint8_t targets[] = {1,1,0,0x30,0xcc,0xcc,0x41,1,0x61,1};
    std::copy(std::begin(caller), std::end(caller), mem.bytes.begin() + 0x10100);
    std::copy(std::begin(targets), std::end(targets), mem.bytes.begin() + 0x201);
    mem.bytes[0x30101] = mem.bytes[0x10141] = 0x40; // INC AX
    mem.bytes[0x30102] = 0xcb;
    mem.bytes[0x10142] = 0xc3;
    mem.bytes[0x10161] = 0xf4;
    Begin(dut, true, 0x1000, 0x100, 0x10);
    for (unsigned i = 0; i < 1024 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.cs == 0x1000 && dut.ip == 0x162 && dut.al == 0x14,
            "near and far CALL/RET and indirect JMP targets");
    Require(mem.operands.size() >= 8 && mem.bytes[0x4fd] == 0x0c && mem.bytes[0x4fe] == 1 &&
            mem.bytes[0x4ff] == 0x15 && mem.bytes[0x500] == 1, "CALL saved wrong return IP");
    const unsigned addresses[] = {0x201,0x202,0x203,0x204,0x4ff,0x500,0x4fd,0x4fe};
    for (unsigned i = 0; i < 8; ++i)
        Require(mem.operands[i].status == (i < 4 ? MemRead : MemWrite) &&
                mem.operands[i].addr == addresses[i], "far CALL operand read and frame push order");
}

void StackMultiple(Vfes_286 &dut) {
    Memory mem;
    const uint8_t program[] = {
        0xb8,0x01,0x10,0xb9,0x02,0x10,0xba,0x03,0x10,0xbb,0x04,0x10,
        0xbc,0x00,0x03,0xbd,0x06,0x10,0xbe,0x07,0x10,0xbf,0x08,0x10,
        0x60,                              // PUSHA
        0xc7,0x06,0xf6,0x02,0xad,0xde,     // overwrite saved SP with a different value
        0xbb,0,0,0xbd,0,0,0xbe,0,0,0xbf,0,0,
        0xb8,0,0,0xb9,0,0,0xba,0,0,
        0x61,                              // POPA must ignore saved SP
        0x89,0x26,0x00,0x02,              // MOV [200h],SP
        0xbc,0x00,0x04,0x60,              // move the stack and push restored registers
        0x6a,0x80,0x68,0x34,0x12,         // PUSH sign-extended byte and literal word
        0xf4,
    };
    std::copy(std::begin(program), std::end(program), mem.bytes.begin());
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 512 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    const auto word = [&](unsigned a) { return mem.bytes[a] | (unsigned(mem.bytes[a + 1]) << 8); };
    Require(dut.halted && dut.ip == sizeof(program) && word(0x200) == 0x300 &&
            word(0x3f6) == 0x400 && word(0x3ee) == 0xff80 && word(0x3ec) == 0x1234,
            "PUSHA/POPA old SP or immediate PUSH sign extension");
    for (unsigned i = 0; i < 8; ++i) {
        if (i == 4) continue;
        Require(word(0x3fe - 2 * i) == 0x1001 + i &&
                word(0x2fe - 2 * i) == 0x1001 + i, "PUSHA/POPA register order");
    }
}

void StackTransfers(Vfes_286 &dut) {
    // Keep SS separate from code. SP=0 occurs in BIOS calls made by
    // small-stack programs. The SP=8 frame crosses the segment end.
    Memory mem;
    mem.bytes[0] = 0x60;
    mem.bytes[1] = 0x61;
    mem.bytes[2] = 0xf4;
    unsigned runs = 0;
    for (unsigned sp : {0u, 8u, 0x11u, 0xffffu}) for (unsigned waits : {0u, 3u}) {
        const Registers regs{0xa123,0xb234,0xc345,0xd456,sp,0xe567,0xf678,0x1789};
        unsigned baseline = 0;
        mem.data_waits = waits;
        for (unsigned offset = 0; offset <= baseline; ++offset) {
            BeginRegisters(dut, true, 0, 0, regs, 0xcd7, 0, 0x2000, 0);
            mem.tick = 0;
            mem.operands.clear();
            BusHold request{offset};
            while (mem.tick < 256 && (!dut.halted || request.Pending()) && !dut.unsupported) {
                request.Drive(dut, mem.tick);
                Require(!dut.hlda || !(sp & 1) || !(mem.operands.size() & 1), "HOLD split stack word");
                mem.Step(dut);
            }
            Require(dut.halted && !dut.unsupported && dut.ip == 3 && dut.flags == 0xcd7 &&
                    !request.Pending(), "PUSHA/POPA did not finish");
            for (unsigned i = 0; i < 4; ++i)
                Require(dut.register_image[i] == (regs[2*i] | (regs[2*i+1] << 16)), "PUSHA/POPA register");
            unsigned n = 0;
            for (unsigned i = 0; i < 16; ++i) {
                const unsigned slot = i < 8 ? i : (i - 1) & 7;
                const unsigned addr = 0x20000 + ((sp - 16 + 2 * slot) & 0xffff);
                const unsigned word = mem.bytes[addr] | (unsigned(mem.bytes[addr + 1]) << 8);
                Require(word == regs[7 - slot], "stack word or address wrap");
                for (unsigned b = 0; b <= (sp & 1); ++b) {
                    const auto &beat = mem.operands.at(n++);
                    Require(beat.status == (i < 8 ? MemWrite : MemRead) && beat.addr == addr + b &&
                            beat.lanes == (sp & 1 ? 2u - b : 3u), "stack beat order or lane");
                }
            }
            Require(mem.operands.size() == n, "unexpected stack transfer");
            if (!offset) baseline = mem.tick - 1;
            ++runs;
        }
    }
    for (unsigned i = 1; i < 16; i += 2) for (bool pop : {false,true}) {
        mem.bytes[0] = pop ? 0x61 : 0x60;
        BeginRegisters(dut, true, 0, 0, {0,0,0,0,pop ? 0xfff0 + i : i}, 0, 0, 0x2000, 0);
        mem.operands.clear();
        for (unsigned t = 0; t < 64 && !dut.unsupported; ++t) mem.Step(dut);
        Require(dut.unsupported && !dut.ip && mem.operands.empty(), "stack word crossed SS:FFFF");
    }
    std::cout << "PC286 native: " << runs << " PUSHA/POPA stack, READY and HOLD cases PASS\n";
}

// Independently expand the operands into individual 286 bus cycles. In
// particular, an odd port uses A16 on its second beat at FFFFh, while an
// invalid memory word must stop INS before its destructive port read.
void StringPorts(Vfes_286 &dut) {
    struct Beat { unsigned status, addr, lanes, data; };
    unsigned runs = 0;
    for (unsigned op : {0x6c,0x6d,0x6e,0x6f}) for (bool reverse : {false,true})
    for (unsigned port : {0x60,0xffff}) for (unsigned prefix : {0,0xf2,0xf3})
    for (unsigned start : {0,1,0xfffd,0xfffe,0xffff}) {
        const bool input = op < 0x6e, wide = op & 1;
        const unsigned flags = reverse ? 0x4d7 : 0xd7;
        const unsigned count = prefix == 0xf2 && start == 0xffff ? 0 : 3;
        const unsigned base = input ? 0x50000 : prefix ? 0x40000 : 0x30000;
        std::vector<uint8_t> program;
        if (prefix) program = {0x36,uint8_t(prefix)}; // SS applies to OUTS only
        program.push_back(op);
        program.push_back(0xf4);
        std::vector<Beat> beats;
        auto operand = [&](unsigned status, unsigned addr, unsigned value) {
            if (!(addr & 1)) beats.push_back({status,addr,wide ? 3u : 1u,value});
            else {
                beats.push_back({status,addr,2,(value & 255) << 8});
                if (wide) beats.push_back({status,addr+1,1,value >> 8});
            }
        };
        unsigned index = start, left = count;
        bool fault = false;
        while (!prefix || left) {
            if (wide && index == 0xffff) { fault = true; break; }
            unsigned value = 0x369c + 0x107 * left;
            operand(input ? Read : MemRead, input ? port : base+index, value);
            operand(input ? MemWrite : Write, input ? base+index : port, value);
            index = (index + (reverse ? -1 : 1) * (wide ? 2 : 1)) & 0xffff;
            if (!prefix) break;
            --left;
        }
        for (unsigned waits : {0,2}) {
            unsigned baseline = 0;
            for (unsigned offset = 0; offset <= baseline; ++offset) {
                BeginRegisters(dut, true, 0, 0, {0, count, port, 0, 0, 0, start, start},
                               flags, 0x3000, 0x4000, 0x5000);
                BusHold request{offset};
                unsigned tick = 0, next = 0, pending = 0;
                for (; tick < 240 && (!dut.halted || request.Pending()) && !dut.unsupported; ++tick) {
                    request.Drive(dut, tick);
                    if (wide && dut.hlda && next)
                        Require(beats[next-1].lanes != 2, "HOLD split string I/O word");
                    dut.ready = dut.phase == Tc;
                    dut.rdata = 0x9090;
                    if (dut.phase == Tc && dut.status == Code) {
                        unsigned a = dut.address & ~1u;
                        if (a+1 < program.size()) dut.rdata = program[a] | (program[a+1] << 8);
                    }
                    if (dut.phase != Ti && (dut.status == Read || dut.status == Write ||
                                            dut.status == MemRead || dut.status == MemWrite)) {
                        const auto &b = beats.at(next);
                        Require(dut.status == b.status && dut.address == b.addr && dut.lanes == b.lanes,
                                "string I/O operand order or lanes");
                        if (dut.phase == Ts) pending = waits;
                        else {
                            if (b.status == Write || b.status == MemWrite)
                                Require(((dut.wdata ^ b.data) & LaneMask(b.lanes)) == 0, "string I/O data");
                            if (pending) { --pending; dut.ready = 0; }
                            else { dut.rdata = b.data; ++next; }
                        }
                    }
                    Clock(dut);
                }
                Require(dut.unsupported == fault && dut.halted != fault &&
                        dut.ip == (fault ? 0 : program.size()) && next == beats.size() &&
                        dut.cx == left && dut.flags == flags && dut.register_image[1] == port &&
                        dut.register_image[3] == (input ? (index << 16) | start : (start << 16) | index),
                        "string I/O count, indices, flags or completion");
                if (!offset) baseline = tick-1;
                ++runs;
            }
        }
    }
    std::cout << "PC286 native: " << runs << " string I/O wait, HOLD, segment and wrap checks PASS\n";
}

void StringPortTiming(Vfes_286 &dut) {
    // Intel 210498-005, aligned memory and ports with queued instructions.
    for (unsigned op : {0x6c,0x6d,0x6e,0x6f}) for (bool repeat : {false,true})
    for (unsigned count : {0u,1u,2u,3u,9u}) {
        if (!repeat && count != 1) continue;
        const uint8_t program[] = {0x90,0x90,uint8_t(repeat ? 0xf3 : 0x90),uint8_t(op),0x41,0xf4};
        BeginRegisters(dut, true, 0, 0, {0,count,0x60}, 2, 0x3000, 0x4000, 0x5000);
        unsigned begin = 0, end = 0;
        for (unsigned tick = 1; tick < 160 && !dut.halted && !dut.unsupported; ++tick) {
            const auto prior = dut.ip;
            dut.ready = dut.phase == Tc;
            unsigned a = dut.address & ~1u;
            dut.rdata = dut.status == Code && a + 1 < sizeof(program)
                            ? program[a] | (program[a+1] << 8) : 0x9090;
            Clock(dut);
            if (prior == (repeat ? 1 : 2) && dut.ip == (repeat ? 2 : 3)) begin = tick;
            if (prior == 4 && dut.ip == 5) end = tick;
        }
        // Exclude the three clocks of the NOP before the string.
        Require(dut.halted && begin && end && end-begin-3 == 5 + (repeat ? 4 * count : 0),
                "queued string I/O timing");
    }
}

void ProcedureTiming(Vfes_286 &dut) {
    Memory mem;
    for (unsigned level : {0u,1u,2u,3u,4u,31u}) {
        const uint8_t program[] = {
            0x90,0x90,0xc8,0x12,0x00,uint8_t(level),0x41,0xc9,0x41,0xf4
        };
        std::copy(std::begin(program), std::end(program), mem.bytes.begin());
        BeginRegisters(dut, true, 0, 0, {0,0,0,0,0x800,0x200}, 2, 0, 0x3000, 0);
        unsigned begin = 0, middle = 0, last = 0;
        mem.tick = 0;
        for (unsigned tick = 1; tick < 256 && !dut.halted && !dut.unsupported; ++tick) {
            const auto prior = dut.ip;
            mem.Step(dut);
            if (prior == 1 && dut.ip == 2) begin = tick;
            if (prior == 6 && dut.ip == 7) middle = tick;
            if (prior == 8 && dut.ip == 9) last = tick;
        }
        // Intel 210498-005, aligned memory with no waits. Subtract
        // the first witness instruction (NOP or INC CX) in each pair.
        const unsigned clocks = level == 0 ? 11 : level == 1 ? 15 : 12 + 4*level;
        Require(dut.halted && !dut.unsupported && begin && middle - begin == 3 + clocks &&
                last - middle == 2 + 5, "queued ENTER/LEAVE timing");
    }
}

void ProcedureFrames(Vfes_286 &dut) {
    // Capture SP and BP between ENTER and LEAVE. Different segment
    // selectors catch use of DS (including a deliberate DS override).
    constexpr unsigned base = 0x30000;
    Memory mem;
    const auto address = [](unsigned offset) { return base + (offset & 0xffff); };
    struct Frame { unsigned sp, bp, level, locals; };
    unsigned runs = 0;
    for (auto [sp, bp, level, locals] : {
             Frame{0, 0x2345, 0, 0}, Frame{0x41, 0xc000, 1, 0xffff},
             Frame{6, 0x201, 3, 0x10}, Frame{0x801, 0x600, 0xe2, 0x132},
             Frame{0x303, 0x505, 3, 7}, Frame{0x1000, 0, 31, 0x48},
             Frame{0x80, 0x80, 4, 9}}) {
        const unsigned n = level & 31;
        const uint8_t program[] = {
            0x3e,0xc8,uint8_t(locals),uint8_t(locals >> 8),uint8_t(level),
            0x89,0xe0,0x89,0xe9,0xc9,0xf4
        };
        std::copy(std::begin(program), std::end(program), mem.bytes.begin());
        std::array<uint8_t,65536> original{};
        for (unsigned i = 0; i < original.size(); ++i) original[i] = uint8_t(i ^ (i >> 8));
        auto expected = original;
        auto put = [&](unsigned offset, unsigned word) {
            expected[offset & 0xffff] = uint8_t(word);
            expected[(offset+1) & 0xffff] = uint8_t(word >> 8);
        };
        // The last case aliases the caller's display. Model the words
        // in transfer order, including reads of a just-written pointer.
        put(sp-2, bp);
        for (unsigned i = 1; i < n; ++i) {
            const unsigned pos = (bp - 2*i) & 0xffff;
            put(sp - 2*i - 2, expected[pos] | (expected[pos+1] << 8));
        }
        if (n) put(sp - 2*n - 2, sp - 2);
        for (unsigned waits : {0u, 3u}) {
            mem.data_waits = waits;
            unsigned baseline = 0;
            for (unsigned offset = 0; offset <= baseline; ++offset) {
                std::copy(original.begin(), original.end(), mem.bytes.begin() + base);
                BeginRegisters(dut, true, 0, 0, {0,0,0,0,sp,bp}, 0xcd7, 0x1000, 0x3000, 0x5000);
                mem.tick = 0;
                mem.operands.clear();
                BusHold request{offset};
                while (mem.tick < 1200 && (!dut.halted || request.Pending()) && !dut.unsupported) {
                    request.Drive(dut, mem.tick);
                    if (dut.hlda && !mem.operands.empty())
                        Require(mem.operands.back().lanes != 2, "HOLD split ENTER/LEAVE word");
                    mem.Step(dut);
                }
                Require(dut.halted && !dut.unsupported && !request.Pending() && dut.ip == sizeof(program)
                        && dut.flags == 0xcd7, "ENTER/LEAVE completion");
                Require(dut.register_image[0] == (((sp-2) << 16) | ((sp - 2 - 2*n - locals) & 0xffff)) &&
                        dut.register_image[2] == ((bp << 16) | sp), "ENTER/LEAVE frame pointers");
                Require(std::equal(expected.begin(), expected.end(), mem.bytes.begin() + base),
                        "ENTER display contents");
                unsigned beat = 0;
                auto word = [&](unsigned status, unsigned at) {
                    for (unsigned i = 0; i <= (at & 1); ++i) {
                        const auto &b = mem.operands.at(beat++);
                        Require(b.status == status && b.addr == address(at) + i &&
                                b.lanes == (at & 1 ? 2-i : 3), "ENTER/LEAVE stack bus order");
                    }
                };
                word(MemWrite, sp-2);
                for (unsigned i = 1; i < n; ++i) {
                    word(MemRead, bp - 2*i);
                    word(MemWrite, sp - 2*i - 2);
                }
                if (n) word(MemWrite, sp - 2*n - 2);
                word(MemRead, sp-2);
                Require(mem.operands.size() == beat, "extra frame transfer");
                if (!offset) baseline = mem.tick-1;
                ++runs;
            }
        }
    }
    for (auto [sp,bp,level,locals] : {Frame{1,0,0,0}, Frame{5,0,2,0},
                                      Frame{0,3,3,0}, Frame{0,0xffff,0,0}}) {
        mem.bytes[0] = bp == 0xffff ? 0xc9 : 0xc8;
        mem.bytes[1] = uint8_t(locals);
        mem.bytes[2] = 0;
        mem.bytes[3] = uint8_t(level);
        BeginRegisters(dut, true, 0, 0, {0,0,0,0,sp,bp}, 2, 0, 0x3000, 0);
        mem.operands.clear();
        for (unsigned t = 0; t < 64 && !dut.unsupported; ++t) mem.Step(dut);
        Require(dut.unsupported && !dut.ip && mem.operands.empty() &&
                dut.register_image[2] == ((bp << 16) | sp), "cross-limit frame partially applied");
    }
    std::cout << "PC286 native: " << runs << " ENTER/LEAVE stack, READY and HOLD cases PASS\n";
}

void TestImmediate(Vfes_286 &dut) {
    Memory mem;
    const uint8_t program[] = {
        0xb8,0x33,0x80,                  // MOV AX,8033h
        0xf6,0xc4,0x80,                  // TEST AH,80h
        0x78,0x01,0xf4,                  // JS over failure
        0xf7,0x06,0x01,0x01,0x00,0x80,   // TEST word [101h],8000h (bit 15 clear)
        0x74,0x01,0xf4,                  // JZ over failure
        0x89,0x06,0x03,0x01,             // MOV [103h],AX
        0xf4
    };
    std::copy(std::begin(program), std::end(program), mem.bytes.begin());
    mem.bytes[0x101] = 0xff;
    mem.bytes[0x102] = 0x7f;
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 256 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == sizeof(program) &&
            mem.bytes[0x101] == 0xff && mem.bytes[0x102] == 0x7f &&
            mem.bytes[0x103] == 0x33 && mem.bytes[0x104] == 0x80 &&
            mem.operands.size() == 4 &&
            mem.operands[0].status == MemRead && mem.operands[0].addr == 0x101 &&
            mem.operands[1].status == MemRead && mem.operands[1].addr == 0x102,
            "grouped TEST immediate decoded wrong flags, width, or wrote to source");
}

void ExchangeMemory(Vfes_286 &dut) {
    Memory mem;
    mem.data_waits = 2;
    const uint8_t program[] = {
        0xb8,0x24,0x00,             // MOV AX,24h
        0x8e,0xd0,                  // MOV SS,AX
        0xbd,0x31,0x00,             // MOV BP,31h
        0xf9,                       // STC
        0x87,0x6e,0x00,             // XCHG BP,[BP] (SS, with old BP as address)
        0x72,0x01,0xf4,             // JC over failure (XCHG leaves flags)
        0xf5,                       // CMC
        0x73,0x01,0xf4,             // JNC over failure
        0xf9,0xf8,                  // STC then CLC
        0x73,0x01,0xf4,
        0x89,0x2e,0x00,0x02,        // MOV [200h],BP
        0xf4,
    };
    std::copy(std::begin(program), std::end(program), mem.bytes.begin());
    mem.bytes[0x271] = 0x98;
    mem.bytes[0x272] = 0x76;
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 256 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == sizeof(program) &&
            mem.bytes[0x271] == 0x31 && mem.bytes[0x272] == 0 &&
            mem.bytes[0x200] == 0x98 && mem.bytes[0x201] == 0x76 &&
            mem.operands.size() == 5, "memory exchange or carry flags");
    for (unsigned i = 0; i < 4; ++i)
        Require(mem.operands[i].status == (i < 2 ? MemRead : MemWrite) &&
                mem.operands[i].addr == 0x271 + (i & 1), "memory exchange re-resolved its address");
}

void NegateAndFlagTransfer(Vfes_286 &dut) {
    Memory mem;
    const uint8_t program[] = {
        0xb8,0x00,0x80,             // MOV AX,8000h
        0xf7,0xd8,                  // NEG AX (OF, SF, PF, CF set)
        0x70,0x01,0xf4,             // JO over failure
        0x9f,                       // LAHF
        0xa3,0x03,0x02,             // MOV [203h],AX
        0xb4,0x55,0x9e,             // MOV AH,55h / SAHF
        0x70,0x01,0xf4,             // OF preserved by SAHF
        0x74,0x01,0xf4,             // ZF copied by SAHF
        0x9f,0xa3,0x05,0x02,        // LAHF and store at 205h
        0xf7,0x1e,0x01,0x02,        // NEG word [201h], odd
        0xf4,
    };
    std::copy(std::begin(program), std::end(program), mem.bytes.begin());
    mem.bytes[0x201] = 0x34;
    mem.bytes[0x202] = 0x12;
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 256 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == sizeof(program) && (dut.flags & 0x881) == 0x081 &&
            mem.bytes[0x201] == 0xcc && mem.bytes[0x202] == 0xed &&
            mem.bytes[0x203] == 0 && mem.bytes[0x204] == 0x87 &&
            mem.bytes[0x205] == 0 && mem.bytes[0x206] == 0x57,
            "NEG data/flags or LAHF/SAHF flag transfer");
}

#ifdef FES_PC286_VGA
void NativeTimerControl(Vfes_286 &dut) {
    Memory mem;
    NativeAudio audio;
    mem.audio = &audio;
    mem.use_at_timer = true;
    const uint8_t program[] = {
        0xbc,0x00,0x02,     // MOV SP,0200h
        0xb0,0x13,0xe6,0x20,0xb0,0x08,0xe6,0x21, // PIC initialization, single, vector base 8
        0xb0,0x01,0xe6,0x21,0xb0,0xfe,0xe6,0x21, // 8086 mode, IRQ0 unmasked
        0xb0,0x34,0xe6,0x43,                     // PIT0 mode 2, lobyte/hibyte
        0xb0,0x80,0xe6,0x40,0xb0,0x00,0xe6,0x40, // 128 clocks per interrupt
        0xfb,0xf4,0xf4,0xfa,0xf4,                // STI / HLT / HLT / CLI / HLT
    };
    const uint8_t handler[] {
        0xfe,0x06,0x00,0x03, // INC byte [0300h]
        0xb0,0x20,0xe6,0x20, // EOI
        0xcf
    };
    std::copy(std::begin(program), std::end(program), mem.bytes.begin() + 0x10000);
    std::copy(std::begin(handler), std::end(handler), mem.bytes.begin() + 0x20000);
    mem.bytes[0x20] = mem.bytes[0x21] = mem.bytes[0x22] = 0;
    mem.bytes[0x23] = 0x20;
    mem.bytes[0x300] = 0;
    Begin(dut, true, 0x1000, 0, 0);
    for (unsigned i = 0; i < 8192 && !(dut.halted && dut.ip == sizeof(program)) && !dut.unsupported; ++i)
        mem.Step(dut);
    Require(dut.halted && !dut.unsupported && dut.ip == sizeof(program) &&
            audio.interrupts == 2 && mem.bytes[0x300] == 2,
            "IRQ0 from PIT/PIC did not wake the 286 twice and run its handler");
    std::cout << "PC286 native: PIT0, PIC double acknowledge, EOI and HLT wake PASS\n";
}

void NativeSpeakerControl(Vfes_286 &dut, const std::vector<uint8_t> &rom) {
    Memory mem;
    NativeVga vga;
    NativeAudio audio;
    mem.vga = &vga;
    mem.audio = &audio;
    std::copy(rom.begin(), rom.end(), mem.bytes.begin() + 0x0f0000);
    std::copy(rom.begin(), rom.end(), mem.bytes.begin() + 0xff0000);
    // The AT boot path checks the VGA ROM signature before programming the PIT.
    mem.bytes[0xc0000] = 0x55;
    mem.bytes[0xc0001] = 0xaa;
    constexpr unsigned entry = 0x7c00;
    const uint8_t program[] = {
        0xb0,0x3c,0xe6,0x42,             // Reload 60 with no control word, like Ultima VI.
        0xb0,0x00,0xe6,0x42,
        0xb0,0x03,0xe6,0x61,0xe4,0x61,   // enable and read port B
        0xb9,0x00,0x10,0xe2,0xfe,        // allow several carrier periods
        0xf4,
    };
    std::copy(std::begin(program), std::end(program), mem.bytes.begin() + entry);
    Begin(dut, false, 0, 0, 0);
    for (unsigned i = 0; i < 100'000 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == entry + sizeof(program) && (dut.al & 3) == 3 &&
            audio.port_reads == 1 && audio.port_writes == 1 && audio.speaker_edges > 10,
            "BOOT PIT configuration did not support a count-only speaker reload");
    Require(audio.pit_control_writes == 2 && audio.pit_count_writes == 4,
            "speaker test did not observe the boot and guest PIT programming");
    std::cout << "PC286 native: AT POST speaker mode and count-only reload through native READY waits PASS\n";
}

void NativeExtendedMemoryControl(Vfes_286 &dut, const std::vector<uint8_t> &rom) {
    Memory mem;
    NativeAudio audio;
    DiagnosticDevices devices;
    mem.devices = &devices;
    mem.audio = &audio;
    mem.use_at_timer = true;
    const uint8_t program[] = {
        0xbc,0x00,0x05,                       // MOV SP,0500h
        0xb8,0xff,0xff,0x8e,0xc0,             // MOV ES,FFFFh
        0xb0,0xd1,0xe6,0x64,0xb0,0xdd,0xe6,0x60, // 8042 output port, A20 off
        0x26,0x80,0x3e,0x10,0x02,0xa5,        // CMP byte ES:[0210h],A5h (mirrors 0200h)
        0x74,0x01,0xf4,
        0xb0,0xd1,0xe6,0x64,0xb0,0xdf,0xe6,0x60, // A20 on
        0x26,0x80,0x3e,0x10,0x02,0xcc,        // High RAM has its original value
        0x74,0x01,0xf4,
        0xb4,0x88,0xcd,0x15,                  // BIOS reports extended RAM
        0x3d,0x00,0x0c,0x74,0x01,0xf4,        // 3072 KiB
        0x31,0xc0,0x8e,0xc0,                  // MOV ES,0
        0xbe,0x00,0x03,0xb9,0x02,0x00,        // ES:SI table, CX=2 words
        0xb4,0x87,0xcd,0x15,                  // Conventional RAM to high RAM
        0x73,0x01,0xf4,
        0xf4,
    };
    const uint8_t descriptor[] {
        3,0,0x00,0x02,0,0x93,0,0,              // limit 3, base 000200h
        3,0,0x03,0x02,0x10,0x93,0,0,           // limit 3, base 100203h
    };
    const uint8_t data[] {0xa5,0x5a,0x12,0x34};
    std::copy(std::begin(program), std::end(program), mem.bytes.begin());
    std::copy(std::begin(data), std::end(data), mem.bytes.begin() + 0x200);
    std::copy(std::begin(descriptor), std::end(descriptor), mem.bytes.begin() + 0x310);
    std::copy(rom.begin(), rom.end(), mem.bytes.begin() + 0xf0000);
    const uint8_t int15[] {0,0x0b,0,0xf0};
    std::copy(std::begin(int15), std::end(int15), mem.bytes.begin() + 0x15 * 4);
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 8192 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == sizeof(program) && mem.extended_moves == 1 &&
            std::equal(std::begin(data), std::end(data), mem.bytes.begin() + 0x100203),
            "AT A20 alias or diagnostic INT 15h block copy");
    std::cout << "PC286 native: 8042 A20 and BIOS extended-memory copy PASS\n";
}
#endif

struct GuestKey {
    unsigned clock;
    uint16_t value;
};

void DiagnosticDiskWrite(Vfes_286 &dut, const std::vector<uint8_t> &rom) {
    Memory mem;
    DiagnosticDevices disk;
    mem.devices = &disk;
    mem.record_operands = false;
    disk.fixed_heads = disk.fixed_cylinders = 1;
    disk.fixed_spt = 2;
    disk.fixed_image.resize(1024);
    disk.image.resize(512);

    const uint8_t caller[] {
        0xbc,0x00,0x10,             // MOV SP,1000h
        0xb9,0x02,0x00,             // Cylinder 0, sector 2
        0xba,0x80,0x00,             // Head 0, fixed disk
        0xbb,0x00,0x08,             // ES:BX points to 0800h
        0xb8,0x01,0x03,0xcd,0x13,   // Write one sector
        0x73,0x01,0xf4,
        0xbb,0x00,0x0a,             // Read it back into 0a00h
        0xb8,0x01,0x02,0xcd,0x13,
        0x73,0x01,0xf4,
        0x31,0xd2,                  // Switch to the floppy
        0xb8,0x01,0x03,0xcd,0x13,
        0x72,0x01,0xf4,             // Floppy write must fail
        0xf4,
    };
    std::copy(std::begin(caller), std::end(caller), mem.bytes.begin());
    std::copy(rom.begin(), rom.end(), mem.bytes.begin() + 0xf0000);
    const uint8_t vector[] {0,2,0,0xf0};
    std::copy(std::begin(vector), std::end(vector), mem.bytes.begin() + 0x13 * 4);
    mem.bytes[0x475] = 1;
    for (unsigned i = 0; i < 512; ++i) mem.bytes[0x800 + i] = uint8_t(i ^ (i >> 8));

    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 40'000 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == sizeof(caller) && (dut.flags & 1) &&
            disk.fixed_writes == 1 && disk.fixed_requests == 1 && disk.cursor == 512 &&
            std::equal(mem.bytes.begin() + 0x800, mem.bytes.begin() + 0xa00, disk.fixed_image.begin() + 512) &&
            std::equal(mem.bytes.begin() + 0x800, mem.bytes.begin() + 0xa00, mem.bytes.begin() + 0xa00) &&
            std::all_of(disk.image.begin(), disk.image.end(), [](uint8_t byte) { return byte == 0; }),
            "diagnostic disk write readback or floppy write protection");
    std::cout << "PC286 native: fixed disk write/readback and floppy write protection PASS\n";
}

std::vector<GuestKey> ReadGuestKeys(const char *path, unsigned game_clocks) {
    std::vector<GuestKey> keys;
    if (!path) return keys;
    std::ifstream input(path);
    Require(input.good(), "cannot open private game key script");
    std::string line;
    unsigned number = 0;
    while (std::getline(input, line)) {
        ++number;
        std::istringstream row(line);
        row >> std::ws;
        if (row.eof() || row.peek() == '#') continue;
        unsigned clock, value;
        const auto location = "game key script line " + std::to_string(number);
        Require(bool(row >> std::dec >> clock >> std::hex >> value) && clock < game_clocks &&
                value > 0 && value <= 0xffff && (keys.empty() || clock >= keys.back().clock),
                "invalid clock or BIOS key at " + location);
        row >> std::ws;
        Require(row.eof() || row.peek() == '#', "unexpected input at " + location);
        keys.push_back({clock, uint16_t(value)});
    }
    Require(input.eof(), "could not read private game key script");
    return keys;
}

void FreeDosBootstrap(Vfes_286 &dut, const std::string &path,
                      const std::string &rom_path, const std::string &kernel_path,
                      const char *fixed_path, const char *vga_path, const char *frame_path,
                      const char *speaker_path, unsigned game_clocks, const std::vector<GuestKey> &game_keys,
                      bool protected_dos) {
    constexpr unsigned entry = 0x7c00, destination = 0x27a00, kernel_entry = 0x600;
    const char *requested_program = fixed_path ? std::getenv("PC286_GAME_PROGRAM") : nullptr;
    const std::string program = requested_program && *requested_program ? requested_program : "ULTIMA6";
    Require(program.size() <= 12 && program.find_first_not_of("ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.") == std::string::npos,
            "PC286_GAME_PROGRAM must be a DOS program name in uppercase");
    std::ifstream disk_file(path, std::ios::binary);
    DiagnosticDevices disk;
    disk.image.assign(std::istreambuf_iterator<char>(disk_file), {});
    Require(disk.image.size() == 360 * 1024 && disk.image[510] == 0x55 && disk.image[511] == 0xaa,
            "cannot read FreeDOS 360 KiB floppy: " + path);
    if (fixed_path) disk.AttachFixedDisk(fixed_path);
    const auto sector = disk.image.begin();
    std::ifstream rom_file(rom_path, std::ios::binary);
    const std::vector<uint8_t> rom(std::istreambuf_iterator<char>(rom_file), {});
    Require(rom.size() == 0x10000, "cannot read PC286 diagnostic ROM: " + rom_path);
    DiagnosticDiskWrite(dut, rom);
#ifdef FES_PC286_VGA
    if (vga_path) {
        NativeSpeakerControl(dut, rom);
        NativeExtendedMemoryControl(dut, rom);
    }
#endif

    std::ifstream kernel_file(kernel_path, std::ios::binary);
    const std::vector<uint8_t> kernel(std::istreambuf_iterator<char>(kernel_file), {});
    Require(!kernel.empty() && kernel.size() <= 65536, "bad reference KERNEL.SYS");

    Memory mem;
    mem.devices = &disk;
    std::copy_n(sector, 512, mem.bytes.begin() + entry);
    std::copy(rom.begin(), rom.end(), mem.bytes.begin() + 0x0f0000);
    std::copy(rom.begin(), rom.end(), mem.bytes.begin() + 0xff0000);
#ifdef FES_PC286_VGA
    NativeVga vga;
    NativeAudio audio;
    if (speaker_path) audio.StartTrace(speaker_path);
    if (vga_path) {
        std::ifstream input(vga_path, std::ios::binary);
        const std::vector<uint8_t> vga_rom(std::istreambuf_iterator<char>(input), {});
        Require(vga_rom.size() == 0x8000 && vga_rom[0] == 0x55 && vga_rom[1] == 0xaa,
                "expected the pinned 32 KiB LGPL VGA ROM");
        std::copy(vga_rom.begin(), vga_rom.end(), mem.bytes.begin() + 0xc0000);
        mem.vga = &vga;
        mem.audio = &audio;
        mem.use_at_timer = true;
    }
#else
    (void)vga_path;
    (void)frame_path;
    (void)speaker_path;
#endif
    // Test firmware comes with a minimal IVT populated by the harness. The
    // guest takes its normal INT and IRET paths from the original boot sector.
    const auto vector = [&](unsigned number, uint8_t page) {
        const uint8_t entry[] = {0, page, 0, 0xf0};
        std::copy(std::begin(entry), std::end(entry), mem.bytes.begin() + 4 * number);
    };
    vector(0x10, 1);
    if (vga_path) {
        vector(0x08, 9);
        vector(0x0f, 10); // Spurious master IRQ7, no real IRQ7 source wired.
        vector(0x15, 11);
        vector(0x1c, 10);
    }
    vector(0x11, 4);
    vector(0x12, 3);
    vector(0x13, 2);
    vector(0x16, 5);
    vector(0x1a, 6);
    vector(0x1e, 7); // Pointer to the floppy parameter table, not a handler.
    std::fill_n(mem.bytes.begin() + 0x400, 0x100, 0); // BIOS Data Area after test firmware init.
    mem.bytes[0x410] = 0x21; // One floppy, 80-column colour.
    mem.bytes[0x413] = 0x80; // BDA conventional memory in KiB, 0280h = 640.
    mem.bytes[0x414] = 0x02;
    mem.bytes[0x41a] = mem.bytes[0x41c] = 0x1e;
    mem.bytes[0x449] = 3; // Video mode and text width.
    mem.bytes[0x44a] = 80;
    mem.bytes[0x463] = 0xd4; // Colour CRTC base, 03D4h.
    mem.bytes[0x464] = 0x03;
    const uint8_t timer[] = {0x58,0x00,0x0c,0x00,0x00}; // BIOS tick count at noon, no rollover.
    std::copy(std::begin(timer), std::end(timer), mem.bytes.begin() + 0x46c);
    mem.bytes[0x475] = fixed_path ? 1 : 0;
    Begin(dut, false, 0, 0, 0);
    bool saw_disk = false, saw_copy = false, saw_fat = false, saw_service = false;
    size_t sector_bus = 0;
    bool first_read = false, reached_kernel = false, ran_mover = false;
    const unsigned fat_sector = sector[0x0e] | (unsigned(sector[0x0f]) << 8);
    const unsigned root_sector = fat_sector + unsigned(sector[0x10]) *
                                (sector[0x16] | (unsigned(sector[0x17]) << 8));
    for (unsigned i = 0; i < 4'000'000; ++i) {
        if (dut.phase == Ts && dut.status == Code) {
            if (!saw_disk && dut.address == entry) {
                saw_disk = true;
                sector_bus = mem.operands.size();
            }
            if (dut.address == destination + 0x5e) {
                Require(saw_disk && std::equal(sector, sector + 512, mem.bytes.begin() + destination),
                        "far handoff before all 512 bytes were copied");
                saw_copy = true;
            }
            if (dut.address == 0xf0200) saw_service = true;
            if (first_read && dut.address == kernel_entry) {
                if (!reached_kernel) {
                    Require(std::equal(kernel.begin(), kernel.end(), mem.bytes.begin() + kernel_entry),
                            "guest-loaded KERNEL.SYS differs from independent FAT extraction");
                    reached_kernel = true;
                } else {
                    ran_mover = true;
                    break;
                }
            }
        }
        if (saw_copy && dut.ip == 0x7ca3) {
            Require(dut.cx == 5 && (dut.flags & 0x200), "shift count or IF at FAT setup");
            saw_fat = true;
        }
        if (!first_read && saw_service && dut.ip == 0x7dc1) {
            Require((dut.flags & 0x201) == 0x200 && disk.console == "." &&
                    disk.requests == 1 && disk.cursor == 512 && disk.lba == root_sector &&
                    std::equal(sector + 512 * root_sector, sector + 512 * (root_sector + 1),
                               mem.bytes.begin() + 0x261a0),
                    "first INT 13h did not return the root sector to the guest buffer");
            first_read = true;
        }
        Require(!dut.unsupported && !dut.halted,
                "sector stopped before KERNEL.SYS at IP=" + std::to_string(dut.ip));
        mem.Step(dut);
    }
    Require(saw_copy && saw_fat && first_read && reached_kernel && disk.cursor == 512,
            "FreeDOS boot sector did not reach KERNEL.SYS: IP=" + std::to_string(dut.ip));
    constexpr unsigned dap = destination - 0x40;
    const std::array<uint8_t,8> packet {0x10,0x00,0x01,0x00,0xa0,0x63,0xe0,0x1f};
    Require(std::equal(packet.begin(), packet.end(), mem.bytes.begin() + dap),
            "FreeDOS did not build its disk address packet on the new stack");
    const unsigned start_fat = destination - 0x2e;
    Require(mem.bytes[start_fat] == sector[0x0e] && mem.bytes[start_fat + 1] == sector[0x0f] &&
            mem.bytes[start_fat + 2] == 0 && mem.bytes[start_fat + 3] == 0,
            "FreeDOS did not compute its first FAT sector from the BPB");
    const unsigned start_root = destination - 0x2a;
    Require(root_sector < 256 && mem.bytes[start_root] == root_sector &&
            mem.bytes[start_root + 1] == 0 && mem.bytes[start_root + 2] == 0 &&
            mem.bytes[start_root + 3] == 0, "FreeDOS did not compute the root directory sector");
    Require(mem.operands.size() >= sector_bus + 512, "relocation bypassed the guest CPU bus");
    for (unsigned i = 0; i < 256; ++i) {
        const auto read = mem.operands[sector_bus + 2 * i], write = mem.operands[sector_bus + 2 * i + 1];
        Require(read.status == MemRead && read.addr == entry + 2 * i && read.lanes == 3 &&
                write.status == MemWrite && write.addr == destination + 2 * i && write.lanes == 3,
                "REP MOVSW did not copy the sector in guest bus order");
    }
    // The compressed kernel's initial mover copies forward into an
    // overlapping lower segment, inserting the BIOS drive byte first.
    constexpr unsigned moved_bytes = 0xab35, moved_base = 0x5e0;
    Require(ran_mover && kernel.size() > moved_bytes && dut.ip == 0 &&
            mem.bytes[moved_base] == 0 &&
            std::equal(kernel.begin() + 1, kernel.begin() + 1 + moved_bytes,
                       mem.bytes.begin() + moved_base + 1),
            "FreeDOS kernel mover did not run and jump into the relocated image");
    std::cout << "PC286 native: FreeDOS VBR reached 0060:0000 with " << kernel.size()
              << " verified KERNEL.SYS bytes after " << disk.requests << " INT 13h reads\n";
    std::cout << "PC286 native: kernel mover ran and entered its relocated bootstrap\n";
    mem.record_operands = false;

    const auto guest_pc = [&]() {
        std::ostringstream s;
        s << std::hex << dut.cs << ':' << dut.ip;
        return s.str();
    };
    // The pinned kernel unpacks itself in place, asks BIOS for the amount
    // of conventional memory, then copies the unpacked image high and
    // enters it. Track committed CS:IP, not a speculative code fetch.
    constexpr unsigned unpacked_cs = 0x267, high_cs = 0x909f, high_entry = 0x95b5;
    constexpr unsigned mem_query = 0x300, verified_copy_bytes = 0xf500;
    const std::string before_init = disk.console;
    bool queried_memory = false, ran_high = false;
    for (unsigned i = 0; i < 7'000'000; ++i) {
        if (dut.halted || dut.unsupported || dut.cs == 0xcccc)
            throw std::runtime_error("FreeDOS stopped during kernel unpack/startup at " + guest_pc());
        if (dut.cs == 0xf000 && dut.ip == mem_query) {
            Require(disk.console == before_init + "12", "unpacked kernel did not enter its memory-size query");
            queried_memory = true;
        }
        if (!ran_high && dut.cs == high_cs && dut.ip == high_entry) {
            // Exclude the live stack at the top of the moved image, where
            // the guest pushed the target CS:IP for the far return.
            const auto source = mem.bytes.begin() + 16 * unpacked_cs;
            Require(queried_memory &&
                    std::equal(source, source + verified_copy_bytes, mem.bytes.begin() + 16 * high_cs),
                    "kernel did not relocate the unpacked image to the top of conventional memory");
            ran_high = true;
        }
        if (ran_high && disk.console == before_init + "123") break;
        mem.Step(dut);
    }
    Require(ran_high && disk.console == before_init + "123",
            "FreeDOS did not run its unpacked kernel from high conventional memory at " + guest_pc());
    std::cout << "PC286 native: FreeDOS unpacked and ran its kernel at 909f:95b5 after INT 12h\n";

    const std::string prompt = "A:\\>", payload = "FES PC/XT DOS boot\r\n";
    constexpr uint16_t keys[] = {
        0x1454,0x1559,0x1950,0x1245,0x3920, // TYPE + space
        0x2146,0x1245,0x1f53,0x2d58,0x1454,0x342e,0x1454,0x2d58,0x1454,0x1c0d, // FESXT.TXT + Enter
    };
    size_t console_seen = disk.console.size(), first_prompt = std::string::npos;
    unsigned reads_at_prompt = 0;
    bool returned_to_prompt = false;
    for (unsigned i = 0; i < 50'000'000; ++i) {
        if (dut.halted || dut.unsupported || dut.cs == 0xcccc) {
            std::cerr << disk.console << '\n';
            throw std::runtime_error("FreeDOS stopped before the command completed at " + guest_pc());
        }
        if (disk.console.size() != console_seen) {
            console_seen = disk.console.size();
            if (first_prompt == std::string::npos) {
                first_prompt = disk.console.find(prompt);
                if (first_prompt != std::string::npos) {
                    Require(disk.console.find("FreeCom version ") < first_prompt && disk.requests > 95,
                            "no FreeCOM boot or post-kernel reads before prompt");
                    reads_at_prompt = disk.requests;
                    for (auto key : keys) mem.QueueBiosKey(key);
                }
            } else {
                const auto result = disk.console.find(payload, first_prompt + prompt.size());
                if (result != std::string::npos &&
                    disk.console.find(prompt, result + payload.size()) != std::string::npos) {
                    returned_to_prompt = true;
                    break;
                }
            }
        }
        mem.Step(dut);
    }
    Require(returned_to_prompt && disk.requests > reads_at_prompt && disk.cursor == disk.transfer_size,
            "FreeCOM did not read and TYPE FESXT.TXT then return to the prompt at " + guest_pc());
    std::cout << "PC286 native: FreeDOS A:\\> accepted TYPE FESXT.TXT and returned to the prompt\n";
    if (protected_dos) {
        const unsigned reads_before = disk.requests;
        for (auto key : {0x1950, 0x324d, 0x1c0d}) mem.QueueBiosKey(key); // PM + Enter
        for (unsigned i = 0; i < 5'000'000 && !dut.halted && !dut.unsupported; ++i)
            mem.Step(dut);
        Require(disk.requests > reads_before && dut.halted && !dut.unsupported && dut.cs == 8 &&
                (dut.register_image[0] & 0xffff) == 0x286 && (dut.register_image[1] >> 16) == 0x3100,
                "FreeDOS PM.COM failed at " + guest_pc() + " console " + disk.console);
        std::cout << "PASS PC286 FreeDOS loaded PM.COM and completed protected checksum at "
                  << guest_pc() << '\n';
        return;
    }
#ifdef FES_PC286_VGA
    if (mem.use_at_timer) {
        Require(audio.interrupts > 0, "FreeDOS boot did not run with AT timer interrupts");
        std::cout << "PC286 native: DOS boot used " << audio.interrupts << " AT timer interrupts\n";
        if (mem.extended_moves) std::cout << "PC286 native: BIOS extended copies=" << mem.extended_moves << '\n';
    }
#endif

    if (!fixed_path) return;
#ifdef FES_PC286_VGA
    // Both sides of a game timing comparison start with the same verified
    // DOS state. Apply the profile before issuing any launch commands.
    if (const char *setting = std::getenv("PC286_GAME_RAM_WAITS"); setting && *setting) {
        const auto end = setting + std::strlen(setting);
        const auto result = std::from_chars(setting, end, mem.ram_waits);
        Require(result.ec == std::errc{} && result.ptr == end, "invalid PC286_GAME_RAM_WAITS");
        std::cout << "PC286 private probe: RAM wait clocks per bus beat=" << mem.ram_waits << '\n';
    }
#endif
    const std::string launch_command = program + '\r';
    const auto queue_line = [&](std::string_view command) {
        constexpr std::string_view symbols = "1234567890QWERTYUIOPASDFGHJKLZXCVBNM :\\.\r";
        constexpr uint8_t scans[] = {
            2,3,4,5,6,7,8,9,10,11, 0x10,0x11,0x12,0x13,0x14,0x15,0x16,0x17,0x18,0x19,
            0x1e,0x1f,0x20,0x21,0x22,0x23,0x24,0x25,0x26, 0x2c,0x2d,0x2e,0x2f,0x30,0x31,0x32,
            0x39,0x27,0x2b,0x34,0x1c,
        };
        for (auto ascii : command) {
            const auto idx = symbols.find(ascii);
            Require(idx < sizeof(scans), "invalid fixture console key");
            mem.QueueBiosKey((uint16_t(scans[idx]) << 8) | uint8_t(ascii));
        }
    };
    Require(disk.fixed_requests > 0, "FreeDOS did not read the fixed disk during boot");
    const std::string_view commands[] = {"C:\r","CD \\ULTIMA6\r",launch_command};
    const std::string_view prompts[] = {"C:\\>","C:\\ULTIMA6>"};
    unsigned stage = 0;
    size_t cursor = disk.console.size();
    queue_line(commands[stage++]);
    std::array<uint32_t,32> recent_pc{};
    unsigned pcs = 0;
    uint32_t previous_pc = 0xffffffff;
    size_t next_key = 0;
    PrivateRun run;
    run.Open("PC286_GAME_INBOX", "PC286_GAME_SAVE");
    bool stopped_by_operator = false;
    try {
        for (unsigned i = 0; i < game_clocks; ++i) {
            if (dut.unsupported || dut.cs == 0xcccc) break;
            const uint32_t cs_ip = uint32_t(dut.cs) << 16 | dut.ip;
            if (cs_ip != previous_pc) {
                recent_pc[pcs++ % recent_pc.size()] = cs_ip;
                previous_pc = cs_ip;
            }
            if (stage < 3 && disk.console.find(prompts[stage - 1], cursor) != std::string::npos) {
                cursor = disk.console.size();
                queue_line(commands[stage++]);
            }
            while (next_key < game_keys.size() && game_keys[next_key].clock == i) {
                Require(stage == 3, "game input is scheduled before the launch command");
                const auto key = game_keys[next_key++].value;
                mem.QueueBiosKey(key);
                std::cerr << "PC286 private probe +" << i << " clocks, BIOS key="
                          << std::hex << key << std::dec << ", PC=" << guest_pc() << '\n';
            }
            if (stage == 3 && i % 12'000 == 0) {
                run.Poll([&](uint16_t key) {
                    if (!mem.TryQueueBiosKey(key)) return false;
                    std::cerr << "PC286 private probe +" << i << " clocks, live BIOS key="
                              << std::hex << key << std::dec << ", PC=" << guest_pc() << '\n';
                    return true;
                });
            }
            if (run.Stopping() && disk.cursor == disk.transfer_size) {
                stopped_by_operator = true;
                break;
            }
#ifdef FES_PC286_VGA
            if (i && i % 4'000'000 == 0) {
                audio.FlushTrace();
                std::cerr << "PC286 private probe +" << i << " clocks, PC=" << guest_pc()
                          << ", video mode=" << std::hex << unsigned(mem.bytes[0x449]) << std::dec
                          << ", frames=" << vga.FrameCount() << ", VGA memory=" << vga.memory_requests
                          << ", fixed reads=" << disk.fixed_requests << ", fixed writes=" << disk.fixed_writes
                          << ", speaker edges=" << audio.speaker_edges
                          << ", IRQ vectors=" << audio.interrupts << ", spurious IRQ7=" << audio.spurious << '\n';
                vga.Capture(frame_path);
            }
#endif
            mem.Step(dut);
        }
    } catch (const std::runtime_error &error) {
        std::cerr << "PC286 private device stop: " << error.what() << '\n';
    }
#ifdef FES_PC286_VGA
    std::cerr << "VGA I/O=" << vga.port_requests << ", VGA memory=" << vga.memory_requests
              << ", frames=" << vga.FrameCount() << ", last port=" << std::hex << vga.last_port << "h"
              << std::dec << ", retrace reads low/high=" << vga.retrace_reads[0] << '/' << vga.retrace_reads[1] << '\n';
    std::cerr << disk.vga_debug;
    if (frame_path) vga.Capture(frame_path);
    audio.FlushTrace();
    std::cerr << "PIT/port B I/O=" << audio.requests << ", port 61h reads=" << audio.port_reads
              << ", port 61h writes=" << audio.port_writes
              << ", speaker edges=" << audio.speaker_edges << ", INTR vectors=" << audio.interrupts
              << ", spurious IRQ7=" << audio.spurious << ", last INTR vector=" << std::hex
              << audio.last_vector << "h" << std::dec << ", BIOS extended copies=" << mem.extended_moves
              << ", RAM wait clocks=" << mem.ram_wait_clocks << '\n';
#endif
    std::cerr << disk.console << '\n';
    if (stopped_by_operator) {
        if (run.Saving() && disk.fixed_writes) {
            run.Export(disk.fixed_image);
            std::cerr << "PC286 private probe saved a new image after " << disk.fixed_writes
                      << " fixed disk writes\n";
        }
        std::cerr << "PC286 private probe stopped by operator at " << guest_pc() << '\n';
        return;
    }
    std::ostringstream error;
    error << "private game probe stopped at " << guest_pc() << ", commands queued=" << stage
          << ", scripted keys queued=" << next_key << '/' << game_keys.size()
          << ", fixed reads=" << disk.fixed_requests << ", fixed writes=" << disk.fixed_writes << ", bytes=";
    const unsigned address = 16u * dut.cs + dut.ip;
    for (unsigned a = address - std::min(address, 32u); a < address + 16; ++a) {
        if (a == address) error << "| ";
        error << std::hex << unsigned(mem.bytes[a]) << ' ';
    }
    error << "; IRQ0 vector=";
    for (unsigned i = 0; i < 4; ++i) error << std::hex << unsigned(mem.bytes[0x20 + i]) << ' ';
    error << "; CPU halted=" << unsigned(dut.halted) << ", unsupported=" << unsigned(dut.unsupported)
          << "; last low-memory operand=" << mem.last_low_read << "h\nrecent guest PCs=";
    for (unsigned i = pcs - std::min(pcs, unsigned(recent_pc.size())); i < pcs; ++i) {
        const auto addr = recent_pc[i % recent_pc.size()];
        error << (addr >> 16) << ':' << (addr & 0xffff) << ' ';
    }
    throw std::runtime_error(error.str());
}

void RegisterTimingAndPrefix(Vfes_286 &dut) {
    Memory mem;
    // The branch target must include the ignored CS override on NOP.
    const uint8_t jump[] = {0x2e,0x90, 0xeb,0x01, 0xf4, 0xb0,0x5a, 0xf4};
    std::copy(std::begin(jump), std::end(jump), mem.bytes.begin());
    Begin(dut, true, 0, 0, 0);
    for (unsigned i = 0; i < 128 && !dut.halted && !dut.unsupported; ++i) mem.Step(dut);
    Require(dut.halted && dut.ip == sizeof(jump) && dut.al == 0x5a, "branch after prefixed NOP");

    // The first INC is a single byte with no extra refill clocks.
    // Either word encoding and the CL forms take two clocks once queued.
    const uint8_t code[] = {0x41, 0x49, 0xff,0xc1, 0xff,0xc9, 0xfe,0xc1, 0xfe,0xc9, 0xf4};
    std::copy(std::begin(code), std::end(code), mem.bytes.begin());
    Begin(dut, true, 0, 0, 0, 0x1234, 1);
    unsigned changes = 0, last = 0;
    for (unsigned t = 0; t < 128 && !dut.halted && !dut.unsupported; ++t) {
        const auto cx = dut.cx;
        mem.Step(dut);
        if (cx == dut.cx) continue;
        Require(dut.cx == ((changes & 1) ? 0x1234 : 0x1235) && (dut.flags & 1), "register INC/DEC or CF");
        if (changes) Require(t - last == 2, "register INC/DEC interval");
        ++changes;
        last = t;
    }
    Require(dut.halted && changes == 6 && dut.ip == sizeof(code), "incomplete register INC/DEC");
}

void SegmentEndAndUnsupported(Vfes_286 &dut) {
    // FFE8: JE/LOOP +12h to HLT at FFFC. Only two code words fit
    // at the target. Each of the six actual fetches may stretch, the
    // final idle slot cannot sample READY or request a seventh word.
    for (unsigned opcode : {0x74u, 0xe2u}) {
        for (unsigned waits : {0u, 2u, 4u}) {
            Begin(dut, true, 0x1000, 0xffe8, 0, 2, 0x40);
            constexpr unsigned offsets[] = {0xffe8, 0xffea, 0xffec, 0xffee, 0xfffc, 0xfffe};
            unsigned fetches = 0, left = 0;
            // The fourth prefetch overlaps branch execution. The target
            // needs both the redirect and a free bus, then two fetches,
            // two idle refill clocks and two clocks to issue HLT.
            const unsigned redirect = (opcode == 0x74 ? 10 : 11) + 3 * waits;
            const unsigned target = std::max(redirect, 4 * (2 + waits));
            const unsigned last = target + 2 * (2 + waits) + 4;
            for (unsigned t = 0; t < last; ++t) {
                Require(!dut.unsupported && !dut.halted, "early halt near CS limit");
                if (dut.phase == Ts) {
                    Require(fetches < std::size(offsets) && dut.status == Code && dut.lanes == 3 &&
                            dut.address == 0x10000 + offsets[fetches], "unexpected CS-limit fetch");
                    if (fetches == 4) Require(t == target, "wrong branch target clock");
                    dut.rdata = fetches == 0 ? 0x1200 | opcode : 0x90f4;
                    ++fetches;
                    left = waits;
                }
                dut.ready = dut.phase == Tc && !left;
                if (dut.phase == Tc && left) --left;
                Clock(dut);
            }
            Require(dut.halted && dut.phase == Ts && dut.status == Halt && dut.ip == 0xfffd &&
                    fetches == std::size(offsets), "late halt or missing fetch near CS limit");
        }
    }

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

    Begin(dut, true, 0x1000, 0xffff, 0);
    dut.rdata = 0x0f05; // 0F at the segment limit cannot consume a second byte.
    dut.ready = 1;
    for (unsigned i = 0; i < 20 && !dut.unsupported; ++i) {
        Require(dut.phase != Ts || dut.address == 0x1ffff, "fetch crossed the CS limit");
        Clock(dut);
    }
    Require(dut.unsupported && !dut.halted && dut.ip == 0xffff, "incomplete 0F at CS limit");

    Begin(dut, true, 0, 0, 0);
    dut.rdata = 0x900f;
    dut.ready = 1;
    for (unsigned i = 0; i < 20 && !dut.unsupported; ++i) Clock(dut);
    Require(dut.unsupported && !dut.halted && dut.ip == 0,
            "unsupported opcode must stop without committing");
}
} // namespace

int main(int argc, char **argv) {
    std::cout << std::unitbuf;
    const bool protected_dos = argc == 6 && std::string_view(argv[1]) == "--protected-dos";
    if (protected_dos) {
        --argc;
        ++argv;
    }
#ifdef FES_PC286_VGA
    const bool game = argc == 10 || argc == 11;
    const bool at_boot = argc == 6;
#else
    const bool game = false;
    const bool at_boot = false;
#endif
    const bool topbench = argc == 3 && std::string_view(argv[1]) == "--topbench";
    const std::string_view mode = argc == 3 ? argv[1] : "";
    const Suite suite = mode == "--mov-sample" ? Suite::MovSample :
                        mode == "--mov-rm" ? Suite::MovFull :
                        mode == "--mov-imm" ? Suite::MovImmediate :
                        mode == "--dos-ops" ? Suite::DosOps :
                        mode == "--dos-sample" ? Suite::DosSample :
                        mode == "--divide-faults" ? Suite::DivideFaults :
                        mode == "--branches" ? Suite::Branches :
                        mode == "--branch-sample" ? Suite::BranchSample :
                        mode == "--ports" ? Suite::Ports :
                        mode == "--port-sample" ? Suite::PortSample : Suite::Basic;
    const bool protected_entry = argc == 2 && std::string_view(argv[1]) == "--protected-entry";
    if (!protected_entry && argc != 5 && !game && !at_boot && !topbench && suite == Suite::Basic) {
        std::cerr << "usage: Vfes_286 --protected-entry\n"
                     "       Vfes_286 --protected-dos capture-table probe-floppy bootstrap-rom extracted-kernel\n"
                     "       Vfes_286 capture-table freedos-floppy bootstrap-rom extracted-kernel"
                     " [vga-rom | private-fixed-disk vga-rom frame-output.ppm speaker.csv guest-clocks [key-script]]\n"
                     "       Vfes_286 --mov-sample|--mov-rm|--mov-imm|--dos-ops|--dos-sample capture-table\n"
                     "       Vfes_286 --port-sample|--ports|--branch-sample|--branches capture-table\n"
                     "       Vfes_286 --divide-faults capture-table\n"
                     "       Vfes_286 --topbench body.bin\n";
        return 2;
    }
    try {
        const unsigned game_clocks = game ? unsigned(std::stoul(argv[9])) : 0;
        const auto game_keys = ReadGuestKeys(game && argc == 11 ? argv[10] : nullptr, game_clocks);
        Vfes_286 dut;
        if (protected_entry) {
            ProtectedEntry(dut);
            ProtectedInterrupts(dut);
            dut.final();
            return 0;
        }
        if (topbench || suite != Suite::Basic) {
            if (topbench) Topbench(dut, argv[2]);
            else Replay(dut, argv[2], suite);
            dut.final();
            return 0;
        }
        Replay(dut, argv[1]);
        WaitStates(dut);
        PortWidths(dut);
        WarmPortB(dut);
        HoldEdges(dut);
        HoldBus(dut);
        QueuedMoves(dut);
        QueuedXlat(dut);
        EmptyCoprocessor(dut);
        WarmLoop(dut);
        DescriptorStores(dut, protected_dos);
        RealModeLoadall(dut);
        WarmShortBranches(dut);
        CountBranches(dut);
        WarmMemoryLoopRates(dut);
        RegisterTimingAndPrefix(dut);
        SegmentEndAndUnsupported(dut);
        OddOperand(dut);
        SoftwareInterrupt(dut);
        ExternalInterrupt(dut);
        InterruptibleRep(dut);
        std::cout << "PC286 native: interrupt and restart REP at element boundaries PASS\n";
        StackSegmentInterruptShadow(dut);
        RealModeFlags(dut);
        IntegerFlags(dut);
        MultiplyDivide(dut);
        QueuedMultiplyDivide(dut);
        AdjustDigits(dut);
        DecimalAdjust(dut);
        SignedMultiplyDivide(dut);
        DivideErrorEntry(dut);
        ImmediateMultiply(dut);
        InterruptAfterUnaryWrite(dut);
        ScanStrings(dut);
        CountBranchesAndNot(dut);
        AbsoluteMovesAndIncDec(dut);
        StackOperands(dut);
        ControlOperands(dut);
        StackMultiple(dut);
        StackTransfers(dut);
        StringPorts(dut);
        StringPortTiming(dut);
        ProcedureFrames(dut);
        ProcedureTiming(dut);
        TestImmediate(dut);
        ExchangeMemory(dut);
        NegateAndFlagTransfer(dut);
#ifdef FES_PC286_VGA
        NativeTimerControl(dut);
#endif
        std::cout << "PC286 native: stack/control operands, immediate TEST, memory XCHG and flag transfer PASS\n";
        std::cout << "PC286 native: SCAS, count branches, NOT, absolute MOV and grouped INC/DEC PASS\n";
        FreeDosBootstrap(dut, argv[2], argv[3], argv[4], game ? argv[5] : nullptr,
                         game ? argv[6] : at_boot ? argv[5] : nullptr,
                         game ? argv[7] : nullptr, game ? argv[8] : nullptr,
                         game_clocks, game_keys, protected_dos);
        dut.final();
        std::cout << "PC286 native: reset alias, READY waits, working loop, odd CS limit, odd data word and unsupported-op stop PASS\n";
    } catch (const std::exception &error) {
        std::cerr << "PC286 native FAIL: " << error.what() << '\n';
        return 1;
    }
}
