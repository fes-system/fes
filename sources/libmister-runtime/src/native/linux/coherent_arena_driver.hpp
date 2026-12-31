// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"

#include <cstdint>
#include <string>

namespace mister {
namespace native {

// Kernel and file access the fes_de25_coherent loader needs. Production uses
// finit_module, delete_module and sysfs; tests script them.
class CoherentArenaDriverOperations {
public:
	virtual ~CoherentArenaDriverOperations() {}
	virtual bool ReadFile(const std::string& path, std::string* contents) = 0;
	virtual int LoadModule(const std::string& path, const std::string& params) = 0;
	virtual int UnloadModule(const std::string& name) = 0;
};

// The share/fes-de25-coherent directory of the software release this runtime
// executable belongs to.
std::string CoherentArenaDriverDirectory();

// Makes the fes_de25_coherent driver in directory the loaded one. A loaded
// copy with a different version is replaced; a copy still in use returns busy.
Error LoadCoherentArenaDriver(const std::string& directory);
Error LoadCoherentArenaDriver(const std::string& directory, CoherentArenaDriverOperations& operations);

// Opens /dev/fes-de25-coherent and allocates one bounded coherent arena grant
// FD suitable for mmap and SCM_RIGHTS transfer into --appcore-host.
Error AllocateCoherentArenaGrant(std::uint64_t bytes, std::uint64_t generation, int* out_fd);

// Queries hardware status, sticky fault, doorbells, and optional physical base
// for an active grant FD without mutating the controller.
Error QueryCoherentArenaGrantInfo(int grant_fd, std::uint32_t* status,
	std::uint32_t* fault, std::uint32_t* doorbells, std::uint64_t* phys_base = nullptr);

// Explicitly requests held-and-drained hardware revocation before closing the
// final grant FD. Fails if any VMA remains mapped or the controller is not
// held and drained.
Error RevokeCoherentArenaGrant(int grant_fd);

} // namespace native
} // namespace mister
