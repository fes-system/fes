// Untimed BAR write replay. All timing, including vblank, is generated
// locally. A prefix is explicit and counted before repeat expansion.
#include "bench.hpp"
#include <charconv>
#include <filesystem>
#include <iostream>

void selftest();

static unsigned number(const std::string& value) {
    unsigned n = 0;
    auto end = value.data() + value.size();
    auto result = std::from_chars(value.data(), end, n);
    check(result.ec == std::errc{} && result.ptr == end, "invalid number: " + value);
    return n;
}

int main(int argc, char** argv) try {
    if (argc == 1) {
        selftest();
        return 0;
    }
    std::string path, image;
    unsigned limit = 0, buffer = 0;
    bool explicit_buffer = false;
    bool fifo = false;
    for (int i = 1; i < argc; ++i) {
        const std::string flag = argv[i];
        auto arg = [&]() {
            check(++i < argc, "missing argument for " + flag);
            return std::string(argv[i]);
        };
        if (flag == "--trace") path = arg();
        else if (flag == "--fifo-only") fifo = true;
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
    check(!path.empty() && buffer <= 1 && (!fifo || image.empty()) && (!explicit_buffer || !image.empty()),
          "usage: --trace FILE [--records N] [--fifo-only | --image FILE.ppm [--buffer 0|1]]");
    if (!image.empty() && std::filesystem::exists(image))
        check(!std::filesystem::equivalent(path, image), "image would overwrite the input trace");
    std::ifstream in(path, std::ios::binary);
    check(in.good(), "could not open capture " + path);
    auto trace = read_capture(in, limit, fifo);
    Bench baseline(fifo), stalled(fifo);
    baseline.run(trace.writes, false);
    baseline.require_success(trace.writes);
    if (!fifo) verify_pixels(trace.writes, baseline);
    stalled.run(trace.writes, true);
    stalled.require_success(trace.writes);
    check(baseline.ram.fb == stalled.ram.fb && baseline.ram.texture == stalled.ram.texture &&
          baseline.ram.beats == stalled.ram.beats && baseline.uploads == stalled.uploads &&
          baseline.ram.tex_reads == stalled.ram.tex_reads && baseline.ram.dst_reads == stalled.ram.dst_reads &&
          baseline.ram.pixels == stalled.ram.pixels && baseline.front() == stalled.front(),
          "stalled replay differs from baseline");
    if (!image.empty()) stalled.image(image, explicit_buffer ? buffer : stalled.front());
    std::cout << (fifo ? "FIFO" : "DRAW")
              << " records=" << (limit ? limit : trace.records) << "/" << trace.records
              << " writes=" << stalled.issued << "/" << trace.total
              << " fifo_peak=" << stalled.high_water << " host_stalls=" << stalled.host_stalls;
    if (!fifo) std::cout << " triangles=" << stalled.triangles << " fills=" << stalled.fills
                         << " uploads=" << stalled.uploads << " upload_beats=" << stalled.ram.upload_beats
                         << " tex_reads=" << stalled.ram.tex_reads
                         << " dst_reads=" << stalled.ram.dst_reads
                         << " beats=" << stalled.ram.beats << " pixel_writes=" << stalled.ram.pixels
                         << " mem_stalls=" << stalled.ram.stalls << " displayed=" << stalled.front();
    std::cout << " cycles=" << baseline.cycles << "/" << stalled.cycles << " PASS\n";
    return 0;
} catch (const std::exception& e) {
    std::cerr << "FAIL " << e.what() << "\n";
    return 1;
}
