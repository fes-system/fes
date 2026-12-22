// SPDX-License-Identifier: GPL-3.0-or-later
// Bench for fes_mister_dc_blocker.v (sim.py --audio): no sound comes out of a
// constant input, wherever it rests, nor out of a core's first step to its
// running level; a tone keeps its size; a full-scale step saturates instead of
// wrapping.
#include "Vfes_mister_dc_blocker.h"
#include "verilated.h"
#include <algorithm>
#include <cmath>
#include <cstdio>
#include <cstdlib>

namespace {
constexpr int kTick = 1042;
constexpr int kRate = 48000;
constexpr int kSettle = (1 << 22) / kTick + 2;

void check(bool ok, const char* what)
{
	if (ok) return;
	std::fprintf(stderr, "FAIL: %s\n", what);
	std::exit(1);
}

struct Bench {
	Vfes_mister_dc_blocker t;
	int low = 0, high = 0;
	void clock()
	{
		t.clk = 1; t.eval();
		t.clk = 0; t.eval();
		const int out = int16_t(t.dout);
		low = std::min(low, out);
		high = std::max(high, out);
	}
	void sample(int value) { t.din = uint16_t(value); for (int i = 0; i < kTick; ++i) clock(); }
	void clear() { low = high = int16_t(t.dout); }
	void reset(int value)
	{
		t.hold = 1; t.din = uint16_t(value);
		for (int i = 0; i < 10; ++i) clock();
		check(int16_t(t.dout) == 0, "sound during reset");
		clear();
		t.hold = 0;
	}
	// Past the first move and its settling time, at rest at `value`.
	void start(int value)
	{
		reset(value ? 0 : 1);
		for (int i = 0; i < kSettle; ++i) sample(value);
		check(low == 0 && high == 0, "a core's first step is heard");
	}
};
} // namespace

int main(int argc, char** argv)
{
	Verilated::commandArgs(argc, argv);
	Bench b;
	for (int rest : {-32768, -1234, 0, 32767}) {
		b.reset(rest);
		for (int i = 0; i < 100; ++i) b.sample(rest);
		check(b.low == 0 && b.high == 0, "a core at rest is not silent after reset");
	}
	// A core starts long after its reset, and moves to its running level then:
	// the NES goes from -32768 to -7537. That is silent, and sound follows.
	b.reset(-32768);
	for (int i = 0; i < kRate / 4; ++i) b.sample(-32768);
	for (int i = 0; i < kSettle; ++i) b.sample(-7537);
	check(b.low == 0 && b.high == 0, "a core's step to its running level is heard");
	b.sample(-7537 + 5000);
	check(b.high > 4900, "sound does not start once the core has settled");
	// A core that starts with a waveform is centred on it by the time it plays,
	// wherever in its cycle the settling time ends.
	for (int phase = 0; phase < 4; ++phase) {
		b.reset(0);
		for (int i = 0; i < kSettle + 4800; ++i)
			b.sample(int(std::lround(30000 * std::sin(2 * M_PI * (440.0 * i / kRate + phase / 4.0)))));
		std::printf("440 Hz, 30000 peak from the start: %d to %d\n", b.low, b.high);
		check(b.high < 30700 && b.high > 29300 && b.low > -30700 && b.low < -29300,
		      "a waveform from the start plays off centre");
	}
	// The rest level moves without a reset.
	b.start(0);
	for (int i = 0; i < kRate / 2; ++i) b.sample(-32768);
	b.clear();
	for (int i = 0; i < 100; ++i) b.sample(-32768);
	check(b.low >= -1 && b.high <= 1, "a constant input does not settle to silence");
	// Full-scale 440 Hz around the bottom-half centre an unsigned core may use.
	b.start(-32768);
	auto tone = [&](int samples) {
		for (int i = 0; i < samples; ++i)
			b.sample(-16384 + int(std::lround(12000 * std::sin(2 * M_PI * 440 * i / kRate))));
	};
	tone(kRate / 2 - kRate / 2 % 1200);
	b.clear();
	tone(4800);
	std::printf("440 Hz, 12000 peak around -16384: %d to %d\n", b.low, b.high);
	check(std::abs(b.high - 12000) < 60 && std::abs(b.low + 12000) < 60, "a tone changed size or stayed off centre");
	b.start(-32768);
	b.sample(32767);
	check(b.high == 32767 && b.low == 0, "a full-scale step wrapped");
	std::printf("fes.mister-shell audio bench: PASS\n");
	return 0;
}
