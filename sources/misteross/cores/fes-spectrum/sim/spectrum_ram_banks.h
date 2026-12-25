// SPDX-License-Identifier: GPL-2.0-or-later
// Testbench access to the Spectrum's memory and models.
#pragma once

#include "Vspectrum_sim_top.h"
#include "Vspectrum_sim_top___024root.h"

#include <cstdint>
#include <cstdlib>
#include <iostream>
#include <string>

// The machine's model input, its name and the frame T
// state at which the diagnostic firmware's timing marker reaches RAM (its
// write cycle's T2). Fuse 1.6.0 running the same firmware puts that write's T1
// one T state earlier on every model.
struct SpectrumModel {
    unsigned number;
    const char* key;
    const char* name;
    long marker_t;
    bool paged() const { return number != 0; }
};
inline const SpectrumModel& spectrum_model(const std::string& key) {
    static const SpectrumModel models[] = {
        {0, "48", "48K", 14950},
        {1, "128", "128K", 14960},
        {2, "plus3", "+2A/+3", 14955},
        {3, "pentagon", "Pentagon 128", 14946},
    };
    for (const auto& model : models)
        if (key == model.key) return model;
    std::cerr << "unknown Spectrum model " << key << '\n';
    std::exit(EXIT_FAILURE);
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
