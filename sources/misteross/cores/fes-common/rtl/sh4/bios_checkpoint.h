// Same-executable snapshots. Vectors here are fixed-size simulated memories;
// restore into already constructed storage and never serialize host pointers.
#pragma once
#include "verilated_save.h"
#include <array>
#include <filesystem>
#include <fstream>
#include <stdexcept>
#include <type_traits>
#include <vector>
#include <unistd.h>

struct SaveHost {
    VerilatedSave stream;
    template<class T> void field(T& value) {
        static_assert(std::is_trivially_copyable_v<T> && !std::is_pointer_v<T>);
        stream.write(&value, sizeof value);
    }
    template<class T> void field(std::vector<T>& value) {
        static_assert(std::is_integral_v<T>);
        stream.write(value.data(), value.size() * sizeof(T));
    }
    template<class... T> void operator()(T&... values) { (field(values), ...); }
};
struct RestoreHost {
    VerilatedRestore stream;
    template<class T> void field(T& value) {
        static_assert(std::is_trivially_copyable_v<T> && !std::is_pointer_v<T>);
        stream.read(&value, sizeof value);
    }
    template<class T> void field(std::vector<T>& value) {
        static_assert(std::is_integral_v<T>);
        stream.read(value.data(), value.size() * sizeof(T));
    }
    template<class... T> void operator()(T&... values) { (field(values), ...); }
};

inline uint64_t checkpoint_hash(const void* data, size_t size, uint64_t hash = 14695981039346656037ull) {
    auto bytes = static_cast<const unsigned char*>(data);
    for (size_t i = 0; i < size; ++i) hash = (hash ^ bytes[i]) * 1099511628211ull;
    return hash;
}
inline uint64_t checkpoint_file_hash(const std::filesystem::path& path) {
    std::ifstream input(path, std::ios::binary);
    std::array<char,65536> buffer;
    uint64_t hash = 14695981039346656037ull;
    while (input) {
        input.read(buffer.data(), buffer.size());
        hash = checkpoint_hash(buffer.data(), input.gcount(), hash);
    }
    if (!input.eof()) throw std::runtime_error("Cannot read " + path.string());
    return hash;
}
