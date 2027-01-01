// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/de25_model3_loader.hpp"
#include "native/linux/mmio.hpp"

#include <fcntl.h>
#include <unistd.h>

#include <array>
#include <cassert>
#include <cstdio>
#include <cstring>
#include <map>
#include <string>
#include <vector>

namespace {

using namespace mister;
using namespace mister::native;
using namespace mister::native::generated;

class FakeClock final : public Clock {
public:
	std::uint64_t now = 100;
	std::uint64_t NowMs() const override { return now; }
};

class FakeModel3Bridge final : public Mmio {
public:
	std::uint32_t cursor = 0;
	std::uint32_t status = FesDe25Model3LoaderStatusMemoryReady;
	std::uint32_t bridge_status = FesDe25Model3LoaderBridgeStatusMemoryReady |
		FesDe25Model3LoaderBridgeStatusExecHold;
	std::uint32_t clear_status = 0;
	std::uint32_t sys_p1 = 0xFFFFFFFFu;
	std::uint32_t sys_b1 = 0x000000FFu;
	std::uint32_t adc_lo = 0x80808080u;
	std::uint32_t adc_hi = 0x80808080u;
	std::uint32_t cfg = 0;
	std::uint32_t sec_key = 0;
	bool supports_step15 = true;
	bool supports_step20 = true;
	bool supports_step21 = true;
	bool supports_vrom64 = true;
	bool supports_ski = true;
	bool supports_dsb2 = true;
	bool supports_dsb2_32m = true;
	bool supports_sec5881 = true;
	bool fail_backup_write = false;
	std::uint32_t eep_ctrl = 0;
	std::uint32_t eep_wdata = 0;
	std::array<std::uint16_t, FesDe25Model3LoaderEepromWords> eeprom{};
	std::map<std::uint32_t, std::uint32_t> bank_b;
	std::vector<std::uint32_t> cmds;

	Error Read32(std::uint32_t offset, std::uint32_t* value) override
	{
		switch (offset) {
		case FesDe25Model3LoaderBridgeIdOffset:
			*value = FesDe25Model3LoaderBridgeId;
			return {};
		case FesDe25Model3LoaderAddrOffset:
			*value = cursor;
			return {};
		case FesDe25Model3LoaderBridgeStatusOffset:
			*value = bridge_status;
			return {};
		case FesDe25Model3LoaderDataOffset:
		case FesDe25Model3LoaderDataNoincOffset: {
			if (cursor & FesDe25Model3LoaderRegPageBit) {
				*value = RegRead(cursor & 0xFFu);
			} else {
				auto it = bank_b.find(cursor);
				*value = (it == bank_b.end()) ? 0u : it->second;
				if (offset == FesDe25Model3LoaderDataOffset) cursor += 4u;
			}
			return {};
		}
		default:
			return {ErrorCode::io_failed, "unexpected read offset"};
		}
	}

	Error Write32(std::uint32_t offset, std::uint32_t value) override
	{
		switch (offset) {
		case FesDe25Model3LoaderAddrOffset:
			cursor = value & 0x3FFFFFFCu;
			return {};
		case FesDe25Model3LoaderDataOffset:
		case FesDe25Model3LoaderDataNoincOffset:
			if (cursor & FesDe25Model3LoaderRegPageBit) {
				RegWrite(cursor & 0xFFu, value);
			} else {
				if (fail_backup_write && cursor == FesDe25Model3LoaderBackupRamOffset + 4)
					return {ErrorCode::io_failed, "injected backup write failure"};
				bank_b[cursor] = value;
				if (offset == FesDe25Model3LoaderDataOffset) cursor += 4u;
			}
			return {};
		default:
			return {ErrorCode::io_failed, "unexpected write offset"};
		}
	}

private:
	std::uint32_t RegRead(std::uint32_t r) const
	{
		switch (r) {
		case FesDe25Model3LoaderIdOffset: return FesDe25Model3LoaderId;
		case FesDe25Model3LoaderStatusOffset: return status;
		case FesDe25Model3LoaderClearStatusOffset: return clear_status;
		case FesDe25Model3LoaderInputSysP1Offset: return sys_p1;
		case FesDe25Model3LoaderInputSysB1Offset: return sys_b1;
		case FesDe25Model3LoaderInputAdcLoOffset: return adc_lo;
		case FesDe25Model3LoaderInputAdcHiOffset: return adc_hi;
		case FesDe25Model3LoaderCfgOffset: {
			const std::uint32_t mask = (supports_step15 ? FesDe25Model3LoaderCfgStep15 : 0u) |
				(supports_step20 ? FesDe25Model3LoaderCfgStep20 : 0u) |
				(supports_step21 ? FesDe25Model3LoaderCfgStep21 : 0u) |
				(supports_vrom64 ? FesDe25Model3LoaderCfgVrom64 : 0u) |
				(supports_ski ? FesDe25Model3LoaderCfgSki : 0u) |
				(supports_dsb2 ? FesDe25Model3LoaderCfgDsb2 : 0u) |
				(supports_dsb2_32m ? FesDe25Model3LoaderCfgDsb232m : 0u);
			return cfg & mask;
		}
		case FesDe25Model3LoaderSecKeyOffset:
			return supports_sec5881 ? sec_key : 0u;
		case FesDe25Model3LoaderEepDataOffset: return eeprom[eep_ctrl & 0x3Fu];
		default: return 0;
		}
	}

	void RegWrite(std::uint32_t r, std::uint32_t v)
	{
		switch (r) {
		case FesDe25Model3LoaderCmdOffset:
			cmds.push_back(v);
			if (v == FesDe25Model3LoaderCmdClr) {
				clear_status = FesDe25Model3LoaderClearStatusDone;
			} else if (v == FesDe25Model3LoaderCmdRun) {
				assert((bridge_status & FesDe25Model3LoaderBridgeStatusExecHold) == 0);
				status |= FesDe25Model3LoaderStatusRunning;
				bridge_status |= FesDe25Model3LoaderBridgeStatusRunning;
			} else if (v == FesDe25Model3LoaderCmdStop) {
				status &= ~FesDe25Model3LoaderStatusRunning;
				bridge_status &= ~FesDe25Model3LoaderBridgeStatusRunning;
			}
			break;
		case FesDe25Model3LoaderInputSysP1Offset: sys_p1 = v; break;
		case FesDe25Model3LoaderInputSysB1Offset: sys_b1 = v; break;
		case FesDe25Model3LoaderInputAdcLoOffset: adc_lo = v; break;
		case FesDe25Model3LoaderInputAdcHiOffset: adc_hi = v; break;
		case FesDe25Model3LoaderCfgOffset: {
			const std::uint32_t mask = (supports_step15 ? FesDe25Model3LoaderCfgStep15 : 0u) |
				(supports_step20 ? FesDe25Model3LoaderCfgStep20 : 0u) |
				(supports_step21 ? FesDe25Model3LoaderCfgStep21 : 0u) |
				(supports_vrom64 ? FesDe25Model3LoaderCfgVrom64 : 0u) |
				(supports_ski ? FesDe25Model3LoaderCfgSki : 0u) |
				(supports_dsb2 ? FesDe25Model3LoaderCfgDsb2 : 0u) |
				(supports_dsb2_32m ? FesDe25Model3LoaderCfgDsb232m : 0u);
			cfg = v & mask;
			break;
		}
		case FesDe25Model3LoaderSecKeyOffset:
			if (supports_sec5881) sec_key = v;
			break;
		case FesDe25Model3LoaderEepDataOffset: eep_wdata = v & 0xFFFFu; break;
		case FesDe25Model3LoaderEepCtrlOffset:
			eep_ctrl = v;
			if (v & 0x80000000u) eeprom[v & 0x3Fu] = static_cast<std::uint16_t>(eep_wdata);
			break;
		default: break;
		}
	}
};

void WriteLE32(std::uint8_t* p, std::uint32_t v)
{
	p[0] = static_cast<std::uint8_t>(v & 0xFFu);
	p[1] = static_cast<std::uint8_t>((v >> 8) & 0xFFu);
	p[2] = static_cast<std::uint8_t>((v >> 16) & 0xFFu);
	p[3] = static_cast<std::uint8_t>((v >> 24) & 0xFFu);
}

std::string MakeTempDir()
{
	char tmpl[] = "/tmp/m3-test-XXXXXX";
	char* dir = mkdtemp(tmpl);
	assert(dir != nullptr);
	return std::string(dir);
}

std::string WriteSyntheticStream(const std::string& dir, std::uint32_t mirror = 0x06300000u)
{
	const std::string path = dir + "/game.fesm3";
	std::vector<std::uint8_t> data(FesDe25Model3LoaderStreamHeaderBytes + 16, 0);
	std::memcpy(data.data(), "FESM3R1\0", 8);
	WriteLE32(data.data() + 8, FesDe25Model3LoaderStreamVersion);
	WriteLE32(data.data() + 12, FesDe25Model3LoaderInputModeBass);
	WriteLE32(data.data() + 16, 0x01FFCFFFu);
	WriteLE32(data.data() + 20, 0x000000FFu);
	WriteLE32(data.data() + 24, 0x00008080u);
	WriteLE32(data.data() + 28, 0x80808080u);
	WriteLE32(data.data() + 32, 1u);
	// Region 0: 16 bytes at 0x06200000 plus a configurable mirror.
	WriteLE32(data.data() + 64, 0x06200000u);
	WriteLE32(data.data() + 68, 16u);
	WriteLE32(data.data() + 72, mirror);
	WriteLE32(data.data() + 76, 0u);
	for (std::uint32_t i = 0; i < 4; ++i) {
		WriteLE32(data.data() + FesDe25Model3LoaderStreamHeaderBytes + i * 4, 0xA0B0C000u + i);
	}
	const int fd = open(path.c_str(), O_WRONLY | O_CREAT | O_TRUNC, 0600);
	assert(fd >= 0);
	assert(write(fd, data.data(), data.size()) == static_cast<ssize_t>(data.size()));
	close(fd);
	return path;
}

} // namespace

int main()
{
	// 1. Header validation rejects bad magic & overlapping mirror.
	{
		std::array<std::uint8_t, FesDe25Model3LoaderStreamHeaderBytes> bad{};
		Model3Header h;
		assert(!De25Model3Image::ParseHeader(bad.data(), bad.size(), &h).ok());

		std::memcpy(bad.data(), "FESM3R1\0", 8);
		WriteLE32(bad.data() + 8, FesDe25Model3LoaderStreamVersion);
		WriteLE32(bad.data() + 12, FesDe25Model3LoaderInputModeVf3);
		WriteLE32(bad.data() + 32, 1u);
		WriteLE32(bad.data() + 64, 0x01000000u);
		WriteLE32(bad.data() + 68, 0x100u);
		WriteLE32(bad.data() + 72, 0x01000080u); // overlaps
		assert(!De25Model3Image::ParseHeader(bad.data(), bad.size(), &h).ok());
	}

	// 2. Input encoding for VF3 and Bass Fishing.
	{
		const auto vf3 = EncodeModel3Input(
			FesDe25Model3LoaderInputModeVf3, 0xFFFFFFFFu, 0x80808080u, 0x80808080u,
			0x80u | 0x40u | 0x10u | 0x01u, 0x20u, 0, 0);
		assert((vf3.sys_p1 & 0xFFu) == 0xEEu);         // Start1 + Coin1 low
		assert(((vf3.sys_p1 >> 8) & 0xFFu) == 0xDEu);  // P1 Up(b5) + P(b0) low
		assert(((vf3.sys_p1 >> 16) & 0xFFu) == 0xFDu); // P2 K(b1) low
		assert(((vf3.sys_p1 >> 24) & 0xFFu) == 0xFFu); // DSW preserved

		const auto bass_idle = EncodeModel3Input(
			FesDe25Model3LoaderInputModeBass, 0x01FFCFFFu, 0x00008080u, 0x80808080u,
			0, 0, 0, 0);
		assert(bass_idle.sys_p1 == 0x01FFCFFFu);
		assert(bass_idle.adc_lo == 0x00008080u);
		assert(bass_idle.adc_hi == 0x80808080u);

		const auto bass = EncodeModel3Input(
			FesDe25Model3LoaderInputModeBass, 0x01FFCFFFu, 0x00008080u, 0x80808080u,
			0x80u | 0x40u | 0x10u | 0x20u | kModel3InputR | kModel3InputL, 0, 127, -128);
		assert((bass.sys_p1 & 0xFFu) == 0xEEu);        // Start1 + Coin1 low
		assert(((bass.sys_p1 >> 8) & 0xFFu) == 0xFFu); // Cast(b4) + Select(b5) active-HIGH
		assert(((bass.sys_p1 >> 24) & 0xFFu) == 0x01u);// DSW=0x01 preserved
		assert((bass.adc_lo & 0xFFu) == 0u);           // ch0 = Rod Y (-128 -> 0)
		assert(((bass.adc_lo >> 8) & 0xFFu) == 255u);  // ch1 = Rod X (+127 -> 255)
		assert(((bass.adc_lo >> 16) & 0xFFu) == 255u); // ch2 = Tension (L -> 0xFF)
		assert(((bass.adc_lo >> 24) & 0xFFu) == 255u); // ch3 = Reel fast (R -> 0xFF)
		assert((bass.adc_hi & 0xFFu) == 0u);           // ch4 = Stick Y (-128 -> 0)
		assert(((bass.adc_hi >> 8) & 0xFFu) == 255u);  // ch5 = Stick X (+127 -> 255)

		// D-pad fallback when analog stick is centered + X = medium reel speed.
		const auto bass_dpad = EncodeModel3Input(
			FesDe25Model3LoaderInputModeBass, 0x01FFCFFFu, 0x00008080u, 0x80808080u,
			0x01u | 0x08u | kModel3InputX, 0, 0, 0); // Up + Right + X
		assert((bass_dpad.adc_lo & 0xFFu) == 0u);           // ch0 = Rod Y (Up -> 0)
		assert(((bass_dpad.adc_lo >> 8) & 0xFFu) == 255u);  // ch1 = Rod X (Right -> 255)
		assert(((bass_dpad.adc_lo >> 16) & 0xFFu) == 0u);   // ch2 = Tension idle
		assert(((bass_dpad.adc_lo >> 24) & 0xFFu) == 0x80u);// ch3 = Reel mid (X -> 0x80)
		assert((bass_dpad.adc_hi & 0xFFu) == 0u);           // ch4 = Stick Y (Up -> 0)
		assert(((bass_dpad.adc_hi >> 8) & 0xFFu) == 255u);  // ch5 = Stick X (Right -> 255)

		// Upright Bass (getbassur): active-LOW Cast(b0) / Select(b1).
		const auto bass_ur = EncodeModel3Input(
			FesDe25Model3LoaderInputModeBassUpright, 0x01FFFFFFu, 0x00008080u, 0x80808080u,
			0x10u | 0x20u | 0x02u | 0x04u | kModel3InputY, 0, 0, 0); // A + B + Down + Left + Y
		assert(((bass_ur.sys_p1 >> 8) & 0xFFu) == 0xFCu);    // b0 & b1 low
		assert((bass_ur.adc_lo & 0xFFu) == 255u);            // ch0 = Rod Y (Down -> 255)
		assert(((bass_ur.adc_lo >> 8) & 0xFFu) == 0u);       // ch1 = Rod X (Left -> 0)
		assert(((bass_ur.adc_lo >> 16) & 0xFFu) == 255u);    // ch2 = Tension (Y -> 0xFF)
		assert(((bass_ur.adc_lo >> 24) & 0xFFu) == 0u);      // ch3 = Reel idle
		assert((bass_ur.adc_hi & 0xFFu) == 255u);            // ch4 = Stick Y (Down -> 255)
		assert(((bass_ur.adc_hi >> 8) & 0xFFu) == 0u);       // ch5 = Stick X (Left -> 0)

		// Soccer (Virtua Striker 2): A=Short Pass(b2), B=Shoot(b1), X=Long Pass(b0).
		const auto soc = EncodeModel3Input(
			FesDe25Model3LoaderInputModeSoccer, 0xFFFFFFFFu, 0x80808080u, 0x80808080u,
			0x80u | 0x40u | 0x10u | 0x20u | kModel3InputX | 0x08u, 0x20u, 0, 0);
		assert((soc.sys_p1 & 0xFFu) == 0xEEu);         // Start1 + Coin1 low
		assert(((soc.sys_p1 >> 8) & 0xFFu) == 0xB8u);  // Right(b6) + Short(b2) + Shoot(b1) + Long(b0) low
		assert(((soc.sys_p1 >> 16) & 0xFFu) == 0xFDu); // P2 Shoot(b1) low
		assert(((soc.sys_p1 >> 24) & 0xFFu) == 0xFFu); // DSW preserved
	}

	// 2b. Stepping header validation and CFG 0xA8 latch / Step 1.5 refusal.
	{
		std::array<std::uint8_t, FesDe25Model3LoaderStreamHeaderBytes> hdr{};
		std::memcpy(hdr.data(), "FESM3R1\0", 8);
		WriteLE32(hdr.data() + 8, FesDe25Model3LoaderStreamVersion);
		WriteLE32(hdr.data() + 12, FesDe25Model3LoaderInputModeSoccer);
		WriteLE32(hdr.data() + 32, 1u);
		WriteLE32(hdr.data() + 36, FesDe25Model3LoaderStepping15);
		WriteLE32(hdr.data() + 64, 0x06200000u);
		WriteLE32(hdr.data() + 68, 16u);
		Model3Header h;
		assert(De25Model3Image::ParseHeader(hdr.data(), hdr.size(), &h).ok());
		assert(h.stepping == FesDe25Model3LoaderStepping15);
		assert(h.input_mode == FesDe25Model3LoaderInputModeSoccer);

		WriteLE32(hdr.data() + 36, FesDe25Model3LoaderStepping20);
		assert(De25Model3Image::ParseHeader(hdr.data(), hdr.size(), &h).ok());
		assert(h.stepping == FesDe25Model3LoaderStepping20);

		WriteLE32(hdr.data() + 36, FesDe25Model3LoaderStepping21);
		WriteLE32(hdr.data() + 40, 0x29222AC8u);
		assert(De25Model3Image::ParseHeader(hdr.data(), hdr.size(), &h).ok());
		assert(h.stepping == FesDe25Model3LoaderStepping21);
		assert(h.encryption_key == 0x29222AC8u);

		hdr[44] = 1u;
		assert(!De25Model3Image::ParseHeader(hdr.data(), hdr.size(), &h).ok());
		hdr[44] = 0u;
		WriteLE32(hdr.data() + 40, 0u);

		WriteLE32(hdr.data() + 36, 4u);
		assert(!De25Model3Image::ParseHeader(hdr.data(), hdr.size(), &h).ok());

		// Step 1.5 stream against core supporting 0xA8 succeeds and latches bit 0.
		const std::string s15_dir = MakeTempDir();
		const std::string s15_path = s15_dir + "/vs215.fesm3";
		std::vector<std::uint8_t> s15(FesDe25Model3LoaderStreamHeaderBytes + 16, 0);
		std::memcpy(s15.data(), hdr.data(), FesDe25Model3LoaderStreamHeaderBytes);
		WriteLE32(s15.data() + 36, FesDe25Model3LoaderStepping15);
		const int fd = open(s15_path.c_str(), O_WRONLY | O_CREAT | O_TRUNC, 0600);
		assert(fd >= 0);
		assert(write(fd, s15.data(), s15.size()) == static_cast<ssize_t>(s15.size()));
		close(fd);
		De25Model3Image s15_img;
		assert(s15_img.Open(s15_path).ok());

		FakeModel3Bridge bridge_ok;
		FakeClock clock;
		De25Model3Loader loader_ok(bridge_ok, clock);
		assert(loader_ok.LoadImage(s15_img, 500).ok());
		assert(bridge_ok.cfg == FesDe25Model3LoaderCfgStep15);

		// Step 1.5 stream against Step 1.0-only core (CFG reads back 0) fails cleanly.
		FakeModel3Bridge bridge_old;
		bridge_old.supports_step15 = false;
		bridge_old.supports_step20 = false;
		De25Model3Loader loader_old(bridge_old, clock);
		assert(!loader_old.LoadImage(s15_img, 500).ok());

		// Step 2.0 stream against Step 2.0-capable core latches bit 1; Step 1.5-only core fails cleanly.
		const std::string s20_path = s15_dir + "/vs2.fesm3";
		std::vector<std::uint8_t> s20(s15);
		WriteLE32(s20.data() + 36, FesDe25Model3LoaderStepping20);
		const int fd20 = open(s20_path.c_str(), O_WRONLY | O_CREAT | O_TRUNC, 0600);
		assert(fd20 >= 0);
		assert(write(fd20, s20.data(), s20.size()) == static_cast<ssize_t>(s20.size()));
		close(fd20);
		De25Model3Image s20_img;
		assert(s20_img.Open(s20_path).ok());
		assert(loader_ok.LoadImage(s20_img, 500).ok());
		assert(bridge_ok.cfg == FesDe25Model3LoaderCfgStep20);
		FakeModel3Bridge bridge_s15_only;
		bridge_s15_only.supports_step20 = false;
		De25Model3Loader loader_s15_only(bridge_s15_only, clock);
		assert(!loader_s15_only.LoadImage(s20_img, 500).ok());

		// Step 2.1 + 315-5881 security key latch, Security RAM clear, refusal, and key clear.
		const std::string s21_path = s15_dir + "/vs2v991.fesm3";
		std::vector<std::uint8_t> s21(s15);
		WriteLE32(s21.data() + 36, FesDe25Model3LoaderStepping21);
		WriteLE32(s21.data() + 40, 0x29234E96u);
		const int fd21 = open(s21_path.c_str(), O_WRONLY | O_CREAT | O_TRUNC, 0600);
		assert(fd21 >= 0);
		assert(write(fd21, s21.data(), s21.size()) == static_cast<ssize_t>(s21.size()));
		close(fd21);
		De25Model3Image s21_img;
		assert(s21_img.Open(s21_path).ok());

		// Populate Backup RAM, Security RAM, and sentinel past Security RAM.
		constexpr auto sec_base = FesDe25Model3LoaderSecurityRamOffset;
		constexpr auto sec_size = FesDe25Model3LoaderSecurityRamBytes;
		bridge_ok.bank_b[FesDe25Model3LoaderBackupRamOffset] = 0x13579BDFu;
		bridge_ok.bank_b[sec_base] = 0xDEADBEEFu;
		bridge_ok.bank_b[sec_base + sec_size - 4] = 0xCAFEBABEu;
		bridge_ok.bank_b[sec_base + sec_size] = 0x55AA55AAu;
		Model3Persistence s21_save;
		s21_save.has_backup_ram = true;
		s21_save.backup_ram[0] = 0x42u;
		assert(loader_ok.LoadImage(s21_img, 500, &s21_save).ok());
		assert(bridge_ok.cfg == FesDe25Model3LoaderCfgStep21);
		assert(bridge_ok.sec_key == 0x29234E96u);
		assert((bridge_ok.bank_b.at(FesDe25Model3LoaderBackupRamOffset) & 0xFFu) == 0x42u);
		for (std::uint32_t off = 0; off < sec_size; off += 4)
			assert(bridge_ok.bank_b.at(sec_base + off) == 0u);
		assert(bridge_ok.bank_b.at(sec_base + sec_size) == 0x55AA55AAu);

		// Missing Step 2.1 support refused.
		FakeModel3Bridge bridge_no_s21;
		bridge_no_s21.supports_step21 = false;
		De25Model3Loader loader_no_s21(bridge_no_s21, clock);
		const Error err_s21 = loader_no_s21.LoadImage(s21_img, 500);
		assert(!err_s21.ok() && err_s21.message.find("Step 2.1") != std::string::npos);

		// Missing 315-5881 security board support refused.
		FakeModel3Bridge bridge_no_sec;
		bridge_no_sec.supports_sec5881 = false;
		De25Model3Loader loader_no_sec(bridge_no_sec, clock);
		const Error err_sec = loader_no_sec.LoadImage(s21_img, 500);
		assert(!err_sec.ok() && err_sec.message.find("315-5881") != std::string::npos);

		// Unencrypted reload clears SEC_KEY back to 0.
		assert(loader_ok.LoadImage(s20_img, 500).ok());
		assert(bridge_ok.cfg == FesDe25Model3LoaderCfgStep20);
		assert(bridge_ok.sec_key == 0u);

		unlink(s21_path.c_str());
		unlink(s20_path.c_str());
		unlink(s15_path.c_str());
		rmdir(s15_dir.c_str());
	}

	// 3. Full LoadImage -> StartGuest -> Input -> StopAndSave -> Persistence round-trip.
	{
		const std::string dir = MakeTempDir();
		const std::string img_path = WriteSyntheticStream(dir);
		De25Model3Image img;
		assert(img.Open(img_path).ok());

		FakeModel3Bridge bridge;
		FakeClock clock;
		De25Model3Loader loader(bridge, clock);

		Model3Persistence initial;
		initial.has_backup_ram = true;
		initial.backup_ram[0] = 0x5Au;
		initial.backup_ram[initial.backup_ram.size() - 1] = 0xA5u;
		initial.has_eeprom = true;
		initial.eeprom[0] = 0x1234u;
		initial.eeprom[63] = 0xBEEFu;

		assert(loader.LoadImage(img, 500, &initial).ok());
		// Mirror region written identically.
		assert(bridge.bank_b[0x06200000u] == 0xA0B0C000u);
		assert(bridge.bank_b[0x0620000Cu] == 0xA0B0C003u);
		assert(bridge.bank_b[0x06300000u] == 0xA0B0C000u);
		assert(bridge.bank_b[0x0630000Cu] == 0xA0B0C003u);
		// Backup RAM restored.
		assert((bridge.bank_b[FesDe25Model3LoaderBackupRamOffset] & 0xFFu) == 0x5Au);
		// Defaults seeded from header.
		assert(bridge.sys_p1 == 0x01FFCFFFu);
		assert(bridge.adc_lo == 0x00008080u);

		// Simulate FesGpCoreDriver::Start releasing exec_hold, then StartGuest.
		bridge.bridge_status &= ~FesDe25Model3LoaderBridgeStatusExecHold;
		assert(loader.StartGuest(500, &initial).ok());
		assert(loader.active());
		assert((bridge.status & FesDe25Model3LoaderStatusRunning) != 0);
		assert(bridge.eeprom[0] == 0x1234u);
		assert(bridge.eeprom[63] == 0xBEEFu);

		// Live input update.
		InputSnapshot snap;
		snap.buttons = 0x10u;
		snap.x = 64;
		snap.y = -64;
		assert(loader.ApplyInputSnapshot(snap, 500).ok());
		assert(((bridge.sys_p1 >> 8) & 0xFFu) == 0xDFu);  // Cast(b4) active-HIGH over 0xCF
		assert((bridge.adc_lo & 0xFFu) == 64u);           // ch0 = Rod Y (-64 -> 64)
		assert(((bridge.adc_lo >> 8) & 0xFFu) == 192u);   // ch1 = Rod X (+64 -> 192)
		assert((bridge.adc_hi & 0xFFu) == 64u);           // ch4 = Stick Y (-64 -> 64)
		assert(((bridge.adc_hi >> 8) & 0xFFu) == 192u);   // ch5 = Stick X (+64 -> 192)

		// Mutate EEPROM and Backup RAM as guest would, then StopAndSave.
		bridge.eeprom[1] = 0x5678u;
		bridge.bank_b[FesDe25Model3LoaderBackupRamOffset + 4] = 0xCAFEBABEu;
		Model3Persistence saved;
		assert(loader.StopAndSave(500, &saved).ok());
		assert(!loader.active());
		assert((bridge.status & FesDe25Model3LoaderStatusRunning) == 0);
		assert(saved.has_eeprom && saved.eeprom[1] == 0x5678u && saved.eeprom[63] == 0xBEEFu);
		assert(saved.has_backup_ram && saved.backup_ram[0] == 0x5Au && saved.backup_ram[4] == 0xBEu);

		const std::string save_dir = dir + "/nested/fes.model3/game1";
		assert(De25Model3Loader::SavePersistenceFiles(save_dir, saved).ok());
		Model3Persistence reloaded;
		assert(De25Model3Loader::LoadPersistenceFiles(save_dir, &reloaded).ok());
		assert(reloaded.has_eeprom && reloaded.eeprom[1] == 0x5678u);
		assert(reloaded.has_backup_ram && reloaded.backup_ram[0] == 0x5Au && reloaded.backup_ram[4] == 0xBEu);

		unlink(img_path.c_str());
		unlink((save_dir + "/eeprom.bin").c_str());
		unlink((save_dir + "/backup_ram.bin").c_str());
		rmdir(save_dir.c_str());
		rmdir((dir + "/nested/fes.model3").c_str());
		rmdir((dir + "/nested").c_str());
		rmdir(dir.c_str());

		// The hardware clear preserves Backup RAM across games. With no
		// save, a new launch must overwrite every word before RUN!.
		constexpr auto base = FesDe25Model3LoaderBackupRamOffset;
		constexpr auto size = FesDe25Model3LoaderBackupRamBytes;
		bridge.bank_b[base - 4] = 0x11223344u;
		bridge.bank_b[base + size] = 0x55667788u;
		bridge.bridge_status |= FesDe25Model3LoaderBridgeStatusExecHold;
		for (std::uint32_t off = 0; off < size; off += 4)
			bridge.bank_b[base + off] = 0xDEADBEEFu;
		assert(loader.LoadImage(img, 500).ok());
		assert(!loader.active());
		for (std::uint32_t off = 0; off < size; off += 4)
			assert(bridge.bank_b.at(base + off) == 0);
		assert(bridge.bank_b.at(base - 4) == 0x11223344u);
		assert(bridge.bank_b.at(base + size) == 0x55667788u);

		// An EEPROM-only save must not import stale RAM from either
		// the previous guest or the unused bytes in the save object.
		bridge.bank_b[base + size - 4] = 0x76543210u;
		Model3Persistence eeprom_only;
		eeprom_only.has_eeprom = true;
		eeprom_only.eeprom[0] = 0x4321u;
		eeprom_only.backup_ram.fill(0xABu);
		assert(loader.LoadImage(img, 500, &eeprom_only).ok());
		bridge.bridge_status &= ~FesDe25Model3LoaderBridgeStatusExecHold;
		assert(loader.StartGuest(500, &eeprom_only).ok());
		Model3Persistence blank;
		assert(loader.StopAndSave(500, &blank).ok());
		assert(blank.has_eeprom && blank.eeprom[0] == 0x4321u);
		assert(blank.has_backup_ram);
		for (auto byte : blank.backup_ram) assert(byte == 0);

		// A partial clear must fail the load. The first game's saved
		// image can still be restored intact on a subsequent load.
		bridge.bridge_status |= FesDe25Model3LoaderBridgeStatusExecHold;
		bridge.fail_backup_write = true;
		assert(!loader.LoadImage(img, 500).ok());
		assert(!loader.active() && !(bridge.status & FesDe25Model3LoaderStatusRunning));
		bridge.fail_backup_write = false;
		assert(loader.LoadImage(img, 500, &reloaded).ok());
		bridge.bridge_status &= ~FesDe25Model3LoaderBridgeStatusExecHold;
		assert(loader.StartGuest(500, &reloaded).ok());
		Model3Persistence restored;
		assert(loader.StopAndSave(500, &restored).ok());
		assert(restored.backup_ram == saved.backup_ram && restored.eeprom == saved.eeprom);
	}

	// 4. An image may seed part of Backup RAM. Only a save overrides it.
	{
		constexpr auto base = FesDe25Model3LoaderBackupRamOffset;
		const std::string dir = MakeTempDir();
		const std::string path = WriteSyntheticStream(dir, base + 4);
		De25Model3Image img;
		assert(img.Open(path).ok());
		FakeModel3Bridge bridge;
		FakeClock clock;
		De25Model3Loader loader(bridge, clock);
		bridge.bank_b[base] = 0xFFFFFFFFu;
		assert(loader.LoadImage(img, 500).ok());
		assert(bridge.bank_b.at(base) == 0);
		assert(bridge.bank_b.at(base + 4) == 0xA0B0C000u);
		assert(bridge.bank_b.at(base + 16) == 0xA0B0C003u);
		Model3Persistence saved;
		saved.has_backup_ram = true;
		saved.backup_ram[4] = 0x5Au;
		assert(loader.LoadImage(img, 500, &saved).ok());
		assert(bridge.bank_b.at(base + 4) == 0x5Au && bridge.bank_b.at(base + 16) == 0);
		unlink(path.c_str());
		rmdir(dir.c_str());
	}

	// 5. Vehicle input modes (Shift4 and ShiftUpDown) header validation, encoding, and sticky gears.
	{
		std::array<std::uint8_t, FesDe25Model3LoaderStreamHeaderBytes> hdr{};
		std::memcpy(hdr.data(), "FESM3R1\0", 8);
		WriteLE32(hdr.data() + 8, FesDe25Model3LoaderStreamVersion);
		WriteLE32(hdr.data() + 12, FesDe25Model3LoaderInputModeVehicleShift4);
		WriteLE32(hdr.data() + 16, 0xFFFFAFFFu);
		WriteLE32(hdr.data() + 20, 0x000000FFu);
		WriteLE32(hdr.data() + 24, 0x00000080u);
		WriteLE32(hdr.data() + 28, 0x80808080u);
		WriteLE32(hdr.data() + 32, 1u);
		WriteLE32(hdr.data() + 36, FesDe25Model3LoaderStepping15);
		WriteLE32(hdr.data() + 64, 0x06200000u);
		WriteLE32(hdr.data() + 68, 16u);
		Model3Header h;
		assert(De25Model3Image::ParseHeader(hdr.data(), hdr.size(), &h).ok());
		assert(h.input_mode == FesDe25Model3LoaderInputModeVehicleShift4);

		WriteLE32(hdr.data() + 12, FesDe25Model3LoaderInputModeVehicleShiftUpDown);
		WriteLE32(hdr.data() + 16, 0xFFFFFFFFu);
		assert(De25Model3Image::ParseHeader(hdr.data(), hdr.size(), &h).ok());
		assert(h.input_mode == FesDe25Model3LoaderInputModeVehicleShiftUpDown);

		WriteLE32(hdr.data() + 12, FesDe25Model3LoaderInputModeAnalogGun);
		WriteLE32(hdr.data() + 16, 0xFFFFFFFFu);
		WriteLE32(hdr.data() + 24, 0x80808080u);
		assert(De25Model3Image::ParseHeader(hdr.data(), hdr.size(), &h).ok());
		assert(h.input_mode == FesDe25Model3LoaderInputModeAnalogGun);

		WriteLE32(hdr.data() + 12, 13u);
		assert(!De25Model3Image::ParseHeader(hdr.data(), hdr.size(), &h).ok());

		// Pure encoding: VehicleShift4 idle + gears 0..4 + pedals/steering/VR1..VR4.
		const auto v4_idle = EncodeModel3Input(
			FesDe25Model3LoaderInputModeVehicleShift4, 0xFFFFAFFFu, 0x00000080u, 0x80808080u,
			0, 0, 0, 0, 1);
		assert((v4_idle.sys_p1 & 0xFFu) == 0xFFu);
		assert(((v4_idle.sys_p1 >> 8) & 0xFFu) == 0xAFu);  // Gear 1
		assert(((v4_idle.sys_p1 >> 24) & 0xFFu) == 0xFFu); // DSW preserved
		assert(v4_idle.adc_lo == 0x00000080u);

		const std::uint8_t want_gear_p1[5] = {0xFFu, 0xAFu, 0x9Fu, 0xEFu, 0xDFu};
		for (std::uint8_t g = 0; g <= 4; ++g) {
			const auto w = EncodeModel3Input(
				FesDe25Model3LoaderInputModeVehicleShift4, 0x5AA5AFFFu, 0x00000080u, 0x80808080u,
				0, 0, 0, 0, g);
			assert(((w.sys_p1 >> 8) & 0xFFu) == want_gear_p1[g]);
			assert(((w.sys_p1 >> 24) & 0xFFu) == 0x5Au); // arbitrary DSW preserved
		}

		const auto v4_drive = EncodeModel3Input(
			FesDe25Model3LoaderInputModeVehicleShift4, 0xFFFFAFFFu, 0x00000080u, 0x80808080u,
			0x80u | 0x40u | 0x10u | 0x20u | kModel3InputX | kModel3InputY, 0x10u | 0x20u, -64, 0, 3);
		assert((v4_drive.sys_p1 & 0xFFu) == 0xEEu);         // Start1 + Coin1 low
		assert(((v4_drive.sys_p1 >> 8) & 0xFFu) == 0xE0u);  // Gear 3 (0xEF) & VR1..VR4 (~0x0F)
		assert((v4_drive.adc_lo & 0xFFu) == 64u);           // Steer (-64 -> 64)
		assert(((v4_drive.adc_lo >> 8) & 0xFFu) == 255u);   // Accel (A)
		assert(((v4_drive.adc_lo >> 16) & 0xFFu) == 255u);  // Brake (B)
		assert(((v4_drive.adc_lo >> 24) & 0xFFu) == 0u);    // ch3 preserved

		const auto v4_dpad = EncodeModel3Input(
			FesDe25Model3LoaderInputModeVehicleShift4, 0xFFFFAFFFu, 0x00000080u, 0x80808080u,
			0x04u, 0, 0, -64, 2); // Left + analog accel
		assert((v4_dpad.adc_lo & 0xFFu) == 0u);
		assert(((v4_dpad.adc_lo >> 8) & 0xFFu) == 128u);
		assert(((v4_dpad.adc_lo >> 16) & 0xFFu) == 0u);
		assert(((v4_dpad.sys_p1 >> 8) & 0xFFu) == 0x9Fu);

		// Pure encoding: VehicleShiftUpDown momentary Up/Down.
		const auto vud_idle = EncodeModel3Input(
			FesDe25Model3LoaderInputModeVehicleShiftUpDown, 0xFFFFFFFFu, 0x00000080u, 0x80808080u,
			0, 0, 0, 0);
		assert(((vud_idle.sys_p1 >> 8) & 0xFFu) == 0xFFu);
		const auto vud_up = EncodeModel3Input(
			FesDe25Model3LoaderInputModeVehicleShiftUpDown, 0xFFFFFFFFu, 0x00000080u, 0x80808080u,
			kModel3InputR, 0, 0, 0);
		assert(((vud_up.sys_p1 >> 8) & 0xFFu) == 0xAFu);
		const auto vud_dn = EncodeModel3Input(
			FesDe25Model3LoaderInputModeVehicleShiftUpDown, 0xFFFFFFFFu, 0x00000080u, 0x80808080u,
			0x02u, 0, 0, 0); // D-pad Down
		assert(((vud_dn.sys_p1 >> 8) & 0xFFu) == 0x9Fu);

		// Stateful sticky 4-speed gear shifting via De25Model3Loader.
		const std::string vdir = MakeTempDir();
		const std::string vpath = vdir + "/scud.fesm3";
		std::vector<std::uint8_t> vimg_bytes(FesDe25Model3LoaderStreamHeaderBytes + 16, 0);
		std::memcpy(vimg_bytes.data(), hdr.data(), FesDe25Model3LoaderStreamHeaderBytes);
		WriteLE32(vimg_bytes.data() + 12, FesDe25Model3LoaderInputModeVehicleShift4);
		WriteLE32(vimg_bytes.data() + 16, 0xFFFFAFFFu);
		const int fd = open(vpath.c_str(), O_WRONLY | O_CREAT | O_TRUNC, 0600);
		assert(fd >= 0);
		assert(write(fd, vimg_bytes.data(), vimg_bytes.size()) == static_cast<ssize_t>(vimg_bytes.size()));
		close(fd);

		De25Model3Image vimg;
		assert(vimg.Open(vpath).ok());
		FakeModel3Bridge bridge;
		FakeClock clock;
		De25Model3Loader loader(bridge, clock);
		assert(loader.LoadImage(vimg, 500).ok());
		bridge.bridge_status &= ~FesDe25Model3LoaderBridgeStatusExecHold;
		assert(loader.StartGuest(500).ok());

		auto p1_byte = [&]() { return (bridge.sys_p1 >> 8) & 0xFFu; };
		assert(p1_byte() == 0xAFu); // Gear 1
		assert(loader.ApplyController(0, kModel3InputR, 500).ok());
		assert(p1_byte() == 0x9Fu); // Gear 2
		assert(loader.ApplyController(0, kModel3InputR, 500).ok());
		assert(p1_byte() == 0x9Fu); // Held R does not double-shift
		assert(loader.ApplyController(0, 0, 500).ok());
		assert(p1_byte() == 0x9Fu); // Sticky Gear 2
		assert(loader.ApplyController(0, 0x01u, 500).ok());
		assert(p1_byte() == 0xEFu); // Gear 3 via D-pad Up
		assert(loader.ApplyController(0, 0, 500).ok());
		assert(loader.ApplyController(0, kModel3InputR, 500).ok());
		assert(p1_byte() == 0xDFu); // Gear 4
		assert(loader.ApplyController(0, 0, 500).ok());
		assert(loader.ApplyController(0, kModel3InputR, 500).ok());
		assert(p1_byte() == 0xDFu); // Clamped at Gear 4
		assert(loader.ApplyController(0, 0, 500).ok());
		assert(loader.ApplyController(0, kModel3InputL, 500).ok());
		assert(p1_byte() == 0xEFu); // Gear 3
		assert(loader.ApplyController(0, 0, 500).ok());
		assert(loader.ApplyController(0, 0x02u, 500).ok());
		assert(p1_byte() == 0x9Fu); // Gear 2 via D-pad Down
		assert(loader.ApplyController(0, 0, 500).ok());
		assert(loader.ApplyController(0, kModel3InputL, 500).ok());
		assert(p1_byte() == 0xAFu); // Gear 1
		assert(loader.ApplyController(0, 0, 500).ok());
		assert(loader.ApplyController(0, kModel3InputL, 500).ok());
		assert(p1_byte() == 0xAFu); // Clamped at Gear 1
		assert(loader.ApplyController(0, kModel3InputL | kModel3InputR, 500).ok());
		assert(p1_byte() == 0xFFu); // Neutral chord
		assert(loader.ApplyController(0, 0, 500).ok());
		assert(p1_byte() == 0xFFu); // Sticky Neutral
		assert(loader.ApplyController(0, kModel3InputR, 500).ok());
		assert(p1_byte() == 0xAFu); // Shift Up from Neutral -> Gear 1

		// Reload resets sticky gear back to Gear 1.
		bridge.bridge_status |= FesDe25Model3LoaderBridgeStatusExecHold;
		assert(loader.LoadImage(vimg, 500).ok());
		assert(p1_byte() == 0xAFu);
		unlink(vpath.c_str());
		rmdir(vdir.c_str());
	}

	// 6. Analog gun input mode (The Lost World): P1/P2 coin/start/trigger/reload and 4-axis ADC.
	{
		const auto gun_idle = EncodeModel3Input(
			FesDe25Model3LoaderInputModeAnalogGun, 0x5AFFFFFFu, 0x80808080u, 0x80808080u,
			0, 0, 0, 0);
		assert(gun_idle.sys_p1 == 0x5AFFFFFFu);
		assert(gun_idle.adc_lo == 0x80808080u);

		const auto gun_stick = EncodeModel3Input(
			FesDe25Model3LoaderInputModeAnalogGun, 0x5AFFFFFFu, 0x80808080u, 0x80808080u,
			0x80u | 0x40u | 0x10u | 0x20u, 0x40u | 0x80u | kModel3InputR | kModel3InputL | 0x04u | 0x02u,
			-64, 64);
		assert((gun_stick.sys_p1 & 0xFFu) == 0xCCu);         // Coin1/2 + Start1/2 low
		assert(((gun_stick.sys_p1 >> 8) & 0xFFu) == 0xFCu);  // P1 Shoot(b0) + Reload(b1) low
		assert(((gun_stick.sys_p1 >> 16) & 0xFFu) == 0xFCu); // P2 Shoot(b0) + Reload(b1) low
		assert(((gun_stick.sys_p1 >> 24) & 0xFFu) == 0x5Au); // DSW preserved
		assert((gun_stick.adc_lo & 0xFFu) == 64u);           // P1 X (-64 -> 64)
		assert(((gun_stick.adc_lo >> 8) & 0xFFu) == 192u);   // P1 Y (+64 -> 192)
		assert(((gun_stick.adc_lo >> 16) & 0xFFu) == 0u);    // P2 X (Left -> 0)
		assert(((gun_stick.adc_lo >> 24) & 0xFFu) == 255u);  // P2 Y (Down -> 255)

		const auto gun_dpad = EncodeModel3Input(
			FesDe25Model3LoaderInputModeAnalogGun, 0xFFFFFFFFu, 0x80808080u, 0x80808080u,
			0x08u | 0x01u | kModel3InputR, 0x08u | 0x01u, 0, 0);
		assert(((gun_dpad.sys_p1 >> 8) & 0xFFu) == 0xFEu);   // P1 R -> Shoot(b0)
		assert((gun_dpad.adc_lo & 0xFFu) == 255u);           // P1 X (Right -> 255)
		assert(((gun_dpad.adc_lo >> 8) & 0xFFu) == 0u);      // P1 Y (Up -> 0)
		assert(((gun_dpad.adc_lo >> 16) & 0xFFu) == 255u);   // P2 X (Right -> 255)
		assert(((gun_dpad.adc_lo >> 24) & 0xFFu) == 0u);     // P2 Y (Up -> 0)
	}

	// 7. Standard analog gun, Harley, TwinStick, Ski, MagTruck + upper VROM window & CFG negotiation.
	{
		// AnalogGunStd (Ocean Hunter, L.A. Machineguns): ch0=P1X, ch1=P2X, ch2=P1Y(up=255), ch3=P2Y(up=255)
		const auto ags = EncodeModel3Input(
			FesDe25Model3LoaderInputModeAnalogGunStd, 0x7FFFFFFFu, 0x80808080u, 0x80808080u,
			0x04u | 0x01u | 0x10u, 0x08u | 0x02u | 0x20u, 0, 0);
		assert(((ags.sys_p1 >> 8) & 0xFFu) == 0xFEu);
		assert(((ags.sys_p1 >> 16) & 0xFFu) == 0xFDu);
		assert(((ags.sys_p1 >> 24) & 0xFFu) == 0x7Fu);
		assert(ags.adc_lo == 0x00FFFF00u);

		// Harley: Y=music(~0x01), X=view(~0x02), R=shiftUp(~0x20), P1 B+L=rear brake
		const auto hly = EncodeModel3Input(
			FesDe25Model3LoaderInputModeHarley, 0x7FFFFFFFu, 0x00000080u, 0x80808080u,
			kModel3InputY | kModel3InputX | kModel3InputR | 0x20u | kModel3InputL, 0, 0, 0);
		assert(((hly.sys_p1 >> 8) & 0xFFu) == 0xDCu);
		assert(((hly.adc_lo >> 16) & 0xFFu) == 0xFFu);
		assert(((hly.adc_lo >> 24) & 0xFFu) == 0xFFu);

		// TwinStick: D-pad -> left stick (p1), face Y/X/B/A -> right stick (p2), L/R -> shot
		const auto ts = EncodeModel3Input(
			FesDe25Model3LoaderInputModeTwinStick, 0x7FFFFFFFu, 0x80808080u, 0x80808080u,
			0x01u | kModel3InputL | kModel3InputR | 0x10u, 0, 0, 0);
		assert(((ts.sys_p1 >> 8) & 0xFFu) == 0xDEu);
		assert(((ts.sys_p1 >> 16) & 0xFFu) == 0xBEu);

		// Ski: L=pole left(sys_b0~0x20), X=sel1(~0x40), Y=sel2(~0x80), R=pole right(p1~0x01), skiY/skiX
		const auto ski = EncodeModel3Input(
			FesDe25Model3LoaderInputModeSki, 0x7FFFFFFFu, 0x80808080u, 0x80808080u,
			kModel3InputL | kModel3InputX | kModel3InputY | kModel3InputR | 0x01u | 0x04u, 0, 0, 0);
		assert((ski.sys_p1 & 0xFFu) == 0x1Fu);
		assert(((ski.sys_p1 >> 8) & 0xFFu) == 0xFEu);
		assert((ski.adc_lo & 0xFFFFu) == 0xFF00u);

		// MagTruck: A=pedal1, P2 A=pedal2, up=0xFF lever
		const auto mt = EncodeModel3Input(
			FesDe25Model3LoaderInputModeMagTruck, 0x7FFFFFFFu, 0x80808080u, 0x80808080u,
			0x10u | 0x01u, 0x10u | 0x02u, 0, 0);
		assert(((mt.sys_p1 >> 8) & 0xFFu) == 0xFEu);
		assert(((mt.sys_p1 >> 16) & 0xFFu) == 0xFEu);
		assert((mt.adc_lo & 0xFFFFu) == 0x00FFu);

		// AnalogJoystick (swtrilgy): A=trig1(p1~0x20), B/R=trig2(~0x10), X=ev1(~0x01), Y=ev2(~0x02),
		//   ch0=joyY (up=0x00, down=0xFF), ch1=joyX (left=0x00, right=0xFF)
		const auto aj = EncodeModel3Input(
			FesDe25Model3LoaderInputModeAnalogJoystick, 0x7FFFFFFFu, 0x80808080u, 0x80808080u,
			0x10u | kModel3InputR | kModel3InputX | kModel3InputY | 0x01u | 0x08u | 0x40u | 0x80u, 0, 0, 0);
		assert((aj.sys_p1 & 0xFFu) == 0xEEu);
		assert(((aj.sys_p1 >> 8) & 0xFFu) == 0xCCu);
		assert(((aj.sys_p1 >> 24) & 0xFFu) == 0x7Fu);
		assert((aj.adc_lo & 0xFFFFu) == 0xFF00u);

		// Header + LoadImage for upper VROM (0x2000_0000) and Ski Champ CFG flags
		const std::string hdir = MakeTempDir();
		const std::string hpath = hdir + "/hi.fesm3";
		std::vector<std::uint8_t> himg_bytes(FesDe25Model3LoaderStreamHeaderBytes + 16, 0);
		std::memcpy(himg_bytes.data(), "FESM3R1\0", 8);
		WriteLE32(himg_bytes.data() + 8, FesDe25Model3LoaderStreamVersion);
		WriteLE32(himg_bytes.data() + 12, FesDe25Model3LoaderInputModeSki);
		WriteLE32(himg_bytes.data() + 16, 0x7FFFFFFFu);
		WriteLE32(himg_bytes.data() + 20, 0x000000FFu);
		WriteLE32(himg_bytes.data() + 24, 0x80808080u);
		WriteLE32(himg_bytes.data() + 28, 0x80808080u);
		WriteLE32(himg_bytes.data() + 32, 1u);
		WriteLE32(himg_bytes.data() + 36, FesDe25Model3LoaderStepping20);
		WriteLE32(himg_bytes.data() + 64, FesDe25Model3LoaderBankBVromHiOffset);
		WriteLE32(himg_bytes.data() + 68, 16u);
		WriteLE32(himg_bytes.data() + FesDe25Model3LoaderStreamHeaderBytes + 0, 0x11223344u);
		WriteLE32(himg_bytes.data() + FesDe25Model3LoaderStreamHeaderBytes + 12, 0x55667788u);
		const int fd = open(hpath.c_str(), O_WRONLY | O_CREAT | O_TRUNC, 0600);
		assert(fd >= 0);
		assert(write(fd, himg_bytes.data(), himg_bytes.size()) == static_cast<ssize_t>(himg_bytes.size()));
		close(fd);

		De25Model3Image himg;
		assert(himg.Open(hpath).ok());
		FakeModel3Bridge bridge;
		FakeClock clock;
		De25Model3Loader loader(bridge, clock);
		assert(loader.LoadImage(himg, 500).ok());
		assert(bridge.cfg == (FesDe25Model3LoaderCfgStep20 | FesDe25Model3LoaderCfgVrom64 | FesDe25Model3LoaderCfgSki));
		assert(bridge.bank_b[FesDe25Model3LoaderBankBVromHiOffset] == 0x11223344u);
		assert(bridge.bank_b[FesDe25Model3LoaderBankBVromHiOffset + 12u] == 0x55667788u);

		// Fail closed when core lacks vrom64 or ski
		bridge.supports_vrom64 = false;
		assert(!loader.LoadImage(himg, 500).ok());
		bridge.supports_vrom64 = true;
		bridge.supports_ski = false;
		assert(!loader.LoadImage(himg, 500).ok());

		unlink(hpath.c_str());
		rmdir(hdir.c_str());
	}

	// 8. DSB2 MPEG audio window (0x2200_0000..0x23FF_FFFF), program (0x0628_0000), CFG bits 5/6.
	{
		const std::string ddir = MakeTempDir();
		const std::string dpath = ddir + "/dsb2.fesm3";
		auto write_dsb2 = [&](std::uint32_t mpeg_base, std::uint32_t mpeg_len, bool with_vrom_hi) {
			std::vector<std::uint8_t> buf(FesDe25Model3LoaderStreamHeaderBytes + 16 + 16 + (with_vrom_hi ? 16 : 0), 0);
			std::memcpy(buf.data(), "FESM3R1\0", 8);
			WriteLE32(buf.data() + 8, FesDe25Model3LoaderStreamVersion);
			WriteLE32(buf.data() + 12, FesDe25Model3LoaderInputModeVehicleShift4);
			WriteLE32(buf.data() + 16, 0xFFFFAFFFu);
			WriteLE32(buf.data() + 20, 0x000000FFu);
			WriteLE32(buf.data() + 24, 0x00000080u);
			WriteLE32(buf.data() + 28, 0x80808080u);
			WriteLE32(buf.data() + 32, with_vrom_hi ? 3u : 2u);
			WriteLE32(buf.data() + 36, FesDe25Model3LoaderStepping20);
			WriteLE32(buf.data() + 64, FesDe25Model3LoaderBankBDsb2PrgOffset);
			WriteLE32(buf.data() + 68, 16u);
			WriteLE32(buf.data() + 80, mpeg_base);
			WriteLE32(buf.data() + 84, mpeg_len);
			if (with_vrom_hi) {
				WriteLE32(buf.data() + 96, FesDe25Model3LoaderBankBVromHiOffset);
				WriteLE32(buf.data() + 100, 16u);
			}
			WriteLE32(buf.data() + FesDe25Model3LoaderStreamHeaderBytes + 0, 0xFFFE00F0u);
			WriteLE32(buf.data() + FesDe25Model3LoaderStreamHeaderBytes + 16, 0x199A0CCDu);
			const int fd = open(dpath.c_str(), O_WRONLY | O_CREAT | O_TRUNC, 0600);
			assert(fd >= 0);
			assert(write(fd, buf.data(), buf.size()) == static_cast<ssize_t>(buf.size()));
			close(fd);
		};

		// 16 MiB bank 0 without VROM hi must set CfgDsb2 and NOT CfgVrom64 or CfgDsb232m.
		write_dsb2(FesDe25Model3LoaderBankBDsb2MpegOffset, 16u, false);
		De25Model3Image dimg;
		assert(dimg.Open(dpath).ok());
		FakeModel3Bridge bridge;
		FakeClock clock;
		De25Model3Loader loader(bridge, clock);
		assert(loader.LoadImage(dimg, 500).ok());
		assert(bridge.cfg == (FesDe25Model3LoaderCfgStep20 | FesDe25Model3LoaderCfgDsb2));
		assert(bridge.bank_b[FesDe25Model3LoaderBankBDsb2PrgOffset] == 0xFFFE00F0u);
		assert(bridge.bank_b[FesDe25Model3LoaderBankBDsb2MpegOffset] == 0x199A0CCDu);
		assert(!bridge.cmds.empty() && bridge.cmds[0] == FesDe25Model3LoaderCmdStop);

		// Missing CfgDsb2 fails closed.
		bridge.supports_dsb2 = false;
		assert(!loader.LoadImage(dimg, 500).ok());
		bridge.supports_dsb2 = true;

		// Bank 1 (> +16 MiB) sets CfgDsb232m; with VROM hi sets CfgVrom64 as well.
		write_dsb2(FesDe25Model3LoaderBankBDsb2MpegOffset + (16u << 20), 16u, true);
		assert(dimg.Open(dpath).ok());
		assert(loader.LoadImage(dimg, 500).ok());
		assert(bridge.cfg == (FesDe25Model3LoaderCfgStep20 | FesDe25Model3LoaderCfgVrom64 |
			FesDe25Model3LoaderCfgDsb2 | FesDe25Model3LoaderCfgDsb232m));
		bridge.supports_dsb2_32m = false;
		assert(!loader.LoadImage(dimg, 500).ok());
		bridge.supports_dsb2_32m = true;

		// Non-DSB2 stream clears DSB2 config bits.
		std::vector<std::uint8_t> plain(FesDe25Model3LoaderStreamHeaderBytes + 16, 0);
		std::memcpy(plain.data(), "FESM3R1\0", 8);
		WriteLE32(plain.data() + 8, FesDe25Model3LoaderStreamVersion);
		WriteLE32(plain.data() + 12, FesDe25Model3LoaderInputModeVf3);
		WriteLE32(plain.data() + 16, 0xFFFFFFFFu);
		WriteLE32(plain.data() + 20, 0x000000FFu);
		WriteLE32(plain.data() + 24, 0x80808080u);
		WriteLE32(plain.data() + 28, 0x80808080u);
		WriteLE32(plain.data() + 32, 1u);
		WriteLE32(plain.data() + 36, FesDe25Model3LoaderStepping10);
		WriteLE32(plain.data() + 64, 0x06200000u);
		WriteLE32(plain.data() + 68, 16u);
		const int fd = open(dpath.c_str(), O_WRONLY | O_CREAT | O_TRUNC, 0600);
		assert(fd >= 0);
		assert(write(fd, plain.data(), plain.size()) == static_cast<ssize_t>(plain.size()));
		close(fd);
		assert(dimg.Open(dpath).ok());
		assert(loader.LoadImage(dimg, 500).ok());
		assert(bridge.cfg == 0u);

		// Reject straddling DSB2 boundaries.
		std::array<std::uint8_t, FesDe25Model3LoaderStreamHeaderBytes> bad{};
		std::memcpy(bad.data(), plain.data(), bad.size());
		WriteLE32(bad.data() + 64, FesDe25Model3LoaderBankBDsb2MpegOffset - 4u);
		WriteLE32(bad.data() + 68, 8u);
		Model3Header bh;
		assert(!De25Model3Image::ParseHeader(bad.data(), bad.size(), &bh).ok());
		WriteLE32(bad.data() + 64, FesDe25Model3LoaderBankBDsb2MpegOffset + FesDe25Model3LoaderBankBDsb2MpegBytes - 4u);
		assert(!De25Model3Image::ParseHeader(bad.data(), bad.size(), &bh).ok());

		unlink(dpath.c_str());
		rmdir(ddir.c_str());
	}

	std::printf("de25_model3_test: PASS\n");
	return 0;
}
