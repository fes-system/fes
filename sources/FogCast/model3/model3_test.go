package model3

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"
)

func TestHeaderRoundTripAndValidation(t *testing.T) {
	want := Header{
		Version:   Version,
		InputMode: InputModeBass,
		InitSysP1: BassInitSysP1,
		InitSysB1: DefaultSysB1,
		InitAdcLo: BassInitAdcLo,
		InitAdcHi: DefaultAdcHi,
		Regions: []Region{
			{BankBOffset: BankBFixedCromOffset, ByteLen: BankBFixedCromSize},
			{BankBOffset: BankBSoundSamplesOffset, ByteLen: BankBSoundSamplesSize, MirrorOffset: BankBSoundSamplesMirror},
			{BankBOffset: BankBBankedCromOffset, ByteLen: BankBBankedCromSize, MirrorOffset: BankBBankedCromMirror},
		},
	}
	raw, err := EncodeHeader(want)
	if err != nil {
		t.Fatalf("EncodeHeader: %v", err)
	}
	if len(raw) != HeaderSize {
		t.Fatalf("header len = %d, want %d", len(raw), HeaderSize)
	}
	got, err := ParseHeader(raw)
	if err != nil {
		t.Fatalf("ParseHeader: %v", err)
	}
	if got.InputMode != want.InputMode || got.InitSysP1 != want.InitSysP1 || got.InitAdcLo != want.InitAdcLo || len(got.Regions) != len(want.Regions) {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", got, want)
	}
	// Accept InputModeBassUpright header round-trip.
	ur := want
	ur.InputMode = InputModeBassUpright
	ur.InitSysP1 = BassUprightInitSysP1
	urRaw, err := EncodeHeader(ur)
	if err != nil {
		t.Fatalf("EncodeHeader(BassUpright): %v", err)
	}
	urGot, err := ParseHeader(urRaw)
	if err != nil || urGot.InputMode != InputModeBassUpright || urGot.InitSysP1 != BassUprightInitSysP1 {
		t.Fatalf("BassUpright round-trip = %+v, err=%v", urGot, err)
	}
	// Accept Step 1.5 + InputModeSoccer header round-trip and reject unknown stepping.
	soc := want
	soc.InputMode = InputModeSoccer
	soc.Stepping = Stepping15
	soc.InitSysP1 = VS2InitSysP1
	socRaw, err := EncodeHeader(soc)
	if err != nil {
		t.Fatalf("EncodeHeader(Soccer/Step15): %v", err)
	}
	socGot, err := ParseHeader(socRaw)
	if err != nil || socGot.InputMode != InputModeSoccer || socGot.Stepping != Stepping15 {
		t.Fatalf("Soccer/Step15 round-trip = %+v, err=%v", socGot, err)
	}
	badStep := soc
	badStep.Stepping = 2
	if _, err := EncodeHeader(badStep); err == nil {
		t.Fatal("expected error for unsupported stepping 2")
	}
	badStepRaw := append([]byte(nil), socRaw...)
	badStepRaw[36] = 2
	if _, err := ParseHeader(badStepRaw); err == nil {
		t.Fatal("expected error for unsupported stepping byte 2")
	}
	// Reject bad magic
	bad := append([]byte(nil), raw...)
	bad[0] = 'X'
	if _, err := ParseHeader(bad); err == nil {
		t.Fatal("expected error for bad magic")
	}
	// Reject overlapping mirror
	ov := want
	ov.Regions = []Region{
		{BankBOffset: 0x01000000, ByteLen: 0x00200000},
		{BankBOffset: 0x02000000, ByteLen: 0x00200000, MirrorOffset: 0x01100000},
	}
	if _, err := EncodeHeader(ov); err == nil {
		t.Fatal("expected error for overlapping mirror region")
	}
	// Reject unaligned offset
	ua := want
	ua.Regions = []Region{{BankBOffset: 0x01000002, ByteLen: 0x100}}
	if _, err := EncodeHeader(ua); err == nil {
		t.Fatal("expected error for unaligned Bank B offset")
	}
	// Reject non-zero padding
	pad := append([]byte(nil), raw...)
	pad[HeaderSize-1] = 1
	if _, err := ParseHeader(pad); err == nil {
		t.Fatal("expected error for non-zero header padding")
	}
}

func TestLookupSet(t *testing.T) {
	for _, name := range []string{"vf3", "vf3.zip", "VF3TB.ZIP", "bassdx", "getbass.zip", "getbassdx", "getbassur", "vs215", "vs215o.zip", "vs29815", "vs29915"} {
		if LookupSet(name) == nil {
			t.Errorf("LookupSet(%q) = nil", name)
		}
	}
	if LookupSet("scud.zip") != nil {
		t.Error("expected scud.zip (unregistered Step 1.5) to be unsupported")
	}
	if LookupSet("vs2.zip") != nil {
		t.Error("expected bare vs2.zip (Step 2.0 parent) to stay unsupported")
	}
	vs2Clones := MergedClones("vs2.zip")
	if len(vs2Clones) != 2 || vs2Clones[0].Name != "vs215" || vs2Clones[1].Name != "vs215o" {
		t.Fatalf("MergedClones(vs2.zip) = %+v", vs2Clones)
	}
	if !HasMergedClones("vs298.zip") || !HasMergedClones("vs2v991.zip") || HasMergedClones("scud.zip") {
		t.Fatal("unexpected HasMergedClones results")
	}
	for _, name := range []string{"vs215", "vs215o", "vs29815", "vs29915"} {
		s := LookupSet(name)
		if s.Stepping != Stepping15 || s.InputMode != InputModeSoccer {
			t.Fatalf("%s stepping/mode = (%d,%d), want (%d,%d)", name, s.Stepping, s.InputMode, Stepping15, InputModeSoccer)
		}
	}
	vf3Clones := MergedClones("vf3")
	if len(vf3Clones) != 3 || vf3Clones[0].Name != "vf3a" || vf3Clones[1].Name != "vf3c" || vf3Clones[2].Name != "vf3tb" {
		t.Fatalf("MergedClones(vf3) = %+v", vf3Clones)
	}
	bassClones := MergedClones("bassdx")
	if len(bassClones) != 3 || bassClones[0].Name != "getbass" || bassClones[1].Name != "getbassdx" || bassClones[2].Name != "getbassur" {
		t.Fatalf("MergedClones(bassdx) = %+v", bassClones)
	}
}

func TestMissingROMError(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	_ = zw.Close()
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LookupSet("vf3").BuildFromZIPs(context.Background(), []*zip.Reader{zr}); err == nil {
		t.Fatal("expected missing ROM error for empty zip")
	}
}

func TestCorruptZIPMemberRejected(t *testing.T) {
	payload := []byte("MODEL3-CORRUPT!!")
	okPayload := []byte("OKAY")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "bad.bin", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	okW, err := zw.CreateHeader(&zip.FileHeader{Name: "ok.bin", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := okW.Write(okPayload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	idx := bytes.Index(raw, payload)
	if idx < 0 {
		t.Fatal("stored payload not found in synthetic zip")
	}
	// Flip one payload byte without updating the ZIP CRC header.
	raw[idx] ^= 0xFF
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	okROM := ROM{Name: "ok.bin", Size: int64(len(okPayload)), CRC: crc32.ChecksumIEEE(okPayload)}
	badROM := ROM{Name: "bad.bin", Size: int64(len(payload)), CRC: crc32.ChecksumIEEE(payload)}
	set := &Set{
		Name:         "synth",
		Title:        "Synthetic",
		InputMode:    InputModeVF3,
		InitSysP1:    VF3InitSysP1,
		FixedCrom:    [4]ROM{okROM, okROM, okROM, okROM},
		BankedCrom:   [][4]ROM{{badROM, okROM, okROM, okROM}},
		SoundPrg:     okROM,
		SoundSamples: [2]ROM{okROM, okROM},
	}
	for i := range set.VROM {
		set.VROM[i] = okROM
	}
	_, err = set.BuildFromZIPs(context.Background(), []*zip.Reader{zr})
	if !errors.Is(err, zip.ErrChecksum) {
		t.Fatalf("BuildFromZIPs error = %v, want errors.Is(err, zip.ErrChecksum)", err)
	}
}

func TestRealROMReferenceSHA256(t *testing.T) {
	romDir := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms"
	cases := []struct {
		set      string
		zipName  string
		wantSHA  [5]string // fixed, vrom, sound_prg, sound_samples, banked
		wantMode  uint32
		wantP1    uint32
		wantAdcLo uint32
	}{
		{
			set: "vf3", zipName: "vf3.zip",
			wantMode: InputModeVF3, wantP1: VF3InitSysP1, wantAdcLo: DefaultAdcLo,
			wantSHA: [5]string{
				"b4aa835254d22c790bf5f65f98c1aa1c2401a3e5132bc9664e34d44aee220945",
				"f6218b9d51574ab2466ebb7ef1c24ea5dd55bb063060b8b8e77e5558329b9abe",
				"33b02da29908f4b348c3442ecd2118ffafba8bb6ebcae862ffe708f58ab15a0a",
				"a4943e77ef73c19d41a3d2ac705d65efdd94ab4d76d9b6dab0435657cf767ddc",
				"06dcd14e5c95b11e5d516916e3923b439b695fed93318f94d149d5ebd088b5f9",
			},
		},
		{
			set: "bassdx", zipName: "bassdx.zip",
			wantMode: InputModeBass, wantP1: BassInitSysP1, wantAdcLo: BassInitAdcLo,
			wantSHA: [5]string{
				"d04e85a0557f4b80dbcce7925816333a3c2e4c7e8f9bbb5cc89c520c63a46dbc",
				"5de96858a877df2e7bb06e121ab7042fb715420efdd80777761819e8c2945916",
				"3ec93ff489ba26ebbde777749b4386cc680ad984cad087be1fae5fee46fb6588",
				"5e558b05080745eaea2060fa5a8655b914e6cdb200c2bbe36ea85cc5ae3c40fd",
				"9cf4b343949703e9c1ad25e00f5cd8476e99316fad6bed77277844d6f52bd9de",
			},
		},
	}
	for _, tc := range cases {
		p := filepath.Join(romDir, tc.zipName)
		if _, err := os.Stat(p); err != nil {
			t.Skipf("real ROM %s not present locally: %v", p, err)
		}
		zr, err := zip.OpenReader(p)
		if err != nil {
			t.Fatalf("open %s: %v", p, err)
		}
		built, err := LookupSet(tc.set).BuildFromZIPs(context.Background(), []*zip.Reader{&zr.Reader})
		_ = zr.Close()
		if err != nil {
			t.Fatalf("%s BuildFromZIPs: %v", tc.set, err)
		}
		hdr, err := ParseHeader(built.Header)
		if err != nil {
			t.Fatalf("%s ParseHeader: %v", tc.set, err)
		}
		if hdr.InputMode != tc.wantMode || hdr.InitSysP1 != tc.wantP1 || hdr.InitAdcLo != tc.wantAdcLo {
			t.Fatalf("%s header mode/p1/adcLo = (%d, 0x%08x, 0x%08x), want (%d, 0x%08x, 0x%08x)", tc.set, hdr.InputMode, hdr.InitSysP1, hdr.InitAdcLo, tc.wantMode, tc.wantP1, tc.wantAdcLo)
		}
		if len(built.Sections) != 5 {
			t.Fatalf("%s sections = %d, want 5", tc.set, len(built.Sections))
		}
		for i, want := range tc.wantSHA {
			sum := sha256.Sum256(built.Sections[i])
			got := hex.EncodeToString(sum[:])
			if got != want {
				t.Errorf("%s section[%d] sha256 = %s, want %s", tc.set, i, got, want)
			}
		}
	}
}
