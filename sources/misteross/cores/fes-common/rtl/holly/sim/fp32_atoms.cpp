// Host arithmetic for the single-cycle simulation atoms in fp32_atoms.sv.
#include <bit>
#include <cstdint>

extern "C" uint32_t depth_test_add(uint32_t a, uint32_t b) {
    return std::bit_cast<uint32_t>(std::bit_cast<float>(a) + std::bit_cast<float>(b));
}

extern "C" uint32_t depth_test_multiply(uint32_t a, uint32_t b) {
    return std::bit_cast<uint32_t>(std::bit_cast<float>(a) * std::bit_cast<float>(b));
}
