// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/mpu401_tsf.hpp"

#include <cassert>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <iostream>
#include <string>
#include <sys/stat.h>
#include <unistd.h>
#include <vector>

using namespace mister::native;

namespace {

void PushU16(std::vector<std::uint8_t>& out, std::uint16_t v)
{
	out.push_back(static_cast<std::uint8_t>(v & 0xffu));
	out.push_back(static_cast<std::uint8_t>((v >> 8) & 0xffu));
}

void PushU32(std::vector<std::uint8_t>& out, std::uint32_t v)
{
	out.push_back(static_cast<std::uint8_t>(v & 0xffu));
	out.push_back(static_cast<std::uint8_t>((v >> 8) & 0xffu));
	out.push_back(static_cast<std::uint8_t>((v >> 16) & 0xffu));
	out.push_back(static_cast<std::uint8_t>((v >> 24) & 0xffu));
}

void PushFourCC(std::vector<std::uint8_t>& out, const char tag[4])
{
	out.insert(out.end(), tag, tag + 4);
}

void PushChunk(std::vector<std::uint8_t>& out, const char tag[4], const std::vector<std::uint8_t>& body)
{
	PushFourCC(out, tag);
	PushU32(out, static_cast<std::uint32_t>(body.size()));
	out.insert(out.end(), body.begin(), body.end());
	if (body.size() & 1u) {
		out.push_back(0);
	}
}

void PushList(std::vector<std::uint8_t>& out, const char type[4], const std::vector<std::uint8_t>& payload)
{
	std::vector<std::uint8_t> body;
	PushFourCC(body, type);
	body.insert(body.end(), payload.begin(), payload.end());
	PushChunk(out, "LIST", body);
}

void PushFixedName(std::vector<std::uint8_t>& out, const char* name)
{
	char buf[20] = {};
	std::strncpy(buf, name, 19);
	out.insert(out.end(), buf, buf + 20);
}

void PushBag(std::vector<std::uint8_t>& out, std::uint16_t gen_ndx, std::uint16_t mod_ndx = 0)
{
	PushU16(out, gen_ndx);
	PushU16(out, mod_ndx);
}

void PushGen(std::vector<std::uint8_t>& out, std::uint16_t oper, std::uint16_t amount)
{
	PushU16(out, oper);
	PushU16(out, amount);
}

// Builds a minimal valid SF2 (RIFF/sfbk) with:
//   - bank 0, preset 0 ("Sine"): plays a looped 440 Hz sine wave
//   - bank 128, preset 0 ("Drums"): plays the same looped sine wave at higher pitch
std::vector<std::uint8_t> BuildMinimalSf2()
{
	constexpr std::uint32_t kSampleRate = 48000;
	constexpr std::uint32_t kFrames = 240; // ~200 Hz cycle
	constexpr std::uint32_t kTail = 46;

	// sdta / smpl
	std::vector<std::uint8_t> smpl;
	for (std::uint32_t i = 0; i < kFrames; ++i) {
		const double phase = 2.0 * 3.14159265358979323846 * static_cast<double>(i) / static_cast<double>(kFrames);
		const auto s = static_cast<std::int16_t>(std::sin(phase) * 20000.0);
		PushU16(smpl, static_cast<std::uint16_t>(s));
	}
	for (std::uint32_t i = 0; i < kTail; ++i) {
		PushU16(smpl, 0);
	}
	std::vector<std::uint8_t> sdta_payload;
	PushChunk(sdta_payload, "smpl", smpl);

	// INFO
	std::vector<std::uint8_t> ifil;
	PushU16(ifil, 2);
	PushU16(ifil, 1);
	std::vector<std::uint8_t> info_payload;
	PushChunk(info_payload, "ifil", ifil);
	std::vector<std::uint8_t> isng = {'E', 'M', 'U', '8', '0', '0', '0', 0};
	PushChunk(info_payload, "isng", isng);
	std::vector<std::uint8_t> inam = {'T', 'e', 's', 't', 'S', 'F', '2', 0};
	PushChunk(info_payload, "INAM", inam);

	// pdta
	// 2 presets + EOP
	std::vector<std::uint8_t> phdr;
	PushFixedName(phdr, "Sine");
	PushU16(phdr, 0); PushU16(phdr, 0); PushU16(phdr, 0); PushU32(phdr, 0); PushU32(phdr, 0); PushU32(phdr, 0);
	PushFixedName(phdr, "Drums");
	PushU16(phdr, 0); PushU16(phdr, 128); PushU16(phdr, 1); PushU32(phdr, 0); PushU32(phdr, 0); PushU32(phdr, 0);
	PushFixedName(phdr, "EOP");
	PushU16(phdr, 0); PushU16(phdr, 0); PushU16(phdr, 2); PushU32(phdr, 0); PushU32(phdr, 0); PushU32(phdr, 0);

	std::vector<std::uint8_t> pbag;
	PushBag(pbag, 0);
	PushBag(pbag, 1);
	PushBag(pbag, 2);

	std::vector<std::uint8_t> pmod(10, 0);

	// pgen: oper 41 = instrument
	std::vector<std::uint8_t> pgen;
	PushGen(pgen, 41, 0);
	PushGen(pgen, 41, 0);
	PushGen(pgen, 0, 0);

	// inst: 1 instrument + EOI
	std::vector<std::uint8_t> inst;
	PushFixedName(inst, "SineInst");
	PushU16(inst, 0);
	PushFixedName(inst, "EOI");
	PushU16(inst, 1);

	std::vector<std::uint8_t> ibag;
	PushBag(ibag, 0);
	PushBag(ibag, 3);

	std::vector<std::uint8_t> imod(10, 0);

	// igen: oper 54=sampleModes(1=loop), oper 38=releaseVolEnv(-6000 timecents ~31ms), oper 53=sampleID(0)
	std::vector<std::uint8_t> igen;
	PushGen(igen, 54, 1);
	PushGen(igen, 38, static_cast<std::uint16_t>(-6000));
	PushGen(igen, 53, 0);
	PushGen(igen, 0, 0);

	// shdr: 1 sample + EOS
	std::vector<std::uint8_t> shdr;
	PushFixedName(shdr, "SineWave");
	PushU32(shdr, 0);           // start
	PushU32(shdr, kFrames);     // end
	PushU32(shdr, 0);           // startLoop
	PushU32(shdr, kFrames);     // endLoop
	PushU32(shdr, kSampleRate); // sampleRate
	shdr.push_back(57);         // originalPitch (A3 ~220 Hz)
	shdr.push_back(0);          // pitchCorrection
	PushU16(shdr, 0);           // sampleLink
	PushU16(shdr, 1);           // sampleType (monoSample)
	// EOS
	shdr.resize(shdr.size() + 46, 0);
	std::memcpy(shdr.data() + shdr.size() - 46, "EOS", 3);

	std::vector<std::uint8_t> pdta_payload;
	PushChunk(pdta_payload, "phdr", phdr);
	PushChunk(pdta_payload, "pbag", pbag);
	PushChunk(pdta_payload, "pmod", pmod);
	PushChunk(pdta_payload, "pgen", pgen);
	PushChunk(pdta_payload, "inst", inst);
	PushChunk(pdta_payload, "ibag", ibag);
	PushChunk(pdta_payload, "imod", imod);
	PushChunk(pdta_payload, "igen", igen);
	PushChunk(pdta_payload, "shdr", shdr);

	std::vector<std::uint8_t> sfbk_payload;
	PushFourCC(sfbk_payload, "sfbk");
	PushList(sfbk_payload, "INFO", info_payload);
	PushList(sfbk_payload, "sdta", sdta_payload);
	PushList(sfbk_payload, "pdta", pdta_payload);

	std::vector<std::uint8_t> riff;
	PushChunk(riff, "RIFF", sfbk_payload);
	return riff;
}

int MaxAbs(const std::vector<std::int16_t>& pcm)
{
	int peak = 0;
	for (std::int16_t s : pcm) {
		const int v = std::abs(static_cast<int>(s));
		if (v > peak) peak = v;
	}
	return peak;
}

void SendBytes(Mpu401Sink& sink, const std::vector<std::uint8_t>& bytes)
{
	for (std::uint8_t b : bytes) {
		Mpu401TxEvent ev;
		ev.byte = b;
		sink.OnMidiTx(ev);
	}
}

void TestInvalidInputs()
{
	std::string err;
	assert(!TsfMpu401Sink::LoadFromMemory(nullptr, 0, &err));
	const std::uint8_t bad[] = {'R', 'I', 'F', 'F', 0, 0, 0, 0, 'W', 'A', 'V', 'E'};
	assert(!TsfMpu401Sink::LoadFromMemory(bad, sizeof(bad), &err));
	assert(!TsfMpu401Sink::LoadFromFile("/definitely-missing-soundfont.sf2", &err));
}

void TestSynthMidiAndRender()
{
	const auto sf2 = BuildMinimalSf2();
	std::string err;
	auto sink = TsfMpu401Sink::LoadFromMemory(sf2.data(), sf2.size(), &err);
	assert(sink != nullptr);
	assert(sink->HasAudio());

	// Silence before any Note On.
	std::vector<std::int16_t> pcm(1024 * 2, 0);
	assert(sink->RenderPcm(pcm.data(), 1024) == 1024);
	assert(MaxAbs(pcm) == 0);

	// GM System On SysEx + Program Change 0 + Note On ch 0 with interleaved real-time clock (0xF8).
	SendBytes(*sink, {0xf0, 0x7e, 0x7f, 0x09, 0x01, 0xf7});
	SendBytes(*sink, {0xc0, 0x00});
	SendBytes(*sink, {0x90, 69, 0xf8, 120}); // A4 with real-time clock inside
	assert(sink->RenderPcm(pcm.data(), 1024) == 1024);
	const int on_peak = MaxAbs(pcm);
	assert(on_peak > 500);

	// Pitch bend up (no crash, still sounding) + running status Note On velocity 0 (= Note Off).
	SendBytes(*sink, {0xe0, 0x00, 0x60});
	assert(sink->RenderPcm(pcm.data(), 1024) == 1024);
	assert(MaxAbs(pcm) > 500);

	SendBytes(*sink, {0x90, 69, 0x00});
	// Render past release tail (~176 ms = ~8500 frames) and verify decay to silence.
	for (int i = 0; i < 16; ++i) {
		assert(sink->RenderPcm(pcm.data(), 1024) == 1024);
	}
	assert(MaxAbs(pcm) == 0);

	// Channel 10 (index 9) drum kit test.
	SendBytes(*sink, {0xc9, 0x00, 0x99, 36, 110});
	assert(sink->RenderPcm(pcm.data(), 1024) == 1024);
	assert(MaxAbs(pcm) > 500);

	// Reset triggers TinySoundFont's click-free quick fade-out; the next block is silent.
	sink->Reset();
	assert(sink->RenderPcm(pcm.data(), 1024) == 1024);
	assert(sink->RenderPcm(pcm.data(), 1024) == 1024);
	assert(MaxAbs(pcm) == 0);
}

void TestFileLoadAndDiscovery()
{
	char tmpl[] = "/tmp/fes-sf2-test-XXXXXX";
	char* dir = mkdtemp(tmpl);
	assert(dir != nullptr);
	const std::string base = dir;
	const auto sf2 = BuildMinimalSf2();

	const std::string alpha = base + "/a_first.sf2";
	const std::string beta = base + "/b_second.SF2";
	const std::string preferred = base + "/default.sf2";

	auto write_file = [&](const std::string& path) {
		std::FILE* fp = std::fopen(path.c_str(), "wb");
		assert(fp != nullptr);
		assert(std::fwrite(sf2.data(), 1, sf2.size(), fp) == sf2.size());
		std::fclose(fp);
	};

	assert(TsfMpu401Sink::DiscoverDefaultSoundFont(base).empty());
	write_file(beta);
	write_file(alpha);
	assert(TsfMpu401Sink::DiscoverDefaultSoundFont(base) == alpha);
	write_file(preferred);
	assert(TsfMpu401Sink::DiscoverDefaultSoundFont(base) == preferred);

	std::string err;
	auto sink = TsfMpu401Sink::LoadFromFile(preferred, &err);
	assert(sink != nullptr);
	assert(sink->source_path() == preferred);

	std::remove(alpha.c_str());
	std::remove(beta.c_str());
	std::remove(preferred.c_str());
	rmdir(base.c_str());
}

} // namespace

int main()
{
	TestInvalidInputs();
	TestSynthMidiAndRender();
	TestFileLoadAndDiscovery();
	std::cout << "mpu401_tsf_test PASS\n";
	return 0;
}
