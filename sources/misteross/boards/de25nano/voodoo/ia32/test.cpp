// SPDX-License-Identifier: GPL-3.0-or-later
#include "Vfes_ia32.h"
#include "verilated.h"

#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <fstream>
#include <iterator>
#include <stdexcept>
#include <utility>
#include <vector>

using Word = uint32_t;
using Write = std::pair<Word, Word>;
using Bytes = std::vector<uint8_t>;

static void check(bool ok, const char* message) {
    if (!ok) throw std::runtime_error(message);
}

static void test(const Bytes& code, Word fault, const std::vector<Write>& expected = {},
                 Word flags = 0x202, bool check_replacements = false,
                 unsigned expected_decodes = 0, unsigned abort_division = 0,
                 unsigned loop_budget = 0, bool overlap = false, int expected_pairs = -1,
                 unsigned fault_offset = 0) {
    int pairs = 0;
    constexpr Word entry = 0x10001e;
    std::vector<Word> ram(1u << 23);
    check(!code.empty() && code.size() < 65536, "bad fixture");
    std::copy(code.begin(), code.end(), reinterpret_cast<uint8_t*>(ram.data()) + entry);

    Vfes_ia32 u;
    u.entry = entry;
    u.initial_flags = flags;
    u.initial_control = 0x037f;
    u.initial_status = 0;
    for (unsigned i = 0; i < 8; ++i) u.initial_regs[i] = i == 4 ? 0x180000 : 0;
    u.data_selector = 0x30;
    u.text_lo = entry;
    u.text_hi = entry + code.size();
    u.clock_addr = 0x30004;
    u.clock_value = 1200;
    u.bar_status = 0x1234003f;

    size_t posts = 0;
    unsigned stopped = 0, decodes = 0;
    std::vector<Word> replacements;
    unsigned delay = 0, stall = 0, evictions = 0;
    Word block = 0;
    bool store = false;
    bool retired_on_store = false, blocked_by_store = false;
    unsigned status_reads = 0;
    std::array<Word, 8> payload{};
    Write held{};
    unsigned visits = 0, reset_at = 100001, iteration = 0, previous = 0;
    for (unsigned t = 0; t < 100000; ++t) {
        u.clk = 0;
        u.reset = t < 4 || t == reset_at;
        u.start = t == 5 || t == reset_at + 1;
        if (abort_division) u.initial_regs[1] = t > reset_at ? 7 : 3;
        u.ack = 0;
        u.bar_ready = 0;
        u.bar_done = t % 7 == 0;
        u.stop_after_post = fault == 0 && posts + 1 == expected.size();
        u.eval();
        if (!u.reset && u.retire_pair) {
            check(u.retire, "second slot without first");
            ++pairs;
        }
        if (loop_budget && u.retire && u.pc == entry + 15) {
            if (++iteration > 3) check(t - previous <= loop_budget, "slow cache hit");
            previous = t;
        }
        if (abort_division && u.retire && u.pc == entry + 10 && ++visits == 2)
            reset_at = t + abort_division;
        if (t == reset_at)
            check(u.pc == entry + 12 && !u.retire && !u.request && !u.posted,
                  "reset did not hit an in-flight division");
        if (fault == 0 && posts == expected.size()) {
            check(!u.running && !u.request && !u.posted && !u.retire && !u.fault,
                  "executed beyond final accepted post");
            if (expected_pairs >= 0) check(pairs == expected_pairs, "pair across final post");
            if (++stopped == 32) return;
        }
        decodes += !u.reset && u.fetched;
        if (u.fault) {
            if (overlap) {
                check(retired_on_store && blocked_by_store, "missing write-back overlap or serialization");
                check(status_reads == 1 && evictions == 3, "missing status read or eviction");
            }
            if (abort_division) check(t > reset_at + 1, "did not restart after division");
            if (loop_budget) check(iteration == 64, "missed hot loop");
            if (expected_pairs >= 0) check(pairs == expected_pairs, "unexpected pair count");
            if (expected_decodes)
                check(decodes == expected_decodes, "unexpected decode-cache misses");
            if (u.fault != fault || posts != expected.size())
                std::fprintf(stderr, "pc=%08x fault %u, %zu posts\n", u.pc, u.fault, posts);
            check(u.fault == fault && posts == expected.size(), "wrong trap or missing writes");
            if (fault_offset) check(u.pc == entry + fault_offset, "wrong fault PC");
            if (fault == 8) check(u.debug_regs[4] == 0x17fffc, "retired a faulting segment pop");
            if (check_replacements) {
                check(evictions >= 7, "missed split writeback");
                check(replacements == std::vector<Word>{0xaea0, 0x2aa0, 0x122a0}, "wrong LRU victims");
            }
            return;
        }
        check(!delay || u.request, "dropped memory request");
        if (u.request) {
            if (!delay) {
                block = u.block;
                store = u.store;
                delay = store && overlap ? 195 : 3 + t % 17;
                std::copy_n(&u.payload[0], 8, payload.begin());
            }
            check(u.block == block && u.store == store, "unstable memory request");
            if (store)
                check(std::equal(payload.begin(), payload.end(), &u.payload[0]), "unstable payload");
            if (!--delay) {
                if (store) {
                    ++evictions;
                    Word address = block * 32;
                    if (address == 0xaea0 || address == 0x2aa0 || address == 0x122a0)
                        replacements.push_back(address);
                    std::copy(payload.begin(), payload.end(), ram.begin() + 8 * block);
                } else {
                    std::copy_n(&ram[block * 8], 8, &u.reply[0]);
                }
                u.ack = 1;
                u.eval();
            }
        }
        if (u.request && u.store) {
            check(!u.posted && !u.bar_read, "BAR overtook dirty data");
            retired_on_store |= u.retire && !u.waiting_bus;
            blocked_by_store |= u.waiting_bus;
        }
        if (u.bar_read && u.bar_done) ++status_reads;
        check(!stall || u.posted, "lost BAR write");
        if (u.posted) {
            Write actual{u.bar_addr, u.bar_data};
            if (!stall) {
                held = actual;
                stall = posts % 2 == 0 ? 1 : 4;
            }
            check(held == actual, "unstable BAR write");
            if (!--stall) {
                if (posts == expected.size() || actual != expected[posts])
                    std::fprintf(stderr, "pc=%08x write %zu addr=%06x data=%08x\n",
                                 u.pc, posts, actual.first, actual.second);
                check(posts < expected.size() && actual == expected[posts], "wrong BAR write");
                ++posts;
                u.bar_ready = 1;
                u.eval();
            }
        }
        u.clk = 1;
        u.eval();
    }
    throw std::runtime_error("instruction timeout");
}

// Check both defined flag bits and the full result for each supported IMUL
// forms, including the two signed limits and an aliased source.
static void products() {
    Bytes code;
    std::vector<Write> output;
    auto word = [&](Word x) {
        for (int i = 0; i < 32; i += 8) code.push_back(uint8_t(x >> i));
    };
    for (int32_t a : {INT32_MIN, -65537, -1, 0, 1, 65536, INT32_MAX}) {
        for (int32_t b : {INT32_MIN, -127, -1, 0, 1, 127, 65536, INT32_MAX}) {
            for (int form=0; form<7; ++form) {
                if (form == 2 && (b < -128 || b > 127)) continue;
                code.push_back(0xb8); word(a);
                code.push_back(0xba); word(0);
                if (form == 0) {
                    code.push_back(0xb9); word(b);
                    code.insert(code.end(),{0x0f,0xaf,0xc1});
                } else if (form == 1) {
                    code.insert(code.end(),{0x69,0xc0}); word(b);
                } else if (form == 2) {
                    code.insert(code.end(),{0x6b,0xc0,uint8_t(b)});
                } else if (form == 3) {
                    code.push_back(0xba); word(b);
                    code.insert(code.end(),{0xf7,0xea}); // imul edx
                } else {
                    // Read back the preceding store, including a split operand.
                    Word address = 0x80000 + (form == 5 ? 31 : 0);
                    code.insert(code.end(),{0xc7,0x05}); word(address); word(b);
                    if (form == 4) code.insert(code.end(),{0x0f,0xaf,0x05});
                    if (form == 5) code.insert(code.end(),{0xf7,0x2d});
                    if (form == 6) code.insert(code.end(),{0x69,0x05});
                    word(address);
                    if (form == 6) word(a);
                }
                if (form == 3 || form == 5) {
                    code.insert(code.end(),{0x89,0x15,12,0,0,0xd0}); // high half
                    output.push_back({12, Word(uint64_t(int64_t(a) * b) >> 32)});
                    code.push_back(0xba); word(0);
                }
                code.insert(code.end(),{0x0f,0x90,0xc2, 0x0f,0x92,0xc6,
                                        0xa3,4,0,0,0xd0, 0x89,0x15,8,0,0,0xd0});
                int64_t p = int64_t(a) * b;
                output.push_back({4, Word(p)});
                output.push_back({8, p < INT32_MIN || p > INT32_MAX ? 0x101u : 0u});
            }
        }
    }
    code.insert(code.end(),{0x0f,0x0b});
    test(code, 2, output);
}

// Generate dividends with known quotient and remainder. Exercise all
// leading-zero cases and signs, including negative remainders.
static void divisions() {
    Bytes code;
    std::vector<Write> output;
    auto word = [&](Word x) {
        for (int i = 0; i < 32; i += 8) code.push_back(uint8_t(x >> i));
    };
    auto emit = [&](uint64_t n, Word d, bool sign) {
        code.push_back(0xb8); word(Word(n));
        code.push_back(0xba); word(Word(n >> 32));
        code.push_back(0xb9); word(d);
        code.push_back(0xf7); code.push_back(sign ? 0xf9 : 0xf1);
    };
    auto check_pair = [&](Word q, Word d, Word r, bool sign, bool neg_n, bool neg_d) {
        uint64_t n = uint64_t(q) * d + r;
        emit(neg_n ? -n : n, neg_d ? -d : d, sign);
        code.push_back(0xa3); word(0xd0000004);
        code.push_back(0x89); code.push_back(0x15); word(0xd0000008);
        output.emplace_back(4, neg_n != neg_d ? -q : q);
        output.emplace_back(8, neg_n ? -r : r);
    };
    for (Word q : {0u, 1u, 2u, 3u, 4u, 5u, 6u, 7u, 8u, 0x1ffu, 0x200u, 0x7fffu,
                   0x8000u, 0x1fffffu, 0x200000u, 0x7ffffffu, 0x8000000u,
                   0x7fffffffu, 0x80000000u, 0xffffffffu}) {
        for (Word d : {1u, 3u, 257u, 0x70001234u, 0x80000000u, 0xffffffffu}) {
            check_pair(q, d, d - 1, false, false, false);
            for (int signs = 0; signs < 4; ++signs) {
                bool neg_n = signs & 1, neg_d = signs & 2;
                if (d > 0x7fffffffu + neg_d || q > 0x7fffffffu + (neg_n != neg_d)) continue;
                check_pair(q, d, d / 2, true, neg_n, neg_d);
            }
        }
    }
    code.insert(code.end(), {0x0f, 0x0b});
    test(code, 2, output);
    for (uint64_t n : {0x80000000ull, 0xffffffff7fffffffull, 0x8000000000000000ull}) {
        code.clear();
        emit(n, 1, true);
        test(code, 5);
    }
    code.clear();
    emit(0x300000000ull, 3, false);
    test(code, 5);
}

// Three loop blocks have the same low folded index. A conventional
// two-way set thrashes. Different second indices keep all three resident.
static void decode_conflicts() {
    // At entry 0x10001e, loop starts at 0x100100.
    // XORing a PC with 0x2040 or 0x4081 leaves bit i XOR bit i+7
    // unchanged for 0 <= i < 12. The second probe separates the blocks.
    constexpr Word a = 0x100 - 0x1e, b = 0x2140 - 0x1e, c = 0x4181 - 0x1e;
    Bytes code{0xb9, 64,0,0,0};       // mov ecx,64
    auto jump = [&](Word target) {
        Word delta = target - Word(code.size()) - 4;
        for (int i = 0; i < 32; i += 8) code.push_back(uint8_t(delta >> i));
    };
    code.push_back(0xe9); jump(a);
    code.resize(a); code.insert(code.end(), {0x40,0xe9}); jump(b); // inc eax
    code.resize(b); code.insert(code.end(), {0x01,0xc0,0xe9}); jump(c); // add eax,eax
    code.resize(c); code.insert(code.end(), {0x49,0x0f,0x85}); jump(a); // dec ecx, jnz
    code.insert(code.end(), {0xa3,4,0,0,0xd0, 0x0f,0x0b});
    // 2*(2^64-1) mod 2^32, followed by UD2.
    test(code, 2, {{4,0xfffffffe}}, 0x202, false, 10);
}

// A and B collide in the first way. Exercise each operand encoding.
// Check the stored value at the unencoded address.
static void packed_operands() {
    const Write cases[] = {
        {0, 0xabcdef00}, {0x40004, 0}, {0xffff8010, 0xff01},
        {0xfffffff8, 0xff8000f9}, {0x40008, 0x92345abc},
        {0, 0x7fffff}, {0, 0x800000}, {0, 0xff800000}, {0, 0xff7fffff},
        {0x7ff, 0xfff}, {0x800, 0xfff}, {0xfffff800, 0xfff}, {0xfffff7ff, 0xfff},
        {4, 0x1000}, {0x800000, 0}, {0x7fffff, 0}, {0x1555555, 0xaaaaaaaa}
    };
    constexpr Word a = 0x100 - 0x1e, b = 0x2140 - 0x1e;
    for (auto [displacement, literal] : cases) {
        Bytes code{0xbb,0,0,8,0};       // mov ebx,0x80000
        auto word = [&](Word x) {
            for (int i = 0; i < 32; i += 8) code.push_back(uint8_t(x >> i));
        };
        // Prime the destination so a dropped zero-valued store fails too.
        code.insert(code.end(), {0xc7,0x05}); word(0x80000 + displacement); word(~literal);
        code.push_back(0xe9); word(a - Word(code.size()) - 4);
        code.resize(a); code.push_back(0xe9); word(b - Word(code.size()) - 4);
        code.resize(b); code.insert(code.end(), {0xc7,0x83}); word(displacement); word(literal);
        code.push_back(0xa1); word(0x80000 + displacement);
        code.insert(code.end(), {0xa3,4,0,0,0xd0, 0x0f,0x0b});
        test(code, 2, {{4,literal}});
    }
    // Alternate direction, including a taken prediction when the next
    // iteration must fall through. Count the bodies that actually run.
    test({0xb9,64,0,0,0, 0x40, 0xa8,1, 0x74,1, 0x42, 0x49, 0x75,0xf7,
          0x89,0x15,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,32}});
}

// A and B both require two slots. B evicts only one half of A.
// Each revisit must decode A again instead of using an orphaned slot.
static void split_eviction() {
    for (Word collision : {0x2040u,0x2001u}) {
        constexpr Word a = 0x100 - 0x1e;
        Word b = (0x100 ^ collision) - 0x1e;
        Bytes code{0xbb,0,0,8,0, 0xb9,2,0,0,0, 0xe9};   // ebx=0x80000, ecx=2
        auto word = [&](Word x) {
            for (int i = 0; i < 32; i += 8) code.push_back(uint8_t(x >> i));
        };
        auto store = [&](Word offset, Word x) {
            code.insert(code.end(),{0xc7,0x83}); word(offset); word(x);
        };
        word(a - Word(code.size()) - 4);
        code.resize(a); store(0x40004,0xabcdef01);
        code.push_back(0xa1); word(0xc0004);
        code.insert(code.end(),{0xa3,4,0,0,0xd0, 0x49,0x0f,0x85});
        word(b - Word(code.size()) - 4);
        code.insert(code.end(),{0x0f,0x0b});
        code.resize(b); store(0x4001c,0x76543210);
        code.insert(code.end(),{0xb8,0,0,0,0, 0xa3}); word(0xc0004);
        code.push_back(0xe9); word(a - Word(code.size()) - 4);
        // Three initial instructions, five at A, four at B, the
        // repeated store at A and the terminating trap all miss.
        test(code, 2, {{4,0xabcdef01},{4,0xabcdef01}}, 0x202, false, 14);
    }
}

// Jump through seven sites to occupy banks 0..2 at the three
// alternative indexes of INC EAX. Its second visit must hit bank 3.
static void four_banks() {
    // Addresses relative to the 1 MiB boundary. With shifts 7,13,6,10
    // these jumps fill banks 0,0,1,0,0,1,2. Jumps 0,2,6 collide with INC.
    constexpr Word sites[] = {0x1820,0x2821,0x3801,0x49a7,0x59a7,0x69c7,0x79c7,0x800};
    constexpr Word offset = 0x1e;
    Bytes code{0xb9,4,0,0,0, 0xe9};   // mov ecx,4
    auto jump = [&](Word target) {
        Word displacement = target - (offset + Word(code.size()) + 4);
        for (int i=0; i<32; i+=8) code.push_back(uint8_t(displacement >> i));
    };
    jump(sites[0]);
    code.resize(0x800 - offset);
    code.insert(code.end(),{0x40,0x49,0x0f,0x85});  // paired inc eax + dec ecx, jnz
    jump(sites[0]);
    code.insert(code.end(),{0xa3,4,0,0,0xd0, 0x0f,0x0b});
    for (unsigned i=0; i<7; ++i) {
        code.resize(sites[i] - offset);
        code.push_back(0xe9);
        jump(sites[i+1]);
    }
    test(code, 2, {{4,4}}, 0x202, false, 13, 0, 0, false, 4);
}

// Cover all 256 scale/index/base bytes with each memory displacement
// mode, including no base, no index and an aliased base and index. Set
// up each word using an absolute address and read it back that way
// after an indexed store, so two matching addressing errors cannot hide.
static void sib_matrix() {
    for (unsigned batch = 0; batch < 768; batch += 32) {
        Bytes code;
        std::vector<Write> expected;
        auto put = [&](unsigned x) { code.push_back(uint8_t(x)); };
        auto word = [&](Word x) { for (unsigned i = 0; i < 32; i += 8) put(x >> i); };
        auto init = [&](unsigned reg, Word x) { put(0xb8 | reg); word(x); };
        for (unsigned id = batch; id < batch + 32; ++id) {
            unsigned mod = id >> 8, sib = id & 255, scale = sib >> 6;
            unsigned base = sib & 7, index = (sib >> 3) & 7;
            bool no_base = mod == 0 && base == 5;
            auto value = [&](unsigned reg) { return 0x210000u + 257 * reg + ((id * 17) & 31); };
            Word disp = no_base ? 0x244444 : mod == 0 ? 0 :
                        mod == 1 ? Word(int(sib & 127) - 64) : (sib & 1 ? -0x61234u : 0x34567u);
            Word addr = (no_base ? 0 : value(base)) + disp;
            if (index != 4) addr += value(index) << scale;
            auto operand = [&] {
                put(sib);
                if (no_base || mod == 2) word(disp);
                else if (mod == 1) put(disp);
            };
            std::vector<unsigned> free;
            for (unsigned r : {0,1,2,3,6,7}) if (r != base && r != index) free.push_back(r);
            unsigned dst = free[0], src = free[1], count = free[2];
            auto post = [&](unsigned bar) { put(0x89); put(5 | (dst << 3)); word(0xd0000000u + bar); };
            Word start = 0x5ca10000u + id, data = 0xa7210000u + id * 8;
            init(base, value(base));
            if (index != 4) init(index, value(index));
            put(0xc7); put(5); word(addr); word(start);
            init(src, data);
            init(count, 5);
            auto head = code.size();
            // The first pass decodes. Later passes must reject a stale
            // indexed probe even if it would hit the same cache line.
            if (index != 4) { put(0x40 | index); put(0x48 | index); }
            put(0x8b); put((mod << 6) | (dst << 3) | 4); operand();
            post(4);
            put(0x89); put((mod << 6) | (src << 3) | 4); operand();
            put(0x8b); put(5 | (dst << 3)); word(addr);
            post(8);
            put(0x8b); put((mod << 6) | (dst << 3) | 4); operand();
            post(12);
            put(0x40 | src); put(0x48 | count);
            put(0x75); put(head - code.size() - 1);
            for (unsigned i = 0; i < 5; ++i) {
                expected.emplace_back(4, i ? data + i - 1 : start);
                expected.emplace_back(8, data + i);
                expected.emplace_back(12, data + i);
            }
        }
        code.insert(code.end(), {0x0f,0x0b});
        test(code, 2, expected);
    }
    std::puts("PASS 768 IA-32 SIB encodings, 11520 checked BAR writes");
}

static void issue_pairs() {
    auto run = [](Bytes code, int pairs, std::vector<Write> writes = {}, Word trap = 2) {
        test(code, trap, writes, 0x202, false, 0, 0, 0, false, pairs);
    };
    // The second DEC takes the first ADD's carry and replaces OF and
    // SF. DEC AL leaves the upper bytes untouched, even on overflow.
    run({0xb8,0x80,0x56,0x34,0x12, 0xb9,0xff,0xff,0xff,0xff,
         0x83,0xc1,1, 0xfe,0xc8, 0x72,2, 0x0f,0x0b, 0x70,2, 0x0f,0x0b,
         0x79,2, 0x0f,0x0b, 0xa3,4,0,0,0xd0, 0x0f,0x0b}, 1, {{4,0x1234567f}});
    // Slot two sees old EAX. Carry and zero now belong to SUB.
    run({0xb8,3,0,0,0, 0xb9,2,0,0,0, 0x01,0xc2, 0x2b,0xc8,
         0x72,2, 0x0f,0x0b, 0x89,0x0d,4,0,0,0xd0, 0x89,0x15,8,0,0,0xd0,
         0x0f,0x0b}, 1, {{4,0xffffffff},{8,3}});
    // Signed first literal, independent immediate add and register XOR.
    run({0x83,0xc0,0xfe, 0x83,0xc1,3, 0x42, 0x31,0xc1,
         0x89,0x0d,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,0xfffffffd}});
    // RAW, WAW and alias of a byte load prohibit pairing.
    run({0x40,0x01,0xc2, 0x90,0x41,0x49, 0x90,0x8a,0x24,0x24,0x01,0xc2,
         0x0f,0x0b}, 0);
    run({0x8b,0x14,0x24,0x01,0xc1,0x0f,0x0b}, 1);
    run({0xbb,0,0,0,4,0x8b,0x13,0x01,0xc1}, 0, {}, 3);
    // Warm adjacent dwords, in both orders, with and without SIB.
    run({0xc7,0x04,0x24,5,0,0,0, 0xc7,0x44,0x24,4,7,0,0,0,
         0x8b,0x04,0x24,0x8b,0x54,0x24,4, 0x8b,0x4c,0x24,4,0x8b,0x1c,0x24,
         0xa3,4,0,0,0xd0, 0x89,0x15,8,0,0,0xd0, 0x89,0x0d,12,0,0,0xd0,
         0x89,0x1d,16,0,0,0xd0, 0x0f,0x0b}, 2, {{4,5},{8,7},{12,7},{16,5}});
    run({0xbb,0,0,8,0, 0xc7,0x03,9,0,0,0, 0x8b,0x43,4, 0x8b,0x13,
         0x89,0x15,4,0,0,0xd0, 0x0f,0x0b}, 1, {{4,9}});
    // Loading the base itself changes the second address. Loading
    // the same destination twice must keep the younger value.
    run({0xbb,0,0,8,0, 0xc7,0x03,0,0,8,0, 0xc7,0x43,4,7,0,0,0,
         0x8b,0x1b,0x8b,0x53,4, 0x90, 0x8b,0x03,0x8b,0x43,4,
         0xa3,4,0,0,0xd0, 0x89,0x15,8,0,0,0xd0, 0x0f,0x0b}, 0, {{4,7},{8,7}});
    // A cold first read, an unaligned operand or a boundary must
    // restart at the second instruction with the first result visible.
    run({0xbb,0,0,8,0, 0x8b,0x03,0x8b,0x53,4,
         0x8b,0x43,1,0x8b,0x53,5, 0x8b,0x43,28,0x8b,0x53,32, 0x0f,0x0b}, 0);
    test({0xbb,0xfc,0xff,0xff,1, 0x8b,0x03,0x8b,0x53,4}, 3,
         {}, 0x202, false, 0, 0, 0, false, 0, 7);
    run({0xbb,0,0,3,0, 0x8b,0x03,0x8b,0x53,4,
         0x89,0x15,4,0,0,0xd0, 0x0f,0x0b}, 0, {{4,1200}});
    // A cold load and the split load both use the checked return.
    // CMP reads the loaded value on either side and preserves it.
    run({0xbb,0,0,8,0, 0xb9,5,0,0,0, 0x8b,0x03, 0x01,0xc8,
         0x89,0x43,30, 0x8b,0x53,30, 0x2b,0xd1, 0x74,2, 0x0f,0x0b,
         0x8b,0x13, 0x39,0xd1, 0x77,2, 0x0f,0x0b,
         0x8b,0x13, 0x3b,0xd1, 0x72,2, 0x0f,0x0b,
         0x8b,0x53,30, 0x85,0xd2, 0x75,2, 0x0f,0x0b,
         0x89,0x15,4,0,0,0xd0, 0x0f,0x0b}, 5, {{4,5}});
    run({0xb8,0,0,0,4, 0x8b,0x08, 0x03,0xc8}, 0, {}, 3);
    // Both operands depend on the load, or the second op is incomplete.
    run({0x8b,0x04,0x24, 0x01,0xc0, 0x8b,0x04,0x24, 0x39}, 0);
    // Store uses the old pointer, then the load uses the new one.
    // ADD -2 restores EBX and sets carry. INC must preserve carry.
    run({0xbb,0,0,8,0, 0xb8,7,0,0,0, 0x66,0x89,0x03, 0x83,0xc3,2,
         0x8b,0x53,0xfe, 0x83,0xc3,0xfe, 0x8a,0x03, 0x43,
         0x72,2, 0x0f,0x0b, 0x89,0x15,4,0,0,0xd0, 0x89,0x1d,8,0,0,0xd0, 0x0f,0x0b},
        3, {{4,7},{8,0x80001}});
    // A load into AH or EAX conflicts with an EAX update.
    run({0x8a,0x24,0x24, 0x40, 0x8b,0x04,0x24, 0x83,0xc0,2,
         0xa3,4,0,0,0xd0, 0x0f,0x0b}, 0, {{4,2}});
    // Overflow, negative sign and low-byte parity on the second slot.
    run({0xb9,0xff,0xff,0xff,0x7f, 0x8b,0x04,0x24, 0x41,
         0x70,2, 0x0f,0x0b, 0x78,2, 0x0f,0x0b, 0x7a,2, 0x0f,0x0b, 0x0f,0x0b}, 1);
    run({0xb8,0,0,0,4, 0x8b,0x08, 0x40}, 0, {}, 3);
    run({0x8b,0x04,0x24, 0x83,0xc3}, 0);
    run({0xbb,4,0,0,0xd0, 0x89,0x03, 0x43}, 0, {{4,0}}, 0);
    // Two copies with independent sources, then a short taken branch
    // over a trap and a not-taken TEST. Use the committed flags again.
    run({0xb8,7,0,0,0, 0xbb,9,0,0,0, 0x90, 0x89,0xc1, 0x8b,0xd3,
         0x83,0xf9,7, 0x74,2, 0x0f,0x0b, 0x85,0xd2, 0x74,6,
         0x89,0x15,4,0,0,0xd0, 0x89,0x0d,8,0,0,0xd0, 0x0f,0x0b},
        3, {{4,9},{8,7}});
    // RAW, WAW and WAR. The last write must see the forwarded value.
    run({0xb8,5,0,0,0, 0x89,0xc3, 0x90, 0x89,0xd9, 0x89,0xc1,
         0x90, 0x89,0xda, 0x89,0xcb, 0x89,0x15,4,0,0,0xd0, 0x0f,0x0b}, 0, {{4,5}});
    // Load miss and register move retire together. The second destination
    // immediately supplies the base of a store. A fault retires neither.
    run({0xbb,4,0,0,0xd0, 0x8b,0x04,0x24, 0x89,0xda, 0x89,0x02, 0x0f,0x0b}, 1, {{4,0}});
    run({0xb8,0,0,0,4, 0x8b,0x08, 0x89,0xda}, 0, {}, 3);
    // CL from a second-slot move controls a shift immediately.
    // The following fixed and literal shifts must ignore CL.
    run({0xbb,3,0,0,0, 0xb8,5,0,0,0, 0x89,0xd9, 0xd3,0xe0,
         0xd1,0xe8, 0xc1,0xe0,2, 0xa3,4,0,0,0xd0, 0x0f,0x0b}, 1, {{4,80}});
    // A negative displacement to memory, then CMP and an unsigned
    // branch. Follow a faulting load with a potential branch as well.
    run({0x83,0x7c,0x24,0xfc,1, 0x72,2, 0x0f,0x0b, 0xa3,4,0,0,0xd0, 0x0f,0x0b},
        0, {{4,0}});
    run({0xb8,0,0,0,4, 0x83,0x38,1, 0x72,2}, 0, {}, 3);
    // A truncated branch at the end of text cannot be paired.
    run({0x85,0xc0,0x74}, 0);
    // Warm loop includes a taken prediction and the exit redirect.
    run({0x40,0x83,0xf8,8,0x75,0xfa, 0xa3,4,0,0,0xd0, 0x0f,0x0b}, 8, {{4,8}});
}

static void early_lookup() {
    // One issue for the store, two for IMUL and six for the comparisons,
    // conditional jumps and loop. Check the last byte in a cache line.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,0x34,0x12,0,0,
          0x89,0x43,28, 0x6b,0x53,28,3, 0x3a,0x63,29, 0x75,15,
          0xf6,0x43,31,0xff, 0x75,9, 0x49,0x75,0xeb,
          0x89,0x15,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,0x369c}}, 0x202, false, 0, 0, 9);
    // CMP [ebx],ah must subtract in memory-first order. 0x80 - 1
    // produces 0x7f with overflow and without carry.
    test({0xbb,0,0,8,0, 0xb8,0x80,1,0,0, 0x88,0x03, 0x38,0x23,
          0x71,7, 0x72,5, 0xa3,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,0x180}});
    test({0xf7,0x2d,0xfe,0xff,0xff,1}, 3); // split beyond RAM
    test({0x66,0xf7,0xe8}, 2);             // no 16-bit wide product
    test({0xf6,0xe8}, 2);                  // no 8-bit wide product
    // Forward the last dword of a just-written line into arithmetic
    // and a folded CMP/JNE. Six issue cycles including the loop branch.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,4,0,0,0,
          0x89,0x43,28, 0x03,0x43,28, 0x2b,0x43,28, 0x39,0x43,28,
          0x75,8, 0x49,0x75,0xef, 0xa3,4,0,0,0xd0, 0x0f,0x0b},
         2, {{4,4}}, 0x202, false, 0, 0, 6);
    // A hot MOV and dependent ADD consume one slot after the store.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,4,0,0,0,
          0x89,0x43,12, 0x8b,0x53,12, 0x03,0xd0, 0x49,0x75,0xf5,
          0x89,0x15,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,8}}, 0x202, false, 0, 0, 4);
    // All four byte lanes share a line. AH must select the high byte
    // of EAX, not ESP. Back-to-back narrow hits forward the merged line.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,0x34,0x12,0,0,
          0x88,0x63,1, 0x66,0x89,0x43,2, 0x88,0x03, 0x8b,0x13, 0x49,0x75,0xf2,
          0x89,0x15,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,0x12341234}}, 0x202, false, 0, 0, 6);
    // CALL, INC, RET, DEC and JNZ sustain one slot per clock.
    // The following DEC must see the correct return destination.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,0,0,0,0,
          0xe8,10,0,0,0, 0x49,0x75,0xf8, 0xa3,4,0,0,0xd0, 0x0f,0x0b,
          0x40,0xc3}, 2, {{4,64}}, 0x202, false, 0, 0, 5);
    // Forward a just-stored pointer through MOV EDX,[EBX] to [EDX].
    // The address alternates between two lanes. XOR and DEC pair.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,4,0,8,0,
          0x89,0x03, 0x8b,0x13, 0x8b,0x32, 0x83,0xf0,4, 0x49,0x75,0xf4,
          0x89,0x35,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,0x80000}}, 0x202, false, 0, 0, 5);
    // PUSH changes ESP before an explicit stack-relative read.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,7,0,0,0,
          0x50, 0x8b,0x14,0x24, 0x5e, 0x49,0x75,0xf8,
          0x89,0x15,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,7}}, 0x202, false, 0, 0, 5);
    // The aligned lane contains a warm RAM pointer. The actual
    // unaligned load supplies an out-of-range address. Trap on use.
    test({0xbb,0,0,8,0, 0xc7,0x03,0,0,8,0, 0xc6,0x43,4,2,
          0x8b,0x53,1, 0x8b,0x02}, 3, {}, 0x202, false, 0, 0, 0, false, 0, 18);
    // Each MOVSD reads the previous store. A zero-count REP must
    // leave ESI unchanged before the final overlapping copy.
    test({0xbe,0,0,8,0, 0xbf,4,0,8,0, 0xc7,0x06,7,0,0,0,
          0xa5,0xa5,0xf3,0xa5,0xa5, 0xa1,12,0,8,0,
          0xa3,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,7}});
    // A repeated copy must read its own preceding write, even
    // with an overlapping source and destination on the same line.
    test({0xbe,0,0,8,0, 0xbf,4,0,8,0, 0xc7,0x06,9,0,0,0,
          0xb9,3,0,0,0, 0xf3,0xa5, 0xa1,12,0,8,0,
          0xa3,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,9}});
    // Use DL immediately as a word index. Alternate the table
    // address while leaving the upper 24 bits of EDX clear.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,2,0,0xaa,0x55,
          0x89,0x03, 0x8a,0x13, 0x0f,0xb7,0x34,0x55,2,0,8,0,
          0x83,0xf0,2, 0x49,0x75,0xee, 0x89,0x35,4,0,0,0xd0, 0x0f,0x0b},
         2, {{4,0x55aa}}, 0x202, false, 0, 0, 5);
    // A low-byte load preserves the upper bytes. The table address
    // suggested by DL alone is warm but the full index faults.
    test({0xbb,0,0,8,0, 0xba,0,0,0,1, 0x8a,0x13,
          0x8b,0x04,0x55,0,0,8,0}, 3, {}, 0x202, false, 0, 0, 0, false, 0, 12);
    // SUB supplies the next base before the load, then the paired
    // ADD restores EBX. Each iteration must read the stored word.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,7,0,0,0,
          0x89,0x03, 0x83,0xeb,4, 0x8b,0x53,4, 0x83,0xc3,4, 0x49,0x75,0xf2,
          0x89,0x15,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,7}}, 0x202, false, 0, 0, 5);
    // The same updated register supplies both SIB terms. EDX is
    // 0x40000 after the addition, so [EDX+EDX] reads 0x80000.
    test({0xba,0xff,0xff,3,0, 0xc7,0x05,0,0,8,0,9,0,0,0,
          0x83,0xc2,1, 0x8b,0x04,0x12, 0xa3,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,9}});
    // INC gives the return predictor a cycle to record the CALL.
    // RET drops one argument. The very next POP must read the saved
    // EAX, skipping both the return PC and the argument. Eight slots.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,7,0,0,0,
          0x50,0x53,0xe8,12,0,0,0, 0x5e,0x49,0x75,0xf5,
          0x89,0x35,4,0,0,0xd0, 0x0f,0x0b, 0x40,0xc2,4,0},
         2, {{4,70}}, 0x202, false, 0, 0, 8);
    // An empty callee probes the return stack on the CALL itself.
    // Recovery must discard the wrong path and its operand preview.
    test({0xb8,7,0,0,0, 0x50,0x53,0xe8,8,0,0,0, 0x58,
          0xa3,4,0,0,0xd0, 0x0f,0x0b, 0xc2,4,0}, 2, {{4,7}});
    // Caller cleanup in the second slot of MOV EDX,EAX / ADD ESP,4.
    test({0xb8,7,0,0,0, 0x50,0x53, 0x89,0xc2, 0x83,0xc4,4, 0x58,
          0xa3,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,7}});
    // Sign extension supplies a negative index into the preceding lane.
    test({0xbb,4,0,8,0, 0xc7,0x43,0xfc,9,0,0,0, 0xc6,0x03,0xff,
          0x0f,0xbe,0x13, 0x8b,0x04,0x93, 0xa3,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,9}});
    // Toggle EBX after storing each Fibonacci number. The preview
    // sees the old base. ADD must use the other lane on the checked
    // read, costing one lookup cycle and no extra execute cycle.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,1,0,0,0,
          0x89,0x03, 0x83,0xf3,4, 0x03,0x03, 0x49,0x75,0xf6,
          0xa3,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,0x297a859d}}, 0x202, false, 0, 0, 6);
    // Replace the return PC on the stack. A stale prediction to UD2
    // must lose to the loaded address, including its high bits.
    test({0xe8,2,0,0,0, 0x0f,0x0b, 0xc7,0x04,0x24,0x2d,0,0x10,0, 0xc3,
          0xb8,7,0,0,0, 0xa3,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,7}});
    test({0xe8,2,0,0,0, 0x0f,0x0b, 0xc7,0x04,0x24,0x23,0,0x10,2, 0xc3}, 1);

    // The address is available early. INC supplies fresh data for the
    // store, followed immediately by a read from the same word.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,4,0,0,0,
          0x40, 0x89,0x43,12, 0x8b,0x53,12, 0x49,0x75,0xf6,
          0x89,0x15,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,68}}, 0x202, false, 0, 0, 5);
    // Scale ESI by each legal factor. An indexed store followed by a
    // load from the same word must sustain the five-instruction loop.
    for (unsigned scale=0; scale<4; ++scale) {
        const auto sib = uint8_t(0x33 | (scale << 6));  // [ebx+esi*(1<<scale)]
        test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xbe,4,0,0,0,
              0x40, 0x89,0x04,sib, 0x8b,0x14,sib, 0x49,0x75,0xf6,
              0x89,0x15,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,64}}, 0x202, false, 0, 0, 5);
    }
    // A scaled index without a base uses the full displacement. Change
    // just the low byte of the index before reading the other word.
    test({0xbb,2,0,0,0, 0xb9,64,0,0,0, 0xb8,4,0,0,0,
          0x40, 0x89,0x04,0xdd,0,0,8,0, 0x8b,0x14,0xdd,0,0,8,0,
          0x49,0x75,0xee, 0xb3,3, 0x8b,0x34,0xdd,0,0,8,0,
          0x89,0x15,4,0,0,0xd0, 0x89,0x35,8,0,0,0xd0, 0x0f,0x0b},
         2, {{4,68},{8,0}}, 0x202, false, 0, 0, 5);
    // The preview has room for only two terms. Warm three words on
    // the same line. A signed displacement must select the first or
    // last word and must never forward the centre word by mistake.
    test({0xbb,0,0,8,0, 0xbe,2,0,0,0, 0xb9,8,0,0,0, 0xb8,0xd4,0,0,0,
          0xc7,0x43,4,0xa1,0,0,0, 0xc7,0x43,8,0xb2,0,0,0,
          0x8b,0x54,0xb3,0xfc, 0x89,0x44,0xb3,4, 0x8b,0x7b,8, 0x8b,0x6b,12,
          0x49,0x75,0xef, 0x89,0x15,4,0,0,0xd0, 0x89,0x3d,8,0,0,0xd0,
          0x89,0x2d,12,0,0,0xd0, 0x0f,0x0b}, 2, {{4,0xa1},{8,0xb2},{12,0xd4}});
    // A scaled index can wrap in 32 bits and still address valid RAM.
    test({0xbb,0,0,8,0, 0xbe,2,0,0,0x80, 0xc7,0x43,8,0xac,0,0,0,
          0x8b,0x04,0xb3, 0xa3,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,0xac}});
    // Protect the timer on an indexed read and write, even on a hit.
    test({0xbb,0,0,3,0, 0xbe,1,0,0,0, 0x8b,0x03, 0x8b,0x04,0xb3,
          0xa3,4,0,0,0xd0, 0x89,0x04,0xb3, 0x0f,0x0b}, 3, {{4,1200}});
    // Warm both adjacent words. Reject a changed index on a load and
    // on a store, even with both addresses in the same line. A scaled
    // index addresses the other word in the same cache line.
    test({0xbb,0,0,8,0, 0xb9,8,0,0,0, 0xbe,0,0,0,0,
          0xc7,0x43,4,0xa1,0,0,0, 0xc7,0x43,8,0xb2,0,0,0,
          0x83,0xc6,8, 0x8b,0x14,0x33, 0x83,0xee,4, 0x89,0x0c,0x33,
          0x8b,0x3c,0x73, 0x8b,0x04,0x33, 0x31,0xf6, 0x49,0x75,0xdb,
          0x89,0x15,4,0,0,0xd0, 0x89,0x3d,8,0,0,0xd0,
          0xa3,12,0,0,0xd0, 0x0f,0x0b}, 2, {{4,0xb2},{8,0xb2},{12,1}});
    // All seven instructions fit in the decode cache. After warm-up,
    // a same-line read after a store must forward the updated word.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,4,3,2,1,   // ebx, ecx, eax
          0x89,0x03, 0x8b,0x13, 0x8b,0x33, 0x8b,0x7b,4,
          0x40, 0x49, 0x75,0xf3,                        // paired inc eax + dec ecx, jnz
          0x89,0x15,4,0,0,0xd0, 0x89,0x35,8,0,0,0xd0,
          0x89,0x3d,12,0,0,0xd0, 0x0f,0x0b},
         2, {{4,0x01020343},{8,0x01020343},{12,0}}, 0x202, false, 0, 0, 7);
    // Four consecutive stack writes and reads including an ESP
    // source. The loop stays in one cache line and warms on the first pass.
    test({0xb9,64,0,0,0, 0xb8,4,3,2,1, 0xbb,12,11,10,9,
          0x54,0x53,0x50,0x6a,0xf0, 0x5a,0x5f,0x5e,0x5d,
          0x40,0x49,0x75,0xf3,
          0x89,0x15,4,0,0,0xd0, 0x89,0x3d,8,0,0,0xd0,
          0x89,0x35,12,0,0,0xd0, 0x89,0x2d,16,0,0,0xd0, 0x0f,0x0b},
         2, {{4,0xfffffff0},{8,0x01020343},{12,0x090a0b0c},{16,0x180000}},
         0x202, false, 0, 0, 12);
    // POP ESP changes the address for the next PUSH. A hit on the
    // predicted stack line must be rejected when it differs.
    test({0x68,0x00,0x00,0x08,0x00, 0x5c,0x6a,0x35,0x5b,
          0x89,0x1d,4,0,0,0xd0, 0x89,0x25,8,0,0,0xd0,0x0f,0x0b},
         2, {{4,0x35},{8,0x80000}});
    // Warm both neighbouring words and the line containing the timer.
    // Change the base and source registers in the preceding instruction,
    // then change only AH. Every dependency must see architectural state.
    test({0xbb,0,0,8,0, 0xb9,16,0,0,0,
          0xc7,3,4,3,2,1, 0xc7,0x43,4,8,7,6,5,
          0x83,0xc3,4, 0x8b,0x03, 0x83,0xeb,4,
          0xb4,0xa5, 0x89,0x43,8, 0x49, 0x75,0xe3,
          0xa1,8,0,8,0, 0xa3,4,0,0,0xd0,
          0xa1,0,0,3,0, 0xa1,4,0,3,0, 0xa3,8,0,0,0xd0,
          0x0f,0x0b}, 2, {{4,0x0506a508},{8,1200}});
    // An aligned dword at the end of RAM must survive repeated stores.
    test({0xbb,0xe0,0xff,0xff,1, 0xb9,8,0,0,0,
          0x89,0x4b,28, 0x49, 0x75,0xfa,
          0x8b,0x43,28, 0xa3,4,0,0,0xd0, 0x0f,0x0b}, 2, {{4,1}});
    // A cached RAM alias cannot turn a BAR access into a memory hit.
    test({0xb9,5,0,0,0, 0xb8,12,34,56,78, 0x8b,0x15,4,0,0,0,
          0xa3,4,0,0,0xd0, 0x49, 0x75,0xf8, 0x0f,0x0b},
         2, std::vector<Write>(5, {4,0x4e38220c}));
}

// FLD/FILD use the same conversion as memory-source x87 arithmetic.
// Exercise every leading position in a subnormal and both integer signs.
static void floating_loads() {
    Bytes code;
    std::vector<Write> output;
    auto word = [&](Word x) {
        for (int i=0; i<32; i+=8) code.push_back(uint8_t(x >> i));
    };
    auto convert = [&](uint8_t opcode, uint64_t raw, uint64_t result) {
        code.insert(code.end(),{0xc7,0x05}); word(0x80000); word(Word(raw));
        code.insert(code.end(),{0xc7,0x05}); word(0x80004); word(Word(raw >> 32));
        code.insert(code.end(),{opcode,0x05}); word(0x80000);
        code.insert(code.end(),{0xdd,0x1d}); word(0x80008);  // fstp qword
        for (int k=0; k<2; k++) {
            code.push_back(0xa1); word(0x80008 + 4*k);
            code.push_back(0xa3); word(0xd0000004 + 4*k);
            output.emplace_back(4 + 4*k, Word(result >> (32*k)));
        }
    };
    auto bits = [](double x) {
        uint64_t u;
        std::memcpy(&u,&x,sizeof(u));
        return u;
    };
    for (unsigned sign=0; sign<2; ++sign) {
        const uint64_t top = uint64_t(sign) << 63;
        convert(0xdd,top,top);
        for (int n=0; n<=52; ++n) {
            uint64_t x = top | (uint64_t(1) << n) | 1;
            convert(0xdd,x,x);
        }
        for (int n=0; n<=23; ++n) {
            Word x = (sign << 31) | (1u << n);
            float f;
            std::memcpy(&f,&x,sizeof(f));
            convert(0xd9,x,bits(f));
        }
        for (int n=0; n<31; ++n) {
            int32_t x = sign ? -(1 << n) : (1 << n);
            convert(0xdb,Word(x),bits(x));
            if (n<15) convert(0xdf,Word(x) & 0xffff,bits(x));
        }
    }
    convert(0xdf,0x8000,bits(-32768.0));
    convert(0xdb,0x80000000,bits(-2147483648.0));
    code.insert(code.end(),{0x0f,0x0b});
    test(code,2,output);
}

// Exercise every normal exponent on both paths. The offset sweep
// includes split lines. The aligned pass rotates across all eight words.
static void real_operands() {
    // A store forwards its classification and bits to FLD. Each of
    // these six instructions must issue in one clock once warm.
    test({0xbb,0,0,8,0, 0xb9,64,0,0,0, 0xb8,0,0,0x80,0x3f,
          0x89,0x03, 0xd9,0x03, 0xdd,0xd8, 0x40, 0x49, 0x75,0xf6,
          0xd9,0x03, 0xd9,0x1d,4,0,0,0xd0, 0x0f,0x0b},
         2, {{4,0x3f80003f}}, 0x202, false, 0, 0, 6);
    // Change only part of the exponent, in both directions. The low
    // bit remains set when the normal number becomes subnormal again.
    test({0xbb,0,0,8,0, 0xc7,0x03,1,0,0,0, 0xc6,0x43,3,0x40,
          0xd9,0x03, 0xd9,0x1d,4,0,0,0xd0, 0x66,0xc7,0x43,2,0,0,
          0xd9,0x03, 0xd9,0x1d,8,0,0,0xd0, 0x0f,0x0b},
         2, {{4,0x40000001},{8,1}});

    for (bool aligned : {false,true}) for (Word sign : {0u, 0x80000000u}) {
        Bytes code;
        std::vector<Write> output;
        auto word = [&](Word x) {
            for (int i=0; i<32; i+=8) code.push_back(uint8_t(x >> i));
        };
        for (Word e=0; e<256; ++e) {
            Word x = sign | (e<<23) | (e != 255 ? ((e*0x234567u) & 0x7fffff) : 0);
            Word addr = 0x80000 + ((aligned ? 4*e : e) & 31);
            code.insert(code.end(),{0xc7,0x05}); word(addr); word(x);
            code.insert(code.end(),{0xd9,0x05}); word(addr);  // fld
            if (e > 0 && e != 255) {
                code.insert(code.end(),{0xd8,0x05}); word(addr);  // fadd
                code.insert(code.end(),{0xd8,0x25}); word(addr);  // fsub
            }
            code.insert(code.end(),{0xd9,0x1d}); word(0xd0000004);
            output.emplace_back(4,x);
        }
        code.insert(code.end(),{0x0f,0x0b});
        test(code,2,output);
    }
}

// Single-precision stores to a cold line, the same word and the
// posted BAR. Vary alignment, including a split across two lines.
// The BAR model holds every other request for four cycles.
static void floating_stores() {
    Bytes code;
    std::vector<Write> output;
    auto word = [&](Word x) {
        for (int i=0; i<32; i+=8) code.push_back(uint8_t(x >> i));
    };
    for (Word i=0; i<64; ++i) {
        Word x = ((i & 1) << 31) | (i < 32 ? 1u << (i % 23) : 0x3f800000u + 17*i);
        const Word dst = 0x88000 + i*64 + i%32;
        code.insert(code.end(),{0xc7,5}); word(0x80000); word(x);
        code.insert(code.end(),{0xd9,5}); word(0x80000);
        for (int hit=0; hit<2; ++hit) {
            if (hit) code.insert(code.end(),{0xd9,0xe0}); // fchs
            code.insert(code.end(),{0xd9,0x15}); word(dst); // fst
            code.push_back(0xa1); word(dst);
            code.push_back(0xa3); word(0xd0000004);
            output.emplace_back(4,x ^ (Word(hit) << 31));
        }
        code.insert(code.end(),{0xd9,0x1d}); word(0xd0000008); // fstp
        output.emplace_back(8,x ^ 0x80000000u);
    }
    // Round doubles just below 2.0 and the smallest normal single.
    // The subnormal spacing below the latter is twice the spacing
    // obtained by extrapolating a normalized significand.
    for (Word rc=0; rc<4; ++rc) {
        code.insert(code.end(),{0xc7,5}); word(0x80008); word(0x37f | (rc << 10));
        code.insert(code.end(),{0xd9,0x2d}); word(0x80008); // fldcw
        for (Word sign=0; sign<2; ++sign) {
            for (bool tiny : {false,true}) {
                uint64_t edge = uint64_t(tiny ? 897 : 1024) << 52;
                Word half = 1u << (tiny ? 29 : 28);
                for (Word delta : {1u, half-1, half, half+1, 2*half}) {
                    uint64_t raw = (uint64_t(sign) << 63) | (edge - delta);
                    code.insert(code.end(),{0xc7,5}); word(0x80000); word(Word(raw));
                    code.insert(code.end(),{0xc7,5}); word(0x80004); word(Word(raw >> 32));
                    code.insert(code.end(),{0xdd,5}); word(0x80000); // fld qword
                    code.insert(code.end(),{0xd9,0x1d}); word(0xd0000004); // fstp dword
                    bool up = rc == 0 ? delta <= half : rc == (sign ? 1u : 2u) && delta < 2*half;
                    Word limit = tiny ? 0x00800000u : 0x40000000u;
                    output.emplace_back(4, (sign << 31) | (limit - !up));
                }
            }
        }
    }
    code.insert(code.end(),{0x0f,0x0b});
    test(code,2,output);
    // FLD dword followed by an invalid FSTP. No BAR writes may escape.
    test({0xd9,5,0,0,8,0, 0xd9,0x1d,4,0,3,0},3);
    test({0xd9,5,0,0,8,0, 0xd9,0x1d,5,0,0,0xd0},4);
}

// Five lines in the same folded set. A, B and C become dirty
// victims. Check a status read and a post during long write-backs,
// then reload A from memory as soon as the last dirty line drains.
static void buffered_eviction() {
    Bytes code;
    auto word = [&](Word x) {
        for (int i = 0; i < 32; i += 8) code.push_back(uint8_t(x >> i));
    };
    auto write = [&](Word address, Word x) {
        code.insert(code.end(),{0xc7,5}); word(address); word(x);
    };
    write(0x2aa0,0x11223344);
    write(0xaea0,0x55667788);
    write(0x122a0,0x99aabbcc);
    code.push_back(0xa1); word(0xd0000000);
    code.push_back(0xa3); word(0xd0000004);
    code.push_back(0xa1); word(0x1a6a0);
    code.push_back(0xa3); word(0xd0000008);
    code.push_back(0xa1); word(0x23aa0);
    code.push_back(0xa1); word(0x2aa0);
    code.push_back(0xa3); word(0xd000000c);
    code.insert(code.end(),{0x0f,0x0b});
    test(code, 2, {{4,0x1234003f},{8,0},{12,0x11223344}}, 0x202, false, 0, 0, 0, true);
}

// Eight pairs of adjacent lines compete for the same two L1 sets.
// Interleave narrow and split stores with loads of evicted lines.
// Keep byte-level expectations independent of the cache and bus model.
static void conflicting_lines() {
    Bytes code;
    std::array<std::array<uint8_t,64>,8> data{};
    std::vector<Write> expected;
    auto emit = [&](Word value, unsigned bytes) {
        for (unsigned j = 0; j < bytes; ++j) code.push_back(uint8_t(value >> (j * 8)));
    };
    auto address = [](unsigned tag, unsigned byte) {
        return 32 * ((tag << 10) | (0x155 ^ (tag << 5))) + byte;
    };
    auto read = [&](unsigned tag, unsigned offset) {
        Word value = 0;
        for (unsigned j = 0; j < 4; ++j) value |= Word(data[tag][offset+j]) << (j*8);
        code.push_back(0xa1); emit(address(tag,offset),4);
        code.push_back(0xa3); emit(0xd0000004,4);
        expected.emplace_back(4,value);
    };

    for (unsigned i = 0; i < 384; ++i) {
        unsigned tag = (i * 3 + i / 8) % 8;
        unsigned offset = i % 2 ? 29 + (i / 2) % 3 : (i * 7 + i / 16) % 61;
        unsigned bytes = 1u << ((i / 3) % 3);
        Word value = (i+1) * 0x37a4795bu;
        if (bytes == 2) code.push_back(0x66);
        code.push_back(bytes == 1 ? 0xc6 : 0xc7);
        code.push_back(5); emit(address(tag,offset),4); emit(value,bytes);
        for (unsigned j = 0; j < bytes; ++j) data[tag][offset+j] = uint8_t(value >> (j*8));
        if (i % 4 == 1) read(tag,offset);
        if (i % 4 == 3) read((tag+3)%8,29 + (i / 4) % 3);
    }
    for (unsigned tag = 0; tag < 8; ++tag)
        for (unsigned byte = 0; byte < 64; byte += 4) read(tag,byte);
    code.insert(code.end(),{0x0f,0x0b});
    test(code, 2, expected);
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    check(argc == 2, "missing test program");
    std::ifstream file(argv[1], std::ios::binary);
    test(Bytes(std::istreambuf_iterator<char>(file), {}), 2, {
        {4, 0xffffff81}, {8, 0xbadc81fe}, {12, Word(-51)}, {16, Word(-3)},
        {20, 0xbadc81fe}, {24, 0x40023}, {28, 0x1234003f}, {32, 1200},
        {36, 0x3fa11111}, {40, 0x3d088889}, {44, 1}, {48, 0x316},
        {52, 0x10140}, {56, 0x13572468}, {60, 0x22113742}, {64, 0x5ab3dc71},
        {68, 0x40c00000}, {72, 0x40400000}, {76, 2}, {80, 0xabcdef78}, {84, 3},
        {88, 0}, {92, 0x30}, {96, 0x180000}, {100, 0x101}, {104, 0x76540000},
        {108, 1}, {112, 0x100}, {116, 0x8000ef78}, {120, 0xc0000000},
        {124, 0x40000000}, {128, 0x80000000}, {132, 0x1234ff82}, {136, 0xdeadffff},
        {140, 0}, {144, 0xffffffff}, {148, 0xabcdc000}, {152, 0xabcd0001},
        {156, 0x101}, {160, 0x101}, {164, 0xabcd0000},
        {168, 0x4000}, {172, 0x100}, {176, 0}, {180, 0x4501},
        {184, 0x40000000}, {188, 0x55555555}, {192, 0x3fd55555}, {196, 0x20}, {0x128, 1}
    }, 0x202, true);
    sib_matrix();
    products();
    divisions();
    // The second pass hits in the decode cache. Abort at issue, in the
    // recurrence and on its last and result cycles. Restart with ECX=7.
    constexpr Word dividend = 0xfffffff1u;
    for (unsigned delay : {1u, 3u, 13u, 14u}) {
        test({0xbb,2,0,0,0, 0xb8,0xf1,0xff,0xff,0xff, 0x31,0xd2, 0xf7,0xf1,
              0x4b,0x75,0xf4, 0xa3,4,0,0,0xd0, 0x89,0x15,8,0,0,0xd0, 0x0f,0x0b},
             2, {{4,dividend/7}, {8,dividend%7}}, 0x202, false, 0, delay);
    }
    decode_conflicts();
    packed_operands();
    split_eviction();
    four_banks();
    issue_pairs();
    early_lookup();
    floating_loads();
    floating_stores();
    buffered_eviction();
    conflicting_lines();
    real_operands();
    // Both posts see backpressure. Stop only when the second transfers.
    test({0xb8,1,0,0,0, 0xa3,4,0,0,0xd0, 0xa3,0x28,1,0,0xd0, 0x0f,0x0b},
         0, {{4,1}, {0x128,1}});
    test({0x90}, 1);                                // fall off executable region
    test({0xb8,0x01}, 2);                          // truncated imm32
    test({0xe9,0xfb,0xff,0xff,0x01}, 1);          // jump to entry + 32 MiB cannot alias a hit
    test({0x0f,0x0b}, 2);                           // UD2
    test({0x8c,0xc8}, 2);                           // CS selector absent from checkpoint
    test({0xa3,0x1b,0x00,0x10,0x00}, 3);           // store overlaps first code byte
    test({0xa3,0x02,0x00,0x03,0x00}, 3);           // store overlaps timer
    test({0xa1,0xfe,0xff,0xff,0x01}, 3);           // read crosses end of RAM
    test({0xa3,0x01,0x00,0x00,0xd0}, 4);           // unaligned device
    test({0x66,0xa3,0x04,0x00,0x00,0xd0}, 4);      // short device store must never post
    test({0xf7,0xf1}, 5);                           // divide by zero
    test({0xcd,0x31}, 6);                           // unimplemented DPMI service
    test({0xd8,0xc0}, 7);                           // x87 underflow
    test({0xd9,0xe0}, 7);                          // FCHS requires ST(0)
    test({0xd9,0xe1}, 7);                          // FABS requires ST(0)
    test({0x6a,0x21,0x07}, 8);                      // pop es with unexpected selector
    test({0x6a,0x21,0x1f}, 8);                      // pop ds with unexpected selector
    test({0x90}, 9, {}, 0x602);                     // DF unsupported
    std::puts("PASS flat IA-32 integer, x87, stack, split cache, BAR, timer, CD and traps");
}
