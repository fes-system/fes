// SPDX-License-Identifier: GPL-3.0-or-later
#include "linux/cpu_hdmi.hpp"
#include "native/de25_nds_display.hpp"
#include "native/sha256.hpp"

#include <algorithm>
#include <atomic>
#include <cassert>
#include <chrono>
#include <cstdio>
#include <cstring>
#include <fcntl.h>
#include <memory>
#include <mutex>
#include <sys/mman.h>
#include <sys/stat.h>
#include <thread>
#include <unistd.h>
#include <vector>

namespace {

using mister::CpuHdmiAction;
using mister::CpuHdmiBackend;
using mister::CpuHdmiBandHelper;
using mister::CpuHdmiCaptureFormat;
using mister::CpuHdmiCrtMode;
using mister::CpuHdmiDeliveryMode;
using mister::CpuHdmiMapping;
using mister::CpuHdmiOverlayView;
using mister::CpuHdmiPicture;
using mister::CpuHdmiRequest;
using mister::CpuHdmiRotation;
using mister::CpuHdmiScaleMode;
using mister::CpuHdmiScaler;
using mister::CpuHdmiStatus;
using mister::CpuHdmiWorker;
using mister::Error;
using mister::ErrorCode;
using mister::MenuDisplayInfo;

constexpr std::uint32_t kCaptureMagic = 0x31435646u;       // FVC1
constexpr std::uint32_t kCaptureMagicRgb565 = 0x36355646u; // FV56
constexpr std::uint32_t kCaptureMagicBgr888 = 0x34325646u; // FV24
constexpr std::uint32_t kCaptureMagicIndex8 = 0x31495646u; // FVI1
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
	CpuHdmiScaleMode mode, std::vector<std::uint32_t>* dst, unsigned width = 960)
{
	const unsigned left = (1280 - width) / 2;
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
		for (unsigned ox = 0; ox < width; ++ox) {
			unsigned x0 = 0, x1 = 0, xw = 0;
			axis(ox, src_w, width, &x0, &x1, &xw);
			const std::uint32_t h0 = RefBlend(src[y0 * 800 + x0], src[y0 * 800 + x1], xw);
			const std::uint32_t h1 = RefBlend(src[y1 * 800 + x0], src[y1 * 800 + x1], xw);
			(*dst)[oy * 1280 + left + ox] = RefBlend(h0, h1, yw);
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
	std::atomic<bool> hold_present{false};
	std::atomic<bool> present_held{false};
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

	void SetCaptureProgress(unsigned slot, std::uint32_t token, bool frame_valid,
		unsigned w, unsigned h, unsigned write_line)
	{
		auto* trailer = capture_mem.data() + slot * kCaptureSlotWords + kCaptureTrailerWordOffset;
		const std::uint32_t hi = (1u << 31) |
			((frame_valid ? 1u : 0u) << 30) |
			((h & 0x3FFu) << 20) |
			((w & 0x3FFu) << 10) |
			(write_line & 0x3FFu);
		__atomic_store_n(&trailer[7], hi, __ATOMIC_RELEASE);
		__atomic_store_n(&trailer[6], token, __ATOMIC_RELEASE);
	}

	void WriteCaptureRows(unsigned slot, unsigned y0, unsigned y1, unsigned w, std::uint32_t color)
	{
		auto* base = capture_mem.data() + slot * kCaptureSlotWords;
		for (unsigned y = y0; y < y1; ++y) {
			for (unsigned x = 0; x < w; ++x)
				base[y * 800u + x] = color & 0x00FFFFFFu;
		}
	}

	void SetFormatTrailer(unsigned slot, std::uint32_t token, std::uint32_t magic)
	{
		auto* trailer = capture_mem.data() + slot * kCaptureSlotWords + kCaptureTrailerWordOffset;
		__atomic_store_n(&trailer[11], magic, __ATOMIC_RELEASE);
		__atomic_store_n(&trailer[10], token, __ATOMIC_RELEASE);
	}

	void WriteIndex8Palette(unsigned slot, const std::uint32_t palette[256])
	{
		auto* pal = capture_mem.data() + slot * kCaptureSlotWords +
			CpuHdmiScaler::kCapturePaletteWordOffset;
		std::memcpy(pal, palette, 256u * sizeof(std::uint32_t));
	}

	void WriteIndex8Rows(unsigned slot, unsigned y0, unsigned y1, unsigned w,
		const std::uint8_t* indices, unsigned src_stride_bytes)
	{
		auto* base = capture_mem.data() + slot * kCaptureSlotWords;
		auto* dst_bytes = reinterpret_cast<std::uint8_t*>(base);
		for (unsigned y = y0; y < y1; ++y) {
			std::memcpy(dst_bytes + y * (CpuHdmiScaler::kCaptureIndex8StrideWords * 4u),
				indices + y * src_stride_bytes, w);
		}
	}

	void CommitCapture(unsigned slot, std::uint32_t seq, unsigned w, unsigned h,
		std::uint32_t magic = kCaptureMagic)
	{
		auto* trailer = capture_mem.data() + slot * kCaptureSlotWords + kCaptureTrailerWordOffset;
		trailer[1] = (h << 16) | w;
		trailer[4] = magic;
		__atomic_store_n(&trailer[0], seq, __ATOMIC_RELEASE);
	}

	void PublishIndex8Capture(unsigned slot, std::uint32_t seq, unsigned w, unsigned h,
		const std::uint32_t palette[256], const std::uint8_t* indices, unsigned src_stride_bytes)
	{
		std::lock_guard<std::mutex> lock(publish_mutex);
		auto* trailer = capture_mem.data() + slot * kCaptureSlotWords + kCaptureTrailerWordOffset;
		__atomic_store_n(&trailer[0], 0u, __ATOMIC_RELEASE);
		WriteIndex8Palette(slot, palette);
		SetFormatTrailer(slot, seq, kCaptureMagicIndex8);
		WriteIndex8Rows(slot, 0u, h, w, indices, src_stride_bytes);
		CommitCapture(slot, seq, w, h, kCaptureMagicIndex8);
	}

	void SetRasterBeacon(std::uint32_t frame, std::uint32_t raster_v)
	{
		auto* trailer0 = capture_mem.data() + kCaptureTrailerWordOffset;
		const std::uint32_t word = ((frame & 0x3FFFFFu) << 10) | (raster_v & 0x3FFu);
		__atomic_store_n(&trailer0[8], word, __ATOMIC_RELEASE);
		__atomic_store_n(&trailer0[9], 0x52415354u, __ATOMIC_RELEASE); // "RAST"
	}

	// A direct frame: the slot has only the trailer.
	void CommitDirect(unsigned slot, std::uint32_t seq, std::uint32_t offset, std::uint32_t stride,
		unsigned w = 1280, unsigned h = 720)
	{
		auto* trailer = capture_mem.data() + slot * kCaptureSlotWords + kCaptureTrailerWordOffset;
		__atomic_store_n(&trailer[0], 0u, __ATOMIC_RELEASE);
		trailer[1] = 0;
		trailer[6] = trailer[7] = 0;
		trailer[4] = 0x31445646u; // "FVD1"
		trailer[12] = offset;
		trailer[13] = stride;
		trailer[14] = (h << 16) | w;
		__atomic_store_n(&trailer[0], seq, __ATOMIC_RELEASE);
	}

	std::vector<std::uint32_t> direct_mem; // from window offset 0x08000000
	std::atomic<std::uint32_t> poll_underflows{0};
	std::atomic<unsigned> poll_calls{0};
	bool support_crop = false;
	std::atomic<unsigned> picture_width{960};
	std::atomic<CpuHdmiRotation> rotation{CpuHdmiRotation::none};
	std::atomic<bool> crop_960{false};
	std::atomic<bool> last_presented_crop{false};
	std::atomic<unsigned> crop_calls{0};
	std::mutex crop_mutex;
	std::vector<bool> crop_history;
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
		if (!rig_.direct_mem.empty()) mapping->direct_frames = rig_.direct_mem.data();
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
		while (rig_.hold_present.load()) {
			rig_.present_held.store(true);
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		}
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
		const std::uint32_t seq = rig_.displayed_sequence.fetch_add(1) + 1u;
		rig_.back_slot.store(slot ^ 1u);
		rig_.last_presented_crop.store(rig_.crop_960.load());
		rig_.present_calls.fetch_add(1);
		*info = {};
		info->enabled = true;
		info->configured = true;
		info->displayed_sequence = seq;
		info->underflows = rig_.next_present_underflows.exchange(0);
		info->submit_us = 25;
		info->scanout_wait_us = 1000;
		return {};
	}

	Error PollScanout(MenuDisplayInfo* info) override
	{
		rig_.poll_calls.fetch_add(1);
		*info = {};
		info->enabled = true;
		info->configured = true;
		info->displayed_sequence = rig_.displayed_sequence.load();
		info->underflows = rig_.poll_underflows.load();
		return {};
	}

	Error SetScanoutCrop(bool crop_960) override
	{
		if (!rig_.support_crop)
			return {ErrorCode::unsupported_interface, "crop unsupported in mock", "menu"};
		rig_.crop_960.store(crop_960);
		rig_.crop_calls.fetch_add(1);
		{
			std::lock_guard<std::mutex> lock(rig_.crop_mutex);
			rig_.crop_history.push_back(crop_960);
		}
		return {};
	}

	Error DuplicateCaptureWindow(int* fd, std::uint64_t* offset_bytes, std::uint64_t* view_bytes) override
	{
		if (!capture_fd_enabled_) {
			return {ErrorCode::unsupported_interface, "no capture window", "capture"};
		}
		if (fd == nullptr || offset_bytes == nullptr || view_bytes == nullptr) {
			return {ErrorCode::invalid_request, "missing output", "capture"};
		}
		const int dup_fd = fcntl(capture_memfd_, F_DUPFD_CLOEXEC, 0);
		if (dup_fd < 0) return {ErrorCode::io_failed, "dup failed", "capture"};
		*fd = dup_fd;
		*offset_bytes = capture_offset_;
		*view_bytes = capture_view_bytes_;
		return {};
	}

	void EnableCaptureMemfd(int fd, std::uint64_t offset, std::uint64_t view_bytes)
	{
		capture_fd_enabled_ = true;
		capture_memfd_ = fd;
		capture_offset_ = offset;
		capture_view_bytes_ = view_bytes;
	}

	CpuHdmiPicture Picture() override
	{
		CpuHdmiPicture picture;
		picture.width = rig_.picture_width.load();
		picture.rotation = rig_.rotation.load();
		return picture;
	}

private:
	FakeCaptureRig& rig_;
	bool capture_fd_enabled_ = false;
	int capture_memfd_ = -1;
	std::uint64_t capture_offset_ = 0;
	std::uint64_t capture_view_bytes_ = 0;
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

	// Publish frame 100 with an isolated 3 underflows, then clean frame 103 (0 delta),
	// verifying cumulative underflows are preserved.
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

// A Mega-CD disc with the 32X boot ROMs holds the core in reset while it is
// sent. The capture then clears its trailers and counts from 1 again.
void TestWorkerFollowsACaptureRestart()
{
	for (const auto mode : {CpuHdmiDeliveryMode::frame, CpuHdmiDeliveryMode::stripe}) {
		FakeCaptureRig rig;
		CpuHdmiWorker worker;
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = mode;
		req.scale = CpuHdmiScaleMode::nearest;
		req.realtime = false;
		req.poll_us = 50;
		CpuHdmiStatus status;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());
		auto shown = [&](std::uint32_t sequence) {
			for (int i = 0; i < 1000 && worker.Status().last_source_sequence != sequence; ++i)
				std::this_thread::sleep_for(std::chrono::milliseconds(1));
			return worker.Status().last_source_sequence == sequence;
		};
		for (std::uint32_t seq = 4194; seq <= 4196; ++seq) {
			rig.PublishCapture(seq % 3, seq, 320, 224, 0x00102030u);
			assert(shown(seq));
		}
		for (unsigned slot = 0; slot < 3; ++slot) rig.MutateTrailerSequence(slot, 0);
		for (std::uint32_t seq = 1; seq <= 4; ++seq) {
			rig.PublishCapture((seq - 1) % 3, seq, 320, 224, 0x00405060u);
			assert(shown(seq));
		}
		const CpuHdmiStatus stopped = worker.Stop();
		assert(stopped.frames_presented == 7);
		assert(stopped.source_frames_skipped == 0);
	}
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

void RefApplyCrt(const std::vector<std::uint32_t>& unmasked, unsigned src_h, CpuHdmiCrtMode crt,
	std::vector<std::uint32_t>* dst, unsigned width = 960)
{
	// Masks and bloom run over the columns a picture is drawn in: the centre
	// 960, or all 1280 for a wider one. What spreads past the picture is cut.
	const unsigned canvas = width > 960 ? 1280 : 960;
	const unsigned left = (1280 - canvas) / 2;
	const unsigned bloom = canvas / 4;
	*dst = unmasked;
	if (crt == CpuHdmiCrtMode::none) return;

	auto pack = [](unsigned r, unsigned g, unsigned b) -> std::uint32_t {
		return 0xFF000000u | (r << 16) | (g << 8) | b;
	};
	auto scale_px = [](std::uint32_t px, std::uint32_t gword) -> std::uint32_t {
		const unsigned c0 = ((px & 0xFFu) * ((gword & 0xFFu) + 1u)) >> 8;
		const unsigned c1 = (((px >> 8) & 0xFFu) * (((gword >> 8) & 0xFFu) + 1u)) >> 8;
		const unsigned c2 = (((px >> 16) & 0xFFu) * (((gword >> 16) & 0xFFu) + 1u)) >> 8;
		return 0xFF000000u | (c2 << 16) | (c1 << 8) | c0;
	};
	std::vector<std::vector<std::uint32_t>> bloom_h;
	if (crt == CpuHdmiCrtMode::crt_full) {
		bloom_h.assign(720, std::vector<std::uint32_t>(bloom, 0));
		for (unsigned oy = 0; oy < 720; ++oy) {
			std::vector<std::uint32_t> bright(bloom, 0);
			for (unsigned bx = 0; bx < bloom; ++bx) {
				const std::uint32_t* p = &unmasked[oy * 1280 + left + bx * 4];
				std::uint32_t packed = 0;
				for (unsigned s = 0; s <= 16; s += 8) {
					const unsigned avg = (((p[0] >> s) & 0xFFu) + ((p[1] >> s) & 0xFFu) +
						((p[2] >> s) & 0xFFu) + ((p[3] >> s) & 0xFFu)) >> 2;
					const unsigned d = avg > 152u ? (avg - 152u) : 0u;
					packed |= (std::min(255u, d + (d >> 1)) << s);
				}
				bright[bx] = packed;
			}
			auto tap = [&bright, bloom](int i) {
				if (i < 0) return bright[0];
				if (i >= int(bloom)) return bright[bloom - 1];
				return bright[i];
			};
			for (int bx = 0; bx < int(bloom); ++bx) {
				const std::uint32_t b0 = tap(bx - 2), b1 = tap(bx - 1), b2 = tap(bx), b3 = tap(bx + 1), b4 = tap(bx + 2);
				std::uint32_t packed = 0;
				for (unsigned s = 0; s <= 16; s += 8) {
					const unsigned sum = ((b0 >> s) & 0xFFu) + 4u * ((b1 >> s) & 0xFFu) +
						6u * ((b2 >> s) & 0xFFu) + 4u * ((b3 >> s) & 0xFFu) + ((b4 >> s) & 0xFFu);
					packed |= (((sum + 8u) >> 4) << s);
				}
				bloom_h[oy][bx] = packed;
			}
		}
	}

	const std::uint32_t grille[3] = { pack(255, 196, 196), pack(196, 255, 196), pack(196, 196, 255) };
	const std::uint32_t sm_e[3] = { pack(255, 192, 192), pack(192, 255, 192), pack(192, 192, 255) };
	const std::uint32_t sm_o[3] = { pack(240, 180, 180), pack(180, 240, 180), pack(180, 180, 240) };

	for (unsigned oy = 0; oy < 720; ++oy) {
		const unsigned rem = ((2u * oy + 1u) * src_h) % 1440u;
		const unsigned u = (rem * 256u + 720u) / 1440u;
		const unsigned d = (u >= 128u) ? (u - 128u) : (128u - u);
		const unsigned drop = (d * d * 135u) >> 14;
		const unsigned scan_gain = std::max(120u, 255u > drop ? (255u - drop) : 120u);
		const std::uint32_t scan_w = pack(scan_gain, scan_gain, scan_gain);

		for (unsigned ox = 0; ox < canvas; ++ox) {
			std::uint32_t px = unmasked[oy * 1280 + left + ox];
			if (crt == CpuHdmiCrtMode::grille || crt == CpuHdmiCrtMode::crt_full)
				px = scale_px(px, grille[ox % 3]);
			else if (crt == CpuHdmiCrtMode::shadow_mask)
				px = scale_px(px, (oy & 1u) ? sm_o[(ox + 1u) % 3] : sm_e[ox % 3]);
			if (scan_gain != 255u) px = scale_px(px, scan_w);
			if (crt == CpuHdmiCrtMode::crt_full) {
				const unsigned bx = ox / 4;
				const std::uint32_t t0 = bloom_h[oy >= 4 ? oy - 4 : 0][bx];
				const std::uint32_t t1 = bloom_h[oy >= 2 ? oy - 2 : 0][bx];
				const std::uint32_t t2 = bloom_h[oy][bx];
				const std::uint32_t t3 = bloom_h[std::min(719u, oy + 2u)][bx];
				const std::uint32_t t4 = bloom_h[std::min(719u, oy + 4u)][bx];
				std::uint32_t out_px = 0xFF000000u;
				for (unsigned s = 0; s <= 16; s += 8) {
					const unsigned sum = ((t0 >> s) & 0xFFu) + 4u * ((t1 >> s) & 0xFFu) +
						6u * ((t2 >> s) & 0xFFu) + 4u * ((t3 >> s) & 0xFFu) + ((t4 >> s) & 0xFFu);
					const unsigned halo = (((sum + 8u) >> 4) * 96u + 128u) >> 8;
					const unsigned lit = std::min(255u, ((px >> s) & 0xFFu) + halo);
					out_px |= (lit << s);
				}
				px = out_px;
			}
			(*dst)[oy * 1280 + left + ox] = px;
		}
	}
	for (unsigned oy = 0; oy < 720; ++oy)
		for (unsigned x = 0; x < 1280; ++x)
			if (x < (1280 - width) / 2 || x >= (1280 - width) / 2 + width) (*dst)[oy * 1280 + x] = 0xFF000000u;
}

void TestCrtScalarReferenceAndScaleBandBitExact()
{
	CpuHdmiScaler scaler;
	const CpuHdmiCrtMode crts[] = {
		CpuHdmiCrtMode::none,
		CpuHdmiCrtMode::scanlines,
		CpuHdmiCrtMode::grille,
		CpuHdmiCrtMode::shadow_mask,
		CpuHdmiCrtMode::crt_full,
	};
	struct Case { unsigned w, h; CpuHdmiScaleMode scale; };
	const Case cases[] = {
		{320, 400, CpuHdmiScaleMode::nearest},
		{320, 400, CpuHdmiScaleMode::bilinear},
		{640, 480, CpuHdmiScaleMode::nearest},
		{640, 480, CpuHdmiScaleMode::bilinear},
		{720, 400, CpuHdmiScaleMode::nearest},
		{720, 400, CpuHdmiScaleMode::bilinear},
		{800, 600, CpuHdmiScaleMode::nearest},
		{800, 600, CpuHdmiScaleMode::bilinear},
		{1, 1, CpuHdmiScaleMode::bilinear},
		{3, 5, CpuHdmiScaleMode::nearest},
		{319, 200, CpuHdmiScaleMode::bilinear},
		{512, 384, CpuHdmiScaleMode::nearest},
		{721, 401, CpuHdmiScaleMode::bilinear},
	};
	for (const auto& c : cases) {
		std::vector<std::uint32_t> src(800u * c.h, 0xCAFEBABEu);
		for (unsigned y = 0; y < c.h; ++y) {
			for (unsigned x = 0; x < c.w; ++x) {
				// Include bright regions (>200) to exercise crt_full bloom + saturation.
				const std::uint32_t r = ((x * 13u + y * 7u) % 256u);
				const std::uint32_t g = ((x * 5u + y * 19u + 80u) % 256u);
				const std::uint32_t b = ((x * 11u + y * 3u + 120u) % 256u);
				src[y * 800u + x] = (r << 16) | (g << 8) | b;
			}
		}
		std::vector<std::uint32_t> unmasked;
		RefScaleFrame(src, c.w, c.h, c.scale, &unmasked);

		for (CpuHdmiCrtMode crt : crts) {
			std::vector<std::uint32_t> expected;
			RefApplyCrt(unmasked, c.h, crt, &expected);

			std::vector<std::uint32_t> full(kScanoutSlotWords, 0u);
			scaler.ScaleFrame(src.data(), 800u, c.w, c.h, c.scale, crt, full.data(), 1280u);
			for (std::size_t idx = 0; idx < kScanoutSlotWords; ++idx)
				assert(full[idx] == expected[idx]);

			// Verify ScaleBand across 8 stripes matches ScaleFrame bit-for-bit,
			// with rows outside SourceRowsForBand poisoned.
			std::vector<std::uint32_t> banded(kScanoutSlotWords, 0xFF000000u);
			for (unsigned s = 0; s < 8; ++s) {
				const unsigned oy0 = (s * 720u) / 8u;
				const unsigned oy1 = ((s + 1u) * 720u) / 8u;
				unsigned sy0 = 0, sy1 = 0;
				CpuHdmiScaler::SourceRowsForBand(c.h, c.scale, crt, oy0, oy1, &sy0, &sy1);
				assert(sy0 < sy1 && sy1 <= c.h);
				std::vector<std::uint32_t> masked(src.size(), 0x00DEADBEEFu);
				for (unsigned sy = sy0; sy < sy1; ++sy)
					std::memcpy(&masked[sy * 800u], &src[sy * 800u], c.w * sizeof(std::uint32_t));
				scaler.ScaleBand(masked.data(), 800u, c.w, c.h, c.scale, crt,
					banded.data(), 1280u, oy0, oy1);
			}
			for (std::size_t idx = 0; idx < kScanoutSlotWords; ++idx)
				assert(banded[idx] == full[idx]);

			// Verify ClearPillarboxes + ScaleBandEx contiguous frame_token cache
			// (without rewriting pillarboxes) matches full bit-for-bit.
			std::vector<std::uint32_t> cached_out(kScanoutSlotWords, 0x12345678u);
			scaler.ClearPillarboxes(cached_out.data(), 1280u);
			for (unsigned s = 0; s < 8; ++s) {
				const unsigned oy0 = (s * 720u) / 8u;
				const unsigned oy1 = ((s + 1u) * 720u) / 8u;
				scaler.ScaleBandEx(src.data(), 800u, c.w, c.h, c.scale, crt,
					cached_out.data(), 1280u, oy0, oy1, false, 777u);
			}
			for (std::size_t idx = 0; idx < kScanoutSlotWords; ++idx)
				assert(cached_out[idx] == full[idx]);
		}
	}

	// Verify tightly-allocated src (stride == src_w, no padding past src_w) for all
	// specialized widths, and verify frame_token change / out-of-order bands never
	// serve stale cached rows.
	const unsigned spec_widths[] = {320u, 640u, 720u, 800u};
	for (unsigned w : spec_widths) {
		for (CpuHdmiScaleMode sm : {CpuHdmiScaleMode::nearest, CpuHdmiScaleMode::bilinear}) {
			const unsigned h = 400u;
			std::vector<std::uint32_t> tight_src(w * h, 0u);
			for (unsigned y = 0; y < h; ++y)
				for (unsigned x = 0; x < w; ++x)
					tight_src[y * w + x] = ((x * 7u + y * 11u) & 0xFFu) |
						((((x * 17u + y * 3u) & 0xFFu) << 8)) |
						((((x * 5u + y * 23u) & 0xFFu) << 16));
			std::vector<std::uint32_t> ref_unmasked, ref_crt;
			// Build 800-stride copy for RefScaleFrame
			std::vector<std::uint32_t> padded(800u * h, 0u);
			for (unsigned y = 0; y < h; ++y)
				std::memcpy(&padded[y * 800u], &tight_src[y * w], w * sizeof(std::uint32_t));
			RefScaleFrame(padded, w, h, sm, &ref_unmasked);
			RefApplyCrt(ref_unmasked, h, CpuHdmiCrtMode::crt_full, &ref_crt);

			std::vector<std::uint32_t> out(kScanoutSlotWords, 0u);
			scaler.ClearPillarboxes(out.data(), 1280u);
			const unsigned order[8] = {7u, 2u, 0u, 1u, 5u, 6u, 3u, 4u};
			for (unsigned idx = 0; idx < 8u; ++idx) {
				const unsigned s = order[idx];
				scaler.ScaleBandEx(tight_src.data(), w, w, h, sm, CpuHdmiCrtMode::crt_full,
					out.data(), 1280u, (s * 720u) / 8u, ((s + 1u) * 720u) / 8u, false, 900u);
			}
			for (std::size_t i = 0; i < kScanoutSlotWords; ++i)
				assert(out[i] == ref_crt[i]);

			// Mutate same tight_src buffer in place and render with a new frame_token.
			for (auto& px : tight_src) px ^= 0x003F7F1Fu;
			for (unsigned y = 0; y < h; ++y)
				std::memcpy(&padded[y * 800u], &tight_src[y * w], w * sizeof(std::uint32_t));
			RefScaleFrame(padded, w, h, sm, &ref_unmasked);
			RefApplyCrt(ref_unmasked, h, CpuHdmiCrtMode::crt_full, &ref_crt);
			for (unsigned s = 0; s < 8u; ++s) {
				scaler.ScaleBandEx(tight_src.data(), w, w, h, sm, CpuHdmiCrtMode::crt_full,
					out.data(), 1280u, (s * 720u) / 8u, ((s + 1u) * 720u) / 8u, false, 901u);
			}
			for (std::size_t i = 0; i < kScanoutSlotWords; ++i)
				assert(out[i] == ref_crt[i]);
		}
	}
}

void TestDualBandHelperBitExactAndLifecycle()
{
	mister::CpuHdmiScaler primary;
	mister::CpuHdmiBandHelper helper;
	assert(helper.Start(-1, false));
	assert(helper.Active());

	struct Res { unsigned w, h; };
	for (const Res& res : {Res{320u, 200u}, Res{320u, 400u}, Res{720u, 400u}}) {
		const unsigned w = res.w;
		const unsigned h = res.h;
		std::vector<std::uint32_t> src(800u * h, 0u);
		for (unsigned y = 0; y < h; ++y) {
			for (unsigned x = 0; x < w; ++x) {
				const std::uint32_t r = ((x * 19u + y * 5u + 40u) % 256u);
				const std::uint32_t g = ((x * 7u + y * 17u + 90u) % 256u);
				const std::uint32_t b = ((x * 13u + y * 11u + 140u) % 256u);
				src[y * 800u + x] = (r << 16) | (g << 8) | b;
			}
		}
		std::vector<std::uint32_t> ref_unmasked, ref_crt;
		RefScaleFrame(src, w, h, CpuHdmiScaleMode::bilinear, &ref_unmasked);

		for (CpuHdmiCrtMode crt : {CpuHdmiCrtMode::none, CpuHdmiCrtMode::scanlines,
				CpuHdmiCrtMode::grille, CpuHdmiCrtMode::shadow_mask, CpuHdmiCrtMode::crt_full}) {
			RefApplyCrt(ref_unmasked, h, crt, &ref_crt);
			std::vector<std::uint32_t> out(kScanoutSlotWords, 0u);
			primary.ClearPillarboxes(out.data(), 1280u);
			helper.Dispatch(src.data(), 800u, w, h, CpuHdmiScaleMode::bilinear, crt,
				out.data(), 1280u, 0u, 360u, false, 0u);
			primary.ScaleBandEx(src.data(), 800u, w, h, CpuHdmiScaleMode::bilinear, crt,
				out.data(), 1280u, 360u, 720u, false, 0u);
			helper.Wait();
			for (std::size_t i = 0; i < kScanoutSlotWords; ++i)
				assert(out[i] == ref_crt[i]);
		}
	}
	helper.Stop();
	assert(!helper.Active());
}

void TestWorkerStripeModeWithHardwareProgress()
{
	FakeCaptureRig rig;
	CpuHdmiWorker worker;
	CpuHdmiRequest req;
	req.action = CpuHdmiAction::start;
	req.mode = CpuHdmiDeliveryMode::stripe;
	req.stripes = 8;
	req.crt = CpuHdmiCrtMode::scanlines;
	req.scale = CpuHdmiScaleMode::bilinear;
	req.realtime = false;
	req.poll_us = 25;
	CpuHdmiStatus status;
	assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());
	assert(status.mode == CpuHdmiDeliveryMode::stripe);
	assert(status.stripes == 8);
	assert(status.crt == CpuHdmiCrtMode::scanlines);

	// Frame 10 arrives progressively in 2 halves: wait for stripe rendering to start
	// and stall at the halfway stripe before publishing the second half.
	std::future<mister::DreamcastFrame> first_screenshot;
	assert(worker.QueuePresentedFrame(&first_screenshot).ok());
	rig.WriteCaptureRows(0, 0, 200, 720, 0x00224466u);
	rig.SetCaptureProgress(0, 10, true, 720, 400, 200);
	for (int i = 0; i < 400 && worker.Status().stripes_rendered < 4; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	assert(first_screenshot.wait_for(std::chrono::milliseconds(2)) == std::future_status::timeout);
	rig.WriteCaptureRows(0, 200, 400, 720, 0x00224466u);
	rig.SetCaptureProgress(0, 10, true, 720, 400, 400);
	rig.CommitCapture(0, 10, 720, 400);
	assert(first_screenshot.wait_for(std::chrono::seconds(1)) == std::future_status::ready);
	assert(first_screenshot.get().error.ok());

	for (int i = 0; i < 400 && worker.Status().frames_presented < 1; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	rig.PublishCapture(1, 11, 720, 400, 0x00664422u);
	rig.SetCaptureProgress(1, 11, true, 720, 400, 400);
	for (int i = 0; i < 400 && worker.Status().frames_presented < 2; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));

	const CpuHdmiStatus stopped = worker.Stop();
	assert(stopped.state == "stopped");
	assert(stopped.hardware_stripe_progress);
	assert(stopped.frames_presented >= 2);
	assert(stopped.stripes_rendered >= 16);
	assert(stopped.stripe_wait.calls >= 1);
	assert(stopped.stripe_to_scanout.calls >= 16);
}

void TestWorkerBeamModeWithRasterBeaconAndPoll()
{
	FakeCaptureRig rig;
	rig.next_present_underflows.store(2);
	rig.poll_underflows.store(10);
	rig.SetRasterBeacon(1, 725); // vblank -> safe
	CpuHdmiWorker worker;
	CpuHdmiRequest req;
	req.action = CpuHdmiAction::start;
	req.mode = CpuHdmiDeliveryMode::beam;
	req.stripes = 8;
	req.crt = CpuHdmiCrtMode::grille;
	req.realtime = false;
	req.poll_us = 20;
	CpuHdmiStatus status;
	assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());

	// Frame 1 uses initial single Present().
	rig.SetCaptureProgress(0, 1, true, 320, 400, 400);
	rig.CommitCapture(0, 1, 320, 400);
	for (int i = 0; i < 400 && rig.present_calls.load() < 1; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	assert(rig.present_calls.load() == 1);
	rig.poll_underflows.store(15); // +5 underflows observed during beam frames -> cumulative 7

	// Frame 2: hold raster right inside stripe 0 [0, 90) until beam_waits fires,
	// then move past stripe 0 (v=200) to prove beam_waits triggers without tearing an active stripe.
	rig.SetRasterBeacon(2, 48);
	rig.WriteCaptureRows(1, 0, 400, 320, 0x00ABCDEFu);
	rig.SetCaptureProgress(1, 2, true, 320, 400, 400);
	rig.CommitCapture(1, 2, 320, 400);
	for (int i = 0; i < 400 && worker.Status().beam_waits < 1; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	rig.SetRasterBeacon(2, 200);
	for (int i = 0; i < 400 && worker.Status().frames_presented < 2; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));

	// Drive 15+ more beam frames to exercise periodic PollScanout underflow read,
	// advancing the simulated raster beacon at ~720p60 rate so remaining stripes clear safely.
	for (std::uint32_t f = 3; f <= 18; ++f) {
		const unsigned slot = f % 3u;
		rig.SetRasterBeacon(f, 200);
		rig.WriteCaptureRows(slot, 0, 400, 320, 0x00112200u + f);
		rig.SetCaptureProgress(slot, f, true, 320, 400, 400);
		rig.CommitCapture(slot, f, 320, 400);
		for (int i = 0; i < 200 && worker.Status().last_source_sequence < f; ++i) {
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
			rig.SetRasterBeacon(f, (200u + static_cast<unsigned>(i + 1) * 90u) % 750u);
		}
	}

	const CpuHdmiStatus stopped = worker.Stop();
	assert(stopped.state == "stopped");
	assert(stopped.hardware_raster_beacon);
	assert(stopped.frames_presented >= 17);
	// Only the ONE initial Present() happens in beam mode!
	assert(rig.present_calls.load() == 1);
	assert(rig.poll_calls.load() >= 1);
	assert(stopped.underflows == 7);
	assert(stopped.beam_waits >= 1);
	assert(stopped.min_beam_margin_lines > 0);
}

void TestWorkerBeamModeFallbackWithoutBeacon()
{
	FakeCaptureRig rig; // no RAST magic set -> must fall back cleanly to double-buffered Present
	CpuHdmiWorker worker;
	CpuHdmiRequest req;
	req.action = CpuHdmiAction::start;
	req.mode = CpuHdmiDeliveryMode::beam;
	req.stripes = 4;
	req.realtime = false;
	req.poll_us = 25;
	CpuHdmiStatus status;
	assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());
	rig.PublishCapture(0, 1, 720, 400, 0x00102030u);
	for (int i = 0; i < 400 && worker.Status().frames_presented < 1; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	rig.PublishCapture(1, 2, 720, 400, 0x00302010u);
	for (int i = 0; i < 400 && worker.Status().frames_presented < 2; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	const CpuHdmiStatus stopped = worker.Stop();
	assert(!stopped.hardware_raster_beacon);
	assert(stopped.frames_presented >= 2);
	assert(rig.present_calls.load() >= 2);
}

void TestWorkerBeamModeOutOfOrderSkipsHazardousStripe()
{
	FakeCaptureRig rig;
	rig.SetRasterBeacon(1, 725);
	CpuHdmiWorker worker;
	CpuHdmiRequest req;
	req.action = CpuHdmiAction::start;
	req.mode = CpuHdmiDeliveryMode::beam;
	req.stripes = 8;
	req.crt = CpuHdmiCrtMode::crt_full;
	req.realtime = false;
	req.poll_us = 20;
	CpuHdmiStatus status;
	assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());

	rig.PublishCapture(0, 1, 720, 400, 0x00102030u);
	rig.SetCaptureProgress(0, 1, true, 720, 400, 400);
	for (int i = 0; i < 400 && worker.Status().frames_presented < 1; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));

	// Park raster inside stripe 0 [0, 90): out-of-order scheduling must still
	// immediately render all 7 non-hazardous stripes (stripes 1..7) before waiting on stripe 0.
	rig.SetRasterBeacon(2, 30);
	rig.WriteCaptureRows(1, 0, 400, 720, 0x0080A0C0u);
	rig.SetCaptureProgress(1, 2, true, 720, 400, 400);
	rig.CommitCapture(1, 2, 720, 400);
	for (int i = 0; i < 400 && (worker.Status().stripes_rendered < 15 || worker.Status().beam_waits < 1); ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	const CpuHdmiStatus mid = worker.Status();
	assert(mid.stripes_rendered == 15);
	assert(mid.beam_waits == 1);
	assert(mid.frames_presented == 1);

	// Advance raster out of stripe 0 -> frame 2 completes cleanly.
	rig.SetRasterBeacon(2, 200);
	for (int i = 0; i < 400 && worker.Status().frames_presented < 2; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));

	const CpuHdmiStatus stopped = worker.Stop();
	assert(stopped.state == "stopped");
	assert(stopped.frames_presented >= 2);
	assert(stopped.stripes_rendered >= 16);
	assert(stopped.beam_waits == 1);
	assert(stopped.min_beam_margin_lines > 0);
}

void TestBeamPrefetchHazardAndFrameValidDrops()
{
	// 1. Vblank prefetch at v=720..749 must guard top stripe [0, oy_end) without blocking lower stripes.
	{
		FakeCaptureRig rig;
		rig.SetRasterBeacon(1, 720);
		CpuHdmiWorker worker;
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = CpuHdmiDeliveryMode::beam;
		req.stripes = 4;
		req.realtime = false;
		req.poll_us = 20;
		CpuHdmiStatus status;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());

		rig.PublishCapture(0, 1, 720, 400, 0x00102030u);
		rig.SetCaptureProgress(0, 1, true, 720, 400, 400);
		for (int i = 0; i < 400 && worker.Status().frames_presented < 1; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));

		rig.SetRasterBeacon(2, 720);
		rig.WriteCaptureRows(1, 0, 400, 720, 0x00203040u);
		rig.SetCaptureProgress(1, 2, true, 720, 400, 400);
		rig.CommitCapture(1, 2, 720, 400);
		for (int i = 0; i < 400 && (worker.Status().stripes_rendered < 7 || worker.Status().beam_waits < 1); ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		const CpuHdmiStatus mid = worker.Status();
		assert(mid.stripes_rendered == 7);
		assert(mid.beam_waits >= 1);
		assert(mid.frames_presented == 1);

		rig.SetRasterBeacon(2, 200);
		for (int i = 0; i < 400 && worker.Status().frames_presented < 2; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		const CpuHdmiStatus stopped = worker.Stop();
		assert(stopped.frames_presented >= 2);
		assert(stopped.min_beam_margin_lines > 0);
	}

	// 2. Dropping frame_valid (bit 30) on an already-picked in-progress frame must race cleanly.
	for (auto mode : {CpuHdmiDeliveryMode::stripe, CpuHdmiDeliveryMode::beam}) {
		FakeCaptureRig rig;
		if (mode == CpuHdmiDeliveryMode::beam) rig.SetRasterBeacon(1, 300);
		CpuHdmiWorker worker;
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = mode;
		req.stripes = 4;
		req.realtime = false;
		req.poll_us = 25;
		CpuHdmiStatus status;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());

		// First frame establishes active slot cleanly.
		rig.PublishCapture(0, 1, 720, 400, 0x00102030u);
		if (mode == CpuHdmiDeliveryMode::beam) rig.SetCaptureProgress(0, 1, true, 720, 400, 400);
		for (int i = 0; i < 400 && worker.Status().frames_presented < 1; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));

		// Pick frame seq=2 in progress at line 100 (stripe 0 ready, stripes 1..3 waiting), then clear frame_valid!
		rig.WriteCaptureRows(1, 0, 120, 720, 0x00405060u);
		rig.SetCaptureProgress(1, 2, true, 720, 400, 120);
		for (int i = 0; i < 400 && worker.Status().stripes_rendered < 5; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		rig.SetCaptureProgress(1, 2, false, 720, 400, 120);
		for (int i = 0; i < 400 && worker.Status().slot_races < 1; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.Status().slot_races >= 1);

		const CpuHdmiStatus stopped = worker.Stop();
		assert(stopped.state == "stopped");
	}
}

void TestLinuxBackendTogglesPresenterSuppression()
{
	class FakeLinuxHardware final : public mister::Hardware {
	public:
		FakeLinuxHardware()
		{
			cap_fd = memfd_create("cpu-hdmi-cap-test", MFD_CLOEXEC);
			scan_fd = memfd_create("cpu-hdmi-scan-test", MFD_CLOEXEC);
			assert(cap_fd >= 0 && scan_fd >= 0);
			assert(ftruncate(cap_fd, 0x10000000) == 0);
			assert(ftruncate(scan_fd, 0x00800000) == 0);
		}
		~FakeLinuxHardware() override
		{
			if (cap_fd >= 0) close(cap_fd);
			if (scan_fd >= 0) close(scan_fd);
		}
		void SetFaultSink(mister::HardwareFaultSink*) override {}
		mister::HardwareResult LoadIdle() override { return {}; }
		mister::Error ShareMenuWindow(int* out) override
		{
			*out = fcntl(scan_fd, F_DUPFD_CLOEXEC, 0);
			return *out >= 0 ? mister::Error{} : mister::Error{ErrorCode::io_failed, "dup scan"};
		}
		mister::Error DuplicateNativeCaptureWindow(int* out) override
		{
			if (fail_capture) return {ErrorCode::io_failed, "no usable window is open", "capture"};
			*out = fcntl(cap_fd, F_DUPFD_CLOEXEC, 0);
			return *out >= 0 ? mister::Error{} : mister::Error{ErrorCode::io_failed, "dup cap"};
		}
		mister::Error SetCpuHdmiPresenterSuppressed(bool suppressed) override
		{
			history.push_back(suppressed);
			if (suppressed && fail_suppress_after_claim) {
				current = true;
				return {ErrorCode::io_failed, "injected post-claim suppress error"};
			}
			current = suppressed;
			return {};
		}
		mister::Error SetCpuHdmiScanoutCrop(bool crop_960) override
		{
			crop_history.push_back(crop_960);
			current_crop = crop_960;
			return {};
		}
		std::uint32_t DisplayRefreshHz() const override { return refresh_hz; }
		std::uint32_t refresh_hz = 60;
		int cap_fd = -1;
		int scan_fd = -1;
		bool fail_suppress_after_claim = false;
		bool fail_capture = false;
		bool current = false;
		bool current_crop = false;
		std::vector<bool> history;
		std::vector<bool> crop_history;
	};

	FakeLinuxHardware hw;
	auto backend = mister::CreateLinuxCpuHdmiBackend(hw);
	CpuHdmiMapping map;
	assert(backend->Open(&map).ok());
	assert(hw.current);
	assert((hw.history == std::vector<bool>{true}));
	// Direct frames are read from the upper half of the core's window.
	const std::uint32_t mark = 0x00ABCDEFu;
	assert(pwrite(hw.cap_fd, &mark, sizeof(mark), 0x08001000) == sizeof(mark));
	assert(map.direct_frames && map.direct_frames[0x1000 / 4] == mark);
	assert(backend->RefreshHz() == 60u);
	hw.refresh_hz = 50;
	assert(backend->RefreshHz() == 50u); // the raster estimate follows the live rate
	assert(backend->SetScanoutCrop(true).ok() && hw.current_crop);
	assert(backend->SetScanoutCrop(false).ok() && !hw.current_crop);
	assert((hw.crop_history == std::vector<bool>{true, false}));
	backend->Close();
	assert(!hw.current);
	assert((hw.history == std::vector<bool>{true, false}));

	hw.fail_suppress_after_claim = true;
	hw.history.clear();
	assert(!backend->Open(&map).ok());
	assert(!hw.current);
	assert((hw.history == std::vector<bool>{true, false}));

	// Optional capture mode allows custom presenters on bram-only cores (no HPS capture window).
	hw.fail_suppress_after_claim = false;
	hw.fail_capture = true;
	hw.history.clear();
	assert(!backend->Open(&map).ok());
	auto pres_backend = mister::CreateLinuxCpuHdmiBackend(hw, /*require_capture=*/false);
	CpuHdmiMapping pres_map;
	assert(pres_backend->Open(&pres_map).ok());
	assert(pres_map.scanout_slots[0] != nullptr && pres_map.scanout_slots[1] != nullptr);
	assert(pres_map.capture_slots[0] == nullptr && pres_map.capture_trailers[0] == nullptr);
	assert(pres_map.direct_frames == nullptr);
	assert(hw.current);
	pres_backend->Close();
	assert(!hw.current);
}

std::uint32_t ReferenceCompositePixel(std::uint32_t base_px, std::uint32_t ov_px)
{
	if (ov_px == 0) return base_px | 0xFF000000u;
	const std::uint32_t a = (ov_px >> 24) & 0xFFu;
	const std::uint32_t mw = 256u - a - (a >> 7);
	const std::uint32_t c0 = std::min<std::uint32_t>(
		255u, (ov_px & 0xFFu) + (((base_px & 0xFFu) * mw) >> 8));
	const std::uint32_t c1 = std::min<std::uint32_t>(
		255u, ((ov_px >> 8) & 0xFFu) + ((((base_px >> 8) & 0xFFu) * mw) >> 8));
	const std::uint32_t c2 = std::min<std::uint32_t>(
		255u, ((ov_px >> 16) & 0xFFu) + ((((base_px >> 16) & 0xFFu) * mw) >> 8));
	return 0xFF000000u | (c2 << 16) | (c1 << 8) | c0;
}

void TestOverlayAlphaCompositeBitExactAndDualBand()
{
	constexpr unsigned kSrcW = 320u;
	constexpr unsigned kSrcH = 400u;
	std::vector<std::uint32_t> src(kSrcH * CpuHdmiScaler::kCaptureStrideWords, 0u);
	for (unsigned y = 0; y < kSrcH; ++y) {
		for (unsigned x = 0; x < kSrcW; ++x) {
			const std::uint8_t r = static_cast<std::uint8_t>((x * 5u + y * 3u) & 0xFFu);
			const std::uint8_t g = static_cast<std::uint8_t>((x * 7u + y * 11u) & 0xFFu);
			const std::uint8_t b = static_cast<std::uint8_t>((x * 13u + y * 2u) & 0xFFu);
			src[y * CpuHdmiScaler::kCaptureStrideWords + x] =
				(static_cast<std::uint32_t>(r) << 16) |
				(static_cast<std::uint32_t>(g) << 8) | b;
		}
	}

	std::vector<std::uint32_t> ov_pixels(
		CpuHdmiScaler::kOutHeight * CpuHdmiScaler::kOutStrideWords, 0u);
	// Exercise all 256 alpha values, zero-alpha additive pixels, clipping, and sparse rows.
	for (unsigned oy = 0; oy < CpuHdmiScaler::kOutHeight; ++oy) {
		if (oy >= 120u && oy < 240u) continue; // Keep a clean empty band in center and pillarboxes.
		std::uint32_t* row = ov_pixels.data() + oy * CpuHdmiScaler::kOutStrideWords;
		if (oy < 80u) {
			for (unsigned x = 0; x < CpuHdmiScaler::kPictureLeft; ++x)
				row[x] = 0x80203040u;
		}
		if (oy >= 640u) {
			for (unsigned x = CpuHdmiScaler::kPictureLeft + CpuHdmiScaler::kPictureWidth;
				x < CpuHdmiScaler::kOutWidth; ++x)
				row[x] = 0xFF102030u;
		}
		if (oy < 300u || oy >= 420u) {
			for (unsigned x = 0; x < CpuHdmiScaler::kPictureWidth; ++x) {
				if ((oy == 10u || oy == 500u) && x < 256u) {
					const std::uint32_t a = x;
					row[CpuHdmiScaler::kPictureLeft + x] =
						(a << 24) | 0x004080C0u;
				} else if (oy == 25u) {
					// Zero-alpha non-zero RGB + overflow saturation test.
					row[CpuHdmiScaler::kPictureLeft + x] =
						(x & 1u) ? 0x00102030u : 0x40F0F0F0u;
				}
			}
		}
	}

	CpuHdmiOverlayView ov_view;
	CpuHdmiScaler::AnalyzeOverlay(ov_pixels.data(), CpuHdmiScaler::kOutStrideWords, &ov_view);
	assert(ov_view.left_pillarbox_nonempty);
	assert(ov_view.right_pillarbox_nonempty);
	assert(ov_view.center_nonempty);
	assert(ov_view.row_center_nonempty[10] == 1);
	assert(ov_view.row_center_nonempty[150] == 0);
	assert(ov_view.row_center_nonempty[500] == 1);

	CpuHdmiScaler ref_scaler;
	CpuHdmiScaler ov_scaler;
	std::vector<std::uint32_t> base_out(CpuHdmiScaler::kOutHeight * CpuHdmiScaler::kOutStrideWords, 0u);
	std::vector<std::uint32_t> ov_out(CpuHdmiScaler::kOutHeight * CpuHdmiScaler::kOutStrideWords, 0u);

	const CpuHdmiScaleMode modes[] = {CpuHdmiScaleMode::nearest, CpuHdmiScaleMode::bilinear};
	const CpuHdmiCrtMode crts[] = {
		CpuHdmiCrtMode::none, CpuHdmiCrtMode::scanlines,
		CpuHdmiCrtMode::grille, CpuHdmiCrtMode::shadow_mask, CpuHdmiCrtMode::crt_full,
	};
	for (CpuHdmiScaleMode mode : modes) {
		for (CpuHdmiCrtMode crt : crts) {
			std::fill(base_out.begin(), base_out.end(), 0x12345678u);
			std::fill(ov_out.begin(), ov_out.end(), 0x87654321u);
			ref_scaler.ScaleFrame(src.data(), CpuHdmiScaler::kCaptureStrideWords, kSrcW, kSrcH,
				mode, crt, base_out.data(), CpuHdmiScaler::kOutStrideWords);
			ov_scaler.ScaleFrame(src.data(), CpuHdmiScaler::kCaptureStrideWords, kSrcW, kSrcH,
				mode, crt, ov_out.data(), CpuHdmiScaler::kOutStrideWords, &ov_view);
			for (unsigned oy = 0; oy < CpuHdmiScaler::kOutHeight; ++oy) {
				for (unsigned ox = 0; ox < CpuHdmiScaler::kOutWidth; ++ox) {
					const std::size_t idx =
						static_cast<std::size_t>(oy) * CpuHdmiScaler::kOutStrideWords + ox;
					const std::uint32_t want = ReferenceCompositePixel(base_out[idx], ov_pixels[idx]);
					assert(ov_out[idx] == want);
				}
			}
		}
	}

	// Verify dual-band CpuHdmiBandHelper with CRT full + overlay matches single-band bit-for-bit.
	std::vector<std::uint32_t> dual_out(CpuHdmiScaler::kOutHeight * CpuHdmiScaler::kOutStrideWords, 0u);
	CpuHdmiBandHelper helper;
	assert(helper.Start(-1, false));
	helper.Dispatch(src.data(), CpuHdmiScaler::kCaptureStrideWords, kSrcW, kSrcH,
		CpuHdmiScaleMode::bilinear, CpuHdmiCrtMode::crt_full,
		dual_out.data(), CpuHdmiScaler::kOutStrideWords, 0u, 360u, true, 0u, &ov_view);
	ov_scaler.ScaleBandEx(src.data(), CpuHdmiScaler::kCaptureStrideWords, kSrcW, kSrcH,
		CpuHdmiScaleMode::bilinear, CpuHdmiCrtMode::crt_full,
		dual_out.data(), CpuHdmiScaler::kOutStrideWords, 360u, 720u, true, 0u, &ov_view);
	helper.Wait();
	helper.Stop();
	assert(dual_out == ov_out);

	// Verify black-background overlay compositing matches reference over 0xFF000000.
	std::vector<std::uint32_t> black_out(CpuHdmiScaler::kOutHeight * CpuHdmiScaler::kOutStrideWords, 0u);
	CpuHdmiScaler::CompositeOverlayOverBlack(&ov_view, black_out.data(),
		CpuHdmiScaler::kOutStrideWords, 0u, CpuHdmiScaler::kOutHeight);
	for (std::size_t i = 0; i < black_out.size(); ++i)
		assert(black_out[i] == ReferenceCompositePixel(0xFF000000u, ov_pixels[i]));
}

void TestOverlayMemfdLifecycleAndDecoupledRefresh()
{
	FakeCaptureRig rig;
	CpuHdmiWorker worker;
	CpuHdmiRequest req;
	req.action = CpuHdmiAction::start;
	req.scale = CpuHdmiScaleMode::nearest;
	req.mode = CpuHdmiDeliveryMode::frame;
	req.stripes = 4;
	req.crt = CpuHdmiCrtMode::none;
	req.realtime = false;
	req.poll_us = 25;
	CpuHdmiStatus status;
	assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status,
		false).ok());

	int ov_fd = -1;
	assert(worker.DupOverlayFd(&ov_fd).ok());
	assert(ov_fd >= 0);
	void* ov_map = mmap(nullptr, CpuHdmiScaler::kOverlayViewBytes, PROT_READ | PROT_WRITE,
		MAP_SHARED, ov_fd, 0);
	close(ov_fd);
	assert(ov_map != MAP_FAILED);
	auto* ov_bytes = static_cast<std::uint8_t*>(ov_map);

	auto await_present = [&](unsigned want_calls) -> const std::uint32_t* {
		for (int i = 0; i < 400 && rig.present_calls.load() < want_calls; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(rig.present_calls.load() >= want_calls);
		const std::uint8_t front_slot = rig.back_slot.load() ^ 1u;
		return rig.scanout_mem.data() + static_cast<std::size_t>(front_slot) * kScanoutSlotWords;
	};

	// Make overlay visible and publish a bar before any capture frame arrives (black background).
	worker.SetOverlayVisible(true);
	std::uint8_t slot = 99;
	assert(worker.OverlayBackSlot(&slot).ok());
	assert(slot == 1);
	auto* slot1_px = reinterpret_cast<std::uint32_t*>(
		ov_bytes + static_cast<std::size_t>(slot) * CpuHdmiScaler::kOverlaySlotBytes);
	slot1_px[0] = 0x80203040u;
	slot1_px[CpuHdmiScaler::kPictureLeft] = 0xFF112233u;
	MenuDisplayInfo ov_info;
	assert(worker.PublishOverlaySlot(slot, &ov_info).ok());
	assert(ov_info.displayed_sequence == 1);

	const std::uint32_t* active_scan = await_present(1u);
	assert(worker.OverlayFramesComposited() >= 1);
	assert(active_scan[0] == 0xFF203040u);
	assert(active_scan[CpuHdmiScaler::kPictureLeft] == 0xFF112233u);

	// Hiding overlay before the first capture frame arrives must clear scanout to opaque black.
	worker.SetOverlayVisible(false);
	const std::uint32_t* cleared_scan = await_present(2u);
	assert(cleared_scan[0] == 0xFF000000u);
	assert(cleared_scan[CpuHdmiScaler::kPictureLeft] == 0xFF000000u);

	// Re-showing overlay and publishing fresh pixels before capture starts composites over black.
	worker.SetOverlayVisible(true);
	assert(worker.OverlayBackSlot(&slot).ok());
	assert(slot == 0);
	auto* slot0_px = reinterpret_cast<std::uint32_t*>(ov_bytes);
	std::memset(slot0_px, 0, CpuHdmiScaler::kOverlaySlotBytes);
	slot0_px[0] = 0x80203040u;
	slot0_px[CpuHdmiScaler::kPictureLeft] = 0xFF112233u;
	assert(worker.PublishOverlaySlot(slot, &ov_info).ok());
	assert(ov_info.displayed_sequence == 2);
	const std::uint32_t* reshow_scan = await_present(3u);
	assert(reshow_scan[0] == 0xFF203040u);
	assert(reshow_scan[CpuHdmiScaler::kPictureLeft] == 0xFF112233u);

	// Publish one capture frame and verify compositing with game pixels + left pillarbox UI.
	rig.PublishCapture(0, 1, 320, 400, 0x00404040u);
	const std::uint32_t* scan_after_cap = await_present(4u);
	assert(worker.Status().frames_presented == 1);
	assert(scan_after_cap[0] == 0xFF203040u);
	assert(scan_after_cap[CpuHdmiScaler::kPictureLeft] == 0xFF112233u);
	assert(scan_after_cap[CpuHdmiScaler::kPictureLeft + 1] == 0xFF404040u);

	// Update overlay in the OTHER slot without emitting any new capture frame -> decoupled refresh!
	const std::uint64_t comp_before = worker.OverlayFramesComposited();
	assert(worker.OverlayBackSlot(&slot).ok());
	assert(slot == 1);
	slot1_px = reinterpret_cast<std::uint32_t*>(
		ov_bytes + static_cast<std::size_t>(slot) * CpuHdmiScaler::kOverlaySlotBytes);
	std::memset(slot1_px, 0, CpuHdmiScaler::kOverlaySlotBytes);
	slot1_px[0] = 0x80050607u;
	slot1_px[CpuHdmiScaler::kPictureLeft] = 0x80102030u;
	assert(worker.PublishOverlaySlot(slot, &ov_info).ok());
	assert(ov_info.displayed_sequence == 3);
	const std::uint32_t* scan_after_refresh = await_present(5u);
	assert(worker.OverlayFramesComposited() > comp_before);
	assert(worker.Status().frames_presented == 1);
	assert(scan_after_refresh[0] == 0xFF050607u);
	assert(scan_after_refresh[CpuHdmiScaler::kPictureLeft] ==
		ReferenceCompositePixel(0xFF404040u, 0x80102030u));

	// Hiding overlay restores black pillarboxes and clean game picture via decoupled refresh.
	worker.SetOverlayVisible(false);
	const std::uint32_t* scan_after_hide = await_present(6u);
	assert(scan_after_hide[0] == 0xFF000000u);
	assert(scan_after_hide[CpuHdmiScaler::kPictureLeft] == 0xFF404040u);

	(void)munmap(ov_map, CpuHdmiScaler::kOverlayViewBytes);
	const CpuHdmiStatus stopped = worker.Stop();
	assert(stopped.state == "stopped");
	// Scanout buffers must be zeroed cleanly before closing presenter suppression.
	for (std::size_t i = 0; i < 2u * kScanoutSlotWords; ++i)
		assert(rig.scanout_mem[i] == 0u);
}

void TestCompactCaptureFormatsIndex8AndRgb565BitExact()
{
	std::uint32_t palette[256]{};
	for (unsigned i = 0; i < 256u; ++i) {
		const std::uint32_t r = (i * 19u + 7u) & 0xFFu;
		const std::uint32_t g = (i * 41u + 13u) & 0xFFu;
		const std::uint32_t b = (i * 73u + 29u) & 0xFFu;
		palette[i] = (r << 16) | (g << 8) | b;
	}

	struct Case { unsigned w, h; };
	const Case cases[] = {
		{320u, 200u},
		{640u, 480u},
		{720u, 400u},
		{800u, 600u},
		{1u, 1u},
	};
	const CpuHdmiScaleMode scales[] = {CpuHdmiScaleMode::nearest, CpuHdmiScaleMode::bilinear};
	const CpuHdmiCrtMode crts[] = {CpuHdmiCrtMode::none, CpuHdmiCrtMode::crt_full};

	std::vector<std::uint32_t> ov_pixels(
		CpuHdmiScaler::kOutHeight * CpuHdmiScaler::kOutStrideWords, 0u);
	for (unsigned oy = 0; oy < CpuHdmiScaler::kOutHeight; ++oy) {
		if ((oy & 3u) == 0u) {
			ov_pixels[oy * CpuHdmiScaler::kOutStrideWords + CpuHdmiScaler::kPictureLeft + (oy % 900u)] =
				0x80102030u;
		}
	}
	CpuHdmiOverlayView ov_view;
	CpuHdmiScaler::AnalyzeOverlay(ov_pixels.data(), CpuHdmiScaler::kOutStrideWords, &ov_view);

	CpuHdmiScaler ref_scaler;
	CpuHdmiScaler idx_scaler;
	CpuHdmiScaler rgb565_scaler;
	CpuHdmiBandHelper helper;
	assert(helper.Start(-1, false));

	for (const auto& c : cases) {
		std::vector<std::uint8_t> idx_slot(
			c.h * CpuHdmiScaler::kCaptureIndex8StrideWords * 4u, 0u);
		std::vector<std::uint16_t> rgb565_slot(
			c.h * CpuHdmiScaler::kCaptureRgb565StrideWords * 2u, 0u);
		std::vector<std::uint32_t> ref_from_idx(c.h * CpuHdmiScaler::kCaptureStrideWords, 0u);
		std::vector<std::uint32_t> ref_from_565(c.h * CpuHdmiScaler::kCaptureStrideWords, 0u);

		for (unsigned y = 0; y < c.h; ++y) {
			for (unsigned x = 0; x < c.w; ++x) {
				const std::uint8_t ix = static_cast<std::uint8_t>((x * 7u + y * 13u) & 0xFFu);
				idx_slot[y * CpuHdmiScaler::kCaptureIndex8StrideWords * 4u + x] = ix;
				ref_from_idx[y * CpuHdmiScaler::kCaptureStrideWords + x] = palette[ix];

				const std::uint16_t r5 = static_cast<std::uint16_t>((x * 3u + y) & 0x1Fu);
				const std::uint16_t g6 = static_cast<std::uint16_t>((x * 5u + y * 2u) & 0x3Fu);
				const std::uint16_t b5 = static_cast<std::uint16_t>((x + y * 7u) & 0x1Fu);
				rgb565_slot[y * CpuHdmiScaler::kCaptureRgb565StrideWords * 2u + x] =
					static_cast<std::uint16_t>((r5 << 11) | (g6 << 5) | b5);
				const std::uint32_t r8 = (r5 << 3) | (r5 >> 2);
				const std::uint32_t g8 = (g6 << 2) | (g6 >> 4);
				const std::uint32_t b8 = (b5 << 3) | (b5 >> 2);
				ref_from_565[y * CpuHdmiScaler::kCaptureStrideWords + x] =
					(r8 << 16) | (g8 << 8) | b8;
			}
		}

		const auto* idx_words = reinterpret_cast<const std::uint32_t*>(idx_slot.data());
		const auto* rgb565_words = reinterpret_cast<const std::uint32_t*>(rgb565_slot.data());
		const CpuHdmiOverlayView* const overlays[] = {nullptr, &ov_view};
		for (CpuHdmiScaleMode sm : scales) {
			for (CpuHdmiCrtMode crt : crts) {
				for (const CpuHdmiOverlayView* ov : overlays) {
					std::vector<std::uint32_t> expected_idx(kScanoutSlotWords, 0u);
					std::vector<std::uint32_t> got_idx(kScanoutSlotWords, 0u);
					ref_scaler.ScaleFrame(ref_from_idx.data(), CpuHdmiScaler::kCaptureStrideWords,
						c.w, c.h, sm, crt, expected_idx.data(), CpuHdmiScaler::kOutStrideWords, ov);
					idx_scaler.ScaleFrame(idx_words, CpuHdmiScaler::kCaptureIndex8StrideWords,
						c.w, c.h, sm, crt, got_idx.data(), CpuHdmiScaler::kOutStrideWords,
						ov, CpuHdmiCaptureFormat::index8, palette);
					assert(got_idx == expected_idx);

					std::vector<std::uint32_t> expected_565(kScanoutSlotWords, 0u);
					std::vector<std::uint32_t> got_565(kScanoutSlotWords, 0u);
					ref_scaler.ScaleFrame(ref_from_565.data(), CpuHdmiScaler::kCaptureStrideWords,
						c.w, c.h, sm, crt, expected_565.data(), CpuHdmiScaler::kOutStrideWords, ov);
					rgb565_scaler.ScaleFrame(rgb565_words, CpuHdmiScaler::kCaptureRgb565StrideWords,
						c.w, c.h, sm, crt, got_565.data(), CpuHdmiScaler::kOutStrideWords,
						ov, CpuHdmiCaptureFormat::rgb565, nullptr);
					assert(got_565 == expected_565);

					if (crt == CpuHdmiCrtMode::crt_full && ov == &ov_view) {
						std::vector<std::uint32_t> dual(kScanoutSlotWords, 0u);
						helper.Dispatch(idx_words, CpuHdmiScaler::kCaptureIndex8StrideWords,
							c.w, c.h, sm, crt, dual.data(), CpuHdmiScaler::kOutStrideWords,
							0u, 360u, true, 0u, ov, CpuHdmiCaptureFormat::index8, palette);
						idx_scaler.ScaleBandEx(idx_words, CpuHdmiScaler::kCaptureIndex8StrideWords,
							c.w, c.h, sm, crt, dual.data(), CpuHdmiScaler::kOutStrideWords,
							360u, 720u, true, 0u, ov, CpuHdmiCaptureFormat::index8, palette);
						helper.Wait();
						assert(dual == expected_idx);
					}
				}
			}
		}
	}
	helper.Stop();
}

void TestPackedBgr888Capture()
{
	CpuHdmiScaler reference;
	CpuHdmiScaler packed;
	struct Case { unsigned width, height; };
	const Case cases[] = {{1u, 7u}, {17u, 7u}, {640u, 240u}, {640u, 480u}, {800u, 7u}};
	for (const auto& geometry : cases) {
		const unsigned width = geometry.width;
		const unsigned height = geometry.height;
		std::vector<std::uint32_t> bgrx(height * CpuHdmiScaler::kCaptureStrideWords);
		std::vector<std::uint32_t> bgr(height * CpuHdmiScaler::kCaptureBgr888StrideWords);
		for (unsigned y = 0; y < height; ++y) {
			auto* row = reinterpret_cast<std::uint8_t*>(
				bgr.data() + y * CpuHdmiScaler::kCaptureBgr888StrideWords);
			for (unsigned x = 0; x < width; ++x) {
				const std::uint8_t b = (x + 31u * y) & 255u;
				const std::uint8_t g = (2u * x + 17u * y) & 255u;
				const std::uint8_t r = (7u * x + y) & 255u;
				row[3u*x] = b;
				row[3u*x+1u] = g;
				row[3u*x+2u] = r;
				bgrx[y * CpuHdmiScaler::kCaptureStrideWords + x] =
					(std::uint32_t(r) << 16) | (std::uint32_t(g) << 8) | b;
			}
		}

		std::vector<std::uint32_t> expected(kScanoutSlotWords);
		std::vector<std::uint32_t> actual(kScanoutSlotWords);
		for (auto scale : {CpuHdmiScaleMode::nearest, CpuHdmiScaleMode::bilinear}) {
			for (auto crt : {CpuHdmiCrtMode::none, CpuHdmiCrtMode::crt_full}) {
				reference.ScaleFrame(bgrx.data(), CpuHdmiScaler::kCaptureStrideWords, width,
					height, scale, crt, expected.data(), CpuHdmiScaler::kOutStrideWords);
				packed.ScaleFrame(bgr.data(), CpuHdmiScaler::kCaptureBgr888StrideWords, width,
					height, scale, crt, actual.data(), CpuHdmiScaler::kOutStrideWords,
					nullptr, CpuHdmiCaptureFormat::bgr888);
				assert(actual == expected);
			}
		}

		if (width != 640u) continue;
		FakeCaptureRig rig;
		CpuHdmiWorker worker;
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = CpuHdmiDeliveryMode::frame;
		req.scale = CpuHdmiScaleMode::nearest;
		req.crt = CpuHdmiCrtMode::none;
		req.realtime = false;
		req.poll_us = 25;
		CpuHdmiStatus status;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());
		std::copy(bgr.begin(), bgr.end(), rig.capture_mem.begin());
		rig.CommitCapture(0, 1, width, height, kCaptureMagicBgr888);
		for (int i = 0; i < 400 && worker.Status().frames_presented < 1; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.Status().frames_presented == 1);
		reference.ScaleFrame(bgrx.data(), CpuHdmiScaler::kCaptureStrideWords, width, height,
			req.scale, req.crt, expected.data(), CpuHdmiScaler::kOutStrideWords);
		const unsigned front = rig.back_slot.load() ^ 1u;
		assert(std::equal(expected.begin(), expected.end(),
			rig.scanout_mem.begin() + front * kScanoutSlotWords));
		assert(worker.Stop().state == "stopped");
	}
}

void TestWorkerCompactIndex8FrameStripeAndBeam()
{
	std::uint32_t pal_a[256]{};
	std::uint32_t pal_b[256]{};
	for (unsigned i = 0; i < 256u; ++i) {
		pal_a[i] = ((i * 5u) << 16) | ((i * 9u) << 8) | (i * 3u);
		pal_b[i] = ((255u - i) << 16) | ((i * 7u) << 8) | ((i * 11u) & 0xFFu);
	}
	constexpr unsigned kW = 720u;
	constexpr unsigned kH = 400u;
	std::vector<std::uint8_t> idx_img(kW * kH, 0u);
	for (unsigned y = 0; y < kH; ++y)
		for (unsigned x = 0; x < kW; ++x)
			idx_img[y * kW + x] = static_cast<std::uint8_t>((x + y * 3u) & 0xFFu);

	// Reference BGRX output for (pal_a, idx_img) under nearest + none and bilinear + scanlines.
	std::vector<std::uint32_t> bgrx_a(kH * CpuHdmiScaler::kCaptureStrideWords, 0u);
	for (unsigned y = 0; y < kH; ++y)
		for (unsigned x = 0; x < kW; ++x)
			bgrx_a[y * CpuHdmiScaler::kCaptureStrideWords + x] = pal_a[idx_img[y * kW + x]];

	CpuHdmiScaler ref;
	std::vector<std::uint32_t> expected_near(kScanoutSlotWords, 0u);
	ref.ScaleFrame(bgrx_a.data(), CpuHdmiScaler::kCaptureStrideWords, kW, kH,
		CpuHdmiScaleMode::nearest, CpuHdmiCrtMode::none,
		expected_near.data(), CpuHdmiScaler::kOutStrideWords);

	// 1. Frame mode: FVI1 -> overlay_only_refresh on paused FVI1 -> FVC1 -> FVI1 (different palette).
	{
		FakeCaptureRig rig;
		CpuHdmiWorker worker;
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = CpuHdmiDeliveryMode::frame;
		req.scale = CpuHdmiScaleMode::nearest;
		req.crt = CpuHdmiCrtMode::none;
		req.realtime = false;
		req.poll_us = 25;
		CpuHdmiStatus status;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());

		rig.PublishIndex8Capture(0, 1, kW, kH, pal_a, idx_img.data(), kW);
		for (int i = 0; i < 400 && worker.Status().frames_presented < 1; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.Status().frames_presented == 1);
		const std::uint8_t front0 = rig.back_slot.load() ^ 1u;
		for (std::size_t i = 0; i < kScanoutSlotWords; ++i)
			assert(rig.scanout_mem[front0 * kScanoutSlotWords + i] == expected_near[i]);

		// Trigger decoupled overlay refresh while paused on the FVI1 slot.
		worker.SetOverlayVisible(true);
		int ov_fd = -1;
		assert(worker.DupOverlayFd(&ov_fd).ok());
		void* ov_map = mmap(nullptr, CpuHdmiScaler::kOverlayViewBytes, PROT_READ | PROT_WRITE,
			MAP_SHARED, ov_fd, 0);
		close(ov_fd);
		assert(ov_map != MAP_FAILED);
		std::uint8_t ov_slot = 0;
		assert(worker.OverlayBackSlot(&ov_slot).ok());
		auto* ov_px = reinterpret_cast<std::uint32_t*>(
			static_cast<std::uint8_t*>(ov_map) +
			static_cast<std::size_t>(ov_slot) * CpuHdmiScaler::kOverlaySlotBytes);
		std::memset(ov_px, 0, CpuHdmiScaler::kOverlaySlotBytes);
		ov_px[0] = 0xFF123456u;
		MenuDisplayInfo ov_info;
		assert(worker.PublishOverlaySlot(ov_slot, &ov_info).ok());
		for (int i = 0; i < 400 && rig.present_calls.load() < 2; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(rig.present_calls.load() >= 2);
		const std::uint8_t front1 = rig.back_slot.load() ^ 1u;
		assert(rig.scanout_mem[front1 * kScanoutSlotWords] == 0xFF123456u);
		assert(rig.scanout_mem[front1 * kScanoutSlotWords + CpuHdmiScaler::kPictureLeft + 5] ==
			expected_near[CpuHdmiScaler::kPictureLeft + 5]);
		worker.SetOverlayVisible(false);
		(void)munmap(ov_map, CpuHdmiScaler::kOverlayViewBytes);

		// Format transition FVI1 -> FVC1 -> FVI1 (pal_b) on subsequent frames.
		rig.PublishCapture(1, 2, kW, kH, 0x00334455u);
		for (int i = 0; i < 400 && worker.Status().last_source_sequence < 2; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		const std::uint8_t front2 = rig.back_slot.load() ^ 1u;
		assert(rig.scanout_mem[front2 * kScanoutSlotWords + CpuHdmiScaler::kPictureLeft] == 0xFF334455u);

		rig.PublishIndex8Capture(2, 3, kW, kH, pal_b, idx_img.data(), kW);
		for (int i = 0; i < 400 && worker.Status().last_source_sequence < 3; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		const std::uint8_t front3 = rig.back_slot.load() ^ 1u;
		assert(rig.scanout_mem[front3 * kScanoutSlotWords + CpuHdmiScaler::kPictureLeft] ==
			(pal_b[idx_img[0]] | 0xFF000000u));
		assert(worker.Stop().state == "stopped");
	}

	// 2. Stripe and Beam modes consuming FVI1 in-progress slots with TRAILER+5 format.
	for (CpuHdmiDeliveryMode dmode : {CpuHdmiDeliveryMode::stripe, CpuHdmiDeliveryMode::beam}) {
		FakeCaptureRig rig;
		if (dmode == CpuHdmiDeliveryMode::beam) rig.SetRasterBeacon(1, 730);
		CpuHdmiWorker worker;
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = dmode;
		req.stripes = 8;
		req.scale = CpuHdmiScaleMode::nearest;
		req.crt = CpuHdmiCrtMode::none;
		req.realtime = false;
		req.poll_us = 25;
		CpuHdmiStatus status;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());

		// Frame 1 committed FVI1 (beam mode also establishes active scanout slot).
		rig.PublishIndex8Capture(0, 1, kW, kH, pal_a, idx_img.data(), kW);
		rig.SetCaptureProgress(0, 1, true, kW, kH, kH);
		for (int i = 0; i < 400 && worker.Status().frames_presented < 1; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.Status().frames_presented == 1);

		// Frame 2 delivered via progressive FVI1 stripes (PALETTE + TRAILER+5 before lines).
		rig.WriteIndex8Palette(1, pal_b);
		rig.SetFormatTrailer(1, 2, kCaptureMagicIndex8);
		rig.WriteIndex8Rows(1, 0u, kH / 2u, kW, idx_img.data(), kW);
		rig.SetCaptureProgress(1, 2, true, kW, kH, kH / 2u);
		if (dmode == CpuHdmiDeliveryMode::beam) rig.SetRasterBeacon(2, 730);
		for (int i = 0; i < 400 && worker.Status().stripes_rendered < 12; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		rig.WriteIndex8Rows(1, kH / 2u, kH, kW, idx_img.data(), kW);
		rig.SetCaptureProgress(1, 2, true, kW, kH, kH);
		rig.CommitCapture(1, 2, kW, kH, kCaptureMagicIndex8);
		for (int i = 0; i < 400 && worker.Status().frames_presented < 2; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.Status().frames_presented >= 2);
		assert(worker.Stop().state == "stopped");
	}
}

void TestActiveBoxCrop960BitExactAndWorkerTransitions()
{
	// 1. Packed 960-stride ScaleFrame / ScaleBandEx / Dual-band matches [160, 1120) slice of 1280-stride bit-for-bit.
	constexpr unsigned kW = 720u;
	constexpr unsigned kH = 400u;
	constexpr unsigned kCropWords = CpuHdmiScaler::kPictureWidth * CpuHdmiScaler::kPictureHeight;
	constexpr std::uint32_t kSentinel = 0xA5A55A5Au;

	std::vector<std::uint32_t> src_bgrx(kH * CpuHdmiScaler::kCaptureStrideWords, 0u);
	std::vector<std::uint32_t> src_565(kH * CpuHdmiScaler::kCaptureRgb565StrideWords, 0u);
	std::vector<std::uint8_t> raw_idx(kH * kW, 0u);
	std::vector<std::uint32_t> src_idx_padded(kH * CpuHdmiScaler::kCaptureIndex8StrideWords, 0u);
	std::uint32_t pal[256]{};
	for (unsigned i = 0; i < 256u; ++i)
		pal[i] = ((255u - i) << 16) | (((i * 7u) & 0xFFu) << 8) | ((i * 13u) & 0xFFu);

	for (unsigned y = 0; y < kH; ++y) {
		for (unsigned x = 0; x < kW; ++x) {
			const std::uint32_t r = (x * 5u + y * 9u) & 0xFFu;
			const std::uint32_t g = (x * 11u + y * 3u) & 0xFFu;
			const std::uint32_t b = (x * 17u + y * 7u) & 0xFFu;
			src_bgrx[y * CpuHdmiScaler::kCaptureStrideWords + x] = (r << 16) | (g << 8) | b;
			const std::uint16_t p565 = static_cast<std::uint16_t>(
				((r >> 3) << 11) | ((g >> 2) << 5) | (b >> 3));
			auto* dst565 = reinterpret_cast<std::uint16_t*>(
				src_565.data() + y * CpuHdmiScaler::kCaptureRgb565StrideWords);
			dst565[x] = p565;
			const std::uint8_t idx = static_cast<std::uint8_t>((x * 3u + y * 7u) & 0xFFu);
			raw_idx[y * kW + x] = idx;
			auto* dst_idx = reinterpret_cast<std::uint8_t*>(
				src_idx_padded.data() + y * CpuHdmiScaler::kCaptureIndex8StrideWords);
			dst_idx[x] = idx;
		}
	}

	CpuHdmiScaler full_scaler, crop_scaler, band_scaler;
	for (CpuHdmiCaptureFormat fmt : {CpuHdmiCaptureFormat::bgrx8888, CpuHdmiCaptureFormat::rgb565, CpuHdmiCaptureFormat::index8}) {
		const std::uint32_t* src_ptr = (fmt == CpuHdmiCaptureFormat::bgrx8888) ? src_bgrx.data()
			: ((fmt == CpuHdmiCaptureFormat::rgb565) ? src_565.data() : src_idx_padded.data());
		const unsigned src_stride = (fmt == CpuHdmiCaptureFormat::bgrx8888) ? CpuHdmiScaler::kCaptureStrideWords
			: ((fmt == CpuHdmiCaptureFormat::rgb565) ? CpuHdmiScaler::kCaptureRgb565StrideWords
				: CpuHdmiScaler::kCaptureIndex8StrideWords);
		const std::uint32_t* pal_ptr = (fmt == CpuHdmiCaptureFormat::index8) ? pal : nullptr;
		for (CpuHdmiScaleMode mode : {CpuHdmiScaleMode::nearest, CpuHdmiScaleMode::bilinear}) {
			for (CpuHdmiCrtMode crt : {CpuHdmiCrtMode::none, CpuHdmiCrtMode::scanlines,
					CpuHdmiCrtMode::grille, CpuHdmiCrtMode::shadow_mask, CpuHdmiCrtMode::crt_full}) {
				std::vector<std::uint32_t> full_out(kScanoutSlotWords, kSentinel);
				std::vector<std::uint32_t> crop_out(kScanoutSlotWords, kSentinel);
				std::vector<std::uint32_t> band_out(kScanoutSlotWords, kSentinel);
				full_scaler.ScaleFrame(src_ptr, src_stride, kW, kH, mode, crt,
					full_out.data(), CpuHdmiScaler::kOutStrideWords, nullptr, fmt, pal_ptr);
				crop_scaler.ScaleFrame(src_ptr, src_stride, kW, kH, mode, crt,
					crop_out.data(), CpuHdmiScaler::kPictureWidth, nullptr, fmt, pal_ptr);
				band_scaler.ScaleBandEx(src_ptr, src_stride, kW, kH, mode, crt,
					band_out.data(), CpuHdmiScaler::kPictureWidth, 0u, 360u, false, 1u, nullptr, fmt, pal_ptr);
				band_scaler.ScaleBandEx(src_ptr, src_stride, kW, kH, mode, crt,
					band_out.data(), CpuHdmiScaler::kPictureWidth, 360u, 720u, false, 1u, nullptr, fmt, pal_ptr);
				for (unsigned oy = 0; oy < CpuHdmiScaler::kPictureHeight; ++oy) {
					for (unsigned ox = 0; ox < CpuHdmiScaler::kPictureWidth; ++ox) {
						const std::uint32_t exp = full_out[oy * CpuHdmiScaler::kOutStrideWords + CpuHdmiScaler::kPictureLeft + ox];
						assert(crop_out[oy * CpuHdmiScaler::kPictureWidth + ox] == exp);
						assert(band_out[oy * CpuHdmiScaler::kPictureWidth + ox] == exp);
					}
				}
				for (std::size_t i = kCropWords; i < kScanoutSlotWords; ++i) {
					assert(crop_out[i] == kSentinel);
					assert(band_out[i] == kSentinel);
				}
			}
		}
	}

	// Dual-band helper test for packed 960 stride on bilinear crt_full.
	{
		std::vector<std::uint32_t> full_out(kScanoutSlotWords, 0u);
		std::vector<std::uint32_t> dual_out(kScanoutSlotWords, kSentinel);
		full_scaler.ScaleFrame(src_bgrx.data(), CpuHdmiScaler::kCaptureStrideWords, kW, kH,
			CpuHdmiScaleMode::bilinear, CpuHdmiCrtMode::crt_full,
			full_out.data(), CpuHdmiScaler::kOutStrideWords);
		CpuHdmiBandHelper helper;
		assert(helper.Start(-1, false));
		helper.Dispatch(src_bgrx.data(), CpuHdmiScaler::kCaptureStrideWords, kW, kH,
			CpuHdmiScaleMode::bilinear, CpuHdmiCrtMode::crt_full,
			dual_out.data(), CpuHdmiScaler::kPictureWidth, 0u, 360u, false, 0u, nullptr,
			CpuHdmiCaptureFormat::bgrx8888, nullptr);
		crop_scaler.ScaleBandEx(src_bgrx.data(), CpuHdmiScaler::kCaptureStrideWords, kW, kH,
			CpuHdmiScaleMode::bilinear, CpuHdmiCrtMode::crt_full,
			dual_out.data(), CpuHdmiScaler::kPictureWidth, 360u, 720u, false, 0u, nullptr,
			CpuHdmiCaptureFormat::bgrx8888, nullptr);
		helper.Wait();
		helper.Stop();
		for (unsigned oy = 0; oy < CpuHdmiScaler::kPictureHeight; ++oy) {
			for (unsigned ox = 0; ox < CpuHdmiScaler::kPictureWidth; ++ox) {
				assert(dual_out[oy * CpuHdmiScaler::kPictureWidth + ox] ==
					full_out[oy * CpuHdmiScaler::kOutStrideWords + CpuHdmiScaler::kPictureLeft + ox]);
			}
		}
		for (std::size_t i = kCropWords; i < kScanoutSlotWords; ++i)
			assert(dual_out[i] == kSentinel);
	}

	// 2. Worker crop_960 lifecycle & atomic overlay transitions across frame, stripe, and beam modes.
	std::vector<std::uint32_t> ref_idx_bgrx(kH * CpuHdmiScaler::kCaptureStrideWords, 0u);
	for (unsigned y = 0; y < kH; ++y)
		for (unsigned x = 0; x < kW; ++x)
			ref_idx_bgrx[y * CpuHdmiScaler::kCaptureStrideWords + x] = pal[raw_idx[y * kW + x]];
	std::vector<std::uint32_t> ref_crop_near(kScanoutSlotWords, 0u);
	full_scaler.ScaleFrame(ref_idx_bgrx.data(), CpuHdmiScaler::kCaptureStrideWords, kW, kH,
		CpuHdmiScaleMode::nearest, CpuHdmiCrtMode::none,
		ref_crop_near.data(), CpuHdmiScaler::kOutStrideWords);

	for (CpuHdmiDeliveryMode dmode : {CpuHdmiDeliveryMode::frame, CpuHdmiDeliveryMode::stripe, CpuHdmiDeliveryMode::beam}) {
		FakeCaptureRig rig;
		rig.support_crop = true;
		std::fill(rig.scanout_mem.begin(), rig.scanout_mem.end(), kSentinel);
		if (dmode == CpuHdmiDeliveryMode::beam) rig.SetRasterBeacon(1, 730);

		CpuHdmiWorker worker;
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = dmode;
		req.stripes = 8;
		req.scale = CpuHdmiScaleMode::nearest;
		req.crt = CpuHdmiCrtMode::none;
		req.realtime = false;
		req.poll_us = 25;
		CpuHdmiStatus status;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());

		auto check_screenshot = [&](bool overlay) {
			std::future<mister::DreamcastFrame> result;
			assert(worker.QueuePresentedFrame(&result).ok());
			assert(result.wait_for(std::chrono::seconds(1)) == std::future_status::ready);
			const auto frame = result.get();
			const std::string header = "P6\n1280 720\n255\n";
			assert(frame.error.ok());
			assert(frame.ppm.compare(0, header.size(), header) == 0);
			assert(frame.ppm.size() == header.size() + kScanoutSlotWords * 3);
			const auto* rgb = reinterpret_cast<const unsigned char*>(frame.ppm.data() + header.size());
			for (std::size_t i = 0; i < kScanoutSlotWords; ++i) {
				const auto pixel = overlay && i == 10 ? 0xFFABCDEFu : ref_crop_near[i];
				assert(rgb[3 * i] == ((pixel >> 16) & 255u));
				assert(rgb[3 * i + 1] == ((pixel >> 8) & 255u));
				assert(rgb[3 * i + 2] == (pixel & 255u));
			}
		};

		// Frame 1 (no overlay): arms crop_960=true, writes packed 960x720, leaves sentinel region untouched.
		rig.PublishIndex8Capture(0, 1, kW, kH, pal, raw_idx.data(), kW);
		rig.SetCaptureProgress(0, 1, true, kW, kH, kH);
		for (int i = 0; i < 400 && worker.Status().frames_presented < 1; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.Status().frames_presented == 1);
		assert(rig.crop_960.load() && rig.last_presented_crop.load());
		const std::uint8_t front1 = rig.back_slot.load() ^ 1u;
		for (unsigned oy = 0; oy < CpuHdmiScaler::kPictureHeight; ++oy) {
			for (unsigned ox = 0; ox < CpuHdmiScaler::kPictureWidth; ++ox) {
				assert(rig.scanout_mem[front1 * kScanoutSlotWords + oy * CpuHdmiScaler::kPictureWidth + ox] ==
					ref_crop_near[oy * CpuHdmiScaler::kOutStrideWords + CpuHdmiScaler::kPictureLeft + ox]);
			}
		}
		for (std::size_t i = kCropWords; i < kScanoutSlotWords; ++i)
			assert(rig.scanout_mem[front1 * kScanoutSlotWords + i] == kSentinel);

		check_screenshot(false);

		// Open Tenfoot overlay: must force double-buffered Present and switch to crop_960=false + full 1280x720.
		const unsigned presents_before_ov = rig.present_calls.load();
		worker.SetOverlayVisible(true);
		int ov_fd = -1;
		assert(worker.DupOverlayFd(&ov_fd).ok());
		void* ov_map = mmap(nullptr, CpuHdmiScaler::kOverlayViewBytes, PROT_READ | PROT_WRITE,
			MAP_SHARED, ov_fd, 0);
		close(ov_fd);
		assert(ov_map != MAP_FAILED);
		std::uint8_t ov_slot = 0;
		assert(worker.OverlayBackSlot(&ov_slot).ok());
		auto* ov_px = reinterpret_cast<std::uint32_t*>(
			static_cast<std::uint8_t*>(ov_map) +
			static_cast<std::size_t>(ov_slot) * CpuHdmiScaler::kOverlaySlotBytes);
		std::memset(ov_px, 0, CpuHdmiScaler::kOverlaySlotBytes);
		ov_px[10] = 0xFFABCDEFu; // left pillarbox
		MenuDisplayInfo ov_info;
		assert(worker.PublishOverlaySlot(ov_slot, &ov_info).ok());
		for (int i = 0; i < 400 && rig.present_calls.load() <= presents_before_ov; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(rig.present_calls.load() > presents_before_ov);
		assert(!rig.crop_960.load() && !rig.last_presented_crop.load());
		const std::uint8_t front_ov = rig.back_slot.load() ^ 1u;
		assert(front_ov != front1);
		assert(rig.scanout_mem[front_ov * kScanoutSlotWords + 10] == 0xFFABCDEFu);
		assert(rig.scanout_mem[front_ov * kScanoutSlotWords + 11] == 0xFF000000u);
		assert(rig.scanout_mem[front_ov * kScanoutSlotWords + CpuHdmiScaler::kPictureLeft + 5] ==
			ref_crop_near[CpuHdmiScaler::kPictureLeft + 5]);

		check_screenshot(true); // No new source frame is needed for an overlay screenshot.

		// Dismiss overlay: must force double-buffered Present and return to crop_960=true + packed 960x720.
		const unsigned presents_before_dismiss = rig.present_calls.load();
		const std::uint8_t next_back = front_ov ^ 1u;
		std::fill(rig.scanout_mem.begin() + next_back * kScanoutSlotWords,
			rig.scanout_mem.begin() + (next_back + 1u) * kScanoutSlotWords, kSentinel);
		worker.SetOverlayVisible(false);
		(void)munmap(ov_map, CpuHdmiScaler::kOverlayViewBytes);
		// Also test beam-direct vs next frame cleanly: first trigger dismiss refresh, then next frame.
		for (int i = 0; i < 400 && rig.present_calls.load() <= presents_before_dismiss; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(rig.present_calls.load() > presents_before_dismiss);
		assert(rig.crop_960.load() && rig.last_presented_crop.load());
		const std::uint8_t front_back = rig.back_slot.load() ^ 1u;
		assert(front_back != front_ov);
		for (std::size_t i = kCropWords; i < kScanoutSlotWords; ++i)
			assert(rig.scanout_mem[front_back * kScanoutSlotWords + i] == kSentinel);

		// Frame 2 with no overlay change: in beam mode, must stay beam-direct (0 additional Present calls).
		const unsigned presents_before_f2 = rig.present_calls.load();
		rig.PublishIndex8Capture(1, 2, kW, kH, pal, raw_idx.data(), kW);
		rig.SetCaptureProgress(1, 2, true, kW, kH, kH);
		for (int i = 0; i < 400 && worker.Status().last_source_sequence < 2; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.Status().last_source_sequence == 2);
		assert(rig.crop_960.load());
		if (dmode == CpuHdmiDeliveryMode::beam) {
			assert(rig.present_calls.load() == presents_before_f2);
		} else {
			assert(rig.present_calls.load() > presents_before_f2);
		}
		check_screenshot(false);
		assert(worker.Stop().state == "stopped");
	}

	// 3. Beam + crt_full worker path (exercises dual-helper chosen_b dispatch on A76) with crop_960=1.
	{
		std::vector<std::uint32_t> ref_crt_full(kScanoutSlotWords, 0u);
		full_scaler.ScaleFrame(ref_idx_bgrx.data(), CpuHdmiScaler::kCaptureStrideWords, kW, kH,
			CpuHdmiScaleMode::bilinear, CpuHdmiCrtMode::crt_full,
			ref_crt_full.data(), CpuHdmiScaler::kOutStrideWords);

		FakeCaptureRig rig;
		rig.support_crop = true;
		std::fill(rig.scanout_mem.begin(), rig.scanout_mem.end(), kSentinel);
		rig.SetRasterBeacon(1, 730);
		CpuHdmiWorker worker;
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = CpuHdmiDeliveryMode::beam;
		req.stripes = 8;
		req.scale = CpuHdmiScaleMode::bilinear;
		req.crt = CpuHdmiCrtMode::crt_full;
		req.realtime = false;
		req.poll_us = 25;
		CpuHdmiStatus status;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());

		rig.PublishIndex8Capture(0, 1, kW, kH, pal, raw_idx.data(), kW);
		rig.SetCaptureProgress(0, 1, true, kW, kH, kH);
		for (int i = 0; i < 400 && worker.Status().frames_presented < 1; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.Status().frames_presented == 1);

		rig.PublishIndex8Capture(1, 2, kW, kH, pal, raw_idx.data(), kW);
		rig.SetCaptureProgress(1, 2, true, kW, kH, kH);
		for (int i = 0; i < 400 && worker.Status().last_source_sequence < 2; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.Status().last_source_sequence == 2);
		assert(rig.crop_960.load() && rig.last_presented_crop.load());
		const std::uint8_t front_crt = rig.back_slot.load() ^ 1u;
		for (unsigned oy = 0; oy < CpuHdmiScaler::kPictureHeight; ++oy) {
			for (unsigned ox = 0; ox < CpuHdmiScaler::kPictureWidth; ++ox) {
				assert(rig.scanout_mem[front_crt * kScanoutSlotWords + oy * CpuHdmiScaler::kPictureWidth + ox] ==
					ref_crt_full[oy * CpuHdmiScaler::kOutStrideWords + CpuHdmiScaler::kPictureLeft + ox]);
			}
		}
		for (std::size_t i = kCropWords; i < kScanoutSlotWords; ++i)
			assert(rig.scanout_mem[front_crt * kScanoutSlotWords + i] == kSentinel);
		assert(worker.Stop().state == "stopped");
	}
}

void TestQueueFrameCaptureFormatsAndCoalescing()
{
	// Verify raw RGB24 extraction across FVC1, FV56, FVI1, FV24, display capture,
	// static-screen reuse of last_frame, and concurrent coalesced waiters.
	constexpr unsigned kW = 16u;
	constexpr unsigned kH = 8u;
	std::vector<std::uint32_t> src(kW * kH, 0u);
	std::string expected_rgb24(kW * kH * 3u, '\0');
	for (unsigned y = 0; y < kH; ++y) {
		for (unsigned x = 0; x < kW; ++x) {
			const std::uint32_t r = (x * 16u) & 0xFFu;
			const std::uint32_t g = (y * 32u) & 0xFFu;
			const std::uint32_t b = ((x + y) * 11u) & 0xFFu;
			src[y * kW + x] = (r << 16) | (g << 8) | b;
			const std::size_t off = (y * kW + x) * 3u;
			expected_rgb24[off] = static_cast<char>(r);
			expected_rgb24[off + 1] = static_cast<char>(g);
			expected_rgb24[off + 2] = static_cast<char>(b);
		}
	}

	auto start_worker = [](FakeCaptureRig& rig, CpuHdmiWorker& worker, bool crop) {
		rig.support_crop = crop;
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = CpuHdmiDeliveryMode::frame;
		req.scale = CpuHdmiScaleMode::nearest;
		req.crt = CpuHdmiCrtMode::none;
		req.realtime = false;
		req.poll_us = 25;
		CpuHdmiStatus st;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &st).ok());
	};

	// 1. FVC1 (bgrx8888) + coalesced raw/auto/display waiters + static reuse
	{
		FakeCaptureRig rig;
		CpuHdmiWorker worker;
		start_worker(rig, worker, true);
		auto* slot0 = rig.capture_mem.data();
		for (unsigned y = 0; y < kH; ++y)
			std::memcpy(slot0 + y * CpuHdmiScaler::kCaptureStrideWords, src.data() + y * kW, kW * 4u);
		rig.CommitCapture(0, 1, kW, kH, kCaptureMagic);
		for (int i = 0; i < 400 && worker.Status().frames_presented < 1; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.Status().frames_presented == 1);

		// Coalesce 2 raw + 1 auto + 1 display on a static screen (no new sequence published).
		std::future<mister::CapturedFrame> r1, r2, a1, d1;
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::raw, &r1).ok());
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::raw, &r2).ok());
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::auto_select, &a1).ok());
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::display, &d1).ok());

		const auto fr1 = r1.get();
		const auto fr2 = r2.get();
		const auto fa1 = a1.get();
		const auto fd1 = d1.get();
		for (const auto& f : {fr1, fr2, fa1}) {
			assert(f.error.ok());
			assert(f.source == "raw" && f.capture_format == "fvc1");
			assert(f.width == kW && f.height == kH && f.stride == kW * 3u && f.sequence == 1u);
			assert(f.monotonic_ns > 0);
			assert(f.rgb24 == expected_rgb24);
		}
		assert(fd1.error.ok() && fd1.source == "display" && fd1.capture_format == "bgrx8888");
		assert(fd1.width == 1280u && fd1.height == 720u && fd1.stride == 1280u * 3u);
		assert(fd1.monotonic_ns > 0);
		assert(fd1.rgb24.size() == 1280u * 720u * 3u);
		// Left pillarbox on cropped display frame must be pure black.
		assert(fd1.rgb24[0] == 0 && fd1.rgb24[1] == 0 && fd1.rgb24[2] == 0);
		// Center pixel (x=160, y=0) matches source (0, 0).
		assert(static_cast<unsigned char>(fd1.rgb24[160u * 3u]) == static_cast<unsigned char>(expected_rgb24[0]));
		assert(worker.Stop().state == "stopped");
	}

	// 1b. A turned picture: raw stays as the core drew it, auto is as shown.
	for (const CpuHdmiRotation rotation : {CpuHdmiRotation::clockwise, CpuHdmiRotation::anticlockwise,
			CpuHdmiRotation::upside_down}) {
		FakeCaptureRig rig;
		rig.rotation.store(rotation);
		CpuHdmiWorker worker;
		start_worker(rig, worker, true);
		for (unsigned y = 0; y < kH; ++y)
			std::memcpy(rig.capture_mem.data() + y * CpuHdmiScaler::kCaptureStrideWords, src.data() + y * kW, kW * 4u);
		rig.CommitCapture(0, 1, kW, kH, kCaptureMagic);
		std::future<mister::CapturedFrame> raw, shown;
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::raw, &raw).ok());
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::auto_select, &shown).ok());
		const auto r = raw.get();
		const auto a = shown.get();
		assert(r.error.ok() && r.width == kW && r.height == kH && r.rgb24 == expected_rgb24);
		const bool quarter = rotation != CpuHdmiRotation::upside_down;
		assert(a.error.ok() && a.width == (quarter ? kH : kW) && a.height == (quarter ? kW : kH));
		assert(a.stride == a.width * 3u && a.rgb24.size() == expected_rgb24.size());
		std::vector<std::uint32_t> turned;
		CpuHdmiScaler().RotateFrame(src.data(), kW, kW, kH, CpuHdmiCaptureFormat::bgrx8888, nullptr, rotation, &turned);
		for (std::size_t i = 0; i < turned.size(); ++i)
			for (unsigned c = 0; c < 3; ++c)
				assert(static_cast<unsigned char>(a.rgb24[i * 3u + c]) == ((turned[i] >> (16u - 8u * c)) & 0xFFu));
		assert(worker.Stop().state == "stopped");
	}

	// 2. FV56 (rgb565)
	{
		FakeCaptureRig rig;
		CpuHdmiWorker worker;
		start_worker(rig, worker, false);
		auto* px16 = reinterpret_cast<std::uint16_t*>(rig.capture_mem.data());
		std::string want(kW * kH * 3u, '\0');
		for (unsigned y = 0; y < kH; ++y) {
			for (unsigned x = 0; x < kW; ++x) {
				const std::uint16_t r5 = (x * 2u) & 0x1Fu;
				const std::uint16_t g6 = (y * 8u) & 0x3Fu;
				const std::uint16_t b5 = (x + y) & 0x1Fu;
				px16[y * (CpuHdmiScaler::kCaptureRgb565StrideWords * 2u) + x] =
					static_cast<std::uint16_t>((r5 << 11) | (g6 << 5) | b5);
				const std::size_t off = (y * kW + x) * 3u;
				want[off] = static_cast<char>((r5 << 3) | (r5 >> 2));
				want[off + 1] = static_cast<char>((g6 << 2) | (g6 >> 4));
				want[off + 2] = static_cast<char>((b5 << 3) | (b5 >> 2));
			}
		}
		rig.CommitCapture(0, 1, kW, kH, kCaptureMagicRgb565);
		std::future<mister::CapturedFrame> f;
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::raw, &f).ok());
		const auto got = f.get();
		assert(got.error.ok() && got.capture_format == "fv56" && got.width == kW && got.height == kH);
		assert(got.rgb24 == want);
		assert(worker.Stop().state == "stopped");
	}

	// 3. FVI1 (index8 + 1 KiB palette)
	{
		FakeCaptureRig rig;
		CpuHdmiWorker worker;
		start_worker(rig, worker, false);
		std::uint32_t pal[256]{};
		std::vector<std::uint8_t> idx(kW * kH);
		for (unsigned i = 0; i < 256; ++i)
			pal[i] = (i << 16) | (((i * 3u) & 0xFFu) << 8) | ((255u - i) & 0xFFu);
		std::string want(kW * kH * 3u, '\0');
		for (unsigned y = 0; y < kH; ++y) {
			for (unsigned x = 0; x < kW; ++x) {
				const auto v = static_cast<std::uint8_t>(y * kW + x);
				idx[y * kW + x] = v;
				const std::uint32_t p = pal[v];
				const std::size_t off = (y * kW + x) * 3u;
				want[off] = static_cast<char>(p >> 16);
				want[off + 1] = static_cast<char>(p >> 8);
				want[off + 2] = static_cast<char>(p);
			}
		}
		rig.PublishIndex8Capture(0, 1, kW, kH, pal, idx.data(), kW);
		std::future<mister::CapturedFrame> f;
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::raw, &f).ok());
		const auto got = f.get();
		assert(got.error.ok() && got.capture_format == "fvi1" && got.width == kW && got.height == kH);
		assert(got.rgb24 == want);
		assert(worker.Stop().state == "stopped");
	}

	// 4. FV24 (packed bgr888)
	{
		FakeCaptureRig rig;
		CpuHdmiWorker worker;
		start_worker(rig, worker, false);
		auto* dst_bytes = reinterpret_cast<std::uint8_t*>(rig.capture_mem.data());
		for (unsigned y = 0; y < kH; ++y) {
			auto* row = dst_bytes + y * (CpuHdmiScaler::kCaptureBgr888StrideWords * 4u);
			for (unsigned x = 0; x < kW; ++x) {
				const std::uint32_t p = src[y * kW + x];
				row[x * 3u + 0] = static_cast<std::uint8_t>(p);
				row[x * 3u + 1] = static_cast<std::uint8_t>(p >> 8);
				row[x * 3u + 2] = static_cast<std::uint8_t>(p >> 16);
			}
		}
		rig.CommitCapture(0, 1, kW, kH, kCaptureMagicBgr888);
		std::future<mister::CapturedFrame> f;
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::raw, &f).ok());
		const auto got = f.get();
		assert(got.error.ok() && got.capture_format == "fv24" && got.width == kW && got.height == kH);
		assert(got.rgb24 == expected_rgb24);
		assert(worker.Stop().state == "stopped");
	}
}

void TestDisplayCaptureLeavesThePresenterAlone()
{
	CpuHdmiRequest req;
	req.action = CpuHdmiAction::start;
	req.stripes = 8;
	req.scale = CpuHdmiScaleMode::nearest;
	req.crt = CpuHdmiCrtMode::none;
	req.realtime = false;
	req.poll_us = 25;
	CpuHdmiStatus status;
	auto pixel = [](const mister::CapturedFrame& frame, unsigned x, unsigned y) {
		const auto* p = reinterpret_cast<const unsigned char*>(frame.rgb24.data()) + (y * 1280u + x) * 3u;
		return static_cast<std::uint32_t>(p[0]) << 16 | static_cast<std::uint32_t>(p[1]) << 8 | p[2];
	};

	// The picture on screen is captured while the presenter is busy with the next.
	{
		FakeCaptureRig rig;
		rig.support_crop = true;
		CpuHdmiWorker worker;
		req.mode = CpuHdmiDeliveryMode::frame;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());
		std::future<mister::CapturedFrame> shown;
		// Asked for before there is a picture, it waits for the first.
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::display, &shown).ok());
		assert(shown.wait_for(std::chrono::milliseconds(20)) == std::future_status::timeout);
		rig.PublishCapture(0, 1, 320, 240, 0x00112233u);
		assert(pixel(shown.get(), 640, 300) == 0x112233u);
		rig.hold_present.store(true);
		rig.PublishCapture(1, 2, 320, 240, 0x00445566u);
		while (!rig.present_held.load()) std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::display, &shown).ok());
		assert(shown.wait_for(std::chrono::seconds(10)) == std::future_status::ready);
		const auto first = shown.get();
		assert(first.error.ok() && pixel(first, 640, 300) == 0x112233u && pixel(first, 100, 300) == 0u);
		rig.hold_present.store(false);
		for (int i = 0; i < 1000 && worker.Status().last_source_sequence < 2; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::display, &shown).ok());
		assert(pixel(shown.get(), 640, 300) == 0x445566u);
		assert(worker.Stop().state == "stopped");
	}

	// A capture still waiting for a picture ends with the worker, which can start again.
	{
		FakeCaptureRig rig;
		CpuHdmiWorker worker;
		for (int run = 0; run < 2; ++run) {
			assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());
			std::future<mister::CapturedFrame> never;
			for (int i = 0; i < 16; ++i)
				assert(worker.QueueFrameCapture(mister::FrameCaptureSource::display, &never).ok());
			std::future<mister::CapturedFrame> refused;
			assert(worker.QueueFrameCapture(mister::FrameCaptureSource::display, &refused).code == ErrorCode::busy);
			assert(worker.Stop().state == "stopped");
			assert(!never.get().error.ok());
		}
	}

	// Every capture of a moving picture is one whole frame, also when frames
	// are drawn straight into the slot on screen.
	for (CpuHdmiDeliveryMode mode : {CpuHdmiDeliveryMode::frame, CpuHdmiDeliveryMode::stripe, CpuHdmiDeliveryMode::beam}) {
		FakeCaptureRig rig;
		rig.support_crop = true;
		if (mode == CpuHdmiDeliveryMode::beam) rig.SetRasterBeacon(1, 730);
		CpuHdmiWorker worker;
		req.mode = mode;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());
		std::atomic<bool> done{false};
		std::thread core([&] {
			for (std::uint32_t sequence = 1; !done.load(); ++sequence) {
				const unsigned slot = sequence % 3u;
				rig.PublishCapture(slot, sequence, 320, 240, sequence * 0x00010307u);
				rig.SetCaptureProgress(slot, sequence, true, 320, 240, 240);
				std::this_thread::sleep_for(std::chrono::milliseconds(40));
			}
		});
		for (int i = 0; i < 20; ++i) {
			std::future<mister::CapturedFrame> shown;
			assert(worker.QueueFrameCapture(mister::FrameCaptureSource::display, &shown).ok());
			const auto frame = shown.get();
			assert(frame.error.ok());
			const std::uint32_t colour = pixel(frame, 160, 0);
			for (unsigned y = 0; y < 720; ++y)
				for (unsigned x = 160; x < 1120; ++x) assert(pixel(frame, x, y) == colour);
		}
		done.store(true);
		core.join();
		assert(worker.Stop().state == "stopped");
	}
}

void TestOverlayLazyAllocationAndRestartIsolation()
{
#if defined(__linux__)
	FakeCaptureRig rig;
	CpuHdmiWorker worker;
	CpuHdmiRequest req;
	req.action = CpuHdmiAction::start;
	req.mode = CpuHdmiDeliveryMode::frame;
	req.scale = CpuHdmiScaleMode::nearest;
	req.crt = CpuHdmiCrtMode::none;
	req.realtime = false;
	req.poll_us = 25;

	// Session 1: start and stop without ever publishing an overlay.
	CpuHdmiStatus status;
	assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());
	assert(worker.OverlayFramesComposited() == 0);
	assert(worker.Stop().state == "stopped");

	// Session 2: publish an overlay to verify lazy allocation and compositing.
	assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status, true).ok());
	{
		int ov_fd = -1;
		assert(worker.DupOverlayFd(&ov_fd).ok());
		void* ov_map = mmap(nullptr, CpuHdmiScaler::kOverlayViewBytes, PROT_READ | PROT_WRITE,
			MAP_SHARED, ov_fd, 0);
		close(ov_fd);
		assert(ov_map != MAP_FAILED);
		std::uint8_t ov_slot = 0;
		assert(worker.OverlayBackSlot(&ov_slot).ok());
		auto* ov_px = reinterpret_cast<std::uint32_t*>(
			static_cast<std::uint8_t*>(ov_map) +
			static_cast<std::size_t>(ov_slot) * CpuHdmiScaler::kOverlaySlotBytes);
		std::memset(ov_px, 0, CpuHdmiScaler::kOverlaySlotBytes);
		ov_px[10] = 0xFF112233u;
		MenuDisplayInfo ov_info;
		assert(worker.PublishOverlaySlot(ov_slot, &ov_info).ok());
		for (int i = 0; i < 400 && worker.OverlayFramesComposited() < 1; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.OverlayFramesComposited() >= 1);
		const std::uint8_t front = rig.back_slot.load() ^ 1u;
		assert(rig.scanout_mem[front * kScanoutSlotWords + 10] == 0xFF112233u);
		(void)munmap(ov_map, CpuHdmiScaler::kOverlayViewBytes);
	}
	assert(worker.Stop().state == "stopped");

	// Session 3: restart with initial_overlay_visible=true and confirm stale Session 2
	// pixels are NOT exposed or composited before a fresh publish.
	std::fill(rig.scanout_mem.begin(), rig.scanout_mem.end(), 0u);
	assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status, true).ok());
	assert(worker.OverlayFramesComposited() == 0);
	const unsigned presents_before_f1 = rig.present_calls.load();
	rig.WriteCaptureRows(0, 0, 8u, 16u, 0x00405060u);
	rig.CommitCapture(0, 1, 16u, 8u);
	for (int i = 0; i < 400 && rig.present_calls.load() <= presents_before_f1; ++i)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	assert(rig.present_calls.load() > presents_before_f1);
	assert(worker.OverlayFramesComposited() == 0);
	const std::uint8_t front_f1 = rig.back_slot.load() ^ 1u;
	assert(rig.scanout_mem[front_f1 * kScanoutSlotWords + 10] == CpuHdmiScaler::kOpaqueAlphaMask);

	// Publish a fresh overlay in Session 3 and confirm buffer reuse works cleanly.
	{
		int ov_fd = -1;
		assert(worker.DupOverlayFd(&ov_fd).ok());
		void* ov_map = mmap(nullptr, CpuHdmiScaler::kOverlayViewBytes, PROT_READ | PROT_WRITE,
			MAP_SHARED, ov_fd, 0);
		close(ov_fd);
		assert(ov_map != MAP_FAILED);
		std::uint8_t ov_slot = 0;
		assert(worker.OverlayBackSlot(&ov_slot).ok());
		auto* ov_px = reinterpret_cast<std::uint32_t*>(
			static_cast<std::uint8_t*>(ov_map) +
			static_cast<std::size_t>(ov_slot) * CpuHdmiScaler::kOverlaySlotBytes);
		std::memset(ov_px, 0, CpuHdmiScaler::kOverlaySlotBytes);
		ov_px[10] = 0xFF445566u;
		MenuDisplayInfo ov_info;
		assert(worker.PublishOverlaySlot(ov_slot, &ov_info).ok());
		for (int i = 0; i < 400 && worker.OverlayFramesComposited() < 1; ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(worker.OverlayFramesComposited() >= 1);
		const std::uint8_t front_ov = rig.back_slot.load() ^ 1u;
		assert(rig.scanout_mem[front_ov * kScanoutSlotWords + 10] == 0xFF445566u);
		(void)munmap(ov_map, CpuHdmiScaler::kOverlayViewBytes);
	}
	assert(worker.Stop().state == "stopped");
#endif
}

} // namespace

void TestPictureShapes()
{
	// 4:3, 16:9, 3:2, NES 64:49, Neo Geo 10:7, taller than the screen's lines
	// allow, wider than 16:9, full screen, a custom ratio, sizes in pixels.
	struct Shape { unsigned arx, ary, width; };
	const Shape shapes[] = {
		{4, 3, 960}, {16, 9, 1280}, {3, 2, 1080}, {64, 49, 940}, {10, 7, 1028}, {3, 4, 540},
		{21, 9, 1280}, {0, 0, 1280}, {1, 0, 1280}, {2, 0, 1280}, {4095, 1, 1280}, {1, 4095, 1},
		{0x1000 | 640, 0x1000 | 480, 960}, {0x1000 | 720, 0x1000 | 720, 720},
	};
	for (const Shape& shape : shapes)
		assert(CpuHdmiScaler::PictureWidthForShape(shape.arx, shape.ary) == shape.width);

	std::vector<std::uint32_t> src(800u * 240u, 0xCAFEBABEu);
	for (unsigned y = 0; y < 240; ++y)
		for (unsigned x = 0; x < 320; ++x)
			src[y * 800u + x] = ((x * 13u + y * 7u) % 256u) << 16 | ((x * 5u + y * 19u + 80u) % 256u) << 8 |
				((x * 11u + y * 3u + 120u) % 256u);
	std::vector<std::uint32_t> overlay(kScanoutSlotWords, 0u);
	overlay[300u * 1280u + 20u] = 0x80102030u;
	overlay[300u * 1280u + 640u] = 0xFF405060u;
	overlay[400u * 1280u + 1270u] = 0x40203040u;
	CpuHdmiOverlayView view;
	CpuHdmiScaler::AnalyzeOverlay(overlay.data(), 1280u, &view);

	CpuHdmiScaler scaler;
	CpuHdmiBandHelper helper;
	assert(helper.Start(-1, false));
	for (unsigned width : {540u, 881u, 940u, 960u, 961u, 1028u, 1080u, 1279u, 1280u}) {
		scaler.SetPictureWidth(width);
		helper.SetPictureWidth(width);
		assert(scaler.FitsCrop() == (width <= 960u));
		for (CpuHdmiScaleMode mode : {CpuHdmiScaleMode::nearest, CpuHdmiScaleMode::bilinear}) {
			std::vector<std::uint32_t> unmasked, want;
			RefScaleFrame(src, 320, 240, mode, &unmasked, width);
			for (CpuHdmiCrtMode crt : {CpuHdmiCrtMode::none, CpuHdmiCrtMode::scanlines, CpuHdmiCrtMode::grille,
					CpuHdmiCrtMode::shadow_mask, CpuHdmiCrtMode::crt_full}) {
				RefApplyCrt(unmasked, 240, crt, &want, width);
				// One guard row after the picture.
				std::vector<std::uint32_t> got(kScanoutSlotWords + 1280u, 0x12345678u);
				scaler.ScaleFrame(src.data(), 800u, 320, 240, mode, crt, got.data(), 1280u);
				assert(std::equal(want.begin(), want.end(), got.begin()));
				for (std::size_t i = kScanoutSlotWords; i < got.size(); ++i) assert(got[i] == 0x12345678u);

				// Two bands on two threads make the same frame.
				std::vector<std::uint32_t> dual(kScanoutSlotWords, 0u);
				helper.Dispatch(src.data(), 800u, 320, 240, mode, crt, dual.data(), 1280u, 0u, 360u, true, 0u, nullptr);
				scaler.ScaleBandEx(src.data(), 800u, 320, 240, mode, crt, dual.data(), 1280u, 360u, 720u, true, 0u, nullptr);
				helper.Wait();
				assert(dual == want);

				// The overlay covers the whole screen, over the picture or beside it.
				std::vector<std::uint32_t> mixed(kScanoutSlotWords, 0u);
				scaler.ScaleFrame(src.data(), 800u, 320, 240, mode, crt, mixed.data(), 1280u, &view);
				for (std::size_t i = 0; i < kScanoutSlotWords; ++i)
					assert(mixed[i] == ReferenceCompositePixel(want[i], overlay[i]));

				if (width > 960u) continue;
				std::vector<std::uint32_t> packed(960u * 720u, 0u);
				scaler.ScaleFrame(src.data(), 800u, 320, 240, mode, crt, packed.data(), 960u);
				for (unsigned oy = 0; oy < 720; ++oy)
					assert(std::equal(packed.begin() + oy * 960u, packed.begin() + (oy + 1u) * 960u,
						want.begin() + oy * 1280u + 160u));
			}
		}
	}
	helper.Stop();
}

void TestWorkerFollowsThePictureShape()
{
	for (CpuHdmiDeliveryMode mode : {CpuHdmiDeliveryMode::frame, CpuHdmiDeliveryMode::stripe, CpuHdmiDeliveryMode::beam}) {
		FakeCaptureRig rig;
		rig.support_crop = true;
		if (mode == CpuHdmiDeliveryMode::beam) rig.SetRasterBeacon(1, 730);
		CpuHdmiWorker worker;
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = mode;
		req.stripes = 8;
		req.scale = CpuHdmiScaleMode::nearest;
		req.crt = CpuHdmiCrtMode::none;
		req.realtime = false;
		req.poll_us = 25;
		CpuHdmiStatus status;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());
		std::uint32_t sequence = 0;
		auto show = [&] {
			++sequence;
			const unsigned slot = sequence % 3u;
			rig.PublishCapture(slot, sequence, 320, 240, 0x00102030u);
			rig.SetCaptureProgress(slot, sequence, true, 320, 240, 240);
			for (int i = 0; i < 1000 && worker.Status().last_source_sequence < sequence; ++i)
				std::this_thread::sleep_for(std::chrono::milliseconds(1));
			assert(worker.Status().last_source_sequence == sequence);
		};
		auto front_row = [&] {
			return rig.scanout_mem.data() + (rig.back_slot.load() ^ 1u) * kScanoutSlotWords + 300u * 1280u;
		};
		show();
		assert(rig.last_presented_crop.load());
		// 3:2 no longer fits the cropped scanout; the shape is read every 100 ms.
		rig.picture_width.store(1080);
		std::this_thread::sleep_for(std::chrono::milliseconds(120));
		show();
		assert(!rig.last_presented_crop.load());
		// The launcher draws its surround around the picture reported here.
		assert(worker.Picture().x == 100 && worker.Picture().w == 1080 && worker.Picture().h == 720);
		const std::uint32_t* row = front_row();
		assert(row[99] == 0xFF000000u && row[100] == 0xFF102030u && row[1179] == 0xFF102030u && row[1180] == 0xFF000000u);
		// Back to a picture that fits, in the packed 960 columns.
		rig.picture_width.store(940);
		std::this_thread::sleep_for(std::chrono::milliseconds(120));
		show();
		assert(rig.last_presented_crop.load());
		row = rig.scanout_mem.data() + (rig.back_slot.load() ^ 1u) * kScanoutSlotWords + 300u * 960u;
		assert(row[9] == 0xFF000000u && row[10] == 0xFF102030u && row[949] == 0xFF102030u && row[950] == 0xFF000000u);
		assert(worker.Stop().state == "stopped");
	}
}

// A core's own 1280x720 picture is copied as it is, whatever the scaling, and
// the core can go back and forth between it and its captured picture.
void TestWorkerDirectFrames()
{
	constexpr std::uint32_t kBegin = 0x08000000u;
	constexpr unsigned kStride = 1344; // words
	for (CpuHdmiDeliveryMode mode : {CpuHdmiDeliveryMode::frame, CpuHdmiDeliveryMode::stripe, CpuHdmiDeliveryMode::beam}) {
		FakeCaptureRig rig;
		rig.support_crop = true;
		rig.rotation.store(CpuHdmiRotation::none);
		rig.direct_mem.resize(2u * 0x00400000u / 4u);
		for (std::size_t i = 0; i < rig.direct_mem.size(); ++i)
			rig.direct_mem[i] = static_cast<std::uint32_t>(i * 2654435761u); // the top byte is not alpha
		if (mode == CpuHdmiDeliveryMode::beam) rig.SetRasterBeacon(1, 730);
		CpuHdmiWorker worker;
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = mode;
		req.stripes = 8;
		req.scale = CpuHdmiScaleMode::bilinear;
		req.crt = CpuHdmiCrtMode::scanlines;
		req.realtime = false;
		req.poll_us = 25;
		CpuHdmiStatus status;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());
		std::uint32_t sequence = 0;
		auto wait = [&] {
			for (int i = 0; i < 1000 && worker.Status().last_source_sequence < sequence; ++i)
				std::this_thread::sleep_for(std::chrono::milliseconds(1));
			assert(worker.Status().last_source_sequence == sequence);
		};
		auto show_captured = [&] {
			++sequence;
			rig.PublishCapture(sequence % 3u, sequence, 320, 240, 0x00102030u);
			rig.SetCaptureProgress(sequence % 3u, sequence, true, 320, 240, 240);
			wait();
			assert(rig.last_presented_crop.load());
			assert(worker.Picture().x == 160 && worker.Picture().w == 960);
		};
		auto show_direct = [&](std::uint32_t offset) {
			++sequence;
			rig.CommitDirect(sequence % 3u, sequence, kBegin + offset, kStride * 4u);
			wait();
			assert(!rig.last_presented_crop.load());
			assert(worker.Picture().x == 0 && worker.Picture().w == 1280 && worker.Picture().h == 720);
			const std::uint32_t* out = rig.scanout_mem.data() + (rig.back_slot.load() ^ 1u) * kScanoutSlotWords;
			for (unsigned y = 0; y < 720; ++y)
				for (unsigned x = 0; x < 1280; ++x)
					assert(out[y * 1280 + x] == (rig.direct_mem[offset / 4 + y * kStride + x] | 0xFF000000u));
		};
		show_captured();
		show_direct(0);
		show_direct(0x00400000u); // a page flip
		std::future<mister::CapturedFrame> raw;
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::raw, &raw).ok());
		const auto r = raw.get();
		assert(r.error.ok() && r.capture_format == "fvd1" && r.width == 1280 && r.height == 720 && r.sequence == sequence);
		const std::uint32_t last = rig.direct_mem[0x00400000u / 4 + 719 * kStride + 1279];
		assert(static_cast<unsigned char>(r.rgb24[1280 * 720 * 3 - 1]) == (last & 0xFFu));
		assert(static_cast<unsigned char>(r.rgb24[1280 * 720 * 3 - 3]) == ((last >> 16) & 0xFFu));
		show_captured();
		show_direct(64);

		// Descriptions that would read outside the region, or of another size, are ignored.
		const unsigned presented = worker.Status().frames_presented;
		struct Bad { std::uint32_t offset, stride; unsigned w, h; };
		for (const Bad& bad : {Bad{0, 5120, 1280, 720}, Bad{kBegin + 4, 5120, 1280, 720}, Bad{kBegin, 5056, 1280, 720},
				Bad{kBegin, 5124, 1280, 720}, Bad{0x10000000u - 5120u * 719u, 5120, 1280, 720},
				Bad{kBegin, 0xFFFFFFC0u, 1280, 720}, Bad{0xFFFFFFC0u, 5120, 1280, 720}, Bad{kBegin, 5120, 800, 600}})
			rig.CommitDirect((sequence + 1u) % 3u, sequence + 1u, bad.offset, bad.stride, bad.w, bad.h),
				std::this_thread::sleep_for(std::chrono::milliseconds(5));
		assert(worker.Status().frames_presented == presented && worker.Status().state == "running");
		assert(worker.Stop().state == "stopped");
	}

	// The overlay lies over the whole picture.
	std::vector<std::uint32_t> src(1280 * 720), ov(1280 * 720, 0u), out(1280 * 720);
	for (std::size_t i = 0; i < src.size(); ++i) src[i] = static_cast<std::uint32_t>(i * 2654435761u);
	for (unsigned x = 0; x < 1280; ++x) {
		ov[100 * 1280 + x] = 0x80402010u;
		if (x < 160) ov[200 * 1280 + x] = 0xFF010203u;
	}
	CpuHdmiOverlayView view;
	CpuHdmiScaler::AnalyzeOverlay(ov.data(), 1280, &view);
	CpuHdmiScaler().CopyFullFrame(src.data(), 1280, out.data(), &view);
	for (std::size_t i = 0; i < out.size(); ++i) assert(out[i] == ReferenceCompositePixel(src[i], ov[i]));
}

void TestRotatedFrames()
{
	CpuHdmiScaler scaler;
	struct Size { unsigned w, h; };
	for (const Size size : {Size{288, 224}, Size{799, 600}, Size{800, 600}, Size{13, 9}, Size{1, 1}}) {
		std::vector<std::uint32_t> src(800u * size.h, 0xDEADBEEFu);
		std::vector<std::uint16_t> packed(800u * size.h, 0xFFFFu);
		for (unsigned y = 0; y < size.h; ++y)
			for (unsigned x = 0; x < size.w; ++x) {
				src[y * 800u + x] = y << 12 | x;
				packed[y * 800u + x] = static_cast<std::uint16_t>((x ^ (y << 4)) & 1u ? 0xF800u : 0x001Fu);
			}
		for (CpuHdmiRotation rotation : {CpuHdmiRotation::clockwise, CpuHdmiRotation::anticlockwise,
				CpuHdmiRotation::upside_down}) {
			std::vector<std::uint32_t> turned, turned565;
			scaler.RotateFrame(src.data(), 800u, size.w, size.h, CpuHdmiCaptureFormat::bgrx8888, nullptr,
				rotation, &turned);
			scaler.RotateFrame(reinterpret_cast<const std::uint32_t*>(packed.data()), 400u, size.w, size.h,
				CpuHdmiCaptureFormat::rgb565, nullptr, rotation, &turned565);
			assert(turned.size() == std::size_t(size.w) * size.h && turned565.size() == turned.size());
			for (unsigned y = 0; y < size.h; ++y)
				for (unsigned x = 0; x < size.w; ++x) {
					// Upstream's screen_rotate: clockwise puts the first line down the right.
					const std::size_t at = rotation == CpuHdmiRotation::clockwise ? x * size.h + (size.h - 1u - y)
						: rotation == CpuHdmiRotation::anticlockwise ? (size.w - 1u - x) * size.h + y
						: (size.h - 1u - y) * size.w + (size.w - 1u - x);
					assert(turned[at] == (y << 12 | x));
					assert(turned565[at] == ((x ^ (y << 4)) & 1u ? 0xFF0000u : 0x0000FFu));
				}
		}
	}
	// A capture 800 wide is 800 lines once turned, shown to the last.
	std::vector<std::uint32_t> tall(600u * 800u);
	for (unsigned y = 0; y < 800; ++y) std::fill_n(tall.begin() + y * 600u, 600u, y);
	std::vector<std::uint32_t> out(kScanoutSlotWords);
	scaler.ScaleFrame(tall.data(), 600u, 600u, 800u, CpuHdmiScaleMode::nearest, out.data(), 1280u);
	assert(out[640] == 0xFF000000u && (out[719u * 1280u + 640u] & 0xFFFFFFu) >= 798u);
}

void TestWorkerTurnsThePicture()
{
	for (CpuHdmiDeliveryMode mode : {CpuHdmiDeliveryMode::frame, CpuHdmiDeliveryMode::stripe, CpuHdmiDeliveryMode::beam}) {
		FakeCaptureRig rig;
		rig.support_crop = true;
		rig.picture_width.store(540);
		if (mode == CpuHdmiDeliveryMode::beam) rig.SetRasterBeacon(1, 730);
		CpuHdmiWorker worker;
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = mode;
		req.stripes = 8;
		req.scale = CpuHdmiScaleMode::nearest;
		req.crt = CpuHdmiCrtMode::none;
		req.realtime = false;
		req.poll_us = 25;
		CpuHdmiStatus status;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)), &status).ok());
		std::uint32_t sequence = 0;
		// The capture's top quarter is red, its right quarter green below that.
		auto show = [&] {
			++sequence;
			const unsigned slot = sequence % 3u;
			auto* base = rig.capture_mem.data() + slot * kCaptureSlotWords;
			rig.MutateTrailerSequence(slot, 0);
			for (unsigned y = 0; y < 224; ++y)
				for (unsigned x = 0; x < 288; ++x)
					base[y * 800u + x] = y < 56 ? 0xFF0000u : x >= 216 ? 0x00FF00u : 0x0000FFu;
			// A frame still being captured is not shown turned.
			rig.SetCaptureProgress(slot, sequence, true, 288, 224, 200);
			std::this_thread::sleep_for(std::chrono::milliseconds(5));
			if (rig.rotation.load() != CpuHdmiRotation::none && sequence > 4)
				assert(worker.Status().last_source_sequence < sequence);
			rig.SetCaptureProgress(slot, sequence, true, 288, 224, 224);
			rig.CommitCapture(slot, sequence, 288, 224);
			for (int i = 0; i < 1000 && worker.Status().last_source_sequence < sequence; ++i)
				std::this_thread::sleep_for(std::chrono::milliseconds(1));
			assert(worker.Status().last_source_sequence == sequence);
			assert(worker.Status().source_width == 288 && worker.Status().source_height == 224);
		};
		struct Look { CpuHdmiRotation rotation; std::uint32_t top, left, right, bottom; };
		const std::uint32_t red = 0xFFFF0000u, green = 0xFF00FF00u, blue = 0xFF0000FFu;
		const Look looks[] = {{CpuHdmiRotation::none, red, blue, green, blue},
			{CpuHdmiRotation::clockwise, blue, blue, red, green},
			{CpuHdmiRotation::anticlockwise, green, red, blue, blue},
			{CpuHdmiRotation::upside_down, blue, green, blue, red}};
		for (const Look& look : looks) {
			rig.rotation.store(look.rotation);
			std::this_thread::sleep_for(std::chrono::milliseconds(120));
			// The shape is read as a frame is taken, so the second is turned.
			show();
			show();
			assert(rig.last_presented_crop.load());
			const std::uint32_t* out = rig.scanout_mem.data() + (rig.back_slot.load() ^ 1u) * kScanoutSlotWords;
			// 540 wide in the 960 columns: 210 to 749.
			assert(out[10u * 960u + 480u] == look.top && out[710u * 960u + 480u] == look.bottom);
			assert(out[360u * 960u + 215u] == look.left && out[360u * 960u + 745u] == look.right);
			assert(out[360u * 960u + 205u] == 0xFF000000u && out[360u * 960u + 755u] == 0xFF000000u);
		}
		assert(worker.Stop().state == "stopped");
	}
}

void TestNdsPanels()
{
	using mister::CpuHdmiNdsLayout;
	CpuHdmiWorker worker;
	for (auto layout : {CpuHdmiNdsLayout::stacked, CpuHdmiNdsLayout::side_by_side}) {
		const bool stacked = layout == CpuHdmiNdsLayout::stacked;
		FakeCaptureRig rig;
		rig.support_crop = true;
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = CpuHdmiDeliveryMode::beam;
		req.scale = CpuHdmiScaleMode::bilinear;
		req.crt = CpuHdmiCrtMode::crt_full;
		req.realtime = false;
		CpuHdmiStatus status;
		assert(worker.Start(req, std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)),
			&status, false, layout).ok());
		assert(status.mode == CpuHdmiDeliveryMode::frame && status.scale == CpuHdmiScaleMode::nearest);
		assert(status.crt == CpuHdmiCrtMode::none);
		const auto picture = worker.Picture();
		assert(picture.x == (stacked ? 400 : 160) && picture.y == (stacked ? 0 : 180));
		assert(picture.w == (stacked ? 480 : 960) && picture.h == (stacked ? 720 : 360));

		// In-progress lines, another format and a malformed FV56 frame are
		// all ineligible, even if newer than the committed pair of LCDs.
		rig.SetFormatTrailer(0, 1, kCaptureMagicRgb565);
		rig.SetCaptureProgress(0, 1, true, 512, 192, 160);
		rig.CommitCapture(1, 2, 512, 192, kCaptureMagic);
		rig.CommitCapture(2, 3, 512, 191, kCaptureMagicRgb565);
		std::future<mister::CapturedFrame> raw, automatic;
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::raw, &raw).ok());
		assert(worker.QueueFrameCapture(mister::FrameCaptureSource::auto_select, &automatic).ok());
		assert(raw.wait_for(std::chrono::milliseconds(10)) == std::future_status::timeout);
		assert(rig.present_calls == 0);

		// Differentiate left from right and odd from even pixels. Poison
		// the unused pitch so a tightly packed source cannot pass.
		auto pixel = [](unsigned x, unsigned y) {
			return ((x * 37 + y * 289 + 1) & 0x7fffu) | ((x >> 8) << 15);
		};
		for (unsigned y = 0; y < 192; ++y) {
			auto* row = rig.capture_mem.data() + y * CpuHdmiScaler::kCaptureRgb565StrideWords;
			std::fill_n(row, CpuHdmiScaler::kCaptureRgb565StrideWords, 0xdeadbeefu);
			for (unsigned x = 0; x < 512; x += 2)
				row[x / 2] = pixel(x, y) | (pixel(x + 1, y) << 16);
		}
		rig.CommitCapture(0, 1, 512, 192, kCaptureMagicRgb565);
		auto front = [&](unsigned count) {
			for (unsigned i = 0; i < 1000 && rig.present_calls < count; ++i)
				std::this_thread::sleep_for(std::chrono::milliseconds(1));
			assert(rig.present_calls == count);
			return rig.scanout_mem.data() + (rig.back_slot.load() ^ 1u) * kScanoutSlotWords;
		};
		const auto* packed = front(1);
		assert(rig.last_presented_crop);
		assert(raw.wait_for(std::chrono::seconds(1)) == std::future_status::ready);
		assert(automatic.wait_for(std::chrono::seconds(1)) == std::future_status::ready);
		const auto original = raw.get(), shown = automatic.get();
		assert(original.error.ok() && original.width == 512 && original.height == 192);
		assert(original.capture_format == "fv56" && original.sequence == 1);
		assert(shown.error.ok() && shown.width == (stacked ? 256u : 512u));
		assert(shown.height == (stacked ? 384u : 192u) && shown.stride == shown.width * 3);
		for (unsigned y = 0; y < 192; ++y) for (unsigned panel = 0; panel < 2; ++panel) {
			const auto offset = (2 * y + panel) * 768;
			assert(original.rgb24.compare(offset, 768, shown.rgb24,
				stacked ? (192 * panel + y) * 768 : offset, 768) == 0);
		}

		// An overlay over a stopped capture must switch to full scanout
		// without moving the picture. Pixel 0 is in the left pillarbox.
		worker.SetOverlayVisible(true);
		int fd;
		assert(worker.DupOverlayFd(&fd).ok());
		std::uint8_t slot;
		assert(worker.OverlayBackSlot(&slot).ok());
		void* map = mmap(nullptr, CpuHdmiScaler::kOverlaySlotBytes, PROT_READ | PROT_WRITE,
			MAP_SHARED, fd, slot * CpuHdmiScaler::kOverlaySlotBytes);
		close(fd);
		assert(map != MAP_FAILED);
		static_cast<std::uint32_t*>(map)[0] = 0xffc0ffee;
		assert(munmap(map, CpuHdmiScaler::kOverlaySlotBytes) == 0);
		MenuDisplayInfo info;
		assert(worker.PublishOverlaySlot(slot, &info).ok());
		const auto* full = front(2);
		assert(!rig.last_presented_crop && full[0] == 0xffc0ffee);
		using mister::native::De25NdsTouchPixel;
		unsigned px, py;
		assert(!De25NdsTouchPixel({160, 0, 960, 720}, 720, 440, &px, &py));
		assert(!De25NdsTouchPixel(picture, 720, 440, nullptr, &py));
		assert(!De25NdsTouchPixel(picture, 720, 440, &px, nullptr));
		assert(!De25NdsTouchPixel(picture, -1, 440, &px, &py));
		for (int y = 0; y < 720; ++y) for (int x = 0; x < 1280; ++x) {
			const int dx = x - picture.x, dy = y - picture.y;
			const bool touched = De25NdsTouchPixel(picture, x, y, &px, &py);
			unsigned expected = 0xff000000u;
			if (dx >= 0 && dx < picture.w && dy >= 0 && dy < picture.h) {
				const unsigned panel = stacked ? dy / 360 : dx / 480;
				const unsigned sx = (dx % 480) * 8 / 15, sy = (dy % 360) * 8 / 15;
				assert(touched == (panel == 1));
				if (touched) assert(px == sx && py == sy);
				const unsigned p = pixel(sx + panel * 256, sy);
				const unsigned r = p >> 11, g = (p >> 5) & 63, b = p & 31;
				expected |= ((r * 8 + r / 4) << 16) | ((g * 4 + g / 16) << 8) | (b * 8 + b / 4);
			} else {
				assert(!touched);
			}
			if (x >= 160 && x < 1120) assert(packed[y * 960 + x - 160] == expected);
			if (x || y) assert(full[y * 1280 + x] == expected);
		}
		// Custom bottom-LCD hitbox helper (used by fes.appcore.v1 custom presenters).
		assert(mister::native::De25NdsTouchPixelInBottomRect({864, 216, 384, 288}, 864 + 192, 216 + 144, &px, &py));
		assert(px == 128 && py == 96);
		assert(!mister::native::De25NdsTouchPixelInBottomRect({864, 216, 384, 288}, 863, 216, &px, &py));
		assert(!mister::native::De25NdsTouchPixelInBottomRect({0, 0, 0, 0}, 10, 10, &px, &py));
		assert(worker.Stop().state == "stopped");
	}
}

void TestAppCoreLinuxSlotMappingAndPolicy()
{
	using mister::CoreCpuDeclaration;
	using mister::CoreCpuSlot;
	using mister::CoreDescriptor;
	using mister::CpuHdmiSlotPolicy;
	using mister::LinuxCpuSlotEntry;
	using mister::MapLinuxAppCoreSlots;
	using mister::ResolveLinuxCpuHdmiSlotPolicy;
	using mister::ResolvedLinuxCpuSlots;

	// DE25-Nano Agilex 5 topology: CPU 0 (A55 os), CPU 1 (A55 eff0), CPU 2 (A76 perf0), CPU 3 (A76 perf1).
	const ResolvedLinuxCpuSlots de25 = MapLinuxAppCoreSlots({
		{0, false, true},
		{1, false, true},
		{2, true, false},
		{3, true, false},
	});
	assert(de25.perf1_cpu == 3 && de25.perf0_cpu == 2 && de25.eff0_cpu == 1);

	// Generic 4-core host without MIDR A76/A55 identification.
	const ResolvedLinuxCpuSlots x86_4 = MapLinuxAppCoreSlots({
		{0, false, false},
		{1, false, false},
		{2, false, false},
		{3, false, false},
	});
	assert(x86_4.perf1_cpu == 3 && x86_4.perf0_cpu == 2 && x86_4.eff0_cpu == 1);

	const ResolvedLinuxCpuSlots x86_2 = MapLinuxAppCoreSlots({{0, false, false}, {1, false, false}});
	assert(x86_2.perf1_cpu == 1 && x86_2.perf0_cpu == -1 && x86_2.eff0_cpu == -1);

	const ResolvedLinuxCpuSlots x86_1 = MapLinuxAppCoreSlots({{0, false, false}});
	assert(x86_1.perf1_cpu == 0 && x86_1.perf0_cpu == -1 && x86_1.eff0_cpu == -1);

	// Default descriptor allocates dual HDMI (perf1 primary, perf0 helper).
	CoreDescriptor def_desc;
	const CpuHdmiSlotPolicy def_pol = ResolveLinuxCpuHdmiSlotPolicy(def_desc, de25);
	assert(def_pol.enabled && def_pol.primary_cpu == 3 && def_pol.allow_helper && def_pol.helper_cpu == 2);

	// Single-HDMI override (perf0 = off) suppresses helper even on dual-A76.
	CoreDescriptor single_desc;
	single_desc.format = 6;
	single_desc.has_cpu = true;
	single_desc.cpu.abi = "fes.appcore.v1";
	single_desc.cpu.has_slots = true;
	single_desc.cpu.slots.has_perf1 = true;
	single_desc.cpu.slots.perf1 = {"exclusive", "fes.routine.hdmi_scanout", {}, 0, ""};
	single_desc.cpu.slots.has_perf0 = true;
	single_desc.cpu.slots.perf0 = {"off", "", {}, 0, ""};
	const CpuHdmiSlotPolicy single_pol = ResolveLinuxCpuHdmiSlotPolicy(single_desc, de25);
	assert(single_pol.enabled && single_pol.primary_cpu == 3 && !single_pol.allow_helper && single_pol.helper_cpu == -1);

	// Relocated HDMI scanout onto eff0.
	CoreDescriptor eff0_desc;
	eff0_desc.format = 6;
	eff0_desc.has_cpu = true;
	eff0_desc.cpu.abi = "fes.appcore.v1";
	eff0_desc.cpu.has_slots = true;
	eff0_desc.cpu.slots.has_perf1 = true;
	eff0_desc.cpu.slots.perf1 = {"off", "", {}, 0, ""};
	eff0_desc.cpu.slots.has_perf0 = true;
	eff0_desc.cpu.slots.perf0 = {"off", "", {}, 0, ""};
	eff0_desc.cpu.slots.has_eff0 = true;
	eff0_desc.cpu.slots.eff0 = {"exclusive", "fes.routine.hdmi_scanout", {}, 0, ""};
	const CpuHdmiSlotPolicy eff0_pol = ResolveLinuxCpuHdmiSlotPolicy(eff0_desc, de25);
	assert(eff0_pol.enabled && eff0_pol.primary_cpu == 1 && !eff0_pol.allow_helper && eff0_pol.helper_cpu == -1);

	// All-off override disables CPU-HDMI.
	CoreDescriptor off_desc;
	off_desc.format = 6;
	off_desc.has_cpu = true;
	off_desc.cpu.abi = "fes.appcore.v1";
	off_desc.cpu.has_slots = true;
	off_desc.cpu.slots.has_perf1 = true;
	off_desc.cpu.slots.perf1 = {"off", "", {}, 0, ""};
	off_desc.cpu.slots.has_perf0 = true;
	off_desc.cpu.slots.perf0 = {"off", "", {}, 0, ""};
	off_desc.cpu.slots.has_eff0 = true;
	off_desc.cpu.slots.eff0 = {"off", "", {}, 0, ""};
	const CpuHdmiSlotPolicy off_pol = ResolveLinuxCpuHdmiSlotPolicy(off_desc, de25);
	assert(!off_pol.enabled && !off_pol.allow_helper && off_pol.primary_cpu == -1 && off_pol.helper_cpu == -1);
}

void TestWorkerRespectsCpuHdmiSlotPolicy()
{
	mister::CpuHdmiSlotPolicy disabled;
	disabled.enabled = false;
	disabled.allow_helper = false;
	disabled.primary_cpu = -1;
	disabled.helper_cpu = -1;

	FakeCaptureRig rig;
	auto fake = std::make_unique<FakeCpuHdmiBackend>(rig);
	CpuHdmiWorker worker;
	CpuHdmiRequest req;
	req.action = CpuHdmiAction::start;
	req.mode = CpuHdmiDeliveryMode::frame;
	req.scale = CpuHdmiScaleMode::nearest;
	req.crt = CpuHdmiCrtMode::none;
	CpuHdmiStatus st;
	const Error err = worker.Start(req, std::move(fake), &st, false, mister::CpuHdmiNdsLayout::none, &disabled);
	assert(!err.ok() && err.code == ErrorCode::unsupported_interface);
	assert(!worker.Running());

	// Single-HDMI policy with CRTFull must start cleanly with allow_helper=false and match reference output.
	mister::CpuHdmiSlotPolicy single;
	single.enabled = true;
	single.primary_cpu = -1;
	single.allow_helper = false;
	single.helper_cpu = -1;

	FakeCaptureRig rig2;
	auto fake2 = std::make_unique<FakeCpuHdmiBackend>(rig2);

	CpuHdmiRequest req2;
	req2.action = CpuHdmiAction::start;
	req2.mode = CpuHdmiDeliveryMode::frame;
	req2.scale = CpuHdmiScaleMode::bilinear;
	req2.crt = CpuHdmiCrtMode::crt_full;
	req2.stripes = 4;
	req2.cpu = -1;
	req2.realtime = false;
	req2.poll_us = 100;
	const Error err2 = worker.Start(req2, std::move(fake2), &st, false, mister::CpuHdmiNdsLayout::none, &single);
	assert(err2.ok());
	rig2.PublishCapture(0, 1, 320, 240, 0x102030u);
	const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(2);
	while (worker.Status().frames_presented == 0 && std::chrono::steady_clock::now() < deadline) {
		std::this_thread::sleep_for(std::chrono::milliseconds(2));
	}
	assert(worker.Status().frames_presented >= 1u);
	assert(worker.Stop().state == "stopped");
}

void TestLinuxAppCoreSlotSessionPipelineAndInputChords()
{
	mister::CoreDescriptor desc;
	desc.format = 6;
	desc.has_cpu = true;
	desc.cpu.abi = "fes.appcore.v1";
	desc.cpu.has_slots = true;
	desc.cpu.slots.has_eff0 = true;
	desc.cpu.slots.eff0 = {"pipeline", "", {"fes.routine.usb_input", "fes.routine.audio_fifo"}, 100, ""};

	mister::LinuxAppCoreSlotSession session;
	session.Start(desc, mister::ResolvedLinuxCpuSlots{-1, -1, -1});
	session.ArmInputChords(true);
	session.PushUsbGamepad(0, 0x15u);
	session.PushUsbKeyboard({0x00, 0x00, 0x04, 0, 0, 0, 0, 0});

	auto wait_for = [&](auto pred) {
		const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(2);
		while (std::chrono::steady_clock::now() < deadline) {
			if (pred()) return true;
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		}
		return pred();
	};
	assert(wait_for([&] {
		const auto snap = session.ReadInputSnapshot();
		return snap.pad_count == 1u && snap.pad_buttons[0] == 0x15u && snap.kbd_hid[2] == 0x04u && snap.armed;
	}));

	session.PushUsbKeyboard({0x00, 0x00, 0x45, 0, 0, 0, 0, 0}); // F12
	assert(wait_for([&] {
		const auto snap = session.ReadInputSnapshot();
		return !snap.armed && (snap.chord_flags & mister::LinuxAppCoreSlotSession::kChordOverlay) != 0;
	}));

	session.ArmInputChords(true);
	session.PushUsbKeyboard({0x05, 0x00, 0x29, 0, 0, 0, 0, 0}); // Ctrl+Alt+Esc
	assert(wait_for([&] {
		const auto snap = session.ReadInputSnapshot();
		return !snap.armed && (snap.chord_flags & mister::LinuxAppCoreSlotSession::kChordReturn) != 0;
	}));

	const auto tel = session.Telemetry();
	assert(tel.size() == 1u && tel[0].slot_name == "eff0" && tel[0].steps >= 1u);
	session.Stop();
	assert(session.Telemetry().empty());

	// Without an active usb_input consumer, enqueues must be no-ops (no unbounded queue growth).
	session.PushUsbGamepad(0, 0x33u);
	session.PushUsbKeyboard({0x00, 0x00, 0x05, 0, 0, 0, 0, 0});
	mister::CoreDescriptor no_usb;
	no_usb.format = 6;
	no_usb.has_cpu = true;
	no_usb.cpu.abi = "fes.appcore.v1";
	no_usb.cpu.has_slots = true;
	no_usb.cpu.slots.has_eff0 = true;
	no_usb.cpu.slots.eff0 = {"pipeline", "", {"fes.routine.audio_fifo"}, 100, ""};
	session.Start(no_usb, mister::ResolvedLinuxCpuSlots{-1, -1, -1});
	session.PushUsbGamepad(0, 0x77u);
	session.PushUsbKeyboard({0x05, 0x00, 0x29, 0, 0, 0, 0, 0});
	std::this_thread::sleep_for(std::chrono::milliseconds(10));
	const auto no_usb_snap = session.ReadInputSnapshot();
	assert(no_usb_snap.armed && no_usb_snap.pad_count == 0u && no_usb_snap.chord_flags == 0u);
	session.Stop();
}

void TestLinuxCustomPresenterOverlayAndRawIsolation()
{
#if defined(__linux__)
	FakeCaptureRig rig;
	rig.support_crop = true;
	mister::LinuxAppCoreSlotSession session;
	auto* host = session.StartCustomPresenterForTest(
		std::unique_ptr<CpuHdmiBackend>(new FakeCpuHdmiBackend(rig)),
		mister::linux_os::AppCoreHostTestCase::presenter_overlay_crop_reject);
	assert(host != nullptr);
	assert(host->WaitReady(1000));

	// Install an OverlayView via DupOverlayFd / OverlayBackSlot / PublishOverlaySlot.
	int ov_fd = -1;
	assert(session.DupOverlayFd(&ov_fd).ok() && ov_fd >= 0);
	void* ov_map = mmap(nullptr, CpuHdmiScaler::kOverlayViewBytes, PROT_READ | PROT_WRITE, MAP_SHARED, ov_fd, 0);
	close(ov_fd);
	assert(ov_map != MAP_FAILED);
	std::uint8_t ov_slot = 0;
	assert(session.OverlayBackSlot(&ov_slot).ok());
	auto* ov_px = reinterpret_cast<std::uint32_t*>(
		static_cast<std::uint8_t*>(ov_map) + static_cast<std::size_t>(ov_slot) * CpuHdmiScaler::kOverlaySlotBytes);
	std::memset(ov_px, 0, CpuHdmiScaler::kOutWidth * CpuHdmiScaler::kOutHeight * 4u);
	ov_px[0] = 0xFF0000FFu; // opaque blue at (0,0)
	ov_px[CpuHdmiScaler::kOutWidth + 165u] = 0x80FF0000u; // 50% red at (165,1)
	mister::MenuDisplayInfo info;
	assert(session.PublishOverlaySlot(ov_slot, &info).ok());
	(void)munmap(ov_map, CpuHdmiScaler::kOverlayViewBytes);

	// Activating overlay sets crop_960_allowed=0 and overlay_focused=1 in child's RO viewport_hint.
	session.SetOverlayVisible(true);

	const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(1500);
	while (std::chrono::steady_clock::now() < deadline && host->control()->present_calls.load() < 1u) {
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	}
	assert(host->control()->test_out0.load() == 0u);          // crop_960_allowed == 0
	assert(host->control()->test_rc0.load() == -EINVAL);      // crop_960=1 rejected
	assert(host->control()->test_rc1.load() == 0);            // crop_960=0 accepted

	std::future<mister::CapturedFrame> raw_fut, disp_fut;
	assert(session.QueueFrameCapture(mister::FrameCaptureSource::raw, &raw_fut).ok());
	assert(session.QueueFrameCapture(mister::FrameCaptureSource::display, &disp_fut).ok());
	const auto raw = raw_fut.get();
	const auto disp = disp_fut.get();
	assert(raw.error.ok() && disp.error.ok());
	const std::size_t off165 = (CpuHdmiScaler::kOutWidth + 165u) * 3u;
	const std::uint32_t want = ReferenceCompositePixel(0x00102030u, 0x80FF0000u);
	// raw must contain pure uncomposited guest color (0x10, 0x20, 0x30).
	assert(static_cast<std::uint8_t>(raw.rgb24[0]) == 0x10 &&
		static_cast<std::uint8_t>(raw.rgb24[1]) == 0x20 &&
		static_cast<std::uint8_t>(raw.rgb24[2]) == 0x30);
	assert(static_cast<std::uint8_t>(raw.rgb24[off165 + 0]) == 0x10 &&
		static_cast<std::uint8_t>(raw.rgb24[off165 + 1]) == 0x20 &&
		static_cast<std::uint8_t>(raw.rgb24[off165 + 2]) == 0x30);
	// display must contain the composited overlay pixels.
	assert(static_cast<std::uint8_t>(disp.rgb24[0]) == 0x00 &&
		static_cast<std::uint8_t>(disp.rgb24[1]) == 0x00 &&
		static_cast<std::uint8_t>(disp.rgb24[2]) == 0xFF);
	assert(static_cast<std::uint8_t>(disp.rgb24[off165 + 0]) == static_cast<std::uint8_t>((want >> 16) & 0xFFu) &&
		static_cast<std::uint8_t>(disp.rgb24[off165 + 1]) == static_cast<std::uint8_t>((want >> 8) & 0xFFu) &&
		static_cast<std::uint8_t>(disp.rgb24[off165 + 2]) == static_cast<std::uint8_t>(want & 0xFFu));

	session.Stop();
#endif
}

void TestLinuxPresenterCaptureViewROAndMediaService()
{
#if defined(__linux__)
	// Create a memfd laid out with non-zero page-aligned offset (matching DE25 kCaptureWindowOffset).
	const std::uint64_t kOff = 0x00A00000u;
	const std::uint64_t kView = mister::linux_os::kAppCoreCaptureViewBytes;
	const int cap_fd = mister::linux_os::CreateAppCoreMemfd("fes-test-cap", static_cast<std::size_t>(kOff + kView));
	assert(cap_fd >= 0);
	const std::uint32_t kCapMagic = 0x31435646u;
	const std::uint32_t kBeaconVal = 0x12340077u;
	assert(pwrite(cap_fd, &kCapMagic, sizeof(kCapMagic), static_cast<off_t>(kOff)) == sizeof(kCapMagic));
	const std::size_t kBeaconOff = mister::linux_os::kAppCoreCaptureSlotBytes - 64u + 8u * 4u;
	assert(pwrite(cap_fd, &kBeaconVal, sizeof(kBeaconVal), static_cast<off_t>(kOff + kBeaconOff)) == sizeof(kBeaconVal));

	char mroot_tmpl[] = "/tmp/fes-appcore-prebind-XXXXXX";
	assert(mkdtemp(mroot_tmpl) != nullptr);
	const std::string mroot(mroot_tmpl);
	const std::string mbase = mroot + "/base.bin";
	const std::vector<unsigned char> mzeros(4096u, 0u);
	{
		const int tmp_fd = open(mbase.c_str(), O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC, 0444);
		assert(tmp_fd >= 0);
		assert(write(tmp_fd, mzeros.data(), mzeros.size()) == static_cast<ssize_t>(mzeros.size()));
		close(tmp_fd);
	}
	mister::native::Sha256 mh;
	mh.Update(mzeros.data(), mzeros.size());
	const std::string msha = mister::native::Sha256Hex(mh.Final());
	mister::CoreDescriptor mdesc;
	mdesc.format = 6;
	mdesc.core.id = "fes.test-prebind-host";
	mister::LinuxAppCoreSlotSession::PreparedMediaUnit mpm;
	assert(mister::LinuxAppCoreSlotSession::PrepareLibraryMediaUnit(
		mdesc, 0u, mbase, 4096u, mroot, {"prebind-game", msha, 0, false}, &mpm).ok());
	std::vector<mister::LinuxAppCoreSlotSession::PreparedMediaUnit> initial_media;
	initial_media.push_back(std::move(mpm));

	FakeCaptureRig rig;
	auto backend = std::unique_ptr<FakeCpuHdmiBackend>(new FakeCpuHdmiBackend(rig));
	backend->EnableCaptureMemfd(cap_fd, kOff, kView);

	mister::LinuxAppCoreSlotSession session;
	// Unit 0 is bound BEFORE StartCustomPresenterForTest spawns the child or starts RunMediaLoop.
	auto* host = session.StartCustomPresenterForTest(
		std::move(backend),
		mister::linux_os::AppCoreHostTestCase::presenter_capture_ro_and_media,
		std::move(initial_media));
	assert(host != nullptr);
	assert(host->WaitReady(2000));
	assert(host->WaitFaulted(2000));
	assert(host->control()->test_out0.load() == kCapMagic);
	assert(host->control()->test_out1.load() == kBeaconVal);
	assert(host->control()->test_rc0.load() == 0);
	session.Stop();
	close(cap_fd);
	const std::string rm_cmd = "rm -rf " + mroot;
	assert(std::system(rm_cmd.c_str()) == 0);
#endif
}

void TestMediaRingBackpressureAndDurableLibraryRecords()
{
#if defined(__linux__)
	char root_tmpl[] = "/tmp/fes-appcore-mdata-XXXXXX";
	assert(mkdtemp(root_tmpl) != nullptr);
	const std::string data_root(root_tmpl);
	const std::string base_path = data_root + "/base.bin";
	constexpr std::uint32_t kSize = 4096u;
	std::vector<unsigned char> base_bytes(kSize, 0xA5u);
	{
		const int bfd = open(base_path.c_str(), O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC, 0444);
		assert(bfd >= 0);
		assert(write(bfd, base_bytes.data(), base_bytes.size()) == static_cast<ssize_t>(base_bytes.size()));
		close(bfd);
	}
	mister::native::Sha256 h;
	h.Update(base_bytes.data(), base_bytes.size());
	const std::string base_sha = mister::native::Sha256Hex(h.Final());

	mister::CoreDescriptor desc;
	desc.format = 6;
	desc.core.id = "fes.test-appcore";
	mister::MediaDataBinding binding{"test-game", base_sha, 0, false};

	// 1) Durable record write + Stop() + FlushMediaUnits() persists to MediaDataFile
	//    without ever mutating the immutable 0444 base file.
	mister::LinuxAppCoreSlotSession session1;
	assert(session1.InitMediaArenaForTest(65536u));
	mister::LinuxAppCoreSlotSession::PreparedMediaUnit pm1;
	const mister::Error perr1 = mister::LinuxAppCoreSlotSession::PrepareLibraryMediaUnit(
		desc, 0u, base_path, kSize, data_root, binding, &pm1);
	assert(perr1.ok());
	assert(session1.InstallPreparedMediaUnit(std::move(pm1)).ok());

	auto* arena1 = session1.SharedArenaForTest();
	assert(arena1 != nullptr);
	auto* ring1 = reinterpret_cast<mister::linux_os::AppCoreMediaRing*>(arena1);
	static const char kSaved[] = "DURABLE-SAVE-OK!";
	std::memcpy(arena1 + sizeof(mister::linux_os::AppCoreMediaRing), kSaved, 16);
	ring1->reqs[0] = mister::linux_os::AppCoreMediaReq{0u, 2u /*WRITE*/, 16u, 16u, static_cast<std::uint32_t>(sizeof(mister::linux_os::AppCoreMediaRing)), 701u};
	ring1->req_head.store(1, std::memory_order_release);
	assert(session1.ServiceMediaRingOnce() == 1);
	assert(ring1->resp_head.load() == 1);
	assert(ring1->resps[0].tag == 701u && ring1->resps[0].status == 0 && ring1->resps[0].bytes_transferred == 16u);
	// Stop() must keep dirty durable units until FlushMediaUnits() runs.
	session1.Stop();
	assert(session1.FlushMediaUnits().ok());
	session1.CloseAllMediaUnits();

	// Verify immutable base file is completely unchanged.
	std::vector<unsigned char> check_base(kSize, 0);
	{
		const int cfd = open(base_path.c_str(), O_RDONLY | O_CLOEXEC);
		assert(cfd >= 0);
		assert(read(cfd, check_base.data(), check_base.size()) == static_cast<ssize_t>(check_base.size()));
		close(cfd);
	}
	assert(check_base == base_bytes);

	// 2) Fresh session restores persisted MediaDataFile bytes AND verifies response-ring backpressure.
	mister::LinuxAppCoreSlotSession session2;
	assert(session2.InitMediaArenaForTest(65536u));
	mister::LinuxAppCoreSlotSession::PreparedMediaUnit pm2;
	assert(mister::LinuxAppCoreSlotSession::PrepareLibraryMediaUnit(
		desc, 0u, base_path, kSize, data_root, binding, &pm2).ok());
	assert(session2.InstallPreparedMediaUnit(std::move(pm2)).ok());

	auto* arena2 = session2.SharedArenaForTest();
	auto* ring2 = reinterpret_cast<mister::linux_os::AppCoreMediaRing*>(arena2);
	// Fill response ring (16 unconsumed entries).
	ring2->resp_head.store(16, std::memory_order_release);
	ring2->resp_tail.store(0, std::memory_order_release);
	std::memset(arena2 + sizeof(mister::linux_os::AppCoreMediaRing), 0, 16);
	ring2->reqs[0] = mister::linux_os::AppCoreMediaReq{0u, 1u /*READ*/, 16u, 16u, static_cast<std::uint32_t>(sizeof(mister::linux_os::AppCoreMediaRing)), 999u};
	ring2->req_head.store(1, std::memory_order_release);
	// Must apply backpressure: consume 0 requests while response ring is full.
	assert(session2.ServiceMediaRingOnce() == 0);
	assert(ring2->req_tail.load() == 0);
	assert(ring2->resp_head.load() == 16);
	// Free 1 response slot; request must now execute and return persisted bytes.
	ring2->resp_tail.store(1, std::memory_order_release);
	assert(session2.ServiceMediaRingOnce() == 1);
	assert(ring2->req_tail.load() == 1);
	assert(ring2->resp_head.load() == 17);
	const auto& r = ring2->resps[16u & 15u];
	assert(r.tag == 999u && r.status == 0 && r.bytes_transferred == 16u);
	assert(std::memcmp(arena2 + sizeof(mister::linux_os::AppCoreMediaRing), kSaved, 16) == 0);
	session2.Stop();

	// 3) Read-only snapshot unit survives unlinking base file and rejects WRITE with -EROFS.
	mister::LinuxAppCoreSlotSession session3;
	assert(session3.InitMediaArenaForTest(65536u));
	mister::LinuxAppCoreSlotSession::PreparedMediaUnit ro;
	assert(mister::LinuxAppCoreSlotSession::PrepareReadOnlyMediaUnit(0u, base_path, kSize, base_sha, &ro).ok());
	assert(unlink(base_path.c_str()) == 0);
	assert(session3.InstallPreparedMediaUnit(std::move(ro)).ok());
	auto* arena3 = session3.SharedArenaForTest();
	auto* ring3 = reinterpret_cast<mister::linux_os::AppCoreMediaRing*>(arena3);
	ring3->reqs[0] = mister::linux_os::AppCoreMediaReq{0u, 1u /*READ*/, 0u, 4u, static_cast<std::uint32_t>(sizeof(mister::linux_os::AppCoreMediaRing)), 801u};
	ring3->reqs[1] = mister::linux_os::AppCoreMediaReq{0u, 2u /*WRITE*/, 0u, 4u, static_cast<std::uint32_t>(sizeof(mister::linux_os::AppCoreMediaRing)), 802u};
	ring3->req_head.store(2, std::memory_order_release);
	assert(session3.ServiceMediaRingOnce() == 2);
	assert(ring3->resps[0].tag == 801u && ring3->resps[0].status == 0 && ring3->resps[0].bytes_transferred == 4u);
	assert(arena3[sizeof(mister::linux_os::AppCoreMediaRing)] == 0xA5u);
	assert(ring3->resps[1].tag == 802u && ring3->resps[1].status == -EROFS);
	session3.Stop();

	// 4) Pre-start initial media binding is visible before Start() spawns workers.
	const std::string ro2_path = data_root + "/ro2.bin";
	{
		const int rfd = open(ro2_path.c_str(), O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC, 0444);
		assert(rfd >= 0);
		assert(write(rfd, base_bytes.data(), 64) == 64);
		close(rfd);
	}
	mister::LinuxAppCoreSlotSession::PreparedMediaUnit pre;
	assert(mister::LinuxAppCoreSlotSession::PrepareReadOnlyMediaUnit(0u, ro2_path, 64, "", &pre).ok());
	assert(unlink(ro2_path.c_str()) == 0);
	std::vector<mister::LinuxAppCoreSlotSession::PreparedMediaUnit> pre_list;
	pre_list.push_back(std::move(pre));
	mister::LinuxAppCoreSlotSession session4;
	mister::CoreDescriptor start_desc;
	start_desc.format = 6;
	start_desc.core.id = "fes.test-prebind";
	start_desc.target.platform = "de25_nano";
	session4.Start(start_desc, mister::DetectLinuxAppCoreSlots(), {}, nullptr, std::move(pre_list));
	session4.Stop();

	// Clean up temp MediaDataFile directory.
	const std::string cmd = "rm -rf " + data_root;
	assert(std::system(cmd.c_str()) == 0);
#endif
}

int main(int argc, char** argv)
{
	if (argc >= 2 && std::string(argv[1]) == "--appcore-host") {
		return mister::linux_os::RunAppCoreHostMain(argc, argv);
	}
	TestScalerModesAndResolutions();
	TestScaleBandBitExactWithScaleFrame();
	TestCrtScalarReferenceAndScaleBandBitExact();
	TestDualBandHelperBitExactAndLifecycle();
	TestWorkerLifecycleSkippingAndTelemetry();
	TestWorkerFollowsACaptureRestart();
	TestWorkerFailurePropagation();
	TestWorkerStripeModeWithHardwareProgress();
	TestWorkerBeamModeWithRasterBeaconAndPoll();
	TestWorkerBeamModeFallbackWithoutBeacon();
	TestWorkerBeamModeOutOfOrderSkipsHazardousStripe();
	TestBeamPrefetchHazardAndFrameValidDrops();
	TestLinuxBackendTogglesPresenterSuppression();
	TestOverlayAlphaCompositeBitExactAndDualBand();
	TestOverlayMemfdLifecycleAndDecoupledRefresh();
	TestOverlayLazyAllocationAndRestartIsolation();
	TestCompactCaptureFormatsIndex8AndRgb565BitExact();
	TestWorkerCompactIndex8FrameStripeAndBeam();
	TestPackedBgr888Capture();
	TestPictureShapes();
	TestWorkerFollowsThePictureShape();
	TestWorkerDirectFrames();
	TestRotatedFrames();
	TestWorkerTurnsThePicture();
	TestNdsPanels();
	TestActiveBoxCrop960BitExactAndWorkerTransitions();
	TestQueueFrameCaptureFormatsAndCoalescing();
	TestDisplayCaptureLeavesThePresenterAlone();
	TestAppCoreLinuxSlotMappingAndPolicy();
	TestWorkerRespectsCpuHdmiSlotPolicy();
	TestLinuxAppCoreSlotSessionPipelineAndInputChords();
	TestLinuxCustomPresenterOverlayAndRawIsolation();
	TestLinuxPresenterCaptureViewROAndMediaService();
	TestMediaRingBackpressureAndDurableLibraryRecords();
	std::puts("cpu_hdmi_test: passed");
	return 0;
}
