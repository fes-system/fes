package targetclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestOpenAudioStream(t *testing.T) {
	wantPayload := []byte{1, 0, 2, 0}
	var gotAuth string
	var gotLease string
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotLease = r.Header.Get("X-FES-Kit-Lease")
		if r.URL.Path != "/v1/audio/stream" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "audio/L16; rate=48000; channels=2")
		_, _ = w.Write(wantPayload)
	}))
	defer srv.Close()

	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(base, "tok123", srv.Client())
	resp, err := client.OpenAudioStream(context.Background(), protocol.AudioStreamOptions{Format: protocol.AudioStreamFormatWAV})
	if err != nil {
		t.Fatalf("OpenAudioStream failed: %v", err)
	}
	defer resp.Body.Close()
	if gotAuth != "Bearer tok123" || gotLease != "" {
		t.Fatalf("unexpected headers: auth=%q lease=%q", gotAuth, gotLease)
	}
	if gotQuery != "format=wav" {
		t.Fatalf("unexpected query: %q", gotQuery)
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil || string(got) != string(wantPayload) {
		t.Fatalf("unexpected stream payload: err=%v data=%x", err, got)
	}
}
