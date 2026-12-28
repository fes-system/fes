// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/mister_megacd.hpp"
#include "native/mister_sd.hpp"
#include "native/diagnostic.hpp"

#include <algorithm>
#include <cstdlib>
#include <numeric>

namespace mister {
namespace native {
namespace {

constexpr std::uint16_t kDriveRead = 0x34;
constexpr std::uint16_t kDriveReply = 0x35;
constexpr int kDiscLeadInFrames = 150;

void Digits(unsigned value, std::uint8_t* result)
{
	result[0] = (value / 10) % 10;
	result[1] = value % 10;
}

void Msf(unsigned frames, std::uint8_t* result)
{
	Digits(frames / 4500, result);
	Digits((frames / 75) % 60, result + 2);
	Digits(frames % 75, result + 4);
}

} // namespace

static bool TowerFirmware(const CoreFirmwareSlot& slot, bool cartridge)
{
	if (slot.delivery != "mister-ioctl" || slot.region_keyed || slot.required != cartridge) return false;
	if (cartridge) {
		if (slot.id != "sega32xcart" || slot.when_extensions != std::vector<std::string>{".32x"} ||
			slot.files.size() != 3) return false;
	} else if (slot.id != "sega32x" || slot.when_extensions != std::vector<std::string>{".cue", ".chd"} ||
		slot.files.size() != 2) return false;
	constexpr const char* roles[] = {"master", "slave", "vector"};
	constexpr std::uint64_t sizes[] = {2048, 1024, 256};
	for (std::size_t i = 0; i < slot.files.size(); ++i) {
		const auto& file = slot.files[i];
		if (file.role != roles[i] || file.target_index != 6 || file.sizes.size() != 1 ||
			file.sizes[0] != sizes[i]) return false;
	}
	return true;
}

const RawCdBoot* MisterMegaCdBoot(const CoreDescriptor& descriptor)
{
	if (descriptor.format != 6 || descriptor.core.id != kMisterMegaCdCoreId ||
		descriptor.target.programming_profile != "de25-mister-shell-v1" ||
		descriptor.abi.id != "fes.mister-shell" || descriptor.abi.major != 1 ||
		descriptor.abi.minor < 6 || !descriptor.has_firmware) return nullptr;
	const auto& slots = descriptor.firmware.slots;
	if (slots.empty() || slots.size() > 2 || !TowerFirmware(slots.front(), false) ||
		(slots.size() == 2 && !TowerFirmware(slots.back(), true))) return nullptr;
	// FESBOOT1 with exactly two ordered file-6 entries. Reject any other
	// count, destination or length before the core sees the CD or boot ROMs.
	static const RawCdBoot boot{{'F', 'E', 'S', 'B', 'O', 'O', 'T', '1', 2, 0, 0, 0,
		6, 0, 0, 0, 0, 8, 0, 0, 6, 0, 0, 0, 0, 4, 0, 0}, 3072};
	return &boot;
}

bool Mister32XCartridge(const CoreDescriptor& descriptor)
{
	return descriptor.firmware.slots.size() == 2 && MisterMegaCdBoot(descriptor);
}

Error MisterMegaCd::Mount(const std::vector<std::uint8_t>& bios, std::vector<std::uint8_t>& backup,
	std::uint64_t deadline)
{
	if (!media_ || bios.size() != kMegaCdBiosBytes || backup.size() != kMegaCdBackupBytes ||
		(!media_->boot().empty() && media_->boot().size() != 3072))
		return {ErrorCode::invalid_request, "invalid Sega CD launch"};
	// The boot ROM goes to index 0. Mount internal BRAM on slot 0 while
	// index 5 is downloading, then wait for the core to consume all 16 sectors.
	auto error = spi_.Exchange(kUserIoTarget, {0x39, 0}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x55, 0}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x56, 0x2e52, 0x4f4d}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
	for (std::size_t offset = 0; error.ok() && offset < bios.size(); offset += 4096) {
		std::vector<std::uint16_t> words(1 + 2048);
		words[0] = 0x54;
		for (std::size_t i = 0; i < 2048; ++i)
			words[1 + i] = bios[offset + 2 * i] | (std::uint16_t(bios[offset + 2 * i + 1]) << 8);
		error = spi_.Exchange(kFileIoTarget, words, nullptr, deadline);
	}
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x55, 5}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
	if (error.ok()) error = MisterSdMount(spi_, 0, backup.size(), false, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	if (error.ok()) error = MisterFixedBackup(spi_, true, true, backup, deadline);
	// File 0 clears the adapter. Send the pair as one wide transaction
	// after the CD BIOS and BRAM, while the console is still held in reset.
	const auto& expansion = media_->boot();
	if (error.ok() && !expansion.empty()) {
		std::vector<std::uint16_t> words(1 + expansion.size() / 2);
		words[0] = 0x54;
		for (std::size_t i = 0; i < expansion.size(); i += 2)
			words[1 + i / 2] = expansion[i] | (std::uint16_t(expansion[i + 1]) << 8);
		error = spi_.Exchange(kFileIoTarget, {0x55, 6}, nullptr, deadline);
		if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
		if (error.ok()) error = spi_.Exchange(kFileIoTarget, words, nullptr, deadline);
		if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	}
	return error;
}

std::size_t MisterMegaCd::TrackIndex() const
{
	const auto& tracks = media_->tracks();
	if (lba_ < 0) return 0;
	auto next = std::upper_bound(tracks.begin(), tracks.end(), static_cast<std::uint32_t>(lba_),
		[](std::uint32_t lba, const CdTrack& track) { return lba < track.pregap; });
	return (next - tracks.begin()) - 1;
}

bool MisterMegaCd::DataMode() const
{
	const auto& track = media_->tracks()[TrackIndex()];
	return state_ != State::playing || track.data || lba_ < static_cast<int>(track.start);
}

void MisterMegaCd::SetReply(State status, unsigned type)
{
	reply_ = {};
	reply_[0] = static_cast<std::uint8_t>(status);
	reply_[1] = type;
}

void MisterMegaCd::FillToc()
{
	const auto index = TrackIndex();
	const auto& track = media_->tracks()[index];
	switch (reply_[1]) {
	case 0:
		Msf(lba_ + kDiscLeadInFrames, reply_.data() + 2);
		reply_[8] = track.data ? 4 : 0;
		break;
	case 1:
		Msf(std::abs(lba_ - static_cast<int>(track.start)), reply_.data() + 2);
		reply_[8] = track.data ? 4 : 0;
		break;
	case 2:
		if (lba_ == static_cast<int>(media_->sectors())) reply_[2] = reply_[3] = 0xa;
		else Digits(index + 1, reply_.data() + 2);
		break;
	case 3:
		Msf(media_->sectors() + kDiscLeadInFrames, reply_.data() + 2);
		break;
	case 4:
		reply_[3] = 1;
		Digits(media_->tracks().size(), reply_.data() + 4);
		break;
	}
}

void MisterMegaCd::Seek(std::int32_t lba, bool play)
{
	const auto target = std::min(lba, static_cast<int>(media_->sectors()));
	const auto distance = std::abs(target - lba_);
	latency_ = (play ? 11 : 0) + distance * 120 / 270000;
	lba_ = target;
	last_sector_track_ = -1;
	state_ = play ? State::playing : State::seeking;
	audio_prime_ = true;
	SetReply(State::seeking, 15);
}

void MisterMegaCd::Command(const std::vector<std::uint16_t>& words)
{
	reply_pending_ = true;
	if (words[2] == 0xff) {
		state_ = State::stopped;
		lba_ = 0;
		latency_ = 10;
		audio_prime_ = true;
		SetReply(state_, 0);
		return;
	}
	std::array<unsigned, 10> command{};
	for (unsigned i = 0; i < command.size(); ++i)
		command[i] = (words[2 + i / 4] >> (4 * (i % 4))) & 15;
	const auto code = command[0];
	if (code > 2) {
		EmitDiagnostic(kDiagnosticLayerFpga, "mister_megacd.command", "info",
			{DiagnosticInt("command", code), DiagnosticInt("msf", (command[2] * 100000 + command[3] * 10000 +
				command[4] * 1000 + command[5] * 100 + command[6] * 10 + command[7])),
			 DiagnosticInt("lba", lba_)});
	}
	switch (code) {
	case 0:
		if (latency_ <= 3) {
			reply_[0] = static_cast<std::uint8_t>(state_);
			if (reply_[1] == 15) SetReply(state_, 0);
			if (reply_[1] <= 2) FillToc();
		}
		break;
	case 1:
		state_ = State::stopped;
		SetReply(state_, 0);
		break;
	case 2: {
		if (state_ == State::stopped) state_ = State::toc;
		const auto type = command[3];
		SetReply(state_, type);
		FillToc();
		if (type == 5) {
			const auto number = command[4] * 10 + command[5];
			if (number == 0 || number > media_->tracks().size()) {
				SetReply(State::invalid, 15);
				break;
			}
			const auto& track = media_->tracks()[number - 1];
			Msf(track.start + kDiscLeadInFrames, reply_.data() + 2);
			if (track.data) reply_[6] |= 8;
			reply_[8] = number % 10;
		}
		break;
	}
	case 3:
	case 4: {
		const auto minutes = command[2] * 10 + command[3];
		const auto seconds = command[4] * 10 + command[5];
		const auto frames = command[6] * 10 + command[7];
		if (seconds >= 60 || frames >= 75 || minutes >= 100) {
			SetReply(State::invalid, 15);
			break;
		}
		const auto address = minutes * 4500 + seconds * 75 + frames;
		Seek(static_cast<int>(address) - kDiscLeadInFrames, code == 3);
		break;
	}
	case 6:
	case 10:
		state_ = State::paused;
		reply_[0] = static_cast<std::uint8_t>(state_);
		break;
	case 7:
		state_ = State::playing;
		audio_prime_ = true;
		reply_[0] = static_cast<std::uint8_t>(state_);
		break;
	case 8:
	case 9:
		scan_step_ = code == 8 ? 30 : -30;
		state_ = State::scanning;
		reply_[0] = static_cast<std::uint8_t>(state_);
		break;
	case 11: {
		const auto number = std::max(1u, command[2] * 10 + command[3]);
		if (number <= media_->tracks().size()) Seek(media_->tracks()[number - 1].start, true);
		else SetReply(State::invalid, 15);
		break;
	}
	case 12:
		state_ = State::toc;
		SetReply(State::stopped, 0);
		break;
	case 13:
		state_ = State::open;
		SetReply(state_, 0);
		break;
	default:
		SetReply(State::invalid, 15);
		break;
	}
}

Error MisterMegaCd::SendReply(std::uint64_t deadline)
{
	const auto sum = std::accumulate(reply_.begin(), reply_.end(), 0u);
	std::vector<std::uint16_t> words{kDriveReply, 0, 0,
		std::uint16_t(((~sum & 15) << 4) | (DataMode() ? 0x100u : 0))};
	for (unsigned i = 0; i < reply_.size(); ++i)
		words[1 + i / 4] |= std::uint16_t(reply_[i]) << ((i % 4) * 4);
	return spi_.Exchange(kUserIoTarget, words, nullptr, deadline);
}

Error MisterMegaCd::SendSector(std::uint64_t deadline)
{
	const auto index = TrackIndex();
	const auto& track = media_->tracks()[index];
	std::vector<std::uint16_t> ready;
	if (!track.data) {
		const auto error = spi_.Exchange(kUserIoTarget, {kDriveRead, 1, 0}, &ready, deadline);
		if (!error.ok()) return error;
		if (ready.size() != 3) return {ErrorCode::io_failed, "incomplete Mega-CD FIFO status"};
		if (!(ready[2] & 1)) return {};
	}
	const int end = index + 1 < media_->tracks().size() ? media_->tracks()[index + 1].pregap : media_->sectors();
	const auto count = !track.data && audio_prime_ && lba_ + 1 < end ? 2u : 1u;
	std::array<std::uint8_t, 2 * kRawSectorBytes> bytes{};
	for (unsigned i = 0; i < count; ++i) {
		const auto sector = lba_ + static_cast<int>(i);
		auto* raw = bytes.data() + i * kRawSectorBytes;
		if (sector >= static_cast<int>(track.start) && !media_->Read(sector, raw, kRawSectorBytes))
			return {ErrorCode::io_failed, "cannot read Mega-CD sector"};
		if (track.data) {
			// The CDC compares this Mode 1 header with its current
			// position, including the sectors before the program area.
			std::uint8_t msf[6];
			Msf(sector + kDiscLeadInFrames, msf);
			for (unsigned j = 0; j < 3; ++j)
				raw[12 + j] = (msf[2 * j] << 4) | msf[2 * j + 1];
			raw[15] = 1;
		}
	}
	auto error = spi_.Exchange(kFileIoTarget, {0x55, std::uint16_t(track.data ? 2 : 4)}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
	std::vector<std::uint16_t> words(1 + count * kRawSectorBytes / 2);
	words[0] = 0x54;
	for (unsigned i = 0; i + 1 < words.size(); ++i)
		words[i + 1] = bytes[2 * i] | (std::uint16_t(bytes[2 * i + 1]) << 8);
	if (error.ok()) error = spi_.WriteFilePaced(words, deadline);
	const auto ended = spi_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	if (!error.ok()) return error;
	if (!ended.ok()) return ended;
	if (last_sector_track_ != static_cast<int>(index)) {
		last_sector_track_ = index;
		EmitDiagnostic(kDiagnosticLayerFpga, "mister_megacd.track", "info",
			{DiagnosticInt("track", index + 1), DiagnosticInt("lba", lba_), DiagnosticInt("data", track.data)});
	}
	lba_ += static_cast<int>(count);
	audio_prime_ = track.data;
	return {};
}

Error MisterMegaCd::Poll(std::uint64_t now, std::uint64_t deadline)
{
	std::vector<std::uint16_t> response;
	auto error = spi_.Exchange(kUserIoTarget, {kDriveRead, 0, 0, 0, 0}, &response, deadline);
	if (!error.ok()) return error;
	if (response.size() != 5) return {ErrorCode::io_failed, "incomplete Mega-CD drive command"};
	if (std::uint8_t(response[0]) != request_) {
		request_ = response[0];
		Command(response);
	}
	const auto tick = now * 75;
	if (tick < next_tick_) return {};
	const bool audio = !DataMode() && !latency_;
	const auto interval = audio ? 750u : 1000u;
	next_tick_ = tick >= next_tick_ + interval ? tick + interval : next_tick_ + interval;
	if (reply_pending_) {
		error = SendReply(deadline);
		if (!error.ok()) return error;
		reply_pending_ = false;
	}
	if (latency_) {
		--latency_;
		return {};
	}
	if (state_ == State::seeking) state_ = State::paused;
	if (state_ == State::scanning) {
		lba_ = std::max(0, std::min(int(media_->sectors()), lba_ + scan_step_));
		if (lba_ == 0) state_ = State::paused;
		if (lba_ == static_cast<int>(media_->sectors())) state_ = State::end;
	}
	if (state_ != State::playing) return {};
	if (lba_ == static_cast<int>(media_->sectors())) {
		state_ = State::end;
		return {};
	}
	return SendSector(deadline);
}

} // namespace native
} // namespace mister
