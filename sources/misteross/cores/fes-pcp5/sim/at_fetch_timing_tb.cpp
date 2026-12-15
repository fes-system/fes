// SPDX-License-Identifier: MIT
#include "Vpcp5_at_memory.h"
#include <deque>
#include <array>
#include <cstdint>
#include <iostream>
#include <stdexcept>
#include <vector>

namespace {
// One refill burst: the aligned group of cache lines the RAM unit reads.
constexpr unsigned group_lines=8, group_bytes=16*group_lines;
void check(bool condition, const char* message) {
    if (!condition) throw std::runtime_error(message);
}

struct Fetch {
    Vpcp5_at_memory rtl;
    std::vector<uint8_t> ram = std::vector<uint8_t>(2 << 20);
    std::deque<std::array<uint32_t,4>> beats;   // owed by the accepted burst, one a clock
    unsigned clock = 0, return_at = 0;

    explicit Fetch(uint32_t pc) {
        rtl.cpu_probe = 0;
        position(pc);
        rtl.reset = 1;
        step();
        rtl.reset = 0;
        evaluate();
    }

    void position(uint32_t linear, uint32_t base = 0) {
        rtl.pc = linear;
        rtl.fetch_base = base;
        rtl.fetch_eip = linear - base;
    }

    void put(uint32_t address, uint32_t word) {
        for (unsigned i=0; i<4; ++i) ram.at(address+i) = uint8_t(word >> (8*i));
    }

    void evaluate() {
        rtl.clk = 0;
        rtl.cpu_fetch_hold = rtl.cpu_valid;
        rtl.eval();
        // This bench answers the requester on the memory unit's own clock.
        rtl.cpu_hold_ready = rtl.cpu_ready;
        rtl.eval();
    }

    void step() {
        rtl.av_rvalid = !beats.empty() && return_at <= clock;
        if (rtl.av_rvalid) {
            for (unsigned lane=0; lane<4; ++lane) rtl.av_rdata[lane] = beats.front()[lane];
            beats.pop_front();
        }
        evaluate();
        check(!rtl.mmio_valid, "instruction fetch issued a device access");
        if (rtl.av_read || rtl.av_write) {
            check(rtl.av_address >= 0x3400000, "fetch escaped the DDR window");
            const auto address = (rtl.av_address - 0x3400000) << 4;
            check(address+16 <= ram.size(), "fetch escaped the test RAM");
            check(address < 0xa0000 || address >= 0xc0000, "fetch read a VGA aperture through DDR");
            if (rtl.av_read) {
                check(beats.empty(), "overlapping test DDR transfers");
                check(rtl.av_burst == group_lines && address%group_bytes == 0 && address+group_bytes <= ram.size(),
                      "refill is not one aligned group");
                for (unsigned n=0; n<rtl.av_burst; ++n) {
                    beats.emplace_back();
                    for (unsigned i=0; i<16; ++i)
                        beats.back()[i/4] |= uint32_t(ram[address+16*n+i]) << (8*(i%4));
                }
                return_at = clock+3;
            } else {
                for (unsigned i=0; i<16; ++i)
                    if (rtl.av_be & (1u<<i)) ram[address+i] = uint8_t(rtl.av_wdata[i/4] >> (8*(i%4)));
            }
        }
        rtl.clk = 1;
        rtl.eval();
        ++clock;
    }

    template <typename Predicate> void until(Predicate condition) {
        for (unsigned i=0; i<300; ++i) {
            evaluate();
            if (condition()) return;
            step();
        }
        throw std::runtime_error("registered fetch did not resolve");
    }

    void expect_word(uint32_t word) {
        until([&]{return rtl.fetch_executable && rtl.insn_count>=4 && rtl.insn_bytes[0]==word;});
    }
};

void physical_tags() {
    Fetch m(0x3ffc);
    m.put(0x3ffc,0xa5985ca0);
    m.put(0x4000,0x6401723b);
    m.rtl.fetch_required = 8;
    m.until([&]{return m.rtl.insn_count>=8;});
    check(m.rtl.insn_bytes[0]==0xa5985ca0 && m.rtl.insn_bytes[1]==0x6401723b,
          "wrong cross-page packet before head promotion");
    m.position(0x4000);
    m.evaluate();
    check(m.rtl.fetch_class_ready && m.rtl.fetch_executable && m.rtl.insn_count>=4 &&
          m.rtl.insn_bytes[0]==0x6401723b,"warm ahead page was not promoted without a bubble");
    for (unsigned i=1; i<=3; ++i) {
        m.position(0x4000+i);
        m.evaluate();
        check(m.rtl.fetch_class_ready && m.rtl.fetch_executable,
              "intra-page offset change invalidated a matching translation");
        m.step();
    }
    m.position(0xa0000);
    m.evaluate();
    check(!m.rtl.fetch_class_ready && !m.rtl.fetch_executable && !m.rtl.fetch_mmio,
          "new device page borrowed the old RAM classification");
    m.until([&]{return m.rtl.fetch_class_ready;});
    check(m.rtl.fetch_mmio && !m.rtl.fetch_executable,"mapped VGA became executable");

    m.put(0,0x30510266);
    m.put(0x100000,0x82101255);
    m.position(0x100000);
    m.expect_word(0x82101255);
    m.rtl.a20m = 1;
    m.evaluate();
    check(!m.rtl.fetch_class_ready && !m.rtl.insn_count,"A20 transition reused a registered fetch address");
    m.expect_word(0x30510266);
}

void linear_address_wrap() {
    Fetch m(0xfffffffc);
    m.put(0xffffc,0x44332211); // Top-of-address-space ROM alias.
    m.put(0,0x88776655);
    m.rtl.fetch_required = 8;
    m.until([&]{return m.rtl.insn_count>=8;});
    check(m.rtl.insn_bytes[0]==0x44332211 && m.rtl.insn_bytes[1]==0x88776655,
          "lookahead did not wrap from the last linear page to page zero");
    m.position(0);
    m.evaluate();
    check(m.rtl.fetch_executable && m.rtl.insn_count>=4 && m.rtl.insn_bytes[0]==0x88776655,
          "wrapped ahead page was not promoted without a bubble");
}

void permissions_and_demand() {
    Fetch m(0x10000000);
    m.put(0x4100,0x5027); // PDE for 10000000h
    m.put(0x5000,0x7023); // supervisor-only first page
    m.put(0x5004,0x8027); // user-accessible second page
    m.put(0x7000,0x9040b58a);
    m.put(0x8000,0x904d0597);
    m.put(0x8ffc,0x3012890f);
    m.rtl.paging = 1;
    m.rtl.directory = 4;
    m.rtl.fetch_required = 4;
    m.expect_word(0x9040b58a);

    m.rtl.fetch_user = 1;
    m.evaluate();
    check(!m.rtl.fetch_executable && !m.rtl.insn_count,
          "user execution reused a captured supervisor translation");
    m.until([&]{return m.rtl.fetch_page_fault;});
    check(m.rtl.fault_linear==0x10000000 && m.rtl.fault_code==5 && !m.rtl.fetch_executable,
          "staged supervisor permission fault lost CR2/error-code information");
    m.position(0x10000000, 0x0fff0000);
    m.evaluate();
    check(!m.rtl.fetch_page_fault && !m.rtl.fetch_executable,
          "a same-linear CS:EIP alias inherited an already staged fault");
    m.step();
    m.evaluate();
    check(m.rtl.fetch_page_fault && m.rtl.fault_linear==0x10000000 && m.rtl.fault_code==5,
          "the current translation failed to requalify the new CS:EIP with exact CR2 and error code");
    // Keep EIP at 10000h and move only the code base to a mapped user page.
    m.position(0x10001000, 0x0fff1000);
    m.evaluate();
    check(!m.rtl.fetch_page_fault,"permission fault followed EIP into a different code base");
    m.expect_word(0x904d0597);

    m.position(0x10001ffc);
    m.expect_word(0x3012890f);
    for (unsigned i=0; i<40; ++i) {
        m.step();
        check(!m.rtl.fetch_page_fault && m.rtl.insn_count==4,"undemanded next page fault escaped");
    }
    m.rtl.fetch_required = 5;
    m.until([&]{return m.rtl.fetch_page_fault;});
    check(m.rtl.fault_linear==0x10002000 && m.rtl.fault_code==4,
          "staged missing continuation page fault lost CR2/error-code information");
    // At the same linear address a new CS:EIP can request a shorter packet.
    // The failed continuation page is still known absent, but it no longer
    // qualifies until the new packet actually needs a byte from it.
    m.position(0x10001ffc, 0x10000003);
    m.rtl.fetch_required = 4;
    m.evaluate();
    check(!m.rtl.fetch_page_fault, "new code context inherited an undemanded continuation fault");
    for (unsigned i=0; i<4; ++i) {
        m.step();
        check(!m.rtl.fetch_page_fault && m.rtl.insn_count==4,
              "undemanded continuation fault requalified in the new context");
    }
    m.rtl.fetch_required = 5;
    m.until([&]{return m.rtl.fetch_page_fault;});
    check(m.rtl.fault_linear==0x10002000 && m.rtl.fault_code==4,
          "demanded continuation fault did not requalify with its exact linear address");
    m.position(0x10001000); // another EIP in the same page as the faulting instruction
    m.evaluate();
    check(!m.rtl.fetch_page_fault,"instruction-fetch fault was tagged only by page");
    m.expect_word(0x904d0597);

    // Redirect within an absent page while the original fetch walk is
    // outstanding. The new EIP must own a fresh walk, not its old failure.
    m.rtl.fetch_required = 4;
    m.position(0x10002020);
    m.until([&]{return m.rtl.cpu_inflight;});
    m.position(0x10002024);
    m.until([&]{return !m.rtl.cpu_inflight;});
    m.until([&]{
        check(!m.rtl.fetch_page_fault,"an abandoned walk poisoned the redirected EIP");
        return m.rtl.cpu_inflight;
    });
    m.until([&]{return m.rtl.fetch_page_fault;});
    check(m.rtl.fault_linear==0x10002024 && m.rtl.fault_code==4,
          "the redirected EIP did not get its own page fault");
}
}

int main() {
    try {
        physical_tags();
        linear_address_wrap();
        permissions_and_demand();
        std::cout << "PASS staged P5 fetch pages, MMIO, A20, CPL and CS:EIP-tagged faults\n";
    } catch (const std::exception& error) {
        std::cerr << "FAIL " << error.what() << '\n';
        return 1;
    }
}
