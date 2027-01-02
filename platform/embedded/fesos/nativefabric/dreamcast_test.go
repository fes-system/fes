// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	g "github.com/fes-system/fes/platform/embedded/fesos/embeddedcontrol/generated"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/corepackage"
	dc "github.com/fes-system/fes/sources/software/dreamcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

const dcTestBuild = "8239895393dc966533bab8a687a335e6"

// Synthetic, non-deployable RBF. The test only runs the real Go loader.
func dreamcastFixture(t *testing.T) ([]byte, string) {
	t.Helper()
	payload := bytes.Repeat([]byte{0x5a, 0xa5, 0x3c, 0xc3}, 128)
	manifest := fmt.Sprintf(`format = 2
[core]
id = "fes.dreamcast"
name = "Dreamcast"
description = "Synthetic loader test only"
version = "0.1.0"
system = "dc"
[target]
platform = "de25_nano"
device = "A5EB013BB23BE4SCS"
programming_profile = "de25-linux-dreamcast-v1"
[payload]
file = "core.rbf"
size = %d
sha256 = %q
[abi]
id = "fes.application"
major = 1
minor = 0
[build]
id = %q
repository = "https://example.invalid/fes.git"
revision = %q
recipe_sha256 = %q
toolchain = "synthetic software test"
`, len(payload), fmtSum256(payload), dcTestBuild, strings.Repeat("a", 40), strings.Repeat("b", 64))
	for _, iface := range []string{"fes.video.fixed-720p60", "fes.fabric.de25-scanout", "fes.gamepad.ports", "fes.memory.hps-ddr", "fes.fabric.de25-hps-window", "fes.video.session-display", "fes.capture.de25-native"} {
		minor := 0
		if iface == "fes.fabric.de25-scanout" {
			minor = 3
		}
		manifest += fmt.Sprintf("[[interfaces]]\nid=%q\nmajor=1\nminor=%d\nrequired=%t\n", iface, minor, iface != "fes.capture.de25-native")
	}
	dir := t.TempDir()
	for name, data := range map[string][]byte{"manifest.toml": []byte(manifest), "core.rbf": payload} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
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

type dreamcastTestCPU struct {
	publication []byte
	*reloadCPU
	scan                      fakeScanoutCSR
	window                    *fakeWindowIO
	driveFault                uint32
	releaseCount, closeCount  int
	claimed, cleared, corrupt bool
	cursor, loader            uint32
	pad                       atomic.Uint32
	firmware                  []byte
	readback, runs, stops     int
	polls                     atomic.Uint32
}

// Observe the boundaries at the actual bridge SMC. The data release must
// precede CLAIM, and the loader keeps its owner bit across STOP. The HPS
// window grant must be gone by the time the data bridge closes.
func (c *dreamcastTestCPU) Invoke(a [7]uint64) ([4]uint64, error) {
	if a[0] == uint64(g.FesEmbeddedBridgeCall) {
		switch a[1] {
		case uint64(g.FesEmbeddedBridgePrepareConfiguration), uint64(g.FesEmbeddedBridgeRearmConfiguration):
			if binary.LittleEndian.Uint32(c.publication[632:]) != 6 || binary.LittleEndian.Uint32(c.publication[636:]) != 0x10203045 {
				return [4]uint64{4}, nil
			}
		case uint64(g.FesEmbeddedBridgeRelease | 8<<g.FesEmbeddedBridgeReleaseShift):
			c.releaseCount++
			if c.claimed || c.loader != 0 || c.window.Read32(8) != 6 || c.window.Read32(0x24) != 0 {
				return [4]uint64{4}, nil
			}
		case uint64(g.FesEmbeddedBridgeClose):
			c.closeCount++
			if !c.claimed || c.stops != 1 || c.cursor != 4 || c.loader != 1 || c.window.Read32(8) != 6 || c.window.Read32(0x24) != 0 {
				return [4]uint64{4}, nil
			}
		}
	}
	return c.reloadCPU.Invoke(a)
}

func (c *dreamcastTestCPU) ReadPhysical32(addr uint64) (uint32, error) {
	if addr >= 0x20010400 && addr < 0x20010440 {
		return c.window.Read32(uint32(addr - 0x20010400)), nil
	}
	if addr >= uploadShellScanoutCPUBase && addr < uploadShellScanoutCPUBase+256 {
		return c.scan.Read32(uint32(addr - uploadShellScanoutCPUBase))
	}
	return 0, fmt.Errorf("unexpected physical access %#x", addr)
}
func (c *dreamcastTestCPU) WithDreamcastBatch(base uint64, use func(computer.IO) error) error {
	if base != 0x20010440 {
		return errors.New("wrong GD-ROM base")
	}
	return use(c)
}
func (c *dreamcastTestCPU) Read32(offset uint32) (uint32, error) {
	switch offset {
	case 0:
		return 0x44434731, nil
	case 4:
		if c.loader&2 != 0 {
			c.polls.Add(1)
			return 0x10019, nil
		}
		return 0x18 ^ c.driveFault, nil
	case 0x1c:
		return 0, nil
	case 0x10:
		if c.claimed {
			return 0xc4434231, nil
		}
		return 0x44434231, nil
	case 0x18:
		switch c.cursor {
		case 4:
			return c.loader, nil
		case 24:
			if c.cleared {
				return 0x57524102, nil
			}
		default:
			if n := c.cursor - 0x800000; n+4 <= uint32(len(c.firmware)) {
				c.cursor += 4
				c.readback += 4
				word := binary.LittleEndian.Uint32(c.firmware[n:])
				if c.corrupt {
					word ^= 1
				}
				return word, nil
			}
		}
	}
	return 0, fmt.Errorf("unexpected read %#x at cursor %#x", offset, c.cursor)
}
func (c *dreamcastTestCPU) Write32(offset, value uint32) error {
	switch offset {
	case 0x34:
		if !c.claimed && value == 0x434c414d {
			c.claimed = true
			c.loader = 1
		}
		c.cursor = value
		return nil
	case 0x38:
		if !c.claimed {
			return errors.New("write before claim")
		}
		if c.cursor == 8 {
			switch value {
			case 0x434c5221:
				c.cleared = true
				return nil
			case 0x52554e21:
				if c.readback != dc.BIOSSize+dc.FlashSize {
					return errors.New("incomplete firmware readback")
				}
				c.runs++
				c.loader = 3
				return nil
			case 0x53544f50:
				if c.pad.Load() != 0 {
					return errors.New("Stop before neutral pad")
				}
				c.stops++
				c.loader &^= 2
				return nil
			}
		}
		if n := c.cursor - 0x800000; c.cleared && int(n) == len(c.firmware) {
			c.firmware = binary.LittleEndian.AppendUint32(c.firmware, value)
			c.cursor += 4
			return nil
		}
	case 0x3c:
		c.pad.Store(value)
		return nil
	case 0x24:
		return nil
	}
	return fmt.Errorf("unexpected write %#x at %#x", value, offset)
}

func dreamcastPlatform(t *testing.T) (*ProgramService, *dreamcastTestCPU, fstest.MapFS) {
	t.Helper()
	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	loader, err = loader.WithDE25StandardScanout()
	if err != nil {
		t.Fatal(err)
	}
	cpu := &dreamcastTestCPU{reloadCPU: r.f.cpu, publication: r.cpu.memory[len(r.cpu.memory)-ProgramMetadataBytes:]}
	cpu.scan.build, _ = BuildWords(dcTestBuild)
	loader.boot.cpu = cpu
	s := r.f.s
	s.state.loader = loader
	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	files := r.f.files.files
	s.state.store, err = packagestore.New(files, sl)
	if err != nil {
		t.Fatal(err)
	}
	window := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	cpu.window = window
	mem := &fakeWindowMem{buf: make([]byte, cg.FesDe25HpsWindowSpan)}
	err = s.SetHPSWindowOpener(func(ctx context.Context, generation, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(window, mem, hpswindow.GrantConfig{Generation: generation, Base: 0x20000000, Span: span})
	})
	if err != nil {
		t.Fatal(err)
	}
	hdmi := newTestCpuHdmiBackend(t)
	s.state.cpuHdmiBackendOpen = func(context.Context, *programService, ProgramServiceStatus) (cpuhdmi.Backend, error) {
		return hdmi, nil
	}
	return s, cpu, files
}

func TestDreamcastGameLaunchAndStop(t *testing.T) {
	s, cpu, files := dreamcastPlatform(t)
	ctx := t.Context()
	raw, id := dreamcastFixture(t)
	base := FESData3GamesRoot + "/dc/Test Game/"
	files[FESData3CoreLibrarySelections] = &fstest.MapFile{Data: []byte(fmt.Sprintf(`{"version":1,"selections":[{"core_id":"fes.dreamcast","package_id":%q}]}`, id))}
	files[FESData3CoreLibraryArchives+"/"+id+".fcore"] = &fstest.MapFile{Data: raw}
	files[base+"disc.gdi"] = &fstest.MapFile{Data: []byte("3\n1 0 4 2048 a.bin 0\n2 1 0 2352 b.raw 0\n3 45000 4 2048 c.bin 2097152\n")}
	for name, size := range map[string]int{"a.bin": 2048, "b.raw": 2352, "c.bin": 2<<20 + 2048} {
		files[base+name] = &fstest.MapFile{Data: make([]byte, size)}
	}
	copy(files[base+"c.bin"].Data[2<<20:], "SEGA SEGAKATANA SEGA ENTERPRISES0000 GD-ROM1/1  U       ")
	files[base+"hidden/game.gdi"] = files[base+"disc.gdi"]
	entries, err := ReadFESData3CoreLibrary(ctx, s.state.store, nil)
	if err != nil || len(entries) != 1 {
		t.Fatalf("core scan %+v %v", entries, err)
	}
	entries, err = ReadFESData3GamesLibrary(ctx, s.state.store, entries)
	if err != nil || len(entries) != 2 || programEntryCoreID(entries[1]) != "fes.dreamcast" || entries[1].Title != "Test Game" {
		t.Fatalf("game scan %+v %v", entries, err)
	}
	req := entries[1].Request
	mustReject := func() {
		t.Helper()
		_, err := s.Launch(ctx, s.Status().Generation, req)
		if err == nil || s.Status().State != ProgramReady || cpu.configurations != 0 {
			t.Fatalf("invalid media reached configuration: %+v %v", s.Status(), err)
		}
	}
	mustReject() // no BIOS
	bios := bytes.Repeat([]byte{0x5a, 0xa5, 0x74, 0x78}, dc.BIOSSize/4)
	files[dreamcastBIOSPath] = &fstest.MapFile{Data: bios}
	files[dreamcastFlashPath] = &fstest.MapFile{Data: []byte{0}}
	mustReject()
	delete(files, dreamcastFlashPath)
	missing := files[base+"c.bin"]
	delete(files, base+"c.bin")
	mustReject()
	files[base+"c.bin"] = missing
	session, err := s.Launch(ctx, s.Status().Generation, req)
	if err != nil {
		t.Fatalf("launch %v %+v", err, s.Status())
	}
	t.Cleanup(func() {
		if s.Status().State == ProgramRunning {
			_, _ = s.Return(context.Background(), session)
		}
	})
	// No flash file: the disc gets a flash of its region.
	flash := cpu.firmware[dc.BIOSSize:]
	if string(flash[0x1a000:0x1a010]) != "00110Dreamcast  " {
		t.Fatalf("flash record %q", flash[0x1a000:0x1a010])
	}
	if !s.GamepadCapable(session) || cpu.runs != 1 || !bytes.Equal(cpu.firmware[:dc.BIOSSize], bios) || !bytes.Equal(flash[:0x1a000], bytes.Repeat([]byte{0xff}, 0x1a000)) {
		t.Fatal("boot handshake or firmware differs")
	}
	if _, ok := s.FetchObservation(); ok {
		t.Fatal("RUN acknowledgment was exposed as guest fetch progress")
	}
	status := buildCorePackageStatus(s, s.Status())
	if units := s.MediaUnits(); len(units) != 1 || units[0] != (ProgramMediaUnit{Mounted: true, Format: packagestore.DreamcastGDIFormat}) {
		t.Fatalf("GDI mount: %+v", units)
	}
	if !protocol.SessionDisplayCapable(status) || !protocol.CpuHdmiCapable(status) || !status.Gamepad || !s.state.isMediaInUse(base+"a.bin") || !s.state.isMediaInUse(strings.TrimSuffix(base, "/")) {
		t.Fatalf("active package %+v", status)
	}
	for i := 0; i < 100 && cpu.polls.Load() == 0; i++ {
		time.Sleep(time.Millisecond)
	}
	if cpu.polls.Load() == 0 {
		t.Fatal("GD-ROM was not serviced")
	}
	if err = s.Keyboard(ctx, session, [9]uint16{}); err != nil {
		t.Fatal(err)
	}
	if err = s.controllerInput(ctx, session, 0, 0x3b1, [2]int8{-128, 127}); err != nil || cpu.pad.Load() != 0x5aa5061e {
		t.Fatalf("Maple %#x %v", cpu.pad.Load(), err)
	}
	if err = s.ControllerButtons(ctx, session, 1, 0); err != nil || cpu.pad.Load() == 0 {
		t.Fatal("Player 2 clobbered Player 1")
	}
	pad := &ProgramMultiInputPlatform{backend: &ProgramBackend{service: s}, session: session, dreamcast: true, nativeControllers: true}
	if err = pad.writeControllerPorts(ctx, []usbhub.GamepadPadState{{ID: 1, Player: 1, LeftX: -32768}}); err != nil || cpu.pad.Load() != 0x00800000 {
		t.Fatalf("analog only %#x %v", cpu.pad.Load(), err)
	}
	if err = pad.writeControllerPorts(ctx, nil); err != nil || cpu.pad.Load() != 0 {
		t.Fatalf("disconnect %#x %v", cpu.pad.Load(), err)
	}
	if err = s.ControllerButtons(ctx, session, 0, 16); err != nil {
		t.Fatal(err)
	}

	var response bytes.Buffer
	serial, err := NewProgramSerialPlatform(s, func() (byte, bool) { return 0, false }, func(ctx context.Context, data []byte) error { _, err := response.Write(data); return err })
	if err != nil {
		t.Fatal(err)
	}
	frame, err := serial.Next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	frame.Text = "1" // Start while physical A remains down.
	if err := serial.dreamcastTap(ctx, session, &frame); err != nil || frame.Text != "" || cpu.pad.Load() != 12 || !strings.Contains(response.String(), "FES_NATIVE_DREAMCAST_PAD ") {
		t.Fatalf("serial tap %#x %q %v", cpu.pad.Load(), response.String(), err)
	}
	for _, field := range []string{"mask=128 polls=", "dma=0 status=10019 ", "errors=0 ", "batches=", "expired=", "work_us=", "between_us=", "yield_us=", "reads=", "read_us=", "races=", "scale_us=", "source=", "presented="} {
		if !strings.Contains(response.String(), field) {
			t.Fatalf("missing %s from %q", field, response.String())
		}
	}
	if err := s.ControllerButtons(ctx, session, 0, 32); err != nil || cpu.pad.Load() != 10 {
		t.Fatalf("physical during tap %#x %v", cpu.pad.Load(), err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for cpu.pad.Load() != 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if cpu.pad.Load() != 2 {
		t.Fatalf("tap release %#x", cpu.pad.Load())
	}
	frame.Text = "2"
	if err := serial.dreamcastTap(ctx, session, &frame); err != nil || cpu.pad.Load() != 6 {
		t.Fatalf("second tap %#x %v", cpu.pad.Load(), err)
	}
	obs, err := s.Return(ctx, session)
	frame.Text = "1"
	if tapErr := serial.dreamcastTap(ctx, session, &frame); !errors.Is(tapErr, ErrProgramSession) || cpu.pad.Load() != 0 {
		t.Fatalf("stale tap %#x %v", cpu.pad.Load(), tapErr)
	}

	if err != nil || !obs.HoldAcknowledged || cpu.stops != 1 || s.Status().State != ProgramReady || s.Status().Error != "" || s.state.isMediaInUse(base+"b.raw") || s.state.window != nil {
		t.Fatalf("stop %v %+v", err, s.Status())
	}
	if units := s.MediaUnits(); len(units) != 0 {
		t.Fatalf("after stop: %+v", units)
	}
	if cpu.releaseCount != 1 || cpu.closeCount != 1 {
		t.Fatalf("bridge data releases=%d closes=%d", cpu.releaseCount, cpu.closeCount)
	}
	if err = s.ControllerButtons(ctx, session, 0, 16); !errors.Is(err, ErrProgramSession) {
		t.Fatalf("stale pad got %v", err)
	}
}

func TestDreamcastHeldFailures(t *testing.T) {
	for _, fault := range []string{"wrong-id", "stale-claim", "window-id", "window-version", "window-granted", "window-draining", "window-fault", "drive-running", "drive-dma", "drive-pio", "drive-aica", "readback"} {
		t.Run(fault, func(t *testing.T) {
			s, cpu, files := dreamcastPlatform(t)
			raw, id := dreamcastFixture(t)
			files["core.fcore"] = &fstest.MapFile{Data: raw}
			files[dreamcastBIOSPath] = &fstest.MapFile{Data: make([]byte, dc.BIOSSize)}
			switch fault {
			case "wrong-id":
				cpu.scan.build[2] ^= 1
			case "stale-claim":
				cpu.claimed = true
			case "window-id":
				cpu.window.regs[0] ^= 1
			case "window-version":
				cpu.window.regs[4] ^= 1
			case "window-granted":
				cpu.window.regs[8] |= 1
			case "window-draining":
				cpu.window.regs[8] &^= 2
			case "window-fault":
				cpu.window.regs[0x24] = 0x100
			case "drive-running":
				cpu.driveFault = 1
			case "drive-dma":
				cpu.driveFault = 4
			case "drive-pio":
				cpu.driveFault = 2
			case "drive-aica":
				cpu.driveFault = 8
			case "readback":
				cpu.corrupt = true
			}
			_, err := s.Launch(t.Context(), s.Status().Generation, packagestore.Request{Path: "core.fcore", PackageID: id})
			if err == nil || s.Status().State != ProgramRebootRequired || cpu.runs != 0 || cpu.configurations != 1 || cpu.cleared != (fault == "readback") {
				t.Fatalf("%v %+v", err, s.Status())
			}
			if fault != "readback" && (cpu.releaseCount != 0 || cpu.closeCount != 0 || cpu.stops != 0) {
				t.Fatalf("unexpected bridge activity before release %d/%d/%d", cpu.releaseCount, cpu.closeCount, cpu.stops)
			}
		})
	}
}

func TestDreamcastEmptyDriveOverlay(t *testing.T) {
	s, cpu, files := dreamcastPlatform(t)
	raw, id := dreamcastFixture(t)
	files["core.fcore"] = &fstest.MapFile{Data: raw}
	files[dreamcastBIOSPath] = &fstest.MapFile{Data: make([]byte, dc.BIOSSize)}
	session, err := s.Launch(t.Context(), s.Status().Generation, packagestore.Request{Path: "core.fcore", PackageID: id})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := s.Return(t.Context(), session); err != nil {
			t.Error(err)
		}
	}()
	if s.Status().State != ProgramRunning || cpu.runs != 1 || len(s.MediaUnits()) != 0 || !protocol.SessionDisplayCapable(buildCorePackageStatus(s, s.Status())) {
		t.Fatalf("status: %+v units: %+v", s.Status(), s.MediaUnits())
	}
	wire := map[string]any{}
	b := &ProgramBackend{service: s, session: session}
	b.describeStandardMedia(s.Status(), wire)
	if _, ok := wire["media_units"]; ok {
		t.Fatalf("unexpected media: %+v", wire)
	}
}

type writableDreamcastTestFS struct {
	fstest.MapFS
	smbOpens map[string]int
}

func (w *writableDreamcastTestFS) Open(name string) (fs.File, error) {
	if strings.HasPrefix(name, SMBMountPrefix+"/") {
		w.smbOpens[name]++
	}
	return w.MapFS.Open(name)
}

func (w *writableDreamcastTestFS) MkdirAll(_ context.Context, name string) error {
	w.MapFS[name] = &fstest.MapFile{Mode: fs.ModeDir | 0o755}
	return nil
}

func (w *writableDreamcastTestFS) ReplaceFile(_ context.Context, name string, data []byte) error {
	w.MapFS[name] = &fstest.MapFile{Data: bytes.Clone(data), Mode: 0o644}
	return nil
}

func (w *writableDreamcastTestFS) RemoveFile(_ context.Context, name string) error {
	if _, ok := w.MapFS[name]; !ok {
		return fs.ErrNotExist
	}
	delete(w.MapFS, name)
	return nil
}

func TestStageSMBDreamcastDiscCacheAndPrepare(t *testing.T) {
	ctx := t.Context()
	s, _, _ := dreamcastPlatform(t)
	wfs := &writableDreamcastTestFS{
		MapFS:    fstest.MapFS{},
		smbOpens: map[string]int{},
	}
	receipt, err := s.state.store.ActiveReceipt()
	if err != nil {
		t.Fatal(err)
	}
	sl := &sharedTestLease{r: receipt}
	store, err := packagestore.New(wfs, sl)
	if err != nil {
		t.Fatal(err)
	}
	s.state.store = store

	bios := bytes.Repeat([]byte{0x5a, 0xa5, 0x74, 0x78}, dc.BIOSSize/4)
	wfs.MapFS[dreamcastBIOSPath] = &fstest.MapFile{Data: bios}

	gdi1Dir := SMBMountPrefix + "/Games/dc/GameOne/"
	gdi1Path := gdi1Dir + "disc.gdi"
	gdi1Desc := []byte("3\n1 0 4 2048 a.bin 0\n2 1 0 2352 b.raw 0\n3 45000 4 2048 c.bin 0\n")
	trackC := make([]byte, 2048)
	copy(trackC, "SEGA SEGAKATANA SEGA ENTERPRISES0000 GD-ROM1/1  U       ")
	trackMTime := time.Unix(1700000000, 0)
	wfs.MapFS[gdi1Path] = &fstest.MapFile{Data: gdi1Desc, ModTime: trackMTime}
	wfs.MapFS[gdi1Dir+"a.bin"] = &fstest.MapFile{Data: bytes.Repeat([]byte{0x11}, 2048), ModTime: trackMTime}
	wfs.MapFS[gdi1Dir+"b.raw"] = &fstest.MapFile{Data: bytes.Repeat([]byte{0x22}, 2352), ModTime: trackMTime}
	wfs.MapFS[gdi1Dir+"c.bin"] = &fstest.MapFile{Data: trackC, ModTime: trackMTime}

	// First stage copies all sibling tracks + GDI + manifest into cache.
	staged1, err := stageSMBDreamcastDisc(ctx, store, gdi1Path, gdi1Desc)
	if err != nil {
		t.Fatalf("stageSMBDreamcastDisc #1: %v", err)
	}
	wantStaged1 := dreamcastSMBCacheDir + "/disc.gdi"
	if staged1 != wantStaged1 {
		t.Fatalf("staged1 = %q, want %q", staged1, wantStaged1)
	}
	if opens := wfs.smbOpens[gdi1Dir+"a.bin"]; opens != 1 {
		t.Fatalf("expected 1 SMB open for a.bin, got %d", opens)
	}

	// Second stage of identical game hits cache without reopening SMB tracks.
	staged1Hit, err := stageSMBDreamcastDisc(ctx, store, gdi1Path, gdi1Desc)
	if err != nil || staged1Hit != wantStaged1 {
		t.Fatalf("cache hit stage = (%q, %v), want (%q, nil)", staged1Hit, err, wantStaged1)
	}
	if opens := wfs.smbOpens[gdi1Dir+"a.bin"]; opens != 1 {
		t.Fatalf("cache hit re-read SMB track a.bin (%d opens)", opens)
	}

	// Patching a track with the same size and a newer mtime invalidates the cache.
	wfs.MapFS[gdi1Dir+"a.bin"] = &fstest.MapFile{Data: bytes.Repeat([]byte{0x99}, 2048), ModTime: trackMTime.Add(time.Second)}
	staged1Patched, err := stageSMBDreamcastDisc(ctx, store, gdi1Path, gdi1Desc)
	if err != nil || staged1Patched != wantStaged1 {
		t.Fatalf("patched track stage = (%q, %v), want (%q, nil)", staged1Patched, err, wantStaged1)
	}
	if opens := wfs.smbOpens[gdi1Dir+"a.bin"]; opens != 2 {
		t.Fatalf("expected patched track to re-stage (2 opens), got %d", opens)
	}
	if got := wfs.MapFS[dreamcastSMBCacheDir+"/a.bin"].Data; len(got) != 2048 || got[0] != 0x99 {
		t.Fatalf("expected updated track bytes in cache, got len=%d first=0x%x", len(got), got[0])
	}

	// prepareDreamcast accepts staged path even after smb0 source disappears.
	delete(wfs.MapFS, gdi1Path)
	delete(wfs.MapFS, gdi1Dir+"a.bin")
	delete(wfs.MapFS, gdi1Dir+"b.raw")
	delete(wfs.MapFS, gdi1Dir+"c.bin")
	prog := &selectedProgram{dreamcast: true}
	if err := s.state.prepareDreamcast(ctx, prog, gdi1Desc, staged1); err != nil {
		t.Fatalf("prepareDreamcast on staged SMB cache: %v", err)
	}
	if prog.disc == nil || prog.disc.dir != dreamcastSMBCacheDir || len(prog.disc.tracks) != 3 {
		t.Fatalf("unexpected prepared disc: %+v", prog.disc)
	}

	// Staging a second game replaces the first game's cached track files.
	gdi2Dir := SMBMountPrefix + "/Games/dc/GameTwo/"
	gdi2Path := gdi2Dir + "game2.gdi"
	gdi2Desc := []byte("3\n1 0 4 2048 t1.bin 0\n2 1 0 2352 t2.raw 0\n3 45000 4 2048 t3.bin 0\n")
	wfs.MapFS[gdi2Path] = &fstest.MapFile{Data: gdi2Desc}
	wfs.MapFS[gdi2Dir+"t1.bin"] = &fstest.MapFile{Data: bytes.Repeat([]byte{0x44}, 2048)}
	wfs.MapFS[gdi2Dir+"t2.raw"] = &fstest.MapFile{Data: bytes.Repeat([]byte{0x55}, 2352)}
	wfs.MapFS[gdi2Dir+"t3.bin"] = &fstest.MapFile{Data: trackC}
	staged2, err := stageSMBDreamcastDisc(ctx, store, gdi2Path, gdi2Desc)
	if err != nil || staged2 != dreamcastSMBCacheDir+"/game2.gdi" {
		t.Fatalf("stageSMBDreamcastDisc #2 = (%q, %v)", staged2, err)
	}
	if _, stale := wfs.MapFS[dreamcastSMBCacheDir+"/a.bin"]; stale {
		t.Fatal("expected previous cached track a.bin evicted")
	}
	if _, stale := wfs.MapFS[dreamcastSMBCacheDir+"/disc.gdi"]; stale {
		t.Fatal("expected previous cached disc.gdi evicted")
	}
	if _, ok := wfs.MapFS[dreamcastSMBCacheDir+"/t1.bin"]; !ok {
		t.Fatal("expected new cached track t1.bin present")
	}
}
