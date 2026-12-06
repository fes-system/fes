// Standard Dreamcast controller on the framed Maple endpoint of port A.
#pragma once

#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <string_view>

class BiosMaplePad {
    static constexpr uint32_t function = 0x01000000;
    const char* input_;
    const bool trace_polls_ = std::getenv("BIOS_MAPLE_TRACE") != nullptr;
    uint32_t header_ = 0;
    unsigned request_words_ = 0;
    std::array<uint32_t, 29> reply_{};
    unsigned pos_ = 0, size_ = 0;
    unsigned previous_buttons_ = 0x10000;
    bool enumerated_ = false;

    void begin_reply(unsigned code, unsigned words) {
        reply_[0] = (words << 24) | 0x00200000 | code;
        pos_ = 0;
        size_ = words + 1;
    }

    void device_info() {
        begin_reply(5, 28);
        reply_[1] = function;
        reply_[2] = 0xfe060f00;
        reply_[3] = reply_[4] = 0;
        std::array<uint8_t, 96> info;
        info.fill(' ');
        info[0] = 0xff;
        info[1] = 0;
        constexpr std::string_view name = "Dreamcast Controller";
        constexpr std::string_view license = "Produced By or Under License From SEGA ENTERPRISES,LTD.";
        std::copy(name.begin(), name.end(), info.begin() + 2);
        std::copy(license.begin(), license.end(), info.begin() + 32);
        info[92] = 0xae; info[93] = 1;
        info[94] = 0xf4; info[95] = 1;
        for (unsigned i = 0; i < info.size(); i += 4)
            reply_[5+i/4] = uint32_t(info[i]) | (uint32_t(info[i+1]) << 8) |
                             (uint32_t(info[i+2]) << 16) | (uint32_t(info[i+3]) << 24);
    }

public:
    template<class Archive> void checkpoint(Archive& a) {
        a(header_, request_words_, reply_, pos_, size_, previous_buttons_, enumerated_);
    }
    explicit BiosMaplePad(const char* input) : input_(input) {}

    template<class System> void drive(System& cpu) const {
        cpu.maple_rx_valid = pos_ < size_;
        cpu.maple_rx_last = pos_ < size_ && pos_ + 1 == size_;
        cpu.maple_rx_data = pos_ < size_ ? reply_[pos_] : 0;
    }

    // Sample handshakes once at the system bus rising edge. The next reply
    // word stays on the port until the DMA can accept it.
    template<class System> bool accept(const System& cpu, unsigned frames) {
        if (!input_) return true;
        if (cpu.maple_cancel) {
            request_words_ = pos_ = size_ = 0;
            return true;
        }
        if (cpu.maple_rx_valid && cpu.maple_rx_ready) ++pos_;
        if (!cpu.maple_tx_valid || !cpu.maple_tx_ready || cpu.maple_tx_operation || cpu.maple_port)
            return true;
        if (request_words_++ == 0) header_ = cpu.maple_tx_data;
        if (!cpu.maple_tx_last) return true;
        const unsigned words = request_words_;
        request_words_ = 0;
        if (((header_ >> 8) & 0xffff) != 0x20 || words != 1 + (header_ >> 24)) return true;
        switch (header_ & 0xff) {
        case 1:
            device_info();
            if (!enumerated_) std::printf("Maple A controller DEVINFO after frame %u\n", frames);
            enumerated_ = true;
            break;
        case 9: {
            if (words != 2 || cpu.maple_tx_data != function) {
                begin_reply(0xfe, 0);
                break;
            }
            unsigned buttons;
            std::ifstream file(input_);
            if (!(file >> std::hex >> buttons) || buttons > 0xffff) {
                std::fprintf(stderr, "Expected a 16-bit hex button mask in %s\n", input_);
                return false;
            }
            begin_reply(8, 3);
            reply_[1] = function;
            reply_[2] = 0xffff ^ buttons;
            reply_[3] = 0x80808080;
            if (trace_polls_ || buttons != previous_buttons_)
                std::printf("Maple A GETCOND after frame %u: buttons %04x, reply %08x\n", frames, buttons, reply_[2]);
            previous_buttons_ = buttons;
            break;
        }
        case 3: case 4: begin_reply(7, 0); break;
        default: begin_reply(0xfd, 0); break;
        }
        return true;
    }
};
