// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/core_data.hpp"
#include "native/sha256.hpp"
#include "native/de25_nds_display.hpp"
#include "native/de25_nds_loader.hpp"
#include "native/generated/fes_de25_nds_loader.hpp"
#include "native/hardware.hpp"
#include "native/linux/mmio.hpp"
#include "native/de25_nds_stream.hpp"

#include <fcntl.h>
#include <sys/file.h>
#include <sys/stat.h>
#include <unistd.h>

#include <algorithm>
#include <atomic>
#include <cerrno>
#include <chrono>
#include <thread>

namespace mister { namespace native {
namespace {

using namespace generated;
using nds::Bytes;

constexpr auto kReady = FesDe25NdsLoaderStatusMemoryReady | FesDe25NdsLoaderStatusDrained;
constexpr auto kIdle = FesDe25NdsLoaderSessionDrained | FesDe25NdsLoaderSessionWindowIdle;
constexpr auto kStaged = kReady | FesDe25NdsLoaderStatusStaging | FesDe25NdsLoaderStatusLoaded;
constexpr int kRead = O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK;

struct Fd {
	explicit Fd(int value = -1) : fd(value) {}
	~Fd() { if (fd >= 0) close(fd); }
	Fd(const Fd&) = delete;
	Fd& operator=(const Fd&) = delete;
	int fd;
};

struct File {
	Fd handle;
	struct stat initial = {};

	void Open(const std::string& path, std::size_t minimum, std::size_t maximum)
	{
		if (path.find('\0') != std::string::npos ||
			(handle.fd = open(path.c_str(), kRead)) < 0 ||
			fstat(handle.fd, &initial) || !S_ISREG(initial.st_mode) || initial.st_size < 0 ||
			file_size() < minimum || file_size() > maximum)
			throw Error{ErrorCode::invalid_request, "invalid DS media file or size", "admission"};
	}

	std::uint64_t file_size() const { return initial.st_size; }

	void CheckUnchanged() const
	{
		struct stat st = {};
		if (fstat(handle.fd, &st) || st.st_size != initial.st_size ||
			st.st_ctim.tv_sec != initial.st_ctim.tv_sec || st.st_ctim.tv_nsec != initial.st_ctim.tv_nsec)
			throw Error{ErrorCode::io_failed, "DS media changed during admission or upload", "media"};
	}

	Error ReadExact(std::uint64_t offset, std::uint8_t* out, std::size_t count) const
	{
		if (offset > file_size() || count > file_size() - offset)
			return {ErrorCode::invalid_request, "DS media read beyond end", "media"};
		while (count) {
			const auto n = pread(handle.fd, out, count, static_cast<off_t>(offset));
			if (n < 0 && errno == EINTR) continue;
			if (n <= 0) return {ErrorCode::io_failed, "short DS media read", "media"};
			out += n;
			count -= n;
			offset += n;
		}
		return {};
	}
};

// A library ID may survive replacement of the card at the same path.
// Hash the admitted descriptor before inspecting its save. A different
// capacity for the same card must still fail the exact-length check.
std::string BackupName(const File& card)
{
	Sha256 hash;
	Bytes block(65536);
	for (std::size_t offset = 0; offset < card.file_size();) {
		const auto n = std::min<std::size_t>(block.size(), card.file_size()-offset);
		const auto error = card.ReadExact(offset, block.data(), n);
		if (!error.ok()) throw error;
		hash.Update(block.data(), n);
		offset += n;
	}
	card.CheckUnchanged();
	return Sha256Hex(hash.Final()) + ".bin";
}

Bytes SystemFile(const std::string& path, std::size_t size)
{
	if (path.empty()) return {};
	File file;
	file.Open(path, size, size);
	Bytes data(size);
	auto err = file.ReadExact(0, data.data(), size);
	if (!err.ok()) throw err;
	file.CheckUnchanged();
	return data;
}

// Translate the family's throwing image API back to the runtime Error contract.
// Preserve transport errors and their phases through the streaming callbacks.
template<class Work>
Error Checked(ErrorCode code, const char* phase, Work work)
{
	try {
		work();
		return {};
	} catch (const Error& error) {
		return error;
	} catch (const std::exception& ex) {
		return {code, ex.what(), phase};
	}
}

struct Port {
	Mmio& io;
	Clock& clock;
	const std::uint64_t deadline, start_ms, start_ns;

	Port(Mmio& io, Clock& clock, std::uint64_t deadline)
		: io(io), clock(clock), deadline(deadline), start_ms(clock.NowMs()), start_ns(clock.MonotonicNs()) {}

	void Budget() const
	{
		if (start_ms >= deadline || clock.NowMs() >= deadline ||
			(clock.MonotonicNs() - start_ns) / 1000000 >= deadline - start_ms)
			throw Error{ErrorCode::io_failed, "DS loader deadline expired", "transport"};
	}

	Error Read32(std::uint32_t reg, std::uint32_t* value)
	{
		Budget();
		auto err = io.Read32(reg, value);
		if (!err.ok()) throw err;
		return {};
	}

	Error Write32(std::uint32_t reg, std::uint32_t value)
	{
		Budget();
		auto err = io.Write32(reg, value);
		if (!err.ok()) throw err;
		return {};
	}

	std::uint32_t Read(std::uint32_t reg)
	{
		std::uint32_t value;
		Read32(reg, &value);
		return value;
	}

	void Probe()
	{
		if (Read(FesDe25NdsLoaderIdOffset) != FesDe25NdsLoaderId ||
			Read(FesDe25NdsLoaderVersionOffset) != FesDe25NdsLoaderVersion)
			throw Error{ErrorCode::core_mismatch, "DS loader identity or version mismatch", "identity"};
	}

	// Bank B and the HPS window drain independently. A guest memory fault
	// can arrive with STOP's final response, including during a flash erase.
	void WaitStopped()
	{
		for (;;) {
			const auto status = Read(FesDe25NdsLoaderStatusOffset);
			const auto session = Read(FesDe25NdsLoaderSessionStatusOffset);
			if ((status & FesDe25NdsLoaderStatusMemoryFault) ||
				(session & FesDe25NdsLoaderSessionMemoryFault))
				throw Error{ErrorCode::io_failed, "DS memory fault", "transport"};
			if ((status & FesDe25NdsLoaderStatusRunning) || (session & FesDe25NdsLoaderSessionRunning))
				throw Error{ErrorCode::busy, "DS guest still running", "transport"};
			if ((status & kReady) == kReady && (session & kIdle) == kIdle) return;
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		}
	}

	void Touch(std::uint16_t x, std::uint16_t y, bool down)
	{
		Write32(FesDe25NdsLoaderTouchOffset, x | (std::uint32_t(y) << FesDe25NdsLoaderTouchYShift) |
			(down ? FesDe25NdsLoaderPenDown : 0));
	}

	std::uint32_t Controls(const NdsControls& c, std::uint16_t pads)
	{
		if (c.keys > FesDe25NdsLoaderKeysMask || c.touch_x > FesDe25NdsLoaderTouchXMask ||
			c.touch_y > (FesDe25NdsLoaderTouchYMask >> FesDe25NdsLoaderTouchYShift) ||
			c.mic_sample < -2048 || c.mic_sample > 2047)
			throw Error{ErrorCode::invalid_request, "DS input out of range", "input"};
		Touch(c.touch_x, c.touch_y, c.pen_down);
		Write32(FesDe25NdsLoaderMicOffset, std::uint32_t(c.mic_sample) & FesDe25NdsLoaderMicMask);
		const auto keys = c.keys | (c.lid_closed ? FesDe25NdsLoaderLidClosed : 0) |
			(c.pause ? FesDe25NdsLoaderPause : 0);
		Write32(FesDe25NdsLoaderKeysOffset, keys | pads);
		return keys;
	}

	void SeedRtc()
	{
		std::tm t = {};
		if (!clock.LocalTime(&t) || t.tm_year < 100 || t.tm_year > 199) {
			t = {};
			t.tm_year = 100;
			t.tm_mday = 1;
			t.tm_wday = 6;
		}
		auto bcd = [](unsigned value) { return value / 10 * 16 + value % 10; };
		Write32(FesDe25NdsLoaderRtcLowOffset, bcd(t.tm_wday) << 24 | bcd(t.tm_hour) << 16 |
			bcd(t.tm_min) << 8 | bcd(std::min(t.tm_sec, 59)));
		Write32(FesDe25NdsLoaderRtcHighOffset, bcd(t.tm_year - 100) << 16 |
			bcd(t.tm_mon + 1) << 8 | bcd(t.tm_mday));
	}
};

[[noreturn]] void SaveFailed(const char* message)
{
	throw Error{ErrorCode::save_failed, message, "save"};
}

// Independent open file descriptions let the same image be admitted twice
// without allowing two sessions to own its per-game directory concurrently.
int Acquire(int directory)
{
	int fd = openat(directory, ".", kRead | O_DIRECTORY);
	if (fd < 0) SaveFailed("cannot reopen DS save directory");
	if (flock(fd, LOCK_EX | LOCK_NB)) {
		const int reason = errno;
		close(fd);
		if (reason == EWOULDBLOCK) throw Error{ErrorCode::busy, "DS backup in use", "save"};
		SaveFailed("cannot lock DS save directory");
	}
	return fd;
}

void ValidateBackup(const struct stat& st, std::size_t capacity)
{
	if (!S_ISREG(st.st_mode) || st.st_nlink != 1 || st.st_size != static_cast<off_t>(capacity))
		SaveFailed("invalid DS backup type or length");
}

Bytes ReadBackup(int directory, const std::string& backup, std::size_t capacity, bool sync = false)
{
	File file;
	file.handle.fd = openat(directory, backup.c_str(), kRead);
	if (file.handle.fd < 0) {
		if (errno == ENOENT) return {};
		SaveFailed("cannot open DS backup");
	}
	if (fstat(file.handle.fd, &file.initial)) SaveFailed("cannot inspect DS backup");
	ValidateBackup(file.initial, capacity);
	Bytes data(capacity);
	if (!file.ReadExact(0, data.data(), data.size()).ok()) SaveFailed("short DS backup read");
	file.CheckUnchanged();
	// On VFAT rename can leave the file metadata dirty at its new slot.
	// Directory fsync alone does not write that inode.
	if (sync && fsync(file.handle.fd)) SaveFailed("cannot sync published DS backup");
	return data;
}

std::string CreateTemporary(int directory, Fd& file)
{
	static std::atomic<unsigned> serial{0};
	for (unsigned attempt = 0; attempt < 32; ++attempt) {
		const auto name = ".backup." + std::to_string(getpid()) + "." + std::to_string(++serial);
		file.fd = openat(directory, name.c_str(), O_WRONLY | O_CLOEXEC | O_NOFOLLOW | O_CREAT | O_EXCL, 0600);
		if (file.fd >= 0) return name;
		if (errno != EEXIST) break;
	}
	SaveFailed("cannot create DS backup");
}

// Admission can overlap the outgoing game. Exercise the same directory
// without locking it or opening, replacing or caching the live backup.
void CheckWritable(int directory)
{
	Fd probe;
	const auto name = CreateTemporary(directory, probe);
	const unsigned char byte = 0;
	ssize_t n;
	do {
		n = write(probe.fd, &byte, 1);
	} while (n < 0 && errno == EINTR);
	const bool synced = n == 1 && fsync(probe.fd) == 0;
	if (unlinkat(directory, name.c_str(), 0) || fsync(directory) || !synced)
		SaveFailed("cannot write and sync DS save directory");
}

// The destination remains untouched until the complete snapshot is durable.
// File and directory syncs can be retried after a successful rename.
void ReplaceBackup(int directory, const std::string& backup,
	const Bytes& before, const Bytes& data, Port& port)
{
	if (before == data) return;
	Fd tmp;
	const auto name = CreateTemporary(directory, tmp);
	try {
		for (std::size_t offset = 0; offset < data.size();) {
			port.Budget();
			const auto n = write(tmp.fd, data.data()+offset, std::min<std::size_t>(16384, data.size()-offset));
			if (n < 0 && errno == EINTR) continue;
			if (n <= 0) SaveFailed("cannot write DS backup");
			offset += n;
		}
		if (fsync(tmp.fd)) SaveFailed("cannot sync DS backup");
		const int closed = close(tmp.fd);
		tmp.fd = -1;
		if (closed) SaveFailed("cannot close DS backup");
		if (ReadBackup(directory, backup, data.size()) != before)
			throw Error{ErrorCode::stale_revision, "DS backup changed during play", "save"};
		port.Budget();
		if (renameat(directory, name.c_str(), directory, backup.c_str())) SaveFailed("cannot replace DS backup");
	} catch (...) {
		unlinkat(directory, name.c_str(), 0);
		throw;
	}
}

} // namespace

struct De25NdsImage::Data {
	File card;
	Fd directory;
	std::string backup_name;
	std::size_t capacity = 0;
	std::uint32_t media = 0;
	std::unique_ptr<nds::LaunchImage<File>> upload;
};

De25NdsImage::De25NdsImage() = default;
De25NdsImage::~De25NdsImage() = default;
void De25NdsImage::Close() { data_.reset(); }

Error De25NdsImage::Open(const std::string& card, std::size_t save_bytes, const NdsFiles& files)
{
	Close();
	return Checked(ErrorCode::invalid_request, "admission", [&] {
		auto data = std::make_unique<Data>();
		data->capacity = save_bytes;
		data->media = nds::save_kind(save_bytes) | (files.firmware.empty() ? 0u : FesDe25NdsLoaderFirmwarePresent);
		data->card.Open(card, FesDe25NdsLoaderCardMinBytes, FesDe25NdsLoaderCardMaxBytes);
		data->upload = std::make_unique<nds::LaunchImage<File>>(data->card, save_bytes,
			SystemFile(files.firmware, FesDe25NdsLoaderFirmwareBytes),
			SystemFile(files.bios7, FesDe25NdsLoaderBios7Bytes),
			SystemFile(files.bios9, FesDe25NdsLoaderBios9Bytes));
		data->card.CheckUnchanged();
		if (!files.data_root.empty() || !files.game_id.empty()) {
			const auto opened = CoreDataFile::OpenBackupDirectory(files.data_root, "fes.nds",
				files.game_id, &data->directory.fd);
			if (!opened.ok()) SaveFailed(opened.message.c_str());
			// A replacement may be admitted before the outgoing guest stops.
			// Snapshot neither its bytes nor its lock until LoadImage.
			struct stat st = {};
			data->backup_name = data->upload->image().initial_public_save.empty() ?
				BackupName(data->card) : "4b465345.public.sav";
			if (fstatat(data->directory.fd, data->backup_name.c_str(), &st, AT_SYMLINK_NOFOLLOW) == 0) {
				ValidateBackup(st, save_bytes);
				if (st.st_dev == data->card.initial.st_dev && st.st_ino == data->card.initial.st_ino)
					SaveFailed("DS card and backup must be distinct");
			} else if (errno != ENOENT) SaveFailed("cannot inspect DS backup");
			CheckWritable(data->directory.fd);
		}
		data_ = std::move(data);
	});
}

struct De25NdsLoader::Session {
	enum Phase { staged, running, stopping, draining, publishing, syncing } phase = staged;
	Fd directory;
	std::string backup_name;
	std::uint32_t card_size = 0, media = 0;
	std::uint32_t control_keys = 0;
	std::uint16_t pad_keys[2] = {};
	std::uint16_t adc_x[kNdsWidth], adc_y[kNdsHeight];
	Bytes original, backup;
	bool save = false;

	void Snapshot(Port& port)
	{
		auto verify = [&] {
			port.Probe();
			port.WaitStopped();
			if (port.Read(FesDe25NdsLoaderStatusOffset) != kReady ||
				port.Read(FesDe25NdsLoaderCardBytesOffset) != card_size ||
				port.Read(FesDe25NdsLoaderMediaOffset) != media)
				SaveFailed("DS media changed before backup");
		};
		verify();
		port.Write32(FesDe25NdsLoaderCursorOffset, FesDe25NdsLoaderSaveBase);
		for (std::size_t offset = 0; offset < backup.size(); offset += 4)
			nds::store(backup, offset, port.Read(FesDe25NdsLoaderDataOffset));
		if (port.Read(FesDe25NdsLoaderCursorOffset) != FesDe25NdsLoaderSaveBase + backup.size())
			SaveFailed("wrong DS backup cursor");
		verify();
		// An untouched first boot must not pin a guessed capacity.
		// An erase of a previously saved card still needs publication.
		if (original.empty() && std::all_of(backup.begin(), backup.end(),
				[](std::uint8_t b) { return b == 0xff; })) save = false;
	}
};

De25NdsLoader::De25NdsLoader(Mmio& mmio, Clock& clock) : mmio_(mmio), clock_(clock) {}
De25NdsLoader::~De25NdsLoader() = default;

bool De25NdsLoader::active() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	return bool(session_);
}

Error De25NdsLoader::LoadImage(const De25NdsImage& image, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (session_) return {ErrorCode::busy, "previous DS session still owns the loader", "load"};
	if (!image.data_) return {ErrorCode::invalid_request, "no admitted DS image", "admission"};
	return Checked(ErrorCode::io_failed, "load", [&] {
		Port port(mmio_, clock_, deadline);
		port.Budget();
		const auto& data = *image.data_;
		data.card.CheckUnchanged();
		auto pending = std::make_unique<Session>();
		// Calibration follows the exact firmware profile staged for this
		// guest. The caller can close the image immediately after staging.
		const auto& boot = data.upload->image();
		for (unsigned x = 0; x < kNdsWidth; ++x) pending->adc_x[x] = boot.adc(0, x);
		for (unsigned y = 0; y < kNdsHeight; ++y) pending->adc_y[y] = boot.adc(1, y);
		pending->card_size = data.card.file_size();
		pending->media = data.media;
		if (data.directory.fd >= 0) {
			pending->directory.fd = Acquire(data.directory.fd);
			pending->backup_name = data.backup_name;
			pending->original = ReadBackup(pending->directory.fd, pending->backup_name, data.capacity);
			pending->backup.resize(data.capacity);
		}
		port.Probe();
		port.WaitStopped();
		data.upload->stage(port, clock_, deadline, pending->original.empty() ? nullptr : &pending->original);
		data.card.CheckUnchanged();
		port.Controls({}, 0);
		port.SeedRtc();
		port.Budget();
		session_ = std::move(pending);
	});
}

Error De25NdsLoader::StartGuest(std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!session_ || session_->phase != Session::staged)
		return {ErrorCode::invalid_request, "DS image is not staged", "start"};
	return Checked(ErrorCode::io_failed, "start", [&] {
		Port port(mmio_, clock_, deadline);
		port.Probe();
		if (port.Read(FesDe25NdsLoaderStatusOffset) != kStaged ||
			port.Read(FesDe25NdsLoaderSessionStatusOffset) != (kIdle | FesDe25NdsLoaderSessionGrantValid))
			throw Error{ErrorCode::busy, "DS staging or window grant incomplete", "start"};
		// A failing RUN transaction may already have released the guest.
		// Only STOP may resolve that uncertainty, even when the caller retries.
		session_->phase = Session::stopping;
		session_->save = session_->directory.fd >= 0;
		port.Write32(FesDe25NdsLoaderCmdOffset, FesDe25NdsLoaderCmdRun);
		if (port.Read(FesDe25NdsLoaderStatusOffset) !=
				(FesDe25NdsLoaderStatusMemoryReady | FesDe25NdsLoaderStatusRunning) ||
			(port.Read(FesDe25NdsLoaderSessionStatusOffset) & ~FesDe25NdsLoaderSessionWindowIdle) !=
				(FesDe25NdsLoaderSessionGrantValid | FesDe25NdsLoaderSessionRunning))
			throw Error{ErrorCode::io_failed, "DS launch not confirmed", "start"};
		port.Budget();
		session_->phase = Session::running;
	});
}

Error De25NdsLoader::SetTouch(unsigned x, unsigned y, bool down, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!session_ || session_->phase != Session::running || x >= kNdsWidth || y >= kNdsHeight)
		return {ErrorCode::invalid_request, "DS stylus is unavailable or outside the LCD", "input"};
	return Checked(ErrorCode::io_failed, "input", [&] {
		Port port(mmio_, clock_, deadline);
		port.Touch(down ? session_->adc_x[x] : 0, down ? session_->adc_y[y] : 0, down);
		port.Budget();
	});
}

Error De25NdsLoader::ApplyController(std::uint8_t index, std::uint16_t buttons, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!session_ || session_->phase != Session::running || index >= 2 || buttons > kControllerButtonMask)
		return {ErrorCode::invalid_request, "invalid or inactive DS controller", "input"};
	// Protocol 2 bit order: Up, Down, Left, Right, A, B, Select, Start, X, Y, L, R.
	// The loader uses the DS KEYINPUT and EXTKEYIN order, active high. A pad's
	// A, B, X and Y are its bottom, right, left and top buttons, where a real DS
	// has B, A, Y and X.
	constexpr unsigned key_bits[] = {6, 7, 5, 4, 1, 0, 2, 3, 11, 10, 9, 8};
	std::uint16_t keys = 0;
	for (unsigned bit : key_bits) {
		keys |= (buttons & 1u) << bit;
		buttons >>= 1;
	}
	return Checked(ErrorCode::io_failed, "input", [&] {
		Port port(mmio_, clock_, deadline);
		port.Write32(FesDe25NdsLoaderKeysOffset, session_->control_keys | session_->pad_keys[index ^ 1] | keys);
		session_->pad_keys[index] = keys;
		port.Budget();
	});
}

Error De25NdsLoader::ApplyControls(const NdsControls& controls, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!session_ || (session_->phase != Session::staged && session_->phase != Session::running))
		return {ErrorCode::invalid_request, "DS input is unavailable", "input"};
	return Checked(ErrorCode::io_failed, "input", [&] {
		Port port(mmio_, clock_, deadline);
		session_->control_keys = port.Controls(controls, session_->pad_keys[0] | session_->pad_keys[1]);
		port.Budget();
	});
}

Error De25NdsLoader::StopAndSave(std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!session_) return {};
	return Checked(ErrorCode::save_failed, "save", [&] {
		Port port(mmio_, clock_, deadline);
		auto& s = *session_;
		if (s.phase < Session::draining) {
			s.phase = Session::stopping;
			port.Probe();
			port.Write32(FesDe25NdsLoaderCmdOffset, FesDe25NdsLoaderCmdStop);
			s.phase = Session::draining;
		}
		if (s.phase == Session::draining) {
			if (s.save) s.Snapshot(port);
			else port.WaitStopped();
			s.phase = Session::publishing;
		}
		// Once captured, retries operate on this snapshot, never on a new guest.
		port.Budget();
		if (s.save && s.phase == Session::publishing) {
			ReplaceBackup(s.directory.fd, s.backup_name, s.original, s.backup, port);
			s.phase = Session::syncing;
		}
		if (s.save) {
			if (ReadBackup(s.directory.fd, s.backup_name, s.backup.size(), true) != s.backup)
				throw Error{ErrorCode::stale_revision, "DS backup changed during save", "save"};
			if (fsync(s.directory.fd)) SaveFailed("cannot sync DS save directory");
			port.Budget();
		}
		session_.reset();
	});
}

} } // namespace mister::native
