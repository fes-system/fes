// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include <cstdint>
namespace mister {
namespace native {
// One 720p scanline. fes_menu_video counts one underflow per missing active
// pixel at 74.25 MHz, so 1280 pixels is about 17 microseconds of DDR gap.
// The frame is still displayed. A larger hole fails that present.
// FogCast ui/menudisplay.TransientUnderflowCap must stay equal to this.
constexpr std::uint32_t kMenuUnderflowPresentCap=1280;
// Three presents is 50 ms at 60 Hz: one glitch is ignored, a stuck reader is not.
constexpr unsigned kMenuUnderflowSustainPresents=3;
// Programming reloads the bitstream (the counter's initial value is 0) and
// port reset clears it again. Two such reactivations per 10 minutes, then splash.
constexpr unsigned kMenuReactivationLimit=2;
// A DE25 has no splash to fall back to: a spent budget there leaves the kit
// unusable until its software restarts. A memory stall can underflow a healthy
// display at any time, so a reactivation whose display then stayed good for
// this long worked, and the next failure starts a new budget. A display that
// fails sooner than this after each reactivation still ends.
constexpr std::uint64_t kMenuSteadyMs=1000;
// The idle display and its transmitter are re-read no more often than this,
// and only while the idle menu owns the screen. It matches the launcher's
// probe interval: slow enough to cost nothing, fast enough that a kit
// capture at 60 s already shows the loss.
constexpr std::uint64_t kMenuHealthIntervalMs=1000;
constexpr std::uint64_t kMenuReactivationWindowMs=10ull*60ull*1000ull;
}
}
