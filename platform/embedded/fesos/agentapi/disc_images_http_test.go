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
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeDiscDev struct {
	*stubLibraryPersistenceController
	probedSource string
	stagedSource string
	stagedBody   []byte
	lastBinding  protocol.DevelopmentMediaBinding
	lastSize     int64
}

func (f *fakeDiscDev) DiscImage(_ context.Context, source string) (protocol.DiskImageStatus, *protocol.APIError) {
	f.probedSource = source
	return protocol.DiskImageStatus{SHA256: strings.Repeat("c", 64), Size: 16, Staged: true}, nil
}

func (f *fakeDiscDev) StageDiscImage(_ context.Context, source string, size int64, r io.Reader) (protocol.DiskImageStatus, *protocol.APIError) {
	f.stagedSource = source
	f.stagedBody, _ = io.ReadAll(r)
	return protocol.DiskImageStatus{SHA256: strings.Repeat("c", 64), Size: size, Staged: true}, nil
}

func (f *fakeDiscDev) LoadDevelopmentMedia(_ context.Context, size int64, _ io.Reader, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	f.lastSize = size
	f.lastBinding = binding
	return protocol.Status{State: protocol.StateActive}, nil
}

func TestDiscImagesAndStagedMediaStreamRoutes(t *testing.T) {
	stub, pkg, _ := newLibraryPersistenceTestStub()
	dev := &fakeDiscDev{stubLibraryPersistenceController: stub}
	srv := httptest.NewServer(newDevMux(http.NotFoundHandler(), dev, stub, nil, false, "", true, 0))
	defer srv.Close()

	source := strings.Repeat("a", 64)
	base := strings.Repeat("c", 64)

	// Probe.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/library/disc-images/probe", nil)
	req.Header.Set(protocol.DiscSourceHeader, source)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("probe status=%v err=%v", resp, err)
	}
	var st protocol.DiskImageStatus
	_ = json.NewDecoder(resp.Body).Decode(&st)
	_ = resp.Body.Close()
	if !st.Staged || dev.probedSource != source {
		t.Fatalf("probe mismatch: %+v source=%s", st, dev.probedSource)
	}

	// Stage.
	payload := []byte("0123456789abcdef")
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/library/disc-images", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(protocol.DiscSourceHeader, source)
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("stage status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	if !bytes.Equal(dev.stagedBody, payload) || dev.stagedSource != source {
		t.Fatalf("stage mismatch: body=%q source=%s", dev.stagedBody, dev.stagedSource)
	}

	// Staged zero-body media-stream.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/development/media-stream", nil)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(protocol.CorePackageIDHeader, pkg)
	req.Header.Set(protocol.CoreGenerationHeader, "3")
	req.Header.Set(protocol.MediaGameHeader, "psx-point-blank")
	req.Header.Set(protocol.MediaBaseHeader, base)
	req.Header.Set(protocol.StagedMediaHeader, "16")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("staged stream status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	if !dev.lastBinding.Staged || dev.lastSize != 16 || dev.lastBinding.BaseMediaID != base {
		t.Fatalf("unexpected staged binding=%+v size=%d", dev.lastBinding, dev.lastSize)
	}

	// Staged with non-empty body must be rejected.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/development/media-stream", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(protocol.CorePackageIDHeader, pkg)
	req.Header.Set(protocol.CoreGenerationHeader, "3")
	req.Header.Set(protocol.MediaGameHeader, "psx-point-blank")
	req.Header.Set(protocol.MediaBaseHeader, base)
	req.Header.Set(protocol.StagedMediaHeader, "16")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-empty staged body, got %v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Staged without base media digest must be rejected.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/development/media-stream", nil)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(protocol.CorePackageIDHeader, pkg)
	req.Header.Set(protocol.CoreGenerationHeader, "3")
	req.Header.Set(protocol.StagedMediaHeader, "16")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for staged stream without base digest, got %v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	guardReq := httptest.NewRequest(http.MethodPost, "/v1/library/disc-images", nil)
	if !isKitLeaseGuardedRoute(guardReq) {
		t.Fatal("expected /v1/library/disc-images to require kit lease")
	}
}
