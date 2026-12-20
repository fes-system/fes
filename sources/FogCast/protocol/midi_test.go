package protocol

import (
	"net/http"
	"strings"
	"testing"
)

func TestSoundFontHeaderAndSize(t *testing.T) {
	t.Parallel()
	if AdmitSoundFontSize(SoundFontMinBytes-1) || !AdmitSoundFontSize(SoundFontMinBytes) ||
		!AdmitSoundFontSize(SoundFontMaxBytes) || AdmitSoundFontSize(SoundFontMaxBytes+1) {
		t.Fatal("AdmitSoundFontSize bounds mismatch")
	}
	if !ValidateSoundFontHeader([]byte("RIFF\x00\x00\x00\x00sfbk")) {
		t.Fatal("valid RIFF sfbk rejected")
	}
	for _, bad := range [][]byte{[]byte("RIFF"), []byte("RIFF\x00\x00\x00\x00WAVE"), []byte("FORM\x00\x00\x00\x00sfbk")} {
		if ValidateSoundFontHeader(bad) {
			t.Fatalf("bad header %q accepted", bad)
		}
	}
}

func TestLibraryMachineMidiHeaders(t *testing.T) {
	t.Parallel()
	sha := strings.Repeat("a", 64)
	on, off := true, false
	b := LibraryMachineBinding{
		GameID:      "doom",
		MidiEnabled: &on,
		SoundFont:   &StagedSoundFont{SHA256: sha, Size: 128},
	}
	if !b.Valid() {
		t.Fatal("valid binding rejected")
	}
	h := http.Header{}
	b.SetHeaders(h)
	got, ok := LibraryMachineHeaders(h)
	if !ok || got == nil || got.GameID != "doom" || got.MidiEnabled == nil || !*got.MidiEnabled ||
		got.SoundFont == nil || got.SoundFont.SHA256 != sha || got.SoundFont.Size != 0 {
		t.Fatalf("roundtrip mismatch: got=%+v ok=%v", got, ok)
	}

	bOff := LibraryMachineBinding{GameID: "doom", MidiEnabled: &off}
	if !bOff.Valid() {
		t.Fatal("disabled midi binding rejected")
	}
	h = http.Header{}
	bOff.SetHeaders(h)
	got, ok = LibraryMachineHeaders(h)
	if !ok || got == nil || got.MidiEnabled == nil || *got.MidiEnabled || got.SoundFont != nil {
		t.Fatalf("disabled roundtrip mismatch: got=%+v ok=%v", got, ok)
	}

	bad := LibraryMachineBinding{GameID: "doom", MidiEnabled: &off, SoundFont: &StagedSoundFont{SHA256: sha}}
	if bad.Valid() {
		t.Fatal("SoundFont with MidiEnabled=false must be invalid")
	}
	h = http.Header{}
	bad.SetHeaders(h)
	if _, ok := LibraryMachineHeaders(h); ok {
		t.Fatal("SoundFont header with MidiEnabled=false accepted")
	}

	h = http.Header{}
	h.Set(LibraryGameHeader, "doom")
	h.Set(MidiEnabledHeader, "maybe")
	if _, ok := LibraryMachineHeaders(h); ok {
		t.Fatal("invalid midi enabled header accepted")
	}

	h = http.Header{}
	h.Set(MidiEnabledHeader, "false")
	if _, ok := LibraryMachineHeaders(h); ok {
		t.Fatal("midi header without game id accepted")
	}
}
