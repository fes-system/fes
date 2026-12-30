// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/mistershell"
	"github.com/fes-system/fes/platform/embedded/fesos/runtimeadmission"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func buildMisterShellOpticalBytes(t *testing.T, loader *ProgramLoader, coreID string, format6, with32X bool) ([]byte, string) {
	t.Helper()
	format := 2
	extra := ""
	if format6 {
		format = 6
		extra = `
[firmware]
[[firmware.slots]]
id = "sega32x"
delivery = "mister-ioctl"
required = false
when_extensions = [".cue", ".chd"]
[[firmware.slots.files]]
role = "master"
target_index = 6
sizes = [2048]
candidates = ["32X_M_BIOS.BIN"]
[[firmware.slots.files]]
role = "slave"
target_index = 6
sizes = [1024]
candidates = ["32X_S_BIOS.BIN"]
`
		if with32X {
			extra += `
[[firmware.slots]]
id = "sega32xcart"
delivery = "mister-ioctl"
required = true
when_extensions = [".32x"]
[[firmware.slots.files]]
role = "master"
target_index = 6
sizes = [2048]
candidates = ["32X_M_BIOS.BIN"]
[[firmware.slots.files]]
role = "slave"
target_index = 6
sizes = [1024]
candidates = ["32X_S_BIOS.BIN"]
[[firmware.slots.files]]
role = "vector"
target_index = 6
sizes = [256]
candidates = ["32X_G_BIOS.BIN"]
`
		}
	}
	payload := bytes.Repeat([]byte{0x5a, 0xa5, 0x3c, 0xc3}, 128)
	payloadSum := fmtSum256(payload)
	manifest := fmt.Sprintf(`format = %d

[core]
id = %q
name = "Test Optical Core"
description = "DE25 optical test package"
version = "1.0.0"

[target]
platform = %q
device = %q
programming_profile = %q

[payload]
file = "core.rbf"
size = %d
sha256 = %q

[abi]
id = %q
major = 1
minor = 6

[build]
id = %q
repository = "https://example.invalid/fes.git"
revision = %q
recipe_sha256 = %q
toolchain = "quartus-pro 26.3"

[[interfaces]]
id = "fes.audio.pcm-s16-stereo-48k"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.fabric.de25-hps-window"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.fabric.de25-scanout"
major = 1
minor = 3
required = true

[[interfaces]]
id = "fes.fabric.video.display-plane"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.gamepad"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.media.blob"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.media.blob-stream"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.memory.hps-ddr"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.video.fixed-720p60"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.video.session-display"
major = 1
minor = 0
required = true
%s`, format, coreID, loader.platform.Platform, loader.platform.Device,
		runtimeadmission.DE25MisterShellProfile, len(payload), payloadSum,
		runtimeadmission.DE25MisterShellABIID,
		strings.Repeat("b", 32), strings.Repeat("c", 40), strings.Repeat("d", 64), extra)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "core.rbf"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := corepackage.CanonicalArchive(dir)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := corepackage.RetainArchive(t.Context(), int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return raw, archive.Inspection().PackageID
}

func buildDiscFixture(magic string, biosBytes int, sectors uint32) ([]byte, string) {
	var cd bytes.Buffer
	cd.WriteString(magic)
	_ = binary.Write(&cd, binary.LittleEndian, uint32(1))
	_ = binary.Write(&cd, binary.LittleEndian, sectors)
	_ = binary.Write(&cd, binary.LittleEndian, uint32(0))
	_ = binary.Write(&cd, binary.LittleEndian, uint32(0))
	_ = binary.Write(&cd, binary.LittleEndian, uint32(1))
	cd.Write(bytes.Repeat([]byte{0x12}, biosBytes))
	for i := uint32(0); i < sectors; i++ {
		sec := make([]byte, mistershell.RawSectorBytes)
		binary.LittleEndian.PutUint32(sec[:4], i)
		cd.Write(sec)
	}
	raw := cd.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

func build32XCartFixture(size int) ([]byte, string) {
	game := make([]byte, size)
	copy(game[0x100:0x108], "SEGA 32X")
	sum := sha256.Sum256(game)
	var buf bytes.Buffer
	buf.WriteString("FESBOOT1")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	for _, sz := range []uint32{2048, 1024, 256} {
		_ = binary.Write(&buf, binary.LittleEndian, uint32(6))
		_ = binary.Write(&buf, binary.LittleEndian, sz)
	}
	buf.Write(bytes.Repeat([]byte{0x11}, 2048))
	buf.Write(bytes.Repeat([]byte{0x22}, 1024))
	buf.Write(bytes.Repeat([]byte{0x33}, 256))
	buf.Write(game)
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestMisterOpticalPsxMegaCd32XAndCartridge(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	loader, err = loader.WithDE25StandardScanout()
	if err != nil {
		t.Fatal(err)
	}

	msPort := newFakeMisterShellPort("PSX;;S0,CUE,Load;jn,A,B;", true)
	msCPU := &misterShellCPU{
		reloadCPU: r.f.cpu,
		msPort:    msPort,
		winMem:    &fakeWindowMem{buf: make([]byte, cg.FesDe25HpsWindowSpan)},
		winIO: &fakeWindowIO{regs: map[uint32]uint32{
			cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
			cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
			cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
		}},
		baseAddr: r.f.loader.control.ArchitecturalLWBase + r.f.loader.control.BridgeBase + uint64(cg.FesMisterShellPeripheralOffset),
	}
	loader.boot.cpu = msCPU
	r.f.s.state.loader = loader

	sharedStore, _ := newLibraryTestStore(t, r, r.f.files.files)
	r.f.s.state.store = sharedStore

	if err := r.f.s.SetHPSWindowOpener(func(ctx context.Context, generation uint64, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(msCPU.winIO, msCPU.winMem, hpswindow.GrantConfig{
			Generation: generation,
			Base:       0x20000000,
			Span:       span,
		})
	}); err != nil {
		t.Fatal(err)
	}

	nic, controller := newProgramNetwork(t)
	if err := r.f.s.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(r.f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	ep := &nonNilBodyTransport{rt: &c64ScopeEndpoint{Endpoint: agentapi.NewLinkEndpoint(nic.link, "02:00:00:00:00:22")}}
	token := "secret-opt"
	cfg := agentapi.Provisioning{TargetID: "63e03f44-8b14-4d04-bea4-1f0707bb00f9", Token: token, Port: 8284}
	if _, err := backend.NewControllableTargetService(ep.rt, cfg, r.f.s.Status().Owner, testProgramBootID, nil); err != nil {
		t.Fatal(err)
	}
	httpCli := &http.Client{Transport: ep}
	baseURL, _ := url.Parse("http://native.invalid")
	lease := targetclient.NewKitLease(baseURL, token, httpCli, "test@host", "optical")
	defer func() { _ = lease.Close(context.Background()) }()
	client := targetclient.NewClient(baseURL, token, httpCli).WithKitLease(lease)

	// 1. PSX staged disc probe -> stage -> zero-body mount -> media_system="psx", media_units empty.
	psxPkg, psxID := buildMisterShellOpticalBytes(t, loader, protocol.MisterPsxCore, false, false)
	st, err := client.LoadLibraryCore(ctx, int64(len(psxPkg)), bytes.NewReader(psxPkg), psxID)
	if err != nil || st.CorePackage == nil {
		t.Fatalf("LoadLibraryCore(psx): %+v err=%v", st, err)
	}
	if st.CorePackage.MediaStream == nil || st.CorePackage.MediaStream.MaxBytes != uint32(protocol.PceCDMaxBytes) {
		t.Fatalf("expected 900 MiB MediaStream capability on PSX, got %+v", st.CorePackage.MediaStream)
	}
	if got := backend.snapshot()["media_system"]; got != nil {
		t.Fatalf("empty PSX drive should not publish media_system, got %v", got)
	}

	psxDisc, psxDigest := buildDiscFixture(mistershell.PsxDiscMagic, mistershell.PsxBiosBytes, 4)
	srcKey := strings.Repeat("7", 64)
	if pr, err := client.DiscImage(ctx, srcKey); err != nil || pr.Staged {
		t.Fatalf("initial disc probe=%+v err=%v", pr, err)
	}
	staged, err := client.StageDiscImage(ctx, srcKey, int64(len(psxDisc)), bytes.NewReader(psxDisc))
	if err != nil || !staged.Staged || staged.SHA256 != psxDigest {
		t.Fatalf("StageDiscImage=%+v err=%v", staged, err)
	}

	// Failed digest mount leaves media_system empty.
	badBind := protocol.DevelopmentMediaBinding{
		PackageID: psxID, Generation: st.CorePackage.Generation, Stream: true, Staged: true,
		GameID: "psx-test-game", BaseMediaID: strings.Repeat("f", 64),
	}
	if _, err := client.LoadDevelopmentMedia(ctx, int64(len(psxDisc)), http.NoBody, badBind); err == nil {
		t.Fatal("expected bad staged digest to fail")
	}
	if got := backend.snapshot()["media_system"]; got != nil {
		t.Fatalf("failed launch leaked media_system=%v", got)
	}

	psxBind := protocol.DevelopmentMediaBinding{
		PackageID: psxID, Generation: st.CorePackage.Generation, Stream: true, Staged: true,
		GameID: "psx-test-game", BaseMediaID: psxDigest,
	}
	if _, err := client.LoadDevelopmentMedia(ctx, int64(len(psxDisc)), http.NoBody, psxBind); err != nil {
		t.Fatalf("PSX staged mount failed: %v", err)
	}
	snap := backend.snapshot()
	if snap["media_system"] != protocol.PsxPlatform {
		t.Fatalf("expected media_system=psx, got %v", snap["media_system"])
	}
	if units, _ := snap["media_units"].([]ProgramMediaUnit); len(units) != 0 {
		t.Fatalf("expected empty media_units for PSX disc, got %+v", units)
	}
	// Repeat mount on the same active PSX session must be rejected without losing state.
	if _, err := client.LoadDevelopmentMedia(ctx, int64(len(psxDisc)), http.NoBody, psxBind); err == nil {
		t.Fatal("expected repeat PSX staged mount to fail")
	}
	if backend.snapshot()["media_system"] != protocol.PsxPlatform {
		t.Fatalf("repeat PSX mount cleared media_system: %v", backend.snapshot()["media_system"])
	}
	if _, err := r.f.s.Return(ctx, backend.session); err != nil {
		t.Fatalf("Return(psx): %v", err)
	}

	// 2. Mega-CD streamed disc mount -> media_system="segacd".
	var bramSector uint16
	var bramOp uint16 = 1
	msPort.mu.Lock()
	msPort.config = "MegaCD;;F1,MD;"
	msPort.sdStatus = func() [4]uint16 {
		if msPort.statusWords[1]&(1<<1) != 0 && bramOp != 2 {
			bramOp = 2
			bramSector = 0
		}
		return [4]uint16{0x8000 | bramOp, 0, bramSector, 0}
	}
	msPort.sdOnWrite = func(slot uint, _ uint32, _ []byte) {
		if slot == 0 && bramOp == 2 && bramSector < 15 {
			bramSector++
		}
	}
	msPort.sdReadData = func(slot uint, lba uint32, n int) []byte { return nil }
	msPort.mu.Unlock()
	// Also advance bramSector on uioSectorRead (0x17) completion during BRAM load.
	msPort.mu.Lock()
	origSDStatus := msPort.sdStatus
	var lastReadCount int
	msPort.sdStatus = func() [4]uint16 {
		st := origSDStatus()
		if bramOp == 1 {
			reads := 0
			for _, cmd := range msPort.userCmds {
				if len(cmd) > 0 && cmd[0] == 0x17 {
					reads++
				}
			}
			if reads != lastReadCount {
				lastReadCount = reads
				if bramSector < 15 {
					bramSector++
				}
			}
			st[2] = bramSector
		}
		return st
	}
	msPort.mu.Unlock()
	mcdPkg, mcdID := buildMisterShellOpticalBytes(t, loader, protocol.MisterMegaCDCore, true, true)
	st, err = client.LoadLibraryCore(ctx, int64(len(mcdPkg)), bytes.NewReader(mcdPkg), mcdID)
	if err != nil {
		t.Fatalf("LoadLibraryCore(megacd): %v", err)
	}
	mcdDisc, mcdDigest := buildDiscFixture(mistershell.MegaCdDiscMagic, mistershell.MegaCdBiosBytes, 4)
	mcdBind := protocol.DevelopmentMediaBinding{
		PackageID: mcdID, Generation: st.CorePackage.Generation, Stream: true,
		GameID: "segacd-lunar", BaseMediaID: mcdDigest,
	}
	if _, err := client.LoadDevelopmentMedia(ctx, int64(len(mcdDisc)), bytes.NewReader(mcdDisc), mcdBind); err != nil {
		t.Fatalf("Mega-CD streamed mount failed: %v", err)
	}
	if got := backend.snapshot()["media_system"]; got != protocol.MegaCDPlatform {
		t.Fatalf("expected media_system=segacd, got %v", got)
	}
	if _, err := r.f.s.Return(ctx, backend.session); err != nil {
		t.Fatalf("Return(megacd): %v", err)
	}
	msPort.mu.Lock()
	msPort.sdStatus = nil
	msPort.sdReadData = nil
	msPort.sdOnWrite = nil
	msPort.mu.Unlock()

	// 3. 32X cartridge on shared Sega package -> media_system="32x".
	st, err = client.LoadLibraryCore(ctx, int64(len(mcdPkg)), bytes.NewReader(mcdPkg), mcdID)
	if err != nil {
		t.Fatalf("LoadLibraryCore(32x): %v", err)
	}
	cart32x, digest32x := build32XCartFixture(4096)
	bind32x := protocol.DevelopmentMediaBinding{
		PackageID: mcdID, Generation: st.CorePackage.Generation, Stream: true,
		Extension: "32x", GameID: "32x-virtua", BaseMediaID: digest32x,
	}
	if _, err := client.LoadDevelopmentMedia(ctx, int64(len(cart32x)), bytes.NewReader(cart32x), bind32x); err != nil {
		t.Fatalf("32X cartridge launch failed: %v", err)
	}
	if got := backend.snapshot()["media_system"]; got != protocol.Sega32XPlatform {
		t.Fatalf("expected media_system=32x, got %v", got)
	}
	if _, err := r.f.s.Return(ctx, backend.session); err != nil {
		t.Fatalf("Return(32x): %v", err)
	}

	// 4. Plain Mega Drive cartridge on shared Sega package keeps media_system empty.
	st, err = client.LoadLibraryCore(ctx, int64(len(mcdPkg)), bytes.NewReader(mcdPkg), mcdID)
	if err != nil {
		t.Fatalf("LoadLibraryCore(md): %v", err)
	}
	mdROM := bytes.Repeat([]byte{0x4e}, 1024)
	mdBind := protocol.DevelopmentMediaBinding{
		PackageID: mcdID, Generation: st.CorePackage.Generation, Stream: true,
		Extension: "md", GameID: "megadrive-sonic", BaseMediaID: sha256HexBytes(mdROM),
	}
	if _, err := client.LoadDevelopmentMedia(ctx, int64(len(mdROM)), bytes.NewReader(mdROM), mdBind); err != nil {
		t.Fatalf("MD cartridge launch failed: %v", err)
	}
	if got := backend.snapshot()["media_system"]; got != nil {
		t.Fatalf("expected empty media_system for MD cartridge, got %v", got)
	}
	if _, err := r.f.s.Return(ctx, backend.session); err != nil {
		t.Fatalf("Return(md): %v", err)
	}
}
