// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/core_composition.hpp"
#include "native/features.hpp"
#include "native/sha256.hpp"
#include "daemon/json.hpp"
#include <cassert>
#include <fstream>
#include <sys/stat.h>
#include <unistd.h>
#include <cstdlib>

using namespace mister;
using namespace mister::native;
namespace {
std::string Hash(const std::string& bytes) {Sha256 h;h.Update(bytes.data(),bytes.size());return Sha256Hex(h.Final());}
void Write(const std::string& path,const std::string& bytes) {std::ofstream f(path,std::ios::binary|std::ios::trunc);f<<bytes;assert(f.good());}
struct Fixture {
	std::string root,manifest,cart=std::string(40408,'c'),linked=std::string(40408,'l');
	OpenedCorePackage base;
	CoreCompositionRequest request;
	Fixture(bool coleco=false,int version=1) {
		char path[]="/tmp/fes-composition.XXXXXX";root=mkdtemp(path);
		assert(mkdir((root+"/expansion").c_str(),0700)==0);
		assert(mkdir((root+"/composition").c_str(),0700)==0);
		base.package_id=std::string(64,'a');base.descriptor.abi={coleco ? "fes.application" : "fes.simple-computer",1,0};
		const std::string slot=coleco ? "fes.expansion.coleco-bus" : "fes.expansion.zx81-bus";
		const std::string map=coleco ? (version==2 ? "fes.coleco-bus.socket/2" : "fes.coleco-bus.socket/1") : (version==2 ? "fes.zx81-bus.socket/2" : "fes.zx81-bus.socket/1");
		base.descriptor.interfaces={{slot,static_cast<std::uint16_t>(version),0,false}};
		base.descriptor.target.device="5CSEBA6U23I7";
		base.descriptor.build.id=std::string(32,'b');base.descriptor.payload.sha256=Hash("base");
		manifest="{\"cart_sha256\":\""+Hash(cart)+"\",\"cart_size\":40408,\"device\":\"5CSEBA6U23I7\",\"format\":1,"
			"\"map\":\""+map+"\",\"recipe_sha256\":\""+std::string(64,'c')+"\",\"revision\":\""+std::string(40,'d')+
			"\",\"shell_build_id\":\""+base.descriptor.build.id+"\",\"shell_package_id\":\""+base.package_id+
			"\",\"shell_sha256\":\""+base.descriptor.payload.sha256+"\",\"slot\":\""+slot+"\",\"slot_major\":"+std::to_string(version)+",\"slot_minor\":0}";
		request.expansion_path=root+"/expansion";request.payload_path=root+"/composition/linked.rbf";
		request.composition.package_id=base.package_id;request.composition.shell_sha256=base.descriptor.payload.sha256;
		request.composition.payload_sha256=Hash(linked);request.composition.payload_size=linked.size();
		Seal();Write(request.expansion_path+"/cart.rbf",cart);Write(request.payload_path,linked);
	}
	void Seal() {
		request.composition.expansion_id=Hash(std::string("fes-expansion-v1\0",17)+manifest);
		request.composition.id=Hash(std::string("fes-composition-v1\0",19)+base.package_id+std::string(1,'\0')+
			request.composition.expansion_id+std::string(1,'\0')+request.composition.payload_sha256);
		Write(request.expansion_path+"/manifest.json",manifest);
	}
	Error Open(OpenedCoreComposition* out) {return OpenCoreComposition({root},base,request,out);}
	~Fixture() {
		for(const auto& name:{"expansion/manifest.json","expansion/cart.rbf","expansion/extra","composition/linked.rbf","composition/old.rbf","alias"}) unlink((root+"/"+name).c_str());
		rmdir((root+"/expansion").c_str());rmdir((root+"/composition").c_str());assert(rmdir(root.c_str())==0);
	}
};
void ValidAndRetained() {
	Fixture f;OpenedCoreComposition out;assert(f.Open(&out).ok());
	assert(out.info.package_id==f.base.package_id && out.info.id==f.request.composition.id);
	assert(RecheckCoreComposition(out).ok());
	// Renaming/replacing the pathname cannot redirect the retained descriptor.
	assert(rename(f.request.payload_path.c_str(),(f.root+"/composition/old.rbf").c_str())==0);
	Write(f.request.payload_path,std::string(40408,'x'));assert(RecheckCoreComposition(out).ok());
	// In-place mutation of the retained inode is detected before programming.
	Write(f.root+"/composition/old.rbf",std::string(40408,'y'));assert(!RecheckCoreComposition(out).ok());
}
void ColecoBusAdmission() {
	Fixture f(true);OpenedCoreComposition out;assert(f.Open(&out).ok());
	f.base.descriptor.interfaces={{"fes.expansion.zx81-bus",1,0,false}};
	assert(!f.Open(&out).ok());
	f.base.descriptor.interfaces={{"fes.expansion.coleco-bus",1,0,false},{"fes.expansion.zx81-bus",1,0,false}};
	assert(!f.Open(&out).ok());
	f.base.descriptor.interfaces={{"fes.expansion.coleco-bus",1,0,false}};
	f.base.descriptor.abi.id="fes.simple-computer";
	assert(!f.Open(&out).ok());
}
void ColecoV2BusAdmission() {
	Fixture f(true,2);OpenedCoreComposition out;assert(f.Open(&out).ok());
	assert(RecheckCoreComposition(out).ok());
	const std::string patch="\"boundary_patch\":{\"bits\":[{\"value\":0,\"x\":3332,\"y\":803},"
		"{\"value\":1,\"x\":3333,\"y\":802}],"
		"\"contract\":\"fes.coleco.response-boundary/4\"},";
	f.manifest.insert(1,patch);f.Seal();assert(!f.Open(&out).ok());
	f.manifest.erase(1,patch.size());f.Seal();
	f.base.descriptor.interfaces[0].major=1;assert(!f.Open(&out).ok());
	f.base.descriptor.interfaces[0].major=2;
	const auto at=f.manifest.find("socket/2");assert(at!=std::string::npos);
	f.manifest.replace(at,8,"socket/1");f.Seal();assert(!f.Open(&out).ok());
}
void NativeVideoRejectsCpuOnlyComposition() {
	Fixture f(true,2);OpenedCoreComposition out;
	f.base.descriptor.format=2;f.base.descriptor.core.id="fes.coleco";
	f.base.descriptor.interfaces.push_back({"fes.fabric.video.raster-rgb888",1,0,false});
	assert(f.Open(&out).ok());
	f.base.descriptor.interfaces.back().id="fes.fabric.video.native-pixels";
	const auto error=f.Open(&out);
	assert(error.code==ErrorCode::invalid_package);
	assert(error.message=="native video shell requires a video parts composition");
}
void ZX81V2BusAdmission() {
	Fixture f(false,2);OpenedCoreComposition out;assert(f.Open(&out).ok());
	assert(RecheckCoreComposition(out).ok());
	f.base.descriptor.interfaces[0].major=1;assert(!f.Open(&out).ok());
	f.base.descriptor.interfaces[0].major=2;
	const auto at=f.manifest.find("socket/2");assert(at!=std::string::npos);
	f.manifest.replace(at,8,"socket/1");f.Seal();assert(!f.Open(&out).ok());
	f.manifest.replace(at,8,"socket/2");f.Seal();
	f.base.descriptor.interfaces[0].minor=1;assert(!f.Open(&out).ok());
	f.base.descriptor.interfaces[0].minor=0;
	f.base.descriptor.interfaces[0].required=true;assert(!f.Open(&out).ok());
	f.base.descriptor.interfaces[0].required=false;
	f.base.descriptor.abi.id="fes.application";assert(!f.Open(&out).ok());
	f.base.descriptor.abi.id="fes.computer";assert(f.Open(&out).ok());
	f.base.descriptor.abi.minor=1;assert(f.Open(&out).ok());
	f.base.descriptor.abi.minor=2;assert(!f.Open(&out).ok());
	f.base.descriptor.abi.id="fes.simple-computer";assert(!f.Open(&out).ok());
	f.base.descriptor.abi.minor=0;assert(f.Open(&out).ok());
}
void ColecoBoundaryPatchAdmission() {
	const std::string patch="\"boundary_patch\":{\"bits\":[{\"value\":0,\"x\":3332,\"y\":803},"
		"{\"value\":1,\"x\":3333,\"y\":802}],"
		"\"contract\":\"fes.coleco.response-boundary/4\"},";
	Fixture f(true);OpenedCoreComposition out;
	f.manifest.insert(1,patch);f.Seal();
	assert(f.Open(&out).ok());
	assert(RecheckCoreComposition(out).ok());
}
void RejectColecoBoundaryPatchVariants() {
	const std::string valid="\"boundary_patch\":{\"bits\":[{\"value\":0,\"x\":3332,\"y\":803},"
		"{\"value\":1,\"x\":3333,\"y\":802}],"
		"\"contract\":\"fes.coleco.response-boundary/4\"},";
	for (const auto& mutation : {
		std::pair<std::string,std::string>{"\"value\":1", "\"value\":2"},
		{"\"x\":3333", "\"x\":3334"},
		{"\"y\":803", "\"y\":804"},
		{"response-boundary/4", "response-boundary/3"},
		{"],\"contract\"", ",{\"value\":0,\"x\":3328,\"y\":906}],\"contract\""},
	}) {
		Fixture f(true);OpenedCoreComposition out;
		std::string patch=valid;
		const auto at=patch.find(mutation.first);assert(at!=std::string::npos);
		patch.replace(at,mutation.first.size(),mutation.second);
		f.manifest.insert(1,patch);f.Seal();
		assert(!f.Open(&out).ok());
	}
	Fixture zx81;OpenedCoreComposition out;
	zx81.manifest.insert(1,valid);zx81.Seal();
	assert(!zx81.Open(&out).ok());
}
void RejectBindings() {
	for(unsigned test=0;test<10;++test) {
		Fixture f;OpenedCoreComposition out;
		switch(test) {
		case 0:f.base.descriptor.interfaces.clear();break;
		case 1:f.base.descriptor.interfaces[0].required=true;break;
		case 2:f.base.descriptor.abi.id="fes.application";break;
		case 3:f.request.composition.id=std::string(64,'0');break;
		case 4:f.request.composition.package_id=std::string(64,'0');break;
		case 5:f.request.composition.shell_sha256=std::string(64,'0');break;
		case 6:f.request.composition.payload_size++;break;
		case 7:f.base.descriptor.build.id=std::string(32,'0');break;
		case 8:f.base.descriptor.target.device="other";break;
		case 9:f.base.descriptor.interfaces[0].minor=1;break;
		}
		assert(!f.Open(&out).ok());
	}
}
void RejectBytesAndPaths() {
	for(unsigned test=0;test<9;++test) {
		Fixture f;OpenedCoreComposition out;
		switch(test) {
		case 0:f.manifest+="\n";f.Seal();break;
		case 1:f.manifest.insert(1,"\"extra\":0,");f.Seal();break;
		case 2:Write(f.request.expansion_path+"/cart.rbf",std::string(40408,'x'));break;
		case 3:Write(f.request.payload_path,std::string(40408,'x'));break;
		case 4:Write(f.request.expansion_path+"/extra","x");break;
		case 5:assert(symlink(f.request.expansion_path.c_str(),(f.root+"/alias").c_str())==0);f.request.expansion_path=f.root+"/alias";break;
		case 6:f.request.expansion_path=f.root+"/expansion/../expansion";break;
		case 7:unlink(f.request.payload_path.c_str());assert(symlink((f.root+"/expansion/cart.rbf").c_str(),f.request.payload_path.c_str())==0);break;
		case 8:f.request.payload_path="/tmp/outside/linked.rbf";break;
		}
		assert(!f.Open(&out).ok());
	}
	Fixture f;OpenedCoreComposition out;assert(f.Open(&out).ok());
	Write(f.root+"/expansion/cart.rbf",std::string(40408,'z'));assert(!RecheckCoreComposition(out).ok());
}
}
void SharedGoIdentityVector() {
 // Produced independently by misteross/expansion TestAssetRoundTripAndComposition.
 const std::string manifest = R"VECTOR({"cart_sha256":"ebf60623524409a830b87c6aa99f50b61e648bd268d74b63a5163eff417f9def","cart_size":1816338,"device":"5CSEBA6U23I7","format":1,"map":"fes.zx81-bus.socket/1","recipe_sha256":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","revision":"dddddddddddddddddddddddddddddddddddddddd","shell_build_id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","shell_package_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","shell_sha256":"f38894e270e9e2771e157ebdf8767e92ad58d63de0764e7b03afdef0842ec5a0","slot":"fes.expansion.zx81-bus","slot_major":1,"slot_minor":0})VECTOR";
 assert(Hash(std::string("fes-expansion-v1\0",17)+manifest)=="f0d17b28a77c63ee338391caf258c854007e6e5854997cd8aeeb1ffc7a59b808");
 const std::string identity=std::string("fes-composition-v1\0",19)+std::string(64,'a')+
  std::string(1,'\0')+"f0d17b28a77c63ee338391caf258c854007e6e5854997cd8aeeb1ffc7a59b808"+std::string(1,'\0')+"8be0d02e30165a365e563e52c8d6adea541f68fd1941c8c98f88f480dedba5fd";
 assert(Hash(identity)=="2c13493d7e935b366908cd17a97c6e741083dddbdeeab6bb985366a52b460b4b");
}
namespace {
// Multi-slot identity: domain NUL package NUL, "<slot>:<expansion>" NUL per
// ascending slot, then the linked payload digest.
std::string SlotCompositionId(const std::string& package,
	const std::vector<CoreCompositionSlot>& slots, const std::string& payload) {
	std::string canonical=std::string("fes-composition-v2\0",19)+package+std::string(1,'\0');
	for (const auto& slot : slots) canonical+=std::to_string(slot.slot)+":"+slot.expansion_id+std::string(1,'\0');
	return Hash(canonical+payload);
}
void SlotIdentityVector() {
	// Independent Python vectors (hashlib) for the documented byte layout.
	assert(SlotCompositionId(std::string(64,'a'),{{4,std::string(64,'b')},{6,std::string(64,'c')}},std::string(64,'d'))==
		"a2faef847dc24df1194f52cea4ae4fe3f09c9f4409cdd6f56e8fccd4dcb29541");
	assert(SlotCompositionId(std::string(64,'a'),{{7,std::string(64,'b')}},std::string(64,'d'))==
		"d9e6d7b76eb78d2c9db1252344e1fef75bd294f92d7c02f7196239672ca2f8dc");
}
struct SlotFixture {
	std::string root,linked=std::string(40408,'l');
	OpenedCorePackage base;
	CoreCompositionRequest request;
	std::vector<unsigned> slots;
	std::vector<std::string> manifests,carts;
	bool c64=false, atari=false;
	explicit SlotFixture(std::vector<unsigned> selected={4,6}, bool commodore=false, bool st=false)
		: slots(std::move(selected)), c64(commodore), atari(st) {
		char path[]="/tmp/fes-slot-composition.XXXXXX";root=mkdtemp(path);
		assert(mkdir((root+"/composition").c_str(),0700)==0);
		base.package_id=std::string(64,'a');base.descriptor.abi={"fes.computer",1,0};
		base.descriptor.interfaces={{"fes.video.fixed-720p60",1,0,true},
			{atari ? "fes.expansion.atari-st-bus" : c64 ? "fes.expansion.c64-bus" : "fes.expansion.apple2-bus",1,0,false}};
		base.descriptor.target.device="5CSEBA6U23I7";
		base.descriptor.build.id=std::string(32,'b');base.descriptor.payload.sha256=Hash("base");
		for (unsigned slot : slots) {
			const std::string directory=root+"/slot"+std::to_string(slot);
			assert(mkdir(directory.c_str(),0700)==0);
			carts.push_back(std::string(40408,static_cast<char>('0'+slot)));
			manifests.push_back(Manifest(slot,carts.back()));
			Write(directory+"/cart.rbf",carts.back());
			request.expansions.push_back({static_cast<std::uint8_t>(slot),directory});
		}
		request.payload_path=root+"/composition/linked.rbf";
		request.composition.package_id=base.package_id;request.composition.shell_sha256=base.descriptor.payload.sha256;
		request.composition.payload_sha256=Hash(linked);request.composition.payload_size=linked.size();
		Write(request.payload_path,linked);
		Seal();
	}
	std::string Manifest(unsigned slot,const std::string& cart) const {
		const char* map=atari ? "fes.atari-st-bus.socket/1" : c64 ? "fes.c64-bus.sockets/1" : "fes.apple2-bus.slots/1";
		const char* bus=atari ? "fes.expansion.atari-st-bus" : c64 ? "fes.expansion.c64-bus" : "fes.expansion.apple2-bus";
		return "{\"cart_sha256\":\""+Hash(cart)+"\",\"cart_size\":40408,\"device\":\"5CSEBA6U23I7\",\"format\":1,"
			"\"map\":\""+std::string(map)+"\",\"recipe_sha256\":\""+std::string(64,'c')+"\",\"revision\":\""+std::string(40,'d')+
			"\",\"shell_build_id\":\""+base.descriptor.build.id+"\",\"shell_package_id\":\""+base.package_id+
			"\",\"shell_sha256\":\""+base.descriptor.payload.sha256+"\",\"slot\":\""+std::string(bus)+"\",\"slot_index\":"+
			std::to_string(slot)+",\"slot_major\":1,\"slot_minor\":0}";
	}
	void Seal() {
		request.composition.expansions.clear();
		for (std::size_t i=0;i<slots.size();++i) {
			Write(request.expansions[i].path+"/manifest.json",manifests[i]);
			request.composition.expansions.push_back({request.expansions[i].slot,
				Hash(std::string("fes-expansion-v1\0",17)+manifests[i])});
		}
		request.composition.id=SlotCompositionId(base.package_id,request.composition.expansions,request.composition.payload_sha256);
	}
	Error Open(OpenedCoreComposition* out) {return OpenCoreComposition({root},base,request,out);}
	~SlotFixture() {
		for (unsigned slot : slots) {
			const std::string directory=root+"/slot"+std::to_string(slot);
			for (const auto* name : {"/manifest.json","/cart.rbf","/extra"}) unlink((directory+name).c_str());
			rmdir(directory.c_str());
		}
		unlink((root+"/composition/linked.rbf").c_str());unlink((root+"/composition/other.rbf").c_str());
		rmdir((root+"/composition").c_str());assert(rmdir(root.c_str())==0);
	}
};
void SlotCompositionAdmission() {
	{
		SlotFixture f;OpenedCoreComposition out;
		const auto error=f.Open(&out);
		if (!error.ok()) fprintf(stderr,"slot composition: %s\n",error.message.c_str());
		assert(error.ok());
		assert(out.info.id==f.request.composition.id && out.info.expansion_id.empty());
		assert(out.info.expansions.size()==2 && out.info.expansions[0].slot==4 && out.info.expansions[1].slot==6);
		assert(out.expansions.size()==2 && out.expansions[1].slot==6);
		assert(RecheckCoreComposition(out).ok());
		// Every card is rechecked before programming, not only the first.
		Write(f.request.expansions[1].path+"/cart.rbf",std::string(40408,'z'));
		assert(!RecheckCoreComposition(out).ok());
	}
	// The socket set of fes.apple2-bus.slots/1 is every slot until it is sealed.
	for (unsigned slot=1;slot<=7;++slot) {
		SlotFixture f({slot});OpenedCoreComposition out;assert(f.Open(&out).ok());
	}
	SlotFixture all({1,2,3,4,5,6,7});OpenedCoreComposition out;assert(all.Open(&out).ok());
	assert(out.expansions.size()==7);
	all.base.descriptor.abi.minor=1;assert(all.Open(&out).ok());
	all.base.descriptor.abi.minor=2;assert(!all.Open(&out).ok());
	SlotFixture c64({1,2}, true);assert(c64.Open(&out).ok());
	assert(out.expansions.size()==2 && out.expansions[0].slot==1 && out.expansions[1].slot==2);
	SlotFixture io_only({2}, true);assert(io_only.Open(&out).ok());
	SlotFixture missing({3}, true);assert(!missing.Open(&out).ok());
	SlotFixture st({1}, false, true);assert(st.Open(&out).ok());
	assert(out.expansions.size()==1 && out.expansions[0].slot==1 && RecheckCoreComposition(out).ok());
	SlotFixture st_missing({2}, false, true);assert(!st_missing.Open(&out).ok());
	SlotFixture st_two({1,2}, false, true);assert(!st_two.Open(&out).ok());
	st.base.descriptor.interfaces[1].required=true;assert(!st.Open(&out).ok());
}
void RejectSlotCompositionVariants() {
	for (unsigned test=0;test<24;++test) {
		SlotFixture f;OpenedCoreComposition out;
		auto& c=f.request.composition;
		auto replace=[&](std::size_t index,const std::string& from,const std::string& to) {
			const auto at=f.manifests[index].find(from);assert(at!=std::string::npos);
			f.manifests[index].replace(at,from.size(),to);f.Seal();
		};
		switch(test) {
		case 0:replace(0,"\"slot_index\":4","\"slot_index\":5");break;
		case 1:replace(0,"\"slot_index\":4,","");break; // single-socket manifest grammar
		case 2:replace(1,"fes.apple2-bus.slots/1","fes.zx81-bus.socket/1");break;
		case 3:replace(1,"\"slot\":\"fes.expansion.apple2-bus\"","\"slot\":\"fes.expansion.zx81-bus\"");break;
		case 4:replace(0,"\"slot_major\":1","\"slot_major\":2");break;
		case 5:replace(0,"\"slot_minor\":0","\"slot_minor\":1");break;
		case 6:f.manifests[0].insert(1,"\"boundary_patch\":{\"bits\":[{\"value\":0,\"x\":3332,\"y\":803},"
			"{\"value\":1,\"x\":3333,\"y\":802}],\"contract\":\"fes.coleco.response-boundary/4\"},");f.Seal();break;
		case 7:f.base.descriptor.interfaces[1].required=true;break;
		case 8:f.base.descriptor.interfaces.pop_back();break;
		case 9:f.base.descriptor.abi.id="fes.application";break;
		case 10:f.base.descriptor.interfaces.push_back({"fes.expansion.coleco-bus",1,0,false});break;
		case 11:c.id=std::string(64,'0');break;
		case 12:c.expansions[1].expansion_id=std::string(64,'0');
			c.id=SlotCompositionId(c.package_id,c.expansions,c.payload_sha256);break;
		case 13:std::swap(f.request.expansions[0],f.request.expansions[1]);std::swap(c.expansions[0],c.expansions[1]);
			c.id=SlotCompositionId(c.package_id,c.expansions,c.payload_sha256);break;
		case 14:c.expansions[1].slot=7;c.id=SlotCompositionId(c.package_id,c.expansions,c.payload_sha256);break;
		case 15:f.request.expansions.pop_back();break;
		case 16:f.request.expansion_path=f.request.expansions[0].path;break;
		case 17:c.expansion_id=c.expansions[0].expansion_id;break;
		case 18:Write(f.request.expansions[0].path+"/extra","x");break;
		case 19:c.shell_sha256=std::string(64,'0');break;
		case 20:c.payload_size++;break;
		case 21:f.request.payload_path=f.root+"/composition/other.rbf";Write(f.request.payload_path,f.linked);break;
		case 22:Write(f.request.expansions[1].path+"/cart.rbf",std::string(40408,'z'));break;
		case 23:f.base.descriptor.build.id=std::string(32,'0');break;
		}
		assert(!f.Open(&out).ok());
	}
	// Slot 0, slot 8 and more than seven cards are outside the map.
	for (const unsigned slot : {0u,8u}) {
		SlotFixture f({4});OpenedCoreComposition out;
		f.request.expansions[0].slot=static_cast<std::uint8_t>(slot);
		f.request.composition.expansions[0].slot=static_cast<std::uint8_t>(slot);
		f.request.composition.id=SlotCompositionId(f.base.package_id,f.request.composition.expansions,
			f.request.composition.payload_sha256);
		assert(!f.Open(&out).ok());
	}
	SlotFixture eight({1,2,3,4,5,6,7});OpenedCoreComposition out;
	eight.request.expansions.push_back(eight.request.expansions.back());
	eight.request.composition.expansions.push_back(eight.request.composition.expansions.back());
	assert(!eight.Open(&out).ok());
	// A single-socket request cannot compose an Apple II shell, and a slot
	// request cannot compose a ZX81 or Coleco shell.
	SlotFixture apple2;
	CoreCompositionRequest single;
	single.expansion_path=apple2.request.expansions[0].path;single.payload_path=apple2.request.payload_path;
	single.composition=apple2.request.composition;single.composition.expansions.clear();
	single.composition.expansion_id=apple2.request.composition.expansions[0].expansion_id;
	assert(!OpenCoreComposition({apple2.root},apple2.base,single,&out).ok());
	Fixture zx81;
	CoreCompositionRequest slots=zx81.request;
	slots.expansion_path.clear();slots.composition.expansion_id.clear();
	slots.expansions={{4,zx81.request.expansion_path}};
	slots.composition.expansions={{4,zx81.request.composition.expansion_id}};
	slots.composition.id=SlotCompositionId(zx81.base.package_id,slots.composition.expansions,slots.composition.payload_sha256);
	assert(!OpenCoreComposition({zx81.root},zx81.base,slots,&out).ok());
	assert(zx81.Open(&out).ok()); // single-socket ZX81 admission is unchanged
}
// The shell is the CPU bus it declares: a renamed core id composes the same.
void DeveloperVideoPartsAdmission(bool native=false,bool st=false,bool renamed=false) {
 Fixture f(true,2);
 f.base.descriptor.format=st ? 3 : 2;
 f.base.descriptor.core.id=renamed ? "community.parts-shell" : st ? "fes.atari-st" : "fes.coleco";
 if(st) { f.base.descriptor.abi.id="fes.computer"; f.base.descriptor.interfaces[0]={"fes.expansion.atari-st-bus",1,0,false}; }
 const std::string video_slot=native ? "fes.fabric.video.native-pixels" : "fes.fabric.video.raster-rgb888";
 const std::string video_map=st ? "fes.atari-st-video.socket/1" : native ? "fes.coleco-native-video.socket/1" : "fes.coleco-video.socket/1";
 const std::string layout=st ? "fes.atari-st-video.parts/1" : native ? "fes.coleco-native-video.parts/1" : "fes.coleco-video.parts/1";
 f.base.descriptor.interfaces.push_back({video_slot,1,0,false});
 const std::string old_map="fes.coleco-bus.socket/2",old_slot="fes.expansion.coleco-bus";
 std::string cpu_manifest=f.manifest;
 if(st) {
  cpu_manifest.replace(cpu_manifest.find(old_map),old_map.size(),"fes.atari-st-bus.socket/1");
  cpu_manifest.replace(cpu_manifest.find(old_slot),old_slot.size(),"fes.expansion.atari-st-bus");
  cpu_manifest.replace(cpu_manifest.find("\"slot_major\":2"),14,"\"slot_major\":1");
  cpu_manifest.insert(cpu_manifest.find("\"slot_major\""),"\"slot_index\":1,");
 }
 f.manifest.replace(f.manifest.find(old_map),old_map.size(),video_map);
 f.manifest.replace(f.manifest.find(old_slot),old_slot.size(),video_slot);
 f.manifest.replace(f.manifest.find("\"slot_major\":2"),14,"\"slot_major\":1");
 f.request.composition.layout=layout;
 auto seal=[&]() {
  Write(f.root+"/expansion/manifest.json",f.manifest);
  f.request.expansion_path.clear();f.request.composition.expansion_id.clear();
  f.request.parts={{"video",f.root+"/expansion"}};
  auto& c=f.request.composition;
  c.parts={{"video",Hash(std::string("fes-expansion-v1\0",17)+f.manifest)}};
  const std::string canonical="fes-parts-composition-v1"+std::string(1,'\0')+c.package_id+std::string(1,'\0')+
   c.layout+std::string(1,'\0')+"video:"+c.parts[0].part_id+std::string(1,'\0')+c.payload_sha256;
  c.id=Hash(canonical);
 };
 seal();OpenedCoreComposition out;assert(f.Open(&out).ok());
 assert(out.info.parts.size()==1&&RecheckCoreComposition(out).ok());
 f.base.descriptor.abi.minor=1;assert(f.Open(&out).ok()==st);
 f.base.descriptor.abi.minor=2;assert(!f.Open(&out).ok());
 f.base.descriptor.abi.minor=0;
 f.base.descriptor.interfaces.pop_back();assert(!f.Open(&out).ok());
 f.base.descriptor.interfaces.push_back({video_slot,1,0,true});assert(!f.Open(&out).ok());
 f.base.descriptor.interfaces.back().required=false;
 f.base.descriptor.interfaces.back().minor=1;assert(!f.Open(&out).ok());f.base.descriptor.interfaces.back().minor=0;
 f.base.descriptor.interfaces.push_back({native ? "fes.fabric.video.raster-rgb888" : "fes.fabric.video.native-pixels",1,0,false});
 assert(!f.Open(&out).ok());f.base.descriptor.interfaces.pop_back();
 f.base.descriptor.interfaces.push_back(f.base.descriptor.interfaces.back());assert(!f.Open(&out).ok());f.base.descriptor.interfaces.pop_back();
 f.base.descriptor.format=st ? 2 : 3;assert(!f.Open(&out).ok());f.base.descriptor.format=st ? 3 : 2;
 if (!st) {
  f.base.descriptor.format=4;assert(!f.Open(&out).ok());
  f.base.descriptor.roms={{"coleco-bios","firmware",8192,0},{"coleco-cart","cartridge",16384,8192}};
  assert(f.Open(&out).ok());
  f.base.descriptor.roms[1].source_size=131072;assert(!f.Open(&out).ok());
  f.base.descriptor.roms.clear();f.base.descriptor.format=2;
 }
 f.request.composition.layout=native ? "fes.coleco-video.parts/1" : "fes.coleco-native-video.parts/1";
 seal();assert(!f.Open(&out).ok());f.request.composition.layout=layout;seal();
 const std::string crossed_map=native ? "fes.coleco-video.socket/1" : "fes.coleco-native-video.socket/1";
 f.manifest.replace(f.manifest.find(video_map),video_map.size(),crossed_map);seal();assert(!f.Open(&out).ok());
 f.manifest.replace(f.manifest.find(crossed_map),crossed_map.size(),video_map);seal();
 const std::string crossed_slot=native ? "fes.fabric.video.raster-rgb888" : "fes.fabric.video.native-pixels";
 f.manifest.replace(f.manifest.find(video_slot),video_slot.size(),crossed_slot);seal();assert(!f.Open(&out).ok());
 f.manifest.replace(f.manifest.find(crossed_slot),crossed_slot.size(),video_slot);seal();
 f.request.composition.parts[0].role="unregistered";assert(!f.Open(&out).ok());seal();
 f.request.composition.id[0]='0';assert(!f.Open(&out).ok());seal();
 f.manifest.insert(1,"\"unknown\":0,");seal();assert(!f.Open(&out).ok());
 f.manifest.erase(1,12);seal();assert(f.Open(&out).ok());
 // Each video layout retains its independently bound CPU part.
 // Roles, manifests and IDs stay distinct in the composition.
 const std::string cpu_path=f.root+"/cpu";
 assert(mkdir(cpu_path.c_str(),0700)==0);
 Write(cpu_path+"/manifest.json",cpu_manifest);Write(cpu_path+"/cart.rbf",f.cart);
 f.request.parts.insert(f.request.parts.begin(),{"expansion",cpu_path});
 auto& c=f.request.composition;
 c.parts.insert(c.parts.begin(),{"expansion",Hash(std::string("fes-expansion-v1\0",17)+cpu_manifest)});
 std::string canonical="fes-parts-composition-v1"+std::string(1,'\0')+c.package_id+std::string(1,'\0')+c.layout+std::string(1,'\0');
 for (const auto& part:c.parts) canonical+=part.role+":"+part.part_id+std::string(1,'\0');
 c.id=Hash(canonical+c.payload_sha256);
 assert(f.Open(&out).ok()&&out.info.parts.size()==2&&RecheckCoreComposition(out).ok());
 if (st) {
  const auto cpu_seal = [&](const std::string& manifest) {
   Write(cpu_path+"/manifest.json",manifest);
   c.parts[0].part_id=Hash(std::string("fes-expansion-v1\0",17)+manifest);
   std::string material="fes-parts-composition-v1"+std::string(1,'\0')+c.package_id+std::string(1,'\0')+c.layout+std::string(1,'\0');
   for (const auto& part:c.parts) material+=part.role+":"+part.part_id+std::string(1,'\0');
   c.id=Hash(material+c.payload_sha256);
  };
  std::string nonexistent=cpu_manifest;
  nonexistent.replace(nonexistent.find("\"slot_index\":1"),14,"\"slot_index\":2");
  cpu_seal(nonexistent);assert(!f.Open(&out).ok());
  std::string foreign=cpu_manifest;
  const std::string st_map="fes.atari-st-bus.socket/1";
  foreign.replace(foreign.find(st_map),st_map.size(),"fes.coleco-bus.socket/2");
  cpu_seal(foreign);assert(!f.Open(&out).ok());
  cpu_seal(cpu_manifest);assert(f.Open(&out).ok());
 }
 assert(unlink((cpu_path+"/manifest.json").c_str())==0);
 assert(unlink((cpu_path+"/cart.rbf").c_str())==0);
 assert(rmdir(cpu_path.c_str())==0);
 Write(f.root+"/expansion/cart.rbf",std::string(40408,'x'));assert(!RecheckCoreComposition(out).ok());
}


std::string StaticFixtureFile(const std::string& name) {
 std::ifstream in("tests/fixtures/core-bundle-v5/"+name,std::ios::binary);
 assert(in.good());return {std::istreambuf_iterator<char>(in),std::istreambuf_iterator<char>()};
}
const mister::daemon::json::Value& StaticField(const mister::daemon::json::Value& value,const char* name) {
 for (const auto& field:value.object) if (field.first==name) return field.second;
 assert(false);return value;
}
std::uint64_t StaticNumber(const mister::daemon::json::Value& value) {
 using mister::daemon::json::Type;
 assert(value.type==Type::integer || value.type==Type::unsigned_integer);
 if (value.type==Type::integer) {assert(value.integer_value>=0);return value.integer_value;}
 return value.unsigned_value;
}
struct StaticFixture {
 std::string root,manifest;
 OpenedCorePackage base;
 CoreStaticCompositionRequest request;
 explicit StaticFixture(bool selected=true) {
  char path[]="/tmp/fes-static-composition.XXXXXX";const auto created=mkdtemp(path);assert(created);root=created;
  assert(mkdir((root+"/package").c_str(),0700)==0);assert(mkdir((root+"/expansion").c_str(),0700)==0);
  Write(root+"/package/manifest.toml",StaticFixtureFile("manifests/valid-basic.toml"));
  Write(root+"/package/core.rbf",StaticFixtureFile("payloads/base.rbf"));
  Write(root+"/package/persona.rbf",StaticFixtureFile("payloads/persona.rbf"));
  manifest=StaticFixtureFile("expansions/ram16k/manifest.json");
  Write(root+"/expansion/manifest.json",manifest);Write(root+"/expansion/cart.rbf",StaticFixtureFile("expansions/ram16k/cart.rbf"));
  auto id=StaticFixtureFile("identities/valid-basic.sha256");assert(id.back()=='\n');id.pop_back();
  assert(OpenCorePackage({root},root+"/package",id,&base).ok());
  mister::daemon::json::Value vectors;std::string message;
  assert(mister::daemon::json::Parse(StaticFixtureFile("compositions.json"),&vectors,&message));
  assert(vectors.array.size()==2);
  const auto& vector=vectors.array[selected ? 1 : 0];
  assert(StaticField(vector,"name").string_value==(selected ? "ram16k" : "empty"));
  const auto& c=StaticField(vector,"composition");auto& out=request.composition;
  out.id=StaticField(c,"composition_id").string_value;out.package_id=StaticField(c,"package_id").string_value;
  out.base_sha256=StaticField(c,"base_sha256").string_value;out.base_size=StaticNumber(StaticField(c,"base_size"));
  out.persona_sha256=StaticField(c,"persona_sha256").string_value;out.persona_size=StaticNumber(StaticField(c,"persona_size"));
  out.control_build_id=StaticField(c,"control_build_id").string_value;
  out.hardware_id=static_cast<std::uint32_t>(StaticNumber(StaticField(c,"hardware_id")));
  if (selected) {request.expansion_path=root+"/expansion";out.expansion_id=StaticField(c,"expansion_id").string_value;}
 }
 ~StaticFixture() {
  for (const auto& name:{"package/manifest.toml","package/core.rbf","package/persona.rbf","expansion/manifest.json","expansion/cart.rbf","expansion/old.rbf","expansion/extra","alias"}) unlink((root+"/"+name).c_str());
  assert(rmdir((root+"/package").c_str())==0);assert(rmdir((root+"/expansion").c_str())==0);assert(rmdir(root.c_str())==0);
 }
 Error Open(OpenedCoreStaticComposition* out) {return OpenCoreStaticComposition({root},base,request,out);}
 void Replace(const std::string& from,const std::string& to) {
  const auto pos=manifest.find(from);assert(pos!=std::string::npos);manifest.replace(pos,from.size(),to);Write(root+"/expansion/manifest.json",manifest);
 }
};
void StaticSharedGoldenAndRetainedFiles() {
 for (bool selected:{false,true}) {
  StaticFixture f(selected);OpenedCoreStaticComposition out;
  const auto result=f.Open(&out);if (!result.ok()) fprintf(stderr,"static golden: %s\n",result.message.c_str());
  assert(result.ok());assert(out.info.id==f.request.composition.id);
  assert(out.persona(f.base).fd()==(selected ? out.expansion.cart.fd() : f.base.persona.fd()));
  assert(RecheckCoreStaticComposition(f.base,out).ok());
  // The parser corpus has only two interfaces, not the full standard ABI.
  assert(CheckCoreCompatibility(f.base.descriptor,NativePlatform::de25_nano).code==
   (De25StaticEnabled()?ErrorCode::unsupported_abi:ErrorCode::unsupported_programming_profile));
  CoreCompositionRequest ordinary;OpenedCoreComposition linked;
  assert(!OpenCoreComposition({f.root},f.base,ordinary,&linked).ok());
  if (selected) {
   assert(rename((f.root+"/expansion/cart.rbf").c_str(),(f.root+"/expansion/old.rbf").c_str())==0);
   Write(f.root+"/expansion/cart.rbf",std::string(out.info.persona_size,'x'));
   assert(RecheckCoreStaticComposition(f.base,out).ok());
   Write(f.root+"/expansion/old.rbf",std::string(out.info.persona_size,'x'));
  } else Write(f.root+"/package/persona.rbf",std::string(out.info.persona_size,'x'));
  assert(!RecheckCoreStaticComposition(f.base,out).ok());
 }
 // Selecting a partial still verifies the sealed, unused default persona.
 StaticFixture f;OpenedCoreStaticComposition out;assert(f.Open(&out).ok());
 Write(f.root+"/package/persona.rbf",std::string(f.base.persona.size(),'z'));
 assert(!RecheckCoreStaticComposition(f.base,out).ok());
}
void StaticRejectsMismatchesAndPaths() {
 const std::vector<std::pair<std::string,std::string>> edits={
  {std::string(32,'1'),std::string(32,'f')},
  {std::string(64,'2'),std::string(64,'f')},{std::string(64,'3'),std::string(64,'f')},
  {std::string(64,'4'),std::string(64,'f')},{std::string(64,'5'),std::string(64,'f')},
  {"3221401602","4294967295"},{"A5EB013BB23BE4SCS","5CSEBA6U23I7"},
  {"fes.de25-zx81-bus.partial/1","fes.zx81-bus.socket/2"},
  {"\"format\":2","\"format\":1"},{"\"slot_major\":2","\"slot_major\":1"},
  {"\"cart_size\":25","\"cart_size\":26"},
  {"0123456789abcdef0123456789abcdef",std::string(32,'f')},
  {"\"shell_package_id\":\"1","\"shell_package_id\":\"f"},
  {"\"shell_sha256\":\"e","\"shell_sha256\":\"f"},
  {"\"partial\":{","\"extra\":0,\"partial\":{"},
  {"\"format\":2","\"format\":2,\"format\":2"},
 };
 for (const auto& edit:edits) {StaticFixture f;f.Replace(edit.first,edit.second);OpenedCoreStaticComposition out;assert(!f.Open(&out).ok());}
 for (int variant=0;variant<9;++variant) {
  StaticFixture f;OpenedCoreStaticComposition out;
  switch (variant) {
   case 0:Write(f.root+"/expansion/cart.rbf",std::string(25,'x'));break;
   case 1:Write(f.root+"/expansion/extra","x");break;
   case 2:assert(unlink((f.root+"/expansion/manifest.json").c_str())==0);
    assert(symlink("../package/manifest.toml",(f.root+"/expansion/manifest.json").c_str())==0);break;
   case 3:assert(symlink("expansion",(f.root+"/alias").c_str())==0);f.request.expansion_path=f.root+"/alias";break;
   case 4:f.request.expansion_path=f.root+"/package/../expansion";break;
   case 5:f.request.expansion_path.clear();break;
   case 6:Write(f.root+"/package/core.rbf",std::string(f.base.payload.size(),'x'));break;
   case 7:f.base.descriptor.format=2;break;
   case 8:f.base.descriptor.target.programming_profile="de25-linux-computer-v1";break;
  }
  assert(!f.Open(&out).ok());
 }
 for (int variant=0;variant<10;++variant) {
  StaticFixture f;OpenedCoreStaticComposition out;auto& c=f.request.composition;
  switch (variant) {
   case 0:c.id=std::string(64,'f');break;case 1:c.package_id=std::string(64,'f');break;
   case 2:c.expansion_id=std::string(64,'f');break;case 3:c.base_sha256=std::string(64,'f');break;
   case 4:++c.base_size;break;case 5:c.persona_sha256=std::string(64,'f');break;
   case 6:++c.persona_size;break;case 7:c.control_build_id=std::string(32,'f');break;
   case 8:c.hardware_id=0xc001a001u;break;case 9:c.expansion_id.clear();break;
  }
  assert(!f.Open(&out).ok());
 }
 StaticFixture f;OpenedCoreStaticComposition out;assert(f.Open(&out).ok());
 Write(f.root+"/expansion/manifest.json",f.manifest+" ");assert(!RecheckCoreStaticComposition(f.base,out).ok());
}

}
int main() {StaticSharedGoldenAndRetainedFiles();StaticRejectsMismatchesAndPaths();DeveloperVideoPartsAdmission();DeveloperVideoPartsAdmission(true);DeveloperVideoPartsAdmission(false,true);DeveloperVideoPartsAdmission(false,false,true);DeveloperVideoPartsAdmission(false,true,true);NativeVideoRejectsCpuOnlyComposition();SharedGoIdentityVector();ValidAndRetained();ColecoBusAdmission();ColecoV2BusAdmission();ZX81V2BusAdmission();ColecoBoundaryPatchAdmission();RejectColecoBoundaryPatchVariants();RejectBindings();RejectBytesAndPaths();
	SlotIdentityVector();SlotCompositionAdmission();RejectSlotCompositionVariants();
	puts("core_composition_test: static persona, single-socket and multi-slot admission passed");}
