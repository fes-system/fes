// SPDX-License-Identifier: GPL-3.0-or-later
// Bench for the shell's sound path (sim.py --audio): fes_mister_audio_lowpass.v
// passes constants and audible tones and stops faster ones, averages voices
// that a core plays in turn, and keeps a core's first step silent after the DC
// blocker.
#include "Vaudio_bench.h"
#include "verilated.h"
#include <algorithm>
#include <cmath>
#include <cstdio>
#include <cstdlib>

namespace {
constexpr double kClock = 50e6;
constexpr int kMillisecond = 50000;

void check(bool ok, const char* what)
{
	if (ok) return;
	std::fprintf(stderr, "FAIL: %s\n", what);
	std::exit(1);
}

struct Bench {
	Vaudio_bench t;
	int low = 0, high = 0, out_low = 0, out_high = 0;
	void clock(int value)
	{
		t.din = uint16_t(value);
		t.clk = 1; t.eval();
		t.clk = 0; t.eval();
		low = std::min<int>(low, int16_t(t.filtered));
		high = std::max<int>(high, int16_t(t.filtered));
		out_low = std::min<int>(out_low, int16_t(t.dout));
		out_high = std::max<int>(out_high, int16_t(t.dout));
	}
	void clear() { low = high = int16_t(t.filtered); out_low = out_high = int16_t(t.dout); }
	void hold(int value, int clocks) { for (int i = 0; i < clocks; ++i) clock(value); }
	double gain(double hertz)
	{
		const int settle = 2 * kMillisecond, span = 10 * kMillisecond;
		for (int i = 0; i < settle + span; ++i) {
			if (i == settle) clear();
			clock(int(std::lround(20000 * std::sin(2 * M_PI * hertz * i / kClock))));
		}
		return 20 * std::log10((high - low) / 40000.0);
	}
};
} // namespace

int main(int argc, char** argv)
{
	Verilated::commandArgs(argc, argv);
	Bench b;
	// At rest the output is the input, and it does not move at all: a single
	// step would start the DC blocker's settling time early.
	for (int level : {-32768, -7537, -1, 0, 1, 12345, 32767}) {
		b.hold(level, kMillisecond);
		b.clear();
		b.hold(level, kMillisecond);
		check(b.low == level && b.high == level, "a constant input does not come out as itself");
	}
	const struct { double hertz, low, high; } response[] = {
		{1000, -0.1, 0.1}, {10000, -0.5, 0.1}, {20000, -3, -2}, {48000, -24, -18}, {96000, -44, -35}};
	for (const auto& at : response) {
		const double gain = b.gain(at.hertz);
		std::printf("%6.0f Hz: %.2f dB\n", at.hertz, gain);
		check(gain > at.low && gain < at.high, "the filter's response is wrong");
	}
	// Three voices in turn, 96 kHz a round: their mean comes out, not the one
	// that is loudest.
	const int voice[] = {24000, 3000, -12000};
	int at = 0;
	auto turns = [&](int clocks) { for (int i = 0; i < clocks; ++i) b.clock(voice[at++ / 174 % 3]); };
	turns(kMillisecond);
	b.clear();
	turns(kMillisecond);
	std::printf("three voices with mean 5000: %d to %d\n", b.low, b.high);
	check(b.low > 4600 && b.high < 5400, "voices played in turn are not averaged");
	// Full-scale steps saturate.
	b.hold(-32768, kMillisecond);
	b.clear();
	b.hold(32767, kMillisecond);
	b.hold(-32768, kMillisecond);
	check(b.low == -32768 && b.high == 32767 && int16_t(b.t.filtered) == -32768, "a full-scale step wrapped");
	// The NES steps from -32768 to -7537 when its game starts.
	b.t.hold = 1;
	b.hold(-32768, kMillisecond);
	b.clear();
	b.t.hold = 0;
	b.hold(-32768, 200 * kMillisecond);
	b.hold(-7537, 120 * kMillisecond);
	std::printf("a core's first step: %d to %d\n", b.out_low, b.out_high);
	check(b.out_low == 0 && b.out_high == 0, "a core's step to its running level is heard");
	std::printf("fes.mister-shell sound path bench: PASS\n");
	return 0;
}
