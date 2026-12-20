// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "native/mpu401.hpp"

#include <cstddef>
#include <cstdint>
#include <memory>
#include <string>

struct tsf;

namespace mister {
namespace native {

// General MIDI software synthesizer sink backed by TinySoundFont (.sf2).
// Converts the MPU-401 MIDI 1.0 byte stream into 48 kHz stereo PCM fed back
// to pc386_mixer over the HPS DDR shared window.
class TsfMpu401Sink final : public Mpu401Sink {
public:
	static constexpr std::uint64_t kMaxSoundFontBytes = 192ull << 20;
	static constexpr std::size_t kMinSoundFontBytes = 12u;
	static constexpr int kDefaultSampleRate = 48000;
	static constexpr int kDefaultMaxVoices = 32;
	static constexpr float kDefaultGainDb = -3.0f;
	static constexpr const char* kDefaultSoundFontDir = "/media/fat/fogcast/soundfonts";

	~TsfMpu401Sink() override;
	TsfMpu401Sink(const TsfMpu401Sink&) = delete;
	TsfMpu401Sink& operator=(const TsfMpu401Sink&) = delete;

	static bool ValidSoundFontHeader(const std::uint8_t* data, std::size_t size);

	static std::unique_ptr<TsfMpu401Sink> LoadFromMemory(const std::uint8_t* data,
		std::size_t size, std::string* error = nullptr);
	static std::unique_ptr<TsfMpu401Sink> LoadFromFile(const std::string& path,
		std::string* error = nullptr);

	// Looks for default.sf2 first, then the lexicographically first *.sf2 in
	// dir (or $MISTER_RUNTIME_SOUNDFONT_DIR, or kDefaultSoundFontDir).
	static std::string DiscoverDefaultSoundFont(const std::string& dir = "");

	void Reset() override;
	void OnMidiTx(const Mpu401TxEvent& event) override;
	std::size_t RenderPcm(std::int16_t* out_lr, std::size_t frame_count) override;
	bool HasAudio() const override { return tsf_ != nullptr; }

	const std::string& source_path() const { return source_path_; }

private:
	explicit TsfMpu401Sink(tsf* synth, std::string source_path);
	void HandleChannelMessage(std::uint8_t status, std::uint8_t data1, std::uint8_t data2);
	void HandleSysExEnd();

	tsf* tsf_ = nullptr;
	std::string source_path_;

	// MIDI 1.0 byte-stream parser state.
	std::uint8_t running_status_ = 0;
	std::uint8_t expected_data_ = 0;
	std::uint8_t data_count_ = 0;
	std::uint8_t data_buf_[2] = {0, 0};
	bool in_sysex_ = false;
	std::uint8_t sysex_len_ = 0;
	std::uint8_t sysex_buf_[16] = {};
};

} // namespace native
} // namespace mister
