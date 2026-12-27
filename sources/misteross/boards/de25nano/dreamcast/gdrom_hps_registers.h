#pragma once

#include "native/dreamcast/gdrom_host.h"
#include "native/generated/fes_de25_hps_window.hpp"
#include "native/linux/mmio.hpp"

#include <cstdint>
#include <stdexcept>

namespace de25dreamcast {

class MediaRegisters {
public:
    // The CPU HDMI board places its capture window before the mailbox.
    // Identify both blocks by reads before any client can write a selector.
    explicit MediaRegisters(mister::native::Mmio& mmio) : mmio_(mmio) {
        using namespace mister::native::generated;
        auto id = read(DreamcastGdromHost::Id);
        if (id == FesDe25HpsWindowIdentity) {
            if (read(FesDe25HpsWindowVersionOffset) != FesDe25HpsWindowVersion)
                throw std::runtime_error("unsupported DE25 HPS window version");
            base_ += FesDe25HpsWindowControlSpan;
            id = read(DreamcastGdromHost::Id);
        }
        if (id != DreamcastGdromHost::id)
            throw std::runtime_error("the active FPGA does not expose the Dreamcast GD-ROM endpoint");
    }

    uint32_t read(unsigned reg) {
        uint32_t result = 0;
        __sync_synchronize();
        const auto error = mmio_.Read32(base_ + reg, &result);
        __sync_synchronize();
        if (!error.ok())
            throw std::runtime_error("GD-ROM register read failed");
        return result;
    }

    void write(DreamcastGdromHost::Register reg, uint32_t data) {
        __sync_synchronize();
        const auto error = mmio_.Write32(base_ + reg, data);
        __sync_synchronize();
        if (!error.ok())
            throw std::runtime_error("GD-ROM register write failed");
    }

    uint32_t trace(unsigned index) {
        write(DreamcastGdromHost::TraceIndex, index);
        return read(DreamcastGdromHost::TraceData);
    }

private:
    mister::native::Mmio& mmio_;
    uint32_t base_ = DreamcastGdromHost::cpu_base;
};

} // namespace de25dreamcast
