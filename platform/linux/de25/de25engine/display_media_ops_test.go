// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"golang.org/x/sys/unix"
)

type fakeFrameTap struct {
	mu      sync.Mutex
	source  string
	meta    FrameCapture
	payload []byte
	err     *ErrorPayload
}

func (f *fakeFrameTap) CaptureFrame(_ context.Context, source string) (FrameCapture, []byte, *ErrorPayload) {
	f.mu.Lock()
	f.source = source
	f.mu.Unlock()
	if f.err != nil {
		return FrameCapture{}, nil, f.err
	}
	return f.meta, f.payload, nil
}

func TestCaptureFrameAndMemfd(t *testing.T) {
	ctx := context.Background()
	eng, err := New(Config{
		FPGA:           newFakeFPGA(),
		SkipBoardCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "capture_frame", Source: "bogus"}); resp.OK || resp.Error == nil || resp.Error.Code != "invalid_request" {
		t.Fatalf("bogus source = %+v, want invalid_request", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "capture_frame"}); resp.OK || resp.Error == nil || resp.Error.Code != "unsupported_interface" {
		t.Fatalf("nil FrameTap = %+v, want unsupported_interface", resp)
	}

	pixels := bytes.Repeat([]byte{0x11, 0x22, 0x33}, 4)
	tap := &fakeFrameTap{
		meta: FrameCapture{
			Source:        "raw",
			CaptureFormat: "direct",
			Width:         2,
			Height:        2,
			Stride:        6,
			Sequence:      7,
			MonotonicNS:   12345,
		},
		payload: pixels,
	}
	eng.SetFrameTap(tap)

	sock := filepath.Join(t.TempDir(), "de25.sock")
	srvCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	go func() { done <- ServeListener(srvCtx, ln, eng) }()

	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte(`{"protocol":2,"operation":"capture_frame","source":"raw"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, MaxLineBytes)
	oob := make([]byte, unix.CmsgSpace(4))
	n, oobn, _, _, err := conn.ReadMsgUnix(buf, oob)
	if err != nil {
		t.Fatal(err)
	}
	var resp Response
	if err := json.Unmarshal(bytes.TrimSpace(buf[:n]), &resp); err != nil {
		t.Fatal(err)
	}
	tap.mu.Lock()
	gotSource := tap.source
	tap.mu.Unlock()
	if !resp.OK || resp.FrameCapture == nil || resp.FrameCapture.PixelFormat != "rgb24" || resp.FrameCapture.ByteCount != len(pixels) || gotSource != "raw" {
		t.Fatalf("unexpected capture_frame response: %+v (source=%q)", resp.FrameCapture, gotSource)
	}
	scms, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil || len(scms) != 1 {
		t.Fatalf("ParseSocketControlMessage: scms=%d err=%v", len(scms), err)
	}
	fds, err := unix.ParseUnixRights(&scms[0])
	if err != nil || len(fds) != 1 {
		t.Fatalf("ParseUnixRights: fds=%v err=%v", fds, err)
	}
	f := os.NewFile(uintptr(fds[0]), "frame-memfd")
	defer f.Close()
	got, err := io.ReadAll(f)
	if err != nil || !bytes.Equal(got, pixels) {
		t.Fatalf("memfd payload = %x err=%v, want %x", got, err, pixels)
	}
	cancel()
	<-done
}

func TestDisplayEDID(t *testing.T) {
	ctx := context.Background()
	eng, err := New(Config{
		FPGA:           newFakeFPGA(),
		SkipBoardCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "display_edid"}); resp.OK || resp.Error == nil || resp.Error.Code != "unsupported_interface" {
		t.Fatalf("nil ReadEDID = %+v, want unsupported_interface", resp)
	}
	eng.cfg.ReadEDID = func(context.Context) (DisplayEDID, error) {
		return DisplayEDID{}, errors.New("i2c bus down")
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "display_edid"}); resp.OK || resp.Error == nil || resp.Error.Code != "io_failed" {
		t.Fatalf("error ReadEDID = %+v, want io_failed", resp)
	}
	eng.cfg.ReadEDID = func(context.Context) (DisplayEDID, error) {
		return DisplayEDID{Result: "bogus"}, nil
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "display_edid"}); resp.OK || resp.Error == nil || resp.Error.Code != "io_failed" {
		t.Fatalf("invalid result = %+v, want io_failed", resp)
	}
	eng.cfg.ReadEDID = func(context.Context) (DisplayEDID, error) {
		return DisplayEDID{Result: "reading", EDIDHex: "deadbeef"}, nil
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "display_edid"}); !resp.OK || resp.DisplayEDID == nil || resp.DisplayEDID.Result != "reading" || resp.DisplayEDID.EDIDHex != "" {
		t.Fatalf("reading should strip edid_hex: %+v", resp.DisplayEDID)
	}
	eng.cfg.ReadEDID = func(context.Context) (DisplayEDID, error) {
		return DisplayEDID{Result: "complete", EDIDHex: "00ffffffffffff00"}, nil
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "display_edid"}); !resp.OK || resp.DisplayEDID == nil || resp.DisplayEDID.Result != "complete" || resp.DisplayEDID.EDIDHex != "00ffffffffffff00" {
		t.Fatalf("complete EDID mismatch: %+v", resp.DisplayEDID)
	}
}

func TestInsertAndEjectMediaValidationAndUnsupported(t *testing.T) {
	ctx := context.Background()
	pkgID := strings.Repeat("c", 64)
	shell := &fakeShell{}
	eng, err := New(Config{
		FPGA:           newFakeFPGA(),
		SkipBoardCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	eng.mu.Lock()
	eng.state = "running_development"
	eng.execution = "development"
	eng.generation = 3
	eng.shell = shell
	coreID := "mister.nes"
	eng.activeCore = &coreID
	eng.activePackage = &ActivePackage{
		PackageID:  pkgID,
		Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: coreID}},
	}
	eng.mu.Unlock()
	gen := uint64(3)

	// Invalid requests.
	for _, tc := range []Request{
		{Protocol: ProtocolVersion, Operation: "insert_media", ExpectedPackageID: pkgID, ExpectedGeneration: gen, Unit: 9, Path: "/tmp/a.bin", Size: 16},
		{Protocol: ProtocolVersion, Operation: "insert_media", ExpectedPackageID: pkgID, ExpectedGeneration: gen, Unit: 0, Path: "relative.bin", Size: 16},
		{Protocol: ProtocolVersion, Operation: "insert_media", ExpectedPackageID: pkgID, ExpectedGeneration: gen, Unit: 0, Path: "/tmp/a.bin", Size: 0},
		{Protocol: ProtocolVersion, Operation: "insert_media", ExpectedPackageID: pkgID, ExpectedGeneration: gen, Unit: protocol.AtapiCdUnit, Path: "/tmp/a.iso", Size: 512},
		{Protocol: ProtocolVersion, Operation: "eject_media", ExpectedPackageID: pkgID, ExpectedGeneration: gen, Unit: 9},
	} {
		if resp := eng.Handle(ctx, tc); resp.OK || resp.Error == nil || resp.Error.Code != "invalid_request" {
			t.Fatalf("%s invalid = %+v, want invalid_request", tc.Operation, resp)
		}
	}
	// Stale generation.
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "eject_media", ExpectedPackageID: pkgID, ExpectedGeneration: gen + 1, Unit: 0}); resp.OK || resp.Error == nil {
		t.Fatalf("stale eject_media = %+v, want error", resp)
	}
	// Valid binding on MiSTer shell returns unsupported_interface.
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "insert_media", ExpectedPackageID: pkgID, ExpectedGeneration: gen, Unit: 0, Path: "/tmp/a.bin", Size: 16}); resp.OK || resp.Error == nil || resp.Error.Code != "unsupported_interface" {
		t.Fatalf("insert_media on shell = %+v, want unsupported_interface", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "eject_media", ExpectedPackageID: pkgID, ExpectedGeneration: gen, Unit: 0}); resp.OK || resp.Error == nil || resp.Error.Code != "unsupported_interface" {
		t.Fatalf("eject_media on shell = %+v, want unsupported_interface", resp)
	}
}
