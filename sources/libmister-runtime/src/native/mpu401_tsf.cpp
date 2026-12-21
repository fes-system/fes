// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/mpu401_tsf.hpp"

#include <algorithm>
#include <cctype>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <dirent.h>
#include <sys/stat.h>
#include <utility>
#include <vector>

#define TSF_IMPLEMENTATION
#include "tsf.h"

namespace mister {
namespace native {
namespace {

bool IsRegularFile(const std::string& path, std::uint64_t* size_out = nullptr)
{
	struct stat st {};
	if (stat(path.c_str(), &st) != 0 || !S_ISREG(st.st_mode)) {
		return false;
	}
	if (size_out) {
		*size_out = static_cast<std::uint64_t>(st.st_size);
	}
	return true;
}

bool HasSf2Extension(const std::string& name)
{
	if (name.size() < 5u) {
		return false;
	}
	const std::size_t off = name.size() - 4u;
	return name[off] == '.' &&
		std::tolower(static_cast<unsigned char>(name[off + 1])) == 's' &&
		std::tolower(static_cast<unsigned char>(name[off + 2])) == 'f' &&
		name[off + 3] == '2';
}

std::uint8_t ChannelMessageDataBytes(std::uint8_t status)
{
	switch (status & 0xf0u) {
	case 0x80u: // Note Off
	case 0x90u: // Note On
	case 0xa0u: // Polyphonic Key Pressure
	case 0xb0u: // Control Change
	case 0xe0u: // Pitch Bend Change
		return 2u;
	case 0xc0u: // Program Change
	case 0xd0u: // Channel Pressure
		return 1u;
	default:
		return 0u;
	}
}

void ResetMidiChannels(tsf* synth)
{
	if (!synth) {
		return;
	}
	tsf_reset(synth);
	for (int ch = 0; ch < 16; ++ch) {
		if (ch == 9) {
			(void)tsf_channel_set_bank_preset(synth, ch, 128, 0);
		} else {
			(void)tsf_channel_set_bank_preset(synth, ch, 0, 0);
		}
		(void)tsf_channel_set_volume(synth, ch, 100.0f / 127.0f);
		(void)tsf_channel_set_pan(synth, ch, 0.5f);
		(void)tsf_channel_set_pitchrange(synth, ch, 2.0f);
	}
}

} // namespace

TsfMpu401Sink::TsfMpu401Sink(tsf* synth, std::string source_path)
	: tsf_(synth), source_path_(std::move(source_path))
{
	tsf_set_output(tsf_, TSF_STEREO_INTERLEAVED, kDefaultSampleRate, kDefaultGainDb);
	(void)tsf_set_max_voices(tsf_, kDefaultMaxVoices);
	Reset();
}

TsfMpu401Sink::~TsfMpu401Sink()
{
	if (tsf_) {
		tsf_close(tsf_);
		tsf_ = nullptr;
	}
}

bool TsfMpu401Sink::ValidSoundFontHeader(const std::uint8_t* data, std::size_t size)
{
	if (!data || size < kMinSoundFontBytes) {
		return false;
	}
	return std::memcmp(data, "RIFF", 4) == 0 && std::memcmp(data + 8, "sfbk", 4) == 0;
}

std::unique_ptr<TsfMpu401Sink> TsfMpu401Sink::LoadFromMemory(const std::uint8_t* data,
	std::size_t size, std::string* error)
{
	if (!data || size < kMinSoundFontBytes || size > kMaxSoundFontBytes) {
		if (error) *error = "SoundFont size is out of bounds";
		return nullptr;
	}
	if (!ValidSoundFontHeader(data, size)) {
		if (error) *error = "SoundFont header is not RIFF/sfbk";
		return nullptr;
	}
	tsf* synth = tsf_load_memory(data, static_cast<int>(size));
	if (!synth) {
		if (error) *error = "TinySoundFont failed to parse SoundFont";
		return nullptr;
	}
	return std::unique_ptr<TsfMpu401Sink>(new TsfMpu401Sink(synth, ""));
}

std::unique_ptr<TsfMpu401Sink> TsfMpu401Sink::LoadFromFile(const std::string& path,
	std::string* error)
{
	if (path.empty()) {
		if (error) *error = "SoundFont path is empty";
		return nullptr;
	}
	std::uint64_t size = 0;
	if (!IsRegularFile(path, &size)) {
		if (error) *error = "SoundFont file is missing or not a regular file";
		return nullptr;
	}
	if (size < kMinSoundFontBytes || size > kMaxSoundFontBytes) {
		if (error) *error = "SoundFont file size is out of bounds";
		return nullptr;
	}
	std::uint8_t header[kMinSoundFontBytes] = {};
	std::FILE* fp = std::fopen(path.c_str(), "rb");
	if (!fp) {
		if (error) *error = "cannot open SoundFont file";
		return nullptr;
	}
	const std::size_t got = std::fread(header, 1, sizeof(header), fp);
	std::fclose(fp);
	if (got != sizeof(header) || !ValidSoundFontHeader(header, got)) {
		if (error) *error = "SoundFont file is not RIFF/sfbk";
		return nullptr;
	}
	tsf* synth = tsf_load_filename(path.c_str());
	if (!synth) {
		if (error) *error = "TinySoundFont failed to load SoundFont file";
		return nullptr;
	}
	return std::unique_ptr<TsfMpu401Sink>(new TsfMpu401Sink(synth, path));
}

std::string TsfMpu401Sink::DiscoverDefaultSoundFont(const std::string& dir)
{
	std::string root = dir;
	if (root.empty()) {
		const char* env = std::getenv("MISTER_RUNTIME_SOUNDFONT_DIR");
		root = (env && env[0] != '\0') ? env : kDefaultSoundFontDir;
	}
	const std::string preferred = root + "/default.sf2";
	if (IsRegularFile(preferred)) {
		return preferred;
	}
	DIR* d = opendir(root.c_str());
	if (!d) {
		return "";
	}
	std::vector<std::string> candidates;
	while (struct dirent* ent = readdir(d)) {
		const std::string name = ent->d_name;
		if (!HasSf2Extension(name)) {
			continue;
		}
		const std::string full = root + "/" + name;
		if (IsRegularFile(full)) {
			candidates.push_back(full);
		}
	}
	closedir(d);
	if (candidates.empty()) {
		return "";
	}
	std::sort(candidates.begin(), candidates.end());
	return candidates.front();
}

void TsfMpu401Sink::Reset()
{
	ResetMidiChannels(tsf_);
	running_status_ = 0;
	expected_data_ = 0;
	data_count_ = 0;
	data_buf_[0] = 0;
	data_buf_[1] = 0;
	in_sysex_ = false;
	sysex_len_ = 0;
}

void TsfMpu401Sink::HandleChannelMessage(std::uint8_t status, std::uint8_t data1, std::uint8_t data2)
{
	if (!tsf_) {
		return;
	}
	const int ch = static_cast<int>(status & 0x0fu);
	switch (status & 0xf0u) {
	case 0x80u:
		tsf_channel_note_off(tsf_, ch, static_cast<int>(data1 & 0x7fu));
		break;
	case 0x90u: {
		const int key = static_cast<int>(data1 & 0x7fu);
		const int vel = static_cast<int>(data2 & 0x7fu);
		if (vel > 0) {
			(void)tsf_channel_note_on(tsf_, ch, key, static_cast<float>(vel) / 127.0f);
		} else {
			tsf_channel_note_off(tsf_, ch, key);
		}
		break;
	}
	case 0xb0u:
		(void)tsf_channel_midi_control(tsf_, ch, static_cast<int>(data1 & 0x7fu),
			static_cast<int>(data2 & 0x7fu));
		break;
	case 0xc0u:
		(void)tsf_channel_set_presetnumber(tsf_, ch, static_cast<int>(data1 & 0x7fu),
			ch == 9 ? 1 : 0);
		break;
	case 0xe0u: {
		const int wheel = (static_cast<int>(data2 & 0x7fu) << 7) | static_cast<int>(data1 & 0x7fu);
		(void)tsf_channel_set_pitchwheel(tsf_, ch, wheel);
		break;
	}
	case 0xa0u:
	case 0xd0u:
	default:
		break;
	}
}

void TsfMpu401Sink::HandleSysExEnd()
{
	static const std::uint8_t kGmReset[] = {0xf0, 0x7e, 0x7f, 0x09, 0x01, 0xf7};
	static const std::uint8_t kGsReset[] = {0xf0, 0x41, 0x10, 0x42, 0x12, 0x40, 0x00, 0x7f, 0x00, 0x41, 0xf7};
	static const std::uint8_t kXgReset[] = {0xf0, 0x43, 0x10, 0x4c, 0x00, 0x00, 0x7e, 0x00, 0xf7};
	if ((sysex_len_ == sizeof(kGmReset) && std::memcmp(sysex_buf_, kGmReset, sizeof(kGmReset)) == 0) ||
		(sysex_len_ == sizeof(kGsReset) && std::memcmp(sysex_buf_, kGsReset, sizeof(kGsReset)) == 0) ||
		(sysex_len_ == sizeof(kXgReset) && std::memcmp(sysex_buf_, kXgReset, sizeof(kXgReset)) == 0)) {
		ResetMidiChannels(tsf_);
	}
}

void TsfMpu401Sink::OnMidiTx(const Mpu401TxEvent& event)
{
	const std::uint8_t b = event.byte;
	// System Real-Time bytes never affect running status or data collection.
	if (b >= 0xf8u) {
		return;
	}
	if (in_sysex_) {
		if (b == 0xf7u) {
			if (sysex_len_ < sizeof(sysex_buf_)) {
				sysex_buf_[sysex_len_++] = b;
			}
			HandleSysExEnd();
			in_sysex_ = false;
			sysex_len_ = 0;
			return;
		}
		if (b >= 0x80u) {
			// Non-realtime status aborts SysEx per MIDI 1.0.
			in_sysex_ = false;
			sysex_len_ = 0;
		} else {
			if (sysex_len_ < sizeof(sysex_buf_)) {
				sysex_buf_[sysex_len_++] = b;
			} else {
				// Mark overflow so truncated messages cannot match a reset SysEx.
				sysex_len_ = static_cast<std::uint8_t>(sizeof(sysex_buf_) + 1u);
			}
			return;
		}
	}
	if (b >= 0x80u) {
		data_count_ = 0;
		if (b == 0xf0u) {
			running_status_ = 0;
			expected_data_ = 0;
			in_sysex_ = true;
			sysex_buf_[0] = 0xf0u;
			sysex_len_ = 1u;
			return;
		}
		if (b >= 0xf1u) {
			// System Common clears running status.
			running_status_ = 0;
			if (b == 0xf1u || b == 0xf3u) {
				expected_data_ = 1u;
			} else if (b == 0xf2u) {
				expected_data_ = 2u;
			} else {
				expected_data_ = 0u;
			}
			return;
		}
		running_status_ = b;
		expected_data_ = ChannelMessageDataBytes(b);
		return;
	}
	if (expected_data_ == 0u) {
		return;
	}
	if (running_status_ == 0u) {
		// Consuming System Common data bytes.
		++data_count_;
		if (data_count_ >= expected_data_) {
			data_count_ = 0u;
			expected_data_ = 0u;
		}
		return;
	}
	data_buf_[data_count_++] = b;
	if (data_count_ >= expected_data_) {
		data_count_ = 0u;
		HandleChannelMessage(running_status_, data_buf_[0],
			expected_data_ >= 2u ? data_buf_[1] : 0u);
	}
}

std::size_t TsfMpu401Sink::RenderPcm(std::int16_t* out_lr, std::size_t frame_count)
{
	if (!tsf_ || !out_lr || frame_count == 0u) {
		return 0u;
	}
	tsf_render_short(tsf_, out_lr, static_cast<int>(frame_count), 0);
	return frame_count;
}

} // namespace native
} // namespace mister
