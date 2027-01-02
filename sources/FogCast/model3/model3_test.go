package model3

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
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
	// Accept VehicleShift4 and VehicleShiftUpDown headers and reject unknown input modes.
	v4 := soc
	v4.InputMode = InputModeVehicleShift4
	v4.InitSysP1 = VehicleShift4InitSysP1
	v4.InitAdcLo = VehicleInitAdcLo
	v4Raw, err := EncodeHeader(v4)
	if err != nil {
		t.Fatalf("EncodeHeader(VehicleShift4): %v", err)
	}
	v4Got, err := ParseHeader(v4Raw)
	if err != nil || v4Got.InputMode != InputModeVehicleShift4 || v4Got.InitSysP1 != VehicleShift4InitSysP1 || v4Got.InitAdcLo != VehicleInitAdcLo {
		t.Fatalf("VehicleShift4 round-trip = %+v, err=%v", v4Got, err)
	}
	vud := v4
	vud.InputMode = InputModeVehicleShiftUpDown
	vud.InitSysP1 = VehicleShiftUpDownInitSysP1
	vudRaw, err := EncodeHeader(vud)
	if err != nil {
		t.Fatalf("EncodeHeader(VehicleShiftUpDown): %v", err)
	}
	vudGot, err := ParseHeader(vudRaw)
	if err != nil || vudGot.InputMode != InputModeVehicleShiftUpDown || vudGot.InitSysP1 != VehicleShiftUpDownInitSysP1 {
		t.Fatalf("VehicleShiftUpDown round-trip = %+v, err=%v", vudGot, err)
	}
	gun := v4
	gun.InputMode = InputModeAnalogGun
	gun.InitSysP1 = AnalogGunInitSysP1
	gun.InitAdcLo = AnalogGunInitAdcLo
	gunRaw, err := EncodeHeader(gun)
	if err != nil {
		t.Fatalf("EncodeHeader(AnalogGun): %v", err)
	}
	gunGot, err := ParseHeader(gunRaw)
	if err != nil || gunGot.InputMode != InputModeAnalogGun || gunGot.InitSysP1 != AnalogGunInitSysP1 || gunGot.InitAdcLo != AnalogGunInitAdcLo {
		t.Fatalf("AnalogGun round-trip = %+v, err=%v", gunGot, err)
	}
	for _, mode := range []uint32{
		InputModeAnalogGunStd, InputModeHarley, InputModeTwinStick, InputModeSki, InputModeMagTruck, InputModeAnalogJoystick,
	} {
		mh := v4
		mh.InputMode = mode
		mh.Stepping = Stepping20
		mRaw, err := EncodeHeader(mh)
		if err != nil {
			t.Fatalf("EncodeHeader(mode=%d): %v", mode, err)
		}
		mGot, err := ParseHeader(mRaw)
		if err != nil || mGot.InputMode != mode {
			t.Fatalf("mode %d round-trip = %+v, err=%v", mode, mGot, err)
		}
	}
	// Accept upper 32 MiB VROM window at 0x20000000 and reject overflows / mirrors into it.
	hi := soc
	hi.Stepping = Stepping21
	hi.Regions = []Region{
		{BankBOffset: BankBVromOffset, ByteLen: BankBVromSize},
		{BankBOffset: BankBVromHiOffset, ByteLen: BankBVromSize},
	}
	hiRaw, err := EncodeHeader(hi)
	if err != nil {
		t.Fatalf("EncodeHeader(vrom64): %v", err)
	}
	hiGot, err := ParseHeader(hiRaw)
	if err != nil || len(hiGot.Regions) != 2 || hiGot.Regions[1].BankBOffset != BankBVromHiOffset {
		t.Fatalf("vrom64 round-trip = %+v, err=%v", hiGot, err)
	}
	badHi := hi
	badHi.Regions = []Region{{BankBOffset: BankBVromHiOffset, ByteLen: BankBVromSize + (1 << 20)}}
	if _, err := EncodeHeader(badHi); err == nil {
		t.Fatal("expected error for upper VROM region overflowing 32 MiB window")
	}
	badHiMirror := hi
	badHiMirror.Regions = []Region{{BankBOffset: BankBVromOffset, ByteLen: BankBVromSize, MirrorOffset: BankBVromHiOffset + 4}}
	if _, err := EncodeHeader(badHiMirror); err == nil {
		t.Fatal("expected error for unaligned/overflowing mirror into upper VROM window")
	}
	badMode := v4
	badMode.InputMode = 13
	if _, err := EncodeHeader(badMode); err == nil {
		t.Fatal("expected error for unsupported input mode 13")
	}
	// Accept Step 2.0 and Step 2.1 + EncryptionKey header round-trip and reject unknown stepping 4.
	s20 := soc
	s20.Stepping = Stepping20
	s20Raw, err := EncodeHeader(s20)
	if err != nil {
		t.Fatalf("EncodeHeader(Soccer/Step20): %v", err)
	}
	s20Got, err := ParseHeader(s20Raw)
	if err != nil || s20Got.Stepping != Stepping20 {
		t.Fatalf("Soccer/Step20 round-trip = %+v, err=%v", s20Got, err)
	}
	s21 := soc
	s21.Stepping = Stepping21
	s21.EncryptionKey = 0x29222ac8
	s21Raw, err := EncodeHeader(s21)
	if err != nil {
		t.Fatalf("EncodeHeader(Soccer/Step21): %v", err)
	}
	s21Got, err := ParseHeader(s21Raw)
	if err != nil || s21Got.Stepping != Stepping21 || s21Got.EncryptionKey != 0x29222ac8 {
		t.Fatalf("Soccer/Step21 round-trip = %+v, err=%v", s21Got, err)
	}
	badRes := append([]byte(nil), s21Raw...)
	badRes[44] = 1
	if _, err := ParseHeader(badRes); err == nil {
		t.Fatal("expected error for non-zero reserved byte at offset 44")
	}
	badStep := soc
	badStep.Stepping = 4
	if _, err := EncodeHeader(badStep); err == nil {
		t.Fatal("expected error for unsupported stepping 4")
	}
	badStepRaw := append([]byte(nil), socRaw...)
	badStepRaw[36] = 4
	if _, err := ParseHeader(badStepRaw); err == nil {
		t.Fatal("expected error for unsupported stepping byte 4")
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
	for _, name := range []string{
		"vf3", "vf3.zip", "VF3TB.ZIP", "bassdx", "getbass.zip", "getbassdx", "getbassur",
		"vs2", "vs2.zip", "vs215", "vs215o.zip", "vs298", "vs298.zip", "vs29815",
		"vs2v991", "vs2v991.zip", "vs299", "vs299a", "vs299j", "vs29915",
		"scud", "scud.zip", "scudau", "scuddx", "scuddxo", "scudplus", "scudplusa", "lemans24", "lemans24.zip",
		"fvipers2", "fvipers2o", "oceanhun", "oceanhuna", "lamachin",
		"eca", "ecaj", "ecau", "ecap", "harley", "harleya",
		"von2", "von2a", "von2o", "von254g", "skichamp", "magtruck",
		"srally2", "srally2dx", "srally2p", "srally2pa",
		"daytona2", "dayto2pe", "swtrilgy", "swtrilgya", "swtrilgyp", "spikeout", "spikeofe",
		"dirtdvls", "dirtdvlsu", "dirtdvlsau", "dirtdvlsj", "dirtdvlsg",
	} {
		if LookupSet(name) == nil {
			t.Errorf("LookupSet(%q) = nil", name)
		}
	}
	if LookupSet("unknown_model3.zip") != nil {
		t.Error("expected unknown_model3.zip to be unsupported")
	}
	if s := LookupSet("vs2.zip"); s == nil || s.Stepping != Stepping20 || s.EncryptionKey != 0 || s.InputMode != InputModeSoccer {
		t.Fatalf("LookupSet(vs2.zip) = %+v, want Step 2.0 unencrypted Soccer", s)
	}
	if s := LookupSet("vs298.zip"); s == nil || s.Stepping != Stepping20 || s.EncryptionKey != 0x29234e96 || s.InputMode != InputModeSoccer {
		t.Fatalf("LookupSet(vs298.zip) = %+v, want Step 2.0 encrypted Soccer", s)
	}
	if s := LookupSet("vs2v991.zip"); s == nil || s.Stepping != Stepping21 || s.EncryptionKey != 0x29222ac8 || s.InputMode != InputModeSoccer {
		t.Fatalf("LookupSet(vs2v991.zip) = %+v, want Step 2.1 encrypted Soccer", s)
	}
	v99Clones := MergedClones("vs2v991.zip")
	if len(v99Clones) != 4 || v99Clones[0].Name != "vs299" || v99Clones[1].Name != "vs29915" ||
		v99Clones[2].Name != "vs299a" || v99Clones[3].Name != "vs299j" {
		t.Fatalf("MergedClones(vs2v991.zip) = %+v", v99Clones)
	}
	for _, name := range []string{"vs299", "vs299a", "vs299j"} {
		s := LookupSet(name)
		if s.Stepping != Stepping21 || s.EncryptionKey != 0x29222ac8 || s.InputMode != InputModeSoccer {
			t.Fatalf("%s = %+v, want Step 2.1 key 0x29222ac8 Soccer", name, s)
		}
	}
	vs2Clones := MergedClones("vs2.zip")
	if len(vs2Clones) != 2 || vs2Clones[0].Name != "vs215" || vs2Clones[1].Name != "vs215o" {
		t.Fatalf("MergedClones(vs2.zip) = %+v", vs2Clones)
	}
	scudClones := MergedClones("scud.zip")
	if len(scudClones) != 5 || scudClones[0].Name != "scudau" || scudClones[1].Name != "scuddx" ||
		scudClones[2].Name != "scuddxo" || scudClones[3].Name != "scudplus" || scudClones[4].Name != "scudplusa" {
		t.Fatalf("MergedClones(scud.zip) = %+v", scudClones)
	}
	if !HasMergedClones("vs298.zip") || !HasMergedClones("vs2v991.zip") || !HasMergedClones("scud.zip") ||
		!HasMergedClones("daytona2.zip") || !HasMergedClones("swtrilgy.zip") || !HasMergedClones("dirtdvls.zip") {
		t.Fatal("unexpected HasMergedClones results")
	}
	for _, name := range []string{"vs215", "vs215o", "vs29815", "vs29915"} {
		s := LookupSet(name)
		if s.Stepping != Stepping15 || s.InputMode != InputModeSoccer {
			t.Fatalf("%s stepping/mode = (%d,%d), want (%d,%d)", name, s.Stepping, s.InputMode, Stepping15, InputModeSoccer)
		}
	}
	for _, name := range []string{"scud", "scudau", "scuddx", "scuddxo", "scudplus", "scudplusa"} {
		s := LookupSet(name)
		if s.Stepping != Stepping15 || s.InputMode != InputModeVehicleShift4 || s.InitSysP1 != VehicleShift4InitSysP1 || s.InitAdcLo != VehicleInitAdcLo {
			t.Fatalf("%s unexpected header defaults: %+v", name, s)
		}
	}
	lm := LookupSet("lemans24")
	if lm.Stepping != Stepping15 || lm.InputMode != InputModeVehicleShiftUpDown || lm.InitSysP1 != VehicleShiftUpDownInitSysP1 || lm.InitAdcLo != VehicleInitAdcLo {
		t.Fatalf("lemans24 unexpected header defaults: %+v", lm)
	}
	vf3Clones := MergedClones("vf3")
	if len(vf3Clones) != 3 || vf3Clones[0].Name != "vf3a" || vf3Clones[1].Name != "vf3c" || vf3Clones[2].Name != "vf3tb" {
		t.Fatalf("MergedClones(vf3) = %+v", vf3Clones)
	}
	bassClones := MergedClones("bassdx")
	if len(bassClones) != 3 || bassClones[0].Name != "getbass" || bassClones[1].Name != "getbassdx" || bassClones[2].Name != "getbassur" {
		t.Fatalf("MergedClones(bassdx) = %+v", bassClones)
	}
	for parent, want := range map[string][]string{
		"fvipers2": {"fvipers2o"},
		"oceanhun": {"oceanhuna"},
		"eca":      {"ecaj", "ecap", "ecau"},
		"harley":   {"harleya"},
		"von2":     {"von254g", "von2a", "von2o"},
		"dirtdvls": {"dirtdvlsau", "dirtdvlsg", "dirtdvlsj", "dirtdvlsu"},
	} {
		clones := MergedClones(parent)
		if len(clones) != len(want) {
			t.Fatalf("MergedClones(%s) len = %d, want %d (%+v)", parent, len(clones), len(want), clones)
		}
		for i, name := range want {
			if clones[i].Name != name {
				t.Fatalf("MergedClones(%s)[%d] = %s, want %s", parent, i, clones[i].Name, name)
			}
		}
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

func TestRacingCromPatchAndSoundPadding(t *testing.T) {
	romDir := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms"
	// Verify synthetic CROM patch (big-endian at fixed[0x600000+Offset]) and <512 KiB sound padding.
	okPayload := []byte{0x11, 0x22, 0x33, 0x44}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "r.bin", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(okPayload); err != nil {
		t.Fatal(err)
	}
	vPayload := make([]byte, 2<<20)
	vw, err := zw.CreateHeader(&zip.FileHeader{Name: "v.bin", Method: zip.Deflate})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vw.Write(vPayload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	r := ROM{Name: "r.bin", Size: int64(len(okPayload)), CRC: crc32.ChecksumIEEE(okPayload)}
	vROM := ROM{Name: "v.bin", Size: int64(len(vPayload)), CRC: crc32.ChecksumIEEE(vPayload)}
	synth := &Set{
		Name: "synth-race", Title: "Synthetic Race",
		Stepping: Stepping15, InputMode: InputModeVehicleShiftUpDown,
		InitSysP1: VehicleShiftUpDownInitSysP1, InitAdcLo: VehicleInitAdcLo,
		FixedCrom:    [4]ROM{r, r, r, r},
		BankedCrom:   [][4]ROM{{r, r, r, r}},
		SoundPrg:     r,
		SoundSamples: [2]ROM{r, r},
		Patches:      []CromPatch{{Offset: 0x0D8C4C, Value: 0x00000002}},
	}
	for i := range synth.VROM {
		synth.VROM[i] = vROM
	}
	built, err := synth.BuildFromZIPs(context.Background(), []*zip.Reader{zr})
	if err != nil {
		t.Fatalf("synth BuildFromZIPs: %v", err)
	}
	if got := built.Sections[0][0x6D8C4C : 0x6D8C4C+4]; !bytes.Equal(got, []byte{0x00, 0x00, 0x00, 0x02}) {
		t.Fatalf("patched word = %x, want 00000002", got)
	}
	if len(built.Sections[2]) != int(BankBSoundPrgSize) {
		t.Fatalf("sndPrg len = %d, want %d", len(built.Sections[2]), BankBSoundPrgSize)
	}
	if !bytes.Equal(built.Sections[2][:4], okPayload) || !bytes.Equal(built.Sections[2][4:], make([]byte, int(BankBSoundPrgSize)-4)) {
		t.Fatal("sndPrg was not cleanly zero-padded")
	}
	// Real ROM checks for lemans24 patches, Twin Scud LINK ID = SINGLE patches,
	// and scuddx 256 KiB sound ROM padding.
	if lmPath := filepath.Join(romDir, "lemans24.zip"); fileExists(lmPath) {
		lmZip, err := zip.OpenReader(lmPath)
		if err != nil {
			t.Fatal(err)
		}
		lmBuilt, err := LookupSet("lemans24").BuildFromZIPs(context.Background(), []*zip.Reader{&lmZip.Reader})
		_ = lmZip.Close()
		if err != nil {
			t.Fatalf("lemans24 BuildFromZIPs: %v", err)
		}
		wantPatches := []struct {
			off  int
			want []byte
		}{
			{0x00082C, []byte{0x7C, 0x05, 0x18, 0x00}},
			{0x0D8C4C, []byte{0x00, 0x00, 0x00, 0x02}},
			{0x100A28, []byte{0x7C, 0x08, 0x38, 0x00}},
			{0x13F210, []byte{0x39, 0x40, 0x00, 0x33}},
			{0x13F238, []byte{0x39, 0x40, 0x00, 0x23}},
			{0x13F2C0, []byte{0x38, 0xC0, 0x00, 0x23}},
			{0x13F418, []byte{0x39, 0x00, 0x00, 0x02}},
			{0x13FE38, []byte{0x38, 0x84, 0x00, 0x04}},
			{0x1403E8, []byte{0x4E, 0x80, 0x00, 0x20}},
			{0x145168, []byte{0x60, 0x00, 0x00, 0x00}},
			{0x145C04, []byte{0x60, 0x00, 0x00, 0x00}},
		}
		for _, wp := range wantPatches {
			if got := lmBuilt.Sections[0][0x600000+wp.off : 0x600000+wp.off+4]; !bytes.Equal(got, wp.want) {
				t.Fatalf("lemans24 patch 0x%06X = %x, want %x", wp.off, got, wp.want)
			}
		}
	}
	if scudPath := filepath.Join(romDir, "scud.zip"); fileExists(scudPath) {
		scZip, err := zip.OpenReader(scudPath)
		if err != nil {
			t.Fatal(err)
		}
		defer scZip.Close()
		for _, name := range []string{"scud", "scudau", "scuddx", "scudplus", "scudplusa"} {
			set := LookupSet(name)
			built, err := set.BuildFromZIPs(context.Background(), []*zip.Reader{&scZip.Reader})
			if err != nil {
				t.Fatalf("%s BuildFromZIPs: %v", name, err)
			}
			fixedCrom := built.Sections[0][0x600000:]
			idx := bytes.Index(fixedCrom, []byte("M3SEGA"))
			if idx < 0 || idx+0x1E >= len(fixedCrom) {
				t.Fatalf("%s missing M3SEGA defaults table in FixedCrom", name)
			}
			if got := fixedCrom[idx+0x1E]; got != 0x00 {
				t.Fatalf("%s M3SEGA+0x1E (LINK ID) = 0x%02x, want 0x00 (SINGLE)", name, got)
			}
			if name == "scuddx" {
				if len(built.Sections[2]) != int(BankBSoundPrgSize) {
					t.Fatalf("scuddx sndPrg len = %d, want %d", len(built.Sections[2]), BankBSoundPrgSize)
				}
				if !bytes.Equal(built.Sections[2][256<<10:], make([]byte, 256<<10)) {
					t.Fatal("scuddx sndPrg upper 256 KiB tail is not zero-padded")
				}
			}
			hdr, err := ParseHeader(built.Header)
			if err != nil {
				t.Fatalf("%s ParseHeader: %v", name, err)
			}
			if len(hdr.Regions) != 7 || len(built.Sections) != 7 {
				t.Fatalf("%s regions/sections = %d/%d, want 7/7", name, len(hdr.Regions), len(built.Sections))
			}
			if hdr.Regions[5].BankBOffset != BankBDsb2PrgOffset || hdr.Regions[5].ByteLen != BankBDsb2PrgSize {
				t.Fatalf("%s DSB1 prg region mismatch: %+v", name, hdr.Regions[5])
			}
			if hdr.Regions[6].BankBOffset != BankBDsb2MpegOffset || hdr.Regions[6].ByteLen != BankBDsb1MpegSize {
				t.Fatalf("%s DSB1 mpeg region mismatch: %+v", name, hdr.Regions[6])
			}
			wantZ80 := []byte{0xf3, 0x31, 0xfe, 0xff, 0xc3, 0x68, 0x00, 0xff}
			if !bytes.Equal(built.Sections[5][:8], wantZ80) {
				t.Fatalf("%s DSB1 prg[0:8] = %x, want %x", name, built.Sections[5][:8], wantZ80)
			}
			wantMp2 := []byte{0xff, 0xfd, 0x88, 0x00}
			if !bytes.Equal(built.Sections[6][:4], wantMp2) {
				t.Fatalf("%s DSB1 mpeg[0:4] = %x, want %x", name, built.Sections[6][:4], wantMp2)
			}
		}
	}
}

func TestVS2Step20Build(t *testing.T) {
	romPath := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms/vs2.zip"
	if !fileExists(romPath) {
		t.Skipf("real ROM %s absent", romPath)
	}
	zr, err := zip.OpenReader(romPath)
	if err != nil {
		t.Fatalf("open %s: %v", romPath, err)
	}
	defer zr.Close()
	built, err := LookupSet("vs2").BuildFromZIPs(context.Background(), []*zip.Reader{&zr.Reader})
	if err != nil {
		t.Fatalf("vs2 BuildFromZIPs: %v", err)
	}
	hdr, err := ParseHeader(built.Header)
	if err != nil {
		t.Fatalf("vs2 ParseHeader: %v", err)
	}
	if hdr.Stepping != Stepping20 || hdr.InputMode != InputModeSoccer {
		t.Fatalf("vs2 header stepping/mode = (%d, %d), want (%d, %d)", hdr.Stepping, hdr.InputMode, Stepping20, InputModeSoccer)
	}
	if len(built.Sections[0]) != int(BankBFixedCromSize) {
		t.Fatalf("vs2 fixed_crom len = %d, want %d", len(built.Sections[0]), BankBFixedCromSize)
	}
	rstVec := built.Sections[0][0x700100:0x700104]
	if bytes.Equal(rstVec, []byte{0, 0, 0, 0}) {
		t.Fatalf("vs2 reset vector @ 0x700100 is zero")
	}
	t.Logf("vs2 reset vector @ 0xFFF00100 = %x", rstVec)
}

func TestVS298CromPatch(t *testing.T) {
	romPath := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms/vs298.zip"
	if !fileExists(romPath) {
		t.Skipf("real ROM %s absent", romPath)
	}
	zr, err := zip.OpenReader(romPath)
	if err != nil {
		t.Fatalf("open %s: %v", romPath, err)
	}
	defer zr.Close()
	built, err := LookupSet("vs298").BuildFromZIPs(context.Background(), []*zip.Reader{&zr.Reader})
	if err != nil {
		t.Fatalf("vs298 BuildFromZIPs: %v", err)
	}
	hdr, err := ParseHeader(built.Header)
	if err != nil {
		t.Fatalf("vs298 ParseHeader: %v", err)
	}
	if hdr.Stepping != Stepping20 || hdr.EncryptionKey != 0x29234e96 {
		t.Fatalf("vs298 header stepping/key = (%d, 0x%08x), want (%d, 0x29234e96)", hdr.Stepping, hdr.EncryptionKey, Stepping20)
	}
	if got := built.Sections[0][0x6AFC1C : 0x6AFC1C+4]; !bytes.Equal(got, []byte{0x60, 0x00, 0x00, 0x00}) {
		t.Fatalf("vs298 patch 0x6AFC1C = %x, want 60000000", got)
	}
}

func TestStep2xVrom64SyntheticBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 216 MiB synthetic stream test in -short mode")
	}
	// Construct a synthetic ZIP with 64 MiB VROM (16x4 MiB), 16 MiB sound (4x4 MiB),
	// 128 MiB BankedCromAt (bank at 0x6000000 with 4x8 MiB chips), and 8 MiB FixedCrom.
	mkFile := func(zw *zip.Writer, name string, sz int, seed byte) ROM {
		h := &zip.FileHeader{Name: name, Method: zip.Store}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 64<<10)
		for i := range buf {
			buf[i] = seed
		}
		buf[0] = seed
		buf[1] = ^seed
		c := crc32.NewIEEE()
		rem := sz
		first := true
		for rem > 0 {
			n := len(buf)
			if n > rem {
				n = rem
			}
			chunk := buf[:n]
			if !first {
				chunk[1] = seed
			}
			first = false
			if _, err := w.Write(chunk); err != nil {
				t.Fatal(err)
			}
			_, _ = c.Write(chunk)
			rem -= n
		}
		return ROM{Name: name, Size: int64(sz), CRC: c.Sum32()}
	}
	tmpZip := filepath.Join(t.TempDir(), "synth64.zip")
	f, err := os.Create(tmpZip)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	set := &Set{
		Name: "synth64", Stepping: Stepping21, EncryptionKey: 0x292b6a01,
		InputMode: InputModeAnalogGunStd, InitSysP1: StdStep2InitSysP1, InitAdcLo: DefaultAdcLo,
		Patches: []CromPatch{{Offset: 0x4, Value: 0x60000000}},
	}
	for i := 0; i < 4; i++ {
		set.FixedCrom[i] = mkFile(zw, "f"+string(rune('0'+i)), 2<<20, byte(0x10+i))
	}
	var hiBank [4]ROM
	for i := 0; i < 4; i++ {
		hiBank[i] = mkFile(zw, "b"+string(rune('0'+i)), 8<<20, byte(0x20+i))
	}
	set.BankedCromAt = []CromBank{{Offset: 0x6000000, Chips: hiBank}}
	for i := 0; i < 16; i++ {
		set.VROM[i] = mkFile(zw, "v"+string(rune('a'+i)), 4<<20, byte(0x40+i))
	}
	set.SoundPrg = mkFile(zw, "snd.21", 512<<10, 0x77)
	set.SoundSamples[0] = mkFile(zw, "s22", 4<<20, 0x81)
	set.SoundSamples[1] = mkFile(zw, "s24", 4<<20, 0x82)
	set.SoundSamplesHi[0] = mkFile(zw, "s23", 4<<20, 0x83)
	set.SoundSamplesHi[1] = mkFile(zw, "s25", 4<<20, 0x84)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(tmpZip)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	built, err := set.BuildFromZIPs(context.Background(), []*zip.Reader{&zr.Reader})
	if err != nil {
		t.Fatalf("synth64 BuildFromZIPs: %v", err)
	}
	hdr, err := ParseHeader(built.Header)
	if err != nil {
		t.Fatalf("synth64 ParseHeader: %v", err)
	}
	if len(hdr.Regions) != 6 || len(built.Sections) != 6 {
		t.Fatalf("synth64 regions/sections = %d/%d, want 6/6", len(hdr.Regions), len(built.Sections))
	}
	if hdr.Regions[1].BankBOffset != BankBVromOffset || hdr.Regions[2].BankBOffset != BankBVromHiOffset {
		t.Fatalf("synth64 VROM regions = %+v, %+v", hdr.Regions[1], hdr.Regions[2])
	}
	if hdr.Regions[4].ByteLen != BankBSoundSamplesMaxSize || hdr.Regions[4].MirrorOffset != 0 {
		t.Fatalf("synth64 sound region = %+v, want 16 MiB unmirrored", hdr.Regions[4])
	}
	if hdr.Regions[5].ByteLen != BankBBankedCromMaxSize || hdr.Regions[5].MirrorOffset != 0 {
		t.Fatalf("synth64 banked CROM region = %+v, want 128 MiB unmirrored", hdr.Regions[5])
	}
	// Verify sound chip order: .22 (0x81), .24 (0x82), .23 (0x83), .25 (0x84).
	for i, want := range []byte{0x81, 0x82, 0x83, 0x84} {
		if got := built.Sections[4][i*(4<<20)]; got != want {
			t.Fatalf("synth64 sound slice %d first byte = 0x%02x, want 0x%02x", i, got, want)
		}
	}
	// Verify fixed CROM patch and unswapped upper-VROM byte 0 at +0x2000000.
	if got := built.Sections[0][4:8]; !bytes.Equal(got, []byte{0x60, 0x00, 0x00, 0x00}) {
		t.Fatalf("synth64 fixed patch = %x, want 60000000", got)
	}
	if built.Sections[2][0] != 0x40 || built.Sections[2][1] != 0x40 {
		t.Fatalf("synth64 vrom hi[0:2] = %x, want 4040", built.Sections[2][:2])
	}
}

func TestStep2xRealROMsAndPatches(t *testing.T) {
	romDir := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms"
	if _, err := os.Stat(romDir); err != nil {
		t.Skipf("real ROM dir %s absent", romDir)
	}
	for _, parent := range []string{"fvipers2", "oceanhun", "lamachin", "eca", "harley", "von2", "skichamp", "magtruck"} {
		zp := filepath.Join(romDir, parent+".zip")
		zr, err := zip.OpenReader(zp)
		if err != nil {
			t.Fatalf("open %s: %v", zp, err)
		}
		if !LookupSet(parent).HasAllROMs(&zr.Reader) {
			_ = zr.Close()
			t.Fatalf("%s missing ROMs in %s", parent, zp)
		}
		for _, clone := range MergedClones(parent) {
			if !clone.HasAllROMs(&zr.Reader) {
				_ = zr.Close()
				t.Fatalf("clone %s missing ROMs in %s", clone.Name, zp)
			}
		}
		_ = zr.Close()
	}
	for _, name := range []string{"fvipers2", "fvipers2o", "lamachin", "von2", "von2a", "von2o", "von254g", "magtruck"} {
		if got := LookupSet(name).InitSysP1; got != VF3InitSysP1 {
			t.Fatalf("%s InitSysP1 = 0x%08x, want 0x%08x", name, got, VF3InitSysP1)
		}
	}
	for _, name := range []string{"oceanhun", "oceanhuna", "eca", "ecaj", "ecau", "ecap", "harley", "harleya", "skichamp"} {
		if got := LookupSet(name).InitSysP1; got != StdStep2InitSysP1 {
			t.Fatalf("%s InitSysP1 = 0x%08x, want 0x%08x", name, got, StdStep2InitSysP1)
		}
	}
	for _, tc := range []struct {
		name       string
		wantRegs   int
		wantP1     uint32
		wantSndLen uint32
		wantBnkLen uint32
		patches    []struct {
			off  int
			want []byte
		}
	}{
		{"oceanhun", 6, StdStep2InitSysP1, BankBSoundSamplesMaxSize, BankBBankedCromMaxSize, nil},
		{"lamachin", 6, VF3InitSysP1, BankBSoundSamplesMaxSize, BankBBankedCromSize, nil},
		{"eca", 6, StdStep2InitSysP1, BankBSoundSamplesMaxSize, BankBBankedCromSize, []struct {
			off  int
			want []byte
		}{
			{0x4A45E4, []byte{0x60, 0x00, 0x00, 0x00}},
			{0x51D804, []byte{0x60, 0x00, 0x00, 0x00}},
		}},
		{"ecaj", 6, StdStep2InitSysP1, BankBSoundSamplesMaxSize, BankBBankedCromSize, []struct {
			off  int
			want []byte
		}{
			{0x4A45E4, []byte{0x60, 0x00, 0x00, 0x00}},
			{0x51D804, []byte{0x60, 0x00, 0x00, 0x00}},
		}},
		{"ecau", 6, StdStep2InitSysP1, BankBSoundSamplesMaxSize, BankBBankedCromSize, []struct {
			off  int
			want []byte
		}{
			{0x4A45E4, []byte{0x60, 0x00, 0x00, 0x00}},
			{0x51D804, []byte{0x60, 0x00, 0x00, 0x00}},
		}},
		{"ecap", 6, StdStep2InitSysP1, BankBSoundSamplesMaxSize, BankBBankedCromSize, []struct {
			off  int
			want []byte
		}{
			{0x4A2B7C, []byte{0x60, 0x00, 0x00, 0x00}},
			{0x512784, []byte{0x60, 0x00, 0x00, 0x00}},
		}},
		{"harley", 6, StdStep2InitSysP1, BankBSoundSamplesMaxSize, BankBBankedCromSize, nil},
		{"von2", 6, VF3InitSysP1, BankBSoundSamplesMaxSize, BankBBankedCromSize, nil},
		{"skichamp", 6, StdStep2InitSysP1, BankBSoundSamplesSize, BankBBankedCromSize, nil},
		{"magtruck", 6, VF3InitSysP1, BankBSoundSamplesMaxSize, BankBBankedCromSize, []struct {
			off  int
			want []byte
		}{
			{0x14B254, []byte{0x60, 0x00, 0x00, 0x00}},
			{0x14B25C, []byte{0x38, 0x60, 0x00, 0x00}},
		}},
	} {
		parent := tc.name
		if s := LookupSet(tc.name); s.Parent != "" {
			parent = s.Parent
		}
		zr, err := zip.OpenReader(filepath.Join(romDir, parent+".zip"))
		if err != nil {
			t.Fatal(err)
		}
		built, err := LookupSet(tc.name).BuildFromZIPs(context.Background(), []*zip.Reader{&zr.Reader})
		_ = zr.Close()
		if err != nil {
			t.Fatalf("%s BuildFromZIPs: %v", tc.name, err)
		}
		hdr, err := ParseHeader(built.Header)
		if err != nil {
			t.Fatalf("%s ParseHeader: %v", tc.name, err)
		}
		if hdr.InitSysP1 != tc.wantP1 {
			t.Fatalf("%s header InitSysP1 = 0x%08x, want 0x%08x", tc.name, hdr.InitSysP1, tc.wantP1)
		}
		if len(hdr.Regions) != tc.wantRegs || hdr.Regions[4].ByteLen != tc.wantSndLen || hdr.Regions[5].ByteLen != tc.wantBnkLen {
			t.Fatalf("%s layout mismatch: %+v", tc.name, hdr.Regions)
		}
		for _, p := range tc.patches {
			if got := built.Sections[0][p.off : p.off+4]; !bytes.Equal(got, p.want) {
				t.Fatalf("%s patch 0x%06X = %x, want %x", tc.name, p.off, got, p.want)
			}
		}
	}
}

func TestDSB2HeaderAndSrally2(t *testing.T) {
	baseHdr := Header{
		Version: Version, InputMode: InputModeVehicleShift4, Stepping: Stepping20,
		InitSysP1: VehicleShift4InitSysP1, InitSysB1: DefaultSysB1,
		InitAdcLo: VehicleInitAdcLo, InitAdcHi: DefaultAdcHi,
		Regions: []Region{
			{BankBOffset: BankBDsb2PrgOffset, ByteLen: BankBDsb2PrgSize},
			{BankBOffset: BankBDsb2MpegOffset, ByteLen: BankBDsb2MpegBankSize},
		},
	}
	if _, err := EncodeHeader(baseHdr); err != nil {
		t.Fatalf("16 MiB DSB2 header rejected: %v", err)
	}
	h8 := baseHdr
	h8.Stepping = Stepping15
	h8.Regions = []Region{
		{BankBOffset: BankBDsb2PrgOffset, ByteLen: BankBDsb2PrgSize},
		{BankBOffset: BankBDsb2MpegOffset, ByteLen: BankBDsb1MpegSize},
	}
	if _, err := EncodeHeader(h8); err != nil {
		t.Fatalf("8 MiB DSB1 header rejected: %v", err)
	}
	h32 := baseHdr
	h32.Regions = []Region{
		{BankBOffset: BankBDsb2PrgOffset, ByteLen: BankBDsb2PrgSize},
		{BankBOffset: BankBDsb2MpegOffset, ByteLen: BankBDsb2MpegMaxSize},
	}
	if _, err := EncodeHeader(h32); err != nil {
		t.Fatalf("32 MiB DSB2 header rejected: %v", err)
	}
	// Straddling VROM-hi -> DSB2 or past DSB2 end must be rejected.
	for _, bad := range []Region{
		{BankBOffset: BankBVromHiOffset + BankBVromSize - 4, ByteLen: 8},
		{BankBOffset: BankBDsb2MpegOffset - 4, ByteLen: 8},
		{BankBOffset: BankBDsb2MpegOffset + BankBDsb2MpegMaxSize - 4, ByteLen: 8},
	} {
		bh := baseHdr
		bh.Regions = []Region{bad}
		if _, err := EncodeHeader(bh); err == nil {
			t.Fatalf("expected straddling/out-of-range DSB2 region %+v rejected", bad)
		}
	}

	romPath := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms/srally2.zip"
	if !fileExists(romPath) {
		t.Skipf("real ROM %s absent", romPath)
	}
	zr, err := zip.OpenReader(romPath)
	if err != nil {
		t.Fatalf("open %s: %v", romPath, err)
	}
	defer zr.Close()
	for _, name := range []string{"srally2", "srally2dx", "srally2p", "srally2pa"} {
		s := LookupSet(name)
		if s == nil {
			t.Fatalf("LookupSet(%q) returned nil", name)
		}
		if !s.HasAllROMs(&zr.Reader) {
			t.Fatalf("%s missing ROMs in %s", name, romPath)
		}
	}
	for _, name := range []string{"srally2", "srally2dx"} {
		built, err := LookupSet(name).BuildFromZIPs(context.Background(), []*zip.Reader{&zr.Reader})
		if err != nil {
			t.Fatalf("%s BuildFromZIPs: %v", name, err)
		}
		hdr, err := ParseHeader(built.Header)
		if err != nil {
			t.Fatalf("%s ParseHeader: %v", name, err)
		}
		if hdr.Stepping != Stepping20 || hdr.InputMode != InputModeVehicleShift4 || hdr.EncryptionKey != 0 {
			t.Fatalf("%s unexpected header: %+v", name, hdr)
		}
		if len(hdr.Regions) != 8 || len(built.Sections) != 8 {
			t.Fatalf("%s regions/sections = %d/%d, want 8/8", name, len(hdr.Regions), len(built.Sections))
		}
		if hdr.Regions[6].BankBOffset != BankBDsb2PrgOffset || hdr.Regions[6].ByteLen != BankBDsb2PrgSize {
			t.Fatalf("%s DSB2 prg region mismatch: %+v", name, hdr.Regions[6])
		}
		if hdr.Regions[7].BankBOffset != BankBDsb2MpegOffset || hdr.Regions[7].ByteLen != BankBDsb2MpegBankSize {
			t.Fatalf("%s DSB2 mpeg region mismatch: %+v", name, hdr.Regions[7])
		}
		// epr-20641.2 raw low-byte-first 68000 vector table starts f0 00 fe ff 00 00 00 05.
		wantVec := []byte{0xf0, 0x00, 0xfe, 0xff, 0x00, 0x00, 0x00, 0x05}
		if !bytes.Equal(built.Sections[6][:8], wantVec) {
			t.Fatalf("%s DSB2 prg[0:8] = %x, want %x", name, built.Sections[6][:8], wantVec)
		}
		// mpr-20637.57 raw MPEG file order starts cd 0c 9a 19.
		wantMpeg := []byte{0xcd, 0x0c, 0x9a, 0x19}
		if !bytes.Equal(built.Sections[7][:4], wantMpeg) {
			t.Fatalf("%s DSB2 mpeg[0:4] = %x, want %x", name, built.Sections[7][:4], wantMpeg)
		}
	}
}

func TestModel3RemainingDSB2Sets(t *testing.T) {
	cases := []struct {
		zipName  string
		setName  string
		wantMode uint32
		wantKey  uint32
		wantP1   uint32
		wantBlen uint32
		wantSlen uint32
	}{
		{"daytona2.zip", "daytona2", InputModeVehicleShift4, 0x29250e16, VehicleShift4InitSysP1, BankBBankedCromMaxSize, BankBSoundSamplesMaxSize},
		{"dayto2pe.zip", "dayto2pe", InputModeVehicleShift4, 0x29222cc4, VehicleShift4InitSysP1, BankBBankedCromMaxSize, BankBSoundSamplesMaxSize},
		{"swtrilgy.zip", "swtrilgy", InputModeAnalogJoystick, 0x31272a01, StdStep2InitSysP1, BankBBankedCromSize, BankBSoundSamplesSize},
		{"swtrilgy.zip", "swtrilgya", InputModeAnalogJoystick, 0x31272a01, StdStep2InitSysP1, BankBBankedCromSize, BankBSoundSamplesSize},
		{"swtrilgy.zip", "swtrilgyp", InputModeAnalogJoystick, 0x31272a01, StdStep2InitSysP1, BankBBankedCromSize, BankBSoundSamplesSize},
		{"spikeout.zip", "spikeout", InputModeVF3, 0x292f2b04, StdStep2InitSysP1, BankBBankedCromMaxSize, BankBSoundSamplesMaxSize},
		{"spikeofe.zip", "spikeofe", InputModeVF3, 0x29236fc8, StdStep2InitSysP1, BankBBankedCromMaxSize, BankBSoundSamplesMaxSize},
	}
	for _, tc := range cases {
		s := LookupSet(tc.setName)
		if s == nil {
			t.Fatalf("LookupSet(%q) returned nil", tc.setName)
		}
		if s.Stepping != Stepping21 || s.InputMode != tc.wantMode || s.EncryptionKey != tc.wantKey || s.InitSysP1 != tc.wantP1 {
			t.Fatalf("%s metadata mismatch: step=%d mode=%d key=0x%x p1=0x%x", tc.setName, s.Stepping, s.InputMode, s.EncryptionKey, s.InitSysP1)
		}
		romPath := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms/" + tc.zipName
		if !fileExists(romPath) {
			t.Logf("skipping %s (ROM absent)", tc.setName)
			continue
		}
		zr, err := zip.OpenReader(romPath)
		if err != nil {
			t.Fatalf("open %s: %v", romPath, err)
		}
		built, err := s.BuildFromZIPs(context.Background(), []*zip.Reader{&zr.Reader})
		zr.Close()
		if err != nil {
			t.Fatalf("%s BuildFromZIPs: %v", tc.setName, err)
		}
		hdr, err := ParseHeader(built.Header)
		if err != nil {
			t.Fatalf("%s ParseHeader: %v", tc.setName, err)
		}
		if len(hdr.Regions) != 8 {
			t.Fatalf("%s regions = %d, want 8", tc.setName, len(hdr.Regions))
		}
		if hdr.Regions[4].ByteLen != tc.wantSlen || hdr.Regions[5].ByteLen != tc.wantBlen {
			t.Fatalf("%s snd/banked len = (%d, %d), want (%d, %d)", tc.setName, hdr.Regions[4].ByteLen, hdr.Regions[5].ByteLen, tc.wantSlen, tc.wantBlen)
		}
		if hdr.Regions[6].BankBOffset != BankBDsb2PrgOffset || hdr.Regions[7].BankBOffset != BankBDsb2MpegOffset {
			t.Fatalf("%s DSB2 regions mismatch: %+v %+v", tc.setName, hdr.Regions[6], hdr.Regions[7])
		}
		for _, p := range s.Patches {
			got := binary.BigEndian.Uint32(built.Sections[0][p.Offset : p.Offset+4])
			if got != p.Value {
				t.Fatalf("%s patch @ 0x%x = 0x%08x, want 0x%08x", tc.setName, p.Offset, got, p.Value)
			}
		}
	}
}

func TestModel3DirtDevils3ChipSamples(t *testing.T) {
	romPath := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms/dirtdvls.zip"
	if !fileExists(romPath) {
		t.Skipf("real ROM %s absent", romPath)
	}
	zr, err := zip.OpenReader(romPath)
	if err != nil {
		t.Fatalf("open %s: %v", romPath, err)
	}
	defer zr.Close()
	for _, name := range []string{"dirtdvls", "dirtdvlsu", "dirtdvlsau", "dirtdvlsj", "dirtdvlsg"} {
		s := LookupSet(name)
		if s == nil {
			t.Fatalf("LookupSet(%q) returned nil", name)
		}
		if s.Stepping != Stepping21 || s.EncryptionKey != 0x29290f17 || s.InputMode != InputModeVehicleShiftUpDown || s.InitSysP1 != VehicleShiftUpDownInitSysP1 {
			t.Fatalf("%s metadata mismatch: %+v", name, s)
		}
		if len(s.Patches) != 2 || s.Patches[0] != (CromPatch{Offset: 0x000830, Value: 0x7C051800}) || s.Patches[1] != (CromPatch{Offset: 0x700A28, Value: 0x7C083800}) {
			t.Fatalf("%s patches mismatch: %+v", name, s.Patches)
		}
		if !s.HasAllROMs(&zr.Reader) {
			t.Fatalf("%s missing ROMs in %s", name, romPath)
		}
	}
	built, err := LookupSet("dirtdvls").BuildFromZIPs(context.Background(), []*zip.Reader{&zr.Reader})
	if err != nil {
		t.Fatalf("dirtdvls BuildFromZIPs: %v", err)
	}
	hdr, err := ParseHeader(built.Header)
	if err != nil {
		t.Fatalf("dirtdvls ParseHeader: %v", err)
	}
	if len(hdr.Regions) != 6 {
		t.Fatalf("dirtdvls regions = %d, want 6", len(hdr.Regions))
	}
	for _, want := range []CromPatch{{Offset: 0x000830, Value: 0x7C051800}, {Offset: 0x700A28, Value: 0x7C083800}} {
		if got := binary.BigEndian.Uint32(built.Sections[0][want.Offset : want.Offset+4]); got != want.Value {
			t.Fatalf("dirtdvls fixed_crom[0x%x] = 0x%08x, want 0x%08x", want.Offset, got, want.Value)
		}
	}
	sndReg := hdr.Regions[4]
	if sndReg.BankBOffset != BankBSoundSamplesOffset || sndReg.ByteLen != BankBSoundSamplesMaxSize || sndReg.MirrorOffset != 0 {
		t.Fatalf("dirtdvls sound samples region = %+v, want 16 MiB unmirrored at 0x%x", sndReg, BankBSoundSamplesOffset)
	}
	// Verify the 4th 4 MiB sound sample slot is zero-padded.
	for i, b := range built.Sections[4][12<<20 : 16<<20] {
		if b != 0 {
			t.Fatalf("dirtdvls sound sample pad byte at 0x%x = 0x%02x, want 0", (12<<20)+i, b)
		}
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
