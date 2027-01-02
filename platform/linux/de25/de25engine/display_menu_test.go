// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

const testM11Instance = "0123456789abcdef0123456789abcdef"

func testM11Hex64(ch string) string { return strings.Repeat(ch, 64) }

type fakeNativeCapture struct {
	last NativeCaptureRequest
	res  protocol.NativeCaptureResult
	err  *ErrorPayload
}

func (f *fakeNativeCapture) HandleNativeCapture(_ context.Context, req NativeCaptureRequest) (protocol.NativeCaptureResult, *ErrorPayload) {
	f.last = req
	if f.err != nil {
		return protocol.NativeCaptureResult{}, f.err
	}
	if f.res.CaptureID != "" {
		return f.res, nil
	}
	return protocol.NativeCaptureResult{CaptureID: req.CaptureID, CaptureState: "running"}, nil
}

type fakeCPUHDMI struct {
	started bool
	opts    CPUHDMIStartOptions
	status  bool
	stopped bool
	err     *ErrorPayload
}

func (f *fakeCPUHDMI) StartCPUHDMI(_ context.Context, opts CPUHDMIStartOptions) (*protocol.CpuHdmiStatus, *ErrorPayload) {
	f.started = true
	f.opts = opts
	if f.err != nil {
		return nil, f.err
	}
	return &protocol.CpuHdmiStatus{State: "running", Scale: opts.Scale, Mode: opts.Mode, Stripes: opts.Stripes, CRT: opts.CRT, CPU: opts.CPU, PollUS: opts.PollUS}, nil
}

func (f *fakeCPUHDMI) CPUHDMIStatus(_ context.Context) (*protocol.CpuHdmiStatus, *ErrorPayload) {
	f.status = true
	if f.err != nil {
		return nil, f.err
	}
	return &protocol.CpuHdmiStatus{State: "idle"}, nil
}

func (f *fakeCPUHDMI) StopCPUHDMI(_ context.Context) (*protocol.CpuHdmiStatus, *ErrorPayload) {
	f.stopped = true
	if f.err != nil {
		return nil, f.err
	}
	return &protocol.CpuHdmiStatus{State: "idle"}, nil
}

type fakeHDMIPRShell struct {
	last HDMIPRShellRequest
	err  *ErrorPayload
}

func (f *fakeHDMIPRShell) HandleHDMIPRShell(_ context.Context, req HDMIPRShellRequest) (*protocol.HdmiPrShellStatus, *ErrorPayload) {
	f.last = req
	if f.err != nil {
		return nil, f.err
	}
	return &protocol.HdmiPrShellStatus{Supported: true, ActivePersona: req.Persona}, nil
}

type fakeMenuPrep struct {
	mu      sync.Mutex
	gen     uint64
	slot    int
	seq     uint64
	commitN int
	abortN  int
	parent  *fakeMenuDisplay
}

func (p *fakeMenuPrep) Reply() MenuFrameReply {
	slot := p.slot
	return MenuFrameReply{Generation: p.gen, Slot: &slot, Preparation: 1}
}

func (p *fakeMenuPrep) Commit(_ context.Context, generation uint64, slot uint8) (MenuFrameReply, *ErrorPayload) {
	p.mu.Lock()
	p.commitN++
	p.mu.Unlock()
	p.parent.mu.Lock()
	p.parent.commitGen = generation
	p.parent.commitSlot = slot
	p.parent.committed++
	p.parent.mu.Unlock()
	s := int(slot)
	seq := p.seq
	return MenuFrameReply{Generation: generation, Slot: &s, DisplayedSequence: &seq}, nil
}

func (p *fakeMenuPrep) Abort() {
	p.mu.Lock()
	p.abortN++
	p.mu.Unlock()
	p.parent.mu.Lock()
	p.parent.aborted++
	p.parent.mu.Unlock()
}

type fakeMenuDisplay struct {
	mu             sync.Mutex
	cfgPath, cfgID string
	grantGen       uint64
	grantMapping   bool
	beginGen       uint64
	commitGen      uint64
	commitSlot     uint8
	committed      int
	aborted        int
	audio          []int16
	dispPkg        string
	dispGen        uint64
	dispVisible    bool
	dispFocus      bool
	refreshHZ      uint32
	err            *ErrorPayload
}

func (f *fakeMenuDisplay) ConfigureMenu(_ context.Context, packagePath, packageID string) *ErrorPayload {
	f.cfgPath, f.cfgID = packagePath, packageID
	return f.err
}

func (f *fakeMenuDisplay) MenuFrameGrant(_ context.Context, generation uint64, frameMapping bool) *ErrorPayload {
	f.grantGen, f.grantMapping = generation, frameMapping
	return f.err
}

func (f *fakeMenuDisplay) MenuFrameBegin(_ context.Context, generation uint64) (MenuFramePreparation, *ErrorPayload) {
	f.mu.Lock()
	f.beginGen = generation
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return &fakeMenuPrep{gen: generation, slot: 1, seq: 42, parent: f}, nil
}

func (f *fakeMenuDisplay) MenuFrameCommit(_ context.Context, generation uint64, slot uint8) (MenuFrameReply, *ErrorPayload) {
	f.mu.Lock()
	f.commitGen, f.commitSlot = generation, slot
	f.mu.Unlock()
	if f.err != nil {
		return MenuFrameReply{}, f.err
	}
	s := int(slot)
	seq := uint64(42)
	return MenuFrameReply{Generation: generation, Slot: &s, DisplayedSequence: &seq}, nil
}

func (f *fakeMenuDisplay) MenuAudio(_ context.Context, pcm []int16) *ErrorPayload {
	f.audio = append([]int16(nil), pcm...)
	return f.err
}

func (f *fakeMenuDisplay) SessionDisplay(_ context.Context, packageID string, generation uint64, visible, launcherFocus bool) *ErrorPayload {
	f.dispPkg, f.dispGen, f.dispVisible, f.dispFocus = packageID, generation, visible, launcherFocus
	return f.err
}

func (f *fakeMenuDisplay) DisplayRefresh(_ context.Context, refreshHZ uint32) *ErrorPayload {
	f.refreshHZ = refreshHZ
	return f.err
}

func int64Ptr(v int64) *int64   { return &v }
func uint64Ptr(v uint64) *uint64 { return &v }
func boolPtr(v bool) *bool      { return &v }

func encodePCMBase64(samples []int16) string {
	buf := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(s))
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func TestDisplayMenuUnsupportedWithoutBackends(t *testing.T) {
	ctx := context.Background()
	eng, err := New(Config{
		FPGA:              newFakeFPGA(),
		SkipBoardCheck:    true,
		RuntimeInstanceID: testM11Instance,
	})
	if err != nil {
		t.Fatal(err)
	}
	eng.generation = 3
	eng.activePackage = &ActivePackage{
		PackageID:  testM11Hex64("a"),
		Descriptor: corepackage.Descriptor{},
	}

	cases := []Request{
		{Protocol: ProtocolVersion, Operation: "native_capture_status", RuntimeInstance: testM11Instance, CaptureID: testM11Hex64("1"), PackageID: testM11Hex64("a"), CoreGeneration: 3},
		{Protocol: ProtocolVersion, Operation: "cpu_hdmi_status"},
		{Protocol: ProtocolVersion, Operation: "hdmi_pr_shell_status"},
		{Protocol: ProtocolVersion, Operation: "configure_menu", PackagePath: "/tmp/menu", PackageID: testM11Hex64("b")},
		{Protocol: ProtocolVersion, Operation: "menu_frame_grant", ExpectedGeneration: 3},
		{Protocol: ProtocolVersion, Operation: "menu_frame_begin", ExpectedGeneration: 3},
		{Protocol: ProtocolVersion, Operation: "menu_frame_commit", Generation: 3, Slot: int64Ptr(1)},
		{Protocol: ProtocolVersion, Operation: "menu_audio", PCMB64: encodePCMBase64([]int16{1, -1})},
		{Protocol: ProtocolVersion, Operation: "session_display", ExpectedPackageID: testM11Hex64("a"), ExpectedGeneration: 3, Visible: boolPtr(true), Focus: "launcher"},
		{Protocol: ProtocolVersion, Operation: "display_refresh", RefreshHZ: uint64Ptr(60)},
	}
	for _, req := range cases {
		resp := eng.Handle(ctx, req)
		if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported_interface" {
			t.Fatalf("%s: got %+v, want unsupported_interface", req.Operation, resp)
		}
	}
}

func TestNativeCaptureValidationAndDispatch(t *testing.T) {
	ctx := context.Background()
	nc := &fakeNativeCapture{}
	eng, err := New(Config{
		FPGA:              newFakeFPGA(),
		SkipBoardCheck:    true,
		RuntimeInstanceID: testM11Instance,
		NativeCapture:     nc,
	})
	if err != nil {
		t.Fatal(err)
	}
	eng.generation = 7

	resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "native_capture_status", RuntimeInstance: testM11Instance, CaptureID: testM11Hex64("1"), PackageID: testM11Hex64("2"), CoreGeneration: 0})
	if resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("zero gen: got %+v, want invalid_request", resp)
	}
	resp = eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "native_capture_status", RuntimeInstance: testM11Instance, CaptureID: testM11Hex64("1"), PackageID: testM11Hex64("2"), CoreGeneration: 6})
	if resp.OK || resp.Error.Code != "stale_revision" || resp.CaptureID != "" {
		t.Fatalf("stale gen: got %+v, want stale_revision without receipt", resp)
	}
	resp = eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "native_capture_start", RuntimeInstance: testM11Instance, CaptureID: testM11Hex64("1"), PackageID: testM11Hex64("2"), CoreGeneration: 7, Address: "127.0.0.1", Port: 0, Ticket: testM11Hex64("3")})
	if resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("zero port: got %+v, want invalid_request", resp)
	}
	var wireReq Request
	if err := json.Unmarshal([]byte(`{"protocol":2,"operation":"native_capture_start","runtime_instance":"`+testM11Instance+`","capture_id":"`+testM11Hex64("1")+`","package_id":"`+testM11Hex64("2")+`","core_generation":7,"address":"127.0.0.1","port":19876,"ticket":"`+testM11Hex64("3")+`"}`), &wireReq); err != nil {
		t.Fatalf("unmarshal high port: %v", err)
	}
	resp = eng.Handle(ctx, wireReq)
	if !resp.OK || resp.CaptureID != testM11Hex64("1") || resp.CaptureState != "running" || nc.last.Port != 19876 {
		t.Fatalf("start high port: resp=%+v last=%+v", resp, nc.last)
	}
}

func TestCPUHDMIValidationAndDispatch(t *testing.T) {
	ctx := context.Background()
	hdmi := &fakeCPUHDMI{}
	eng, err := New(Config{
		FPGA:           newFakeFPGA(),
		SkipBoardCheck: true,
		CPUHDMI:        hdmi,
	})
	if err != nil {
		t.Fatal(err)
	}

	bads := []Request{
		{Protocol: ProtocolVersion, Operation: "cpu_hdmi_start", Scale: "cubic"},
		{Protocol: ProtocolVersion, Operation: "cpu_hdmi_start", Mode: "line"},
		{Protocol: ProtocolVersion, Operation: "cpu_hdmi_start", Stripes: int64Ptr(0)},
		{Protocol: ProtocolVersion, Operation: "cpu_hdmi_start", Stripes: int64Ptr(17)},
		{Protocol: ProtocolVersion, Operation: "cpu_hdmi_start", CRT: "bloom"},
		{Protocol: ProtocolVersion, Operation: "cpu_hdmi_start", CPU: int64Ptr(-1)},
		{Protocol: ProtocolVersion, Operation: "cpu_hdmi_start", CPU: int64Ptr(64)},
		{Protocol: ProtocolVersion, Operation: "cpu_hdmi_start", PollUS: int64Ptr(9)},
		{Protocol: ProtocolVersion, Operation: "cpu_hdmi_start", PollUS: int64Ptr(5001)},
	}
	for _, r := range bads {
		if resp := eng.Handle(ctx, r); resp.OK || resp.Error.Code != "invalid_request" {
			t.Fatalf("expected invalid_request for %+v, got %+v", r, resp)
		}
	}

	resp := eng.Handle(ctx, Request{
		Protocol:  ProtocolVersion,
		Operation: "cpu_hdmi_start",
		Scale:     "bilinear",
		Mode:      "stripe",
		Stripes:   int64Ptr(4),
		CRT:       "scanlines",
		CPU:       int64Ptr(2),
		Realtime:  boolPtr(true),
		PollUS:    int64Ptr(250),
	})
	if !resp.OK || !hdmi.started || resp.CPUHDMI == nil || resp.CPUHDMI.State != "running" || resp.CPUHDMI.Stripes != 4 || resp.CPUHDMI.PollUS != 250 {
		t.Fatalf("cpu_hdmi_start: resp=%+v opts=%+v", resp, hdmi.opts)
	}
	if r := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "cpu_hdmi_status"}); !r.OK || r.CPUHDMI == nil || r.CPUHDMI.State != "idle" || !hdmi.status {
		t.Fatalf("cpu_hdmi_status failed: %+v", r)
	}
	if r := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "cpu_hdmi_stop"}); !r.OK || r.CPUHDMI == nil || !hdmi.stopped {
		t.Fatalf("cpu_hdmi_stop failed: %+v", r)
	}
}

func TestHDMIPRShellValidationAndDispatch(t *testing.T) {
	ctx := context.Background()
	pr := &fakeHDMIPRShell{}
	eng, err := New(Config{
		FPGA:           newFakeFPGA(),
		SkipBoardCheck: true,
		HDMIPRShell:    pr,
	})
	if err != nil {
		t.Fatal(err)
	}

	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "hdmi_pr_shell_start"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("empty start: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "hdmi_pr_shell_start", BundlePath: "rel/path"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("rel bundle_path: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "hdmi_pr_shell_switch", Persona: "bad/name"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad persona: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "hdmi_pr_shell_switch", Persona: "ao486", GameID: "doom"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("game_id without ata_disk: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "hdmi_pr_shell_switch", Persona: "ao486", ATADisk: json.RawMessage(`{"path":"/tmp/d"}`)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("ata_disk without game_id: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "hdmi_pr_shell_switch", Persona: "ao486", GameID: "Bad_ID", ATADisk: json.RawMessage(`{"path":"/tmp/d"}`)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad game_id: got %+v", resp)
	}

	resp := eng.Handle(ctx, Request{
		Protocol:          ProtocolVersion,
		Operation:         "hdmi_pr_shell_switch",
		Persona:           "ao486-v1",
		FirmwarePath:      "/lib/firmware/ao486.rbf",
		RequiresHPSWindow: boolPtr(true),
		GameID:            "doom-1993",
		ATADisk:           json.RawMessage(`{"path":"/tmp/doom.vhd"}`),
	})
	if !resp.OK || resp.HDMIPRShell == nil || !resp.HDMIPRShell.Supported || resp.HDMIPRShell.ActivePersona != "ao486-v1" || !pr.last.RequiresHPSWindow || pr.last.GameID != "doom-1993" {
		t.Fatalf("switch: resp=%+v last=%+v", resp, pr.last)
	}
	for _, op := range []string{"hdmi_pr_shell_status", "hdmi_pr_shell_stop_to_idle", "hdmi_pr_shell_shutdown"} {
		if r := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: op}); !r.OK || r.HDMIPRShell == nil {
			t.Fatalf("%s failed: %+v", op, r)
		}
	}
}

func TestMenuDisplayAudioSessionAndRefresh(t *testing.T) {
	ctx := context.Background()
	md := &fakeMenuDisplay{}
	eng, err := New(Config{
		FPGA:           newFakeFPGA(),
		SkipBoardCheck: true,
		MenuDisplay:    md,
	})
	if err != nil {
		t.Fatal(err)
	}
	pkgID := testM11Hex64("c")
	eng.generation = 4
	eng.activePackage = &ActivePackage{PackageID: pkgID}

	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "configure_menu", PackagePath: "relative", PackageID: pkgID}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("configure_menu relative: got %+v", resp)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "configure_menu", PackagePath: "/opt/menu", PackageID: pkgID}).OK || md.cfgPath != "/opt/menu" {
		t.Fatal("configure_menu failed")
	}

	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "menu_frame_grant", ExpectedGeneration: 0}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("grant zero gen: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "menu_frame_begin", ExpectedGeneration: 99}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("begin stale gen: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "menu_frame_commit", Generation: 4, Slot: int64Ptr(2)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("commit out-of-range slot: got %+v", resp)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "menu_frame_grant", ExpectedGeneration: 4, FrameMapping: true}).OK || md.grantGen != 4 || !md.grantMapping {
		t.Fatal("menu_frame_grant failed")
	}
	var commitReq Request
	if err := json.Unmarshal([]byte(`{"protocol":2,"operation":"menu_frame_commit","generation":4,"slot":1}`), &commitReq); err != nil {
		t.Fatal(err)
	}
	if r := eng.Handle(ctx, commitReq); !r.OK || r.MenuFrame == nil || r.MenuFrame.DisplayedSequence == nil || *r.MenuFrame.DisplayedSequence != 42 {
		t.Fatalf("menu_frame_commit failed: %+v", r)
	}

	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "menu_audio", PCMB64: "not!base64"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("menu_audio bad b64: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "menu_audio", PCMB64: base64.StdEncoding.EncodeToString([]byte{1, 2})}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("menu_audio short frame: got %+v", resp)
	}
	tooBig := make([]byte, 8196)
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "menu_audio", PCMB64: base64.StdEncoding.EncodeToString(tooBig)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("menu_audio oversized: got %+v", resp)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "menu_audio", PCMB64: encodePCMBase64([]int16{1000, -2000})}).OK || len(md.audio) != 2 || md.audio[0] != 1000 || md.audio[1] != -2000 {
		t.Fatalf("menu_audio valid failed: %+v", md.audio)
	}

	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "session_display", ExpectedPackageID: pkgID, ExpectedGeneration: 4, Visible: boolPtr(false), Focus: "launcher"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("launcher focus while hidden: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "session_display", ExpectedPackageID: pkgID, ExpectedGeneration: 3, Visible: boolPtr(true), Focus: "machine"}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("stale session_display: got %+v", resp)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "session_display", ExpectedPackageID: pkgID, ExpectedGeneration: 4, Visible: boolPtr(true), Focus: "launcher"}).OK || !md.dispVisible || !md.dispFocus {
		t.Fatal("session_display failed")
	}

	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "display_refresh", RefreshHZ: uint64Ptr(75)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("refresh 75: got %+v", resp)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "display_refresh", RefreshHZ: uint64Ptr(50)}).OK || md.refreshHZ != 50 {
		t.Fatal("display_refresh 50 failed")
	}
}

func TestMenuFrameBeginCommitSameUnixConnection(t *testing.T) {
	ctx := context.Background()
	md := &fakeMenuDisplay{}
	eng, err := New(Config{
		FPGA:           newFakeFPGA(),
		SkipBoardCheck: true,
		MenuDisplay:    md,
	})
	if err != nil {
		t.Fatal(err)
	}
	eng.generation = 4

	sock := filepath.Join(t.TempDir(), "menu.sock")
	srvCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- ServeListener(srvCtx, ln, eng) }()

	// Happy path: begin then commit on the same connection.
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	rd := bufio.NewReader(conn)
	if _, err := conn.Write([]byte(`{"protocol":2,"operation":"menu_frame_begin","expected_generation":4}` + "\n")); err != nil {
		t.Fatal(err)
	}
	line, err := rd.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var beginResp Response
	if err := json.Unmarshal(line, &beginResp); err != nil {
		t.Fatal(err)
	}
	if !beginResp.OK || beginResp.MenuFrame == nil || beginResp.MenuFrame.Preparation != 1 || beginResp.MenuFrame.Slot == nil || *beginResp.MenuFrame.Slot != 1 || beginResp.MenuFrame.DisplayedSequence != nil {
		t.Fatalf("beginResp=%+v", beginResp)
	}
	if _, err := conn.Write([]byte(`{"protocol":2,"operation":"menu_frame_commit","generation":4,"slot":1}` + "\n")); err != nil {
		t.Fatal(err)
	}
	line, err = rd.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var commitResp Response
	if err := json.Unmarshal(line, &commitResp); err != nil {
		t.Fatal(err)
	}
	if !commitResp.OK || commitResp.MenuFrame == nil || commitResp.MenuFrame.DisplayedSequence == nil || *commitResp.MenuFrame.DisplayedSequence != 42 {
		t.Fatalf("commitResp=%+v", commitResp)
	}
	_ = conn.Close()

	// Disconnect after begin triggers Abort.
	conn2, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	rd2 := bufio.NewReader(conn2)
	if _, err := conn2.Write([]byte(`{"protocol":2,"operation":"menu_frame_begin","expected_generation":4}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := rd2.ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	_ = conn2.Close()

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	md.mu.Lock()
	committed, aborted := md.committed, md.aborted
	md.mu.Unlock()
	if committed != 1 || aborted != 1 {
		t.Fatalf("committed=%d aborted=%d, want 1 and 1", committed, aborted)
	}
}

func TestMenuFrameBeginDeadlineExpiresAndAborts(t *testing.T) {
	ctx := context.Background()
	md := &fakeMenuDisplay{}
	eng, err := New(Config{
		FPGA:                 newFakeFPGA(),
		SkipBoardCheck:       true,
		MenuDisplay:          md,
		MenuFramePrepTimeout: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	eng.generation = 4

	sock := filepath.Join(t.TempDir(), "menu-timeout.sock")
	srvCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- ServeListener(srvCtx, ln, eng) }()

	// Keep the connection open without sending menu_frame_commit; server deadline must fire Abort.
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rd := bufio.NewReader(conn)
	if _, err := conn.Write([]byte(`{"protocol":2,"operation":"menu_frame_begin","expected_generation":4}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := rd.ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		md.mu.Lock()
		aborted := md.aborted
		md.mu.Unlock()
		if aborted == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	md.mu.Lock()
	aborted := md.aborted
	md.mu.Unlock()
	if aborted != 1 {
		t.Fatalf("aborted=%d after deadline, want 1", aborted)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
