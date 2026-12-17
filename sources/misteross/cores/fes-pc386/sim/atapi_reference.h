// SPDX-License-Identifier: MIT
// The ATAPI CD-ROM replay's reference model (docs/design/pc386-removable-media.md,
// "Device references"): Bochs's ATA/ATAPI controller (iodev/harddrv.cc and
// iodev/hdimage/cdrom.cc, LGPL-2.1-or-later), built from the pinned Bochs
// checkout the i386 oracle uses by scripts/sim_fes_pc386.py. Test-only; it
// never enters a package or an RTL source list.
#pragma once

#include <cstdint>
#include <memory>
#include <string>

namespace pc386 {

class AtapiReference {
public:
    virtual ~AtapiReference() = default;
    virtual void power_on(bool present) = 0;
    virtual void hardware_reset() = 0;
    virtual void out8(uint16_t port, uint8_t value) = 0;
    virtual void out16(uint16_t port, uint16_t value) = 0;
    virtual uint8_t in8(uint16_t port) = 0;
    virtual uint16_t in16(uint16_t port) = 0;
    virtual bool irq() const = 0;
    virtual void advance_us(uint64_t us) = 0;
    virtual void insert(const std::string &iso_path, bool unit_attention = true) = 0;
    virtual void eject() = 0;
    virtual const std::string &panic() const = 0;
};

std::unique_ptr<AtapiReference> make_atapi_reference();

}  // namespace pc386
