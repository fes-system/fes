// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"
#include "linux/appcore_host.hpp"
#include "native/ata_disk.hpp"
#include "native/media_data.hpp"

#include <array>
#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <future>
#include <map>
#include <memory>
#include <mutex>
#include <thread>
#include <vector>

namespace mister {

struct CpuHdmiMapping {
	const volatile std::uint32_t* capture_slots[3] = {nullptr, nullptr, nullptr};
	const volatile std::uint32_t* capture_trailers[3] = {nullptr, nullptr, nullptr};
	std::uint32_t* scanout_slots[2] = {nullptr, nullptr};
	// The part of the core's window that a direct frame (FVD1) may lie in.
	const volatile std::uint32_t* direct_frames = nullptr;
};

// The session chooses a layout from its admitted DS loader contract.
enum class CpuHdmiNdsLayout { none, stacked, side_by_side };

// How the CPU turns the captured picture, as a MiSTer core's screen_rotate
// asks (the shell's ASPECT register).
enum class CpuHdmiRotation : std::uint8_t {
	none = 0,
	clockwise = 1,
	anticlockwise = 2,
	upside_down = 3,
};

// The width of the shown picture on 720 lines, and its rotation. A core that
// does not say keeps 4:3 as it is.
struct CpuHdmiPicture {
	unsigned width = 960u;
	CpuHdmiRotation rotation = CpuHdmiRotation::none;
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
	virtual Error SetScanoutCrop(bool crop_960)
	{
		(void)crop_960;
		return {ErrorCode::unsupported_interface, "CPU HDMI scanout crop unsupported", "menu"};
	}
	virtual Error DuplicateCaptureWindow(int* fd, std::uint64_t* offset_bytes, std::uint64_t* view_bytes)
	{
		(void)fd;
		(void)offset_bytes;
		(void)view_bytes;
		return {ErrorCode::unsupported_interface, "CPU HDMI capture window unsupported", "capture"};
	}
	virtual CpuHdmiPicture Picture() { return {}; }
	virtual std::uint32_t RefreshHz() const { return 60u; }
};

std::unique_ptr<CpuHdmiBackend> CreateLinuxCpuHdmiBackend(Hardware& hardware, bool require_capture = true);

// Optional CPU-side premultiplied ARGB8888 UI overlay snapshot (1280x720).
struct CpuHdmiOverlayView {
	const std::uint32_t* pixels = nullptr;
	unsigned stride_words = 1280u;
	bool left_pillarbox_nonempty = false;
	bool right_pillarbox_nonempty = false;
	bool center_nonempty = false;
	std::array<std::uint8_t, 720> row_center_nonempty{};
};

// Capture frame encodings emitted into DE25 native capture DDR slots.
enum class CpuHdmiCaptureFormat : std::uint8_t {
	bgrx8888 = 0, // FVC1: 32-bit BGRX pixels, 800-word row stride
	rgb565 = 1,   // FV56: 16-bit packed RGB565 pixels, 400-word (1600-byte) row stride
	index8 = 2,   // FVI1: 8-bit VGA DAC indices, 200-word (800-byte) stride + 1 KiB LUT
	bgr888 = 3,  // FV24: packed BGR triples, 600-word (2400-byte) row stride
	direct = 4,  // FVD1: 1280x720 BGRX, read where the core keeps it; the scaler never sees it
};

// L1-line-buffered nearest/bilinear scaler from FVC1/FV56/FVI1/FV24 capture
// slots (up to 800x600) into a centered picture on all 720 lines of a 1280x720
// BGRA8888 slot with opaque alpha (0xFF), opaque-black sides, optional CRT
// effects, and optional single-pass premultiplied-alpha UI overlay compositing.
//
// The picture is 960 wide unless SetPictureWidth says otherwise. Rows are
// produced one canvas at a time: the centre 960 columns, which cropped scanout
// can pack, for a picture that fits them, else all 1280. A picture narrower
// than its canvas has black beside it in the canvas.
class CpuHdmiScaler {
public:
	static constexpr unsigned kMaxSourceWidth = 800;
	static constexpr unsigned kMaxSourceHeight = 600;
	// A turned picture is as high as the capture is wide.
	static constexpr unsigned kMaxScaledHeight = kMaxSourceWidth;
	static constexpr unsigned kCaptureStrideWords = 800;
	static constexpr unsigned kCaptureRgb565StrideWords = 400;
	static constexpr unsigned kCaptureBgr888StrideWords = 600;
	static constexpr unsigned kCaptureIndex8StrideWords = 200;
	static constexpr std::size_t kCapturePaletteByteOffset = 0x1FF800u;
	static constexpr std::size_t kCapturePaletteWordOffset = kCapturePaletteByteOffset / 4u;
	static constexpr unsigned kOutWidth = 1280;
	static constexpr unsigned kOutHeight = 720;
	static constexpr unsigned kOutStrideWords = 1280;
	static constexpr unsigned kOverlayWidth = kOutWidth;
	static constexpr unsigned kOverlayHeight = kOutHeight;
	static constexpr unsigned kOverlayStrideWords = kOutStrideWords;
	static constexpr unsigned kOverlaySlotCount = 2;
	static constexpr std::size_t kOverlaySlotBytes = 4u * 1024u * 1024u;
	static constexpr std::size_t kOverlayViewBytes = kOverlaySlotCount * kOverlaySlotBytes;
	static constexpr unsigned kPictureLeft = 160;
	static constexpr unsigned kPictureWidth = 960;
	static constexpr unsigned kPictureHeight = 720;
	// The row kernels work in blocks of 32 and 48 pixels, so a row buffer
	// holds the full output rounded up to whole 48-pixel blocks.
	static constexpr unsigned kMaxRowWidth = 1296;
	static constexpr unsigned kMaxBloomWidth = kMaxRowWidth / 4;
	static constexpr unsigned kBloomRingRows = 9;
	static constexpr unsigned kBloomRadiusY = 4;
	static constexpr unsigned kMaskedRingRows = kBloomRadiusY + 1;
	static constexpr std::uint32_t kOpaqueAlphaMask = 0xFF000000u;

	CpuHdmiScaler();

	// The width on 720 lines of a picture shaped as a MiSTer core's VIDEO_ARX
	// and VIDEO_ARY ask: a ratio, or a size in pixels when bit 12 of either is
	// set, or the full screen when either is 0. All 720 lines are always used,
	// so a shape wider than 16:9 is shown at 16:9.
	static unsigned PictureWidthForShape(unsigned arx, unsigned ary);
	void SetPictureWidth(unsigned width);
	unsigned PictureWidth() const { return picture_width_; }
	// Whether the picture fits the 960 columns that cropped scanout packs.
	bool FitsCrop() const { return picture_width_ <= kPictureWidth; }

	static void AnalyzeOverlay(const std::uint32_t* src, unsigned src_stride_words,
		CpuHdmiOverlayView* out);
	static void CompositeOverlayOverBlack(const CpuHdmiOverlayView* overlay,
		std::uint32_t* dst, unsigned dst_stride_words,
		unsigned oy_begin, unsigned oy_end);
	static void FillCroppedBlack(std::uint32_t* dst);
	// Copies a picture that already has the output's size, with the overlay over it.
	void CopyFullFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
		std::uint32_t* dst, const CpuHdmiOverlayView* overlay);

	// Turns a whole captured frame into `out`, bgrx8888 with no gap between its
	// rows. A quarter turn swaps the width and the height. Not for none.
	void RotateFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, unsigned src_h, CpuHdmiCaptureFormat format,
		const std::uint32_t* palette, CpuHdmiRotation rotation, std::vector<std::uint32_t>* out);

	void ClearPillarboxes(std::uint32_t* dst, unsigned dst_stride_words) const;
	void InvalidateFrameCache();
	void ScaleFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode,
		std::uint32_t* dst, unsigned dst_stride_words);
	void ScaleFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
		std::uint32_t* dst, unsigned dst_stride_words);
	void ScaleFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
		std::uint32_t* dst, unsigned dst_stride_words,
		const CpuHdmiOverlayView* overlay);
	void ScaleFrame(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
		std::uint32_t* dst, unsigned dst_stride_words,
		const CpuHdmiOverlayView* overlay,
		CpuHdmiCaptureFormat format, const std::uint32_t* palette = nullptr);
	void ScaleBand(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode,
		std::uint32_t* dst, unsigned dst_stride_words,
		unsigned oy_begin, unsigned oy_end);
	void ScaleBand(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
		std::uint32_t* dst, unsigned dst_stride_words,
		unsigned oy_begin, unsigned oy_end);
	void ScaleBandEx(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
		std::uint32_t* dst, unsigned dst_stride_words,
		unsigned oy_begin, unsigned oy_end,
		bool write_pillarboxes, std::uint32_t frame_token,
		const CpuHdmiOverlayView* overlay = nullptr,
		CpuHdmiCaptureFormat format = CpuHdmiCaptureFormat::bgrx8888,
		const std::uint32_t* palette = nullptr);
	static void SourceRowsForBand(unsigned src_h, CpuHdmiScaleMode mode,
		unsigned oy_begin, unsigned oy_end, unsigned* sy_begin, unsigned* sy_end);
	static void SourceRowsForBand(unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
		unsigned oy_begin, unsigned oy_end, unsigned* sy_begin, unsigned* sy_end);

private:
	unsigned CanvasWidth() const { return FitsCrop() ? kPictureWidth : kOutWidth; }
	unsigned PictureMargin() const { return (CanvasWidth() - picture_width_) / 2u; }
	void EnsureLuts(unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt);
	// The row as bgrx8888: src_row_, or the capture itself when it is that.
	const volatile std::uint32_t* DecodeRow(const volatile std::uint32_t* row, unsigned src_w,
		CpuHdmiCaptureFormat format, const std::uint32_t* palette);
	void ScaleHorizRow(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned sy, unsigned src_w, std::uint32_t* dst_h_row,
		CpuHdmiScaleMode mode, CpuHdmiCaptureFormat format,
		const std::uint32_t* palette);
	const std::uint32_t* EnsureHorizRow(const volatile std::uint32_t* src,
		unsigned src_stride_words, unsigned src_w, CpuHdmiScaleMode mode,
		unsigned sy, unsigned h_slot_sy[2], CpuHdmiCaptureFormat format,
		const std::uint32_t* palette);

	alignas(64) std::uint32_t compact_row_[kCaptureBgr888StrideWords]{};
	alignas(64) std::uint32_t src_row_[kMaxSourceWidth];
	alignas(64) std::uint32_t h_row_[2][kMaxRowWidth];
	alignas(64) std::uint32_t masked_ring_[kMaskedRingRows][kMaxRowWidth];
	alignas(64) std::uint32_t bloom_bright_padded_[4 + kMaxBloomWidth + 4];
	alignas(64) std::uint32_t bloom_h_ring_[kBloomRingRows][kMaxBloomWidth];
	alignas(64) std::uint32_t out_row_scratch_[kMaxRowWidth]{};

	unsigned picture_width_ = kPictureWidth;
	unsigned cached_w_ = 0;
	unsigned cached_h_ = 0;
	CpuHdmiScaleMode cached_mode_ = CpuHdmiScaleMode::bilinear;
	unsigned cached_crt_h_ = 0;
	CpuHdmiCrtMode cached_crt_ = CpuHdmiCrtMode::none;
	bool crt_luts_valid_ = false;

	// Contiguous-stripe frame cache state (only active when frame_token != 0).
	std::uint32_t cached_frame_token_ = 0;
	const volatile std::uint32_t* cached_src_ = nullptr;
	unsigned cached_src_stride_ = 0;
	unsigned cached_frame_w_ = 0;
	unsigned cached_frame_h_ = 0;
	CpuHdmiScaleMode cached_frame_mode_ = CpuHdmiScaleMode::bilinear;
	CpuHdmiCrtMode cached_frame_crt_ = CpuHdmiCrtMode::none;
	CpuHdmiCaptureFormat cached_frame_format_ = CpuHdmiCaptureFormat::bgrx8888;
	const std::uint32_t* cached_frame_palette_ = nullptr;
	unsigned cached_next_oy_ = 0;
	unsigned cached_h_slot_sy_[2] = {~0u, ~0u};
	unsigned cached_next_r_ = 0;
	unsigned cached_last_bloom_sy_ = ~0u;
	unsigned cached_last_bloom_ring_ = 0;

	std::array<std::uint16_t, kOutWidth> x_idx0_{};
	std::array<std::uint16_t, kOutWidth> x_idx1_{};
	std::array<std::uint16_t, kOutWidth> x_w_{};
	alignas(64) std::uint8_t x_w8_[kOutWidth * 4]{};
	alignas(64) std::uint8_t x_invw8_[kOutWidth * 4]{};
	std::array<std::uint16_t, kPictureHeight> y_idx0_{};
	std::array<std::uint16_t, kPictureHeight> y_idx1_{};
	std::array<std::uint16_t, kPictureHeight> y_w_{};
	alignas(64) std::uint8_t scan_gain_[kPictureHeight]{};
};

// Persistent sibling-core band helper used to parallelize scaling across dual
// Cortex-A76 cores on DE25-Nano (and testable on host/TSan).
class CpuHdmiBandHelper {
public:
	CpuHdmiBandHelper() = default;
	~CpuHdmiBandHelper();

	CpuHdmiBandHelper(const CpuHdmiBandHelper&) = delete;
	CpuHdmiBandHelper& operator=(const CpuHdmiBandHelper&) = delete;

	bool Start(int cpu, bool realtime);
	void Stop();
	bool Active() const { return active_; }
	void InvalidateFrameCache() { scaler_.InvalidateFrameCache(); }
	// Only between jobs, as InvalidateFrameCache.
	void SetPictureWidth(unsigned width) { scaler_.SetPictureWidth(width); }

	void Dispatch(const volatile std::uint32_t* src, unsigned src_stride_words,
		unsigned src_w, unsigned src_h, CpuHdmiScaleMode mode, CpuHdmiCrtMode crt,
		std::uint32_t* dst, unsigned dst_stride_words,
		unsigned oy_begin, unsigned oy_end,
		bool write_pillarboxes, std::uint32_t frame_token,
		const CpuHdmiOverlayView* overlay = nullptr,
		CpuHdmiCaptureFormat format = CpuHdmiCaptureFormat::bgrx8888,
		const std::uint32_t* palette = nullptr);
	void Wait();

private:
	struct Job {
		const volatile std::uint32_t* src = nullptr;
		unsigned src_stride_words = 0;
		unsigned src_w = 0;
		unsigned src_h = 0;
		CpuHdmiScaleMode mode = CpuHdmiScaleMode::bilinear;
		CpuHdmiCrtMode crt = CpuHdmiCrtMode::none;
		std::uint32_t* dst = nullptr;
		unsigned dst_stride_words = 0;
		unsigned oy_begin = 0;
		unsigned oy_end = 0;
		bool write_pillarboxes = true;
		std::uint32_t frame_token = 0;
		const CpuHdmiOverlayView* overlay = nullptr;
		CpuHdmiCaptureFormat format = CpuHdmiCaptureFormat::bgrx8888;
		const std::uint32_t* palette = nullptr;
	};

	void ThreadMain(int cpu, bool realtime);

	CpuHdmiScaler scaler_;
	std::thread thread_;
	std::mutex mutex_;
	std::condition_variable cv_work_;
	std::condition_variable cv_done_;
	std::atomic<std::uint64_t> job_seq_{0};
	std::atomic<std::uint64_t> done_seq_{0};
	std::atomic<bool> stop_flag_{false};
	std::atomic<bool> worker_sleeping_{false};
	std::atomic<bool> waiter_sleeping_{false};
	std::uint64_t dispatched_seq_ = 0;
	bool active_ = false;
	bool has_job_ = false;
	bool job_done_ = true;
	Job job_;
};

struct LinuxCpuSlotEntry {
	int cpu = -1;
	bool is_cortex_a76 = false;
	bool is_cortex_a55 = false;
};

struct ResolvedLinuxCpuSlots {
	int perf1_cpu = -1;
	int perf0_cpu = -1;
	int eff0_cpu = -1;
};

struct CpuHdmiSlotPolicy {
	bool enabled = true;
	int primary_cpu = -1;
	bool allow_helper = true;
	int helper_cpu = -1;
};

ResolvedLinuxCpuSlots MapLinuxAppCoreSlots(const std::vector<LinuxCpuSlotEntry>& available);
ResolvedLinuxCpuSlots DetectLinuxAppCoreSlots();
CpuHdmiSlotPolicy ResolveLinuxCpuHdmiSlotPolicy(
	const CoreDescriptor& descriptor, const ResolvedLinuxCpuSlots& hw_slots);
CpuHdmiSlotPolicy ResolveLinuxCpuHdmiSlotPolicy(const CoreDescriptor& descriptor);

// Manages non-HDMI DE25 App Core slot worker threads (eff0, perf0, perf1)
// running exclusive or cooperative pipeline loops for built-in routines.
// Returns true iff the descriptor targets de25_nano format 6 and assigns at
// least one active CPU slot to a custom: app-core routine.
bool HasCustomAppCoreRoutines(const CoreDescriptor& descriptor);

class LinuxAppCoreSlotSession {
public:
	static constexpr std::uint32_t kChordReturn = 1u << 0;
	static constexpr std::uint32_t kChordOverlay = 1u << 1;

	struct PreparedMediaUnit {
		enum class Kind : std::uint8_t { fd, memory_ro, durable_record, ata_delta };

		std::uint32_t unit = 0;
		Kind kind = Kind::fd;
		int fd = -1;
		std::uint64_t size = 0;
		std::uint64_t max_bytes = 0;
		bool writable = false;
		bool dirty = false;
		std::vector<unsigned char> base_bytes;
		std::vector<unsigned char> buffer;
		std::unique_ptr<native::MediaDataFile> durable_file;
		native::MediaDiskRecord durable_record;
		native::MediaDataLayout durable_layout = native::MediaDataLayout::atari_st;
		std::unique_ptr<native::AtaBaseImage> ata_base;
		std::unique_ptr<native::AtaDeltaFile> ata_delta_file;
		native::AtaDiskDelta ata_delta;
		native::MediaDataIdentity ata_identity;
		std::map<std::uint32_t, std::vector<unsigned char>> ata_dirty_chunks;

		PreparedMediaUnit() = default;
		~PreparedMediaUnit();
		PreparedMediaUnit(const PreparedMediaUnit&) = delete;
		PreparedMediaUnit& operator=(const PreparedMediaUnit&) = delete;
		PreparedMediaUnit(PreparedMediaUnit&& other) noexcept;
		PreparedMediaUnit& operator=(PreparedMediaUnit&& other) noexcept;
	};

	static Error PrepareReadOnlyMediaUnit(std::uint32_t unit, const std::string& path,
		std::uint64_t expected_size, const std::string& expected_sha256,
		PreparedMediaUnit* out);
	static Error PrepareLibraryMediaUnit(const CoreDescriptor& descriptor,
		std::uint32_t unit, const std::string& path, std::uint32_t size,
		const std::string& data_root, const MediaDataBinding& binding,
		PreparedMediaUnit* out);
	static Error PrepareAtaMediaUnit(const std::string& core_id,
		const std::string& game_id, std::uint32_t unit, const AtaDiskImage& disk,
		PreparedMediaUnit* out);
	static Error RefreshPreparedMediaUnit(PreparedMediaUnit* prepared);

	struct InputSnapshot {
		std::uint64_t seq = 0;
		bool armed = true;
		std::uint32_t chord_flags = 0;
		std::uint32_t pad_count = 0;
		std::array<std::uint32_t, 4> pad_buttons{};
		std::array<std::array<std::int16_t, 6>, 4> pad_axes{};
		std::array<std::uint8_t, 8> kbd_hid{};
	};

	struct SlotTelemetry {
		std::string slot_name;
		std::string mode;
		int cpu = -1;
		bool running = false;
		std::uint64_t steps = 0;
		std::uint64_t idle_waits = 0;
	};

	LinuxAppCoreSlotSession() = default;
	~LinuxAppCoreSlotSession();

	LinuxAppCoreSlotSession(const LinuxAppCoreSlotSession&) = delete;
	LinuxAppCoreSlotSession& operator=(const LinuxAppCoreSlotSession&) = delete;

	void Start(const CoreDescriptor& descriptor);
	void Start(const CoreDescriptor& descriptor, const ResolvedLinuxCpuSlots& hw_slots);
	void Start(const CoreDescriptor& descriptor, const std::vector<std::uint8_t>& appcore_elf);
	void Start(const CoreDescriptor& descriptor, const ResolvedLinuxCpuSlots& hw_slots,
		const std::vector<std::uint8_t>& appcore_elf,
		std::unique_ptr<CpuHdmiBackend> presenter_backend = nullptr);
	void Start(const CoreDescriptor& descriptor, const ResolvedLinuxCpuSlots& hw_slots,
		const std::vector<std::uint8_t>& appcore_elf,
		std::unique_ptr<CpuHdmiBackend> presenter_backend,
		std::vector<PreparedMediaUnit> initial_media,
		int pregranted_coherent_fd = -1);
	void Stop();

	// Phase 3 custom perf1 presenter surface (unspoofable host-only scanout).
	bool HasCustomPresenter() const { return has_custom_presenter_.load(std::memory_order_acquire); }
	Error DupOverlayFd(int* fd) const;
	Error OverlayBackSlot(std::uint8_t* slot) const;
	Error PublishOverlaySlot(std::uint8_t slot, MenuDisplayInfo* info);
	void SetOverlayVisible(bool visible);
	Error QueueFrameCapture(FrameCaptureSource source, std::future<CapturedFrame>* result);
	bool MapNdsTouchPixel(int x, int y, unsigned* pixel_x, unsigned* pixel_y) const;
	linux_os::AppCoreHostProcess* StartCustomPresenterForTest(
		std::unique_ptr<CpuHdmiBackend> presenter_backend,
		linux_os::AppCoreHostTestCase test_case,
		std::vector<PreparedMediaUnit> initial_media = {});
	bool InitMediaArenaForTest(std::size_t bytes);
	std::uint8_t* SharedArenaForTest() const { return shared_parent_map_; }

	Error BindMediaUnit(std::uint32_t unit, const std::string& path, bool writable, std::uint64_t max_bytes = 0);
	Error InstallPreparedMediaUnit(PreparedMediaUnit&& unit);
	Error FlushMediaUnit(std::uint32_t unit);
	Error FlushMediaUnits();
	void ReportDurableMedia(std::vector<MediaUnitCapability>* units) const;
	void CloseAllMediaUnits();
	void UnbindMediaUnit(std::uint32_t unit);
	int ServiceMediaRingOnce();

	void PushUsbKeyboard(const std::array<std::uint8_t, 8>& report);
	void PushUsbGamepad(std::uint32_t pad_index, std::uint32_t buttons,
		const std::array<std::int16_t, 6>* axes = nullptr);
	void ArmInputChords(bool armed);
	void NotifyWork();

	InputSnapshot ReadInputSnapshot() const;
	std::vector<SlotTelemetry> Telemetry() const;

private:
	struct PendingEvent {
		enum class Kind : std::uint8_t { keyboard, gamepad, arm };
		Kind kind = Kind::arm;
		std::uint32_t pad_index = 0;
		std::uint32_t buttons = 0;
		bool has_axes = false;
		std::array<std::int16_t, 6> axes{};
		std::array<std::uint8_t, 8> report{};
	};

	struct SlotWorker {
		std::string name;
		std::string mode;
		std::vector<std::string> routines;
		std::uint32_t max_step_us = 0;
		int cpu = -1;
		std::atomic<bool> running{false};
		std::atomic<std::uint64_t> steps{0};
		std::atomic<std::uint64_t> idle_waits{0};
		std::thread thread;
	};

	void RunSlot(SlotWorker* slot);
	bool StepRoutine(const std::string& routine);
	bool StepUsbInput();
	void PublishInputSnapshotLocked();
	void RunMediaLoop();
	Error FlushUnitLocked(PreparedMediaUnit& unit);
	void CloseAllMediaUnitsLocked();
	void RunPresenterLoop();
	void UpdatePresenterViewportLocked();
	void CleanupPresenterAndJITLocked();
	void FulfillPresenterFrameCapture(FrameCaptureSource source, CapturedFrame* out);

	mutable std::mutex mu_;
	std::condition_variable cv_;
	bool stop_requested_ = false;
	bool has_usb_input_ = false;
	std::uint64_t work_epoch_ = 0;
	std::vector<PendingEvent> pending_events_;
	InputSnapshot snapshot_;
	std::vector<std::unique_ptr<SlotWorker>> slots_;
	std::vector<std::unique_ptr<linux_os::AppCoreHostProcess>> custom_hosts_;

	// Phase 3 session-wide inter-slot shared arena memfd (shared across all custom workers).
	int shared_memfd_ = -1;
	std::uint8_t* shared_parent_map_ = nullptr;
	std::size_t shared_bytes_ = 0;

	// Production MediaRing service thread & bound host media units.
	mutable std::mutex media_mu_;
	std::condition_variable media_cv_;
	std::atomic<bool> media_stop_{false};
	std::thread media_thread_;
	std::map<std::uint32_t, PreparedMediaUnit> media_units_;

	// Phase 3 session-wide dual-alias JIT backing memfd (zeroed on Stop).
	int jit_memfd_ = -1;
	std::uint8_t* jit_parent_map_ = nullptr;
	std::size_t jit_bytes_ = 0;

	// Phase 4 Tier B bounded coherent arena grant FD from /dev/fes-de25-coherent.
	int coherent_fd_ = -1;
	std::uint64_t coherent_bytes_ = 0;

	// Phase 3 custom perf1 presenter state (host owns hardware scanout exclusively).
	std::atomic<bool> has_custom_presenter_{false};
	mutable std::mutex presenter_mu_;
	std::unique_ptr<CpuHdmiBackend> presenter_backend_;
	CpuHdmiMapping presenter_mapping_;
	linux_os::AppCoreHostProcess* presenter_host_ = nullptr;
	int presenter_slots_fd_ = -1;
	std::uint8_t* presenter_slots_map_ = nullptr;
	int presenter_overlay_fd_ = -1;
	std::uint8_t* presenter_overlay_map_ = nullptr;
	std::unique_ptr<std::uint32_t[]> presenter_overlay_bufs_[3];
	CpuHdmiOverlayView presenter_overlay_views_[3];
	int presenter_front_ov_idx_ = -1;
	bool presenter_overlay_visible_ = false;
	std::uint8_t presenter_ov_front_slot_ = 0;
	std::uint8_t presenter_hw_front_slot_ = 0;
	std::uint8_t presenter_last_raw_slot_ = 0;
	bool presenter_has_raw_ = false;
	bool presenter_last_cropped_ = false;
	bool presenter_crop_allowed_ = true;
	std::uint32_t presenter_disp_seq_ = 0;
	std::thread presenter_thread_;
	std::atomic<bool> presenter_stop_{false};
	std::unique_ptr<CpuHdmiScaler, void (*)(CpuHdmiScaler*)> presenter_scaler_{nullptr, [](CpuHdmiScaler*){}};
};

class CpuHdmiWorker {
public:
	CpuHdmiWorker() = default;
	~CpuHdmiWorker();

	CpuHdmiWorker(const CpuHdmiWorker&) = delete;
	CpuHdmiWorker& operator=(const CpuHdmiWorker&) = delete;

	Error Start(const CpuHdmiRequest& request, std::unique_ptr<CpuHdmiBackend> backend,
		CpuHdmiStatus* result, bool initial_overlay_visible = false,
		CpuHdmiNdsLayout nds_layout = CpuHdmiNdsLayout::none,
		const CpuHdmiSlotPolicy* slot_policy = nullptr);
	CpuHdmiStatus Status() const;
	CpuHdmiStatus Stop();
	bool Running() const;
	// Where the picture is on the 1280x720 screen.
	MenuRect Picture() const;
	Error QueuePresentedFrame(std::future<DreamcastFrame>* result);
	Error QueueFrameCapture(FrameCaptureSource source, std::future<CapturedFrame>* result);
	Error DupOverlayFd(int* fd) const;
	Error OverlayBackSlot(std::uint8_t* slot) const;
	Error PublishOverlaySlot(std::uint8_t slot, MenuDisplayInfo* info);
	void SetOverlayVisible(bool visible);
	// Shows a whole opaque picture as the overlay until SetOverlayVisible(false).
	// The slots a menu client draws in are left alone.
	Error ShowPicture(const CapturedFrame& picture);
	std::uint64_t OverlayFramesComposited() const;

private:
	struct OverlaySlotBuffer {
		std::unique_ptr<std::uint32_t[]> pixels;
		CpuHdmiOverlayView view;
	};

	Error InitOverlayStorageLocked(bool initial_visible);
	void TeardownOverlayStorage();
	// A buffer the presenter does not read, for the next overlay. Needs publish_mutex_.
	Error FreeOverlayBufferLocked(int* index);
	void Run(CpuHdmiRequest request, CpuHdmiMapping mapping, std::array<std::uint32_t, 3> initial,
		int helper_cpu);
	void CopyDisplayFrames(CpuHdmiMapping mapping, int presenter_cpu);
	void StopDisplayCopies();
	void BeginSlotWrite(std::uint8_t slot);
	void PublishSlot(std::uint8_t slot, bool cropped);

	mutable std::mutex mutex_;
	std::unique_ptr<CpuHdmiBackend> backend_;
	std::thread thread_;
	std::atomic<bool> stop_requested_{false};
	std::atomic<bool> running_{false};
	std::atomic<CpuHdmiNdsLayout> nds_layout_{CpuHdmiNdsLayout::none};
	std::atomic<unsigned> picture_width_{CpuHdmiScaler::kPictureWidth};
	std::uint64_t start_ns_ = 0;
	std::uint64_t end_ns_ = 0;
	CpuHdmiStatus status_;
	std::unique_ptr<std::promise<DreamcastFrame>> screenshot_;
	std::vector<std::promise<CapturedFrame>> raw_waiters_;
	std::vector<std::promise<CapturedFrame>> display_waiters_;
	std::vector<std::promise<CapturedFrame>> auto_waiters_;

	// Display captures are copied by their own ordinary thread, so the presenter
	// never spends a frame's time on them. The presenter counts every rewrite of
	// a scanout slot, and a copy whose slot was rewritten meanwhile is redone.
	struct ShownSlot {
		bool valid = false;
		bool cropped = false;
		std::uint8_t slot = 0;
		std::uint32_t writes = 0;
	};
	std::thread display_thread_;
	std::condition_variable display_wake_;
	ShownSlot shown_;
	bool display_stop_ = false;
	std::array<std::atomic<std::uint32_t>, 2> slot_writes_{};
	// Display captures queued or being copied.
	std::atomic<unsigned> display_wanted_{0};

	mutable std::mutex publish_mutex_;
	mutable std::mutex overlay_mutex_;
	std::atomic<std::uint64_t> overlay_seq_{0};
	int overlay_memfd_ = -1;
	std::uint8_t* overlay_map_ = nullptr;
	OverlaySlotBuffer overlay_buffers_[3];
	bool overlay_visible_ = false;
	bool has_published_overlay_ = false;
	std::uint8_t overlay_front_slot_ = 0;
	std::uint32_t overlay_displayed_seq_ = 0;
	int render_idx_ = -1;
	int pending_idx_ = -1;
	std::uint64_t overlay_frames_composited_ = 0;
};

} // namespace mister
