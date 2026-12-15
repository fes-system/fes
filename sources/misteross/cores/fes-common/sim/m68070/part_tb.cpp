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

struct Part {
    Slave slave;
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
        top.eval();
        if (top.bus_req) {
            top.bus_ack = 1;
            const uint32_t a = top.bus_addr;
            if (top.bus_fc == 7) {
                ++acknowledges[(a >> 1) & 7];
                top.bus_avec = 1;
            } else {
                if ((a >> 30) == 2) ++on_chip_range;
                if (top.bus_we) {
                    if (top.bus_word) poke16(a, top.bus_wdata);
                    else memory[wrap(a)] = uint8_t(top.bus_wdata);
                } else top.bus_rdata = top.bus_word ? word(a) : memory[wrap(a)];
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
    part.load(ENTRY, byte_to(0x81, UMR) + byte_to(0x77, UCSR) + copy_byte(USR, 0x2030) + byte_to(0xa5, UTHR) +
              wait_bit(0, USR) +
              copy_byte(USR, 0x2032) + copy_byte(URHR, 0x2034) + copy_byte(USR, 0x2036) +
              copy_byte(UMR, 0x2038) + copy_byte(UCSR, 0x2039) + copy_byte(0x80002017, 0x203a) +
              byte_to(0xff, PICR2) + copy_byte(PICR2, 0x203b) + byte_to(0xff, LIR) + copy_byte(LIR, 0x203c) +
              byte_to(0x05, ICCR) + copy_byte(ICCR, 0x203d) + STOP);
    part.reset();
    bool low = false;
    part.each_clock = [&](Part &p) { if (!p.top.txd) low = true; };
    equal("uart: reached STOP", part.run_to_stop(), 1);
    equal("uart: USR idle is TXEMT, TXRDY and bit 1", part.memory[0x2030], 0x0e);
    // The receiver has the character at the middle of the stop bit, which
    // the transmitter is still sending: TXRDY without TXEMT.
    equal("uart: USR with a character received", part.memory[0x2032], 0x07);
    equal("uart: the character came back", part.memory[0x2034], 0xa5);
    equal("uart: reading URHR clears RXRDY", part.memory[0x2036], 0x06);
    equal("uart: UMR bit 5 reads 1", part.memory[0x2038], 0xa1);
    equal("uart: UCSR bit 3 reads 1", part.memory[0x2039], 0x7f);
    equal("uart: UCR bit 7 reads 1", part.memory[0x203a], 0x80);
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
        part.load(ENTRY, byte_to(uint8_t(0x80 | framing), UMR) + byte_to(0x77, UCSR) + byte_to(0xda, UTHR) +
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
    part.load(ENTRY, byte_to(0x09, UMR) + byte_to(0x77, UCSR) + wait_bit(0, USR) + copy_byte(USR, 0x2032) +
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

// The transmitter asks once when the holding register empties into the
// shift register, not again while it stays empty.
void uart_transmit_interrupt() {
    Part part;
    part.vector(58, 0x1200);
    part.load(ENTRY, byte_to(0x77, UCSR) + byte_to(0x02, PICR2) + mask(0x2000) + Words{0x4e71, 0x4e71, 0x4e71} +
              copy_word(0x2042, 0x2044) + byte_to(0x41, UTHR) + SPIN);
    part.load(0x1200, count(0x2042) + RTE);
    part.reset();
    for (int n = 0; n < 6000; ++n) part.clock();
    equal("uart transmit: no request before a character is written", part.word(0x2044), 0);
    equal("uart transmit: one request after it", part.word(0x2042), 1);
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

// Normal mode at 1200 baud: the bench reads the transmitted frame with
// 4096 ticks to the bit, and sends one that raises the receiver's interrupt.
void uart_pins() {
    Part part;
    part.vector(58, 0x1200);               // level 2 on-chip autovector
    part.load(ENTRY, byte_to(0x01, UMR) + byte_to(0x33, UCSR) + byte_to(0x20, PICR2) + byte_to(0x53, UTHR) +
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
    uart_pins();
    latched_level_seven();
    std::printf(failures ? "fes_68070: %d failures\n" : "fes_68070: PASS\n", failures);
    return failures ? 1 : 0;
}
