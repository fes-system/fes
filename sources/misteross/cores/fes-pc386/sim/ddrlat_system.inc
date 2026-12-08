// SPDX-License-Identifier: MIT
// system_tb's members for the DDR port 0 latency probe (pc386_ddrlat_cpu in the
// CPU's place; boards/de25nano/pc386/ddrlat_sim.py builds it with
// FES_PC386_DDRLAT). The bench counts for itself what the probe counts, from
// the clocks at which it sees the probe's own port move (ddrlat_probe.vlt),
// window by window, and writes its counts as JSON beside the disk the probe
// wrote, for de25_ddrlat_decode.py's records to be compared with. It also
// counts, at the arbiter's port 0 (w0, past the window's guard), the clocks
// from a command's first presentation to its first beat: the probe's first-beat
// latency less the guard's registers.
struct DdrlatBurst {
    uint64_t taken;
    unsigned beats, left;
    uint64_t last_beat;
};
struct DdrlatHistogram {
    std::array<uint32_t, 256> bins{};
    uint64_t count = 0, sum = 0;
    uint32_t minimum = 0xffffffffu, maximum = 0;
    void add(uint64_t value) {
        ++bins[std::min<uint64_t>(value, 255)];
        ++count;
        sum += value;
        minimum = std::min<uint32_t>(minimum, uint32_t(value));
        maximum = std::max<uint32_t>(maximum, uint32_t(value));
    }
};
struct DdrlatWindow {
    uint32_t window = 0;
    unsigned beats_per_read = 0;
    uint64_t commands = 0, beats = 0, nonzero = 0, strays = 0;
    std::array<DdrlatHistogram, 6> histograms;   // first, gap2, gap3, gap4, total, stall
    DdrlatHistogram w0_first;                    // at the arbiter's port 0, from first presentation
};
std::vector<DdrlatWindow> ddrlat_windows;
DdrlatWindow ddrlat_now;
std::deque<DdrlatBurst> ddrlat_owed, ddrlat_w0_owed;
uint64_t ddrlat_stall = 0, ddrlat_w0_presented = 0, ddrlat_taken_total = 0;
bool ddrlat_w0_waiting = false, ddrlat_started = false;
uint32_t ddrlat_window = 0;

// Before each rising edge, with the DDR models' outputs settled through the
// window: what that edge will see.
void ddrlat_sample() {
    top.eval();
    const auto *root = top.rootp;
    const uint32_t window_now = root->pc386_de25_sim__DOT__system__DOT__cpu__DOT__lat_window;
    if (!ddrlat_started) { ddrlat_started = true; ddrlat_window = window_now; }
    if (window_now != ddrlat_window) {
        ddrlat_now.window = ddrlat_window;
        ddrlat_windows.push_back(ddrlat_now);
        ddrlat_now = DdrlatWindow{};
        ddrlat_stall = 0;
        ddrlat_window = window_now;
    }
    const bool read = root->pc386_de25_sim__DOT__system__DOT__cpu__DOT__ddr_read;
    const bool wait = root->pc386_de25_sim__DOT__system__DOT__cpu__DOT__ddr_waitrequest;
    const bool valid = root->pc386_de25_sim__DOT__system__DOT__cpu__DOT__ddr_readdatavalid;
    const unsigned burst = root->pc386_de25_sim__DOT__system__DOT__cpu__DOT__ddr_burstcount;
    if (valid) {
        if (ddrlat_owed.empty()) ++ddrlat_now.strays;
        else {
            DdrlatBurst &head = ddrlat_owed.front();
            const unsigned index = head.beats - head.left;   // 0 the first beat
            if (index == 0) ddrlat_now.histograms[0].add(cycles - head.taken);
            else if (index < 4) ddrlat_now.histograms[index].add(cycles - head.last_beat);
            head.last_beat = cycles;
            ++ddrlat_now.beats;
            const auto &data = root->pc386_de25_sim__DOT__system__DOT__cpu__DOT__ddr_readdata;
            ddrlat_now.nonzero += (data[0] | data[1] | data[2] | data[3]) != 0;
            if (--head.left == 0) {
                if (head.beats != 1) ddrlat_now.histograms[4].add(cycles - head.taken);
                ddrlat_owed.pop_front();
            }
        }
    }
    if (read && wait) ++ddrlat_stall;
    if (read && !wait) {
        ddrlat_now.histograms[5].add(ddrlat_stall);
        ddrlat_stall = 0;
        ++ddrlat_now.commands;
        ++ddrlat_taken_total;
        ddrlat_now.beats_per_read = burst;
        ddrlat_owed.push_back({cycles, burst, burst, 0});
    }
    const bool w0_read = root->pc386_de25_sim__DOT__w0_read;
    const bool w0_wait = root->pc386_de25_sim__DOT__w0_waitrequest;
    const bool w0_valid = root->pc386_de25_sim__DOT__w0_readdatavalid;
    const unsigned w0_burst = root->pc386_de25_sim__DOT__w0_burstcount;
    if (w0_valid && !ddrlat_w0_owed.empty()) {
        DdrlatBurst &head = ddrlat_w0_owed.front();
        if (head.left == head.beats) ddrlat_now.w0_first.add(cycles - head.taken);
        if (--head.left == 0) ddrlat_w0_owed.pop_front();
    }
    if (w0_read && !ddrlat_w0_waiting) { ddrlat_w0_waiting = true; ddrlat_w0_presented = cycles; }
    if (w0_read && !w0_wait) {
        ddrlat_w0_owed.push_back({ddrlat_w0_presented, w0_burst, w0_burst, 0});
        ddrlat_w0_waiting = false;
    }
}

// In watch()'s place: the probe retires once a record, and its vector counts
// the records the drive refused.
void ddrlat_watch() {
    const uint64_t records = status(0) >> 32;
    if (records != retired) {
        retired = records;
        std::printf("DDRLAT record %llu at %llu\n", (unsigned long long)records, (unsigned long long)cycles);
    }
    if ((status(1) >> 24) & 0xff) reason = "ddrlat-refused";
    else if (records >= ddrlat_options.windows) reason = "ddrlat-recorded";
}

static void ddrlat_json(std::ofstream &out, const char *name, const DdrlatHistogram &h, bool last = false) {
    out << "   \"" << name << "\": {\"count\": " << h.count << ", \"sum\": " << h.sum << ", \"min\": "
        << (h.count ? std::to_string(h.minimum) : "null") << ", \"max\": "
        << (h.count ? std::to_string(h.maximum) : "null") << ", \"bins\": [";
    for (unsigned n = 0; n < 256; ++n) out << (n ? "," : "") << h.bins[n];
    out << "]}" << (last ? "\n" : ",\n");
}

// The runtime's Stop, as stop() does it: the disk frozen and saved, then Hold,
// which must drain the window with the probe's reads in flight. Then the
// probe must issue nothing while held and start again when released.
void ddrlat_stop() {
    exchange(OP_DISK_CONTROL, 0, FREEZE);
    exchange(OP_DISK_INFO, 7, 0);
    exchange(OP_DISK_CONTROL, 0, SAVED);
    exchange(OP_EXECUTION, 0, 0);
    wait_window_drain();
    check(true, "Stop holds and drains the DE25 window with the probe's reads in flight");
    uint64_t taken = ddrlat_taken_total;
    for (unsigned n = 0; n < 4096; ++n) clock();
    check(ddrlat_taken_total == taken && ddrlat_owed.empty() && top.window_drained,
          "the held probe issues no read");
    exchange(OP_EXECUTION, 0, 1);
    for (unsigned n = 0; n < 4096; ++n) clock();
    check(ddrlat_taken_total > taken, "the released probe reads again");
    exchange(OP_EXECUTION, 0, 0);
    wait_window_drain();

    std::ofstream disk(ddrlat_options.image, std::ios::binary);
    disk.write(reinterpret_cast<const char *>(paged_image.data()), std::streamsize(paged_image.size()));
    disk.close();
    if (!disk) throw std::runtime_error("cannot write " + ddrlat_options.image);
    std::ofstream out(ddrlat_options.expected);
    static const char *const names[6] = {"first", "gap2", "gap3", "gap4", "total", "stall"};
    out << "{\"windows\": [\n";
    for (size_t n = 0; n < ddrlat_windows.size(); ++n) {
        const DdrlatWindow &w = ddrlat_windows[n];
        out << " {\"window\": " << w.window << ", \"beats_per_read\": " << w.beats_per_read << ", \"commands\": "
            << w.commands << ", \"beats\": " << w.beats << ", \"nonzero_beats\": " << w.nonzero
            << ", \"stray_beats\": " << w.strays << ",\n  \"histograms\": {\n";
        for (unsigned h = 0; h < 6; ++h) ddrlat_json(out, names[h], w.histograms[h], h == 5);
        out << "  },\n  \"w0\": {\n";
        ddrlat_json(out, "first_from_presentation", w.w0_first, true);
        out << "  }}" << (n + 1 == ddrlat_windows.size() ? "\n" : ",\n");
    }
    out << "]}\n";
    out.close();
    if (!out) throw std::runtime_error("cannot write " + ddrlat_options.expected);
    std::printf("DDRLAT windows=%zu image=%s expected=%s\n", ddrlat_windows.size(), ddrlat_options.image.c_str(),
                ddrlat_options.expected.c_str());
    reason = "ddrlat-finished";
}
