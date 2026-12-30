// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/mister_pce_cd.hpp"
#include "native/diagnostic.hpp"
#include "native/hardware.hpp"

#include <algorithm>
#include <array>

namespace mister {
namespace native {
namespace {

constexpr std::array<std::uint8_t, 8> kHeader{{'F', 'E', 'S', 'P', 'C', 'D', '1', 0}};
constexpr std::uint16_t kCdReadRequest = 0x34;
constexpr std::uint16_t kCdSendStatus = 0x35;

unsigned Unbcd(unsigned value)
{
	return (value >> 4) * 10 + (value & 15);
}

std::uint8_t CommandByte(const std::vector<std::uint16_t>& words, unsigned index)
{
	return words[1 + index / 2] >> ((index % 2) * 8);
}
constexpr std::uint16_t kCheckCondition = 1;
constexpr std::uint64_t kReadTickMs = 16;
constexpr std::uint64_t kFinalSectorWaitMs = 40;

// Approximate the original drive's seek time in 75 Hz ticks. Sectors per
// revolution grow across the disc, so the same LBA jump travels farther
// on the inner tracks. The stock host allows the guest to request fast seek.
unsigned SeekTicks(unsigned current, unsigned target)
{
	const unsigned distance = current > target ? current - target : target - current;
	if (distance <= 3) return 2;
	const std::array<unsigned, 13> zone_ends{{
		12572, 30244, 49523, 70408, 92900, 116998, 142703,
		170014, 198932, 229456, 261587, 295324, 330668
	}};
	unsigned target_zone = 0;
	auto position = [&](unsigned lba, unsigned& zone) {
		unsigned start = 0;
		unsigned tracks = 0;
		for (auto end : zone_ends) {
			if (lba <= end) break;
			tracks += (end + 1 - start) / (10 + zone);
			start = end + 1;
			++zone;
		}
		return tracks + (lba - start) / (10 + zone);
	};
	unsigned current_zone = 0;
	const unsigned from = position(current, current_zone);
	const unsigned to = position(target, target_zone);
	const unsigned tracks = from > to ? from - to : to - from;
	const unsigned rotation_ticks = 10 + target_zone;
	if (distance < 7) return (9 * 5 + rotation_ticks * 3) / 4;
	if (tracks <= 80) return (17 * 5 + rotation_ticks * 3) / 4;
	if (tracks <= 160) return (22 * 5 + rotation_ticks * 3) / 4;
	if (tracks <= 644) return (22 * 5 + rotation_ticks * 3) / 4 + (tracks - 161) / 64;
	return (36 * 5 + rotation_ticks * 2) / 4 + (tracks - 644) / 156;
}

std::uint8_t Bcd(unsigned value)
{
	return ((value / 10) << 4) | (value % 10);
}

void SetMsf(unsigned lba, std::uint8_t* out)
{
	out[0] = Bcd(lba / (60 * 75));
	out[1] = Bcd((lba / 75) % 60);
	out[2] = Bcd(lba % 75);
}

}

Error MisterPceDisc::Open(const std::string& path, std::uint32_t size, const std::string& digest,
	bool raw, Clock& clock, std::uint64_t deadline, std::vector<std::uint8_t>* card,
	std::unique_ptr<MisterPceDisc>* output)
{
	std::unique_ptr<MisterPceDisc> disc(new MisterPceDisc);
	if (raw) {
		const Error error = RawCdFile::Open("FESPCD2", kPceCdBiosBytes, path, size,
			digest, clock, deadline, card, &disc->raw_, nullptr, true);
		if (!error.ok()) return error;
		if (!disc->raw_ || std::none_of(disc->raw_->tracks().begin(), disc->raw_->tracks().end(),
			[](const CdTrack& track) { return track.data; }))
			return {ErrorCode::invalid_request, "PC Engine CD requires a raw disc with a data track", "request"};
	} else {
		const Error error = PceIsoFile::Open(path, size, digest, clock, deadline, card, &disc->iso_);
		if (!error.ok()) return error;
	}
	*output = std::move(disc);
	return {};
}

namespace {
constexpr std::uint32_t kBlockBytes = 512;
constexpr std::uint32_t kSectorStride = 4096;
}

std::uint32_t MisterPceDisc::size() const
{
	return raw_ ? kBlockBytes + raw_->sectors() * kSectorStride : iso_->size();
}

Error MisterPceDisc::ReadSd(unsigned slot, std::uint32_t lba, std::size_t block, std::vector<std::uint8_t>* data)
{
	const Error invalid{ErrorCode::io_failed, "invalid PC Engine CD block request", "transport"};
	const std::uint64_t offset = std::uint64_t(lba) * kBlockBytes;
	if (slot || block != kBlockBytes || data->empty() || data->size() % kBlockBytes ||
		offset >= size() || data->size() > size() - offset) return invalid;
	if (iso_) return iso_->Read(offset, data->data(), data->size());

	// The ISO bridge requests one or more complete SD blocks under one ACK.
	// Keep each raw payload within its stride, even for an audio prefetch
	// that crosses onto a data track. Never expose the sync bytes or ECC.
	std::fill(data->begin(), data->end(), 0);
	const auto& tracks = raw_->tracks();
	if (!lba) {
		if (data->size() != kBlockBytes) return invalid;
		auto word = [&](std::size_t index, std::uint32_t value) {
			for (unsigned b = 0; b < 4; ++b) (*data)[4 * index + b] = std::uint8_t(value >> (8 * b));
		};
		word(0, std::uint32_t(tracks.size()) << 24 | raw_->sectors());
		// Track starts remain in words 1..99. Each track records its
		// number of extra transitions, packed in order from word 100.
		const auto& positions = raw_->positions();
		std::size_t next = 0;
		for (std::size_t i = 0; i < tracks.size(); ++i) {
			const auto first = next;
			while (next < positions.size() && positions[next].track == i + 1) {
				const auto& point = positions[next];
				word(100 + next, point.sector | (std::uint32_t(point.index) << 24) |
					(point.emphasis ? 0x80000000u : 0));
				++next;
			}
			word(i + 1, tracks[i].start | (tracks[i].data ? 0x80000000u : 0) |
				(std::uint32_t(next - first) << 24));
		}
		return {};
	}
	const std::uint32_t sector = (offset - kBlockBytes) / kSectorStride;
	const std::size_t at = (offset - kBlockBytes) % kSectorStride;
	if (data->size() > kSectorStride - at) return invalid;
	// RawCdFile guarantees a first pregap at zero and increasing starts.
	const auto next = std::upper_bound(tracks.begin(), tracks.end(), sector,
		[](std::uint32_t address, const CdTrack& track) { return address < track.pregap; });
	const auto& track = *(next - 1);
	const std::size_t bytes = track.data ? kPceCdSectorBytes : kRawSectorBytes;
	if (sector < track.start || at >= bytes) return {};
	if (!raw_->Read(sector, data->data(), std::min(bytes - at, data->size()), at + (track.data ? 16 : 0)))
		return {ErrorCode::io_failed, "PC Engine CD sector unavailable", "transport"};
	return {};
}

bool HasPceCdHeader(const std::vector<std::uint8_t>& media)
{
	return media.size() >= kHeader.size() &&
		std::equal(kHeader.begin(), kHeader.end(), media.begin());
}

bool IsPceCdMedia(const std::vector<std::uint8_t>& media)
{
	return HasPceCdHeader(media) && media.size() > kPceCdDiscOffset &&
		(media.size() - kPceCdDiscOffset) % kPceCdSectorBytes == 0;
}

MisterPceCd::MisterPceCd(Spi& spi, const std::vector<std::uint8_t>& media)
	: sectors_((media.size() - kPceCdDiscOffset) / kPceCdSectorBytes),
	  tracks_{{0, 0, true}}, disc_(media.begin() + kPceCdDiscOffset, media.end()), spi_(spi)
{
}

MisterPceCd::MisterPceCd(Spi& spi, std::unique_ptr<RawCdFile> raw)
	: sectors_(raw->sectors()), tracks_(raw->tracks()), raw_(std::move(raw)), spi_(spi) {}

Error MisterPceCd::OpenRaw(Spi& spi, const std::string& path, std::uint32_t size,
	const std::string& digest, Clock& clock, std::uint64_t deadline,
	std::vector<std::uint8_t>* bios, std::unique_ptr<MisterPceCd>* output)
{
	std::vector<std::uint8_t> firmware;
	std::unique_ptr<RawCdFile> raw;
	auto error = RawCdFile::Open("FESPCD2", kPceCdBiosBytes, path, size,
		digest, clock, deadline, &firmware, &raw);
	if (error.ok() && raw) {
		bios->assign(kHeader.begin(), kHeader.end());
		bios->insert(bios->end(), firmware.begin(), firmware.end());
		output->reset(new MisterPceCd(spi, std::move(raw)));
	}
	return error;
}

std::size_t MisterPceCd::TrackIndex(std::uint32_t lba) const
{
	const auto next = std::upper_bound(tracks_.begin(), tracks_.end(), lba,
		[](std::uint32_t address, const CdTrack& track) { return address < track.pregap; });
	return (next - tracks_.begin()) - 1;
}

bool MisterPceCd::DataRange(std::uint32_t lba, unsigned count) const
{
	if (lba >= sectors_ || count > sectors_ - lba) return false;
	const auto first = TrackIndex(lba);
	const auto last = TrackIndex(lba + count - 1);
	for (auto i = first; i <= last; ++i)
		if (!tracks_[i].data) return false;
	return true;
}

bool MisterPceCd::ReadSector(std::uint32_t lba, bool audio, std::uint8_t* out) const
{
	if (lba >= sectors_ || tracks_[TrackIndex(lba)].data == audio) return false;
	if (raw_) return raw_->Read(lba, out, audio ? kRawSectorBytes : kPceCdSectorBytes, audio ? 0 : 16);
	std::copy_n(disc_.data() + std::size_t(lba) * kPceCdSectorBytes, kPceCdSectorBytes, out);
	return true;
}

bool MisterPceCd::AudioAddress(const std::vector<std::uint16_t>& words, std::uint32_t* address) const
{
	const unsigned a = CommandByte(words, 2), b = CommandByte(words, 3);
	const unsigned c = CommandByte(words, 4), d = CommandByte(words, 5);
	switch (CommandByte(words, 9) & 0xc0) {
	case 0:
		*address = (b << 16) | (c << 8) | d;
		return true;
	case 0x40: {
		const unsigned frames = (Unbcd(a) * 60 + Unbcd(b)) * 75 + Unbcd(c);
		*address = frames >= 150 ? frames - 150 : 0;
		return true;
	}
	case 0x80: {
		const unsigned track = std::max(1u, Unbcd(a));
		*address = track <= tracks_.size() ? tracks_[track - 1].start : sectors_;
		return true;
	}
	default:
		return false;
	}
}

Error MisterPceCd::SendSubcode(std::uint64_t deadline)
{
	const auto track = TrackIndex(lba_);
	const auto& info = tracks_[track];
	const bool pregap = lba_ < info.start;
	std::array<std::uint8_t, 12> q{};
	q[0] = 1;
	q[1] = Bcd(track + 1);
	q[2] = pregap ? 0 : 1;
	SetMsf(pregap ? info.start - lba_ : lba_ - info.start, q.data() + 3);
	SetMsf(lba_ + 150, q.data() + 7);
	std::uint16_t crc = 0;
	for (unsigned i = 0; i < 10; ++i) {
		crc ^= std::uint16_t(q[i]) << 8;
		for (unsigned bit = 0; bit < 8; ++bit)
			crc = (crc << 1) ^ ((crc & 0x8000) ? 0x1021 : 0);
	}
	q[10] = ~(crc >> 8);
	q[11] = ~crc;
	std::array<std::uint8_t, 98> symbols{};
	symbols[1] = 0x80;
	for (unsigned i = 0; i < 96; ++i)
		symbols[i + 2] = (q[i / 8] >> (7 - i % 8) & 1) << 6;
	return SendData(symbols.data(), symbols.size(), deadline, 4);
}

Error MisterPceCd::PollAudio(std::uint64_t now, std::uint64_t deadline)
{
	if (audio_ != Audio::playing || now * 75 < next_audio_tick_) return {};
	if (lba_ >= audio_end_ || lba_ >= sectors_ || tracks_[TrackIndex(lba_)].data) {
		if (audio_mode_ == 1 && audio_start_ < audio_end_ && !tracks_[TrackIndex(audio_start_)].data) {
			lba_ = audio_start_;
		} else {
			audio_ = Audio::stopped;
			EmitDiagnostic(kDiagnosticLayerFpga, "mister_pce.cd.audio_complete", "info",
				{DiagnosticInt("next_lba", lba_), DiagnosticInt("max_gap_ms", audio_max_gap_ms_),
				 DiagnosticInt("late_ticks", audio_late_ticks_)});
			if (audio_interrupt_) {
				audio_interrupt_ = false;
				return SendStatus(0, deadline);
			}
			return {};
		}
	}
	if (last_audio_poll_) {
		audio_max_gap_ms_ = std::max(audio_max_gap_ms_, now - last_audio_poll_);
		if (now * 75 >= next_audio_tick_ + 1000) ++audio_late_ticks_;
	}
	last_audio_poll_ = now;
	std::array<std::uint8_t, kRawSectorBytes> sector{};
	const unsigned count = audio_prime_ ? 2 : 1;
	for (unsigned i = 0; i < count; ++i) {
		if (lba_ >= audio_end_ || lba_ >= sectors_ || tracks_[TrackIndex(lba_)].data) break;
		if (!ReadSector(lba_, true, sector.data()))
			return {ErrorCode::io_failed, "could not read CD audio sector"};
		Error error = SendData(sector.data(), sector.size(), deadline, 3);
		if (error.ok()) error = SendSubcode(deadline);
		if (!error.ok()) return error;
		++lba_;
	}
	if (audio_prime_) {
		EmitDiagnostic(kDiagnosticLayerFpga, "mister_pce.cd.audio_data", "info",
			{DiagnosticInt("start_lba", audio_start_), DiagnosticInt("next_lba", lba_)});
		audio_prime_ = false;
	}
	// Schedule from the previous tick to preserve the 75 Hz average.
	next_audio_tick_ += 1000;
	return {};
}

void MisterPceCd::Reset()
{
	lba_ = remaining_ = sense_key_ = sense_code_ = 0;
	next_sector_ = next_query_trace_ = 0;
	audio_ = Audio::stopped;
	audio_interrupt_ = false;
	ready_for_sector_ = status_due_ = false;
}

Error MisterPceCd::SendStatus(std::uint16_t value, std::uint64_t deadline, bool request_data)
{
	// The envelope uses a Japanese System Card. Bit 1 would select US.
	return spi_.Exchange(kUserIoTarget, {kCdSendStatus, value, std::uint16_t(request_data)},
		nullptr, deadline);
}

Error MisterPceCd::ReportSense(std::uint8_t key, std::uint8_t code, std::uint64_t deadline)
{
	remaining_ = 0;
	status_due_ = ready_for_sector_ = false;
	if (bool(raw_) && (sense_key_ != key || sense_code_ != code)) {
		EmitDiagnostic(kDiagnosticLayerFpga, "mister_pce.cd.sense", "info",
			{DiagnosticInt("key", key), DiagnosticInt("code", code)});
	}
	sense_key_ = key;
	sense_code_ = code;
	return SendStatus(kCheckCondition, deadline);
}

Error MisterPceCd::SendData(const std::uint8_t* bytes, std::size_t length, std::uint64_t deadline, std::uint16_t index)
{
	// The first word contains the byte count and the RTL's data-mode flag.
	std::vector<std::uint16_t> words{0x54, std::uint16_t(length | (index == 2 ? 0x8000 : 0))};
	words.reserve(2 + (length + 1) / 2);
	for (std::size_t offset = 0; offset < length; offset += 2) {
		std::uint16_t word = bytes[offset];
		if (offset + 1 < length) word |= std::uint16_t(bytes[offset + 1]) << 8;
		words.push_back(word);
	}
	Error error = spi_.Exchange(kFileIoTarget, {0x55, index}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
	if (!error.ok()) return error;
	error = length >= kPceCdSectorBytes ? spi_.WriteFileBurst(words, deadline) :
		spi_.Exchange(kFileIoTarget, words, nullptr, deadline);
	const Error ended = spi_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	return error.ok() ? ended : error;
}

Error MisterPceCd::Command(const std::vector<std::uint16_t>& words, std::uint64_t now, std::uint64_t deadline)
{
	const std::uint8_t op = words[1] & 0xff;
	const std::uint8_t arg = words[1] >> 8;
	const std::uint8_t track = words[2] & 0xff;
	// Directory and sub-Q calls can repeat at video rate during play.
	// Sample their activity without serializing every response.
	const bool frequent_query = bool(raw_) && (op == 0xdd || op == 0xde);
	if (!frequent_query || now >= next_query_trace_) {
		EmitDiagnostic(kDiagnosticLayerFpga, "mister_pce.cd.command", "info",
			{DiagnosticInt("opcode", op), DiagnosticInt("argument", arg),
			 DiagnosticInt("sector_low", words[2]), DiagnosticInt("count", words[3] & 0xff),
			 DiagnosticInt("lba", lba_)});
		if (frequent_query) next_query_trace_ = now + 1000;
	}
	std::array<std::uint8_t, 18> response{};
	std::size_t length = 0;
	switch (op) {
	case 0x00: // TEST UNIT READY
		break;
	case 0x03: // REQUEST SENSE
		response[0] = 0x70;
		response[2] = sense_key_;
		response[7] = 0x0a;
		response[12] = sense_code_;
		sense_key_ = sense_code_ = 0;
		length = response.size();
		break;
	case 0x08: { // READ(6)
		const std::uint32_t address = (std::uint32_t(arg & 0x1f) << 16) | (track << 8) | (words[2] >> 8);
		const unsigned count = (words[3] & 0xff) ? (words[3] & 0xff) : 256;
		audio_ = Audio::stopped;
		audio_interrupt_ = false;
		if (!DataRange(address, count))
			return ReportSense(5, 0x21, deadline);
		const auto seek = bool(raw_) && !(words[7] & 0x8000) ? SeekTicks(lba_, address) : 0u;
		lba_ = read_start_ = address;
		remaining_ = count;
		next_sector_ = now + kReadTickMs + seek * 1000 / 75;
		ready_for_sector_ = true;
		status_due_ = logged_read_wait_ = false;
		return {};
	}
	case 0x15: // MODE SELECT(6)
		return SendStatus(0, deadline, (words[3] & 0xff) != 0);
	case 0xd8: { // SET AUDIO PLAY START
		std::uint32_t address;
		if (!AudioAddress(words, &address) || address >= sectors_)
			return ReportSense(5, 0x21, deadline);
		const std::uint64_t seek = bool(raw_) && !(words[7] & 0x8000) ?
			std::max(16u, SeekTicks(lba_, address)) : 0u;
		lba_ = audio_start_ = address;
		audio_end_ = sectors_;
		audio_mode_ = arg & 3;
		audio_ = audio_mode_ ? Audio::playing : Audio::paused;
		audio_prime_ = true;
		audio_interrupt_ = false;
		next_audio_tick_ = now * 75 + (seek + 1) * 1000;
		last_audio_poll_ = audio_max_gap_ms_ = audio_late_ticks_ = 0;
		break;
	}
	case 0xd9: { // SET AUDIO PLAY END
		std::uint32_t address;
		if (!AudioAddress(words, &address) || address > sectors_)
			return ReportSense(5, 0x21, deadline);
		audio_end_ = address;
		audio_mode_ = arg & 3;
		if (audio_ != Audio::playing)
			next_audio_tick_ = std::max(next_audio_tick_, now * 75 + 1000);
		audio_ = audio_mode_ ? Audio::playing : Audio::stopped;
		audio_interrupt_ = audio_mode_ == 2;
		if (audio_interrupt_) return {};
		break;
	}
	case 0xda: // PAUSE AUDIO
		audio_ = Audio::paused;
		audio_interrupt_ = false;
		break;
	case 0xdd: { // READ SUBCHANNEL Q
		const auto track = TrackIndex(lba_);
		const auto& info = tracks_[track];
		const bool pregap = lba_ < info.start;
		response[0] = audio_ == Audio::playing ? 0 : audio_ == Audio::paused ? 2 : 3;
		response[1] = info.data ? 0x41 : 0x01;
		response[2] = Bcd(track + 1);
		response[3] = pregap ? 0 : 1;
		SetMsf(pregap ? info.start - lba_ : lba_ - info.start, response.data() + 4);
		SetMsf(lba_ + 150, response.data() + 7);
		length = 10;
		break;
	}
	case 0xde: // READ DIRECTORY INFORMATION
		switch (arg) {
		case 0:
			response[0] = 1;
			response[1] = Bcd(tracks_.size());
			break;
		case 1:
			SetMsf(sectors_ + 150, response.data());
			break;
		case 2: {
			const auto number = Unbcd(track);
			if (!number || number > tracks_.size()) return ReportSense(5, 0x22, deadline);
			const auto& info = tracks_[number - 1];
			SetMsf(info.start + 150, response.data());
			response[3] = info.data ? 4 : 0;
			break;
		}
		default:
			return ReportSense(5, 0x22, deadline);
		}
		length = 4;
		break;
	default:
		return ReportSense(5, 0x20, deadline);
	}
	if (length) {
		Error error = SendData(response.data(), length, deadline);
		if (!error.ok()) return error;
	}
	return SendStatus(0, deadline);
}

Error MisterPceCd::Poll(std::uint64_t now, std::uint64_t deadline)
{
	std::vector<std::uint16_t> response;
	Error error = spi_.Exchange(kUserIoTarget, {kCdReadRequest, 0, 0, 0, 0, 0, 0, 0},
		&response, deadline);
	if (!error.ok()) return error;
	if (response.size() != 8) return {ErrorCode::io_failed, "incomplete PC Engine CD request"};
	const std::uint8_t request = response[0] & 0xff;
	if (request != request_) {
		request_ = request;
		switch (response[7] & 0xff) {
		case 0:
			error = Command(response, now, deadline);
			break;
		case 1:
			error = SendStatus(0, deadline);
			break;
		case 2:
			ready_for_sector_ = true;
			break;
		default:
			if (bool(raw_))
				EmitDiagnostic(kDiagnosticLayerFpga, "mister_pce.cd.reset", "info", {});
			Reset();
			break;
		}
	}
	if (!error.ok()) return error;
	if (!remaining_ && !status_due_) return PollAudio(now, deadline);
	if (now < next_sector_) return {};
	if (status_due_) {
		// Status has priority over FIFO data when the SCSI bus goes
		// free. Let the guest drain the last sector before asserting
		// status, with a bound for raw guests already waiting for it.
		const bool drained = ready_for_sector_;
		if (!drained && (!raw_ || now < next_sector_ + kFinalSectorWaitMs)) return {};
		status_due_ = ready_for_sector_ = false;
		EmitDiagnostic(kDiagnosticLayerFpga, "mister_pce.cd.read_complete", "info",
			{DiagnosticInt("start_lba", read_start_), DiagnosticInt("next_lba", lba_),
			 DiagnosticInt("sectors", lba_ - read_start_), DiagnosticInt("drain_seen", drained)});
		return SendStatus(0, deadline);
	}
	// The SCSI FIFO holds two data sectors. With one sector left,
	// sending it after a bounded wait is safe even if the previous
	// sector is still queued and its drain notification never arrived.
	const bool queue_final_sector = bool(raw_) && remaining_ == 1 &&
		now >= next_sector_ + kFinalSectorWaitMs;
	if (!ready_for_sector_ && !queue_final_sector) {
		if (bool(raw_) && !logged_read_wait_ && now > next_sector_ + 300) {
			logged_read_wait_ = true;
			EmitDiagnostic(kDiagnosticLayerFpga, "mister_pce.cd.waiting_for_drain", "info",
				{DiagnosticInt("next_lba", lba_), DiagnosticInt("remaining", remaining_),
				 DiagnosticInt("request", request_)});
		}
		return {};
	}
	// Normal raw reads follow the stock drive's one sector per ready
	// request. Keep the two-sector burst for the cooked boot diagnostic.
	const unsigned sectors = bool(raw_) ? 1u : std::min(remaining_, 2u);
	std::array<std::uint8_t, 2 * kPceCdSectorBytes> data{};
	for (unsigned i = 0; i < sectors; ++i) {
		if (!ReadSector(lba_ + i, false, data.data() + i * kPceCdSectorBytes))
			return ReportSense(3, 0x11, deadline);
	}
	error = SendData(data.data(), sectors * kPceCdSectorBytes, deadline);
	if (!error.ok()) return error;
	if (!raw_ || lba_ == read_start_ || remaining_ == sectors) {
		EmitDiagnostic(kDiagnosticLayerFpga, "mister_pce.cd.read_data", "info",
			{DiagnosticInt("lba", lba_), DiagnosticInt("sectors", sectors)});
	}
	lba_ += sectors;
	remaining_ -= sectors;
	ready_for_sector_ = false;
	status_due_ = remaining_ == 0;
	next_sector_ = now + kReadTickMs;
	return {};
}

} // namespace native
} // namespace mister
