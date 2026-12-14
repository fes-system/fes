// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/prshell"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeHdmiPrShellCtrl struct {
	mu        sync.Mutex
	activePkg string
	status    protocol.HdmiPrShellStatus
	calls     []protocol.HdmiPrShellRequest
	replyErr  *protocol.APIError
}

func (f *fakeHdmiPrShellCtrl) HdmiPrShell(_ context.Context, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, *protocol.APIError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req)
	if f.replyErr != nil {
		return f.status, f.replyErr
	}
	return f.status, nil
}

func (f *fakeHdmiPrShellCtrl) ActiveHdmiPrShellPackageID() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.activePkg
}

type fakeHdmiPrShellStore struct {
	mu      sync.Mutex
	inv     protocol.KitHdmiPrShellInventory
	created bool
	info    protocol.HdmiPrShellBundleInfo
	listErr error
	instErr error
	selErr  error
	delErr  error
}

func (s *fakeHdmiPrShellStore) List(context.Context) (protocol.KitHdmiPrShellInventory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inv, s.listErr
}

func (s *fakeHdmiPrShellStore) Install(_ context.Context, length int64, r io.Reader) (protocol.HdmiPrShellBundleInfo, bool, error) {
	data, err := io.ReadAll(r)
	if err != nil || int64(len(data)) != length {
		return protocol.HdmiPrShellBundleInfo{}, false, prshell.ErrInvalidBundle
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info, s.created, s.instErr
}

func (s *fakeHdmiPrShellStore) Select(_ context.Context, packageID string) (protocol.HdmiPrShellBundleInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.selErr != nil {
		return protocol.HdmiPrShellBundleInfo{}, s.selErr
	}
	s.inv.SelectedPackageID = packageID
	return s.info, nil
}

func (s *fakeHdmiPrShellStore) Remove(_ context.Context, _, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.delErr
}

func TestHdmiPrShellHTTPAuthReadOnlyAndSessionRoutes(t *testing.T) {
	pkgID := strings.Repeat("a", 64)
	ctrl := &fakeHdmiPrShellCtrl{
		activePkg: pkgID,
		status: protocol.HdmiPrShellStatus{
			Supported:     true,
			Active:        true,
			ScanoutActive: true,
			PackageID:     pkgID,
			ActivePersona: "idle",
			Personas:      []string{"idle", "zx81", "486sx"},
		},
	}
	store := &fakeHdmiPrShellStore{
		created: true,
		info:    protocol.HdmiPrShellBundleInfo{PackageID: pkgID, Personas: []string{"idle", "zx81", "486sx"}},
		inv:     protocol.KitHdmiPrShellInventory{SelectedPackageID: pkgID},
	}

	mux := newHdmiPrShellMux(http.NotFoundHandler(), ctrl, store, false, "secret-token", false)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Unauthenticated request rejected with 401.
	resp, err := http.Get(srv.URL + "/v1/session/hdmi-pr-shell")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET status=%d, want 401", resp.StatusCode)
	}

	doReq := func(method, path, ct string, body []byte) *http.Response {
		req, err := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer secret-token")
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// GET status succeeds.
	r := doReq(http.MethodGet, "/v1/session/hdmi-pr-shell", "", nil)
	var st protocol.HdmiPrShellStatus
	if err := json.NewDecoder(r.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK || !st.Supported || st.ActivePersona != "idle" {
		t.Fatalf("GET status=%d body=%+v", r.StatusCode, st)
	}

	// POST action=status or invalid action returns 400.
	for _, body := range []string{`{"action":"status"}`, `{"action":"bogus"}`, `{"action":"switch","persona":"zx81","unknown":1}`} {
		r := doReq(http.MethodPost, "/v1/session/hdmi-pr-shell", "application/json", []byte(body))
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("POST %s status=%d, want 400", body, r.StatusCode)
		}
	}

	// Valid POST switch succeeds.
	r = doReq(http.MethodPost, "/v1/session/hdmi-pr-shell", "application/json", []byte(`{"action":"switch","persona":"486sx","requires_hps_window":true}`))
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST switch status=%d, want 200", r.StatusCode)
	}
	if len(ctrl.calls) < 2 || ctrl.calls[len(ctrl.calls)-1].Persona != "486sx" || !ctrl.calls[len(ctrl.calls)-1].RequiresHpsWindow {
		t.Fatalf("unexpected controller call log: %+v", ctrl.calls)
	}

	// Store upload 201 + wrong content-type 400.
	rBadCT := doReq(http.MethodPost, "/v1/hdmi-pr-shells", "application/json", []byte("abc"))
	rBadCT.Body.Close()
	if rBadCT.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST install wrong CT status=%d, want 400", rBadCT.StatusCode)
	}
	rUp := doReq(http.MethodPost, "/v1/hdmi-pr-shells", "application/octet-stream", []byte("archive-bytes"))
	rUp.Body.Close()
	if rUp.StatusCode != http.StatusCreated {
		t.Fatalf("POST install status=%d, want 201", rUp.StatusCode)
	}

	// Store list 200, select 200.
	rList := doReq(http.MethodGet, "/v1/hdmi-pr-shells", "", nil)
	rList.Body.Close()
	if rList.StatusCode != http.StatusOK {
		t.Fatalf("GET list status=%d, want 200", rList.StatusCode)
	}
	rSel := doReq(http.MethodPut, "/v1/hdmi-pr-shells/selection", "application/json", []byte(`{"package_id":"`+pkgID+`"}`))
	rSel.Body.Close()
	if rSel.StatusCode != http.StatusOK {
		t.Fatalf("PUT select status=%d, want 200", rSel.StatusCode)
	}

	// Delete error mapping: selected -> 409, in-use -> 409, not-found -> 404, ok -> 204.
	store.delErr = prshell.ErrBundleSelected
	rDelSel := doReq(http.MethodDelete, "/v1/hdmi-pr-shells/"+pkgID, "", nil)
	rDelSel.Body.Close()
	if rDelSel.StatusCode != http.StatusConflict {
		t.Fatalf("DELETE selected status=%d, want 409", rDelSel.StatusCode)
	}
	store.delErr = prshell.ErrBundleInUse
	rDelUse := doReq(http.MethodDelete, "/v1/hdmi-pr-shells/"+pkgID, "", nil)
	rDelUse.Body.Close()
	if rDelUse.StatusCode != http.StatusConflict {
		t.Fatalf("DELETE in-use status=%d, want 409", rDelUse.StatusCode)
	}
	store.delErr = prshell.ErrBundleNotFound
	rDelNF := doReq(http.MethodDelete, "/v1/hdmi-pr-shells/"+pkgID, "", nil)
	rDelNF.Body.Close()
	if rDelNF.StatusCode != http.StatusNotFound {
		t.Fatalf("DELETE not-found status=%d, want 404", rDelNF.StatusCode)
	}
	store.delErr = nil
	rDelOK := doReq(http.MethodDelete, "/v1/hdmi-pr-shells/"+pkgID, "", nil)
	rDelOK.Body.Close()
	if rDelOK.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE ok status=%d, want 204", rDelOK.StatusCode)
	}

	// Read-only disables mutations while preserving GET.
	roMux := newHdmiPrShellMux(http.NotFoundHandler(), ctrl, store, true, "secret-token", false)
	roSrv := httptest.NewServer(roMux)
	defer roSrv.Close()
	reqRO, _ := http.NewRequest(http.MethodPost, roSrv.URL+"/v1/session/hdmi-pr-shell", strings.NewReader(`{"action":"stop_to_idle"}`))
	reqRO.Header.Set("Authorization", "Bearer secret-token")
	reqRO.Header.Set("Content-Type", "application/json")
	resRO, err := http.DefaultClient.Do(reqRO)
	if err != nil {
		t.Fatal(err)
	}
	resRO.Body.Close()
	if resRO.StatusCode != http.StatusMethodNotAllowed && resRO.StatusCode != http.StatusNotFound {
		t.Fatalf("read-only POST status=%d, want 404 or 405", resRO.StatusCode)
	}
}
