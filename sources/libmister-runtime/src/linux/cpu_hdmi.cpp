// SPDX-License-Identifier: GPL-3.0-or-later
#include "linux/cpu_hdmi.hpp"

#include <algorithm>
#include <chrono>
#include <cstring>
#include <ctime>
#include <utility>

#if defined(__linux__)
#include <pthread.h>
#include <sched.h>
#include <sys/mman.h>
#include <unistd.h>
#endif

#if defined(__aarch64__)
#include <arm_neon.h>
#endif

namespace mister {

constexpr unsigned CpuHdmiScaler::kMaxSourceWidth;
constexpr unsigned CpuHdmiScaler::kMaxSourceHeight;
constexpr unsigned CpuHdmiScaler::kCaptureStrideWords;
constexpr unsigned CpuHdmiScaler::kOutWidth;
constexpr unsigned CpuHdmiScaler::kOutHeight;
constexpr unsigned CpuHdmiScaler::kOutStrideWords;
constexpr unsigned CpuHdmiScaler::kPictureLeft;
constexpr unsigned CpuHdmiScaler::kPictureWidth;
constexpr unsigned CpuHdmiScaler::kPictureHeight;
constexpr std::uint32_t CpuHdmiScaler::kOpaqueAlphaMask;

namespace {

constexpr std::uint32_t kCaptureSlotCount = 3;
constexpr std::size_t kCaptureSlotBytes = 2u * 1024u * 1024u;
constexpr std::size_t kCaptureViewBytes = kCaptureSlotCount * kCaptureSlotBytes;
constexpr std::size_t kCaptureTrailerOffset = kCaptureSlotBytes - 64u;
constexpr std::uint64_t kCaptureWindowOffset = 0x00A00000u;
constexpr std::uint32_t kCaptureMagic = 0x31435646u; // FVC1

constexpr std::uint32_t kScanoutSlotCount = 2;
constexpr std::size_t kScanoutSlotBytes = 4u * 1024u * 1024u;
constexpr std::size_t kScanoutViewBytes = kScanoutSlotCount * kScanoutSlotBytes;

std::uint64_t NowNs()
{
	struct timespec ts = {};
	if (clock_gettime(CLOCK_MONOTONIC, &ts) != 0) return 0;
	return static_cast<std::uint64_t>(ts.tv_sec) * 1000000000ull +
		static_cast<std::uint64_t>(ts.tv_nsec);
}

void WindowReadFence()
{
#if defined(__aarch64__)
	__asm__ volatile("dmb sy" ::: "memory");
#elif defined(__arm__)
	__asm__ volatile("dmb sy" ::: "memory");
#else
	std::atomic_signal_fence(std::memory_order_acq_rel);
#endif
}

void WindowWriteFence()
{
#if defined(__aarch64__)
	__asm__ volatile("dsb sy" ::: "memory");
#elif defined(__arm__)
	__asm__ volatile("dsb sy" ::: "memory");
#else
	std::atomic_signal_fence(std::memory_order_acq_rel);
#endif
}

std::uint32_t SequenceDistance(std::uint32_t from, std::uint32_t to)
{
	// FPGA skips zero on 32-bit wrap.
	return to >= from ? (to - from) : (0xFFFFFFFFu - from + to);
}

bool IsNewerSequence(std::uint32_t sequence, std::uint32_t previous)
{
	return sequence != 0 &&
		(previous == 0 || (sequence != previous && SequenceDistance(previous, sequence) <= 0x7FFFFFFFu));
}

void RecordStage(CpuHdmiStageStats* stats, std::uint64_t ns)
{
	if (stats->calls == 0) {
		stats->min_ns = ns;
		stats->max_ns = ns;
	} else {
		if (ns < stats->min_ns) stats->min_ns = ns;
		if (ns > stats->max_ns) stats->max_ns = ns;
	}
	++stats->calls;
	stats->total_ns += ns;
}

void LoadCaptureRow(const volatile std::uint32_t* src, std::uint32_t* dst, unsigned words)
{
#if defined(__aarch64__)
	while (words >= 16) {
		__asm__ volatile(
			"ldp q0, q1, [%0], #32\n\t"
			"ldp q4, q5, [%0], #32\n\t"
			"stp q0, q1, [%1], #32\n\t"
			"stp q4, q5, [%1], #32"
			: "+&r"(src), "+&r"(dst)
			:
			: "v0", "v1", "v4", "v5", "memory");
		words -= 16;
	}
	while (words >= 8) {
		__asm__ volatile(
			"ldp q0, q1, [%0], #32\n\t"
			"stp q0, q1, [%1], #32"
			: "+&r"(src), "+&r"(dst)
			:
			: "v0", "v1", "memory");
		words -= 8;
	}
#endif
	while (words--) *dst++ = *src++;
}

void StoreScanoutRow(const std::uint32_t* src, std::uint32_t* dst, unsigned words)
{
#if defined(__aarch64__)
	while (words >= 16) {
		__asm__ volatile(
			"ldp q0, q1, [%0], #32\n\t"
			"ldp q4, q5, [%0], #32\n\t"
			"stp q0, q1, [%1], #32\n\t"
			"stp q4, q5, [%1], #32"
			: "+&r"(src), "+&r"(dst)
			:
			: "v0", "v1", "v4", "v5", "memory");
		words -= 16;
	}
	while (words >= 8) {
		__asm__ volatile(
			"ldp q0, q1, [%0], #32\n\t"
			"stp q0, q1, [%1], #32"
			: "+&r"(src), "+&r"(dst)
			:
			: "v0", "v1", "memory");
		words -= 8;
	}
#endif
	if (words) std::memcpy(dst, src, words * sizeof(std::uint32_t));
}

std::uint32_t BlendPixels(std::uint32_t a, std::uint32_t b, std::uint16_t w)
{
	if (w == 0) return a | CpuHdmiScaler::kOpaqueAlphaMask;
	const std::uint32_t inv_w = 256u - w;
	const std::uint32_t c0 = (((a & 0xFFu) * inv_w) + ((b & 0xFFu) * w) + 128u) >> 8;
	const std::uint32_t c1 = ((((a >> 8) & 0xFFu) * inv_w) + (((b >> 8) & 0xFFu) * w) + 128u) >> 8;
	const std::uint32_t c2 = ((((a >> 16) & 0xFFu) * inv_w) + (((b >> 16) & 0xFFu) * w) + 128u) >> 8;
	return CpuHdmiScaler::kOpaqueAlphaMask | (c2 << 16) | (c1 << 8) | c0;
}

void BlendVerticalRow(const std::uint32_t* row0, const std::uint32_t* row1,
	std::uint16_t w, std::uint32_t* dst, unsigned count)
{
	unsigned ox = 0;
#if defined(__aarch64__)
	if (w > 0 && w < 256) {
		const std::uint16_t inv_w = static_cast<std::uint16_t>(256u - w);
		const uint32x4_t alpha_mask = vdupq_n_u32(CpuHdmiScaler::kOpaqueAlphaMask);
		for (; ox + 4 <= count; ox += 4) {
			const uint8x16_t va = vld1q_u8(reinterpret_cast<const std::uint8_t*>(row0 + ox));
			const uint8x16_t vb = vld1q_u8(reinterpret_cast<const std::uint8_t*>(row1 + ox));
			const uint16x8_t sum_lo = vmlaq_n_u16(
				vmulq_n_u16(vmovl_u8(vget_low_u8(va)), inv_w),
				vmovl_u8(vget_low_u8(vb)), w);
			const uint16x8_t sum_hi = vmlaq_n_u16(
				vmulq_n_u16(vmovl_u8(vget_high_u8(va)), inv_w),
				vmovl_u8(vget_high_u8(vb)), w);
			const uint8x16_t blended = vcombine_u8(vrshrn_n_u16(sum_lo, 8), vrshrn_n_u16(sum_hi, 8));
			const uint32x4_t opaque = vorrq_u32(vreinterpretq_u32_u8(blended), alpha_mask);
			vst1q_u32(dst + ox, opaque);
		}
	}
#endif
	for (; ox < count; ++ox) dst[ox] = BlendPixels(row0[ox], row1[ox], w);
}

std::uint32_t LoadTrailerSequence(const volatile std::uint32_t* trailer)
{
	return __atomic_load_n(const_cast<const std::uint32_t*>(trailer), __ATOMIC_ACQUIRE);
}

struct CapturedFrame {
	unsigned slot_index = 0;
	std::uint32_t sequence = 0;
	unsigned width = 0;
	unsigned height = 0;
};

bool ChooseNewestFrame(const CpuHdmiMapping& mapping, std::uint32_t initial[3],
	std::uint32_t last_presented, CapturedFrame* out)
{
	CapturedFrame newest;
	bool found = false;
	for (unsigned i = 0; i < kCaptureSlotCount; ++i) {
		const volatile std::uint32_t* trailer = mapping.capture_trailers[i];
		const std::uint32_t seq = LoadTrailerSequence(trailer);
		if (seq != initial[i]) initial[i] = 0;
		if (seq == initial[i] || !IsNewerSequence(seq, last_presented)) continue;
		if (found && !IsNewerSequence(seq, newest.sequence)) continue;
		WindowReadFence();
		const std::uint32_t dims = trailer[1];
		if (trailer[4] != kCaptureMagic) continue;
		const unsigned w = dims & 0xFFFFu;
		const unsigned h = dims >> 16;
		if (w == 0 || w > CpuHdmiScaler::kMaxSourceWidth ||
			h == 0 || h > CpuHdmiScaler::kMaxSourceHeight)
			continue;
		newest = {i, seq, w, h};
		found = true;
	}
	if (found) *out = newest;
	return found;
}

class LinuxCpuHdmiBackend final : public CpuHdmiBackend {
public:
	explicit LinuxCpuHdmiBackend(Hardware& hardware) : hardware_(hardware) {}
	~LinuxCpuHdmiBackend() override { Close(); }

	Error Open(CpuHdmiMapping* mapping) override
	{
#if defined(__linux__)
		if (!mapping) return {ErrorCode::invalid_request, "missing CPU HDMI mapping output", "menu"};
		Close();
		int cap_fd = -1;
		Error error = hardware_.DuplicateNativeCaptureWindow(&cap_fd);
		if (!error.ok()) return error;
		if (cap_fd < 0) return {ErrorCode::io_failed, "capture window descriptor missing", "capture"};
		void* cap_map = mmap(nullptr, kCaptureViewBytes, PROT_READ, MAP_SHARED,
			cap_fd, static_cast<off_t>(kCaptureWindowOffset));
		close(cap_fd);
		if (cap_map == MAP_FAILED)
			return {ErrorCode::io_failed, "failed to map capture slots", "capture"};
		capture_view_ = cap_map;

		int scan_fd = -1;
		error = hardware_.ShareMenuWindow(&scan_fd);
		if (!error.ok()) {
			Close();
			return error;
		}
		if (scan_fd < 0) {
			Close();
			return {ErrorCode::io_failed, "scanout window descriptor missing", "menu"};
		}
		void* scan_map = mmap(nullptr, kScanoutViewBytes, PROT_READ | PROT_WRITE, MAP_SHARED,
			scan_fd, 0);
		close(scan_fd);
		if (scan_map == MAP_FAILED) {
			Close();
			return {ErrorCode::io_failed, "failed to map scanout slots", "menu"};
		}
		scanout_view_ = scan_map;

		auto* cap_bytes = static_cast<const volatile std::uint8_t*>(capture_view_);
		auto* scan_bytes = static_cast<std::uint8_t*>(scanout_view_);
		for (unsigned i = 0; i < kCaptureSlotCount; ++i) {
			const auto* slot_base = cap_bytes + static_cast<std::size_t>(i) * kCaptureSlotBytes;
			mapping->capture_slots[i] = reinterpret_cast<const volatile std::uint32_t*>(slot_base);
			mapping->capture_trailers[i] = reinterpret_cast<const volatile std::uint32_t*>(
				slot_base + kCaptureTrailerOffset);
		}
		for (unsigned i = 0; i < kScanoutSlotCount; ++i) {
			mapping->scanout_slots[i] = reinterpret_cast<std::uint32_t*>(
				scan_bytes + static_cast<std::size_t>(i) * kScanoutSlotBytes);
		}
		return {};
#else
		(void)mapping;
		return {ErrorCode::unsupported_target, "CPU HDMI requires Linux", "menu"};
#endif
	}

	void Close() override
	{
#if defined(__linux__)
		if (scanout_view_) {
			(void)munmap(scanout_view_, kScanoutViewBytes);
			scanout_view_ = nullptr;
		}
		if (capture_view_) {
			(void)munmap(capture_view_, kCaptureViewBytes);
			capture_view_ = nullptr;
		}
#endif
	}

	Error BackSlot(std::uint8_t* slot) override
	{
		return hardware_.MenuBackSlot(slot);
	}

	Error Present(std::uint8_t slot, std::uint32_t poll_us, MenuDisplayInfo* info) override
	{
		return hardware_.PresentMenuSlotPaced(slot, poll_us, info);
	}

private:
	Hardware& hardware_;
#if defined(__linux__)
	void* capture_view_ = nullptr;
	void* scanout_view_ = nullptr;
#endif
};

} // namespace

std::unique_ptr<CpuHdmiBackend> CreateLinuxCpuHdmiBackend(Hardware& hardware)
{
	return std::unique_ptr<CpuHdmiBackend>(new LinuxCpuHdmiBackend(hardware));
}

CpuHdmiScaler::CpuHdmiScaler()
{
	for (unsigned x = 0; x < kPictureLeft; ++x) out_row_[x] = kOpaqueAlphaMask;
	for (unsigned x = kPictureLeft + kPictureWidth; x < kOutWidth; ++x) out_row_[x] = kOpaqueAlphaMask;
}

namespace {

void ComputeAxisSample(unsigned o, unsigned src_len, unsigned dst_len, CpuHdmiScaleMode mode,
	std::uint16_t* idx0, std::uint16_t* idx1, std::uint16_t* weight)
{
	if (mode == CpuHdmiScaleMode::nearest) {
		const std::uint16_t s = static_cast<std::uint16_t>((o * src_len) / dst_len);
		*idx0 = s;
		*idx1 = s;
		*weight = 0;
		return;
	}
	const std::int64_t max_pos = static_cast<std::int64_t>(src_len - 1) * 256;
	const std::int64_t denom = 2 * static_cast<std::int64_t>(dst_len);
	const std::int64_t num = static_cast<std::int64_t>(2 * o + 1) * src_len * 256;
	std::int64_t pos = num / denom - 128;
	if (pos < 0) pos = 0;
	if (pos > max_pos) pos = max_pos;
	const std::uint16_t i0 = static_cast<std::uint16_t>(pos >> 8);
	const std::uint16_t i1 = (i0 + 1u < src_len) ? static_cast<std::uint16_t>(i0 + 1u) : i0;
	*idx0 = i0;
	*idx1 = i1;
	*weight = static_cast<std::uint16_t>(pos & 255);
}

} // namespace

void CpuHdmiScaler::SourceRowsForBand(unsigned src_h, CpuHdmiScaleMode mode,
	unsigned oy_begin, unsigned oy_end, unsigned* sy_begin, unsigned* sy_end)
{
	if (!sy_begin || !sy_end) return;
	const unsigned clamped_end = std::min(oy_end, kPictureHeight);
	if (oy_begin >= clamped_end) {
		*sy_begin = 0;
		*sy_end = 0;
		return;
	}
	const unsigned h = std::max(1u, std::min(src_h, kMaxSourceHeight));
	std::uint16_t first_i0 = 0, first_i1 = 0, first_w = 0;
	std::uint16_t last_i0 = 0, last_i1 = 0, last_w = 0;
	ComputeAxisSample(oy_begin, h, kPictureHeight, mode, &first_i0, &first_i1, &first_w);
	ComputeAxisSample(clamped_end - 1u, h, kPictureHeight, mode, &last_i0, &last_i1, &last_w);
	*sy_begin = first_i0;
	*sy_end = ((last_w == 0 || last_i0 == last_i1) ? last_i0 : last_i1) + 1u;
}

void CpuHdmiScaler::EnsureLuts(unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode)
{
	if (cached_w_ == src_w && cached_h_ == src_h && cached_mode_ == mode) return;
	cached_w_ = src_w;
	cached_h_ = src_h;
	cached_mode_ = mode;

	auto fill_axis = [mode](unsigned src_len, unsigned dst_len,
		std::uint16_t* idx0, std::uint16_t* idx1, std::uint16_t* weight) {
		for (unsigned o = 0; o < dst_len; ++o)
			ComputeAxisSample(o, src_len, dst_len, mode, &idx0[o], &idx1[o], &weight[o]);
	};

	fill_axis(src_w, kPictureWidth, x_idx0_.data(), x_idx1_.data(), x_w_.data());
	for (unsigned ox = 0; ox < kPictureWidth; ++ox) {
		const std::uint16_t w = x_w_[ox];
		const std::uint16_t inv_w = static_cast<std::uint16_t>(256u - w);
		for (unsigned c = 0; c < 4; ++c) {
			x_w_vec_[ox * 4 + c] = w;
			x_invw_vec_[ox * 4 + c] = inv_w;
		}
	}
	fill_axis(src_h, kPictureHeight, y_idx0_.data(), y_idx1_.data(), y_w_.data());
}

void CpuHdmiScaler::ScaleHorizRow(const std::uint32_t* src_row, std::uint32_t* dst_h_row,
	CpuHdmiScaleMode mode) const
{
	if (mode == CpuHdmiScaleMode::nearest) {
		unsigned ox = 0;
#if defined(__aarch64__)
		const uint32x4_t alpha_mask = vdupq_n_u32(kOpaqueAlphaMask);
		for (; ox + 4 <= kPictureWidth; ox += 4) {
			const std::uint32_t tmp[4] = {
				src_row[x_idx0_[ox + 0]],
				src_row[x_idx0_[ox + 1]],
				src_row[x_idx0_[ox + 2]],
				src_row[x_idx0_[ox + 3]]
			};
			vst1q_u32(dst_h_row + ox, vorrq_u32(vld1q_u32(tmp), alpha_mask));
		}
#endif
		for (; ox < kPictureWidth; ++ox)
			dst_h_row[ox] = src_row[x_idx0_[ox]] | kOpaqueAlphaMask;
		return;
	}
	unsigned ox = 0;
#if defined(__aarch64__)
	const uint32x4_t alpha_mask = vdupq_n_u32(kOpaqueAlphaMask);
	for (; ox + 4 <= kPictureWidth; ox += 4) {
		const std::uint32_t a[4] = {
			src_row[x_idx0_[ox + 0]],
			src_row[x_idx0_[ox + 1]],
			src_row[x_idx0_[ox + 2]],
			src_row[x_idx0_[ox + 3]]
		};
		const std::uint32_t b[4] = {
			src_row[x_idx1_[ox + 0]],
			src_row[x_idx1_[ox + 1]],
			src_row[x_idx1_[ox + 2]],
			src_row[x_idx1_[ox + 3]]
		};
		const uint8x16_t va = vld1q_u8(reinterpret_cast<const std::uint8_t*>(a));
		const uint8x16_t vb = vld1q_u8(reinterpret_cast<const std::uint8_t*>(b));
		const uint16x8_t inv_lo = vld1q_u16(x_invw_vec_ + ox * 4);
		const uint16x8_t inv_hi = vld1q_u16(x_invw_vec_ + ox * 4 + 8);
		const uint16x8_t w_lo = vld1q_u16(x_w_vec_ + ox * 4);
		const uint16x8_t w_hi = vld1q_u16(x_w_vec_ + ox * 4 + 8);
		const uint16x8_t sum_lo = vmlaq_u16(
			vmulq_u16(vmovl_u8(vget_low_u8(va)), inv_lo),
			vmovl_u8(vget_low_u8(vb)), w_lo);
		const uint16x8_t sum_hi = vmlaq_u16(
			vmulq_u16(vmovl_u8(vget_high_u8(va)), inv_hi),
			vmovl_u8(vget_high_u8(vb)), w_hi);
		const uint8x16_t blended = vcombine_u8(
			vrshrn_n_u16(sum_lo, 8), vrshrn_n_u16(sum_hi, 8));
		vst1q_u32(dst_h_row + ox, vorrq_u32(vreinterpretq_u32_u8(blended), alpha_mask));
	}
#endif
	for (; ox < kPictureWidth; ++ox) {
		const std::uint32_t p0 = src_row[x_idx0_[ox]];
		const std::uint32_t p1 = src_row[x_idx1_[ox]];
		dst_h_row[ox] = BlendPixels(p0, p1, x_w_[ox]);
	}
}

void CpuHdmiScaler::ScaleFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode,
	std::uint32_t* dst, unsigned dst_stride_words)
{
	ScaleBand(src, src_stride_words, src_w, src_h, mode, dst, dst_stride_words, 0, kPictureHeight);
}

void CpuHdmiScaler::ScaleBand(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode,
	std::uint32_t* dst, unsigned dst_stride_words,
	unsigned oy_begin, unsigned oy_end)
{
	const unsigned clamped_end = std::min(oy_end, kPictureHeight);
	if (oy_begin >= clamped_end) return;

	const unsigned w = std::max(1u, std::min(src_w, kMaxSourceWidth));
	const unsigned h = std::max(1u, std::min(src_h, kMaxSourceHeight));
	EnsureLuts(w, h, mode);

	unsigned h_slot_sy[2] = {~0u, ~0u};
	auto ensure_horiz = [&](unsigned sy) -> const std::uint32_t* {
		const unsigned slot = sy & 1u;
		if (h_slot_sy[slot] != sy) {
			LoadCaptureRow(src + static_cast<std::size_t>(sy) * src_stride_words, src_row_, w);
			ScaleHorizRow(src_row_, h_row_[slot], mode);
			h_slot_sy[slot] = sy;
		}
		return h_row_[slot];
	};

	unsigned prev_single_sy = ~0u;
	for (unsigned oy = oy_begin; oy < clamped_end; ++oy) {
		const unsigned y0 = y_idx0_[oy];
		const unsigned y1 = y_idx1_[oy];
		const std::uint16_t yw = y_w_[oy];
		if (yw == 0 || y0 == y1) {
			if (y0 != prev_single_sy) {
				const std::uint32_t* h0 = ensure_horiz(y0);
				std::memcpy(out_row_ + kPictureLeft, h0, kPictureWidth * sizeof(std::uint32_t));
				prev_single_sy = y0;
			}
		} else {
			const std::uint32_t* h0 = ensure_horiz(y0);
			const std::uint32_t* h1 = ensure_horiz(y1);
			BlendVerticalRow(h0, h1, yw, out_row_ + kPictureLeft, kPictureWidth);
			prev_single_sy = ~0u;
		}
		StoreScanoutRow(out_row_, dst + static_cast<std::size_t>(oy) * dst_stride_words, kOutWidth);
	}
}

CpuHdmiWorker::~CpuHdmiWorker()
{
	(void)Stop();
}

bool CpuHdmiWorker::Running() const
{
	return running_.load(std::memory_order_acquire);
}

CpuHdmiStatus CpuHdmiWorker::Status() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	CpuHdmiStatus copy = status_;
	if (copy.state == "running" && start_ns_ != 0) {
		const std::uint64_t now = NowNs();
		if (now >= start_ns_) copy.wall_ns = now - start_ns_;
	}
	return copy;
}

Error CpuHdmiWorker::Start(const CpuHdmiRequest& request, std::unique_ptr<CpuHdmiBackend> backend,
	CpuHdmiStatus* result)
{
	if (!backend || !result)
		return {ErrorCode::invalid_request, "CPU HDMI requires backend and status output", "menu"};
	if (running_.load(std::memory_order_acquire))
		return {ErrorCode::busy, "CPU HDMI presenter is already running", "menu"};
	if (thread_.joinable()) thread_.join();

	CpuHdmiRequest normalized = request;
	normalized.poll_us = std::max<std::uint32_t>(10, std::min<std::uint32_t>(5000, request.poll_us));

#if defined(__linux__)
	cpu_set_t available_cpus;
	CPU_ZERO(&available_cpus);
	if (sched_getaffinity(0, sizeof(available_cpus), &available_cpus) == 0) {
		if (normalized.cpu >= 0) {
			if (normalized.cpu >= CPU_SETSIZE || !CPU_ISSET(normalized.cpu, &available_cpus)) {
				return {ErrorCode::invalid_request,
					"requested CPU core is outside process affinity", "menu"};
			}
		} else {
			int highest = -1;
			for (int cpu = 0; cpu < CPU_SETSIZE; ++cpu)
				if (CPU_ISSET(cpu, &available_cpus)) highest = cpu;
			normalized.cpu = highest;
		}
	}
#endif

	CpuHdmiMapping mapping;
	const Error opened = backend->Open(&mapping);
	if (!opened.ok()) {
		backend->Close();
		std::lock_guard<std::mutex> lock(mutex_);
		status_ = {};
		status_.state = "failed";
		status_.error = opened.message;
		status_.scale = normalized.scale;
		status_.cpu = normalized.cpu;
		status_.poll_us = normalized.poll_us;
		*result = status_;
		return opened;
	}

	std::array<std::uint32_t, kCaptureSlotCount> initial = {{0, 0, 0}};
	for (unsigned i = 0; i < kCaptureSlotCount; ++i)
		initial[i] = LoadTrailerSequence(mapping.capture_trailers[i]);

	{
		std::lock_guard<std::mutex> lock(mutex_);
		backend_ = std::move(backend);
		stop_requested_.store(false, std::memory_order_release);
		running_.store(true, std::memory_order_release);
		start_ns_ = NowNs();
		end_ns_ = 0;
		status_ = {};
		status_.state = "running";
		status_.scale = normalized.scale;
		status_.cpu = normalized.cpu;
		status_.poll_us = normalized.poll_us;
		*result = status_;
	}

	try {
		thread_ = std::thread(&CpuHdmiWorker::Run, this, normalized, mapping, initial);
	} catch (...) {
		running_.store(false, std::memory_order_release);
		std::unique_ptr<CpuHdmiBackend> owned;
		{
			std::lock_guard<std::mutex> lock(mutex_);
			owned = std::move(backend_);
			status_.state = "failed";
			status_.error = "failed to spawn CPU HDMI worker thread";
			*result = status_;
		}
		if (owned) owned->Close();
		return {ErrorCode::io_failed, "failed to spawn CPU HDMI worker thread", "menu"};
	}
	return {};
}

CpuHdmiStatus CpuHdmiWorker::Stop()
{
	stop_requested_.store(true, std::memory_order_release);
	if (thread_.joinable()) thread_.join();
	std::unique_ptr<CpuHdmiBackend> owned;
	CpuHdmiStatus snapshot;
	{
		std::lock_guard<std::mutex> lock(mutex_);
		owned = std::move(backend_);
		snapshot = status_;
	}
	if (owned) owned->Close();
	return snapshot;
}

void CpuHdmiWorker::Run(CpuHdmiRequest request, CpuHdmiMapping mapping,
	std::array<std::uint32_t, kCaptureSlotCount> initial)
{
	bool rt_active = false;
	int observed_cpu = request.cpu;
#if defined(__linux__)
	if (request.cpu >= 0 && request.cpu < CPU_SETSIZE) {
		cpu_set_t mask;
		CPU_ZERO(&mask);
		CPU_SET(request.cpu, &mask);
		(void)pthread_setaffinity_np(pthread_self(), sizeof(mask), &mask);
	}
	const int actual_cpu = sched_getcpu();
	if (actual_cpu >= 0) observed_cpu = actual_cpu;
	if (request.realtime) {
		struct sched_param param = {};
		param.sched_priority = 50;
		rt_active = pthread_setschedparam(pthread_self(), SCHED_FIFO, &param) == 0;
	}
#endif
	{
		std::lock_guard<std::mutex> lock(mutex_);
		status_.cpu = observed_cpu;
		status_.realtime_active = rt_active;
	}

	CpuHdmiScaler scaler;
	std::uint32_t last_presented = 0;
	bool has_prev_displayed = false;
	std::uint64_t prev_displayed_ns = 0;
	std::string failure_message;

	std::uint64_t wait_start = NowNs();
	while (!stop_requested_.load(std::memory_order_acquire)) {
		CapturedFrame frame;
		if (!ChooseNewestFrame(mapping, initial.data(), last_presented, &frame)) {
			std::this_thread::sleep_for(std::chrono::microseconds(request.poll_us));
			continue;
		}
		const std::uint64_t cap_seen_ns = NowNs();

		std::uint8_t back_slot = 0;
		const Error slot_err = backend_->BackSlot(&back_slot);
		if (!slot_err.ok()) {
			failure_message = slot_err.message;
			break;
		}
		if (back_slot >= kScanoutSlotCount) {
			failure_message = "invalid scanout back slot";
			break;
		}

		scaler.ScaleFrame(mapping.capture_slots[frame.slot_index],
			CpuHdmiScaler::kCaptureStrideWords, frame.width, frame.height,
			request.scale, mapping.scanout_slots[back_slot], CpuHdmiScaler::kOutStrideWords);
		WindowWriteFence();

		if (LoadTrailerSequence(mapping.capture_trailers[frame.slot_index]) != frame.sequence) {
			std::lock_guard<std::mutex> lock(mutex_);
			++status_.slot_races;
			continue;
		}

		const std::uint64_t after_scale_ns = NowNs();
		if (stop_requested_.load(std::memory_order_acquire)) break;

		MenuDisplayInfo info;
		const Error present_err = backend_->Present(back_slot, request.poll_us, &info);
		const std::uint64_t after_present_ns = NowNs();
		if (!present_err.ok()) {
			failure_message = present_err.message;
			break;
		}

		const std::uint64_t dist = (last_presented == 0) ? 1u : SequenceDistance(last_presented, frame.sequence);
		last_presented = frame.sequence;

		std::lock_guard<std::mutex> lock(mutex_);
		RecordStage(&status_.capture_wait, cap_seen_ns >= wait_start ? cap_seen_ns - wait_start : 0);
		RecordStage(&status_.scale_write, after_scale_ns >= cap_seen_ns ? after_scale_ns - cap_seen_ns : 0);
		RecordStage(&status_.publish, static_cast<std::uint64_t>(info.submit_us) * 1000ull);
		RecordStage(&status_.scanout_wait, static_cast<std::uint64_t>(info.scanout_wait_us) * 1000ull);
		const std::uint64_t pre_present_ns = after_scale_ns >= cap_seen_ns ? after_scale_ns - cap_seen_ns : 0;
		RecordStage(&status_.capture_to_publish,
			pre_present_ns + static_cast<std::uint64_t>(info.clean_us + info.submit_us) * 1000ull);
		RecordStage(&status_.capture_to_displayed,
			after_present_ns >= cap_seen_ns ? after_present_ns - cap_seen_ns : 0);
		if (has_prev_displayed && after_present_ns >= prev_displayed_ns)
			RecordStage(&status_.frame_interval, after_present_ns - prev_displayed_ns);
		has_prev_displayed = true;
		prev_displayed_ns = after_present_ns;

		++status_.frames_presented;
		status_.source_frames_observed += dist;
		if (dist > 1) status_.source_frames_skipped += dist - 1;
		status_.underflows += info.underflows;
		status_.source_width = frame.width;
		status_.source_height = frame.height;
		status_.last_source_sequence = frame.sequence;
		status_.last_displayed_sequence = info.displayed_sequence;

		wait_start = after_present_ns;
	}

#if defined(__linux__)
	if (rt_active) {
		struct sched_param normal = {};
		(void)pthread_setschedparam(pthread_self(), SCHED_OTHER, &normal);
	}
#endif

	backend_->Close();
	const std::uint64_t finished_ns = NowNs();
	{
		std::lock_guard<std::mutex> lock(mutex_);
		end_ns_ = finished_ns;
		status_.wall_ns = (end_ns_ >= start_ns_) ? (end_ns_ - start_ns_) : 0;
		status_.realtime_active = false;
		if (!failure_message.empty()) {
			status_.state = "failed";
			status_.error = failure_message;
		} else {
			status_.state = "stopped";
		}
		running_.store(false, std::memory_order_release);
	}
}

} // namespace mister
