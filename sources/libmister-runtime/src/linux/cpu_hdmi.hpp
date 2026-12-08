// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"

#include <array>
#include <atomic>
#include <cstdint>
#include <memory>
#include <mutex>
#include <thread>

namespace mister {

struct CpuHdmiMapping {
	const volatile std::uint32_t* capture_slots[3] = {nullptr, nullptr, nullptr};
	const volatile std::uint32_t* capture_trailers[3] = {nullptr, nullptr, nullptr};
	std::uint32_t* scanout_slots[2] = {nullptr, nullptr};
};

class CpuHdmiBackend {
public:
	virtual ~CpuHdmiBackend() {}
	virtual Error Open(CpuHdmiMapping* mapping) = 0;
	virtual void Close() = 0;
	virtual Error BackSlot(std::uint8_t* slot) = 0;
	virtual Error Present(std::uint8_t slot, std::uint32_t poll_us, MenuDisplayInfo* info) = 0;
	virtual Error PollScanout(MenuDisplayInfo* info)
	{
		(void)info;
		return {};
	}
};

std::unique_ptr<CpuHdmiBackend> CreateLinuxCpuHdmiBackend(Hardware& hardware);

// L1-line-buffered nearest/bilinear scaler from pc386 FVC1 BGRX8888 capture
// slots (up to 800x600) into centered 960x720 inside a 1280x720 BGRA8888 slot
// with opaque alpha (0xFF), opaque-black sidebars, and optional CRT effects.
class CpuHdmiScaler {
public:
	static constexpr unsigned kMaxSourceWidth = 800;
	static constexpr unsigned kMaxSourceHeight = 600;
	static constexpr unsigned kCaptureStrideWords = 800;
	static constexpr unsigned kOutWidth = 1280;
	static constexpr unsigned kOutHeight = 720;
	static constexpr unsigned kOutStrideWords = 1280;
	static constexpr unsigned kPictureLeft = 160;
	static constexpr unsigned kPictureWidth = 960;
	static constexpr unsigned kPictureHeight = 720;
	static constexpr unsigned kBloomWidth = kPictureWidth / 4;
	static constexpr unsigned kBloomRingRows = 9;
	static constexpr unsigned kBloomRadiusY = 4;
	static constexpr std::uint32_t kOpaqueAlphaMask = 0xFF000000u;

	CpuHdmiScaler();

	void ScaleFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode,
		std::uint32_t* dst, unsigned dst_stride_words);
	void ScaleFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
		std::uint32_t* dst, unsigned dst_stride_words);
	void ScaleBand(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode,
		std::uint32_t* dst, unsigned dst_stride_words,
		unsigned oy_begin, unsigned oy_end);
	void ScaleBand(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
		std::uint32_t* dst, unsigned dst_stride_words,
		unsigned oy_begin, unsigned oy_end);
	static void SourceRowsForBand(unsigned src_h, CpuHdmiScaleMode mode,
		unsigned oy_begin, unsigned oy_end, unsigned* sy_begin, unsigned* sy_end);
	static void SourceRowsForBand(unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
		unsigned oy_begin, unsigned oy_end, unsigned* sy_begin, unsigned* sy_end);

private:
	void EnsureLuts(unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt);
	void ScaleHorizRow(const std::uint32_t* src_row, std::uint32_t* dst_h_row,
		CpuHdmiScaleMode mode) const;
	void ScaleOutputRowUnmasked(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, CpuHdmiScaleMode mode, unsigned oy,
		unsigned h_slot_sy[2], unsigned* prev_single_sy, std::uint32_t* dst_960);

	alignas(64) std::uint32_t src_row_[kMaxSourceWidth];
	alignas(64) std::uint32_t h_row_[2][kPictureWidth];
	alignas(64) std::uint32_t scaled_row_[kPictureWidth];
	alignas(64) std::uint32_t out_row_[kOutWidth];
	alignas(64) std::uint32_t scaled_ring_[kBloomRingRows][kPictureWidth];
	alignas(64) std::uint32_t bloom_bright_[kBloomWidth];
	alignas(64) std::uint32_t bloom_h_ring_[kBloomRingRows][kBloomWidth];

	unsigned cached_w_ = 0;
	unsigned cached_h_ = 0;
	CpuHdmiScaleMode cached_mode_ = CpuHdmiScaleMode::bilinear;
	unsigned cached_crt_h_ = 0;
	CpuHdmiCrtMode cached_crt_ = CpuHdmiCrtMode::none;
	bool crt_luts_valid_ = false;

	std::array<std::uint16_t, kPictureWidth> x_idx0_{};
	std::array<std::uint16_t, kPictureWidth> x_idx1_{};
	std::array<std::uint16_t, kPictureWidth> x_w_{};
	alignas(64) std::uint16_t x_w_vec_[kPictureWidth * 4]{};
	alignas(64) std::uint16_t x_invw_vec_[kPictureWidth * 4]{};
	std::array<std::uint16_t, kPictureHeight> y_idx0_{};
	std::array<std::uint16_t, kPictureHeight> y_idx1_{};
	std::array<std::uint16_t, kPictureHeight> y_w_{};
	alignas(64) std::uint8_t scan_gain_[kPictureHeight]{};
	alignas(64) std::uint32_t mask_row_[2][kPictureWidth]{};
};

class CpuHdmiWorker {
public:
	CpuHdmiWorker() = default;
	~CpuHdmiWorker();

	CpuHdmiWorker(const CpuHdmiWorker&) = delete;
	CpuHdmiWorker& operator=(const CpuHdmiWorker&) = delete;

	Error Start(const CpuHdmiRequest& request, std::unique_ptr<CpuHdmiBackend> backend,
		CpuHdmiStatus* result);
	CpuHdmiStatus Status() const;
	CpuHdmiStatus Stop();
	bool Running() const;

private:
	void Run(CpuHdmiRequest request, CpuHdmiMapping mapping, std::array<std::uint32_t, 3> initial);

	mutable std::mutex mutex_;
	std::unique_ptr<CpuHdmiBackend> backend_;
	std::thread thread_;
	std::atomic<bool> stop_requested_{false};
	std::atomic<bool> running_{false};
	std::uint64_t start_ns_ = 0;
	std::uint64_t end_ns_ = 0;
	CpuHdmiStatus status_;
};

} // namespace mister
