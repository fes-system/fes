// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_hc05i8_host against the MC68HC05i8's section 10, with the interrupt
// bits paired as the CDI 490's ROM uses them.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_hc05i8_host.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <string>

namespace {

int failures = 0;

void equal(const std::string &name, uint32_t got, uint32_t want) {
    if (got == want) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: got %08x, want %08x\n", name.c_str(), got, want);
        ++failures;
    }
}

constexpr unsigned WRITE = 0, READ = 4, STATUS = 8, ISR = 12, IMR = 13, MODE = 14;
constexpr unsigned ROR = 0x80, RRDY = 0x40, RFULL = 0x20, REMTY = 0x10, TOR = 0x08, TRDY = 0x04, TFULL = 0x02, TEMTY = 0x01;

struct Part {
    Vcdi_hc05i8_host top;
    void clock() {
        top.eval();
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
    }
    Part() {
        top.reset = 1;
        clock();
        top.reset = 0;
    }
    uint8_t access(unsigned rs, bool we, uint8_t data = 0) {
        top.cs = 1;
        top.we = we;
        top.rs = rs;
        top.wdata = data;
        unsigned waited = 0;
        do { clock(); ++waited; } while (!top.ack && waited < 8);
        if (!top.ack) { std::printf("FAIL no acknowledge at register %u\n", rs); ++failures; }
        const uint8_t got = top.rdata;
        top.cs = 0;
        top.we = 0;
        clock();
        return got;
    }
    uint8_t read(unsigned rs) { return access(rs, false); }
    void write(unsigned rs, uint8_t data) { access(rs, true, data); }
    void mcu_send(unsigned ch, uint8_t data) {
        top.mcu_wdata[ch] = data;
        top.mcu_send = 1u << ch;
        clock();
        top.mcu_send = 0;
    }
    uint8_t mcu_take(unsigned ch) {
        top.eval();
        const uint8_t got = top.mcu_rdata[ch];
        top.mcu_take = 1u << ch;
        clock();
        top.mcu_take = 0;
        return got;
    }
};

void reset_state() {
    Part part;
    bool ok = true;
    for (unsigned ch = 0; ch < 4; ++ch) ok = ok && part.read(STATUS + ch) == (REMTY | TEMTY);
    equal("reset: every status is both FIFOs empty", ok, 1);
    equal("reset: ISRH", part.read(ISR), 0);
    equal("reset: IMRH", part.read(IMR), 0);
    equal("reset: MRH", part.read(MODE), 0);
    part.write(WRITE + 1, 0x55);
    equal("disabled: a write is not taken", part.read(STATUS + 1), REMTY | TEMTY);
    part.mcu_send(1, 0x66);
    equal("disabled: a read gives ones and takes nothing", part.read(READ + 1), 0xff);
    equal("disabled: the byte is still there", part.read(STATUS + 1) & RRDY, RRDY);
}

// Each channel in each direction: order kept, the status bits at one, three
// and four bytes, and a fifth byte lost with the overrun flag.
void fifos() {
    for (unsigned ch = 0; ch < 4; ++ch) {
        Part part;
        const std::string name = "channel " + std::to_string(ch);
        part.write(MODE, 0x0f);
        part.write(WRITE + ch, 0x10);
        equal(name + ": one byte down is TRDY", part.read(STATUS + ch), REMTY | TRDY);
        equal(name + ": the microcontroller sees it", part.top.mcu_ready, 1u << ch);
        for (uint8_t b : {0x11, 0x12}) part.write(WRITE + ch, b);
        equal(name + ": three bytes down are not full", part.read(STATUS + ch), REMTY | TRDY);
        part.write(WRITE + ch, 0x13);
        equal(name + ": four are TFULL", part.read(STATUS + ch), REMTY | TRDY | TFULL);
        part.write(WRITE + ch, 0x14);
        equal(name + ": a fifth sets TOR", part.read(STATUS + ch), REMTY | TOR | TRDY | TFULL);
        equal(name + ": reading the status cleared TOR", part.read(STATUS + ch), REMTY | TRDY | TFULL);
        bool order = true;
        for (uint8_t b : {0x10, 0x11, 0x12, 0x13}) order = order && part.mcu_take(ch) == b;
        equal(name + ": the four arrive in order, the fifth was lost", order && part.top.mcu_ready == 0, 1);
        equal(name + ": and the status is empty again", part.read(STATUS + ch), REMTY | TEMTY);

        for (uint8_t b : {0x20, 0x21, 0x22, 0x23}) part.mcu_send(ch, b);
        equal(name + ": four bytes up are RRDY and RFULL", part.read(STATUS + ch), RRDY | RFULL | TEMTY);
        equal(name + ": the microcontroller sees full", part.top.mcu_full, 1u << ch);
        part.mcu_send(ch, 0x24);
        equal(name + ": a fifth sets ROR", part.read(STATUS + ch), ROR | RRDY | RFULL | TEMTY);
        part.top.mcu_status_read = 1u << ch;
        part.clock();
        part.top.mcu_status_read = 0;
        equal(name + ": the microcontroller's status read clears it", part.read(STATUS + ch), RRDY | RFULL | TEMTY);
        order = true;
        for (uint8_t b : {0x20, 0x21, 0x22, 0x23}) order = order && part.read(READ + ch) == b;
        equal(name + ": the host reads them in order", order, 1);
        equal(name + ": the microcontroller sees them gone", part.top.mcu_sent, 0xf);
        equal(name + ": an empty read repeats the last byte", part.read(READ + ch), 0x23);
        equal(name + ": the other channels saw nothing", part.read(STATUS + ((ch + 1) & 3)), REMTY | TEMTY);
    }
}

void interrupts() {
    for (unsigned ch = 0; ch < 4; ++ch) {
        Part part;
        const std::string name = "channel " + std::to_string(ch);
        const unsigned receive = 2u << (2 * ch), transmit = 1u << (2 * ch);
        part.write(MODE, 0x8f);                // IMOD: on ready
        part.mcu_send(ch, 0x31);
        equal(name + ": its receive bit in ISRH with IMOD set", part.read(ISR), receive);
        equal(name + ": no request while it is masked", part.top.irq, 0);
        part.write(IMR, 0xff);
        equal(name + ": the host sets only its receive masks", part.read(IMR), 0xaa);
        equal(name + ": the request", part.top.irq, 1);
        part.write(IMR, uint8_t(~receive));
        equal(name + ": not with its own mask clear", part.top.irq, 0);
        part.write(IMR, uint8_t(receive));
        part.read(READ + ch);
        equal(name + ": reading the byte ends the request", part.top.irq, 0);
        equal(name + ": and clears the bit", part.read(ISR), 0);

        part.write(MODE, 0x0f);                // IMOD clear: on full
        for (uint8_t b : {1, 2, 3}) part.mcu_send(ch, b);
        equal(name + ": three bytes do not set it with IMOD clear", part.read(ISR), 0);
        part.mcu_send(ch, 4);
        equal(name + ": the fourth does", part.read(ISR), receive);

        part.write(WRITE + ch, 0x40);
        equal(name + ": no transmit bit until the FIFO is full, the microcontroller's IMOD clear", part.read(ISR) & transmit, 0);
        part.top.mcu_imod = 1;
        equal(name + ": the transmit bit with its IMOD set", part.read(ISR) & transmit, transmit);
        part.top.mcu_mask = 1u << ch;
        equal(name + ": its mask shows as the transmit mask", part.read(IMR), receive | transmit);
    }
    Part part;
    part.write(MODE, 0x8f);
    part.write(WRITE + 2, 0x50);
    part.mcu_send(3, 0x51);
    part.write(MODE, 0xcf);                    // FCLR
    equal("FCLR: the FIFOs are emptied", part.read(STATUS + 2) == (REMTY | TEMTY) && part.read(STATUS + 3) == (REMTY | TEMTY), 1);
    equal("FCLR: the mode register keeps its bits", part.read(MODE), 0xcf);
    part.write(MODE, 0x8f);
    part.mcu_send(3, 0x52);
    equal("FCLR: cleared, the channel works again", part.read(READ + 3), 0x52);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    reset_state();
    fifos();
    interrupts();
    std::printf(failures ? "cdi_hc05i8_host: %d failures\n" : "cdi_hc05i8_host: PASS\n", failures);
    return failures ? 1 : 0;
}
