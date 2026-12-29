// SPDX-License-Identifier: GPL-3.0-or-later

package mpu401

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func pushU16(out *[]byte, v uint16) {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], v)
	*out = append(*out, b[:]...)
}

func pushU32(out *[]byte, v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	*out = append(*out, b[:]...)
}

func pushChunk(out *[]byte, tag string, body []byte) {
	*out = append(*out, tag...)
	pushU32(out, uint32(len(body)))
	*out = append(*out, body...)
	if len(body)&1 != 0 {
		*out = append(*out, 0)
	}
}

func pushList(out *[]byte, listType string, payload []byte) {
	body := make([]byte, 0, 4+len(payload))
	body = append(body, listType...)
	body = append(body, payload...)
	pushChunk(out, "LIST", body)
}

func pushFixedName(out *[]byte, name string) {
	var buf [20]byte
	copy(buf[:], name)
	*out = append(*out, buf[:]...)
}

func pushBag(out *[]byte, genNdx uint16) {
	pushU16(out, genNdx)
	pushU16(out, 0)
}

func pushGen(out *[]byte, oper, amount uint16) {
	pushU16(out, oper)
	pushU16(out, amount)
}

// buildMinimalSF2 constructs a valid RIFF/sfbk matching mpu401_tsf_test.cpp:
// bank 0 preset 0 ("Sine") and bank 128 preset 0 ("Drums").
func buildMinimalSF2() []byte {
	const (
		sampleRate = 48000
		frames     = 240
		tail       = 46
	)
	var smpl []byte
	for i := 0; i < frames; i++ {
		phase := 2.0 * math.Pi * float64(i) / float64(frames)
		s := int16(math.Sin(phase) * 20000.0)
		pushU16(&smpl, uint16(s))
	}
	for i := 0; i < tail; i++ {
		pushU16(&smpl, 0)
	}
	var sdta []byte
	pushChunk(&sdta, "smpl", smpl)

	var ifil []byte
	pushU16(&ifil, 2)
	pushU16(&ifil, 1)
	var info []byte
	pushChunk(&info, "ifil", ifil)
	pushChunk(&info, "isng", []byte("EMU8000\x00"))
	pushChunk(&info, "INAM", []byte("TestSF2\x00"))

	var phdr []byte
	pushFixedName(&phdr, "Sine")
	pushU16(&phdr, 0)
	pushU16(&phdr, 0)
	pushU16(&phdr, 0)
	pushU32(&phdr, 0)
	pushU32(&phdr, 0)
	pushU32(&phdr, 0)

	pushFixedName(&phdr, "Drums")
	pushU16(&phdr, 0)
	pushU16(&phdr, 128)
	pushU16(&phdr, 1)
	pushU32(&phdr, 0)
	pushU32(&phdr, 0)
	pushU32(&phdr, 0)

	pushFixedName(&phdr, "EOP")
	pushU16(&phdr, 0)
	pushU16(&phdr, 0)
	pushU16(&phdr, 2)
	pushU32(&phdr, 0)
	pushU32(&phdr, 0)
	pushU32(&phdr, 0)

	var pbag []byte
	pushBag(&pbag, 0)
	pushBag(&pbag, 1)
	pushBag(&pbag, 2)
	pmod := make([]byte, 10)

	var pgen []byte
	pushGen(&pgen, genInstrument, 0)
	pushGen(&pgen, genInstrument, 0)
	pushGen(&pgen, 0, 0)

	var inst []byte
	pushFixedName(&inst, "SineInst")
	pushU16(&inst, 0)
	pushFixedName(&inst, "EOI")
	pushU16(&inst, 1)

	var ibag []byte
	pushBag(&ibag, 0)
	pushBag(&ibag, 4)
	imod := make([]byte, 10)

	var igen []byte
	pushGen(&igen, genSampleModes, 1)
	relTC := int16(-6000)
	pushGen(&igen, genReleaseVolEnv, uint16(relTC)) // ~31 ms
	pushGen(&igen, genExclusiveClass, 1)
	pushGen(&igen, genSampleID, 0)
	pushGen(&igen, 0, 0)

	var shdr []byte
	pushFixedName(&shdr, "SineWave")
	pushU32(&shdr, 0)
	pushU32(&shdr, frames)
	pushU32(&shdr, 0)
	pushU32(&shdr, frames)
	pushU32(&shdr, sampleRate)
	shdr = append(shdr, 60, 0) // originalPitch, pitchCorrection
	pushU16(&shdr, 0)          // sampleLink
	pushU16(&shdr, 1)          // monoSample

	pushFixedName(&shdr, "EOS")
	shdr = append(shdr, make([]byte, 26)...)

	var pdta []byte
	pushChunk(&pdta, "phdr", phdr)
	pushChunk(&pdta, "pbag", pbag)
	pushChunk(&pdta, "pmod", pmod)
	pushChunk(&pdta, "pgen", pgen)
	pushChunk(&pdta, "inst", inst)
	pushChunk(&pdta, "ibag", ibag)
	pushChunk(&pdta, "imod", imod)
	pushChunk(&pdta, "igen", igen)
	pushChunk(&pdta, "shdr", shdr)

	var sfbk []byte
	sfbk = append(sfbk, "sfbk"...)
	pushList(&sfbk, "INFO", info)
	pushList(&sfbk, "sdta", sdta)
	pushList(&sfbk, "pdta", pdta)

	var riff []byte
	riff = append(riff, "RIFF"...)
	pushU32(&riff, uint32(len(sfbk)))
	riff = append(riff, sfbk...)
	return riff
}

func peakAbs(pcm []int16) int {
	peak := 0
	for _, s := range pcm {
		v := int(s)
		if v < 0 {
			v = -v
		}
		if v > peak {
			peak = v
		}
	}
	return peak
}

func sendBytes(s *SynthSink, data ...byte) {
	for _, b := range data {
		s.OnMidiTx(TxEvent{Byte: b})
	}
}

func TestSF2ValidationAndMalformedInputs(t *testing.T) {
	sf2 := buildMinimalSF2()
	if !ValidateHeader(sf2) {
		t.Fatal("expected valid RIFF/sfbk header")
	}
	if ValidateHeader([]byte("RIFF\x00\x00\x00\x00WAVE")) {
		t.Fatal("WAVE must not validate as sfbk")
	}
	if ValidateHeader(sf2[:8]) {
		t.Fatal("short buffer must not validate")
	}

	// Oversized sample pool limit rejected cleanly.
	if _, err := LoadFromReader(bytes.NewReader(sf2), int64(len(sf2)), 16); err == nil {
		t.Fatal("expected ErrSoundFontTooLarge")
	}
	// Truncated inputs must return errors without panicking.
	for _, cut := range []int{0, 4, 12, 32, len(sf2) / 2, len(sf2) - 4} {
		if _, err := LoadFromBytes(sf2[:cut]); err == nil {
			t.Fatalf("expected error for truncated SF2 len=%d", cut)
		}
	}
	sf, err := LoadFromBytes(sf2)
	if err != nil {
		t.Fatalf("LoadFromBytes: %v", err)
	}
	if sf.PresetCount() != 2 || sf.SampleCount() == 0 {
		t.Fatalf("unexpected preset/sample counts: %d/%d", sf.PresetCount(), sf.SampleCount())
	}
}

func TestSynthMidiPlaybackControlsAndResets(t *testing.T) {
	sf, err := LoadFromBytes(buildMinimalSF2())
	if err != nil {
		t.Fatal(err)
	}
	sink := NewSynthSink(sf)
	if !sink.HasAudio() {
		t.Fatal("expected HasAudio() == true")
	}

	// Silent before Note On.
	pcm := make([]int16, 512*2)
	sink.RenderPcm(pcm)
	if p := peakAbs(pcm); p != 0 {
		t.Fatalf("expected silence before Note On, peak=%d", p)
	}

	// Note On with interleaved Real-Time clock (0xF8) + running status.
	sendBytes(sink, 0x90, 0xf8, 60, 100)
	sink.RenderPcm(pcm)
	if p := peakAbs(pcm); p < 500 {
		t.Fatalf("expected audible Note On PCM, peak=%d", p)
	}

	// Note Off via running status vel=0 decays to silence.
	sendBytes(sink, 60, 0)
	for i := 0; i < 10; i++ {
		sink.RenderPcm(pcm)
	}
	if p := peakAbs(pcm); p != 0 {
		t.Fatalf("expected silence after release, peak=%d", p)
	}

	// Channel 10 drum bank 128 plays audio.
	sendBytes(sink, 0x99, 36, 120)
	sink.RenderPcm(pcm)
	if p := peakAbs(pcm); p < 500 {
		t.Fatalf("expected audible drum PCM on ch 9, peak=%d", p)
	}

	// Pan hard left (CC 10 = 0) produces stronger L than R.
	sendBytes(sink, 0xb9, 10, 0)
	sink.RenderPcm(pcm)
	var sumL, sumR int64
	for i := 0; i < len(pcm); i += 2 {
		l, r := int64(pcm[i]), int64(pcm[i+1])
		if l < 0 {
			l = -l
		}
		if r < 0 {
			r = -r
		}
		sumL += l
		sumR += r
	}
	if sumL == 0 || sumR > sumL/10 {
		t.Fatalf("expected hard-left pan, sumL=%d sumR=%d", sumL, sumR)
	}

	// GM, GS, and XG SysEx resets silence active voices.
	for _, sysex := range [][]byte{gmResetSysEx[:], gsResetSysEx[:], xgResetSysEx[:]} {
		sendBytes(sink, 0x90, 64, 110)
		if sink.ActiveVoices() == 0 {
			t.Fatal("expected active voice before SysEx reset")
		}
		sendBytes(sink, sysex...)
		if sink.ActiveVoices() != 0 {
			t.Fatalf("expected 0 active voices after SysEx reset %x", sysex)
		}
	}

	// Sustain pedal holds note until released.
	sendBytes(sink, 0xb0, 64, 127, 0x90, 60, 100, 0x80, 60, 0)
	sink.RenderPcm(pcm)
	if sink.ActiveVoices() == 0 {
		t.Fatal("expected sustain pedal to hold voice")
	}
	sendBytes(sink, 0xb0, 64, 0)
	for i := 0; i < 10; i++ {
		sink.RenderPcm(pcm)
	}
	if sink.ActiveVoices() != 0 {
		t.Fatal("expected voice released after sustain pedal up")
	}

	// Exclusive class chokes previous voice on same channel.
	sendBytes(sink, 0x90, 60, 100, 0x90, 62, 100)
	if got := sink.ActiveVoices(); got != 1 {
		t.Fatalf("exclusive class should leave 1 voice, got %d", got)
	}

	// Voice stealing caps at DefaultMaxVoices (even when exclusiveClass is 0).
	sfNoExcl := buildMinimalSF2()
	sf2NoExcl, err := LoadFromBytes(sfNoExcl)
	if err != nil {
		t.Fatal(err)
	}
	for p := range sf2NoExcl.presets {
		for z := range sf2NoExcl.presets[p].zones {
			sf2NoExcl.presets[p].zones[z].exclusiveClass = 0
		}
	}
	s2 := NewSynthSink(sf2NoExcl)
	for i := 0; i < DefaultMaxVoices+16; i++ {
		sendBytes(s2, 0x90, byte(30+i), 100)
	}
	if got := s2.ActiveVoices(); got != DefaultMaxVoices {
		t.Fatalf("active voices = %d want cap %d", got, DefaultMaxVoices)
	}

	// CC 120 All Sound Off silences immediately.
	sendBytes(s2, 0xb0, 120, 0)
	if got := s2.ActiveVoices(); got != 0 {
		t.Fatalf("expected 0 voices after CC 120, got %d", got)
	}

	// Verify Pitch Bend updates active voice phaseStep.
	sendBytes(s2, 0x90, 60, 100)
	baseStep := s2.voices[0].phaseStep
	sendBytes(s2, 0xe0, 0x00, 0x7f) // max upward bend
	if s2.voices[0].phaseStep <= baseStep {
		t.Fatalf("expected pitch bend up to raise phaseStep: before=%v after=%v", baseStep, s2.voices[0].phaseStep)
	}
	// CC 121 resets pitch wheel to center.
	sendBytes(s2, 0xb0, 121, 0)
	if s2.channels[0].pitchWheel != 8192 {
		t.Fatalf("expected pitchWheel reset to 8192, got %d", s2.channels[0].pitchWheel)
	}
	// CC 123 All Notes Off releases held voices.
	sendBytes(s2, 0xb0, 123, 0)
	for i := 0; i < 10; i++ {
		s2.RenderPcm(pcm)
	}
	if s2.ActiveVoices() != 0 {
		t.Fatalf("expected 0 voices after CC 123 decay, got %d", s2.ActiveVoices())
	}

	// Zero-alloc check for RenderPcm.
	sendBytes(s2, 0x90, 60, 100)
	allocs := testing.AllocsPerRun(50, func() {
		s2.RenderPcm(pcm)
	})
	if allocs != 0 {
		t.Fatalf("RenderPcm allocated %v times per run, want 0", allocs)
	}
}

func TestSF2PresetLocalOverridesGlobalAndOverlappingNotes(t *testing.T) {
	// 1. Preset local generator overrides global generator (12 overridden by 7, not 19).
	const frames = 240
	var smpl []byte
	for i := 0; i < frames+46; i++ {
		pushU16(&smpl, uint16(int16(1000)))
	}
	var sdta []byte
	pushChunk(&sdta, "smpl", smpl)

	var phdr []byte
	pushFixedName(&phdr, "Override")
	pushU16(&phdr, 0)
	pushU16(&phdr, 0)
	pushU16(&phdr, 0)
	pushU32(&phdr, 0)
	pushU32(&phdr, 0)
	pushU32(&phdr, 0)
	pushFixedName(&phdr, "EOP")
	pushU16(&phdr, 0)
	pushU16(&phdr, 0)
	pushU16(&phdr, 2)
	pushU32(&phdr, 0)
	pushU32(&phdr, 0)
	pushU32(&phdr, 0)

	var pbag []byte
	pushBag(&pbag, 0) // global preset zone: coarseTune=12
	pushBag(&pbag, 1) // local preset zone: coarseTune=7, instrument=0
	pushBag(&pbag, 3)
	pmod := make([]byte, 10)

	var pgen []byte
	pushGen(&pgen, genCoarseTune, 12)
	pushGen(&pgen, genCoarseTune, 7)
	pushGen(&pgen, genInstrument, 0)
	pushGen(&pgen, 0, 0)

	var inst []byte
	pushFixedName(&inst, "Inst")
	pushU16(&inst, 0)
	pushFixedName(&inst, "EOI")
	pushU16(&inst, 1)

	var ibag []byte
	pushBag(&ibag, 0)
	pushBag(&ibag, 3)
	imod := make([]byte, 10)

	var igen []byte
	pushGen(&igen, genSampleModes, 1)
	pushGen(&igen, genCoarseTune, 2) // instrument=2 + local preset=7 => 9
	pushGen(&igen, genSampleID, 0)
	pushGen(&igen, 0, 0)

	var shdr []byte
	pushFixedName(&shdr, "Wave")
	pushU32(&shdr, 0)
	pushU32(&shdr, frames)
	pushU32(&shdr, 0)
	pushU32(&shdr, frames)
	pushU32(&shdr, 48000)
	shdr = append(shdr, 60, 0)
	pushU16(&shdr, 0)
	pushU16(&shdr, 1)
	pushFixedName(&shdr, "EOS")
	shdr = append(shdr, make([]byte, 26)...)

	var pdta []byte
	pushChunk(&pdta, "phdr", phdr)
	pushChunk(&pdta, "pbag", pbag)
	pushChunk(&pdta, "pmod", pmod)
	pushChunk(&pdta, "pgen", pgen)
	pushChunk(&pdta, "inst", inst)
	pushChunk(&pdta, "ibag", ibag)
	pushChunk(&pdta, "imod", imod)
	pushChunk(&pdta, "igen", igen)
	pushChunk(&pdta, "shdr", shdr)

	sfbk := []byte("sfbk")
	pushList(&sfbk, "sdta", sdta)
	pushList(&sfbk, "pdta", pdta)
	riff := []byte("RIFF")
	pushU32(&riff, uint32(len(sfbk)))
	riff = append(riff, sfbk...)

	sf, err := LoadFromBytes(riff)
	if err != nil {
		t.Fatalf("LoadFromBytes: %v", err)
	}
	if got := sf.presets[0].zones[0].coarseTune; got != 9 {
		t.Fatalf("merged coarseTune = %d want 9 (local preset 7 overrides global 12, then adds instrument 2)", got)
	}

	// 2. Overlapping Note Ons on the same channel+key release one instance per Note Off.
	sf2, err := LoadFromBytes(buildMinimalSF2())
	if err != nil {
		t.Fatal(err)
	}
	for p := range sf2.presets {
		for z := range sf2.presets[p].zones {
			sf2.presets[p].zones[z].exclusiveClass = 0
		}
	}
	sink := NewSynthSink(sf2)
	pcm := make([]int16, 512*2)
	sendBytes(sink, 0x90, 60, 100, 0x90, 60, 100)
	if got := sink.ActiveVoices(); got != 2 {
		t.Fatalf("expected 2 overlapping voices, got %d", got)
	}
	sendBytes(sink, 0x80, 60, 0)
	for i := 0; i < 10; i++ {
		sink.RenderPcm(pcm)
	}
	if got := sink.ActiveVoices(); got != 1 {
		t.Fatalf("first Note Off should leave 1 voice sounding, got %d", got)
	}
	if p := peakAbs(pcm); p < 500 {
		t.Fatalf("remaining overlapping note should still be audible, peak=%d", p)
	}
	sendBytes(sink, 0x80, 60, 0)
	for i := 0; i < 10; i++ {
		sink.RenderPcm(pcm)
	}
	if got := sink.ActiveVoices(); got != 0 {
		t.Fatalf("second Note Off should silence remaining voice, got %d", got)
	}
}

func BenchmarkSynthRender32Voices(b *testing.B) {
	sf, err := LoadFromBytes(buildMinimalSF2())
	if err != nil {
		b.Fatal(err)
	}
	for p := range sf.presets {
		for z := range sf.presets[p].zones {
			sf.presets[p].zones[z].exclusiveClass = 0
		}
	}
	sink := NewSynthSink(sf)
	for i := 0; i < DefaultMaxVoices; i++ {
		sendBytes(sink, 0x90, byte(36+i), 100)
	}
	pcm := make([]int16, DefaultMaxPcmFrames*2)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sink.RenderPcm(pcm)
	}
}
