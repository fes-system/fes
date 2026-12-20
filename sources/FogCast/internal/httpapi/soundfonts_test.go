package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeSoundFontController struct {
	DevelopmentController
	staged map[string][]byte
}

func (f *fakeSoundFontController) SoundFont(_ context.Context, sha string) (protocol.SoundFontStatus, *protocol.APIError) {
	if data, ok := f.staged[sha]; ok {
		return protocol.SoundFontStatus{SHA256: sha, Size: int64(len(data)), Staged: true}, nil
	}
	return protocol.SoundFontStatus{SHA256: sha}, nil
}

func (f *fakeSoundFontController) StageSoundFont(_ context.Context, sha string, _ int64, r io.Reader) (protocol.SoundFontStatus, *protocol.APIError) {
	data, err := io.ReadAll(r)
	if err != nil {
		return protocol.SoundFontStatus{}, &protocol.APIError{Code: protocol.CodeInternal, Message: err.Error()}
	}
	f.staged[sha] = data
	return protocol.SoundFontStatus{SHA256: sha, Size: int64(len(data)), Staged: true}, nil
}

func TestSoundFontRoutes(t *testing.T) {
	t.Parallel()
	ctrl := &fakeSoundFontController{staged: map[string][]byte{}}
	mux := http.NewServeMux()
	registerSoundFontRoutes(mux, "tok", ctrl)

	data := append([]byte("RIFF\x10\x00\x00\x00sfbk"), bytes.Repeat([]byte{7}, 16)...)
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])

	send := func(path string, body io.Reader, size int64) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, body)
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set(protocol.SoundFontHeader, sha)
		if body != nil {
			req.Header.Set("Content-Type", "application/octet-stream")
			req.ContentLength = size
		}
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}
	if rr := send("/v1/library/soundfonts/probe", nil, 0); rr.Code != 200 {
		t.Fatalf("probe = %d %s", rr.Code, rr.Body.String())
	}
	if rr := send("/v1/library/soundfonts", bytes.NewReader(data), int64(len(data))); rr.Code != 200 || len(ctrl.staged[sha]) != len(data) {
		t.Fatalf("stage = %d %s", rr.Code, rr.Body.String())
	}
}
