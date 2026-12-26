// SPDX-License-Identifier: GPL-3.0-or-later
// fes_68070: the CPU engine with its on-chip side. Programs run on the CPU
// and leave what they saw in memory; the expected values are the SCC68070
// data sheet's register layouts, autovector numbers and divisors.
//
// The bench gives a timer tick every few clocks and a UART tick every
// clock; the part counts ticks, never clocks.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vfes_68070.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <functional>
#include <string>
#include <vector>

namespace {

int failures = 0;

void equal(const std::string &name, uint32_t got, uint32_t want) {
    if (got == want) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: got %08x, want %08x\n", name.c_str(), got, want);
        ++failures;
    }
}

constexpr uint32_t MEMORY_BYTES = 1u << 20, STACK = 0x8000, ENTRY = 0x1000;
constexpr uint32_t LIR = 0x80001001, IDR = 0x80002001, ISR = 0x80002005, ICR = 0x80002007, ICCR = 0x80002009, UMR = 0x80002011, USR = 0x80002013,
                   UCSR = 0x80002015, UCR = 0x80002017, UTHR = 0x80002019, URHR = 0x8000201b, TSR = 0x80002020,
                   TCR = 0x80002021, RR = 0x80002022, T0 = 0x80002024, T1 = 0x80002026, T2 = 0x80002028, PICR1 = 0x80002045, PICR2 = 0x80002047;
// DMA registers of channel 1; channel 2's are CH2 higher.
constexpr uint32_t CSR = 0x80004000, CER = 0x80004001, DCR = 0x80004004, OCR = 0x80004005, SCR = 0x80004006,
                   CCR = 0x80004007, MTC = 0x8000400a, MAC = 0x8000400c, DAC = 0x80004014, CPR = 0x8000402d, CH2 = 0x40;

using Words = std::vector<uint16_t>;
Words operator+(Words a, const Words &b) {
    a.insert(a.end(), b.begin(), b.end());
    return a;
}
Words address(uint32_t a) { return {uint16_t(a >> 16), uint16_t(a)}; }
Words byte_to(uint8_t value, uint32_t to) { return Words{0x13fc, value} + address(to); }      // MOVE.B #v,to
Words word_to(uint16_t value, uint32_t to) { return Words{0x33fc, value} + address(to); }     // MOVE.W #v,to
Words copy_byte(uint32_t from, uint32_t to) { return Words{0x13f9} + address(from) + address(to); }
Words copy_word(uint32_t from, uint32_t to) { return Words{0x33f9} + address(from) + address(to); }
Words long_to(uint32_t value, uint32_t to) { return Words{0x23fc} + address(value) + address(to); } // MOVE.L #v,to
Words copy_long(uint32_t from, uint32_t to) { return Words{0x23f9} + address(from) + address(to); }
Words count(uint32_t at) { return Words{0x5279} + address(at); }                              // ADDQ.W #1,at
const Words STOP = {0x4e72, 0x2700}, RTE = {0x4e73}, SPIN = {0x60fe};
// BTST #bit,at ; BEQ.S back to it: waits for the bit.
Words wait_bit(unsigned bit, uint32_t at) { return Words{0x0839, uint16_t(bit)} + address(at) + Words{0x67f6}; }
// BTST #bit,at ; BNE.S back to it: waits for the bit to clear.
Words wait_clear(unsigned bit, uint32_t at) { return Words{0x0839, uint16_t(bit)} + address(at) + Words{0x66f6}; }
Words mask(uint16_t sr) { return {0x46fc, sr}; }                                              // MOVE #sr,SR

// An I2C slave written from the bus definition: a START is SDA falling
// while SCL is high, a STOP is SDA rising while SCL is high, bits are taken
// on SCL rising and changed on SCL falling. It answers one address,
// acknowledges what is written to it and sends `reads` when read.
struct Slave {
    uint8_t address = 0x50;
    std::vector<uint8_t> reads, written, addressed;
    std::vector<int> acks;                 // the master's acknowledge bit after each byte read
    unsigned starts = 0, stops = 0;
    uint64_t last_rise = 0;
    std::vector<unsigned> periods;         // ticks between SCL rising edges inside a byte
    bool sda_low = false;

    void wires(bool scl, bool sda, uint64_t now) {
        if (scl && scl_q && sda_q && !sda) {
            ++starts;
            active = true;
            selected = false;
            bit = 0;
            first = true;
            sending = false;
            sda_low = false;
        } else if (scl && scl_q && !sda_q && sda) {
            ++stops;
            active = selected = sending = false;
            sda_low = false;
        } else if (active && scl && !scl_q) {
            if (bit > 0 && bit < 8) periods.push_back(unsigned(now - last_rise));
            last_rise = now;
            if (bit < 8) shift = uint8_t(shift << 1 | sda);
            else if (sending && !first) acks.push_back(sda);   // not the slave's own, after its address
            ++bit;
        } else if (active && !scl && scl_q) {
            sda_low = false;
            if (bit == 8) {                // the acknowledge slot
                if (first) {
                    addressed.push_back(shift);
                    selected = (shift >> 1) == address;
                    sending = selected && (shift & 1);
                    sda_low = selected;
                } else if (selected && !sending) {
                    written.push_back(shift);
                    sda_low = true;
                }
            } else if (bit == 9) {
                if (sending && !first && !acks.empty() && acks.back()) sending = false;
                first = false;
                bit = 0;
                if (sending) {
                    out = next < reads.size() ? reads[next++] : 0xff;
                    sda_low = !(out & 0x80);
                }
            } else if (sending && bit < 8) sda_low = !(out >> (7 - bit) & 1);
        }
        scl_q = scl;
        sda_q = sda;
    }

private:
    bool scl_q = true, sda_q = true, active = false, selected = false, sending = false, first = false;
    unsigned bit = 0;
    size_t next = 0;
    uint8_t shift = 0, out = 0;
};

// A DMA device: `out` is what it sends, `in` what it was given.
struct Device {
    std::vector<uint16_t> out, in;
    size_t sent = 0;
    int done_at = -1;                      // the operand at which it asserts DONEN
    uint16_t next() const { return sent < out.size() ? out[sent] : 0xdead; }
};
struct Cycle {
    uint32_t addr;
    bool we, word, done, error;
    uint16_t data;
    int channel;                           // 0 or 1 when acknowledged to a device, else -1
    uint64_t clock;
};

struct Part {
    Slave slave;
    Device device[2];
    bool req_n[2] = {true, true}, rdy_n = false;
    int rdy_after = -1;                    // RDYN this many clocks after the acknowledge; -1 for rdy_n
    unsigned acknowledged = 0;             // clocks the present acknowledge has been up
    unsigned longest_acknowledge = 0;
    unsigned wait_states = 0;              // clocks a bus request waits for its answer
    uint32_t bus_error_at = ~0u;
    std::vector<Cycle> dma;                // the DMA controller's bus cycles
    unsigned unstable = 0;                 // a request changed or went away unanswered
    unsigned split = 0;                    // a DMA cycle came between a TAS's read and write
    Vfes_68070 top;
    std::vector<uint8_t> memory = std::vector<uint8_t>(MEMORY_BYTES, 0);
    uint64_t clocks = 0;
    unsigned timer_every = 4;              // clocks to a timer tick
    unsigned acknowledges[8] = {};         // interrupt acknowledge cycles that reached the bus, by level
    unsigned on_chip_range = 0;            // bus cycles at $80000000-$BFFFFFFF that reached the bus
    std::function<void(Part &)> each_clock = [](Part &) {};

    Part() {
        top.in2_n = top.in4_n = top.in5_n = top.nmi_n = top.int1_n = top.int2_n = 1;
        top.rxd = 1;
        top.cts_n = 0;
        poke32(0, STACK);
        poke32(4, ENTRY);
    }
    static uint32_t wrap(uint32_t a) { return a & (MEMORY_BYTES - 1); }
    uint16_t word(uint32_t a) const { return uint16_t(memory[wrap(a)] << 8 | memory[wrap(a + 1)]); }
    void poke16(uint32_t a, uint16_t v) {
        memory[wrap(a)] = uint8_t(v >> 8);
        memory[wrap(a + 1)] = uint8_t(v);
    }
    void poke32(uint32_t a, uint32_t v) {
        poke16(a, uint16_t(v >> 16));
        poke16(a + 2, uint16_t(v));
    }
    void load(uint32_t a, const Words &words) {
        for (uint16_t w : words) {
            poke16(a, w);
            a += 2;
        }
    }
    void vector(unsigned number, uint32_t handler) { poke32(number * 4, handler); }
    void clock() {
        top.timer_tick = clocks % timer_every == timer_every - 1;
        top.uart_tick = 1;
        top.i2c_tick = 1;
        top.scl_in = !top.scl_low;
        top.sda_in = !top.sda_low && !slave.sda_low;
        top.bus_ack = top.bus_err = top.bus_avec = 0;
        top.req1_n = req_n[0];
        top.req2_n = req_n[1];
        top.rdy_n = rdy_n;
        top.done_n = 1;
        top.eval();
        const int channel = top.ack1 ? 0 : top.ack2 ? 1 : -1;
        acknowledged = channel >= 0 ? acknowledged + 1 : 0;
        if (acknowledged > longest_acknowledge) longest_acknowledge = acknowledged;
        if (rdy_after >= 0) top.rdy_n = int(acknowledged) <= rdy_after;
        if (channel >= 0) {
            const Device &d = device[channel];
            top.dma_wdata = d.next();
            top.done_n = int(d.sent + d.in.size()) != d.done_at;
            top.eval();
        }
        const uint64_t signature = uint64_t(top.bus_addr) | uint64_t(top.bus_we) << 32 | uint64_t(top.bus_word) << 33 |
                                   uint64_t(top.bus_fc) << 34 | uint64_t(top.bus_dma) << 37 | uint64_t(top.bus_req) << 38;
        if (waiting && signature != held) ++unstable;
        held = signature;
        waiting = top.bus_req;
        if (top.bus_req && waited < wait_states) ++waited;
        else if (top.bus_req) {
            waited = 0;
            waiting = false;
            top.bus_ack = 1;
            const uint32_t a = top.bus_addr;
            if (top.bus_dma && after_lock) ++split;
            after_lock = top.bus_lock;
            if (a == bus_error_at) top.bus_err = 1;
            else if (top.bus_fc == 7) {
                ++acknowledges[(a >> 1) & 7];
                top.bus_avec = 1;
            } else {
                if ((a >> 30) == 2) ++on_chip_range;
                if (top.bus_we) {
                    if (top.bus_word) poke16(a, top.bus_wdata);
                    else memory[wrap(a)] = uint8_t(top.bus_wdata);
                } else top.bus_rdata = top.bus_word ? word(a) : memory[wrap(a)];
            }
            top.eval();
            if (top.bus_dma) {
                dma.push_back({a, bool(top.bus_we), bool(top.bus_word), bool(top.done_low), bool(top.bus_err),
                               top.bus_we ? top.bus_wdata : top.bus_rdata, channel, clocks});
                if (top.dtc) {
                    if (top.bus_we) ++device[channel].sent;
                    else device[channel].in.push_back(top.bus_rdata);
                }
            }
        }
        top.eval();
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
        slave.wires(!top.scl_low, !top.sda_low && !slave.sda_low, clocks);
        ++clocks;
        each_clock(*this);
    }
    void reset() {
        top.reset = 1;
        clock();
        clock();
        top.reset = 0;
    }
    bool run(unsigned limit, const std::function<bool()> &done) {
        for (unsigned n = 0; n < limit; ++n) {
            if (done()) return true;
            clock();
        }
        return done();
    }
    bool run_to_stop(unsigned limit = 200000) { return run(limit, [&] { return bool(top.stopped); }); }

private:
    unsigned waited = 0;
    bool waiting = false, after_lock = false;
    uint64_t held = 0;
};

// A timer overflow at level 3 reaches autovector 59; the period is
// $10000 - RR ticks (the handler is shorter than that); TSR is cleared by writing 1.
void timer_interrupt() {
    Part part;
    part.vector(59, 0x1200);
    part.load(ENTRY, word_to(0xff00, RR) + word_to(0xff00, T0) + byte_to(0x03, PICR1) + mask(0x2000) + SPIN);
    part.load(0x1200, count(0x2000) + copy_word(TSR, 0x2002) + byte_to(0x80, TSR) +
              Words{0x33ef, 0x0006, 0x0000, 0x2004} +                   // MOVE.W 6(A7),$2004
              copy_byte(TSR, 0x2006) + RTE);
    part.timer_every = 64;                 // long against the few clocks an interrupt may wait
    part.reset();
    part.run(40000, [&] { return part.word(0x2000) == 1; });
    const uint64_t first = part.clocks;
    const bool ok = part.run(40000, [&] { return part.word(0x2000) == 2; });
    const uint64_t second = part.clocks;
    equal("timer: two overflows were served", ok, 1);
    equal("timer: TSR has OV for T0, TCR is zero", part.word(0x2002), 0x8000);
    equal("timer: level 3 on-chip autovector, offset 59 * 4", part.word(0x2004), 0x00ec);
    equal("timer: writing 1 clears OV", part.memory[0x2006], 0x00);
    equal("timer: period of $10000 - $FF00 ticks", uint32_t((second - first + 32) / 64), 256);
    equal("timer: no acknowledge reached the bus", part.acknowledges[3], 0);
}

// A pin and the timer at level 4: the pin is served first, on the bus, then
// the timer with its own autovector.
void pin_before_chip() {
    Part part;
    part.vector(28, 0x1300);               // level 4 autovector, requested with AVN
    part.vector(60, 0x1200);               // level 4 on-chip autovector
    part.load(ENTRY, word_to(0xfffe, T0) + byte_to(0x04, PICR1) +
              Words{0x4e71, 0x4e71, 0x4e71, 0x4e71, 0x4e71, 0x4e71, 0x4e71, 0x4e71} +   // NOPs: let T0 overflow
              mask(0x2000) + SPIN);
    part.load(0x1200, count(0x2000) + RTE);
    part.load(0x1300, copy_word(0x2000, 0x2010) + word_to(1, 0x2014) + RTE);
    part.top.in4_n = 0;
    part.each_clock = [](Part &p) { if (p.acknowledges[4]) p.top.in4_n = 1; };
    part.reset();
    const bool ok = part.run(20000, [&] { return part.word(0x2000) == 1 && part.word(0x2014) == 1; });
    equal("priority: both level 4 requests were served", ok, 1);
    equal("priority: the pin's handler ran before the timer's", part.word(0x2010), 0);
    equal("priority: one acknowledge reached the bus", part.acknowledges[4], 1);
}

// The three modes of T1 and T2 (data sheet tables 66 and 67).
void timer_modes() {
    {
        // Match: T1 = 5 resets the output when T0 arrives there; a T0
        // overflow sets it again.
        Part part;
        part.load(ENTRY, word_to(5, T1) + word_to(0, T0) + byte_to(0x10, TCR) + wait_bit(6, TSR) +
                  copy_byte(TSR, 0x2070) + STOP);
        part.reset();
        equal("match: reached STOP", part.run_to_stop(), 1);
        equal("match: TSR has MA for T1", part.memory[0x2070], 0x40);
        equal("match: the pin is an output and was reset", part.top.t1_oe << 1 | part.top.t1_out, 2);
    }
    {
        Part part;
        part.load(ENTRY, word_to(0x8000, T1) + byte_to(0x10, TCR) + word_to(0xfffe, T0) + wait_bit(7, TSR) + STOP);
        part.reset();
        equal("match: reached STOP after an overflow", part.run_to_stop(), 1);
        equal("match: a T0 overflow sets the output", part.top.t1_out, 1);
    }
    {
        // Capture on a rising edge of T1: T0 started at zero at reset.
        Part part;
        part.load(ENTRY, byte_to(0x60, TCR) + wait_bit(5, TSR) + copy_word(T1, 0x2072) + copy_byte(TSR, 0x2074) + STOP);
        part.reset();
        for (int n = 0; n < 400; ++n) part.clock();
        part.top.t1_in = 1;
        equal("capture: reached STOP", part.run_to_stop(), 1);
        // Clocks 0 and 1 are in reset and 2 to 401 follow; T0 ticks at clocks 3, 7, ... 399: 100 ticks.
        equal("capture: T1 has T0 at the edge", part.word(0x2072), 100);
        equal("capture: TSR has CAP for T1", part.memory[0x2074], 0x20);
    }
    {
        // Event counter on any edge of T2, from $FFFE: two edges overflow it.
        Part part;
        part.load(ENTRY, word_to(0xfffe, T2) + byte_to(0x0f, TCR) + wait_bit(1, TSR) + copy_word(T2, 0x2076) +
                  copy_byte(TSR, 0x2078) + STOP);
        part.reset();
        for (int n = 0; n < 400; ++n) part.clock();
        part.top.t2_in = 1;
        for (int n = 0; n < 10; ++n) part.clock();
        equal("event counter: one edge is not yet an overflow", part.top.stopped, 0);
        part.top.t2_in = 0;
        equal("event counter: reached STOP", part.run_to_stop(), 1);
        equal("event counter: T2 went from $FFFF to $0000", part.word(0x2076), 0);
        equal("event counter: TSR has OV for T2", part.memory[0x2078], 0x02);
    }
}

// In user state $80002022 is a bus address; in supervisor state it is the
// reload register.
void user_state() {
    Part part;
    part.vector(32, 0x1200);               // TRAP #0
    part.poke16(0x2022, 0xbeef);           // what the bus has at the mirrored address
    part.load(ENTRY, word_to(0x1234, RR) + mask(0x0000) + copy_word(RR, 0x2060) + Words{0x4e40});
    part.load(0x1200, copy_word(RR, 0x2064) + STOP);
    part.reset();
    equal("user state: reached STOP", part.run_to_stop(), 1);
    equal("user state: the access went to the bus", part.word(0x2060), 0xbeef);
    equal("user state: one bus cycle in the on-chip range", part.on_chip_range, 1);
    equal("supervisor state: the reload register", part.word(0x2064), 0x1234);
}

// Local loopback at 19200 baud, and the bits the data sheet fixes.
void uart_loopback() {
    Part part;
    part.load(ENTRY, byte_to(0x81, UMR) + byte_to(0x77, UCSR) + copy_byte(USR, 0x203e) + byte_to(0x05, UCR) +
              copy_byte(USR, 0x2030) + byte_to(0xa5, UTHR) +
              wait_bit(0, USR) +
              copy_byte(USR, 0x2032) + copy_byte(URHR, 0x2034) + copy_byte(USR, 0x2036) +
              copy_byte(UMR, 0x2038) + copy_byte(UCSR, 0x2039) + copy_byte(0x80002017, 0x203a) +
              byte_to(0xff, PICR2) + copy_byte(PICR2, 0x203b) + byte_to(0xff, LIR) + copy_byte(LIR, 0x203c) +
              byte_to(0x05, ICCR) + copy_byte(ICCR, 0x203d) + STOP);
    part.reset();
    bool low = false;
    part.each_clock = [&](Part &p) { if (!p.top.txd) low = true; };
    equal("uart: reached STOP", part.run_to_stop(), 1);
    equal("uart: USR after reset is bit 1 alone", part.memory[0x203e], 0x02);
    equal("uart: USR enabled and idle is TXEMT, TXRDY and bit 1", part.memory[0x2030], 0x0e);
    // The receiver has the character at the middle of the stop bit, which
    // the transmitter is still sending: TXRDY without TXEMT.
    equal("uart: USR with a character received", part.memory[0x2032], 0x07);
    equal("uart: the character came back", part.memory[0x2034], 0xa5);
    equal("uart: reading URHR clears RXRDY", part.memory[0x2036], 0x06);
    equal("uart: UMR bit 5 reads 1", part.memory[0x2038], 0xa1);
    equal("uart: UCSR bit 3 reads 1", part.memory[0x2039], 0x7f);
    equal("uart: UCR bit 7 reads 1", part.memory[0x203a], 0x85);
    equal("PICR2: the PIR bits read 0", part.memory[0x203b], 0x77);
    equal("LIR: the PIR bits read 0", part.memory[0x203c], 0x77);
    equal("ICCR: bits 7 to 5 read 1", part.memory[0x203d], 0xe5);
    equal("uart: TXD stays marking in local loopback", low, 0);
}

// Every framing through local loopback: 7 or 8 bits, no, odd or even
// parity, one or two stop bits. $DA is $5A in seven bits.
void uart_framing() {
    for (unsigned framing = 0; framing < 16; ++framing) {
        if ((framing & 0x0c) == 0x04) continue;        // parity sense with parity off
        Part part;
        part.load(ENTRY, byte_to(uint8_t(0x80 | framing), UMR) + byte_to(0x77, UCSR) + byte_to(0x05, UCR) + byte_to(0xda, UTHR) +
                  wait_bit(0, USR) + copy_byte(USR, 0x2032) + copy_byte(URHR, 0x2034) + STOP);
        part.reset();
        part.run_to_stop();
        char name[64];
        std::snprintf(name, sizeof name, "uart framing UMR=$%02x", 0x80 | framing);
        equal(std::string(name) + ": character", part.memory[0x2034], framing & 1 ? 0xda : 0x5a);
        equal(std::string(name) + ": no error flags", part.memory[0x2032] & 0xf1, 0x01);
    }
}

// A frame with the wrong parity sets PE; the reset-error command clears it.
void uart_parity_error() {
    Part part;
    part.load(ENTRY, byte_to(0x09, UMR) + byte_to(0x77, UCSR) + byte_to(0x05, UCR) + wait_bit(0, USR) + copy_byte(USR, 0x2032) +
              copy_byte(URHR, 0x2034) + byte_to(0x40, UCR) + copy_byte(USR, 0x2036) + STOP);
    part.reset();
    for (int n = 0; n < 300; ++n) part.clock();
    // Start, eight zeros and a zero parity bit where odd parity wants a one.
    part.top.rxd = 0;
    for (int n = 0; n < 256 * 10; ++n) part.clock();
    part.top.rxd = 1;
    equal("uart parity: reached STOP", part.run_to_stop(), 1);
    equal("uart parity: PE with RXRDY", part.memory[0x2032] & 0xf1, 0x21);
    equal("uart parity: the character", part.memory[0x2034], 0x00);
    equal("uart parity: reset error status clears PE", part.memory[0x2036] & 0xf0, 0x00);
}

// The transmitter asks when it is enabled, and once more when the holding
// register empties into the shift register; not again while it stays empty.
void uart_transmit_interrupt() {
    Part part;
    part.vector(58, 0x1200);
    part.load(ENTRY, byte_to(0x77, UCSR) + byte_to(0x02, PICR2) + mask(0x2000) + Words{0x4e71, 0x4e71, 0x4e71} +
              copy_word(0x2042, 0x2044) + byte_to(0x05, UCR) + Words{0x4e71, 0x4e71, 0x4e71} +
              copy_word(0x2042, 0x2046) + byte_to(0x41, UTHR) + SPIN);
    part.load(0x1200, count(0x2042) + RTE);
    part.reset();
    for (int n = 0; n < 6000; ++n) part.clock();
    equal("uart transmit: no request before the transmitter is enabled", part.word(0x2044), 0);
    equal("uart transmit: one request when it is enabled", part.word(0x2046), 1);
    equal("uart transmit: one more after a character is written", part.word(0x2042), 2);
}

// The RESET instruction resets the on-chip side.
void reset_instruction() {
    Part part;
    part.load(ENTRY, byte_to(0x03, PICR1) + word_to(0x1234, RR) + copy_byte(PICR1, 0x2080) + Words{0x4e70} +
              copy_byte(PICR1, 0x2081) + copy_word(RR, 0x2082) + STOP);
    part.memory[0x2081] = 0xff;
    part.poke16(0x2082, 0xffff);
    part.reset();
    equal("RESET: reached STOP", part.run_to_stop(), 1);
    equal("RESET: PICR1 held its level before", part.memory[0x2080], 0x03);
    equal("RESET: PICR1 is cleared", part.memory[0x2081], 0x00);
    equal("RESET: the timer's reload register is cleared", part.word(0x2082), 0x0000);
}

// The transfers of application note AN168 figures 3, 5 and 7, in the
// 68070's registers: ESO and ACK are in ICR, START is MST, TRX and BB
// written as ones, STOP is MST with BB zero, and PIN is written as one
// each time: $F8, $D8 and $18 there are $F0, $D0 and $10 here.
void i2c_write() {
    Part part;
    part.load(ENTRY, byte_to(0x01, ICCR) + byte_to(0xff, ICR) + copy_byte(ICR, 0x2094) + copy_byte(ISR, 0x2090) + byte_to(0xa0, IDR) +
              byte_to(0xf0, ISR) + wait_clear(4, ISR) + copy_byte(ISR, 0x2091) + byte_to(0x2a, IDR) +
              copy_byte(ISR, 0x2092) + wait_clear(4, ISR) + byte_to(0xd0, ISR) + wait_clear(5, ISR) +
              copy_byte(ISR, 0x2093) + STOP);
    part.reset();
    equal("i2c write: reached STOP", part.run_to_stop(), 1);
    equal("i2c write: one START", part.slave.starts, 1);
    equal("i2c write: one STOP", part.slave.stops, 1);
    equal("i2c write: the address byte", part.slave.addressed.size() == 1 ? part.slave.addressed[0] : 0xffff, 0xa0);
    equal("i2c write: the data byte", part.slave.written.size() == 1 ? part.slave.written[0] : 0xffff, 0x2a);
    equal("i2c: ISR idle is PIN alone", part.memory[0x2090], 0x10);
    equal("i2c write: ISR after the address is MST, TRX, BB, acknowledged", part.memory[0x2091], 0xe0);
    equal("i2c write: a write to IDR sets PIN", part.memory[0x2092], 0xf0);
    equal("i2c write: ISR after the STOP is PIN alone", part.memory[0x2093], 0x10);
    equal("i2c: ICR holds ESO and ACK only", part.memory[0x2094], 0x0c);
    bool same = !part.slave.periods.empty();
    for (unsigned ticks : part.slave.periods) same = same && ticks == 39;
    equal("i2c: ICCR 1 is divisor 78, an SCL period of 39 ticks", same, 1);
}

void i2c_read() {
    Part part;
    part.slave.reads = {0x11, 0x22, 0x33};
    part.load(ENTRY, byte_to(0x01, ICCR) + byte_to(0x0c, ICR) + byte_to(0xa0, IDR) + byte_to(0xf0, ISR) +
              wait_clear(4, ISR) + byte_to(0x07, IDR) + wait_clear(4, ISR) +                // the sub-address
              byte_to(0x10, ISR) + byte_to(0xa1, IDR) + byte_to(0xf0, ISR) + wait_clear(4, ISR) +   // repeated START
              copy_byte(ISR, 0x20a4) +
              copy_byte(IDR, 0x20a0) + wait_clear(4, ISR) +                                 // starts the first byte
              byte_to(0x08, ICR) +                                                          // no acknowledge for the last
              copy_byte(IDR, 0x20a1) + wait_clear(4, ISR) +                                 // first byte; starts the second
              byte_to(0xd0, ISR) + wait_clear(5, ISR) + copy_byte(IDR, 0x20a2) + STOP);
    part.reset();
    equal("i2c read: reached STOP", part.run_to_stop(), 1);
    equal("i2c read: a START and a repeated START", part.slave.starts, 2);
    equal("i2c read: one STOP, none at the repeated START", part.slave.stops, 1);
    equal("i2c read: both address bytes", part.slave.addressed.size() == 2 ?
          uint32_t(part.slave.addressed[0] << 8 | part.slave.addressed[1]) : 0xffffffff, 0xa0a1);
    equal("i2c read: the sub-address was written", part.slave.written.size() == 1 ? part.slave.written[0] : 0xffff, 0x07);
    equal("i2c read: a read address makes the master a receiver", part.memory[0x20a4], 0xa0);
    equal("i2c read: first byte", part.memory[0x20a1], 0x11);
    equal("i2c read: second byte", part.memory[0x20a2], 0x22);
    equal("i2c read: two bytes were clocked", part.slave.acks.size(), 2);
    equal("i2c read: the first acknowledged, the last not", part.slave.acks.size() == 2 ?
          uint32_t(part.slave.acks[0] << 1 | part.slave.acks[1]) : 0xff, 1);
}

// No slave answers $C0: LRB is one. The interrupt comes at the end of the
// byte through PICR1's I2C level.
void i2c_absent_and_interrupt() {
    Part part;
    part.vector(61, 0x1200);               // level 5 on-chip autovector
    part.load(ENTRY, byte_to(0x01, ICCR) + byte_to(0x0c, ICR) + byte_to(0x50, PICR1) + byte_to(0xc0, IDR) +
              mask(0x2000) + byte_to(0xf0, ISR) + SPIN);
    part.load(0x1200, count(0x20b4) + copy_byte(ISR, 0x20b0) + copy_byte(IDR, 0x20b2) + copy_byte(ISR, 0x20b1) + RTE);
    part.reset();
    for (int n = 0; n < 4000; ++n) part.clock();
    equal("i2c interrupt: served once at level 5", part.word(0x20b4), 1);
    equal("i2c absent slave: PIN zero and LRB one", part.memory[0x20b0], 0xe1);
    equal("i2c: an access to IDR sets PIN", part.memory[0x20b1], 0xf1);
}

// The bits the data sheet fixes in the DMA registers, and the null register.
void dma_registers() {
    Part part;
    part.load(ENTRY, byte_to(0xff, DCR) + byte_to(0xff, OCR) + byte_to(0xff, SCR) + byte_to(0x0f, CCR) +
              byte_to(0xff, DCR + CH2) + byte_to(0xff, SCR + CH2) + long_to(0xff123456, MAC) +
              long_to(0xff654321, DAC + CH2) + word_to(0xabcd, MTC) +
              copy_byte(DCR, 0x2200) + copy_byte(OCR, 0x2201) + copy_byte(SCR, 0x2202) + copy_byte(CCR, 0x2203) +
              copy_byte(DCR + CH2, 0x2204) + copy_byte(SCR + CH2, 0x2205) + copy_byte(CPR, 0x2206) +
              copy_byte(CPR + CH2, 0x2207) + copy_byte(CSR + 2, 0x2208) + copy_byte(CSR + 0x80, 0x2209) +
              copy_long(MAC, 0x220c) + copy_long(DAC + CH2, 0x2210) + copy_long(DAC, 0x2214) +
              copy_word(MTC, 0x2218) + copy_word(CSR, 0x221a) + STOP);
    part.reset();
    equal("dma registers: reached STOP", part.run_to_stop(), 1);
    equal("dma: DCR1 holds ERM and DT, bit 11 follows the operand size", part.memory[0x2200], 0xb8);
    equal("dma: OCR holds D and OS, bit 1 reads one", part.memory[0x2201], 0xb2);
    equal("dma: SCR1 is fixed", part.memory[0x2202], 0x04);
    equal("dma: CCR reads SO and SA as zero", part.memory[0x2203], 0x0f);
    equal("dma: DCR2 holds DS", part.memory[0x2204], 0xb8);
    equal("dma: SCR2 holds the counter controls", part.memory[0x2205], 0x0f);
    equal("dma: CPR1 is $00", part.memory[0x2206], 0x00);
    equal("dma: CPR2 is $01", part.memory[0x2207], 0x01);
    equal("dma: a reserved location reads ones", part.memory[0x2208], 0xff);
    equal("dma: a reserved channel reads ones", part.memory[0x2209], 0xff);
    equal("dma: the memory address counter has 24 bits", uint32_t(part.word(0x220c) << 16 | part.word(0x220e)), 0x00123456);
    equal("dma: the device address counter has 24 bits", uint32_t(part.word(0x2210) << 16 | part.word(0x2212)), 0x00654321);
    equal("dma: channel 1 has no device address counter", uint32_t(part.word(0x2214) << 16 | part.word(0x2216)), 0xffffffff);
    equal("dma: the transfer counter has 16 bits", part.word(0x2218), 0xabcd);
    equal("dma: status and error are zero after reset", part.word(0x221a), 0x0000);
    equal("dma: nothing reached the bus", part.on_chip_range, 0);
}

// Channel 1, burst, words from the device to memory, with the interrupt at
// the end and RDYN holding the first cycle off.
void dma_burst_to_memory() {
    Part part;
    part.vector(60, 0x1200);               // level 4 on-chip autovector
    part.device[0].out = {0x1111, 0x2222, 0x3333, 0x4444, 0x5555};
    part.req_n[0] = false;
    part.rdy_n = true;
    part.each_clock = [](Part &p) { if (p.clocks == 3000) p.rdy_n = false; };
    part.load(ENTRY, byte_to(0x30, DCR) + byte_to(0x90, OCR) + word_to(4, MTC) + long_to(0x3000, MAC) + mask(0x2000) +
              byte_to(0x8c, CCR) + wait_clear(3, CSR) + copy_word(MTC, 0x2222) + copy_long(MAC, 0x2224) +
              Words{0x4e71, 0x4e71} + copy_byte(CSR, 0x2220) + STOP);
    part.load(0x1200, count(0x2228) + copy_byte(CSR, 0x2221) + byte_to(0x80, CSR) + RTE);
    part.reset();
    equal("dma burst: reached STOP", part.run_to_stop(), 1);
    equal("dma burst: four cycles", part.dma.size(), 4);
    bool right = part.dma.size() == 4;
    for (size_t n = 0; right && n < 4; ++n) {
        const Cycle &c = part.dma[n];
        right = c.addr == 0x3000 + 2 * n && c.we && c.word && c.channel == 0 && c.done == (n == 3) &&
                part.word(0x3000 + 2 * n) == 0x1111 * (n + 1);
    }
    equal("dma burst: memory writes at the counter, acknowledged to device 1, DONE on the last", right, 1);
    equal("dma burst: the fifth word was not taken", part.device[0].sent, 4);
    equal("dma burst: nothing before RDYN", !part.dma.empty() && part.dma[0].clock >= 3000, 1);
    equal("dma burst: a burst is not divided by the CPU", !part.dma.empty() && part.dma.back().clock - part.dma[0].clock < 12, 1);
    equal("dma burst: COC alone at the end", part.memory[0x2221], 0x80);
    equal("dma burst: the counter is zero", part.word(0x2222), 0);
    equal("dma burst: the address counter is past the last word", part.word(0x2226), 0x3008);
    equal("dma burst: one interrupt at the CCR's level, gone when COC is cleared", part.word(0x2228), 1);
    equal("dma burst: the handler cleared COC", part.memory[0x2220], 0x00);
    equal("dma: bus requests held still", part.unstable, 0);
}

// Channel 2 single-address, cycle steal, bytes from memory to the device;
// then the same with SCR2 holding the address still.
void dma_steal_to_device() {
    for (int fixed = 0; fixed < 2; ++fixed) {
        Part part;
        part.memory[0x3100] = 0xa1;
        part.memory[0x3101] = 0xa2;
        part.memory[0x3102] = 0xa3;
        part.each_clock = [](Part &p) { p.req_n[1] = p.clocks % 40 != 0; };
        part.load(ENTRY, byte_to(0xb0, DCR + CH2) + byte_to(0x00, OCR + CH2) + byte_to(fixed ? 0x00 : 0x04, SCR + CH2) +
                  word_to(3, MTC + CH2) + long_to(0x3100, MAC + CH2) + byte_to(0x80, CCR + CH2) +
                  copy_byte(CSR + CH2, 0x2230) + wait_bit(7, CSR + CH2) + copy_long(MAC + CH2, 0x2234) + STOP);
        part.reset();
        const std::string name = fixed ? "dma steal, address held: " : "dma steal: ";
        equal(name + "reached STOP", part.run_to_stop(), 1);
        equal(name + "active after the start", part.memory[0x2230], 0x08);
        const std::vector<uint16_t> want = fixed ? std::vector<uint16_t>{0xa1, 0xa1, 0xa1} : std::vector<uint16_t>{0xa1, 0xa2, 0xa3};
        equal(name + "the device was given the bytes", part.device[1].in == want, 1);
        bool apart = part.dma.size() == 3;
        for (size_t n = 0; apart && n < 3; ++n)
            apart = part.dma[n].channel == 1 && !part.dma[n].we && !part.dma[n].word &&
                    (n == 0 || part.dma[n].clock - part.dma[n - 1].clock >= 30);
        equal(name + "one cycle for each request, acknowledged to device 2", apart, 1);
        equal(name + "the address counter", part.word(0x2236), fixed ? 0x3100 : 0x3103);
    }
}

// A device that gives RDYN three clocks after it sees its acknowledge.
void dma_ready_after_acknowledge() {
    Part part;
    part.device[0].out = {7, 8, 9};
    part.req_n[0] = false;
    part.rdy_after = 3;
    part.load(ENTRY, byte_to(0x30, DCR) + byte_to(0x90, OCR) + word_to(3, MTC) + long_to(0x3000, MAC) +
              byte_to(0x80, CCR) + wait_bit(7, CSR) + STOP);
    part.reset();
    equal("dma ready: reached STOP", part.run_to_stop(), 1);
    equal("dma ready: the words were moved", part.word(0x3000) == 7 && part.word(0x3002) == 8 && part.word(0x3004) == 9, 1);
    equal("dma ready: the acknowledge came first and waited", part.longest_acknowledge >= 4, 1);
    equal("dma ready: bus requests held still", part.unstable, 0);
}

// The device ends the operation with DONEN on its second operand.
void dma_device_done() {
    Part part;
    part.device[0].out = {1, 2, 3, 4, 5};
    part.device[0].done_at = 1;
    part.req_n[0] = false;
    part.load(ENTRY, byte_to(0x30, DCR) + byte_to(0x90, OCR) + word_to(5, MTC) + long_to(0x3000, MAC) +
              byte_to(0x80, CCR) + wait_bit(7, CSR) + copy_byte(CSR, 0x2240) + copy_word(MTC, 0x2242) + STOP);
    part.reset();
    equal("dma device done: reached STOP", part.run_to_stop(), 1);
    equal("dma device done: COC and NDT", part.memory[0x2240], 0xa0);
    equal("dma device done: the operand under DONEN was moved", part.device[0].sent, 2);
    equal("dma device done: three were left", part.word(0x2242), 3);
}

// Both channels asked at once, again and again: channel 1 goes first.
void dma_priority() {
    Part part;
    part.device[0].out = {10, 11, 12};
    part.device[1].out = {20, 21, 22};
    part.each_clock = [](Part &p) { p.req_n[0] = p.req_n[1] = p.clocks % 50 != 0; };
    part.load(ENTRY, byte_to(0xb0, DCR) + byte_to(0x90, OCR) + word_to(3, MTC) + long_to(0x3000, MAC) +
              byte_to(0xb0, DCR + CH2) + byte_to(0x90, OCR + CH2) + byte_to(0x04, SCR + CH2) + word_to(3, MTC + CH2) +
              long_to(0x3040, MAC + CH2) + byte_to(0x80, CCR + CH2) + byte_to(0x80, CCR) +
              wait_bit(7, CSR + CH2) + STOP);
    part.reset();
    equal("dma priority: reached STOP", part.run_to_stop(), 1);
    bool order = part.dma.size() == 6;
    for (size_t n = 0; order && n < 6; ++n) order = part.dma[n].channel == int(n & 1);
    equal("dma priority: channel 1 before channel 2 each time", order, 1);
    equal("dma priority: both moved their words", part.word(0x3004) == 12 && part.word(0x3044) == 22, 1);
}

// A bus error on the third word: the operation stops with the counters at
// the cycle that failed.
void dma_bus_error() {
    Part part;
    part.req_n[0] = false;
    part.bus_error_at = 0x3204;
    part.poke16(0x3200, 0x0101);
    part.poke16(0x3202, 0x0202);
    part.load(ENTRY, byte_to(0x30, DCR) + byte_to(0x10, OCR) + word_to(4, MTC) + long_to(0x3200, MAC) +
              byte_to(0x80, CCR) + wait_bit(7, CSR) + copy_word(CSR, 0x2250) + copy_word(MTC, 0x2252) +
              copy_long(MAC, 0x2254) + byte_to(0x10, CSR) + copy_word(CSR, 0x2258) + STOP);
    part.reset();
    equal("dma bus error: reached STOP", part.run_to_stop(), 1);
    equal("dma bus error: COC and ERR, memory-side code", part.word(0x2250), 0x9009);
    equal("dma bus error: two were moved", part.device[0].in == std::vector<uint16_t>({0x0101, 0x0202}), 1);
    equal("dma bus error: the counter has what was not moved", part.word(0x2252), 2);
    equal("dma bus error: the address counter is at the fault", part.word(0x2256), 0x3204);
    equal("dma bus error: clearing ERR clears the error register", part.word(0x2258), 0x8000);
    equal("dma bus error: the failed cycle was the last", part.dma.size() == 3 && part.dma[2].error, 1);
}

// Software abort, a start with the status not cleared, and the clear.
void dma_abort_and_timing() {
    Part part;
    part.load(ENTRY, byte_to(0xb0, DCR) + word_to(4, MTC) + byte_to(0x10, CCR) + copy_word(CSR, 0x2260) +
              byte_to(0x80, CCR) + copy_word(CSR, 0x2262) + byte_to(0x10, CCR) + copy_word(CSR, 0x2264) +
              byte_to(0x80, CCR) + copy_word(CSR, 0x2266) + byte_to(0xff, CSR) + copy_word(CSR, 0x2268) +
              byte_to(0x80, CCR) + copy_word(CSR, 0x226a) + byte_to(0x90, CCR) + copy_word(CSR, 0x226c) + STOP);
    part.reset();
    equal("dma abort: reached STOP", part.run_to_stop(), 1);
    equal("dma abort: nothing to abort", part.word(0x2260), 0x0000);
    equal("dma abort: active after the start", part.word(0x2262), 0x0800);
    equal("dma abort: COC and ERR with the abort code", part.word(0x2264), 0x9011);
    equal("dma timing error: a start with the status set", part.word(0x2266), 0x9002);
    equal("dma: writing ones clears the status and the error", part.word(0x2268), 0x0000);
    equal("dma: active again", part.word(0x226a), 0x0800);
    equal("dma abort: SA with SO aborts", part.word(0x226c), 0x9011);
    equal("dma abort: no cycle ran", part.dma.size(), 0);
}

// Channel 2 dual-address: words between two memory addresses; a word in
// two bytes from an 8-bit device; and a bus error on the device's side.
void dma_dual_address() {
    {
        Part part;
        part.req_n[1] = false;
        for (int n = 0; n < 3; ++n) part.poke16(0x3300 + 2 * n, uint16_t(0xc001 + n));
        part.load(ENTRY, byte_to(0x08, DCR + CH2) + byte_to(0x10, OCR + CH2) + byte_to(0x05, SCR + CH2) +
                  word_to(3, MTC + CH2) + long_to(0x3300, MAC + CH2) + long_to(0x3400, DAC + CH2) +
                  byte_to(0x80, CCR + CH2) + wait_bit(7, CSR + CH2) + copy_byte(CSR + CH2, 0x2270) +
                  copy_long(MAC + CH2, 0x2274) + copy_long(DAC + CH2, 0x2278) + STOP);
        part.reset();
        equal("dma dual: reached STOP", part.run_to_stop(), 1);
        equal("dma dual: the words were copied", part.word(0x3400) == 0xc001 && part.word(0x3402) == 0xc002 &&
              part.word(0x3404) == 0xc003 && part.word(0x3406) == 0, 1);
        bool pairs = part.dma.size() == 6;
        for (size_t n = 0; pairs && n < 6; ++n)
            pairs = part.dma[n].channel == -1 && part.dma[n].we == bool(n & 1) && part.dma[n].done == (n == 5);
        equal("dma dual: a read and a write each, no device acknowledge, DONE on the last write", pairs, 1);
        equal("dma dual: COC alone", part.memory[0x2270], 0x80);
        equal("dma dual: both counters stepped", part.word(0x2276) == 0x3306 && part.word(0x227a) == 0x3406, 1);
    }
    {
        Part part;
        part.req_n[1] = false;
        const uint8_t bytes[4] = {0x12, 0x34, 0x56, 0x78};
        for (int n = 0; n < 4; ++n) part.memory[0x3500 + 2 * n] = bytes[n];
        part.load(ENTRY, byte_to(0x00, DCR + CH2) + byte_to(0x90, OCR + CH2) + byte_to(0x05, SCR + CH2) +
                  word_to(2, MTC + CH2) + long_to(0x3600, MAC + CH2) + long_to(0x3500, DAC + CH2) +
                  byte_to(0x80, CCR + CH2) + wait_bit(7, CSR + CH2) + copy_long(DAC + CH2, 0x2280) + STOP);
        part.reset();
        equal("dma dual, 8-bit device: reached STOP", part.run_to_stop(), 1);
        equal("dma dual, 8-bit device: two bytes make each word", uint32_t(part.word(0x3600) << 16 | part.word(0x3602)), 0x12345678);
        equal("dma dual, 8-bit device: the device address steps by two a byte", part.word(0x2282), 0x3508);
        equal("dma dual, 8-bit device: three cycles a word", part.dma.size(), 6);
    }
    {
        Part part;
        part.req_n[1] = false;
        part.poke16(0x3700, 0xabcd);
        part.poke16(0x3702, 0xef01);
        part.load(ENTRY, byte_to(0x00, DCR + CH2) + byte_to(0x10, OCR + CH2) + byte_to(0x05, SCR + CH2) +
                  word_to(2, MTC + CH2) + long_to(0x3700, MAC + CH2) + long_to(0x3800, DAC + CH2) +
                  byte_to(0x80, CCR + CH2) + wait_bit(7, CSR + CH2) + STOP);
        part.reset();
        equal("dma dual, to an 8-bit device: reached STOP", part.run_to_stop(), 1);
        equal("dma dual, to an 8-bit device: each word leaves high byte first",
              uint32_t(part.memory[0x3800] << 24 | part.memory[0x3802] << 16 | part.memory[0x3804] << 8 | part.memory[0x3806]),
              0xabcdef01);
        equal("dma dual, to an 8-bit device: nothing between the bytes", part.memory[0x3801] | part.memory[0x3803], 0);
    }
    {
        Part part;
        part.req_n[1] = false;
        part.bus_error_at = 0x3400;
        part.load(ENTRY, byte_to(0x08, DCR + CH2) + byte_to(0x10, OCR + CH2) + byte_to(0x05, SCR + CH2) +
                  word_to(3, MTC + CH2) + long_to(0x3300, MAC + CH2) + long_to(0x3400, DAC + CH2) +
                  byte_to(0x80, CCR + CH2) + wait_bit(7, CSR + CH2) + copy_word(CSR + CH2, 0x2290) + STOP);
        part.reset();
        equal("dma dual bus error: reached STOP", part.run_to_stop(), 1);
        equal("dma dual bus error: the device-side code", part.word(0x2290), 0x900a);
    }
}

// A CPU loop that sums memory and does a TAS each time round, with channel 1
// stealing cycles at every phase against it and the bus answering late. The
// sum is what it is without DMA, the device's words arrive whole, and no DMA
// cycle falls between a TAS's read and its write.
void dma_under_the_cpu() {
    const Words loop = Words{0x41f9} + address(0x4000) + Words{0x7000, 0x323c, 0x01ff,
                             0xd058,                                    // ADD.W (A0)+,D0
                             0x4af9} + address(0x5000) +                // TAS $5000
                       Words{0x51c9, 0xfff6,                            // DBRA D1 to the ADD
                             0x33c0} + address(0x2100) + STOP;
    uint16_t sum = 0;
    unsigned splits = 0, unstable = 0, wrong = 0, moved = 0;
    bool finished = true, summed = true, counted = true;
    for (unsigned waits = 0; waits < 3; ++waits)
        for (unsigned period = 7; period < 14; ++period) {
            Part part;
            part.wait_states = waits;
            sum = 0;
            for (unsigned n = 0; n < 512; ++n) {
                part.poke16(0x4000 + 2 * n, uint16_t(n * 0x9e37 + 5));
                sum = uint16_t(sum + n * 0x9e37 + 5);
            }
            for (unsigned n = 0; n < 4096; ++n) part.device[0].out.push_back(uint16_t(3 * n + 1));
            part.each_clock = [period](Part &p) { p.req_n[0] = p.clocks % period != 0; };
            part.load(ENTRY, byte_to(0xb0, DCR) + byte_to(0x90, OCR) + word_to(4096, MTC) + long_to(0x6000, MAC) +
                      byte_to(0x80, CCR) + loop);
            part.reset();
            finished = finished && part.run_to_stop(400000);
            summed = summed && part.word(0x2100) == sum && part.memory[0x5000] == 0x80;
            splits += part.split;
            unstable += part.unstable;
            const size_t sent = part.device[0].sent;
            moved += unsigned(sent);
            counted = counted && sent == part.dma.size() && sent > 100;
            for (size_t n = 0; n < sent; ++n) wrong += part.word(0x6000 + 2 * uint32_t(n)) != uint16_t(3 * n + 1);
        }
    equal("dma under the CPU: every run reached STOP", finished, 1);
    equal("dma under the CPU: the CPU's sum and TAS are as without DMA", summed, 1);
    equal("dma under the CPU: cycles were stolen in every run", counted, 1);
    equal("dma under the CPU: every stolen word is in memory", wrong, 0);
    equal("dma under the CPU: no TAS was divided", splits, 0);
    equal("dma under the CPU: bus requests held still", unstable, 0);
    std::printf("dma under the CPU: %u words stolen over 21 runs\n", moved);
}

// Normal mode at 1200 baud: the bench reads the transmitted frame with
// 4096 ticks to the bit, and sends one that raises the receiver's interrupt.
void uart_pins() {
    Part part;
    part.vector(58, 0x1200);               // level 2 on-chip autovector
    part.load(ENTRY, byte_to(0x01, UMR) + byte_to(0x33, UCSR) + byte_to(0x20, PICR2) + byte_to(0x05, UCR) +
              byte_to(0x53, UTHR) +
              mask(0x2000) + SPIN);
    part.load(0x1200, copy_byte(URHR, 0x2040) + count(0x2042) + RTE);
    part.reset();
    constexpr unsigned BIT = 4096;
    // Transmit: find the start bit, then sample the middle of the ten bits.
    part.run(100000, [&] { return !part.top.txd; });
    unsigned frame = 0;
    for (unsigned n = 0; n < BIT / 2; ++n) part.clock();
    for (unsigned bit = 0; bit < 10; ++bit) {
        frame |= unsigned(part.top.txd) << bit;
        for (unsigned n = 0; n < BIT; ++n) part.clock();
    }
    equal("uart: start, $53 low bit first, stop, at 4096 ticks a bit", frame, 0x200 | 0x53 << 1);
    // Receive $C3.
    const unsigned send = 0x200 | 0xc3 << 1;
    for (unsigned bit = 0; bit < 10; ++bit) {
        part.top.rxd = send >> bit & 1;
        for (unsigned n = 0; n < BIT; ++n) part.clock();
    }
    part.run(2000, [&] { return part.word(0x2042) == 1; });
    equal("uart: the receiver's interrupt was served once", part.word(0x2042), 1);
    equal("uart: the received character", part.memory[0x2040], 0xc3);
}

// INT1N programmed to level 7: one interrupt for each falling edge, at
// mask 7, through on-chip autovector 63.
void latched_level_seven() {
    Part part;
    part.vector(63, 0x1200);
    part.load(ENTRY, byte_to(0x70, LIR) + SPIN);
    part.load(0x1200, count(0x2050) + RTE);
    part.reset();
    for (int n = 0; n < 200; ++n) part.clock();
    part.top.int1_n = 0;
    for (int n = 0; n < 2000; ++n) part.clock();
    equal("INT1N held low at level 7 is served once", part.word(0x2050), 1);
    part.top.int1_n = 1;
    for (int n = 0; n < 20; ++n) part.clock();
    part.top.int1_n = 0;
    for (int n = 0; n < 2000; ++n) part.clock();
    equal("a second falling edge is served", part.word(0x2050), 2);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    timer_interrupt();
    pin_before_chip();
    timer_modes();
    user_state();
    uart_loopback();
    uart_framing();
    uart_parity_error();
    uart_transmit_interrupt();
    reset_instruction();
    i2c_write();
    i2c_read();
    i2c_absent_and_interrupt();
    dma_registers();
    dma_burst_to_memory();
    dma_steal_to_device();
    dma_ready_after_acknowledge();
    dma_device_done();
    dma_priority();
    dma_bus_error();
    dma_abort_and_timing();
    dma_dual_address();
    dma_under_the_cpu();
    uart_pins();
    latched_level_seven();
    std::printf(failures ? "fes_68070: %d failures\n" : "fes_68070: PASS\n", failures);
    return failures ? 1 : 0;
}
