// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"

namespace mister { namespace native {

constexpr unsigned kNdsWidth = 256, kNdsHeight = 192;
constexpr MenuRect kNdsStacked = {400, 0, 480, 720};
constexpr MenuRect kNdsSideBySide = {160, 180, 960, 360};

// Map physical 1280x720 coordinates inside an explicit bottom-LCD rectangle.
inline bool De25NdsTouchPixelInBottomRect(const MenuRect& bottom, int x, int y,
	unsigned* pixel_x, unsigned* pixel_y)
{
	if (!pixel_x || !pixel_y || bottom.w <= 0 || bottom.h <= 0) return false;
	if (x < bottom.x || x >= bottom.x + bottom.w || y < bottom.y || y >= bottom.y + bottom.h)
		return false;
	*pixel_x = static_cast<unsigned>(x - bottom.x) * kNdsWidth / static_cast<unsigned>(bottom.w);
	*pixel_y = static_cast<unsigned>(y - bottom.y) * kNdsHeight / static_cast<unsigned>(bottom.h);
	return true;
}

// Input is always in physical 1280x720 coordinates, even while the FPGA
// adds the pillarboxes. Only the bottom LCD has a digitizer. Match the
// nearest-neighbor samples of the presented picture before ADC calibration.
inline bool De25NdsTouchPixel(const MenuRect& picture, int x, int y,
	unsigned* pixel_x, unsigned* pixel_y)
{
	const auto matches = [&](const MenuRect& r) {
		return picture.x == r.x && picture.y == r.y && picture.w == r.w && picture.h == r.h;
	};
	const bool stacked = matches(kNdsStacked);
	if (!pixel_x || !pixel_y || (!stacked && !matches(kNdsSideBySide))) return false;
	const MenuRect bottom = stacked
		? MenuRect{picture.x, static_cast<std::uint16_t>(picture.y + picture.h / 2),
			picture.w, static_cast<std::uint16_t>(picture.h - picture.h / 2)}
		: MenuRect{static_cast<std::uint16_t>(picture.x + picture.w / 2), picture.y,
			static_cast<std::uint16_t>(picture.w - picture.w / 2), picture.h};
	return De25NdsTouchPixelInBottomRect(bottom, x, y, pixel_x, pixel_y);
}

}} // namespace mister::native
