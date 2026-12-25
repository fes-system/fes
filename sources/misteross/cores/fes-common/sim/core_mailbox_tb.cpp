// SPDX-License-Identifier: GPL-2.0-or-later
// Replays one scenario of fes-core-v2/exchanges.json against fes_core_mailbox.
#include "Vfes_core_mailbox.h"
#include "verilated.h"

#include <cstdint>
#include <cstdlib>
#include <fstream>
#include <iostream>
#include <regex>
#include <sstream>
#include <string>
#include <vector>

namespace {

[[noreturn]] void fail(const std::string& message) {
    std::cerr << "fes.core mailbox: " << message << '\n';
    std::exit(EXIT_FAILURE);
}

void require(bool condition, const std::string& message) {
    if (!condition) fail(message);
}

struct Exchange {
    std::string name;
    uint32_t gpo0, gpo1, gpi, data;
    uint32_t opcode, index, argument, error;
};

}  // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    require(argc >= 3, "usage: fixture.json scenario-index");
    std::ifstream stream(argv[1]);
    require(bool(stream), "cannot open fixture");
    std::ostringstream text;
    text << stream.rdbuf();
    const std::string json = text.str();
    const int scenario = std::atoi(argv[2]);

    std::vector<size_t> starts;
    for (size_t at = json.find("\"exchanges\""); at != std::string::npos;
         at = json.find("\"exchanges\"", at + 1))
        starts.push_back(at);
    require(starts.size() >= 2 && scenario >= 0 && scenario < int(starts.size()), "invalid fixture scenario");
    const size_t begin = starts[scenario];
    const size_t end = scenario + 1 < int(starts.size()) ? starts[scenario + 1] : json.size();
    const std::string body = json.substr(begin, end - begin);

    const std::regex row(
        R"re(\{\s*"name":\s*"([^"]+)",\s*"opcode":\s*(\d+),\s*"index":\s*(\d+),\s*"argument":\s*(\d+),\s*"gpo":\s*\[\s*(\d+),\s*(\d+)\s*\],\s*"gpi":\s*(\d+),\s*"error":\s*(\d+),\s*"data":\s*(\d+)\s*\})re");
    std::vector<Exchange> exchanges;
    for (auto it = std::sregex_iterator(body.begin(), body.end(), row); it != std::sregex_iterator(); ++it) {
        const auto& m = *it;
        exchanges.push_back({m[1], uint32_t(std::stoul(m[5])), uint32_t(std::stoul(m[6])),
                             uint32_t(std::stoul(m[7])), uint32_t(std::stoul(m[9])),
                             uint32_t(std::stoul(m[2])), uint32_t(std::stoul(m[3])),
                             uint32_t(std::stoul(m[4])), uint32_t(std::stoul(m[8]))});
    }
    require(!exchanges.empty(), "empty fixture scenario");

    std::smatch match;
    require(std::regex_search(json, match, std::regex("\"build_id\":\\s*\"([0-9a-f]{32})\"")),
            "fixture lacks build id");
    const std::string build = match[1];

    Vfes_core_mailbox dut;
    for (int word = 0; word < 4; ++word)
        dut.build_id[3 - word] = uint32_t(std::stoul(build.substr(word * 8, 8), nullptr, 16));
    dut.clk = 0;
    dut.reset = 1;
    dut.gpo = 0;
    dut.video_ready = 1;
    dut.video_interlaced = 0;
    dut.aux_response_valid = 0;
    dut.aux_response_error = 0;
    dut.aux_response_data = 0;
    dut.eval();
    for (int i = 0; i < 4; ++i) {
        dut.clk = 1; dut.eval();
        dut.clk = 0; dut.eval();
    }
    dut.reset = 0;
    for (int i = 0; i < 4; ++i) {
        dut.clk = 1; dut.eval();
        dut.clk = 0; dut.eval();
    }

    auto tick = [&]() {
        dut.clk = 1; dut.eval();
        dut.clk = 0; dut.eval();
    };

    for (const auto& ex : exchanges) {
        dut.gpo = ex.gpo0;
        tick();
        tick();
        dut.gpo = ex.gpo1;
        bool settled = false;
        const uint32_t want_ack = ex.gpi & 0x00800000u;
        for (int i = 0; i < 16; ++i) {
            tick();
            if ((dut.gpi & 0x00800000u) == want_ack) {
                settled = true;
                break;
            }
        }
        require(settled, ex.name + ": ACK did not settle");
        if (dut.gpi != ex.gpi) {
            std::ostringstream oss;
            oss << ex.name << ": gpi=0x" << std::hex << dut.gpi << " want=0x" << ex.gpi;
            fail(oss.str());
        }
    }
    std::cout << "fes.core mailbox scenario " << scenario << ": " << exchanges.size() << " exchanges PASS\n";
    return 0;
}
