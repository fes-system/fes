// SPDX-License-Identifier: GPL-3.0-or-later
#include "linux/cpu_hdmi.hpp"

#include <atomic>
#include <cassert>
#include <chrono>
#include <cstdio>
#include <cstring>
#include <memory>
#include <mutex>
#include <thread>
#include <vector>

namespace {

using mister::CpuHdmiAction;
using mister::CpuHdmiBackend;
using mister::CpuHdmiMapping;
using mister::CpuHdmiRequest;
using mister::CpuHdmiScaleMode;
using mister::CpuHdmiScaler;
using mister::CpuHdmiStatus;
using mister::CpuHdmiWorker;
using mister::Error;
using mister::ErrorCode;
using mister::MenuDisplayInfo;

constexpr std::uint32_t kCaptureMagic = 0x31435646u; // FVC1
constexpr unsigned kCaptureSlotWords = 2u * 1024u * 1024u / 4u;
constexpr unsigned kCaptureTrailerWordOffset = (2u * 1024u * 1024u - 64u) / 4u;
constexpr unsigned kScanoutSlotWords = 1280u * 720u;

std::uint32_t RefBlend(std::uint32_t a, std::uint32_t b, unsigned w)
{
	if (w == 0) return a | 0xFF000000u;
	const unsigned inv = 256u - w;
	const unsigned c0 = (((a & 0xFFu) * inv) + ((b & 0xFFu) * w) + 128u) >> 8;
	const unsigned c1 = ((((a >> 8) & 0xFFu) * inv) + (((b >> 8) & 0xFFu) * w) + 128u) >> 8;
	const unsigned c2 = ((((a >> 16) & 0xFFu) * inv) + (((b >> 16) & 0xFFu) * w) + 128u) >> 8;
	return 0xFF000000u | (c2 << 16) | (c1 << 8) | c0;
}

void RefScaleFrame(const std::vector<std::uint32_t>& src, unsigned src_w, unsigned src_h,
	CpuHdmiScaleMode mode, std::vector<std::uint32_t>* dst)
{
	dst->assign(kScanoutSlotWords, 0xFF000000u);
	auto axis = [mode](unsigned o, unsigned src_len, unsigned dst_len, unsigned* i0, unsigned* i1, unsigned* w) {
		if (mode == CpuHdmiScaleMode::nearest) {
			*i0 = *i1 = (o * src_len) / dst_len;
			*w = 0;
			return;
		}
		const long long max_pos = static_cast<long long>(src_len - 1) * 256;
		long long pos = (static_cast<long long>(2 * o + 1) * src_len * 256) / (2 * static_cast<long long>(dst_len)) - 128;
		if (pos < 0) pos = 0;
		if (pos > max_pos) pos = max_pos;
		*i0 = static_cast<unsigned>(pos >> 8);
		*i1 = (*i0 + 1 < src_len) ? (*i0 + 1) : *i0;
		*w = static_cast<unsigned>(pos & 255);
	};
	for (unsigned oy = 0; oy < 720; ++oy) {
		unsigned y0 = 0, y1 = 0, yw = 0;
		axis(oy, src_h, 720, &y0, &y1, &yw);
		for (unsigned ox = 0; ox < 960; ++ox) {
			unsigned x0 = 0, x1 = 0, xw = 0;
			axis(ox, src_w, 960, &x0, &x1, &xw);
			const std::uint32_t h0 = RefBlend(src[y0 * 800 + x0], src[y0 * 800 + x1], xw);
			const std::uint32_t h1 = RefBlend(src[y1 * 800 + x0], src[y1 * 800 + x1], xw);
			(*dst)[oy * 1280 + 160 + ox] = RefBlend(h0, h1, yw);
		}
	}
}

void TestScalerModesAndResolutions()
{
	CpuHdmiScaler scaler;
	struct Case { unsigned w, h; CpuHdmiScaleMode mode; };
	const Case cases[] = {
		{320, 400, CpuHdmiScaleMode::nearest},
		{320, 400, CpuHdmiScaleMode::bilinear},
		{720, 400, CpuHdmiScaleMode::bilinear},
		{640, 480, CpuHdmiScaleMode::nearest},
		{800, 600, CpuHdmiScaleMode::bilinear},
		{1, 1, CpuHdmiScaleMode::bilinear},
	};
	for (const auto& c : cases) {
		std::vector<std::uint32_t> src(800u * c.h, 0u);
		for (unsigned y = 0; y < c.h; ++y) {
			for (unsigned x = 0; x < c.w; ++x) {
				const std::uint32_t r = (x * 7u + y * 3u) & 0xFFu;
				const std::uint32_t g = (x * 5u + y * 11u) & 0xFFu;
				const std::uint32_t b = (x * 13u + y * 17u) & 0xFFu;
				// Deliberately leave top byte 0 (as FPGA FVC1 writes BGRX).
				src[y * 800u + x] = (r << 16) | (g << 8) | b;
			}
		}
		std::vector<std::uint32_t> got(kScanoutSlotWords, 0x12345678u);
		std::vector<std::uint32_t> expected;
		RefScaleFrame(src, c.w, c.h, c.mode, &expected);
		scaler.ScaleFrame(src.data(), 800u, c.w, c.h, c.mode, got.data(), 1280u);
		for (unsigned y = 0; y < 720; ++y) {
			for (unsigned x = 0; x < 160; ++x) {
				assert(got[y * 1280u + x] == 0xFF000000u);
				assert(got[y * 1280u + 1120u + x] == 0xFF000000u);
			}
			for (unsigned x = 160; x < 1120; ++x) {
				assert((got[y * 1280u + x] >> 24) == 0xFFu);
				assert(got[y * 1280u + x] == expected[y * 1280u + x]);
			}
		}
	}
}

struct FakeCaptureRig {
	std::vector<std::uint32_t> capture_mem;
	std::vector<std::uint32_t> scanout_mem;
	std::atomic<std::uint8_t> back_slot{1};
	std::atomic<std::uint32_t> displayed_sequence{0};
	std::atomic<bool> opened{false};
	std::atomic<bool> closed{false};
	std::atomic<bool> fail_present{false};
	std::atomic<bool> race_next_back_slot{false};
	std::atomic<unsigned> present_calls{0};
	std::atomic<std::uint32_t> next_present_underflows{0};
	std::mutex publish_mutex;

	FakeCaptureRig()
		: capture_mem(3u * kCaptureSlotWords, 0u),
		  scanout_mem(2u * kScanoutSlotWords, 0u) {}

	void PublishCapture(unsigned slot, std::uint32_t seq, unsigned w, unsigned h, std::uint32_t color)
	{
		std::lock_guard<std::mutex> lock(publish_mutex);
		auto* base = capture_mem.data() + slot * kCaptureSlotWords;
		auto* trailer = base + kCaptureTrailerWordOffset;
		__atomic_store_n(&trailer[0], 0u, __ATOMIC_RELEASE); // invalidate first, matching FPGA writer
		for (unsigned y = 0; y < h; ++y) {
			for (unsigned x = 0; x < w; ++x)
				base[y * 800u + x] = color & 0x00FFFFFFu;
		}
		trailer[1] = (h << 16) | w;
		trailer[4] = kCaptureMagic;
		__atomic_store_n(&trailer[0], seq, __ATOMIC_RELEASE);
	}

	void MutateTrailerSequence(unsigned slot, std::uint32_t seq)
	{
		auto* base = capture_mem.data() + slot * kCaptureSlotWords;
		__atomic_store_n(&base[kCaptureTrailerWordOffset], seq, __ATOMIC_RELEASE);
	}
};

class FakeCpuHdmiBackend final : public CpuHdmiBackend {
public:
	explicit FakeCpuHdmiBackend(FakeCaptureRig& rig) : rig_(rig) {}

	Error Open(CpuHdmiMapping* mapping) override
	{
		for (unsigned i = 0; i < 3; ++i) {
			auto* base = rig_.capture_mem.data() + i * kCaptureSlotWords;
			mapping->capture_slots[i] = base;
			mapping->capture_trailers[i] = base + kCaptureTrailerWordOffset;
		}
		for (unsigned i = 0; i < 2; ++i)
			mapping->scanout_slots[i] = rig_.scanout_mem.data() + i * kScanoutSlotWords;
		rig_.opened.store(true);
		rig_.closed.store(false);
		return {};
	}

	void Close() override
	{
		rig_.closed.store(true);
	}

	Error BackSlot(std::uint8_t* slot) override
	{
		if (rig_.race_next_back_slot.exchange(false)) {
			// Mutate slot 0's sequence mid-read to simulate FPGA wrapping into it.
			rig_.MutateTrailerSequence(0, 999);
		}
		*slot = rig_.back_slot.load();
		return {};
	}

	Error Present(std::uint8_t slot, std::uint32_t poll_us, MenuDisplayInfo* info) override
	{
		(void)poll_us;
		if (rig_.fail_present.load())
			return {ErrorCode::io_failed, "simulated scanout fault", "menu"};
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
		const std::uint32_t seq = rig_.displayed_sequence.fetch_add(1) + 1u;
		rig_.back_slot.store(slot ^ 1u);
		rig_.present_calls.fetch_add(1);
		*info = {};
		info->displayed_sequence = seq;
		info->underflows = rig_.next_present_underflows.exchange(0);
		info->submit_us = 25;
		info->scanout_wait_us = 1000;
		return {};
	}

private:
	FakeCaptureRig& rig_;
};

void TestWorkerLifecycleSkippingAndTelemetry()
{
	FakeCaptureRig rig;
	// Stale pre-existing DDR frame must be ignored.
	rig.PublishCapture(0, 99, 320, 400, 0x00112233u);

	CpuHdmiWorker worker;
	CpuHdmiRequest req;
	req.action = CpuHdmiAction::start;
	req.scale = CpuHdmiScaleMode::nearest;
	req.realtime = false;
	req.poll_us = 50;
	CpuHdmiStatus status;
	assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());
	assert(status.state == "running");
	assert(rig.opened.load());

	std::this_thread::sleep_for(std::chrono::milliseconds(10));
	assert(worker.Status().frames_presented == 0);

	// Publish frame 100 with an isolated 3 underflows, then burst 101..103 cleanly to verify
	// cumulative underflow preservation and newest-frame selection.
	rig.next_present_underflows.store(3);
	rig.PublishCapture(1, 100, 320, 400, 0x00102030u);
	for (int i = 0; i < 200 && rig.present_calls.load() < 1; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	assert(rig.present_calls.load() >= 1);

	// Check scanout pixels in slot 1 (first back_slot) have opaque alpha and scaled color.
	const std::uint32_t* slot1 = rig.scanout_mem.data() + kScanoutSlotWords;
	assert(slot1[0] == 0xFF000000u);
	assert(slot1[160] == 0xFF102030u);
	assert(slot1[1119] == 0xFF102030u);
	assert(slot1[1120] == 0xFF000000u);

	// Publish frame 103 on slot 2 (simulating frames 101..102 skipped while waiting on scanout).
	rig.PublishCapture(2, 103, 320, 400, 0x00445566u);
	for (int i = 0; i < 200 && worker.Status().last_source_sequence < 103; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));

	// Trigger a slot race on the next frame (slot 0 -> seq 104, mutated to 999 during BackSlot).
	rig.race_next_back_slot.store(true);
	rig.PublishCapture(0, 104, 320, 400, 0x00556677u);
	for (int i = 0; i < 200 && worker.Status().slot_races < 1; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));

	const CpuHdmiStatus live = worker.Status();
	assert(live.state == "running");
	assert(live.frames_presented >= 2);
	assert(live.source_frames_skipped >= 2);
	assert(live.slot_races >= 1);
	assert(live.underflows == 3);
	assert(live.source_width == 320 && live.source_height == 400);
	assert(live.capture_wait.calls >= 2);
	assert(live.scale_write.calls >= 2);
	assert(live.publish.calls >= 2 && live.publish.total_ns > 0);
	assert(live.scanout_wait.calls >= 2 && live.scanout_wait.total_ns > 0);
	assert(live.capture_to_publish.calls >= 2);
	assert(live.capture_to_displayed.calls >= 2);
	assert(live.frame_interval.calls >= 1);

	const CpuHdmiStatus stopped = worker.Stop();
	assert(stopped.state == "stopped");
	assert(!worker.Running());
	assert(rig.closed.load());
}

void TestWorkerFailurePropagation()
{
	FakeCaptureRig rig;
	rig.fail_present.store(true);
	CpuHdmiWorker worker;
	CpuHdmiRequest req;
	req.action = CpuHdmiAction::start;
	req.realtime = false;
	req.poll_us = 50;
	CpuHdmiStatus status;
	assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());
	rig.PublishCapture(0, 1, 320, 400, 0x00ABCDEFu);
	for (int i = 0; i < 400 && worker.Running(); ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	const CpuHdmiStatus failed = worker.Status();
	assert(!worker.Running());
	assert(failed.state == "failed");
	assert(failed.error == "simulated scanout fault");
	assert(rig.closed.load());
	(void)worker.Stop();
}

void TestScaleBandBitExactWithScaleFrame()
{
	CpuHdmiScaler scaler;
	struct Case { unsigned w, h; CpuHdmiScaleMode mode; };
	const Case cases[] = {
		{320, 400, CpuHdmiScaleMode::nearest},
		{320, 400, CpuHdmiScaleMode::bilinear},
		{720, 400, CpuHdmiScaleMode::nearest},
		{720, 400, CpuHdmiScaleMode::bilinear},
	};
	const std::vector<std::vector<unsigned>> cuts_list = {
		{0, 90, 180, 270, 360, 450, 540, 630, 720},   // 8 uniform stripes
		{0, 72, 144, 216, 288, 360, 432, 504, 576, 648, 720}, // 10 uniform stripes
		{0, 13, 177, 511, 720},                        // uneven seams
		{88, 89, 90, 91, 92},                          // single-row stripes across seam
	};
	for (const auto& c : cases) {
		std::vector<std::uint32_t> src(800u * c.h, 0u);
		for (unsigned y = 0; y < c.h; ++y) {
			for (unsigned x = 0; x < c.w; ++x) {
				const std::uint32_t r = (x * 11u + y * 5u + 17u) & 0xFFu;
				const std::uint32_t g = (x * 3u + y * 13u + 29u) & 0xFFu;
				const std::uint32_t b = (x * 7u + y * 19u + 43u) & 0xFFu;
				src[y * 800u + x] = (r << 16) | (g << 8) | b;
			}
		}
		std::vector<std::uint32_t> full(kScanoutSlotWords, 0u);
		scaler.ScaleFrame(src.data(), 800u, c.w, c.h, c.mode, full.data(), 1280u);

		// Empty / reversed / out-of-range bounds are safe no-ops.
		unsigned sy_begin = 99, sy_end = 99;
		CpuHdmiScaler::SourceRowsForBand(c.h, c.mode, 100, 100, &sy_begin, &sy_end);
		assert(sy_begin == 0 && sy_end == 0);
		CpuHdmiScaler::SourceRowsForBand(c.h, c.mode, 800, 900, &sy_begin, &sy_end);
		assert(sy_begin == 0 && sy_end == 0);

		for (const auto& cuts : cuts_list) {
			std::vector<std::uint32_t> banded(kScanoutSlotWords, 0x11223344u);
			for (std::size_t i = 0; i + 1 < cuts.size(); ++i) {
				const unsigned oy_begin = cuts[i];
				const unsigned oy_end = cuts[i + 1];
				CpuHdmiScaler::SourceRowsForBand(c.h, c.mode, oy_begin, oy_end, &sy_begin, &sy_end);
				assert(sy_begin < sy_end && sy_end <= c.h);

				// Poison all source rows outside [sy_begin, sy_end) to prove ScaleBand
				// never reads outside the computed source row range.
				std::vector<std::uint32_t> masked(src.size(), 0x00DEADBEEFu);
				for (unsigned sy = sy_begin; sy < sy_end; ++sy)
					std::memcpy(&masked[sy * 800u], &src[sy * 800u], c.w * sizeof(std::uint32_t));
				scaler.ScaleBand(masked.data(), 800u, c.w, c.h, c.mode,
					banded.data(), 1280u, oy_begin, oy_end);
			}
			for (unsigned oy = cuts.front(); oy < cuts.back(); ++oy) {
				for (unsigned ox = 0; ox < 1280; ++ox)
					assert(banded[oy * 1280u + ox] == full[oy * 1280u + ox]);
			}
		}
	}
}

} // namespace

int main()
{
	TestScalerModesAndResolutions();
	TestScaleBandBitExactWithScaleFrame();
	TestWorkerLifecycleSkippingAndTelemetry();
	TestWorkerFailurePropagation();
	std::puts("cpu_hdmi_test: passed");
	return 0;
}
