// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "libmister-runtime/runtime.h"
#include "native/generated/fes_computer.hpp"
#include <vector>
namespace mister {
namespace native {
// fes.machine.model 1.0: 4 words (model, memory, reserved0, reserved1). The
// core itself refuses a model or memory size above its own last one.
inline bool ValidMachineModel(const std::vector<std::uint16_t>& w)
{
	using namespace generated;
	return w.size() == FesComputerMachineModelWordCount &&
		w[FesComputerMachineModelModelIndex] <= FesComputerMachineModelModelMax &&
		w[FesComputerMachineModelMemoryIndex] <= FesComputerMachineModelMemoryMax &&
		w[FesComputerMachineModelReserved0Index] == 0 &&
		w[FesComputerMachineModelReserved1Index] == 0;
}
inline std::vector<std::uint16_t> MachineModelDefaults()
{
	return std::vector<std::uint16_t>(generated::FesComputerMachineModelWordCount, 0);
}
inline MachineModelSettings ModelSettings(const std::vector<std::uint16_t>& w)
{
	MachineModelSettings s;
	if (w.size() < generated::FesComputerMachineModelWordCount) return s;
	s.model = w[generated::FesComputerMachineModelModelIndex];
	s.memory = w[generated::FesComputerMachineModelMemoryIndex];
	return s;
}
} // namespace native
} // namespace mister
