// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

namespace mister {
namespace native {

// Converts an LBA sector address to 24-bit MSF with standard 150-frame (2s) offset.
inline void AtapiCdLbaToMsf(std::uint32_t lba, std::uint8_t* m, std::uint8_t* s, std::uint8_t* f)
{
	const std::uint32_t abs_frames = lba + 150u;
	*m = static_cast<std::uint8_t>(abs_frames / (75u * 60u));
	*s = static_cast<std::uint8_t>((abs_frames / 75u) % 60u);
	*f = static_cast<std::uint8_t>(abs_frames % 75u);
}

inline std::uint32_t AtapiCdMsfToLba(std::uint8_t m, std::uint8_t s, std::uint8_t f)
{
	const std::uint32_t frames = (static_cast<std::uint32_t>(m) * 60u + s) * 75u + f;
	return frames >= 150u ? (frames - 150u) : 0u;
}

struct AtapiCdTrack {
	std::uint8_t number = 1;
	std::uint8_t control = 0x14; // Data track, digital copy permitted (0x14); Audio (0x10).
	std::uint16_t sector_size = 2048; // 2048 (cooked Mode 1) or 2352 (raw).
	std::uint16_t user_offset = 0; // Offset of 2048-byte user data inside sector_size.
	std::uint32_t start_lba = 0; // Index 01 LBA (disc logical address).
	std::uint32_t end_lba = 0; // Exclusive end LBA.
	std::uint32_t pregap_lba = 0; // Index 00 / pregap start LBA.
	std::size_t file_index = 0;
	std::uint64_t file_offset = 0; // Byte offset in backing file for start_lba.
	bool is_audio = false;
};

// Reads disc sectors ahead of a sequential reader on its own thread, so that a
// slow storage read is finished before the core asks for that data. The sectors
// are only read into the kernel's page cache: every byte a command returns still
// comes from the command's own read.
class AtapiCdReadAhead {
public:
	explicit AtapiCdReadAhead(std::function<void(std::uint32_t lba)> read);
	~AtapiCdReadAhead();
	AtapiCdReadAhead(const AtapiCdReadAhead&) = delete;
	AtapiCdReadAhead& operator=(const AtapiCdReadAhead&) = delete;

	// Asks for [begin, end). Sectors already read for the previous, overlapping
	// request are not read again; anything else replaces that request.
	void Want(std::uint32_t begin, std::uint32_t end);

	// Returns the time in microseconds and the sector of the slowest read since
	// the last call, or 0. Read-ahead hides a slow read from the command that
	// needed it, so this is where slow storage shows.
	std::uint64_t TakeSlowest(std::uint32_t* lba);

private:
	void ReadLoop();

	std::function<void(std::uint32_t lba)> read_;
	std::mutex mutex_;
	std::condition_variable cv_;
	std::uint32_t next_ = 0;
	std::uint32_t end_ = 0;
	bool stop_ = false;
	std::uint64_t slowest_us_ = 0;
	std::uint32_t slowest_lba_ = 0;
	std::thread thread_;
};

class AtapiCdDisc {
public:
	~AtapiCdDisc();
	AtapiCdDisc(const AtapiCdDisc&) = delete;
	AtapiCdDisc& operator=(const AtapiCdDisc&) = delete;

	static bool OpenFile(const std::string& path, std::unique_ptr<AtapiCdDisc>* out,
		std::string* error = nullptr);
	static bool OpenIso(const std::string& path, std::unique_ptr<AtapiCdDisc>* out,
		std::string* error = nullptr);
	static bool OpenCue(const std::string& cue_path, std::unique_ptr<AtapiCdDisc>* out,
		std::string* error = nullptr);
	static bool OpenFesCd(const std::string& path, std::unique_ptr<AtapiCdDisc>* out,
		std::string* error = nullptr);
	static std::unique_ptr<AtapiCdDisc> FromIsoBytes(std::vector<std::uint8_t> iso_bytes);
	static std::unique_ptr<AtapiCdDisc> FromMemoryFiles(
		std::vector<std::vector<std::uint8_t>> files,
		std::vector<AtapiCdTrack> tracks,
		std::uint32_t total_sectors);

	std::uint32_t total_sectors() const { return total_sectors_; }
	const std::vector<AtapiCdTrack>& tracks() const { return tracks_; }
	const AtapiCdTrack* FindTrack(std::uint32_t lba) const;

	bool ReadUser2048(std::uint32_t lba, std::uint8_t* out2048) const;
	bool ReadRaw2352(std::uint32_t lba, std::uint8_t* out2352) const;

	// Reads [begin, end), clamped to the disc, ahead of need. Does nothing for a
	// disc held in memory.
	void ReadAhead(std::uint32_t begin, std::uint32_t end);
	bool reading_ahead() const { return read_ahead_ != nullptr; }
	std::uint64_t TakeSlowestReadAhead(std::uint32_t* lba) const
	{
		return read_ahead_ ? read_ahead_->TakeSlowest(lba) : 0;
	}

private:
	struct BackingFile {
		int fd = -1;
		std::uint64_t size = 0;
		std::vector<std::uint8_t> memory;
	};

	AtapiCdDisc(std::vector<BackingFile> files, std::vector<AtapiCdTrack> tracks,
		std::uint32_t total_sectors);
	bool ReadBacking(std::size_t file_index, std::uint64_t offset, std::uint8_t* dst,
		std::size_t len) const;

	std::vector<BackingFile> files_;
	std::vector<AtapiCdTrack> tracks_;
	std::uint32_t total_sectors_ = 0;
	std::unique_ptr<AtapiCdReadAhead> read_ahead_;
};

// The sectors of a read that are still to come after the bytes in data_in.
struct AtapiCdReadStream {
	std::uint32_t next_lba = 0;
	std::uint32_t remaining = 0;
	std::uint32_t ahead = 0; // Sectors to read ahead past the command's end.
	std::uint8_t flags = 0; // Byte 9 of READ CD.
	bool user_only = false; // READ(10) and READ(12): 2048 bytes a sector.
	std::uint8_t media_gen = 0; // The disc that the read began on.
};

struct AtapiCdCommandResult {
	std::uint8_t direction = 0; // FesPc386AtapiCdDirNone / DirIn / DirOut
	std::uint8_t status = 0; // FesPc386AtapiCdStatusGood / StatusCheck
	std::uint8_t sense_key = 0;
	std::uint8_t asc = 0;
	std::uint8_t ascq = 0;
	std::uint8_t error_flags = 0; // Low nibble of ATAPI Error register (bit 2 = ABRT)
	std::uint32_t total_bytes = 0;
	// A read holds its first kReadChunkSectors sectors here and the rest in stream:
	// one command may ask for the whole disc, which does not fit in the kit's memory.
	std::vector<std::uint8_t> data_in;
	AtapiCdReadStream stream;
	bool expects_data_out = false;
};

struct AtapiCdAudioControlPage {
	std::uint8_t out_port_sel[4] = {0x01, 0x02, 0x00, 0x00};
	std::uint8_t volume[4] = {0xff, 0xff, 0x00, 0x00};
};

class AtapiCdDevice {
public:
	enum AudioStatus : std::uint8_t {
		kAudioNotSupported = 0x00,
		kAudioPlaying = 0x11,
		kAudioPaused = 0x12,
		kAudioCompleted = 0x13,
		kAudioError = 0x14,
		kAudioNoStatus = 0x15,
	};

	// Sectors that a read takes from the disc at a time: one second at single speed.
	static constexpr std::uint32_t kReadChunkSectors = 75;

	AtapiCdDevice();

	void InsertDisc(std::unique_ptr<AtapiCdDisc> disc);
	void EjectDisc();
	void ResetDevice();

	static void FillIdentifyPacket(std::uint16_t words[256]);

	AtapiCdCommandResult ExecutePacket(const std::uint8_t cdb[12]);
	// Replaces *out with the stream's next sectors. False leaves the sense data set
	// and a CHECK CONDITION in *err.
	bool ReadNext(AtapiCdReadStream* stream, std::vector<std::uint8_t>* out,
		AtapiCdCommandResult* err);
	AtapiCdCommandResult FinishDataOut(const std::uint8_t cdb[12], const std::uint8_t* data,
		std::size_t size);

	bool has_disc() const { return disc_ != nullptr && !tray_open_; }
	bool tray_open() const { return tray_open_; }
	bool locked() const { return locked_; }
	std::uint8_t media_gen() const { return media_gen_; }

	std::uint8_t sense_key() const { return sense_key_; }
	std::uint8_t asc() const { return asc_; }
	std::uint8_t ascq() const { return ascq_; }

	AudioStatus audio_status() const { return audio_status_; }
	std::uint32_t audio_start_lba() const { return audio_start_lba_; }
	std::uint32_t audio_lba() const { return audio_lba_; }
	std::uint32_t audio_end_lba() const { return audio_end_lba_; }
	std::uint32_t audio_play_seq() const { return audio_play_seq_; }
	std::uint32_t audio_command_epoch() const { return audio_command_epoch_; }
	void SetAudioPosition(std::uint32_t lba, AudioStatus status);
	void SyncAudioPosition(std::uint32_t lba, bool completed);
	const AtapiCdAudioControlPage& audio_control() const { return audio_control_; }
	const AtapiCdDisc* disc() const { return disc_.get(); }

private:
	AtapiCdCommandResult GoodNone();
	AtapiCdCommandResult GoodDataIn(std::vector<std::uint8_t> data);
	AtapiCdCommandResult CheckCondition(std::uint8_t key, std::uint8_t asc, std::uint8_t ascq,
		std::uint8_t error_flags = 0x04);
	bool CheckReady(AtapiCdCommandResult* err_out);
	void SetSense(std::uint8_t key, std::uint8_t asc, std::uint8_t ascq);

	AtapiCdCommandResult HandleReadToc(const std::uint8_t cdb[12]);
	AtapiCdCommandResult HandleReadSubChannel(const std::uint8_t cdb[12]);
	AtapiCdCommandResult HandleReadHeader(const std::uint8_t cdb[12]);
	AtapiCdCommandResult HandleModeSense(const std::uint8_t cdb[12], bool ten_byte);
	AtapiCdCommandResult HandleReadUser(std::uint32_t lba, std::uint32_t blocks);
	AtapiCdCommandResult StartRead(AtapiCdReadStream stream, std::uint64_t total_bytes);
	AtapiCdCommandResult HandleReadCd(const std::uint8_t cdb[12], std::uint32_t lba,
		std::uint32_t count);
	AtapiCdCommandResult HandlePlayAudio(std::uint32_t lba, std::uint32_t len);

	std::unique_ptr<AtapiCdDisc> disc_;
	bool tray_open_ = false;
	bool locked_ = false;
	bool unit_attention_ = false;
	std::uint8_t media_event_ = 0; // 0=none, 2=new media, 3=media removal
	std::uint8_t media_gen_ = 1;

	std::uint8_t sense_key_ = 0;
	std::uint8_t asc_ = 0;
	std::uint8_t ascq_ = 0;

	std::uint32_t current_lba_ = 0;
	std::uint32_t read_cd_next_lba_ = 0; // Sector after the last READ CD.
	AudioStatus audio_status_ = kAudioNoStatus;
	std::uint32_t audio_start_lba_ = 0;
	std::uint32_t audio_lba_ = 0;
	std::uint32_t audio_end_lba_ = 0;
	std::uint32_t audio_play_seq_ = 0;
	std::uint32_t audio_command_epoch_ = 0;
	AtapiCdAudioControlPage audio_control_;
};

// Services the shared HPS DDR ATAPI CD control page and rings.
// region_base must point to window offset FesPc386AtapiCdControlOffset (0x02000000)
// covering control page, data ring and CD-DA ring (5 MiB = 0x00500000).
class AtapiCdWindowService {
public:
	static constexpr std::size_t kRequiredRegionBytes = 0x00500000u;

	AtapiCdDevice& device() { return device_; }
	const AtapiCdDevice& device() const { return device_; }

	void Init(std::uint8_t* region_base, std::size_t region_bytes);
	bool UpdateHostStatus(std::uint8_t* region_base, std::size_t region_bytes);
	bool Poll(std::uint8_t* region_base, std::size_t region_bytes);
	bool StopAudioAndWaitIdle(std::uint8_t* region_base, std::size_t region_bytes,
		unsigned timeout_ms = 100);

	std::uint32_t last_seq() const { return last_seq_; }
	const std::uint8_t* last_cdb() const { return active_cdb_; }
	bool command_active() const { return active_; }
	bool cdda_active() const { return cdda_state_ != CddaState::kIdle; }

private:
	enum class CddaState {
		kIdle,
		kStarting,
		kPlaying,
		kPaused,
		kStopping,
		kStoppingForStart,
	};

	void PublishFinal(std::uint8_t* region_base, std::uint32_t seq,
		const AtapiCdCommandResult& result);
	bool PumpDataIn(std::uint8_t* region_base);
	bool PumpDataOut(std::uint8_t* region_base);
	void WriteCddaCtl(std::uint8_t* region_base, bool play, bool pause) const;
	bool RefillCddaRing(std::uint8_t* region_base, std::uint32_t max_sectors);
	void StartCddaRange(std::uint8_t* region_base, std::uint32_t start_lba,
		std::uint32_t end_lba, bool paused);
	bool PollCdda(std::uint8_t* region_base);

	AtapiCdDevice device_;
	std::uint32_t last_seq_ = 0;
	std::uint64_t last_host_status_ = 0;
	bool have_host_status_ = false;
	bool active_ = false;
	bool waiting_data_out_ = false;
	std::uint8_t active_cdb_[12] = {};
	AtapiCdCommandResult active_result_;
	std::uint32_t produced_ = 0;
	std::uint32_t ring_pos_ = 0;
	std::uint32_t chunk_pos_ = 0; // Bytes of active_result_.data_in already in the ring.
	std::vector<std::uint8_t> data_out_buf_;

	CddaState cdda_state_ = CddaState::kIdle;
	bool cdda_start_paused_ = false;
	std::uint16_t cdda_gen_ = 0;
	std::uint32_t cdda_start_lba_ = 0;
	std::uint32_t cdda_end_lba_ = 0;
	std::uint32_t cdda_length_ = 0;
	std::uint32_t cdda_produced_ = 0;
	std::uint32_t cdda_consumed_ = 0;
	std::uint32_t synced_play_seq_ = 0;
	std::uint32_t synced_audio_epoch_ = 0;
};

} // namespace native
} // namespace mister
