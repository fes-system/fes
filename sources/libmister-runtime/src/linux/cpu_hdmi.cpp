// SPDX-License-Identifier: GPL-3.0-or-later
#include "linux/cpu_hdmi.hpp"
#include "linux/cpu_hdmi_aarch64_asm.hpp"
#include "native/de25_nds_display.hpp"
#include "native/linux/coherent_arena_driver.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_de25_ata_paged.hpp"
#include "native/generated/fes_de25_save_memory.hpp"
#include "native/sha256.hpp"

#include <algorithm>
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <ctime>
#include <iterator>
#include <new>
#include <utility>
#include <vector>

#if defined(__linux__)
#include <cerrno>
#include <fcntl.h>
#include <pthread.h>
#include <sched.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>
#endif

#if defined(__aarch64__)
#include <arm_neon.h>
#endif

namespace mister {

constexpr unsigned CpuHdmiScaler::kMaxSourceWidth;
constexpr unsigned CpuHdmiScaler::kMaxSourceHeight;
constexpr unsigned CpuHdmiScaler::kMaxScaledHeight;
constexpr unsigned CpuHdmiScaler::kCaptureStrideWords;
constexpr unsigned CpuHdmiScaler::kCaptureRgb565StrideWords;
constexpr unsigned CpuHdmiScaler::kCaptureBgr888StrideWords;
constexpr unsigned CpuHdmiScaler::kCaptureIndex8StrideWords;
constexpr std::size_t CpuHdmiScaler::kCapturePaletteByteOffset;
constexpr std::size_t CpuHdmiScaler::kCapturePaletteWordOffset;
constexpr unsigned CpuHdmiScaler::kOutWidth;
constexpr unsigned CpuHdmiScaler::kOutHeight;
constexpr unsigned CpuHdmiScaler::kOutStrideWords;
constexpr unsigned CpuHdmiScaler::kOverlayWidth;
constexpr unsigned CpuHdmiScaler::kOverlayHeight;
constexpr unsigned CpuHdmiScaler::kOverlayStrideWords;
constexpr unsigned CpuHdmiScaler::kOverlaySlotCount;
constexpr std::size_t CpuHdmiScaler::kOverlaySlotBytes;
constexpr std::size_t CpuHdmiScaler::kOverlayViewBytes;
constexpr unsigned CpuHdmiScaler::kPictureLeft;
constexpr unsigned CpuHdmiScaler::kPictureWidth;
constexpr unsigned CpuHdmiScaler::kPictureHeight;
constexpr unsigned CpuHdmiScaler::kMaxRowWidth;
constexpr unsigned CpuHdmiScaler::kMaxBloomWidth;
constexpr unsigned CpuHdmiScaler::kBloomRingRows;
constexpr unsigned CpuHdmiScaler::kBloomRadiusY;
constexpr unsigned CpuHdmiScaler::kMaskedRingRows;
constexpr std::uint32_t CpuHdmiScaler::kOpaqueAlphaMask;

namespace {

constexpr std::uint32_t kCaptureSlotCount = 3;
constexpr std::size_t kCaptureSlotBytes = 2u * 1024u * 1024u;
constexpr std::size_t kCaptureViewBytes = kCaptureSlotCount * kCaptureSlotBytes;
constexpr std::size_t kCaptureTrailerOffset = kCaptureSlotBytes - 64u;
constexpr std::uint64_t kCaptureWindowOffset = 0x00A00000u;
constexpr std::uint32_t kCaptureMagic = 0x31435646u;       // FVC1 (BGRX8888)
constexpr std::uint32_t kCaptureMagicRgb565 = 0x36355646u; // FV56 (RGB565)
constexpr std::uint32_t kCaptureMagicBgr888 = 0x34325646u; // FV24 (packed BGR888)
constexpr std::uint32_t kCaptureMagicIndex8 = 0x31495646u; // FVI1 (INDEX8 + 1 KiB palette)
// FVD1: the slot holds only the trailer. The picture, always 1280x720 BGRX8888, stays
// where the core keeps it, in the upper half of its window.
constexpr std::uint32_t kCaptureMagicDirect = 0x31445646u;
constexpr std::uint32_t kDirectBegin = 0x08000000u;
constexpr std::uint32_t kDirectBytes = 0x08000000u;
constexpr std::size_t kDirectOffsetWord = 12;          // TRAILER + 6: byte offset in the window
constexpr std::size_t kDirectStrideWord = 13;          // bytes
constexpr std::size_t kDirectDimsWord = 14;            // (height << 16) | width
constexpr std::size_t kProgressLoWord = 6;             // TRAILER + 3
constexpr std::size_t kProgressHiWord = 7;
constexpr std::size_t kBeaconWord = 8;                 // slot 0 TRAILER + 4
constexpr std::size_t kBeaconMagicWord = 9;
constexpr std::size_t kFormatTokenWord = 10;           // TRAILER + 5 lo32
constexpr std::size_t kFormatMagicWord = 11;           // TRAILER + 5 hi32
constexpr std::uint32_t kRasterBeaconMagic = 0x52415354u; // RAST
constexpr std::uint32_t kRasterTotalLines = 750u;
// One raster line: 22222 ns at 720p60, 26666 ns at 720p50 (750 lines either way).
constexpr std::uint64_t RasterLineNs(std::uint32_t refresh_hz)
{
	return 1000000000ull / (static_cast<std::uint64_t>(refresh_hz) * kRasterTotalLines);
}
static_assert(RasterLineNs(60) == 22222ull && RasterLineNs(50) == 26666ull, "720p raster line time");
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
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	fes_cpu_hdmi_load_row_a64(src, dst, words);
	return;
#endif
	while (words--) *dst++ = *src++;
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

	std::uint32_t Update(const volatile std::uint32_t* slot0_trailer, std::uint64_t now_ns,
		std::uint32_t refresh_hz)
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
		const std::uint64_t delta_lines = std::min<std::uint64_t>(20u, elapsed_ns / RasterLineNs(refresh_hz));
		return static_cast<std::uint32_t>((anchor_v + delta_lines) % kRasterTotalLines);
	}
};

bool CaptureFormatFromMagic(std::uint32_t magic, CpuHdmiCaptureFormat* out)
{
	switch (magic) {
	case kCaptureMagic:
		if (out) *out = CpuHdmiCaptureFormat::bgrx8888;
		return true;
	case kCaptureMagicRgb565:
		if (out) *out = CpuHdmiCaptureFormat::rgb565;
		return true;
	case kCaptureMagicBgr888:
		if (out) *out = CpuHdmiCaptureFormat::bgr888;
		return true;
	case kCaptureMagicIndex8:
		if (out) *out = CpuHdmiCaptureFormat::index8;
		return true;
	case kCaptureMagicDirect:
		if (out) *out = CpuHdmiCaptureFormat::direct;
		return true;
	default:
		return false;
	}
}

CpuHdmiCaptureFormat ReadInProgressFormat(const volatile std::uint32_t* trailer, std::uint32_t token)
{
	if (!trailer || token == 0) return CpuHdmiCaptureFormat::bgrx8888;
	const std::uint32_t fmt_tok = __atomic_load_n(
		const_cast<const std::uint32_t*>(trailer + kFormatTokenWord), __ATOMIC_ACQUIRE);
	if (fmt_tok != token) return CpuHdmiCaptureFormat::bgrx8888;
	WindowReadFence();
	const std::uint32_t magic = __atomic_load_n(
		const_cast<const std::uint32_t*>(trailer + kFormatMagicWord), __ATOMIC_ACQUIRE);
	CpuHdmiCaptureFormat fmt = CpuHdmiCaptureFormat::bgrx8888;
	return CaptureFormatFromMagic(magic, &fmt) ? fmt : CpuHdmiCaptureFormat::bgrx8888;
}

unsigned CaptureStrideWordsForFormat(CpuHdmiCaptureFormat format)
{
	switch (format) {
	case CpuHdmiCaptureFormat::index8: return CpuHdmiScaler::kCaptureIndex8StrideWords;
	case CpuHdmiCaptureFormat::rgb565: return CpuHdmiScaler::kCaptureRgb565StrideWords;
	case CpuHdmiCaptureFormat::bgr888: return CpuHdmiScaler::kCaptureBgr888StrideWords;
	case CpuHdmiCaptureFormat::bgrx8888:
	default: return CpuHdmiScaler::kCaptureStrideWords;
	}
}

void LoadCapturePalette(const volatile std::uint32_t* slot, std::uint32_t out[256])
{
	LoadCaptureRow(slot + CpuHdmiScaler::kCapturePaletteWordOffset, out, 256u);
}

struct CapturedFrameMeta {
	unsigned slot_index = 0;
	std::uint32_t sequence = 0;
	unsigned width = 0;
	unsigned height = 0;
	bool in_progress = false;
	unsigned write_line = 0;
	CpuHdmiCaptureFormat format = CpuHdmiCaptureFormat::bgrx8888;
	const volatile std::uint32_t* pixels = nullptr;
	unsigned stride_words = 0;
};

bool CaptureRawFrameRgb24(const CpuHdmiMapping& mapping, const CapturedFrameMeta& frame,
	std::string* out);

bool ReadDirectFrame(const CpuHdmiMapping& mapping, const volatile std::uint32_t* trailer,
	CapturedFrameMeta* out)
{
	const std::uint32_t offset = trailer[kDirectOffsetWord];
	const std::uint32_t stride = trailer[kDirectStrideWord];
	constexpr unsigned w = CpuHdmiScaler::kOutWidth, h = CpuHdmiScaler::kOutHeight;
	if (!mapping.direct_frames || trailer[kDirectDimsWord] != ((h << 16) | w) ||
		offset % 64u != 0 || stride % 64u != 0 || stride < w * 4u || stride > kDirectBytes / h ||
		offset < kDirectBegin || offset - kDirectBegin > kDirectBytes - stride * h)
		return false;
	out->width = w;
	out->height = out->write_line = h;
	out->pixels = mapping.direct_frames + (offset - kDirectBegin) / 4u;
	out->stride_words = stride / 4u;
	return true;
}

const char* CaptureFormatName(CpuHdmiCaptureFormat format)
{
	switch (format) {
	case CpuHdmiCaptureFormat::index8: return "fvi1";
	case CpuHdmiCaptureFormat::rgb565: return "fv56";
	case CpuHdmiCaptureFormat::bgr888: return "fv24";
	case CpuHdmiCaptureFormat::direct: return "fvd1";
	case CpuHdmiCaptureFormat::bgrx8888:
	default: return "fvc1";
	}
}

using native::kNdsWidth;
using native::kNdsHeight;

// A core's reset clears the capture trailers and numbers its frames from 1
// again. A slot's own number never goes back otherwise. Seen holds each slot's
// last number.
bool CaptureRestarted(const CpuHdmiMapping& mapping, std::uint32_t seen[3])
{
	bool restarted = false;
	for (unsigned i = 0; i < kCaptureSlotCount; ++i) {
		const std::uint32_t seq = LoadTrailerSequence(mapping.capture_trailers[i]);
		if (seq == 0 || seq == seen[i]) continue;
		if (!IsNewerSequence(seq, seen[i])) restarted = true;
		seen[i] = seq;
	}
	return restarted;
}

bool ChooseNewestFrame(const CpuHdmiMapping& mapping, std::uint32_t initial[3],
	std::uint32_t last_presented, CapturedFrameMeta* out, bool nds = false)
{
	CapturedFrameMeta newest;
	bool found = false;
	for (unsigned i = 0; i < kCaptureSlotCount; ++i) {
		const volatile std::uint32_t* trailer = mapping.capture_trailers[i];
		const std::uint32_t seq = LoadTrailerSequence(trailer);
		if (seq != initial[i]) initial[i] = 0;
		if (seq == initial[i] || !IsNewerSequence(seq, last_presented)) continue;
		if (found && !IsNewerSequence(seq, newest.sequence)) continue;
		WindowReadFence();
		const std::uint32_t dims = trailer[1];
		CpuHdmiCaptureFormat fmt = CpuHdmiCaptureFormat::bgrx8888;
		if (!CaptureFormatFromMagic(trailer[4], &fmt)) continue;
		if (fmt == CpuHdmiCaptureFormat::direct) {
			CapturedFrameMeta direct;
			if (nds || !ReadDirectFrame(mapping, trailer, &direct)) continue;
			direct.slot_index = i;
			direct.sequence = seq;
			direct.format = fmt;
			newest = direct;
			found = true;
			continue;
		}
		// Trailer word 1: bits 9:0 width, bit 10 interlaced, bit 11 field
		// odd, bits 25:16 height. Older bitstreams leave the flag bits zero.
		const unsigned w = dims & 0x3FFu;
		const unsigned h = (dims >> 16) & 0x3FFu;
		if (w == 0 || w > CpuHdmiScaler::kMaxSourceWidth ||
			h == 0 || h > CpuHdmiScaler::kMaxSourceHeight)
			continue;
		if (nds && (fmt != CpuHdmiCaptureFormat::rgb565 || w != 2 * kNdsWidth || h != kNdsHeight))
			continue;
		newest = {i, seq, w, h, false, h, fmt, mapping.capture_slots[i], CaptureStrideWordsForFormat(fmt)};
		found = true;
	}
	if (found) *out = newest;
	return found;
}

bool ChooseStripeCandidate(const CpuHdmiMapping& mapping, std::uint32_t initial[3],
	std::uint32_t last_presented, bool* seen_hw_progress, CapturedFrameMeta* out)
{
	CapturedFrameMeta best;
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
		CpuHdmiCaptureFormat committed_fmt = CpuHdmiCaptureFormat::bgrx8888;
		const bool completed = (committed == prog.token &&
			CaptureFormatFromMagic(trailer[4], &committed_fmt));
		const CpuHdmiCaptureFormat fmt = completed
			? committed_fmt
			: ReadInProgressFormat(trailer, prog.token);
		best = {i, prog.token, prog.width, prog.height, !completed,
			completed ? prog.height : prog.write_line, fmt,
			mapping.capture_slots[i], CaptureStrideWordsForFormat(fmt)};
		found = true;
	}
	if (found) *out = best;
	return found;
}

class LinuxCpuHdmiBackend final : public CpuHdmiBackend {
public:
	explicit LinuxCpuHdmiBackend(Hardware& hardware, bool require_capture)
		: hardware_(hardware), require_capture_(require_capture) {}
	~LinuxCpuHdmiBackend() override { Close(); }
	std::uint32_t RefreshHz() const override { return hardware_.DisplayRefreshHz(); }

	Error Open(CpuHdmiMapping* mapping) override
	{
#if defined(__linux__)
		if (!mapping) return {ErrorCode::invalid_request, "missing CPU HDMI mapping output", "menu"};
		Close();
		int cap_fd = -1;
		Error error = hardware_.DuplicateNativeCaptureWindow(&cap_fd);
		if (!error.ok() || cap_fd < 0) {
			if (require_capture_) {
				return !error.ok() ? error : Error{ErrorCode::io_failed, "capture window descriptor missing", "capture"};
			}
			cap_fd = -1;
		}
		if (cap_fd >= 0) {
			void* cap_map = mmap(nullptr, kCaptureViewBytes, PROT_READ, MAP_SHARED,
				cap_fd, static_cast<off_t>(kCaptureWindowOffset));
			if (cap_map == MAP_FAILED) {
				close(cap_fd);
				if (require_capture_) {
					return {ErrorCode::io_failed, "failed to map capture slots", "capture"};
				}
			} else {
				capture_view_ = cap_map;
				void* direct_map = mmap(nullptr, kDirectBytes, PROT_READ, MAP_SHARED, cap_fd,
					static_cast<off_t>(kDirectBegin));
				close(cap_fd);
				if (direct_map == MAP_FAILED) {
					if (require_capture_) {
						Close();
						return {ErrorCode::io_failed, "failed to map direct frames", "capture"};
					}
					direct_view_ = nullptr;
				} else {
					direct_view_ = direct_map;
				}
			}
		}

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

		if (capture_view_) {
			auto* cap_bytes = static_cast<const volatile std::uint8_t*>(capture_view_);
			for (unsigned i = 0; i < kCaptureSlotCount; ++i) {
				const auto* slot_base = cap_bytes + static_cast<std::size_t>(i) * kCaptureSlotBytes;
				mapping->capture_slots[i] = reinterpret_cast<const volatile std::uint32_t*>(slot_base);
				mapping->capture_trailers[i] = reinterpret_cast<const volatile std::uint32_t*>(
					slot_base + kCaptureTrailerOffset);
			}
		} else {
			for (unsigned i = 0; i < kCaptureSlotCount; ++i) {
				mapping->capture_slots[i] = nullptr;
				mapping->capture_trailers[i] = nullptr;
			}
		}
		auto* scan_bytes = static_cast<std::uint8_t*>(scanout_view_);
		for (unsigned i = 0; i < kScanoutSlotCount; ++i) {
			mapping->scanout_slots[i] = reinterpret_cast<std::uint32_t*>(
				scan_bytes + static_cast<std::size_t>(i) * kScanoutSlotBytes);
		}
		mapping->direct_frames = static_cast<const volatile std::uint32_t*>(direct_view_);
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
		if (direct_view_) {
			(void)munmap(direct_view_, kDirectBytes);
			direct_view_ = nullptr;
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

	Error SetScanoutCrop(bool crop_960) override
	{
		return hardware_.SetCpuHdmiScanoutCrop(crop_960);
	}

	Error DuplicateCaptureWindow(int* fd, std::uint64_t* offset_bytes, std::uint64_t* view_bytes) override
	{
#if defined(__linux__)
		if (fd == nullptr || offset_bytes == nullptr || view_bytes == nullptr) {
			return {ErrorCode::invalid_request, "missing capture window output", "capture"};
		}
		*fd = -1;
		const Error err = hardware_.DuplicateNativeCaptureWindow(fd);
		if (!err.ok()) return err;
		if (*fd < 0) return {ErrorCode::io_failed, "capture window descriptor missing", "capture"};
		*offset_bytes = kCaptureWindowOffset;
		*view_bytes = kCaptureViewBytes;
		return {};
#else
		(void)fd;
		(void)offset_bytes;
		(void)view_bytes;
		return {ErrorCode::unsupported_target, "CPU HDMI requires Linux", "capture"};
#endif
	}

	CpuHdmiPicture Picture() override
	{
		std::uint16_t arx = 0, ary = 0;
		std::uint8_t rotation = 0;
		if (!hardware_.CpuHdmiPictureShape(&arx, &ary, &rotation).ok()) return {};
		CpuHdmiPicture picture;
		picture.width = CpuHdmiScaler::PictureWidthForShape(arx, ary);
		picture.rotation = static_cast<CpuHdmiRotation>(rotation & 3u);
		return picture;
	}

private:
	Hardware& hardware_;
	bool require_capture_ = true;
#if defined(__linux__)
	void* capture_view_ = nullptr;
	void* direct_view_ = nullptr;
	void* scanout_view_ = nullptr;
	bool presenter_suppressed_ = false;
#endif
};

} // namespace

std::unique_ptr<CpuHdmiBackend> CreateLinuxCpuHdmiBackend(Hardware& hardware, bool require_capture)
{
	return std::unique_ptr<CpuHdmiBackend>(new LinuxCpuHdmiBackend(hardware, require_capture));
}

CpuHdmiScaler::CpuHdmiScaler()
{
	std::memset(bloom_bright_padded_, 0, sizeof(bloom_bright_padded_));
}

void CpuHdmiScaler::InvalidateFrameCache()
{
	cached_frame_token_ = 0;
	cached_src_ = nullptr;
	cached_src_stride_ = 0;
	cached_frame_w_ = 0;
	cached_frame_h_ = 0;
	cached_frame_format_ = CpuHdmiCaptureFormat::bgrx8888;
	cached_frame_palette_ = nullptr;
	cached_next_oy_ = 0;
	cached_h_slot_sy_[0] = ~0u;
	cached_h_slot_sy_[1] = ~0u;
	cached_next_r_ = 0;
	cached_last_bloom_sy_ = ~0u;
	cached_last_bloom_ring_ = 0;
}

unsigned CpuHdmiScaler::PictureWidthForShape(unsigned arx, unsigned ary)
{
	arx &= 0xFFFu;
	ary &= 0xFFFu;
	if (arx == 0 || ary == 0) return kOutWidth;
	return std::max(1u, std::min(kOutWidth, kPictureHeight * arx / ary));
}

void CpuHdmiScaler::SetPictureWidth(unsigned width)
{
	width = std::max(1u, std::min(width, kOutWidth));
	if (width == picture_width_) return;
	picture_width_ = width;
	cached_w_ = 0;
	InvalidateFrameCache();
}

void CpuHdmiScaler::ClearPillarboxes(std::uint32_t* dst, unsigned dst_stride_words) const
{
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	fes_cpu_hdmi_clear_pillarboxes_a64(dst, dst_stride_words);
	return;
#endif
	for (unsigned oy = 0; oy < kPictureHeight; ++oy) {
		std::uint32_t* row = dst + static_cast<std::size_t>(oy) * dst_stride_words;
		for (unsigned x = 0; x < kPictureLeft; ++x) row[x] = kOpaqueAlphaMask;
		for (unsigned x = kPictureLeft + kPictureWidth; x < kOutWidth; ++x) row[x] = kOpaqueAlphaMask;
	}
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

inline void FillPillarboxesRow(std::uint32_t* dst_row)
{
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	fes_cpu_hdmi_fill_pillarboxes_row_a64(dst_row);
	return;
#endif
	for (unsigned x = 0; x < CpuHdmiScaler::kPictureLeft; ++x)
		dst_row[x] = CpuHdmiScaler::kOpaqueAlphaMask;
	for (unsigned x = CpuHdmiScaler::kPictureLeft + CpuHdmiScaler::kPictureWidth;
		x < CpuHdmiScaler::kOutWidth; ++x)
		dst_row[x] = CpuHdmiScaler::kOpaqueAlphaMask;
}

bool RegionNonZero(const std::uint32_t* ptr, unsigned count)
{
	unsigned x = 0;
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	uint32x4_t acc0 = vdupq_n_u32(0);
	uint32x4_t acc1 = vdupq_n_u32(0);
	for (; x + 8u <= count; x += 8u) {
		acc0 = vorrq_u32(acc0, vld1q_u32(ptr + x));
		acc1 = vorrq_u32(acc1, vld1q_u32(ptr + x + 4u));
	}
	acc0 = vorrq_u32(acc0, acc1);
	for (; x + 4u <= count; x += 4u)
		acc0 = vorrq_u32(acc0, vld1q_u32(ptr + x));
	if (vmaxvq_u32(acc0) != 0) return true;
#endif
	std::uint32_t scalar_acc = 0;
	for (; x < count; ++x) scalar_acc |= ptr[x];
	return scalar_acc != 0;
}

inline std::uint32_t CompositeOverlayPixelScalar(std::uint32_t game_px, std::uint32_t ov_px)
{
	if (ov_px == 0) return game_px | CpuHdmiScaler::kOpaqueAlphaMask;
	const std::uint32_t a = (ov_px >> 24) & 0xFFu;
	const std::uint32_t mw = 256u - a - (a >> 7);
	const std::uint32_t c0 = std::min<std::uint32_t>(
		255u, (ov_px & 0xFFu) + (((game_px & 0xFFu) * mw) >> 8));
	const std::uint32_t c1 = std::min<std::uint32_t>(
		255u, ((ov_px >> 8) & 0xFFu) + ((((game_px >> 8) & 0xFFu) * mw) >> 8));
	const std::uint32_t c2 = std::min<std::uint32_t>(
		255u, ((ov_px >> 16) & 0xFFu) + ((((game_px >> 16) & 0xFFu) * mw) >> 8));
	return CpuHdmiScaler::kOpaqueAlphaMask | (c2 << 16) | (c1 << 8) | c0;
}

void CompositeOverlayRowAndStore(const std::uint32_t* game_row,
	const std::uint32_t* ov_row, std::uint32_t* dst_row, unsigned count)
{
	unsigned x = 0;
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	static const std::uint8_t kAlphaTblBytes[16] = {
		3, 3, 3, 3, 7, 7, 7, 7, 11, 11, 11, 11, 15, 15, 15, 15,
	};
	const uint8x16_t a_tbl = vld1q_u8(kAlphaTblBytes);
	const uint32x4_t alpha_mask = vdupq_n_u32(CpuHdmiScaler::kOpaqueAlphaMask);
	for (; x + 4u <= count; x += 4u) {
		const uint8x16_t g = vreinterpretq_u8_u32(vld1q_u32(game_row + x));
		const uint8x16_t ov = vreinterpretq_u8_u32(vld1q_u32(ov_row + x));
		const uint8x16_t a_bytes = vqtbl1q_u8(ov, a_tbl);
		const uint8x16_t inv_a = vmvnq_u8(a_bytes);
		const uint8x16_t inv_a_hi = vshrq_n_u8(inv_a, 7);
		const uint16x8_t mw_lo = vaddl_u8(vget_low_u8(inv_a), vget_low_u8(inv_a_hi));
		const uint16x8_t mw_hi = vaddl_u8(vget_high_u8(inv_a), vget_high_u8(inv_a_hi));
		const uint16x8_t p_lo = vmulq_u16(vmovl_u8(vget_low_u8(g)), mw_lo);
		const uint16x8_t p_hi = vmulq_u16(vmovl_u8(vget_high_u8(g)), mw_hi);
		const uint8x16_t atten = vcombine_u8(vshrn_n_u16(p_lo, 8), vshrn_n_u16(p_hi, 8));
		const uint8x16_t out = vqaddq_u8(ov, atten);
		vst1q_u32(dst_row + x, vorrq_u32(vreinterpretq_u32_u8(out), alpha_mask));
	}
#endif
	for (; x < count; ++x)
		dst_row[x] = CompositeOverlayPixelScalar(game_row[x], ov_row[x]);
}

void WriteOverlayOverBlackRow(const std::uint32_t* ov_row, std::uint32_t* dst_row, unsigned count)
{
	unsigned x = 0;
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	const uint32x4_t alpha_mask = vdupq_n_u32(CpuHdmiScaler::kOpaqueAlphaMask);
	for (; x + 4u <= count; x += 4u)
		vst1q_u32(dst_row + x, vorrq_u32(vld1q_u32(ov_row + x), alpha_mask));
#endif
	for (; x < count; ++x)
		dst_row[x] = ov_row[x] | CpuHdmiScaler::kOpaqueAlphaMask;
}

inline void WritePillarboxesRow(std::uint32_t* dst_row, unsigned oy,
	const CpuHdmiOverlayView* overlay)
{
	if (!overlay || !overlay->pixels ||
		(!overlay->left_pillarbox_nonempty && !overlay->right_pillarbox_nonempty)) {
		FillPillarboxesRow(dst_row);
		return;
	}
	const std::uint32_t* ov_row =
		overlay->pixels + static_cast<std::size_t>(oy) * overlay->stride_words;
	if (overlay->left_pillarbox_nonempty) {
		WriteOverlayOverBlackRow(ov_row, dst_row, CpuHdmiScaler::kPictureLeft);
	} else {
		for (unsigned x = 0; x < CpuHdmiScaler::kPictureLeft; ++x)
			dst_row[x] = CpuHdmiScaler::kOpaqueAlphaMask;
	}
	constexpr unsigned kRightStart = CpuHdmiScaler::kPictureLeft + CpuHdmiScaler::kPictureWidth;
	constexpr unsigned kRightWidth = CpuHdmiScaler::kOutWidth - kRightStart;
	if (overlay->right_pillarbox_nonempty) {
		WriteOverlayOverBlackRow(ov_row + kRightStart, dst_row + kRightStart, kRightWidth);
	} else {
		for (unsigned x = kRightStart; x < CpuHdmiScaler::kOutWidth; ++x)
			dst_row[x] = CpuHdmiScaler::kOpaqueAlphaMask;
	}
}

// Whether the overlay has anything on this row of the canvas. The analysis is
// by row for the centre 960 columns and by frame for the sides.
inline bool OverlayOnCanvasRow(const CpuHdmiOverlayView* overlay, unsigned oy, unsigned canvas)
{
	if (!overlay || !overlay->pixels) return false;
	return overlay->row_center_nonempty[oy] || (canvas != CpuHdmiScaler::kPictureWidth &&
		(overlay->left_pillarbox_nonempty || overlay->right_pillarbox_nonempty));
}

inline void BlankMargins(std::uint32_t* row, unsigned left, unsigned width, unsigned canvas)
{
	std::fill(row, row + left, CpuHdmiScaler::kOpaqueAlphaMask);
	std::fill(row + left + width, row + canvas, CpuHdmiScaler::kOpaqueAlphaMask);
}

inline std::uint32_t GrilleMaskForX(unsigned ox)
{
	static const std::uint32_t kTriad[3] = {
		CpuHdmiScaler::kOpaqueAlphaMask | (255u << 16) | (196u << 8) | 196u,
		CpuHdmiScaler::kOpaqueAlphaMask | (196u << 16) | (255u << 8) | 196u,
		CpuHdmiScaler::kOpaqueAlphaMask | (196u << 16) | (196u << 8) | 255u,
	};
	return kTriad[ox % 3u];
}

inline std::uint32_t ShadowMaskForXY(unsigned ox, unsigned oy)
{
	static const std::uint32_t kEven[3] = {
		CpuHdmiScaler::kOpaqueAlphaMask | (255u << 16) | (192u << 8) | 192u,
		CpuHdmiScaler::kOpaqueAlphaMask | (192u << 16) | (255u << 8) | 192u,
		CpuHdmiScaler::kOpaqueAlphaMask | (192u << 16) | (192u << 8) | 255u,
	};
	static const std::uint32_t kOdd[3] = {
		CpuHdmiScaler::kOpaqueAlphaMask | (240u << 16) | (180u << 8) | 180u,
		CpuHdmiScaler::kOpaqueAlphaMask | (180u << 16) | (240u << 8) | 180u,
		CpuHdmiScaler::kOpaqueAlphaMask | (180u << 16) | (180u << 8) | 240u,
	};
	return (oy & 1u) ? kOdd[(ox + 1u) % 3u] : kEven[ox % 3u];
}

// Rows are 960 or 1280 wide. Both are whole 32-pixel blocks. The 48-pixel
// kernels round 1280 up, so they write up to kMaxRowWidth into a row buffer.
constexpr unsigned Blocks48(unsigned width) { return (width + 47u) / 48u; }

void ProduceCrtFullRow(const std::uint32_t* h0, const std::uint32_t* h1,
	std::uint16_t yw, std::uint8_t scan_gain,
	std::uint32_t* masked_dst, std::uint32_t* bright_padded, unsigned width)
{
	const unsigned bloom_width = width / 4u;
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	fes_cpu_hdmi_produce_crt_full_row_a64(h0, h1, yw, scan_gain, masked_dst, bright_padded + 4,
		Blocks48(width));
	// A width that is not whole 48-pixel blocks ran past its end.
	bright_padded[4u + bloom_width] = bright_padded[4u + bloom_width - 1u];
	bright_padded[4u + bloom_width + 1u] = bright_padded[4u + bloom_width - 1u];
	return;
#endif
	const std::uint32_t scan_word = PackRgbGain(scan_gain, scan_gain, scan_gain);
	for (unsigned bx = 0; bx < bloom_width; ++bx) {
		const unsigned x0 = bx * 4u;
		std::uint32_t raw4[4];
		for (unsigned k = 0; k < 4u; ++k) {
			const unsigned x = x0 + k;
			const std::uint32_t px = (yw == 0) ? (h0[x] | CpuHdmiScaler::kOpaqueAlphaMask)
				: BlendPixels(h0[x], h1[x], yw);
			raw4[k] = px;
			std::uint32_t mpx = ScalePixelBytesScalar(px, GrilleMaskForX(x));
			if (scan_gain != 255u) mpx = ScalePixelBytesScalar(mpx, scan_word);
			masked_dst[x] = mpx;
		}
		std::uint32_t packed = 0;
		for (unsigned shift = 0; shift <= 16; shift += 8) {
			const unsigned avg = (((raw4[0] >> shift) & 0xFFu) + ((raw4[1] >> shift) & 0xFFu) +
				((raw4[2] >> shift) & 0xFFu) + ((raw4[3] >> shift) & 0xFFu)) >> 2;
			const unsigned diff = avg > kCrtBloomThreshold ? (avg - kCrtBloomThreshold) : 0u;
			const unsigned val = std::min<unsigned>(255u, diff + (diff >> 1));
			packed |= (val << shift);
		}
		bright_padded[4u + bx] = packed;
	}
	bright_padded[2] = bright_padded[4];
	bright_padded[3] = bright_padded[4];
	bright_padded[4u + bloom_width] = bright_padded[4u + bloom_width - 1u];
	bright_padded[4u + bloom_width + 1u] = bright_padded[4u + bloom_width - 1u];
}

void MaskGrilleRow(const std::uint32_t* h0, std::uint8_t scan_gain, std::uint32_t* masked_dst,
	unsigned width)
{
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	fes_cpu_hdmi_mask_grille_row_a64(h0, scan_gain, masked_dst, Blocks48(width));
	return;
#endif
	const std::uint32_t scan_word = PackRgbGain(scan_gain, scan_gain, scan_gain);
	for (unsigned x = 0; x < width; ++x) {
		std::uint32_t mpx = ScalePixelBytesScalar(h0[x], GrilleMaskForX(x));
		if (scan_gain != 255u) mpx = ScalePixelBytesScalar(mpx, scan_word);
		masked_dst[x] = mpx;
	}
}

void BlurBloomHoriz(const std::uint32_t* bright_padded, std::uint32_t* out_h, unsigned width)
{
	const unsigned bloom_width = width / 4u;
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	(void)bloom_width;
	fes_cpu_hdmi_blur_bloom_h_a64(bright_padded, out_h, width / 32u);
	return;
#endif
	for (unsigned bx = 0; bx < bloom_width; ++bx) {
		const std::uint32_t* p = bright_padded + 4u + bx;
		const std::uint32_t b0 = p[-2], b1 = p[-1], b2 = p[0], b3 = p[1], b4 = p[2];
		std::uint32_t packed = 0;
		for (unsigned s = 0; s <= 16; s += 8) {
			const unsigned sum = ((b0 >> s) & 0xFFu) + 4u * ((b1 >> s) & 0xFFu) +
				6u * ((b2 >> s) & 0xFFu) + 4u * ((b3 >> s) & 0xFFu) + ((b4 >> s) & 0xFFu);
			packed |= (((sum + 8u) >> 4) << s);
		}
		out_h[bx] = packed;
	}
}

void AddBloomAndStoreRow(const std::uint32_t* masked_row,
	const std::uint32_t* h0, const std::uint32_t* h1, const std::uint32_t* h2,
	const std::uint32_t* h3, const std::uint32_t* h4, std::uint32_t* dst_active,
	unsigned width)
{
	const unsigned bloom_width = width / 4u;
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	(void)bloom_width;
	fes_cpu_hdmi_add_bloom_store_a64(masked_row, h0, h1, h2, h3, h4, dst_active, width / 32u);
	return;
#endif
	for (unsigned bx = 0; bx < bloom_width; ++bx) {
		const std::uint32_t t0 = h0[bx], t1 = h1[bx], t2 = h2[bx], t3 = h3[bx], t4 = h4[bx];
		std::uint32_t halo = 0;
		for (unsigned s = 0; s <= 16; s += 8) {
			const unsigned sum = ((t0 >> s) & 0xFFu) + 4u * ((t1 >> s) & 0xFFu) +
				6u * ((t2 >> s) & 0xFFu) + 4u * ((t3 >> s) & 0xFFu) + ((t4 >> s) & 0xFFu);
			const unsigned vblur = (sum + 8u) >> 4;
			const unsigned hval = (vblur * kCrtBloomStrength + 128u) >> 8;
			halo |= (hval << s);
		}
		const unsigned x = bx * 4u;
		for (unsigned k = 0; k < 4u; ++k)
			dst_active[x + k] = AddPixelSaturating(masked_row[x + k], halo);
	}
}

void VertStoreNoneRow(const std::uint32_t* h0, const std::uint32_t* h1,
	std::uint16_t yw, std::uint32_t* dst_active, unsigned width)
{
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	fes_cpu_hdmi_vert_store_none_a64(h0, h1, yw, dst_active, width / 32u);
	return;
#endif
	if (yw == 0) {
		for (unsigned ox = 0; ox < width; ++ox)
			dst_active[ox] = h0[ox] | CpuHdmiScaler::kOpaqueAlphaMask;
	} else {
		for (unsigned ox = 0; ox < width; ++ox)
			dst_active[ox] = BlendPixels(h0[ox], h1[ox], yw);
	}
}

void VertStoreCrtRow(const std::uint32_t* h0, const std::uint32_t* h1,
	std::uint16_t yw, std::uint8_t scan_gain, CpuHdmiCrtMode crt, unsigned oy,
	std::uint32_t* dst_active, unsigned width)
{
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	unsigned mask_mode = 0;
	if (crt == CpuHdmiCrtMode::grille) mask_mode = 1;
	else if (crt == CpuHdmiCrtMode::shadow_mask) mask_mode = 2;
	fes_cpu_hdmi_vert_store_crt_a64(h0, h1, yw, scan_gain, mask_mode, oy & 1u, dst_active,
		Blocks48(width));
	return;
#endif
	const std::uint32_t scan_word = PackRgbGain(scan_gain, scan_gain, scan_gain);
	for (unsigned ox = 0; ox < width; ++ox) {
		std::uint32_t px = (yw == 0) ? (h0[ox] | CpuHdmiScaler::kOpaqueAlphaMask)
			: BlendPixels(h0[ox], h1[ox], yw);
		if (crt == CpuHdmiCrtMode::grille)
			px = ScalePixelBytesScalar(px, GrilleMaskForX(ox));
		else if (crt == CpuHdmiCrtMode::shadow_mask)
			px = ScalePixelBytesScalar(px, ShadowMaskForXY(ox, oy));
		if (scan_gain != 255u) px = ScalePixelBytesScalar(px, scan_word);
		dst_active[ox] = px;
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
	const unsigned h = std::max(1u, std::min(src_h, kMaxScaledHeight));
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

		fill_axis(src_w, picture_width_, x_idx0_.data(), x_idx1_.data(), x_w_.data());
		for (unsigned ox = 0; ox < picture_width_; ++ox) {
			const std::uint8_t w = static_cast<std::uint8_t>(x_w_[ox]);
			const std::uint8_t inv_m1 = static_cast<std::uint8_t>(255u - w);
			for (unsigned c = 0; c < 4; ++c) {
				x_w8_[ox * 4 + c] = w;
				x_invw8_[ox * 4 + c] = inv_m1;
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
	}
}

const volatile std::uint32_t* CpuHdmiScaler::DecodeRow(const volatile std::uint32_t* row, unsigned src_w,
	CpuHdmiCaptureFormat format, const std::uint32_t* palette)
{
	if (format == CpuHdmiCaptureFormat::index8) {
		const unsigned packed_words = (src_w + 3u) >> 2;
		LoadCaptureRow(row, compact_row_, packed_words);
		if (palette) {
			const auto* idx_bytes = reinterpret_cast<const std::uint8_t*>(compact_row_);
			for (unsigned x = 0; x < src_w; ++x)
				src_row_[x] = palette[idx_bytes[x]];
		} else {
			std::memset(src_row_, 0, static_cast<std::size_t>(src_w) * sizeof(std::uint32_t));
		}
		return src_row_;
	} else if (format == CpuHdmiCaptureFormat::bgr888) {
		LoadCaptureRow(row, compact_row_, (src_w * 3u + 3u) / 4u);
		const auto* bytes = reinterpret_cast<const std::uint8_t*>(compact_row_);
		unsigned x = 0;
#if defined(__aarch64__)
		for (; x + 16 <= src_w; x += 16) {
			const uint8x16x3_t bgr = vld3q_u8(bytes + x * 3u);
			const uint8x16x4_t bgrx{{bgr.val[0], bgr.val[1], bgr.val[2], vdupq_n_u8(0)}};
			vst4q_u8(reinterpret_cast<std::uint8_t*>(src_row_ + x), bgrx);
		}
#endif
		for (; x < src_w; ++x) {
			const auto* p = bytes + x * 3u;
			src_row_[x] = (std::uint32_t(p[2]) << 16) | (std::uint32_t(p[1]) << 8) | p[0];
		}
		return src_row_;
	} else if (format == CpuHdmiCaptureFormat::rgb565) {
		const unsigned packed_words = (src_w + 1u) >> 1;
		LoadCaptureRow(row, compact_row_, packed_words);
		const auto* px16 = reinterpret_cast<const std::uint16_t*>(compact_row_);
		for (unsigned x = 0; x < src_w; ++x) {
			const std::uint16_t v = px16[x];
			const std::uint32_t r5 = (v >> 11) & 0x1Fu;
			const std::uint32_t g6 = (v >> 5) & 0x3Fu;
			const std::uint32_t b5 = v & 0x1Fu;
			const std::uint32_t r = (r5 << 3) | (r5 >> 2);
			const std::uint32_t g = (g6 << 2) | (g6 >> 4);
			const std::uint32_t b = (b5 << 3) | (b5 >> 2);
			src_row_[x] = (r << 16) | (g << 8) | b;
		}
		return src_row_;
	}
	return row;
}

void CpuHdmiScaler::RotateFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiCaptureFormat format,
	const std::uint32_t* palette, CpuHdmiRotation rotation, std::vector<std::uint32_t>* out)
{
	const unsigned w = std::max(1u, std::min(src_w, kMaxSourceWidth));
	const unsigned h = std::max(1u, std::min(src_h, kMaxSourceHeight));
	out->resize(static_cast<std::size_t>(w) * h);
	std::uint32_t* const dst = out->data();
	// Eight rows at a time, so a quarter turn writes half a cache line per row.
	constexpr unsigned kRows = 8;
	alignas(64) std::uint32_t rows[kRows][kMaxSourceWidth];
	for (unsigned y0 = 0; y0 < h; y0 += kRows) {
		const unsigned count = std::min(kRows, h - y0);
		for (unsigned i = 0; i < count; ++i) {
			const volatile std::uint32_t* row = src + static_cast<std::size_t>(y0 + i) * src_stride_words;
			const volatile std::uint32_t* decoded = DecodeRow(row, w, format, palette);
			if (decoded == row) LoadCaptureRow(row, rows[i], w);
			else std::memcpy(rows[i], src_row_, w * sizeof(std::uint32_t));
		}
		if (rotation == CpuHdmiRotation::clockwise) {
			for (unsigned x = 0; x < w; ++x)
				for (unsigned i = 0; i < count; ++i)
					dst[static_cast<std::size_t>(x) * h + (h - 1u - y0 - i)] = rows[i][x];
		} else if (rotation == CpuHdmiRotation::anticlockwise) {
			for (unsigned x = 0; x < w; ++x)
				for (unsigned i = 0; i < count; ++i)
					dst[static_cast<std::size_t>(w - 1u - x) * h + y0 + i] = rows[i][x];
		} else {
			for (unsigned i = 0; i < count; ++i)
				std::reverse_copy(rows[i], rows[i] + w, dst + static_cast<std::size_t>(h - 1u - y0 - i) * w);
		}
	}
}

void CpuHdmiScaler::ScaleHorizRow(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned sy, unsigned src_w, std::uint32_t* dst_h_row, CpuHdmiScaleMode mode,
	CpuHdmiCaptureFormat format, const std::uint32_t* palette)
{
	const volatile std::uint32_t* linear_row =
		DecodeRow(src + static_cast<std::size_t>(sy) * src_stride_words, src_w, format, palette);
	(void)linear_row;
	if (picture_width_ != kPictureWidth) {
		const unsigned left = PictureMargin();
		std::fill(dst_h_row, dst_h_row + left, kOpaqueAlphaMask);
		std::fill(dst_h_row + left + picture_width_, dst_h_row + kMaxRowWidth, kOpaqueAlphaMask);
		dst_h_row += left;
	}
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	if (picture_width_ != kPictureWidth) {
		// The fixed-ratio kernels below only make 960-wide rows.
	} else if (mode == CpuHdmiScaleMode::bilinear) {
		switch (src_w) {
		case 320u: fes_cpu_hdmi_horiz_320_bilinear_a64(linear_row, dst_h_row); return;
		case 640u: fes_cpu_hdmi_horiz_640_bilinear_a64(linear_row, dst_h_row); return;
		case 720u: fes_cpu_hdmi_horiz_720_bilinear_a64(linear_row, dst_h_row); return;
		case 800u: fes_cpu_hdmi_horiz_800_bilinear_a64(linear_row, dst_h_row); return;
		default: break;
		}
	} else {
		switch (src_w) {
		case 320u: fes_cpu_hdmi_horiz_320_nearest_a64(linear_row, dst_h_row); return;
		case 640u: fes_cpu_hdmi_horiz_640_nearest_a64(linear_row, dst_h_row); return;
		case 720u: fes_cpu_hdmi_horiz_720_nearest_a64(linear_row, dst_h_row); return;
		case 800u: fes_cpu_hdmi_horiz_800_nearest_a64(linear_row, dst_h_row); return;
		default: break;
		}
	}
#endif
	if (format == CpuHdmiCaptureFormat::bgrx8888)
		LoadCaptureRow(linear_row, src_row_, src_w);
	if (mode == CpuHdmiScaleMode::nearest) {
		unsigned ox = 0;
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
		const uint32x4_t alpha_mask = vdupq_n_u32(kOpaqueAlphaMask);
		for (; ox + 4 <= picture_width_; ox += 4) {
			uint32x4_t v = vdupq_n_u32(src_row_[x_idx0_[ox + 0]]);
			v = vsetq_lane_u32(src_row_[x_idx0_[ox + 1]], v, 1);
			v = vsetq_lane_u32(src_row_[x_idx0_[ox + 2]], v, 2);
			v = vsetq_lane_u32(src_row_[x_idx0_[ox + 3]], v, 3);
			vst1q_u32(dst_h_row + ox, vorrq_u32(v, alpha_mask));
		}
#endif
		for (; ox < picture_width_; ++ox)
			dst_h_row[ox] = src_row_[x_idx0_[ox]] | kOpaqueAlphaMask;
		return;
	}
	unsigned ox = 0;
#if defined(__aarch64__) && !defined(__SANITIZE_ADDRESS__) && !defined(__SANITIZE_THREAD__)
	const uint32x4_t alpha_mask = vdupq_n_u32(kOpaqueAlphaMask);
	for (; ox + 4 <= picture_width_; ox += 4) {
		uint32x4_t va32 = vdupq_n_u32(src_row_[x_idx0_[ox + 0]]);
		va32 = vsetq_lane_u32(src_row_[x_idx0_[ox + 1]], va32, 1);
		va32 = vsetq_lane_u32(src_row_[x_idx0_[ox + 2]], va32, 2);
		va32 = vsetq_lane_u32(src_row_[x_idx0_[ox + 3]], va32, 3);
		uint32x4_t vb32 = vdupq_n_u32(src_row_[x_idx1_[ox + 0]]);
		vb32 = vsetq_lane_u32(src_row_[x_idx1_[ox + 1]], vb32, 1);
		vb32 = vsetq_lane_u32(src_row_[x_idx1_[ox + 2]], vb32, 2);
		vb32 = vsetq_lane_u32(src_row_[x_idx1_[ox + 3]], vb32, 3);
		const uint8x16_t va = vreinterpretq_u8_u32(va32);
		const uint8x16_t vb = vreinterpretq_u8_u32(vb32);
		const uint8x16_t inv = vld1q_u8(x_invw8_ + ox * 4);
		const uint8x16_t wv = vld1q_u8(x_w8_ + ox * 4);
		uint16x8_t sum_lo = vaddw_u8(vmull_u8(vget_low_u8(va), vget_low_u8(inv)), vget_low_u8(va));
		sum_lo = vmlal_u8(sum_lo, vget_low_u8(vb), vget_low_u8(wv));
		uint16x8_t sum_hi = vaddw_u8(vmull_u8(vget_high_u8(va), vget_high_u8(inv)), vget_high_u8(va));
		sum_hi = vmlal_u8(sum_hi, vget_high_u8(vb), vget_high_u8(wv));
		const uint8x16_t blended = vcombine_u8(
			vrshrn_n_u16(sum_lo, 8), vrshrn_n_u16(sum_hi, 8));
		vst1q_u32(dst_h_row + ox, vorrq_u32(vreinterpretq_u32_u8(blended), alpha_mask));
	}
#endif
	for (; ox < picture_width_; ++ox) {
		const std::uint32_t p0 = src_row_[x_idx0_[ox]];
		const std::uint32_t p1 = src_row_[x_idx1_[ox]];
		dst_h_row[ox] = BlendPixels(p0, p1, x_w_[ox]);
	}
}

const std::uint32_t* CpuHdmiScaler::EnsureHorizRow(const volatile std::uint32_t* src,
	unsigned src_stride_words, unsigned src_w, CpuHdmiScaleMode mode,
	unsigned sy, unsigned h_slot_sy[2], CpuHdmiCaptureFormat format,
	const std::uint32_t* palette)
{
	const unsigned slot = sy & 1u;
	if (h_slot_sy[slot] != sy) {
		ScaleHorizRow(src, src_stride_words, sy, src_w, h_row_[slot], mode, format, palette);
		h_slot_sy[slot] = sy;
	}
	return h_row_[slot];
}

void CpuHdmiScaler::AnalyzeOverlay(const std::uint32_t* src, unsigned src_stride_words,
	CpuHdmiOverlayView* out)
{
	if (!out) return;
	out->pixels = src;
	out->stride_words = src_stride_words;
	out->left_pillarbox_nonempty = false;
	out->right_pillarbox_nonempty = false;
	out->center_nonempty = false;
	out->row_center_nonempty.fill(0);
	if (!src || src_stride_words < kOutWidth) return;

	constexpr unsigned kRightStart = kPictureLeft + kPictureWidth;
	constexpr unsigned kRightWidth = kOutWidth - kRightStart;
	for (unsigned oy = 0; oy < kOutHeight; ++oy) {
		const std::uint32_t* row = src + static_cast<std::size_t>(oy) * src_stride_words;
		if (!out->left_pillarbox_nonempty && RegionNonZero(row, kPictureLeft))
			out->left_pillarbox_nonempty = true;
		if (RegionNonZero(row + kPictureLeft, kPictureWidth)) {
			out->row_center_nonempty[oy] = 1;
			out->center_nonempty = true;
		}
		if (!out->right_pillarbox_nonempty && RegionNonZero(row + kRightStart, kRightWidth))
			out->right_pillarbox_nonempty = true;
	}
}

void CpuHdmiScaler::CompositeOverlayOverBlack(const CpuHdmiOverlayView* overlay,
	std::uint32_t* dst, unsigned dst_stride_words, unsigned oy_begin, unsigned oy_end)
{
	const unsigned clamped_end = std::min(oy_end, kPictureHeight);
	for (unsigned oy = oy_begin; oy < clamped_end; ++oy) {
		std::uint32_t* dst_row = dst + static_cast<std::size_t>(oy) * dst_stride_words;
		WritePillarboxesRow(dst_row, oy, overlay);
		if (overlay && overlay->pixels && overlay->row_center_nonempty[oy]) {
			const std::uint32_t* ov_row =
				overlay->pixels + static_cast<std::size_t>(oy) * overlay->stride_words;
			WriteOverlayOverBlackRow(ov_row + kPictureLeft, dst_row + kPictureLeft, kPictureWidth);
		} else {
			for (unsigned x = 0; x < kPictureWidth; ++x)
				dst_row[kPictureLeft + x] = kOpaqueAlphaMask;
		}
	}
}

void CpuHdmiScaler::FillCroppedBlack(std::uint32_t* dst)
{
	if (!dst) return;
	const std::size_t count = static_cast<std::size_t>(kPictureWidth) * kPictureHeight;
	for (std::size_t i = 0; i < count; ++i) dst[i] = kOpaqueAlphaMask;
}

void CpuHdmiScaler::CopyFullFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
	std::uint32_t* dst, const CpuHdmiOverlayView* overlay)
{
	for (unsigned y = 0; y < kOutHeight; ++y) {
		LoadCaptureRow(src + static_cast<std::size_t>(y) * src_stride_words, out_row_scratch_, kOutWidth);
		std::uint32_t* dst_row = dst + static_cast<std::size_t>(y) * kOutStrideWords;
		if (OverlayOnCanvasRow(overlay, y, kOutWidth))
			CompositeOverlayRowAndStore(out_row_scratch_,
				overlay->pixels + static_cast<std::size_t>(y) * overlay->stride_words, dst_row, kOutWidth);
		else
			WriteOverlayOverBlackRow(out_row_scratch_, dst_row, kOutWidth);
	}
}

void CpuHdmiScaler::ScaleFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode,
	std::uint32_t* dst, unsigned dst_stride_words)
{
	ScaleBandEx(src, src_stride_words, src_w, src_h, mode, CpuHdmiCrtMode::none,
		dst, dst_stride_words, 0, kPictureHeight, true, 0, nullptr);
}

void CpuHdmiScaler::ScaleFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
	std::uint32_t* dst, unsigned dst_stride_words)
{
	ScaleBandEx(src, src_stride_words, src_w, src_h, mode, crt,
		dst, dst_stride_words, 0, kPictureHeight, true, 0, nullptr);
}

void CpuHdmiScaler::ScaleFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
	std::uint32_t* dst, unsigned dst_stride_words, const CpuHdmiOverlayView* overlay)
{
	ScaleBandEx(src, src_stride_words, src_w, src_h, mode, crt,
		dst, dst_stride_words, 0, kPictureHeight, true, 0, overlay);
}

void CpuHdmiScaler::ScaleFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
	std::uint32_t* dst, unsigned dst_stride_words, const CpuHdmiOverlayView* overlay,
	CpuHdmiCaptureFormat format, const std::uint32_t* palette)
{
	ScaleBandEx(src, src_stride_words, src_w, src_h, mode, crt,
		dst, dst_stride_words, 0, kPictureHeight, true, 0, overlay, format, palette);
}

void CpuHdmiScaler::ScaleBand(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode,
	std::uint32_t* dst, unsigned dst_stride_words,
	unsigned oy_begin, unsigned oy_end)
{
	ScaleBandEx(src, src_stride_words, src_w, src_h, mode, CpuHdmiCrtMode::none,
		dst, dst_stride_words, oy_begin, oy_end, true, 0, nullptr);
}

void CpuHdmiScaler::ScaleBand(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
	std::uint32_t* dst, unsigned dst_stride_words,
	unsigned oy_begin, unsigned oy_end)
{
	ScaleBandEx(src, src_stride_words, src_w, src_h, mode, crt,
		dst, dst_stride_words, oy_begin, oy_end, true, 0, nullptr);
}

void CpuHdmiScaler::ScaleBandEx(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
	std::uint32_t* dst, unsigned dst_stride_words,
	unsigned oy_begin, unsigned oy_end,
	bool write_pillarboxes, std::uint32_t frame_token,
	const CpuHdmiOverlayView* overlay, CpuHdmiCaptureFormat format,
	const std::uint32_t* palette)
{
	const unsigned clamped_end = std::min(oy_end, kPictureHeight);
	if (oy_begin >= clamped_end) return;

	const unsigned canvas = CanvasWidth();
	if (canvas > dst_stride_words) return;
	const unsigned canvas_left = (kOutWidth - canvas) / 2u;
	const unsigned dst_x_offset = (dst_stride_words == kPictureWidth) ? 0u : canvas_left;
	const bool do_pillarboxes = write_pillarboxes && (dst_x_offset != 0u);
	const unsigned w = std::max(1u, std::min(src_w, kMaxSourceWidth));
	const unsigned h = std::max(1u, std::min(src_h, kMaxScaledHeight));
	EnsureLuts(w, h, mode, crt);

	const bool can_reuse = (frame_token != 0) &&
		(cached_frame_token_ == frame_token) &&
		(cached_src_ == src) &&
		(cached_src_stride_ == src_stride_words) &&
		(cached_frame_w_ == w) &&
		(cached_frame_h_ == h) &&
		(cached_frame_mode_ == mode) &&
		(cached_frame_crt_ == crt) &&
		(cached_frame_format_ == format) &&
		(cached_frame_palette_ == palette) &&
		(oy_begin == cached_next_oy_);

	unsigned h_slot_sy[2] = {~0u, ~0u};
	unsigned next_r = (oy_begin >= kBloomRadiusY) ? (oy_begin - kBloomRadiusY) : 0u;
	unsigned last_bloom_sy = ~0u;
	unsigned last_bloom_ring = 0u;
	if (can_reuse) {
		h_slot_sy[0] = cached_h_slot_sy_[0];
		h_slot_sy[1] = cached_h_slot_sy_[1];
		next_r = cached_next_r_;
		last_bloom_sy = cached_last_bloom_sy_;
		last_bloom_ring = cached_last_bloom_ring_;
	}

	// The CRT kernels write 1280-wide rows past their end, and bloom spreads
	// past a picture narrower than its canvas, so those rows are finished in a
	// buffer.
	const bool buffered = crt != CpuHdmiCrtMode::none &&
		(canvas != kPictureWidth || (crt == CpuHdmiCrtMode::crt_full && picture_width_ != canvas));
	if (crt == CpuHdmiCrtMode::crt_full) {
		for (unsigned oy = oy_begin; oy < clamped_end; ++oy) {
			const unsigned need_r = std::min(kPictureHeight - 1u, oy + kBloomRadiusY);
			while (next_r <= need_r) {
				const unsigned bloom_ring = next_r % kBloomRingRows;
				const unsigned masked_idx = next_r % kMaskedRingRows;
				const unsigned y0 = y_idx0_[next_r];
				const unsigned y1 = y_idx1_[next_r];
				const std::uint16_t yw = y_w_[next_r];
				const bool single_row = (yw == 0 || y0 == y1);
				if (bloom_ring == last_bloom_ring) last_bloom_sy = ~0u;
				if (single_row && y0 == last_bloom_sy) {
					const std::uint32_t* h0 = EnsureHorizRow(src, src_stride_words, w, mode, y0, h_slot_sy, format, palette);
					MaskGrilleRow(h0, scan_gain_[next_r], masked_ring_[masked_idx], canvas);
					std::memcpy(bloom_h_ring_[bloom_ring], bloom_h_ring_[last_bloom_ring],
						(canvas / 4u) * sizeof(std::uint32_t));
				} else {
					const std::uint32_t* h0 = EnsureHorizRow(src, src_stride_words, w, mode, y0, h_slot_sy, format, palette);
					const std::uint32_t* h1 = single_row ? h0
						: EnsureHorizRow(src, src_stride_words, w, mode, y1, h_slot_sy, format, palette);
					ProduceCrtFullRow(h0, h1, single_row ? 0u : yw, scan_gain_[next_r],
						masked_ring_[masked_idx], bloom_bright_padded_, canvas);
					BlurBloomHoriz(bloom_bright_padded_, bloom_h_ring_[bloom_ring], canvas);
				}
				last_bloom_sy = single_row ? y0 : ~0u;
				last_bloom_ring = bloom_ring;
				++next_r;
			}
			const unsigned r0 = (oy >= 4u) ? (oy - 4u) : 0u;
			const unsigned r1 = (oy >= 2u) ? (oy - 2u) : 0u;
			const unsigned r2 = oy;
			const unsigned r3 = std::min(kPictureHeight - 1u, oy + 2u);
			const unsigned r4 = std::min(kPictureHeight - 1u, oy + 4u);
			std::uint32_t* dst_row = dst + static_cast<std::size_t>(oy) * dst_stride_words;
			if (do_pillarboxes) WritePillarboxesRow(dst_row, oy, overlay);
			const bool has_ov = OverlayOnCanvasRow(overlay, oy, canvas);
			std::uint32_t* active_dst = (has_ov || buffered) ? out_row_scratch_ : (dst_row + dst_x_offset);
			AddBloomAndStoreRow(
				masked_ring_[oy % kMaskedRingRows],
				bloom_h_ring_[r0 % kBloomRingRows], bloom_h_ring_[r1 % kBloomRingRows],
				bloom_h_ring_[r2 % kBloomRingRows], bloom_h_ring_[r3 % kBloomRingRows],
				bloom_h_ring_[r4 % kBloomRingRows], active_dst, canvas);
			if (picture_width_ != canvas) BlankMargins(out_row_scratch_, PictureMargin(), picture_width_, canvas);
			if (has_ov) {
				const std::uint32_t* ov_row =
					overlay->pixels + static_cast<std::size_t>(oy) * overlay->stride_words;
				CompositeOverlayRowAndStore(out_row_scratch_, ov_row + canvas_left,
					dst_row + dst_x_offset, canvas);
			} else if (buffered) {
				WriteOverlayOverBlackRow(out_row_scratch_, dst_row + dst_x_offset, canvas);
			}
		}
	} else {
		for (unsigned oy = oy_begin; oy < clamped_end; ++oy) {
			const unsigned y0 = y_idx0_[oy];
			const unsigned y1 = y_idx1_[oy];
			const std::uint16_t yw = y_w_[oy];
			const bool single_row = (yw == 0 || y0 == y1);
			const std::uint32_t* h0 = EnsureHorizRow(src, src_stride_words, w, mode, y0, h_slot_sy, format, palette);
			const std::uint32_t* h1 = single_row ? h0
				: EnsureHorizRow(src, src_stride_words, w, mode, y1, h_slot_sy, format, palette);
			std::uint32_t* dst_row = dst + static_cast<std::size_t>(oy) * dst_stride_words;
			if (do_pillarboxes) WritePillarboxesRow(dst_row, oy, overlay);
			const bool has_ov = OverlayOnCanvasRow(overlay, oy, canvas);
			std::uint32_t* active_dst = (has_ov || buffered) ? out_row_scratch_ : (dst_row + dst_x_offset);
			if (crt == CpuHdmiCrtMode::none) {
				VertStoreNoneRow(h0, h1, single_row ? 0u : yw, active_dst, canvas);
			} else {
				VertStoreCrtRow(h0, h1, single_row ? 0u : yw, scan_gain_[oy], crt, oy,
					active_dst, canvas);
			}
			if (has_ov) {
				const std::uint32_t* ov_row =
					overlay->pixels + static_cast<std::size_t>(oy) * overlay->stride_words;
				CompositeOverlayRowAndStore(out_row_scratch_, ov_row + canvas_left,
					dst_row + dst_x_offset, canvas);
			} else if (buffered) {
				WriteOverlayOverBlackRow(out_row_scratch_, dst_row + dst_x_offset, canvas);
			}
		}
	}

	if (frame_token != 0) {
		cached_frame_token_ = frame_token;
		cached_src_ = src;
		cached_src_stride_ = src_stride_words;
		cached_frame_w_ = w;
		cached_frame_h_ = h;
		cached_frame_mode_ = mode;
		cached_frame_crt_ = crt;
		cached_frame_format_ = format;
		cached_frame_palette_ = palette;
		cached_next_oy_ = clamped_end;
		cached_h_slot_sy_[0] = h_slot_sy[0];
		cached_h_slot_sy_[1] = h_slot_sy[1];
		cached_next_r_ = next_r;
		cached_last_bloom_sy_ = last_bloom_sy;
		cached_last_bloom_ring_ = last_bloom_ring;
	} else {
		cached_frame_token_ = 0;
	}
}

namespace {

inline void CpuSpinYield()
{
#if defined(__aarch64__)
	__asm__ volatile("yield" ::: "memory");
#elif defined(__x86_64__) || defined(__i386__)
	__builtin_ia32_pause();
#endif
}

} // namespace

CpuHdmiBandHelper::~CpuHdmiBandHelper()
{
	Stop();
}

bool CpuHdmiBandHelper::Start(int cpu, bool realtime)
{
	Stop();
	std::lock_guard<std::mutex> lock(mutex_);
	job_seq_.store(0, std::memory_order_relaxed);
	done_seq_.store(0, std::memory_order_relaxed);
	stop_flag_.store(false, std::memory_order_relaxed);
	worker_sleeping_.store(false, std::memory_order_relaxed);
	waiter_sleeping_.store(false, std::memory_order_relaxed);
	dispatched_seq_ = 0;
	has_job_ = false;
	job_done_ = true;
	try {
		thread_ = std::thread(&CpuHdmiBandHelper::ThreadMain, this, cpu, realtime);
		active_ = true;
		return true;
	} catch (...) {
		active_ = false;
		return false;
	}
}

void CpuHdmiBandHelper::Stop()
{
	if (!active_ && !thread_.joinable()) return;
	Wait();
	{
		std::lock_guard<std::mutex> lock(mutex_);
		stop_flag_.store(true, std::memory_order_seq_cst);
		cv_work_.notify_one();
	}
	if (thread_.joinable()) thread_.join();
	std::lock_guard<std::mutex> lock(mutex_);
	active_ = false;
	has_job_ = false;
	job_done_ = true;
}

void CpuHdmiBandHelper::Dispatch(const volatile std::uint32_t* src, unsigned src_stride_words,
	unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
	std::uint32_t* dst, unsigned dst_stride_words,
	unsigned oy_begin, unsigned oy_end,
	bool write_pillarboxes, std::uint32_t frame_token,
	const CpuHdmiOverlayView* overlay, CpuHdmiCaptureFormat format,
	const std::uint32_t* palette)
{
#if defined(__SANITIZE_THREAD__)
	std::unique_lock<std::mutex> lock(mutex_);
	cv_done_.wait(lock, [this] { return job_done_; });
	job_ = {src, src_stride_words, src_w, src_h, mode, crt, dst, dst_stride_words,
		oy_begin, oy_end, write_pillarboxes, frame_token, overlay, format, palette};
	has_job_ = true;
	job_done_ = false;
	cv_work_.notify_one();
#else
	if (done_seq_.load(std::memory_order_acquire) != dispatched_seq_) Wait();
	job_ = {src, src_stride_words, src_w, src_h, mode, crt, dst, dst_stride_words,
		oy_begin, oy_end, write_pillarboxes, frame_token, overlay, format, palette};
	++dispatched_seq_;
	job_seq_.store(dispatched_seq_, std::memory_order_seq_cst);
	if (worker_sleeping_.load(std::memory_order_seq_cst)) {
		std::lock_guard<std::mutex> lock(mutex_);
		cv_work_.notify_one();
	}
#endif
}

void CpuHdmiBandHelper::Wait()
{
#if defined(__SANITIZE_THREAD__)
	std::unique_lock<std::mutex> lock(mutex_);
	cv_done_.wait(lock, [this] { return job_done_; });
#else
	for (unsigned spin = 0; spin < 4000u; ++spin) {
		if (done_seq_.load(std::memory_order_acquire) == dispatched_seq_) return;
		CpuSpinYield();
	}
	if (done_seq_.load(std::memory_order_acquire) == dispatched_seq_) return;
	std::unique_lock<std::mutex> lock(mutex_);
	waiter_sleeping_.store(true, std::memory_order_seq_cst);
	cv_done_.wait(lock, [this] {
		return done_seq_.load(std::memory_order_seq_cst) == dispatched_seq_;
	});
	waiter_sleeping_.store(false, std::memory_order_relaxed);
#endif
}

void CpuHdmiBandHelper::ThreadMain(int cpu, bool realtime)
{
#if defined(__linux__)
	if (cpu >= 0 && cpu < CPU_SETSIZE) {
		cpu_set_t mask;
		CPU_ZERO(&mask);
		CPU_SET(cpu, &mask);
		(void)pthread_setaffinity_np(pthread_self(), sizeof(mask), &mask);
	}
	bool rt_set = false;
	if (realtime) {
		struct sched_param param = {};
		param.sched_priority = 50;
		rt_set = pthread_setschedparam(pthread_self(), SCHED_FIFO, &param) == 0;
	}
#else
	(void)cpu;
	(void)realtime;
#endif
#if defined(__SANITIZE_THREAD__)
	for (;;) {
		Job job;
		{
			std::unique_lock<std::mutex> lock(mutex_);
			cv_work_.wait(lock, [this] {
				return stop_flag_.load(std::memory_order_acquire) || has_job_;
			});
			if (stop_flag_.load(std::memory_order_acquire) && !has_job_) break;
			job = job_;
			has_job_ = false;
		}
		scaler_.ScaleBandEx(job.src, job.src_stride_words, job.src_w, job.src_h,
			job.mode, job.crt, job.dst, job.dst_stride_words,
			job.oy_begin, job.oy_end, job.write_pillarboxes, job.frame_token,
			job.overlay, job.format, job.palette);
		WindowWriteFence();
		{
			std::lock_guard<std::mutex> lock(mutex_);
			job_done_ = true;
			cv_done_.notify_one();
		}
	}
#else
	std::uint64_t handled_seq = 0;
	for (;;) {
		std::uint64_t next_seq = handled_seq;
		for (unsigned spin = 0; spin < 4000u; ++spin) {
			next_seq = job_seq_.load(std::memory_order_acquire);
			if (next_seq != handled_seq || stop_flag_.load(std::memory_order_acquire)) break;
			CpuSpinYield();
		}
		if (next_seq == handled_seq && !stop_flag_.load(std::memory_order_acquire)) {
			std::unique_lock<std::mutex> lock(mutex_);
			worker_sleeping_.store(true, std::memory_order_seq_cst);
			cv_work_.wait(lock, [this, handled_seq, &next_seq] {
				next_seq = job_seq_.load(std::memory_order_seq_cst);
				return stop_flag_.load(std::memory_order_acquire) || next_seq != handled_seq;
			});
			worker_sleeping_.store(false, std::memory_order_relaxed);
		}
		if (next_seq == handled_seq && stop_flag_.load(std::memory_order_acquire)) break;
		const Job job = job_;
		scaler_.ScaleBandEx(job.src, job.src_stride_words, job.src_w, job.src_h,
			job.mode, job.crt, job.dst, job.dst_stride_words,
			job.oy_begin, job.oy_end, job.write_pillarboxes, job.frame_token,
			job.overlay, job.format, job.palette);
		WindowWriteFence();
		handled_seq = next_seq;
		done_seq_.store(handled_seq, std::memory_order_seq_cst);
		if (waiter_sleeping_.load(std::memory_order_seq_cst)) {
			std::lock_guard<std::mutex> lock(mutex_);
			cv_done_.notify_one();
		}
	}
#endif
#if defined(__linux__)
	if (rt_set) {
		struct sched_param normal = {};
		(void)pthread_setschedparam(pthread_self(), SCHED_OTHER, &normal);
	}
#endif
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

#if defined(__linux__)
namespace {

bool IsCortexA76Cpu(int cpu)
{
	char path[96];
	std::snprintf(path, sizeof(path),
		"/sys/devices/system/cpu/cpu%d/regs/identification/midr_el1", cpu);
	std::FILE* f = std::fopen(path, "r");
	if (!f) return false;
	char buf[64] = {};
	const std::size_t n = std::fread(buf, 1, sizeof(buf) - 1, f);
	std::fclose(f);
	if (n == 0) return false;
	char* end = nullptr;
	const unsigned long long midr = std::strtoull(buf, &end, 0);
	if (end == buf) return false;
	const unsigned implementer = static_cast<unsigned>((midr >> 24) & 0xFFull);
	const unsigned part = static_cast<unsigned>((midr >> 4) & 0xFFFull);
	// ARM Ltd (0x41) Cortex-A76 (0xD0B)
	return implementer == 0x41u && part == 0xD0Bu;
}

bool IsCortexA55Cpu(int cpu)
{
	char path[96];
	std::snprintf(path, sizeof(path),
		"/sys/devices/system/cpu/cpu%d/regs/identification/midr_el1", cpu);
	std::FILE* f = std::fopen(path, "r");
	if (!f) return false;
	char buf[64] = {};
	const std::size_t n = std::fread(buf, 1, sizeof(buf) - 1, f);
	std::fclose(f);
	if (n == 0) return false;
	char* end = nullptr;
	const unsigned long long midr = std::strtoull(buf, &end, 0);
	if (end == buf) return false;
	const unsigned implementer = static_cast<unsigned>((midr >> 24) & 0xFFull);
	const unsigned part = static_cast<unsigned>((midr >> 4) & 0xFFFull);
	// ARM Ltd (0x41) Cortex-A55 (0xD05)
	return implementer == 0x41u && part == 0xD05u;
}

} // namespace
#endif

namespace {

bool SlotRunsRoutine(const CoreCpuSlot& slot, const char* routine)
{
	if (!routine) return false;
	if (slot.mode == "exclusive") return slot.routine == routine;
	if (slot.mode == "pipeline") {
		return std::find(slot.routines.begin(), slot.routines.end(), routine) != slot.routines.end();
	}
	return false;
}

bool HidContainsUsage(const std::array<std::uint8_t, 8>& report, std::uint8_t usage)
{
	for (std::size_t i = 2; i < report.size(); ++i) {
		if (report[i] == usage) return true;
	}
	return false;
}

bool IsHdmiRoutine(const std::string& routine)
{
	return routine == "fes.routine.hdmi_scanout" || routine == "fes.routine.hdmi_helper";
}

} // namespace

ResolvedLinuxCpuSlots MapLinuxAppCoreSlots(const std::vector<LinuxCpuSlotEntry>& available)
{
	ResolvedLinuxCpuSlots out;
	if (available.empty()) return out;

	std::vector<int> a76_cpus;
	std::vector<int> nonzero_a55_cpus;
	const int os_cpu = available.front().cpu;
	for (const auto& entry : available) {
		if (entry.cpu < 0) continue;
		if (entry.is_cortex_a76) a76_cpus.push_back(entry.cpu);
		if (entry.is_cortex_a55 && entry.cpu != 0 && (available.size() == 1u || entry.cpu != os_cpu)) {
			nonzero_a55_cpus.push_back(entry.cpu);
		}
	}
	std::sort(a76_cpus.begin(), a76_cpus.end());
	std::sort(nonzero_a55_cpus.begin(), nonzero_a55_cpus.end());

	if (!a76_cpus.empty() || !nonzero_a55_cpus.empty()) {
		if (!a76_cpus.empty()) out.perf1_cpu = a76_cpus.back();
		if (a76_cpus.size() >= 2u) out.perf0_cpu = a76_cpus[a76_cpus.size() - 2u];
		if (!nonzero_a55_cpus.empty()) out.eff0_cpu = nonzero_a55_cpus.front();
		return out;
	}

	if (available.size() == 1u) {
		out.perf1_cpu = available.front().cpu;
		return out;
	}
	out.perf1_cpu = available.back().cpu;
	if (available.size() >= 3u) out.perf0_cpu = available[available.size() - 2u].cpu;
	if (available.size() >= 4u) out.eff0_cpu = available[available.size() - 3u].cpu;
	return out;
}

ResolvedLinuxCpuSlots DetectLinuxAppCoreSlots()
{
	std::vector<LinuxCpuSlotEntry> entries;
#if defined(__linux__)
	cpu_set_t available_cpus;
	CPU_ZERO(&available_cpus);
	if (sched_getaffinity(0, sizeof(available_cpus), &available_cpus) == 0) {
		for (int cpu = 0; cpu < CPU_SETSIZE; ++cpu) {
			if (!CPU_ISSET(cpu, &available_cpus)) continue;
			LinuxCpuSlotEntry e;
			e.cpu = cpu;
			e.is_cortex_a76 = IsCortexA76Cpu(cpu);
			e.is_cortex_a55 = IsCortexA55Cpu(cpu);
			entries.push_back(e);
		}
	}
#endif
	return MapLinuxAppCoreSlots(entries);
}

CpuHdmiSlotPolicy ResolveLinuxCpuHdmiSlotPolicy(
	const CoreDescriptor& descriptor, const ResolvedLinuxCpuSlots& hw_slots)
{
	const ResolvedCoreCpuTopology topo = ResolveCoreCpuTopology(descriptor);
	struct NamedSlot {
		const char* name;
		const CoreCpuSlot* slot;
		int cpu;
	};
	const std::array<NamedSlot, 3> slots = {{
		{"perf1", &topo.perf1, hw_slots.perf1_cpu},
		{"perf0", &topo.perf0, hw_slots.perf0_cpu},
		{"eff0", &topo.eff0, hw_slots.eff0_cpu},
	}};

	int scanout_idx = -1;
	int helper_idx = -1;
	for (int i = 0; i < static_cast<int>(slots.size()); ++i) {
		if (scanout_idx < 0 && SlotRunsRoutine(*slots[static_cast<std::size_t>(i)].slot, "fes.routine.hdmi_scanout")) {
			scanout_idx = i;
		}
		if (helper_idx < 0 && SlotRunsRoutine(*slots[static_cast<std::size_t>(i)].slot, "fes.routine.hdmi_helper")) {
			helper_idx = i;
		}
	}

	CpuHdmiSlotPolicy policy;
	if (scanout_idx < 0) {
		policy.enabled = false;
		policy.primary_cpu = -1;
		policy.allow_helper = false;
		policy.helper_cpu = -1;
		return policy;
	}

	policy.enabled = true;
	policy.primary_cpu = slots[static_cast<std::size_t>(scanout_idx)].cpu;
	if (helper_idx >= 0 && helper_idx != scanout_idx) {
		const int candidate = slots[static_cast<std::size_t>(helper_idx)].cpu;
		policy.allow_helper = true;
		policy.helper_cpu = (candidate >= 0 && candidate != policy.primary_cpu) ? candidate : -1;
	} else {
		policy.allow_helper = false;
		policy.helper_cpu = -1;
	}
	return policy;
}

CpuHdmiSlotPolicy ResolveLinuxCpuHdmiSlotPolicy(const CoreDescriptor& descriptor)
{
	return ResolveLinuxCpuHdmiSlotPolicy(descriptor, DetectLinuxAppCoreSlots());
}

namespace {

bool SlotHasCustomRoutine(const CoreCpuSlot& slot)
{
	if (slot.mode == "exclusive") {
		return native::IsCustomAppCoreRoutine(slot.routine);
	}
	if (slot.mode == "pipeline") {
		for (const auto& r : slot.routines) {
			if (native::IsCustomAppCoreRoutine(r)) return true;
		}
	}
	return false;
}

bool DescriptorDeclaresInterface(const CoreDescriptor& descriptor, const char* id)
{
	for (const auto& item : descriptor.interfaces) {
		if (item.id == id) return true;
	}
	return false;
}

bool ReadFileExactReadOnly(const std::string& path, std::uint64_t expected_size,
	std::vector<unsigned char>* out, Error* err)
{
#if defined(__linux__)
	const int fd = open(path.c_str(), O_RDONLY | O_NOFOLLOW | O_CLOEXEC);
	if (fd < 0) {
		if (err) *err = {ErrorCode::io_failed, "failed to open media file read-only", "media"};
		return false;
	}
	struct stat st{};
	if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode)) {
		close(fd);
		if (err) *err = {ErrorCode::io_failed, "media path is not a regular file", "media"};
		return false;
	}
	const std::uint64_t actual = static_cast<std::uint64_t>(st.st_size);
	const std::uint64_t size = expected_size > 0 ? expected_size : actual;
	if (size > actual) {
		close(fd);
		if (err) *err = {ErrorCode::invalid_request, "media file smaller than expected size", "media"};
		return false;
	}
	out->assign(static_cast<std::size_t>(size), 0);
	std::uint64_t done = 0;
	while (done < size) {
		const ssize_t n = pread(fd, out->data() + done, static_cast<std::size_t>(size - done),
			static_cast<off_t>(done));
		if (n < 0 && errno == EINTR) continue;
		if (n <= 0) {
			close(fd);
			if (err) *err = {ErrorCode::io_failed, "failed reading media file", "media"};
			return false;
		}
		done += static_cast<std::uint64_t>(n);
	}
	close(fd);
	return true;
#else
	(void)path;
	(void)expected_size;
	(void)out;
	if (err) *err = {ErrorCode::unsupported_target, "media ring requires Linux", "media"};
	return false;
#endif
}

Error SelectDurableLayout(const CoreDescriptor& descriptor, std::uint32_t unit,
	std::uint32_t size, native::MediaDataLayout* out)
{
	if (unit == native::generated::FesComputerPcFloppyUnitA ||
		unit == native::generated::FesComputerPcFloppyUnitB) {
		if (!native::PcFloppySizeAdmitted(size)) {
			return {ErrorCode::invalid_request, "unsupported floppy size for durable record", "media_data"};
		}
		*out = native::MediaDataLayout::pc386_floppy;
		return {};
	}
	if (DescriptorDeclaresInterface(descriptor, native::generated::FesComputerInterfaceMediaC64DiskID)) {
		*out = native::MediaDataLayout::c64_disk;
		return {};
	}
	if (DescriptorDeclaresInterface(descriptor, native::generated::FesComputerInterfaceMediaPcxtFloppyID)) {
		*out = native::MediaDataLayout::pcxt_floppy;
		return {};
	}
	if (DescriptorDeclaresInterface(descriptor, native::generated::FesComputerInterfaceMediaAtariStFloppyID)) {
		*out = native::MediaDataLayout::atari_st;
		return {};
	}
	if (descriptor.core.id.compare(0, 7, "mister.") == 0) {
		*out = native::MediaDataLayout::mister_save;
		return {};
	}
	if (size <= native::generated::FesDe25SaveMemoryMaxBytes) {
		*out = native::MediaDataLayout::save_memory;
		return {};
	}
	if (native::PcFloppySizeAdmitted(size)) {
		*out = native::MediaDataLayout::pc386_floppy;
		return {};
	}
	if (size == native::generated::FesComputerC64DiskBytes) {
		*out = native::MediaDataLayout::c64_disk;
		return {};
	}
	if (native::InferAtariStGeometry(size)) {
		*out = native::MediaDataLayout::atari_st;
		return {};
	}
	return {ErrorCode::invalid_request, "unsupported library media size for durable record", "media_data"};
}

} // namespace

bool HasCustomAppCoreRoutines(const CoreDescriptor& descriptor)
{
	if (descriptor.target.platform != "de25_nano" || descriptor.format != 6 || !descriptor.has_cpu) {
		return false;
	}
	const ResolvedCoreCpuTopology topo = ResolveCoreCpuTopology(descriptor);
	return SlotHasCustomRoutine(topo.perf1) ||
		SlotHasCustomRoutine(topo.perf0) ||
		SlotHasCustomRoutine(topo.eff0);
}

LinuxAppCoreSlotSession::PreparedMediaUnit::~PreparedMediaUnit()
{
#if defined(__linux__)
	if (fd >= 0) close(fd);
#endif
	fd = -1;
}

LinuxAppCoreSlotSession::PreparedMediaUnit::PreparedMediaUnit(PreparedMediaUnit&& other) noexcept
	: unit(other.unit),
	  kind(other.kind),
	  fd(other.fd),
	  size(other.size),
	  max_bytes(other.max_bytes),
	  writable(other.writable),
	  dirty(other.dirty),
	  base_bytes(std::move(other.base_bytes)),
	  buffer(std::move(other.buffer)),
	  durable_file(std::move(other.durable_file)),
	  durable_record(std::move(other.durable_record)),
	  durable_layout(other.durable_layout),
	  ata_base(std::move(other.ata_base)),
	  ata_delta_file(std::move(other.ata_delta_file)),
	  ata_delta(std::move(other.ata_delta)),
	  ata_identity(std::move(other.ata_identity)),
	  ata_dirty_chunks(std::move(other.ata_dirty_chunks))
{
	other.fd = -1;
	other.dirty = false;
}

LinuxAppCoreSlotSession::PreparedMediaUnit&
LinuxAppCoreSlotSession::PreparedMediaUnit::operator=(PreparedMediaUnit&& other) noexcept
{
	if (this == &other) return *this;
#if defined(__linux__)
	if (fd >= 0) close(fd);
#endif
	unit = other.unit;
	kind = other.kind;
	fd = other.fd;
	size = other.size;
	max_bytes = other.max_bytes;
	writable = other.writable;
	dirty = other.dirty;
	base_bytes = std::move(other.base_bytes);
	buffer = std::move(other.buffer);
	durable_file = std::move(other.durable_file);
	durable_record = std::move(other.durable_record);
	durable_layout = other.durable_layout;
	ata_base = std::move(other.ata_base);
	ata_delta_file = std::move(other.ata_delta_file);
	ata_delta = std::move(other.ata_delta);
	ata_identity = std::move(other.ata_identity);
	ata_dirty_chunks = std::move(other.ata_dirty_chunks);
	other.fd = -1;
	other.dirty = false;
	return *this;
}

Error LinuxAppCoreSlotSession::PrepareReadOnlyMediaUnit(std::uint32_t unit, const std::string& path,
	std::uint64_t expected_size, const std::string& expected_sha256,
	PreparedMediaUnit* out)
{
	if (!out || path.empty()) return {ErrorCode::invalid_request, "invalid read-only media unit", "media"};
	PreparedMediaUnit prepared;
	prepared.unit = unit;
	prepared.kind = PreparedMediaUnit::Kind::memory_ro;
	prepared.writable = false;
	Error err;
	if (!ReadFileExactReadOnly(path, expected_size, &prepared.buffer, &err)) {
		return err;
	}
	if (!expected_sha256.empty()) {
		native::Sha256 hash;
		if (!prepared.buffer.empty()) {
			hash.Update(prepared.buffer.data(), prepared.buffer.size());
		}
		if (native::Sha256Hex(hash.Final()) != expected_sha256) {
			return {ErrorCode::invalid_request, "read-only media source digest mismatch", "admission"};
		}
	}
	prepared.size = prepared.buffer.size();
	prepared.max_bytes = prepared.size;
	*out = std::move(prepared);
	return {};
}

Error LinuxAppCoreSlotSession::PrepareLibraryMediaUnit(const CoreDescriptor& descriptor,
	std::uint32_t unit, const std::string& path, std::uint32_t size,
	const std::string& data_root, const MediaDataBinding& binding,
	PreparedMediaUnit* out)
{
	if (!out || path.empty() || data_root.empty() || size == 0) {
		return {ErrorCode::invalid_request, "invalid library media unit", "media_data"};
	}
	native::MediaDataLayout layout = native::MediaDataLayout::atari_st;
	Error err = SelectDurableLayout(descriptor, unit, size, &layout);
	if (!err.ok()) return err;
	const std::uint8_t ns_unit =
		(unit == native::generated::FesComputerPcFloppyUnitA ||
		 unit == native::generated::FesComputerPcFloppyUnitB) ?
		native::kPc386FloppyNamespaceUnit : static_cast<std::uint8_t>(unit);
	native::MediaDataIdentity identity{descriptor.core.id, binding.game_id, binding.base_media_id, ns_unit};
	if (!native::ValidMediaDataIdentity(identity)) {
		return {ErrorCode::invalid_request, "invalid library media identity", "media_data"};
	}
	PreparedMediaUnit prepared;
	prepared.unit = unit;
	prepared.kind = PreparedMediaUnit::Kind::durable_record;
	prepared.durable_layout = layout;
	prepared.writable = true;
	if (!ReadFileExactReadOnly(path, size, &prepared.base_bytes, &err)) {
		return err;
	}
	if (!binding.base_media_id.empty()) {
		native::Sha256 hash;
		hash.Update(prepared.base_bytes.data(), prepared.base_bytes.size());
		if (native::Sha256Hex(hash.Final()) != binding.base_media_id) {
			return {ErrorCode::invalid_request, "library media source digest mismatch", "admission"};
		}
	}
	err = native::MediaDataFile::Open(data_root, identity, &prepared.durable_file);
	if (err.ok()) err = prepared.durable_file->Read(&prepared.durable_record);
	if (err.ok()) err = native::ExpectMediaDataLayout(&prepared.durable_record, layout);
	if (err.ok() && !prepared.durable_record.bytes.empty() &&
		prepared.durable_record.bytes.size() != size) {
		err = {ErrorCode::incompatible_data, "saved media size differs from immutable base", "media_data"};
	}
	if (err.ok()) err = prepared.durable_file->CheckWritable();
	if (!err.ok()) return err;
	prepared.buffer = prepared.durable_record.bytes.empty() ?
		prepared.base_bytes : prepared.durable_record.bytes;
	prepared.size = size;
	prepared.max_bytes = size;
	prepared.dirty = false;
	*out = std::move(prepared);
	return {};
}

Error LinuxAppCoreSlotSession::PrepareAtaMediaUnit(const std::string& core_id,
	const std::string& game_id, std::uint32_t unit, const AtaDiskImage& disk,
	PreparedMediaUnit* out)
{
	if (!out || disk.path.empty() || disk.data_root.empty() || disk.size == 0) {
		return {ErrorCode::invalid_request, "invalid ATA media unit", "media_data"};
	}
	native::MediaDataIdentity identity{core_id, game_id, disk.base_media_id, 0};
	if (!native::ValidMediaDataIdentity(identity)) {
		return {ErrorCode::invalid_request, "invalid ATA media identity", "media_data"};
	}
	PreparedMediaUnit prepared;
	prepared.unit = unit;
	prepared.kind = PreparedMediaUnit::Kind::ata_delta;
	prepared.writable = true;
	prepared.size = disk.size;
	prepared.max_bytes = disk.size;
	prepared.ata_identity = identity;
	Error err = native::AtaBaseImage::Open(disk.path, disk.size, &prepared.ata_base,
		native::generated::FesDe25AtaPagedMaxBytes);
	if (err.ok()) err = prepared.ata_base->Verify(disk.base_media_id);
	if (err.ok()) err = native::AtaDeltaFile::Open(disk.data_root, identity, disk.size,
		&prepared.ata_delta_file, native::generated::FesDe25AtaPagedMaxBytes);
	if (err.ok()) err = prepared.ata_delta_file->Read(&prepared.ata_delta);
	if (err.ok()) err = prepared.ata_delta_file->CheckWritable();
	if (!err.ok()) return err;
	prepared.dirty = false;
	*out = std::move(prepared);
	return {};
}

Error LinuxAppCoreSlotSession::RefreshPreparedMediaUnit(PreparedMediaUnit* prepared)
{
	if (!prepared) return {};
	if (prepared->kind == PreparedMediaUnit::Kind::durable_record && prepared->durable_file) {
		Error err = prepared->durable_file->Read(&prepared->durable_record);
		if (err.ok()) err = native::ExpectMediaDataLayout(&prepared->durable_record, prepared->durable_layout);
		if (err.ok() && !prepared->durable_record.bytes.empty() &&
			prepared->durable_record.bytes.size() != prepared->size) {
			err = {ErrorCode::incompatible_data, "saved media size differs from immutable base", "media_data"};
		}
		if (!err.ok()) return err;
		prepared->buffer = prepared->durable_record.bytes.empty() ?
			prepared->base_bytes : prepared->durable_record.bytes;
		prepared->dirty = false;
	} else if (prepared->kind == PreparedMediaUnit::Kind::ata_delta && prepared->ata_delta_file) {
		Error err = prepared->ata_delta_file->Read(&prepared->ata_delta);
		if (!err.ok()) return err;
		prepared->ata_dirty_chunks.clear();
		prepared->dirty = false;
	}
	return {};
}

LinuxAppCoreSlotSession::~LinuxAppCoreSlotSession()
{
	Stop();
	(void)FlushMediaUnits();
	CloseAllMediaUnits();
}

void LinuxAppCoreSlotSession::Start(const CoreDescriptor& descriptor)
{
	Start(descriptor, DetectLinuxAppCoreSlots(), {}, nullptr, {});
}

void LinuxAppCoreSlotSession::Start(const CoreDescriptor& descriptor, const ResolvedLinuxCpuSlots& hw_slots)
{
	Start(descriptor, hw_slots, {}, nullptr, {});
}

void LinuxAppCoreSlotSession::Start(const CoreDescriptor& descriptor, const std::vector<std::uint8_t>& appcore_elf)
{
	Start(descriptor, DetectLinuxAppCoreSlots(), appcore_elf, nullptr, {});
}

void LinuxAppCoreSlotSession::Start(const CoreDescriptor& descriptor, const ResolvedLinuxCpuSlots& hw_slots,
	const std::vector<std::uint8_t>& appcore_elf,
	std::unique_ptr<CpuHdmiBackend> presenter_backend)
{
	Start(descriptor, hw_slots, appcore_elf, std::move(presenter_backend), {});
}

void LinuxAppCoreSlotSession::Start(const CoreDescriptor& descriptor, const ResolvedLinuxCpuSlots& hw_slots,
	const std::vector<std::uint8_t>& appcore_elf,
	std::unique_ptr<CpuHdmiBackend> presenter_backend,
	std::vector<PreparedMediaUnit> initial_media,
	int pregranted_coherent_fd)
{
	Stop();
	{
		std::lock_guard<std::mutex> mlock(media_mu_);
		CloseAllMediaUnitsLocked();
		for (auto& unit : initial_media) {
			const std::uint32_t id = unit.unit;
			media_units_[id] = std::move(unit);
		}
	}
	const ResolvedCoreCpuTopology topo = ResolveCoreCpuTopology(descriptor);
	{
		std::lock_guard<std::mutex> lock(mu_);
		stop_requested_ = false;
		has_usb_input_ = false;
		work_epoch_ = 0;
		pending_events_.clear();
		snapshot_ = {};
		snapshot_.armed = true;
	}

	native::ParsedAppCoreELF parsed_elf;
	bool has_parsed_elf = false;
	if (descriptor.has_cpu && descriptor.cpu.has_binary && !appcore_elf.empty()) {
		if (native::ValidateAppCoreELF(appcore_elf.data(), appcore_elf.size(), &parsed_elf).ok()) {
			has_parsed_elf = true;
		}
	}

	// Phase 3: create session-wide inter-slot shared arena memfd (shared across all custom workers).
	if (has_parsed_elf) {
		const std::size_t req_shared = std::max<std::size_t>(
			4096u, static_cast<std::size_t>(descriptor.cpu.binary.shared_bytes));
		shared_memfd_ = linux_os::CreateAppCoreMemfd("fes-appcore-shared", req_shared);
		if (shared_memfd_ >= 0) {
			void* sm = mmap(nullptr, req_shared, PROT_READ | PROT_WRITE, MAP_SHARED, shared_memfd_, 0);
			if (sm != MAP_FAILED) {
				std::memset(sm, 0, req_shared);
				shared_parent_map_ = static_cast<std::uint8_t*>(sm);
				shared_bytes_ = req_shared;
			} else {
				close(shared_memfd_);
				shared_memfd_ = -1;
			}
		}
	}

	// Phase 3: create session-wide dual-alias JIT memfd when jit_bytes > 0.
	const std::uint64_t jit_bytes = (descriptor.has_cpu && descriptor.cpu.has_binary) ?
		descriptor.cpu.binary.jit_bytes : 0;
	if (has_parsed_elf && jit_bytes > 0) {
		jit_memfd_ = linux_os::CreateAppCoreMemfd("fes-appcore-jit", static_cast<std::size_t>(jit_bytes));
		if (jit_memfd_ >= 0) {
			void* jm = mmap(nullptr, static_cast<std::size_t>(jit_bytes),
				PROT_READ | PROT_WRITE, MAP_SHARED, jit_memfd_, 0);
			if (jm != MAP_FAILED) {
				jit_parent_map_ = static_cast<std::uint8_t*>(jm);
				jit_bytes_ = static_cast<std::size_t>(jit_bytes);
			} else {
				close(jit_memfd_);
				jit_memfd_ = -1;
			}
		}
	}

	// Phase 4: adopt the coherent arena grant FD allocated by NativeHardware
	// while the core was held (before driver_->Start). The session closes its
	// duplicate in Stop()/CleanupPresenterAndJITLocked() before hardware quiesce.
	const std::uint64_t coherent_bytes = (descriptor.has_cpu && descriptor.cpu.has_fpga_coupling) ?
		descriptor.cpu.fpga_coupling.coherent_bytes : 0;
	if (has_parsed_elf && coherent_bytes > 0 && pregranted_coherent_fd >= 0) {
		coherent_fd_ = pregranted_coherent_fd;
		coherent_bytes_ = coherent_bytes;
	} else if (pregranted_coherent_fd >= 0) {
		close(pregranted_coherent_fd);
	}

	// Phase 3: initialize unspoofable host-only presenter storage when perf1 has scanout_role="presenter".
	const bool perf1_presenter = descriptor.has_cpu && topo.perf1.scanout_role == "presenter" &&
		topo.perf1.mode == "exclusive" && native::IsCustomAppCoreRoutine(topo.perf1.routine);
	if (perf1_presenter && has_parsed_elf) {
		std::lock_guard<std::mutex> plock(presenter_mu_);
		presenter_slots_fd_ = linux_os::CreateAppCoreMemfd("fes-pres-slots", linux_os::kAppCorePresenterSlotsBytes);
		presenter_overlay_fd_ = linux_os::CreateAppCoreMemfd("fes-pres-ov", CpuHdmiScaler::kOverlayViewBytes);
		if (presenter_slots_fd_ >= 0 && presenter_overlay_fd_ >= 0) {
			void* pm = mmap(nullptr, linux_os::kAppCorePresenterSlotsBytes,
				PROT_READ | PROT_WRITE, MAP_SHARED, presenter_slots_fd_, 0);
			void* om = mmap(nullptr, CpuHdmiScaler::kOverlayViewBytes,
				PROT_READ | PROT_WRITE, MAP_SHARED, presenter_overlay_fd_, 0);
			if (pm != MAP_FAILED && om != MAP_FAILED) {
				std::memset(pm, 0, linux_os::kAppCorePresenterSlotsBytes);
				std::memset(om, 0, CpuHdmiScaler::kOverlayViewBytes);
				presenter_slots_map_ = static_cast<std::uint8_t*>(pm);
				presenter_overlay_map_ = static_cast<std::uint8_t*>(om);
				for (int i = 0; i < 3; ++i) {
					presenter_overlay_bufs_[i].reset(new std::uint32_t[CpuHdmiScaler::kOutWidth * CpuHdmiScaler::kOutHeight]());
				}
				presenter_front_ov_idx_ = -1;
				presenter_overlay_visible_ = false;
				presenter_ov_front_slot_ = 0;
				presenter_has_raw_ = false;
				presenter_last_cropped_ = false;
				presenter_crop_allowed_ = true;
				presenter_disp_seq_ = 0;
				if (presenter_backend != nullptr) {
					CpuHdmiMapping m{};
					if (presenter_backend->Open(&m).ok()) {
						presenter_mapping_ = m;
						presenter_backend_ = std::move(presenter_backend);
						std::uint8_t back = 1;
						(void)presenter_backend_->BackSlot(&back);
						presenter_hw_front_slot_ = back ^ 1u;
					} else {
						presenter_backend->Close();
					}
				}
			}
		}
	}

	auto is_jit_exec = [&](const char* name) -> bool {
		if (!descriptor.has_cpu || !descriptor.cpu.has_binary) return false;
		for (const auto& s : descriptor.cpu.binary.jit_exec_slots) {
			if (s == name) return true;
		}
		return false;
	};

	std::vector<SlotWorker*> workers_to_start;
	auto maybe_add = [&](const char* name, const CoreCpuSlot& cfg, int cpu) {
		if (cfg.mode == "off") return;
		auto worker = std::make_unique<SlotWorker>();
		worker->name = name;
		worker->mode = cfg.mode;
		worker->max_step_us = cfg.max_step_us;
		worker->cpu = cpu;
		const bool map_mmio = descriptor.has_cpu && descriptor.cpu.has_fpga_coupling &&
			descriptor.cpu.fpga_coupling.mmio_aperture == "core-64k";
		const std::uint64_t scratch = descriptor.has_cpu && descriptor.cpu.has_binary ?
			descriptor.cpu.binary.scratch_bytes : 0;
		const std::uint64_t shared = shared_bytes_ > 0 ? shared_bytes_ :
			(descriptor.has_cpu && descriptor.cpu.has_binary ? descriptor.cpu.binary.shared_bytes : 65536);
		auto add_routine = [&](const std::string& r) {
			if (r.empty() || IsHdmiRoutine(r)) return;
			std::string exp_name;
			if (native::ExtractCustomAppCoreName(r, &exp_name)) {
				if (has_parsed_elf) {
					std::uint32_t slot_id = 0;
					if (std::strcmp(name, "perf0") == 0) slot_id = 1;
					else if (std::strcmp(name, "perf1") == 0) slot_id = 2;
					linux_os::AppCoreHostStartOptions opts;
					opts.scratch_bytes = scratch;
					opts.shared_bytes = shared;
					opts.external_shared_fd = shared_memfd_;
					opts.jit_bytes = (jit_memfd_ >= 0) ? jit_bytes : 0;
					opts.external_jit_fd = jit_memfd_;
					opts.allow_jit_exec = (jit_memfd_ >= 0) && is_jit_exec(name);
					opts.coherent_bytes = (coherent_fd_ >= 0) ? coherent_bytes_ : 0;
					opts.external_coherent_fd = coherent_fd_;
					opts.map_mmio_core = map_mmio;
					opts.pin_cpu = cpu;
					opts.slot_id = slot_id;
					int cap_fd = -1;
					const bool slot_presenter = perf1_presenter && std::strcmp(name, "perf1") == 0 &&
						presenter_slots_map_ != nullptr;
					if (slot_presenter) {
						opts.is_presenter = true;
						opts.external_presenter_slots_fd = presenter_slots_fd_;
						opts.initial_back_slot = 1;
						opts.initial_crop_allowed = 1;
						std::uint64_t cap_off = 0, cap_bytes = 0;
						if (presenter_backend_ != nullptr &&
							presenter_backend_->DuplicateCaptureWindow(&cap_fd, &cap_off, &cap_bytes).ok() &&
							cap_fd >= 0) {
							opts.external_capture_fd = cap_fd;
							opts.capture_view_offset = cap_off;
							opts.capture_view_bytes = cap_bytes;
						}
					}
					auto host = std::make_unique<linux_os::AppCoreHostProcess>();
					const Error herr = host->StartELF(parsed_elf, exp_name, cfg.mode == "exclusive", opts);
					if (cap_fd >= 0) close(cap_fd);
					if (herr.ok()) {
						if (slot_presenter) {
							std::lock_guard<std::mutex> plock(presenter_mu_);
							presenter_host_ = host.get();
							UpdatePresenterViewportLocked();
							presenter_stop_.store(false, std::memory_order_release);
							has_custom_presenter_.store(true, std::memory_order_release);
							presenter_thread_ = std::thread(&LinuxAppCoreSlotSession::RunPresenterLoop, this);
						}
						custom_hosts_.push_back(std::move(host));
					}
				}
				return;
			}
			worker->routines.push_back(r);
		};
		if (cfg.mode == "exclusive") {
			add_routine(cfg.routine);
		} else if (cfg.mode == "pipeline") {
			for (const auto& r : cfg.routines) add_routine(r);
		}
		if (worker->routines.empty()) return;
		for (const auto& r : worker->routines) {
			if (r == "fes.routine.usb_input") {
				std::lock_guard<std::mutex> lock(mu_);
				has_usb_input_ = true;
				break;
			}
		}
		workers_to_start.push_back(worker.get());
		slots_.push_back(std::move(worker));
	};

	maybe_add("perf1", topo.perf1, hw_slots.perf1_cpu);
	maybe_add("perf0", topo.perf0, hw_slots.perf0_cpu);
	maybe_add("eff0", topo.eff0, hw_slots.eff0_cpu);

	{
		std::lock_guard<std::mutex> lock(mu_);
		PublishInputSnapshotLocked();
	}
	if (!custom_hosts_.empty() && shared_parent_map_ != nullptr &&
		shared_bytes_ >= sizeof(linux_os::AppCoreMediaRing)) {
		media_stop_.store(false, std::memory_order_release);
		media_thread_ = std::thread(&LinuxAppCoreSlotSession::RunMediaLoop, this);
	}
	for (SlotWorker* raw : workers_to_start) {
		raw->running.store(true, std::memory_order_release);
		raw->thread = std::thread(&LinuxAppCoreSlotSession::RunSlot, this, raw);
	}
}

void LinuxAppCoreSlotSession::CleanupPresenterAndJITLocked()
{
	if (presenter_slots_fd_ != -2 && presenter_slots_map_ != nullptr && presenter_slots_map_ != MAP_FAILED) {
		munmap(presenter_slots_map_, linux_os::kAppCorePresenterSlotsBytes);
	}
	presenter_slots_map_ = nullptr;
	if (presenter_slots_fd_ >= 0) {
		close(presenter_slots_fd_);
	}
	presenter_slots_fd_ = -1;
	if (presenter_overlay_map_ != nullptr && presenter_overlay_map_ != MAP_FAILED) {
		munmap(presenter_overlay_map_, CpuHdmiScaler::kOverlayViewBytes);
		presenter_overlay_map_ = nullptr;
	}
	if (presenter_overlay_fd_ >= 0) {
		close(presenter_overlay_fd_);
		presenter_overlay_fd_ = -1;
	}
	for (auto& b : presenter_overlay_bufs_) b.reset();
	presenter_front_ov_idx_ = -1;
	presenter_overlay_visible_ = false;
	presenter_has_raw_ = false;
	presenter_host_ = nullptr;
	if (presenter_backend_) {
		presenter_backend_->Close();
		presenter_backend_.reset();
	}
	presenter_mapping_ = {};
	if (jit_parent_map_ != nullptr && jit_parent_map_ != MAP_FAILED) {
		linux_os::SecureZeroMemory(jit_parent_map_, jit_bytes_);
		munmap(jit_parent_map_, jit_bytes_);
		jit_parent_map_ = nullptr;
	}
	jit_bytes_ = 0;
	if (jit_memfd_ >= 0) {
		close(jit_memfd_);
		jit_memfd_ = -1;
	}
	if (coherent_fd_ >= 0) {
		close(coherent_fd_);
		coherent_fd_ = -1;
	}
	coherent_bytes_ = 0;
	if (shared_parent_map_ != nullptr && shared_parent_map_ != MAP_FAILED) {
		munmap(shared_parent_map_, shared_bytes_);
		shared_parent_map_ = nullptr;
	}
	shared_bytes_ = 0;
	if (shared_memfd_ >= 0) {
		close(shared_memfd_);
		shared_memfd_ = -1;
	}
}

void LinuxAppCoreSlotSession::Stop()
{
	{
		std::lock_guard<std::mutex> lock(mu_);
		stop_requested_ = true;
		has_usb_input_ = false;
		pending_events_.clear();
	}
	cv_.notify_all();
	media_stop_.store(true, std::memory_order_release);
	media_cv_.notify_all();
	presenter_stop_.store(true, std::memory_order_release);
	has_custom_presenter_.store(false, std::memory_order_release);
	for (auto& host : custom_hosts_) {
		if (host) (void)host->Stop(5);
	}
	if (presenter_thread_.joinable()) {
		presenter_thread_.join();
	}
	if (media_thread_.joinable()) {
		media_thread_.join();
	}
	for (auto& slot : slots_) {
		if (slot && slot->thread.joinable()) slot->thread.join();
		if (slot) slot->running.store(false, std::memory_order_release);
	}
	slots_.clear();
	custom_hosts_.clear();
	// Drain any final requests queued before worker exit so dirty durable writes
	// are captured before shared memory is torn down and FlushMediaUnits runs.
	(void)ServiceMediaRingOnce();
	{
		std::lock_guard<std::mutex> mlock(media_mu_);
		bool any_dirty = false;
		for (const auto& kv : media_units_) {
			if (kv.second.dirty) { any_dirty = true; break; }
		}
		if (!any_dirty) CloseAllMediaUnitsLocked();
	}
	std::lock_guard<std::mutex> plock(presenter_mu_);
	CleanupPresenterAndJITLocked();
}

void LinuxAppCoreSlotSession::UpdatePresenterViewportLocked()
{
	if (presenter_host_ == nullptr || presenter_host_->control() == nullptr) return;
	struct {
		std::uint16_t x, y, w, h;
		std::uint32_t focused;
		std::uint32_t crop_allowed;
	} hint{};
	hint.w = CpuHdmiScaler::kOutWidth;
	hint.h = CpuHdmiScaler::kOutHeight;
	hint.focused = presenter_overlay_visible_ ? 1u : 0u;
	hint.crop_allowed = (!presenter_overlay_visible_ && presenter_crop_allowed_) ? 1u : 0u;
	presenter_host_->UpdateViewportHint(&hint, sizeof(hint));
	presenter_host_->control()->present_crop_allowed.store(hint.crop_allowed, std::memory_order_release);
}

void LinuxAppCoreSlotSession::RunPresenterLoop()
{
	std::uint32_t last_seen = 0;
	while (!presenter_stop_.load(std::memory_order_acquire)) {
		linux_os::AppCoreHostProcess* host = nullptr;
		{
			std::lock_guard<std::mutex> plock(presenter_mu_);
			host = presenter_host_;
		}
		if (host == nullptr || host->control() == nullptr) break;
		std::uint32_t req = 0;
		if (!host->WaitPresentRequest(last_seen, 20, &req)) continue;

		std::lock_guard<std::mutex> plock(presenter_mu_);
		if (presenter_stop_.load(std::memory_order_acquire) || presenter_host_ != host) break;
		auto* ctrl = host->control();
		const std::uint32_t slot_idx = ctrl->present_slot.load(std::memory_order_acquire);
		const bool crop = ctrl->present_crop.load(std::memory_order_acquire) != 0;
		std::int32_t st = 0;

		if (slot_idx >= 2u || presenter_slots_map_ == nullptr) {
			st = -EINVAL;
		} else {
			const auto* src = reinterpret_cast<const std::uint32_t*>(
				presenter_slots_map_ + static_cast<std::size_t>(slot_idx) * linux_os::kAppCoreScanoutSlotBytes);
			presenter_last_raw_slot_ = static_cast<std::uint8_t>(slot_idx);
			presenter_has_raw_ = true;

			if (presenter_backend_ != nullptr) {
				std::uint8_t hw_back = presenter_hw_front_slot_ ^ 1u;
				(void)presenter_backend_->BackSlot(&hw_back);
				if (hw_back < 2u && presenter_mapping_.scanout_slots[hw_back] != nullptr) {
					std::uint32_t* dst = presenter_mapping_.scanout_slots[hw_back];
					if (presenter_overlay_visible_ && presenter_front_ov_idx_ >= 0) {
						(void)presenter_backend_->SetScanoutCrop(false);
						if (!presenter_scaler_) {
							void* mem = nullptr;
							if (posix_memalign(&mem, alignof(CpuHdmiScaler), sizeof(CpuHdmiScaler)) == 0 && mem != nullptr) {
								presenter_scaler_ = std::unique_ptr<CpuHdmiScaler, void (*)(CpuHdmiScaler*)>(
									new (mem) CpuHdmiScaler(), [](CpuHdmiScaler* p) { p->~CpuHdmiScaler(); std::free(p); });
							}
						}
						if (presenter_scaler_) {
							presenter_scaler_->CopyFullFrame(src, CpuHdmiScaler::kOutWidth, dst,
								&presenter_overlay_views_[presenter_front_ov_idx_]);
						}
						presenter_last_cropped_ = false;
					} else {
						const bool use_crop = crop && presenter_crop_allowed_;
						if (use_crop && !presenter_backend_->SetScanoutCrop(true).ok()) {
							presenter_crop_allowed_ = false;
							UpdatePresenterViewportLocked();
						} else if (!use_crop) {
							(void)presenter_backend_->SetScanoutCrop(false);
						}
						const std::size_t bytes = (use_crop && presenter_crop_allowed_)
							? static_cast<std::size_t>(CpuHdmiScaler::kPictureWidth) * CpuHdmiScaler::kOutHeight * 4u
							: static_cast<std::size_t>(CpuHdmiScaler::kOutWidth) * CpuHdmiScaler::kOutHeight * 4u;
						std::memcpy(dst, src, bytes);
						presenter_last_cropped_ = (use_crop && presenter_crop_allowed_);
					}
					WindowWriteFence();
					MenuDisplayInfo info;
					if (presenter_backend_->Present(hw_back, 250u, &info).ok()) {
						presenter_hw_front_slot_ = hw_back;
						presenter_disp_seq_ = info.displayed_sequence;
					} else {
						st = -EIO;
					}
				}
			} else {
				presenter_last_cropped_ = (!presenter_overlay_visible_ && crop && presenter_crop_allowed_);
				++presenter_disp_seq_;
			}
		}

		ctrl->present_status.store(st, std::memory_order_release);
		ctrl->present_back_slot.store(slot_idx ^ 1u, std::memory_order_release);
		last_seen = req;
		ctrl->present_done_seq.store(last_seen, std::memory_order_release);
		host->WakePresenterDone();
	}
}

Error LinuxAppCoreSlotSession::DupOverlayFd(int* fd) const
{
	if (fd == nullptr) return {ErrorCode::invalid_request, "missing overlay fd output", "menu"};
	std::lock_guard<std::mutex> plock(presenter_mu_);
	if (presenter_overlay_fd_ < 0) return {ErrorCode::io_failed, "presenter overlay unavailable", "menu"};
	const int dup_fd = fcntl(presenter_overlay_fd_, F_DUPFD_CLOEXEC, 0);
	if (dup_fd < 0) return {ErrorCode::io_failed, "failed to dup presenter overlay fd", "menu"};
	*fd = dup_fd;
	return {};
}

Error LinuxAppCoreSlotSession::OverlayBackSlot(std::uint8_t* slot) const
{
	if (slot == nullptr) return {ErrorCode::invalid_request, "missing overlay slot output", "menu"};
	std::lock_guard<std::mutex> plock(presenter_mu_);
	if (!has_custom_presenter_.load(std::memory_order_acquire))
		return {ErrorCode::io_failed, "custom presenter not running", "menu"};
	*slot = static_cast<std::uint8_t>(presenter_ov_front_slot_ ^ 1u);
	return {};
}

Error LinuxAppCoreSlotSession::PublishOverlaySlot(std::uint8_t slot, MenuDisplayInfo* info)
{
	std::lock_guard<std::mutex> plock(presenter_mu_);
	if (!has_custom_presenter_.load(std::memory_order_acquire) || presenter_overlay_map_ == nullptr)
		return {ErrorCode::io_failed, "custom presenter not running", "menu"};
	if (slot >= CpuHdmiScaler::kOverlaySlotCount)
		return {ErrorCode::invalid_request, "invalid presenter overlay slot", "menu"};
	int next_idx = (presenter_front_ov_idx_ + 1) % 3;
	const auto* src = reinterpret_cast<const std::uint32_t*>(
		presenter_overlay_map_ + static_cast<std::size_t>(slot) * CpuHdmiScaler::kOverlaySlotBytes);
	std::uint32_t* dst = presenter_overlay_bufs_[next_idx].get();
	std::memcpy(dst, src, static_cast<std::size_t>(CpuHdmiScaler::kOutWidth) * CpuHdmiScaler::kOutHeight * 4u);
	CpuHdmiScaler::AnalyzeOverlay(dst, CpuHdmiScaler::kOutWidth, &presenter_overlay_views_[next_idx]);
	presenter_front_ov_idx_ = next_idx;
	presenter_ov_front_slot_ = slot;

	// Immediately composite overlay over the last uncomposited guest frame if available.
	if (presenter_overlay_visible_ && presenter_has_raw_ && presenter_backend_ != nullptr) {
		std::uint8_t hw_back = presenter_hw_front_slot_ ^ 1u;
		(void)presenter_backend_->BackSlot(&hw_back);
		if (hw_back < 2u && presenter_mapping_.scanout_slots[hw_back] != nullptr) {
			const auto* raw_src = reinterpret_cast<const std::uint32_t*>(
				presenter_slots_map_ + static_cast<std::size_t>(presenter_last_raw_slot_) * linux_os::kAppCoreScanoutSlotBytes);
			(void)presenter_backend_->SetScanoutCrop(false);
			if (!presenter_scaler_) {
				void* mem = nullptr;
				if (posix_memalign(&mem, alignof(CpuHdmiScaler), sizeof(CpuHdmiScaler)) == 0 && mem != nullptr) {
					presenter_scaler_ = std::unique_ptr<CpuHdmiScaler, void (*)(CpuHdmiScaler*)>(
						new (mem) CpuHdmiScaler(), [](CpuHdmiScaler* p) { p->~CpuHdmiScaler(); std::free(p); });
				}
			}
			if (presenter_scaler_) {
				presenter_scaler_->CopyFullFrame(raw_src, CpuHdmiScaler::kOutWidth,
					presenter_mapping_.scanout_slots[hw_back], &presenter_overlay_views_[presenter_front_ov_idx_]);
			}
			WindowWriteFence();
			MenuDisplayInfo hw_info;
			if (presenter_backend_->Present(hw_back, 250u, &hw_info).ok()) {
				presenter_hw_front_slot_ = hw_back;
				presenter_disp_seq_ = hw_info.displayed_sequence;
				presenter_last_cropped_ = false;
			}
		}
	}
	if (info != nullptr) {
		*info = {};
		info->displayed_sequence = presenter_disp_seq_;
	}
	return {};
}

void LinuxAppCoreSlotSession::SetOverlayVisible(bool visible)
{
	std::lock_guard<std::mutex> plock(presenter_mu_);
	presenter_overlay_visible_ = visible;
	UpdatePresenterViewportLocked();
}

void LinuxAppCoreSlotSession::FulfillPresenterFrameCapture(FrameCaptureSource source, CapturedFrame* out)
{
	*out = {};
	std::lock_guard<std::mutex> plock(presenter_mu_);
	if (!has_custom_presenter_.load(std::memory_order_acquire)) {
		out->error = {ErrorCode::io_failed, "custom presenter frame unavailable", "capture"};
		return;
	}
	const bool want_display = (source == FrameCaptureSource::display);
	timespec ts{};
	clock_gettime(CLOCK_MONOTONIC, &ts);
	const std::uint64_t now_ns = static_cast<std::uint64_t>(ts.tv_sec) * 1000000000ull +
		static_cast<std::uint64_t>(ts.tv_nsec);

	// Prefer a committed tear-free FPGA raw capture slot (FVC1/FV56/FV24/FVI1/FVD1)
	// for source=raw/auto, matching FesOS SlotSession.CapturePresenterFrame.
	if (!want_display) {
		CapturedFrameMeta newest;
		bool found = false;
		for (unsigned i = 0; i < kCaptureSlotCount; ++i) {
			const volatile std::uint32_t* trailer = presenter_mapping_.capture_trailers[i];
			const volatile std::uint32_t* slot = presenter_mapping_.capture_slots[i];
			if (!trailer || !slot) continue;
			const std::uint32_t seq = LoadTrailerSequence(trailer);
			if (seq == 0) continue;
			if (found && !IsNewerSequence(seq, newest.sequence)) continue;
			WindowReadFence();
			CpuHdmiCaptureFormat fmt = CpuHdmiCaptureFormat::bgrx8888;
			if (!CaptureFormatFromMagic(trailer[4], &fmt)) continue;
			if (fmt == CpuHdmiCaptureFormat::direct) {
				CapturedFrameMeta direct;
				if (!ReadDirectFrame(presenter_mapping_, trailer, &direct)) continue;
				direct.slot_index = i;
				direct.sequence = seq;
				direct.format = fmt;
				newest = direct;
				found = true;
				continue;
			}
			const std::uint32_t dims = trailer[1];
			const unsigned w = dims & 0x3FFu;
			const unsigned h = (dims >> 16) & 0x3FFu;
			if (w == 0 || w > CpuHdmiScaler::kMaxSourceWidth ||
				h == 0 || h > CpuHdmiScaler::kMaxSourceHeight)
				continue;
			newest = {i, seq, w, h, false, h, fmt, slot, CaptureStrideWordsForFormat(fmt)};
			found = true;
		}
		if (found && CaptureRawFrameRgb24(presenter_mapping_, newest, &out->rgb24)) {
			out->source = "raw";
			out->capture_format = CaptureFormatName(newest.format);
			out->width = newest.width;
			out->height = newest.height;
			out->stride = newest.width * 3u;
			out->sequence = newest.sequence;
			out->monotonic_ns = now_ns;
			return;
		}
		out->rgb24.clear();
	}

	if (!presenter_has_raw_) {
		out->error = {ErrorCode::io_failed, "custom presenter frame unavailable", "capture"};
		return;
	}
	const std::uint32_t* pixels = nullptr;
	bool cropped = false;
	if (want_display && presenter_mapping_.scanout_slots[presenter_hw_front_slot_] != nullptr) {
		pixels = presenter_mapping_.scanout_slots[presenter_hw_front_slot_];
		cropped = presenter_last_cropped_;
	} else {
		pixels = reinterpret_cast<const std::uint32_t*>(
			presenter_slots_map_ + static_cast<std::size_t>(presenter_last_raw_slot_) * linux_os::kAppCoreScanoutSlotBytes);
		cropped = false;
	}
	out->source = want_display ? "display" : "raw";
	out->capture_format = "bgrx8888";
	out->width = CpuHdmiScaler::kOutWidth;
	out->height = CpuHdmiScaler::kOutHeight;
	out->stride = CpuHdmiScaler::kOutWidth * 3u;
	out->sequence = presenter_disp_seq_;
	out->monotonic_ns = now_ns;
	out->rgb24.assign(static_cast<std::size_t>(CpuHdmiScaler::kOutWidth) * CpuHdmiScaler::kOutHeight * 3u, 0);
	if (cropped) {
		for (unsigned y = 0; y < CpuHdmiScaler::kOutHeight; ++y) {
			const std::uint32_t* src_row = pixels + static_cast<std::size_t>(y) * CpuHdmiScaler::kPictureWidth;
			char* dst_row = &out->rgb24[0] +
				(static_cast<std::size_t>(y) * CpuHdmiScaler::kOutWidth + CpuHdmiScaler::kPictureLeft) * 3u;
			for (unsigned x = 0; x < CpuHdmiScaler::kPictureWidth; ++x) {
				const std::uint32_t px = src_row[x];
				dst_row[x * 3u + 0u] = static_cast<char>((px >> 16) & 0xFFu);
				dst_row[x * 3u + 1u] = static_cast<char>((px >> 8) & 0xFFu);
				dst_row[x * 3u + 2u] = static_cast<char>(px & 0xFFu);
			}
		}
	} else {
		const std::size_t n = static_cast<std::size_t>(CpuHdmiScaler::kOutWidth) * CpuHdmiScaler::kOutHeight;
		char* dst = &out->rgb24[0];
		for (std::size_t i = 0; i < n; ++i) {
			const std::uint32_t px = pixels[i];
			dst[i * 3u + 0u] = static_cast<char>((px >> 16) & 0xFFu);
			dst[i * 3u + 1u] = static_cast<char>((px >> 8) & 0xFFu);
			dst[i * 3u + 2u] = static_cast<char>(px & 0xFFu);
		}
	}
}

bool LinuxAppCoreSlotSession::MapNdsTouchPixel(int x, int y, unsigned* pixel_x, unsigned* pixel_y) const
{
	MenuRect bottom{
		native::kNdsStacked.x,
		native::kNdsStacked.y + native::kNdsStacked.h / 2,
		native::kNdsStacked.w,
		native::kNdsStacked.h - native::kNdsStacked.h / 2,
	};
	constexpr std::size_t kTouchRectOff = 0x400u;
	constexpr std::uint32_t kTouchRectMagic = 0x46544348u; // "FTCH"
	if (shared_parent_map_ != nullptr && shared_bytes_ >= kTouchRectOff + 16u) {
		const volatile std::uint8_t* p = shared_parent_map_ + kTouchRectOff;
		for (int attempt = 0; attempt < 4; ++attempt) {
			std::uint32_t magic = 0, seq1 = 0, seq2 = 0;
			std::uint16_t rx = 0, ry = 0, rw = 0, rh = 0;
			seq1 = __atomic_load_n(reinterpret_cast<const volatile std::uint32_t*>(p + 4), __ATOMIC_ACQUIRE);
			if (seq1 == 0 || (seq1 & 1u) != 0) break;
			magic = __atomic_load_n(reinterpret_cast<const volatile std::uint32_t*>(p + 0), __ATOMIC_RELAXED);
			rx = __atomic_load_n(reinterpret_cast<const volatile std::uint16_t*>(p + 8), __ATOMIC_RELAXED);
			ry = __atomic_load_n(reinterpret_cast<const volatile std::uint16_t*>(p + 10), __ATOMIC_RELAXED);
			rw = __atomic_load_n(reinterpret_cast<const volatile std::uint16_t*>(p + 12), __ATOMIC_RELAXED);
			rh = __atomic_load_n(reinterpret_cast<const volatile std::uint16_t*>(p + 14), __ATOMIC_RELAXED);
			seq2 = __atomic_load_n(reinterpret_cast<const volatile std::uint32_t*>(p + 4), __ATOMIC_ACQUIRE);
			if (seq1 == seq2) {
				if (magic == kTouchRectMagic && rw > 0 && rh > 0 &&
					static_cast<unsigned>(rx) + rw <= CpuHdmiScaler::kOutWidth &&
					static_cast<unsigned>(ry) + rh <= CpuHdmiScaler::kOutHeight) {
					bottom = {rx, ry, rw, rh};
				}
				break;
			}
		}
	}
	return native::De25NdsTouchPixelInBottomRect(bottom, x, y, pixel_x, pixel_y);
}

Error LinuxAppCoreSlotSession::QueueFrameCapture(FrameCaptureSource source, std::future<CapturedFrame>* result)
{
	if (result == nullptr) return {ErrorCode::invalid_request, "missing frame capture output", "capture"};
	std::promise<CapturedFrame> p;
	*result = p.get_future();
	CapturedFrame f;
	FulfillPresenterFrameCapture(source, &f);
	p.set_value(std::move(f));
	return {};
}

bool LinuxAppCoreSlotSession::InitMediaArenaForTest(std::size_t bytes)
{
#if defined(__linux__)
	Stop();
	std::lock_guard<std::mutex> plock(presenter_mu_);
	const std::size_t sz = std::max<std::size_t>(4096u, bytes);
	shared_memfd_ = linux_os::CreateAppCoreMemfd("fes-appcore-shared-test", sz);
	if (shared_memfd_ < 0) return false;
	void* sm = mmap(nullptr, sz, PROT_READ | PROT_WRITE, MAP_SHARED, shared_memfd_, 0);
	if (sm == MAP_FAILED) {
		close(shared_memfd_);
		shared_memfd_ = -1;
		return false;
	}
	std::memset(sm, 0, sz);
	shared_parent_map_ = static_cast<std::uint8_t*>(sm);
	shared_bytes_ = sz;
	return true;
#else
	(void)bytes;
	return false;
#endif
}

linux_os::AppCoreHostProcess* LinuxAppCoreSlotSession::StartCustomPresenterForTest(
	std::unique_ptr<CpuHdmiBackend> presenter_backend,
	linux_os::AppCoreHostTestCase test_case,
	std::vector<PreparedMediaUnit> initial_media)
{
	Stop();
	{
		std::lock_guard<std::mutex> mlock(media_mu_);
		CloseAllMediaUnitsLocked();
		for (auto& unit : initial_media) {
			const std::uint32_t id = unit.unit;
			media_units_[id] = std::move(unit);
		}
	}
	std::lock_guard<std::mutex> plock(presenter_mu_);
	presenter_slots_fd_ = linux_os::CreateAppCoreMemfd("fes-pres-slots", linux_os::kAppCorePresenterSlotsBytes);
	presenter_overlay_fd_ = linux_os::CreateAppCoreMemfd("fes-pres-ov", CpuHdmiScaler::kOverlayViewBytes);
	if (presenter_slots_fd_ < 0 || presenter_overlay_fd_ < 0) return nullptr;
	void* pm = mmap(nullptr, linux_os::kAppCorePresenterSlotsBytes, PROT_READ | PROT_WRITE, MAP_SHARED, presenter_slots_fd_, 0);
	void* om = mmap(nullptr, CpuHdmiScaler::kOverlayViewBytes, PROT_READ | PROT_WRITE, MAP_SHARED, presenter_overlay_fd_, 0);
	if (pm == MAP_FAILED || om == MAP_FAILED) return nullptr;
	std::memset(pm, 0, linux_os::kAppCorePresenterSlotsBytes);
	std::memset(om, 0, CpuHdmiScaler::kOverlayViewBytes);
	presenter_slots_map_ = static_cast<std::uint8_t*>(pm);
	presenter_overlay_map_ = static_cast<std::uint8_t*>(om);
	for (int i = 0; i < 3; ++i) {
		presenter_overlay_bufs_[i].reset(new std::uint32_t[CpuHdmiScaler::kOutWidth * CpuHdmiScaler::kOutHeight]());
	}
	presenter_front_ov_idx_ = -1;
	presenter_overlay_visible_ = false;
	presenter_ov_front_slot_ = 0;
	presenter_has_raw_ = false;
	presenter_last_cropped_ = false;
	presenter_crop_allowed_ = true;
	presenter_disp_seq_ = 0;
	if (presenter_backend != nullptr) {
		CpuHdmiMapping m{};
		if (presenter_backend->Open(&m).ok()) {
			presenter_mapping_ = m;
			presenter_backend_ = std::move(presenter_backend);
			std::uint8_t back = 1;
			(void)presenter_backend_->BackSlot(&back);
			presenter_hw_front_slot_ = back ^ 1u;
		}
	}
	// Spawn test case sharing session shared_memfd_ and optional read-only capture window.
	shared_bytes_ = 65536u;
	shared_memfd_ = linux_os::CreateAppCoreMemfd("fes-appcore-shared", shared_bytes_);
	if (shared_memfd_ >= 0) {
		void* sm = mmap(nullptr, shared_bytes_, PROT_READ | PROT_WRITE, MAP_SHARED, shared_memfd_, 0);
		if (sm != MAP_FAILED) {
			std::memset(sm, 0, shared_bytes_);
			shared_parent_map_ = static_cast<std::uint8_t*>(sm);
		} else {
			close(shared_memfd_);
			shared_memfd_ = -1;
			shared_bytes_ = 0;
		}
	}
	linux_os::AppCoreHostStartOptions opts;
	opts.shared_bytes = shared_bytes_ > 0 ? shared_bytes_ : 65536u;
	opts.external_shared_fd = shared_memfd_;
	opts.is_presenter = true;
	opts.initial_back_slot = 1;
	opts.initial_crop_allowed = 1;
	int cap_fd = -1;
	std::uint64_t cap_off = 0, cap_bytes = 0;
	if (presenter_backend_ != nullptr &&
		presenter_backend_->DuplicateCaptureWindow(&cap_fd, &cap_off, &cap_bytes).ok() &&
		cap_fd >= 0) {
		opts.external_capture_fd = cap_fd;
		opts.capture_view_offset = cap_off;
		opts.capture_view_bytes = cap_bytes;
	}
	auto host = std::make_unique<linux_os::AppCoreHostProcess>();
	const Error herr = host->StartTestCase(test_case, opts, "/proc/self/exe");
	if (cap_fd >= 0) close(cap_fd);
	if (!herr.ok()) {
		return nullptr;
	}
	// Redirect parent slot map to the test host's owned presenter memfd so test sees real shared pixels.
	if (host->presenter_slots_map() != nullptr) {
		munmap(presenter_slots_map_, linux_os::kAppCorePresenterSlotsBytes);
		presenter_slots_map_ = host->presenter_slots_map();
		// Prevent CleanupPresenterAndJITLocked from double-unmapping host-owned map.
		presenter_slots_fd_ = -2;
	}
	presenter_host_ = host.get();
	UpdatePresenterViewportLocked();
	presenter_stop_.store(false, std::memory_order_release);
	has_custom_presenter_.store(true, std::memory_order_release);
	presenter_thread_ = std::thread(&LinuxAppCoreSlotSession::RunPresenterLoop, this);
	if (shared_parent_map_ != nullptr && shared_bytes_ >= sizeof(linux_os::AppCoreMediaRing)) {
		media_stop_.store(false, std::memory_order_release);
		media_thread_ = std::thread(&LinuxAppCoreSlotSession::RunMediaLoop, this);
	}
	custom_hosts_.push_back(std::move(host));
	return presenter_host_;
}

void LinuxAppCoreSlotSession::CloseAllMediaUnitsLocked()
{
	media_units_.clear();
}

void LinuxAppCoreSlotSession::CloseAllMediaUnits()
{
	std::lock_guard<std::mutex> lock(media_mu_);
	CloseAllMediaUnitsLocked();
}

Error LinuxAppCoreSlotSession::FlushUnitLocked(PreparedMediaUnit& b)
{
	if (b.kind == PreparedMediaUnit::Kind::durable_record) {
		if (!b.dirty) return {};
		if (!b.durable_file) {
			return {ErrorCode::save_failed, "missing durable media file", "media_data"};
		}
		native::MediaDiskRecord current;
		Error err = b.durable_file->Read(&current);
		if (err.ok() && current.revision != b.durable_record.revision &&
			current.bytes != b.buffer) {
			err = {ErrorCode::stale_revision, "media-data revision changed", "media_data"};
		}
		if (err.ok()) {
			native::MediaDiskRecord next = b.durable_record;
			next.layout = b.durable_layout;
			next.bytes = b.buffer;
			err = b.durable_file->Persist(next, current.revision, &b.durable_record);
			if (!err.ok() && err.code == ErrorCode::save_failed) {
				native::MediaDiskRecord visible;
				if (b.durable_file->Read(&visible).ok() && visible.bytes == b.buffer) {
					b.durable_record = std::move(visible);
				}
			}
		}
		if (!err.ok()) {
			err.code = ErrorCode::save_failed;
			err.phase = "media_data";
			return err;
		}
		b.dirty = false;
		return {};
	}
	if (b.kind == PreparedMediaUnit::Kind::ata_delta) {
		if (!b.dirty || b.ata_dirty_chunks.empty()) return {};
		if (!b.ata_delta_file) {
			return {ErrorCode::save_failed, "missing ATA delta file", "media_data"};
		}
		std::vector<native::AtaDeltaChunk> changed;
		changed.reserve(b.ata_dirty_chunks.size());
		Error err;
		for (const auto& kv : b.ata_dirty_chunks) {
			std::string sha256;
			err = b.ata_delta_file->WriteChunk(kv.second.data(), kv.second.size(), &sha256);
			if (!err.ok()) break;
			changed.push_back({kv.first, sha256});
		}
		native::AtaDiskDelta current;
		if (err.ok()) err = b.ata_delta_file->Read(&current);
		if (err.ok() && !changed.empty()) {
			err = b.ata_delta_file->Publish(native::MergeAtaDelta(current, changed),
				current.revision, &b.ata_delta);
		}
		if (!err.ok()) {
			for (const auto& c : changed) (void)b.ata_delta_file->RemoveChunk(c.sha256);
			err.code = ErrorCode::save_failed;
			err.phase = "media_data";
			return err;
		}
		b.ata_dirty_chunks.clear();
		b.dirty = false;
		return {};
	}
#if defined(__linux__)
	if (b.kind == PreparedMediaUnit::Kind::fd && b.fd >= 0 && b.writable) {
		if (fdatasync(b.fd) != 0) {
			return {ErrorCode::io_failed, "failed syncing media unit fd", "media"};
		}
	}
#endif
	return {};
}

Error LinuxAppCoreSlotSession::FlushMediaUnit(std::uint32_t unit)
{
	std::lock_guard<std::mutex> lock(media_mu_);
	auto it = media_units_.find(unit);
	if (it == media_units_.end()) return {};
	return FlushUnitLocked(it->second);
}

Error LinuxAppCoreSlotSession::FlushMediaUnits()
{
	std::lock_guard<std::mutex> lock(media_mu_);
	Error first_err;
	for (auto& kv : media_units_) {
		const Error err = FlushUnitLocked(kv.second);
		if (!err.ok() && first_err.ok()) first_err = err;
	}
	return first_err;
}

void LinuxAppCoreSlotSession::ReportDurableMedia(std::vector<MediaUnitCapability>* units) const
{
	if (!units) return;
	std::lock_guard<std::mutex> lock(media_mu_);
	for (auto& cap : *units) {
		auto it = media_units_.find(cap.unit);
		if (it == media_units_.end()) continue;
		const PreparedMediaUnit& b = it->second;
		if (b.kind == PreparedMediaUnit::Kind::durable_record && b.durable_file) {
			cap.persistence_mode = "persistent";
			cap.game_id = b.durable_record.identity.game_id;
			cap.base_media_id = b.durable_record.identity.base_media_id;
			cap.revision = b.durable_record.revision;
		} else if (b.kind == PreparedMediaUnit::Kind::ata_delta && b.ata_delta_file) {
			cap.persistence_mode = "persistent";
			cap.game_id = b.ata_identity.game_id;
			cap.base_media_id = b.ata_identity.base_media_id;
			cap.revision = b.ata_delta.revision;
		}
	}
}

Error LinuxAppCoreSlotSession::InstallPreparedMediaUnit(PreparedMediaUnit&& unit)
{
	{
		std::lock_guard<std::mutex> lock(media_mu_);
		auto it = media_units_.find(unit.unit);
		if (it != media_units_.end() && it->second.dirty) {
			const Error flushed = FlushUnitLocked(it->second);
			if (!flushed.ok()) return flushed;
		}
		const std::uint32_t id = unit.unit;
		media_units_[id] = std::move(unit);
	}
	media_cv_.notify_all();
	return {};
}

Error LinuxAppCoreSlotSession::BindMediaUnit(std::uint32_t unit, const std::string& path, bool writable, std::uint64_t max_bytes)
{
#if defined(__linux__)
	if (path.empty()) return {ErrorCode::invalid_request, "empty media unit path", "media"};
	const int flags = (writable ? O_RDWR : O_RDONLY) | O_NOFOLLOW | O_CLOEXEC;
	const int fd = open(path.c_str(), flags);
	if (fd < 0) return {ErrorCode::io_failed, "failed to open media unit file", "media"};
	struct stat st{};
	if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode)) {
		close(fd);
		return {ErrorCode::io_failed, "media unit path is not a regular file", "media"};
	}
	PreparedMediaUnit b;
	b.unit = unit;
	b.kind = PreparedMediaUnit::Kind::fd;
	b.fd = fd;
	b.size = static_cast<std::uint64_t>(st.st_size);
	b.max_bytes = max_bytes > 0 ? max_bytes : b.size;
	b.writable = writable;
	return InstallPreparedMediaUnit(std::move(b));
#else
	(void)unit;
	(void)path;
	(void)writable;
	(void)max_bytes;
	return {ErrorCode::unsupported_target, "media ring requires Linux", "media"};
#endif
}

void LinuxAppCoreSlotSession::UnbindMediaUnit(std::uint32_t unit)
{
	std::lock_guard<std::mutex> lock(media_mu_);
	media_units_.erase(unit);
}

int LinuxAppCoreSlotSession::ServiceMediaRingOnce()
{
#if defined(__linux__)
	if (shared_parent_map_ == nullptr || shared_bytes_ < sizeof(linux_os::AppCoreMediaRing)) return 0;
	auto* ring = reinterpret_cast<linux_os::AppCoreMediaRing*>(shared_parent_map_);
	int handled = 0;
	for (;;) {
		// Apply backpressure before consuming a request when the response ring is full.
		const std::uint64_t rhead = ring->resp_head.load(std::memory_order_relaxed);
		if (rhead - ring->resp_tail.load(std::memory_order_acquire) >= 16u) {
			return handled;
		}
		const std::uint64_t tail = ring->req_tail.load(std::memory_order_relaxed);
		const std::uint64_t head = ring->req_head.load(std::memory_order_acquire);
		if (tail == head) return handled;
		const linux_os::AppCoreMediaReq req = ring->reqs[tail & 15];
		ring->req_tail.store(tail + 1, std::memory_order_release);
		linux_os::AppCoreMediaResp resp{};
		resp.tag = req.tag;
		if (req.shared_buf_offset > shared_bytes_ || req.len > shared_bytes_ - req.shared_buf_offset ||
			(req.len > 0 && req.shared_buf_offset < sizeof(linux_os::AppCoreMediaRing))) {
			resp.status = -EINVAL;
		} else {
			std::lock_guard<std::mutex> lock(media_mu_);
			auto it = media_units_.find(req.unit);
			if (it == media_units_.end() ||
				(it->second.kind == PreparedMediaUnit::Kind::fd && it->second.fd < 0)) {
				resp.status = -ENOENT;
			} else if (req.op == 1u /*READ*/) {
				std::uint8_t* dst = shared_parent_map_ + req.shared_buf_offset;
				PreparedMediaUnit& b = it->second;
				if (req.len == 0u) {
					// Len == 0 acts as a presence and total-size probe (matches FesOS).
					const std::uint64_t total =
						(b.kind == PreparedMediaUnit::Kind::memory_ro ||
						 b.kind == PreparedMediaUnit::Kind::durable_record)
							? static_cast<std::uint64_t>(b.buffer.size())
							: static_cast<std::uint64_t>(b.size);
					resp.bytes_transferred = static_cast<std::uint32_t>(
						std::min<std::uint64_t>(total, 0xffffffffULL));
				} else if (b.kind == PreparedMediaUnit::Kind::memory_ro ||
					b.kind == PreparedMediaUnit::Kind::durable_record) {
					if (req.lba_or_offset < b.buffer.size()) {
						const std::uint64_t avail = b.buffer.size() - req.lba_or_offset;
						const std::uint32_t count = static_cast<std::uint32_t>(
							std::min<std::uint64_t>(req.len, avail));
						if (count > 0) {
							std::memcpy(dst, b.buffer.data() + req.lba_or_offset, count);
						}
						resp.bytes_transferred = count;
					}
				} else if (b.kind == PreparedMediaUnit::Kind::ata_delta) {
					constexpr std::uint64_t kChunk = native::generated::FesComputerAtaDiskChunkBytes;
					std::uint32_t done = 0;
					while (done < req.len && req.lba_or_offset + done < b.size) {
						const std::uint64_t pos = req.lba_or_offset + done;
						const std::uint32_t idx = static_cast<std::uint32_t>(pos / kChunk);
						const std::size_t off = static_cast<std::size_t>(pos % kChunk);
						const std::size_t take = static_cast<std::size_t>(std::min<std::uint64_t>(
							std::min<std::uint64_t>(req.len - done, kChunk - off), b.size - pos));
						auto dit = b.ata_dirty_chunks.find(idx);
						if (dit != b.ata_dirty_chunks.end()) {
							std::memcpy(dst + done, dit->second.data() + off, take);
						} else {
							const native::AtaDeltaChunk* found = nullptr;
							for (const auto& c : b.ata_delta.chunks) {
								if (c.index == idx) { found = &c; break; }
							}
							if (found != nullptr) {
								std::vector<unsigned char> chunk;
								if (!b.ata_delta_file || !b.ata_delta_file->ReadChunk(*found, &chunk).ok() ||
									off + take > chunk.size()) {
									resp.status = -EIO;
									break;
								}
								std::memcpy(dst + done, chunk.data() + off, take);
							} else {
								if (!b.ata_base || !b.ata_base->Read(pos, dst + done, take).ok()) {
									resp.status = -EIO;
									break;
								}
							}
						}
						done += static_cast<std::uint32_t>(take);
					}
					resp.bytes_transferred = done;
				} else {
					std::uint32_t done = 0;
					while (done < req.len) {
						const ssize_t n = pread(b.fd, dst + done, req.len - done,
							static_cast<off_t>(req.lba_or_offset + done));
						if (n < 0 && errno == EINTR) continue;
						if (n < 0) { resp.status = -EIO; break; }
						if (n == 0) break;
						done += static_cast<std::uint32_t>(n);
					}
					resp.bytes_transferred = done;
				}
			} else if (req.op == 2u /*WRITE*/) {
				PreparedMediaUnit& b = it->second;
				if (!b.writable) {
					resp.status = -EROFS;
				} else if (req.lba_or_offset > b.max_bytes ||
					req.len > b.max_bytes - req.lba_or_offset) {
					resp.status = -ENOSPC;
				} else if (b.kind == PreparedMediaUnit::Kind::durable_record) {
					const std::uint8_t* src = shared_parent_map_ + req.shared_buf_offset;
					if (req.len > 0) {
						std::memcpy(b.buffer.data() + req.lba_or_offset, src, req.len);
						b.dirty = true;
					}
					resp.bytes_transferred = req.len;
				} else if (b.kind == PreparedMediaUnit::Kind::ata_delta) {
					constexpr std::uint64_t kChunk = native::generated::FesComputerAtaDiskChunkBytes;
					const std::uint8_t* src = shared_parent_map_ + req.shared_buf_offset;
					std::uint32_t done = 0;
					while (done < req.len) {
						const std::uint64_t pos = req.lba_or_offset + done;
						const std::uint32_t idx = static_cast<std::uint32_t>(pos / kChunk);
						const std::size_t off = static_cast<std::size_t>(pos % kChunk);
						const std::size_t chunk_len = static_cast<std::size_t>(
							std::min<std::uint64_t>(kChunk, b.size - static_cast<std::uint64_t>(idx) * kChunk));
						const std::size_t take = std::min<std::size_t>(req.len - done, chunk_len - off);
						auto dit = b.ata_dirty_chunks.find(idx);
						if (dit == b.ata_dirty_chunks.end()) {
							std::vector<unsigned char> buf(chunk_len, 0);
							const native::AtaDeltaChunk* found = nullptr;
							for (const auto& c : b.ata_delta.chunks) {
								if (c.index == idx) { found = &c; break; }
							}
							if (found != nullptr) {
								if (!b.ata_delta_file || !b.ata_delta_file->ReadChunk(*found, &buf).ok() ||
									buf.size() != chunk_len) {
									resp.status = -EIO;
									break;
								}
							} else {
								if (!b.ata_base || !b.ata_base->Read(static_cast<std::uint64_t>(idx) * kChunk,
										buf.data(), chunk_len).ok()) {
									resp.status = -EIO;
									break;
								}
							}
							dit = b.ata_dirty_chunks.emplace(idx, std::move(buf)).first;
						}
						std::memcpy(dit->second.data() + off, src + done, take);
						b.dirty = true;
						done += static_cast<std::uint32_t>(take);
					}
					resp.bytes_transferred = done;
				} else {
					const std::uint8_t* src = shared_parent_map_ + req.shared_buf_offset;
					std::uint32_t done = 0;
					while (done < req.len) {
						const ssize_t n = pwrite(b.fd, src + done, req.len - done,
							static_cast<off_t>(req.lba_or_offset + done));
						if (n < 0 && errno == EINTR) continue;
						if (n <= 0) { resp.status = -EIO; break; }
						done += static_cast<std::uint32_t>(n);
					}
					if (resp.status == 0 && req.lba_or_offset + done > b.size) {
						b.size = req.lba_or_offset + done;
					}
					resp.bytes_transferred = done;
				}
			} else if (req.op == 3u /*FLUSH*/) {
				const Error ferr = FlushUnitLocked(it->second);
				resp.status = ferr.ok() ? 0 : -EIO;
			} else {
				resp.status = -EINVAL;
			}
		}
		ring->resps[rhead & 15] = resp;
		ring->resp_head.store(rhead + 1, std::memory_order_release);
		++handled;
	}
#else
	return 0;
#endif
}

void LinuxAppCoreSlotSession::RunMediaLoop()
{
	while (!media_stop_.load(std::memory_order_acquire)) {
		if (ServiceMediaRingOnce() > 0) continue;
		std::unique_lock<std::mutex> lock(media_mu_);
		media_cv_.wait_for(lock, std::chrono::milliseconds(1),
			[&] { return media_stop_.load(std::memory_order_acquire); });
	}
}

void LinuxAppCoreSlotSession::PushUsbKeyboard(const std::array<std::uint8_t, 8>& report)
{
	{
		std::lock_guard<std::mutex> lock(mu_);
		if (!has_usb_input_) return;
		PendingEvent ev;
		ev.kind = PendingEvent::Kind::keyboard;
		ev.report = report;
		pending_events_.push_back(ev);
		++work_epoch_;
	}
	cv_.notify_all();
}

void LinuxAppCoreSlotSession::PushUsbGamepad(std::uint32_t pad_index, std::uint32_t buttons,
	const std::array<std::int16_t, 6>* axes)
{
	if (pad_index >= 4u) return;
	{
		std::lock_guard<std::mutex> lock(mu_);
		if (!has_usb_input_) return;
		PendingEvent ev;
		ev.kind = PendingEvent::Kind::gamepad;
		ev.pad_index = pad_index;
		ev.buttons = buttons;
		if (axes != nullptr) {
			ev.has_axes = true;
			ev.axes = *axes;
		}
		pending_events_.push_back(ev);
		++work_epoch_;
	}
	cv_.notify_all();
}

void LinuxAppCoreSlotSession::PublishInputSnapshotLocked()
{
	struct AbiInputSnapshot {
		std::uint64_t seq;
		std::uint32_t armed;
		std::uint32_t chord_flags;
		std::uint32_t pad_count;
		std::uint32_t pad0;
		std::uint32_t pad_buttons[4];
		std::int16_t pad_axes[4][6];
		std::uint8_t kbd_hid[8];
		std::int16_t mouse_dx;
		std::int16_t mouse_dy;
		std::uint16_t mouse_buttons;
		std::uint16_t pad1;
		std::uint16_t gun_x;
		std::uint16_t gun_y;
		std::uint32_t gun_flags;
		std::uint64_t pad2[2];
	};
	static_assert(sizeof(AbiInputSnapshot) == 128u, "AbiInputSnapshot size");
	static_assert(offsetof(AbiInputSnapshot, pad_buttons) == 0x18u, "pad_buttons offset");
	static_assert(offsetof(AbiInputSnapshot, kbd_hid) == 0x58u, "kbd_hid offset");

	AbiInputSnapshot abi{};
	abi.armed = snapshot_.armed ? 1u : 0u;
	abi.chord_flags = snapshot_.chord_flags;
	abi.pad_count = snapshot_.pad_count;
	for (std::size_t i = 0; i < 4u; ++i) {
		abi.pad_buttons[i] = snapshot_.pad_buttons[i];
		for (std::size_t j = 0; j < 6u; ++j) {
			abi.pad_axes[i][j] = snapshot_.pad_axes[i][j];
		}
	}
	std::memcpy(abi.kbd_hid, snapshot_.kbd_hid.data(), 8u);
	for (auto& host : custom_hosts_) {
		if (host) host->UpdateInputSnapshot(&abi, sizeof(abi));
	}
}

void LinuxAppCoreSlotSession::ArmInputChords(bool armed)
{
	{
		std::lock_guard<std::mutex> lock(mu_);
		if (!has_usb_input_) return;
		PendingEvent ev;
		ev.kind = PendingEvent::Kind::arm;
		ev.buttons = armed ? 1u : 0u;
		pending_events_.push_back(ev);
		++work_epoch_;
	}
	cv_.notify_all();
}

void LinuxAppCoreSlotSession::NotifyWork()
{
	{
		std::lock_guard<std::mutex> lock(mu_);
		++work_epoch_;
	}
	cv_.notify_all();
}

LinuxAppCoreSlotSession::InputSnapshot LinuxAppCoreSlotSession::ReadInputSnapshot() const
{
	std::lock_guard<std::mutex> lock(mu_);
	return snapshot_;
}

std::vector<LinuxAppCoreSlotSession::SlotTelemetry> LinuxAppCoreSlotSession::Telemetry() const
{
	std::vector<SlotTelemetry> out;
	out.reserve(slots_.size());
	for (const auto& slot : slots_) {
		if (!slot) continue;
		SlotTelemetry t;
		t.slot_name = slot->name;
		t.mode = slot->mode;
		t.cpu = slot->cpu;
		t.running = slot->running.load(std::memory_order_acquire);
		t.steps = slot->steps.load(std::memory_order_acquire);
		t.idle_waits = slot->idle_waits.load(std::memory_order_acquire);
		out.push_back(std::move(t));
	}
	return out;
}

bool LinuxAppCoreSlotSession::StepUsbInput()
{
	std::lock_guard<std::mutex> lock(mu_);
	if (pending_events_.empty()) return false;
	for (const auto& ev : pending_events_) {
		switch (ev.kind) {
		case PendingEvent::Kind::keyboard:
			snapshot_.kbd_hid = ev.report;
			if (snapshot_.armed) {
				if ((ev.report[0] & 0x11u) != 0 && (ev.report[0] & 0x44u) != 0 &&
					HidContainsUsage(ev.report, 0x29u)) {
					snapshot_.armed = false;
					snapshot_.chord_flags |= kChordReturn;
				}
				if (HidContainsUsage(ev.report, 0x45u)) {
					snapshot_.armed = false;
					snapshot_.chord_flags |= kChordOverlay;
				}
			}
			break;
		case PendingEvent::Kind::gamepad:
			if (ev.pad_index < snapshot_.pad_buttons.size()) {
				snapshot_.pad_buttons[ev.pad_index] = ev.buttons;
				if (ev.has_axes) snapshot_.pad_axes[ev.pad_index] = ev.axes;
				if (ev.pad_index + 1u > snapshot_.pad_count) {
					snapshot_.pad_count = ev.pad_index + 1u;
				}
			}
			break;
		case PendingEvent::Kind::arm:
			snapshot_.armed = ev.buttons != 0;
			if (snapshot_.armed) snapshot_.chord_flags = 0;
			break;
		}
		++snapshot_.seq;
	}
	pending_events_.clear();
	PublishInputSnapshotLocked();
	return true;
}

bool LinuxAppCoreSlotSession::StepRoutine(const std::string& routine)
{
	if (routine == "fes.routine.usb_input") return StepUsbInput();
	// audio_fifo / noop stay idle until a ring source is attached.
	return false;
}

void LinuxAppCoreSlotSession::RunSlot(SlotWorker* slot)
{
#if defined(__linux__)
	if (slot->cpu >= 0 && slot->cpu < CPU_SETSIZE) {
		cpu_set_t available_cpus;
		CPU_ZERO(&available_cpus);
		if (sched_getaffinity(0, sizeof(available_cpus), &available_cpus) == 0 &&
			CPU_ISSET(slot->cpu, &available_cpus)) {
			cpu_set_t mask;
			CPU_ZERO(&mask);
			CPU_SET(slot->cpu, &mask);
			(void)pthread_setaffinity_np(pthread_self(), sizeof(mask), &mask);
		}
	}
#endif
	std::uint64_t seen_epoch = 0;
	for (;;) {
		{
			std::lock_guard<std::mutex> lock(mu_);
			if (stop_requested_) break;
			seen_epoch = work_epoch_;
		}
		bool did_work = false;
		for (const auto& r : slot->routines) {
			if (StepRoutine(r)) {
				slot->steps.fetch_add(1u, std::memory_order_release);
				did_work = true;
			}
		}
		if (!did_work) {
			std::unique_lock<std::mutex> lock(mu_);
			slot->idle_waits.fetch_add(1u, std::memory_order_release);
			cv_.wait(lock, [&] { return stop_requested_ || work_epoch_ != seen_epoch; });
			if (stop_requested_) break;
		}
	}
	slot->running.store(false, std::memory_order_release);
}

Error CpuHdmiWorker::InitOverlayStorageLocked(bool initial_visible)
{
	TeardownOverlayStorage();
#if defined(__linux__)
	const int fd = memfd_create("fes-cpu-hdmi-overlay", MFD_CLOEXEC);
	if (fd < 0)
		return {ErrorCode::io_failed, "failed to create CPU HDMI overlay memfd", "menu"};
	if (ftruncate(fd, static_cast<off_t>(CpuHdmiScaler::kOverlayViewBytes)) != 0) {
		close(fd);
		return {ErrorCode::io_failed, "failed to size CPU HDMI overlay memfd", "menu"};
	}
	void* map = mmap(nullptr, CpuHdmiScaler::kOverlayViewBytes, PROT_READ | PROT_WRITE,
		MAP_SHARED, fd, 0);
	if (map == MAP_FAILED) {
		close(fd);
		return {ErrorCode::io_failed, "failed to map CPU HDMI overlay memfd", "menu"};
	}
	overlay_memfd_ = fd;
	overlay_map_ = static_cast<std::uint8_t*>(map);
#else
	overlay_memfd_ = -1;
	overlay_map_ = nullptr;
#endif
	for (auto& buf : overlay_buffers_) {
		buf.view = {};
	}
	std::lock_guard<std::mutex> lock(overlay_mutex_);
	overlay_visible_ = initial_visible;
	has_published_overlay_ = false;
	overlay_front_slot_ = 0;
	overlay_displayed_seq_ = 0;
	render_idx_ = -1;
	pending_idx_ = -1;
	overlay_frames_composited_ = 0;
	overlay_seq_.store(1, std::memory_order_release);
	return {};
}

void CpuHdmiWorker::TeardownOverlayStorage()
{
	std::lock_guard<std::mutex> publish_lock(publish_mutex_);
	std::lock_guard<std::mutex> overlay_lock(overlay_mutex_);
#if defined(__linux__)
	if (overlay_map_) {
		(void)munmap(overlay_map_, CpuHdmiScaler::kOverlayViewBytes);
		overlay_map_ = nullptr;
	}
	if (overlay_memfd_ >= 0) {
		close(overlay_memfd_);
		overlay_memfd_ = -1;
	}
#endif
	for (auto& buf : overlay_buffers_) {
		buf.view = {};
	}
	overlay_visible_ = false;
	has_published_overlay_ = false;
	overlay_front_slot_ = 0;
	overlay_displayed_seq_ = 0;
	render_idx_ = -1;
	pending_idx_ = -1;
}

Error CpuHdmiWorker::DupOverlayFd(int* fd) const
{
	if (!fd) return {ErrorCode::invalid_request, "missing overlay descriptor output", "menu"};
	*fd = -1;
#if defined(__linux__)
	std::lock_guard<std::mutex> lock(overlay_mutex_);
	if (!running_.load(std::memory_order_acquire) || overlay_memfd_ < 0)
		return {ErrorCode::busy, "CPU HDMI overlay descriptor unavailable", "menu"};
	const int dup_fd = fcntl(overlay_memfd_, F_DUPFD_CLOEXEC, 0);
	if (dup_fd < 0)
		return {ErrorCode::io_failed, "failed to duplicate CPU HDMI overlay memfd", "menu"};
	*fd = dup_fd;
	return {};
#else
	return {ErrorCode::unsupported_target, "CPU HDMI overlay requires Linux", "menu"};
#endif
}

Error CpuHdmiWorker::OverlayBackSlot(std::uint8_t* slot) const
{
	if (!slot) return {ErrorCode::invalid_request, "missing overlay slot output", "menu"};
	std::lock_guard<std::mutex> lock(overlay_mutex_);
	if (!running_.load(std::memory_order_acquire))
		return {ErrorCode::busy, "CPU HDMI overlay unavailable", "menu"};
	*slot = static_cast<std::uint8_t>(overlay_front_slot_ ^ 1u);
	return {};
}

Error CpuHdmiWorker::FreeOverlayBufferLocked(int* index)
{
	{
		std::lock_guard<std::mutex> lock(overlay_mutex_);
		*index = 0;
		while (*index < 2 && (*index == render_idx_ || *index == pending_idx_)) ++*index;
	}
	auto& pixels = overlay_buffers_[*index].pixels;
	if (!pixels) pixels.reset(new (std::nothrow) std::uint32_t[
		static_cast<std::size_t>(CpuHdmiScaler::kOverlayWidth) * CpuHdmiScaler::kOverlayHeight]);
	if (!pixels) return {ErrorCode::io_failed, "failed to allocate CPU HDMI overlay buffer", "menu"};
	return {};
}

Error CpuHdmiWorker::ShowPicture(const CapturedFrame& picture)
{
	constexpr unsigned kWidth = CpuHdmiScaler::kOverlayWidth, kHeight = CpuHdmiScaler::kOverlayHeight;
	if (picture.width != kWidth || picture.height != kHeight || picture.stride != kWidth * 3u ||
		picture.rgb24.size() != static_cast<std::size_t>(kWidth) * kHeight * 3u)
		return {ErrorCode::invalid_request, "picture is not the size of the screen", "menu"};
	std::lock_guard<std::mutex> publish_lock(publish_mutex_);
	if (!running_.load(std::memory_order_acquire))
		return {ErrorCode::busy, "CPU HDMI overlay unavailable", "menu"};
	int index = 0;
	const Error buffer = FreeOverlayBufferLocked(&index);
	if (!buffer.ok()) return buffer;
	OverlaySlotBuffer& target = overlay_buffers_[index];
	const auto* rgb = reinterpret_cast<const unsigned char*>(picture.rgb24.data());
	for (std::size_t i = 0; i < static_cast<std::size_t>(kWidth) * kHeight; ++i, rgb += 3)
		target.pixels[i] = CpuHdmiScaler::kOpaqueAlphaMask | std::uint32_t(rgb[0]) << 16 |
			std::uint32_t(rgb[1]) << 8 | rgb[2];
	CpuHdmiScaler::AnalyzeOverlay(target.pixels.get(), kWidth, &target.view);
	std::lock_guard<std::mutex> lock(overlay_mutex_);
	if (!running_.load(std::memory_order_acquire))
		return {ErrorCode::busy, "CPU HDMI overlay stopped", "menu"};
	pending_idx_ = index;
	has_published_overlay_ = true;
	overlay_visible_ = true;
	overlay_seq_.fetch_add(1u, std::memory_order_release);
	return {};
}

Error CpuHdmiWorker::PublishOverlaySlot(std::uint8_t slot, MenuDisplayInfo* info)
{
	if (!info) return {ErrorCode::invalid_request, "missing menu completion output", "menu"};
	std::lock_guard<std::mutex> publish_lock(publish_mutex_);
	int free_idx = -1;
	const std::uint32_t* slot_src = nullptr;
	{
		std::lock_guard<std::mutex> lock(overlay_mutex_);
		if (!running_.load(std::memory_order_acquire) || !overlay_map_)
			return {ErrorCode::busy, "CPU HDMI overlay unavailable", "menu"};
		if (slot >= CpuHdmiScaler::kOverlaySlotCount ||
			slot != static_cast<std::uint8_t>(overlay_front_slot_ ^ 1u)) {
			return {ErrorCode::invalid_request, "menu commit names the displayed slot", "menu"};
		}
		slot_src = reinterpret_cast<const std::uint32_t*>(
			overlay_map_ + static_cast<std::size_t>(slot) * CpuHdmiScaler::kOverlaySlotBytes);
	}

	static_assert(CpuHdmiScaler::kOverlayWidth == CpuHdmiScaler::kOutWidth &&
		CpuHdmiScaler::kOverlayHeight == CpuHdmiScaler::kOutHeight,
		"overlay buffer geometry must match output frame");
	const Error buffer = FreeOverlayBufferLocked(&free_idx);
	if (!buffer.ok()) return buffer;
	OverlaySlotBuffer& target = overlay_buffers_[free_idx];
	const std::size_t row_bytes =
		static_cast<std::size_t>(CpuHdmiScaler::kOverlayWidth) * sizeof(std::uint32_t);
	for (unsigned oy = 0; oy < CpuHdmiScaler::kOverlayHeight; ++oy) {
		std::memcpy(
			target.pixels.get() + static_cast<std::size_t>(oy) * CpuHdmiScaler::kOverlayWidth,
			slot_src + static_cast<std::size_t>(oy) * CpuHdmiScaler::kOverlayStrideWords,
			row_bytes);
	}
	CpuHdmiScaler::AnalyzeOverlay(target.pixels.get(), CpuHdmiScaler::kOverlayWidth, &target.view);

	std::uint32_t seq = 0;
	{
		std::lock_guard<std::mutex> lock(overlay_mutex_);
		if (!running_.load(std::memory_order_acquire))
			return {ErrorCode::busy, "CPU HDMI overlay stopped", "menu"};
		overlay_front_slot_ = slot;
		pending_idx_ = free_idx;
		has_published_overlay_ = true;
		++overlay_displayed_seq_;
		seq = overlay_displayed_seq_;
		overlay_seq_.fetch_add(1u, std::memory_order_release);
	}

	*info = {};
	info->geometry = {
		CpuHdmiScaler::kOverlayWidth,
		CpuHdmiScaler::kOverlayHeight,
		CpuHdmiScaler::kOverlayStrideWords * 4u,
		static_cast<std::uint32_t>(CpuHdmiScaler::kOverlaySlotBytes),
		CpuHdmiScaler::kOverlaySlotCount,
	};
	info->pixel_format = 2u;
	info->picture = Picture();
	info->configured = true;
	info->enabled = true;
	info->displayed_sequence = seq;
	return {};
}

void CpuHdmiWorker::SetOverlayVisible(bool visible)
{
	std::lock_guard<std::mutex> lock(overlay_mutex_);
	if (overlay_visible_ == visible) return;
	overlay_visible_ = visible;
	if (!visible) {
		const bool had_published = has_published_overlay_;
		has_published_overlay_ = false;
		pending_idx_ = -1;
		if (had_published) overlay_seq_.fetch_add(1u, std::memory_order_release);
	} else if (has_published_overlay_) {
		overlay_seq_.fetch_add(1u, std::memory_order_release);
	}
}

std::uint64_t CpuHdmiWorker::OverlayFramesComposited() const
{
	std::lock_guard<std::mutex> lock(overlay_mutex_);
	return overlay_frames_composited_;
}

MenuRect CpuHdmiWorker::Picture() const
{
	switch (nds_layout_.load()) {
	case CpuHdmiNdsLayout::stacked: return native::kNdsStacked;
	case CpuHdmiNdsLayout::side_by_side: return native::kNdsSideBySide;
	case CpuHdmiNdsLayout::none: break;
	}
	const unsigned width = picture_width_.load();
	return {static_cast<std::uint16_t>((CpuHdmiScaler::kOutWidth - width) / 2u), 0u,
		static_cast<std::uint16_t>(width), static_cast<std::uint16_t>(CpuHdmiScaler::kPictureHeight)};
}

Error CpuHdmiWorker::Start(const CpuHdmiRequest& request, std::unique_ptr<CpuHdmiBackend> backend,
	CpuHdmiStatus* result, bool initial_overlay_visible, CpuHdmiNdsLayout nds_layout,
	const CpuHdmiSlotPolicy* slot_policy)
{
	if (!backend || !result)
		return {ErrorCode::invalid_request, "CPU HDMI requires backend and status output", "menu"};
	if (slot_policy && !slot_policy->enabled) {
		return {ErrorCode::unsupported_interface,
			"core package [cpu] topology does not allocate fes.routine.hdmi_scanout", "menu"};
	}
	if (running_.load(std::memory_order_acquire))
		return {ErrorCode::busy, "CPU HDMI presenter is already running", "menu"};
	if (thread_.joinable()) thread_.join();

	CpuHdmiRequest normalized = request;
	normalized.poll_us = std::max<std::uint32_t>(10, std::min<std::uint32_t>(5000, request.poll_us));
	normalized.stripes = std::max<std::uint32_t>(1, std::min<std::uint32_t>(16, request.stripes));
	if (nds_layout != CpuHdmiNdsLayout::none) {
		// The two panels need complete captures. Interpolation or bloom
		// across the boundary would mix their edge pixels.
		normalized.mode = CpuHdmiDeliveryMode::frame;
		normalized.scale = CpuHdmiScaleMode::nearest;
		normalized.crt = CpuHdmiCrtMode::none;
		normalized.stripes = 1;
	}
	int helper_cpu = -1;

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
			std::vector<int> a76_cpus;
			for (int cpu = 0; cpu < CPU_SETSIZE; ++cpu) {
				if (!CPU_ISSET(cpu, &available_cpus)) continue;
				highest = cpu;
				if (IsCortexA76Cpu(cpu)) a76_cpus.push_back(cpu);
			}
			const bool allow_helper = !slot_policy || slot_policy->allow_helper;
			if (slot_policy && slot_policy->primary_cpu >= 0 &&
				slot_policy->primary_cpu < CPU_SETSIZE &&
				CPU_ISSET(slot_policy->primary_cpu, &available_cpus)) {
				normalized.cpu = slot_policy->primary_cpu;
				if (allow_helper && normalized.crt != CpuHdmiCrtMode::none &&
					slot_policy->helper_cpu >= 0 &&
					slot_policy->helper_cpu < CPU_SETSIZE &&
					CPU_ISSET(slot_policy->helper_cpu, &available_cpus) &&
					slot_policy->helper_cpu != normalized.cpu) {
					helper_cpu = slot_policy->helper_cpu;
				}
			} else if (a76_cpus.size() >= 2u && allow_helper && normalized.crt != CpuHdmiCrtMode::none) {
				normalized.cpu = a76_cpus.back();
				helper_cpu = a76_cpus[a76_cpus.size() - 2u];
			} else if (!a76_cpus.empty()) {
				normalized.cpu = a76_cpus.back();
			} else {
				normalized.cpu = highest;
			}
		}
	}
#else
	(void)slot_policy;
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

	const Error ov_init = InitOverlayStorageLocked(initial_overlay_visible);
	if (!ov_init.ok()) {
		backend->Close();
		std::lock_guard<std::mutex> lock(mutex_);
		status_ = {};
		status_.state = "failed";
		status_.error = ov_init.message;
		status_.scale = normalized.scale;
		status_.mode = normalized.mode;
		status_.stripes = normalized.stripes;
		status_.crt = normalized.crt;
		status_.cpu = normalized.cpu;
		status_.poll_us = normalized.poll_us;
		*result = status_;
		return ov_init;
	}

	if (nds_layout == CpuHdmiNdsLayout::none) picture_width_.store(backend->Picture().width);
	nds_layout_.store(nds_layout);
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
		shown_ = {};
		display_stop_ = false;
		display_wanted_.store(0);
	}

	try {
		display_thread_ = std::thread(&CpuHdmiWorker::CopyDisplayFrames, this, mapping, normalized.cpu);
		thread_ = std::thread(&CpuHdmiWorker::Run, this, normalized, mapping, initial, helper_cpu);
	} catch (...) {
		StopDisplayCopies();
		running_.store(false, std::memory_order_release);
		std::unique_ptr<CpuHdmiBackend> owned;
		{
			std::lock_guard<std::mutex> lock(mutex_);
			owned = std::move(backend_);
			status_.state = "failed";
			status_.error = "failed to spawn CPU HDMI worker thread";
			if (screenshot_) {
				screenshot_->set_value({{ErrorCode::io_failed, status_.error, "capture"}, {}});
				screenshot_.reset();
			}
			auto fail_waiters = [&](std::vector<std::promise<CapturedFrame>>& waiters) {
				for (auto& w : waiters) {
					CapturedFrame failed;
					failed.error = {ErrorCode::io_failed, status_.error, "capture"};
					w.set_value(std::move(failed));
				}
				waiters.clear();
			};
			fail_waiters(raw_waiters_);
			fail_waiters(display_waiters_);
			fail_waiters(auto_waiters_);
			*result = status_;
		}
		if (owned) owned->Close();
		TeardownOverlayStorage();
		return {ErrorCode::io_failed, "failed to spawn CPU HDMI worker thread", "menu"};
	}
	return {};
}

Error CpuHdmiWorker::QueuePresentedFrame(std::future<DreamcastFrame>* result)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!running_.load(std::memory_order_acquire) || stop_requested_.load(std::memory_order_acquire))
		return {ErrorCode::io_failed, "CPU HDMI presenter is unavailable", "capture"};
	if (screenshot_)
		return {ErrorCode::busy, "CPU HDMI screenshot is pending", "capture"};
	screenshot_ = std::make_unique<std::promise<DreamcastFrame>>();
	*result = screenshot_->get_future();
	return {};
}

Error CpuHdmiWorker::QueueFrameCapture(FrameCaptureSource source, std::future<CapturedFrame>* result)
{
	if (!result)
		return {ErrorCode::invalid_request, "missing frame capture output", "capture"};
	std::lock_guard<std::mutex> lock(mutex_);
	if (!running_.load(std::memory_order_acquire) || stop_requested_.load(std::memory_order_acquire))
		return {ErrorCode::io_failed, "CPU HDMI presenter is unavailable", "capture"};
	constexpr std::size_t kMaxQueuedWaiters = 16u;
	if (raw_waiters_.size() + auto_waiters_.size() + display_wanted_.load() >= kMaxQueuedWaiters)
		return {ErrorCode::busy, "too many concurrent frame capture requests", "capture"};
	std::promise<CapturedFrame> promise;
	*result = promise.get_future();
	switch (source) {
	case FrameCaptureSource::raw:
		raw_waiters_.push_back(std::move(promise));
		break;
	case FrameCaptureSource::display:
		display_waiters_.push_back(std::move(promise));
		display_wanted_.fetch_add(1);
		display_wake_.notify_one();
		break;
	case FrameCaptureSource::auto_select:
	default:
		auto_waiters_.push_back(std::move(promise));
		break;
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
	TeardownOverlayStorage();
	return snapshot;
}

namespace {

std::uint64_t CaptureMonotonicNs()
{
#if defined(__linux__)
	struct timespec ts {};
	if (clock_gettime(CLOCK_MONOTONIC, &ts) == 0) {
		return static_cast<std::uint64_t>(ts.tv_sec) * 1000000000ull +
			static_cast<std::uint64_t>(ts.tv_nsec);
	}
#endif
	return static_cast<std::uint64_t>(
		std::chrono::duration_cast<std::chrono::nanoseconds>(
			std::chrono::steady_clock::now().time_since_epoch()).count());
}

std::string PresentedFramePpm(const std::uint32_t* pixels, bool cropped)
{
	constexpr auto width = CpuHdmiScaler::kOutWidth;
	constexpr auto height = CpuHdmiScaler::kOutHeight;
	const auto stride = cropped ? CpuHdmiScaler::kPictureWidth : width;
	const auto left = cropped ? CpuHdmiScaler::kPictureLeft : 0u;
	std::string ppm = "P6\n" + std::to_string(width) + " " + std::to_string(height) + "\n255\n";
	const auto header = ppm.size();
	alignas(64) std::uint32_t row[width];
	ppm.resize(header + width * height * 3u);
	for (unsigned y = 0; y < height; ++y) {
		auto* dst = &ppm[header + (y * width + left) * 3u];
		LoadCaptureRow(pixels + y * stride, row, stride);
		for (unsigned x = 0; x < stride; ++x) {
			const auto pixel = row[x];
			*dst++ = static_cast<char>(pixel >> 16);
			*dst++ = static_cast<char>(pixel >> 8);
			*dst++ = static_cast<char>(pixel);
		}
	}
	return ppm;
}

// Copies a scanout slot while the presenter may start rewriting it. The caller
// gives up on the copy once `writes` has moved on.
#if defined(__SANITIZE_THREAD__)
__attribute__((no_sanitize("thread")))
#endif
bool CopyShownSlot(const std::uint32_t* pixels, unsigned stride,
	const std::atomic<std::uint32_t>& writes, std::uint32_t expected, std::uint32_t* out)
{
	constexpr unsigned kRowsPerCheck = 16u;
	for (unsigned y = 0; y < CpuHdmiScaler::kOutHeight; ++y) {
		const std::uint32_t* src = pixels + static_cast<std::size_t>(y) * stride;
		std::uint32_t* dst = out + static_cast<std::size_t>(y) * stride;
#if defined(__SANITIZE_THREAD__)
		for (unsigned x = 0; x < stride; ++x) dst[x] = src[x];
#else
		LoadCaptureRow(src, dst, stride);
#endif
		if ((y + 1u) % kRowsPerCheck == 0) {
			WindowReadFence();
			if (writes.load(std::memory_order_acquire) != expected) return false;
		}
	}
	static_assert(CpuHdmiScaler::kOutHeight % kRowsPerCheck == 0, "the last row must be checked");
	return true;
}

void DisplayFrameRgb24(const std::uint32_t* pixels, bool cropped, std::string* out)
{
	constexpr auto width = CpuHdmiScaler::kOutWidth;
	constexpr auto height = CpuHdmiScaler::kOutHeight;
	const auto stride = cropped ? CpuHdmiScaler::kPictureWidth : width;
	const auto left = cropped ? CpuHdmiScaler::kPictureLeft : 0u;
	out->assign(static_cast<std::size_t>(width) * height * 3u, '\0');
	for (unsigned y = 0; y < height; ++y) {
		char* dst = &(*out)[(static_cast<std::size_t>(y) * width + left) * 3u];
		const std::uint32_t* row = pixels + static_cast<std::size_t>(y) * stride;
		for (unsigned x = 0; x < stride; ++x) {
			const auto pixel = row[x];
			*dst++ = static_cast<char>(pixel >> 16);
			*dst++ = static_cast<char>(pixel >> 8);
			*dst++ = static_cast<char>(pixel);
		}
	}
}

bool CaptureRawFrameRgb24(const CpuHdmiMapping& mapping, const CapturedFrameMeta& frame,
	std::string* out)
{
	const volatile std::uint32_t* trailer = mapping.capture_trailers[frame.slot_index];
	if (!frame.pixels || !trailer) return false;

	const std::uint32_t seq_before = LoadTrailerSequence(trailer);
	if (seq_before != frame.sequence) return false;
	WindowReadFence();
	CpuHdmiCaptureFormat fmt_before = CpuHdmiCaptureFormat::bgrx8888;
	if (!CaptureFormatFromMagic(trailer[4], &fmt_before) || fmt_before != frame.format)
		return false;

	alignas(64) std::uint32_t palette[256]{};
	alignas(64) std::uint32_t row_buf[CpuHdmiScaler::kOutWidth]{};
	if (frame.format == CpuHdmiCaptureFormat::index8) {
		LoadCapturePalette(frame.pixels, palette);
	}

	out->resize(static_cast<std::size_t>(frame.width) * frame.height * 3u);
	for (unsigned y = 0; y < frame.height; ++y) {
		const volatile std::uint32_t* src_row = frame.pixels + static_cast<std::size_t>(y) * frame.stride_words;
		char* dst = &(*out)[static_cast<std::size_t>(y) * frame.width * 3u];
		switch (frame.format) {
		case CpuHdmiCaptureFormat::index8: {
			const unsigned packed_words = (frame.width + 3u) >> 2;
			LoadCaptureRow(src_row, row_buf, packed_words);
			for (unsigned x = 0; x < frame.width; ++x) {
				const std::uint8_t idx = static_cast<std::uint8_t>(
					(row_buf[x >> 2] >> ((x & 3u) * 8u)) & 0xFFu);
				const std::uint32_t pixel = palette[idx];
				*dst++ = static_cast<char>(pixel >> 16);
				*dst++ = static_cast<char>(pixel >> 8);
				*dst++ = static_cast<char>(pixel);
			}
			break;
		}
		case CpuHdmiCaptureFormat::rgb565: {
			const unsigned packed_words = (frame.width + 1u) >> 1;
			LoadCaptureRow(src_row, row_buf, packed_words);
			for (unsigned x = 0; x < frame.width; ++x) {
				const std::uint16_t v = static_cast<std::uint16_t>(
					(row_buf[x >> 1] >> ((x & 1u) * 16u)) & 0xFFFFu);
				const std::uint32_t r5 = (v >> 11) & 0x1Fu;
				const std::uint32_t g6 = (v >> 5) & 0x3Fu;
				const std::uint32_t b5 = v & 0x1Fu;
				*dst++ = static_cast<char>((r5 << 3) | (r5 >> 2));
				*dst++ = static_cast<char>((g6 << 2) | (g6 >> 4));
				*dst++ = static_cast<char>((b5 << 3) | (b5 >> 2));
			}
			break;
		}
		case CpuHdmiCaptureFormat::bgr888: {
			const unsigned packed_words = (frame.width * 3u + 3u) / 4u;
			LoadCaptureRow(src_row, row_buf, packed_words);
			const auto* bytes = reinterpret_cast<const unsigned char*>(row_buf);
			for (unsigned x = 0; x < frame.width; ++x) {
				const auto* p = bytes + x * 3u;
				*dst++ = static_cast<char>(p[2]);
				*dst++ = static_cast<char>(p[1]);
				*dst++ = static_cast<char>(p[0]);
			}
			break;
		}
		case CpuHdmiCaptureFormat::bgrx8888:
		case CpuHdmiCaptureFormat::direct:
		default: {
			LoadCaptureRow(src_row, row_buf, frame.width);
			for (unsigned x = 0; x < frame.width; ++x) {
				const std::uint32_t pixel = row_buf[x];
				*dst++ = static_cast<char>(pixel >> 16);
				*dst++ = static_cast<char>(pixel >> 8);
				*dst++ = static_cast<char>(pixel);
			}
			break;
		}
		}
	}

	WindowReadFence();
	CpuHdmiCaptureFormat fmt_after = CpuHdmiCaptureFormat::bgrx8888;
	if (LoadTrailerSequence(trailer) != frame.sequence ||
		!CaptureFormatFromMagic(trailer[4], &fmt_after) || fmt_after != frame.format) {
		out->clear();
		return false;
	}
	return true;
}

// The upper LCD is the left half of every captured row. Copy either
// packed FV56 words for presentation or RGB24 bytes for auto capture.
template<typename Copy>
void StackNdsPanels(unsigned stride, unsigned panel_row, Copy copy)
{
	for (unsigned y = 0; y < kNdsHeight; ++y) {
		copy(y * stride, y * panel_row, panel_row);
		copy(y * stride + panel_row, (y + kNdsHeight) * panel_row, panel_row);
	}
}

// Turns a captured frame as CpuHdmiScaler::RotateFrame turns the shown one.
void TurnFrameRgb24(CpuHdmiRotation rotation, CapturedFrame* frame)
{
	const std::size_t w = frame->width, h = frame->height;
	std::string turned(frame->rgb24.size(), '\0');
	for (std::size_t y = 0; y < h; ++y) {
		for (std::size_t x = 0; x < w; ++x) {
			const std::size_t at = rotation == CpuHdmiRotation::clockwise ? x * h + (h - 1u - y)
				: rotation == CpuHdmiRotation::anticlockwise ? (w - 1u - x) * h + y
				: (h - 1u - y) * w + (w - 1u - x);
			std::memcpy(&turned[at * 3u], &frame->rgb24[(y * w + x) * 3u], 3u);
		}
	}
	frame->rgb24 = std::move(turned);
	if (rotation != CpuHdmiRotation::upside_down) std::swap(frame->width, frame->height);
	frame->stride = frame->width * 3u;
}

void FulfillWaiters(std::vector<std::promise<CapturedFrame>>& waiters, const CapturedFrame& frame)
{
	for (auto& waiter : waiters) {
		waiter.set_value(frame);
	}
	waiters.clear();
}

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

void CpuHdmiWorker::BeginSlotWrite(std::uint8_t slot)
{
	slot_writes_[slot].fetch_add(1, std::memory_order_acq_rel);
	WindowWriteFence();
}

void CpuHdmiWorker::PublishSlot(std::uint8_t slot, bool cropped)
{
	std::lock_guard<std::mutex> lock(mutex_);
	shown_.valid = true;
	shown_.cropped = cropped;
	shown_.slot = slot;
	shown_.writes = slot_writes_[slot].load(std::memory_order_relaxed);
	if (!display_waiters_.empty()) display_wake_.notify_one();
}

void CpuHdmiWorker::StopDisplayCopies()
{
	{
		std::lock_guard<std::mutex> lock(mutex_);
		display_stop_ = true;
	}
	display_wake_.notify_all();
	if (display_thread_.joinable()) display_thread_.join();
}

void CpuHdmiWorker::CopyDisplayFrames(CpuHdmiMapping mapping, int presenter_cpu)
{
#if defined(__linux__)
	cpu_set_t mask;
	CPU_ZERO(&mask);
	if (presenter_cpu >= 0 && presenter_cpu < CPU_SETSIZE &&
		pthread_getaffinity_np(pthread_self(), sizeof(mask), &mask) == 0) {
		CPU_CLR(presenter_cpu, &mask);
		if (CPU_COUNT(&mask) > 0) (void)pthread_setaffinity_np(pthread_self(), sizeof(mask), &mask);
	}
#else
	(void)presenter_cpu;
#endif
	// Callers of Runtime::CaptureFrame give up after four seconds.
	constexpr auto kGiveUp = std::chrono::seconds(2);
	std::vector<std::uint32_t> pixels;
	std::unique_lock<std::mutex> lock(mutex_);
	for (;;) {
		display_wake_.wait(lock, [&] {
			return display_stop_ || (shown_.valid && !display_waiters_.empty());
		});
		if (display_stop_) return;
		std::vector<std::promise<CapturedFrame>> batch;
		batch.swap(display_waiters_);

		CapturedFrame frame;
		frame.error = {ErrorCode::io_failed, "display picture kept changing during capture", "capture"};
		const auto deadline = std::chrono::steady_clock::now() + kGiveUp;
		pixels.resize(static_cast<std::size_t>(CpuHdmiScaler::kOutWidth) * CpuHdmiScaler::kOutHeight);
		while (std::chrono::steady_clock::now() < deadline) {
			if (display_stop_) {
				frame.error = {ErrorCode::io_failed, "CPU HDMI stopped before capture", "capture"};
				break;
			}
			const ShownSlot shown = shown_;
			const std::uint32_t sequence = status_.last_displayed_sequence;
			const std::atomic<std::uint32_t>& writes = slot_writes_[shown.slot];
			lock.unlock();
			const bool copied = writes.load(std::memory_order_acquire) == shown.writes &&
				CopyShownSlot(mapping.scanout_slots[shown.slot],
					shown.cropped ? CpuHdmiScaler::kPictureWidth : CpuHdmiScaler::kOutWidth,
					writes, shown.writes, pixels.data());
			if (copied) {
				frame.error = {};
				frame.source = "display";
				frame.capture_format = "bgrx8888";
				frame.width = CpuHdmiScaler::kOutWidth;
				frame.height = CpuHdmiScaler::kOutHeight;
				frame.stride = CpuHdmiScaler::kOutWidth * 3u;
				frame.sequence = sequence;
				frame.monotonic_ns = CaptureMonotonicNs();
				DisplayFrameRgb24(pixels.data(), shown.cropped, &frame.rgb24);
			} else {
				// A beam-raced frame is being drawn into the shown slot.
				std::this_thread::sleep_for(std::chrono::microseconds(500));
			}
			lock.lock();
			if (copied) break;
		}
		lock.unlock();
		const auto served = static_cast<unsigned>(batch.size());
		display_wanted_.fetch_sub(served);
		FulfillWaiters(batch, frame);
		lock.lock();
	}
}

void CpuHdmiWorker::Run(CpuHdmiRequest request, CpuHdmiMapping mapping,
	std::array<std::uint32_t, kCaptureSlotCount> initial, int helper_cpu)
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
	CpuHdmiBandHelper helper;
	if (helper_cpu >= 0) (void)helper.Start(helper_cpu, request.realtime);
	std::uint64_t overlay_gen_seen = 0;
	const CpuHdmiOverlayView* active_overlay = nullptr;
	std::uint64_t pillarbox_version = 1;
	std::uint64_t slot_pillarbox_version[kScanoutSlotCount] = {0, 0};
	std::uint64_t last_rendered_overlay_gen = 0;
	bool has_last_frame = false;
	CapturedFrameMeta last_frame;
	alignas(64) std::uint32_t frame_palette[256]{};
	alignas(64) std::uint32_t last_frame_palette[256]{};

	RasterEstimator raster;
	std::uint32_t last_presented = 0;
	std::array<std::uint32_t, kCaptureSlotCount> slot_sequences = initial;
	bool has_prev_displayed = false;
	std::uint64_t prev_displayed_ns = 0;
	bool has_active_slot = false;
	std::uint8_t active_slot = 0;
	bool crop_supported = true;
	bool crop_armed = false;
	bool active_slot_cropped = false;
	bool screenshot_ready = false;
	bool has_margin_sample = false;
	std::int32_t min_beam_margin = 0;
	bool has_poll_underflow_base = false;
	std::uint32_t last_poll_underflows = 0;
	std::uint64_t beam_frames_since_poll = 0;
	std::uint64_t last_scanout_poll_ns = 0;
	std::string failure_message;

	auto ensure_crop_armed = [&](bool want_crop, bool* use_crop_out) -> Error {
		bool target_crop = want_crop && crop_supported;
		if (target_crop != crop_armed) {
			const Error crop_err = backend_->SetScanoutCrop(target_crop);
			if (!crop_err.ok()) {
				if (target_crop &&
					(crop_err.code == ErrorCode::unsupported_interface ||
					 crop_err.code == ErrorCode::invalid_request)) {
					crop_supported = false;
					target_crop = false;
				} else {
					return crop_err;
				}
			} else {
				crop_armed = target_crop;
			}
		}
		*use_crop_out = target_crop;
		return {};
	};

	// The core may change its picture's shape at any time (an option or a video
	// mode), so follow it between frames.
	constexpr std::uint64_t kShapePollNs = 100000000ull;
	std::uint64_t last_shape_ns = 0;
	CpuHdmiRotation rotation = CpuHdmiRotation::none;
	const auto layout = nds_layout_.load();
	const bool nds = layout != CpuHdmiNdsLayout::none;
	std::vector<std::uint32_t> arranged;
	if (nds) scaler.SetPictureWidth(Picture().w);
	auto follow_picture_shape = [&]() {
		if (nds) return;
		// After a direct frame, the core's shape counts again.
		if (picture_width_.load() != scaler.PictureWidth()) picture_width_.store(scaler.PictureWidth());
		const std::uint64_t now = NowNs();
		if (last_shape_ns != 0 && now - last_shape_ns < kShapePollNs) return;
		last_shape_ns = now;
		const CpuHdmiPicture picture = backend_->Picture();
		scaler.SetPictureWidth(picture.width);
		helper.SetPictureWidth(picture.width);
		picture_width_.store(picture.width);
		rotation = picture.rotation;
	};
	follow_picture_shape();

	const std::uint32_t spin_sleep_us = std::min<std::uint32_t>(request.poll_us, 50u);
	std::uint64_t wait_start = NowNs();

	unsigned raw_race_retries = 0;
	auto service_frame_waiters = [&]() {
		std::vector<std::promise<CapturedFrame>> raw_batch;
		std::vector<std::promise<CapturedFrame>> auto_batch;
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (!raw_waiters_.empty()) raw_batch.swap(raw_waiters_);
			if (!auto_waiters_.empty()) auto_batch.swap(auto_waiters_);
		}
		if (!raw_batch.empty() || !auto_batch.empty()) {
			CapturedFrameMeta raw_meta;
			bool have_raw = false;
			if (has_last_frame) {
				const volatile std::uint32_t* last_trailer =
					mapping.capture_trailers[last_frame.slot_index];
				CpuHdmiCaptureFormat last_fmt = CpuHdmiCaptureFormat::bgrx8888;
				if (LoadTrailerSequence(last_trailer) == last_frame.sequence &&
					CaptureFormatFromMagic(last_trailer[4], &last_fmt) &&
					last_fmt == last_frame.format) {
					raw_meta = last_frame;
					have_raw = true;
				}
			}
			if (!have_raw) {
				have_raw = ChooseNewestFrame(mapping, initial.data(), 0u, &raw_meta, nds);
			}
			if (have_raw) {
				CapturedFrame raw_frame;
				if (CaptureRawFrameRgb24(mapping, raw_meta, &raw_frame.rgb24)) {
					raw_frame.source = "raw";
					raw_frame.capture_format = CaptureFormatName(raw_meta.format);
					raw_frame.width = raw_meta.width;
					raw_frame.height = raw_meta.height;
					raw_frame.stride = raw_meta.width * 3u;
					raw_frame.sequence = raw_meta.sequence;
					raw_frame.monotonic_ns = CaptureMonotonicNs();
					raw_race_retries = 0;
					FulfillWaiters(raw_batch, raw_frame);
					// A viewer that does not ask for the core's own frame gets
					// it the way up it is shown.
					if (!auto_batch.empty() && layout == CpuHdmiNdsLayout::stacked) {
						std::string stacked(raw_frame.rgb24.size(), '\0');
						StackNdsPanels(raw_frame.stride, kNdsWidth * 3,
							[&](unsigned src, unsigned dst, unsigned bytes) {
								raw_frame.rgb24.copy(&stacked[dst], bytes, src);
							});
						raw_frame.rgb24.swap(stacked);
						raw_frame.width = kNdsWidth;
						raw_frame.height = 2 * kNdsHeight;
						raw_frame.stride = kNdsWidth * 3;
					} else if (rotation != CpuHdmiRotation::none && raw_meta.format != CpuHdmiCaptureFormat::direct &&
						!auto_batch.empty()) {
						TurnFrameRgb24(rotation, &raw_frame);
					}
					FulfillWaiters(auto_batch, raw_frame);
				} else if (++raw_race_retries >= 8u) {
					raw_race_retries = 0;
					CapturedFrame err_frame;
					err_frame.error = {ErrorCode::io_failed, "capture slot raced", "capture"};
					FulfillWaiters(raw_batch, err_frame);
					// With a picture on screen, auto_batch takes that instead, below.
					if (!has_active_slot) FulfillWaiters(auto_batch, err_frame);
				}
			}
		}
		if (!raw_batch.empty() || !auto_batch.empty()) {
			std::lock_guard<std::mutex> lock(mutex_);
			raw_waiters_.insert(raw_waiters_.end(),
				std::make_move_iterator(raw_batch.begin()),
				std::make_move_iterator(raw_batch.end()));
			auto& auto_next = has_active_slot ? display_waiters_ : auto_waiters_;
			if (has_active_slot && !auto_batch.empty()) {
				display_wanted_.fetch_add(static_cast<unsigned>(auto_batch.size()));
				display_wake_.notify_one();
			}
			auto_next.insert(auto_next.end(),
				std::make_move_iterator(auto_batch.begin()),
				std::make_move_iterator(auto_batch.end()));
		}
	};

	while (!stop_requested_.load(std::memory_order_acquire)) {
		if (screenshot_ready) {
			std::unique_ptr<std::promise<DreamcastFrame>> screenshot;
			{
				std::lock_guard<std::mutex> lock(mutex_);
				screenshot = std::move(screenshot_);
			}
			if (screenshot) {
				screenshot->set_value({{}, PresentedFramePpm(
					mapping.scanout_slots[active_slot], active_slot_cropped)});
			}
		}
		service_frame_waiters();
		const std::uint64_t latest_ov_seq = overlay_seq_.load(std::memory_order_acquire);
		if (latest_ov_seq != overlay_gen_seen) {
			std::lock_guard<std::mutex> ov_lock(overlay_mutex_);
			if (overlay_visible_ && has_published_overlay_) {
				if (pending_idx_ >= 0) {
					render_idx_ = pending_idx_;
					pending_idx_ = -1;
				}
				active_overlay =
					(render_idx_ >= 0) ? &overlay_buffers_[render_idx_].view : nullptr;
			} else {
				active_overlay = nullptr;
			}
			overlay_gen_seen = overlay_seq_.load(std::memory_order_relaxed);
			++pillarbox_version;
		}

		if (CaptureRestarted(mapping, slot_sequences.data())) last_presented = 0;

		bool seen_progress = false;
		CapturedFrameMeta frame;
		// A turned picture's first line takes the capture's last, so it is made
		// a whole frame at a time.
		bool whole_frame = request.mode == CpuHdmiDeliveryMode::frame || rotation != CpuHdmiRotation::none;
		const bool found = whole_frame
			? ChooseNewestFrame(mapping, initial.data(), last_presented, &frame, nds)
			: ChooseStripeCandidate(mapping, initial.data(), last_presented, &seen_progress, &frame);

		(void)raster.Update(mapping.capture_trailers[0], NowNs(), backend_->RefreshHz());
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

		bool overlay_only_refresh = false;
		if (!found) {
			const bool overlay_dirty = (last_rendered_overlay_gen != overlay_gen_seen);
			if (!overlay_dirty) {
				std::this_thread::sleep_for(std::chrono::microseconds(request.poll_us));
				continue;
			}
			if (has_last_frame) {
				const volatile std::uint32_t* last_trailer =
					mapping.capture_trailers[last_frame.slot_index];
				CpuHdmiCaptureFormat last_fmt = CpuHdmiCaptureFormat::bgrx8888;
				if (LoadTrailerSequence(last_trailer) != last_frame.sequence ||
					!CaptureFormatFromMagic(last_trailer[4], &last_fmt) ||
					last_fmt != last_frame.format) {
					// Capture slot updated; retry loop immediately to pick up the new frame.
					has_last_frame = false;
					continue;
				}
				frame = last_frame;
				frame.in_progress = false;
				frame.write_line = frame.height;
				overlay_only_refresh = true;
			} else if (active_overlay != nullptr || has_active_slot) {
				bool use_crop = false;
				const Error crop_err = ensure_crop_armed(active_overlay == nullptr, &use_crop);
				if (!crop_err.ok()) {
					failure_message = crop_err.message;
					break;
				}
				std::uint8_t black_slot = 0;
				const Error slot_err = backend_->BackSlot(&black_slot);
				if (!slot_err.ok()) {
					failure_message = slot_err.message;
					break;
				}
				if (black_slot >= kScanoutSlotCount) {
					failure_message = "invalid scanout back slot";
					break;
				}
				BeginSlotWrite(black_slot);
				if (use_crop) {
					CpuHdmiScaler::FillCroppedBlack(mapping.scanout_slots[black_slot]);
				} else {
					CpuHdmiScaler::CompositeOverlayOverBlack(active_overlay,
						mapping.scanout_slots[black_slot], CpuHdmiScaler::kOutStrideWords,
						0u, CpuHdmiScaler::kPictureHeight);
				}
				WindowWriteFence();
				if (stop_requested_.load(std::memory_order_acquire)) break;
				MenuDisplayInfo info;
				const Error present_err = backend_->Present(black_slot, request.poll_us, &info);
				if (!present_err.ok()) {
					failure_message = present_err.message;
					break;
				}
				active_slot = black_slot;
				has_active_slot = true;
				screenshot_ready = true;
				active_slot_cropped = use_crop;
				PublishSlot(black_slot, use_crop);
				last_scanout_poll_ns = NowNs();
				slot_pillarbox_version[black_slot] = use_crop ? 0 : pillarbox_version;
				last_rendered_overlay_gen = overlay_gen_seen;
				if (active_overlay != nullptr) {
					std::lock_guard<std::mutex> ov_lock(overlay_mutex_);
					++overlay_frames_composited_;
				}
				std::lock_guard<std::mutex> lock(mutex_);
				status_.last_displayed_sequence = info.displayed_sequence;
				continue;
			} else {
				last_rendered_overlay_gen = overlay_gen_seen;
				std::this_thread::sleep_for(std::chrono::microseconds(request.poll_us));
				continue;
			}
		}
		const std::uint64_t cap_seen_ns = NowNs();

		// A direct frame is complete, and already has the output's size.
		const bool direct = frame.format == CpuHdmiCaptureFormat::direct;
		if (direct) picture_width_.store(CpuHdmiScaler::kOutWidth);
		else follow_picture_shape();
		whole_frame = direct || request.mode == CpuHdmiDeliveryMode::frame || rotation != CpuHdmiRotation::none;
		if (whole_frame && frame.in_progress) continue;
		bool use_crop = false;
		const Error crop_err = ensure_crop_armed(
			active_overlay == nullptr && !direct && scaler.FitsCrop(), &use_crop);
		if (!crop_err.ok()) {
			failure_message = crop_err.message;
			break;
		}

		// Probe raster beacon on first beam frame if needed; force double-buffered
		// Present whenever transitioning between packed 960x720 and full 1280x720 scanout.
		// A display capture needs a slot that stays as shown for a frame.
		const bool use_beam_direct =
			!whole_frame && (request.mode == CpuHdmiDeliveryMode::beam) && has_active_slot && raster.active &&
			(use_crop == active_slot_cropped) && display_wanted_.load() == 0;

		std::uint8_t target_slot = 0;
		if (use_beam_direct) {
			// A discarded beam update may have overwritten part of this slot.
			screenshot_ready = false;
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
		BeginSlotWrite(target_slot);

		const unsigned dst_stride =
			use_crop ? CpuHdmiScaler::kPictureWidth : CpuHdmiScaler::kOutStrideWords;
		const bool need_pillarboxes =
			!use_crop && !direct && scaler.FitsCrop() && (slot_pillarbox_version[target_slot] != pillarbox_version);
		// A cropped or 1280-wide picture leaves this slot without pillarboxes.
		const std::uint64_t drawn_pillarbox_version =
			(!use_crop && !direct && scaler.FitsCrop()) ? pillarbox_version : 0;
		const unsigned cap_stride = frame.stride_words;
		if (frame.format == CpuHdmiCaptureFormat::index8) {
			if (overlay_only_refresh) {
				std::memcpy(frame_palette, last_frame_palette, sizeof(frame_palette));
			} else {
				WindowReadFence();
				LoadCapturePalette(mapping.capture_slots[frame.slot_index], frame_palette);
			}
		}
		const std::uint32_t* active_palette =
			(frame.format == CpuHdmiCaptureFormat::index8) ? frame_palette : nullptr;

		const volatile std::uint32_t* picture_src = frame.pixels;
		unsigned picture_stride = cap_stride, picture_w = frame.width, picture_h = frame.height;
		CpuHdmiCaptureFormat picture_format = frame.format;
		if (nds) {
			// Each LCD scales to 480x360. For side-by-side, keep the black
			// rows above and below both panels in the reusable frame.
			picture_w = layout == CpuHdmiNdsLayout::stacked ? kNdsWidth : 2 * kNdsWidth;
			picture_h = 2 * kNdsHeight;
			picture_stride = picture_w / 2;
			arranged.resize(picture_stride * picture_h);
			if (layout == CpuHdmiNdsLayout::stacked) {
				StackNdsPanels(cap_stride, picture_stride, [&](unsigned src, unsigned dst, unsigned words) {
					LoadCaptureRow(picture_src + src, arranged.data() + dst, words);
				});
			} else {
				for (unsigned y = 0; y < kNdsHeight; ++y)
					LoadCaptureRow(picture_src + y * cap_stride,
						arranged.data() + (y + kNdsHeight / 2) * picture_stride, picture_stride);
			}
			picture_src = arranged.data();
		} else if (!direct && rotation != CpuHdmiRotation::none) {
			scaler.RotateFrame(picture_src, cap_stride, frame.width, frame.height, frame.format,
				active_palette, rotation, &arranged);
			picture_src = arranged.data();
			if (rotation != CpuHdmiRotation::upside_down) std::swap(picture_w, picture_h);
			picture_stride = picture_w;
			picture_format = CpuHdmiCaptureFormat::bgrx8888;
		}

		auto scale_band_maybe_dual = [&](unsigned oy_begin, unsigned oy_end) {
			const bool worth_dual = helper.Active() && (oy_end - oy_begin) >= 48u &&
				request.crt != CpuHdmiCrtMode::none;
			if (worth_dual) {
				const unsigned mid = oy_begin + ((oy_end - oy_begin) / 2u);
				helper.Dispatch(picture_src,
					picture_stride, picture_w, picture_h,
					request.scale, request.crt, mapping.scanout_slots[target_slot],
					dst_stride, oy_begin, mid, need_pillarboxes, 0,
					active_overlay, picture_format, active_palette);
				scaler.ScaleBandEx(picture_src,
					picture_stride, picture_w, picture_h,
					request.scale, request.crt, mapping.scanout_slots[target_slot],
					dst_stride, mid, oy_end, need_pillarboxes, 0,
					active_overlay, picture_format, active_palette);
				helper.Wait();
			} else {
				scaler.ScaleBandEx(picture_src,
					picture_stride, picture_w, picture_h,
					request.scale, request.crt, mapping.scanout_slots[target_slot],
					dst_stride, oy_begin, oy_end, need_pillarboxes,
					frame.sequence, active_overlay, picture_format, active_palette);
			}
			WindowWriteFence();
		};

		if (whole_frame) {
			if (direct) {
				scaler.CopyFullFrame(frame.pixels, frame.stride_words,
					mapping.scanout_slots[target_slot], active_overlay);
				WindowWriteFence();
			} else {
				scale_band_maybe_dual(0u, CpuHdmiScaler::kPictureHeight);
			}

			const volatile std::uint32_t* frame_trailer =
				mapping.capture_trailers[frame.slot_index];
			CpuHdmiCaptureFormat commit_fmt = CpuHdmiCaptureFormat::bgrx8888;
			if (LoadTrailerSequence(frame_trailer) != frame.sequence ||
				!CaptureFormatFromMagic(frame_trailer[4], &commit_fmt) ||
				commit_fmt != frame.format) {
				scaler.InvalidateFrameCache();
				helper.InvalidateFrameCache();
				if (!overlay_only_refresh) {
					std::lock_guard<std::mutex> lock(mutex_);
					++status_.slot_races;
				}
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

			active_slot = target_slot;
			has_active_slot = true;
			screenshot_ready = true;
			active_slot_cropped = use_crop;
			PublishSlot(target_slot, use_crop);
			slot_pillarbox_version[target_slot] = drawn_pillarbox_version;
			last_rendered_overlay_gen = overlay_gen_seen;
			last_frame = frame;
			last_frame.in_progress = false;
			last_frame.write_line = frame.height;
			has_last_frame = true;
			if (frame.format == CpuHdmiCaptureFormat::index8)
				std::memcpy(last_frame_palette, frame_palette, sizeof(last_frame_palette));
			service_frame_waiters();
			if (active_overlay != nullptr) {
				std::lock_guard<std::mutex> ov_lock(overlay_mutex_);
				++overlay_frames_composited_;
			}

			if (overlay_only_refresh) {
				std::lock_guard<std::mutex> lock(mutex_);
				status_.last_displayed_sequence = info.displayed_sequence;
				continue;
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
				CpuHdmiCaptureFormat commit_fmt = CpuHdmiCaptureFormat::bgrx8888;
				if (commit == frame.sequence && CaptureFormatFromMagic(cap_trailer[4], &commit_fmt)) {
					if (commit_fmt != frame.format) {
						frame_raced = true;
						break;
					}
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
				const std::uint32_t est_v = raster.Update(mapping.capture_trailers[0], now_ns,
					backend_->RefreshHz());
				int chosen_a = -1;
				int chosen_b = -1;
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
					if (chosen_a < 0 || (helper.Active() && chosen_b < 0)) {
						const bool hazard =
							raster.active && IsBeamHazard(est_v, st.oy_begin, st.oy_end);
						const bool timed_out = st.beam_waited &&
							(now_ns >= st.beam_wait_start_ns) &&
							(now_ns - st.beam_wait_start_ns >= kBeamHazardTimeoutNs);
						if (!hazard || timed_out) {
							if (chosen_a < 0) chosen_a = static_cast<int>(s);
							else chosen_b = static_cast<int>(s);
						}
					}
				}

				if (chosen_a < 0) {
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

				BeamStripeState& st_a = plan[static_cast<unsigned>(chosen_a)];
				if (stripe_wait_active) {
					stripe_wait_active = false;
					std::lock_guard<std::mutex> lock(mutex_);
					RecordStage(&status_.stripe_wait,
						now_ns >= stripe_wait_start_ns ? now_ns - stripe_wait_start_ns : 0);
				}
				if (st_a.beam_waited) {
					std::lock_guard<std::mutex> lock(mutex_);
					RecordStage(&status_.beam_wait,
						now_ns >= st_a.beam_wait_start_ns ? now_ns - st_a.beam_wait_start_ns : 0);
				}
				if (raster.active) {
					const std::int32_t margin = BeamSafetyMargin(est_v, st_a.oy_begin, st_a.oy_end);
					if (!has_margin_sample || margin < min_beam_margin) {
						has_margin_sample = true;
						min_beam_margin = margin;
					}
				}
				if (chosen_b >= 0) {
					BeamStripeState& st_b = plan[static_cast<unsigned>(chosen_b)];
					if (st_b.beam_waited) {
						std::lock_guard<std::mutex> lock(mutex_);
						RecordStage(&status_.beam_wait,
							now_ns >= st_b.beam_wait_start_ns ? now_ns - st_b.beam_wait_start_ns : 0);
					}
					if (raster.active) {
						const std::int32_t margin = BeamSafetyMargin(est_v, st_b.oy_begin, st_b.oy_end);
						if (!has_margin_sample || margin < min_beam_margin) {
							has_margin_sample = true;
							min_beam_margin = margin;
						}
					}
				}

				const std::uint64_t scale_s0 = NowNs();
				if (chosen_b >= 0 && helper.Active()) {
					BeamStripeState& st_b = plan[static_cast<unsigned>(chosen_b)];
					helper.Dispatch(frame.pixels,
						cap_stride, frame.width, frame.height,
						request.scale, request.crt, mapping.scanout_slots[target_slot],
						dst_stride, st_b.oy_begin, st_b.oy_end, need_pillarboxes,
						frame.sequence, active_overlay, frame.format, active_palette);
					scaler.ScaleBandEx(frame.pixels,
						cap_stride, frame.width, frame.height,
						request.scale, request.crt, mapping.scanout_slots[target_slot],
						dst_stride, st_a.oy_begin, st_a.oy_end, need_pillarboxes,
						frame.sequence, active_overlay, frame.format, active_palette);
					helper.Wait();
					WindowWriteFence();
				} else {
					scale_band_maybe_dual(st_a.oy_begin, st_a.oy_end);
				}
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

				remaining_mask &= ~(1u << static_cast<unsigned>(chosen_a));
				if (chosen_b >= 0) remaining_mask &= ~(1u << static_cast<unsigned>(chosen_b));
				std::lock_guard<std::mutex> lock(mutex_);
				status_.stripes_rendered += (chosen_b >= 0) ? 2u : 1u;
				RecordStage(&status_.stripe_to_scanout,
					scale_s1 >= st_a.ready_ns ? scale_s1 - st_a.ready_ns : 0);
				if (chosen_b >= 0) {
					BeamStripeState& st_b = plan[static_cast<unsigned>(chosen_b)];
					RecordStage(&status_.stripe_to_scanout,
						scale_s1 >= st_b.ready_ns ? scale_s1 - st_b.ready_ns : 0);
				}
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
					CpuHdmiCaptureFormat commit_fmt = CpuHdmiCaptureFormat::bgrx8888;
					if (commit == frame.sequence && CaptureFormatFromMagic(cap_trailer[4], &commit_fmt)) {
						if (commit_fmt != frame.format) {
							frame_raced = true;
							break;
						}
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
				scale_band_maybe_dual(oy_begin, oy_end);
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
			scaler.InvalidateFrameCache();
			helper.InvalidateFrameCache();
			if (!overlay_only_refresh) {
				std::lock_guard<std::mutex> lock(mutex_);
				++status_.slot_races;
			}
			continue;
		}

		// Ensure the capture frame committed cleanly without getting stomped before Present/done.
		if (!use_beam_direct) {
			while (!stop_requested_.load(std::memory_order_acquire)) {
				const std::uint32_t commit = LoadTrailerSequence(cap_trailer);
				CpuHdmiCaptureFormat commit_fmt = CpuHdmiCaptureFormat::bgrx8888;
				if (commit == frame.sequence && CaptureFormatFromMagic(cap_trailer[4], &commit_fmt)) {
					if (commit_fmt != frame.format) frame_raced = true;
					break;
				}
				const CaptureProgress prog = ReadCaptureProgress(cap_trailer);
				if (!prog.valid || !prog.frame_valid || prog.token != frame.sequence) {
					frame_raced = true;
					break;
				}
				std::this_thread::sleep_for(std::chrono::microseconds(spin_sleep_us));
			}
			if (stop_requested_.load(std::memory_order_acquire)) break;
			if (frame_raced) {
				scaler.InvalidateFrameCache();
				helper.InvalidateFrameCache();
				if (!overlay_only_refresh) {
					std::lock_guard<std::mutex> lock(mutex_);
					++status_.slot_races;
				}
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
			screenshot_ready = true;
			active_slot_cropped = use_crop;
			PublishSlot(target_slot, use_crop);
			last_scanout_poll_ns = after_present_ns;
			if (request.mode == CpuHdmiDeliveryMode::beam && !has_poll_underflow_base) {
				MenuDisplayInfo init_poll;
				if (backend_->PollScanout(&init_poll).ok()) {
					last_poll_underflows = init_poll.underflows;
					has_poll_underflow_base = true;
				}
			}

			slot_pillarbox_version[target_slot] = drawn_pillarbox_version;
			last_rendered_overlay_gen = overlay_gen_seen;
			last_frame = frame;
			last_frame.in_progress = false;
			last_frame.write_line = frame.height;
			has_last_frame = true;
			if (frame.format == CpuHdmiCaptureFormat::index8)
				std::memcpy(last_frame_palette, frame_palette, sizeof(last_frame_palette));
			service_frame_waiters();
			if (active_overlay != nullptr) {
				std::lock_guard<std::mutex> ov_lock(overlay_mutex_);
				++overlay_frames_composited_;
			}

			if (overlay_only_refresh) {
				std::lock_guard<std::mutex> lock(mutex_);
				status_.last_displayed_sequence = info.displayed_sequence;
				continue;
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
			active_slot_cropped = use_crop;
			PublishSlot(target_slot, use_crop);
			slot_pillarbox_version[target_slot] = drawn_pillarbox_version;
			last_rendered_overlay_gen = overlay_gen_seen;
			last_frame = frame;
			last_frame.in_progress = false;
			last_frame.write_line = frame.height;
			has_last_frame = true;
			if (frame.format == CpuHdmiCaptureFormat::index8)
				std::memcpy(last_frame_palette, frame_palette, sizeof(last_frame_palette));
			if (active_overlay != nullptr) {
				std::lock_guard<std::mutex> ov_lock(overlay_mutex_);
				++overlay_frames_composited_;
			}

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

			screenshot_ready = true;
			service_frame_waiters();
			if (overlay_only_refresh) continue;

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

	helper.Stop();
	StopDisplayCopies();
	if (failure_message.empty()) {
		for (unsigned s = 0; s < kScanoutSlotCount; ++s) {
			if (mapping.scanout_slots[s]) {
				std::memset(mapping.scanout_slots[s], 0,
					static_cast<std::size_t>(CpuHdmiScaler::kOutHeight) *
						CpuHdmiScaler::kOutStrideWords * sizeof(std::uint32_t));
			}
		}
		WindowWriteFence();
	}
	backend_->Close();
	if (!failure_message.empty()) {
		std::fprintf(stderr, "mister-runtime operation=cpu_hdmi phase=worker error=io_failed message=%s\n",
			failure_message.c_str());
		std::fflush(stderr);
	}
	const std::uint64_t finished_ns = NowNs();
	{
		std::lock_guard<std::mutex> lock(mutex_);
		if (screenshot_) {
			screenshot_->set_value({{ErrorCode::io_failed, "CPU HDMI stopped before capture", "capture"}, {}});
			screenshot_.reset();
		}
		{
			CapturedFrame err_frame;
			err_frame.error = {ErrorCode::io_failed, "CPU HDMI stopped before capture", "capture"};
			FulfillWaiters(raw_waiters_, err_frame);
			FulfillWaiters(display_waiters_, err_frame);
			FulfillWaiters(auto_waiters_, err_frame);
		}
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
