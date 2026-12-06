#pragma once
#include <array>
#include <cstdint>
#include <fstream>
#include <iomanip>
#include <string>
#include <vector>

// Keep the register preamble, starting VRAM and accepted bus events of the
// latest TA list initialization. A fault leaves that submission on disk.
class BiosSceneCapture {
    const char* path_;
    std::array<uint32_t,128> regs_{};
    std::array<bool,128> known_{};
    std::ofstream events_;
public:
    explicit BiosSceneCapture(const char* path) : path_(path) {}
    template<class Archive> void checkpoint(Archive& a) { a(regs_, known_); }
    void reg(unsigned word, uint32_t data, uint64_t cycle, const std::vector<uint8_t>& vram) {
        if (word == 0x51 && path_) {
            std::ofstream image(std::string(path_) + ".vram64", std::ios::binary);
            image.exceptions(std::ios::failbit | std::ios::badbit);
            image.write(reinterpret_cast<const char*>(vram.data()), vram.size());
            image.close();
            if (events_.is_open()) events_.close();
            events_.exceptions(std::ios::failbit | std::ios::badbit);
            events_.open(std::string(path_) + ".events");
            events_ << std::hex;
            for (unsigned i=0; i<known_.size(); ++i)
                if (known_[i]) events_ << "S " << i << ' ' << regs_[i] << '\n';
        }
        if (word != 0x51 && word != 0x58 && word != 0x05) {
            known_[word] = true;
            regs_[word] = data;
        }
        if (events_.is_open()) events_ << "R " << cycle << ' ' << word << ' ' << data << '\n';
    }
    void ta(uint64_t cycle, uint32_t data, bool last) {
        if (events_.is_open()) events_ << "T " << cycle << ' ' << data << ' ' << last << '\n';
    }
};
