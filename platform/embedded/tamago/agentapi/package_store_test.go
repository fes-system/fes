// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/fat"
	"github.com/fes-system/fes/platform/embedded/tamago/network"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targethttp"
)

func buildTestFCore(t *testing.T, coreID, name, version string, payload []byte) ([]byte, corepackage.Inspection) {
	t.Helper()
	sum := sha256.Sum256(payload)
	manifest := fmt.Sprintf(`format = 2

[core]
id = %q
name = %q
description = "Synthetic test core package fixture."
version = %q

[target]
platform = "de10_nano"
device = "5CSEBA6U23I7"
programming_profile = "fes-gp-v1"

[payload]
file = "core.rbf"
size = %d
sha256 = %q

[abi]
id = "fes.simple-game"
major = 1
minor = 0

[[interfaces]]
id = "fes.gamepad"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.video.fixed-720p60"
major = 1
minor = 0
required = true

[build]
id = "0123456789abcdef0123456789abcdef"
repository = "https://example.invalid/%s"
revision = "1111111111111111111111111111111111111111"
recipe_sha256 = "2222222222222222222222222222222222222222222222222222222222222222"
toolchain = "synthetic fixture generator 1.0 (test-only)"
`, coreID, name, version, len(payload), hex.EncodeToString(sum[:]), coreID)

	var buf bytes.Buffer
	for _, member := range []struct {
		name string
		data []byte
	}{
		{name: "manifest.toml", data: []byte(manifest)},
		{name: "core.rbf", data: payload},
	} {
		hdr := make([]byte, 512)
		copy(hdr[0:100], member.name)
		copy(hdr[100:108], "0000644\x00")
		copy(hdr[108:116], "0000000\x00")
		copy(hdr[116:124], "0000000\x00")
		copy(hdr[124:136], fmt.Sprintf("%011o\x00", len(member.data)))
		copy(hdr[136:148], "00000000000\x00")
		for i := 148; i < 156; i++ {
			hdr[i] = ' '
		}
		hdr[156] = '0'
		copy(hdr[257:263], "ustar\x00")
		copy(hdr[263:265], "00")
		var sum int
		for _, v := range hdr {
			sum += int(v)
		}
		copy(hdr[148:156], fmt.Sprintf("%06o\x00 ", sum))
		buf.Write(hdr)
		buf.Write(member.data)
		if rem := (-len(member.data)) & 511; rem > 0 {
			buf.Write(make([]byte, rem))
		}
	}
	buf.Write(make([]byte, 1024))
	archiveBytes := buf.Bytes()
	arch, err := corepackage.RetainArchive(context.Background(), int64(len(archiveBytes)), bytes.NewReader(archiveBytes))
	if err != nil {
		t.Fatalf("RetainArchive: %v", err)
	}
	return archiveBytes, arch.Inspection()
}

func newPersistentMemFATPair(t *testing.T) (disk *memFATDisk, vol *fat.Volume) {
	t.Helper()
	const (
		reserved   = uint64(32)
		fats       = uint64(2)
		clusters   = uint64(65536)
		fatSectors = uint64(516)
		spc        = uint64(1)
	)
	total := reserved + fats*fatSectors + clusters*spc
	disk = &memFATDisk{
		sectors: total,
		data:    make(map[uint64][block.SectorSize]byte),
	}
	disk.initFAT32(reserved, fats, clusters, fatSectors, spc)
	vol, err := fat.Mount(disk)
	if err != nil {
		t.Fatalf("fat.Mount: %v", err)
	}
	return disk, vol
}

func (d *memFATDisk) initFAT32(reserved, fats, clusters, fatSectors, spc uint64) {
	total := reserved + fats*fatSectors + clusters*spc
	var boot [block.SectorSize]byte
	binary.LittleEndian.PutUint16(boot[11:], block.SectorSize)
	boot[13] = byte(spc)
	binary.LittleEndian.PutUint16(boot[14:], uint16(reserved))
	boot[16] = byte(fats)
	binary.LittleEndian.PutUint32(boot[32:], uint32(total))
	binary.LittleEndian.PutUint32(boot[36:], uint32(fatSectors))
	binary.LittleEndian.PutUint32(boot[44:], 2)
	binary.LittleEndian.PutUint16(boot[48:], 1)
	boot[510], boot[511] = 0x55, 0xaa
	d.data[0] = boot

	var fsInfo [block.SectorSize]byte
	binary.LittleEndian.PutUint32(fsInfo[0:], 0x41615252)
	binary.LittleEndian.PutUint32(fsInfo[484:], 0x61417272)
	binary.LittleEndian.PutUint32(fsInfo[488:], 0xffffffff)
	binary.LittleEndian.PutUint32(fsInfo[492:], 0xffffffff)
	binary.LittleEndian.PutUint32(fsInfo[508:], 0xaa550000)
	d.data[1] = fsInfo

	var fat0 [block.SectorSize]byte
	binary.LittleEndian.PutUint32(fat0[0:], 0x0ffffff8)
	binary.LittleEndian.PutUint32(fat0[4:], 0x0fffffff)
	binary.LittleEndian.PutUint32(fat0[8:], 0x0fffffff)
	d.data[reserved] = fat0
	d.data[reserved+fatSectors] = fat0
}

func TestFATPackageStoreAndLauncherOverHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	disk, vol := newPersistentMemFATPair(t)
	store, err := agentapi.OpenFATPackageStore(ctx, vol, agentapi.FATPackageStoreConfig{})
	if err != nil {
		t.Fatalf("OpenFATPackageStore(empty): %v", err)
	}

	ctrl := agentapi.NewStateController(agentapi.StateControllerConfig{Board: "test", Address: "192.0.2.10/24"})
	var (
		mu       sync.Mutex
		launched []agentapi.LaunchPlan
		stopped  int
	)
	launcher, err := agentapi.NewPackageLauncher(agentapi.PackageLauncherConfig{
		Controller: ctrl,
		Packages:   store,
		Execute: func(_ context.Context, plan agentapi.LaunchPlan) *protocol.APIError {
			mu.Lock()
			defer mu.Unlock()
			launched = append(launched, plan)
			return nil
		},
		Stop: func(context.Context) *protocol.APIError {
			mu.Lock()
			defer mu.Unlock()
			stopped++
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewPackageLauncher: %v", err)
	}

	linkSrv, linkCli, macSrv, _, cleanup := setupTestLinkPair(t)
	defer cleanup()

	const secret = "test-pkg-bearer-token-0123456789"
	svc, err := agentapi.NewService(agentapi.ServiceConfig{
		Endpoint:   agentapi.NewLinkEndpoint(linkSrv, macSrv),
		Port:       19096,
		Token:      secret,
		Controller: launcher,
		Packages:   store,
		Launcher:   launcher,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		_ = svc.Stop(stopCtx)
	}()

	httpClient, err := network.NewHTTPClient(linkCli, network.TransportConfig{
		DialTimeout:           3 * time.Second,
		ResponseHeaderTimeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}
	defer httpClient.CloseIdleConnections()

	doReq := func(method, reqPath, contentType string, body []byte) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			r = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, "http://192.0.2.10:19096"+reqPath, r)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if body != nil {
			req.ContentLength = int64(len(body))
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, reqPath, err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s %s: %v", method, reqPath, err)
		}
		return resp.StatusCode, raw
	}

	pkgA, inspA := buildTestFCore(t, "fes.pong", "FES Pong A", "0.1.0", []byte("pong-rbf-v1!"))
	pkgB, inspB := buildTestFCore(t, "fes.pong", "FES Pong B", "0.2.0", []byte("pong-rbf-v2!"))

	// Invalid archive upload must return HTTP 400.
	if status, body := doReq(http.MethodPost, "/v1/core-packages", "application/octet-stream", []byte("not-a-tar-archive")); status != http.StatusBadRequest {
		t.Fatalf("invalid archive POST status=%d want 400 body=%s", status, body)
	}

	// First upload returns 201 Created.
	status, body := doReq(http.MethodPost, "/v1/core-packages", "application/octet-stream", pkgA)
	if status != http.StatusCreated {
		t.Fatalf("first upload status=%d want 201 body=%s", status, body)
	}
	var instA protocol.KitCoreInstall
	if err := json.Unmarshal(body, &instA); err != nil || !instA.Created || instA.Package.PackageID != inspA.PackageID {
		t.Fatalf("unexpected first install payload: %+v (%v)", instA, err)
	}

	// Identical re-upload is idempotent and returns 200 OK with created=false.
	status, body = doReq(http.MethodPost, "/v1/core-packages", "application/octet-stream", pkgA)
	if status != http.StatusOK {
		t.Fatalf("repeat upload status=%d want 200 body=%s", status, body)
	}
	if err := json.Unmarshal(body, &instA); err != nil || instA.Created {
		t.Fatalf("expected created=false on repeat upload: %+v (%v)", instA, err)
	}

	// Second distinct version creates a second entry.
	status, body = doReq(http.MethodPost, "/v1/core-packages", "application/octet-stream", pkgB)
	if status != http.StatusCreated {
		t.Fatalf("second upload status=%d want 201 body=%s", status, body)
	}

	// Select pkgA with empty expected_package_id.
	selReqA, _ := json.Marshal(protocol.KitCoreSelectionRequest{PackageID: inspA.PackageID})
	if status, body := doReq(http.MethodPut, "/v1/core-selections/fes.pong", "application/json", selReqA); status != http.StatusOK {
		t.Fatalf("select pkgA status=%d body=%s", status, body)
	}

	// Stale CAS expected_package_id must fail with 409 CORE_SELECTION_CONFLICT.
	staleSel, _ := json.Marshal(protocol.KitCoreSelectionRequest{
		ExpectedPackageID: inspB.PackageID,
		PackageID:         inspB.PackageID,
	})
	if status, body := doReq(http.MethodPut, "/v1/core-selections/fes.pong", "application/json", staleSel); status != http.StatusConflict {
		t.Fatalf("stale CAS select status=%d want 409 body=%s", status, body)
	}

	// Matching CAS expected_package_id transitions selection to pkgB.
	casSel, _ := json.Marshal(protocol.KitCoreSelectionRequest{
		ExpectedPackageID: inspA.PackageID,
		PackageID:         inspB.PackageID,
	})
	if status, body := doReq(http.MethodPut, "/v1/core-selections/fes.pong", "application/json", casSel); status != http.StatusOK {
		t.Fatalf("CAS select pkgB status=%d want 200 body=%s", status, body)
	}

	// Diagnostics reports package store stats.
	status, body = doReq(http.MethodGet, "/v1/diagnostics", "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/diagnostics status=%d body=%s", status, body)
	}
	var diag agentapi.DiagnosticsSnapshot
	if err := json.Unmarshal(body, &diag); err != nil || diag.Packages == nil ||
		diag.Packages.Packages != 2 || diag.Packages.Selections != 1 || diag.Packages.StoredBytes != uint64(len(pkgA)+len(pkgB)) {
		t.Fatalf("unexpected diagnostics packages stats: %+v (%v)", diag.Packages, err)
	}

	// Launch by core_id picks current selection (pkgB) and moves state -> active.
	status, body = doReq(http.MethodPost, "/v1/launch", "application/json", []byte(`{"core_id":"fes.pong","game_id":"pong-1"}`))
	if status != http.StatusOK {
		t.Fatalf("POST /v1/launch status=%d body=%s", status, body)
	}
	var launchStatus protocol.Status
	if err := json.Unmarshal(body, &launchStatus); err != nil || launchStatus.State != protocol.StateActive ||
		launchStatus.ObservedCore == nil || *launchStatus.ObservedCore != "fes.pong" {
		t.Fatalf("unexpected launch status: %+v (%v)", launchStatus, err)
	}

	// Concurrent launch while active fails with 409 Busy.
	if status, body := doReq(http.MethodPost, "/v1/launch", "application/json", []byte(`{"core_id":"fes.pong"}`)); status != http.StatusConflict {
		t.Fatalf("launch while active status=%d want 409 body=%s", status, body)
	}

	// Stop transitions active -> idle and invokes Stop hook.
	status, body = doReq(http.MethodPost, "/v1/stop", "", nil)
	if status != http.StatusOK {
		t.Fatalf("POST /v1/stop status=%d body=%s", status, body)
	}
	var stopStatus protocol.Status
	if err := json.Unmarshal(body, &stopStatus); err != nil || stopStatus.State != protocol.StateIdle {
		t.Fatalf("unexpected stop status: %+v (%v)", stopStatus, err)
	}
	mu.Lock()
	if len(launched) != 1 || launched[0].PackageID != inspB.PackageID || launched[0].GameID != "pong-1" || stopped != 1 {
		mu.Unlock()
		t.Fatalf("unexpected launch/stop hook calls: launched=%+v stopped=%d", launched, stopped)
	}
	mu.Unlock()

	// Explicit ReadArchive matches persisted bytes.
	gotInsp, gotBytes, err := store.ReadArchive(ctx, inspB.PackageID)
	if err != nil || gotInsp.PackageID != inspB.PackageID || !bytes.Equal(gotBytes, pkgB) {
		t.Fatalf("ReadArchive mismatch: err=%v len=%d want=%d", err, len(gotBytes), len(pkgB))
	}

	// Remount FAT32 disk to prove durability across reboot.
	vol2, err := fat.Mount(disk)
	if err != nil {
		t.Fatalf("remount fat: %v", err)
	}
	store2, err := agentapi.OpenFATPackageStore(ctx, vol2, agentapi.FATPackageStoreConfig{})
	if err != nil {
		t.Fatalf("reopen FATPackageStore: %v", err)
	}
	pkgs, err := store2.List(ctx)
	if err != nil || len(pkgs) != 2 {
		t.Fatalf("reopened List = (%d, %v), want 2", len(pkgs), err)
	}
	sels, err := store2.Selections(ctx)
	if err != nil || len(sels) != 1 || sels[0].CoreID != "fes.pong" || sels[0].PackageID != inspB.PackageID {
		t.Fatalf("reopened Selections = (%+v, %v)", sels, err)
	}
}

func TestFATPackageStoreEdgeCasesAndLauncherErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, vol := newPersistentMemFATPair(t)

	// Invalid configs fail closed.
	for _, badCfg := range []agentapi.FATPackageStoreConfig{
		{Root: "../escape"},
		{MaxPackages: -1},
		{MaxPackages: 257},
		{MaxArchiveBytes: -1},
		{MaxArchiveBytes: agentapi.DefaultMaxArchiveBytes + 1},
		{MaxArchiveBytes: corepackage.MaxArchiveSize + 1},
		{MinFreeHeadroomBytes: -1},
	} {
		if _, err := agentapi.OpenFATPackageStore(ctx, vol, badCfg); err == nil {
			t.Fatalf("expected invalid config error for %+v", badCfg)
		}
	}
	if _, err := agentapi.OpenFATPackageStore(ctx, nil, agentapi.FATPackageStoreConfig{}); err == nil {
		t.Fatal("expected error for nil PackageFS")
	}

	store, err := agentapi.OpenFATPackageStore(ctx, vol, agentapi.FATPackageStoreConfig{MaxPackages: 1})
	if err != nil {
		t.Fatalf("OpenFATPackageStore: %v", err)
	}

	pkgA, inspA := buildTestFCore(t, "fes.pong", "Pong", "0.1.0", []byte("pong-bytes-1"))
	pkgB, inspB := buildTestFCore(t, "fes.zx81", "ZX81", "0.1.0", []byte("zx81-bytes-1"))

	if _, created, err := store.Install(ctx, int64(len(pkgA)), bytes.NewReader(pkgA)); err != nil || !created {
		t.Fatalf("install pkgA: created=%v err=%v", created, err)
	}
	// Exceeding MaxPackages=1 returns CodeCacheFull.
	if _, _, err := store.Install(ctx, int64(len(pkgB)), bytes.NewReader(pkgB)); err == nil {
		t.Fatal("expected capacity error when exceeding MaxPackages")
	} else if !strings.Contains(err.Error(), "limit reached") {
		t.Fatalf("unexpected capacity error: %v", err)
	}

	// Selecting package for wrong core_id returns BadRequest.
	if apiErr := store.Select(ctx, "fes.zx81", protocol.KitCoreSelectionRequest{PackageID: inspA.PackageID}); apiErr == nil || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("wrong core Select = %+v, want CodeBadRequest", apiErr)
	}
	// Selecting missing package returns CodeCorePackageNotFound.
	if apiErr := store.Select(ctx, "fes.zx81", protocol.KitCoreSelectionRequest{PackageID: inspB.PackageID}); apiErr == nil || apiErr.Code != protocol.CodeCorePackageNotFound {
		t.Fatalf("missing pkg Select = %+v, want CodeCorePackageNotFound", apiErr)
	}

	ctrl := agentapi.NewStateController(agentapi.StateControllerConfig{Board: "test"})
	if _, err := agentapi.NewPackageLauncher(agentapi.PackageLauncherConfig{Controller: ctrl, Packages: store}); err == nil {
		t.Fatal("expected NewPackageLauncher to reject nil Execute hook")
	}

	// Execute failure rolls back StateController to StateIdle so subsequent launches work.
	failNext := true
	launcher, err := agentapi.NewPackageLauncher(agentapi.PackageLauncherConfig{
		Controller: ctrl,
		Packages:   store,
		Execute: func(context.Context, agentapi.LaunchPlan) *protocol.APIError {
			if failNext {
				failNext = false
				return &protocol.APIError{Code: protocol.CodeUnavailable, Message: "fabric busy"}
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewPackageLauncher: %v", err)
	}

	if _, apiErr := launcher.Launch(ctx, targethttp.LaunchRequest{CoreID: "fes.pong"}); apiErr == nil || apiErr.Code != protocol.CodeCorePackageNotFound {
		t.Fatalf("launch unselected core = %+v, want CodeCorePackageNotFound", apiErr)
	}
	if _, apiErr := launcher.Launch(ctx, targethttp.LaunchRequest{PackageID: inspA.PackageID}); apiErr == nil || apiErr.Code != protocol.CodeUnavailable {
		t.Fatalf("expected execute failure error, got %+v", apiErr)
	}
	if st := launcher.Status(); st.State != protocol.StateIdle || st.ObservedCore != nil {
		t.Fatalf("expected rollback to StateIdle after failed launch, got %+v", st)
	}
	if st, apiErr := launcher.Launch(ctx, targethttp.LaunchRequest{CoreID: "fes.pong", PackageID: inspA.PackageID}); apiErr != nil || st.State != protocol.StateActive {
		t.Fatalf("second launch after rollback failed: status=%+v err=%+v", st, apiErr)
	}

	// Verify Service with nil Packages returns 503 CORE_PACKAGE_STORE_UNAVAILABLE rather than panicking.
	linkSrv, linkCli, macSrv, _, cleanup := setupTestLinkPair(t)
	defer cleanup()
	noPkgSvc, err := agentapi.NewService(agentapi.ServiceConfig{
		Endpoint:             agentapi.NewLinkEndpoint(linkSrv, macSrv),
		Port:                 19097,
		AllowUnauthenticated: true,
		Controller:           agentapi.NewStateController(agentapi.StateControllerConfig{Board: "test"}),
	})
	if err != nil {
		t.Fatalf("NewService(nil Packages): %v", err)
	}
	if err := noPkgSvc.Start(ctx); err != nil {
		t.Fatalf("Start(nil Packages): %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		_ = noPkgSvc.Stop(stopCtx)
	}()
	httpClient, err := network.NewHTTPClient(linkCli, network.TransportConfig{
		DialTimeout:           3 * time.Second,
		ResponseHeaderTimeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}
	defer httpClient.CloseIdleConnections()
	resp, err := httpClient.Get("http://192.0.2.10:19097/v1/core-packages")
	if err != nil {
		t.Fatalf("GET /v1/core-packages without store: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("GET /v1/core-packages without store = %d, want 503", resp.StatusCode)
	}
}

func TestFATPackageStoreDeselectRemovePruneAndHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	disk, vol := newPersistentMemFATPair(t)
	store, err := agentapi.OpenFATPackageStore(ctx, vol, agentapi.FATPackageStoreConfig{MaxPackages: 8})
	if err != nil {
		t.Fatalf("OpenFATPackageStore: %v", err)
	}

	pkgPong1, inspPong1 := buildTestFCore(t, "fes.pong", "Pong", "0.1.0", []byte("pong-bytes-v1"))
	pkgPong2, inspPong2 := buildTestFCore(t, "fes.pong", "Pong", "0.2.0", []byte("pong-bytes-v2"))
	pkgZX81, inspZX81 := buildTestFCore(t, "fes.zx81", "ZX81", "0.1.0", []byte("zx81-bytes-v1"))

	for i, tc := range []struct {
		raw []byte
	}{{pkgPong1}, {pkgPong2}, {pkgZX81}} {
		if _, _, err := store.Install(ctx, int64(len(tc.raw)), bytes.NewReader(tc.raw)); err != nil {
			t.Fatalf("install[%d]: %v", i, err)
		}
	}
	if apiErr := store.Select(ctx, "fes.pong", protocol.KitCoreSelectionRequest{PackageID: inspPong2.PackageID}); apiErr != nil {
		t.Fatalf("Select fes.pong: %+v", apiErr)
	}
	if apiErr := store.Select(ctx, "fes.zx81", protocol.KitCoreSelectionRequest{PackageID: inspZX81.PackageID}); apiErr != nil {
		t.Fatalf("Select fes.zx81: %+v", apiErr)
	}

	// Unit-level Deselect CAS checks and Remove/Prune protection rules.
	if removed, apiErr := store.Deselect(ctx, "fes.missing", ""); apiErr != nil || removed {
		t.Fatalf("Deselect missing with empty expected = (%v, %+v), want (false, nil)", removed, apiErr)
	}
	if _, apiErr := store.Deselect(ctx, "fes.missing", inspPong1.PackageID); apiErr == nil || apiErr.Code != protocol.CodeCoreSelectionConflict {
		t.Fatalf("Deselect missing with expected = %+v, want conflict", apiErr)
	}
	if _, apiErr := store.Deselect(ctx, "fes.pong", inspPong1.PackageID); apiErr == nil || apiErr.Code != protocol.CodeCoreSelectionConflict {
		t.Fatalf("Deselect wrong expected = %+v, want conflict", apiErr)
	}
	if apiErr := store.Remove(ctx, inspPong2.PackageID, nil); apiErr == nil || apiErr.Code != protocol.CodeCorePackageSelected {
		t.Fatalf("Remove selected = %+v, want CodeCorePackageSelected", apiErr)
	}
	if apiErr := store.Remove(ctx, inspPong1.PackageID, map[string]struct{}{inspPong1.PackageID: {}}); apiErr == nil || apiErr.Code != protocol.CodeCorePackageInUse {
		t.Fatalf("Remove protected = %+v, want CodeCorePackageInUse", apiErr)
	}
	if apiErr := store.Remove(ctx, strings.Repeat("a", 64), nil); apiErr == nil || apiErr.Code != protocol.CodeCorePackageNotFound {
		t.Fatalf("Remove missing = %+v, want CodeCorePackageNotFound", apiErr)
	}

	// Deselect fes.zx81 so only fes.pong stays selected; protect inspPong1 as if active.
	if removed, apiErr := store.Deselect(ctx, "fes.zx81", inspZX81.PackageID); apiErr != nil || !removed {
		t.Fatalf("Deselect fes.zx81 = (%v, %+v), want (true, nil)", removed, apiErr)
	}
	// Protected unselected inspPong1 survives PruneUnselected; unselected+unprotected inspZX81 is removed.
	pruned, apiErr := store.PruneUnselected(ctx, map[string]struct{}{inspPong1.PackageID: {}})
	if apiErr != nil {
		t.Fatalf("PruneUnselected: %+v", apiErr)
	}
	if len(pruned) != 1 || pruned[0] != inspZX81.PackageID {
		t.Fatalf("PruneUnselected = %v, want [%s]", pruned, inspZX81.PackageID)
	}

	// Remount FAT32 and verify Deselect + Prune persisted.
	vol2, err := fat.Mount(disk)
	if err != nil {
		t.Fatalf("remount fat: %v", err)
	}
	store2, err := agentapi.OpenFATPackageStore(ctx, vol2, agentapi.FATPackageStoreConfig{MaxPackages: 8})
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	pkgs, err := store2.List(ctx)
	if err != nil || len(pkgs) != 2 {
		t.Fatalf("reopened List = (%d, %v), want 2", len(pkgs), err)
	}
	sels, err := store2.Selections(ctx)
	if err != nil || len(sels) != 1 || sels[0].CoreID != "fes.pong" {
		t.Fatalf("reopened Selections = (%+v, %v)", sels, err)
	}

	// Reinstall pkgZX81, deselect via HTTP, remove via HTTP, and prune via HTTP on live Service.
	if _, _, err := store2.Install(ctx, int64(len(pkgZX81)), bytes.NewReader(pkgZX81)); err != nil {
		t.Fatalf("reinstall pkgZX81: %v", err)
	}
	ctrl := agentapi.NewStateController(agentapi.StateControllerConfig{Board: "test"})
	launcher, err := agentapi.NewPackageLauncher(agentapi.PackageLauncherConfig{
		Controller: ctrl,
		Packages:   store2,
		Execute:    func(context.Context, agentapi.LaunchPlan) *protocol.APIError { return nil },
	})
	if err != nil {
		t.Fatalf("NewPackageLauncher: %v", err)
	}
	// Launch inspPong2 (selected) and later deselect fes.pong while inspPong2 remains active in Controller.Status() -> still protected!
	if _, apiErr := launcher.Launch(ctx, targethttp.LaunchRequest{CoreID: "fes.pong", PackageID: inspPong2.PackageID}); apiErr != nil {
		t.Fatalf("Launch pong2: %+v", apiErr)
	}
	svcCtrl := activePkgController{Controller: ctrl, pkgID: inspPong2.PackageID}

	linkSrv, linkCli, macSrv, _, cleanup := setupTestLinkPair(t)
	defer cleanup()
	const token = "manage-token-123"
	svc, err := agentapi.NewService(agentapi.ServiceConfig{
		Endpoint:   agentapi.NewLinkEndpoint(linkSrv, macSrv),
		Port:       19098,
		Token:      token,
		Controller: svcCtrl,
		Packages:   store2,
		Launcher:   launcher,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		_ = svc.Stop(stopCtx)
	}()

	httpClient, err := network.NewHTTPClient(linkCli, network.TransportConfig{
		DialTimeout:           3 * time.Second,
		ResponseHeaderTimeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}
	defer httpClient.CloseIdleConnections()

	doReq := func(method, path string, body []byte, auth bool) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, "http://192.0.2.10:19098"+path, rdr)
		if err != nil {
			t.Fatalf("NewRequest(%s %s): %v", method, path, err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if auth {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatalf("Do(%s %s): %v", method, path, err)
		}
		return resp
	}

	// Unauthenticated requests fail with 401.
	resp := doReq(http.MethodPost, "/v1/core-packages/prune", nil, false)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth prune status = %d, want 401", resp.StatusCode)
	}

	// Deselect fes.pong via DELETE /v1/core-selections/fes.pong.
	deselBody, _ := json.Marshal(protocol.KitCoreDeselectRequest{ExpectedPackageID: inspPong2.PackageID})
	resp = doReq(http.MethodDelete, "/v1/core-selections/fes.pong", deselBody, true)
	var deselRes protocol.KitCoreDeselectResult
	_ = json.NewDecoder(resp.Body).Decode(&deselRes)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !deselRes.Removed || deselRes.CoreID != "fes.pong" {
		t.Fatalf("DELETE selection = (%d, %+v), want 200 removed=true", resp.StatusCode, deselRes)
	}

	// Removing active inspPong2 (even after deselection) returns 409 CORE_PACKAGE_IN_USE.
	resp = doReq(http.MethodDelete, "/v1/core-packages/"+inspPong2.PackageID, nil, true)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("DELETE active package = %d, want 409", resp.StatusCode)
	}

	// Removing unselected+unprotected inspZX81 returns 204 No Content.
	resp = doReq(http.MethodDelete, "/v1/core-packages/"+inspZX81.PackageID, nil, true)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE unselected package = %d, want 204", resp.StatusCode)
	}

	// Deleting again returns 404 Not Found.
	resp = doReq(http.MethodDelete, "/v1/core-packages/"+inspZX81.PackageID, nil, true)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("DELETE missing package = %d, want 404", resp.StatusCode)
	}

	// Prune removes inspPong1 (unselected & unprotected) while preserving active inspPong2.
	resp = doReq(http.MethodPost, "/v1/core-packages/prune", nil, true)
	var pruneRes protocol.KitCorePruneResult
	_ = json.NewDecoder(resp.Body).Decode(&pruneRes)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(pruneRes.RemovedPackageIDs) != 1 || pruneRes.RemovedPackageIDs[0] != inspPong1.PackageID {
		t.Fatalf("POST prune = (%d, %+v), want [%s]", resp.StatusCode, pruneRes, inspPong1.PackageID)
	}

	// Second prune returns empty [] slice, not null.
	resp = doReq(http.MethodPost, "/v1/core-packages/prune", nil, true)
	rawPrune, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(rawPrune), `"removed_package_ids":[]`) {
		t.Fatalf("second prune = (%d, %s), want empty []", resp.StatusCode, string(rawPrune))
	}
}

type activePkgController struct {
	targethttp.Controller
	pkgID string
}

func (c activePkgController) Status() protocol.Status {
	st := c.Controller.Status()
	if st.State == protocol.StateActive && st.ObservedCore != nil {
		st.CorePackage = &protocol.CorePackageStatus{
			CoreID:    *st.ObservedCore,
			PackageID: c.pkgID,
		}
	}
	return st
}
