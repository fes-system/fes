package fogcast

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func TestImportCorePackageWithVideoPartsStoresVideoBeforeCoreAndFailsClosed(t *testing.T) {
	ctx := context.Background()
	raw, assets := libraryVideoFixtureLayout(t, expansion.ColecoNativeVideoLayout)
	root := t.TempDir()
	store, err := catalog.OpenContext(ctx, filepath.Join(root, "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	packages, err := corepackage.NewStore(filepath.Join(root, "packages"))
	if err != nil {
		t.Fatal(err)
	}
	client := &fakeServiceClient{statusResult: protocol.Status{State: protocol.StateIdle}}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: 5 * time.Second}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.corePackages = packages

	var badBuf bytes.Buffer
	if err := assets[2].Write(&badBuf); err != nil { // Wrong slot (CPU bus, not video)
		t.Fatal(err)
	}
	if _, _, err := s.ImportCorePackageWithVideoParts(ctx, raw, []CoreVideoPartUpload{{Profile: "direct", Archive: badBuf.Bytes()}}); err == nil {
		t.Fatal("expected incompatible video part to be rejected before installing core")
	}
	if pkgs, err := packages.List(ctx); err != nil || len(pkgs) != 0 {
		t.Fatalf("expected 0 installed packages after failed video part, got %d (err=%v)", len(pkgs), err)
	}

	var directBuf, scanlinesBuf bytes.Buffer
	if err := assets[0].Write(&directBuf); err != nil {
		t.Fatal(err)
	}
	if err := assets[1].Write(&scanlinesBuf); err != nil {
		t.Fatal(err)
	}
	ins, created, err := s.ImportCorePackageWithVideoParts(ctx, raw, []CoreVideoPartUpload{
		{Profile: "direct", Archive: directBuf.Bytes()},
		{Profile: "scanlines", Archive: scanlinesBuf.Bytes()},
	})
	if err != nil || !created {
		t.Fatalf("ImportCorePackageWithVideoParts: created=%v err=%v", created, err)
	}
	parts, err := s.CoreVideoParts(ctx)
	if err != nil || len(parts) != 2 {
		t.Fatalf("CoreVideoParts = %+v, err=%v", parts, err)
	}
	pkgs, err := packages.List(ctx)
	if err != nil || len(pkgs) != 1 || pkgs[0].PackageID != ins.PackageID {
		t.Fatalf("installed packages = %+v, err=%v", pkgs, err)
	}
}

func TestTargetCapabilitiesAndCoreSelectionProxy(t *testing.T) {
	ctx := context.Background()
	raw := libraryPackageFixture(t, "1.0.0")
	staged, err := corepackage.StageBytes(ctx, t.TempDir(), raw)
	if err != nil {
		t.Fatal(err)
	}
	pkgID := staged.PackageID
	coreID := staged.Descriptor.Core.ID
	staged.Cleanup()

	raw2 := libraryPackageFixture(t, "2.0.0")
	staged2, err := corepackage.StageBytes(ctx, t.TempDir(), raw2)
	if err != nil {
		t.Fatal(err)
	}
	pkgID2 := staged2.PackageID
	staged2.Cleanup()

	root := t.TempDir()
	store, err := catalog.OpenContext(ctx, filepath.Join(root, "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	packages, err := corepackage.NewStore(filepath.Join(root, "packages"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := packages.Import(ctx, int64(len(raw)), bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := packages.Import(ctx, int64(len(raw2)), bytes.NewReader(raw2)); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	installedOnTarget := map[string]corepackage.Descriptor{}
	selectedOnTarget := map[string]string{}
	wantCaps := protocol.TargetCapabilities{
		Platform:            "de25_nano",
		ProgrammingProfiles: []string{"de25-linux-menu-v1", "de25-linux-computer-v1"},
		ABIs: []protocol.RuntimeABI{{
			ID:         "fes.computer",
			Major:      1,
			Minor:      1,
			Interfaces: []protocol.RuntimeInterface{{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0}},
		}},
	}
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/health":
			_ = json.NewEncoder(w).Encode(protocol.Health{
				Ready:        true,
				TargetID:     "kit-id",
				APIVersion:   "v1",
				AgentVersion: "test",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/status":
			_ = json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/capabilities":
			_ = json.NewEncoder(w).Encode(wantCaps)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/core-packages":
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(r.Body)
			st, err := corepackage.StageBytes(r.Context(), t.TempDir(), buf.Bytes())
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			id := st.PackageID
			desc := st.Descriptor
			st.Cleanup()
			mu.Lock()
			_, already := installedOnTarget[id]
			created := !already
			installedOnTarget[id] = desc
			mu.Unlock()
			if created {
				w.WriteHeader(http.StatusCreated)
			}
			_ = json.NewEncoder(w).Encode(protocol.KitCoreInstall{
				Package: corepackage.Inspection{PackageID: id, Descriptor: desc},
				Created: created,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/core-packages":
			mu.Lock()
			pkgs := make([]corepackage.Inspection, 0, len(installedOnTarget))
			for id, desc := range installedOnTarget {
				pkgs = append(pkgs, corepackage.Inspection{PackageID: id, Descriptor: desc})
			}
			sels := make([]protocol.KitCoreSelection, 0, len(selectedOnTarget))
			for c, p := range selectedOnTarget {
				sels = append(sels, protocol.KitCoreSelection{CoreID: c, PackageID: p})
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(protocol.KitCorePackages{Packages: pkgs, Selections: sels})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/core-selections":
			mu.Lock()
			sels := make([]protocol.KitCoreSelection, 0, len(selectedOnTarget))
			for c, p := range selectedOnTarget {
				sels = append(sels, protocol.KitCoreSelection{CoreID: c, PackageID: p})
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(sels)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/core-selections/"):
			cID := strings.TrimPrefix(r.URL.Path, "/v1/core-selections/")
			var req protocol.KitCoreSelectionRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			if cur := selectedOnTarget[cID]; cur != req.ExpectedPackageID {
				mu.Unlock()
				http.Error(w, "stale expected", http.StatusConflict)
				return
			}
			if _, ok := installedOnTarget[req.PackageID]; !ok {
				mu.Unlock()
				http.Error(w, "missing package", http.StatusNotFound)
				return
			}
			selectedOnTarget[cID] = req.PackageID
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(protocol.KitCoreSelection{CoreID: cID, PackageID: req.PackageID})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/core-selections/"):
			cID := strings.TrimPrefix(r.URL.Path, "/v1/core-selections/")
			var req protocol.KitCoreDeselectRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			cur, ok := selectedOnTarget[cID]
			if !ok {
				mu.Unlock()
				if req.ExpectedPackageID != "" {
					http.Error(w, "selection conflict", http.StatusConflict)
					return
				}
				_ = json.NewEncoder(w).Encode(protocol.KitCoreDeselectResult{CoreID: cID, Removed: false})
				return
			}
			if cur != req.ExpectedPackageID {
				mu.Unlock()
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(protocol.ErrorEnvelope{Error: protocol.APIError{Code: protocol.CodeCoreSelectionConflict, Message: "selection conflict"}})
				return
			}
			delete(selectedOnTarget, cID)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(protocol.KitCoreDeselectResult{CoreID: cID, Removed: true})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/core-packages/"):
			pID := strings.TrimPrefix(r.URL.Path, "/v1/core-packages/")
			mu.Lock()
			inUse := false
			for _, sel := range selectedOnTarget {
				if sel == pID {
					inUse = true
					break
				}
			}
			if inUse {
				mu.Unlock()
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(protocol.ErrorEnvelope{Error: protocol.APIError{Code: protocol.CodeCorePackageSelected, Message: "selected"}})
				return
			}
			if pID == strings.Repeat("e", 64) {
				mu.Unlock()
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(protocol.ErrorEnvelope{Error: protocol.APIError{Code: protocol.CodeCorePackageInUse, Message: "in use"}})
				return
			}
			if _, ok := installedOnTarget[pID]; !ok {
				mu.Unlock()
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(protocol.ErrorEnvelope{Error: protocol.APIError{Code: protocol.CodeCorePackageNotFound, Message: "missing"}})
				return
			}
			delete(installedOnTarget, pID)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/core-packages/prune":
			mu.Lock()
			var pruned []string
			for id := range installedOnTarget {
				isSel := false
				for _, sel := range selectedOnTarget {
					if sel == id {
						isSel = true
						break
					}
				}
				if !isSel {
					delete(installedOnTarget, id)
					pruned = append(pruned, id)
				}
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(protocol.KitCorePruneResult{RemovedPackageIDs: pruned})
		default:
			http.NotFound(w, r)
		}
	}))
	defer targetSrv.Close()

	targetURL, err := url.Parse(targetSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	tc := targetclient.NewClient(targetURL, "token", targetSrv.Client())
	s := newService(Config{
		RequestTimeout: time.Second,
		UploadTimeout:  5 * time.Second,
		Targets:        []TargetConfig{{Name: "kit", Enabled: true, Address: targetSrv.URL}},
		SelectedTarget: "kit",
	}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, tc)
	s.corePackages = packages

	caps, err := s.TargetCapabilities(ctx)
	if err != nil || !reflect.DeepEqual(caps, wantCaps) {
		t.Fatalf("TargetCapabilities = %+v, err=%v", caps, err)
	}

	sel1, err := s.SelectTargetCorePackage(ctx, coreID, pkgID)
	if err != nil || sel1.CoreID != coreID || sel1.PackageID != pkgID {
		t.Fatalf("SelectTargetCorePackage(1) = %+v, err=%v", sel1, err)
	}
	// Repeating the same selection is an idempotent no-op.
	selAgain, err := s.SelectTargetCorePackage(ctx, coreID, pkgID)
	if err != nil || selAgain.PackageID != pkgID {
		t.Fatalf("SelectTargetCorePackage(idempotent) = %+v, err=%v", selAgain, err)
	}
	// Upgrading to pkgID2 sends expected_package_id == pkgID.
	sel2, err := s.SelectTargetCorePackage(ctx, coreID, pkgID2)
	if err != nil || sel2.PackageID != pkgID2 {
		t.Fatalf("SelectTargetCorePackage(2) = %+v, err=%v", sel2, err)
	}
	gotSels, err := s.TargetCoreSelections(ctx)
	if err != nil || len(gotSels) != 1 || gotSels[0].PackageID != pkgID2 {
		t.Fatalf("TargetCoreSelections = %+v, err=%v", gotSels, err)
	}
	inv, err := s.TargetCorePackages(ctx)
	if err != nil || len(inv.Packages) != 2 || len(inv.Selections) != 1 {
		t.Fatalf("TargetCorePackages = %+v, err=%v", inv, err)
	}

	// Removing a still-selected package fails with CORE_PACKAGE_SELECTED; pruning removes only unselected pkgID.
	err = s.RemoveTargetCorePackage(ctx, pkgID2)
	var apiErr *protocol.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != protocol.CodeCorePackageSelected {
		t.Fatalf("expected CORE_PACKAGE_SELECTED removing selected package, got %v", err)
	}
	pruned, err := s.PruneTargetCorePackages(ctx)
	if err != nil || len(pruned.RemovedPackageIDs) != 1 || pruned.RemovedPackageIDs[0] != pkgID {
		t.Fatalf("PruneTargetCorePackages = %+v, err=%v", pruned, err)
	}

	// Missing, running, and conflicted core-package errors preserve their protocol codes.
	for _, tc := range []struct {
		name string
		call func() error
		want protocol.ErrorCode
	}{
		{
			name: "missing",
			call: func() error { return s.RemoveTargetCorePackage(ctx, strings.Repeat("f", 64)) },
			want: protocol.CodeCorePackageNotFound,
		},
		{
			name: "in-use",
			call: func() error { return s.RemoveTargetCorePackage(ctx, strings.Repeat("e", 64)) },
			want: protocol.CodeCorePackageInUse,
		},
		{
			name: "selection-conflict",
			call: func() error { _, err := s.DeselectTargetCorePackage(ctx, coreID, strings.Repeat("f", 64)); return err },
			want: protocol.CodeCoreSelectionConflict,
		},
	} {
		err := tc.call()
		var got *protocol.APIError
		if !errors.As(err, &got) || got.Code != tc.want {
			t.Fatalf("%s error = %v, want code %s", tc.name, err, tc.want)
		}
	}

	// Deselect with matching expectedPackageID allows RemoveTargetCorePackage(pkgID2).
	if _, err := s.DeselectTargetCorePackage(ctx, "Bad Core!", pkgID2); err == nil {
		t.Fatal("expected invalid coreID error")
	}
	if err := s.RemoveTargetCorePackage(ctx, "not-a-digest"); err == nil {
		t.Fatal("expected invalid packageID error")
	}
	desel, err := s.DeselectTargetCorePackage(ctx, coreID, pkgID2)
	if err != nil || !desel.Removed {
		t.Fatalf("DeselectTargetCorePackage = %+v, err=%v", desel, err)
	}
	if err := s.RemoveTargetCorePackage(ctx, pkgID2); err != nil {
		t.Fatalf("RemoveTargetCorePackage(pkgID2): %v", err)
	}
	invAfter, err := s.TargetCorePackages(ctx)
	if err != nil || len(invAfter.Packages) != 0 || len(invAfter.Selections) != 0 {
		t.Fatalf("TargetCorePackages after remove = %+v, err=%v", invAfter, err)
	}
}

func TestTargetReadHoldsLifecycleThroughRPC(t *testing.T) {
	inRPC := make(chan struct{})
	releaseRPC := make(chan struct{})
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/health":
			_ = json.NewEncoder(w).Encode(protocol.Health{Ready: true, APIVersion: "v1", AgentVersion: "test"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/capabilities":
			close(inRPC)
			<-releaseRPC
			_ = json.NewEncoder(w).Encode(protocol.TargetCapabilities{
				Platform:            "de10_nano",
				ProgrammingProfiles: []string{"fes-gp-v1"},
				ABIs:                []protocol.RuntimeABI{},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer targetSrv.Close()

	targetURL, err := url.Parse(targetSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	tc := targetclient.NewClient(targetURL, "token", targetSrv.Client())
	root := t.TempDir()
	store, err := catalog.OpenContext(context.Background(), filepath.Join(root, "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	s := newService(Config{
		RequestTimeout: 5 * time.Second,
		Targets:        []TargetConfig{{Name: "kit", Enabled: true, Address: targetSrv.URL}},
		SelectedTarget: "kit",
	}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, tc)

	errCh := make(chan error, 1)
	go func() {
		_, err := s.TargetCapabilities(context.Background())
		errCh <- err
	}()

	<-inRPC
	probeCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if rel, err := s.acquireLifecycle(probeCtx); err == nil {
		rel()
		close(releaseRPC)
		t.Fatal("expected acquireLifecycle to block while TargetCapabilities RPC is in flight")
	}

	close(releaseRPC)
	if err := <-errCh; err != nil {
		t.Fatalf("TargetCapabilities: %v", err)
	}
	rel, err := s.acquireLifecycle(context.Background())
	if err != nil {
		t.Fatalf("expected acquireLifecycle to succeed after TargetCapabilities returned, got %v", err)
	}
	rel()
}
