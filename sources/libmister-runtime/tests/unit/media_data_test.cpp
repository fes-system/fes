// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/media_data.hpp"
#include "native/mister_psx.hpp"
#include "native/mister_cartridge.hpp"
#include "native/sha256.hpp"
#include "daemon/json.hpp"
#include <iterator>
#include <map>
#include <cassert>
#include <cerrno>
#include <fstream>
#include <unistd.h>
#include <sys/stat.h>
#if defined(__linux__)
#include <sys/syscall.h>
#include <cerrno>
static int fail_sync_kind = 0;
extern "C" int fsync(int descriptor)
{
    struct stat state {};
    if (fail_sync_kind && fstat(descriptor,&state)==0 &&
        ((fail_sync_kind==1 && S_ISREG(state.st_mode)) || (fail_sync_kind==2 && S_ISDIR(state.st_mode)))) {
        fail_sync_kind=0; errno=EIO; return -1;
    }
    return static_cast<int>(syscall(SYS_fsync,descriptor));
}
#endif
using namespace mister;
using namespace mister::native;
int main()
{
    MediaDataIdentity id{"fes.atari-st","atari-st-desktop",std::string(64,'a'),0};
    MediaDiskRecord record; record.identity=id; record.bytes.resize(kAtariStDiskBytes);
    for (unsigned at=0;at<record.bytes.size();++at) record.bytes[at]=static_cast<unsigned char>(at*17+(at>>9));
    std::vector<unsigned char> encoded;
    assert(EncodeMediaData(record,&encoded).ok());
    assert(encoded.size()==kAtariStDiskBytes+173);
    std::ifstream fixture("tests/fixtures/media-data-v1/atari-st.json");assert(fixture.good());
    const std::string fixture_bytes((std::istreambuf_iterator<char>(fixture)),std::istreambuf_iterator<char>());
    daemon::json::Value golden;std::string message;assert(daemon::json::ParseResponse(fixture_bytes,&golden,&message));
    std::map<std::string,daemon::json::Value> fields;for(const auto& pair:golden.object)fields[pair.first]=pair.second;
    const auto hex=[](const unsigned char* data,std::size_t size){std::string out;const char* digits="0123456789abcdef";for(std::size_t at=0;at<size;++at){out+=digits[data[at]>>4];out+=digits[data[at]&15];}return out;};
    const auto digest=[](const std::vector<unsigned char>& bytes){Sha256 hash;hash.Update(bytes.data(),bytes.size());return Sha256Hex(hash.Final());};
    assert(fields["core_id"].string_value==id.core_id&&fields["game_id"].string_value==id.game_id&&fields["base_media_id"].string_value==id.base_media_id);
    assert(fields["layout_id"].string_value=="fes.atari-st-floppy.image");
    assert(fields["payload_sha256"].string_value==digest(record.bytes));
    assert(fields["header_hex"].string_value==hex(encoded.data(),141));
    assert(fields["checksum_hex"].string_value==hex(encoded.data()+encoded.size()-32,32));
    assert(fields["revision"].string_value==digest(encoded));
    assert(fields["namespace"].string_value==MediaDataNamespace(id));
    // A valid checksum cannot turn another layout/version into this layout.
    for(unsigned at:{104u,106u,108u,110u,112u,116u}){
        auto wrong=encoded;wrong[at]^=1;Sha256 hash;hash.Update(wrong.data(),wrong.size()-32);const auto checksum=hash.Final();std::copy(checksum.begin(),checksum.end(),wrong.end()-32);
        MediaDiskRecord rejected;assert(DecodeMediaData(wrong,id,&rejected).code==ErrorCode::incompatible_data);
    }
    MediaDiskRecord decoded;
    assert(DecodeMediaData(encoded,id,&decoded).ok() && decoded.bytes==record.bytes && decoded.revision.size()==64);
    for (unsigned field=0;field<4;++field) {
        auto other=id;
        if(field==0) other.core_id="fes.other";
        if(field==1) other.game_id="atari-st-other";
        if(field==2) other.base_media_id=std::string(64,'b');
        if(field==3) other.unit=1;
        assert(!DecodeMediaData(encoded,other,&decoded).ok());
        assert(MediaDataNamespace(other)!=MediaDataNamespace(id));
    }
    for (unsigned at : {0u,104u,106u,108u,110u,112u,116u,4096u,737451u}) {
        auto bad=encoded; bad[at]^=1;
        assert(DecodeMediaData(bad,id,&decoded).code==ErrorCode::corrupt_data);
    }
    auto bad=encoded; bad.push_back(0); assert(!DecodeMediaData(bad,id,&decoded).ok());
    bad.pop_back(); bad.pop_back(); assert(!DecodeMediaData(bad,id,&decoded).ok());
    auto short_record=record; short_record.bytes.pop_back(); assert(!EncodeMediaData(short_record,&bad).ok());
    unsigned geometries=0;
    for(unsigned tracks=80;tracks<=82;++tracks) for(unsigned heads=1;heads<=2;++heads) for(unsigned sectors=9;sectors<=10;++sectors) {
        const unsigned size=tracks*heads*sectors*512;
        AtariStGeometry inferred;
        assert(InferAtariStGeometry(size,&inferred));
        assert(inferred.tracks==tracks&&inferred.heads==heads&&inferred.sectors==sectors);
        assert(AtariStSizeAdmitted(size,true));
        assert(AtariStSizeAdmitted(size,false)==(size==737280));
        std::vector<unsigned char> boot(512);
        const auto word=[&](unsigned at,unsigned value){boot[at]=value;boot[at+1]=value>>8;};
        word(11,512);word(19,size/512);word(24,sectors);word(26,heads);
        assert(AtariStBaseBpbValid(boot.data(),boot.size(),size));
        word(26,3);
        assert(AtariStBaseBpbValid(boot.data(),boot.size(),size)==(size==737280));
        auto variable=record;variable.bytes.resize(size);
        std::vector<unsigned char> wire;assert(EncodeMediaData(variable,&wire).ok());
        assert(wire[108]==(size==737280?0:1));
        MediaDiskRecord result;assert(DecodeMediaData(wire,id,&result).ok()&&result.bytes==variable.bytes);
        // The checksum alone never authorizes a mismatched minor or length.
        wire[108]^=1;Sha256 hash;hash.Update(wire.data(),wire.size()-32);const auto checksum=hash.Final();std::copy(checksum.begin(),checksum.end(),wire.end()-32);
        assert(DecodeMediaData(wire,id,&result).code==ErrorCode::incompatible_data);
        ++geometries;
    }
    // Cross-check the extended record against the independent shared vector.
    std::ifstream geometry_fixture("tests/fixtures/media-data-v1/atari-st-geometry.json");assert(geometry_fixture.good());
    const std::string geometry_text((std::istreambuf_iterator<char>(geometry_fixture)),std::istreambuf_iterator<char>());
    daemon::json::Value geometry_vector;assert(daemon::json::ParseResponse(geometry_text,&geometry_vector,&message));
    std::map<std::string,daemon::json::Value> extended;for(const auto& pair:geometry_vector.object)extended[pair.first]=pair.second;
    auto largest=record;largest.bytes.resize(839680);
    for(unsigned at=0;at<largest.bytes.size();++at)largest.bytes[at]=static_cast<unsigned char>(at*17+(at>>9));
    std::vector<unsigned char> largest_wire;assert(EncodeMediaData(largest,&largest_wire).ok());
    assert(extended["header_hex"].string_value==hex(largest_wire.data(),141));
    assert(extended["checksum_hex"].string_value==hex(largest_wire.data()+largest_wire.size()-32,32));
    assert(extended["revision"].string_value==digest(largest_wire));
    assert(extended["namespace"].string_value==MediaDataNamespace(id));
    assert(geometries==12);
    for(unsigned size:{0u,368639u,368641u,737279u,839681u,UINT32_MAX}) assert(!InferAtariStGeometry(size));
    char tmp[]="/tmp/runtime-media-data-XXXXXX";
    const char* root=mkdtemp(tmp); assert(root);
    std::unique_ptr<MediaDataFile> file;
    assert(MediaDataFile::Open(root,id,&file).ok());
    assert(file->Read(&decoded).ok() && decoded.revision=="absent" && decoded.bytes.empty());
    assert(file->CheckWritable().ok());
    assert(file->Persist(record,"absent",&decoded).ok());
    const auto first=decoded.revision;
    assert(file->Persist(record,"absent",nullptr).code==ErrorCode::stale_revision);
    record.bytes[512]^=0x53;
#if defined(__linux__)
    fail_sync_kind=1;
    assert(file->Persist(record,first,nullptr).code==ErrorCode::save_failed);
    assert(file->Read(&decoded).ok() && decoded.revision==first);
    fail_sync_kind=2;
    assert(file->Persist(record,first,nullptr).code==ErrorCode::save_failed);
    assert(file->Read(&decoded).ok() && decoded.bytes==record.bytes && decoded.revision!=first);
#else
    assert(file->Persist(record,first,&decoded).ok());
#endif
    const auto second=decoded.revision;
    assert(file->Persist(record,second,&decoded).ok());
    // A crash can leave the save temporary or write probe behind. Reopening
    // the namespace removes only those names, including a symlink, and keeps
    // the published record.
    const std::string ns=std::string(root)+"/"+MediaDataNamespace(id);
    const std::string record_path=ns+"/record.bin";
    {
        std::ofstream orphan(ns+"/.record-42-7",std::ios::binary); assert(orphan.put('x'));
        std::ofstream probe(ns+"/.probe-99-3",std::ios::binary); assert(probe.put('y'));
        std::ofstream note(ns+"/.record-note",std::ios::binary); assert(note.put('k'));
        std::ofstream extra(ns+"/.record-1-2-3",std::ios::binary); assert(extra.put('k'));
    }
    assert(symlink("record.bin",(ns+"/.record-5-1").c_str())==0);
    std::unique_ptr<MediaDataFile> reopened;
    assert(MediaDataFile::Open(root,id,&reopened).ok());
    assert(access((ns+"/.record-42-7").c_str(),F_OK)!=0);
    assert(access((ns+"/.probe-99-3").c_str(),F_OK)!=0);
    assert(access((ns+"/.record-5-1").c_str(),F_OK)!=0);
    assert(access((ns+"/.record-note").c_str(),F_OK)==0);
    assert(access((ns+"/.record-1-2-3").c_str(),F_OK)==0);
    assert(unlink((ns+"/.record-note").c_str())==0);
    assert(unlink((ns+"/.record-1-2-3").c_str())==0);
    assert(reopened->Read(&decoded).ok() && decoded.bytes==record.bytes);
    assert(access(record_path.c_str(),F_OK)==0);
    const std::string path=std::string(root)+"/"+MediaDataNamespace(id)+"/record.bin";
    { std::ofstream corrupt(path,std::ios::binary|std::ios::trunc); corrupt << "bad"; }
    assert(reopened->Read(&decoded).code==ErrorCode::corrupt_data);
    assert(reopened->Persist(record,second,nullptr).code==ErrorCode::corrupt_data);
    assert(unlink(path.c_str())==0);
    assert(symlink("/dev/null",path.c_str())==0);
    assert(!reopened->Read(&decoded).ok());
    assert(!reopened->Persist(record,"absent",nullptr).ok());
    assert(unlink(path.c_str())==0);
    assert(mkdir((ns+"/.probe-7-1").c_str(),0700)==0);
    std::unique_ptr<MediaDataFile> blocked;
    assert(MediaDataFile::Open(root,id,&blocked).code==ErrorCode::save_failed);
    assert(rmdir((ns+"/.probe-7-1").c_str())==0);
    file.reset(); reopened.reset();
    assert(rmdir((std::string(root)+"/"+MediaDataNamespace(id)).c_str())==0);
    assert(rmdir(root)==0);
    MediaDiskRecord pcxt; pcxt.identity=id; pcxt.identity.core_id="fes.pcxt-dos";
    pcxt.layout=MediaDataLayout::pcxt_floppy; pcxt.bytes.assign(368640, 0x5a);
    std::vector<unsigned char> pcxt_wire;
    assert(EncodeMediaData(pcxt,&pcxt_wire).ok());
    MediaDiskRecord pcxt_back;
    assert(DecodeMediaData(pcxt_wire,pcxt.identity,&pcxt_back).ok());
    assert(pcxt_back.layout==MediaDataLayout::pcxt_floppy && pcxt_back.bytes==pcxt.bytes);
    auto patterned=pcxt; patterned.identity.game_id="dos-game";
    for (unsigned at=0;at<patterned.bytes.size();++at) patterned.bytes[at]=static_cast<unsigned char>(at*17+(at>>9));
    std::vector<unsigned char> patterned_wire; assert(EncodeMediaData(patterned,&patterned_wire).ok());
    std::ifstream pcxt_fixture("tests/fixtures/media-data-v1/pcxt-floppy.json"); assert(pcxt_fixture.good());
    const std::string pcxt_fixture_bytes((std::istreambuf_iterator<char>(pcxt_fixture)),std::istreambuf_iterator<char>());
    daemon::json::Value pcxt_vector; assert(daemon::json::ParseResponse(pcxt_fixture_bytes,&pcxt_vector,&message));
    std::map<std::string,daemon::json::Value> pcxt_values; for(const auto& pair:pcxt_vector.object) pcxt_values[pair.first]=pair.second;
    assert(pcxt_values["header_hex"].string_value==hex(patterned_wire.data(),137));
    assert(pcxt_values["checksum_hex"].string_value==hex(patterned_wire.data()+patterned_wire.size()-32,32));
    assert(pcxt_values["revision"].string_value==digest(patterned_wire));
    assert(pcxt_values["namespace"].string_value==MediaDataNamespace(patterned.identity));
    auto changed=pcxt_wire; changed[512]^=1;
    assert(DecodeMediaData(changed,pcxt.identity,&pcxt_back).code==ErrorCode::corrupt_data);
    auto other_pcxt=pcxt.identity; other_pcxt.base_media_id=std::string(64,'b');
    assert(!DecodeMediaData(pcxt_wire,other_pcxt,&pcxt_back).ok());
    char pcxt_tmp[]="/tmp/runtime-pcxt-data-XXXXXX";
    const char* pcxt_root=mkdtemp(pcxt_tmp); assert(pcxt_root);
    std::unique_ptr<MediaDataFile> pcxt_file;
    assert(MediaDataFile::Open(pcxt_root,pcxt.identity,&pcxt_file).ok());
    assert(pcxt_file->Read(&pcxt_back).ok() && pcxt_back.revision=="absent");
    // An absent record takes the layout the machine expects; a present one
    // must already carry it.
    assert(ExpectMediaDataLayout(&pcxt_back,MediaDataLayout::pcxt_floppy).ok() && pcxt_back.layout==MediaDataLayout::pcxt_floppy);
    assert(pcxt_file->Persist(pcxt,"absent",&pcxt_back).ok());
    const auto pcxt_revision=pcxt_back.revision;
    assert(pcxt_file->Persist(pcxt,"absent",nullptr).code==ErrorCode::stale_revision);
    pcxt_file.reset();
    assert(MediaDataFile::Open(pcxt_root,pcxt.identity,&pcxt_file).ok());
    assert(pcxt_file->Read(&pcxt_back).ok() && pcxt_back.revision==pcxt_revision && pcxt_back.bytes==pcxt.bytes);
    // The record names its own layout, so a renamed core id reads it the same
    // way, and a machine expecting another layout refuses it.
    assert(pcxt_back.layout==MediaDataLayout::pcxt_floppy);
    { MediaDiskRecord st_view=pcxt_back;
      assert(ExpectMediaDataLayout(&st_view,MediaDataLayout::atari_st).code==ErrorCode::incompatible_data); }
    const std::string pcxt_ns=std::string(pcxt_root)+"/"+MediaDataNamespace(pcxt.identity);
    { std::ofstream corrupt(pcxt_ns+"/record.bin",std::ios::binary|std::ios::trunc); corrupt << "bad"; }
    assert(pcxt_file->Read(&pcxt_back).code==ErrorCode::corrupt_data);
    assert(pcxt_file->Persist(pcxt,pcxt_revision,nullptr).code==ErrorCode::corrupt_data);
    pcxt_file.reset();
    assert(unlink((pcxt_ns+"/record.bin").c_str())==0 && rmdir(pcxt_ns.c_str())==0 && rmdir(pcxt_root)==0);
    pcxt.bytes.pop_back(); assert(!EncodeMediaData(pcxt,&pcxt_wire).ok());
    MediaDiskRecord c64, restored_disk;
    c64.identity = {"fes.c64", "basic-lab", std::string(64, 'a'), 0};
    c64.layout = MediaDataLayout::c64_disk;
    c64.bytes.assign(patterned.bytes.begin(), patterned.bytes.begin() + 174848);
    std::vector<unsigned char> disk_wire;
    assert(EncodeMediaData(c64, &disk_wire).ok());
    std::ifstream c64_fixture("tests/fixtures/media-data-v1/c64-disk.json"); assert(c64_fixture.good());
    const std::string c64_fixture_bytes((std::istreambuf_iterator<char>(c64_fixture)),std::istreambuf_iterator<char>());
    daemon::json::Value c64_vector; assert(daemon::json::ParseResponse(c64_fixture_bytes,&c64_vector,&message));
    std::map<std::string,daemon::json::Value> c64_values; for(const auto& pair:c64_vector.object) c64_values[pair.first]=pair.second;
    assert(c64_values["header_hex"].string_value==hex(disk_wire.data(),134));
    assert(c64_values["checksum_hex"].string_value==hex(disk_wire.data()+disk_wire.size()-32,32));
    assert(c64_values["revision"].string_value==digest(disk_wire));
    assert(c64_values["namespace"].string_value==MediaDataNamespace(c64.identity));
    assert(DecodeMediaData(disk_wire, c64.identity, &restored_disk).ok());
    assert(restored_disk.layout == c64.layout && restored_disk.bytes == c64.bytes);
    assert(!ExpectMediaDataLayout(&restored_disk, MediaDataLayout::pcxt_floppy).ok());
    disk_wire.back() ^= 1;
    assert(DecodeMediaData(disk_wire, c64.identity, &restored_disk).code == ErrorCode::corrupt_data);
    c64.bytes.pop_back();
    assert(!EncodeMediaData(c64, &disk_wire).ok());

    MediaDiskRecord cartridge; cartridge.identity=id; cartridge.identity.core_id="mister.megadrive";
    cartridge.layout=MediaDataLayout::megadrive_sram;
    cartridge.bytes.resize(kMegaDriveBackupBytes);
    for (unsigned i=0;i<cartridge.bytes.size();++i) cartridge.bytes[i]=i^(i>>9);
    std::vector<unsigned char> backup;
    assert(EncodeMediaData(cartridge,&backup).ok());
    MediaDiskRecord restored;
    assert(DecodeMediaData(backup,cartridge.identity,&restored).ok());
    assert(restored.bytes==cartridge.bytes && restored.layout==cartridge.layout);
    auto other_game=cartridge.identity; other_game.game_id="different-game";
    assert(!DecodeMediaData(backup,other_game,&restored).ok());
    cartridge.bytes.pop_back(); assert(!EncodeMediaData(cartridge,&backup).ok());
    const auto megadrive = cartridge.identity;
    cartridge.identity.core_id = "mister.gameboy";
    cartridge.layout = MediaDataLayout::gameboy_sram;
    cartridge.bytes.resize(kGameBoyBackupBytes);
    cartridge.bytes.back() = 0xc5;
    assert(EncodeMediaData(cartridge, &backup).ok());
    assert(DecodeMediaData(backup, cartridge.identity, &restored).ok());
    assert(restored.bytes == cartridge.bytes && restored.layout == cartridge.layout);
    assert(!DecodeMediaData(backup, megadrive, &restored).ok());
    auto different_rom = cartridge.identity;
    different_rom.base_media_id[0] = different_rom.base_media_id[0] == 'a' ? 'b' : 'a';
    assert(DecodeMediaData(backup, different_rom, &restored).code == ErrorCode::incompatible_data);
    backup.back() ^= 1;
    assert(DecodeMediaData(backup, cartridge.identity, &restored).code == ErrorCode::corrupt_data);
    cartridge.bytes.pop_back();
    assert(!EncodeMediaData(cartridge, &backup).ok());
    const auto gameboy = cartridge.identity;
    cartridge.identity.core_id = "mister.snes";
    cartridge.layout = MediaDataLayout::snes_sram;
    cartridge.bytes.resize(kSnesBackupBytes);
    cartridge.bytes.back() = 0x93;
    assert(EncodeMediaData(cartridge, &backup).ok());
    assert(DecodeMediaData(backup, cartridge.identity, &restored).ok());
    assert(restored.bytes == cartridge.bytes && restored.layout == cartridge.layout);
    assert(!DecodeMediaData(backup, gameboy, &restored).ok());
    cartridge.bytes.pop_back();
    assert(!EncodeMediaData(cartridge, &backup).ok());
    const auto snes = cartridge.identity;
    cartridge.identity.core_id = "mister.nes";
    cartridge.layout = MediaDataLayout::nes_sram;
    cartridge.bytes.resize(kNesBackupBytes);
    cartridge.bytes.back() = 0x29;
    assert(EncodeMediaData(cartridge, &backup).ok());
    assert(std::string(backup.begin(), backup.begin() + 8) == "FESNERM1");
    assert(DecodeMediaData(backup, cartridge.identity, &restored).ok());
    assert(restored.bytes == cartridge.bytes && restored.layout == cartridge.layout);
    assert(!DecodeMediaData(backup, snes, &restored).ok());
    different_rom.core_id = cartridge.identity.core_id;
    assert(DecodeMediaData(backup, different_rom, &restored).code == ErrorCode::incompatible_data);
    cartridge.bytes.pop_back();
    assert(!EncodeMediaData(cartridge, &backup).ok());
    const auto nes = cartridge.identity;
    cartridge.identity.core_id = "mister.pce";
    cartridge.layout = MediaDataLayout::pce_bram;
    cartridge.bytes.resize(kPceBackupBytes);
    cartridge.bytes.back() = 0xc5;
    assert(EncodeMediaData(cartridge, &backup).ok());
    assert(std::string(backup.begin(), backup.begin() + 8) == "FESPCBR1");
    assert(DecodeMediaData(backup, cartridge.identity, &restored).ok());
    assert(restored.bytes == cartridge.bytes && restored.layout == cartridge.layout);
    assert(!DecodeMediaData(backup, nes, &restored).ok());
    cartridge.bytes.pop_back();
    assert(!EncodeMediaData(cartridge, &backup).ok());
    const auto pce = cartridge.identity;
    // The PSX memory card: 128 KiB, bound to the core, game and disc.
    cartridge.identity.core_id = "mister.psx";
    cartridge.layout = MediaDataLayout::psx_memcard;
    cartridge.bytes.assign(kPsxMemcardBytes, 0);
    cartridge.bytes[0] = 'M';
    cartridge.bytes.back() = 0x5a;
    assert(EncodeMediaData(cartridge, &backup).ok());
    assert(std::string(backup.begin(), backup.begin() + 8) == "FESPSMC1");
    assert(DecodeMediaData(backup, cartridge.identity, &restored).ok());
    assert(restored.bytes == cartridge.bytes && restored.layout == MediaDataLayout::psx_memcard);
    assert(!DecodeMediaData(backup, pce, &restored).ok());
    cartridge.layout = MediaDataLayout::atari_st;
    assert(EncodeMediaData(cartridge, &backup).code == ErrorCode::incompatible_data);
    cartridge.layout = MediaDataLayout::psx_memcard;
    cartridge.bytes.pop_back();
    assert(!EncodeMediaData(cartridge, &backup).ok());

    // A port's save has whatever size its core wrote, under core IDs the DE10
    // profiles give a fixed one.
    for (const char* core : {"mister.nes", "mister.snes", "mister.gba", "mister.other"}) {
        cartridge.identity.core_id = core;
        cartridge.layout = MediaDataLayout::mister_save;
        cartridge.bytes.assign(131584, 0x21);
        cartridge.bytes.back() = 0x5a;
        assert(EncodeMediaData(cartridge, &backup).ok());
        assert(std::equal(backup.begin(), backup.begin() + 8, "FESMSAV1"));
        assert(DecodeMediaData(backup, cartridge.identity, &restored).ok());
        assert(restored.layout == MediaDataLayout::mister_save && restored.bytes == cartridge.bytes);
        auto other = cartridge.identity;
        other.game_id = "another-game";
        assert(DecodeMediaData(backup, other, &restored).code == ErrorCode::incompatible_data);
        backup[200] ^= 1;
        assert(DecodeMediaData(backup, cartridge.identity, &restored).code == ErrorCode::corrupt_data);
        cartridge.bytes.assign((1u << 20) + 1, 0);
        assert(!EncodeMediaData(cartridge, &backup).ok());
        cartridge.bytes.clear();
        assert(!EncodeMediaData(cartridge, &backup).ok());
    }
    cartridge.identity.core_id = "fes.zx81";
    cartridge.bytes.assign(8192, 0);
    assert(EncodeMediaData(cartridge, &backup).code == ErrorCode::incompatible_data);

    cartridge.identity.core_id = "mister.gba";
    cartridge.layout = MediaDataLayout::gba_sram;
    cartridge.bytes.assign(32768, 0xff);
    cartridge.bytes[9] = 0x37;
    assert(EncodeMediaData(cartridge, &backup).ok());
    assert(std::equal(backup.begin(), backup.begin() + 8, "FESGBAR1"));
    assert(DecodeMediaData(backup, cartridge.identity, &restored).ok());
    assert(restored.layout == MediaDataLayout::gba_sram && restored.bytes == cartridge.bytes);
    assert(!DecodeMediaData(backup, gameboy, &restored).ok());
    cartridge.bytes.pop_back();
    assert(!EncodeMediaData(cartridge, &backup).ok());
    cartridge.layout = MediaDataLayout::gba_flash;
    cartridge.bytes.assign(128u << 10, 0xff);
    cartridge.bytes.back() = 0x42;
    assert(EncodeMediaData(cartridge, &backup).ok());
    assert(DecodeMediaData(backup, cartridge.identity, &restored).ok());
    assert(restored.layout == MediaDataLayout::gba_flash && restored.bytes == cartridge.bytes);
    assert(!DecodeMediaData(backup, gameboy, &restored).ok());
    cartridge.layout = MediaDataLayout::gba_sram;
    assert(!EncodeMediaData(cartridge, &backup).ok());
    cartridge.layout = MediaDataLayout::gba_flash;
    cartridge.bytes.resize(32u << 10);
    assert(!EncodeMediaData(cartridge, &backup).ok());
    cartridge.layout = MediaDataLayout::gba_eeprom;
    cartridge.bytes.assign(8192, 0xff);
    cartridge.bytes.back() = 0x52;
    assert(EncodeMediaData(cartridge, &backup).ok());
    assert(DecodeMediaData(backup, cartridge.identity, &restored).ok());
    assert(restored.layout == MediaDataLayout::gba_eeprom && restored.bytes == cartridge.bytes);
    assert(!DecodeMediaData(backup, gameboy, &restored).ok());
    cartridge.layout = MediaDataLayout::gba_flash;
    assert(!EncodeMediaData(cartridge, &backup).ok());
    cartridge.layout = MediaDataLayout::gba_eeprom;
    cartridge.bytes.resize(512);
    assert(!EncodeMediaData(cartridge, &backup).ok());
    cartridge.layout = MediaDataLayout::gba_flash_rtc;
    const auto rtc_offset = 128u << 10;
    cartridge.bytes.assign(rtc_offset + 512, 0xff);
    assert(!EncodeMediaData(cartridge, &backup).ok());
    cartridge.bytes[rtc_offset] = 'T';
    cartridge.bytes[rtc_offset + 1] = 'R';
    cartridge.bytes[rtc_offset + 11] = 1;
    assert(EncodeMediaData(cartridge, &backup).ok());
    assert(DecodeMediaData(backup, cartridge.identity, &restored).ok());
    assert(restored.layout == MediaDataLayout::gba_flash_rtc && restored.bytes == cartridge.bytes);
    assert(!DecodeMediaData(backup, gameboy, &restored).ok());
    cartridge.layout = MediaDataLayout::gba_flash;
    assert(!EncodeMediaData(cartridge, &backup).ok());
    MediaDiskRecord tape; tape.identity=id; tape.layout=MediaDataLayout::zx81_tape;
    tape.bytes={0x00,0x0a,0x03,0x00,0xea,0x26,0x76};
    std::vector<unsigned char> tape_wire;
    assert(EncodeMediaData(tape,&tape_wire).ok());
    assert(tape_wire.size()==167+tape.bytes.size());
    assert(tape_wire[0]=='F' && tape_wire[1]=='E' && tape_wire[7]=='1');
    MediaDiskRecord tape_back;
    assert(DecodeMediaData(tape_wire,id,&tape_back).ok());
    assert(tape_back.layout==MediaDataLayout::zx81_tape && tape_back.bytes==tape.bytes);
    tape.bytes.clear();
    assert(!EncodeMediaData(tape,&tape_wire).ok());
    auto odd=tape; odd.bytes.assign(125,0x5a); odd.layout=MediaDataLayout::zx81_tape;
    assert(EncodeMediaData(odd,&tape_wire).ok() && DecodeMediaData(tape_wire,id,&tape_back).ok() && tape_back.bytes==odd.bytes);
    MediaDiskRecord memory; memory.identity=id; memory.identity.core_id="fes.amiga-cd32";
    memory.layout=MediaDataLayout::save_memory; memory.bytes.assign(1024,0x5a);
    assert(EncodeMediaData(memory,&tape_wire).ok() && tape_wire.size()==1024+169 &&
        std::string(tape_wire.begin(),tape_wire.begin()+8)=="FESSAVM1");
    assert(DecodeMediaData(tape_wire,memory.identity,&tape_back).ok() &&
        tape_back.layout==MediaDataLayout::save_memory && tape_back.bytes==memory.bytes);
    tape_wire[200]^=1;
    assert(DecodeMediaData(tape_wire,memory.identity,&tape_back).code==ErrorCode::corrupt_data);
    memory.identity.game_id="cd-game";
    for (unsigned at=0;at<memory.bytes.size();++at) memory.bytes[at]=static_cast<unsigned char>(at*17+(at>>9));
    assert(EncodeMediaData(memory,&tape_wire).ok());
    std::ifstream memory_fixture("tests/fixtures/media-data-v1/save-memory.json"); assert(memory_fixture.good());
    const std::string memory_text((std::istreambuf_iterator<char>(memory_fixture)),std::istreambuf_iterator<char>());
    daemon::json::Value memory_vector; assert(daemon::json::ParseResponse(memory_text,&memory_vector,&message));
    for (const auto& pair:memory_vector.object) {
        if (pair.first=="header_hex") assert(pair.second.string_value==hex(tape_wire.data(),137));
        if (pair.first=="revision") assert(pair.second.string_value==digest(tape_wire));
        if (pair.first=="namespace") assert(pair.second.string_value==MediaDataNamespace(memory.identity));
    }
    memory.bytes.assign(65537,0);
    assert(!EncodeMediaData(memory,&tape_wire).ok());
    // Inspect and discard name a record without binding it.
    {
        char discard_root[]="/tmp/fes-media-discard-XXXXXX";assert(mkdtemp(discard_root));
        const std::string ns=std::string(discard_root)+"/"+MediaDataNamespace(id);
        struct stat seen {};
        MediaDataInspection state;
        // Looking at a disk that was never saved creates nothing.
        assert(InspectMediaData(discard_root,id,&state).ok() && state.state=="absent" && state.revision=="absent" && state.bytes==0);
        assert(stat(ns.c_str(),&seen)!=0 && errno==ENOENT);
        assert(DiscardMediaData(discard_root,id,std::string(64,'0'),&state).code==ErrorCode::stale_revision);
        assert(DiscardMediaData(discard_root,id,"absent",&state).code==ErrorCode::invalid_request);
        std::unique_ptr<MediaDataFile> file;MediaDiskRecord saved;
        assert(MediaDataFile::Open(discard_root,id,&file).ok() && file->Persist(record,"absent",&saved).ok());
        assert(InspectMediaData(discard_root,id,&state).ok() && state.state=="present" && state.revision==saved.revision && state.bytes==encoded.size());
        // This record's image is not its base image, so it holds changes.
        assert(state.changed);
        // A disk saved at Stop without a write is present and unchanged.
        {
            auto same=id;same.game_id="atari-st-unwritten";same.base_media_id=digest(record.bytes);
            auto untouched=record;untouched.identity=same;
            std::unique_ptr<MediaDataFile> same_file;MediaDiskRecord same_saved;
            assert(MediaDataFile::Open(discard_root,same,&same_file).ok() && same_file->Persist(untouched,"absent",&same_saved).ok());
            same_file.reset();
            MediaDataInspection unwritten;
            assert(InspectMediaData(discard_root,same,&unwritten).ok() && unwritten.state=="present" && !unwritten.changed);
            assert(DiscardMediaData(discard_root,same,same_saved.revision,&unwritten).ok() && unwritten.state=="absent" && !unwritten.changed);
        }
        // Another game's copy of the same disk is its own record.
        auto other=id;other.game_id="atari-st-other";
        assert(InspectMediaData(discard_root,other,&state).ok() && state.state=="absent");
        assert(DiscardMediaData(discard_root,other,saved.revision,&state).code==ErrorCode::stale_revision);
        // Export writes the saved image to a new file and leaves the record.
        const std::string out=std::string(discard_root)+"/export.st";
        assert(ExportMediaData(discard_root,id,std::string(64,'0'),out,&state).code==ErrorCode::stale_revision);
        assert(stat(out.c_str(),&seen)!=0 && errno==ENOENT);
        assert(ExportMediaData(discard_root,other,saved.revision,out,&state).code==ErrorCode::stale_revision);
        assert(ExportMediaData(discard_root,id,saved.revision,"export.st",&state).code==ErrorCode::invalid_request);
        assert(ExportMediaData(discard_root,id,saved.revision,out,&state).ok() && state.state=="present" && state.revision==saved.revision && state.bytes==record.bytes.size() && state.changed);
        { std::ifstream exported(out,std::ios::binary); const std::vector<unsigned char> got((std::istreambuf_iterator<char>(exported)),std::istreambuf_iterator<char>()); assert(got==record.bytes); }
        assert(stat(out.c_str(),&seen)==0 && (seen.st_mode&0777)==0600);
        // An export never replaces a file that is already there.
        assert(ExportMediaData(discard_root,id,saved.revision,out,&state).code==ErrorCode::save_failed);
        assert(unlink(out.c_str())==0);
        assert(InspectMediaData(discard_root,id,&state).ok() && state.state=="present" && state.revision==saved.revision);
        // A stale revision leaves the record alone.
        assert(DiscardMediaData(discard_root,id,std::string(64,'0'),&state).code==ErrorCode::stale_revision);
        assert(file->Read(&saved).ok() && saved.bytes==record.bytes);
        file.reset();
        assert(DiscardMediaData(discard_root,id,saved.revision,&state).ok() && state.state=="absent" && state.revision=="absent");
        assert(stat(ns.c_str(),&seen)!=0 && errno==ENOENT);
        // The next start of that disk reads its immutable source again.
        assert(MediaDataFile::Open(discard_root,id,&file).ok() && file->Read(&saved).ok() && saved.revision=="absent" && saved.bytes.empty());
        // A record that fails its checks is named by its file and can go.
        { std::ofstream corrupt(ns+"/record.bin",std::ios::binary|std::ios::trunc); corrupt << "bad"; }
        assert(file->Read(&saved).code==ErrorCode::corrupt_data);
        assert(InspectMediaData(discard_root,id,&state).ok() && state.state=="corrupt" && state.revision.size()==64 && state.bytes==3 && !state.changed);
        const std::string corrupt_revision=state.revision;
        assert(ExportMediaData(discard_root,id,corrupt_revision,out,&state).code==ErrorCode::corrupt_data);
        assert(stat(out.c_str(),&seen)!=0 && errno==ENOENT);
        // A leftover file keeps the namespace; only the record goes.
        { std::ofstream keep(ns+"/chunk-keep"); keep << "x"; }
        assert(DiscardMediaData(discard_root,id,corrupt_revision,&state).ok() && state.state=="absent");
        assert(stat((ns+"/record.bin").c_str(),&seen)!=0 && errno==ENOENT && stat(ns.c_str(),&seen)==0);
        file.reset();
        assert(unlink((ns+"/chunk-keep").c_str())==0 && rmdir(ns.c_str())==0 && rmdir(discard_root)==0);
    }
}
