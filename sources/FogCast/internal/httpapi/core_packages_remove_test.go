package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/internal/kitpackages"
	"github.com/fes-system/fes/sources/software/protocol"
)

func buildHTTPRemoveFixture(t *testing.T, coreID, version string, payload []byte) ([]byte, corepackage.Inspection) {
	t.Helper()
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	recipeSum := sha256.Sum256([]byte(coreID + ":" + version))
	desc := corepackage.Descriptor{
		Format: 2,
		Core: corepackage.Core{
			ID:          coreID,
			Name:        coreID,
			Description: "httpapi removal test",
			Version:     version,
		},
		Target: corepackage.Target{
			Platform:           "de10_nano",
			Device:             "5CSEBA6U23I7",
			ProgrammingProfile: "fes-gp-v1",
		},
		Payload: corepackage.Payload{File: "core.rbf", Size: int64(len(payload)), SHA256: hexSum},
		ABI:     corepackage.Contract{ID: "fes.application", Major: 1, Minor: 0},
		Interfaces: []corepackage.Interface{
			{ID: "fes.gamepad", Major: 1, Minor: 0, Required: true},
		},
		Build: corepackage.Build{
			ID:           hexSum[:32],
			Repository:   "https://github.com/DeanoC/fes",
			Revision:     "0123456789abcdef0123456789abcdef01234567",
			RecipeSHA256: hex.EncodeToString(recipeSum[:]),
			Toolchain:    "test-toolchain",
		},
	}
	archive, ins, err := corepackage.BuildFormat2Archive(desc, payload)
	if err != nil {
		t.Fatal(err)
	}
	return archive, ins
}

func TestCorePackageDeselectRemoveAndPruneRoutes(t *testing.T) {
	store, err := kitpackages.New(durableHTTPStoreRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a1, ins1 := buildHTTPRemoveFixture(t, "fes.pong", "1.0.0", []byte("pong-1"))
	a2, ins2 := buildHTTPRemoveFixture(t, "fes.pong", "2.0.0", []byte("pong-2"))
	if _, _, err := store.Install(ctx, int64(len(a1)), bytes.NewReader(a1)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Install(ctx, int64(len(a2)), bytes.NewReader(a2)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Select(ctx, "fes.pong", "", ins1.PackageID); err != nil {
		t.Fatal(err)
	}

	controller := &fakeController{
		status: protocol.Status{
			State:       protocol.StateActive,
			CorePackage: &protocol.CorePackageStatus{PackageID: ins2.PackageID},
		},
	}
	inspect := func(_ context.Context, _ int64, _ io.Reader) (protocol.CoreInspection, *protocol.APIError) {
		return protocol.CoreInspection{}, nil
	}
	server := httptest.NewServer(httpapi.New(controller, "test-token", "test", discardLogger(),
		httpapi.WithKitLease(kitlease.New(time.Minute, nil)),
		httpapi.WithCorePackages(store, inspect)))
	defer server.Close()

	// Removing selected package (ins1) returns 409 CORE_PACKAGE_SELECTED.
	status, data := corePackageRequest(t, server, http.MethodDelete, "/v1/core-packages/"+ins1.PackageID, "", "test-token", nil)
	if status != http.StatusConflict || !strings.Contains(string(data), string(protocol.CodeCorePackageSelected)) {
		t.Fatalf("delete selected = %d %s", status, data)
	}

	// Removing currently active package (ins2) returns 409 CORE_PACKAGE_IN_USE.
	status, data = corePackageRequest(t, server, http.MethodDelete, "/v1/core-packages/"+ins2.PackageID, "", "test-token", nil)
	if status != http.StatusConflict || !strings.Contains(string(data), string(protocol.CodeCorePackageInUse)) {
		t.Fatalf("delete in-use = %d %s", status, data)
	}

	// Deselect with wrong expected ID returns 409 CORE_SELECTION_CONFLICT.
	badDeselect, _ := json.Marshal(protocol.KitCoreDeselectRequest{ExpectedPackageID: ins2.PackageID})
	status, data = corePackageRequest(t, server, http.MethodDelete, "/v1/core-selections/fes.pong", "application/json", "test-token", badDeselect)
	if status != http.StatusConflict || !strings.Contains(string(data), string(protocol.CodeCoreSelectionConflict)) {
		t.Fatalf("deselect conflict = %d %s", status, data)
	}

	// Deselect with matching expected ID returns 200 Removed=true.
	goodDeselect, _ := json.Marshal(protocol.KitCoreDeselectRequest{ExpectedPackageID: ins1.PackageID})
	status, data = corePackageRequest(t, server, http.MethodDelete, "/v1/core-selections/fes.pong", "application/json", "test-token", goodDeselect)
	if status != http.StatusOK {
		t.Fatalf("deselect = %d %s", status, data)
	}
	var deselectRes protocol.KitCoreDeselectResult
	if err := json.Unmarshal(data, &deselectRes); err != nil || !deselectRes.Removed || deselectRes.CoreID != "fes.pong" {
		t.Fatalf("deselect body = %+v %v", deselectRes, err)
	}

	// Prune keeps protected ins2 and deletes unselected ins1.
	status, data = corePackageRequest(t, server, http.MethodPost, "/v1/core-packages/prune", "", "test-token", nil)
	if status != http.StatusOK {
		t.Fatalf("prune = %d %s", status, data)
	}
	var pruneRes protocol.KitCorePruneResult
	if err := json.Unmarshal(data, &pruneRes); err != nil || !reflect.DeepEqual(pruneRes.RemovedPackageIDs, []string{ins1.PackageID}) {
		t.Fatalf("prune body = %+v %v", pruneRes, err)
	}

	// Clear active core, then DELETE /v1/core-packages/{ins2} succeeds with 204.
	controller.status.CorePackage = nil
	status, data = corePackageRequest(t, server, http.MethodDelete, "/v1/core-packages/"+ins2.PackageID, "", "test-token", nil)
	if status != http.StatusNoContent || len(data) != 0 {
		t.Fatalf("delete = %d %q", status, data)
	}
}
