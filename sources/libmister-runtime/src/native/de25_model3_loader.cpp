// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/de25_model3_loader.hpp"
#include "native/linux/mmio.hpp"

#include <fcntl.h>
#include <sys/stat.h>
#include <unistd.h>

#include <algorithm>
#include <cerrno>
#include <cstring>
#include <thread>
#include <chrono>

namespace mister { namespace native {
namespace {

using namespace generated;

constexpr char kStreamMagic[8] = {'F', 'E', 'S', 'M', '3', 'R', '1', '\0'};
constexpr std::size_t kHeaderRegionsOffset = 64;
constexpr std::size_t kRegionDescBytes = 16;
constexpr std::size_t kChunkBytes = 65536;
constexpr std::uint32_t kClearDoneMask = 0xFFFFFFFFu;
constexpr auto kPollSleep = std::chrono::milliseconds(1);

std::uint32_t ReadLE32(const std::uint8_t* p)
{
	return static_cast<std::uint32_t>(p[0]) |
		(static_cast<std::uint32_t>(p[1]) << 8) |
		(static_cast<std::uint32_t>(p[2]) << 16) |
		(static_cast<std::uint32_t>(p[3]) << 24);
}

void WriteLE32(std::uint8_t* p, std::uint32_t v)
{
	p[0] = static_cast<std::uint8_t>(v & 0xFFu);
	p[1] = static_cast<std::uint8_t>((v >> 8) & 0xFFu);
	p[2] = static_cast<std::uint8_t>((v >> 16) & 0xFFu);
	p[3] = static_cast<std::uint8_t>((v >> 24) & 0xFFu);
}

std::uint8_t StickToAdc(std::int8_t v)
{
	const int val = 128 + static_cast<int>(v);
	if (val < 0) return 0;
	if (val > 255) return 255;
	return static_cast<std::uint8_t>(val);
}

struct Range {
	std::uint64_t start;
	std::uint64_t end;
};

bool RangesOverlap(const Range& a, const Range& b)
{
	return a.start < b.end && b.start < a.end;
}

Error EnsureDirectories(const std::string& path)
{
	if (path.empty()) return {};
	std::string cur;
	cur.reserve(path.size());
	for (std::size_t i = 0; i < path.size(); ++i) {
		const char c = path[i];
		cur.push_back(c);
		if (c == '/' && cur.size() > 1) {
			if (mkdir(cur.c_str(), 0700) != 0 && errno != EEXIST)
				return {ErrorCode::save_failed, "failed to create Model 3 save directory: " + cur, "save"};
		}
	}
	if (mkdir(cur.c_str(), 0700) != 0 && errno != EEXIST)
		return {ErrorCode::save_failed, "failed to create Model 3 save directory: " + cur, "save"};
	return {};
}

Error WriteFileAtomic(const std::string& path, const void* data, std::size_t size)
{
	const std::string tmp = path + ".tmp";
	const int fd = open(tmp.c_str(), O_WRONLY | O_CREAT | O_TRUNC | O_CLOEXEC, 0600);
	if (fd < 0) return {ErrorCode::save_failed, "failed to open temp save file: " + path, "save"};
	const std::uint8_t* ptr = static_cast<const std::uint8_t*>(data);
	std::size_t off = 0;
	while (off < size) {
		const ssize_t n = write(fd, ptr + off, size - off);
		if (n < 0 && errno == EINTR) continue;
		if (n <= 0) {
			close(fd);
			unlink(tmp.c_str());
			return {ErrorCode::save_failed, "failed to write temp save file: " + path, "save"};
		}
		off += static_cast<std::size_t>(n);
	}
	if (fsync(fd) != 0) {
		close(fd);
		unlink(tmp.c_str());
		return {ErrorCode::save_failed, "failed to sync temp save file: " + path, "save"};
	}
	if (close(fd) != 0) {
		unlink(tmp.c_str());
		return {ErrorCode::save_failed, "failed to close temp save file: " + path, "save"};
	}
	if (rename(tmp.c_str(), path.c_str()) != 0) {
		unlink(tmp.c_str());
		return {ErrorCode::save_failed, "failed to replace save file: " + path, "save"};
	}
	return {};
}

Error ReadFileExact(const std::string& path, void* out, std::size_t expected_size, bool* exists)
{
	*exists = false;
	const int fd = open(path.c_str(), O_RDONLY | O_CLOEXEC);
	if (fd < 0) {
		if (errno == ENOENT) return {};
		return {ErrorCode::save_failed, "failed to open save file: " + path, "save"};
	}
	struct stat st{};
	if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) ||
		static_cast<std::uint64_t>(st.st_size) != expected_size) {
		close(fd);
		return {ErrorCode::save_failed, "save file has unexpected size: " + path, "save"};
	}
	std::uint8_t* ptr = static_cast<std::uint8_t*>(out);
	std::size_t off = 0;
	while (off < expected_size) {
		const ssize_t n = read(fd, ptr + off, expected_size - off);
		if (n < 0 && errno == EINTR) continue;
		if (n <= 0) {
			close(fd);
			return {ErrorCode::save_failed, "incomplete read of save file: " + path, "save"};
		}
		off += static_cast<std::size_t>(n);
	}
	close(fd);
	*exists = true;
	return {};
}

} // namespace

De25Model3Image::~De25Model3Image()
{
	Close();
}

void De25Model3Image::Close()
{
	if (fd_ >= 0) {
		close(fd_);
		fd_ = -1;
	}
	path_.clear();
	file_size_ = 0;
	header_ = {};
}

Error De25Model3Image::ParseHeader(const std::uint8_t* bytes, std::size_t size, Model3Header* out)
{
	if (!bytes || !out || size < FesDe25Model3LoaderStreamHeaderBytes)
		return {ErrorCode::invalid_request, "model3 header is truncated", "admission"};
	if (std::memcmp(bytes, kStreamMagic, sizeof(kStreamMagic)) != 0)
		return {ErrorCode::invalid_request, "model3 header has invalid magic", "admission"};
	Model3Header h;
	h.version = ReadLE32(bytes + 8);
	h.input_mode = ReadLE32(bytes + 12);
	h.init_sys_p1 = ReadLE32(bytes + 16);
	h.init_sys_b1 = ReadLE32(bytes + 20);
	h.init_adc_lo = ReadLE32(bytes + 24);
	h.init_adc_hi = ReadLE32(bytes + 28);
	const std::uint32_t count = ReadLE32(bytes + 32);
	h.stepping = ReadLE32(bytes + 36);
	h.encryption_key = ReadLE32(bytes + 40);
	if (h.version != FesDe25Model3LoaderStreamVersion)
		return {ErrorCode::invalid_request, "unsupported model3 stream version", "admission"};
	if (h.input_mode != FesDe25Model3LoaderInputModeVf3 &&
		h.input_mode != FesDe25Model3LoaderInputModeBass &&
		h.input_mode != FesDe25Model3LoaderInputModeBassUpright &&
		h.input_mode != FesDe25Model3LoaderInputModeSoccer &&
		h.input_mode != FesDe25Model3LoaderInputModeVehicleShift4 &&
		h.input_mode != FesDe25Model3LoaderInputModeVehicleShiftUpDown &&
		h.input_mode != FesDe25Model3LoaderInputModeAnalogGun &&
		h.input_mode != FesDe25Model3LoaderInputModeAnalogGunStd &&
		h.input_mode != FesDe25Model3LoaderInputModeHarley &&
		h.input_mode != FesDe25Model3LoaderInputModeTwinStick &&
		h.input_mode != FesDe25Model3LoaderInputModeSki &&
		h.input_mode != FesDe25Model3LoaderInputModeMagTruck &&
		h.input_mode != FesDe25Model3LoaderInputModeAnalogJoystick)
		return {ErrorCode::invalid_request, "unsupported model3 input mode", "admission"};
	if (h.stepping != FesDe25Model3LoaderStepping10 &&
		h.stepping != FesDe25Model3LoaderStepping15 &&
		h.stepping != FesDe25Model3LoaderStepping20 &&
		h.stepping != FesDe25Model3LoaderStepping21)
		return {ErrorCode::invalid_request, "unsupported model3 stepping", "admission"};
	if (count == 0 || count > FesDe25Model3LoaderStreamMaxRegions)
		return {ErrorCode::invalid_request, "model3 region count out of range", "admission"};
	for (std::size_t i = 44; i < kHeaderRegionsOffset; ++i) {
		if (bytes[i] != 0)
			return {ErrorCode::invalid_request, "model3 header has non-zero padding", "admission"};
	}
	const std::size_t used_end = kHeaderRegionsOffset + static_cast<std::size_t>(count) * kRegionDescBytes;
	for (std::size_t i = used_end; i < FesDe25Model3LoaderStreamHeaderBytes; ++i) {
		if (bytes[i] != 0)
			return {ErrorCode::invalid_request, "model3 header has non-zero reserved bytes", "admission"};
	}
	std::vector<Range> occupied;
	occupied.reserve(count * 2);
	h.regions.reserve(count);
	for (std::uint32_t i = 0; i < count; ++i) {
		const std::uint8_t* desc = bytes + kHeaderRegionsOffset + i * kRegionDescBytes;
		Model3Region r;
		r.bank_b_offset = ReadLE32(desc + 0);
		r.byte_len = ReadLE32(desc + 4);
		r.mirror_offset = ReadLE32(desc + 8);
		r.flags = ReadLE32(desc + 12);
		if (r.flags != 0)
			return {ErrorCode::invalid_request, "model3 region flags must be zero", "admission"};
		if (r.byte_len == 0 || (r.byte_len & 3u) != 0)
			return {ErrorCode::invalid_request, "model3 region length must be positive and 4-byte aligned", "admission"};
		auto check_range = [&](std::uint32_t base) -> Error {
			if ((base & 3u) != 0)
				return {ErrorCode::invalid_request, "model3 Bank B offset is not 4-byte aligned", "admission"};
			const std::uint64_t end = static_cast<std::uint64_t>(base) + r.byte_len;
			const std::uint64_t hi_base = FesDe25Model3LoaderBankBVromHiOffset;
			const std::uint64_t hi_end = hi_base + FesDe25Model3LoaderBankBVromHiBytes;
			const std::uint64_t dsb2_base = FesDe25Model3LoaderBankBDsb2MpegOffset;
			const std::uint64_t dsb2_end = dsb2_base + FesDe25Model3LoaderBankBDsb2MpegBytes;
			const bool in_low = end <= FesDe25Model3LoaderBankBBytes;
			const bool in_hi = base >= hi_base && end <= hi_end;
			const bool in_dsb2 = base >= dsb2_base && end <= dsb2_end;
			if (!in_low && !in_hi && !in_dsb2)
				return {ErrorCode::invalid_request, "model3 region exceeds Bank B, upper VROM, or DSB2 MPEG window", "admission"};
			const Range cand{base, end};
			for (const auto& prev : occupied) {
				if (RangesOverlap(prev, cand))
					return {ErrorCode::invalid_request, "model3 Bank B regions overlap", "admission"};
			}
			occupied.push_back(cand);
			return {};
		};
		Error err = check_range(r.bank_b_offset);
		if (!err.ok()) return err;
		if (r.mirror_offset != 0) {
			err = check_range(r.mirror_offset);
			if (!err.ok()) return err;
		}
		h.regions.push_back(r);
	}
	*out = std::move(h);
	return {};
}

Error De25Model3Image::Open(const std::string& path)
{
	Close();
	const int fd = open(path.c_str(), O_RDONLY | O_CLOEXEC);
	if (fd < 0)
		return {ErrorCode::invalid_request, "cannot open model3 image: " + path, "admission"};
	struct stat st{};
	if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_size < 0) {
		close(fd);
		return {ErrorCode::invalid_request, "model3 image is not a regular file", "admission"};
	}
	const std::uint64_t sz = static_cast<std::uint64_t>(st.st_size);
	if (sz < FesDe25Model3LoaderStreamHeaderBytes || sz > FesDe25Model3LoaderBankBBytes) {
		close(fd);
		return {ErrorCode::invalid_request, "model3 image size is out of bounds", "admission"};
	}
	fd_ = fd;
	path_ = path;
	file_size_ = sz;
	std::array<std::uint8_t, FesDe25Model3LoaderStreamHeaderBytes> hdr{};
	Error err = ReadExact(0, hdr.data(), hdr.size());
	if (err.ok()) err = ParseHeader(hdr.data(), hdr.size(), &header_);
	if (!err.ok()) {
		Close();
		return err;
	}
	std::uint64_t expected = FesDe25Model3LoaderStreamHeaderBytes;
	for (const auto& r : header_.regions) expected += r.byte_len;
	if (expected != file_size_) {
		Close();
		return {ErrorCode::invalid_request, "model3 image payload length does not match header", "admission"};
	}
	return {};
}

Error De25Model3Image::ReadExact(std::uint64_t file_offset, std::uint8_t* out, std::size_t length) const
{
	if (fd_ < 0 || !out)
		return {ErrorCode::invalid_request, "model3 image is not open", "admission"};
	if (file_offset > file_size_ || length > file_size_ - file_offset)
		return {ErrorCode::invalid_request, "model3 image read out of bounds", "admission"};
	std::size_t done = 0;
	while (done < length) {
		const ssize_t n = pread(fd_, out + done, length - done,
			static_cast<off_t>(file_offset + done));
		if (n < 0 && errno == EINTR) continue;
		if (n <= 0)
			return {ErrorCode::io_failed, "incomplete read from model3 image", "transport"};
		done += static_cast<std::size_t>(n);
	}
	return {};
}

Model3InputWords EncodeModel3Input(
	std::uint32_t input_mode,
	std::uint32_t base_sys_p1,
	std::uint32_t base_adc_lo,
	std::uint32_t base_adc_hi,
	std::uint16_t p1_buttons,
	std::uint16_t p2_buttons,
	std::int8_t stick_x,
	std::int8_t stick_y,
	std::uint8_t gear)
{
	Model3InputWords out;
	out.sys_p1 = base_sys_p1;
	out.adc_lo = base_adc_lo;
	out.adc_hi = base_adc_hi;

	std::uint8_t sys_b0 = static_cast<std::uint8_t>(base_sys_p1 & 0xFFu);
	std::uint8_t p1 = static_cast<std::uint8_t>((base_sys_p1 >> 8) & 0xFFu);
	std::uint8_t p2 = static_cast<std::uint8_t>((base_sys_p1 >> 16) & 0xFFu);
	const std::uint8_t dsw = static_cast<std::uint8_t>((base_sys_p1 >> 24) & 0xFFu);

	if (input_mode == FesDe25Model3LoaderInputModeBass ||
		input_mode == FesDe25Model3LoaderInputModeBassUpright) {
		// Verified against Supermodel Src/Model3/Model3.cpp & Inputs.cpp:
		//   in_sys_b0: b0=Coin1, b4=Start1 (active-low)
		//   in_p1:
		//     Bass (deluxe/std): b4=Cast, b5=Select (active-HIGH, in_p1 idle 0xCF, 0x01FFCFFF)
		//     Bass Upright:      b0=Cast, b1=Select (active-LOW, idle 0xFF)
		//   adc_lo: ch0=Rod Y, ch1=Rod X, ch2=Tension (L/Y), ch3=Reel (X=mid, R=fast)
		//   adc_hi: ch4=Stick Y, ch5=Stick X, ch6..7=base
		if (p1_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x01u); // Select -> Coin1
		if (p1_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x10u); // Start -> Start1
		if (input_mode == FesDe25Model3LoaderInputModeBassUpright) {
			if (p1_buttons & 0x10u) p1 &= static_cast<std::uint8_t>(~0x01u); // A -> Cast (active-low)
			if (p1_buttons & 0x20u) p1 &= static_cast<std::uint8_t>(~0x02u); // B -> Select (active-low)
		} else {
			if (p1_buttons & 0x10u) p1 |= 0x10u; // A -> Cast (active-high)
			if (p1_buttons & 0x20u) p1 |= 0x20u; // B -> Select (active-high)
		}
		std::uint8_t axis_x = 0x80u;
		if (stick_x != 0) axis_x = StickToAdc(stick_x);
		else if (p1_buttons & 0x04u) axis_x = 0x00u; // Left
		else if (p1_buttons & 0x08u) axis_x = 0xFFu; // Right
		std::uint8_t axis_y = 0x80u;
		if (stick_y != 0) axis_y = StickToAdc(stick_y);
		else if (p1_buttons & 0x01u) axis_y = 0x00u; // Up
		else if (p1_buttons & 0x02u) axis_y = 0xFFu; // Down

		const std::uint8_t base_ch2 = static_cast<std::uint8_t>((base_adc_lo >> 16) & 0xFFu);
		const std::uint8_t base_ch3 = static_cast<std::uint8_t>((base_adc_lo >> 24) & 0xFFu);
		const std::uint8_t ch2 = (p1_buttons & (kModel3InputL | kModel3InputY)) ? 0xFFu : base_ch2;
		const std::uint8_t ch3 = (p1_buttons & kModel3InputR) ? 0xFFu :
			((p1_buttons & kModel3InputX) ? 0x80u : base_ch3);
		out.adc_lo = static_cast<std::uint32_t>(axis_y) |
			(static_cast<std::uint32_t>(axis_x) << 8) |
			(static_cast<std::uint32_t>(ch2) << 16) |
			(static_cast<std::uint32_t>(ch3) << 24);

		const std::uint8_t ch6 = static_cast<std::uint8_t>((base_adc_hi >> 16) & 0xFFu);
		const std::uint8_t ch7 = static_cast<std::uint8_t>((base_adc_hi >> 24) & 0xFFu);
		out.adc_hi = static_cast<std::uint32_t>(axis_y) |
			(static_cast<std::uint32_t>(axis_x) << 8) |
			(static_cast<std::uint32_t>(ch6) << 16) |
			(static_cast<std::uint32_t>(ch7) << 24);
	} else if (input_mode == FesDe25Model3LoaderInputModeSoccer) {
		// Virtua Striker 2 active-low 315-5649 mapping (Supermodel Src/Model3/Model3.cpp):
		//   in_sys_b0: b0=Coin1, b1=Coin2, b4=Start1, b5=Start2
		//   in_p1/p2:  b0=Long Pass (X), b1=Shoot (B), b2=Short Pass (A), b4=D, b5=U, b6=R, b7=L
		auto map_soccer = [](std::uint16_t btns, std::uint8_t base) -> std::uint8_t {
			std::uint8_t v = base;
			if (btns & kModel3InputX) v &= static_cast<std::uint8_t>(~0x01u); // X -> Long Pass
			if (btns & 0x20u) v &= static_cast<std::uint8_t>(~0x02u);         // B -> Shoot
			if (btns & 0x10u) v &= static_cast<std::uint8_t>(~0x04u);         // A -> Short Pass
			if (btns & 0x02u) v &= static_cast<std::uint8_t>(~0x10u);         // Down
			if (btns & 0x01u) v &= static_cast<std::uint8_t>(~0x20u);         // Up
			if (btns & 0x08u) v &= static_cast<std::uint8_t>(~0x40u);         // Right
			if (btns & 0x04u) v &= static_cast<std::uint8_t>(~0x80u);         // Left
			return v;
		};
		if (p1_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x01u); // P1 Select -> Coin1
		if (p1_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x10u); // P1 Start -> Start1
		if (p2_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x02u); // P2 Select -> Coin2
		if (p2_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x20u); // P2 Start -> Start2
		p1 = map_soccer(p1_buttons, p1);
		p2 = map_soccer(p2_buttons, p2);
	} else if (input_mode == FesDe25Model3LoaderInputModeVehicleShift4 ||
		input_mode == FesDe25Model3LoaderInputModeVehicleShiftUpDown) {
		// Racing vehicle mapping (Supermodel Src/Model3/Model3.cpp INPUT_VEHICLE /
		// INPUT_SHIFT4 / INPUT_SHIFTUPDOWN / INPUT_VR4):
		//   in_sys_b0: b0=Coin1, b4=Start1 (active-low)
		//   in_p1:     b0..b3=VR1..VR4 (active-low), b6..b4=shifter (active-low)
		//   adc_lo:    ch0=Steering (0x80 center), ch1=Accel (0x00 idle), ch2=Brake (0x00 idle)
		if (p1_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x01u); // Select -> Coin1
		if (p1_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x10u); // Start -> Start1
		if (p1_buttons & kModel3InputX) p1 &= static_cast<std::uint8_t>(~0x01u); // X -> VR1 (Red)
		if (p1_buttons & kModel3InputY) p1 &= static_cast<std::uint8_t>(~0x02u); // Y -> VR2 (Blue)
		if (p2_buttons & 0x10u) p1 &= static_cast<std::uint8_t>(~0x04u);         // P2 A -> VR3 (Yellow)
		if (p2_buttons & 0x20u) p1 &= static_cast<std::uint8_t>(~0x08u);         // P2 B -> VR4 (Green)

		// Reset active-low shifter bits b6..b4 before encoding current gear so a
		// pre-seeded base_sys_p1 (e.g. Gear 1 0xFFFFAFFF) never accumulates bits.
		p1 |= 0x70u;
		if (input_mode == FesDe25Model3LoaderInputModeVehicleShift4) {
			switch (gear) {
			case 1: p1 &= static_cast<std::uint8_t>(~0x50u); break;
			case 2: p1 &= static_cast<std::uint8_t>(~0x60u); break;
			case 3: p1 &= static_cast<std::uint8_t>(~0x10u); break;
			case 4: p1 &= static_cast<std::uint8_t>(~0x20u); break;
			default: break; // Neutral (0): leave 0x70 high
			}
		} else {
			if (p1_buttons & (kModel3InputR | 0x01u))
				p1 &= static_cast<std::uint8_t>(~0x50u); // R / Up -> Shift Up
			else if (p1_buttons & (kModel3InputL | 0x02u))
				p1 &= static_cast<std::uint8_t>(~0x60u); // L / Down -> Shift Down
		}

		std::uint8_t steer = static_cast<std::uint8_t>(base_adc_lo & 0xFFu);
		if (stick_x != 0) steer = StickToAdc(stick_x);
		else if (p1_buttons & 0x04u) steer = 0x00u; // Left
		else if (p1_buttons & 0x08u) steer = 0xFFu; // Right

		std::uint8_t accel = static_cast<std::uint8_t>((base_adc_lo >> 8) & 0xFFu);
		if (p1_buttons & 0x10u) accel = 0xFFu; // A -> full throttle
		else if (stick_y < 0) accel = static_cast<std::uint8_t>(std::min(255, -static_cast<int>(stick_y) * 2));

		std::uint8_t brake = static_cast<std::uint8_t>((base_adc_lo >> 16) & 0xFFu);
		if (p1_buttons & 0x20u) brake = 0xFFu; // B -> full brake
		else if (stick_y > 0) brake = static_cast<std::uint8_t>(std::min(255, static_cast<int>(stick_y) * 2));

		const std::uint8_t ch3 = static_cast<std::uint8_t>((base_adc_lo >> 24) & 0xFFu);
		out.adc_lo = static_cast<std::uint32_t>(steer) |
			(static_cast<std::uint32_t>(accel) << 8) |
			(static_cast<std::uint32_t>(brake) << 16) |
			(static_cast<std::uint32_t>(ch3) << 24);
	} else if (input_mode == FesDe25Model3LoaderInputModeAnalogGun) {
		// Positional analog gun mapping (e.g. The Lost World: Jurassic Park).
		// DE25 FesOS parity tracked in fes-system/fes#1715 / #1667 (ADR 0018).
		//   in_sys_b0: b0=Coin1, b1=Coin2, b4=Start1, b5=Start2 (active-low)
		//   in_p1/p2:  b0=Shoot/Trigger (A or R), b1=Reload (B or L) (active-low)
		//   adc_lo:    ch0=P1 X, ch1=P1 Y, ch2=P2 X, ch3=P2 Y (0x00..0xFF, 0x80 center)
		if (p1_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x01u); // P1 Select -> Coin1
		if (p1_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x10u); // P1 Start -> Start1
		if (p2_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x02u); // P2 Select -> Coin2
		if (p2_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x20u); // P2 Start -> Start2
		if (p1_buttons & (0x10u | kModel3InputR)) p1 &= static_cast<std::uint8_t>(~0x01u); // P1 Shoot
		if (p1_buttons & (0x20u | kModel3InputL)) p1 &= static_cast<std::uint8_t>(~0x02u); // P1 Reload
		if (p2_buttons & (0x10u | kModel3InputR)) p2 &= static_cast<std::uint8_t>(~0x01u); // P2 Shoot
		if (p2_buttons & (0x20u | kModel3InputL)) p2 &= static_cast<std::uint8_t>(~0x02u); // P2 Reload

		std::uint8_t p1_x = static_cast<std::uint8_t>(base_adc_lo & 0xFFu);
		if (stick_x != 0) p1_x = StickToAdc(stick_x);
		else if (p1_buttons & 0x04u) p1_x = 0x00u; // Left
		else if (p1_buttons & 0x08u) p1_x = 0xFFu; // Right

		std::uint8_t p1_y = static_cast<std::uint8_t>((base_adc_lo >> 8) & 0xFFu);
		if (stick_y != 0) p1_y = StickToAdc(stick_y);
		else if (p1_buttons & 0x01u) p1_y = 0x00u; // Up
		else if (p1_buttons & 0x02u) p1_y = 0xFFu; // Down

		std::uint8_t p2_x = static_cast<std::uint8_t>((base_adc_lo >> 16) & 0xFFu);
		if (p2_buttons & 0x04u) p2_x = 0x00u;
		else if (p2_buttons & 0x08u) p2_x = 0xFFu;

		std::uint8_t p2_y = static_cast<std::uint8_t>((base_adc_lo >> 24) & 0xFFu);
		if (p2_buttons & 0x01u) p2_y = 0x00u;
		else if (p2_buttons & 0x02u) p2_y = 0xFFu;

		out.adc_lo = static_cast<std::uint32_t>(p1_x) |
			(static_cast<std::uint32_t>(p1_y) << 8) |
			(static_cast<std::uint32_t>(p2_x) << 16) |
			(static_cast<std::uint32_t>(p2_y) << 24);
	} else if (input_mode == FesDe25Model3LoaderInputModeAnalogGunStd) {
		// Standard Model 3 analog gun mapping (Ocean Hunter, L.A. Machineguns):
		//   in_sys_b0: b0=Coin1, b1=Coin2, b4=Start1, b5=Start2 (active-low)
		//   in_p1/p2:  b0=Left Trigger (A/R), b1=Right Trigger (B/L) (active-low)
		//   adc_lo:    ch0=P1 X, ch1=P2 X, ch2=P1 Y (up=0xFF, down=0x00), ch3=P2 Y (up=0xFF, down=0x00)
		if (p1_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x01u);
		if (p1_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x10u);
		if (p2_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x02u);
		if (p2_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x20u);
		if (p1_buttons & (0x10u | kModel3InputR)) p1 &= static_cast<std::uint8_t>(~0x01u);
		if (p1_buttons & (0x20u | kModel3InputL)) p1 &= static_cast<std::uint8_t>(~0x02u);
		if (p2_buttons & (0x10u | kModel3InputR)) p2 &= static_cast<std::uint8_t>(~0x01u);
		if (p2_buttons & (0x20u | kModel3InputL)) p2 &= static_cast<std::uint8_t>(~0x02u);

		std::uint8_t p1_x = static_cast<std::uint8_t>(base_adc_lo & 0xFFu);
		if (stick_x != 0) p1_x = StickToAdc(stick_x);
		else if (p1_buttons & 0x04u) p1_x = 0x00u;
		else if (p1_buttons & 0x08u) p1_x = 0xFFu;

		std::uint8_t p2_x = static_cast<std::uint8_t>((base_adc_lo >> 8) & 0xFFu);
		if (p2_buttons & 0x04u) p2_x = 0x00u;
		else if (p2_buttons & 0x08u) p2_x = 0xFFu;

		std::uint8_t p1_y = static_cast<std::uint8_t>((base_adc_lo >> 16) & 0xFFu);
		if (stick_y != 0) p1_y = static_cast<std::uint8_t>(255u - StickToAdc(stick_y));
		else if (p1_buttons & 0x01u) p1_y = 0xFFu;
		else if (p1_buttons & 0x02u) p1_y = 0x00u;

		std::uint8_t p2_y = static_cast<std::uint8_t>((base_adc_lo >> 24) & 0xFFu);
		if (p2_buttons & 0x01u) p2_y = 0xFFu;
		else if (p2_buttons & 0x02u) p2_y = 0x00u;

		out.adc_lo = static_cast<std::uint32_t>(p1_x) |
			(static_cast<std::uint32_t>(p2_x) << 8) |
			(static_cast<std::uint32_t>(p1_y) << 16) |
			(static_cast<std::uint32_t>(p2_y) << 24);
	} else if (input_mode == FesDe25Model3LoaderInputModeHarley) {
		// Harley-Davidson and L.A. Riders (Supermodel Model3.cpp INPUT_HARLEY):
		//   in_p1: b0=Music Select (Y), b1=View Change (X), b4=Shift Down (L/Down), b5=Shift Up (R/Up)
		//   adc_lo: ch0=Steer, ch1=Accel, ch2=Front Brake, ch3=Rear Brake
		if (p1_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x01u);
		if (p1_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x10u);
		if (p1_buttons & kModel3InputY) p1 &= static_cast<std::uint8_t>(~0x01u);
		if (p1_buttons & kModel3InputX) p1 &= static_cast<std::uint8_t>(~0x02u);
		p1 |= 0x30u;
		if (p1_buttons & (kModel3InputR | 0x01u)) p1 &= static_cast<std::uint8_t>(~0x20u);
		else if (p1_buttons & (kModel3InputL | 0x02u)) p1 &= static_cast<std::uint8_t>(~0x10u);

		std::uint8_t steer = static_cast<std::uint8_t>(base_adc_lo & 0xFFu);
		if (stick_x != 0) steer = StickToAdc(stick_x);
		else if (p1_buttons & 0x04u) steer = 0x00u;
		else if (p1_buttons & 0x08u) steer = 0xFFu;

		std::uint8_t accel = static_cast<std::uint8_t>((base_adc_lo >> 8) & 0xFFu);
		if (p1_buttons & 0x10u) accel = 0xFFu;
		else if (stick_y < 0) accel = static_cast<std::uint8_t>(std::min(255, -static_cast<int>(stick_y) * 2));

		std::uint8_t brake = static_cast<std::uint8_t>((base_adc_lo >> 16) & 0xFFu);
		if (p1_buttons & 0x20u) brake = 0xFFu;
		else if (stick_y > 0) brake = static_cast<std::uint8_t>(std::min(255, static_cast<int>(stick_y) * 2));

		const std::uint8_t rear_brake = ((p2_buttons & 0x20u) || ((p1_buttons & 0x20u) && (p1_buttons & kModel3InputL)))
			? 0xFFu : static_cast<std::uint8_t>((base_adc_lo >> 24) & 0xFFu);
		out.adc_lo = static_cast<std::uint32_t>(steer) |
			(static_cast<std::uint32_t>(accel) << 8) |
			(static_cast<std::uint32_t>(brake) << 16) |
			(static_cast<std::uint32_t>(rear_brake) << 24);
	} else if (input_mode == FesDe25Model3LoaderInputModeTwinStick) {
		// Virtual-On Oratorio Tangram twin joysticks (Supermodel Model3.cpp INPUT_TWIN_JOYSTICKS):
		//   in_p1 (left stick):  b0=Shot(L), b1=Turbo(P2 L), b4=D, b5=U, b6=R, b7=L
		//   in_p2 (right stick): b0=Shot(R), b1=Turbo(P2 R), b4=D(B/P2 D), b5=U(X/P2 U), b6=R(A/P2 R), b7=L(Y/P2 L)
		//   Macros: P2 A -> Jump (1L + 2R), P2 B -> Twin Turbo (1T + 2T)
		if (p1_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x01u);
		if (p1_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x10u);
		if (p2_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x02u);
		if (p2_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x20u);

		if (p1_buttons & kModel3InputL) p1 &= static_cast<std::uint8_t>(~0x01u);
		if (p2_buttons & kModel3InputL) p1 &= static_cast<std::uint8_t>(~0x02u);
		if ((p1_buttons & 0x04u) || stick_x < -48) p1 &= static_cast<std::uint8_t>(~0x80u);
		if ((p1_buttons & 0x08u) || stick_x >  48) p1 &= static_cast<std::uint8_t>(~0x40u);
		if ((p1_buttons & 0x01u) || stick_y < -48) p1 &= static_cast<std::uint8_t>(~0x20u);
		if ((p1_buttons & 0x02u) || stick_y >  48) p1 &= static_cast<std::uint8_t>(~0x10u);

		if (p1_buttons & kModel3InputR) p2 &= static_cast<std::uint8_t>(~0x01u);
		if (p2_buttons & kModel3InputR) p2 &= static_cast<std::uint8_t>(~0x02u);
		if ((p1_buttons & kModel3InputY) || (p2_buttons & 0x04u)) p2 &= static_cast<std::uint8_t>(~0x80u);
		if ((p1_buttons & 0x10u) || (p2_buttons & 0x08u)) p2 &= static_cast<std::uint8_t>(~0x40u);
		if ((p1_buttons & kModel3InputX) || (p2_buttons & 0x01u)) p2 &= static_cast<std::uint8_t>(~0x20u);
		if ((p1_buttons & 0x20u) || (p2_buttons & 0x02u)) p2 &= static_cast<std::uint8_t>(~0x10u);

		if (p2_buttons & 0x10u) {
			p1 &= static_cast<std::uint8_t>(~0x80u);
			p2 &= static_cast<std::uint8_t>(~0x40u);
		}
		if (p2_buttons & 0x20u) {
			p1 &= static_cast<std::uint8_t>(~0x02u);
			p2 &= static_cast<std::uint8_t>(~0x02u);
		}
	} else if (input_mode == FesDe25Model3LoaderInputModeSki) {
		// Ski Champ (Supermodel Model3.cpp INPUT_SKI):
		//   in_sys_b0: b0=Coin1, b4=Start1/Select3, b5=Pole Left (L/B), b6=Select1 (X), b7=Select2 (Y)
		//   in_p1:     b0=Pole Right (R/A)
		//   adc_lo:    ch0=skiY (up=0x00, down=0xFF), ch1=skiX (left=0xFF, right=0x00)
		if (p1_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x01u);
		if (p1_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x10u);
		if (p1_buttons & (kModel3InputL | 0x20u)) sys_b0 &= static_cast<std::uint8_t>(~0x20u);
		if (p1_buttons & kModel3InputX) sys_b0 &= static_cast<std::uint8_t>(~0x40u);
		if (p1_buttons & kModel3InputY) sys_b0 &= static_cast<std::uint8_t>(~0x80u);
		if (p1_buttons & (kModel3InputR | 0x10u)) p1 &= static_cast<std::uint8_t>(~0x01u);

		std::uint8_t ski_y = static_cast<std::uint8_t>(base_adc_lo & 0xFFu);
		if (stick_y != 0) ski_y = StickToAdc(stick_y);
		else if (p1_buttons & 0x01u) ski_y = 0x00u;
		else if (p1_buttons & 0x02u) ski_y = 0xFFu;

		std::uint8_t ski_x = static_cast<std::uint8_t>((base_adc_lo >> 8) & 0xFFu);
		if (stick_x != 0) ski_x = static_cast<std::uint8_t>(255u - StickToAdc(stick_x));
		else if (p1_buttons & 0x04u) ski_x = 0xFFu;
		else if (p1_buttons & 0x08u) ski_x = 0x00u;

		out.adc_lo = static_cast<std::uint32_t>(ski_y) |
			(static_cast<std::uint32_t>(ski_x) << 8) |
			(base_adc_lo & 0xFFFF0000u);
	} else if (input_mode == FesDe25Model3LoaderInputModeMagTruck) {
		// Magical Truck Adventure (Supermodel Model3.cpp INPUT_MAGTRUCK):
		//   in_p1:  b0=Pedal 1 (A/B/R)
		//   in_p2:  b0=Pedal 2 (P2 A/B/R)
		//   adc_lo: ch0=Lever 1 (up=0xFF, down=0x00), ch1=Lever 2 (P2 up=0xFF, down=0x00)
		if (p1_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x01u);
		if (p1_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x10u);
		if (p2_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x02u);
		if (p2_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x20u);
		if (p1_buttons & (0x10u | 0x20u | kModel3InputR)) p1 &= static_cast<std::uint8_t>(~0x01u);
		if (p2_buttons & (0x10u | 0x20u | kModel3InputR)) p2 &= static_cast<std::uint8_t>(~0x01u);

		std::uint8_t lev1 = static_cast<std::uint8_t>(base_adc_lo & 0xFFu);
		if (stick_y != 0) lev1 = static_cast<std::uint8_t>(255u - StickToAdc(stick_y));
		else if (p1_buttons & 0x01u) lev1 = 0xFFu;
		else if (p1_buttons & 0x02u) lev1 = 0x00u;

		std::uint8_t lev2 = static_cast<std::uint8_t>((base_adc_lo >> 8) & 0xFFu);
		if (p2_buttons & 0x01u) lev2 = 0xFFu;
		else if (p2_buttons & 0x02u) lev2 = 0x00u;

		out.adc_lo = static_cast<std::uint32_t>(lev1) |
			(static_cast<std::uint32_t>(lev2) << 8) |
			(base_adc_lo & 0xFFFF0000u);
	} else if (input_mode == FesDe25Model3LoaderInputModeAnalogJoystick) {
		// Star Wars Trilogy Arcade (Supermodel Model3.cpp INPUT_ANALOG_JOYSTICK):
		//   in_p1:  b0=Event1 (X), b1=Event2 (Y), b4=Trigger2 (B/R), b5=Trigger1 (A)
		//   adc_lo: ch0=analogJoyY (up=0x00, down=0xFF), ch1=analogJoyX (left=0x00, right=0xFF)
		if (p1_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x01u); // Select -> Coin1
		if (p1_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x10u); // Start -> Start1
		if (p1_buttons & kModel3InputX) p1 &= static_cast<std::uint8_t>(~0x01u);
		if (p1_buttons & kModel3InputY) p1 &= static_cast<std::uint8_t>(~0x02u);
		if (p1_buttons & (0x20u | kModel3InputR)) p1 &= static_cast<std::uint8_t>(~0x10u);
		if (p1_buttons & 0x10u) p1 &= static_cast<std::uint8_t>(~0x20u);

		std::uint8_t joy_y = static_cast<std::uint8_t>(base_adc_lo & 0xFFu);
		if (stick_y != 0) joy_y = StickToAdc(stick_y);
		else if (p1_buttons & 0x01u) joy_y = 0x00u; // Up
		else if (p1_buttons & 0x02u) joy_y = 0xFFu; // Down

		std::uint8_t joy_x = static_cast<std::uint8_t>((base_adc_lo >> 8) & 0xFFu);
		if (stick_x != 0) joy_x = StickToAdc(stick_x);
		else if (p1_buttons & 0x04u) joy_x = 0x00u; // Left
		else if (p1_buttons & 0x08u) joy_x = 0xFFu; // Right

		out.adc_lo = static_cast<std::uint32_t>(joy_y) |
			(static_cast<std::uint32_t>(joy_x) << 8) |
			(base_adc_lo & 0xFFFF0000u);
	} else {
		// VF3 active-low 315-5649 mapping:
		//   in_sys_b0: b0=Coin1, b1=Coin2, b4=Start1, b5=Start2
		//   in_p1/p2:  b0=P(A), b1=K(B), b2=G(X), b3=E(Y), b4=D, b5=U, b6=R, b7=L
		auto map_fighter = [](std::uint16_t btns, std::uint8_t base) -> std::uint8_t {
			std::uint8_t v = base;
			if (btns & 0x10u) v &= static_cast<std::uint8_t>(~0x01u); // A -> P
			if (btns & 0x20u) v &= static_cast<std::uint8_t>(~0x02u); // B -> K
			if (btns & kModel3InputX) v &= static_cast<std::uint8_t>(~0x04u); // X -> G
			if (btns & kModel3InputY) v &= static_cast<std::uint8_t>(~0x08u); // Y -> E
			if (btns & 0x02u) v &= static_cast<std::uint8_t>(~0x10u); // Down
			if (btns & 0x01u) v &= static_cast<std::uint8_t>(~0x20u); // Up
			if (btns & 0x08u) v &= static_cast<std::uint8_t>(~0x40u); // Right
			if (btns & 0x04u) v &= static_cast<std::uint8_t>(~0x80u); // Left
			return v;
		};
		if (p1_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x01u); // P1 Select -> Coin1
		if (p1_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x10u); // P1 Start -> Start1
		if (p2_buttons & 0x40u) sys_b0 &= static_cast<std::uint8_t>(~0x02u); // P2 Select -> Coin2
		if (p2_buttons & 0x80u) sys_b0 &= static_cast<std::uint8_t>(~0x20u); // P2 Start -> Start2
		p1 = map_fighter(p1_buttons, p1);
		p2 = map_fighter(p2_buttons, p2);
	}
	out.sys_p1 = static_cast<std::uint32_t>(sys_b0) |
		(static_cast<std::uint32_t>(p1) << 8) |
		(static_cast<std::uint32_t>(p2) << 16) |
		(static_cast<std::uint32_t>(dsw) << 24);
	return out;
}

De25Model3Loader::De25Model3Loader(Mmio& mmio, Clock& clock)
	: mmio_(mmio), clock_(clock) {}

Error De25Model3Loader::RegRead(std::uint32_t reg_offset, std::uint32_t* value)
{
	Error err = mmio_.Write32(FesDe25Model3LoaderAddrOffset, FesDe25Model3LoaderRegPageBit | reg_offset);
	if (!err.ok()) return err;
	return mmio_.Read32(FesDe25Model3LoaderDataNoincOffset, value);
}

Error De25Model3Loader::RegWrite(std::uint32_t reg_offset, std::uint32_t value)
{
	Error err = mmio_.Write32(FesDe25Model3LoaderAddrOffset, FesDe25Model3LoaderRegPageBit | reg_offset);
	if (!err.ok()) return err;
	return mmio_.Write32(FesDe25Model3LoaderDataNoincOffset, value);
}

Error De25Model3Loader::BankRead32(std::uint32_t addr, std::uint32_t* value)
{
	Error err = mmio_.Write32(FesDe25Model3LoaderAddrOffset, addr & 0x2FFFFFFCu);
	if (!err.ok()) return err;
	return mmio_.Read32(FesDe25Model3LoaderDataNoincOffset, value);
}

Error De25Model3Loader::BankWrite32(std::uint32_t addr, std::uint32_t value)
{
	Error err = mmio_.Write32(FesDe25Model3LoaderAddrOffset, addr & 0x2FFFFFFCu);
	if (!err.ok()) return err;
	return mmio_.Write32(FesDe25Model3LoaderDataNoincOffset, value);
}

Error De25Model3Loader::WaitBridgeIdle(std::uint64_t deadline_ms, std::uint32_t* status_out)
{
	for (;;) {
		std::uint32_t st = 0;
		Error err = mmio_.Read32(FesDe25Model3LoaderBridgeStatusOffset, &st);
		if (!err.ok()) return err;
		if (st & FesDe25Model3LoaderBridgeStatusTimedOut)
			return {ErrorCode::io_failed, "Model 3 loader bridge timed out", "transport"};
		if ((st & FesDe25Model3LoaderBridgeStatusBusy) == 0) {
			if (status_out) *status_out = st;
			return {};
		}
		if (clock_.NowMs() >= deadline_ms)
			return {ErrorCode::io_failed, "Model 3 loader bridge remained busy", "transport"};
		std::this_thread::sleep_for(kPollSleep);
	}
}

Error De25Model3Loader::WriteSpan(std::uint32_t dst_addr, const De25Model3Image& image,
	std::uint64_t file_offset, std::uint32_t byte_len, std::uint64_t deadline_ms)
{
	if ((dst_addr & 3u) != 0 || (byte_len & 3u) != 0 || byte_len == 0)
		return {ErrorCode::invalid_request, "unaligned Model 3 Bank B span", "transport"};
	std::vector<std::uint8_t> buf(std::min<std::size_t>(kChunkBytes, byte_len));
	Error err = mmio_.Write32(FesDe25Model3LoaderAddrOffset, dst_addr);
	if (!err.ok()) return err;

	std::uint32_t first_word = 0, last_word = 0;
	std::uint32_t done = 0;
	while (done < byte_len) {
		if (clock_.NowMs() >= deadline_ms)
			return {ErrorCode::io_failed, "timed out streaming Model 3 ROM to Bank B", "transport"};
		const std::size_t chunk = std::min<std::size_t>(buf.size(), byte_len - done);
		err = image.ReadExact(file_offset + done, buf.data(), chunk);
		if (!err.ok()) return err;
		if (done == 0) first_word = ReadLE32(buf.data());
		for (std::size_t off = 0; off < chunk; off += 4) {
			const std::uint32_t w = ReadLE32(buf.data() + off);
			err = mmio_.Write32(FesDe25Model3LoaderDataOffset, w);
			if (!err.ok()) return err;
			if (done + off + 4 == byte_len) last_word = w;
		}
		done += static_cast<std::uint32_t>(chunk);
	}
	std::uint32_t st = 0;
	err = WaitBridgeIdle(deadline_ms, &st);
	if (!err.ok()) return err;
	std::uint32_t rb_first = 0, rb_last = 0;
	err = BankRead32(dst_addr, &rb_first);
	if (!err.ok()) return err;
	err = BankRead32(dst_addr + byte_len - 4u, &rb_last);
	if (!err.ok()) return err;
	if (rb_first != first_word || rb_last != last_word)
		return {ErrorCode::io_failed, "Model 3 Bank B readback verification failed", "transport"};
	return {};
}

Error De25Model3Loader::WriteBackupRam(const std::uint8_t* data, std::uint64_t deadline_ms)
{
	static_assert((FesDe25Model3LoaderBackupRamOffset | FesDe25Model3LoaderBackupRamBytes) % 4 == 0,
		"Backup RAM must use whole Bank B words");
	Error err = mmio_.Write32(FesDe25Model3LoaderAddrOffset, FesDe25Model3LoaderBackupRamOffset);
	if (!err.ok()) return err;
	for (std::size_t off = 0; off < FesDe25Model3LoaderBackupRamBytes; off += 4) {
		if ((off & 0xFFFFu) == 0 && clock_.NowMs() >= deadline_ms)
			return {ErrorCode::io_failed, "timed out writing Model 3 Backup RAM", "save"};
		err = mmio_.Write32(FesDe25Model3LoaderDataOffset, data ? ReadLE32(data + off) : 0u);
		if (!err.ok()) return err;
	}
	return WaitBridgeIdle(deadline_ms, nullptr);
}

Error De25Model3Loader::ReadBankBytes(std::uint32_t bank_offset, std::uint8_t* out,
	std::size_t length, std::uint64_t deadline_ms)
{
	if ((bank_offset & 3u) != 0 || (length & 3u) != 0)
		return {ErrorCode::invalid_request, "unaligned Bank B read", "save"};
	Error err = mmio_.Write32(FesDe25Model3LoaderAddrOffset, bank_offset);
	if (!err.ok()) return err;
	for (std::size_t off = 0; off < length; off += 4) {
		if ((off & 0xFFFFu) == 0 && clock_.NowMs() >= deadline_ms)
			return {ErrorCode::io_failed, "timed out reading Model 3 Backup RAM", "save"};
		std::uint32_t w = 0;
		err = mmio_.Read32(FesDe25Model3LoaderDataOffset, &w);
		if (!err.ok()) return err;
		WriteLE32(out + off, w);
	}
	return WaitBridgeIdle(deadline_ms, nullptr);
}

Error De25Model3Loader::LoadImage(const De25Model3Image& image, std::uint64_t deadline_ms,
	const Model3Persistence* saved)
{
	std::lock_guard<std::mutex> lock(mutex_);
	active_ = false;
	inputs_initialized_ = false;

	std::uint32_t bridge_id = 0;
	Error err = mmio_.Read32(FesDe25Model3LoaderBridgeIdOffset, &bridge_id);
	if (!err.ok()) return err;
	if (bridge_id != FesDe25Model3LoaderBridgeId)
		return {ErrorCode::core_mismatch, "Model 3 loader bridge ID mismatch", "identity"};

	std::uint32_t loader_id = 0;
	err = RegRead(FesDe25Model3LoaderIdOffset, &loader_id);
	if (!err.ok()) return err;
	if (loader_id != FesDe25Model3LoaderId)
		return {ErrorCode::core_mismatch, "Model 3 M3L1 loader ID mismatch", "identity"};

	// Wait for LPDDR4 Bank B memory_ready.
	for (;;) {
		std::uint32_t st = 0;
		err = RegRead(FesDe25Model3LoaderStatusOffset, &st);
		if (!err.ok()) return err;
		if (st & FesDe25Model3LoaderStatusAxiFault)
			return {ErrorCode::io_failed, "Model 3 Bank B AXI fault latched", "transport"};
		if (st & FesDe25Model3LoaderStatusMemoryReady) break;
		if (clock_.NowMs() >= deadline_ms)
			return {ErrorCode::io_failed, "timed out waiting for Model 3 Bank B memory_ready", "transport"};
		std::this_thread::sleep_for(kPollSleep);
	}

	// Ensure guest is stopped before clearing and uploading ROMs.
	err = RegWrite(FesDe25Model3LoaderCmdOffset, FesDe25Model3LoaderCmdStop);
	if (!err.ok()) return err;
	for (;;) {
		std::uint32_t st = 0;
		err = RegRead(FesDe25Model3LoaderStatusOffset, &st);
		if (!err.ok()) return err;
		if ((st & FesDe25Model3LoaderStatusRunning) == 0) break;
		if (clock_.NowMs() >= deadline_ms)
			return {ErrorCode::io_failed, "timed out stopping Model 3 guest before load", "transport"};
		std::this_thread::sleep_for(kPollSleep);
	}

	// Configure hardware stepping, 64 MiB VROM, Ski Champ board, and 315-5881 key before clearing RAM.
	const auto& h = image.header();
	std::uint32_t cfg = 0u;
	if (h.stepping == FesDe25Model3LoaderStepping15) {
		cfg |= FesDe25Model3LoaderCfgStep15;
	} else if (h.stepping == FesDe25Model3LoaderStepping20) {
		cfg |= FesDe25Model3LoaderCfgStep20;
	} else if (h.stepping == FesDe25Model3LoaderStepping21) {
		cfg |= FesDe25Model3LoaderCfgStep21;
	}
	bool needs_vrom64 = false;
	bool needs_dsb2 = false;
	bool needs_dsb2_32m = false;
	const std::uint64_t vrom_hi_base = FesDe25Model3LoaderBankBVromHiOffset;
	const std::uint64_t vrom_hi_end = vrom_hi_base + FesDe25Model3LoaderBankBVromHiBytes;
	const std::uint64_t dsb2_mpeg_base = FesDe25Model3LoaderBankBDsb2MpegOffset;
	const std::uint64_t dsb2_mpeg_end = dsb2_mpeg_base + FesDe25Model3LoaderBankBDsb2MpegBytes;
	const std::uint64_t dsb2_bank1_end = dsb2_mpeg_base + (16u << 20);
	auto inspect_span = [&](std::uint32_t base, std::uint32_t byte_len) {
		const std::uint64_t end = static_cast<std::uint64_t>(base) + byte_len;
		if (base >= vrom_hi_base && end <= vrom_hi_end) {
			needs_vrom64 = true;
		}
		if (base == FesDe25Model3LoaderBankBDsb2PrgOffset) {
			needs_dsb2 = true;
		}
		if (base >= dsb2_mpeg_base && end <= dsb2_mpeg_end) {
			needs_dsb2 = true;
			if (end > dsb2_bank1_end) {
				needs_dsb2_32m = true;
			}
		}
	};
	for (const auto& r : h.regions) {
		inspect_span(r.bank_b_offset, r.byte_len);
		if (r.mirror_offset != 0u) {
			inspect_span(r.mirror_offset, r.byte_len);
		}
	}
	if (needs_vrom64) cfg |= FesDe25Model3LoaderCfgVrom64;
	const bool needs_ski = (h.input_mode == FesDe25Model3LoaderInputModeSki);
	if (needs_ski) cfg |= FesDe25Model3LoaderCfgSki;
	if (needs_dsb2) cfg |= FesDe25Model3LoaderCfgDsb2;
	if (needs_dsb2_32m) cfg |= FesDe25Model3LoaderCfgDsb232m;
	err = RegWrite(FesDe25Model3LoaderCfgOffset, cfg);
	if (!err.ok()) return err;
	if (cfg != 0u) {
		std::uint32_t cfg_rb = 0;
		err = RegRead(FesDe25Model3LoaderCfgOffset, &cfg_rb);
		if (!err.ok()) return err;
		if ((cfg_rb & cfg) != cfg) {
			const std::uint32_t missing = cfg & ~cfg_rb;
			const char* msg = "loaded Model 3 core does not support Step 1.5";
			if (missing & FesDe25Model3LoaderCfgDsb232m) {
				msg = "loaded Model 3 core does not support 32 MiB DSB2 MPEG audio";
			} else if (missing & FesDe25Model3LoaderCfgDsb2) {
				msg = "loaded Model 3 core does not support DSB2 MPEG audio";
			} else if (missing & FesDe25Model3LoaderCfgVrom64) {
				msg = "loaded Model 3 core does not support 64 MiB VROM";
			} else if (missing & FesDe25Model3LoaderCfgSki) {
				msg = "loaded Model 3 core does not support Ski Champ drive board";
			} else if (missing & FesDe25Model3LoaderCfgStep21) {
				msg = "loaded Model 3 core does not support Step 2.1";
			} else if (missing & FesDe25Model3LoaderCfgStep20) {
				msg = "loaded Model 3 core does not support Step 2.0";
			}
			return {ErrorCode::unsupported_target, msg, "admission"};
		}
	}
	err = RegWrite(FesDe25Model3LoaderSecKeyOffset, h.encryption_key);
	if (!err.ok()) return err;
	if (h.encryption_key != 0u) {
		std::uint32_t sec_rb = 0;
		err = RegRead(FesDe25Model3LoaderSecKeyOffset, &sec_rb);
		if (!err.ok()) return err;
		if (sec_rb != h.encryption_key) {
			return {ErrorCode::unsupported_target,
				"loaded Model 3 core does not support 315-5881 security board",
				"admission"};
		}
	}

	// Trigger hardware RAM clear and wait for completion.
	err = RegWrite(FesDe25Model3LoaderCmdOffset, FesDe25Model3LoaderCmdClr);
	if (!err.ok()) return err;
	for (;;) {
		std::uint32_t clr = 0;
		err = RegRead(FesDe25Model3LoaderClearStatusOffset, &clr);
		if (!err.ok()) return err;
		if ((clr & kClearDoneMask) == FesDe25Model3LoaderClearStatusDone) break;
		if ((clr & kClearDoneMask) == FesDe25Model3LoaderClearStatusFail)
			return {ErrorCode::io_failed, "Model 3 hardware RAM clear failed", "transport"};
		if (clock_.NowMs() >= deadline_ms)
			return {ErrorCode::io_failed, "timed out waiting for Model 3 RAM clear", "transport"};
		std::this_thread::sleep_for(kPollSleep);
	}

	// CLR! preserves Backup RAM across games. Without a save, clear it
	// before the stream so an image can still supply initial contents.
	const bool restore_backup = saved && saved->has_backup_ram;
	if (!restore_backup) {
		err = WriteBackupRam(nullptr, deadline_ms);
		if (!err.ok()) return err;
	}
	// Clear the volatile 128 KiB 315-5881 Security RAM window for encrypted titles.
	if (h.encryption_key != 0u) {
		static_assert((FesDe25Model3LoaderSecurityRamOffset | FesDe25Model3LoaderSecurityRamBytes) % 4 == 0,
			"Security RAM must use whole Bank B words");
		err = mmio_.Write32(FesDe25Model3LoaderAddrOffset, FesDe25Model3LoaderSecurityRamOffset);
		if (!err.ok()) return err;
		for (std::size_t off = 0; off < FesDe25Model3LoaderSecurityRamBytes; off += 4) {
			if ((off & 0xFFFFu) == 0 && clock_.NowMs() >= deadline_ms)
				return {ErrorCode::io_failed, "timed out clearing Model 3 Security RAM", "transport"};
			err = mmio_.Write32(FesDe25Model3LoaderDataOffset, 0u);
			if (!err.ok()) return err;
		}
		err = WaitBridgeIdle(deadline_ms, nullptr);
		if (!err.ok()) return err;
	}

	// Stream each FESM3R1 region (+ optional mirror) from file into Bank B.
	std::uint64_t file_off = FesDe25Model3LoaderStreamHeaderBytes;
	for (const auto& r : h.regions) {
		err = WriteSpan(r.bank_b_offset, image, file_off, r.byte_len, deadline_ms);
		if (!err.ok()) return err;
		if (r.mirror_offset != 0) {
			err = WriteSpan(r.mirror_offset, image, file_off, r.byte_len, deadline_ms);
			if (!err.ok()) return err;
		}
		file_off += r.byte_len;
	}

	// A game-specific save takes precedence over any image defaults.
	if (restore_backup) {
		err = WriteBackupRam(saved->backup_ram.data(), deadline_ms);
		if (!err.ok()) return err;
	}

	// Seed default input state from the FESM3R1 header.
	input_mode_ = h.input_mode;
	base_sys_p1_ = h.init_sys_p1;
	base_sys_b1_ = h.init_sys_b1;
	base_adc_lo_ = h.init_adc_lo;
	base_adc_hi_ = h.init_adc_hi;
	p1_buttons_ = 0;
	p2_buttons_ = 0;
	stick_x_ = 0;
	stick_y_ = 0;
	gear_ = 1;
	prev_shift_buttons_ = 0;
	err = RegWrite(FesDe25Model3LoaderInputSysP1Offset, base_sys_p1_);
	if (err.ok()) err = RegWrite(FesDe25Model3LoaderInputSysB1Offset, base_sys_b1_);
	if (err.ok()) err = RegWrite(FesDe25Model3LoaderInputAdcLoOffset, base_adc_lo_);
	if (err.ok()) err = RegWrite(FesDe25Model3LoaderInputAdcHiOffset, base_adc_hi_);
	if (!err.ok()) return err;
	last_written_ = {base_sys_p1_, base_adc_lo_, base_adc_hi_};
	inputs_initialized_ = true;
	return {};
}

Error De25Model3Loader::StartGuest(std::uint64_t deadline_ms, const Model3Persistence* saved)
{
	std::lock_guard<std::mutex> lock(mutex_);
	// Wait until FesGpCoreDriver::Start() releases mailbox_exec_reset.
	for (;;) {
		std::uint32_t bst = 0;
		Error err = mmio_.Read32(FesDe25Model3LoaderBridgeStatusOffset, &bst);
		if (!err.ok()) return err;
		if ((bst & FesDe25Model3LoaderBridgeStatusExecHold) == 0) break;
		if (clock_.NowMs() >= deadline_ms)
			return {ErrorCode::io_failed, "timed out waiting for Model 3 exec_hold release", "transport"};
		std::this_thread::sleep_for(kPollSleep);
	}

	Error err = RegWrite(FesDe25Model3LoaderCmdOffset, FesDe25Model3LoaderCmdRun);
	if (!err.ok()) return err;

	for (;;) {
		std::uint32_t st = 0;
		err = RegRead(FesDe25Model3LoaderStatusOffset, &st);
		if (!err.ok()) return err;
		if (st & FesDe25Model3LoaderStatusAxiFault)
			return {ErrorCode::io_failed, "Model 3 Bank B AXI fault at start", "transport"};
		if (st & FesDe25Model3LoaderStatusRunning) break;
		if (clock_.NowMs() >= deadline_ms)
			return {ErrorCode::io_failed, "timed out waiting for Model 3 running status", "transport"};
		std::this_thread::sleep_for(kPollSleep);
	}

	// Load saved 93C46 EEPROM words while running (outside guest_rst).
	if (saved && saved->has_eeprom) {
		for (std::uint32_t addr = 0; addr < FesDe25Model3LoaderEepromWords; ++addr) {
			err = RegWrite(FesDe25Model3LoaderEepDataOffset, saved->eeprom[addr]);
			if (!err.ok()) return err;
			err = RegWrite(FesDe25Model3LoaderEepCtrlOffset, 0x80000000u | addr);
			if (!err.ok()) return err;
		}
	}

	active_ = true;
	return {};
}

Error De25Model3Loader::FlushInputsLocked()
{
	if (input_mode_ == FesDe25Model3LoaderInputModeVehicleShift4) {
		constexpr std::uint16_t kShiftUpMask = kModel3InputR | 0x01u;
		constexpr std::uint16_t kShiftDownMask = kModel3InputL | 0x02u;
		const std::uint16_t cur_shift = static_cast<std::uint16_t>(
			p1_buttons_ & (kShiftUpMask | kShiftDownMask));
		if ((p1_buttons_ & kModel3InputL) && (p1_buttons_ & kModel3InputR)) {
			gear_ = 0; // Neutral chord
		} else {
			const bool up_edge = (cur_shift & kShiftUpMask) != 0 &&
				(prev_shift_buttons_ & kShiftUpMask) == 0;
			const bool down_edge = (cur_shift & kShiftDownMask) != 0 &&
				(prev_shift_buttons_ & kShiftDownMask) == 0;
			if (up_edge && !down_edge) {
				if (gear_ < 4) ++gear_;
			} else if (down_edge && !up_edge) {
				if (gear_ > 1) --gear_;
			}
		}
		prev_shift_buttons_ = cur_shift;
	}
	const Model3InputWords next = EncodeModel3Input(
		input_mode_, base_sys_p1_, base_adc_lo_, base_adc_hi_,
		p1_buttons_, p2_buttons_, stick_x_, stick_y_, gear_);
	Error err;
	if (!inputs_initialized_ || next.sys_p1 != last_written_.sys_p1) {
		err = RegWrite(FesDe25Model3LoaderInputSysP1Offset, next.sys_p1);
		if (!err.ok()) return err;
	}
	if (!inputs_initialized_ || next.adc_lo != last_written_.adc_lo) {
		err = RegWrite(FesDe25Model3LoaderInputAdcLoOffset, next.adc_lo);
		if (!err.ok()) return err;
	}
	if (!inputs_initialized_ || next.adc_hi != last_written_.adc_hi) {
		err = RegWrite(FesDe25Model3LoaderInputAdcHiOffset, next.adc_hi);
		if (!err.ok()) return err;
	}
	last_written_ = next;
	inputs_initialized_ = true;
	return {};
}

Error De25Model3Loader::ApplyInputSnapshot(const InputSnapshot& input, std::uint64_t deadline_ms)
{
	(void)deadline_ms;
	std::lock_guard<std::mutex> lock(mutex_);
	if (!active_) return {};
	p1_buttons_ = input.buttons;
	stick_x_ = input.x;
	stick_y_ = input.y;
	return FlushInputsLocked();
}

Error De25Model3Loader::ApplyController(std::uint8_t port, std::uint16_t buttons, std::uint64_t deadline_ms)
{
	(void)deadline_ms;
	std::lock_guard<std::mutex> lock(mutex_);
	if (!active_) return {};
	if (port == 0) p1_buttons_ = buttons;
	else if (port == 1) p2_buttons_ = buttons;
	else return {ErrorCode::unsupported_interface, "Model 3 supports controller ports 0 and 1", "input"};
	return FlushInputsLocked();
}

Error De25Model3Loader::StopAndSave(std::uint64_t deadline_ms, Model3Persistence* save_out)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!active_) return {};

	std::uint32_t st = 0;
	Error err = RegRead(FesDe25Model3LoaderStatusOffset, &st);
	if (!err.ok()) {
		active_ = false;
		return err;
	}

	// Read 93C46 EEPROM while guest is running (outside guest_rst).
	if (save_out && (st & FesDe25Model3LoaderStatusRunning)) {
		for (std::uint32_t addr = 0; addr < FesDe25Model3LoaderEepromWords; ++addr) {
			err = RegWrite(FesDe25Model3LoaderEepCtrlOffset, addr);
			if (!err.ok()) return err;
			std::uint32_t val = 0;
			err = RegRead(FesDe25Model3LoaderEepDataOffset, &val);
			if (!err.ok()) return err;
			save_out->eeprom[addr] = static_cast<std::uint16_t>(val & 0xFFFFu);
		}
		save_out->has_eeprom = true;
	}

	err = RegWrite(FesDe25Model3LoaderCmdOffset, FesDe25Model3LoaderCmdStop);
	if (!err.ok()) {
		active_ = false;
		return err;
	}
	for (;;) {
		err = RegRead(FesDe25Model3LoaderStatusOffset, &st);
		if (!err.ok()) {
			active_ = false;
			return err;
		}
		if ((st & FesDe25Model3LoaderStatusRunning) == 0) break;
		if (clock_.NowMs() >= deadline_ms) {
			active_ = false;
			return {ErrorCode::io_failed, "timed out stopping Model 3 guest", "save"};
		}
		std::this_thread::sleep_for(kPollSleep);
	}

	if (save_out) {
		err = ReadBankBytes(FesDe25Model3LoaderBackupRamOffset,
			save_out->backup_ram.data(), save_out->backup_ram.size(), deadline_ms);
		if (err.ok()) save_out->has_backup_ram = true;
	}
	active_ = false;
	return err;
}

Error De25Model3Loader::LoadPersistenceFiles(const std::string& dir, Model3Persistence* out)
{
	if (!out) return {ErrorCode::invalid_request, "null Model 3 persistence output", "save"};
	*out = {};
	if (dir.empty()) return {};
	bool exists = false;
	Error err = ReadFileExact(dir + "/backup_ram.bin", out->backup_ram.data(), out->backup_ram.size(), &exists);
	if (!err.ok()) return err;
	out->has_backup_ram = exists;

	std::array<std::uint8_t, FesDe25Model3LoaderEepromWords * 2> raw{};
	err = ReadFileExact(dir + "/eeprom.bin", raw.data(), raw.size(), &exists);
	if (!err.ok()) return err;
	if (exists) {
		for (std::size_t i = 0; i < FesDe25Model3LoaderEepromWords; ++i) {
			out->eeprom[i] = static_cast<std::uint16_t>(raw[i * 2]) |
				static_cast<std::uint16_t>(static_cast<std::uint16_t>(raw[i * 2 + 1]) << 8);
		}
		out->has_eeprom = true;
	}
	return {};
}

Error De25Model3Loader::SavePersistenceFiles(const std::string& dir, const Model3Persistence& state)
{
	if (dir.empty()) return {};
	Error err = EnsureDirectories(dir);
	if (!err.ok()) return err;
	if (state.has_backup_ram) {
		Error err = WriteFileAtomic(dir + "/backup_ram.bin", state.backup_ram.data(), state.backup_ram.size());
		if (!err.ok()) return err;
	}
	if (state.has_eeprom) {
		std::array<std::uint8_t, FesDe25Model3LoaderEepromWords * 2> raw{};
		for (std::size_t i = 0; i < FesDe25Model3LoaderEepromWords; ++i) {
			raw[i * 2] = static_cast<std::uint8_t>(state.eeprom[i] & 0xFFu);
			raw[i * 2 + 1] = static_cast<std::uint8_t>((state.eeprom[i] >> 8) & 0xFFu);
		}
		Error err = WriteFileAtomic(dir + "/eeprom.bin", raw.data(), raw.size());
		if (!err.ok()) return err;
	}
	return {};
}

} } // namespace mister::native
