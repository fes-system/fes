// SPDX-License-Identifier: GPL-3.0-or-later
// Runs a memory image on the FES 68EC020 or 68EC030 and writes the memory back out.
//
//   Vm68020 IMAGE OUT [--ports] [--waits] [--irq] [--dma] [--slow-enable] [--seed N] [--max CLOCKS]
//
// The image fills memory from address 0 and the program starts through its reset
// vector. A write to FFFFF0 ends the run; a word other than 1 is the number of
// a failed test. A write to FFFFE0 sets the interrupt level, which the
// acknowledge takes back; one to FFFFC0 does so 400 clocks later, and checks that the
// processor then takes the interrupt at once. One to FFFFC8 does so after 40 clocks and for ten clocks only. A write to FFFFD0 prints the clock. E00000 to E0FFFF
// answers with BERR. --ports answers every bus cycle as a port of random width,
// --waits adds random wait states, --wait N the same number to every cycle, --irq interrupts the program at random,
// --dma takes the bus away at random, --slow-enable varies the spacing of the
// clock enables. --faults HANDLER puts the bus error handler of faults.S at 600 and answers
// random cycles of the user program, and of RTE, with BERR.
// For the 68EC030: --cacr N turns the caches on, in an image that begins with MOVEQ #1,D0 and MOVEC D0,CACR.
// --sync ends most cycles of a 32-bit port with STERM, --burst answers CBREQ with one to three more long
// words, some of them with a bus error; --steady does both every time and without errors, and tells the program so with
// a 1 at FFFFA4. A write to FFFFA0 sets the CDIS pin. --inhibit keeps some of the memory out of the caches.
// For the 68030: --mmu HANDLER runs the program behind random translation tables, with paging.S as the
// bus error handler. It needs --cacr. mmu_model.h explains it. --retry ends some cycles with BERR and HALT.
// A write to FFFF80 gives the address of a coprocessor's side of a dialogue: every access to its registers in
// order, eight bytes each. A word: bit 15 set, bit 14 a write, bit 13 answer with BERR, bits 12-10 the
// number, bits 7-5 the coprocessor, bits 4-0 the register; a word of 0; then the bytes from the left. The bench
// gives the data of the reads and checks everything else. A word of 0 ends the list. Without one there is
// no coprocessor, and its cycles get BERR. Writing 0 leaves a list early.
// Along the way the bench checks the bus protocol.
#include CPU_HEADER
#include "verilated.h"
#ifdef MMU
#include "mmu_model.h"
#endif
#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
#include <vector>

static const uint32_t SIZE = 1u << 24, DONE = 0xFFFFF0, LEVEL = 0xFFFFE0, LATE = 0xFFFFC0, BRIEF = 0xFFFFC8, MARK = 0xFFFFD0, MODE = 0xFFFFB0, CHECK = 0xFFFFB4, CDIS = 0xFFFFA0, STEADY = 0xFFFFA4, INHIBITS = 0xFFFFA8, LEAVE = 0xFFFFB8, TAPE = 0xFFFF80, PAGING = 0xFFFF40;
static std::vector<uint8_t> mem(2 * SIZE);                // the second half holds translation tables

int main(int argc, char** argv) {
    bool retry = false; int halted = 0;                       // HALT goes on this long after such a cycle
    bool steady = false, sync = false, burst = false, inhibit = false;
    uint32_t cacr = 0, ac[2] = {};
    bool ports = false, waits = false, irq = false, slow = false, dma = false;
    uint64_t max = 400000000, seed = 1;
    int fixed_wait = 0;
    std::vector<std::string> files;
    std::string faults, paging;
    for (int i = 1; i < argc; i++) {
        std::string a = argv[i];
        if (a == "--ports") ports = true;
        else if (a == "--waits") waits = true;
        else if (a == "--wait") fixed_wait = atoi(argv[++i]);
        else if (a == "--irq") irq = true;
        else if (a == "--dma") dma = true;
        else if (a == "--sync") sync = true;
        else if (a == "--burst") burst = true;
        else if (a == "--steady") sync = burst = steady = true;
        else if (a == "--inhibit") inhibit = true;
        else if (a == "--cacr") cacr = strtoul(argv[++i], nullptr, 0);
        else if (a == "--ac") { ac[0] = strtoul(argv[++i], nullptr, 0); ac[1] = strtoul(argv[++i], nullptr, 0); }
        else if (a == "--faults") faults = argv[++i];
        else if (a == "--retry") retry = true;
        else if (a == "--mmu") paging = argv[++i];
        else if (a == "--slow-enable") slow = true;
        else if (a == "--seed") seed = strtoull(argv[++i], nullptr, 0);
        else if (a == "--max") max = strtoull(argv[++i], nullptr, 0);
        else files.push_back(a);
    }
    if (files.size() < 1) { puts("usage: Vm68020 IMAGE [OUT] [options]"); return 2; }
    FILE* f = fopen(files[0].c_str(), "rb");
    if (!f || !fread(mem.data(), 1, SIZE, f)) { printf("cannot read %s\n", files[0].c_str()); return 2; }
    fclose(f);
    if (!faults.empty() || !paging.empty()) {
        const std::string& handler = faults.empty() ? paging : faults;
        f = fopen(handler.c_str(), "rb");
        if (!f || !fread(&mem[0x600], 1, 0x400, f)) { printf("cannot read %s\n", handler.c_str()); return 2; }
        fclose(f);
        mem[10] = 0x06; mem[11] = 0x00; mem[8] = mem[9] = 0;
    }

    if (cacr) {
        uint32_t s = mem[4] << 24 | mem[5] << 16 | mem[6] << 8 | mem[7];
        static const uint8_t head[6] = {0x70, 0x01, 0x4E, 0x7B, 0x00, 0x02};
        if (memcmp(&mem[s], head, 6)) { puts("this image does not begin with the cache"); return 2; }
        s += 6;
        const uint8_t stub[] = {0x20, 0x3C, uint8_t(cacr >> 24), uint8_t(cacr >> 16), uint8_t(cacr >> 8), uint8_t(cacr), 0x4E, 0x7B, 0x00, 0x02,
                                0xF0, 0x39, 0x08, 0x00, 0, 0, 0x05, 0xF0, 0xF0, 0x39, 0x0C, 0x00, 0, 0, 0x05, 0xF4,         // PMOVE to AC0, AC1
                                0x4E, 0xF9, uint8_t(s >> 24), uint8_t(s >> 16), uint8_t(s >> 8), uint8_t(s)};
        memcpy(&mem[0x5C0], stub, sizeof stub);
        for (int i = 0; i < 8; i++) mem[0x5F0 + i] = ac[i / 4] >> (24 - 8 * (i % 4));
        mem[4] = mem[5] = 0; mem[6] = 0x05; mem[7] = 0xC0;
    }
#ifdef MMU
    Mmu mmu(&mem[SIZE], seed);
    if (!paging.empty()) {
        if (!cacr) { puts("--mmu needs --cacr"); return 2; }
        // PMOVE to CRP, SRP and TC, then on with the start above.
        const uint8_t stub[] = {0xF0, 0x39, 0x4C, 0x00, 0, 0, 0x04, 0x80, 0xF0, 0x39, 0x48, 0x00, 0, 0, 0x04, 0x88,
                                0xF0, 0x39, 0x40, 0x00, 0, 0, 0x04, 0x90, 0x4E, 0xF9, 0, 0, 0x05, 0xC0};
        memcpy(&mem[0x440], stub, sizeof stub);
        for (int i = 0; i < 8; i++) { mem[0x480 + i] = mmu.crp >> (56 - 8 * i); mem[0x488 + i] = mmu.srp >> (56 - 8 * i); }
        for (int i = 0; i < 4; i++) mem[0x490 + i] = mmu.tc >> (24 - 8 * i);
        mem[6] = 0x04; mem[7] = 0x40;
    }
#endif

    mem[STEADY + 1] = steady;

    uint64_t x = seed * 0x9E3779B97F4A7C15ull + 1;
    auto rnd = [&](uint32_t n) { x ^= x << 13; x ^= x >> 7; x ^= x << 17; return uint32_t(x >> 32) % n; };

    Verilated::randReset(2);
    Verilated::randSeed(int(seed));
    CPU d;
#ifdef M68030
    d.sterm_n = d.cback_n = d.ciin_n = 1;
#endif
    d.rst = 1; d.dsack_n = 3; d.berr_n = d.avec_n = d.br_n = d.cdis_n = d.reset_in_n = d.halt_in_n = 1; d.ipl_n = 7;
    uint64_t clocks = 0, cycles = 0;
    int gap = 0, wait = 0, port = 0;
    bool half = false, active = false, prev_as = true, done = false;
    // A synchronous cycle: how it goes on after the long word that is on the bus now.
    bool synced = false, taken = false, more = false, bad = false;
    unsigned beat = 0, low = 0; int beat_wait = 0;
    uint64_t bursts = 0;
    uint32_t a0 = 0; int siz0 = 0, fc0 = 0, ci0 = 1;
    int irq_wait = 5000;
    unsigned irq_level = 0;
    uint64_t brief = 0;                                       // when a brief one comes
    uint64_t late = 0;                                        // when a late interrupt comes
    int bus_wait = 0, bus_held = 0;
    uint64_t faulted = 0;                                     // cycles that got a random BERR
    uint32_t buffer[16] = {}; unsigned buffers = 0;           // the last data input buffers
    auto in_buffer = [&](uint32_t a) { for (uint32_t b : buffer) if (a - b < 4) return true; return false; };
    bool leaving = false;                                     // the handler is at its RTE
    uint32_t where[8] = {};                                   // the last of them
    uint32_t tape = 0; int spoken = 0;                        // the coprocessor's access that comes next, and its bytes so far
    uint64_t dialogue = 0;
    auto fail = [&](const char* m) {
        printf("bus protocol: %s at clock %llu, address %06x\n", m, (unsigned long long)clocks, d.addr);
        if (tape) printf("tape %x\n", tape);
        exit(1);
    };
    uint32_t A = 0;                                           // the address of the cycle in the image
    bool walk = false;                                        // it is part of a table search
    uint8_t* M = mem.data();
    for (uint64_t t = 0; clocks < max && !done; t++) {
        if (t == 8) d.rst = 0;
        d.clk_en_p = d.clk_en_n = 0;
        if (gap == 0) { (half ? d.clk_en_n : d.clk_en_p) = 1; half = !half; gap = slow ? rnd(3) : 0; }
        else gap--;
        bool p = d.clk_en_p, n_edge = d.clk_en_n;
#ifdef M68030
        if (p && !d.sterm_n) { taken = true; if (bad) d.berr_n = 0; }     // the CPU sees STERM here; a late bus error
#endif
        d.clk = 0; d.eval(); d.clk = 1; d.eval();
        if (p) clocks++;
        if (t < 8) continue;
        if (d.halt_out) { printf("the processor stopped after a double bus fault at clock %llu\n", (unsigned long long)clocks); return 1; }
        if (!d.as_n && prev_as) {                             // a cycle begins
            active = true; cycles++;
            a0 = d.addr; siz0 = d.siz; fc0 = d.fc;
            A = a0;
#ifdef MMU
            walk = !paging.empty() && (a0 >> 24) == Mmu::TABLES >> 24;
            M = &mem[walk ? SIZE : 0];
            if (walk && (d.fc != 5 || d.rmc_n || (!d.rw && d.siz != 1))) fail("a table search with the wrong signals");
            if (walk) mmu.searched++;
            else if (!paging.empty() && d.fc != 7) A = mmu.cycle(a0, d.fc, !d.rw || !d.rmc_n, !d.ciout_n);
#endif
#ifdef M68030
            ci0 = d.ciout_n;
            if (!d.ciout_n && (A & (SIZE - 1)) < 0xE00000 && (d.fc & 3) == 1 && !++mem[INHIBITS + 1]) mem[INHIBITS]++;       // operands that CIOUT marked
#endif
            if (!walk && (A & (SIZE - 1)) == MARK && !d.rw) printf("mark %llu\n", (unsigned long long)clocks);
            if (tape >= 0xC00000 && d.fc == 6 && A >= 0x10000 && A < 0x700000) fail("the user program is fetched as the supervisor's");      // gen_cp.py
            wait = waits ? rnd(4) * rnd(3) : fixed_wait;
            port = ports ? rnd(3) : 0;                        // 0: 32 bits, 1: 16, 2: 8
        } else if (!d.as_n && (d.addr != a0 || d.siz != siz0 || d.fc != fc0)) fail("the address changed during a cycle");
#ifdef M68030
        if (!d.as_n && d.ciout_n != ci0) fail("CIOUT changed during a cycle");
        if (!d.ciout_n && !d.cbreq_n) fail("CBREQ with CIOUT");
#endif
        if (d.as_n && !prev_as) {                             // it ended: do the write
            if (active) fail("the cycle ended without an answer");
            d.dsack_n = 3; d.avec_n = d.berr_n = 1;
            if (!d.halt_in_n) halted = 1 + rnd(4);
#ifdef M68030
            if (synced && more) fail("a burst ended early");
            if (steady && synced && !waits && !fixed_wait && low != beat + 1) fail("a synchronous cycle of the wrong length");
            d.sterm_n = d.cback_n = d.ciin_n = 1; synced = taken = more = bad = false;
#endif
        }
#ifdef M68030
        if (!d.as_n && prev_as) low = 0;
        if (!d.as_n && p) low++;
        if (d.as_n && !d.cbreq_n) fail("CBREQ without AS");
        if (cacr && !d.cbreq_n && !(cacr & (d.fc & 2 ? 0x10 : 0x1000))) fail("CBREQ although CACR has bursts off");
        if (synced && !d.as_n) {
            if (taken && n_edge) {                            // it has taken this long word
                if (!more) fail("a burst that nobody offered");
                taken = false; beat++; beat_wait = waits ? rnd(3) : 0; d.sterm_n = d.cback_n = d.ciin_n = 1;
            } else if (p && beat_wait > 0) beat_wait--;
            if (!active && d.sterm_n && d.berr_n && beat_wait == 0) {
                uint32_t at = (A & (SIZE - 1) & ~15u) | ((A + 4 * beat) & 12), v = 0;
                for (int i = 0; i < 4; i++) v = v << 8 | mem[at + i];
                d.data_in = v; d.sterm_n = 0;
                bad = !steady && rnd(12) == 0; d.ciin_n = steady || rnd(12) != 0;
                more = beat < 3 && (steady || rnd(8) != 0); d.cback_n = !more;
                if (bad || !d.ciin_n) { more = false; d.data_in = rnd(65536) * 65537u; }     // must not get into a cache
                if (bad && rnd(2)) { bad = false; d.sterm_n = d.cback_n = 1; d.berr_n = 0; }                 // BERR alone
                if (beat < 3 && d.cbreq_n) fail("CBREQ ended before the last long word");
                if (beat == 3 && !d.cbreq_n && p) fail("CBREQ asks for a fifth long word");
            }
        }
#endif
        bool with_sterm = false;
#ifdef M68030
        if (active && prev_as && !d.as_n) synced = sync && port == 0 && d.fc != 7 && (steady || rnd(4) != 0);
        with_sterm = synced;
#endif
        if (halted && p && --halted == 0) d.halt_in_n = 1;
        prev_as = d.as_n;
        if (active && !d.as_n && (d.rw || !d.ds_n || with_sterm)) {
            if (wait > 0) { if (p) wait--; }
            else {
                active = false;
                uint32_t a = A & (SIZE - 1);
                int n = d.siz ? d.siz : 4;
                int width = port == 0 ? 4 : port == 1 ? 2 : 1;
                if (d.fc == 7 && (d.addr >> 4) == 0xFFFFFFF) {
                    if ((d.addr >> 1 & 7) != irq_level && !irq) fail("wrong level acknowledged");
                    if (late && clocks > late + 60 && !irq) fail("a late interrupt had to wait");
                    late = 0;
                    d.avec_n = 0; d.ipl_n = 7;
                } else if (d.fc == 7 && tape && (d.addr >> 16) == 2 && !(retry && rnd(16) == 0)) {
                    const uint8_t* e = &mem[tape];
                    const int bytes = e[0] >> 2 & 7, off = d.addr & (width - 1), count = std::min(n, width - off);
                    if (!(e[0] & 0x80)) fail("the coprocessor's dialogue is over");
                    if (d.addr != (0x20000u | uint32_t(e[1] >> 5) << 13 | ((e[1] & 31) + spoken))) fail("another register of the coprocessor");
                    if (n != bytes - spoken) fail("another size for the coprocessor");
                    if (d.rw == !!(e[0] & 0x40)) fail("a read for a write of the coprocessor");
                    if (e[0] & 0x20) { d.berr_n = 0; tape += 8; spoken = 0; }
                    else {
                        uint32_t v = 0;
                        for (int lane = 0; lane < 4; lane++) {
                            const bool ours = lane >= off && lane < off + count;
                            const uint8_t b = ours ? e[4 + spoken + lane - off] : rnd(256);
                            if (!d.rw && ours && uint8_t(d.data_out >> (24 - 8 * lane)) != b) {
                                printf("%08x instead of %02x%02x%02x%02x\n", d.data_out, e[4], e[5], e[6], e[7]);
                                fail("wrong data for the coprocessor");
                            }
                            v |= uint32_t(b) << (24 - 8 * lane);
                        }
                        if (d.rw) d.data_in = v;
                        spoken += count; dialogue++;
                        if (spoken == bytes) { spoken = 0; tape += 8; }
                        d.dsack_n = port == 0 ? 0 : port == 1 ? 1 : 2;
                    }
                } else if (d.fc == 7 && tape && (d.addr >> 16) == 2) { d.berr_n = d.halt_in_n = 0; }
                else if (d.fc == 7 || (!walk && (a >> 16) == 0xE0)) { d.berr_n = 0; synced = false; }
                else if (retry && rnd(16) == 0) { d.berr_n = d.halt_in_n = 0; synced = false; }
                else if (!faults.empty() && a < 0xA00000 &&
                         (d.fc <= 2 ? rnd(40) == 0 : leaving && d.fc == 5 && d.rw && !in_buffer(a) && rnd(400) == 0)) {
                    leaving = false; where[faulted++ % 8] = a;
#ifdef M68030
                    if (with_sterm && rnd(2)) { d.sterm_n = 0; d.data_in = rnd(65536) * 65537u; bad = true; beat = 0; more = false; }
                    else
#endif
                    { d.berr_n = 0; synced = false; }
                }
#ifdef MMU
                else if (walk && rnd(100) == 0 && !mmu.needed(a0 & ~3u) && !mmu.needed((a0 & ~3u) - 4)) {     // a table search that fails
                    mmu.hit = true;
                    if (with_sterm && rnd(2)) { d.sterm_n = 0; d.data_in = rnd(65536) * 65537u; bad = true; beat = 0; more = false; }
                    else { d.berr_n = 0; synced = false; }
                }
#endif
                else {
                    if (d.fc <= 2) leaving = false;
                    int off = a & (width - 1), count = std::min(n, width - off);
                    if (!walk && d.rw && a >= MODE && a < MODE + 4) {
                        uint32_t v = rnd(65536) * 65537u;
                        for (int i = 0; i < 4; i++) mem[MODE + i] = v >> (24 - 8 * i);
                    }
#ifdef M68030
                    // A device either fills the width of its port, or it says that its data is not for the cache.
                    const bool ours = walk || a >= 0xE00000 || (inhibit && (a >> 6) * 2654435761u >> 30 == 0);
                    const bool out = ours || !d.ciout_n;
#else
                    const bool out = true;
#endif
                    if (d.rw) {
                        uint32_t v = 0;
                        for (int lane = 0; lane < 4; lane++)
                            v |= uint32_t(lane >= (out ? off : 0) && lane < width ? M[(a & ~(width - 1)) + lane] : rnd(256)) << (24 - 8 * lane);
                        d.data_in = v;
                    } else {
                        for (int i = 0; i < count; i++) M[(a + i) & (SIZE - 1)] = d.data_out >> (24 - 8 * (off + i));
                        if (walk) a = 0;                      // no device
                        if (!faults.empty() && a + count == CHECK + 4) {
                            uint32_t v = 0; bool known = false;
                            for (int i = 0; i < 4; i++) v = v << 8 | mem[CHECK + i];
                            for (uint32_t w : where) known |= (v & (SIZE - 1)) == w || (v & (SIZE - 1)) == (w & ~3u);    // a narrow port splits a fetch
                            if (!known) fail("a frame names an address that had no bus error");
                        }
#ifdef MMU
                        if (!paging.empty() && a + count == PAGING + 12) {
                            auto get = [&](uint32_t at, int n) { uint32_t v = 0; while (n--) v = v << 8 | mem[at++]; return v; };
                            int answer = mmu.fault(get(PAGING, 4), get(PAGING + 4, 4), get(PAGING + 8, 2), get(PAGING + 10, 2));
                            mem[PAGING + 16] = 0; mem[PAGING + 17] = answer;
                        }
#endif
                        if (a + count == LEAVE + 4) {
                            leaving = true;
                            uint32_t b = 0;
                            for (int i = 0; i < 4; i++) b = b << 8 | mem[LEAVE + i];
                            buffer[buffers++ % 16] = b;
                        }
                        if (a == DONE + 1 || (a == DONE && count > 1)) done = true;
                        if (a == LEVEL + 1 || (a == LEVEL && count > 1)) { irq_level = mem[LEVEL + 1]; d.ipl_n = 7 - irq_level; }
                        if (a >= TAPE && a + count == TAPE + 4) {
                            if (tape && (spoken || (mem[tape] && (mem[TAPE + 1] | mem[TAPE + 2] | mem[TAPE + 3])))) fail("the coprocessor's dialogue has not ended");
                            tape = mem[TAPE + 1] << 16 | mem[TAPE + 2] << 8 | mem[TAPE + 3];
                        }
                        if (a == CDIS || a == CDIS + 1) d.cdis_n = mem[CDIS + 1];
                        if (a == BRIEF + 1 || (a == BRIEF && count > 1)) { irq_level = mem[BRIEF + 1]; brief = clocks + 40; }
                        if (a == LATE + 1 || (a == LATE && count > 1)) { irq_level = mem[LATE + 1]; late = clocks + 400; }
                    }
                    if (!with_sterm) d.dsack_n = port == 0 ? 0 : port == 1 ? 1 : 2;
#ifdef M68030
                    d.ciin_n = !ours;
                    if (with_sterm) {
                        d.sterm_n = 0; beat = 0;
                        more = burst && !d.cbreq_n && !out && (steady || rnd(8) != 0);
                        d.cback_n = !more; bursts += more;
                    }
#endif
                }
            }
        }
        if (!d.bus_oe && !d.as_n) fail("a cycle while another master has the bus");
        if (d.bus_oe != d.bg_n) fail("the grant and the bus do not agree");
        if (dma && p) {                                       // another master: asks, waits for the grant, stays a while
            if (d.br_n) { if (--bus_wait <= 0) { d.br_n = 0; bus_held = 0; } }
            else if (d.bg_n) { if (++bus_held > (paging.empty() ? 200 : 2000)) fail("the bus is never granted"); }
            else if (rnd(12) == 0) { d.br_n = 1; bus_wait = 5 + rnd(200); }
        }
        if (p && late && clocks == late) d.ipl_n = 7 - irq_level;
        if (p && brief && clocks == brief) d.ipl_n = 7 - irq_level;
        if (p && brief && clocks == brief + 10) d.ipl_n = 7;
        if (irq && p && --irq_wait <= 0) { d.ipl_n = 7 - (1 + rnd(7)); irq_wait = 50 + rnd(400); }
    }
    if (!done) { printf("no end after %llu clocks, last address %06x\n", (unsigned long long)clocks, a0); }
    if (done && tape && mem[tape]) { printf("the coprocessor's dialogue has not ended, tape %x\n", tape); return 1; }
    if (files.size() > 1) {
        f = fopen(files[1].c_str(), "wb"); fwrite(mem.data(), 1, SIZE, f); fclose(f);
    }
    printf("%llu clocks, %llu bus cycles\n", (unsigned long long)clocks, (unsigned long long)cycles);
    if (dialogue) printf("%llu cycles of the coprocessor\n", (unsigned long long)dialogue);
    if (faulted) printf("%llu of them got a bus error\n", (unsigned long long)faulted);
#ifdef MMU
    if (mmu.repaired) printf("tables: TC %08x, %llu search cycles, %llu faults, %llu broken descriptors\n", mmu.tc, (unsigned long long)mmu.searched,
                             (unsigned long long)mmu.repaired, (unsigned long long)mmu.broken);
#endif
    if (bursts) printf("%llu bursts\n", (unsigned long long)bursts);
    int result = mem[DONE] << 8 | mem[DONE + 1];
    if (done && result != 1) printf("test %d of the program failed\n", result);
    return done && result == 1 ? 0 : 1;
}
