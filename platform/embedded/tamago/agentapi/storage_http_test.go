// SPDX-License-Identifier: GPL-3.0-or-later
package agentapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/ext4"
	"github.com/fes-system/fes/sources/software/hostclient"
)

type stubStorageExpander struct {
	status hostclient.DataPartitionStatus
	calls  int
}

func (s *stubStorageExpander) DataPartitionStatus(context.Context) (hostclient.DataPartitionStatus, error) {
	return s.status, nil
}

func (s *stubStorageExpander) ExpandDataPartition(context.Context) (hostclient.DataPartitionExpandResult, error) {
	s.calls++
	if !s.status.CanExpand {
		return hostclient.DataPartitionExpandResult{}, ext4.ErrNothingToExpand
	}
	action := s.status.Action
	s.status.Action = "none"
	s.status.CanExpand = false
	s.status.CurrentBytes = s.status.TargetBytes
	s.status.ExpandableBytes = 0
	return hostclient.DataPartitionExpandResult{
		Action: action,
		Storage: hostclient.LibraryStorage{
			DiskTotalBytes: int64(s.status.TargetBytes),
			DiskFreeBytes:  int64(s.status.TargetBytes),
			DataPartition:  &s.status,
		},
	}, nil
}

func TestStorageHTTPAuthAndExpand(t *testing.T) {
	fallbackCalled := 0
	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackCalled++
		w.WriteHeader(http.StatusOK)
	})
	exp := &stubStorageExpander{
		status: hostclient.DataPartitionStatus{
			Available:       true,
			Action:          "create",
			CanExpand:       true,
			PartitionIndex:  3,
			TargetBytes:     64 << 30,
			DiskBytes:       64 << 30,
			ExpandableBytes: 64 << 30,
		},
	}
	mux := newStorageMux(fallback, exp, "secret-token", false)

	// Unauthenticated request rejected.
	req := httptest.NewRequest(http.MethodGet, "/v1/storage/data-partition", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET unauth = %d, want 401", rec.Code)
	}

	// Authenticated status request succeeds.
	req = httptest.NewRequest(http.MethodGet, "/v1/storage/data-partition", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET auth = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var gotStatus hostclient.DataPartitionStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &gotStatus); err != nil {
		t.Fatal(err)
	}
	if !gotStatus.CanExpand || gotStatus.Action != "create" {
		t.Fatalf("unexpected status: %+v", gotStatus)
	}

	// Authenticated expand succeeds.
	req = httptest.NewRequest(http.MethodPost, "/v1/storage/data-partition/expand", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST expand = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var gotRes hostclient.DataPartitionExpandResult
	if err := json.Unmarshal(rec.Body.Bytes(), &gotRes); err != nil {
		t.Fatal(err)
	}
	if gotRes.Action != "create" || gotRes.Storage.DiskTotalBytes != 64<<30 {
		t.Fatalf("unexpected expand result: %+v", gotRes)
	}

	// Second expand returns 409 Conflict.
	req = httptest.NewRequest(http.MethodPost, "/v1/storage/data-partition/expand", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second POST expand = %d, want 409", rec.Code)
	}

	// Unrelated paths pass through to fallback.
	req = httptest.NewRequest(http.MethodGet, "/v1/health", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || fallbackCalled != 1 {
		t.Fatalf("fallback = %d/%d", rec.Code, fallbackCalled)
	}
}
