// SPDX-License-Identifier: GPL-3.0-or-later
package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func towerPort() corepackage.Inspection {
	p := misterShellPort("tower", protocol.MisterMegaCDCore, true)
	p.Descriptor.Format = 6
	p.Descriptor.ABI.Minor = 12
	pair := []corepackage.FirmwareFileDescriptor{
		{Role: "master", TargetIndex: 6, Candidates: []string{"32x_m_bios.bin"}, Sizes: []int64{2048}},
		{Role: "slave", TargetIndex: 6, Candidates: []string{"32x_s_bios.bin"}, Sizes: []int64{1024}},
	}
	trio := append([]corepackage.FirmwareFileDescriptor(nil), pair...)
	trio = append(trio, corepackage.FirmwareFileDescriptor{
		Role: "vector", TargetIndex: 6, Candidates: []string{"32x_g_bios.bin"}, Sizes: []int64{256},
	})
	p.Descriptor.Firmware = &corepackage.FirmwareDeclaration{Slots: []corepackage.FirmwareSlotDescriptor{
		{ID: "sega32x", Delivery: "mister-ioctl", WhenExtensions: []string{".cue", ".chd"}, Files: pair},
		{ID: "sega32xcart", Required: true, Delivery: "mister-ioctl", WhenExtensions: []string{".32x"}, Files: trio},
	}}
	return p
}

func TestTowerCartridgeLaunch(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.OpenContext(ctx, filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	root := catalog.Root{ID: "cart", System: "32x", Path: t.TempDir()}
	firmware := t.TempDir()
	write := func(dir, file string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	file := make([]byte, 4096)
	copy(file[256:], "SEGA 32X")
	file[4095] = 0xfe
	write(root.Path, "Exercise.32X", file)
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store,
		&fakeServiceScanner{}, &fakeServicePreparer{}, &fakeServiceClient{})
	s.roots, s.rootsByID = []catalog.Root{root}, map[string]catalog.Root{root.ID: root}
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	games, err := store.Games(ctx)
	if err != nil || len(games) != 1 {
		t.Fatalf("scan %d: %v", len(games), err)
	}
	game := games[0]
	port := towerPort()
	cd := towerPort()
	cd.Descriptor.Firmware.Slots = cd.Descriptor.Firmware.Slots[:1]
	cd.PackageID = "cd-only"
	s.corePackages = directCDPackages{list: []corepackage.Inspection{cd}}
	s.roots = nil
	if s.PlatformLaunchable("32x") {
		t.Fatal("neither firmware nor a games folder is set")
	}
	// A games folder is enough: the launch names the boot ROMs that are missing.
	s.roots = []catalog.Root{root}
	if !s.PlatformLaunchable("32x") {
		t.Fatal("32X unavailable with a games folder")
	}
	if media, _, err := s.readDirectCD(ctx, game.ID, port.Descriptor); err == nil || media != nil || !strings.Contains(err.Error(), "32x_g_bios.bin") {
		t.Fatalf("launch without boot ROMs: %v", err)
	}
	s.misterBootROMs = map[string]string{"sega32xcart": firmware}
	if !s.PlatformLaunchable("32x") || !protocol.IsDirectMediaPlatform("32x") {
		t.Fatal("32X unavailable")
	}
	if _, err := s.directCDEntry(ctx, game); err == nil {
		t.Fatal("admitted a CD-only port")
	}
	s.corePackages = directCDPackages{list: []corepackage.Inspection{cd, port}}
	entry, err := s.directCDEntry(ctx, game)
	if err != nil || entry.PackageID != "tower" {
		t.Fatalf("selection %+v: %v", entry, err)
	}
	master, slave, vector := bytes.Repeat([]byte{1, 2}, 1024), bytes.Repeat([]byte{3, 4}, 512), bytes.Repeat([]byte{5, 6}, 128)
	write(firmware, "32x_m_bios.bin", master)
	write(firmware, "32x_s_bios.bin", slave)
	refuse := func(p corepackage.Inspection) {
		t.Helper()
		if media, _, err := s.readDirectCD(ctx, game.ID, p.Descriptor); err == nil || media != nil {
			t.Fatal("expected rejection before upload")
		}
	}
	refuse(port)
	write(firmware, "32x_g_bios.bin", vector[:255])
	refuse(port)
	write(firmware, "32x_g_bios.bin", vector)
	refuse(cd)
	bad := towerPort()
	bad.Descriptor.Firmware.Slots[1].Files[2].TargetIndex = 5
	refuse(bad)
	bad = towerPort()
	bad.Descriptor.Firmware.Slots[1].WhenExtensions = []string{".cue"}
	refuse(bad)
	bad = towerPort()
	bad.Descriptor.Target.ProgrammingProfile = protocol.MegaCDProfile
	refuse(bad)
	bad = towerPort()
	bad.Descriptor.ABI.Minor = 5
	refuse(bad)
	bad = towerPort()
	bad.Descriptor.Firmware.Slots[1].RegionKeyed = true
	refuse(bad)
	bad = towerPort()
	bad.Descriptor.Firmware.Slots[1].Required = false
	refuse(bad)
	s.misterBootROMs["sega32x"] = firmware
	media, id, err := s.readDirectCD(ctx, game.ID, port.Descriptor)
	if err != nil {
		t.Fatal(err)
	}
	defer media.Close()
	sum := sha256.Sum256(file)
	if id != hex.EncodeToString(sum[:]) || !media.stream || media.extension != "32x" ||
		!misterTypedMedia(port.Descriptor, []*coreEntryMedia{media}) {
		t.Fatalf("wrong binding, type or extension: %s", id)
	}
	want := []byte("FESBOOT1\x03\x00\x00\x00")
	want = append(want, 6, 0, 0, 0, 0, 8, 0, 0, 6, 0, 0, 0, 0, 4, 0, 0, 6, 0, 0, 0, 0, 1, 0, 0)
	want = bytes.Join([][]byte{want, master, slave, vector, file}, nil)
	data, err := io.ReadAll(media)
	if err != nil || int64(len(want)) != media.size || !bytes.Equal(data, want) {
		t.Fatalf("cartridge stream %d: %v", len(data), err)
	}
	large := make([]byte, 4<<20+2)
	copy(large, file)
	for _, data := range [][]byte{file[:1022], file[:1025], make([]byte, 2048), large} {
		write(root.Path, "Exercise.32X", data)
		refuse(port)
	}
}

func TestTowerExtensionAdmission(t *testing.T) {
	core := towerPort().Descriptor
	typed := func(extension string) bool {
		return misterTypedMedia(core, []*coreEntryMedia{{stream: true, extension: extension}})
	}
	if !typed("32x") || typed("cue") || typed("chd") {
		t.Fatal("only the cartridge needs an extension for a direct launch")
	}
	if requireMediaExtension(context.Background(), discKitClient{fakeServiceClient: &fakeServiceClient{}}) == nil {
		t.Fatal("old kit software would lose the cartridge extension")
	}
	core.Media = &corepackage.MediaDeclaration{Slots: []corepackage.MediaSlotDescriptor{
		{Extensions: []string{".cue", ".chd"}},
	}}
	if !typed("chd") || !typed("32x") || typed("cue") {
		t.Fatal("the cartridge rule masked declared file types")
	}
}

func TestTowerSlotSeparation(t *testing.T) {
	core := towerPort().Descriptor
	disc := &coreEntryMedia{ReadCloser: io.NopCloser(bytes.NewReader([]byte("FESMCD1"))), stream: true, size: 7}
	got, err := withMegaCDBootROMs(core, map[string]string{"sega32xcart": "missing"}, "exercise.cue", disc)
	if got != disc || err != nil {
		t.Fatalf("cartridge firmware affected CD launch: %v", err)
	}
	if _, err = withMegaCDBootROMs(core, map[string]string{"sega32x": "missing"}, "exercise.chd", disc); err == nil {
		t.Fatal("configured CD firmware ignored")
	}
	core.Firmware.Slots[1].WhenExtensions = []string{".cue", ".32x"}
	if _, err = withMegaCDBootROMs(core, nil, "exercise.cue", disc); err == nil {
		t.Fatal("cartridge slot cannot match a disc")
	}
}
