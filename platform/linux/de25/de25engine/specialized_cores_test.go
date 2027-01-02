// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

const testM12Instance = "fedcba9876543210fedcba9876543210"

func testM12Hex64(ch string) string {
	return strings.Repeat(ch, 64)
}

func m12Int64Ptr(v int64) *int64 { return &v }

type fakeSpecializedCores struct {
	dcPath, dcID string
	dcFiles      DreamcastLaunchFiles
	ndsPath      string
	ndsID        string
	ndsFiles     NDSLaunchFiles
	m3Path       string
	m3ID         string
	m3Files      Model3LaunchFiles
	fbInst       string
	fbPkg        string
	fbGen        uint64
	fbPPM        []byte
	stopped      bool
	err          *ErrorPayload
}

func (f *fakeSpecializedCores) LoadDreamcastCore(_ context.Context, packagePath, packageID string, files DreamcastLaunchFiles) *ErrorPayload {
	f.dcPath, f.dcID, f.dcFiles = packagePath, packageID, files
	return f.err
}

func (f *fakeSpecializedCores) LoadNDSCore(_ context.Context, packagePath, packageID string, files NDSLaunchFiles) *ErrorPayload {
	f.ndsPath, f.ndsID, f.ndsFiles = packagePath, packageID, files
	return f.err
}

func (f *fakeSpecializedCores) LoadModel3Core(_ context.Context, packagePath, packageID string, files Model3LaunchFiles) *ErrorPayload {
	f.m3Path, f.m3ID, f.m3Files = packagePath, packageID, files
	return f.err
}

func (f *fakeSpecializedCores) CaptureDreamcastFrame(_ context.Context, instanceID, packageID string, generation uint64) ([]byte, *ErrorPayload) {
	f.fbInst, f.fbPkg, f.fbGen = instanceID, packageID, generation
	if f.err != nil {
		return nil, f.err
	}
	return f.fbPPM, nil
}

func (f *fakeSpecializedCores) StopDreamcast(_ context.Context) *ErrorPayload {
	f.stopped = true
	return f.err
}

func TestSpecializedCoresUnsupportedWithoutBackend(t *testing.T) {
	ctx := context.Background()
	eng, err := New(Config{
		FPGA:              newFakeFPGA(),
		SkipBoardCheck:    true,
		RuntimeInstanceID: testM12Instance,
	})
	if err != nil {
		t.Fatal(err)
	}
	pkgID := testM12Hex64("d")
	eng.generation = 2
	eng.activePackage = &ActivePackage{PackageID: pkgID}

	for _, req := range []Request{
		{Protocol: ProtocolVersion, Operation: "load_dreamcast_core", PackagePath: "/opt/dc", PackageID: pkgID, ImagePath: "/tmp/dc.img"},
		{Protocol: ProtocolVersion, Operation: "load_nds_core", PackagePath: "/opt/nds", PackageID: pkgID, ImagePath: "/tmp/nds.img", SaveBytes: m12Int64Ptr(65536)},
		{Protocol: ProtocolVersion, Operation: "load_model3_core", PackagePath: "/opt/m3", PackageID: pkgID, ImagePath: "/tmp/m3.img"},
		{Protocol: ProtocolVersion, Operation: "dreamcast_framebuffer", RuntimeInstance: testM12Instance, PackageID: pkgID, ExpectedGeneration: 2},
		{Protocol: ProtocolVersion, Operation: "stop_dreamcast"},
	} {
		resp := eng.Handle(ctx, req)
		if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported_interface" {
			t.Fatalf("%s: got %+v, want unsupported_interface", req.Operation, resp)
		}
	}
}

func TestLoadDreamcastNDSAndModel3Validation(t *testing.T) {
	ctx := context.Background()
	sc := &fakeSpecializedCores{}
	eng, err := New(Config{
		FPGA:              newFakeFPGA(),
		SkipBoardCheck:    true,
		RuntimeInstanceID: testM12Instance,
		SpecializedCores:  sc,
	})
	if err != nil {
		t.Fatal(err)
	}
	pkgID := testM12Hex64("a")

	// Dreamcast staged + local validation.
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_dreamcast_core", PackagePath: "/opt/dc", PackageID: pkgID, ImagePath: "/tmp/dc.img", BIOSPath: "/tmp/bios"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("mixed staged+local dc: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_dreamcast_core", PackagePath: "/opt/dc", PackageID: pkgID, BIOSPath: "/tmp/bios", GDIPath: "rel.gdi"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("relative gdi: got %+v", resp)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_dreamcast_core", PackagePath: "/opt/dc", PackageID: pkgID, BIOSPath: "/tmp/bios", GDIPath: "--no-disc", FlashPath: "/tmp/flash.bin"}).OK || sc.dcFiles.GDIPath != "--no-disc" || sc.dcFiles.FlashPath != "/tmp/flash.bin" {
		t.Fatalf("local --no-disc dc failed: %+v", sc.dcFiles)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_dreamcast_core", PackagePath: "/opt/dc", PackageID: pkgID, ImagePath: "/tmp/dc.img"}).OK || sc.dcFiles.ImagePath != "/tmp/dc.img" {
		t.Fatalf("staged dc failed: %+v", sc.dcFiles)
	}

	// NDS validation.
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_nds_core", PackagePath: "/opt/nds", PackageID: pkgID, ImagePath: "/tmp/a.nds", SaveBytes: m12Int64Ptr(1024)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad nds save_bytes: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_nds_core", PackagePath: "/opt/nds", PackageID: pkgID, ImagePath: "/tmp/a.nds", SaveBytes: m12Int64Ptr(65536), BIOS7Path: "/tmp/b7"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("unpaired bios7/bios9: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_nds_core", PackagePath: "/opt/nds", PackageID: pkgID, ImagePath: "/tmp/a.nds", SaveBytes: m12Int64Ptr(65536), DataRoot: "/var/nds"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("data_root without game_id: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_nds_core", PackagePath: "/opt/nds", PackageID: pkgID, ImagePath: "/tmp/a.nds", SaveBytes: m12Int64Ptr(65536), GameID: "mkds"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("game_id without data_root: got %+v", resp)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_nds_core", PackagePath: "/opt/nds", PackageID: pkgID, ImagePath: "/tmp/a.nds", SaveBytes: m12Int64Ptr(524288), BIOS7Path: "/tmp/b7", BIOS9Path: "/tmp/b9", FirmwarePath: "/tmp/fw", DataRoot: "/var/nds", GameID: "mkds-2005"}).OK || sc.ndsFiles.SaveBytes != 524288 || sc.ndsFiles.GameID != "mkds-2005" {
		t.Fatalf("valid nds failed: %+v", sc.ndsFiles)
	}

	// Model 3 validation.
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_model3_core", PackagePath: "/opt/m3", PackageID: pkgID, ImagePath: "/tmp/m3.img", DataRoot: "rel"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad model3 data_root: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_model3_core", PackagePath: "/opt/m3", PackageID: pkgID, ImagePath: "/tmp/m3.img", GameID: "BAD!"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad model3 game_id: got %+v", resp)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_model3_core", PackagePath: "/opt/m3", PackageID: pkgID, ImagePath: "/tmp/m3.img", DataRoot: "/var/m3", GameID: "scud-race"}).OK || sc.m3Files.GameID != "scud-race" {
		t.Fatalf("valid model3 failed: %+v", sc.m3Files)
	}

	// Non-idle load rejected with busy; reboot_required rejected with idle_failed.
	eng.state = "running_development"
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_dreamcast_core", PackagePath: "/opt/dc", PackageID: pkgID, ImagePath: "/tmp/dc.img"}); resp.OK || resp.Error.Code != "busy" {
		t.Fatalf("busy dc: got %+v", resp)
	}
	eng.rebootRequired = true
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_model3_core", PackagePath: "/opt/m3", PackageID: pkgID, ImagePath: "/tmp/m3.img"}); resp.OK || resp.Error.Code != "idle_failed" {
		t.Fatalf("reboot_required m3: got %+v", resp)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "stop_dreamcast"}).OK || !sc.stopped {
		t.Fatal("stop_dreamcast failed")
	}
}

func TestDreamcastFramebufferBindingAndMemfd(t *testing.T) {
	ctx := context.Background()
	ppm := []byte("P6\n2 1\n255\n\x01\x02\x03\x04\x05\x06")
	sc := &fakeSpecializedCores{fbPPM: ppm}
	eng, err := New(Config{
		FPGA:              newFakeFPGA(),
		SkipBoardCheck:    true,
		RuntimeInstanceID: testM12Instance,
		SpecializedCores:  sc,
	})
	if err != nil {
		t.Fatal(err)
	}
	pkgID := testM12Hex64("b")
	eng.generation = 5
	eng.activePackage = &ActivePackage{PackageID: pkgID}

	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "dreamcast_framebuffer", RuntimeInstance: testM12Instance, PackageID: pkgID, ExpectedGeneration: 0}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("zero gen fb: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "dreamcast_framebuffer", RuntimeInstance: testM12Instance, PackageID: pkgID, ExpectedGeneration: 4}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("stale gen fb: got %+v", resp)
	}
	sc.fbPPM = nil
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "dreamcast_framebuffer", RuntimeInstance: testM12Instance, PackageID: pkgID, ExpectedGeneration: 5}); resp.OK || resp.Error.Code != "io_failed" {
		t.Fatalf("empty ppm: got %+v", resp)
	}
	sc.fbPPM = ppm

	sock := filepath.Join(t.TempDir(), "de25.sock")
	srvCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- ServeListener(srvCtx, ln, eng) }()

	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	reqLine := `{"protocol":2,"operation":"dreamcast_framebuffer","runtime_instance":"` + testM12Instance + `","package_id":"` + pkgID + `","expected_generation":5}` + "\n"
	if _, err := conn.Write([]byte(reqLine)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 8192)
	oob := make([]byte, unix.CmsgSpace(4))
	n, oobn, _, _, err := conn.ReadMsgUnix(buf, oob)
	if err != nil {
		t.Fatal(err)
	}
	var resp Response
	if err := json.Unmarshal(bytes.TrimSpace(buf[:n]), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK {
		t.Fatalf("fb resp not ok: %+v", resp)
	}
	cmsgs, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil || len(cmsgs) != 1 {
		t.Fatalf("cmsgs=%v err=%v", cmsgs, err)
	}
	fds, err := unix.ParseUnixRights(&cmsgs[0])
	if err != nil || len(fds) != 1 {
		t.Fatalf("fds=%v err=%v", fds, err)
	}
	defer unix.Close(fds[0])
	got, err := io.ReadAll(newFDReader(fds[0]))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, ppm) {
		t.Fatalf("memfd payload=%q want %q", got, ppm)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type fdReader struct{ fd int }

func newFDReader(fd int) *fdReader { return &fdReader{fd: fd} }

func (r *fdReader) Read(p []byte) (int, error) {
	n, err := unix.Read(r.fd, p)
	if err == nil && n == 0 {
		return 0, io.EOF
	}
	return n, err
}
