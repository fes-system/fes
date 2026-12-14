package hostclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestHostClientVideoPartsAndTargetSelectionEndpoints(t *testing.T) {
	pkgID := strings.Repeat("d", 64)
	wantCaps := protocol.TargetCapabilities{
		Platform:            "de25_nano",
		ProgrammingProfiles: []string{"de25-linux-menu-v1"},
		ABIs:                []protocol.RuntimeABI{{ID: "fes.application", Major: 1, Minor: 0}},
	}
	wantSelections := []protocol.KitCoreSelection{{CoreID: "fes.coleco", PackageID: pkgID}}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/core-packages/with-video-parts":
			mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mt != "multipart/form-data" {
				t.Fatalf("Content-Type = %q", r.Header.Get("Content-Type"))
			}
			mr := multipart.NewReader(r.Body, params["boundary"])
			gotFields := map[string]string{}
			for {
				p, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				b, _ := io.ReadAll(p)
				gotFields[p.FormName()] = string(b)
				_ = p.Close()
			}
			if gotFields["core"] != "core-bytes" || gotFields["video_part:direct"] != "direct-bytes" {
				t.Fatalf("unexpected multipart fields: %+v", gotFields)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(corepackage.Inspection{
				PackageID:  pkgID,
				Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: "fes.coleco"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/target/capabilities":
			_ = json.NewEncoder(w).Encode(wantCaps)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/target/core-packages":
			_ = json.NewEncoder(w).Encode(protocol.KitCorePackages{
				Packages:   []corepackage.Inspection{{PackageID: pkgID, Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: "fes.coleco"}}}},
				Selections: wantSelections,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/target/core-selections":
			_ = json.NewEncoder(w).Encode(map[string]any{"selections": wantSelections})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/target/core-selections/fes.coleco":
			var req map[string]string
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req["package_id"] != pkgID {
				t.Fatalf("unexpected package_id %q", req["package_id"])
			}
			_ = json.NewEncoder(w).Encode(protocol.KitCoreSelection{CoreID: "fes.coleco", PackageID: pkgID})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/target/core-selections/fes.coleco":
			var req protocol.KitCoreDeselectRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.ExpectedPackageID != pkgID {
				t.Fatalf("unexpected expected_package_id %q", req.ExpectedPackageID)
			}
			_ = json.NewEncoder(w).Encode(protocol.KitCoreDeselectResult{CoreID: "fes.coleco", Removed: true})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/target/core-packages/"+pkgID:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/target/core-packages/"+strings.Repeat("e", 64):
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]string{
					"code":    string(protocol.CodeCorePackageInUse),
					"message": "core package is currently in use",
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/target/core-packages/prune":
			_ = json.NewEncoder(w).Encode(protocol.KitCorePruneResult{RemovedPackageIDs: []string{pkgID}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, srv.Client())
	ctx := context.Background()

	ins, err := c.ImportCorePackageWithVideoParts(ctx, []byte("core-bytes"), []CoreVideoPartArchive{{Profile: "direct", Archive: []byte("direct-bytes")}})
	if err != nil || ins.PackageID != pkgID {
		t.Fatalf("ImportCorePackageWithVideoParts = %+v, err=%v", ins, err)
	}
	caps, err := c.TargetCapabilities(ctx)
	if err != nil || !reflect.DeepEqual(caps, wantCaps) {
		t.Fatalf("TargetCapabilities = %+v, err=%v", caps, err)
	}
	sels, err := c.TargetCoreSelections(ctx)
	if err != nil || !reflect.DeepEqual(sels, wantSelections) {
		t.Fatalf("TargetCoreSelections = %+v, err=%v", sels, err)
	}
	inv, err := c.TargetCorePackages(ctx)
	if err != nil || len(inv.Packages) != 1 || inv.Packages[0].PackageID != pkgID || !reflect.DeepEqual(inv.Selections, wantSelections) {
		t.Fatalf("TargetCorePackages = %+v, err=%v", inv, err)
	}
	sel, err := c.SelectTargetCorePackage(ctx, "fes.coleco", pkgID)
	if err != nil || sel.CoreID != "fes.coleco" || sel.PackageID != pkgID {
		t.Fatalf("SelectTargetCorePackage = %+v, err=%v", sel, err)
	}
	desel, err := c.DeselectTargetCorePackage(ctx, "fes.coleco", pkgID)
	if err != nil || desel.CoreID != "fes.coleco" || !desel.Removed {
		t.Fatalf("DeselectTargetCorePackage = %+v, err=%v", desel, err)
	}
	if err := c.RemoveTargetCorePackage(ctx, pkgID); err != nil {
		t.Fatalf("RemoveTargetCorePackage: %v", err)
	}
	inUseErr := c.RemoveTargetCorePackage(ctx, strings.Repeat("e", 64))
	var httpErr *HTTPStatusError
	if !errors.As(inUseErr, &httpErr) || httpErr.Code != string(protocol.CodeCorePackageInUse) {
		t.Fatalf("expected HTTPStatusError Code=%s, got %v", protocol.CodeCorePackageInUse, inUseErr)
	}
	pruned, err := c.PruneTargetCorePackages(ctx)
	if err != nil || len(pruned.RemovedPackageIDs) != 1 || pruned.RemovedPackageIDs[0] != pkgID {
		t.Fatalf("PruneTargetCorePackages = %+v, err=%v", pruned, err)
	}
}
