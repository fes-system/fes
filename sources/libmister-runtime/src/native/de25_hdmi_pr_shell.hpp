// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"
#include "native/artifacts.hpp"

#include <array>
#include <cstdint>
#include <memory>
#include <string>
#include <vector>

namespace mister {
namespace native {

// Supplied only after the base/persona descriptor and its source/root/interface
// bindings have been admitted. This does not itself admit a composition.
struct De25StaticSelection {
	std::string base_sha256, persona_sha256, control_build_id;
	std::uint32_t persona_id = 0;
};

struct De25TwoTierStatus {
	bool persistent_shell_active = false;
	bool slot_frozen = false;
	std::string base_sha256, control_build_id;
	std::uint32_t persona_id = 0;
	std::uint64_t hot_swap_count = 0;
};

struct De25HdmiPrShellPersona {
	std::string id;
	std::string core_id;
	std::string file;
	std::string sha256;
	std::string capture;
	std::uint64_t size = 0;
	std::uint32_t hardware_id = 0;
	Artifact artifact;
};

struct De25HdmiPrShellBundle {
	std::string build_id;
	std::string control_build_id;
	std::string package_id;
	std::string pof0_region_id;
	std::string pof0_hash;
	std::string root_qdb_sha256;
	std::string interface_sha256;
	std::string clock_reset_sha256;
	bool signed_bundle = false;
	std::string signature_key_id;
	Artifact shell;
	std::string shell_sha256;
	std::uint64_t shell_size = 0;
	std::vector<De25HdmiPrShellPersona> personas;

	// Re-hashes the retained shell and every retained persona file descriptor.
	Error Recheck() const;
	const De25HdmiPrShellPersona* FindPersona(const std::string& id_or_core_id) const;
	Error ControlBuildWords(std::array<std::uint32_t, 4>* out) const;
	De25StaticSelection SelectionFor(const De25HdmiPrShellPersona& persona) const;
};

// Opens and verifies a sealed `de25-hdmi-pr-shell-v1` directory bundle using
// non-following directory/file descriptors, enforcing read-only file modes,
// exact file set, closed STA timing sign-off, matching POF0 identity, and
// exact SHA-256 digests for `shell.core.rbf` and all declared persona RBFs.
Error OpenDe25HdmiPrShellBundle(const std::string& directory,
	std::unique_ptr<De25HdmiPrShellBundle>* out);

// Trusted-root admission variant for daemon operation: confines `directory`
// inside `trusted_roots` without following symlinks and optionally checks
// exact `expected_package_id` (64 lowercase hex).
Error OpenDe25HdmiPrShellBundle(const std::vector<std::string>& trusted_roots,
	const std::string& directory, const std::string& expected_package_id,
	std::unique_ptr<De25HdmiPrShellBundle>* out);

// Probes `<root>/<package_id>` across `trusted_roots` in order with O_NOFOLLOW
// and returns the first existing directory path for trusted-root admission.
Error ResolveDe25HdmiPrShellBundlePath(const std::vector<std::string>& trusted_roots,
	const std::string& package_id, std::string* resolved_path);

} // namespace native
} // namespace mister
