// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "native/generated/fes_de25_scanout.hpp"
#include "native/linux/de25_dma.h"
#include <algorithm>
#include <cstdint>

namespace de25_framebuffer {

inline bool Displayed(const fes_de25_dma_info& i, std::uint64_t logical)
{
    using namespace mister::native::generated;
    // LinuxDe25Menu acknowledges two internal black frames before the first
    // presenter frame. Never accept cold storage or an outstanding flip.
    return logical && logical <= UINT32_MAX-2 && i.displayed_sequence == logical+2 &&
        i.accepted_sequence == i.displayed_sequence && i.generation &&
        i.version == FES_DE25_DMA_ABI_VERSION && i.state == FES_DE25_DMA_EXPOSED &&
        i.allocation_bytes == FesDe25ScanoutAllocationBytes && i.slot_bytes == FesDe25ScanoutSlotBytes &&
        i.frame_bytes == FesDe25ScanoutFrameBytes && i.width == FesDe25ScanoutFrameWidth &&
        i.height == FesDe25ScanoutFrameHeight && i.stride == FesDe25ScanoutFrameStride &&
        i.slots == FesDe25ScanoutSlotCount && i.displayed_slot < i.slots &&
        i.back_slot == (i.displayed_slot ^ 1U) && !i.pending_sequence &&
        i.pending_slot == FES_DE25_DMA_NO_SLOT && !i.hardware_errors && !i.underflows &&
        i.hardware_status == (FesDe25ScanoutStatusConfigured | FesDe25ScanoutStatusRunning |
                              FesDe25ScanoutStatusDisplayReady);
}

inline bool SameFrame(const fes_de25_dma_info& a, const fes_de25_dma_info& b, std::uint64_t logical)
{
    return Displayed(a, logical) && Displayed(b, logical) && a.generation == b.generation &&
        a.displayed_slot == b.displayed_slot && std::equal(a.build_id, a.build_id + 4, b.build_id);
}

} // namespace de25_framebuffer
