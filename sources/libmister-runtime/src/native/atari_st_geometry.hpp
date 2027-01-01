// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "native/generated/fes_computer.hpp"
#include <cstdint>
namespace mister { namespace native {
struct AtariStGeometry { unsigned tracks = 0, heads = 0, sectors = 0; };
inline bool InferAtariStGeometry(std::uint32_t size, AtariStGeometry* output = nullptr)
{
    using namespace generated;
    AtariStGeometry found;
    unsigned matches = 0;
    for (unsigned t = FesComputerAtariStFloppyGeometryMinTracks; t <= FesComputerAtariStFloppyGeometryMaxTracks; ++t)
        for (unsigned h = FesComputerAtariStFloppyGeometryMinHeads; h <= FesComputerAtariStFloppyGeometryMaxHeads; ++h)
            for (unsigned s = FesComputerAtariStFloppyGeometryMinSectors; s <= FesComputerAtariStFloppyGeometryMaxSectors; ++s)
                if (t * h * s * FesComputerAtariStFloppySectorBytes == size) {
                    found = {t, h, s}; ++matches;
                }
    if (matches != 1) return false;
    if (output) *output = found;
    return true;
}
inline bool AtariStSizeAdmitted(std::uint32_t size, bool geometry)
{
    return size == generated::FesComputerAtariStFloppyBytes || (geometry && InferAtariStGeometry(size));
}
} }
