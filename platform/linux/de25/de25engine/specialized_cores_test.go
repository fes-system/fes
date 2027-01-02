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

	"github.com/fes-system/fes/sources/software/corepackage"
	"golang.org/x/sys/unix"
)

const testM12Instance = "fedcba9876543210fedcba9876543210"

func testM12Hex64(ch string) string {
	return strings.Repeat(ch, 64)
}

func m12Int64Ptr(v int64) *int64 { return &v }

func testM12ActivePackage(pkgID, coreID string) *ActivePackage {
	return &ActivePackage{
		PackageID: pkgID,
		Descriptor: corepackage.Descriptor{
			Core: corepackage.Core{ID: coreID},
		},
	}
}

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
	loadPkg      *ActivePackage
	err          *ErrorPayload
}

func (f *fakeSpecializedCores) resultPkg(packageID, coreID string) *ActivePackage {
	if f.loadPkg != nil {
		return f.loadPkg
	}
	return testM12ActivePackage(packageID, coreID)
}

func (f *fakeSpecializedCores) LoadDreamcastCore(_ context.Context, packagePath, packageID string, files DreamcastLaunchFiles) (*ActivePackage, *ErrorPayload) {
	f.dcPath, f.dcID, f.dcFiles = packagePath, packageID, files
	if f.err != nil {
		return nil, f.err
	}
	return f.resultPkg(packageID, "fes.dreamcast"), nil
}

func (f *fakeSpecializedCores) LoadNDSCore(_ context.Context, packagePath, packageID string, files NDSLaunchFiles) (*ActivePackage, *ErrorPayload) {
	f.ndsPath, f.ndsID, f.ndsFiles = packagePath, packageID, files
	if f.err != nil {
		return nil, f.err
	}
	return f.resultPkg(packageID, "fes.nds"), nil
}

func (f *fakeSpecializedCores) LoadModel3Core(_ context.Context, packagePath, packageID string, files Model3LaunchFiles) (*ActivePackage, *ErrorPayload) {
	f.m3Path, f.m3ID, f.m3Files = packagePath, packageID, files
	if f.err != nil {
		return nil, f.err
	}
	return f.resultPkg(packageID, "fes.model3"), nil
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
	// Mismatched ActivePackage from backend rejected without publishing state.
	sc.loadPkg = testM12ActivePackage(testM12Hex64("f"), "fes.dreamcast")
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_dreamcast_core", PackagePath: "/opt/dc", PackageID: pkgID, ImagePath: "/tmp/dc.img"}); resp.OK || resp.Error.Code != "core_mismatch" || resp.State != "idle" {
		t.Fatalf("mismatched pkg dc: got %+v", resp)
	}
	sc.loadPkg = nil

	// Local --no-disc load publishes active session state and blocks subsequent loads with busy.
	resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_dreamcast_core", PackagePath: "/opt/dc", PackageID: pkgID, BIOSPath: "/tmp/bios", GDIPath: "--no-disc", FlashPath: "/tmp/flash.bin"})
	if !resp.OK || resp.State != "running_development" || resp.Generation == nil || *resp.Generation != 1 || resp.ActivePackage == nil || resp.ActivePackage.PackageID != pkgID || sc.dcFiles.GDIPath != "--no-disc" || sc.dcFiles.FlashPath != "/tmp/flash.bin" {
		t.Fatalf("local --no-disc dc failed: resp=%+v files=%+v", resp, sc.dcFiles)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_dreamcast_core", PackagePath: "/opt/dc", PackageID: pkgID, ImagePath: "/tmp/dc.img"}); resp.OK || resp.Error.Code != "busy" {
		t.Fatalf("busy dc after load: got %+v", resp)
	}
	// Ordinary Protocol-2 stop must tear down a specialized session too.
	sc.stopped = false
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "stop"}); !resp.OK || resp.State != "idle" || resp.ActivePackage != nil || !sc.stopped {
		t.Fatalf("ordinary stop after load_dreamcast_core: resp=%+v stopped=%v", resp, sc.stopped)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_dreamcast_core", PackagePath: "/opt/dc", PackageID: pkgID, ImagePath: "/tmp/dc.img"}); !resp.OK || resp.Generation == nil || *resp.Generation != 2 || sc.dcFiles.ImagePath != "/tmp/dc.img" {
		t.Fatalf("staged dc failed: resp=%+v files=%+v", resp, sc.dcFiles)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "stop_dreamcast"}).OK {
		t.Fatal("stop_dreamcast after staged dc failed")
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
	resp = eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_nds_core", PackagePath: "/opt/nds", PackageID: pkgID, ImagePath: "/tmp/a.nds", SaveBytes: m12Int64Ptr(524288), BIOS7Path: "/tmp/b7", BIOS9Path: "/tmp/b9", FirmwarePath: "/tmp/fw", DataRoot: "/var/nds", GameID: "mkds-2005"})
	if !resp.OK || resp.State != "running_development" || sc.ndsFiles.SaveBytes != 524288 || sc.ndsFiles.GameID != "mkds-2005" {
		t.Fatalf("valid nds failed: resp=%+v files=%+v", resp, sc.ndsFiles)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "stop_dreamcast"}).OK {
		t.Fatal("reset after nds failed")
	}

	// Model 3 validation.
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_model3_core", PackagePath: "/opt/m3", PackageID: pkgID, ImagePath: "/tmp/m3.img", DataRoot: "rel"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad model3 data_root: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_model3_core", PackagePath: "/opt/m3", PackageID: pkgID, ImagePath: "/tmp/m3.img", GameID: "BAD!"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad model3 game_id: got %+v", resp)
	}
	resp = eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_model3_core", PackagePath: "/opt/m3", PackageID: pkgID, ImagePath: "/tmp/m3.img", DataRoot: "/var/m3", GameID: "scud-race"})
	if !resp.OK || resp.State != "running_development" || sc.m3Files.GameID != "scud-race" {
		t.Fatalf("valid model3 failed: resp=%+v files=%+v", resp, sc.m3Files)
	}

	// StopDreamcast error latches reboot_required and blocks subsequent loads with idle_failed.
	sc.err = &ErrorPayload{Code: "io_failed", Message: "teardown failed", Phase: "recovery"}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "stop_dreamcast"}); resp.OK || resp.State != "reboot_required" {
		t.Fatalf("failed stop_dreamcast: got %+v", resp)
	}
	sc.err = nil
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_model3_core", PackagePath: "/opt/m3", PackageID: pkgID, ImagePath: "/tmp/m3.img"}); resp.OK || resp.Error.Code != "idle_failed" {
		t.Fatalf("reboot_required m3: got %+v", resp)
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

	// Load Dreamcast through the public RPC rather than seeding private engine fields.
	loadResp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_dreamcast_core", PackagePath: "/opt/dc", PackageID: pkgID, ImagePath: "/tmp/dc.img"})
	if !loadResp.OK || loadResp.State != "running_development" || loadResp.Generation == nil || *loadResp.Generation != 1 {
		t.Fatalf("load_dreamcast_core failed: %+v", loadResp)
	}
	if status := eng.Status(ctx); status.State != "running_development" || status.Generation == nil || *status.Generation != 1 || status.ActivePackage == nil || status.ActivePackage.PackageID != pkgID {
		t.Fatalf("status after load_dreamcast_core: %+v", status)
	}

	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "dreamcast_framebuffer", RuntimeInstance: testM12Instance, PackageID: pkgID, ExpectedGeneration: 0}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("zero gen fb: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "dreamcast_framebuffer", RuntimeInstance: testM12Instance, PackageID: pkgID, ExpectedGeneration: 2}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("stale gen fb: got %+v", resp)
	}
	sc.fbPPM = nil
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "dreamcast_framebuffer", RuntimeInstance: testM12Instance, PackageID: pkgID, ExpectedGeneration: 1}); resp.OK || resp.Error.Code != "io_failed" {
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
	reqLine := `{"protocol":2,"operation":"dreamcast_framebuffer","runtime_instance":"` + testM12Instance + `","package_id":"` + pkgID + `","expected_generation":1}` + "\n"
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
