// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "libmister-runtime/runtime.h"
#include <string>
namespace mister_test {
// The shell every standard machine declares, without its media.
inline mister::CoreDescriptor De25StandardShellDescriptor(const char* core) {
 mister::CoreDescriptor d;d.format=2;d.core.id=core;
 d.target.platform="de25_nano";d.target.device="A5EB013BB23BE4SCS";
 d.target.programming_profile="de25-linux-computer-v1";
 d.abi={"fes.computer",1,0};d.build.id="0123456789abcdeffedcba9876543210";
 for(const char* id:{"fes.video.fixed-720p60","fes.keyboard.hid","fes.gamepad.ports",
     "fes.audio.pcm-s16-stereo-48k","fes.video.session-display","fes.fabric.video.display-plane"})
  d.interfaces.push_back({id,1,0,true});
 d.interfaces.push_back({"fes.fabric.de25-scanout",1,3,true});return d;
}
// A MiSTer port behind fes.mister-shell 1.0..1.2 (boards/de25nano/mister_shell).
inline mister::CoreDescriptor De25MisterShellDescriptor(const char* core="mister.template") {
 mister::CoreDescriptor d;d.format=2;d.core.id=core;
 d.target.platform="de25_nano";d.target.device="A5EB013BB23BE4SCS";
 d.target.programming_profile="de25-mister-shell-v1";
 d.abi={"fes.mister-shell",1,0};d.build.id="0123456789abcdeffedcba9876543210";
 d.interfaces={{"fes.video.fixed-720p60",1,0,true},{"fes.audio.pcm-s16-stereo-48k",1,0,true},
  {"fes.video.session-display",1,0,true},{"fes.fabric.video.display-plane",1,0,true},
  {"fes.fabric.de25-scanout",1,3,true},{"fes.gamepad",1,0,true}};
 return d;
}
// A MiSTer port behind fes.mister-shell 1.3 with HPS DDR capture window.
inline mister::CoreDescriptor De25MisterShellCaptureDescriptor(const char* core="mister.template") {
 auto d=De25MisterShellDescriptor(core);
 d.abi={"fes.mister-shell",1,3};
 d.interfaces.push_back({"fes.memory.hps-ddr",1,0,true});
 d.interfaces.push_back({"fes.fabric.de25-hps-window",1,0,true});
 d.interfaces.push_back({"fes.capture.de25-native",1,0,false});
 return d;
}
// A ZX81-family package (boards/de25nano/producers/build_zx81_package.py)
// lists its cassette between audio and the session plane; the ZX80 has no
// tape write.
inline mister::CoreDescriptor De25StandardDescriptor(const char* core="fes.zx81") {
 auto d=De25StandardShellDescriptor(core);
 if(std::string(core)=="fes.zx80")d.interfaces.insert(d.interfaces.begin()+4,{"fes.media.zx81-tape",1,0,true});
 else d.interfaces.insert(d.interfaces.begin()+4,{{"fes.media.zx81-tape",1,0,true},{"fes.media.zx81-tape-write",1,0,true}});
 return d;
}
// A firmware machine is format 3: the sealed ROM requirement names the image
// its upload endpoint takes, and the map is the unpatched-payload encoding.
inline void De25FirmwareRequirement(mister::CoreDescriptor* d,std::uint64_t bytes) {
 d->format=3;d->rom.id="machine-rom";d->rom.role="firmware";d->rom.source_size=bytes;
 d->rom.file="rom-map.json";d->rom.size=1;d->rom.sha256=std::string(64,'1');
 d->interfaces.push_back({"fes.fabric.firmware-upload",1,0,true});
}
// The optional snapshot formats a Spectrum model's cassette unit restores, as
// on DE10: 48K ones on every model, 128K ones on the paged models and +2A/+3
// ones on the +3.
inline void De25SpectrumSnapshots(mister::CoreDescriptor* d) {
 const std::string id=d->core.id;
 d->interfaces.push_back({"fes.media.spectrum-snapshot",1,0,false});
 if(id!="fes.spectrum")d->interfaces.push_back({"fes.media.spectrum-snapshot-128",1,0,false});
 if(id=="fes.spectrum-plus3")d->interfaces.push_back({"fes.media.spectrum-snapshot-plus3",1,0,false});
}
// Live capability word 0x202f (legacy non-window Spectrum bench / mock fixtures).
inline mister::CoreDescriptor De25SpectrumDescriptor(std::uint64_t bytes=16384,const char* id="fes.spectrum") {
 auto d=De25StandardShellDescriptor(id);
 d.interfaces.push_back({"fes.media.spectrum-tape",2,0,true});
 De25SpectrumSnapshots(&d);
 De25FirmwareRequirement(&d,bytes);return d;
}
// Live capability word 0x302f: standard Spectrum with HPS DDR capture window.
inline mister::CoreDescriptor De25SpectrumCaptureDescriptor(std::uint64_t bytes=16384,const char* id="fes.spectrum") {
 auto d=De25SpectrumDescriptor(bytes,id);
 d.interfaces.push_back({"fes.memory.hps-ddr",1,0,true});
 d.interfaces.push_back({"fes.fabric.de25-hps-window",1,0,true});
 d.interfaces.push_back({"fes.capture.de25-native",1,0,false});
 return d;
}
// Live capability word 0xa02f: the Spectrum's with the disk (bit 15), media
// unit 1 (boards/de25nano/spectrum/standard_tb.cpp, disk models).
inline mister::CoreDescriptor De25SpectrumDiskDescriptor(const char* id,std::uint64_t bytes) {
 auto d=De25StandardShellDescriptor(id);
 d.interfaces.push_back({"fes.media.spectrum-tape",2,0,true});
 De25SpectrumSnapshots(&d);
 d.interfaces.push_back({"fes.media.spectrum-disk",1,0,true});
 // The optional controller names the disk's image format, as on DE10.
 d.interfaces.push_back({std::string(id)=="fes.pentagon"?"fes.media.spectrum-disk-trdos":"fes.media.spectrum-disk-plus3",
  1,0,false});
 De25FirmwareRequirement(&d,bytes);return d;
}
// Live capability words 0xb02f and 0x0402: every Spectrum model in one core,
// chosen by fes.machine.model (boards/de25nano/spectrum/standard_tb.cpp).
inline mister::CoreDescriptor De25SpectrumModelsDescriptor() {
 auto d=De25StandardShellDescriptor("fes.spectrum");
 d.abi={"fes.computer",1,1};
 d.interfaces.push_back({"fes.media.spectrum-tape",2,0,true});
 d.interfaces.push_back({"fes.media.spectrum-disk",1,0,true});
 for(const char* id:{"fes.media.spectrum-disk-plus3","fes.media.spectrum-disk-trdos","fes.media.spectrum-snapshot",
     "fes.media.spectrum-snapshot-128","fes.media.spectrum-snapshot-plus3"})d.interfaces.push_back({id,1,0,false});
 for(const char* id:{"fes.persistence.words","fes.machine.model","fes.memory.hps-ddr","fes.fabric.de25-hps-window"})
  d.interfaces.push_back({id,1,0,true});
 d.interfaces.push_back({"fes.capture.de25-native",1,0,false});
 De25FirmwareRequirement(&d,163840);return d;
}
// Live capability word 0x278f (legacy non-window Atari ST bench / mock fixtures).
inline mister::CoreDescriptor De25AtariStDescriptor() {
 auto d=De25StandardShellDescriptor("fes.atari-st");
 for(const char* id:{"fes.mouse.relative","fes.media.atari-st-floppy","fes.media.atari-st-floppy-write",
     "fes.media.atari-st-floppy-geometry"})d.interfaces.push_back({id,1,0,true});
 De25FirmwareRequirement(&d,196608);return d;
}
// Live capability word 0x378f: standard Atari ST with HPS DDR capture window.
inline mister::CoreDescriptor De25AtariStCaptureDescriptor() {
 auto d=De25AtariStDescriptor();
 d.interfaces.push_back({"fes.memory.hps-ddr",1,0,true});
 d.interfaces.push_back({"fes.fabric.de25-hps-window",1,0,true});
 d.interfaces.push_back({"fes.capture.de25-native",1,0,false});
 return d;
}
// The pc386 package (boards/de25nano/producers/build_pc386_package.py):
// fes.computer 1.1, the DE10 package's interfaces in its order, no gamepad,
// then its window, paged ATA and the scanout.
inline mister::CoreDescriptor De25Pc386Descriptor() {
 mister::CoreDescriptor d=De25StandardShellDescriptor("fes.pc386");
 d.abi={"fes.computer",1,1};d.interfaces.clear();
 for(const char* id:{"fes.video.fixed-720p60","fes.keyboard.events","fes.audio.pcm-s16-stereo-48k","fes.mouse.relative",
     "fes.memory.hps-ddr","fes.video.session-display","fes.fabric.video.display-plane","fes.media.ata-disk",
     "fes.persistence.words","fes.rtc.wall-clock","fes.pc386.machine","fes.media.pc-floppy",
     "fes.fabric.de25-hps-window","fes.fabric.de25-ata-paged"})
  d.interfaces.push_back({id,1,0,true});
 d.interfaces.push_back({"fes.fabric.de25-scanout",1,3,true});return d;
}
// Live capability word 0x204f (boards/de25nano/c64/standard_tb.cpp).
inline mister::CoreDescriptor De25C64Descriptor() {
 auto d=De25StandardShellDescriptor("fes.c64");
 d.interfaces.push_back({"fes.media.c64-disk",1,0,true});
 De25FirmwareRequirement(&d,36864);return d;
}
// The one C64 core: its fes.machine.model setting is a fes.computer 1.1
// interface with the persistence words that carry it.
inline mister::CoreDescriptor De25C64ModelsDescriptor() {
 auto d=De25C64Descriptor();d.abi.minor=1;
 d.interfaces.insert(d.interfaces.end()-1,{{"fes.persistence.words",1,0,true},{"fes.machine.model",1,0,true}});
 return d;
}
// Live capability words 0x200f and 0x0072 (boards/de25nano/pcxt/standard_tb.cpp):
// the PC/XT floppy, its write extension, and per-game settings are fes.computer 1.1 interfaces.
inline mister::CoreDescriptor De25PcxtDescriptor() {
 auto d=De25StandardShellDescriptor("fes.pcxt-dos");d.abi.minor=1;
 for(const char* id:{"fes.media.pcxt-floppy","fes.media.pcxt-floppy-write","fes.persistence.words","fes.pcxt.machine"})
  d.interfaces.push_back({id,1,0,true});
 De25FirmwareRequirement(&d,73728);return d;
}
}
