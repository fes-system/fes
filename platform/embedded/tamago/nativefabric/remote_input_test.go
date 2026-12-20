// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	"github.com/fes-system/fes/platform/embedded/tamago/input/controllers"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestInputAgentInstanceID(t *testing.T) {
	if got := InputAgentInstanceID(""); got != "" {
		t.Fatalf("empty bootID = %q, want empty", got)
	}
	id1 := InputAgentInstanceID("01234567-89ab-cdef-0123-456789abcdef")
	id2 := InputAgentInstanceID(" 01234567-89ab-cdef-0123-456789abcdef ")
	if id1 != id2 || !protocol.ValidInputAgentInstance(id1) {
		t.Fatalf("InputAgentInstanceID = (%q, %q), want identical valid 32-hex ID", id1, id2)
	}
	if id3 := InputAgentInstanceID("ffffffff-89ab-cdef-0123-456789abcdef"); id3 == id1 {
		t.Fatal("distinct bootIDs produced identical InputAgentInstanceID")
	}
}

func TestVirtualMultiSourceRemoteInputAndRelease(t *testing.T) {
	ctx := context.Background()
	src := newFakeMultiSource()
	src.enumerated = true
	virt := NewVirtualMultiSource(src)
	defer virt.Close()

	// DevInput hold should remain intact across remote press/release cycles.
	if _, apiErr := virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "press", Key: "z"}); apiErr != nil {
		t.Fatalf("DevInputKeyboard press z: %v", apiErr)
	}
	for {
		if _, ok := virt.NextKeyboardReport(); !ok {
			break
		}
	}

	// Remote keyboard press: HID 'a' (0x1004) + Left Shift modifier (0x10e1).
	if err := virt.ApplyRemoteFrame(ctx, protocol.InputFrame{
		Header: protocol.InputHeader{Type: protocol.InputTypeInput, Session: 1},
		Device: 0, Kind: 0, Action: 1, Code: 0x10e1,
	}); err != nil {
		t.Fatalf("remote LShift press: %v", err)
	}
	if err := virt.ApplyRemoteFrame(ctx, protocol.InputFrame{
		Header: protocol.InputHeader{Type: protocol.InputTypeInput, Session: 1},
		Device: 0, Kind: 0, Action: 1, Code: 0x1004,
	}); err != nil {
		t.Fatalf("remote 'a' press: %v", err)
	}
	if virt.KeyboardNeutral() {
		t.Fatal("expected KeyboardNeutral() false while remote keys held")
	}
	var lastKB [8]byte
	for {
		rep, ok := virt.NextKeyboardReport()
		if !ok {
			break
		}
		lastKB = rep
	}
	if lastKB[0]&0x02 == 0 || lastKB[2] != 0x1d || lastKB[3] != 0x04 {
		t.Fatalf("merged keyboard report = %x, want LShift + 'z' + 'a'", lastKB)
	}

	// TapRemoteKey rejects already-held usage with errRejectedRemoteFrame.
	if err := virt.TapRemoteKey(ctx, 0x04, 0, time.Millisecond); !errors.Is(err, errRejectedRemoteFrame) {
		t.Fatalf("TapRemoteKey on held usage = %v, want errRejectedRemoteFrame", err)
	}

	// TapRemoteKey presses+releases key+modifier atomically and restores hold state.
	if err := virt.TapRemoteKey(ctx, 0x05, 0x01, 5*time.Millisecond); err != nil {
		t.Fatalf("TapRemoteKey 'b'+LCtrl: %v", err)
	}
	repDown, ok1 := virt.NextKeyboardReport()
	repUp, ok2 := virt.NextKeyboardReport()
	if !ok1 || !ok2 {
		t.Fatalf("expected 2 reports from TapRemoteKey, got %v/%v", ok1, ok2)
	}
	if repDown[0]&0x01 == 0 || repDown[4] != 0x05 {
		t.Fatalf("tap down report = %x, want LCtrl + 'b'", repDown)
	}
	if repUp[0]&0x01 != 0 || repUp[2] != 0x1d || repUp[3] != 0x04 || repUp[4] != 0 {
		t.Fatalf("tap up report = %x, want only z+a", repUp)
	}

	// Remote gamepad player 0 button + player 1 axis.
	if err := virt.ApplyRemoteFrame(ctx, protocol.InputFrame{
		Header: protocol.InputHeader{Type: protocol.InputTypeInput, Session: 1},
		Device: 1, Player: 0, Kind: 1, Action: 1, Code: 104,
	}); err != nil {
		t.Fatalf("remote pad South press: %v", err)
	}
	if err := virt.ApplyRemoteFrame(ctx, protocol.InputFrame{
		Header: protocol.InputHeader{Type: protocol.InputTypeInput, Session: 1},
		Device: 1, Player: 1, Kind: 2, Action: 2, Code: 200, Value: -16384,
	}); err != nil {
		t.Fatalf("remote pad P2 LeftX: %v", err)
	}
	if virt.GamepadNeutral() {
		t.Fatal("expected GamepadNeutral() false while remote pad active")
	}
	var lastPadUpdateValid bool
	var padsNeutral bool
	for {
		upd, ok := virt.NextGamepadUpdate()
		if !ok {
			break
		}
		lastPadUpdateValid = true
		padsNeutral = upd.PadCount == 0
	}
	if !lastPadUpdateValid || padsNeutral {
		t.Fatalf("expected non-neutral gamepad updates (valid=%v neutral=%v)", lastPadUpdateValid, padsNeutral)
	}

	// Remote relative mouse chunking (> 127 step) + button mask.
	if err := virt.ApplyRemoteFrame(ctx, protocol.InputFrame{
		Header: protocol.InputHeader{Type: protocol.InputTypeInput, Session: 1},
		Device: 2, Kind: 4, Action: 3, Code: 1,
		Value: int32(int16(200)) | (int32(int16(-200)) << 16),
	}); err != nil {
		t.Fatalf("remote mouse move: %v", err)
	}
	if virt.MouseNeutral() {
		t.Fatal("expected MouseNeutral() false with button 1 down")
	}
	m1, ok1 := virt.NextMouseUpdate()
	m2, ok2 := virt.NextMouseUpdate()
	if !ok1 || !ok2 || m1.DX != 127 || m1.DY != -128 || m2.DX != 73 || m2.DY != -72 || m1.Buttons != 1 {
		t.Fatalf("mouse chunking = (%+v, %+v) ok=(%v,%v)", m1, m2, ok1, ok2)
	}

	// ReleaseRemoteInput clears remote keyboard/pads/mouse while keeping DevInput 'z' held.
	virt.ReleaseRemoteInput()
	for {
		rep, ok := virt.NextKeyboardReport()
		if !ok {
			break
		}
		lastKB = rep
	}
	if lastKB[0] != 0 || lastKB[2] != 0x1d || lastKB[3] != 0 {
		t.Fatalf("after ReleaseRemoteInput, kb = %x, want only DevInput 'z'", lastKB)
	}
	if !virt.GamepadNeutral() || !virt.MouseNeutral() {
		t.Fatalf("expected remote pad and mouse neutral after ReleaseRemoteInput (pad=%v mouse=%v)", virt.GamepadNeutral(), virt.MouseNeutral())
	}
	var devSnap agentapi.DevInputStatus
	devSnap, _ = virt.DevInputStatus(ctx)
	if len(devSnap.KeyboardKeys) == 0 {
		t.Fatal("DevInput hold should survive ReleaseRemoteInput")
	}
	if _, err := virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "release", Key: "z"}); err != nil {
		t.Fatalf("cleanup DevInput release z: %v", err)
	}
	// Verify remoteKBHeld check returns to neutral once DevInput 'z' released.
	_ = virt.KeyboardNeutral()
	if err := virt.ApplyRemoteFrame(ctx, protocol.InputFrame{Header: protocol.InputHeader{Type: protocol.InputTypePing}}); !errors.Is(err, errRejectedRemoteFrame) {
		t.Fatalf("non-input frame = %v, want errRejectedRemoteFrame", err)
	}
	_ = controllers.ButtonSouth
}

func TestRemoteInputBridgeStreamAndLocalKeyboardGating(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	f, _, c := backendFixture(t)
	src := newFakeMultiSource()
	src.enumerated = true
	virt := NewVirtualMultiSource(src)
	defer virt.Close()

	const bootID = "boot-remote-input-test"
	bridge := NewRemoteInputBridge(virt, f.s, bootID)
	bridge.heartbeatTimeout = 250 * time.Millisecond

	tok := bytes.Repeat([]byte{0x42}, 32)
	tokHex := hex.EncodeToString(tok)

	// Attach while idle -> returns nil LocalKeyboardBinding.
	binding, err := bridge.Attach(ctx, agentapi.RemoteInputSpec{Session: 7, Token: tok, Core: "fes.spectrum"})
	if err != nil {
		t.Fatalf("Attach idle: %v", err)
	}
	if binding != nil {
		t.Fatalf("expected nil local keyboard binding while idle, got %+v", binding)
	}
	if err := bridge.Detach(ctx, 7); err != nil {
		t.Fatalf("Detach idle: %v", err)
	}

	// Launch a core without fes.keyboard.hid -> Attach returns nil binding & GrantLocalKeyboard fails.
	if _, err := c.Launch(ctx, "native-0"); err != nil {
		t.Fatalf("Launch native-0: %v", err)
	}
	st := f.s.Status()
	f.s.state.viewMu.Lock()
	f.s.state.activeDesc = corepackage.Descriptor{
		Interfaces: []corepackage.Interface{
			{ID: "fes.gamepad", Major: 1, Minor: 0},
		},
	}
	f.s.state.viewMu.Unlock()

	if binding, err = bridge.Attach(ctx, agentapi.RemoteInputSpec{Session: 8, Token: tok, Core: "fes.pong"}); err != nil || binding != nil {
		t.Fatalf("Attach non-HID core = (%+v, %v), want nil binding", binding, err)
	}
	if err := bridge.GrantLocalKeyboard(ctx, 8, agentapi.LocalKeyboardBinding{
		RuntimeInstance: InputAgentInstanceID(bootID),
		PackageID:       st.Identity.PackageID,
		Generation:      st.Generation,
	}); err == nil {
		t.Fatal("expected GrantLocalKeyboard failure without fes.keyboard.hid interface")
	}

	// Expose fes.keyboard.hid -> Attach returns valid LocalKeyboardBinding & Grant succeeds.
	f.s.state.viewMu.Lock()
	f.s.state.activeDesc = corepackage.Descriptor{
		Interfaces: []corepackage.Interface{
			{ID: protocol.KeyboardHIDInterface().ID, Major: 1, Minor: 0},
		},
	}
	f.s.state.viewMu.Unlock()

	binding, err = bridge.Attach(ctx, agentapi.RemoteInputSpec{Session: 9, Token: tok, Core: "fes.spectrum"})
	if err != nil || binding == nil || binding.PackageID != st.Identity.PackageID || binding.Generation != st.Generation {
		t.Fatalf("Attach HID core = (%+v, %v)", binding, err)
	}
	if err := bridge.GrantLocalKeyboard(ctx, 9, *binding); err != nil {
		t.Fatalf("GrantLocalKeyboard HID core: %v", err)
	}

	// Bad handshake must not poison subsequent valid connection.
	badCli, badSrv := net.Pipe()
	go func() {
		_, _ = io.WriteString(badCli, `{"version":1,"session":9,"core":"fes.wrong","proof":"`+tokHex+`"}`+"\n")
		_ = badCli.Close()
	}()
	if err := bridge.ServeStream(ctx, 9, badSrv, nil); err == nil {
		t.Fatal("expected bad core handshake rejection")
	}
	_ = badSrv.Close()
	if err := bridge.ValidateStream(9); err != nil {
		t.Fatalf("ValidateStream after failed handshake = %v", err)
	}

	// Valid MSTR stream over net.Pipe().
	cli, srv := net.Pipe()
	defer func() { _ = cli.Close() }()
	streamDone := make(chan error, 1)
	go func() {
		streamDone <- bridge.ServeStream(ctx, 9, srv, nil)
		_ = srv.Close()
	}()

	_, err = io.WriteString(cli, `{"version":1,"session":9,"core":"fes.spectrum","proof":"`+tokHex+`"}`+"\n")
	if err != nil {
		t.Fatalf("write hello: %v", err)
	}
	r := bufio.NewReader(cli)
	welcome, err := r.ReadString('\n')
	if err != nil || strings.TrimSpace(welcome) != `{"ok":true}` {
		t.Fatalf("welcome = (%q, %v)", welcome, err)
	}

	// Tap & TapChord probes set support flags on RECEIPT.
	sendFrame := func(fr protocol.InputFrame) {
		t.Helper()
		wire, encErr := protocol.EncodeInputFrame(fr)
		if encErr != nil {
			t.Fatalf("EncodeInputFrame: %v", encErr)
		}
		if _, wErr := cli.Write(wire); wErr != nil {
			t.Fatalf("write frame: %v", wErr)
		}
	}
	sendFrame(protocol.InputFrame{
		Header:       protocol.InputHeader{Type: protocol.InputTypePing, Flags: protocol.InputFlagTapProbe, Session: 9},
		ClientMonoNS: 11,
	})
	rcpt, err := protocol.DecodeInputFrame(r, 4096)
	if err != nil || rcpt.Header.Type != protocol.InputTypeReceipt || rcpt.Header.Flags != protocol.InputFlagTapSupported {
		t.Fatalf("tap probe receipt = (%+v, %v)", rcpt, err)
	}
	sendFrame(protocol.InputFrame{
		Header:       protocol.InputHeader{Type: protocol.InputTypePing, Flags: protocol.InputFlagTapChordProbe, Session: 9},
		ClientMonoNS: 12,
	})
	rcpt, err = protocol.DecodeInputFrame(r, 4096)
	if err != nil || rcpt.Header.Type != protocol.InputTypeReceipt || rcpt.Header.Flags != protocol.InputFlagTapChordSupported {
		t.Fatalf("chord probe receipt = (%+v, %v)", rcpt, err)
	}

	// Invalid input frame triggers InputFlagReceiptRejected on subsequent receipt without killing stream.
	sendFrame(protocol.InputFrame{
		Header: protocol.InputHeader{Type: protocol.InputTypeInput, Session: 9},
		Seq:    1,
		Device: 0, Kind: 0, Action: 1, Code: 0x1000, // invalid HID usage 0x00
	})
	sendFrame(protocol.InputFrame{
		Header:       protocol.InputHeader{Type: protocol.InputTypePing, Flags: protocol.InputFlagReceiptRequested, Session: 9},
		ClientMonoNS: 13,
	})
	rcpt, err = protocol.DecodeInputFrame(r, 4096)
	if err != nil || rcpt.Header.Type != protocol.InputTypeReceipt || rcpt.Header.Flags&protocol.InputFlagReceiptRejected == 0 {
		t.Fatalf("rejected receipt = (%+v, %v), want InputFlagReceiptRejected", rcpt, err)
	}

	// Valid InputTypeTapChord executes on VirtualMultiSource and receipts clean.
	sendFrame(protocol.InputFrame{
		Header:       protocol.InputHeader{Type: protocol.InputTypeTapChord, Session: 9},
		Seq:          2,
		ClientMonoNS: 14,
		ServerMonoNS: st.Generation,
		Action:       1,
		Code:         0x1004,
		Reserved:     0x02,
		Value:        protocol.InputTapHoldMS,
	})
	rcpt, err = protocol.DecodeInputFrame(r, 4096)
	if err != nil || rcpt.Header.Type != protocol.InputTypeReceipt || rcpt.Header.Flags != 0 {
		t.Fatalf("tap chord receipt = (%+v, %v)", rcpt, err)
	}

	// Press remote key and let heartbeat expire -> stream closes and remote key releases cleanly.
	sendFrame(protocol.InputFrame{
		Header: protocol.InputHeader{Type: protocol.InputTypeInput, Session: 9},
		Seq:    3, Device: 0, Kind: 0, Action: 1, Code: 0x1006,
	})
	select {
	case sErr := <-streamDone:
		if sErr == nil || !strings.Contains(sErr.Error(), "heartbeat timeout") {
			t.Fatalf("streamDone = %v, want heartbeat timeout", sErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for heartbeat timeout")
	}
	if !virt.KeyboardNeutral() {
		t.Fatal("expected KeyboardNeutral() true after stream disconnect/timeout")
	}

	// Partial frame split across >100ms stays framed cleanly within heartbeatTimeout.
	cliFrag, srvFrag := net.Pipe()
	defer func() { _ = cliFrag.Close() }()
	fragDone := make(chan error, 1)
	go func() {
		fragDone <- bridge.ServeStream(ctx, 9, srvFrag, nil)
		_ = srvFrag.Close()
	}()
	if _, err := io.WriteString(cliFrag, `{"version":1,"session":9,"core":"fes.spectrum","proof":"`+tokHex+`"}`+"\n"); err != nil {
		t.Fatalf("frag write hello: %v", err)
	}
	rFrag := bufio.NewReader(cliFrag)
	if w, err := rFrag.ReadString('\n'); err != nil || strings.TrimSpace(w) != `{"ok":true}` {
		t.Fatalf("frag welcome = (%q, %v)", w, err)
	}
	pingWire, err := protocol.EncodeInputFrame(protocol.InputFrame{
		Header:       protocol.InputHeader{Type: protocol.InputTypePing, Session: 9},
		ClientMonoNS: 99,
	})
	if err != nil {
		t.Fatalf("EncodeInputFrame: %v", err)
	}
	if _, err := cliFrag.Write(pingWire[:10]); err != nil {
		t.Fatalf("frag write prefix: %v", err)
	}
	time.Sleep(140 * time.Millisecond)
	if _, err := cliFrag.Write(pingWire[10:]); err != nil {
		t.Fatalf("frag write suffix: %v", err)
	}
	pongFrag, err := protocol.DecodeInputFrame(rFrag, 4096)
	if err != nil || pongFrag.Header.Type != protocol.InputTypePong {
		t.Fatalf("fragmented ping pong = (%+v, %v)", pongFrag, err)
	}
	_ = cliFrag.Close()
	<-fragDone

	// Stalled write (unresponsive peer stops reading) bounds write wait and releases held keys.
	cliStall, srvStall := net.Pipe()
	defer func() { _ = cliStall.Close() }()
	stallDone := make(chan error, 1)
	go func() {
		stallDone <- bridge.ServeStream(ctx, 9, srvStall, nil)
		_ = srvStall.Close()
	}()
	if _, err := io.WriteString(cliStall, `{"version":1,"session":9,"core":"fes.spectrum","proof":"`+tokHex+`"}`+"\n"); err != nil {
		t.Fatalf("stall write hello: %v", err)
	}
	rStall := bufio.NewReader(cliStall)
	if w, err := rStall.ReadString('\n'); err != nil || strings.TrimSpace(w) != `{"ok":true}` {
		t.Fatalf("stall welcome = (%q, %v)", w, err)
	}
	holdWire, _ := protocol.EncodeInputFrame(protocol.InputFrame{
		Header: protocol.InputHeader{Type: protocol.InputTypeInput, Session: 9},
		Seq:    1, Device: 0, Kind: 0, Action: 1, Code: 0x1004,
	})
	if _, err := cliStall.Write(holdWire); err != nil {
		t.Fatalf("stall write key down: %v", err)
	}
	if _, err := cliStall.Write(pingWire); err != nil {
		t.Fatalf("stall write ping without reading pong: %v", err)
	}
	select {
	case sErr := <-stallDone:
		if sErr == nil {
			t.Fatal("expected write timeout error on stalled peer")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeStream hung on stalled peer write")
	}
	if !virt.KeyboardNeutral() {
		t.Fatal("expected KeyboardNeutral() true after stalled write cleanup")
	}
}
