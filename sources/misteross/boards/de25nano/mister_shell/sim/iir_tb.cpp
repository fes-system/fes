// SPDX-License-Identifier: GPL-3.0-or-later
// Bench for upstream's core-side filter (sim.py --audio): real parameters give
// the same filter as their fixed-point values on its ports, a tone passes, and
// silence after it stays silent.
#include "Viir_bench.h"
#include "verilated.h"
#include <algorithm>
#include <cmath>
#include <cstdio>
#include <cstdlib>

namespace {
constexpr double kRate = 7056000;  // filter steps a second, as in the Mega Drive core

void check(bool ok, const char* what)
{
	if (ok) return;
	std::fprintf(stderr, "FAIL: %s\n", what);
	std::exit(1);
}
} // namespace

int main(int argc, char** argv)
{
	Verilated::commandArgs(argc, argv);
	Viir_bench t;
	t.cx = std::llround(0.0000943 * std::exp2(39));
	t.cy0 = std::llround(-1.98992552008492529225 * std::exp2(21)) & 0xffffff;
	t.cy1 = std::llround(0.98997601394542067421 * std::exp2(21));
	int low = 0, high = 0;
	auto run = [&](double milliseconds, double level) {
		low = 32767, high = -32768;
		for (int i = 0; i < milliseconds * kRate / 1000; ++i) {
			t.din = uint16_t(std::lround(level * std::sin(2 * M_PI * 440 * i / kRate)));
			t.clk = 1; t.eval();
			t.clk = 0; t.eval();
			check(t.by_parameters == t.by_ports, "real parameters make another filter than their fixed-point values");
			low = std::min<int>(low, int16_t(t.by_parameters));
			high = std::max<int>(high, int16_t(t.by_parameters));
		}
	};
	t.reset = 1;
	run(0.1, 0);
	t.reset = 0;
	run(10, 10000);
	run(10, 10000);
	std::printf("440 Hz at 10000: %d to %d\n", low, high);
	// These coefficients give 1.109 in the passband.
	check(low < -11000 && low > -11200 && high > 11000 && high < 11200, "the tone comes out at another level");
	run(10, 0);
	run(50, 0);
	std::printf("silence after it: %d to %d\n", low, high);
	check(low >= -1 && high <= 1, "the filter does not come to rest");
	std::printf("fes.mister-shell core-side filter bench: PASS\n");
	return 0;
}
