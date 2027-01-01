// Feed captured bus words to the RTL ingress without decoding TA parameters.
#include "Vfes_holly_frame.h"

#include <algorithm>
#include <cstdint>
#include <cstring>
#include <string>
#include <fstream>
#include <iostream>
#include <stdexcept>
#include <vector>

namespace {
constexpr unsigned width = 640, height = 480;
constexpr uint32_t vram_base = 0x04000000, vram_size = 8 * 1024 * 1024;

std::vector<uint8_t> vram(vram_size);
unsigned clocks = 0;
uint32_t linear_word(unsigned address) {
    return ((address & 0x3ffffc) << 1) | ((address >> 20) & 4);
}
void write_word(unsigned address, uint32_t value) {
    std::memcpy(&vram.at(linear_word(address)), &value, 4);
}
void read_beat(Vfes_holly_frame& renderer, uint32_t offset) {
    if (offset >= vram_size || (offset & 31))
        throw std::runtime_error("Invalid VRAM line address");
    for (unsigned w = 0; w < 8; ++w)
        std::memcpy(&renderer.texture_data[w], &vram.at(offset + w * 4), 4);
}
void tick(Vfes_holly_frame& renderer) {
    // Scene and texture clients share the LPDDR4 read response on DE25.
    renderer.eval();
    const bool texture_read = renderer.texture_valid && renderer.texture_ready;
    renderer.region_snoop = 0;
    renderer.scene_read_hit = 0;
    renderer.scene_ready = ++clocks % 5 != 0 && (!texture_read || renderer.scene_write);
    if (texture_read) read_beat(renderer, renderer.texture_address - vram_base);
    renderer.eval();
    if (renderer.scene_valid && renderer.scene_ready) {
        const uint32_t offset = linear_word(renderer.scene_address);
        if (renderer.scene_write) {
            write_word(renderer.scene_address, renderer.scene_wdata);
            renderer.region_snoop = 1;
            renderer.region_snoop_line = offset >> 5;
        } else {
            read_beat(renderer, offset & ~31u);
            std::memcpy(&renderer.scene_rdata, &vram.at(offset), 4);
        }
        renderer.eval();
    }
    renderer.clk = 1;
    renderer.eval();
    renderer.clk = 0;
    renderer.eval();
}

void palette_entry(Vfes_holly_frame& renderer, unsigned word, uint32_t value) {
    if (word >= 1024) throw std::runtime_error("Invalid palette entry");
    renderer.palette_word = word;
    renderer.palette_data = value;
    renderer.palette_wstrb = 15;
    tick(renderer);
    renderer.palette_wstrb = 0;
}

void fog_entry(Vfes_holly_frame& renderer, unsigned word, uint32_t value) {
    if (word >= 128 || value > 0xffff)
        throw std::runtime_error("Invalid fog table entry");
    renderer.fog_table_word = word;
    renderer.fog_table_data = value;
    renderer.fog_table_wstrb = 3;
    tick(renderer);
    renderer.fog_table_wstrb = 0;
}

// A captured initialization may precede a STARTRENDER for the previous bank.
// Service that render from the saved VRAM while the new TA stream waits.
int replay_scene(Vfes_holly_frame& r, const std::string& prefix, const char* output) {
    std::ifstream events(prefix + ".events");
    if (!events) throw std::runtime_error("Cannot open scene event log");
    events >> std::hex;
    r.frame_ready = 1;
    r.texture_ready = 1;
    unsigned words = 0;
    std::vector<uint16_t> frame(width * height);
    std::vector<bool> seen(frame.size());
    unsigned pixels = 0, renders = 0, completed = 0;
    auto advance = [&] {
        r.eval();
        if (output && r.frame_begin) {
            std::fill(seen.begin(), seen.end(), false);
            pixels = 0;
        }
        if (output && r.frame_valid) {
            const unsigned x = r.frame_x, y = r.frame_y;
            if (x >= width || y >= height || seen[y * width + x])
                throw std::runtime_error("Unexpected or repeated pixel in scene render");
            seen[y * width + x] = true;
            frame[y * width + x] = r.frame_color;
            ++pixels;
        }
        tick(r);
        if (output && r.frame_done) ++completed;
        if (r.fault)
            throw std::runtime_error("Captured Holly fault after " + std::to_string(words) +
                                     " TA words (" + std::to_string(words / 8) + " full packets)");
    };
    uint64_t previous_cycle = 0;
    char tag;
    while (events >> tag) {
        uint64_t cycle = 0;
        uint32_t a,b;
        if (tag != 'S' && tag != 'F' && tag != 'P' && !(events >> cycle))
            throw std::runtime_error("Missing event cycle");
        if (!(events >> a >> b)) throw std::runtime_error("Incomplete scene event");
        if (cycle && previous_cycle) {
            if (cycle < previous_cycle || (cycle-previous_cycle)%2)
                throw std::runtime_error("Invalid scene event timestamp");
            // Live timestamps count SH-4 edges, two per Holly bus cycle.
            for (uint64_t gap = (cycle-previous_cycle)/2; gap > 1; --gap) advance();
        }
        if (cycle) previous_cycle = cycle;
        if (tag == 'S' || tag == 'R') {
            if (a >= 128) throw std::runtime_error("Invalid scene register");
            r.reg_valid = 1;
            r.reg_word = a;
            r.reg_data = b;
            if (a == 8) r.render_context = (b >> 20) & 15;
            if (a == 0x20) r.texture_half_offset = (b >> 2) & 1;
            r.list_init = a == 0x51;
            r.start = a == 5;
            if (r.start) ++renders;
            advance();
            r.reg_valid = r.list_init = r.start = 0;
        } else if (tag == 'P') {
            if (previous_cycle) throw std::runtime_error("Palette must precede timed scene events");
            palette_entry(r, a, b);
        } else if (tag == 'F') {
            if (previous_cycle) throw std::runtime_error("Fog table must precede timed scene events");
            fog_entry(r, a, b);
        } else if (tag == 'T') {
            if (b != (words%8 == 7)) throw std::runtime_error("Unexpected TA word boundary");
            r.eval();
            for (unsigned wait = 0; !r.ta_ready; ++wait) {
                if (wait == 100000000) throw std::runtime_error("Scene ingress timeout");
                advance();
            }
            r.ta_valid = 1;
            r.ta_data = a;
            r.ta_last = b;
            ++words;
            advance();
            r.ta_valid = 0;
        } else throw std::runtime_error("Unknown scene event");
    }
    if (!events.eof()) throw std::runtime_error("Malformed scene event");
    if (output && !renders) throw std::runtime_error("Scene contains no STARTRENDER");
    for (unsigned wait=0; wait<100000000; ++wait) {
        advance();
        if (r.ta_ready && wait >= 32 && (!output || completed == renders)) {
            std::cout << "Accepted " << words << " captured TA words without a fault\n";
            if (output) {
                if (pixels != frame.size())
                    throw std::runtime_error("Incomplete scene render: " + std::to_string(pixels) + " pixels");
                std::ofstream file(output, std::ios::binary);
                if (!file.write(reinterpret_cast<const char*>(frame.data()), frame.size() * sizeof(frame[0])))
                    throw std::runtime_error("Cannot write scene image");
                std::cout << "Rendered " << pixels << " pixels after " << clocks << " replay cycles\n";
            }
            return 0;
        }
    }
    throw std::runtime_error("Scene drain timeout after " + std::to_string(clocks) +
                             " cycles, " + std::to_string(completed) + "/" +
                             std::to_string(renders) + " renders and " + std::to_string(pixels) + " pixels");
}
} // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    const bool snapshot = argc == 4 && std::string(argv[1]) == "--snapshot";
    const bool scene = (argc == 3 || argc == 4) && std::string(argv[1]) == "--scene";
    if (!scene && !snapshot && argc != 2 && argc != 3 && argc != 10 && argc != 11 && argc != 12) {
        std::cerr << "Usage: frame_replay --snapshot capture-prefix frame.rgb565\n       frame_replay --scene capture-prefix [frame.rgb565]\n       frame_replay frame.rgb565 [vram64.bin [isp region ol ol_limit isp_limit next_opb alloc [fb_w_ctrl [pt_alpha_ref]]]] < packets.hex\n";
        return 1;
    }

    try {
        if (argc >= 3) {
            std::ifstream input((scene || snapshot) ? std::string(argv[2])+".vram64" : argv[2], std::ios::binary);
            if (!input.read(reinterpret_cast<char*>(vram.data()), vram.size()) ||
                input.peek() != std::char_traits<char>::eof())
                throw std::runtime_error("Expected an 8 MiB VRAM image in 64-bit aperture order");
        }
        Vfes_holly_frame renderer;
        renderer.clk = 0;
        renderer.reset = 1;
        renderer.ta_reset = 0;
        renderer.isp_reset = 0;
        renderer.region_line_available = 1;
        renderer.region_snoop = 0;
        renderer.region_snoop_line = 0;
        renderer.row_pending = 0;
        renderer.bin_unretired = 0;
        renderer.dual_enable = 0;
        renderer.second_ready = 0;
        renderer.list_init = 0;
        renderer.render_context = 0;
        renderer.start = 0;
        renderer.ta_valid = 0;
        renderer.reg_valid = 0;
        renderer.palette_wstrb = 0;
        renderer.fog_table_word = 0;
        renderer.fog_table_data = 0;
        renderer.fog_table_wstrb = 0;
        renderer.frame_ready = 0;
        renderer.texture_half_offset = 1;
        renderer.texture_invalidate = 0;
        renderer.opb_external_write_pages = 0;
        renderer.texture_write = 0;
        renderer.texture_write_word = 0;
        renderer.texture_write_span = 0;
        renderer.texture_ready = 0;
        for (unsigned w = 0; w < 8; ++w) renderer.texture_data[w] = 0;
        renderer.eval();
        tick(renderer);
        renderer.reset = 0;
        renderer.eval();

        if (scene) return replay_scene(renderer, argv[2], argc == 4 ? argv[3] : nullptr);

        unsigned words = 0;
        auto reg = [&](unsigned word, uint32_t value) {
            renderer.reg_valid=1; renderer.reg_word=word; renderer.reg_data=value;
            tick(renderer); renderer.reg_valid=0;
        };
        if (snapshot) {
            // Restore the captured register and VRAM state at LIST_INIT. Render
            // the already-binned region lists without submitting more TA data.
            std::ifstream events(std::string(argv[2]) + ".events");
            if (!events) throw std::runtime_error("Cannot read snapshot registers");
            char kind;
            unsigned word, value;
            bool has_region = false;
            while (events >> std::hex >> kind && (kind == 'S' || kind == 'F' || kind == 'P')) {
                if (!(events >> word >> value) || (kind != 'P' && word >= 128))
                    throw std::runtime_error("Invalid snapshot register");
                if (kind == 'P') {
                    palette_entry(renderer, word, value);
                    continue;
                }
                if (kind == 'F') {
                    fog_entry(renderer, word, value);
                    continue;
                }
                reg(word, value);
                if (word == 8) renderer.render_context = (value >> 20) & 15;
                if (word == 0x20) renderer.texture_half_offset = (value >> 2) & 1;
                if (word == 0x0b) has_region = true;
            }
            if (!has_region) throw std::runtime_error("Missing snapshot region base");
        } else {
            // Raw TA streams do not carry PVR register writes. A full capture can
            // supply the BIOS layout; packet-only fixtures use a single region per tile.
            uint32_t isp = 0x400000, region = 0x5e0000, ol = 0x580000;
            uint32_t ol_limit = 0x5dffff, isp_limit = 0x57ffff, overflow = 0x5a0000, alloc = 0x303;
            if (argc >= 10) {
                uint32_t* fields[] = {&isp,&region,&ol,&ol_limit,&isp_limit,&overflow,&alloc};
                for (int i=0;i<7;++i) *fields[i] = std::stoul(argv[i+3], nullptr, 0);
            } else {
                for (unsigned tile=0;tile<300;++tile) {
                    unsigned p=region+tile*24;
                    write_word(p, (tile==299 ? 0x80000000 : 0) | ((tile/20)<<8) | ((tile%20)<<2));
                    for (unsigned i=1;i<=5;++i) write_word(p+4*i,0x80000000);
                    write_word(p+4, ol+tile*128);
                    write_word(p+12, ol+(300+tile)*128);
                }
            }
            if (argc >= 11)
                reg(0x12, std::stoul(argv[10], nullptr, 0));
            if (argc == 12)
                reg(0x47, std::stoul(argv[11], nullptr, 0));
            reg(0x49,ol); reg(0x4a,isp); reg(0x4b,ol_limit); reg(0x4c,isp_limit);
            reg(0x59,overflow); reg(0x50,alloc); reg(0x4f,0xe0013);
            reg(0x0b,region); reg(0x1f,1<<21);
            renderer.render_context = isp >> 20;
            renderer.list_init=1; tick(renderer); renderer.list_init=0; renderer.eval();

            std::cin >> std::hex;
            for (uint32_t data; std::cin >> data; ++words) {
                for (unsigned wait = 0; !renderer.ta_ready; ++wait) {
                    if (wait == 1000000 || renderer.fault)
                        throw std::runtime_error("TA input stopped");
                    tick(renderer);
                }
                renderer.ta_valid = 1;
                renderer.ta_data = data;
                renderer.ta_last = words % 8 == 7;
                tick(renderer);
                renderer.ta_valid = 0;
            }
            if (!std::cin.eof() || words % 8 || !words)
                throw std::runtime_error("Expected complete eight-word TA packets");
        }
        renderer.start = 1;
        tick(renderer);
        renderer.start = 0;

        std::vector<uint16_t> frame(width * height);
        std::vector<bool> seen(frame.size(), false);
        unsigned received = 0, elapsed = 0, texture_reads = 0;
        for (; !renderer.frame_done; ++elapsed) {
            if (renderer.fault || elapsed == 100000000)
                throw std::runtime_error("RTL renderer fault or frame timeout");
            renderer.frame_ready = elapsed % 7 != 0;
            renderer.texture_ready = elapsed % 4 != 0;
            if (renderer.texture_valid && renderer.texture_ready) {
                ++texture_reads;
                if (argc < 3)
                    throw std::runtime_error("Textured replay requires a VRAM image");
            }
            renderer.eval();
            if (renderer.frame_valid && renderer.frame_ready) {
                const unsigned x = renderer.frame_x, y = renderer.frame_y;
                if (x >= width || y >= height || seen[y * width + x])
                    throw std::runtime_error("Unexpected or repeated pixel coordinate");
                seen[y * width + x] = true;
                frame[y * width + x] = renderer.frame_color;
                ++received;
            }
            tick(renderer);
        }
        if (received != frame.size())
            throw std::runtime_error("Incomplete frame");

        std::ofstream output(snapshot ? argv[3] : argv[1], std::ios::binary);
        for (const auto pixel : frame) {
            output.put(static_cast<char>(pixel));
            output.put(static_cast<char>(pixel >> 8));
        }
        if (!output)
            throw std::runtime_error("Could not write frame");

        if (snapshot)
            std::cout << "Rendered saved region lists, ";
        else
            std::cout << "Rendered " << renderer.primitive_count << " triangles from " << words / 8 << " packets, ";
        std::cout << received << " pixels in " << elapsed << " cycles, " << texture_reads << " texture reads\n";
    } catch (const std::exception& error) {
        std::cerr << error.what() << '\n';
        return 2;
    }
}
