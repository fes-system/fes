// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

type ndsRemoteInputStub struct {
	lastAttach RemoteInputSpec
}

func (s *ndsRemoteInputStub) Attach(_ context.Context, spec RemoteInputSpec) (*LocalKeyboardBinding, error) {
	s.lastAttach = spec
	return nil, nil
}
func (s *ndsRemoteInputStub) GrantLocalKeyboard(context.Context, uint64, LocalKeyboardBinding) error {
	return nil
}
func (s *ndsRemoteInputStub) Detach(context.Context, uint64) error { return nil }
func (s *ndsRemoteInputStub) ValidateStream(uint64) error          { return nil }
func (s *ndsRemoteInputStub) ServeStream(context.Context, uint64, net.Conn, *bufio.Reader) error {
	return nil
}

func TestNDSCardStagingAndTouchAttach(t *testing.T) {
	ctx := context.Background()
	card := bytes.Repeat([]byte{0x55}, 512)
	sum := sha256.Sum256(card)
	sha := hex.EncodeToString(sum[:])

	stub, pkgID, _ := newLibraryPersistenceTestStub()
	ndsCoreID := protocol.NDSCore
	stub.activeStatus.ObservedCore = &ndsCoreID
	stub.activeStatus.CorePackage.CoreID = ndsCoreID
	stub.activeStatus.CorePackage.ABI = protocol.RuntimeContract{ID: "fes.computer", Major: 1, Minor: 0}
	srv := httptest.NewServer(newDevMux(http.NotFoundHandler(), stub, stub, nil, false, "secret", false, 0))
	defer srv.Close()

	// Stage 512B card with X-FogCast-Image-Role: nds succeeds.
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/library/disk-images", bytes.NewReader(card))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(protocol.DiskImageHeader, sha)
	req.Header.Set(protocol.ImageRoleHeader, string(protocol.NDSPlatform))
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stage nds card status=%d want 200", resp.StatusCode)
	}

	// Bad role rejected with 400.
	badReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/library/disk-images", bytes.NewReader(card))
	badReq.Header.Set("Authorization", "Bearer secret")
	badReq.Header.Set("Content-Type", "application/octet-stream")
	badReq.Header.Set(protocol.DiskImageHeader, sha)
	badReq.Header.Set(protocol.ImageRoleHeader, "unknown")
	badResp, err := srv.Client().Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("stage bad role status=%d want 400", badResp.StatusCode)
	}

	// X-FogCast-NDS-Card header round-trips through targetclient.
	u, _ := url.Parse(srv.URL)
	client := targetclient.NewClient(u, "secret", srv.Client())
	if _, err := client.LoadLibraryMachineCore(ctx, 5, strings.NewReader("fcore"), pkgID, protocol.LibraryMachineBinding{
		GameID:  "mkds",
		NDSCard: &protocol.NDSCard{SHA256: sha, SaveBytes: 262144},
	}); err != nil {
		t.Fatalf("LoadLibraryMachineCore(nds): %v", err)
	}
	if stub.lastMachine.NDSCard == nil || stub.lastMachine.NDSCard.SHA256 != sha || stub.lastMachine.NDSCard.SaveBytes != 262144 {
		t.Fatalf("NDSCard header mismatch: %+v", stub.lastMachine)
	}

	// /v1/input/attach accepts optional nds_touch binding.
	riStub := &ndsRemoteInputStub{}
	riSrv := httptest.NewServer(newRemoteInputMux(http.NotFoundHandler(), riStub, false, "secret", false))
	defer riSrv.Close()
	body := `{"session":9,"token":"` + strings.Repeat("11", 16) + `","core":"fes.nds","nds_touch":{"kind":"described","runtime_instance":"` + strings.Repeat("b", 32) + `","package_id":"` + pkgID + `","generation":3}}`
	aReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, riSrv.URL+"/v1/input/attach", strings.NewReader(body))
	aReq.Header.Set("Authorization", "Bearer secret")
	aReq.Header.Set("Content-Type", "application/json")
	aResp, err := riSrv.Client().Do(aReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = aResp.Body.Close()
	if aResp.StatusCode != http.StatusOK {
		t.Fatalf("attach nds_touch status=%d want 200", aResp.StatusCode)
	}
	if riStub.lastAttach.NDSTouch == nil || riStub.lastAttach.NDSTouch.Generation != 3 || riStub.lastAttach.NDSTouch.PackageID != pkgID {
		t.Fatalf("NDSTouch not forwarded: %+v", riStub.lastAttach.NDSTouch)
	}
}
