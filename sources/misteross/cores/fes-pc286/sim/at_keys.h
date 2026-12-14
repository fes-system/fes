// SPDX-License-Identifier: MIT
#pragma once

#include <charconv>
#include <cstdint>
#include <deque>
#include <fstream>
#include <sstream>
#include <stdexcept>
#include <string>
#include <string_view>

// Offer USB HID usages directly to pc386_key_events. The keyboard controller
// generates and paces the scan codes, including extended keys and breaks.
class AtKeys {
public:
    // A letter can carry the USB boot keyboard modifier byte above
    // the usage. Each make and break still goes through the 8042.
    void QueueUsage(uint16_t code) {
        if (!Supported(code)) throw std::runtime_error("unsupported AT keyboard event");
        const uint8_t modifier = code >> 8 == 1 ? 0xe0 : 0xe1;
        if (code > 0xff) ready.push_back({modifier, true});
        ready.push_back({uint8_t(code), true});
        ready.push_back({uint8_t(code), false});
        if (code > 0xff) ready.push_back({modifier, false});
    }

    void Queue(std::string_view ascii) {
        for (char c : ascii) {
            if (c >= 'A' && c <= 'Z') c = char(c - 'A' + 'a');
            constexpr std::string_view keys = "abcdefghijklmnopqrstuvwxyz1234567890\r";
            const auto pos = keys.find(c);
            if (pos != keys.npos) QueueUsage(uint8_t(0x04 + pos));
            else if (c == ' ') QueueUsage(0x2c);
            else if (c == '\\') QueueUsage(0x31);
            else if (c == '.') QueueUsage(0x37);
            else throw std::runtime_error("unsupported character in AT keyboard command");
        }
    }

    // Both board benches run ATVGA.COM. Keep left Alt held until the
    // guest has checked its shift flags, regardless of controller pacing.
    void QueueVideoShortcuts() {
        QueueUsage(0x3d);   // F4
        QueueUsage(0x4f);   // Right
        QueueUsage(0x0116); // Ctrl+S
        QueueUsage(0x0216); // Shift+S
        QueueUsage(0x16);   // s
        ready.push_back({0xe2, true});
        QueueUsage(0x09);   // Alt+F
    }

    void QueueAltHandoff() {
        ready.push_back({0xe6, true});  // Right Alt down
        ready.push_back({0xe2, false}); // Left Alt up
        QueueUsage(0x3d);               // Alt+F4
        QueueUsage(0x1e);               // Alt+1
        ready.push_back({0xe6, false});
        QueueUsage(0x09);               // f
    }

    // Each line gives a decimal clock relative to the runner's chosen origin
    // and a hex HID usage. Simultaneous key taps keep their file order.
    void ReadScript(const std::string &filename, uint64_t budget) {
        if (filename.empty()) return;
        std::ifstream input(filename);
        if (!input) throw std::runtime_error("cannot open keyboard script " + filename);
        std::string line;
        unsigned number = 0;
        std::deque<Tap> taps;
        while (std::getline(input, line)) {
            ++number;
            std::istringstream row(line.substr(0, line.find('#')));
            std::string time, key, extra;
            if (!(row >> time)) continue;
            uint64_t clock, usage;
            if (!(row >> key) || row >> extra || !Parse(time, 10, clock) || !Parse(key, 16, usage) ||
                !Supported(usage) || (!taps.empty() && clock < taps.back().clock))
                throw std::runtime_error(filename + ":" + std::to_string(number) +
                                         ": expected ordered guest clock and supported hex HID key");
            taps.push_back({clock, uint16_t(usage)});
        }
        if (input.bad()) throw std::runtime_error("cannot read keyboard script " + filename);
        if (!taps.empty() && taps.back().clock >= budget)
            throw std::runtime_error("keyboard script extends beyond the requested clocks");
        scheduled.swap(taps);
    }

    void Poll(uint64_t guest_clock) {
        while (!scheduled.empty() && scheduled.front().clock <= guest_clock) {
            QueueUsage(scheduled.front().usage);
            scheduled.pop_front();
        }
    }

    bool Finished() const { return scheduled.empty() && ready.empty(); }
    bool Valid() const { return !ready.empty(); }
    bool Press() const { return Valid() && ready.front().press; }
    uint8_t Code() const { return Valid() ? ready.front().usage : 0; }

    // Advance only after a rising edge with key_event_valid && key_event_accept.
    void Accepted() {
        if (!Valid()) throw std::logic_error("accepted an absent AT keyboard event");
        ready.pop_front();
    }

private:
    struct Tap {
        uint64_t clock;
        uint16_t usage;
    };
    struct Event {
        uint8_t usage;
        bool press;
    };
    std::deque<Tap> scheduled;
    std::deque<Event> ready;

    static bool Parse(std::string_view text, int base, uint64_t &value) {
        const auto end = text.data() + text.size();
        const auto result = std::from_chars(text.data(), end, value, base);
        return result.ec == std::errc{} && result.ptr == end;
    }

    static bool Supported(uint64_t usage) {
        if (usage >> 8 == 1 || usage >> 8 == 2)
            return uint8_t(usage) >= 0x04 && uint8_t(usage) <= 0x1d;
        // pc386_kbc.sv, set2(). Pause (48h) has no break sequence.
        return (usage >= 0x04 && usage <= 0x73 && usage != 0x48) ||
               usage == 0x7f || (usage >= 0xe0 && usage <= 0xe7);
    }
};
