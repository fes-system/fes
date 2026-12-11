// SPDX-License-Identifier: MIT
#pragma once
#include <sstream>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <stdexcept>
#include <string>
#include <vector>

// The diagnostic and AT benches use different key encodings. Each accepts
// one hex key per complete line, or "stop" to finish after disk I/O drains.
class PrivateRun {
    std::ifstream inbox;
    const char *destination = nullptr;
    bool stop = false;

    static const char *Setting(const char *name) {
        const auto value = std::getenv(name);
        return value && *value ? value : nullptr;
    }

public:
    void Open(const char *input_name, const char *output_name) {
        const auto path = Setting(input_name);
        destination = Setting(output_name);
        if (destination && !path)
            throw std::runtime_error(std::string(output_name) + " requires a live inbox and stop command");
        if (!path) return;
        if (!std::filesystem::is_regular_file(path))
            throw std::runtime_error("private key inbox must be a regular file");
        inbox.open(path);
        if (!inbox) throw std::runtime_error("could not open private key inbox");
    }

    bool Stopping() const { return stop; }
    bool Saving() const { return destination != nullptr; }

    template<class Accept>
    void Poll(Accept accept) {
        if (!inbox.is_open() || stop) return;
        const auto position = inbox.tellg();
        std::string line;
        std::getline(inbox, line);
        if (inbox.bad()) throw std::runtime_error("could not read private key inbox");
        if (!inbox.eof()) {
            if (line == "stop") {
                stop = true;
                return;
            }
            unsigned key;
            std::istringstream row(line);
            if (!(row >> std::hex >> key) || !key || key > 0xffff)
                throw std::runtime_error("invalid hex key in private inbox");
            row >> std::ws;
            if (!row.eof()) throw std::runtime_error("unexpected input in private key inbox");
            if (accept(uint16_t(key))) return;
        }
        // Retry an incomplete line or a key that didn't fit in the queue.
        inbox.clear();
        inbox.seekg(position);
        if (!inbox) throw std::runtime_error("could not rewind private key inbox");
    }

    void Export(const std::vector<uint8_t> &disk) const {
        if (!stop || !destination) throw std::logic_error("unexpected disk export");
        FILE *output = std::fopen(destination, "wbx");
        if (!output) throw std::runtime_error("cannot create new private disk image: " + std::string(destination));
        const auto written = std::fwrite(disk.data(), 1, disk.size(), output);
        const int result = std::fclose(output);
        if (written != disk.size() || result != 0) {
            std::remove(destination);
            throw std::runtime_error("could not write private disk image: " + std::string(destination));
        }
    }
};
