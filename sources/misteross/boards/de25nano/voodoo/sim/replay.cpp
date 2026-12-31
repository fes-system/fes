// Untimed BAR write replay. All timing, including vblank, is generated
// locally. A prefix is explicit and counted before repeat expansion.
#include "bench.hpp"
#include <charconv>
#include <filesystem>
#include <iomanip>
#include <iostream>

void selftest();

static unsigned number(const std::string& value) {
    unsigned n = 0;
    auto end = value.data() + value.size();
    auto result = std::from_chars(value.data(), end, n);
    check(result.ec == std::errc{} && result.ptr == end, "invalid number: " + value);
    return n;
}

static std::string pack_rom(const Stream& stream) {
    check(stream.size() <= 8192, "short replay ROM holds at most 8192 expanded writes");
    std::ostringstream out;
    out << std::hex << std::setfill('0');
    for (auto w : stream) out << std::setw(6) << w.addr << std::setw(8) << w.data << '\n';
    return out.str();
}

int main(int argc, char** argv) try {
    if (argc == 1) {
        Verilated::commandArgs(argc, argv);
        selftest();
        return 0;
    }
    std::string path, image, rom_in, rom_out;
    unsigned limit = 0, buffer = 0;
    bool explicit_buffer = false;
    bool fifo = false, bar = false;
    for (int i = 1; i < argc; ++i) {
        const std::string flag = argv[i];
        auto arg = [&]() {
            check(++i < argc, "missing argument for " + flag);
            return std::string(argv[i]);
        };
        if (flag == "--trace" || flag == "--bar") {
            check(path.empty(),"multiple capture inputs");
            bar = flag == "--bar";
            path = arg();
        }
        else if (flag == "--fifo-only") fifo = true;
        else if (flag == "--rom-in") rom_in = arg();
        else if (flag == "--rom-out") rom_out = arg();
        else if (flag == "--records") {
            limit = number(arg());
            check(limit > 0, "empty prefix");
        } else if (flag == "--image") image = arg();
        else if (flag == "--buffer") {
            buffer = number(arg());
            explicit_buffer = true;
        }
        else throw std::runtime_error("unknown flag " + flag);
    }
    bool rom = !rom_in.empty() || !rom_out.empty();
    check(!bar || (limit && !rom && image.empty()), "use --bar FILE --records N [--fifo-only]");
    check(!path.empty() && buffer <= 1 && (!fifo || (image.empty() && !rom)) &&
          (!explicit_buffer || !image.empty()) && (rom_in.empty() || rom_out.empty()) &&
          (rom_out.empty() || image.empty()),
          "usage: --trace FILE [--records N] [--fifo-only | --rom-out FILE.hex | "
          "[--rom-in FILE.hex] [--image FILE.ppm [--buffer 0|1]]]");
    for (const auto& dest : {image, rom_out})
        if (!dest.empty() && std::filesystem::exists(dest))
            check(!std::filesystem::equivalent(path, dest), "output would overwrite the input trace");
    if (!rom_in.empty() && !image.empty() && std::filesystem::exists(image))
        check(!std::filesystem::equivalent(rom_in, image), "image would overwrite the ROM");
    std::ifstream in(path, std::ios::binary);
    check(in.good(), "could not open capture " + path);
    auto trace = bar ? read_bar(in, limit) : read_capture(in, limit, fifo);
    auto words = rom ? pack_rom(trace.writes) : std::string();
    if (!rom_in.empty()) {
        std::ifstream src(rom_in, std::ios::binary);
        std::string content(words.size(), '\0');
        check(src.read(content.data(), content.size()) && src.peek() == EOF && !src.bad() &&
              content == words, "ROM does not match the capture");
    }
    const std::string config = "+sst1_rom=" + rom_in;
    const char* args[] = {argv[0], config.c_str()};
    Verilated::commandArgs(rom_in.empty() ? 1 : 2, args);
    Bench baseline(fifo), stalled(fifo, rom_in.empty() ? 0 : trace.writes.size());
    if (bar && !fifo) replay_bar(trace.writes,baseline,false);
    else {
        baseline.run(trace.writes, false);
        baseline.require_success(trace.writes);
        if (!fifo) verify_pixels(trace.writes, baseline);
    }
    if (!rom_in.empty()) {
        // Start, interrupt a blocked transfer and restart from word zero.
        stalled.dut.memory_ready = 0;
        for (int i = 0; i < 8; ++i) stalled.tick(trace.writes, false, false, true, 0);
        check(stalled.offering && !stalled.accepted, "ROM ignored calibration");
        stalled.reset();
    }
    if (bar && !fifo) replay_bar(trace.writes,stalled,true);
    else {
        stalled.run(trace.writes, true);
        stalled.require_success(trace.writes);
    }
    check(baseline.ram.fb == stalled.ram.fb && baseline.ram.texture == stalled.ram.texture &&
          baseline.ram.beats == stalled.ram.beats && baseline.uploads == stalled.uploads &&
          baseline.ram.tex_reads == stalled.ram.tex_reads && baseline.ram.dst_reads == stalled.ram.dst_reads &&
          baseline.ram.pixels == stalled.ram.pixels && baseline.front() == stalled.front(),
          "stalled replay differs from baseline");
    if (!image.empty()) stalled.image(image, explicit_buffer ? buffer : stalled.front());
    if (!rom_out.empty()) {
        std::ofstream out(rom_out, std::ios::binary);
        out << words;
        out.close();
        check(out.good(), "could not write ROM " + rom_out);
    }
    std::cout << (fifo ? "FIFO" : rom_in.empty() ? "DRAW" : "ROM")
              << " records=" << (limit ? limit : trace.records) << "/" << trace.records
              << " writes=" << stalled.issued << "/" << trace.total
              << " fifo_peak=" << stalled.high_water << " host_stalls=" << stalled.host_stalls;
    if (bar && !fifo) std::cout << " swaps=" << stalled.swaps;
    if (!fifo) std::cout << " triangles=" << stalled.triangles << " fills=" << stalled.fills
                         << " uploads=" << stalled.uploads << " upload_beats=" << stalled.ram.upload_beats
                         << " tex_reads=" << stalled.ram.tex_reads
                         << " dst_reads=" << stalled.ram.dst_reads
                         << " beats=" << stalled.ram.beats << " pixel_writes=" << stalled.ram.pixels
                         << " paired=" << stalled.ram.paired << " z_ahead=" << stalled.z_ahead << " z_early=" << stalled.z_early
                         << " colour_runs=" << stalled.ram.colour_runs << " depth_runs=" << stalled.ram.depth_runs
                         << " ar_during_write=" << stalled.ram.ar_during_write
                         << " w_during_read=" << stalled.ram.w_during_read
                         << " write_bursts=" << stalled.ram.bursts << " full_bursts=" << stalled.ram.full_bursts
                         << " mem_stalls=" << stalled.ram.stalls << " displayed=" << stalled.front();
    std::cout << " cycles=" << baseline.cycles << "/" << stalled.cycles << " PASS\n";
    return 0;
} catch (const std::exception& e) {
    std::cerr << "FAIL " << e.what() << "\n";
    return 1;
}
