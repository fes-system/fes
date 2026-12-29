package catalogmanager

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/bundledfirmware"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

type fakeFirmwareKit struct {
	held      map[string]string
	cores     map[string]bool
	installed map[string][]byte
	reads     int
	fail      error
}

func (f *fakeFirmwareKit) CatalogFirmware(context.Context) (map[string]string, error) {
	f.reads++
	out := map[string]string{}
	for k, v := range f.held {
		out[k] = v
	}
	return out, nil
}

func (f *fakeFirmwareKit) FirmwareCores(context.Context) (map[string]bool, error) {
	return f.cores, nil
}

func (f *fakeFirmwareKit) InstallCatalogFirmware(_ context.Context, id string, archive []byte) error {
	if f.fail != nil {
		return f.fail
	}
	f.installed[id] = archive
	return nil
}

// firmwareArchive packs a real object whose manifest repeats fw.
func firmwareArchive(t *testing.T, fw corecatalog.FirmwareV2) []byte {
	t.Helper()
	image := []byte("image of " + fw.ID)
	sum := sha256.Sum256(image)
	data, err := bundledfirmware.Archive(bundledfirmware.Firmware{
		Manifest: bundledfirmware.Manifest{
			Format: bundledfirmware.Format, Kind: fw.Kind, ID: fw.ID, Name: fw.Name, Version: fw.Version,
			CoreID: fw.CoreID, ROMID: fw.ROMID, File: "image.bin", Size: int64(len(image)), SHA256: hex.EncodeToString(sum[:]),
			Licence: fw.Licence, LicenceName: fw.LicenceName, Notice: "Test notice.",
			Origins: []bundledfirmware.Location{{URL: "https://example.invalid/a.zip", SHA256: strings.Repeat("a", 64)}},
		},
		Image: image,
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// firmwareSource writes a real archive for each entry and fills in its
// url, digest and size. archive, when set, replaces what an entry's
// archive holds.
func firmwareSource(t *testing.T, archive func(corecatalog.FirmwareV2) []byte, entries ...corecatalog.FirmwareV2) (string, []corecatalog.FirmwareV2) {
	t.Helper()
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "blobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range entries {
		if entries[i].Name == "" {
			entries[i].Name = "Test " + entries[i].ID
		}
		entries[i].Licence, entries[i].LicenceName = "GPL-2.0-or-later", "GNU General Public License v2 or later"
		var data []byte
		if archive != nil {
			data = archive(entries[i])
		} else {
			data = firmwareArchive(t, entries[i])
		}
		sum := sha256.Sum256(data)
		entries[i].URL = "blobs/" + entries[i].ID + ".tar"
		entries[i].SHA256, entries[i].Size = hex.EncodeToString(sum[:]), int64(len(data))
		if err := os.WriteFile(filepath.Join(base, "blobs", entries[i].ID+".tar"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return base, entries
}

func TestRecordInstalledCoresInstallsMissingFirmware(t *testing.T) {
	base, fws := firmwareSource(t, func(fw corecatalog.FirmwareV2) []byte {
		if fw.Kind != bundledfirmware.KindSoundFont {
			return firmwareArchive(t, fw)
		}
		image := append([]byte("RIFF\x10\x00\x00\x00sfbk"), []byte("soundfont body")...)
		sum := sha256.Sum256(image)
		data, err := bundledfirmware.Archive(bundledfirmware.Firmware{
			Manifest: bundledfirmware.Manifest{
				Format: bundledfirmware.Format, Kind: fw.Kind, ID: fw.ID, Name: fw.Name, Version: fw.Version,
				CoreID: fw.CoreID, File: "TimGM6mb.sf2", Size: int64(len(image)), SHA256: hex.EncodeToString(sum[:]),
				Licence: fw.Licence, LicenceName: fw.LicenceName, Notice: "Test notice.",
				Origins: []bundledfirmware.Location{{URL: "https://example.invalid/sf.tar.gz", SHA256: strings.Repeat("a", 64)}},
			},
			Image: image,
		})
		if err != nil {
			t.Fatal(err)
		}
		return data
	},
		corecatalog.FirmwareV2{ID: "emutos-192us", Kind: "firmware", CoreID: "fes.atari-st", ROMID: "atari-st-firmware", Version: "1.4"},
		corecatalog.FirmwareV2{ID: "amstrad-spectrum-48k", Kind: "firmware", CoreID: "fes.spectrum", ROMID: "spectrum-firmware", Version: "1"},
		corecatalog.FirmwareV2{ID: "freedos-xt-360", Kind: "disk", CoreID: "fes.pcxt-dos", Version: "1.4"},
		corecatalog.FirmwareV2{ID: "timgm6mb", Kind: "soundfont", CoreID: "fes.pc386", Version: "1.3"},
	)
	idx := corecatalog.IndexV2{
		Cores:    []corecatalog.CoreV2{{CoreID: "fes.atari-st"}, {CoreID: "fes.spectrum"}, {CoreID: "fes.pcxt-dos"}, {CoreID: "fes.pc386"}},
		Firmware: fws,
	}
	kit := &fakeFirmwareKit{held: map[string]string{"amstrad-spectrum-48k": "1"}, installed: map[string][]byte{}}
	mgr := &Manager{
		remote:   &corecatalog.RemoteClient{},
		coreInfo: coreinfo.New(filepath.Join(t.TempDir(), "core-info")),
		firmware: kit,
		sources:  []SourceState{{Source: corecatalog.Source{ID: "official", BaseURL: base, Enabled: true}, Index: &idx}},
		jobs:     map[string]*jobEntry{},
	}
	// The PC/XT is not installed; the Spectrum's ROM is already held.
	if err := mgr.RecordInstalledCores(context.Background(), map[string]string{"fes.atari-st": "p1", "fes.spectrum": "p2", "fes.pc386": "p3"}, ""); err != nil {
		t.Fatal(err)
	}
	if len(kit.installed) != 2 || kit.installed["emutos-192us"] == nil || kit.installed["timgm6mb"] == nil {
		t.Fatalf("installed %v", kit.installed)
	}
	if kit.reads != 1 {
		t.Fatalf("read the kit's firmware %d times, want once", kit.reads)
	}

	// A newer version is installed again; a failure is reported.
	kit.held = map[string]string{"emutos-192us": "1.3", "amstrad-spectrum-48k": "1"}
	kit.fail = errors.New("disk full")
	if err := mgr.RecordInstalledCores(context.Background(), map[string]string{"fes.atari-st": "p1"}, ""); err == nil {
		t.Fatal("a failed firmware install was not reported")
	}
}

func TestFirmwareItemsSayWhatTheKitHolds(t *testing.T) {
	idx := corecatalog.IndexV2{Firmware: []corecatalog.FirmwareV2{{ID: "a", CoreID: "fes.x"}, {ID: "b", CoreID: "fes.x"}, {ID: "c", CoreID: "fes.y"}}}
	got := firmwareItems(idx, "fes.x", map[string]string{"a": "1"})
	if len(got) != 2 || got[0].State != rooms.CatalogFirmwareHeld || got[1].State != rooms.CatalogFirmwareMissing {
		t.Fatalf("known: %+v", got)
	}
	if got := firmwareItems(idx, "fes.x", nil); got[0].State != "" || got[1].State != "" {
		t.Fatalf("not known: %+v", got)
	}
}

func TestInstallFirmwareRefusesADamagedArchive(t *testing.T) {
	base, fws := firmwareSource(t, nil, corecatalog.FirmwareV2{ID: "emutos-192us", Kind: "firmware", CoreID: "fes.atari-st", ROMID: "atari-st-firmware", Version: "1.4"})
	if err := os.WriteFile(filepath.Join(base, "blobs", "emutos-192us.tar"), []byte("damaged"), 0o644); err != nil {
		t.Fatal(err)
	}
	idx := corecatalog.IndexV2{Firmware: fws}
	kit := &fakeFirmwareKit{installed: map[string][]byte{}}
	mgr := &Manager{remote: &corecatalog.RemoteClient{}, firmware: kit}
	if err := mgr.installFirmware(context.Background(), corecatalog.Source{ID: "official", BaseURL: base}, idx, "fes.atari-st", map[string]string{}); err == nil || len(kit.installed) != 0 {
		t.Fatalf("installed a damaged archive: %v", err)
	}
}

// An archive that is sound and matches its digest, but whose manifest
// names another core, is refused before it reaches the kit (ADR 0014).
func TestInstallFirmwareRefusesAnArchiveForAnotherEntry(t *testing.T) {
	entry := corecatalog.FirmwareV2{ID: "emutos-192us", Kind: "firmware", CoreID: "fes.atari-st", ROMID: "atari-st-firmware", Version: "1.4"}
	base, fws := firmwareSource(t, func(fw corecatalog.FirmwareV2) []byte {
		fw.CoreID, fw.ROMID = "fes.spectrum", "spectrum-firmware"
		return firmwareArchive(t, fw)
	}, entry)
	idx := corecatalog.IndexV2{Firmware: fws}
	kit := &fakeFirmwareKit{installed: map[string][]byte{}}
	mgr := &Manager{remote: &corecatalog.RemoteClient{}, firmware: kit}
	err := mgr.installFirmware(context.Background(), corecatalog.Source{ID: "official", BaseURL: base}, idx, "fes.atari-st", map[string]string{})
	if err == nil || !strings.Contains(err.Error(), "does not match") || len(kit.installed) != 0 {
		t.Fatalf("installed an archive for another entry: %v", err)
	}
}
