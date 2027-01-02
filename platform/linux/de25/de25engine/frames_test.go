// SPDX-License-Identifier: GPL-3.0-or-later
package de25engine

import (
	"bufio"
	"context"
	"encoding/json"
	"image"
	"net"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type testPlane struct{ pixels []byte }

func (d *testPlane) Submit(_ context.Context, p []byte) error { d.pixels = p; return nil }
func (*testPlane) Picture() image.Rectangle                   { return image.Rect(370, 0, 910, 720) }
func (*testPlane) Close() error                               { return nil }

func TestArcadeOverlaySession(t *testing.T) {
	plane := &testPlane{}
	e := &Engine{generation: 7, displayEpoch: 7, state: "running_development", activePackage: &ActivePackage{PackageID: "game"}, arcadeDisplay: plane}
	defer e.closeDisplayLocked()
	visible := true
	req := Request{ExpectedPackageID: "game", ExpectedGeneration: 7, Visible: &visible, Focus: "launcher"}
	if r := e.sessionDisplay(req); !r.OK || !r.MenuDisplay.Available {
		t.Fatal("open popup")
	}
	path := filepath.Join(t.TempDir(), "runtime.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	connect := func(op string) *net.UnixConn {
		c, err := net.DialUnix("unix", nil, ln.Addr().(*net.UnixAddr))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(3 * time.Second))
		server, err := ln.AcceptUnix()
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			defer server.Close()
			e.handleFrame(server, bufio.NewReader(server), Request{Protocol: 2, Operation: op, ExpectedGeneration: 7})
		}()
		return c
	}
	c := connect("menu_frame_grant")
	data := make([]byte, MaxLineBytes)
	rights := make([]byte, unix.CmsgSpace(4))
	n, nr, _, _, err := c.ReadMsgUnix(data, rights)
	if err != nil {
		t.Fatal(err)
	}
	var resp Response
	if json.Unmarshal(data[:n], &resp) != nil || !resp.OK || resp.MenuFrame == nil || resp.MenuFrame.Slots != 2 {
		t.Fatal("missing frame grant")
	}
	msgs, err := unix.ParseSocketControlMessage(rights[:nr])
	if err != nil || len(msgs) != 1 {
		t.Fatal("missing staging descriptor")
	}
	fds, err := unix.ParseUnixRights(&msgs[0])
	if err != nil || len(fds) != 1 {
		t.Fatal("invalid staging descriptor")
	}
	defer unix.Close(fds[0])
	c = connect("menu_frame_begin")
	dec := json.NewDecoder(c)
	if err = dec.Decode(&resp); err != nil || resp.MenuFrame.Slot == nil {
		t.Fatal("begin", err)
	}
	slot := *resp.MenuFrame.Slot
	if _, err = unix.Pwrite(fds[0], []byte{9, 8, 7, 255}, int64(slot*slotBytes)); err != nil {
		t.Fatal(err)
	}
	if err = json.NewEncoder(c).Encode(map[string]any{"protocol": 2, "operation": "menu_frame_commit", "generation": 7, "slot": slot}); err != nil {
		t.Fatal(err)
	}
	resp = Response{}
	if err = dec.Decode(&resp); err != nil || !resp.OK || resp.MenuFrame == nil || resp.MenuFrame.DisplayedSequence == nil || *resp.MenuFrame.DisplayedSequence != 1 {
		t.Fatal("commit", err, resp.Error)
	}
	visible = false
	req.Focus = "machine"
	e.mu.Lock()
	if len(plane.pixels) != frameBytes || plane.pixels[0] != 9 {
		t.Fatal("missing HDMI overlay")
	}
	e.mu.Unlock()
	req.ExpectedGeneration = 6
	if e.sessionDisplay(req).OK {
		t.Fatal("stale close succeeded")
	}
	req.ExpectedGeneration = 7
	if r := e.sessionDisplay(req); !r.OK || r.MenuDisplay.Available || r.MenuDisplay.Focus != "machine" || plane.pixels != nil {
		t.Fatal("popup still visible")
	}
}

type capturedPlane struct{ testPlane }

func (*capturedPlane) CaptureDisplay(context.Context) ([]byte, uint32, error) {
	return make([]byte, 1280*720*3), 42, nil
}
func TestCaptureDisplaySealedSnapshot(t *testing.T) {
	e := &Engine{generation: 7, displayEpoch: 7, state: "running_development", activePackage: &ActivePackage{PackageID: "game"}, arcadeDisplay: &capturedPlane{}}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(t.TempDir(), "cap.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := net.DialUnix("unix", nil, ln.Addr().(*net.UnixAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	server, err := ln.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	go func() { defer server.Close(); handleConn(t.Context(), server, e) }()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if err = json.NewEncoder(c).Encode(Request{Protocol: 2, Operation: "capture_frame", Source: "display"}); err != nil {
		t.Fatal(err)
	}
	data, rights := make([]byte, MaxLineBytes), make([]byte, unix.CmsgSpace(4))
	n, nr, _, _, err := c.ReadMsgUnix(data, rights)
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Frame struct {
			Sequence  uint32
			ByteCount int `json:"byte_count"`
		} `json:"frame_capture"`
	}
	if err = json.Unmarshal(data[:n], &response); err != nil || response.Frame.Sequence != 42 || response.Frame.ByteCount != 1280*720*3 {
		t.Fatalf("frame metadata: %s", data[:n])
	}
	msgs, err := unix.ParseSocketControlMessage(rights[:nr])
	if err != nil || len(msgs) != 1 {
		t.Fatal("missing snapshot")
	}
	fds, err := unix.ParseUnixRights(&msgs[0])
	if err != nil || len(fds) != 1 {
		t.Fatal("invalid snapshot")
	}
	defer unix.Close(fds[0])
	if _, err = unix.Pwrite(fds[0], []byte{1}, 0); err != unix.EPERM {
		t.Fatalf("snapshot mutable: %v", err)
	}
}

func TestLauncherNeutralizesPendingKeysAndAxes(t *testing.T) {
	visible := true
	e := &Engine{generation: 7, state: "running_development", shell: &fakeShell{}, activePackage: &ActivePackage{PackageID: "game"}, arcadeDisplay: &testPlane{}}
	rows := [9]uint16{1 << 4}
	e.keyboard.SetDesired(rows)
	e.lastAnalog[2][1] = 100
	r := e.sessionDisplay(Request{ExpectedPackageID: "game", ExpectedGeneration: 7, Visible: &visible, Focus: "launcher"})
	if !r.OK || e.keyboard.Pending() || e.lastAnalog[2][1] != 0 {
		t.Fatal("input still active after focus handoff")
	}
	if !e.SetKeyboardHID(context.Background(), Request{Rows: rows}).OK || e.keyboard.Pending() {
		t.Fatal("key reached game while launcher held focus")
	}
}
