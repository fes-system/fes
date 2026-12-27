#include "gdrom_hps_registers.h"

#include <cassert>
#include <map>
#include <vector>

namespace {
using mister::Error;
using de25dreamcast::MediaRegisters;

struct Bus : mister::native::Mmio {
    std::map<uint32_t, uint32_t> words;
    std::vector<uint32_t> writes;

    Error Read32(uint32_t address, uint32_t* value) override {
        *value = words.at(address);
        return {};
    }
    Error Write32(uint32_t address, uint32_t value) override {
        writes.push_back(address);
        words[address] = value;
        return {};
    }
};

void rejected(Bus& bus) {
    try {
        MediaRegisters regs(bus);
        regs.trace(0x99);
        assert(false);
    } catch (const std::runtime_error&) {
        assert(bus.writes.empty());
    }
}

void sample(Bus& bus, uint32_t mailbox) {
    bus.words[mailbox] = 0x44434731; // DCG1
    bus.words[mailbox + 0x30] = 0x4c544d31; // LTM1
    MediaRegisters regs(bus);
    assert(regs.trace(0x99) == 0x4c544d31);
    assert(bus.writes.size() == 1 && bus.writes[0] == mailbox + 0x2c);
    assert(bus.words.at(mailbox + 0x2c) == 0x99);
}
}

int main() {
    Bus direct;
    direct.words[0x20010400] = 0;
    rejected(direct);
    sample(direct, 0x20010400);

    Bus window;
    window.words[0x20010400] = 0x44325748; // D2WH
    window.words[0x20010404] = 0x20000;
    rejected(window);
    window.words[0x20010404] = 0x10000;
    window.words[0x20010440] = 0;
    rejected(window);
    sample(window, 0x20010440);
}
