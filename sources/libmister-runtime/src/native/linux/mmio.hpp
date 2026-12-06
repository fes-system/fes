// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"

#include <cstddef>
#include <cstdint>
#include <memory>

namespace mister {
namespace native {

class Mmio {
public:
	virtual ~Mmio() {}
	virtual Error Read32(std::uint32_t offset, std::uint32_t*) = 0;
	virtual Error Write32(std::uint32_t offset, std::uint32_t value) = 0;

private:
	friend class LinuxSpi;
	// Bulk SPI can hold the same mapped Device registers for an exchange.
	virtual Error SpiRegisters(std::uint32_t, std::uint32_t,
		volatile std::uint32_t**, const volatile std::uint32_t**) { return {}; }
};

#if defined(MISTER_RUNTIME_TESTING)
class LinuxMmioTestOperations {
public:
	virtual ~LinuxMmioTestOperations() {}
	virtual std::size_t PageSize() const = 0;
	virtual int Open() = 0;
	virtual int Close(int) = 0;
	virtual int Map(int, std::uint64_t, std::size_t, void**) = 0;
	virtual int Unmap(void*, std::size_t) = 0;
	virtual int Read32(void*, std::size_t, std::uint32_t*) = 0;
	virtual int Write32(void*, std::size_t, std::uint32_t) = 0;
};
#endif

class LinuxMmio final : public Mmio {
public:
	LinuxMmio();
#if defined(MISTER_RUNTIME_TESTING)
	explicit LinuxMmio(LinuxMmioTestOperations&);
#endif
	~LinuxMmio();
	LinuxMmio(const LinuxMmio&) = delete;
	LinuxMmio& operator=(const LinuxMmio&) = delete;
	Error Read32(std::uint32_t, std::uint32_t*) override;
	Error Write32(std::uint32_t, std::uint32_t) override;
	// End this mapping lifetime once. Failure is sticky; neither access nor
	// destructor cleanup retries an uncertain unmap/close.
	Error Close();

private:
	Error SpiRegisters(std::uint32_t gpo, std::uint32_t gpi,
		volatile std::uint32_t** output, const volatile std::uint32_t** input) override;
	class Impl;
	std::unique_ptr<Impl> impl_;
};

} // namespace native
} // namespace mister
