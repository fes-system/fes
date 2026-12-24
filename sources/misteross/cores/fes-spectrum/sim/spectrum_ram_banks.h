// SPDX-License-Identifier: GPL-2.0-or-later
// Testbench access to the Spectrum's memory and models.
#pragma once

#include "Vspectrum_sim_top.h"
#include "Vspectrum_sim_top___024root.h"

#include <cstdint>
#include <cstdlib>
#include <fstream>
#include <iostream>
#include <iterator>
#include <string>
#include <vector>

// The machine's model input, its name and its diagnostic image. The marker is
// the frame T state at which that firmware's timing marker reaches RAM (its
// write cycle's T2). Fuse 1.6.0 running the same firmware puts that write's T1
// one T state earlier on every model.
struct SpectrumModel {
    unsigned number;
    const char* key;
    const char* name;
    const char* firmware;
    long marker_t;
    bool paged() const { return number != 0; }
};
inline const SpectrumModel& spectrum_model(const std::string& key) {
    static const SpectrumModel models[] = {
        {0, "48", "48K", "firmware", 14950},
        {1, "128", "128K", "firmware", 14960},
        {2, "plus3", "+2A/+3", "firmware", 14955},
        {3, "pentagon", "Pentagon 128", "firmware-pentagon", 14946},
    };
    for (const auto& model : models)
        if (key == model.key) return model;
    std::cerr << "unknown Spectrum model " << key << '\n';
    std::exit(EXIT_FAILURE);
}

// Links the model's diagnostic image into the ROM lanes, as the host does.
inline void spectrum_link_rom(Vspectrum_sim_top___024root& root, const SpectrumModel& model) {
    const std::string path = std::string("build/diagnostics/fes-spectrum/") + model.firmware + ".rom";
    std::ifstream file(path, std::ios::binary);
    const std::vector<uint8_t> image((std::istreambuf_iterator<char>(file)), {});
    if (image.size() != 65536) {
        std::cerr << path << " is not a 64 KiB image\n";
        std::exit(EXIT_FAILURE);
    }
    for (size_t i = 0; i < image.size(); ++i)
        root.spectrum_sim_top__DOT__machine__DOT__rom__DOT__memory[i] = image[i];
}

#define SPECTRUM_RAM_BANK(b) spectrum_sim_top__DOT__machine__DOT__ram__DOT__bank__BRA__##b##__KET____DOT__mem

// The 16 KiB of Spectrum bank `number`.
inline uint8_t* spectrum_ram_bank(Vspectrum_sim_top___024root& root, unsigned number) {
    switch (number) {
    case 0: return &root.SPECTRUM_RAM_BANK(0)[0];
    case 1: return &root.SPECTRUM_RAM_BANK(1)[0];
    case 2: return &root.SPECTRUM_RAM_BANK(2)[0];
    case 3: return &root.SPECTRUM_RAM_BANK(3)[0];
    case 4: return &root.SPECTRUM_RAM_BANK(4)[0];
    case 5: return &root.SPECTRUM_RAM_BANK(5)[0];
    case 6: return &root.SPECTRUM_RAM_BANK(6)[0];
    case 7: return &root.SPECTRUM_RAM_BANK(7)[0];
    default: return nullptr;
    }
}
