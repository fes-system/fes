// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/atapi_cd.hpp"
#include "native/generated/fes_pc386_atapi_cd.hpp"

#include <algorithm>
#include <atomic>
#include <cctype>
#include <chrono>
#include <cstring>
#include <errno.h>
#include <fcntl.h>
#include <sstream>
#include <sys/stat.h>
#include <thread>
#include <unistd.h>

namespace mister {
namespace native {
namespace {

constexpr std::uint64_t kMaxCdImageBytes = 900ull << 20;

// How far READ CD reads ahead of a sequential reader: four more commands of the
// same size, up to four seconds of disc at single speed.
constexpr std::uint32_t kReadAheadCommands = 4;
constexpr std::uint32_t kReadAheadMaxSectors = 300;

inline std::uint16_t ReadLe16(const std::uint8_t* p)
{
	return static_cast<std::uint16_t>(p[0] | (std::uint16_t(p[1]) << 8));
}

inline std::uint32_t ReadLe32(const std::uint8_t* p)
{
	return std::uint32_t(p[0]) | (std::uint32_t(p[1]) << 8) |
		(std::uint32_t(p[2]) << 16) | (std::uint32_t(p[3]) << 24);
}

inline std::uint64_t ReadLe64Bytes(const std::uint8_t* p)
{
	std::uint64_t v = 0;
	for (int i = 0; i < 8; ++i) v |= std::uint64_t(p[i]) << (i * 8);
	return v;
}

inline std::uint16_t ReadBe16(const std::uint8_t* p)
{
	return static_cast<std::uint16_t>((std::uint16_t(p[0]) << 8) | p[1]);
}

inline std::uint32_t ReadBe24(const std::uint8_t* p)
{
	return (std::uint32_t(p[0]) << 16) | (std::uint32_t(p[1]) << 8) | p[2];
}

inline std::uint32_t ReadBe32(const std::uint8_t* p)
{
	return (std::uint32_t(p[0]) << 24) | (std::uint32_t(p[1]) << 16) |
		(std::uint32_t(p[2]) << 8) | p[3];
}

inline void WriteBe16(std::uint8_t* p, std::uint16_t v)
{
	p[0] = static_cast<std::uint8_t>(v >> 8);
	p[1] = static_cast<std::uint8_t>(v & 0xff);
}

inline void WriteBe32(std::uint8_t* p, std::uint32_t v)
{
	p[0] = static_cast<std::uint8_t>(v >> 24);
	p[1] = static_cast<std::uint8_t>((v >> 16) & 0xff);
	p[2] = static_cast<std::uint8_t>((v >> 8) & 0xff);
	p[3] = static_cast<std::uint8_t>(v & 0xff);
}

inline void WriteAddr(std::uint8_t* p, std::uint32_t lba, bool msf)
{
	if (msf) {
		p[0] = 0;
		AtapiCdLbaToMsf(lba, &p[1], &p[2], &p[3]);
	} else {
		WriteBe32(p, lba);
	}
}

inline std::uint8_t ToBcd(std::uint32_t v)
{
	return static_cast<std::uint8_t>(((v / 10u) << 4) | (v % 10u));
}

inline void StoreIdentifyWord(std::uint16_t* words, std::size_t start, std::size_t count, const char* text)
{
	const std::size_t n = std::strlen(text);
	for (std::size_t i = 0; i < count; ++i) {
		const char c0 = (i * 2 < n) ? text[i * 2] : ' ';
		const char c1 = (i * 2 + 1 < n) ? text[i * 2 + 1] : ' ';
		words[start + i] = static_cast<std::uint16_t>((static_cast<std::uint8_t>(c0) << 8) |
			static_cast<std::uint8_t>(c1));
	}
}

inline void DmaReadBarrier()
{
#if defined(__arm__) || defined(__aarch64__)
	asm volatile("dsb sy" ::: "memory");
#else
	std::atomic_thread_fence(std::memory_order_acquire);
#endif
}

inline void DmaWriteBarrier()
{
#if defined(__arm__) || defined(__aarch64__)
	asm volatile("dsb sy" ::: "memory");
#else
	std::atomic_thread_fence(std::memory_order_release);
#endif
}

inline std::uint64_t LoadLe64(const std::uint8_t* base, std::size_t offset)
{
	const auto* ptr = reinterpret_cast<const std::uint64_t*>(base + offset);
	const std::uint64_t val = __atomic_load_n(ptr, __ATOMIC_ACQUIRE);
	DmaReadBarrier();
	return val;
}

inline void StoreLe64(std::uint8_t* base, std::size_t offset, std::uint64_t val)
{
	DmaWriteBarrier();
	auto* ptr = reinterpret_cast<std::uint64_t*>(base + offset);
	__atomic_store_n(ptr, val, __ATOMIC_RELEASE);
	DmaWriteBarrier();
}

inline bool ReadFdAll(int fd, std::uint64_t offset, std::uint8_t* out, std::size_t len)
{
	std::size_t done = 0;
	while (done < len) {
		const ssize_t r = pread(fd, out + done, len - done, static_cast<off_t>(offset + done));
		if (r < 0) {
			if (errno == EINTR) continue;
			return false;
		}
		if (r == 0) return false;
		done += static_cast<std::size_t>(r);
	}
	return true;
}

std::string UpperAscii(std::string s)
{
	for (char& ch : s) {
		ch = static_cast<char>(std::toupper(static_cast<unsigned char>(ch)));
	}
	return s;
}

bool EndsWithInsensitive(const std::string& s, const std::string& suffix)
{
	if (s.size() < suffix.size()) return false;
	return UpperAscii(s.substr(s.size() - suffix.size())) == UpperAscii(suffix);
}

std::string DirnameOf(const std::string& path)
{
	const std::size_t slash = path.find_last_of('/');
	return (slash == std::string::npos) ? std::string(".") : path.substr(0, slash);
}

bool ParseCueMsf(const std::string& token, std::uint32_t* frames)
{
	unsigned m = 0, s = 0, f = 0;
	char extra = 0;
	if (std::sscanf(token.c_str(), "%u:%u:%u%c", &m, &s, &f, &extra) != 3) return false;
	if (s >= 60u || f >= 75u) return false;
	*frames = (m * 60u + s) * 75u + f;
	return true;
}

std::vector<std::string> TokenizeCueLine(const std::string& line)
{
	std::vector<std::string> tokens;
	std::size_t i = 0;
	while (i < line.size()) {
		while (i < line.size() && std::isspace(static_cast<unsigned char>(line[i]))) ++i;
		if (i >= line.size()) break;
		if (line[i] == '"' || line[i] == '\'') {
			const char quote = line[i++];
			const std::size_t start = i;
			while (i < line.size() && line[i] != quote) ++i;
			tokens.push_back(line.substr(start, i - start));
			if (i < line.size()) ++i;
		} else {
			const std::size_t start = i;
			while (i < line.size() && !std::isspace(static_cast<unsigned char>(line[i]))) ++i;
			tokens.push_back(line.substr(start, i - start));
		}
	}
	return tokens;
}

std::vector<std::uint8_t> ClampAllocation(std::vector<std::uint8_t> data, std::size_t alloc)
{
	if (data.size() > alloc) data.resize(alloc);
	return data;
}

} // namespace

AtapiCdDisc::AtapiCdDisc(std::vector<BackingFile> files, std::vector<AtapiCdTrack> tracks,
	std::uint32_t total_sectors)
	: files_(std::move(files)), tracks_(std::move(tracks)), total_sectors_(total_sectors)
{
}

AtapiCdReadAhead::AtapiCdReadAhead(std::function<void(std::uint32_t lba)> read)
	: read_(std::move(read)), thread_(&AtapiCdReadAhead::ReadLoop, this)
{
}

AtapiCdReadAhead::~AtapiCdReadAhead()
{
	{
		std::lock_guard<std::mutex> lock(mutex_);
		stop_ = true;
	}
	cv_.notify_all();
	thread_.join();
}

void AtapiCdReadAhead::Want(std::uint32_t begin, std::uint32_t end)
{
	{
		std::lock_guard<std::mutex> lock(mutex_);
		if (next_ < begin || next_ > end) next_ = begin;
		end_ = end;
	}
	cv_.notify_all();
}

std::uint64_t AtapiCdReadAhead::TakeSlowest(std::uint32_t* lba)
{
	std::lock_guard<std::mutex> lock(mutex_);
	const std::uint64_t us = slowest_us_;
	*lba = slowest_lba_;
	slowest_us_ = 0;
	return us;
}

void AtapiCdReadAhead::ReadLoop()
{
	std::unique_lock<std::mutex> lock(mutex_);
	for (;;) {
		cv_.wait(lock, [this]() { return stop_ || next_ < end_; });
		if (stop_) return;
		const std::uint32_t lba = next_++;
		lock.unlock();
		const auto start = std::chrono::steady_clock::now();
		read_(lba);
		const auto us = static_cast<std::uint64_t>(
			std::chrono::duration_cast<std::chrono::microseconds>(
				std::chrono::steady_clock::now() - start).count());
		lock.lock();
		if (us > slowest_us_) {
			slowest_us_ = us;
			slowest_lba_ = lba;
		}
	}
}

AtapiCdDisc::~AtapiCdDisc()
{
	read_ahead_.reset(); // Its thread reads files_.
	for (const BackingFile& f : files_) {
		if (f.fd >= 0) close(f.fd);
	}
}

bool AtapiCdDisc::OpenFile(const std::string& path, std::unique_ptr<AtapiCdDisc>* out,
	std::string* error)
{
	const int fd = open(path.c_str(), O_RDONLY | O_CLOEXEC | O_NONBLOCK);
	if (fd >= 0) {
		struct stat st {};
		if (fstat(fd, &st) == 0 && S_ISREG(st.st_mode) && st.st_size >= 8) {
			std::uint8_t magic[8] = {};
			if (ReadFdAll(fd, 0, magic, sizeof(magic)) && std::memcmp(magic, "FESCD01\0", 8) == 0) {
				close(fd);
				return OpenFesCd(path, out, error);
			}
		}
		close(fd);
	}
	if (EndsWithInsensitive(path, ".cue")) {
		return OpenCue(path, out, error);
	}
	return OpenIso(path, out, error);
}

bool AtapiCdDisc::OpenFesCd(const std::string& path, std::unique_ptr<AtapiCdDisc>* out,
	std::string* error)
{
	constexpr std::size_t kHeaderBytes = 4096;
	constexpr std::size_t kTrackEntryBytes = 40;
	constexpr std::uint32_t kMaxSectors = 450000;

	const int fd = open(path.c_str(), O_RDONLY | O_CLOEXEC | O_NONBLOCK);
	if (fd < 0) {
		if (error) *error = "cannot open FESCD01 CD image: " + path;
		return false;
	}
	struct stat st {};
	if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_size <= static_cast<off_t>(kHeaderBytes)) {
		close(fd);
		if (error) *error = "FESCD01 CD image is not a valid regular file: " + path;
		return false;
	}
	const std::uint64_t size = static_cast<std::uint64_t>(st.st_size);
	if (size > kMaxCdImageBytes) {
		close(fd);
		if (error) *error = "CD image exceeds 900 MiB limit";
		return false;
	}

	std::uint8_t hdr[kHeaderBytes];
	if (!ReadFdAll(fd, 0, hdr, sizeof(hdr))) {
		close(fd);
		if (error) *error = "failed reading FESCD01 header: " + path;
		return false;
	}
	if (std::memcmp(hdr, "FESCD01\0", 8) != 0) {
		close(fd);
		if (error) *error = "invalid FESCD01 header magic";
		return false;
	}
	const std::uint32_t version = ReadLe32(hdr + 8);
	const std::uint32_t track_count = ReadLe32(hdr + 12);
	const std::uint32_t total_sectors = ReadLe32(hdr + 16);
	const std::uint32_t header_bytes = ReadLe32(hdr + 20);
	const std::uint64_t payload_bytes = ReadLe64Bytes(hdr + 24);
	if (version != 1u || header_bytes != kHeaderBytes ||
		track_count == 0u || track_count > 99u ||
		total_sectors == 0u || total_sectors > kMaxSectors ||
		payload_bytes == 0u || payload_bytes > size - kHeaderBytes ||
		kHeaderBytes + payload_bytes != size) {
		close(fd);
		if (error) *error = "invalid FESCD01 metadata";
		return false;
	}

	std::vector<AtapiCdTrack> tracks;
	tracks.reserve(track_count);
	std::uint32_t expected_prev_end = 0;
	for (std::uint32_t i = 0; i < track_count; ++i) {
		const std::uint8_t* e = hdr + 32u + i * kTrackEntryBytes;
		AtapiCdTrack t;
		t.number = e[0];
		t.control = e[1];
		const std::uint8_t flags = e[2];
		t.is_audio = (flags & 0x01u) != 0;
		t.sector_size = ReadLe16(e + 4);
		t.user_offset = ReadLe16(e + 6);
		t.pregap_lba = ReadLe32(e + 8);
		t.start_lba = ReadLe32(e + 12);
		t.end_lba = ReadLe32(e + 16);
		t.file_index = 0;
		t.file_offset = ReadLe64Bytes(e + 24);

		const bool valid_mode =
			(!t.is_audio && t.sector_size == 2048u && t.user_offset == 0u) ||
			(!t.is_audio && t.sector_size == 2352u && (t.user_offset == 16u || t.user_offset == 24u)) ||
			(t.is_audio && t.sector_size == 2352u && t.user_offset == 0u);
		if (t.number < 1u || t.number > 99u || !valid_mode ||
			(i > 0u && t.number <= tracks.back().number) ||
			t.pregap_lba != expected_prev_end ||
			t.pregap_lba > t.start_lba || t.start_lba > t.end_lba || t.end_lba > total_sectors ||
			t.file_offset < kHeaderBytes || t.file_offset > size) {
			close(fd);
			if (error) *error = "invalid track table entry in FESCD01";
			return false;
		}
		const std::uint64_t track_sectors = t.end_lba - t.start_lba;
		const std::uint64_t track_bytes = track_sectors * static_cast<std::uint64_t>(t.sector_size);
		if (track_bytes > size - t.file_offset) {
			close(fd);
			if (error) *error = "FESCD01 track data extends past EOF";
			return false;
		}
		expected_prev_end = t.end_lba;
		tracks.push_back(t);
	}
	if (expected_prev_end != total_sectors) {
		close(fd);
		if (error) *error = "FESCD01 track table total_sectors mismatch";
		return false;
	}

	BackingFile bf;
	bf.fd = fd;
	bf.size = size;
	std::vector<BackingFile> files;
	files.push_back(std::move(bf));
	out->reset(new AtapiCdDisc(std::move(files), std::move(tracks), total_sectors));
	return true;
}

bool AtapiCdDisc::OpenIso(const std::string& path, std::unique_ptr<AtapiCdDisc>* out,
	std::string* error)
{
	const int fd = open(path.c_str(), O_RDONLY | O_CLOEXEC | O_NONBLOCK);
	if (fd < 0) {
		if (error) *error = "cannot open ISO file: " + path;
		return false;
	}
	struct stat st {};
	if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_size <= 0) {
		close(fd);
		if (error) *error = "ISO is not a non-empty regular file: " + path;
		return false;
	}
	const std::uint64_t size = static_cast<std::uint64_t>(st.st_size);
	if (size > kMaxCdImageBytes || (size % generated::FesPc386AtapiCdSectorBytes) != 0) {
		close(fd);
		if (error) *error = "ISO size is invalid or not 2048-byte aligned";
		return false;
	}
	const std::uint32_t sectors = static_cast<std::uint32_t>(size / generated::FesPc386AtapiCdSectorBytes);
	BackingFile file;
	file.fd = fd;
	file.size = size;
	std::vector<BackingFile> files;
	files.push_back(std::move(file));

	AtapiCdTrack track;
	track.number = 1;
	track.control = 0x14;
	track.sector_size = 2048;
	track.user_offset = 0;
	track.start_lba = 0;
	track.end_lba = sectors;
	track.pregap_lba = 0;
	track.file_index = 0;
	track.file_offset = 0;
	track.is_audio = false;

	out->reset(new AtapiCdDisc(std::move(files), {track}, sectors));
	return true;
}

bool AtapiCdDisc::OpenCue(const std::string& cue_path, std::unique_ptr<AtapiCdDisc>* out,
	std::string* error)
{
	const int cue_fd = open(cue_path.c_str(), O_RDONLY | O_CLOEXEC | O_NONBLOCK);
	if (cue_fd < 0) {
		if (error) *error = "cannot open CUE sheet: " + cue_path;
		return false;
	}
	struct stat cue_st {};
	if (fstat(cue_fd, &cue_st) != 0 || !S_ISREG(cue_st.st_mode) || cue_st.st_size <= 0 ||
		cue_st.st_size > (1 << 20)) {
		close(cue_fd);
		if (error) *error = "invalid CUE sheet size: " + cue_path;
		return false;
	}
	std::string content(static_cast<std::size_t>(cue_st.st_size), '\0');
	if (!ReadFdAll(cue_fd, 0, reinterpret_cast<std::uint8_t*>(&content[0]), content.size())) {
		close(cue_fd);
		if (error) *error = "failed reading CUE sheet: " + cue_path;
		return false;
	}
	close(cue_fd);

	struct CueTrack {
		std::uint8_t number = 0;
		std::uint8_t control = 0x14;
		std::uint16_t sector_size = 2352;
		std::uint16_t user_offset = 16;
		bool is_audio = false;
		std::size_t file_index = 0;
		bool has_index0 = false;
		std::uint32_t index0_file_frames = 0;
		bool has_index1 = false;
		std::uint32_t index1_file_frames = 0;
		std::uint32_t explicit_pregap = 0;
	};

	const std::string base_dir = DirnameOf(cue_path);
	std::vector<BackingFile> files;
	std::vector<CueTrack> parsed;
	std::uint64_t total_file_bytes = 0;
	std::size_t current_file = static_cast<std::size_t>(-1);
	bool ok = true;
	std::string parse_err;

	auto fail = [&](const std::string& msg) {
		ok = false;
		parse_err = msg;
	};

	std::istringstream iss(content);
	std::string line;
	while (ok && std::getline(iss, line)) {
		const auto tokens = TokenizeCueLine(line);
		if (tokens.empty()) continue;
		const std::string cmd = UpperAscii(tokens[0]);
		if (cmd == "FILE") {
			if (tokens.size() < 3) {
				fail("malformed FILE line in CUE");
				break;
			}
			std::string resolved = tokens[1];
			if (!resolved.empty() && resolved[0] != '/') {
				resolved = base_dir + "/" + resolved;
			}
			const int bin_fd = open(resolved.c_str(), O_RDONLY | O_CLOEXEC | O_NONBLOCK);
			if (bin_fd < 0) {
				fail("cannot open CUE backing file: " + resolved);
				break;
			}
			struct stat st {};
			if (fstat(bin_fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_size <= 0) {
				close(bin_fd);
				fail("invalid CUE backing file: " + resolved);
				break;
			}
			total_file_bytes += static_cast<std::uint64_t>(st.st_size);
			if (total_file_bytes > kMaxCdImageBytes) {
				close(bin_fd);
				fail("CD image exceeds 900 MiB limit");
				break;
			}
			BackingFile bf;
			bf.fd = bin_fd;
			bf.size = static_cast<std::uint64_t>(st.st_size);
			files.push_back(std::move(bf));
			current_file = files.size() - 1;
		} else if (cmd == "TRACK") {
			if (current_file == static_cast<std::size_t>(-1) || tokens.size() < 3) {
				fail("malformed TRACK line in CUE");
				break;
			}
			unsigned num = 0;
			if (std::sscanf(tokens[1].c_str(), "%u", &num) != 1 || num < 1 || num > 99) {
				fail("invalid track number in CUE");
				break;
			}
			const std::string mode = UpperAscii(tokens[2]);
			CueTrack tr;
			tr.number = static_cast<std::uint8_t>(num);
			tr.file_index = current_file;
			if (mode == "AUDIO") {
				tr.is_audio = true;
				tr.control = 0x10;
				tr.sector_size = 2352;
				tr.user_offset = 0;
			} else if (mode == "MODE1/2352") {
				tr.control = 0x14;
				tr.sector_size = 2352;
				tr.user_offset = 16;
			} else if (mode == "MODE1/2048") {
				tr.control = 0x14;
				tr.sector_size = 2048;
				tr.user_offset = 0;
			} else if (mode == "MODE2/2352" || mode == "CDI/2352") {  // CD-i: raw Mode 2
				tr.control = 0x14;
				tr.sector_size = 2352;
				tr.user_offset = 24;
			} else {
				fail("unsupported CUE track mode: " + tokens[2]);
				break;
			}
			parsed.push_back(tr);
		} else if (cmd == "PREGAP") {
			if (parsed.empty() || tokens.size() < 2) {
				fail("malformed PREGAP in CUE");
				break;
			}
			std::uint32_t frames = 0;
			if (!ParseCueMsf(tokens[1], &frames)) {
				fail("invalid PREGAP MSF in CUE");
				break;
			}
			parsed.back().explicit_pregap = frames;
		} else if (cmd == "INDEX") {
			if (parsed.empty() || tokens.size() < 3) {
				fail("malformed INDEX in CUE");
				break;
			}
			unsigned idx = 0;
			std::uint32_t frames = 0;
			if (std::sscanf(tokens[1].c_str(), "%u", &idx) != 1 || !ParseCueMsf(tokens[2], &frames)) {
				fail("invalid INDEX in CUE");
				break;
			}
			CueTrack& cur = parsed.back();
			if (idx == 0) {
				cur.has_index0 = true;
				cur.index0_file_frames = frames;
			} else if (idx == 1) {
				cur.has_index1 = true;
				cur.index1_file_frames = frames;
			}
		}
	}

	if (!ok || parsed.empty()) {
		for (const BackingFile& f : files) {
			if (f.fd >= 0) close(f.fd);
		}
		if (error) *error = parse_err.empty() ? "CUE sheet contains no tracks" : parse_err;
		return false;
	}

	std::vector<AtapiCdTrack> final_tracks;
	final_tracks.reserve(parsed.size());
	std::uint32_t cursor_lba = 0;
	for (std::size_t i = 0; i < parsed.size(); ++i) {
		const CueTrack& ct = parsed[i];
		if (!ct.has_index1) {
			for (const BackingFile& f : files) if (f.fd >= 0) close(f.fd);
			if (error) *error = "CUE track missing INDEX 01";
			return false;
		}
		const BackingFile& bf = files[ct.file_index];
		const std::uint32_t file_sectors = static_cast<std::uint32_t>(bf.size / ct.sector_size);

		std::uint32_t start_lba = 0;
		std::uint32_t pregap_lba = 0;
		if (i == 0 || ct.file_index != parsed[i - 1].file_index) {
			pregap_lba = cursor_lba;
			start_lba = cursor_lba + ct.explicit_pregap +
				(ct.has_index0 ? (ct.index1_file_frames - ct.index0_file_frames) : ct.index1_file_frames);
		} else {
			const std::uint32_t prev_end_in_file = ct.has_index0 ? ct.index0_file_frames : ct.index1_file_frames;
			if (!final_tracks.empty()) {
				const std::uint32_t prev_start_in_file = parsed[i - 1].index1_file_frames;
				if (prev_end_in_file < prev_start_in_file) {
					for (const BackingFile& f : files) if (f.fd >= 0) close(f.fd);
					if (error) *error = "non-monotonic CUE INDEX order";
					return false;
				}
				final_tracks.back().end_lba = final_tracks.back().start_lba +
					(prev_end_in_file - prev_start_in_file);
				cursor_lba = final_tracks.back().end_lba;
			}
			pregap_lba = cursor_lba;
			const std::uint32_t gap = ct.has_index0 ? (ct.index1_file_frames - ct.index0_file_frames) : 0;
			start_lba = cursor_lba + ct.explicit_pregap + gap;
		}

		// Compute track end within its own file; adjusted when the next track is in same file.
		std::uint32_t next_in_file = file_sectors;
		if (i + 1 < parsed.size() && parsed[i + 1].file_index == ct.file_index) {
			next_in_file = parsed[i + 1].has_index0 ? parsed[i + 1].index0_file_frames
				: parsed[i + 1].index1_file_frames;
		}
		if (next_in_file < ct.index1_file_frames || ct.index1_file_frames > file_sectors) {
			for (const BackingFile& f : files) if (f.fd >= 0) close(f.fd);
			if (error) *error = "CUE INDEX extends past backing file end";
			return false;
		}

		AtapiCdTrack track;
		track.number = ct.number;
		track.control = ct.control;
		track.sector_size = ct.sector_size;
		track.user_offset = ct.user_offset;
		track.start_lba = start_lba;
		track.end_lba = start_lba + (next_in_file - ct.index1_file_frames);
		track.pregap_lba = pregap_lba;
		track.file_index = ct.file_index;
		track.file_offset = static_cast<std::uint64_t>(ct.index1_file_frames) * ct.sector_size;
		track.is_audio = ct.is_audio;
		final_tracks.push_back(track);
		cursor_lba = track.end_lba;
	}

	out->reset(new AtapiCdDisc(std::move(files), std::move(final_tracks), cursor_lba));
	return true;
}

std::unique_ptr<AtapiCdDisc> AtapiCdDisc::FromIsoBytes(std::vector<std::uint8_t> iso_bytes)
{
	if (iso_bytes.empty() ||
		(iso_bytes.size() % generated::FesPc386AtapiCdSectorBytes) != 0) {
		return nullptr;
	}
	const std::uint32_t sectors = static_cast<std::uint32_t>(
		iso_bytes.size() / generated::FesPc386AtapiCdSectorBytes);
	BackingFile bf;
	bf.size = iso_bytes.size();
	bf.memory = std::move(iso_bytes);
	std::vector<BackingFile> files;
	files.push_back(std::move(bf));

	AtapiCdTrack track;
	track.number = 1;
	track.control = 0x14;
	track.sector_size = 2048;
	track.user_offset = 0;
	track.start_lba = 0;
	track.end_lba = sectors;
	track.pregap_lba = 0;
	track.file_index = 0;
	track.file_offset = 0;
	track.is_audio = false;

	return std::unique_ptr<AtapiCdDisc>(new AtapiCdDisc(std::move(files), {track}, sectors));
}

std::unique_ptr<AtapiCdDisc> AtapiCdDisc::FromMemoryFiles(
	std::vector<std::vector<std::uint8_t>> file_buffers,
	std::vector<AtapiCdTrack> tracks,
	std::uint32_t total_sectors)
{
	std::vector<BackingFile> files;
	files.reserve(file_buffers.size());
	for (auto& buf : file_buffers) {
		BackingFile bf;
		bf.size = buf.size();
		bf.memory = std::move(buf);
		files.push_back(std::move(bf));
	}
	return std::unique_ptr<AtapiCdDisc>(
		new AtapiCdDisc(std::move(files), std::move(tracks), total_sectors));
}

const AtapiCdTrack* AtapiCdDisc::FindTrack(std::uint32_t lba) const
{
	for (const auto& t : tracks_) {
		if (lba >= t.pregap_lba && lba < t.end_lba) return &t;
	}
	return nullptr;
}

bool AtapiCdDisc::ReadBacking(std::size_t file_index, std::uint64_t offset, std::uint8_t* dst,
	std::size_t len) const
{
	if (file_index >= files_.size()) return false;
	const BackingFile& bf = files_[file_index];
	if (offset > bf.size || len > bf.size - offset) return false;
	if (!bf.memory.empty()) {
		std::memcpy(dst, bf.memory.data() + offset, len);
		return true;
	}
	if (bf.fd >= 0) {
		return ReadFdAll(bf.fd, offset, dst, len);
	}
	return false;
}

bool AtapiCdDisc::ReadUser2048(std::uint32_t lba, std::uint8_t* out2048) const
{
	if (lba >= total_sectors_) return false;
	const AtapiCdTrack* tr = FindTrack(lba);
	if (!tr || tr->is_audio || lba < tr->start_lba) return false;
	const std::uint64_t byte_off = tr->file_offset +
		static_cast<std::uint64_t>(lba - tr->start_lba) * tr->sector_size + tr->user_offset;
	return ReadBacking(tr->file_index, byte_off, out2048, generated::FesPc386AtapiCdSectorBytes);
}

bool AtapiCdDisc::ReadRaw2352(std::uint32_t lba, std::uint8_t* out2352) const
{
	if (lba >= total_sectors_) return false;
	const AtapiCdTrack* tr = FindTrack(lba);
	if (!tr) return false;
	if (lba < tr->start_lba) {
		std::memset(out2352, 0, generated::FesPc386AtapiCdRawSectorBytes);
		return true;
	}
	if (tr->sector_size == generated::FesPc386AtapiCdRawSectorBytes) {
		const std::uint64_t byte_off = tr->file_offset +
			static_cast<std::uint64_t>(lba - tr->start_lba) * generated::FesPc386AtapiCdRawSectorBytes;
		return ReadBacking(tr->file_index, byte_off, out2352,
			generated::FesPc386AtapiCdRawSectorBytes);
	}
	// Synthesize raw Mode 1 2352-byte sector around 2048-byte ISO data.
	std::memset(out2352, 0, generated::FesPc386AtapiCdRawSectorBytes);
	out2352[0] = 0x00;
	std::memset(out2352 + 1, 0xff, 10);
	out2352[11] = 0x00;
	std::uint8_t m = 0, s = 0, f = 0;
	AtapiCdLbaToMsf(lba, &m, &s, &f);
	out2352[12] = ToBcd(m);
	out2352[13] = ToBcd(s);
	out2352[14] = ToBcd(f);
	out2352[15] = 0x01; // Mode 1
	return ReadUser2048(lba, out2352 + 16);
}

void AtapiCdDisc::ReadAhead(std::uint32_t begin, std::uint32_t end)
{
	end = std::min(end, total_sectors_);
	if (begin >= end) return;
	if (std::none_of(files_.begin(), files_.end(),
		[](const BackingFile& f) { return f.fd >= 0; })) return;
	if (!read_ahead_) {
		read_ahead_.reset(new AtapiCdReadAhead([this](std::uint32_t lba) {
			std::uint8_t raw[generated::FesPc386AtapiCdRawSectorBytes];
			(void)ReadRaw2352(lba, raw); // A failure is reported by the command's own read.
		}));
	}
	read_ahead_->Want(begin, end);
}

AtapiCdDevice::AtapiCdDevice() = default;

void AtapiCdDevice::InsertDisc(std::unique_ptr<AtapiCdDisc> disc)
{
	disc_ = std::move(disc);
	read_cd_next_lba_ = 0;
	tray_open_ = false;
	current_lba_ = 0;
	audio_start_lba_ = 0;
	audio_lba_ = 0;
	audio_end_lba_ = 0;
	audio_status_ = kAudioNoStatus;
	++audio_command_epoch_;
	media_event_ = 2; // New Media
	++media_gen_;
	if (disc_) {
		unit_attention_ = true;
		SetSense(0x06, 0x28, 0x00); // Not Ready to Ready Transition
	} else {
		unit_attention_ = false;
		SetSense(0x02, 0x3a, 0x00); // Medium Not Present
	}
}

void AtapiCdDevice::EjectDisc()
{
	disc_.reset();
	tray_open_ = true;
	locked_ = false;
	audio_status_ = kAudioNoStatus;
	audio_start_lba_ = 0;
	audio_lba_ = 0;
	audio_end_lba_ = 0;
	++audio_command_epoch_;
	media_event_ = 3; // Media Removal
	++media_gen_;
	SetSense(0x02, 0x3a, 0x00);
}

void AtapiCdDevice::ResetDevice()
{
	audio_status_ = kAudioNoStatus;
	audio_start_lba_ = 0;
	audio_lba_ = 0;
	audio_end_lba_ = 0;
	++audio_command_epoch_;
	locked_ = false;
	if (has_disc()) {
		unit_attention_ = true;
		SetSense(0x06, 0x29, 0x00); // Power On / Bus Device Reset Occurred
	} else {
		unit_attention_ = false;
		SetSense(0x00, 0x00, 0x00);
	}
}

void AtapiCdDevice::FillIdentifyPacket(std::uint16_t words[256])
{
	std::memset(words, 0, 512);
	// ATAPI device (bit 15..14 = 2), CD-ROM (5), removable (bit 7), 50us DRQ (2), 12B packet (0).
	words[0] = 0x85c0u;
	StoreIdentifyWord(words, 10, 10, "FESCD00001");
	StoreIdentifyWord(words, 23, 4, "1.0");
	StoreIdentifyWord(words, 27, 20, "FES pc386 ATAPI CD-ROM");
	words[49] = 0x0200u; // LBA supported, PIO only
	words[53] = 0x0002u; // words 64..70 valid
	words[64] = 0x0003u; // PIO modes 3 & 4
	words[65] = 120u;
	words[66] = 120u;
	words[67] = 120u;
	words[68] = 120u;
	words[80] = 0x003eu; // ATA/ATAPI-1..5
}

void AtapiCdDevice::SetAudioPosition(std::uint32_t lba, AudioStatus status)
{
	audio_lba_ = lba;
	current_lba_ = lba;
	audio_status_ = status;
}

void AtapiCdDevice::SyncAudioPosition(std::uint32_t lba, bool completed)
{
	audio_lba_ = lba;
	current_lba_ = lba;
	if (completed && (audio_status_ == kAudioPlaying || audio_status_ == kAudioPaused)) {
		audio_status_ = kAudioCompleted;
	}
}

void AtapiCdDevice::SetSense(std::uint8_t key, std::uint8_t asc, std::uint8_t ascq)
{
	sense_key_ = key;
	asc_ = asc;
	ascq_ = ascq;
}

AtapiCdCommandResult AtapiCdDevice::GoodNone()
{
	AtapiCdCommandResult r;
	r.direction = generated::FesPc386AtapiCdDirNone;
	r.status = generated::FesPc386AtapiCdStatusGood;
	SetSense(0x00, 0x00, 0x00);
	return r;
}

AtapiCdCommandResult AtapiCdDevice::GoodDataIn(std::vector<std::uint8_t> data)
{
	AtapiCdCommandResult r;
	if (data.empty()) {
		r.direction = generated::FesPc386AtapiCdDirNone;
		r.total_bytes = 0;
	} else {
		r.direction = generated::FesPc386AtapiCdDirIn;
		r.total_bytes = static_cast<std::uint32_t>(data.size());
		r.data_in = std::move(data);
	}
	r.status = generated::FesPc386AtapiCdStatusGood;
	SetSense(0x00, 0x00, 0x00);
	return r;
}

AtapiCdCommandResult AtapiCdDevice::CheckCondition(std::uint8_t key, std::uint8_t asc,
	std::uint8_t ascq, std::uint8_t error_flags)
{
	SetSense(key, asc, ascq);
	AtapiCdCommandResult r;
	r.direction = generated::FesPc386AtapiCdDirNone;
	r.status = generated::FesPc386AtapiCdStatusCheck;
	r.sense_key = key;
	r.asc = asc;
	r.ascq = ascq;
	r.error_flags = error_flags;
	return r;
}

bool AtapiCdDevice::CheckReady(AtapiCdCommandResult* err_out)
{
	if (!has_disc()) {
		*err_out = CheckCondition(0x02, 0x3a, 0x00); // Medium Not Present
		return false;
	}
	if (unit_attention_) {
		unit_attention_ = false;
		*err_out = CheckCondition(0x06, 0x28, 0x00); // Medium May Have Changed
		return false;
	}
	return true;
}

AtapiCdCommandResult AtapiCdDevice::HandleReadToc(const std::uint8_t cdb[12])
{
	AtapiCdCommandResult err;
	if (!CheckReady(&err)) return err;

	const bool msf = (cdb[1] & 0x02u) != 0;
	std::uint8_t format = cdb[2] & 0x0fu;
	if (format == 0) {
		format = static_cast<std::uint8_t>(cdb[9] >> 6);
	}
	const std::uint8_t start_track = cdb[6];
	const std::size_t alloc = ReadBe16(&cdb[7]);
	const auto& tracks = disc_->tracks();
	const std::uint8_t first_track = tracks.front().number;
	const std::uint8_t last_track = tracks.back().number;

	std::vector<std::uint8_t> out;
	if (format == 0) {
		if (start_track > last_track && start_track != 0xaa) {
			return CheckCondition(0x05, 0x24, 0x00); // Invalid Field in CDB
		}
		out.resize(4, 0);
		out[2] = first_track;
		out[3] = last_track;
		for (const auto& t : tracks) {
			if (start_track == 0xaa || t.number < start_track) continue;
			std::uint8_t desc[8] = {};
			desc[1] = t.control;
			desc[2] = t.number;
			WriteAddr(&desc[4], t.start_lba, msf);
			out.insert(out.end(), desc, desc + 8);
		}
		std::uint8_t leadout[8] = {};
		leadout[1] = tracks.back().control;
		leadout[2] = 0xaa;
		WriteAddr(&leadout[4], disc_->total_sectors(), msf);
		out.insert(out.end(), leadout, leadout + 8);
		WriteBe16(&out[0], static_cast<std::uint16_t>(out.size() - 2));
		return GoodDataIn(ClampAllocation(std::move(out), alloc));
	}
	if (format == 1) {
		out.assign(12, 0);
		WriteBe16(&out[0], 10);
		out[2] = 1; // First session
		out[3] = 1; // Last session
		out[5] = tracks.front().control;
		out[6] = first_track;
		WriteAddr(&out[8], tracks.front().start_lba, msf);
		return GoodDataIn(ClampAllocation(std::move(out), alloc));
	}
	if (format == 2) {
		out.resize(4, 0);
		out[2] = 1; // First complete session
		out[3] = 1; // Last complete session
		auto append_point = [&](std::uint8_t adr_ctrl, std::uint8_t point,
			std::uint8_t pmin, std::uint8_t psec, std::uint8_t pframe) {
			std::uint8_t d[11] = {};
			d[0] = 1; // Session 1
			d[1] = adr_ctrl;
			d[3] = point;
			d[8] = pmin;
			d[9] = psec;
			d[10] = pframe;
			out.insert(out.end(), d, d + 11);
		};
		append_point(tracks.front().control, 0xa0, first_track, 0x00, 0x00);
		append_point(tracks.back().control, 0xa1, last_track, 0x00, 0x00);
		std::uint8_t lm = 0, ls = 0, lf = 0;
		AtapiCdLbaToMsf(disc_->total_sectors(), &lm, &ls, &lf);
		append_point(tracks.back().control, 0xa2, lm, ls, lf);
		for (const auto& t : tracks) {
			std::uint8_t tm = 0, ts = 0, tf = 0;
			AtapiCdLbaToMsf(t.start_lba, &tm, &ts, &tf);
			append_point(t.control, t.number, tm, ts, tf);
		}
		WriteBe16(&out[0], static_cast<std::uint16_t>(out.size() - 2));
		return GoodDataIn(ClampAllocation(std::move(out), alloc));
	}
	return CheckCondition(0x05, 0x24, 0x00);
}

AtapiCdCommandResult AtapiCdDevice::HandleReadSubChannel(const std::uint8_t cdb[12])
{
	AtapiCdCommandResult err;
	if (!CheckReady(&err)) return err;

	const bool msf = (cdb[1] & 0x02u) != 0;
	const bool subq = (cdb[2] & 0x40u) != 0;
	const std::uint8_t format = cdb[3];
	const std::size_t alloc = ReadBe16(&cdb[7]);

	if (subq && format != 0x01 && format != 0x00) {
		return CheckCondition(0x05, 0x24, 0x00);
	}

	std::vector<std::uint8_t> out(subq ? 16 : 4, 0);
	out[1] = audio_status_;
	if (!subq) {
		return GoodDataIn(ClampAllocation(std::move(out), alloc));
	}
	WriteBe16(&out[2], 12);
	out[4] = 0x01; // Sub-channel data format code = Current Position
	const std::uint32_t pos = (audio_status_ == kAudioPlaying ||
		audio_status_ == kAudioPaused || audio_status_ == kAudioCompleted)
		? audio_lba_ : current_lba_;
	const AtapiCdTrack* tr = disc_->FindTrack(pos);
	if (tr) {
		out[5] = tr->control;
		out[6] = tr->number;
		out[7] = (pos < tr->start_lba) ? 0x00 : 0x01;
		const std::uint32_t rel = (pos >= tr->start_lba) ? (pos - tr->start_lba) : 0;
		WriteAddr(&out[8], pos, msf);
		WriteAddr(&out[12], rel, msf);
	} else {
		out[5] = disc_->tracks().empty() ? 0x14 : disc_->tracks().front().control;
		out[6] = 1;
		out[7] = 1;
	}
	return GoodDataIn(ClampAllocation(std::move(out), alloc));
}

AtapiCdCommandResult AtapiCdDevice::HandleReadHeader(const std::uint8_t cdb[12])
{
	AtapiCdCommandResult err;
	if (!CheckReady(&err)) return err;

	const bool msf = (cdb[1] & 0x02u) != 0;
	const std::uint32_t lba = ReadBe32(&cdb[2]);
	const std::size_t alloc = ReadBe16(&cdb[7]);
	const AtapiCdTrack* tr = disc_->FindTrack(lba);
	if (!tr) {
		return CheckCondition(0x05, 0x21, 0x00); // LBA Out of Range
	}

	std::vector<std::uint8_t> out(8, 0);
	out[0] = tr->is_audio ? 0x00 : 0x01;
	WriteAddr(&out[4], lba, msf);
	return GoodDataIn(ClampAllocation(std::move(out), alloc));
}

AtapiCdCommandResult AtapiCdDevice::HandleModeSense(const std::uint8_t cdb[12], bool ten_byte)
{
	const std::uint8_t pc = static_cast<std::uint8_t>(cdb[2] >> 6);
	const std::uint8_t page_code = static_cast<std::uint8_t>(cdb[2] & 0x3fu);
	const std::size_t alloc = ten_byte ? ReadBe16(&cdb[7]) : cdb[4];
	const std::uint8_t media_type = has_disc() ? 0x70 : 0x71; // Door closed / Data CD or No disc

	std::vector<std::uint8_t> pages;
	auto append_p01 = [&]() {
		std::uint8_t p[8] = {0x01, 0x06, 0x00, 0x05, 0x00, 0x00, 0x00, 0x00};
		if (pc == 1) std::memset(&p[2], 0, 6); // Changeable mask: none
		pages.insert(pages.end(), p, p + sizeof(p));
	};
	auto append_p0d = [&]() {
		std::uint8_t p[8] = {0x0d, 0x06, 0x00, 0x05, 0x00, 60, 0x00, 75};
		if (pc == 1) std::memset(&p[2], 0, 6);
		pages.insert(pages.end(), p, p + sizeof(p));
	};
	auto append_p0e = [&]() {
		std::uint8_t p[16] = {
			0x0e, 0x0e, 0x04, 0x00, 0x00, 0x00, 0x00, 75,
			audio_control_.out_port_sel[0], audio_control_.volume[0],
			audio_control_.out_port_sel[1], audio_control_.volume[1],
			audio_control_.out_port_sel[2], audio_control_.volume[2],
			audio_control_.out_port_sel[3], audio_control_.volume[3]
		};
		if (pc == 1) {
			std::memset(&p[2], 0, 14);
			for (int ch = 0; ch < 4; ++ch) {
				p[8 + ch * 2] = 0x0f;
				p[9 + ch * 2] = 0xff;
			}
		} else if (pc == 2) {
			p[8] = 0x01; p[9] = 0xff;
			p[10] = 0x02; p[11] = 0xff;
			std::memset(&p[12], 0, 4);
		}
		pages.insert(pages.end(), p, p + sizeof(p));
	};
	auto append_p2a = [&]() {
		// CD-ROM Capabilities & Mechanical Status Page (26 bytes total = header 2 + 24 payload)
		std::uint8_t p[26] = {};
		p[0] = 0x2a;
		p[1] = 0x18;
		if (pc != 1) {
			p[2] = 0x07; // Reads CD-R, CD-RW, Method 2
			p[4] = 0x71; // Audio play, composite, digital port 1, Mode 2 form 1/2
			p[5] = 0x60; // CD-DA commands supported, accurate stream
			p[6] = 0x29; // Tray type loader, eject & lock supported
			if (locked_) p[6] |= 0x02;
			p[7] = 0x00;
			// Max speed = 4x (706 KB/s)
			WriteBe16(&p[8], 706);
			// Number of volume levels = 256
			WriteBe16(&p[10], 256);
			// Buffer size = 256 KiB
			WriteBe16(&p[12], 256);
			// Current speed = 4x (706 KB/s)
			WriteBe16(&p[14], 706);
			p[17] = 0x00;
			WriteBe16(&p[18], 706);
		}
		pages.insert(pages.end(), p, p + sizeof(p));
	};

	switch (page_code) {
	case 0x01: append_p01(); break;
	case 0x0d: append_p0d(); break;
	case 0x0e: append_p0e(); break;
	case 0x2a: append_p2a(); break;
	case 0x3f:
		append_p01();
		append_p0d();
		append_p0e();
		append_p2a();
		break;
	default:
		return CheckCondition(0x05, 0x24, 0x00); // Unsupported mode page
	}

	std::vector<std::uint8_t> out;
	if (ten_byte) {
		out.assign(8, 0);
		WriteBe16(&out[0], static_cast<std::uint16_t>(6 + pages.size()));
		out[2] = media_type;
	} else {
		out.assign(4, 0);
		out[0] = static_cast<std::uint8_t>(3 + pages.size());
		out[1] = media_type;
	}
	out.insert(out.end(), pages.begin(), pages.end());
	return GoodDataIn(ClampAllocation(std::move(out), alloc));
}

namespace {

// The bytes that READ CD's flags select from a sector, as spans of the raw sector.
struct CdSectorLayout {
	struct Span {
		std::uint16_t offset;
		std::uint16_t size;
	};
	Span spans[5];
	std::size_t count = 0;
	std::size_t error_bytes = 0; // C2 error data, always zero.

	CdSectorLayout(const AtapiCdTrack& track, std::uint8_t flags)
	{
		if (track.is_audio) {
			if ((flags & 0xf8u) != 0) Add(0, 2352);
		} else {
			const bool mode2 = track.user_offset == 24;
			if (flags & 0x80u) Add(0, 12);
			if (flags & 0x20u) Add(12, 4);
			if ((flags & 0x40u) && mode2) Add(16, 8);
			if (flags & 0x10u) Add(mode2 ? 24 : 16, 2048);
			if (flags & 0x08u) Add(mode2 ? 2072 : 2064, mode2 ? 2352 - 2072 : 2352 - 2064);
		}
		const std::uint8_t error_field = static_cast<std::uint8_t>((flags >> 1) & 0x03u);
		if (error_field == 1) error_bytes = 294;
		else if (error_field == 2) error_bytes = 296;
	}

	std::size_t bytes() const
	{
		std::size_t n = error_bytes;
		for (std::size_t i = 0; i < count; ++i) n += spans[i].size;
		return n;
	}

private:
	void Add(int offset, int size)
	{
		spans[count++] = {static_cast<std::uint16_t>(offset), static_cast<std::uint16_t>(size)};
	}
};

} // namespace

bool AtapiCdDevice::ReadNext(AtapiCdReadStream* stream, std::vector<std::uint8_t>* out,
	AtapiCdCommandResult* err)
{
	out->clear();
	if (!has_disc() || stream->media_gen != media_gen_) {
		*err = CheckCondition(0x02, 0x3a, 0x00); // Medium Not Present
		return false;
	}
	const std::uint32_t count = std::min(stream->remaining, std::uint32_t{kReadChunkSectors});
	std::uint8_t raw[2352];
	for (std::uint32_t i = 0; i < count; ++i) {
		const std::uint32_t lba = stream->next_lba + i;
		if (stream->user_only) {
			if (!disc_->ReadUser2048(lba, raw)) {
				*err = CheckCondition(0x05, 0x64, 0x00); // Illegal Mode for This Track (e.g. audio)
				return false;
			}
			out->insert(out->end(), raw, raw + 2048);
			continue;
		}
		const AtapiCdTrack* tr = disc_->FindTrack(lba);
		if (!tr || !disc_->ReadRaw2352(lba, raw)) {
			*err = CheckCondition(0x03, 0x11, 0x00); // Unrecovered Read Error
			return false;
		}
		const CdSectorLayout layout(*tr, stream->flags);
		for (std::size_t s = 0; s < layout.count; ++s) {
			const auto& span = layout.spans[s];
			out->insert(out->end(), raw + span.offset, raw + span.offset + span.size);
		}
		out->insert(out->end(), layout.error_bytes, 0);
	}
	stream->next_lba += count;
	stream->remaining -= count;
	const std::uint32_t ahead = std::min(kReadAheadMaxSectors, stream->remaining + stream->ahead);
	if (ahead != 0) disc_->ReadAhead(stream->next_lba, stream->next_lba + ahead);
	return true;
}

AtapiCdCommandResult AtapiCdDevice::StartRead(AtapiCdReadStream stream, std::uint64_t total_bytes)
{
	if (total_bytes == 0) return GoodNone();
	if (total_bytes > 0xffffffffu) return CheckCondition(0x05, 0x24, 0x00); // Invalid Field in CDB
	const std::uint32_t last = stream.next_lba + stream.remaining - 1;
	stream.media_gen = media_gen_;
	AtapiCdCommandResult err;
	std::vector<std::uint8_t> data;
	if (!ReadNext(&stream, &data, &err)) return err;
	current_lba_ = last;
	AtapiCdCommandResult r = GoodDataIn(std::move(data));
	r.direction = generated::FesPc386AtapiCdDirIn;
	r.total_bytes = static_cast<std::uint32_t>(total_bytes);
	r.stream = stream;
	return r;
}

AtapiCdCommandResult AtapiCdDevice::HandleReadUser(std::uint32_t lba, std::uint32_t blocks)
{
	AtapiCdCommandResult err;
	if (!CheckReady(&err)) return err;
	if (blocks == 0) return GoodNone();
	if (lba >= disc_->total_sectors() || blocks > disc_->total_sectors() - lba) {
		return CheckCondition(0x05, 0x21, 0x00); // Logical Block Address Out of Range
	}
	AtapiCdReadStream stream;
	stream.next_lba = lba;
	stream.remaining = blocks;
	stream.user_only = true;
	return StartRead(stream, std::uint64_t(blocks) * generated::FesPc386AtapiCdSectorBytes);
}

AtapiCdCommandResult AtapiCdDevice::HandleReadCd(const std::uint8_t cdb[12], std::uint32_t lba,
	std::uint32_t count)
{
	AtapiCdCommandResult err;
	if (!CheckReady(&err)) return err;
	if (count == 0) return GoodNone();
	if (lba >= disc_->total_sectors() || count > disc_->total_sectors() - lba) {
		return CheckCondition(0x05, 0x21, 0x00);
	}

	const std::uint8_t sector_type = static_cast<std::uint8_t>((cdb[1] >> 2) & 0x07u);
	AtapiCdReadStream stream;
	stream.next_lba = lba;
	stream.remaining = count;
	stream.flags = cdb[9];
	if (stream.flags == 0) return GoodNone();

	const std::uint32_t end = lba + count;
	std::uint64_t total_bytes = 0;
	for (std::uint32_t cur = lba; cur < end;) {
		const AtapiCdTrack* tr = disc_->FindTrack(cur);
		if (!tr || tr->end_lba <= cur) return CheckCondition(0x05, 0x21, 0x00);
		if (sector_type == 1 && !tr->is_audio) return CheckCondition(0x05, 0x64, 0x00);
		if (sector_type == 2 && tr->is_audio) return CheckCondition(0x05, 0x64, 0x00);
		const std::uint32_t span_end = std::min(end, tr->end_lba);
		total_bytes += std::uint64_t(span_end - cur) * CdSectorLayout(*tr, stream.flags).bytes();
		cur = span_end;
	}
	if (lba == read_cd_next_lba_) {
		stream.ahead = std::min(kReadAheadMaxSectors,
			std::min(count, kReadAheadMaxSectors) * kReadAheadCommands);
	}
	AtapiCdCommandResult r = StartRead(stream, total_bytes);
	if (r.status == generated::FesPc386AtapiCdStatusGood) read_cd_next_lba_ = end;
	return r;
}

AtapiCdCommandResult AtapiCdDevice::HandlePlayAudio(std::uint32_t lba, std::uint32_t len)
{
	AtapiCdCommandResult err;
	if (!CheckReady(&err)) return err;
	if (len == 0) return GoodNone();
	if (lba >= disc_->total_sectors() || len > disc_->total_sectors() - lba) {
		return CheckCondition(0x05, 0x21, 0x00);
	}
	const AtapiCdTrack* tr = disc_->FindTrack(lba);
	if (!tr || !tr->is_audio) {
		return CheckCondition(0x05, 0x64, 0x00); // Illegal Mode for This Track
	}
	audio_start_lba_ = lba;
	audio_lba_ = lba;
	audio_end_lba_ = lba + len;
	audio_status_ = kAudioPlaying;
	current_lba_ = lba;
	++audio_play_seq_;
	++audio_command_epoch_;
	return GoodNone();
}

AtapiCdCommandResult AtapiCdDevice::ExecutePacket(const std::uint8_t cdb[12])
{
	const std::uint8_t op = cdb[0];

	switch (op) {
	case 0x00: { // TEST UNIT READY
		AtapiCdCommandResult err;
		if (!CheckReady(&err)) return err;
		return GoodNone();
	}
	case 0x03: { // REQUEST SENSE
		const std::size_t alloc = cdb[4];
		std::vector<std::uint8_t> out(18, 0);
		out[0] = 0x70; // Fixed format, current error
		out[2] = static_cast<std::uint8_t>(sense_key_ & 0x0fu);
		out[7] = 10; // Additional sense length
		out[12] = asc_;
		out[13] = ascq_;
		SetSense(0x00, 0x00, 0x00);
		unit_attention_ = false;
		AtapiCdCommandResult r = GoodDataIn(ClampAllocation(std::move(out), alloc));
		return r;
	}
	case 0x12: { // INQUIRY
		const std::size_t alloc = cdb[4];
		std::vector<std::uint8_t> out(36, 0);
		out[0] = 0x05; // Peripheral CD-ROM
		out[1] = 0x80; // Removable medium
		out[2] = 0x00; // ATAPI version
		out[3] = 0x02; // MMC/SPC-2 response format
		out[4] = 31;   // Additional length
		std::memcpy(&out[8],  "FES     ", 8);
		std::memcpy(&out[16], "pc386 CD-ROM    ", 16);
		std::memcpy(&out[32], "1.0 ", 4);
		return GoodDataIn(ClampAllocation(std::move(out), alloc));
	}
	case 0x1a: // MODE SENSE(6)
		return HandleModeSense(cdb, false);
	case 0x5a: // MODE SENSE(10)
		return HandleModeSense(cdb, true);
	case 0x55: { // MODE SELECT(10)
		const std::uint32_t param_len = ReadBe16(&cdb[7]);
		if (param_len == 0) return GoodNone();
		if (param_len < 8 || param_len > 256) {
			return CheckCondition(0x05, 0x24, 0x00);
		}
		AtapiCdCommandResult r;
		r.direction = generated::FesPc386AtapiCdDirOut;
		r.total_bytes = param_len;
		r.expects_data_out = true;
		return r;
	}
	case 0x1b: { // START STOP UNIT
		const bool loej = (cdb[4] & 0x02u) != 0;
		const bool start = (cdb[4] & 0x01u) != 0;
		if (loej && !start) {
			if (locked_) {
				return CheckCondition(0x05, 0x53, 0x02); // Medium Removal Prevented
			}
			EjectDisc();
		} else if (loej && start) {
			tray_open_ = false;
		}
		return GoodNone();
	}
	case 0x1e: { // PREVENT ALLOW MEDIUM REMOVAL
		locked_ = (cdb[4] & 0x01u) != 0;
		return GoodNone();
	}
	case 0x25: { // READ CAPACITY(10)
		AtapiCdCommandResult err;
		if (!CheckReady(&err)) return err;
		std::vector<std::uint8_t> out(8, 0);
		const std::uint32_t last_lba = disc_->total_sectors() > 0 ? (disc_->total_sectors() - 1u) : 0u;
		WriteBe32(&out[0], last_lba);
		WriteBe32(&out[4], generated::FesPc386AtapiCdSectorBytes);
		return GoodDataIn(std::move(out));
	}
	case 0x28: // READ(10)
		return HandleReadUser(ReadBe32(&cdb[2]), ReadBe16(&cdb[7]));
	case 0xa8: // READ(12)
		return HandleReadUser(ReadBe32(&cdb[2]), ReadBe32(&cdb[6]));
	case 0x2b: { // SEEK(10)
		AtapiCdCommandResult err;
		if (!CheckReady(&err)) return err;
		const std::uint32_t lba = ReadBe32(&cdb[2]);
		if (lba >= disc_->total_sectors()) {
			return CheckCondition(0x05, 0x21, 0x00);
		}
		current_lba_ = lba;
		if (audio_status_ == kAudioPlaying || audio_status_ == kAudioPaused) {
			audio_status_ = kAudioNoStatus;
			++audio_command_epoch_;
		}
		return GoodNone();
	}
	case 0x42: // READ SUB-CHANNEL
		return HandleReadSubChannel(cdb);
	case 0x43: // READ TOC/PMA/ATIP
		return HandleReadToc(cdb);
	case 0x44: // READ HEADER
		return HandleReadHeader(cdb);
	case 0x45: { // PLAY AUDIO(10)
		const std::uint32_t lba = ReadBe32(&cdb[2]);
		const std::uint32_t len = ReadBe16(&cdb[7]);
		return HandlePlayAudio(lba, len);
	}
	case 0x47: { // PLAY AUDIO MSF
		if (cdb[3] == 0xff && cdb[4] == 0xff && cdb[5] == 0xff) {
			AtapiCdCommandResult err;
			if (!CheckReady(&err)) return err;
			return GoodNone();
		}
		const std::uint32_t start = AtapiCdMsfToLba(cdb[3], cdb[4], cdb[5]);
		const std::uint32_t end = AtapiCdMsfToLba(cdb[6], cdb[7], cdb[8]);
		if (end < start) return CheckCondition(0x05, 0x24, 0x00);
		return HandlePlayAudio(start, end - start);
	}
	case 0xa5: { // PLAY AUDIO(12)
		const std::uint32_t lba = ReadBe32(&cdb[2]);
		const std::uint32_t len = ReadBe32(&cdb[6]);
		return HandlePlayAudio(lba, len);
	}
	case 0x4b: { // PAUSE / RESUME
		AtapiCdCommandResult err;
		if (!CheckReady(&err)) return err;
		const bool resume = (cdb[8] & 0x01u) != 0;
		if (!resume && audio_status_ == kAudioPlaying) {
			audio_status_ = kAudioPaused;
			++audio_command_epoch_;
		} else if (resume && audio_status_ == kAudioPaused) {
			audio_status_ = kAudioPlaying;
			++audio_command_epoch_;
		} else {
			return CheckCondition(0x05, 0x2c, 0x00); // Command Sequence Error
		}
		return GoodNone();
	}
	case 0x4e: { // STOP PLAY / SCAN
		AtapiCdCommandResult err;
		if (!CheckReady(&err)) return err;
		audio_status_ = kAudioNoStatus;
		++audio_command_epoch_;
		return GoodNone();
	}
	case 0x46: { // GET CONFIGURATION
		const std::uint8_t rt = cdb[1] & 0x03u;
		const std::uint16_t start_feature = ReadBe16(&cdb[2]);
		const std::size_t alloc = ReadBe16(&cdb[7]);
		std::vector<std::uint8_t> out(8, 0);
		if (has_disc()) WriteBe16(&out[6], 0x0008); // Current profile = CD-ROM
		auto append_feat = [&](std::uint16_t code, std::uint8_t ver_pers,
			const std::initializer_list<std::uint8_t>& body) {
			if (rt == 2 && code != start_feature) return;
			if (rt != 2 && code < start_feature) return;
			out.push_back(static_cast<std::uint8_t>(code >> 8));
			out.push_back(static_cast<std::uint8_t>(code & 0xff));
			out.push_back(ver_pers);
			out.push_back(static_cast<std::uint8_t>(body.size()));
			out.insert(out.end(), body.begin(), body.end());
		};
		// 0x0000 Profile List
		append_feat(0x0000, 0x03, {0x00, 0x08, has_disc() ? std::uint8_t(0x01) : std::uint8_t(0x00), 0x00});
		// 0x0001 Core
		append_feat(0x0001, 0x03, {0x00, 0x00, 0x00, 0x02}); // ATAPI physical interface
		// 0x0002 Morphing
		append_feat(0x0002, 0x03, {0x02, 0x00, 0x00, 0x00});
		// 0x0003 Removable Medium
		append_feat(0x0003, 0x03, {0x29, 0x00, 0x00, 0x00});
		// 0x0010 Random Readable
		append_feat(0x0010, has_disc() ? 0x01 : 0x00, {0x00, 0x00, 0x08, 0x00, 0x00, 0x01, 0x00, 0x00});
		WriteBe32(&out[0], static_cast<std::uint32_t>(out.size() - 4));
		return GoodDataIn(ClampAllocation(std::move(out), alloc));
	}
	case 0x4a: { // GET EVENT STATUS NOTIFICATION
		const std::uint8_t req_classes = cdb[4];
		const std::size_t alloc = ReadBe16(&cdb[7]);
		if ((req_classes & 0x10u) == 0) {
			std::vector<std::uint8_t> out(4, 0);
			out[2] = 0x80; // NEA
			out[3] = 0x10; // Supported: Media
			return GoodDataIn(ClampAllocation(std::move(out), alloc));
		}
		std::vector<std::uint8_t> out(8, 0);
		WriteBe16(&out[0], 6);
		out[2] = 0x04; // Media notification class
		out[3] = 0x10;
		out[4] = media_event_;
		out[5] = static_cast<std::uint8_t>((tray_open_ ? 0x01u : 0x00u) |
			(has_disc() ? 0x02u : 0x00u));
		media_event_ = 0;
		return GoodDataIn(ClampAllocation(std::move(out), alloc));
	}
	case 0xbd: { // MECHANISM STATUS
		const std::size_t alloc = ReadBe16(&cdb[8]);
		std::vector<std::uint8_t> out(8, 0);
		if (audio_status_ == kAudioPlaying) out[1] = 0x20;
		if (tray_open_) out[1] |= 0x10;
		out[5] = 0x01; // 1 slot
		return GoodDataIn(ClampAllocation(std::move(out), alloc));
	}
	case 0xb9: { // READ CD MSF
		const std::uint32_t start = AtapiCdMsfToLba(cdb[3], cdb[4], cdb[5]);
		const std::uint32_t end = AtapiCdMsfToLba(cdb[6], cdb[7], cdb[8]);
		if (end < start) return CheckCondition(0x05, 0x24, 0x00);
		return HandleReadCd(cdb, start, end - start);
	}
	case 0xbe: { // READ CD
		const std::uint32_t lba = ReadBe32(&cdb[2]);
		const std::uint32_t count = ReadBe24(&cdb[6]);
		return HandleReadCd(cdb, lba, count);
	}
	default:
		return CheckCondition(0x05, 0x20, 0x00); // Invalid Command Operation Code
	}
}

AtapiCdCommandResult AtapiCdDevice::FinishDataOut(const std::uint8_t cdb[12],
	const std::uint8_t* data, std::size_t size)
{
	if (cdb[0] != 0x55) { // MODE SELECT(10)
		return CheckCondition(0x05, 0x20, 0x00);
	}
	if (size < 8) {
		return CheckCondition(0x05, 0x1a, 0x00); // Parameter List Length Error
	}
	const std::size_t block_desc_len = ReadBe16(&data[6]);
	std::size_t off = 8 + block_desc_len;
	if (off > size) {
		return CheckCondition(0x05, 0x26, 0x00); // Invalid Field in Parameter List
	}
	while (off + 2 <= size) {
		const std::uint8_t code = static_cast<std::uint8_t>(data[off] & 0x3fu);
		const std::size_t page_len = data[off + 1];
		if (off + 2 + page_len > size) {
			return CheckCondition(0x05, 0x26, 0x00);
		}
		if (code == 0x0e && page_len >= 14) {
			for (int ch = 0; ch < 4; ++ch) {
				audio_control_.out_port_sel[ch] = data[off + 8 + ch * 2] & 0x0fu;
				audio_control_.volume[ch] = data[off + 9 + ch * 2];
			}
			++audio_command_epoch_;
		}
		off += 2 + page_len;
	}
	return GoodNone();
}

void AtapiCdWindowService::Init(std::uint8_t* region_base, std::size_t region_bytes)
{
	if (!region_base || region_bytes < kRequiredRegionBytes) return;
	std::memset(region_base, 0, generated::FesPc386AtapiCdControlBytes);
	std::uint16_t id[256];
	AtapiCdDevice::FillIdentifyPacket(id);
	std::memcpy(region_base + generated::FesPc386AtapiCdIdentifyOffset, id, sizeof(id));

	last_seq_ = 0;
	have_host_status_ = false;
	last_host_status_ = 0;
	active_ = false;
	waiting_data_out_ = false;
	produced_ = 0;
	ring_pos_ = 0;
	chunk_pos_ = 0;
	data_out_buf_.clear();
	cdda_state_ = CddaState::kIdle;
	cdda_start_paused_ = false;
	cdda_gen_ = 0;
	cdda_start_lba_ = 0;
	cdda_end_lba_ = 0;
	cdda_length_ = 0;
	cdda_produced_ = 0;
	cdda_consumed_ = 0;
	synced_play_seq_ = device_.audio_play_seq();
	synced_audio_epoch_ = device_.audio_command_epoch();
	UpdateHostStatus(region_base, region_bytes);
}

bool AtapiCdWindowService::UpdateHostStatus(std::uint8_t* region_base, std::size_t region_bytes)
{
	if (!region_base || region_bytes < kRequiredRegionBytes) return false;
	const std::uint8_t state = static_cast<std::uint8_t>(
		(device_.has_disc() ? generated::FesPc386AtapiCdMediaPresentBit : 0u) |
		(device_.tray_open() ? generated::FesPc386AtapiCdMediaTrayOpenBit : 0u));
	const std::uint64_t val = static_cast<std::uint64_t>(generated::FesPc386AtapiCdMagic) |
		(static_cast<std::uint64_t>(state) << 32) |
		(static_cast<std::uint64_t>(device_.media_gen()) << 40);
	if (have_host_status_ && val == last_host_status_) return false;
	StoreLe64(region_base, generated::FesPc386AtapiCdHostStatusOffset, val);
	last_host_status_ = val;
	have_host_status_ = true;
	return true;
}

void AtapiCdWindowService::PublishFinal(std::uint8_t* region_base, std::uint32_t seq,
	const AtapiCdCommandResult& r)
{
	const std::uint64_t w1 = static_cast<std::uint64_t>(r.asc) |
		(static_cast<std::uint64_t>(r.ascq) << 8);
	StoreLe64(region_base, generated::FesPc386AtapiCdFinalOffset + 8, w1);
	const std::uint64_t w0 = static_cast<std::uint64_t>(seq) |
		(static_cast<std::uint64_t>(r.status) << 32) |
		(static_cast<std::uint64_t>(r.sense_key & 0x0fu) << 40) |
		(static_cast<std::uint64_t>(r.error_flags & 0x0fu) << 48);
	StoreLe64(region_base, generated::FesPc386AtapiCdFinalOffset, w0);
}

bool AtapiCdWindowService::PumpDataIn(std::uint8_t* region_base)
{
	const std::uint64_t cons_word = LoadLe64(region_base, generated::FesPc386AtapiCdConsumedOffset);
	const std::uint32_t cons_seq = static_cast<std::uint32_t>(cons_word >> 32);
	const std::uint32_t consumed = (cons_seq == last_seq_) ? static_cast<std::uint32_t>(cons_word) : 0u;
	const std::uint32_t total = active_result_.total_bytes;
	bool progressed = false;

	if (produced_ < total && produced_ >= consumed) {
		auto& chunk = active_result_.data_in;
		// One chunk a poll, so that the core can stop a long read and CD audio goes on.
		if (chunk_pos_ == chunk.size() && produced_ - consumed < generated::FesPc386AtapiCdRingBytes) {
			chunk_pos_ = 0;
			AtapiCdCommandResult err;
			if (active_result_.status == generated::FesPc386AtapiCdStatusGood &&
				!device_.ReadNext(&active_result_.stream, &chunk, &err)) {
				// The response already gave the length: fill it up, and fail at the end.
				active_result_.status = err.status;
				active_result_.sense_key = err.sense_key;
				active_result_.asc = err.asc;
				active_result_.ascq = err.ascq;
				active_result_.error_flags = err.error_flags;
			}
			if (active_result_.status != generated::FesPc386AtapiCdStatusGood) {
				chunk.assign(std::min<std::uint32_t>(total - produced_, 64u << 10), 0);
			}
		}
		const std::uint32_t in_ring = produced_ - consumed;
		if (in_ring < generated::FesPc386AtapiCdRingBytes) {
			const std::uint32_t free_ring = generated::FesPc386AtapiCdRingBytes - in_ring;
			const std::uint32_t to_copy = std::min(
				static_cast<std::uint32_t>(chunk.size()) - chunk_pos_, free_ring);
			std::uint8_t* const ring_ptr = region_base +
				(generated::FesPc386AtapiCdRingOffset - generated::FesPc386AtapiCdControlOffset);
			const std::uint32_t first = std::min(to_copy,
				generated::FesPc386AtapiCdRingBytes - ring_pos_);
			std::memcpy(ring_ptr + ring_pos_, chunk.data() + chunk_pos_, first);
			if (to_copy > first) {
				std::memcpy(ring_ptr, chunk.data() + chunk_pos_ + first, to_copy - first);
			}
			chunk_pos_ += to_copy;
			ring_pos_ = (ring_pos_ + to_copy) % generated::FesPc386AtapiCdRingBytes;
			produced_ += to_copy;
			const std::uint64_t prod_word = static_cast<std::uint64_t>(produced_) |
				(static_cast<std::uint64_t>(last_seq_) << 32);
			StoreLe64(region_base, generated::FesPc386AtapiCdProducedOffset, prod_word);
			progressed = to_copy > 0;
		}
	}
	if (produced_ == total) {
		PublishFinal(region_base, last_seq_, active_result_);
		active_ = false;
		progressed = true;
	}
	return progressed;
}

bool AtapiCdWindowService::PumpDataOut(std::uint8_t* region_base)
{
	const std::uint64_t cons_word = LoadLe64(region_base, generated::FesPc386AtapiCdConsumedOffset);
	const std::uint32_t cons_seq = static_cast<std::uint32_t>(cons_word >> 32);
	if (cons_seq != last_seq_) return false;
	const std::uint32_t consumed = static_cast<std::uint32_t>(cons_word);
	const std::uint32_t total = active_result_.total_bytes;
	bool progressed = false;

	if (consumed > produced_ && produced_ < total) {
		const std::uint32_t target = std::min(consumed, total);
		const std::uint32_t to_copy = target - produced_;
		const std::uint8_t* const ring_ptr = region_base +
			(generated::FesPc386AtapiCdRingOffset - generated::FesPc386AtapiCdControlOffset);
		const std::uint32_t first = std::min(to_copy,
			generated::FesPc386AtapiCdRingBytes - ring_pos_);
		std::memcpy(data_out_buf_.data() + produced_, ring_ptr + ring_pos_, first);
		if (to_copy > first) {
			std::memcpy(data_out_buf_.data() + produced_ + first, ring_ptr, to_copy - first);
		}
		ring_pos_ = (ring_pos_ + to_copy) % generated::FesPc386AtapiCdRingBytes;
		produced_ += to_copy;
		const std::uint64_t prod_word = static_cast<std::uint64_t>(produced_) |
			(static_cast<std::uint64_t>(last_seq_) << 32);
		StoreLe64(region_base, generated::FesPc386AtapiCdProducedOffset, prod_word);
		progressed = to_copy > 0;
	}
	if (produced_ == total) {
		const AtapiCdCommandResult res = device_.FinishDataOut(
			active_cdb_, data_out_buf_.data(), data_out_buf_.size());
		PublishFinal(region_base, last_seq_, res);
		waiting_data_out_ = false;
		active_ = false;
		progressed = true;
	}
	return progressed;
}

void AtapiCdWindowService::WriteCddaCtl(std::uint8_t* region_base, bool play, bool pause) const
{
	const auto& ac = device_.audio_control();
	std::uint64_t val =
		(play ? static_cast<std::uint64_t>(generated::FesPc386AtapiCdCddaCtlPlayBit) : 0ull) |
		(pause ? static_cast<std::uint64_t>(generated::FesPc386AtapiCdCddaCtlPauseBit) : 0ull) |
		(static_cast<std::uint64_t>(ac.volume[0]) << 8) |
		(static_cast<std::uint64_t>(ac.volume[1]) << 16) |
		(static_cast<std::uint64_t>(ac.out_port_sel[0] & 0x0fu) << 24) |
		(static_cast<std::uint64_t>(ac.out_port_sel[1] & 0x0fu) << 28) |
		(static_cast<std::uint64_t>(cdda_gen_) << 32);
	StoreLe64(region_base, generated::FesPc386AtapiCdCddaCtlOffset, val);
}

bool AtapiCdWindowService::RefillCddaRing(std::uint8_t* region_base, std::uint32_t max_sectors)
{
	if (!device_.disc() || cdda_produced_ >= cdda_length_) return false;
	std::uint8_t* const ring_ptr = region_base +
		(generated::FesPc386AtapiCdCddaOffset - generated::FesPc386AtapiCdControlOffset);
	std::uint32_t written = 0;
	while (written < max_sectors &&
		cdda_produced_ < cdda_length_ &&
		cdda_produced_ < cdda_consumed_ + generated::FesPc386AtapiCdCddaSlots) {
		const std::uint32_t lba = cdda_start_lba_ + cdda_produced_;
		const std::uint32_t slot = cdda_produced_ % generated::FesPc386AtapiCdCddaSlots;
		std::uint8_t* const dst = ring_ptr +
			static_cast<std::size_t>(slot) * generated::FesPc386AtapiCdRawSectorBytes;
		if (!device_.disc()->ReadRaw2352(lba, dst)) {
			std::memset(dst, 0, generated::FesPc386AtapiCdRawSectorBytes);
		}
		++cdda_produced_;
		++written;
	}
	if (written == 0) return false;
	const std::uint64_t prod_w = static_cast<std::uint64_t>(cdda_produced_) |
		(static_cast<std::uint64_t>(cdda_gen_) << 32);
	StoreLe64(region_base, generated::FesPc386AtapiCdCddaProducedOffset, prod_w);
	return true;
}

void AtapiCdWindowService::StartCddaRange(std::uint8_t* region_base, std::uint32_t start_lba,
	std::uint32_t end_lba, bool paused)
{
	cdda_gen_ = static_cast<std::uint16_t>(cdda_gen_ + 1u);
	if (cdda_gen_ == 0u) cdda_gen_ = 1u;
	cdda_start_lba_ = start_lba;
	cdda_end_lba_ = end_lba;
	cdda_length_ = (end_lba > start_lba) ? (end_lba - start_lba) : 0u;
	cdda_produced_ = 0;
	cdda_consumed_ = 0;

	const std::uint64_t range_w = static_cast<std::uint64_t>(cdda_start_lba_) |
		(static_cast<std::uint64_t>(cdda_length_) << 32);
	StoreLe64(region_base, generated::FesPc386AtapiCdCddaRangeOffset, range_w);
	StoreLe64(region_base, generated::FesPc386AtapiCdCddaProducedOffset,
		static_cast<std::uint64_t>(cdda_gen_) << 32);
	const std::uint32_t initial = std::min<std::uint32_t>(
		cdda_length_, generated::FesPc386AtapiCdCddaStartWatermark);
	(void)RefillCddaRing(region_base, initial);
	WriteCddaCtl(region_base, true, paused);
	cdda_start_paused_ = paused;
	cdda_state_ = CddaState::kStarting;
	synced_play_seq_ = device_.audio_play_seq();
	synced_audio_epoch_ = device_.audio_command_epoch();
}

bool AtapiCdWindowService::PollCdda(std::uint8_t* region_base)
{
	const std::uint64_t pos_w = LoadLe64(region_base, generated::FesPc386AtapiCdCddaPositionOffset);
	const std::uint64_t stat_w = LoadLe64(region_base, generated::FesPc386AtapiCdCddaStatusOffset);
	const std::uint16_t pos_gen = static_cast<std::uint16_t>((pos_w >> 48) & 0xffffu);
	const std::uint32_t pos_consumed = static_cast<std::uint32_t>(pos_w);
	const std::uint16_t stat_gen = static_cast<std::uint16_t>((stat_w >> 32) & 0xffffu);
	const std::uint16_t stat_flags = static_cast<std::uint16_t>((stat_w >> 48) & 0xffffu);
	const bool core_idle = (stat_gen == cdda_gen_) &&
		((stat_flags & generated::FesPc386AtapiCdCddaStatusIdleBit) != 0);
	const bool core_done = (stat_gen == cdda_gen_) &&
		((stat_flags & generated::FesPc386AtapiCdCddaStatusDoneBit) != 0);

	const auto cur_status = device_.audio_status();
	const bool want_play = device_.has_disc() &&
		(cur_status == AtapiCdDevice::kAudioPlaying || cur_status == AtapiCdDevice::kAudioPaused);
	const bool new_play_cmd = device_.audio_play_seq() != synced_play_seq_;
	const bool new_epoch = device_.audio_command_epoch() != synced_audio_epoch_;
	bool progressed = false;

	if (cdda_state_ == CddaState::kStopping || cdda_state_ == CddaState::kStoppingForStart) {
		if (new_play_cmd && want_play) {
			cdda_state_ = CddaState::kStoppingForStart;
		} else if (!want_play) {
			cdda_state_ = CddaState::kStopping;
		}
		if (core_idle) {
			if (cdda_state_ == CddaState::kStoppingForStart && want_play) {
				StartCddaRange(region_base, device_.audio_start_lba(), device_.audio_end_lba(),
					cur_status == AtapiCdDevice::kAudioPaused);
			} else {
				cdda_state_ = CddaState::kIdle;
				synced_play_seq_ = device_.audio_play_seq();
				synced_audio_epoch_ = device_.audio_command_epoch();
			}
			progressed = true;
		}
		return progressed;
	}

	if (cdda_state_ == CddaState::kStarting) {
		if (stat_gen != cdda_gen_) {
			// Keep PlayBit=1 asserted until the FPGA adopts cdda_gen_ and publishes
			// CDDA_STATUS for it; otherwise a pre-poll PlayBit=0 STOP is ignored while
			// pc386_cdda is still !play_active.
			progressed |= RefillCddaRing(region_base, 16u);
			return progressed;
		}
		if (core_idle) {
			if (core_done && !new_play_cmd && want_play) {
				cdda_consumed_ = cdda_length_;
				const std::uint32_t cur_lba = (cdda_length_ == 0u) ? cdda_start_lba_ : (cdda_end_lba_ - 1u);
				device_.SyncAudioPosition(cur_lba, true);
				synced_audio_epoch_ = device_.audio_command_epoch();
			}
			WriteCddaCtl(region_base, false, false);
			cdda_state_ = CddaState::kIdle;
		} else {
			cdda_state_ = cdda_start_paused_ ? CddaState::kPaused : CddaState::kPlaying;
		}
		progressed = true;
	}

	if (cdda_state_ == CddaState::kPlaying || cdda_state_ == CddaState::kPaused) {
		if (pos_gen == cdda_gen_) {
			const std::uint32_t consumed_now = std::min(pos_consumed, cdda_length_);
			const bool completed = core_done || (cdda_length_ > 0 && consumed_now >= cdda_length_);
			if (consumed_now != cdda_consumed_ || completed) {
				cdda_consumed_ = consumed_now;
				if (!new_play_cmd && want_play) {
					const std::uint32_t cur_lba = (cdda_length_ == 0u) ? cdda_start_lba_ :
						(completed ? (cdda_end_lba_ - 1u) : (cdda_start_lba_ + cdda_consumed_));
					device_.SyncAudioPosition(cur_lba, completed);
					synced_audio_epoch_ = device_.audio_command_epoch();
				}
				if (completed) {
					WriteCddaCtl(region_base, false, false);
					cdda_state_ = CddaState::kIdle;
					progressed = true;
					if (!new_play_cmd) return progressed;
				} else {
					progressed = true;
				}
			}
		}
	}

	if (new_play_cmd || new_epoch) {
		if (want_play) {
			if (cdda_state_ == CddaState::kIdle) {
				StartCddaRange(region_base, device_.audio_start_lba(), device_.audio_end_lba(),
					cur_status == AtapiCdDevice::kAudioPaused);
				return true;
			} else if (new_play_cmd) {
				WriteCddaCtl(region_base, false, false);
				cdda_state_ = CddaState::kStoppingForStart;
				synced_play_seq_ = device_.audio_play_seq();
				synced_audio_epoch_ = device_.audio_command_epoch();
				return true;
			} else {
				const bool pause_now = (cur_status == AtapiCdDevice::kAudioPaused);
				WriteCddaCtl(region_base, true, pause_now);
				cdda_state_ = pause_now ? CddaState::kPaused : CddaState::kPlaying;
				synced_audio_epoch_ = device_.audio_command_epoch();
			}
			progressed = true;
		} else {
			if (cdda_state_ == CddaState::kPlaying || cdda_state_ == CddaState::kPaused) {
				WriteCddaCtl(region_base, false, false);
				cdda_state_ = CddaState::kStopping;
				progressed = true;
			}
			synced_play_seq_ = device_.audio_play_seq();
			synced_audio_epoch_ = device_.audio_command_epoch();
		}
	}

	if (cdda_state_ == CddaState::kPlaying || cdda_state_ == CddaState::kPaused) {
		progressed |= RefillCddaRing(region_base, 16u);
	}
	return progressed;
}

bool AtapiCdWindowService::StopAudioAndWaitIdle(std::uint8_t* region_base,
	std::size_t region_bytes, unsigned timeout_ms)
{
	if (!region_base || region_bytes < kRequiredRegionBytes) return true;
	if (cdda_state_ == CddaState::kIdle) return true;
	if (cdda_state_ != CddaState::kStarting) {
		WriteCddaCtl(region_base, false, false);
		cdda_state_ = CddaState::kStopping;
	}
	const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(timeout_ms);
	for (;;) {
		const std::uint64_t stat_w = LoadLe64(region_base, generated::FesPc386AtapiCdCddaStatusOffset);
		const std::uint16_t stat_gen = static_cast<std::uint16_t>((stat_w >> 32) & 0xffffu);
		const std::uint16_t stat_flags = static_cast<std::uint16_t>((stat_w >> 48) & 0xffffu);
		const bool gen_idle = (stat_gen == cdda_gen_) &&
			((stat_flags & generated::FesPc386AtapiCdCddaStatusIdleBit) != 0);
		if (cdda_state_ == CddaState::kStarting) {
			if (stat_gen == cdda_gen_) {
				WriteCddaCtl(region_base, false, false);
				if (gen_idle) {
					cdda_state_ = CddaState::kIdle;
					synced_play_seq_ = device_.audio_play_seq();
					synced_audio_epoch_ = device_.audio_command_epoch();
					return true;
				}
				cdda_state_ = CddaState::kStopping;
			}
		} else if (gen_idle) {
			cdda_state_ = CddaState::kIdle;
			synced_play_seq_ = device_.audio_play_seq();
			synced_audio_epoch_ = device_.audio_command_epoch();
			return true;
		}
		if (std::chrono::steady_clock::now() >= deadline) {
			return false;
		}
		std::this_thread::sleep_for(std::chrono::microseconds(250));
	}
}

bool AtapiCdWindowService::Poll(std::uint8_t* region_base, std::size_t region_bytes)
{
	if (!region_base || region_bytes < kRequiredRegionBytes) return false;
	bool progressed = UpdateHostStatus(region_base, region_bytes);

	const std::uint64_t req_w0 = LoadLe64(region_base, generated::FesPc386AtapiCdRequestOffset);
	const std::uint32_t req_seq = static_cast<std::uint32_t>(req_w0);
	const std::uint8_t flags = static_cast<std::uint8_t>((req_w0 >> 48) & 0xffu);

	if (req_seq != last_seq_) {
		last_seq_ = req_seq;
		active_ = false;
		waiting_data_out_ = false;
		produced_ = 0;
		ring_pos_ = 0;
		chunk_pos_ = 0;
		data_out_buf_.clear();
		StoreLe64(region_base, generated::FesPc386AtapiCdProducedOffset,
			static_cast<std::uint64_t>(req_seq) << 32);

		if (flags & generated::FesPc386AtapiCdReqFlagAbort) {
			device_.ResetDevice();
			UpdateHostStatus(region_base, region_bytes);
			const std::uint64_t resp_w1 = 0;
			StoreLe64(region_base, generated::FesPc386AtapiCdResponseOffset + 8, resp_w1);
			const std::uint64_t resp_w0 = static_cast<std::uint64_t>(req_seq) |
				(static_cast<std::uint64_t>(generated::FesPc386AtapiCdDirNone) << 32);
			StoreLe64(region_base, generated::FesPc386AtapiCdResponseOffset, resp_w0);
			AtapiCdCommandResult r;
			r.direction = generated::FesPc386AtapiCdDirNone;
			r.status = generated::FesPc386AtapiCdStatusGood;
			PublishFinal(region_base, req_seq, r);
			(void)PollCdda(region_base);
			return true;
		}

		const std::uint64_t pkt_lo = LoadLe64(region_base, generated::FesPc386AtapiCdRequestOffset + 8);
		const std::uint64_t pkt_hi = LoadLe64(region_base, generated::FesPc386AtapiCdRequestOffset + 16);
		for (int i = 0; i < 8; ++i) active_cdb_[i] = static_cast<std::uint8_t>(pkt_lo >> (i * 8));
		for (int i = 0; i < 4; ++i) active_cdb_[8 + i] = static_cast<std::uint8_t>(pkt_hi >> (i * 8));

		active_result_ = device_.ExecutePacket(active_cdb_);
		UpdateHostStatus(region_base, region_bytes);

		StoreLe64(region_base, generated::FesPc386AtapiCdResponseOffset + 8,
			static_cast<std::uint64_t>(active_result_.total_bytes));
		const std::uint64_t resp_w0 = static_cast<std::uint64_t>(req_seq) |
			(static_cast<std::uint64_t>(active_result_.direction) << 32);
		StoreLe64(region_base, generated::FesPc386AtapiCdResponseOffset, resp_w0);

		if (active_result_.expects_data_out) {
			active_ = true;
			waiting_data_out_ = true;
			data_out_buf_.assign(active_result_.total_bytes, 0);
			PumpDataOut(region_base);
		} else if (active_result_.direction == generated::FesPc386AtapiCdDirIn &&
			active_result_.total_bytes > 0) {
			active_ = true;
			PumpDataIn(region_base);
		} else {
			PublishFinal(region_base, req_seq, active_result_);
		}
		(void)PollCdda(region_base);
		return true;
	}

	if (active_) {
		if (waiting_data_out_) progressed |= PumpDataOut(region_base);
		else progressed |= PumpDataIn(region_base);
	}
	progressed |= PollCdda(region_base);
	return progressed;
}

} // namespace native
} // namespace mister
