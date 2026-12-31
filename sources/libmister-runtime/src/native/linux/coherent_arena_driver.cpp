// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/linux/coherent_arena_driver.hpp"

#include "native/linux/fes_de25_coherent_uapi.h"

#include <cerrno>
#include <cstring>
#include <fcntl.h>
#include <fstream>
#include <sstream>
#include <sys/ioctl.h>
#include <unistd.h>

#if defined(__linux__)
#include <sys/syscall.h>
#endif

namespace mister {
namespace native {
namespace {

constexpr char kModuleName[] = "fes_de25_coherent";
constexpr char kSysfs[] = "/sys/module/fes_de25_coherent/";

std::string Trimmed(std::string value)
{
	while (!value.empty() && (value.back() == '\n' || value.back() == ' '))
		value.pop_back();
	return value;
}

class SystemOperations final : public CoherentArenaDriverOperations {
public:
	bool ReadFile(const std::string& path, std::string* contents) override
	{
		std::ifstream stream(path);
		if (!stream)
			return false;
		std::ostringstream text;
		text << stream.rdbuf();
		*contents = text.str();
		return !stream.bad();
	}
	int LoadModule(const std::string& path, const std::string& params) override
	{
#if defined(__linux__)
		const int descriptor = open(path.c_str(), O_RDONLY | O_CLOEXEC);
		if (descriptor < 0)
			return errno;
		const int result = syscall(SYS_finit_module, descriptor, params.c_str(), 0) == 0 ? 0 : errno;
		close(descriptor);
		return result;
#else
		(void)path;
		(void)params;
		return ENOSYS;
#endif
	}
	int UnloadModule(const std::string& name) override
	{
#if defined(__linux__)
		return syscall(SYS_delete_module, name.c_str(), O_NONBLOCK) == 0 ? 0 : errno;
#else
		(void)name;
		return ENOSYS;
#endif
	}
};

} // namespace

std::string CoherentArenaDriverDirectory()
{
	char executable[4096];
	const ssize_t length = readlink("/proc/self/exe", executable, sizeof(executable) - 1);
	if (length <= 0)
		return "";
	std::string release(executable, static_cast<std::size_t>(length));
	// <release>/bin/mister-runtime
	for (int level = 0; level < 2; ++level) {
		const std::size_t slash = release.rfind('/');
		if (slash == std::string::npos)
			return "";
		release.erase(slash);
	}
	return release + "/share/fes-de25-coherent";
}

Error LoadCoherentArenaDriver(const std::string& directory)
{
	SystemOperations operations;
	return LoadCoherentArenaDriver(directory, operations);
}

Error LoadCoherentArenaDriver(const std::string& directory, CoherentArenaDriverOperations& operations)
{
	std::string expected;
	if (directory.empty() || !operations.ReadFile(directory + "/version", &expected) ||
		Trimmed(expected).empty())
		return {ErrorCode::io_failed, "fes_de25_coherent driver version is missing from " + directory};
	expected = Trimmed(expected);

	std::string state;
	if (operations.ReadFile(std::string(kSysfs) + "initstate", &state)) {
		std::string version;
		operations.ReadFile(std::string(kSysfs) + "version", &version);
		if (Trimmed(state) == "live" && Trimmed(version) == expected)
			return {};
		const int unloaded = operations.UnloadModule(kModuleName);
		if (unloaded != 0)
			return {ErrorCode::busy, "loaded fes_de25_coherent driver " +
				(Trimmed(version).empty() ? std::string("without a version") : Trimmed(version)) +
				" cannot be replaced: " + std::strerror(unloaded)};
	}
	const int loaded = operations.LoadModule(directory + "/fes_de25_coherent.ko", "");
	if (loaded != 0)
		return {ErrorCode::io_failed, "loading fes_de25_coherent driver " + expected + ": " +
			std::strerror(loaded)};
	return {};
}

Error AllocateCoherentArenaGrant(std::uint64_t bytes, std::uint64_t generation, int* out_fd)
{
	if (out_fd == nullptr)
		return {ErrorCode::invalid_request, "coherent arena grant out_fd is null"};
	*out_fd = -1;
	if (bytes < (256u << 10) || bytes > (2u << 20) || (bytes & (bytes - 1u)) != 0u || generation == 0u)
		return {ErrorCode::invalid_request, "coherent arena grant requires power-of-two bytes in 256KiB..2MiB and nonzero generation"};

#if defined(__linux__)
	const int dev_fd = open(FES_DE25_COHERENT_DEVICE_PATH, O_RDWR | O_CLOEXEC);
	if (dev_fd < 0)
		return {ErrorCode::io_failed, std::string("open ") + FES_DE25_COHERENT_DEVICE_PATH + ": " + std::strerror(errno)};
	fes_de25_coherent_alloc req{};
	req.version = FES_DE25_COHERENT_ABI_VERSION;
	req.bytes = bytes;
	req.generation = generation;
	const int grant_fd = ioctl(dev_fd, FES_DE25_COHERENT_IOC_ALLOC, &req);
	const int saved = errno;
	close(dev_fd);
	if (grant_fd < 0)
		return {ErrorCode::io_failed, std::string("FES_DE25_COHERENT_IOC_ALLOC: ") + std::strerror(saved)};
	*out_fd = grant_fd;
	return {};
#else
	return {ErrorCode::unsupported, "fes_de25_coherent requires Linux"};
#endif
}

Error QueryCoherentArenaGrantInfo(int grant_fd, std::uint32_t* status,
	std::uint32_t* fault, std::uint32_t* doorbells, std::uint64_t* phys_base)
{
	if (grant_fd < 0)
		return {ErrorCode::invalid_request, "coherent arena grant fd is invalid"};
#if defined(__linux__)
	fes_de25_coherent_info info{};
	if (ioctl(grant_fd, FES_DE25_COHERENT_IOC_INFO, &info) != 0) {
		const int saved = errno;
		return {ErrorCode::io_failed, std::string("FES_DE25_COHERENT_IOC_INFO: ") + std::strerror(saved)};
	}
	if (status != nullptr) *status = info.status;
	if (fault != nullptr) *fault = info.fault;
	if (doorbells != nullptr) *doorbells = info.doorbells;
	if (phys_base != nullptr) *phys_base = info.phys_base;
	return {};
#else
	(void)status;
	(void)fault;
	(void)doorbells;
	(void)phys_base;
	return {ErrorCode::unsupported, "fes_de25_coherent requires Linux"};
#endif
}

Error RevokeCoherentArenaGrant(int grant_fd)
{
	if (grant_fd < 0)
		return {ErrorCode::invalid_request, "coherent arena grant fd is invalid"};
#if defined(__linux__)
	if (ioctl(grant_fd, FES_DE25_COHERENT_IOC_RELEASE) != 0) {
		const int saved = errno;
		return {ErrorCode::io_failed, std::string("FES_DE25_COHERENT_IOC_RELEASE: ") + std::strerror(saved)};
	}
	return {};
#else
	(void)grant_fd;
	return {ErrorCode::unsupported, "fes_de25_coherent requires Linux"};
#endif
}

} // namespace native
} // namespace mister
