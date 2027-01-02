// SPDX-License-Identifier: GPL-3.0-or-later
package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
)

type ndsLaunchClient struct {
	*cdMachineClient
	pkg         corepackage.Inspection
	stale, lost bool
}

func (c *ndsLaunchClient) StageNDSCard(ctx context.Context, sha string, n int64, r io.Reader) (protocol.DiskImageStatus, error) {
	return c.StageDiskImage(ctx, sha, n, r)
}

func (c *ndsLaunchClient) LoadLibraryMachineCore(_ context.Context, _ int64, _ io.Reader, id string, b protocol.LibraryMachineBinding) (protocol.Status, error) {
	c.loads++
	c.binding = b
	if c.stale {
		return c.statusResult, nil
	}
	status := coreEntryActiveStatus(c.pkg, uint64(c.loads), false)
	p := status.CorePackage
	p.ProgrammingProfile, p.CoreID, p.PersistenceMode = protocol.NDSProfile, protocol.NDSCore, "persistent"
	p.ActiveInterfaces = nil
	for _, iface := range c.pkg.Descriptor.Interfaces {
		p.ActiveInterfaces = append(p.ActiveInterfaces, protocol.RuntimeInterface{ID: iface.ID, Major: 1, Minor: uint16(iface.Minor)})
	}
	status.RuntimeInput = &protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("c", 32), PackageID: id, Generation: p.Generation}
	c.statusResult = status
	if c.lost {
		return protocol.Status{}, io.ErrUnexpectedEOF
	}
	return status, nil
}

func ndsLibraryPackageFixture(t *testing.T, version string) []byte {
	t.Helper()
	base, err := os.ReadFile("../corepackage/testdata/core-bundle-v2/manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer("fes.pong", "fes.nds", "de10_nano", "de25_nano", "5CSEBA6U23I7", "A5EB013BB23BE4SCS", "fes-gp-v1", protocol.NDSProfile, "fes.simple-game", "fes.computer", "fes.gamepad", "fes.gamepad.ports").Replace(string(base))
	for _, id := range []string{"fes.keyboard.hid", "fes.audio.pcm-s16-stereo-48k", "fes.video.session-display", "fes.fabric.video.display-plane", "fes.memory.hps-ddr", "fes.fabric.de25-hps-window", protocol.NDSLoaderInterface, "fes.fabric.de25-scanout"} {
		minor := 0
		if id == "fes.fabric.de25-scanout" {
			minor = 3
		}
		text += fmt.Sprintf("\n[[interfaces]]\nid=%q\nmajor=1\nminor=%d\nrequired=true\n", id, minor)
	}
	text += "\n[[interfaces]]\nid=\"fes.capture.de25-native\"\nmajor=1\nminor=0\nrequired=false\n"
	return corePackageArchiveFixture(t, []byte(strings.Replace(text, "0.1.0", version, 1)))
}

func TestNDSRejectsBareCoreEntries(t *testing.T) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.uploadTimeout = time.Minute
	_, old := publishSetupFixture(t, s, ndsLibraryPackageFixture(t, "0.1.0"))
	coreID, pkg := publishSetupFixture(t, s, ndsLibraryPackageFixture(t, "0.2.0"))
	req := CoreSetupRequest{LibrarySourceID: "test-library", SourceID: "fes-first-party", CoreID: coreID, PackageID: pkg, Title: "Nintendo DS"}
	if setup, err := s.CoreSetup(ctx, req.SourceID, coreID, pkg); err != nil || !protocol.DeclaresNDS(setup.Descriptor) {
		t.Fatal("installed package should remain visible", err)
	}
	t.Run("published", func(t *testing.T) {
		_, err := s.CreateCoreSetupEntry(ctx, req)
		assertServiceErrorCode(t, err, protocol.CodeUnsupportedOperation)
	})
	t.Run("installed", func(t *testing.T) {
		_, err := s.CreateCoreEntry(ctx, "Another DS", pkg)
		assertServiceErrorCode(t, err, protocol.CodeUnsupportedOperation)
	})
	// Older hosts could persist a package without a card. It must still be removable.
	legacy, err := s.catalog.(*catalog.Store).CreateCoreEntry(ctx, "Old setup", coreID, old)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("replace", func(t *testing.T) {
		_, err := s.SelectCoreEntry(ctx, legacy.GameID, old, pkg)
		assertServiceErrorCode(t, err, protocol.CodeUnsupportedOperation)
	})
	if entries, err := s.CoreEntries(ctx); err != nil || len(entries) != 1 || entries[0].PackageID != old {
		t.Fatalf("unexpected writes: %+v, %v", entries, err)
	}
	s.users, err = libraryuser.Open(filepath.Join(t.TempDir(), "user.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.users.Close()
	s.targetClients[s.selectedTarget].(*packageLibraryClient).statusResult = protocol.Status{State: protocol.StateIdle}
	if err := s.RemoveCoreEntry(ctx, legacy.GameID); err != nil {
		t.Fatal(err)
	}
	if entries, err := s.CoreEntries(ctx); err != nil || len(entries) != 0 {
		t.Fatalf("old setup remains: %+v, %v", entries, err)
	}
}

func TestLaunchNDSSelectedLocalCard(t *testing.T) {
	s, client, pkg := newInstalledPackageFixtureAt(t, t.TempDir(), ndsLibraryPackageFixture(t, "0.1.0"), time.Minute)
	kit := &ndsLaunchClient{cdMachineClient: &cdMachineClient{defaultMediaPackageClient: client, staged: map[string][]byte{}}, pkg: pkg}
	s.targetClients[s.selectedTarget] = kit
	root := catalog.Root{ID: "ds", System: protocol.NDSPlatform, Path: t.TempDir()}
	s.rootsByID = map[string]catalog.Root{root.ID: root}
	data := bytes.Repeat([]byte{0x5a}, 513)
	path := filepath.Join(root.Path, "Touch.nds")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store := s.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store, Platforms: catalog.DefaultPlatforms()}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatal(err)
	}
	req := NDSLaunchRequest{PackageID: pkg.PackageID, Card: protocol.NDSCard{SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), SaveBytes: 8192}}
	for _, g := range games {
		if g.RelativePath == "Touch.nds" {
			req.GameID = g.ID
		}
	}
	if req.GameID == "" {
		t.Fatal("DS card missing from catalog")
	}
	selected, digest, err := s.NDSGame(ctx, req.GameID)
	if err != nil || selected.ID != req.GameID || digest != req.Card.SHA256 || selected.Content != nil || len(kit.staged) != 0 {
		t.Fatal("card selection changed identity or staged content", err)
	}
	if _, err := s.Launch(ctx, req.GameID, nil); err == nil {
		t.Fatal("implicit DS launch")
	}
	for _, bad := range []NDSLaunchRequest{
		{GameID: req.GameID, PackageID: req.PackageID, Card: protocol.NDSCard{SHA256: req.Card.SHA256}},
		{GameID: req.GameID, PackageID: strings.Repeat("b", 64), Card: req.Card},
		{GameID: req.GameID, PackageID: req.PackageID, Card: protocol.NDSCard{SHA256: strings.Repeat("a", 64), SaveBytes: 512}},
	} {
		if _, err := s.LaunchNDS(ctx, bad); err == nil || kit.loads != 0 || len(kit.staged) > 0 {
			t.Fatal("invalid selection dispatched", err)
		}
	}
	resp, err := s.LaunchNDS(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if kit.loads != 1 || !bytes.Equal(kit.staged[req.Card.SHA256], data) || kit.binding.NDSCard == nil || *kit.binding.NDSCard != req.Card || kit.binding.GameID != req.GameID ||
		resp.Status.GameID == nil || *resp.Status.GameID != req.GameID || resp.Status.RuntimeInput == nil {
		t.Fatalf("binding %+v status %+v", kit.binding, resp.Status)
	}
	// System media are a host setting. A missing, truncated or oversized
	// file must fail before staging any part of the selection.
	s.ndsSystemDir = t.TempDir()
	injected := req
	hash := req.Card.SHA256
	injected.Card.System = protocol.NDSSystem{BIOS7: hash, BIOS9: hash, Firmware: hash}
	if _, err := s.LaunchNDS(ctx, injected); err == nil || kit.loads != 1 {
		t.Fatal("client selected a system image")
	}
	write := func(name string, n int) string {
		b := bytes.Repeat([]byte{byte(n >> 12)}, n)
		if e := os.WriteFile(filepath.Join(s.ndsSystemDir, name), b, 0600); e != nil {
			t.Fatal(e)
		}
		return fmt.Sprintf("%x", sha256.Sum256(b))
	}
	b7, b9 := write("bios7.bin", 16384), write("bios9.bin", 4096)
	for _, n := range []int{0, 262143, 262145} {
		if n != 0 {
			write("firmware.bin", n)
		}
		if _, err := s.LaunchNDS(ctx, req); err == nil || kit.loads != 1 || len(kit.staged) != 1 {
			t.Fatal("partial system staged", n, err)
		}
	}
	fw := write("firmware.bin", 262144)
	if _, err := s.LaunchNDS(ctx, req); err != nil || kit.loads != 2 || len(kit.staged) != 4 ||
		kit.binding.NDSCard.System != (protocol.NDSSystem{BIOS7: b7, BIOS9: b9, Firmware: fw}) {
		t.Fatal("system launch", err)
	}
	for _, id := range []string{b7, b9, fw} {
		if fmt.Sprintf("%x", sha256.Sum256(kit.staged[id])) != id {
			t.Fatal("system upload differs")
		}
	}
	kit.stale = true
	if _, err := s.LaunchNDS(ctx, req); err == nil || kit.loads != 3 {
		t.Fatal("stale activation accepted or replayed", err)
	}
	kit.stale, kit.lost = false, true
	if _, err := s.LaunchNDS(ctx, req); err == nil || kit.loads != 4 {
		t.Fatal("lost reply accepted or replayed", err)
	}
	data[7]++
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	// Even equal size and modification time cannot stand in for the selected digest.
	stamp := time.Unix(0, selected.Fingerprint.ModifiedNS)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := s.NDSGame(ctx, req.GameID); err != nil || changed != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatal("chooser reused stale card identity", err)
	}
	if _, err := s.LaunchNDS(ctx, req); err == nil || kit.loads != 4 {
		t.Fatal("changed card reused", err)
	}
}

func TestNDSSystemConfiguration(t *testing.T) {
	if _, err := normalizeFirmware(&fileFirmware{NDSSystemDir: "local"}); err == nil {
		t.Fatal("relative system directory")
	}
	dir := t.TempDir()
	cfg, err := normalizeFirmware(&fileFirmware{NDSSystemDir: dir})
	if err != nil || cfg.NDSSystemDir != dir {
		t.Fatal("DS system directory", cfg, err)
	}
}
