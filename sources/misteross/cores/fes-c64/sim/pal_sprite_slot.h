// SPDX-License-Identifier: MIT
#pragma once
// The sprite slot c64_vic holds in a PAL line cycle (numbered from 1), for
// benches that place the VIC at a chosen cycle. See c64_timing.vh.
inline unsigned pal_sprite_slot(unsigned cycle) {
    return cycle >= 55 ? cycle - 55 : cycle <= 22 ? cycle + 8 : 31;
}
