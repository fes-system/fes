//go:build linux

package misterruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
	"golang.org/x/sys/unix"
)

func makeCaptureMemfd(t *testing.T, payload []byte, seal bool) int {
	t.Helper()
	fd, err := unix.MemfdCreate("fes-capture-test", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		t.Fatalf("memfd_create: %v", err)
	}
	if _, err := unix.Pwrite(fd, payload, 0); err != nil {
		_ = unix.Close(fd)
		t.Fatalf("memfd pwrite: %v", err)
	}
	if seal {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_ADD_SEALS, requiredCaptureFrameSeals); err != nil {
			_ = unix.Close(fd)
			t.Fatalf("memfd seal: %v", err)
		}
	}
	return fd
}

func startCaptureFrameServer(t *testing.T, reply map[string]any, fd int, sendFD bool) string {
	t.Helper()
	sockPath := filepath.Join(t.TempDir(), "runtime.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var reqBuf [512]byte
		_, _ = conn.Read(reqBuf[:])
		line, err := json.Marshal(reply)
		if err != nil {
			return
		}
		line = append(line, '\n')
		u := conn.(*net.UnixConn)
		var oob []byte
		if sendFD {
			oob = unix.UnixRights(fd)
		}
		_, _, _ = u.WriteMsgUnix(line, oob, nil)
	}()
	return sockPath
}

func TestCaptureFrameMemfdScmRights(t *testing.T) {
	var base map[string]any
	if err := json.Unmarshal([]byte(de25Pc386Status(t, "fes.pc386")), &base); err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte{0x12, 0x34, 0x56}, 6)
	reply := make(map[string]any, len(base)+1)
	for k, v := range base {
		reply[k] = v
	}
	reply["frame_capture"] = map[string]any{
		"source":         "raw",
		"capture_format": "fvc1",
		"pixel_format":   "rgb24",
		"width":          3,
		"height":         2,
		"stride":         9,
		"byte_count":     len(payload),
		"sequence":       99,
		"monotonic_ns":   123456789,
	}

	// Happy path.
	fd := makeCaptureMemfd(t, payload, true)
	defer unix.Close(fd)
	sock := startCaptureFrameServer(t, reply, fd, true)
	rt := NewRuntime(NewClient(sock), "", 0, 0)
	frame, apiErr := rt.CaptureFrame(context.Background(), protocol.DisplayFrameSourceRaw)
	if apiErr != nil {
		t.Fatalf("CaptureFrame failed: %+v", apiErr)
	}
	if !bytes.Equal(frame.Data, payload) {
		t.Fatalf("payload mismatch: got %x want %x", frame.Data, payload)
	}
	if frame.Meta.Source != "raw" || frame.Meta.CaptureFormat != "fvc1" ||
		frame.Meta.Width != 3 || frame.Meta.Height != 2 || frame.Meta.Sequence != 99 ||
		frame.Meta.MonotonicNS != 123456789 || frame.Meta.CoreID != "fes.pc386" {
		t.Fatalf("unexpected metadata: %+v", frame.Meta)
	}

	// Backward-compatible omission of monotonic_ns stays accepted as 0.
	legacyReply := make(map[string]any, len(reply))
	for k, v := range reply {
		legacyReply[k] = v
	}
	legacyReply["frame_capture"] = map[string]any{
		"source":         "raw",
		"capture_format": "fvc1",
		"pixel_format":   "rgb24",
		"width":          3,
		"height":         2,
		"stride":         9,
		"byte_count":     len(payload),
		"sequence":       99,
	}
	legacyFD := makeCaptureMemfd(t, payload, true)
	defer unix.Close(legacyFD)
	legacySock := startCaptureFrameServer(t, legacyReply, legacyFD, true)
	legacyFrame, apiErr := NewRuntime(NewClient(legacySock), "", 0, 0).CaptureFrame(context.Background(), protocol.DisplayFrameSourceRaw)
	if apiErr != nil {
		t.Fatalf("legacy CaptureFrame without monotonic_ns failed: %+v", apiErr)
	}
	if legacyFrame.Meta.MonotonicNS != 0 {
		t.Fatalf("expected 0 MonotonicNS when omitted, got %d", legacyFrame.Meta.MonotonicNS)
	}

	// Unsealed FD rejected.
	unsealedFD := makeCaptureMemfd(t, payload, false)
	defer unix.Close(unsealedFD)
	unsealedSock := startCaptureFrameServer(t, reply, unsealedFD, true)
	if _, err := NewClient(unsealedSock).CaptureFrame(context.Background(), "raw"); !errors.Is(err, errInvalidRuntimeResponse) {
		t.Fatalf("expected invalid response for unsealed fd, got %v", err)
	}

	// Size mismatch rejected.
	shortFD := makeCaptureMemfd(t, payload[:len(payload)-3], true)
	defer unix.Close(shortFD)
	shortSock := startCaptureFrameServer(t, reply, shortFD, true)
	if _, err := NewClient(shortSock).CaptureFrame(context.Background(), "raw"); !errors.Is(err, errInvalidRuntimeResponse) {
		t.Fatalf("expected invalid response for size mismatch, got %v", err)
	}

	// Runtime error propagated cleanly without FD.
	errReply := make(map[string]any, len(base)+1)
	for k, v := range base {
		errReply[k] = v
	}
	errReply["ok"] = false
	errReply["error"] = map[string]any{
		"code":    "unsupported_target",
		"message": "raw frame capture requires an active CPU-HDMI core",
		"phase":   "capture",
	}
	errSock := startCaptureFrameServer(t, errReply, -1, false)
	_, apiErr = NewRuntime(NewClient(errSock), "", 0, 0).CaptureFrame(context.Background(), "raw")
	if apiErr == nil || apiErr.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("expected unsupported_operation api error, got %+v", apiErr)
	}
}
