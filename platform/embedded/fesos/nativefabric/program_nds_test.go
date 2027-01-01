// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	stdimage "image"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/sources/software/protocol"
)

type ndsMockHW struct {
	mu           sync.Mutex
	status       uint32
	session      uint32
	cardBytes    uint32
	media        uint32
	progress     uint32
	cursor       uint32
	keys         uint32
	touch        uint32
	mem          map[uint32]uint32
	isHeld       func() bool
	saveReadHeld bool
}

func newNDSMockHW() *ndsMockHW {
	return &ndsMockHW{
		status:  cg.FesDe25NdsLoaderStatusMemoryReady | cg.FesDe25NdsLoaderStatusDrained,
		session: cg.FesDe25NdsLoaderSessionDrained | cg.FesDe25NdsLoaderSessionWindowIdle,
		mem:     map[uint32]uint32{},
	}
}

func (m *ndsMockHW) Read32(off uint32) (uint32, error) {
	switch off {
	case cg.FesDe25NdsLoaderIdOffset:
		return cg.FesDe25NdsLoaderId, nil
	case cg.FesDe25NdsLoaderVersionOffset:
		return cg.FesDe25NdsLoaderVersion, nil
	case cg.FesDe25NdsLoaderStatusOffset:
		return m.status, nil
	case cg.FesDe25NdsLoaderSessionStatusOffset:
		return m.session, nil
	case cg.FesDe25NdsLoaderCardBytesOffset:
		return m.cardBytes, nil
	case cg.FesDe25NdsLoaderMediaOffset:
		return m.media, nil
	case cg.FesDe25NdsLoaderProgressOffset:
		return m.progress, nil
	case cg.FesDe25NdsLoaderCursorOffset:
		return m.cursor, nil
	case cg.FesDe25NdsLoaderDataOffset:
		addr := m.cursor
		m.cursor += 4
		if m.isHeld != nil && m.isHeld() && addr >= cg.FesDe25NdsLoaderSaveBase && addr < cg.FesDe25NdsLoaderSaveBase+0x100000 {
			if m.status&cg.FesDe25NdsLoaderStatusStaging == 0 {
				m.saveReadHeld = true
			}
		}
		return m.mem[addr], nil
	default:
		return 0, nil
	}
}

func (m *ndsMockHW) Write32(off, val uint32) error {
	switch off {
	case cg.FesDe25NdsLoaderCardBytesOffset:
		m.cardBytes = val
	case cg.FesDe25NdsLoaderMediaOffset:
		m.media = val
	case cg.FesDe25NdsLoaderCursorOffset:
		m.cursor = val
	case cg.FesDe25NdsLoaderDataOffset:
		addr := m.cursor
		m.mem[addr] = val
		m.cursor += 4
		if addr >= cg.FesDe25NdsLoaderCardBase && addr < cg.FesDe25NdsLoaderCardBase+m.cardBytes {
			end := addr - cg.FesDe25NdsLoaderCardBase + 4
			if end > m.cardBytes {
				end = m.cardBytes
			}
			if end > m.progress {
				m.progress = end
			}
			if m.progress == m.cardBytes {
				m.status = cg.FesDe25NdsLoaderStatusMemoryReady | cg.FesDe25NdsLoaderStatusDrained | cg.FesDe25NdsLoaderStatusStaging | cg.FesDe25NdsLoaderStatusLoaded
			}
		}
	case cg.FesDe25NdsLoaderCmdOffset:
		switch val {
		case cg.FesDe25NdsLoaderCmdLoad:
			m.status = cg.FesDe25NdsLoaderStatusMemoryReady | cg.FesDe25NdsLoaderStatusDrained | cg.FesDe25NdsLoaderStatusStaging
			m.progress = 0
		case cg.FesDe25NdsLoaderCmdRun:
			m.status = cg.FesDe25NdsLoaderStatusMemoryReady | cg.FesDe25NdsLoaderStatusRunning
			m.session = cg.FesDe25NdsLoaderSessionGrantValid | cg.FesDe25NdsLoaderSessionRunning
		case cg.FesDe25NdsLoaderCmdStop:
			m.status = cg.FesDe25NdsLoaderStatusMemoryReady | cg.FesDe25NdsLoaderStatusDrained
			m.session = cg.FesDe25NdsLoaderSessionDrained | cg.FesDe25NdsLoaderSessionWindowIdle
		}
	case cg.FesDe25NdsLoaderKeysOffset:
		m.keys = val
	case cg.FesDe25NdsLoaderTouchOffset:
		m.touch = val
	}
	return nil
}

type ndsTestCPU struct {
	*batchedStandardCPU
	hw *ndsMockHW
}

func (c *ndsTestCPU) WithNDSBatch(_ uint64, use func(computer.IO) error) error {
	c.hw.mu.Lock()
	defer c.hw.mu.Unlock()
	return use(c.hw)
}

func buildTestNDSCard(t *testing.T) ([]byte, string) {
	t.Helper()
	rom := make([]byte, 1024)
	binary.LittleEndian.PutUint32(rom[0x20:], 0x200)
	binary.LittleEndian.PutUint32(rom[0x24:], 0x02000000)
	binary.LittleEndian.PutUint32(rom[0x28:], 0x02000000)
	binary.LittleEndian.PutUint32(rom[0x2c:], 64)
	binary.LittleEndian.PutUint32(rom[0x30:], 0x240)
	binary.LittleEndian.PutUint32(rom[0x34:], 0x037fffe0)
	binary.LittleEndian.PutUint32(rom[0x38:], 0x037fffe0)
	binary.LittleEndian.PutUint32(rom[0x3c:], 64)
	rom[0x14] = 6
	for i := 512; i < len(rom); i++ {
		rom[i] = byte(i*13 + 1)
	}
	sum := sha256.Sum256(rom)
	return rom, hex.EncodeToString(sum[:])
}

func setupNDSHarness(t *testing.T) (context.Context, *romProgramFixture, controllableProgramTarget, *packagestore.Store, *failSaveLibraryFS, *ndsMockHW, []byte, string, []byte, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	loader, err = loader.WithDE25StandardScanout()
	if err != nil {
		t.Fatal(err)
	}
	r.f.loader = loader
	r.f.s.state.loader = loader

	fsWrap := &failSaveLibraryFS{
		libraryTestFS: &libraryTestFS{rwStandardFS: &rwStandardFS{MapFS: fstest.MapFS{}}},
	}
	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	store, err := packagestore.New(fsWrap, sl)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetLibraryDataRoots(packagestore.FESData3CoreDataRoot, packagestore.FESData3MediaDataRoot, packagestore.FESData3StagedDiskImagesRoot); err != nil {
		t.Fatal(err)
	}
	r.f.s.state.store = store

	ndsSpec := runtimeadmission.DE25StandardCore{
		ID: protocol.NDSCore,
		Interfaces: []runtimeadmission.DE25StandardInterface{
			{ID: cg.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
			{ID: runtimeadmission.DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
			{ID: runtimeadmission.DE25NDSLoaderInterfaceID, Major: 1, Minor: 0, Required: true},
			{ID: runtimeadmission.DE25NativeCaptureID, Major: 1, Minor: 0, Required: false},
		},
		ABIMinor:  0,
		Gamepad:   true,
		HPSWindow: true,
	}
	req, files, _, _ := standardPackageFixture(t, loader, ndsSpec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	ndsPkg := files[req.Path]

	caps := uint32(cg.FesComputerCapabilityVideoFixed720p60 |
		cg.FesComputerCapabilityKeyboardHid |
		cg.FesComputerCapabilityGamepadPorts |
		cg.FesComputerCapabilityAudioPcmS16Stereo48k |
		cg.FesComputerCapabilityVideoSessionDisplay |
		cg.FesComputerCapabilityMemoryHpsDdr)
	port := newStandardMockPort(r.f.cpu.computerCPU, 0, caps, "0123456789abcdef0123456789abcdef", 0)
	r.f.cpu.port = port
	hw := newNDSMockHW()
	hw.isHeld = func() bool { return port.held }
	r.f.loader.boot.cpu = &ndsTestCPU{
		batchedStandardCPU: &batchedStandardCPU{reloadCPU: r.f.cpu, port: port},
		hw:                 hw,
	}

	winMem := &fakeWindowMem{buf: make([]byte, cg.FesDe25HpsWindowSpan)}
	winIO := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	if err := r.f.s.SetHPSWindowOpener(func(ctx context.Context, gen, span uint64) (*hpswindow.Window, error) {
		hw.mu.Lock()
		hw.session |= cg.FesDe25NdsLoaderSessionGrantValid
		hw.mu.Unlock()
		return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{
			Base: 0x2000_0000, Span: uint64(len(winMem.buf)), Generation: gen,
		})
	}); err != nil {
		t.Fatal(err)
	}

	_, controller := newProgramNetwork(t)
	if err := r.f.s.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(r.f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	target := controllableProgramTarget{
		programTarget: programTarget{r.f.s, r.f.s.Status().Owner, testProgramBootID},
		backend:       backend,
	}
	card, cardSHA := buildTestNDSCard(t)
	return ctx, r, target, store, fsWrap, hw, ndsPkg, req.PackageID, card, cardSHA
}

func TestNDSAdmissionInputTouchAndBackup(t *testing.T) {
	ctx, r, target, store, _, hw, ndsPkg, pkgID, card, cardSHA := setupNDSHarness(t)

	// Reject missing card binding.
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(ndsPkg)), bytes.NewReader(ndsPkg), pkgID, protocol.LibraryMachineBinding{
		GameID: "mkds",
	}); apiErr == nil || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("expected CodeBadRequest without NDSCard, got %+v", apiErr)
	}

	// Register mock CPU-HDMI backend before launch so NDS auto-starts stacked CPU-HDMI.
	fb := newTestCaptureBackend(t)
	r.f.s.state.cpuHdmiBackendOpen = func(context.Context, *programService, ProgramServiceStatus) (cpuhdmi.Backend, error) {
		return fb, nil
	}

	// Stage card and launch direct boot.
	if _, err := store.StageDiskImage(ctx, cardSHA, int64(len(card)), bytes.NewReader(card)); err != nil {
		t.Fatal(err)
	}
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(ndsPkg)), bytes.NewReader(ndsPkg), pkgID, protocol.LibraryMachineBinding{
		GameID:  "mkds",
		NDSCard: &protocol.NDSCard{SHA256: cardSHA, SaveBytes: 512},
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(nds): %+v", apiErr)
	}
	if got := r.f.s.SessionDisplayPicture(); got != stdimage.Rect(400, 0, 880, 720) {
		t.Fatalf("SessionDisplayPicture() = %v want (400,0)-(880,720)", got)
	}

	sess := ProgramSession{service: r.f.s.state, generation: r.f.s.Status().Generation}
	if !r.f.s.GamepadCapable(sess) {
		t.Fatal("expected NDS GamepadCapable == true")
	}
	if err := r.f.s.ControllerButtons(ctx, sess, 0, 1<<4); err != nil { // pad A, the bottom button, is the DS's B
		t.Fatalf("ControllerButtons P1: %v", err)
	}
	if hw.keys != 2 {
		t.Fatalf("keys=%#x want 2", hw.keys)
	}

	touchTarget := protocol.RuntimeInputIdentity{
		Kind:            protocol.RuntimeInputDescribed,
		RuntimeInstance: strings.Repeat("c", 32),
		PackageID:       pkgID,
		Generation:      r.f.s.Status().Generation,
	}
	src := NewVirtualMultiSource(nil)
	bridge := NewRemoteInputBridge(src, r.f.s, testProgramBootID)
	tok := bytes.Repeat([]byte{0x44}, 16)
	if _, err := bridge.Attach(ctx, agentapi.RemoteInputSpec{Session: 12, Token: tok, Core: protocol.NDSCore, NDSTouch: &touchTarget}); err != nil {
		t.Fatal(err)
	}
	c1, c2 := net.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- bridge.ServeStream(ctx, 12, c2, nil)
	}()
	hello, _ := json.Marshal(remoteStreamHello{Version: protocol.InputVersion, Session: 12, Core: protocol.NDSCore, Proof: hex.EncodeToString(tok)})
	_, _ = c1.Write(append(hello, '\n'))
	br := bufio.NewReader(c1)
	if _, err := br.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	touchFrame := protocol.InputFrame{
		Header:       protocol.InputHeader{Type: protocol.InputTypeInput, Session: 12},
		Seq:          1,
		ServerMonoNS: touchTarget.Generation,
		Device:       protocol.InputDeviceNDSTouch,
		Kind:         protocol.InputKindNDSTouch,
		Action:       2,
		Code:         1,
		Value:        int32(500 | (500 << 16)),
	}
	wire, err := protocol.EncodeInputFrame(touchFrame)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c1.Write(wire); err != nil {
		t.Fatal(err)
	}
	// Send ping receipt to ensure touch frame was processed.
	ping, _ := protocol.EncodeInputFrame(protocol.InputFrame{Header: protocol.InputHeader{Type: protocol.InputTypePing, Flags: protocol.InputFlagReceiptRequested, Session: 12}, Seq: 2})
	_, _ = c1.Write(ping)
	if _, err := protocol.DecodeInputFrame(br, 4096); err != nil {
		t.Fatal(err)
	}
	if hw.touch&cg.FesDe25NdsLoaderPenDown == 0 {
		t.Fatalf("expected pen down after remote touch frame, got %#x", hw.touch)
	}
	// Closing stream releases pen.
	_ = c1.Close()
	<-done
	if hw.touch != 0 {
		t.Fatalf("expected pen release on stream close, got %#x", hw.touch)
	}

	// Focusing launcher display while CPU-HDMI is running lifts a held pen
	// and ignores subsequent pen-down reports until focus is released.
	if err := r.f.s.SetNDSTouch(ctx, touchTarget, 500, 500, true); err != nil {
		t.Fatalf("SetNDSTouch down before focus: %v", err)
	}
	if hw.touch&cg.FesDe25NdsLoaderPenDown == 0 {
		t.Fatalf("expected pen down before focus, got %#x", hw.touch)
	}
	r.f.s.state.sessionDisplay.mu.Lock()
	r.f.s.state.sessionDisplay.picture = stdimage.Rect(400, 0, 880, 720)
	r.f.s.state.sessionDisplay.mu.Unlock()
	sdBind := protocol.DevelopmentMediaBinding{PackageID: pkgID, Generation: touchTarget.Generation}
	if apiErr := r.f.s.SetSessionDisplay(ctx, protocol.SessionDisplayFocused, sdBind); apiErr != nil {
		t.Fatalf("SetSessionDisplay(focused): %+v", apiErr)
	}
	if hw.touch != 0 {
		t.Fatalf("expected pen release on CPU-HDMI focus, got %#x", hw.touch)
	}
	if err := r.f.s.SetNDSTouch(ctx, touchTarget, 500, 500, true); err != nil {
		t.Fatalf("SetNDSTouch while focused: %v", err)
	}
	if hw.touch != 0 {
		t.Fatalf("expected pen-down ignored while focused, got %#x", hw.touch)
	}
	if apiErr := r.f.s.SetSessionDisplay(ctx, protocol.SessionDisplayClosed, sdBind); apiErr != nil {
		t.Fatalf("SetSessionDisplay(closed): %+v", apiErr)
	}

	// Untouched 0xFF backup creates no file on Stop.
	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatal(stopErr)
	}
	if hw.saveReadHeld {
		t.Fatal("DS backup was read while execution reset was held")
	}
	if b, err := store.LoadNDSBackup(ctx, "mkds", cardSHA, 512); err != nil || b != nil {
		t.Fatalf("expected no backup file for untouched 0xFF boot, got (%v,%v)", len(b), err)
	}
}

func TestNDSStopRetainsPendingBackupAcrossNoSpace(t *testing.T) {
	ctx, r, target, store, fsWrap, hw, ndsPkg, pkgID, card, cardSHA := setupNDSHarness(t)
	if _, err := store.StageDiskImage(ctx, cardSHA, int64(len(card)), bytes.NewReader(card)); err != nil {
		t.Fatal(err)
	}
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(ndsPkg)), bytes.NewReader(ndsPkg), pkgID, protocol.LibraryMachineBinding{
		GameID:  "mkds",
		NDSCard: &protocol.NDSCard{SHA256: cardSHA, SaveBytes: 512},
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(nds): %+v", apiErr)
	}

	hw.mu.Lock()
	hw.mem[cg.FesDe25NdsLoaderSaveBase] = 0xDEADBEEF
	hw.mu.Unlock()
	fsWrap.failWrite = fat.ErrNoSpace

	stStop, stopErr := target.Stop(ctx)
	if stopErr == nil || stopErr.Code != protocol.CodeSaveFailed {
		t.Fatalf("Stop with ErrNoSpace = (%+v, %+v), want CodeSaveFailed", stStop, stopErr)
	}
	if cur := r.f.s.Status(); cur.State != ProgramReady {
		t.Fatalf("expected ProgramReady after recoverable Stop ErrNoSpace, got %s", cur.State)
	}
	if hw.saveReadHeld {
		t.Fatal("DS backup was read while execution reset was held")
	}

	// Refuse relaunch while pending backup remains unflushed.
	if _, lErr := target.LoadLibraryMachineCore(ctx, int64(len(ndsPkg)), bytes.NewReader(ndsPkg), pkgID, protocol.LibraryMachineBinding{
		GameID:  "mkds",
		NDSCard: &protocol.NDSCard{SHA256: cardSHA, SaveBytes: 512},
	}); lErr == nil {
		t.Fatal("expected relaunch refusal while DS backup remains unflushed")
	}

	// Clear ErrNoSpace and retry Stop -> retained backup flushes cleanly.
	fsWrap.failWrite = nil
	if stRetry, retryErr := target.Stop(ctx); retryErr != nil || stRetry.State != protocol.StateIdle {
		t.Fatalf("Stop retry = (%+v, %+v)", stRetry, retryErr)
	}
	if cur := r.f.s.Status(); cur.Error != "" {
		t.Fatalf("expected cleared error after retry, got %q", cur.Error)
	}
	saved, err := store.LoadNDSBackup(ctx, "mkds", cardSHA, 512)
	if err != nil || len(saved) != 512 || binary.LittleEndian.Uint32(saved[:4]) != 0xDEADBEEF {
		t.Fatalf("persisted DS backup mismatch after retry: err=%v len=%d", err, len(saved))
	}
}
