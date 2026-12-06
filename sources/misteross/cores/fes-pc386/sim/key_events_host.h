// SPDX-License-Identifier: MIT
// The host's side of fes.keyboard.events, as mister-packages
// docs/computer-io.md ("Key events") states it, for the pc386 benches: the
// keys that are down (desired), the keys the core has accepted as down
// (reported), and the queued events not yet counted delivered or dropped.
#pragma once
#include <cstdint>
#include <deque>

struct KeyEventsHost {
    static constexpr uint16_t ACCEPTED = 0x8000, QUEUED = 0x4000;
    struct Event {
        uint8_t code;
        bool press;
    };
    bool desired[256] = {}, reported[256] = {};
    std::deque<Event> unsettled;
    unsigned delivered = 0, dropped = 0;
    uint64_t accepted = 0, refused = 0, undone = 0;

    static bool modifier(unsigned code) { return code >= 0xe0 && code <= 0xe7; }
    // The next event of the difference: other keys' releases, modifiers'
    // releases, modifiers' presses, other keys' presses, each in code order.
    bool next(Event &event) const {
        for (unsigned pass = 0; pass < 4; ++pass)
            for (unsigned code = 0; code < 256; ++code) {
                const bool press = pass >= 2;
                if (modifier(code) != (pass == 1 || pass == 2)) continue;
                if (desired[code] == press && reported[code] != press) {
                    event = {uint8_t(code), press};
                    return true;
                }
            }
        return false;
    }
    bool settled() const {
        Event event;
        return !next(event) && unsettled.empty();
    }
    void counts(uint16_t status) {
        unsigned done = ((status & 0x3f) - delivered) & 63, lost = (((status >> 8) & 0x3f) - dropped) & 63;
        delivered = status & 0x3f;
        dropped = (status >> 8) & 0x3f;
        for (; done && !unsettled.empty(); --done) unsettled.pop_front();
        for (; lost && !unsettled.empty(); --lost) {
            reported[unsettled.back().code] = !unsettled.back().press;
            unsettled.pop_back();
            ++undone;
        }
    }
    // Execution Hold: the core has nothing queued and both counts are zero.
    void hold() {
        for (bool &key : reported) key = false;
        unsettled.clear();
        delivered = dropped = 0;
    }
    // The answer to an event that next() gave and the host sent.
    void finish(const Event &event, uint16_t status) {
        counts(status);
        if (status & ACCEPTED) {
            reported[event.code] = event.press;
            if (status & QUEUED) unsettled.push_back(event);
            ++accepted;
        } else ++refused;
    }
    // One step: send(code, press) is KeyboardEvent and poll() KeyboardStatus,
    // each returning the status word.
    template <typename Send, typename Poll> void step(Send send, Poll poll) {
        Event event;
        if (next(event)) finish(event, send(event.code, event.press));
        else if (!unsettled.empty()) counts(poll());
    }
};
