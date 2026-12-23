// SPDX-License-Identifier: MIT
#pragma once
#include <cstdint>
// A refill reads in one burst from the start of the aligned group of cache
// lines holding the one asked for. A data refill may go on to the end of its
// aligned block; an instruction refill reads its group alone.
constexpr unsigned group_lines=8, group_bytes=16*group_lines, block_bytes=4*group_bytes;
constexpr bool whole_groups(unsigned burst, uint32_t base, uint32_t memory) {
    return burst!=0 && burst%group_lines==0 && base%group_bytes==0 &&
           base/block_bytes==(base+16*burst-1)/block_bytes && base+16*burst<=memory;
}
