// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "native/machine_model.hpp"
#include "native/pc386_machine.hpp"
#include "native/pcxt_machine.hpp"
#include <string>
namespace mister {
namespace native {
// The per-game machine layouts of fes.computer's persistence words.
struct MachineRecord {
	const char* layout;
	std::uint16_t tag;
	std::uint16_t word_count;
	bool (*valid)(const std::vector<std::uint16_t>&);
	std::vector<std::uint16_t> (*defaults)();
};
// Null for any other layout.
inline const MachineRecord* FindMachineRecord(const std::string& layout)
{
	using namespace generated;
	static const MachineRecord records[] = {
		{FesComputerInterfacePc386MachineID, FesComputerPc386MachineTag,
			FesComputerPc386MachineWordCount, ValidPc386Machine, Pc386MachineDefaults},
		{FesComputerInterfacePcxtMachineID, FesComputerPcxtMachineTag,
			FesComputerPcxtMachineWordCount, ValidPcxtMachine, PcxtMachineDefaults},
		{FesComputerInterfaceMachineModelID, FesComputerMachineModelTag,
			FesComputerMachineModelWordCount, ValidMachineModel, MachineModelDefaults},
	};
	for (const auto& record : records)
		if (layout == record.layout) return &record;
	return nullptr;
}
} // namespace native
} // namespace mister
