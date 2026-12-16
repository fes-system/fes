// SPDX-License-Identifier: GPL-3.0-or-later
package agentapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/bootconfig"
	"github.com/fes-system/fes/platform/embedded/tamago/storagepolicy"
)

type stubBootSwitcher struct {
	status      BootOSStatus
	err         error
	uploadErr   error
	last        BootOSRequest
	calls       int
	uploadCalls int
	lastPayload []byte
	lastReboot  bool
}

func (s *stubBootSwitcher) BootOSStatus(context.Context) (BootOSStatus, error) {
	if s.err != nil {
		return BootOSStatus{}, s.err
	}
	return s.status, nil
}

func (s *stubBootSwitcher) SelectBootOS(_ context.Context, req BootOSRequest) (BootOSResult, error) {
	s.calls++
	s.last = req
	if s.err != nil {
		return BootOSResult{}, s.err
	}
	if !bootconfig.ValidTarget(req.Target) {
		return BootOSResult{}, bootconfig.ErrInvalidTarget
	}
	next := s.status
	if req.Persist {
		next.Default = req.Target
		next.Next = ""
	} else {
		next.Next = req.Target
	}
	next.Source = "file"
	s.status = next
	return BootOSResult{
		BootOSStatus: next,
		Selected:     req.Target,
		Persist:      req.Persist,
	}, nil
}

func (s *stubBootSwitcher) UploadBootImage(_ context.Context, payload []byte, reboot bool) (BootUploadResult, error) {
	s.uploadCalls++
	s.lastPayload = bytes.Clone(payload)
	s.lastReboot = reboot
	if s.uploadErr != nil {
		return BootUploadResult{}, s.uploadErr
	}
	next := s.status
	if reboot {
		next.Next = bootconfig.OSTamago
	}
	next.Source = "file"
	s.status = next
	sum := sha256.Sum256(payload)
	return BootUploadResult{
		Path:     storagepolicy.DualBootUploadPath,
		Bytes:    int64(len(payload)),
		SHA256:   hex.EncodeToString(sum[:]),
		Verified: true,
		BootOS:   next,
	}, nil
}

func syntheticFITForTest(tail []byte) []byte {
	const totalsize = 56
	buf := make([]byte, totalsize+len(tail))
	binary.BigEndian.PutUint32(buf[0:4], 0xd00dfeed)
	binary.BigEndian.PutUint32(buf[4:8], totalsize)
	binary.BigEndian.PutUint32(buf[8:12], 40)
	binary.BigEndian.PutUint32(buf[12:16], 56)
	binary.BigEndian.PutUint32(buf[16:20], 40)
	binary.BigEndian.PutUint32(buf[20:24], 17)
	binary.BigEndian.PutUint32(buf[24:28], 16)
	binary.BigEndian.PutUint32(buf[36:40], 16)
	binary.BigEndian.PutUint32(buf[40:44], 1) // FDT_BEGIN_NODE
	binary.BigEndian.PutUint32(buf[48:52], 2) // FDT_END_NODE
	binary.BigEndian.PutUint32(buf[52:56], 9) // FDT_END
	copy(buf[totalsize:], tail)
	return buf
}

func TestBootOSHTTPAuthAndSelection(t *testing.T) {
	fallbackCalled := 0
	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackCalled++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("fallback:" + r.URL.Path))
	})
	sw := &stubBootSwitcher{
		status: BootOSStatus{
			Active:  bootconfig.OSTamago,
			Default: bootconfig.OSLinux,
			Source:  "file",
		},
	}
	rebooted := make([]string, 0, 2)
	var mux http.Handler
	var h *httptest.ResponseRecorder

	mux = newBootOSMux(fallback, sw, func() {
		if h == nil || h.Code != http.StatusOK || h.Body.Len() == 0 {
			t.Fatal("onReboot fired before HTTP response was written")
		}
		rebooted = append(rebooted, "reboot")
	}, "secret-token", false)

	// Unauthenticated GET and POST are rejected.
	for _, tc := range []struct {
		method string
		body   string
	}{
		{"GET", ""},
		{"POST", `{"target":"linux"}`},
	} {
		req := httptest.NewRequest(tc.method, "/v1/boot/os", strings.NewReader(tc.body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s unauthenticated = %d, want 401", tc.method, rec.Code)
		}
	}

	// Wrong token rejected.
	req := httptest.NewRequest("GET", "/v1/boot/os", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong bearer = %d, want 401", rec.Code)
	}

	// Authorized GET returns current status.
	req = httptest.NewRequest("GET", "/v1/boot/os", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", rec.Code, rec.Body.String())
	}
	var st BootOSStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Active != bootconfig.OSTamago || st.Default != bootconfig.OSLinux || st.Next != "" {
		t.Fatalf("unexpected GET status: %+v", st)
	}

	// Invalid POST payloads fail closed with 400 / 413 without mutating state.
	for _, tc := range []struct {
		name   string
		body   string
		status int
	}{
		{"empty", "", http.StatusBadRequest},
		{"bad-target", `{"target":"freebsd"}`, http.StatusBadRequest},
		{"unknown-field", `{"target":"linux","extra":1}`, http.StatusBadRequest},
		{"oversized", `{"target":"linux","pad":"` + strings.Repeat("a", maxBootOSBodyBytes+10) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		req := httptest.NewRequest("POST", "/v1/boot/os", strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer secret-token")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("%s = %d %s, want %d", tc.name, rec.Code, rec.Body.String(), tc.status)
		}
	}
	if sw.calls != 0 || len(rebooted) != 0 {
		t.Fatalf("invalid POSTs mutated switcher or rebooted: calls=%d rebooted=%v", sw.calls, rebooted)
	}

	// One-shot POST without reboot.
	req = httptest.NewRequest("POST", "/v1/boot/os", bytes.NewBufferString(`{"target":"linux"}`))
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST one-shot = %d %s", rec.Code, rec.Body.String())
	}
	var res BootOSResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Selected != "linux" || res.Default != "linux" || res.Next != "linux" || res.Persist || res.Rebooting || len(rebooted) != 0 {
		t.Fatalf("unexpected one-shot result: %+v", res)
	}

	// Persistent POST with reboot=true writes response first, then fires onReboot.
	req = httptest.NewRequest("POST", "/v1/boot/os", bytes.NewBufferString(`{"target":"tamago","persist":true,"reboot":true}`))
	req.Header.Set("Authorization", "Bearer secret-token")
	h = httptest.NewRecorder()
	mux.ServeHTTP(h, req)
	if h.Code != http.StatusOK {
		t.Fatalf("POST reboot = %d %s", h.Code, h.Body.String())
	}
	if err := json.Unmarshal(h.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Selected != "tamago" || res.Default != "tamago" || res.Next != "" || !res.Persist || !res.Rebooting || len(rebooted) != 1 {
		t.Fatalf("unexpected reboot result: %+v rebooted=%v", res, rebooted)
	}

	// Switcher error surfaces cleanly as 500 without reboot.
	sw.err = errors.New("disk I/O failed")
	req = httptest.NewRequest("POST", "/v1/boot/os", bytes.NewBufferString(`{"target":"linux","reboot":true}`))
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || len(rebooted) != 1 {
		t.Fatalf("switcher failure code=%d rebooted=%v", rec.Code, rebooted)
	}

	// Other routes fall through to fallback handler.
	req = httptest.NewRequest("GET", "/v1/health", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || fallbackCalled != 1 || rec.Body.String() != "fallback:/v1/health" {
		t.Fatalf("fallback mismatch: code=%d called=%d body=%q", rec.Code, fallbackCalled, rec.Body.String())
	}
}

func TestBootUploadHTTPRoute(t *testing.T) {
	sw := &stubBootSwitcher{
		status: BootOSStatus{
			Active:  bootconfig.OSTamago,
			Default: bootconfig.OSLinux,
			Source:  "file",
		},
	}
	rebootCount := 0
	var lastRec *httptest.ResponseRecorder
	mux := newBootOSMux(http.NotFoundHandler(), sw, func() {
		if lastRec == nil || lastRec.Code != http.StatusOK || lastRec.Body.Len() == 0 {
			t.Fatal("onReboot fired before HTTP upload response")
		}
		rebootCount++
	}, "secret-token", false)

	fit := syntheticFITForTest([]byte("valid-fit-payload"))
	sum := sha256.Sum256(fit)
	goodHex := hex.EncodeToString(sum[:])

	// 401 unauthenticated.
	req := httptest.NewRequest(http.MethodPost, "/v1/boot/upload", bytes.NewReader(fit))
	req.Header.Set("Content-Type", "application/octet-stream")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated = %d, want 401", rec.Code)
	}

	// 400 validation errors (bad Content-Type, bad X-FES-SHA256, digest mismatch, bad FIT, bad/conflicting reboot flag).
	badCases := []struct {
		name    string
		url     string
		ct      string
		headers map[string]string
		body    []byte
	}{
		{"wrong-content-type", "/v1/boot/upload", "application/json", nil, fit},
		{"malformed-sha", "/v1/boot/upload", "application/octet-stream", map[string]string{"X-FES-SHA256": "NOTHEX"}, fit},
		{"sha-mismatch", "/v1/boot/upload", "application/octet-stream", map[string]string{"X-FES-SHA256": strings.Repeat("0", 64)}, fit},
		{"invalid-fit", "/v1/boot/upload", "application/octet-stream", nil, []byte("not-a-fit-image-at-all-bytes-01234567890123")},
		{"bad-reboot-query", "/v1/boot/upload?reboot=maybe", "application/octet-stream", nil, fit},
		{"conflict-reboot", "/v1/boot/upload?reboot=1", "application/octet-stream", map[string]string{"X-FES-Reboot": "0"}, fit},
		{"empty-body", "/v1/boot/upload", "application/octet-stream", nil, nil},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tc.url, bytes.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer secret-token")
			if tc.ct != "" {
				r.Header.Set("Content-Type", tc.ct)
			}
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("%s = %d %s, want 400", tc.name, w.Code, w.Body.String())
			}
		})
	}
	if sw.uploadCalls != 0 || rebootCount != 0 {
		t.Fatalf("validation failures reached uploader: calls=%d reboots=%d", sw.uploadCalls, rebootCount)
	}

	// 413 oversized payload (read stops at MaxDualBootUploadBytes).
	big := make([]byte, storagepolicy.MaxDualBootUploadBytes+1)
	rBig := httptest.NewRequest(http.MethodPost, "/v1/boot/upload", bytes.NewReader(big))
	rBig.Header.Set("Authorization", "Bearer secret-token")
	rBig.Header.Set("Content-Type", "application/octet-stream")
	wBig := httptest.NewRecorder()
	mux.ServeHTTP(wBig, rBig)
	if wBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized = %d, want 413", wBig.Code)
	}

	// 409 busy upload.
	sw.uploadErr = ErrBootUploadBusy
	rBusy := httptest.NewRequest(http.MethodPost, "/v1/boot/upload", bytes.NewReader(fit))
	rBusy.Header.Set("Authorization", "Bearer secret-token")
	rBusy.Header.Set("Content-Type", "application/octet-stream")
	wBusy := httptest.NewRecorder()
	mux.ServeHTTP(wBusy, rBusy)
	if wBusy.Code != http.StatusConflict {
		t.Fatalf("busy = %d %s, want 409", wBusy.Code, wBusy.Body.String())
	}
	sw.uploadErr = nil

	// 200 stage-only (reboot=false, onReboot not called).
	rStage := httptest.NewRequest(http.MethodPost, "/v1/boot/upload?reboot=0", bytes.NewReader(fit))
	rStage.Header.Set("Authorization", "Bearer secret-token")
	rStage.Header.Set("Content-Type", "application/octet-stream")
	rStage.Header.Set("X-FES-SHA256", goodHex)
	wStage := httptest.NewRecorder()
	lastRec = wStage
	mux.ServeHTTP(wStage, rStage)
	if wStage.Code != http.StatusOK {
		t.Fatalf("stage-only = %d %s", wStage.Code, wStage.Body.String())
	}
	var stageRes BootUploadResult
	if err := json.Unmarshal(wStage.Body.Bytes(), &stageRes); err != nil {
		t.Fatal(err)
	}
	if stageRes.Path != storagepolicy.DualBootUploadPath || stageRes.SHA256 != goodHex || !stageRes.Verified || stageRes.Rebooting || rebootCount != 0 {
		t.Fatalf("unexpected stage-only result: %+v rebootCount=%d", stageRes, rebootCount)
	}

	// 200 stage + reboot (?reboot=1 -> onReboot fires, Rebooting=true).
	rBoot := httptest.NewRequest(http.MethodPost, "/v1/boot/upload?reboot=1", bytes.NewReader(fit))
	rBoot.Header.Set("Authorization", "Bearer secret-token")
	rBoot.Header.Set("Content-Type", "application/octet-stream")
	rBoot.Header.Set("X-FES-SHA256", goodHex)
	wBoot := httptest.NewRecorder()
	lastRec = wBoot
	mux.ServeHTTP(wBoot, rBoot)
	if wBoot.Code != http.StatusOK {
		t.Fatalf("stage+reboot = %d %s", wBoot.Code, wBoot.Body.String())
	}
	var bootRes BootUploadResult
	if err := json.Unmarshal(wBoot.Body.Bytes(), &bootRes); err != nil {
		t.Fatal(err)
	}
	if !bootRes.Rebooting || !bootRes.Verified || bootRes.BootOS.Next != bootconfig.OSTamago || rebootCount != 1 {
		t.Fatalf("unexpected stage+reboot result: %+v rebootCount=%d", bootRes, rebootCount)
	}

	// GET /v1/boot/os and POST /v1/boot/upload preserve backup_available and trial status.
	sw.status.BackupAvailable = true
	sw.status.Trial = &BootTrialStatus{
		State:  bootconfig.TrialStateConfirmed,
		SHA256: goodHex,
	}
	rTrialStatus := httptest.NewRequest(http.MethodGet, "/v1/boot/os", nil)
	rTrialStatus.Header.Set("Authorization", "Bearer secret-token")
	wTrialStatus := httptest.NewRecorder()
	mux.ServeHTTP(wTrialStatus, rTrialStatus)
	if wTrialStatus.Code != http.StatusOK {
		t.Fatalf("GET /v1/boot/os with trial = %d", wTrialStatus.Code)
	}
	var gotTrialStatus BootOSStatus
	if err := json.Unmarshal(wTrialStatus.Body.Bytes(), &gotTrialStatus); err != nil {
		t.Fatal(err)
	}
	if !gotTrialStatus.BackupAvailable || gotTrialStatus.Trial == nil || gotTrialStatus.Trial.State != bootconfig.TrialStateConfirmed || gotTrialStatus.Trial.SHA256 != goodHex {
		t.Fatalf("unexpected trial status in GET /v1/boot/os: %+v", gotTrialStatus)
	}
}

type chunkedStubBootSwitcher struct {
	stubBootSwitcher
	chunkCalls int
	gotChunks  [][]byte
	gotTotal   int64
}

func (s *chunkedStubBootSwitcher) UploadBootImageChunks(ctx context.Context, chunks [][]byte, total int64, reboot bool) (BootUploadResult, error) {
	s.chunkCalls++
	s.gotTotal = total
	s.gotChunks = make([][]byte, len(chunks))
	for i, c := range chunks {
		s.gotChunks[i] = bytes.Clone(c)
	}
	return s.stubBootSwitcher.UploadBootImage(ctx, FlattenBootUploadChunks(chunks, total), reboot)
}

func TestBootUploadChunkedAndFastOversize(t *testing.T) {
	sw := &chunkedStubBootSwitcher{
		stubBootSwitcher: stubBootSwitcher{
			status: BootOSStatus{
				Active:  bootconfig.OSTamago,
				Default: bootconfig.OSLinux,
				Source:  "file",
			},
		},
	}
	mux := newBootOSMux(http.NotFoundHandler(), sw, func() {}, "secret-token", false)

	// Multi-chunk FIT (> 64 KiB) streams cleanly into UploadBootImageChunks across 3 chunks.
	bigFIT := syntheticFITForTest(bytes.Repeat([]byte("chunk-"), 25000)) // ~150 KiB
	sum := sha256.Sum256(bigFIT)
	goodHex := hex.EncodeToString(sum[:])

	// Bad SHA on multi-chunk upload is rejected before touching uploader or flattening.
	rBadSHA := httptest.NewRequest(http.MethodPost, "/v1/boot/upload", bytes.NewReader(bigFIT))
	rBadSHA.Header.Set("Authorization", "Bearer secret-token")
	rBadSHA.Header.Set("Content-Type", "application/octet-stream")
	rBadSHA.Header.Set("X-FES-SHA256", strings.Repeat("a", 64))
	wBadSHA := httptest.NewRecorder()
	mux.ServeHTTP(wBadSHA, rBadSHA)
	if wBadSHA.Code != http.StatusBadRequest || sw.chunkCalls != 0 {
		t.Fatalf("bad sha multi-chunk code=%d calls=%d, want 400/0", wBadSHA.Code, sw.chunkCalls)
	}

	// Fast-path 413 when declared Content-Length exceeds MaxDualBootUploadBytes even if body is short.
	rFastBig := httptest.NewRequest(http.MethodPost, "/v1/boot/upload", bytes.NewReader(bigFIT[:16]))
	rFastBig.ContentLength = storagepolicy.MaxDualBootUploadBytes + 1
	rFastBig.Header.Set("Authorization", "Bearer secret-token")
	rFastBig.Header.Set("Content-Type", "application/octet-stream")
	wFastBig := httptest.NewRecorder()
	mux.ServeHTTP(wFastBig, rFastBig)
	if wFastBig.Code != http.StatusRequestEntityTooLarge || sw.chunkCalls != 0 {
		t.Fatalf("fast oversize code=%d calls=%d, want 413/0", wFastBig.Code, sw.chunkCalls)
	}

	// Valid multi-chunk upload invokes UploadBootImageChunks with 64 KiB chunks.
	rOK := httptest.NewRequest(http.MethodPost, "/v1/boot/upload", bytes.NewReader(bigFIT))
	rOK.Header.Set("Authorization", "Bearer secret-token")
	rOK.Header.Set("Content-Type", "application/octet-stream")
	rOK.Header.Set("X-FES-SHA256", goodHex)
	wOK := httptest.NewRecorder()
	mux.ServeHTTP(wOK, rOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("multi-chunk upload = %d %s", wOK.Code, wOK.Body.String())
	}
	if sw.chunkCalls != 1 || len(sw.gotChunks) != 3 || sw.gotTotal != int64(len(bigFIT)) || !bytes.Equal(sw.lastPayload, bigFIT) {
		t.Fatalf("chunked mismatch: calls=%d chunks=%d total=%d eq=%v", sw.chunkCalls, len(sw.gotChunks), sw.gotTotal, bytes.Equal(sw.lastPayload, bigFIT))
	}
}
