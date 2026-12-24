// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/mister_arcade.hpp"

#include <cstring>

namespace mister { namespace native {
namespace {

std::uint32_t Le32(const std::vector<std::uint8_t>& bytes, std::size_t at)
{
	return std::uint32_t(bytes[at]) | std::uint32_t(bytes[at + 1]) << 8 | std::uint32_t(bytes[at + 2]) << 16 |
		std::uint32_t(bytes[at + 3]) << 24;
}

Error Refused(const char* message)
{
	return {ErrorCode::invalid_request, std::string("arcade launch: ") + message, "request"};
}

} // namespace

bool MisterArcadeStream(const std::vector<std::uint8_t>& stream)
{
	return stream.size() >= sizeof kMisterArcadeMagic &&
		std::memcmp(stream.data(), kMisterArcadeMagic, sizeof kMisterArcadeMagic) == 0;
}

Error MisterArcadePlan(const std::vector<std::uint8_t>& stream, MisterArcadeLoad* load)
{
	if (!MisterArcadeStream(stream) || stream.size() < kMisterArcadeHeaderBytes)
		return Refused("not an FESMRA1 stream");
	const std::size_t count = Le32(stream, 8), names = Le32(stream, 12), defaults = Le32(stream, 16);
	const std::uint32_t nvram = Le32(stream, 20), turn = Le32(stream, 28);
	if (turn > 4 || nvram > 0xff) return Refused("unknown FESMRA1 header");
	std::size_t left = stream.size() - kMisterArcadeHeaderBytes;
	if (count > left / 8) return Refused("the download list is cut short");
	left -= count * 8;
	if (names > left || defaults > left - names) return Refused("the button names are cut short");
	left -= names + defaults;

	MisterArcadeLoad plan;
	plan.turn = std::uint8_t(turn);
	plan.nvram_index = std::uint8_t(nvram);
	plan.nvram_size = Le32(stream, 24);
	std::size_t at = kMisterArcadeHeaderBytes + count * 8;
	const auto text = [&](std::size_t size) {
		const std::string value(stream.begin() + std::ptrdiff_t(at), stream.begin() + std::ptrdiff_t(at + size));
		at += size;
		return value;
	};
	plan.button_names = text(names);
	plan.button_defaults = text(defaults);
	for (std::size_t i = 0; i < count; ++i) {
		const std::uint32_t index = Le32(stream, kMisterArcadeHeaderBytes + i * 8);
		const std::size_t size = Le32(stream, kMisterArcadeHeaderBytes + i * 8 + 4);
		if (index > 0xff || !size || size > left) return Refused("a download does not fit the stream");
		plan.downloads.push_back({std::uint8_t(index), at, size});
		at += size;
		left -= size;
	}
	if (left) return Refused("the stream is longer than its downloads");
	*load = std::move(plan);
	return {};
}

} } // namespace mister::native
