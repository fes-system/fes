package fogcast

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// snesCartridge is a cartridge whose header at at names mapper, chip and
// company, and whose reset vector points at a first opcode.
func snesCartridge(size, at int, mapper, kind, romSize, company byte) []byte {
	rom := make([]byte, size)
	h := rom[at:]
	copy(h, "FES TEST CARTRIDGE   ")
	h[snesMapper], h[snesROMType], h[snesROMSize], h[snesRegion], h[snesCompany] = mapper, kind, romSize, 1, company
	h[snesChecksum], h[snesChecksum+1], h[snesComplement], h[snesComplement+1] = 0x34, 0x12, 0xcb, 0xed
	h[snesResetVector+1] = 0x80
	rom[at&^0x7fff] = 0x78
	return rom
}

func TestSNESCartridgeChipFollowsTheHeader(t *testing.T) {
	competition := snesCartridge(1<<20, 0x7fc0, 0x20, 0, 10, 0x33)
	copy(competition[0x7fc0:], snesCompetitionTitles[2])
	competition[0x7fc0+snesResetVector+1] = 0x80
	sufami := snesCartridge(1<<20, 0x7fc0, 0x20, 3, 10, 0x33)
	copy(sufami, "BANDAI SFC-ADX")
	for name, test := range map[string]struct {
		rom  []byte
		want string
	}{
		"no chip":         {snesCartridge(1<<20, 0x7fc0, 0x20, 2, 10, 0x33), ""},
		"Super FX":        {snesCartridge(1<<20, 0x7fc0, 0x20, 0x13, 10, 0x33), ""},
		"Cx4":             {snesCartridge(1<<20, 0x7fc0, 0x20, 0xf3, 10, 0x33), ""},
		"DSP-1":           {snesCartridge(1<<20, 0x7fc0, 0x20, 3, 10, 0x33), "snes_dsp1"},
		"DSP-1B HiROM":    {snesCartridge(1<<20, 0xffc0, 0x21, 3, 10, 0x33), "snes_dsp1b"},
		"DSP-1B fast":     {snesCartridge(1<<20, 0xffc0, 0x31, 5, 10, 0x33), "snes_dsp1b"},
		"DSP-1B LoROM":    {snesCartridge(1<<20, 0x7fc0, 0x30, 5, 10, 0x33), "snes_dsp1b"},
		"DSP-2":           {snesCartridge(1<<20, 0x7fc0, 0x20, 5, 10, 0x33), "snes_dsp2"},
		"DSP-3":           {snesCartridge(1<<20, 0x7fc0, 0x30, 5, 10, 0xb2), "snes_dsp3"},
		"DSP-4":           {snesCartridge(1<<20, 0x7fc0, 0x30, 3, 10, 0x33), "snes_dsp4"},
		"ST010":           {snesCartridge(1<<20, 0x7fc0, 0x30, 0xf6, 10, 0x33), "snes_st010"},
		"ST011":           {snesCartridge(1<<19, 0x7fc0, 0x30, 0xf6, 9, 0x33), "snes_st011"},
		"competition":     {competition, "snes_dsp1"},
		"Sufami Turbo":    {sufami, ""},
		"32 KiB":          {snesCartridge(1<<15, 0x7fc0, 0x20, 0, 5, 0x33), ""},
		"no header":       {make([]byte, 1<<20), ""},
		"a few bytes":     {[]byte{1, 2, 3}, ""},
		"an empty stream": {nil, ""},
	} {
		if got := snesCartridgeChip(test.rom); got != test.want {
			t.Errorf("%s: chip %q, want %q", name, got, test.want)
		}
	}
}

// stubSNESChips gives every chip a made-up program and returns the dump of
// each, low byte first.
func stubSNESChips(t *testing.T) map[string][]byte {
	t.Helper()
	real := snesChips
	t.Cleanup(func() { snesChips = real })
	snesChips = append([]snesChip(nil), real...)
	dumps := map[string][]byte{}
	for n := range snesChips {
		chip := &snesChips[n]
		dump := make([]byte, chip.programWords*3+chip.dataWords*2)
		for i := range snesChipProgramWords * 3 {
			dump[i] = byte(i*7 + n)
		}
		for i := chip.programWords * 3; i < len(dump); i++ {
			dump[i] = byte(i*5 + n)
		}
		var image []byte
		for i := range snesChipProgramWords {
			image = append(image, dump[3*i], dump[3*i+1], dump[3*i+2], 0)
		}
		image = append(image, dump[chip.programWords*3:]...)
		sum := sha256.Sum256(image)
		chip.digest = hex.EncodeToString(sum[:])
		dumps[chip.id] = dump
	}
	return dumps
}

func TestSNESChipDumpLayouts(t *testing.T) {
	for id, little := range stubSNESChips(t) {
		chip, _ := snesChipByID(id)
		want := snesChipImage(little, chip)
		if len(want) != snesChipProgramWords*4+chip.dataWords*2 {
			t.Fatalf("%s: %d byte image", id, len(want))
		}
		var big, mame []byte
		for i := 0; i < chip.programWords*3; i += 3 {
			big = append(big, little[i+2], little[i+1], little[i])
			mame = append(mame, little[i+2], little[i+1], little[i], 0xff)
		}
		for i := chip.programWords * 3; i < len(little); i += 2 {
			big = append(big, little[i+1], little[i])
			mame = append(mame, little[i+1], little[i])
		}
		if !bytes.Equal(snesChipImage(big, chip), want) || !bytes.Equal(snesChipImage(mame, chip), want) {
			t.Errorf("%s: a big-endian or MAME dump differs", id)
		}
		little[0] ^= 1
		if snesChipImage(little, chip) != nil || snesChipImage(little[1:], chip) != nil {
			t.Errorf("%s: a wrong file was taken", id)
		}
	}
}

func snesPort(chips ...string) corepackage.Descriptor {
	d := corepackage.Descriptor{Format: 6, Core: corepackage.Core{ID: "mister.snes", Name: "SNES", System: "snes"},
		ABI: corepackage.Contract{ID: "fes.mister-shell", Major: 1, Minor: 2}, Firmware: &corepackage.FirmwareDeclaration{}}
	for _, id := range chips {
		chip, _ := snesChipByID(id)
		name := strings.TrimPrefix(id, "snes_")
		data := int64(chip.dataWords * 2)
		d.Firmware.Slots = append(d.Firmware.Slots, corepackage.FirmwareSlotDescriptor{ID: id, Delivery: snesChipDelivery,
			Files: []corepackage.FirmwareFileDescriptor{{Role: name, TargetIndex: 0x80, Candidates: []string{name + ".rom", name + ".bin"},
				Sizes: []int64{int64(chip.programWords)*3 + data, int64(chip.programWords)*4 + data}}}})
	}
	return d
}

func TestSNESGameTakesOnlyItsOwnChip(t *testing.T) {
	dumps := stubSNESChips(t)
	dir := t.TempDir()
	files := map[string]string{}
	var ids []string
	for _, chip := range snesChips {
		ids = append(ids, chip.id)
		files[chip.id] = filepath.Join(dir, chip.id)
		if err := os.WriteFile(files[chip.id], dumps[chip.id], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	port := snesPort(ids...)
	launch := func(files map[string]string, rom []byte) ([]byte, error) {
		out, err := withMisterBootROMs(port, files, &coreEntryMedia{ReadCloser: io.NopCloser(bytes.NewReader(rom)),
			size: int64(len(rom)), stream: true, extension: "sfc"})
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(out)
		if err != nil || int64(len(data)) != out.size {
			t.Fatalf("read %d of %d bytes: %v", len(data), out.size, err)
		}
		return data, nil
	}
	image := func(id string) []byte {
		chip, _ := snesChipByID(id)
		return snesChipImage(dumps[id], chip)
	}

	plain := snesCartridge(6<<20, 0x7fc0, 0x20, 2, 12, 0x33) // longer than the part read for its header
	for _, set := range []map[string]string{nil, files} {
		if got, err := launch(set, plain); err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("a game without a chip changed: %d bytes, %v", len(got), err)
		}
	}

	kart := snesCartridge(1<<19, 0xffc0, 0x31, 5, 9, 1)
	for _, rom := range [][]byte{kart, append(make([]byte, 512), kart...)} {
		want := append(encodeMisterBootPrefix([]resolvedBootFile{{index: 0x80, data: image("snes_dsp1b")}}), rom...)
		if got, err := launch(files, rom); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("DSP-1B game: %d bytes, want %d: %v", len(got), len(want), err)
		}
	}
	// Either revision of the DSP-1 runs a DSP-1 game.
	want := append(encodeMisterBootPrefix([]resolvedBootFile{{index: 0x80, data: image("snes_dsp1")}}), kart...)
	if got, err := launch(map[string]string{"snes_dsp1": files["snes_dsp1"]}, kart); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("DSP-1B game with a DSP-1: %d bytes, %v", len(got), err)
	}

	_, err := launch(map[string]string{"snes_dsp2": files["snes_dsp2"]}, kart)
	if apiCode(err) != protocol.CodeBadRequest || !strings.Contains(err.Error(), "DSP-1B chip") || !strings.Contains(err.Error(), "put dsp1b.rom or dsp1.rom in the BIOS folder") {
		t.Fatalf("missing chip: %v", err)
	}
	// The user reads the host's words through the API, not "request is invalid".
	var missing *protocol.APIError
	if !errors.As(err, &missing) {
		t.Fatalf("missing chip: %v", err)
	}
	if message, phase := SafeTargetDiagnostic(missing); message != missing.Message || phase != "admission" {
		t.Fatalf("missing chip told as %q in %q", message, phase)
	}
	var relayed *protocol.APIError
	if !errors.As(canonicalRemoteError(err, protocol.CodeInternal), &relayed) || !relayed.ForUser || relayed.Message != missing.Message {
		t.Fatalf("missing chip relayed as %+v", relayed)
	}
	// A launch answers with corePackageRequestFailure, and the command line
	// prints the message of an admission refusal only.
	var launched *protocol.APIError
	if !errors.As(corePackageRequestFailure(err), &launched) || !launched.ForUser || launched.Phase != "admission" || launched.Message != missing.Message {
		t.Fatalf("missing chip launched as %+v", launched)
	}
	if !errors.As(corePackageRequestFailure(protocol.FirmwareAdmissionError("other")), &launched) || launched.Phase != "request" {
		t.Fatalf("another refusal launched as %+v", launched)
	}
	if _, err = launch(map[string]string{"snes_dsp1b": files["snes_dsp2"]}, kart); apiCode(err) != protocol.CodeBadRequest || !strings.Contains(err.Error(), "not a DSP-1B chip ROM") {
		t.Fatalf("wrong chip file: %v", err)
	}
	if _, err = launch(files, snesCartridge(1<<19, 0x7fc0, 0x30, 0xf6, 9, 0x33)); apiCode(err) != protocol.CodeUnsupportedOperation {
		t.Fatalf("ST011: %v", err)
	}

	// A package built with its chips declares no slot and gets the game alone.
	port = corepackage.Descriptor{Format: 2, Core: port.Core, ABI: port.ABI}
	if got, err := launch(files, kart); err != nil || !bytes.Equal(got, kart) {
		t.Fatalf("older package: %d bytes, %v", len(got), err)
	}
}

func TestSNESChipsAreFoundInTheGamesFolder(t *testing.T) {
	port := snesPort("snes_dsp1b", "snes_st010")
	parts := MisterBootROMParts(port)
	if len(parts) != 2 || parts[0].Label != "DSP-1B chip" || !parts[0].Optional || parts[1].ID != "snes_st010" {
		t.Fatalf("parts %+v", parts)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "dsp1b.bin"), make([]byte, 10240), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := findMisterBootSlot(port.Firmware.Slots[0], []string{dir}, true); got != filepath.Join(dir, "dsp1b.bin") {
		t.Fatalf("found %q", got)
	}
}

func TestSNESOptionalChipUsesBuiltinOrUserOverride(t *testing.T) {
	dumps := stubSNESChips(t)
	dir := t.TempDir()
	files := map[string]string{}
	for _, id := range []string{"snes_dsp1", "snes_dsp1b", "snes_dsp2"} {
		files[id] = filepath.Join(dir, id)
		if err := os.WriteFile(files[id], dumps[id], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	port := snesPort("snes_dsp1", "snes_dsp1b", "snes_dsp2")
	port.Firmware.Slots[0].Delivery = snesChipOptionalDelivery
	port.Firmware.Slots[1].Delivery = snesChipOptionalDelivery

	launch := func(f map[string]string, rom []byte) ([]byte, error) {
		out, err := withMisterBootROMs(port, f, &coreEntryMedia{
			ReadCloser: io.NopCloser(bytes.NewReader(rom)),
			size:       int64(len(rom)), stream: true, extension: "sfc",
		})
		if err != nil {
			return nil, err
		}
		return io.ReadAll(out)
	}
	image := func(id string) []byte {
		chip, _ := snesChipByID(id)
		return snesChipImage(dumps[id], chip)
	}

	kart := snesCartridge(1<<19, 0xffc0, 0x31, 5, 9, 1)
	if got, err := launch(nil, kart); err != nil || !bytes.Equal(got, kart) {
		t.Fatalf("optional DSP-1B without file: %d bytes, %v", len(got), err)
	}
	want := append(encodeMisterBootPrefix([]resolvedBootFile{{index: 0x80, data: image("snes_dsp1b")}}), kart...)
	if got, err := launch(files, kart); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("optional DSP-1B with override: %d bytes, want %d: %v", len(got), len(want), err)
	}
	if _, err := launch(map[string]string{"snes_dsp1b": files["snes_dsp2"]}, kart); apiCode(err) != protocol.CodeBadRequest {
		t.Fatalf("optional DSP-1B with wrong file: %v", err)
	}

	dungeon := snesCartridge(1<<19, 0x7fc0, 0x20, 5, 9, 0x33)
	if _, err := launch(nil, dungeon); apiCode(err) != protocol.CodeBadRequest || !strings.Contains(err.Error(), "DSP-2 chip") {
		t.Fatalf("required DSP-2 without file: %v", err)
	}

	parts := MisterBootROMParts(port)
	if len(parts) != 3 || !parts[1].Optional {
		t.Fatalf("parts %+v", parts)
	}
}
