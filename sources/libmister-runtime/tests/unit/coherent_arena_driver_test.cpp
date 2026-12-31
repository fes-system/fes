// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/linux/coherent_arena_driver.hpp"

#include <cassert>
#include <cerrno>
#include <map>
#include <string>
#include <vector>

namespace {

class FakeOperations final : public mister::native::CoherentArenaDriverOperations {
public:
	std::map<std::string, std::string> files;
	std::vector<std::string> loads;
	std::vector<std::string> unloads;
	int load_error = 0;
	int unload_error = 0;

	bool ReadFile(const std::string& path, std::string* contents) override
	{
		auto it = files.find(path);
		if (it == files.end())
			return false;
		*contents = it->second;
		return true;
	}
	int LoadModule(const std::string& path, const std::string& params) override
	{
		loads.push_back(path + (params.empty() ? "" : (" " + params)));
		return load_error;
	}
	int UnloadModule(const std::string& name) override
	{
		unloads.push_back(name);
		return unload_error;
	}
	void SetLoaded(const std::string& version)
	{
		files["/sys/module/fes_de25_coherent/initstate"] = "live\n";
		files["/sys/module/fes_de25_coherent/version"] = version + "\n";
	}
};

const char kDirectory[] = "/run/fogcast/software/current/share/fes-de25-coherent";

} // namespace

int main()
{
	using mister::ErrorCode;
	using mister::native::AllocateCoherentArenaGrant;
	using mister::native::LoadCoherentArenaDriver;

	// Missing version fails closed.
	{
		FakeOperations ops;
		assert(LoadCoherentArenaDriver(kDirectory, ops).code == ErrorCode::io_failed);
		assert(ops.loads.empty());
	}
	// Matching live version reuses without reload.
	{
		FakeOperations ops;
		ops.files[std::string(kDirectory) + "/version"] = "0123456789abcdef\n";
		ops.SetLoaded("0123456789abcdef");
		assert(LoadCoherentArenaDriver(kDirectory, ops).ok());
		assert(ops.loads.empty());
		assert(ops.unloads.empty());
	}
	// Stale version unloads and loads new module.
	{
		FakeOperations ops;
		ops.files[std::string(kDirectory) + "/version"] = "0123456789abcdef\n";
		ops.SetLoaded("fedcba9876543210");
		assert(LoadCoherentArenaDriver(kDirectory, ops).ok());
		assert(ops.unloads == std::vector<std::string>{"fes_de25_coherent"});
		assert(ops.loads == std::vector<std::string>{std::string(kDirectory) + "/fes_de25_coherent.ko"});
	}
	// Busy loaded version returns ErrorCode::busy.
	{
		FakeOperations ops;
		ops.files[std::string(kDirectory) + "/version"] = "0123456789abcdef\n";
		ops.SetLoaded("fedcba9876543210");
		ops.unload_error = EBUSY;
		assert(LoadCoherentArenaDriver(kDirectory, ops).code == ErrorCode::busy);
		assert(ops.loads.empty());
	}
	// Invalid grant parameters fail before touching /dev.
	{
		int fd = 42;
		assert(AllocateCoherentArenaGrant(128u << 10, 1, &fd).code == ErrorCode::invalid_request);
		assert(fd == -1);
		assert(AllocateCoherentArenaGrant(256u << 10, 0, &fd).code == ErrorCode::invalid_request);
		assert(AllocateCoherentArenaGrant(300u << 10, 1, &fd).code == ErrorCode::invalid_request);
		assert(AllocateCoherentArenaGrant(256u << 10, 1, nullptr).code == ErrorCode::invalid_request);
		assert(mister::native::RevokeCoherentArenaGrant(-1).code == ErrorCode::invalid_request);
	}
	return 0;
}
