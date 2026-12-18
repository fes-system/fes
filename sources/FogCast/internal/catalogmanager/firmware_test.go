package catalogmanager

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
)

type fakeFirmwareKit struct {
	held      map[string]string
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

func (f *fakeFirmwareKit) InstallCatalogFirmware(_ context.Context, id string, archive []byte) error {
	if f.fail != nil {
		return f.fail
	}
	f.installed[id] = archive
	return nil
}

func firmwareSource(t *testing.T, entries ...corecatalog.FirmwareV2) (string, []corecatalog.FirmwareV2) {
	t.Helper()
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "blobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range entries {
		data := []byte("archive of " + entries[i].ID)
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
	base, fws := firmwareSource(t,
		corecatalog.FirmwareV2{ID: "emutos-192us", Kind: "firmware", CoreID: "fes.atari-st", ROMID: "atari-st-firmware", Version: "1.4"},
		corecatalog.FirmwareV2{ID: "amstrad-spectrum-48k", Kind: "firmware", CoreID: "fes.spectrum", ROMID: "spectrum-firmware", Version: "1"},
		corecatalog.FirmwareV2{ID: "freedos-xt-360", Kind: "disk", CoreID: "fes.pcxt-dos", Version: "1.4"},
	)
	idx := corecatalog.IndexV2{
		Cores:    []corecatalog.CoreV2{{CoreID: "fes.atari-st"}, {CoreID: "fes.spectrum"}, {CoreID: "fes.pcxt-dos"}},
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
	if err := mgr.RecordInstalledCores(context.Background(), map[string]string{"fes.atari-st": "p1", "fes.spectrum": "p2"}, ""); err != nil {
		t.Fatal(err)
	}
	if len(kit.installed) != 1 || string(kit.installed["emutos-192us"]) != "archive of emutos-192us" {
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

func TestInstallFirmwareRefusesADamagedArchive(t *testing.T) {
	base, fws := firmwareSource(t, corecatalog.FirmwareV2{ID: "emutos-192us", Kind: "firmware", CoreID: "fes.atari-st", ROMID: "atari-st-firmware", Version: "1.4"})
	if err := os.WriteFile(filepath.Join(base, "blobs", "emutos-192us.tar"), []byte("archive of emutos-192uX"), 0o644); err != nil {
		t.Fatal(err)
	}
	idx := corecatalog.IndexV2{Firmware: fws}
	kit := &fakeFirmwareKit{installed: map[string][]byte{}}
	mgr := &Manager{remote: &corecatalog.RemoteClient{}, firmware: kit}
	if err := mgr.installFirmware(context.Background(), corecatalog.Source{ID: "official", BaseURL: base}, idx, "fes.atari-st", map[string]string{}); err == nil || len(kit.installed) != 0 {
		t.Fatalf("installed a damaged archive: %v", err)
	}
}
