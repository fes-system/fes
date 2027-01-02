// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/sources/software/corepackage"
	"golang.org/x/sys/unix"
)

func TestLoadMediaStreamDispatchesArcadeNeoGeoAndN64(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		coreID   string
		payload  []byte
		ext      string
		wantArc  int
		wantNeo  int
		wantN64  int
		oversize int64
	}{
		{
			name:    "arcade FESMRA1",
			coreID:  "mister.pacman",
			payload: append([]byte(mistershell.ArcadeMagic), make([]byte, 24)...),
			wantArc: 1,
		},
		{
			name:     "neogeo FESNEO1",
			coreID:   mistershell.NeoGeoCoreID,
			payload:  []byte("neo-data"),
			wantNeo:  1,
			oversize: int64(mistershell.NeoGeoMaximumBytes) + 1,
		},
		{
			name:     "n64 64 MiB cartridge",
			coreID:   mistershell.N64CoreID,
			payload:  make([]byte, 64<<20),
			ext:      "z64",
			wantN64:  1,
			oversize: int64(mistershell.N64MaximumBytes) + 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fpga := newFakeFPGA()
			shell := &fakeShell{}
			rbf := []byte("rbf")
			insp := testMiSTerInspection(t, rbf)
			insp.Descriptor.Core.ID = tc.coreID
			pkgID := insp.PackageID
			eng, err := New(Config{
				FPGA:           fpga,
				SkipBoardCheck: true,
				ReadFile: func(path string) ([]byte, error) {
					if path == "/tmp/pkg/core.rbf" {
						return rbf, nil
					}
					return tc.payload, nil
				},
				BuildOverlay: func() ([]byte, error) { return []byte("dtbo"), nil },
				OpenShell:    func(context.Context) (ShellSession, error) { return shell, nil },
				InspectPackage: func(string) (corepackage.Inspection, error) {
					return insp, nil
				},
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if resp := eng.LoadCore(ctx, Request{Protocol: 2, Operation: "load_core", PackagePath: "/tmp/pkg", PackageID: pkgID}); !resp.OK {
				t.Fatalf("LoadCore: %+v", resp.Error)
			}
			gen := *eng.Status(ctx).Generation
			if tc.oversize > 0 {
				if resp := eng.LoadMediaStream(ctx, Request{
					Protocol:           2,
					Operation:          "load_media_stream",
					ExpectedPackageID:  pkgID,
					ExpectedGeneration: gen,
					Path:               "/tmp/too-big",
					Size:               tc.oversize,
				}); resp.OK || resp.Error.Code != "invalid_request" {
					t.Fatalf("oversize = %+v want invalid_request", resp)
				}
			}
			resp := eng.LoadMediaStream(ctx, Request{
				Protocol:           2,
				Operation:          "load_media_stream",
				ExpectedPackageID:  pkgID,
				ExpectedGeneration: gen,
				Path:               "/tmp/media",
				Size:               int64(len(tc.payload)),
				Extension:          tc.ext,
			})
			if !resp.OK {
				t.Fatalf("LoadMediaStream: %+v", resp.Error)
			}
			if shell.arcadeCalls != tc.wantArc || shell.neogeoCalls != tc.wantNeo || shell.n64Calls != tc.wantN64 {
				t.Fatalf("calls arcade=%d neogeo=%d n64=%d want %d/%d/%d",
					shell.arcadeCalls, shell.neogeoCalls, shell.n64Calls,
					tc.wantArc, tc.wantNeo, tc.wantN64)
			}
		})
	}
}

func TestLoadMediaBindingAndDispatch(t *testing.T) {
	ctx := context.Background()
	fpga := newFakeFPGA()
	shell := &fakeShell{}
	rbf := []byte("rbf")
	insp := testMiSTerInspection(t, rbf)
	insp.Descriptor.Core.ID = "mister.pacman"
	pkgID := insp.PackageID
	arcade := append([]byte(mistershell.ArcadeMagic), make([]byte, 24)...)
	eng, err := New(Config{
		FPGA:           fpga,
		SkipBoardCheck: true,
		ReadFile: func(path string) ([]byte, error) {
			if path == "/tmp/pkg/core.rbf" {
				return rbf, nil
			}
			if path == "/tmp/empty" {
				return nil, nil
			}
			return arcade, nil
		},
		BuildOverlay:   func() ([]byte, error) { return []byte("dtbo"), nil },
		OpenShell:      func(context.Context) (ShellSession, error) { return shell, nil },
		InspectPackage: func(string) (corepackage.Inspection, error) { return insp, nil },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "load_media", Path: "/tmp/game"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("idle load_media = %+v want invalid_request", resp)
	}
	if resp := eng.LoadCore(ctx, Request{Protocol: 2, Operation: "load_core", PackagePath: "/tmp/pkg", PackageID: pkgID}); !resp.OK {
		t.Fatalf("LoadCore: %+v", resp.Error)
	}
	gen := *eng.Status(ctx).Generation
	// Invalid path rejected.
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "load_media", Path: "relative"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("relative path = %+v want invalid_request", resp)
	}
	// Empty file rejected.
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "load_media", Path: "/tmp/empty"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("empty file = %+v want invalid_request", resp)
	}
	// Unbound succeeds.
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "load_media", Path: "/tmp/game"}); !resp.OK {
		t.Fatalf("unbound load_media: %+v", resp.Error)
	}
	// Bound with matching package and generation succeeds.
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "load_media", Path: "/tmp/game", ExpectedPackageID: pkgID, ExpectedGeneration: gen}); !resp.OK {
		t.Fatalf("bound load_media: %+v", resp.Error)
	}
	// Stale generation or partial binding rejected.
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "load_media", Path: "/tmp/game", ExpectedPackageID: pkgID, ExpectedGeneration: gen + 1}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("stale gen = %+v want stale_revision", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "load_media", Path: "/tmp/game", ExpectedPackageID: pkgID}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("partial binding = %+v want stale_revision", resp)
	}
	if shell.arcadeCalls != 2 {
		t.Fatalf("arcadeCalls=%d want 2", shell.arcadeCalls)
	}
}

func TestReadRegularFileBounded(t *testing.T) {
	dir := t.TempDir()
	okPath := filepath.Join(dir, "ok.bin")
	if err := os.WriteFile(okPath, []byte("hello"), 0o600); err != nil {
		t.Fatalf("WriteFile ok: %v", err)
	}
	data, err := readRegularFileBounded(okPath, 5)
	if err != nil || string(data) != "hello" {
		t.Fatalf("ok read = (%q, %v)", data, err)
	}
	if _, err := readRegularFileBounded(okPath, 4); !errors.Is(err, errFileSizeLimit) {
		t.Fatalf("oversize err = %v want errFileSizeLimit", err)
	}
	emptyPath := filepath.Join(dir, "empty.bin")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatalf("WriteFile empty: %v", err)
	}
	if _, err := readRegularFileBounded(emptyPath, 16); !errors.Is(err, errFileSizeLimit) {
		t.Fatalf("empty err = %v want errFileSizeLimit", err)
	}
	if _, err := readRegularFileBounded(dir, 16); !errors.Is(err, errNotRegularFile) {
		t.Fatalf("dir err = %v want errNotRegularFile", err)
	}
	if _, err := readRegularFileBounded("/dev/zero", 16); !errors.Is(err, errNotRegularFile) {
		t.Fatalf("/dev/zero err = %v want errNotRegularFile", err)
	}
	fifoPath := filepath.Join(dir, "pipe.fifo")
	if err := unix.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("Mkfifo: %v", err)
	}
	if _, err := readRegularFileBounded(fifoPath, 16); !errors.Is(err, errNotRegularFile) {
		t.Fatalf("fifo err = %v want errNotRegularFile", err)
	}
}

type arcadePlane struct {
	shell *fakeShell
	testPlane
	turns int
}

func (p *arcadePlane) RefreshTurn() { p.turns++ }

func TestArcadeStartsUnderGrantAndKeepsDisplayAcrossMedia(t *testing.T) {
	ctx := context.Background()
	rbf := []byte{1, 2, 3, 4}
	pkg := testMiSTerInspection(t, rbf)
	pkg.Descriptor.Core.ID = "mister.jtcps1"
	pkg.Descriptor.Interfaces = append(pkg.Descriptor.Interfaces, corepackage.Interface{ID: "fes.arcade.rotation", Major: 1, Required: true})
	shell := &fakeShell{}
	plane := &arcadePlane{shell: shell}
	eng, err := New(Config{
		FPGA:           newFakeFPGA(),
		BuildOverlay:   func() ([]byte, error) { return []byte("DTBO"), nil },
		OpenShell:      func(context.Context) (ShellSession, error) { return shell, nil },
		InspectPackage: func(string) (corepackage.Inspection, error) { return pkg, nil },
		ReadFile:       func(string) ([]byte, error) { return rbf, nil },
		StartArcadeDisplay: func(ctx context.Context, s ShellSession) (ArcadeSession, error) {
			if shell.started {
				t.Fatal("RUN asserted before capture grant")
			}
			return plane, s.Start(ctx)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	r := eng.LoadCore(ctx, Request{PackagePath: "/pkgs/arcade", PackageID: pkg.PackageID})
	if !r.OK || !shell.started || eng.arcadeDisplay != plane {
		t.Fatalf("arcade startup: %+v", r.Error)
	}
	epoch := eng.displayEpoch
	for range 2 {
		if err := eng.loadMediaBytesLocked(ctx, pkg.Descriptor.Core.ID, append([]byte(mistershell.ArcadeMagic), make([]byte, 24)...), ""); err != nil {
			t.Fatal(err)
		}
	}
	if plane.turns != 2 || eng.arcadeDisplay != plane || eng.displayEpoch != epoch {
		t.Fatal("media must update rotation in the existing display session")
	}
	if stop := eng.Stop(ctx); !stop.OK || !shell.quiesced {
		t.Fatalf("arcade stop: %+v", stop.Error)
	}
}

func (p *arcadePlane) Close() error {
	if p.shell.quiesced {
		return errors.New("shell stopped before display")
	}
	return p.shell.Quiesce(context.Background())
}
