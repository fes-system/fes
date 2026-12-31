// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func TestModel3ImageHeaderRoundTrip(t *testing.T) {
	ctx := context.Background()
	stub, pkgID, _ := newLibraryPersistenceTestStub()
	model3CoreID := protocol.Model3Core
	stub.activeStatus.ObservedCore = &model3CoreID
	stub.activeStatus.CorePackage.CoreID = model3CoreID
	stub.activeStatus.CorePackage.ABI = protocol.RuntimeContract{ID: "fes.computer", Major: 1, Minor: 0}

	srv := httptest.NewServer(newDevMux(http.NotFoundHandler(), stub, stub, nil, false, "secret", false, 0))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	client := targetclient.NewClient(u, "secret", srv.Client())

	sha := strings.Repeat("a", 64)
	if _, err := client.LoadLibraryMachineCore(ctx, 5, strings.NewReader("fcore"), pkgID, protocol.LibraryMachineBinding{
		GameID:      "vf3",
		Model3Image: sha,
	}); err != nil {
		t.Fatalf("LoadLibraryMachineCore(model3): %v", err)
	}
	if stub.lastMachine.GameID != "vf3" || stub.lastMachine.Model3Image != sha {
		t.Fatalf("Model 3 header mismatch: %+v", stub.lastMachine)
	}
}
