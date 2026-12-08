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
constexpr std::size_t kProgressLoWord = 6;             // TRAILER + 3
constexpr std::size_t kProgressHiWord = 7;
constexpr std::size_t kBeaconWord = 8;                 // slot 0 TRAILER + 4
constexpr std::size_t kBeaconMagicWord = 9;
constexpr std::uint32_t kRasterBeaconMagic = 0x52415354u; // RAST
constexpr std::uint32_t kRasterTotalLines = 750u;
constexpr std::uint64_t kRasterLineNs = 22222ull;      // 720p60: 16.6667 ms / 750 lines
constexpr std::uint64_t kBeamHazardTimeoutNs = 25000000ull;

constexpr std::uint32_t kScanoutSlotCount = 2;
constexpr std::size_t kScanoutSlotBytes = 4u * 1024u * 1024u;
constexpr std::size_t kScanoutViewBytes = kScanoutSlotCount * kScanoutSlotBytes;

constexpr std::uint8_t kCrtBloomThreshold = 152u;
constexpr std::uint8_t kCrtBloomStrength = 96u;
constexpr unsigned kCrtScanlineDepth = 135u;
constexpr unsigned kCrtMinScanlineGain = 120u;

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

struct CaptureProgress {
	bool valid = false;
	bool frame_valid = false;
	std::uint32_t token = 0;
	unsigned width = 0;
	unsigned height = 0;
	unsigned write_line = 0;
};

CaptureProgress ReadCaptureProgress(const volatile std::uint32_t* trailer)
{
	CaptureProgress p;
	for (unsigned attempt = 0; attempt < 2; ++attempt) {
		const std::uint32_t lo1 = __atomic_load_n(
			const_cast<const std::uint32_t*>(trailer + kProgressLoWord), __ATOMIC_ACQUIRE);
		WindowReadFence();
		const std::uint32_t hi = __atomic_load_n(
			const_cast<const std::uint32_t*>(trailer + kProgressHiWord), __ATOMIC_ACQUIRE);
		WindowReadFence();
		const std::uint32_t lo2 = __atomic_load_n(
			const_cast<const std::uint32_t*>(trailer + kProgressLoWord), __ATOMIC_ACQUIRE);
		if (lo1 != lo2) continue;
		if ((hi & (1u << 31)) == 0 || lo1 == 0) return {};
		p.valid = true;
		p.frame_valid = ((hi >> 30) & 1u) != 0;
		p.token = lo1;
		p.height = (hi >> 20) & 0x3FFu;
		p.width = (hi >> 10) & 0x3FFu;
		p.write_line = hi & 0x3FFu;
		return p;
	}
	return {};
}

bool ReadRasterBeacon(const volatile std::uint32_t* slot0_trailer,
	std::uint32_t* frame_out, std::uint32_t* v_out)
{
	if (!slot0_trailer) return false;
	const std::uint32_t magic = __atomic_load_n(
		const_cast<const std::uint32_t*>(slot0_trailer + kBeaconMagicWord), __ATOMIC_ACQUIRE);
	if (magic != kRasterBeaconMagic) return false;
	WindowReadFence();
	const std::uint32_t word = __atomic_load_n(
		const_cast<const std::uint32_t*>(slot0_trailer + kBeaconWord), __ATOMIC_ACQUIRE);
	if (frame_out) *frame_out = word >> 10;
	if (v_out) *v_out = word & 0x3FFu;
	return true;
}

struct RasterEstimator {
	bool active = false;
	std::uint32_t anchor_frame = 0;
	std::uint32_t anchor_v = 0;
	std::uint64_t anchor_ns = 0;
	std::uint32_t last_raw_v = 0;

	std::uint32_t Update(const volatile std::uint32_t* slot0_trailer, std::uint64_t now_ns)
	{
		std::uint32_t frame = 0;
		std::uint32_t v = 0;
		if (!ReadRasterBeacon(slot0_trailer, &frame, &v)) return anchor_v;
		const bool changed = !active || frame != anchor_frame || v != anchor_v;
		active = true;
		last_raw_v = v;
		if (changed) {
			anchor_frame = frame;
			anchor_v = v % kRasterTotalLines;
			anchor_ns = now_ns;
		}
		const std::uint64_t elapsed_ns = (now_ns >= anchor_ns) ? (now_ns - anchor_ns) : 0;
		const std::uint64_t delta_lines = std::min<std::uint64_t>(20u, elapsed_ns / kRasterLineNs);
		return static_cast<std::uint32_t>((anchor_v + delta_lines) % kRasterTotalLines);
	}
};

struct CapturedFrame {
	unsigned slot_index = 0;
	std::uint32_t sequence = 0;
	unsigned width = 0;
	unsigned height = 0;
	bool in_progress = false;
	unsigned write_line = 0;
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
		newest = {i, seq, w, h, false, h};
		found = true;
	}
	if (found) *out = newest;
	return found;
}

bool ChooseStripeCandidate(const CpuHdmiMapping& mapping, std::uint32_t initial[3],
	std::uint32_t last_presented, bool* seen_hw_progress, CapturedFrame* out)
{
	CapturedFrame best;
	bool found = false;
	// First check committed frames so completed frames are never lost if a new write starts.
	if (ChooseNewestFrame(mapping, initial, last_presented, &best)) found = true;

	for (unsigned i = 0; i < kCaptureSlotCount; ++i) {
		const volatile std::uint32_t* trailer = mapping.capture_trailers[i];
		const CaptureProgress prog = ReadCaptureProgress(trailer);
		if (!prog.valid) continue;
		if (seen_hw_progress) *seen_hw_progress = true;
		if (!prog.frame_valid) continue;
		if (prog.width == 0 || prog.width > CpuHdmiScaler::kMaxSourceWidth ||
			prog.height == 0 || prog.height > CpuHdmiScaler::kMaxSourceHeight)
			continue;
		if (prog.token != initial[i]) initial[i] = 0;
		if (prog.token == initial[i] || !IsNewerSequence(prog.token, last_presented)) continue;
		const bool newer = !found || prog.token == best.sequence ||
			IsNewerSequence(prog.token, best.sequence);
		if (!newer) continue;
		// Prefer active in-progress capture when token is newest or ties committed seq.
		const std::uint32_t committed = LoadTrailerSequence(trailer);
		const bool completed = (committed == prog.token && trailer[4] == kCaptureMagic);
		best = {i, prog.token, prog.width, prog.height, !completed, completed ? prog.height : prog.write_line};
		found = true;
	}
	if (found) *out = best;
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
		presenter_suppressed_ = true;
		error = hardware_.SetCpuHdmiPresenterSuppressed(true);
		if (!error.ok()) {
			Close();
			return error;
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
		if (presenter_suppressed_) {
			presenter_suppressed_ = false;
			(void)hardware_.SetCpuHdmiPresenterSuppressed(false);
		}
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

	Error PollScanout(MenuDisplayInfo* info) override
	{
		return hardware_.PollMenuScanout(info);
	}

private:
	Hardware& hardware_;
#if defined(__linux__)
	void* capture_view_ = nullptr;
	void* scanout_view_ = nullptr;
	bool presenter_suppressed_ = false;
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

std::uint32_t PackRgbGain(std::uint8_t r, std::uint8_t g, std::uint8_t b)
{
	return CpuHdmiScaler::kOpaqueAlphaMask |
		(static_cast<std::uint32_t>(r) << 16) |
		(static_cast<std::uint32_t>(g) << 8) |
		static_cast<std::uint32_t>(b);
}

std::uint8_t ComputeScanlineGain(unsigned oy, unsigned src_h)
{
	if (src_h == 0) return 255u;
	constexpr unsigned kDenom = 2u * CpuHdmiScaler::kPictureHeight;
	const unsigned rem = ((2u * oy + 1u) * src_h) % kDenom;
	const unsigned u = (rem * 256u + CpuHdmiScaler::kPictureHeight) / kDenom;
	const unsigned d = (u >= 128u) ? (u - 128u) : (128u - u);
	const unsigned drop = (d * d * kCrtScanlineDepth) >> 14;
	const unsigned gain = (255u > drop) ? (255u - drop) : kCrtMinScanlineGain;
	return static_cast<std::uint8_t>(std::max<unsigned>(kCrtMinScanlineGain, gain));
}

inline std::uint32_t ScalePixelBytesScalar(std::uint32_t px, std::uint32_t gain_word)
{
	const std::uint32_t c0 = ((px & 0xFFu) * ((gain_word & 0xFFu) + 1u)) >> 8;
	const std::uint32_t c1 = (((px >> 8) & 0xFFu) * (((gain_word >> 8) & 0xFFu) + 1u)) >> 8;
	const std::uint32_t c2 = (((px >> 16) & 0xFFu) * (((gain_word >> 16) & 0xFFu) + 1u)) >> 8;
	return CpuHdmiScaler::kOpaqueAlphaMask | (c2 << 16) | (c1 << 8) | c0;
}

inline std::uint32_t AddPixelSaturating(std::uint32_t a, std::uint32_t b)
{
	const std::uint32_t c0 = std::min<std::uint32_t>(255u, (a & 0xFFu) + (b & 0xFFu));
	const std::uint32_t c1 = std::min<std::uint32_t>(255u, ((a >> 8) & 0xFFu) + ((b >> 8) & 0xFFu));
	const std::uint32_t c2 = std::min<std::uint32_t>(255u, ((a >> 16) & 0xFFu) + ((b >> 16) & 0xFFu));
	return CpuHdmiScaler::kOpaqueAlphaMask | (c2 << 16) | (c1 << 8) | c0;
}

#if defined(__aarch64__)
inline uint8x16_t NeonScaleBytes(uint8x16_t pixels, uint8x16_t gain)
{
	const uint16x8_t lo = vaddw_u8(vmull_u8(vget_low_u8(pixels), vget_low_u8(gain)), vget_low_u8(pixels));
	const uint16x8_t hi = vaddw_u8(vmull_u8(vget_high_u8(pixels), vget_high_u8(gain)), vget_high_u8(pixels));
	return vcombine_u8(vshrn_n_u16(lo, 8), vshrn_n_u16(hi, 8));
}
#endif

void ApplyCrtMaskRow(const std::uint32_t* scaled, std::uint8_t scan_gain,
	const std::uint32_t* mask, bool apply_mask, std::uint32_t* out, unsigned count)
{
	unsigned x = 0;
#if defined(__aarch64__)
	const uint8x16_t scan_v = vdupq_n_u8(scan_gain);
	const uint32x4_t alpha_mask = vdupq_n_u32(CpuHdmiScaler::kOpaqueAlphaMask);
	for (; x + 4 <= count; x += 4) {
		uint8x16_t v = vld1q_u8(reinterpret_cast<const std::uint8_t*>(scaled + x));
		if (apply_mask) {
			const uint8x16_t m = vld1q_u8(reinterpret_cast<const std::uint8_t*>(mask + x));
			v = NeonScaleBytes(v, m);
		}
		if (scan_gain != 255u) v = NeonScaleBytes(v, scan_v);
		vst1q_u32(out + x, vorrq_u32(vreinterpretq_u32_u8(v), alpha_mask));
	}
#endif
	const std::uint32_t scan_word = PackRgbGain(scan_gain, scan_gain, scan_gain);
	for (; x < count; ++x) {
		std::uint32_t px = scaled[x] | CpuHdmiScaler::kOpaqueAlphaMask;
		if (apply_mask) px = ScalePixelBytesScalar(px, mask[x]);
		if (scan_gain != 255u) px = ScalePixelBytesScalar(px, scan_word);
		out[x] = px;
	}
}

void ExtractBrightRow(const std::uint32_t* scaled, std::uint32_t* bright)
{
	unsigned bx = 0;
#if defined(__aarch64__)
	const uint8x8_t thresh = vdup_n_u8(kCrtBloomThreshold);
	for (; bx + 4 <= CpuHdmiScaler::kBloomWidth; bx += 4) {
		const uint8x16x4_t px = vld4q_u8(reinterpret_cast<const std::uint8_t*>(scaled + bx * 4));
		auto block_bright = [&](uint8x16_t ch) -> uint8x8_t {
			const uint32x4_t sum32 = vpaddlq_u16(vpaddlq_u8(ch));
			const uint16x4_t avg16 = vmovn_u32(vshrq_n_u32(sum32, 2));
			const uint8x8_t avg8 = vmovn_u16(vcombine_u16(avg16, avg16));
			const uint8x8_t diff = vqsub_u8(avg8, thresh);
			return vqadd_u8(diff, vshr_n_u8(diff, 1));
		};
		uint8x8x4_t out4;
		out4.val[0] = block_bright(px.val[0]);
		out4.val[1] = block_bright(px.val[1]);
		out4.val[2] = block_bright(px.val[2]);
		out4.val[3] = vdup_n_u8(0u);
		// Store lower 4 pixels cleanly via lane extraction or 16-byte zip:
		// vst4_u8 writes 8 BGRA pixels (32 bytes), so pack lower 4 into uint32x4_t:
		const uint8x8_t bg_lo = vzip1_u8(out4.val[0], out4.val[1]);
		const uint8x8_t ra_lo = vzip1_u8(out4.val[2], out4.val[3]);
		const uint16x4x2_t bgra = vzip_u16(vreinterpret_u16_u8(bg_lo), vreinterpret_u16_u8(ra_lo));
		vst1_u32(bright + bx, vreinterpret_u32_u16(bgra.val[0]));
		vst1_u32(bright + bx + 2, vreinterpret_u32_u16(bgra.val[1]));
	}
#endif
	for (; bx < CpuHdmiScaler::kBloomWidth; ++bx) {
		const std::uint32_t* p = scaled + bx * 4;
		std::uint32_t packed = 0;
		for (unsigned shift = 0; shift <= 16; shift += 8) {
			const unsigned avg = (((p[0] >> shift) & 0xFFu) + ((p[1] >> shift) & 0xFFu) +
				((p[2] >> shift) & 0xFFu) + ((p[3] >> shift) & 0xFFu)) >> 2;
			const unsigned diff = avg > kCrtBloomThreshold ? (avg - kCrtBloomThreshold) : 0u;
			const unsigned val = std::min<unsigned>(255u, diff + (diff >> 1));
			packed |= (val << shift);
		}
		bright[bx] = packed;
	}
}

void BlurBloomHoriz(const std::uint32_t* bright, std::uint32_t* out_h)
{
	auto tap = [bright](int idx) -> std::uint32_t {
		if (idx < 0) return bright[0];
		if (idx >= static_cast<int>(CpuHdmiScaler::kBloomWidth))
			return bright[CpuHdmiScaler::kBloomWidth - 1];
		return bright[idx];
	};
	int bx = 0;
	for (; bx < 2; ++bx) {
		const std::uint32_t b0 = tap(bx - 2), b1 = tap(bx - 1), b2 = tap(bx),
			b3 = tap(bx + 1), b4 = tap(bx + 2);
		std::uint32_t packed = 0;
		for (unsigned s = 0; s <= 16; s += 8) {
			const unsigned sum = ((b0 >> s) & 0xFFu) + 4u * ((b1 >> s) & 0xFFu) +
				6u * ((b2 >> s) & 0xFFu) + 4u * ((b3 >> s) & 0xFFu) + ((b4 >> s) & 0xFFu);
			packed |= (((sum + 8u) >> 4) << s);
		}
		out_h[bx] = packed;
	}
#if defined(__aarch64__)
	for (; bx + 4 <= static_cast<int>(CpuHdmiScaler::kBloomWidth) - 2; bx += 4) {
		const uint8x16_t vm2 = vld1q_u8(reinterpret_cast<const std::uint8_t*>(bright + bx - 2));
		const uint8x16_t vm1 = vld1q_u8(reinterpret_cast<const std::uint8_t*>(bright + bx - 1));
		const uint8x16_t vc = vld1q_u8(reinterpret_cast<const std::uint8_t*>(bright + bx + 0));
		const uint8x16_t vp1 = vld1q_u8(reinterpret_cast<const std::uint8_t*>(bright + bx + 1));
		const uint8x16_t vp2 = vld1q_u8(reinterpret_cast<const std::uint8_t*>(bright + bx + 2));
		const uint16x8_t lo = vmlaq_n_u16(
			vmlaq_n_u16(vaddl_u8(vget_low_u8(vm2), vget_low_u8(vp2)),
				vaddl_u8(vget_low_u8(vm1), vget_low_u8(vp1)), 4),
			vmovl_u8(vget_low_u8(vc)), 6);
		const uint16x8_t hi = vmlaq_n_u16(
			vmlaq_n_u16(vaddl_u8(vget_high_u8(vm2), vget_high_u8(vp2)),
				vaddl_u8(vget_high_u8(vm1), vget_high_u8(vp1)), 4),
			vmovl_u8(vget_high_u8(vc)), 6);
		const uint8x16_t res = vcombine_u8(vrshrn_n_u16(lo, 4), vrshrn_n_u16(hi, 4));
		vst1q_u8(reinterpret_cast<std::uint8_t*>(out_h + bx), res);
	}
#endif
	for (; bx < static_cast<int>(CpuHdmiScaler::kBloomWidth); ++bx) {
		const std::uint32_t b0 = tap(bx - 2), b1 = tap(bx - 1), b2 = tap(bx),
			b3 = tap(bx + 1), b4 = tap(bx + 2);
		std::uint32_t packed = 0;
		for (unsigned s = 0; s <= 16; s += 8) {
			const unsigned sum = ((b0 >> s) & 0xFFu) + 4u * ((b1 >> s) & 0xFFu) +
				6u * ((b2 >> s) & 0xFFu) + 4u * ((b3 >> s) & 0xFFu) + ((b4 >> s) & 0xFFu);
			packed |= (((sum + 8u) >> 4) << s);
		}
		out_h[bx] = packed;
	}
}

void ApplyCrtMaskAndBloomRow(const std::uint32_t* scaled, std::uint8_t scan_gain,
	const std::uint32_t* mask,
	const std::uint32_t* h0, const std::uint32_t* h1, const std::uint32_t* h2,
	const std::uint32_t* h3, const std::uint32_t* h4, std::uint32_t* out)
{
	unsigned bx = 0;
#if defined(__aarch64__)
	const uint8x16_t scan_v = vdupq_n_u8(scan_gain);
	const uint32x4_t alpha_mask = vdupq_n_u32(CpuHdmiScaler::kOpaqueAlphaMask);
	const uint8x8_t strength_v = vdup_n_u8(kCrtBloomStrength);
	const bool apply_scan = (scan_gain != 255u);
	for (; bx + 4 <= CpuHdmiScaler::kBloomWidth; bx += 4) {
		const uint8x16_t hm2 = vld1q_u8(reinterpret_cast<const std::uint8_t*>(h0 + bx));
		const uint8x16_t hm1 = vld1q_u8(reinterpret_cast<const std::uint8_t*>(h1 + bx));
		const uint8x16_t hc = vld1q_u8(reinterpret_cast<const std::uint8_t*>(h2 + bx));
		const uint8x16_t hp1 = vld1q_u8(reinterpret_cast<const std::uint8_t*>(h3 + bx));
		const uint8x16_t hp2 = vld1q_u8(reinterpret_cast<const std::uint8_t*>(h4 + bx));

		const uint16x8_t sum_lo = vmlaq_n_u16(
			vmlaq_n_u16(vaddl_u8(vget_low_u8(hm2), vget_low_u8(hp2)),
				vaddl_u8(vget_low_u8(hm1), vget_low_u8(hp1)), 4),
			vmovl_u8(vget_low_u8(hc)), 6);
		const uint16x8_t sum_hi = vmlaq_n_u16(
			vmlaq_n_u16(vaddl_u8(vget_high_u8(hm2), vget_high_u8(hp2)),
				vaddl_u8(vget_high_u8(hm1), vget_high_u8(hp1)), 4),
			vmovl_u8(vget_high_u8(hc)), 6);
		const uint8x8_t vb_lo = vrshrn_n_u16(sum_lo, 4);
		const uint8x8_t vb_hi = vrshrn_n_u16(sum_hi, 4);
		const uint8x8_t hl_lo = vrshrn_n_u16(vmull_u8(vb_lo, strength_v), 8);
		const uint8x8_t hl_hi = vrshrn_n_u16(vmull_u8(vb_hi, strength_v), 8);
		const uint32x4_t halo4 = vreinterpretq_u32_u8(vcombine_u8(hl_lo, hl_hi));

		auto emit_block = [&](unsigned x, uint32x4_t halo_vec) {
			const uint8x16_t p = vld1q_u8(reinterpret_cast<const std::uint8_t*>(scaled + x));
			const uint8x16_t m = vld1q_u8(reinterpret_cast<const std::uint8_t*>(mask + x));
			uint8x16_t base = NeonScaleBytes(p, m);
			if (apply_scan) base = NeonScaleBytes(base, scan_v);
			const uint8x16_t lit = vqaddq_u8(base, vreinterpretq_u8_u32(halo_vec));
			vst1q_u32(out + x, vorrq_u32(vreinterpretq_u32_u8(lit), alpha_mask));
		};
		emit_block((bx + 0u) * 4u, vdupq_laneq_u32(halo4, 0));
		emit_block((bx + 1u) * 4u, vdupq_laneq_u32(halo4, 1));
		emit_block((bx + 2u) * 4u, vdupq_laneq_u32(halo4, 2));
		emit_block((bx + 3u) * 4u, vdupq_laneq_u32(halo4, 3));
	}
#endif
	const std::uint32_t scan_word = PackRgbGain(scan_gain, scan_gain, scan_gain);
	for (; bx < CpuHdmiScaler::kBloomWidth; ++bx) {
		const std::uint32_t t0 = h0[bx], t1 = h1[bx], t2 = h2[bx], t3 = h3[bx], t4 = h4[bx];
		std::uint32_t halo = 0;
		for (unsigned s = 0; s <= 16; s += 8) {
			const unsigned sum = ((t0 >> s) & 0xFFu) + 4u * ((t1 >> s) & 0xFFu) +
				6u * ((t2 >> s) & 0xFFu) + 4u * ((t3 >> s) & 0xFFu) + ((t4 >> s) & 0xFFu);
			const unsigned vblur = (sum + 8u) >> 4;
			const unsigned hval = (vblur * kCrtBloomStrength + 128u) >> 8;
			halo |= (hval << s);
		}
		const unsigned x = bx * 4;
		for (unsigned k = 0; k < 4; ++k) {
			std::uint32_t px = ScalePixelBytesScalar(scaled[x + k], mask[x + k]);
			if (scan_gain != 255u) px = ScalePixelBytesScalar(px, scan_word);
			out[x + k] = AddPixelSaturating(px, halo);
		}
	}
}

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
	SourceRowsForBand(src_h, mode, CpuHdmiCrtMode::none, oy_begin, oy_end, sy_begin, sy_end);
}

void CpuHdmiScaler::SourceRowsForBand(unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
	unsigned oy_begin, unsigned oy_end, unsigned* sy_begin, unsigned* sy_end)
{
	if (!sy_begin || !sy_end) return;
	const unsigned clamped_end = std::min(oy_end, kPictureHeight);
	if (oy_begin >= clamped_end) {
		*sy_begin = 0;
		*sy_end = 0;
		return;
	}
	const unsigned halo = (crt == CpuHdmiCrtMode::crt_full) ? kBloomRadiusY : 0u;
	const unsigned eff_begin = (oy_begin >= halo) ? (oy_begin - halo) : 0u;
	const unsigned eff_end = std::min(kPictureHeight, clamped_end + halo);
	const unsigned h = std::max(1u, std::min(src_h, kMaxSourceHeight));
	std::uint16_t first_i0 = 0, first_i1 = 0, first_w = 0;
	std::uint16_t last_i0 = 0, last_i1 = 0, last_w = 0;
	ComputeAxisSample(eff_begin, h, kPictureHeight, mode, &first_i0, &first_i1, &first_w);
	ComputeAxisSample(eff_end - 1u, h, kPictureHeight, mode, &last_i0, &last_i1, &last_w);
	*sy_begin = first_i0;
	*sy_end = ((last_w == 0 || last_i0 == last_i1) ? last_i0 : last_i1) + 1u;
}

void CpuHdmiScaler::EnsureLuts(unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt)
{
	if (cached_w_ != src_w || cached_h_ != src_h || cached_mode_ != mode) {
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

	if (!crt_luts_valid_ || cached_crt_h_ != src_h || cached_crt_ != crt) {
		crt_luts_valid_ = true;
		cached_crt_h_ = src_h;
		cached_crt_ = crt;
		if (crt == CpuHdmiCrtMode::none) return;

		for (unsigned oy = 0; oy < kPictureHeight; ++oy)
			scan_gain_[oy] = ComputeScanlineGain(oy, src_h);

		if (crt == CpuHdmiCrtMode::scanlines) {
			for (unsigned ox = 0; ox < kPictureWidth; ++ox) {
				mask_row_[0][ox] = 0xFFFFFFFFu;
				mask_row_[1][ox] = 0xFFFFFFFFu;
			}
		} else if (crt == CpuHdmiCrtMode::shadow_mask) {
			const std::uint32_t triad_even[3] = {
				PackRgbGain(255, 192, 192), PackRgbGain(192, 255, 192), PackRgbGain(192, 192, 255)
			};
			const std::uint32_t triad_odd[3] = {
				PackRgbGain(240, 180, 180), PackRgbGain(180, 240, 180), PackRgbGain(180, 180, 240)
			};
			for (unsigned ox = 0; ox < kPictureWidth; ++ox) {
				mask_row_[0][ox] = triad_even[ox % 3];
				mask_row_[1][ox] = triad_odd[(ox + 1u) % 3];
			}
		} else {
			const std::uint32_t triad[3] = {
				PackRgbGain(255, 196, 196), PackRgbGain(196, 255, 196), PackRgbGain(196, 196, 255)
			};
			for (unsigned ox = 0; ox < kPictureWidth; ++ox) {
				mask_row_[0][ox] = triad[ox % 3];
				mask_row_[1][ox] = triad[ox % 3];
			}
		}
	}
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

void CpuHdmiScaler::ScaleOutputRowUnmasked(const volatile std::uint32_t* src,
	unsigned src_stride_words, unsigned src_w, CpuHdmiScaleMode mode, unsigned oy,
	unsigned h_slot_sy[2], unsigned* prev_single_sy, std::uint32_t* dst_960)
{
	auto ensure_horiz = [&](unsigned sy) -> const std::uint32_t* {
		const unsigned slot = sy & 1u;
		if (h_slot_sy[slot] != sy) {
			LoadCaptureRow(src + static_cast<std::size_t>(sy) * src_stride_words, src_row_, src_w);
			ScaleHorizRow(src_row_, h_row_[slot], mode);
			h_slot_sy[slot] = sy;
		}
		return h_row_[slot];
	};
	const unsigned y0 = y_idx0_[oy];
	const unsigned y1 = y_idx1_[oy];
	const std::uint16_t yw = y_w_[oy];
	if (yw == 0 || y0 == y1) {
		if (*prev_single_sy != y0 || dst_960 != scaled_row_) {
			const std::uint32_t* h0 = ensure_horiz(y0);
			std::memcpy(dst_960, h0, kPictureWidth * sizeof(std::uint32_t));
			if (dst_960 == scaled_row_) *prev_single_sy = y0;
		}
	} else {
		const std::uint32_t* h0 = ensure_horiz(y0);
		const std::uint32_t* h1 = ensure_horiz(y1);
		BlendVerticalRow(h0, h1, yw, dst_960, kPictureWidth);
		if (dst_960 == scaled_row_) *prev_single_sy = ~0u;
	}
}

void CpuHdmiScaler::ScaleFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode,
	std::uint32_t* dst, unsigned dst_stride_words)
{
	ScaleBand(src, src_stride_words, src_w, src_h, mode, CpuHdmiCrtMode::none,
		dst, dst_stride_words, 0, kPictureHeight);
}

void CpuHdmiScaler::ScaleFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
	std::uint32_t* dst, unsigned dst_stride_words)
{
	ScaleBand(src, src_stride_words, src_w, src_h, mode, crt,
		dst, dst_stride_words, 0, kPictureHeight);
}

void CpuHdmiScaler::ScaleBand(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode,
	std::uint32_t* dst, unsigned dst_stride_words,
	unsigned oy_begin, unsigned oy_end)
{
	ScaleBand(src, src_stride_words, src_w, src_h, mode, CpuHdmiCrtMode::none,
		dst, dst_stride_words, oy_begin, oy_end);
}

void CpuHdmiScaler::ScaleBand(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
	std::uint32_t* dst, unsigned dst_stride_words,
	unsigned oy_begin, unsigned oy_end)
{
	const unsigned clamped_end = std::min(oy_end, kPictureHeight);
	if (oy_begin >= clamped_end) return;

	const unsigned w = std::max(1u, std::min(src_w, kMaxSourceWidth));
	const unsigned h = std::max(1u, std::min(src_h, kMaxSourceHeight));
	EnsureLuts(w, h, mode, crt);

	unsigned h_slot_sy[2] = {~0u, ~0u};
	unsigned prev_single_sy = ~0u;

	if (crt == CpuHdmiCrtMode::crt_full) {
		unsigned next_r = (oy_begin >= kBloomRadiusY) ? (oy_begin - kBloomRadiusY) : 0u;
		unsigned last_bloom_sy = ~0u;
		unsigned last_bloom_ring = 0u;
		for (unsigned oy = oy_begin; oy < clamped_end; ++oy) {
			const unsigned need_r = std::min(kPictureHeight - 1u, oy + kBloomRadiusY);
			while (next_r <= need_r) {
				const unsigned ring_idx = next_r % kBloomRingRows;
				const unsigned y0 = y_idx0_[next_r];
				const unsigned y1 = y_idx1_[next_r];
				const std::uint16_t yw = y_w_[next_r];
				const bool single_row = (yw == 0 || y0 == y1);
				if (ring_idx == last_bloom_ring) last_bloom_sy = ~0u;
				if (single_row && y0 == last_bloom_sy) {
					std::memcpy(scaled_ring_[ring_idx], scaled_ring_[last_bloom_ring],
						kPictureWidth * sizeof(std::uint32_t));
					std::memcpy(bloom_h_ring_[ring_idx], bloom_h_ring_[last_bloom_ring],
						kBloomWidth * sizeof(std::uint32_t));
				} else {
					ScaleOutputRowUnmasked(src, src_stride_words, w, mode, next_r,
						h_slot_sy, &prev_single_sy, scaled_ring_[ring_idx]);
					ExtractBrightRow(scaled_ring_[ring_idx], bloom_bright_);
					BlurBloomHoriz(bloom_bright_, bloom_h_ring_[ring_idx]);
				}
				last_bloom_sy = single_row ? y0 : ~0u;
				last_bloom_ring = ring_idx;
				++next_r;
			}
			const unsigned r0 = (oy >= 4u) ? (oy - 4u) : 0u;
			const unsigned r1 = (oy >= 2u) ? (oy - 2u) : 0u;
			const unsigned r2 = oy;
			const unsigned r3 = std::min(kPictureHeight - 1u, oy + 2u);
			const unsigned r4 = std::min(kPictureHeight - 1u, oy + 4u);
			ApplyCrtMaskAndBloomRow(
				scaled_ring_[oy % kBloomRingRows], scan_gain_[oy], mask_row_[oy & 1u],
				bloom_h_ring_[r0 % kBloomRingRows], bloom_h_ring_[r1 % kBloomRingRows],
				bloom_h_ring_[r2 % kBloomRingRows], bloom_h_ring_[r3 % kBloomRingRows],
				bloom_h_ring_[r4 % kBloomRingRows], out_row_ + kPictureLeft);
			StoreScanoutRow(out_row_, dst + static_cast<std::size_t>(oy) * dst_stride_words, kOutWidth);
		}
		return;
	}

	const bool apply_mask = (crt == CpuHdmiCrtMode::grille || crt == CpuHdmiCrtMode::shadow_mask);
	for (unsigned oy = oy_begin; oy < clamped_end; ++oy) {
		if (crt == CpuHdmiCrtMode::none) {
			ScaleOutputRowUnmasked(src, src_stride_words, w, mode, oy,
				h_slot_sy, &prev_single_sy, out_row_ + kPictureLeft);
		} else {
			ScaleOutputRowUnmasked(src, src_stride_words, w, mode, oy,
				h_slot_sy, &prev_single_sy, scaled_row_);
			ApplyCrtMaskRow(scaled_row_, scan_gain_[oy], mask_row_[oy & 1u],
				apply_mask, out_row_ + kPictureLeft, kPictureWidth);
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
	normalized.stripes = std::max<std::uint32_t>(1, std::min<std::uint32_t>(16, request.stripes));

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
		status_.mode = normalized.mode;
		status_.stripes = normalized.stripes;
		status_.crt = normalized.crt;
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
		status_.mode = normalized.mode;
		status_.stripes = normalized.stripes;
		status_.crt = normalized.crt;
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

namespace {

bool IsBeamHazard(std::uint32_t est_v, unsigned oy_begin, unsigned oy_end)
{
	constexpr std::uint32_t kBeamGuardAhead = 16u;
	constexpr std::uint32_t kBeamGuardBehind = 4u;
	// The scanout reader prefetches the top lines during vertical blank (v=720..749).
	if (est_v >= CpuHdmiScaler::kPictureHeight) return oy_begin < kBeamGuardAhead;
	return (est_v + kBeamGuardAhead >= oy_begin) && (est_v <= oy_end + kBeamGuardBehind);
}

std::int32_t BeamSafetyMargin(std::uint32_t est_v, unsigned oy_begin, unsigned oy_end)
{
	if (est_v >= kRasterTotalLines) est_v %= kRasterTotalLines;
	if (est_v >= CpuHdmiScaler::kPictureHeight) {
		if (oy_begin < 16u) return 0;
		return static_cast<std::int32_t>((kRasterTotalLines - est_v) + oy_begin);
	}
	if (est_v < oy_begin)
		return static_cast<std::int32_t>(oy_begin - est_v);
	if (est_v > oy_end) {
		const std::int32_t behind = static_cast<std::int32_t>(est_v - oy_end);
		const std::int32_t ahead_next = static_cast<std::int32_t>((kRasterTotalLines - est_v) + oy_begin);
		return std::min(behind, ahead_next);
	}
	return 0;
}

} // namespace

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
	RasterEstimator raster;
	std::uint32_t last_presented = 0;
	bool has_prev_displayed = false;
	std::uint64_t prev_displayed_ns = 0;
	bool has_active_slot = false;
	std::uint8_t active_slot = 0;
	bool has_margin_sample = false;
	std::int32_t min_beam_margin = 0;
	bool has_poll_underflow_base = false;
	std::uint32_t last_poll_underflows = 0;
	std::uint64_t beam_frames_since_poll = 0;
	std::uint64_t last_scanout_poll_ns = 0;
	std::string failure_message;

	const std::uint32_t spin_sleep_us = std::min<std::uint32_t>(request.poll_us, 50u);
	std::uint64_t wait_start = NowNs();

	while (!stop_requested_.load(std::memory_order_acquire)) {
		bool seen_progress = false;
		CapturedFrame frame;
		const bool found = (request.mode == CpuHdmiDeliveryMode::frame)
			? ChooseNewestFrame(mapping, initial.data(), last_presented, &frame)
			: ChooseStripeCandidate(mapping, initial.data(), last_presented, &seen_progress, &frame);

		(void)raster.Update(mapping.capture_trailers[0], NowNs());
		if (!seen_progress) {
			for (unsigned i = 0; i < kCaptureSlotCount; ++i) {
				if (ReadCaptureProgress(mapping.capture_trailers[i]).valid) {
					seen_progress = true;
					break;
				}
			}
		}
		if (seen_progress || raster.active) {
			std::lock_guard<std::mutex> lock(mutex_);
			if (seen_progress) status_.hardware_stripe_progress = true;
			if (raster.active) {
				status_.hardware_raster_beacon = true;
				status_.last_raster_v = raster.last_raw_v;
			}
		}

		if (!found) {
			std::this_thread::sleep_for(std::chrono::microseconds(request.poll_us));
			continue;
		}
		const std::uint64_t cap_seen_ns = NowNs();

		// Probe raster beacon on first beam frame if needed.
		const bool use_beam_direct =
			(request.mode == CpuHdmiDeliveryMode::beam) && has_active_slot && raster.active;

		std::uint8_t target_slot = 0;
		if (use_beam_direct) {
			target_slot = active_slot;
		} else {
			const Error slot_err = backend_->BackSlot(&target_slot);
			if (!slot_err.ok()) {
				failure_message = slot_err.message;
				break;
			}
			if (target_slot >= kScanoutSlotCount) {
				failure_message = "invalid scanout back slot";
				break;
			}
		}

		if (request.mode == CpuHdmiDeliveryMode::frame) {
			scaler.ScaleFrame(mapping.capture_slots[frame.slot_index],
				CpuHdmiScaler::kCaptureStrideWords, frame.width, frame.height,
				request.scale, request.crt, mapping.scanout_slots[target_slot],
				CpuHdmiScaler::kOutStrideWords);
			WindowWriteFence();

			if (LoadTrailerSequence(mapping.capture_trailers[frame.slot_index]) != frame.sequence) {
				std::lock_guard<std::mutex> lock(mutex_);
				++status_.slot_races;
				continue;
			}

			const std::uint64_t after_scale_ns = NowNs();
			if (stop_requested_.load(std::memory_order_acquire)) break;

			MenuDisplayInfo info;
			const Error present_err = backend_->Present(target_slot, request.poll_us, &info);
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
			continue;
		}

		// Mode 2 (stripe) and Mode 3 (beam) render in S partitions of 720p output.
		const unsigned stripes = request.stripes;
		const volatile std::uint32_t* cap_trailer = mapping.capture_trailers[frame.slot_index];
		bool frame_raced = false;
		std::uint64_t total_scale_ns = 0;

		if (use_beam_direct) {
			struct BeamStripeState {
				unsigned oy_begin = 0;
				unsigned oy_end = 0;
				unsigned sy_begin = 0;
				unsigned sy_end = 0;
				bool ready = false;
				std::uint64_t ready_ns = 0;
				bool beam_waited = false;
				std::uint64_t beam_wait_start_ns = 0;
			};
			BeamStripeState plan[16];
			for (unsigned s = 0; s < stripes; ++s) {
				plan[s].oy_begin = (s * CpuHdmiScaler::kPictureHeight) / stripes;
				plan[s].oy_end = ((s + 1u) * CpuHdmiScaler::kPictureHeight) / stripes;
				CpuHdmiScaler::SourceRowsForBand(frame.height, request.scale, request.crt,
					plan[s].oy_begin, plan[s].oy_end, &plan[s].sy_begin, &plan[s].sy_end);
			}
			std::uint32_t remaining_mask = (1u << stripes) - 1u;
			bool stripe_wait_active = false;
			std::uint64_t stripe_wait_start_ns = 0;

			while (remaining_mask != 0 && !stop_requested_.load(std::memory_order_acquire)) {
				const std::uint32_t commit = LoadTrailerSequence(cap_trailer);
				if (commit == frame.sequence && cap_trailer[4] == kCaptureMagic) {
					frame.in_progress = false;
					frame.write_line = frame.height;
				} else {
					const CaptureProgress prog = ReadCaptureProgress(cap_trailer);
					if (!prog.valid || !prog.frame_valid || prog.token != frame.sequence ||
						prog.width != frame.width || prog.height != frame.height) {
						frame_raced = true;
						break;
					}
					frame.write_line = prog.write_line;
				}

				const std::uint64_t now_ns = NowNs();
				const std::uint32_t est_v = raster.Update(mapping.capture_trailers[0], now_ns);
				int chosen = -1;
				bool any_ready = false;
				for (unsigned s = 0; s < stripes; ++s) {
					if ((remaining_mask & (1u << s)) == 0) continue;
					BeamStripeState& st = plan[s];
					if (!st.ready && (!frame.in_progress || frame.write_line >= st.sy_end)) {
						st.ready = true;
						st.ready_ns = now_ns;
					}
					if (!st.ready) continue;
					any_ready = true;
					if (chosen < 0) {
						const bool hazard =
							raster.active && IsBeamHazard(est_v, st.oy_begin, st.oy_end);
						const bool timed_out = st.beam_waited &&
							(now_ns >= st.beam_wait_start_ns) &&
							(now_ns - st.beam_wait_start_ns >= kBeamHazardTimeoutNs);
						if (!hazard || timed_out) chosen = static_cast<int>(s);
					}
				}

				if (chosen < 0) {
					if (any_ready) {
						if (stripe_wait_active) {
							stripe_wait_active = false;
							std::lock_guard<std::mutex> lock(mutex_);
							RecordStage(&status_.stripe_wait,
								now_ns >= stripe_wait_start_ns ? now_ns - stripe_wait_start_ns : 0);
						}
						unsigned newly_waited = 0;
						for (unsigned s = 0; s < stripes; ++s) {
							if ((remaining_mask & (1u << s)) == 0) continue;
							BeamStripeState& st = plan[s];
							if (st.ready && !st.beam_waited) {
								st.beam_waited = true;
								st.beam_wait_start_ns = now_ns;
								++newly_waited;
							}
						}
						if (newly_waited > 0) {
							std::lock_guard<std::mutex> lock(mutex_);
							status_.beam_waits += newly_waited;
						}
					} else if (!stripe_wait_active) {
						stripe_wait_active = true;
						stripe_wait_start_ns = now_ns;
					}
					std::this_thread::sleep_for(std::chrono::microseconds(spin_sleep_us));
					continue;
				}

				BeamStripeState& st = plan[static_cast<unsigned>(chosen)];
				if (stripe_wait_active) {
					stripe_wait_active = false;
					std::lock_guard<std::mutex> lock(mutex_);
					RecordStage(&status_.stripe_wait,
						now_ns >= stripe_wait_start_ns ? now_ns - stripe_wait_start_ns : 0);
				}
				if (st.beam_waited) {
					std::lock_guard<std::mutex> lock(mutex_);
					RecordStage(&status_.beam_wait,
						now_ns >= st.beam_wait_start_ns ? now_ns - st.beam_wait_start_ns : 0);
				}
				if (raster.active) {
					const std::int32_t margin = BeamSafetyMargin(est_v, st.oy_begin, st.oy_end);
					if (!has_margin_sample || margin < min_beam_margin) {
						has_margin_sample = true;
						min_beam_margin = margin;
					}
				}

				const std::uint64_t scale_s0 = NowNs();
				scaler.ScaleBand(mapping.capture_slots[frame.slot_index],
					CpuHdmiScaler::kCaptureStrideWords, frame.width, frame.height,
					request.scale, request.crt, mapping.scanout_slots[target_slot],
					CpuHdmiScaler::kOutStrideWords, st.oy_begin, st.oy_end);
				WindowWriteFence();
				const std::uint64_t scale_s1 = NowNs();
				total_scale_ns += (scale_s1 >= scale_s0) ? (scale_s1 - scale_s0) : 0;

				const std::uint32_t after_commit = LoadTrailerSequence(cap_trailer);
				if (after_commit != frame.sequence) {
					const CaptureProgress after_prog = ReadCaptureProgress(cap_trailer);
					if (!after_prog.valid || !after_prog.frame_valid || after_prog.token != frame.sequence) {
						frame_raced = true;
						break;
					}
				}

				remaining_mask &= ~(1u << static_cast<unsigned>(chosen));
				std::lock_guard<std::mutex> lock(mutex_);
				++status_.stripes_rendered;
				RecordStage(&status_.stripe_to_scanout,
					scale_s1 >= st.ready_ns ? scale_s1 - st.ready_ns : 0);
				if (has_margin_sample) status_.min_beam_margin_lines = min_beam_margin;
				if (raster.active) {
					status_.hardware_raster_beacon = true;
					status_.last_raster_v = raster.last_raw_v;
				}
			}
		} else {
			for (unsigned s = 0; s < stripes; ++s) {
				const unsigned oy_begin = (s * CpuHdmiScaler::kPictureHeight) / stripes;
				const unsigned oy_end = ((s + 1u) * CpuHdmiScaler::kPictureHeight) / stripes;
				unsigned sy_begin = 0, sy_end = 0;
				CpuHdmiScaler::SourceRowsForBand(frame.height, request.scale, request.crt,
					oy_begin, oy_end, &sy_begin, &sy_end);

				// Wait for the capture writer to finish the required source rows for this stripe.
				const std::uint64_t sw_start_ns = NowNs();
				bool stripe_waited = false;
				while (!stop_requested_.load(std::memory_order_acquire)) {
					const std::uint32_t commit = LoadTrailerSequence(cap_trailer);
					if (commit == frame.sequence && cap_trailer[4] == kCaptureMagic) {
						frame.in_progress = false;
						frame.write_line = frame.height;
						break;
					}
					const CaptureProgress prog = ReadCaptureProgress(cap_trailer);
					if (!prog.valid || !prog.frame_valid || prog.token != frame.sequence ||
						prog.width != frame.width || prog.height != frame.height) {
						frame_raced = true;
						break;
					}
					if (prog.write_line >= sy_end) break;
					stripe_waited = true;
					std::this_thread::sleep_for(std::chrono::microseconds(spin_sleep_us));
				}
				if (frame_raced || stop_requested_.load(std::memory_order_acquire)) break;

				const std::uint64_t stripe_ready_ns = NowNs();
				if (stripe_waited) {
					std::lock_guard<std::mutex> lock(mutex_);
					RecordStage(&status_.stripe_wait,
						stripe_ready_ns >= sw_start_ns ? stripe_ready_ns - sw_start_ns : 0);
				}

				const std::uint64_t scale_s0 = NowNs();
				scaler.ScaleBand(mapping.capture_slots[frame.slot_index],
					CpuHdmiScaler::kCaptureStrideWords, frame.width, frame.height,
					request.scale, request.crt, mapping.scanout_slots[target_slot],
					CpuHdmiScaler::kOutStrideWords, oy_begin, oy_end);
				WindowWriteFence();
				const std::uint64_t scale_s1 = NowNs();
				total_scale_ns += (scale_s1 >= scale_s0) ? (scale_s1 - scale_s0) : 0;

				// Verify capture slot was not overwritten mid-stripe.
				const std::uint32_t after_commit = LoadTrailerSequence(cap_trailer);
				if (after_commit != frame.sequence) {
					const CaptureProgress after_prog = ReadCaptureProgress(cap_trailer);
					if (!after_prog.valid || !after_prog.frame_valid || after_prog.token != frame.sequence) {
						frame_raced = true;
						break;
					}
				}

				std::lock_guard<std::mutex> lock(mutex_);
				++status_.stripes_rendered;
				RecordStage(&status_.stripe_to_scanout,
					scale_s1 >= stripe_ready_ns ? scale_s1 - stripe_ready_ns : 0);
				if (raster.active) {
					status_.hardware_raster_beacon = true;
					status_.last_raster_v = raster.last_raw_v;
				}
			}
		}

		if (stop_requested_.load(std::memory_order_acquire)) break;
		if (frame_raced) {
			std::lock_guard<std::mutex> lock(mutex_);
			++status_.slot_races;
			continue;
		}

		// Ensure the capture frame committed cleanly without getting stomped before Present/done.
		if (!use_beam_direct) {
			while (!stop_requested_.load(std::memory_order_acquire)) {
				const std::uint32_t commit = LoadTrailerSequence(cap_trailer);
				if (commit == frame.sequence && cap_trailer[4] == kCaptureMagic) break;
				const CaptureProgress prog = ReadCaptureProgress(cap_trailer);
				if (!prog.valid || !prog.frame_valid || prog.token != frame.sequence) {
					frame_raced = true;
					break;
				}
				std::this_thread::sleep_for(std::chrono::microseconds(spin_sleep_us));
			}
			if (stop_requested_.load(std::memory_order_acquire)) break;
			if (frame_raced) {
				std::lock_guard<std::mutex> lock(mutex_);
				++status_.slot_races;
				continue;
			}

			const std::uint64_t after_scale_ns = NowNs();
			MenuDisplayInfo info;
			const Error present_err = backend_->Present(target_slot, request.poll_us, &info);
			const std::uint64_t after_present_ns = NowNs();
			if (!present_err.ok()) {
				failure_message = present_err.message;
				break;
			}
			active_slot = target_slot;
			has_active_slot = true;
			last_scanout_poll_ns = after_present_ns;
			if (request.mode == CpuHdmiDeliveryMode::beam && !has_poll_underflow_base) {
				MenuDisplayInfo init_poll;
				if (backend_->PollScanout(&init_poll).ok()) {
					last_poll_underflows = init_poll.underflows;
					has_poll_underflow_base = true;
				}
			}

			const std::uint64_t dist = (last_presented == 0) ? 1u : SequenceDistance(last_presented, frame.sequence);
			last_presented = frame.sequence;

			std::lock_guard<std::mutex> lock(mutex_);
			RecordStage(&status_.capture_wait, cap_seen_ns >= wait_start ? cap_seen_ns - wait_start : 0);
			RecordStage(&status_.scale_write, total_scale_ns);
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
		} else {
			// Beam-raced direct scanout complete for this frame: periodic health/underflow check.
			const std::uint64_t after_frame_ns = NowNs();
			++beam_frames_since_poll;
			if (beam_frames_since_poll >= 15u ||
				(after_frame_ns >= last_scanout_poll_ns &&
					after_frame_ns - last_scanout_poll_ns >= 250000000ull)) {
				MenuDisplayInfo poll_info;
				const Error poll_err = backend_->PollScanout(&poll_info);
				if (!poll_err.ok()) {
					failure_message = poll_err.message;
					break;
				}
				if (poll_info.displayed_sequence != 0 &&
					(!poll_info.enabled || !poll_info.configured || poll_info.faulted || poll_info.quiesced)) {
					failure_message = "scanout faulted during beam-raced presentation";
					break;
				}
				beam_frames_since_poll = 0;
				last_scanout_poll_ns = after_frame_ns;
				std::uint32_t poll_delta = 0;
				if (has_poll_underflow_base) {
					poll_delta = (poll_info.underflows >= last_poll_underflows)
						? (poll_info.underflows - last_poll_underflows)
						: poll_info.underflows;
				} else {
					poll_delta = poll_info.underflows;
					has_poll_underflow_base = true;
				}
				last_poll_underflows = poll_info.underflows;
				std::lock_guard<std::mutex> lock(mutex_);
				status_.underflows += poll_delta;
				if (poll_info.displayed_sequence != 0)
					status_.last_displayed_sequence = poll_info.displayed_sequence;
			}

			const std::uint64_t dist = (last_presented == 0) ? 1u : SequenceDistance(last_presented, frame.sequence);
			last_presented = frame.sequence;

			std::lock_guard<std::mutex> lock(mutex_);
			RecordStage(&status_.capture_wait, cap_seen_ns >= wait_start ? cap_seen_ns - wait_start : 0);
			RecordStage(&status_.scale_write, total_scale_ns);
			RecordStage(&status_.capture_to_publish, total_scale_ns);
			RecordStage(&status_.capture_to_displayed,
				after_frame_ns >= cap_seen_ns ? after_frame_ns - cap_seen_ns : 0);
			if (has_prev_displayed && after_frame_ns >= prev_displayed_ns)
				RecordStage(&status_.frame_interval, after_frame_ns - prev_displayed_ns);
			has_prev_displayed = true;
			prev_displayed_ns = after_frame_ns;

			++status_.frames_presented;
			status_.source_frames_observed += dist;
			if (dist > 1) status_.source_frames_skipped += dist - 1;
			status_.source_width = frame.width;
			status_.source_height = frame.height;
			status_.last_source_sequence = frame.sequence;
			wait_start = after_frame_ns;
		}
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
