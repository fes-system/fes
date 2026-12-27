// SPDX-License-Identifier: GPL-2.0-or-later
#include "Vpce_cpu.h"

#include <algorithm>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <initializer_list>
#include <iterator>
#include <stdexcept>
#include <string>
#include <vector>

#ifdef PCE_VECTORS
#include "Vpce_cpu___024root.h"
#include <fstream>
#endif

namespace {
using Byte = uint8_t;
using Address = uint32_t;
constexpr Address ram = 0xf8 * 8192;
constexpr Address vdc = 0xff * 8192;

void check(bool pass, const char *description) {
    if (!pass) throw std::runtime_error(description);
}

void tick(Vpce_cpu &cpu) {
    cpu.clk = 1;
    cpu.eval();
    cpu.clk = 0;
    cpu.eval();
}

void reset(Vpce_cpu &cpu) {
    cpu.nmi = cpu.irq1 = cpu.irq2 = cpu.irq_timer = 0;
    cpu.ce = cpu.ready = cpu.reset = 1;
    cpu.rdata = 0;
    cpu.clk = 0;
    cpu.eval();
    tick(cpu);
    cpu.reset = 0;
    cpu.eval();
}

#ifdef PCE_VECTORS
// Optional SingleStepTests/huc6280 v1 replay. Read little-endian records
// directly. The recorded bus supplies read data and checks every write,
// so no test memory image or third-party test code is needed.
class Records {
    std::ifstream input;

public:
    explicit Records(const std::string &filename) : input(filename, std::ios::binary) {
        if (!input) throw std::runtime_error("cannot open " + filename);
    }

    uint32_t number(unsigned width = 4) {
        uint32_t value = 0;
        for (unsigned i = 0; i < width; ++i) {
            const int c = input.get();
            if (c < 0) throw std::runtime_error("truncated test record");
            value |= uint32_t(c) << (8 * i);
        }
        return value;
    }

    struct State {
        Byte a, x, y, sp, p, mpr[8];
        uint16_t pc;
    };

    State state() {
        State s;
        const auto size = number();
        s.a = number(1);
        s.x = number(1);
        s.y = number(1);
        s.sp = number(1);
        s.p = number(1);
        s.pc = number(2);
        for (auto &page : s.mpr) page = number(1);
        const auto pairs = number();
        check(pairs <= 500 && size == 23 + pairs * 5, "invalid state size");
        input.ignore(pairs * 5);
        return s;
    }

    void header(unsigned opcode) {
        number(); // enclosing record length
        input.ignore(50);
        check(number() == opcode, "wrong opcode in test file");
    }
};

void replay(const std::string &dir) {
    Vpce_cpu cpu;
    unsigned complete = 0, prefixes = 0, errors = 0;
    for (unsigned op = 0; op < 256; ++op) {
        char file[20];
        std::snprintf(file, sizeof(file), "/%02x.json.bin", op);
        Records records(dir + file);
        const auto tests = records.number();
        check(tests == 2500, "unexpected v1 test count");
        unsigned failures = 0;
        Byte latch = 0;
        for (unsigned test = 0; test < tests; ++test) {
            records.header(op);
            const auto initial = records.state();
            const auto final = records.state();
            const auto clocks = records.number(), captured = records.number();
            check(captured && captured == std::min(clocks, 500u), "invalid cycle count");

            reset(cpu);
            for (int i = 0; i < 3; ++i) tick(cpu); // reach first fetch
            auto &r = *cpu.rootp;
            const auto fetch = r.pce_cpu__DOT__step;
            r.pce_cpu__DOT__a = initial.a;
            r.pce_cpu__DOT__x = initial.x;
            r.pce_cpu__DOT__y = initial.y;
            r.pce_cpu__DOT__sp = initial.sp;
            r.pce_cpu__DOT__p = initial.p;
            r.pce_cpu__DOT__pc = initial.pc;
            // TMA #0 in these vectors observes the previous test's MPR bus.
            r.pce_cpu__DOT__mpr_latch = latch;
            std::copy_n(initial.mpr, 8, &r.pce_cpu__DOT__mpr[0]);
            cpu.eval();
            bool failed = false;
            Byte immediate = 0;
            for (unsigned i = 0; i < captured; ++i) {
                const auto cycle = records.number();
                const unsigned kind = cycle & 7;
                const Address addr = (cycle >> 3) & 0x1fffff;
                const Byte value = cycle >> 24;
                const bool bus = kind == 1 || kind == 2;
                // The generator omits VDC writes. Check these independently
                // against the operand and the port selected by the opcode.
                if (i == 1) immediate = value;
                const bool direct = (op == 3 || op == 0x13 || op == 0x23) && i == 3;
                const Address port = vdc + (op == 3 ? 0 : (op == 0x13 ? 2 : 3));
                if (cpu.vdc_direct != direct || cpu.valid != (bus || direct) ||
                    (direct && (!cpu.we || cpu.addr != port || cpu.wdata != immediate)) ||
                    (bus && (cpu.addr != addr || cpu.we != (kind == 2) ||
                             (cpu.we && cpu.wdata != value))) ||
                    (i && r.pce_cpu__DOT__step == fetch && !r.pce_cpu__DOT__idle)) {
                    if (!failed && !failures)
                        std::fprintf(stderr, "%02x #%u cycle %u bus %u/%u %06x=%02x "
                                     "expected kind %u %06x=%02x\n", op, test, i,
                                     cpu.valid, cpu.we, cpu.addr, cpu.wdata, kind, addr, value);
                    failed = true;
                }
                cpu.rdata = value;
                tick(cpu);
            }
            latch = r.pce_cpu__DOT__mpr_latch;
            if (clocks == captured) {
                ++complete;
                if (r.pce_cpu__DOT__step != fetch || r.pce_cpu__DOT__idle ||
                    r.pce_cpu__DOT__pc != final.pc || r.pce_cpu__DOT__p != final.p ||
                    r.pce_cpu__DOT__a != final.a || r.pce_cpu__DOT__x != final.x ||
                    r.pce_cpu__DOT__y != final.y || r.pce_cpu__DOT__sp != final.sp ||
                    !std::equal(final.mpr, final.mpr + 8, &r.pce_cpu__DOT__mpr[0])) {
                    if (!failed && !failures)
                        std::fprintf(stderr, "%02x #%u PC/P/A/X/Y/S %04x/%02x/%02x/%02x/"
                                     "%02x/%02x expected %04x/%02x/%02x/%02x/%02x/%02x\n",
                                     op, test, r.pce_cpu__DOT__pc, r.pce_cpu__DOT__p,
                                     r.pce_cpu__DOT__a, r.pce_cpu__DOT__x, r.pce_cpu__DOT__y,
                                     r.pce_cpu__DOT__sp, final.pc, final.p, final.a, final.x,
                                     final.y, final.sp);
                    failed = true;
                }
            } else {
                ++prefixes;
            }
            failures += failed;
        }
        if (failures) std::fprintf(stderr, "%02x failures %u\n", op, failures);
        errors += failures;
    }
    std::printf("HuC6280 v1 replay %u full instructions, %u prefixes, %u failures\n",
                complete, prefixes, errors);
    check(!errors, "vector mismatch");
    check(complete == 627519 && prefixes == 12481, "unexpected replay coverage");
}
#endif

// These programs use only the public bus. Reset maps MPR7 to physical bank
// zero. The startup code puts ZP/stack in bank F8 and maps two discontiguous
// banks to neighboring logical pages for the address crossing tests.
struct Machine {
    Vpce_cpu cpu;
    std::vector<Byte> mem = std::vector<Byte>(1u << 21);
    Address here = 0;
    unsigned clocks = 0, direct_writes = 0;

    Machine() {
        mem[0x1fff] = 0xe0;
        emit({0xd4, 0xa9, 0xf8, 0x53, 0x02, 0xa2, 0xff, 0x9a,
              0xa9, 0x20, 0x53, 0x04, 0xa9, 0x40, 0x53, 0x08});
        reset(cpu);
        check(!cpu.fast && reading(0x1ffe), "reset vector low byte");
        advance();
        check(reading(0x1fff), "reset vector high byte");
        until(here);
        check(cpu.fast, "CSH did not select high speed");
    }

    void emit(std::initializer_list<Byte> bytes) {
        for (auto byte : bytes) mem[here++] = byte;
    }

    bool reading(Address address) const {
        return cpu.valid && !cpu.we && cpu.addr == address;
    }

    void advance(bool stalls = true) {
        const auto address = cpu.addr;
        const auto value = cpu.wdata;
        const auto write = cpu.we;
        const auto valid = cpu.valid;
        const auto direct = cpu.vdc_direct;
        check(!write || valid, "write asserted when invalid");
        check(!direct || write, "VDC strobe without write");
        if (stalls) {
            for (int i = 0; i < 2; ++i) {
                cpu.ce = i;
                cpu.ready = !i;
                cpu.rdata = i ? 0x00 : 0xff;
                tick(cpu);
                check(cpu.addr == address && cpu.wdata == value && cpu.we == write &&
                      cpu.valid == valid && cpu.vdc_direct == direct, "unstable stalled bus");
            }
        }
        cpu.ce = cpu.ready = 1;
        cpu.rdata = mem[address];
        if (write) mem[address] = value;
        direct_writes += direct;
        tick(cpu);
        ++clocks;
    }

    void until(Address address) {
        for (unsigned i = 0; i < 2000; ++i) {
            if (reading(address)) return;
            advance();
        }
        throw std::runtime_error("program did not reach address " + std::to_string(address));
    }
};

void mapping_and_alu() {
    Machine m;
    m.emit({
        0x43, 0x0c, 0x85, 0x10,             // TMA of MPR2 | MPR3
        0xa9, 0x55, 0x53, 0x30,             // TAM to two pages
        0x43, 0x20, 0x85, 0x11,
        0xa9, 0x45, 0x85, 0x30,             // decimal memory accumulator
        0xa2, 0x30, 0xa9, 0x7f, 0xf8, 0x18,
        0xf4, 0x69, 0x55, 0x85, 0x12,       // SET ADC, A unchanged
        0x08, 0xd8, 0x69, 0x00, 0x85, 0x13, // T consumed, add carry to A
        0x68, 0x85, 0x14,                   // saved decimal status
        0xf8, 0x38, 0x62, 0xe9, 0x01, 0x85, 0x15, 0xd8,
        0x97, 0x30, 0x9f, 0x30, 0x02,       // SMB1, BBS1
        0x64, 0x13, 0x17, 0x30,             // skip STZ, RMB1
        0xa9, 0xff, 0x85, 0xff, 0xa9, 0x5f, 0x85, 0x00,
        0xa0, 0x01, 0xb1, 0xff, 0x85, 0x16, // ($ff),Y wraps in ZP, crosses MPR
        0x20, 0x00, 0xe1, 0x85, 0x17,       // JSR/RTS
        0x03, 0x05, 0x13, 0x34, 0x23, 0x12, // ST0/1/2 without MPR0 = FF
        0x54                                // CSL
    });
    m.mem[0x40 * 8192] = 0x3e;
    m.mem[0x100] = 0x1a; // INC A
    m.mem[0x101] = 0x60; // RTS
    m.until(m.here);
    const Byte expected[] = {0x60, 0x55, 0x7f, 0x80, 0x1f, 0x99, 0x3e, 0x3f};
    check(std::equal(std::begin(expected), std::end(expected), &m.mem[ram + 0x10]),
          "mapping, ALU, pointer or stack program");
    check(m.mem[ram + 0x30] == 0 && m.mem[ram + 0x60] == 0, "RMB/SMB address");
    check(!m.cpu.fast && m.direct_writes == 3 && m.mem[vdc] == 5 &&
          m.mem[vdc+2] == 0x34 && m.mem[vdc+3] == 0x12, "VDC ports or CSL");
}

// Exercise every binary and valid packed-decimal input with both carries.
// Compare against signed integer overflow and ordinary base-100 arithmetic.
// The ROM loop saves the result and status in RAM before jumping back.
void arithmetic(bool decimal, bool subtract) {
    Machine m;
    const auto start = m.here;
    const int base = decimal ? 100 : 256;
    auto encode = [decimal](int v) { return Byte(decimal ? (v / 10) * 16 + v % 10 : v); };
    auto as_signed = [](int v) { return v < 128 ? v : v - 256; };
    m.emit({Byte(decimal ? 0xf8 : 0xd8), // SED or CLD
            0x89, 0x00,                  // BIT immediate selects initial V
            0xa9, 0x00, 0x18,            // LDA and CLC/SEC
            Byte(subtract ? 0xe9 : 0x69), 0x00,
            0x85, 0x10, 0x08, 0x28,      // STA, PHP, PLP
            0x4c, Byte(start), 0xe0});
    for (int c = 0; c <= 1; ++c) {
        m.mem[start + 2] = c * 64;
        m.mem[start + 5] = c ? 0x38 : 0x18;
        for (int a = 0; a < base; ++a) {
            m.mem[start + 4] = encode(a);
            for (int b = 0; b < base; ++b) {
                m.mem[start + 7] = encode(b);
                for (int i = 0; i < 25 + decimal; ++i) m.advance(false);
                check(m.reading(start), "arithmetic instruction timing");
                const int raw = a + c + (subtract ? -b - 1 : b);
                const int signed_raw = as_signed(a) + c +
                    (subtract ? -as_signed(b) - 1 : as_signed(b));
                const bool overflow = decimal ? c : signed_raw < -128 || signed_raw > 127;
                const bool carry = subtract ? raw >= 0 : raw >= base;
                const Byte value = encode((raw + base) % base);
                const Byte flags = 0x14 | (value & 0x80) | (overflow << 6) |
                                   (decimal << 3) | ((value == 0) << 1) | carry;
                if (m.mem[ram + 0x10] != value || m.mem[ram + 0x1ff] != flags) {
                    std::fprintf(stderr, "%s base %d a=%d b=%d carry=%d: %02x/%02x expected "
                                 "%02x/%02x\n", subtract ? "SBC" : "ADC", base, a, b, c,
                                 m.mem[ram + 0x10], m.mem[ram + 0x1ff], value, flags);
                    throw std::runtime_error("arithmetic result or flags");
                }
            }
        }
    }
}

void block_moves() {
    for (Byte opcode : {0x73, 0xc3, 0xd3, 0xe3, 0xf3}) {
        Machine m;
        const bool backwards = opcode == 0xc3;
        const Address source = backwards ? 0x6001 : 0x5ffe;
        auto map = [](Address logical) {
            return (logical >= 0x6000 ? 0x40u : 0x20u) * 8192 + (logical & 0x1fff);
        };
        for (unsigned i = 0; i < 4; ++i) m.mem[map(0x5ffe + i)] = 0x80 + i;
        m.emit({opcode, Byte(source), Byte(source >> 8), 0x40, 0x20, 4, 0});
        const auto start = m.clocks;
        unsigned written = 0;
        while (!m.reading(m.here)) {
            check(m.clocks - start < 42, "block transfer timeout");
            if (m.cpu.we && m.cpu.addr < ram + 0x100) {
                unsigned i = written++;
                const unsigned expected_src = backwards ? 3 - i : (opcode == 0xf3 ? i % 2 : i);
                const unsigned expected_dst = backwards ? 0x40 - i :
                    0x40 + (opcode == 0xd3 ? 0 : (opcode == 0xe3 ? i % 2 : i));
                check(m.cpu.addr == ram + expected_dst && m.cpu.wdata == 0x80 + expected_src,
                      "block addressing or byte order");
            }
            m.advance();
        }
        check(written == 4 && m.clocks - start == 17 + 6 * 4, "block timing");
        m.emit({0x85, 0x00, 0x86, 0x01, 0xba, 0x86, 0x02});
        m.until(m.here);
        check(m.mem[ram] == 0x40 && m.mem[ram+1] == 0xff && m.mem[ram+2] == 0xff,
              "block register/stack restore");
    }

    Machine m;
    m.emit({0xd3, 0, 0, 0, 0x40, 0, 0}); // TIN, length zero
    const auto start = m.clocks;
    unsigned written = 0;
    // The source itself visits the next PC. Count cycles before checking
    // fetch so that this read cannot be mistaken for instruction completion.
    while (m.clocks - start < 17 + 6 * 65536) {
        if (m.cpu.we && m.cpu.addr == 0x20 * 8192) ++written;
        m.advance(false);
    }
    check(written == 65536 && m.reading(m.here), "zero length transfer");
}

void interrupts() {
    Machine m;
    for (unsigned i = 0; i < 4; ++i) {
        m.mem[0x1ff6 + 2*i] = i * 0x20;
        m.mem[0x1ff7 + 2*i] = 0xe1;
        m.mem[0x100 + i * 0x20] = 0x40; // RTI
    }
    m.emit({0xf8, 0x58, 0xe8, 0x86, 0x10}); // SED, CLI, INX, STX
    m.cpu.irq1 = m.cpu.irq2 = m.cpu.irq_timer = 1;
    for (Address target : {0x140, 0x120, 0x100}) {
        m.until(target);
        check(m.mem[ram + 0x1ff] == 0xe0 && m.mem[ram + 0x1fe] == 0x13 &&
              (m.mem[ram + 0x1fd] & 0x1c) == 8, "IRQ push or CLI latency");
        if (target == 0x140) m.cpu.irq_timer = 0;
        if (target == 0x120) m.cpu.irq1 = 0;
        if (target == 0x100) m.cpu.irq2 = 0;
    }
    m.until(m.here);
    m.emit({0x00, 0x80}); // BRK and signature
    m.until(0x100);
    check((m.mem[ram + 0x1fd] & 0x1c) == 0x18 && m.mem[ram + 0x1fe] == m.here,
          "BRK status and return address");
    m.until(m.here);

    m.emit({0x78, 0xa2, 0x22, 0xa9, 0x03, 0xf4}); // SEI, LDX, LDA, SET
    m.until(m.here);
    m.emit({0x09, 0x40, 0x85, 0x23}); // ORA #40 goes to ZP after RTI
    m.cpu.nmi = 1;
    m.cpu.ce = 0;
    tick(m.cpu);
    m.cpu.nmi = 0;
    m.until(0x160);
    check((m.mem[ram + 0x1fd] & 0x3c) == 0x2c, "NMI stacked flags");
    m.until(m.here);
    check(m.mem[ram + 0x22] == 0x40 && m.mem[ram + 0x23] == 3, "RTI T flag");
}
} // namespace

int main(int argc, char **argv) {
    try {
        Verilated::commandArgs(argc, argv);
        mapping_and_alu();
        for (bool decimal : {false, true})
            for (bool subtract : {false, true}) arithmetic(decimal, subtract);
        block_moves();
        interrupts();
        std::puts("HuC6280 bus, mapping, arithmetic, transfers and interrupts passed");
#ifdef PCE_VECTORS
        check(argc <= 2, "expected an optional v1 directory");
        if (argc == 2) replay(argv[1]);
#else
        check(argc == 1, "rebuild with PCE_VECTORS for vector replay");
#endif
    } catch (const std::exception &e) {
        std::fprintf(stderr, "HuC6280 test failed: %s\n", e.what());
        return EXIT_FAILURE;
    }
    return EXIT_SUCCESS;
}
