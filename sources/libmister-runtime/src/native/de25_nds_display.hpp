// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"

namespace mister { namespace native {

constexpr unsigned kNdsWidth = 256, kNdsHeight = 192;
constexpr MenuRect kNdsStacked = {400, 0, 480, 720};
constexpr MenuRect kNdsSideBySide = {160, 180, 960, 360};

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
	const int left = picture.x + (stacked ? 0 : picture.w / 2);
	const int top = picture.y + (stacked ? picture.h / 2 : 0);
	if (x < left || x >= picture.x + picture.w || y < top || y >= picture.y + picture.h)
		return false;
	*pixel_x = (x - left) * kNdsWidth / (picture.x + picture.w - left);
	*pixel_y = (y - top) * kNdsHeight / (picture.y + picture.h - top);
	return true;
}

}} // namespace mister::native
