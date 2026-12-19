// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/serial"
	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
	"github.com/fes-system/fes/sources/software/targethttp"
)

type memSnapshotStore struct {
	mu        sync.Mutex
	relDir    string
	manifest  []byte
	artifacts map[string][]byte
	calls     int
}

func (s *memSnapshotStore) WriteSnapshot(_ context.Context, relDir string, manifest []byte, artifacts map[string][]byte) (string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.relDir = relDir
	s.manifest = bytes.Clone(manifest)
	s.artifacts = make(map[string][]byte, len(artifacts))
	for k, v := range artifacts {
		s.artifacts[k] = bytes.Clone(v)
	}
	dir := "/media/fat/fogcast/evidence/" + relDir
	return dir, dir + "/manifest.json", nil
}

type fakeConsoleLog struct {
	text      string
	truncated bool
}

func (f fakeConsoleLog) Snapshot(since uint64, maxBytes int) serial.LogSnapshot {
	return serial.LogSnapshot{StartOffset: since, NextOffset: since + uint64(len(f.text)), Data: []byte(f.text), Truncated: f.truncated}
}

func (f fakeConsoleLog) Tail(int) serial.LogSnapshot {
	return serial.LogSnapshot{StartOffset: 0, NextOffset: uint64(len(f.text)), Data: []byte(f.text), Truncated: f.truncated}
}

func (f fakeConsoleLog) Stats() (uint64, int, int, uint64) {
	return uint64(len(f.text)), len(f.text), 4096, 0
}

func randHex32(t *testing.T) string {
	t.Helper()
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b[:])
}

func decodeErrorCode(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	var env protocol.ErrorEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	return string(env.Error.Code)
}

func TestKitControlLeaseTakeoverMaintenanceRebootAndDiag(t *testing.T) {
	const bearer = "kit-test-bearer"
	ctrl := NewStateController(StateControllerConfig{Board: "de25nano", Address: "192.0.2.10/24", BootID: "boot-1"})
	store := &memSnapshotStore{}
	diag := NewFlightRecorder(FlightRecorderConfig{
		Store:       store,
		ConsoleLog:  fakeConsoleLog{text: "FES_NATIVE_AGENT_READY\n", truncated: false},
		Diagnostics: func() any { return map[string]any{"board": "de25nano", "ok": true} },
	})
	var cleanups atomic.Int32
	leaseMgr := NewKitLeaseManager(KitLeaseManagerConfig{
		TTL:            2 * time.Second,
		CleanupTimeout: time.Second,
		BootID:         "boot-1",
		Events:         diag,
		Cleanup: func(context.Context) error {
			cleanups.Add(1)
			ctrl.SetState(protocol.StateIdle, "")
			return nil
		},
	})
	defer leaseMgr.Close()

	var reboots atomic.Int32
	rebooted := make(chan struct{}, 2)
	inner, err := targethttp.New(targethttp.Config{
		Controller: ctrl,
		Token:      bearer,
		KitLease:   leaseMgr,
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := newKitControlMux(inner, ctrl, leaseMgr, diag, func() {
		reboots.Add(1)
		rebooted <- struct{}{}
	}, false, bearer, false)
	srv := httptest.NewServer(handler)
	defer srv.Close()

	do := func(method, path, leaseTok, body string) *http.Response {
		t.Helper()
		var rdr *strings.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		} else {
			rdr = strings.NewReader("")
		}
		req, err := http.NewRequest(method, srv.URL+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+bearer)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if leaseTok != "" {
			req.Header.Set(KitLeaseHeader, leaseTok)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	// 1. Initial unleased state: guarded mutations are rejected (403 KIT_LEASE_REQUIRED)
	// even with no lease held or a bogus token.
	if resp := do(http.MethodPost, "/v1/stop", "", ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unleased /v1/stop = %d, want 403", resp.StatusCode)
	} else if code := decodeErrorCode(t, resp); code != "KIT_LEASE_REQUIRED" {
		t.Fatalf("unleased code = %q, want KIT_LEASE_REQUIRED", code)
	}
	if resp := do(http.MethodPost, "/v1/stop", "bogus-token", ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bogus token /v1/stop = %d, want 403", resp.StatusCode)
	} else if code := decodeErrorCode(t, resp); code != "KIT_LEASE_REQUIRED" {
		t.Fatalf("bogus token code = %q, want KIT_LEASE_REQUIRED", code)
	}

	// 2. Claim, idempotent retry, mismatch rejection, and exclusive guard.
	reqID := randHex32(t)
	claimBody := `{"request_id":"` + reqID + `","owner":"fogcast@host","purpose":"test"}`
	resp := do(http.MethodPost, "/v1/kit/claim", "", claimBody)
	var grant kitlease.Grant
	if err := json.NewDecoder(resp.Body).Decode(&grant); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || grant.Status.State != "held" || grant.Token == "" {
		t.Fatalf("claim = %d %+v", resp.StatusCode, grant)
	}

	// Idempotent retry returns same grant.
	resp = do(http.MethodPost, "/v1/kit/claim", "", claimBody)
	var grant2 kitlease.Grant
	if err := json.NewDecoder(resp.Body).Decode(&grant2); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || grant2.Token != grant.Token {
		t.Fatalf("idempotent claim = %d token match=%v", resp.StatusCode, grant2.Token == grant.Token)
	}

	// Same request_id with different owner/purpose -> 400 KIT_LEASE_INVALID.
	badClaim := `{"request_id":"` + reqID + `","owner":"other@host","purpose":"test"}`
	if resp := do(http.MethodPost, "/v1/kit/claim", "", badClaim); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("mismatched claim = %d, want 400", resp.StatusCode)
	} else if code := decodeErrorCode(t, resp); code != "KIT_LEASE_INVALID" {
		t.Fatalf("mismatched claim code = %q", code)
	}

	// Missing or wrong token while held -> 403 KIT_LEASE_REQUIRED.
	if resp := do(http.MethodPost, "/v1/stop", "", ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("held missing token /v1/stop = %d, want 403", resp.StatusCode)
	} else if code := decodeErrorCode(t, resp); code != "KIT_LEASE_REQUIRED" {
		t.Fatalf("held missing token code = %q", code)
	}
	if resp := do(http.MethodPost, "/v1/stop", grant.Token, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("held valid token /v1/stop = %d, want 200", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}

	// Renew succeeds with matching token.
	if resp := do(http.MethodPost, "/v1/kit/renew", grant.Token, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("renew = %d, want 200", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}

	// 3. Diagnostics events & limit validation.
	if resp := do(http.MethodGet, "/v1/kit/debug/events?limit=0", "", ""); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("limit=0 status = %d, want 400", resp.StatusCode)
	} else if code := decodeErrorCode(t, resp); code != "DIAGNOSTIC_LIMIT_INVALID" {
		t.Fatalf("limit=0 code = %q", code)
	}
	if resp := do(http.MethodGet, "/v1/kit/debug/events?limit=99999", "", ""); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("limit=99999 status = %d, want 400", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}
	resp = do(http.MethodGet, "/v1/kit/debug/events?limit=10", "", "")
	var evResp struct {
		Events []FlightEvent `json:"events"`
		Count  int           `json:"count"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&evResp); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || evResp.Count < 3 || evResp.Count != len(evResp.Events) {
		t.Fatalf("events = %d count=%d len=%d", resp.StatusCode, evResp.Count, len(evResp.Events))
	}

	// 4. Snapshot-before-reboot validation & persistence.
	if resp := do(http.MethodPost, "/v1/kit/debug/snapshot-before-reboot", grant.Token, `{"run_id":"run-1","lease_gen":"stale"}`); resp.StatusCode != http.StatusConflict {
		t.Fatalf("stale snapshot = %d, want 409", resp.StatusCode)
	} else if code := decodeErrorCode(t, resp); code != "KIT_LEASE_GENERATION_MISMATCH" {
		t.Fatalf("stale snapshot code = %q", code)
	}
	if resp := do(http.MethodPost, "/v1/kit/debug/snapshot-before-reboot", grant.Token, `{"run_id":"run-1","lease_gen":"`+grant.Status.Generation+`","flight_id":"not-a-uuid"}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad flight_id snapshot = %d, want 400", resp.StatusCode)
	} else if code := decodeErrorCode(t, resp); code != "DIAGNOSTIC_REQUEST_INVALID" {
		t.Fatalf("bad flight_id code = %q", code)
	}
	snapBody := `{"run_id":"run-1","lease_gen":"` + grant.Status.Generation + `","flight_id":"11111111-2222-4333-8444-555555555555"}`
	resp = do(http.MethodPost, "/v1/kit/debug/snapshot-before-reboot", grant.Token, snapBody)
	var snapRes FlightSnapshotResult
	if err := json.NewDecoder(resp.Body).Decode(&snapRes); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || snapRes.EvidenceClass != FlightDiagnosticEvidence || snapRes.PathCount != 2 {
		t.Fatalf("snapshot = %d %+v", resp.StatusCode, snapRes)
	}
	if _, ok := store.artifacts["paths/console.log"]; !ok {
		t.Fatalf("missing console.log artifact: %v", store.artifacts)
	}
	if _, ok := store.artifacts["paths/diagnostics.json"]; !ok {
		t.Fatalf("missing diagnostics.json artifact: %v", store.artifacts)
	}

	// 5. RebootKit via real targetclient: non-empty 400, busy 409, idle 202.
	if resp := do(http.MethodPost, "/v1/kit/reboot", grant.Token, `{}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-empty reboot = %d, want 400", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}
	ctrl.SetState(protocol.StateActive, "fes.spectrum")
	if resp := do(http.MethodPost, "/v1/kit/reboot", grant.Token, ""); resp.StatusCode != http.StatusConflict {
		t.Fatalf("active reboot = %d, want 409", resp.StatusCode)
	} else if code := decodeErrorCode(t, resp); code != string(protocol.CodeBusy) {
		t.Fatalf("active reboot code = %q", code)
	}
	ctrl.SetState(protocol.StateIdle, "")
	if resp := do(http.MethodPost, "/v1/kit/reboot", grant.Token, ""); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("idle reboot = %d, want 202", resp.StatusCode)
	} else {
		var body struct {
			Rebooting bool `json:"rebooting"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || !body.Rebooting {
			t.Fatalf("idle reboot body = %+v err=%v", body, err)
		}
		_ = resp.Body.Close()
	}
	select {
	case <-rebooted:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for reboot callback")
	}
	if reboots.Load() != 1 {
		t.Fatalf("reboot callback count = %d, want 1", reboots.Load())
	}

	// 6. Takeover flow: wrong generation -> 403, valid -> 409 pending -> retry 200.
	takeReqID := randHex32(t)
	badTake := `{"request_id":"` + takeReqID + `","owner":"ops@host","purpose":"recover","expected_generation":"wrong","reason":"stuck"}`
	if resp := do(http.MethodPost, "/v1/kit/takeover", "", badTake); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong gen takeover = %d, want 403", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}
	takeBody := `{"request_id":"` + takeReqID + `","owner":"ops@host","purpose":"recover","expected_generation":"` + grant.Status.Generation + `","reason":"stuck"}`
	if resp := do(http.MethodPost, "/v1/kit/takeover", "", takeBody); resp.StatusCode != http.StatusConflict {
		t.Fatalf("initial takeover = %d, want 409", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}
	if _, err := leaseMgr.Settled(context.Background()); err != nil {
		t.Fatalf("Settled after takeover: %v", err)
	}
	resp = do(http.MethodPost, "/v1/kit/takeover", "", takeBody)
	var takeGrant kitlease.Grant
	if err := json.NewDecoder(resp.Body).Decode(&takeGrant); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || takeGrant.Status.Owner != "ops@host" {
		t.Fatalf("retry takeover = %d %+v", resp.StatusCode, takeGrant)
	}

	// Retired original request_id is rejected on re-claim.
	if resp := do(http.MethodPost, "/v1/kit/claim", "", claimBody); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("retired claim = %d, want 403", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}

	// 7. Maintenance lifecycle: none -> start -> ready -> block -> resume -> ready -> end -> none.
	resp = do(http.MethodGet, "/v1/kit/maintenance", "", "")
	var mStat kitlease.MaintenanceStatus
	if err := json.NewDecoder(resp.Body).Decode(&mStat); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if mStat.State != "none" {
		t.Fatalf("initial maintenance = %+v", mStat)
	}
	opID := randHex32(t)
	startBody := `{"request_id":"` + opID + `","purpose":"software-update"}`
	resp = do(http.MethodPost, "/v1/kit/maintenance/start", takeGrant.Token, startBody)
	var mGrant kitlease.MaintenanceGrant
	if err := json.NewDecoder(resp.Body).Decode(&mGrant); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || mGrant.Token == "" {
		t.Fatalf("maintenance start = %d %+v", resp.StatusCode, mGrant)
	}
	if _, err := leaseMgr.Settled(context.Background()); err != nil {
		t.Fatalf("Settled after maintenance start: %v", err)
	}
	if st, err := leaseMgr.MaintenanceStatus(); err != nil || st.State != "ready" {
		t.Fatalf("maintenance status after start = %+v err=%v", st, err)
	}
	if st := leaseMgr.Status(); st.State != "maintenance" {
		t.Fatalf("lease status during maintenance = %+v", st)
	}
	// Block -> Resume -> Ready.
	if _, err := leaseMgr.BlockMaintenance(mGrant.Token, kitlease.MaintenanceEndRequest{OperationID: opID, ExpectedGeneration: mGrant.Status.Generation}, "test fault"); err != nil {
		t.Fatalf("BlockMaintenance: %v", err)
	}
	endBody := `{"operation_id":"` + opID + `","expected_generation":"` + mGrant.Status.Generation + `"}`
	if resp := do(http.MethodPost, "/v1/kit/maintenance/resume", mGrant.Token, endBody); resp.StatusCode != http.StatusOK {
		t.Fatalf("maintenance resume = %d, want 200", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}
	if _, err := leaseMgr.Settled(context.Background()); err != nil {
		t.Fatalf("Settled after resume: %v", err)
	}
	if st, err := leaseMgr.MaintenanceStatus(); err != nil || st.State != "ready" {
		t.Fatalf("maintenance status after resume = %+v err=%v", st, err)
	}
	if resp := do(http.MethodPost, "/v1/kit/maintenance/end", mGrant.Token, endBody); resp.StatusCode != http.StatusOK {
		t.Fatalf("maintenance end = %d, want 200", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}
	if _, err := leaseMgr.Settled(context.Background()); err != nil {
		t.Fatalf("Settled after end: %v", err)
	}
	if st, err := leaseMgr.MaintenanceStatus(); err != nil || st.State != "none" {
		t.Fatalf("maintenance status after end = %+v err=%v", st, err)
	}
	if st := leaseMgr.Status(); st.State != "free" {
		t.Fatalf("lease status after maintenance end = %+v", st)
	}

	// 8. Real targetclient roundtrip (claim -> RebootKit -> release).
	u, _ := url.Parse(srv.URL)
	leaseClient := targetclient.NewKitLease(u, bearer, srv.Client(), "fogcast@cli", "reboot-test")
	client := targetclient.NewClient(u, bearer, srv.Client()).WithKitLease(leaseClient)
	if err := client.RebootKit(context.Background()); err != nil {
		t.Fatalf("targetclient RebootKit: %v", err)
	}
	if err := leaseClient.Close(context.Background()); err != nil {
		t.Fatalf("targetclient lease close: %v", err)
	}
	if _, err := leaseMgr.Settled(context.Background()); err != nil {
		t.Fatalf("Settled after release: %v", err)
	}
	if reboots.Load() != 2 {
		t.Fatalf("reboot callback count = %d, want 2", reboots.Load())
	}
	if cleanups.Load() < 3 {
		t.Fatalf("cleanup count = %d, want >= 3", cleanups.Load())
	}
}

func TestKitLeaseExpiryRunsCleanup(t *testing.T) {
	var cleaned atomic.Bool
	mgr := NewKitLeaseManager(KitLeaseManagerConfig{
		TTL:            40 * time.Millisecond,
		CleanupTimeout: time.Second,
		Cleanup: func(context.Context) error {
			cleaned.Store(true)
			return nil
		},
	})
	defer mgr.Close()

	grant, err := mgr.Claim(kitlease.ClaimRequest{
		RequestID: randHex32(t),
		Owner:     "fogcast@expiry",
		Purpose:   "ttl-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if grant.Status.State != "held" {
		t.Fatalf("expected held, got %+v", grant.Status)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cleaned.Load() && mgr.Status().State == "free" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("lease did not expire cleanly: cleaned=%v status=%+v", cleaned.Load(), mgr.Status())
}

func TestKitLeaseAdmitRejectsOnClosed(t *testing.T) {
	mgr := NewKitLeaseManager(KitLeaseManagerConfig{})
	mgr.Close()
	if _, _, err := mgr.Admit(""); !errors.Is(err, ErrKitLeaseBlocked) {
		t.Fatalf("Admit on closed = %v, want ErrKitLeaseBlocked", err)
	}
}

func TestKitLeaseGuardsBootAndDevInputMutations(t *testing.T) {
	const bearer = "guard-bearer"
	ctrl := NewStateController(StateControllerConfig{Board: "de25nano", Address: "192.0.2.10/24", BootID: "boot-guard"})
	leaseMgr := NewKitLeaseManager(KitLeaseManagerConfig{TTL: 5 * time.Second, BootID: "boot-guard"})
	defer leaseMgr.Close()

	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"method": r.Method, "path": r.URL.Path})
	})
	srv := httptest.NewServer(newKitControlMux(fallback, ctrl, leaseMgr, nil, nil, false, bearer, false))
	defer srv.Close()

	call := func(method, path, leaseTok string) int {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+bearer)
		if leaseTok != "" {
			req.Header.Set(KitLeaseHeader, leaseTok)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusForbidden {
			var env protocol.ErrorEnvelope
			if err := json.NewDecoder(resp.Body).Decode(&env); err != nil || env.Error.Code != "KIT_LEASE_REQUIRED" {
				t.Fatalf("%s %s 403 body err=%v env=%+v", method, path, err, env)
			}
		}
		return resp.StatusCode
	}

	readOnly := []string{
		"/v1/boot/os",
		"/v1/development/input",
		"/v1/storage/data-partition",
		"/v1/ota",
	}
	guarded := []string{
		"/v1/boot/os",
		"/v1/boot/upload",
		"/v1/development/input/keyboard",
		"/v1/development/input/gamepad",
		"/v1/development/input/mouse",
		"/v1/development/input/reset",
		"/v1/storage/data-partition/expand",
		"/v1/ota/stage",
		"/v1/ota/activate",
		"/v1/ota/confirm",
		"/v1/ota/rollback",
		"/v1/ota/cancel",
	}

	// Free kit: read-only GETs succeed without a lease; guarded POSTs require a lease.
	for _, p := range readOnly {
		if got := call(http.MethodGet, p, ""); got != http.StatusOK {
			t.Fatalf("unleased GET %s = %d, want 200", p, got)
		}
	}
	for _, p := range guarded {
		if got := call(http.MethodPost, p, ""); got != http.StatusForbidden {
			t.Fatalf("unleased POST %s = %d, want 403", p, got)
		}
	}

	// Held kit: holder succeeds, non-holder gets 403, read-only GETs remain 200.
	grant, err := leaseMgr.Claim(kitlease.ClaimRequest{RequestID: randHex32(t), Owner: "holder@host", Purpose: "guard-test"})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range readOnly {
		if got := call(http.MethodGet, p, ""); got != http.StatusOK {
			t.Fatalf("held unleased GET %s = %d, want 200", p, got)
		}
	}
	for _, p := range guarded {
		if got := call(http.MethodPost, p, ""); got != http.StatusForbidden {
			t.Fatalf("held missing-token POST %s = %d, want 403", p, got)
		}
		if got := call(http.MethodPost, p, "wrong"); got != http.StatusForbidden {
			t.Fatalf("held wrong-token POST %s = %d, want 403", p, got)
		}
		if got := call(http.MethodPost, p, grant.Token); got != http.StatusOK {
			t.Fatalf("held valid-token POST %s = %d, want 200", p, got)
		}
	}
}
