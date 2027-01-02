// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "de25_nds_endpoint.hpp"
#include "native/core_data.hpp"

#include <thread>

#if defined(__linux__)
#include <cerrno>
#include <sys/syscall.h>

// Match the descriptor reopened for the published file, leaving the
// writable temporary and the parent directory syncs alone.
static bool fail_published_sync = false;
extern "C" int fsync(int fd)
{
	struct stat st = {};
	if (fail_published_sync && !fstat(fd, &st) && S_ISREG(st.st_mode) &&
		(fcntl(fd, F_GETFL) & O_ACCMODE) == O_RDONLY) {
		fail_published_sync = false;
		errno = EIO;
		return -1;
	}
	return static_cast<int>(syscall(SYS_fsync, fd));
}
#endif

namespace {
using namespace mister_test::nds;
using namespace mister;
using namespace mister::native;
constexpr std::uint64_t deadline = 200;

std::string Title(const NdsFiles& files)
{
	return files.data_root + "/fes.nds/" + GameDataNamespace("fes.nds", files.game_id);
}

void FirstBoot(const std::string& card, const NdsFiles& files)
{
	WriteFile(card, Guest(1));
	De25NdsImage image;
	auto bad = files;
	for (const auto* id : {"", "..", "a/b", "-guest", "two--games"}) {
		bad.game_id = id;
		assert(image.Open(card, 512, bad).code == ErrorCode::save_failed);
	}
	bad = files;
	bad.data_root += "/missing";
	assert(image.Open(card, 512, bad).code == ErrorCode::save_failed);
	assert(access(bad.data_root.c_str(), F_OK) != 0 && errno == ENOENT);
	const auto parent = files.data_root + "/fes.nds";
	assert(!symlink(".", parent.c_str()));
	assert(image.Open(card, 512, files).code == ErrorCode::save_failed);
	assert(!unlink(parent.c_str()));
	// Concurrent admission can create either directory first. Ownership
	// still transfers at LoadImage only, covered by Persist below.
	auto admit = [&] {
		De25NdsImage other;
		assert(other.Open(card, 512, files).ok());
	};
	std::thread first(admit);
	admit();
	first.join();
	assert(access(BackupFile(Title(files), Guest(1)).c_str(), F_OK) != 0 && errno == ENOENT);
	bad.data_root = files.data_root + "/alias";
	assert(!symlink(".", bad.data_root.c_str()));
	assert(image.Open(card, 512, bad).code == ErrorCode::save_failed);
	assert(!unlink(bad.data_root.c_str()));

	// The protocol accepts 256-byte slugs. Keep even the last byte in
	// the identity while fitting each directory on the DE25 FAT volume.
	auto a = files, b = files;
	a.game_id.assign(256, 'a');
	b.game_id = a.game_id;
	b.game_id.back() = 'b';
	assert(image.Open(card, 512, a).ok());
	assert(image.Open(card, 512, b).ok());
	image.Close();
	assert(!rmdir(Title(a).c_str()) && !rmdir(Title(b).c_str()));
	a.game_id += 'a';
	assert(image.Open(card, 512, a).code == ErrorCode::save_failed);
}

void Admission(const std::string& card, const NdsFiles& files)
{
	De25NdsImage image;
	WriteFile(card, Guest(1));
	for (std::size_t capacity : {512,8192,65536,262144,524288,1048576})
		assert(image.Open(card, capacity, files).ok());
	assert(!image.Open(card, 4096, files).ok());
	assert(!image.Open(Title(files), 512, files).ok());
	auto bad = Guest(1);
	Put(bad, 0x2c, 0x80000000);
	WriteFile(card,bad);
	assert(!image.Open(card, 512, files).ok());
	bad = Guest(1);
	Put(bad, 0x34, 0x02000000);
	Put(bad, 0x38, 0x02000000);
	WriteFile(card,bad);
	assert(!image.Open(card, 512, files).ok());
	WriteFile(card, Guest(1));
	auto wrong = files;
	wrong.bios9 = card;
	assert(!image.Open(card, 512, wrong).ok());
	const auto backup = BackupFile(Title(files), Guest(1));
	WriteFile(backup, Bytes(511));
	assert(!image.Open(card, 512, files).ok());
	assert(!unlink(backup.c_str()) && !symlink(card.c_str(), backup.c_str()));
	assert(!image.Open(card, 512, files).ok());
	assert(!unlink(backup.c_str()));
	assert(image.Open(card, 512, files).ok());
	TestClock clock;
	LoaderPort port(clock);
	De25NdsLoader loader(port,clock);
	assert(!truncate(card.c_str(), 511));
	assert(!loader.LoadImage(image, deadline).ok() && !port.writes);
}

void SystemFiles(const std::string& card, const std::string& directory)
{
	NdsFiles files;
	files.firmware = directory + "/profile";
	files.bios7 = directory + "/bank7";
	files.bios9 = directory + "/bank9";
	WriteFile(card, Guest(1));
	WriteFile(files.bios7, Bytes(16384, 0x17));
	WriteFile(files.bios9, Bytes(4096, 0x19));
	Bytes profile(262144);
	Put(profile,0x20,0xffff);
	WriteFile(files.firmware,profile);
	De25NdsImage image;
	assert(!image.Open(card, 8192, files).ok());
	Put(profile,0x20,0x7fc0);
	// Screen points (64,64) and (255,191) are one-based in the firmware.
	Put(profile,0x3fe58,0x02340123);
	Put(profile,0x3fe5c,0x0eee4040);
	Put(profile,0x3fe60,0xbfff0ddd);
	profile[0x3fe00] = 0x7a;
	Put(profile,0x3fe70,0x864f0000);
	WriteFile(files.firmware,profile);
	assert(image.Open(card,8192,files).ok());
	TestClock clock;
	LoaderPort p(clock);
	De25NdsLoader loader(p,clock);
	assert(loader.LoadImage(image,deadline).ok());
	assert(p.reg[4] == 10 && p.ram[0x3ffc80] == 0x7a && p.ram[0x93fe00] == 0x7a);
	assert(p.ram[0x430000] == 0x17 && p.ram[0x434fff] == 0x19);
	image.Close();
	assert(!loader.SetTouch(64,64,true,deadline).ok());
	p.grant = true;
	assert(loader.StartGuest(deadline).ok());
	assert(loader.SetTouch(0,0,true,deadline).ok() && p.reg[9] == 0x80000000);
	assert(loader.SetTouch(63,63,true,deadline).ok() && p.reg[9] == 0x82340123);
	assert(loader.SetTouch(254,190,true,deadline).ok() && p.reg[9] == 0x8ddd0eee);
	assert(loader.SetTouch(255,191,true,deadline).ok() && p.reg[9] == 0x8df40f00);
	assert(loader.SetTouch(255,191,false,deadline).ok() && !p.reg[9]);
	assert(loader.StopAndSave(deadline).ok());
	for (const auto& file : {files.firmware, files.bios7, files.bios9}) assert(!unlink(file.c_str()));
}

void BadTransfers(const std::string& card)
{
	WriteFile(card, Guest(2));
	De25NdsImage image;
	TestClock clock;
	LoaderPort p(clock);
	De25NdsLoader l(p,clock);
	assert(!l.LoadImage(image,deadline).ok());
	assert(image.Open(card,512).ok());
	assert(!l.LoadImage(image,clock.now).ok() && !p.reads);
	p.bad_version = true;
	assert(l.LoadImage(image,deadline).code == ErrorCode::core_mismatch && !p.writes);
	p.bad_version = false;
	p.ready = false;
	clock.step = 1000000;
	assert(!l.LoadImage(image,110).ok() && !p.writes);
	clock.step = 0;
	p.ready = true;
	p.expire_addr = 0x40000004;
	assert(!l.LoadImage(image,deadline).ok() && p.cursor() == 0x40000008);
	clock.now = 100;
	p.expire_addr = 0;
	p.corrupt = true;
	assert(!l.LoadImage(image,deadline).ok() && !l.active());
	assert(!l.StartGuest(deadline).ok() && !p.starts);
	p.corrupt = false;
	clock.valid = false;
	assert(l.LoadImage(image,deadline).ok() && l.active());
	assert(p.reg[12] == 0x06000000 && p.reg[13] == 0x000101);
	assert(l.StopAndSave(deadline).ok() && !l.active());
}

void CardIsolation(const std::string& card, const NdsFiles& files)
{
	// Same library entry, header and length. Only the last byte differs.
	const auto a = Guest(65536 - 1024 + 3);
	auto b = a;
	b.back() ^= 1;
	const auto first = BackupFile(Title(files), a);
	const auto second = BackupFile(Title(files), b);
	TestClock clock;
	LoaderPort p(clock);
	p.card.resize(a.size()+3);
	p.grant = true;
	De25NdsLoader loader(p,clock);
	De25NdsImage image, rival;
	auto launch = [&](std::size_t capacity, unsigned expected) {
		assert(image.Open(card,capacity,files).ok());
		assert(loader.LoadImage(image,deadline).ok());
		image.Close();
		assert(Get(p.ram,0x800000) == expected);
		assert(loader.StartGuest(deadline).ok());
	};
	WriteFile(card,a);
	launch(8192,0xffffffff);
	assert(loader.StopAndSave(deadline).ok());
	assert(access(first.c_str(),F_OK) != 0 && errno == ENOENT);

	launch(512,0xffffffff); // A first boot without writes did not fix the size.
	Put(p.ram,0x800000,0x11223344);
	assert(rival.Open(card,8192,files).ok()); // No save on disk yet.
	assert(loader.StopAndSave(deadline).ok());
	const auto writes = p.writes;
	assert(loader.LoadImage(rival,deadline).code == ErrorCode::save_failed && p.writes == writes);
	for (unsigned size : {8192,65536,262144,524288,1048576})
		assert(rival.Open(card,size,files).code == ErrorCode::save_failed);
	const auto saved = ReadFile(first);
	assert(saved.size() == 512 && Get(saved,0) == 0x11223344);

	WriteFile(card,b);
	launch(512,0xffffffff);
	Put(p.ram,0x800000,0x55667788);
	assert(loader.StopAndSave(deadline).ok() && ReadFile(first) == saved);
	WriteFile(card,a);
	launch(512,0x11223344);
	Put(p.ram,0x800000,0xffffffff); // Erasing an existing save is a real write.
	assert(loader.StopAndSave(deadline).ok() && ReadFile(first) == Bytes(512,0xff));
	assert(image.Open(card,8192,files).code == ErrorCode::save_failed);
	WriteFile(card,b);
	launch(512,0x55667788);
	assert(loader.StopAndSave(deadline).ok());
	assert(!unlink(first.c_str()) && !unlink(second.c_str()));
}

void Persist(const std::string& card, const NdsFiles& files)
{
	const auto rom = Guest(3);
	const auto backup = BackupFile(Title(files), rom);
	WriteFile(card, rom);
	De25NdsImage image, rival;
	TestClock clock;
	LoaderPort p(clock);
	De25NdsLoader l(p,clock), other(p,clock);
	assert(image.Open(card,512,files).ok() && rival.Open(card,512,files).ok());
	assert(l.LoadImage(image,deadline).ok());
	image.Close(); // No dangling image or directory reference.
	assert(l.active() && p.loaded());
	assert(Get(p.ram,0) == 0xeafffffe && Get(p.ram,0x400000) == 0xeafffffe);
	assert(Get(p.ram,0x3ffe24) == 0x02000000 && Get(p.ram,0x3ffe34) == 0x03800000);
	assert(Get(p.ram,0x418000) == 0xcccccccc && Get(p.ram,0x435000) == 0xcccccccc);
	assert(Get(p.ram,0x800000) == 0xffffffff && Get(p.ram,0x800200) == 0xcccccccc);
	assert(Get(p.ram,0x900000) == 0xffffffff);
	assert(std::equal(rom.begin(), rom.end(), p.card.begin()) && p.card[rom.size()] == 0x71);
	assert(p.reg[4] == 1 && p.reg[12] == 0x04175245 && p.reg[13] == 0x240229);
	assert(!l.StartGuest(deadline).ok() && !p.starts);
	NdsControls c;
	c.keys = 0xc03; c.lid_closed = c.pause = c.pen_down = true;
	c.touch_x = 0x123; c.touch_y = 0x456; c.mic_sample = -2048;
	assert(l.ApplyControls(c,deadline).ok());
	assert(p.reg[8] == 0x3c03 && p.reg[9] == 0x84560123 && p.reg[10] == 0x800);
	c.mic_sample = -2049;
	assert(!l.ApplyControls(c,deadline).ok());
	c.mic_sample = 0; c.touch_x = 4096;
	assert(!l.ApplyControls(c,deadline).ok() && p.reg[10] == 0x800);
	assert(!l.ApplyController(0,0xfff,deadline).ok()); // No controller before RUN.
	p.grant = true;
	assert(l.StartGuest(deadline).ok() && p.starts == 1);
	const auto before_touch = p.writes;
	assert(l.SetTouch(64,64,true,deadline).ok() && p.reg[9] == 0x85800480);
	assert(!l.SetTouch(256,0,true,deadline).ok());
	assert(!l.SetTouch(0,192,true,deadline).ok());
	assert(l.SetTouch(1,1,true,clock.NowMs()).code == ErrorCode::io_failed);
	assert(p.reg[9] == 0x85800480 && p.writes == before_touch + 1);
	// Preserve the diagnostic A/B/X/Y, lid, pause, mic and the newer pen
	// sample. A missed deadline must not latch a press for the other pad.
	assert(l.ApplyController(1,0x800,clock.NowMs()).code == ErrorCode::io_failed);
	assert(l.ApplyController(0,0x110,deadline).ok() && p.reg[8] == 0x3c03);
	assert(l.ApplyController(1,0x408,deadline).ok() && p.reg[8] == 0x3e13);
	assert(p.reg[9] == 0x85800480 && p.reg[10] == 0x800 && p.writes == before_touch + 3);
	assert(l.SetTouch(0,0,false,deadline).ok());
	assert(p.reg[8] == 0x3e13 && !p.reg[9] && p.reg[10] == 0x800);
	assert(l.ApplyControls({},deadline).ok() && p.reg[8] == 0xa12 && !p.reg[9] && !p.reg[10]);
	assert(l.ApplyController(1,0,deadline).ok() && p.reg[8] == 0x802);
	assert(l.ApplyController(0,0,deadline).ok() && !p.reg[8]);
	Put(p.ram,0x800000,0x76543210);
	p.ram[0x8001ff] = 0x78;
	p.fail_stop = true;
	assert(!l.StopAndSave(deadline).ok() && l.active() && p.running);
	assert(!l.SetTouch(0,0,true,deadline).ok());
	assert(!l.ApplyController(0,0xfff,deadline).ok() && !p.reg[8]);
	assert(l.LoadImage(rival,deadline).code == ErrorCode::busy);
	assert(other.LoadImage(rival,deadline).code == ErrorCode::busy);
	// Admission may overlap a previous owner. The new session must wait
	// to claim the directory and restore the newest successful save.
	assert(image.Open(card,512,files).ok());
	assert(other.LoadImage(image,deadline).code == ErrorCode::busy);
	assert(!l.ApplyControls({},deadline).ok() && !l.StartGuest(deadline).ok());
	p.fail_stop = false;
	p.window_idle = false;
	clock.step = 1000000;
	assert(!l.StopAndSave(111).ok() && l.active() && !p.running);
	clock.step = 0;
	p.window_idle = true;
	p.fail_addr = 0x40800020;
	assert(l.StopAndSave(deadline).phase == "mmio" && l.active());
	assert(access(backup.c_str(),F_OK) != 0 && p.stops == 2);
	p.fail_addr = 0;
	// A conflicting writer must not be overwritten. Restore the original
	// absence and retry after the hardware mapping can no longer be used.
	WriteFile(backup,Bytes(512,0x99));
	assert(l.StopAndSave(deadline).code == ErrorCode::stale_revision && l.active());
	assert(ReadFile(backup) == Bytes(512,0x99));
	assert(!unlink(backup.c_str()));
	p.block_mmio = true;
	Put(p.ram,0x800000,0);
	assert(!l.StopAndSave(clock.now).ok() && l.active());
	clock.expire_on_create = backup;
	assert(!l.StopAndSave(deadline).ok() && l.active());
	struct stat committed = {}, retried = {};
	assert(!stat(backup.c_str(), &committed));
	clock.expire_on_create.clear();
	assert(l.StopAndSave(deadline).ok() && !l.active());
	assert(!stat(backup.c_str(), &retried) && committed.st_ino == retried.st_ino);
	assert(l.StopAndSave(deadline).ok());
	const Bytes saved = ReadFile(backup);
	assert(Get(saved,0) == 0x76543210 && saved.size() == 512 && saved[511] == 0x78);
	p.block_mmio = false;
	assert(other.LoadImage(image,deadline).ok());
	assert(rival.Open(card,512,files).ok()); // Existing backup is still owned.
	assert(Get(p.ram,0x800000) == 0x76543210 && p.ram[0x8001ff] == 0x78);
	p.fail_run = true;
	assert(!other.StartGuest(deadline).ok() && p.running && other.active());
	assert(!other.StartGuest(deadline).ok() && p.starts == 2);
	const int old = open(backup.c_str(),O_RDONLY);
	assert(old >= 0);
	Put(p.ram,0x800000,0x11223344);
#if defined(__linux__)
	fail_published_sync = true;
	assert(other.StopAndSave(deadline).code == ErrorCode::save_failed);
	assert(!fail_published_sync && other.active() && !stat(backup.c_str(), &committed));
	assert(l.LoadImage(rival,deadline).code == ErrorCode::busy);
	p.block_mmio = true;
#endif
	assert(other.StopAndSave(deadline).ok() && !other.active());
#if defined(__linux__)
	assert(!stat(backup.c_str(), &retried) && committed.st_ino == retried.st_ino);
	p.block_mmio = false;
#endif
	Bytes unchanged(512);
	assert(read(old,unchanged.data(),512) == 512 && unchanged == saved);
	assert(!close(old));
	assert(Get(ReadFile(backup),0) == 0x11223344);
	p.fail_run = false;
	assert(l.LoadImage(rival,deadline).ok() && l.StartGuest(deadline).ok());
	assert(Get(p.ram,0x800000) == 0x11223344);
	assert(!stat(backup.c_str(), &committed) && l.StopAndSave(deadline).ok());
	assert(!stat(backup.c_str(), &retried) && committed.st_ino == retried.st_ino);
	assert(l.LoadImage(rival,deadline).ok() && l.StartGuest(deadline).ok());
	p.ack_fault = true;
	Put(p.ram,0x800000,0);
	assert(!l.StopAndSave(deadline).ok() && l.active());
	assert(!l.StopAndSave(deadline).ok() && l.active());
	assert(!l.SetTouch(0,0,true,deadline).ok());
	assert(l.LoadImage(rival,deadline).code == ErrorCode::busy);
	assert(other.LoadImage(rival,deadline).code == ErrorCode::busy);
	assert(Get(ReadFile(backup),0) == 0x11223344);
}

} // namespace

int main()
{
	const char* tmp = std::getenv("TMPDIR");
	std::string pattern = std::string(tmp ? tmp : "/tmp") + "/nds-runtime-XXXXXX";
	const char* dir = mkdtemp(&pattern[0]);
	assert(dir);
	NdsFiles files;
	files.data_root = dir;
	files.game_id = "guest";
	std::ofstream(files.data_root + "/OWNER") << "owner: fes-nds / runtime unit test\n"
		"purpose: synthetic image and backup\nwhen: after unit test\n";
	const auto card = files.data_root + "/guest.nds";
	FirstBoot(card, files);
	Admission(card, files);
	SystemFiles(card, files.data_root);
	BadTransfers(card);
	CardIsolation(card, files);
	Persist(card, files);
	assert(!unlink(BackupFile(Title(files), Guest(3)).c_str()));
	assert(!rmdir(Title(files).c_str()));
	assert(!rmdir((files.data_root + "/fes.nds").c_str()));
	for (const auto* name : {"/guest.nds","/OWNER"})
		assert(!unlink((files.data_root+name).c_str()));
	assert(!rmdir(dir));
	std::puts("PASS DS card and system files, bounded upload, controls, STOP, atomic save, card isolation, same-title replacement, retry and fault retention");
}
