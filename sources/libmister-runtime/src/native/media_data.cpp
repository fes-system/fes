// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/media_data.hpp"
#include "native/generated/fes_de25_save_memory.hpp"
#include "native/mister_cartridge.hpp"
#include "native/mister_psx.hpp"
#include "native/mister_sd.hpp"
#include "native/sha256.hpp"
#include <algorithm>
#include <atomic>
#include <cerrno>
#include <cstring>
#include <dirent.h>
#include <fcntl.h>
#include <sys/file.h>
#include <sys/stat.h>
#include <unistd.h>
namespace mister { namespace native { namespace {
const std::string kGbaSramLayout = "mister.gba.sram";
const std::string kGbaFlashLayout = "mister.gba.flash";
const std::string kGbaFlashRtcLayout = "mister.gba.flash-rtc";
const std::string kGbaEepromLayout = "mister.gba.eeprom";

std::size_t GbaLayoutSize(MediaDataLayout layout)
{
    switch (layout) {
    case MediaDataLayout::gba_sram: return kGbaBackupBytes;
    case MediaDataLayout::gba_flash: return kGbaFlashBytes;
    case MediaDataLayout::gba_flash_rtc: return kGbaFlashRtcBytes;
    case MediaDataLayout::gba_eeprom: return kGbaEepromBytes;
    default: return 0;
    }
}

const std::string& GbaLayoutName(MediaDataLayout layout)
{
    if (layout == MediaDataLayout::gba_eeprom) return kGbaEepromLayout;
    if (layout == MediaDataLayout::gba_flash) return kGbaFlashLayout;
    if (layout == MediaDataLayout::gba_flash_rtc) return kGbaFlashRtcLayout;
    return kGbaSramLayout;
}
const std::string kMegaCdBramLayout = "mister.megacd.bram";
const std::string kPceBramLayout = "mister.pce.bram";
const std::string kPsxMemcardLayout = "mister.psx.memcard";
const std::string kNesSramLayout = "mister.nes.sram";
const std::string kSnesSramLayout = "mister.snes.sram";
const std::string kGameBoySramLayout = "mister.gameboy.sram";
const std::string kSramLayout = "mister.megadrive.sram";
const std::string kLayout = "fes.atari-st-floppy.image";
const std::string kC64Layout = "fes.c64-disk.image";
const std::string kPcxtLayout = "fes.pcxt-floppy.image";
const std::string kPc386Layout = "fes.pc386-floppy.image";
// Records whose magic alone names the layout, with a payload of any size up
// to a maximum: a ZX81 tape, a MiSTer port's save as its core wrote it, and a
// FES machine's save memory.
struct SizedLayout {
    MediaDataLayout layout;
    std::string magic, name;
    std::size_t maximum;
};
const SizedLayout kTapeLayout = {MediaDataLayout::zx81_tape, "FESTAPE1", "fes.zx81-tape.image", 16384};
const SizedLayout kMisterSaveLayout = {MediaDataLayout::mister_save, "FESMSAV1", "mister.save.image", kMisterSaveMaximumBytes};
const SizedLayout kSaveMemoryLayout = {MediaDataLayout::save_memory, "FESSAVM1", "fes.save-memory.image", generated::FesDe25SaveMemoryMaxBytes};
Error Bad(const char* text) { return {ErrorCode::corrupt_data, text, "media_data"}; }
Error Incompatible(const char* text) { return {ErrorCode::incompatible_data, text, "media_data"}; }
Error Io(const char* text) { return {ErrorCode::save_failed, text, "media_data"}; }
std::array<std::uint8_t,32> Hash(const void* bytes, std::size_t size) {
    Sha256 hash; hash.Update(bytes,size); return hash.Final();
}
std::array<std::uint8_t,32> Hash(const std::string& text) { return Hash(text.data(),text.size()); }
void Word(std::vector<unsigned char>* b, unsigned word) { b->push_back(word); b->push_back(word>>8); }
unsigned Word(const std::vector<unsigned char>& b, std::size_t at) { return unsigned(b[at]) | unsigned(b[at+1])<<8; }
bool SameIdentity(const MediaDataIdentity& a, const MediaDataIdentity& b) {
    return a.core_id == b.core_id && a.game_id == b.game_id && a.base_media_id == b.base_media_id && a.unit == b.unit;
}
bool Digest(const std::string& text) {
    if (text.size()!=64) return false;
    for (char c:text) if (!((c>='0'&&c<='9')||(c>='a'&&c<='f'))) return false;
    return true;
}
std::vector<unsigned char> DigestBytes(const std::string& text) {
    std::vector<unsigned char> bytes;
    for (unsigned at=0;at<64;at+=2) bytes.push_back(static_cast<unsigned char>(std::stoul(text.substr(at,2),nullptr,16)));
    return bytes;
}
class FD {
public:
	explicit FD(int value) : value(value) {}
	~FD()
	{
		if (value >= 0)
			close(value);
	}
	int value;
};
class Lock {
public:
	explicit Lock(int fd, int mode) : fd_(fd), ok_(flock(fd, mode) == 0) {}
	~Lock()
	{
		if (ok_)
			flock(fd_, LOCK_UN);
	}
	bool ok() const
	{
		return ok_;
	}

private:
	int fd_;
	bool ok_;
};
bool Decimal(const std::string& text, std::size_t begin, std::size_t end)
{
	if (begin >= end || end > text.size())
		return false;
	for (std::size_t at = begin; at < end; ++at)
		if (text[at] < '0' || text[at] > '9')
			return false;
	return true;
}
bool StaleMediaTemporary(const std::string& name)
{
	static const char* prefixes[] = {".record-", ".probe-", ".chunk-"};
	for (const char* prefix : prefixes) {
		const std::size_t length = std::strlen(prefix);
		if (name.compare(0, length, prefix) != 0)
			continue;
		const std::size_t hyphen = name.find('-', length);
		return hyphen != std::string::npos && Decimal(name, length, hyphen) &&
			Decimal(name, hyphen + 1, name.size());
	}
	return false;
}
Error SweepStaleMediaTemps(int directory)
{
	Lock lock(directory, LOCK_EX);
	if (!lock.ok())
		return Io("cannot lock media-data namespace");
	const int copy = openat(directory, ".", O_RDONLY | O_DIRECTORY | O_CLOEXEC);
	if (copy < 0)
		return Io("cannot scan media-data namespace");
	DIR* dir = fdopendir(copy);
	if (!dir) {
		close(copy);
		return Io("cannot scan media-data namespace");
	}
	std::vector<std::string> stale;
	while (true) {
		errno = 0;
		const dirent* entry = readdir(dir);
		if (!entry) {
			if (errno != 0) {
				closedir(dir);
				return Io("cannot scan media-data namespace");
			}
			break;
		}
		const std::string name(entry->d_name);
		if (StaleMediaTemporary(name))
			stale.push_back(name);
	}
	if (closedir(dir) != 0)
		return Io("cannot scan media-data namespace");
	bool removed = false;
	Error error;
	for (const std::string& name : stale) {
		if (unlinkat(directory, name.c_str(), 0) != 0) {
			if (errno == ENOENT)
				continue;
			error = Io("cannot remove stale media-data temporary");
			break;
		}
		removed = true;
	}
	if (removed && fsync(directory) != 0 && error.ok())
		error = Io("cannot sync media-data namespace after removing temporaries");
	return error;
}
 } // namespace
bool ValidMediaDataIdentity(const MediaDataIdentity& id) {
    // Unit 0, or the PC floppy namespace a machine with fes.media.pc-floppy uses.
    if ((id.unit!=0 && id.unit!=kPc386FloppyNamespaceUnit) || id.core_id.empty() || id.core_id.size()>96 ||
        !Digest(id.base_media_id)) return false;
    if (id.core_id.front()<'a'||id.core_id.front()>'z') return false;
    for(char c:id.core_id) if(!((c>='a'&&c<='z')||(c>='0'&&c<='9')||c=='.'||c=='_'||c=='-')) return false;
    return ValidLibraryGameID(id.game_id);
}
std::string MediaDataNamespace(const MediaDataIdentity& id) {
    const std::string name=std::string("fes-media-data-v1")+'\0'+id.core_id+'\0'+id.game_id+'\0'+
        std::to_string(id.unit)+'\0'+id.base_media_id;
    return Sha256Hex(Hash(name));
}
static Error EncodeSized(const SizedLayout& layout, const MediaDiskRecord& record, std::vector<unsigned char>* output) {
    if (record.bytes.empty() || record.bytes.size() > layout.maximum) return Bad("invalid media-data payload size");
    std::vector<unsigned char> bytes(layout.magic.begin(), layout.magic.end());
    for (const auto& digest : {Hash(record.identity.core_id), Hash(record.identity.game_id)})
        bytes.insert(bytes.end(), digest.begin(), digest.end());
    const auto base = DigestBytes(record.identity.base_media_id);
    bytes.insert(bytes.end(), base.begin(), base.end());
    Word(&bytes, record.identity.unit); Word(&bytes, 1); Word(&bytes, 0); Word(&bytes, layout.name.size());
    Word(&bytes, record.bytes.size()); Word(&bytes, record.bytes.size() >> 16);
    bytes.insert(bytes.end(), layout.name.begin(), layout.name.end());
    bytes.insert(bytes.end(), record.bytes.begin(), record.bytes.end());
    const auto sum = Hash(bytes.data(), bytes.size());
    bytes.insert(bytes.end(), sum.begin(), sum.end());
    *output = std::move(bytes);
    return {};
}
static Error DecodeSized(const SizedLayout& layout, const std::vector<unsigned char>& bytes, const MediaDataIdentity& id, MediaDiskRecord* output) {
    const std::size_t envelope = 116 + layout.name.size() + 32;
    if (bytes.size() <= envelope || bytes.size() > envelope + layout.maximum)
        return Bad("invalid media-data envelope or size");
    const auto sum = Hash(bytes.data(), bytes.size() - 32);
    if (!std::equal(sum.begin(), sum.end(), bytes.end() - 32)) return Bad("media-data checksum mismatch");
    const auto core = Hash(id.core_id), game = Hash(id.game_id);
    const auto base = DigestBytes(id.base_media_id);
    const std::size_t size = Word(bytes, 112) | (Word(bytes, 114) << 16);
    if (!std::equal(core.begin(), core.end(), bytes.begin() + 8) ||
        !std::equal(game.begin(), game.end(), bytes.begin() + 40) ||
        !std::equal(base.begin(), base.end(), bytes.begin() + 72) || Word(bytes, 104) != id.unit)
        return Incompatible("media-data identity mismatch");
    if (Word(bytes, 106) != 1 || Word(bytes, 108) != 0 || Word(bytes, 110) != layout.name.size() ||
        bytes.size() != envelope + size ||
        !std::equal(layout.name.begin(), layout.name.end(), bytes.begin() + 116))
        return Incompatible("media-data layout mismatch");
    MediaDiskRecord record;
    record.identity = id;
    record.layout = layout.layout;
    record.bytes.assign(bytes.begin() + 116 + layout.name.size(), bytes.end() - 32);
    record.revision = Sha256Hex(Hash(bytes.data(), bytes.size()));
    *output = std::move(record);
    return {};
}
Error EncodeMediaData(const MediaDiskRecord& record,std::vector<unsigned char>* output) {
    if(!output||!ValidMediaDataIdentity(record.identity)) return Bad("invalid media-data identity");
    // A port behind the MiSTer shell shares its core ID with a DE10 profile
    // whose layout has a fixed size, so its own layout goes first.
    if (record.layout == MediaDataLayout::mister_save) {
        if (record.identity.core_id.compare(0, 7, "mister.")) return Incompatible("MiSTer save identity mismatch");
        return EncodeSized(kMisterSaveLayout, record, output);
    }
    const auto gba_size = GbaLayoutSize(record.layout);
    const bool gba = gba_size != 0;
    if (gba != (record.identity.core_id == "mister.gba")) return Incompatible("GBA backup identity mismatch");
    const bool megacd = record.layout == MediaDataLayout::megacd_bram;
    if (megacd != (record.identity.core_id == "mister.megacd")) return Incompatible("Sega CD backup identity mismatch");
    const bool pce = record.layout == MediaDataLayout::pce_bram;
    if (pce != (record.identity.core_id == "mister.pce")) return Incompatible("PC Engine backup identity mismatch");
    const bool psx = record.layout == MediaDataLayout::psx_memcard;
    if (psx != (record.identity.core_id == kMisterPsxCoreId)) return Incompatible("PSX memory card identity mismatch");
    const bool nes = record.layout == MediaDataLayout::nes_sram;
    if (nes != (record.identity.core_id == "mister.nes")) return Incompatible("NES backup identity mismatch");
    const bool snes = record.layout == MediaDataLayout::snes_sram;
    if (snes != (record.identity.core_id == "mister.snes")) return Incompatible("SNES backup identity mismatch");
    const bool gb = record.layout == MediaDataLayout::gameboy_sram;
    if (gb != (record.identity.core_id == "mister.gameboy")) return Incompatible("Game Boy backup identity mismatch");
    const bool sram = record.layout == MediaDataLayout::megadrive_sram;
    if (sram != (record.identity.core_id == "mister.megadrive")) return Incompatible("cartridge backup identity mismatch");
    if ((gba && record.bytes.size() != gba_size) || (megacd && record.bytes.size() != kMegaCdBackupBytes) || (pce && record.bytes.size() != kPceBackupBytes) || (psx && record.bytes.size() != kPsxMemcardBytes) || (nes && record.bytes.size() != kNesBackupBytes) || (snes && record.bytes.size() != kSnesBackupBytes) || (sram && record.bytes.size() != kMegaDriveBackupBytes) || (gb && record.bytes.size() != kGameBoyBackupBytes)) return Bad("invalid cartridge backup size");
    if (record.layout == MediaDataLayout::gba_flash_rtc && !HasGbaRtcFooter(record.bytes)) return Bad("invalid GBA RTC sector");
    if (record.layout == MediaDataLayout::zx81_tape) return EncodeSized(kTapeLayout, record, output);
    if (record.layout == MediaDataLayout::save_memory) return EncodeSized(kSaveMemoryLayout, record, output);
    const bool c64 = record.layout == MediaDataLayout::c64_disk;
    const bool pcxt = record.layout == MediaDataLayout::pcxt_floppy;
    const bool pc386 = record.layout == MediaDataLayout::pc386_floppy;
    if ((c64 && record.bytes.size() != generated::FesComputerC64DiskBytes) ||
        (pcxt && record.bytes.size() != generated::FesComputerPcxtFloppyBytes) ||
        (pc386 && !PcFloppySizeAdmitted(record.bytes.size())) ||
        (!c64 && !pcxt && !pc386 && !sram && !gb && !snes && !nes && !pce && !psx && !megacd && !gba && (record.bytes.size()>generated::FesComputerAtariStFloppyGeometryMaxBytes || !InferAtariStGeometry(record.bytes.size())))) return Bad("invalid media-data payload size");
    const std::string& layout = gba ? GbaLayoutName(record.layout) : megacd ? kMegaCdBramLayout : pce ? kPceBramLayout : psx ? kPsxMemcardLayout : nes ? kNesSramLayout : snes ? kSnesSramLayout : gb ? kGameBoySramLayout : sram ? kSramLayout : c64 ? kC64Layout : pcxt ? kPcxtLayout : pc386 ? kPc386Layout : kLayout;
    std::vector<unsigned char> bytes = gba ? std::vector<unsigned char>{'F','E','S','G','B','A','R','1'} : megacd ? std::vector<unsigned char>{'F','E','S','M','C','B','R','1'} : pce ? std::vector<unsigned char>{'F','E','S','P','C','B','R','1'} : psx ? std::vector<unsigned char>{'F','E','S','P','S','M','C','1'} : nes ? std::vector<unsigned char>{'F','E','S','N','E','R','M','1'} : snes ? std::vector<unsigned char>{'F','E','S','S','N','R','M','1'} : gb ? std::vector<unsigned char>{'F','E','S','G','B','R','M','1'} : sram ? std::vector<unsigned char>{'F','E','S','M','D','R','M','1'} : c64 ? std::vector<unsigned char>{'F','E','S','D','6','4','1','0'} : pcxt ? std::vector<unsigned char>{'F','E','S','P','C','X','T','1'} :
        pc386 ? std::vector<unsigned char>{'F','E','S','3','8','6','F','1'} : std::vector<unsigned char>{'F','E','S','D','I','S','K','1'};
    for(const auto& digest:{Hash(record.identity.core_id),Hash(record.identity.game_id)})
        bytes.insert(bytes.end(),digest.begin(),digest.end());
    const auto base=DigestBytes(record.identity.base_media_id);
    bytes.insert(bytes.end(),base.begin(),base.end());
    Word(&bytes,record.identity.unit); Word(&bytes,1); Word(&bytes,gba || megacd || pce || psx || nes || snes || gb || sram || c64 || pcxt || pc386 || record.bytes.size()==kAtariStDiskBytes ? 0 : 1); Word(&bytes,layout.size());
    Word(&bytes,record.bytes.size()); Word(&bytes,record.bytes.size()>>16);
    bytes.insert(bytes.end(),layout.begin(),layout.end());
    bytes.insert(bytes.end(),record.bytes.begin(),record.bytes.end());
    const auto sum=Hash(bytes.data(),bytes.size()); bytes.insert(bytes.end(),sum.begin(),sum.end());
    *output=std::move(bytes); return {};
}
Error DecodeMediaData(const std::vector<unsigned char>& bytes,const MediaDataIdentity& id,MediaDiskRecord* output) {
    if(!output||!ValidMediaDataIdentity(id)) return Bad("invalid media-data identity");
    if (id.core_id.compare(0, 7, "mister.") == 0 && bytes.size() >= 8 &&
        std::memcmp(bytes.data(), kMisterSaveLayout.magic.data(), 8) == 0) return DecodeSized(kMisterSaveLayout, bytes, id, output);
    const bool gba = id.core_id == "mister.gba";
    const bool megacd = id.core_id == "mister.megacd";
    const bool pce = id.core_id == "mister.pce";
    const bool psx = id.core_id == kMisterPsxCoreId;
    const bool nes = id.core_id == "mister.nes";
    const bool snes = id.core_id == "mister.snes";
    const bool gb = id.core_id == "mister.gameboy";
    const bool sram = id.core_id == "mister.megadrive";
    // A FES machine's record names its own layout: the caller, which knows
    // what the machine declares, checks it is the one it expects.
    const bool mister = gba || megacd || pce || psx || nes || snes || gb || sram;
    if (!mister && bytes.size() >= 8 && std::memcmp(bytes.data(), "FESTAPE1", 8) == 0) return DecodeSized(kTapeLayout, bytes, id, output);
    if (!mister && bytes.size() >= 8 && std::memcmp(bytes.data(), "FESSAVM1", 8) == 0) return DecodeSized(kSaveMemoryLayout, bytes, id, output);
    const bool c64 = !mister && bytes.size() >= 8 && std::memcmp(bytes.data(), "FESD6410", 8) == 0;
    const bool pcxt = !mister && bytes.size() >= 8 && std::memcmp(bytes.data(), "FESPCXT1", 8) == 0;
    const bool pc386 = !mister && bytes.size() >= 8 && std::memcmp(bytes.data(), "FES386F1", 8) == 0;
    if (bytes.size() < 148 || bytes.size() > kMaximumMediaDataBytes)
        return Bad("invalid media-data envelope or size");
    const auto size = Word(bytes,112) | (Word(bytes,114) << 16);
    const auto gba_layout = size == kGbaEepromBytes ? MediaDataLayout::gba_eeprom :
        size == kGbaFlashRtcBytes ? MediaDataLayout::gba_flash_rtc :
        size == kGbaFlashBytes ? MediaDataLayout::gba_flash : MediaDataLayout::gba_sram;
    const std::string& layout = gba ? GbaLayoutName(gba_layout) : megacd ? kMegaCdBramLayout : pce ? kPceBramLayout : psx ? kPsxMemcardLayout : nes ? kNesSramLayout : snes ? kSnesSramLayout : gb ? kGameBoySramLayout : sram ? kSramLayout : c64 ? kC64Layout : pcxt ? kPcxtLayout : pc386 ? kPc386Layout : kLayout;
    if(bytes.size()<148+layout.size() ||
       std::memcmp(bytes.data(),gba ? "FESGBAR1" : megacd ? "FESMCBR1" : pce ? "FESPCBR1" : psx ? "FESPSMC1" : nes ? "FESNERM1" : snes ? "FESSNRM1" : gb ? "FESGBRM1" : sram ? "FESMDRM1" : c64 ? "FESD6410" : pcxt ? "FESPCXT1" : pc386 ? "FES386F1" : "FESDISK1",8))
        return Bad("invalid media-data envelope or size");
    const auto sum=Hash(bytes.data(),bytes.size()-32);
    if(!std::equal(sum.begin(),sum.end(),bytes.end()-32)) return Bad("media-data checksum mismatch");
    const auto core=Hash(id.core_id), game=Hash(id.game_id); const auto base=DigestBytes(id.base_media_id);
    if(!std::equal(core.begin(),core.end(),bytes.begin()+8)||!std::equal(game.begin(),game.end(),bytes.begin()+40)||
       !std::equal(base.begin(),base.end(),bytes.begin()+72)||Word(bytes,104)!=id.unit)
        return Incompatible("media-data identity mismatch");
    const auto minor=gba || megacd || pce || psx || nes || snes || gb || sram || c64 || pcxt || pc386 || size==kAtariStDiskBytes ? 0u : 1u;
    if(Word(bytes,106)!=1||Word(bytes,108)!=minor||Word(bytes,110)!=layout.size()||
       (gba ? size != GbaLayoutSize(gba_layout) : megacd ? size != kMegaCdBackupBytes : pce ? size != kPceBackupBytes : psx ? size != kPsxMemcardBytes : nes ? size != kNesBackupBytes : snes ? size != kSnesBackupBytes : gb ? size != kGameBoyBackupBytes : sram ? size != kMegaDriveBackupBytes : c64 ? size != generated::FesComputerC64DiskBytes : pcxt ? size != generated::FesComputerPcxtFloppyBytes : pc386 ? !PcFloppySizeAdmitted(size) : !InferAtariStGeometry(size)) ||
       bytes.size()!=148+layout.size()+size ||
       !std::equal(layout.begin(),layout.end(),bytes.begin()+116)) return Incompatible("media-data layout mismatch");
    MediaDiskRecord record; record.identity=id;
    if (gba) record.layout = gba_layout;
    if (megacd) record.layout = MediaDataLayout::megacd_bram;
    if (pce) record.layout = MediaDataLayout::pce_bram;
    if (psx) record.layout = MediaDataLayout::psx_memcard;
    if (nes) record.layout = MediaDataLayout::nes_sram;
    if (snes) record.layout = MediaDataLayout::snes_sram;
    if (gb) record.layout = MediaDataLayout::gameboy_sram;
    if (sram) record.layout = MediaDataLayout::megadrive_sram;
    if (c64) record.layout = MediaDataLayout::c64_disk;
    if (pcxt) record.layout = MediaDataLayout::pcxt_floppy;
    if (pc386) record.layout = MediaDataLayout::pc386_floppy;
    record.bytes.assign(bytes.begin()+116+layout.size(),bytes.end()-32);
    if (record.layout == MediaDataLayout::gba_flash_rtc && !HasGbaRtcFooter(record.bytes)) return Bad("invalid GBA RTC sector");
    record.revision=Sha256Hex(Hash(bytes.data(),bytes.size())); *output=std::move(record); return {};
}
MediaDataFile::MediaDataFile(int directory, MediaDataIdentity id)
	: directory_(directory), identity_(std::move(id))
{
}
MediaDataFile::~MediaDataFile()
{
	close(directory_);
}
Error MediaDataFile::Open(
	const std::string& root, const MediaDataIdentity& id, std::unique_ptr<MediaDataFile>* output)
{
	if (!output)
		return Bad("invalid media-data root or identity");
	int directory = -1;
	const Error error = OpenMediaDataNamespace(root, id, &directory);
	if (error.ok())
		output->reset(new MediaDataFile(directory, id));
	return error;
}
namespace {
// Walks an absolute root one no-follow component at a time.
Error OpenMediaDataRoot(const std::string& root, const MediaDataIdentity& id, int* output)
{
	if (!output || !ValidMediaDataIdentity(id) || root.empty() || root[0] != '/' || root.size() > 4095 ||
		root.find('\0') != std::string::npos)
		return Bad("invalid media-data root or identity");
	FD parent(open("/", O_RDONLY | O_DIRECTORY | O_CLOEXEC));
	if (parent.value < 0)
		return Io("cannot open media-data root");
	std::size_t at = 1;
	while (at < root.size()) {
		auto end = root.find('/', at);
		if (end == std::string::npos)
			end = root.size();
		auto part = root.substr(at, end - at);
		if (part.empty() || part == "." || part == "..")
			return Bad("invalid media-data root component");
		int next =
			openat(parent.value, part.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW);
		if (next < 0)
			return Io("cannot open trusted media-data root");
		close(parent.value);
		parent.value = next;
		at = end + 1;
	}
	*output = parent.value;
	parent.value = -1;
	return {};
}
// Reads the whole record file. *present is false when there is none.
Error ReadRecordFile(int directory, std::vector<unsigned char>* bytes, bool* present)
{
	*present = false;
	FD file(openat(directory, "record.bin", O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK));
	if (file.value < 0)
		return errno == ENOENT ? Error{} : Io("cannot open media-data record");
	struct stat st {};
	if (fstat(file.value, &st) != 0)
		return Io("cannot inspect media-data record");
	if (!S_ISREG(st.st_mode) || st.st_size < 0 ||
		static_cast<std::uint64_t>(st.st_size) > kMaximumMediaDataBytes)
		return Bad("invalid media-data record file");
	bytes->assign(static_cast<std::size_t>(st.st_size), 0);
	std::size_t read_bytes = 0;
	while (read_bytes < bytes->size()) {
		ssize_t count = read(file.value, bytes->data() + read_bytes, bytes->size() - read_bytes);
		if (count < 0 && errno == EINTR)
			continue;
		if (count <= 0)
			return Bad("truncated media-data record");
		read_bytes += count;
	}
	*present = true;
	return {};
}
// The record's state under a held namespace lock. A record that fails its
// checks is reported as corrupt with the digest of the file as it stands, so
// it can still be named and discarded.
Error InspectLocked(int directory, const MediaDataIdentity& id, MediaDataInspection* output)
{
	std::vector<unsigned char> bytes;
	bool present = false;
	Error error = ReadRecordFile(directory, &bytes, &present);
	if (!error.ok() && error.code != ErrorCode::corrupt_data)
		return error;
	MediaDataInspection result;
	if (error.ok() && !present) {
		*output = result;
		return {};
	}
	result.bytes = bytes.size();
	result.revision = Sha256Hex(Hash(bytes.data(), bytes.size()));
	MediaDiskRecord record;
	result.state = error.ok() && DecodeMediaData(bytes, id, &record).ok() ? "present" : "corrupt";
	result.changed = result.state == "present" &&
		Sha256Hex(Hash(record.bytes.data(), record.bytes.size())) != id.base_media_id;
	*output = result;
	return {};
}
// Opens an identity's namespace without creating it. *directory is -1 when
// the namespace does not exist.
Error OpenExistingNamespace(const std::string& root, const MediaDataIdentity& id, int* parent, int* directory)
{
	*parent = *directory = -1;
	Error error = OpenMediaDataRoot(root, id, parent);
	if (!error.ok())
		return error;
	const std::string name = MediaDataNamespace(id);
	*directory = openat(*parent, name.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW);
	if (*directory < 0 && errno != ENOENT) {
		close(*parent);
		*parent = -1;
		return Io("cannot open media-data namespace");
	}
	return {};
}
} // namespace
Error InspectMediaData(const std::string& root, const MediaDataIdentity& id, MediaDataInspection* output)
{
	if (!output)
		return Bad("missing media-data output");
	int parent_fd = -1, directory_fd = -1;
	Error error = OpenExistingNamespace(root, id, &parent_fd, &directory_fd);
	if (!error.ok())
		return error;
	FD parent(parent_fd), directory(directory_fd);
	if (directory.value < 0) {
		*output = MediaDataInspection{};
		return {};
	}
	Lock lock(directory.value, LOCK_SH);
	if (!lock.ok())
		return Io("cannot lock media-data namespace");
	return InspectLocked(directory.value, id, output);
}
Error DiscardMediaData(const std::string& root, const MediaDataIdentity& id,
	const std::string& expected_revision, MediaDataInspection* output)
{
	if (!output || !Digest(expected_revision))
		return {ErrorCode::invalid_request, "invalid media-data revision", "media_data"};
	int parent_fd = -1, directory_fd = -1;
	Error error = OpenExistingNamespace(root, id, &parent_fd, &directory_fd);
	if (!error.ok())
		return error;
	FD parent(parent_fd), directory(directory_fd);
	if (directory.value < 0)
		return {ErrorCode::stale_revision, "media-data revision changed", "media_data"};
	{
		Lock lock(directory.value, LOCK_EX);
		if (!lock.ok())
			return Io("cannot lock media-data namespace");
		MediaDataInspection current;
		error = InspectLocked(directory.value, id, &current);
		if (!error.ok())
			return error;
		if (current.revision != expected_revision)
			return {ErrorCode::stale_revision, "media-data revision changed", "media_data"};
		if (unlinkat(directory.value, "record.bin", 0) != 0)
			return Io("cannot remove media-data record");
		if (fsync(directory.value) != 0)
			return Io("media-data record removed; durability is uncertain; retry required");
	}
	// An emptied namespace is removed so a deleted disk leaves nothing behind.
	// Anything else in it, or a racing open, keeps the directory.
	const std::string name = MediaDataNamespace(id);
	if (unlinkat(parent.value, name.c_str(), AT_REMOVEDIR) == 0 && fsync(parent.value) != 0)
		return Io("media-data namespace removed; durability is uncertain; retry required");
	*output = MediaDataInspection{};
	return {};
}
Error ExportMediaData(const std::string& root, const MediaDataIdentity& id,
	const std::string& expected_revision, const std::string& path, MediaDataInspection* output)
{
	if (!output || !Digest(expected_revision) || path.empty() || path[0] != '/' || path.size() > 4095 ||
		path.find('\0') != std::string::npos)
		return {ErrorCode::invalid_request, "invalid media-data export", "media_data"};
	int parent_fd = -1, directory_fd = -1;
	Error error = OpenExistingNamespace(root, id, &parent_fd, &directory_fd);
	if (!error.ok())
		return error;
	FD parent(parent_fd), directory(directory_fd);
	if (directory.value < 0)
		return {ErrorCode::stale_revision, "media-data revision changed", "media_data"};
	MediaDiskRecord record;
	{
		Lock lock(directory.value, LOCK_SH);
		if (!lock.ok())
			return Io("cannot lock media-data namespace");
		std::vector<unsigned char> bytes;
		bool present = false;
		error = ReadRecordFile(directory.value, &bytes, &present);
		if (!error.ok())
			return error;
		if (!present || Sha256Hex(Hash(bytes.data(), bytes.size())) != expected_revision)
			return {ErrorCode::stale_revision, "media-data revision changed", "media_data"};
		error = DecodeMediaData(bytes, id, &record);
		if (!error.ok())
			return error;
	}
	// A new private file: an export never replaces or follows anything.
	FD file(open(path.c_str(), O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC | O_NOFOLLOW, 0600));
	if (file.value < 0)
		return Io("cannot create media-data export");
	std::size_t written = 0;
	while (written < record.bytes.size()) {
		ssize_t count = write(file.value, record.bytes.data() + written, record.bytes.size() - written);
		if (count < 0 && errno == EINTR)
			continue;
		if (count <= 0) {
			error = Io("cannot write media-data export");
			break;
		}
		written += count;
	}
	if (error.ok() && fsync(file.value) != 0)
		error = Io("cannot sync media-data export");
	if (!error.ok()) {
		unlink(path.c_str());
		return error;
	}
	MediaDataInspection result;
	result.state = "present";
	result.revision = expected_revision;
	result.bytes = record.bytes.size();
	result.changed = Sha256Hex(Hash(record.bytes.data(), record.bytes.size())) != id.base_media_id;
	*output = result;
	return {};
}
Error OpenMediaDataNamespace(const std::string& root, const MediaDataIdentity& id, int* output)
{
	int root_fd = -1;
	const Error opened_root = OpenMediaDataRoot(root, id, &root_fd);
	if (!opened_root.ok())
		return opened_root;
	FD parent(root_fd);
	const std::string name = MediaDataNamespace(id);
	if (mkdirat(parent.value, name.c_str(), 0700) != 0 && errno != EEXIST)
		return Io("cannot create media-data namespace");
	int directory =
		openat(parent.value, name.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW);
	if (directory < 0)
		return Io("cannot open media-data namespace");
	FD opened(directory);
	if (fsync(parent.value) != 0)
		return Io("cannot sync media-data namespace parent");
	Error swept = SweepStaleMediaTemps(opened.value);
	if (!swept.ok())
		return swept;
	*output = opened.value;
	opened.value = -1;
	return {};
}
Error MediaDataFile::ReadLocked(MediaDiskRecord* output) const
{
	if (!output)
		return Bad("missing media-data output");
	FD file(openat(directory_, "record.bin", O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK));
	if (file.value < 0) {
		if (errno != ENOENT)
			return Io("cannot open media-data record");
		MediaDiskRecord data;
		data.identity = identity_;
		if (identity_.core_id == "mister.gba") data.layout = MediaDataLayout::gba_sram;
		if (identity_.core_id == "mister.megacd") data.layout = MediaDataLayout::megacd_bram;
		if (identity_.core_id == "mister.pce") data.layout = MediaDataLayout::pce_bram;
		if (identity_.core_id == kMisterPsxCoreId) data.layout = MediaDataLayout::psx_memcard;
		if (identity_.core_id == "mister.nes") data.layout = MediaDataLayout::nes_sram;
		if (identity_.core_id == "mister.snes") data.layout = MediaDataLayout::snes_sram;
		if (identity_.core_id == "mister.gameboy") data.layout = MediaDataLayout::gameboy_sram;
		if (identity_.core_id == "mister.megadrive") data.layout = MediaDataLayout::megadrive_sram;
		*output = std::move(data);
		return {};
	}
	struct stat st {};
	if (fstat(file.value, &st) != 0)
		return Io("cannot inspect media-data record");
	if (!S_ISREG(st.st_mode) || st.st_size < 0 ||
		static_cast<std::uint64_t>(st.st_size) > kMaximumMediaDataBytes)
		return Bad("invalid media-data record file");
	std::vector<unsigned char> bytes(static_cast<std::size_t>(st.st_size));
	std::size_t read_bytes = 0;
	while (read_bytes < bytes.size()) {
		ssize_t count = read(file.value, bytes.data() + read_bytes, bytes.size() - read_bytes);
		if (count < 0 && errno == EINTR)
			continue;
		if (count <= 0)
			return Bad("truncated media-data record");
		read_bytes += count;
	}
	unsigned char extra;
	ssize_t count;
	do {
		count = read(file.value, &extra, 1);
	} while (count < 0 && errno == EINTR);
	if (count != 0)
		return Bad("media-data record changed during read");
	return DecodeMediaData(bytes, identity_, output);
}
Error MediaDataFile::Read(MediaDiskRecord* output) const
{
	Lock lock(directory_, LOCK_SH);
	if (!lock.ok())
		return Io("cannot lock media-data namespace");
	return ReadLocked(output);
}
Error MediaDataFile::CheckWritable() const
{
	Lock lock(directory_, LOCK_EX);
	if (!lock.ok())
		return Io("cannot lock media-data namespace");
	static std::atomic<unsigned long> sequence{0};
	std::string temporary;
	int descriptor = -1;
	for (unsigned attempt = 0; attempt < 32; ++attempt) {
		temporary = ".probe-" + std::to_string(getpid()) + "-" + std::to_string(++sequence);
		descriptor = openat(directory_, temporary.c_str(),
			O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC | O_NOFOLLOW, 0600);
		if (descriptor >= 0 || errno != EEXIST)
			break;
	}
	if (descriptor < 0)
		return Io("media-data namespace is not writable");
	FD file(descriptor);
	unsigned char probe = 0;
	ssize_t count;
	do {
		count = write(file.value, &probe, 1);
	} while (count < 0 && errno == EINTR);
	Error error;
	if (count != 1 || fsync(file.value) != 0)
		error = Io("media-data namespace write check failed");
	if (unlinkat(directory_, temporary.c_str(), 0) != 0 && error.ok())
		error = Io("media-data write check cleanup failed");
	if (fsync(directory_) != 0 && error.ok())
		error = Io("media-data namespace sync check failed");
	return error;
}
Error MediaDataFile::Persist(const MediaDiskRecord& data, const std::string& revision, MediaDiskRecord* output)
{
	if (!SameIdentity(data.identity, identity_))
		return Incompatible("media-data identity mismatch");
	std::vector<unsigned char> bytes;
	Error error = EncodeMediaData(data, &bytes);
	if (!error.ok())
		return error;
	Lock lock(directory_, LOCK_EX);
	if (!lock.ok())
		return Io("cannot lock media-data namespace");
	MediaDiskRecord current;
	error = ReadLocked(&current);
	if (!error.ok())
		return error;
	if (current.revision != revision)
		return {ErrorCode::stale_revision, "media-data revision changed", "media_data"};
	static std::atomic<unsigned long> sequence{0};
	std::string temporary;
	int descriptor = -1;
	for (unsigned attempt = 0; attempt < 32; ++attempt) {
		temporary = ".record-" + std::to_string(getpid()) + "-" + std::to_string(++sequence);
		descriptor = openat(directory_, temporary.c_str(),
			O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC | O_NOFOLLOW, 0600);
		if (descriptor >= 0 || errno != EEXIST)
			break;
	}
	if (descriptor < 0)
		return Io("cannot create media-data temporary record");
	FD file(descriptor);
	std::size_t written = 0;
	while (written < bytes.size()) {
		ssize_t count = write(file.value, bytes.data() + written, bytes.size() - written);
		if (count < 0 && errno == EINTR)
			continue;
		if (count <= 0) {
			error = Io("cannot write media-data record");
			break;
		}
		written += count;
	}
	if (error.ok() && fsync(file.value) != 0)
		error = Io("cannot sync media-data record");
	if (error.ok() && renameat(directory_, temporary.c_str(), directory_, "record.bin") != 0)
		error = Io("cannot publish media-data record");
	if (!error.ok()) {
		unlinkat(directory_, temporary.c_str(), 0);
		return error;
	}
	if (fsync(directory_) != 0)
		return Io("media-data published; durability is uncertain; retry required");
	MediaDiskRecord published;
	error = DecodeMediaData(bytes, identity_, &published);
	if (error.ok() && output)
		*output = std::move(published);
	return error;
}
} // namespace native
} // namespace mister
