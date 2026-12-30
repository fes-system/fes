// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/sources/software/corepackage"
)

func testUploadBuild() corepackage.Build {
	return corepackage.Build{
		ID:           "0123456789abcdef0123456789abcdef",
		Repository:   "https://example.invalid/fes",
		Revision:     "0123456789abcdef0123456789abcdef01234567",
		RecipeSHA256: strings.Repeat("a", 64),
		Toolchain:    "quartus-pro-26.3",
	}
}

func testFormat2DE25Package(t *testing.T, coreID string, interfaces []corepackage.Interface, payloadSize int) ([]byte, string) {
	t.Helper()
	payload := bytes.Repeat([]byte{0x5a}, payloadSize)
	pSum := sha256.Sum256(payload)
	d := corepackage.Descriptor{
		Format:     2,
		Core:       corepackage.Core{ID: coreID, Name: coreID, Description: "test core", Version: "1.0.0"},
		Target:     corepackage.Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: "de25-linux-computer-v1"},
		ABI:        corepackage.Contract{ID: "fes.computer", Major: 1, Minor: 1},
		Build:      testUploadBuild(),
		Interfaces: interfaces,
		Payload:    corepackage.Payload{File: "core.rbf", Size: int64(len(payload)), SHA256: hex.EncodeToString(pSum[:])},
	}
	archive, insp, err := corepackage.BuildFormat2Archive(d, payload)
	if err != nil {
		t.Fatalf("BuildFormat2Archive(%s): %v", coreID, err)
	}
	return archive, insp.PackageID
}

func testFormat3FirmwareUploadPackage(t *testing.T, coreID string, romSize int64, interfaces []corepackage.Interface) ([]byte, []byte, string) {
	t.Helper()
	payload := bytes.Repeat([]byte{0x3c}, 1024)
	pSum := sha256.Sum256(payload)
	pHex := hex.EncodeToString(pSum[:])
	romMap, err := json.Marshal(struct {
		Format     int64  `json:"format"`
		Device     string `json:"device"`
		Encoding   string `json:"encoding"`
		BaseSHA256 string `json:"base_sha256"`
		SourceSize int64  `json:"source_size"`
	}{
		Format:     1,
		Device:     "A5EB013BB23BE4SCS",
		Encoding:   "gp-firmware-upload-v1",
		BaseSHA256: pHex,
		SourceSize: romSize,
	})
	if err != nil {
		t.Fatalf("marshal romMap: %v", err)
	}
	mSum := sha256.Sum256(romMap)
	mHex := hex.EncodeToString(mSum[:])
	var manifestBuf strings.Builder
	fmt.Fprintf(&manifestBuf, `format = 3

[core]
id = %q
name = %q
description = "test core"
version = "1.0.0"

[target]
platform = "de25_nano"
device = "A5EB013BB23BE4SCS"
programming_profile = "de25-linux-computer-v1"

[payload]
file = "core.rbf"
size = %d
sha256 = %q

[abi]
id = "fes.computer"
major = 1
minor = 0

[rom]
id = "boot"
role = "firmware"
source_size = %d
file = "rom-map.json"
size = %d
sha256 = %q

[[interfaces]]
id = "fes.fabric.firmware-upload"
major = 1
minor = 0
required = true
`, coreID, coreID, len(payload), pHex, romSize, len(romMap), mHex)
	for _, iface := range interfaces {
		fmt.Fprintf(&manifestBuf, `
[[interfaces]]
id = %q
major = %d
minor = %d
required = %t
`, iface.ID, iface.Major, iface.Minor, iface.Required)
	}
	fmt.Fprintf(&manifestBuf, `
[build]
id = "0123456789abcdef0123456789abcdef"
repository = "https://example.invalid/fes"
revision = "0123456789abcdef0123456789abcdef01234567"
recipe_sha256 = %q
toolchain = "quartus-pro-26.3"
`, strings.Repeat("a", 64))
	manifest := []byte(manifestBuf.String())
	var buf bytes.Buffer
	buf.Write(canonicalTarHeader("manifest.toml", int64(len(manifest))))
	buf.Write(manifest)
	if rem := len(manifest) % 512; rem != 0 {
		buf.Write(make([]byte, 512-rem))
	}
	buf.Write(canonicalTarHeader("core.rbf", int64(len(payload))))
	buf.Write(payload)
	if rem := len(payload) % 512; rem != 0 {
		buf.Write(make([]byte, 512-rem))
	}
	buf.Write(canonicalTarHeader("rom-map.json", int64(len(romMap))))
	buf.Write(romMap)
	if rem := len(romMap) % 512; rem != 0 {
		buf.Write(make([]byte, 512-rem))
	}
	buf.Write(make([]byte, 1024))
	archive := buf.Bytes()
	insp, err := corepackage.RetainArchive(context.Background(), int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatalf("RetainArchive format 3: %v", err)
	}
	rom := bytes.Repeat([]byte{0x77}, int(romSize))
	return archive, rom, insp.Inspection().PackageID
}

type uploadTestLease struct {
	r sdcontrol.Receipt
}

func (l *uploadTestLease) LastReceipt() (sdcontrol.Receipt, bool) { return l.r, true }
func (l *uploadTestLease) Quiesce() error {
	l.r.Generation++
	l.r.Active = false
	l.r.Prepared = false
	return nil
}
func (l *uploadTestLease) Resume() error {
	l.r.Generation += 2
	l.r.Active = true
	l.r.Prepared = true
	return nil
}

func TestParseUploadedCoreFormatsAndRetainUploaded(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	lease := &uploadTestLease{r: sdcontrol.Receipt{Owner: 7, Generation: 1, Active: true, Prepared: true}}
	store, err := New(fstest.MapFS{}, lease)
	if err != nil {
		t.Fatalf("New(store): %v", err)
	}

	// 1. Format-2 raw .fcore upload + RetainUploaded -> Contain lifecycle.
	zxArchive, zxPkgID := testFormat2DE25Package(t, "fes.zx81", []corepackage.Interface{
		{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0, Required: true},
	}, 1024)
	up2, err := ParseUploadedCore(ctx, int64(len(zxArchive)), bytes.NewReader(zxArchive))
	if err != nil {
		t.Fatalf("ParseUploadedCore(format2): %v", err)
	}
	if up2.Archive == nil || up2.Archive.Inspection().PackageID != zxPkgID || up2.Linked != nil {
		t.Fatalf("unexpected format2 UploadedSelection: %+v", up2)
	}
	sel, err := store.RetainUploaded(ctx, up2)
	if err != nil {
		t.Fatalf("RetainUploaded(format2): %v", err)
	}
	handoff, err := store.Contain(sel)
	if err != nil {
		t.Fatalf("Contain(format2): %v", err)
	}
	if gotSel, err := handoff.Selection(); err != nil || gotSel.Inspection().PackageID != zxPkgID {
		t.Fatalf("handoff.Selection = %v err=%v", gotSel, err)
	}
	if err := store.Resume(); err != nil {
		t.Fatalf("Resume after contain: %v", err)
	}

	// 2. Format-3 ROMInput upload (with Atari ST initial media).
	stPkg, stROM, stPkgID := testFormat3FirmwareUploadPackage(t, "fes.atari-st", 196608, []corepackage.Interface{
		{ID: "fes.media.atari-st-floppy", Major: 1, Minor: 0, Required: true},
		{ID: "fes.media.atari-st-floppy-write", Major: 1, Minor: 0, Required: true},
	})
	stDisk := bytes.Repeat([]byte{0xa5}, 737280)
	stDisk[0] = 0xeb
	stSum := sha256Hex(stDisk)
	romInputBytes, err := corepackage.WriteROMInput(corepackage.ROMInput{
		Package: stPkg,
		ROM:     stROM,
		InitialMedia: &corepackage.InitialMedia{
			GameID:      "st-demo",
			BaseMediaID: stSum,
			Unit:        0,
			Bytes:       stDisk,
		},
	})
	if err != nil {
		t.Fatalf("WriteROMInput: %v", err)
	}
	up3, err := ParseUploadedCore(ctx, int64(len(romInputBytes)), bytes.NewReader(romInputBytes))
	if err != nil {
		t.Fatalf("ParseUploadedCore(ROMInput): %v", err)
	}
	if up3.Archive.Inspection().PackageID != stPkgID || up3.Linked == nil ||
		up3.TapeFormat != AtariStFloppyFormat || !bytes.Equal(up3.Tape, stDisk) {
		t.Fatalf("unexpected ROMInput UploadedSelection: linked=%v format=%q len=%d",
			up3.Linked != nil, up3.TapeFormat, len(up3.Tape))
	}
	if sel3, err := store.RetainUploaded(ctx, up3); err != nil {
		t.Fatalf("RetainUploaded(ROMInput): %v", err)
	} else if !bytes.Equal(sel3.Tape(), stDisk) || sel3.TapeFormat() != AtariStFloppyFormat {
		t.Fatalf("selection tape mismatch: format=%q len=%d", sel3.TapeFormat(), len(sel3.Tape()))
	}

	// 3. PcxtInitialInput upload.
	pcxtPkg, pcxtPkgID := testFormat2DE25Package(t, "fes.pcxt-dos", []corepackage.Interface{
		{ID: "fes.media.pcxt-floppy", Major: 1, Minor: 0, Required: true},
		{ID: "fes.media.pcxt-floppy-write", Major: 1, Minor: 0, Required: true},
		{ID: "fes.persistence.words", Major: 1, Minor: 0, Required: true},
		{ID: "fes.pcxt.machine", Major: 1, Minor: 0, Required: true},
	}, 1024)
	pcxtImg := bytes.Repeat([]byte{0x11}, 368640)
	pcxtBytes, err := corepackage.WritePcxtInitialInput(corepackage.PcxtInitialInput{
		Package: pcxtPkg,
		Media: corepackage.InitialMedia{
			InterfaceID: "fes.media.pcxt-floppy",
			GameID:      "dos-demo",
			BaseMediaID: sha256Hex(pcxtImg),
			Unit:        0,
			Bytes:       pcxtImg,
		},
	})
	if err != nil {
		t.Fatalf("WritePcxtInitialInput: %v", err)
	}
	upPcxt, err := ParseUploadedCore(ctx, int64(len(pcxtBytes)), bytes.NewReader(pcxtBytes))
	if err != nil {
		t.Fatalf("ParseUploadedCore(PcxtInitialInput): %v", err)
	}
	if upPcxt.Archive.Inspection().PackageID != pcxtPkgID || upPcxt.TapeFormat != PcxtFloppyFormat || !bytes.Equal(upPcxt.Tape, pcxtImg) {
		t.Fatalf("unexpected PcxtInitialInput selection: pkg=%s format=%q len=%d",
			upPcxt.Archive.Inspection().PackageID, upPcxt.TapeFormat, len(upPcxt.Tape))
	}

	// 4. Reject truncated / tampered / raw format-3 inputs.
	if _, err := ParseUploadedCore(ctx, int64(len(zxArchive)), bytes.NewReader(zxArchive[:len(zxArchive)-10])); err == nil {
		t.Fatal("expected error for truncated upload")
	}
	if _, err := ParseUploadedCore(ctx, int64(len(stPkg)), bytes.NewReader(stPkg)); err == nil || !strings.Contains(err.Error(), "ROM input") {
		t.Fatalf("expected raw format-3 upload rejection, got %v", err)
	}
	inspected, err := ParseInspectedCore(ctx, int64(len(stPkg)), bytes.NewReader(stPkg))
	if err != nil || inspected.Archive == nil || inspected.Archive.Inspection().Descriptor.Format != 3 {
		t.Fatalf("ParseInspectedCore(raw format 3) = %+v, %v", inspected, err)
	}
	if _, err := store.RetainUploaded(ctx, inspected); err == nil {
		t.Fatal("a format-3 package without its ROM can be launched")
	}
	tampered := bytes.Clone(romInputBytes)
	tampered[len(tampered)-1200] ^= 0xff
	if _, err := ParseUploadedCore(ctx, int64(len(tampered)), bytes.NewReader(tampered)); err == nil {
		t.Fatal("expected error for tampered ROMInput")
	}
	if _, err := ParseUploadedCore(ctx, 0, bytes.NewReader(nil)); err == nil {
		t.Fatal("expected error for zero size")
	}

	// 5. Format-6 .fcore upload + RetainUploaded -> Contain lifecycle.
	f6Payload := bytes.Repeat([]byte{0x5a}, 1024)
	f6Sum := sha256.Sum256(f6Payload)
	f6Desc := corepackage.Descriptor{
		Format: 6,
		Core:   corepackage.Core{ID: "mister.gba", Name: "GBA", Version: "1.0.0", Description: "MiSTer GBA"},
		Target: corepackage.Target{
			Platform:           "de25_nano",
			Device:             "A5EB013BB23BE4SCS",
			ProgrammingProfile: "de25-mister-shell-v1",
		},
		Payload: corepackage.Payload{File: "core.rbf", Size: int64(len(f6Payload)), SHA256: hex.EncodeToString(f6Sum[:])},
		ABI:     corepackage.Contract{ID: "fes.mister-shell", Major: 1, Minor: 3},
		Interfaces: []corepackage.Interface{
			{ID: "fes.audio.pcm-s16-stereo-48k", Major: 1, Minor: 0, Required: true},
			{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0, Required: true},
		},
		Build: corepackage.Build{
			ID:           "0123456789abcdef0123456789abcdef",
			Repository:   "https://example.invalid/fes.git",
			Revision:     strings.Repeat("b", 40),
			RecipeSHA256: strings.Repeat("c", 64),
			Toolchain:    "quartus-pro 26.3",
		},
		Media: &corepackage.MediaDeclaration{
			Slots: []corepackage.MediaSlotDescriptor{{
				ID: "cart", Kind: "cartridge", Transport: "mister-ioctl",
				TargetIndex: 0, Required: true, Extensions: []string{".gba"},
				MinBytes: 1024, MaxBytes: 32 << 20,
			}},
		},
		Firmware: &corepackage.FirmwareDeclaration{
			Slots: []corepackage.FirmwareSlotDescriptor{{
				ID: "gba_bios", Delivery: "mister-ioctl",
				Files: []corepackage.FirmwareFileDescriptor{{
					Role: "bios", TargetIndex: 0,
					Candidates: []string{"gba_bios.bin"}, Sizes: []int64{16 << 10},
				}},
			}},
		},
	}
	f6Archive, f6Insp, err := corepackage.BuildFormat6Archive(f6Desc, f6Payload)
	if err != nil {
		t.Fatalf("BuildFormat6Archive: %v", err)
	}
	up6, err := ParseUploadedCore(ctx, int64(len(f6Archive)), bytes.NewReader(f6Archive))
	if err != nil {
		t.Fatalf("ParseUploadedCore(format6): %v", err)
	}
	if up6.Archive == nil || up6.Archive.Inspection().PackageID != f6Insp.PackageID || up6.Linked != nil {
		t.Fatalf("unexpected format6 UploadedSelection: %+v", up6)
	}
	sel6, err := store.RetainUploaded(ctx, up6)
	if err != nil {
		t.Fatalf("RetainUploaded(format6): %v", err)
	}
	handoff6, err := store.Contain(sel6)
	if err != nil {
		t.Fatalf("Contain(format6): %v", err)
	}
	if gotSel, err := handoff6.Selection(); err != nil || gotSel.Inspection().PackageID != f6Insp.PackageID {
		t.Fatalf("handoff6.Selection = %v err=%v", gotSel, err)
	}
	if err := store.Resume(); err != nil {
		t.Fatalf("Resume after format6 contain: %v", err)
	}
}
