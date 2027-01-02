// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "de25_standard_descriptor.hpp"
#include "native/core_package.hpp"
#include "native/appcore_elf.hpp"
#include "native/core_driver.hpp"
#include "native/de25_core_contract.hpp"
#include "native/generated/de10_nano_programming.hpp"
#include "native/generated/fes_core.hpp"
#include "native/sha256.hpp"

#include <algorithm>
#include <assert.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/stat.h>
#include <unistd.h>

#include <array>
#include <cerrno>
#include <cstdint>
#include <fstream>
#include <iterator>
#include <string>
#include <utility>
#include <vector>

namespace {

const char* const kFixtures = "tests/fixtures/core-bundle-v2";

std::string ReadFile(const std::string& path)
{
	std::ifstream input(path, std::ios::binary);
	assert(input.good());
	return std::string(std::istreambuf_iterator<char>(input),
		std::istreambuf_iterator<char>());
}

void WriteFile(const std::string& path, const std::string& bytes)
{
	const int descriptor = open(path.c_str(), O_WRONLY | O_CREAT | O_EXCL, 0600);
	assert(descriptor >= 0);
	std::size_t offset = 0;
	while (offset < bytes.size()) {
		const ssize_t count = write(descriptor, bytes.data() + offset,
			bytes.size() - offset);
		assert(count > 0);
		offset += static_cast<std::size_t>(count);
	}
	assert(close(descriptor) == 0);
}

struct TempDirectory {
	TempDirectory()
	{
		char pattern[] = "/tmp/libmister-core-package.XXXXXX";
		char* created = mkdtemp(pattern);
		assert(created != nullptr);
		path = created;
	}
	TempDirectory(const TempDirectory&) = delete;
	TempDirectory& operator=(const TempDirectory&) = delete;
	TempDirectory(TempDirectory&& other) noexcept
		: path(std::move(other.path)), entries(std::move(other.entries))
	{
		other.path.clear();
	}
	~TempDirectory()
	{
		if (path.empty()) return;
		for (const std::string& name : entries) {
			const std::string entry = path + "/" + name;
			struct stat metadata = {};
			if (lstat(entry.c_str(), &metadata) != 0) continue;
			if (S_ISDIR(metadata.st_mode)) assert(rmdir(entry.c_str()) == 0);
			else assert(unlink(entry.c_str()) == 0);
		}
		assert(rmdir(path.c_str()) == 0);
	}
	void Add(const std::string& name, const std::string& bytes)
	{
		WriteFile(path + "/" + name, bytes);
		entries.push_back(name);
	}
	std::string path;
	std::vector<std::string> entries;
};

TempDirectory PackageFromFixture(const std::string& manifest)
{
	TempDirectory package;
	package.Add("manifest.toml", ReadFile(std::string(kFixtures) +
		"/manifests/" + manifest + ".toml"));
	package.Add("core.rbf", ReadFile(std::string(kFixtures) +
		"/payloads/" + (manifest == "invalid-empty-payload" ?
		"empty.rbf" : "fes-fixture.rbf")));
	return package;
}

std::string Digest(const std::string& input, const std::vector<std::size_t>& chunks)
{
	mister::native::Sha256 hash;
	std::size_t offset = 0;
	for (const std::size_t chunk : chunks) {
		assert(chunk <= input.size() - offset);
		hash.Update(input.data() + offset, chunk);
		offset += chunk;
	}
	assert(offset == input.size());
	return mister::native::Sha256Hex(hash.Final());
}

void TestSha256StandardVectorsAndStreaming()
{
	struct Vector { std::string input, expected; };
	const std::vector<Vector> vectors = {
		{"", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"abc", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
		{std::string(55, 'a'), "9f4390f8d30c2dd92ec9f095b65e2b9ae9b0a925a5258e241c9f1e910f734318"},
		{std::string(56, 'a'), "b35439a4ac6f0948b6d6f9e3c6af0f5f590ce20f1bde7090ef7970686ec6738a"},
		{std::string(64, 'a'), "ffe054fe7ae0cb6dc65c3af9b61d5209f439851db43d0ba5997337df154668eb"},
		{std::string(65, 'a'), "635361c48bb9eab14198e76ea8ab7f1a41685d6ad62aa9146d301d4f17eb0ae0"},
	};
	for (const Vector& vector : vectors) {
		assert(Digest(vector.input, {vector.input.size()}) == vector.expected);
		std::vector<std::size_t> chunks(vector.input.size(), 1);
		assert(Digest(vector.input, chunks) == vector.expected);
	}
}

void TestAllSharedFixturesAndExactIdentity()
{
	struct Valid { const char* name; const char* id; };
	const std::vector<Valid> valid = {
		{"valid-basic", "b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0"},
		{"valid-semver-prerelease-build", "03e7a0f933040eb392f73e14e37c4be9fa710249e47a24e49d67bc764a7e20a9"},
		{"valid-unknown-abi", "033fd02cab5ca1533d617e9adecbb2e975182672aebf669b9b9b7485f2a5d4ae"},
		{"valid-multibyte-bounds", "4e96d5f93d7c3477f8107e1a708e64c0daf607e8f6b628b9edfd15b784779d34"},
		{"valid-literal-strings", "5b3ec8ce5c12e347f1cce73ea858090c5204777a666d864a5b30672a34cbf2ab"},
		{"valid-dotted-keys", "ee3cedac57cfa50585540b8a8909aedb636a09c36dd9240b82a48305ae8b1a83"},
		{"valid-inline-tables", "ab48a770796990d08f3e8ba0404335af2f99cd06c4f6b1790f4e03db62f6b299"},
	};
	for (const Valid& fixture : valid) {
		TempDirectory package = PackageFromFixture(fixture.name);
		mister::native::OpenedCorePackage opened;
		const mister::Error error = mister::native::OpenCorePackage(
			package.path, fixture.id, &opened);
		if (!error.ok()) fprintf(stderr, "%s: %s\n", fixture.name, error.message.c_str());
		assert(error.ok());
		assert(opened.package_id == fixture.id);
		assert(opened.payload.fd() >= 0 && opened.payload.size() == 12);
		assert(opened.manifest_bytes == ReadFile(package.path + "/manifest.toml"));
	}

	const std::vector<std::string> invalid = {
		"invalid-missing-field", "invalid-wrong-type", "invalid-unknown-field",
		"invalid-duplicate-key", "invalid-duplicate-interface", "invalid-utf8",
		"invalid-empty-name", "invalid-oversized-name-utf8",
		"invalid-oversized-description-utf8", "invalid-boolean-size",
		"invalid-boolean-version", "invalid-float-size", "invalid-float-version",
		"invalid-payload-file", "invalid-payload-digest", "invalid-payload-size",
		"invalid-control-character", "invalid-malformed-repository",
		"invalid-malformed-repository-uri", "invalid-malformed-revision",
		"invalid-oversized-manifest", "invalid-empty-payload",
	};
	for (const std::string& fixture : invalid) {
		TempDirectory package = PackageFromFixture(fixture);
		mister::native::OpenedCorePackage opened;
		const mister::Error error = mister::native::OpenCorePackage(
			package.path, "", &opened);
		if (error.code != mister::ErrorCode::invalid_request)
			fprintf(stderr, "%s unexpectedly admitted: %s\n", fixture.c_str(), error.message.c_str());
		assert(error.code == mister::ErrorCode::invalid_request);
		assert(opened.payload.fd() == -1);
	}
}

void TestDescriptorFieldsAndCompatibilityAreSeparate()
{
	TempDirectory package = PackageFromFixture("valid-basic");
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(package.path,
		"b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0",
		&opened).ok());
	const mister::native::CoreDescriptor& descriptor = opened.descriptor;
	assert(descriptor.format == 2 && descriptor.core.id == "fes.pong");
	assert(descriptor.core.name == "FES Pong" && descriptor.core.system.empty());
	assert(descriptor.target.platform == "de10_nano");
	assert(descriptor.target.device == "5CSEBA6U23I7");
	assert(descriptor.target.programming_profile == "fes-gp-v1");
	assert(descriptor.payload.file == "core.rbf" && descriptor.payload.size == 12);
	assert(descriptor.abi.id == "fes.simple-game");
	assert(descriptor.abi.major == 1 && descriptor.abi.minor == 0);
	assert(descriptor.interfaces.size() == 2);
	assert(descriptor.build.id == "0123456789abcdef0123456789abcdef");
	assert(mister::native::CheckCoreCompatibility(descriptor).ok());

	TempDirectory future = PackageFromFixture("valid-unknown-abi");
	mister::native::OpenedCorePackage unknown;
	assert(mister::native::OpenCorePackage(future.path, "", &unknown).ok());
	assert(mister::native::CheckCoreCompatibility(unknown.descriptor).code ==
		mister::ErrorCode::unsupported_abi);

	auto incompatible = descriptor;
	incompatible.abi.minor = 1;
	assert(!mister::native::CheckCoreCompatibility(incompatible).ok());
	incompatible = descriptor;
	incompatible.target.platform = "vendor.board";
	assert(!mister::native::CheckCoreCompatibility(incompatible).ok());
	incompatible = descriptor;
	incompatible.target.programming_profile = "development-contained-v1";
	assert(mister::native::CheckCoreCompatibility(incompatible).code ==
		mister::ErrorCode::unsupported_programming_profile);
	incompatible = descriptor;
	incompatible.target.programming_profile = "mister-v1";
	incompatible.abi = {"mister", 1, 0};
	incompatible.interfaces.clear();
	assert(mister::native::CheckCoreCompatibility(incompatible).code ==
		mister::ErrorCode::unsupported_programming_profile);
	incompatible.abi.minor = 1;
	assert(!mister::native::CheckCoreCompatibility(incompatible).ok());
	incompatible = descriptor;
	incompatible.interfaces[0].major = 2;
	assert(!mister::native::CheckCoreCompatibility(incompatible).ok());
	incompatible = descriptor;
	incompatible.interfaces[0].minor = 1;
	assert(!mister::native::CheckCoreCompatibility(incompatible).ok());
	incompatible = descriptor;
	incompatible.interfaces.push_back({"vendor.optional", 7, 9, false});
	assert(mister::native::CheckCoreCompatibility(incompatible).ok());
	incompatible = descriptor;
	incompatible.interfaces.erase(incompatible.interfaces.begin());
	assert(!mister::native::CheckCoreCompatibility(incompatible).ok());
}

void TestSimpleComputerCompatibilityRequiresKeyboardVideoAndMedia()
{
	mister::native::CoreDescriptor descriptor;
	descriptor.target.platform = "de10_nano";
	descriptor.target.device = "5CSEBA6U23I7";
	descriptor.target.programming_profile = "fes-gp-v1";
	descriptor.abi = {"fes.simple-computer", 1, 0};
	descriptor.interfaces = {
		{"fes.keyboard", 1, 0, true},
		{"fes.video.fixed-720p60", 1, 0, true},
		{"fes.media.blob", 1, 0, true},
	};
	assert(mister::native::CheckCoreCompatibility(descriptor).ok());
	auto missing = descriptor;
	missing.interfaces.pop_back();
	assert(!mister::native::CheckCoreCompatibility(missing).ok());
	auto linked_cartridge = missing;
	linked_cartridge.format = 3;
	linked_cartridge.rom.role = "cartridge";
	assert(mister::native::CheckCoreCompatibility(linked_cartridge).ok());
	linked_cartridge.rom.role = "firmware";
	assert(!mister::native::CheckCoreCompatibility(linked_cartridge).ok());
	auto gamepad = descriptor;
	gamepad.interfaces.push_back({"fes.gamepad", 1, 0, true});
	assert(!mister::native::CheckCoreCompatibility(gamepad).ok());
	auto stream = descriptor;
	stream.interfaces.push_back({"fes.media.blob-stream", 1, 0, true});
	assert(mister::native::CheckCoreCompatibility(stream).ok());
	stream.interfaces.back().major = 2;
	assert(!mister::native::CheckCoreCompatibility(stream).ok());
	stream.interfaces.back().required = false;
	assert(mister::native::CheckCoreCompatibility(stream).ok());
	stream.interfaces.back() = {"fes.media.blob-stream", 1, 0, true};
	stream.interfaces.erase(stream.interfaces.begin() + 2);
	assert(!mister::native::CheckCoreCompatibility(stream).ok()); // legacy remains required
	auto audio = descriptor;
	audio.interfaces.push_back({"fes.audio.pcm-s16-stereo-48k", 1, 0, true});
	assert(mister::native::CheckCoreCompatibility(audio).ok());
	audio.interfaces.back().required = false;
	assert(!mister::native::CheckCoreCompatibility(audio).ok());
	audio.interfaces.back() = {"fes.audio.pcm-s16-stereo-48k", 2, 0, true};
	assert(!mister::native::CheckCoreCompatibility(audio).ok());
 auto display=descriptor;
 display.interfaces.push_back({"fes.video.session-display",1,0,true});
 assert(!mister::native::CheckCoreCompatibility(display).ok());
 display.interfaces.push_back({"fes.memory.hps-ddr",1,0,true});
 // A plane from before the shared display plane is refused before
 // programming, and the shared plane is not a display on its own.
 assert(mister::native::CheckCoreCompatibility(display).code==mister::ErrorCode::unsupported_interface);
 auto plane_only=descriptor;
 plane_only.interfaces.push_back({"fes.memory.hps-ddr",1,0,true});
 plane_only.interfaces.push_back({"fes.fabric.video.display-plane",1,0,true});
 assert(mister::native::CheckCoreCompatibility(plane_only).code==mister::ErrorCode::unsupported_interface);
 display.interfaces.push_back({"fes.fabric.video.display-plane",1,0,true});
 assert(mister::native::CheckCoreCompatibility(display).ok());
 for(unsigned i=3;i<6;++i) {
  auto invalid=display;invalid.interfaces[i].required=false;
  assert(!mister::native::CheckCoreCompatibility(invalid).ok());
  invalid=display;invalid.interfaces[i].minor=1;
  assert(!mister::native::CheckCoreCompatibility(invalid).ok());
 }
}

void TestLinkedCartridgeRejectsResetHeldMediaContracts()
{
	mister::CoreDescriptor descriptor;
	descriptor.format = 3;
	descriptor.rom.role = "cartridge";
	descriptor.target = {"de10_nano", "5CSEBA6U23I7", "fes-gp-v1"};
	descriptor.abi = {"fes.application", 1, 0};
	descriptor.interfaces = {{"fes.video.fixed-720p60", 1, 0, true}};
	assert(mister::native::CheckCoreCompatibility(descriptor).ok());
	auto game = descriptor;
	game.abi = {"fes.simple-game", 1, 0};
	game.interfaces.push_back({"fes.gamepad", 1, 0, true});
	game.interfaces.push_back({"fes.firmware.blob", 1, 0, true});
	assert(mister::native::CheckCoreCompatibility(game).code == mister::ErrorCode::unsupported_interface);
	descriptor.interfaces.push_back({"fes.media.blob", 1, 0, true});
	assert(mister::native::CheckCoreCompatibility(descriptor).code == mister::ErrorCode::unsupported_interface);
	descriptor.rom.role = "firmware";
	assert(mister::native::CheckCoreCompatibility(descriptor).ok());
	descriptor.rom.role = "cartridge";
	descriptor.abi = {"fes.simple-computer", 1, 0};
	descriptor.interfaces.push_back({"fes.keyboard", 1, 0, true});
	assert(mister::native::CheckCoreCompatibility(descriptor).ok());
	descriptor.interfaces.push_back({"fes.media.blob-stream", 1, 0, true});
	assert(mister::native::CheckCoreCompatibility(descriptor).code == mister::ErrorCode::unsupported_interface);
	descriptor.rom.role = "firmware";
	assert(mister::native::CheckCoreCompatibility(descriptor).ok());
}

// Only an Atari ST shell declares a video socket. An application core with one,
// or any core with the retired native pixel socket, is refused.
void TestVideoSocketCompatibility() {
 mister::CoreDescriptor d;
 d.format=2;d.core.id="fes.other";d.target={"de10_nano","5CSEBA6U23I7","fes-gp-v1"};d.abi={"fes.application",1,0};
 d.interfaces={{"fes.video.fixed-720p60",1,0,true}};
 assert(mister::native::CheckCoreCompatibility(d).ok());
 for (const auto* marker : {"fes.fabric.video.raster-rgb888", "fes.fabric.video.native-pixels"}) {
  auto changed=d;changed.interfaces.push_back({marker,1,0,false});
  assert(mister::native::CheckCoreCompatibility(changed).code==mister::ErrorCode::unsupported_interface);
 }
 for (const auto* abi : {"fes.computer", "fes.simple-computer", "fes.simple-game"}) {
  auto changed=d;changed.abi={abi,1,0};changed.interfaces.push_back({"fes.fabric.video.native-pixels",1,0,false});
  assert(mister::native::CheckCoreCompatibility(changed).code==mister::ErrorCode::unsupported_interface);
 }
}

// A running application machine may carry
// the shared session plane. It needs HPS DDR and the display plane, and it is
// never also the idle MENU's display.
void TestApplicationSessionDisplayCompatibility()
{
 mister::CoreDescriptor d;
 d.format=4;d.roms={{"machine-bios","firmware",8192,0},{"machine-cart","cartridge",16384,8192}};d.core.id="fes.other";
 d.target={"de10_nano","5CSEBA6U23I7","fes-gp-v1"};d.abi={"fes.application",1,0};
 d.interfaces={{"fes.video.fixed-720p60",1,0,true},{"fes.memory.hps-ddr",1,0,true},
  {"fes.video.session-display",1,0,true},{"fes.fabric.video.display-plane",1,0,true}};
 assert(mister::native::CheckCoreCompatibility(d).ok());
 for(std::size_t i=1;i<4;++i) {
  auto changed=d;changed.interfaces.erase(changed.interfaces.begin()+i);
  assert(mister::native::CheckCoreCompatibility(changed).code==mister::ErrorCode::unsupported_interface);
  changed=d;changed.interfaces[i].required=false;
  assert(mister::native::CheckCoreCompatibility(changed).code==mister::ErrorCode::unsupported_interface);
  changed=d;changed.interfaces[i].minor=1;
  assert(mister::native::CheckCoreCompatibility(changed).code==mister::ErrorCode::unsupported_interface);
 }
 auto menu=d;menu.interfaces.push_back({"fes.video.menu-display",1,0,true});
 assert(mister::native::CheckCoreCompatibility(menu).code==mister::ErrorCode::unsupported_interface);
}

void TestApplicationCompatibilityComposesInterfaces()
{
	mister::native::CoreDescriptor descriptor;
	descriptor.target.platform = "de10_nano";
	descriptor.target.device = "5CSEBA6U23I7";
	descriptor.target.programming_profile = "fes-gp-v1";
	descriptor.abi = {"fes.application", 1, 0};
	descriptor.interfaces = {{"fes.video.fixed-720p60", 1, 0, true}};
	assert(mister::native::CheckCoreCompatibility(descriptor).ok());
	{
		auto menu = descriptor;
		menu.interfaces.push_back({"fes.memory.hps-ddr",1,0,true});
		menu.interfaces.push_back({"fes.video.menu-display",1,0,true});
		assert(mister::native::CheckCoreCompatibility(menu).ok());
		menu.interfaces.back().required=false;
		assert(!mister::native::CheckCoreCompatibility(menu).ok());
		menu.interfaces.back().required=true;
		auto blitter = menu;
		blitter.interfaces.push_back({"fes.video.menu-blitter",1,0,true});
		assert(mister::native::CheckCoreCompatibility(blitter).ok());
		// Firmware may declare any blitter minor up to the runtime's.
		blitter.interfaces.back().minor=1;
		assert(mister::native::CheckCoreCompatibility(blitter).ok());
		blitter.interfaces.back().minor=2;
		assert(!mister::native::CheckCoreCompatibility(blitter).ok());
		blitter.interfaces.back().minor=0;
		blitter.interfaces.back().required=false;
		assert(!mister::native::CheckCoreCompatibility(blitter).ok());
		blitter.interfaces.back().required=true;
		blitter.interfaces.erase(blitter.interfaces.begin()+2);
		assert(!mister::native::CheckCoreCompatibility(blitter).ok());
		auto menu_audio = menu;
		menu_audio.interfaces.push_back({"fes.video.menu-blitter",1,1,true});
		menu_audio.interfaces.push_back({"fes.audio.pcm-s16-stereo-48k",1,0,true});
		assert(mister::native::CheckCoreCompatibility(menu_audio).ok());
		menu_audio.interfaces.back().required=false;
		assert(!mister::native::CheckCoreCompatibility(menu_audio).ok());
		menu.interfaces.erase(menu.interfaces.begin()+1);
		assert(!mister::native::CheckCoreCompatibility(menu).ok());
	}
	{
		auto ports = descriptor;
		ports.interfaces.push_back({"fes.keypad.ports", 1, 0, true});
		assert(!mister::native::CheckCoreCompatibility(ports).ok());
		ports.interfaces.push_back({"fes.gamepad.ports", 1, 0, true});
		assert(mister::native::CheckCoreCompatibility(ports).ok());
		ports.interfaces.push_back({"fes.gamepad", 1, 0, true});
		assert(!mister::native::CheckCoreCompatibility(ports).ok());
	}
	descriptor.interfaces.push_back({"fes.gamepad", 1, 0, true});
	assert(mister::native::CheckCoreCompatibility(descriptor).ok());
	descriptor.interfaces.push_back({"fes.audio.pcm-s16-stereo-48k", 1, 0, true});
	assert(mister::native::CheckCoreCompatibility(descriptor).ok());
	descriptor.interfaces.back().required = false;
	assert(!mister::native::CheckCoreCompatibility(descriptor).ok());
	descriptor.interfaces.back().required = true;
	descriptor.interfaces.back().minor = 1;
	assert(!mister::native::CheckCoreCompatibility(descriptor).ok());
	descriptor.interfaces.back().required = false;
	assert(mister::native::CheckCoreCompatibility(descriptor).ok());
	descriptor.interfaces.pop_back();
	descriptor.interfaces.push_back({"fes.media.blob-stream", 1, 0, true});
	assert(!mister::native::CheckCoreCompatibility(descriptor).ok());
	descriptor.interfaces.push_back({"fes.media.blob", 1, 0, true});
	assert(mister::native::CheckCoreCompatibility(descriptor).ok());
	auto optional = descriptor;
	optional.interfaces.back().required = false;
	assert(!mister::native::CheckCoreCompatibility(optional).ok());
	auto firmware = descriptor;
	firmware.interfaces.push_back({"fes.firmware.blob", 1, 0, false});
	assert(mister::native::CheckCoreCompatibility(firmware).ok());
	firmware.interfaces.back().required = true;
	assert(!mister::native::CheckCoreCompatibility(firmware).ok());
	firmware.interfaces.back().minor = 1;
	assert(!mister::native::CheckCoreCompatibility(firmware).ok());
	firmware.interfaces.back().required = false;
	assert(mister::native::CheckCoreCompatibility(firmware).ok());
	// HPS DDR is operational: required when declared, like every other operational interface.
	auto memory = descriptor;
	memory.interfaces.push_back({"fes.memory.hps-ddr", 1, 0, true});
	assert(mister::native::CheckCoreCompatibility(memory).ok());
	memory.interfaces.back().required = false;
	assert(mister::native::CheckCoreCompatibility(memory).code ==
		mister::ErrorCode::unsupported_interface);
	memory.interfaces.back().minor = 1;
	assert(mister::native::CheckCoreCompatibility(memory).ok());
	memory.interfaces.back().required = true;
	assert(mister::native::CheckCoreCompatibility(memory).code ==
		mister::ErrorCode::unsupported_interface);
	for (const char* abi : {"fes.simple-game", "fes.computer"}) {
		auto other = memory;
		other.abi = {abi, 1, 0};
		other.interfaces = {{"fes.video.fixed-720p60", 1, 0, true},
			{"fes.memory.hps-ddr", 1, 0, true}};
		if (other.abi.id == "fes.simple-game") {
			other.interfaces.push_back({"fes.gamepad", 1, 0, true});
			assert(mister::native::CheckCoreCompatibility(other).code ==
				mister::ErrorCode::unsupported_interface);
		} else {
			assert(mister::native::CheckCoreCompatibility(other).ok());
		}
	}
	descriptor.interfaces.push_back({"vendor.extension", 9, 9, false});
	assert(mister::native::CheckCoreCompatibility(descriptor).ok());
	descriptor.interfaces.back().required = true;
	assert(!mister::native::CheckCoreCompatibility(descriptor).ok());
	descriptor.interfaces.pop_back();
	descriptor.interfaces.push_back({"fes.keyboard", 1, 0, true});
	assert(!mister::native::CheckCoreCompatibility(descriptor).ok());
	descriptor.interfaces.pop_back();
	descriptor.interfaces.erase(descriptor.interfaces.begin());
	assert(!mister::native::CheckCoreCompatibility(descriptor).ok());
}

void TestDirectoryAdmissionAndRetainedPayload()
{
	TempDirectory rooted = PackageFromFixture("valid-basic");
	mister::native::OpenedCorePackage rooted_opened;
	assert(mister::native::OpenCorePackage({"/tmp"}, rooted.path, "",
		&rooted_opened).ok());
	assert(mister::native::OpenCorePackage({"/usr/share/mister-runtime/core-packages"},
		rooted.path, "", &rooted_opened).code ==
		mister::ErrorCode::invalid_package);
	assert(mister::native::OpenCorePackage({rooted.path}, rooted.path,
		"", &rooted_opened).code == mister::ErrorCode::invalid_package);
	assert(mister::native::OpenCorePackage({"/tmp"},
		"/tmp/../tmp/" + rooted.path.substr(5), "", &rooted_opened).code ==
		mister::ErrorCode::invalid_package);
	assert(mister::native::OpenCorePackage({"/tmp"}, rooted.path + "/",
		"", &rooted_opened).code == mister::ErrorCode::invalid_package);
	TempDirectory symlink_root;
	assert(symlink(rooted.path.c_str(),
		(symlink_root.path + "/linked").c_str()) == 0);
	symlink_root.entries.push_back("linked");
	assert(mister::native::OpenCorePackage({symlink_root.path},
		symlink_root.path + "/linked", "", &rooted_opened).code ==
		mister::ErrorCode::invalid_package);

	TempDirectory extra = PackageFromFixture("valid-basic");
	extra.Add("unexpected", "x");
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(extra.path, "", &opened).code ==
		mister::ErrorCode::invalid_request);

	TempDirectory symlink_package;
	assert(symlink((std::string(kFixtures) + "/manifests/valid-basic.toml").c_str(),
		(symlink_package.path + "/manifest.toml").c_str()) == 0);
	symlink_package.entries.push_back("manifest.toml");
	symlink_package.Add("core.rbf", "fes-fixture\n");
	assert(mister::native::OpenCorePackage(symlink_package.path, "", &opened).code ==
		mister::ErrorCode::invalid_request);

	TempDirectory fifo_package;
	fifo_package.Add("manifest.toml", ReadFile(std::string(kFixtures) +
		"/manifests/valid-basic.toml"));
	assert(mkfifo((fifo_package.path + "/core.rbf").c_str(), 0600) == 0);
	fifo_package.entries.push_back("core.rbf");
	assert(mister::native::OpenCorePackage(fifo_package.path, "", &opened).code ==
		mister::ErrorCode::invalid_request);

	TempDirectory retained = PackageFromFixture("valid-basic");
	assert(mister::native::OpenCorePackage(retained.path, "", &opened).ok());
	const int retained_fd = opened.payload.fd();
	assert(rename((retained.path + "/core.rbf").c_str(),
		(retained.path + "/original.rbf").c_str()) == 0);
	retained.entries[1] = "original.rbf";
	retained.Add("core.rbf", "replacement\n");
	char bytes[12] = {};
	assert(pread(retained_fd, bytes, sizeof(bytes), 0) == 12);
	assert(std::string(bytes, sizeof(bytes)) == "fes-fixture\n");
}

void TestExpectedIdentityAndParserExceptions()
{
	TempDirectory package = PackageFromFixture("valid-basic");
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(package.path,
		std::string(64, '0'), &opened).code == mister::ErrorCode::invalid_request);
	assert(opened.payload.fd() == -1);

	std::string manifest = ReadFile(package.path + "/manifest.toml");
	const std::string marker = "name = \"FES Pong\"";
	const std::size_t position = manifest.find(marker);
	assert(position != std::string::npos);
	std::string nested = "name = ";
	for (int depth = 0; depth < 70; ++depth) nested += "[";
	nested += "\"FES Pong\"";
	for (int depth = 0; depth < 70; ++depth) nested += "]";
	manifest.replace(position, marker.size(), nested);
	assert(unlink((package.path + "/manifest.toml").c_str()) == 0);
	package.entries.erase(package.entries.begin());
	package.Add("manifest.toml", manifest);
	const mister::Error error = mister::native::OpenCorePackage(package.path, "", &opened);
	assert(error.code == mister::ErrorCode::invalid_request);
	assert(error.message.find("parse") != std::string::npos);
}

void TestRepositoryMatchesSharedRfc3986Contract()
{
	const std::string original = "https://example.invalid/fes-pong";
	struct Case { const char* repository; bool valid; };
	const std::vector<Case> cases = {
		{"https://example.invalid/repo@rev", true},
		{"https://example.invalid/a?x=@ok#f/@", true},
		{"https://[::1]/repo", true},
		{"https://[v1.alpha]/repo", true},
		{"https://:80/path", true},
		{"https://example.invalid:/path", true},
		{"https://", false},
		{"https:///path", false},
		{"https://?q", false},
		{"https://#fragment", false},
		{"https://example.invalid/path[bad]", false},
		{"https://example.invalid/a#b#c", false},
		{"https://example.invalid:port/path", false},
		{"https://example.invalid/%zz", false},
		{"https://[", false},
		{"https://user@example.invalid/repo", false},
	};
	for (const Case& item : cases) {
		TempDirectory package = PackageFromFixture("valid-basic");
		std::string manifest = ReadFile(package.path + "/manifest.toml");
		const std::size_t position = manifest.find(original);
		assert(position != std::string::npos);
		manifest.replace(position, original.size(), item.repository);
		assert(unlink((package.path + "/manifest.toml").c_str()) == 0);
		package.entries.erase(package.entries.begin());
		package.Add("manifest.toml", manifest);
		mister::native::OpenedCorePackage opened;
		const mister::Error error = mister::native::OpenCorePackage(package.path, "", &opened);
		if (error.ok() != item.valid)
			fprintf(stderr, "repository parity mismatch for %s: %s\n",
				item.repository, error.message.c_str());
		assert(error.ok() == item.valid);
	}
}

void TestCoreSystemPresenceIsValidatedAndFesGpRequiresOmission()
{
	const std::string marker = "version = \"0.1.0\"";
	{
		TempDirectory package = PackageFromFixture("valid-basic");
		std::string manifest = ReadFile(package.path + "/manifest.toml");
		const std::size_t position = manifest.find(marker);
		assert(position != std::string::npos);
		manifest.insert(position + marker.size(), "\nsystem = \"\"");
		assert(unlink((package.path + "/manifest.toml").c_str()) == 0);
		package.entries.erase(package.entries.begin());
		package.Add("manifest.toml", manifest);
		mister::native::OpenedCorePackage opened;
		assert(mister::native::OpenCorePackage(package.path, "", &opened).code ==
			mister::ErrorCode::invalid_request);
	}
	{
		TempDirectory package = PackageFromFixture("valid-basic");
		std::string manifest = ReadFile(package.path + "/manifest.toml");
		const std::size_t position = manifest.find(marker);
		assert(position != std::string::npos);
		manifest.insert(position + marker.size(), "\nsystem = \"pong\"");
		assert(unlink((package.path + "/manifest.toml").c_str()) == 0);
		package.entries.erase(package.entries.begin());
		package.Add("manifest.toml", manifest);
		mister::native::OpenedCorePackage opened;
		assert(mister::native::OpenCorePackage(package.path, "", &opened).ok());
		assert(opened.descriptor.core.system == "pong");
		assert(mister::native::CheckCoreCompatibility(opened.descriptor).code ==
			mister::ErrorCode::unsupported_abi);
	}
}

mister::Error OpenWithSource(const std::string& source, mister::native::OpenedCorePackage* opened,
	bool at_root = false)
{
	TempDirectory package = PackageFromFixture("valid-basic");
	std::string manifest = ReadFile(package.path + "/manifest.toml");
	// A root key must precede the first table; a [source] table can follow the last.
	if (at_root) manifest.insert(manifest.find('\n') + 1, source);
	else manifest += source;
	assert(unlink((package.path + "/manifest.toml").c_str()) == 0);
	package.entries.erase(package.entries.begin());
	package.Add("manifest.toml", manifest);
	return mister::native::OpenCorePackage(package.path, "", opened);
}

// [source] (corepackage.Source, ADR 0011) is optional and validated as the host does.
void TestOptionalSourceProvenance()
{
	const std::string revision(40, '3'), upstream(40, '4');
	const std::string valid = "\n[source]\nlicense = \"GPL-2.0-or-later\"\n"
		"repository = \"https://example.invalid/port\"\nrevision = \"" + revision + "\"\n"
		"upstream_repository = \"https://example.invalid/upstream\"\nupstream_revision = \"" + upstream + "\"\n"
		"notice = \"Source: port\\nCopyright\\tauthors\"\n";
	mister::native::OpenedCorePackage opened;
	assert(OpenWithSource(valid, &opened).ok());
	assert(opened.descriptor.has_source);
	assert(opened.descriptor.source.license == "GPL-2.0-or-later");
	assert(opened.descriptor.source.repository == "https://example.invalid/port");
	assert(opened.descriptor.source.revision == revision);
	assert(opened.descriptor.source.upstream_repository == "https://example.invalid/upstream");
	assert(opened.descriptor.source.upstream_revision == upstream);
	assert(opened.descriptor.source.notice == "Source: port\nCopyright\tauthors");
	{
		mister::native::OpenedCorePackage without;
		assert(OpenWithSource("", &without).ok() && !without.descriptor.has_source);
	}
	const std::string bad[] = {
		"\n[source]\nlicense = \"MIT\"\nrepository = \"https://example.invalid/port\"\nrevision = \"" + revision + "\"\n"
			"upstream_repository = \"https://example.invalid/upstream\"\nnotice = \"n\"\n",
		"\n[source]\nlicense = \"MIT\"\nrepository = \"https://example.invalid/port\"\nrevision = \"abc\"\nnotice = \"n\"\n",
		"\n[source]\nlicense = \"MIT\"\nrepository = \"https://example.invalid/port\"\nrevision = \"" + revision + "\"\nnotice = \"a\\u0007b\"\n",
		"\n[source]\nlicense = \"MIT\"\nrepository = \"https://example.invalid/port\"\nrevision = \"" + revision + "\"\nnotice = \"\"\n",
		"\n[source]\nlicense = \"MIT\"\nrepository = \"https://example.invalid/port\"\nrevision = \"" + revision + "\"\nnotice = \"n\"\nextra = 1\n",
	};
	for (const std::string& source : bad) {
		mister::native::OpenedCorePackage rejected;
		assert(!OpenWithSource(source, &rejected).ok());
	}
	// The notice limit counts JSON escapes (corepackage.MaxSourceNotice), so the
	// descriptor echo of any admitted notice fits one protocol response.
	const auto with_notice = [&](std::size_t backslashes) {
		return "\n[source]\nlicense = \"MIT\"\nrepository = \"https://example.invalid/port\"\nrevision = \"" +
			revision + "\"\nnotice = '" + std::string(backslashes, '\\') + "'\n";
	};
	{
		mister::native::OpenedCorePackage limit, over;
		assert(OpenWithSource(with_notice(8u * 1024u), &limit).ok());
		assert(limit.descriptor.source.notice == std::string(8u * 1024u, '\\'));
		assert(!OpenWithSource(with_notice(8u * 1024u + 1u), &over).ok());
	}
	for (const char* scalar : {"source = 1\n", "source = \"x\"\n", "source = [1]\n"}) {
		mister::native::OpenedCorePackage rejected;
		assert(OpenWithSource(scalar, &rejected, true).code == mister::ErrorCode::invalid_request);
	}
}

void TestFormat6DeclarativeSlots()
{
	auto open_format = [](int format, const std::string& extra, mister::native::OpenedCorePackage* opened,
		std::string* manifest_out = nullptr, std::string* payload_out = nullptr) -> mister::Error {
		TempDirectory package = PackageFromFixture("valid-basic");
		std::string manifest = ReadFile(package.path + "/manifest.toml");
		const std::size_t pos = manifest.find("format = 2");
		assert(pos != std::string::npos);
		manifest.replace(pos, 10, "format = " + std::to_string(format));
		manifest += extra;
		assert(unlink((package.path + "/manifest.toml").c_str()) == 0);
		package.entries.erase(package.entries.begin());
		package.Add("manifest.toml", manifest);
		if (manifest_out) *manifest_out = manifest;
		if (payload_out) *payload_out = ReadFile(package.path + "/core.rbf");
		return mister::native::OpenCorePackage(package.path, "", opened);
	};

	const std::string valid_extra =
		"\n[[media.slots]]\n"
		"id = \"cart\"\nkind = \"cartridge\"\ntransport = \"rom-load\"\ntarget_index = 0\n"
		"required = true\nhot_swap = false\nwritable = false\n"
		"extensions = [\".neo\", \".zip\"]\nmin_bytes = 1024\nmax_bytes = 134217728\n"
		"format = \"neo\"\nicon = \"neogeo-cart\"\n"
		"\n[[media.slots]]\n"
		"id = \"disk0\"\nkind = \"disk\"\ntransport = \"removable\"\ntarget_index = 1\n"
		"required = false\nhot_swap = true\nwritable = true\n"
		"extensions = [\".dsk\"]\nmin_bytes = 1024\nmax_bytes = 2097152\n"
		"\n[[firmware.slots]]\n"
		"id = \"neogeo_bios\"\nrequired = true\ndelivery = \"mister-neogeo-pack\"\n"
		"when_extensions = [\".neo\", \".zip\"]\nregion_keyed = true\n"
		"\n[[firmware.slots.files]]\n"
		"role = \"system\"\ntarget_index = 0\ncandidates = [\"sp-s2.sp1\", \"neo-epo.sp1\"]\nsizes = [131072]\n"
		"\n[[firmware.slots.files]]\n"
		"role = \"lo\"\ntarget_index = 1\ncandidates = [\"000-lo.lo\"]\nsizes = [65536, 131072]\n";

	mister::native::OpenedCorePackage opened;
	std::string manifest, payload;
	assert(open_format(6, valid_extra, &opened, &manifest, &payload).ok());
	assert(opened.descriptor.format == 6);
	assert(opened.descriptor.has_media && opened.descriptor.media.slots.size() == 2);
	assert(opened.descriptor.media.slots[0].id == "cart");
	assert(opened.descriptor.media.slots[0].kind == "cartridge");
	assert(opened.descriptor.media.slots[0].icon == "neogeo-cart");
	assert(opened.descriptor.has_firmware && opened.descriptor.firmware.slots.size() == 1);
	assert(opened.descriptor.firmware.slots[0].region_keyed);
	assert(opened.descriptor.firmware.slots[0].files.size() == 2);
	assert(opened.descriptor.firmware.slots[0].files[1].sizes.size() == 2);

	// Verify exact FES-CORE-PACKAGE-6\n domain identity hash.
	mister::native::Sha256 hash;
	const std::string domain = "FES-CORE-PACKAGE-6\n";
	hash.Update(domain.data(), domain.size());
	auto add_u64 = [&](std::uint64_t n) {
		unsigned char le[8] = {};
		for (int i = 0; i < 8; ++i) le[i] = static_cast<unsigned char>((n >> (8 * i)) & 0xff);
		hash.Update(le, 8);
	};
	add_u64(manifest.size());
	hash.Update(manifest.data(), manifest.size());
	add_u64(payload.size());
	hash.Update(payload.data(), payload.size());
	assert(opened.package_id == mister::native::Sha256Hex(hash.Final()));

	mister::native::OpenedCorePackage chip;
	const std::string chip_slot = "\n[[firmware.slots]]\nid = \"snes_dsp1\"\nrequired = false\ndelivery = \"mister-snes-chip\"\n"
		"\n[[firmware.slots.files]]\nrole = \"dsp1\"\ntarget_index = 128\ncandidates = [\"dsp1.rom\"]\nsizes = [8192, 10240]\n";
	assert(open_format(6, chip_slot, &chip).ok() && chip.descriptor.firmware.slots[0].delivery == "mister-snes-chip");

	mister::native::OpenedCorePackage chip_opt;
	const std::string chip_opt_slot = "\n[[firmware.slots]]\nid = \"snes_dsp1b\"\nrequired = false\ndelivery = \"mister-snes-chip-optional\"\n"
		"\n[[firmware.slots.files]]\nrole = \"dsp1b\"\ntarget_index = 128\ncandidates = [\"dsp1b.rom\"]\nsizes = [8192, 10240]\n";
	assert(open_format(6, chip_opt_slot, &chip_opt).ok() && chip_opt.descriptor.firmware.slots[0].delivery == "mister-snes-chip-optional");

	// Format 6 without media/firmware is also allowed.
	mister::native::OpenedCorePackage bare;
	assert(open_format(6, "", &bare).ok() && !bare.descriptor.has_media && !bare.descriptor.has_firmware);

	// Format 2 must reject media/firmware.
	mister::native::OpenedCorePackage rejected;
	assert(!open_format(2, valid_extra, &rejected).ok());

	// Invalid declarations must fail closed.
	const std::string bad[] = {
		"\n[[media.slots]]\nid = \"a\"\nkind = \"bad\"\ntransport = \"rom-load\"\ntarget_index = 0\nrequired = true\nhot_swap = false\nwritable = false\nmin_bytes = 1\nmax_bytes = 2\n",
		"\n[[media.slots]]\nid = \"a\"\nkind = \"disk\"\ntransport = \"usb\"\ntarget_index = 0\nrequired = true\nhot_swap = false\nwritable = false\nmin_bytes = 1\nmax_bytes = 2\n",
		"\n[[media.slots]]\nid = \"a\"\nkind = \"disk\"\ntransport = \"removable\"\ntarget_index = 0\nrequired = true\nhot_swap = false\nwritable = false\nextensions = [\"dsk\"]\nmin_bytes = 1\nmax_bytes = 2\n",
		"\n[[firmware.slots]]\nid = \"fw\"\nrequired = true\ndelivery = \"mister-ioctl\"\n[[firmware.slots.files]]\nrole = \"r1\"\ntarget_index = 0\nsizes = [1024]\n[[firmware.slots.files]]\nrole = \"r2\"\ntarget_index = 1\nsizes = [1024]\n",
		"\n[[firmware.slots]]\nid = \"fw\"\nrequired = true\ndelivery = \"mister-ioctl\"\n[[firmware.slots.files]]\nrole = \"r1\"\ntarget_index = 0\ncandidates = [\"../evil\"]\nsizes = [1024]\n",
	};
	for (const std::string& extra : bad) {
		mister::native::OpenedCorePackage bad_pkg;
		assert(!open_format(6, extra, &bad_pkg).ok());
	}

	// Format-6 [cpu] slot declarations (ADR 0020) require de25_nano target.
	auto open_de25_format = [&](int format, const std::string& extra, mister::native::OpenedCorePackage* opened) {
		TempDirectory package = PackageFromFixture("valid-basic");
		std::string manifest = ReadFile(package.path + "/manifest.toml");
		const auto pos = manifest.find("format = 2");
		assert(pos != std::string::npos);
		manifest.replace(pos, 10, "format = " + std::to_string(format));
		const auto plat = manifest.find("platform = \"de10_nano\"");
		assert(plat != std::string::npos);
		manifest.replace(plat, 22, "platform = \"de25_nano\"");
		const auto dev = manifest.find("device = \"5CSEBA6U23I7\"");
		assert(dev != std::string::npos);
		manifest.replace(dev, 23, "device = \"A5EB013BB23BE4SCS\"");
		manifest += extra;
		assert(unlink((package.path + "/manifest.toml").c_str()) == 0);
		package.entries.erase(package.entries.begin());
		package.Add("manifest.toml", manifest);
		return mister::native::OpenCorePackage(package.path, "", opened);
	};

	const std::string valid_cpu =
		"\n[cpu]\nabi = \"fes.appcore.v1\"\n"
		"\n[cpu.slots.perf0]\nmode = \"off\"\n"
		"\n[cpu.slots.eff0]\nmode = \"pipeline\"\n"
		"routines = [\"fes.routine.usb_input\", \"fes.routine.ata_paged\", \"fes.routine.audio_fifo\"]\n"
		"max_step_us = 250\n";
	mister::native::OpenedCorePackage cpu_pkg;
	assert(open_de25_format(6, valid_cpu, &cpu_pkg).ok());
	assert(cpu_pkg.descriptor.has_cpu && cpu_pkg.descriptor.cpu.abi == "fes.appcore.v1");
	assert(cpu_pkg.descriptor.cpu.has_slots && cpu_pkg.descriptor.cpu.slots.has_perf0 && cpu_pkg.descriptor.cpu.slots.has_eff0);
	const auto resolved = mister::ResolveCoreCpuTopology(cpu_pkg.descriptor);
	std::string slot_name;
	assert(resolved.FindRoutineSlot("fes.routine.hdmi_scanout", &slot_name) && slot_name == "perf1");
	assert(!resolved.HasRoutine("fes.routine.hdmi_helper"));
	assert(resolved.FindRoutineSlot("fes.routine.ata_paged", &slot_name) && slot_name == "eff0");
	assert(resolved.eff0.max_step_us == 250);

	// Format 2 and DE10 must reject [cpu].
	mister::native::OpenedCorePackage cpu_bad;
	assert(!open_de25_format(2, valid_cpu, &cpu_bad).ok());
	assert(!open_format(6, "\n[cpu]\nabi = \"fes.appcore.v1\"\n", &cpu_bad).ok());

	const std::string bad_cpus[] = {
		"\n[cpu]\nabi = \"fes.appcore.v2\"\n",
		"\n[cpu]\nabi = \"fes.appcore.v1\"\n[cpu.slots]\n",
		"\n[cpu]\nabi = \"fes.appcore.v1\"\n[cpu.slots.perf0]\nmode = \"exclusive\"\nroutine = \"fes.routine.hdmi_scanout\"\n",
		"\n[cpu]\nabi = \"fes.appcore.v1\"\n[cpu.slots.eff0]\nmode = \"pipeline\"\nroutines = [\"fes.routine.hdmi_helper\"]\n",
		"\n[cpu]\nabi = \"fes.appcore.v1\"\n[cpu.slots.perf1]\nmode = \"off\"\n[cpu.slots.perf0]\nmode = \"exclusive\"\nroutine = \"fes.routine.hdmi_helper\"\n",
		"\n[cpu]\nabi = \"fes.appcore.v1\"\n[cpu.slots.eff0]\nmode = \"pipeline\"\nroutines = [\"fes.routine.usb_input\"]\nmax_step_us = 9\n",
		"\n[cpu]\nabi = \"fes.appcore.v1\"\n[cpu.slots.eff0]\nmode = \"pipeline\"\nroutines = [\"fes.routine.usb_input\"]\nmax_step_us = 2001\n",
		"\n[cpu]\nabi = \"fes.appcore.v1\"\n[cpu.slots.perf0]\nmode = \"off\"\nroutine = \"fes.routine.audio_fifo\"\n",
	};
	for (const std::string& extra : bad_cpus) {
		mister::native::OpenedCorePackage bad_pkg;
		assert(!open_de25_format(6, extra, &bad_pkg).ok());
	}

	// 3-member Format-6 package with appcore.elf and [cpu.fpga_coupling].
	auto build_test_elf = [](const std::string& name, bool has_run, bool has_irq, bool make_wx) {
		auto put16 = [](std::string& b, std::size_t off, std::uint16_t v) {
			b[off] = static_cast<char>(v & 0xff);
			b[off + 1] = static_cast<char>((v >> 8) & 0xff);
		};
		auto put32 = [](std::string& b, std::size_t off, std::uint32_t v) {
			for (int i = 0; i < 4; ++i) b[off + i] = static_cast<char>((v >> (i * 8)) & 0xff);
		};
		auto put64 = [](std::string& b, std::size_t off, std::uint64_t v) {
			for (int i = 0; i < 8; ++i) b[off + i] = static_cast<char>((v >> (i * 8)) & 0xff);
		};
		auto push_u32 = [](std::string& b, std::uint32_t v) {
			for (int i = 0; i < 4; ++i) b.push_back(static_cast<char>((v >> (i * 8)) & 0xff));
		};
		auto push_u64 = [](std::string& b, std::uint64_t v) {
			for (int i = 0; i < 8; ++i) b.push_back(static_cast<char>((v >> (i * 8)) & 0xff));
		};
		const std::uint64_t text_va = 0x0, ro_va = 0x1000, rw_va = 0x2000;
		std::string text;
		push_u32(text, 0xd503201fu); // NOP at offset 0
		const std::uint64_t run_a = has_run ? text.size() : 0;
		if (has_run) push_u32(text, 0xd65f03c0u);
		const std::uint64_t irq_a = has_irq ? text.size() : 0;
		if (has_irq) push_u32(text, 0xd65f03c0u);
		const std::string ro = name + std::string(1, '\0');
		std::string rw(48 + 16, '\0');
		put32(rw, 0, 1);
		std::string rela;
		auto add_rela = [&](std::uint64_t off, std::uint64_t addend) {
			push_u64(rela, off);
			push_u64(rela, 1027u);
			push_u64(rela, addend);
		};
		if (run_a) add_rela(rw_va + 16, run_a);
		if (irq_a) add_rela(rw_va + 40, irq_a);
		add_rela(rw_va + 48, ro_va);
		add_rela(rw_va + 56, rw_va);
		const std::string shstr = std::string("\0.text\0.rodata\0.data\0.rela.dyn\0.fes_appcore_exports\0.shstrtab\0", 62);
		std::string out(0x4000, '\0');
		out.replace(0x1000, text.size(), text);
		out.replace(0x2000, ro.size(), ro);
		out.replace(0x3000, rw.size(), rw);
		const std::uint64_t off_rela = out.size();
		out += rela;
		const std::uint64_t off_shstr = out.size();
		out += shstr;
		while (out.size() % 8 != 0) out.push_back('\0');
		const std::uint64_t shoff = out.size();
		auto push_sh = [&](std::uint32_t nm, std::uint32_t ty, std::uint64_t fl, std::uint64_t ad,
			std::uint64_t of, std::uint64_t sz, std::uint64_t al, std::uint64_t en) {
			push_u32(out, nm); push_u32(out, ty); push_u64(out, fl); push_u64(out, ad);
			push_u64(out, of); push_u64(out, sz); push_u32(out, 0); push_u32(out, 0);
			push_u64(out, al); push_u64(out, en);
		};
		push_sh(0, 0, 0, 0, 0, 0, 0, 0);
		push_sh(1, 1, 6, text_va, 0x1000, text.size(), 4, 0);
		push_sh(7, 1, 2, ro_va, 0x2000, ro.size(), 1, 0);
		push_sh(15, 1, 3, rw_va, 0x3000, rw.size(), 8, 0);
		push_sh(21, 4, 0, 0, off_rela, rela.size(), 8, 24);
		push_sh(31, 1, 3, rw_va + 48, 0x3000 + 48, 16, 8, 16);
		push_sh(52, 3, 0, 0, off_shstr, shstr.size(), 1, 0);
		out[0] = 0x7f; out[1] = 'E'; out[2] = 'L'; out[3] = 'F';
		out[4] = 2; out[5] = 1; out[6] = 1;
		put16(out, 16, 3); put16(out, 18, 183); put32(out, 20, 1);
		put64(out, 32, 64); put64(out, 40, shoff);
		put16(out, 52, 64); put16(out, 54, 56); put16(out, 56, 3);
		put16(out, 58, 64); put16(out, 60, 7); put16(out, 62, 6);
		auto put_ph = [&](std::size_t off, std::uint32_t fl, std::uint64_t fo, std::uint64_t va, std::uint64_t sz) {
			put32(out, off, 1); put32(out, off + 4, fl); put64(out, off + 8, fo);
			put64(out, off + 16, va); put64(out, off + 24, va);
			put64(out, off + 32, sz); put64(out, off + 40, sz); put64(out, off + 48, 0x1000);
		};
		put_ph(64, make_wx ? 7u : 5u, 0x1000, text_va, text.size());
		put_ph(120, 4u, 0x2000, ro_va, ro.size());
		put_ph(176, 6u, 0x3000, rw_va, rw.size());
		return out;
	};
	const std::string elf_ok = build_test_elf("coproc", true, true, false);
	const std::string elf_sum = Digest(elf_ok, {elf_ok.size()});
	auto open_appcore = [&](const std::string& elf_bytes, const std::string& cpu_toml,
		const std::string& iface_toml, mister::native::OpenedCorePackage* opened) {
		TempDirectory package = PackageFromFixture("valid-basic");
		const std::string payload = ReadFile(package.path + "/core.rbf");
		assert(unlink((package.path + "/manifest.toml").c_str()) == 0);
		package.entries.erase(package.entries.begin());
		const bool inline_ifaces = iface_toml.find("[[") == std::string::npos;
		const std::string manifest =
			"format = 6\n" +
			(inline_ifaces ? iface_toml : std::string()) +
			"[core]\nid = \"fes.test\"\nname = \"Test\"\ndescription = \"Test\"\nversion = \"1.0.0\"\n"
			"[target]\nplatform = \"de25_nano\"\ndevice = \"A5EB013BB23BE4SCS\"\nprogramming_profile = \"de25-linux-computer-v1\"\n"
			"[payload]\nfile = \"core.rbf\"\nsize = " + std::to_string(payload.size()) + "\nsha256 = \"" + Digest(payload, {payload.size()}) + "\"\n"
			"[abi]\nid = \"fes.core\"\nmajor = 2\nminor = 0\n" +
			(inline_ifaces ? std::string() : iface_toml) +
			"[build]\nid = \"" + std::string(32, 'a') + "\"\nrepository = \"https://github.com/fes-system/fes\"\nrevision = \"" + std::string(40, 'b') + "\"\nrecipe_sha256 = \"" + std::string(64, 'c') + "\"\ntoolchain = \"quartus-pro-26.3\"\n" +
			cpu_toml;
		package.Add("manifest.toml", manifest);
		if (!elf_bytes.empty()) package.Add("appcore.elf", elf_bytes);
		return mister::native::OpenCorePackage(package.path, "", opened);
	};
	const std::string appcore_toml =
		"\n[cpu]\nabi = \"fes.appcore.v1\"\n"
		"\n[cpu.slots.perf0]\nmode = \"exclusive\"\nroutine = \"custom:coproc\"\n"
		"\n[cpu.binary]\nfile = \"appcore.elf\"\nsize = " + std::to_string(elf_ok.size()) +
		"\nsha256 = \"" + elf_sum + "\"\nscratch_bytes = 65536\nshared_bytes = 65536\njit_bytes = 65536\njit_exec_slots = [\"perf0\"]\n"
		"\n[cpu.fpga_coupling]\nmmio_aperture = \"core-64k\"\nburst_window = true\ncoherent_bytes = 262144\n"
		"\n[cpu.fpga_coupling.hps_window_slice]\noffset = 33554432\nbytes = 65536\n"
		"\n[[cpu.fpga_coupling.fpga_irqs]]\nline = 5\ntarget = \"perf0\"\ntrigger = \"edge\"\nmode = \"vector\"\n";
	const std::string win_iface =
		"[[interfaces]]\nid = \"fes.fabric.de25-hps-window\"\nmajor = 1\nminor = 0\nrequired = true\n"
		"[[interfaces]]\nid = \"fes.fabric.de25-coherent-arena\"\nmajor = 1\nminor = 0\nrequired = true\n";
	mister::native::OpenedCorePackage ac_pkg;
	assert(open_appcore(elf_ok, appcore_toml, win_iface, &ac_pkg).ok());
	assert(ac_pkg.descriptor.cpu.has_binary && ac_pkg.descriptor.cpu.has_fpga_coupling);
	assert(ac_pkg.descriptor.cpu.fpga_coupling.fpga_irqs.size() == 1);
	// Negative: missing hps-window interface, missing coherent-arena interface, W^X ELF, missing on_irq().
	assert(!open_appcore(elf_ok, appcore_toml, "interfaces = []\n", &ac_pkg).ok());
	assert(!open_appcore(elf_ok, appcore_toml,
		"[[interfaces]]\nid = \"fes.fabric.de25-hps-window\"\nmajor = 1\nminor = 0\nrequired = true\n",
		&ac_pkg).ok());
	const std::string elf_wx = build_test_elf("coproc", true, true, true);
	mister::native::ParsedAppCoreELF wx_parsed;
	assert(!mister::native::ValidateAppCoreELF(reinterpret_cast<const std::uint8_t*>(elf_wx.data()), elf_wx.size(), &wx_parsed).ok());
	const std::string elf_noirq = build_test_elf("coproc", true, false, false);
	const std::string appcore_noirq =
		"\n[cpu]\nabi = \"fes.appcore.v1\"\n"
		"\n[cpu.slots.perf0]\nmode = \"exclusive\"\nroutine = \"custom:coproc\"\n"
		"\n[cpu.binary]\nfile = \"appcore.elf\"\nsize = " + std::to_string(elf_noirq.size()) +
		"\nsha256 = \"" + Digest(elf_noirq, {elf_noirq.size()}) + "\"\nscratch_bytes = 4096\nshared_bytes = 4096\n"
		"\n[[cpu.fpga_coupling.fpga_irqs]]\nline = 5\ntarget = \"perf0\"\ntrigger = \"edge\"\nmode = \"vector\"\n";
	assert(!open_appcore(elf_noirq, appcore_noirq, "interfaces = []\n", &ac_pkg).ok());
	// Negative Phase 3 cross-checks: jit_exec_slots on builtin slot, presenter with hdmi_scanout.
	const std::string appcore_bad_jit_slot =
		"\n[cpu]\nabi = \"fes.appcore.v1\"\n"
		"\n[cpu.slots.perf0]\nmode = \"exclusive\"\nroutine = \"custom:coproc\"\n"
		"\n[cpu.binary]\nfile = \"appcore.elf\"\nsize = " + std::to_string(elf_ok.size()) +
		"\nsha256 = \"" + elf_sum + "\"\nscratch_bytes = 4096\nshared_bytes = 4096\njit_bytes = 4096\njit_exec_slots = [\"eff0\"]\n";
	assert(!open_appcore(elf_ok, appcore_bad_jit_slot, "interfaces = []\n", &ac_pkg).ok());
	const std::string appcore_bad_presenter =
		"\n[cpu]\nabi = \"fes.appcore.v1\"\n"
		"\n[cpu.slots.perf1]\nmode = \"exclusive\"\nroutine = \"custom:coproc\"\nscanout_role = \"presenter\"\n"
		"\n[cpu.slots.perf0]\nmode = \"exclusive\"\nroutine = \"fes.routine.hdmi_scanout\"\n"
		"\n[cpu.binary]\nfile = \"appcore.elf\"\nsize = " + std::to_string(elf_ok.size()) +
		"\nsha256 = \"" + elf_sum + "\"\nscratch_bytes = 4096\nshared_bytes = 4096\n";
	assert(!open_appcore(elf_ok, appcore_bad_presenter, "interfaces = []\n", &ac_pkg).ok());
	const std::string appcore_ok_presenter =
		"\n[cpu]\nabi = \"fes.appcore.v1\"\n"
		"\n[cpu.slots.perf1]\nmode = \"exclusive\"\nroutine = \"custom:coproc\"\nscanout_role = \"presenter\"\n"
		"\n[cpu.slots.perf0]\nmode = \"off\"\n"
		"\n[cpu.binary]\nfile = \"appcore.elf\"\nsize = " + std::to_string(elf_ok.size()) +
		"\nsha256 = \"" + elf_sum + "\"\nscratch_bytes = 4096\nshared_bytes = 4096\n";
	assert(open_appcore(elf_ok, appcore_ok_presenter, "interfaces = []\n", &ac_pkg).ok());
}

void TestMissingOrNonTableCoreIsRejectedWithoutChangingResult()
{
	auto expect_invalid = [](const std::string& manifest) {
		TempDirectory package = PackageFromFixture("valid-basic");
		assert(unlink((package.path + "/manifest.toml").c_str()) == 0);
		package.entries.erase(package.entries.begin());
		package.Add("manifest.toml", manifest);
		mister::native::OpenedCorePackage opened;
		opened.descriptor.core.id = "unchanged-core";
		opened.manifest_bytes = "unchanged-manifest";
		opened.package_id = "unchanged-package";
		const mister::Error error =
			mister::native::OpenCorePackage(package.path, "", &opened);
		assert(error.code == mister::ErrorCode::invalid_request);
		assert(opened.descriptor.core.id == "unchanged-core");
		assert(opened.manifest_bytes == "unchanged-manifest");
		assert(opened.payload.fd() == -1);
		assert(opened.package_id == "unchanged-package");
	};

	const std::string original = ReadFile(std::string(kFixtures) +
		"/manifests/valid-basic.toml");
	const std::size_t core_begin = original.find("[core]\n");
	const std::size_t core_end = original.find("[target]\n", core_begin);
	assert(core_begin != std::string::npos && core_end != std::string::npos);
	std::string missing = original;
	missing.erase(core_begin, core_end - core_begin);
	expect_invalid(missing);
	std::string non_table = original;
	non_table.replace(core_begin, core_end - core_begin, "core = \"not-a-table\"\n\n");
	expect_invalid(non_table);
}

void TestSharedFormat3IdentityAndManifestFixtures()
{
	const std::string root = "tests/fixtures/core-bundle-v3/";
	struct Case { const char* name; const char* map; const char* identity; bool structural; };
	const std::vector<Case> cases = {
		{"valid-basic", "maps/valid-basic.json", "4485543fd9c97cee6177e17300e6d6f5fe46aed9ac90a2ba0dc4663c042ee752", true},
		{"valid-cartridge", "maps/valid-basic.json", "99dc4eeb0cd0f4a95ec394af59e57a06ea7d342afd733573b200b5f183eea313", true},
		{"valid-literal-rom", "maps/valid-basic.json", "d038cd4a27b4b3cf806831bf084632412acf578b11b43722399b995c7d636928", true},
		{"invalid-missing-rom", "maps/valid-basic.json", "", false},
		{"invalid-rom-role", "maps/valid-basic.json", "", false},
		{"invalid-rom-id", "maps/valid-basic.json", "", false},
		{"invalid-rom-file", "maps/valid-basic.json", "", false},
		{"invalid-rom-size", "maps/valid-basic.json", "", false},
		{"invalid-rom-digest", "maps/valid-basic.json", "", false},
		{"invalid-source-size-true", "maps/valid-basic.json", "", false},
		{"invalid-source-size-1024-0", "maps/valid-basic.json", "", false},
		{"invalid-source-size-1025", "maps/valid-basic.json", "", false},
		{"invalid-source-size-0", "maps/valid-basic.json", "", false},
		{"invalid-source-size-263168", "maps/valid-basic.json", "", false},
		{"invalid-nano-upload-over-bound", "maps/valid-nano-upload-16384.json", "", false},
		{"invalid-rom-unknown-field", "maps/valid-basic.json", "", false},
		{"invalid-rom-missing-field", "maps/valid-basic.json", "", false},
		{"invalid-v2-with-rom", "maps/valid-basic.json", "", false},
		{"invalid-map-format", "maps/invalid-map-format.json", "", true},
		{"invalid-map-boolean-format", "maps/invalid-map-boolean-format.json", "", true},
		{"invalid-map-device", "maps/invalid-map-device.json", "", true},
		{"invalid-map-encoding", "maps/invalid-map-encoding.json", "", true},
		{"invalid-map-base", "maps/invalid-map-base.json", "", true},
		{"invalid-map-source-size", "maps/invalid-map-source-size.json", "", true},
		{"invalid-map-unknown", "maps/invalid-map-unknown.json", "", true},
		{"invalid-map-missing", "maps/invalid-map-missing.json", "", true},
		{"invalid-map-blocks-empty", "maps/invalid-map-blocks-empty.json", "", true},
		{"invalid-map-blocks-null", "maps/invalid-map-blocks-null.json", "", true},
		{"invalid-map-block-unknown", "maps/invalid-map-block-unknown.json", "", true},
		{"invalid-map-bel-empty", "maps/invalid-map-bel-empty.json", "", true},
		{"invalid-map-bel-large", "maps/invalid-map-bel-large.json", "", true},
		{"invalid-map-offset", "maps/invalid-map-offset.json", "", true},
		{"invalid-map-words", "maps/invalid-map-words.json", "", true},
		{"invalid-map-word-null", "maps/invalid-map-word-null.json", "", true},
		{"invalid-map-word-length", "maps/invalid-map-word-length.json", "", true},
		{"invalid-map-duplicate-bit", "maps/invalid-map-duplicate-bit.json", "", true},
		{"invalid-map-low-bit", "maps/invalid-map-low-bit.json", "", true},
		{"invalid-map-high-bit", "maps/invalid-map-high-bit.json", "", true},
		{"invalid-map-boolean-bit", "maps/invalid-map-boolean-bit.json", "", true},
		{"invalid-map-float-bit", "maps/invalid-map-float-bit.json", "", true},
		{"invalid-map-duplicate-key", "maps/invalid-map-duplicate-key.json", "", true},
		{"invalid-map-trailing", "maps/invalid-map-trailing.json", "", true},
		{"invalid-map-utf8", "maps/invalid-map-utf8.json", "", true},
		{"invalid-map-null", "maps/invalid-map-null.json", "", true},
	};
	for (const auto& fixture : cases) {
		TempDirectory package;
		package.Add("manifest.toml", ReadFile(root + "manifests/" + fixture.name + ".toml"));
		package.Add("core.rbf", ReadFile(root + "payloads/fes-fixture.rbf"));
		package.Add("rom-map.json", ReadFile(root + fixture.map));
		mister::native::OpenedCorePackage opened;
		const auto error = mister::native::OpenCorePackage(package.path, fixture.identity, &opened);
		if (error.ok() != fixture.structural)
			fprintf(stderr, "%s: %s\n", fixture.name, error.message.c_str());
		assert(error.ok() == fixture.structural);
		// Semantic map validation belongs to the target agent; compatibility
		// inspection is independent from receipt-bound activation.
		if (error.ok()) {
			assert(mister::native::RecheckCorePackage(opened).ok());
			assert(mister::native::CheckCoreCompatibility(opened.descriptor).ok());
		}
	}
}

void TestNanoHeldROMInspectionDoesNotGrantCompatibility()
{
	const std::string root = "tests/fixtures/core-bundle-v3/";
	for (const int bytes : {4096, 8192}) {
		const std::string name = "valid-nano-" + std::to_string(bytes);
		TempDirectory package;
		package.Add("manifest.toml", ReadFile(root + "manifests/" + name + ".toml"));
		package.Add("core.rbf", ReadFile(root + "payloads/fes-fixture.rbf"));
		package.Add("rom-map.json", ReadFile(root + "maps/" + name + ".json"));
		mister::native::OpenedCorePackage opened;
		assert(mister::native::OpenCorePackage(package.path, "", &opened).ok());
		assert(mister::native::RecheckCorePackage(opened).ok());
		assert(mister::native::CheckCoreCompatibility(opened.descriptor).code == mister::ErrorCode::unsupported_target);
	}
}

void TestSharedFormat4TwoSourceFixture()
{
	const std::string root = "tests/fixtures/core-bundle-v4/";
	const std::string manifest = ReadFile(root + "manifests/valid-basic.toml");
	const std::string payload = ReadFile(root + "payloads/fes-fixture.rbf");
	const std::string map = ReadFile(root + "maps/valid-basic.json");
	TempDirectory package;
	package.Add("manifest.toml", manifest);
	package.Add("core.rbf", payload);
	package.Add("rom-map.json", map);
	mister::native::OpenedCorePackage opened;
	const auto error = mister::native::OpenCorePackage(package.path,
		"ed3e0c4b53492ed40c930ec8dd60b445a50072de529eb71013ae0a10e28b21ba", &opened);
	assert(error.ok());
	assert(opened.descriptor.format == 4);
	assert(opened.descriptor.roms.size() == 2);
	assert(opened.descriptor.roms[0].role == "firmware");
	assert(opened.descriptor.roms[1].role == "cartridge");
	assert(mister::native::RecheckCorePackage(opened).ok());
	for (unsigned changed = 0; changed < 3; ++changed) {
		TempDirectory tampered;
		std::string member[] = {manifest, payload, map};
		member[changed][member[changed].size() - 1] ^= 1;
		tampered.Add("manifest.toml", member[0]);
		tampered.Add("core.rbf", member[1]);
		tampered.Add("rom-map.json", member[2]);
		mister::native::OpenedCorePackage ignored;
		assert(!mister::native::OpenCorePackage(tampered.path, "", &ignored).ok());
	}
}

void TestFormat3IdentityAndRetainedMap()
{
	const std::string map = "{\"fixture\":true}\n";
	const std::string payload = ReadFile(std::string(kFixtures) + "/payloads/fes-fixture.rbf");
	std::string manifest = ReadFile(std::string(kFixtures) + "/manifests/valid-basic.toml");
	manifest.replace(manifest.find("format = 2"), 10, "format = 3");
	manifest += "\n[rom]\nid = \"bios.main\"\nrole = \"firmware\"\nsource_size = 8192\n"
		"file = \"rom-map.json\"\nsize = " + std::to_string(map.size()) +
		"\nsha256 = \"" + Digest(map, {map.size()}) + "\"\n";
	auto identity = [&](const std::string& domain) {
		std::string bytes = domain;
		for (const auto& part : {manifest, payload, map}) {
			for (unsigned i = 0; i < 8; ++i)
				bytes.push_back(static_cast<char>(static_cast<std::uint64_t>(part.size()) >> (8 * i)));
			bytes += part;
		}
		return Digest(bytes, {bytes.size()});
	};
	TempDirectory package;
	package.Add("manifest.toml", manifest);
	package.Add("core.rbf", payload);
	package.Add("rom-map.json", map);
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(package.path, identity("FES-CORE-PACKAGE-3\n"), &opened).ok());
	assert(opened.descriptor.format == 3 && opened.descriptor.rom.source_size == 8192);
	assert(opened.descriptor.rom.id == "bios.main" && opened.rom_map.fd() >= 0);
	assert(mister::native::CheckCoreCompatibility(opened.descriptor).ok());
	assert(!mister::native::OpenCorePackage(package.path, identity("FES-CORE-PACKAGE-2\n"), &opened).ok());
	package.Add("extra", "x");
	assert(!mister::native::OpenCorePackage(package.path, "", &opened).ok());
	assert(unlink((package.path + "/extra").c_str()) == 0);
	int fd = open((package.path + "/rom-map.json").c_str(), O_WRONLY);
	assert(fd >= 0 && pwrite(fd, "!", 1, 0) == 1 && close(fd) == 0);
	assert(!mister::native::RecheckCorePackage(opened).ok());
	assert(!mister::native::OpenCorePackage(package.path, "", &opened).ok());
	assert(unlink((package.path + "/rom-map.json").c_str()) == 0);
	assert(!mister::native::OpenCorePackage(package.path, "", &opened).ok());
	WriteFile(package.path + "/rom-map.json", map);
	assert(mister::native::OpenCorePackage(package.path, "", &opened).ok());
	assert(unlink((package.path + "/rom-map.json").c_str()) == 0);
	WriteFile(package.path + "/rom-map.json", "replacement");
	assert(mister::native::RecheckCorePackage(opened).ok()); // retained descriptor
	assert(unlink((package.path + "/rom-map.json").c_str()) == 0);
	WriteFile(package.path + "/rom-map.json", map);
	for (const auto& mutation : std::vector<std::pair<std::string, std::string>>{
		{"id = \"bios.main\"", "id = \"BIOS\""}, {"role = \"firmware\"", "role = \"other\""},
		{"source_size = 8192", "source_size = 1025"}, {"source_size = 8192", "source_size = true"},
		{"source_size = 8192", "source_size = 0"}, {"source_size = 8192", "source_size = 263168"},
		{"file = \"rom-map.json\"", "file = \"other.json\""},
		{"[rom]", "[rom]\nextra = 1"}, {"source_size = 8192\n", ""}}) {
		std::string bad = manifest;
		bad.replace(bad.find(mutation.first), mutation.first.size(), mutation.second);
		assert(unlink((package.path + "/manifest.toml").c_str()) == 0);
		WriteFile(package.path + "/manifest.toml", bad);
		assert(!mister::native::OpenCorePackage(package.path, "", &opened).ok());
	}
}

void TestComputerCompatibilityComposesRecognizedInterfaces()
{
	using Interface = mister::CoreInterface;
	mister::CoreDescriptor descriptor;
	descriptor.format = 2;
	descriptor.target = {"de10_nano", "5CSEBA6U23I7", "fes-gp-v1"};
	descriptor.abi = {"fes.computer", 1, 0};
	descriptor.interfaces = {{"fes.video.fixed-720p60", 1, 0, true},
		{"fes.keyboard.hid", 1, 0, true}, {"fes.gamepad.ports", 1, 0, true},
		{"fes.audio.pcm-s16-stereo-48k", 1, 0, true}, {"fes.media.apple2-floppy", 1, 0, true},
		{"fes.expansion.apple2-bus", 1, 0, false}};
	assert(mister::native::CheckCoreCompatibility(descriptor).ok());
	mister::VersionedContract layout{"unset", 9, 9};
	assert(mister::native::CorePersistenceLayout(descriptor, &layout).ok() && layout.id.empty());
	auto check = [](const mister::CoreDescriptor& candidate) {
		return mister::native::CheckCoreCompatibility(candidate);
	};
	// Video alone is a complete computer; everything else composes independently.
	auto video = descriptor;
	video.interfaces = {{"fes.video.fixed-720p60", 1, 0, true}};
	assert(check(video).ok());
	// Atari ST uses the same computer ABI with one exact floppy interface.
	auto atari = descriptor;
	atari.interfaces[4].id = "fes.media.atari-st-floppy";
	atari.interfaces[5].id = "fes.expansion.atari-st-bus";
	assert(check(atari).ok());
    auto extended = atari;
    extended.interfaces.push_back({"fes.media.atari-st-floppy-geometry", 1, 0, true});
    assert(check(extended).ok());
    for(unsigned bad=0;bad<4;++bad) {
        auto malformed=extended;
        if(bad==0) malformed.interfaces.back().required=false;
        if(bad==1) malformed.interfaces.back().minor=1;
        if(bad==2) malformed.interfaces.back().major=2;
        if(bad==3) malformed.interfaces.erase(malformed.interfaces.begin()+4);
        assert(check(malformed).code==mister::ErrorCode::unsupported_interface);
    }

	auto zx81_tape = video;
	zx81_tape.interfaces.push_back({"fes.media.zx81-tape", 1, 0, true});
	assert(check(zx81_tape).ok());
	// Sealed ZX81 producer manifest: required DDR, session display and its
	// shared plane, plus the optional rear bus. Session display without DDR,
	// or 1.5.0's opaque plane without the shared plane, is rejected.
	auto zx81 = video;
	zx81.interfaces.push_back({"fes.keyboard.hid", 1, 0, true});
	zx81.interfaces.push_back({"fes.gamepad.ports", 1, 0, true});
	zx81.interfaces.push_back({"fes.audio.pcm-s16-stereo-48k", 1, 0, true});
	zx81.interfaces.push_back({"fes.media.zx81-tape", 1, 0, true});
	zx81.interfaces.push_back({"fes.video.session-display", 1, 0, true});
	assert(check(zx81).code == mister::ErrorCode::unsupported_interface);
	zx81.interfaces.push_back({"fes.memory.hps-ddr", 1, 0, true});
	auto opaque = zx81;
	opaque.interfaces.push_back({"fes.expansion.zx81-bus", 2, 0, false});
	assert(check(opaque).code == mister::ErrorCode::unsupported_interface);
	zx81.interfaces.push_back({"fes.fabric.video.display-plane", 1, 0, true});
	zx81.interfaces.push_back({"fes.expansion.zx81-bus", 2, 0, false});
	assert(check(zx81).ok());
	// Sealed Spectrum producer manifest: its tape is the 2.0 PZX deck, so the
	// 1.0 .tap unit, or a newer minor, is refused.
	auto spectrum = video;
	for (const char* id : {"fes.keyboard.hid", "fes.gamepad.ports", "fes.audio.pcm-s16-stereo-48k",
		"fes.memory.hps-ddr", "fes.video.session-display", "fes.fabric.video.display-plane"})
		spectrum.interfaces.push_back({id, 1, 0, true});
	spectrum.interfaces.push_back({"fes.media.spectrum-tape", 2, 0, true});
	spectrum.interfaces.push_back({"fes.expansion.spectrum-bus", 1, 0, false});
	assert(check(spectrum).ok());
	auto spectrum_tape = spectrum;
	spectrum_tape.interfaces[spectrum_tape.interfaces.size() - 2].major = 1;
	assert(check(spectrum_tape).code == mister::ErrorCode::unsupported_interface);
	spectrum_tape = spectrum;
	spectrum_tape.interfaces[spectrum_tape.interfaces.size() - 2].minor = 1;
	assert(check(spectrum_tape).code == mister::ErrorCode::unsupported_interface);
	// The Pentagon adds the unit-1 disk; it needs the cassette and HPS DDR and
	// must be required. Its controller sub-interfaces are optional host data.
	auto pentagon = spectrum;
	pentagon.interfaces.push_back({"fes.media.spectrum-disk", 1, 0, true});
	pentagon.interfaces.push_back({"fes.media.spectrum-disk-trdos", 1, 0, false});
	assert(check(pentagon).ok());
	auto disk_optional = pentagon;
	disk_optional.interfaces[disk_optional.interfaces.size() - 2].required = false;
	assert(check(disk_optional).code == mister::ErrorCode::unsupported_interface);
	for (const char* removed : {"fes.media.spectrum-tape", "fes.memory.hps-ddr"}) {
		auto lone = pentagon;
		for (auto it = lone.interfaces.begin(); it != lone.interfaces.end(); ++it)
			if (it->id == removed) {
				lone.interfaces.erase(it);
				break;
			}
		if (std::string(removed) == "fes.memory.hps-ddr")
			for (auto it = lone.interfaces.begin(); it != lone.interfaces.end(); ++it)
				if (it->id == "fes.video.session-display") {
					lone.interfaces.erase(it);
					break;
				}
		const auto result = check(lone);
		assert(result.code == mister::ErrorCode::unsupported_interface);
	}
	auto zx81_write = zx81;
	zx81_write.interfaces.push_back({"fes.media.zx81-tape-write", 1, 0, true});
	assert(check(zx81_write).ok());
	auto write_without_tape = zx81_write;
	for (auto it = write_without_tape.interfaces.begin(); it != write_without_tape.interfaces.end(); ++it) {
		if (it->id == "fes.media.zx81-tape") {
			write_without_tape.interfaces.erase(it);
			break;
		}
	}
	assert(check(write_without_tape).code == mister::ErrorCode::unsupported_interface);
	auto plane_only = zx81;
	plane_only.interfaces.erase(plane_only.interfaces.end() - 4);
	assert(check(plane_only).code == mister::ErrorCode::unsupported_interface);
	for (std::size_t index = zx81.interfaces.size() - 4; index < zx81.interfaces.size() - 1; ++index) {
		auto invalid = zx81;
		invalid.interfaces[index].required = false;
		assert(check(invalid).code == mister::ErrorCode::unsupported_interface);
		invalid = zx81;
		invalid.interfaces[index].minor = 1;
		assert(check(invalid).code == mister::ErrorCode::unsupported_interface);
	}
	for (const char* medium : {"fes.media.apple2-floppy", "fes.media.c64-disk", "fes.media.spectrum-tape", "fes.media.zx81-tape"}) {
		auto mixed = atari;
		mixed.interfaces.push_back({medium, static_cast<std::uint16_t>(std::string(medium) == "fes.media.spectrum-tape" ? 2 : 1), 0, true});
		assert(check(mixed).code == mister::ErrorCode::unsupported_interface);
	}
	auto atari_optional = atari;
	atari_optional.interfaces[4].required = false;
	assert(check(atari_optional).code == mister::ErrorCode::unsupported_interface);
	atari.interfaces[5].required = true;
	assert(check(atari).code == mister::ErrorCode::unsupported_interface);
	auto missing = descriptor;
	missing.interfaces.erase(missing.interfaces.begin());
	assert(check(missing).code == mister::ErrorCode::unsupported_interface);
	// Recognized operational interfaces must be required when declared.
	for (std::size_t index = 0; index < 5; ++index) {
		auto optional = descriptor;
		optional.interfaces[index].required = false;
		assert(check(optional).code == mister::ErrorCode::unsupported_interface);
		auto newer = descriptor;
		newer.interfaces[index].minor = 1;
		assert(check(newer).code == mister::ErrorCode::unsupported_interface);
		newer.interfaces[index].required = false;
		// An unsupported version that is optional grants nothing; video is still required.
		assert(check(newer).ok() == (index != 0));
	}
	// The slot bus is manifest-only and must be optional.
	auto bus = descriptor;
	bus.interfaces.back().required = true;
	assert(check(bus).code == mister::ErrorCode::unsupported_interface);
	bus.interfaces.back() = Interface{"fes.expansion.apple2-bus", 2, 0, false};
	assert(check(bus).ok());
	bus.interfaces.back().required = true;
	assert(check(bus).code == mister::ErrorCode::unsupported_interface);
	// Unknown optional declarations are ignored; unknown required ones fail.
	for (const auto* id : {"vendor.extension", "fes.gamepad", "fes.keyboard",
		"fes.media.blob", "fes.expansion.coleco-bus"}) {
		auto unknown = descriptor;
		unknown.interfaces.push_back({id, 1, 0, false});
		assert(check(unknown).ok());
		unknown.interfaces.back().required = true;
		assert(check(unknown).code == mister::ErrorCode::unsupported_interface);
	}
	// ABI 1.1 admits the 1.0 interfaces and adds identity word 16's bits;
	// those bits need the 1.1 identity.
	auto minor = descriptor;
	minor.abi.minor = 1;
	assert(check(minor).ok());
	minor.abi.minor = 2;
	assert(check(minor).code == mister::ErrorCode::unsupported_abi);
	auto c64 = video;
	c64.abi.minor = 1;
	c64.interfaces.push_back({"fes.media.c64-disk-write", 1, 0, true});
	assert(check(c64).code == mister::ErrorCode::unsupported_interface);
	c64.interfaces.push_back({"fes.media.c64-disk", 1, 0, true});
	assert(check(c64).ok());
	c64.interfaces.push_back({"fes.media.c64-tape", 1, 0, true});
	assert(check(c64).code == mister::ErrorCode::unsupported_interface);
	c64.interfaces.push_back({"fes.memory.hps-ddr", 1, 0, true});
	assert(check(c64).ok());
	c64.abi.minor = 0;
	assert(check(c64).code == mister::ErrorCode::unsupported_abi);

	auto pcxt = video;
	pcxt.abi.minor = 1;
	pcxt.interfaces.push_back({"fes.media.pcxt-floppy", 1, 0, true});
	assert(check(pcxt).ok());
	// PC/XT floppy capability bit 20 is in identity word 16, so the ABI 1.0
	// identity cannot carry it even though the media interface itself is 1.0.
	pcxt.abi.minor = 0;
	assert(check(pcxt).code == mister::ErrorCode::unsupported_abi);
	pcxt.abi.minor = 1;
	// The ATA unit needs DDR, and persistent machine words need their paired
	// layout; declaring either alone remains unsupported.
	for (const char* id : {"fes.media.ata-disk", "fes.persistence.words",
		"fes.pc386.machine"}) {
		auto unsupported = pcxt;
		unsupported.interfaces.push_back({id, 1, 0, true});
		assert(check(unsupported).code == mister::ErrorCode::unsupported_interface);
	}
	auto clock = pcxt;
	clock.interfaces.push_back({"fes.rtc.wall-clock", 1, 0, true});
	assert(check(clock).ok());
	pcxt.interfaces.back().required = false;
	assert(check(pcxt).code == mister::ErrorCode::unsupported_interface);
	pcxt.interfaces.back().required = true;
	pcxt.interfaces.push_back({"fes.media.apple2-floppy", 1, 0, true});
	assert(check(pcxt).code == mister::ErrorCode::unsupported_interface);
	{
		// The hard disk is a unit-0 medium whose image lives in HPS DDR.
		auto disk = descriptor;
		disk.abi.minor = 1;
		disk.interfaces.erase(std::remove_if(disk.interfaces.begin(), disk.interfaces.end(),
			[](const Interface& i) { return i.id == "fes.media.apple2-floppy"; }), disk.interfaces.end());
		disk.interfaces.push_back({"fes.media.ata-disk", 1, 0, true});
		assert(check(disk).code == mister::ErrorCode::unsupported_interface);
		disk.interfaces.push_back({"fes.memory.hps-ddr", 1, 0, true});
		assert(check(disk).ok());
		disk.abi.minor = 0;
		assert(check(disk).code == mister::ErrorCode::unsupported_abi);
		disk.abi.minor = 1;
		disk.interfaces.push_back({"fes.media.apple2-floppy", 1, 0, true});
		assert(check(disk).code == mister::ErrorCode::unsupported_interface);
	}
	{
		// ATAPI CD-ROM (unit 3) requires fes.computer 1.1 and fes.memory.hps-ddr.
		auto cd = descriptor;
		cd.abi.minor = 1;
		cd.interfaces.erase(std::remove_if(cd.interfaces.begin(), cd.interfaces.end(),
			[](const Interface& i) { return i.id == "fes.media.apple2-floppy"; }), cd.interfaces.end());
		cd.interfaces.push_back({"fes.media.atapi-cd", 1, 0, true});
		assert(check(cd).code == mister::ErrorCode::unsupported_interface);
		cd.interfaces.push_back({"fes.memory.hps-ddr", 1, 0, true});
		assert(check(cd).ok());
		cd.abi.minor = 0;
		assert(check(cd).code == mister::ErrorCode::unsupported_abi);
	}
	for (const auto* id : {"fes.rtc.wall-clock"}) {
		auto high = descriptor;
		high.abi.minor = 1;
		high.interfaces.push_back({id, 1, 0, true});
		assert(check(high).ok());
		high.interfaces.back().required = false;
		assert(check(high).code == mister::ErrorCode::unsupported_interface);
		high.interfaces.back().required = true;
		high.abi.minor = 0;
		assert(check(high).code == mister::ErrorCode::unsupported_abi);
	}
	{
		auto paired = descriptor;
		paired.abi.minor = 1;
		paired.interfaces.push_back({"fes.persistence.words", 1, 0, true});
		paired.interfaces.push_back({"fes.pc386.machine", 1, 0, true});
		assert(check(paired).ok());
		auto words_only = paired;
		words_only.interfaces.pop_back();
		assert(check(words_only).code == mister::ErrorCode::unsupported_interface);
		auto layout_only = paired;
		layout_only.interfaces.erase(layout_only.interfaces.end() - 2);
		assert(check(layout_only).code == mister::ErrorCode::unsupported_interface);
		auto duplicate_layout = paired;
		duplicate_layout.interfaces.push_back({"fes.pc386.machine", 1, 0, true});
		assert(check(duplicate_layout).code == mister::ErrorCode::unsupported_interface);
	}
	auto system = descriptor;
	system.core.system = "apple2";
	assert(check(system).code == mister::ErrorCode::unsupported_abi);
	auto major = descriptor;
	major.abi.major = 2;
	assert(check(major).code == mister::ErrorCode::unsupported_abi);
	// Only a firmware ROM links: there is no media gate to hold a cartridge.
	auto firmware = descriptor;
	firmware.format = 3;
	firmware.rom.role = "firmware";
	assert(check(firmware).ok());
	firmware.rom.role = "cartridge";
	assert(check(firmware).code == mister::ErrorCode::unsupported_abi);
	auto two_sources = descriptor;
	two_sources.format = 4;
	assert(check(two_sources).code == mister::ErrorCode::unsupported_abi);
	auto contained = descriptor;
	contained.target.programming_profile = "development-contained-v1";
	assert(check(contained).code == mister::ErrorCode::unsupported_programming_profile);
}

void TestComputerFirmwarePackageAdmission()
{
	const std::string map = "{\"fixture\":true}\n";
	std::string manifest = ReadFile(std::string(kFixtures) + "/manifests/valid-basic.toml");
	manifest.replace(manifest.find("format = 2"), 10, "format = 3");
	manifest.replace(manifest.find("fes.simple-game"), 15, "fes.computer");
	manifest.replace(manifest.find("fes.gamepad"), 11, "fes.keyboard.hid");
	manifest += "\n[[interfaces]]\nid = \"fes.media.apple2-floppy\"\nmajor = 1\nminor = 0\nrequired = true\n"
		"\n[[interfaces]]\nid = \"fes.expansion.apple2-bus\"\nmajor = 1\nminor = 0\nrequired = false\n"
		"\n[rom]\nid = \"apple2-firmware\"\nrole = \"firmware\"\nsource_size = 16384\n"
		"file = \"rom-map.json\"\nsize = " + std::to_string(map.size()) +
		"\nsha256 = \"" + Digest(map, {map.size()}) + "\"\n";
	TempDirectory package;
	package.Add("manifest.toml", manifest);
	package.Add("core.rbf", ReadFile(std::string(kFixtures) + "/payloads/fes-fixture.rbf"));
	package.Add("rom-map.json", map);
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(package.path, "", &opened).ok());
	assert(opened.descriptor.abi.id == "fes.computer" && opened.descriptor.format == 3);
	assert(opened.descriptor.rom.id == "apple2-firmware" && opened.descriptor.rom.source_size == 16384);
	assert(mister::native::CheckCoreCompatibility(opened.descriptor).ok());
	std::string cartridge = manifest;
	cartridge.replace(cartridge.find("role = \"firmware\""), 17, "role = \"cartridge\"");
	TempDirectory rejected;
	rejected.Add("manifest.toml", cartridge);
	rejected.Add("core.rbf", ReadFile(std::string(kFixtures) + "/payloads/fes-fixture.rbf"));
	rejected.Add("rom-map.json", map);
	assert(mister::native::OpenCorePackage(rejected.path, "", &opened).ok());
	assert(mister::native::CheckCoreCompatibility(opened.descriptor).code ==
		mister::ErrorCode::unsupported_abi);
}

void TestDe25StandardProfileBindsSharedDriverAndRejectsOtherMemory() {
 using namespace mister;using namespace mister::native;
 auto d=mister_test::De25StandardDescriptor();
 ContainedCoreDriver shared,contained,bram;
 CoreDriverRegistry selected(&shared,contained,&bram,NativePlatform::de25_nano);
 CoreDriverRegistry missing(nullptr,contained,&bram,NativePlatform::de25_nano);
 ProgrammingProfile profile;CoreDriver* driver=nullptr;
 assert(selected.Resolve(d,&profile,&driver).ok()&&profile==ProgrammingProfile::de25_linux_computer_v1&&driver==&shared);
 assert(!missing.Resolve(d,&profile,&driver).ok()&&!driver);
 assert(!CheckCoreCompatibility(d).ok());
 for(unsigned failure=0;failure<9;++failure) {
  auto bad=d;
  if(failure==0)bad.interfaces[8]={"fes.memory.hps-ddr",1,0,true};
  if(failure==1)bad.interfaces[8].minor=0;
  if(failure==2)bad.interfaces[2].required=false;
  if(failure==3)bad.interfaces[3]=bad.interfaces[0];
  if(failure==4)bad.target.programming_profile="de25-hps-first-v1";
  if(failure==5)bad.abi.minor=generated::FesComputerABIMinor+1;
  if(failure==6)bad.interfaces.push_back({"fes.media.unknown",1,0,true}); // a required interface it lacks
  if(failure==7)bad.build.id.assign(32,'0');
  if(failure==8)bad.format=3;
  assert(!selected.Resolve(bad,&profile,&driver).ok()&&!driver);
 }
 // The machine is what it declares: a core id the runtime has never seen
 // runs on the same contract, and an unknown optional interface is ignored.
 auto unseen=d;unseen.core.id="community.zx81-clone";
 unseen.interfaces.push_back({"fes.media.unknown",1,0,false});
 assert(selected.Resolve(unseen,&profile,&driver).ok()&&driver==&shared);
}

// The standard shell's firmware machines: format 3 with the upload interface
// and the image size their endpoint takes, on the unchanged computer profile.
void TestDe25StandardProfileAdmitsSpectrumModelsAtariStC64AndPcxt()
{
 using namespace mister;using namespace mister::native;
 ContainedCoreDriver shared,contained,bram;
 CoreDriverRegistry registry(&shared,contained,&bram,NativePlatform::de25_nano);
 auto spectrum128=mister_test::De25SpectrumDescriptor(32768,"fes.spectrum128");
 const CoreDescriptor machines[]={mister_test::De25SpectrumDescriptor(16384),
  mister_test::De25SpectrumDescriptor(32768),spectrum128,
  mister_test::De25SpectrumDiskDescriptor("fes.spectrum-plus3",65536),
  mister_test::De25SpectrumDiskDescriptor("fes.pentagon",49152),mister_test::De25AtariStDescriptor(),
  mister_test::De25C64Descriptor(),mister_test::De25PcxtDescriptor()};
 for(const auto& d:machines) {
  const bool st=d.core.id=="fes.atari-st", pcxt=d.core.id=="fes.pcxt-dos";
  const bool disk=d.core.id=="fes.spectrum-plus3"||d.core.id=="fes.pentagon";
  const bool c64=d.core.id=="fes.c64";
  const bool spectrum=d.core.id.rfind("fes.spectrum",0)==0||d.core.id=="fes.pentagon";
  const bool plus3=d.core.id=="fes.spectrum-plus3", paged=spectrum&&d.core.id!="fes.spectrum";
  const unsigned snapshots=spectrum?1u+paged+plus3:0u;
  assert(d.interfaces.size()==(st||pcxt?12u:disk?11u:9u)+snapshots);
  assert(CheckDe25StandardComputerContract(d).ok());
  assert(CheckCoreCompatibility(d,NativePlatform::de25_nano).ok());
  // Neither machine exists for the Cyclone V runtime under this target.
  assert(CheckCoreCompatibility(d).code==ErrorCode::unsupported_target);
  ProgrammingProfile profile;CoreDriver* driver=nullptr;
  assert(registry.Resolve(d,&profile,&driver).ok()&&
   profile==ProgrammingProfile::de25_linux_computer_v1&&driver==&shared);
  // A rebuild at a newer supported fes.computer minor, or with a different
  // firmware image size, needs no runtime change.
  auto newer=d;newer.abi.minor=generated::FesComputerABIMinor;
  assert(CheckDe25StandardComputerContract(newer).ok());
  auto resized=d;resized.rom.source_size+=1024;
  assert(CheckDe25StandardComputerContract(resized).ok());
  for(unsigned failure=0;failure<21;++failure) {
   auto bad=d;
   if(failure==0)bad.interfaces.pop_back();                       // no firmware interface
   if(failure==1)bad.interfaces.back().required=false;
   if(failure==2)bad.interfaces.back().minor=1;
   if(failure==3)bad.format=2;                                    // no sealed ROM requirement
   if(failure==4)bad.rom.role="cartridge";
   if(failure==5)bad.rom.source_size=generated::FesFirmwareUploadMaxBytes+1024; // past the endpoint's limit
   if(failure==6)bad.abi.major=2;
   if(failure==7)bad.interfaces.push_back({"fes.memory.hps-ddr",1,0,true});
   if(failure==8)bad.interfaces.push_back({"fes.media.unknown",1,0,true}); // a required interface it lacks
   if(failure==9)bad.interfaces[7].major=static_cast<std::uint16_t>(bad.interfaces[7].major+1);
   if(failure==10)bad.interfaces.push_back({"fes.expansion.zx81-bus",2,0,false}); // the static bus off its profile
   if(failure==11)bad.target.programming_profile="de25-linux-static-computer-v1";
   if(failure==12)bad.interfaces[6].minor=2;                      // scanout 1.2
   if(failure==13)bad.interfaces.back()=bad.interfaces.front();
   if(failure==14)bad.abi.minor=pcxt?0:generated::FesComputerABIMinor+1; // below its interfaces or unsupported
   // The disk unit and its controller belong to their models: firmware upload
   // is last, the controller before it and the disk unit before that.
   const char* other=d.core.id=="fes.pentagon"?"fes.media.spectrum-disk-plus3":"fes.media.spectrum-disk-trdos";
   if(failure==15) {
    if(disk)bad.interfaces.erase(bad.interfaces.end()-3);       // controller without its unit
    else bad.interfaces.insert(bad.interfaces.end()-1,{"fes.media.spectrum-disk",1,0,true});
   }
   if(failure==16) {
    if(disk)bad.interfaces.erase(bad.interfaces.end()-2);       // unit without its controller
    else bad.interfaces.insert(bad.interfaces.end()-1,{"fes.media.spectrum-disk-plus3",1,0,false});
   }
   if(failure==17) {
    if(disk)bad.interfaces.end()[-2].required=true;               // the controller stays optional
    else bad.interfaces.insert(bad.interfaces.end()-1,{"fes.media.spectrum-disk-trdos",1,0,false});
   }
   if(failure==18) {                                             // a unit has one controller
    if(disk)bad.interfaces.insert(bad.interfaces.end()-1,{other,1,0,false});
    else {
     bad.interfaces.insert(bad.interfaces.end()-1,{"fes.media.spectrum-disk",1,0,true});
     bad.interfaces.insert(bad.interfaces.end()-1,{"fes.media.spectrum-disk-plus3",1,0,false});
     bad.interfaces.insert(bad.interfaces.end()-1,{"fes.media.spectrum-disk-trdos",1,0,false});
    }
   }
   // The snapshot formats stay optional and extend one another: the first
   // follows the cassette, and +2A/+3 snapshots follow the 128K ones.
   if(failure==19) {
    if(spectrum)bad.interfaces[8].required=true;
    else bad.interfaces.insert(bad.interfaces.end()-1,{"fes.media.spectrum-snapshot",1,0,false});
   }
   if(failure==20) {
    if(plus3)bad.interfaces.erase(bad.interfaces.begin()+9);       // +3 snapshots without 128K ones
    else bad.interfaces.insert(bad.interfaces.end()-1,{"fes.media.spectrum-snapshot-plus3",1,0,true});
   }
   const Error error=CheckCoreCompatibility(bad,NativePlatform::de25_nano);
   if(error.ok())fprintf(stderr,"%s failure %u admitted\n",d.core.id.c_str(),failure);
   assert(!error.ok()&&!CheckDe25StandardComputerContract(bad).ok());
  }
  // The machine is what it declares, not its core id: the same contract
  // under a new id, or with another machine's media beside its own, runs.
  auto renamed=d;renamed.core.id="community.new-machine";
  assert(CheckCoreCompatibility(renamed,NativePlatform::de25_nano).ok());
  auto mixed=d;
  if(st||c64)mixed.interfaces.insert(mixed.interfaces.end()-1,{
   {"fes.media.spectrum-disk",1,0,true},{"fes.media.spectrum-disk-plus3",1,0,false}});
  else mixed.interfaces.insert(mixed.interfaces.end()-1,{"fes.mouse.relative",1,0,true});
  assert(CheckCoreCompatibility(mixed,NativePlatform::de25_nano).ok());
  // What the shared driver would refuse only after programming is refused
  // here: two media on one unit, and persistence words without exactly one
  // machine layout.
  if(st||c64) {
   auto clash=d;clash.interfaces.insert(clash.interfaces.end()-1,{st?"fes.media.c64-disk":"fes.media.zx81-tape",1,0,true});
   assert(!CheckCoreCompatibility(clash,NativePlatform::de25_nano).ok());
  }
  if(pcxt) {
   auto no_words=d;
   for(auto i=no_words.interfaces.begin();i!=no_words.interfaces.end();++i)
    if(i->id=="fes.persistence.words"){no_words.interfaces.erase(i);break;}
   assert(!CheckCoreCompatibility(no_words,NativePlatform::de25_nano).ok());
   auto both=d;both.interfaces.insert(both.interfaces.end()-1,{"fes.pc386.machine",1,0,true});
   assert(!CheckCoreCompatibility(both,NativePlatform::de25_nano).ok());
  }
  // A disk model may take either controller.
  if(disk) {
   auto other_controller=d;
   other_controller.interfaces.end()[-2].id=d.core.id=="fes.pentagon"?"fes.media.spectrum-disk-plus3":"fes.media.spectrum-disk-trdos";
   assert(CheckCoreCompatibility(other_controller,NativePlatform::de25_nano).ok());
  }
 }
 // The one C64 core has the setting beside its disk; the words need a layout.
 auto c64_models=mister_test::De25C64ModelsDescriptor();
 assert(CheckCoreCompatibility(c64_models,NativePlatform::de25_nano).ok());
 c64_models.interfaces.erase(c64_models.interfaces.end()-2);
 assert(!CheckCoreCompatibility(c64_models,NativePlatform::de25_nano).ok());
 // One Spectrum core has both disk controllers because its setting chooses
 // the model that uses one. Without the setting two controllers are refused.
 auto models=mister_test::De25SpectrumModelsDescriptor();
 assert(CheckCoreCompatibility(models,NativePlatform::de25_nano).ok());
 for(const char* removed:{"fes.machine.model","fes.persistence.words"}) {
  auto fixed=models;
  for(auto i=fixed.interfaces.begin();i!=fixed.interfaces.end();++i)
   if(i->id==removed){fixed.interfaces.erase(i);break;}
  assert(!CheckCoreCompatibility(fixed,NativePlatform::de25_nano).ok());
 }
 {
  auto no_setting=models;
  auto& list=no_setting.interfaces;
  list.erase(std::remove_if(list.begin(),list.end(),[](const mister::CoreInterface& i) {
   return i.id=="fes.machine.model"||i.id=="fes.persistence.words";}),list.end());
  assert(!CheckCoreCompatibility(no_setting,NativePlatform::de25_nano).ok());
 }
 // A ZX81-family machine with no firmware endpoint is format 2; with one
 // declared it takes a sealed firmware image like any other machine.
 auto zx81=mister_test::De25StandardDescriptor();
 assert(CheckCoreCompatibility(zx81,NativePlatform::de25_nano).ok());
 auto with_upload=zx81;mister_test::De25FirmwareRequirement(&with_upload,8192);
 assert(CheckCoreCompatibility(with_upload,NativePlatform::de25_nano).ok());
 auto format3=zx81;format3.format=3;format3.rom=with_upload.rom;
 assert(!CheckCoreCompatibility(format3,NativePlatform::de25_nano).ok());
 // Its models share the shell and cassette; the ZX80 has no tape write, and
 // the static profile needs its own build.
 for(const char* id:{"fes.zx80","fes.ts1000","fes.ts1500"}) {
  const bool zx80=std::string(id)=="fes.zx80";
  auto model=mister_test::De25StandardDescriptor(id);
  assert(model.interfaces.size()==(zx80?8u:9u));
  assert(CheckDe25StandardComputerContract(model).ok());
  assert(CheckCoreCompatibility(model,NativePlatform::de25_nano).ok());
  ProgrammingProfile profile;CoreDriver* driver=nullptr;
  assert(registry.Resolve(model,&profile,&driver).ok()&&
   profile==ProgrammingProfile::de25_linux_computer_v1&&driver==&shared);
  auto other=mister_test::De25StandardDescriptor(zx80?"fes.zx81":"fes.zx80");other.core.id=id;
  assert(CheckDe25StandardComputerContract(other).ok());
  auto write_only=model;
  for(auto i=write_only.interfaces.begin();i!=write_only.interfaces.end();++i)
   if(i->id=="fes.media.zx81-tape"){write_only.interfaces.erase(i);break;}
  assert(zx80||!CheckDe25StandardComputerContract(write_only).ok()); // tape write extends the cassette
  auto static_model=model;static_model.format=5;
  static_model.target.programming_profile="de25-linux-static-computer-v1";
  static_model.interfaces.push_back({"fes.expansion.zx81-bus",2,0,false});
  assert(!CheckDe25StandardComputerContract(static_model).ok());
 }
 // One core for the family: the same machine with the model as its saved setting.
 auto family=zx81;family.abi.minor=1;
 family.interfaces.push_back({"fes.persistence.words",1,0,true});
 auto no_layout=family;assert(!CheckDe25StandardComputerContract(no_layout).ok());
 family.interfaces.push_back({"fes.machine.model",1,0,true});
 assert(CheckDe25StandardComputerContract(family).ok());
 assert(CheckCoreCompatibility(family,NativePlatform::de25_nano).ok());
 VersionedContract layout;
 assert(CorePersistenceLayout(family,&layout).ok()&&layout.id=="fes.machine.model");
 auto older=family;older.abi.minor=0;assert(!CheckDe25StandardComputerContract(older).ok());
 auto two=family;two.interfaces.push_back({"fes.pcxt.machine",1,0,true});
 assert(!CheckDe25StandardComputerContract(two).ok()&&!CorePersistenceLayout(two,&layout).ok());
}

std::string MapDigest(const std::string& bytes)
{
 mister::native::Sha256 hash;hash.Update(bytes.data(),bytes.size());
 return mister::native::Sha256Hex(hash.Final());
}

// pc386 on the standard shell: fes.computer 1.1, a mouse and no gamepad, its
// memory a window in HPS DDR. The package contract admits it; loading it still
// needs an HPS DDR layout the DE25 runtime does not report yet.
void TestDe25StandardProfileAdmitsRamtestWithoutMemoryAuthority()
{
 using namespace mister; using namespace mister::native;
 auto d=mister_test::De25StandardShellDescriptor("fes.ramtest");
 assert(CheckDe25StandardComputerContract(d).ok());
 assert(CheckCoreCompatibility(d,NativePlatform::de25_nano).ok());
 auto bad=d; bad.interfaces.push_back({"fes.memory.hps-ddr",1,0,true});
 assert(!CheckDe25StandardComputerContract(bad).ok());
 bad=d; bad.interfaces.push_back({"fes.fabric.de25-hps-window",1,0,true});
 assert(!CheckDe25StandardComputerContract(bad).ok());
 bad=d; bad.interfaces.pop_back();
 assert(!CheckDe25StandardComputerContract(bad).ok());
 bad=d; bad.format=3;
 assert(!CheckDe25StandardComputerContract(bad).ok());
}

void TestDe25StandardProfileAdmitsPc386Contract()
{
 using namespace mister;using namespace mister::native;
 ContainedCoreDriver shared,contained,bram;
 CoreDriverRegistry registry(&shared,contained,&bram,NativePlatform::de25_nano);
 const auto d=mister_test::De25Pc386Descriptor();
 assert(d.interfaces.size()==15);
 assert(CheckDe25StandardComputerContract(d).ok());
 assert(CheckCoreCompatibility(d,NativePlatform::de25_nano).ok());
 assert(CheckCoreCompatibility(d).code==ErrorCode::unsupported_target);
 ProgrammingProfile profile;CoreDriver* driver=nullptr;
 assert(registry.Resolve(d,&profile,&driver).ok()&&
  profile==ProgrammingProfile::de25_linux_computer_v1&&driver==&shared);
 const std::size_t floppy=11,window=12,paged=13,scanout=14;
 assert(d.interfaces[floppy].id=="fes.media.pc-floppy");
 assert(d.interfaces[window].id=="fes.fabric.de25-hps-window");
 assert(d.interfaces[paged].id=="fes.fabric.de25-ata-paged");
 for(unsigned failure=0;failure<17;++failure) {
  auto bad=d;
  if(failure==0)bad.abi.minor=0;                                         // the 1.0 ABI lacks its interfaces
  if(failure==1)bad.interfaces.push_back({"fes.keyboard.hid",1,0,true});   // a second keyboard
  if(failure==2)bad.interfaces.erase(bad.interfaces.begin()+window);     // no window
  if(failure==3)bad.interfaces[window].minor=1;
  if(failure==4)bad.interfaces[window].required=false;
  if(failure==5)bad.interfaces.erase(bad.interfaces.begin()+7);          // no ATA disk
  if(failure==6)bad.interfaces[floppy].major=2;                          // wrong floppy major
  if(failure==7)bad.interfaces[scanout].minor=2;                         // scanout 1.2
  if(failure==8)bad.format=3;
  if(failure==9)bad.interfaces.erase(bad.interfaces.begin()+4);          // a window with no HPS DDR
  if(failure==10)bad.interfaces[8]=bad.interfaces[0];                    // a repeat for a missing one
  if(failure==11)bad.target.programming_profile="de25-linux-static-computer-v1";
  if(failure==12)bad.interfaces.erase(bad.interfaces.begin()+paged);     // no paged ATA
  if(failure==13)bad.interfaces[paged].minor=1;
  if(failure==14)bad.interfaces[paged].required=false;
  if(failure==15)bad.interfaces[floppy].minor=1;
  if(failure==16)bad.interfaces[floppy].required=false;
  const Error error=CheckCoreCompatibility(bad,NativePlatform::de25_nano);
  if(error.ok())fprintf(stderr,"pc386 failure %u admitted\n",failure);
  assert(!error.ok()&&!CheckDe25StandardComputerContract(bad).ok());
 }
 // fes.pcp5 still declares the DE25 paged-ATA pc386 contract without floppies.
 auto without_floppy=d;without_floppy.core.id="fes.pcp5";
 without_floppy.interfaces.erase(without_floppy.interfaces.begin()+floppy);
 assert(CheckDe25StandardComputerContract(without_floppy).ok());
 assert(CheckCoreCompatibility(without_floppy,NativePlatform::de25_nano).ok());
 // fes.pc386 and fes.pcp5 declare the ATAPI CD-ROM on unit 3 after the floppies
 // (build_pcp5_package.py); it is served over the window like the floppies.
 auto cd=d;cd.interfaces.insert(cd.interfaces.begin()+floppy+1,{"fes.media.atapi-cd",1,0,true});
 assert(CheckDe25StandardComputerContract(cd).ok());
 assert(CheckCoreCompatibility(cd,NativePlatform::de25_nano).ok());
 assert(registry.Resolve(cd,&profile,&driver).ok()&&driver==&shared);
 auto pcp5_cd=cd;pcp5_cd.core.id="fes.pcp5";
 assert(CheckCoreCompatibility(pcp5_cd,NativePlatform::de25_nano).ok());
 for(unsigned fault=0;fault<5;++fault) {
  auto bad=cd;
  if(fault==0)bad.interfaces[floppy+1].minor=1;
  if(fault==1)bad.interfaces[floppy+1].major=2;
  if(fault==2)bad.interfaces[floppy+1].required=false;
  if(fault==3)bad.interfaces.erase(bad.interfaces.begin()+window+1);     // no window
  if(fault==4)bad.abi.minor=0;
  assert(!CheckDe25StandardComputerContract(bad).ok());
 }
 // Save memory is bound to the launch disc, so it needs the CD-ROM.
 auto saves=cd;saves.interfaces.push_back({"fes.fabric.de25-save-memory",1,0,true});
 assert(CheckDe25StandardComputerContract(saves).ok()&&CheckCoreCompatibility(saves,NativePlatform::de25_nano).ok());
 for(unsigned fault=0;fault<3;++fault) {
  auto bad=saves;
  if(fault==0)bad.interfaces.back().minor=1;
  if(fault==1)bad.interfaces.back().required=false;
  if(fault==2)bad.interfaces.erase(bad.interfaces.begin()+floppy+1);     // no CD-ROM
  assert(!CheckDe25StandardComputerContract(bad).ok());
 }
 // fes.media.pc-floppy-adf turns the drives over to Amiga disks.
 auto adf=d;adf.interfaces.insert(adf.interfaces.begin()+floppy+1,{"fes.media.pc-floppy-adf",1,0,true});
 assert(CheckDe25StandardComputerContract(adf).ok());
 assert(CheckCoreCompatibility(adf,NativePlatform::de25_nano).ok());
 for(unsigned fault=0;fault<4;++fault) {
  auto bad=adf;
  if(fault==0)bad.interfaces[floppy+1].minor=1;
  if(fault==1)bad.interfaces[floppy+1].major=2;
  if(fault==2)bad.interfaces[floppy+1].required=false;
  if(fault==3)bad.interfaces.erase(bad.interfaces.begin()+floppy);       // no floppy drives
  assert(!CheckDe25StandardComputerContract(bad).ok());
 }
 // fes.media.pc-floppy-tracks lets those drives take raw tracks too.
 auto tracks=adf;tracks.interfaces.push_back({"fes.media.pc-floppy-tracks",1,0,false});
 assert(CheckDe25StandardComputerContract(tracks).ok()&&CheckCoreCompatibility(tracks,NativePlatform::de25_nano).ok());
 for(unsigned fault=0;fault<3;++fault) {
  auto bad=tracks;
  if(fault==0)bad.interfaces.back().minor=1;
  if(fault==1)bad.interfaces.back().required=true;                       // older runtimes ignore it
  if(fault==2)bad.interfaces.erase(bad.interfaces.begin()+floppy+1);     // a PC's drives
  assert(!CheckDe25StandardComputerContract(bad).ok());
 }
 // fes.fabric.de25-ata-paged-large raises the paged drive's size limit.
 assert(De25AtaDiskMaxBytes(d)==generated::FesDe25AtaPagedMaxBytes);
 auto large=d;large.interfaces.push_back({"fes.fabric.de25-ata-paged-large",1,0,false});
 assert(CheckDe25StandardComputerContract(large).ok()&&De25AtaDiskMaxBytes(large)==kAtaDiskLargeMaxBytes);
 assert(CheckCoreCompatibility(large,NativePlatform::de25_nano).ok());
 for(unsigned fault=0;fault<3;++fault) {
  auto bad=large;
  if(fault==0)bad.interfaces.back().minor=1;
  if(fault==1)bad.interfaces.back().required=true;                       // older runtimes ignore it
  if(fault==2)bad.interfaces.erase(bad.interfaces.begin()+paged);        // no paged drive
  assert(!CheckDe25StandardComputerContract(bad).ok());
 }
 auto capture=d;
 capture.interfaces.push_back({"fes.capture.pc386-native",1,0,false});
 assert(CheckDe25StandardComputerContract(capture).ok());
 assert(CheckCoreCompatibility(capture,NativePlatform::de25_nano).ok());
 assert(registry.Resolve(capture,&profile,&driver).ok()&&driver==&shared);
 for(unsigned fault=0;fault<5;++fault) {
  auto bad=capture;
  if(fault==0)bad.interfaces.back().required=true;
  if(fault==1)bad.interfaces.back().major=2;
  if(fault==2)bad.interfaces.back().minor=1;
  if(fault==3)bad.interfaces.push_back(bad.interfaces.back());
  if(fault==4)bad.interfaces.erase(bad.interfaces.begin()+window);
  assert(!CheckDe25StandardComputerContract(bad).ok());
 }
 // The pc386 window and recording marker cannot be borrowed by another machine.
 auto st=mister_test::De25AtariStDescriptor();
 // fes.media.atari-st-floppy-tracks lets its drive take raw tracks too.
 auto st_tracks=st;st_tracks.interfaces.push_back({"fes.media.atari-st-floppy-tracks",1,0,false});
 assert(CheckDe25StandardComputerContract(st_tracks).ok()&&CheckCoreCompatibility(st_tracks,NativePlatform::de25_nano).ok());
 for(unsigned fault=0;fault<3;++fault) {
  auto bad=st_tracks;
  if(fault==0)bad.interfaces.back().minor=1;
  if(fault==1)bad.interfaces.back().required=true;                       // older runtimes ignore it
  if(fault==2)for(auto i=bad.interfaces.begin();i!=bad.interfaces.end();++i)
   if(i->id=="fes.media.atari-st-floppy-geometry"){bad.interfaces.erase(i);break;}
  assert(!CheckDe25StandardComputerContract(bad).ok());
 }
 auto with_capture=st;with_capture.interfaces.push_back(capture.interfaces.back());
 assert(!CheckDe25StandardComputerContract(with_capture).ok());
 auto windowed=st;windowed.interfaces.push_back({"fes.fabric.de25-hps-window",1,0,true});
 assert(!CheckDe25StandardComputerContract(windowed).ok());
 // Standard window-capture cores (fes.spectrum) declare fes.memory.hps-ddr,
 // fes.fabric.de25-hps-window, and optional fes.capture.de25-native 1.0 on fes.computer 1.0.
 auto spec_cap=mister_test::De25SpectrumCaptureDescriptor();
 assert(CheckDe25StandardComputerContract(spec_cap).ok());
 assert(CheckCoreCompatibility(spec_cap,NativePlatform::de25_nano).ok());
 for(unsigned fault=0;fault<5;++fault) {
  auto bad=spec_cap;
  if(fault==0)bad.interfaces.back().required=true;
  if(fault==1)bad.interfaces.back().major=2;
  if(fault==2)bad.interfaces.back().minor=1;
  if(fault==3)bad.interfaces.push_back(bad.interfaces.back());
  if(fault==4){
   bad.interfaces.erase(bad.interfaces.end()-2); // capture without hps-window
   bad.interfaces.erase(bad.interfaces.end()-2); // nor hps-ddr
  }
  assert(!CheckDe25StandardComputerContract(bad).ok());
 }
 // The gamepad ports are the one shell interface a machine may leave out,
 // and a window machine may have them.
 auto padless=st;
 for(auto i=padless.interfaces.begin();i!=padless.interfaces.end();++i)
  if(i->id=="fes.gamepad.ports"){padless.interfaces.erase(i);break;}
 assert(CheckDe25StandardComputerContract(padless).ok());
 auto padded=d;padded.interfaces.push_back({"fes.gamepad.ports",1,0,true});
 assert(CheckDe25StandardComputerContract(padded).ok());
 auto renamed=d;renamed.core.id="community.pc386-clone";
 assert(CheckDe25StandardComputerContract(renamed).ok());
}

// The sealed map of a firmware-upload package: the shared fixtures, and maps
// whose bytes are sealed correctly but say something else.
void TestFirmwareUploadMapIsCheckedAgainstTheSealedPackage()
{
 using namespace mister::native;
 const std::string root="tests/fixtures/core-bundle-v3/";
 const std::string payload=ReadFile(root+"payloads/fes-fixture.rbf");
 auto open=[&](const std::string& manifest,const std::string& map,OpenedCorePackage* opened) {
  TempDirectory package;
  package.Add("manifest.toml",manifest);package.Add("core.rbf",payload);package.Add("rom-map.json",map);
  return OpenCorePackage(package.path,"",opened);
 };
 for(const int bytes:{1024,16384,32768,196608,262144,524288,1048576}) {
  const std::string name="valid-nano-upload-"+std::to_string(bytes);
  OpenedCorePackage opened;
  assert(open(ReadFile(root+"manifests/"+name+".toml"),ReadFile(root+"maps/"+name+".json"),&opened).ok());
  assert(opened.descriptor.format==3&&opened.descriptor.rom.role=="firmware"&&
   opened.descriptor.rom.source_size==static_cast<std::uint64_t>(bytes));
  assert(RecheckCorePackage(opened).ok()&&CheckFirmwareUploadMap(opened).ok());
 }
 for(const char* name:{"invalid-map-nano-upload-encoding","invalid-map-nano-upload-size",
   "invalid-map-nano-upload-address","invalid-map-nano-upload-device","valid-nano-4096","valid-basic"}) {
  OpenedCorePackage opened;
  assert(open(ReadFile(root+"manifests/"+std::string(name)+".toml"),
   ReadFile(root+"maps/"+std::string(name)+".json"),&opened).ok());
  if(CheckFirmwareUploadMap(opened).ok())fprintf(stderr,"%s map admitted\n",name);
  assert(CheckFirmwareUploadMap(opened).code==mister::ErrorCode::invalid_package);
 }
 const std::string manifest=ReadFile(root+"manifests/valid-nano-upload-16384.toml");
 const std::string good=ReadFile(root+"maps/valid-nano-upload-16384.json");
 auto sealed=[&](const std::string& map) {
  std::string text=manifest;
  const auto size=text.rfind("size = ");
  text.replace(size,text.find('\n',size)-size,"size = "+std::to_string(map.size()));
  const auto digest=text.rfind("sha256 = \"");
  text.replace(digest+10,64,MapDigest(map));
  return text;
 };
 auto changed=[&](const std::string& from,const std::string& to) {
  std::string map=good;const auto at=map.find(from);assert(at!=std::string::npos);
  map.replace(at,from.size(),to);return map;
 };
 const std::string variants[]={
  changed("\"format\":1","\"format\":true"),changed("\"format\":1","\"format\":2"),
  changed("\"format\":1","\"format\":1,\"format\":1"),changed("16384}","16384.0}"),
  changed("16384}","\"16384\"}"),changed("16384}","16384,\"blocks\":[]}"),
  changed("\"format\":1,",""),good+"{}",changed("gp-firmware-upload-v1","gp-firmware-upload-v2"),
  changed("e7bbf8fe","00000000"),std::string(1025,' ')+good,"null\n","[]\n"};
 for(const auto& map:variants) {
  OpenedCorePackage opened;
  assert(open(sealed(map),map,&opened).ok());
  if(CheckFirmwareUploadMap(opened).ok())fprintf(stderr,"map admitted: %s\n",map.c_str());
  assert(!CheckFirmwareUploadMap(opened).ok());
 }
 // The same bytes with other JSON spacing are the same map.
 OpenedCorePackage spaced;
 const std::string relaxed=changed("{\"format\":1,","{ \"format\" : 1 ,\n ");
 assert(open(sealed(relaxed),relaxed,&spaced).ok()&&CheckFirmwareUploadMap(spaced).ok());
}

void TestDe25StaticProfileRequiresOptionalVersionTwoSocket()
{
 using namespace mister;using namespace mister::native;
 auto d=mister_test::De25StandardDescriptor();
 d.format=5;d.target.programming_profile="de25-linux-static-computer-v1";
 d.interfaces.push_back({"fes.expansion.zx81-bus",2,0,false});
 if(!De25StaticEnabled()) {
  assert(!CheckDe25StandardComputerContract(d).ok());return;
 }
 assert(CheckDe25StandardComputerContract(d).ok());
 ContainedCoreDriver shared,contained,bram;
 CoreDriverRegistry registry(&shared,contained,&bram,NativePlatform::de25_nano);
 ProgrammingProfile profile;CoreDriver* driver=nullptr;
 assert(registry.Resolve(d,&profile,&driver).ok()&&
  profile==ProgrammingProfile::de25_linux_static_computer_v1&&driver==&shared);
 for(unsigned variant=0;variant<9;++variant) {
  auto bad=d;
  if(variant==0)bad.interfaces.pop_back();
  if(variant==1)bad.interfaces.back().major=1;
  if(variant==2)bad.interfaces.back().minor=1;
  if(variant==3)bad.interfaces.back().required=true;
  if(variant==4)bad.interfaces.back().id="fes.memory.hps-ddr";
  if(variant==5)bad.interfaces.back()=bad.interfaces.front();
  if(variant==6)bad.interfaces.push_back(bad.interfaces.back());
  if(variant==7)bad.interfaces.front().required=false;
  if(variant==8)bad.target.programming_profile="de25-linux-computer-v1";
  assert(!CheckDe25StandardComputerContract(bad).ok());
 }
}

void TestExplicitDe25ProfileAndDriverBinding()
{
	using namespace mister; using namespace mister::native;
	TempDirectory package;
	std::string manifest = ReadFile(std::string(kFixtures) + "/manifests/valid-basic.toml");
	auto replace = [&](const std::string& before, const std::string& after) {
		auto at = manifest.find(before); assert(at != std::string::npos);
		manifest.replace(at, before.size(), after);
	};
	replace("de10_nano", "de25_nano"); replace("5CSEBA6U23I7", "A5EB013BB23BE4SCS");
	replace("fes-gp-v1", "de25-hps-first-v1"); replace("fes.simple-game", "fes.computer");
	replace("fes.gamepad", "fes.keyboard.hid");
	manifest += "\n[[interfaces]]\nid = \"fes.media.zx81-tape\"\nmajor = 1\nminor = 0\nrequired = true\n";
	package.Add("manifest.toml", manifest);
	package.Add("core.rbf", ReadFile(std::string(kFixtures) + "/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened; assert(OpenCorePackage(package.path, "", &opened).ok());
	const auto& descriptor = opened.descriptor;
	assert(CheckCoreCompatibility(descriptor).code == ErrorCode::unsupported_target);
	assert(CheckCoreCompatibility(descriptor, NativePlatform::de25_nano).ok());
	ContainedCoreDriver gp, contained, de25;
	CoreDriverRegistry normal(&gp, contained, &de25);
	CoreDriverRegistry selected(&gp, contained, &de25, NativePlatform::de25_nano);
	CoreDriverRegistry missing(&gp, contained, nullptr, NativePlatform::de25_nano);
	ProgrammingProfile profile; CoreDriver* driver = &gp;
	assert(!normal.Resolve(descriptor, &profile, &driver).ok() && driver == nullptr);
	assert(selected.Resolve(descriptor, &profile, &driver).ok());
	assert(profile == ProgrammingProfile::de25_hps_first_v1 && driver == &de25);
	assert(!missing.Resolve(descriptor, &profile, &driver).ok() && driver == nullptr);
	assert(!normal.Resolve(ProgrammingProfile::de25_hps_first_v1));
	assert(!selected.Resolve(ProgrammingProfile::fes_gp_v1));
	assert(!selected.Resolve(ProgrammingProfile::development_contained_v1));
	for (unsigned variant = 0; variant < 11; ++variant) {
		auto bad = descriptor;
		if (variant == 0) bad.target.device = "A5EB013BB23BE4R1";
		if (variant == 1) bad.target.platform = "de10_nano";
		if (variant == 2) bad.target.programming_profile = "fes-gp-v1";
		if (variant == 3) bad.target.programming_profile = "development-contained-v1";
		if (variant == 4) bad.abi.minor = 1;
		if (variant == 5) bad.interfaces[0].required = false;
		if (variant == 6) bad.interfaces.push_back({"fes.memory.hps-ddr", 1, 0, true});
		if (variant == 7) bad.interfaces[1] = bad.interfaces[0];
		if (variant == 8) bad.build.id.assign(32, '0');
		if (variant == 9) bad.format = 3;
		if (variant == 10) bad.core.system = "legacy";
		driver = &de25;
		assert(!selected.Resolve(bad, &profile, &driver).ok() && driver == nullptr);
	}
	assert(!CheckCoreCompatibility(descriptor, static_cast<NativePlatform>(255)).ok());
}

void TestStaticPackageSharedStructuralCorpus()
{
 const std::string root = "tests/fixtures/core-bundle-v5/";
 const char* names[] = {"valid-basic", "invalid-platform", "invalid-device", "invalid-profile", "invalid-filename", "invalid-default-id", "invalid-float-id", "invalid-float-size", "invalid-empty-size", "invalid-size-binding", "invalid-hash-binding", "invalid-zero-controller", "invalid-zero-root", "invalid-zero-interface", "invalid-zero-clock", "invalid-zero-pof", "invalid-unknown-field", "invalid-mixed-rom", "invalid-missing-static"};
 std::string identity = ReadFile(root + "identities/valid-basic.sha256");
 assert(identity.size() == 65 && identity.back() == '\n'); identity.pop_back();
 for (const auto* name : names) {
  TempDirectory package;
  package.Add("manifest.toml", ReadFile(root + "manifests/" + name + ".toml"));
  package.Add("core.rbf", ReadFile(root + "payloads/base.rbf"));
  package.Add("persona.rbf", ReadFile(root + "payloads/persona.rbf"));
  mister::native::OpenedCorePackage opened;
  const bool valid = std::string(name) == "valid-basic";
  const auto result = mister::native::OpenCorePackage(package.path, valid ? identity : "", &opened);
  if (result.ok() != valid) fprintf(stderr, "static fixture %s: %s\n", name, result.message.c_str());
  assert(result.ok() == valid);
  if (valid) {
   assert(opened.package_id == identity && opened.persona.size() == opened.descriptor.static_expansion.size);
   assert(mister::native::RecheckCorePackage(opened).ok());
   // This structural two-interface fixture is insufficient for the exact
   // standard-computer contract even in a qualification build.
   assert(mister::native::CheckCoreCompatibility(opened.descriptor, mister::native::NativePlatform::de25_nano).code ==
    (mister::native::De25StaticEnabled() ? mister::ErrorCode::unsupported_abi : mister::ErrorCode::unsupported_programming_profile));
   const int fd = open((package.path + "/persona.rbf").c_str(), O_WRONLY);
   assert(fd >= 0); const char changed = 'x'; assert(pwrite(fd, &changed, 1, 0) == 1); assert(close(fd) == 0);
   assert(!mister::native::RecheckCorePackage(opened).ok());
  }
 }
}

} // namespace

void TestFesCoreV2ContractCompatibility()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	auto make_de25 = []() {
		CoreDescriptor d;
		d.format = 6;
		d.core.id = "fes.pilot";
		d.target.platform = kDe25NanoProgrammingPlatform;
		d.target.device = kDe25NanoProgrammingDevice;
		d.target.programming_profile = "de25-core-v2";
		d.abi = {FesCoreABIID, FesCoreABIMajor, FesCoreABIMinor};
		d.build.id = "0123456789abcdef0011223344556677";
		d.has_media = true;
		mister::CoreMediaSlot cart;
		cart.id = "cart";
		cart.kind = "cartridge";
		cart.transport = "rom-load";
		cart.target_index = 0;
		cart.required = true;
		mister::CoreMediaSlot disk;
		disk.id = "disk";
		disk.kind = "disk";
		disk.transport = "removable";
		disk.target_index = 1;
		disk.hot_swap = true;
		disk.writable = true;
		d.media.slots = {cart, disk};
		d.interfaces = {
			{FesCoreInterfaceVideoScanoutID, 1, 0, true},
			{FesCoreInterfaceVideoOverlayID, 1, 0, true},
			{"fes.fabric.video.display-plane", 1, 0, true},
			{"fes.fabric.de25-scanout", 1, 3, true},
			{FesCoreInterfaceAudioPcmS16Stereo48kID, 1, 0, true},
			{FesCoreInterfaceInputGamepadID, 1, 0, true},
			{FesCoreInterfaceStorageRomLoadID, 1, 0, true},
			{FesCoreInterfaceStorageRemovableID, 1, 0, true},
		};
		return d;
	};
	CoreDescriptor ok = make_de25();
	assert(CheckCoreCompatibility(ok, NativePlatform::de25_nano).ok());
	CoreDescriptor bad_video = make_de25();
	bad_video.interfaces.erase(bad_video.interfaces.begin());
	assert(!CheckCoreCompatibility(bad_video, NativePlatform::de25_nano).ok());
	CoreDescriptor bad_blit = make_de25();
	bad_blit.interfaces.erase(bad_blit.interfaces.begin() + 1);
	bad_blit.interfaces.push_back({FesCoreInterfaceVideoBlitterID, 1, 0, true});
	assert(!CheckCoreCompatibility(bad_blit, NativePlatform::de25_nano).ok());
	CoreDescriptor bad_coll = make_de25();
	bad_coll.has_firmware = true;
	mister::CoreFirmwareSlot fw;
	fw.id = "bios";
	fw.delivery = "rom-load";
	mister::CoreFirmwareFile f;
	f.role = "bios";
	f.target_index = 0;
	fw.files.push_back(f);
	bad_coll.firmware.slots.push_back(fw);
	assert(!CheckCoreCompatibility(bad_coll, NativePlatform::de25_nano).ok());
	CoreDescriptor bad_stor = make_de25();
	bad_stor.interfaces.pop_back();
	assert(!CheckCoreCompatibility(bad_stor, NativePlatform::de25_nano).ok());
	CoreDescriptor de10 = make_de25();
	de10.target.platform = kDe10NanoProgrammingPlatform;
	de10.target.device = kDe10NanoProgrammingDevice;
	de10.target.programming_profile = "fes-gp-v1";
	de10.interfaces = {
		{FesCoreInterfaceVideoScanoutID, 1, 0, true},
		{FesCoreInterfaceVideoOverlayID, 1, 0, true},
		{FesCoreInterfaceMemoryHpsDdrID, 1, 0, true},
		{"fes.fabric.video.display-plane", 1, 0, true},
		{FesCoreInterfaceStorageRomLoadID, 1, 0, true},
		{FesCoreInterfaceStorageRemovableID, 1, 0, true},
	};
	assert(CheckCoreCompatibility(de10, NativePlatform::de10_nano).ok());
}

int main()
{
	{
		mister::CoreDescriptor trial;
		trial.format = 2;
		trial.core.id = "mister.megadrive";
		trial.target = {"de10_nano", "5CSEBA6U23I7", "mister-megadrive-v1"};
		trial.abi = {"fes.application", 1, 0};
		trial.payload.size = 4296864;
		trial.payload.sha256 = "0cd43ea2c96e726999f04924713ca090ae73829f3ab08109c6b552cebeba0839";
		for (const auto* id : {"fes.audio.pcm-s16-stereo-48k", "fes.gamepad", "fes.media.blob", "fes.video.fixed-720p60"})
			trial.interfaces.push_back({id, 1, 0, true});
		assert(mister::native::CheckCoreCompatibility(trial).ok());
		trial.interfaces.push_back({"fes.media.blob-stream", 1, 0, true});
		assert(mister::native::CheckCoreCompatibility(trial).ok());
		assert(!mister::native::CheckCoreCompatibility(trial, mister::native::NativePlatform::de25_nano).ok());
		trial.payload.sha256[0] = '1';
		assert(!mister::native::CheckCoreCompatibility(trial).ok());
	}

 TestStaticPackageSharedStructuralCorpus();
	TestExplicitDe25ProfileAndDriverBinding();
 TestDe25StandardProfileBindsSharedDriverAndRejectsOtherMemory();
 TestDe25StaticProfileRequiresOptionalVersionTwoSocket();
	TestDe25StandardProfileAdmitsSpectrumModelsAtariStC64AndPcxt();
	TestDe25StandardProfileAdmitsRamtestWithoutMemoryAuthority();
	TestDe25StandardProfileAdmitsPc386Contract();
 TestFirmwareUploadMapIsCheckedAgainstTheSealedPackage();
	TestNanoHeldROMInspectionDoesNotGrantCompatibility();
	TestComputerCompatibilityComposesRecognizedInterfaces();
	TestComputerFirmwarePackageAdmission();
	TestSharedFormat4TwoSourceFixture();
	TestSharedFormat3IdentityAndManifestFixtures();
	TestFormat3IdentityAndRetainedMap();
	TestLinkedCartridgeRejectsResetHeldMediaContracts();
	TestVideoSocketCompatibility();
	TestApplicationCompatibilityComposesInterfaces();
	TestApplicationSessionDisplayCompatibility();
	TestSha256StandardVectorsAndStreaming();
	TestAllSharedFixturesAndExactIdentity();
	TestDescriptorFieldsAndCompatibilityAreSeparate();
	TestSimpleComputerCompatibilityRequiresKeyboardVideoAndMedia();
	TestDirectoryAdmissionAndRetainedPayload();
	TestExpectedIdentityAndParserExceptions();
	TestRepositoryMatchesSharedRfc3986Contract();
	TestCoreSystemPresenceIsValidatedAndFesGpRequiresOmission();
	TestOptionalSourceProvenance();
	TestFormat6DeclarativeSlots();
	TestFesCoreV2ContractCompatibility();
	{
		mister::native::ProgrammingProfile parsed_profile{};
		assert(mister::native::ParseProgrammingProfile("de25-core-v2", &parsed_profile).ok());
		assert(parsed_profile == mister::native::ProgrammingProfile::de25_core);
		mister::native::ContainedCoreDriver contained;
		mister::native::ContainedCoreDriver fake_gp;
		mister::native::CoreDriverRegistry registry(&fake_gp, contained, nullptr, mister::native::NativePlatform::de25_nano);
		assert(registry.Resolve(mister::native::ProgrammingProfile::de25_core) == &fake_gp);
	}
	TestMissingOrNonTableCoreIsRejectedWithoutChangingResult();
	puts("core_package_test: all groups passed");
	return 0;
}
